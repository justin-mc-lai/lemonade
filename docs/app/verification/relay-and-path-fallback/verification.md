# relay-and-path-fallback 实现与验证证据

- 日期：2026-12-17
- 分支：`feat/lemonade-mvp`（`main` 未改动）
- Change：`relay-and-path-fallback`（C5 发现、连接与中继）
- 规格集合摘要：`cfaf0b6c0a9ec13a6ce1833830621680990f6db889221ce9ac4c304971faff6f`
- 自动评审批准：`openspec/approvals/relay-and-path-fallback.tsv` 的 `auto_approve` 行（`mode=automated`、`human_approved=false`、verifier `aee5032509f5c9ff7`、conclusion=PASS）
- 验证记录：同 TSV 的 `verify` 行（`operator=agent`，不是人工签名，不代写 `human_approve`）
- 证据目录：`docs/app/verification/relay-and-path-fallback/verification/`
- 对齐矩阵：`docs/app/verification/relay-and-path-fallback/prd-traceability.md`

## 命令与结果

| 命令 | 结果 | 证据文件 |
|---|---|---|
| `GOPROXY=off go test -race -count=1 ./...` | 退出码 0；全部包 `ok`（`internal/transport` 16.588s、`tests/e2e` 50.133s 等） | `verification/go-test-race.txt` |
| `GOPROXY=off go vet ./...` | 退出码 0 | `verification/go-vet.txt` |
| `GOPROXY=off go build ./...` | 退出码 0 | `verification/go-build.txt` |
| `openspec validate relay-and-path-fallback --strict` | `Change 'relay-and-path-fallback' is valid`，退出码 0（INFO：主 spec `local-space-identity` 待 change 1 归档后同步） | `verification/openspec-validate.txt` |
| `python3 scripts/openspec_gate.py --repo .` | `lemonade openspec gate passed`，退出码 0 | `verification/openspec-gate.txt` |
| `go test -race -count=1 -v -timeout 300s -run '^TestE2ETransport' ./tests/e2e/` | 5 个 E2E 全部 PASS，包 `ok` 36.890s，退出码 0 | `verification/e2e-transport.txt` |
| 干净临时目录 smoke（`/tmp/lemonade-change2-smoke`） | 退出码 0；四二进制构建、control/relay/daemon 启动、`healthz` `tunnels=1`、`lsof` 断言与日志见文件 | `verification/smoke.txt` |

## 真实流程 E2E 覆盖

- `TestE2ETransport`（PASS 4.81s）：真实 `lemonade-control`、`lemonade-daemon`、`lemonade-relay` 二进制。默认 daemon 与仅中继 daemon `lsof` 无 TCP LISTEN；relay 无令牌或缺少证书启动失败（exit 2）；临时 CA 签发的 TLS 证书下 relay 隧道注册成功，不受信 CA 的 daemon 不注册隧道且 `DialRelay` 返回 `relay_unavailable`；主 daemon 显式 `--direct-listen`/`--tailscale-listen` 双监听 + 中继隧道，`lsof` 含两个监听地址，目录快照含对应 `lan`/`tailscale` 端点提示；仅 Tailscale listener 传 `--mdns` 无 UDP 且日志无 mDNS 公告；`DirectoryCache` 拉取验签、缓存文件 `0600`、无密钥、来源 `directory` 与 `cache`；fake Tailscale Running 时优先 `Kind=tailscale`（来源 `directory`/`qr`/`cache`），LAN 来源顺序 `mdns`→`qr`→`directory`→`cache`；LAN 直连与中继路径分别跑完整会话命令、审批、快照、事件订阅、幂等重试、冲突与错误读取码，并与本地 Unix socket 结果逐字段一致（`fake_effects=3`）；直连不可达降级中继 `Kind=relay,Source=relay` 且 attempts 记录失败直连与成功中继；中继流关闭后 `streams=0`；短 TTL 凭证续签后 `ExpiresAt` 增长且 Ping/读取成功。
- `TestE2ETransportSecrets`（PASS 0.35s）：daemon 经 `tcpTap` 连接真实 relay，`DialRelay` 走中继。普通哨兵正文仅存在于节点 SQLite `events` 中 `type='message.user' AND visibility='content'` 的事件，且 `node.db`/`node.db-wal` 原始字节可检索到；非法 scenario 与不支持 adapter 的 `session.start` 携带 `secret` 哨兵被拒且响应不回声；`visibility='secret'` 事件数为 0；扫描 relay 日志、tap 捕获字节、relay 临时目录（仅 token 与 relay.log）、control DB/WAL/日志、node 日志、directory cache 均无普通正文/secret/relay token/owner、device、node、authority 私钥；node DB/WAL 无 secret/token/私钥。
- `TestE2ETransportRevocation`（PASS 4.89s）：同一设备同时建立直连与中继活动通道及事件订阅，owner 撤销后两个订阅均以 `membership_revoked` 终止、连接 Ping 失败、旧凭证 `DialDirect` 与 `DialRelay` 重连均返回 `membership_revoked`；viewer 可读快照并订阅，写命令返回 `rejected/role_denied`，node DB `command_inbox` 记录 `status='rejected', reason_code='role_denied'`、session stream 写入 `command.rejected` 事件、`fake_effects` 不增且正文未落盘；控制面 `--offline-grace 4s` 停止后，从磁盘重载 `DirectoryCache`（来源 `cache`）仍可在有效期内直连读取，快照过期后旧连接被关闭、新 `DialDirect` 返回 `authorization_unavailable`、缓存 `Expired()=true` 且 `Snapshot()` 拒绝返回。
- `TestE2ETransportLongLived`（PASS 4.91s）：进程内 TLS1.3 中继缩短 `StreamIdleTimeout=500ms`，真实 daemon 经中继，设备凭证 TTL 400ms/RenewBefore 250ms；订阅跨越 1.5s（3 倍凭证 TTL 与空闲窗口）后仍存活，Ping 成功、`Channel.ExpiresAt()` 增长、能收到新 prompt 事件且 node DB 内容事件可查；慢客户端（不读取的原始 relay websocket 客户端）被 relay 写超时/队列隔离，仅自身流关闭（`streams` 回到 1），同节点其他流 echo 成功，daemon 节点新 prompt 仍持久化；缩短 `TunnelPingInterval=100ms`/`TunnelReadTimeout=400ms` 下 `TunnelNode`（Ping 80ms/Read 300ms）持续 1.2s 保持连接且 `Reconnects()=0`；不回应 PING 的静默原始隧道被 relay 回收；经 `tcpTap.CutAll()` 切断后 `TunnelNode.Reconnects()>=1`、健康 `tunnels=1`、旧流关闭、新流 echo 成功；面对静默 TLS websocket 服务端的 `TunnelNode` 在 `ReadTimeout` 后连续重连；结束时 `streams=0`、`tunnels=0` 且 goroutine 数量回落到基线容差内。
- `TestE2ETransportDiscovery`（PASS 15.12s）：`discovery.Browse` 正常公告返回提示、`FilterHints` 过滤错误 Space/节点/公钥提示、`HintCandidates` 生成 `lan+mdns` 候选；`SetBlock` 超时返回 `Degraded=true, Reason=browse_timeout`；`SetError` 返回 `browse_failed` 与稳定错误码；阻塞 `Discover` 在 `DiscoveryTimeout` 内取消，`Discovery.Reason=discovery_timeout` 在直连成功、中继成功与无中继 `path_unavailable` 三种结果中均保留；`discovery.Browse` 阻塞经 `DiscoverResult` 传入 `PathResult.Discovery` 得到 `browse_timeout` 并在中继成功时保留；fake Tailscale Running 时 `Kind=tailscale,Source=qr/directory` 优先且不尝试 LAN/中继，Stopped 时按 `tailscale_unavailable` → `lan mdns/qr/directory/cache path_unavailable` → `relay ok` 顺序尝试并全部成功降级，fake Tailscale 挂起在 `TailscaleTimeout=200ms` 后降级 LAN；8 个 blackhole 直连候选加可达中继时记录 `budget_exhausted` 与 `path_unavailable` 尝试并在 3s 预算内成功选中中继，blackhole 活动连接归零；无中继全部不可达返回 `path_unavailable` 与完整 attempts 诊断；结束时 goroutine 回落到基线容差内。

## 本地冒烟与产物路径

按 `docs/app/run-local.md` 在干净目录 `/tmp/lemonade-change2-smoke` 执行并保留现场（真实输出见 `verification/smoke.txt`）：

- 二进制：`/tmp/lemonade-change2-smoke/bin/{lemonade,lemonade-control,lemonade-daemon,lemonade-relay}`
- 临时 PKI：`/tmp/lemonade-change2-smoke/pki/{ca.crt,ca.key,relay.crt,relay.key,relay-token}`
- 控制面数据库：`/tmp/lemonade-change2-smoke/control/control.db`
- 节点数据库：`/tmp/lemonade-change2-smoke/node/node.db`
- 日志：`/tmp/lemonade-change2-smoke/{control.log,relay.log,node.log}`
- 实测：`relay_health_before={"ok":true,"tunnels":0,"streams":0}`，daemon 启动后 `relay_health_after={"ok":true,"tunnels":1,"streams":0}`；`lsof` 显示 control 无 TCP LISTEN、daemon 仅显式 `127.0.0.1:18443`、relay 仅 `127.0.0.1:19443`；control 日志含 `update_node_endpoints` 成功；`snapshot` 返回 `directory_seq=3` 与有效签名快照元数据；`control.sock`/`node.sock` 为 `srw-------`，节点密钥目录 `drwx------`。

## 实现说明与残余风险

- 实现期间由真实二进制 E2E 暴露并修复了 `internal/transport/noise.go` 的客户端授权竞态：服务端在授权成功后立即发送 HTTP/2 SETTINGS 应用帧，客户端 `readLoop` 原先在 `AuthenticateChannel` 返回后才置授权标志，可能误判 `app frame before authorization` 关闭连接；现改为在读到 `FrameTypeAuthOK` 时按帧顺序立即 `SetAuthorized(true)` 再分发控制帧。
- `internal/localapi/transport_rpc_test.go` 修正 protobuf 值拷贝（改用 `proto.Clone`），使 `go vet` 无 copylocks 警告。
- 中继为瞬时内存路由与有界队列，不持久化业务载荷或密文正文；控制面离线时依赖已签目录快照有效期，过期后 fail-closed。
- 目录同步在 50ms 撤销检查循环内按上次同步时间节流（250ms），最坏撤销感知延迟约 50ms 加同步耗时；直连候选逐串行探测，8 个不可达候选会消耗直连预算并把剩余候选标为 `budget_exhausted`，符合默认 3 秒预算设计。
- 当前仅覆盖 fake 适配器与 Go SDK 客户端；真实 Agent 适配器、桌面/移动界面、控制面中继租约与多节点展示属于后续 change。

## UX 验收

本 change 无界面：主流程 `0 用户步骤 / 0 新概念 / 无界面 / 异常路径一键下一步 N/A`。用户无需登录、账号、网络配置或模型密钥；路径类型、来源与降级原因只作为后续诊断折叠展示的数据源。

## 自动批准边界

本文件、`verification/` 产物及 TSV `verify` 行是自动验证证据，不构成人工批准；未执行归档、主规格同步、合并主分支或生产发布。
