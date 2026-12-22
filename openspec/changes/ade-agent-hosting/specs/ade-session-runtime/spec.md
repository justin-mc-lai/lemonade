# Spec Delta

## Purpose

本规格定义 ADE 会话运行时：节点对会话、运行实例、进程、事件、审批、工作区与游标的单一所有权，统一控制桥，按能力声明的模型/权限切换，暂停/恢复/停止，以及把已有运行中会话接管为新 `SessionIncarnation` 的契约。它补充而非移除 change 1–3 的签名命令、幂等收件箱、单人写者与事务边界；其中“会话可控制范围”被本规格与 `agent-drivers` 的有效能力矩阵扩展，旧 change 3 的 Claude/OpenCode 只读恒 false 条款在此被替代。

## ADDED Requirements

### Requirement: 单一所有权与 SessionIncarnation 栅栏

节点 daemon MUST 是本地会话、`SessionIncarnation`、Agent 进程、事件日志、待审批、worktree 与原生游标的唯一写入者；控制面只拥有目标、工单、WorkspaceSpec、Attempt 与 SuperBot 状态；客户端只拥有界面缓存、草稿、设备密钥与句柄映射。每次启动、恢复、接管或需要新运行实例的切换 MUST 创建或引用具有唯一 `incarnation_id` 与递增 `epoch` 的 `SessionIncarnation`，旧实例、旧 epoch 的命令、审批与输出 MUST 被栅栏拒绝或丢弃。任何时刻同一原生会话最多只能有一个被节点认可的写入运行实例，MUST NOT 存在双写者。

#### Scenario: 接管或恢复后旧 epoch 失效
- **WHEN** 会话从仓库实例 `inc_old`、`epoch=3` 接管为 `inc_new`、`epoch=4` 后，旧客户端提交基于 `epoch=3` 的发送或审批命令
- **THEN** 节点返回 `stale_epoch`，不调用 Driver 且不改变新实例状态；旧实例的后续输出与审批请求不会进入当前会话的有效事件流

#### Scenario: 所有权边界
- **WHEN** 客户端或控制面试图绕过节点直接创建/修改本地会话进程、审批或 worktree 状态
- **THEN** 没有对应节点签名命令与收件箱记录的变更不会生效；控制面与客户端不成为本地会话状态真相源

### Requirement: 会话工作区引用字段

节点 MUST 为每个会话持久化可校验的工作区引用，而不是把启动时解析出的 `cwd` 当作永久事实：`requested_workspace_ref`（创建时用户选定的范围，含 `spec_id`、`ticket_id`、`attempt_id`、`roots_digest`、`isolation_preference`、`node_preference`；不含裸路径）与 `execution_workspace_ref`（节点权威解析结果，含 `node_id`、`workspace_id`、`worktrees[{worktree_id, repo_id, base_sha, head_sha, tree_sha, branch}]`、`lease_ids`、`cwd_handle`、`verified_at`；跨节点读模型不含裸路径）。`SessionIncarnation` 出生时 MUST 快照 `workspace_generation` 与 `lease_epoch`。

#### Scenario: 创建时选定与节点解析分别保存
- **WHEN** 用户选定主 checkout 创建会话，节点按隔离策略解析出独立执行位置
- **THEN** `requested_workspace_ref` 与 `execution_workspace_ref` 分别保存且可不同，跨节点读模型不出现原生绝对路径

### Requirement: 会话工作区绑定字段

节点 MUST 为每个会话持久化 `workspace_binding`：`binding_id`、`generation` 单调递增、`status`、`lease_epoch`、`control_epoch`、`last_confirmed_at`、`drift_reasons` 与 `rebind_count`。这些字段用于把意图日志与执行现场关联，并作为写命令 generation 前置条件与漂移报告的权威来源。

#### Scenario: 正常隔离不是漂移
- **WHEN** 会话创建时选定主 checkout，节点按隔离策略解析出独立执行位置，且该位置通过复核
- **THEN** `requested_workspace_ref` 与 `execution_workspace_ref` 同时保留且可不同，界面双列展示并标明“已隔离（正常）”；不标 stale、不暂停写操作

### Requirement: 会话工作区绑定三态与漂移事件

`workspace_binding.status` MUST 是 `bound`（执行位置可信）、`stale`（最后已知执行现场不再可信，只读）、`rebind`（用户显式确认重绑中）三态之一，或 `unbound`/`archived`/`forked` 终态；`stale` 表示执行现场不可信，MUST NOT 等同于“工作区不存在”或“会话失败”。漂移原因至少包括路径漂移、分支/base ref 漂移、仓库集合漂移、机器/节点漂移、占用/租约漂移与会话跨工作区引用漂移。每次绑定确认、漂移检测、重绑与分叉 MUST 发出 `workspace.binding.verified` / `.drift_detected` / `.stale_marked` / `.rebind.accepted` / `.rebind.completed` / `.rebind.failed` / `.forked` 事件。

#### Scenario: 多次会话后原执行位置被清理
- **WHEN** 会话创建时选定主 checkout，节点隔离到独立位置执行；后续该独立位置被清理、改名或分支被切换，节点在恢复或命令前复核时发现不一致
- **THEN** 节点把 `workspace_binding.status` 置为 `stale`，记录 `drift_reasons` 与最后确认时间，保留最后已知摘要与 transcript 只读；不自动迁移、不静默改写 `requested_workspace_ref`，不发写命令到旧 `cwd`

### Requirement: 写命令的漂移前置栅栏

`session.send`、`session.pause`、`session.resume`、`session.interrupt`、`session.stop`、`approval.resolve`、`session.takeover` 与 `session.set_model`/`session.set_permission_mode` MUST 在 Driver 调用前校验 `(control_epoch, workspace_generation, lease_epoch)` 与绑定状态；不匹配或 `stale` 时 MUST 返回稳定错误码（`workspace_drift_detected`、`workspace_stale`、`workspace_missing`、`workspace_moved`、`workspace_base_changed`、`workspace_rebind_conflict`、`unsupported_rebind`）且不调用 Driver、不改变会话状态，并给出唯一下一步。

#### Scenario: stale 会话的写命令在 Driver 调用前被拒
- **WHEN** 位置不可信的会话收到发送、批准或接管命令
- **THEN** 节点返回 `workspace_stale` 或 `workspace_drift_detected`，Driver 调用次数为 0；读 transcript 与订阅仍可用，界面只提供「重新确认位置 / 另开新会话」下一步

#### Scenario: 占用/租约过期导致漂移
- **WHEN** 会话执行位置的写占用过期或被其他活动会话占用，节点在发送前复核
- **THEN** 节点返回 `workspace_rebind_conflict` 或 `workspace_stale`，Driver 调用次数为 0，绑定状态置 `stale`、写控件禁用，并给「重新确认位置 / 另开新会话」下一步

#### Scenario: 跨节点重连后节点不一致
- **WHEN** 会话在节点 A 创建并在节点 B 恢复，B 的 `execution_workspace_ref.node_id` 与绑定记录不一致
- **THEN** 节点返回 `workspace_moved` 或 `workspace_drift_detected`，不把 B 的本地路径当作原位置继续写入；状态置 `stale`、transcript 只读，给「重新确认位置 / 另开新会话」下一步

#### Scenario: 仓库集合或跨工作区引用漂移
- **WHEN** `roots_digest` 与 `requested_workspace_ref` 不一致，或会话的执行绑定被清除
- **THEN** 节点返回 `workspace_drift_detected` 或 `workspace_missing`，Driver 调用次数为 0，状态置 `stale` 并记录用户可读原因，不自动补绑到新的工作区集合

### Requirement: 工作区复核与显式重绑/分叉

节点 MUST 提供只读且签名授权的 `workspace.verify` 复核 requested 与 execution 并返回 drift report，MUST NOT 在读取路径或复核中自动修复绑定。恢复可信执行现场只有两条显式路径：`session.rebind_workspace`（`mode=reuse_current | node_isolated`，高风险二次确认，携带 `(control_epoch, workspace_generation, lease_epoch)` 前置条件，两段事务，运行中进程不得被静默改 `cwd`；`workspace.verify` 是复用原位置的前置只读复核）、`session.fork`（复制 transcript 到新 `session_id`，原会话保持只读/归档）。重绑或分叉成功 MUST 递增 `generation` 并使旧 generation 的命令、审批与 Driver 异步回调全部失效；失败 MUST 保留原真实终态、不产生半迁移或双写者。

#### Scenario: 显式重绑后旧指令失效
- **WHEN** 用户确认把 stale 会话重绑到新的节点隔离位置，节点复核通过并提交新 `execution_workspace_ref`
- **THEN** `workspace_generation` 递增、`status` 回到 `bound`、`last_confirmed_at` 更新；携带旧 generation 的发送/审批/回调返回 `workspace_drift_detected` 或 `stale_epoch`，历史 transcript 不丢、不重复

### Requirement: 统一控制桥与能力/状态校验

启动、发送、流式读取、审批、打断、暂停、恢复、停止、接管、模型切换与权限切换 MUST 全部通过节点签名命令契约与统一 Driver 桥进入节点收件箱；每条命令 MUST 校验签名、Space/角色/节点范围、会话能力、当前状态、`epoch`/`incarnation_id` 等前置条件与幂等键。外部 CLI/子进程/JSON-RPC 调用 MUST NOT 在 SQLite 写事务中执行，沿用“事务 1 accepted → 事务外调用 → 事务 2 提交状态与事件”的两段边界；失败时 MUST 清理已启动进程/临时资源，不留下半迁移会话或孤儿执行。

#### Scenario: 无能力或非法状态被拒
- **WHEN** 客户端向只声明只读能力的已有会话发送指令，或在 `waiting_input` 状态提交仅允许 `running` 的打断命令
- **THEN** 节点分别返回 `unsupported_capability` 或 `invalid_state`，不进入 Driver 调用，不产生会话状态变化或假成功

#### Scenario: 外部调用失败与事务提交失败
- **WHEN** Driver 启动/发送/审批继续/切换过程中进程退出或协议失败，或适配器成功但事务 2 提交失败
- **THEN** 前者命令进入稳定失败终态且不迁移会话状态或仅记录真实失败事件；后者终止已启动的受管子进程或由重启恢复标记中断，不暴露半创建会话

### Requirement: 受管生命周期：启动、发送、暂停、恢复、停止与打断

节点 MUST 按 Driver 声明执行受管会话生命周期：启动 MUST 校验场景/隔离目录与权限配置；发送 MUST 在有效状态把 prompt 交给 Driver 并记录真实结果、流式帧与状态；打断 MUST 通过官方操作终止当前回合并清理挂起审批；停止 MUST 终止节点拥有的子进程/会话资源并取消待审批；暂停 MUST 仅在 Driver 能保留原生上下文并保证旧输出不再生效时声明，否则 MUST 返回 `unsupported_capability`；恢复 MUST 区分同实例重连与终态新实例，后者创建新 `incarnation_id`。节点 MUST NOT 终止不属于自己的外部进程，除非走本规格显式接管协议且官方接口允许。

#### Scenario: 正常生命周期与流式事件
- **WHEN** 可用 Driver 会话被启动、发送 prompt，期间输出增量并遇到审批，随后批准、暂停、恢复并停止
- **THEN** 节点按顺序记录命令接受、流式/消息事件、审批请求、结算与状态变化；流式帧不进入持久业务事件正文，最终消息、工具/审批结果与终止状态完整可追溯；停止后无节点拥有的遗留子进程

#### Scenario: 暂停能力未声明
- **WHEN** 某 Driver 无法原生保留上下文或无法保证暂停后旧输出不生效
- **THEN** 会话不声明 `session.pause`，暂停命令返回 `unsupported_capability`；界面只提供可用的打断/停止或切换方案，不把本地标志位伪装成暂停

### Requirement: 运行中已有会话接管预检与安全边界

`session.takeover` MUST 仅对 Driver 声明 `session.takeover` 的会话可用；节点 MUST 在变更任何状态或进程前执行官方预检，确认原生身份、当前运行归属、官方 attach/handoff 可用性与工作区/租约条件。预检通过后节点 MUST 先获取独占控制租约并栅栏旧 epoch；若 Driver 未声明、会话由不可协调的外部进程占用、状态不确定或租约冲突，MUST 返回稳定原因（如 `unsupported_capability`、`takeover_busy`、`takeover_unsafe`、`lease_conflict`）且不做状态或进程变更，并给出唯一下一步。节点 MUST NOT 未经确认杀死未拥有的外部进程、隐式 fork 或创建并行写实例。

#### Scenario: 不支持、忙或租约冲突保持原状
- **WHEN** 目标 Driver 未声明 `session.takeover`，或官方预检报告外部运行中、状态不确定或工作区租约被占用
- **THEN** 节点返回对应稳定错误，不创建新 incarnation、不停止外部进程、不修改原会话；界面显示真实原因和唯一下一步（如等待本机进程结束或在本机 Agent CLI 操作），不出现假接管成功

### Requirement: 接管前的工作区漂移预检

接管预检 MUST 校验 `expected_workspace_generation` 与 `workspace.verify` 结果；若会话绑定为 `stale` 或检测到漂移，MUST 返回 `workspace_drift_detected` / `workspace_stale`，不停止外部进程、不创建新 incarnation，只给「重新确认位置 / 另开新会话」下一步。

#### Scenario: 接管时工作区已漂移
- **WHEN** 用户接管一个绑定为 `stale` 或 `expected_workspace_generation` 与节点当前 generation 不一致的会话
- **THEN** 节点返回 `workspace_drift_detected` 或 `workspace_stale`，不停止外部进程、不创建新 incarnation；界面显示“需先重新确认位置”且接管按钮禁用，原会话保持只读

#### Scenario: 并发接管只有一个获得控制租约
- **WHEN** 两个客户端几乎同时为同一运行中会话提交 `session.takeover`
- **THEN** 只有一个请求获得控制租约并进入预检/执行，另一个在未变更任何进程或状态前返回 `takeover_busy`；重复的同一命令 ID 保持幂等，不创建第二个实例

### Requirement: 运行中已有会话接管执行与上下文连续

预检与控制租约通过后，节点 MUST 经官方 attach/handoff，或在停止节点拥有的旧实例使其进入真实终态后，以官方 resume/load 在新 `SessionIncarnation` 中恢复同一原生会话上下文；节点 MUST 递增 epoch 与 `workspace_generation`、栅栏旧命令/审批/输出，并记录接管前后关系与真实事件。新实例 MUST 保持历史连续且不重复、可立即继续发送 prompt；接管使用的工作区 MUST 明确选择原工作区或节点管理的隔离工作区，并遵守既有 worktree 单写租约；若复用原工作区，必须先通过 `workspace.verify` 且用户确认，不静默接受已漂移的位置。执行阶段失败 MUST 清理临时进程/连接，不产生 active 新 incarnation 或半迁移状态，并如实记录旧实例终态与下一步。

#### Scenario: 受支持的运行中会话接管并继续
- **WHEN** 运行中的会话来自节点拥有的旧 incarnation，或 Driver 官方 handoff/attach 预检通过且无租约冲突，用户确认接管
- **THEN** 节点创建新 `incarnation_id` 并递增 epoch，旧实例命令/审批/输出被栅栏；新实例恢复同一原生会话历史，历史连续无重复，用户可立即发送新 prompt 并看到连续上下文，记录 `session.takeover.started/completed`（或等价事件）与前后关系

#### Scenario: 接管执行失败不留半状态
- **WHEN** 官方 resume/load 失败、Driver 进程退出或事务 2 提交失败
- **THEN** 节点终止已启动的临时进程/连接，不产生 active 新 incarnation、不暴露半迁移会话；若节点拥有的旧实例已真实停止则记录其终态与接管失败，不显示运行中，并给出重试/只读/本机 CLI 的唯一下一步

### Requirement: 审批拦截与权威结算

待审批 MUST 只来自 Driver 通过官方实时控制通道发起的权限请求；节点 MUST 为每条请求绑定 `(session_id, incarnation_id, control_epoch, tool_call_id)`，保存规范动作摘要与字节哈希。批准/拒绝/暂停 MUST 经签名 `approval.resolve` 命令由节点判定与调用 Driver 官方响应；审批决定与工具执行结果 MUST 分开记录，客户端/其他设备只有在收到节点权威终态后才显示已处理。JSONL/数据库中的历史权限记录、Driver 自动规则或 PTY 文本 MUST NOT 生成 pending 审批。重复/过期/旧 epoch/动作变更审批 MUST 分别保持幂等或返回既有冲突/失效错误；适配器响应失败 MUST 进入真实失败终态并清理，不留半审批状态。

#### Scenario: 待审批与动作变更
- **WHEN** Driver 实时发出工具权限请求，节点转为 `waiting_approval` 并记录待审批；另一设备提交批准时规范动作字节未变
- **THEN** 节点幂等校验后经官方响应放行，记录 `approval.resolved`，实际工具完成后再记录执行结果，会话按 Driver 结果继续；若相同 `tool_call_id` 的动作字节已变化，则返回 `approval_conflict` 且不执行原动作

#### Scenario: 历史权限不是待审批
- **WHEN** Claude JSONL 含 `permissionDecision` 或 OpenCode 存储含持久权限而当前 Driver 没有实时批准请求
- **THEN** 节点不创建待审批、不显示批准按钮，界面只把它作为已结算/工具信息展示

### Requirement: 模型与权限切换按声明能力执行

`session.set_model` 与 `session.set_permission_mode` MUST 仅在当前 Driver 和会话协商声明了对应能力时接受；模型标识 MUST 校验属于该节点最新探测的该 Agent 模型列表（或 Driver 官方返回值），权限模式 MUST 校验属于 Driver 白名单与允许范围。节点 MUST 通过官方控制请求执行切换，只在收到权威确认后更新会话视图、发出模型/权限变更事件；若官方协议只支持新建会话时指定，MUST 不声明运行中切换能力并返回 `unsupported_capability`。权限升级、危险沙箱或扩大自动批准范围 MUST 按高风险动作要求二次确认、记录审计并绑定有效 epoch；未经确认不得生效。

#### Scenario: 支持的模型切换在确认后生效
- **WHEN** Driver 声明运行中模型切换且客户端请求的模型属于节点最新探测列表，节点调用官方切换并收到成功确认
- **THEN** 节点记录切换事件并把会话视图中的模型标签更新为官方确认值；旧模型输出被 epoch/回合边界隔离，不混入新回合

#### Scenario: 不支持或高风险切换
- **WHEN** Driver 不声明运行中切换，或请求将权限模式升级为更宽权限而未完成高风险确认
- **THEN** 分别返回 `unsupported_capability` 或待确认/拒绝结果且不改变运行实例；界面说明需新建会话或补充确认，不显示已切换

### Requirement: 重启恢复、离线与重试语义

节点 daemon 重启 MUST 沿用单写者恢复语义且不自动重放旧命令或已批准动作：在途命令置中断，`waiting_approval` 转 `waiting_input` 并递增 epoch、supersede 待审批，`paused` 与终态保持，节点拥有的旧子进程随退出终止，后续发送/恢复按 Driver 官方 `resume`/load 懒重连或创建新实例。离线时节点本地会话/审批/事件继续在节点内运行并按权限排队/拒绝远端命令；客户端重试 MUST 创建新命令 ID 而不是重放已失败终态，结果未知 MUST 标记未知并刷新权威状态，不得显示成功。

#### Scenario: daemon 重启后不重放并允许继续
- **WHEN** 受管会话在发送 prompt 或等待审批期间 daemon 重启
- **THEN** 旧命令与待审批被标记中断/superseded，旧已批准动作不重放；会话按恢复规则转为可继续状态，用户下一次发送或恢复时节点经官方接口重连同一上下文并继续，历史完整无重复

#### Scenario: 离线与未知结果
- **WHEN** 客户端命令提交时节点离线或提交后连接中断，重连后查询不到原命令结果
- **THEN** 节点/客户端不假设旧命令成功；UI 标记“结果未知”并刷新快照/订阅，重试生成新的幂等命令 ID，原命令如已执行仍按原 ID 幂等不重复执行

### Requirement: 节点拥有的工作区与隔离边界

节点 MUST 继续拥有工作区/仓库解析、隔离目录与 worktree 租约；受管启动、接管与恢复 MUST 由节点按场景分配或复用其拥有的隔离目录/worktree，客户端 MUST NOT 传入路径。节点 MUST 把用户选定的 `requested_workspace_ref` 与节点解析的 `execution_workspace_ref` 分开记录，禁止把裸路径作为跨节点身份；每次位置复核、重绑或接管复用 MUST 更新 `workspace_binding.generation` 与 `last_confirmed_at`。接管运行中已有会话时 MUST 明确选择并记录使用原工作区（只读/用户确认）或节点管理的隔离工作区，并遵守现有 worktree 单写租约；MUST NOT 静默改写用户现有 checkout 或绕过租约并发写入。无租约或解析失败 MUST 拒绝启动/接管并清理空目录。

#### Scenario: 接管与租约冲突
- **WHEN** 用户接管会话时目标工作区已有其他活动受管会话持有写租约，或节点无法解析工作区
- **THEN** 节点返回 `lease_conflict` 或 `invalid_state`，不启动新实例、不修改原会话，保留原工作区；只有租约可用或获得合法新隔离工作区后才继续接管
