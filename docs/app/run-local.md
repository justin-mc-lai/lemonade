# change 1–2 本地运行与安全边界

本说明对应 `core-protocol-and-edge-skeleton`（C1 节点运行时、C4 本地 Space 身份）与 `relay-and-path-fallback`（C5 发现、连接与中继）。当前仍没有用户界面、没有真实 Agent 适配器、没有 worktree、工单、SSH 首装或 SuperBot，也没有 Provider 或 API Key 配置入口。

## 构建

需要 Go 1.26+ 与 OpenSpec CLI（仅规格校验使用）。

```bash
go build -o bin/lemonade ./cmd/lemonade
go build -o bin/lemonade-control ./cmd/lemonade-control
go build -o bin/lemonade-daemon ./cmd/lemonade-daemon
go build -o bin/lemonade-relay ./cmd/lemonade-relay
```

## 从干净临时目录启动（本机 Unix socket）

```bash
TMP=$(mktemp -d)
./bin/lemonade-control --data-dir "$TMP/control" --socket "$TMP/control.sock" &
CONTROL_PID=$!
# 等待 control.sock 出现（权限应为 srw-------）

./bin/lemonade init \
  --control-socket "$TMP/control.sock" \
  --keys-dir "$TMP/owner-keys" --device-id dev_owner --space-name "Home"
# 输出 space_id、authority_public_key（hex）、authority_fingerprint

# 用返回的 SPACE_ID 登记节点：节点密钥在本机生成
./bin/lemonade node register \
  --control-socket "$TMP/control.sock" \
  --keys-dir "$TMP/owner-keys" --device-id dev_owner \
  --node-keys-dir "$TMP/node/keys" --node-id node_home \
  --space-id "$SPACE_ID" --name "Home Mac"

./bin/lemonade-daemon \
  --data-dir "$TMP/node" --socket "$TMP/node.sock" \
  --control-socket "$TMP/control.sock" \
  --space-id "$SPACE_ID" --node-id node_home \
  --authority-public-key "$AUTHORITY_PUBLIC_KEY_HEX" &

# 基本查询：节点以自身签名读取请求拉取并校验目录快照
./bin/lemonade snapshot \
  --control-socket "$TMP/control.sock" \
  --node-keys-dir "$TMP/node/keys" --node-id node_home \
  --space-id "$SPACE_ID" --authority-public-key "$AUTHORITY_PUBLIC_KEY_HEX"

kill $CONTROL_PID
```

节点守护进程的 `--authority-public-key` 也可从 `lemonade node register` 输出的 `authority_public_key` 字段获得；首次登记后节点只信任该公钥签发的目录快照。

## 远程访问：直连、局域网发现与中继（change 2）

默认 daemon 只监听本机 Unix socket，不开放任何 TCP 端口。远程访问需要显式配置监听或中继：

- `--direct-listen host:port`：显式 LAN/Tailscale 地址的 TLS 1.3 + Noise + HTTP/2 NodeService 监听，拒绝空主机、`0.0.0.0`、`::`、`*`，并向控制面目录发布 `lan` 端点提示。
- `--tailscale-listen host:port`：发布 `tailscale` 端点提示；仅配置该监听时即使传 `--mdns` 也不公告 mDNS。
- `--mdns`：仅在存在非通配 LAN listener 时通过 `_lemonade._tcp` 发布最小 TXT 信息（协议版本、Space 短指纹、节点 ID、能力摘要、节点公钥指纹）；公告失败不阻塞启动，组播被阻断时客户端降级。
- `--relay-url https://host:port`、`--relay-ca ca.pem`、`--relay-token-file token`（或 `LEMONADE_RELAY_TOKEN`）：节点只主动出站连接中继，不开放入站端口；中继 TLS 使用指定 CA 或系统根证书校验。

中继网关需要 TLS 证书与运维隧道令牌，缺失时拒绝启动：

```bash
./bin/lemonade-relay \
  --listen 127.0.0.1:9443 \
  --tls-cert-file relay.crt --tls-key-file relay.key \
  --relay-token-file relay-token
# 健康检查：GET https://127.0.0.1:9443/healthz 仅返回 {"ok":true,"tunnels":N,"streams":M}
```

中继只转发密文帧（Noise 通道位于节点与客户端之间），不解析 Protobuf 业务内容，不持久化路由或业务数据，日志只含 `node_id`、`stream_id`、字节数与稳定错误码。

客户端（Go SDK，`internal/client` + `internal/transport`）用设备身份读取已签目录快照并写入 `0600` 本地缓存（无业务正文或私钥），然后通过 `PathSelector` 按固定顺序尝试：

1. Tailscale 直连（候选 `Kind=tailscale`，来源 `tailscale`/`mdns`/`qr`/`directory`/`cache`）。
2. 局域网直连（`Kind=lan`，来源顺序 `mdns` → `qr` → `directory` → `cache`）。
3. 中继（`Kind=relay`，`Source=relay`），整体默认 3 秒预算、上限 5 秒，并预留中继时间。

每次尝试记录目标节点、类型、来源、地址脱敏摘要、成功/失败与稳定错误码；发现超时或失败只降级不阻塞，原因保留在结果诊断字段中。撤销设备后活动通道与订阅关闭，旧凭证重连返回 `membership_revoked`；控制面离线时在已签快照有效期内可继续直连，快照或短期凭证过期后 fail-closed 返回 `authorization_unavailable` / `credential_expired`。

## 安全边界

- 控制面与节点默认只监听本机 Unix domain socket（权限 `0600`），数据目录 `0700`，本机密钥文件 `0600`。只有显式配置 `--direct-listen`/`--tailscale-listen` 才开放 TCP 监听；中继网关只监听显式 TLS 地址。
- 设备与节点身份密钥在本机生成，不进入 SQLite、审计、日志、错误、命令行参数或环境变量。本机文件密钥库以操作系统用户和文件权限作为边界，不宣称防御同一 OS 用户被攻陷。
- 远程 NodeService 流量使用 TLS 1.3 外层加 Noise XX（`Noise_XX_25519_ChaChaPoly_SHA256`）内层，客户端固定目录中的节点 X25519 公钥，设备用 Ed25519 签名短期 `TransportAuth` 授权并在到期前续签；中继只看到密文字节。
- 本地 Space 零账号：没有登录接口、密码、邮箱或云端账户；初始化只接受本机端点上的有效持有证明，认领只接受有效一次性邀请令牌，管理操作由 active owner 设备签名授权。
- 邀请原始令牌只在首次签发响应返回一次；控制面数据库只保存摘要。幂等重试不再次返回令牌且不使原令牌失效。
- 签名命令在节点侧先验签再查收件箱；同一 `command_id` 同签名信封重试直接返回已存终态，不重复产生业务或工具副作用。收件箱终态与事件保留策略见设计文档。
- 事件、outbox、收件箱与业务状态同事务写入 SQLite WAL；数据目录文件锁阻止两个控制面或两个 daemon 同时写同一目录。
- 日志与错误只包含白名单字段和稳定原因码，不包含私钥、令牌原值、堆栈或上游原始异常。
- SSH 只用于后续 change 7 的一次性节点首装，不是运行时通道；运行时只使用直连或中继。
- 这是 change 1–2 的本地开发边界。备份 Space 权威密钥与 owner 密钥是用户责任；密钥轮换、备份恢复、多实例高可用、系统钥匙串和桌面/移动界面不在本阶段范围内。

## 验证命令

```bash
GOPROXY=off go test -race -count=1 ./...
go vet ./...
go build ./...
openspec validate relay-and-path-fallback --strict
python3 scripts/openspec_gate.py --repo .
go test -race -count=1 -run TestE2ETransport ./tests/e2e/...
```
