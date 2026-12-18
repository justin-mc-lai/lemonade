# Design

## 先定数据形状

本 change 是控制面业务闭环规格。先把 `TicketTarget`、`Attempt`、`EvidenceBundle`、`ReviewDecision` 和交付策略的形状固定下来，再定义状态机、命令和证据收集规则。依赖方向是：目标工单声明 → WorkspaceSpec 声明 → 创建 Attempt → 节点解析 worktree 并复用 change 4 的租约/检查点 → Agent 会话执行 → 节点产出原始 Git/测试产物 → 控制面收集证据 → 人工或明确策略验收 → delivered。

控制面拥有工单、Attempt、证据引用、评审与交付状态；节点 daemon 拥有会话、worktree、租约、检查点和原始产物；桌面端只持有缓存视图与签名命令/读请求。本 change 不修改 change 3/4 的命令、租约或检查点语义，只把它们的输出作为证据来源。

### TicketTarget 形状

`TicketTarget` 是工单的稳定目标容器，`ticket_id` 一经创建不可变：

- `ticket_id`、`space_id`、`title`、`raw_goal`、`structured_goal`、`acceptance_criteria[]`、`milestones[]`、`workspace_spec`、`allowed_nodes[]`、`agent_preference`、`autonomy_level`、`budget`、`deadline`、`stop_conditions[]`、`creator`、`owner`、`participants[]`、`access_scope`、`state`、`created_at`、`updated_at`、`case_records[]`、`evidence_refs[]`、`review_refs[]`、`delivery`。
- `structured_goal` 是 `{summary, constraints[], deliverables[]}`；`acceptance_criteria[]` 每项为 `{criterion_id, text, verified_by, evidence_ref}`；`milestones[]` 每项为 `{milestone_id, text, state}`。
- `workspace_spec` 沿用 change 4 声明形状：`{spec_id, ticket_id, roots[]}`，每个 root 为 `{repo_id, path_prefix, base_ref, role, purpose}`。同一 `repo_id` 的多个目录根共享 worktree 与租约；不同 `repo_id` 分别创建。声明中的 `base_ref` 由节点解析为不可变 `base_sha` 后冻结。
- `case_records[]` 是 append-only 记录：`{case_id, actor, kind, text, evidence_ref, occurred_at}`，`kind` 取 `user_message`、`decision`、`scope_change`、`risk`、`milestone`、`delivery` 之一。
- `delivery` 为 `{delivery_id, candidate_attempt_id, bundle_ref, decision_ref, state, accepted_at, accepted_by}`，未进入交付前各引用为空，`state` 取 `none`、`candidate`、`accepted`、`rejected`。

`TicketTarget` 的 `ticket_id`、目标、完成标准与工作区声明不随任何 Session、Attempt、worktree 或节点变化而改变。范围变化必须显式产生一条 `scope_change` Case 记录和新版本，不静默覆盖目标。

### Attempt 形状

`Attempt` 是一次执行尝试，`attempt_id` 稳定，`ticket_id` 指向目标：

- `attempt_id`、`ticket_id`、`creator`、`reason`、`slice`、`workspace_resolution_ref`、`primary_session_id`、`child_session_ids[]`、`node_id`、`agent`、`lease_refs[]`、`checkpoint_refs[]`、`budget`、`deadline`、`state`、`evidence_refs[]`、`created_at`、`updated_at`。
- `workspace_resolution_ref` 指向节点按 change 4 `workspace.resolve` 产出的 `ResolvedWorkspace`，不复制其路径真相。
- `lease_refs[]` 是 change 4 `WorktreeLease` 的引用；同一 worktree 只有一个 `active` 租约，命令携带的 `expected_epoch` 必须与当前租约 `epoch` 一致。
- `checkpoint_refs[]` 是 change 4 `WorkspaceCheckpoint` 的引用，含 `head_sha`、`tree_sha`、未跟踪文件列表和适配器事件游标。
- `slice` 描述本次目标切片，必须引用工单的 `milestone_id` 或 `acceptance_criteria[].criterion_id`，不允许脱离工单目标独立成立。

### EvidenceBundle 与 ReviewDecision 形状

`EvidenceBundle` 是交付候选的证据包，所有条目必须引用可定位的真实产物：

- `bundle_id`、`ticket_id`、`attempt_id`、`generated_at`、`generator`、`commit_evidence[]`、`diff_evidence[]`、`test_evidence[]`、`risk_evidence[]`、`checkpoint_refs[]`、`unresolved[]`、`integrity`。
- `commit_evidence[]` 每项为 `{repo_id, base_sha, head_sha, command, exit_code, output_ref, captured_at}`；`command` 为实际执行的 Git 只读命令（如 `git log <base_sha>..<head_sha> --format=...`），`output_ref` 指向节点保存的原始输出，`exit_code` 非零表示该仓库提交证据收集失败。
- `diff_evidence[]` 每项为 `{repo_id, base_sha, head_sha, command, exit_code, output_ref, stats_ref, captured_at}`；`command` 为真实 `git diff` 命令，`stats_ref` 指向 diff 统计，`output_ref` 指向完整 diff。工作区有未提交改动或未合并提交时，必须保留 `dirty_workspace` 事实并把对应仓库标为未通过，不清理或忽略。
- `test_evidence[]` 每项为 `{suite_id, command, exit_code, output_ref, started_at, finished_at, status}`，`status` 取 `passed`、`failed`、`not_run`；只有真实运行且 `exit_code=0` 的测试才能记为 `passed`。
- `risk_evidence[]` 每项为 `{risk_id, text, source_ref, severity, mitigations[]}`；来源可以是真实测试失败、冲突、未合并提交、未解决问题或未覆盖的验收条件，Agent 口头声明不作为来源。
- `unresolved[]` 是未达成的 `acceptance_criteria[].criterion_id` 与遗留事项，带 `reason_ref`。
- `integrity` 为 `{artifact_digests, bundle_digest, collected_by, verified_at}`，`artifact_digests` 是每条证据 `output_ref`/`stats_ref` 内容的 SHA-256，`bundle_digest` 覆盖整个证据包；控制面只保存摘要与引用，原始产物留在节点。

`ReviewDecision` 是评审决定，`decision_id` 稳定：

- `decision_id`、`ticket_id`、`bundle_id`、`decision`、`decider_kind`、`decider_id`、`policy_id`、`reason`、`evidence_ack_digest`、`created_at`。
- `decision` 枚举为 `accept`、`reject`、`request_changes`；`decider_kind` 为 `human` 或 `policy`。只有 `decision=accept` 才可能进入 `delivered`，`reject` 与 `request_changes` 必须回到 `in_progress` 或 `blocked` 并保留拒绝原因。
- 人工验收时 `decider_kind=human`、`decider_id` 为真实操作人/设备标签、`policy_id` 为空；策略通过时 `decider_kind=policy`、`policy_id` 非空、`decider_id` 为策略标识。策略必须显式列出可自动通过的验收条件，禁止用「Agent 自报成功」或「会话退出」作为策略输入。
- `evidence_ack_digest` 必须等于被评审 `EvidenceBundle.integrity.bundle_digest`，保证评审绑定的是同一份证据；证据变化使原决定失效，必须重新评审。

### 交付策略形状

`DeliveryPolicy` 是控制面持有的显式策略，不是模型临时判断：

- `policy_id`、`space_id`、`scope`、`auto_accept_criteria[]`、`required_checks[]`、`forbidden_signals[]`、`revoked_at`。
- `scope` 限定可自动通过的工单范围（项目、仓库、目录根）；范围外必须人工验收。
- `auto_accept_criteria[]` 列出可按策略自动通过的验收条件 ID；`required_checks[]` 列出必须全部为真实通过（例如指定测试套件 exit_code=0、无冲突、工作区干净、无未解决验收条件）的检查；`forbidden_signals[]` 固定包含 `agent_self_report`、`session_exit`、`policy_without_explicit_criteria`、`evidence_missing`。
- 策略只能附加约束、不能降低人工验收权；合并主分支、部署、删除数据、读取密钥不属于本 change，也不因策略通过而获得授权。

## 状态机

### Ticket 状态机

沿用架构 §3 的状态集合，逐条定义出边：

```text
open
  → ready            (目标、WorkspaceSpec、验收条件完整；按授权由人或命令推进)
  → closed           (用户主动结束目标，保留 Case 记录；不表示交付成功)
  → cancelled        (用户放弃目标，在开始前取消)

ready
  → in_progress      (创建首个 Attempt 并启动 Session)
  → closed           (用户主动结束目标)
  → cancelled

in_progress
  → review           (至少一个 Attempt 产出完整 EvidenceBundle，提交交付候选)
  → blocked          (所有 Attempt 失败/取消；等待人工或新 Attempt)
  → closed           (用户主动结束目标)
  → cancelled

blocked
  → in_progress      (创建新 Attempt)
  → review           (补充证据后提交交付候选)
  → closed           (用户主动结束目标)
  → cancelled

review
  → delivered        (ReviewDecision.decision=accept 且 decider_kind=human，或 decision=accept 且 decider_kind=policy 且策略显式适用；二者缺一不可)
  → in_progress      (ReviewDecision.decision=reject/request_changes；记录原因并创建新 Attempt)
  → closed           (用户在评审中主动结束目标)
  → cancelled

delivered / closed / cancelled
  → 终态；只能通过新建工单延续目标，不回写已结束工单
```

不变量：Ticket 状态集合为 `open`、`ready`、`in_progress`、`review`、`blocked`、`delivered`、`closed`、`cancelled`。`closed` 是用户主动结束目标的终态，保留完整 Case 记录但不表示交付成功；`cancelled` 是放弃目标的终态。`review → delivered` 的布尔条件是 `(decision=accept AND decider_kind=human) OR (decision=accept AND decider_kind=policy AND policy_explicitly_applicable)`；单独 `policy` 或单独 `accept` 都不足以交付，且决定必须绑定当前 `EvidenceBundle`。Agent 回合结束、Session 退出、Attempt `completed` 都不能直接触发该迁移。进入 `delivered` 必须写 append-only 审计，记录 decider kind/id、policy、bundle digest 与证据引用。

### Attempt 状态机

```text
queued
  → running          (节点接受会话与 worktree 租约)
  → cancelled        (启动前取消)

running
  → blocked          (会话等待人工、节点离线、租约冲突或预算/期限到达)
  → completed        (会话产出提交/diff/测试产物且检查点已记录；不等于工单完成)
  → failed           (会话失败、命令失败、证据不可得或租约失效)
  → cancelled

blocked
  → running          (审批完成、会话恢复或新 Session 替换，ticket_id 不变)
  → failed           (超过停止条件)
  → cancelled

completed / failed / cancelled
  → 终态；可创建新 Attempt，但不能复活原 Attempt
```

不变量：Attempt 状态由控制面单一写者提交；Session 状态与 Attempt 状态分离。失败或替换只创建新 `attempt_id`，不改动 `ticket_id`、`ticket_id` 上的目标、完成标准与既有证据引用。并行 Attempt 不能绕过工单验收。

### EvidenceBundle 与 ReviewDecision 状态机

```text
EvidenceBundle: collecting → ready；ready → stale（内容变化或摘要失效）；stale → archived（保留旧引用，不复活为 ready）
重新收集成功创建新 bundle_id 与 bundle_digest，新 bundle 独立走 collecting → ready，旧 bundle 保持 stale 且不被改写。
ReviewDecision: pending → accepted / rejected / changes_requested → superseded（证据变化或新评审）
```

不变量：证据包从 `ready` 起不可变，内容变化生成新 `bundle_id` 并让旧决定变为 `superseded`，旧 bundle 保持 `stale` 且不被改写；`accepted` 决定必须引用当前 `bundle_digest`；凭证、模型密钥、私有日志正文不进入证据包或其摘要。

## 命令与授权

所有控制面写操作使用 change 1 的 `CommandEnvelope` 与 `lemonade.command.v1` 签名域；读请求使用 `lemonade.read-request.v1`。命令按 `command_id` 幂等，执行前校验签名、Space 角色、节点范围、撤销版本、过期时间与前置状态。审计与权威状态在同一事务写入，append-only，不记录模型密钥。

命令契约（目标均为控制面；`preconditions` 中 `state` 是当前对象状态）：

| 命令 | payload 关键字段 | 前置条件 | 结果 |
|---|---|---|---|
| `ticket.create` | `title`、`raw_goal`、`acceptance_criteria[]`、`workspace_spec`、`allowed_nodes[]` | `state=""` | 创建 `ticket_id` 与 `open` 工单 |
| `ticket.update_scope` | `ticket_id`、`structured_goal`、`acceptance_criteria[]`、`reason` | `state in (open, ready, in_progress, blocked)`；`review` 时以 `illegal_transition` 拒绝 | 写 `scope_change` Case 与工单新版本；不静默覆盖；评审中需先由 `review.decide` 退回 `in_progress` 或 `blocked`，再更新范围、创建新 Attempt 与 bundle |
| `attempt.create` | `ticket_id`、`slice`、`workspace_spec_id`、`node_id`、`reason` | `ticket.state in (ready, in_progress, blocked)` | 创建 `queued` Attempt |
| `attempt.cancel` | `attempt_id`、`reason` | `attempt.state in (queued, running, blocked)` | Attempt `cancelled`，释放租约引用 |
| `delivery.submit` | `ticket_id`、`attempt_id`、`bundle_id` | `ticket.state in (in_progress, blocked, review)` 且 bundle `ready` | 工单 `review`，写交付候选；同一 bundle 非空重放返回已存状态（`command_id` 幂等）；`review` 中对不同 `bundle_id` 返回 `bundle_stale`，先由 `review.decide` 的 `reject`/`request_changes` 退回后再提交新 bundle |
| `review.decide` | `ticket_id`、`bundle_id`、`decision`、`decider_kind`、`policy_id`、`evidence_ack_digest` | `ticket.state=review`，决定绑定当前 bundle 且 `bundle.state=ready` | 写 ReviewDecision；仅 `decision=accept` 且 human 或 `decision=accept` 且有效 policy 时工单 `delivered`；`reject`/`request_changes` 退回 `in_progress` 或 `blocked` |
| `ticket.close` | `ticket_id`、`reason` | `ticket.state in (open, ready, in_progress, blocked, review)` | 工单 `closed`，写入 Case 记录并保留全部证据；终态，不表示交付成功 |
| `ticket.cancel` | `ticket_id`、`reason` | `ticket.state in (open, ready, in_progress, blocked, review)` | 工单 `cancelled`，写入 Case 记录；终态 |

读请求：`ticket`、`attempt`、`evidence`、`review`、`delivery`。返回摘要、进度、风险与下一步，不返回完整会话正文。普通界面通过读请求渲染；评审视图按证据分组展示。

错误码沿用 `ErrorDetail{Code}` 并新增稳定码：`ticket_not_found`、`scope_unchanged`、`attempt_not_active`、`evidence_incomplete`、`evidence_digest_mismatch`、`bundle_stale`、`review_required`、`policy_not_applicable`、`illegal_transition`、`offline_write_paused`。同一 `command_id` 重放必须返回当前或终态结果，不重复创建工单、Attempt、bundle 或评审决定；第二份不同 `bundle_id` 在 `review` 中以 `bundle_stale` 拒绝，先由 `review.decide` 退回 `in_progress` 或 `blocked` 后再提交新 bundle，不能借幂等键静默覆盖原 bundle。节点侧不支持创建工单、推进 Attempt、触发交付或自动合并，按 change 4 既有拒绝语义返回 `unsupported_capability`，并附本 change 的稳定原因码。

## 证据收集与防伪造

证据收集由节点在真实工作树和命令上执行，控制面只接收摘要与引用：

1. 对 `WorkspaceSpec.roots[]` 按 `repo_id` 去重，每个仓库使用 change 4 解析出的 `base_sha` 与当前 `head_sha`。
2. 执行真实只读 Git 命令：`git status --porcelain`、`git log <base_sha>..<head_sha>`、`git diff <base_sha>..<head_sha>`（或等价的临时文件 diff 命令）。保存命令字符串、退出码、原始输出引用与捕获时间。
3. 执行工单声明的测试命令（来自 `acceptance_criteria[].verified_by` 或交付策略 `required_checks[]`），保存命令、退出码、开始/结束时间与原始输出引用。只有 `exit_code=0` 才能记 `passed`；未运行记 `not_run`；失败记 `failed` 并产生风险项。
4. 读取 change 4 的 `WorkspaceCheckpoint` 引用，记录 `head_sha`、`tree_sha`、未跟踪文件与事件游标；不展开 ignored 文件、外部服务或网络副作用为已验证。
5. 对每条引用内容计算 SHA-256，生成 `integrity.bundle_digest`；任一引用缺失或摘要不匹配，证据包停留在 `collecting` 或进入 `stale`，禁止提交交付。
6. 工作区脏、测试失败、验收条件未覆盖、命令执行失败时，证据包仍可生成，但必须把失败事实写入 `test_evidence`/`risk_evidence`/`unresolved[]`，工单不能进入 `review → delivered`。禁止把 Agent 自报完成、会话退出或缺失证据改写为成功。

## 所有权与边界

- 控制面：TicketTarget、Attempt、WorkspaceSpec 声明、Case 记录、EvidenceBundle 摘要/引用、ReviewDecision、DeliveryPolicy、审计与交付状态；按 Space 角色、节点范围与撤销版本授权；离线时按 change 6 `OfflineGate` 暂停新工单、Attempt 创建、全局写与交付提交。change 6 的 `AuthorizationDecision` 是节点对每条连接的判定结果，控制面的业务写授权校验必须复用其目录快照、角色、节点范围、撤销版本与凭证有效期语义，但不是同一个对象，也不把节点级连接判定复制成第二套控制面授权系统。
- 节点 daemon：Session/SessionIncarnation、进程、审批、事件、worktree、租约、检查点以及原始 Git/测试产物；按 change 3/4 的命令契约执行，不拥有工单或 Attempt 状态。
- 桌面端：缓存视图、`next_action`、签名命令与读请求；不保存完整会话正文、模型密钥或业务真相。评审证据通过读请求获取，原始产物按需从节点经加密通道读取。
- 中继：只转发加密流，不保存证据或业务状态。
- 模型密钥：只由原 Agent CLI 本机管理；本 change 不提供 Provider/API Key 入口，不读取、不保存、不展示模型密钥，不把模型请求内容写入证据包。

## UX 与步骤门槛

- 主流程 `≤ 4 个用户步骤`：查看目标与进展 → 评审证据（提交/diff/测试/风险）→ 验收或退回 → 查看交付结果；这是从工单详情进入评审到验收/退回的主流程，起点已有工单，不把创建工单、启动 Attempt 或节点接入算进这 4 步。工单创建与启动 Attempt 是各自独立的用户可见主流程：创建工单由用户填写目标、验收标准与仓库目录并提交；启动 Attempt 由用户选择目标切片、执行节点并确认。两者不在本 change 的 4 步评审流程内，且由后续 SuperBot change 10 承接自动触发；本 change 只保证上述手工评审入口可在 `≤ 4` 步内完成一次评审与验收或退回。
- `1 个新概念`：工单（首次出现时给一句话解释）；Attempt、会话、风险、下一步沿用 change 5 既有词汇，不引入协议、租约、worktree、票据、内部对象术语。
- 异常路径一键下一步：证据缺失、测试失败、工作区脏、范围变化、离线暂停、评审被拒绝各对应一个主要动作（补充证据、查看失败、保留改动并重试、确认范围、等待重连、创建新 Attempt），不出现多个并列主行动。
- 高风险与不可逆确认：验收交付、范围变化、预算/期限变化必须单独说明影响、后果与撤销性，不计入主流程 4 步；OS/OpenSSH 主机密钥、sudo 等系统确认不属于本 change。
- 普通界面只呈现目标、会话、进展、风险、下一步；`ticket_id`、`attempt_id`、worktree、租约、endpoint、协议状态与内部对象名称只进折叠的「连接详情/诊断」并脱敏。
- 状态使用 change 5 字典 `loading`/`empty`/`offline`/`in_progress`/`success`/`failure`/`stale`/`unsupported`，颜色不单独传意；无 Provider/API Key 配置入口。

## 验证策略

本阶段只产出规格，以下为后续实现的可复跑验证契约，不在本阶段执行：

- 目标稳定性：创建多 Attempt、失败、替换会话、节点变化后，`ticket_id`、目标、完成标准与 Case 记录不变，由控制面测试与 E2E 断言。
- 状态机与门禁：所有状态出边、非法迁移、人工/策略验收入口、离线暂停由 table-driven 测试覆盖；`session_exit`、`agent_self_report`、单独 `decision=accept` 或单独 `decider_kind=policy` 都不能触发 `review → delivered`。
- 证据真实性：注入真实临时 Git 仓库与测试命令，断言 Git/测试命令确实执行、退出码与输出引用一致、篡改引用导致 `evidence_digest_mismatch`、失败不伪装成功；测试行为而非实现细节。
- 复用契约：change 3 的 `session.restore`、`session.interrupt` 与 change 4 的 `workspace.resolve`/`lease.*`/`workspace.checkpoint` 原样调用，不新增并行 lease/会话语义，由集成测试断言。
- 授权与审计：Space 角色、节点范围、撤销版本、离线门禁、change 6 节点级 `AuthorizationDecision` 与控制面业务写授权的分工、`review.decide` 的 human/policy 区分与 append-only 审计由控制面测试断言；不伪造人工批准。
- UX：浏览器或 CLI E2E 断言 4 步、1 新概念、异常一键下一步、内部术语仅折叠诊断、无 Provider/API Key 入口、状态不只靠颜色。
- 全量：`GOPROXY=off go test -race -count=1 ./...`、`go vet ./...`、`go build ./...`、`openspec validate ticket-delivery --strict`、`python3 scripts/openspec_gate.py --repo . --no-validate`，保存真实输出。
- 独立审查：冻结规格包与对齐矩阵后由独立 verifier 终审，只把 blocker/major 判阻断；PASS 后冻结哈希并按 `mode=automated`、`human_approved=false` 记录自动批准，不声称人工批准。
