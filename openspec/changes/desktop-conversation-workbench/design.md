# Design

## 目标与非目标

目标：方案 B 深色对话中心成为生产默认桌面 UI；所有显示状态来自桌面后端对控制面、节点 daemon 与本机 Agent CLI 的签名读取和权威命令结果。会话详情能打开真实 Claude Code、OpenCode、Codex 已有会话时间线；Codex 受管会话能从 UI 真实启动、发指令、处理审批、暂停/恢复/停止，并按真实可恢复能力导入已有会话；工单从控制面真实列表进入详情并展示里程碑、五类真实证据、交付摘要、真实待审批与下一步。

非目标：不接模型 Provider、不读取/保存/测试 API Key；不修改节点/控制面既有冻结命令类型、字段与读契约；不扩展 Claude Code 与 OpenCode 的写入能力或模式切换；不实现定时任务调度器（无真实后端时只读显示未接入）；不归档、不合并 main、不发布；不伪造人工批准。

## 数据所有权

| 数据 | 所有者 | 桌面端角色 |
| --- | --- | --- |
| 本机 Agent 探测、已有会话、事件、受管会话进程、待审批、恢复/启动/指令结果 | 节点 daemon（经适配器调用本机 CLI） | 只经 `internal/client` 签名读与签名命令消费；不直接读磁盘或写状态 |
| Space、成员与权限、工单、Attempt、证据、评审、交付、SuperBot 目标 | 控制面 | 经签名 `ticket_list`（目标为 Space ID）/`ticket`/`evidence`/`attempt` 与 SuperBot 接口读取；写入走签名命令 |
| 设备身份私钥、视图缓存、草稿、UI 选中态、详情句柄与审批动作句柄映射 | 桌面设备本机 | 私钥仅本机签名；缓存只用于离线/失败降级展示并标记 stale；句柄映射仅内存、重启后重新生成 |
| 模式/权限输入项（Codex 沙箱、审批策略、可选模型 ID） | 桌面 UI 收集，节点/适配器校验并执行 | 仅作为 `session.start` 参数传给节点；启动后以节点返回能力/状态为准 |
| 受管会话隔离目录（新建与导入） | 节点 daemon | 由节点在 `--workspace-root` 下分配，桌面不传路径、不显示路径 |
| 定时任务 | 当前无所有者（未实现） | 只展示未接入说明，不保存开关，不发命令 |

## 真实能力依据（核对日期 2026-12-21）

| Agent | 本机 CLI 实测 | 仓库适配器真实能力 | 生产 UI 行为 |
| --- | --- | --- | --- |
| Claude Code | `2.1.339 (Claude Code)`；`claude agents --json --all` 返回真实会话；`~/.claude/projects/*/*.jsonl` 可读 | 能力 `history.discover`+`probe`；restrictions `read_only_observation`、`no_blocking_hooks`；探测来自 `claude --version`、`agents --json --all`、`auth status`；控制方法返回 `unsupported_capability` | 展示真实会话列表/详情与事件时间线，标注“只读观察”；权限模式（Plan/Ask/Accept Edits/Auto/Bypass）只做说明并标“未接入”，不可切换；无写控制 |
| OpenCode | `opencode v2.4.3`；`opencode --standalone session list --format json --max-count 100` 当前返回 `[]` | 能力 `history.discover`+`probe`；restrictions `read_only_observation`；探测来自 `opencode --version`、`opencode models`；恢复不支持 | 真实展示空会话状态或真实发现的会话；Build/Plan 仅说明并标“未接入”，不可切换；无写控制；不提供假导入 |
| Codex | `codex-cli 0.178.0`；`codex login status` 当前返回 `Not logged in`（EXIT=1）；app-server JSON-RPC 支持 `thread/start`、`thread/resume`、`turn/start`、`turn/interrupt`、`model/list`、`thread/list`、`thread/read` | 能力 `session.start`、`session.send_prompt`、`session.pause`、`session.resume`、`session.stop`、`session.interrupt`、`approval.intercept`、`history.discover`、`probe`；restrictions `app_server_experimental`；解析 `sandbox` 与 `approval_policy`；已观察会话 `restore_supported=true` | 真实展示探测状态/原因/模型标签/版本/限制；沙箱三档与审批两档作为新会话 `session.start` 的真实配置经服务器校验；高风险 `danger-full-access`/`never` 必须二次确认；运行中会话只展示启动时配置不允许热切换；未登录时启动按钮禁用并显示原因，命令失败如实显示 |

若本机 Codex 未登录，真实受管模型轮次会被 CLI 拒绝；验收记录真实失败与登录阻塞，不把测试夹具或 mock 当作真实模型闭环。

## 后端设计

### 视图模型与数据来源

- `AgentView` 增加 `version`、`installed`、`availability`（节点探测状态值，仅用于映射用户文案）、`model_selection`、`restrictions`、`models`（`[{id, display_name, is_default}]`）与 `unavailable_reason`；`model_labels` 保留为 `display_name` 列表。`id` 是传给适配器的真实 model ID，`display_name` 只用于展示。`ClientAdapter.Agents` 从 `ListAgents` 映射上述字段；`nodeID` 放在 `AgentObservation.NodeID` 内部字段，不再塞入能力列表。`buildNodes` 只向响应暴露白名单能力名（`session.start`、`session.send_prompt`、`session.pause`、`session.resume`、`session.stop`、`session.interrupt`、`approval.intercept`、`history.discover`、`probe`、`stream.live`、`fork`、`checkpoint`），过滤 `node:` 前缀与其他内部标记。`unavailable_reason` 由后端按 availability/reason code 映射为中文用户词汇（如“尚未登录本机 Agent CLI”“本机尚未安装该 Agent CLI”“当前没有可用的模型组合”），不把原始码放入主界面。Agent 可用判定保持 `available && len(models)>0`，否则 `status=unsupported`。
- `SessionView` 增加 `title`、`event_count`、`restore_supported`、`read_only`、`detail_key`；`is_observed` 与 `read_only` 恒等。受管会话：`is_observed=false`、`read_only=false`、`summary=""`、`title=""`、`event_count=0`、`restore_supported=false`。已有会话：`is_observed=true`、`read_only=true`、`title`/`summary`/`model_label`/`updated_at`/`event_count`/`restore_supported` 来自节点 `ObservedSessionView`，`capabilities=[]`。`detail_key` 是桌面后端生成的不透明 API 句柄（`dk_` + `sha256(nodeID + "\x00" + adapter + "\x00" + sessionID)` 前 16 位十六进制），不是节点/控制面对象 ID；`/api/workbench` 返回它，App 在内存映射 `detail_key → {nodeID, sessionID, adapter, observed}`。`/api/session-detail` 与 `/api/commands` 接受 `detail_key` 作为 `session_id` 值；未注册值仍按旧 raw session_id 查找以兼容既有测试与调用方。UI 不显示 `session_id`/`detail_key` 文本。
- `ClientAdapter.Sessions`：受管会话来自各节点签名 `ListManagedSessions`；已有会话来自各节点签名 `ListObservedSessions`。**去重不使用 `ListManagedSessions` 的缺失字段**：对每个受管会话，桌面后端发签名读 `GetSession`（`RequestKind=session`，`TargetID=sessionID`，节点 `GetSession` 返回含 `observed_source` 与 `native_session_ref` 的 `SessionView`）。若某受管会话的 `observed_source` 等于 `adapter:nativeID`，或其 `native_session_ref` 等于 `adapter:nativeID` / `nativeID` / 以 `":"+nativeID` 结尾，则隐藏同节点同适配器的该只读条目，保留受管会话。`GetSession` 失败时不隐藏任何只读条目，受管条目仍显示（去重是保守最佳努力，不产生假隐藏）。`ListObservedSessionsResponse.errors` 不丢弃：`ClientAdapter` 记录每条 `{agent, reason_code}`，映射为中文说明放入 `WorkbenchView.session_notices`（不暴露原始码），UI 显示“某 Agent 已有会话暂时无法读取”而非伪装成空列表。
- `ResolveSessionNode`：缓存命中优先；否则签名 `ListManagedSessions` 查节点；若受管列表无此会话但已有会话列表（缓存或签名 `ListObservedSessions`）存在该会话，返回 `unsupported_capability`（只读会话拒绝写命令），否则 `not_found`。
- `ResolveAgentNode(ctx, rr, adapterName, commandType)`：先查缓存工作台节点 Agent，再对每个节点签名 `ListAgents`；匹配条件为 Agent 名等于 `adapterName`、`available=true`、`capabilities` 包含 `commandType`。多节点匹配时取节点 ID 字典序最小者（确定性）；找到 Agent 但不可用或不含能力返回 `unsupported_capability`，完全无该 Agent 返回 `not_found`。返回值只在后端使用，不进入 HTTP 响应。
- `ResolveObservedSessionNode(ctx, rr, adapterName, nativeSessionID)`：先查缓存工作台已有会话（`is_observed`、`adapter`、`session_id==nativeID`），再对每个节点签名 `ListObservedSessions`（`adapter=adapterName`）匹配 `native_session_id`，读取 `restore_supported`；未找到返回 `not_found`，找到但 `restore_supported=false` 返回 `unsupported_capability`。
- 已有会话详情：`ClientAdapter.ObservedSession(ctx, nodeID, rr, adapterName, nativeSessionID)` 发签名读 `observed_session`（`TargetID=adapterName+":"+nativeSessionID`），调用节点 `GetObservedSession`，返回 `ObservedSessionData{Session, Events}`。`Builder.BuildSessionDetail` 对 `IsObserved` 会话优先走可选接口 `ObservedDetailSource`，映射归一化事件（`seq/kind/role/text/tool_name/approval_status/occurred_at`）到 `SessionDetailView.ObservedEvents` 与 `ObservedSession` 元数据（标题、摘要、模型、更新时间、事件数、只读、恢复支持）；终端、文件树、diff 保持 `unsupported` 与只读说明；`Capabilities` 为空且不生成任何 UI 控制。未实现 `ObservedDetailSource` 的旧测试替身走原 `Snapshot` 回退路径。受管会话保持 `Snapshot` 路径，待审批与能力来自节点快照。
- 详情失败与 HTTP 语义：`/api/session-detail` 仅对未知句柄/会话返回 404 `not_found`；会话存在但签名读失败时返回 HTTP 200 `SessionDetailView`，`detail_status` 为 `failure`（`path_unavailable`/`control_plane_offline`/`relay_unavailable`/`authorization_unavailable` 等映射为 `offline`），`detail_note` 为中文说明，`next_action` 为 `retry`（重新请求详情），`observed_events`/`approvals` 为空且不填缓存事件；终端/文件树/diff 为 `unsupported`。受管快照失败同样写 `detail_status`/`detail_note`/`next_action`，保留上次已知会话摘要但不伪造控制可用。
- 离线/失败降级：`Builder.BuildWorkbench` 沿用签名读失败时保留上次安全缓存并标 `stale`、无缓存标 `offline`、下一步为重试；缓存安全视图不保存会话正文。

### 真实命令面

所有命令复用 `CommandService`：请求 JSON（含 `retry` 序号）生成稳定 `cmd_<24hex>`；相同请求重复提交幂等，不重复入队；签名 envelope 由设备私钥生成；命令先由 `Submit` 入队，再轮询 `ReadResult` 直到权威终态（completed/failed/rejected）才在 UI 显示成功或失败。`CommandResult` 增加 `session_id`（来自节点 `SubmitCommandResponse`/`GetCommandResult` 的 `session_id`，用于启动/导入后刷新定位）与 `reason_code`（仅后端/UI 词汇映射用，不直接显示）。

`CommandRequest` 字段：`kind`、`space_id`（服务端覆盖）、`session_id`（`detail_key` 或旧 raw session ID；导入时为已有会话原生 ID）、`approval_id`（动作句柄）、`text`、`adapter`、`model`、`sandbox`、`approval_policy`、`retry`（失败重试递增序号，默认 0）；HTTP 层拒绝客户端传入 `node_id`（返回 400 `invalid_payload`），`node_id` 仅保留在 `CommandService` 内部供单元测试直接调用。

| UI 动作 | 桌面 `CommandRequest.Kind` | 节点命令类型 | 节点路由、校验与载荷 |
| --- | --- | --- | --- |
| 启动 Codex 受管会话 | `start_session` | `session.start` | 服务端经 `ResolveAgentNode(adapter="codex", "session.start")` 选节点；`adapter` 仅允许 `codex`（其他返回 `unsupported_capability`）；校验 `sandbox ∈ {read-only,workspace-write,danger-full-access}`（缺省 `workspace-write`）、`approval_policy ∈ {on-request,never}`（缺省 `on-request`）；`model` 非空时须属于该节点最近一次签名探测的 `models[].id`（缓存缺失时先签名 `ListAgents` 校验），否则 `invalid_payload`。`Target` 仅含 `NodeID`，`SessionID`/`IncarnationID` 为空，preconditions 全零。场景 JSON：`{"lemonade_workspace":{"mode":"session","sandbox":"…","approval_policy":"…"},"model":"<id>"}`（`model` 为空时省略）。节点 `resolveSuperbotScenario` 新增 additive `mode=session`：拒绝调用方 `cwd`、严格字段（未知字段 `invalid_payload`）、校验枚举（非法 `invalid_payload`）、在 `workspace_root/sessions/<spaceShort>/<commandID>` 创建 `0700` 无符号链接隔离目录，并注入 `cwd`、`sandbox`、`approval_policy`；`workspace_root` 缺失/相对或目录被符号链接/非目录替换返回 `invalid_state`。桌面不传路径 |
| 导入已有会话 | `import_session` | `session.restore` | 服务端经 `ResolveObservedSessionNode(adapter, nativeID)` 选节点并确认 `restore_supported=true`；不满足返回 `unsupported_capability` 不入队。`Target` 仅含 `NodeID`，`SessionID`/`IncarnationID` 为空，preconditions 全零（满足冻结 restore 校验）。场景 JSON：`{"lemonade_workspace":{"mode":"observed","sandbox":"workspace-write","approval_policy":"on-request"}}`。节点 `handleSessionRestoreTx` 在入队前调用 `resolveSuperbotScenario`；additive `mode=observed` 与 `mode=session` 相同地拒绝调用方 `cwd`、校验枚举、在 `workspace_root/sessions/<spaceShort>/<commandID>` 分配隔离目录并注入 `cwd/sandbox/approval_policy`；**不复用原会话工作目录，不写用户现有 checkout**。无 `lemonade_workspace` 的 raw scenario 保持 change 1–9 原样透传 |
| 发送指令 | `send_prompt` | `session.send_prompt` | 经 `ResolveSessionNode`；仅受管会话且能力含 `session.send_prompt`；已有只读会话返回 `unsupported_capability` |
| 审批/拒绝 | `approve` / `reject` | `approval.resolve` | 必须有动作句柄且属于当前待审批（会话详情来自节点快照；工单详情由后端句柄表解析为真实审批、会话与节点）；节点拒绝/过期/失败以权威结果为准 |
| 暂停/恢复/停止/中断 | `pause`/`resume`/`stop`/`interrupt` | 对应节点命令 | 经 `ResolveSessionNode`；只对受管会话；能力不满足返回 `unsupported_capability`；停止载荷 `reason=user`；中断载荷空结构；目标含真实 `SessionID` |
| 刷新 | 不适用（读接口） | 无 | UI 重新请求 `/api/workbench`、`/api/session-detail`、`/api/goal-review` |

重试、幂等与重启恢复：`Submit` 对 `in_progress`/`success` 的同一命令 ID 返回既有状态且不重发；`failure` 状态同一命令 ID 不再入队（节点会按命令 ID 重放旧终态），返回 `failure` 并提示重试。UI 的“重试”递增 `retry`，生成新命令 ID 重新提交；旧命令 ID 的节点 inbox/控制面结果缓存仍按原命令 ID 幂等，不重复执行旧命令。桌面 `CommandTracker` 与 `nodeOf` 仅在内存，进程重启后 `ReadResult` 返回 `not_found`；UI 将其视为“结果未知”，触发刷新工作台/快照恢复真实状态，不显示成功。

失败映射：未知会话/节点 `not_found`，请求字段非法 `invalid_payload`，缺少能力/只读/不可用 `unsupported_capability`，节点离线/超时返回真实传输失败，状态不允许返回节点原因码映射的用户提示；UI 展示失败文本并提供刷新重试，不显示成功。

### 工单目录、详情、证据、审批与下一步

- `ControlTicketReader` 实现 `TicketCatalog` 接口（`ListTickets(ctx)`、`ReadTicketByKey(ctx, key)`、`ReadTicketDetail(ctx, key)`），全部经 `TicketControl.ReadTicket` 签名读：`ticket_list` 的 `TargetID` 必须为 `SpaceID`；对可见工单逐个签名读 `ticket`（`TargetID=ticket_id`）；若 `Delivery.BundleRef` 非空再签名读 `evidence`（`TargetID=bundle_id`）。每个工单生成不透明 key = `sha256(ticket_id)` 前 16 位十六进制；`ControlTicketReader` 在内存保存最近一次 `ticket_list` 的 `key→ticket_id` 映射。响应只带 key 与安全字段，不带 `ticket_id`、`attempt_id`、`bundle_id`、`workspace_resolution_ref`、`node_id`、`session_id` 等内部 ID。
- `TicketReviewView` 扩展字段：`catalog`（`[{key, title, goal, state_label, state_icon, state_status, milestone_done, milestone_total, next_hint, current}]`）、`current_key`、`status_icon`、`milestones`（`[{text, state_label, state_icon}]`）、`delivery`（`{state, state_label, state_icon, note}`，仅来自 `DeliveryRecord.State` 经 `localspace.DeliveryStateVocab` 映射，不含 `BundleRef`/`DeliveryID`/`CandidateAttemptID`/`DecisionRef`）、`approvals`（`[]ApprovalView`）、`approval_status`（`empty`/`success`/`failure`/`offline`）与 `approval_note`、`evidence_status`（`empty`/`success`/`failure`/`offline`）与 `evidence_note`、`schedule_state`。保留既有 `status/goal/progress/risk/steps/concept/evidence/next_action/diagnostic`。
- 证据只保留真实五类：`commits`（提交）、`diffs`（变更）、`tests`（测试）、`risks`（风险）、`open`（遗留），对应 `EvidenceBundleShape` 的 `CommitEvidence`/`DiffEvidence`/`TestEvidence`/`RiskEvidence`/`Unresolved`；不新增无数据源的“待补充”组。`Source` 不拼接 `RepoID`：提交/变更为“本机记录”，测试为“本机执行”，风险为“本机记录”，遗留为“目标记录”。测试结果映射 `passed`→通过、`failed`→失败、其他→未运行。空组显示“暂无…”；工单没有 `Delivery.BundleRef` 时 `evidence_status=empty`、`evidence_note="尚未提交交付证据"`、`evidence=nil`。
- 证据读失败不吞错：`ReadCurrentWithContext` 在 bundle 读失败时返回 `&ticket, nil, err`；`TicketCatalog` 详情返回 `EvidenceStatus=failure`（`path_unavailable`/`control_plane_offline`/`relay_unavailable`/`authorization_unavailable` 记为 `offline`）与中文 `EvidenceNote`，工单摘要、里程碑与下一步仍保留，`evidence=nil`。
- 待处理审批：仅对选中工单的 attempt 列表（最多 20 个）逐个签名读 `attempt`（`TargetID=attempt_id`），过滤 `PrimarySessionID` 与 `NodeID` 非空的 attempt；对每个此类 attempt 用 `DetailSource.Snapshot` 向 `NodeID` 发签名 `snapshot` 读（`TargetID=PrimarySessionID`），收集 `pending_approvals` 中 `status=="pending"` 的项。快照失败不导致整页失败：记录 `approval_status=failure/offline` 与中文 `approval_note`，其他 attempt 的审批继续展示；全部成功且无待审批时 `approval_status=empty`、`approval_note="暂无待处理审批"`。响应中的审批项用后端内存动作句柄 `approval_id = "ah_" + sha256(nodeID+"\x00"+sessionID+"\x00"+approvalID)[:16]`，映射 `{nodeID, sessionID, approvalID}`；UI 不显示句柄文本。`POST /api/commands` 收到 `approve`/`reject` 且 `session_id` 为空时按句柄解析目标节点、会话与真实审批 ID。会话详情中的 `approval_id` 维持节点快照值作为同一动作句柄语义（既有测试断言 `a1`），仅用于提交，不在 UI 显示。
- `GET /api/goal-review`：无 `key` 读取当前选中工单（既有兼容）；`key` 必须来自最近一次签名 `ticket_list` 可见集合（必要时先刷新目录），未知/不可见 key 返回 404 `not_found`；`key` 命中时把当前选中更新为该工单并返回其详情。读取失败返回 HTTP 200 安全视图：`status=offline`（或 `unsupported`）、`diagnostic` 脱敏原因、`next_action={kind:"retry", enabled:true}`、`catalog=[]`，不返回示例工单。无可见工单返回 `status=empty`、`catalog=[]`、下一步 `new_ticket`。状态词统一用 `failure` 而非 `failed`。
- `POST /api/goal-review`：`goalReviewRequest{Action, Goal, Key}`；`review_accept` 带 `key` 时按该 key 解析工单（重新签名 `ticket_list` 确认仍可见，不依赖可变当前选中），不带 `key` 时沿用当前选中（保持既有测试兼容）。先签名读 `ticket` 并检查 `state=="review"`，不满足返回 409 `illegal_transition`；再读 `evidence`：读失败返回 502 与真实原因码（`path_unavailable`/`control_plane_offline`/`authorization_unavailable` 等），不伪装成 `evidence_incomplete`；无 `BundleRef` 或 bundle 缺失或 digest 为空返回 400 `evidence_incomplete`。随后提交签名 `review.decide`（`DeciderKind=human`、`EvidenceAckDigest`），控制面返回的 `bundle_stale`/`evidence_digest_mismatch` 原样映射 409/400，`illegal_transition` 映射 409，其他真实错误透传；不标记交付成功。`new_ticket` 保持既有行为；`refresh`/`wait`/`result` 返回 ok；未知 action/字段 400 `invalid_payload`。

### 定时任务

当前仓库无调度持久化、命令或节点执行契约，且 `lemonade.md` 将定时任务列在 MVP 之外。后端工作台响应带 `schedule_state=unsupported` 与 `schedule_note="定时任务尚未接入，当前版本不提供创建或开关"`；UI 只读展示“定时任务尚未接入”卡片，无开关、无假任务、不发命令。后续若实现需新增控制面/节点契约与权限审计。

## UI 设计（方案 B 生产落地）

结构：左侧 60px 图标栏（对话、会话、定时任务、Agent、诊断/连接）；中间主区（对话主线或详情）；右侧 320px 上下文（工单摘要、会话列表、Agent 能力摘要）。整体深色高保真继承 `.audit/ade-ui-prototypes` 方案 B 视觉 token 与排版，但移除原型切换栏、静态示例和演示交互。

- 对话主线：顶部标题与刷新/新鲜度；SuperBot 目标表单、草案（完成标准、里程碑、停止条件、澄清问题与回答、根目录）、确认/替换/重试操作、进度与提醒继续调用现有真实 `/api/superbot/*` 接口；原有目标卡片可打开关联工单。输入区带 Agent 模式入口与“启动受管会话”真实动作。
- 模式/能力可视化：所有 Agent 卡片/模式面板读取 `/api/workbench` 的节点 Agent 真实数据。Claude Code 与 OpenCode 的模式选项从真实后端能力判断为只读说明并标“未接入”，不可选；若 adapter 未来声明控制能力，UI 不以硬编码假定可写。Codex 模式面板显示沙箱与审批策略选项，选择结果仅在点击“启动受管会话”时作为真实 `start_session` 参数提交；高风险选项弹出确认层（Escape/取消可关闭，默认焦点安全），确认后才提交；探测不可用/未登录时禁用启动并展示后端 `unavailable_reason`；已有会话详情展示启动时实际模式信息或当前能力清单，不伪造实时切换。
- 会话列表/详情：列表显示来源（受管/只读）、Agent 名称、标题、模型标签、状态文字+图标、更新时间；点击详情通过 `/api/session-detail?session_id=<detail_key>` 读取。受管详情显示能力控制（发送、暂停/恢复/停止/中断）与待审批卡片，按钮仅在能力允许且状态匹配时可用；已有只读详情显示“只读观察”横幅、真实事件时间线、空状态、以及仅在 `restore_supported=true` 时启用的“导入为受管会话”按钮。导入提交后显示真实进行中，轮询权威结果后才更新为成功/失败并刷新列表。`session_notices` 在会话区显示真实读取失败说明。
- 工单详情：从右侧摘要或目标卡片进入，显示真实目录与选中详情；证据五组；无审批时为空说明；批准/拒绝提交真实命令并刷新；评审验收带当前 key 提交并展示稳定错误。
- 定时任务：只读未接入说明。
- 诊断：折叠 `<details>` 仅显示不含资产测试禁用词的用户文案（连接状态、最近刷新时间、原因说明、设备指纹短摘要、工作区计数摘要）；后端 `Diagnostics.ProtocolStatus` 只映射为“连接状态正常/异常”用户文案，不在 HTML/CSS/JS 出现“协议”“密钥”“密码”等字段名或字样（`superbot_ui_test.go` 与 `ssh_bootstrap_test.go` 对生产资产禁用 `协议`、`密钥`、`provider`、`worktree`、`node_id` 等词，实现必须满足）。全部字段脱敏，不含路径或内部 ID；添加机器入口复用既有 `/api/add-machine*` 真实 SSH 首装流程。
- 安全与可访问性：主界面、顶层面板与折叠诊断的用户可见文案均不出现 Provider、API Key、密钥、协议、租约、worktree、内部 ID 或原始状态码（测试约束：`frontend/desktop/backend/superbot_ui_test.go` 与 `ssh_bootstrap_test.go` 对 `src/` 与 `assets/` 资产断言禁用词，新增文案必须避开这些词）；状态同时有图标与文字；交互控件有 `aria-expanded`/`aria-checked`/`role`；Escape 可关弹层并返回触发元素焦点；颜色不单独传意；1440×980 无横向溢出、无未捕获 JS 异常。生产资产（HTML/CSS/JS）不含原型示例会话/工单/活动、演示成功文案或 `ticket`/`provider`/`worktree` 等禁用词。

## 极简 UX 验收指标

| 主流程 | 用户步骤数 | 新概念（首屏一次性解释） | 异常一键下一步 |
| --- | --- | --- | --- |
| 说出目标并确认草案 | ≤2 步（输入提交、确认草案） | 工单、里程碑（≤2） | 澄清回答/重试/替换由 SuperBot 唯一下一步承接 |
| 启动 Codex 受管会话 | ≤3 步（打开模式入口选配置、高风险确认如适用、点击启动） | 受管会话、沙箱、审批策略（≤3） | 未登录→“在本机 Agent CLI 登录”；不可用→刷新 |
| 发送指令与处理审批 | ≤2 步（打开会话、点击批准/拒绝或发送） | 0 | 失败→重试/刷新 |
| 查看已有会话详情与导入 | ≤2 步（点会话、点导入；导入仅可恢复时可用） | 只读观察（1） | 不支持导入→说明；失败→重试 |
| 查看工单详情与验收 | ≤2 步（点工单、点验收/返回） | 证据（1） | 失败/离线→重试/刷新 |

审批或暂停 ≤2 步；0 账号；0 Provider/API Key 入口；添加机器沿用 change 7 ≤2 个产品决策；OS/SSH 主机密钥确认与高风险二次确认属安全确认不计折叠步数但必须展示影响、后果与撤销性。

## 失败、授权、只读、离线与恢复矩阵

| 路径 | 预期行为 |
| --- | --- |
| 正常 | 真实后端数据渲染；命令仅在权威 completed 后显示完成并刷新；start/import 返回新受管会话句柄 |
| 未授权/只读 | 节点/控制面拒绝签名读或写时返回稳定错误；只读会话无写控制，直接写请求返回 `unsupported_capability`；不展示成功 |
| 失败 | 命令 failed/rejected/超时保留真实失败信息；`retry` 递增生成新命令 ID 重试；不隐藏、不降级为假成功 |
| 离线/降级 | 工作台保留安全缓存并标 stale/offline；会话详情返回 200 安全失败视图（detail_status failure/offline、next_action retry）；工单返回 offline/retry；不保留误导性可操作状态 |
| 恢复 | 刷新重新执行签名读；页面重新打开从后端恢复真实状态；进程重启后未知命令结果标记“结果未知”并刷新，不伪造成功 |
| 去重与导入 | 受管会话经签名 GetSession 关联 `observed_source`/`native_session_ref` 去重；GetSession 失败保守不隐藏；导入成功后原只读条目消失、受管条目出现 |

## 测试策略与可验证交付

- 既有测试替身迁移边界：`ticket_control_test.go` 的 `fakeTicketControl` 目前只实现 `ticket`/`evidence` 读，实施目录/attempt 链时同步扩展其支持 `ticket_list`/`attempt` 读，并保留 `review_accept` 无 key 兼容、`new_ticket` 与 `goal-next` 精确 JS 片段（`$("goal-next").addEventListener("click",goalNextAction)`、`dataset.kind`、`{action:kind}`、`payload.goal=goal.trim()`、`"/api/goal-review"`）；`fix_test.go`、`backend_test.go`、`ssh_bootstrap_test.go`、`superbot_ui_test.go` 现有断言不削弱。
- Go 单元测试：`viewmodel`/`client_adapter` 映射（探测元数据、模型 ID/显示名、能力白名单、只读标记、恢复支持、GetSession 去重与失败保守、per-adapter 错误、事件映射、节点解析签名）、`commands` 编码与校验（start/import/stop/interrupt、非法参数、只读拒绝、模型 ID 校验、retry 新命令 ID、HTTP 拒绝 node_id）、`Builder.BuildSessionDetail` 已有会话路径与失败/缓存、工单目录/安全字段/五类证据/证据错误透出/待审批句柄与快照失败降级/`review_accept` key 绑定与错误码、离线/失败保持。
- 节点运行时测试：`mode=session`/`mode=observed` 隔离目录分配、0700、无符号链接、拒绝调用方 cwd、非法枚举/未知字段、`workspace_root` 缺失拒绝、raw 场景兼容、stop 清理空目录；`session.restore` 空目标/零前置条件。
- Go 集成测试：真实本地 control+node runtime 环境 + fake CLI（测试夹具）覆盖桌面端到节点命令闭环、审批与权威结果；真实本地 CLI 验收单独记录，不混同。
- 浏览器验证：真实 headless Chrome CDP 驱动生产桌面 `-web` 服务，验证方案 B 布局、真实会话/工单渲染、模式面板禁用/真实 Codex 配置与确认、只读详情与导入禁用、定时任务未接入、审批/命令反馈、折叠诊断、1440×980 无横向溢出、0 JS 异常；保存日志和截图。浏览器验收可用真实本地后端或注入确定性 HTTP 夹具后端验证 UI 状态，但不得把夹具结果记为真实 CLI 能力。
- 真实本机验收：启动真实本地 Space 与节点 daemon（desktop `-web` 零账号自举内嵌 control/node，使用本机真实 `claude`/`opencode`/`codex`），按 `verification.md` 规定采集 `claude --version`、`claude agents --json --all`、`opencode --version`、`opencode --standalone session list --format json --max-count 100`、`codex --version`、`codex login status` 原始输出，抓取 `/api/workbench`、`/api/session-detail`、`/api/goal-review` 真实响应与日志/截图；尝试真实 Codex `start_session` 并轮询权威结果。判定：若 `codex login status` 为 `Not logged in`（EXIT=1）或工作台 `codex` 为 `needs_auth`/不可用，则 `start_session` 必须返回真实拒绝/失败码且不产生会话，验证文档记录“blocked: codex 未登录”及原始输出，不声称受管闭环通过；若已登录则继续发送指令并完成一轮真实审批闭环。Claude 已有会话必须来自真实节点读取并在 UI 展示；OpenCode 空列表必须如实显示为空。
