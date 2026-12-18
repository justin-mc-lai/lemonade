# mobile-companion 规格独立评审（终审）

- Verdict: PASS
- Verifier: `verifier:8257f7ede744`
- Frozen change SHA-256: `ef5befc7547992dd0bf5f5ba462f6255cabec87e06c26f5c56a6c43dea03deb3`
- Blocker: 0
- Major: 0
- Minor: 8（记录，不阻断）

## 机器校验

| 命令 | 结果 |
| --- | --- |
| `openspec validate mobile-companion --strict` | `Change 'mobile-companion' is valid`，exit=0 |
| `python3 scripts/openspec_gate.py --repo . --no-validate` | `lemonade openspec gate passed`，exit=0 |
| `sha256_change(Path('openspec/changes/mobile-companion'))` | `ef5befc7547992dd0bf5f5ba462f6255cabec87e06c26f5c56a6c43dea03deb3` |

Hash 输入：`README.md`、`design.md`、`proposal.md`、`specs/mobile-companion/spec.md`。排除 `tasks.md` 与 `.openspec.yaml`。

## 第一轮返修验收

第一轮独立规格复核 `REQUEST_CHANGES`（1 blocker / 3 major / 7 minor）后修订，第二轮终审确认全部 blocker 与 major 修复：

- 配对确认仅允许 active owner；复用 change 1 邀请状态 `issued`/`claimed`/`accepted`/`revoked`/`expired` 与认领状态 `pending`/`approved`/`rejected`/`expired`，移除自定义 `PairingSession` 与 `pairing_invalid`，复用 `invite_unavailable`/`invite_expired`/`invite_consumed`。
- `approval.resolve` 仅 approve/deny；暂停拆为独立 `session.pause` 确认流程，不再产生 `confirmed_paused` 审批结果。
- 审批确认按 change 3 实际 `accepted` 结果、`approval.resolved` 事件的 `causation_id`/`epoch`/`status` 与签名会话快照关联，不要求新增字段或响应外签名；传输层接收回执不算确认。
- 路径优先级保持 change 2/6 冻结顺序：直连优先于中继，候选 Tailscale → 局域网 → 中继。
- 只读总览补会话摘要、里程碑、Attempt、证据分组场景，并记录 PRD 会话流式查看不在已冻结 change 3 契约内。
- `invalid_signature`、`space_mismatch`、`key_mismatch` 映射与 change 1/2/6 一致；`approval_unconfirmed` 与 `unknown_push_event` 明确为移动端本地码。
- tasks 修正 requirement/矩阵校验方式、错误码引用、独立复核去重，并在收口任务补 `verify` 自动批准行。

## 第二轮非阻断 minor

1. `unconfirmed` 的显示措辞在 spec 与 design 中分别写“保持等待确认或显示 `approval_unconfirmed`”与“显示 `approval_unconfirmed` 并保留等待确认状态”，实现时按二者合并处理。
2. `MobileTicketSummary` 未显式列出里程碑/Attempt 字段，实现时放入 `progress` 或补字段。
3. design 与 tasks 对“保留状态说明”的文字未逐字出现，spec requirement 已明确。
4. tasks 与对齐矩阵预填 `spec-review-2026-12-18-round1.md`，实际终审报告为本文件。
5. 推送白名单含 `superbot_message` 通知类别，不代表实现 SuperBot 聊天或 intake；对齐矩阵已声明仅保留 SuperBot 暂停原因的只读展示。
6. “按 `command_id` 幂等查询/重试”与“不重复提交”指不创建第二个审批；同一 `command_id` 的幂等重试允许。
7. 对齐矩阵一处仍写“nonce 单次有效”，实际单次使用物是邀请令牌。
8. design 把 `session.pause` 称为 change 3 独立命令，实际为 change 1 命令并在 change 3 扩展受管行为；design 有一处缺空格；proposal/spec 的“节点签名权威结果”后文已明确指 change 3 既有签名结果与事件，不要求响应外签名。
