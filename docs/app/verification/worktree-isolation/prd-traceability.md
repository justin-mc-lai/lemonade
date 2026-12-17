# worktree-isolation PRD 对齐矩阵

- 日期：2026-12-17
- Change：`worktree-isolation`（C3 Worktree 隔离与写租约）
- 真源：`lemonade.md` v1.5 §5.2、§5.3、§5.4、§5.5、§6；`docs/app/architecture.md` §2.1、§3、§6（约 78–122、220–235、270–290 行）；`docs/app/prd-review.md` P0/P1 worktree 条目；`docs/app/prd-audit.md` §3 WorkspaceSpec 执行规则；`docs/app/decisions.tsv` D-001、D-008、D-010、D-026；`docs/app/tech-stack.md` §关键接口/依赖方向；`docs/app/roadmap.md` change 4 验收行
- 规格产物：`openspec/changes/worktree-isolation/{proposal.md,design.md,tasks.md,specs/worktree-isolation/spec.md}`
- 当前阶段：规格终审 PASS、自动批准；实现与真实验证已完成。本文件记录送审前对齐与一致性自检，独立审查见 `spec-review-2026-12-17-round1.md`。

## 对齐矩阵

| PRD / roadmap acceptance | Spec requirement | Verification evidence | Status |
|---|---|---|---|
| roadmap「同一 monorepo 的多个目录根共享一个 worktree 和租约」；PRD §5.2 同一仓库多个目录根共享 worktree 和写租约；§6.4 | `按 Repository 解析 WorkspaceSpec` | `internal/workspace` 真实 git 仓库测试；E2E monorepo 多根共享 worktree 与 lease | verified |
| roadmap「不同仓库分别创建」；PRD §5.2 不同仓库分别创建 worktree 和写租约；D-010 | `按 Repository 解析 WorkspaceSpec` | `internal/workspace` 跨仓分组测试；E2E 不同仓库独立 worktree | verified |
| roadmap「并发 Attempt 不共用写租约」；架构 §6「同一 worktree 只允许一个活动写租约」；D-010 | `唯一写租约` | runtime 并发 acquire 测试；数据库唯一索引断言；E2E 并发 Attempt 租约冲突 | verified |
| roadmap「主 checkout 保持干净」；架构 §6「用户主 checkout 不作为受管写入目录」；PRD §5.2 默认不直接修改用户工作目录 | `按 Repository 解析 WorkspaceSpec`、`worktree 基于不可变 base_sha 与命名分支`、`安全清理与脏工作区保留` | `internal/workspace` 路径安全与主 checkout 不变量测试；E2E 主 checkout HEAD/工作树不变 | verified |
| roadmap「创建中途崩溃后可幂等恢复」；架构 §6「创建流程按 attempt_id 幂等，崩溃恢复先检查已有路径、分支和 Git 记录」 | `崩溃幂等恢复` | `internal/workspace` 崩溃注入恢复测试；E2E 中途崩溃后补齐与冲突分支 | verified |
| roadmap「脏工作区不会被清理」；架构 §6「清理只删除已合并或明确废弃且工作区干净的 worktree」；prd-review P1 脏工作区不自动删除 | `安全清理与脏工作区保留` | `internal/workspace` 脏工作区测试；E2E 未提交/未合并提交保留 | verified |
| PRD §5.2 基础 ref/commit；架构 §6「基于不可变 base_sha 创建命名分支」 | `worktree 基于不可变 base_sha 与命名分支` | `internal/workspace` base_ref 解析与命名分支测试；E2E HEAD 等于冻结 base_sha | verified |
| PRD §5.3 Session 绑定 attempt_id；架构 §3「WorktreeLease 绑定 worktree_id/repository_id/attempt_id/session_id/epoch/过期时间」 | `唯一写租约`、`租约续租、释放与 epoch 失效` | runtime 租约绑定与 epoch 测试；E2E 旧 epoch 命令拒绝 | verified |
| 架构 §6「子 Agent 由父适配器管理，共享父 worktree，不建立第二个竞争租约」 | `唯一写租约` | runtime 子 Agent 共享租约测试；E2E 子 Agent 不触发新 acquire | verified |
| PRD §5.5 Attempt 产出/状态与工单分离；架构 §4「命令检查 epoch、状态、租约和过期时间」；D-008 | `租约续租、释放与 epoch 失效`、`外部调用边界与错误映射` | runtime 命令幂等与租约校验测试；E2E 迟到命令无副作用 | verified |
| 架构 §6「检查点记录 head_sha、tree_sha、未跟踪文件清单和适配器事件游标」；prd-audit §3 检查点/未跟踪文件 | `检查点` | `internal/workspace` 检查点测试；E2E 检查点字段与上限 | verified |
| 架构 §6「daemon 不自动合并，交付通过 PR 或人工评审完成」；prd-review P1「不自动合并」 | `安全清理与脏工作区保留`、`范围边界与 UX` | runtime/cleanup 测试；E2E 范围外 merge 请求拒绝 | verified |
| 架构 §7/Git 路径安全；tech-stack「Git、worktree 和目录解析只进入 internal/workspace」；prd-audit §3 嵌套/submodule/符号链接 | `路径安全边界`、`外部调用边界与错误映射` | `internal/workspace` 路径逃逸、符号链接、网络盘、主 checkout 拒绝测试；边界依赖测试 | verified |
| change 1 签名命令/读授权；change 2 传输；架构 §2.1 节点拥有 worktree 与租约，控制面拥有声明 | `结构化事件与读授权` | localapi/client 签名读授权与字段一致性测试；E2E viewer/越权/撤销读拒绝 | verified |
| 极简体验门槛「主界面不出现协议、租约、票据、密钥或 worktree 等内部术语」；D-026 | `范围边界与 UX` | proposal/tasks UX 声明；本 change 无 UI 的证据记录；内部术语仅协议/诊断 | verified |
| roadmap change 4 验收整体 | `specs/worktree-isolation/spec.md` 全部 requirement 与场景 | `go test -race ./...`、`go vet`、`go build`、`openspec validate --strict`、`openspec_gate.py`、真实 git 仓库 E2E | verified |

## 全文一致性自检

- 已对照 `lemonade.md` v1.5 §5.2/§5.3/§5.4/§5.5、架构 §2.1/§3/§6、prd-review P0/P1、prd-audit §3、decisions D-001/D-008/D-010/D-026、tech-stack 关键接口与依赖方向，以及 roadmap change 4 验收行。
- 范围一致：proposal、design、tasks、spec 与矩阵均只覆盖 worktree 隔离与写租约；工单/Ticket、SuperBot、Attempt 生命周期编排、桌面/移动 UI、SSH 首装、生产发布明确排除。
- 所有权一致：控制面拥有 `Ticket`/`WorkspaceSpec`/`Attempt` 声明，节点 daemon 拥有路径、worktree、租约、检查点与事件；未把节点写成业务真相源。
- 分组一致：同一 `repo_id` 多目录根共享 worktree 与 lease，嵌套/重复前缀归并，不同 `repo_id` 分别创建，与架构 §6 和 D-010 一致。
- 租约一致：`WorktreeLease` 绑定字段与架构 §3 一致；同一 worktree 至多一个 active 租约；子 Agent 共享父租约；续租不改 epoch、释放/过期递增 epoch；迟到命令按 `stale_lease`/`lease_not_active` 拒绝。
- 创建与恢复一致：按 `(attempt_id, repo_id)` 幂等；`creating → ready` 两阶段；崩溃后先检查路径/分支/Git 记录再补齐；路径冲突返回 `worktree_conflict` 且不分配；不重放旧命令。
- 清理一致：仅 released/expired/revoked 且 clean、无未合并提交才删除；脏工作区返回 `dirty_workspace` 并保留；不自动 merge；主 checkout 不受影响。
- 路径安全一致：`--workspace-root` 边界、`..`、符号链接逃逸、网络盘、主 checkout 与命令注入字符在 design 与 spec 均拒绝并返回 `unsafe_workspace_path`。
- 事件与读一致：事件 kind 列表在 design 与 spec 一致；读请求 `workspace`/`worktree`/`lease`/`checkpoint` 沿用签名读授权，`target_id` 不一致 `invalid_read_request`，不存在 `not_found`。
- 错误码一致：`lease_conflict`、`lease_not_active`、`stale_lease`、`unsafe_workspace_path`、`dirty_workspace`、`worktree_conflict`、`invalid_base_ref`、`checkpoint_limit` 在 proposal/design/tasks/spec 与 `internal/localapi/server.go` 的 `ErrorDetail{Code}` 约定兼容，未引入 UI 术语。
- 外部调用边界一致：git 子进程在 SQLite 写事务外，按 `attempt_id`/`repo_id` 幂等，失败只写 rejected 终态与稳定错误码，不泄露原始 stderr 或路径。
- UX 一致：本 change 无界面，主流程 `0 用户步骤 / 0 新概念 / 无界面 / 异常路径一键下一步 N/A`，内部术语仅在协议、诊断与折叠信息中。
- 本次自检未修改任何已评审契约；本 change 尚无 approval 记录或契约 hash，待独立审查后按项目流程冻结。

## 冻结评审边界

- 独立 verifier 终审范围仅限已提交的 `proposal.md`、`design.md`、`tasks.md`、`specs/worktree-isolation/spec.md` 与本对齐矩阵。
- 只把 blocker 和 major 判为阻断；minor 记录在评审报告，不阻断、不触发额外返修轮次。
- 审查关注需求覆盖、场景可验证性、跨产物一致性、与现有 change 1/2/3 契约冲突、任务可执行性与未确认项。
- 本阶段无 roadmap 状态变更、无 approval 记录写入、无主 specs 更新、无实现与归档。

## 未解决 PRD 冲突

- 未发现与本 change 范围直接冲突的 PRD 条款。
- `prd-audit.md` §3 列出的 submodule、Git LFS、符号链接细节、重叠包合并责任与跨仓原子交付属于 change 6/8 或后续版本；本 change 只定义路径安全拒绝与隔离边界，不提前实现这些细节。
- 本 change 无 UI；roadmap 的统一界面风格门槛以「0 用户步骤 / 0 新概念 / 无界面 / 异常路径一键下一步 N/A」记录，内部术语不在普通视图暴露。

## 规格终审与自动批准

- 独立终审：`docs/app/verification/worktree-isolation/spec-review-2026-12-17-round1.md`，verdict `PASS`，reviewer `verifier:28f2c8e2d4c14d3b`，blocker 0 / major 0 / minor 6。
- 6 项 minor 按冻结规则记录不阻断、不触发返修：`revoked` 触发规则、迟到命令错误码确定性映射、cleanup 的 merged/abandoned 操作化、托管 clone 前置、事件名映射、roadmap UX 文本；实现与验证阶段不得擅自改写冻结规格，若出现真实契约冲突再按规则处理。
- 冻结规格哈希：`e52c76ab496290d6b87df95f6e365916edc7b3530c2d4c6ddfcc5e00dccb52cf`。
- 自动批准：`mode=automated`、`human_approved=false`、无人工签名；批准记录绑定到 `openspec/approvals/worktree-isolation.tsv`。
