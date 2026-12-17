# agent-adapters-and-existing-sessions 规格独立评审记录（第一轮）

- 时间：2026-12-17
- Change：`agent-adapters-and-existing-sessions`
- 评审模式：独立 verifier 子代理自动评审（`mode=automated`，`human_approved=false`）
- 评审者：全新独立子代理（只读评审，未修改任何产物）
- 被评审规格摘要（`change_sha256`，算法见 `scripts/openspec_gate.py`）：`0c9b9f08199d0f1c9fd1efbe69d8587ce2280597e87406e64c447393ad77e03f`
- 严格校验：`openspec validate agent-adapters-and-existing-sessions --strict` → `Change 'agent-adapters-and-existing-sessions' is valid`，exit 0
- Gate：`python3 scripts/openspec_gate.py --repo .` → `lemonade openspec gate passed`，exit 0
- 结论：`REQUEST_CHANGES`

## Blocker

1. **Codex 审批响应映射与官方 app-server schema 冲突**：`item/permissions/requestApproval` 响应必填 `permissions: GrantedPermissionProfile`，没有 `decision` 字段；旧版 `execCommandApproval`/`applyPatchApproval` 的 `ReviewDecision` 使用 `approved`/`{"denied":{"rejection":"..."}}`/`abort`，不是 `accept`/`decline`/`cancel`。统一 `{"decision":"accept"}` 会在权限与旧版审批上发送非法响应，破坏批准后继续验收。
2. **重启恢复行为与 change 1 `node-runtime` 规格冲突且未声明 Modified Capability**：change 1 要求 `waiting_approval` 重启后转 `waiting_input` 并递增 `control_epoch`、`paused` 与终态保持原状态；change 3 原设计要求非 fake 活动实例（含 `paused`）统一收敛为 `exited`，两个规格对同一状态给出矛盾 MUST。

## Major

1. **Claude JSONL 时间戳格式不符**：真实 Claude 2.1.339 的 `timestamp` 为 RFC3339 字符串，原 design 只写秒/毫秒兼容。
2. **`session.restore` / `session.interrupt` 缺少载荷、结果与接口契约**：未定义 payload codec、目标语义、结果字段、可选接口完整签名与 wire 契约。
3. **观察会话作为命令目标的错误码矛盾**：原 spec 要求返回 `unsupported_capability`，但观察会话不进入受管会话表，现有路径返回 `not_found`。
4. **Codex 声明 `stream.live` 但无实现面**：能力矩阵宣称实时流，design/tasks 无 LiveStream 接口、运行时事件或测试。
5. **受管审批拒绝/异步继续与现有 `approval.ResolveTx` 及状态机不兼容**：拒绝路径原设计未明确 execution 与 `waiting_approval → running → waiting_input/waiting_approval` 中间状态、失败与过期语义及 fake 分支保持。
6. **受管适配器生命周期调用位于单写者 SQLite 事务内的执行模型未定义**：start/restore/pause/resume/stop/interrupt 未说明事务外调用与失败清理。
7. **观察读取缺少时间上限、Claude 会话数量上限与事件读取上限**：spec 要求时间/文件/行/会话上限，原 design 未覆盖所有 CLI 调用与导出。

## Minor（记录，不阻断）

- `ObservedSession` 类型缺 `Capabilities` 字段；Claude `agents` 实际无 `model` 字段（应可选兼容、以 JSONL assistant model 为主）；Claude 配置目录解析规则缺失；Claude sidechain 文件去重规则缺失；Claude cursor/event_count/时间单位/`claude logs` 回退边界未定义；`ToolCallID` 应优先 `approvalId`；`interrupted` 回合映射不确定且 `send_prompt` 需写 `message.user`；`agent_protocol_error` 的 Connect 映射不确定；proto 新消息缺字段号；`ListAgents` 排除 fake 例外与 `GetObservedSession` 目标一致性；`needs_auth` 状态矩阵缺失；Codex 观察 `event_count`/`cursor` 来源未定义；适配器 `CanonicalAction` 回退不存在；fake 注册覆盖规则未定义；依赖边界测试应覆盖 `adapters/*`；proposal“传输契约不变”措辞不准确；spec 场景 Codex 能力列表漏 `session.start`；roadmap change 3 缺 UX 声明；traceability 自检与 blocker 冲突。

## 处理结果

主会话已按上述 Blocker/Major 与 minor 修订 `proposal.md`、`design.md`、`specs/agent-adapters/spec.md`、`tasks.md` 与本对齐矩阵：按官方 schema 定义五类审批方法响应映射；重启恢复改为沿用 change 1 `node-runtime` 语义并由适配器懒重连线程；补齐命令载荷/结果与可选接口契约；观察会话命令目标明确按受管会话查找返回 `not_found`；`stream.live` 在所有适配器声明 false 并记录为后续界面 change；受管审批与生命周期采用明确的两段事务边界与状态机路径；补齐观察读取上限与时间归一化规则。修订后重新提交独立 verifier 终审。

## 自动批准边界

本记录是自动评审过程证据，不构成人工批准；未修改已跟踪文件，未归档、未合并 main、未发布。
