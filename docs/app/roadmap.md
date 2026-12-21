# lemonade 应用交付路线

- 状态：已确认（MVP change 1-10 为本轮交付范围，change 11 后续）
- 日期：2026-12-17
- 架构：`docs/app/architecture.md`
- 决策：`docs/app/decisions.tsv`

## Capability 清单

| ID | capability | 职责与对外行为 | 数据所有者 | 依赖 |
|---|---|---|---|---|
| C1 | 节点与会话运行时 | 注册节点，管理 Session 与 SessionIncarnation，保存事件日志，接收幂等命令，重启后恢复 | 节点 daemon | 无 |
| C2 | Agent 适配与已有会话 | 发现 Claude Code、Codex、OpenCode 会话，探测本机已装 Agent 及用户已配置模型标签与可用性（不读取密钥），归一化事件，声明并执行可用控制能力 | 节点 daemon | C1 |
| C3 | Worktree 隔离 | 解析 WorkspaceSpec，按 Repository 创建 worktree，维护写租约、检查点和安全清理 | 节点 daemon | C1 |
| C4 | 身份、授权与审计 | 创建本地 Space，生成/登记设备密钥，签发一次性邀请与二维码配对，Space 级授权与设备撤销，管理 SuperBot 委托权限，记录人工与自动操作 | 控制面持目录与授权，设备本机持私钥 | 无 |
| C5 | 发现、连接与中继 | 发布 mDNS/DNS-SD 最小发现信息，探测 Tailscale 与局域网直连，不可达或组播受限时经中继，定义控制面离线降级 | 控制面存目录，中继只存临时路由 | C4 |
| C6 | 目标工单与交付 | 管理目标 Ticket、WorkspaceSpec、Attempt、里程碑、Case 记录、验收条件、人工评审和交付证据 | 控制面 | C1、C3 |
| C7 | SuperBot 与通知 | 接收目标，创建工单和 WorkspaceSpec，持续监督进度，只从节点现有 Agent 与已配置模型中选择执行，与用户沟通，准备交付并发送通知 | 控制面 | C2、C4、C6 |
| C8 | 桌面工作台 | 零账号启动，展示同一 Space 的节点、已装 Agent 与已配置模型、Agent 会话、目标工单、工作区、diff、审批和交付证据，按统一界面风格呈现目标、进展与下一步 | 客户端 | C1、C2、C5、C6 |
| C9 | 移动伴侣 | 扫码一次配对后查看同一 Space 全部已授权节点，向 SuperBot 说目标，查看进展、会话及节点可用 Agent/模型状态，处理审批，接收唤醒通知 | 客户端 | C2、C4、C5、C6 |
| C10 | SSH 辅助节点引导 | 从本机 SSH 配置发现主机，委托系统 OpenSSH 连接，经签名制品安装、单次票据登记和运行时健康检查接入节点 | 桌面持有本机作业，控制面持有票据和节点身份，节点持有安装清单 | C1、C4、C5、C8 |

## Change 路线

| # | change | capabilities | depends_on | milestone | acceptance | status |
|---|---|---|---|---|---|---|
| 1 | core-protocol-and-edge-skeleton | C1, C4 | - | M0 运行骨架 | 节点可配对。零账号创建 Space，设备本机生成密钥，一次性邀请单次有效，撤销版本生效。假适配器产生事件和待审批命令。断线重连按序号补齐。重复命令只产生一次效果。daemon 重启不重复执行旧命令。UX 验收：本 change 无界面，主流程 0 用户步骤、0 个新概念、异常下一步 N/A。 | verified |
| 2 | relay-and-path-fallback | C5 | core-protocol-and-edge-skeleton | M0 运行骨架 | 节点不开放入站端口。客户端优先 Tailscale/局域网直连，不可达时经中继完成加密流。中继无法解密测试载荷。局域网发现仅作提示，组播被阻断时能降级；撤销设备后旧凭证失效。UX 验收：本 change 无界面，主流程 0 用户步骤、0 个新概念、异常下一步 N/A。 | verified |
| 3 | agent-adapters-and-existing-sessions | C2 | core-protocol-and-edge-skeleton | M1 跨机工作 | 能发现并只读查看三类 CLI 的已有会话。至少一个受管适配器完成发送 prompt、拦截审批、批准后继续、停止和恢复。界面准确显示不支持的操作。上报本机已装 Agent、可用性及用户已配置模型标签，不读取或输出密钥。UX 验收：本 change 无界面，主流程 0 用户步骤、0 个新概念、异常下一步 N/A。 | verified |
| 4 | worktree-isolation | C3 | core-protocol-and-edge-skeleton | M1 跨机工作 | 同一 monorepo 的多个目录根共享一个 worktree 和租约，不同仓库分别创建。并发 Attempt 不共用写租约。主 checkout 保持干净。创建中途崩溃后可幂等恢复。脏工作区不会被清理。UX 验收：本 change 无界面，主流程 0 用户步骤、0 个新概念、异常下一步 N/A。 | verified |
| 5 | desktop-workbench | C8 | relay-and-path-fallback, agent-adapters-and-existing-sessions, worktree-isolation | M1 跨机工作 | 桌面端无登录页直接进入工作台，展示同一 Space 的节点和 Agent 会话，查看 diff，发送指令和管理审批。主流程满足极简 UX 与界面风格门槛，技术诊断折叠，状态过期与不支持的操作有明确显示。 | verified |
| 6 | local-space-and-lan-discovery | C4, C5 | relay-and-path-fallback, agent-adapters-and-existing-sessions, desktop-workbench | M1 多机互通 | 创建者电脑或手机一次扫码配对后能查看同一 Space 全部已授权内网节点的 Agent 会话，不逐台配对。创建者电脑关机不影响其他节点直连。mDNS 被阻断或 AP 隔离时 5 秒内按 Tailscale → 局域网（mDNS、二维码/邀请、控制面目录端点提示、缓存端点）→ 中继降级并明确显示路径。控制面离线时节点会话继续，全局写明确暂停。 | verified |
| 7 | ssh-node-bootstrap | C10 | relay-and-path-fallback, worktree-isolation, desktop-workbench | M1 节点接入 | 桌面端能列出已有 SSH 别名并接受 `user@host[:port]`。系统 OpenSSH 完成主机验证和连接，签名制品经确认后安装并登记。关闭 SSH 后节点仍能经直连或中继在线。主机密钥变化中止，重复票据被拒绝，重试不产生重复节点。 | verified |
| 8 | ticket-delivery | C6 | core-protocol-and-edge-skeleton, agent-adapters-and-existing-sessions, worktree-isolation | M2 交付闭环 | 目标工单可绑定一个或多个仓库目录并创建多个 Attempt。会话失败或替换不改变目标。评审能看到提交、diff、测试和风险证据。只有人工验收或明确策略通过后进入 delivered。 | verified |
| 9 | mobile-companion | C9 | relay-and-path-fallback, agent-adapters-and-existing-sessions, local-space-and-lan-discovery, ticket-delivery | M2 交付闭环 | 移动端扫码一次配对后查看同一 Space 全部已授权节点与工单。同一局域网优先直连，受限或外网经 Tailscale/中继。审批未收到节点确认时不显示已批准。推送不含会话正文，不保存也不录入模型密钥。 | verified |
| 10 | superbot-goal-intake | C7 | desktop-workbench, ticket-delivery, mobile-companion | M3 目标入口 | 用户可以说出目标，SuperBot 生成目标工单、完成标准、WorkspaceSpec 和里程碑草案。确认后可创建工单、启动或替换会话、汇报进度和发出提醒。SuperBot 只从节点已装 Agent 及其已配置模型中选择；不直接调用 Provider API，不提供密钥配置；无可用组合时暂停并提示下一步，不编造进度。所有动作带授权与审计。 | verified |
| 11 | superbot-delegated-supervision | C7 | superbot-goal-intake | M4 项目负责人 | 在用户授予的仓库、节点、预算和期限内，SuperBot 可主动重试、更换 Agent、创建新 Attempt 和调整拆分。范围变化、超限和风险动作升级给用户。Case 记录持续保存，最终交付仍需人工或明确策略确认。 | planned |
| 12 | desktop-conversation-workbench | C8 | desktop-workbench, agent-adapters-and-existing-sessions, ticket-delivery, superbot-goal-intake | M3 目标入口 | 方案 B 深色对话中心成为生产默认界面，真实展示 Claude Code、OpenCode、Codex 探测状态、能力差异、已有会话只读详情与工单目录/五类证据/待审批/下一步；Codex 受管会话经真实 app-server 启动、发送、审批、暂停/恢复/停止/中断，受管启动与导入由节点分配隔离目录，导入仅对 `restore_supported=true` 生效；Claude/OpenCode 只读模式与定时任务如实标注未接入；主界面不暴露协议、租约、worktree、内部 ID 或 Provider/密钥。UX 验收：主流程 ≤3 用户步骤（审批/暂停 ≤2 步）、新概念 ≤3 个且首屏一次性解释、异常路径一键下一步、0 账号、0 Provider/API Key 入口；高风险动作二次确认说明影响、后果与撤销性。 | approved |

## 极简体验与界面风格验收门槛（适用于所有 change）

- 每个 change 的 acceptance 必须写明主流程用户步骤数、需要理解的新概念数、异常路径的一键下一步；未说明的不进入实现。
- 验收目标：首次启动看到本机或内网节点 0 账号 0 网络配置；添加一台机器 ≤ 2 个产品决策；扫码配对 ≤ 2 步；选择节点已有 Agent 与已配置模型 ≤ 2 步（SuperBot 自动选择时 0 步）；审批或暂停 ≤ 2 步。
- OS/OpenSSH 主机密钥确认、sudo 提权和不可逆/高风险动作确认属于安全确认，不计入折叠步数，但必须出现在计划中。
- 主界面不出现协议、租约、票据、密钥或 worktree 等内部术语；必要信息放入可折叠的“连接详情/诊断”。
- lemonade 不出现 Provider 或 API Key 配置入口；模型配置留在原 Agent CLI。
- 页面原型按 `lemonade.md` §6.14 验收：首屏以目标、进展、风险和唯一下一步为主；加载、空、离线、成功、失败和过期状态使用统一组件；错误给出恢复动作，颜色不单独传意。
- 高风险、不可逆、权限、预算或范围变化必须明确展示影响、后果和撤销性，不能以极简为由隐藏。桌面与移动端共用术语和状态表达，不以配置页、控制面板、装饰性仪表盘或连续弹窗承接系统复杂度。
- 任何新能力若增加主流程步骤或暴露新概念，必须在设计评审中说明不可削减的理由并提供默认路径。

## 批准与推进

本路线只拆分 change 和顺序，不代替单个 change 的规格。

本路线已确认。按顺序把第 1 个 change 交给 `openspec-planning` 产出 proposal、spec delta、design 和 tasks。批准记录写入 OpenSpec 根目录下的 `openspec/approvals/<change>.tsv`。没有批准记录时，change 不进入实现。

MVP 核心范围是第 1 到第 10 个 change。第 11 个 change 是 SuperBot 从目标入口成长为项目负责人的下一阶段重点，必须在委托权限、预算、停止条件和升级策略验收后推进。最终交付、合并、部署和删除数据不交给无限制自动接管。
