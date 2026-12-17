# change 1 本地运行与安全边界

本说明对应 `core-protocol-and-edge-skeleton`（C1 节点运行时、C4 本地 Space 身份）。change 1 没有用户界面、没有公网监听、没有中继或局域网发现、没有真实 Agent 适配器、没有 worktree、工单、SSH 首装或 SuperBot，也没有 Provider 或 API Key 配置入口。

## 构建

需要 Go 1.26+ 与 OpenSpec CLI（仅规格校验使用）。

```bash
go build -o bin/lemonade ./cmd/lemonade
go build -o bin/lemonade-control ./cmd/lemonade-control
go build -o bin/lemonade-daemon ./cmd/lemonade-daemon
```

## 从干净临时目录启动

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

## 安全边界

- 控制面与节点只监听本机 Unix domain socket（权限 `0600`），数据目录 `0700`，本机密钥文件 `0600`，不监听 TCP。
- 设备与节点身份密钥在本机生成，不进入 SQLite、审计、日志、错误、命令行参数或环境变量。本机文件密钥库以操作系统用户和文件权限作为边界，不宣称防御同一 OS 用户被攻陷。
- 本地 Space 零账号：没有登录接口、密码、邮箱或云端账户；初始化只接受本机端点上的有效持有证明，认领只接受有效一次性邀请令牌，管理操作由 active owner 设备签名授权。
- 邀请原始令牌只在首次签发响应返回一次；控制面数据库只保存摘要。幂等重试不再次返回令牌且不使原令牌失效。
- 签名命令在节点侧先验签再查收件箱；同一 `command_id` 同签名信封重试直接返回已存终态，不重复产生业务或工具副作用。收件箱终态与事件保留策略见设计文档。
- 事件、outbox、收件箱与业务状态同事务写入 SQLite WAL；数据目录文件锁阻止两个控制面或两个 daemon 同时写同一目录。
- 日志与错误只包含白名单字段和稳定原因码，不包含私钥、令牌原值、堆栈或上游原始异常。
- 这是 change 1 的本地开发边界。备份 Space 权威密钥与 owner 密钥是用户责任；密钥轮换、备份恢复、多实例高可用、系统钥匙串和网络传输不在本 change 范围内。
