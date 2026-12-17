# Spec Delta

## ADDED Requirements

### Requirement: 显式能力集合与会话能力校验

适配器 MUST 以显式能力集合表达实际支持的操作，能力字符串固定为 `session.start`、`session.send_prompt`、`session.pause`、`session.resume`、`session.stop`、`session.interrupt`、`approval.intercept`、`history.discover`、`stream.live`、`fork`、`checkpoint`、`probe`。会话 MUST 持久化并返回启动该运行实例的适配器实际能力列表，后续命令 MUST 按该列表校验，MUST NOT 根据 Agent 名称推断能力。

#### Scenario: 会话能力随运行实例返回
- **WHEN** 客户端读取会话视图或快照
- **THEN** 返回启动该会话的适配器实际能力列表，并与 `ListAgents` 中该适配器声明一致（fake 不在 `ListAgents` 中，但能力仍为既有 6 项）

#### Scenario: 命令按会话能力校验
- **WHEN** 客户端向某会话提交命令
- **THEN** 节点按该会话持久化的能力列表校验，而不是按适配器名称或当前默认值推断

### Requirement: 各适配器能力矩阵

fake 适配器 MUST 保持既有 `session.start`、`session.send_prompt`、`session.pause`、`session.resume`、`session.stop`、`approval.intercept` 集合与既有行为。Codex 受管适配器 MUST 声明 `session.start`、`session.send_prompt`、`session.pause`、`session.resume`、`session.stop`、`session.interrupt`、`approval.intercept`、`history.discover`、`probe`，`fork`、`checkpoint`、`stream.live` 为 false。Claude Code 与 OpenCode 适配器 MUST 只声明 `history.discover`、`probe`，所有控制能力为 false。

#### Scenario: 能力矩阵准确展示
- **WHEN** 客户端读取 `ListAgents` 或各适配器会话视图
- **THEN** fake 为既有 6 项；Codex 为上述 9 项且不含 `stream.live`/`fork`/`checkpoint`；Claude Code/OpenCode 只包含 `history.discover` 与 `probe`

### Requirement: 不支持操作拒绝与观察会话只读

受管会话缺少命令对应能力时 MUST 返回 `rejected` 且 `reason_code=unsupported_capability`，不改变会话状态或产生副作用；未注册或未声明 `session.start` 的适配器启动命令同样返回 `unsupported_capability`。观察会话 MUST 标记 `read_only=true` 且控制能力列表为空；`restore_supported` 仅在适配器实现恢复接口且具备 `history.discover`、`session.resume` 时为 true。观察会话不进入受管会话表，针对其标识的控制命令按受管会话查找拒绝 `not_found` 且不产生副作用。

#### Scenario: 对不支持的操作返回明确拒绝
- **WHEN** 客户端向受管会话提交其能力列表未声明的命令（如 `fork`、`checkpoint`）或使用未注册适配器启动会话
- **THEN** 节点返回 `rejected` 与 `unsupported_capability`，会话状态、事件流与外部进程均不改变

#### Scenario: 观察会话只读标记与不可控制
- **WHEN** 客户端读取观察会话列表或详情，或尝试把观察会话标识作为控制命令目标
- **THEN** 每项标记 `read_only=true`、控制能力为空、`restore_supported` 按适配器能力计算；控制命令被拒绝 `not_found`，不改变观察数据或受管会话

### Requirement: Codex 官方 app-server 协议与存储只读

Codex 适配器 MUST 通过官方 `codex app-server` 的 stdio JSON-RPC 控制会话，启动后 MUST 发送 `initialize`（含 `clientInfo`）并等待响应后发送 `initialized` 通知。受管会话 MUST 使用 `thread/start` 创建线程、`thread/resume` 恢复线程、`turn/start` 发送 prompt、`turn/interrupt` 打断、`model/list` 读取模型标签、`thread/list` 与 `thread/read` 只读观察已有线程。适配器 MUST NOT 解析 PTY 文本，MUST NOT 直接读写或修改 Codex 的 SQLite、JSONL 或配置存储。

#### Scenario: 初始化与线程方法
- **WHEN** Codex 适配器启动受管会话或观察已有线程
- **THEN** 先完成 `initialize`/`initialized` 握手，再调用对应 `thread/*`、`turn/*` 或 `model/list` 方法，不解析终端文本，不直接打开 Codex 私有存储

### Requirement: Codex 受管会话启动与发送 prompt

`session.start` 使用 `adapter=codex` 时 MUST 启动独立 app-server 子进程并设置 `approvalsReviewer=user` 与审批策略（默认 `on-request`），返回 `native_session_ref=codex:<threadId>` 及实际能力。`session.send_prompt` MUST 串行化同一会话操作，发送文本输入并等待首个服务端审批请求或回合完成；回合完成 MUST 汇总 assistant 文本并将会话转为 `waiting_input`；回合失败或被中断 MUST 以 `agent_protocol_error` 失败且不破坏状态机。

#### Scenario: 启动并发送 prompt 完成回合
- **WHEN** 客户端使用 `adapter=codex` 启动受管会话并发送 prompt，Codex app-server 返回 assistant 文本与 `turn/completed`
- **THEN** 会话保持 `running` 后转为 `waiting_input`，事件流写入 `message.user`、`message.assistant.completed`、状态变更与 `command.completed`，命令结果包含 assistant 文本，且子进程仍可继续下一次 prompt

### Requirement: Codex 会话停止、恢复、打断与暂停

`session.stop` MUST 终止活动回合并终止子进程、清理待审批；`session.resume` 在暂停态恢复运行，在终态 MUST 启动新进程并通过 `thread/resume` 恢复同一线程并创建新运行实例；`session.interrupt` MUST 发送 `turn/interrupt` 使会话回到 `waiting_input`；`session.pause` MUST 取消待审批并打断活动回合后进入暂停态。关闭节点 MUST 终止所有 Codex 子进程且不留下 goroutine 或子进程。

#### Scenario: 停止后恢复创建新运行实例
- **WHEN** 客户端停止受管 Codex 会话使其进入终态，随后提交 `session.resume`
- **THEN** 节点创建新的 `incarnation_id`，适配器启动新进程并 `thread/resume` 原线程，旧运行实例保持终态，新运行实例可继续发送 prompt

#### Scenario: 暂停与打断
- **WHEN** 客户端暂停或打断运行中的受管 Codex 会话
- **THEN** 适配器发送 `turn/interrupt`（暂停时并取消待审批），节点将会话转为 `paused` 或 `waiting_input` 并记录状态事件，旧纪元的审批与命令不能继续生效

#### Scenario: 关闭节点清理子进程
- **WHEN** 节点关闭时仍有活动的 Codex 受管会话
- **THEN** 适配器终止所有子进程并等待后台任务退出，不遗留孤儿进程或 goroutine

### Requirement: Codex 审批拦截与待审批记录

Codex 适配器 MUST 拦截服务端审批请求（至少覆盖 `item/commandExecution/requestApproval`、`item/fileChange/requestApproval`、`item/permissions/requestApproval` 及旧版 `execCommandApproval`、`applyPatchApproval`），MUST NOT 自动批准或拒绝。运行时 MUST 为每个审批请求创建绑定 `(incarnation_id, control_epoch, tool_call_id)` 的待审批记录，动作摘要与规范动作字节 MUST 来自该审批请求且不包含密钥；`canonical_action` 变化但 `tool_call_id` 相同 MUST 返回 `approval_conflict`。`tool_call_id` 优先使用唯一 `approvalId`，其次 `callId`、`itemId`，最后 `codex-<requestId>`。

#### Scenario: 拦截审批并创建待审批
- **WHEN** Codex 在回合中发送审批请求
- **THEN** 适配器挂起该请求并返回给运行时，节点创建待审批记录、写入 `approval.requested`、将会话转为 `waiting_approval` 并结束当前发送命令，适配器不自动决定

#### Scenario: 审批内容变化冲突
- **WHEN** 相同 `tool_call_id` 的审批请求规范动作字节发生变化
- **THEN** 节点返回 `approval_conflict`，不创建第二个待审批也不改变已存在审批

### Requirement: Codex 审批响应按方法映射

Codex 适配器 MUST 按官方 schema 为每类审批请求回传合法响应。命令执行与文件变更审批的 approve/deny/pause 分别回传 `{"decision":"accept"}`、`{"decision":"decline"}`、`{"decision":"cancel"}`；权限审批的 approve 回显请求的权限 profile 并设置 `scope=turn`，deny 与 pause 回传空权限 profile；旧版 `execCommandApproval`/`applyPatchApproval` 分别回传 `approved`、`denied`（含 rejection）与 `abort`。

#### Scenario: 命令与文件审批响应
- **WHEN** 适配器响应 `item/commandExecution/requestApproval` 或 `item/fileChange/requestApproval`
- **THEN** approve 回传 `{"decision":"accept"}`，deny 回传 `{"decision":"decline"}`，pause/cancel 回传 `{"decision":"cancel"}`

#### Scenario: 权限审批响应
- **WHEN** 适配器响应 `item/permissions/requestApproval`
- **THEN** approve 回传 `{"permissions":<原样请求 profile>,"scope":"turn"}`，deny 与 pause 回传 `{"permissions":{},"scope":"turn"}`（pause 后并发送 `turn/interrupt`），不发送 `decision` 字段

#### Scenario: 旧版审批响应
- **WHEN** 适配器响应 `execCommandApproval` 或 `applyPatchApproval`
- **THEN** approve 回传 `{"decision":"approved"}`，deny 回传 `{"decision":{"denied":{"rejection":"denied by user"}}}`，pause/cancel 回传 `{"decision":"abort"}`

### Requirement: 审批批准继续、拒绝与连续审批

受管审批的批准与拒绝 MUST 都在 `waiting_approval` 中把会话转为 `running` 并异步调用适配器：批准回传接受响应，拒绝回传拒绝响应，两者都继续等待下一审批请求或回合完成。返回 assistant 时转 `waiting_input` 并写 `message.assistant.completed`；返回下一审批时转 `waiting_approval` 并创建新待审批；受管路径 MUST 记录 `approval.requested`、`approval.resolved`、`tool.started`/`tool.completed` 等事件，MUST NOT 写入 `fake_effects`；fake 路径保持既有行为不变。

#### Scenario: 批准后继续执行
- **WHEN** Codex 在回合中发送命令执行审批请求，客户端提交 `approval.resolve` 且 `decision=approve`
- **THEN** 节点返回 accepted 并把会话转为 `running`，适配器回传接受响应，Codex 继续执行并返回 assistant 文本与回合完成，节点记录 `approval.resolved`、`tool.started`、`tool.completed`、`message.assistant.completed`，会话最终转为 `waiting_input`，命令结果成功且 `fake_effects` 不增加

#### Scenario: 拒绝后继续回合
- **WHEN** 客户端对受管审批提交 `decision=deny`
- **THEN** 节点返回 accepted 并把会话转为 `running`，适配器回传拒绝响应，Codex 继续回合并返回后续输出，节点记录 `approval.resolved`、`tool.completed`（executed=false）与 `message.assistant.completed`，会话转为 `waiting_input` 且不产生该动作的执行效果

#### Scenario: 同一回合连续审批
- **WHEN** Codex 在一个回合的第一次审批被批准后继续发送第二个审批请求
- **THEN** 节点为第二个请求创建新的 `approval_id` 并保持 `waiting_approval`，客户端可再次批准或拒绝，两个审批均按各自输入哈希与纪元校验

#### Scenario: fake 审批行为不变
- **WHEN** 客户端在 fake 会话上提交批准或拒绝
- **THEN** 批准走既有 queued execution 与 `fake_effects` 执行路径，拒绝直接回到 `waiting_input` 且不创建执行

### Requirement: 审批校验与适配器失败处理

重复命令与已解决审批 MUST 保持幂等；过期、纪元不匹配、状态不符或非法决定 MUST 沿用既有拒绝码。适配器回传决定失败时命令 MUST 以 `agent_protocol_error` 或 `agent_unavailable` 失败，执行记录置为 skipped 且会话转为 `failed`，不留下半迁移状态。异步继续期间纪元或状态已变化时，执行与命令置为 interrupted 且不改变当前会话状态。

#### Scenario: 无效决定沿用既有拒绝码
- **WHEN** 客户端提交过期、旧纪元、错误状态、非法决定或已解决审批的不一致决定
- **THEN** 节点返回 `stale_epoch`、`invalid_state`、`approval_expired`、`approval_not_pending` 或 `invalid_payload` 等既有稳定拒绝码，不调用适配器或改变已结算状态

#### Scenario: 适配器回传决定失败或期间状态变化
- **WHEN** 适配器回传审批决定时协议失败/进程退出，或异步继续期间会话被暂停、停止、打断
- **THEN** 前者命令以 `agent_protocol_error`/`agent_unavailable` 失败并把执行置 skipped、会话转 failed；后者执行与命令置 interrupted 且不改变当前会话状态

### Requirement: 三类 CLI 已有会话只读发现数据源

节点 MUST 能发现并只读查看 Codex、Claude Code、OpenCode 三类 CLI 的已有会话，观察会话 MUST 仅来自官方只读接口或有界只读私有存储，MUST NOT 修改 CLI 的 SQLite、JSONL 或配置目录。Codex MUST 通过 app-server 的 `thread/list` 与 `thread/read` 读取；Claude Code MUST 合并官方 `claude agents --json --all` 列表与配置目录 `projects/*/*.jsonl` 只读扫描（跳过 sidechain 文件），必要时以 `claude logs <id>` 读取只读输出；OpenCode MUST 通过官方 `opencode --standalone session list --format json` 与 `opencode --standalone session export <id>` 并兼容 v1/v2 数据形态。

#### Scenario: 发现三类 CLI 已有会话
- **WHEN** 客户端使用签名读请求调用 `ListObservedSessions`，本机存在 Codex 线程、Claude Code JSONL/后台会话与 OpenCode 会话
- **THEN** 响应按适配器返回只读会话元数据（原生 ID、标题/摘要、cwd、模型标签、更新时间、事件数、游标、`read_only=true`、空控制能力），不修改任何 CLI 存储

### Requirement: 观察会话元数据与事件归一化

观察会话 MUST 返回 `adapter`、`native_session_id`、`title`、`summary`、`cwd`、`model`、`updated_at`（毫秒）、`event_count`、`cursor`（`<adapter>:<nativeID>:<seq>`）、`read_only=true`、`capabilities=[]`、`restore_supported`。事件 MUST 按 `seq` 从 1 递增，`kind` 限定为 `message.user`、`message.assistant`、`tool.call`、`tool.result`、`approval.settled`、`terminal.output`；Claude `permissionDecision` 与 OpenCode 持久 `permission` 表 MUST 仅作为已结算结果，MUST NOT 当作待审批。

#### Scenario: 只读查看规范化事件
- **WHEN** 客户端调用 `GetObservedSession` 查看某一观察会话
- **THEN** 返回该会话元数据与按 `seq` 排序的规范化事件；Claude Code 的 `permissionDecision` 与 OpenCode 的持久授权显示为已结算或工具信息而非 `pending` 审批；文件与 SQLite 内容及 mtime 保持不变

#### Scenario: 时间与模型字段归一化
- **WHEN** Claude JSONL 的 `timestamp` 为 RFC3339 字符串，或 OpenCode 时间为秒、毫秒或 RFC3339
- **THEN** `updated_at` 统一归一化为毫秒时间戳；Claude 模型标签来自有界 JSONL assistant 消息及 agents 条目的可选 `model` 字段，不读取凭据文件

### Requirement: 观察读取有界与错误边界

观察与探测调用 MUST 有界：探测单适配器超时 8 秒，观察列表/详情超时 10 秒，子进程输出上限 4 MiB；Codex `thread/list` 最多 100 条且逐线程读取受 5 秒与 500 事件上限约束；Claude 最多 200 文件/200 会话、单文件 4 MiB 或 2000 行、总预算 5 秒；OpenCode `--max-count 100`、export 上限 500 事件/4 MiB；单事件文本上限 64 KiB。读取 MUST 跳过损坏数据；不存在返回 `not_found`，适配器失败返回稳定错误码且不泄露原始输出或密钥，单适配器失败不影响其他适配器。

#### Scenario: 适配器不可用或会话不存在
- **WHEN** 某 CLI 不可执行、协议失败、输出损坏或请求的观察会话不存在
- **THEN** 列表响应为该适配器返回稳定 `agent_unavailable`/`agent_protocol_error` 错误项且其他适配器结果不受影响；详情返回 `not_found` 或稳定错误码，响应与日志不含原始 stderr、会话密钥或模型凭据

#### Scenario: 超限数据被有界截断
- **WHEN** 某 CLI 会话包含超过上限的文件数、行数、事件数或单条文本
- **THEN** 适配器在时间/大小/数量上限内返回截断结果或跳过损坏数据，不阻塞节点、不耗尽内存、不修改源数据

### Requirement: 观察会话只读访问控制

`ListAgents`、`ListObservedSessions`、`GetObservedSession` MUST 沿用签名读请求校验（签名、Space、角色、节点范围、撤销、有效期与快照有效性），viewer 可读；未授权、越权、过期或已撤销 MUST 拒绝。`GetObservedSession` 的 `adapter`、`native_session_id` MUST 与 `target_id="<adapter>:<native_session_id>"` 一致，否则返回 `invalid_read_request`；未知或 fake 适配器过滤返回 `unsupported_capability`。

#### Scenario: 未授权与不一致目标被拒绝
- **WHEN** 未授权、越权、已撤销或签名无效的设备调用观察读接口，或请求字段与 `target_id` 不一致
- **THEN** 节点沿用签名读请求规则拒绝，观察会话不进入受管会话表且不能被控制

### Requirement: 已有会话显式恢复创建新运行实例

恢复已有会话 MUST 只能通过显式 `session.restore` 命令触发，载荷为 `adapter`、`native_session_id` 与可选 `scenario`，目标 `session_id`/`incarnation_id` 必须为空且前置条件为零；MUST 校验适配器实现恢复接口并具备 `history.discover` 与 `session.resume`；MUST 生成新受管会话 ID 与新 `SessionIncarnation`，记录 `observed_source="<adapter>:<native_session_id>"`，事件与结果返回该来源、`model_label`、`capabilities`、`native_session_ref` 与 `epoch=1`。Codex 恢复 MUST 启动新 app-server 进程并调用 `thread/resume` 指定原线程。

#### Scenario: 恢复 Codex 观察会话
- **WHEN** 客户端对存在的 Codex 观察会话提交 `session.restore`
- **THEN** 节点创建新的受管 `session_id` 与 `incarnation_id`，会话视图与创建事件包含 `observed_source=codex:<threadId>`，适配器通过 `thread/resume` 恢复线程并可继续发送 prompt

### Requirement: 恢复边界与失败清理

恢复不支持的适配器或观察会话 MUST 返回 `unsupported_capability`；观察会话不存在 MUST 返回 `not_found`；恢复失败 MUST 不留下半创建会话或运行实例，适配器已启动进程但提交失败时 MUST 终止子进程。恢复前观察会话 MUST 保持只读；恢复后原观察会话仍可只读查看，受管会话按适配器能力接受控制命令。

#### Scenario: 不支持恢复或会话缺失
- **WHEN** 客户端请求恢复 Claude Code/OpenCode 观察会话，或恢复不存在的观察会话
- **THEN** 节点分别返回 `unsupported_capability` 或 `not_found`，不创建会话、不改变事件流与观察数据

### Requirement: 本机 Agent 探测与模型标签上报

节点 MUST 通过 `ListAgents` 签名读接口上报本机 Codex、Claude Code、OpenCode 的安装状态、可用性、版本、实际能力、已配置模型标签（`id`、`display_name`、`is_default`）、模型选择方式与限制；探测 MUST 使用官方只读接口或有界白名单字段，每次请求 MUST 反映最新探测结果，不缓存假定可用的模型。状态 MUST 为 `available`、`needs_auth`、`unavailable` 或 `not_installed`，并带稳定 `reason_code`。

#### Scenario: 上报已安装 Agent 与模型标签
- **WHEN** 客户端调用 `ListAgents`，本机三类 CLI 可执行且官方只读接口成功
- **THEN** 返回每个 Agent 的版本、安装与可用状态、实际能力、模型标签、模型选择方式和限制；模型标签只来自官方接口输出且不包含任何密钥字段

### Requirement: 各 CLI 探测入口与状态映射

Codex MUST 使用 `codex --version`、app-server 初始化与 `model/list`；OpenCode MUST 使用 `opencode --version` 与 `opencode models`；Claude Code MUST 使用 `claude --version`、`claude agents --json --all`、`claude auth status`（仅解析 `loggedIn` 与 `apiProvider`）及有界观察模型标签。二进制缺失/版本失败映射 `not_installed`/`agent_not_installed`；Claude `loggedIn=false` 或 CLI 错误表明未登录/鉴权失败映射 `needs_auth`/`agent_not_logged_in`；其他官方命令失败或超时映射 `unavailable`/`agent_probe_failed`。探测 MUST NOT 调用 `claude doctor` 或任何模型 Provider API。

#### Scenario: 未安装、未登录或探测失败
- **WHEN** 某 CLI 二进制不存在、Claude Code `auth status` 返回 `loggedIn=false`、或官方只读命令失败/超时
- **THEN** 对应 Agent 分别返回 `not_installed`/`agent_not_installed`、`needs_auth`/`agent_not_logged_in`、`unavailable`/`agent_probe_failed`，其他 Agent 结果不受影响，daemon 继续运行

### Requirement: BYOK 与秘密边界

探测 MUST NOT 读取、复制、保存、输出或测试模型密钥、OAuth 凭据、API Key、`auth.json`、`settings.json` 或 keychain，MUST NOT 调用模型 Provider API 或发送模型请求；即使 CLI 在未解析字段或 stderr 中输出秘密哨兵，探测结果、事件、日志与错误 MUST NOT 包含该哨兵。lemonade MUST NOT 提供 Provider/API Key 配置、模型密钥存储、连通性测试或跨节点同步。

#### Scenario: 秘密不进入探测输出
- **WHEN** 测试夹具在 CLI 未解析字段、stderr、`auth.json`、`settings.json` 或环境变量中放置秘密哨兵
- **THEN** `ListAgents` 响应、观察会话响应、节点/适配器日志与错误均不包含哨兵，适配器源码不打开这些凭据文件，也不执行模型请求

### Requirement: 运行时多适配器注册与 fake 兼容

运行时 MUST 支持按名称注册多个适配器并始终内置 fake；内置 fake 不可被覆盖，配置中空名称或 `"fake"` 项忽略。`session.start` MUST 按名称选择适配器并拒绝未注册或不支持的适配器；既有 fake 会话、审批、事件、幂等与 `fake_effects` 行为 MUST 保持兼容。受管适配器错误 MUST 映射为稳定错误码 `agent_unavailable`、`agent_protocol_error`、`invalid_state` 或 `unsupported_capability`，并使命令进入失败终态且不破坏会话状态机。

#### Scenario: 受管适配器错误映射与状态一致
- **WHEN** 受管适配器在启动、发送 prompt、审批继续、暂停、恢复或停止时返回协议错误或进程不可用
- **THEN** 命令以 `agent_protocol_error` 或 `agent_unavailable` 失败，节点记录失败终态与事件，不遗留半迁移状态或可被误用的执行

#### Scenario: 未注册适配器被拒绝且 fake 不可覆盖
- **WHEN** 客户端提交未注册或未声明 `session.start` 的适配器启动命令，或配置尝试覆盖 fake
- **THEN** 未注册适配器返回 `rejected` 与 `unsupported_capability` 且不创建会话或外部进程；fake 仍使用内置实现与既有 6 项能力

### Requirement: 受管生命周期外部调用边界

受管 `session.start`、`session.restore`、`session.pause`、`session.resume`、`session.stop`、`session.interrupt` MUST NOT 在 SQLite 写事务内调用适配器外部进程；MUST 先在事务 1 完成校验并写入 accepted，释放事务后在带超时上下文调用适配器，再在事务 2 提交状态、事件与命令终态。适配器失败时命令置 failed 且不迁移会话状态，启动/恢复失败不插入会话；适配器成功但事务 2 提交失败时 MUST 终止已启动子进程或依赖重启恢复标记 interrupted。fake 保持既有事务内同步路径不变。

#### Scenario: 适配器调用不在写事务内
- **WHEN** 受管会话执行启动、恢复、暂停、恢复运行、停止或打断
- **THEN** 适配器子进程/JSON-RPC 调用发生在写事务之外，失败时命令终态为 failed 且会话状态不变，不遗留半创建会话或运行实例

### Requirement: 受管会话重启恢复

daemon 重启 MUST 沿用 change 1 恢复语义且不重放旧命令或已批准执行：in-flight 命令置 interrupted，queued/running 执行置 interrupted，`waiting_approval` 会话转 `waiting_input` 并递增 `control_epoch`、supersede 待审批，`paused` 与终态保持原状态。受管子进程随 daemon 退出而终止，后续受管 `session.send_prompt` 或暂停态 `session.resume` MUST 懒启动新 app-server 并 `thread/resume` 原线程，终态 `session.resume` MUST 创建新运行实例并 `thread/resume`。`Node.Close` MUST 关闭适配器、终止子进程并等待后台任务退出。

#### Scenario: daemon 重启不重放并允许继续
- **WHEN** 受管 Codex 会话在发送 prompt 或等待审批期间 daemon 被重启
- **THEN** 旧运行实例保持非终态或按上述规则转为 `waiting_input`，旧命令标记中断且不重放，旧审批 supersede；暂停会话保持 paused，终态会话保持终态；后续发送 prompt 或暂停态恢复懒启动新进程并 `thread/resume` 原线程，终态恢复创建新运行实例

### Requirement: daemon 适配器装配与真实验证

daemon MUST 通过 `--codex-bin`、`--claude-bin`、`--opencode-bin` 装配三个适配器（默认查找 PATH），二进制缺失 MUST NOT 阻止 daemon 启动；装配 MUST 不读取或记录密钥。验证 MUST 包含适配器协议级测试、运行时集成测试与真实 `lemonade-daemon` 二进制 E2E，覆盖发送 prompt、拦截审批、按方法响应、批准继续、拒绝、连续审批、停止、恢复、重启恢复语义、三类只读发现、探测与秘密边界。

#### Scenario: 真实 daemon E2E 闭环
- **WHEN** 使用真实构建的 `lemonade-daemon` 与协议兼容的 CLI 可执行程序执行完整流程
- **THEN** 完成 Codex 发送 prompt、审批拦截、批准后继续、拒绝、停止与恢复；列出并只读查看三类 CLI 观察会话；`ListAgents` 上报可用性与模型标签；秘密哨兵不出现在任何响应、日志或节点/CLI 存储修改中

#### Scenario: CLI 缺失仍可启动
- **WHEN** daemon 以不存在的 `--codex-bin`、`--claude-bin` 或 `--opencode-bin` 路径启动
- **THEN** daemon 正常启动并服务 fake 与其他可用适配器，`ListAgents` 对缺失 CLI 返回 `not_installed`
