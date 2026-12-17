# lemonade 立项架构

- 状态：已确认（应用级立项基线，2026-12-17）
- 日期：2026-12-17
- 输入：`lemonade.md` v1.5

## 1. 立项判断

lemonade 是自托管的个人与小团队工具，不走新业务启动闸门。系统边界已确认，后续按路线逐个进入 change 的 OpenSpec 规格。

MVP 覆盖以下范围：

- 每台机器运行一个节点守护进程，管理本地 Agent 会话、事件日志和 Git worktree。
- 本地 Space 作为自托管信任域。设备在本机生成密钥，通过一次性二维码/邀请加入；不强制云端账号或密码登录。
- 控制面管理设备、节点、项目、仓库、目标工单、WorkspaceSpec、授权和跨机投影。
- 局域网通过 mDNS/DNS-SD 发现同一 Space 的节点；Tailscale 和局域网可达时优先直连，发现受限或不可达时经控制面目录降级或公网中继加密转发。
- 桌面端提供工作台。移动端提供查看、审批、发指令和通知。
- 模型 BYOK 沿用本机 Agent：用户在自己安装的 Claude Code、Codex、OpenCode 中配置模型 Provider 和模型。lemonade 不接入 Provider、不保存或测试模型凭据；SuperBot 只从节点已装 Agent 及其已配置模型中选择。
- 接入 Claude Code、Codex、OpenCode 的现有会话和受管会话。
- 一张工单是一个持久 Case，承载目标、完成标准、里程碑、一个或多个仓库目录和执行尝试。
- SuperBot 从目标出发创建工单和 Attempt，确认后启动或替换会话，持续汇报并在满足完成标准后准备交付。
- 桌面端复用当前用户的 SSH 配置，通过系统 OpenSSH 自动安装、登记和初始化远端 Mac/Linux 节点；完成后不再依赖 SSH。

MVP 不覆盖以下范围：

- 强制云端账号、邮箱登录、OIDC/SSO 或公有云多租户售卖、企业级 RBAC、跨组织计费。
- 通用模型托管、模型 Provider 接入、模型密钥管理、连通性测试或计费；不读取、复制、同步或代管 Agent 模型凭据。
- 无限制自动接管、自动合并、生产部署和高风险操作自治。
- 把节点上的全部会话正文同步到控制面。
- 在手机端提供完整代码编辑器和终端工作台。
- 把 SSH 作为长期运行时控制通道、会话传输层或移动端入口，复制上传用户 SSH 私钥，或静默跳过主机密钥校验。
- 把 mDNS/局域网发现结果当作身份或授权；或在 AP 隔离网络下假装能绕过中继。
- 承诺控制面离线时仍有全局目录一致、SuperBot 自动调度和新设备配对。

关键约束：

- 各 CLI 的本地会话存储是私有格式，版本变化快。控制操作必须走官方接口、协议服务或插件回调。
- 节点通常没有公网入站端口。中继网关不能让节点具备入站能力，只能承接节点主动建立的出站隧道。
- 手机不在同一 tailnet 且不在允许直连的同一局域网时无法直接访问节点。此时只能先进入 tailnet、加入可直连局域网，或经中继转发。
- mDNS/DNS-SD 在访客 Wi-Fi、AP 隔离和企业网络会被阻断。发现仅作候选端点提示，授权和身份仍由 Space 目录公钥与 E2EE 握手完成。
- 控制面是目录、授权版本、工单和 SuperBot 调度的真相源。Space 可内嵌在桌面端，也可运行在常开主机/NAS；控制面离线时保留节点会话与已配对设备直连，但全局写操作和撤销同步暂停并在恢复后补齐。
- 模型凭据和配置由原 Agent CLI 在本机管理。daemon 只上报已安装 Agent、可用性与已配置模型标签，不读取密钥。SuperBot 不直接调用模型 Provider，只调度节点已有 Agent 及已配置模型。
- APNs 和 FCM 的外发载荷不能承载端到端加密内容，只能发送唤醒信息和资源 ID。
- ObservedSession 没有由 daemon 持有的进程句柄。除非适配器支持安全恢复，否则只能查看。
- SSH 只承担一次性的节点引导和用户显式发起的维护。安装完成后，信任根和连接路径切换到 daemon 公钥、直连或中继，不以 SSH 作为自动回退。

## 2. 选定架构

候选方案 A 把控制面当作数据枢纽。它统一保存会话正文、diff 和终端流，客户端只连接控制面。这个方案实现直白，但控制面会成为敏感内容中心，断网时节点能力受限，中继也无法做到真正不读取内容。

候选方案 B 把运行真相留在节点，把业务真相留在控制面，把中继做成无状态加密转发层。客户端经短时授权后直接连接节点，或在不可达时经中继连接节点。控制面只保存元数据、摘要、引用和业务状态。lemonade 采用方案 B。

```mermaid
flowchart LR
    Desktop[桌面端] -->|Tailscale 或局域网直连| DaemonA[节点 A daemon]
    Mobile[移动端] -->|Tailscale 或局域网直连| DaemonA
    Desktop -.->|mDNS / DNS-SD 发现| DaemonB[节点 B daemon]
    Mobile -.->|mDNS / DNS-SD 发现| DaemonB
    Desktop -->|Tailscale 或局域网直连| DaemonB
    Mobile -->|Tailscale 或局域网直连| DaemonB
    Desktop -->|加密帧| Relay[无状态中继网关]
    Mobile -->|加密帧| Relay
    Relay -->|节点主动建立的出站隧道| DaemonA
    Relay -->|节点主动建立的出站隧道| DaemonB
    Desktop -->|HTTPS 与 WebSocket| Control[可选控制面 / SuperBot 主机]
    Mobile -->|HTTPS 与 WebSocket| Control
    Desktop -.->|一次性 SSH 安装与启动| DaemonA
    DaemonA -->|签名投影与心跳| Control
    DaemonB -->|签名投影与心跳| Control
    DaemonA -->|真实进程与事件流| Agents[Claude Code / Codex / OpenCode / 本机模型配置]
    DaemonA --> Worktree[本地 Git worktree]
```

### 2.1 数据与状态所有权

| 上下文 | 位置 | 拥有的真相 | 不拥有 |
|---|---|---|---|
| 本地 Space 与设备身份 | 控制面（可内嵌桌面端或常开主机） | `Space`、设备公钥与角色、邀请、节点目录、能力、端点提示、授权版本、撤销状态 | 设备私钥、会话正文、进程、worktree |
| 节点与局域网发现 | 节点 daemon（mDNS 发布）；控制面目录 | 局域网服务公告（协议版本、Space 短指纹、节点 ID、能力摘要、公钥指纹） | 信任与授权结果、会话内容 |
| Agent 能力与模型元数据 | 节点 daemon | 已安装 Agent、可用状态、已配置 Provider/模型标签、适配器能力 | 模型密钥、OAuth 凭据、Provider 配置（由原 Agent CLI 在本机管理） |
| 项目、仓库与目标工单 | 控制面 | 项目、Repository、目标工单、WorkspaceSpec 声明、Attempt、验收条件、Case 记录、评审和交付状态 | 节点本地路径、会话运行状态 |
| SuperBot 与通知 | 控制面 | 目标对话、计划、里程碑、监督状态、委托权限、预算、升级策略、提醒规则和决策审计 | 节点进程、worktree 和业务表直接写入 |
| 会话运行时 | 节点 daemon | Session、SessionIncarnation、进程、原生会话引用、命令收件箱、审批、事件日志、快照、outbox | 工单状态、全局授权 |
| Worktree 管理 | 节点 daemon | 仓库路径、worktree 路径、分支、base commit、租约、锁、检查点 | 逻辑项目和工单 |
| SSH 节点引导 | 桌面 Wails Go 后端、控制面、节点 daemon | 桌面持有本机引导作业和脱敏诊断；控制面持有单次 `EnrollmentTicket` 与节点登记；节点持有设备密钥和服务安装清单 | SSH 私钥、密码、代理套接字；长期运行连接 |
| 中继网关 | 中继服务 | 临时连接和路由租约、限流计数 | 会话、内容、授权结果 |
| 桌面端与移动端 | 客户端 | 界面状态、缓存、草稿、系统安全存储中的设备密钥、推送 token | 任何权威业务状态、模型凭据 |

控制面可以缓存会话和审批投影，供列表、搜索和通知使用。投影不是真相。客户端操作必须先变成命令，再由所属上下文验证并提交。

## 3. 核心领域模型

PRD 中工单是目标，Session 是执行资源。只用一个 `AgentSession` 会同时表示历史记录、运行中的进程和可恢复的对话，让暂停、恢复、审批和重启语义互相冲突。架构拆成以下对象。

| 对象 | 含义 | 所有者 |
|---|---|---|
| `Ticket` | 用户目标的持久 Case，保存 Goal、完成标准、里程碑、WorkspaceSpec、Attempt、Case 记录和交付状态 | 控制面 |
| `WorkspaceSpec` | 工单的多根工作区声明。列出仓库、目录根、基础提交、读写角色和用途 | 控制面声明，节点 daemon 解析并落实 |
| `ObservedSession` | 从外部 CLI 发现的会话。记录原生 ID、工作目录、摘要和原生游标 | 节点 daemon，只读投影 |
| `Session` | 稳定的会话工作流标识，可对应多次运行 | 节点 daemon |
| `SessionIncarnation` | 一次 daemon 托管进程运行，持有 epoch、进程和事件游标 | 节点 daemon |
| `Attempt` | 工单的一次执行尝试，绑定工作区解析结果、主 Session 和子 Session | 控制面 |
| `Delivery` | 工单或 Attempt 的交付候选，汇总提交、diff、测试、风险和验收结果 | 控制面 |
| `ApprovalRequest` | 一次具体动作的人工决定请求 | 节点 daemon |
| `Command` | 发往所属上下文的意图，带幂等键和前置条件 | 发起方提交，目标上下文执行 |
| `WorktreeLease` | 一个 worktree 的唯一写租约 | 节点 daemon |
| `Space` | 自托管信任域，持有节点/设备目录与授权策略 | 控制面 |
| `Device` | 桌面端、移动端或节点的设备密钥身份；控制面只存公钥、角色与撤销版本 | 设备持有私钥，Space 目录持有授权 |
| `EnrollmentInvite` | 短期单次的 Space 配对邀请，可经二维码传递 | 控制面 |

Space 级配对一次生效：设备成为 Space 成员后可访问全部已授权节点，仍按节点、项目或工单授权收窄。mDNS/DNS-SD 只产生候选端点；节点身份、Space 归属和权限由目录公钥与 E2EE 握手校验。

lemonade 不新增模型配置、Provider 凭据或模型运行时对象。模型由机器上的 Agent CLI 自带配置决定，daemon 只上报可用 Agent 与已配置模型标签。

工单与执行的关系：

- 一张 `Ticket` 包含一个目标、一个 `WorkspaceSpec` 和多个 `Attempt`。
- 一个 `Attempt` 可以包含一个主 `Session` 和多个子会话。失败或替换会话不改变 `Ticket`。
- `WorkspaceSpec` 可以包含多个 `WorkspaceRoot`。同一个 Repository 的多个目录根共享一个 worktree 和一个 `WorktreeLease`。不同 Repository 分别创建 worktree 和租约。
- Project 是长期目录和默认规则，Repository 是 Git 来源，Ticket 决定这次目标实际涉及哪些仓库和目录。

同一次恢复会创建新的 `SessionIncarnation`。它保留同一个 `Session` 和原生会话上下文，但不冒充旧进程。并行尝试创建新的 `Session` 和 worktree。

状态必须分开保存：

- `SessionIncarnation`：`created`、`running`、`waiting_input`、`waiting_approval`、`paused`、`exited`、`failed`。
- `ApprovalRequest`：`pending`、`approved`、`denied`、`expired`、`cancelled`、`superseded`。
- `Attempt`：`queued`、`running`、`blocked`、`completed`、`failed`、`cancelled`。
- `Ticket`：`open`、`ready`、`in_progress`、`review`、`delivered`、`closed`、`cancelled`。

Agent 回合完成只改变会话状态。工单进入 `review` 或 `delivered` 需要独立规则和人工确认。

## 4. 结构化事件与命令

### 4.1 持久事件

节点 daemon 在本地追加事件，再通过 outbox 发布投影和同步窗口。

```json
{
  "schema_version": 1,
  "event_id": "evt_01J...",
  "stream_id": "session:ses_01J...",
  "seq": 42,
  "aggregate": {
    "node_id": "node_macbook",
    "session_id": "ses_01J...",
    "incarnation_id": "inc_01J...",
    "attempt_id": "att_01J...",
    "item_id": "item_01J..."
  },
  "type": "approval.requested",
  "occurred_at": "2026-12-17T08:00:00Z",
  "actor": {
    "kind": "agent",
    "id": "codex"
  },
  "causation_id": "evt_01J...",
  "adapter": {
    "name": "codex",
    "version": "0.178.0",
    "native_session_id": "019...",
    "native_cursor": "128"
  },
  "visibility": "content",
  "payload": {}
}
```

事件规则：

- `seq` 由 daemon 为每个 `stream_id` 单调分配。时间戳只用于显示，排序以 `seq` 为准。
- 传输采用至少一次投递。接收方按 `event_id` 去重，按 `seq` 补齐缺口。
- token delta、PTY 输出和进度属于短暂帧。它们可以合并和丢弃，不进入持久业务事件。
- 终端大块输出存节点内容存储。持久事件只保留摘要和内容引用。
- 客户端从 `(snapshot, last_seq)` 恢复。游标早于保留窗口时，daemon 返回 reset 和新快照。
- `visibility` 为 `metadata` 的事件可以进入控制面投影。`content` 和 `secret` 默认留在节点，经端到端通道按需读取。

首版事件类型：

| 类别 | 事件 |
|---|---|
| 会话 | `session.discovered`、`session.incarnation.created`、`session.state.changed` |
| 消息 | `message.user`、`message.assistant.completed` |
| 工具与审批 | `tool.started`、`tool.completed`、`approval.requested`、`approval.resolved` |
| 文件与 worktree | `file.changed`、`worktree.leased`、`worktree.checkpointed` |
| 命令 | `command.accepted`、`command.rejected`、`command.completed` |
| 节点 | `node.heartbeat`、`node.capabilities.changed`、`node.offline` |

### 4.2 命令

命令表示“请求做什么”。事件表示“已经发生什么”。两者不能共用一个信封。

```json
{
  "schema_version": 1,
  "command_id": "cmd_01J...",
  "type": "session.send_prompt",
  "target": {
    "node_id": "node_macbook",
    "session_id": "ses_01J...",
    "incarnation_id": "inc_01J..."
  },
  "actor": {
    "kind": "user",
    "id": "usr_01J...",
    "device_id": "dev_01J..."
  },
  "issued_at": "2026-12-17T08:00:02Z",
  "expires_at": "2026-12-17T08:05:02Z",
  "preconditions": {
    "epoch": 3,
    "state": "waiting_approval",
    "expected_seq": 42
  },
  "payload": {}
}
```

节点命令收件箱按 `command_id` 去重。daemon 在执行前检查授权、租约、epoch、过期时间和当前状态。检查失败时只记录拒绝事件。命令检查通过后仍有唯一效果。

人工在本地终端接管前，daemon 先暂停远端控制并递增 `session_epoch`。旧设备上的延迟命令会因 epoch 不匹配而失效。

### 4.3 审批

审批只对 `waiting_approval` 的受管会话成立。每条 `ApprovalRequest` 绑定工具调用 ID、动作摘要、输入哈希、会话 epoch、过期时间和允许的决定范围。

“批准”是决定，不是执行完成。工具执行状态单独记录。daemon 在真正执行前再次校验输入哈希、epoch 和租约。动作内容发生变化时，原批准失效。

本地终端、桌面端、移动端、策略和 SuperBot 的决定都作为命令进入 daemon。daemon 用单写者状态机决定唯一结果。客户端只有收到 daemon 的执行结果或确认事件后，才显示“已批准”。

默认策略：

- worktree 内的只读检查可以自动允许并记录审计。
- 写文件、执行命令、联网和读取密钥默认询问。
- 不可逆或破坏性动作默认拒绝，不交给模型判断。
- 未知动作进入人工审批。

## 5. Agent 接入与现有会话

### 5.1 两种会话来源

| 来源 | 发现方式 | 可观察范围 | 可控范围 |
|---|---|---|---|
| `ObservedSession` | 读取 CLI 的会话索引或官方列表接口 | 历史事件、摘要、原生游标 | 只读。除非用户显式恢复，否则不发送指令、不审批、不终止 |
| `ManagedSession` | daemon 通过官方 SDK、app-server、服务 API 或 hooks 启动 | 结构化事件和实时流 | 由适配器能力决定 |

把已有会话恢复为 `ManagedSession` 时，必须创建新的 `SessionIncarnation`。界面显示恢复前后的关系，不显示为“接管旧进程”。

适配器能力至少包含：历史发现、实时流、发送 prompt、打断、暂停、恢复、审批拦截、fork、checkpoint。每个会话展示实际可用能力。界面不根据 Agent 名称推断能力。

适配器还负责探测本机已装 Agent、可用性、已配置 Provider/模型标签与模型选择限制。探测只使用官方接口或受支持的配置元数据，不读取模型密钥。SuperBot 只从节点上报的可用 Agent 与已配置模型组合中选择。

### 5.2 本机已确认的接入面

2026-12-17 的本机版本给出了可优先验证的官方入口：

| Agent | 本机版本 | 优先接入面 | 限制 |
|---|---|---|---|
| Codex | 0.178.0 | `codex app-server`、`codex remote-control`、`resume`、`fork`、`queue` | app-server 仍标为实验能力。协议升级要纳入适配器测试 |
| Claude Code | 2.1.339 | background agents、`claude agents --json`、`claude logs`、`claude attach`、hooks | 本地 JSONL 中的 `permissionDecision` 多是已结算结果，不能当作待审批请求 |
| OpenCode | 2.4.3 | ACP、v2 API server、`session list`、`session export`、`session import`、事件序号 | `permission` 表表示持久授权，不等于当前审批。需要适配 v1 和 v2 数据结构 |

适配器不得直接修改 CLI 的 SQLite 或 JSONL 文件。私有存储只用于只读观察、恢复辅助和断线补齐。实时控制和审批拦截必须走官方接口或受支持的 hook。

没有结构化控制接口时，PTY 只作为降级模式。PTY 输出显示为终端流，不伪装成可靠的工具调用和审批事件。

### 5.3 第一个受管适配器

优先验证 Codex `app-server`。它提供结构化请求、审批、恢复和事件接口，也有可生成类型与 JSON Schema 的工具。

OpenCode 作为第二个结构化适配器。Claude Code 先完成只读发现和事件归一化，再验证 hooks 的阻塞式审批回调。验证不通过时，Claude Code 继续停留在观察模式。

## 6. Worktree 隔离

每个受管 `Attempt` 先解析 `WorkspaceSpec`。同一个 Repository 的多个目录根共享一个 worktree，不同 Repository 分别创建独立 worktree。worktree 基于不可变的 `base_sha` 创建命名分支。用户主 checkout 不作为受管写入目录。`ObservedSession` 没有隔离保证，保持只读。

节点 daemon 是 worktree 的唯一写者：

- 一个 daemon 进程加本地进程锁串行化 Git 操作。不同机器使用各自 clone，不需要跨机分布式锁。
- 网络盘仓库拒绝作为共享写目标。
- `WorktreeLease` 绑定 `worktree_id`、`repository_id`、`attempt_id`、主 `session_id`、`epoch` 和过期时间。同一 worktree 只允许一个活动写租约。
- 子 Agent 由父适配器管理，共享父 worktree，不建立第二个竞争租约。
- 创建流程按 `attempt_id` 幂等。崩溃恢复时先检查已有路径、分支和 Git 记录，再补齐缺少的部分。
- 命令携带 lease epoch。暂停后迟到的旧命令会被拒绝。

检查点记录 `head_sha`、`tree_sha`、未跟踪文件清单和适配器事件游标。ignored 文件、外部服务和网络副作用不在完整回滚保证内。

清理只删除已合并或明确废弃，并且工作区干净的 worktree。存在未提交改动或未合并提交时保留目录并提示用户。daemon 不自动合并，交付通过 PR 或人工评审完成。

## 7. 网络、安全与 Agent 模型

### 7.1 路径选择与局域网发现

Space 目录保存节点公钥、授权版本和端点提示，不把提示当作在线保证。节点 daemon 在局域网通过 mDNS/DNS-SD 发布 `_lemonade._tcp` 服务，TXT 只含协议版本、Space 短指纹、节点 ID、能力摘要和公钥指纹，不广播用户名、目录、工单或会话内容。

客户端按以下顺序探测并使用可用路径：

1. Tailscale 地址直连。
2. 可信局域网地址直连。优先使用 mDNS 发现的同一 Space 节点，或控制面/二维码提供的候选地址。
3. 经中继网关连接到节点主动维持的出站隧道。

发现与路径降级：

- mDNS 只提供候选端点，不提供授权。客户端必须使用 Space 目录中的节点公钥建立 E2EE 通道，并校验设备凭证、角色和撤销版本。
- mDNS/组播被阻断、客户端没有本地网络权限、AP 隔离或候选地址不可达时，按 Tailscale、局域网（mDNS、二维码/邀请、目录端点提示、缓存端点）到中继的顺序继续尝试；不得无限停留在“搜索中”。
- 每台节点独立接受授权客户端访问，不由创建者电脑转发。创建者电脑离线只影响其自身节点。
- 控制面离线时，已配对客户端和节点仍可直连已有节点并查看或控制已有会话。新配对、撤销同步、新工单、SuperBot 调度、全局目录写操作以及新的中继授权/租约续期暂停；已有有效中继连接在租约内可继续，控制面恢复后幂等补齐。
- 移动端按系统要求说明并申请本地网络权限（iOS `NSLocalNetworkUsageDescription`/`NSBonjourServices`，Android 本地网络权限）；拒绝后自动使用可用降级路径。

### 7.2 中继、端到端加密与撤销

中继网关只维护连接路由、租约和限流。节点启动后主动连接中继，客户端再按节点 ID 连接。中继不保存消息，不读取业务载荷。

外到内使用 TLS。客户端到节点之间再建立应用层加密通道，首版采用 `Noise_XX_25519_ChaChaPoly_SHA256`，提供双向身份认证和前向保密。中继能看到的只有连接 ID、节点 ID、流量大小和时序。

设备首次运行生成独立密钥对（首版 Ed25519 签名密钥与 Noise 密钥），私钥存系统密钥库或受限本地密钥文件。控制面记录设备公钥、角色、节点范围和撤销版本。配对邀请短期、单次使用，经二维码/邀请码传递，不进入日志、命令行参数或审计正文。

撤销语义：

- 在线节点收到撤销后立即断开该设备并拒绝新命令。
- 离线节点重新上线后先同步撤销状态；短期设备凭证和离线宽限期到期后拒绝新命令，不承诺无限离线可用。
- 撤销不收回失窃设备已缓存的正文，也不影响本机管理员或 Agent 进程可读的本地内容。

### 7.3 可选控制面主机与离线降级

控制面仍只有一套实现，可按部署形态运行：

- **桌面内嵌模式**：桌面 Wails 后端启动本地控制面，零配置创建 Space；适合个人单机和局域网多机，桌面关闭时全局工单和 SuperBot 调度暂停。
- **常开主机模式**：同一控制面二进制运行在常开电脑、NAS、迷你主机或 Docker Compose，配合同一 `lemonade-control` + SQLite；需要长期多端同步、SuperBot 调度和跨网中继时推荐。
- 两种模式共用 Space、设备、授权和工单模型，没有独立的“云端账号模式”。

离线行为：

- 控制面不可达时，节点 daemon、受管 Agent、事件日志、worktree 租约继续运行；已配对客户端按缓存目录 + mDNS/候选端点直连节点。
- 新设备配对、邀请签发、设备撤销收敛、新工单、SuperBot 自动调度、全局搜索/目录变更暂停；控制面恢复后按幂等键补齐。
- 客户端明确显示“控制面离线 / 节点直连可用”，不把缓存投影显示为最新权威状态。

### 7.4 推送与离线

- APNs 和 FCM 只发送“有新事件”和资源 ID。客户端唤醒后建立加密连接读取内容。
- daemon 断线时，本地 Agent 和事件日志继续运行。重连后从最后确认序号补齐。
- 控制面或客户端离线时，界面显示最后已知投影和“状态可能过期”。
- 审批一旦过期即失效，重连后不自动执行。
- prompt 可以按 TTL 排队，执行前重新检查会话状态、epoch 和授权。
- 暂停与取消在重连后按当前状态重新判断，不重放旧状态转换。

审计记录谁在何时、从哪个设备、对哪个动作作出决定。自动策略和 SuperBot 使用独立 actor 类型，不冒充人类。

### 7.5 模型 BYOK 与 Agent 模型选择

lemonade 不管理模型 Provider 或模型凭据。模型配置保持在机器上的原 Agent CLI 中，lemonade 只调度这些 Agent。

- 用户在自己的 Claude Code、Codex、OpenCode 等 CLI 中配置 Provider、登录态和模型。daemon 不读取、不复制、不保存、不测试或同步这些凭据。
- daemon 通过官方接口、服务协议或可查询的配置元数据，上报已安装 Agent、可用状态、能力与已配置 Provider/模型标签。上报不含密钥。SuperBot 使用最新探测结果，过期结果不视为可用。
- SuperBot 创建或替换会话时，只在目标节点当前可用的“Agent + 已配置模型”组合中选择。它不指定未安装 Agent 或未配置模型，不直接调用模型 Provider API，也不在控制面保存模型配置。
- 目标 Agent 或模型不可用时，SuperBot 可在同节点授权范围内选择其他已配置可用组合，或暂停并向用户说明，提示用户在本机 Agent 中配置模型或切换到有可用 Agent 的节点。
- 人工建单、查看已有会话、确定性通知和审批不依赖 SuperBot 所选 Agent/模型可用；没有可用组合时仍可工作。
- lemonade 不提供 Provider 或 API Key 输入、存储、连通性测试、轮换、删除或跨节点同步功能，也不新增模型配置或节点模型运行时。

### 7.6 SSH 辅助首装

引导协调器位于桌面 Wails 的 Go 后端，只有这里能调用本机 OpenSSH、终端和本地 sudo 提示。控制面不读取 `~/.ssh/config`，也不接触 SSH 凭据。

1. 桌面端列出 `~/.ssh/config` 的字面量 Host 别名作为便利入口，也接受手工输入 `user@host[:port]`。解析与连接都交给系统 OpenSSH：用 `ssh -G` 取得生效配置，用系统 `ssh` 建立连接，保留 Include、Match、ProxyJump、证书、ssh-agent 和主机密钥策略。
2. 对主机执行只读探测，取得系统、架构、服务管理器、安装状态、磁盘和 sudo 需求。桌面展示安装计划并取得用户确认。
3. 控制面为单个 `bootstrap_id` 签发短期单次 `EnrollmentTicket`。桌面端取得带发布签名的 daemon 制品，验证签名和校验和后经 SSH 传输。
4. 远端先验证制品和环境，再写入版本化目录并原子启动 launchd 或 systemd 服务。默认服务账号为 SSH 登录用户。需要 sudo 时只通过系统终端或可信提权接口处理，不将密码写入应用状态。
5. daemon 在节点本地生成设备密钥，凭单次票据经出站 HTTPS 登记公钥。控制面登记节点并记录撤销状态。SSH 不参与后续信任。
6. daemon 主动连接中继或进入可直连状态。桌面端通过真实运行链路完成健康检查，再关闭 SSH 会话，不自动回退 SSH。

引导边界：

- 主机密钥按系统 OpenSSH 规则验证。未知主机由用户在终端确认，主机密钥变化立即中止。禁止关闭 `StrictHostKeyChecking` 或自动覆盖 known_hosts。
- 本地调用系统进程使用参数数组，不拼接 shell。远端执行固定脚本，参数经 stdin 传递，远端输出不用于拼接命令。
- 安装按 `bootstrap_id` 幂等；票据单次有效且不进命令行、日志和审计正文。失败保留旧版本和旧身份，半成品服务停止并清理临时文件。
- 多选主机拆为独立作业，单台失败不取消其他主机，批量并发有上限。
- 已有不同身份 daemon 时停止覆盖，用户显式选择采用或替换。安装后的升级由签名制品或系统包管理完成，不重新启用 SSH。
- 首版支持通过系统 OpenSSH 安装 macOS 和 Linux。Windows 首版使用手动安装，OpenSSH 与 Windows 服务接入后续补齐。

## 8. SuperBot

SuperBot 是控制面的项目负责人，也是 lemonade 的核心能力。它不编写业务代码，负责从用户目标出发组织、监督和交付工作。

SuperBot 采用两类成熟模式的组合：

- **Reconciliation loop**：持续比较工单目标与实际进展，决定继续、等待、重试、重新拆解或升级给用户。
- **Orchestrator-worker**：SuperBot 是主控，Agent Session 是执行 worker。worker 的结果回到主控，由主控更新 Case 并判断是否达到完成标准。

监督循环：

1. 接收用户目标，解析已有项目、仓库、目录和工单，必要时向用户提问。
2. 创建或更新 `Ticket`、`WorkspaceSpec`、里程碑和完成标准。
3. 创建 `Attempt`，选择节点与 Agent，通过命令接口启动、恢复或替换 Session。
4. 订阅工单、会话、审批和节点事件，维护 Case 记录和当前计划。
5. 在授权范围内补充指令、重试、更换 Agent 或调整拆分。超出授权时升级给用户。
6. 核对完成标准，收集证据，准备 `Delivery`，请求验收并生成复盘。

### 8.1 自主级别

- **建议模式**：生成工单草案、计划和命令草案，由用户执行。
- **确认执行**：MVP 支持。SuperBot 可以创建工单、绑定工作区、启动或替换会话、发送指令，但外部可见或写入动作先取得确认。
- **委托执行**：v1.1 重点。在用户授予的目标、仓库、节点、预算和期限内主动推进，不需要逐步确认。
- **交付确认**：合并主分支、生产部署、删除数据、读取密钥和最终验收保留人工确认或明确策略确认。

### 8.2 权限与状态边界

- 控制面拥有 SuperBot 的对话、计划、里程碑、委托权限、预算、升级策略和决策记录。
- 节点 daemon 拥有进程、Session、审批、事件和 worktree。SuperBot 不直接修改这些状态。
- SuperBot 使用独立 actor 类型和当前用户委托的权限，不能冒充用户或自行扩大权限。
- 所有建单、调度、重试和交付动作都通过控制面与节点命令接口执行，并带上授权依据、预算和幂等键。
- SuperBot 不直接调用模型 Provider。它只通过控制面与节点命令接口选择节点上当前可用且已配置模型的 Agent；模型凭据由原 CLI 在本机管理，模型返回内容作为不可信输入处理。
- 目标节点没有可用 Agent/模型时，SuperBot 模型推理暂停并升级给用户；人工建单、已有会话、确定性通知和审批继续可用。
- 用户通过 `@` 引用资源是手工上下文入口。SuperBot 的日常监督不依赖用户 @，它主动观察已授权工单。
- 关闭自动调度时，用户仍可手工管理工单和会话。产品目标仍是让 SuperBot 成为主要的项目监督入口。

## 9. 极简体验与界面设计原则

用户体验是最高优先级。极简不是少写界面，而是把发现、授权、选路、重试和一致性收敛留在系统内部。模型配置留在用户熟悉的原 Agent CLI，不在 lemonade 里重复一套。界面默认只保留用户目标、当前进展、例外确认和验收结果。

- **默认零账号、零配置**：首次启动直接进入本机工作台；自动创建或加入 Space、自动发现节点、自动选路。不要求先配置 Tailscale、IP、端口或中继。
- **一次配对，Space 级生效**：手机或电脑扫码/确认一次即可访问所有已授权节点，不逐台配对。撤销也按设备在 Space 级传播。
- **用户词汇与内部模型隔离**：主界面只出现“机器、项目、工单、会话、模型、设备”；`node_id`、endpoint、Noise、mDNS、`EnrollmentTicket`、worktree、租约与发现状态放进可折叠的“连接详情/诊断”。
- **任务优先，不做控制面板**：首屏先给目标、进展、风险和唯一下一步。健康状态不堆状态卡、装饰图表和菜单；桌面端承载完整工作台，移动端按查看、审批和推进目标重排。
- **低噪音视觉与一致状态**：视觉层级克制，颜色不单独传意，必须配文字或图标。加载、空、离线、进行中、成功、失败和过期使用同一套状态组件；动效只反馈状态变化并支持减少动态效果。
- **渐进披露**：权限明细、代理和自定义路径默认折叠；新概念首次出现给一句话解释。模型配置由原 Agent CLI 管理，不在 lemonade 重复提供。
- **失败给下一步**：界面说明发生了什么、保留了哪些结果，并给主要动作（重试、重新扫码、切换中继、在本机 Agent 配置模型、查看诊断），不暴露堆栈、密钥或原始协议错误。
- **只在必要时请求确认**：不可逆操作、权限升级、预算/时间上限、范围变化、高风险动作和产品取舍才打断用户；确认必须说明影响范围、后果和撤销性，不能以极简为由隐藏。OS/OpenSSH 的主机密钥确认和 sudo 提示按系统规则处理。
- **可度量的验收**：每个 change 必须声明核心流程用户操作步数、需理解的新概念数和异常路径下一步，并满足：
  - 首次启动看到本机或局域网节点无需账号或网络配置；
  - 添加一台机器 ≤ 2 个产品决策（选择目标、确认安装计划）；
  - 手机/电脑一次配对 ≤ 2 步（扫码/邀请、确认）；
  - 选择节点已有 Agent 与已配置模型 ≤ 2 步；SuperBot 自动选择可用组合时无需操作；
  - lemonade 主界面和设置中不出现 Provider 或 API Key 配置入口；
  - 审批或暂停 ≤ 2 步。

## 10. MVP 技术选型

| 组件 | 选型 | 持久状态 | 理由 |
|---|---|---|---|
| 共享协议 | Protobuf、Buf、ConnectRPC | 无 | 同一协议生成 Go 和 TypeScript 类型。控制面与节点 NodeService 使用 ConnectRPC；远程节点经 TLS+Noise 上的 HTTP/2，WebSocket 仅用于中继隧道复用 |
| 节点 daemon | Go、`go-pty`、`modernc.org/sqlite`、系统 Git CLI | 本地事件、会话、租约、内容引用 | 单二进制、低内存，跨平台 PTY 和后台服务安装简单 |
| 控制面 | Go 模块化单体、SQLite WAL | 身份、项目、Repository、目标工单、WorkspaceSpec、Case 记录、SuperBot 计划与规则 | 单机自托管足够，减少首版运维组件和常驻内存 |
| 中继网关 | Go、`coder/websocket` | 无持久状态 | 高并发长连接下内存和吞吐优于 Node，边界独立，可单独扩展 |
| 桌面端 | Wails 3 + React + TypeScript | 本地缓存与设备密钥 | 使用系统 WebView。Go 后端直接复用客户端 SDK、加密和重连逻辑，不需要 Electron 或 sidecar |
| 本地 Space 与设备身份 | `crypto/ed25519` 签名密钥、`Noise_XX` 通道、SQLite 授权目录 | 设备公钥、角色、授权范围、邀请、撤销版本、节点目录 | 设备私钥存本机安全存储。Space 可内嵌桌面或运行在常开主机，不引入账号服务 |
| 局域网发现 | `grandcat/zeroconf`（桌面 Go 后端）；移动端用平台 Bonjour/NSD 桥接，验证后采用 | 无持久真相，仅服务公告 | mDNS 只作候选端点提示，不承担授权。发现失败按 Tailscale → 局域网（mDNS、二维码/邀请、目录端点提示、缓存端点）→ 中继降级 |
| SSH 引导 | 桌面 Wails Go 后端、系统 OpenSSH、`ssh -G`、控制面单次票据 | 本机引导作业、节点公钥、安装清单 | 复用 Go 客户端与 Wails 进程，不引入额外服务或 SSH 库 |
| 移动端 | Expo + React Native + TypeScript | 本地缓存、推送 token、设备密钥 | 同时覆盖 iOS 和 Android，允许 development build 接入原生模块 |
| 部署 | Docker Compose 运行控制面和中继，daemon 使用平台单二进制和系统服务 | 数据目录挂载到宿主机 | 符合自托管要求，不引入首版不需要的微服务 |

控制面首版只运行一个实例。个人零配置模式由桌面端内嵌启动同一控制面二进制；需要长期在线时，把同一控制面部署到常开主机、NAS 或 Docker Compose，共用 SQLite schema、Space 模型和 API，不增加账号或认证模式。以后需要多实例时再把控制面存储迁移到 PostgreSQL，并给中继增加共享路由表。MVP 不引入 Redis、消息队列或服务网格。Go 和 Wails 桌面端共用 Noise 实现，React Native 客户端需要先验证互通；验证失败时只替换移动端加密模块，不改变领域模型。Wails 不满足桌面要求时先切 Wails v2，再考虑 Tauri。模型能力沿用各 Agent CLI，不新增模型网关、Provider SDK 或密钥存储。完整比较见 `docs/app/tech-stack.md`。

## 11. 架构验收门槛

进入 OpenSpec 规划和实现前，首个里程碑必须证明以下风险已经受控：

1. 一个真实受管适配器完成“启动、请求审批、另一台设备批准、继续执行、停止、恢复”。daemon 重启后不会重复执行旧命令。
2. 节点不开放入站端口，移动端经中继完成流式查看和审批。抓包只能看到密文和路由元数据。撤销设备后旧凭证失效。
3. 同一 monorepo 的多个目录根共享一个 worktree 和 lease，不同仓库分别创建 worktree 和 lease。daemon 在创建中途崩溃后不会把同一 worktree 分给新会话，脏改动保留。
4. 一条工单可以从目标、WorkspaceSpec、Attempt、会话执行、评审走到交付，并能追到多个仓库、worktree 和验收证据。
5. SuperBot 能从用户目标创建工单和 WorkspaceSpec，在确认后启动会话，跟踪进展并准备交付证据。超过权限、预算或停止条件时升级给用户。
6. 控制面只持有元数据、摘要和引用。关闭 SuperBot 自动调度后，用户仍可手工完成同一目标链路。
7. 从桌面选择已有 SSH 主机，可自动安装和登记 macOS/Linux 节点。关闭 SSH 后节点仍能经直连或中继工作。主机密钥变化时中止，重复票据被拒绝，桌面崩溃后重试不产生重复节点。
8. 零账号创建 Space，桌面生成一次性邀请/二维码；手机或其他电脑一次配对后能查看同一 Space 内所有已授权节点；创建者电脑关机不影响其他节点直连。mDNS 被阻断或 AP 隔离时，5 秒内按 Tailscale → 局域网（mDNS、二维码/邀请、目录端点提示、缓存端点）→ 中继降级并明确显示路径。
9. 撤销设备后在线节点立即拒绝新命令；离线节点重连后同步撤销，并按短期凭证/宽限期拒绝过期访问。模型账号、OAuth token 与 API Key 不出现在控制面数据库、中继、日志、错误消息、备份和移动端缓存；lemonade 不提供 Provider/API Key 设置或模型测试。
10. SuperBot 只从节点已装 Agent 及其用户已配置模型中调度；目标 Agent/模型不可用时可在同节点已配置组合内回退或暂停并给出下一步，人工建单、查看已有会话、确定性通知和审批仍可用。每个 MVP change 声明主流程操作步数、新概念数和异常一键下一步，并通过 §9 的门槛。
11. 控制面离线时，节点 daemon、已有 Agent 会话和已配对客户端直连已发现节点继续工作；新配对、撤销同步、新工单、SuperBot 调度、全局目录写以及新的中继授权/续期明确暂停，恢复后幂等补齐。
12. 桌面和移动端关键页面原型通过 §9 的界面风格验收：首屏可见目标、进展、风险和唯一下一步；失败状态给出恢复动作；颜色不单独传意；高风险确认明确后果；不出现控制面板式堆叠和 Provider/API Key 入口。

无限制自动接管、自动合并、生产部署、Windows SSH 自动安装、会话 fork、行级 diff 评审、抢单调度、容器沙箱、强制云账号/OIDC 和多租户 RBAC 放在后续版本。SuperBot 的委托执行在 v1.1 单独规划和验证。
