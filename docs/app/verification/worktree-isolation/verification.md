# worktree-isolation 实现验证

- 日期：2026-12-17
- 结论：PASS
- 规格哈希：`e52c76ab496290d6b87df95f6e365916edc7b3530c2d4c6ddfcc5e00dccb52cf`
- 自动批准：`mode=automated`、`human_approved=false`、`verifier:28f2c8e2d4c14d3b`

## 真实验证命令

```text
GOPROXY=off go test -race -count=1 ./...
exit=0

go vet ./...
exit=0

go build ./...
exit=0

go test -run TestWorkspace -count=1 ./tests/e2e/...
exit=0
9 tests PASS

openspec validate worktree-isolation --strict
Change 'worktree-isolation' is valid
exit=0

python3 scripts/openspec_gate.py --repo .
lemonade openspec gate passed
exit=0
```

## 覆盖范围

- `internal/domain`：WorkspaceSpec、Worktree、Lease、Checkpoint 固定 tag 编解码，命令类型、读请求类型和 8 个稳定错误码。
- `internal/workspace`：真实临时 git 仓库上的按 repo 分组、嵌套路径归并、base_sha 冻结、唯一租约、检查点、脏工作区保留、路径安全、崩溃恢复。
- `internal/runtime`：迁移 v3、双阶段命令提交、SQLite 写事务外执行 git、租约 epoch、过期恢复、结构化事件、签名读。
- proto/localapi/client/daemon：仅新增四个签名读 RPC，六个命令复用 change 1 的通用 `SubmitCommand` envelope；daemon 增加 `--workspace-root`、`--git-bin`、`--repo-source`、`--user-checkout` 和可选 JSON 配置。
- `tests/e2e/workspace_test.go`：真实 daemon 与真实 git 的 9 个测试，覆盖 monorepo 多根共享、跨仓隔离、主 checkout 不变、并发租约冲突、续租/释放/迟到命令、检查点和读授权、脏工作区保留、崩溃恢复、秘密与路径不泄露、UI 术语边界。

## 诚实限制

- E2E 的并发租约冲突按顺序提交两个 Attempt，证明唯一性与败者错误码，不证明同一瞬间的线级竞态。
- E2E 的创建中途恢复在 daemon 停止时强制写入 `creating` 状态，证明重启收敛与不分配，不证明真实 kill 发生在 `git worktree add` 子进程内部。

证据文件：`verification/race.log`、`verification/e2e.log`、`verification/quality.log`、`verification/openspec-validate.log`、`verification/gate.log`。
