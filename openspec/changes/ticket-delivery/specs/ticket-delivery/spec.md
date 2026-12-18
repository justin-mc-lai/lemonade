# Spec Delta

## Purpose

把 change 1–7 已交付的节点运行时、会话适配、worktree 隔离、桌面视图、Space 授权与 SSH 接入接到一条可验收的目标工单闭环：工单稳定承载目标，可绑定一个或多个仓库目录并创建多个 Attempt；会话失败或替换不改变工单身份；评审看到来自真实 Git 与测试产物的提交、diff、测试与风险证据；只有明确人工验收或明确策略通过才能进入 `delivered`。本规格覆盖状态机、证据防伪造、授权门禁、极简 UX 与范围边界，不覆盖移动 UI、SuperBot 目标接收、SSH 执行与生产发布。

## ADDED Requirements

### Requirement: 稳定 TicketTarget 绑定多仓库目录

控制面 MUST 拥有 `TicketTarget`，其 `ticket_id`、`raw_goal`、`structured_goal`、`acceptance_criteria[]` 与 `WorkspaceSpec` 声明在工单生命周期内身份稳定。工单 MUST 通过 `WorkspaceSpec.roots[]` 绑定一个或多个仓库目录根：同一 `repo_id` 的多个目录根 MUST 共享一个 worktree 与一个写租约，不同 `repo_id` MUST 分别创建 worktree 与租约，具体落实 MUST 复用 change 4 的 `workspace.resolve` 与 `WorktreeLease` 契约。范围变化 MUST 写 append-only `scope_change` Case 记录并产生工单新版本，MUST NOT 静默覆盖目标或完成标准。`TicketTarget` MUST NOT 随 Session、Attempt、worktree 或节点变化而改变身份。

#### Scenario: 工单绑定 monorepo 多目录
- **WHEN** 工单的 `WorkspaceSpec.roots[]` 含同一 `repo_id` 的两个目录根
- **THEN** 节点按 change 4 解析为同一 worktree 与一个写租约，控制面只保存声明与引用

#### Scenario: 工单绑定多个仓库
- **WHEN** 工单的 `WorkspaceSpec.roots[]` 含不同 `repo_id`
- **THEN** 每个仓库分别创建 worktree 与租约，工单 `ticket_id` 与目标保持不变

#### Scenario: 会话失败不改变目标
- **WHEN** 某 Attempt 的 Session 失败、被替换或节点变化
- **THEN** `ticket_id`、`raw_goal`、`structured_goal`、`acceptance_criteria[]` 与既有 Case 记录不变，控制面只新增 Attempt 与证据

#### Scenario: 范围变化必须显式记录
- **WHEN** 用户或授权动作修改目标、完成标准或仓库目录范围，且工单不在 `review` 或终态
- **THEN** 控制面写入 `scope_change` Case 记录与工单新版本，过程进入审计，不静默覆盖原目标

#### Scenario: 评审中范围变化先退回
- **WHEN** 用户在 `review` 中要求修改范围
- **THEN** `ticket.update_scope` 以 `illegal_transition` 拒绝；先由 `review.decide` 以 `reject`/`request_changes` 退回 `in_progress` 或 `blocked`，更新范围后创建新 Attempt 与 bundle 并重新评审

### Requirement: 多 Attempt 生命周期与复用会话/工作区契约

控制面 MUST 允许同一工单创建多个 `Attempt`，包括并行、失败重试、取消与会话替换；每个 Attempt MUST 引用工单的 `milestone_id` 或 `acceptance_criteria[].criterion_id` 作为本次目标切片。Attempt 状态 MUST 为 `queued`、`running`、`blocked`、`completed`、`failed`、`cancelled`，由控制面单一写者提交，且与 Session 状态分离。

#### Scenario: 创建并行 Attempt
- **WHEN** 同一工单创建两个引用不同验收条件的 Attempt
- **THEN** 控制面保存两个独立 `attempt_id`，工单身份不变

#### Scenario: 会话失败后替换
- **WHEN** Attempt 的 Session 失败
- **THEN** Attempt 进入 `failed`，控制面创建新 Attempt 并通过 change 3 的 `session.restore` 生成新 SessionIncarnation，不复用旧进程，不改动 `ticket_id`

#### Scenario: Attempt 完成不等于工单完成
- **WHEN** Attempt 的 Session 产出提交与测试产物并进入 `completed`
- **THEN** 工单状态不因该迁移直接进入 `delivered`，仍须证据包与明确验收

### Requirement: 复用 change 3 会话与 change 4 工作区契约

启动、恢复或替换 Session MUST 复用 change 3 的 `session.restore`、`session.interrupt` 与 `SessionIncarnation` 契约；解析工作区、获取/续期/释放租约和记录检查点 MUST 复用 change 4 的 `workspace.resolve`、lease 命令与 `workspace.checkpoint`，MUST NOT 建立第二条会话、租约或检查点语义。同一 worktree 只允许一个 `active` 租约，命令 MUST 携带与当前租约一致的 `expected_epoch`；子 Agent 继承父 worktree 与租约，不建立竞争租约。

#### Scenario: 租约冲突被拒绝
- **WHEN** 第二个 Attempt 对同一 worktree 请求新租约且已有 `active` 租约
- **THEN** 节点按 change 4 返回 `lease_conflict`，控制面不推进 Attempt 到 `running`

#### Scenario: 会话恢复创建新运行实例
- **WHEN** 恢复已有会话以推进 Attempt
- **THEN** 按 change 3 生成新 `SessionIncarnation`，不接管旧进程，工作区租约 epoch 保持一致

### Requirement: 证据来自真实 Git 与测试产物

证据收集 MUST 在节点真实工作树上执行，使用 change 4 解析的 `base_sha` 与当前 `head_sha`，并保存命令字符串、退出码、原始输出引用、捕获时间及每条引用的 SHA-256。`EvidenceBundle` MUST 包含 `bundle_id`、`generator`、`commit_evidence[]`、`diff_evidence[]`、`test_evidence[]`、`risk_evidence[]`、`checkpoint_refs[]`、`unresolved[]` 与 `integrity`；`generator` MUST 记录节点侧真实收集主体，不得作为 Agent 自报成功或人工验收的替代；控制面只保存摘要与引用，原始产物留在节点。

#### Scenario: 提交与 diff 证据生成
- **WHEN** Attempt 产出代码并请求生成证据
- **THEN** 节点执行真实 Git 只读命令（`git status --porcelain`、`git log <base_sha>..<head_sha>`、`git diff <base_sha>..<head_sha>`），保存退出码与输出引用，证据包记录 `base_sha`、`head_sha` 和命令

#### Scenario: 测试证据来自真实运行
- **WHEN** 生成测试证据
- **THEN** 每条记录含命令、退出码、起止时间与输出引用，只有 `exit_code=0` 才记为 `passed`，未运行记 `not_run`

### Requirement: 失败事实与不可伪造证据

提交与 diff 证据 MUST 来自实际 Git 只读命令，测试证据 MUST 来自实际运行命令。工作区脏、未合并提交、测试失败、命令失败或未覆盖的验收条件 MUST 作为失败事实写入 `risk_evidence[]` 或 `unresolved[]`，MUST NOT 被清理、忽略或改写为成功。任一引用缺失或摘要不匹配 MUST 阻止交付。

#### Scenario: 测试失败不被伪装
- **WHEN** 测试命令退出码非零
- **THEN** `test_evidence.status=failed`，对应风险项写入 `risk_evidence[]`，工单不得进入可交付评审通过状态

#### Scenario: 工作区脏保留事实
- **WHEN** `git status --porcelain` 显示未提交改动或存在未合并提交
- **THEN** 证据包记录 `dirty_workspace` 与对应仓库引用，控制面不清理工作区，不把该仓库标记为通过

#### Scenario: 证据引用不可伪造
- **WHEN** 任一 `output_ref`/`stats_ref` 缺失或与 `integrity.artifact_digests` 不匹配
- **THEN** 证据包停留在 `collecting` 或进入 `stale`，`delivery.submit` 以 `evidence_incomplete` 或 `evidence_digest_mismatch` 拒绝

#### Scenario: 不读取模型密钥
- **WHEN** 收集测试或日志证据
- **THEN** 证据包不包含 Provider、API Key、OAuth token 或模型请求正文，控制面与诊断中不保存这些信息

### Requirement: 明确人工验收或明确策略才进入 delivered

工单状态 MUST 为 `open`、`ready`、`in_progress`、`review`、`blocked`、`delivered`、`closed`、`cancelled`；其中 `delivered`、`closed`、`cancelled` 为终态，非终态 MUST 有明确出边，终态 MUST NOT 有出边。`review → delivered` MUST 当且仅当满足 `(decision=accept AND decider_kind=human) OR (decision=accept AND decider_kind=policy AND policy_explicitly_applicable)`，且决定绑定当前 `EvidenceBundle`。Agent 自报完成、Session 退出、Attempt `completed`、单独 `decision=accept` 或单独 `decider_kind=policy` MUST NOT 触发该迁移。

#### Scenario: 人工验收交付
- **WHEN** 评审者查看完整证据包后作出 `accept` 决定，`decider_kind=human` 且摘要匹配
- **THEN** 控制面写 ReviewDecision 与 append-only 审计，工单进入 `delivered`，记录 `accepted_by` 与 bundle digest

#### Scenario: 策略自动通过
- **WHEN** `decider_kind=policy`、`decision=accept`，工单在策略 scope 内，所有 `required_checks[]` 为真实通过，且无禁止信号
- **THEN** 控制面记录 `policy_id` 与 bundle digest，工单进入 `delivered`；不伪造人工签名

#### Scenario: 策略来源但非 accept 不交付
- **WHEN** `decider_kind=policy` 但 `decision=reject` 或 `request_changes`
- **THEN** 工单退回 `in_progress` 或 `blocked`，不进入 `delivered`，拒绝原因写入 Case 记录

#### Scenario: 用户主动结束目标
- **WHEN** 用户在非终态调用 `ticket.close` 并给出原因
- **THEN** 工单进入终态 `closed`，`closed` 表示保留完整 Case 记录但不表示交付成功，不写人工验收或交付成功记录

#### Scenario: 用户放弃目标
- **WHEN** 用户在非终态调用 `ticket.cancel` 并给出原因
- **THEN** 工单进入终态 `cancelled`，保留 Case 记录与证据引用，不写人工验收或交付成功记录

#### Scenario: 终态不可倒退
- **WHEN** 工单已为 `delivered`、`closed` 或 `cancelled`
- **THEN** 控制面以 `illegal_transition` 拒绝再次推进，续作通过新工单表达

#### Scenario: Agent 自报不能交付
- **WHEN** 唯一成功信号是 Agent 文本声明完成或 Session 正常退出
- **THEN** 控制面以 `review_required` 或 `policy_not_applicable` 拒绝交付，工单停留在 `review` 或 `in_progress`

#### Scenario: 拒绝或要求修改
- **WHEN** `ReviewDecision.decision=reject` 或 `request_changes`
- **THEN** 工单回到 `in_progress` 或 `blocked`，拒绝原因写入 Case 记录，可创建新 Attempt，不回写原 Attempt

#### Scenario: 评审退回后新证据重新评审
- **WHEN** 工单因 `reject`/`request_changes` 退回后生成新 bundle 并再次 `delivery.submit`
- **THEN** 工单重新进入 `review`，原 ReviewDecision 标记为 `superseded`，新 bundle 必须重新人工或策略验收，不能沿用旧决定

### Requirement: 评审绑定证据且策略显式

`ReviewDecision.evidence_ack_digest` MUST 等于被评审证据包的 `integrity.bundle_digest`；证据变化 MUST 生成新 `bundle_id` 并让原决定失效，旧 bundle MUST 保持 `stale` 且不被改写。`DeliveryPolicy` MUST 是控制面显式配置，列出适用 scope、可自动通过的验收条件、必需检查与禁止信号；禁止信号 MUST 至少包含 `agent_self_report`、`session_exit`、`policy_without_explicit_criteria`、`evidence_missing`。策略 MUST NOT 降低人工验收权，MUST NOT 授权合并主分支、生产部署、删除数据或读取密钥。

#### Scenario: 证据变化使决定失效
- **WHEN** 评审后证据包内容变化或摘要失效
- **THEN** 旧 bundle 保持 `stale` 且不被改写，生成新 `bundle_id` 的新 bundle 走独立 `collecting → ready`，原 ReviewDecision 标记为 `superseded`，必须重新评审才能交付

#### Scenario: 评审中第二份不同证据不被静默替换
- **WHEN** 工单处于 `review` 且已绑定 bundle A，`delivery.submit` 提交不同 `bundle_id` 的 bundle B
- **THEN** 控制面以 `bundle_stale` 拒绝，bundle A 与已有评审决定保留；先由 `review.decide` 退回后，bundle B 才能作为新候选提交并进入新评审周期

#### Scenario: 同一 bundle 重复提交幂等
- **WHEN** 工单处于 `review`，同一 `command_id` 提交已绑定的同一 `bundle_id`
- **THEN** 控制面返回当前评审状态，不创建新 bundle、新评审决定或新 Attempt

#### Scenario: 策略配置不完整
- **WHEN** 策略缺少 scope、自动验收条件或必需检查，或输入包含禁止信号
- **THEN** 控制面以 `policy_not_applicable` 拒绝自动通过，退回人工验收

### Requirement: 目标身份跨 Attempt 与会话保持稳定

控制面 MUST 保证会话失败、Session 替换、并行 Attempt、节点变化与 worktree 重建都不改变 `ticket_id`、目标、完成标准和已有 Case/证据引用。Attempt 失败或取消 MUST 只创建新的 `attempt_id`，MUST NOT 复活原 Attempt；并行 Attempt MUST NOT 绕过工单完成标准与最终验收。工单进入 `delivered` 或 `cancelled` 后 MUST 为终态，延续目标必须新建工单。

#### Scenario: 失败后新建 Attempt
- **WHEN** 原 Attempt 进入 `failed` 或 `cancelled`
- **THEN** 控制面创建新 `attempt_id` 并保留原 `ticket_id` 与全部证据引用

#### Scenario: 并行 Attempt 不绕过验收
- **WHEN** 一个并行 Attempt 产出完整证据而另一个仍失败
- **THEN** 工单只在完整证据包通过人工或策略验收后进入 `delivered`，不按任一 Attempt 单独宣告完成

#### Scenario: 终态不可倒退
- **WHEN** 工单已为 `delivered` 或 `cancelled`
- **THEN** 控制面以 `illegal_transition` 拒绝再次推进，续作通过新工单表达

### Requirement: 控制面命令、读请求与授权门禁

所有工单/Attempt/证据/评审写操作 MUST 使用 change 1 的 `CommandEnvelope` 与 `lemonade.command.v1` 签名域并按 `command_id` 幂等；读请求 MUST 使用 `lemonade.read-request.v1`。控制面 MUST 校验 Space 角色、节点范围、撤销版本、凭证有效期与前置状态，审计 MUST 与权威状态在同一事务 append-only 写入，不记录模型密钥。命令 MUST 至少包含 `ticket.create`、`ticket.update_scope`、`attempt.create`、`attempt.cancel`、`delivery.submit`、`review.decide`；读请求 MUST 至少包含 `ticket`、`attempt`、`evidence`、`review`、`delivery`。控制面 MUST 按 change 6 `OfflineGate` 在离线时暂停新工单、Attempt 创建、交付提交和其他全局写，并只在重连后按幂等键补齐。

#### Scenario: 命令幂等
- **WHEN** 同一 `command_id` 以相同签名和载荷重复提交
- **THEN** 控制面返回已存状态或终态结果，不重复创建工单、Attempt、bundle 或评审决定

#### Scenario: 角色或范围不足
- **WHEN** 操作者的 Space 角色、节点范围或撤销版本不满足要求
- **THEN** 控制面按 change 1/6 的授权拒绝语义拒绝，不写业务状态，不扩大权限

#### Scenario: 离线暂停全局写
- **WHEN** `OfflineGate` 处于 `degraded_offline`
- **THEN** 新工单、Attempt 创建与 `delivery.submit` 以 `offline_write_paused` 拒绝；已有会话、租约和直连查看继续，恢复后按幂等键补齐

#### Scenario: 节点拒绝越权操作
- **WHEN** 任一组件要求节点创建工单、推进 Attempt、触发交付或自动合并
- **THEN** 节点按 change 4 既有语义返回 `unsupported_capability` 并附本 change 稳定原因码，不写业务对象

### Requirement: 稳定错误码与一键下一步

控制面与界面 MUST 区分并展示 `ticket_not_found`、`scope_unchanged`、`attempt_not_active`、`evidence_incomplete`、`evidence_digest_mismatch`、`bundle_stale`、`review_required`、`policy_not_applicable`、`illegal_transition`、`offline_write_paused`，每个 MUST 有用户可读说明与唯一主要下一步。诊断 MUST 脱敏 `ticket_id`/`attempt_id` 之外的内部对象、协议状态、租约、worktree、endpoint 与模型密钥；远端输出 MUST 作为不可信数据，不用于拼接本地或远端命令。

#### Scenario: 错误码对应一步恢复
- **WHEN** 出现任一稳定错误码
- **THEN** 界面用用户词汇说明发生了什么、保留了什么，并只提供一个主要下一步（补充证据、查看失败、确认范围、等待重连或创建新 Attempt）

#### Scenario: 诊断不泄露内部信息
- **WHEN** 用户展开评审失败诊断
- **THEN** 默认界面与诊断不含协议、租约、worktree、票据、endpoint 或模型密钥；内部信息仅在折叠区且脱敏

### Requirement: 极简 UX 与界面风格门槛

普通界面 MUST 使用机器、项目、工单、会话、模型、设备、进展、风险、下一步等用户词汇，MUST NOT 出现协议、租约、票据、worktree、endpoint、`ticket_id`、`attempt_id` 或内部对象术语；内部信息只进折叠的「连接详情/诊断」且脱敏。4 步主流程 MUST 是从已有工单详情进入评审、验收或退回的用户可见流程，不把创建工单或启动 Attempt 计入这 4 步；创建工单和启动 Attempt 是各自独立的用户可见主流程，自动触发归后续 change 10，本 change 只保证手工评审入口可按 4 步完成。主流程 MUST 为 `4 个用户步骤`、`1 个新概念`（工单）和异常一键下一步；验收、范围、预算变化作为安全确认单独列出，不计入步数。评审面板 MUST 按提交、diff、测试、风险与遗留事项分组呈现证据。

#### Scenario: 四步完成评审与验收
- **WHEN** 用户从已有工单详情进入评审并作出决定
- **THEN** 主流程只要求查看目标与进展、评审证据、验收或退回、查看交付结果四个步骤，安全确认单独出现；创建工单和启动 Attempt 不计入这四步，自动触发归 change 10

#### Scenario: 一个新概念
- **WHEN** 用户首次进入工单详情
- **THEN** 只引入「工单」一个新概念并给出一句话解释，后续沿用 change 5 已有词汇

### Requirement: 界面状态与模型凭据边界

状态 MUST 使用 change 5 的共享字典 `loading`/`empty`/`offline`/`in_progress`/`success`/`failure`/`stale`/`unsupported`，颜色 MUST NOT 是唯一区分手段。lemonade MUST NOT 提供 Provider 或 API Key 配置入口，MUST NOT 读取或存储模型密钥。

#### Scenario: 评审证据分组可见
- **WHEN** 用户打开评审面板
- **THEN** 提交、diff、测试、风险与遗留事项分组展示，每条证据标注来源与通过/失败状态，颜色不是唯一区分

#### Scenario: 无 Provider 入口
- **WHEN** 用户浏览普通界面与设置
- **THEN** 找不到 Provider 或 API Key 配置入口，界面与证据不读取、不保存模型密钥

### Requirement: 范围与平台边界

本 change MUST 只交付规格，MUST NOT 实现代码、修改 roadmap、写 approvals、归档、合并主分支或发布生产。移动 UI（change 9）、SuperBot 目标接收（change 10）、委托监督（change 11）、SSH 执行（change 7）、合并/部署/删除/密钥访问均不在本 change 范围。BYOK 模型配置留在原 Agent CLI，本 change 不新增 Provider/API Key 入口、不读取或存储模型密钥。本 change MUST 消费 change 3/4 的会话与 worktree 契约，MUST NOT 修改其 requirement。

#### Scenario: 规格阶段边界
- **WHEN** 本 change 的规格包交付
- **THEN** 只包含本规格包与对齐矩阵，不产生业务代码、roadmap 状态变更、approval 记录、主 specs 更新或生产发布

#### Scenario: 范围外能力不在本 change
- **WHEN** 请求移动 UI、SuperBot 目标接收、SSH 执行、生产发布或合并/部署/删除/密钥访问
- **THEN** 本 change 不实现这些能力，不伪造人工批准，不取得归档或发布授权

#### Scenario: 复用已冻结契约
- **WHEN** 实现后续引用会话或 worktree 行为
- **THEN** 必须调用 change 3/4 既有命令与状态机，不新增并行 lease、Session 或 checkpoint 语义，不修改其 requirement
