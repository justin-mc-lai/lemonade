# desktop-conversation-workbench 规格独立评审（Round 2）

- Verdict: REQUEST_CHANGES
- Verifier: `verifier:cacbe2fc48616679`
- Frozen change SHA-256: `faaf6f36d2981cbb5ed2e5af78e81c8bd83d614f085014879e403dda4da8802f`
- Blocker: 1
- Major: 2
- Minor: 2（记录，不阻断自动批准）

Hash 输入：`README.md`、`design.md`、`proposal.md`、`specs/desktop-conversation-workbench/spec.md`。排除 `tasks.md` 与 `.openspec.yaml`。哈希由 `scripts/openspec_gate.py::sha256_change(Path('openspec/changes/desktop-conversation-workbench'))` 计算。本轮只读评审未修改任何文件；本报告只写入本文件路径。

## 机器校验

| 命令 | 结果 |
| --- | --- |
| `openspec validate desktop-conversation-workbench --strict` | `Change 'desktop-conversation-workbench' is valid`，EXIT=0 |
| `python3 scripts/openspec_gate.py --repo . --no-validate` | `lemonade openspec gate passed`，EXIT=0 |
| `sha256_change(Path('openspec/changes/desktop-conversation-workbench'))` | `faaf6f36d2981cbb5ed2e5af78e81c8bd83d614f085014879e403dda4da8802f` |
| Requirement / scenario 规模 | 11 requirements / 34 scenarios；重复 scenario 标题 0；requirement 首个正文段落最长 497 字符（<500） |
| Requirement 精确名称覆盖 | `prd-traceability.md` 列出 11/11 个当前 spec 精确 requirement 名称，按名称集合 `missing=[]`；标题写作“10/10”与实际 11 项不一致（见 Minor 1） |
| Roadmap 登记 | `docs/app/roadmap.md:38` 第 12 行 `desktop-conversation-workbench`，status=`planned`，acceptance 含步骤数、新概念、异常一步、0 账号、0 Provider/API Key、高风险二次确认；`planned` 状态下 gate 跳过批准记录校验 |

真实本机 CLI 只读复核（2026-12-21，复跑确认 round-1 记录仍成立）：

| 检查 | 实际输出 |
| --- | --- |
| `claude --version` | `2.1.339 (Claude Code)`，EXIT=0 |
| `opencode --version` | `opencode v2.4.3`，EXIT=0 |
| `codex --version` | `codex-cli 0.178.0`，EXIT=0 |
| `codex login status` | `Not logged in`，EXIT=1 |
| `opencode --standalone session list --format json --max-count 100` | `[]` |
| `claude agents --json --all` | 2 条真实会话 |

## Round-1 问题闭环表

| Round-1 编号 | 级别 | 本轮结论 | 依据 |
| --- | --- | --- | --- |
| B1 受管/已有会话去重引用冻结 `ListManagedSessions` 禁止字段 | Blocker | 已闭环 | `design.md:36` 明确改为逐受管会话签名 `GetSession` 读取 `observed_source`/`native_session_ref`，失败保守不隐藏；`spec.md:39,49-51`、`proposal.md:29-30`、`tasks.md:12,15` 同步。已核对 `internal/runtime/subscribe.go` 的 `sessionView` 含该两字段，`internal/runtime/managed_list.go` 与 `node.proto` 的冻结列表仍不含它们，故新路径不修改冻结读契约。 |
| B2 `start_session`/`import_session` 缺 cwd/工作区绑定 | Blocker | 已闭环 | `design.md` 命令表定义 `mode=session`/`mode=observed` 场景、节点分配 `workspace_root/sessions/<spaceShort>/<commandID>`（`0700`、无符号链接）、拒绝调用方 `cwd`、注入 `cwd/sandbox/approval_policy`，桌面不传路径；`spec.md:67,71,77-79,95,99`、`proposal.md:39-42`、`tasks.md:19-20` 同步。已核对 `internal/runtime/superbot_binding.go` 现有 `draft`/`attempt`/raw 行为可 additive 扩展，`adapters/codex/codex.go` 的 `parseConfig` 默认 `workspace-write`、`thread/start` 注入 `cwd`，`lemonade.md:165` 与 `docs/app/architecture.md:276` 要求一致。 |
| M1 工单审批聚合链与内部 ID 冲突 | Major | 已闭环 | `design.md:69-72` 定义 attempt 列表（最多 20）→ 带真实 `PrimarySessionID`/`NodeID` 的 attempt → 签名 `snapshot` 收集 `pending`，失败按 `approval_status`/`approval_note` 降级；审批用 `ah_` 句柄映射，不暴露内部 ID；`spec.md:121-135`、`tasks.md:21,23` 同步。 |
| M2 证据错误吞掉、六类无数据源、`RepoID` 泄漏 | Major | 已闭环 | `design.md:67-68` 改为五类真实证据、不拼接 `RepoID`、bundle 读失败 `&ticket,nil,err` 并映射 `evidence_status`；`spec.md:123,133-135`、`tasks.md:21,23` 同步。已核对 `internal/domain/ticket_shapes.go` 与 `frontend/desktop/backend/ticket_view.go` 的真实五组。 |
| M3 `session.restore`/`session.start` 请求契约与节点解析不完整 | Major | 已闭环 | `design.md:37-39` 给出 `ResolveSessionNode`/`ResolveAgentNode`/`ResolveObservedSessionNode`，命令表给出空目标/零前置条件、拒绝客户端 `node_id`、字段校验与稳定码；`spec.md:67,73-79,95,99`、`tasks.md:14,19` 同步。已核对 `internal/runtime/managed.go` 对非空目标/非零前置条件的真实拒绝。 |
| M4 模型标签与真实 model ID 混用 | Major | 已闭环 | `design.md:33` 明确 `models[].id` 传适配器、`display_name` 仅展示，`ResolveAgentNode` 按最近探测的 `models[].id` 校验；`spec.md:23,27,67,70`、`proposal.md:32`、`tasks.md:12,19` 同步。已核对 `adapters/codex/codex.go` 用 `cfg.Model` 传 `params["model"]`。 |
| M5 缺少 UX 验收指标与 roadmap 行 | Major | 已闭环 | `spec.md:165-175` 新增“极简 UX 验收指标” requirement 与两个 scenario；`design.md:97-99`、`prd-traceability.md:21-31`、roadmap 第 12 行同步。 |
| M6 key 并发/错单风险与 `ticket_list` 目标未定义 | Major | 已闭环 | `design.md:70-71` 要求 key 来自最近签名 `ticket_list`（TargetID=Space ID）、未知/过期 key 404 `not_found`、POST 带 key 重新确认可见性、无 key 兼容；状态/证据错误码分别映射；`spec.md:123,133-135`、`tasks.md:21` 同步。 |
| M7 重试与幂等语义不一致 | Major | 已闭环 | `design.md:59` 明确相同 ID 的 `in_progress`/`success` 幂等返回、`failure` 不再入队、UI 重试递增 `retry` 生成新 ID、重启 `not_found` 视为结果未知并刷新；`spec.md:151,157-159`、`tasks.md:19` 同步。 |
| M8 Codex 未登录证据规程与 `spec-validation.md` 占位 | Major | 部分闭环 | `design.md:118` 已给出真实 CLI 命令、判据与“未登录即阻塞不伪造”的规则；`spec-validate.txt`/`spec-gate.txt` 已落盘机器输出。但 `verification.md` 仍不存在，`spec-validation.md` 仍为占位；见 Major 2。 |
| m1 `send.prompt` 命名与 `SessionView` 字段不精确 | Minor | 已闭环 | `proposal.md:42-43` 改为 `session.send_prompt`；`design.md:35` 给出 `SessionView` 精确字段、受管/已有空值语义与 `read_only` 恒等关系。 |
| m2 `ListObservedSessionsResponse.errors` 被忽略 | Minor | 已闭环 | `design.md:36` 映射为中文 `session_notices`，`spec.md:39,53-55`、`tasks.md:12,15` 同步。 |
| m3 诊断字段口径冲突 | Minor | 部分闭环 | `design.md:86-87` 给出允许字段清单与脱敏规则，说明主界面不含内部术语；但允许字段用词与现有资产测试禁用词冲突；见 Major 1。 |
| m4 `BuildSessionDetail` 已有会话路径与失败语义 | Minor | 已闭环 | `design.md:40-41` 定义 `ObservedDetailSource`、`GetObservedSession` 目标、404 与 200 安全失败视图、`detail_status`/`detail_note`/`next_action`、不填缓存事件；`spec.md:57-59`、`tasks.md:13-15` 同步。 |
| m5 `prd-traceability.md` 名称覆盖不足 | Minor | 已闭环 | 当前 11 个精确名称全部列出，按名称集合 `missing=[]`；仅标题“10/10”与实际 11 项不一致；见 Minor 1。 |
| m6 工单视图状态/错误映射细节 | Minor | 已闭环 | `design.md:70-71` 统一 `failure` 词条、定义 HTTP 状态与 `status`/`diagnostic`/`next_action`、证据与交付摘要映射并禁止 `BundleRef`/`DeliveryID` 等内部 ID；`spec.md:123,137-139` 同步。 |

## 剩余问题

### Major（阻断自动批准）

1. **折叠诊断的允许字段文案仍会被现有资产测试判为禁用词。** `design.md:86` 规定诊断可显示“协议状态”和“设备密钥指纹短摘要”，`spec.md:151` 亦写“协议状态、…设备指纹短摘要”。但 `frontend/desktop/backend/superbot_ui_test.go:25-29` 对资产禁用 `协议` 与 `密钥`，`frontend/desktop/backend/ssh_bootstrap_test.go:155-158` 也禁用 `协议`。`design.md:87` 自己声明主界面与顶层面板不出现这些词，但没有给出诊断区如何既显示上述字段又通过资产禁用词断言的映射规则。需要在设计/规格中固定用户可见文案（例如只写连接状态/新鲜度/原因/工作区计数，或明确把诊断字段名改为不含禁用词的用户词汇）并注明测试约束；否则实现按现有文案写会直接触发已存在测试失败。

2. **Real-acceptance 证据规程文件仍缺失，`spec-validation.md` 仍是占位。** `spec.md:179,181-187`、`design.md:118`、`tasks.md:5,36,38,46` 与 `prd-traceability.md:19` 都把 `docs/app/verification/desktop-conversation-workbench/verification.md` 作为命令、证据路径与判据的唯一来源，但该文件在本轮评审时不存在；目录仅有 `prd-traceability.md`、`spec-gate.txt`、`spec-validate.txt`、`spec-review-2026-12-21-final.md` 与仍写“待 plan 阶段运行并记录 …”的 `spec-validation.md`。Round-1 M8 只补了 design 段落与两个机器输出文本，未满足“先有可复跑规程再实施”的闭环。需在 PASS 前创建并填写该证据规程（含 CLI 命令、API/日志/截图路径、未登录阻塞判据），并把机器校验输出与哈希补记到 `spec-validation.md`；本报告依任务要求不得修改除自身外的任何文件。

### Minor（记录，不阻断）

1. `prd-traceability.md:5` 标题写“Requirement 精确名称覆盖（10/10，missing=[]）”，但同一行列出 11 个名称且 spec 当前确为 11 个 requirement。名称集合无缺失，仅计数口径陈旧；建议改为“11/11”以免误读。

2. `ticket_control_test.go` 仍要求无 key 的 `{"action":"review_accept"}` 兼容并断言 `goal-next` 的精确 JS 片段，`fakeTicketControl` 目前只支持 `ticket`/`evidence` 两种读。`design.md:70-71` 已承诺无 key 兼容，但实施新目录/attempt 读取时必须同步扩展测试替身，否则既有测试会失败或被迫降级为不含新能力；本轮规格未明确该测试替身迁移边界，记录为实施注意项。

## 复核确认一致的部分

- Round-1 两个 Blocker 和六个 Major 的核心契约已按真实代码可实现路径改写：签名 `GetSession` 去重、节点分配 `0700` 隔离目录、空目标/零前置条件导入、模型 ID 校验、五类证据、错误透传、key 绑定的评审验收、重试新命令 ID 与重启未知结果均已进入 design/spec/tasks。
- 产品边界真实：定时任务 `unsupported`；Claude Code/OpenCode 只读且模式项禁用标“未接入”；Codex 未登录如实记录，不以夹具冒充真实成功；主界面无 Provider/API Key/密钥输入。
- 只读会话无写控制：`spec.md:39,45-47`、`design.md:40`、`tasks.md:13,15` 与 `frontend/desktop/backend/session_detail.go`、`fix_test.go` 中 `TestObservedSessionHasNoControls` 一致。
- 冻结契约改动边界：`proposal.md` 的 Modified Capabilities 明确“无”，仅 additive `session`/`observed` 场景绑定；`internal/runtime/superbot_binding.go` 现有 raw 场景透传行为可保留。
- 工单数据链真实：`ticket_list` 目标 Space ID、证据按 `bundle_id` 签读、`review.decide` 的 `illegal_transition`/`bundle_stale`/`evidence_digest_mismatch` 稳定码，均与 `internal/control/ticket_read.go`、`ticket_delivery.go` 一致。
- 机器校验与 roadmap 登记通过；requirement/scenario 规模与首段长度在 round-1 口径内；本轮 Verifier 未修改工作树。

## 自动批准记录与边界

- 本轮 Verdict 为 REQUEST_CHANGES，不满足自动批准条件；未写入批准记录、未修改 roadmap、change 文档、证据文件或代码。
- 返修后需由新的 fresh verifier 重新评审并重新计算冻结哈希；仅在 PASS 且 gate 所需证据/批准记录条件满足后，按仓库规则记录自动批准（`mode=automated; human_approved=false`、operator 为 verifier、哈希匹配），不伪造人工批准。
