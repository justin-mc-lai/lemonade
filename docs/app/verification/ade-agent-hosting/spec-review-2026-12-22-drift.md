# ade-agent-hosting 方案 A + 工作区漂移规格评审（2026-12-22）

- 评审人：`verifier:ade1222-drift-01`
- 对象：`openspec/changes/ade-agent-hosting`
- 最终契约哈希：`dd9d89da48c858460c6051b5c867a7fcf4392628689adf0abf972bfe22bf19ff`
- 哈希算法：`scripts/openspec_gate.py::sha256_change`，排除 `tasks.md`、`.openspec.yaml`
- 结论：**PASS**。允许按个人自动评审流追加 `plan_review` 与 `auto_approve`；不写 `human_approve`，不授权实现终验、归档、合并或发布。

## 评审过程

1. 首轮只读评审冻结契约 `1365b916ab2603fca39641779e32f5681c5c1a3434767ca80454d5fb8713dc7a`：结论 PASS；blocker 0、major 2、minor 编号 3–7。
2. 写入者只按 major/minor 建议做最小修复，不扩范围；随后重跑三项静态校验。
3. 同一 verifier 对返修后的最终契约做只读收口复核：结论 PASS；新增 blocker 0、major 0、minor 0；最终哈希与写入者实测一致。

## 校验命令与结果

| 命令 | 结果 |
| --- | --- |
| `openspec validate ade-agent-hosting --strict` | `Change 'ade-agent-hosting' is valid`；`exit=0` |
| `openspec validate --all --strict` | `Totals: 12 passed, 0 failed (12 items)`；`exit=0` |
| `python3 scripts/openspec_gate.py --repo .` | `lemonade openspec gate passed`；`exit=0` |
| `sha256_change(openspec/changes/ade-agent-hosting)` | `dd9d89da48c858460c6051b5c867a7fcf4392628689adf0abf972bfe22bf19ff` |

原始输出：`openspec-validate-change.log`、`openspec-validate-all.log`、`openspec-gate.log`。日志位于 `docs/app/verification/ade-agent-hosting/`。

## 首轮 Major 修复核验

- Major 1：方案 A 5 入口与「定时任务」真实 Schedule/Run 只读列表条件已对齐；`desktop-ade-workbench/spec.md`、`design.md`、`tasks.md` 不再同时要求 5 入口和移除未实现定时任务入口；未实现创建/触发/调度控件不出现，深层入口显示未接入 + 返回/下一步。
- Major 2：D1–D6 稳定错误码对照、占用/租约过期、跨节点重连、仓库集合/跨工作区引用漂移场景已补齐；断言稳定错误码、Driver 调用次数为 0、`stale` 只读和「重新确认位置 / 另开新会话」下一步。

## Minor 处置

- 已修复：design 状态机命名收敛为 `bound → stale → rebind → bound(N+1)` / `forked`；对齐矩阵引用真实 Requirement 标题；PRD 旧 IA 词改为方案 A 5 入口；三份日志补 `exit=0`；显式恢复收敛为 rebind + fork 两条路径。
- 残留非阻断：`design.md` 一处仍把 `fork` 写成 `session.rebind_workspace` 的 mode，而权威 spec 已收敛为 rebind 两 mode + `session.fork`。verifier 判定不阻断，冻结后不改；实现前可按文字一致性顺手修正。

## 结论

方案 A 5 入口、双列「选定工作区 / 实际执行位置」、显式 supersede 三入口 IA 与禁用词收窄条款、tasks 7.1/7.6 和最终矩阵 #8/#9 旧判据处置一致落地。工作区漂移六类原因、三态绑定、generation 前置栅栏、稳定错误码、`workspace.verify` / `rebind_workspace` / `fork`、stale 只读且 Driver 调用前拒绝、接管双栅栏、SuperBot 漂移不回退、transcript 系统条目、读模型双列与订阅事件均已闭环。

P0–P8 与最终验收矩阵 #10 的五项真实漂移场景一致。旧 change 3/12 目录与 approvals 旧行未改，roadmap 仍为 `planned`，未伪造 `human_approve`。最终契约哈希与当前工作树一致，可用 `verifier:ade1222-drift-01` 写入自动审批行。
