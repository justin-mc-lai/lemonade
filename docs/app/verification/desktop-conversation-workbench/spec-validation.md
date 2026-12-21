# desktop-conversation-workbench 规格校验输出

- 日期：2026-12-21
- Change：`desktop-conversation-workbench`
- 阶段：规格产出、独立 review 返修（round 1 → round 2 → round 3 PASS）与自动批准写入（`mode=automated; human_approved=false`）；实现阶段按 `tasks.md` 推进。

## 命令与真实输出

### `openspec validate desktop-conversation-workbench --strict`

```text
Change 'desktop-conversation-workbench' is valid
```

- exit code：0
- 原始输出文件：`docs/app/verification/desktop-conversation-workbench/spec-validate.txt`

### `python3 scripts/openspec_gate.py --repo . --no-validate`

```text
lemonade openspec gate passed
```

- exit code：0
- 原始输出文件：`docs/app/verification/desktop-conversation-workbench/spec-gate.txt`

## 规格规模与哈希

- Requirement 数：11
- Scenario 数：34
- Requirement 首个正文段落最长 497 字符（<500，strict validate 约束），scenario 无重名。
- 对齐矩阵 `prd-traceability.md` 列出 11/11 个当前 spec 精确 requirement 名称，按名称集合 missing=[]。
- 冻结契约哈希（`scripts/openspec_gate.py::sha256_change`，排除 `tasks.md` 与 `.openspec.yaml`，输入 `README.md`/`design.md`/`proposal.md`/`specs/desktop-conversation-workbench/spec.md`）：
  - round 1 送审值：`c16f72ddc27733bffb43fe7b487f91035501889d1f158871dd8bbc2e1b0df1c0`
  - round 2 送审值：`faaf6f36d2981cbb5ed2e5af78e81c8bd83d614f085014879e403dda4da8802f`
  - round 3 送审与冻结值：`2a952f8dd4dc29cbe6f8cd38b87f0dcec07667e6889756aa0e5c3ccbb67742ff`（round 3 verifier 评审 PASS，批准记录与 roadmap 已按该哈希写入）

## 独立规格评审轮次

### Round 1（`docs/app/verification/desktop-conversation-workbench/spec-review-2026-12-21-final.md`）

- Verdict：`REQUEST_CHANGES`（Blocker 2 / Major 6 / Minor 6）。
- 已返修：去重改为逐受管会话签名 `GetSession` 读 `observed_source`/`native_session_ref` 失败保守不隐藏；`start_session`/`import_session` 节点分配 `workspace_root/sessions/<spaceShort>/<commandID>` 0700 隔离目录并拒绝调用方 cwd；工单 attempt→snapshot 审批聚合与 `ah_` 动作句柄；五类真实证据不泄露 RepoID；证据读失败不吞错；key 绑定与未知 key 404；重试递增 `retry` 生成新命令 ID；`ResolveAgentNode`/`ResolveObservedSessionNode`/`ResolveSessionNode`；模型 ID 与显示名分离；UX 验收指标与 roadmap 第 12 行；per-adapter errors → `session_notices`；observed 详情 200 安全失败视图。

### Round 2（`docs/app/verification/desktop-conversation-workbench/spec-review-2026-12-21-r2-final.md`）

- Verdict：`REQUEST_CHANGES`（头部计数 Blocker 1 / Major 2 / Minor 2；正文剩余 2 Major + 2 Minor，无 Blocker 条目）。
- 已返修：
  - Major 1：折叠诊断允许字段改为不含资产测试禁用词的用户文案（连接状态、最近刷新时间、原因说明、设备指纹短摘要、工作区计数摘要），`Diagnostics.ProtocolStatus` 仅映射“连接状态正常/异常”；design/spec 注明 `superbot_ui_test.go` 与 `ssh_bootstrap_test.go` 对 `src/`/`assets/` 的禁用词约束（`协议`、`密钥`、`provider`、`worktree`、`node_id` 等）。
  - Major 2：创建 `docs/app/verification/desktop-conversation-workbench/verification.md`（真实 CLI 基线命令、真实本地 Space/节点启动、真实 Codex 受管路径、未登录阻塞判据、浏览器 CDP 检查、Go/Wails/mod/e2e 命令与证据路径）；填写本文件机器校验输出、规模、哈希与评审轮次。
  - Minor 1：`prd-traceability.md` 计数改为“11/11”。
  - Minor 2：design“既有测试替身迁移边界”写明 `fakeTicketControl` 扩展支持 `ticket_list`/`attempt` 读并保留无 key 兼容、`new_ticket` 与 `goal-next` 精确 JS 片段。

### Round 3（`docs/app/verification/desktop-conversation-workbench/spec-review-2026-12-21-r3-final.md`）

- Verdict：`PASS`（Blocker 0 / Major 0 / Minor 2，非阻断）。
- verifier：`verifier:dcw-r3-559e6200`。
- 冻结哈希：`2a952f8dd4dc29cbe6f8cd38b87f0dcec07667e6889756aa0e5c3ccbb67742ff`。
- round 2 的 2 Major + 2 Minor 全部闭环；剩余 Minor 为实现阶段收敛项：诊断原始英文值映射为中文用户文案、HTTP 拒绝客户端 `node_id` 与 `session.restore` 接入 `resolveSuperbotScenario`。

## 批准记录说明

- `openspec/approvals/desktop-conversation-workbench.tsv` 已写入 `plan_review` 与 `auto_approve` 两行（ts `2026-12-21T06:10:00Z`，operator `verifier:dcw-r3-559e6200`，hash `2a952f8dd4dc29cbe6f8cd38b87f0dcec07667e6889756aa0e5c3ccbb67742ff`，validate `PASS (strict)`，note `mode=automated; human_approved=false; verifier=dcw-r3-559e6200; conclusion=PASS; spec_set_sha256=2a952f8d...`）。
- `docs/app/roadmap.md` 第 12 行 `desktop-conversation-workbench` 已由 `planned` 更新为 `approved`。
- 批准写入后复跑 `openspec validate desktop-conversation-workbench --strict` 与 `python3 scripts/openspec_gate.py --repo . --no-validate` 均 EXIT=0，输出见 `spec-validate.txt` 与 `spec-gate.txt`。
- 未归档 change、未合并 main、未做生产发布；未伪造人工批准或人工签名。
