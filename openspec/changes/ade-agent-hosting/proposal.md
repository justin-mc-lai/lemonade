# Proposal

## Why

change 3 与 change 12 已证明 Codex `app-server` 的一条受管闭环，并把本机已有会话带进桌面只读预览；但当前实现仍只是“单个 Agent 可写 + 其余只读”的过渡形态，无法承担 ADE（Agent Development Environment）基础能力：

- 会话列表/详情以全量扫描和固定上限为主：Claude 只扫描文件开头与有限行并在时间上回退到文件 mtime，长会话会看不到最新消息或显示错误时间；OpenCode 通过 CLI 列表/导出按目录抽样，空结果与工作目录过滤混淆；无法分页加载完整 transcript、思考、工具配对、子代理、diff 与 usage。
- Claude Code 与 OpenCode 已有官方控制/观察通道（Claude 的 stream-json 输入输出与控制协议、OpenCode 的 ACP 与认证 loopback v2 API），旧规格却把它们冻结为“无控制能力”；Codex 又有 `codex login status` 报未登录、app-server 实际可列出模型并读线程的不一致，旧探测规则会错误阻止使用。
- 运行中的已有会话无法接管为新受管 incarnation；节点没有把进程、审批、事件和 epoch 的单一所有权暴露为可切换的受管运行实例。
- 桌面/后端仍以 `session list` 全量拉取与定时刷新驱动，缺少按工作区聚合、快照 + 游标实时订阅与分页；`/api/workbench` 随会话和事件增长而变重。
- SuperBot 已能选择候选，却未把“唯一执行器选择”作为目标状态下发并由节点权威确认；聊天界面残留三个硬编码模式 chip、无人值守的导航入口与按 Agent 名推断能力的旧交互。
- 多次会话与工作区生命周期交错后，会话创建时选定的工作区与节点实际执行位置会漂移：自动隔离到独立位置、原位置被清理或改名、分支被切换、占用过期、节点迁移。当前实现只在启动时解析一次并把结果放进 `adapter_config`，后续发送与接管继续复用旧 `cwd`，没有会话级绑定版本、漂移检测、stale 只读态或显式重绑，属于真实 bug 面。行业共识是会话为意图日志、工作区为执行现场，二者通过可校验的显式绑定关联，漂移必须停下来给人确认，绝不静默改写。

本 change 定义 ADE 基础能力的完整规格、分阶段实施顺序与真实验收矩阵；本轮只交付规划，不改业务代码。

## What Changes

- **统一 Agent Driver 端口与真实探测**：节点注册 Codex `app-server`、Claude 官方 stream-json/host 控制通道、OpenCode ACP（及经认证的 v2 API）、通用 ACP、显式降级 CLI/PTY Driver。有效能力 = 驱动声明 ∩ 运行时探测 ∩ 会话协商结果；不允许按 Agent 名称推断。Codex 不再以 `codex login status` 单独判不可用；Claude/OpenCode 从只读升级为经官方通道控制，但只有通过一致性验证的能力才可声明，失败时诚实降级为只读或终端模式。
- **完整 transcript 读模型**：节点维护结构化 transcript 分页与实时增量：真实源时间戳、最新优先分页、稳定游标、thinking、工具调用与结果配对、子代理、diff、usage、注入 prompt 隔离与真实标题；不再以文件开头/2000 行/500 事件截断丢掉最新，不把注入 prompt 或文件 mtime 当作会话标题/事件时间。
- **双向控制桥与会话生命周期**：启动、发送、流式输出、审批拦截与决定、打断、暂停、恢复、停止、切模型、切权限全部走签名命令与节点单写者状态机；新增 `session.takeover`、`session.set_model`、`session.set_permission_mode` 等按能力声明的桥接命令；适配器外部调用仍在数据库事务外两段提交；高风险动作二次确认；BYOK 与不直接写 CLI 存储红线不变。
- **运行中已有会话接管**：仅当 Driver 声明 `session.takeover` 且官方预检确认可安全交接时，节点栅栏旧 epoch、经官方 attach/handoff 或节点拥有的旧进程停止后 `resume`，创建新 `SessionIncarnation` 并保持原上下文连续；不支持或忙时返回稳定原因和唯一下一步，绝不杀未拥有的进程、不隐式 fork、不产生双写者。
- **工作区聚合与多机实时读模型**：以“工作区”聚合多节点上的已有/受管会话、运行/待审批状态、工单摘要与当前执行器；节点/中继提供快照 + 游标的实时订阅替代固定轮询；`/api/workbench` 改为分页摘要，不随事件增长全量扫描，首屏性能前后实测。
- **SuperBot 单一执行器下发**：控制面目标/工单持久化一个当前 `ExecutorSelection`（机器、Agent、模型、Driver），只从节点最新上报的可用组合中选择；下发到节点后由节点重新探测与权威确认；不可用默认暂停并给下一步，授权回退也必须留下新选择版本与审计；聊天窗只显示一个动态执行器 chip。
- **会话工作区绑定与漂移栅栏**：节点为每个会话持久化 `requested_workspace_ref`、`execution_workspace_ref` 与 `workspace_binding`（三态 `bound` / `stale` / `rebind`，单调 `generation`、`lease_epoch`、`control_epoch`、`last_confirmed_at`、`drift_reasons`）；提供 `workspace.verify`、`session.rebind_workspace`、`session.fork` 并把 generation 前置条件接入发送、暂停、恢复、审批与接管；漂移标 stale 且写命令在 Driver 调用前拒绝，重绑或分叉必须显式确认，不自动迁移、不静默改写。
- **桌面 UI 收敛与无死入口**：一级信息架构按方案 A 收敛为“对话 / 会话 / 工作区 / 工单 / 定时任务”5 项，显式 supersede 本 change 草案原有的三入口 IA 与禁用词条款；聊天窗右栏随上下文切换 bot 详情或会话所属工作区，会话列表与工作区视图双列显示「选定工作区 / 实际执行位置」与三态位置徽标；不可信会话写控件禁用并给「重新确认位置 / 另开新会话」显式下一步，高风险确认说明影响、后果与撤销性，内部版本与位置摘要只放折叠诊断。主界面不暴露 Provider、API Key、协议、租约、worktree、原生绝对路径或内部 ID，用户可见的「分支 / diff / 会话 ID / 占用」不属内部术语。
- **替代旧条款而非改写冻结目录**：本 change 的新规格显式替代 change 3 的只读能力矩阵/旧探测规则、change 12 的“不扩展 Claude/OpenCode 写入能力”非目标与旧只读界面/定时任务入口约束；旧 change 目录与已冻结 approvals 哈希不改，生效后以本 change 规格为准。

## Capabilities

### New Capabilities

- `agent-drivers`：多 Agent Driver、官方控制面/探测来源、能力交集合成、Claude/OpenCode/Codex/ACP/PTY 的声明与降级规则、能力来源矩阵门禁、BYOK/存储边界。
- `ade-session-runtime`：节点单所有者、incarnation/epoch 栅栏、统一控制桥、审批与工具状态、模型/权限切换、暂停/恢复/停止、运行中会话接管与重启恢复，以及会话工作区绑定、漂移栅栏与显式重绑/分叉。
- `session-transcript`：完整 transcript 分页、真实时间戳、结构化条目与配对、注入 prompt 隔离/标题、实时增量订阅与游标恢复、容量与性能，以及工作区绑定变化的系统条目。
- `ade-read-model`：工作区聚合、双列工作区摘要与漂移事件、多机实时订阅替代轮询、分页快照/背压/授权/离线、`/api/workbench` 分页与首屏性能。
- `superbot-executor-routing`：SuperBot 单一执行器选择、下发与节点权威准入、不可用/回退/暂停、工作区漂移暂停与单 chip 数据契约。
- `desktop-ade-workbench`：方案 A 的 5 入口桌面信息架构、唯一动态执行器 chip、无死入口、完整 transcript/接管/工作区与三态位置交互、高风险确认、词汇/无障碍与验证。

### Modified Capabilities

- 本仓库 main specs 目录为空，全部能力以 change delta 存在；本 change 用新增 delta 显式 supersede change 3 的 `agent-adapters` 相关要求与 change 12 的 `desktop-conversation-workbench` 相关要求/非目标，不直接修改旧 change 目录或 approvals。

## Impact

- 规划产物：`openspec/changes/ade-agent-hosting/`、`docs/app/prd-ade-v2.md`、`docs/app/roadmap.md`、`docs/app/verification/ade-agent-hosting/prd-traceability.md`。
- 后续实现将涉及：`internal/adapter`、`adapters/{codex,claude,opencode}` 与新增通用 ACP/PTY Driver、`internal/runtime`、`internal/localapi`、`internal/domain`、`internal/superbot`、`internal/control`、读/订阅 RPC（`proto/lemonade/v1/{node,control}.proto` 生成代码）、`frontend/desktop/backend` 与 `frontend/desktop/src`、验证脚本与证据目录。本轮不触碰这些业务文件。
- 不新增模型 Provider 接入、不读取/保存/测试模型密钥、不直接修改 CLI SQLite/JSONL/配置目录、不改变 worktree/身份/传输所有权、不实现移动端新 UI、不归档、不合并 main、不发布。
