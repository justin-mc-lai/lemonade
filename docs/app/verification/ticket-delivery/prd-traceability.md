# ticket-delivery PRD 对齐矩阵

- 日期：2026-12-18
- Change：`ticket-delivery`（目标工单与交付，M2 交付闭环）
- 真源：`lemonade.md` §5.4 Ticket、§5.5 Attempt、§6.4 目标工单与交付、§6.12 BYOK、§6.13 极简体验、§6.14 界面风格、§7 交互规范、流程 A/D、§9 非功能 5/6/7/14/15、§10 MVP；`docs/app/architecture.md` §3 核心领域模型/状态、§8 SuperBot、§11 架构门槛 4/10/12；`docs/app/decisions.tsv` D-004、D-008、D-011、D-014、D-016、D-020、D-026（并参照 D-015、D-017、D-018、D-025）；`docs/app/roadmap.md` change 8 行、C6 能力行与极简体验验收门槛；change 1 命令/审计/授权契约、change 3 会话恢复契约、change 4 worktree/租约/检查点契约、change 5 桌面视图与状态字典、change 6 离线门禁与授权规则。
- 规格产物：`openspec/changes/ticket-delivery/{.openspec.yaml,README.md,proposal.md,design.md,tasks.md,specs/ticket-delivery/spec.md}`
- 当前阶段：规格返修后待复审。本次只按独立 review 的 1 major / 8 minor 修订本规格包与本矩阵；未重新审批、未实现、未写 approval、未改 roadmap、未提交、未发布生产。
- 范围状态：冻结。本矩阵与规格包返修只修独立 review 已列出的 1 major / 8 minor，不借返修扩范围或改写已冻结需求；主流程四步、1 新概念、异常一键下一步继续保留在本矩阵，roadmap 属负责人所有权，本阶段不改。

## 对齐矩阵

| PRD / roadmap acceptance | Spec requirement | Verification evidence（规格阶段待生成） | Status |
|---|---|---|---|
| roadmap change 8：目标工单可绑定一个或多个仓库目录并创建多个 Attempt | `稳定 TicketTarget 绑定多仓库目录` + `多 Attempt 生命周期与复用会话/工作区契约` + `复用 change 3 会话与 change 4 工作区契约` | 控制面测试与 E2E 断言工单绑定同仓库多目录共享 worktree/租约、不同仓库分别创建；多 Attempt 独立 `attempt_id` 且切片引用工单验收条件 | planned（证据待生成） |
| roadmap change 8：会话失败或替换不改变目标 | `稳定 TicketTarget 绑定多仓库目录` + `目标身份跨 Attempt 与会话保持稳定` | E2E 断言 Session 失败、替换、并行、节点变化后 `ticket_id`、目标、完成标准与 Case 记录不变 | planned（证据待生成） |
| roadmap change 8：评审能看到提交、diff、测试和风险证据 | `证据来自真实 Git 与测试产物` + `失败事实与不可伪造证据` + `极简 UX 与界面风格门槛`（评审分组） | 真实临时 Git 仓库与测试命令 E2E 断言命令执行、退出码/输出引用一致、评审面板按提交/diff/测试/风险/遗留分组 | planned（证据待生成） |
| roadmap change 8：只有人工验收或明确策略通过才进入 delivered | `明确人工验收或明确策略才进入 delivered` + `评审绑定证据且策略显式` | table-driven 测试断言 `review → delivered` 仅由 `(decision=accept AND decider_kind=human)` 或 `(decision=accept AND decider_kind=policy AND policy_explicitly_applicable)` 触发；Agent 自报、会话退出、单独 accept、单独 policy 与空策略被拒绝；人工与策略区分审计 | planned（证据待生成） |
| PRD §5.4/§5.5、架构 §3：Ticket 持久 Case，Attempt 是一次执行，Session 分离 | `稳定 TicketTarget 绑定多仓库目录` + `多 Attempt 生命周期与复用会话/工作区契约` + `复用 change 3 会话与 change 4 工作区契约` + `目标身份跨 Attempt 与会话保持稳定` | Go 测试断言数据形状、状态机、终态与 Attempt 状态独立于 Session 状态；控制面单一写者 | planned（证据待生成） |
| PRD §6.4、流程 D、架构 §11 门槛 4：一条工单可从目标到交付并追到证据 | `控制面命令、读请求与授权门禁` + `证据来自真实 Git 与测试产物` + `失败事实与不可伪造证据` + `明确人工验收或明确策略才进入 delivered` + `评审绑定证据且策略显式` | E2E 断言 `ticket.create` → `attempt.create` → 证据收集 → `delivery.submit` → `review.decide` 全链路可审计、可追溯；创建工单和启动 Attempt 是独立用户可见流程，不计入四步评审主流程 | planned（证据待生成） |
| D-018 / PRD §6.1.5、§9 7：交付以完成标准和证据为准，Agent 自报不算 | `证据来自真实 Git 与测试产物` + `失败事实与不可伪造证据` + `明确人工验收或明确策略才进入 delivered` + `评审绑定证据且策略显式` | Go 测试断言 `agent_self_report`/`session_exit` 为禁止信号，失败命令写入风险证据，证据摘要绑定评审决定 | planned（证据待生成） |
| D-016 / PRD §5.2、§6.4：Project 与 WorkspaceSpec 分开，工单绑定多根工作区 | `稳定 TicketTarget 绑定多仓库目录` | 控制面测试断言 WorkspaceSpec 声明归属工单、节点解析结果只存引用；不把 Project 当唯一执行范围 | planned（证据待生成） |
| D-008 / 架构 §4.2：命令按幂等键、事件按序号；重试不重复效果 | `控制面命令、读请求与授权门禁` | Go 测试断言同一 `command_id` 重放返回已存状态，重复工单/评审/交付不产生第二对象，审计同事务写入 | planned（证据待生成） |
| D-004 / change 3：结构化接口优先，恢复创建新 SessionIncarnation | `多 Attempt 生命周期与复用会话/工作区契约` + `复用 change 3 会话与 change 4 工作区契约` | 集成测试断言会话失败后调用 change 3 `session.restore` 生成新 `ses_`/`inc_`，不接管旧进程、不修改 worktree 契约 | planned（证据待生成） |
| change 4：同仓库共享 worktree/租约，不同仓库分别创建；检查点固定 base_sha | `稳定 TicketTarget 绑定多仓库目录` + `多 Attempt 生命周期与复用会话/工作区契约` + `复用 change 3 会话与 change 4 工作区契约` | 集成测试断言复用 `workspace.resolve`/lease 命令、`expected_epoch` 一致、`lease_conflict` 拒绝、检查点引用来自 change 4 | planned（证据待生成） |
| D-011、D-014、change 6：离线暂停新工单与全局写，状态可能过期 | `控制面命令、读请求与授权门禁` | 离线/重连 E2E 断言 `OfflineGate` 暂停工单/Attempt/交付全局写，恢复后幂等补齐，界面显示过期状态 | planned（证据待生成） |
| D-020 / change 7：SSH 只用于一次性接入，不作为运行时依赖 | `范围与平台边界` | 代码路径与范围审查断言本 change 不建立 SSH 会话、不依赖 SSH 执行工单或交付 | planned（证据待生成） |
| PRD §6.13/§6.14、D-026、roadmap UX 门槛：步骤数、新概念、一键下一步、界面风格、无内部术语 | `极简 UX 与界面风格门槛` + `界面状态与模型凭据边界` + `稳定错误码与一键下一步` | UI E2E 断言从已有工单详情到评审/验收的四步用户可见主流程、1 新概念、异常一键下一步、普通界面无内部术语、状态不只靠颜色、无 Provider/API Key 入口；创建工单和启动 Attempt 不计入四步 | planned（证据待生成） |
| PRD §6.12、§10、D-025：模型 BYOK 沿用 Agent CLI，不读取密钥 | `证据来自真实 Git 与测试产物`（无模型密钥） + `极简 UX 与界面风格门槛` + `界面状态与模型凭据边界` + `范围与平台边界` | 代码路径与 E2E 断言无 Provider/API Key 入口，证据与日志不含模型密钥或请求正文 | planned（证据待生成） |
| roadmap change 8 明确不含移动 UI、SuperBot 目标接收、SSH 执行、生产发布 | `范围与平台边界` | `git status`、`git show --stat` 与代码审查断言无移动 UI、无 SuperBot intake、无 SSH 执行、无生产发布内容 | planned（证据待生成） |

## 全文一致性自检

- 已对照 `lemonade.md` §5.4/§5.5、§6.4、§6.12、§6.13、§6.14、§7、流程 A/D、§9、§10，`docs/app/architecture.md` §3/§8/§11，`docs/app/decisions.tsv` D-004/D-008/D-011/D-014/D-016/D-020/D-026（并参照 D-015/D-017/D-018/D-025），`docs/app/roadmap.md` change 8 行、C6 行与 UX 门槛，以及 change 1/3/4/5/6/7 契约；四个规格产物与本矩阵逐条互相引用，无遗漏必覆盖项。
- 范围冻结：包含稳定工单目标、多仓库目录绑定、多 Attempt、会话/worktree 契约复用、真实 Git/测试证据、人工/策略验收门禁、控制面命令与离线门禁、极简 UX；明确排除移动 UI（change 9）、SuperBot 目标接收（change 10）、委托监督（change 11）、SSH 执行（change 7）、生产发布、合并/部署/删除/密钥访问；BYOK 保持只读边界，不新增 Provider/API Key 入口，不读取或存储模型密钥。
- 所有权一致：控制面拥有工单、Attempt、WorkspaceSpec 声明、Case、证据摘要/引用、评审决定、交付策略与审计；节点 daemon 拥有 Session/SessionIncarnation、worktree、租约、检查点与原始 Git/测试产物；桌面只保存缓存视图与签名命令/读请求；中继只转发加密流。模型密钥留在原 Agent CLI。
- 数据形状一致：`TicketTarget`、`Attempt`、`EvidenceBundle`、`ReviewDecision`、`DeliveryPolicy` 的字段在 design 与 spec 中同名同义；`WorkspaceSpec.root` 复用 change 4 的 `{repo_id, path_prefix, base_ref, role, purpose}`；`WorktreeLease`/`WorkspaceCheckpoint` 只引用不复制；证据条目的 `command`/`exit_code`/`output_ref`/`captured_at`、`generator` 与 `integrity.bundle_digest` 在 design 与 spec 中一致。
- 状态机一致：Ticket 状态集合为 `open/ready/in_progress/blocked/review/delivered/closed/cancelled`，其中 `delivered`/`closed`/`cancelled` 为终态；`closed` 由用户在交付前主动结束、保留 Case 记录且不表示交付成功，`cancelled` 表示放弃目标。Attempt `queued → running → blocked → completed/failed/cancelled`；EvidenceBundle `collecting → ready → stale → archived`，旧 bundle 保持 `stale`，重新收集创建新的 `bundle_id` 并独立走 `collecting → ready`；ReviewDecision `pending → accepted/rejected/changes_requested → superseded`。每个非终态有明确出边，`review → delivered` 仅接受 `(decision=accept AND decider_kind=human)` 或 `(decision=accept AND decider_kind=policy AND policy_explicitly_applicable)`，Agent 自报、会话退出、单独 accept 或单独 policy 都不能触发。
- 评审并发一致：同一 `bundle_id` 的 `delivery.submit` 重放按 `command_id` 幂等；评审中第二份不同 `bundle_id` 以 `bundle_stale` 拒绝，先由 `review.decide` 退回后重新提交；`review` 中 `ticket.update_scope` 以 `illegal_transition` 拒绝，先退回 `in_progress`/`blocked` 再改范围、创建新 Attempt 与 bundle。
- 证据一致：提交、diff、测试证据必须来自真实 Git/测试命令；退出码非零记为失败；脏工作区保留事实；引用摘要不匹配阻止交付；控制面只存摘要与引用，原始产物留节点；不把 Agent 口头声明或会话退出写成成功。
- 授权一致：所有写操作走 `lemonade.command.v1` 签名与 `command_id` 幂等；读走 `lemonade.read-request.v1`；Space 角色、节点范围、撤销版本、过期检查生效；审计 append-only 且同事务写入；`OfflineGate` 暂停全局写；策略只能附加约束，不能授权高风险动作，不伪造人工批准；change 6 的节点侧 `AuthorizationDecision` 是 per-connection 判定，控制面业务写授权复用同一 Space 角色/节点范围/撤销/有效凭证语义但不复用该对象。
- UX 一致：四步主流程只覆盖从已有工单详情进入评审到验收/退回；创建工单和启动 Attempt 是独立用户可见流程且不计入这四步，自动触发归 change 10；1 新概念（工单）、异常一键下一步；验收/范围/预算等高风险确认单独列出不计入步数；普通界面用目标、会话、进展、风险、下一步词汇，不出现协议、租约、票据、worktree、endpoint、`ticket_id`、`attempt_id`；状态用 change 5 字典，颜色不单独传意；无 Provider/API Key 入口。
- 任务一致：`tasks.md` 的规格与对齐、独立评审与自动批准、状态机与证据、授权/门禁/UX/E2E、验证收口逐项对应 spec requirement 与矩阵行；所有实现、审批、roadmap 与提交任务标记为规格冻结后的后续授权流程，本阶段不执行。
- 工具一致：计划运行的命令为 `openspec validate ticket-delivery --strict` 与 `python3 scripts/openspec_gate.py --repo . --no-validate`；roadmap change 8 仍为 `planned` 时 gate 跳过该行属预期行为。哈希按 `scripts/openspec_gate.py::sha256_change` 算法、排除 `tasks.md` 与 `.openspec.yaml` 计算，独立审查 PASS 后冻结，本阶段报告计算值作为送审快照。
- 本次自检未修改任何已评审契约；本 change 尚无 approval 记录或冻结哈希生效，待独立审查 PASS 后按流程冻结，不声称人工批准。

## 冻结评审边界

- 独立 verifier 终审范围仅限 `proposal.md`、`design.md`、`tasks.md`、`specs/ticket-delivery/spec.md` 与本对齐矩阵。
- 只把 blocker 和 major 判为阻断；minor 记录在评审报告，不阻断、不触发额外返修轮次；最多两轮返修。
- 审查关注需求覆盖、场景可验证性、跨产物一致性、与 change 1/3/4/5/6/7 契约冲突、任务可执行性与未确认事项。
- 本阶段无 roadmap 状态变更、无 approval 写入、无主 specs 更新、无实现、无提交与发布；不声称人工批准。

## 未解决 PRD 冲突

- roadmap change 8 验收行已含四项目标，但未声明主流程用户步骤数、新概念数和异常下一步；roadmap 门槛要求「未说明的不进入实现」。本规格按 PRD §6.13/§6.14 与 D-026 补齐为 4 步、1 新概念、异常一键下一步，并把验收/范围/预算安全确认单列。roadmap 属他人所有权，本阶段不修改；启动实现前需由负责人按流程补写该行 UX 声明。
- PRD §6.13 写安全确认「按 OS/OpenSSH 要求单独计」，roadmap 写「不计入折叠步数」；本规格统一为单独列出但不计入 4 个主流程步骤，不据此增加主流程步数。
- PRD §6.1.5、流程 D 写「按策略自动接受」，D-011 写「交付确认保留人工或明确策略确认」，§3.1 写「最终交付仍需人工或明确策略确认」；本规格统一为「明确人工验收或显式 DeliveryPolicy 通过」，禁止把 Agent 自报、会话退出或无策略输入的自动判断当作策略通过。
- PRD §5.4 工单状态集合为「打开/准备中/执行中/等待人工/评审中/已交付/已关闭/已取消」，架构 §3 英文状态为 `open/ready/in_progress/review/delivered/closed/cancelled`，未列 `blocked`；本规格采用架构英文集合并显式加入 `blocked` 对应「等待人工」，由 `in_progress` 进入并返回。`delivered`/`closed`/`cancelled` 是终态；`closed` 保留 Case 记录、不表示交付成功，`cancelled` 表示放弃目标；不改变已冻结的架构状态含义。
- PRD §5.5 的 Attempt 状态「排队中/执行中/等待人工/已产出/失败/已取消」与架构 §3 英文 `queued/running/blocked/completed/failed/cancelled` 不完全一一对应（等待人工对应 blocked，已产出对应 completed）；本规格采用架构英文集合，并说明 Attempt 的 `completed` 不等于工单完成。
- PRD §6.13 用户词汇清单偏重「机器、项目、工单、会话、模型、设备」，change 5 状态字典偏重会话与连接；本规格保留「进展、风险、下一步」作为工单闭环主词汇，Attempt/证据/评审作为可折叠详情，不把 `attempt_id`、`ticket_id` 或内部对象暴露为概念。
- PRD §6.4 提到「行级 diff 批注在后续版本提供」，本规格不实现行级批注，只按文件/仓库分组展示 diff 证据与统计，不引入新的评审交互概念。
- PRD §12 把「工单、Attempt、Session、WorkspaceSpec 和交付证据的完整状态机」列为待产出；本规格直接定义 Ticket、Attempt、EvidenceBundle、ReviewDecision 状态机，满足 change 8 规格要求，不把该项推给后续文档。
- change 6 离线门禁暂停「新工单」和 SuperBot 调度，但未逐项列出 Attempt 创建与交付提交；本规格明确把 `attempt.create` 与 `delivery.submit` 视为全局写并在离线时暂停，已有会话、租约与直连查看继续。
- change 4 的 `merged`/`abandoned`/`failed` 是租约释放原因，不是租约状态；cleanup 前置条件是 lease 状态 `released/expired/revoked` 且工作区干净。本规格只引用 change 4 的 lease/checkpoint 契约，不在交付语义里新增第四种租约状态；交付后的清理与释放原因映射留给实现按 change 4 既有码处理。
- 证据保留期限、原始日志存储配额与压缩策略未在 PRD/架构定义；本规格只要求引用可定位、摘要可核验，不定义配额或压缩，相关实现约束由后续 delivery 阶段补充，不在这里扩范围。

## 规格终审与自动批准（待生成）

- 独立终审报告路径：`docs/app/verification/ticket-delivery/spec-review-2026-12-18-round1.md`；终审 PASS 记录与 reviewer id 待负责人流程写入。
- 冻结规格哈希：待独立审查 PASS 后按 `sha256_change` 算法冻结；本阶段报告计算值作为送审快照，不预填 approval、不伪造批准。
- 自动批准：仅在 verifier 终审 PASS 后记录 `mode=automated`、`human_approved=false`、`verifier=<id>`、`conclusion=PASS`；不伪造 `human_approve`、不代签人工批准，也不据此取得归档或发布授权。
