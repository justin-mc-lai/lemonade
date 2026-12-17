# agent-adapters-and-existing-sessions 规格独立评审记录（终审）

- 时间：2026-12-17T11:43:42Z
- Change：`agent-adapters-and-existing-sessions`
- 评审模式：独立 verifier 子代理自动评审（`mode=automated`，`human_approved=false`）
- 评审者：`verifier:a264d7a88e65fcb74`（第二轮全新独立子代理，只读评审，未修改任何产物）
- 完整规格集合摘要（`change_sha256`，算法见 `scripts/openspec_gate.py`）：`3c332d7f0ea51bd388c47fe64a9c61656303ac35bc02b316bce269b6ec3a1e45`
- 严格校验：`openspec validate agent-adapters-and-existing-sessions --strict` → `Change 'agent-adapters-and-existing-sessions' is valid`，退出码 0
- Gate：`python3 scripts/openspec_gate.py --repo .` → `lemonade openspec gate passed`，退出码 0
- 结论：`PASS`
- 范围冻结：仅评审 blocker 与 major 是否阻断；minor 记录不阻断，不触发新一轮送审

## 评审范围

完整读取 change 3 的 `proposal.md`、`design.md`、`tasks.md`、`specs/agent-adapters/spec.md`、`docs/app/verification/agent-adapters-and-existing-sessions/{prd-traceability.md,spec-review-2026-12-17-round1.md}`，并对照 `lemonade.md` v1.5 §5.3/§5.9/§6.3/§6.5/§6.12/§6.13、`docs/app/architecture.md` §5.1–5.3、`docs/app/tech-stack.md`、`docs/app/roadmap.md` change 3 验收行、`docs/app/decisions.tsv`、change 1 `node-runtime` 规格与现有代码契约；对照 `/tmp/codex-app-schema` 官方 schema 文件核验五类审批响应与权限请求参数。

## 第一轮问题核验

第一轮（`spec-review-2026-12-17-round1.md`）2 个 Blocker 与 7 个 Major 均判定已解决：

- Blocker 1 已解决：`design.md:100-107`、`specs/agent-adapters/spec.md:81-95` 按官方 schema 分方法定义审批响应；permissions 回传 `permissions` 且无 `decision`；旧版审批使用 `approved`/`denied{rejection}`/`abort`。
- Blocker 2 已解决：`design.md:146`、`specs/agent-adapters/spec.md:231-235` 重启恢复沿用 change 1 `node-runtime`（`waiting_approval` 转 `waiting_input` 并递增 epoch、`paused` 与终态保持、不重放），由适配器在后续操作懒重连线程。
- Major 1 已解决：Claude JSONL 时间戳兼容 RFC3339/秒/毫秒并归一化毫秒（`design.md:118,120`、spec `145-147`）。
- Major 2 已解决：`session.restore`/`session.interrupt` 载荷字段号、目标语义、前置条件、结果 JSON 与可选接口签名齐全（`design.md:38-71,76-89,131`、spec `169-183`）。
- Major 3 已解决：观察会话不进入受管会话表，控制命令按受管会话查找返回 `not_found`；受管会话缺少能力返回 `unsupported_capability`（`design.md:149-151`、spec `27,33-35`）。
- Major 4 已解决：`stream.live` 能力字符串保留但所有适配器声明 false，实时流推迟到后续界面 change（`design.md:24,29,188`、spec `19,23`）。
- Major 5 已解决：受管审批批准/拒绝均 accepted 后转 `running`、创建 queued execution、异步继续；事件、连续审批、失败、幂等与 fake 保持均定义（`design.md:137-144`、spec `99-127`）。
- Major 6 已解决：受管生命周期两段事务边界与失败清理定义（`design.md:132`、spec `221-227`）。
- Major 7 已解决：观察与探测超时、输出上限、文件/会话/行数/事件上限与文本截断补齐（`design.md:172-178`、spec `149-159`）。

## 新的 Blocker / Major

- 新的 Blocker：无
- 新的 Major：无
- 结论：`PASS`。规格契约、PRD 对齐矩阵与真源一致，可进入实现阶段；实现阶段测试或 E2E 失败先在代码和测试中修复，只有真实 PRD 或契约冲突才重开规格。

## Minor（仅记录，不阻断，不触发新一轮送审）

1. `tasks.md:11` 将 `probe` 列为新增能力，但 `internal/adapter/adapter.go` 已有 `CapProbe`；实现按“补齐 probe 使用面与测试”处理。
2. `design.md:38` 写“既有 `Adapter` 的 7 个方法”，实际为 8 个；实现以现有接口为准。
3. `design.md:124` OpenCode `DiscoverObserved` 的 `event_count` 来源未说明是否逐会话 `session export`；实现按有界逐会话读取或列表字段估算，保持 500 事件/5 秒/4 MiB 上限并测试。
4. Claude CLI 登录/鉴权错误映射：spec 要求 `loggedIn=false` 为 `needs_auth`；design 可补充错误文案匹配；实现优先按 `loggedIn=false`，命令失败/超时按 `unavailable`，不泄露原文。
5. interrupt/pause 的“取消待审批”与 change 1 `superseded` 术语差异：实现统一使用既有 `Superseded`/`Cancelled` 终态并保证旧审批不可用。
6. 恢复不存在的观察会话：实现先通过 `DiscoverObserved` 校验或把 `thread/resume` 的 not-found 错误显式映射为 `not_found`。
7. `session.restore` 创建事件载荷：实现显式包含 `observed_source` 与 `model_label`。
8. managed `send_prompt` 的 `waiting_input → running → waiting_approval` 中间迁移：实现按状态机分两步迁移并测试。
9. managed `approval.resolve` 幂等：已 accepted 未终态时返回 accepted 原结果，不重复调用适配器；终态后相同决定返回 completed/idempotent。
10. 下一 Tool 复用旧 `ToolCallID` 且旧审批已终态：实现按 `approval_conflict` 处理或使用新的 `approvalId`，保留旧审批记录。
11. 两段事务事务 2 提交前再次校验 `(incarnation_id, epoch, state)`，避免外部调用期间状态变化。
12. managed 异步期间状态变化置 interrupted 属于响应已发出后的 in-flight 中断，不是执行前校验失败；实现区分 `skipped` 与 `interrupted`。
13. roadmap change 3 验收行 UX 声明在规格阶段补齐，避免验收口径漂移。
14. `prd-traceability.md:41` 措辞改为“已评审版本”。
15. OpenCode export 可加 `--sanitize` 作为秘密边界加固；实现优先尝试带 `--sanitize` 的官方调用并兼容旧版本回退。
16. 审批响应术语 `pause`/`cancel` 统一：实现按方法映射表的 cancel 响应并测试。

## 实际执行的只读检查

- `openspec validate agent-adapters-and-existing-sessions --strict`：`Change 'agent-adapters-and-existing-sessions' is valid`，exit 0。
- `python3 scripts/openspec_gate.py --repo .`：`lemonade openspec gate passed`，exit 0。
- `sha256_change`：`3c332d7f0ea51bd388c47fe64a9c61656303ac35bc02b316bce269b6ec3a1e45`，与冻结值一致。
- `git status --short`：仅两个未跟踪目录，未修改任何文件。

## 自动批准边界

本记录与 `openspec/approvals/agent-adapters-and-existing-sessions.tsv` 中的 `auto_approve` 行是用户授权的独立 verifier 自动门禁结论，不是人工批准，不代写 `human_approve`，不伪造人工签名。归档、主规格同步、合并主分支与生产发布仍不在自动授权范围内。
