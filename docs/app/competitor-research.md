# 竞品调研：Paseo / Orca / Mira

- 调研日期：2026-12-22
- 用途：lemonade v2.0 PRD（ADE + SuperBot + 双模定时任务）的输入
- 方法：官网、官方文档、GitHub README、Reddit / Hacker News 公开讨论
- 注意：Mira 与 Paseo 的对比页属于厂商营销材料，只取其功能事实，不采信结论

## 1. 一句话定位

| 产品 | 自我定位 | 形态 | 许可 |
|---|---|---|---|
| Paseo | The agentic development environment | daemon + 桌面/移动/Web/CLI 多客户端 | Apache-2.0 |
| Orca | The agent development environment（agent IDE） | 桌面为主 + `orca serve` + 移动伴侣 | MIT |
| Mira | Agent workspace / multiplayer agent workspace | 桌面/浏览器/手机 + 团队云空间 | 闭源 |

三家都在解决同一个问题：**同时跑很多 coding agent，各自隔离，人只在需要时介入**。差别在“以什么为中心组织信息”。

## 2. Paseo

### 2.1 信息架构

- 以 **workspace** 为中心，不以 chat 为中心。项目（仓库/目录）包含 workspace，workspace 包含 session。
- workspace 是稳定容器；session 是里面跑的东西。一个 workspace 可同时有多个 agent session、终端、浏览器、diff。
- 创建时选择隔离方式：`Project directory`（共享主 checkout）或 `New worktree`（独立分支与目录）。

### 2.2 编排

- Agent 可以启动别的 agent、按 ID 给别的 agent 发 prompt、跨 provider / 跨机器分派。
- 官方明确区分 **schedule** 与 **heartbeat**：
  - schedule：到点用保存的 prompt 起一个**新** session；
  - heartbeat：向**同一个**已有 session 周期性发 prompt，让它继续原任务。
- cron 为规范格式，`--every` 编译成 cron；支持 IANA 时区，`nextRunAt` 存 UTC 瞬时，跨夏令时保持本地时间。
- 运行结束默认 archive workspace，并清理 worktree；可关。
- 支持 run-once / pause / resume / inspect / delete；CLI / MCP / 应用内三处一致。

### 2.3 工程与分发

- daemon 架构，客户端可远程连另一台机器；可选端到端加密 relay，无需账号。
- CLI、TypeScript SDK、MCP 工具把 workspace / agent 操作暴露给 agent 自己。
- 30+ agent，含任意 ACP 兼容 agent。
- 插件系统（provider、sidebar view、workflow）。

### 2.4 社区信号

- HN：「我喜欢 Paseo，但烦这些 GUI 不断加我不关心的功能。我只想把我的 harness 包一层转发到 iPhone，它们忍不住 feature creep。」
- Reddit：有人觉得 Paseo 上手门槛高；也有人「每天用，配自己的订阅没问题」。
- 启示：**少即是多**。lemonade 应把“远程接管 + 多机”做薄，把“目标与交付”做厚，而不是堆面板。

## 3. Orca

### 3.1 信息架构

- 以 **worktree** 为中心，每个任务一个 worktree、一个分支、一组 agent 终端。
- 每仓库有 base ref（通常 `origin/main`），每个 worktree 有 start-from ref。
- 任务生命周期：Create → Work → Review → Ship → Archive/Delete。Ship 阶段内联 commit / push / PR / 等 checks。
- Split anything：agent、终端、浏览器、diff 任意分屏。
- Chat UI 与原生终端可互相切换且不丢上下文；结构化 chat 覆盖 20+ agent。

### 3.2 ADE 能力

- 每 worktree 一个浏览器，Design Mode 点选元素复制 HTML/样式/selector 给 agent。
- Usage & Accounts：查看 Claude / Codex / Grok 限额与重置时间，**不登出即可切账号**。
- Agent hibernation、session restore、hooks & memory、session history。
- 行级 diff 批注（Annotate AI Diff）、Attribution（哪段代码由哪个 agent 产生）。
- CLI 覆盖应用全部能力，agent 可自己创建 worktree、起 worker、驱动浏览器、排 automation。

### 3.3 自动化

- `automations`：cron / RRULE 触发，跑一个 prompt。
- 关键工程细节值得直接借鉴：
  - `--precheck <command>`：定时运行前先跑 shell，退出码 0 才继续，否则 `skipped_precheck`；有超时。
  - `--missed-run-grace-minutes`：机器关机错过后的宽限。
  - `--reuse-session` vs `--fresh-session`：复用上一轮会话还是每轮全新。
  - `--extra-agent-args`：只允许 model / effort / add-dir 类参数。
  - 可按 host / project 指定运行位置；桌面端把多 host 的 automation 汇成一张表。
  - Run now 故意绕过 precheck，方便调试。
- Bots：从 Slack / Linear / GitHub / Telegram / Feishu 派活；支持按时间、PR 打开、check 失败、webhook 触发。

### 3.4 社区信号

- Reddit：「Orca 有点像更精简的 Paseo，编排器很好用」「Orca 是 GOAT」。
- 反面：「有点臃肿，session 和 worktree 一多就失去全局掌控」。
- 启示：**隔离与总览必须同时成立**。lemonade 需要“工作区矩阵 + 目标主线”两层，而不是让用户在一堆会话里自己找。

## 4. Mira

### 4.1 信息架构

- 以 **session** 为中心，但用 Mira Bot / assistants 做分派；侧栏可按 folder / conversation / status 分组。
- session 携带：agent、model + effort、workspace + branch、可选 worktree、transcript（turn / thinking / tool call / sub-agent / plan / decision，可搜索、fork、导出）。
- 任意回复可 fork 出新分支；分支折叠在原 session 下；支持 rerun / rewind 某一 turn。

### 4.2 协作与“只需要你”的收件箱

- 多人同一空间，消息显示发送者名字；可“只看我的”。
- Mira Bot 负责分派，**只有真正需要人的决定才进 review inbox**。
- 队列与 steering：排队 prompt、插入正在跑的 turn、插队、撤回。
- Session messaging（值得借鉴的边界设计）：
  - 只有显式 `@session[...]` 或 agent 自己 `start_session` 才连接；未连接互相不可见。
  - 工具：`list_sessions` / `read_session` / `send_session_message` / `read_session_message` / `start_session`。
  - 投递语义按目标状态：空闲立即起 turn；支持中途输入的 agent 在下一步读；否则挂起到下个 turn 边界，最多 5 分钟；TUI 只读。
  - 防循环：30 条突发后每 2 秒 1 条；相同内容 30 秒去重；中继链最多 24 跳；5 分钟内互相 12 条触发 ping-pong breaker。
  - 消息本地 JSONL 存 90 天，不上传。

### 4.3 定时与目标

- Automations：Repeat / Once；预设或本地 5 字段 cron；最小间隔 10 分钟；每次 run **继续 automation 自己的 session**；只在应用运行时触发，错过就跳过，进 Needs attention；连续失败 3 次也进 Needs attention；暂停 14 天自动归档。
- Goals：`/goal` + 完成条件，agent 自判是否达成。Goal room 有阶段：Aligning → Review/Confirm start → Running（任务图、关键路径）→ Needs you（只有范围/安全/权限/不可逆才打断）→ Acceptance（每个节点带产物、验证、执行记录）。
- 35 平台 / 60+ 工具、无需 API Key 的实时数据；Space Apps。

### 4.4 社区信号

- 正面：Bot 分派 + review inbox 被反复提到，是“多 agent 不失控”的关键。
- 风险：审批疲劳（手机上一直点 yes）、工具权限过宽、产品很新。
- 启示：**“需要你”必须是一个明确收件箱，且默认最小权限**。lemonade 的 SuperBot 应输出“唯一 pending 决定”，而不是通知流。

## 4. T3 Code

### 4.1 信息架构

- 开源控制面（MIT），本地 server 驱动已安装的 coding agent，桌面 / Web / 手机共用。
- 分层清晰：**Project**（文件夹，可为单仓库 / 多仓库目录）→ **Workspace**（主 checkout 或新 worktree）→ **Thread**（一个任务的持久对话）→ **Turn**（一次往返）→ **Checkpoint**（每轮前后的隐藏 Git ref，可回滚对话或文件）。
- 每个任务一个 thread；需要隔离时选 New worktree，得到独立分支与目录；共享 checkout 的 thread 共享分支，运行期间阻止切分支。
- 多仓库项目：一个 thread 可为每个选中仓库各建一个 worktree；非仓库文件以链接方式共享。

### 4.2 工程细节

- 权限模式按 thread 设置：Supervised / Auto-accept edits / Auto / Full access。
- 子代理分两类：T3-delegated（可选另一个 provider/model、独立 worktree、链接机器，有独立 composer）与 provider-native（只读，审批冒泡到父 thread）。
- Worktree 设置：分支命名前缀、submodules 策略、sparse checkout、worktree 存放路径、APFS CoW 快速 checkout、自动清理（按不活跃天数 / 已合并 PR / 已归档 thread，且保护有本地改动与共享 worktree 的目录）。
- 对话中可中途切模型，或把任务从 Claude Code 交给 Codex，上下文不丢。
- 性能被当作功能：掉帧视为 bug。

### 4.3 对 lemonade 的意义

T3 Code 把“worktree 是执行现场”做得最干净：thread 不承载分支，workspace 承载分支；每个编码任务都能一眼看到自己在哪个 worktree。lemonade 的编码会话必须显式展示 worktree（分支、base ref、目录、diff），而非把它藏在设置里。同时它的自动清理与本地改动保护可直接作为 lemonade 的清理策略基线。

## 5. 能力对照

| 能力 | Paseo | Orca | Mira | T3 Code | lemonade v2.0 目标 |
|---|---|---|---|---|---|
| 多 agent 并行 | ✅ worktree | ✅ worktree | ✅ worktree | ✅ thread + worktree | ✅ 工单级多根工作区 |
| 会话为中心 / 工作区为中心 | 工作区 | worktree | session | thread + workspace | **目标工单为中心，工作区与会话是执行资源** |
| worktree 可见性 | ✅ 隔离选择 | ✅ 生命周期 | ✅ 每会话可选 | ✅ 每 thread 显式分支/目录 | ✅ 编码会话必显 worktree |
| 跨机 | ✅ daemon + relay | ✅ SSH / remote server | ✅ 团队云空间 | ✅ 本地 server + T3 Connect | ✅ 局域网/Tailscale/中继 + SSH 首装 |
| 移动端 | ✅ 全功能原生 | ✅ 伴侣 | ✅ | ✅ | ✅ 查看/审批/发目标 |
| 结构化 transcript | ✅ | ✅ | ✅ | ✅ | ✅ 分页 + 真实时间 + 工具配对 |
| 运行中接管 | 部分 | 部分 | 部分 | 切模型/交接 | ✅ 显式 `takeover` + 单写者栅栏 |
| 会话间消息 | ✅ 编排 | ✅ orchestration | ✅ 显式连接 + 防循环 | ✅ 子代理委派 | ✅ 仅 bot 可读其他会话分析 |
| 定时任务 | ✅ schedule + heartbeat | ✅ automation + precheck | ✅ automation + goal | ❌ 弱 | ✅ **统一 Schedule，0-token / LLM 双执行器** |
| 目标 / 验收闭环 | 弱 | 中（PR 为中心） | ✅ Goal room | 中（thread 为中心） | ✅ 工单 + 完成标准 + 证据验收 |
| 0 账号 | ✅ | 本地可 | ❌ 需登录 | ✅ 本地 | ✅ |
| 0-token 定时任务 | ❌ | 仅 precheck | ❌ | ❌ | ✅ 一等公民 |
| 模型密钥管理 | 用本机 | 用本机 + 账号切换 | 自有额度 | 用本机 | ❌ 不管理，只读上报 |

## 6. 结论：lemonade 的三个空位

1. **目标 vs 会话**：三家都以 session / worktree 为第一公民，用户要自己记住“我为什么要跑这些”。lemonade 以 Ticket 为目标容器，会话可换、可并行、可失败重试，目标不消失。
2. **定时任务的成本与安全**：三家定时任务都等于“起一个 agent 花 token”。大量日常任务（拉依赖、跑测试、清理 worktree、健康检查、生成快照）根本不需要 LLM。lemonade 把 **0-token 确定性任务**做成与 LLM 任务并列的一等公民，并让前者可以当后者的 precheck / 触发器。
3. **监督者而非面板**：Paseo 被嫌 feature creep，Orca 被嫌臃肿，Mira 用 Bot 解决但带来审批疲劳。lemonade 的 SuperBot 只暴露“目标、进展、风险、唯一下一步”，技术细节折叠。

## 7. 直接借鉴清单

| 来源 | 借鉴点 | 在 lemonade 的落点 |
|---|---|---|
| Paseo | workspace 是稳定容器，session 是里面跑的东西 | WorkspaceSpec + Session 分层 |
| Paseo | schedule vs heartbeat 语义区分 | LLM 任务的 `fresh` / `reuse` / `heartbeat` 会话策略 |
| Paseo | `nextRunAt` 用 UTC 瞬时 + IANA 时区 | Schedule 触发器模型 |
| Orca | precheck 命令 + skipped_precheck | 0-token guard 同时服务两种任务 |
| Orca | missed-run grace / reuse-session / extra args 白名单 | Schedule 运行策略 |
| Orca | 任务生命周期 Create→Work→Review→Ship | Ticket 里程碑 + 交付 |
| Orca | usage / 账号只读可见 | 节点能力上报（不管理密钥） |
| Mira | 只有显式连接才可互相读消息 | SessionLink 显式授权 |
| Mira | 防循环限额（突发、链深、ping-pong） | 会话消息与 SuperBot 派发限额 |
| Mira | “只有需要你的决定才进收件箱” | SuperBot pending decision |
| Mira | Goal room 的 Aligning→Running→Acceptance | Ticket + Attempt + Delivery |
| 三家反例 | 功能膨胀、会话过多失控、审批疲劳 | 三入口 IA、单执行器 chip、唯一 pending |
| T3 Code | thread / workspace 分层，每编码任务显式 worktree | 编码会话必显分支、base ref、目录、diff；自动清理保护本地改动 |
| T3 Code | 权限模式按 thread、checkpoint 可回滚 | 会话权限模式 + 工单级检查点 |

## 8. 来源

- https://paseo.sh/ 、https://paseo.sh/docs 、/docs/workspaces 、/docs/schedules 、/docs/orchestration
- https://github.com/getpaseo/paseo
- https://orca.dev/ 、https://orca.dev/docs 、/docs/cli/automations 、/docs/model/worktrees 、/docs/agents/supported
- https://github.com/stablyai/orca
- https://mira.pro/ 、/docs/concepts 、/docs/sessions 、/docs/messaging 、/docs/orchestrate 、/docs/branches
- https://t3.codes/docs 、/docs/thread-sidebar 、/docs/project-settings 、/docs/subagents 、/docs/multi-repo-projects
- Reddit：r/PiCodingAgent、r/ClaudeCode、r/opencode 相关讨论
- Hacker News：item 49606211
