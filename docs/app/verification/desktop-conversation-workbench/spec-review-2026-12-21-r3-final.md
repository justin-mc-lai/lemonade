# desktop-conversation-workbench 规格独立评审（Round 3 / Final）

- Verdict: PASS
- `verifier:dcw-r3-559e6200`
- Frozen change SHA-256: `2a952f8dd4dc29cbe6f8cd38b87f0dcec07667e6889756aa0e5c3ccbb67742ff`
- Blocker: 0
- Major: 0
- Minor: 2（记录，非阻断）

Hash 输入：`README.md`、`design.md`、`proposal.md`、`specs/desktop-conversation-workbench/spec.md`。排除 `tasks.md` 与 `.openspec.yaml`。哈希由 `scripts/openspec_gate.py::sha256_change(Path('openspec/changes/desktop-conversation-workbench'))` 计算，与 `docs/app/verification/desktop-conversation-workbench/spec-validation.md:36` 中 round 3 送审值一致。本轮为 fresh 独立只读评审；除本报告外未修改任何文件；PASS 不自动写入批准记录、不修改 roadmap。

## 机器校验

| 命令 | 原始输出 | EXIT |
| --- | --- | --- |
| `openspec validate desktop-conversation-workbench --strict` | `Change 'desktop-conversation-workbench' is valid` | 0 |
| `python3 scripts/openspec_gate.py --repo . --no-validate` | `lemonade openspec gate passed` | 0 |
| `python3 -c "import sys; sys.path.insert(0,'scripts'); from pathlib import Path; import openspec_gate; print(openspec_gate.sha256_change(Path('openspec/changes/desktop-conversation-workbench')))"` | `2a952f8dd4dc29cbe6f8cd38b87f0dcec07667e6889756aa0e5c3ccbb67742ff` | 0 |
| requirement / scenario 计数与重复 scenario | requirements=11；scenarios=34；duplicate scenario titles=[] | 0 |
| requirement 首个正文段落最长字符 | 497（`<500`，strict 约束；位于 `spec.md:39` 的“真实已有会话列表与只读详情”） | 0 |
| requirement 精确名称覆盖 | spec 11 个名称；`prd-traceability.md:5` 列出 11 个；`missing_from_trace=[]`，`extra_in_trace=[]` | 0 |

## 真实本机 CLI 只读复核（2026-12-21，本轮复跑）

| 检查 | 实际输出 | EXIT |
| --- | --- | --- |
| `claude --version` | `2.1.339 (Claude Code)` | 0 |
| `claude agents --json --all` | 2 条真实会话（JSON 数组长度 2） | 0 |
| `opencode --version` | `opencode v2.4.3` | 0 |
| `opencode --standalone session list --format json --max-count 100` | `[]`（JSON 数组长度 0） | 0 |
| `codex --version` | `codex-cli 0.178.0` | 0 |
| `codex login status` | `Not logged in` | 1 |

以上只读检查未读取或输出任何 API Key、token 或模型密钥。CLI 结果与 `design.md:24-26`、`spec-validation.md`、round-2 报告记录一致；Codex 未登录仍作为真实阻塞判据记录在 `docs/app/verification/desktop-conversation-workbench/verification.md:29,80-92`。

## Round-2 问题闭环表

| Round-2 编号 | 级别 | 本轮结论 | 依据 |
| --- | --- | --- | --- |
| Major 1 诊断文案与资产禁用词冲突 | Major | 已闭环 | `design.md:86` 将诊断允许字段写为“连接状态、最近刷新时间、原因说明、设备指纹短摘要、工作区计数摘要”，并规定 `Diagnostics.ProtocolStatus` 只映射为“连接状态正常/异常”；`spec.md:151` 删除了“协议状态/设备密钥指纹”作为用户可见文案，改为 MUST NOT 包含禁用内部术语。`superbot_ui_test.go:25-29` 禁用 `协议`/`密钥`/`worktree`/`node_id` 等，`ssh_bootstrap_test.go:155-158` 禁用 `协议`/`worktree`/`node_id` 等。对 `frontend/desktop/src/{index.html,app.js,app.css}` 与 `frontend/desktop/backend/assets/{index.html,app.js,app.css}` 直接 grep 这些禁用词命中数均为 0。 |
| Major 2 `verification.md` 缺失、`spec-validation.md` 占位 | Major | 已闭环 | `docs/app/verification/desktop-conversation-workbench/verification.md` 已创建，含 7 节真实本机 CLI/本地 Space/Codex 受管路径/阻塞判据/浏览器 CDP/Go-Wails-mod-e2e/生产 UI 检查规程与证据路径。`spec-validation.md` 已填入机器输出、exit code、11 req/34 scenario、首段 497 字符、round 1/2/3 哈希与评审轮次。 |
| Minor 1 `prd-traceability.md` 11/11 计数 | Minor | 已闭环 | `prd-traceability.md:5` 标题为“Requirement 精确名称覆盖（11/11，missing=[]）”，列出 11 个精确名称；本轮脚本核对 11/11，无缺失、无多余。 |
| Minor 2 `fakeTicketControl` 测试替身迁移边界 | Minor | 已闭环（非阻断） | `design.md:114` 明确扩展 `ticket_control_test.go` 的 `fakeTicketControl` 支持 `ticket_list`/`attempt` 读，并保留 `review_accept` 无 key 兼容、`new_ticket` 与 `goal-next` 精确 JS 片段（`$("goal-next").addEventListener("click",goalNextAction)`、`dataset.kind`、`{action:kind}`、`payload.goal=goal.trim()`、`"/api/goal-review"`），且不削弱其他既有断言。`ticket_control_test.go:21-48` 当前确实只有 `ticket`/`evidence` 读，`:254-260` 的 5 个 JS 片段断言与 `design.md:114` 一致；该段属于测试策略说明，不是新增的 spec MUST。 |

## 规格与真实代码一致性复核

本轮按任务要求核对了以下真实代码路径，未发现由 round-2 修复引入的新 Blocker 或 Major：

- `internal/runtime/subscribe.go:106-126`：`GetSession` 使用签名 `RequestKindSession` 读，返回的 `SessionView` 含 `observed_source`/`native_session_ref` 关联字段；`internal/runtime/managed_list.go` 的冻结列表读仍不含这两个字段，因此 `design.md:36` 的逐受管会话 `GetSession` 去重路径可实现且不修改冻结读契约。
- `internal/runtime/superbot_binding.go`：现有 `draft`/`attempt` 模式与 raw 透传边界可 additive 扩展 `session`/`observed`；`internal/runtime/managed.go` 的 `handleSessionRestoreTx` 已校验空目标/零前置条件，但当前尚无 `resolveSuperbotScenario` 调用，属实现待办而非规格缺陷，design 已要求补齐。
- `adapters/codex/codex.go`、`internal/adapter/adapter.go`：Codex 声明 `session.start`/`session.send_prompt`/`session.pause`/`session.resume`/`session.stop`/`session.interrupt`/`approval.intercept`/`history.discover`/`probe`，解析 `sandbox` 与 `approval_policy` 并传 model ID；Claude/OpenCode 仅只读 `history.discover`+`probe`，与 spec 的只读边界一致。
- `internal/control/ticket_read.go`、`ticket_delivery.go`、`internal/domain/ticket_shapes.go`：`ticket_list` 目标可为 Space ID；交付错误码与五类证据（`CommitEvidence`/`DiffEvidence`/`TestEvidence`/`RiskEvidence`/`Unresolved`）与 design/spec 一致。当前 `ticket_list` 允许空 `TargetID`，design 要求 Space ID 属收紧实现，不构成阻断。
- `frontend/desktop/backend/{types.go,viewmodel.go,client_adapter.go,commands.go,http.go,ticket_control.go,ticket_view.go,session_detail.go}`：当前生产后端尚未实现 design/spec 新增的 `SessionView` 字段、GetSession 去重、HTTP 拒绝客户端 `node_id` 等，属于实现阶段工作；本次评审对象是冻结规格，不是实现完成报告。
- 机器与文档一致性：`openspec validate --strict` 与 gate 均 EXIT=0；11 requirements / 34 scenarios；首段最长 497（`<500`）；round-2 四项问题全部闭环。

## 剩余问题（非阻断 Minor）

1. **当前诊断后端仍输出原始英文诊断值。** `frontend/desktop/backend/viewmodel.go:160,243` 仍设置 `ProtocolStatus: "read-ok"`；`frontend/desktop/backend/assets/app.js:48,274` 仍直接渲染 `d.protocol_status`/`d.key_fingerprint`。这不违反当前资产测试禁用词断言（grep 0 命中），但 `design.md:86` 要求 `Diagnostics.ProtocolStatus` 只映射为“连接状态正常/异常”用户文案。属于实现阶段需按 design 收敛的 UX 细节，记录为 Minor，不阻断规格 PASS。
2. **实现侧的 `node_id` 拒绝与 restore 场景绑定仍是待实现契约。** `frontend/desktop/backend/commands.go:19` 仍保留客户端 `NodeID` 字段，`http.go:156-166` 在请求未带 node 时自动解析；`internal/runtime/command.go:162` 的 restore 分发尚未调用 `resolveSuperbotScenario`（`command.go:255` 仅 start 路径调用）。这些是 spec 明确要求、实现尚未完成的项，不是规格矛盾；记录为后续实现验收重点（`design.md:48,53`；`spec.md:67,74`）。

## 总体判定

Round-2 的 1 个 Blocker 计数错误（报告正文实际为 2 Major + 2 Minor）已在 round-2 报告中如实记录；round-2 的 2 个 Major 与 2 个 Minor 均已闭环。当前冻结哈希 `2a952f8dd4dc29cbe6f8cd38b87f0dcec07667e6889756aa0e5c3ccbb67742ff` 对应的规格集通过严格校验与 gate，无剩余 Blocker/Major，故本轮 Verdict 为 PASS。

PASS 只表示当前冻结规格可进入自动批准/实现阶段；按任务边界与 `spec-validation.md:56,60`，本 Verifier **不写批准记录、不修改 roadmap、不伪造人工批准**。后续应由仓库流程按规则写入 `openspec/approvals/desktop-conversation-workbench.tsv`（`mode=automated; human_approved=false`）、更新 roadmap，并在实现阶段按 `verification.md` 补齐真实 CLI/浏览器/Go 证据。
