# Spec Delta

## Purpose

把方案 B 对话中心落成生产桌面 UI，并以真实后端、节点 daemon 与本机 Agent CLI 数据驱动全部生产视图。桌面端 MUST 真实展示 Claude Code、OpenCode、Codex 的探测状态、能力差异、已有会话列表与只读详情；MUST 通过真实 Codex app-server 受管会话提供可验证的启动、指令、审批、暂停/恢复/停止与按真实恢复能力导入；MUST 通过控制面签名读展示真实工单目录/详情/证据/待审批；无后端能力的定时任务与 Agent 模式 MUST 如实标注未接入，不提供假开关；生产 UI MUST NOT 硬编码原型示例、假会话或假成功；MUST NOT 接入 Provider、读取或保存模型密钥；主界面 MUST NOT 暴露协议、租约、worktree、内部 ID 或原始码。本规格复用 change 1–10 冻结契约，不修改节点/控制面既有命令字段与状态机，仅在节点侧新增 additive 受管会话工作区绑定模式 `session`/`observed`。

## ADDED Requirements

### Requirement: 方案 B 桌面壳与真实数据来源

生产桌面 UI MUST 默认呈现方案 B 深色对话中心（左侧窄图标栏、中间对话/详情主区、右侧工单与会话上下文），并运行在既有 Wails 3.1 + 系统 WebView 壳内；Web 回退仅供本地浏览器验证与无 WebView 环境使用。全部生产视图数据 MUST 来自桌面后端对控制面/节点 daemon 的签名读或本机设备安全状态；UI 资产 MUST NOT 包含原型静态示例会话、示例工单、示例活动、演示成功文案或把测试夹具当真实数据。生产界面 MUST NOT 提供 Provider、API Key、模型密钥或密码输入/展示。

#### Scenario: 默认深色对话中心与真实工作台
- **WHEN** 用户启动生产桌面应用或打开 `-web` 服务
- **THEN** 首屏呈现方案 B 布局与对话主线，数据来自 `/api/workbench` 的真实响应；没有原型方案切换器、静态示例会话/工单或演示 label

#### Scenario: 生产资产不含原型假数据
- **WHEN** 检查生产 HTML/CSS/JS 与嵌入式 `backend/assets`
- **THEN** 不包含原型示例会话标题/ID、示例工单文案、假审批/假成功逻辑，也不包含 Provider/API Key/密钥/密码入口或主界面内部术语

### Requirement: Agent 探测元数据与能力边界可视化

桌面后端 MUST 将节点 `AgentView` 的版本、安装状态、可用性、探测状态、可用性原因、能力、restrictions、模型标签（`id`/`display_name`/`is_default`）和模型选择方式映射到安全的工作台视图；能力列表 MUST 仅暴露白名单用户能力名且过滤 `node:` 前缀等内部标记；不可用原因 MUST 映射为中文用户词汇。UI MUST 展示每个 Agent 的真实探测状态、版本、模型标签与能力差异，对适配器未声明的模式/权限控制 MUST 禁用并明确标注“未接入”，MUST NOT 以前端硬编码把只读适配器显示为可写。

#### Scenario: 真实探测字段进入工作台
- **WHEN** 节点 daemon 探测本机 claude、opencode、codex 并返回可用性、版本、能力、restrictions、models
- **THEN** 桌面 `/api/workbench` 返回对应 Agent 的真实字段（含 `models[].id`、`display_name`、`is_default`、`model_selection`、`restrictions`），能力列表不含内部前缀；UI 显示状态文字+图标、版本与模型标签

#### Scenario: 只读适配器的模式不伪装可切换
- **WHEN** Claude Code 或 OpenCode 适配器仅报告 `history.discover` 与 `probe` 且包含 `read_only_observation` restriction
- **THEN** UI 展示其真实模式说明，但所有模式控制禁用并标注“未接入”，点击不改变状态、不发命令、不显示切换成功

#### Scenario: Agent 未安装或未登录
- **WHEN** 本机 Agent CLI 未安装、未登录或探测不可用
- **THEN** 工作台返回真实状态与中文原因，UI 如实展示且不提供可用的受管启动/发送控制，不显示假会话或假成功

### Requirement: 真实已有会话列表与只读详情

桌面后端 MUST 通过节点签名读列举受管与已有会话，已有会话 MUST 保留节点报告的只读标记、标题、摘要、模型、更新时间、事件数与 `restore_supported`，且 `is_observed` 与 `read_only` 恒等；受管会话这些字段为空或 false。受管会话与同原生会话的只读条目 MUST 去重并保留受管条目，去重依据 MUST 来自对每个受管会话的签名 `GetSession` 读取的 `observed_source`/`native_session_ref`，读取失败时 MUST 保守地不隐藏只读条目。节点 `ListObservedSessions` 返回的按适配器错误 MUST 作为中文说明呈现在会话区，不得显示为真实空列表。已有会话详情 MUST 通过签名读 `GetObservedSession` 获取归一化事件时间线并展示；只读会话 MUST 显示“只读观察”说明，MUST NOT 渲染发送指令、暂停、恢复、停止、中断或审批控制；终端、文件树、diff 无真实数据时 MUST 保持未支持状态并提示在本机 CLI 查看，不生成占位假内容。

#### Scenario: 打开已有会话详情
- **WHEN** 用户从右侧会话列表选择节点报告的已有 Claude Code、OpenCode 或 Codex 会话
- **THEN** 桌面端经签名读获取该会话详情，展示 Agent、标题/摘要、模型标签、更新时间、事件数与真实活动时间线，并显示只读标识

#### Scenario: 只读会话无写控制
- **WHEN** 用户查看只读已有会话详情
- **THEN** 界面没有发送、暂停、恢复、停止、中断或审批按钮；若直接请求写命令（发送/暂停/恢复/停止/审批）则后端返回 `unsupported_capability` 且节点不执行

#### Scenario: 受管会话去重与失败保守
- **WHEN** 受管会话经签名 `GetSession` 返回的 `observed_source` 等于 `adapter:native_id` 或 `native_session_ref` 指向同一原生会话
- **THEN** 同节点同适配器的对应只读条目被隐藏并保留受管条目；若 `GetSession` 读取失败则不去重、不报假成功

#### Scenario: 适配器读取失败不伪装为空
- **WHEN** 某节点适配器 `ListObservedSessions` 返回错误（如 Codex 未登录或 CLI 不可用）
- **THEN** 工作台 `session_notices` 显示中文读取失败说明，不把该适配器显示为 0 个会话

#### Scenario: 已有会话读取失败或节点离线
- **WHEN** 节点不可达、适配器不可用或签名读失败
- **THEN** 详情接口返回 HTTP 200 安全失败视图，`detail_status` 为 `failure` 或 `offline`、`detail_note` 为用户可读说明、下一步为重试，UI 显示失败卡与重试，不显示缓存事件伪装为实时内容

#### Scenario: 空会话列表
- **WHEN** 已连接节点的 OpenCode 等适配器当前发现 0 个已有会话且无读取错误
- **THEN** 会话上下文或列表显示真实空状态说明，不填充示例会话

### Requirement: 真实 Codex 受管会话生命周期与审批闭环

桌面后端 MUST 通过真实节点命令提供 Codex 受管会话的启动、发送指令、审批/拒绝、暂停、恢复、停止、中断，全部复用签名 envelope、稳定幂等命令 ID 与节点权威结果；UI MUST 仅在权威命令完成并刷新节点状态后显示成功或状态变化。启动命令 MUST 只路由到声明 `session.start` 的可用 Codex 节点，MUST 校验 `sandbox`、`approval_policy` 与真实探测模型 ID；启动与导入场景 MUST 携带节点侧 `lemonade_workspace` 绑定，由节点分配 `0700` 隔离目录并注入 `cwd`，桌面 MUST NOT 传路径。待审批项 MUST 只来自节点快照 `pending_approvals`；高风险选项 MUST 在启动前二次确认；HTTP 命令接口 MUST NOT 接受客户端传入节点标识。

#### Scenario: 启动真实 Codex 受管会话
- **WHEN** 可用 Codex 节点支持受管会话且用户选择合法沙箱、审批策略和探测模型 ID（或留空使用默认）后启动
- **THEN** 桌面端提交签名 `session.start`，场景带 `mode=session` 绑定，参数经节点校验并注入隔离目录后传入真实 Codex app-server；启动成功后权威结果返回新受管会话句柄并刷新出现受管会话；高风险选项必须先经确认弹层

#### Scenario: 非法启动参数与不支持适配器被拒绝
- **WHEN** 请求以未支持适配器、非法沙箱/审批策略、非当前探测模型 ID 启动，或在不支持 `session.start` 的节点启动，或客户端传入节点标识
- **THEN** 后端返回 `invalid_payload` 或 `unsupported_capability`，不提交节点命令、不创建会话

#### Scenario: 节点拒绝无工作区或非法绑定
- **WHEN** `lemonade_workspace` 缺少、`mode` 非 `session`/`observed`/`draft`/`attempt`、含未知字段、调用方自带非空 `cwd`、或 `workspace_root` 缺失/被符号链接替换
- **THEN** 节点拒绝命令（`invalid_payload` 或 `invalid_state`），不创建会话或目录；无 `lemonade_workspace` 的既有 raw 场景保持 change 1–9 行为

#### Scenario: 发送指令与审批闭环
- **WHEN** 受管 Codex 会话等待审批，用户查看快照待审批项并选择批准或拒绝
- **THEN** 桌面端提交签名 `approval.resolve`，UI 显示进行中，直到权威结果完成并刷新快照后才显示已处理；随后可发送新指令或看到会话真实状态；失败时显示真实失败与重试

#### Scenario: 暂停、恢复、停止与中断
- **WHEN** 受管会话处于对应可执行状态且节点能力允许，用户触发暂停/恢复/停止/中断
- **THEN** 桌面端提交对应签名节点命令（停止带 `reason=user`），以权威结果刷新状态；能力不允许或状态非法时显示真实错误，不伪造状态变化

#### Scenario: Codex 未登录或模型不可用
- **WHEN** 本机 Codex CLI 未登录或其 app-server 拒绝真实模型轮次
- **THEN** 工作台显示真实探测状态/原因，启动或指令返回真实失败；验收记录阻塞与原始输出，MUST NOT 用 mock 或测试夹具冒充真实成功

### Requirement: 已有会话导入与恢复能力边界

已有会话导入 MUST 仅在节点报告 `restore_supported=true` 且适配器支持 `session.restore` 时提交签名恢复命令；桌面后端 MUST 在入队前校验该条件，不满足返回 `unsupported_capability` 且不执行。恢复命令 MUST 将目标会话与 incarnation 留空且前置条件全零，场景携带 `lemonade_workspace.mode=observed` 由节点分配隔离目录并注入 `cwd/sandbox/approval_policy`，MUST NOT 复用或写入原会话工作目录。UI MUST 仅对可恢复会话启用导入操作，对 Claude Code、OpenCode 等只读适配器标注不支持导入且不提供可点击的假导入。导入成功后受管会话 MUST 出现在会话列表，重复的只读条目按签名 `GetSession` 的原生会话引用去重；导入失败或超时 MUST 显示真实失败并保留原会话。

#### Scenario: 导入可恢复的 Codex 已有会话
- **WHEN** 节点报告某已有 Codex 会话 `restore_supported=true`，用户触发导入
- **THEN** 桌面端提交签名 `session.restore`（目标空、前置条件零、场景带 `mode=observed` 绑定）并显示进行中，权威成功后刷新出现受管会话且对应只读条目去重

#### Scenario: 不可恢复会话拒绝导入
- **WHEN** 用户或客户端对 Claude Code/OpenCode 或 `restore_supported=false` 的已有会话请求导入
- **THEN** 后端与 UI 明确显示仅支持只读查看/当前不支持导入，后端返回 `unsupported_capability`，节点不恢复会话

#### Scenario: 导入失败恢复
- **WHEN** 恢复命令失败或节点不可达
- **THEN** UI 显示真实失败与重试且原只读会话仍在列表中，不显示导入成功

### Requirement: Agent 模式与权限控制真实性

Agent 模式/权限界面 MUST 以适配器声明的真实能力和 restrictions 决定可操作性。Claude Code 权限模式与 OpenCode Build/Plan 在当前只读适配器下 MUST 仅作说明并标“未接入”，MUST NOT 改变会话、发送隐藏控制或展示已切换。Codex 沙箱与审批策略 MUST 作为真实 `session.start` 配置提交，UI MUST 说明其仅对新建受管会话生效，已有会话详情只展示真实报告的信息或提供新建入口，不伪造运行中热切换。

#### Scenario: Codex 模式选择作为真实启动配置
- **WHEN** 用户选择 Codex 沙箱与审批策略并启动新受管会话
- **THEN** 选择值经校验写入签名 `session.start` 场景，节点适配器以该 `sandbox`/`approval_policy` 启动真实 app-server 会话；UI 不把它们显示为对现有会话的热切换

#### Scenario: 无后端能力的模式不可操作
- **WHEN** 适配器能力不包含对应模式控制
- **THEN** 模式项禁用并带未接入说明，键盘/点击均不触发命令或状态变更，ARIA 状态反映禁用

### Requirement: 真实工单目录、详情、证据、审批与下一步

桌面后端 MUST 通过控制面签名 `ticket_list`、`ticket`、`evidence`、`attempt` 读取真实工单，返回安全目录摘要与选中详情；摘要与详情 MUST 使用不透明 key 与用户词汇，响应与界面 MUST NOT 暴露工单/Attempt/工作区/引用/节点/会话等内部 ID 或原始状态码。详情 MUST 展示真实状态、里程碑、目标、进展、风险、五类真实证据、交付摘要、待处理审批与唯一下一步；证据读取失败与快照失败 MUST 如实降级并保留已知摘要。评审验收 MUST 在状态 `review` 且证据摘要匹配时提交并带 key 绑定目标，失败 MUST 返回各自稳定错误，不显示示例工单。

#### Scenario: 工单目录到详情
- **WHEN** 用户打开右侧工单摘要或点击对话中的目标卡片
- **THEN** UI 显示控制面返回的真实工单摘要与选中详情，包括状态图标+文字、里程碑进度、五类证据与下一步，不显示任何内部 ID、仓库内部标识或示例工单

#### Scenario: 待审批与下一步联动
- **WHEN** 选中工单的 attempt 关联真实受管会话且快照存在待审批项，或快照读取失败，或没有待审批项
- **THEN** 存在待审批时详情展示动作摘要、状态与到期信息，批准/拒绝经动作句柄提交真实审批命令并刷新；快照失败时显示审批暂不可读说明且不影响其他内容；没有待审批时显示真实空说明

#### Scenario: 评审验收与失败路径
- **WHEN** 用户在状态为 `review` 的选中工单点击验收，或工单状态不满足/证据缺失/摘要不匹配/证据过期/证据读取失败/后端失败
- **THEN** 满足条件时提交签名 `review.decide` 并刷新真实状态；状态不符返回 `illegal_transition`，证据读取失败返回真实原因，证据不完整返回 `evidence_incomplete`，控制面返回的 `bundle_stale`/`evidence_digest_mismatch` 原样映射，不标记交付成功

#### Scenario: 工单目录为空或离线
- **WHEN** 控制面无可见工单或签名读失败
- **THEN** 工作台显示真实空状态或 `offline` 安全降级视图与重试下一步，不填充示例工单

### Requirement: 定时任务真实未接入状态

当前仓库没有定时任务调度、存储、执行或授权契约，桌面工作台 MUST 将定时任务状态报告为 `unsupported`，UI MUST 只读展示“定时任务尚未接入”及原因，MUST NOT 显示可切换开关、示例任务或假执行结果；点击导航只展示说明，不修改任何状态。

#### Scenario: 定时任务无后端能力
- **WHEN** 用户从左侧导航进入定时任务
- **THEN** 页面展示未接入说明和当前范围，没有开关、任务列表或成功/暂停状态文字，也不发任何写请求

### Requirement: 授权、离线降级、失败恢复与诊断

桌面端所有节点/控制面读 MUST 使用设备签名与请求种类授权，写命令 MUST 使用签名 envelope；未授权、范围外、只读或离线拒绝 MUST 映射为稳定错误和用户可读说明。工作台读取失败 MUST 在有无安全缓存时分别返回 `stale`（保留上次摘要并提示可能不是最新）或 `offline`/`empty` 与重试下一步；不把缓存伪装为实时。命令失败或超时 MUST 保留真实失败信息；同一命令请求重复提交 MUST 幂等不重发，失败后重试 MUST 递增请求序号生成新命令 ID，不重放旧失败终态；进程重启后未知命令结果 MUST 标记为结果未知并刷新真实状态，不伪造成功。刷新与重新打开页面 MUST 从后端恢复真实状态。诊断 MUST 默认折叠，只展示脱敏的用户文案（连接状态、最近刷新时间、原因说明、设备指纹短摘要、工作区计数摘要），MUST NOT 包含密钥、密码、路径、内部 ID 或生产资产测试禁用的内部术语。

#### Scenario: 离线与缓存降级
- **WHEN** 节点或控制面签名读失败且本地存在安全缓存或不存在缓存
- **THEN** 有缓存时视图标 `stale` 并显示最近观测时间与重试；无缓存时返回 `offline` 或 `empty` 及重试下一步，不显示假数据

#### Scenario: 命令失败、重试与结果未知
- **WHEN** 签名命令返回失败、节点离线、轮询超时，或进程重启后查询旧命令结果
- **THEN** 同请求重复提交保持幂等；失败后用户重试生成新命令 ID 重新提交；未知结果标记为结果未知并刷新，不更新为成功

#### Scenario: 折叠诊断与添加机器
- **WHEN** 用户打开诊断区
- **THEN** 诊断默认折叠，可查看安全连接/新鲜度/最近刷新/原因说明并进入既有添加机器流程；诊断用户文案不含生产资产测试禁用的内部术语，不显示密码输入、密钥、路径或原始内部 ID

### Requirement: 极简 UX 验收指标

本 change 的桌面主流程 MUST 满足路线图极简体验门槛并写明主流程步骤数、新概念数与异常路径一键下一步。审批/暂停 MUST ≤2 步；启动受管会话 ≤3 步（含高风险安全确认）；查看已有会话详情与导入 ≤2 步；工单详情与验收 ≤2 步；0 账号与 0 Provider/API Key 入口。新概念 MUST 在首次出现处一句话解释；高风险或权限变化 MUST 展示影响、后果与撤销性并二次确认；异常 MUST 有唯一可点击下一步。颜色 MUST NOT 单独传意。

#### Scenario: 主流程步骤与新概念门槛
- **WHEN** 评审或自动化检查主流程
- **THEN** 审批/暂停、发送指令、查看详情与验收均 ≤2 步，启动受管会话 ≤3 步，新概念有首屏解释，0 账号与 0 Provider/密钥入口

#### Scenario: 异常与高风险路径
- **WHEN** 出现离线、未登录、不支持或高风险选择
- **THEN** 页面给出唯一下一步（重试/刷新/在本机 Agent CLI 登录/说明）并禁用不可用操作；高风险确认层说明影响、后果与撤销性，Escape 可取消且默认焦点安全

### Requirement: 真实本地验收与可复跑验证

交付 MUST 包含可复跑的 Go 测试、vet、离线构建、Wails 生产构建、mod verify 与既有 e2e 通过证据；MUST 包含真实浏览器驱动生产 UI 的交互检查（0 JS 异常、1440×980 无横向溢出）与日志/截图；MUST 使用真实本地 Space、节点 daemon 与本机 claude/opencode/codex 进行验收，按 `docs/app/verification/desktop-conversation-workbench/verification.md` 规定的命令、证据路径与判据记录真实已有会话读取、Codex 探测与受管路径结果。若真实 CLI 未登录、未配置模型或拒绝执行，MUST 记录真实阻塞与原始输出，MUST NOT 用测试夹具或 mock 冒充真实通过。tasks 中已勾选项 MUST 对应可复跑命令或证据路径。

#### Scenario: 真实本机 CLI 读取与 Codex 受管路径
- **WHEN** 验收启动真实本地服务并接入本机 claude、opencode、codex
- **THEN** 记录 `claude --version`/`claude agents --json --all`、`opencode --version`/会话列表、`codex --version`/`codex login status` 原始输出、真实 `/api/workbench` 与会话详情响应、日志与截图，证明真实探测和已有会话读取；尝试真实 Codex 受管启动/指令并记录真实成功或未登录等阻塞，不以夹具替代

#### Scenario: 生产 UI 浏览器交互与构建检查
- **WHEN** 运行浏览器交互脚本与仓库 Go/Wails/mod 检查
- **THEN** 关键交互全部通过、0 JS 异常、1440×980 无横向溢出并保存日志/截图；Go 测试、vet、离线构建、Wails 生产构建、mod verify、e2e 均有真实命令输出
