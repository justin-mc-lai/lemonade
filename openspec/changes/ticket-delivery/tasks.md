# Tasks

## 1. 规格与对齐

- [ ] 1.1 完成 `proposal.md`、`design.md`、`specs/ticket-delivery/spec.md` 与 `docs/app/verification/ticket-delivery/prd-traceability.md` 的全文一致性自检：确认 requirements 覆盖稳定目标跨 Attempt、多仓库目录绑定、多 Attempt 与会话/worktree 契约复用、真实 Git/测试证据、人工或明确策略交付门禁、控制面命令与离线门禁、稳定错误码、极简 UX 4 步 1 新概念、范围边界；确认 design 的 `TicketTarget`/`Attempt`/`EvidenceBundle`/`ReviewDecision`/`DeliveryPolicy` 数据形状、状态机与证据收集规则逐项对应 spec requirement。检查：`git status --short` 只出现本 change 与对齐矩阵两棵目录；用脚本比对四份产物中的 requirement 名称与矩阵行一一对应。
- [ ] 1.2 运行 `openspec validate ticket-delivery --strict`；运行 `python3 scripts/openspec_gate.py --repo . --no-validate`。检查：保存两条命令真实 stdout/stderr 与 exit=0；roadmap change 8 仍为 `planned` 时 gate 跳过该行是预期行为，不修改 roadmap 或 approvals。
- [ ] 1.3 按 `scripts/openspec_gate.py::sha256_change` 算法计算契约哈希：对 `openspec/changes/ticket-delivery/` 下除 `tasks.md` 与 `.openspec.yaml` 外的文件按相对路径排序，累积 `sha256(rel_path + b"\0" + raw_bytes)`。检查：用一条 Python 命令重算并与报告值一致；哈希只在独立评审 PASS 后冻结，本阶段不写入 approvals、不声称人工批准。

## 2. 独立评审与自动批准（规格冻结后，需授权）

- [ ] 2.1 由非本规格作者的独立 verifier 终审冻结规格包：审查范围仅为 `proposal.md`、`design.md`、`tasks.md`、`specs/ticket-delivery/spec.md` 与本对齐矩阵；只把 blocker 和 major 判为阻断，minor 记录不阻断、不触发额外返修轮次；覆盖需求覆盖、场景可验证性、跨产物一致性、与 change 1/3/4/5/6/7 契约冲突、任务可执行性和未确认事项。检查：输出 reviewer id、verdict 与 blocker/major/minor 计数。
- [ ] 2.2 终审 PASS 后把结论写入 `docs/app/verification/ticket-delivery/spec-review-2026-12-18-round1.md`，记录 reviewer id、verdict、blocker/major/minor 数与证据命令真实输出。检查：blocker 或 major 非零则不冻结、不批准，先按收敛规则返修并重跑 1.2；最多两轮返修。
- [ ] 2.3 按个人自动评审流绑定契约哈希，记录 `mode=automated`、`human_approved=false`、`verifier=<id>`、`conclusion=PASS`，evidence 指向 2.2 报告；审批行由 verifier 流程写入 `openspec/approvals/ticket-delivery.tsv` 的 `plan_review` 与 `auto_approve` 行，哈希与 1.3 一致。检查：不伪造 `human_approve`，不代签人工批准，不声称人工审批；本规格阶段不创建该 approvals 文件，不取得归档或发布授权。

## 3. TicketTarget、多仓库目录与多 Attempt

- [ ] 3.1 实现 `TicketTarget` 持久化：稳定 `ticket_id`、`raw_goal`、`structured_goal`、`acceptance_criteria[]`、`milestones[]`、`WorkspaceSpec` 声明与 append-only Case 记录；`ticket.create` 与 `ticket.update_scope` 按 `command_id` 幂等，范围变化写 `scope_change` 记录与工单新版本。检查：Go 测试断言重复命令不创建第二工单、目标字段与 Case 记录不变、范围变化可追溯且不静默覆盖。
- [ ] 3.2 实现多仓库目录绑定与 change 4 worktree 复用：`workspace.resolve` 对同一 `repo_id` 多目录共享 worktree 与租约，不同 `repo_id` 分别创建；Attempt 只保存解析引用，不复制路径真相。检查：集成测试断言 monorepo 两目录共享一个 worktree、不同仓库分别创建，租约冲突返回 `lease_conflict`，控制面不拥有节点路径。
- [ ] 3.3 实现多 Attempt 状态机与会话替换：状态 `queued`、`running`、`blocked`、`completed`、`failed`、`cancelled` 单一写者提交；失败、替换、并行只创建新 `attempt_id`，`ticket_id` 与目标不变；会话操作复用 change 3 `session.restore`/`session.interrupt` 与 `SessionIncarnation`。检查：table-driven Go 测试覆盖每个状态出边与非法迁移，断言 Session 失败后 `ticket_id` 与 Case/证据引用不变、无第二套会话语义。

## 4. 证据收集、评审与交付门禁

- [ ] 4.1 实现 `EvidenceBundle` 收集：对每仓库执行真实 `git status --porcelain`、`git log <base_sha>..<head_sha>`、`git diff <base_sha>..<head_sha>`，保存命令、退出码、输出引用、捕获时间与 SHA-256；测试证据来自真实运行命令且仅 `exit_code=0` 记 `passed`；读取 change 4 `WorkspaceCheckpoint` 引用。检查：注入真实临时 Git 仓库与测试命令的 Go 测试断言命令真实执行、输出引用与摘要一致，篡改引用触发 `evidence_digest_mismatch`。
- [ ] 4.2 实现失败事实保真：工作区脏、未合并提交、测试失败、命令失败、未覆盖验收条件写入 `risk_evidence[]`/`unresolved[]`，不清理、不忽略、不改写为成功。检查：Go 测试断言失败时 `test_evidence.status=failed`、风险项存在，控制面不把该 Attempt 标为可交付成功。
- [ ] 4.3 实现 `ReviewDecision` 与 `DeliveryPolicy`：决策 `accept`/`reject`/`request_changes`，绑定 `evidence_ack_digest=bundle_digest`；人工验收记录 `decider_kind=human`，策略通过记录 `policy_id` 且必须显式列出 scope、可自动验收条件、必需检查、禁止信号；禁止信号含 `agent_self_report`、`session_exit`、`policy_without_explicit_criteria`、`evidence_missing`；证据包含 `generator` 且记录真实节点侧收集主体。检查：Go 测试断言 `review → delivered` 仅接受 `(decision=accept AND decider_kind=human)` 或 `(decision=accept AND decider_kind=policy AND policy_explicitly_applicable)`，Agent 自报、会话退出、单独 accept 或单独 policy 都不能交付；证据变化使旧决定 `superseded`，第二份不同 bundle 在 `review` 中以 `bundle_stale` 拒绝；不伪造人工签名。
- [ ] 4.4 实现完整状态机与非法迁移拒绝：Ticket `open/ready/in_progress/blocked/review/delivered/closed/cancelled`，`delivered`/`closed`/`cancelled` 为终态；`closed` 由用户在交付前主动结束，保留 Case 记录且不表示交付成功；`review → delivered` 仅在合规 ReviewDecision 下发生；终态不可倒退。检查：table-driven 测试覆盖每个出边和 closed 入边，非法迁移返回 `illegal_transition`，`delivered`/`closed`/`cancelled` 为终态。

## 5. 授权、审计、UX 与端到端验证

- [ ] 5.1 实现控制面命令与读请求：`ticket.create`、`ticket.update_scope`、`ticket.close`、`ticket.cancel`、`attempt.create`、`attempt.cancel`、`delivery.submit`、`review.decide` 及 `ticket`/`attempt`/`evidence`/`review`/`delivery` 读请求，全部走 `CommandEnvelope`/`lemonade.command.v1`/`lemonade.read-request.v1`，按 `command_id` 幂等，校验 Space 角色、节点范围、撤销版本、过期与前置状态，审计 append-only 且同事务写入；`review` 中 `ticket.update_scope` 以 `illegal_transition` 拒绝并要求先退回。检查：Go 测试断言重复命令返回已存结果、角色/范围不足被拒绝、审计不可 UPDATE/DELETE、日志无模型密钥。
- [ ] 5.2 实现 `OfflineGate` 门禁：离线时新工单、Attempt 创建与 `delivery.submit` 返回 `offline_write_paused`，已有会话/租约/直连查看继续，恢复后按幂等键补齐。检查：注入离线/重连 E2E 断言暂停写操作、不丢状态、不提前交付。
- [ ] 5.3 实现普通界面与折叠诊断：四步主流程只覆盖从已有工单详情进入评审到验收/退回，创建工单和启动 Attempt 是独立用户可见流程且不计数；1 新概念、异常一键下一步；评审面板按提交/diff/测试/风险/遗留分组；普通界面不出现协议、租约、票据、worktree、endpoint、`ticket_id`、`attempt_id` 或内部对象；无 Provider/API Key 入口、不读取或存储模型密钥；状态不只靠颜色；安全确认单独列出。检查：浏览器或 CLI E2E 断言默认 DOM/输出不含内部术语与凭据字段，展开诊断仅含脱敏信息，模型配置入口不存在，四个主步骤可完成一次验收。
- [ ] 5.4 真实交付 E2E：创建绑定 monorepo 多目录与多仓库的工单，创建多个 Attempt、失败并替换会话，生成真实 Git/测试证据，人工验收进入 `delivered`，另用显式策略通过一单。检查：保存 E2E 输出与断言日志到 `docs/app/verification/ticket-delivery/`，包含真实命令、退出码与稳定错误码。
- [ ] 5.5 异常与竞态 E2E：证据缺失、引用摘要篡改、测试失败、工作区脏、范围变化、评审中范围变化、评审中第二份不同 bundle、离线暂停、评审拒绝、证据变化使决定失效、并行 Attempt 部分失败、重复命令、角色/范围不足。检查：Go 测试与 E2E 断言每个稳定错误码可区分、一键下一步唯一、旧 bundle 保持 `stale`、无伪造人工批准、无模型密钥泄露。
- [ ] 5.6 全量验证：`GOPROXY=off go test -race -count=1 ./...`、`go vet ./...`、`go build ./...`、`openspec validate ticket-delivery --strict`、`python3 scripts/openspec_gate.py --repo . --no-validate`。检查：保存真实命令与输出，全部 exit=0；gate 在 roadmap 仍为 `planned` 时通过属于预期，记录该事实。

## 6. 真实验证收口与单独提交（需授权）

- [ ] 6.1 按真实验结果由主 agent 把 `docs/app/roadmap.md` change 8 状态更新为 `verified`，并把验证证据写入 `docs/app/verification/ticket-delivery/`。检查：更新前已有独立 verifier PASS、契约哈希匹配与真实验证通过；roadmap 行只改状态，不代写 `human_approve`，不声称人工批准，不回写其他行。
- [ ] 6.2 由主 agent 单独提交到 `feat/lemonade-mvp`，提交只含本 change 与对齐矩阵的规格产物及授权后的状态/证据回写。检查：`git show --stat` 无归档、无 main 合并、无生产发布内容；提交信息结束附项目规定的 Co-Authored-By 行。

## Workflow follow-up

- 规格阶段只产出规格包与对齐矩阵，不实现代码、不写 approvals、不改 roadmap、不提交、不发布生产。
- 实现完成并验证后只追加真实验证证据；如项目流程写入自动批准，必须标 `mode=automated`、`human_approved=false`，不得伪造 `human_approve` 或人工签名。
- 归档、主规格同步、合并主分支和生产发布不在本 change 自动执行范围内，保留人工授权。
