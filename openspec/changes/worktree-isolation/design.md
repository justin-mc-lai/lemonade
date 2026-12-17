# Design

## 边界与所有权

- `internal/domain` 定义 `WorkspaceSpec`、`WorkspaceRoot`、`ResolvedWorkspace`、`Worktree`、`WorktreeLease`、`WorkspaceCheckpoint` 与命令/读请求类型、载荷编解码和稳定错误码，不依赖 Git、SQLite、runtime、localapi 或文件系统。
- `internal/workspace` 是 Git 与文件路径的唯一编排层：解析 `base_sha`、映射目录根、执行 `git worktree add`、检查点、清理与崩溃恢复。它只依赖标准库、`internal/domain` 与受控的 `git` 命令，不导入 runtime、approval、eventstore、control、localapi 或 adapter。
- `internal/runtime` 拥有单写者状态机、命令收件箱、事件与租约状态；它调用 `internal/workspace` 的纯函数或接口，不直接执行 `git` 命令，也不把用户主 checkout 当作受管写入路径。
- 控制面继续拥有 `Ticket`、`WorkspaceSpec` 声明、`Attempt` 与交付状态。节点 daemon 只保存解析结果、路径、Git 状态、租约与检查点，不写控制面业务表。
- `internal/localapi` 只做 protobuf 转换；`cmd/lemonade-daemon` 只做参数解析与装配。

## 领域类型与状态机

`WorkspaceSpec` 声明字段固定为 `spec_id`、`ticket_id`、`roots[]`；每个 root 含 `repo_id`、`path_prefix`、`base_ref`、`role`、`purpose`。节点把 `base_ref` 解析为不可变 `base_sha` 后冻结在该 Attempt 的解析结果中。

`ResolvedWorkspace` 按 `repo_id` 分组：

- 同一 `repo_id` 的多个 `path_prefix` 共享一个 `Worktree`，嵌套/重复前缀归并，不重复创建。
- 不同 `repo_id` 分别创建 worktree 与租约。
- 每个 worktree 绑定 `worktree_id`、`repository_id`、`base_sha`、命名分支 `lemonade/<space_short>/<repo_id>/<attempt_id>`、节点数据目录内的绝对路径与清理状态。

`WorktreeLease` 字段固定：`lease_id`、`worktree_id`、`repository_id`、`attempt_id`、`session_id`、`epoch`、`state`、`expires_at`、`checkpoint_seq`。状态仅 `active`、`released`、`expired`、`revoked`。同一 `worktree_id` 至多一个 `state=active` 租约，唯一性由单写者事务和数据库部分唯一索引共同保证。子 Agent 由父适配器管理并继承父 worktree 与父 lease epoch，不创建新租约。

命令携带的 `lease_epoch` 必须与活动租约一致；`session_id` 必须等于租约绑定主 Session。epoch 增加、租约释放、过期或撤销后，迟到命令返回 `stale_lease` 或 `lease_not_active` 且无副作用。

## 命令契约

所有新命令沿用 change 1 的 `CommandEnvelope`：签名、幂等键 `command_id`、目标、前置条件、载荷哈希、有效期与角色校验。命令结果 JSON 增加 `worktree_id`、`lease_id`、`lease_epoch` 字段。命令结果不返回任何密钥或原始 git stderr。

| 类型 | 字符串 | 目标 | 载荷字段（tag） | 前置条件 |
|---|---|---|---|---|
| Resolve | `workspace.resolve` | node_id | 1 `spec`、2 `attempt_id`（控制面声明由命令载荷携带，节点不读取控制面） | `epoch=0`、`state=""`、`expected_seq=0` |
| Acquire | `workspace.lease.acquire` | node_id + session_id | 1 `spec_id`、2 `attempt_id`、3 `repo_id`、4 `session_id` | `epoch=0`，活动租约必须不存在 |
| Renew | `workspace.lease.renew` | node_id + session_id | 1 `lease_id`、2 `expected_epoch`、3 `extend_ms` | `expected_epoch` 等于租约 epoch |
| Release | `workspace.lease.release` | node_id + session_id | 1 `lease_id`、2 `expected_epoch`、3 `reason`（`merged`/`abandoned`/`failed`） | 同上且租约 active |
| Checkpoint | `workspace.checkpoint` | node_id + session_id | 1 `lease_id`、2 `expected_epoch`、3 `event_cursor` | 同上且租约 active |
| Cleanup | `workspace.cleanup` | node_id | 1 `repo_id`、2 `worktree_id`、3 `lease_id`、4 `expected_epoch` | 租约已 released/expired/revoked 且 worktree clean |

- `workspace.resolve` 只解析与登记 worktree，不取得写租约；按 `attempt_id` 幂等，同 attempt 重复解析返回已解析结果。
- `workspace.lease.acquire` 在同一 `worktree_id` 上至多一个 active 租约；冲突返回 `lease_conflict`。并发提交以单写者顺序裁决，失败方不改变 worktree、租约或分支。
- `workspace.lease.renew` 只延长 `expires_at`，不改变 epoch；续租上限 24 小时，过期或已释放返回 `lease_not_active`。
- `workspace.lease.release` 把租约置为 released 并递增 epoch，使所有旧 epoch 命令立即失效；不删除 worktree。
- `workspace.checkpoint` 记录 `head_sha`、`tree_sha`、未跟踪文件清单和适配器事件游标；未跟踪文件清单上限 1000 条，超出返回 `checkpoint_limit`。
- `workspace.cleanup` 仅在状态允许且 `git status --porcelain` 为空、无未合并提交时删除 worktree 与命名分支；脏工作区返回 `dirty_workspace` 并保留目录。

## 事件读模型与授权

新增事件 kind：`worktree.resolved`、`worktree.created`、`lease.acquired`、`lease.renewed`、`lease.released`、`checkpoint.recorded`、`worktree.cleaned`、`worktree.preserved`。事件载荷只含 ID、repo_id、attempt_id、base/head/tree SHA、clean 标志、reason 与稳定错误码，不含路径以外的密钥或用户主 checkout 内容。事件沿用 change 1 的连续 `seq`、不可变与 outbox 语义。

新增读请求类型与签名读 RPC：

- `workspace`：`target_id="<spec_id>"`，返回 `ResolvedWorkspace` 摘要与 worktree 列表。
- `worktree`：`target_id="<worktree_id>"`，返回 base/head/tree SHA、分支、clean 状态、租约 ID 与状态。
- `lease`：`target_id="<lease_id>"`，返回绑定关系、epoch 与过期时间。
- `checkpoint`：`target_id="<worktree_id>"`，返回最近检查点列表。

读请求复用 `ReadRequest` 的签名、Space、角色、节点范围、撤销、有效期与快照有效性校验；viewer 可读。`target_id` 与查询字段不一致返回 `invalid_read_request`；不存在返回 `not_found`。

## 路径安全与崩溃恢复

- daemon 配置新增 `--workspace-root`，默认位于节点数据目录 `data/workspaces/<node_id>`。所有托管 clone 与 worktree 的绝对路径 MUST 在 `--workspace-root` 内；仓库路径、符号链接、`..`、网络盘挂载点与目标为用户主 checkout 的路径一律拒绝，返回 `unsafe_workspace_path`。
- `base_ref` 通过受控 `git rev-parse <ref>^{commit}` 解析为 40 位十六进制 `base_sha`；解析失败返回 `invalid_base_ref`。命名分支只使用经过白名单校验的 `space_short`、`repo_id`、`attempt_id`，拒绝命令注入字符。
- 创建按 `(attempt_id, repo_id)` 幂等：事务先写 `worktree.status=creating` 与解析结果，再在事务外执行 git 操作，最后事务提交 `ready`。崩溃后恢复扫描 `creating` 记录：路径存在且 Git 记录一致则补齐元数据并转 `ready`；路径存在但内容不一致返回 `worktree_conflict` 并保持不可分配；路径不存在则重新执行创建。恢复过程不把半创建 worktree 分配给新 session。
- 活动租约超过 `expires_at` 时由单写者收敛为 expired 并递增 epoch；恢复不自动把租约转给新 session。只有显式新 `workspace.lease.acquire` 且旧租约非 active 时才能取得新租约。
- 节点数据库迁移 v3：`worktrees`、`leases`、`checkpoints` 表与 `worktrees(attempt_id,repo_id)`、`leases(worktree_id) WHERE state='active'` 唯一索引；旧库升级幂等。

## 安全与验证

- 新稳定错误码：`lease_conflict`、`lease_not_active`、`stale_lease`、`unsafe_workspace_path`、`dirty_workspace`、`worktree_conflict`、`invalid_base_ref`、`checkpoint_limit`。命令拒绝按 change 1 写入 rejected 终态与 `command.rejected` 事件；读返回按 change 2 `ErrorDetail{Code}` 映射，不暴露原始 git stderr 或绝对路径给用户。
- Git 操作有界：子进程输出上限 4 MiB，超时 30 秒，参数不使用 shell；返回错误只映射到稳定码。
- 验证分层：`internal/domain` 覆盖载荷编解码；`internal/workspace` 用真实临时 git 仓库测试解析、分组、创建、检查点、恢复、清理与路径安全；`internal/runtime` 测试租约唯一性、epoch、事件与恢复；`tests/e2e` 用真实 `lemonade-daemon` 与真实 git 仓库完成 monorepo 多根共享、跨仓隔离、并发租约冲突、崩溃恢复、脏工作区保留与签名读授权。
- 本 change 无界面；主流程步骤数 0、新概念 0、异常下一步 N/A。worktree、租约、检查点术语只出现在协议、诊断和折叠信息中。

## 取舍

- 不实现自动 merge 或自动回滚：检查点只记录可观察状态，交付由 PR 或人工评审完成。
- 不引入跨机分布式锁：每个 daemon 使用本机单写者与本地进程锁，不同机器各自 clone。
- 不清理脏工作区：未提交或未合并改动一律保留并提示，宁可保留磁盘目录也不丢失用户工作。
- 不创建 Ticket/Attempt 生命周期：change 4 只消费声明并落实节点侧工作区，工单、SuperBot 与交付留给后续 change。
