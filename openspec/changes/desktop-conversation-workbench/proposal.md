# Proposal

## Why

方案 B 桌面 UI 原型已经证明“对话主线 + 右侧工单/会话上下文 + 中间详情”的深色工作台形态适合 Lemonade，但原型数据全部是静态示例。当前生产工作台仍是浅色卡片式旧界面，存在以下真实缺口：

- 已有会话列表只有摘要，桌面端没有调用节点已有的 `GetObservedSession`，真实 Claude Code、OpenCode、Codex 已有会话的标题、模型、事件时间线无法展示。
- Agent 探测结果中的版本、安装状态、可用性原因、restrictions、model_selection 没有进入桌面视图，UI 无法真实说明不同 Agent 的能力边界。
- 桌面命令层只支持发送指令、暂停、恢复、审批，无法从 UI 真实启动 Codex 受管会话、导入可恢复的已有 Codex 会话、停止会话；Codex 适配器已有的 `sandbox` / `approval_policy` 配置没有真实入口。
- 工单视图只围绕单个内存中的当前工单，无法从控制面 `ticket_list` 真实读取工单摘要列表、切换详情、展示里程碑、关联审批与证据。
- 原型里的定时任务开关、Claude Bypass / OpenCode Plan-Build 切换没有真实后端能力；若照搬会成为假控制。

本 change 把方案 B 作为生产默认界面落地，并把展示所需的真实数据链路、真实 Codex 受管控制、真实只读已有会话详情与真实工单目录补齐；没有后端能力的部分必须显示“未接入”而不是假开关。

## What Changes

- 生产 UI 改为方案 B 深色对话中心：左侧窄图标栏、中间 SuperBot 对话与详情区域、右侧工单摘要/当前工单与会话列表。保留目标输入、草案确认、澄清回答、提醒、Next action、添加机器、诊断折叠等既有能力。所有生产视图数据来自 `/api/workbench`、`/api/session-detail`、`/api/goal-review`、`/api/superbot` 等真实后端接口；删除原型示例数据，不在生产资产中硬编码示例会话、假成功或假审批。
- 桌面视图模型扩展：
  - `AgentView` 增加 `version`、`installed`、`model_selection`、`restrictions`、`unavailable_reason`（中文用户词汇）与 `models`（每项 `id`、`display_name`、`is_default`；`id` 是启动参数，`display_name` 是显示标签）；`model_labels` 保留为显示名列表。能力列表仅暴露白名单能力名，节点标识前缀不进入响应。
  - `SessionView` 增加 `title`、`event_count`、`restore_supported`、`read_only`、`detail_key`（不透明详情句柄）；已有会话的只读标记、标题、摘要、模型、更新时间、事件数与恢复支持来自节点 `ObservedSessionView`；`summary` 在受管会话为空字符串，在已有会话为节点报告摘要。受管与已恢复会话的去重由桌面后端经签名 `GetSession` 读取受管会话的 `observed_source`/`native_session_ref` 判定，不依赖 `ListManagedSessions` 返回原生引用。
  - `SessionDetailView` 增加 `observed_events` 时间线、`observed_session` 元数据、`detail_status` 与 `detail_note`；已有会话详情经签名 `GetObservedSession` 读取真实归一化事件，终端/文件/diff 仍保持 `unsupported` 并说明请在本机 CLI 查看，不伪造内容。
  - 新增 `/api/goal-review` 工单目录与选中工单：通过签名 `ticket_list`（目标为 Space）、`ticket`、`evidence`、`attempt` 读取真实工单，返回安全摘要（不透明 key、标题、目标、状态中文词、里程碑进度、下一步）和选中详情；补充里程碑、五类真实证据、交付摘要、来自真实受管会话快照的待处理审批与唯一下一步。保留原有无 key 行为与评审验收写入；`review_accept` 带 key 时后端按该 key 读取并校验状态 `review` 与证据摘要，不依赖可变当前选择。
- 桌面命令面扩展（全部经既有 `CommandService` 签名、幂等、节点权威结果确认）：
  - `start_session`：仅对声明 `session.start` 的真实节点 Agent 发起 `session.start`；Codex 可带经验证的 `sandbox`（`read-only`/`workspace-write`/`danger-full-access`）、`approval_policy`（`on-request`/`never`）以及可选已探测模型 `id`；场景带节点侧 `lemonade_workspace.mode=session` 绑定，由节点在 `workspace_root` 下分配隔离目录并注入 `cwd`，桌面不传路径；其他适配器返回 `unsupported_capability`。
  - `import_session`：仅对节点报告 `restore_supported=true` 的已有会话发起 `session.restore`，目标会话与前置条件为空，场景带节点侧 `lemonade_workspace.mode=observed` 绑定，由节点经适配器只读解析原会话工作目录，桌面不传路径；Claude Code/OpenCode 当前不支持恢复，返回 `unsupported_capability`，UI 不提供可点击的假导入。
  - `stop`、`interrupt`、`pause`、`resume`、`send_prompt`、`approve`、`reject`：按节点能力与状态机执行，审批只在节点快照返回的待审批项上操作。
- Agent 能力与模式可视化：
  - 数据源为真实探测结果（本机 CLI 版本、availability、capabilities、restrictions、models）。Claude Code / OpenCode 当前适配器仅 `history.discover` + `probe` 且 restrictions 含 `read_only_observation`；其模式选项作为只读说明展示并标注“未接入”，不得改变会话或伪造启用状态。
  - Codex 适配器声明 `session.start`、`session.send_prompt`、`session.pause`、`session.resume`、`session.stop`、`session.interrupt`、`approval.intercept`、`history.discover`、`probe`，UI 的沙箱/审批选择作为新启动受管会话的真实 `session.start` 配置传入，风险选项必须二次确认；对已在运行的受管会话明确说明“启动时确定，新建会话生效”，不伪造实时热切换。
  - 定时任务：当前仓库无调度后端，UI 展示只读“定时任务尚未接入”状态和原因，不提供切换开关；后续接入需另立规格。
- 真实本地验收与测试：新增 Go 单元/集成测试覆盖视图映射、已有会话详情、命令编码与节点路由、工单目录、失败/只读/离线/未授权路径；扩展真实本地浏览器 CDP 检查驱动方案 B 所有关键交互；启动真实本地 Space/节点 daemon 与真实 CLI 验证 Claude Code 已有会话展示、OpenCode 探测/空列表真实状态、Codex 探测与真实受管启动/指令/审批路径；若 CLI 未登录或模型不可用则记录真实失败与阻塞，不用 mock 声称通过。保留现有全部 Go 测试、vet、离线构建、Wails 生产构建、mod verify、e2e。

## Capabilities

### New Capabilities

- `desktop-conversation-workbench`：方案 B 桌面生产界面、真实已有会话只读详情、Agent 能力与模式/权限真实边界、真实 Codex 受管会话控制与审批闭环、真实工单目录/详情、真实不可用定时任务状态、已有会话导入规则、离线/失败/授权/只读/恢复路径及验收证据要求。

### Modified Capabilities

- 无。既有 change 1–10 冻结的节点命令类型与字段、工单状态机、SuperBot 授权与离线门、移动端只读边界均不修改；本 change 在桌面后端消费既有节点/控制面签名读与命令契约，并在 UI 层落地，仅在节点侧新增 additive 的受管会话场景绑定模式（`session`/`observed`），不改变既有 `draft`/`attempt`/无绑定场景行为。

## Impact

- 生产代码：`frontend/desktop/backend/{types.go,viewmodel.go,session_detail.go,client_adapter.go,commands.go,http.go,ticket_view.go,ticket_http.go,ticket_control.go}` 及新增必要实现文件；节点侧新增受管会话工作区绑定模式（`internal/runtime`、`internal/domain` 必要 additive 改动）；`frontend/desktop/src/{index.html,app.css,app.js}` 并同步到 `frontend/desktop/backend/assets/`；必要时 `cmd/lemonade-desktop/main.go` 接线。
- 测试与证据：`frontend/desktop/backend/*_test.go`、`internal/localapi/*_test.go`、新增真实浏览器检查脚本与 `docs/app/verification/desktop-conversation-workbench/` 证据。
- 保留工作区已有 Wails 3.1 未提交改动作为桌面壳基线，不覆盖或丢弃。
- 文档与流程：新增 change 规格、严格校验、独立 verifier 评审与自动批准记录（不写人工批准），实现完成后记录验证证据并更新任务清单。
