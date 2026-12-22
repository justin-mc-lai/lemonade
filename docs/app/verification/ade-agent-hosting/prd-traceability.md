# ade-agent-hosting PRD / roadmap / spec 对齐矩阵（2026-12-22）

- 范围：方案 A 一级信息架构 + 会话与执行位置漂移行业共识补齐。
- 需求来源：`docs/app/prd-ade-v2.md`（v2.0 完整 PRD）、`docs/app/roadmap.md` change 13、用户 2026-12-22 授权记录。
- 规格位置：`openspec/changes/ade-agent-hosting/{proposal.md,design.md,tasks.md,README.md,specs/*/spec.md}`。
- 对齐结论：规格层已闭环；实现证据层按新判据仍待 P3–P8 采集，不把旧三入口证据当作新判据通过。

## 逐条对齐

| # | 来源要求 | 规格落点 | 验收/证据判据 | 当前证据状态 |
|---|---|---|---|---|
| 1 | PRD §4.2 / §8.1：会话与工作区分离，双列「选定工作区 / 实际执行位置」，所有会话视图 + 工作区挂列会话 | `ade-session-runtime`「会话工作区引用字段」「会话工作区绑定三态与漂移事件」；`ade-read-model`「工作区聚合读模型」「会话双列工作区摘要与位置状态」；`desktop-ade-workbench`「方案 A 的一级信息架构与首屏」「会话位置三态与显式恢复交互」 | 会话列表与详情同时显示双列摘要、三态徽标、最后确认时间；工作区按有效执行位置分组挂列会话，位置不可信会话单独只读 | 原型 `docs/app/prototypes/v1-command-deck.html`（`?sess=S-71`、`?view=sessions`、`?view=workspace`）；生产实现待 7.1/7.5 |
| 2 | PRD §4.2：会话工作区绑定不静默改写；行业共识六类漂移 | `ade-session-runtime`「会话工作区引用字段」「会话工作区绑定字段」「会话工作区绑定三态与漂移事件」「节点拥有的工作区与隔离边界」；`design.md`「会话工作区绑定与漂移栅栏」 | `requested_workspace_ref`、`execution_workspace_ref`、`workspace_binding` 字段齐备；`bound/stale/rebind` 状态机；六类漂移原因与事件、稳定错误码齐备 | 规格完成；实现待 3.1 |
| 3 | 用户授权：stale 只读且写命令在 Driver 调用前拒绝，显式重绑/分叉，不自动迁移 | `ade-session-runtime`「写命令的漂移前置栅栏」「工作区复核与显式重绑/分叉」「运行中已有会话接管预检与安全边界」；`superbot-executor-routing`「工作区漂移时的下发栅栏与暂停」 | `workspace.verify`、`session.rebind_workspace`、`session.fork`；generation 前置条件；stale 时 Driver 调用次数为 0；接管与 SuperBot 下发遇漂移暂停 | 原型确认层与禁用态；实现待 3.1/4.1/6.2 |
| 4 | 行业共识：接管采用 epoch + workspace_generation 双栅栏，旧命令/审批/回调失效 | `ade-session-runtime`「运行中已有会话接管预检与安全边界」「运行中已有会话接管执行与上下文连续」；`design.md` 接管流程 | `expected_workspace_generation` 必检；成功后 `control_epoch+1` 与 `workspace_generation+1`；旧 generation 命令被拒 | 既有 Codex 接管证据 `takeover-codex-app-server.json` 仅覆盖 epoch；generation 用例待 4.1/8.2 |
| 5 | 行业共识：工作区绑定变化进入 transcript 系统条目，保证历史连续可追溯 | `session-transcript`「工作区绑定变化的系统条目」 | 漂移与重绑记录 `system_notice`/`status` 条目，含 generation 和用户可读原因；不作为标题或注入 prompt | 实现待 7.4 |
| 6 | 读模型与订阅：双列摘要、漂移事件、聚合键含 generation、不可信会话不挂执行位置 | `ade-read-model`「工作区聚合读模型」「多机实时订阅替代轮询」「聚合一致性与节点恢复」 | 订阅携带 `workspace.binding.*` 事件；`(node_id, session_id/incarnation_id, epoch, workspace_generation)` 关联；收到漂移事件即时禁用写控件 | 实现待 5.2/5.3/7.5 |
| 7 | 用户授权：方案 A 的 5 入口 IA、右栏随 bot/会话切换、三态与显式恢复 UI、高风险确认 | `desktop-ade-workbench`「方案 A 的一级信息架构与首屏」「会话位置三态与显式恢复交互」；`design.md`「桌面 UI 信息架构与无死入口」；`docs/app/prd-ade-v2.md` §8.1；`docs/app/roadmap.md` change 13 | 1440×980 5 入口可见；右栏上下文切换；stale 暂停条与写控件禁用；取消/Escape 无命令、焦点返回 | 原型通过 headless Chrome 截图与 `node --check`；生产 UI 待 7.1/7.4/7.6 重跑 |
| 8 | 用户授权：supersede 三入口 IA、禁用词收窄条款与 tasks 7.1/7.6、最终矩阵 #8/#9 旧判据 | `proposal.md` What Changes；`design.md` 旧条款替代表；`desktop-ade-workbench` Purpose 与「旧条款替代与真实验收证据」；`tasks.md` 头部修订说明；`docs/app/roadmap.md` ADE 规格替代说明 | 禁用 Provider/API Key/密钥/密码/协议/租约/worktree/内部 ID/原生绝对路径/原始错误码；允许会话 ID、分支、diff、占用与折叠诊断中的内部版本和脱敏位置摘要 | 原型禁用词扫描 0 命中；旧 `ui-*.png`、`ui-browser.log`、`ui-source-scan.txt` 按旧判据采集，不再作为新判据 PASS 证据 |
| 9 | roadmap change 13：主流程 ≤3 用户步骤，异常路径一键下一步，0 账号，0 Provider/API Key 入口 | `tasks.md` P0–P8；`design.md` 分阶段门禁 | 漂移恢复到「重新确认位置 / 另开新会话」一键下一步；接管与重绑为高风险安全确认，不计入折叠步数 | 规格完成；实现待 P7/P8 |
| 10 | P8 真实验收：五类漂移场景，fixture 与真实证据分开 | `tasks.md` 8.2/8.3 与最终验收矩阵 #10；`design.md` P8 门禁 | 位置被清理、路径被改名、分支被切、占用过期、跨节点重连逐项给稳定错误码、Driver 调用次数为 0、UI 下一步与 `drift-*` 证据 | 待实现与采集；禁止用 mock 充数 |

## 旧证据处置

- `docs/app/verification/ade-agent-hosting/ui-*.png`、`ui-browser.log`、`ui-source-scan.txt`：对应旧三入口 IA 与旧禁用词口径，本修订后只作为历史记录。tasks.md 7.1 与 7.6 已改为未勾选，实现阶段必须按方案 A 与三态位置判据重跑并更新证据。
- `cli-baseline.*`、`performance-*`、`takeover-codex-app-server.json`、`go-test*.log`、`openspec-*.log`：不受本次 IA/词汇修订影响，仍在各自范围有效；接管证据需补 generation 栅栏用例。

## 门禁与审批

- 静态校验：`openspec validate ade-agent-hosting --strict`、`openspec validate --all --strict`、`python3 scripts/openspec_gate.py --repo .`（原始输出见本目录 `openspec-validate-change.log`、`openspec-validate-all.log`、`openspec-gate.log` 的本轮更新）。
- 个人自动评审流已完成：独立 verifier `verifier:ade1222-drift-01` 首轮 PASS，修掉 2 条 major 与 minor 后收口复核 PASS；最终契约哈希 `dd9d89da48c858460c6051b5c867a7fcf4392628689adf0abf972bfe22bf19ff`。`openspec/approvals/ade-agent-hosting.tsv` 已追加 `plan_review` 与 `auto_approve` 两行（`mode=automated`、`human_approved=false`），证据 `docs/app/verification/ade-agent-hosting/spec-review-2026-12-22-drift.md`；未写 `human_approve`，旧行未改，不取得归档或发布授权。
