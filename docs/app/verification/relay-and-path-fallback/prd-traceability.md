# relay-and-path-fallback PRD 对齐矩阵

- 日期：2026-12-17
- Change：`relay-and-path-fallback`（C5 发现、连接与中继）
- 真源：`lemonade.md` v1.5 §6.6、`docs/app/architecture.md` §7.1–7.2、`docs/app/decisions.tsv` D-006/D-007/D-023/D-024/D-025、`docs/app/tech-stack.md`、`docs/app/roadmap.md`
- 规格产物：`openspec/changes/relay-and-path-fallback/{proposal.md,design.md,tasks.md,specs/*/spec.md}`
- 当前阶段：规格评审 PASS 并自动批准（`openspec/approvals/relay-and-path-fallback.tsv`），实现与真实验证已完成，roadmap 状态 `verified`

## 对齐矩阵

| PRD / roadmap acceptance | Spec requirement | Verification evidence | Status |
|---|---|---|---|
| PRD §6.6 直连优先；roadmap change 2「客户端优先 Tailscale/局域网直连」 | `encrypted-transport`：路径候选模型与稳定排序；路径探测超时、预算与降级 | `verification/e2e-transport.txt`（TestE2ETransport：Tailscale 优先、来源 `mdns`/`qr`/`directory`/`cache` 顺序、直连不可达降级中继；TestE2ETransportDiscovery：Tailscale→LAN→中继顺序、8 候选预算与 `budget_exhausted`、阻塞 Browse 降级）；`verification/go-test-race.txt`（`internal/transport` path 测试） | verified |
| PRD §6.6 直连优先；roadmap change 2「节点不开放入站端口」 | `encrypted-transport`：节点默认不开放入站端口 | `verification/e2e-transport.txt`（TestE2ETransport：默认 daemon 与仅中继 daemon `lsof` 无 TCP LISTEN、显式 LAN/Tailscale 双监听）；`verification/smoke.txt`（control TCP listener 0、daemon 仅显式 `127.0.0.1:18443`、relay 仅 `127.0.0.1:19443`） | verified |
| PRD §6.6 流量加密与授权；D-007 | `encrypted-transport`：Noise XX 握手与传输帧；固定节点公钥与 Noise 参考互通 | `verification/go-test-race.txt`（`internal/transport` Noise XX 向量、参考实现互通、帧边界、篡改/公钥不匹配拒绝）；`verification/e2e-transport.txt`（真实二进制直连与中继通道授权成功；不受信 CA 拒绝） | verified |
| PRD §6.6 流量加密与授权；D-007 | `encrypted-transport`：TransportAuth 字段与签名覆盖；TransportAuth 固定字节测试向量；通道授权帧格式与未授权拒绝 | `verification/go-test-race.txt`（`internal/domain` 固定字节向量与签名覆盖测试；`internal/transport` 授权帧与未授权拒绝测试）；`verification/e2e-transport.txt`（TestE2ETransport 设备身份授权与凭证续签） | verified |
| PRD §6.6 流量加密与授权；D-007；roadmap change 2「撤销设备后旧凭证失效」 | `encrypted-transport`：设备通道授权绑定目录身份；短期通道凭证续签与长连接存活；撤销设备使旧凭证与活动通道失效 | `verification/e2e-transport.txt`（TestE2ETransport：TTL 300ms/RenewBefore 150ms 续签后 `ExpiresAt` 增长且 Ping/读取成功；TestE2ETransportRevocation：直连与中继活动通道及订阅撤销后终止、旧凭证重连 `membership_revoked`、viewer 读/订阅可用且写 `role_denied`；TestE2ETransportLongLived：TTL 400ms 下长订阅跨 1.5s 保持保活、撤销终止）；`verification/go-test-race.txt`（`internal/runtime`、`internal/transport` channel 测试） | verified |
| PRD §6.6 中继网关；D-006；roadmap change 2「不可达时经中继完成加密流」「中继无法解密测试载荷」 | `encrypted-transport`：无状态中继只转发密文 | `verification/e2e-transport.txt`（TestE2ETransport 中继转发与健康状态；TestE2ETransportSecrets 中继转发观察字节、日志与临时状态无明文哨兵/私钥/令牌；TestE2ETransportLongLived 慢客户端隔离、PING/PONG 保活、静默隧道清理与断线重连）；`verification/go-test-race.txt`（`internal/transport` relay 测试） | verified |
| PRD §6.6 发现降级；D-023；roadmap change 2「局域网发现仅作提示，组播被阻断时能降级」 | `lan-discovery`：最小 mDNS/DNS-SD 公告；发现结果仅为不可信候选提示；组播受限时 5 秒内降级；发现超时共享整体路径预算 | `verification/e2e-transport.txt`（TestE2ETransport：仅 LAN listener 公告、仅 Tailscale listener 传 `--mdns` 不公告且无 UDP；TestE2ETransportDiscovery：`discovery.Browse` 阻塞 `browse_timeout`、失败 `browse_failed`/稳定错误码、伪造提示被 `FilterHints` 过滤、`Discover` 超时 `discovery_timeout` 保留、8 不可达候选加可达中继总时长 ≤3s）；`verification/go-test-race.txt`（`internal/discovery` TXT/内存传输/伪造过滤测试） | verified |
| PRD §6.6 控制面可选部署与离线降级；D-024；roadmap change 2 验收隐含的设备目录读取 | `local-space-identity`：已签名目录快照与版本单调；节点端点提示发布字段；节点端点更新签名与控制面响应；端点提示幂等、时间窗口与重放；端点提示格式校验；多监听与端点提示映射 | `verification/e2e-transport.txt`（TestE2ETransport：目录快照含与监听地址对应的 `lan`/`tailscale` 端点、`DirectoryCache` 拉取验签/`0600`/无密钥/来源 `directory` 与 `cache`；TestE2ETransportRevocation：控制面离线后缓存快照有效期内直连读取成功、快照过期后新连接 `authorization_unavailable` 且旧连接关闭）；`verification/smoke.txt`（`update_node_endpoints` 成功日志、`snapshot` 返回递增 `directory_seq=3`）；`verification/go-test-race.txt`（`internal/control`、`internal/client`、`internal/localapi` 测试） | verified |
| PRD §6.6 移动端通路与路径诊断；D-023；lan-discovery 路径标签与诊断信息 | `encrypted-transport`：路径信息供诊断折叠展示；`lan-discovery`：路径标签与诊断信息 | `verification/e2e-transport.txt`（TestE2ETransportDiscovery：`PathAttempt` 含 `node_id`/`kind`/`source`/12 位脱敏地址摘要/成功标志/稳定错误码与 `DurationMs`；`PathResult.Discovery` 在直连成功、中继成功与 `path_unavailable` 中保留降级原因）；`verification.md` 记录无界面 UX 与诊断字段 | verified |
| PRD §6.6 首装与运行时分离；D-019 | `encrypted-transport`：节点默认不开放入站端口；无状态中继只转发密文 | `verification/e2e-transport.txt`（TestE2ETransport：仅中继模式只建立出站隧道、无入站 LISTEN；源码扫描 `cmd/` 无未授权 `net.Listen("tcp"` 入口；daemon 无 SSH 运行时路径）；`verification/smoke.txt`（daemon 出站连接 relay，`tunnels=1`）；`verification/go-test-race.txt`（`tests/e2e` secrets 源码扫描） | verified |
| PRD §6.6 流量加密与授权；D-025；`lemonade.md` 安全与秘密边界 | `encrypted-transport`：加密传输与本地 NodeService 行为一致 | `verification/e2e-transport.txt`（TestE2ETransport：LAN 直连、中继路径会话命令/审批/快照/订阅结果与本地 Unix socket 一致，`fake_effects` 计数一致；TestE2ETransportSecrets：普通正文仅存在于节点 SQLite `visibility='content'` 的 `message.user` 事件，`secret` 未进入持久事件，私钥/令牌/哨兵不出现在中继日志、观察字节、临时状态、控制面 DB/日志、节点日志、目录缓存）；`verification/go-test-race.txt`（`internal/transport` 秘密边界测试） | verified |
| roadmap change 2 验收：直连优先、中继兜底、发现降级、撤销失效 | 三份 spec 的全部 requirement 与场景 | `verification/go-test-race.txt`（`GOPROXY=off go test -race -count=1 ./...` 全部 `ok`，exit 0）；`verification/go-vet.txt`（exit 0）；`verification/go-build.txt`（exit 0）；`verification/openspec-validate.txt`（`Change 'relay-and-path-fallback' is valid`，exit 0）；`verification/openspec-gate.txt`（`lemonade openspec gate passed`，exit 0）；`verification/e2e-transport.txt`（5 个真实二进制 E2E 全部 PASS）；`verification/smoke.txt`（干净临时目录 smoke，exit 0） | verified |
| 极简体验门槛：本 change 无界面 | proposal 与 tasks 的 UX 声明 | `verification.md` 记录 `0 用户步骤 / 0 新概念 / 无界面 / 异常路径一键下一步 N/A`；路径信息仅作后续诊断数据源 | verified |

## 全文一致性自检

- 已对照 `lemonade.md` v1.5 §6.6、`docs/app/architecture.md` §7.1–7.2、`docs/app/decisions.tsv` D-006/D-007/D-023/D-024/D-025、`docs/app/tech-stack.md`、`docs/app/roadmap.md`、change 2 的 proposal/design/tasks 与三份 spec。
- 已统一路径顺序为 Tailscale → 局域网（mDNS、二维码/邀请、目录端点提示、缓存端点）→ 中继；补齐 `docs/app/architecture.md` 与 `docs/app/tech-stack.md` 中遗漏 `mDNS` 的旧表述。
- 已确认帧长度、TransportAuth tags 1..11、NodeEndpointUpdate tags 1..8、幂等处理顺序、DirectoryCache 来源区分、PathBudget 默认值与上限、Discover 共享 deadline 在 proposal/design/tasks/specs 中一致。
- 本次自检未修改 change 目录内规格文件；契约哈希以 `scripts/openspec_gate.py` 的 `sha256_change` 计算，冻结值 `cfaf0b6c0a9ec13a6ce1833830621680990f6db889221ce9ac4c304971faff6f` 在实现与验证期间保持不变。
- 评审 minor #6 补注：
  - PRD §6.6.3 字面顺序与统一后的 `Tailscale → 局域网（mDNS、二维码/邀请、目录、缓存）→ 中继` 的取舍已由 D-023、`architecture.md`、`roadmap.md`、`tech-stack.md` 统一；实现与 E2E 按统一顺序验证（`TestE2ETransportDiscovery`）。
  - PRD §6.6.2「每节点独立、创建者非 hub」在本 change 通过每节点独立监听/独立出站隧道与无创建者转发路径隐含满足；多节点展示与创建者离线场景由 change 6 验收。
  - PRD §6.6.6 的中继租约与全局写暂停留给 change 6；本 change 中继无持久化、无控制面租约，只保留瞬时内存路由。
  - 矩阵「移动端通路与路径诊断」行的移动端界面大部分属 change 9；本 change 提供客户端传输、路径选择与诊断数据源。
  - `roadmap.md` change 2 验收行已补 UX 声明，与 proposal/tasks/本矩阵一致。
- 评审 minor #1–#5、#7、#8 的实现在代码与测试中按 spec/design 落实（nonce 异常关闭与旧握手重放测试、二维码候选缺省 `Kind=lan`+`Source=qr`、`PathBudget.CandidateTimeout` 可配置默认 400ms、中继不持久化边界、设备 active/角色/范围经已签目录快照校验、50ms 撤销检查节流目录同步、`Makefile verify` 遍历全部 change、控制面设备目录读测试断言已更新）。

## 自动评审与实现边界

- 规格终审独立 verifier 只把 blocker 和 major 判为 `REQUEST_CHANGES`；minor 记录在评审报告，不阻断、不触发新一轮送审。
- PASS 后冻结规格 hash 并记录 `auto_approve`（`mode=automated`、`human_approved=false`），不伪造 `human_approve`。
- 规格验证与实现验证分离：实现阶段测试或 E2E 失败先修代码和测试；只有真实 PRD 或契约冲突才重开规格。本次实现期间由真实二进制 E2E 暴露并修复了 `internal/transport/noise.go` 客户端授权标志设置时机的竞态（授权成功帧按帧顺序置位后再分发控制帧），规格未重开。
- 不归档 change、不合并 main、不做生产发布。
