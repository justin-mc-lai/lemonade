# superbot-goal-intake 规格独立评审（终审）

- Verdict: PASS
- Verifier: `verifier:a963fcf681603fdaf`
- Frozen change SHA-256: `dd3eee70661462a032cd9834149e987ddefb62938ff9434b3b278e34d684d95e`
- Blocker: 0
- Major: 0
- Minor: 3（记录，不阻断）

Hash 输入：`README.md`、`design.md`、`proposal.md`、`specs/superbot-goal-intake/spec.md`。排除 `tasks.md` 与 `.openspec.yaml`。哈希由 `scripts/openspec_gate.py::sha256_change(Path('openspec/changes/superbot-goal-intake'))` 计算。

## 机器校验

| 命令 | 结果 |
| --- | --- |
| `openspec validate superbot-goal-intake --strict` | `Change 'superbot-goal-intake' is valid`，EXIT=0 |
| `python3 scripts/openspec_gate.py --repo . --no-validate` | `lemonade openspec gate passed`，EXIT=0 |
| `sha256_change(Path('openspec/changes/superbot-goal-intake'))` | `dd3eee70661462a032cd9834149e987ddefb62938ff9434b3b278e34d684d95e` |

原始输出：`docs/app/verification/superbot-goal-intake/spec-validate.txt`、`spec-gate.txt`。规格规模：14 requirements / 66 scenarios；对齐矩阵覆盖检查 missing=[]；requirement 首个正文段落最长 473（<500）。

## 独立评审轮次

| 轮次 | Verifier | Verdict | 计数（blocker / major / minor） |
| --- | --- | --- | --- |
| 1 | `a321cd588a033ad4b` | REQUEST_CHANGES | 1 / 6 / 13 |
| 2 | `ad918c80556d0fb24` | REQUEST_CHANGES | 1 / 5 / 7 |
| 3 | `af7a9452cd2e808f1` | REQUEST_CHANGES | 0 / 4 / 11 |
| 4 | `ad69f2f5b4fd67238` | REQUEST_CHANGES | 0 / 3 / 5 |
| 5 | `a57015eb0f8b443a2` | REQUEST_CHANGES | 0 / 3 / 6 |
| 6 | `ac27908c02049e3c7` | REQUEST_CHANGES | 0 / 2 / 5 |
| 7（终审） | `a963fcf681603fdaf` | PASS | 0 / 0 / 3 |

各轮返修明细记录在 `spec-validation.md`。第六轮返修重点：显式 `repo_roots: []` 属非法载荷（仅省略时草案可提议 roots）；补全 `SuperBotGoal.clarifications[]` 存储/签名读、`goal.retry` 的 `clarification_answer` 回答链路与已完成但无效 `goal_draft_invalid` 草案的新 `draft_run_seq` 重试；修正 `allowed_nodes`/`repo_roots` 措辞与草案 roots 全五字段 `(repo_id,path_prefix,base_ref,role,purpose)` 匹配；修正 `selected_model_label` 表述；明确不自动 `workspace.lease.renew`、目标/替换 prompt 有界超时默认 ≤10 分钟严格短于节点默认 15 分钟 lease TTL、租约过期按 `GetLease` 权威 state/epoch 处理。

## 终审复核证据

第七轮 fresh 独立 verifier 完整阅读冻结范围五份产物：`proposal.md`、`design.md`、`tasks.md`、`specs/superbot-goal-intake/spec.md`、`docs/app/verification/superbot-goal-intake/prd-traceability.md`，并对照 change 1/3/4/6/8/9 冻结规格与相关 Go 代码契约（`internal/command/auth.go`、`internal/control/ticket_read.go`、`internal/runtime/command.go`、`internal/runtime/subscribe.go`、`internal/client/client.go`、`adapters/codex/codex.go`、`proto/lemonade/v1/node.proto` 等）。评审为只读，确认工作树未被其修改。

## 终审非阻断 minor（记录，不触发额外返修轮次）

1. `proposal.md:20`：“viewer 可读不可写”未逐字写 viewer 写错误码；`design.md:147` 与 `tasks.md:21` 明确 SuperBot 写用 `insufficient_role`，但底层节点授权路径也有 `role_denied`，属相邻层错误码措辞精度问题。实现按 `insufficient_role` 契约并保持既有层映射。
2. `design.md:147`：复用错误码清单未显式列 `role_denied`；节点命令授权仍会使用既有 change 1 码，属词汇完整性记录。
3. `spec.md:166-167`：“节点不可用、Agent 不可用、启动结果失败或超时”未逐条映射稳定码名称；`design.md:147` 已列可复用 `agent_unavailable`、`agent_protocol_error`、`authorization_unavailable`、`node_revoked`、`command_expired` 等，且每个稳定码的中文说明与唯一下一步要求仍可测试。

## 自动批准记录与边界

- 仅在第七轮独立 verifier 返回 PASS 后冻结上述哈希。
- `openspec/approvals/superbot-goal-intake.tsv` 仅记录 `plan_review` 与 `auto_approve` 两行，`mode=automated`、`human_approved=false`、`verifier=a963fcf681603fdaf`、`conclusion=PASS`，不写 `human_approve`，不伪造人工批准或人工签名。
- `docs/app/roadmap.md` change 10 行由 `planned` 更新为 `approved`；未归档 change、未合并 main、未做生产发布。
- 本阶段仅完成规格评审与自动批准；实现与实现验证尚未开始。
