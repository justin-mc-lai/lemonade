# superbot-goal-intake 规格校验输出

- 日期：2026-12-18
- Change：`superbot-goal-intake`
- 阶段：规格产出及七轮独立 review 返修（终审 PASS，已冻结哈希并按自动化流程记录自动批准；未实现、未进入实现验证、未发布）。

## 命令与真实输出

### `openspec validate superbot-goal-intake --strict`

```text
Change 'superbot-goal-intake' is valid
```

- exit code：0
- 原始输出文件：`docs/app/verification/superbot-goal-intake/spec-validate.txt`

### `python3 scripts/openspec_gate.py --repo . --no-validate`

```text
lemonade openspec gate passed
```

- exit code：0
- 原始输出文件：`docs/app/verification/superbot-goal-intake/spec-gate.txt`

## Roadmap 与批准记录说明

- `docs/app/roadmap.md` change 10 行在第七轮终审 PASS 后由 `planned` 更新为 `approved`。
- `openspec/approvals/superbot-goal-intake.tsv` 已记录 `plan_review` 与 `auto_approve` 两行，均为 `mode=automated`、`human_approved=false`、`verifier=a963fcf681603fdaf`、`conclusion=PASS`，绑定冻结哈希 `dd3eee70661462a032cd9834149e987ddefb62938ff9434b3b278e34d684d95e`；不写 `human_approve`，不伪造人工批准或人工签名。
- gate 在上述 roadmap/approval 写入后重新运行并真实通过，输出见 `spec-gate.txt`；本阶段未归档 change、未合并 main、未做生产发布。

## 规格规模

- Requirement 数：14
- Scenario 数：66
- 冻结契约哈希（`sha256_change` 算法，排除 `tasks.md` 与 `.openspec.yaml`，输入 `README.md`/`design.md`/`proposal.md`/`specs/superbot-goal-intake/spec.md`）：`dd3eee70661462a032cd9834149e987ddefb62938ff9434b3b278e34d684d95e`
- 第七轮终审 PASS 后已冻结并写入 approvals。
- 对齐矩阵覆盖检查：14 个 requirement 名称全部出现在 `prd-traceability.md`，missing=[]；requirement 首个正文段落最长 473（<500，strict validate 约束）；scenario 无重名。

## 独立规格评审与返修记录

### 首轮（verifier subagent `a321cd588a033ad4b`）

- verdict：`REQUEST_CHANGES`（1 blocker / 6 major / 13 minor）。
- 已返修：
  - blocker：移动端目标写路由与 change 9 冻结“移动端 MUST NOT 创建工单、启动或替换会话”及既有 `POST /api/superbot/goals` out-of-scope E2E 期望冲突；选择不改 change 9，移动端改为只读展示进展、草案与提醒并保留写拒绝，PRD §6.1.1 移动端输入冲突记录于对齐矩阵。
  - major：状态机（等待审批保持 active，prompt 失败 active→paused 后由替换恢复，替换进行中 Goal 状态不变，终态旧 Attempt 拒绝）；新增必需 `superbot_actions` 持久化完整签名信封与确定性 action/command ID，结果未知先对账/原样重放，仅节点权威终态失败后合法取消 queued Attempt 并由新 Attempt/代次重试；替换时旧会话已 `exited`/`failed`/`not_found` 或在 `session.stop` 返回 `invalid_state` 时经权威读确认已终态视为已停止；明确空/省略 `allowed_nodes` 解析为提交设备授权范围内全部 active 节点并写入 Ticket AllowedNodes；草案严格拒绝未知/Provider/API Key/超界字段并补齐必填停止条件；草案不可信字段约束到请求与解析允许集合，请求预算/期限/停止条件为权威且不被放宽。
  - minor：迁移持久化版本可去重、active/`session_started` 提醒先于 prompt 结果、旧 Attempt 统一合法迁移 `cancelled` reason `replaced`、新会话等待审批算替换启动成功、draft/replace 确定性 command ID 公式、请求 `agent_preference` 字段、推送仅 8 字段投影、敏感哨兵场景排除用户原始目标原文、读请求节点范围可见性、`suggest`/`confirm_execute` MVP 同义与字段边界、跨节点替换向旧 Attempt 节点 stop、终态失败重试取消旧 queued Attempt 等。首轮返修后在 14 requirements / 49 scenarios 时 strict validate 与 gate 均 EXIT=0，哈希快照 `31ba000056be0d5bee057eaca162b60f6c74b96aa1a9cec448dee1b0cbcb5738`。

### 第二轮（verifier subagent `ad918c80556d0fb24`）

- verdict：`REQUEST_CHANGES`（1 blocker / 5 major / 7 minor）。
- 已返修：
  - blocker：confirm/start/replace 未复用 change 4 `workspace.resolve` / `workspace.lease.acquire` / `workspace.checkpoint`，未填 Attempt refs，且 `session.start` 使用空 Scenario 使 Agent 运行于 daemon cwd。修复为：不改 change 1–9 冻结 requirement/节点命令字段/proto/旧 Scenario 行为，节点运行时增补受管 `session.start` 可选 `lemonade_workspace` 绑定（draft 在 `workspace_root` 内隔离只读目录，attempt 复用已解析 ready worktree 并校验路径；仅节点本地注入 cwd，路径不回传，失败 `invalid_payload`/`invalid_state` 不回退 daemon cwd）；确认/启动/重试/替换顺序为 `workspace.resolve`→绑定 `session.start`→每仓库 `workspace.lease.acquire`→全部 lease active 后 Attempt running 并填 `workspace_resolution_ref`/`lease_refs`/`primary_session_id`→prompt 终态后 `workspace.checkpoint`；替换成功后旧 lease checkpoint/release(`abandoned`)/best-effort cleanup；明确 `session.start` 签名信封先持久化再提交与旧 Scenario 不变测试。
  - major：替换不得把 prompt `accepted` 当成功。修复为仅权威终态 `completed`+`waiting_input` 或 `waiting_approval`/`approval_id` 视为新会话启动成功，`accepted` 仅 pending；stop 已 accepted 也仅 pending，需终态或 `GetSession` 确认；旧会话已 `exited`/`failed`/`not_found` 或 `session.stop` 返回 `invalid_state` 经确认算已停止；正常完成路径纳入 scenario。
  - major：执行器接口无法签/持久化信封、缺 `GetSession`。重定义 `SuperBotExecutor`：`ExecutorDeviceID`、`PrepareCommand(input)→CommandEnvelope`、`SubmitCommand`、`GetCommandResult`、`GetSession`、`ListAgents`；控制面先事务持久化完整签名信封再提交并原样重放。
  - major：确定性 ID 缺 cleanup stop 与 replace stop-new。补全 `...:g<gen>:stop`、`...:replace:<seq>:stop-new` 及 release/cleanup/cp 等全部公式与 action kind 表，纳入对账与重放。
  - major：提醒 kind/seq/event_id 碰撞。新增 `reminder_kind`/`category`/`emission_key`/`seq`/`message_seq`；`event_id = evt_ + sha256(goal_id|reminder_kind|reason_code|seq)[:24]`，唯一 `(goal_id, emission_key)` 去重分配持久 seq；`approval_required`/`replace_failed` 不改 Goal 状态也分配 seq；同事务双提醒不同 seq 并有测试要求。
  - major：预算/期限“更宽”不可判定且校验与权威矛盾。改为请求设置 budget/deadline 时草案只能省略/为空或等值，任何不同值（宽/窄/更早/更晚）`goal_draft_invalid`；请求未设时采纳合法草案值；请求停止条件合并去重保序。
  - minor：窗口过期写命令边界映射 `command_expired`、读/凭证沿用 `request_expired`/`credential_expired` 并纳入词典；`selected_model_label` 明确默认模型 `id`、`selected_model_display_name` 仅显示；Ticket 确认使用合法 `open→ready→in_progress`；新 Attempt 先 queued 带 Slice 再 running；补齐 `repo_roots`/`milestones[{text}]`/clarification 独占/allowed_nodes 非空子集/autonomy 更窄者/消息 `space_label`/`occurred_at`；不可见读返回 `node_out_of_scope`；tasks 5.3 允许 test-only env 覆写 thread model label（`FAKE_CODEX_THREAD_MODEL_LABEL` 等）；替换无可用组合保留 Goal/旧状态、返回 `no_available_agent_model` 并写 `replace_failed` 提醒。
- 第二轮返修后重新运行 `openspec validate superbot-goal-intake --strict`（exit=0）与 `python3 scripts/openspec_gate.py --repo . --no-validate`（exit=0）；规格规模 14 requirements / 54 scenarios；哈希快照 `b7c52388f961ccfddd49ab57b94cbccede348b22962514d91092bb13de622052`（当时值）。

### 第三轮（verifier subagent `af7a9452cd2e808f1`）

- verdict：`REQUEST_CHANGES`（0 blocker / 4 major / 11 minor）。
- 已返修：
  - major 1：checkpoint 的 `EventCursor` 无可约定读取来源（`SessionView` 与节点 result 均无游标）。`SuperBotExecutor` 新增 `GetSessionCursor(ctx, spaceID, nodeID, sessionID)`，基于既有签名 `GetSnapshot(stream_id=session_id, session_id=session_id)`，要求 `stream_id` 匹配且 `snapshot_seq>0`，返回精确格式 `session:<session_id>:<snapshot_seq>`；checkpoint 必须使用该权威非空游标，缺失/0/失败不提交空或伪造检查点并按失败暂停；同步 spec 场景、tasks、E2E。
  - major 2：lease release/cleanup 的 epoch 契约冲突（`lease_not_active` 不带 epoch，`stale_lease`/过期未处理）。`SuperBotExecutor` 新增 `GetLease(ctx, spaceID, nodeID, leaseID)`，复用既有签名 `GetLease`；release 终态 completed/`lease_not_active`/`stale_lease` 或过期后一律 `GetLease` 取权威 state/epoch，仅 released/expired/revoked 且 worktree/repo/session/attempt 匹配才以 `lease.epoch` 提交 cleanup；仍 active、缺失或读取失败不清理保留；无 lease 的 resolved worktree 不 cleanup；同步 spec、tasks、E2E。
  - major 3：替换缺持久 in-flight 标记、并发栅栏与重启恢复。新增 `superbot_replacements` 持久意图表（含 `replace_seq`/`command_id`/phase/候选/provisional `new_attempt_id`/新引用/失败码等）与部分唯一索引 `UNIQUE(goal_id) WHERE status='in_progress'`；Goal `version` CAS；不同 `command_id` 并发替换返回 `invalid_state` 不递增 seq/不发动作；无可用组合事务递增 `replace_seq`/version、保持原状态、写 `replace_failed:<replace_seq>`、返回 `no_available_agent_model`；phase 机 `new_starting|new_ready|old_stopping|committing|committed|failed`；`control.Open` 与后续对账按 phase 恢复；同步 spec、tasks、E2E。
  - major 4：旧会话停止后旧 lease/checkpoint/最终提交失败时不得承诺回滚已停旧会话。旧停止权威确认后进入不可回滚 `committing`；阶段三旧 lease checkpoint/release/cleanup best-effort；最终本地提交事务幂等重试（重启/失败保持 committing，不重新 start/stop 或创建第二会话，不写成功提醒/不报告成功）；进入 `committing` 前失败才 stop-new/权威 epoch 释放清理新会话并保留仍存活旧状态；`old_stopping` 未终态按原 command ID 查询或原样重放原信封；同步 spec 场景、tasks、E2E。
  - minor 5–15 全部修复：`PrepareCommand` 输入加 `goalID`/`actor` 并明确显式 actor 签名（`Actor{Kind:"superbot",ID:goalID,DeviceID:ExecutorDeviceID}`、`SignerID=ExecutorDeviceID`，不用硬编码 device actor 的 `SignedCommand`）；tasks 4.5 动作 command ID 对齐精确公式 `sbot:<goal_id>:replace:<replace_seq>:resolve|start|lease:<repo_ordinal>|prompt|cp-new:<repo_ordinal>|stop-new|release-new:<repo_ordinal>|cleanup-new:<repo_ordinal>|cp-old:<repo_ordinal>|stop-old|release-old:<repo_ordinal>|cleanup-old:<repo_ordinal>`；`Goal.version` 每次已提交状态/语义变更递增，重复暂停用新版本 `goal_paused:<goal.version>` 产生不同 key/seq/event_id；confirm 事务写 `ticket_created:<ticket_id>` 提醒且重放唯一；候选要求模型标签非空且至少一个 `is_default=true`，取默认标签按 id 排序首个，无默认标签不可选；draft stop 后空目录清理/非空保留测试；移动端在线写返回 `unsupported_capability`、离线沿用 `offline_write_paused`；幂等改为完整签名 envelope 逐字节匹配，同 `command_id` 任一字段变化 `command_id_conflict`；`session_replace_failed` 仅用于无更具体映射的替换失败；读缺失目标返回 `not_found`（不沿用 change 8 `ticket_not_found`）；confirm 前预分配 `ticket_id`/`spec_id`/`attempt_id`/`crit_`/`ms_`，事务内直接插入并写 `ticket_created:<ticket_id>`，测试断言签发的 resolve/start 信封引用创建的 Ticket/Attempt/Spec ID。
- 第三轮返修后复跑：`openspec validate superbot-goal-intake --strict` exit=0、`python3 scripts/openspec_gate.py --repo . --no-validate` exit=0；规格规模 14 requirements / 60 scenarios；哈希快照 `e3d54dd5aa9a31e12eee0c8c84ff6dc649621b393a3f5092a83dab8134bb0228`（当时送审值）。

### 第四轮（verifier subagent `ad69f2f5b4fd67238`）

- verdict：`REQUEST_CHANGES`（0 blocker / 3 major / 5 minor）。
- 已返修：
  - major 1：`Attempt.WorkspaceResolutionRef` 写入时机矛盾（design 84/tasks 4.3 写 resolve 成功后立即写入，而 proposal/design 71/85/178/spec 139/143/tasks 4.4 要求仅 running 事务填写）。统一为：`resolve` 权威成功后只校验 `worktree_ids` 数与 distinct repo 一致并记录权威结果，不立即写 Attempt refs；`workspace_resolution_ref`/`lease_refs`/`primary_session_id` 仅在全部 lease active 后的同一个 running 事务写入，Attempt 保持 queued 时均为空；新增 resolve 成功但 start/lease 失败断言 queued 且 refs 为空；同步 design、tasks 4.3/4.4、proposal、spec 场景、traceability、E2E 计划。
  - major 2：`superbot_replacements` 主键把按 Goal 递增的 `replace_seq` 声明为全局单列 PK。改为 `PRIMARY KEY(goal_id, replace_seq)`（`replace_seq` 按 Goal 独立递增），同步 design、tasks 3.2/4.5、proposal、spec 场景、traceability，并加迁移测试断言两个 Goal 可同时 `replace_seq=1`。
  - major 3：`superbot_replacements.status` 生命周期未定义，终态不释放唯一栅栏。明确 `status` 取 `in_progress|committed|failed`：新意图行为 `in_progress`，最终提交事务置 `status='committed'`/`phase='committed'`；进入 `committing` 前失败写 `phase='failed'`/`failure_code`，清理新会话动作全部权威完成后置 `status='failed'`（清理未决保持 `status='in_progress'` 供恢复对账）；`committing` 保持 `in_progress`/`committing` 直至幂等提交成功；`committed`/`failed` 不匹配部分唯一索引，释放栅栏后同 Goal 用下一 `replace_seq` 再次替换；无可用组合或并发拒绝不建意图行；新增“终态替换意图释放栅栏且可再次替换”场景并同步 design、tasks、proposal、spec、traceability、恢复规则。
  - minor 1–5 全部修复：`SuperBotMessage` 形状补 `emission_key` 并注明它是持久去重键、不在推送 8 字段白名单/普通 UI 展示；spec 新增草案会话 `model_label` 不匹配场景并更新要求正文；新增请求省略 `repo_roots` 时草案提议 roots 仍按结构/上限/安全/唯一 primary 校验场景；明确 `starting` 重启若 `session.start` 已权威运行且标签匹配，用同一 `session_id` 继续持久化/提交缺失确定性 lease，全部 active 后同一 Attempt/Goal active，不起第二会话，lease 失败走清理暂停，标签不匹配停止会话并暂停（design/tasks 4.4/proposal/spec 场景/traceability/E2E）；design 写明主用户步骤、异常一键下一步与仅 1 个新概念（SuperBot 目标草案）。
- 第四轮返修后复跑：`openspec validate superbot-goal-intake --strict` exit=0、`python3 scripts/openspec_gate.py --repo . --no-validate` exit=0；规格规模 14 requirements / 63 scenarios；哈希快照 `29fde07a1ce8678a604647d8d406a683cb8a85a20b2ba448c09bcf05386972da`（当时送审值）。

### 第五轮（verifier subagent `a57015eb0f8b443a2`）

- verdict：`REQUEST_CHANGES`（0 blocker / 3 major / 6 minor）。
- 已返修：
  - major 1：design 确认建单段残留“`Attempt.WorkspaceResolutionRef` 在 resolve 成功后填写”，与统一后的“仅全部 lease active 的 running 事务写入”矛盾。删除残留并改为明确 resolve 成功不写 refs；resolve 成功仅校验 worktree_ids 数并记录权威结果；design E2E 也补该断言。
  - major 2：spec “显式允许节点校验”场景把空 `allowed_nodes` 判为 `invalid_payload`，与 requirement 正文、proposal/design/tasks/矩阵的“省略或空数组解析为全部授权 active 节点”矛盾。场景拆清为：省略或显式空数组 `[]` 解析全部授权 active 节点；显式非空列表含重复返回 `invalid_payload`，范围外/非 active 返回 `node_out_of_scope`；design 同步措辞（显式非空列表；空数组视为未指定）并补 E2E/tasks 覆盖。
  - major 3：design Goal 状态机缺 `paused → active` 迁移，但崩溃恢复路径要求 starting 初始 paused 后对账运行会话并置 active。状态机新增 `paused → active`（starting 重启对账确认原 session.start 已权威运行且标签匹配、同一 session_id 完成全部 lease active 并填 refs/写 session_started；不建第二会话），与恢复规则/spec/tasks 一致。
  - minor 1–6 全部修复：`approval_required:<prompt_action_id>` 改为 `approval_required:<prompt_command_id>`（明确为触发等待审批的 prompt 动作确定性 command_id）；traceability 当前阶段更新到第五轮、去掉“待第四轮独立复核”陈旧措辞并记录待第六轮；tasks 2.2 最终报告模板纳入第四轮、第五轮；tasks 3.1 明确请求省略/空 `repo_roots` 时草案提议 roots 仍按 1..16 项同结构/上限/安全/唯一 primary 校验并加检查；design 租约过期表述改为仅由节点启动/恢复 `Recover`/生命周期流程置 expired 并递增 epoch，`GetLease`/checkpoint/release 读取本身不实时触发过期；design 草案模型标签不匹配改为“不发送任何 prompt（草案或目标 prompt 均不发）、不生成草案”。
- 第五轮返修后复跑：`openspec validate superbot-goal-intake --strict` exit=0、`python3 scripts/openspec_gate.py --repo . --no-validate` exit=0；规格规模 14 requirements / 63 scenarios；哈希快照 `68a93b8f381e609eb16ae3a298f15295e54655c349227f38fa0337d457666be5`（仅为送审值，未冻结）。
### 第六轮（verifier subagent `ac27908c02049e3c7`）

- verdict：`REQUEST_CHANGES`（0 blocker / 2 major / 5 minor）。
- 已返修：
  - major 1：`tasks.md` 3.1 把显式 `repo_roots: []` 写成“省略或空 repo_roots”，与 design/spec/proposal“repo_roots 出现时 MUST 1..16 项、仅省略时草案可提议 roots”矛盾。统一为：显式空数组 `[]` 属于出现但非法，返回 `invalid_payload` 不按省略处理，仅省略时可草案提议 roots；design/spec/proposal/tasks/traceability 与 E2E 场景同步，并补“请求字段与仓库根校验”显式空数组断言及“请求未提供 repo_roots”场景限定为省略。
  - major 2：澄清暂停链路不可端到端实现与验证（无持久化/读取字段、无回答输入与恢复命令、已完成但无效草案无重试路径）。补齐：`SuperBotGoal.clarifications[]{question, answer?}`（非空 ≤2000 字节、最多 8 项），授权签名读返回 `clarifications[]`（不进入推送 8 字段），仅澄清响应追加问题并暂停 `goal_clarification_required`；`goal.retry` 载荷 `{goal_id, clarification_answer?}`，澄清暂停缺失/空白答案返回 `goal_clarification_required` 不新开 run，超界/未知字段/非澄清暂停附带答案返回 `invalid_payload`，有效答案写入最新未答条目并递增 `draft_run_seq` 以新确定性 draft start/prompt/stop ID 重跑（intake prompt 保留 raw_goal 并带 Q/A 上下文）；已完成但无效的 `goal_draft_invalid` 在确认原动作终态且无运行会话后可经 `goal.retry` 新 run 重试；design/proposal/tasks/spec/traceability/E2E 同步补测试。
  - minor 1–5：traceability 第 56 行陈旧轮次措辞更新至六轮返修、待第七轮；spec 27/proposal 13/tasks 3.1 将 allowed_nodes 措辞统一为“显式非空子集/显式非空列表（显式空数组 `[]` 视为未指定）”；design 52 改为启动 `model_label` 必须等于 `selected_model_label`（去掉“的 id”）；design 46/草案 roots 与 spec/tasks/proposal/traceability 明确草案 roots 必须精确匹配请求全五字段 `(repo_id,path_prefix,base_ref,role,purpose)`（含 primary 与 purpose）；design 127 移除模糊 renew 白名单并明确不自动 renew、目标/替换 prompt 有界超时默认 ≤10 分钟且严格短于节点默认 15 分钟 lease TTL、lease 过期/非 active 按 `GetLease` 权威 state/epoch 清理或暂停不伪造检查点，同步 tasks/spec/TTL 场景/E2E/traceability。

- 第六轮返修后复跑：`openspec validate superbot-goal-intake --strict` exit=0（`Change 'superbot-goal-intake' is valid`）、`python3 scripts/openspec_gate.py --repo . --no-validate` exit=0（`lemonade openspec gate passed`）；真实输出已覆盖写入 `spec-validate.txt`/`spec-gate.txt`；规格规模 14 requirements / 66 scenarios；对齐矩阵 missing=[]；哈希快照 `dd3eee70661462a032cd9834149e987ddefb62938ff9434b3b278e34d684d95e`（当时为送审值，未冻结）。

### 第七轮终审（verifier subagent `a963fcf681603fdaf`）

- verdict：`PASS`（0 blocker / 0 major / 3 minor）。
- 终审确认前六轮 blocker/major 已修复；3 个 minor 记录不阻断、不触发额外返修轮次：proposal 第 20 行 viewer 写码精度、design 第 147 行复用码清单未显式列 `role_denied`、spec 第 166-167 行启动失败条件未逐项映射稳定码名称。
- 终审报告：`docs/app/verification/superbot-goal-intake/spec-review-2026-12-18-final.md`。
- 冻结哈希：`dd3eee70661462a032cd9834149e987ddefb62938ff9434b3b278e34d684d95e`；冻结后重跑 strict validate/gate 均 EXIT=0，真实输出在 `spec-validate.txt`/`spec-gate.txt`。
- 已按 `mode=automated`、`human_approved=false` 写入 `plan_review` 与 `auto_approve` 行；不声称人工批准。
