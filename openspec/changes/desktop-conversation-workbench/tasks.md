# Tasks

## 1. 规格与基线

- [x] 1.1 核对真实代码、既有 change 1–10 契约与本机 CLI（claude/opencode/codex）能力，记录真实能力依据与阻塞假设（`design.md` 能力依据表、`docs/app/verification/desktop-conversation-workbench/verification.md`）。 证据：`design.md` 能力依据表、`docs/app/verification/desktop-conversation-workbench/verification.md` 第 1 节、`evidence/cli-baseline.txt`。
- [x] 1.2 完成本 change 的 proposal、design、spec、追溯文档并通过 `openspec validate desktop-conversation-workbench --strict` 与 `python3 scripts/openspec_gate.py --repo . --no-validate` 计划门；原始输出写入 `docs/app/verification/desktop-conversation-workbench/spec-validation.md`。 证据：`docs/app/verification/desktop-conversation-workbench/spec-validation.md`、`spec-validate.txt`、`spec-gate.txt`（EXIT=0）。
- [x] 1.3 独立 verifier 子代理只读评审规格并输出最终评审记录 `docs/app/verification/desktop-conversation-workbench/spec-review-2026-12-21-r3-final.md`；仅在 PASS 后按仓库规则写入自动批准记录（`mode=automated; human_approved=false`，不伪造人工批准）。 证据：`spec-review-2026-12-21-r3-final.md`（PASS，冻结哈希 `2a952f8d...`）、`openspec/approvals/desktop-conversation-workbench.tsv`（`mode=automated; human_approved=false`）。
- [x] 1.4 保留工作区已有 Wails 3.1 + 系统 WebView 改动为桌面壳基线，确认未覆盖或丢弃（`cmd/lemonade-desktop/{main.go,wails.go,wails_test.go}`、`go.mod` 固定 v3.1.0）。 证据：`cmd/lemonade-desktop/{main.go,wails.go,wails_test.go}`、`go.mod` 固定 `github.com/wailsapp/wails/v3 v3.1.0`；`go test ./cmd/lemonade-desktop` 通过。

## 2. 桌面后端真实视图与已有会话

- [x] 2.1 扩展 `AgentView`/`SessionView`/`SessionDetailView` 类型与 `ClientAdapter` 映射：真实探测元数据（`version/installed/availability/model_selection/restrictions/models[].id,display_name,is_default`）、能力白名单去内部前缀、已有会话标题/摘要/模型/事件数/只读/恢复支持、`session_notices` 透出按适配器错误、受管会话经签名 `GetSession` 去重（失败保守不隐藏）、不透明 `detail_key`。 证据：`frontend/desktop/backend/workbench_contract_test.go`、`client_adapter_test.go`；真实 `evidence/api-workbench.json`（3 Agent 探测、204 会话、session_notices）。
- [x] 2.2 实现已有会话签名详情读取 `GetObservedSession` 并经可选 `ObservedDetailSource` 接入 `Builder.BuildSessionDetail`，映射真实事件时间线 `observed_events`/`observed_session`/`detail_status`/`detail_note`/`next_action`，保持无写控制与未支持的终端/文件/diff；失败返回 200 安全失败视图。 证据：`workbench_contract_test.go`（`TestBuildSessionDetailObservedEventsAndReadOnly`、`TestBuildSessionDetailFailureReturnsSafeView`）；真实 `evidence/api-session-detail-1..5.json`。
- [x] 2.3 扩展 `ClientAdapter`/`Builder` 节点解析：`ResolveAgentNode`（按 Agent 能力选 Codex 启动节点）、`ResolveObservedSessionNode`（已有会话节点与 `restore_supported`）、`ResolveSessionNode`（受管会话 + 只读拒绝）；HTTP 命令层拒绝客户端 `node_id`。 证据：`workbench_contract_test.go`（`TestHTTPCommandsRejectClientNodeIDAndObservedWrites`、`TestBuilderResolversUseAuthoritativeFallbacks`）；真实 `evidence/api-failure-paths.json`。
- [x] 2.4 为视图映射、能力白名单、只读标记、去重（成功/失败保守）、per-adapter 错误、事件详情、读取失败/离线降级补 Go 单元测试并真实通过。 证据：`go test ./frontend/desktop/backend/ -count=1` 通过；`evidence/go-test.txt`。

## 3. 真实命令面、工作区绑定、工单目录与审批

- [x] 3.1 扩展 `CommandRequest`/`CommandService` 支持 `start_session`（仅 Codex，校验 `sandbox`/`approval_policy`/探测模型 ID，场景带 `lemonade_workspace.mode=session`）、`import_session`（仅 `restore_supported=true`，目标空/前置条件零，场景带 `mode=observed`）、`stop`/`interrupt`，保持签名、幂等、权威结果轮询、`CommandResult.session_id`/`reason_code`；失败后 `retry` 递增生成新命令 ID；未知结果不伪造成功。 证据：`workbench_contract_test.go`（`TestCommandPayloadsForStartImportStopInterrupt`、`TestCommandRetryMakesNewIDAndFailureIsNotReEnqueued`、`TestCommandStartCapturesNodeSessionID`）；真实 `evidence/codex-*.json`。
- [x] 3.2 节点运行时新增 additive `resolveSuperbotScenario` 模式 `session`/`observed`：拒绝调用方 `cwd`、严格字段与枚举校验、在 `workspace_root/sessions/<spaceShort>/<commandID>` 分配 `0700` 无符号链接隔离目录并注入 `cwd/sandbox/approval_policy`；`handleSessionRestoreTx` 接入绑定；保留 `draft`/`attempt`/raw 场景行为；stop 清理空目录；补 runtime 测试。 证据：`internal/runtime/session_binding_test.go`（隔离目录分配、非法输入、符号链接、observed restore）；真实 `/tmp/lemonade-dcw-outside.txt` 与 stop 后目录清理记录。
- [x] 3.3 实现控制面签名工单目录/详情/证据/attempt 读取（`ticket_list` 目标为 Space ID）、不透明 key 映射、`GET /api/goal-review?key=` 切换与未知 key 404、五类真实证据（不泄露 RepoID）、交付安全摘要、证据错误透出、待审批经 attempt→快照聚合与不透明动作句柄/快照失败降级、`review_accept` key 绑定与状态/错误码映射；保持无 key 兼容与 `new_ticket`。 证据：`workbench_contract_test.go`（`TestTicketCatalogUsesOpaqueKeysAndRealEvidence`、`TestTicketEvidenceReadFailureSurfacesAndKeepsSummary`、`TestTicketApprovalsFromSnapshotAndHandleDegrade`、`TestTicketReviewAcceptKeyBindingAndErrors`）；真实 `evidence/api-goal-review.json`。
- [x] 3.4 工作台/工单响应报告 `schedule_state=unsupported` 与说明；诊断允许字段与脱敏规则；既有添加机器、SuperBot 接口保持可用且不泄露内部对象。 证据：`viewmodel.go`/`app.js` 的 `schedule_state`/`schedule_note` 与诊断映射；真实 `evidence/api-workbench.json`；`ssh_bootstrap_test.go` 通过。
- [x] 3.5 为命令编码/校验/只读拒绝/模型 ID/retry、节点路由、工单目录安全字段、五类证据、证据错误、审批句柄与降级、评审验收失败路径补 Go 测试并真实通过。 证据：`go test ./frontend/desktop/backend/ ./internal/runtime/ -count=1` 通过；`evidence/go-test.txt`。

## 4. 方案 B 生产 UI

- [x] 4.1 用深色方案 B 替换 `frontend/desktop/src/{index.html,app.css,app.js}` 并同步到 `backend/assets/`：左侧导航、对话主线（SuperBot 真实接口）、右侧工单/会话上下文、中间详情切换；移除原型切换器与全部静态示例；保留 `superbot_ui_test.go` 与 `ticket_control_test.go` 要求的 DOM/脚本契约及安全断言。 证据：`frontend/desktop/src/{index.html,app.css,app.js}` 与 `backend/assets/` 同步；`workbench_ui_test.go`（`TestWorkbenchUISourceMatchesEmbeddedAssets`、`TestWorkbenchUIHasNoPrototypeSamplesOrDemoLogic`）；`superbot_ui_test.go`、`ticket_control_test.go` 通过。
- [x] 4.2 实现真实工单摘要/详情、里程碑、五类证据、交付、真实待审批操作、评审验收（带 key）与下一步；主界面不显示内部 ID/术语。 证据：`app.js` 工单/证据/审批/验收/下一步真实接口；真实浏览器 `evidence/browser-check.log`（`11-goal-review.png`）；真实 `evidence/api-goal-review.json`。
- [x] 4.3 实现真实会话列表/详情（已有只读事件时间线、受管控制与审批、导入仅对 `restore_supported` 启用并反馈真实结果、`session_notices` 说明）。 证据：`app.js` 会话列表/详情/导入/审批；真实浏览器 `evidence/browser-check.log`（observed 只读详情、managed 恢复/停止、`03-session-observed-detail.png`、`03b-session-managed-detail.png`、`03c-session-managed-running.png`）。
- [x] 4.4 实现真实 Agent 能力视图与模式面板：Claude/OpenCode 只读模式禁用标未接入；Codex 沙箱/审批策略真实 `start_session` 参数、高风险二次确认、启动/未登录禁用与失败说明；定时任务只读未接入。 证据：`app.js` 模式面板；真实浏览器 `evidence/browser-check.log`（Claude 5 项/OpenCode 2 项禁用标未接入、Codex 可选、高风险确认聚焦取消与 Escape 取消、`05`–`10` 截图）。
- [x] 4.5 实现折叠诊断（安全字段与最近刷新）、添加机器、可访问性（图标+文字、ARIA、Escape/焦点）、1440×980 无横向溢出与 0 JS 异常。 证据：`app.js` 诊断折叠/添加机器/焦点处理；真实浏览器 `evidence/browser-check.log`（`13-diagnostics-expanded.png`、无溢出 1440/1440、0 JS 异常）。

## 5. 自动化测试与真实本地验收

- [x] 5.1 更新/新增生产 UI 资产测试：禁止原型静态示例/假成功/Provider/密钥/密码/主界面内部术语，断言真实接口、只读/未接入/确认/折叠诊断/关键 DOM 契约；保留既有 Wails 与嵌入资产约束。 证据：`frontend/desktop/backend/workbench_ui_test.go` 新增并通过；既有 `superbot_ui_test.go`、`ticket_control_test.go`、`ssh_bootstrap_test.go` 通过；`evidence/go-test.txt`。
- [x] 5.2 运行全部 `go test ./...`、`go vet ./...`、离线 `go build ./...`、Wails 生产构建（见 `frontend/desktop/README.md`）、`go mod verify` 与既有 e2e，修复真实失败直到通过并保存输出到 `verification.md`。 证据：`evidence/{go-test,go-vet,go-build,go-mod-verify,wails-production-build,e2e}.txt`，全部退出码 0；`verification.md` 第 5 节。
- [x] 5.3 用真实 Chrome CDP 驱动生产桌面 `-web`：验证方案 B 布局、会话与工单切换、只读边界、模式禁用与 Codex 高风险确认、导入反馈、定时任务未接入、审批/命令真实结果、诊断折叠、无溢出、0 JS 异常，保存日志与截图到 `docs/app/verification/desktop-conversation-workbench/`。 证据：`scripts/desktop-workbench-browser-check.mjs` 真实运行 `SUMMARY 39/39 checks passed`；`evidence/browser-check.log`、`evidence/screenshots/`（15 张）。
- [x] 5.4 启动真实本地 Space 与节点 daemon（desktop `-web` 零账号自举内嵌 control/node 或等价的真实本地控制面+节点进程），接入本机 claude/opencode/codex，按 `verification.md` 采集真实 `/api/workbench`/会话详情/日志/截图；尝试真实 Codex 受管启动与指令审批路径，真实记录成功或未登录等阻塞，不用 mock 冒充通过。 证据：真实本地 Space/节点启动日志 `evidence/desktop-web.log`；真实 API 与 Codex 受管闭环 `evidence/api-*.json`、`evidence/codex-*.json`；CLI 原文 `evidence/cli-baseline.txt`；`verification.md` 第 1–4 节。
- [x] 5.5 更新验证文档与决策日志 `.audit/desktop-conversation-workbench.tsv`，复核 tasks 勾选项均有可复跑命令/证据路径；按仓库规则提交实现 commit（不归档、不合并 main、不发布）。 证据：本文件勾选、`verification.md` 第 7 节、决策日志 `.audit/desktop-conversation-workbench.tsv`；实现 commit 见 `git log`（不归档、不合并 main、不发布）。

## 验证命令索引

- 规格：`openspec validate desktop-conversation-workbench --strict`、`python3 scripts/openspec_gate.py --repo . --no-validate`
- Go：`go test ./...`、`go vet ./...`、`GOPROXY=off go build ./...`、`go mod verify`、Wails 生产构建命令见 `frontend/desktop/README.md`
- E2E：`go test ./tests/e2e/...`
- 浏览器与真实本机验收：命令、证据目录与判定标准见 `docs/app/verification/desktop-conversation-workbench/verification.md`
