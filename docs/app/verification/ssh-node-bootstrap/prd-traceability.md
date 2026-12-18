# ssh-node-bootstrap PRD 对齐矩阵

- 日期：2026-12-18
- Change：`ssh-node-bootstrap`（SSH 辅助节点引导，M1 节点接入）
- 真源：`lemonade.md` §4 角色与权限模型、§5.7 NodeBootstrap 与 EnrollmentTicket、§6.11 SSH 一键发现安装与初始化、§6.12 BYOK、§6.13 极简体验设计规范、§6.14 界面设计风格、§9 非功能要求 10/11/15、§10 MVP、§11 风险 7/8、流程 E；`docs/app/architecture.md` §7.6 SSH 辅助首装、§11 架构门槛 7、所有权表与技术选型；`docs/app/decisions.tsv` D-018、D-021、D-025、D-026（并参照 D-019、D-020）；`docs/app/roadmap.md` change 7 行、C10 能力行与极简体验验收门槛；change 1 `core-protocol-and-edge-skeleton/specs/local-space-identity/spec.md` 的登记契约；change 6 `local-space-and-lan-discovery/specs/local-space-and-lan-discovery/spec.md` 的 Space 配对与发现非授权规则。
- 规格产物：`openspec/changes/ssh-node-bootstrap/{.openspec.yaml,README.md,proposal.md,design.md,tasks.md,specs/ssh-node-bootstrap/spec.md}`
- 当前阶段：规格送审前一致性自检。未独立终审、未自动批准、未实现、未写 approval、未改 roadmap、未提交、未发布生产。
- 范围状态：冻结。本矩阵与规格包送审后只修 blocker/major/minor 已列出问题，不借返修扩范围或改写已冻结需求。

## 对齐矩阵

| PRD / roadmap acceptance | Spec requirement | Verification evidence（规格阶段待生成） | Status |
|---|---|---|---|
| roadmap change 7：桌面端列出已有 SSH 别名并接受 `user@host[:port]`；PRD §6.11.1、流程 E 1–2、architecture §7.6 1；D-020 | `从系统 SSH 配置发现目标并接受手工输入` | 桌面 Go 测试断言别名枚举与手工输入都经 `ssh -G` 解析；系统禁止配置返回 `config_parse_failed`；保留硬件密钥；不读取私钥正文或模型密钥 | planned（证据待生成） |
| roadmap change 7：系统 OpenSSH 完成主机验证和连接；PRD §6.11.4、§9 11、architecture §7.6 边界；D-019；流程 E 4 | `系统 OpenSSH 完成主机验证且只连接一次` | 注入 E2E 断言未知主机由终端确认、密钥变化以 `host_key_changed` 中止且新作业重试、无 `StrictHostKeyChecking=no` 覆盖、单个 `bootstrap_id` 仅一个 SSH 会话且失败/取消也关闭 | planned（证据待生成） |
| PRD §6.11.2、流程 E 3–4、architecture §7.6 2：只读探测与安装计划，运行用户、sudo、写入、服务变更、登记、回滚、卸载、制品摘要 | `只读探测后展示安装计划并取得确认` | 桌面 Go 测试断言确认前无远端写入、计划字段完整、`run_user` 等于 SSH 登录用户、制品摘要绑定确认、系统级服务单独确认、已有不同身份进入 `CONFLICT` 不覆盖 | planned（证据待生成） |
| roadmap change 7：签名制品经确认后安装；PRD §6.11.3 2–4、§9 11、architecture §7.6 3–4、D-021 | `签名制品验签后才安装` | 安装 E2E 断言内置发布公钥 Ed25519 验签载荷覆盖名称/版本/摘要/平台/架构、远端二次验签后才写入、验签先于提权、版本化目录原子启动、失败保留旧版本与旧身份、升级只显示就绪状态 | planned（证据待生成） |
| roadmap change 7：单次票据登记、重复票据被拒绝；PRD §5.7、§6.11.3 1/5、§9 11、architecture §7.6 3/5、D-021 | `单次票据登记与重放拒绝` | control 并发测试断言原子消费、移交前 `replayed=true`、移交后 `ticket_reused`/`ticket_expired`/`ticket_revoked` 稳定错误码、重复 `bootstrap_id` 不创建新节点、日志无票据正文 | planned（证据待生成） |
| change 1 登记契约：节点自签名登记证明 + owner 签名 `register_node` 授权；公钥冲突/撤销拒绝 | `登记沿用 change 1 双签名契约` | Go 测试断言 `lemonade.node-register.v1` 与 `lemonade.space-op.v1` 双签名有效才登记、票据单独不构成授权、`node_key_mismatch` 拒绝且不覆盖、返回并固定 Space 权威公钥与已签目录快照 | planned（证据待生成） |
| PRD §4 角色与权限模型、§6.11.3 权限上限 | `票据绑定校验与权限上限` | control 测试断言票据绑定 Space/设备/操作人/区域/权限上限，错误码 `ticket_space_mismatch`/`ticket_device_mismatch`/`ticket_operator_mismatch`/`ticket_region_mismatch`/`permission_ceiling_exceeded`/`insufficient_role`，发现结果不提升权限 | planned（证据待生成） |
| roadmap change 7：关闭 SSH 后节点仍能经直连或中继在线；PRD §6.11.3 5–8、§6.6.8、流程 E 6–7、§9 10、architecture §7.6 5–6 | `节点登记后经运行链路保持在线` | transport/节点 E2E 断言中继 URL/令牌与直连监听配置、认证心跳、签名 NodeEndpointUpdate、真实链路健康检查、SSH 关闭后直连或中继可达、撤销由控制面驱动且不经 SSH | planned（证据待生成） |
| roadmap change 7：重试不产生重复节点；PRD §6.11.3 幂等列表、§9 10、architecture §7.6 幂等边界、D-021 | `按 bootstrap_id 幂等恢复且不产生重复节点` | Go 测试覆盖每个状态出边和崩溃恢复点，断言移交前从本地作业恢复票据、移交后不重签、相同版本身份跳过安装、多选独立作业与并发上限、取消无半启动服务、node_id 唯一 | planned（证据待生成） |
| PRD §6.11.3 失败码、§6.11.4 可恢复状态、§9 11、§11 7/8、architecture §7.6 边界：脱敏与远端输出不可信 | `稳定错误码` + `票据与授权错误码` + `一键下一步与诊断收口` | E2E 断言每个稳定错误码可区分、一键下一步存在且唯一、诊断脱敏 hostname/用户名/密钥路径/known_hosts/票据/模型密钥、远端输出不拼接命令 | planned（证据待生成） |
| roadmap 极简体验门槛：添加机器 ≤ 2 产品决策、新概念数、异常下一步、主界面不出现内部术语；PRD §6.13、§6.14、D-026；architecture §11 UX 门槛 | `极简 UX 与无 Provider 入口` | UI E2E 断言两个产品决策、`0 新概念`、异常一键下一步、默认 DOM 无内部术语、无 Provider/API Key 入口、不读取或存储模型密钥、状态不只靠颜色、普通界面用机器/会话/进展/风险/下一步词汇 | planned（证据待生成） |
| PRD §6.11.1/§6.11.2：macOS/Linux 自动安装、Windows 手动安装；§10 已有节点采用属 v1.1；architecture §7.6 首版边界；规格阶段不实现、不发布 | `范围与平台边界` | 探测 E2E 断言 `unsupported_os` 与手动安装下一步；`git status` 与命令输出断言规格阶段无代码、roadmap、approvals、提交或生产发布；已有节点采用与升级管理明确 v1.1 | planned（证据待生成） |
| D-018 交付以完成标准和证据为准；roadmap change 7 后续交付要求 | `按 bootstrap_id 幂等恢复且不产生重复节点` + `稳定错误码` + `票据与授权错误码` + `一键下一步与诊断收口`（结果记录与证据） | 后续交付证据含提交、diff、测试、评审、风险与遗留事项；人工验收或明确策略通过后工单才能 delivered，本规格阶段不声称 | planned（证据待生成） |
| D-025 模型 BYOK 沿用本机 Agent 配置；roadmap 门槛：无 Provider/API Key；PRD §6.12 | `极简 UX 与无 Provider 入口` + `范围与平台边界`（BYOK 只读探测） | UI E2E 断言无 Provider/API Key 配置入口；代码路径审查无模型密钥读取或存储；模型信息仅来自节点只读探测 | planned（证据待生成） |
| change 6 Space 级配对与发现非授权规则；PRD §4 发现不提权 | `节点登记后经运行链路保持在线` + `票据绑定校验与权限上限`（复用 change 6 规则） | control/transport 测试断言 Space 级授权、发现候选只作提示、撤销版本与角色校验、局域网可见性不提升权限 | planned（证据待生成） |
| change 5 桌面存储仅允许最后视图、草稿与设备密钥 | `desktop-workbench` 能力增量（proposal Modified Capabilities）+ `按 bootstrap_id 幂等恢复且不产生重复节点` | 代码审查断言新增持久化只含 `NodeBootstrap` 作业、状态、`retry_stage`、移交前票据正文与脱敏诊断，不扩展其他桌面存储用途 | planned（证据待生成） |

## 全文一致性自检

- 已对照 `lemonade.md` §4、§5.7、§6.11、§6.12、§6.13、§6.14、§9、§10、§11、流程 E，`docs/app/architecture.md` §7.6/§11/所有权表/技术选型，`docs/app/decisions.tsv` D-018/D-021/D-025/D-026（并参照 D-019/D-020），`docs/app/roadmap.md` change 7 行、C10 行与 UX 门槛，change 1 登记契约与 change 6 Space 配对规则；四个规格产物与本矩阵逐条互相引用，无遗漏必覆盖项。
- 范围冻结：包含系统 OpenSSH 目标发现、单次连接探测与安装计划、验签安装、单次票据与双签名登记、运行时配置与健康检查后关闭 SSH、主机密钥变化中止、幂等重试与重复拒绝、极简 UX；明确排除工单交付（change 8）、移动 UI（change 9）、SuperBot 目标接收（change 10）、已有节点采用与升级管理（v1.1）、安装后升级执行、Windows 自动安装、生产发布；BYOK 保持只读探测，不新增 Provider/API Key 入口，不读取或存储模型密钥。
- 所有权一致：桌面 Wails Go 后端独占本机 OpenSSH、终端、sudo 提示、`NodeBootstrap` 作业持久化（显式能力增量）、移交前票据正文与脱敏诊断；控制面独占 `EnrollmentTicket`、节点身份与撤销状态，以 `bootstrap_id` 为唯一查询键，不读 `~/.ssh/config`、不接触 SSH 凭据或硬件密钥；节点独占 Ed25519/X25519 设备密钥与服务安装清单；SSH 私钥、密码、代理套接字和长期运行连接不是持久状态。
- 数据形状一致：`NodeBootstrap` 的 `bootstrap_id`/`target`/`plan`/`artifact`/`result`/`ssh_session` 与制品摘要和确认摘要、`EnrollmentTicket` 的 `ticket_id`/`bootstrap_id`/`state`/时间字段与权限上限、`InstallPlan` 的运行用户与 sudo/冲突字段、`EnrollmentResult` 的 `node_id`/`replayed`/撤销状态，在 design 与 spec 中同名同义；票据正文不入命令行、日志与审计正文。
- 状态机一致：`NodeBootstrap` 从 `PENDING_CONFIRM` 经 `PROBING`、`PENDING_CONFIRM`、`INSTALLING`、`ENROLLING`、`HEALTH_CHECK` 到 `COMPLETED`，并有 `HOST_KEY_CHANGED`、`CONFLICT`、`FAILED`、`CANCELLED` 及每个状态的明确出边；票据 `ISSUED → CONSUMED/EXPIRED/REVOKED`，移交前重放返回同一 `node_id` 与 `replayed=true`，移交后拒绝；主机验证 `UNKNOWN → USER_CONFIRMED/VERIFIED → CHANGED` 且 `CHANGED → CANCELLED`；每次重试以 `bootstrap_id` 与 `retry_stage` 恢复。
- 授权一致：主机密钥验证全部委托系统 OpenSSH；内置发布公钥验签先于提权；单个票据按 `bootstrap_id` 原子消费，移交前重放幂等、移交后拒绝；登记必须同时有节点自签名证明与 owner 签名授权，票据只承载权限上限；`node_key_mismatch` 立即停止且不注册；发现结果与 SSH 权限不提升授权，撤销由控制面经已签目录驱动。
- 运行时一致：SSH 只在一次引导连接内存在，健康检查通过后关闭，失败与取消也关闭；节点取得中继 URL/令牌与直连配置、发送认证心跳、发布签名 NodeEndpointUpdate，经直连或中继保持在线并发送认证心跳，不以 SSH 自动回退，升级只显示就绪状态、不执行。
- UX 一致：主流程两个产品决策（选择目标、确认安装计划），`0 新概念`，异常一键下一步且唯一主行动；主机密钥、sudo、替换冲突节点作为系统安全确认单独列出但不计入产品决策；普通界面用机器/会话/进展/风险/下一步词汇，不出现协议、票据、租约、worktree、端点或内部对象名称，无 Provider/API Key，状态不只靠颜色。
- 凭据一致：不读取私钥正文或模型密钥、不复制私钥证书、不保存密码或 agent 套接字；日志与诊断脱敏 hostname、用户名、密钥路径、known_hosts 与票据；远端输出视为不可信数据，不拼接 shell 命令；失败与取消关闭 SSH 并清理临时文件与票据引用。
- 任务一致：`tasks.md` 的规格与对齐、独立评审与自动批准、发现/主机验证/计划、验签安装/票据/双签名登记/幂等、运行时配置/健康检查、UX/端到端、验证收口与单独提交逐项对应 spec requirement 与矩阵行；所有实现、审批、roadmap 与提交任务标记为规格冻结后的后续授权流程，本阶段不执行。
- 工具一致：计划运行的命令为 `openspec validate ssh-node-bootstrap --strict` 与 `python3 scripts/openspec_gate.py --repo . --no-validate`；roadmap change 7 仍为 `planned` 时 gate 跳过该行属预期行为。哈希按 `scripts/openspec_gate.py::sha256_change` 算法、排除 `tasks.md` 与 `.openspec.yaml` 计算，独立审查 PASS 后冻结，本阶段报告计算值作为送审快照。
- 本次自检未修改任何已评审契约；本 change 尚无 approval 记录或冻结哈希生效，待独立审查 PASS 后按流程冻结，不声称人工批准。

## 冻结评审边界

- 独立 verifier 终审范围仅限 `proposal.md`、`design.md`、`tasks.md`、`specs/ssh-node-bootstrap/spec.md` 与本对齐矩阵。
- 只把 blocker 和 major 判为阻断；minor 记录在评审报告，不阻断、不触发额外返修轮次；第二轮评审的 B1 与 M1–M7 按 blocker/major 同等对待并已在本轮返修中处理。
- 审查关注需求覆盖、场景可验证性、跨产物一致性、与 change 1/2/4/5/6 契约冲突、任务可执行性与未确认事项。
- 本阶段无 roadmap 状态变更、无 approval 记录写入、无主 specs 更新、无实现、无提交与发布；不声称人工批准。

## 未解决 PRD 冲突

- roadmap change 7 验收行未声明主流程步骤数、新概念数和异常下一步，而 roadmap 门槛要求「未说明的不进入实现」；本规格按 PRD §6.13/§6.14 与 D-026 补齐为两个产品决策、`0 新概念`、异常一键下一步，并把安全确认单列。roadmap 本身属他人所有权，本阶段不修改；启动实现前需由负责人按流程补写该行 UX 声明。
- PRD §6.13 写安全确认「按 OS/OpenSSH 要求单独计」，roadmap 写「不计入折叠步数」；本规格统一为单独列出但不计入两个产品决策，不据此增加产品决策数。
- PRD 用「添加节点 → 从 SSH 安装」，PRD §6.13 用户词汇清单偏重「机器」；本规格保留入口可识别性，同时要求普通界面以机器/会话/进展/风险/下一步等用户词汇表达，不把节点 ID 或内部对象暴露为概念。
- roadmap C10 依赖 C1/C4/C5/C8，change 7 的旧 `depends_on` 未直接列 `local-space-and-lan-discovery`。roadmap 依赖行已过时，本规格不修改 roadmap，但在 README 与 proposal 的依赖项中直接加入 `local-space-and-lan-discovery`，并消费 change 6 的 Space 级配对与发现非授权规则；是否同步修 roadmap 行由负责人决定。
- PRD §4 未明确哪类 Space 角色可发起 SSH 引导；本规格要求票据绑定 Space、设备、操作人标签与权限上限，角色不足按既有 Space 授权以 `insufficient_role` 拒绝，不新增角色等级。
- PRD 流程 E 第 6 步为「远端启动 daemon，daemon 在本机生成密钥并登记公钥；控制面收到心跳，桌面端验证真实运行链路」，属于安装流程步骤，不构成独立产品决策或确认。本规格按该步把运行时配置、认证心跳、签名端点发布与健康检查纳入登记后Requirement，不把流程步骤误写成新概念。
- 「签名制品经确认后安装」未说明是否为独立第三次确认；本规格把制品安装绑定在「确认安装计划」这一次产品决策内，计划显示制品名称/版本/摘要/签名状态，验签是系统前置条件，不新增产品决策；系统级 sudo、主机密钥和冲突替换仍作为安全确认单列。
- 幂等恢复是否复用同一票据未明示；本规格规定同一 `bootstrap_id` 只签发一张有效票据，移交前重放返回同一 `node_id` 与 `replayed=true`，移交后重复按 `ticket_reused` 拒绝，崩溃不重新签发；主机密钥变化与新作业重试也不复用票据。
- PRD §12 把详细状态机列为待产出；本规格直接定义 `NodeBootstrap`、票据与主机验证状态机及状态出边，满足 change 7 规格要求，不把该项推给后续文档。
- PRD §10 把「已有节点采用和升级管理」列入 v1.1；本规格只保留 §6.11.2 要求的冲突停止与采用/替换选择，完整采用与升级管理明确属于 v1.1，不隐含 MVP 实现。

## 规格终审与自动批准（待生成）

- 独立终审报告路径：`docs/app/verification/ssh-node-bootstrap/spec-review-2026-12-18-round1.md`；已有两轮独立审查结论（第一轮 0 blocker/7 major/13 minor；第二轮 1 blocker/7 major），本轮返修已逐项处理，终审 PASS 记录与 reviewer id 待负责人流程写入。
- 冻结规格哈希：待独立审查 PASS 后按 `sha256_change` 算法冻结；本阶段报告计算值作为送审快照，不预填 approval、不伪造批准。
- 自动批准：仅在 verifier 终审 PASS 后记录 `mode=automated`、`human_approved=false`、`verifier=<id>`、`conclusion=PASS`；不伪造 `human_approve`、不代签人工批准，也不据此取得归档或发布授权。
