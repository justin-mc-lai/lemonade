# superbot-goal-intake 实现与验证证据

- Change：`superbot-goal-intake`（C7 目标入口，change 10）
- 冻结变更集 SHA-256：`dd3eee70661462a032cd9834149e987ddefb62938ff9434b3b278e34d684d95e`
- 自动评审批准：`openspec/approvals/superbot-goal-intake.tsv` 的 `plan_review` / `auto_approve` / `verify` 行（`mode=automated`、`human_approved=false`、规格 verifier `verifier:a963fcf681603fdaf`、实现终审 verifier `verifier:afe53deac087d280c`）
- 对齐矩阵：`docs/app/verification/superbot-goal-intake/prd-traceability.md`
- 终审规格证据：`docs/app/verification/superbot-goal-intake/spec-review-2026-12-18-final.md`
- 规格验证记录：`docs/app/verification/superbot-goal-intake/spec-validation.md`
- 独立实现复核：第六轮 PASS，0 blocker、0 major、2 个新 minor（不阻断）与既有 minor 记录

## 独立实现复核

规格冻结后实现经历六轮独立 verifier 复核：

1. 第一轮 `REQUEST_CHANGES`：0 blocker / 2 major / 4 minor，返修完成。
2. 第二轮 `REQUEST_CHANGES`：0 blocker / 2 major / 2 minor，返修完成。
3. 第三轮 `REQUEST_CHANGES`：0 blocker / 1 major / 3 minor，返修完成。retry preflight 在 interrupted-startup running session 场景改为复用同会话而非清理 active lease；补齐 interrupted drafting/starting Open 恢复与 retry 测试、桌面严格 JSON duplicate/trailing 校验、replace stop-new 终态失败节流重试。
4. 第四轮 `REQUEST_CHANGES`：0 blocker / 1 major / 1 minor，返修完成。Open/重启恢复改为只读 `GetCommandResult` / `GetSession` 确认 start 权威运行且模型标签匹配后才续租约并激活，否则保持 paused interrupted 而不自动重放 start 或自动清理；标签不匹配停止会话并暂停 `model_label_mismatch`。retry preflight 在 prerequisite pipeline action 失败后跳过依赖动作，dispatch 忽略被跳过的 pending action。
5. 第五轮 `REQUEST_CHANGES`：0 blocker / 1 major / 1 minor，返修完成。ticket retry 的 `hasPending` 谓词收窄为当前 attempt 前缀；历史 generation 或 draft run 遗留的 prepared action 不再永久阻塞后续 retry；新增 `TestSuperBotSecondRetryNotBlockedByStaleIgnoredStart` 与 `TestSuperBotStartupRetryNotBlockedByStaleDraftPrompt` 回归测试。
6. 第六轮终审 `PASS`：0 blocker、0 major、2 个新 minor（不阻断），并确认第四、五轮 major 与直接相关 minor 已修复；冻结哈希复算一致。新增 minor 记录：被跳过的历史 prepared action 永久保留且 `recoverableGoalIDs` 仍会扫描到它，但受影响路径经复核为无操作对账；`ReadKindGoal` 按 ID 加载时未显式附带 `space_id` 谓词，在单本地 Space 模型下无实际跨 Space 目标。既有 minor 仍记录：恢复 E2E 仅覆盖 completed start/running session 成功路径（负向路径由控制面单测覆盖）、queued attempt refs 清空不变量缺少直接回归断言。

## 已实现行为

- 领域与校验 `internal/superbot`：目标请求、草案、目标、提醒、命令结果与执行器接口；严格载荷与草案 schema 校验、`repo_roots` 与草案 roots 五字段匹配、预算/期限同值与停止条件合并、澄清问题/回答约束、默认模型标签选择、确定性 `draft_digest` 与提醒 `emission_key`/`event_id`、完整中文词汇与错误码下一步。
- 控制面存储 `internal/control/superbot_store.go`：migration version 5 新增 `superbot_goals`、`superbot_messages`、`superbot_actions`、`superbot_replacements` 与索引；签名信封完整持久化、确定性 action/command ID、`superbot_replacements` 主键与部分唯一 in-progress 栅栏；`Open` 后恢复遗留 drafting/starting 为 paused `superbot_interrupted`，并对账 in-progress 替换阶段。
- 授权与读路径：`superbot.goal.submit` / `confirm` / `retry` 与 `superbot.session.replace` 复用签名 envelope、Space 成员角色、节点范围、有效期与撤销校验，独立幂等 scope 与 `command_id_conflict`，离线写 `offline_write_paused`，审计不含密钥或会话正文；签名读 `superbot_goal` / `superbot_list` 支持 viewer 只读并过滤范围外节点。
- 执行链路：`internal/client/superbot.go` 生产执行器通过既有客户端/节点路径签名并提交白名单节点命令；`internal/runtime/superbot_binding.go` 支持 `session.start` 可选 `lemonade_workspace` 的 `draft` 沙箱与 `attempt` 已解析 worktree 绑定，旧 Scenario 行为不变；confirmation 原子创建 Ticket/Attempt 与 resolve/start 信封，仅在全部 lease active 的同事务写入 running refs，之后才发 prompt 与权威游标 checkpoint。
- 失败清理与重试：`superbot_cleanup.go` 统一按确定性 lease/cleanup action 对账，pending 不视为终态，`GetLease` 权威 epoch 清理，终态失败节流重试；retry preflight 按 pipeline 优先级对账原信封并跳过被前置失败阻塞的后继动作；替换意图按 `new_starting` / `new_ready` / `old_stopping` / `committing` 阶段持久恢复，进入 `committing` 后幂等最终提交。
- 桌面与移动端：桌面 `lemonade-desktop` 注入生产执行器并暴露 SuperBot HTTP API 与 ≤2 步目标入口界面，无 Provider/API Key 配置；移动端 `internal/mobile/superbot.go` 仅暴露只读进展/草案/提醒与共享词典，写入保持 `unsupported_capability` / `offline_write_paused`；界面不显示内部 ID、协议、租约或 worktree。

## 验证命令

最终日志位于 `docs/app/verification/superbot-goal-intake/evidence/`。

| 命令 | 结果 | 证据 |
| --- | --- | --- |
| `GOPROXY=off go test -race -count=1 -p 1 ./...` | PASS，exit=0，全包通过（`tests/e2e` 190s 级） | `docs/app/verification/superbot-goal-intake/evidence/full-go-test-race.log` |
| `go test -race -count=1 -v ./internal/control -run 'TestSuperBot'` | PASS，exit=0，41 个顶层 SuperBot 测试及子测试全部通过 | `docs/app/verification/superbot-goal-intake/evidence/control-superbot-race.log` |
| `go test -race -count=1 -run 'TestSuperBot\|TestSuperbot' ./tests/e2e -v` | PASS，exit=0，9 个真实桌面/节点/移动端 E2E 全部通过 | `docs/app/verification/superbot-goal-intake/evidence/e2e-superbot-race.log` |
| `go vet ./...` | PASS，exit=0 | `docs/app/verification/superbot-goal-intake/evidence/go-vet.txt` |
| `go build ./...` | PASS，exit=0 | `docs/app/verification/superbot-goal-intake/evidence/go-build.txt` |
| `make proto` | PASS，exit=0，`buf lint` + `buf generate` | `docs/app/verification/superbot-goal-intake/evidence/make-proto.txt` |
| `openspec validate superbot-goal-intake --strict` | PASS，exit=0，`Change 'superbot-goal-intake' is valid` | `docs/app/verification/superbot-goal-intake/evidence/spec-validate.txt` |
| `python3 scripts/openspec_gate.py --repo . --no-validate` | PASS，exit=0，`lemonade openspec gate passed` | `docs/app/verification/superbot-goal-intake/evidence/spec-gate-pre-verify.txt` |

收口后（roadmap 改为 `verified`、写入 `verify` 行并勾选 tasks）重新运行严格校验与完整 gate，输出记录于本文件末尾。

## 真实 E2E 覆盖

9 个 `TestSuperBotGoalIntake*` E2E 测试经真实 `lemonade-desktop`、嵌入控制面、节点 runtime 与 `fake-codex` 执行：

- `TestSuperBotGoalIntakeSignedEnvelopeAuthAuditCheckpointE2E`：签名 envelope、授权、审计与权威游标 checkpoint。
- `TestSuperBotGoalIntakeDesktopFlowEndToEnd`：桌面目标提交流程、草案确认、建单与启动。
- `TestSuperBotGoalIntakeMobileReadOnlyOnlineAndOfflineE2E`：移动端在线只读、写拒绝与离线暂停。
- `TestSuperBotGoalIntakeNoDefaultModelE2E`：无默认模型 Agent 不可选与暂停下一步。
- `TestSuperBotGoalIntakeDraftMismatchApprovalAndTimeoutE2E`：草案模型标签不匹配、等待审批与超时边界。
- `TestSuperBotGoalIntakePromptAcceptanceApprovalAndFailureE2E`：`accepted` 不推进、等待审批与 prompt 失败保留会话。
- `TestSuperBotGoalIntakeRestartInterruptedRecoveryE2E`：真实桌面停止/重启后按权威 start/session 恢复同一会话与租约，不重复创建动作。
- `TestSuperBotGoalIntakeReplacementMatrixE2E`：替换成功、失败保留旧会话、清理与幂等恢复矩阵。
- `TestSuperBotGoalIntakeSubmissionAndDraftMatrixE2E`：提交校验、允许节点解析、草案生成/重试、澄清与严格 schema 矩阵。

## 非阻断边界

- 恢复 E2E 覆盖 completed start 与 running session 的成功重启恢复；prepared/pending、非 running session、标签不匹配等负向路径由 `internal/control` 单测覆盖。
- 被 retry 跳过的历史 prepared action 保留在 `superbot_actions` 供对账追溯，`recoverableGoalIDs` 仍可能扫描到它们，但当前对账路径为无操作；不阻塞后续 retry。
- `ReadKindGoal` 按目标 ID 读取时依赖单本地 Space 模型，未显式附加 `space_id` 谓词；列表路径有 `space_id` 过滤。
- 草案沙箱清理删除最深空目录，可能保留空的父级目录链。
- 移动端/桌面端后端响应保留机器错误字段供测试与诊断，渲染 UI 只展示中文标签与下一步；未在渲染界面暴露协议、租约、worktree 或内部 ID。
- 不接入模型 Provider、不读取或测试模型密钥；不归档、不合并 main、不发布生产。仓库无 remote，推送仍阻塞，未声称已推送。

## 收口校验日志

收口后（roadmap 改为 `verified`、写入 `verify` 行并勾选 tasks）运行：

| 命令 | 真实输出 | exit | 证据 |
| --- | --- | --- | --- |
| `openspec validate superbot-goal-intake --strict` | `Change 'superbot-goal-intake' is valid` | 0 | `docs/app/verification/superbot-goal-intake/evidence/closure-openspec-validate.txt` |
| `python3 scripts/openspec_gate.py --repo .` | `lemonade openspec gate passed` | 0 | `docs/app/verification/superbot-goal-intake/evidence/closure-openspec-gate.txt` |
