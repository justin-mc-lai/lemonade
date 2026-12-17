# Spec Delta

## Purpose

定义局域网最小 mDNS/DNS-SD 服务公告与浏览的边界：只发布可公开的候选端点元数据，不把发现结果当作身份或授权；组播被阻断、被隔离或超时时按 Tailscale 直连 → 局域网直连（mDNS、二维码/邀请、目录端点提示、缓存端点）→ 中继的顺序在 5 秒内降级，并给出明确路径。

## ADDED Requirements

### Requirement: 最小 mDNS/DNS-SD 公告

节点 daemon 在显式启用局域网公告且配置了 LAN 直连监听时 MUST 通过 `github.com/grandcat/zeroconf` v1.0.0 以 `_lemonade._tcp.local.` 服务类型发布 DNS-SD PTR、SRV、TXT 与地址记录。TXT 记录 MUST 只包含以下字段：`proto`（协议版本，固定为 `1`）、`space`（Space 短指纹）、`node`（节点 ID）、`caps`（能力摘要）和 `pk`（节点 X25519 公钥指纹）。公告 MUST NOT 包含用户名、目录内容、工单、会话正文、邀请令牌、私钥或除候选端点外的敏感信息。

#### Scenario: 启用公告发布最小 TXT
- **WHEN** daemon 以 `--mdns` 和显式直连地址启动
- **THEN** 公告 TXT 键集合恰好为 `proto`、`space`、`node`、`caps`、`pk`，SRV 地址与端口为第一个 LAN listener 的地址与端口，Space 短指纹与公钥指纹可由已签目录验证

#### Scenario: 默认不公告
- **WHEN** daemon 未启用 `--mdns`
- **THEN** 不发送任何 mDNS 公告，也不因组播不可用影响本地节点服务

#### Scenario: 组播不可用不阻塞启动
- **WHEN** 系统禁止加入组播组或发送公告失败
- **THEN** daemon 继续提供本地与中继/直连服务，只记录脱敏降级原因，不退出、不阻塞主循环

### Requirement: 发现结果仅为不可信候选提示

客户端浏览 mDNS/DNS-SD 得到的节点信息 MUST 只作为候选端点提示，不得用于授权、身份确认或在线状态保证。客户端 MUST 使用已签目录快照中的节点 X25519 公钥建立 Noise 通道并校验设备凭证、角色、范围与撤销状态；发现提示中的节点 ID、公钥指纹或地址与目录不一致时 MUST 忽略该提示或握手失败，不得发送业务请求。发现传输 MUST 通过可注入接口隔离，使测试不依赖真实局域网组播即可验证公告、浏览、伪造提示与降级。

#### Scenario: 发现提示不能替代授权
- **WHEN** 设备未获 Space 授权但能收到局域网公告
- **THEN** 设备尝试建立通道仍因目录中无身份或角色/范围校验失败被拒绝

#### Scenario: 伪造或篡改公告
- **WHEN** 攻击者发布同一节点 ID 但不同公钥指纹或不同地址的公告
- **THEN** 客户端按目录公钥建立 Noise 握手时失败或忽略不匹配提示，不泄露业务请求

#### Scenario: 提示中的候选地址可达但节点密钥不符
- **WHEN** 候选地址实际指向另一台节点或恶意服务
- **THEN** 客户端在 Noise 握手固定公钥校验处失败，不提交命令或读取会话

#### Scenario: 内存或模拟发现传输往返
- **WHEN** 测试注入内存发现传输并发布节点公告
- **THEN** 浏览器解析出 TXT 严格匹配的候选提示，且不把提示视为授权

### Requirement: 组播受限时 5 秒内降级

浏览发现 MUST 有有界超时，默认不超过 1 秒，整体降级决策 MUST 在 5 秒内完成。当组播被阻断、无响应、AP 隔离或本地网络权限不可用时，客户端 MUST 按 Tailscale 直连、局域网直连（mDNS、二维码/邀请、目录端点提示、缓存端点）、中继的顺序继续尝试，不得无限停留在“搜索中”；发现降级 MUST 被标记为可诊断结果而不是静默成功。

#### Scenario: 组播发送或接收失败
- **WHEN** 发现传输立即返回组播不可用错误
- **THEN** 浏览在 5 秒内返回降级结果且不阻塞路径选择，路径选择继续尝试 Tailscale、二维码/邀请、目录端点提示、缓存端点或中继

#### Scenario: 组播无响应超时
- **WHEN** 组播包被网络静默丢弃且没有任何公告到达
- **THEN** 浏览在配置超时（默认 1 秒）后返回空提示与降级标记，客户端随后按 Tailscale → 局域网（mDNS、二维码/邀请、目录端点提示、缓存端点）→ 中继顺序选择路径

#### Scenario: 发现降级后中继可用
- **WHEN** mDNS 不可用、直连候选不可达且中继可达
- **THEN** 客户端在 5 秒内选择 `relay` 路径、结果来源为 `relay` 并明确标记为经中继，不显示为局域网直连

#### Scenario: 无任何路径
- **WHEN** 发现降级且 Tailscale、二维码/邀请、目录端点提示、缓存端点、直连与中继均不可用
- **THEN** 客户端返回 `path_unavailable` 与发现降级原因，后续界面可提供一键重试

### Requirement: 发现超时共享整体路径预算

`Browse` 超时 MUST 默认不超过 1 秒，并在 `PathSelector` 内与 Tailscale 探测、目录同步、直连候选探测、中继尝试共享同一整体 deadline；`Browse` 实际超时 MUST 为 min(配置值，剩余直连预算)。即使 Browse 阻塞到超时，整体（含中继尝试）MUST 不超过 5 秒且默认 3 秒内完成。

#### Scenario: 阻塞 Browse 下仍尝试中继
- **WHEN** Browse 阻塞不返回、直连候选不可达且中继可达
- **THEN** Browse 在剩余直连预算处被取消，路径选择在 `RelayReserve` 内尝试中继并返回 `relay`，总耗时不超过默认 3 秒（上限 5 秒）

#### Scenario: 阻塞 Browse 且无可用路径
- **WHEN** Browse 阻塞、直连与中继均不可用
- **THEN** 整体 deadline 到期时返回 `path_unavailable` 与发现降级原因，不留下阻塞 goroutine

### Requirement: 路径标签与诊断信息

客户端 MUST 为连接结果保留目标节点标识、路径类型（`tailscale`、`lan`、`relay`）、候选来源（`tailscale`、`mdns`、`qr`、`directory`、`cache`）或中继结果来源 `relay`、尝试结果和发现降级原因，供后续界面在“连接详情/诊断”折叠展示；目录/缓存候选只来自已验签目录快照中的节点端点提示并绑定节点 ID 与节点公钥指纹。用户主流程不得要求理解 mDNS、TXT、端口或 Noise 术语。AP 隔离导致所有直连失败时 MUST 明确显示经中继，不得伪装为局域网可见。

#### Scenario: 局域网发现并直连
- **WHEN** mDNS 提示有效且局域网直连成功
- **THEN** 路径结果为 `lan`，诊断中可看到候选来源 `mdns` 且不暴露敏感信息

#### Scenario: 二维码候选直连
- **WHEN** 二维码或邀请附带候选地址可达且目录公钥校验通过
- **THEN** 路径结果为 `lan`，诊断来源为 `qr`；二维码携带 Tailscale 地址且标明 Kind=`tailscale` 时按 Tailscale 候选参与优先排序

#### Scenario: 目录或缓存端点提示候选
- **WHEN** 已验签目录快照包含目标节点的局域网或 Tailscale 端点提示，且对应快照有效
- **THEN** 候选来源标记为 `directory`（控制面不可达仅用本地缓存时标记为 `cache`），路径选择按 Tailscale → 局域网 → 中继顺序尝试

#### Scenario: AP 隔离经中继
- **WHEN** 局域网发现无结果且直连全部不可达、中继可用
- **THEN** 路径结果为 `relay`、结果来源为 `relay`，诊断包含目标节点标识与发现降级原因，界面文案为经中继
