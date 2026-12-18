# mobile-companion 规格校验输出

- 日期：2026-12-18
- Change：`mobile-companion`
- 阶段：规格产出（SPEC ONLY）；未实现、未审批、未改 roadmap、未写 approvals、未提交。

## 命令与真实输出

### `openspec validate mobile-companion --strict`

```text
Change 'mobile-companion' is valid
```

- exit code：0

### `python3 scripts/openspec_gate.py --repo . --no-validate`

```text
lemonade openspec gate passed
```

- exit code：0

## Roadmap 状态说明

- `docs/app/roadmap.md` change 9 行当前仍为 `planned`。
- `scripts/openspec_gate.py` 对 `status == "planned"` 的行直接 `continue`，跳过 change 目录、approvals 与哈希校验，因此 gate 通过不表示该行已获批准或已验证。
- 本阶段按要求不修改 roadmap 与 approvals；`openspec/approvals/mobile-companion.tsv` 尚未创建，待独立 spec review PASS 后由负责人流程按 `mode=automated`、`human_approved=false` 记录，不伪造 `human_approve`。

## 规格规模

- Requirement 数：12
- Scenario 数：36
- 契约哈希快照（`sha256_change` 算法，排除 `tasks.md` 与 `.openspec.yaml`）：`ef5befc7547992dd0bf5f5ba462f6255cabec87e06c26f5c56a6c43dea03deb3`
- 哈希仅为送审快照，未冻结、未写入 approvals。

## 备注

- 首次 `openspec validate mobile-companion --strict` 因 `稳定错误码、离线行为与一键下一步` 单条 requirement 超过 500 字符返回 warning 与 exit=1；已拆分为 `稳定错误码与一键下一步`、`离线暂停与重连幂等补齐`、`凭证过期 fail-closed` 三条独立 requirement 并同步对齐矩阵，随后两条命令均 exit=0。
- 送审前主 agent 全文一致性自检修正两处表述冲突：路径优先级统一为 change 2/6 冻结的“直连优先于中继，候选 Tailscale → 局域网 → 中继”，新增 Tailscale 与局域网均可达场景；审批确认统一为节点匹配的签名权威结果，明确传输层接收回执不算确认。
- 第一轮独立规格复核 `REQUEST_CHANGES`（1 blocker / 3 major / 7 minor）后修订：配对复用 change 1 邀请状态与 active owner 确认，移除 `pairing_invalid` 与自定义 `PairingSession`；暂停从 `approval.resolve` 拆为独立 `session.pause`；审批确认字段关联按 change 3 实际 `accepted`/`approval.resolved`/签名快照能力描述；只读总览补会话、里程碑、Attempt 与证据分组场景；修正稳定错误码长度、任务引用与 `verify` 批准行，并记录 PRD 会话流式查看边界。修订后 strict validate 与 gate 均 exit=0，哈希更新为本文件上方快照。
- 未执行最终独立 spec review；verdict、reviewer id、冻结哈希与自动批准均待负责人流程填写。
