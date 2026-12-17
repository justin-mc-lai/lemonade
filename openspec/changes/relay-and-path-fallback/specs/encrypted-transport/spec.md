# Spec Delta

## Purpose

为已配对的客户端与节点提供端到端加密的远程连接能力：默认不开放节点入站端口，直连可达时优先 Tailscale/局域网，否则由节点主动出站连接的中继转发密文；通道授权继续服从 Space 目录、角色、节点范围、撤销版本和短期凭证。

## ADDED Requirements

### Requirement: Noise XX 握手与传输帧

客户端与节点 MUST 使用 `github.com/flynn/noise` v1.1.0 的 `Noise_XX_25519_ChaChaPoly_SHA256` 握手并加密全部应用字节流。握手消息 MUST 使用 2 字节大端长度前缀；传输帧 MUST 使用 4 字节大端长度前缀 `L` 表示密文长度（不含前缀），密文为 `L` 字节含 16 字节 AEAD tag，明文为 1 字节类型加负载。应用负载上限 65536 字节，明文帧上限 65537，密文 `L` 合法范围 `[17,65553]`；越界、解密失败或 nonce 异常 MUST 关闭连接。

#### Scenario: 正常双向握手与加密流
- **WHEN** 持有目录中节点 X25519 公钥的客户端连接节点并完成 Noise XX 握手
- **THEN** 双方得到一致的握手哈希与传输密钥，后续 HTTP/2/ConnectRPC 字节流只能以密文形式出现在链路和中继上

#### Scenario: 传输帧边界
- **WHEN** 应用层写入 65536 或 65537 字节，或收到长度前缀 `L=16`、`L=65554` 的帧
- **THEN** 65536 字节写入单帧、65537 字节拆分为多帧；`L=16` 与 `L=65554` 被拒绝并关闭连接，nonce 不得回绕或复用

#### Scenario: 握手篡改
- **WHEN** 握手消息被修改或截断
- **THEN** AEAD 校验或哈希校验失败，连接关闭且不建立 HTTP/2 会话

### Requirement: 固定节点公钥与 Noise 参考互通

客户端 MUST 固定 Space 已签目录快照中该节点的 X25519 公钥并校验握手得到的远端静态公钥；不匹配、握手消息篡改、重放旧握手或低阶公钥 MUST 导致连接失败且不得发送业务请求。实现 MUST 通过公开 Noise XX 标准测试向量或与 `flynn/noise` 参考实现的帧互通测试验证握手与传输帧。

#### Scenario: 节点公钥不匹配
- **WHEN** 中间人或伪造发现提示提供不同 X25519 公钥的节点
- **THEN** 客户端在握手阶段拒绝远端静态公钥，不提交命令、不发送读请求

#### Scenario: 标准向量与参考实现互通
- **WHEN** 使用固定静态密钥与确定性临时密钥运行 Noise XX 握手
- **THEN** 三条握手消息密文与公开 Noise XX 向量一致，且与 `flynn/noise` 参考握手状态机逐帧互通

### Requirement: 通道授权帧格式与未授权拒绝

Noise 通道明文帧类型 MUST 为：`0x00` 应用数据、`0x01` 通道授权请求/续签（负载为 `TransportAuth` 规范字节）、`0x02` 授权成功（空负载）、`0x03` 授权错误（2 字节大端长度加 UTF-8 稳定错误码，最大 1024 字节）。节点 MUST 在收到有效 `0x01` 并返回 `0x02` 后才处理 HTTP/2 字节；未完成初始授权前收到 `0x00`/`0x02`/`0x03`、畸形授权帧或错误帧长度 MUST 关闭连接。

#### Scenario: 授权请求、确认与错误帧
- **WHEN** 客户端在 Noise 握手完成后发送类型 `0x01` 授权请求帧，或发送畸形长度/未授权数据帧
- **THEN** 节点在授权成功时返回类型 `0x02` 空负载确认后才开始处理 HTTP/2 字节；授权失败时返回类型 `0x03` 错误帧（2 字节大端长度加稳定错误码）并关闭连接，未授权数据帧直接关闭连接

### Requirement: TransportAuth 字段与签名覆盖

`TransportAuth` MUST 使用 `domain.Encode` struct 编码并固定字段 tag：1 `schema_version`(u32=1)、2 `space_id`、3 `node_id`、4 `device_id`、5 `device_x25519_public`(32B)、6 `node_x25519_public`(32B)、7 `channel_binding`(32B)、8 `nonce`(base64url)、9 `issued_at`、10 `expires_at`、11 `signature`(64B)。Ed25519 签名 MUST 覆盖 `SignedBytes("lemonade.transport-auth.v1", tags 1..10)` 且不覆盖 tag 11；类型 `0x01` 帧负载 MUST 为 tags 1..11 的完整规范字节。

#### Scenario: 签名覆盖范围
- **WHEN** 节点验证类型 `0x01` 帧中的 `TransportAuth`
- **THEN** 节点只对 tags 1..10 的规范字节验签，修改 tags 1..10 任一字段导致验签失败，仅修改 tag 11 不影响被签名规范字节

### Requirement: TransportAuth 固定字节测试向量

实现 MUST 用固定字段的字节测试向量验证 `TransportAuth` 的 tag 顺序、字段编码长度与签名覆盖范围；测试向量 MUST 固定 Space、节点、设备、公钥、握手哈希、nonce 与时间，并验证编码结果逐字节一致。

#### Scenario: 固定字节向量
- **WHEN** 使用固定 Space、节点、设备、公钥、握手哈希、nonce 与时间运行编码与签名
- **THEN** 生成的规范字节与固定测试向量逐字节一致，且 tag 11 签名不出现在被签名规范字节中

### Requirement: 设备通道授权绑定目录身份

客户端建立 Noise 通道后 MUST 发送由设备 Ed25519 私钥签名的通道授权，绑定 Space、节点、设备、设备 X25519 公钥、节点 X25519 公钥、Noise 握手哈希、随机 nonce、签发时间与到期时间；节点 MUST 在服务任何 NodeService 请求前验证签名、设备在已签目录中的 X25519 公钥、节点 active 状态、设备 active 状态、角色、节点范围、撤销版本与有效期。通道凭证有效期 MUST 不超过 10 分钟，默认 5 分钟；设备撤销、越界、过期或目录不可验证 MUST 被确定性拒绝，不得以发现提示、IP 或 Tailscale 身份替代授权。viewer MUST 被视为合法通道角色，可执行签名读取和订阅，写命令由既有 NodeService 授权返回 `role_denied`；无效角色 MUST 在通道授权阶段被拒绝。

#### Scenario: 授权设备建立通道
- **WHEN** 目录中 active 且范围覆盖该节点的设备提交有效签名通道授权
- **THEN** 节点返回成功确认并允许该通道调用 NodeService，同时记录设备身份用于后续撤销检查

#### Scenario: viewer 只读通道
- **WHEN** 目录中角色为 viewer 且范围覆盖该节点的设备建立通道
- **THEN** 通道授权成功，签名读取与订阅可用；提交写命令时 NodeService 返回 `role_denied`、不执行动作，并按 change 1 语义写入 `rejected` 终态与 `command.rejected` 事件；仅通道鉴权阶段在进入 NodeService 前拒绝的请求不写收件箱

#### Scenario: 未登记或公钥不匹配的设备
- **WHEN** 设备 ID 不存在于目录，或通道授权中的 X25519 公钥与 Noise 远端静态公钥或目录登记不一致
- **THEN** 节点以稳定授权错误拒绝，不服务任何业务请求

#### Scenario: 越界、无效角色与过期凭证
- **WHEN** 设备范围不包含该节点、角色无效或通道凭证已过期
- **THEN** 节点分别以 `node_out_of_scope`、`role_denied` 或 `credential_expired` 拒绝，且不写入命令收件箱

#### Scenario: 授权帧重放
- **WHEN** 把一条有效通道授权帧重放到另一条 Noise 握手哈希不同的连接
- **THEN** 节点因握手哈希绑定不匹配拒绝该连接

### Requirement: 短期通道凭证续签与长连接存活

已授权通道 MUST 支持在 Noise 连接内续签短期通道凭证：客户端在凭证到期前发送类型 `0x01` 的新签名通道授权帧（相同握手哈希、新 nonce 与到期时间），节点 MUST 重新按目录校验设备 active、角色、范围与撤销版本，更新该连接的到期时间并以类型 `0x02` 确认（失败以类型 `0x03` 返回稳定错误码）；续签失败或设备被撤销 MUST 关闭连接。续签控制帧 MUST 与 HTTP/2 数据流隔离，不得破坏活动订阅。中继与节点隧道 MUST 使用有界队列和写超时，并允许 HTTP/2 PING 或等价保活帧刷新流活动时间；慢客户端或停滞流 MUST 只被单独关闭并通知对端，不得阻塞其他流、隧道或节点事件持久化。

#### Scenario: 长订阅跨越凭证有效期
- **WHEN** 活动事件订阅的持续时间超过初始通道凭证有效期
- **THEN** 客户端在到期前完成续签，节点更新到期时间，订阅继续按序接收事件且无需重新建立业务会话

#### Scenario: 续签时已撤销
- **WHEN** 设备在续签前被撤销
- **THEN** 节点拒绝续签并关闭连接，订阅终止且不再返回事件

#### Scenario: 慢客户端隔离
- **WHEN** 一个经中继的客户端停止读取导致发送队列满或写超时
- **THEN** 中继关闭该客户端流并通知节点，其他客户端、同节点其他流和节点本地事件持久化保持可用

#### Scenario: 空闲流保活
- **WHEN** 订阅长时间无业务事件但 HTTP/2 保活帧持续通过
- **THEN** 中继不把该流误判为空闲并关闭

### Requirement: 节点默认不开放入站端口

节点 daemon MUST 默认只监听本机受限 Unix socket，不监听任何 TCP 入站端口；只有显式配置非通配、非 `0.0.0.0`、非 `::` 的直连监听地址时才可接受直连 TCP，并且 MUST 在外层使用 TLS、内层使用 Noise。中继模式下节点 MUST 只主动建立到中继的出站连接，不需要也不开放入站端口。

#### Scenario: 默认启动无 TCP 监听
- **WHEN** 以默认参数启动 `lemonade-daemon`
- **THEN** 进程只有本地 Unix socket，没有 TCP LISTEN 端口

#### Scenario: 中继模式无入站端口
- **WHEN** 节点仅配置中继 URL 并启动
- **THEN** 节点主动连接中继且本地没有 TCP LISTEN 端口，客户端仍可经中继访问节点

#### Scenario: 显式直连监听限制
- **WHEN** 配置通配地址 `0.0.0.0:port`、`[::]:port` 或空主机地址
- **THEN** daemon 启动失败并返回配置错误，不绑定通配监听

### Requirement: 无状态中继只转发密文

中继网关 `lemonade-relay` MUST 只维护按节点 ID 和连接 ID 索引的临时路由、连接计数、有界队列与限流/租约状态，不持久化业务载荷，不持有设备或节点私钥，不解析或解密 Noise 载荷。节点 MUST 主动出站连接中继注册隧道，注册 MUST 携带运维配置的隧道令牌并在 TLS 上校验；未认证或令牌错误的注册 MUST 被拒绝且不得替换已有合法隧道。客户端连接中继后，中继把字节流原样转发给节点隧道。中继日志 MUST 只包含节点 ID、连接/流 ID、字节计数与错误码，不包含业务明文、密文正文、令牌或密钥。中继 MUST 对单帧大小、单节点并发流、每连接发送队列、写超时和空闲连接设上限，并在隧道断开时关闭关联连接。

#### Scenario: 中继转发加密流
- **WHEN** 节点使用有效隧道令牌注册且隧道在线，客户端请求该节点
- **THEN** 中继分配临时连接 ID，将客户端与节点隧道之间的密文字节双向转发，双方完成 Noise 握手与 NodeService 调用

#### Scenario: 未认证隧道注册
- **WHEN** 客户端或错误节点尝试用缺失/错误令牌注册已有节点 ID 的隧道
- **THEN** 中继以认证失败拒绝，不替换已有隧道，也不影响现有连接

#### Scenario: 中继无法读取载荷
- **WHEN** 业务请求中包含唯一哨兵文本
- **THEN** 中继观察到的转发字节、中继日志和临时状态中均不出现该哨兵明文，中继没有可用密钥解密 Noise 帧

#### Scenario: 中继无节点路由
- **WHEN** 客户端请求的节点 ID 没有活动出站隧道
- **THEN** 中继拒绝连接且不排队、不缓存业务数据

#### Scenario: 隧道断开与重连
- **WHEN** 节点到中继的隧道断开
- **THEN** 中继关闭该节点关联的客户端连接，节点按退避重连并可重新注册；重连不恢复旧连接内容

#### Scenario: 隧道心跳与空闲超时
- **WHEN** 节点隧道空闲但按默认 15 秒发送 PING 心跳，或心跳停止超过默认 45 秒读超时
- **THEN** 中继响应 PONG 并刷新活动时间使隧道保持；心跳停止超过阈值时中继关闭隧道并清理关联流，节点退避重连

#### Scenario: 中继 TLS 证书校验
- **WHEN** 节点隧道或客户端使用不受 `--relay-ca` 或系统根信任的证书连接中继
- **THEN** TLS 握手失败，节点不发送隧道令牌、客户端不发送业务字节

#### Scenario: 中继限流与上限
- **WHEN** 客户端发送超过最大帧、超过并发流上限、发送队列满或长期空闲
- **THEN** 中继关闭违规连接并保留其他节点与其他流不受影响

### Requirement: 路径候选模型与稳定排序

客户端 MUST 按 Tailscale 直连、局域网直连、中继顺序探测路径。候选 MUST 为 `DirectCandidate{Kind, Source, Address}`，`Kind` 为 `tailscale` 或 `lan`，`Source` 为 `tailscale`、`mdns`、`qr`、`directory` 或 `cache`；二维码/邀请候选 MUST 标明 `Kind`（`tailscale` 或 `lan`）且 `Source=qr`，未标明时按 `lan`+`qr` 注入。候选 MUST 稳定排序：`tailscale` 类型优先于 `lan`；同类型来源顺序为 `tailscale`、`mdns`、`qr`、`directory`、`cache`，同来源保持输入顺序。目录/缓存候选 MUST 来自已验签快照中目标节点的端点提示并绑定 `node_id` 与节点 X25519 公钥指纹，快照有效时来源 `directory`，仅本地缓存或控制面不可达时来源 `cache`；端点提示只作候选，不表示在线或授权。

#### Scenario: Tailscale 优先
- **WHEN** 目录端点提示或调用方提供可达的 Tailscale 候选，且局域网候选也配置为可达
- **THEN** 客户端选择 `tailscale` 路径且不建立中继连接，诊断来源为 `tailscale`、`directory`、`cache` 或 `qr`

#### Scenario: 局域网直连与来源顺序
- **WHEN** Tailscale 不可达或本机未运行而局域网、二维码、目录或缓存候选可达
- **THEN** 客户端按 `mdns` → `qr` → `directory` → `cache` 的来源顺序选择 `lan` 路径完成加密流，诊断保留候选来源

#### Scenario: 目录与缓存来源区分
- **WHEN** 控制面本次刷新返回有效快照，或控制面不可达但本地缓存快照仍在有效期内
- **THEN** 来自快照端点提示的候选分别标记来源 `directory` 或 `cache`，快照过期后不生成候选并返回 fail-closed 授权错误

#### Scenario: 目录端点提示过期或伪造
- **WHEN** 目录快照过期、端点提示指向错误公钥的节点或提示中的地址不可达
- **THEN** 过期快照不被用于候选，错误节点在 Noise 固定公钥校验处失败，其余候选继续按顺序尝试且不发送业务请求

### Requirement: 路径探测超时、预算与降级

整体路径选择 MUST 在默认 3 秒、上限 5 秒内结束，并预留 `RelayReserve`（默认 1 秒）用于中继阶段。直连阶段截止时间 MUST 为整体截止时间减去 `RelayReserve`；单候选超时 MUST 为 `min(400ms, 剩余直连预算)`；候选最多尝试 8 个，直连预算耗尽的剩余候选 MUST 记录 `budget_exhausted` 并跳过。直连可达时 MUST 优先于中继；直连全部失败或直连阶段结束后 MUST 在剩余预留内尝试中继。无可用路径时 MUST 返回 `path_unavailable` 与尝试诊断，所有失败连接 MUST 关闭且不得留下未关闭连接或 goroutine。结果 MUST 包含目标 `node_id`、路径类型（`tailscale`、`lan` 或 `relay`）、结果来源（候选来源或中继结果的 `relay`）、每次尝试结果与稳定错误码。

#### Scenario: 直连全部失败降级中继
- **WHEN** 直连候选地址拒绝连接、超时或握手失败且中继可达
- **THEN** 客户端在预留预算内选择 `relay` 路径，结果明确标记 `Kind=relay`、`Source=relay` 而非伪装局域网

#### Scenario: 最大候选数仍能尝试中继
- **WHEN** 配置 8 个均不可达的直连候选且中继可达
- **THEN** 直连阶段在总预算减 1 秒预留内结束，剩余候选标记 `budget_exhausted`，中继在 1 秒预留内被尝试并成功，总耗时不超过 3 秒

#### Scenario: 无可用路径
- **WHEN** 直连与中继都不可用
- **THEN** 客户端返回 `path_unavailable`，附带目标节点标识、各候选路径类型、来源与失败原因码，所有失败连接均已关闭

#### Scenario: 路径诊断包含节点标识
- **WHEN** 客户端完成直连或中继路径选择或全部失败
- **THEN** 返回结果与尝试记录均包含目标 `node_id`、路径类型、结果来源、地址脱敏摘要和稳定错误码

### Requirement: Tailscale 探测与目录同步预算

Tailscale 候选地址 MUST 来自已签目录端点提示（`Source=directory`/`cache`）或调用方提供的二维码/显式目标地址（`Kind=tailscale`，`Source=qr`/`tailscale`，host:port）。`DetectTailscale` 只检查本机 Tailscale 状态，MUST 使用默认 500ms 上下文；命令缺失、失败、挂起或本机未运行时 MUST 跳过 Tailscale 候选并降级，不得作为授权依据。目录同步 MUST 受上下文截止时间约束，不得突破单候选或整体 5 秒预算。

#### Scenario: Tailscale 命令挂起或缺失
- **WHEN** `tailscale status --json` 挂起、失败或命令不存在
- **THEN** 探测在 500ms 预算内返回不可用并跳过 Tailscale 候选，路径选择继续尝试局域网或中继

#### Scenario: 目录同步超时
- **WHEN** 通道授权内目录同步阻塞超过 250ms 预算
- **THEN** 同步子上下文被取消，路径选择仍按剩余预算继续且不突破 5 秒总上限

### Requirement: 撤销设备使旧凭证与活动通道失效

节点 MUST 在控制面可达时同步最新已签目录快照，并在设备被撤销、角色/范围失效或通道凭证过期后关闭该设备已有加密连接；之后使用同一设备旧密钥、旧通道凭证或旧读请求的新连接 MUST 被拒绝。控制面离线时节点 MUST 继续使用仍有效的已签快照和未过期短期通道凭证，凭证过期或快照失效后 MUST fail-closed 拒绝新连接与新命令，并在重新上线同步撤销后收敛。

#### Scenario: 在线撤销关闭活动通道
- **WHEN** owner 撤销正在通过直连或中继访问节点的设备
- **THEN** 节点在目录同步后关闭该设备的 Noise 连接，正在进行的订阅终止且不再返回事件

#### Scenario: 撤销后旧凭证重连被拒
- **WHEN** 被撤销设备使用原设备密钥和原目录快照再次连接同一节点
- **THEN** 节点以 `membership_revoked` 拒绝，不创建会话、不提交命令

#### Scenario: 凭证过期 fail-closed
- **WHEN** 通道凭证超过有效期且未成功续签，或目录快照不可用/已过期
- **THEN** 节点拒绝建立或继续通道，不把缓存投影当作最新授权

### Requirement: 加密传输与本地 NodeService 行为一致

通过直连或中继加密通道暴露的 NodeService MUST 与本地 Unix socket 的既有行为一致：命令签名校验、收件箱幂等、审批、快照、事件订阅、错误码和秘密边界不得因传输路径改变。客户端与节点 MUST 不在日志、错误或新增持久状态中输出 Noise 私钥、设备私钥或通道授权签名原文；普通会话内容事件继续按 change 1 的本地内容持久化语义保存在节点 SQLite，只有 `secret` 载荷不得进入持久事件日志。中继 MUST 不保存任何业务载荷或密文正文。

#### Scenario: 经中继完成命令与订阅
- **WHEN** 客户端经中继路径提交会话命令、读取快照并订阅事件
- **THEN** 结果、审批状态、事件序号和错误码与本地 Unix socket 路径一致，重复命令仍只产生一次效果

#### Scenario: 秘密不落中继与日志
- **WHEN** 通过加密通道发送包含哨兵私钥、哨兵 `secret` 载荷或哨兵普通正文的请求
- **THEN** 中继日志、中继转发观察字节、中继临时状态、控制面数据库、客户端/节点日志和错误均不包含哨兵明文或私钥；普通正文按 change 1 语义只存在于节点本地内容事件存储

### Requirement: 路径信息供诊断折叠展示

传输层 MUST 为每次连接返回路径类型、候选来源、尝试结果和节点标识，供后续客户端在“连接详情/诊断”中折叠展示；这些协议字段 MUST NOT 作为授权依据，也不得要求用户在主流程中理解 Noise、中继或端口。

#### Scenario: 诊断数据可用
- **WHEN** 客户端完成直连或中继连接
- **THEN** 调用方得到路径类型、来源与尝试记录，后续界面可显示“局域网/经中继/离线”，同时授权仍只依据目录签名与通道凭证
