# ssh-node-bootstrap 规格独立评审（终审）

- Verdict: PASS
- Verifier: `verifier:c49c5023461a`
- Frozen change SHA-256: `c49c5023461adda1c0c0857c53aaf434a93fabf9f701195d9b74d255a8d08b37`
- Blocker: 0
- Major: 0
- Minor: 8（记录，不阻断）

## 机器校验

| 命令 | 结果 |
| --- | --- |
| `openspec validate ssh-node-bootstrap --strict` | `Change 'ssh-node-bootstrap' is valid`，exit=0 |
| `python3 scripts/openspec_gate.py --repo . --no-validate` | `lemonade openspec gate passed`，exit=0 |
| `sha256_change(Path('openspec/changes/ssh-node-bootstrap'))` | `c49c5023461adda1c0c0857c53aaf434a93fabf9f701195d9b74d255a8d08b37` |

Hash 输入：`README.md`、`design.md`、`proposal.md`、`specs/ssh-node-bootstrap/spec.md`。排除 `tasks.md` 与 `.openspec.yaml`。

## 修复验收

前两轮评审的 blocker 和全部 major 已解决：
- 双签名节点注册契约恢复到 `spec.md:117-131` 与 `design.md:34`，与 change 1 一致。
- 两个状态机有明确出边，见 `design.md:36-119`。
- 票据消费、重放和崩溃恢复规则见 `design.md:85-100` 与 `spec.md:93-115,169-195`。
- 内置发布公钥信任锚和确认计划中的制品标识见 `spec.md:69-91` 与 `design.md:15-16,32,79`。
- 稳定错误码与唯一主下一步规则见 `spec.md:197-215` 与 `design.md:141`。
- 运行时配置、认证心跳和签名端点发布见 `spec.md:145-167`。
- 桌面本地作业持久化以 `desktop-workbench` Modified Capability 显式授权，见 `proposal.md:24-27` 与 `prd-traceability.md:29`。

## 非阻断 minor

1. `ticket_reused` 与 `replayed=true` 的 handoff 触发规则仍可更精确；不重复节点的不变量成立。
2. `node_key_mismatch` 与 change 1 的 `node_key_conflict` / `node_revoked` 需要在实现时映射。
3. `artifact.signature_verified` 与 `signature_state` 字段名不一致。
4. `PROBING → FAILED` 未列 `host_key_unknown`。
5. `CONFLICT` 的两条出边都回到 `PENDING_CONFIRM`，替换分支建模不够清晰。
6. “每个错误码一个主下一步”只有总规则，没有逐码表。
7. 崩溃重试是否允许新 SSH 会话未在单会话规则中明说。
8. roadmap change 7 依赖行仍缺 change 6；矩阵已记录，roadmap 由主 agent 管理。
