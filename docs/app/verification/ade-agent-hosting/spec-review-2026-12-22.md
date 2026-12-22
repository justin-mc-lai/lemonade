# ade-agent-hosting 独立规格评审（2026-12-22）

- 评审人：`verifier:ade1222-9c41`
- 对象：`openspec/changes/ade-agent-hosting`
- 契约哈希：`d1d67bb8fe9ac80f4ba281c996f58d139c7eee474ea1bf376be41255442ea697`
- 结论：**PASS**。允许写入合法的 `plan_review` 与 `auto_approve` 自动审批行；不写 `human_approve`，不授权归档、合并或发布。

## 范围

本次评审只读核验 change 的 proposal、design、tasks、README、6 个 delta spec、机器可读能力矩阵、设计同步表、代码枚举、CLI/接管/UI/性能证据，并按仓库自动审批格式写入本 change 的 approvals TSV。

本次结论是规格门禁结论，不等于实现终验、roadmap 状态变更、归档或发布授权。实现任务仍按 `tasks.md` 的证据要求逐项收口。

## 执行记录

| 命令 | 结果 |
| --- | --- |
| `openspec validate ade-agent-hosting --strict` | `Change 'ade-agent-hosting' is valid` |
| `openspec validate --all --strict` | 12 passed, 0 failed |
| `python3 scripts/openspec_gate.py --repo .` | `lemonade openspec gate passed` |
| `go test ./internal/capabilitymatrix/... ./internal/adapter/... ./internal/runtime/... ./frontend/desktop/backend/... -count=1` | 4 个包全部 ok |

原始证据：`docs/app/verification/ade-agent-hosting/openspec-validate-change.log`、`openspec-validate-all.log`、`openspec-gate.log`、`go-test.log`。

## 逐项 PASS / FAIL

| # | 检查项 | 结果 | 证据 |
| --- | --- | --- | --- |
| 1 | OpenSpec 严格校验与 gate | PASS | 命令输出见上；`openspec-validate-change.log`、`openspec-gate.log` |
| 2 | 规格集合完整性 | PASS | `proposal.md`、`design.md`、`tasks.md`、`README.md` 及 6 个 delta spec 均存在且可解析 |
| 3 | 旧条款替代关系 | PASS | `proposal.md` 第 24 行、`design.md` 第 18 至 24 行、各 delta spec 的 Purpose 明确替代 change 3 的 Codex/Claude/OpenCode 旧探测与只读矩阵、change 12 的“不扩展写入能力”非目标和旧界面约束；未修改旧 change 目录或 approvals |
| 4 | 能力声明 honesty | PASS | `internal/adapter/capability_matrix.json` 将 `stream.live`、运行中模型/权限切换、fork/checkpoint、Claude/OpenCode 接管等列入 `unverified_capabilities`；设计表同步表中 Claude/OpenCode 仍为 `read_only`；未把未验证能力写成可用 |
| 5 | 机器矩阵与设计同步表 | PASS | `internal/capabilitymatrix/matrix_test.go` 的 `TestCapabilityMatrixConsistencyAndDrift`、`TestDesignDocMatrixTableMatchesEmbeddedMatrix`、`TestProductionDriversKeepReadOnlyHonesty` 通过；`driver.go` 的 driver_id 与矩阵、设计表一致 |
| 6 | Driver 交集与 fake 边界 | PASS | `ResolveCapabilities` 实现静态声明、探测、会话协商三层交集；`ProductionDrivers()` 排除 fake；矩阵测试覆盖注入能力失败与 fake 仅测试 |
| 7 | 真实 CLI 探测证据 | PASS | `cli-baseline.json`、`cli-baseline.md` 记录 claude 2.1.339、opencode 2.4.3、codex 0.178.0；Claude 控制握手、OpenCode ACP list/cursor、Codex `login status` 非零但 app-server `model/list` 成功均有原始摘录；`scripts/ade-driver-probe.py` 仅使用官方命令并脱敏 |
| 8 | transcript 读模型 | PASS | `internal/runtime/transcript_page.go` 做签名授权与目标校验；`adapters/claude/transcript_page.go` 用行内 timestamp、反向分页、generation reset；`transcript_page_test.go` 覆盖 5000 行最新页、mtime 不一致、跨页去重与 reset |
| 9 | Codex 接管证据 | PASS | `takeover-codex-app-server.json` 标 `fixture:false`，同一 thread id、两个不同 turn id，`TAKEOVER_BEFORE` 与 `TAKEOVER_AFTER` 均完成且 `pass:true`；`scripts/ade-codex-takeover-probe.py` 显示真实 app-server stop 后 thread/resume 流程；`takeover_test.go` 覆盖新 incarnation、epoch+1、旧 epoch 拒绝与未声明能力拒绝 |
| 10 | 工作区分页与性能 | PASS | `performance-baseline.log`、`performance-after.log`、`performance-summary.md`：同 200×500 夹具响应 51265 字节降至 13707 字节，p95 1ms 降至 0ms（本机计时粒度），响应 ≤512KiB；`workbench_pagination_test.go`、`workbench_perf_test.go` 覆盖分页与阈值 |
| 11 | UI 收敛检查 | PASS | `ui-browser.log` 记录 3 个一级入口、最多 1 个动态 chip、`data-mode-open` 为 0、1440×980 无溢出、可见禁用词为 0、0 个未捕获 JS 异常；`ui-source-scan.txt` 与生产 assets 同源，`src` 与 `backend/assets` diff 为空 |
| 12 | 审批记录格式 | PASS | 本评审后写入的 `openspec/approvals/ade-agent-hosting.tsv` 只有 header、`plan_review`、`auto_approve` 三行；operator 为 `verifier:` 前缀，note 为 `mode=automated; human_approved=false`，哈希与冻结契约一致，没有 `human_approve` 行 |

## Findings

阻断问题：无。

非阻断观察，留给后续交付门禁处理：

1. `roadmap.md` 与本 change 的 README/tasks 仍为 `planned` 且 tasks 全未勾选，工作树中已经出现实现代码和证据。这是流程状态差异，不影响本次规格自动审批，但终验时必须按证据逐项勾选，不能把自动审批当作终验。
2. UI 浏览器证据覆盖一级导航、chip 数量、硬编码旧 chip、禁用词、溢出与 JS 异常，但没有量化浏览器首屏可交互时间，也没有覆盖无选择态点击和芯片打开单选面板后的完整交互。P7/P8 终验应补测这些路径。
3. `/api/workbench` 当前在后端完成分页，响应体不再携带 transcript 正文，夹具证明字节显著下降；真实多节点、无 N+1 详情读取和订阅替代轮询仍需在终验阶段补齐请求计数证据。

## 结论

规格集合完整，规格与矩阵、代码枚举同步一致，能力声明未把未验证能力写成可用，旧条款替代关系清楚，关键真实证据存在。结论 PASS。

自动审批仅证明规格通过独立 verifier 评审并冻结契约哈希，不代表人工批准，不代表实现终验，不取得归档或发布授权。
