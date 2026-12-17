# lemonade 技术栈评估

- 状态：技术基线已确认，按对应 change 的实施与验证逐项证实
- 日期：2026-12-17
- 对应需求：`lemonade.md` v1.5
- 决策标准：开源组件成熟度、单机内存占用、吞吐与延迟、跨平台维护成本、Go 主力开发效率
- 约束：自托管、个人与小团队、零账号本地 Space、局域网多机发现、模型 BYOK 沿用本机 Agent 配置、界面以目标与下一步为中心且复杂留在系统、macOS/Linux/Windows 节点、iOS/Android 客户端、跨机器 Agent、Git worktree、端到端加密

## 结论

推荐采用 **Go 核心加轻量 Web UI**：

- daemon、控制面和中继网关使用 Go，输出三个独立二进制。
- 桌面端使用 Wails 和 React。
- 移动端使用 Expo 和 React Native。
- 协议使用 Protobuf；控制面接口使用 ConnectRPC，节点本地与远程 NodeService 也使用 ConnectRPC（远程经 TLS+Noise 上的 HTTP/2），WebSocket 仅用于中继隧道复用。
- daemon 和控制面使用 SQLite WAL。
- SuperBot 使用 Go 显式状态机、数据库事务和 outbox。

这个组合把常驻服务的内存和性能控制在 Go 的范围内。桌面端不嵌入 Chromium 和 Node，Go 客户端 SDK、加密和连接管理直接在 Wails 后端复用。React 继续使用 Web 生态里成熟的终端、diff、编辑器和状态管理组件。

第一版不追求最极端的吞吐。中继先用 Go 单进程实现，后续根据实测连接数、内存和延迟决定是否需要多进程或 QUIC。

本地 Space、局域网发现与本机 Agent 模型也都不引入新的账号、模型网关或密钥存储服务：

- 设备身份使用 Go 标准库 `crypto/ed25519` 签名密钥，通道继续使用现有 Noise；Space、设备公钥、邀请和撤销版本存 SQLite。
- 局域网发现候选使用 `grandcat/zeroconf`（桌面 Go 后端），移动端用平台 Bonjour/NSD 桥接验证。mDNS 只作候选端点提示，不可用时按 Tailscale → 局域网（mDNS、二维码/邀请、控制面目录端点提示、缓存端点）→ 中继降级。
- 模型 BYOK 完全沿用本机 Agent CLI 的 Provider/模型配置。lemonade 不接入 Provider、不保存模型凭据；daemon 只上报已安装 Agent、可用性与已配置模型标签，SuperBot 只调度节点已有 Agent 与模型组合。

## 方案比较

| 方案 | 组件成熟度 | 单机内存 | 性能 | Go 开发效率 | 结论 |
|---|---|---|---|---|---|
| Go 服务 + Wails + React Native | 高。核心组件采用 Go 常用库，桌面使用系统 WebView | 低。无 Electron 和 Node 常驻进程，桌面 Go 后端可复用 | 高。Go 处理 PTY、进程、WebSocket 和 SQLite 足够 | 高。主力业务和客户端连接逻辑都在 Go | **推荐** |
| Go 服务 + Tauri + React Native | 更高。Tauri 插件生态更广 | 低。系统 WebView 加 Rust 壳 | 高 | 中。桌面需要 Rust 壳或 Go sidecar，客户端 SDK 跨进程 | 备选 |
| Go 服务 + Wails + Flutter | 高。Flutter 跨平台成熟 | 中。Flutter 引擎内存高于系统 WebView | 高 | 中。服务端 Go，客户端 Dart | 适合以后统一桌面和移动 UI |
| TypeScript 全栈 + Electron | 高 | 高。需要 Node 服务和 Chromium | 中。个人规模够用 | 低。Go 主力团队需要维护第二套语言和运行时 | 不选 |
| Rust 核心 + TypeScript UI | 高 | 最低 | 最高 | 低。协议和业务迭代慢 | 只用于以后抽出的极端性能模块 |

### 为什么不用 Electron

Electron 的开发体验和组件生态好，但它会把 Chromium 和 Node 放进每台桌面机器。lemonade 的常驻组件已经包括 daemon 和 Agent CLI，单个 Agent 本身就占用大量内存。桌面工作台再增加一套浏览器运行时，会放大每台机器的常驻成本。

Wails 使用系统 WebView，Go 后端可以直接承载客户端 SDK、设备密钥和加密连接。页面开发和 Electron 一样使用 React、TypeScript、xterm.js 和 CodeMirror 或 Monaco，不需要为了 UI 生态牺牲后端进程模型。

### 为什么不用 Node 服务

Node 适合快速写控制面，但不适合成为长期占用的 daemon 和中继默认实现。Go 的单二进制、交叉编译、后台服务安装、goroutine 并发和内存控制更符合本项目的运行形态。

Agent CLI 的协议仍然可以通过 JSON、JSON-RPC、HTTP、ACP 和 hooks 接入。协议变化集中在适配器层，不需要为此把整个服务栈换成 Node。

### 为什么桌面先选 Wails

Wails 3.1 已提供 Go 后端、系统 WebView 和前端事件桥。它比 Tauri 少一层 Rust 业务壳。桌面端的 Go 后端可以直接使用与 daemon 相同的协议结构、Noise 实现和连接重试代码，不需要启动 sidecar 或维护一份 JavaScript 网络实现。

Tauri 的插件生态更大。如果 Wails 在自动更新、系统托盘、通知或 Linux WebKit 上验证失败，优先切 Wails v2 的成熟实现。仍不满足时再考虑 Tauri，不回到 Electron。

## 推荐栈

| 层 | 选择 | 使用方式 |
|---|---|---|
| 语言与工具链 | Go 稳定版、`go test`、`go vet`、golangci-lint | daemon、控制面、中继、桌面 Go 后端共用一个 Go module 和 `cmd/` 入口 |
| HTTP 与 WebSocket | 标准库 `net/http`、Chi 或标准路由、`coder/websocket` | 控制面与节点 NodeService 使用 ConnectRPC；远程节点经 TLS+Noise 上的 HTTP/2，WebSocket 仅用于中继隧道复用 |
| 数据库访问 | SQLite WAL、`modernc.org/sqlite`、`sqlc`、`goose` | 纯 Go SQLite 便于交叉编译。查询由 `sqlc` 生成，迁移由 `goose` 管理 |
| 节点 daemon | Go、`aymanbagabas/go-pty`、系统 `git`、`fsnotify` | Unix 使用 PTY，Windows 使用 ConPTY。Git worktree、hooks、LFS 和凭据交给系统 Git |
| 中继网关 | Go、`coder/websocket`、有界队列 | 单进程维护连接和路由租约。按连接限制缓冲区和流量，不做持久化 |
| 控制面 | Go 模块化单体、SQLite WAL | 事务、outbox、租约和 SuperBot 监督循环在同一服务内。未来多实例再迁移 PostgreSQL |
| 桌面端 | Wails 3.1、React 19、Vite、TypeScript | Go 后端直接持有客户端 SDK、加密会话和 SSH 引导协调器。前端通过绑定方法和事件渲染终端、diff、工单、审批和添加节点流程 |
| 移动端 | Expo、React Native、TypeScript | 使用 development build 接入推送、钥匙串和加密模块。适合查看、沟通和审批，不承担重型终端工作 |
| 协议 | Protobuf、Buf、ConnectRPC | 同一 proto 生成 Go 和 TypeScript。控制面与节点 NodeService 使用 ConnectRPC；远程节点经 TLS+Noise 上的 HTTP/2，WebSocket 仅用于中继隧道复用 |
| 加密 | `Noise_XX_25519_ChaChaPoly_SHA256` | daemon 和 Wails 桌面端使用 Go `flynn/noise`。移动端使用兼容实现，并通过标准测试向量互通 |
| 本地 Space 与身份 | `crypto/ed25519`、SQLite 授权目录、系统密钥存储 | 设备签名密钥与 Noise 密钥在本机生成保存；Space 目录保存公钥、角色、邀请、撤销版本和节点范围 |
| 局域网发现 | `grandcat/zeroconf`（桌面 Go 后端）、平台 Bonjour/NSD 桥接（移动端） | 只发布最小服务公告，不广播用户、目录或会话信息；不承担授权 |
| SuperBot | Go 状态机、SQLite 事务、outbox | 规则判断、命令校验和预算控制用 Go。只选择节点已装 Agent 及其已配置模型，不直接调用 Provider，也不管理模型密钥 |
| 测试 | Go 测试、race detector、Playwright、Maestro 或 Detox | 领域状态机和并发用 Go 测试，桌面 Web UI 用 Playwright，移动端关键路径用 Maestro 或 Detox |

2026-12-17 核对的主要开源组件包括 Go 1.27.5、Wails v3.1.0、React 19.3.1、Vite 8.4.4、Expo 58.1.4、React Native 0.89.1、`coder/websocket` v1.8.16、`modernc.org/sqlite` v1.64.0、`sqlc` v1.31.1、`goose` v3.30.2、`flynn/noise` v1.1.0 和 Connect v1.21.1。实际项目应在锁文件中固定版本。

`aymanbagabas/go-pty` 当前为 v0.2.3，版本号还没有到 1.0。它封装 Unix PTY 和 Windows ConPTY。验证需要覆盖窗口尺寸变化、进程退出清理和 Windows 输入输出。若行为不稳定，Unix 直接使用 `creack/pty`，Windows 使用经过验证的 ConPTY 封装，daemon 对外接口不变。

## 本地 Space、局域网发现与 Agent 模型边界

### 本地 Space 与设备身份

- 控制面仍然是 `lemonade-control` 单二进制 + SQLite WAL。个人零配置模式由桌面 Wails Go 后端内嵌同一控制面包启动，长期在线时把同一二进制部署在常开主机、NAS 或 Docker Compose，共用 schema 和 API，不增加账号服务。
- 每台设备首次运行生成两把用途分离的密钥：Ed25519 身份签名密钥（命令签名、设备认证、邀请）和 Noise 静态密钥（通道握手）。私钥存本机安全存储：桌面用系统密钥库，移动端用 Keychain/Keystore，headless daemon 优先 Secret Service，不可用时降级为权限受限的本地文件。
- 控制面只保存公钥、角色、节点范围、邀请和撤销版本。二维码/邀请单次短期有效；设备凭证短期有效，节点按撤销版本和离线宽限期校验，避免“无限离线 + 立即全局撤销”的虚假承诺。
- 桌面端与移动端不做逐节点配对：配对一次获得 Space 级成员身份，再由节点授权范围裁剪可见资源。

### 局域网发现与路径降级

- daemon 用 mDNS/DNS-SD 发布 `_lemonade._tcp`，TXT 只含协议版本、Space 短指纹、节点 ID、能力摘要和公钥指纹。发现结果只是候选端点，必须经 Space 目录公钥和 Noise E2EE 校验后才可访问。
- 桌面端在 Go 后端使用 `grandcat/zeroconf`（或验证后更轻的等价实现）；移动端通过 Expo development build 接平台 Bonjour/NSD 桥接。两者把发现结果归一化为 `DirectCandidate{Kind, Source, Address}`（Kind 为 `tailscale` 或 `lan`，Source 为 `tailscale`、`mdns`、`qr`、`directory` 或 `cache`），再由现有连接器按统一顺序探测。
- 降级顺序固定为：Tailscale 直连 → 可信局域网直连（mDNS、二维码/邀请、控制面目录端点提示、缓存端点）→ 中继。mDNS 权限被拒、组播阻断或 AP 隔离时，5 秒内进入下一路径或给出可重试诊断，不阻塞界面。
- 控制面离线时缓存目录 + mDNS/缓存端点继续支持直连查看；新配对、撤销同步、新工单、SuperBot 和全局目录写暂停，恢复后按幂等键补齐。

### 模型 BYOK：沿用本机 Agent

- 不新增 Provider 配置、模型密钥库、模型连通性测试或节点模型运行时。模型配置与凭据继续由机器上的 Claude Code、Codex、OpenCode 等原 CLI 管理。
- `adapters/*` 通过官方接口、服务协议或可查询的配置元数据，探测本机已装 Agent、可用状态、已配置 Provider/模型标签和模型选择限制。探测不读取密钥，上报不包含密钥。
- SuperBot 只从节点上报的可用“Agent + 已配置模型”组合中选择。可用性以最新探测为准，过期结果不视为可用；不缓存假定可用的模型列表。
- 目标 Agent 或模型不可用时，SuperBot 在同节点已授权范围内选择其他已配置组合，或暂停并提示用户在本机 Agent 中处理或切换到有可用 Agent 的节点。人工建单、查看、通知和审批继续工作。
- 桌面端和移动端只读展示节点可用 Agent 与已配置模型标签，不提供 Provider/API Key 输入页；不保存、不同步模型凭据。

### 极简体验的实现约束

- 主界面只绑定高层视图模型：机器、节点连接状态（局域网/中继/离线）、工单、会话、模型、设备。协议、票据、租约、worktree 和密钥引用不进入默认视图。
- 后端返回面向用户的状态与下一步动作，不让前端拼装协议错误。诊断信息单独放“连接详情/诊断”并按需拉取。
- 桌面和移动端共用领域 view model、状态字典和用户文案。桌面端承载完整工作台，移动端按查看、审批和推进目标重排，不复制桌面布局。
- 视觉 tokens 集中定义语义色、字号、间距、圆角、层级和动效。颜色不单独传意，必须同时显示文字或图标；加载、空、离线、进行中、成功、失败和过期状态使用统一组件，并支持减少动态效果。
- 首屏先给目标、进展、风险和唯一下一步，同一屏只保留一个主要操作。健康状态不堆状态卡和装饰图表；高风险确认展示影响范围、后果和撤销性。
- 每个 change 必须附带步骤数、新概念数、界面风格和异常路径验收；内部复杂度不能以新增设置页、控制面板或弹窗解决。

## 内存与性能原则

lemonade 自己不应成为机器上的主要内存消耗者。真正占内存的是 Claude Code、Codex、OpenCode 等子进程，因此宿主服务要保持低常驻成本：

- daemon、控制面和中继各自独立进程，不把浏览器引擎和 Node 运行时塞进常驻服务。
- 桌面使用系统 WebView。Go 后端只保留当前连接和窗口需要的状态。
- 历史事件分页读取。终端输出不全部加载到内存，保存到内容存储后按区间读取。
- WebSocket 使用有界发送队列和背压。慢客户端不会拖住 Agent 输出。
- 高频终端输出批量合并。持久事件只保存可恢复的边界和摘要。
- 中继只转发密文，不缓存会话历史，不为每条连接创建持久数据库记录。
- 会话切换 Agent 时释放旧进程和内存，只保留交接所需的检查点。

具体内存和延迟需要用技术验证测量，不先写死指标。至少记录各进程空闲内存、单路终端流内存增量、中继 100、500、2000 路连接的 RSS 和 p95 转发延迟。

## 仓库与模块边界

```text
cmd/
  lemonaded/
  lemonade-control/
  lemonade-relay/
internal/
  domain/
  workspace/
  session/
  adapter/
  eventstore/
  transport/
  supervisor/
  auth/
adapters/
  codex/
  opencode/
  claude/
proto/
  common/
  control/
  daemon/
frontend/
  desktop/
  mobile/
```

依赖方向：

- `cmd/*` 只负责组装依赖、配置和启动，不写业务规则。
- `internal/domain` 定义 Ticket、WorkspaceSpec、Attempt、Session、Approval、Delivery 和状态转换，不依赖 SQLite、HTTP、WebSocket、Wails 或 React。
- `internal/workspace` 解析 WorkspaceSpec、管理 Git worktree、租约和清理。
- `internal/adapter` 定义 Agent 通用端口。`adapters/*` 实现 Codex、OpenCode、Claude Code。
- `internal/eventstore` 拥有追加事件、序号、快照和 outbox。
- `internal/supervisor` 拥有 SuperBot 的 reconcile 计划、预算和政策判断。它只发命令，不直接操作进程和 Git。
- `internal/transport` 拥有 Noise 会话、帧编解码、连接重试和端到端加密。
- `frontend/desktop` 通过 Wails 绑定调用 Go 客户端 SDK。`frontend/mobile` 通过生成的 Connect 客户端访问服务；中继隧道由客户端传输层封装。
- `proto/*` 是跨语言协议源。Go 和 TypeScript 类型都由它生成，不手写两份。

## 关键接口

```go
type AgentAdapter interface {
    Probe(context.Context) (Capabilities, error)
    Discover(context.Context) ([]ObservedSession, error)
    Start(context.Context, StartSession) (ManagedSession, error)
    SendPrompt(context.Context, SendPrompt) (CommandResult, error)
    ResolveApproval(context.Context, ResolveApproval) (CommandResult, error)
    Checkpoint(context.Context, SessionID) (SessionCheckpoint, error)
}

type WorkspaceManager interface {
    Resolve(context.Context, WorkspaceSpec, NodeID) (ResolvedWorkspace, error)
    AcquireLease(context.Context, ResolvedWorkspace, AttemptID) (WorktreeLease, error)
    Reconcile(context.Context, ResolvedWorkspace) (WorkspaceDiff, error)
    ReleaseLease(context.Context, WorktreeLease, CleanupPolicy) error
}

type Supervisor interface {
    Reconcile(context.Context, TicketID) ([]Command, error)
}
```

这三组接口把变化隔开：

- Agent 协议变化只进入 `adapters/*`。
- Git、worktree 和目录解析只进入 `internal/workspace`。
- SuperBot 只产生命令，不直接写会话、租约或进程状态。
- 控制面拥有目标、工单、WorkspaceSpec、Attempt、Case 和 SuperBot 监督状态。
- daemon 拥有 Session、Incarnation、Approval、EventLog 和 WorktreeLease。
- 中继不拥有领域状态。

## 协议与通信

控制面接口用 ConnectRPC：

- 浏览器、React Native 和 Go 都能调用。
- 不依赖 HTTP/2、gRPC-Web 代理或消息队列。
- 请求和响应由 Protobuf 生成，协议变更可检查。

节点连接分两类：

1. 普通查询和控制命令走节点 NodeService（本地 Unix socket 或经直连/中继的 TLS+Noise HTTP/2 通道）。
2. 终端输出走二进制帧。帧头只包含流 ID、序号和加密标志，载荷加密后转发。

中继网关不解析 Protobuf 业务内容。它只读取路由所需的连接 ID、帧长度和流类型。

## SuperBot 实现方式

MVP 不引入 LangGraph、Temporal 或外部工作流引擎。SuperBot 使用 Go 显式状态机、SQLite 事务和 outbox：

- 每个工单保存目标、当前计划、里程碑、监督状态、预算和下一次检查时间。
- 每轮 reconcile 读取已授权事件和工单状态，产生零个或多个受约束命令。
- 命令先落库，经过权限、预算和策略检查，再交给控制面或节点执行。
- 模型建议、规则判定、授权来源和结果分别保存，不能用模型判断替代权限检查。
- 没有可用本机 Agent/模型时，确定性提醒和人工操作继续工作。

等规则复杂到需要跨天等待、补偿和可视化运行历史时，再评估 Temporal。首版的持久状态和恢复依靠 SQLite 足够。

## 首轮技术验证

在写第一个 change 的规格前，做七个小验证：

1. **Wails 桌面基线**：在 macOS、Linux、Windows 启动 Wails，加载 React 页面、xterm.js 和 diff 视图，调用 Go 绑定方法，记录空闲内存和交互延迟。
2. **daemon 最低能力**：用 `go-pty` 在 Unix PTY 和 Windows ConPTY 启动一个子进程，用 `modernc.org/sqlite` 写事件，模拟崩溃后从 SQLite 恢复租约。同时记录 SQLite 写入吞吐和内存，判断纯 Go 驱动是否满足个人与小团队场景。
3. **Go 到移动端加密互通**：Go daemon 与 React Native 客户端完成 X25519 双向认证、加密往返和 10 秒终端流。测试移动端内存和 CPU。
4. **真实 Agent 闭环**：用 Codex app-server 完成启动、审批、另一端批准、继续、停止和恢复，确认控制不依赖终端文本解析。
5. **SSH 引导闭环**：桌面 Go 后端用 `ssh -G` 解析已有别名连接一台干净 Linux 或 macOS 主机，安装 daemon、领取单次票据、完成节点登记和运行时健康检查，再关闭 SSH 确认节点仍经直连或中继在线。
6. **局域网多机发现与降级**：桌面 Go 后端用 mDNS 发现两台已配对节点，手机端用平台发现模块验证；关闭创建者电脑后仍能直连其他节点。禁用组播或模拟 AP 隔离时，5 秒内按 Tailscale → 局域网（mDNS、二维码/邀请、控制面目录端点提示、缓存端点）→ 中继降级并准确显示路径。
7. **本机 Agent 模型探测与选择**：在已配置模型的 Codex、Claude Code、OpenCode 环境中验证官方接口能回报本机已装 Agent、可用性与已配置模型标签，且不读取密钥；SuperBot 只从可用组合中选择，目标模型移除或 CLI 不可用时同节点回退或暂停提示，不直接调用 Provider API。

如果 Wails 出现不可接受的问题，只替换桌面壳。加密组件不适配移动端，只替换加密客户端。只有中继在 2000 路连接测试下仍不满足目标，才考虑单独重写中继。Go 作为核心语言不变。

## 暂不引入

- Electron：内存和常驻运行时成本不符合桌面工具定位。
- Node 服务端：Go 已覆盖长期进程、协议服务和中继。
- Rust 核心：等到加密模块或中继出现实测瓶颈再抽取。
- PostgreSQL：单机控制面先用 SQLite。需要多副本时再迁移。
- Redis、Kafka、NATS：MVP 使用 SQLite outbox 和 WebSocket。
- Temporal：先把 SuperBot 状态机做清楚。
- Kubernetes、微服务、服务网格：三个 Go 二进制已足够清晰。
- 容器沙箱：首版使用本地 worktree，后续再接入。
- 账号服务与 OIDC/SSO：MVP 使用本地 Space 和设备密钥，不搭建身份提供商。
- lemonade 自建模型 Provider/密钥管理：不接管模型凭据，不建模型网关、密钥存储或跨节点同步服务；完全沿用本机 Agent 配置。
- 强中心会话 hub：继续节点直连优先、中继兜底。

## 已确认基线与后续验证

1. 采用 Go 核心、Wails 3 桌面和 Expo/React Native 移动端组合。
2. 采用 Protobuf 生成类型，ConnectRPC 承载控制面与节点 NodeService API；远程节点经 TLS+Noise 上的 HTTP/2，WebSocket 仅用于中继隧道复用。
3. 七项技术验证不集中在规划前执行，按路线放入对应 change 的规格批准后实施与验收。
4. Space 默认由桌面内嵌控制面提供个人零配置；长期多端在线推荐同一二进制部署到常开主机、NAS 或 Docker Compose。
