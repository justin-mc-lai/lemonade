# Spec Delta

## ADDED Requirements

### Requirement: 零账号直接启动

桌面应用 MUST 在首次启动时直接进入本机工作台，MUST NOT 显示登录页、邮箱/密码表单、云账号注册或网络配置表单。应用 MUST 沿用已交付的本地 Space 初始化与设备密钥流程创建或加入本机 Space，且 MUST NOT 在本机重复实现账号或身份系统。

#### Scenario: 首次启动直接进入工作台

- **WHEN** 新用户在干净本机首次启动桌面应用
- **THEN** 应用直接展示工作台首屏，不出现任何登录或账号配置步骤，且本机 Space 与设备密钥按 change 1 流程建立

#### Scenario: 无 Provider 或 API Key 入口

- **WHEN** 用户打开工作台主界面与所有设置入口
- **THEN** 不存在 Provider、API Key、模型密钥输入、连通性测试、轮换或跨节点同步入口

### Requirement: 首屏目标、进展、风险与唯一下一步

工作台首屏 MUST 同时呈现当前目标、进展、风险和唯一一个 `next_action`；同一屏 MUST NOT 出现多个主操作。首屏 MUST NOT 以健康状态卡、装饰性图表或控制面板堆叠承接系统复杂度。数据不可用时 MUST 使用统一状态组件显示原因和一个恢复下一步，MUST NOT 伪造目标、进展或风险内容。

#### Scenario: 首屏四要素

- **WHEN** 工作台读取到当前 Space 的只读摘要
- **THEN** 首屏展示目标、进展、风险和一个主操作 `next_action`，且没有第二个同级主按钮

#### Scenario: 无数据时的空状态

- **WHEN** Space 内尚无目标或会话数据
- **THEN** 首屏使用统一 `empty` 状态组件说明暂无内容，并给出唯一主操作，不显示虚构进度

### Requirement: 授权节点与 Agent/模型可见性

工作台 MUST 只展示当前 Space 中已授权节点，以及节点上报的已安装 Agent、可用状态与用户已配置模型标签。每个会话 MUST 显示其来源（只读发现或 daemon 托管）、状态与适配能力；应用 MUST NOT 根据 Agent 名称推断能力，MUST NOT 展示、保存或测试模型密钥。无可用 Agent/模型组合时 MUST 显示 `unsupported` 状态并提示用户在本机 Agent CLI 配置或切换节点。

#### Scenario: 显示授权节点与模型标签

- **WHEN** 用户打开多机总览
- **THEN** 视图只列出当前 Space 授权节点，每个节点显示已装 Agent、可用状态和已配置模型标签，且响应中不含密钥字段

#### Scenario: 无可用模型

- **WHEN** 某节点上报没有可用 Agent 或已配置模型组合
- **THEN** 该节点显示 `unsupported` 状态、原因和下一步“在本机 Agent CLI 配置模型或切换节点”，不提供 Provider/API Key 输入

### Requirement: 会话详情视图

桌面 MUST 提供会话详情，包含终端流、文件树和 diff 预览；这些内容 MUST 通过签名读请求按需从节点获取，使用相对路径和内容引用，MUST NOT 把绝对路径、原始 stderr 或密钥带入普通视图。只读 `ObservedSession` MUST NOT 提供发送指令、审批或终止入口；受管会话 MUST 只展示适配能力声明支持的操作，不支持项 MUST 显示 `unsupported` 状态、原因与下一步。

#### Scenario: 查看受管会话详情

- **WHEN** 用户打开一个受管会话详情
- **THEN** 视图显示终端、文件树与 diff 预览，内容来自节点签名读请求，路径为相对路径或内容引用

#### Scenario: 只读会话不支持控制

- **WHEN** 用户打开一个只读发现的已有会话
- **THEN** 视图不显示发送指令、审批或终止按钮，显示只读说明和下一步，状态为 `unsupported`

#### Scenario: 无 diff 能力

- **WHEN** 会话或工作区没有可用的结构化 diff 能力
- **THEN** diff 预览区显示“暂不支持预览”及原因，不展示臆造的文件变更列表

### Requirement: 发送指令与管理审批

桌面 MUST 通过 `internal/client` 的签名命令发送 prompt、暂停、恢复、批准或拒绝审批；MUST NOT 绕过节点 daemon 直接操作 Agent 进程或审批状态。命令提交后 MUST 显示进行中，只有在收到节点结果或权威确认事件后才 MUST 显示成功；审批 MUST NOT 在节点确认前显示为已批准或已拒绝。审批或暂停路径 MUST ≤ 2 步。

#### Scenario: 发送指令并在确认后显示成功

- **WHEN** 用户在受管会话输入并发送一条指令
- **THEN** 桌面发送签名命令并先显示进行中，收到节点结果或确认事件后才显示成功，且同一命令不重复执行

#### Scenario: 审批需节点确认

- **WHEN** 用户点击批准或拒绝一条审批
- **THEN** 界面在收到节点 `approval.resolved` 与执行结果前保持进行中，不提前显示“已批准”或“已拒绝”

#### Scenario: 暂停两步内完成

- **WHEN** 用户从会话详情选择暂停
- **THEN** 两步内完成选择并提交暂停命令，结果以节点权威状态为准

### Requirement: 连接路径与过期、离线、不支持状态

桌面 MUST 基于签名读与连接状态显示最后已知的连接路径（直连/中继/离线）和最后更新时间，MUST NOT 把缓存投影当作最新权威状态。连接路径变化、过期、离线、不支持和失败 MUST 使用统一状态组件，给出文字与图标、发生了什么、保留了什么和一个主要恢复动作。MUST NOT 无限停留在“搜索中”或要求用户手工选择协议。

#### Scenario: 控制面离线但节点可读

- **WHEN** 控制面不可达而节点直连读仍可用
- **THEN** 界面显示最后已知投影、过期标记和“控制面离线/节点直连可用”，不把缓存显示为最新

#### Scenario: 组件离线

- **WHEN** 某节点离线或其读请求失败
- **THEN** 视图切换到 `offline` 或 `stale` 状态，显示最后更新时间和一键重试或查看诊断

#### Scenario: 不支持的操作

- **WHEN** 会话或节点不支持某操作
- **THEN** 操作不可用并显示 `unsupported` 状态、原因和下一步，不显示可点击但必然失败的按钮

### Requirement: 技术诊断折叠

连接路径细节、端点、公钥指纹、发现协议状态、票据、租约、worktree、协议错误与堆栈 MUST 只出现在可折叠的“连接详情/诊断”区，MUST NOT 出现在默认主视图。诊断内容 MUST 脱敏，MUST NOT 包含模型密钥、SSH 私钥或原始凭据。

#### Scenario: 默认视图无内部术语

- **WHEN** 用户查看默认工作台和会话详情
- **THEN** 主视图不显示 node_id、endpoint、Noise、mDNS、票据、租约、worktree 或堆栈

#### Scenario: 诊断按需展开

- **WHEN** 用户展开“连接详情/诊断”
- **THEN** 仅显示脱敏的连接路径、端点提示、公钥指纹、协议状态与稳定错误码，不含模型密钥或私钥

### Requirement: 共享桌面与移动视图模型及 UX 文案

桌面视图模型、状态字典和术语/文案表 MUST 作为单一共享定义来源，未来移动端 MUST 直接复用而 MUST NOT 复制桌面布局。桌面和移动 MUST 使用相同状态含义和词汇；移动端按任务重排，不以配置页或连续弹窗承接复杂度。

#### Scenario: 共享状态字典

- **WHEN** 桌面构建 `loading`/`empty`/`offline`/`in_progress`/`success`/`failure`/`stale`/`unsupported` 状态
- **THEN** 状态含义和文案来自唯一共享定义，移动端引用同一定义而非另建字典

#### Scenario: 移动端复用词汇

- **WHEN** 未来移动端实现同一 Space 的查看与审批
- **THEN** 复用桌面定义的节点、会话、模型、审批词汇与状态，不复制桌面完整布局

### Requirement: 无障碍与状态非颜色唯一

界面 MUST 满足 WCAG 2.1 AA 的键盘可达、焦点顺序、标签和对比度要求。加载、空、离线、进行中、成功、失败和过期状态 MUST 同时以文字或图标表达，颜色 MUST NOT 是唯一区分手段。界面 MUST 尊重系统减少动态效果设置，动效 MUST NOT 延长操作或掩盖等待。

#### Scenario: 键盘完成主流程

- **WHEN** 用户仅使用键盘
- **THEN** 可以聚焦并激活工作台主操作、会话详情与审批按钮，焦点位置可见且顺序合理

#### Scenario: 颜色非唯一状态

- **WHEN** 状态从成功变为失败或过期
- **THEN** 除颜色外还有文字或图标变化表达该状态

#### Scenario: 减少动态效果

- **WHEN** 系统开启减少动态效果
- **THEN** 界面不播放非必要过渡动画，状态变化仍可感知

### Requirement: 模型凭据边界

桌面 MUST NOT 读取、保存、测试、显示或同步 Provider 凭据、OAuth token、API Key 或模型密钥；模型信息 MUST 只来自节点按官方接口或配置元数据上报的已配置模型标签。桌面本地 MUST NOT 保存会话正文全文，只保存最后已知视图、草稿和设备密钥。

#### Scenario: 不读取模型密钥

- **WHEN** 桌面构建节点 Agent 与模型视图
- **THEN** 数据只包含已配置模型标签与可用状态，不包含密钥或凭据字段，且没有读取本机 Agent 密钥文件的代码路径

#### Scenario: 本地缓存脱敏

- **WHEN** 桌面保存最后已知视图缓存
- **THEN** 缓存不含会话正文全文、模型密钥、SSH 私钥或原始协议错误

### Requirement: 极简 UX 验收门槛

本 change 主流程 MUST 满足：首次启动看到本机或局域网节点 0 账号、0 网络配置；添加一台机器的产品决策 ≤ 2（本 change 不执行 SSH 引导）；审批或暂停 ≤ 2 步；选择节点已有 Agent 与已配置模型 ≤ 2 步（本 change 只展示，不执行选择建会话）；SuperBot 自动选择时 0 步（本 change 不实现 SuperBot）。每个新增概念 MUST 有首次一句话解释，异常路径 MUST 有一键下一步。

#### Scenario: 首启步骤与概念

- **WHEN** 验收首次启动流程
- **THEN** 记录 `0 账号 / 0 网络配置 / 0 新概念`，工作台首屏可见本机或局域网节点

#### Scenario: 审批步骤计数

- **WHEN** 用户处理一条审批或暂停一个会话
- **THEN** 在主流程内 ≤ 2 步完成选择并提交，系统级安全确认单独计

### Requirement: 范围边界与所有权

本 change MUST 只交付桌面工作台客户端与必要的只读/命令消费能力，MUST NOT 实现目标工单创建或生命周期（change 8）、SuperBot 目标接收与调度（change 10）、移动 UI（change 9）、SSH 引导执行（change 7）或生产发布。节点 daemon MUST 继续拥有 Session、SessionIncarnation、Approval、事件、终端内容和 worktree；桌面 MUST 只持有缓存视图与签名命令/读。范围外请求 MUST 返回稳定拒绝或显示不支持，MUST NOT 伪造业务对象或写入业务真相。

#### Scenario: 范围外操作被拒绝

- **WHEN** 用户尝试在工作台创建工单、启动 SSH 安装或触发 SuperBot 目标接收
- **THEN** 操作不可用并显示下一步指引，不创建业务对象、不执行安装、不调用 Provider

#### Scenario: 桌面不成为真相源

- **WHEN** 桌面收到节点事件与命令结果
- **THEN** 只更新本地缓存视图，会话、审批与 worktree 的权威状态仍由节点 daemon 维护
