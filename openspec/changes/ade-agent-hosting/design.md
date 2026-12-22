# Design

## 目标与非目标

目标：把 lemonade 从“Codex 受管闭环 + Claude/OpenCode 只读预览 + 轮询全量工作台”升级为 ADE 基础：统一多 Agent Driver，真实双向控制桥，完整分页 transcript，运行中会话接管，工作区聚合与多机实时订阅，SuperBot 单一执行器下发，以及收敛、无死入口、单执行器 chip 的桌面 UI。

非目标：不接模型 Provider、不读取/保存/测试 API Key/OAuth/Keychain；不直接修改 CLI SQLite/JSONL/配置目录；不改变 Space/设备/中继/worktree 所有权；不实现移动端新 UI（协议与读模型保持可复用）；不实现定时任务调度器，仅消费 PRD §7/§11.2 已定义的 Schedule/Run 只读列表与运行记录，创建/触发/调度控件未接入时不出现；不归档、不合并 main、不发布；本轮只写规格/设计/任务/路线，不改业务代码，不伪造批准或实现证据。

## 数据所有权

| 数据/状态 | 唯一所有者 | 本 change 的边界 |
| --- | --- | --- |
| 会话、SessionIncarnation、Agent 进程、控制 epoch、原生游标、transcript 索引/分页、待审批与工具执行状态、工作区租约/隔离目录、会话工作区绑定（`requested_workspace_ref` / `execution_workspace_ref` / `workspace_binding.generation` / `lease_epoch` / `last_confirmed_at` / `drift_reasons`） | 节点 daemon | 通过官方 Driver 读写；所有控制必须签名命令；外部 CLI 私有存储只允许官方接口/只读观察，不直接写入 |
| 目标、工单、WorkspaceSpec、Attempt、交付证据、SuperBot 状态、当前 ExecutorSelection 与选择历史 | 控制面 | 只做选择/下发/记录与投影；会话/模型实际状态以节点确认为准 |
| 视图缓存、未发送草稿、页面游标、不透明句柄映射、设备密钥 | 客户端本机 | 缓存仅作 stale/offline 展示；不是审批/写命令前提，不保存凭据或默认不保存 transcript 正文 |
| 模型登录态/密钥/Provider 配置 | 原 Agent CLI 与其用户配置 | lemonade 只上报可用模型标签与能力，不读取、保存、测试或同步凭据 |

替换旧条款（不改旧 change 目录/approvals 哈希）：

| 旧条款 | 新条款/替代位置 |
| --- | --- |
| change 3 `agent-adapters`：Claude/OpenCode 所有控制能力恒 false、只读；Codex 登录状态即不可用口径 | `specs/agent-drivers/spec.md`：官方通道按验证声明，能力交集，Codex 以 app-server/模型探测为准 |
| change 3：500 事件上限、Claude 2000 行/取开头、mtime 作为事件时间 | `specs/session-transcript/spec.md`：完整分页、真实行时间、最新优先、按源世代重置 |
| change 12 `desktop-conversation-workbench` 非目标“不扩展 Claude/OpenCode 写入能力或模式切换”、旧只读模式卡/定时任务入口/旧布局 | `specs/desktop-ade-workbench/spec.md`：能力驱动控制、唯一动态 chip、5 入口 IA、无死入口、完整详情/接管/工作区/位置三态 |
| 本 change 草案的三入口 IA（对话/工作区/设置诊断）与“路径/内部 ID 一律禁用”收窄条款，以及 `tasks.md` 7.1、7.6 与最终验收矩阵第 8、9 项旧判据 | `specs/desktop-ade-workbench/spec.md` 与 `specs/ade-read-model/spec.md`：方案 A 5 入口；双列「选定工作区 / 实际执行位置」+ 用户词汇；禁用原生绝对路径/worktree/租约/协议/内部 ID，允许分支/diff/会话 ID/占用与折叠诊断中的脱敏位置摘要 |

## 已核验接入事实（2026-12-22，本机）

以下仅记录本轮规划时真实观察到的本地事实，不代表已实现能力；作为 Phase 1 一致性验证的起点：

| 对象 | 真实观察 | 对设计的影响 |
| --- | --- | --- |
| Claude Code `2.1.339` | `claude --help` 提供 `-p`、`--input-format stream-json`、`--output-format stream-json`、`--permission-prompts <host|none>`、`--permission-prompt-tool`、`--permission-mode`、`--resume`、`--fork-session`、`--session-id`、`--include-partial-messages`、`--include-hook-events`、`--forward-subagent-text`、`--model`、`--effort` 等；以 printf 送 `control_request initialize` 到 `--permission-prompt-tool stdio` 收到 `control_response`，包含 `capabilities`、`models`、`current_permission_mode`、`commands` 等；`~/.claude/projects/*/*.jsonl` 行内存在真实 `timestamp`、`isSidechain`、`parentUuid`、assistant `usage`，并观察到带 `paseoClientMessageId` 的 `<chat-history-summary>` 注入用户消息 | 旧 `adapters/claude` 只读扫描前 2000 行、最多 500 事件、用文件 mtime/ps 更新时间的做法必须被取代；控制通道可作正式 Driver 起点，但 host/stdio 权限请求的完整请求/响应格式、暂停、接管、模型/权限切换必须在 Phase 1 用一致性测试逐项证明后才声明；hooks 仅可作非权威观察元数据（其输出/顺序/去重语义待 Phase 1 验证，且不得替代审批或读取用户 settings/auth 文件）；注入 prompt 必须从标题/默认 transcript 中隔离 |
| OpenCode `2.4.3` | `opencode --version` 可用；`opencode --standalone session list --format json` 的结果随工作目录/项目不同而不同（不是稳定的全局空）；`opencode acp` `initialize` 返回 `loadSession`、`promptCapabilities`、`sessionCapabilities`（list/resume/fork/close/delete 等）、`authMethods`、steering；`session/list` 返回跨 cwd 的会话并带 `nextCursor`；`session/load` 对真实会话重放数百条 `session/update`；`opencode serve` 启动会要求密码，未认证 `opencode api` 返回需要 `OPENCODE_PASSWORD` | 旧“OpenCode 只读、空列表”结论作废：CLI 列表为空/数量变化可由工作目录/项目过滤、无匹配会话或所选模式造成，不能当全局无会话证明；新 Driver 以 ACP 官方 list/load/协商能力为主，v2 仅经认证 loopback；历史不再固定 500 条，分页/游标由新 transcript 模型承接 |
| Codex `0.178.0` | `codex login status` 返回 `Not logged in` 且退出非零；但 `codex app-server` 初始化成功，`account/read` 返回 `account:null, requiresOpenaiAuth:false`，`model/list` 返回用户已配置的模型标签（经本地路由配置），`thread/list`/`thread/read` 对真实线程成功 | 不能再以 `codex login status` 单独判 `needs_auth`；可用性必须结合 app-server 握手 + 模型/能力探测；Codex 现有受管闭环保持可用，其探测规则由新规格更新 |
| 现有实现边界 | `internal/adapter.Capabilities` 已有 12 项但 `stream.live` 无 Driver 声明；Claude 扫描上限 200 文件/4 MiB/2000 行/500 事件且事件时间取更新文件时间；OpenCode 只读；桌面 `/api/workbench` 全量拉取并对每个受管会话做签名 `GetSession` 去重，首屏随会话/事件线性变重；生产 HTML 含 3 个硬编码 `data-mode-open` chip；SuperBot 有 SelectedAgent/ModelLabel 但无统一执行器下发/确认 | 需要新增 Driver 能力/控制协议、transcript 分页索引、接管/命令、读模型订阅、SuperBot selection 与 UI 收敛；现有 change 3/12 冻结目录不直接改写 |

## Driver 架构与能力声明来源矩阵

### 统一 Driver 端口（设计契约）

- `DriverDescriptor`：`driver_id`、`agent_name`、协议/版本范围、静态能力集合、支持条目类型、探测方法、降级策略。
- 有效能力 = `DriverManifest ∩ Probe∩ SessionNegotiation`；会话视图携带 `driver_id`、`control_mode`（`managed`/`bridge`/`read_only`/`pty_degraded`）、`capabilities`、`restrictions`、`capability_sources` 摘要（主界面不展示内部字段）。节点按能力与状态路由命令，不按 Agent 名。
- 统一能力字符串（在既有 12 项上做 additive 扩展；`stream.live` 开始被实际声明）：`history.discover`、`transcript.read`、`session.start`、`session.send_prompt`、`stream.live`、`approval.intercept`、`session.interrupt`、`session.pause`、`session.resume`、`session.stop`、`session.restore`、`session.takeover`、`session.model.select`、`session.permission.select`、`fork`、`checkpoint`、`probe`。`transcript.read` 包含分页/订阅读取语义；某个 Driver 不声明则不能暴露结构化 transcript。
- 统一命令桥（设计命名，最终 proto 字段实现阶段确定）：既有 `session.start`/`session.send_prompt`/`approval.resolve`/`session.pause`/`session.resume`/`session.stop`/`session.interrupt`/`session.restore`，新增 `session.takeover`、`session.set_model`、`session.set_permission_mode`；全部走签名 envelope、命令 ID 幂等、preconditions（epoch/state/incarnation）、节点单一写者与事务外外部调用。读侧新增 `GetTranscriptPage` 与统一 `WatchSession`/`WatchWorkspace` 流（或等价签名流式 RPC），沿用签名读授权与撤销。
- 所有 Driver 代码在适配器包内，不依赖运行时数据库/事件日志；秘密与原始 stderr 在边界丢弃/脱敏；Owner 仍是节点运行时。

### 能力声明来源矩阵（设计基线；最终以机器可读矩阵 + 一致性测试为准）

| Driver | 传输面/官方入口 | 探测与来源 | 目标可声明能力（必须逐项通过 Phase 1 一致性验证） | 验证手段 | 失败/缺失降级 |
| --- | --- | --- | --- | --- | --- |
| Codex `codex-app-server` | `codex app-server --listen stdio://` JSON-RPC | `codex --version`；app-server `initialize`；`account/read` 仅取 `requiresOpenaiAuth`/是否为空，忽略身份；`model/list`；`thread/list`；禁用 `codex login status` 单独判定 | `history.discover`、`transcript.read`、`session.start`、`send_prompt`、`stream.live`（官方项事件/增量）、`approval.intercept`、`session.interrupt`、`session.pause`（按既有语义与原生命令验证）、`session.resume`、`session.stop`、`session.restore`；模型/权限运行中切换、fork/checkpoint、接管仅当官方方法支持并验证后声明；启动时 `sandbox`/`approval_policy` 为真配置 | 现有 + 扩展协议级测试、真实 `codex app-server` 握手、审批各方法映射、失败/重启/旧 epoch 测试、真实 CLI 冒烟或记录阻塞 | app-server 不可用/无模型/协议失败如实 `unavailable`/`needs_auth`；不声明未验证切换；保留只读线程列表/读取可用性；不伪造 PTY 工具事件 |
| Claude `claude-stream-json` | `claude -p --input-format stream-json --output-format stream-json --verbose`；host/stdio 控制协议（`--permission-prompts host` / `--permission-prompt-tool stdio`）；`--resume`/`--fork-session`/`--session-id`/`--include-partial-messages`/`--forward-subagent-text` | `claude --version`；官方控制 `initialize` 返回能力/模型/模式；`claude agents --json --all`；`claude auth status` 仅布尔登录态；只读 JSONL 作历史/恢复辅助 | 目标：`history.discover`、`transcript.read`、`session.start`、`send_prompt`、`stream.live`、`approval.intercept`、`session.interrupt`、`session.resume`、`session.model.select`、`session.permission.select`（以 handshake 协商为准）、`session.pause`（仅官方控制验证后）、子代理结构化（若 `--forward-subagent-text`/事件验证）、`session.takeover`/fork 仅在官方 attach/handoff 或节点自有实例可证明单写者时声明 | 控制握手真实响应；stream-json 真实多轮 + host 权限请求响应测试；长 JSONL 分页/行时间测试；注入标识测试；断线/旧 epoch/停止测试；真实会话冒烟 | 握手/协议不兼容时只保留 `history.discover`/`transcript.read`（只读观察）并标只读；JSONL `permissionDecision` 永不作为 pending；hooks 仅非权威观察；host 无法响应审批时不声明 `approval.intercept`；不支持接管时显示等待/本机 CLI 下一步 |
| OpenCode `opencode-acp` | `opencode acp` stdio JSON-RPC（`initialize`、`session/list`、`session/load`、`session/new`、`session/prompt`、`session/cancel`、`session/request_permission`、`session/close` 及协商扩展）；可选带运行时密码的 loopback v2 API | `opencode --version`；ACP `initialize` 的 `agentCapabilities`/`sessionCapabilities`/`promptCapabilities`/`authMethods`；`session/list`（跨 cwd，按 cursor；空只在真实为空时）；`opencode models` 或官方 v2/ACP 模型列表 | 目标：`history.discover`、`transcript.read`（session/load 更新流分页/订阅）、`session.start`、`session.send_prompt`、`stream.live`、`approval.intercept`（ACP 权限请求）、`session.interrupt`（cancel）、`session.stop`（close/进程清理）、`session.resume`/load、`fork`（若 advertised）、`session.model.select`/`session.permission.select`（若 ACP 协商对应方法）、`session.pause`/`session.takeover` 仅官方语义与验证通过后 | ACP 握手与真实 list/load 回放；真实 prompt/权限/取消/关闭闭环（若本机模型可用，否则记录真实阻塞）；跨目录列表与分页夹具；未认证 v2 拒绝；SQLite 不被打开写 | ACP 不可用时仅可退回官方 CLI `session list/export` 只读；认证失败不调用 v2；空列表按作用域诚实展示；不声明未协商能力；不能接管时给下一步 |
| 通用 ACP `acp` | 任意官方 ACP stdio JSON-RPC Agent | ACP `initialize` 协商结果与 lemonade 白名单交集；不读私有存储 | 仅声明协商且通过一致性验证的能力子集；典型为 list/load/prompt/cancel/permission/close/fork/resume（逐项以协商为准） | 协议一致性夹具 + 协商矩阵测试；未协商扩展忽略 | 不兼容/未协商能力省略；无法结构化时不可用或用户显式改用 PTY |
| CLI/PTY `cli-pty` | 官方交互 CLI + PTY（`go-pty`） | 二进制与版本、启动握手/终端可执行性 | 仅 `terminal.output`/终端输入、启动终端、停止；`pty.degraded=true`，不声明结构化 transcript/配对/审批/接管/usage/diff | PTY 生命周期、清理、脱敏、显式降级标识测试 | 显式降级：仅终端流，界面标“终端模式”；不接受审批/工具/接管假控制 |
| Fake（仅测试） | 进程内测试适配器/夹具 CLI | 测试实现 | 测试需要的可控子集，绝不进入生产可用 Agent 列表或作为真实验收证据 | 单元/集成/E2E 夹具 | 只用于确定性测试，报告明确标注 `fixture`，不得替代真实 CLI 闭环 |

机器可读矩阵同步表（由 `internal/adapter/capability_matrix.json` 派生并由 `internal/capabilitymatrix` 测试校验；改动任一侧都会使测试失败）：

<!-- capability-matrix:begin -->
| driver_id | control_mode | degraded | static capabilities |
| --- | --- | --- | --- |
| codex-app-server | managed | false | approval.intercept, history.discover, probe, session.interrupt, session.pause, session.resume, session.send_prompt, session.start, session.stop, session.takeover, transcript.read |
| claude-stream-json | read_only | false | history.discover, probe |
| opencode-acp | read_only | false | history.discover, probe |
| acp | bridge | false | history.discover, probe |
| cli-pty | pty_degraded | true | probe, session.start, session.stop, terminal.input, terminal.output |
| fake | managed | false | approval.intercept, session.pause, session.resume, session.send_prompt, session.start, session.stop |
<!-- capability-matrix:end -->

能力项来源对照（简化）：

| 能力 | Codex 来源 | Claude 来源 | OpenCode 来源 | PTY |
| --- | --- | --- | --- | --- |
| 历史发现/列表 | `thread/list`、`thread/read` | `claude agents --json --all` + 只读 JSONL + 控制握手 | `session/list`（ACP）、`session list` 只读回退 | 无 |
| 完整 transcript/实时 | `thread/read`、app-server 通知 | stream-json/控制事件 + 只读 JSONL 行时间 | ACP `session/load`/`session/update`、v2 认证 API、CLI export 回退 | 仅 terminal.output |
| 启动/发送/流式 | `thread/start`、`turn/start`、items/delta | `-p` stream-json 输入输出、控制 `initialize`/发送/流 | `session/new`、`session/prompt`、`session/update` | PTY 输入/输出 |
| 审批 | app-server approval 请求方法 | host/stdio 控制权限请求（`permissionDecision` 不算） | ACP `session/request_permission`（持久 permission 表不算） | 无 |
| 打断/暂停/恢复/停止 | `turn/interrupt`；pause/resume/stop 由官方线程与进程语义验证 | 控制 interrupt/取消；pause/resume/attach 仅官方验证后 | `session/cancel`、`session/load`/resume/close；pause 仅协商/验证后 | 杀终端进程 |
| 模型/权限切换 | 启动参数 + 官方运行中方法验证 | 控制 `set_model`/`set_permission_mode` 等（以握手为准） | ACP 协商 set_mode/set_model 等 | 无 |
| 接管 | 旧实例停止后 `thread/resume`；外部运行中仅官方安全 handoff 验证后 | 官方 attach/handoff 或节点自有实例可证明单写者时 | ACP load/resume 在路由证明无并行写者时 | 无 |

未验证事项一律不声明，Phase 1 必须将每一项证据写入验证文档；如果某项官方通道最终不成立，矩阵改为“不支持/只读”，任务/验收记录真实阻塞，不能靠 mock 把它写成可用。

## 会话运行时与接管设计

### 状态机与锁

- 既有 `Session`（稳定标识）与 `SessionIncarnation`（一次运行实例：`incarnation_id`、`epoch`、进程/连接、状态）保留。状态：`created`、`running`、`waiting_input`、`waiting_approval`、`paused`、`exited`、`failed`（沿用），接管/恢复产生新 incarnation，epoch 递增。
- 对原生会话/工作区建立节点内独占 `SessionControlLease`（与 worktree 写租约分开但都归节点）：同一原生会话同一时刻只允许一个 active incarnation 写；接管先获取控制租约与工作区租约，失败早退不做任何进程操作。
- 命令前置条件校验：`session_id`、`incarnation_id`、`epoch`、状态、能力、操作哈希。旧 epoch 或已 supersede 的审批/命令一律拒绝，Driver 的异步回调携带 `(incarnation, epoch, operation id)` 二次校验。

### 会话工作区绑定与漂移栅栏

行业共识（Paseo / T3 Code / Orca / Mira / Claude Code / Codex / Git worktree）：会话是意图日志，工作区是执行现场，二者通过显式、可校验的绑定关联；漂移从不静默改写，引用用身份/摘要而非裸路径，start / resume / takeover / send 是校验边界，stale 优先于迁移，force / replace / fork 必须显式确认。

```text
Session.requested_workspace_ref = {
  spec_id, ticket_id, attempt_id, roots_digest,
  isolation_preference, node_preference, requested_by, requested_at
}
Session.execution_workspace_ref = {
  node_id, workspace_id,
  worktrees: [{ worktree_id, repo_id, base_sha, head_sha, tree_sha, branch }],
  lease_ids, cwd_handle, verified_at
}
Session.workspace_binding = {
  binding_id, generation, status, lease_epoch, control_epoch,
  drift_reasons, rebind_count, last_confirmed_at
}
SessionIncarnation.workspace_generation / lease_epoch   // 出生快照，命令 precondition
```

状态机：`unbound → bound (generation=N) → stale → rebind → bound (N+1)`；旁支 `stale → forked`（新 `session_id`，原只读/归档）与 `bound → archived`。`stale` 是只读态，不是“位置不存在”或“会话失败”；保留最后已知摘要、`last_confirmed_at` 与用户可读原因，transcript 与订阅继续可用。

漂移分六类：D1 路径（消失/改名/符号链接替换）、D2 分支/base ref（base 前进/切分支/rebase）、D3 仓库集合（roots 变化）、D4 机器/节点（解析到另一节点）、D5 权限/占用（过期/撤销/冲突/脏工作区）、D6 会话跨工作区引用（选定与执行不同，或绑定被清除）。

| 漂移类 | 主要证据 | 稳定错误码（按检测点择一，不得同场景随机变化） |
|---|---|---|
| D1 路径 | 记录的 `cwd_handle` 不存在/改名 | `workspace_missing` 或 `workspace_moved` |
| D2 分支/base ref | `base_sha` 前进、分支被切换或 detached | `workspace_base_changed` 或 `workspace_drift_detected` |
| D3 仓库集合 | `roots_digest` 与 `requested_workspace_ref` 不一致 | `workspace_drift_detected` 或 `workspace_missing` |
| D4 机器/节点 | `execution_workspace_ref.node_id` 与当前节点不一致 | `workspace_moved` 或 `workspace_drift_detected` |
| D5 权限/占用 | 写占用过期、被占用或工作区脏 | `workspace_rebind_conflict` 或 `workspace_stale` |
| D6 会话引用 | 执行绑定被清除、跨会话引用越界 | `workspace_drift_detected` 或 `unsupported_rebind` |

事件：`workspace.binding.verified` / `.drift_detected` / `.stale_marked` / `.rebind.accepted` / `.rebind.completed` / `.rebind.failed` / `.forked`。稳定错误码：`workspace_drift_detected`、`workspace_stale`、`workspace_missing`、`workspace_moved`、`workspace_base_changed`、`workspace_rebind_conflict`、`unsupported_rebind`。

命令在签名 envelope 与既有 `leasePrecondition` 风格并列新增漂移前置检查：`workspace.verify`（节点只读复核，给 drift report，不自动修复）、`session.rebind_workspace`（`mode=reuse_current | node_isolated | fork`，高风险确认 + `(control_epoch, workspace_generation, lease_epoch)` 前置条件 + 两段事务；运行中进程不得被静默改 `cwd`）、`session.fork`（复制 transcript 到新 session，原只读）。`session.send` / `pause` / `resume` / `interrupt` / `stop` / `approval.resolve` / `takeover` / `set_model` / `set_permission_mode` 在 Driver 调用前校验 generation，不匹配即失败早退。接管采用「epoch + workspace_generation 双栅栏」：漂移时返回 `workspace_drift_detected` / `workspace_stale`，不停止外部进程、不创建新 incarnation；成功时新 incarnation 同时写 `control_epoch+1` 与 `workspace_generation+1`，旧命令、旧审批与旧 Driver 回调全部丢弃。

### 接管流程（`session.takeover`）

1. **资格预检（不改变状态）**：Driver 必须声明 `session.takeover`；读取最新探测与原生会话状态；若外部进程正在运行，必须有官方可验证的 attach/handoff/协调语义，否则返回 `takeover_busy`/`takeover_unsafe`。工作区目标（复用原工作区需用户明确确认且可用，或节点分配隔离工作区）通过 `workspace.verify`、generation 与 worktree 租约校验；漂移或 stale 返回 `workspace_drift_detected`/`workspace_stale`，不碰进程。
2. **占位与栅栏**：获取独占控制租约与工作区租约；递增 epoch 并写入接管 accepted 事件；旧客户端命令随即失效；记录旧 incarnation 关系。
3. **交接**：对节点自有旧实例走官方停止/打断并等待旧实例终态（不直接杀外部进程）；对官方 attach/handoff 走官方 API；然后以官方 `resume`/load/线程恢复在新 `SessionIncarnation` 中加载同一原生会话上下文，保证历史连续、无重复。
4. **提交与通知**：事务 2 写入新 incarnation、状态、`workspace_generation+1`、事件（接管前后 ID 关系仅内部）、命令 completed；订阅推送新快照/连续 transcript 与位置状态变化。若在外部调用阶段失败：终止已启动的临时进程/连接，不产生 active 新 incarnation；如旧自有实例已停止，记录真实终态与接管失败，不编造运行中，保留可重试/只读下一步。
5. **并发与幂等**：同一接管命令 ID 重复提交幂等返回；第二个并发接管因控制租约返回 `takeover_busy`；旧 epoch 审批 supersede，旧 Driver 回调丢弃。

### 控制桥与审批

- 统一 `Driver` 操作：`Probe`、`ListSessions`/`ReadHistory`/`Watch`、`Start`、`Resume`、`Send`、`ResolveApproval`、`Interrupt`、`Pause`、`ResumeSession`、`Stop`、`SetModel`、`SetPermissionMode`（可选，按能力实现）；每个操作带 context timeout、取消与 stdout/stderr 上限；错误映射稳定码。
- 审批只来自实时 Driver 回调：绑定 `(incarnation, epoch, tool_call_id)` + canonical action bytes hash；审批响应通过官方方法回传；工具执行结果/状态独立持久化。高风险动作仍按节点规则二次确认；SuperBot 不因选中执行器获得自动批准。
- 数据库事务边界沿用 change 3 设计：命名的生命周期命令外部调用不在 SQLite 写事务内；fake 测试路径保持旧行为。

## Transcript 读模型设计

### 条目与生成

- canonical `TranscriptEntry`（概念字段）：`entry_id`（节点生成稳定 ID 或原生 ID+source）、`session_id/incarnation_id`、`seq`（节点单调序，持久事件用 event seq；观察历史映射为本地单调序）、`kind`（`user_message`、`assistant_message`、`thinking`、`tool_call`、`tool_result`、`approval_request`、`approval_settled`、`subagent_started/updated/completed`、`file_diff`、`usage`、`status`、`error`、`terminal_output`、`system_notice`）、`source`（`human`/`agent`/`injected_prompt`/`system`/`tool`/`unknown`）、`source_locator`（原生日志行/offset/事件 ID，仅内部）、`occurred_at` + `occurred_at_source`（真实源/未知）、`turn_id`/`item_id`/`tool_call_id`/`parent_entry_id`/`subagent_id`、`content`（有界文本/思考/摘要）、`content_ref`（大输出）、`usage`（input/output/cache/reasoning/cost，可空）、`diff`（文件清单/统计/预览引用）、`approval`（状态/决定，不含密钥）、`truncated` 标记。
- 条目按源顺序/seq 排序；时间仅用于显示与同源排序。工具调用与结果按原生 ID 配对；子代理按官方父子关系或原生 agent 标识映射；无法归因的输出保留为父回合普通消息并标 `attribution=aggregate`，不伪造子代理层级。
- 注入 prompt：优先结构化元数据（来源字段、handoff 标识、native message metadata）；否则由 Driver 约定包装识别，命中标 `injected_prompt`。标题只取官方 title/用户重命名/首条真实 `human` 用户消息；摘要同源；不确定时保留用户消息可见，避免误删。

### 分页、读取与世代

- 对外接口（概念）：`GetTranscriptPage(session, direction=older|newer, cursor, limit)` → `{generation, snapshot_seq, entries, older_cursor, newer_cursor, has_older, has_newer, page_bytes}`。首屏 `direction=newer`/无 cursor 取最新一页；`limit` 默认 50、最大 200，页面内容字节有界（例如 256–512 KiB），大输出只放预览与 `content_ref`。
- 游标编码 `generation + anchor(native event id/seq/offset) + direction`，不透明且防篡改（可编码/签名）；追加新事件不改变旧游标对更早页锚点的解析；源被压缩/重写/世代变化返回 `reset=true` 与新快照，客户端清除旧页重载。
- 大文件读取必须增量/反向定位：为 Claude/CLI JSONL 建有界索引（扫描块或反向读末尾行，取到足够条目即返回），首屏不得先全量扫描所有行/全部会话；历史页按索引按需读取。所有会话列表和 transcript 索引归节点持久/内存有界缓存，可重启重建；不在主 UI 同步读路径全量加载。
- 实时：节点维护每会话订阅者与 `seq`；会话事件写入后先更新 transcript/索引再广播；连接建立发快照元数据+当前页/游标，随后发增量与更新；断线按游标补发或 reset；慢订阅者只合并临时 delta，持久条目按有界队列补齐/最终 reset，不阻塞写入者。
- 真实时间：Claude 行 `timestamp`、Codex 官方事件时间、ACP/OpenCode 更新时间/序号对应真实时间；缺失标 unknown；`updated_at` 取最大真实条目时间；文件 mtime 仅作为发现层 hint，不进入条目时间/标题。

## 工作区聚合、实时订阅与 `/api/workbench` 分页

### 读模型

- 桌面后端 `Builder` 不再在 `/api/workbench` 内全量遍历所有节点所有会话并逐会话 `GetSession`。首屏只拉取当前/默认工作区的分页摘要（`limit` 默认 50，最大 100，`cursor`/`snapshot_seq`）、Agent 探测摘要（可缓存短 TTL，写前仍向节点复核）、目标/待审批摘要与会话读取通知；会话详情、transcript 页、工单详情按需读；不透明句柄（`detail_key`/`session_key`/`executor_key`）由后端映射，不把内部 ID 暴露给 UI。
- 工作区聚合：以用户可见项目/工作区为键，合并控制面 Project/WorkspaceSpec 与节点上报的工作目录/workspace 绑定与会话。节点来源的会话视图携带 `workspace_ref`（节点内不透明）或安全路径摘要映射到用户项目；不得把绝对路径放入主界面响应。同节点同原生会话的受管/只读条目去重（以节点权威关联），不同节点不合并；离线节点保留上次摘要并标 stale。
- 读侧授权：新增分页/订阅 RPC 复用签名 `ReadRequest` 校验（Space、节点范围、角色、撤销、有效期）；视图按角色裁剪。节点离线时控制面不伪造节点数据。

### 实时订阅拓扑

- 节点暴露签名流式订阅（会话摘要/transcript/工作区失效），桌面后端与移动端可经直连/中继订阅；控制面提供自身目标/工单/SuperBot 订阅（或现有流扩展），中继仅转发 E2E 密文。桌面后端在 Wails/本地 Web 通道向 UI 推送增量/失效事件（例如 SSE/内部事件），UI 更新 store，不再设固定 `setInterval` 拉 `/api/workbench`/详情。允许心跳/健康探测和用户手动刷新，但不得承担数据实时更新；断线重连执行快照 + 游标 catch-up。
- 事件序号按节点/流单调，快照返回 `snapshot_seq`；桌面事件包含 `(source_node, stream, seq/event_id)` 去重；订阅已覆盖的序号不重复应用。transcript 与工作区摘要可分别订阅但共享底层事件；页面隐藏/后台时可暂停 UI 渲染，恢复按游标补齐。

### `/api/workbench` 前后性能验收

- 改动前基线：在仓库当前 `main` 上运行固定夹具（200 会话 × 500 事件，真实/等价响应）和真实本地环境，记录 `/api/workbench` 响应体大小/服务端耗时（p50/p95）与浏览器首屏可交互时间（Performance API/Playwright 等），保存原始结果。
- 改动后：同一机器/夹具/构建模式重跑，分页首屏响应应只含当前页摘要、`next_cursor`、`snapshot_seq`；要求首屏数据与时间不随总事件数线性增长、服务端 p95 ≤ 500ms（预热后本机验收）、响应 ≤ 512 KiB、浏览器首屏可交互 ≤ 2.0s 且相对基线不退化。若基线本已优于阈值，记录保留；若未达阈值判 FAIL 并优化后重测，不能以缓存假数据或跳过真实夹具冒充。
- 测试覆盖：200 会话分页无重复/遗漏；首屏零 transcript 正文；订阅替代轮询（一段时间内详情/工作台 GET 次数为 0）；游标 reset；离线和授权拒绝；多节点聚合去重。

## SuperBot 执行器选择与下发

- 控制面目标/工单状态增加当前 `ExecutorSelection{selection_id, selection_version, node_ref, agent, driver_id, model_id, model_label, reason, policy_ref, confirmed_by_node, confirmed_at}`，候选来自节点最新 `ListAgents` 的可用 Agent + 模型标签 + 能力匹配；选择历史保存用于审计/详情，但读模型只暴露当前一个执行器对象。
- 下发：SuperBot 启动/替换时构造签名 `session.start`/`session.resume`/`session.takeover` 命令与工作区场景，携带选择版本/执行器引用；节点用最新探测/能力/模型列表/工作区租约复核，成功返回实际 `driver_id`、模型标签、会话与 incarnation；控制面将选择绑定到 Attempt/Session，失败映射 `executor_unavailable`/`model_not_available`/`unsupported_capability` 等并暂停目标，给一步下一步。
- 回退：默认不静默切换；只有目标策略显式给出候选集合/最大重试次数时才可生成新版本选择并重走确认/下发，审计旧新。任何权限升级/危险配置不作为回退手段，必须人工确认。
- 聊天单执行器 chip 后端对象：`{key, label, agent, model_label, machine_label, status, reason, can_change, next_action}`；无内部 ID/模型凭据。UI 只渲染一个 `[data-executor-chip]`，点击打开单一选择面板（单选可用组合，≤2 步）。

## 桌面 UI 信息架构与无死入口

- 一级导航 5 项（方案 A）：**对话**（SuperBot 目标主线 + bot/选定会话输入/stream + 单一执行器 chip + 顶栏 Agent/模型 ID/推理强度）、**会话**（全部 Session 列表，双列显示选定工作区与实际执行位置 + 三态位置徽标，点行进入具体会话聊天窗）、**工作区**（按有效执行位置分组挂列会话，位置不可信会话单列只读，工单入口与待审批/异常）、**工单**（目标、里程碑、关联位置/会话与跟进记录）、**定时任务**（0-token 脚本与 LLM Agent 双模列表与运行记录）。设置与诊断收在左下角，不作为主导航噪音。一次性 supersede 本 change 草案的三入口 IA 与禁用词收窄条款。
- 右侧上下文面板随聊天窗切换：bot 会话显示 bot 身份、Agent、模型 ID、推理强度、技能、工作区、跨会话读取权限与跟随工单；具体会话显示会话 ID/类型/Agent/模型 ID/推理强度/权限模式/最后确认时间、位置状态（选定 vs 实际 + 三态 + 原因）、执行位置（仓库/分支/base/diff）、接管前提、待处理、下一次定时，以及折叠的「连接详情（诊断）」（内部版本、占用纪元、脱敏位置摘要）。
- 位置三态与显式恢复：`与选定一致` / `已隔离（正常）` / `需要重新确认`。`stale` 时显示暂停条（原因、最后确认时间、内部版本），禁用发送、@ 引用、权限、批准、接管等写控件，只给「重新确认位置」「另开新会话」两个高风险确认入口；确认重绑后更新双列与内部版本并说明旧指令失效；接管前必须复核位置与占用。
- 首屏（1440×980）：顶栏标题+新鲜度/刷新；目标/输入区；当前目标、进展、风险、唯一下一步；唯一执行器 chip；必要异常卡（待审批/接管失败/位置不可信/离线）；其他内容折叠或详情面。核心动作首屏可见，无横向溢出。
- 移除 3 个 `data-mode-open` 硬编码 chip 与所有静态 Agent 模式卡/假开关；生产 HTML/CSS/JS 不留旧原型样例/静态成功/无后端控件。每个 enabled 控件绑定真实 API/导航；「定时任务」仅在 Schedule/Run 真实只读列表可用时保留入口，创建/触发/调度控件未接入时不出现，直接 URL/深层入口显示未接入说明+返回/下一步，不显示开关。
- 会话详情：最新页 + “加载更早”/滚动加载 + 实时增量；展示真实时间、思考、配对工具、子代理、diff、usage、注入上下文折叠与绑定变化系统条目；操作按钮由能力+状态+workspace_generation 决定；接管用高风险确认并展示结果/失败下一步；stale 只读无写控件（除显式重绑/分叉）。
- 高风险确认：影响范围、后果、撤销性；默认焦点在安全取消按钮、Escape 取消、焦点返回触发元素。主界面词汇禁用表：Provider/API Key/密钥/密码/协议/租约/worktree/内部 ID/原生绝对路径/原始错误码；允许「会话 ID」「分支」「diff」「占用」与折叠诊断中的内部版本和脱敏位置摘要；无 Provider 配置或测试入口；诊断折叠脱敏，登录/模型提示仅引导本机 Agent CLI。状态图标+文字+ARIA；键盘可完成主要流程；减少动态效果。

## 分阶段实施顺序与每阶段验证门禁

| 阶段 | 范围（对应 tasks） | PASS 判据（必须真实可复跑） | FAIL/阻塞处理 |
| --- | --- | --- | --- |
| P0 规格确认 | 本 change 草案、roadmap、独立评审、方案 A 与漂移范围 | 用户授权方案 A 与冲突处置；`openspec validate --all --strict` 与 gate 通过；独立 verifier 评审 PASS 后按规则记录 approvals（不得伪造） | 未确认不进入实现；保持 status `planned` |
| P1 Driver 一致性与探测 | 统一 Driver 端口/能力矩阵、探测；Claude/OpenCode/Codex 握手与能力验证；PTY/通用 ACP 边界；矩阵门禁 | 每类 Driver 有真实官方握手输出与能力矩阵测试；Codex 登录状态不一致用例通过；Claude host 权限响应/模型切换等逐项证明或明确不声明；OpenCode ACP list/load/权限验证或有据降级；秘密哨兵与存储不写测试通过 | 任何未证明能力从声明中移除并记录原因；不得用 mock 填入真实矩阵 |
| P2 Transcript 分页与订阅底座 | canonical 条目/配对/注入/标题、真实时间、反向分页/游标/世代、节点 transcript 订阅、长会话夹具 | Claude 长会话首屏见最新消息且时间戳与行一致；分页无重复/遗漏/reset 生效；注入 prompt 不成标题；工具/思考/子代理/diff/usage 归一；实时订阅双客户端一致；断线补齐 | 任一截断/时间伪造/注入标题失败即 FAIL；优化索引算法后重测 |
| P3 多 Driver 受管控制桥 | Claude/OpenCode/Codex 启动/发送/流式/审批/打断/暂停/恢复/停止/切模型/权限；通用 ACP；事务边界/幂等；`workspace.verify`、`session.rebind_workspace`、`session.fork` 与 generation 前置栅栏 | 每个目标 Driver 至少一条真实闭环（真实 CLI 或明确记录官方接口不可用原因并保持只读/不声明）；Codex 保持可用；审批只来自实时请求；模型/权限切换按声明生效或明确不支持；旧 epoch/失败清理/高危确认测试通过；stale 会话的写命令 Driver 调用次数为 0；显式重绑/分叉后旧 generation 失效 | 未通过验证的 Driver 能力不发布；真实未登录/模型不可用记录阻塞和下一步，不用夹具冒充 |
| P4 运行中会话接管 | `session.takeover`、控制租约、epoch + `workspace_generation` 双栅栏、旧自有实例停止/官方 handoff、回退/失败恢复、工作区租约 | 至少一个真实 Driver 演示运行中会话接管并继续对话，历史连续无重复、旧客户端命令被拒、旧审批 superseded；不支持/忙/租约冲突/位置漂移安全无副作用；restart 后旧实例不重放 | 没有 Driver 通过接管验证则验收 FAIL（不以静默降级宣称完成）；必须继续验证官方通道或记录明确不支持且不暴露假入口，最终交付需满足目标能力 |
| P5 工作区聚合与实时读模型 | 聚合去重、双列工作区摘要与漂移订阅事件、分页 `/api/workbench`、订阅替代轮询、背压/离线/授权/重启、性能测量 | 200×500 夹具首屏分页不读正文、阈值/基线达标；真实多节点/双客户端无轮询更新；离线和撤销正确；工作区聚合无重复；位置不可信会话不挂入执行位置分组；漂移事件即时更新双列并禁用写控件 | 性能未达标或仍有轮询依赖判 FAIL，优化后重测并更新证据 |
| P6 SuperBot 执行器下发 | 选择状态/版本、节点复核拒绝、失败暂停/授权回退、工作区漂移栅栏、单 chip 数据、Attempt 绑定 | 节点确认后才 running；模型/能力变化拒绝并暂停；无授权不静默回退；漂移不被当作执行器回退且目标暂停；幂等不重复启动；单执行器对象/UI chip 与权威一致 | 假确认/多执行器/未授权回退/静默换位置即 FAIL |
| P7 UI 收敛 | 5 入口 IA（方案 A）、双列位置三态、单 chip、移除死入口/硬编码模式、完整详情/接管/工作区/位置恢复、高风险/禁用词/无障碍/响应式 | 生产资产无三个硬编码 chip；DOM 最多 1 个动态 chip；遍历无死入口；长会话加载/实时、接管、工作区、位置不可信暂停与显式恢复、离线、键盘、1440×980 & 1280×800 无溢出、0 JS 异常；高风险确认与取消；禁用词 0 且允许分支/diff/会话 ID/占用与脱敏诊断 | 任一死入口/假控件/禁用词/溢出/缺证据 FAIL，修复重跑浏览器检查 |
| P8 最终真实验收与收口 | 全量测试/构建、真实本机证据与真实漂移场景、openspec/gate、验证文档、任务勾选证据 | 最终验收矩阵逐项 PASS 或记录真实阻塞（不把阻塞写成通过）；位置被清理/路径被改名/分支被切/占用过期/跨节点重连五类漂移均有稳定错误码、UI 下一步与真实或明确标注 fixture 的证据；openspec 校验/gate 通过；所有 tasks 勾选都有可复跑命令/证据；旧 change 目录未改；未伪造人工批准 | 缺证/失败不得完成或归档；记录残余风险与下一步，等待用户/独立评审 |

## 失败、授权、只读、离线与恢复矩阵

| 场景 | 预期行为 | 禁止 |
| --- | --- | --- |
| Driver 未声明能力/握手失败 | 能力收窄，只读/不可用/显式 PTY 降级，返回 `unsupported_capability` | 按名称假设可用、假成功、PTY 伪装结构化 |
| 旧 epoch/incarnation/审批 | 返回 `stale_epoch`/`approval_conflict`/`invalid_state`，不调用 Driver | 接受双写、重放旧批准 |
| 会话工作区漂移/stale | 返回 `workspace_drift_detected`/`workspace_stale` 等稳定码；写命令在 Driver 调用前拒绝；读 transcript 仍可用；只给「重新确认位置 / 另开新会话」下一步 | 静默迁移、自动 rebind/rebase/fork、把旧 `cwd` 继续传给 Driver |
| 显式重绑/分叉失败 | 保留原真实终态，不产生半迁移或双写者；旧 generation 命令与审批失效 | 半迁移、假装恢复成功、旧指令打到新位置 |
| 节点/控制面离线 | 节点本地继续；客户端缓存 stale，控制禁用；重连补游标/reset；控制面写入暂停 | 缓存冒充实时、伪造进度、离线假审批 |
| 未授权/设备撤销 | 签名读/命令/订阅拒绝并关闭，不泄露内容 | 通过订阅旁路授权 |
| 审批动作变化/高风险 | 冲突拒绝；高风险展示影响/后果/撤销性并二次确认 | 自动批准、隐式提权、危险回退 |
| 接管不支持/忙/租约冲突 | 返回真实原因与下一步，不改状态/不杀外部进程 | 隐式 fork、双写、假接管成功 |
| 源读取失败/游标过期/损坏 | 返回失败状态或 reset+新快照，缓存标 stale | 显示空 transcript、截断从旧开始、编造时间/消息 |
| 写入/外部调用失败/提交失败 | 清理子进程/连接，记录真实失败/中断，不半迁移 | 孤儿进程、假 running、重复执行 |
| 凭据/秘密哨兵 | 全部响应/日志/事件/缓存不含秘密 | 读 auth/settings/keychain、Provider 测试 |
| 未实现入口 | 从导航移除；深层链接展示未接入+返回/下一步 | 假开关、无反应死入口 |

## 待用户确认与残余风险

1. **范围打包**：本 change 用一个 superseding change `ade-agent-hosting` 承载六个 capability delta 与 P1–P8 分阶段任务（不拆成多个 change 排队）；用户已授权方案 A 与漂移补齐，且旧 change 3/12 目录/approvals 不改。
2. **UI 一级导航（已确认）**：方案 A 的“对话 / 会话 / 工作区 / 工单 / 定时任务”5 项，配合会话与工作区双列「选定工作区 / 实际执行位置」及位置三态；设置与诊断收在左下角，本 change 草案的三入口 IA 与禁用词收窄条款已由本规格显式 supersede。
3. **Driver 验证失败策略**：官方接口若最终不能支持某项能力（如 Claude 的 host 权限响应或某 Driver 的运行中接管），规格要求不声明并在 UI 明示不支持/下一步；最终整体验收仍要求至少一个 Driver 真实完成运行中接管续聊，且每类 Driver 至少真实闭环或记录明确阻塞，不以 mock 充数。
4. **执行器回退默认值**：默认不静默回退，只有目标显式授权候选/次数才自动回退；请确认该保守默认。
