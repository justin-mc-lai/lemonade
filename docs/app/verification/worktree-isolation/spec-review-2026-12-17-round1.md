# worktree-isolation 规格评审（2026-12-17 round 1）

- verdict: PASS
- reviewer id: verifier:28f2c8e2d4c14d3b
- 阶段：规格冻结前独立终审；未批准、未实现、未修改任何文件

## scope and inputs

仅审查规格包，不审查实现代码。输入：

- `openspec/changes/worktree-isolation/.openspec.yaml`
- `openspec/changes/worktree-isolation/README.md`
- `openspec/changes/worktree-isolation/proposal.md`
- `openspec/changes/worktree-isolation/design.md`
- `openspec/changes/worktree-isolation/tasks.md`
- `openspec/changes/worktree-isolation/specs/worktree-isolation/spec.md`（11 个 requirement，每个均有 WHEN/THEN 场景）
- `docs/app/verification/worktree-isolation/prd-traceability.md`
- `docs/app/roadmap.md` change 4 行（L30）与极简体验门槛（L39–48）
- `lemonade.md` §5.2（L154–167）、§5.3（L169–181）、§5.5（L199–210）、BYOK/凭据边界（L21、L56、L250–255）
- `docs/app/architecture.md` §2.1（L74–89）、§3（L91–131）、§4.1 事件表（L179–188）、§6（L274–289）
- `docs/app/prd-review.md` P0/P1 worktree 条目（L32、L36、L56）、`docs/app/prd-audit.md` §3（L60–70）
- 对照基线：`openspec/config.yaml`、`openspec/changes/core-protocol-and-edge-skeleton/specs/node-runtime/spec.md`、change 3 的 `not_found` 用法

已确认：roadmap change 4 六项 acceptance 全部被 requirement 覆盖；无工单交付/SuperBot/桌面/移动 UI/SSH/生产发布范围蔓延；无凭据读取或 Provider 调用；术语仅出现在协议/诊断，普通视图禁用；规格包无硬编码校验 hash（`tasks.md:7` 与 `prd-traceability.md:44` 只描述待生成流程，未伪造批准）。

## findings

### blocker

无。

### major

无。

### minor

- **MIN-1 `revoked` 是不可达状态。** `design.md:21` 定义状态 `active|released|expired|revoked`，但 `design.md:34/36` 的 Release 只产生 `released`，`spec.md:68` 的过期收敛只产生 `expired`；没有任何命令或规则进入 `revoked`，而 `spec.md:115`、`design.md:36` 又把 cleanup 前置条件和 `spec.md:68` 的迟到命令拒绝建立在它之上。建议补充触发规则（如会话暂停/显式 revoke）或删除该状态及相关分支。
- **MIN-2 迟到命令错误码不确定。** `design.md:23` 与 `spec.md:68` 写「返回 `stale_lease` 或 `lease_not_active`」，未给出选择规则；两个码都稳定且已枚举，但同一场景可返回不同码。建议写明确定性映射（epoch 不匹配 → `stale_lease`；状态非 active → `lease_not_active`）。
- **MIN-3 cleanup 未校验 merged/abandoned。** `proposal.md:15`、`tasks.md:20`、`architecture.md:289` 要求「只删除已合并或明确废弃且干净的 worktree」；`design.md:36`、`spec.md:115` 的前置只有 lease 状态 + clean + 无未合并提交，`design.md:34` 的 `reason=failed` 与超时 `expired` 因此也可清理。安全意图由「无未合并提交」保留，但 PRD 措辞未被落实。建议增加 reason 校验，或显式说明 clean + 无未合并提交即为该规则的操作化。
- **MIN-4 「创建托管 clone」缺少设计与任务落地。** `spec.md:26` MUST「在节点数据目录内创建托管 clone 与 worktree」，`design.md:60` 也约束 clone 路径，但 `design.md:58–64` 的创建流程只写 `git worktree add`，`tasks.md` 3.x 无 clone 获取/`repo_id` → 本地 clone 映射任务。建议将其改写为明示前置条件（clone 已由控制面/前置流程置于 workspace root），或补设计操作与任务。
- **MIN-5 事件名与架构 §4.1 不一致。** `spec.md:134` 使用 `lease.acquired`/`checkpoint.recorded`，`architecture.md:186` 首版事件表为 `worktree.leased`/`worktree.checkpointed`。建议记录名称映射，并在后续文档同步阶段更新架构表。
- **MIN-6 roadmap change 4 行缺 UX 验收文字。** `docs/app/roadmap.md:30` 不像 L27–29 那样写「UX 验收：本 change 无界面，主流程 0 用户步骤、0 个新概念、异常下一步 N/A」。规格包已完整记录（`proposal.md:33`、`spec.md:157`、`tasks.md:45`），且 `tasks.md:47` 明确本阶段不改 roadmap；仅作提示，不影响规格通过。

## required fixes for blocker/major

无。以上 6 项为 minor，按评审规则不阻断、不触发返修轮次。

## evidence commands and outputs

在 `/Users/hainagou-laikunqi/Developer/personal/lemonade` 重跑：

```text
$ openspec validate worktree-isolation --strict
Change 'worktree-isolation' is valid
exit=0

$ python3 scripts/openspec_gate.py --repo .
lemonade openspec gate passed
exit=0
```

门禁通过时 roadmap 仍为 `planned`，无 roadmap 状态变更、无 approval 记录写入、无契约 hash 落盘。
