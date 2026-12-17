# Spec Delta

## Purpose

在保持 change 1 目录快照签名与单调版本规则不变的前提下，允许 active 设备通过签名读请求获取已签目录快照并缓存，允许节点发布已签端点提示（Tailscale 与局域网地址）供客户端固定节点公钥、选择直连候选和离线直连。

## MODIFIED Requirements

### Requirement: 已签名目录快照与版本单调

控制面 SHALL 在 active 成员、角色、节点范围或节点状态变化时递增 `auth_version` 并签发新 `directory_seq`；无授权变化时有效期续签 MUST 递增 `directory_seq` 且保持 `auth_version` 与授权状态不变。节点发布或更新端点提示时 MUST 递增 `directory_seq` 并保持 `auth_version` 不变。快照 MUST 绑定 Space、两个版本、签发与有效时间、授权状态以及各节点的已签端点提示；节点和设备 MUST 拒绝签名无效、Space 不符、任一版本倒退或同序号不同摘要的快照。active 节点与 active 设备 MAY 通过签名读请求获取或订阅新快照；设备 `GetDirectorySnapshot` MUST 使用 `SignerKind=device`、`target_service=control`、`request_kind=directory_snapshot`、`target_id=space_id`，`WatchDirectoryVersion` MUST 使用 `request_kind=watch_directory` 且同样限定 `SignerKind=device`、`target_service=control`、`target_id=space_id`，只返回给目录中 active 且角色合法的设备。设备 MUST 固定由配对/二维码/所有者提供的 Space 权威公钥，不信任未经固定的临时权威密钥。

#### Scenario: 授权变更签发新快照
- **WHEN** 控制面确认成员、调整范围或撤销设备
- **THEN** 控制面签发 `directory_seq` 与 `auth_version` 都递增且可用 Space 权威公钥验证的目录快照

#### Scenario: 无授权变化的有效期续签
- **WHEN** 当前快照接近 `valid_until` 但授权成员、角色、范围和节点状态未变化
- **THEN** 控制面签发 `directory_seq` 更高、`auth_version` 相同、授权状态相同且 `valid_until` 延长的新快照

#### Scenario: 节点发布或更新端点提示
- **WHEN** active 节点使用节点 Ed25519 私钥签署并提交合法的 Tailscale/局域网端点地址
- **THEN** 控制面校验节点身份、active 状态、地址格式与数量上限，递增 `directory_seq`、保持 `auth_version` 不变并签发包含端点提示的新快照；旧快照重放和非法/通配地址被拒绝

#### Scenario: 已撤销节点更新端点提示
- **WHEN** 已撤销或签名无效的节点提交端点提示更新
- **THEN** 控制面拒绝且不改变快照中的端点提示与目录版本

#### Scenario: 篡改或跨 Space 快照
- **WHEN** 节点或设备收到签名被篡改或 `space_id` 不匹配的目录快照
- **THEN** 节点或设备拒绝快照并保留最后一次有效授权状态，不应用其中任何变更

#### Scenario: 旧版本重放
- **WHEN** 节点或设备收到 `directory_seq` 更低的旧快照，或相同 `directory_seq` 但摘要不同的快照
- **THEN** 节点或设备拒绝且不降低本地授权版本或延长旧快照有效期

#### Scenario: 未授权节点或设备读取快照
- **WHEN** 未登记、已撤销、角色无效或签名无效的节点/设备请求目录快照或目录变更订阅
- **THEN** 控制面拒绝且不返回设备、角色或节点目录

#### Scenario: active 设备读取并缓存快照
- **WHEN** 已确认的 active 设备使用固定权威公钥和签名读请求获取目录快照
- **THEN** 控制面返回最新已签快照，设备验签后缓存节点 X25519 公钥、端点提示、版本与有效期；控制面离线且缓存未过期时设备仍可直连节点，缓存过期后 fail-closed 并拒绝新连接

#### Scenario: 被撤销设备读取快照
- **WHEN** 已撤销设备提交签名目录读请求
- **THEN** 控制面返回 `membership_revoked` 且不返回快照内容

## ADDED Requirements

### Requirement: 节点端点提示发布字段

节点端点提示更新 MUST 由节点 Ed25519 私钥签署 `NodeEndpointUpdate`（域 `lemonade.node-endpoints.v1`），规范字段 tag 固定为：1 `schema_version`(u32=1)、2 `space_id`(text)、3 `node_id`(text)、4 `op_id`(text)、5 `endpoints`(list of struct `{1 kind:text, 2 address:text}`)、6 `nonce`(text，16 字节随机值 base64url 无填充)、7 `issued_at`(u64, unix ms)、8 `expires_at`(u64, unix ms)。

#### Scenario: 节点发布端点提示
- **WHEN** active 节点提交由自身密钥签名的 Tailscale 与局域网端点提示
- **THEN** 控制面递增 `directory_seq`、保持 `auth_version` 不变并签发包含端点提示的新快照，客户端可按节点 ID 查询并校验公钥指纹

### Requirement: 节点端点更新签名与控制面响应

Ed25519 签名 MUST 覆盖 `SignedBytes("lemonade.node-endpoints.v1", struct(tags 1..8))`，作为独立 `bytes(64)` 字段随 RPC 请求传输；RPC 请求字段 MUST 包含 space_id、node_id、op_id、endpoints、nonce、issued_at、expires_at、signature。控制面 MUST 校验签名、节点 active 与 Space 一致并写审计；更新 MUST 递增 `directory_seq`、保持 `auth_version` 不变并签发新快照，响应 MUST 返回 node_id、space_id、auth_version、directory_seq、applied_directory_seq、replayed 与 snapshot。

#### Scenario: 已撤销或非法签名节点更新端点提示
- **WHEN** 已撤销节点、签名无效节点或非节点密钥提交端点提示更新
- **THEN** 控制面以 `node_revoked` 或 `invalid_signature` 拒绝且不改变端点提示、目录版本或审计成功记录

### Requirement: 端点提示幂等、时间窗口与重放

请求处理顺序 MUST 为：结构校验与节点签名/active 校验；幂等查重；时间窗口校验；应用更新。幂等作用域 MUST 为 `node_endpoint_op`，键为 `(space_id, node_id, op_id)`：同键同请求摘要（覆盖完整签名请求规范字节）MUST 返回 `replayed=true`、`applied_directory_seq` 为原应用序号、`directory_seq` 与 `snapshot` 为当前最新已签快照，且 MUST NOT 新增快照或成功审计；同键不同摘要 MUST 返回 `idempotency_conflict`。无幂等记录时，`issued_at` MUST 在可信时间 5 分钟内且 `expires_at` 晚于当前、不超过 `issued_at`+10 分钟，否则返回 `request_expired`（含过期重试）；旧快照重放 MUST 因 `directory_seq` 倒退被拒绝。

#### Scenario: 幂等重试与冲突
- **WHEN** 同一节点以相同 `op_id` 和相同签名请求重试端点更新（即使已过原时间窗口），或以相同 `op_id` 提交不同请求
- **THEN** 相同请求返回 `replayed=true` 与原 `applied_directory_seq`，同时返回当前最新 `directory_seq` 与已签快照且不新增快照；不同请求返回 `idempotency_conflict`

#### Scenario: 过期更新与旧快照重放
- **WHEN** 节点提交无幂等记录且签发/过期时间超出允许窗口的端点更新，或客户端收到更低 `directory_seq` 的旧快照
- **THEN** 控制面返回 `request_expired`，节点/设备拒绝旧快照且不应用其中端点提示

### Requirement: 端点提示格式校验

控制面 MUST 拒绝空主机、通配地址（`0.0.0.0`、`::`、`*`）、非法端口、未知端点类型、重复地址或超过 8 条的端点提示并返回 `invalid_payload`；快照中端点提示 MUST 按节点 ID 与端点类型稳定排序，旧快照缺少端点字段时按空列表解码。

#### Scenario: 非法端点提示
- **WHEN** 节点提交通配地址、空地址、非法端口、未知类型、重复地址或超过上限的端点提示
- **THEN** 控制面返回 `invalid_payload` 且不签发新快照

### Requirement: 多监听与端点提示映射

节点 daemon MUST 支持重复配置非通配 `--direct-listen host:port`（发布 kind `lan`）与 `--tailscale-listen host:port`（发布 kind `tailscale`）；每个监听地址 MUST 对应一个 TLS/Noise/HTTP2 listener，发布端点提示集合 MUST 与已绑定监听地址逐一对应且不超过 8 条。mDNS SRV MUST 使用第一个 LAN listener 的地址与端口。

#### Scenario: 多监听与端点提示映射
- **WHEN** daemon 配置一个 LAN 监听与一个 Tailscale 监听并启动
- **THEN** 两个 listener 均可完成加密通道，目录快照中节点端点提示分别标记 `lan` 与 `tailscale` 且地址与已绑定端口一致
