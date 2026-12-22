# lemonade 产品需求文档 v2.0

- 产品名称：lemonade（Agent Distributed Engine）
- 文档版本：v2.0（ADE 完整能力版）
- 更新日期：2026-12-22
- 状态：草案，待用户确认后进入 OpenSpec change
- 前序版本：v1.5（`lemonade.md`）。本版**完整替代** v1.5 的产品范围，保留其架构与安全边界
- 配套文档：`docs/app/competitor-research.md`、`docs/app/architecture.md`、`docs/app/roadmap.md`

## 0. 版本说明

v1.5 解决了“目标工单 + 多机互通 + SuperBot 监督 + SSH 首装 + 零账号”的产品骨架，但实现仍停在“Codex 一个可写、其余只读”的过渡形态。v2.0 补三块：

1. **ADE 完整能力**：多 Agent Driver、完整 transcript、运行中接管、工作区聚合与实时订阅、文件/Git/终端/浏览器工作台。对标 Paseo / Orca / Mira 的能力面，但以目标为中心组织。
2. **SuperBot（代号 lemon）真正能管理会话**：发现、获取、接管、派发、回收，都有明确的授权、租约和单写者约束，而不是“模型自己点按钮”。
3. **双模定时任务**：把“0 token 的确定性任务”和“花 token 的 LLM 任务”做成同一个 Schedule 的两种执行器，而不是两套系统。

### 0.1 本版相对 v1.5 的关键变更

| 项 | v1.5 | v2.0 |
|---|---|---|
| Agent 控制 | Codex 可写，Claude/OpenCode 只读 | 统一 Driver，能力按真实验证声明，逐项降级 |
| 会话读模型 | 全量扫描 + 截断 | 分页 transcript + 真实时间 + 工具配对 + 实时订阅 |
| 运行中会话 | 只能新开 | 显式 `takeover`，单写者栅栏，旧 epoch 失效 |
| SuperBot | 目标接收 + 确认执行 | 增加会话目录、会话租约、派发/接管/回收、会话消息 |
| 定时任务 | v1.2+ 远期，无规格 | 一等工作能力，双执行器，含 guard / 错过策略 / 运行记录 |
| 桌面 IA | 对话 / 会话 / 定时任务 / Agent / 诊断 5 入口 | 对话 / 工作区 / 定时任务 / 设置与诊断（Agent 与能力从上下文进入） |

## 1. 产品定位

**lemonade 是一套自托管、目标驱动的分布式 Agent 开发环境（ADE）。** 用户说目标，SuperBot 把目标变成工单，工单在任意已授权机器上启动、接管和替换 Agent 会话，最后带着证据交付；日常重复工作交给双模定时任务，能用脚本完成的绝不花 token。

三句话：

- **目标不会因为会话结束而消失。** 会话是耗材，工单是容器。
- **机器是你的，模型也是你的。** 零账号、BYOK（只读沿用本机 Agent 配置）、局域网/Tailscale/中继自选。
- **SuperBot 是负责人，不是聊天框。** 它观察、拆解、派发、接管、升级、交付，每一步有授权和审计。

### 1.1 与竞品的取舍

| 维度 | Paseo | Orca | Mira | T3 Code | lemonade |
|---|---|---|---|---|---|
| 第一公民 | workspace | worktree | session | thread + workspace | **Ticket（目标）** |
| 强项 | 多端一致、daemon 轻、schedule/heartbeat 清晰 | ADE 工作台完整、precheck 工程细节扎实 | 协作、Bot 分派、review inbox、会话消息边界 | worktree 可见性、多仓库 worktree、checkpoint、清理策略 | 目标闭环 + bot 体系 + 双模定时 + 监督者 |
| 已知弱点 | 功能膨胀、上手门槛 | 会话一多失去总览 | 闭源、需账号、审批疲劳 | 生态较新，需靠“少而准”取胜 |

**不做**：不做模型托管、不做公有云多租户、不做无授权自治、不做装饰性控制面板。

## 2. 用户与场景

### 2.1 目标用户

- 独立开发者 / 小团队全栈
- 同时使用 2 个以上 coding agent 的重度用户
- 有 2 台以上机器（笔记本 + 常开主机 / 云主机 / NAS）的人
- 在意数据留在自己机器、不愿把代码交给第三方云的团队

### 2.2 核心 Jobs

| Job | 用户原话 | lemonade 的回应 |
|---|---|---|
| J1 说目标 | “把结算模块升到新接口，补测试” | SuperBot 出工单草案 + 完成标准 + 工作区 |
| J2 同时跑多个方案 | “这个功能给我跑三个思路” | 同工单多 Attempt，多 worktree 并行，对比后保留 |
| J3 人不在电脑前 | “手机看下卡在哪，批准继续” | 移动端收件箱 + 审批 + 接管 |
| J4 接手一个已经在跑的会话 | “这个 Claude 会话跑了一半，让我接管” | `takeover`：旧实例栅栏、新 incarnation、上下文连续 |
| J5 日常重复工作 | “每周一自动清 worktree、跑一遍测试” | 0-token 定时任务，不花 token |
| J6 需要判断的重复工作 | “每天早上 triage issue 并总结” | LLM 定时任务，起 agent 会话 |
| J7 换机器 | “新 Mac 接进来” | SSH 一键首装，之后走直连/中继 |

## 3. 产品原则

1. **目标优先**：首屏永远是目标、进展、风险、唯一下一步；会话列表是二级。
2. **一个状态一个所有者**：会话与进程归节点，工单与交付归控制面，视图缓存归客户端。任何跨层写入都变成签名命令。
3. **能力按验证声明**：不按 Agent 名字推断能力；没验证的能力不显示、不假装可用。
4. **能不用模型就不用**：确定性任务用 0-token 执行器；需要判断才起 agent。
5. **只在必要时打断**：不可逆、权限升级、预算/期限、范围变化、高风险动作。
6. **技术细节折叠**：协议、租约、worktree、内部 ID、原始错误码不进主界面。
7. **失败给下一步**：每个失败态必须有一个可执行动作。
8. **跨端同词**：桌面与手机共用术语与状态定义。

## 4. 概念模型

### 4.1 对象

| 对象 | 含义 | 所有者 |
|---|---|---|
| Space | 自托管信任域，零账号，设备密钥 + 一次性邀请 | 控制面 |
| Node | 运行 `lemonade-daemon` 的机器 | 控制面目录 + 节点自身 |
| Agent | 本机已安装的 coding agent CLI（Claude Code / Codex / OpenCode / ACP / PTY） | 节点 |
| Driver | 与 Agent 通信的适配层，声明能力集 | 节点 |
| Bot | 控制面中的分析/监督代理身份：默认 `lemon`，可自定义；每个 bot 绑定 Agent、模型、权限和可读会话范围 | 控制面 |
| Workspace | 用户可见的工作目录集合，可绑定一个或多个仓库根 | 控制面声明，节点解析 |
| WorktreeLease | 一个 worktree 的唯一写租约 | 节点 |
| Session | 稳定的会话工作流标识 | 节点 |
| SessionIncarnation | 一次真实进程运行，带 epoch | 节点 |
| SessionLease | SuperBot / 客户端对会话的读或写占用 | 节点 |
| Ticket | 目标容器：目标、完成标准、里程碑、约束 | 控制面 |
| Attempt | 工单的一次执行尝试，绑定工作区 + 主会话 | 控制面 |
| Delivery | 交付候选：diff、测试、风险、验收结果 | 控制面 |
| Schedule | 定时任务定义，含触发器和执行器 | 控制面（用户或 SuperBot） |
| Run | Schedule 的一次执行记录 | 控制面 + 节点 |
| Decision | 需要人做的唯一决定（审批、范围变化、高风险） | 控制面 |

### 4.2 状态所有权（不变量）

- 同一原生会话同一时刻只有一个 `active` incarnation 可写。
- `SessionLease(mode=write)` 全局唯一；`read` 可多个。
- 会话与工作区分离：`Session` 与 `Workspace` 不是父子所有权关系。会话创建时有 `requested_workspace_ref`（用户选定的工作区），节点解析执行后会给出 `execution_workspace_ref`（实际执行的工作区 / worktree）。两者可以不同（例如选定主 checkout 但被隔离到 worktree、或执行中重绑定），界面必须同时列出并标明差异，不静默改写。因此既要有“所有会话”视图，也要在工作区视图下按工作区挂列会话。
- 会话工作区绑定与漂移栅栏：节点另维护 `workspace_binding{status, generation, lease_epoch, control_epoch, last_confirmed_at, drift_reasons}`，状态为 `bound`（含「与选定一致」「已隔离（正常）」）、`stale`（需要重新确认，只读）、`rebind`（显式重绑中）。`workspace.verify` 只读复核，`session.rebind_workspace` / `session.fork` 必须显式确认；stale 会话的发送、审批、接管、SuperBot 下发在 Driver 调用前被拒，不自动迁移、不静默改写、不把漂移当作执行器回退；位置不可信会话不挂入任何执行位置分组。内部版本与脱敏位置摘要只放折叠诊断，主界面不出现原生绝对路径、worktree、租约等内部词。
- 工单状态只能由控制面根据证据推进；会话“跑完”不等于“工单完成”。
- Schedule 的 `next_run_at` 由控制面计算并持久化；节点只负责到点执行。
- 0-token 任务的输出是 `RunArtifact`，不会自动变成对话消息；要进对话必须显式 handoff。

### 4.3 工单与会话的关系

```
Ticket ──1:N── Attempt ──1:N── Session ──1:N── SessionIncarnation
   │                │
   └── WorkspaceSpec └── Delivery（diff/测试/风险/验收）
```

- 会话失败、被替换、被接管，都不改变 Ticket。
- 一个 Attempt 可以有主会话 + 子会话（并行子任务）。
- 子会话通过显式 `SessionLink` 才能互相读消息。

## 5. ADE 完整能力

### 5.1 Agent Driver 与能力协商

- **统一 Driver 端口**：`Probe`、`ListSessions`、`ReadHistory`、`Watch`、`Start`、`Resume`、`Send`、`ResolveApproval`、`Interrupt`、`Pause`、`Stop`、`SetModel`、`SetPermissionMode`、`Takeover`、`Fork`。
- **有效能力 = Driver 声明 ∩ 运行时探测 ∩ 会话协商**。三者缺一不声明。
- **控制模式**：`managed`（可写可控）、`bridge`（官方桥，部分能力）、`read_only`（只读观察）、`pty_degraded`（仅终端流）。
- **不按名字推断**：不允许“看到 claude 就假设能暂停”。
- **降级诚实**：握手失败、协议不兼容、未登录、无模型时，如实显示“只读 / 终端模式 / 不可用”，并给下一步。

能力字符串（沿用并扩展 change 13）：

`history.discover`、`transcript.read`、`session.start`、`session.send_prompt`、`stream.live`、`approval.intercept`、`session.interrupt`、`session.pause`、`session.resume`、`session.stop`、`session.restore`、`session.takeover`、`session.model.select`、`session.permission.select`、`fork`、`checkpoint`、`probe`

### 5.2 工作区与 worktree

- Workspace 可绑定多个仓库根；同一仓库的多个目录共享一个 worktree 和一个写租约；不同仓库各自 worktree。
- 隔离方式：`project`（直接用现有目录）或 `worktree`（新分支新目录）。
- 每个 Attempt 使用独立 worktree；主 checkout 保持干净。
- 创建/删除幂等；脏工作区不自动清理；删除前必须确认。
- 支持 `.worktreeinclude` 复制被忽略的本地文件，和一次性 setup 脚本（依赖安装、端口分配）。

### 5.3 会话生命周期

状态：`created` → `running` ↔ `waiting_input` / `waiting_approval` → `paused` → `exited` / `failed`。

| 动作 | 语义 | 约束 |
|---|---|---|
| 启动 | 为 Attempt 起新会话 | 需要节点可用 Agent + 模型标签 |
| 发送 | 向会话追加 prompt | 运行中是否可插入由 Driver 声明 |
| 流式 | 实时推送 transcript 增量 | 游标可恢复，断线补发 |
| 审批 | 拦截工具调用，等人决定 | 只来自实时回调，不读 CLI 私有存储 |
| 打断 | 停止当前 turn | 保留会话 |
| 暂停 / 恢复 | 挂起与继续 | 仅 Driver 声明时可用 |
| 停止 | 结束会话 | 不删除 transcript |
| 接管 | 把运行中的会话变为本节点受管实例 | 单写者栅栏、epoch 递增、旧命令失效 |
| 分支 | 从某 turn 复制出新会话 | 仅 Driver 声明 fork |
| 回滚 | 回到某 turn 重跑 | 不覆盖原会话 |
| 队列 | 会话级 prompt 队列 | 可插队、可撤回 |

### 5.4 Transcript 读模型

- 条目类型：用户消息、助手消息、思考、工具调用、工具结果、审批请求、审批结果、子代理开始/更新/结束、文件 diff、usage、状态、错误、终端输出、系统通知。
- 每条带：稳定 `entry_id`、节点单调 `seq`、真实 `occurred_at`（源时间，缺失标 unknown）、`source`（human / agent / injected_prompt / system / tool）。
- **最新优先分页**：首屏取最新一页，向上加载更早；`limit` 默认 50，最大 200；单页字节有界。
- **注入 prompt 隔离**：不成为标题，不混进用户消息；折叠显示。
- **工具配对**：调用与结果按原生 ID 配对；无法归因的输出标 aggregate，不伪造层级。
- **大输出**：只放预览 + 引用，正文按需取。
- **游标**：`generation + anchor`，源被重写时返回 reset，客户端清页重载。
- **实时**：快照 + 增量；慢订阅者有界队列，必要时 reset，不阻塞写入。

### 5.5 多机与实时读模型

- 节点提供签名流式订阅：会话摘要、transcript、工作区失效。
- 桌面与移动经直连 / 中继订阅；控制面提供目标 / 工单 / SuperBot 订阅。
- 首屏 `/api/workbench` 只返回当前工作区分页摘要 + 待审批摘要 + 执行器状态，不遍历所有节点所有会话。
- 工作区聚合：以用户可见项目为键，合并控制面声明与节点上报；同节点同原生会话去重；离线节点保留上次摘要并标 stale。
- 性能门：200 会话 × 500 事件夹具，首屏 p95 ≤ 500ms、响应 ≤ 512 KiB、可交互 ≤ 2s，且不随总事件数线性增长。

### 5.6 桌面 ADE 工作台

- **文件**：树 + 编辑（轻量），大文件只读预览。
- **Git**：分支切换、stage/unstage、diff、commit、push、PR 草稿。
- **Diff**：行级批注，可把一批意见发回会话。
- **终端**：按 worktree 分 tab，与 agent 终端同屏。
- **浏览器**：每 worktree 一个预览 tab；可选 Design Mode 点选元素复制 selector/样式。
- **分屏**：agent / 终端 / 浏览器 / diff 任意组合，布局按工作区保存。
- **用量**：只读展示本机 Agent 的限额与重置时间（来自 Agent 自身），不做账号切换、不存凭据。
- **跳转**：一个快捷键跨仓库、跨主机跳到任意工作区 / tab。

### 5.7 BYOK 边界（不变）

- 模型 Provider、账号、OAuth、API Key 由本机 Agent CLI 管理。
- lemonade 不读取、不复制、不保存、不测试、不同步凭据；不提供 Provider 设置页。
- 节点只上报：已安装 Agent、可用性、能力、已配置模型标签。
- SuperBot 只从节点当前上报的“Agent + 模型”组合中选择；不可用时暂停并给下一步。

## 6. SuperBot（lemon）

### 6.1 角色

SuperBot 是控制面中的**项目负责人**，不是编码 Agent，也不是另一个模型运行时。

- 上游：用户目标、授权范围、预算、期限。
- 下游：Ticket、Attempt、Session、Schedule、Delivery。
- 它自己不做代码，只做：理解目标、拆解、选择执行器、观察、干预、升级、交付。

### 6.2 权限模型

| 级别 | 能做什么 |
|---|---|
| 建议 | 出工单草案、计划、建议动作，等人确认 |
| 确认执行 | 可建单、起会话、发 prompt、重试；外部可见或写入前确认 |
| 委托执行 | 在授权仓库 / 节点 / 预算 / 期限内自主调度，不需逐步确认 |
| 交付确认 | 自动整理证据；合并、部署、删数据、最终交付仍需人确认 |

所有动作记 `actor=superbot`、授权依据、预算消耗、输入、结果、失败原因。

### 6.3 会话管理：发现 → 获取 → 接管 → 派发 → 回收

这是本版的核心新增。SuperBot 对会话的操作必须是**显式、可授权、可撤销**的。

#### 6.3.1 发现（discover）

- 跨已授权节点列出会话：受管 / 只读观察 / 终端模式。
- 返回摘要：所属工作区、Agent、模型标签、状态、最后活动时间、是否可接管。
- 不返回：完整 transcript 正文、路径、内部 ID、凭据。
- 默认按工作区聚合；支持按目标、状态、Agent 过滤。

#### 6.3.2 获取（acquire）

- `session.acquire(mode=read|write, ttl)` 返回 `SessionLease`。
- `read`：可读 transcript、订阅事件；不改变会话状态。
- `write`：独占；同一会话同一时刻只能有一个写租约。
- 租约带过期时间，SuperBot 崩溃或超时自动释放。
- 获取前必须通过：Space 授权、节点范围、角色、撤销版本、会话归属校验。

#### 6.3.3 接管（takeover）

用于“这个会话已经在跑，但我要 lemonade 接管它”。

前置条件（全部满足才执行）：

1. Driver 声明 `session.takeover`；
2. 能证明单写者：官方 attach/handoff，或该进程本来就是节点拥有的实例；
3. 工作区可用：复用原工作区需用户确认，或节点分配隔离工作区；
4. 没有其他人正持有写租约。

流程：

1. 预检，不改状态；
2. 获取写租约 + 工作区租约，epoch 递增，写 `takeover.accepted`；
3. 旧实例按官方语义停止/交接，等待终态；不杀非本节点拥有的进程；
4. 以官方 resume/load 在新 `SessionIncarnation` 加载同一原生会话；
5. 提交新 incarnation，推送快照，旧 epoch 的命令与审批全部失效。

失败时：清理临时进程/连接，不产生 active 新实例；返回稳定原因 + 唯一下一步（等待 / 只读 / 在本机 CLI 处理 / 换工作区）。

#### 6.3.4 派发（dispatch）

- 为工单创建子会话：选择节点、Agent、模型、工作区、权限模式。
- 子会话必须携带 `parent_ticket_id` / `attempt_id`，不能成为孤儿。
- 默认不静默换 Agent/模型；只有目标策略显式给出候选集和最大重试次数才自动回退，并留审计。

#### 6.3.5 回收（reclaim）

- 停止、暂停、归档会话；释放租约与 worktree。
- 归档前必须确认没有未保存的交付证据；有则先收集。

#### 6.3.6 会话消息（仅 bot 可读其他会话）

**权限边界**：普通编码会话默认隔离，不能读取其他会话，也不能向其他会话发消息。**只有 bot 身份**可以读取其他会话的 transcript 与 diff 做分析，或在授权下向其他会话发消息。这条边界在节点侧强制，不靠前端隐藏。

- 只有显式 `SessionLink` 或 bot 派发的父子关系才能互发消息；bot 读取其他会话需要会话归属在授权范围内。
- 消息必须显示来源会话，不能伪装成用户输入；bot 引用其他会话时必须带出处，不能把别处结论当成当前会话事实。
- 投递语义：空闲立即起 turn；支持中途输入的 Agent 在下一步读；否则挂起到 turn 边界（默认 5 分钟）后过期并通知。
- 防循环：突发上限 30 条，之后每 2 秒 1 条；相同内容 30 秒去重；中继链最多 24 跳；5 分钟内互相 12 条触发 ping-pong breaker。
- 全部本地记录，可审计，不上传。

### 6.4 目标 → 工单 → 执行

1. 用户说目标（文字 / 语音 / 移动端）。
2. SuperBot 识别项目、仓库、目录、已有工单，必要时提问。
3. 生成 Ticket 草案：目标、完成标准、里程碑、WorkspaceSpec、约束、预算、停止条件、自主级别。
4. 用户确认（或按策略自动确认）。
5. 为每个里程碑创建 Attempt，选择执行器（节点 + Agent + 模型 + Driver），下发并等节点权威确认。
6. 观察事件，判断继续 / 等待 / 重试 / 换 Agent / 调整工作区 / 重新拆解。
7. 核对完成标准，收集证据，生成 Delivery，请求验收。
8. 验收通过归档；拒绝则把原因写回工单，创建新 Attempt。

### 6.5 监督循环与升级

- 主动订阅工单、Attempt、Session、审批、节点、Schedule 事件，不依赖用户 @。
- 维护每张工单的 Case 记录：沟通、决定、拆解、证据、风险、复盘。
- 触发升级：节点离线、会话无输出、连续失败、预算接近上限、目录冲突、重复工作、范围变化、高风险动作。
- 禁止无上限重试和静默失败；超过停止条件进 `waiting_human`。
- 每次升级只给**一个**待决决定和推荐动作，不给通知流。

### 6.6 交付与验收

- 逐项核对完成标准，不采信 Agent 口头“已完成”。
- 汇总：提交、diff、测试、评审、未解决风险、遗留项、复现步骤。
- 交付包形式：PR、补丁、文件集、报告、部署结果。
- 验收界面回答三件事：做了什么、证据是什么、还缺什么。
- 拒绝原因转为新上下文，不假装完成。

## 6.7 Bot 体系：默认 lemon 与自定义 bot

SuperBot 在界面上表现为 **bot**。bot 是控制面身份，不是某个固定模型；一个 bot 的一次对话是一个 bot 会话。

### 6.7.1 默认 bot 与自定义 bot

| 类型 | 说明 |
|---|---|
| 默认 bot `lemon` | 首次启动即存在，不可删除，可改名。跟随全部已授权工单，负责目标拆解、跟进、交付和定时任务管理 |
| 自定义 bot | 用户按用途创建，如「代码评审」「文档校对」「夜间巡检」。可指定关注的工单/仓库、Agent、模型、权限模式和触发方式 |

Bot 对象字段：`bot_id`、`name`、`kind`（`default` / `custom`）、`agent`、`model_id`、`reasoning_effort`、`skills`（技能列表）、`workspaces`（授权/跟随工作区）、`permission_mode`（只读 / 建议 / 确认执行 / 委托执行）、`followed_tickets`、`read_session_scope`、`agent_selectable`（是否允许在每个会话临时改 Agent/模型）、`enabled`。

Bot 详情属于聊天窗：右侧上下文面板在 bot 会话下展示该 bot 的 Agent、模型 ID、推理强度、技能、工作区与跨会话读取权限；在普通会话下展示该会话所属的选定工作区与实际执行工作区。

### 6.7.2 Bot 会话的 Agent 与模型选择

- 每个 bot 可以有默认 Agent + 模型；bot 会话开始时可临时选择节点上已上报的可用 Agent 与模型组合（≤2 步）。
- 选择只来自节点当前探测结果；不指定未安装的 Agent 或未配置的模型；不可用时暂停并给下一步。
- 会话中途切换 Agent / 模型按 Driver 能力声明；不支持则提示开启新会话，不伪造切换。
- 界面不提供 Provider 或 API Key 入口。

### 6.7.3 只有 bot 能读取其他会话

- 普通编码会话只能读自己所属工作区的文件与 transcript；**不能**读取别的会话。
- bot 会话可在授权范围内读取其他会话的 transcript、diff、事件与产物，用于跨会话分析、冲突定位、复盘和工单跟进。
- 读取时带 `actor=bot` 与来源标注；引用其他会话的片段必须显示会话来源。
- 节点侧校验 bot 身份与 `read_session_scope`；前端不靠隐藏按钮来维持这条规则。

### 6.7.4 工单跟进

- 工单页/跟随列表展示：目标、完成标准、里程碑、当前 Attempt、关联 worktree、关联会话、待决定、风险、交付证据。
- `lemon` 默认跟随所有授权工单；自定义 bot 可只跟随指定工单或仓库。
- 跟进动作：补充约束、调整完成标准、新建 Attempt、暂停/恢复、请求验收、拒绝后重开。
- 跟进记录写入工单 Case，不留在单个 bot 聊天里。

## 7. 定时任务（双模）

### 7.1 为什么必须区分

竞品的定时任务默认等于“到点起一个 agent”，每次花 token、每次要模型判断、每次可能改代码。但大量周期性工作是确定性的：拉依赖、跑测试、清 worktree、健康检查、生成快照、同步镜像、发 webhook。这些用脚本 0 token 就能完成，而且更可预测、更安全。

因此 lemonade 的 Schedule 有**两种执行器**，共享同一套触发器、运行记录、通知和权限：

| | 0-token 任务 | LLM 任务 |
|---|---|---|
| 执行器 | `deterministic` | `agentic` |
| 花 token | 否 | 是 |
| 跑什么 | 命令 / 脚本 / HTTP 调用 | Agent 会话 + prompt |
| 输出 | stdout / 退出码 / 产物文件 | transcript / diff / 交付证据 |
| 可预测性 | 高 | 中 |
| 典型用途 | 清理、测试、备份、健康检查、快照、precheck | triage、总结、依赖升级、修 flaky test、PR review |
| 权限 | 命令白名单 + 工作目录 | 节点 + Agent + 模型 + 权限模式 + 预算 |

**硬规则**：0-token 任务不得在运行时隐式升级为 LLM 任务。需要判断时，只能显式发出事件或 handoff 给一个 LLM 任务。

### 7.2 统一 Schedule 模型

```
Schedule
├─ id, name, enabled, owner (user | superbot)
├─ trigger
│   ├─ type: cron | once | event | manual
│   ├─ expr / at / event_filter
│   ├─ timezone (IANA)
│   └─ next_run_at (UTC 瞬时，控制面计算)
├─ target
│   ├─ node_ref
│   ├─ workspace_ref（repo + root，可选）
│   └─ isolation: project | worktree
├─ executor
│   ├─ kind: deterministic | agentic
│   ├─ deterministic: { command | script_ref, shell, env_refs, timeout, allowed_exit_codes, artifact_paths }
│   └─ agentic: { agent, model_label, prompt, session_policy, permission_mode, budget, max_turns }
├─ guard
│   ├─ precheck_ref（必须是一个 deterministic 任务）
│   ├─ skip_if_unchanged
│   └─ concurrency: skip | queue | parallel
├─ policy
│   ├─ missed_run: skip | grace | catch_up（grace 默认 30 分钟）
│   ├─ max_runs
│   ├─ retry: { max, backoff }
│   └─ notify: { on_failure, on_success, channel }
└─ outputs
    ├─ run_history
    ├─ artifacts
    └─ linked_ticket（可选）
```

### 7.3 0-token 任务（确定性执行器）

**定义**：不调用任何模型、不启动 Agent 进程、不产生 token 消费的任务。

能力：

- 执行命令或脚本（bash / zsh / 指定解释器），在节点的工作目录或指定 worktree 中运行。
- 环境变量来自节点已配置的引用，不在控制面保存秘密。
- 超时、退出码白名单、输出大小上限。
- 产物：stdout/stderr、退出码、指定路径的文件、结构化 JSON 摘要。
- 结果写 `Run`，可选通知，可选触发下一个任务（显式边）。
- 可以作为 LLM 任务的 `precheck`：退出码 0 才继续，否则 `skipped_precheck`。
- 可以带 `skip_if_unchanged`：比较仓库 HEAD / 文件指纹，无变化直接跳过。

安全边界：

- 命令必须来自白名单或用户显式确认的脚本；不接受来自模型生成的任意命令直接执行。
- 默认不联网；需要联网时在任务上显式声明。
- 默认不写仓库外路径；写操作限制在 workspace 内。
- 高风险命令（`rm -rf`、`git push --force`、部署）需要二次确认或策略授权。
- 审计记录：谁创建、谁触发、在哪个节点、退出码、耗时、产物哈希。

示例：

| 任务 | 触发 | 做什么 |
|---|---|---|
| 每日测试 | 工作日 09:00 | `go test ./...`，失败才通知 |
| worktree 清理 | 每周日 02:00 | 删除已归档且 7 天无活动的 worktree |
| 依赖快照 | 每天 06:00 | 生成 lockfile 差异报告 |
| 健康检查 | 每 5 分钟 | 探测节点与控制面，异常告警 |
| PR precheck | 每小时 | `gh pr list`，有 PR 才允许下游 LLM review |
| 备份 | 每天 03:00 | 打包 Space 元数据到本地路径 |

### 7.4 LLM 任务（Agent 执行器）

**定义**：到点启动或继续一个 Agent 会话，消耗该 Agent 的模型额度。

会话策略（对应 Paseo 的 schedule/heartbeat 区分）：

| 策略 | 行为 | 适用 |
|---|---|---|
| `fresh` | 每次新建会话，跑完归档 | 每日 triage、独立检查 |
| `reuse` | 复用该 Schedule 自己的会话，续跑 | 持续跟踪同一件事 |
| `heartbeat` | 向一个**已有指定会话**周期发 prompt | 让正在跑的长任务自我唤醒继续 |

其他约束：

- 必须指定 Agent + 模型标签 + 权限模式；模型不可用时暂停并给下一步。
- 预算：最大 turn 数、最大运行时长、最大 token（若 Agent 上报）。
- 默认每次运行创建独立 worktree（除非显式 `project`）。
- 运行结束默认归档工作区并清理 worktree；可关。
- 失败重试有上限；连续失败 3 次进 Needs attention。
- 结果进 Run 记录；需要人看的才进收件箱。

### 7.5 触发器

- `cron`：5 字段，IANA 时区；`next_run_at` 存 UTC 瞬时，跨夏令时保持本地时间。
- `once`：指定日期时间。
- `event`：节点/控制面事件（PR 打开、check 失败、webhook、文件变化、另一个 Run 完成）。
- `manual`：仅手动运行。

`--every` 类快捷写法编译成 cron，不存滚动间隔。

### 7.6 错过、并发与失败

| 场景 | 默认 | 可配 |
|---|---|---|
| 机器关机错过 | `skip`，记 `missed` | `grace`（宽限 N 分钟内补跑）、`catch_up`（只补最后一次） |
| 上一次还在跑 | `skip`，记 `overlap_skipped` | `queue`、`parallel`（需显式） |
| precheck 失败 | 跳过，记 `skipped_precheck` | — |
| 运行失败 | 按 retry 重试，超限进 Needs attention | 通知渠道 |
| 命令超时 | 终止进程树，记 `timeout` | 超时值 |

### 7.7 运行记录

每次 Run 记录：

- `run_id`、`schedule_id`、触发方式、计划时间、实际开始/结束、节点
- 执行器类型、命令或会话引用、Agent/模型标签
- 退出码 / 会话终态、耗时、token 用量（若可上报）
- 产物引用、日志摘要、失败原因、下一步
- 是否通知、是否进收件箱

界面要求：一眼能看出这是 0-token 还是 LLM 任务，不靠颜色，靠文字标签 + 图标 + 执行器说明。

### 7.8 与 SuperBot 的关系

- SuperBot 可以创建、修改、暂停、删除 Schedule，但必须带授权与审计。
- SuperBot 创建 LLM 任务时，等价于创建一个“周期性目标”，必须绑定 Ticket 或明确的轻量任务说明。
- SuperBot 创建 0-token 任务时，命令必须来自白名单或用户确认，不能由模型自由生成后直接执行。
- SuperBot 可以在工单监督中使用 Schedule：例如“每小时检查一次 CI，失败就起修复会话”，其中检查是 0-token，修复是 LLM。

### 7.9 不做

- 不做无后端的假定时任务入口；未接入时导航不出现。
- 不做云端托管调度（v2.0 只做本机 / 自托管控制面）。
- 不做“模型自动决定要不要花钱”的隐式升级。

## 8. 信息架构与核心流程（桌面）

### 8.1 一级导航（5 项，纯白清爽版）

1. **对话**：bot 会话与选定会话的主线；顶部显示 Agent、模型 ID、推理强度；bot 身份下显示可读其他会话权限。
2. **会话**：所有 Session 的列表（不只一个），每行显示选定工作区与实际执行工作区、位置三态（与选定一致 / 已隔离（正常） / 需要重新确认）、Agent/模型、状态；点行进入会话聊天窗。
3. **工作区**：按仓库与有效执行位置组织，每个工作区下列出其关联会话（含选定该工作区但实际在别处执行的会话）；位置不可信的会话单独列为只读，不挂入任何执行位置；编码会话必显分支、base ref、diff。
4. **工单**：目标、完成标准、里程碑、关联 worktree/会话、跟进记录、交付证据。
5. **定时任务**：双模列表与运行记录。

右侧上下文面板随聊天窗切换：bot 会话显示 bot 的 Agent、模型 ID、推理强度、技能、工作区与跨会话读取范围；普通会话显示该会话属于哪个工作区（选定 vs 实际执行）、位置状态与最后确认时间、执行位置（仓库/分支/base/diff）、接管前提与待处理。位置不可信时写操作暂停，只给「重新确认位置 / 另开新会话」显式下一步；内部版本与脱敏位置摘要收在折叠诊断。设置与诊断收在左下角，不作为主导航噪音。

### 8.2 流程 A：说目标到交付

1. 对话页说目标 → SuperBot 出草案（目标、完成标准、里程碑、工作区、预算）。
2. 确认 → 创建 Ticket，选执行器，起 Attempt。
3. 工作区页看到会话、diff、测试；对话页看到进展与风险。
4. 需要决定 → 收件箱一条，给推荐动作。
5. 核对证据 → 交付验收。

### 8.3 流程 B：接管一个运行中的会话

1. 工作区页发现一个 `可接管` 会话（例如本机终端里跑的 Claude）。
2. 点“接管” → 高风险确认：影响（旧实例将停止）、后果（当前 turn 可能中断）、撤销性（可回退到只读）。
3. 节点预检 → 获取写租约 → epoch 递增 → 旧实例交接 → 新 incarnation。
4. 界面显示“已接管”，旧终端命令失效；transcript 连续。
5. 失败 → 明确原因 + 下一步（等待 / 只读 / 在本机 CLI 继续）。

### 8.4 流程 C：创建 0-token 定时任务

1. 定时任务页 → 新建。
2. 选“脚本任务”（0 token）。
3. 选节点、工作目录、命令或脚本、超时、退出码。
4. 选触发（cron / once / event）、时区、错过策略、并发策略。
5. 预览“下次运行时间”和“将执行什么”。
6. 保存 → 可 Run now 验证。

### 8.5 流程 D：创建 LLM 定时任务

1. 定时任务页 → 新建 → “Agent 任务”。
2. 选节点、Agent、模型、权限模式。
3. 写 prompt；选会话策略（fresh / reuse / heartbeat）。
4. 可选 precheck（引用一个 0-token 任务）。
5. 选触发、预算、重试、通知。
6. 保存 → Run now 验证（Run now 默认绕过 precheck，需提示）。

### 8.6 流程 E：添加机器

1. 设置 → 添加机器 → 从 SSH 安装。
2. 选 `~/.ssh/config` 别名或输入 `user@host[:port]`。
3. 看安装计划（系统、架构、目录、服务、是否 sudo、回滚）。
4. 验签制品 → 安装 → 节点登记 → 真实健康检查。
5. 关闭 SSH；节点走直连或中继。

### 8.7 流程 F：手机审批

1. 会话进入 `waiting_approval`。
2. SuperBot 判断能否按策略处理；不能则推手机。
3. 手机看到：哪个会话、要批准什么、影响、推荐动作。
4. 批准 / 拒绝 / 补充 → 签名命令下发 → 节点确认后才显示“已批准”。

## 9. 界面设计规范

沿用 v1.5 §6.14，并补充：

1. **双模可辨识**：定时任务列表必须用文字 + 图标标明“脚本（0 token）”或“Agent（消耗额度）”，不能只靠颜色。
2. **单执行器 chip**：对话页只允许一个执行器 chip，展示 Agent + 模型 + 机器 + 状态；点击打开单选面板（≤2 步）。
3. **无死入口**：每个可交互元素必须绑定真实命令或导航；未实现的能力不出现在导航，深层链接显示“未接入 + 返回”。
4. **状态完整**：加载 / 空 / 离线 / 进行中 / 成功 / 失败 / 过期 / 不支持，统一组件与文案。
5. **高风险确认**：说明影响、后果、撤销性；默认焦点在取消；Escape 取消。
6. **禁用词**：主界面不出现 Provider、API Key、密钥、协议、租约、worktree、内部 ID、绝对路径、原始错误码。
7. **可访问**：键盘可完成主流程；状态有文字与 ARIA；尊重减少动效。
8. **桌面基准**：1440×980 与 1280×800 无横向溢出；首屏核心动作可见。

## 10. 非功能需求

| 项 | 要求 |
|---|---|
| 实时性 | 会话输出端到端 p95 < 2s |
| 首屏 | `/api/workbench` p95 ≤ 500ms，响应 ≤ 512 KiB，可交互 ≤ 2s |
| 离线 | 节点本地会话继续；客户端缓存标 stale；控制面写入暂停并在恢复后幂等补齐 |
| 规模 | 单 Space 支持 50 节点、500 会话、10 万事件不退化 |
| 定时精度 | cron 触发误差 < 60s；时区正确；跨夏令时不漂移 |
| 安全 | 命令白名单、签名命令、租约、审计；秘密不入日志 |
| 审计 | 建单、派发、接管、审批、Schedule 创建/修改/运行、交付全部可追溯 |
| 兼容 | macOS / Linux / Windows 桌面；iOS / Android 移动 |
| 数据边界 | 会话正文留在节点；模型凭据留在原 CLI |

## 11. 数据模型与 API 草案

### 11.1 新增/变更表

| 表 | 关键字段 |
|---|---|
| `schedules` | id, space_id, owner, name, enabled, trigger_json, target_json, executor_kind, executor_json, guard_json, policy_json |
| `schedule_runs` | id, schedule_id, trigger_kind, planned_at, started_at, ended_at, node_id, status, exit_code, session_id, artifact_refs, error_code |
| `session_leases` | id, session_id, holder_actor, mode, expires_at, epoch |
| `session_links` | id, from_session, to_session, created_by, scope, expires_at |
| `session_messages` | id, link_id, from_session, to_session, body_ref, delivered_at, status |
| `executor_selections` | id, ticket_id, attempt_id, node_ref, agent, driver_id, model_label, selection_version, confirmed_at |
| `decisions` | id, ticket_id, kind, summary, impact, recommended_action, status, decided_by |

### 11.2 读接口

```
GET  /v1/workbench?cursor=&limit=
GET  /v1/workspaces
GET  /v1/sessions?workspace=&status=&cursor=
GET  /v1/sessions/{id}
GET  /v1/sessions/{id}/transcript?direction=older|newer&cursor=&limit=
GET  /v1/schedules?kind=deterministic|agentic
GET  /v1/schedules/{id}/runs?cursor=
GET  /v1/decisions?status=pending
GET  /v1/superbot/goals
```

### 11.3 写接口（签名命令）

```
POST /v1/sessions/{id}/commands   # start|send|interrupt|pause|resume|stop|takeover|set_model|set_permission
POST /v1/sessions/{id}/leases     # acquire|release
POST /v1/schedules                # create
PATCH /v1/schedules/{id}
POST /v1/schedules/{id}/run       # run now
POST /v1/schedules/{id}/pause
POST /v1/decisions/{id}/resolve
POST /v1/superbot/goals
POST /v1/tickets/{id}/deliveries/{id}/accept|reject
```

所有写命令带：幂等键、前置条件（epoch / state / capability）、签名、审计 actor。

## 12. 里程碑与范围

### v2.0（本 PRD 目标）

- ADE：Driver 矩阵、transcript 分页、实时订阅、运行中接管、工作区聚合与漂移栅栏、桌面方案 A 5 入口 + 工作区详情。
- SuperBot：会话发现/获取/接管/派发/回收、会话消息（显式连接 + 防循环）、执行器选择下发、唯一 pending 决定。
- 定时任务：统一 Schedule、0-token 执行器、LLM 执行器（fresh/reuse/heartbeat）、precheck、错过/并发/失败策略、运行记录。
- 双模任务在桌面可见、可创建、可 Run now。

### v2.1

- 文件/Git/终端/浏览器完整工作台；行级 diff 批注；Design Mode。
- 事件触发（PR、check、webhook）。
- 用量只读面板。
- 移动端定时任务与接管。

### v2.2

- 团队协作（成员、共享空间、发送者标识）。
- Schedule 依赖图（任务链）。
- 插件 / MCP 扩展。

### 非目标（v2.0）

- 公有云托管、多租户计费、企业 RBAC。
- 模型 Provider 接入与密钥管理。
- 无授权自治、自动合并、生产部署。
- 云端定时调度（只做本机/自托管控制面）。

## 13. 验收标准

### 13.1 ADE

- [ ] 三类 Agent（Claude / Codex / OpenCode）至少各有一条真实闭环或记录明确阻塞；能力矩阵与真实握手一致。
- [ ] 长会话（≥5000 条）首屏看到最新消息，时间戳与源一致；分页无重复、无遗漏；reset 生效。
- [ ] 注入 prompt 不成为标题，不混进用户消息。
- [ ] 运行中会话接管成功，历史连续无重复，旧客户端命令被拒，旧审批失效。
- [ ] 200×500 夹具首屏 p95 ≤ 500ms、≤512 KiB；无固定轮询。
- [ ] 生产资产无硬编码模式 chip；DOM 最多一个执行器 chip；无死入口。

### 13.2 SuperBot

- [ ] 会话发现只返回摘要，不泄露正文/路径/内部 ID。
- [ ] 普通编码会话读取其他会话被节点拒绝；bot 身份在授权范围内可读并标注来源。
- [ ] 默认 `lemon` 不可删除；自定义 bot 可建、可改 Agent/模型与跟随工单。
- [ ] bot 会话可选 Agent + 模型（≤2 步），且只列出节点当前可用组合。
- [ ] 会话列表展示所有会话；每个会话同时显示选定工作区与实际执行工作区，差异有明确标注。
- [ ] bot 详情在聊天窗右侧展示 Agent、模型 ID、推理强度、技能、工作区与跨会话读取范围。
- [ ] 工单页显示目标、完成标准、里程碑、关联 worktree/会话、跟进记录与交付证据。
- [ ] `acquire(write)` 唯一；第二个请求返回 busy；过期自动释放。
- [ ] 接管前置条件不满足时安全失败，不杀外部进程，不改状态。
- [ ] 派发的子会话必须绑定工单，不能孤儿。
- [ ] 会话消息未连接时不可见；防循环限额生效。
- [ ] 每个 pending 决定只有一个推荐动作；不产生通知流。

### 13.3 定时任务

- [ ] 同一 Schedule 模型支持 `deterministic` 与 `agentic`，界面明确区分。
- [ ] 0-token 任务运行期间无任何模型调用（可用节点侧断言证明）。
- [ ] 0-token 任务不能隐式升级为 LLM；需要判断时只能显式 handoff。
- [ ] precheck 非 0 退出 → `skipped_precheck`，下游不运行。
- [ ] 时区正确；跨夏令时 `next_run_at` 不漂移。
- [ ] 机器关机错过 → `missed`；配置 grace 时按规则补跑。
- [ ] 上一次未结束时按并发策略 `skip|queue|parallel`。
- [ ] 连续失败 3 次进 Needs attention。
- [ ] Run now 绕过 precheck 时给出提示。
- [ ] 运行记录包含退出码 / 会话终态 / 耗时 / 产物 / 下一步。

### 13.4 UX

- [ ] 首屏 0 账号、0 网络配置。
- [ ] 审批 / 暂停 ≤ 2 步。
- [ ] 添加机器 ≤ 2 个产品决策（系统级确认另计）。
- [ ] 新建一个 0-token 任务 ≤ 5 步；新建 LLM 任务 ≤ 6 步。
- [ ] 1440×980 与 1280×800 无横向溢出。
- [ ] 禁用词 0 命中。
- [ ] 失败态均有一键下一步。

## 14. 风险

| 风险 | 说明 | 缓解 |
|---|---|---|
| Driver 兼容性 | 各 CLI 协议变动快，官方通道可能不支持某能力 | 能力按验证声明；失败如实降级；保留 PTY 兜底 |
| 接管双写 | 外部进程无法安全交接时可能双写 | 写租约 + epoch 栅栏；无官方 handoff 不接管 |
| 0-token 任务安全 | 命令执行面扩大 | 白名单、工作区限制、无默认联网、高风险二次确认 |
| 定时任务误触发 | cron 配错导致频繁运行 | 预览下次时间、Run now、暂停、最大运行次数 |
| SuperBot 失控 | 模型判断越权 | 权限分级、预算、停止条件、审计、高风险人工确认 |
| 会话消息风暴 | agent 互相刷消息 | 限额、链深、ping-pong breaker |
| 功能膨胀 | 重蹈竞品覆辙 | 方案 A 5 入口 IA、单 chip、无死入口、禁用词、验收门槛 |

## 15. 待决问题

1. **接管默认策略**：默认只读观察，用户显式接管；还是允许 SuperBot 在委托级别下自动接管？建议前者。
2. **0-token 命令来源**：仅白名单，还是允许用户从模板库选择后确认？建议两者都支持，模型不得直接生成执行。
3. **LLM 任务是否必须绑 Ticket**：轻量任务（如每日总结）是否允许无工单？建议允许，但标记为 `standalone`。
4. **移动端是否支持创建定时任务**：v2.0 只读 + 暂停/运行；创建放桌面。
5. **工作区详情是否内嵌编辑器**：v2.0 只读预览 + 外部编辑器打开；完整编辑放 v2.1。
