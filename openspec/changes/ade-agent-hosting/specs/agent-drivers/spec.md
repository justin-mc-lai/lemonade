# Spec Delta

## Purpose

本规格定义 lemonade 的多 Agent Driver 契约、官方接入面、能力声明来源、降级与秘密边界。它替代 change 3 `agent-adapters` 中“Claude Code 与 OpenCode 所有控制能力恒为 false、只读观察”的旧矩阵，以及“`codex login status` 未登录即判定 Codex 不可用”的旧探测口径；替代生效后，Driver 的能力由“静态驱动声明 ∩ 最新运行时探测 ∩ 单会话协商结果”共同决定，所有声明必须可追溯到官方协议/接口、探测来源与一致性测试，不再按 Agent 名称推断。旧 change 目录与 approvals 记录保持不变，本规格经批准后为冲突时的有效规格。

## ADDED Requirements

### Requirement: Driver 注册与能力声明交集合成

节点 MUST 通过统一的 Driver 端口注册生产驱动，至少覆盖 Codex `app-server`、Claude 官方 stream-json/host 控制通道、OpenCode ACP（及经认证的官方 v2 API）、通用 ACP 与显式降级 CLI/PTY；每个 Driver MUST 声明唯一 `driver_id`、协议版本、静态能力集合、探测入口与降级方式。对单个 Agent/会话暴露的有效能力 MUST 是静态声明、最新运行时探测能力与会话级协商结果的交集，MUST NOT 仅凭 Agent 名称、旧缓存或安装路径推断；Driver 未声明或探测未通过的能力 MUST 在 API 与界面中省略或标记不可用，命令 MUST 返回稳定 `unsupported_capability` 且不调用外部进程。

#### Scenario: 能力交集决定可用控制
- **WHEN** Codex Driver 静态声明 `session.pause` 但当前 app-server 协商或探测未包含该能力，而会话声明了 `session.send_prompt`
- **THEN** 该会话视图只暴露 `session.send_prompt` 等有效能力；提交暂停命令被节点以 `unsupported_capability` 拒绝且不启动或调用任何适配器进程

#### Scenario: 不按 Agent 名称推断
- **WHEN** 本机 Agent 标识为 `claude` 但控制握手失败，另一版本握手成功并协商出写能力
- **THEN** 两个节点分别按实际握手结果声明只读或可控能力，节点与桌面端均不按名称硬编码能力集合

### Requirement: 运行时探测与可用性判定

节点 MUST 仅通过官方只读命令、官方协议握手与有界模型列表探测 Agent：版本、安装状态、可用性、状态、原因码、Driver 能力、模型标签与限制；MUST NOT 读取、保存或测试 API Key、OAuth 凭据、`auth.json`、`settings.json`、keychain 或任何 Provider。Codex 可用性 MUST 以 `codex app-server` 初始化和官方能力探测为准：可使用 `account/read` 的 `requiresOpenaiAuth` 布尔值与 `account` 是否为空，但 MUST 忽略身份/邮箱/套餐字段，并 MUST 结合 `model/list` 是否成功返回可用模型；MUST NOT 仅由 `codex login status` 判定不可用。Claude MUST 使用版本、官方会话列表/鉴权布尔结果与官方控制握手；OpenCode MUST 使用版本、ACP 初始化和官方模型列表（必要时 ACP `session/list`）。探测超时 MUST 有界并返回稳定原因。

#### Scenario: Codex 登录状态与 app-server 可用性不一致
- **WHEN** `codex login status` 返回 `Not logged in`（非零退出），但 `codex app-server` 初始化成功、`account/read` 报告 `requiresOpenaiAuth=false` 且 `model/list` 返回可用模型
- **THEN** `ListAgents` 将 Codex 报告为 `available` 并列出官方返回的模型标签，允许真实受管启动/读取；不把 `Not logged in` 当作唯一不可用依据，也不读取凭据文件

#### Scenario: 未安装、需鉴权或探测失败
- **WHEN** CLI 二进制不存在、官方握手明确要求鉴权且没有可用模型、或探测超时/协议错误
- **THEN** 对应 Agent 分别返回 `not_installed`、`needs_auth` 或 `unavailable` 及稳定原因码，其他 Agent 结果不受影响；响应、日志与事件不含原始 stderr 或凭据哨兵

### Requirement: Claude Code 官方控制通道与按验证声明能力

Claude Driver MUST 使用官方 `claude -p --input-format stream-json --output-format stream-json` 会话与官方 host/stdio 权限提示控制协议建立受管控制通道；MUST 仅在握手与会话协商通过后声明对应能力：历史发现、transcript 读取、启动、发送、实时流、打断、审批拦截、恢复以及官方控制协议明确支持时的模型/权限切换、暂停、fork 与结构化子代理；`--resume`/`--fork-session`/`--session-id` 等只能通过官方参数使用。JSONL 只读扫描仅可用于历史观察、恢复辅助与断线补齐，且其中的 `permissionDecision` 只能归一化为已结算结果，MUST NOT 当作待审批；hooks 若使用只能作为非权威观察元数据，MUST NOT 决定审批或替代控制通道。控制握手失败时 MUST 诚实降级为只读观察并收回写能力。

#### Scenario: 控制通道可用
- **WHEN** Claude 官方控制握手成功并协商出 `session.start`、`session.send_prompt`、`stream.live`、`approval.intercept` 与 `session.interrupt`
- **THEN** 节点可经控制请求/响应建立受管会话、发送 prompt、接收流式输出并把 host 权限请求挂起为待审批；批准或拒绝经官方响应回传，不依赖读取或改写 JSONL 得到审批状态

#### Scenario: 控制通道不可用
- **WHEN** Claude 控制握手失败、协议版本不兼容或权限提示 host 不提供可确认响应
- **THEN** Driver 只保留经探测确认的只读观察能力，所有写命令返回 `unsupported_capability`；界面显示“当前仅支持查看历史”及唯一下一步，不伪造审批或模式切换

### Requirement: OpenCode ACP 主通道与官方 v2 边界

OpenCode Driver MUST 优先通过官方 `opencode acp` 的 stdio JSON-RPC 建立控制与读取通道，并根据 `initialize` 协商结果声明能力：会话列表/加载/新建/恢复/fork/关闭、prompt/steering、取消、权限请求、流式更新及 ACP 明确协商出的模式/模型控制。可选 v2 API 只允许经官方启动并带运行时密码的 loopback 认证连接，MUST NOT 绕过认证或直接访问其 SQLite；`opencode session list/export` 等 CLI 只读接口 MUST 仅在 ACP 不可用或作为兼容回退时使用。列表为空 MUST 以官方返回范围为准并区分目录/项目过滤，MUST NOT 把按目录过滤后的空结果表述为全局没有会话；读取/返回错误 MUST 作为错误而非空列表。

#### Scenario: ACP 列出现有 OpenCode 会话并加载
- **WHEN** 节点通过 `opencode acp` 初始化成功，`session/list` 返回本机会话且 `session/load` 重放历史更新
- **THEN** 节点把会话纳入已有会话并可按官方更新流读取 transcript；`session/new`、`session/prompt`、权限请求与 `session/cancel` 等按协商能力受控执行，不修改 OpenCode 私有存储

#### Scenario: ACP 不可用或认证失败
- **WHEN** ACP 握手失败或 v2 API 连接被要求提供密码而运行时未提供有效认证
- **THEN** 节点仅在有官方只读 CLI 可用时降级为只读列表/导出，否则标记该来源不可用；MUST NOT 发起未认证 v2 请求或把错误显示为空会话

### Requirement: Codex app-server 驱动与能力边界

Codex Driver MUST 仅通过官方 `codex app-server` JSON-RPC 完成启动、恢复、发送、流式聚合、打断、审批请求拦截与按方法响应、暂停/恢复/停止、线程列表/读取与模型列表；启动配置中的 `sandbox` 与 `approval_policy` MUST 由节点校验并经官方线程请求生效。模型/权限运行中切换、fork、实时细粒度工具流等能力 MUST 仅在官方协议暴露且一致性测试通过后才能声明；若官方只支持在启动时指定，MUST 不声明运行中热切换，界面 MUST 引导新建受管会话而非伪造已切换。Codex 私有 SQLite/JSONL MUST NOT 被适配器写入。

#### Scenario: 官方接口支持的能力被声明
- **WHEN** 当前 Codex app-server 版本支持某方法且适配器一致性测试通过该方法的成功、失败、审批与停止路径
- **THEN** 对应能力才会出现在 Agent 与会话视图中，节点命令路由到该官方方法并以权威响应更新状态

#### Scenario: 仅支持启动配置
- **WHEN** Codex 不支持在既有运行会话中切换模型或权限，只支持启动线程时指定
- **THEN** 会话不声明运行中模型/权限切换能力，切换请求返回 `unsupported_capability`；界面说明需新建受管会话并在启动时选择，节点不伪造切换成功

### Requirement: 通用 ACP 与 CLI/PTY 显式降级

通用 ACP Driver MUST 仅声明 ACP `initialize` 协商结果与 lemonade 已验证白名单的交集，未知扩展 MUST 忽略且不得推断能力。CLI/PTY Driver MUST 仅在无结构化 Driver 可用或用户显式选择终端模式时启用，能力最多包含启动终端、终端输入、终端输出与停止，MUST 标记 `degraded=true` 且 MUST NOT 声明结构化 transcript、工具配对、diff、usage、审批拦截或运行中会话接管；PTY 输出 MUST 以 `terminal.output` 类事件单独展示，MUST NOT 伪装成可靠工具调用或待审批。

#### Scenario: PTY 显式降级
- **WHEN** 某 CLI 没有结构化控制 Driver 且用户显式启动终端模式
- **THEN** 会话视图带终端降级标识，只提供终端输入/输出/停止控制；界面不出现审批、工具配对、diff、usage 或接管入口，命令请求这些能力返回 `unsupported_capability`

#### Scenario: ACP 未协商的扩展
- **WHEN** ACP Agent 在握手结果外声称或文档提到未协商的 fork/检查点能力
- **THEN** 节点不声明该能力，提交对应命令返回 `unsupported_capability`，能力矩阵中记录为未验证而非可用

### Requirement: 能力声明来源矩阵与版本一致性门禁

每个 Driver MUST 维护机器可读且随版本受检的能力来源矩阵：能力项映射到官方方法/事件、探测来源、一致性测试、支持版本范围与降级行为。仓库 MUST 提供一致性测试套件，对每个可声明能力验证成功、失败、取消、超时与旧 epoch/权限边界；MUST 提供校验脚本或测试保证代码声明的能力集合与矩阵、真实探测结果一致，矩阵漂移或未通过测试的能力 MUST 阻止发布/声明。设计文档中的人类可读矩阵 MUST 由该机器可读矩阵或校验测试同步检查，不得长成与实现脱节的宣传表。

#### Scenario: 能力矩阵漂移被阻断
- **WHEN** 某 Driver 代码声明了矩阵外或一致性测试未覆盖的能力，或矩阵写有但实现未声明
- **THEN** 一致性/CI 测试失败并指出具体 Driver、能力项与缺失测试，发布流程不得将漂移版本作为可用能力发布

#### Scenario: 运行时收回能力
- **WHEN** 探测发现本机 Driver 版本/协议不支持矩阵中某能力
- **THEN** 该节点实际上报的能力自动收窄，依赖该能力的命令返回 `unsupported_capability`，矩阵保留“条件能力+版本范围”而不误报所有机器可用

### Requirement: BYOK、秘密与 CLI 私有存储边界

lemonade 节点、Driver、控制面与客户端 MUST NOT 接入模型 Provider、读取/复制/保存/输出/测试模型 API Key、OAuth 凭据或 keychain 内容，MUST NOT 提供 Provider/API Key 配置或测试入口；Driver MUST 只使用机器上 Agent CLI 自身管理的登录态与配置。Driver MUST NOT 直接打开、修改或迁移 CLI 的 SQLite、JSONL、配置目录或其他私有存储；官方 CLI 进程按自身正常行为维护其存储不属于 lemonade 写入，但 lemonade 代码 MUST NOT 以写模式访问这些文件。任何错误、日志、事件、响应与遥测 MUST 脱敏，CLI 可能输出的凭据哨兵 MUST 被丢弃且不得持久化。

#### Scenario: 凭据哨兵不出现在输出与存储
- **WHEN** 测试在环境变量、伪 CLI 未解析输出或 stderr 中放置秘密哨兵并执行探测、启动、发送、审批与失败路径
- **THEN** 节点/Driver 响应、事件、日志、错误与客户端视图中都不出现该哨兵，且适配器代码没有以写模式打开 CLI SQLite/JSONL/配置文件的路径

#### Scenario: 不提供 Provider 配置入口
- **WHEN** 检查 OpenAPI、桌面后端、桌面/移动资产与诊断页
- **THEN** 不存在 Provider/API Key/base URL/密钥测试输入或展示，模型配置仍只在原 Agent CLI 内进行
