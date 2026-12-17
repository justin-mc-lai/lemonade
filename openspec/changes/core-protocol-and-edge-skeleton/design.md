# Design

## Context

本 change 是绿地 M0 骨架，只建立控制面与节点运行时的真实语义边界。产品动机与范围见 `proposal.md`，外部行为契约见两份 capability spec；架构约束来自 `docs/app/architecture.md` 与 `docs/app/decisions.tsv`。

当前没有代码、数据库或对外协议需要兼容。后续 change 2 接入网络与中继，change 3 接入真实 Agent，change 4 接入 worktree，change 5 和 9 接入桌面与移动端，因此本 change 必须把身份、事件、命令、审批和恢复语义固定在可复用的领域/协议层，不把本地实现泄漏给未来客户端。

## Goals / Non-Goals

**Goals**

- 提供可启动、可测试的 `lemonade-control` 与 `lemonade-daemon` Go 二进制，以及共享 Protobuf 契约。
- 零账号创建本地 Space，设备本机生成密钥，一次性邀请经所有者确认后加入，撤销版本可验证生效。
- 节点拥有会话、事件、命令收件箱、审批和 outbox 的唯一写权限，崩溃恢复不重放旧命令或旧批准。
- 用假适配器证明正常、拒绝、重复、并发、断线补齐和重启路径，不依赖真实 Agent。

**Non-Goals**

- 不做公网监听、Noise 通道、中继、mDNS/DNS-SD、Tailscale 探测或局域网降级。
- 不做 Claude Code、Codex、OpenCode 适配、已有会话发现、模型能力探测或 Provider 接入。
- 不做 worktree、Git 操作、工单、交付、桌面端、移动端、SSH 首装、SuperBot 与通知。
- 不做多 Space、多租户、OIDC/SSO、高可用、备份恢复、密钥轮换和跨实例同步。

## Decisions

### D1 模块与服务边界

采用两个独立进程和一个共享协议包，避免控制面数据库与节点运行时数据库共享表或事务。

| 边界 | 所有状态 | 不拥有 |
|---|---|---|
| `lemonade-control` | Space、设备成员、邀请与认领、节点目录、授权版本、审计、幂等操作、Space 权威密钥 | 会话、事件、命令收件箱、工具执行 |
| `lemonade-daemon` | Session、SessionIncarnation、事件、命令收件箱、审批、工具执行、outbox、节点密钥 | Space 邀请、成员目录、全局角色、业务工单 |
| 假适配器 | 无持久写权限；只返回适配器事件和结果 | 数据库、事件存储、收件箱、审批存储 |

代码按所有权分层：`internal/domain` 保存纯状态与转换；`internal/control` 保存 Space 与目录；`internal/runtime` 保存会话和审批；`internal/eventstore` 保存事件、快照和 outbox；`internal/command` 保存签名校验与收件箱；`internal/approval` 保存审批和执行；`internal/adapter` 定义适配器端口与假实现；`internal/store` 管理 SQLite；`internal/keystore` 管理本机密钥；`internal/localapi` 只做本地传输和 Protobuf 映射。领域层不依赖 SQLite、ConnectRPC、Wails 或 React。

`docs/app/tech-stack.md` 中的仓库布局是早期示意；本 change 以 D1 的模块边界为准，命名映射为：`cmd/lemonaded` → `cmd/lemonade-daemon`，`internal/session` → `internal/runtime`，`internal/auth` → `internal/control` + `internal/keystore`，`proto/` → `proto/lemonade/v1`（生成的 Go 代码与协议辅助放在 `internal/protocol`），`internal/transport` 在 change 2 引入。

change 1 的服务只绑定本机受限端点：Unix 上为权限 `0600` 的 Unix domain socket，Windows 上为仅当前用户可访问的命名管道。默认不监听 TCP，不存在匿名远程创建入口。本地 ConnectRPC 只用于进程间边界和 server-streaming 测试；本地线路不是未来公网协议承诺，change 2 可在保持 Protobuf 与行为契约不变的前提下切换为 Noise/TLS、WebSocket 和转发层。

管理器操作由现有 owner 设备的签名请求授权；初始化和首次认领只接受本地端点上的有效证明或有效邀请令牌。没有账户服务、密码校验或邮箱流程。

### D2 密钥、签名与秘密边界

每台设备首次初始化生成两把独立密钥：

- Ed25519 身份签名密钥：用于初始化、认领、管理操作、命令和审批输入签名。
- X25519 静态通道密钥：为 change 2 的 Noise_XX 固定身份，本 change 只生成、保护并登记公钥，不建立加密连接。

节点与桌面/移动设备使用不同密钥和不同 ID 前缀。Space 主机生成自己的 Ed25519 权威签名密钥，只由控制面宿主持有；节点在登记时固定 Space 权威公钥，用于验证之后全部目录快照。

`KeyStore` 端口隐藏平台密钥库。change 1 提供受限文件实现：密钥目录 `0700`、文件 `0600`，写入使用临时文件、`fsync` 和原子重命名。私钥不进入 SQLite、审计、日志、错误、导出、命令行参数或进程环境。桌面端在 change 5 可把同一端口接到系统钥匙串，而不改变协议。

签名不依赖 JSON 字段顺序或通用 Protobuf 编码。所有被签对象使用同一自定界、无歧义的规范值文法：

```text
value := 0x00                                   # 仅可选字段缺省
       | 0x01 <0|1>                             # bool，只接受 0 或 1
       | 0x02 <u32 big-endian>                  # u32
       | 0x03 <u64 big-endian>                  # u64，Unix 时间为毫秒
       | 0x04 <u32 len><len bytes>              # bytes，最大长度由 schema 限制
       | 0x05 <u32 len><len UTF-8 bytes>        # text，严格 UTF-8，不做隐式规范化
       | 0x06 <u32 count><value>...             # list，按语义集合排序
       | 0x07 <u32 count>(<u16 tag><value>)...  # struct，tag 升序且唯一
signed_bytes := <u32 domain_len><ASCII domain><value(struct)>
```

struct 的字段由 schema 版本确定，`count` 给出结束边界；非可选字段禁止 `0x00`，可选字段缺省时仍占固定 tag 并以 `0x00` 结束。schema 为长度、列表计数、struct 字段数和嵌套深度设上限。解码器必须拒绝未知或重复 tag、乱序 tag、非法 UTF-8、未知类型、超限长度、越界计数和尾随字节；签名载荷一律禁止无序 map。`payload_hash` 必须等于原始载荷字节的 `SHA-256`，发送方重试时复用相同载荷字节。域标签至少包括：

| 用途 | 域标签 |
|---|---|
| 初始化 Space | `lemonade.space-init.v1` |
| 认领邀请 | `lemonade.invite-claim.v1` |
| Space 管理操作 | `lemonade.space-op.v1` |
| 节点登记 | `lemonade.node-register.v1` |
| 控制命令 | `lemonade.command.v1` |
| 签名读取与订阅请求 | `lemonade.read-request.v1` |
| 审批输入哈希 | `lemonade.approval-input.v1` |
| 目录快照 | `lemonade.directory-snapshot.v1` |

命令签名覆盖 `space_id`、`command_id`、类型、节点/会话/运行实例目标、行为者、设备 ID、`issued_at`、`expires_at`、前置条件（epoch、状态、expected_seq）和载荷原始字节哈希。域标签防止命令签名被改用作 Space 管理签名、读取请求、认领证明或审批输入签名；改投目标、Space 或用途都会验签失败。审批输入哈希覆盖规范动作字节、`action_kind`、`action_summary`、工具调用 ID、目标运行实例/会话/epoch 与 Space/节点；秘密动作正文使用节点内容引用而不是内联字节。

邀请和初始化随机标识使用 CSPRNG。原始邀请令牌为 32 字节随机数的无填充 base64url 文本，只在高熵且隐藏输入的前提下比较。控制面只保存 `SHA-256("lemonade.invite-token.v1\0" || token_bytes)`；`IssueInvite` 首次响应返回一次原值，幂等重试只返回邀请元数据且不再次返回原令牌，同时不使原令牌失效（原令牌仍可由目标设备在过期或撤销前使用一次），避免为了幂等而持久化原令牌。

所有错误响应只返回稳定原因码、可重试标志和必要版本号。日志和审计通过白名单字段构造；测试使用哨兵令牌、哨兵私钥检查数据库、日志、错误、审计与导出均不包含原值。

### D3 控制面数据模型与授权版本

控制面每个数据目录只托管一个本地 Space。数据库使用 SQLite WAL，表由嵌入式版本化迁移管理。ID 采用前缀 + ULID；时间和过期判断统一使用控制面注入时钟的 UTC 毫秒，客户端时间不参与授权。

| 表 | 关键数据 | 不变量 |
|---|---|---|
| `spaces` | `space_id`、名称、权威公钥指纹、`auth_version`、时间 | 每个数据目录最多一行；初始化后不可创建第二个 |
| `devices` | `device_id`、签名/通道公钥、角色、节点范围、`active/revoked`、`revoked_at_version` | 公钥唯一；`revoked` 不可逆；成员身份不保存私钥 |
| `invites` | 邀请 ID、令牌摘要、角色、节点范围、过期时间、签发设备、`revoked/accepted` 终态 | 未接受时状态由可信时间与撤销位确定；终态不可回退 |
| `invite_claims` | 邀请 ID、认领 ID、设备公钥、nonce、认领时间、状态 | 每个邀请最多一个待确认认领；同设备重试复用同认领 |
| `nodes` | 节点 ID、签名/通道公钥、登记来源、`active/revoked`、撤销版本 | 节点公钥唯一；同 ID 不得更换公钥； revoked 不复用 |
| `idempotency_ops` | 作用域、幂等键、请求摘要、结果摘要、结果元数据 | 同键不同摘要拒绝；不保存令牌或私钥原值 |
| `audit_log` | 时间、Space、行为者、目标、动作、结果、原因码、版本、关联 ID | 仅追加；触发器拒绝 UPDATE/DELETE；与状态同事务 |
| `directory_snapshots` | `directory_seq`、`auth_version`、`issued_at`、`valid_until`、摘要与签名快照字节 | 序号单调；每份快照可重复读取；续签不改变授权状态 |

角色为 `owner`、`collaborator`、`viewer`。`owner` 管理 Space、邀请、设备、权限变更、撤销和全部节点；`collaborator` 只能查看、控制并审批节点范围内的节点；`viewer` 只能查看范围内节点。`UpdateDeviceAuthorization` 只能由 active owner 修改成员角色或节点范围，并在同一事务递增 `auth_version`、写审计与幂等结果；任何撤销、降级或范围收窄都必须保留至少一个 active owner，否则以 `last_owner_required` 拒绝。`node_scope` 规范化为“全部”或有序列节点 ID 集合；每个请求按当前目录版本重新计算权限，发现结果、IP 和客户端声明均不参与授权。

邀请状态机：

```text
issued -> claimed -> accepted
   |         |
   +---------+-> revoked
   +---------+-> expired
```

`accepted`、`revoked`、`expired` 为终态。过期由可信时钟在读取、认领和确认时判定。撤销设备只改变 `devices`，不改变历史邀请接受记录；已经签发的旧快照因版本较低而失效。

设备撤销和节点登记都递增 `auth_version`。`auth_version` 是项目架构中的授权/撤销版本：确认成员、调整角色/范围、撤销设备、登记或撤销节点时在同一事务加一；签发邀请或尚未获得访问权的认领不递增。`directory_seq` 独立于 `auth_version`：每次签发或有效期续签都递增，因此无授权变化时也能更新 `valid_until`，但 `auth_version` 与目录授权状态保持不变。已签快照持久化在 `directory_snapshots`，服务重启不会丢失当前有效授权。目录快照包含当前全部成员和节点的状态及范围，因此节点总能识别 revoked 身份和旧版本。

所有管理操作先校验操作者签名与用户要求，再在一个单一写者事务中完成“状态检查、状态写入、`auth_version` 递增（如适用）、`directory_seq` 递增与目录快照签名持久化、审计写入、幂等结果写入”。任何导致 `auth_version` 递增的提交都必须同时持久化新的已签名 `DirectorySnapshot`，不存在只更新授权而未签发新快照的可见窗口。审计触发器保证正常接口无法修改或删除审计。

管理操作按以下顺序做确定性检查：先验签并确认行为者设备在目录中 active（否则 `membership_revoked` / `membership_not_active`），再确认行为者角色为 owner（否则 `role_denied`），再检查目标与业务约束（含 `last_owner_required`），最后执行状态写入。因此两个 owner 并发互相撤销时，先提交者成功；后提交者的行为者已被撤销，以 `membership_revoked` 拒绝，Space 始终至少保留一个 active owner。唯一 active owner 撤销自己时，行为者仍 active owner，但目标会使 active owner 数量归零，以 `last_owner_required` 拒绝。

邀请可由 owner 通过 `RevokeInvite` 主动撤销：`issued`/`claimed` 状态在同一事务转为终态 `revoked`，并记录审计与幂等结果；已处于终态的邀请重复撤销幂等返回原状态且不重复递增版本或写审计副作用。撤销设备时，设备本身转为 `revoked`，该设备签发的尚未接受邀请（`issued`/`claimed`）在同一事务转为 `revoked`，其待确认认领不可再确认；已接受的邀请历史记录保持不变。已撤销设备的原公钥、原 `device_id` 不得再次认领或登记。

节点登记流程：节点先在本机生成独立的 Ed25519/X25519 密钥，并用 `lemonade.node-register.v1` 域签名登记证明，覆盖 `space_id`、`node_id`、两把公钥、名称、nonce、签发与过期时间；owner 再以 `lemonade.space-op.v1` 的 `register_node` 操作签名授权，操作载荷包含该节点登记证明的规范字节或摘要与幂等键。控制面在同一事务内验证 owner 授权与节点自签名证明、检查节点标识与公钥唯一性及撤销状态、写入 active 节点、递增 `auth_version`、签发并持久化新目录快照。响应返回节点记录、`space_id`、Space 权威公钥与指纹、当前 `auth_version`/`directory_seq` 及已签名目录快照；节点在首次登记时固定该权威公钥，后续只信任它签发的快照。重复相同登记返回原结果且不重复递增版本；同一节点 ID 更换公钥以 `node_key_conflict` 拒绝；已撤销节点复用原身份以 `node_revoked` 拒绝；非 owner 或无效节点证明以稳定授权/签名错误拒绝。

### D4 已签名目录快照与撤销收敛

`DirectorySnapshot` 由 Space 权威密钥签名，包含 `space_id`、单调 `directory_seq`、`auth_version`、签发与有效时间、Space 权威公钥标识、全部设备与节点的状态、角色和节点范围。节点固定 Space 权威公钥并依次校验签名、Space、签发/有效时间与版本：

- `directory_seq` 低于已应用值，或 `auth_version` 低于已应用授权版本：拒绝。
- `directory_seq` 等于已应用值：只有完整摘要相同才幂等返回，不同摘要拒绝。
- `directory_seq` 高于已应用值：接受更高或相同的 `auth_version`，并整体替换授权目录；快照中缺失的旧身份不再视为存在。

控制面只向已登记且 active 的节点返回签名快照或变更通知，节点请求必须携带自身签名的读请求。每次 `auth_version` 递增的授权变更事务已同时签发并持久化新的 `directory_seq` 快照。`GetDirectorySnapshot` 由控制面单一写者读取最新快照；若当前时间已进入 `snapshot_renewal_lead`（默认 12 小时）或快照已过期，则在同一事务递增 `directory_seq`、保持 `auth_version` 和授权目录不变、以新的 `issued_at`/`valid_until` 重新签名并持久化。这样无授权变化的续签不会破坏单调性，也不会与旧快照不可区分。

节点处理路径如下：

1. 启动时加载本机固定信任根和最后一次有效快照；若控制面可达，先拉取最新签名快照。
2. 有控制面连接的在线节点同时订阅目录变更通知；通知只触发拉取新快照，不直接改变授权。
3. 每条新远程命令受理前，节点尝试同步最新快照；若控制面明确返回本节点已撤销，节点停止接受全部远程命令。同步因网络失败时，仅在缓存快照未过 `valid_until` 且本节点未被撤销时按离线模式继续。
4. 节点应用更高 `directory_seq` 后立即关闭不再有权限的订阅流，并让后续请求重新按新快照校验。活动订阅在每次发送批次前检查缓存快照是否仍有效；过期时先尝试续签，续签失败即关闭。
5. 无法同步且没有未过期快照时，节点拒绝新的远程读取与控制；已有本机 Agent 会话继续运行。

`valid_until` 由控制面签发，默认为签发时间加 `offline_authorization_grace=72h`，可配置。它限制离线撤销延迟；客户端时间永远不能延长该期限。在线新命令在控制面可达时先同步再授权，使撤销提交之后的新命令不能沿用旧目录；撤销前已经提交执行的命令保持其顺序。节点不自动把旧 `valid_until` 延长到同一 `directory_seq`，续签必须取得控制面签名的新序号。

本机制不收回被撤销设备已缓存的正文，也不影响节点宿主本机用户的进程和文件。撤销是停止继续授权，不是远程擦除。

### D5 节点数据模型与状态机

节点数据库保存：

| 表 | 关键数据 | 说明 |
|---|---|---|
| `node_meta` | `space_id`、`node_id`、固定根公钥、已应用 `directory_seq`/`auth_version`、快照摘要、`valid_until` | 不以客户端声明更新；任一版本不倒退 |
| `sessions` | `session_id`、适配器、原生会话引用、当前运行实例、`control_epoch` | 会话是稳定工作流标识 |
| `session_incarnations` | `incarnation_id`、状态、能力集合、开始/结束时间 | 每次真实运行单独一行 |
| `stream_heads` | `stream_id`、`last_seq`、`pruned_through_seq` | 与事件、清理同事务更新；重启后保持 |
| `events` | `stream_id`、`seq`、`event_id`、envelope、`payload_sha256`、内容引用 | 主键 `(stream_id, seq)`，`event_id` 全局唯一 |
| `runtime_outbox` | 事件 ID、主题、投递状态、尝试次数 | 与状态、事件同事务写入 |
| `command_inbox` | `command_id`、签名信封摘要、载荷哈希、状态、稳定结果、时间 | 终态保留，不按时间提前清理 |
| `approval_requests` | 审批 ID、运行实例、工具调用 ID、`action_kind`、`action_summary`、`canonical_action`、`input_hash`、`control_epoch`、允许决定、过期时间、状态 | 同一 `(incarnation_id, control_epoch, tool_call_id)` 最多一个请求；摘要、规范动作与哈希必须互相匹配 |
| `approval_executions` | 审批 ID、状态、结果码、效果键、时间 | 与审批决定分离 |
| `fake_effects` | 效果键主键、工具调用 ID、输入哈希、应用时间 | 假适配器的一次性效果账本 |

`sessions.control_epoch` 单调递增：创建会话时初始化；进入 `paused`、暂停期间本机接管、从 `paused` 恢复到 `running`、恢复已退出的原生上下文以及重启恢复将 `waiting_approval` 会话收敛到 `waiting_input` 时都递增。`session.resume` 在同一 `SessionIncarnation` 上恢复被暂停的运行但使用更高 epoch；只有恢复 `exited`/`failed` 的原生上下文才创建新的 `incarnation_id`，同样使用更高 epoch。已签命令前置条件显式携带 epoch，旧命令因此失效。每个 `SessionIncarnation` 持久保存创建时 epoch 和当前状态。

`SessionIncarnation` 允许迁移：

| 当前状态 | 允许进入 |
|---|---|
| `created` | `running`、`failed` |
| `running` | `waiting_input`、`waiting_approval`、`paused`、`exited`、`failed` |
| `waiting_input` | `running`、`paused`、`exited`、`failed` |
| `waiting_approval` | `running`、`waiting_input`、`paused`、`exited`、`failed` |
| `paused` | `running`、`exited`、`failed` |
| `exited`、`failed` | 无，终态 |

所有不在表内的迁移返回稳定状态错误且不写状态。进入 `paused`、本机接管或 epoch 递增时，同一事务将当前待审批请求置为 `superseded`；进入 `exited`/`failed` 时置为 `cancelled`。恢复后不恢复旧批准，必须由适配器基于新输入创建新请求。`secret` 可见性事件若携带内联正文一律拒绝写入（`secret_inline_payload`），只接受不透明内容引用与摘要。

事件流用 `stream_heads.last_seq` 在写事务中分配连续序号。事件写入后只读，事件表与 `runtime_outbox`、业务状态同一事务提交。`occurred_at` 只用于展示。`secret` 可见性拒绝内联正文，只接受不透明内容引用和摘要。

`GetSnapshot` 在同一只读事务中读取领域状态与 `stream_heads.last_seq`，返回 `snapshot_seq`。`Subscribe(after_seq)` 从持久事件表按 `(stream_id, seq)` 补齐后再进入实时 tail；若 `after_seq` 早于持久化的 `stream_heads.pruned_through_seq`，第一帧返回 `reset=true`、当前快照和 `snapshot_seq`，从该序号之后继续。保留清理与 `pruned_through_seq` 更新同事务提交，服务重启后仍以同一水位判定 reset。慢订阅不共享写者的无界通道，只保留有界在途批次和写超时；超限仅断开该订阅并允许按最后 `seq` 重连。

默认保留策略为“同时超过 10,000 条与 7 天的尾部才可清理”：即至少保留每流最新 10,000 条，也至少保留最近 7 天。清理在同一事务更新持久化 `pruned_through_seq` 并删除同时越过两个阈值的旧事件；清理前游标即使跨重启也会触发 reset。配置值可由测试缩短。

### D6 命令签名、收件箱和执行顺序

命令与事件使用不同消息。命令包括 `schema_version`、`space_id`、`command_id`、类型、目标、行为者/设备、签发/过期时间、前置条件、载荷字节、载荷哈希、签名者 ID 和 64 字节 Ed25519 签名。节点按以下顺序处理：

1. 解析信封并检查大小上限；节点有机会时先尝试取得最新有效目录，但失败时不立即拒绝已有结果重试。然后从最新有效目录或最后已知目录（包含 revoked 身份，用于验签识别）找到签名设备公钥并验签，再核对声明载荷哈希。签名无效或设备仍未知时返回稳定错误，不读写收件箱，防止未认证方抢占合法 `command_id`。
2. 单一写者先检查持久收件箱。若 `command_id` 已存在：签名者、完整签名信封摘要和载荷哈希都相同则直接返回已存当前状态或终态结果，不再检查当前授权、有效期或前置条件，也不追加事件或效果；任一摘要不同则返回 `command_id_conflict` 且不改原行。此步骤即使设备后来被撤销也可取回它原先提交命令的结果，但不授权新动作。
3. 只有不存在的 `command_id` 进入新命令流程。节点在线时刷新签名目录；控制面明确报告节点已撤销则拒绝新命令。目录不可达时仅在缓存快照未过 `valid_until` 且本节点未被撤销时按离线模式继续；无法取得有效授权快照时返回可重试的 `authorization_unavailable`，不写收件箱，避免瞬时故障把合法命令固化为终态。
4. 对新命令校验 active 成员、角色、节点范围、节点状态、可信时钟有效期和前置条件。确定性授权、过期或前置失败在单写者事务中写入终态 `rejected` 与稳定原因码，只追加 `command.rejected` 事件，不产生业务状态或工具副作用。已写入收件箱并具有终态的旧 `command_id` 仍按第 2 步幂等返回原终态，不因之后的撤销而重新执行或改变结果；离线节点在重连同步新目录后只拒绝尚未写入收件箱的新命令。
5. 校验通过的简单命令在单写者事务中完成状态变化、业务事件、outbox 与 `command.completed`。需要异步执行的适配器命令先记录 `accepted`，由执行循环推进。

`command_inbox` 终态为 `rejected`、`completed`、`failed`、`interrupted`。MVP 不清理终态墓碑，避免旧 ID 在重启或过期后被复用。`command.completed` 事件按架构中的事件类别表示“命令处理已经终结”，其载荷包含 `outcome=completed|failed|interrupted` 与稳定原因码，不暗示业务动作成功。

重启恢复顺序在取得数据目录文件锁后执行：

1. 加载本机固定根与最后有效目录快照，尝试同步控制面。
2. 将 `accepted`/`running` 且未记录终态的命令原子转为 `interrupted`，追加对应终态事件；不重新调用适配器。
3. 将 `queued`/`running` 的 `approval_executions` 原子转为 `interrupted`，追加 `tool.completed`（`executed=false`、`status=interrupted`），不执行工具；若对应会话仍处于 `waiting_approval`，在同一事务迁移到 `waiting_input` 并递增 `control_epoch`，使旧批准因 epoch 不匹配而失效。若会话已 `paused` 或处于终态，则保持原状态，仅记录执行中断。
4. 保留已有终态命令、审批决定和效果账本。
5. 启动本地服务。继续操作必须使用新 `command_id` 和新的有效审批。

该规则保证“不重放”优先于“自动完成”。若真实适配器在 change 3 接入外部副作用，适配器必须提供幂等键或结果查询能力；不能仅靠本 change 的假适配器事务假设。

### D7 审批与工具执行分离

`ApprovalRequest` 只在受管运行处于 `waiting_approval` 时由运行时根据适配器返回的工具请求创建。请求持久绑定 `tool_call_id`、`action_kind`、有界的 `action_summary`、规范动作字节 `canonical_action`、`input_hash`、epoch、过期时间和允许决定集合。`input_hash` 由 `lemonade.approval-input.v1` 域下的规范 struct 计算，覆盖 Space、节点、会话、运行实例、epoch、`tool_call_id`、`action_kind`、`action_summary` 与 `canonical_action` 字节；带秘密的动作只存节点内容引用，不内联密钥正文。写入前必须由上述字段重算并匹配 `input_hash`。同一运行实例/epoch 下相同 `tool_call_id` 且内容相同返回原请求；相同 ID 但动作摘要、规范动作字节或 `input_hash` 任一变化一律以 `approval_conflict` 拒绝，保留原请求不变，不合并、不执行任一动作。

审批状态机：

```text
pending -> approved
        -> denied
        -> expired
        -> cancelled
        -> superseded
```

五个结果均为终态。`approved` 与 `denied` 仅当决定属于允许集合且由当前有权设备签名时由 `approval.resolve` 命令触发；`expired` 由 daemon 可信时钟或后台收敛判定；`control_epoch` 改变（暂停、本机接管、重启恢复）将未决定请求置为 `superseded`；会话终止置为 `cancelled`；同一 `(incarnation_id, control_epoch, tool_call_id)` 以不同内容/输入哈希重复上报一律以 `approval_conflict` 拒绝并保留原请求，不将其置为 `superseded`。相同决定的幂等重试返回原结果，相反决定返回冲突。

批准决定与工具执行分开存储：

1. `approval.resolve(approve)` 事务校验请求为 `pending`、未过期、epoch、动作摘要、规范动作与 `input_hash`、会话状态匹配，写入 `approved`、创建 `approval_executions(status=queued)` 并追加 `approval.resolved`。此时尚未执行工具。
2. 单写者执行步骤重新从持久字段计算动作摘要、规范动作与 `input_hash`，要求仍满足 `approved`、epoch、`waiting_approval` 状态和有效期，并确认适配器当前待执行的规范动作字节与摘要等于存储值，然后创建 `running` 执行记录并调用适配器。任一字段或动作字节变化都不执行。假适配器是纯函数，不写数据库；运行时在单一事务中写入 `fake_effects`（以执行 ID 为键）、`tool.started`/`tool.completed`、会话状态变化、命令终态和 outbox。
3. 若执行前任一条件变化，不调用适配器，把执行确定性置为 `skipped` 并记录稳定原因码（如 `approval_expired`、`stale_epoch`、`invalid_state`、`approval_input_changed`），不产生 `tool.started` 或效果，并记录 `tool.completed(executed=false,status=skipped)`。会话状态按当前实际状态收敛：仅当会话仍处于 `waiting_approval` 时迁移到 `waiting_input`；若会话已 `paused` 则保持 `paused`，若已进入 `exited`/`failed` 终态则保持终态，不执行非法迁移。旧决定保持历史事实，但不能授权新输入，必须创建新审批请求。
4. 拒绝、过期、取消或在执行前中断的请求不产生效果。重启恢复将未终结的执行转为 `interrupted`，绝不自动重试；若会话仍在 `waiting_approval`，恢复到 `waiting_input` 并递增 `control_epoch`。后续继续操作必须使用新的 `command_id` 与新的 `control_epoch` 触发适配器，适配器在新 epoch 下为同一 `tool_call_id` 创建新的待审批请求；旧 epoch 的已批准请求仅保留为历史事实，不能再次执行。

正常批准且执行成功的会话流为 `waiting_approval -> running -> waiting_input`；拒绝或过期后收敛到 `waiting_input`，等待下一次提示或工具请求。事件名称沿用架构首版集合：实际启动工具才写 `tool.started`，所有工具尝试终结均写 `tool.completed`，用 `executed` 与 `status` 区分成功、失败、跳过和中断。

### D8 适配器端口与假适配器

适配器端口只接收运行时构造的请求并返回规范化结果、能力集合和工具调用请求；工具请求包含 `tool_call_id`、`action_kind`、脱敏摘要、规范动作字节和 `input_hash`，不向适配器暴露数据库句柄、事务或事件写入器。适配器产生的每条事件先通过运行时校验类型、可见性、大小和状态守卫，再由运行时持久化。

change 1 的命令目录为 `session.start`、`session.send_prompt`、`session.pause`、`session.resume`、`session.stop`、`approval.resolve`。假适配器显式声明支持这些基础操作和审批拦截，不声明 `fork`、checkpoint 或真实 Agent 探测；未声明命令返回 `unsupported_capability`。假适配器通过 `session.start` 的适配器私有配置字节选择确定性场景，不向领域模型加入测试字段。事件中的适配器名固定为 `fake`，避免与真实适配器混淆。

需要审批的假工具不会在 `send_prompt` 事务中执行：该事务只保存待审批请求和 `approval.requested`，效果账本为空。批准后执行步骤才在唯一效果主键约束下写入一次 `fake_effects`。重复批准、重复命令、重启和重复工具调用都由收件箱/审批唯一键阻止第二个效果。

### D9 本地协议与服务表面

共享协议位于版本化 Protobuf 包中，区分控制面服务与节点服务。领域记录不直接暴露内部表结构；服务只返回快照、事件、命令结果、审批和执行状态。

控制面最小服务：

- `InitializeSpace`：本地持有证明初始化唯一 Space 与 owner。
- `IssueInvite`、`ClaimInvite`、`ApproveInviteClaim`、`RevokeInvite`：邀请生命周期；撤销邀请只允许 active owner 签名，终态不可回退。
- `UpdateDeviceAuthorization`、`RevokeDevice`、`RegisterNode`、`RevokeNode`：成员范围、角色、撤销与节点目录；最后 active owner 保护在单一写者事务内执行；`RegisterNode` 同时要求节点自签名登记证明与 owner 签名授权，并在响应中固定 Space 权威公钥与当前签名目录快照。
- `GetDirectorySnapshot`、`WatchDirectoryVersion`：仅 active 节点以自身签名读请求拉取签名快照和接收版本变更通知。

节点最小服务：

- `SubmitCommand`、`GetCommandResult`：签名命令提交与终态查询。
- `GetSnapshot`、`SubscribeEvents`：流快照和事件续传。
- `GetSession`、`ListApprovals`：供测试和后续客户端读取运行与审批投影。

除初始化、认领和管理操作外，`GetSnapshot`、`SubscribeEvents`、`GetSession`、`ListApprovals`、`GetCommandResult` 与节点侧目录读取都要求 `lemonade.read-request.v1` 签名请求。读请求包含 schema 版本、Space、请求 ID、签名者种类与 ID、目标服务、请求种类、目标 ID/查询参数、签发与过期时间；节点/控制面从当前有效目录解析签名者公钥并校验 active 状态、角色、节点范围和有效期。无法取得有效目录时返回可重试 `authorization_unavailable` 且不返回数据。事件订阅在每次发送批次前以及目录版本变化时重新校验；读请求过期或权限撤销后关闭订阅，客户端重新签名并从最后序号续传。`SubmitCommand` 的既有命令重试按 D6 的验签后收件箱流程处理，不因读请求失效而重放效果。

所有服务返回结构化错误码。常用稳定码包括 `invalid_signature`、`invalid_read_request`、`read_expired`、`membership_not_active`、`membership_revoked`、`role_denied`、`node_out_of_scope`、`invite_unavailable`、`invite_expired`、`invite_consumed`、`node_key_conflict`、`node_revoked`、`last_owner_required`、`command_expired`、`stale_epoch`、`precondition_failed`、`command_id_conflict`、`unsupported_capability`、`invalid_state`、`approval_expired`、`approval_conflict`、`authorization_unavailable` 和 `slow_consumer`。瞬时授权同步失败返回可重试码且不写命令终态；原始异常只写不含秘密的本地诊断，不返回堆栈。

### D10 存储、并发与默认配置

SQLite 使用 WAL、`foreign_keys=ON`、`busy_timeout=5s`、`synchronous=FULL`，每个进程持有一个串行写连接和 WAL 读连接池。数据目录由文件锁保护，禁止两个控制面或两个 daemon 同时写同一目录。默认优先崩溃一致性而非极限写吞吐；个人与小团队事件量足够，后续可在基准测试后对非安全路径降级同步级别。

| 配置 | 默认值 | 可验证用途 |
|---|---|---|
| 邀请有效期 | 10 分钟 | 到期与确认拒绝，测试注入短值 |
| 离线授权快照有效期 | 72 小时 | 控制面不可达时撤销延迟上界 |
| 快照续签提前量 | 12 小时 | 无授权变化时递增 `directory_seq` 并延长有效期 |
| 签名读请求有效期 | 5 分钟 | 活动订阅到期关闭与重新签名续传 |
| 审批有效期 | 10 分钟 | 过期决定与执行前校验 |
| 事件保留 | 每流 10,000 条且 7 天 | 游标 reset 与空间回收 |
| 订阅在途上限/写超时 | 128 条 / 5 秒 | 慢消费者断开与恢复 |
| 审批执行恢复 | 不自动重试 | 中断显式化、无重复效果 |

所有时间依赖通过可注入 `Clock` 暴露；单元测试和 E2E 使用可控时钟，不依赖长睡眠。服务关闭先停止接收新请求，再完成或显式中断在途执行并关闭数据库。

### D11 状态机验证策略

状态机较小且由单写者串行提交。实现时对 `SessionIncarnation`、`ApprovalRequest`、邀请/成员和命令收件箱全部合法/非法迁移格子做表驱动穷举测试，并验证不变量：终态无出边、事件序号连续、同一命令至多一个效果、同一审批至多一个决定、已撤销身份不能重新活跃、已应用 `directory_seq`/`auth_version` 不倒退、始终至少一个 active owner。规范编码使用独立手工构造的黄金字节与固定密钥测试向量，覆盖每种类型、缺省字段、列表、错误 tag 和尾随字节，防止生产编码器自己验证自己。

还必须覆盖审查暴露的边界：命令在状态/epoch/授权/过期变化后的同 ID 重试仍返回原终态；无授权变化的快照续签递增 `directory_seq` 且保持 `auth_version`；`pruned_through_seq` 跨重启保留；签名读取与活动订阅在范围收窄或请求过期后关闭；审批摘要/规范动作被篡改时执行前拒绝。

崩溃与并发通过真实临时 SQLite 文件、编译后的子进程、真实 Unix socket 和强制终止验证，不使用 `:memory:` 代替。分布式租约和跨节点撤销竞态在后续 change 引入时再建立正式 TLC 模型；本 change 不把本地状态机测试冒充为分布式一致性证明。

## Migration Plan

这是绿地变更，无既有数据或协议迁移。两个数据库从带 `schema_version` 的嵌入式迁移起步。开发期损坏的数据目录可直接删除重建；发布后升级必须只追加版本化迁移，不得静默改写已存储的签名信封、事件或审计记录。

本 change 不归档、不改变主规格、不合并主分支，也不自动发布。

## Risks / Trade-offs

- **Space 权威密钥或全部 owner 密钥丢失即失去信任根/管理能力** → 最后 owner 约束只防误撤销；私钥与数据库分离保护并在文档中明确备份重要性，备份、恢复密钥和轮换属于后续明确设计，本 change 不提供虚假的云端恢复。
- **本机文件密钥库不能抵御同一 OS 用户被攻陷** → change 1 以 OS 用户和文件权限作为本机边界，端口保留接系统钥匙串的能力；不在产品中宣称能防宿主提权。
- **离线节点最多延迟 72 小时感知撤销** → 在线命令先同步目录，离线命令只在签名快照有效期内生效；期限可配置，客户端时间无效。更严格的撤销需要在线连接或更短期限。
- **假适配器只证明运行时编排，不证明真实外部副作用恰好一次** → change 1 只把事务账本用于纯函数假效果；change 3 必须为真实 Agent 工具调用定义外部幂等或结果查询，未确定结果不能自动重试。
- **单控制面实例与文件锁不提供高可用** → MVP 定位个人/小团队自托管；多实例需要 PostgreSQL 和独立锁/选举，明确超出当前范围。
- **目录快照随设备和节点数量线性增长** → 个人与小团队足够；大规模时再引入签名增量与分页，不在首版提前复杂化。
- **命令墓碑和事件保留会持续占用磁盘** → 保留保证安全重试和恢复；后续清理只能基于明确契约与安全窗口，MVP 不自动删除命令终态。
- **本地控制端点仍依赖本机文件系统权限** → 使用 `0600` 受限端点并拒绝默认 TCP 监听；同机恶意进程属于 OS 信任边界，需在后续桌面部署中结合系统沙箱/钥匙串加固。
