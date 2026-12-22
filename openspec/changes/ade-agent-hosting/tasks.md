# Tasks

> 状态：部分完成（2026-12-22）。仅勾选有真实证据的项；未逐项验证的控制桥、订阅、遍历与归档审批保持未勾选。本 change 当前 roadmap 状态为 `planned`，规格草案等待用户确认与独立 verifier 评审；未经确认不改业务代码、不写 approvals、不伪造任何实现证据。每项完成后必须附可复跑命令或真实证据路径；没有证据不得勾选。所有真实 CLI 阻塞需记录原始输出，夹具结果必须标 `fixture`，不得冒充真实 CLI 闭环。
>
> 方案 A 与工作区漂移修订（2026-12-22 用户授权）：一级导航改为 5 项（对话/会话/工作区/工单/定时任务），会话与工作区双列展示「选定工作区 / 实际执行位置」及位置三态；本修订显式 supersede 原先三入口 IA 与禁用词收窄条款。已勾选的 7.1、7.6 及其对应 `ui-*.png`、`ui-source-scan.txt`、`ui-browser.log` 是旧三入口/旧词汇判据下的证据，不再满足新判据，实现终验必须按新判据重跑并更新证据，不得沿用旧勾选宣称达标；其余已勾选任务的证据在未被本修订改变的范围继续有效。

## P0 规格确认与门禁

- [ ] 0.1 用户确认本 change 的范围、方案 A 的 5 项一级信息与会话/工作区双列模型、工作区漂移行业共识补齐、默认不回退策略与 P1–P8 分阶段顺序，并授权 supersede 三入口 IA 与禁用词收窄条款。证据：用户确认记录/会话引用。
- [ ] 0.2 运行 `openspec validate ade-agent-hosting --strict`、`openspec validate --all --strict`、`python3 scripts/openspec_gate.py --repo .`，确认新 change、roadmap 与既有 approvals 无冲突；将原始输出写入未来验证文档。证据：校验命令退出码 0 与输出记录（规划阶段先记录校验草稿；实现验收前重跑）。
- [ ] 0.3 由独立 verifier 评审 proposal/design/specs/tasks/能力矩阵，评审 PASS 后按仓库规则写入 `openspec/approvals/ade-agent-hosting.tsv`（真实 verifier 行，禁止伪造 human_approve 或手写 auto_approve 绕过评审）；更新 roadmap 状态仅按合法流程进行。证据：评审记录与合法 approvals TSV。

## P1 Driver 一致性、探测与能力来源矩阵

- [x] 1.1 定义并实现统一 Driver 端口与能力交集合成：`driver_id`、静态声明/探测/会话协商、`control_mode`、`degraded`、`restrictions`、可选能力接口；节点按有效能力路由命令，不按 Agent 名称推断；fake 仅测试且不可覆盖。验证：单元测试覆盖交集收窄、未声明能力拒绝、fake 不入生产清单；`go test ./internal/adapter/...`。证据：测试输出。
- [x] 1.2 实现各 Driver 官方探测和真实来源：Codex `codex --version` + app-server 初始化 + `account/read` 仅 `requiresOpenaiAuth`/账户空判断 + `model/list`（不以 `codex login status` 单独判定）；Claude 版本 + 控制握手 + `claude agents --json --all` + auth 布尔（只解析 `loggedIn` 等白名单布尔/提供商标签，不读密钥）；OpenCode 版本 + ACP `initialize`/`session/list` + 官方模型列表；通用 ACP 按协商；PTY 仅版本/终端可用性。验证：密钥哨兵不进响应/日志；未安装/未登录/超时/协议失败稳定原因；真实本机命令输出与夹具测试。证据：`docs/app/verification/ade-agent-hosting/cli-baseline.*`、API 响应、Go 测试输出。
- [x] 1.3 建立机器可读 `capability-matrix`（Driver × 协议版本 × 能力 → 官方方法/事件、探测来源、验证测试、降级）与一致性测试/漂移检查脚本，保证代码声明、矩阵、文档表格一致；任何未验证/矩阵外能力拒绝发布。验证：故意注入矩阵外能力时测试失败；矩阵与代码枚举比对测试通过。证据：测试输出、矩阵文件路径。
- [ ] 1.4 逐项验证 Claude 官方控制通道：控制 `initialize`/模型/权限/发送/流式/host 权限请求与响应/打断/`--resume`/`--fork-session`/暂停/接管可用性；仅将真实握手与测试通过的能力写入矩阵。未通过项如实记录并从声明移除，保留只读降级。验证：真实/协议兼容一致性测试与真实 Claude 输出（如本机未登录/模型不可用则记录阻塞，不假成功）。证据：测试日志、CLI 原始输出、能力声明快照。
- [ ] 1.5 验证 OpenCode ACP：`initialize` 协商、`session/list`（跨 cwd/游标）、`session/load` 重放、`session/new`、`session/prompt`、`session/cancel`、`session/request_permission`、`session/close`、resume/fork、set_mode/set_model（如协商）；v2 API 仅认证 loopback 验证；不得读/写 SQLite。验证：协议夹具 + 真实 ACP 输出；未认证 v2 被拒绝；CLI 空列表按作用域展示不误报全局空。证据：测试日志、ACP 真实响应、阻塞记录（若模型不可用）。
- [ ] 1.6 验证 Codex app-server 与登录不一致场景：`codex login status` 非零但 app-server 可用且 `model/list` 有模型时判 `available`；thread/list/read/start/resume/turn/审批/停止/恢复回归既有闭环；模型/权限运行中切换仅官方支持才声明。验证：真实 app-server 探测与既有受管闭环测试通过。证据：原始输出、集成测试日志。
- [x] 1.7 验证通用 ACP 与 CLI/PTY 降级：通用 ACP 仅暴露协商且通过白名单的能力；PTY 仅终端输入/输出/启动/停止并标 `pty.degraded`，拒绝结构化 transcript/审批/配对/接管命令。验证：PTY 会话视图与命令拒绝测试、ACP 未协商扩展测试。证据：Go 测试输出、UI 能力视图快照。

## P2 完整 Transcript、分页与实时订阅底座

- [ ] 2.1 定义 canonical transcript 条目模型与节点存储/索引：条目 ID、单调 seq、真实时间与时间来源、消息/思考/工具调用/结果配对/审批/子代理/diff 摘要/usage/状态/错误/终端条目；孤儿结果保留标记、重复源 ID 去重、大输出预览+内容引用。验证：单元测试覆盖各类型、配对、重复、孤立、超大输出；JSON 持久化/恢复测试。证据：测试输出、模型契约文档。
- [x] 2.2 实现分页 `GetTranscriptPage`（或等价读契约）：默认最新页、`limit` 默认 50 上限 200、`older_cursor`/`newer_cursor`、`has_older/has_newer`、字节上限、稳定条目锚点、世代变化 reset；客户/节点都校验游标。验证：超 5000 行 Claude 会话首屏即见最新消息且可翻至最早；并发追加/游标过期/重复/omit 测试通过。证据：分页测试日志与真实长会话 API 响应。
- [ ] 2.3 实现真实时间戳与标题/注入过滤：Claude 行内 `timestamp` 归一化、Codex/OpenCode 官方时间、缺失标 unknown、禁止文件 mtime 作为事件/更新时间；识别 `<chat-history-summary>`/handoff/原生元数据为 `injected_prompt`，默认折叠、不参与标题/摘要；标题优先官方/用户命名/首条真实用户消息。验证：测试断言精确毫秒时间不等于 mtime、注入首条时标题正确、真实用户首条兼容、不确定内容不误删。证据：测试输出、真实 Claude 长会话样本脱敏对照。
- [ ] 2.4 实现 Claude 长会话/大文件有界读取与索引：取代旧前 2000 行/4 MiB/500 事件截断，反向/增量定位最新页，不将整文件或全部会话读入内存；源变化世代检测。验证：大文件长会话首屏延迟/内存测试、旧上限以上历史可翻页、文件只读哈希不变。证据：基准输出、测试日志。
- [ ] 2.5 实现节点 transcript 实时订阅与游标续传：快照+基础页/游标、`seq` 单调增量/条目更新/状态/审批/reset、断线补发、游标过期 reset、慢订阅背压隔离；不轮询。验证：双客户端一致/断线 5 条补发/游标过期/慢客户端不阻塞测试。证据：集成测试日志、订阅事件样本。

## P3 多 Driver 受管控制桥与生命周期

- [ ] 3.1 扩展统一控制命令与桥：新增 `session.takeover`、`session.set_model`、`session.set_permission_mode`、`workspace.verify`、`session.rebind_workspace`、`session.fork`（名称/线格式按实现定）及既有命令的 Driver 能力校验；沿用签名 envelope、幂等、epoch/incarnation/状态校验，并对所有写命令增加 `(control_epoch, workspace_generation, lease_epoch)` 漂移前置栅栏，stale 时在 Driver 调用前拒绝并返回 `workspace_drift_detected`/`workspace_stale`；保持事务 1 accepted → 事务外 Driver → 事务 2 提交、失败清理与稳定错误映射。验证：Go 集成测试覆盖重复命令、无能力、非法状态、旧 epoch、旧 generation、stale 拒绝且 Driver 调用次数为 0、显式重绑/分叉后旧 generation 失效、Driver 失败、事务提交失败清理、子进程无孤儿。证据：测试输出、命令契约文档。
- [ ] 3.2 接入 Claude 受管 Driver：官方 stream-json 输入输出与控制协议；启动/发送/流式/审批拦截（host/stdio 实时请求）/批准拒绝/打断/恢复；按 1.4 验证结果启用模型/权限切换、暂停、fork、子代理；只读 JSONL 回退仅作观察/恢复辅助。验证：真实 Claude 启动→发送→权限请求→批准/拒绝→流式/结果闭环（若本机不可用记录真实阻塞）；JSONL `permissionDecision` 不生成 pending；失败/停止清理测试。证据：真实 CLI 日志、API 命令结果、Go 测试。
- [ ] 3.3 接入 OpenCode 受管 Driver：ACP 启动/发送/流式/权限请求/取消/关闭/load/resume，按 1.5 验证结果启用模型/权限/fork；v2 仅认证 loopback；ACP 不可用降级官方 CLI 只读且不伪造控制。验证：真实 OpenCode 受管闭环（模型可用时）或明确阻塞记录+只读降级；ACP 权限请求/取消/错误路径测试；SQLite 文件哈希/写模式检查未被 lemonade 修改。证据：真实 ACP/CLI 日志、测试输出。
- [ ] 3.4 保持/加强 Codex 受管 Driver：既有 app-server 闭环回归（启动/发送/审批/暂停/恢复/停止/中断/恢复/重启不重放）、真实探测登录不一致、审批方法映射、模型/权限运行中切换仅支持才启用；启动 `sandbox`/`approval_policy` 经节点校验。验证：既有与新增协议/运行时/E2E 测试通过；真实 Codex 路径记录可复跑输出。证据：测试日志、真实响应。
- [ ] 3.5 实现通用 ACP/CLI-PTY Driver：ACP 协商能力子集与 whitelist；PTY 显式终端模式、仅终端流、清理进程、标降级。验证：协商矩阵测试、PTY 拒绝结构化控制/审批/配对测试、停止清理测试。证据：测试输出。
- [ ] 3.6 实现审批与高风险安全：实时驱动请求绑定 incarnation/epoch/tool_call_id/canonical hash、动作变更冲突、重复/过期/并发审批、批准决定与执行结果分离；高危/权限升级/破坏性动作二次确认与审计；禁止 Driver 自动批准。验证：审批状态机与冲突/旧纪元/并发/失败测试通过；高风险确认 API/UI 测试。证据：测试日志、审计事件样本。
- [ ] 3.7 验证模型/权限切换边界：模型必须属于节点最新官方列表；权限值属于白名单；官方确认后更新视图并发事件；仅启动时配置的 Driver 不声明运行中切换并返回 `unsupported_capability`。验证：支持/不支持/非法模型/提权未确认测试；切换后旧回合/epoch 边界隔离测试。证据：测试输出、真实 API 示例。

## P4 运行中会话接管与单写者

- [ ] 4.1 实现 `session.takeover` 预检、控制租约/工作区租约、epoch + `workspace_generation` 双栅栏与状态机：官方能力/所有权/运行状态/工作区冲突校验；`workspace.verify` 与 `expected_workspace_generation` 必检，drift/stale 返回 `workspace_drift_detected`/`workspace_stale` 且不停止外部进程、不创建新 incarnation；旧自有实例经官方停止后新 incarnation resume；官方 attach/handoff 路径仅验证后启用；不支持/忙/不安全不产生任何变更。验证：状态机与租约测试：旧 epoch 命令拒绝、旧 generation 拒绝、旧审批 supersede、并发接管 `takeover_busy`、租约冲突、位置漂移拒绝、失败回滚/补偿、不杀外部进程。证据：Go 测试日志、状态/事件序列。
- [x] 4.2 实现至少一个 Driver 的真实运行中会话接管续聊：按 1.4–1.6 真实通道验证预检→接管→新 incarnation→历史连续无重复→发送新 prompt→实时输出；验收记录 Driver、CLI 版本、原始输出、事件/API 与屏幕/日志证据。验证：真实本机运行中会话接管演示（若官方通道不支持则必须记录不支持原因且该 Driver 不得声明；最终 PASS 至少一个真实 Driver 完成）。证据：`docs/app/verification/ade-agent-hosting/takeover-*`。
- [ ] 4.3 验证重启恢复与失败路径：daemon 重启后不重放旧命令/批准、等待审批转等待输入+epoch 递增、暂停/终态保留、重连恢复原生上下文；接管中途失败不半创建或双写；未知命令结果标未知。验证：重启集成测试、Driver 故障注入、租约恢复测试。证据：测试日志、事件快照。

## P5 工作区聚合、实时读模型与 `/api/workbench` 分页

- [x] 5.1 改造 `/api/workbench` 为分页摘要：`limit/cursor/snapshot_seq/next_cursor`、默认 50 最大 100、只返回摘要/不透明句柄/Agent 与通知摘要/执行器或极简控制面摘要；不返回 transcript 正文、不逐会话 N+1 `GetSession`/详情；详情与 transcript 独立按需接口。验证：200 会话×500 事件夹具响应字段/字节/无 N+1 调用测试；分页无重复/遗漏。证据：测试输出、响应样本。
- [ ] 5.2 实现工作区聚合与会话工作区绑定读模型：按项目/工作区聚合授权节点、会话状态、待审批、当前执行器与工单摘要；会话行与详情同时提供「选定工作区 / 实际执行位置」双列摘要、`workspace_binding.status` 三态、`last_confirmed_at` 与用户可读 `drift_reasons`；位置不可信会话单独列为只读、不挂入任何执行位置分组；同节点同原生会话去重（权威关联、读取失败保守不隐藏），跨节点同原生 ID 不合并；离线 stale 摘要、控制禁用；订阅暴露绑定变化事件；不暴露内部 ID/原生绝对路径/worktree/租约/协议。验证：多节点聚合/去重/离线/授权/分页/漂移事件与双列状态测试。证据：测试输出、脱敏响应样本。
- [ ] 5.3 实现节点/控制面多机实时订阅：会话 transcript/摘要/工作区失效，签名授权与撤销立即断开；桌面后端订阅并推送 UI（SSE/Wails 事件或等价），客户端快照+游标去重/补齐/reset；替代固定轮询；控制面离线时节点直连订阅继续可用；背压隔离。验证：双客户端/双节点无轮询更新（期间工作台/详情 GET=0）、断线重连补缺、撤销断开、慢客户端不阻塞、控制面离线用例。证据：订阅集成测试日志、网络/请求计数记录。
- [ ] 5.4 性能前后实测：在相同验收机与 200×500 夹具、真实本机数据分别采集改动前基线（当前 `main`/等价构建）和改动后 `/api/workbench` 首屏服务端耗时 p50/p95、响应字节、浏览器首屏可交互时间、请求数；核对阈值（p95 ≤500ms 预热后、响应 ≤512KiB、首屏可交互 ≤2.0s 且不退化于基线；不随总事件数线性增长）。若 FAIL 优化重测，记录原始输出与截图/性能轨迹。证据：`docs/app/verification/ade-agent-hosting/performance-baseline.*`、`performance-after.*`、汇总表。
- [ ] 5.5 验证读侧缓存/离线/授权/恢复：未被授权或撤销的读/订阅被拒；离线缓存只作 stale 展示且控制禁用；缓存默认不保存 transcript 正文/凭据；节点重启重建索引并从游标补齐；来源 Driver 失败标降级不清空其他会话。验证：授权/撤销/离线/重启测试与浏览器过期视图检查。证据：测试日志、截图。

## P6 SuperBot 单一执行器选择与下发

- [ ] 6.1 扩展控制面 SuperBot 状态：每目标/工单唯一当前 `ExecutorSelection`（版本、节点/机器引用、Agent、模型、Driver、原因、策略、节点确认状态），候选只来自节点最新可用 Agent+模型+能力；选择/替换记录审计；默认不静默回退。验证：候选过滤、单一选择、版本审计、无可用组合暂停、无凭据访问测试。证据：Go 测试输出、状态样本。
- [ ] 6.2 实现执行器下发与节点权威准入：SuperBot 启动/替换经签名命令携带选择与工作区场景及 `expected_workspace_generation`，节点重新探测/能力/模型/租约校验，成功后返回实际 Driver/模型/会话/incarnation 并绑定 Attempt；不匹配/不可用返回稳定错误并暂停目标+下一步；节点报告 `workspace_drift_detected`/`workspace_stale` 时暂停目标并给「重新确认位置 / 另开新会话」，不得当作执行器回退、不得切换 Agent/模型/节点/工作区；节点确认前不标运行中。验证：确认后生效、选后模型消失/模型不匹配/能力收回/租约冲突/位置漂移拒绝、未确认不 running、重复下发幂等只生一会话。证据：集成测试日志、真实或夹具明确标注的 API 样本。
- [ ] 6.3 实现授权回退与上限：只有显式候选/规则允许时生成新选择版本、审计、重走下发/确认；最大次数后升级；无授权绝不切换；提权/危险配置始终需人工确认。验证：无授权暂停、授权回退版本与审计、超限停止、提权拒绝测试。证据：测试输出、审计事件。
- [ ] 6.4 实现单执行器读模型与替换绑定：SuperBot 响应/订阅暴露唯一 `executor` 对象（用户标签/状态/原因/可改选/下一步/不透明 key），无内部 ID/凭据；替换保留工单身份，停止旧会话需确认且失败不启动冲突新实例；离线不编造进度。验证：响应字段测试、单对象/去重、替换停止成功/失败租约冲突、离线未知与恢复对账测试。证据：API 样本、测试输出。

## P7 桌面 UI 收敛、无死入口与无障碍

- [ ] 7.1 重构一级信息架构与首屏为方案 A：一级导航为对话/会话/工作区/工单/定时任务 5 项；「会话」列出全部 Session（含 bot 会话与编码会话）并双列显示选定工作区与实际执行位置及位置三态；「工作区」按有效执行位置分组挂列会话、位置不可信会话单列只读；「工单」「定时」（Schedule/Run 真实只读列表可用时保留，未接入时给未接入说明+返回/下一步）；右栏随聊天窗切换 bot 详情或会话详情（含位置状态、最后确认时间、执行位置与折叠诊断）；设置与诊断收在左下角；首屏 1440×980 核心动作可见。验证：浏览器 DOM/布局断言与截图；5 入口与右栏上下文切换可见；旧三入口判据不再作为 PASS 依据。证据：`docs/app/verification/ade-agent-hosting/ui-*.png`、浏览器日志。
- [ ] 7.2 移除三个硬编码模式 chip 与所有无后端控件：生产资产无 `data-mode-open` 三芯片/静态 Agent 模式卡/假开关；聊天窗只按后端 `executor` 对象渲染最多一个 `[data-executor-chip]`；点击开单选面板，≤2 步改选，能力缺失禁用+原因+下一步；无选择/不可用/启动中/等待审批/暂停状态真实更新。验证：源码扫描 + 浏览器 DOM/交互检查，确认 chip 数量 ≤1 且内容随权威更新；旧硬编码节点不存在。证据：扫描输出、DOM 检查日志、截图。
- [ ] 7.3 实现无死入口契约与遍历测试：每个启用元素触发真实签名读/命令/导航并进入加载/成功/失败/空状态；禁用元素带原因/下一步；无 handlerless/仅改本地假状态/调用缺失 API；未接入能力不在主导航，深层入口只显示未接入+返回/下一步。验证：浏览器自动化遍历所有可见交互元素、网络请求/响应/导航记录与断言，0 死入口；点击全部按钮/链接。证据：遍历日志、失败修复记录。
- [ ] 7.4 实现完整会话详情与接管/切换/位置恢复交互：最新页即时显示真实时间/思考/工具配对/子代理/diff/usage 与绑定变化系统条目；加载更早增量无重复；订阅实时追加；注入上下文折叠计数；位置三态徽标与最后确认时间；stale 时显示暂停条、原因与内部版本，发送/批准/接管等写控件禁用，只给「重新确认位置 / 另开新会话」高风险确认；接管按钮展示位置与占用复核、影响/旧进程处理/后果/撤销性，成功显示新受管状态与连续历史，失败/忙/租约冲突/位置漂移给真实原因下一步；受管控制按能力+状态+generation 启用。验证：真实浏览器对长会话分页/实时/注入折叠/只读/位置恢复/接管成功与不支持路径的交互；DOM/API/截图与 0 JS 异常。证据：浏览器日志、截图、API 响应。
- [ ] 7.5 实现工作区聚合/会话双列/多机离线/订阅体验：会话视图列出全部 Session，工作区视图按有效执行位置分组、跨节点聚合、分页/筛选/搜索、离线 stale 标与控制禁用；位置不可信会话单列只读；自动订阅更新双列、位置三态与待审批而无需手动刷新或轮询；重连补缺/撤销移除；无重复条目。验证：浏览器多节点夹具/真实节点场景：无刷新更新、离线/重连、撤销、分页、去重与漂移事件；期间无轮询请求。证据：浏览器日志、截图、请求计数。
- [ ] 7.6 实现高风险确认、主界面词汇与凭据边界：接管/停止/放宽权限/危险沙箱/替换停止旧会话/重新确认并绑定新位置/另开新会话等二次确认；取消/Escape 无命令、焦点返回；主界面/弹层/诊断无 Provider/API Key/密钥/密码/协议/租约/worktree/内部 ID/原生绝对路径/原始错误码；允许「会话 ID」「分支」「diff」「占用」、双列「选定工作区 / 实际执行位置」与折叠诊断中的内部版本和脱敏位置摘要；无 Provider 配置或测试入口；诊断折叠脱敏，登录/模型提示仅引导本机 Agent CLI。验证：源码资产禁用词扫描 + 浏览器可见/ARIA 文本检查 + 风险确认取消/确认测试；按新判据重跑并替换旧三入口证据。证据：扫描输出、浏览器日志、截图。
- [ ] 7.7 实现无障碍与响应式：键盘完成主要流程、焦点管理、Escape/ARIA/减少动态；状态图标+文字+ARIA 非仅颜色；1440×980 与 1280×800 无横向溢出、长文本换行；0 未捕获 JS 异常；保留既有风格 token/组件。验证：键盘脚本、可访问性检查/手动断言、双视口截图/overflow/console 断言。证据：浏览器日志、截图、检查报告。

## P8 端到端真实验收与收口

- [ ] 8.1 全量自动化与构建：`go test ./...`、`go vet ./...`、离线 `go build ./...`、`go mod verify`、既有 e2e 与 Wails 生产构建通过；新增 Driver/运行时/读模型/UI 测试全部通过。验证：所有命令退出码 0，保存原始输出。证据：`docs/app/verification/ade-agent-hosting/` 下命令日志。
- [ ] 8.2 真实本机验收采集：真实本地 Space/节点 daemon + 本机 claude/opencode/codex；记录版本与原始探测输出，验证 Claude 长会话最新消息与行时间戳、OpenCode 本机会话可见（区分作用域）、Codex 可用性/受管回归、每类 Driver 至少一条真实闭环或明确不支持原因、运行中会话接管续聊演示、高风险/旧 epoch/失败路径；会话工作区漂移五类真实场景（位置被清理、路径被改名、分支被切、占用过期、跨节点重连）逐项给出稳定错误码、UI 下一步与真实或明确标注 `fixture` 的证据；模型不可用/未登录记录真实阻塞与下一步。验证：真实 API 响应/日志/截图/CLI 输出归档，报告逐项 PASS/FAIL/阻塞，明确区分 fixture。证据：`cli-baseline.*`、`api-*`、`takeover-*`、`driver-*`、`drift-*`、`ui-*`、`verification.md`。
- [ ] 8.3 规格与流程收口：`openspec validate --all --strict` 与 `python3 scripts/openspec_gate.py --repo .` 通过；旧 change 3/12 目录及 approvals 哈希未被改动（除合法独立 verifier 流程）；`docs/app/verification/ade-agent-hosting/prd-traceability.md` 逐条对齐 PRD、roadmap 验收、spec 与证据；验证文档逐项记录证据路径/真实命令/结果/残余风险；tasks 勾选项均对应实际证据（含 7.1/7.6 按方案 A 新判据重跑）；未伪造批准或通过。证据：校验输出、gate 输出、验证文档、对齐矩阵。

## 最终验收矩阵（实施完成后必须逐项提供真实证据）

| # | 验收项 | PASS 判据 | 证据形式 | 失败/阻塞处理 |
| --- | --- | --- | --- | --- |
| 1 | OpenSpec 规格与审批门禁 | `openspec validate --all --strict` 与 gate 通过；新 change 状态/approvals 合法，无伪造人工批准 | 命令原始输出、approvals 记录 | 修复规格/流程后重跑；缺合法评审不实现 |
| 2 | Claude 长会话最新与时间 | 超旧上限会话首屏展示最新消息；时间戳与原始 JSONL 行时间一致（非 mtime）；可翻到最早 | 真实 API/日志、脱敏原始行对照、浏览器截图 | 截断/时间错误即 FAIL |
| 3 | OpenCode 本机会话可见 | 本机真实 OpenCode 会话经 ACP/官方通道出现在列表并可读 transcript/分页；空结果按真实作用域 | 真实 ACP/CLI 输出、API 响应、截图 | 读错/空/假会话即 FAIL；ACP 失败按真实原因降级 |
| 4 | Codex 保持可用 | 登录不一致场景正确判可用；既有受管启动/发送/审批/停止/恢复回归通过 | 真实 app-server 输出、集成/真实闭环日志 | 任意回归即 FAIL |
| 5 | 每类 Driver 真实闭环或明确不支持 | Codex/Claude/OpenCode/通用 ACP/PTY 各有真实闭环证据或明确官方不支持原因与 UI 下一步；不声明未验证能力 | Driver 证据表、CLI/协议输出、UI 截图 | mock 充数即 FAIL；未验证能力收回 |
| 6 | 运行中会话接管续聊 | 至少一个真实 Driver 完成运行中已有会话接管：新 incarnation/epoch、旧命令被拒、历史连续、接管后续聊成功 | 真实接管日志/事件/API/截图（含前后关系和旧命令拒绝） | 无真实演示则 FAIL；不支持 Driver 不得暴露假按钮 |
| 7 | `/api/workbench` 分页前后性能 | 同环境同 200×500 夹具改动前后实测：首屏不返回 transcript；p95 ≤500ms、≤512KiB、首屏可交互 ≤2.0s 且不劣于基线/不随事件数线性增长 | baseline/after 原始输出、p50/p95、浏览器性能记录 | 未达标或未测即 FAIL，优化重测 |
| 8 | UI 无死入口/单 chip/5 入口收敛 | 源码无三个硬编码 chip；DOM 最多一个动态 chip；遍历 0 死入口；5 入口 IA；双列「选定工作区 / 实际执行位置」与位置三态；右栏随 bot/会话切换；1440×980 与 1280×800 无溢出、0 JS 异常 | 源码扫描、DOM 遍历/请求日志、截图、控制台日志 | 任一缺陷即 FAIL |
| 9 | 真实性与边界 | 扣分项零：无 Provider/API Key/凭据读写/测试、无直接写 CLI 存储、主界面禁用词 0（允许分支/diff/会话 ID/占用与脱敏诊断）、高风险二次确认可取消、旧 change 目录/approvals 未破、fixture 与真实证据明确区分、所有 tasks 证据齐全 | 扫描/测试/人工检查记录、验证文档 | 任一越线即 FAIL，不得归档或宣称完成 |
| 10 | 工作区漂移与显式恢复 | 五类场景（位置被清理、路径被改名、分支被切、占用过期、跨节点重连）均给出稳定错误码、Driver 调用次数为 0、stale 只读与写控件禁用；「重新确认位置 / 另开新会话」确认后 generation 递增且旧指令/审批失效；接管与 SuperBot 下发遇漂移暂停、不静默迁移 | `drift-*` 测试/API/浏览器日志、生成事件快照、截图 | 静默迁移、自动 fork/rebase、旧指令打到新位置即 FAIL |


## 本轮证据索引（2026-12-22）

- 真实官方探测：`docs/app/verification/ade-agent-hosting/cli-baseline.json`、`cli-baseline.md`（`python3 scripts/ade-driver-probe.py`）。
- 能力矩阵一致性：`internal/adapter/capability_matrix.json`、`internal/capabilitymatrix/matrix_test.go`、`scripts/ade-capability-matrix-check.sh`；design.md 同步表由测试校验。
- 长会话分页与真实时间：`adapters/claude/transcript_page_test.go`、`internal/runtime/transcript_page_test.go`、`internal/localapi/node_handler.go`。
- 接管：`internal/runtime/takeover_test.go`、`docs/app/verification/ade-agent-hosting/takeover-codex-app-server.json`。
- 工作台分页/性能：`frontend/desktop/backend/workbench_pagination_test.go`、`workbench_perf_test.go`、`performance-baseline.log`、`performance-after.log`、`performance-summary.md`。
- UI 收敛与禁用词：`scripts/ade-ui-check.mjs`、`ui-browser.log`、`ui-source-scan.txt`、`ui-screenshots/01-converged-shell.png`。
- 全量门禁：`go-test.log`、`go-vet.log`、`go-build.log`、`go-mod-verify.log`、`openspec-validate-change.log`、`openspec-validate-all.log`、`openspec-gate.log`。
- 未勾选原因详见 `docs/app/verification/ade-agent-hosting/verification.md` 的“残余阻塞与下一步”。
