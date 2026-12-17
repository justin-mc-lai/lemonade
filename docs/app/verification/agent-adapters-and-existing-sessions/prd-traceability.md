# agent-adapters-and-existing-sessions PRD 对齐矩阵

- 日期：2026-12-17
- Change：`agent-adapters-and-existing-sessions`（C2 Agent 适配与已有会话）
- 真源：`lemonade.md` v1.5 §5.3、§5.9、§6.3、§6.5、§6.12、§6.13；`docs/app/architecture.md` §5.1–5.3；`docs/app/decisions.tsv` D-001..D-026；`docs/app/tech-stack.md`；`docs/app/roadmap.md`
- 规格产物：`openspec/changes/agent-adapters-and-existing-sessions/{proposal.md,design.md,tasks.md,specs/agent-adapters/spec.md}`
- 当前阶段：规格终审 PASS 并自动批准，实现与真实验证 PASS（`verification.md`）

## 对齐矩阵

| PRD / roadmap acceptance | Spec requirement | Verification evidence | Status |
|---|---|---|---|
| PRD §5.3 已有会话记为只读 `ObservedSession`，恢复时创建新的 `SessionIncarnation`；§6.3 区分只读与托管会话 | `已有会话显式恢复创建新运行实例`；`恢复边界与失败清理` | 适配器与运行时测试；E2E restore 流程；`verification.md` + `tests/e2e/agents_test.go` | verified |
| PRD §5.3 会话记录 Agent 类型、模型标签、原生会话 ID、适配器能力 | `显式能力集合与会话能力校验`；`各适配器能力矩阵` | 迁移 v2 与 runtime 测试；E2E 会话视图字段与能力列表 | verified |
| PRD §6.3 远端 daemon 注册本地 Agent 并上报能力；roadmap「上报本机已装 Agent、可用性及用户已配置模型标签」 | `本机 Agent 探测与模型标签上报`；`各 CLI 探测入口与状态映射` | `adapters/{codex,claude,opencode}` 测试；E2E `ListAgents`；`verification/real-cli-smoke.log` | verified |
| PRD §5.9 / §6.12 BYOK：不读取、不复制、不保存、不测试、不同步凭据，不接 Provider | `BYOK 与秘密边界` | 秘密哨兵测试；E2E 秘密扫描；源码扫描适配器不打开 `auth.json`/`settings.json` | verified |
| PRD §6.3 远程干预：发送指令、确认、拒绝、暂停、终止会话；roadmap「至少一个受管适配器完成发送 prompt、拦截审批、批准后继续、停止和恢复」 | `Codex 官方 app-server 协议与存储只读`；`Codex 受管会话启动与发送 prompt`；`Codex 会话停止、恢复、打断与暂停`；`Codex 审批拦截与待审批记录`；`Codex 审批响应按方法映射`；`审批批准继续、拒绝与连续审批`；`审批校验与适配器失败处理` | `adapters/codex` 协议夹具测试；runtime 集成测试；E2E 真实 daemon + 假 CLI 闭环 | verified |
| PRD §6.3 区分只读已有会话与托管会话；roadmap「能发现并只读查看三类 CLI 的已有会话」 | `三类 CLI 已有会话只读发现数据源`；`观察会话元数据与事件归一化`；`观察读取有界与错误边界` | `adapters/{codex,claude,opencode}` 夹具测试；E2E 观察列表/详情；隔离目录真实 CLI 只读冒烟 | verified |
| roadmap「界面准确显示不支持的操作」；PRD §6.13 失败给下一步/不暴露内部术语 | `不支持操作拒绝与观察会话只读`；`各适配器能力矩阵`；`观察会话只读访问控制` | 运行时拒绝码测试；E2E 不支持操作返回 `unsupported_capability`/`not_found` 且状态不变；`ListAgents`/观察会话能力位断言 | verified |
| PRD §6.5 daemon 上报 Agent 列表、本地持久化会话、探测已装 Agent 与模型标签；§6.13 零配置 | `daemon 适配器装配与真实验证`；`本机 Agent 探测与模型标签上报` | daemon 参数测试；CLI 缺失仍启动 E2E；`verification/real-cli-smoke.log` | verified |
| PRD §6.3 已有会话默认只读，控制不作用于观察会话；change 1 签名读取与授权 | `不支持操作拒绝与观察会话只读`；`观察会话只读访问控制`；`观察读取有界与错误边界` | localapi/client/runtime 授权测试；E2E 未授权/越权/撤销/观察会话不可作为命令目标 | verified |
| PRD §5.3 状态分离与重启恢复（沿用 change 1 `node-runtime` 契约） | `受管会话重启恢复`；`受管生命周期外部调用边界`；`运行时多适配器注册与 fake 兼容` | runtime 重启恢复测试；E2E daemon 重启后旧命令 interrupted、`waiting_approval` 转 `waiting_input` 并递增纪元、旧审批 supersede、不重放、暂停保持 paused、后续懒重连线程；fake 回归测试 | verified |
| PRD §6.3 实时流式输出（change 3 范围边界） | 能力字符串保留 `stream.live`，Codex/Claude/OpenCode 均声明 false | `ListAgents` 与会话能力断言不含 `stream.live`；实时流推送留给后续桌面/移动界面 change | verified (deferred scope) |
| roadmap change 3 验收整体 | `specs/agent-adapters/spec.md` 全部 requirement 与场景 | `go test -race ./...`、`go vet`、`go build`、`openspec validate --strict`、`openspec_gate.py`、真实二进制 E2E、隔离目录真实 CLI 冒烟 | verified |
| 极简体验门槛：本 change 无界面 | proposal 与 tasks 的 UX 声明 | `verification.md` 记录 `0 用户步骤 / 0 新概念 / 无界面 / 异常路径一键下一步 N/A`；能力/可用性/模型标签/只读会话数据供后续界面使用 | verified |

## 全文一致性自检

- 已对照 `lemonade.md` v1.5 §5.3、§5.9、§6.3、§6.5、§6.12、§6.13，`docs/app/architecture.md` §5.1–5.3，`docs/app/tech-stack.md`，`docs/app/roadmap.md` change 3 验收行，change 3 的 proposal/design/tasks 与 spec，以及 change 1 `node-runtime` 重启恢复与审批状态机契约。
- 能力字符串 12 项在 design 与 spec 一致；fake 保持既有 6 项集合与顺序；Codex 受管 9 项（不含 `stream.live`、`fork`、`checkpoint`）；Claude Code/OpenCode 仅 `history.discover`、`probe`。
- Codex 审批响应按官方 app-server schema 分方法映射：commandExecution/fileChange 使用 `accept`/`decline`/`cancel`；permissions 回传 `GrantedPermissionProfile`（approve 回显请求 profile、deny/pause 空 profile）；旧版 `execCommandApproval`/`applyPatchApproval` 使用 `approved`/`denied`/`abort`。
- 重启恢复沿用 change 1 `node-runtime`：`waiting_approval` 转 `waiting_input` 并递增 `control_epoch`、supersede 待审批；`paused` 与终态保持；不重放旧命令；受管适配器在后续 `send_prompt` 或暂停态 `resume` 懒启动新 app-server 并 `thread/resume`，终态 `resume` 创建新运行实例。
- 观察会话不写入节点数据库；只有显式 `session.restore` 创建新会话/新运行实例并记录 `observed_source="<adapter>:<native_session_id>"`；观察会话标识的控制命令因不在受管会话表返回 `not_found`，受管会话缺少能力返回 `unsupported_capability`。
- `session.restore` 与 `session.interrupt` 载荷、目标、前置条件与结果 JSON 字段在 design 与 spec 一致；可选接口签名与 `SessionResumer` 懒重连契约已定义。
- 受管审批：批准与拒绝均在受管路径创建 queued execution 并异步继续，会话 `waiting_approval → running → waiting_input/waiting_approval` 符合既有状态机；失败置 skipped+failed，过期置 interrupted；fake 分支保持原 `approval.ResolveTx` + `ExecuteTx` 行为。
- 受管生命周期外部调用在 SQLite 写事务外执行（事务 1 accepted、外部调用、事务 2 提交），失败不迁移状态并在 start/restore 提交失败时补偿终止子进程；fake 保持原同步事务路径。
- 观察读取上限：探测 8 秒、观察 10 秒、输出 4 MiB、单事件文本 64 KiB、事件 500 条；Codex `thread/list` 100 条/5 秒；Claude 200 文件/200 会话/4 MiB/2000 行/5 秒；OpenCode `--max-count 100`/4 MiB/500 事件。Claude 时间戳兼容 RFC3339/秒/毫秒并归一化毫秒。
- 探测只走官方只读接口：Codex `--version` + app-server `model/list`；OpenCode `--version` + `models`；Claude `--version` + `agents --json --all` + `auth status` 仅解析 `loggedIn`/`apiProvider`；不调用 `claude doctor`，不读 `auth.json`/`settings.json`/keychain，不调用 Provider API。
- 新错误码 `agent_unavailable`、`agent_protocol_error` 确定性映射 Connect `Unavailable` 并带 `ErrorDetail`；proto 新 RPC/消息字段号固定，`SessionView` 字段 10/11。
- 本 change 无界面 UX 声明在 proposal 与本矩阵一致；后续 change 5/9 负责桌面/移动界面展示。
- 本次自检未修改已评审版本的规格契约；契约哈希以 `scripts/openspec_gate.py` 的 `sha256_change` 计算，评审 PASS 后冻结为 `3c332d7f0ea51bd388c47fe64a9c61656303ac35bc02b316bce269b6ec3a1e45`。

## 自动评审与实现边界

- 第一轮独立 verifier 终审（`spec-review-2026-12-17-round1.md`）判定 REQUEST_CHANGES：2 blocker（Codex 审批响应映射与官方 schema 冲突、重启恢复与 change 1 `node-runtime` 冲突）与 7 major（Claude 时间格式、restore/interrupt 契约缺失、观察会话命令目标错误码矛盾、`stream.live` 无实现、受管审批与状态机不兼容、写事务内调用外部进程、观察读取上限缺失）已在 design/spec/proposal/tasks 中修复；minor 记录同步处理。
- 规格终审独立 verifier 只把 blocker 和 major 判为 `REQUEST_CHANGES`；minor 记录在评审报告，不阻断、不触发新一轮送审。
- PASS 后冻结规格 hash 并记录 `auto_approve`（`mode=automated`、`human_approved=false`），不伪造 `human_approve`。
- 规格验证与实现验证分离：实现阶段测试或 E2E 失败先修代码和测试；只有真实 PRD 或契约冲突才重开规格。
- 不归档 change、不合并 main、不做生产发布。

## 验证结论

- 实现阶段所有真实验证命令、结果与产物证据见 `verification.md` 与 `verification/` 目录。
- 实现与测试失败均先修代码与测试，未重开冻结规格；规格哈希保持 `3c332d7f0ea51bd388c47fe64a9c61656303ac35bc02b316bce269b6ec3a1e45`。
- 本 change 无界面，UX 门槛以「0 用户步骤 / 0 新概念 / 无界面 / 异常下一步 N/A」记录，能力数据供后续界面 change 使用。
