# PRD 与真实能力追溯

- 需求来源：`.audit/ade-ui-prototypes/README.md`（方案 B 深化）、用户 2026-12-21 落需求任务、`lemonade.md` 桌面体验门槛、`docs/app/roadmap.md` C8 与 change 1–10 规格。
- 实现 change：`desktop-conversation-workbench`。
- Requirement 精确名称覆盖（11/11，missing=[]）：`方案 B 桌面壳与真实数据来源`、`Agent 探测元数据与能力边界可视化`、`真实已有会话列表与只读详情`、`真实 Codex 受管会话生命周期与审批闭环`、`已有会话导入与恢复能力边界`、`Agent 模式与权限控制真实性`、`真实工单目录、详情、证据、审批与下一步`、`定时任务真实未接入状态`、`授权、离线降级、失败恢复与诊断`、`极简 UX 验收指标`、`真实本地验收与可复跑验证`（11 个 requirement，全部覆盖）。

| 方案 B / 用户要求 | 规格条目 | 真实能力依据 | 实现落点 | 验证方式 |
| --- | --- | --- | --- | --- |
| 对话主线、目标草案/澄清/提醒 | 方案 B 桌面壳与真实数据来源；极简 UX 验收指标 | change 10 既有 `/api/superbot/*` | 生产 UI 对话区 + 既有 superbot 接口 | Go UI 测试、浏览器检查、既有 SuperBot e2e |
| 工单摘要与详情、里程碑、证据、审批、下一步 | 真实工单目录、详情、证据、审批与下一步 | 控制面 `ticket_list`（目标 Space）/`ticket`/`evidence`/`attempt`/`review.decide`；节点快照 `pending_approvals` | 桌面 ticket catalog + `GET /api/goal-review?key=` + 不透明动作句柄 + UI 详情 | Go 工单测试、浏览器检查 |
| 会话列表与详情 | 真实已有会话列表与只读详情；真实 Codex 受管会话生命周期与审批闭环 | 节点 `ListManagedSessions`/`ListObservedSessions`/`GetObservedSession`/`GetSnapshot`/`GetSession` | ClientAdapter + Builder observed detail + UI | Go 单元/集成测试、真实本机 API 验收 |
| 真实读取本机 Claude Code/OpenCode 已有会话 | 真实已有会话列表与只读详情 | claude `2.1.339`：`claude agents --json --all` 与 JSONL 可读；opencode `v2.4.3`：session list 当前 `[]`；仓库只读适配器 | 真实节点 daemon + 桌面 UI | 真实 `/api/workbench`、会话详情、截图、日志 |
| 真实 Codex 受管会话控制与审批 | 真实 Codex 受管会话生命周期与审批闭环；Agent 模式与权限控制真实性 | codex `0.178.0` app-server JSON-RPC；当前 `codex login status` 为 `Not logged in` | start/send/approval/pause/resume/stop/interrupt/import 命令 + 节点 `mode=session`/`mode=observed` 隔离目录 + UI + 真实 CLI 启动尝试 | Go fake CLI 集成测试；真实 CLI 验收记录未登录阻塞；不以夹具冒充真实 |
| Agent 能力差异与模式/权限可视化 | Agent 探测元数据与能力边界可视化；Agent 模式与权限控制真实性 | 适配器 ProbeResult capabilities/restrictions/models；Codex `sandbox`/`approval_policy` 配置 | AgentView 元数据（model ID/显示名）+ 模式面板 + `start_session` 校验 | Go 映射/命令测试、浏览器检查 |
| 定时任务 | 定时任务真实未接入状态 | 仓库无调度后端，`lemonade.md` 列 MVP 外 | `schedule_state=unsupported` + 只读卡片 | Go/UI 测试、浏览器检查 |
| 已有会话导入与反馈 | 已有会话导入与恢复能力边界 | change 4/7 `session.restore` 仅 Codex 可恢复；Claude/OpenCode `restore_supported=false` | `import_session` 校验（目标空/前置条件零）+ `mode=observed` 绑定 + UI 条件按钮与权威结果反馈 | Go 命令/运行时测试、浏览器检查 |
| 审批/暂停 ≤2 步、0 账号、无 Provider/密钥 | 极简 UX 验收指标；授权、离线降级、失败恢复与诊断 | change 1 本地零账号、BYOK 约束 | 既有本地身份 + 折叠诊断 + 无密钥输入 | UI 测试、浏览器检查 |
| 不暴露协议/租约/worktree/内部 ID | 真实工单目录、详情、证据、审批与下一步；授权、离线降级、失败恢复与诊断 | 既有安全视图约定；诊断折叠允许脱敏字段 | 后端安全视图 + 不透明 key/句柄 + UI 词汇 + 测试断言 | UI 资产测试、API 安全字段测试 |
| 真实本机验收与可复跑验证 | 真实本地验收与可复跑验证 | 本机 CLI 实测与仓库测试/构建命令 | `docs/app/verification/desktop-conversation-workbench/verification.md` 证据流程 | 真实命令输出、日志、截图、Go/Wails/mod/e2e |

## UX 验收指标

| 主流程 | 用户步骤数 | 新概念数 | 异常一键下一步 |
| --- | --- | --- | --- |
| 说出目标并确认草案 | ≤2 | ≤2（工单、里程碑） | 澄清回答/重试/替换由 SuperBot 唯一下一步承接 |
| 启动 Codex 受管会话 | ≤3（含高风险确认） | ≤3（受管会话、沙箱、审批策略） | 未登录→在本机 Agent CLI 登录；不可用→刷新 |
| 发送指令与处理审批 | ≤2 | 0 | 失败→重试/刷新 |
| 查看已有会话详情与导入 | ≤2 | 1（只读观察） | 不支持导入→说明；失败→重试 |
| 查看工单详情与验收 | ≤2 | 1（证据） | 失败/离线→重试/刷新 |

审批或暂停 ≤2 步；0 账号；0 Provider/API Key 入口；添加机器沿用 change 7 ≤2 个产品决策；OS/SSH 主机密钥确认与高风险二次确认属安全确认，展示影响、后果与撤销性，不计折叠步数。

## 真实能力边界与范围外

- 不扩展 Claude Code/OpenCode 写控制：当前适配器控制方法返回不支持，本 change 不修改其只读契约；模式项只读说明。
- 不实现定时任务调度器。
- 不接入 Provider、不读取/保存/测试模型 API Key；本机未登录 Codex 属环境阻塞，如实记录。
- 不归档 change、不合并 main、不做生产发布、不伪造人工批准。
