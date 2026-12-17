# Spec Delta

## ADDED Requirements

### Requirement: 按 Repository 解析 WorkspaceSpec

节点 daemon MUST 解析控制面声明的 `WorkspaceSpec` roots，并按 `repo_id` 分组；同一 Repository 的多个目录根 MUST 映射到同一个 worktree 与同一个 `WorktreeLease`，嵌套或重复目录前缀 MUST 归并且不重复创建 worktree；不同 Repository MUST 分别创建独立 worktree 与租约。用户主 checkout MUST NOT 作为受管写入目录。节点 MUST 把每个 root 的 `base_ref` 解析为不可变 `base_sha` 并冻结在解析结果中，`base_ref` 解析失败 MUST 返回 `invalid_base_ref` 且不创建 worktree 或租约。

#### Scenario: monorepo 多目录根共享 worktree

- **WHEN** 一个 `WorkspaceSpec` 包含同一 `repo_id` 的两个目录根 `packages/a` 与 `packages/b`
- **THEN** 节点只创建一个 worktree 与一个 `WorktreeLease`，两个目录根都指向该 worktree，嵌套/重复前缀不产生第二个 worktree

#### Scenario: 不同仓库分别隔离

- **WHEN** 一个 `WorkspaceSpec` 包含两个不同 `repo_id` 的目录根
- **THEN** 节点创建两个独立 worktree 与两个独立租约，一个仓库的写入与清理不影响另一个仓库的 worktree

#### Scenario: 无效基础引用

- **WHEN** root 的 `base_ref` 无法解析为不可变 commit
- **THEN** 节点返回 `invalid_base_ref`，不创建 worktree、不分配租约，已有 worktree 与会话状态不变

### Requirement: worktree 基于不可变 base_sha 与命名分支

节点 daemon MUST 在节点数据目录内创建托管 clone 与 worktree，worktree MUST 从冻结的 `base_sha` 创建命名分支 `lemonade/<space_short>/<repo_id>/<attempt_id>`。用户主 checkout 路径 MUST NOT 成为受管写入目标。Git 操作 MUST 按 `attempt_id` 与 `repo_id` 幂等，重复命令返回已解析结果而不是创建新 worktree。

#### Scenario: 从冻结 base_sha 创建命名分支

- **WHEN** 节点解析 `base_ref` 得到 `base_sha` 并首次创建某 Attempt 的 worktree
- **THEN** worktree 的 HEAD 等于该 `base_sha`，分支名按命名规则生成，路径位于节点数据目录内，用户主 checkout 的工作树与 HEAD 不变

#### Scenario: 重复解析幂等

- **WHEN** 客户端对同一 `attempt_id` 与 `repo_id` 重复提交 `workspace.resolve`
- **THEN** 节点返回既有 worktree 与租约绑定，不创建新 worktree、不重置分支、不产生新的创建事件

### Requirement: 路径安全边界

所有托管 clone 与 worktree 路径 MUST 位于 `--workspace-root` 配置目录内；节点 MUST 拒绝包含 `..`、符号链接逃逸、网络盘挂载点或指向用户主 checkout 的路径，MUST 拒绝含命令注入字符的分支段，并返回 `unsafe_workspace_path`。Git 子进程输出 MUST 有界，错误 MUST 只映射为稳定错误码，MUST NOT 返回原始 git stderr 或绝对路径给用户。

#### Scenario: 越界路径被拒绝

- **WHEN** `WorkspaceSpec` 声明的仓库路径指向 `--workspace-root` 之外、符号链接逃逸目标或用户主 checkout
- **THEN** 节点返回 `unsafe_workspace_path`，不创建目录、不执行 git worktree、不分配租约

#### Scenario: 错误不泄露路径或 stderr

- **WHEN** git 命令失败并返回含绝对路径或凭据提示的 stderr
- **THEN** 命令结果、事件与 RPC 错误只含稳定错误码与摘要，不含原始 stderr、绝对路径或密钥

### Requirement: 唯一写租约

`WorktreeLease` MUST 绑定 `worktree_id`、`repository_id`、`attempt_id`、`session_id`、`epoch`、`expires_at` 与状态。同一 worktree MUST NOT 同时存在两个状态为 active 的写租约；节点 MUST 用单写者事务与持久化唯一索引保证该不变量。子 Agent MUST 由父适配器管理并共享父 worktree 与父 lease epoch，MUST NOT 建立第二个竞争租约。租约冲突 MUST 返回 `lease_conflict` 且不改变 worktree、分支、租约或会话状态。

#### Scenario: 并发 Attempt 不共享写租约

- **WHEN** 两个 Attempt 对同一 worktree 并发提交 `workspace.lease.acquire`
- **THEN** 只有一个成功得到 active 租约，另一个返回 `lease_conflict`，没有第二个 active 租约，失败方不改变 worktree 或分支

#### Scenario: 子 Agent 共享父租约

- **WHEN** 父会话启动子 Agent 处理同一 worktree
- **THEN** 子 Agent 使用父 worktree 与父 lease epoch，不创建新的 `WorktreeLease`，不触发租约冲突

### Requirement: 租约续租、释放与 epoch 失效

`workspace.lease.renew` MUST 只延长 `expires_at` 且不改变 epoch，续租上限 24 小时；对非 active 租约 MUST 返回 `lease_not_active`。`workspace.lease.release` MUST 将租约置为 released 并递增 epoch，使所有旧 epoch 命令失效，但 MUST NOT 删除 worktree。命令携带的 lease epoch MUST 与活动租约一致，`session_id` MUST 等于租约绑定主 Session；过期、释放、撤销或 epoch 不匹配的命令 MUST 返回 `stale_lease` 或 `lease_not_active` 且无副作用。超过 `expires_at` 的活动租约 MUST 由单写者收敛为 expired 并递增 epoch，恢复过程 MUST NOT 自动把租约转给新 Session。

#### Scenario: 旧 epoch 命令被拒绝

- **WHEN** 租约释放后 epoch 递增，持有旧 epoch 的迟到命令到达节点
- **THEN** 节点返回 `stale_lease`，不执行 git 操作、不产生业务事件、不改变 worktree 或会话状态

#### Scenario: 续租不改变 epoch

- **WHEN** active 租约提交 `workspace.lease.renew` 且 `extend_ms` 在上限内
- **THEN** 节点只延长 `expires_at`，epoch 保持不变，写入 `lease.renewed` 事件

#### Scenario: 过期租约不被新 Session 接管

- **WHEN** daemon 重启发现活动租约已超过 `expires_at`
- **THEN** 节点把租约置为 expired 并递增 epoch，不把该租约转给任何新 Session；只有显式新的 `workspace.lease.acquire` 才能得到新租约

### Requirement: 检查点

`workspace.checkpoint` MUST 记录 `head_sha`、`tree_sha`、未跟踪文件清单与适配器事件游标；未跟踪文件清单上限 1000 条，超过上限 MUST 返回 `checkpoint_limit` 且不写入部分检查点。检查点 MUST 只记录节点可观察状态，MUST NOT 承诺自动 merge 或自动回滚外部服务与网络副作用；ignored 文件、外部服务与网络副作用不在完整回滚保证内。

#### Scenario: 检查点记录可观察状态

- **WHEN** active 租约提交 `workspace.checkpoint` 并提供适配器事件游标
- **THEN** 节点写入检查点，包含当时的 `head_sha`、`tree_sha`、未跟踪文件清单与事件游标，并产生 `checkpoint.recorded` 事件

#### Scenario: 未跟踪文件超限

- **WHEN** worktree 未跟踪文件超过 1000 条
- **THEN** 节点返回 `checkpoint_limit`，不写入检查点、不改变租约或 worktree

### Requirement: 崩溃幂等恢复

worktree 创建 MUST 按 `(attempt_id, repo_id)` 幂等。创建过程 MUST 先登记 `creating` 状态，再在 SQLite 写事务外执行 git 操作，最后提交 `ready`。崩溃后恢复 MUST 先检查已有路径、分支与 Git 记录，再补齐缺失部分；路径与记录一致 MUST 收敛到 ready 且不重建，路径存在但内容不一致 MUST 返回 `worktree_conflict` 并保持不可分配，路径不存在 MUST 重新创建。恢复过程 MUST NOT 把半创建 worktree 暴露给新 Session，MUST NOT 重放已完成的旧命令。

#### Scenario: 中途崩溃后补齐

- **WHEN** 创建 worktree 的 git 操作完成后、提交 ready 前 daemon 崩溃
- **THEN** 重启后节点检测到路径、分支与 Git 记录一致，补齐元数据并收敛到 ready，不创建新 worktree、不改变 base_sha，且不把该 worktree 分配给新 Session

#### Scenario: 路径存在但记录冲突

- **WHEN** 恢复时发现已有路径的 HEAD 或分支与登记记录不一致
- **THEN** 节点返回 `worktree_conflict`，保持该 worktree 不可分配，不清理目录、不创建新 worktree

### Requirement: 安全清理与脏工作区保留

`workspace.cleanup` MUST 只在关联租约已 released、expired 或 revoked 且 worktree 工作区 clean、无未合并提交时删除 worktree 与命名分支。存在未提交改动、未合并提交或任何脏状态时 MUST 返回 `dirty_workspace` 并保留目录与分支。daemon MUST NOT 自动 merge；交付 MUST 通过 PR 或人工评审完成。

#### Scenario: 干净 worktree 被清理

- **WHEN** 已释放租约的 worktree 工作区 clean 且无未合并提交，客户端提交 `workspace.cleanup`
- **THEN** 节点删除 worktree 与命名分支，写入 `worktree.cleaned` 事件，用户主 checkout 不变

#### Scenario: 脏工作区保留

- **WHEN** worktree 存在未提交改动或未合并提交
- **THEN** 节点返回 `dirty_workspace`，保留 worktree 与分支，写入 `worktree.preserved` 事件，不删除任何文件

#### Scenario: 主 checkout 始终干净

- **WHEN** 节点在任意 worktree 上创建、写入、检查点、恢复或清理
- **THEN** 用户主 checkout 的工作树与 HEAD 不被受管操作修改

### Requirement: 结构化事件与读授权

节点 MUST 为工作区操作写入结构化事件：`worktree.resolved`、`worktree.created`、`lease.acquired`、`lease.renewed`、`lease.released`、`checkpoint.recorded`、`worktree.cleaned`、`worktree.preserved`，沿用 change 1 的连续 seq、不可变与 outbox 语义。新增读请求 `workspace`、`worktree`、`lease`、`checkpoint` MUST 沿用签名读请求校验（签名、Space、角色、节点范围、撤销、有效期与快照有效性），viewer 可读；`target_id` 与查询字段不一致 MUST 返回 `invalid_read_request`，不存在 MUST 返回 `not_found`。事件与读响应 MUST NOT 在普通视图暴露 worktree、租约或检查点作为用户界面术语。

#### Scenario: 签名读请求

- **WHEN** 授权设备提交签名 `worktree` 读请求且 `target_id` 与查询字段一致
- **THEN** 节点返回该 worktree 的 base/head/tree SHA、分支、clean 状态与租约摘要；未授权、越权、撤销或不一致目标被拒绝

#### Scenario: 事件序号连续

- **WHEN** 创建、获取租约、检查点、释放与清理依次发生
- **THEN** 对应事件按连续 seq 持久化且可通过快照补齐，重复投递按 event_id 去重

### Requirement: 外部调用边界与错误映射

worktree 创建、检查点、清理与恢复中的 git 子进程调用 MUST NOT 在 SQLite 写事务内执行；节点 MUST 先在事务中登记意图与前置条件，释放事务后调用受控 git 命令，再提交状态与事件。新稳定错误码 MUST 包含 `lease_conflict`、`lease_not_active`、`stale_lease`、`unsafe_workspace_path`、`dirty_workspace`、`worktree_conflict`、`invalid_base_ref`、`checkpoint_limit`，并通过 `ErrorDetail{Code}` 映射；命令拒绝 MUST 写入 `rejected` 终态与 `command.rejected` 事件且不产生副作用。

#### Scenario: git 调用不在写事务内

- **WHEN** 节点执行 `git worktree add` 或清理操作
- **THEN** SQLite 写事务已释放，git 子进程以有界输出与超时运行，失败只产生稳定错误码与 rejected 事件，不留下半迁移状态

### Requirement: 范围边界与 UX

本 change MUST 只交付 worktree 隔离与写租约，MUST NOT 交付工单/Ticket、目标工单交付、SuperBot、桌面/移动 UI、SSH 节点首装或生产发布。`Ticket`、`WorkspaceSpec` 声明与 `Attempt` 仍由控制面拥有，节点 daemon 只消费解析结果。本 change 没有主界面：主流程用户步骤数 0、新增概念数 0、异常路径一键下一步 N/A；worktree、租约与检查点术语 MUST NOT 出现在普通主界面，只存在于协议、诊断与折叠信息中。

#### Scenario: 范围外操作不被实现

- **WHEN** 客户端尝试通过本 change 的命令创建 Ticket、推进 Attempt 状态、自动 merge 或触发交付
- **THEN** 节点返回 `unsupported_capability` 或既有拒绝码，不创建业务对象、不执行 merge、不改变工单状态

#### Scenario: 无界面 UX 验收

- **WHEN** 验收本 change
- **THEN** 记录 `0 用户步骤 / 0 新概念 / 无界面 / 异常路径一键下一步 N/A`，内部术语仅出现在协议、诊断或折叠信息中
