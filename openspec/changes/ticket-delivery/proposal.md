# Proposal

## Why

change 1–7 已经交付节点运行时、会话适配、worktree 隔离和 SSH 接入，但还没有一条从目标工单到交付的闭环：PRD §5.4/§5.5、§6.4、流程 D 与架构 §3/§8 要求工单独立于任何会话存续，并且只有证据与明确验收才能标记交付。没有这套规格，Agent 自报完成或会话退出会被误当成目标完成，评审也看不到来自真实 Git 和测试产物的证据。

change 6 离线降级明确暂停「新工单」和 SuperBot 调度；本 change 必须把工单与 Attempt 的全局写、交付提交放在该门禁之下，同时保留人工验收的确定性，不让自动策略伪装成人工批准。

## What Changes

- 定义 `TicketTarget` 数据形状：稳定的 `ticket_id`、原始目标、结构化 Goal、完成标准、里程碑、验收条件、WorkspaceSpec 声明与 Case 记录；工单身份在会话失败、替换、并行和节点变化时保持不变。
- 定义 `Attempt` 数据形状与状态机：每次尝试绑定解析后的工作区、主/子 Session、worktree 租约、检查点、目标切片、预算与期限；状态为 `queued`、`running`、`blocked`、`completed`、`failed`、`cancelled`，并复用 change 4 的 lease/epoch/checkpoint 契约。
- 定义 `EvidenceBundle`、`ReviewDecision` 与交付策略：证据由真实 Git 命令输出、测试命令退出码与日志、检查点引用、风险项和遗留事项组成；证据收集保留来源、生成时间、命令与退出码，不伪造成功；评审决定区分人工验收与明确策略通过，只有二者之一才能进入 `delivered`。
- 定义 `TargetTicket` 与 `ticket-delivery` 控制面命令/读请求：创建或更新目标、绑定仓库目录、创建/取消 Attempt、提交交付候选、请求评审、记录验收决定；所有写操作走控制面单一事务与 append-only 审计，沿用 change 1 的命令幂等键与 change 6 的授权门禁。
- 定义交付状态机：Ticket 状态集合为 `open`、`ready`、`in_progress`、`review`、`blocked`、`delivered`、`closed`、`cancelled`，其中 `delivered`、`closed`、`cancelled` 为终态；Attempt 独立状态，EvidenceBundle 与 ReviewDecision 独立生命周期；`closed` 表示用户主动结束目标且保留 Case 记录，`cancelled` 表示放弃目标，两者都不是交付成功；明确哪些迁移只由人或明确策略触发，避免把 Agent 回合完成误当工单完成。
- 定义证据收集与验证规则：从工作树真实 `git status/ diff/ log`、测试运行器退出码和日志、change 4 检查点读取；证据缺失、命令失败、来源无法定位时记录失败证据并阻止交付，不回退到口头声明；控制面只保存摘要与引用，节点运行时正文留在节点。
- 定义评审视图与 UX 门槛：普通界面首屏展示目标、进展、风险与唯一下一步；评审面板按提交、diff、测试、风险、遗留事项分组呈现证据；主流程明确用户步骤数、新概念数与异常一键下一步；安全确认（验收、范围变化、高风险动作）单独列出，不计入主流程步数。
- 明确能力边界：不实现移动 UI、SuperBot 目标接收、SSH 执行、生产发布或任何代码；BYOK 不新增 Provider/API Key 入口，不读取或存储模型密钥；change 3/4 的命令、租约、检查点和会话语义只消费、不修改。

## Capabilities

### New Capabilities

- `ticket-delivery`: 目标工单、多 Attempt 生命周期、证据收集与验证、人工/策略验收与交付状态机的可验收规格。控制面拥有全部业务真相。

### Modified Capabilities

- 无。change 1 的 `node-runtime`/`local-space-identity`、change 3 的 `agent-adapters`、change 4 的 `worktree-isolation`、change 5 的 `desktop-workbench` 与 change 6 的 `local-space-and-lan-discovery` 的 requirement 均不改变；本 change 只消费其命令幂等、会话恢复、worktree 租约/检查点、桌面视图与 Space 授权契约，不引入第二条会话、租约、视图或授权系统。

## Impact

- 新增规格包 `/Users/hainagou-laikunqi/Developer/personal/lemonade/openspec/changes/ticket-delivery/` 与对齐矩阵 `/Users/hainagou-laikunqi/Developer/personal/lemonade/docs/app/verification/ticket-delivery/`；本阶段不新增或修改业务代码、roadmap、approvals、生成文件或其他文档。
- 复用 change 1 的 `CommandEnvelope`/`lemonade.command.v1`/`lemonade.read-request.v1`、append-only 审计与 `ErrorDetail{Code}`；change 3 的 `session.restore`/`session.interrupt`、SessionIncarnation 与两阶段提交；change 4 的 `workspace.*` 命令、`WorktreeLease`/`WorkspaceCheckpoint`、`lease_conflict` 等错误码；change 5 的 `WorkbenchView`/`next_action` 与状态字典；change 6 的 `OfflineGate` 与非授权发现规则。change 6 的 `AuthorizationDecision` 是节点侧对每条连接的判定，本 change 的控制面写授权复用同一 Space 角色、节点范围、撤销版本和有效凭证语义，但不复用该 per-connection 对象。
- 规格规定但本阶段不实现：工单/Attempt/证据/评审状态机、控制面命令与读请求、评审视图和交付门禁。后续实现与 E2E 验证按 `tasks.md` 在规格冻结和授权后进入交付流程。
- 验收门槛按 roadmap change 8、PRD §6.13/§6.14、D-018、D-026 写入 spec 与对齐矩阵：显式主流程用户步骤数、新概念数、一键下一步、安全确认分离、无 Provider/API Key 入口、普通界面隐藏内部术语、不以会话结束代替目标完成。roadmap 的 UX 声明由负责人按流程补齐，本阶段不改 roadmap；本 change 不声称人工批准，也不取得归档或发布授权。
