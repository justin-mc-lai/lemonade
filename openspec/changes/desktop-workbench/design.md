# Design

## 先定数据形状

本 change 只新增客户端层，核心是先把面向用户的视图数据形状固定，再让后端填充、前端渲染。依赖方向是 `frontend/desktop` 前端 → Wails Go 绑定 → `internal/client` → 既有 proto/签名/传输；业务真相不进入桌面。

`WorkbenchView`（Go 绑定返回，前端只读渲染）字段固定：

- `generated_at`、`freshness`（`fresh`/`stale`/`offline`）、`next_action`（`id`、`kind`、`label`、`target`、`enabled`、`reason_code`）。
- `goal`、`progress`、`risk`：用户在目标上的摘要文本与结构化进度，来自控制面投影；本 change 不创建或推进目标工单（change 8/10），只读取已存在的摘要或从会话/节点状态派生只读展示，不伪造进度。
- `nodes[]`：用户词汇的机器条目，含 `node_id`、`display_name`、`connection`（`direct_lan`、`tailscale`、`relay`、`offline`、`unknown`）、`last_seen`、`reachable`、`agents[]`、`sessions[]`。
- `agents[]`：`name`、`available`、`status`、`model_labels[]`（字符串标签，来自节点探测）、`capabilities[]`、`unavailable_reason`；`models` 只有用户已配置的标签，没有密钥字段。
- `sessions[]`：`session_id`、`adapter`、`model_label`、`state`、`capabilities[]`、`is_observed`、`summary`、`node_id`、`updated_at`、`capability_notes[]`。
- `next_action` 是唯一主操作，字段 `kind`（`send_prompt`/`resolve_approval`/`retry`/`configure_native_agent`/`view_diagnostics` 等）、`target` 与用户可读标签；一屏只允许一个主操作。
- `status` 字典与文案是桌面和未来移动端共享的单一来源：`loading`、`empty`、`offline`、`in_progress`、`success`、`failure`、`stale`、`unsupported`；每种状态同时带文字与图标，颜色只加强不单独传意。

`SessionDetailView` 字段固定：`session`、`terminal`（按区间分页的终端行游标）、`file_tree`（文件/目录路径与状态，不含绝对路径）、`diff_preview`（新增只读 diff 读请求返回的 hunks 摘要与内容引用）、`approvals[]`、`capabilities[]`、`diagnostics`。`diagnostics` 只在“连接详情/诊断”折叠区出现，含连接路径、端点提示、公钥指纹、协议/发现状态、票据/租约/worktree 内部术语与脱敏错误码。

`WorkbenchView` 与状态字典、术语表、文案表在 Go 后端定义并由绑定导出为 TypeScript 类型；前端不维护第二套字段定义，不手写状态文案。

## 依赖方向与边界

- `frontend/desktop/src` 只渲染绑定返回的视图数据、调用绑定命令，不拼装 protobuf、不处理签名、不读取本机密钥、不直接访问终端/Git/模型配置。
- `frontend/desktop/backend` 是 Wails 绑定层，只依赖 `internal/client`、`internal/domain`、`internal/keystore` 与新增的桌面缓存包；它把 `client.Control` 与 `client.Node` 的签名读/命令结果映射为 `WorkbenchView`/`SessionDetailView`，把用户操作映射为 `client.Identity.SignedCommand`。签名、权限、撤销、有效期和幂等键沿用既有 domain 函数，不在桌面重写。
- `internal/client` 继续是唯一客户端 SDK。桌面在需要时给它增加只读方法（如 `GetDiff`、`GetFileTree`），这些方法走与既有 `GetWorkspace`/`GetSession` 相同的 `ReadRequest` 签名授权，不改变既有 RPC 行为。
- 节点 daemon 仍是 Session、SessionIncarnation、Approval、事件、终端内容与 worktree 的唯一所有者；桌面只保存最后已知视图缓存、草稿和设备密钥，不保存权威状态。
- 控制面继续拥有身份、授权、目标工单、Attempt 与 SuperBot 状态。桌面不写业务表，不直接调用 Provider，不读取或显示模型密钥。

## 模块与最小结构

仓库当前没有 `frontend/`。本 change 新增最小结构，不建冗余层：

```text
frontend/desktop/
  wails.json                     # Wails 3.1 绑定与前端入口配置
  package.json                   # React 19 + Vite + TypeScript 固定版本
  src/
    main.tsx
    app/Workbench.tsx            # 首屏：目标/进展/风险/唯一下一步
    app/SessionDetail.tsx        # 终端 / 文件树 / diff 预览 / 审批
    app/StatusView.tsx           # 统一状态组件（loading/empty/offline/...）
    app/Diagnostics.tsx          # 折叠诊断
    model/types.ts               # 由后端生成或镜像的共享类型
    model/tokens.ts              # 语义色、字号、间距、动效 tokens
  backend/
    app.go                       # Wails 绑定入口，只做组装
    viewmodel.go                 # WorkbenchView/SessionDetailView 构建
    commands.go                  # 发送指令、审批、暂停/恢复的签名命令封装
    cache.go                     # 最后已知视图缓存（无正文全文/无密钥）
  e2e/
    workbench.spec.ts            # 浏览器驱动的行为断言
cmd/lemonade-desktop/main.go     # Wails 应用入口，只初始化与启动
```

Wails 不满足要求时按 `docs/app/tech-stack.md` 先切 Wails v2，再评估 Tauri；本 change 的视图模型和验证契约不依赖具体壳实现，切换只替换 `frontend/desktop/backend/app.go` 与启动入口。

## 视图构建与状态机

`viewmodel.go` 按固定顺序构建视图，避免前端分支重复：

1. 读取缓存目录作为最后已知视图，标记 `stale=true`。
2. 通过 `client.Control.GetDirectorySnapshot` 与 `client.Node` 的会话/Agent/Workspace/Approval 读请求拉取当前数据；每个读请求都有签名、Space、角色、节点范围、撤销、有效期校验。
3. 把成功结果合并进视图并清除 `stale`；读失败按稳定错误码映射为 `offline`/`unsupported`/`failure`，保留最后已知视图并给出一键下一步。
4. 按共享状态字典选择一个 `next_action`；读数为空用 `empty`，路径不可达用 `retry`/`view_diagnostics`，无可用模型用 `configure_native_agent`。

状态转换只在后端发生：命令提交后视图标记 `in_progress`，只有拿到节点的 `command.completed`/确认事件或读回权威状态才转 `success`；审批只在收到 `approval.resolved` 与执行结果后才显示“已批准/已拒绝”。“批准已发送”不是“已批准”。

## 会话详情与 diff 读

终端、文件树和 diff 预览按会话与工作区按需读取，使用签名读请求与节点范围校验；后端把节点返回的相对路径、hunks 和内容引用映射为 `SessionDetailView`，不把绝对路径、原始 stderr 或密钥带入视图。只读 `ObservedSession` 不提供发送指令、审批或终止入口；受管会话只展示其 `capabilities[]` 声明支持的操作，不支持项显示 `unsupported` 状态、原因和下一步（在本机 Agent CLI 操作或查看诊断）。没有结构化 diff 能力时显示“此 Agent/工作区暂不支持预览”，不伪装成可靠的文件变更列表。

## 零账号、BYOK 与内部术语

首次启动直接进入工作台，不出现登录页或网络配置表单；本机 Space 初始化与设备密钥沿用 change 1。主界面与设置中不出现 Provider、API Key、模型密钥输入或连通性测试；已配置模型只作为节点上报的只读标签呈现，密钥本体不被读取、保存、测试或显示。主界面只使用用户词汇“机器、节点、会话、模型、设备、目标、进展、风险、下一步”；`node_id`、endpoint、Noise、mDNS、票据、租约、worktree、协议错误与堆栈只进入折叠诊断。

## 可访问性与视觉

使用集中视觉 tokens，颜色不单独传递状态，所有状态同时有文字或图标；支持系统减少动态效果；焦点顺序、键盘操作、标签与对比度满足 WCAG 2.1 AA。首屏只保留一个主操作，健康状态不堆状态卡和装饰图表，二次操作进入详情或更多。高风险、不可逆、权限、预算或范围变化必须显示影响、后果和撤销性，不能以极简为由隐藏；OS 级确认按系统规则处理。

## 验证策略

后端用 Go 测试检查视图映射、状态机、权限边界和缓存脱敏；前端用 Playwright 驱动构建后的桌面 WebView 页面做行为断言（首屏、空、离线、过期、审批、unsupported、无 Provider 入口、颜色非唯一状态、键盘可达）。真实桌面进程用 Wails 绑定的最小服务启动脚本验证；浏览器依赖不可用时用仓库已有 CLI 驱动 E2E（`tests/e2e`，通过绑定命令驱动同一 view model）作为替代，并在证据中说明原因。全量验证包含 `go test -race ./...`、`go vet ./...`、`go build ./...`、`openspec validate desktop-workbench --strict` 与 `python3 scripts/openspec_gate.py --repo . --no-validate`。
