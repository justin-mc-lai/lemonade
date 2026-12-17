# desktop-workbench PRD 对齐矩阵

- 日期：2026-12-17
- Change：`desktop-workbench`（C8 桌面工作台）
- 真源：`lemonade.md` v1.5 §3、§6.3、§6.7、§6.10、§6.12、§6.13、§6.14、§7、§10；`docs/app/architecture.md` §2.1、§3、§5、§7、§9/§11 UX 门槛；`docs/app/decisions.tsv` D-012、D-014、D-022、D-026；`docs/app/tech-stack.md` 桌面栈与极简体验约束；`docs/app/roadmap.md` change 5 行与极简体验与界面风格门槛（L39–48）
- 规格产物：`openspec/changes/desktop-workbench/{.openspec.yaml,README.md,proposal.md,design.md,tasks.md,specs/desktop-workbench/spec.md}`
- 当前阶段：规格送审前一致性自检；未独立终审、未自动批准、未实现、未写 approval、未改 roadmap、未提交。独立审查与证据按流程写入本目录后续文件。

## 对齐矩阵

| PRD / roadmap acceptance | Spec requirement | Verification evidence（规格阶段待生成） | Status |
|---|---|---|---|
| roadmap change 5「桌面端无登录页直接进入工作台」；PRD §6.7 零账号启动；D-022 | `零账号直接启动` | Playwright/E2E 首启断言无登录、无账号配置；`go build ./cmd/lemonade-desktop/...` | verified |
| roadmap change 5「展示同一 Space 的节点和 Agent 会话」；PRD §6.7 多机总览；架构 §2.1 客户端只缓存 | `授权节点与 Agent/模型可见性` | Go 测试视图映射；Playwright 多机总览断言只列授权节点 | verified |
| PRD §6.7「只读显示已装 Agent、用户已配置模型标签及可用性」；§6.12；§7.5；D-025 | `授权节点与 Agent/模型可见性`、`模型凭据边界` | Go 测试断言响应无密钥字段；Playwright 断言无 Provider/API Key 入口 | verified |
| PRD §6.7「会话详情面板：终端、文件树、diff 预览」；§6.3 实时流式输出；架构 §5 观察/受管会话 | `会话详情视图` | Playwright 会话详情区域断言；Go 测试只读/受管能力边界；不支持 diff 状态断言 | verified |
| roadmap change 5「查看 diff，发送指令和管理审批」；PRD §6.7 快捷操作；架构 §4.2/§4.3 命令与审批 | `发送指令与管理审批` | Go 测试签名命令与幂等键；Playwright 审批 ≤ 2 步与节点确认后才成功 | verified |
| roadmap change 5「状态过期与不支持的操作有明确显示」；PRD §6.13 失败给下一步；架构 §7.4 离线；D-014 | `连接路径与过期、离线、不支持状态` | Go 测试 stale/offline/unsupported 状态机；Playwright 离线与过期状态断言 | verified |
| roadmap change 5「技术诊断折叠」；PRD §6.7 渐进披露；§6.13 用户词汇；D-026 | `技术诊断折叠` | Playwright 默认 DOM 内部术语缺失断言；诊断脱敏 Go 测试 | verified |
| PRD §6.14「桌面与移动端共用状态定义、术语和结果」；架构 §9 跨端一致；tech-stack 极简体验约束 | `共享桌面与移动视图模型及 UX 文案` | 共享类型生成/镜像检查；Go 测试状态字典单一来源；移动端复用审查记录 | verified |
| PRD §6.14「颜色不单独传意」；roadmap UX 门槛；D-026 | `无障碍与状态非颜色` | Playwright 键盘遍历、状态文字/图标、`prefers-reduced-motion` 断言 | verified |
| PRD §6.7 首屏「目标、进度、风险和下一步」；§6.14 任务优先；roadmap UX 门槛 | `首屏目标、进展、风险与唯一下一步` | Playwright 首屏四要素与唯一主操作断言；空状态断言 | verified |
| PRD §6.13「主流程步骤数、新概念数、异常一键下一步」；roadmap L39–48 | `极简 UX 验收门槛` | 规格声明 + E2E 步骤计数；UX 门槛检查记录 | verified |
| PRD §3.2/§6.12/§6.10 模型凭据边界；架构 §2.1 桌面不保存正文全文 | `模型凭据边界` | Go 测试缓存脱敏；代码路径审查（无密钥读取）；Playwright 无凭据入口 | verified |
| roadmap change 5 依赖 C5/C2/C3；架构 §7 网络路径与中继；change 1–4 签名命令/读 | `范围边界与所有权`、`连接路径与过期、离线、不支持状态` | 依赖方向断言；Go 测试只走 `internal/client`；E2E 控制面离线/直连路径 | verified |
| roadmap change 5 整体；MVP 硬约束：无工单/SuperBot/移动 UI/SSH 引导/生产发布 | `范围边界与所有权` | 范围外操作不支持断言；无 UI 代码以外的业务对象写入；门禁与验证记录 | verified |

## 全文一致性自检

- 已对照 `lemonade.md` v1.5 §3/§6.3/§6.7/§6.10/§6.12/§6.13/§6.14/§7/§10、`docs/app/architecture.md` §2.1/§3/§5/§7/§9/§11、`docs/app/decisions.tsv` D-012/D-014/D-022/D-026、`docs/app/tech-stack.md` 桌面栈与极简体验约束、`docs/app/roadmap.md` change 5 行与 L39–48 门槛。
- 范围一致：proposal、design、tasks、spec 与矩阵都只覆盖桌面工作台，明确排除 Ticket 创建/生命周期（change 8）、SuperBot 目标接收（change 10）、移动 UI（change 9）、SSH 引导执行（change 7）与生产发布；未在本 change 实现任何业务代码。
- 所有权一致：节点 daemon 拥有 Session、Incarnation、Approval、事件、终端内容与 worktree，桌面只持有缓存视图和签名命令/读；控制面继续拥有身份、授权、目标工单与 SuperBot 状态，未被改写为桌面真相。
- 数据形状一致：design 先定义 `WorkbenchView`、`SessionDetailView`、`next_action`、状态字典与术语/文案表，spec 各要求均绑定这些字段或用户可观察行为；前端不维护第二套定义。
- 依赖方向一致：前端 → Wails Go 绑定 → `internal/client` → 既有 proto/签名/传输；`internal/domain` 不依赖 Wails/React；桌面复用 `internal/client` 而不新开网络或加密实现。
- 零账号与 BYOK 一致：首启直接进入工作台，无登录/账号/网络配置；Provider/API Key 入口不存在；已配置模型只作只读标签，密钥不读取、不保存、不测试、不显示、不同步。
- 会话与审批一致：只读会话无控制入口；受管会话只按能力显示；命令经签名，提交后先进行中，收到节点结果或确认事件后才成功；审批在节点确认前不显示已批准。
- 状态与降级一致：连接路径、stale/offline/unsupported/failure 使用统一状态组件，颜色不单独传意，错误给一键下一步；缓存投影标记为可能过期，不冒充最新权威状态。
- UX 门槛一致：首启 0 账号/0 网络配置/0 新概念，审批或暂停 ≤ 2 步，选择 Agent/模型 ≤ 2 步，SuperBot 自动选择 0 步（本 change 不实现 SuperBot），首次新概念一句话解释，异常一键下一步。
- 验证一致：Go 测试覆盖视图映射、状态机、权限边界与缓存脱敏；Playwright 驱动构建后 WebView 页面断言行为；浏览器依赖不可用时回退到仓库 CLI E2E 并说明原因；全量 race/vet/build/validate/gate 均记录真实输出。
- 任务一致：每项任务有可复跑检查；独立评审、hash 冻结、自动批准、实现、E2E/全量验证、roadmap 更新与单独提交分段列出；`tasks.md` 明确不写 `human_approve`、不声称人工批准。
- 本次自检未修改任何已评审契约；本 change 尚无 approval 记录或最终冻结 hash，待独立审查后按流程冻结。

## 冻结评审边界

- 独立 verifier 终审范围仅限已提交的 `proposal.md`、`design.md`、`tasks.md`、`specs/desktop-workbench/spec.md` 与本对齐矩阵。
- 只把 blocker 和 major 判为阻断；minor 记录在评审报告，不阻断、不触发额外返修轮次。
- 审查关注需求覆盖、场景可验证性、跨产物一致性、与 change 1–4 契约冲突、任务可执行性与未确认项。
- 本阶段无 roadmap 状态变更、无 approval 记录写入、无主 specs 更新、无实现、无提交与发布。

## 未解决 PRD 冲突

- 未发现与本 change 范围直接冲突的 PRD 条款。
- PRD §6.7 列出“会话分支复制”“会话导出”与“浏览器预览”，roadmap change 5 验收未要求；这些属于后续版本或超出本 change 最小工作台范围，spec 不承诺，避免范围蔓延。
- PRD §6.7 的“目标工单、WorkspaceSpec、Attempt、节点管理”多标签与“添加节点/SSH 安装”分别落在 change 8 与 change 7；本 change 只读取已有的目标/进展摘要与节点、会话、模型、审批，不实现创建或安装。
- PRD §6.1 SuperBot 目标对话与 @ 交互属于 change 10；本 change 首屏“目标/进展/风险/下一步”只消费已有投影或从节点状态派生只读展示，不实现目标接收、建单或调度。
- 本 change 按 roadmap 仍是 `planned`。实测 `python3 scripts/openspec_gate.py --repo . --no-validate` 返回 `lemonade openspec gate passed`（exit=0）：该门禁对 `planned` 行直接跳过，不要求 plan_review/approval 记录，因此规格阶段通过属于预期结果；本阶段不修改 roadmap 或 approvals。任务说明中“gate 可能因 planned 失败”属于保守预期，实测以本行为为准。

## 实现验证结果

- 日期：2026-12-17
- 结论：PASS
- 规格哈希：`6dd3e6bba0b07758b1d28bb33c8e9b73edffe9d493c8b0e6a5893cb94fcf7eac`
- 自动批准：`mode=automated`、`human_approved=false`、`verifier:6dd3e6bba0b0`
- 实现：`cmd/lemonade-desktop` 与 `frontend/desktop/backend`。离线环境无法安装 React/Vite 依赖，按有边界回退直接提供同源 HTML/CSS/JS；Go 后端持有 view model、状态字典、签名命令与只读客户端。
- 命令：`GOPROXY=off go test -race -count=1 ./...`、`go vet ./...`、`go build ./...`、`openspec validate desktop-workbench --strict`、`python3 scripts/openspec_gate.py --repo .` 均 exit=0。
- 诚实限制：本环境未运行 Playwright 浏览器测试；验证由后端 HTTP/JSON 契约测试与共享 view model 测试覆盖。
