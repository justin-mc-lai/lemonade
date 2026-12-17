# Tasks

## 1. 规格与对齐

- [x] 1.1 完成 proposal/design/spec 与 `docs/app/verification/worktree-isolation/prd-traceability.md` 全文一致性自检，确认范围只含 worktree 隔离与写租约
- [x] 1.2 `openspec validate worktree-isolation --strict` 通过，`python3 scripts/openspec_gate.py --repo .` 在无 roadmap 状态变更前提下检查并记录结果
- [x] 1.3 独立 verifier 终审（仅 blocker/major 阻断）后按项目流程记录评审结论与契约 hash，不伪造人工批准

## 2. 领域类型与依赖准备

- [x] 2.1 在 `internal/domain` 定义 `WorkspaceSpec`、`WorkspaceRoot`、`ResolvedWorkspace`、`Worktree`、`WorktreeLease`、`WorkspaceCheckpoint` 与状态常量，新增 `workspace.resolve`/`lease.acquire`/`lease.renew`/`lease.release`/`checkpoint`/`cleanup` 命令类型与 `workspace`/`worktree`/`lease`/`checkpoint` 读请求类型，完成二进制载荷编解码与固定 tag
- [x] 2.2 新增稳定错误码 `lease_conflict`、`lease_not_active`、`stale_lease`、`unsafe_workspace_path`、`dirty_workspace`、`worktree_conflict`、`invalid_base_ref`、`checkpoint_limit`，`localapi` 按既有 `ErrorDetail{Code}` 映射且不泄露路径或原始 git stderr
- [x] 2.3 领域单元测试：载荷往返、tag 顺序、非法字段、状态常量与错误码；验证 `go test -race -count=1 ./internal/domain/...`

## 3. 工作区编排（adapter-independent）

- [x] 3.1 新增 `internal/workspace`，实现 `WorkspaceManager` 端口：`Resolve`、`AcquireLease`、`RenewLease`、`ReleaseLease`、`Checkpoint`、`Cleanup`、`Recover`；不导入 runtime/control/adapter/localapi
- [x] 3.2 实现 `WorkspaceSpec` 解析：按 `repo_id` 分组，同仓多目录根共享 worktree 与 lease，嵌套目录根归并，不同仓库分别创建；`base_ref` 解析为不可变 `base_sha` 并冻结
- [x] 3.3 实现路径安全校验：`--workspace-root` 边界、拒绝 `..`、符号链接逃逸、网络盘、用户主 checkout 路径与命令注入字符；命名分支白名单
- [x] 3.4 实现 worktree 创建、检查点记录（head/tree/未跟踪清单/事件游标）、清理（仅 merged/abandoned 且 clean）与脏工作区保留
- [x] 3.5 实现崩溃恢复：按 `(attempt_id,repo_id)` 扫描 creating 记录，校验路径/分支/git 记录后补齐或报 `worktree_conflict`，不向新 session 泄露半创建 worktree
- [x] 3.6 `internal/workspace` 测试使用真实临时 git 仓库覆盖分组、创建、检查点、清理、脏工作区、路径逃逸、并发冲突与中途崩溃幂等恢复；验证 `go test -race -count=1 ./internal/workspace/...`

## 4. 运行时与持久化

- [x] 4.1 节点数据库迁移 v3：新增 worktrees、leases、checkpoints 表与唯一索引，旧库幂等升级，change 1–3 数据保持兼容
- [x] 4.2 `internal/runtime` 接入新命令：签名、角色/节点范围、幂等键、前置条件、稳定拒绝码与事件；工作区操作在 SQLite 写事务外执行 git，提交阶段只更新本地状态
- [x] 4.3 实现唯一写租约：单写者事务加数据库唯一索引保证同 worktree 至多一个 active lease；命令按 lease epoch/session_id 校验，过期、释放、撤销与迟到命令拒绝
- [x] 4.4 实现租约续租、释放、检查点、清理与事件写入；子 Agent 共享父 worktree 与 lease epoch，不创建竞争租约
- [x] 4.5 实现 daemon 重启恢复：未完成 worktree 收敛、过期 lease 失效且 epoch 递增、不把旧租约转给新 session；沿用 change 1 不重放旧命令语义
- [x] 4.6 `internal/runtime` 测试覆盖租约唯一性、并发 acquire 冲突、epoch 失效、恢复、事件与迁移；验证 `go test -race -count=1 ./internal/runtime/...`

## 5. 协议、客户端与 daemon

- [x] 5.1 更新 proto 契约并重新生成：新增 `workspace.resolve`/`workspace.lease.acquire`/`workspace.lease.renew`/`workspace.lease.release`/`workspace.checkpoint`/`workspace.cleanup` 命令结果与 `workspace`/`worktree`/`lease`/`checkpoint` 读 RPC 及固定字段号消息
- [x] 5.2 `internal/localapi` 接入 RPC 与签名读授权，复用 Space/角色/节点范围/撤销/有效期校验；`target_id` 与查询字段一致性校验
- [x] 5.3 `internal/client` 增加对应 SDK 方法与可观察的工作区/租约/检查点只读视图，不改变既有 RPC 行为
- [x] 5.4 `cmd/lemonade-daemon` 增加 `--workspace-root` 与 git 可执行装配，默认隔离于节点数据目录，缺失 git/不安全路径按稳定错误启动失败或拒绝
- [x] 5.5 协议、localapi、client 与 daemon 测试：签名读授权、错误码映射、字段一致性、装配默认值；验证 `go test -race -count=1 ./internal/localapi/... ./internal/client/... ./cmd/...`

## 6. 端到端与验证收口

- [x] 6.1 真实 git 仓库 E2E：同一 monorepo 多个目录根共享一个 worktree 与 lease，不同仓库分别创建；并发 Attempt 不共用写租约
- [x] 6.2 真实 git 仓库 E2E：主 checkout 保持干净；创建中途崩溃后幂等恢复且不泄漏 worktree 给新 session；脏工作区保留不清理
- [x] 6.3 E2E 验证检查点记录、lease epoch 迟到命令拒绝、签名读授权、UI 术语边界记录（本 change 无 UI，内部术语仅在协议/诊断）
- [x] 6.4 全量验证：`GOPROXY=off go test -race -count=1 ./...`、`go vet ./...`、`go build ./...`、`openspec validate worktree-isolation --strict`、`python3 scripts/openspec_gate.py --repo .`，保存真实命令与输出
- [x] 6.5 保存验证证据到 `docs/app/verification/worktree-isolation/`，更新 `verification.md` 与对齐矩阵；按真实验结果更新 roadmap 状态，本规格阶段不修改 roadmap
- [x] 6.6 单独提交到 `feat/lemonade-mvp`，不归档、不合并 main、不做生产发布

## Workflow follow-up

- 实现完成并验证后只追加真实验证证据，不代写 `human_approve`；状态回写以独立 verifier 评审与真实验证结果为准。
- 归档、主规格同步、合并主分支和生产发布不在本 change 自动执行范围内。
