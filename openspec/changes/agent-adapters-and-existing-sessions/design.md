# Design

## 边界与依赖方向

- `internal/adapter` 是纯端口包，只定义能力矩阵、请求/结果类型和可选扩展接口（探测、只读观察、恢复、审批继续、打断、恢复会话）。它不导入 `runtime`、`store`、`eventstore`、`command`、`approval`、`protocol` 或 SQLite。
- `adapters/codex`、`adapters/claude`、`adapters/opencode` 只依赖标准库、`internal/adapter` 与 `internal/domain`。适配器不接触节点数据库、事件日志或运行时锁；不写 CLI 的 SQLite/JSONL/配置目录。依赖边界测试覆盖 `internal/adapter` 与三个 `adapters/*` 包。
- `internal/runtime` 拥有会话、运行实例、审批、命令幂等、事件与权限；通过注册表按 `session.adapter` 选择适配器，并按 `session_incarnations.capabilities` 校验命令，不根据 Agent 名称推断能力。
- `internal/localapi` 只做 protobuf 转换；`cmd/lemonade-daemon` 只做参数解析与装配。新增读 RPC 复用 `Node.authorizeRead` 的签名读请求校验（角色、节点范围、撤销、有效期、快照有效性）。

## 适配器端口

能力位与线格式字符串固定为 12 项：

| 字段 | 能力字符串 | fake | codex | claude | opencode |
|---|---|---|---|---|---|
| SessionStart | `session.start` | true | true | false | false |
| SendPrompt | `session.send_prompt` | true | true | false | false |
| Pause | `session.pause` | true | true | false | false |
| Resume | `session.resume` | true | true | false | false |
| Stop | `session.stop` | true | true | false | false |
| Interrupt | `session.interrupt` | false | true | false | false |
| ApprovalInterception | `approval.intercept` | true | true | false | false |
| HistoryDiscovery | `history.discover` | false | true | true | true |
| LiveStream | `stream.live` | false | false | false | false |
| Fork | `fork` | false | false | false | false |
| Checkpoint | `checkpoint` | false | false | false | false |
| Probe | `probe` | false | true | true | true |

`stream.live` 能力字符串保留，但 change 3 没有适配器向客户端暴露实时增量流；Codex 适配器只在回合内部聚合 `item/agentMessage/delta` 与 `item/agentMessage`，实时流留给后续桌面/移动界面 change。`Capabilities.List()` 对 fake 保持既有 6 项集合与顺序（新能力默认 false 时不出现），避免改变 change 1–2 的既有断言与事件。`Supports(commandType)` 映射：`approval.resolve` 需要 `approval.intercept`；`session.interrupt` 需要 `session.interrupt`；`session.restore` 需要 `history.discover` 且 `session.resume`；`session.start`、`session.send_prompt`、`session.pause`、`session.resume`、`session.stop` 映射到同名能力位；其余返回 false。观察会话视图 `read_only=true`、控制能力列表为空；`restore_supported` 仅在适配器实现 `SessionRestorer` 且具备 `history.discover`、`session.resume` 时为 true。

新增类型：

- `ObservedSession{Adapter, NativeSessionID, Title, Summary, Cwd, Model, UpdatedAt, EventCount, Cursor, ReadOnly, Capabilities []string, RestoreSupported}`；`ReadOnly` 恒为 true，`Capabilities` 恒为空列表。
- `ObservedEvent{Seq, Kind, Role, Text, ToolName, ApprovalStatus, OccurredAt, Cursor}`；`Kind` 固定集合：`message.user`、`message.assistant`、`tool.call`、`tool.result`、`approval.settled`、`terminal.output`；`Seq` 从 1 连续递增；`Text` 单事件上限 64 KiB。
- `ObservedSessionDetail{ObservedSession, Events []ObservedEvent}`。
- `ModelLabel{ID, DisplayName, IsDefault}`；`ProbeResult{Agent, Version, Installed, Available, Status, ReasonCode, Capabilities, Models, ModelSelection, Restrictions}`；`Status` 固定为 `available`、`needs_auth`、`unavailable`、`not_installed`。
- `StartResult{Capabilities, NativeSessionRef, ModelLabel}`；`ToolRequest{ToolCallID, ActionKind, ActionSummary, CanonicalAction []byte}`；`PromptResult{AssistantText, Tool *ToolRequest}`。
- 可选接口（通过类型断言使用，不改变既有 `Adapter` 的 7 个方法）：

```go
type AgentProber interface {
    Probe(ctx context.Context) (ProbeResult, error)
}
type ObservedSessionSource interface {
    DiscoverObserved(ctx context.Context) ([]ObservedSession, error)
    ReadObserved(ctx context.Context, nativeSessionID string) (ObservedSessionDetail, error)
}
type SessionRestorer interface {
    RestoreSession(ctx context.Context, sessionID, observedNativeID string, scenario []byte) (StartResult, error)
}
type ApprovalDecisionRequest struct {
    SessionID, IncarnationID, NativeSessionRef string
    Epoch                                      uint64
    ToolCallID                                 string
    Decision                                   string // "approve" | "deny"
}
type ApprovalController interface {
    ResolveApproval(ctx context.Context, req ApprovalDecisionRequest) (PromptResult, error)
}
type SessionResumer interface {
    ResumeSession(ctx context.Context, req ResumeRequest) error
}
type ResumeRequest struct {
    SessionID, IncarnationID, NativeSessionRef string
    Epoch                                      uint64
    Scenario                                   []byte
    NewIncarnation                             bool
}
type Interrupter interface {
    Interrupt(ctx context.Context, sessionID string) error
}
```

- 受管适配器返回的 `Tool.CanonicalAction` 必填；运行时对非 fake 会话使用它计算审批输入哈希，为空返回 `agent_protocol_error`。fake 继续走 `Fake.CanonicalAction`，不使用适配器回退。

## 命令契约

既有 6 个命令不变；新增 2 个签名命令，沿用 `domain` 的二进制 `Value` 载荷编解码与命令结果 JSON：

- `session.restore`（`domain.CommandTypeSessionRestore = "session.restore"`）：
  - 载荷 `SessionRestorePayload{Adapter string, NativeSessionID string, Scenario []byte}`，字段号 1/2/3。
  - 目标 `node_id` 必填，`session_id` 与 `incarnation_id` 必须为空；前置条件 `epoch=0`、`state=""`、`expected_seq=0`。
  - 服务端生成新受管 `session_id`（`ses_...`）与首个 `incarnation_id`（`inc_...`），记录 `observed_source="<adapter>:<native_session_id>"`、`model_label`、`adapter_config=Scenario`。
  - 结果 JSON 字段：`command_id`、`status=completed`、`session_id`、`incarnation_id`、`state=running`、`epoch=1`、`capabilities`、`stream_id`、`native_session_ref`、`observed_source`、`model_label`、`adapter`。
- `session.interrupt`（`domain.CommandTypeSessionInterrupt = "session.interrupt"`）：
  - 载荷 `SessionInterruptPayload{}` 空结构体，字段号无。
  - 目标 `session_id` 必填；允许状态 `running`、`waiting_approval`。
  - 成功时递增 `control_epoch`，取消待审批，转换到 `waiting_input`；结果 JSON 字段：`command_id`、`status=completed`、`session_id`、`incarnation_id`、`state=waiting_input`、`epoch=<newEpoch>`、`stream_id`。
- 命令结果 JSON 在现有 `resultPayload` 上增加 `observed_source`、`model_label`、`adapter` 字段。

## Codex app-server 受管适配器

- 进程：每个受管会话一个 `codex app-server --listen stdio://` 子进程；启动后发送 `initialize`（`clientInfo.name=lemonade`、`clientInfo.version`、`capabilities.experimentalApi=true`），等待结果后发送 `initialized` 通知。JSON-RPC 按行分隔 JSON；请求 ID 单调递增；读取协程分发响应、通知与服务端请求，写入加锁。
- 会话配置 JSON（`Scenario`）：`cwd`、`model`、`approval_policy`（默认 `on-request`）、`sandbox`（默认 `workspace-write`）、`resume_thread_id`。`thread/start` 或 `thread/resume` 固定设置 `approvalsReviewer=user`，确保审批请求交给客户端而不是自动审查。
- `StartSession`：启动进程，`thread/start`，返回 `NativeSessionRef="codex:<threadId>"`、Codex 能力矩阵与线程响应中的 `model` 标签。
- `RestoreSession`：校验观察会话 ID 非空，启动新进程，`thread/resume` 指定 `threadId`，返回同一线程的原生引用与能力；恢复只通过显式 `session.restore` 命令触发。
- `SendPrompt`：串行化每个会话的操作；若进程不存在（daemon 重启后或暂停/等待输入后首次调用），先用会话的 `NativeSessionRef` 与配置启动新 app-server 并 `thread/resume` 原线程，再发送 `turn/start`，`input` 为 `[{"type":"text","text":...}]`；等待服务端审批请求或 `turn/completed`：
  - 审批请求方法覆盖 `item/commandExecution/requestApproval`、`item/fileChange/requestApproval`、`item/permissions/requestApproval` 以及旧版 `execCommandApproval`、`applyPatchApproval`。解析 `threadId`、`turnId`、`approvalId`/`callId`/`itemId`、`command`/`cwd`/`reason`/`fileChanges`/`permissions` 等字段，生成 `ToolCallID`（优先级 `approvalId` > `callId` > `itemId` > `codex-<requestId>`，避免共享 `itemId` 的多个审批回调冲突）、`ActionKind`（`command_execution`/`file_change`/`permissions`）、`ActionSummary`（有界、无密钥）和 `CanonicalAction`（`{method,params}` 的规范 JSON）。把服务端 JSON-RPC 请求 ID 与请求方法挂在待审批记录上，不自动响应。
  - 回合完成：汇总 `item/agentMessage/delta` 与 `item/completed` 中 `agentMessage` 的文本；`status=completed` 返回 `AssistantText`；`status=failed` 与 `status=interrupted` 统一返回 `agent_protocol_error`。
- 审批响应按请求方法映射（依据官方 `codex app-server generate-json-schema`）：

| 服务端请求方法 | approve | deny | pause/cancel |
|---|---|---|---|
| `item/commandExecution/requestApproval` | `{"decision":"accept"}` | `{"decision":"decline"}` | `{"decision":"cancel"}` |
| `item/fileChange/requestApproval` | `{"decision":"accept"}` | `{"decision":"decline"}` | `{"decision":"cancel"}` |
| `item/permissions/requestApproval` | `{"permissions":<原样回显 params.permissions>,"scope":"turn"}` | `{"permissions":{},"scope":"turn"}` | `{"permissions":{},"scope":"turn"}` 后发送 `turn/interrupt` |
| `execCommandApproval` / `applyPatchApproval` | `{"decision":"approved"}` | `{"decision":{"denied":{"rejection":"denied by user"}}}` | `{"decision":"abort"}` |

- `ResolveApproval`：按 `(sessionID, toolCallID)` 找到挂起的服务端请求，按上表发送响应；然后继续等待下一审批请求或回合完成，返回新的 `PromptResult`。下一审批请求可能复用 `itemId` 但有新的 `approvalId`，因此生成新的 `ToolCallID`。过期/重复/不匹配请求返回 `invalid_state`；发送失败返回 `agent_unavailable`。不得写入 `fake_effects`。
- `Pause`：若存在待审批请求按上表 pause 列响应，若有活动 turn 发送 `turn/interrupt`，保留进程与线程；若进程不存在（daemon 重启后）直接成功。`ResumeSession(false)`：进程存活时确认可用；进程不存在时启动新 app-server 并用原线程 `thread/resume`（同一运行实例重连）；`ResumeSession(true)` 启动新进程并 `thread/resume` 原线程，用于终态恢复；未实现 `SessionResumer` 的适配器回退调用 `Adapter.Resume`。
- `Interrupt`：发送 `turn/interrupt` 并等待响应，清理挂起的服务端审批请求；进程不存在时成功。`Stop`：尽力按 pause 列响应待审批、发送 `turn/interrupt`，随后发送 SIGTERM，超时后 SIGKILL，关闭管道并清理待审批记录；进程不存在时成功。`Close` 幂等终止所有子进程并等待读取协程退出。
- `Probe`：先执行 `codex --version` 解析版本；再启动 app-server 初始化并调用 `model/list`（`limit` 有界，默认 100），返回模型标签（`id`、`displayName`、`isDefault`）与限制 `["app_server_experimental"]`，`model_selection="cli_default"`。二进制不存在/执行失败返回 `not_installed`/`agent_not_installed`；初始化或 `model/list` 的 JSON-RPC 错误消息匹配（不区分大小写）`login`/`auth`/`not logged in` 时返回 `needs_auth`/`agent_not_logged_in`，其他失败返回 `unavailable`/`agent_probe_failed`。输出不含原始 stderr、环境变量或密钥。
- `DiscoverObserved` / `ReadObserved`：短生命周期 app-server 进程只调用 `initialize`、`thread/list`（`limit=100`）与 `thread/read`（`includeTurns=true`）；不调用任何写方法。`DiscoverObserved` 对最多 100 个线程逐个有界读取，总预算 5 秒，跳过读取失败或损坏的线程；线程 `id`、`name`/`preview`、`cwd`、`model`、`updatedAt`（秒或毫秒归一化为毫秒）映射为观察会话；`event_count` 为规范化事件数（上限 500），`cursor="codex:<threadId>:<seq>"`。`ReadObserved` 把 turns/items 规范化为 `message.user`、`message.assistant`、`tool.call`（命令/文件变更/MCP 工具）、`tool.result`、`terminal.output` 等事件，按 seq 编号，上限 500 条/4 MiB，不存在的线程返回 `not_found`。

## Claude Code 与 OpenCode 只读适配器

- `adapters/claude`：
  - 配置目录解析：`CLAUDE_CONFIG_DIR` 非空时使用该目录，否则 `$HOME/.claude`；只读扫描 `<config>/projects/*/*.jsonl`。跳过 `agent-*.jsonl` sidechain 文件与嵌套 `subagents` 目录；每个 JSONL 文件视为一个顶层会话，原生 ID 优先 `sessionId` 字段，否则文件名去后缀。扫描上限：最多 200 个文件/200 个会话、单文件 4 MiB 或前 2000 行、总时间预算 5 秒，损坏行跳过。
  - `Probe`：执行 `claude --version`、`claude agents --json --all`、`claude auth status`（仅解析 `loggedIn` 与 `apiProvider`，丢弃其余字段）。版本失败/二进制缺失为 `not_installed`/`agent_not_installed`；agents 命令失败为 `unavailable`/`agent_probe_failed`；auth status 失败/超时为 `unavailable`/`agent_probe_failed`；`loggedIn=false` 为 `needs_auth`/`agent_not_logged_in`；否则 `available`。模型标签来自有界扫描会话 JSONL 中 assistant 消息的 `model` 字段，以及 `claude agents --json --all` 条目中可选的 `model` 兼容字段，去重排序；不读取 `settings.json`、`auth.json`、keychain、环境密钥。限制 `["read_only_observation","no_blocking_hooks"]`，`model_selection="cli_default"`。不调用 `claude doctor`。
  - `DiscoverObserved`：合并 agents 列表与 JSONL 扫描，按原生 ID 去重，JSONL 内容优先于 agents 元数据；标题取 agents `name` 或首个用户文本（有界）；摘要取首个用户文本（有界）；cwd 取 `cwd` 字段；model 取 assistant 消息 model；`updated_at` 取最后时间戳（RFC3339 字符串或数值秒/毫秒，统一归一化为毫秒）；`event_count` 为规范化事件数（上限 500），`cursor="claude:<nativeID>:<seq>"`；`restore_supported=false`。
  - `ReadObserved`：解析对应 JSONL 行，规范化 `type=user`/`assistant` 文本、`tool_use` 为 `tool.call`、`tool_result` 为 `tool.result`、`permissionDecision` 字段为 `approval.settled`（`ApprovalStatus` 记录已结算值，绝不作为 `pending` 审批）；若 JSONL 缺失或为空且原生 ID 来自 agents 列表，尝试 `claude logs <id>`（5 秒超时、输出上限 4 MiB），把截断到 64 KiB 的输出作为单条 `terminal.output` 事件；会话不存在返回 `not_found`。事件上限 500 条，不修改任何文件。
- `adapters/opencode`：
  - `Probe`：执行 `opencode --version` 与 `opencode models`（每行一个模型标签，去重排序）。版本失败/二进制缺失 `not_installed`/`agent_not_installed`；models 命令错误消息匹配 `login`/`auth`/`not logged in` 时为 `needs_auth`/`agent_not_logged_in`，其他失败为 `unavailable`/`agent_probe_failed`；成功为 `available`。限制 `["read_only_observation"]`，`model_selection="cli_default"`。
  - `DiscoverObserved`：执行 `opencode --standalone session list --format json --max-count 100`（5 秒超时、输出上限 4 MiB），兼容数组、`{sessions:[]}`、`{data:[]}` 以及 v1/v2 字段名（`id`/`sessionID`/`sessionId`、`title`/`name`、`directory`/`cwd`、`model` 字符串或对象、`time.updated`/`updatedAt` 秒/毫秒/RFC3339 归一化为毫秒）；跳过子会话（存在 `parentID`/`parentId` 时只保留顶层）；`event_count` 为规范化事件数（上限 500），`cursor="opencode:<id>:<seq>"`，`restore_supported=false`。
  - `ReadObserved`：执行 `opencode --standalone session export <id>`（5 秒超时、输出上限 4 MiB），兼容 `messages`/`items`/`data` 数组及 `parts` 中的 `text`、`tool`（状态为工具结果，不作为待审批）、`reasoning` 等；`permission` 持久授权表不解释为当前审批；事件上限 500 条，游标 `opencode:<id>:<seq>`；不存在返回 `not_found`；不修改 OpenCode SQLite/配置。
- 两者均不实现受管控制方法，所有控制方法返回 `unsupported_capability`，`Capabilities()` 只声明 `history.discover` 与 `probe`。

## 运行时集成

- 配置新增 `Adapters map[string]adapter.Adapter`。内置 fake 始终注册且不可被覆盖；配置中空名称或 `"fake"` 项忽略，其余按名称注册。节点保存注册表，`session.start` 按 `SessionStartPayload.Adapter` 查找；未注册或能力不支持时拒绝 `unsupported_capability`。fake 路径保持既有事件、审批执行与 `fake_effects` 行为。
- `session_incarnations.capabilities` 存适配器返回的实际能力列表；后续命令使用 `adapter.CapabilitiesFromList(inc.Capabilities)` 校验。`session.start` 创建会话/运行实例、记录 `model_label`；`session.restore` 校验适配器实现 `SessionRestorer` 且具备 `history.discover` 与 `session.resume`，调用 `RestoreSession` 创建新会话 ID 与新运行实例，记录 `observed_source="<adapter>:<nativeID>"`，写入 `session.incarnation.created` 事件（含 `observed_source`）。
- 受管生命周期外部调用边界：适配器进程/JSON-RPC/CLI 调用 MUST NOT 在 SQLite 写事务内执行。受管 `session.start`/`session.restore`/`session.pause`/`session.resume`/`session.stop`/`session.interrupt` 采用两段提交：事务 1 完成鉴权、状态/前置条件校验并写入 `command.accepted` 与收件箱 accepted；释放写事务后在带超时的上下文调用适配器；事务 2 提交状态迁移、事件与命令终态。适配器调用失败时事务 2 将命令置为 failed（稳定错误码）且不迁移会话状态；`start`/`restore` 失败不插入会话/运行实例；若适配器已成功但事务 2 提交失败，`start`/`restore` 调用 `Stop` 补偿终止子进程，其他命令依赖重启恢复将未终态命令标记 interrupted。fake 继续在既有事务内同步执行，行为不变。
- 受管 `session.send_prompt`：事务 1 接受命令并写入 `command.accepted`；异步调用 `adapter.SendPrompt`；事务 2 校验 `(incarnation_id, epoch)` 与状态 `running`/`waiting_input`：
  - 返回 `AssistantText`：写入 `message.user`（content 可见性）与 `message.assistant.completed`，状态转 `waiting_input`，命令 completed，结果含 `assistant`。
  - 返回 `Tool`：写入 `message.user`；用 `Tool.CanonicalAction`（为空则失败 `agent_protocol_error`）计算 `input_hash`，状态转 `waiting_approval`，创建待审批并写 `approval.requested`，命令 completed，结果含 `approval_id`/`tool_call_id`/`state=waiting_approval`。
  - 适配器错误：命令 failed，映射稳定错误码（`agent_unavailable`、`agent_protocol_error`、`invalid_state`、`unsupported_capability`），会话状态保持不变；纪元/状态已过期时命令 interrupted 且不改变状态。
- 受管 `approval.resolve`：按 `sess.Adapter` 区分 fake 与受管。fake 保持现有 `approval.ResolveTx` + `ExecuteTx` 路径不变（deny 直接 `waiting_input` 且无执行；approve 写 `fake_effects`）。受管路径：
  - 事务 1 复用审批校验（不存在、非法决定、过期、旧纪元、状态不符、已解决冲突沿用既有拒绝码；相同决定幂等返回已完成结果且不重复调用适配器）；批准与拒绝都将审批置为对应终态、创建 queued execution、把会话从 `waiting_approval` 迁移到 `running`，写入 `command.accepted` 并返回 accepted（结果含 `execution_id`、`approval_id`、`decision`）。
  - 异步调用 `ApprovalController.ResolveApproval(decision)`（approve→接受响应，deny→拒绝响应，按 Codex 方法映射表）；事务 2 校验纪元与状态 `running`：
    - 返回 `AssistantText`：执行置 completed（deny 时 `result_code=denied`）；approve 写 `tool.started` 与 `tool.completed`（executed=true），deny 只写 `tool.completed`（executed=false）；写 `message.assistant.completed`；状态转 `waiting_input`；命令 completed，结果含 `assistant` 与 `execution_status=completed`。
    - 返回下一 `Tool`：执行置 completed（同上工具事件）；状态转 `waiting_approval`；按新 `ToolCallID`/`CanonicalAction` 创建新待审批并写 `approval.requested`；命令 completed，结果含新 `approval_id`、`tool_call_id`、`state=waiting_approval`。`approval_conflict` 时命令 failed 且不覆盖原审批。
    - 适配器错误：执行置 `skipped`、`result_code=<稳定错误码>`，状态转 `failed`，命令 failed（`agent_protocol_error`/`agent_unavailable`）。
    - 纪元/状态已变化（例如期间 pause/stop/interrupt）：执行置 `interrupted`，命令 interrupted，不改变当前会话状态。
  - 受管执行不写 `fake_effects`；审批与执行更新不留下半迁移状态。
- 受管 `session.pause`：允许 `running`/`waiting_input`/`waiting_approval`；调用 `adapter.Pause` 后事务 2 递增 `control_epoch`、转 `paused`、supersede 待审批、命令 completed；适配器失败则命令 failed 且不迁移状态。`session.resume`：`paused` 调用 `ResumeSession(false)`（或回退 `Resume(false)`）后事务 2 递增 epoch、转 `running`；`exited`/`failed` 调用 `ResumeSession(true)` 后创建新运行实例与 `session.incarnation.created` 事件并转 `running`；适配器失败则命令 failed 且不迁移状态。`session.stop`：调用 `adapter.Stop` 后事务 2 转 `exited`/`failed` 并取消待审批。`session.interrupt`：允许 `running`/`waiting_approval`，调用 `Interrupter.Interrupt` 后事务 2 递增 epoch、转 `waiting_input` 并取消待审批；适配器失败则命令 failed 且不迁移状态。
- 重启恢复：保持 change 1 `node-runtime` 语义，不重开契约。`recoverCommandsTx` 把 accepted/running 命令置 interrupted；`approval.RecoverTx` 把 queued/running 执行置 interrupted，把 `waiting_approval` 会话转 `waiting_input` 并递增 `control_epoch`、supersede 待审批；`paused` 与终态保持原状态，`running`/`waiting_input` 保持状态且不重放旧命令。受管子进程随 daemon 退出而终止；后续受管 `send_prompt`、`session.resume`（暂停态）在适配器内按 `NativeSessionRef` 懒启动新 app-server 并 `thread/resume` 原线程，终态 `session.resume` 创建新运行实例并 `thread/resume`。`Node.Close` 关闭实现 `io.Closer` 的适配器。
- 新增读 RPC 与读请求类型（沿用签名读请求校验与角色/范围/撤销/有效期规则，viewer 可读）：
  - `ListAgents`：`request_kind=list_agents`、`target_id=node_id`；返回按适配器名排序的探测结果（仅非 fake 适配器，fake 例外不出现）。各适配器探测并发执行，单适配器超时 8 秒；未安装返回 `not_installed` 结果项而非 RPC 错误。
  - `ListObservedSessions`：`request_kind=list_observed_sessions`、`target_id=node_id`，可选 `adapter` 过滤；返回合并后的只读会话（按 adapter、native_session_id 排序）与失败适配器的稳定错误码（`agent_unavailable`、`agent_protocol_error`、`unsupported_capability`）。单适配器超时 10 秒；过滤未知或 fake 适配器返回 `unsupported_capability` 错误项。
  - `GetObservedSession`：`request_kind=observed_session`、`target_id="<adapter>:<native_session_id>"`；请求的 `adapter` 与 `native_session_id` 必须与 `target_id` 一致，否则 `invalid_read_request`；未知/ fake 适配器返回 `unsupported_capability`，不存在返回 `not_found`，单次超时 10 秒。
  - 观察会话不写入节点数据库，不能作为控制命令目标；针对观察会话标识的控制命令因不在 `sessions` 表按既有路径拒绝 `not_found` 且不产生副作用；受管会话缺少能力时拒绝 `unsupported_capability`。
- 新增稳定错误码：`agent_unavailable`、`agent_protocol_error`，两者均确定性映射 Connect `Unavailable` 并携带 `ErrorDetail{Code}`。

## 数据库与协议

- 节点迁移 v2：`ALTER TABLE sessions ADD COLUMN observed_source TEXT NOT NULL DEFAULT ''`；`ALTER TABLE sessions ADD COLUMN model_label TEXT NOT NULL DEFAULT ''`。迁移器按版本幂等执行，旧库升级后既有行默认空串。
- `SessionView` 增加 `string observed_source = 10; string model_label = 11;`。
- 新增 proto RPC 与消息（字段号固定）：
  - `rpc ListAgents(ListAgentsRequest) returns (ListAgentsResponse);`
    - `ListAgentsRequest{ReadRequest read_request = 1;}`；`ListAgentsResponse{repeated AgentView agents = 1;}`。
    - `AgentView{string agent=1; string version=2; bool installed=3; bool available=4; string status=5; string reason_code=6; repeated string capabilities=7; repeated ModelLabel models=8; string model_selection=9; repeated string restrictions=10;}`。
    - `ModelLabel{string id=1; string display_name=2; bool is_default=3;}`。
  - `rpc ListObservedSessions(ListObservedSessionsRequest) returns (ListObservedSessionsResponse);`
    - `ListObservedSessionsRequest{ReadRequest read_request=1; string adapter=2;}`；`ListObservedSessionsResponse{repeated ObservedSessionView sessions=1; repeated ObservedSourceError errors=2;}`。
    - `ObservedSourceError{string agent=1; string reason_code=2;}`。
    - `ObservedSessionView{string adapter=1; string native_session_id=2; string title=3; string summary=4; string cwd=5; string model=6; int64 updated_at=7; uint32 event_count=8; string cursor=9; bool read_only=10; repeated string capabilities=11; bool restore_supported=12;}`。
  - `rpc GetObservedSession(GetObservedSessionRequest) returns (GetObservedSessionResponse);`
    - `GetObservedSessionRequest{ReadRequest read_request=1; string adapter=2; string native_session_id=3;}`；`GetObservedSessionResponse{ObservedSessionView session=1; repeated ObservedEventView events=2;}`。
    - `ObservedEventView{uint64 seq=1; string kind=2; string role=3; string text=4; string tool_name=5; string approval_status=6; int64 occurred_at=7; string cursor=8;}`。
- 客户端 SDK 增加对应三个方法，不改变既有 RPC 行为。

## 观察读取上限

- 所有 CLI/app-server 观察与探测调用都有上下文超时与输出上限：探测 8 秒/次，观察列表与详情 10 秒/次，子进程输出上限 4 MiB。
- Codex：`thread/list` 最多 100 条；每个线程读取受总 5 秒预算与 500 事件/4 MiB 上限约束。
- Claude：最多 200 文件/200 会话，单文件 4 MiB 或 2000 行，总预算 5 秒；`claude logs` 回退 5 秒/4 MiB，单事件文本 64 KiB。
- OpenCode：`--max-count 100`，export 500 事件/4 MiB。
- 所有观察事件单条文本上限 64 KiB；超出上限时截断并保留合法 UTF-8，不报错泄露原始内容。

## daemon 装配与验证

- `lemonade-daemon` 增加 `--codex-bin`、`--claude-bin`、`--opencode-bin`（默认 PATH 名称 `codex`、`claude`、`opencode`），创建并注册三个适配器；二进制不存在不导致启动失败，探测返回 `not_installed`。daemon 继承当前环境（包括用户已配置的 Agent CLI 环境），不读取或记录密钥。
- 验证采用分层：适配器包内测试使用协议兼容的假 `codex app-server`/`claude`/`opencode` 可执行程序与只读 JSONL 夹具（OpenCode 兼容性用 JSON 夹具测试，不修改真实 SQLite）；运行时测试使用测试受管适配器覆盖能力矩阵、审批继续/拒绝/连续、恢复、暂停/打断/停止与重启；E2E 用真实构建的 `lemonade-daemon` 二进制与假 CLI 可执行程序验证完整 RPC/命令/审批/停止/恢复/观察/探测流程与秘密边界，并对本机已安装 CLI 做隔离目录只读探测冒烟（不调用模型、不读取密钥）。

## 取舍

- 不把观察会话写入节点数据库：它们是实时只读投影，避免复制会话正文到节点存储；只有显式恢复后的受管会话才进入运行时事件日志。
- 不实现 Codex `fork`/`checkpoint` 与实时流：能力位显式 false，API/UI 可准确显示不支持，避免用 PTY 文本伪装可靠控制；实时流由后续界面 change 增加。
- 审批继续采用运行时异步执行而非在 SQLite 事务中等待外部进程，避免长事务和锁竞争；失败路径保持命令终态与会话状态一致。
- 受管生命周期命令采用“事务 1 accepted → 事务外适配器调用 → 事务 2 提交”的两段边界，fake 路径保持原同步事务行为，避免单写者数据库被外部进程阻塞。
