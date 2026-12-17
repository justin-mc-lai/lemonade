# Design

## Context

change 1 已固定节点本地 NodeService（ConnectRPC over 0600 Unix socket）、Space 目录签名快照、Ed25519/X25519 设备与节点密钥、命令/审批/订阅语义和撤销收敛。本 change 在这些真源之上增加传输层：节点默认仍只监听本地 socket，客户端可通过显式直连地址或中继访问同一 NodeService。产品约束见 `proposal.md` 与三份 capability spec，架构依据 `docs/app/architecture.md` §7.1–7.2、`docs/app/tech-stack.md` 与 `docs/app/decisions.tsv` D-006、D-007、D-023、D-024、D-025。

## Goals / Non-Goals

**Goals**

- 默认零入站 TCP 端口；中继模式下节点只出站连接中继即可被访问。
- 使用真源指定的 `flynn/noise` v1.1.0、`coder/websocket` v1.8.16、`grandcat/zeroconf` v1.0.0；客户端固定目录节点 X25519 公钥完成 `Noise_XX_25519_ChaChaPoly_SHA256` 握手。
- 控制面允许 active 设备签名读取已签目录快照；节点以 Ed25519 签名发布/更新已签端点提示（Tailscale/局域网）；客户端固定权威公钥、验签、缓存并在离线有效期内使用。
- 路径选择按 Tailscale → 局域网（mDNS、二维码/邀请、目录端点提示、缓存端点）→ 中继顺序，整体 5 秒内返回明确路径或 `path_unavailable`，结果包含目标节点标识与诊断。
- 最小 mDNS/DNS-SD 公告与可注入发现传输，组播受限快速降级且发现永不作为授权。
- 撤销设备在线关闭活动通道、拒绝旧凭证重连；支持通道内短期凭证续签使长订阅存活，凭证/快照过期 fail-closed。
- 中继有界队列、写超时与慢客户端隔离；真实二进制 E2E 证明中继无法解密载荷。

**Non-Goals**

- 不做真实 Agent 适配、worktree、工单、桌面/移动 UI、SSH 首装、SuperBot、控制面内嵌或 Provider 接入。
- 不实现 NAT 穿透、UDP 打洞、QUIC 或中继共享路由表；中继不制造穿透，只转发节点主动建立的出站隧道。
- 不实现控制面下发的 relay 租约授权/续期；本 change 的中继只维护连接级心跳、有界队列与限流，控制面离线时的全局写暂停与 relay 授权续期由 change 6 接入。
- 不做移动端 Bonjour/NSD 桥接、IPv6-only 网络保证或多 Space 发现；移动端在 change 9 复用同一 TXT 与 Noise 语义。
- 不修改 change 1 的命令/审批/事件/目录签名领域语义；只扩展目录快照的端点提示字段与 active 设备读取授权，旧快照无端点字段时按空列表解码。
- 不新增模型 Provider、API Key 或账号入口。

## Decisions

### D1 分层与模块边界

| 模块 | 职责 | 不拥有 |
|---|---|---|
| `internal/domain` | `TransportAuth` 规范编码与 Ed25519 域签名、`NodeEndpointUpdate` 域签名、节点端点提示类型与校验、传输错误码 | 网络连接、密钥文件 |
| `internal/control` | 扩展目录读授权：active 节点或 active 设备可签名读取快照；节点签名更新端点提示；审计行为者区分 node/device；快照签发包含端点提示 | 传输连接、客户端缓存 |
| `internal/transport` | 基于 `flynn/noise` 的 Noise XX 握手与帧加密、通道授权/续签、直连 TLS 监听/拨号、基于 `coder/websocket` 的中继与出站隧道、路径选择、HTTP/2 Connect 客户端封装 | 会话、审批、目录真相、模型能力 |
| `internal/discovery` | 基于 `grandcat/zeroconf` 的公告/浏览包装、TXT 构造与严格解析、可注入 `Transport` 接口、降级结果 | 授权、持久状态、节点身份信任 |
| `internal/runtime` | 新增 `AuthorizeChannel` / `RecheckChannel`，复用已签目录快照与可信时钟，目录同步受上下文预算约束 | Noise 实现、TLS、mDNS |
| `internal/client` | 新增 `DirectoryCache`（设备签名拉取/验签/缓存/离线读取及端点提示查询）与从任意 ConnectRPC 客户端构造 `Node` | 中继路由、路径探测策略 |
| `internal/localapi` | 既有 NodeService handler；设备目录读复用现有控制面 ConnectRPC handler | 中继路由、路径探测策略 |
| `cmd/lemonade-relay` | 独立中继二进制：TLS WebSocket 服务、隧道令牌认证、临时路由、有界队列与限流 | 业务数据、持久化、解密密钥 |
| `cmd/lemonade-daemon` | 新增可选可重复 `--direct-listen`/`--tailscale-listen`、`--relay-url`、`--relay-token-file`/env、`--relay-ca`、`--mdns`；启动时发布监听地址为端点提示，默认行为不变 | 客户端路径选择 |

依赖方向保持单向：`cmd` → `transport`/`discovery`/`client`/`runtime` → `domain`；`transport` 不导入 `client`，`discovery` 不导入 `transport`，`runtime` 不导入 `transport`。HTTP/2 Connect 复用 `internal/protocol/gen` 与 `localapi.NewNodeHandler`。

### D2 Noise XX 与传输帧

- 使用 `github.com/flynn/noise` v1.1.0 的 `NewCipherSuite(noise.DH25519, noise.CipherChaChaPoly, noise.HashSHA256)` 与 `noise.HandshakeXX`，协议名固定 `Noise_XX_25519_ChaChaPoly_SHA256`。不自实现 Noise 对称状态、HKDF 或 AEAD；静态密钥从 `KeyStore` 读取，`noise.Config.Random` 生产环境使用 `crypto/rand.Reader`，测试可注入确定性读取器以复现标准向量。
- 握手使用 2 字节大端长度帧，三条消息为空 payload：32、96、64 字节。握手完成后 `HandshakeState.ChannelBinding()` 作为通道绑定哈希，`PeerStatic()` 在客户端 MUST 与目录快照节点 X25519 公钥逐字节一致；不一致立即关闭且不发送业务帧。低阶公钥、篡改、截断或乱序由 `flynn/noise` 握手错误拒绝。
- 传输帧格式固定：4 字节大端长度前缀 `L` 表示后续密文长度（不含前缀）；密文为 `L` 字节，包含 Noise AEAD 密文与 16 字节 tag。解密后明文帧为 1 字节类型 + 负载，明文帧长度上限 65537 字节（1 类型 + 65536 应用负载），因此密文长度 `L` 合法范围为 `[17, 65553]`（最小 1 类型 + 16 tag，最大 65537 + 16）；`L<17`、`L>65553`、超长入站帧、解密失败或 nonce 异常一律关闭连接。写路径将超过 65536 字节的应用写入拆分为多个数据帧，不产生跨帧类型混用。
- 类型字节：`0x00` 应用数据；`0x01` 通道授权请求/续签（负载为 `TransportAuth` 规范字节）；`0x02` 授权成功（空负载）；`0x03` 授权错误（2 字节大端长度 + UTF-8 稳定错误码，最大 1024 字节）。初始状态只接受 `0x01`；未完成初始授权前收到 `0x00`/`0x02`/`0x03` 视为协议错误并关闭。授权成功后 `0x00` 进入 HTTP/2 数据流，`0x01` 仅作为续签请求；`0x02`/`0x03` 为节点对授权请求的应答。错误帧写出后节点关闭连接。
- 握手完成后包装 `NoiseConn`：内部后台读取 goroutine 解密并按类型分发，应用数据进入有界读缓冲（默认 4 MiB，超限关闭连接），控制帧进入独立小队列，避免 HTTP/2 背压阻塞续签/撤销帧处理；写路径使用互斥锁串行化并分帧；`NoiseConn` 实现 `net.Conn` 的 Read/Write/Close/Deadline，供 `http2.Server.ServeConn` 与 `http2.Transport` 使用。`NoiseConn` 在读循环中识别 `0x01` 控制帧并交给 `ChannelServer` 回调处理，应用 Read 只返回 `0x00` 数据。
- 握手临时私钥由 `flynn/noise` 生成；本实现不持久化、不记录任何 Noise 私钥、静态私钥或握手共享秘密。握手失败、AEAD 校验失败或长度异常一律关闭连接。
- 标准向量测试复制公开 Noise XX 向量（`flynn/noise` `vectors.txt` 中 `Noise_XX_25519_ChaChaPoly_SHA256` 固定静态/临时密钥与消息密文）验证三条握手消息逐字节一致；另以原始 `flynn/noise` 参考握手状态机作为对端，验证帧封装与参考 API 互通。测试使用固定密钥与确定性 RNG，不把测试密钥用于生产。

### D3 通道授权、续签与撤销

- 新增域标签 `lemonade.transport-auth.v1`。`TransportAuth` 规范结构字段 tag 固定为：1 `schema_version`(u32=1)、2 `space_id`(text)、3 `node_id`(text)、4 `device_id`(text)、5 `device_x25519_public`(bytes,32)、6 `node_x25519_public`(bytes,32)、7 `channel_binding`(bytes,32，Noise 握手哈希)、8 `nonce`(text，16 字节随机值的 base64url 无填充)、9 `issued_at`(u64, unix ms)、10 `expires_at`(u64, unix ms)、11 `signature`(bytes,64，Ed25519)。Ed25519 签名只覆盖 `SignedBytes("lemonade.transport-auth.v1", struct(tags 1..10))`，不覆盖 tag 11；类型 `0x01` 帧负载为 tags 1..11 的完整 `domain.Encode` 规范字节。实现包含固定字段字节测试向量，验证 tag 顺序、长度和签名覆盖范围。有效期必须大于 0 且不超过 10 分钟，默认 5 分钟。
- 握手完成后客户端在 Noise 数据流内发送 `0x01` 授权请求帧（负载即 `TransportAuth` 规范字节），等待 `0x02` 确认后才启动 HTTP/2；收到 `0x03` 时解析稳定错误码并关闭。节点验证字段长度、Space/节点/节点 X25519 与本地一致、`now <= expires_at`、签发时间不超前可信时钟 5 分钟以上，并调用 `runtime.AuthorizeChannel`：在受上下文预算约束的尽力 `SyncDirectory`（子超时默认 250ms，不超过连接授权截止时间）后，在节点锁内检查节点未撤销、快照有效、目录中存在设备、设备 Ed25519 签名有效、目录设备 X25519 与授权帧和 Noise 远端静态公钥一致、设备 active、角色合法、范围覆盖节点。成功后返回 `0x02` 并进入 HTTP/2；失败返回 `0x03` 错误码并关闭连接。
- **角色语义**：viewer 是合法通道角色，可建立通道、执行签名读取和事件订阅；写命令进入既有 NodeService 授权后返回 `role_denied`，不执行动作，并按 change 1 语义写入 `rejected` 终态与 `command.rejected` 事件。无效角色在通道授权阶段以 `role_denied` 拒绝且不进入 NodeService。
- **续签**：客户端在初始凭证到期前（默认在剩余 1/3 时）通过 `NoiseConn` 类型 `0x01` 帧发送新的签名 `TransportAuth`（相同握手哈希、新 nonce、新 `issued_at/expires_at`）；节点控制处理循环调用 `runtime.AuthorizeChannel` 重新校验目录并更新该连接到期时间，以类型 `0x02` 应答 ok 或 `0x03` 应答错误码。续签失败、设备被撤销或范围失效时节点关闭连接；旧到期时间不会被延长。客户端续签逻辑封装在 `ChannelClient`/`NoiseConn` 辅助函数中，HTTP/2 数据流与续签控制帧隔离，活动订阅不中断。
- **撤销收敛**：节点对每条已授权通道启动 50ms 检查循环，调用 `runtime.RecheckChannel`（受 250ms 预算的尽力目录同步后复用快照检查 active/角色/范围/凭证有效期）。失败或凭证过期时关闭 Noise 连接；HTTP/2 请求与事件订阅随连接终止。控制面离线时同步失败忽略错误并继续使用仍有效的已签快照，直到凭证或快照过期后 fail-closed。
- 所有 NodeService 业务请求仍由既有运行时再次验证设备签名、角色、范围、epoch 与前置条件；传输授权是额外连接级门禁，不替代命令/读请求授权。授权帧绑定握手哈希，重放到不同 Noise 会话必然失败。

### D4 直连、中继、队列与 TLS 外层

- **直连与多监听**：节点仅在显式配置时监听 TCP；`--direct-listen host:port` 可重复并发布 kind `lan`，`--tailscale-listen host:port` 可重复并发布 kind `tailscale`；两者均拒绝空主机、`0.0.0.0`、`::`、`*` 等通配地址和非法端口，总端点数不超过 8。每个监听地址对应一个 TLS/Noise/HTTP2 listener，daemon 将已绑定地址作为端点提示签名发布（mDNS SRV 使用第一个 LAN listener 的地址与端口）。直连外层使用 TLS 1.3 自签服务器证书（启动时用临时 Ed25519 生成，仅用于外层机密性），客户端对该外层证书不设信任锚（`InsecureSkipVerify=true`），因为节点身份由内层 Noise 固定目录公钥认证；此取舍在验证文档中明确记录。TLS 之后立即进行 Noise XX 与通道授权，再以 `http2.Server.ServeConn` 在该连接上服务 NodeService；`http2.Server` 关闭空闲连接超时，客户端 `http2.Transport` 设置 `ReadIdleTimeout=15s`、`PingTimeout=5s` 以发送保活 PING。
- **中继**：`lemonade-relay` 使用 `github.com/coder/websocket` v1.8.16 与 TLS WebSocket，启动参数固定为 `--listen host:port`、`--tls-cert-file`、`--tls-key-file`、`--relay-token-file`（或 `LEMONADE_RELAY_TOKEN`）；缺少令牌或证书/私钥配置时拒绝启动。节点启动后主动 `wss://.../tunnel?node_id=...&tunnel_id=...` 建立单条出站多路复用隧道，并在 HTTP `Authorization: Bearer <relay-token>` 头携带运维配置的隧道令牌（不写入日志或 URL）；中继使用常量时间比较校验令牌，缺失/错误返回 401，且不得替换已有合法隧道。客户端 `wss://.../connect?node_id=...&conn_id=...` 建立每条逻辑连接一个 WebSocket；中继生成 8 字节 stream ID，向节点隧道发送 OPEN/DATA/CLOSE 帧，在客户端 WebSocket 与节点隧道间原样转发字节，不解析 Noise 或 HTTP/2。节点侧为每个 stream 建立内存 `net.Conn` 管道，运行 Noise 响应方握手、通道授权、续签与 HTTP/2 服务。
- **有界队列与慢消费者隔离**：中继每个 WebSocket 连接有独立写循环与有界发送队列（每流默认 64 帧/256 KiB，每隧道默认 256 帧/1 MiB），写操作带 5 秒超时；队列满或写超时只关闭对应 stream/客户端并通知对端 CLOSE，不阻塞其他流、隧道或读循环。节点侧每 stream 入站缓冲有界（默认 1 MiB），溢出只关闭该 stream；隧道写出队列有界（默认 256 帧/1 MiB），队列满或写超时关闭对应 stream，不阻塞其他 stream 与节点事件持久化。HTTP/2 PING 等保活帧作为密文字节经同一流传输并刷新中继流活动时间。
- **中继状态与限制**：中继只在内存保存 `nodeID → tunnel`、`streamID → clientConn`、字节计数、最后活动时间；不写磁盘、不保存消息。WebSocket 读限 1 MiB，单节点并发流默认 64，流空闲超时默认 2 分钟（由 HTTP/2 PING 刷新）；隧道帧头 opcode 为 `0x01 OPEN`、`0x02 DATA`、`0x03 CLOSE`、`0x04 PING`、`0x05 PONG`，节点隧道默认每 15 秒发送 PING，中继回复 PONG 并刷新活动时间，中继隧道读超时默认 45 秒（无任何帧包括 PING/PONG 即关闭隧道并清理关联流，节点退避重连），超限关闭违规流；日志只含 node_id、stream_id、bytes、error code，不记录令牌或载荷。隧道重连替换旧隧道并关闭旧连接。中继 `/healthz` 只返回 ok、隧道数、流数。
- **客户端 TLS 验证**：中继客户端与节点隧道默认校验系统根证书或 `--relay-ca` 指定 CA，测试使用临时 CA；不使用跳过验证的生产默认值。节点隧道连接失败时按退避重连，不阻塞 daemon 本地服务。
- **无入站端口验收**：默认 daemon 与仅配置中继的 daemon 只监听 Unix socket；`lsof` 验证无 TCP LISTEN。显式直连监听只绑定配置的非通配地址。

### D5 设备目录缓存、端点提示与路径选择

- **控制面目录读**：扩展目录读验证，支持 active 节点既有规则与 active 设备分支：设备 `GetDirectorySnapshot` 使用 `SignerKindDevice`、`TargetServiceControl`、`RequestKindDirectorySnapshot`、`TargetID=space_id`，`WatchDirectoryVersion` 使用 `SignerKindDevice`、`TargetServiceControl`、`RequestKindWatchDirectory`、`TargetID=space_id`；控制面按设备 Ed25519 公钥验签、检查 revoked/active、有效期与可信时钟、合法角色，拒绝时写审计（actor kind=device）并返回 `membership_revoked` 等稳定错误码。设备不因读快照获得节点写权限；目录快照仍由 Space 权威密钥签名。
- **节点端点提示**：`domain.EndpointHint{Kind, Address}`，`Kind` 仅允许 `tailscale` 或 `lan`；`Address` 必须为 `host:port`，拒绝空主机、`0.0.0.0`、`::`、`*`、非法端口、超过 8 条或重复地址。`NodeEntry` 增加 `Endpoints []EndpointHint`（规范字段 tag 7，按节点 ID、端点类型稳定排序，同键保持输入顺序），快照签名覆盖端点提示；旧快照缺少字段 7 时按空列表解码。节点通过新增控制面 RPC `UpdateNodeEndpoints` 提交 `NodeEndpointUpdate`（域 `lemonade.node-endpoints.v1`，字段 tag：1 `schema_version`(u32=1)、2 `space_id`、3 `node_id`、4 `op_id`、5 `endpoints`(list of `{1 kind, 2 address}`)、6 `nonce`、7 `issued_at`、8 `expires_at`；签名单独字段覆盖 tags 1..8）。控制面处理顺序固定为：结构校验与节点签名/active 校验；幂等查重；时间窗口校验；应用更新。幂等作用域 `node_endpoint_op` 键 `(space_id, node_id, op_id)`：同键同请求摘要（覆盖完整签名请求规范字节）返回 `replayed=true`、`applied_directory_seq` 为原应用序号，`directory_seq` 与 `snapshot` 为当前最新已签快照，且不新增快照或成功审计（即使已过原时间窗口）；同键不同摘要返回 `idempotency_conflict`。无幂等记录时校验时间窗口（`issued_at` 在可信时间 5 分钟内，`expires_at` 晚于当前且不超过 `issued_at`+10 分钟，否则 `request_expired`）；通过后更新节点端点提示、递增 `directory_seq`、保持 `auth_version` 不变、签发新快照、写审计并保存幂等结果。旧快照重放因 `directory_seq` 倒退被拒绝。响应返回 `node_id`、`space_id`、`auth_version`、`directory_seq`、`applied_directory_seq`、`replayed`、`snapshot`。daemon 在配置监听地址时调用该 RPC，失败只记录脱敏降级原因，不阻塞本地服务。
- **客户端 `DirectoryCache`**：配置包含 `SpaceID`、固定 `AuthorityPublicKey`（来自配对/二维码/所有者，绝不信任控制面临时返回的未知密钥）、设备身份、控制面客户端、时钟、可选缓存文件路径。`Refresh(ctx)` 发送设备签名目录读请求，用固定权威公钥验签，校验 Space、`now <= ValidUntil`、`directory_seq` 与 `auth_version` 不回退、同序号摘要一致，然后原子写入权限 `0600` 的缓存文件（临时文件 + rename，不含私钥）并更新内存；缓存文件加载时同样验签。`Snapshot()` 只在未过期时返回，并记录来源 `directory`（本次控制面刷新）或 `cache`（仅本地缓存/控制面不可达）；`Endpoints(nodeID)` 返回已验签快照中该节点的端点提示及来源（`directory`/`cache`），过期返回 fail-closed 错误；`NodeX25519Public(nodeID)`/`SpaceShortFingerprint()` 同样以有效快照为准。控制面离线时使用未过期缓存直连，过期返回 `authorization_unavailable`/`credential_expired` 语义错误。发现提示的 `space/pk` 仅与此缓存中的已签目录比对。
- **候选模型**：`DirectCandidate{Kind, Source, Address}`；`Kind` 为 `tailscale` 或 `lan`；候选 `Source` 为 `tailscale`、`mdns`、`qr`、`directory` 或 `cache`；路径结果 `Source` 额外允许 `relay`（中继成功时 `Kind=relay`、`Source=relay`）。二维码/邀请候选 MUST 标明 `Kind`（`tailscale` 或 `lan`）且 `Source=qr`，未标明时按 `lan`+`qr` 注入；目录/缓存候选来自 `DirectoryCache.Endpoints(nodeID)`，`Kind` 取端点提示类型，`Source` 取快照来源；mDNS 提示转为 `lan`+`mdns`；Tailscale 候选来自目录端点提示（`tailscale`+`directory`/`cache`）或调用方提供的 `tailscale` 候选（`tailscale`/`qr`）。`PathSelector` 接收 `PathTarget{SpaceID, NodeID, NodeX25519Public, Device DeviceCredentials, Candidates []DirectCandidate, RelayURL string, RelayTLSConfig *tls.Config, Discover func(ctx context.Context) (DiscoverResult, error), Budget PathBudget, Clock}`：`PathBudget{OverallTimeout, RelayReserve, CandidateTimeout, TailscaleTimeout, DiscoveryTimeout, MaxDirectCandidates}` 提供预算配置入口，零值取默认（3s/1s/400ms/500ms/1s/8），`OverallTimeout` 上限 5 秒、`MaxDirectCandidates` 上限 8，越界返回配置错误；`DeviceCredentials{DeviceID, Ed25519Private, X25519Private, CredentialTTL, RenewBefore}` 用于生成 Noise 静态密钥、签名 `TransportAuth` 与到期续签（默认 TTL 5 分钟、上限 10 分钟）；`RelayTLSConfig` 为 nil 时使用系统根证书，否则用其 RootCAs/ServerName 校验中继证书；`Discover` 为可选发现回调，在 `min(配置值默认 1 秒, 剩余直连预算)` 子上下文内执行并返回 `DiscoverResult{Candidates []DirectCandidate, Degraded bool, Reason string}`。稳定排序：`tailscale` 类型优先于 `lan` 类型；同类型内来源顺序为 `tailscale`、`mdns`、`qr`、`directory`、`cache`，同来源保持输入顺序。
- **探测与结果**：整体超时默认 3 秒、上限 5 秒，并预留 `RelayReserve` 默认 1 秒；直连阶段截止时间为整体截止时间减去 `RelayReserve`，其中 mDNS Browse（若提供 browser）超时为 `min(配置值默认 1 秒, 剩余直连预算)`，`DetectTailscale` 超时为 `min(500ms, 剩余直连预算)`，单候选超时为 `min(400ms, 剩余直连预算)`，最多尝试 8 个候选，预算耗尽的剩余候选记录 `budget_exhausted` 并跳过。逐个候选在超时内完成 TCP + TLS + Noise + 通道授权；成功即返回 `PathResult{NodeID, Kind, Source, Conn, HTTPClient, Attempts, Discovery DiscoveryStatus}`，其中 `Discovery{Attempted, Degraded, Reason}` 保留发现降级原因（直连成功、中继成功与 `path_unavailable` 均保留）。直连阶段结束后在剩余预留内尝试中继，成功返回 `Kind=relay`、`Source=relay`；因此默认 3 秒内 8 个直连候选全部不可达时仍会尝试可达中继。每次尝试记录 `node_id`、`kind`、`source`、地址脱敏摘要、成功/失败与稳定错误码。整体失败返回 `path_unavailable` 并附带尝试记录与 `Discovery` 降级原因；失败尝试的连接必须关闭，不得留下未关闭连接或 goroutine。`DetectTailscale(ctx)` 执行 `tailscale status --json` 时 MUST 使用默认 500ms 子上下文（可配置，不超过整体预算），解析本机 `BackendState` 与 `Self.TailscaleIPs`；命令缺失、失败、超时或本机未运行返回 `Available=false` 并跳过 Tailscale 候选继续降级，不作为授权依据。`ParseTailscaleStatus` 只解析本机状态；目标节点 Tailscale 地址与端口来自已签目录端点提示或调用方提供的二维码/显式目标地址（二维码携带 Tailscale 地址时 Kind=`tailscale`、Source=`qr`）。目录同步受上下文预算约束（`AuthorizeChannel` 内 250ms 子上下文）。
- HTTP/2 客户端使用 `golang.org/x/net/http2.Transport{AllowHTTP: true, DialTLSContext: ...}` 在已授权 Noise 连接上复用流；`client.Node` 新增从任意 `lemonadev1connect.NodeServiceClient` 构造的入口，使既有命令/订阅方法原样工作。

### D6 最小 mDNS/DNS-SD

- 使用 `github.com/grandcat/zeroconf` v1.0.0 作为真实 mDNS/DNS-SD 实现；服务类型 `_lemonade._tcp`、域 `local.`，实例名 `node_id`，通过 `RegisterProxy` 显式发布节点配置的地址/端口与 TXT。TXT 键严格为 `proto=1`、`space=<authority fingerprint 前 12 位十六进制>`、`node=<node_id>`、`caps=<逗号分隔能力摘要>`、`pk=<节点 X25519 公钥 SHA-256 全指纹>`；不发布用户名、路径、工单、会话、邀请令牌或私钥。
- `internal/discovery` 定义可注入 `Transport` 接口：`Announce(ctx, ServiceInfo) error`（保持注册直到 ctx 取消或返回错误）、`Browse(ctx, service string) ([]Hint, error)`；生产实现 `ZeroconfTransport` 包装 `zeroconf.RegisterProxy` 与 `zeroconf.NewResolver(...).Browse`，把 `ServiceEntry` 归一化为 `Hint`；测试实现内存/阻塞/错误传输，不依赖真实组播。`TXTRecords(info)` 生成严格五键 TXT；`ParseTXT` 要求键集合恰好为五键、`proto=1`、node/space/pk 非空且 caps 可解析，未知或畸形记录忽略。
- `Announce` 失败由调用方记录脱敏降级原因并继续服务；`Browse` 包装默认 1 秒超时；在 `PathSelector` 内实际超时为 `min(配置值, 剩余直连预算)`，与 Tailscale 探测、目录同步、候选探测及中继尝试共享同一整体 deadline，整体（含中继尝试）不超过默认 3 秒/上限 5 秒；传输错误或超时返回 `BrowseResult{Degraded:true, Reason:...}` 与已收集提示，不返回阻塞错误；`FilterHints` 只保留目标 Space 短指纹、节点 ID、公钥指纹匹配的提示。daemon 仅当显式 `--mdns` 且至少配置一个非通配 LAN listener（`--direct-listen`）时启动公告；仅配置 Tailscale listener 或默认启动时不公告。SRV 使用第一个 LAN listener 的地址与端口。mDNS 提示候选来源 `mdns`，在路径顺序中排在 `tailscale` 之后、`qr`/`directory`/`cache` 之前。

### D7 运行时集成与并发所有权

- 控制面新增 schema migration v2（`nodes.endpoints_json TEXT NOT NULL DEFAULT '[]'`），保留 v1 数据库升级路径；`proto/lemonade/v1/control.proto` 新增 `UpdateNodeEndpoints` RPC 与请求/响应消息，使用 `buf generate` 重生成 Go 代码，`internal/localapi/control_handler.go` 接入并映射稳定错误码。
- 节点运行时新增 `nodeXPub`（从 `KeyStore` 的 X25519 公钥计算）供通道授权比对；不新增数据库表或迁移。通道授权读取 `node_meta` 已持久化的已签目录快照，写目录快照仍由既有 `SyncDirectory` 单一写者事务完成。
- `AuthorizeChannel`/`RecheckChannel` 使用节点 `mu` 串行读取快照与授权状态；目录同步在锁外执行并受子上下文预算约束，避免网络阻塞写入与整体超时。每条通道的撤销检查 goroutine 在连接关闭或上下文取消时退出，不泄漏 goroutine。
- `NoiseConn` 读 goroutine 负责解密与分发，写路径互斥串行化；`ChannelServer` 控制循环处理 `0x01` 授权/续签帧并原子更新到期时间；`ChannelClient` 续签 goroutine 在到期前续签、失败时关闭连接。HTTP/2 数据缓冲与控制帧队列分离，慢应用读不会阻塞续签/撤销帧处理。
- 中继每个 WebSocket 连接有独立写 goroutine 与有界发送队列，读循环只做非阻塞入队；队列满或写超时关闭对应流并发送 CLOSE，不影响其他流。节点隧道写出同样使用有界队列与写超时；每 stream 有界入站缓冲。客户端 `wsNetConn` 保持单读单写，NoiseConn 再串行化写入。
- 节点 daemon 的本地 Unix socket 服务、直连监听、中继隧道共用同一个 `runtime.Node` 与 `http.Handler`；关闭顺序：取消 ctx → 停止直连监听/中继隧道/mDNS → 等待 HTTP/2/流 goroutine → 关闭 Node 数据库。

### D8 安全、秘密、数据库边界与验证策略

- 不记录 Noise 私钥、设备私钥、通道授权签名原文、业务明文、隧道令牌或完整邀请令牌；错误只返回稳定原因码。中继不持有任何设备/节点/模型密钥；直连外层 TLS 自签证书只存在于进程内存或测试临时目录。
- **持久化边界**：普通会话正文按 change 1 语义作为本地内容事件存入节点 SQLite（`VisibilityContent`），本 change 不改变该行为；只有 `secret` 载荷不得进入持久事件日志。中继、控制面数据库、客户端缓存文件（仅已签目录快照，无业务正文）、新增日志与错误不得出现业务明文或密钥。测试扫描对象按此边界划分。
- 测试分层：
  - `internal/domain`：`TransportAuth` 签名/验签、字段篡改、握手哈希绑定、超长有效期、端点提示格式/通配拒绝、节点端点更新签名。
  - `internal/control`：active 设备 Get（`directory_snapshot`）与 Watch（`watch_directory`）成功、验签、版本单调、撤销/无效角色拒绝、审计行为者；节点更新端点提示成功递增 `directory_seq`/保持 `auth_version`、幂等重试返回最新快照与 `applied_directory_seq`、同键异载荷冲突、过期窗口与旧快照重放拒绝、非法/通配/撤销/错误签名拒绝、v1→v2 数据库升级；节点既有读取回归。
  - `internal/transport`：Noise XX 标准向量与 `flynn/noise` 参考 API 互通、握手篡改/公钥不匹配/帧边界 `L=16/17/65553/65554`、`TransportAuth` 固定字节向量、通道授权帧 `0x01/0x02/0x03` 与未授权数据帧拒绝、viewer 只读（写命令 `role_denied` 且按 change 1 记录 rejected）、续签跨越有效期与撤销后失败、直连 HTTP/2 NodeService、中继转发与观察者断言无明文、隧道令牌认证、TLS 不受信 CA 拒绝、隧道 PING/PONG 心跳与 45 秒空闲超时重连、有界队列/慢客户端隔离、路径优先级（tailscale → lan mdns → qr → directory → cache → relay，QR 可携带 tailscale/lan）/共享预算（阻塞 Browse + 8 候选 + 可达中继）/失败诊断/连接关闭、目标 `node_id`、结果来源 `relay`、撤销关闭活动连接。
  - `internal/discovery`：TXT 严格五键、内存传输公告/浏览、伪造/畸形 TXT 忽略、阻塞传输与静默超时在剩余预算内降级、仅 Tailscale listener 时 `--mdns` 不公告、ZeroconfTransport 构造错误处理（真实组播可选，不依赖网络）。
  - `internal/client`：`DirectoryCache` 设备签名拉取、固定权威公钥验签、缓存文件权限与跨重启加载、端点提示查询与来源 `directory`/`cache`、离线未过期可用、过期 fail-closed、版本回退拒绝。
  - `internal/runtime`：`AuthorizeChannel`/`RecheckChannel` 对目录快照、角色（含 viewer）、范围、撤销、过期、离线快照和目录同步阻塞超时的判定。
  - `tests/e2e`：编译并启动真实 `lemonade-control`、`lemonade-daemon`、`lemonade-relay`；验证默认/中继模式无 TCP LISTEN；节点配置 LAN 与 Tailscale 两个非通配监听（优先使用本机非 loopback IPv4，无则记录跳过原因）并发布端点提示，设备经 DirectoryCache 拉取快照并固定节点公钥；直连优先与 Tailscale/LAN/QR/目录/缓存来源；直连不可达降级中继完成命令、审批与订阅；中继日志/观察帧不含哨兵明文；撤销设备关闭活动通道并拒绝旧凭证重连；慢客户端隔离；发现降级后经中继；控制面离线缓存直连与过期 fail-closed。
- 验收命令：`GOPROXY=off go test -race -count=1 ./...`、`go vet ./...`、`go build ./...`、`openspec validate relay-and-path-fallback --strict`、`python3 scripts/openspec_gate.py --repo .`、新增定向 E2E 与干净临时目录 smoke。

### D9 跨模块冲突与残余风险

- change 1 的本地 Unix socket 仍是默认路径，未配置直连/中继时行为不变；NodeService 生成代码与本地 handler 不变。控制面扩展设备目录读授权与节点端点提示，既有节点读取与版本规则保持兼容；目录快照规范新增可选字段 tag 7，旧快照缺少时按空列表解码，既有签名验证语义不变。
- `transport` 依赖 `client` 会形成环，因此 `client.Node` 只新增原始客户端构造入口，不导入 `transport`；测试/后续 UI 在组合层调用 `transport.PathSelector` 与 `client.NewNodeFromRaw`。
- 依赖与真源一致：Noise 使用 `flynn/noise` v1.1.0，WebSocket 使用 `coder/websocket` v1.8.16，mDNS 使用 `grandcat/zeroconf` v1.0.0；不引入自定义 Noise 或 DNS 报文实现。`grandcat/zeroconf` v1.0.0 通过可注入 `Transport` 包装以支持离线/组播阻断测试。
- 路径顺序统一为 Tailscale → 局域网（`mdns`、`qr`、`directory`、`cache`）→ 中继；`docs/app/architecture.md`、`docs/app/tech-stack.md`、`docs/app/decisions.tsv`（D-023）与 `docs/app/roadmap.md`（change 6 验收）已同步候选模型与降级顺序，候选诊断明确记录 `node_id`、路径类型、结果来源与候选来源（中继结果来源为 `relay`）。
- **残余风险（中继隧道令牌）**：本 change 的隧道注册使用运维配置的共享 Bearer 令牌，只防止未认证客户端抢占/替换隧道，不是按节点粒度的控制面签发租约；令牌泄露可导致恶意节点隧道注册，但客户端仍以目录节点 X25519 公钥固定 Noise 握手，无法解密或冒充合法节点。按节点/租约粒度的中继授权与续期、控制面离线暂停由 change 6 接入。
- **残余风险（外层 TLS 自签）**：直连外层 TLS 自签证书不承担身份认证，机密性与节点身份由内层 Noise 提供；若后续在目录中加入证书指纹，可在不改变 Noise 语义的前提下启用外层证书固定，本 change 不扩展目录 schema。
- 中继租约/授权续期与离线全局写暂停属于 change 6 的控制面集成；本 change 只提供中继连接级心跳、有界队列与限流。
- 移动端加密模块互通在 change 9 验证；本 change 固定 Noise 协议名、标准向量与帧语义作为互通基准。
