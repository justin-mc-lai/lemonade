# Tasks

## 1. 基础工程与协议契约

- [x] 1.1 建立 Go 模块、`cmd/lemonade-control`、`cmd/lemonade-daemon` 与 `internal/{domain,control,runtime,eventstore,command,approval,adapter,store,keystore,localapi,protocol}` 包边界；验证：`go test ./...` 与 `go vet ./...` 通过，依赖方向符合 design D1。
- [x] 1.2 添加版本化 Protobuf 消息与本地服务契约、固定版本的 generation/lint 配置和生成物；验证：`make proto` 可重复生成且无差异，`buf lint` 与 `go test ./internal/protocol/...` 通过。
- [x] 1.3 按 design D2 实现自定界规范编码、域分离 Ed25519 签名与校验、X25519 密钥生成、邀请令牌摘要和受限文件 `KeyStore`；验证：`go test -race ./internal/keystore/... ./internal/domain/...` 使用独立构造的固定字节/密钥黄金向量覆盖每种类型、可选缺省、列表、乱序/重复 tag、非法 UTF-8、超限长度、尾随字节、字段篡改与跨域复用，并断言密钥权限 `0700/0600`、不写数据库或日志。
- [x] 1.4 建立 SQLite WAL 打开/迁移/文件锁与单一写者事务封装，配置 `journal_mode=WAL`、`foreign_keys=ON`、`busy_timeout` 与 `synchronous=FULL`；验证：`go test -race ./internal/store/...` 使用临时真实文件证明 WAL、回滚、并发串行化和第二实例文件锁失败。

## 2. 本地 Space 身份与目录

- [x] 2.1 建立控制面数据库迁移、Space/设备/邀请/认领/节点/幂等/审计仓储与审计不可改删触发器；验证：`go test -race ./internal/control/...` 证明迁移可重入、未知迁移失败、状态与审计同事务、UPDATE/DELETE 审计被拒绝。
- [x] 2.2 实现 `InitializeSpace`：验证持有证明、原子创建唯一 Space 与 owner、无账号凭据、并发/重试幂等和未认证拒绝；验证：`go test -race ./internal/control/...` 覆盖首次、20 并发、同键重试和不同载荷冲突。
- [x] 2.3 实现设备密钥登记、邀请签发、单次认领、邀请撤销与所有者确认状态机，原始令牌仅首次返回而数据库只存摘要；验证：`go test -race ./internal/control/...` 覆盖过期、邀请撤销（owner 成功/非 owner 拒绝/重复撤销幂等/待确认认领失效）、非 owner、并发认领、同设备重试、签发幂等重试不再次返回令牌原值且原令牌仍可认领一次、20 并发重复确认只生效一次、确认原子递增版本和日志/错误/审计哨兵扫描。
- [x] 2.4 实现角色/节点范围默认拒绝、`UpdateDeviceAuthorization`、最后 active owner 保护、节点登记（节点自签名证明 + owner 签名授权）与防覆盖、设备撤销不可恢复及新身份再入约束；验证：`go test -race ./internal/control/...` 覆盖 viewer 控制拒绝、越界访问拒绝、范围变更原子递增版本与审计、20 并发重复撤销/降级两个 owner 仅一个成功且其余按确定性授权码拒绝、公钥冲突、重复撤销不递增版本、撤销身份无法复用、撤销设备同事务撤销其签发的未接受邀请并使待确认认领失效且保留已接受邀请历史、节点登记成功/重复登记幂等/非 owner 或无效节点证明拒绝/响应固定权威公钥与目录快照/`node_key_conflict`/`node_revoked`。
- [x] 2.5 实现 `auth_version` 与独立单调 `directory_seq`、持久签名 `DirectorySnapshot`，包含 `issued_at`/`valid_until`、角色范围和 revoked 状态，并仅向 active 节点签名读请求返回；验证：`go test -race ./internal/control/...` 覆盖有效验签、跨 Space、篡改、两个版本回放、同 `directory_seq` 同/异摘要、每次授权变更与快照同事务签发（确认/范围变更/撤销/节点登记撤销均可见新快照）、无授权变化续签、跨重启复用及未授权节点读取拒绝。
- [x] 2.6 将成功、授权拒绝、失败路径和目录快照签发统一写入原子审计并实现错误/日志白名单；验证：在测试注入哨兵私钥与邀请令牌，运行 `go test -race ./internal/control/...` 并扫描数据库、日志、错误和导出均无原值，断言授权变更与快照签发审计和权威状态同事务可见。

## 3. 节点事件日志、快照与 Outbox

- [x] 3.1 建立节点数据库迁移和 `node_meta`、会话、运行实例、事件、outbox、收件箱、审批、执行与假效果仓储；验证：`go test -race ./internal/runtime/... ./internal/eventstore/...` 证明迁移、外键、单写者与第二 daemon 文件锁拒绝。
- [x] 3.2 实现按流连续分配 `seq`、全局唯一 `event_id`、只追加事件、`secret` 引用约束和状态/事件/outbox 同事务；验证：`go test -race ./internal/eventstore/...` 覆盖并发追加连续、时间戳乱序仍按 `seq`、更新/删除拒绝、秘密正文不落盘和事务回滚。
- [x] 3.3 实现一致 `GetSnapshot`、`Subscribe(after_seq)`、按 `seq` 补齐、`event_id` 去重和低于持久 `pruned_through_seq` 时的 reset；验证：`go test -race ./internal/eventstore/...` 覆盖并发快照、断线补齐、重复投递、清理提交后重开同一 SQLite 文件仍返回 reset 与当前快照且不跳号。
- [x] 3.4 实现事件保留策略（默认同时超过每流 10,000 条与 7 天才可清理，配置可缩短）、有界订阅缓冲与写超时，并让背压只断开慢订阅；验证：`go test -race ./internal/eventstore/...` 用假时钟与阻塞写入者证明写者和其他订阅不受阻、保留阈值两侧事件按规则清理、慢客户端可按最后 `seq` 恢复。
- [x] 3.5 实现 outbox 至少一次投递、失败重试和事件快照读取；验证：`go test -race ./internal/eventstore/...` 证明重试保持相同 `event_id`/`seq`、消费者去重一次、崩溃后未确认行再次投递。

## 4. 运行实例、命令与审批

- [x] 4.1 实现 `Session`/`SessionIncarnation` 状态机、全部合法迁移、非法格拒绝、终态不可恢复、进入/离开暂停与本机接管的 epoch 递增；验证：`go test -race ./internal/runtime/...` 穷举迁移矩阵并证明旧 epoch 命令拒绝、`paused -> running` 保留同一 `incarnation_id` 且 epoch 递增、恢复已退出上下文创建新 `incarnation_id`。
- [x] 4.2 实现签名命令校验、在命令受理前同步目录快照、可信时钟判定、角色/节点范围/撤销版本与前置条件校验；验证：`go test -race ./internal/runtime/...` 覆盖签名篡改、跨 Space/目标/用途、越权、撤销、过期、错 epoch/状态/序号和离线快照过期。
- [x] 4.3 实现“验签后先查收件箱”的持久命令幂等：同 ID 同签名/载荷直接返回已存结果，不重新评估当前授权/有效期/前置条件；同 ID 异签名/载荷冲突，拒绝终态保留且并发至多一次效果；验证：`go test -race ./internal/runtime/...` 以 20 并发同命令只产生一次效果/事件，并覆盖完成后暂停/撤销/过期及拒绝后条件变化仍返回原终态，瞬时目录不可用不固化终态。
- [x] 4.4 实现启动恢复顺序、在途命令转 `interrupted`、审批执行不自动重放和结果查询；验证：`go test -race ./internal/runtime/...` 启动子进程在提交前/提交后用真实临时 SQLite 强制终止，重启后确认无重复效果且新命令才可继续；并断言重启恢复时处于 `waiting_approval` 的会话收敛到 `waiting_input`、`control_epoch` 递增，新 epoch 下同一 `tool_call_id` 可创建新审批请求而旧批准不可执行。
- [x] 4.5 实现最小命令目录 `session.start/send_prompt/pause/resume/stop`、`approval.resolve`、能力声明及非法状态/不支持能力拒绝；验证：`go test -race ./internal/runtime/...` 覆盖每个命令的成功与非法状态路径、未知命令和不支持能力原因码。
- [x] 4.6 实现 `ApprovalRequest` 绑定 `tool_call_id`、`action_kind`、`action_summary`、`canonical_action`、`input_hash`、允许决定集合、过期与取消/取代状态机；验证：`go test -race ./internal/approval/...` 穷举合法和非法迁移、假时钟过期、重复决定幂等、相反决定拒绝、重复 `tool_call_id` 相同内容返回原请求且内容变化以 `approval_conflict` 拒绝，并证明执行前摘要或规范动作字节篡改使执行记为 `skipped/approval_input_changed` 且不执行。
- [x] 4.7 实现审批决定与工具执行分离、执行前重算摘要与规范动作哈希、迁移结果记录和单次效果账本；验证：`go test -race ./internal/approval/...` 覆盖有效一次执行、规范动作或摘要/哈希/epoch/状态/有效期不匹配时无 `tool.started` 与效果、执行记为 `skipped` 且原因码确定、重复决定不再次执行；并断言 `skipped` 时仅 `waiting_approval` 会话迁移到 `waiting_input`，`paused` 与 `exited`/`failed` 会话保持原状态。
- [x] 4.8 实现签名读请求与节点范围授权，覆盖快照、会话、审批、命令结果查询和活动订阅的续校验；验证：`go test -race ./internal/runtime/... ./internal/localapi/...` 覆盖授权读取成功、待确认/撤销/越界/篡改/跨 Space 拒绝且无数据、范围收窄或读请求过期后关闭订阅并可从最后序号续传。

## 5. 假适配器与运行闭环

- [x] 5.1 定义适配器端口、能力元数据和假适配器纯内存实现，确保适配器无数据库/事件写入句柄；验证：`go test -race ./internal/adapter/...` 证明包依赖边界、确定性工具请求、能力声明和重复工具调用返回稳定结果。
- [x] 5.2 接通 `send_prompt -> waiting_approval -> approval.requested`、批准/拒绝/过期及工具事件；验证：`go test -race ./internal/adapter/... ./internal/runtime/...` 证明批准前效果为零，批准后效果一次并产生 `approval.resolved`、`tool.started`、`tool.completed`，拒绝/过期效果仍为零。
- [x] 5.3 验证假适配器重复工具请求、重复审批命令和运行中重启边界；验证：`go test -race ./internal/adapter/...` 断言每项唯一键下效果计数为 1，中断执行效果计数为 0 且产出明确中断结果。

## 6. 本地服务与可启动二进制

- [x] 6.1 实现控制面本地受限端点与 ConnectRPC 服务、签名管理/读取请求和结构化错误码；验证：通过真实 `0600` Unix socket（Windows 命名管道适配）运行集成测试，断言无 TCP 监听、未认证创建被拒绝、目录快照仅向 active 节点签名读请求返回、最后 owner 保护生效、错误不含堆栈或秘密。
- [x] 6.2 实现节点本地服务 `SubmitCommand`、`GetCommandResult`、`GetSnapshot`、`SubscribeEvents`、会话/审批读取，以及目录同步、续签与变更通知；验证：双进程集成测试跨真实 socket 验证在线新命令前刷新授权、撤销关闭活动流、离线快照有效期内降级及过期 fail-closed、到期前续签递增 `directory_seq` 且延长不可达宽限、订阅在读请求过期后关闭并可续传。
- [x] 6.3 实现可启动的 `lemonade-control` 与 `lemonade-daemon`、数据目录权限、信号关闭、启动恢复和脱敏结构日志；验证：`go build ./cmd/...` 后测试启动两个二进制、检查权限与文件锁、优雅关闭重启，并在日志中扫描哨兵秘密无命中。
- [x] 6.4 添加本地运行与安全边界说明，明确 change 1 无 UI、无网络/中继/真实 Agent/Provider 配置；验证：按说明中的命令从干净临时目录启动两个二进制并执行基本查询成功。

## 7. 端到端验收

- [x] 7.1 增加编译后双二进制端到端测试：初始化 Space、邀请签发/认领/owner 确认、节点登记、假会话提示词、审批、拒绝、重复命令和事件续传；验证：`go test -race ./tests/e2e/... -run TestCoreHappyAndDenialFlows` 通过且数据库/审计/效果账本一致。
- [x] 7.2 增加降级与崩溃端到端测试：设备撤销在线拒绝与离线重连收敛、无授权变化快照续签、最后 owner 保护、签名读取拒绝与订阅过期关闭、慢消费/保留窗口跨重启 reset、命令与执行中断、守护进程强制终止重启不重放、条件变化后的幂等重试；验证：`go test -race ./tests/e2e/... -run TestCoreRecoveryAndRevocation` 通过且重启后效果计数未增加。
- [x] 7.3 增加秘密与范围守卫测试，扫描测试数据库、审计、日志、错误与导出，并断言构建产物不含 Provider/API Key 配置入口、登录接口或公网监听；验证：`go test -race ./tests/e2e/... -run TestSecretsAndScopeBoundaries` 通过。
- [x] 7.4 运行全量验证 `go test -race ./...`、`go vet ./...`、`go build ./...` 和 `openspec validate core-protocol-and-edge-skeleton --strict`；验证：四条命令退出码均为 0，把真实命令、输出、数据库/日志路径及 UX 的 `0 用户步骤 / 0 新概念 / 无界面 / 异常路径一键下一步 N/A` 说明写入 change 目录外的验证证据文件。

## Workflow follow-up

- 实现完成并验证后，只追加真实验证证据，不代写 `human_approve`；应用级状态回写以负责人实际批准和交付审查结果为准。
- 归档、主规格同步、合并主分支和生产发布不在本 change 自动执行范围内。
