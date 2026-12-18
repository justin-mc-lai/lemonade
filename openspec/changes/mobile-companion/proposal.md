# Proposal

## Why

change 1–8 已交付节点运行时、加密传输、会话适配、Space 授权、桌面工作台和工单交付闭环，但手机仍不能完成 PRD §6.8 的移动伴侣任务：一次扫码后查看同一 Space 的全部已授权节点与工单，在网络受限时得到可用路径，并在手机端安全地处理审批。手机端若另建配对、授权、连接、状态或工单语义，会与 change 6 的 Space 规则和 change 8 的交付事实冲突。

change 3 的 BYOK 边界和 change 9 的 roadmap 行都要求移动端只使用目标节点已装 Agent CLI 与已配置模型，不录入、保存或测试模型密钥；change 8 的审批与工单状态不能被移动端乐观覆盖；change 6 的跨端状态字典禁止显示可能误导的已批准。没有本规格，手机端容易用缓存或推送冒充节点确认，把会话正文放进通知，或把连接路径当成授权依据。

## What Changes

- 定义移动端一次配对的数据与身份：复用 change 1 的一次性邀请、既有邀请/认领状态与 active owner 确认规则、change 6 的 `SpaceMember` 与已签目录缓存；扫一次码获得 Space 级成员身份后自动列出全部已授权节点与工单，不逐台配对、不新建第二套配对状态；重复使用、过期、撤销、跨 Space、目录验签失败与握手公钥不匹配按已冻结稳定码拒绝。
- 定义移动端复用连接路径的规则：复用 change 2/6 的 `DirectCandidate`、`PathSelector`、`TransportAuth`、通道续签与中继；直连优先于中继，候选严格按 Tailscale → 局域网 → 中继的冻结顺序尝试，同一局域网在 Tailscale 不可达时直连优先于中继，受限或外网经 Tailscale 或中继，整体 3 秒默认、5 秒上限；发现只作候选，不作为授权；路径诊断只进折叠视图。
- 定义移动端只读查看数据：复用 change 3 的 `ListAgents`、`ListObservedSessions`、`GetObservedSession` 与 change 8 的 `ticket`/`attempt`/`evidence`/`review`/`delivery` 读请求；只展示节点上报的已配置模型标签、会话状态、工单进展、风险与下一步，不读取会话正文到控制面、中继或移动端持久缓存。
- 定义审批确认模型：移动端提交 `approval.resolve`（只使用 change 3 的 approve/deny）后先显示“已发送，等待确认”；只有在收到与本次提交的 `command_id`/`approval_id`/`epoch`/会话匹配的节点签名权威结果、`approval.resolved` 事件并核对签名会话状态迁移后才显示“已批准/已拒绝”，传输层接收回执不算确认，不要求 change 3 新增字段。暂停使用独立 `session.pause` 并按其匹配结果与会话 `paused` 状态确认。离线、超时、旧纪元、`stale_epoch`、`approval_expired`、`approval_not_pending` 或节点未确认时不得显示已批准；超时后按幂等键查询真实状态，不重复提交。
- 定义推送边界：推送只携带事件类型、Space 与对象标签、时间、稳定状态与唯一下一步；不含会话正文、agent 文本、工具输出、diff、密钥、模型请求体、邀请令牌或原始错误；推送不得作为审批或交付的权威状态，点击后必须经签名读请求刷新。
- 定义 BYOK 只读边界：移动端只显示节点只读探测出的已装 Agent、可用性、模型标签与 SuperBot 暂停原因；不存在 Provider 或 API Key 输入、保存、测试、轮换或同步入口；无可用 Agent/模型时提示在本机 Agent 配置或切换节点，不编造可用性。
- 定义稳定错误码与降级行为：移动端必须区分 `invite_unavailable`、`invite_expired`、`invite_consumed`、`membership_not_active`、`invalid_signature`、`space_mismatch`、`key_mismatch`、`membership_revoked`、`role_denied`、`node_out_of_scope`、`credential_expired`、`path_unavailable`、`offline_write_paused`、`approval_unconfirmed`、`approval_conflict`、`stale_epoch`、`approval_expired`、`approval_not_pending`、`invalid_state`、`unsupported_capability`、`evidence_incomplete`、`review_required`、`bundle_stale`、`illegal_transition`、`unknown_push_event`；每个错误有用户说明、保留状态与唯一主要下一步。
- 定义极简 UX 门槛：一次扫码配对 ≤ 2 步，审批 ≤ 2 步，查看全部节点与工单为一次配对后的自动结果；1 个新概念（伴侣）；普通界面不出现协议、租约、票据、worktree、endpoint、`node_id`、`ticket_id`、`attempt_id`、mDNS、TXT 或 Noise；状态不只靠颜色；异常一键下一步；安全确认单独计。
- 明确范围边界：不实现 SuperBot 目标接收、交付规则变更、SSH 执行、生产发布、归档或主分支合并；不修改 change 2/3/6/8 的 requirement，只消费其命令、读请求、状态字典与错误码。

## Capabilities

### New Capabilities

- `mobile-companion`: 移动端一次配对、Space 级查看、复用路径降级、审批确认保真、推送脱敏、BYOK 只读展示与极简 UX 的可验收规格。

### Modified Capabilities

- 无。change 1 的配对与命令、change 2 的加密传输与路径选择、change 3 的 Agent/会话/模型标签、change 6 的 Space 授权与离线门禁、change 8 的工单交付状态机 requirement 均不改变；本 change 只消费其已冻结契约，不建立第二套身份、路径、会话、授权或工单语义。

## Impact

- 新增规格包 `/Users/hainagou-laikunqi/Developer/personal/lemonade/openspec/changes/mobile-companion/` 与对齐/验证文档 `/Users/hainagou-laikunqi/Developer/personal/lemonade/docs/app/verification/mobile-companion/`；本阶段不新增或修改业务代码、roadmap、approvals、生成文件或其他文档。
- 复用 change 2 的 `Noise_XX_25519_ChaChaPoly_SHA256`、`TransportAuth`、短期凭证续签、`DirectCandidate`/`PathSelector` 与 `path_unavailable`；change 3 的 `ListAgents`/`ListObservedSessions`/`GetObservedSession`、`approval.resolve`、`SessionIncarnation`、`unsupported_capability` 与模型标签；change 6 的 `SpaceMember`、`OfflineGate`、`AuthorizationDecision`、共享状态词汇与 `role_denied`/`credential_expired`/`space_mismatch`/`key_mismatch`；change 8 的 Ticket/Attempt/EvidenceBundle/ReviewDecision 读请求、`review_required`、`bundle_stale`、`illegal_transition` 与人工/策略验收门禁。
- 规格规定但本阶段不实现：移动配对流程、只读总览、审批确认状态、推送脱敏、BYOK 只读视图与错误恢复。后续实现与 E2E 验证按 `tasks.md` 在规格冻结和授权后进入交付流程。
- 验收门槛按 roadmap change 9 行、PRD §6.8/§6.9/§6.10/§6.12/§6.13/§6.14、流程 B、§9 12/13/14/15/16、§10 MVP 写入 spec 与对齐矩阵；roadmap 保持 `planned`，本阶段不声称人工批准，也不取得归档或发布授权。
