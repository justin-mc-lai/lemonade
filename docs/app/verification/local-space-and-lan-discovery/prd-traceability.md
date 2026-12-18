# local-space-and-lan-discovery PRD 对齐矩阵

- 日期：2026-12-17
- Change：`local-space-and-lan-discovery`（C4 身份/授权/审计 + C5 发现/连接/中继，M1 多机互通）
- 真源：`lemonade.md` §3.1/§3.2、§5 身份与授权、§6.6、§6.7、§6.8、§6.10、§6.12、§6.13、§6.14、§10 MVP、§11 风险 9/10；`docs/app/architecture.md` §7.1、§7.2、§7.3、§7.4；`docs/app/decisions.tsv` D-006、D-007、D-019、D-022、D-023、D-024、D-026；`docs/app/tech-stack.md`「本地 Space、局域网发现与 Agent 模型边界」；`docs/app/roadmap.md` change 6 行与极简体验与界面风格门槛（L39–48）
- 规格产物：`openspec/changes/local-space-and-lan-discovery/{.openspec.yaml,README.md,proposal.md,design.md,tasks.md,specs/local-space-and-lan-discovery/spec.md}`
- 当前阶段：规格送审前一致性自检；未独立终审、未自动批准、未实现、未写 approval、未改 roadmap、未提交。独立审查与证据按流程写入本目录后续文件。
- 范围状态：冻结。本矩阵与规格包送审后只修 blocker/major，不借返修扩范围或改写已冻结需求。

## 对齐矩阵

| PRD / roadmap acceptance | Spec requirement | Verification evidence（规格阶段待生成） | Status |
|---|---|---|---|
| roadmap change 6「一次扫码配对后能查看同一 Space 全部已授权内网节点的 Agent 会话，不逐台配对」；PRD §6.6.5、§6.7、§6.8、§10；D-022 | `一次配对获得 Space 级访问` | 配对 E2E 断言一次扫码后列出全部授权节点、无逐台配对；Go 测试撤销/角色/范围拒绝 | planned（证据待生成） |
| PRD §5「设备一次配对即可访问 Space 内已授权全部节点；局域网可见性或 mDNS 发现不能提升权限」；§6.10；架构 §7.1；D-023 | `一次配对获得 Space 级访问`、`候选发现只是提示不是授权` | 发现提示不可提权测试；伪造公告握手失败断言；凭证过期 `credential_expired` 与跨 Space `space_mismatch`/`key_mismatch` 拒绝断言，不泄露会话列表 | planned（证据待生成） |
| roadmap change 6「创建者电脑关机不影响其他节点直连」；PRD §6.6.2；架构 §7.1「每台节点独立接受，不由创建者转发」 | `创建者关机不阻断其他节点` | 多节点 E2E 关闭创建者后其他节点直连读继续；节点独立授权测试 | planned（证据待生成） |
| PRD §6.6.1/§6.6.3 mDNS 最小公告、降级顺序；§11 风险 9；架构 §7.1；tech-stack 发现与降级；D-006、D-023 | `候选发现只是提示不是授权`、`确定性 5 秒路径降级` | TXT 严格五键测试；组播阻断/超时/AP 隔离 E2E；候选去重排序测试 | planned（证据待生成） |
| roadmap change 6「mDNS 被阻断或 AP 隔离时 5 秒内按 Tailscale → 局域网（mDNS、二维码/邀请、目录端点提示、缓存端点）→ 中继降级并明确显示路径」；架构 §7.1；tech-stack；D-006、D-023 | `确定性 5 秒路径降级`、`发现与路径诊断仅进入折叠视图` | PathSelector 预算测试；阻塞 Browse 在预留内尝试中继；路径与来源断言 | planned（证据待生成） |
| roadmap change 6「控制面离线时节点会话继续，全局写明确暂停」；PRD §6.6.6；§3.2「不承诺无中心仍保留全量一致性」；架构 §7.3、§7.4；D-024 | `控制面离线保留节点会话与直连读`、`控制面离线暂停全局写与新配对` | 离线门控 Go 测试；断连重连 E2E；暂停操作集合逐项断言 | planned（证据待生成） |
| PRD §6.6.6「控制面恢复后幂等补齐」；架构 §7.3；D-024、D-008 | `控制面离线暂停全局写与新配对` | 幂等重放测试；版本单调与旧转换不重放断言 | planned（证据待生成） |
| PRD §6.14「客户端显示最后已知投影和状态可能过期」；架构 §7.4；D-014、D-024 | `控制面离线保留节点会话与直连读` | stale 投影 E2E；缓存不冒充最新断言 | planned（证据待生成） |
| PRD §6.6.4/§6.6.7 中继只转发端到端加密流、TLS/Noise；D-006、D-007、D-019 | `候选发现只是提示不是授权`、`确定性 5 秒路径降级`、`范围边界与所有权` | 固定公钥握手测试；中继不解密断言（沿用 change 2 契约） | planned（证据待生成） |
| PRD §6.7、§6.8「多机总览显示局域网/经中继/离线」；§6.13 用户词汇；§6.14 跨端一致；D-026 | `桌面与移动端共享连接状态词汇`、`发现与路径诊断仅进入折叠视图` | 共享类型检查；默认视图内部术语缺失断言；状态文字/图标断言 | planned（证据待生成） |
| PRD §3.2、§6.12、§6.10 模型凭据边界；D-025 | `无 Provider 与 API Key 入口` | 无配置入口 DOM/输出断言；只读标签与无密钥字段断言 | planned（证据待生成） |
| roadmap 极简体验门槛（扫码配对 ≤2、添加机器 ≤2、审批 ≤2、Agent/模型 ≤2、SuperBot 0、新概念 0）；PRD §6.13、§6.14；D-026 | `极简 UX 验收门槛` | E2E 步骤计数并记录 `0 账号 / 0 网络配置 / 0 新概念`；异常一键下一步断言；颜色非唯一状态断言 | planned（证据待生成） |
| PRD §3.2「SSH 不作为运行时控制通道」；D-019；roadmap 范围外 change 7/8/9/10 | `范围边界与所有权` | 交付边界审查；规格包仅两棵目录；无代码/roadmap/approvals 改动 | planned（证据待生成） |
| roadmap change 6 依赖 change 2/3/5；架构所有权；D-001 | `范围边界与所有权`、`一次配对获得 Space 级访问` | 与 change 1/2/5 契约一致性审查；依赖方向测试 | planned（证据待生成） |

## 全文一致性自检

- 已对照 `lemonade.md` §3.1/§3.2、§5、§6.6/§6.7/§6.8/§6.10/§6.12/§6.13/§6.14、§10、§11，`docs/app/architecture.md` §7.1–§7.4，`docs/app/decisions.tsv` D-006/D-007/D-019/D-022/D-023/D-024/D-026，`docs/app/tech-stack.md` 本地 Space 与发现章节，`docs/app/roadmap.md` change 6 行与门槛。
- 范围冻结：proposal、design、tasks、spec 与本矩阵都只覆盖一次配对授权、节点独立可达、候选发现与 5 秒降级、离线门控与幂等恢复、共享状态词汇与 UX 门槛；SSH 执行（change 7）、工单交付（change 8）、移动 UI（change 9）、SuperBot 目标接收（change 10）、生产发布明确排除，BYOK 保持只读探测。
- 所有权一致：节点 daemon 拥有运行时、会话与最终授权判定；控制面拥有目录、成员、撤销版本与全局写；中继只转发端到端加密流；客户端只持成员凭据、目录缓存、候选池、最后已知投影与共享视图，不写业务真相。
- 数据形状一致：design 先定义 `SpaceMember`、`AuthorizationDecision`、`DirectCandidate`/`CandidatePool`、`PathResult`、`OfflineGate`，spec 每个 requirement 均绑定这些字段或用户可观察行为；候选池不产生授权，路径结果保留降级原因。
- 状态机一致：`IDLE → COLLECT_CANDIDATES → DEDUPE_SORT → TRY_TAILSCALE → TRY_LAN → TRY_RELAY → CONNECTED/PATH_UNAVAILABLE` 与 `ONLINE → DEGRADED_OFFLINE → RECONNECTING → ONLINE` 在 design 与 spec 场景一一对应；整体 3 秒默认/5 秒硬上限、`RelayReserve` 1 秒、mDNS `min(1s, 剩余预算)` 数值一致。
- 授权一致：发现只看候选，握手固定目录公钥并校验设备凭证/角色/范围/撤销/有效期；撤销与离线宽限期到期 fail-closed，不承诺无限离线，与 §6.10、架构 §7.2 一致。
- 离线一致：已有会话/事件/worktree/直连读与租约内中继继续；新配对、撤销同步、新工单、SuperBot 调度、新中继授权/租约续期与全局目录写暂停；重连验签单调并按幂等键补齐，不重放旧状态，与 D-024、架构 §7.3/§7.4 一致。
- UX 一致：普通界面只显示机器、节点、会话、模型、设备、目标、进展、风险、连接状态与下一步；node_id、endpoint、mDNS/TXT、Noise、票据、租约、worktree 只进折叠诊断且脱敏；桌面与移动共享状态定义与文案，颜色非唯一表达；UX 门槛声明 `0 新概念` 并按 `0 账号 / 0 网络配置 / 0 新概念` 验收，与 §6.13/§6.14、D-026 一致。
- 凭据一致：无 Provider/API Key 入口，模型只作只读标签，不读取、保存、测试、同步密钥，与 §6.12、D-025 一致。
- 任务一致：每项任务带可复跑检查；独立评审、哈希冻结、`mode=automated`/`human_approved=false` 自动批准、实现、E2E/race/vet/build、roadmap `verified` 与单独提交分段列出；明确不写 `human_approve`、不声称人工批准。
- 工具一致：本阶段实测 `openspec validate local-space-and-lan-discovery --strict` 与 `python3 scripts/openspec_gate.py --repo . --no-validate`，输出与真实命令记录在命令结果中；roadmap change 6 仍为 `planned`，门禁跳过 planned 行属预期。
- 本次自检未修改任何已评审契约；本 change 尚无 approval 记录或冻结哈希，待独立审查 PASS 后按流程冻结。

## 冻结评审边界

- 独立 verifier 终审范围仅限 `proposal.md`、`design.md`、`tasks.md`、`specs/local-space-and-lan-discovery/spec.md` 与本对齐矩阵。
- 只把 blocker 和 major 判为阻断；minor 记录在评审报告，不阻断、不触发额外返修轮次。
- 审查关注需求覆盖、场景可验证性、跨产物一致性、与 change 2/3/5 契约冲突、任务可执行性与未确认事项。
- 本阶段无 roadmap 状态变更、无 approval 记录写入、无主 specs 更新、无实现、无提交与发布。

## 未解决 PRD 冲突

- 未发现与本 change 范围直接冲突的 PRD 条款。
- PRD §6.7「浏览器预览」「会话分支复制」「会话导出」与 roadmap change 6 验收无关，属后续版本或 change 5/8 范围，本规格不承诺。
- PRD §6.1 SuperBot 委托监督与 §6.11 SSH 安装细节分别落在 change 10/7；本规格只在离线门控里声明「暂停 SuperBot 调度」「不含 SSH 执行」，不实现其逻辑。
- roadmap change 6 与 change 9 都出现「移动端扫码一次配对」：本 change 只定义 Space 级配对与共享状态词汇的规格，移动 UI 实现属 change 9；不复制移动端交互规格，避免范围重叠。
- 本 change 按 roadmap 仍是 `planned`。`python3 scripts/openspec_gate.py --repo . --no-validate` 实测通过（exit=0）：门禁对 `planned` 行直接跳过，不要求 plan_review/approval 记录，因此规格阶段通过属预期；本阶段不修改 roadmap 或 approvals。

## 规格终审与自动批准（待生成）

- 独立终审报告路径：`docs/app/verification/local-space-and-lan-discovery/spec-review-2026-12-17-round1.md`；尚未生成，verdict、reviewer id、blocker/major/minor 数待终审填写。
- 冻结规格哈希：待独立审查 PASS 后按 `sha256_change` 算法冻结；本阶段不预填、不伪造批准。
- 自动批准：仅在 verifier 终审 PASS 后记录 `mode=automated`、`human_approved=false`、`verifier=<id>`、`conclusion=PASS`；不伪造 `human_approve`、不代签人工批准。
