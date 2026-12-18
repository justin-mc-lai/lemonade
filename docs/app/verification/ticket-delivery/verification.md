# ticket-delivery 实现与验证证据

- Change：`ticket-delivery`（C6 目标工单与交付）
- 冻结变更集 SHA-256：`9fcfb83c8c0358db65de024375dd9307cf8242f604f49b783ea759a3d01251ce`
- 自动评审批准：`openspec/approvals/ticket-delivery.tsv` 的 `auto_approve` 行（`mode=automated`、`human_approved=false`、verifier `verifier:9fcfb83c8c03`、conclusion=PASS）
- 对齐矩阵：`docs/app/verification/ticket-delivery/prd-traceability.md`
- 终审规格证据：`docs/app/verification/ticket-delivery/spec-review-2026-12-18-final.md`

## 独立实现复核

实现经历三轮独立复核。首轮发现 2 blocker、2 major、1 minor：桌面验收按钮与真实 ticket reader 未接入生产路径，节点证据未回送控制面，Attempt 后续状态命令不可达，控制面离线门未安装。第二轮确认后三项已修，但桌面证据读取仍用 `ticket_id` 查询 `bundle_id`。最终复核 PASS，0 blocker、0 major、0 minor；最终 blocker 的修复由 `TestControlTicketReaderUsesBundleRefForEvidence` 与 `TestGoalReviewHTTPReviewAcceptWithBundleKeyedEvidence` 证明。

## 已实现行为

- `TicketTarget` 在控制面持久化稳定 `ticket_id`、目标、验收条件、WorkspaceSpec 声明、Case 记录与版本；范围变化写追加记录，重复命令按 `command_id` 幂等。
- 一个工单绑定多个仓库目录并创建多个 Attempt；失败、替换、并行只新增 Attempt，目标身份不变。Attempt 状态由控制面单一写者通过签名命令提交，复用 change 3 会话与 change 4 worktree 契约。
- 证据来自真实 git 与测试命令产物，保存命令、退出码、输出引用、捕获时间和 SHA-256。脏工作区、失败测试、未覆盖条件写入风险与遗留项，不改写为成功。
- 节点 `evidence.collect` 验证原始产物摘要和 bundle 摘要后，经签名 `evidence.ingest` 回送控制面；控制面校验节点登记密钥、Attempt 归属和 bundle 摘要。生产桌面路径自动提交 evidence ingest 与 delivery submit。
- 交付门禁只接受显式人工验收，或明确适用的策略通过；agent 自报、会话退出、单独 accept、单独 policy、证据缺失与旧 bundle 都不能交付。第二份不同 bundle 使旧决定失效。
- 控制面 ticket 命令与读请求走签名 envelope、幂等、角色/范围校验、撤销版本与过期检查、append-only 审计；新建工单、Attempt 创建和 delivery submit 在离线时暂停，签名读继续。
- 普通桌面评审面板按提交、diff、测试、风险、遗留分组，四步完成一次验收；普通界面不出现协议、租约、worktree、endpoint、内部 ID 或 Provider/API Key 入口，不读取或保存模型密钥。

## 验证命令

| 命令 | 结果 | 证据 |
| --- | --- | --- |
| `make proto` | PASS，exit=0 | `tests/e2e/evidence-ticket-delivery/verification.log` |
| `GOPROXY=off go test -race -count=1 ./...` | PASS，exit=0 | `tests/e2e/evidence-ticket-delivery/fix2-full-test.log` |
| `GOPROXY=off go vet ./...` | PASS，exit=0 | `tests/e2e/evidence-ticket-delivery/fix2-vet.log` |
| `GOPROXY=off go build ./...` | PASS，exit=0 | `tests/e2e/evidence-ticket-delivery/fix2-build.log` |
| `openspec validate ticket-delivery --strict` | PASS，exit=0 | `tests/e2e/evidence-ticket-delivery/fix2-openspec-validate.log` |
| `python3 scripts/openspec_gate.py --repo .` | PASS，exit=0 | `tests/e2e/evidence-ticket-delivery/fix2-openspec-gate.log` |

首轮全量 race 运行中有一次两个 adapter CLI probe 测试因 race 模式默认并发下的资源竞争报 `agent_not_installed`；基础工作树同样行为，隔离与后续两次全量重跑均通过。最终日志为通过的那次完整运行。

## 非阻断边界

- `ready` 状态存在于领域状态机，但冻结命令列表没有独立的 `ticket.ready`；`ticket.create` 产生 `open`，`attempt.create` 直接进入 `in_progress`。
- 仅 daemon 进程安装的证据 hook 可签名 ingest，但没有设备身份，不能独立提交 delivery；生产桌面四步流程同时具备两种身份，完整链路可用。
- 不实现移动 UI、SuperBot 目标接收、SSH 节点首装、Provider 接入、模型密钥配置或生产发布。不归档、不合并 main。
