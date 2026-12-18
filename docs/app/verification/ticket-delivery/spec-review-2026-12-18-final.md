# ticket-delivery 规格独立评审（终审）

- Verdict: PASS
- Verifier: `verifier:9fcfb83c8c03`
- Frozen change SHA-256: `9fcfb83c8c0358db65de024375dd9307cf8242f604f49b783ea759a3d01251ce`
- Blocker: 0
- Major: 0
- Minor: 3（记录，不阻断）

## 机器校验

| 命令 | 结果 |
| --- | --- |
| `openspec validate ticket-delivery --strict` | `Change 'ticket-delivery' is valid`，exit=0 |
| `python3 scripts/openspec_gate.py --repo . --no-validate` | `lemonade openspec gate passed`，exit=0 |
| `sha256_change(Path('openspec/changes/ticket-delivery'))` | `9fcfb83c8c0358db65de024375dd9307cf8242f604f49b783ea759a3d01251ce` |

Hash 输入：`README.md`、`design.md`、`proposal.md`、`specs/ticket-delivery/spec.md`。排除 `tasks.md` 与 `.openspec.yaml`。

## 返修验收

上一轮 1 major 与 8 minor 均已修复并交叉一致：
- `closed` 作为终态，有明确入边和三终态声明，场景覆盖主动结束、取消和终态不可倒退。
- `review → delivered` 使用括号化条件，明确人类接受或明确适用策略通过。
- change 6 节点侧 `AuthorizationDecision` 与控制面业务写授权语义区分。
- review 中第二份不同证据包以 `bundle_stale` 拒绝，范围变化以 `illegal_transition` 拒绝。
- `EvidenceBundle.generator`、旧 bundle 变 stale 与新 `bundle_id` 规则一致。
- 四步 UX 仅覆盖评审与验收；工单创建和 Attempt 启动为独立流程，不计入四步。

## 非阻断 minor

1. 命令下限列表遗漏 `ticket.close` 与 `ticket.cancel`，但其他位置有覆盖，且原文为至少包含。
2. 两处冗余终态说明仍只列 `delivered`/`cancelled`，权威状态机已完整列三终态。
3. `closed` 与 `cancelled` 语义边界较薄，实现时需要依靠 reason 与 Case kind 区分。
