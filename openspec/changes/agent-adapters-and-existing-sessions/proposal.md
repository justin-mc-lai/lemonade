# Proposal

## Why

change 1–2 已把本地 Space、节点运行时、审批闭环和加密远程路径固定下来，但节点目前只支持纯内存 fake 适配器：无法发现本机 Claude Code、Codex、OpenCode 的已有会话，无法把真实 Agent 的审批请求拦截到节点状态机里，也没有上报已安装 Agent 与已配置模型标签。change 3 必须在不接入模型 Provider、不读取或保存模型密钥、不修改 CLI 私有存储的前提下，交付第一个真实受管适配器（Codex `app-server`）和三类 CLI 的只读会话观察，并让每个会话的可用能力准确反映实际支持的操作。

## What Changes

- 扩展 `internal/adapter` 通用端口与能力矩阵：新增历史发现（`history.discover`）、打断（`session.interrupt`）、探测（`probe`）能力，保留 `stream.live` 能力字符串但 change 3 无适配器声明；定义只读观察会话（`ObservedSession` / `ObservedEvent`）、Agent 探测结果（安装状态、可用性、模型标签、限制）、审批继续、恢复与恢复会话接口；保持适配器不依赖运行时、存储、事件日志或协议包。
- 新增 `adapters/codex` 受管适配器：通过官方 `codex app-server` 的 stdio JSON-RPC（`initialize`、`thread/start`、`thread/resume`、`turn/start`、`turn/interrupt`、审批响应、`model/list`、`thread/list`、`thread/read`）启动/恢复线程、发送 prompt、拦截命令/文件/权限及旧版审批、按方法回传合法批准/拒绝响应并继续等待下一审批或回合完成；不解析 PTY 文本，不直接读写 Codex SQLite/JSONL 会话存储。
- 新增 `adapters/claude` 与 `adapters/opencode` 只读适配器：Claude Code 通过官方 `claude agents --json --all`、`claude logs`、`claude auth status` 与只读会话 JSONL 规范化历史事件；OpenCode 通过官方 `opencode session list --format json`、`session export`、`models` 兼容 v1/v2 数据；两者只声明历史发现与探测能力，所有控制能力为 false，界面/API 明确显示不支持。
- 扩展节点运行时：支持按名称注册多个适配器（默认保留 fake），按会话实际能力校验命令；新增 `session.restore`（显式恢复已有会话为受管会话并创建新的 `SessionIncarnation`，记录 `observed_source`）与 `session.interrupt` 命令及载荷/结果契约；受管适配器审批通过/拒绝后异步继续回合并更新状态/事件；受管生命周期命令在 SQLite 写事务外调用适配器并做失败清理；daemon 重启沿用 change 1 恢复语义（不重放旧命令，`waiting_approval` 转 `waiting_input` 并递增纪元，`paused` 保持，后续操作懒重连线程）；关闭节点时终止子进程。
- 扩展 NodeService 与客户端：新增签名读 RPC `ListAgents`、`ListObservedSessions`、`GetObservedSession`，沿用现有 ReadRequest 签名、角色、节点范围、撤销与有效期校验；新增读请求类型 `list_agents`、`list_observed_sessions`、`observed_session`；会话视图返回 `model_label` 与 `observed_source`；新增稳定错误码 `agent_unavailable` 与 `agent_protocol_error`。
- daemon 增加 `--codex-bin`、`--claude-bin`、`--opencode-bin` 装配参数，默认查找 PATH 中的 `codex`、`claude`、`opencode`；二进制缺失不阻止 daemon 启动，探测结果报告未安装。
- 探测只调用官方 CLI/协议只读接口或有界白名单元数据：Codex `model/list`、OpenCode `models`、Claude `claude auth status` 仅解析 `loggedIn` 布尔值与 `apiProvider`；不读取 `auth.json`、`settings.json`、keychain、OAuth 或 API Key，不测试模型凭据，不接 Provider，不保存/同步模型配置。
- 不实现 OpenCode/Claude 受管控制、worktree 隔离、工单、桌面/移动 UI、SSH 首装、SuperBot 或 Provider 配置。

## Capabilities

### New Capabilities

- `agent-adapters`: 适配器能力矩阵、Codex 受管会话与审批闭环、三类 CLI 已有会话只读发现与事件归一化、已有会话显式恢复、本机 Agent/模型标签探测与 BYOK 秘密边界。

### Modified Capabilities

- 无。新读请求与命令沿用 change 1 已定义的签名命令/读取授权语义；节点端点地址与传输方式不变，proto 与命令契约向后兼容扩展，重启恢复沿用 change 1 `node-runtime` 契约。

## Impact

- 新增 `adapters/codex`、`adapters/claude`、`adapters/opencode` 与共享端口扩展；修改 `internal/runtime`（适配器注册、能力校验、受管审批继续、恢复、读 RPC）、`internal/localapi`、`internal/client`、`proto/lemonade/v1/node.proto` 生成代码与 `cmd/lemonade-daemon` 装配。
- 节点数据库新增迁移：`sessions` 增加 `observed_source`、`model_label` 列；已有数据库升级幂等。既有 fake 会话行为、事件与测试保持兼容。
- 不新增外部依赖；继续使用 Go 标准库 `os/exec`、`encoding/json` 与现有 `connectrpc`/protobuf 生成链。
- 本 change 没有主界面：主流程 `0 用户步骤 / 0 新概念 / 无界面 / 异常路径一键下一步 N/A`；能力矩阵、Agent 可用性、模型标签和只读会话数据供后续桌面/移动界面与 SuperBot 使用。
