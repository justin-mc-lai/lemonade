# Proposal

## Why

change 1–4 已交付节点运行时、加密中继路径、真实 Agent 适配和 worktree 隔离，但用户仍没有可见的工作台：无法零账号打开应用、看不到同一 Space 里有哪些机器和会话、无法查看会话的终端/文件/diff、也无法发送指令或处理审批。PRD §6.7、§6.14 与 roadmap change 5 把 M1 的交付停在“桌面端能直接工作”上：首屏给目标、进展、风险和唯一下一步，异常有明确状态与下一步，技术诊断默认折叠。change 5 必须把已有的可信后端能力投影为统一、极简、可访问的桌面界面，而不是新增一个控制面板或复制粘贴模型配置。

## What Changes

- 新增最小桌面结构 `frontend/desktop`：Wails 3.1 + React 19 + Vite + TypeScript 前端，Go 后端绑定层复用 `internal/client`、现有 keystore/identity 与 `internal/domain` 类型。仓库当前没有 frontend 树，本 change 只建立这一最小结构，不引入 Electron、Node 常驻服务或第二套网络/加密实现。
- 定义面向用户的 `WorkbenchView` 视图模型：首屏聚合目标、进展、风险、唯一 `next_action`，以及同一 Space 的授权节点、节点上已装 Agent 与用户已配置模型标签、Agent 会话和连接状态。视图模型由 Go 后端从 `internal/client` 的签名读请求构建；前端只渲染，不拼装协议错误、不计算权限、不读取密钥。
- 交付零账号直接启动：首次打开直接进入本机工作台，不出现登录页、Provider/API Key 配置入口或网络配置表单；本机 Space 的初始化沿用 change 1 的 `InitializeSpace` 与设备密钥流程。
- 交付会话详情视图：终端流、文件树和 diff 预览从节点按需读取；已有只读会话与受管会话按适配能力显示可用操作，不支持的操作明确显示原因和下一步，不根据 Agent 名称推断能力。
- 交付指令与审批：发送 prompt、暂停/恢复、批准/拒绝审批都通过 `internal/client` 发签名命令；桌面只在收到节点结果或权威事件后显示成功，不把“已提交”显示为“已完成”。
- 交付连接与状态表达：显示直连/中继/离线路径的最后已知状态；过期、离线、不支持、失败和加载统一状态组件，给出文字和图标，颜色不单独传意；技术诊断（地址、端口、公钥指纹、发现协议、票据、租约、worktree）折叠到“连接详情/诊断”。
- 交付共享约定：桌面 view model 的字段、状态字典、用户文案和术语与未来移动端共用同一定义来源；桌面承载完整工作台，移动端按任务重排而不复制布局。
- 不实现工单创建/生命周期（change 8）、SuperBot 目标接收（change 10）、移动 UI（change 9）、SSH 引导执行（change 7）或生产发布。BYOK 只展示节点探测到的已配置模型标签，不读取、保存、测试或显示模型密钥。节点 daemon 仍是会话、进程、审批和 worktree 的唯一所有者。

## Capabilities

### New Capabilities

- `desktop-workbench`: 零账号桌面工作台，统一视图模型呈现目标/进展/风险/下一步、节点与 Agent/模型可见性、会话详情、指令与审批、连接状态、折叠诊断和可访问的状态表达。

### Modified Capabilities

- 无。`node-runtime`、`relay-and-path-fallback`、`agent-adapters-and-existing-sessions` 与 `worktree-isolation` 的命令、读请求、签名、授权和事件语义保持兼容；本 change 只新增消费这些能力的桌面客户端层。

## Impact

- 新增 `frontend/desktop/`（Wails 3.1 前端、Go 绑定层与最小测试/构建配置），新增 `cmd/lemonade-desktop/` 作为 Wails 应用入口。
- 复用 `internal/client` 的 `Control`、`Node`、`Identity`、`SignedReadRequest`、`SignedCommand` 与 workspace/session/agents/approvals/observed-session 读方法；不新开第二条网络栈或加密实现。
- 桌面本地只保存界面缓存、草稿、设备密钥与上次已知视图；不保存会话正文全文、模型凭据、审批决定真相或业务对象状态。
- 首屏步骤数、概念数、异常下一步与界面风格门槛按 roadmap change 5 与 PRD §6.13/§6.14 写入 spec 并进入 E2E 验证。
- 本 change 不修改 roadmap 状态、不写 approval、不归档、不发布；规格阶段只有本规格包与对齐矩阵。
