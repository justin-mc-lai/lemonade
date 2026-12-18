# Spec Delta

## Purpose

把 change 2/3/6/8 已交付的加密路径、Agent 探测与审批、Space 授权与离线门禁、工单交付闭环接到移动端伴侣：手机扫一次码获得 Space 级访问，查看同一 Space 全部已授权节点与工单；直连可达时优先于中继，直连候选按 Tailscale → 局域网 → 中继顺序尝试；审批必须收到节点确认才显示已批准；推送不含会话正文、模型密钥或模型请求体；BYOK 只使用目标节点已装 Agent CLI 与已配置模型。本规格只定义可验收行为，不实现代码，不修改已冻结契约。

## ADDED Requirements

### Requirement: 一次配对获得 Space 级节点与工单访问

移动端 MUST 支持通过短期、单次使用的二维码或邀请完成一次配对，产生 Space 级成员身份；配对 MUST 直接复用 change 1 的 `EnrollmentInvite` 状态（`issued`/`claimed`/`accepted`/`revoked`/`expired`）与认领状态（`pending`/`approved`/`rejected`/`expired`），只有同一 Space 的 active owner 设备确认后成员才转为 `active`，MUST NOT 定义第二套邀请或配对状态。配对成功后 MUST 自动列出同一 Space 内全部已授权节点与工单，MUST NOT 要求逐台配对或填写 IP、端口。节点与工单可见性 MUST 只按已签目录中的成员、角色、节点范围、撤销版本与凭证有效期裁剪。局域网可见性、mDNS 提示、IP 地址或 Tailscale 身份 MUST NOT 作为授权依据。

#### Scenario: 扫码一次查看全部授权节点与工单
- **WHEN** 手机扫码并提交有效邀请令牌与持有证明，既有 active owner 确认待确认认领后成员变为 active
- **THEN** 手机自动看到同一 Space 全部已授权节点与工单，不逐台配对，响应不含未授权节点或工单

#### Scenario: 非 owner 不能确认认领
- **WHEN** collaborator、viewer 或其他非 owner 设备尝试确认手机认领
- **THEN** 系统以既有角色/邀请拒绝码拒绝，认领保持 `pending`，不创建 active 成员或返回节点与工单

#### Scenario: 邀请重放、过期与撤销
- **WHEN** 同一邀请被第二次认领、已过期或被撤销，或令牌不可用
- **THEN** 系统以 `invite_consumed`/`invite_expired`/`invite_unavailable` 拒绝，不签发成员身份，不返回节点或工单列表

#### Scenario: 发现可见但未授权
- **WHEN** 手机能收到某节点局域网公告，但该设备未在目录中被授权或角色/范围不允许
- **THEN** 读请求被 `role_denied`/`membership_revoked`/`node_out_of_scope` 拒绝，不显示该节点会话与工单

#### Scenario: 撤销、过期或跨 Space
- **WHEN** 设备被撤销、凭证过期、配对所属 `space_id` 与目标节点目录不一致、已签目录快照无法由固定 Space 权威 Ed25519 公钥验签，或节点握手公钥与已签目录节点 X25519 公钥不一致
- **THEN** 节点或控制面分别以 `membership_revoked`/`credential_expired`/`space_mismatch`/`invalid_signature`/`key_mismatch` 拒绝，不返回节点与工单内容

### Requirement: 复用已冻结连接与路径降级契约

移动端 MUST 复用 change 2/6 的 `DirectCandidate`、`PathSelector`、`Noise_XX_25519_ChaChaPoly_SHA256`、`TransportAuth` 与短期凭证续签。直连可达时 MUST 优先于中继；候选尝试顺序 MUST 保持 change 2/6 已冻结的 Tailscale → 局域网（mDNS、二维码/邀请、目录端点提示、缓存端点）→ 中继，同一局域网在 Tailscale 不可达或不在候选时经局域网直连。受限或外网经 Tailscale 或中继；整体默认 3 秒、硬上限 5 秒，候选最多 8 个，直连预算耗尽后在预留 1 秒内尝试中继。整体 MUST NOT 停留在搜索中；无可用路径 MUST 返回 `path_unavailable` 与尝试诊断，界面提供一键重试。发现结果 MUST 只作候选，不提升权限。

#### Scenario: Tailscale 可达时优先直连
- **WHEN** 手机与目标节点同时存在可达的 Tailscale 与局域网候选
- **THEN** 移动端按冻结顺序选择 `tailscale` 直连路径，不选择局域网或中继，不修改 change 2/6 的优先级

#### Scenario: Tailscale 不可达时局域网直连优先于中继
- **WHEN** 手机与目标节点在同一局域网且直连候选可达，Tailscale 不可用
- **THEN** 移动端选择 `lan` 直连路径并按目录公钥完成 Noise 握手，不建立中继连接

#### Scenario: AP 隔离经中继
- **WHEN** mDNS 组播被阻断或 AP 隔离导致所有直连不可达，中继可达
- **THEN** 移动端在 5 秒内选择 `relay`，来源标记为 `relay`，界面显示经中继，不伪装局域网直连

#### Scenario: 无可用路径
- **WHEN** Tailscale、局域网各来源与中继均不可用，或总预算到期
- **THEN** 移动端返回 `path_unavailable` 与降级原因、关闭失败连接，界面只给一个主要下一步（重试）

#### Scenario: 发现提示不授权
- **WHEN** 攻击者发布与目录公钥指纹不符的公告或伪造端点提示
- **THEN** 候选被丢弃或握手在固定公钥校验处失败，不发送业务请求、不显示节点内容

### Requirement: 只读查看节点、Agent、模型标签、会话与工单

移动端 MUST 仅通过签名读请求展示数据：change 1 会话快照、change 3 的 `ListAgents`/`ListObservedSessions`/`GetObservedSession`、change 8 的 `ticket`/`attempt`/`evidence`/`review`/`delivery`。移动端 MUST 只展示节点在线状态、Agent 可用性、已配置模型标签、会话摘要、工单状态、里程碑、Attempt、进展、风险、下一步与交付证据分组，MUST NOT 把完整会话正文、原始证据或模型密钥复制到控制面、中继或移动端持久缓存。控制面离线时 MUST 显示最后已知投影并标 `stale`，不显示为最新。

#### Scenario: 只读查看同 Space 资源
- **WHEN** 已配对手机在授权范围内打开总览
- **THEN** 能看到节点在线状态、Agent 可用性与已配置模型标签、授权节点的会话摘要、工单状态、里程碑、Attempt、进展、风险、交付证据分组与下一步，均来自签名读请求

#### Scenario: viewer 可读不可审批
- **WHEN** 角色为 viewer 的设备查看节点或工单后提交审批命令
- **THEN** 查看成功，写命令按 change 2/3 语义返回 `role_denied`，不执行动作、不改变审批状态

#### Scenario: 离线查看保留降级标记
- **WHEN** 控制面离线但某节点直连读仍可用
- **THEN** 移动端显示最后已知投影、`stale` 标记和最后同步时间，不把缓存显示为最新

### Requirement: 审批必须收到节点确认才显示已批准

移动端提交 `approval.resolve`（仅 approve/deny）后 MUST 先显示“已发送，等待确认”；只有收到与本次提交的 `command_id`、`approval_id`、`epoch` 匹配的节点签名权威结果或事件，且签名会话快照状态已迁移时，才 MAY 显示已批准或已拒绝。暂停 MUST 使用独立 `session.pause`，在匹配的签名结果与 `paused` 快照到达后才显示已暂停。本地缓存、推送、传输层回执和投影 MUST NOT 作为权威状态；超时、离线、旧纪元、过期、重复或无法匹配时 MUST NOT 显示已批准，按 `command_id` 幂等查询或重试。

#### Scenario: 节点确认前不显示已批准
- **WHEN** 手机提交批准但节点尚未返回最终确认
- **THEN** 界面只显示“已发送，等待确认”，不显示已批准，不把本地提交写成会话状态

#### Scenario: 节点确认后显示真实结果
- **WHEN** 节点返回 `accepted` 与 `approval.resolved`，移动端用本次提交的 `command_id`/`approval_id` 关联结果，`approval.resolved` 的 `causation_id`、`epoch`、`status` 与签名会话快照核对一致且会话状态已迁移
- **THEN** 界面按节点结果显示已批准或已拒绝并写入 append-only 审计；不要求 change 3 新增字段或响应外签名，传输层接收回执不算确认

#### Scenario: 暂停必须独立确认
- **WHEN** 手机提交 `approval.resolve` 且决定为 pause，或提交 `session.pause` 后尚未收到匹配结果与 `paused` 快照
- **THEN** 前者以既有 `invalid_payload` 拒绝；后者界面保持“已发送，等待确认”，只有匹配的签名结果和 `paused` 状态/递增纪元到达后才显示已暂停

#### Scenario: 超时与未确认
- **WHEN** 提交后超时、离线、节点不可达或返回结果无法与本机提交匹配
- **THEN** 界面保持等待确认或显示 `approval_unconfirmed`，按 `command_id` 查询真实状态，不显示已批准、不重复提交

#### Scenario: 旧纪元、过期或冲突
- **WHEN** 节点返回 `stale_epoch`、`approval_expired`、`approval_not_pending`、`approval_conflict` 或 `invalid_state`
- **THEN** 界面显示对应稳定错误与唯一主要下一步，不迁移到已批准，不修改当前会话状态

### Requirement: 推送不含会话正文或模型密钥

推送通知 MUST 使用白名单事件类型：`approval_requested`、`approval_resolved`、`agent_blocked`、`ticket_state_changed`、`delivery_ready`、`superbot_message`。推送载荷 MUST 只包含事件 ID、类型、Space 与对象标签、时间、稳定状态提示与唯一下一步；MUST NOT 包含会话正文、assistant 文本、工具输出、diff 内容、模型密钥、API Key、OAuth token、模型请求体、邀请令牌、原始错误或堆栈。推送 MUST 按 `event_id` 去重，仅触发签名读请求刷新，MUST NOT 直接把状态写为已批准或已交付。未知或畸形事件 MUST 返回 `unknown_push_event` 并被忽略。

#### Scenario: 哨兵正文与密钥不入推送
- **WHEN** 会话正文、模型请求体或密钥哨兵出现在节点事件或测试夹具中
- **THEN** 推送载荷、日志、移动端缓存和诊断均不含哨兵，移动端只收到事件类型与对象标签

#### Scenario: 推送不冒充权威状态
- **WHEN** 收到 `approval_resolved` 推送但尚未完成签名读请求刷新
- **THEN** 界面保持上次权威状态或等待确认，不因推送显示已批准

#### Scenario: 未知推送事件
- **WHEN** 收到未知 `event_type` 或畸形载荷
- **THEN** 移动端以 `unknown_push_event` 忽略该推送并刷新投影，不生成业务状态

### Requirement: BYOK 只读使用已装 Agent 与已配置模型

移动端 MUST 只显示节点 change 3 只读探测出的已安装 Agent、可用性、能力、已配置模型标签与 SuperBot 暂停原因。移动端 MUST NOT 提供 Provider、API Key、模型密钥输入、保存、测试、轮换、删除或跨节点同步入口，MUST NOT 读取或发送模型请求体。无可用 Agent/模型组合时 MUST 提示用户在本机 Agent 配置或切换节点，MUST NOT 编造模型可用性或阻断人工查看与审批。

#### Scenario: 只读模型标签
- **WHEN** 手机查看节点 Agent 与模型状态
- **THEN** 仅显示 `ListAgents` 返回的模型标签与可用性，无密钥字段，不触发模型 Provider API 调用

#### Scenario: 无 Provider 入口
- **WHEN** 用户浏览移动端普通界面与设置
- **THEN** 不存在 Provider/API Key 配置、测试或同步入口，模型配置仍由目标机器 Agent CLI 管理

#### Scenario: 无可用组合
- **WHEN** 目标节点没有可用 Agent 或已配置模型
- **THEN** 手机显示暂停原因并提示在本机 Agent 配置或换节点，人工查看与审批继续可用

### Requirement: 稳定错误码与一键下一步

移动端 MUST 为已冻结稳定错误码与移动端本地码 `approval_unconfirmed`、`unknown_push_event` 提供用户可读说明、保留状态说明与唯一主要下一步。邀请、授权、连接、离线、工单与审批错误 MUST 复用 change 1/2/3/6/8 的既有稳定码，MUST NOT 要求控制面新增错误码；完整错误码集合见 design。远端输出作为不可信数据，MUST NOT 用于拼接本地或远端命令。

#### Scenario: 错误码对应一步恢复
- **WHEN** 出现任一已冻结稳定码或移动端本地码
- **THEN** 界面用用户词汇说明发生什么、保留了什么，并只提供一个主要下一步（重新扫码、等待重连、重试、查看证据或在本机 Agent 配置模型）；邀请错误区分 `invite_unavailable`/`invite_expired`/`invite_consumed`，身份错误区分 `space_mismatch`/`invalid_signature`/`key_mismatch`

### Requirement: 离线暂停与重连幂等补齐

控制面离线时移动端 MUST 按 change 6 `OfflineGate` 暂停新配对、撤销同步、新工单、交付提交与中继续期，返回 `offline_write_paused`；已有直连读与本地会话继续。重连后 MUST 验签并校验 `directory_seq`/`auth_version` 单调，按幂等键补齐暂停操作，不重复创建成员、审批或工单。

#### Scenario: 离线暂停全局写
- **WHEN** `OfflineGate` 处于 `degraded_offline`
- **THEN** 新配对、撤销同步、新工单、交付提交与中继续期以 `offline_write_paused` 拒绝；已有直连读与本地会话继续，恢复后按幂等键补齐

### Requirement: 凭证过期 fail-closed

凭证、离线宽限期或目录快照过期后，移动端与节点 MUST 拒绝新连接、新读请求与新命令，MUST NOT 承诺无限离线可用。

#### Scenario: 过期 fail-closed
- **WHEN** 凭证、离线宽限期或目录快照到期
- **THEN** 移动端与节点拒绝新连接、新读请求与新命令，不承诺无限离线可用

### Requirement: 授权、角色与审计

所有移动端读请求与写命令 MUST 校验签名、Space 关系、角色、节点范围、撤销版本、凭证有效期与快照有效性。配对、成员撤销、审批提交与确认、推送触达 MUST 写 append-only 审计，审计 MUST NOT 记录模型密钥、会话正文或邀请令牌。节点 MUST 对每条连接独立做出最终授权判定；中继 MUST 只转发端到端加密流且不保存业务内容。移动端 MUST NOT 创建工单、启动或替换会话、提交交付、撤销设备或更改 Agent/模型授权范围。

#### Scenario: 越权或撤销被拒绝
- **WHEN** 角色、节点范围、撤销版本或凭证有效期不满足，或设备被撤销
- **THEN** 读请求与写命令被拒绝，不写业务状态，审计记录拒绝原因且不含密钥

#### Scenario: 审计不可伪造
- **WHEN** 手机提交审批或确认节点结果
- **THEN** 审计 append-only 写入，操作者、依据、结果与时间可追溯，人工审批不被代理或伪造

#### Scenario: 移动端不越界写
- **WHEN** 移动端请求创建工单、启动/替换会话、提交交付、撤销设备或更改 Agent/模型授权范围
- **THEN** 操作被拒绝并不产生业务对象；这些能力仍由已冻结的控制面/桌面流程承担

### Requirement: 极简 UX 与界面风格门槛

移动端普通界面 MUST 使用机器、节点、会话、模型、设备、工单、进展、风险、下一步、连接状态等用户词汇，MUST NOT 出现协议、租约、票据、worktree、endpoint、`node_id`、`ticket_id`、`attempt_id`、mDNS、TXT、Noise、Provider、API Key 或模型密钥输入；内部信息只进折叠的“连接详情/诊断”且脱敏。一次扫码配对 MUST ≤ 2 步，审批 MUST ≤ 2 步，异常路径 MUST 有一键下一步，首启 MUST 只引入 1 个新概念（伴侣）。状态 MUST 使用 change 5/6 共享字典 `loading`/`empty`/`offline`/`in_progress`/`success`/`failure`/`stale`/`unsupported` 与连接状态词汇，颜色 MUST NOT 是唯一区分手段。移动端 MUST 复用共享状态定义，不复制桌面完整布局。

#### Scenario: 配对与审批步骤
- **WHEN** 用户完成配对并审批一次请求
- **THEN** 配对只要求扫码/邀请与确认两步，审批只要求查看与确认/拒绝两步，不逐台配对、不手工选路

#### Scenario: 一个新概念与无内部术语
- **WHEN** 用户首次进入移动端伴侣
- **THEN** 只引入“伴侣”一个新概念并给一句话解释，普通界面无协议、租约、票据、worktree、endpoint、内部 ID 或密钥输入

#### Scenario: 状态不只靠颜色
- **WHEN** 界面显示连接、审批与工单状态
- **THEN** 每种状态同时有文字或图标，颜色不是唯一线索

### Requirement: 范围边界与冻结契约复用

本 change MUST 只交付规格，MUST NOT 实现代码、修改 roadmap、写 approvals、归档、合并主分支或发布生产。MUST NOT 实现 SuperBot 目标接收（change 10）、委托监督（change 11）、工单交付规则变更（change 8）、SSH 节点引导执行（change 7）或生产发布。MUST 消费 change 2/3/6/8 的命令、读请求、状态字典与错误码，MUST NOT 修改其 requirement，MUST NOT 建立第二套会话、租约、目录、授权或工单语义。本规格阶段 MUST NOT 声称人工批准或取得归档/发布授权。

#### Scenario: 规格阶段边界
- **WHEN** 本 change 的规格包交付
- **THEN** 只包含规格包、对齐矩阵与验证输出文档，不产生业务代码、roadmap 状态变更、approval 记录或生产发布

#### Scenario: 范围外能力不在本 change
- **WHEN** 请求 SuperBot 建单、委托监督、SSH 执行、交付规则变更、归档或发布
- **THEN** 本 change 不实现这些能力，不伪造人工批准，不取得归档或发布授权

#### Scenario: 复用已冻结契约
- **WHEN** 实现后续引用连接、会话、授权或工单行为
- **THEN** 必须调用 change 2/3/6/8 既有命令与状态机，不新增并行 lease、Session、授权或工单语义，不修改其 requirement
