# ade-agent-hosting

- 产品能力增量：C1 节点与会话运行时、C2 Agent 适配与已有会话、C7 SuperBot 与通知、C8 桌面工作台；不改写 C3 worktree 所有权与 C4/C5 身份/传输所有权。
- 依赖：`agent-adapters-and-existing-sessions`、`desktop-conversation-workbench`、`worktree-isolation`、`superbot-goal-intake`
- 里程碑：M3.5 ADE 基础（change 12 的真实接入之后、持续自治之前）
- 状态：`planned`（用户已授权方案 A 与工作区漂移行业共识补齐；独立 verifier 评审后按个人自动评审流写入 plan_review / auto_approve，不伪造人工批准，不进入归档或发布。）
- 规格入口：
  - `proposal.md`：为什么、改什么、边界与影响。
  - `design.md`：能力声明来源矩阵、会话工作区绑定与漂移栅栏、接管/分页/实时订阅/执行器下发设计、分阶段实施与验证矩阵。
  - `tasks.md`：逐阶段可复跑任务与最终真实验收检查，含方案 A 与漂移五类场景判据；仅勾选有真实证据的项。
  - `specs/agent-drivers/spec.md`、`specs/ade-session-runtime/spec.md`、`specs/session-transcript/spec.md`、`specs/ade-read-model/spec.md`、`specs/superbot-executor-routing/spec.md`、`specs/desktop-ade-workbench/spec.md`。
- 对旧条款的关系：本 change 以新 capability delta 显式替代 change 3 的 Claude/OpenCode 只读控制矩阵与旧探测规则、change 12 的“不扩展 Claude/OpenCode 写入能力”非目标及旧只读界面/定时任务导航约束；并按用户授权显式 supersede 本 change 草案原有的三入口 IA、禁用词收窄条款与 `tasks.md` 7.1、7.6 / 最终验收矩阵第 8、9 项旧判据。旧 change 目录与其已冻结 approvals 哈希保持不变；生效后以本 change 规格为准。
