# core-protocol-and-edge-skeleton 实现与验证证据

- 日期：2026-12-17
- 分支：`feat/lemonade-mvp`（`main` 未改动）
- Change：`core-protocol-and-edge-skeleton`（C1 节点运行时、C4 本地 Space 身份）
- 规格集合摘要：`05dbc451564905585c086dc7ad28f25c9d6072595cff16b0d833a575ac3f3cf6`
- 自动评审批准：`openspec/approvals/core-protocol-and-edge-skeleton.tsv` 的 `auto_approve` 行（`mode=automated`、`human_approved=false`、verifier `aee5032509f5c9ff7`）
- 验证记录：同 TSV 的 `verify` 行（`operator=agent`，不是人工签名，不代写 `human_approve`）
- 证据目录：`docs/app/verification/core-protocol-and-edge-skeleton/verification/`

## 命令与结果

| 命令 | 结果 | 证据文件 |
|---|---|---|
| `GOPROXY=off go test -race -count=1 ./...` | 退出码 0；所有包 `ok` | `verification/go-test-race.txt` |
| `GOPROXY=off go vet ./...` | 退出码 0 | `verification/go-vet.txt` |
| `GOPROXY=off go build ./...` | 退出码 0 | `verification/go-build.txt` |
| `openspec validate core-protocol-and-edge-skeleton --strict` | `Change 'core-protocol-and-edge-skeleton' is valid`，退出码 0 | `verification/openspec-validate.txt` |
| `make proto` | `buf lint` + `buf generate` 退出码 0；生成树前后摘要一致（`79d1d708...`） | `verification/proto-repro.txt` |
| `go test -race -count=1 -v -run ^TestCoreHappyAndDenialFlows$ ./tests/e2e/...` | PASS（3.03s） | `verification/e2e-core.txt` |
| `go test -race -count=1 -v -run TestCoreRecoveryAndRevocation ./tests/e2e/...` | 4 个子测试全部 PASS（续签/离线降级、撤销/订阅、崩溃不重放、保留窗口 reset） | `verification/e2e-recovery.txt` |
| `go test -race -count=1 -v -run ^TestSecretsAndScopeBoundaries$ ./tests/e2e/...` | PASS（4.81s） | `verification/e2e-secrets.txt` |
| `python3 scripts/openspec_gate.py --repo .` | `lemonade openspec gate passed` | `verification/openspec-gate.txt` |

## 真实流程 E2E 覆盖

- `TestCoreHappyAndDenialFlows`：编译并启动真实 `lemonade-control`、`lemonade-daemon`、`lemonade` 二进制；零账号初始化 Space、邀请签发一次性令牌/幂等重试/认领/owner 确认/已消费拒绝、节点登记并校验签名目录快照、假适配器会话 `waiting_approval`、批准一次效果、拒绝零效果、重复 `command_id` 返回已存结果且不追加事件/效果、同 ID 不同载荷 `command_id_conflict`、viewer `role_denied`、范围收窄 `node_out_of_scope`、审计记录存在、控制面/节点数据库/WAL/日志无私钥或邀请令牌明文。
- `TestCoreRecoveryAndRevocation_*`：
  - 快照续签递增 `directory_seq`、保持 `auth_version`、延长 `valid_until`；控制面离线期间有效快照内命令继续、旧命令重试返回原结果；快照过期后新命令 `authorization_unavailable` 且不写收件箱；控制面恢复后节点续签并继续受理。
  - 活动订阅在设备撤销后关闭且不返回撤销后事件；撤销设备新命令 `membership_revoked`、旧命令重试返回原终态、过期读请求 `read_expired`、最后 owner 自撤销 `last_owner_required`。
  - `waiting_approval` 会话被 SIGKILL 后重启收敛到 `waiting_input` 且 epoch 递增、旧审批 `superseded`、旧 epoch 批准 `stale_epoch`、当前 epoch 旧审批 `approval_not_pending`、新 epoch 同 `tool_call_id` 新审批可批准一次；已接受延迟命令被 SIGKILL 后重启显示 `interrupted`，等待超过适配器延迟后仍无重放/无助手事件。
  - 节点保留策略清理后重启，游标早于 `pruned_through_seq` 的订阅收到 `reset=true` 与当前快照，随后事件从 `snapshot_seq+1` 连续续传。
- `TestSecretsAndScopeBoundaries`：哨兵 Ed25519/X25519 私钥与哨兵邀请令牌不出现在控制面/节点数据库、WAL、日志、错误与 CLI 输出；Unix socket `0600`、数据目录/密钥目录 `0700`、密钥文件 `0600`；`lsof` 无网络监听；二进制帮助与源码无 Provider/API Key/登录/TCP 入口。

## 本地冒烟与产物路径

按 `docs/app/run-local.md` 在干净目录 `/tmp/lemonade-change1-smoke` 执行并保留现场（真实输出见 `verification/smoke.txt`）：

- 二进制：`/tmp/lemonade-change1-smoke/bin/{lemonade,lemonade-control,lemonade-daemon}`
- 控制面数据库：`/tmp/lemonade-change1-smoke/control/control.db`
- 节点数据库：`/tmp/lemonade-change1-smoke/node/node.db`
- 日志：`/tmp/lemonade-change1-smoke/control.log`、`/tmp/lemonade-change1-smoke/node.log`
- 权限实测：`control.sock`/`node.sock` `srw-------`，`control`/`owner-keys`/`node/keys` `drwx------`，`dev_owner.ed25519.key` `-rw-------`
- 输出实测：`init` 返回 `space_id`、`authority_public_key`、`authority_fingerprint`；`node register` 返回同一权威公钥与递增 `auth_version=2`/`directory_seq=2`；`snapshot` 返回可验证签名快照元数据。

## UX 验收

本 change 无界面：主流程 `0 用户步骤 / 0 新概念 / 无界面 / 异常路径一键下一步 N/A`。用户无需登录、账号或模型密钥配置；操作仅通过本机 CLI 与 Unix socket 完成。

## 实现说明与残余风险

- 读请求现强制绑定 `TargetID`（会话/审批/快照/订阅为 `sessionID` 或 `streamID`，命令结果为 `commandID`），不匹配返回 `invalid_read_request`；伪造目标字段仍先因签名失败返回 `invalid_signature`。
- 直接读取与订阅 ticker/notify 做尽力目录刷新以感知撤销/范围变化；事件逐条发送前复用最近已验证快照做本地授权校验，避免快速订阅在事件突发时因目录网络同步被误判为慢消费者。目录刷新延迟最多约 50ms 或直到下一次命令/读取触发同步。
- 订阅每 50ms ticker 与每次命令/读取同步会带来额外本地 RPC 与锁竞争；这是单写者 MVP 的已知吞吐上限。
- `Node.mu` 串行化命令事务与事件发布；后续真实适配器与多节点负载需要评估性能。
- `Close` 取消在途异步命令但不立即改写为 `interrupted`，由下次 `Open` 的启动恢复完成该收敛。
- 假适配器仅用于本 change；真实 Agent 副作用幂等由后续适配器 change 处理。

## 自动批准边界

本文件、`verification/` 产物及 TSV `verify` 行是自动验证证据，不构成人工批准；未执行归档、主规格同步、合并主分支或生产发布。
