# Design

## 先定数据形状

本 change 是移动端伴侣规格，不新建业务真相。先把移动端持有的四个形状固定，再定义配对、审批与离线状态机。依赖方向是：一次性邀请 → `SpaceMember` → 已签目录缓存 → 连接路径 → 签名读请求 → 移动端投影；审批走反向的签名命令 → 节点确认 → 读请求刷新。移动端不写目录、不写工单、不写会话正文、不判定授权。

### MobileMember、邀请状态与配对视图

`MobileMember` 直接采用 change 6 的 `SpaceMember` 形状，字段为 `space_id`、`device_id`、`member_state`（`active`/`revoked`）、`role`、`node_scope[]`、`auth_version`、`directory_seq`、`credential_expires_at`、`authority_public_key`。移动端本地只缓存该成员记录、已签目录快照和最后已知投影，不写业务表。

配对 MUST 直接复用 change 1 的 `EnrollmentInvite` 状态（`issued`/`claimed`/`accepted`/`revoked`/`expired`）与认领状态（`pending`/`approved`/`rejected`/`expired`），不定义第二套 `PairingSession` 或状态值。邀请令牌只交付一次、服务端只保存带域分离摘要，原值不进入日志、审计或诊断，均沿用 change 1 已冻结规则。

移动端只持有只读配对视图 `MobilePairingView{invite_id, claim_id, space_id, pending_device_id, invite_state, claim_state, expires_at, can_confirm}`，由签名读请求或配对响应刷新；`can_confirm` 仅当本机是同一 Space 的 active owner 设备时为真。邀请首次认领由有效令牌和设备持有证明原子绑定，邀请转 `claimed`、认领转 `pending`；只有 active owner 可确认，确认成功原子转为 `accepted`/`approved`、成员 `active` 并递增授权版本；非 owner 确认被拒绝。相同设备相同证明重试返回同一认领；其他设备、已使用、过期或不可用邀请分别返回 `invite_consumed`、`invite_expired`、`invite_unavailable`；被撤销或未激活成员返回 `membership_revoked`、`membership_not_active`。

`authority_public_key` 在配对时固定为 Space 权威 Ed25519 公钥；目录快照必须用该公钥验签，验签失败返回 `invalid_signature`，`space_id` 不一致返回 `space_mismatch`；节点/设备 X25519 公钥与已签目录不一致返回 `key_mismatch`。

### MobileProjection 与只读视图

`MobileProjection` 是移动端缓存投影，字段固定：`space_id`、`auth_version`、`directory_seq`、`freshness`（`fresh`/`stale`/`offline`）、`control_plane_status`（`online`/`degraded_offline`/`reconnecting`）、`nodes[]`、`tickets[]`、`last_sync_at`、`pending_refresh[]`。它只用于展示，不参与授权，不作为审批或交付确认依据。

- `MobileNodeSummary{node_id, label, connection_status, control_plane_status, freshness, agents[], ticket_refs[], next_action}`。
- `MobileAgentView{agent, version, status, reason_code, capabilities[], models[], restrictions[]}`，只来自 change 3 的 `ListAgents` 探测结果；`models[]` 仅有 `id`、`display_name`、`is_default` 标签。
- `MobileTicketSummary{ticket_id, label, state, progress, risk, next_action, review_state, evidence_refs[]}`，只来自 change 8 的 `ticket`/`attempt`/`evidence`/`review`/`delivery` 读请求摘要；不复制完整工单正文或证据原件。

### MobileApproval 状态机

`MobileApproval{approval_id, command_id, ticket_id, node_id, decision, submitted_at, confirmed_at, epoch, state, authoritative_source, reason_code}` 表示一次移动端 `approval.resolve` 提交；`decision` 只能是 `approve`/`deny`。`epoch` 为提交前从签名会话快照读取的控制纪元，用于与节点事件核对，不改 change 3 字段。

```text
idle
  → sending                (签名命令已提交，等待节点权威结果)
  → confirmed_approved / confirmed_denied
                           (收到匹配的节点签名权威结果，approval_id/command_id/epoch/Space/节点范围一致)
  → awaiting_confirmation  (尚未收到节点权威结果，界面显示“已发送，等待确认”)
  → unconfirmed            (超时、离线、节点不可达或结果无法与本机提交匹配)
  → failed                 (稳定拒绝码：role_denied / stale_epoch / approval_expired / approval_not_pending / approval_conflict / invalid_state / unsupported_capability)

awaiting_confirmation / unconfirmed
  → confirmed_*            (按 command_id 幂等查询后收到匹配的节点权威结果)
  → failed                 (节点返回稳定拒绝码)
```

暂停 MUST 使用独立 `session.pause` 命令，不能作为 `MobileApproval` 结果。`MobilePause` 复用同一确认状态机，只有收到匹配的签名 `session.pause` 结果且签名会话快照显示 `paused` 并递增控制纪元后才进入 `confirmed_paused`。

不变量：只有 `confirmed_approved` 才能在界面显示“已批准”；`sending`、`awaiting_confirmation` 必须显示“已发送，等待确认”；`unconfirmed` 显示 `approval_unconfirmed` 并保留等待确认状态；推送、本地缓存、控制面目录投影、传输层接收回执都不是 `authoritative_source`。移动端用提交的 `command_id`/`approval_id` 关联节点 `accepted` 结果，并用 `approval.resolved` 事件的 `causation_id`、`epoch`、`status` 与签名会话快照核对；不要求 change 3 新增字段或响应外签名。旧纪元或空闲/重复输入不产生确认。

### PushEnvelope 与脱敏规则

`PushEnvelope{event_id, event_type, space_label, object_kind, object_label, occurred_at, state_hint, next_action}`，推送渠道为 APNS/FCM。

- `event_type` 白名单：`approval_requested`、`approval_resolved`、`agent_blocked`、`ticket_state_changed`、`delivery_ready`、`superbot_message`。
- 禁止字段：会话正文、assistant 文本、工具输出、diff 内容、模型密钥、API Key、OAuth token、Provider 凭据配置、模型请求体、邀请令牌、原始错误或堆栈。
- 推送事件按 `event_id` 去重，只触发按签名读请求刷新；推送中的 `state_hint` 不是权威状态，不得直接写成“已批准/已交付”。
- 未知 `event_type`、畸形载荷或无法匹配的Space标签返回 `unknown_push_event`，移动端忽略推送并刷新投影，不生成业务状态。

### 数据所有权

- 控制面：Space 目录、成员、撤销版本、一次性邀请、工单/Attempt/证据/评审、审计与全局写；离线时按 change 6 `OfflineGate` 暂停新配对、撤销同步与新工单。
- 节点 daemon：会话、审批、事件、worktree、原始产物与最终授权判定；审批确认只由节点产生。
- 中继：只转发端到端加密流，不保存推送正文、会话正文或模型密钥。
- 移动端：只持有 `MobileMember`、`MobileProjection`、`MobileApproval` 与已签目录缓存；不写业务真相，不保存会话正文，不录入或保存模型密钥。
- 模型密钥：只由目标机器上的 Agent CLI 管理；移动端只显示节点只读探测出的模型标签。

## 状态机

### 配对视图状态机（复用 change 1）

服务端状态直接沿用 change 1：邀请 `issued → claimed → accepted`（异常 `revoked`/`expired`），认领 `pending → approved`/`rejected`/`expired`。只有同一 Space 的 active owner 设备可确认认领。移动端只维护派生视图：

```text
unpaired
  → scanning         (用户扫码/输入邀请，等待认领结果)
  → confirming_owner (邀请为 claimed、认领为 pending，等待 active owner 确认)
  → active           (邀请 accepted、认领 approved、成员 active，刷新已签目录)
  → unpaired         (invite_unavailable / invite_expired / invite_consumed / 认领被拒或过期)
active
  → revoked          (成员被撤销或凭证过期)
  → unpaired/scanning (重新配对需新的单次邀请，按 change 1 身份规则)
```

不变量：邀请状态转换只由 change 1 控制面单一写者提交，移动端不定义或写入第二套配对状态；邀请令牌单次有效，重复使用返回 `invite_consumed`，过期 `invite_expired`，撤销/不可用 `invite_unavailable`；所有配对与撤销经控制面，离线时按 `offline_write_paused` 暂停；`active` 后才能按 Space 角色和节点范围读取节点与工单。

### 审批确认状态机

见 `MobileApproval` 状态机。不变量：节点确认必须绑定 `approval_id`、`command_id`、会话 `epoch`、Space 与节点范围；重复提交按 `command_id` 幂等，不创建第二个审批；被拒绝、过期或旧纪元不迁移到已批准；审批结果审计 append-only 写入，不记录模型密钥。

### 连接状态机

移动端复用 change 2/6 的 `PathSelection`：`IDLE → COLLECT_CANDIDATES → DEDUPE_SORT → TRY_TAILSCALE → TRY_LAN → TRY_RELAY → CONNECTED/PATH_UNAVAILABLE`。整体默认 3 秒、上限 5 秒，候选上限 8 个，直连预算耗尽后在预留 1 秒内尝试中继。结果写入 `ConnectionStatus`（`direct_lan`/`tailscale`/`relay`/`offline`/`unknown`），发现降级只进诊断。候选永不作为授权，授权仍由节点按已签目录与短期凭证判定。

## 命令、读请求与授权

移动端只使用已冻结契约，不新增命令族：

- 配对与目录：change 1 的一次性邀请与 change 6 的 `SpaceMember`、设备签名目录读（`lemonade.read-request.v1`）；`authority_public_key` 固定验签。
- 连接与通道：change 2 的 `TransportAuth`、Noise XX、短期凭证续签、`DirectCandidate`、`PathSelector`；路径不参与授权。
- 只读总览：change 1 会话快照、change 3 的 `ListAgents`/`ListObservedSessions`/`GetObservedSession`、change 8 的 `ticket`/`attempt`/`evidence`/`review`/`delivery`，全部为签名读请求。
- 审批：change 3 的 `approval.resolve`（仅 approve/deny，按 `command_id` 幂等；`viewer` 角色读可用、写命令以 `role_denied` 拒绝）；暂停使用 change 3 的独立 `session.pause`，不混入审批决定。

所有读取 MUST 校验签名、Space 关系、角色、节点范围、撤销版本、凭证有效期与快照有效性；所有写入 MUST 校验同一集合并追加 append-only 审计。移动端不创建工单、不启动或替换会话、不提交交付、不撤销设备、不修改 Agent/模型授权范围。

稳定错误码（复用优先，本 change 仅新增两个移动端本地码）：`invite_unavailable`、`invite_expired`、`invite_consumed`、`membership_not_active`、`invalid_signature`、`space_mismatch`、`key_mismatch`、`membership_revoked`、`role_denied`、`node_out_of_scope`、`credential_expired`、`path_unavailable`、`offline_write_paused`、`stale_epoch`、`approval_expired`、`approval_not_pending`、`approval_conflict`、`invalid_state`、`unsupported_capability`、`evidence_incomplete`、`review_required`、`bundle_stale`、`illegal_transition`；`approval_unconfirmed`（移动端本地：等待节点确认超时/不可达）与 `unknown_push_event`（移动端本地：忽略未知推送）不要求控制面新增码。每个错误码 MUST 有用户可读说明与唯一主要下一步；远端输出作为不可信数据，不用于拼接本地或远端命令。

## 离线与降级

- 控制面在线：读请求刷新为 `fresh`，配对、撤销同步、新工单等全局写可执行。
- 控制面 `degraded_offline`：已配对设备用未过期缓存目录与候选端点直连已有节点，已有中继租约在有效期内继续；新配对、邀请签发、撤销同步、新工单、交付提交与中继续期以 `offline_write_paused` 暂停；投影标记 `stale` 并显示最后同步时间。
- 节点不可达或路径全失败：`path_unavailable`，一键重试，不伪装局域网直连；不显示缓存内容为最新。
- 审批提交后节点不可达、超时或结果无法匹配：`approval_unconfirmed`，按 `command_id` 幂等查询/重试，不显示已批准，不产生第二个审批。
- 重连：先验签并校验 `directory_seq`/`auth_version` 单调，再按幂等键补齐暂停操作；重复请求返回 `replayed=true` 或等价结果，不重复创建成员、审批或工单。
- 凭证或快照过期：fail-closed，`credential_expired`，不承诺无限离线可用。

## UX 与步骤门槛

- 一次扫码配对 ≤ 2 步（扫码/邀请、确认），成功后自动列出全部已授权节点、Agent 与模型标签、工单，不逐台配对、不填写 IP 或端口。
- 审批 ≤ 2 步（查看请求、确认/拒绝）；一键暂停、重试、查看证据与查看诊断沿用 change 5/8 词汇。
- 1 个新概念：伴侣（首次出现给一句话解释）；其余沿用机器、节点、会话、模型、设备、工单、进展、风险、下一步。
- 普通界面 MUST NOT 出现协议、租约、票据、worktree、endpoint、`node_id`、`ticket_id`、`attempt_id`、mDNS、TXT、Noise、Provider、API Key 或模型密钥输入；内部信息只进折叠“连接详情/诊断”且脱敏。
- 状态使用 change 5/6 字典 `loading`/`empty`/`offline`/`in_progress`/`success`/`failure`/`stale`/`unsupported`，颜色不单独传意，必须同时有文字或图标；移动端复用连接状态词汇，不复制桌面布局。
- 高风险、不可逆、权限升级、预算或范围变化单独确认，不计入主流程步数；本地网络权限按系统规则说明用途，拒绝后走可用降级路径。

## 验证策略

本阶段只产出规格，以下为后续实现的可复跑验证契约，不在本阶段执行：

- 配对身份：一次性邀请重放、过期、撤销、非 owner 确认、跨 Space、目录验签失败与节点握手公钥不匹配由 domain/control/client 测试与 E2E 断言；配对成功后可见节点与工单数量等于授权范围。
- 只读与授权：viewer 可读不可审批、角色/范围不足、伪造发现提示、签名读请求校验由集成测试断言；缓存投影不显示最新，撤销后旧凭证被拒。
- 路径降级：直连优先于中继，候选严格按 Tailscale → 局域网 → 中继冻结顺序尝试，同一局域网在 Tailscale 不可达时直连优先于中继；mDNS 阻断/AP 隔离下 3 秒默认/5 秒上限经中继、来源标记与诊断脱敏由 transport/discovery 测试与注入传输 E2E 断言。
- 审批确认：提交后显示等待确认；节点确认前、超时、重放、旧纪元、拒绝、过期与离线均不显示已批准；用 `command_id`/`approval_id`、`approval.resolved` 事件 `causation_id`/`epoch` 与签名会话快照核对；暂停经独立 `session.pause` 确认；`command_id` 幂等由运行时测试与 E2E 断言。
- 推送脱敏：哨兵正文/密钥/模型请求体不出现在推送载荷、日志、缓存与诊断；未知事件忽略并刷新；推送不直接写业务状态。
- BYOK：无 Provider/API Key 入口；模型标签只来自节点只读探测；无可用组合时暂停并提示，不编造可用性。
- 稳定错误码与 UX：每个错误码有用户说明和唯一主要下一步；浏览器/设备 E2E 断言步骤数、1 新概念、无内部术语、状态不只靠颜色。
- 全量：`GOPROXY=off go test -race -count=1 ./...`、`go vet ./...`、`go build ./...`、`openspec validate mobile-companion --strict`、`python3 scripts/openspec_gate.py --repo . --no-validate`，保存真实输出。
- 独立审查：冻结规格包与对齐矩阵后由独立 verifier 终审；本阶段不写 approval、不声称人工批准、不归档或发布。
