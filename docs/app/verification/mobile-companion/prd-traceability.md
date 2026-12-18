# mobile-companion PRD 对齐矩阵

- 日期：2026-12-18
- Change：`mobile-companion`（C9 移动端伴侣，M2 交付闭环）
- 真源：`lemonade.md` §5.8 配对与撤销、§5.9 模型 BYOK 与 Agent 模型来源、§6.8 移动端客户端、§6.9 通知与主动事件调度、§6.10 安全/审计/密钥、§6.12 模型 BYOK、§6.13 极简体验、§6.14 界面风格、流程 B、§9 非功能 9/12/13/14/15/16、§10 MVP；`docs/app/architecture.md` 核心领域模型、连接路径、状态字典；`docs/app/roadmap.md` change 9 行与 C9 能力行；change 2 `relay-and-path-fallback`、change 3 `agent-adapters-and-existing-sessions`、change 6 `local-space-and-lan-discovery`、change 8 `ticket-delivery` 的规格/设计/任务契约。
- 规格产物：`openspec/changes/mobile-companion/{.openspec.yaml,README.md,proposal.md,design.md,tasks.md,specs/mobile-companion/spec.md}`
- 当前阶段：规格已产出，待独立 spec review。本阶段未实现、未审批、未写 approval、未改 roadmap、未提交、未发布生产。
- 范围状态：冻结于 roadmap change 9 行。移动扫码配对后查看同 Space 全部已授权节点与工单；直连优先于中继，候选沿用 change 2/6 Tailscale → 局域网 → 中继冻结顺序，受限/外网经 Tailscale 或中继；审批未收到节点确认不显示已批准；推送不含会话正文与模型密钥；BYOK 只用目标机已装 Agent 与已配置模型。

## 对齐矩阵

| PRD / roadmap acceptance | Spec requirement | Verification evidence（规格阶段待生成） | Status |
|---|---|---|---|
| roadmap change 9：移动端扫码一次配对后查看同一 Space 全部已授权节点与工单 | `一次配对获得 Space 级节点与工单访问` | 控制面/客户端测试与 E2E 断言 nonce 单次有效、配对后授权范围内节点与工单数量正确、未授权资源不返回 | planned（证据待生成） |
| PRD §5.8、§6.8：一次配对获得 Space 级访问，不逐台配对 | `一次配对获得 Space 级节点与工单访问` + `授权、角色与审计` | E2E 断言一台手机扫码后覆盖全部授权节点，无逐台配对流程、无 IP/端口输入 | planned（证据待生成） |
| PRD §5.8、§6.10：撤销版本、短期凭证、离线宽限期、跨 Space 与公钥校验 | `一次配对获得 Space 级节点与工单访问` + `稳定错误码与一键下一步` + `凭证过期 fail-closed` | Go 测试断言 `membership_revoked`/`credential_expired`/`space_mismatch`/`invalid_signature`/`key_mismatch`/`invite_consumed`/`invite_expired`/`invite_unavailable` 可区分且 fail-closed | planned（证据待生成） |
| roadmap change 9 / PRD §6.8：同一局域网优先直连，受限或外网经 Tailscale/中继 | `复用已冻结连接与路径降级契约` | 注入传输 E2E 断言直连优先于中继、Tailscale 与局域网均可达时按冻结顺序选 `tailscale`、Tailscale 不可达时选 `lan`、AP 隔离经 `relay`、不伪装 LAN | planned（证据待生成） |
| PRD §9 13、§6.7：组播阻断/AP 隔离时 5 秒内降级，不无限搜索 | `复用已冻结连接与路径降级契约` | E2E 断言默认 3 秒/上限 5 秒，候选 ≤ 8，中继预留 1 秒，无路径 `path_unavailable` 与一键重试 | planned（证据待生成） |
| change 2/6：发现仅候选，授权按已签目录；Noise 固定公钥与通道凭证 | `复用已冻结连接与路径降级契约` + `授权、角色与审计` | 测试断言伪造公告/公钥不匹配在握手或候选过滤处失败，不发送业务请求、不提权 | planned（证据待生成） |
| PRD §6.8：查看节点、工单、Agent/模型状态、会话与证据 | `只读查看节点、Agent、模型标签、会话与工单` | E2E 断言签名读请求覆盖 change 1/3/8 快照（含授权会话摘要、工单里程碑/Attempt/证据分组），viewer 可读不可写，离线投影标 stale 且移动端持久缓存不含完整会话正文或原始证据 | planned（证据待生成） |
| PRD §5.8、change 1：扫码认领后仅 active owner 确认，非 owner 拒绝 | `一次配对获得 Space 级节点与工单访问` | Go/E2E 断言复用 change 1 `issued`/`claimed`/`accepted` 与 `pending`/`approved` 状态，非 owner 确认被拒且认领保持 pending | planned（证据待生成） |
| roadmap change 9：审批未收到节点确认时不显示已批准 | `审批必须收到节点确认才显示已批准` | 运行时与 E2E 断言提交后、超时、离线、重放、旧纪元下无“已批准”文案；用 command_id/approval_id 关联 accepted、approval.resolved 的 causation_id/epoch 与签名会话快照匹配后才显示 | planned（证据待生成） |
| PRD §6.8：一键暂停必须独立确认，不混入审批决定 | `审批必须收到节点确认才显示已批准` | Go/E2E 断言 approval.resolve 的 pause 被 invalid_payload 拒绝，session.pause 需匹配结果与 paused 递增纪元快照才显示已暂停 | planned（证据待生成） |
| change 3：`approval.resolve` 幂等、审批校验、纪元与状态 | `审批必须收到节点确认才显示已批准` | Go 测试断言 `stale_epoch`/`approval_expired`/`approval_not_pending`/`approval_conflict`/`invalid_state` 可区分，重复 command_id 不创建第二审批 | planned（证据待生成） |
| PRD §6.9：推送通知（需要决定、Agent 阻塞、工单状态）；§9 16：不显示误导状态 | `推送不含会话正文或模型密钥` | 注入哨兵 E2E 断言推送载荷、日志、缓存、诊断不含会话正文/密钥/模型请求体；推送不直接写已批准 | planned（证据待生成） |
| PRD §6.10、§9 14：模型凭据只留 Agent CLI，不进入移动端/控制面/中继/日志 | `推送不含会话正文或模型密钥` + `BYOK 只读使用已装 Agent 与已配置模型` | 代码路径与 E2E 断言无 Provider 入口、无模型密钥字段、无模型请求体、哨兵不落日志 | planned（证据待生成） |
| PRD §5.9、§6.12、§9 14：BYOK 只用本机 Agent 与已配置模型，无可用时暂停提示 | `BYOK 只读使用已装 Agent 与已配置模型` | UI E2E 断言模型标签来自 `ListAgents`，无组合时显示提示且人工查看/审批不中断 | planned（证据待生成） |
| PRD §9 12、change 6：控制面离线时直连可用、全局写暂停、重连幂等 | `稳定错误码与一键下一步` + `离线暂停与重连幂等补齐` + `只读查看节点、Agent、模型标签、会话与工单` | 断连/重连 E2E 断言 `offline_write_paused`、缓存 stale、单调校验、幂等补齐、过期 fail-closed | planned（证据待生成） |
| PRD §6.10：授权校验、全链路审计、移动端不越权 | `授权、角色与审计` | Go 测试断言角色/范围/撤销/过期/伪造发现被拒、审计 append-only 且不含密钥、越界写被拒 | planned（证据待生成） |
| PRD §6.13、§6.14、change 8 UX 门槛：步骤数、新概念、无内部术语、颜色不单独传意 | `极简 UX 与界面风格门槛` | 设备 E2E 断言配对 ≤ 2 步、审批 ≤ 2 步、1 新概念、异常一键下一步、普通界面无协议/租约/票据/worktree/endpoint/内部 ID、状态有文字或图标 | planned（证据待生成） |
| PRD §6.8 限制：不适合重度编辑，以查看/审批/调度为主 | `授权、角色与审计` + `极简 UX 与界面风格门槛` | 代码路径与 E2E 断言移动端不建单、不启停会话、不提交交付、不撤销设备、不修改 Agent/模型授权范围 | planned（证据待生成） |
| roadmap change 9 明确不含 SuperBot intake、工单交付变更、SSH 执行、生产发布 | `范围边界与冻结契约复用` | `git status`/`git show --stat` 与代码审查断言无上述内容、无归档、无 main 合并、无生产发布 | planned（证据待生成） |

## 全文一致性自检

- 已对照 `lemonade.md` §5.8/§5.9、§6.8/§6.9/§6.10/§6.12/§6.13/§6.14、流程 B、§9 9/12/13/14/15/16、§10 MVP，`docs/app/roadmap.md` change 9 行与 C9 能力行，以及 change 2/3/6/8 规格、设计与任务；四份规格产物与本矩阵逐条互相引用，无遗漏必覆盖项。
- 范围冻结：包含一次配对 Space 级查看、复用连接与降级、只读总览、审批节点确认、推送脱敏、BYOK 只读、稳定错误码、离线降级、授权审计、极简 UX；明确排除 SuperBot 目标接收与委托监督、工单交付规则变更、SSH 执行、生产发布、归档、主分支合并、删除与密钥访问。
- 所有权一致：控制面拥有目录、成员、邀请、工单、评审、交付与全局写；节点 daemon 拥有会话、审批、事件、最终授权判定与权威审批确认；中继只转发端到端加密流；移动端只持有成员凭据、目录缓存、投影与待确认审批，不写业务真相、不保存会话正文、不录入模型密钥。
- 数据形状一致：`MobileMember` 复用 change 6 `SpaceMember`；`MobileProjection` 的 `freshness`/`control_plane_status` 复用 change 6 字典；`MobileApproval` 绑定 `approval_id`/`command_id`/`epoch`；`PushEnvelope` 白名单事件与禁止字段在 design 与 spec 中同名同义。
- 状态机一致：配对直接复用 change 1 邀请 `issued → claimed → accepted`（或 `revoked`/`expired`）与认领 `pending → approved`/`rejected`/`expired`，移动端仅派生 `unpaired → scanning → confirming_owner → active → revoked` 视图；审批 `idle → sending → awaiting_confirmation → confirmed_approved/confirmed_denied/unconfirmed/failed`，只有 `confirmed_approved` 可显示已批准，暂停走独立 `session.pause` 确认；连接复用 change 2/6 `PathSelection`，发现只作候选。
- 授权一致：读请求与写命令校验签名、Space、角色、节点范围、撤销版本、有效期与快照有效性；viewer 可读不可审批；离线全局写暂停、重连按幂等键补齐；节点对每条连接独立判定，发现路径不替代授权。
- 错误码一致：`approval_unconfirmed` 与 `unknown_push_event` 为移动端本地码；邀请错误复用 change 1 `invite_unavailable`/`invite_expired`/`invite_consumed`，其余复用 change 1/2/3/6/8 已冻结码；每个错误码有用户说明、保留状态与唯一主要下一步。
- UX 一致：配对 ≤ 2 步、审批 ≤ 2 步、1 新概念（伴侣）、异常一键下一步、普通界面无内部术语与密钥入口、状态不只靠颜色、移动端复用共享状态而非复制桌面布局。
- 任务一致：`tasks.md` 的规格与对齐、独立评审与自动批准、配对与只读总览、连接/审批/推送、离线授权审计 UX E2E、验证收口逐项对应 spec requirement 与矩阵行；所有实现、审批、roadmap 与提交任务标记为规格冻结后的后续授权流程，本阶段不执行。
- 工具一致：计划运行 `openspec validate mobile-companion --strict` 与 `python3 scripts/openspec_gate.py --repo . --no-validate`；roadmap change 9 仍为 `planned` 时 gate 跳过该行属预期，记录原因且不修改 roadmap 或 approvals。
- 本自检未修改任何已评审契约；本 change 尚无 approval 记录或冻结哈希生效，待独立审查 PASS 后按流程冻结，不声称人工批准。

## 冻结评审边界

- 独立 verifier 终审范围仅限 `proposal.md`、`design.md`、`tasks.md`、`specs/mobile-companion/spec.md` 与本对齐矩阵。
- 只把 blocker 和 major 判为阻断；minor 记录在评审报告，不阻断、不触发额外返修轮次；最多两轮返修。
- 审查关注需求覆盖、场景可验证性、跨产物一致性、与 change 2/3/6/8 契约冲突、任务可执行性与未确认事项。
- 本阶段无 roadmap 状态变更、无 approval 写入、无主 specs 更新、无实现、无提交与发布；不声称人工批准。子 agent 未执行独立 spec review。

## 未解决 PRD 冲突与需主 agent 决策

- roadmap change 9 行只列验收结果，未声明移动配对/审批步骤数、新概念数与异常下一步；本规格按 PRD §6.13/§6.14 与 change 5/8 UX 门槛补齐为配对 ≤ 2 步、审批 ≤ 2 步、1 新概念、异常一键下一步。roadmap 属他人所有权，本阶段不修改；启动实现前需由负责人按流程补写该行 UX 声明。
- PRD §6.8 把 SuperBot 聊天窗口列为移动端优先能力，但 roadmap change 10 才交付 SuperBot 目标接收；本规格不含 SuperBot intake、聊天或委托监督，只保留“SuperBot 暂停原因”的只读展示。是否需要单独的移动 SuperBot 交互规格由主 agent 决定。
- PRD §6.9 把推送列为移动端通知渠道，但未定义白名单事件与脱敏字段；本规格固定六类事件与禁止字段，推送仅触发刷新。若产品要求推送内容更丰富，需先改 PRD 与本规格，不在实现阶段扩张。
- PRD §9 16 要求跨端状态一致且不显示误导的“已批准/已完成”；本规格把审批确认绑定到节点按 change 3 返回的匹配签名权威结果（`approval_id`/`command_id`/`epoch`/Space/节点范围一致并伴随会话状态迁移，或对应 `approval.resolved`），传输层接收回执、推送与缓存都不能直接写“已批准”。
- 路径优先级澄清（不改冻结契约）：roadmap 行“同一局域网优先直连，受限或外网经 Tailscale/中继”与 change 2/6 的 Tailscale → 局域网 → 中继顺序按“直连优先于中继，直连内部沿用冻结顺序”解释；spec 已新增 Tailscale 与局域网均可达场景，确保移动端不覆盖已冻结优先级。
- 审批结果语义澄清（不改冻结契约）：change 3 的 `approval.resolve` 在节点处理后返回 `accepted`（含 command_id/approval_id/decision/execution_id）并伴随 `approval.resolved` 事件（causation_id/epoch/status）与会话状态变更；本规格要求移动端用 command_id/approval_id 关联结果、用事件 causation_id/epoch/status 与签名会话快照核对后才显示已批准或已拒绝，不要求 change 3 新增字段或响应外签名，传输层接收回执不算权威结果；暂停是独立 `session.pause`，不是 `approval.resolve` 决策。
- PRD §6.8 会话流式查看边界：已冻结 change 3 只提供既有会话读取与事件回放，未定义实时流式会话契约；本规格覆盖签名读请求的会话摘要与既有事件，不新增第二套流式语义，实时流式查看留给后续规格迭代。
- PRD §6.8 的 `Agent/模型状态` 与 BYOK：模型标签只来自 change 3 只读 `ListAgents`，不保存或录入模型密钥，不提供 Provider/API Key 入口。
- change 6 已定义 `AuthorizationDecision` 为节点侧 per-connection 判定；本规格移动端不新增第二套授权对象，只复用同一 Space 角色/节点范围/撤销语义。该边界已在 matrix 和 design 记录，无待改契约。

## 规格终审与自动批准（待生成）

- 独立终审报告路径：`docs/app/verification/mobile-companion/spec-review-2026-12-18-round1.md`；终审 PASS 记录与 reviewer id 待负责人流程写入。
- 冻结规格哈希：待独立审查 PASS 后按 `sha256_change` 算法冻结；本阶段报告计算值作为送审快照，不预填 approval、不伪造批准。
- 自动批准：仅在 verifier 终审 PASS 后记录 `mode=automated`、`human_approved=false`、`verifier=<id>`、`conclusion=PASS`，evidence 指向终审报告；不伪造 `human_approve`、不代签人工批准，也不据此取得归档或发布授权。
