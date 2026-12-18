# Spec Delta

## Purpose

把 change 1–9 已交付的控制面授权与审计、节点 Agent 探测/受管会话、加密路径与离线门、桌面工作台、工单交付和移动伴侣接到 SuperBot 目标入口：用户在桌面端直接说出目标，SuperBot 只从节点当前可用已装 Agent 及其已配置默认模型中选择并生成目标工单、完成标准、WorkspaceSpec 和里程碑草案；用户确认后创建工单与 Attempt、经节点权威结果与既有工作区/租约契约确认启动会话、按授权显式替换会话、汇报真实进度并发出提醒；无可用组合或失败时暂停并提示唯一下一步，不编造进度；不接 Provider、不保存或读取模型密钥。移动端沿用 change 9 冻结边界，只读展示 SuperBot 进展、草案与提醒，不提供目标写路由。本规格只定义可验收行为，不修改已冻结契约与节点命令字段。

## ADDED Requirements

### Requirement: 桌面目标输入与移动端只读进展

桌面端 MUST 允许用户直接输入自然语言目标并提交签名 `superbot.goal.submit` 命令，不要求先手工建单；成功后显示整理中、等待确认或暂停。移动端 MUST 仅只读展示目标进展、草案与提醒，不提供目标写路由；在线时 out-of-scope 写返回 `unsupported_capability`，离线沿用 change 9 的 `offline_write_paused`。普通界面 MUST NOT 有 Provider/API Key/密钥输入或显示内部 ID、原始码。

#### Scenario: 桌面端直接说出目标
- **WHEN** 用户在桌面工作台输入自然语言目标并提交
- **THEN** 桌面端提交签名 `superbot.goal.submit` 控制面命令，界面显示目标整理中、草案或暂停结果，不要求先填写工单表单

#### Scenario: 移动端只读展示与写路径拒绝
- **WHEN** 已配对移动端用户查看 SuperBot 目标进展、草案与提醒，或移动端收到 `POST /api/superbot/goals` 等目标写请求
- **THEN** 只读查看复用 change 9 签名读刷新并显示目标/草案/提醒；写请求在线返回 `unsupported_capability`，离线沿用 change 9 的 `offline_write_paused`，不创建目标、工单、Attempt 或会话，控制面状态不变

#### Scenario: 主界面无 Provider 与密钥入口
- **WHEN** 用户查看桌面与移动端 SuperBot 界面及 API 错误
- **THEN** 界面没有 Provider、API Key、模型密钥输入或测试入口，普通视图不显示 `goal_id`、`ticket_id`、`attempt_id`、`session_id`、命令 ID、节点路径或原始状态码

### Requirement: 目标提交校验、节点范围解析与幂等

控制面 MUST 校验目标请求：`raw_goal` 非空 ≤4000 字节，`autonomy_level` 仅 `suggest`/`confirm_execute`（默认后者），可选 `repo_roots` 合法且为草案工作区上限（显式空数组 `[]` 或出现时非 1..16 项/字段畸形返回 `invalid_payload`，仅省略时草案可提议 roots）；省略或空 `allowed_nodes` 解析为提交设备授权范围内全部 active 节点并持久化，显式非空子集须唯一、active 且越权 `node_out_of_scope`。同 `command_id` 且完全相同的完整签名 envelope 重放返回同一 `goal_id` 与结果，同 `command_id` 的载荷、时间戳、actor 或签名任一不同返回 `command_id_conflict`；非法载荷 `invalid_payload`；离线 `offline_write_paused`。

#### Scenario: 省略或空允许节点解析全部授权节点
- **WHEN** 桌面用户不指定 `allowed_nodes` 或提供显式空数组 `[]` 提交目标
- **THEN** 控制面持久化提交设备授权范围内全部 active 节点为解析后允许节点，主流程不要求用户先选择节点或填写工单

#### Scenario: 显式允许节点校验
- **WHEN** 请求显式提供非空 `allowed_nodes` 但含重复项，或包含提交设备范围外/非 active 节点
- **THEN** 重复返回 `invalid_payload`，范围外或非 active 返回 `node_out_of_scope`，不创建目标或节点命令

#### Scenario: 请求字段与仓库根校验
- **WHEN** 请求含 `repo_roots`（含显式空数组 `[]`）但字段缺失、超界、非相对路径、含 `..` 或 primary 仓库不唯一，或 `raw_goal`/`autonomy_level` 非法
- **THEN** 控制面返回 `invalid_payload`，不创建目标，显式空数组不按省略处理；合法 `repo_roots` 持久化并约束草案 roots 每项必须精确匹配其中 `(repo_id,path_prefix,base_ref,role,purpose)` 全五字段（含 primary 仓库与 purpose）

#### Scenario: 非法载荷与重复提交
- **WHEN** 同一完整签名 envelope（`command_id`、载荷、actor、时间戳与签名逐字节相同）重复提交，或同 `command_id` 改变载荷、时间戳、actor 或签名，或载荷非法
- **THEN** 非法载荷返回 `invalid_payload`；同一完整签名 envelope 返回同一 `goal_id` 且不重复推理/建单；同 `command_id` 任一字段变化返回 `command_id_conflict` 且不重签或执行

#### Scenario: 离线提交暂停
- **WHEN** 控制面全局离线门暂停时提交目标
- **THEN** 控制面返回 `offline_write_paused`，不写入目标、不启动节点会话

### Requirement: 角色、节点范围与审计

所有 SuperBot 控制命令 MUST 校验签名、Space、active 成员、owner/collaborator 角色、节点范围、命令有效期与撤销版本；viewer、已撤销、未激活、越权或过期写命令 MUST 被拒并 append-only 审计。自动动作 MUST 以独立 `actor_kind=superbot`、授权设备、node/agent/model 与命令/结果引用审计，不含密钥或会话正文。签名读校验身份、快照与节点范围可见性，viewer 可读不可写，返回目标 `clarifications[]` 澄清问题与回答上下文（不进入推送 8 字段）；写命令窗口过期映射为 `command_expired`，缺失目标返回 `not_found`。

#### Scenario: viewer 与无效凭证写被拒绝
- **WHEN** viewer 尝试目标写命令，或已撤销、未激活、伪造签名、凭证/命令过期、节点范围越权的设备尝试写命令
- **THEN** 控制面以 `insufficient_role`、`membership_revoked`、`membership_not_active`、`invalid_signature`、`credential_expired`、`command_expired` 或 `node_out_of_scope` 拒绝并追加审计，不产生目标状态或节点命令

#### Scenario: 自动动作独立审计
- **WHEN** SuperBot 在草案生成、确认后创建工单、工作区解析/租约/检查点、启动或替换会话时发出节点动作
- **THEN** append-only 审计记录 `actor_kind=superbot`、目标 ID、授权设备、所选节点/Agent/模型与命令/结果引用，不冒充确认设备或人工

#### Scenario: 澄清问题与回答签名读
- **WHEN** 目标暂停 `goal_clarification_required` 且 `clarifications[]` 保存问题，或用户补充回答后读取目标
- **THEN** 授权签名读返回目标视图中的 `clarifications[]`（问题与已提交回答）；范围外仍返回 `node_out_of_scope`，viewer 可读不可写；对外推送 8 字段投影不包含澄清问题或回答原文

#### Scenario: 只读范围与拒绝审计
- **WHEN** 活跃成员用签名读请求读取目标，或跨 Space、过期、viewer 写、读取节点范围外目标或不存在的 SuperBot 目标
- **THEN** 签名读仅返回与签发设备节点范围有交集的授权视图，范围外返回 `node_out_of_scope`，不存在的 SuperBot 目标返回 `not_found`；viewer 可读不可写；无效读/拒绝写返回稳定码并追加审计，审计表不可更新或删除

### Requirement: 只从节点可用 Agent 与已配置模型选择

SuperBot MUST 仅从当前签名 `ListAgents` 探测结果中选择节点位于解析后允许集合、节点 active、授权范围内、`installed && available && status=available`、具备 `session.start` 与 `session.send_prompt` 能力、模型标签非空且至少一个 `is_default=true`、`model_selection=cli_default` 的已装 Agent 及其默认模型；排除 fake。选择按请求/草案 `agent_preference`、默认模型 `id` 排序、授权节点排序确定性执行；`selected_model_label` 固定为所选 `is_default=true` 模型的 `id`（显示名仅界面用）；无默认标签的 Agent 不可选。无可用组合 MUST 暂停 `no_available_agent_model` 并提示配置本机 Agent CLI 或切换节点。

#### Scenario: 选择可用已装 Agent 与默认模型
- **WHEN** 解析后允许节点报告可用 Agent 与已配置默认模型且能力满足受管会话要求
- **THEN** SuperBot 按偏好/默认模型 `id`/节点排序确定性选择并记录节点、Agent、默认模型 `id` 与显示名；不使用未上报、非默认、无 `is_default=true` 标签、不可用或 fake 组合

#### Scenario: 无可用组合暂停
- **WHEN** 允许节点无 active 节点、Agent 未安装/未登录/不可用、不具备受管能力、模型标签为空/无 `is_default=true` 或仅有不可用或 fake 组合
- **THEN** 目标暂停 `no_available_agent_model` 并显示唯一主要下一步（在本机 Agent CLI 配置模型或切换节点），不创建草案、工单、Attempt 或会话

#### Scenario: 节点能力探测不读密钥
- **WHEN** 节点/CLI 环境含模型密钥哨兵并返回探测或错误输出
- **THEN** 选择结果、目标记录、提醒、审计与响应不含哨兵，不读取 Agent 配置文件或调用 Provider

### Requirement: 经节点已有 Agent 会话生成草案

选定组合后，SuperBot MUST 经注入的授权节点执行器，以既有签名 `session.start`（draft 绑定 Scenario，不含 cwd）与 `session.send_prompt` 在节点 `workspace_root` 内隔离只读草案目录运行已装 Agent 生成草案，不得回退到 daemon cwd；执行器设备须授权且节点命令记录 `Actor.Kind=superbot`；草案会话启动权威 `model_label` 不等于所选默认模型 `id` 时停止会话并暂停 `model_label_mismatch`。无执行器 `superbot_executor_unavailable`，越权按授权码，超时 `superbot_timeout`，请求工具审批 `agent_approval_required` 且不代批准；均暂停并给唯一下一步，不伪造草案。

#### Scenario: 经节点 Agent 生成草案
- **WHEN** 选定可用组合后 SuperBot 执行器提交签名 `session.start`（draft 工作区绑定）与 `session.send_prompt`
- **THEN** 节点在 workspace_root 内隔离只读目录创建受管会话并返回权威结果，不读取仓库或写 worktree；控制面解析输出草案并进入 `awaiting_confirmation`，节点事件与审计记录 `actor.kind=superbot`/`actor.id=goal_id`

#### Scenario: 草案会话模型标签不匹配
- **WHEN** 草案 `session.start` 权威返回运行会话但 `model_label` 不等于所选默认模型 `id`
- **THEN** 控制面 best-effort 按草案停止规则停止该会话并清理空沙箱（保留非空），目标暂停 `model_label_mismatch` 并给唯一主要下一步，不发送草案 prompt、不生成待确认草案、工单或 Attempt

#### Scenario: 草案会话不运行在 daemon cwd
- **WHEN** 节点处理带 `lemonade_workspace.mode=draft` 的受管 `session.start`，或绑定字段畸形/含调用方 `cwd`
- **THEN** 节点注入 workspace_root 内只读隔离 cwd，不返回该路径；畸形或冲突返回 `invalid_payload`/`invalid_state`，不调用适配器、不回退 daemon cwd；草案 stop 终态后 best-effort 清理空沙箱目录并保留非空目录

#### Scenario: 无执行器或执行器未授权
- **WHEN** 控制面没有注入节点执行器，或执行器设备不是 active owner/collaborator、范围不覆盖所选节点
- **THEN** 目标暂停 `superbot_executor_unavailable` 或相应授权稳定码并给唯一下一步，不生成草案、工单或会话

#### Scenario: 推理超时或请求工具审批
- **WHEN** 节点 Agent 回合超过有界超时，或回合请求工具审批
- **THEN** 目标分别暂停 `superbot_timeout` 与 `agent_approval_required`，不自动批准、不发送第二回合、不创建工单或伪造草案

### Requirement: 草案校验与不可信字段约束

草案 MUST 是节点 Agent 回合输出后由控制面严格校验的单个 JSON 对象（允许单个 `json` 围栏），拒绝未知字段、Provider/API Key 字段、重复字段与超界值；必须含标题、结构化目标、至少一条完成标准、至少一个 `{text}` 里程碑、至少一个 WorkspaceSpec root、非空 `allowed_nodes` 子集与非空停止条件，原始目标不变。请求已设预算/期限时草案只能省略或同值，否则 `goal_draft_invalid`；澄清字段非空时不得同现草案字段。

#### Scenario: 有效草案进入待确认
- **WHEN** Agent 输出符合严格 schema 的单个 JSON 草案，含完成标准、里程碑、WorkspaceSpec roots、非空允许节点子集与停止条件
- **THEN** 控制面保存原始目标原文与规范化草案、计算 `draft_digest` 并进入 `awaiting_confirmation`，不修改原始目标

#### Scenario: 无效、未知或越权草案
- **WHEN** Agent 输出非 JSON、多个对象、缺必需字段、roots 为空或超出请求 `repo_roots`、里程碑/完成标准为空、停止条件为空、`allowed_nodes` 空/重复/超出解析集合、`autonomy_level` 宽于请求或含未知/Provider/API Key 字段
- **THEN** 目标暂停 `goal_draft_invalid` 并给唯一主要下一步，不创建工单或 Attempt

#### Scenario: 请求未提供 repo_roots 时草案 roots 仍安全校验
- **WHEN** 请求省略 `repo_roots` 且 Agent 草案的 `workspace_spec.roots` 含畸形、绝对或含 `..` 的 `path_prefix`、缺字段、超过 16 项或其他超限值，或 primary root 不唯一
- **THEN** 草案被拒绝并暂停 `goal_draft_invalid` 给唯一主要下一步，不生成待确认草案、工单或 Attempt；合法提议仍按 1..16 项同结构、上限、安全与唯一 primary 规则校验后使用

#### Scenario: 请求设置不被模型放宽或改写
- **WHEN** 请求设置了自主级别、预算、期限或停止条件，草案提出更宽自主级别、不同预算或不同期限、越权节点或清空停止条件
- **THEN** 校验拒绝越权/不同值/放宽字段并返回 `goal_draft_invalid`；确认时自主级别取更窄者、请求预算/期限为权威、停止条件合并去重保序且请求项不丢失、AllowedNodes 为解析后允许节点

#### Scenario: 需要用户补充信息与混合响应拒绝
- **WHEN** Agent 只输出非空 `clarification_question`，或同时输出 `clarification_question` 与任一草案字段
- **THEN** 仅澄清时暂停 `goal_clarification_required`、把问题追加到 Goal `clarifications[]` 并可由授权签名读返回，不创建工单；问题非空 ≤2000 字节且最多 8 项，超界/过多返回 `goal_draft_invalid`；混合响应返回 `goal_draft_invalid`

### Requirement: 确认草案创建工单与首个 Attempt

`superbot.goal.confirm` MUST 仅接受 owner/collaborator 签名命令，绑定 `goal_id` 与 `draft_digest`；仅 `awaiting_confirmation` 且摘要匹配可确认，不匹配 `goal_draft_changed`，状态不符 `invalid_state`。确认 MUST 事务前预分配 `ticket_id`/`spec_id`/`attempt_id` 并准备绑定这些 ID 的 `workspace.resolve`/`session.start` 完整签名信封；同一事务按 change 8 合法边创建 Ticket（open→ready→in_progress）、必填 `Slice` 的 queued Attempt，把 Goal 置 `starting`，持久化信封与 `ticket_created` 提醒；同一完整签名 envelope 重放返回同一 Ticket/Attempt 且不重复提醒，离线 `offline_write_paused`。

#### Scenario: 确认创建工单与 Attempt
- **WHEN** 授权用户确认 `awaiting_confirmation` 目标并提交匹配的 `draft_digest`
- **THEN** 同一事务按 open→ready 与 ready→in_progress 合法迁移并以预分配 ID 创建含原始目标、规范化草案、解析允许节点与请求权威字段的工单及首个 queued Attempt（Slice 引用里程碑/完成标准），Goal 进入 `starting`，持久化引用同一批 ID 的 resolve/start 签名信封，写确认与建单 CaseRecord，并写 `ticket_created:<ticket_id>` 提醒

#### Scenario: 草案已变化或不在待确认
- **WHEN** 确认摘要与当前草案不匹配，或目标处于 drafting、paused、active、starting 状态
- **THEN** 控制面分别返回 `goal_draft_changed` 与 `invalid_state`，不创建工单或 Attempt

#### Scenario: 确认命令幂等与鉴权
- **WHEN** 客户端以完全相同的完整签名 envelope（同一 `command_id`、载荷、actor、时间戳与签名）重试确认，或同 `command_id` 改时间戳/载荷/签名，或 viewer/已撤销/过期/范围外设备尝试确认
- **THEN** 完整签名 envelope 重放返回同一 Ticket/Attempt 且不重复建单、节点动作或 `ticket_created` 提醒；同 `command_id` 任一字段变化返回 `command_id_conflict`；未授权确认返回稳定拒绝码并审计，不创建工单或 Attempt

### Requirement: 启动会话、模型标签一致与节点权威确认

确认后 SuperBot MUST 复用 change 4 既有命令依次执行 `workspace.resolve`、带节点侧 worktree 绑定的 `session.start`、每仓库 `workspace.lease.acquire` 与 `workspace.checkpoint`；检查点游标经执行器 `GetSessionCursor` 取既有 `GetSnapshot` 权威会话流，释放/过期租约清理以 `GetLease` 权威 epoch 为准。只有权威终态会话 running、`model_label` 等于所选默认模型 `id` 且全部 lease active 后，才置 Attempt running、填充 `workspace_resolution_ref`/`lease_refs`、Goal active 并写 `session_started` 提醒，再发 prompt。`accepted` 不算完成；等待审批保持 active；prompt 失败/超时 paused 并保留 session。

#### Scenario: 工作区解析、绑定与租约先于 running
- **WHEN** 确认后节点权威完成 `workspace.resolve` 且 `session.start` 返回运行会话及匹配 `model_label`、全部 `workspace.lease.acquire` 成功
- **THEN** 节点在已解析 worktree 内运行会话，不暴露路径；控制面置 Attempt running 并填充 `workspace_resolution_ref`、`lease_refs`、`primary_session_id`，Goal active 并写 `session_started` 提醒，随后才提交目标 prompt

#### Scenario: 租约冲突或绑定失败不推进
- **WHEN** `workspace.resolve` 已权威成功但随后 start/lease 失败（`workspace.lease.acquire` 返回 `lease_conflict`/非 active），或 worktree 绑定未解析/越界，或 resolve/start/lease 终态失败或超时
- **THEN** Attempt 保持 queued 且 `workspace_resolution_ref` 与 `lease_refs` 均为空（resolve 成功本身不写 refs），控制面 best-effort 停止已启动会话、释放已取得租约并清理已释放 worktree（脏保留），Goal 暂停并给稳定码与下一步，不发 prompt 或伪造已启动提醒

#### Scenario: 启动确认先于目标 prompt 结果
- **WHEN** 节点签名 `session.start` 权威结果返回合法运行会话且 `model_label` 等于所选默认模型 `id`
- **THEN** 控制面在租约全部 active 后置 Attempt running、Goal active、写 `session_started` 提醒，然后发送目标 prompt；prompt 权威 `completed`+`waiting_input` 保持 active 并记录检查点，`accepted` 只等待终态

#### Scenario: accepted 回执不推进且启动失败暂停
- **WHEN** 节点仅返回 `accepted`/未确认运行会话，或节点不可用、Agent 不可用、启动结果失败或超时
- **THEN** `accepted` 不置 active/不产生“已启动”提醒；失败/超时保留 Ticket 与 queued Attempt，Goal 暂停并给稳定原因与重试/选择节点的唯一下一步

#### Scenario: 模型标签不匹配
- **WHEN** 节点 `session.start` 权威结果运行会话的 `model_label` 不等于探测所选默认模型 `id`
- **THEN** 控制面 best-effort 停止该会话、暂停 `model_label_mismatch`，不获取 lease、不发送目标 prompt

#### Scenario: prompt 等待审批保持 active
- **WHEN** 目标 prompt 权威终态为 `completed`+`waiting_approval` 或返回 `approval_id`，或正常完成为 `completed`+`waiting_input`
- **THEN** 正常完成与等待审批均保持 active 与 session、提交 `workspace.checkpoint` 并记录 `checkpoint_refs`；等待审批另写 `approval_required` 提醒，SuperBot 不自动批准

#### Scenario: prompt 超时短于租约 TTL 且不隐式续期
- **WHEN** 目标或替换 `session.send_prompt` 运行至有界超时上限（默认 ≤10 分钟，严格小于节点默认 15 分钟 lease TTL）或 lease 已过期/非 active
- **THEN** 控制面不调用 `workspace.lease.renew`，超时保留检查点/清理安全余量；prompt 终态后的 checkpoint 使用权威游标且处于当前 lease 有效期，lease 已过期/非 active 时按 `GetLease` 权威 state/epoch 清理或暂停保留 session/Attempt，不伪造检查点或成功

#### Scenario: 检查点记录权威会话事件游标
- **WHEN** prompt 到达权威终态后 SuperBot 准备提交 `workspace.checkpoint`
- **THEN** 执行器通过 `GetSessionCursor` 经既有签名 `GetSnapshot(stream_id=session_id, session_id=session_id)` 读取并返回非空游标 `session:<session_id>:<snapshot_seq>`（要求 stream ID 匹配且 `snapshot_seq>0`），检查点携带该权威游标并成功追加 `checkpoint_refs`；游标缺失/为 0/读取失败时不提交空或伪造游标，按检查点失败暂停并保留 session

#### Scenario: 释放或过期租约用 GetLease 权威 epoch 清理
- **WHEN** 释放租约返回 `completed`、`lease_not_active` 或 `stale_lease`，或租约已过期，随后需要 `workspace.cleanup`
- **THEN** SuperBot 通过签名 `GetLease` 读取权威租约视图，仅当状态为 `released`/`expired`/`revoked` 且 worktree/repo/session/attempt 匹配时以返回的当前 `epoch` 作为 `ExpectedEpoch` 提交 cleanup；`dirty_workspace` 或失败保留 worktree 与分支，租约仍 `active` 或 `GetLease` 失败/不存在时不提交 cleanup 并保留 worktree

#### Scenario: prompt 失败后保留会话待替换
- **WHEN** 目标 prompt 权威结果失败或超时且 session 已存在
- **THEN** Goal 由 active 置 paused、保留 session 与 running Attempt 并给下一步；`goal.retry` 返回 `invalid_state` 提示显式替换会话

### Requirement: 替换会话保留工单身份

`superbot.session.replace` 仅接受 owner/collaborator 对存在匹配 `from_session_id`、当前 Attempt 未终态、无进行中替换意图的 active/paused 目标提交；completed 或终态 Attempt、并发替换返回 `invalid_state`。SuperBot MUST 持久化替换意图并确定候选，经新 Attempt `workspace.resolve`、绑定 `session.start`、lease 与 prompt 权威终态（正常完成或等待审批）确认新会话，再权威确认旧会话停止；停止前失败清理新会话并保留旧状态，停止后进入不可回滚的 `committing`：旧 lease 维护 best-effort，最终提交幂等创建 queued→running 新 Attempt、旧 Attempt 迁 `cancelled` reason `replaced`、Ticket 身份不变、Goal active 并写 `session_replaced`。

#### Scenario: 替换成功跨节点或更换 Agent 模型
- **WHEN** 用户在 active 或 paused 目标上提交匹配 `from_session_id` 的替换命令且存在可用组合
- **THEN** 新 Attempt 经 resolve、绑定启动、lease、prompt 权威终态 `waiting_input` 与新 lease 检查点后，旧会话按旧 Attempt 节点权威停止或确认已 `exited`/`failed`/`not_found`；进入 `committing` 后旧 lease 检查点/释放/清理 best-effort（释放后以 `GetLease` 权威 state/epoch 判定，仅 released/expired/revoked 才以该 epoch cleanup，脏保留），最终事务创建 queued→running 新 Attempt 并填充 refs、旧 Attempt 迁 `cancelled` reason `replaced`、Ticket 身份/目标不变、Goal active 并写替换成功提醒

#### Scenario: 新会话等待审批仍可完成替换
- **WHEN** 新会话启动权威运行且标签匹配、lease 全 active，目标 prompt 权威终态为 `completed`+`waiting_approval` 或返回 `approval_id`
- **THEN** 视为新会话已启动，继续停止旧会话并在成功后原子更新 Attempt/Goal，同一事务分别写 `session_replaced` 与 `approval_required` 两条不同 `seq`/`event_id` 的提醒

#### Scenario: accepted、新会话失败或旧停止未确认保留旧状态
- **WHEN** 在进入 `committing` 之前，prompt 或 stop 只有 `accepted` 未达终态/超时，新会话启动/标签/lease/prompt 权威失败，或旧会话未被权威确认停止且仍存活
- **THEN** 不得进入 `committing` 或声称旧会话已停：best-effort 持久化并提交 `stop-new` 停止新会话、以 `GetLease` 权威 epoch 释放新 lease 并清理新 worktree（脏保留），保留仍存活的旧会话/旧 Attempt/Goal 原状态，写 `replace_failed` 提醒与稳定码，不声称替换成功

#### Scenario: 替换意图并发栅栏与持久化
- **WHEN** 目标已有 `status=in_progress` 的替换意图时，另一不同 `command_id` 的替换并发到达或而后重试
- **THEN** 受理事务通过 Goal `version` CAS 与 `superbot_replacements(goal_id) WHERE status='in_progress'` 唯一约束拒绝第二个替换，返回 `invalid_state` 且不递增 `replace_seq`、不发节点动作；首个替换的意图行持久化 phase、候选、provisional `new_attempt_id` 与逐步新权威引用，重复完整签名 envelope 只重放同一结果

#### Scenario: 终态替换意图释放栅栏且可再次替换
- **WHEN** 前一替换意图最终提交成功置 `status=committed`/`phase=committed`，或进入 `committing` 前失败且清理新会话动作全部权威完成置 `status=failed`/`phase=failed` 后，用户以新的 `command_id` 再次提交替换
- **THEN** 终态行不再匹配 `UNIQUE(goal_id) WHERE status='in_progress'`，受理事务以同一 Goal 下一个 `replace_seq` 创建新意图（主键 `(goal_id, replace_seq)` 按 Goal 独立递增）；清理结果未终态时保持 `status=in_progress` 并继续阻止新替换，两者均不重复创建旧意图的 Attempt 或会话

#### Scenario: 旧会话停止后最终提交失败与不可回滚恢复
- **WHEN** 旧会话已经权威确认停止并持久化 `committing` 后，最终本地提交事务失败或控制面重启
- **THEN** 不再回滚或保留旧会话，也不重新 start/stop 或创建第二会话；意图保持 `committing` 保存已持久化新引用，`control.Open`/后续对账幂等重试同一最终提交事务，成功前不写 `session_replaced`、不报告替换成功；重试成功后只创建一次 queued→running 新 Attempt 并将旧 Attempt 迁 `cancelled` reason `replaced`

#### Scenario: 无可用组合保留状态
- **WHEN** 替换时探测无可用组合
- **THEN** 返回 `no_available_agent_model`，Goal 保持原 active/paused 状态、旧会话与旧 Attempt 不变，写 `replace_failed` 提醒，不创建新 Attempt/会话/lease

#### Scenario: 替换错误或幂等
- **WHEN** `from_session_id` 不匹配、旧 Attempt 为 completed 或终态 failed/cancelled，或同一完整签名 envelope 或同 `command_id` 改字段重试替换
- **THEN** 不匹配/终态/并发返回 `invalid_state` 且不改变状态；同一完整签名 envelope 幂等返回同一结果，不重复创建 Attempt 或会话；同 `command_id` 任一字段变化返回 `command_id_conflict`

### Requirement: 进度汇报与提醒不编造

SuperBot MUST 只从权威状态变化或阻塞生成 `superbot_message` 提醒（`draft_ready`、`goal_paused`、`ticket_created`、`session_started`、`approval_required`、`session_replaced`、`replace_failed`），每条含 `reminder_kind`、对象标签、稳定 `state_hint`/`next_action`、`evidence_ref`、`space_label`、`occurred_at` 与持久 `seq`；按唯一 `emission_key` 去重并分配下一 `seq`，`event_id` 哈希含 `goal_id|reminder_kind|reason_code|seq`。同一事务多条提醒分配不同 `seq`，不互相覆盖或丢弃；`Goal.version` 每次已提交变更递增，重复暂停使用新 key/seq；对外推送仅投影 change 9 白名单 8 字段。

#### Scenario: 权威状态变化生成提醒
- **WHEN** 草案就绪、目标暂停、工单创建、会话启动、等待审批、替换成功或失败发生
- **THEN** 控制面生成含 `seq`/`event_id`、`reminder_kind`、对象标签、状态提示、唯一下一步、证据引用、`space_label` 与 `occurred_at` 的提醒，桌面与移动端经签名读可见

#### Scenario: 按 emission_key 与 seq 去重
- **WHEN** 状态同步、命令重试或重启对账重复观察同一迁移/阻塞，或替换成功同时等待审批，或目标再次暂停
- **THEN** 同一 `emission_key` 复用已存 `seq`/`event_id` 只保存一条；替换同事务的 `session_replaced` 与 `approval_required` 各自分配连续不同 `seq`/`event_id` 且两条均保存；`Goal.version` 递增使重复暂停使用不同 `goal_paused:<version>`、`seq` 与 `event_id`

#### Scenario: 敏感内容与推送投影边界
- **WHEN** 节点/CLI 环境或 Agent 会话输出含模型密钥哨兵、assistant 长文本、工具输出、diff 或原始错误
- **THEN** 草案、提醒、目标视图、审计、缓存与响应均不含这些哨兵或内容；对外推送仅含 `event_id`/`event_type`/`space_label`/`object_kind`/`object_label`/`occurred_at`/`state_hint`/`next_action`，不含 `goal_id`/`ticket_id`/`reason_code`/`evidence_ref`

#### Scenario: 无厂商推送 SDK 不伪造送达
- **WHEN** 环境没有 APNS/FCM 厂商 SDK
- **THEN** 应用内提醒仍真实可读；平台推送沿用 change 9 显式不可用边界，不记录“已送达”或伪造投递成功

### Requirement: 统一状态词汇与极简 UX

桌面与移动端 MUST 共用中文 SuperBot 状态、原因、下一步、提醒与图标词汇，服务端填充标签/图标/状态语义；未知值 fallback 为“状态未知”，普通界面 MUST NOT 显示原始码、内部 ID、协议、租约、worktree、endpoint、mDNS、TXT、Noise 或密钥配置。桌面目标确认执行主流程 ≤ 2 步（说出目标、确认草案），移动端只读展示进展与提醒；异常只给一个主要下一步，状态不只靠颜色，安全/范围/权限确认单独计。

#### Scenario: 统一中文标签
- **WHEN** 目标处于任一状态或原因并渲染桌面/移动只读界面与提醒
- **THEN** 显示共享词典中的中文标签、图标与语义状态，未知值显示“状态未知”，不显示原始码或内部对象

#### Scenario: 主流程两步与移动端只读
- **WHEN** 用户从桌面输入目标到确认执行一次无阻塞目标，或从移动端查看同一目标进展
- **THEN** 桌面主流程为说出目标与确认草案两步，确认后自动展示工单与会话进展；移动端只读显示进展与提醒，无写操作入口

#### Scenario: 异常唯一主要下一步
- **WHEN** 目标因无可用组合、无效草案、超时、需审批、需澄清、执行器不可用或替换失败暂停/失败
- **THEN** 界面仅显示一个主要恢复动作（配置本机 Agent、重试、补充信息、处理审批或替换会话），不展示原始错误文本；状态同时有文字或图标

### Requirement: 离线暂停、重启恢复与确定性动作重放

控制面离线门暂停时写命令 MUST 返回 `offline_write_paused` 不落状态，签名读继续。所有节点动作（含普通 cleanup `stop` 与 `replace_stop_new`/`replace_stop_old`）MUST 在首次提交前持久化完整签名信封与确定性 command ID；结果未知时先按原 command ID 查询或原样重放同一信封，不重签同一 ID，不把 `accepted` 当完成；仅权威终态失败且无运行会话后允许新代次/新 Attempt 重试。重启恢复将遗留 `drafting`/`starting` 初始置 paused `superbot_interrupted`；对账确认 `session.start` 已权威运行且标签匹配时，用同一权威 `session_id` 继续完成缺失的确定性 lease 动作并置同一 Attempt/Goal active（不起第二会话），否则保持暂停待重试；并按持久替换意图 phase/status 恢复未决替换且不重复会话。

#### Scenario: 离线读写分离
- **WHEN** 控制面离线门暂停且已存在目标与提醒
- **THEN** 目标写命令返回 `offline_write_paused`，签名读仍返回既有目标、草案与提醒且不标为最新

#### Scenario: 重启中断安全恢复
- **WHEN** 控制面在草案生成、工作区解析、会话启动（含 start 已 running 但 lease 动作尚未持久化/全部 active）或替换中途重启
- **THEN** 遗留 drafting/starting 目标初始置 paused `superbot_interrupted` 并给重试下一步，不自动创建重复工单、Attempt、会话或 lease；未完成动作保留供对账；若对账确认原 `session.start` 已权威运行且标签匹配，则用同一 session_id 对尚未持久化或未 active 的仓库继续按原确定性 command ID 持久化并提交 lease，全部 active 后把同一 Attempt 置 running、填 refs、Goal active 并写 `session_started`（不起第二会话），任一 lease 失败走 stop/release/权威 epoch cleanup 并暂停；标签不匹配则停会话并暂停 `model_label_mismatch`；`superbot_replacements` 中 in-progress 意图按 phase/status 对账：`new_starting`/`new_ready` 未确认新成功则 stop-new/权威 epoch 释放清理并保持旧状态，进入 `committing` 前失败在清理权威完成后置 `status=failed`，`old_stopping` 先对账旧 stop，`committing` 幂等重试最终提交而不重新 start/stop 或创建第二会话

#### Scenario: 替换中途重启按意图恢复
- **WHEN** 控制面在替换阶段一、旧会话停止阶段或进入 `committing` 后崩溃并重启
- **THEN** `control.Open` 读取持久 `superbot_replacements` 行和已持久签名信封，先查询/重放未决动作并按 phase 推进（`old_stopping` 的 stop-old 未终态时按原 command ID 查询或原样重放原信封）；未确认旧会话停止前保留真实仍存活的旧会话状态，确认旧会话已停后只重试幂等最终提交；不因重启重复创建会话、lease 或 Attempt，不越过 in-flight 栅栏接受新替换

#### Scenario: 对账重放原始签名信封
- **WHEN** 节点命令提交后结果未知（仅 `accepted`、超时、断连或控制面重启），随后恢复对账
- **THEN** 控制面用持久化的原 command ID 与完整签名信封查询 `GetCommandResult`、`GetSession` 或原样重放；节点回放同一终态结果，不因重签时间戳触发 `command_id_conflict`，不重复创建会话、lease 或 Attempt

#### Scenario: 终态失败后的代次重试
- **WHEN** 节点权威终态明确拒绝/失败且经权威读确认无运行会话，用户重试被暂停的草案生成或会话启动
- **THEN** 控制面将原 queued 失败 Attempt（如有）合法取消，以新 `draft_run_seq` 或新 queued Attempt/新 generation 与新确定性 command ID 重试，先持久化完整签名信封再提交；已有 session 的 prompt 失败仍要求显式替换，不把缓存失败当成功

#### Scenario: 澄清回答与无效草案重试
- **WHEN** 草案回合已权威完成并暂停为 `goal_clarification_required`（保存问题）或 `goal_draft_invalid`（无未决动作且无运行会话），用户提交 `goal.retry`
- **THEN** 澄清暂停下缺失/空白 `clarification_answer` 保持暂停返回 `goal_clarification_required` 且不新开 run，超界/未知字段或非澄清原因附带回答返回 `invalid_payload`；有效回答写入 `clarifications[]` 最新未答条目，或对 `goal_draft_invalid`/超时/中断/权威终态失败后重试，在确认原动作终态且无运行草案会话后递增 `draft_run_seq`，以全新确定性 draft start/prompt/stop 命令 ID 重跑，原始 `raw_goal` 不变且 intake prompt 加入 `clarifications[]` Q/A 上下文；不重复旧动作或建单

#### Scenario: 节点或路径失败
- **WHEN** 节点不可达、Agent 不可用、协议错误、工作区绑定/路径失败或节点已撤销
- **THEN** 目标暂停并显示对应稳定码与唯一下一步（重试、选择其他节点或替换），不伪造进度或成功

### Requirement: 稳定错误码与一键下一步

每个 SuperBot 稳定错误或暂停码 MUST 有用户可读中文说明与唯一主要下一步；新增 `goal_draft_changed`、`no_available_agent_model`、`superbot_executor_unavailable`、`superbot_timeout`、`agent_approval_required`、`goal_draft_invalid`、`goal_clarification_required`、`model_label_mismatch`、`session_replace_failed`、`superbot_interrupted`，其中 `session_replace_failed` 仅用于无更具体映射的替换失败，已知原因保留其具体码；复用 change 1/6/7/8 码（含 `command_expired`、`request_expired` 与 workspace/lease 稳定码）。未知错误 MUST 给通用说明与重试/返回下一步，不显示原始错误文本。

#### Scenario: 每个稳定码有说明与下一步
- **WHEN** 表驱动检查所有新增码与复用的目标路径错误码（含 `command_expired`、`request_expired`、`lease_conflict`、`invalid_base_ref`）
- **THEN** 每个码映射到一个中文说明、一个图标/状态语义与一个主要下一步，桌面与移动端一致

#### Scenario: 替换失败码映射
- **WHEN** `superbot.session.replace` 因已知原因失败（如无可用组合、模型标签不匹配、租约冲突、超时、命令过期或状态非法），或因无更具体映射的替换/清理/对账失败
- **THEN** 已知原因返回对应具体稳定码，其余返回 `session_replace_failed`；两者均有中文说明与唯一主要下一步且不显示原始错误文本

#### Scenario: 未知状态或错误回退
- **WHEN** 响应包含词典未识别的状态或原因码
- **THEN** 界面显示“状态未知”与通用下一步，不显示原始状态码、堆栈或非授权错误文本

### Requirement: BYOK 与范围边界

lemonade MUST NOT 提供 Provider 或 API Key 配置入口、读取/保存/测试/同步模型密钥；SuperBot MUST NOT 直接调用 Provider API 或选择未上报/未配置/不可用的 Agent 或模型。委托执行、预算自动调度、子工单自动拆分、自动交付/验收与自动 merge/deploy/归档 MUST NOT 在本 change 实现；MUST NOT 修改 change 1–9 已冻结契约或伪造人工批准、人工签名或厂商推送送达。

#### Scenario: 无 Provider 与密钥路径
- **WHEN** 审查桌面/移动端入口、控制面 API、数据库与节点命令
- **THEN** 不存在 Provider/API Key 配置或模型密钥读写测试路径，SuperBot 只经节点 Agent 会话选择已配置模型标签，不新增节点命令/协议字段

#### Scenario: 不越过已冻结交付与授权门
- **WHEN** 目标确认并启动会话后进入交付或收到人工审批请求
- **THEN** 交付仍遵循 change 8（只有人工验收或明确策略通过才 delivered），审批仍由节点人工处理，SuperBot 不自动交付、不代批准、不合并或发布

#### Scenario: 不修改冻结的移动端与委托边界
- **WHEN** 检查移动端路由、change 1–9 冻结规格与委托监督请求
- **THEN** 移动端 SuperBot 保持只读与提醒且既有 out-of-scope 写仍被拒绝（在线 `unsupported_capability`、离线沿用 change 9 `offline_write_paused`）；委托执行、自动拆分与自动替换不在本 change 实现，不静默扩权
