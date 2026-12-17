# Proposal

## Why

change 1 已把本地 Space、节点运行时、签名命令、事件与审批闭环固定在受限本机边界上，但客户端与节点之间还没有可用的远程路径。change 2 必须在不把节点暴露成公网服务、不把中继变成可信解密点的前提下，建立 Tailscale/局域网直连优先、中继兜底的加密传输层，并让局域网发现只承担候选端点提示；同时补齐设备侧获取、验证和缓存已签目录快照的契约，使客户端能固定目录中的节点公钥并读取节点发布的已签端点提示（Tailscale/局域网地址）。

## What Changes

- 实现基于 `github.com/flynn/noise` v1.1.0 的 `Noise_XX_25519_ChaChaPoly_SHA256` 应用层端到端加密通道，客户端固定目录中的节点 X25519 公钥，节点校验设备 Ed25519 通道授权与目录角色、范围、撤销版本和短期凭证有效期，并支持在有效通道内续签短期凭证。
- 增加节点主动出站连接的无状态中继网关 `lemonade-relay`：使用 `github.com/coder/websocket` 与 TLS，维护临时路由、连接计数、有界队列与限流，转发端到端加密字节流，不持久化业务内容，也不持有解密密钥；节点隧道注册需要运维令牌认证。
- 增加节点可选多监听与客户端路径选择：默认节点不开放任何 TCP 入站端口；可重复配置非通配 LAN/Tailscale 监听地址并发布为已签端点提示，客户端按 Tailscale → 局域网（mDNS、二维码/邀请、目录端点提示、缓存端点）→ 中继顺序在预留预算内降级。
- 使用 `github.com/grandcat/zeroconf` 提供最小 mDNS/DNS-SD `_lemonade._tcp` 公告与浏览，并通过可注入发现传输接口验证组播被阻断时的降级；TXT 仅含协议版本、Space 短指纹、节点 ID、能力摘要和节点公钥指纹；发现结果只作为候选端点。
- 修改控制面目录读取授权并扩展节点端点提示：除 active 节点外，允许 active 设备通过签名读请求获取已签目录快照；节点以 Ed25519 签名发布/更新 Tailscale 与局域网端点提示，端点更新递增 `directory_seq`、保持 `auth_version` 不变；客户端固定 Space 权威公钥、校验并缓存快照与端点提示，控制面离线时在有效期内使用缓存，过期 fail-closed。
- 把既有本地 NodeService 通过加密流暴露给已授权客户端，覆盖命令、审批、会话读取和事件订阅；撤销设备后拒绝新连接并关闭已有加密连接。
- 不实现真实 Agent 适配、worktree、工单、桌面/移动 UI、SSH 首装、SuperBot、控制面内嵌或模型 Provider。

## Capabilities

### New Capabilities

- `encrypted-transport`: 节点到客户端的 Noise 端到端加密、节点出站中继、直连优先路径选择、凭证续签与撤销校验。
- `lan-discovery`: 最小 mDNS/DNS-SD 公告与浏览、不可信候选端点、组播受限降级和路径诊断标签。

### Modified Capabilities

- `local-space-identity`: 扩展已签名目录快照读取授权与节点端点提示绑定，使 active 设备可获取/缓存快照和端点提示；节点既有读取与单调版本规则保持兼容。

## Impact

- 新增 `internal/transport`、`internal/discovery`、`cmd/lemonade-relay`，以及节点 daemon 的可选直连/中继/mDNS 启动参数；控制面新增设备目录读授权与审计分支，其他行为不变。
- 按 `docs/app/tech-stack.md` 固定依赖：`github.com/flynn/noise` v1.1.0、`github.com/coder/websocket` v1.8.16、`github.com/grandcat/zeroconf` v1.0.0；继续使用现有 Ed25519/X25519 密钥与 `KeyStore`，不引入新密钥类型或模型 Provider。
- 运行时新增通道授权与续签检查，复用已签目录快照与撤销语义；节点在控制面可达时在线收敛撤销，控制面离线时在短期凭证有效期内继续，过期 fail-closed。
- 路径顺序统一为 Tailscale 直连 → 局域网直连（mDNS、二维码/邀请、目录端点提示、缓存端点）→ 中继；路径类型为 `tailscale`、`lan`、`relay`，候选来源为 `tailscale`、`mdns`、`qr`、`directory`、`cache`，中继结果来源为 `relay`。
- 本 change 没有主界面：主流程 `0 用户步骤 / 0 新概念 / 无界面 / 异常路径一键下一步 N/A`；路径类型只作为后续“连接详情/诊断”的数据源。
