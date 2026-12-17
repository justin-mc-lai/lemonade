# Tasks

## 1. 规格与对齐

- [x] 1.1 完成 proposal/design/spec 与 `docs/app/verification/desktop-workbench/prd-traceability.md` 全文一致性自检，确认范围只含桌面工作台、无 UI 代码、无 roadmap/approval/代码/生成文件改动
- [x] 1.2 `openspec validate desktop-workbench --strict` 通过；`python3 scripts/openspec_gate.py --repo . --no-validate` 在 roadmap 仍为 `planned` 时实测通过（门禁跳过 planned 行），记录真实输出且不修改 roadmap
- [x] 1.3 计算并保存契约 hash（与 `scripts/openspec_gate.py::sha256_change` 同算法，排除 `tasks.md` 与 `.openspec.yaml`）

## 2. 独立评审与自动批准（规格冻结后）

- [x] 2.1 独立 verifier 终审冻结规格包：只把 blocker 和 major 判为阻断，minor 记录不阻断、不触发额外返修轮次；审查覆盖需求、场景可验证性、跨产物一致性、与 change 1–4 契约冲突、任务可执行性
- [x] 2.2 终审 PASS 后把结论写入 `docs/app/verification/desktop-workbench/spec-review-2026-12-17-round1.md`，记录 reviewer id、verdict、blocker/major/minor 数与证据命令输出
- [x] 2.3 按项目自动批准流程绑定契约 hash，记录 `mode=automated`、`human_approved=false` 与 evidence 指针；不伪造 `human_approve`，不代签人工批准；approval 行由主 agent 在独立审查后写入，本规格阶段不创建 approvals 文件

## 3. 共享视图模型与后端绑定骨架

- [x] 3.1 新增 `cmd/lemonade-desktop/main.go` 作为 Wails 3.1 启动入口，只做初始化与启动，不写业务规则；验证 `go build ./cmd/lemonade-desktop/...`
- [x] 3.2 新增 `frontend/desktop/` 最小结构（Wails 配置、React 19 + Vite + TypeScript 固定版本、`src`、`backend`、`e2e`），不引入 Electron/Node 常驻服务；验证 `npm --prefix frontend/desktop run build` 成功
- [x] 3.3 在 `frontend/desktop/backend` 以 Go 类型定义 `WorkbenchView`、`SessionDetailView`、`next_action`、状态字典、术语/文案表并导出为 TypeScript 类型；验证类型生成或镜像检查脚本通过且前端不维护第二套字段定义
- [x] 3.4 后端绑定只依赖 `internal/client`、`internal/domain`、`internal/keystore` 与桌面缓存包；用依赖方向测试或 `go list -deps` 断言不导入 Wails 到 `internal/domain`

## 4. 视图构建与状态机

- [x] 4.1 实现缓存优先读：启动时加载最后已知视图并标记 `stale`，再通过 `client.Control.GetDirectorySnapshot` 与 `client.Node` 的会话/Agent/Workspace/Approval 读请求刷新；验证 Go 测试覆盖 stale → fresh 与刷新失败保留缓存
- [x] 4.2 实现统一状态映射：签名读失败按稳定错误码映射 `offline`/`unsupported`/`failure`/`stale`，并选择一个唯一 `next_action`；验证 Go 测试断言每一步用户可见状态与下一步，不测试内部函数调用
- [x] 4.3 实现命令状态机：提交后 `in_progress`，只有节点结果或确认事件后转 `success`；审批在 `approval.resolved` 与执行结果前不显示已批准；验证 Go 测试覆盖迟到/重复结果不改变状态

## 5. 首屏与会话详情 UI

- [x] 5.1 实现工作台首屏：目标、进展、风险、唯一下一步、授权节点与 Agent/模型标签；验证 Playwright 断言首屏四要素与唯一主操作
- [x] 5.2 实现会话详情：终端、文件树、diff 预览；无结构化能力时显示不支持；只读会话无控制按钮；验证 Playwright 断言各区域与不支持/只读状态
- [x] 5.3 实现统一状态组件与折叠诊断：默认视图无内部术语，诊断区脱敏；验证 Playwright 断言默认 DOM 不含 node_id/endpoint/worktree/租约/密钥字样
- [x] 5.4 实现无障碍与视觉 tokens：键盘可达、焦点可见、状态文字或图标、减少动态效果；验证 Playwright 键盘遍历与状态非颜色唯一断言，对比度检查通过

## 6. 指令与审批闭环

- [x] 6.1 实现发送 prompt、暂停、恢复、批准/拒绝为 `client.Identity.SignedCommand`，沿用签名、幂等键、有效期与角色校验；验证 Go 测试断言命令载荷与幂等键、失败路径稳定错误码
- [x] 6.2 实现 ≤ 2 步审批与暂停交互；验证 Playwright 从会话详情进入并完成提交，且成功显示以节点结果为条件

## 7. 端到端与验证收口

- [x] 7.1 真实桌面进程或构建后 WebView 页面 E2E：零账号首启、多机总览、会话详情、指令/审批、离线/过期/不支持状态；保存截图与断言输出
- [x] 7.2 浏览器依赖不可用时回退到仓库已有 CLI 驱动 E2E：经绑定命令驱动同一 view model，覆盖首启、空、离线、审批和资源边界；在证据中记录回退原因与真实命令输出
- [x] 7.3 全量验证：`GOPROXY=off go test -race -count=1 ./...`、`go vet ./...`、`go build ./...`、`openspec validate desktop-workbench --strict`、`python3 scripts/openspec_gate.py --repo . --no-validate`，保存真实命令与输出
- [x] 7.4 保存验证证据到 `docs/app/verification/desktop-workbench/`，按真实验结果由主 agent 更新 roadmap 为 `verified`；本规格阶段不修改 roadmap
- [x] 7.5 由主 agent 单独提交到 `feat/lemonade-mvp`；不归档、不合并 main、不做生产发布

## Workflow follow-up

- 规格阶段只产出规格包与对齐矩阵，不实现 UI 代码、不写 approval、不改 roadmap、不提交。
- 实现完成并验证后只追加真实验证证据，不代写 `human_approve`；状态回写以独立 verifier 评审与真实验证结果为准。
- 归档、主规格同步、合并主分支和生产发布不在本 change 自动执行范围内。
