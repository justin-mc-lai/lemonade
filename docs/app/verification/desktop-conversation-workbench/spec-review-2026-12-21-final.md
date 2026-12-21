# desktop-conversation-workbench 规格独立评审

- Verdict: REQUEST_CHANGES
- Verifier: `verifier:c1a60a319157614bf`
- Frozen change SHA-256: `c16f72ddc27733bffb43fe7b487f91035501889d1f158871dd8bbc2e1b0df1c0`
- Blocker: 2
- Major: 8
- Minor: 6（记录，不阻断）

Hash 输入：`README.md`、`design.md`、`proposal.md`、`specs/desktop-conversation-workbench/spec.md`。排除 `tasks.md` 与 `.openspec.yaml`。哈希由 `scripts/openspec_gate.py::sha256_change(Path('openspec/changes/desktop-conversation-workbench'))` 计算。

## 机器校验

| 命令 | 结果 |
| --- | --- |
| `openspec validate desktop-conversation-workbench --strict` | `Change 'desktop-conversation-workbench' is valid`，EXIT=0 |
| `python3 scripts/openspec_gate.py --repo . --no-validate` | `lemonade openspec gate passed`，EXIT=0 |
| `sha256_change(Path('openspec/changes/desktop-conversation-workbench'))` | `c16f72ddc27733bffb43fe7b487f91035501889d1f158871dd8bbc2e1b0df1c0` |

规格规模：10 requirements / 29 scenarios；重复 scenario 标题 0；purpose 410 字符；requirement 首个正文段落最长 457（<500）。`prd-traceability.md` 中 requirement 精确名称覆盖缺失 6/10（见 Minor 5）。

真实本机 CLI 核对（2026-12-21）：

| 检查 | 实际输出 |
| --- | --- |
| `claude --version` | `2.1.339 (Claude Code)` |
| `opencode --version` | `opencode v2.4.3` |
| `codex --version` | `codex-cli 0.178.0` |
| `codex login status` | `Not logged in`，EXIT=1 |
| `opencode --standalone session list --format json --max-count 100` | `[]` |
| `claude agents --json --all` | 2 条真实会话 |

## 阻塞问题（Blocker）

1. **受管/已有会话去重规则引用了冻结 `ListManagedSessions` 契约禁止返回的字段，当前代码无法实现该 MUST。**
   - `design.md:34` 规定：若受管会话的 `observed_source` 等于 `adapter:native_session_id`，或受管 `native_session_ref` 指向同一原生会话，则隐藏重复只读条目；`spec.md:39`、`spec.md:83` 将去重写为 MUST。
   - 冻结契约 `proto/lemonade/v1/node.proto:216-218` 明确 `ListManagedSessions` 响应只携带稳定 ID 与可观察状态，“adapter configuration, native references and paths are never part of this read”；`internal/runtime/managed_list.go:11-15` 同注释，`internal/runtime/managed_list.go:22-26` 的 SQL 也未选择 `observed_source`/`native_session_ref`；`internal/runtime/managed_list_test.go:39-49` 断言响应不含原生引用。
   - 当前桌面映射 `frontend/desktop/backend/client_adapter.go:264-271` 丢弃这两个字段；`client_adapter.go:105-131` 的去重键分别是 `nodeID:sessionID`（受管 `ses_...`）与 `nodeID:nativeSessionID`（已有原生 ID），两者不会相等，去重不会生效。
   - `proposal.md:41` 与 `spec.md:5` 又承诺不修改 change 1–10 冻结契约。设计必须给出不修改冻结读契约的可实现关联来源（例如逐会话签名 `GetSession`/`GetSnapshot`，其 `sessionView` 含 `ObservedSource`/`NativeSessionRef`，见 `internal/runtime/subscribe.go:106-126`、`internal/localapi/node_handler.go:54-64,75-87`，并说明读取时机、失败降级与无内部 ID 暴露），或明确撤回/调整去重 MUST；同时定义启动/导入后如何获知新受管会话 ID 以触发去重与刷新（当前 `CommandResultData` 无 `SessionID`，`client_adapter.go:28-35`，而节点响应 `SubmitCommandResponse.session_id` 已有该字段，`node.proto:65-74`）。

2. **`start_session`/`import_session` 的 cwd 与工作区绑定缺失，按现有代码会在 daemon 进程当前目录以 `workspace-write` 启动 Codex，违反工作区隔离约束。**
   - `design.md:44` 仅写校验沙箱/审批策略/模型并“适配器用真实 app-server 发起会话”，`design.md:48` 导入仅传 `Adapter` 与原生会话 ID；两处均未定义 cwd/工作区绑定，`CommandRequest`（`commands.go:16-23`）也没有工作区或 scenario 绑定字段。
   - Codex `parseConfig` 在 `Cwd` 为空时取 `os.Getwd()`（`adapters/codex/codex.go:112-131`），并把 `cwd` 传给 `thread/start`（`codex.go:177-183`）与 `thread/resume`（`codex.go:219-226`）；默认沙箱为 `workspace-write`（`codex.go:122-124`）。
   - 节点 `resolveSuperbotScenario` 在缺少 `lemonade_workspace` 时原样放行（`internal/runtime/superbot_binding.go:83-98`），只有 `draft`/`attempt` 模式会绑定受控目录（`superbot_binding.go:117-201`），`default` 模式返回 `invalid_payload`（`superbot_binding.go:199-200`）。
   - `lemonade.md:165` 要求“默认在节点创建托管 clone 或 worktree，不直接修改用户现有工作目录”；`docs/app/architecture.md:276` 规定“用户主 checkout 不作为受管写入目录”；冻结 `worktree-isolation` 规格第 7、26、40 行同样要求受管路径位于 `--workspace-root` 内。
   - 设计必须明确：桌面启动/导入如何选择或由节点分配受控工作区（draft/attempt 绑定或新建受管临时目录）、未绑定场景是否拒绝、导入恢复是否携带 scenario/cwd 以及只读/写权限默认值、UI 不暴露路径/内部 ID 时的选择方式（例如用户选择项目/目标而非路径），并给出对应节点校验与失败稳定码。

## 主要问题（Major）

1. **工单详情“待处理审批”的聚合来源、ticket→session→node 链路未定义，且与“不暴露内部 ID”存在边界冲突。**
   - `spec.md:111`、`spec.md:117-119` 与 `design.md:56` 要求从真实受管会话快照 `pending_approvals` 汇总审批，但 `TicketTargetShape`（`internal/domain/ticket_shapes.go:6-33`）没有 session ID；会话 ID 只在 `AttemptShape.PrimarySessionID`/`ChildSessionIDs`/`NodeID`（`ticket_shapes.go:84-103`）。`ticket_list` 只返回 `ticket_id` + `attempt_ids`（`internal/control/ticket_read.go:216-261`，第 256 行），`design.md:54` 的读取链路只有 `ticket_list`、`ticket`、`evidence`，没有 `attempt` 读步骤，也没有从 ticket/attempt 找到节点并读取会话快照的步骤。
   - 当前 `ApprovalView` 暴露 `approval_id`（`frontend/desktop/backend/types.go:172-178`），`design.md:46` 与 `commands.go:168-178`、`internal/runtime/command.go:561-575` 也要求审批命令携带真实 `ApprovalID`，而 `spec.md:111` 规定响应与界面 MUST NOT 暴露工单/Attempt/工作区/引用等内部 ID。必须明确：检查哪些 Attempt（仅最新/所有非终态）、如何从节点解析会话而不把 node ID 暴露给 UI、单个快照读取失败/离线时审批区如何如实降级、`approval_id` 是否经不透明 key 映射或作为动作句柄例外并给出词汇边界与测试。
   - `NodeView.NodeID` 当前为 `json:"-"`（`types.go:122`），无法从现有响应定位节点；`design.md` 未说明新增字段或后端内部解析。

2. **证据读取错误被吞掉，且“证据六类”中“待补充”没有真实数据源。**
   - `frontend/desktop/backend/ticket_control.go:102-104` 在证据签名读失败时返回 `&ticket, nil, nil`，把离线/未授权/协议失败伪装成“没有证据”；随后 `ticket_http.go:93-97` 的 `review_accept` 把所有错误（包括读失败、离线、未授权）统一返回 `evidence_incomplete`，违反 `spec.md:111`（失败/离线/空 MUST 如实返回并保留已知摘要）、`spec.md:125-127` 与 `design.md:57`、`design.md:50` 的失败映射。设计需区分“证据尚未提交”“证据读失败/离线/未授权”“证据不完整/摘要不匹配”，并定义保留工单摘要的 `stale`/`offline`/`failure` 视图。
   - `spec.md:111` 与 `design.md:56` 要求展示证据六类“提交/变更/测试/风险/遗留/待补充”，但 `EvidenceBundleShape`（`ticket_shapes.go:113-127`）只有 `CommitEvidence`、`DiffEvidence`、`TestEvidence`、`RiskEvidence`、`CheckpointRefs`、`Unresolved`、`Integrity`，`EvidenceView`（`ticket_view.go:31-37`）只有 Commits/Diffs/Tests/Risks/Open 五组；“待补充”没有对应真实字段，必须定义映射或缩减为真实五类并说明空组/缺证据展示规则。
   - `ticket_view.go:96,103` 将 `RepoID` 拼进用户可见 `Source`（“项目 ” + `c.RepoID`），属于内部 ID 暴露风险；现有测试 `ticket_test.go:45` 未禁止 `repo_id`，设计需规定项目显示名/脱敏来源。

3. **`session.restore`/`session.start` 请求契约与节点解析不完整，无法满足冻结的恢复校验和“UI 不传内部 node ID”。**
   - 冻结 `agent-adapters` 规格第 171 行要求 `session.restore` 目标 `session_id`/`incarnation_id` 必须为空且前置条件为零；节点 `internal/runtime/managed.go:269-276` 对非空目标返回 `invalid_payload`、对非零前置条件返回 `precondition_failed`。`design.md:48` 未写空目标/零前置条件；`commands.go:143-155` 总是把 `req.SessionID` 写入 `CommandTarget`，需明确导入路径不填该字段且不携带旧会话前置条件。
   - `design.md:44,48` 提到 `ResolveAgentNode`/`ResolveObservedSessionNode`，但未定义签名、请求字段与路由；当前 `NodeResolver` 只有 `ResolveSessionNode`（`viewmodel.go:50-52`），`ClientAdapter.ResolveSessionNode` 只查受管会话（`client_adapter.go:139-166`），`http.go:156-167` 仅在 `SessionID != ""` 时解析节点，且 `http.go:152-156` 声称 UI 不提供内部 node ID，却仍接受客户端传入的 `req.NodeID`（`CommandRequest.NodeID`，`commands.go:19`）。必须明确：启动无会话 ID 时如何由后端按 Agent 能力选节点、导入已有会话如何按 `adapter+nativeID` 解析节点、服务端拒绝/忽略客户端 NodeID、以及无可用节点/多节点冲突的稳定错误。
   - `session.start` 的沙箱/审批策略/模型/工作区绑定字段、`session.stop` 的 `reason=user`（`design.md:47`，`internal/domain/command.go:211-228`）与 `interrupt` 的 payload 均未在 `CommandRequest`/`commandPayload` 设计中给出；当前 `commandPayload` 仅支持 `send_prompt`/`pause`/`resume`/`approve`/`reject`（`commands.go:157-181`），需补完整请求 schema、校验位置（桌面入队前 + 节点适配器）和非法字段的稳定错误。

4. **模型“标签”与真实 model ID 混用，当前映射只保留展示名。**
   - `design.md:44` 与 `spec.md:59` 要求校验模型标签来自节点探测并传给 `session.start`；但 `agentFromProto` 只把 `m.GetDisplayName()` 放入模型列表（`client_adapter.go:252-262`），`AgentView.ModelLabels`（`types.go:104-111`）丢失 `id`、`is_default`、`model_selection`。Codex `thread/start` 发送 `params["model"] = cfg.Model`（`codex.go:180-182`），探测模型是 `ModelLabel{ID, DisplayName, IsDefault}`（`codex.go:824-846`、`node.proto:188-192`）。必须明确提交给适配器的是真实 model ID、展示给用户的是 display name，如何处理默认模型（`is_default`/`cli_default`）与空模型，以及启动前按节点当前探测结果校验而非信任缓存标签。

5. **缺少 roadmap 强制的极简 UX 验收指标，规格不满足“未说明的不进入实现”。**
   - `docs/app/roadmap.md:41` 要求每个 change 的 acceptance 写明主流程用户步骤数、需要理解的新概念数、异常路径的一键下一步；`docs/app/roadmap.md:42-48` 与 `docs/app/architecture.md:429-432` 给出目标与安全确认不计步规则。当前 spec 没有 UX 验收 requirement/scenario，只在 `prd-traceability.md:16` 追溯行写了“审批/暂停 ≤2 步、0 账号、无 Provider/密钥”，未覆盖方案 B 主流程（启动/发送/审批/导入/工单评审）步骤数、新概念数（如只读观察、受管会话、沙箱、审批策略、里程碑、证据、导入）及首次一句话解释、异常一键下一步。
   - 冻结 change 5/8/10 均有显式 UX 门槛（`openspec/changes/desktop-workbench/specs/desktop-workbench/spec.md:165-174`、`ticket-delivery/specs/ticket-delivery/spec.md:201-211`、`superbot-goal-intake/specs/superbot-goal-intake/spec.md:251`）。此外 `docs/app/roadmap.md` 当前没有 `desktop-conversation-workbench` 行，`scripts/openspec_gate.py:116-127` 只遍历 roadmap 已有行，因此 gate 通过不代表本 change 已登记；PASS 后需补 roadmap 行并把上述指标写入 acceptance。

6. **不透明工单 key 与 `review_accept` 的选中态语义存在并发/错单风险，且 `ticket_list` 目标与错误码未定义。**
   - `design.md:54-55` 规定 key 为 `sha256(ticket_id)[:16]`，`GET /api/goal-review?key=` 映射工单并“设为当前选中”，`POST /api/goal-review` 的 `review_accept` 作用于当前选中工单。GET 产生服务端选中态副作用，POST 不携带 key/版本/期望状态，刷新或并发切换后可能验收与界面显示不同的工单；需定义服务端 key→ticket 映射（必须来自签名 `ticket_list` 可见集合并绑定版本/刷新周期）、未知或过期 key 的 `not_found`、单写者/并发选择策略，以及 POST 携带 key（或等价绑定）并在目标不匹配时拒绝。
   - `ticket_http.go:93-97` 将 `ReadCurrentWithContext` 的任意错误折叠为 `evidence_incomplete`，未先检查工单状态 `review`；控制面真实错误（`illegal_transition`、`bundle_stale`、`evidence_digest_mismatch`，见 `internal/control/ticket_delivery.go:123-135`）必须透传映射为稳定错误而非统一伪装成证据不完整。
   - `ticket_list` 签名读的 `TargetID` 必须为 Space ID（`internal/control/ticket_read.go:217-219`；`internal/control/ticket_read_visibility_test.go:88`），`design.md:54` 未写明；`goalReviewRequest` 目前只有 `Action`/`Goal`（`ticket_http.go:53-56`），扩展后需保持无 key 兼容（现有测试 `ticket_control_test.go:188-219`）。

7. **重试与幂等语义和现有 `CommandService`/节点/控制面幂等实现不一致。**
   - `spec.md:147` 要求“重试使用相同命令请求保持幂等”，`design.md:40,81` 也要求失败后重试；但 `commands.go:89-105` 在 tracker 状态非 `idle` 时直接返回 `in_progress`（第 94-96 行），包括提交失败被标为 `failure`（第 101-103 行）或节点权威失败（`CommandTracker.Apply`，`viewmodel.go:505-518`）之后；此时同请求重试不会重新提交。节点按相同 command ID 重放 inbox 终态（`internal/runtime/command.go:94-104`），控制面按相同 command ID 重放缓存结果（`internal/control/ticket_commands.go:38-45`、`ticket_auth.go:98-118`）；而 `stableCommandID` 由请求 JSON 哈希得到（`commands.go:184-188`），重试同一请求会得到同一 ID 并重放旧失败，改请求内容则会生成新 ID。必须定义：提交传输失败后的同 ID 重试、权威失败后的新命令/重置策略、UI 重试按钮对应行为、以及 tracker 状态迁移。
   - tracker 仅在内存（`commands.go:46-55`），重启后 `ReadResult` 对旧命令返回 `not_found`（`commands.go:111-114`）；`spec.md:139,147` 要求刷新/重开页面恢复真实状态，设计需说明重启后如何通过节点快照/会话状态恢复或明确重新提交语义。

8. **Codex 未登录阻塞的验收证据规程缺失，且 `spec-validation.md` 仍是占位。**
   - `spec.md:77-79,155-159`、`design.md:27,90`、`tasks.md:37,45`、`prd-traceability.md:12` 要求记录真实阻塞与原始输出，但未给出可复跑命令、证据文件路径/格式和阻塞验收判据；`tasks.md:45` 引用的 `docs/app/verification/desktop-conversation-workbench/verification.md` 不存在（目录仅有 `prd-traceability.md`、`spec-validation.md`）。需明确：`codex --version`、`codex login status`（当前 `Not logged in`，EXIT=1）、真实 `/api/workbench` 中 Codex 的 `needs_auth`/不可用原因与启动禁用状态、真实 `start_session` 尝试的稳定失败码/原始结果、日志/截图保存路径，以及“探测真实失败 + 不伪造会话/成功”的判定条件。
   - `docs/app/verification/desktop-conversation-workbench/spec-validation.md:3` 仍写“待 plan 阶段运行并记录 ... 独立 verifier 结果”，tasks 1.2/1.3 所需的校验输出、哈希与本轮评审结果未落盘（参考上一 change 的 `spec-validate.txt`/`spec-gate.txt` 证据文件）；修复后应在 PASS 前补记机器校验原始输出与哈希。

## 非阻断问题（Minor）

1. `proposal.md:29` 将能力写为 `send.prompt`，真实冻结能力名为 `session.send_prompt`（`internal/adapter/adapter.go:16`、`spec.md:59`）；`proposal.md:20` 声称 `SessionView` 增加 `title`/`event_count`/`restore_supported`/`read_only`，但 `design.md` 未给出字段精确 JSON 名、受管会话空值语义，以及 `read_only` 与现有 `is_observed`（`types.go:114-125`）及 `Summary`/`title`（`node.proto:232-245`）的关系。
2. `ClientAdapter.Sessions` 忽略 `ListObservedSessionsResponse.errors`（`client_adapter.go:118-131`、`node.proto:247-250`、`internal/runtime/observed.go:138-147`）；单个适配器失败（如 Codex 未登录、CLI 不可用）会表现为“0 个已有会话”而非明确的不可用/空状态说明，与 `spec.md:35,49-55` 的如实说明要求存在缺口，需在节点/会话视图或列表说明中映射（不含原始码）。
3. 诊断字段口径冲突：`spec.md:139` 规定诊断不包含“协议细节或内部 ID”，`design.md:72` 复用现有 `Diagnostics`（`types.go:182-189`，含 `ProtocolStatus`/`EndpointHint`/`WorktreeSummary`），现有 UI 也渲染 `protocol_status`/`key_fingerprint`（`frontend/desktop/src/app.js:47-48,274`）；`architecture.md:423` 则允许内部信息进入折叠诊断。需统一允许字段清单、脱敏规则（例如 worktree 摘要不含路径）及“最近刷新”字段来源（当前 `Diagnostics` 无该字段，只有 `WorkbenchView.GeneratedAt`）。
4. `Builder.BuildSessionDetail` 的已有会话路径与失败语义需细化：当前只从上次缓存的 `WorkbenchView` 查找会话（`viewmodel.go:201-205,295-308`），快照失败时仍返回 HTTP 200 详情并带“last-known/unsupported”说明（`viewmodel.go:220-235`、`http.go:180-196`），且 `findSession` 仅按 `SessionID` 跨节点匹配（已有会话 `SessionID` 是原始原生 ID，`client_adapter.go:273-279`，可能跨适配器/节点冲突）。`design.md:35-36` 要求已有详情走 `GetObservedSession` 并返回真实错误状态，需定义缓存为空/过期时如何解析节点、错误 HTTP 状态与响应体、已有会话身份键（`adapter:nativeID`，`internal/runtime/observed.go:178-188`）及 API 是否允许返回原生 ID 或需不透明 key；同时 `SessionDetailView` 目前没有 `ObservedEvents` 字段（`types.go:128-138`）。
5. `prd-traceability.md` 中 requirement 精确名称只覆盖 4/10，缺少 `方案 B 桌面壳与真实数据来源`、`Agent 探测元数据与能力边界可视化`、`真实 Codex 受管会话生命周期与审批闭环`、`Agent 模式与权限控制真实性`、`授权、离线降级、失败恢复与诊断`、`真实本地验收与可复跑验证`；前序 change 约定为 missing=[]。第 16 行也未给出完整主流程步骤数/新概念数/异常一键下一步。
6. 工单视图细节：`design.md:57` 写 `offline`/`failed`，共享字典只有 `failure`（`types.go:17`）；`ticketReview` 读取失败返回 HTTP 200 的 `TicketReviewView`（`ticket_http.go:35-39`），需明确状态码、`status`/`diagnostic`/`next_action` 结构与目录失败语义；`BuildTicketReviewView` 的进展/风险来源（当前风险取 `CaseRecords` kind=risk 并默认“暂无已知风险”，`ticket_view.go:83-92`）与交付摘要需定义映射，且不得暴露 `DeliveryRecord.BundleRef`/`DeliveryID`/`CandidateAttemptID`（`ticket_shapes.go:72-80`）。

## 复核确认一致的部分

- 定时任务无真实调度后端，规格要求 `schedule_state=unsupported`、只读展示且不提供假开关（`spec.md:129-135`、`design.md:59-61`）与仓库实际一致；`OpSuperBotSchedule` 等离线门枚举不构成调度器。
- 已有会话详情签名读接口一致：`GetObservedSession` 目标必须为 `adapter:native_session_id`、`RequestKind=observed_session`，节点侧校验见 `internal/runtime/observed.go:178-188`，客户端见 `internal/client/client.go:323-329`，proto 见 `node.proto:252-256`；`restore_supported` 由 `restoreSupported` 仅对实现 `SessionRestorer` 且 `history.discover`+`session.resume` 的适配器为 true（`observed.go:18-26`、`internal/adapter/adapter.go:156-176`）。
- 观察会话只读：Claude/OpenCode 适配器仅 `history.discover`+`probe` 且带 `read_only_observation`；`BuildSessionDetail` 对 `IsObserved` 不生成控制（`session_detail.go:9-27`），节点命令对观察会话按受管会话查找拒绝。
- Wails 3.1 未提交基线保留：`cmd/lemonade-desktop/main.go:85,186-201` 默认 `runWailsShell(app.Handler())`，`-web`/`LEMONADE_DESKTOP_WEB`/`LEMONADE_DESKTOP_ADDR` 回退保留；`cmd/lemonade-desktop/wails.go` 使用 `application.New` 与系统 WebView；`go.mod:10` 固定 `github.com/wailsapp/wails/v3 v3.1.0`；`cmd/lemonade-desktop/wails_test.go` 覆盖上述接线；评审未修改工作树。
- 机器校验通过（见上表）；`openspec validate --strict` 与 gate 均 EXIT=0；requirement 首段长度均 <500。

## 自动批准记录与边界

- 本轮 Verdict 为 REQUEST_CHANGES，不满足自动批准条件；未写入批准记录、未修改 roadmap、change 文档或代码。
- 返修后需由新的 fresh verifier 重新评审并重新计算冻结哈希；仅在 PASS 后按仓库规则记录自动批准（不伪造人工批准）。
