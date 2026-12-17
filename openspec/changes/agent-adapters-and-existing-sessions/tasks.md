# Tasks

## 1. 规格与对齐

- [x] 1.1 完成 proposal/design/spec 与 `docs/app/verification/agent-adapters-and-existing-sessions/prd-traceability.md` 全文一致性自检
- [x] 1.2 `openspec validate agent-adapters-and-existing-sessions --strict` 通过
- [x] 1.3 独立 verifier 终审（仅 blocker/major 阻断）PASS 后冻结规格 hash 并记录 `plan_review` 与 `auto_approve`（`mode=automated`、`human_approved=false`）

## 2. 适配器端口

- [x] 2.1 扩展 `internal/adapter` 能力矩阵：新增 `session.interrupt`、`history.discover`、`stream.live`、`probe`；`Capabilities.List()` 保持 fake 既有 6 项集合与顺序；`Supports` 映射 `approval.resolve`/`session.interrupt`/`session.restore`
- [x] 2.2 新增 `ObservedSession`（含恒空 `Capabilities`、`ReadOnly`）、`ObservedEvent`、`ObservedSessionDetail`、`ModelLabel`、`ProbeResult` 类型与固定状态/事件 kind 常量
- [x] 2.3 新增可选接口 `AgentProber`、`ObservedSessionSource`、`SessionRestorer`、`ApprovalController`/`ApprovalDecisionRequest`、`SessionResumer`/`ResumeRequest`、`Interrupter`；`StartResult.ModelLabel`、`ToolRequest.CanonicalAction`；错误码 `agent_unavailable`、`agent_protocol_error`
- [x] 2.4 更新 `internal/adapter` 单元测试与依赖边界测试，确保 `internal/adapter` 与 `adapters/{codex,claude,opencode}` 不导入 runtime/store/eventstore/command/approval/protocol/control/localapi/keystore

## 3. Codex 受管适配器

- [x] 3.1 实现 app-server stdio JSON-RPC 客户端：逐行 JSON、请求 ID、并发响应/通知/服务端请求分发、写锁、取消与超时、稳定错误映射
- [x] 3.2 实现 `Probe`：`codex --version`、初始化、`model/list`，状态 `available`/`needs_auth`/`unavailable`/`not_installed` 与稳定 `reason_code`，不输出 stderr/密钥
- [x] 3.3 实现 `StartSession`/`RestoreSession`：配置解析、`thread/start`/`thread/resume`、`approvalsReviewer=user`、原生引用与模型标签
- [x] 3.4 实现 `SendPrompt`：按需懒启动进程并 `thread/resume`、`turn/start`、串行化、assistant 文本汇总、回合完成/失败/中断映射、审批请求挂起并返回 `Tool`
- [x] 3.5 实现审批请求解析与 `ToolCallID` 优先级（`approvalId` > `callId` > `itemId` > `codex-<requestId>`）、`ActionKind`、`ActionSummary`、`CanonicalAction`
- [x] 3.6 实现按方法审批响应映射：commandExecution/fileChange 的 accept/decline/cancel，permissions 的权限 profile 回显/空 profile，旧版 execCommandApproval/applyPatchApproval 的 approved/denied/abort
- [x] 3.7 实现 `ResolveApproval`：按映射发送响应，继续等待下一审批或回合完成，连续审批与错误处理，不写 `fake_effects`
- [x] 3.8 实现 `Pause`/`ResumeSession`/`Interrupt`/`Stop`/`Close`：待审批取消、`turn/interrupt`、暂停态懒重连、终态新进程恢复、子进程终止与 goroutine 清理
- [x] 3.9 实现 `DiscoverObserved`/`ReadObserved`：`thread/list`/`thread/read` 只读投影、事件规范化与游标、时间归一化、有界读取、错误映射
- [x] 3.10 编写协议兼容假 `codex app-server` 可执行夹具与适配器测试：初始化、prompt、审批五类方法批准/拒绝/连续、暂停/打断/停止/恢复/懒重连、只读发现、探测、错误与秘密哨兵

## 4. Claude Code 与 OpenCode 只读适配器

- [x] 4.1 实现 `adapters/claude` 配置目录解析与 `Probe`：版本、`agents --json --all`、`auth status` 仅解析 `loggedIn`/`apiProvider`、有界 JSONL 模型标签与限制；不调用 `claude doctor`
- [x] 4.2 实现 `adapters/claude` `DiscoverObserved`/`ReadObserved`：合并 agents 列表与有界 `projects/*/*.jsonl` 扫描（跳过 `agent-*.jsonl` sidechain、200 文件/200 会话/4 MiB/2000 行/5 秒预算），RFC3339/秒/毫秒时间归一化，`permissionDecision` 为 `approval.settled`，必要时 `claude logs` 回退；不修改文件
- [x] 4.3 实现 `adapters/opencode` `Probe`：`--version` 与 `models` 模型标签、状态映射
- [x] 4.4 实现 `adapters/opencode` `DiscoverObserved`/`ReadObserved`：`--standalone session list --format json --max-count 100` 与 `session export`（5 秒/4 MiB/500 事件上限），兼容 v1/v2 与时间格式，跳过子会话，持久 `permission` 不作为当前审批
- [x] 4.5 两者所有控制方法返回 `unsupported_capability`；编写隔离 HOME/XDG/CLAUDE_CONFIG_DIR 夹具测试与秘密哨兵测试（stderr/未解析字段/凭据文件哨兵不进入输出）

## 5. 运行时与存储

- [x] 5.1 数据库迁移 v2：`sessions` 增加 `observed_source`、`model_label`；旧库幂等升级与测试
- [x] 5.2 `runtime.Config` 增加 `Adapters` 注册表，内置 fake 不可覆盖；`session.start` 按名称选择适配器并拒绝未注册/不支持；会话视图与事件返回实际能力与 `model_label`
- [x] 5.3 按会话持久化能力校验命令；新增 `session.restore`/`session.interrupt` 载荷编解码、结果字段与状态机校验
- [x] 5.4 受管生命周期两段提交：`start`/`restore`/`pause`/`resume`/`stop`/`interrupt` 在写事务外调用适配器、失败不迁移状态、启动/恢复失败清理子进程；fake 保持原同步路径
- [x] 5.5 受管 `session.send_prompt`：异步适配器调用、`message.user`、审批创建、assistant/错误/过期路径与状态迁移
- [x] 5.6 受管 `approval.resolve`：批准/拒绝均 accepted→running 并异步继续，更新执行/事件/下一审批/assistant 与命令结果，不写 `fake_effects`；失败置 skipped+failed，过期置 interrupted；保持幂等与既有拒绝码；fake 分支不变
- [x] 5.7 受管 `session.pause`/`resume`/`stop`/`interrupt` 接入适配器（优先 `SessionResumer`）并保持状态一致；`recoverLocked` 沿用 change 1 语义；`Node.Close` 关闭适配器
- [x] 5.8 运行时测试：测试受管适配器覆盖能力矩阵、不支持拒绝、审批继续/拒绝/连续/失败/过期、暂停/恢复/停止/打断、restore 载荷与清理、重启恢复与懒重连、错误映射与 fake 兼容

## 6. 协议、RPC 与 daemon 装配

- [x] 6.1 更新 `proto/lemonade/v1/node.proto`：`SessionView` 字段 10/11、`ListAgents`、`ListObservedSessions`、`GetObservedSession` 与固定字段号消息；运行 `make proto` 重新生成
- [x] 6.2 `domain` 读请求类型 `list_agents`、`list_observed_sessions`、`observed_session` 与错误码 `agent_unavailable`、`agent_protocol_error`；`localapi` 映射两者为 Connect `Unavailable` 并带稳定 `ErrorDetail`
- [x] 6.3 `runtime` 实现三个签名读 RPC：角色/范围/撤销/有效期校验、viewer 可读、超时与上限、单适配器错误隔离、`target_id` 一致性校验、观察会话不可作为命令目标
- [x] 6.4 `localapi` 与 `client` SDK 增加三个读 RPC 方法并保持既有 RPC 行为
- [x] 6.5 daemon 增加 `--codex-bin`、`--claude-bin`、`--opencode-bin` 并装配三个适配器；缺失不阻止启动；不读取/记录密钥

## 7. 验证与收口

- [x] 7.1 `GOPROXY=off go test -race -count=1 ./...`、`go vet ./...`、`go build ./...` 全部通过
- [x] 7.2 新增真实 `lemonade-daemon` 二进制 E2E：Codex 发送 prompt、五类审批方法拦截与批准继续、拒绝、连续审批、停止、恢复、重启恢复语义与懒重连；Claude/OpenCode 只读发现与详情；`ListAgents` 状态与模型标签；不支持操作拒绝；签名读授权；秘密哨兵扫描
- [x] 7.3 隔离目录真实 CLI 只读冒烟：`codex --version`、`claude --version`、`opencode --version` 与只读探测/发现，不调用模型、不读取密钥
- [x] 7.4 `openspec validate agent-adapters-and-existing-sessions --strict` 与 `python3 scripts/openspec_gate.py --repo .` 通过
- [x] 7.5 保存验证证据到 `docs/app/verification/agent-adapters-and-existing-sessions/verification/`，更新 `verification.md` 与对齐矩阵为 verified
- [x] 7.6 更新 `docs/app/roadmap.md` change 3 为 `verified` 并补 UX 声明、`docs/app/run-local.md`（如需要）、追加 approvals `verify` 行、更新 `.audit/lemonade-mvp-progress.md`
- [x] 7.7 单独提交到 `feat/lemonade-mvp`（不归档、不合并 main、不做生产发布）
