# Proposal

## Why

change 1 已把节点会话、事件、幂等命令与审批固定在单写者状态机里，change 2–3 已补齐加密远程路径与真实 Agent 适配。但受管 Attempt 仍没有隔离工作区：多个目录根、多个并发尝试与 Agent 写入会落到用户主 checkout，既有规则无法防止共享写租约、脏工作区被清理或创建中途崩溃后泄漏 worktree。change 4 必须按 PRD `WorkspaceSpec` 与架构 §6 落实节点 daemon 拥有的 worktree、唯一写租约、检查点和幂等清理，让后续工单交付和桌面界面有稳定、安全的工作区基础。

## What Changes

- 新增 `internal/workspace`：纯解析与编排层，解析 `WorkspaceSpec` 的 roots，按 `repo_id` 分组；同一 Repository 的多个目录根映射到同一个 worktree 与同一 `WorktreeLease`，不同 Repository 分别创建独立 worktree 与租约。嵌套目录根共享映射，不重复创建。用户主 checkout 不作为受管写入目录。
- worktree 基于不可变 `base_sha`（ref/commit 在节点上解析后固定）与命名分支创建；托管 clone 与 worktree 必须位于节点数据目录内且路径经过安全校验。网络盘仓库、越界路径、符号链接逃逸与主 checkout 路径拒绝作为托管写目标。
- 新增 `WorktreeLease` 状态机与持久化：`worktree_id`、`repository_id`、`attempt_id`、`session_id`、`epoch`、`expires_at`、状态与检查点游标；同一 worktree 至多一个活动写租约。结算通过带 lease epoch 的签名命令校验，暂停、过期或 epoch 不匹配的迟到命令被拒绝。子 Agent 由父适配器管理并共享父 worktree，不建立竞争租约。
- 新增显式签名命令 `workspace.resolve`、`workspace.lease.acquire`、`workspace.lease.renew`、`workspace.lease.release`、`workspace.checkpoint`、`workspace.cleanup`，沿用 change 1 的签名、幂等键、前置条件、角色/节点范围与稳定拒绝码；新增读请求 `workspace`、`worktree`、`lease`、`checkpoint`，沿用签名读授权。
- 新增检查点：记录 `head_sha`、`tree_sha`、未跟踪文件清单与适配器事件游标；ignored 文件、外部服务与网络副作用不在完整回滚保证内。检查点只记录节点可观察状态，不承诺自动合并或自动回滚远端效果。
- 创建流程按 `attempt_id` 幂等：崩溃后先检查已有路径、分支与 Git 记录，再补齐缺失部分，不重建已完成 worktree，不把中途产物暴露给新 session。租约未结算且未过期不重新分配；过期租约按收敛规则失效且旧 epoch 继续被拒绝。
- 清理只删除已 merged/abandoned 且工作区 clean 的 worktree；存在未提交改动、未合并提交或脏工作区时保留目录、返回稳定拒绝，不清理。daemon 不自动 merge；交付通过 PR 或人工评审完成。
- 不实现工单/Ticket、SuperBot、Attempt 生命周期编排、桌面/移动 UI、SSH 首装、目标工单交付、生产发布；`Ticket`、`WorkspaceSpec`、`Attempt` 的声明仍由控制面拥有，本 change 只消费解析结果。

## Capabilities

### New Capabilities

- `worktree-isolation`: 节点 daemon 拥有的工作区解析、按 Repository 隔离 worktree、唯一写租约、检查点、崩溃幂等恢复、路径安全与干净工作区清理。

### Modified Capabilities

- 无。`node-runtime` 的签名命令、幂等、epoch、事件、审批与重启恢复语义保持兼容；新增命令与读请求复用 change 1 授权与 change 2 传输。

## Impact

- 新增 `internal/workspace`、`internal/workspace/schema.go` 与节点数据目录下受管 worktree 布局；修改 `internal/runtime`（命令分发、租约校验、检查点事件与恢复）、`internal/domain`（命令/读请求类型、载荷与稳定错误码）、`internal/localapi`、`internal/client`、`cmd/lemonade-daemon`（workspace 数据目录与 git 可执行装配）。
- 节点数据库新增迁移：worktree、lease、checkpoint 表；旧库升级幂等，change 1–3 的会话、事件、审批与适配器行为不变。
- 工作区真相仍在控制面的 `WorkspaceSpec` 与控制面拥有的 `Attempt` 声明；节点 daemon 只保存自己解析出的路径、Git 状态、租约与检查点，不拥有工单状态。
- 本 change 没有主界面：主流程 `0 用户步骤 / 0 新概念 / 无界面 / 异常路径一键下一步 N/A`；worktree、租约与检查点术语只存在于协议、诊断与折叠信息中，后续桌面/移动界面不直接暴露。
