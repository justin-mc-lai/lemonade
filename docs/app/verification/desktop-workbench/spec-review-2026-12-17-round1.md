# desktop-workbench 规格评审（2026-12-17 round 1）

- verdict: PASS
- reviewer id: verifier:6dd3e6bba0b0
- frozen spec sha256: `6dd3e6bba0b07758b1d28bb33c8e9b73edffe9d493c8b0e6a5893cb94fcf7eac`
- 阶段：规格冻结后独立终审；未批准、未实现、未修改 roadmap/approval/规格包；本评审只新建本报告文件。

## scope and inputs

仅审查冻结规格包与对齐材料，不审查实现代码，不新增任何流程门槛。输入：

- `openspec/changes/desktop-workbench/.openspec.yaml`
- `openspec/changes/desktop-workbench/README.md`
- `openspec/changes/desktop-workbench/proposal.md`
- `openspec/changes/desktop-workbench/design.md`
- `openspec/changes/desktop-workbench/tasks.md`
- `openspec/changes/desktop-workbench/specs/desktop-workbench/spec.md`（12 个 requirement，28 个 WHEN/THEN 场景）
- `docs/app/verification/desktop-workbench/prd-traceability.md`
- `docs/app/roadmap.md` change 5 行（L31）与极简体验/界面风格门槛（L39–48）
- `lemonade.md` §3.1/§3.2（L93–123）、§4（L124–134）、§5.9（L250–258）、§6.3（L347–358）、§6.6（L384–395）、§6.7（L397–410）、§6.10（L438–448）、§6.12（L506–515）、§6.13（L517–537）、§6.14（L539–549）、§7（L551–564）、§10 MVP（L673–689）
- `docs/app/architecture.md` §2.1（L74–89）、§4.1–4.3（L133–237）、§5.1–5.3（L239–272）、§7.1–7.5（L291–359）、§9（L417–435）、§10（L437–452）、§11（L454–471）
- `docs/app/decisions.tsv` D-012、D-014、D-022、D-026
- `docs/app/tech-stack.md` 推荐栈（L58–79）、BYOK/UX 实现约束（L81–112）、仓库与模块边界（L128–167）
- 评审风格基线：`docs/app/verification/worktree-isolation/spec-review-2026-12-17-round1.md`
- 契约对照：`openspec/changes/{core-protocol-and-edge-skeleton,relay-and-path-fallback,agent-adapters-and-existing-sessions,worktree-isolation}/specs/**/spec.md`、`internal/client/client.go`、`internal/runtime/session.go`、`proto/lemonade/v1/{node,control}.proto`

已确认：roadmap change 5 acceptance 的四项主行为（无登录首启、查看节点与会话、查看 diff、指令与审批）和 UX 门槛均映射到 requirement；PRD §6.7/§6.13/§6.14 的首屏四要素、统一状态、折叠诊断、颜色非唯一、≤2 步、零账号与 BYOK 边界均落入 spec 场景。无 Ticket/SuperBot/移动 UI/SSH 引导/生产发布范围蔓延；无 Provider/API Key/密钥读取路径；桌面只缓存视图、走 `internal/client` 签名读/命令，daemon 仍拥有会话、审批、事件与 worktree。spec 包未写死校验 hash、未写 `human_approve`、未声称人工签署：`tasks.md:7/12/13` 与 `prd-traceability.md:41/56` 只描述待生成流程并明确本规格阶段不改 roadmap、不建 approval。Wails 3.1 + React 19 + Vite + TS 与 D-012、tech-stack、架构 §10 一致；`frontend/` 与 `cmd/lemonade-desktop/` 当前不存在，符合新建最小结构的计划。

## findings

### blocker

无。

### major

无。

### minor

- **MIN-1 会话详情的终端流读取能力未在既有契约中定义。** `spec.md:49/54` 与 `design.md:70` 要求终端流经签名读请求从节点按需获取，但 change 1 `node-runtime/spec.md:169` 的签名读覆盖快照/会话/审批/命令结果/事件订阅，change 3 `agent-adapters/spec.md:139` 把 `terminal.output` 列为观察会话规范化事件类型，未定义独立文件树/终端读请求；`client.go` 现无 `GetDiff`/`GetFileTree`，`design.md:25` 仅把它们作为“需要时增加”的示例。建议实现阶段显式把这些只读方法定义为 `internal/client` 的扩展并沿用现有 `ReadRequest` 授权，不修改既有 RPC 行为；报告仅记录，不阻断规格。
- **MIN-2 连接路径枚举与 change 2 结果类型不一致。** `design.md:11` 给 `connection` 枚举 `direct_lan`、`tailscale`、`relay`、`offline`、`unknown`，而 `relay-and-path-fallback/specs/encrypted-transport/spec.md:159/181` 的结果类型为 `tailscale`、`lan`、`relay`。两份 spec 的用户词汇“局域网/经中继/离线”一致，但字段值建议改为 `lan` 或在 design 写明 `direct_lan` 到 `lan` 的映射，避免绑定层双份字典。
- **MIN-3 首屏四要素的数据来源未落任务。** `design.md:10` 说目标/进展/风险从控制面投影或会话/节点状态只读派生，但 `tasks.md:24` 的刷新读请求列举 `GetDirectorySnapshot` 与 session/agent/workspace/approval，未列工单投影来源；change 5 不实现 change 8 工单。建议在 4.x 任务中写明“无工单投影时为空状态、不伪造”，并在 E2E 覆盖该分支。当前 `spec.md:21/31` 已禁止伪造，安全意图保留，故仅提示。
- **MIN-4 PRD §6.7 的多标签/添加设备/浏览器预览未列入本 change 验收。** `lemonade.md:406–408` 列出目标工单、里程碑、WorkspaceSpec、Attempt、节点管理、添加节点与浏览器预览；`prd-traceability.md:53–55` 和 `proposal.md:16` 已明确这些落 change 7/8 或后续版本，roadmap change 5 验收也未要求。建议后续 PRD 基线同步时更新 §6.7 或继续保留排除说明；不影响本 change 规格通过。

## required fixes for blocker/major

无。以上 4 项为 minor，按本轮评审规则不阻断、不触发额外返修轮次。

## evidence commands and outputs

在 `/Users/hainagou-laikunqi/Developer/personal/lemonade` 重跑：

```text
$ openspec validate desktop-workbench --strict
Change 'desktop-workbench' is valid
exit=0

$ python3 scripts/openspec_gate.py --repo . --no-validate
lemonade openspec gate passed
exit=0

$ python3 scripts/openspec_gate.py --repo .
lemonade openspec gate passed
exit=0

$ python3 -c "import sys; sys.path.insert(0,'scripts'); import openspec_gate as g; from pathlib import Path; h=g.sha256_change(Path('openspec/changes/desktop-workbench')); print(h, 'verifier:'+h[:12])"
6dd3e6bba0b07758b1d28bb33c8e9b73edffe9d493c8b0e6a5893cb94fcf7eac verifier:6dd3e6bba0b0
exit=0
```

门禁通过时 roadmap change 5 仍为 `planned`，无 roadmap 状态变更、无 approval 记录写入、无契约 hash 落盘；报告按约束只新增本文件。
