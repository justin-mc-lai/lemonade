# Design

## 先定数据形状

本 change 把 SuperBot 目标入口放在控制面：控制面拥有目标、草案、状态、提醒、授权与审计；节点 daemon 继续拥有进程、会话、审批、事件与 worktree；节点 Agent CLI 继续拥有模型 Provider 与凭据。依赖方向是：签名目标命令 → 控制面目标记录 → 注入的节点执行器（签名读/命令） → 节点权威结果 → 控制面状态与提醒 → 客户端签名读刷新。节点执行器不能绕过节点目录授权，控制面不能直接修改节点会话状态。移动端沿用 change 9 冻结边界，只读 SuperBot 目标、草案与提醒，不提供目标写路由（在线时 `POST /api/superbot/goals` 等仍返回 `unsupported_capability`，离线沿用 change 9 的 `offline_write_paused`）。

```text
SuperBotGoalRequest {
  raw_goal, title?, allowed_nodes?[], repo_roots?[{repo_id, path_prefix, base_ref, role, purpose}],
  agent_preference?, budget?, deadline?, stop_conditions?[],
  autonomy_level?  // "suggest" | "confirm_execute"，默认 confirm_execute
}

SuperBotDraft {
  title, structured_goal{summary, constraints[], deliverables[]},
  acceptance_criteria[{text, verified_by}], milestones[{text}],
  workspace_spec{roots[{repo_id, path_prefix, base_ref, role, purpose}]},
  allowed_nodes[], agent_preference?, autonomy_level, budget?, deadline?,
  stop_conditions[], clarification_question?
}

SuperBotGoal {
  goal_id, state, raw_goal, request, resolved_allowed_nodes[],
  draft?, draft_digest?, reason_code?, clarifications[{question, answer?}],
  selected_node_id?, selected_agent?, selected_model_label?, selected_model_display_name?,
  ticket_id?, attempt_id?, session_id?, created_by_device_id,
  draft_run_seq, replace_seq, message_seq, created_at, updated_at, version
}

SuperBotMessage {
  event_id, event_type="superbot_message", goal_id, ticket_id?,
  category="progress"|"reminder", reminder_kind, seq, emission_key,
  object_kind, object_label, state_hint, next_action,
  reason_code?, evidence_ref, space_label, occurred_at, created_at
}

SuperBotCommandResult {
  goal_id, draft_digest?, state, ticket_id?, attempt_id?, session_id?,
  reason_code?, action_state?, replayed
}
```

### 请求、草案与提醒字段规则

- `raw_goal` 保持用户原文，长度 1..4000 UTF-8 字节，不被 Agent 输出覆盖；`title` ≤200 字节，`structured_goal.summary` ≤2000 字节，`constraints[]`/`deliverables[]` 各 ≤32 项且单项 ≤1000 字节，列表文本去重保序。`budget` ≤128 字节；`deadline` 为 0 或未来时间戳且 ≤ now+365 天；`stop_conditions[]` 1..32 项且单项 ≤1000 字节；`acceptance_criteria[]` 1..32 项，`text` 非空 ≤1000 字节，`verified_by` 可省略或 ≤256 字节；`milestones[]` 1..32 项，单向形状固定为 `{text}` 且 `text` 非空 ≤1000 字节。
- `repo_roots` 可省略；出现时（包括显式空数组 `[]`）MUST 为 1..16 项，显式空数组或字段缺失/超界/畸形返回 `invalid_payload`，不按省略处理；每项与 `WorkspaceRoot` 同构且五个字段均非空、符合 change 4 声明上限，`role` 仅 `primary`/`secondary`，`path_prefix` 为逻辑相对前缀且不得为绝对路径或含 `..`；恰有一个 `repo_id` 含 `primary` root。`repo_roots` 是请求声明的工作区上限：草案 `workspace_spec.roots[]` MUST 非空且每项 `(repo_id, path_prefix, base_ref, role, purpose)` 必须精确等于某个请求 root（含 role/purpose，因此 primary 仓库与请求一致）；请求省略 `repo_roots` 时草案 roots 由 Agent 提议但仍按同一结构、上限、安全与唯一 primary 规则校验。草案 roots 通过校验后成为确认 Ticket 的 `workspace_spec.roots`。
- `allowed_nodes` 省略或空数组时解析为提交时刻提交设备授权范围内全部 active 节点（按节点 ID 排序），并持久化到 `resolved_allowed_nodes`；显式非空列表必须唯一、全部 active 且落在提交设备范围内，否则 `invalid_payload`（重复/格式错）或 `node_out_of_scope`（范围外/非 active）；显式空数组 `[]` 视为未指定并按省略处理。确认建单始终使用 `AllowedNodes=resolved_allowed_nodes`，不因草案收窄而丢失可替换节点。草案 `allowed_nodes[]` MUST 非空、唯一且 ⊆ `resolved_allowed_nodes`，否则 `goal_draft_invalid`。
- 自主级别：请求省略时规范化为 `confirm_execute`；MVP 中 `suggest` 与 `confirm_execute` 均须显式确认，无可观察自主动作。草案 `autonomy_level` 仅 `suggest`/`confirm_execute` 且不得宽于规范化请求值（`suggest` < `confirm_execute`），否则 `goal_draft_invalid`；确认 Ticket 记录二者中更窄者（即草案值，若草案更窄，否则请求值）。
- 预算与期限权威且可判定：请求设置了 `budget`（非空）时，草案 `budget` 仅可省略/为空或与请求逐字节相等；任何不同值（无论声称更宽或更窄）返回 `goal_draft_invalid`。请求未设 `budget` 时草案可省略或给出合法非空 ≤128 字节建议，确认时采纳。请求设置了非零 `deadline` 时，草案 `deadline` 仅可省略/为 0 或与请求相等；任何不同值（更早或更晚）返回 `goal_draft_invalid`。请求未设 `deadline` 时草案可省略/为 0 或给出合法未来期限，确认时采纳。`stop_conditions[]` 草案必须非空；确认时与请求停止条件合并去重保序，请求项永不丢失或被清空。
- 草案 `clarification_question` 若非空出现（非空 ≤2000 UTF-8 字节），响应 MUST 仅含该字段（其余草案字段全部缺席），否则 `goal_draft_invalid`；仅含非空 `clarification_question` 时暂停 `goal_clarification_required`、把 `{question}` 追加到 Goal `clarifications[]`（最多 8 项，超出暂停 `goal_draft_invalid`），不建单。`clarifications[]` 由签名读返回（含问题与用户回答），不进入对外推送 8 字段投影。用户通过 `goal.retry` 载荷的 `clarification_answer`（非空 ≤2000 字节）回答最新未答问题；缺失/空白保持暂停并返回 `goal_clarification_required`，超界/未知字段/非澄清暂停附带答案返回 `invalid_payload`；有效回答写入对应条目的 `answer` 并进入下一次草案 run。
- 草案严格解析：只接受单个 JSON 对象或单个 `json` 围栏，拒绝未知字段、Provider/API Key/密钥类字段、重复字段与超界值；必填标题、结构化目标摘要、至少一条完成标准、至少一个里程碑、至少一个 WorkspaceSpec root、至少一个 `allowed_nodes` 与非空停止条件。规范化草案计算 `draft_digest`（SHA-256）；确认命令绑定 `goal_id` 与 `draft_digest`。
- `selected_model_label` 固定为探测结果中所选默认模型标签的 `id`（`ModelLabel.ID`），`selected_model_display_name` 仅用于界面显示；启动权威结果的 `model_label` 必须等于 `selected_model_label`，不比较 `display_name`。
- `SuperBotMessage` 为应用内提醒，不存会话正文、assistant 文本、工具输出、diff、原始错误、邀请令牌或密钥。`reminder_kind` 取 `draft_ready`、`goal_paused`、`ticket_created`、`session_started`、`approval_required`、`session_replaced`、`replace_failed`；`category` 取 `progress`（`draft_ready`、`ticket_created`、`session_started`、`session_replaced`）或 `reminder`（`goal_paused`、`approval_required`、`replace_failed`）。`space_label` 由 Space 名称派生，`occurred_at` 为权威事件发生时间（毫秒，与 `created_at` 一致）；对外推送仅投影 change 9 `PushEnvelope` 白名单 8 字段（`event_id`/`event_type`/`space_label`/`object_kind`/`object_label`/`occurred_at`/`state_hint`/`next_action`），`goal_id`/`ticket_id`/`reason_code`/`evidence_ref` 只出现在应用内签名读。`event_type=superbot_message` 沿用 change 9 白名单，不表示厂商 APNS/FCM SDK 已实现。
- 提醒 `event_id`/`seq` 确定性且不丢提醒：每个目标持久化 `message_seq` 计数器；`superbot_messages` 以唯一 `(goal_id, emission_key)` 去重。首次写入某 `emission_key` 时事务内分配下一个 `seq = goal.message_seq+1` 并更新 `message_seq`；同一 `emission_key` 重放/对账返回已存提醒的同一 `seq` 与 `event_id`，不重复分配或插入。`event_id = "evt_" + sha256(goal_id + "|" + reminder_kind + "|" + reason_code + "|" + 十进制(seq))[:24]`。`emission_key` 固定为 `draft_ready:<draft_run_seq>`、`goal_paused:<goal.version>`、`ticket_created:<ticket_id>`、`session_started:<attempt_id>:g<generation>`、`approval_required:<prompt_command_id>`（即触发等待审批的 `prompt` 动作确定性 command_id）、`session_replaced:<replace_seq>`、`replace_failed:<replace_seq>`。`approval_required` 与 `replace_failed` 不依赖 Goal 状态迁移，也在事务内分配 `seq`；替换成功同时等待审批时同一事务分别写 `session_replaced` 与 `approval_required` 两条提醒并得到两个不同 `seq`/`event_id`，不得互相覆盖。`SuperBotGoal.version` 在每次已提交的 Goal 状态或语义字段变更（含状态迁移、`replace_seq`/选择字段更新、暂停）时递增；`goal_paused:<goal.version>` 使用该次暂停后的新版本，重复暂停得到不同 key/seq/event_id。`emission_key` 为持久去重键，不属于对外推送 8 字段白名单，也不作为普通 UI 展示字段。

## 控制面目标状态机

```text
submit → drafting
drafting → awaiting_confirmation (草案通过校验) | paused (失败/阻塞)
awaiting_confirmation → starting (确认事务创建 Ticket + queued Attempt)
starting → active (节点权威确认 session running、模型标签匹配且全部 lease active) | paused (启动/解析/租约失败或超时)
active → paused (目标 prompt 权威失败/超时；等待审批不迁移)
paused → drafting (无 Ticket 的重试草案生成：终态失败/无效草案/超时/中断新 run，澄清需带 clarification_answer) | starting (有 Ticket、无 session 的重试启动；先对账后新代次)
paused → active (starting 重启对账确认原 session.start 已权威运行且标签匹配、同一 session_id 完成全部 lease active 并填 refs/写 session_started；不建第二会话)
active|paused (存在当前 session) → active (session.replace 成功后原子更新；替换进行中 Goal 状态不变)
```

状态值固定为 `drafting`、`awaiting_confirmation`、`starting`、`active`、`paused`。失败与阻塞原因放 `reason_code`，下一步由服务端按稳定词汇渲染，不让客户端把原始码直接展示为文案。

- `goal.submit`：签名/授权/幂等校验（同一 `command_id` 与完全相同的签名 envelope 逐字节重放返回同一 `goal_id` 与结果；同 `command_id` 的载荷、时间戳、actor 或签名任一不同返回 `command_id_conflict`，不重签）后解析并持久化 `resolved_allowed_nodes`，事务写入 `drafting`（`draft_run_seq=1`）并提交；控制面在事务外探测候选，准备并持久化草案 start 动作的完整签名信封后再提交节点。仍在 `drafting` 时先对账已持久化动作，不新建第二个目标或推理会话。
- `goal.confirm`：仅 `awaiting_confirmation` 且 `draft_digest` 匹配；不匹配 `goal_draft_changed`，状态不符 `invalid_state`。事务前预分配 `ticket_id`、`spec_id`、`attempt_id`、`crit_`/`ms_` ID，并用 `PrepareCommand` 生成绑定这些 ID 的 `resolve`/`start` 完整签名信封；授权事务内直接以预分配 ID 插入 Ticket（原始目标、规范化草案、请求权威字段、`AllowedNodes=resolved_allowed_nodes`、`Creator="superbot"`、`Owner=确认设备`）与首个 queued Attempt，把 Goal 置 `starting`、递增 `version`，持久化两个信封及 `ticket_created:<ticket_id>` 提醒；Ticket 按 change 8 合法边从 `open` 经 `ready` 进入 `in_progress`（不得直接 `open→in_progress`），Attempt 带必填 `Slice`。同一完整签名 envelope 重放返回同一 Ticket/Attempt 且 `ticket_created` 仍只有一条，不重复创建或重复节点动作。随后在事务外按顺序执行 `workspace.resolve`、`session.start`、`workspace.lease.acquire`，全部权威成功后原子置 Attempt `running`（填 `workspace_resolution_ref`/`lease_refs`/`primary_session_id`）、Goal `active`、递增 `version` 并写 `session_started` 提醒，再持久化提交目标 prompt 并在 prompt 终态执行 `workspace.checkpoint`。
- `goal.retry`：仅允许 `paused`；命令载荷为 `{goal_id, clarification_answer?}`（未知字段 `invalid_payload`），同一完整签名 envelope 重放返回同结果、同 `command_id` 任一字段变化返回 `command_id_conflict`。无 Ticket 时先对账未决草案动作：原结果未知则查询/原样重放同一信封，不新开 run；仅当原草案动作权威终态且无运行草案会话（completed 的 exited/failed 或 not_found、或权威终态失败）时才可重试：若 `reason_code=goal_clarification_required`，必须带非空 ≤2000 字节 `clarification_answer` 写入最新未答 `clarifications[]` 条目（缺失/空白返回 `goal_clarification_required` 且不新开 run），其它原因附带 `clarification_answer` 返回 `invalid_payload`；`goal_draft_invalid`（Agent 回合已权威完成但草案无效/混合/超界）、`superbot_timeout`、`superbot_interrupted` 或权威终态失败均可递增 `draft_run_seq` 并以全新确定性草案 start/prompt/stop 命令 ID 重跑，intake prompt 保留原始 `raw_goal` 不变并加入 `clarifications[]` 的 Q/A 补充上下文；`no_available_agent_model`/`superbot_executor_unavailable` 重试先重新探测候选/执行器，仍无则保持暂停。已有 Ticket 但无 `session_id` 时先对账原始 `resolve`/`start`/`lease`/清理动作：原结果未知则查询/原样重放原信封等待权威结果；仅权威终态失败且无运行会话时合法取消原 queued Attempt（`cancelled`，reason `start_failed`），创建新 queued Attempt（新 attempt ID、下一代 generation、必填 `Slice`）并以新确定性 command ID 重试。已有 `session_id`（含 prompt 失败保留的 session）时返回 `invalid_state`，提示显式替换。
- `session.replace`：仅在目标 active 或 paused、存在当前 `session_id`、`from_session_id` 匹配、当前 Attempt 为 queued/running/blocked 且无进行中替换意图时接受；旧 Attempt 为 completed 或终态 failed/cancelled、或该目标已有 `status='in_progress'` 替换意图时返回 `invalid_state`，不产生节点动作。重新 `ListAgents` 在 `resolved_allowed_nodes` 内确定性选择候选（可跨授权节点或换 Agent/模型）；无可用组合时事务递增 `replace_seq` 与 Goal `version`，Goal 原状态与旧会话/Attempt 不变，记录失败结果并写 `replace_failed:<replace_seq>` 提醒，返回 `no_available_agent_model`。有候选时在受理事务中用 Goal `version` CAS 与 `superbot_replacements(goal_id) WHERE status='in_progress'` 唯一栅栏创建持久替换意图（`replace_seq`、`command_id`、`from_*`、provisional `new_attempt_id`、候选 node/agent/model、`phase='new_starting'`），递增 `replace_seq`/`version` 并保持 Goal 原状态；不同 `command_id` 的并发替换被栅栏拒绝 `invalid_state`，不递增 seq、不发节点动作。相同完整签名 envelope 重放返回已存结果。
- 替换阶段推进与不可回滚边界：阶段一（`new_starting`）仅依持久意图按序执行新 provisional attempt 的 `resolve`→绑定 `start`→各仓库 `lease`→`prompt`→新 lease checkpoint，动作均先持久化签名信封；要求 start 权威 running+标签匹配、lease 全 active、prompt 权威终态为 `completed`+`waiting_input` 或 `completed`+`waiting_approval`/`approval_id`（`accepted`/超时不成功）且新 checkpoint 成功，随后事务把新 session/node/agent/model、`workspace_resolution_ref`、`lease_refs`、`checkpoint_refs`、`approval_id?` 写入意图并置 `new_ready`。阶段二先读旧会话权威状态：已 `exited`/`failed`/`not_found` 视为已停止；否则提交 `stop-old`（提交前事务置 `old_stopping`；`completed`+`exited|failed` 成功，`accepted` 仍 pending，`not_found` 或 `rejected invalid_state` 须 `GetSession` 确认 `exited`/`failed`/`not_found`）。旧会话停止一经权威确认即进入不可回滚的 `committing`：事务持久化意图 `committing`；阶段三对旧 lease 的 checkpoint/release/cleanup 仅 best-effort（失败只记录，不使替换失败；release 后一律 `GetLease` 取权威 state/epoch，仅 released/expired/revoked 且 worktree/repo/session/attempt 匹配才以 `lease.epoch` 提交 cleanup，仍 active/缺失则保留 worktree 不清理；`dirty_workspace` 保留）。最终本地提交事务用意图中已持久化新引用幂等执行：创建新 Attempt（先 queued 带 Slice 再 queued→running，填 refs）、旧 Attempt 迁 `cancelled` reason `replaced`、Ticket 身份/目标不变、Goal 更新选择字段/attempt/session 并置 `active`、写 `session_replaced`（等待审批同事务另写 `approval_required`）、意图置 `committed`；重复完整签名 envelope 重放同一结果。
- 替换失败与恢复：进入 `committing` 之前（`new_starting`/`new_ready`/`old_stopping` 但旧会话未被确认停止）失败时，持久化并 best-effort 提交 `stop-new`、对新 lease 用 `GetLease` 权威 epoch 释放/清理（脏保留），保留旧会话/旧 Attempt/Goal 原状态，写 `replace_failed:<replace_seq>` 并返回具体稳定码（无更具体码时 `session_replace_failed`）；结果未知动作保留原信封供对账。进入 `committing` 后不得承诺回滚旧会话：最终提交若事务失败或中断，意图保持 `committing` 且不写 `session_replaced`/不报告成功，由 `control.Open`/后续对账幂等重试同一最终提交事务，不重新 start/stop 或创建第二会话；无法完成时保持 `committing` 并阻止新替换，不伪造成功。

### 工作区解析、节点侧绑定与租约/检查点

本 change 复用 change 4 既有命令，不新增/修改节点命令字段、proto 或 lease/checkpoint 语义；同时在本 change 增补节点运行时对受管 `session.start` 既有 `Scenario` 字节中可选 `lemonade_workspace` 绑定的处理（旧 Scenario 无该键时行为完全不变）。

- 草案生成会话绑定：控制面签名的 `session.start` Scenario 为 `{"lemonade_workspace":{"mode":"draft","goal_id":"<goal_id>","draft_run_seq":N},"approval_policy":"on-request","sandbox":"read-only"}`，不含 `cwd`。节点运行时校验绑定字段后，在 `--workspace-root` 内创建/复用 0700 隔离草案目录 `<workspace_root>/drafts/<space_short>/<goal_id>/<draft_run_seq>`（沿用 change 4 路径包含与符号链接安全校验），把有效 Scenario 的 `cwd` 注入为该节点本地目录并强制 `sandbox=read-only`，再调用受管适配器；不得回退到 daemon cwd。该草案沙箱不是仓库 worktree、不创建 Ticket/Attempt、不分配 lease/checkpoint；草案 stop 终态后 best-effort 清理空目录，非空目录保留（不得递归删除未知文件）。沙箱不可用/越界返回 `invalid_state`，不启动适配器。
- 确认/重试启动/替换会话绑定：控制面签名的 `session.start` Scenario 为 `{"lemonade_workspace":{"mode":"attempt","spec_id":"<workspace_spec_id>","attempt_id":"<attempt_id>","repo_id":"<primary_repo_id>"},"approval_policy":"on-request","sandbox":"workspace-write"}`，不含 `cwd`。`primary_repo_id` 是规范化 WorkspaceSpec roots 中唯一含 `primary` role 的 `repo_id`。节点运行时 MUST 在该节点已持久化的 `workspace.resolve` 结果中验证 `(spec_id, attempt_id, space)` 已解析、`repo_id` 属于其 worktree 且状态 `ready` 未清理、路径仍在 workspace root 内且存在；验证失败返回稳定 `invalid_state`，不调用适配器、不落回 daemon cwd。验证成功后节点仅在本地有效 Scenario 注入该 worktree 的绝对 `cwd` 并传给适配器（Codex `thread/start`/`thread/resume` 使用该 cwd）；路径不进入命令结果、事件、签名读或控制面。带绑定时调用方提供非空 `cwd`、未知绑定字段或畸形绑定返回 `invalid_payload`/`invalid_state`，不覆盖节点解析路径。
- 控制面按 `workspace.resolve` → `session.start` → 每仓库 `workspace.lease.acquire` → `workspace.checkpoint`（prompt 终态与替换/清理前）→ `workspace.lease.release` → `workspace.cleanup`（仅在已释放租约后）顺序调用 change 4 原命令。所有节点动作的完整签名信封在首次提交前写入 `superbot_actions`，确定性 command ID 见下表；所有 `accepted` 回执都只是 pending，控制面 MUST 轮询 `GetCommandResult` 至权威终态，或用 `GetSession`/原信封对账。
- 确认事务已分配 Ticket `WorkspaceSpec.SpecID` 与 Attempt ID；执行 `resolve` 权威完成后只验证结果含与 distinct `repo_id` 数一致的 `worktree_ids` 并记录该权威结果供后续动作使用，不立即写 `Attempt.WorkspaceResolutionRef`（其值为 `"<spec_id>/<attempt_id>"`，指向节点 `ResolvedWorkspace`，不含路径/worktree ID）；`workspace_resolution_ref`、`lease_refs`、`primary_session_id` 仅在全部 lease active 后的同一个 running 事务中写入，Attempt 保持 queued 时这些字段均为空。
- 启动顺序：`resolve` 权威成功 → 提交已持久化的 `start` 信封并等终态，要求合法 `session_id`、`state=running`、`model_label==selected_model_label`（否则 best-effort `stop`、Goal paused `model_label_mismatch`，不发 prompt、不取 lease）→ 以 `Target.NodeID`+`Target.SessionID=session_id` 对每个按 `repo_id` 排序的 distinct 仓库提交 `workspace.lease.acquire`（载荷 `SpecID/AttemptID/RepoID/SessionID`），等待每个权威终态并取得 `lease_id/epoch`。任一 lease 返回 `lease_conflict`/`lease_not_active`/`stale_lease` 或其他终态失败时，不推进 Attempt running：best-effort 提交确定性 `stop` 信封停会话、对已取得 lease 提交 `release`（`failed`）并清理已释放 worktree（脏保留），Goal paused 对应稳定码，Attempt 保持 queued 且不填 `workspace_resolution_ref`/`lease_refs`，不发 prompt。全部 lease 权威 active 后，才在一个事务中置 Attempt `running`、写入 `workspace_resolution_ref`、`lease_refs[]`（按 repo 顺序的 lease ID）、`primary_session_id=session_id`、Goal `active`/`selected_*`/`session_id`，并写 `session_started` 提醒；随后才提交 prompt。
- 检查点：每个 prompt 权威终态（正常完成、等待审批、失败/超时）后，先经执行器 `GetSessionCursor`（既有签名 `GetSnapshot(stream_id=session_id, session_id=session_id)`，要求返回的 `stream_id` 等于 session ID 且 `snapshot_seq>0`，游标精确格式为 `session:<session_id>:<snapshot_seq>`）取得权威会话事件游标；游标缺失、为 0 或读取失败时 MUST NOT 提交空或伪造检查点，按检查点失败处理。随后以当前 session 为 Target 对各 active lease 提交 `workspace.checkpoint`（`LeaseID`、与当前 lease 一致的 `ExpectedEpoch`、`EventCursor=该权威游标`），权威终态成功后把 `checkpoint_id` 追加进 Attempt `checkpoint_refs`；检查点失败置 Goal paused（保留 session/Attempt 供替换或重试对账），不伪造检查点。替换阶段的新 lease 检查点必须成功（新会话阶段门槛）；旧会话停止后的旧 lease 检查点属 best-effort，使用旧会话流游标，游标/租约已过期或失败仅记录不阻塞不可回滚阶段。
- 释放与清理：替换成功对旧 lease 提交 `workspace.lease.release`（`ExpectedEpoch`、reason `abandoned`）；替换/启动失败清理新会话已取得 lease 用 reason `failed`。`release` 权威 `completed` 或拒绝 `lease_not_active`/`stale_lease` 后，一律通过签名 `GetLease` 读取权威租约视图：仅当状态为 `released`/`expired`/`revoked` 且 worktree/repo/session/attempt 匹配时视为已释放，并以 `GetLease` 返回的当前 `epoch` 作为 `workspace.cleanup` 的 `ExpectedEpoch`；若仍为 `active` 或 `GetLease` 返回 `not_found`/失败，则不执行 cleanup、保留 worktree 并记录结果（过期租约由节点启动/恢复时的 `Recover`/租约生命周期流程置 expired 并递增 epoch；`GetLease`、checkpoint 或 release 读取本身不实时触发过期，之后经 `GetLease` 返回该权威视图并取得当前 epoch）。`workspace.cleanup` 返回 `completed` 记录已清理，`dirty_workspace` 或失败保留 worktree 与分支并记录。尚未取得 lease 的已解析 worktree 不调用 cleanup，留在节点受管目录且不被其他 Attempt 复用。
- 替换的 provisional `new_attempt_id` 只写入 `superbot_actions`/替换记录，成功事务前不插入 `delivery_attempts`；失败时该 ID 不成为 Ticket Attempt。替换成功事务才把新 Attempt 先以 `queued`（带 `Slice` 引用工单 milestone/criterion）写入并合法迁移 `running`。

### 确定性动作 ID 与原始信封重放

`superbot_actions` 为必需表，记录每次节点动作：`action_id PK, goal_id, ticket_id, attempt_id, kind, generation, replace_seq, state, command_id, command_type, node_id, session_id, envelope_blob, body_json, result_json, created_at, updated_at`。`envelope_blob` 在首次向节点提交前保存完整签名信封（含 `command_id`、`issued_at`、`expires_at`、载荷哈希、`signer_id`、`signature`）与目标/载荷；签名窗口覆盖有界等待。节点动作类型为 `draft_start/draft_prompt/draft_stop/resolve/start/lease/prompt/checkpoint/stop/release/cleanup/replace_resolve/replace_start/replace_lease/replace_prompt/replace_cp_new/replace_stop_new/replace_release_new/replace_cleanup_new/replace_cp_old/replace_stop_old/replace_release_old/replace_cleanup_old`。

确定性 command ID（`repo_ordinal` 为 distinct `repo_id` 按字典序的 1..N 序号；`turn_ordinal` 为 prompt 回合序号，初始/替换目标 prompt 为 1；`generation` 每 Goal 每次新 Attempt 递增）：

- 草案 run：`sbot:<goal_id>:draft:<draft_run_seq>:start|prompt|stop`。
- 确认首个 Attempt（`generation=1`）：`sbot:<goal_id>:<attempt_id>:g1:resolve|start|lease:<repo_ordinal>|prompt|cp:<turn_ordinal>:<repo_ordinal>|stop|release:<repo_ordinal>|cleanup:<repo_ordinal>`。
- 终态失败后代次重试新 Attempt：新 `attempt_id` 与 `generation+1`，使用同一 `sbot:<goal_id>:<new_attempt_id>:g<generation>:...` 全套动作 ID；已取消旧 Attempt 的动作 ID 不复用。
- 替换 `replace_seq`：`sbot:<goal_id>:replace:<replace_seq>:resolve|start|lease:<repo_ordinal>|prompt|cp-new:<repo_ordinal>|stop-new|release-new:<repo_ordinal>|cleanup-new:<repo_ordinal>|cp-old:<repo_ordinal>|stop-old|release-old:<repo_ordinal>|cleanup-old:<repo_ordinal>`。清理新会话专用 `replace_stop_new` 与普通 `stop` 均有确定公式。

对账规则：结果未知（`accepted` 未终态、超时、断连或控制面重启）时，先按原 command ID 做签名 `GetCommandResult`；节点已有条目则采用权威终态（`accepted` 仍视为 pending，继续有界查询，不当成功）；节点无条目且原 envelope 未过命令窗口则原样重放持久化 envelope（不重签、不改时间戳）；若已过期且无条目，动作置失败 `command_expired` 并 best-effort 清理可能的新会话（持久化确定性 cleanup stop 信封）。节点缓存终态失败只用于对账；用户重试时只有权威终态为明确拒绝/失败且经 `GetSession` 确认无运行会话，才允许新代次/新 Attempt（草案新 `draft_run_seq`，启动取消旧 queued Attempt 后创建新 queued Attempt）。不得把 `accepted` 或缓存失败当成功，也不得对未知结果直接换 command ID 造成重复会话。

崩溃恢复：`control.Open` 迁移后先恢复未决目标与替换。遗留 `drafting`/`starting` 初始置为 `paused`、`reason_code=superbot_interrupted`、下一步重试，不自动重复创建 Ticket/Attempt/Session；未完成 action 保留供重试对账。若对账发现原 `session.start` 已权威运行且标签匹配，不创建第二会话：使用权威 `session_id` 对尚未持久化或未 active 的仓库按原确定性 command ID 继续持久化并提交 `workspace.lease.acquire`，全部 lease active 后把同一 Attempt 置 running、填 refs、Goal 置 active 并写 `session_started` 提醒，任一 lease 失败走既有 stop/release/`GetLease` 权威 epoch cleanup 并暂停；若 `session.start` 已运行的标签不匹配，best-effort 停止该会话并暂停 `model_label_mismatch`；若原 prompt 已失败，转 paused 并由用户显式替换。对 `superbot_replacements` 中 `status='in_progress'` 意图按 phase 对账：`new_starting`/`new_ready` 用原 command ID 查询或原样重放未决动作并读 `GetCommandResult`/`GetSession`/`GetSessionCursor`/`GetLease`；新会话或新 lease 未权威成功时 stop-new/权威 epoch 释放清理并保留原状态写 `replace_failed`，记录 `phase='failed'`/`failure_code` 且清理动作权威全部完成后置 `status='failed'`（清理未决时保持 `status='in_progress'` 按原信封对账），全部新引用已成功但旧会话未停则继续 stop-old；`old_stopping` 先对账 stop-old（未终态则按原 command ID 查询/原样重放原信封），确认旧会话已停则进入 `committing`，确认仍在运行且 stop 终态失败则按停止前失败清理新会话并保持原状态；`committing` 幂等重试本地最终提交事务，不重新 start/stop 或创建第二会话，成功才写 `session_replaced`/`approval_required` 与 Goal active，并把意图置 `status='committed'`/`phase='committed'`。恢复期间该目标新替换/重试受 `status='in_progress'` 栅栏约束，不越过未决意图发新动作；`committed`/`failed` 意图不匹配栅栏，允许后续新 `replace_seq` 的替换。

事务边界：命令授权/幂等/状态写入/action 信封持久化在 SQLite 事务中提交；节点/Agent 调用只在事务外执行有界等待；完成后再用事务记录权威结果、Attempt/Ticket 变更与提醒。全局离线门暂停所有目标写命令并返回 `offline_write_paused`，签名读返回已有状态；节点离线/路径/绑定失败以稳定码暂停并给重试或替换下一步，目标与审计保留。

### 节点执行器与 BYOK 选择

控制面通过可注入的 `SuperBotExecutor` 访问节点（接口位于领域包，生产实现位于 `internal/client`，由桌面嵌入进程注入；独立控制面没有执行器时暂停 `superbot_executor_unavailable`）。执行器持有设备身份与节点连接，提供签名准备与逐命令动作；控制面拥有动作状态、信封持久化与重放决策。

```text
SuperBotExecutor {
  ExecutorDeviceID() string
  PrepareCommand(input {
    spaceID, goalID, commandID, commandType, target, actor, payload, issuedAt, expiresAt
  }) → CommandEnvelope   // 仅签完整信封（Actor{Kind:"superbot",ID:goalID,DeviceID:ExecutorDeviceID}，SignerID=ExecutorDeviceID），不发起节点调用；白名单仅既有节点命令
  SubmitCommand(ctx, spaceID, envelope) → accepted/terminal envelope ack or error
  GetCommandResult(ctx, spaceID, nodeID, commandID) → authoritative result/envelope status
  GetSession(ctx, spaceID, nodeID, sessionID) → authoritative session view (state/session_id/incarnation_id/model_label)
  GetSessionCursor(ctx, spaceID, nodeID, sessionID) → string  // 既有签名 GetSnapshot(stream_id=session_id,session_id=session_id)，要求 stream_id 匹配且 snapshot_seq>0，返回 "session:<session_id>:<snapshot_seq>"
  GetLease(ctx, spaceID, nodeID, leaseID) → LeaseView  // 既有签名 GetLease，返回 lease_id/worktree_id/repo_id/attempt_id/session_id/epoch/state/expires_at/checkpoint_seq
  ListAgents(ctx, spaceID, nodeIDs[]) → per-node probe views or node unavailable
}
```

- `PrepareCommand` 白名单仅限既有 change 1/3/4 命令：`workspace.resolve`、`workspace.lease.acquire`、`workspace.lease.release`、`workspace.checkpoint`、`workspace.cleanup`、`session.start`、`session.send_prompt`、`session.stop`；不包含 `workspace.lease.renew`、`approval.resolve`、Provider/模型密钥或任何节点新命令。租约续期策略：本 change 不自动 renew；所有目标/替换 prompt 回合使用有界超时且严格短于节点默认 15 分钟 lease TTL（默认上限 ≤10 分钟，预留检查点/清理安全余量），保证 prompt 终态后的 `workspace.checkpoint` 仍处于当前 lease 有效期；若 lease 已过期/非 active，按既有 `GetLease` 权威 state/epoch 清理或暂停保留 session/Attempt，不伪造检查点、不隐式续租。签名 MUST 设置 `Actor{Kind:"superbot", ID:goalID, DeviceID:ExecutorDeviceID}` 且 `SignerID=ExecutorDeviceID`；执行器通过支持显式 actor 的签名 helper 构造信封，不把既有 hardcode device actor 的 `SignedCommand` 直接当 SuperBot 信封。控制面调用 `PrepareCommand`（或等价签名注入器）取得完整签名信封后，先在事务中把信封持久化到 `superbot_actions` 并置 prepared，再在事务外调用 `SubmitCommand` 或对未决 action 原样重放同一信封；不在事务内调用节点/签名器外部进程。审计记录 `actor_kind="superbot"`、`actor_id=goal_id`、`delegated_by_device_id`、所选 node/agent/model 与 action/command/result 引用；节点事件同样记录 envelope actor。
- 控制面在提交前校验执行器设备为 active owner/collaborator 且节点范围覆盖目标节点；不通过则暂停并记录 `insufficient_role`/`node_out_of_scope` 或 `superbot_executor_unavailable`。节点仍按已签目录中的设备角色/节点范围/凭证授权（按 `SignerID` 设备目录），并把 actor、command_id 写入节点事件/审计。
- `GetSessionCursor` 与 `GetLease` 只走既有节点签名读 RPC `GetSnapshot`/`GetLease`，不新增节点命令字段或 proto；`GetSessionCursor` 返回非空权威会话流游标供 `workspace.checkpoint`，`GetLease` 返回权威 lease 状态/epoch 供释放后清理判定，均不向普通 UI 暴露路径或内部对象。
- 候选必须位于 `resolved_allowed_nodes`、active、在用户与请求允许节点交集内，探测结果满足 `installed && available && status=available`、能力含 `session.start` 与 `session.send_prompt`、模型标签非空且至少一个 `is_default=true`、`model_selection=cli_default`；排除 `fake`。选择顺序确定性：优先请求/草案 `agent_preference`（若可用），模型取 `is_default=true` 标签中按 `id` 排序的首个（无任何默认标签则 Agent 不可选）；节点按 `resolved_allowed_nodes` 排序、Agent 按名称排序。记录 `selected_node_id`、`selected_agent`、`selected_model_label`（默认模型 `id`）、`selected_model_display_name`。无可用组合即暂停 `no_available_agent_model`，提示配置本机 Agent CLI 或切换节点；不启动会话、不生成草案/工单或虚假进度提醒。
- 执行器只通过节点既有 read/command RPC 调用；不读取 Agent 配置或凭据文件，不接 Provider，不发送模型请求体或密钥，不接受密钥输入字段；节点/CLI 返回的密钥哨兵不得进入控制面草案、消息、审计、响应或日志。用户原始目标原文除外（`raw_goal` 按原文保留）。

### 草案生成与校验

- 控制面用固定模板（不含密钥）构造 intake prompt，包含用户原始目标、授权节点/仓库提示、自主级别/预算/期限/停止条件、要求输出的 JSON schema（列明允许字段与必填字段）与“只返回 JSON 草案或 `clarification_question`”约束。执行器通过既有 `session.start`（draft 绑定 Scenario）与 `session.send_prompt` 在选定节点/Agent 上运行该回合，等待节点权威命令终态；结束时 best-effort 发送确定性 draft stop 动作（先持久化签名信封）。
- 启动权威 `model_label` 必须等于 `selected_model_label`（默认模型 `id`）；不匹配则 best-effort 停止草案会话、paused `model_label_mismatch`，不发送任何 prompt（草案或目标 prompt 均不发）、不生成草案。
- 控制面解析 assistant 输出：允许纯 JSON 或单个 ```json 围栏；只接受一个 JSON 对象，严格 `DisallowUnknownFields` 等价校验并显式拒绝 Provider/API Key/密钥类字段及超界值。按上节规则校验完整草案/澄清二选一、root 与 `repo_roots` 关系、允许节点非空子集、自主级别、预算/期限同值约束、停止条件非空。`clarification_question` 单独出现 → paused `goal_clarification_required` 并把问题追加到 Goal `clarifications[]`（最多 8 项；问题/回答非空 ≤2000 字节）供签名读与 `goal.retry` 回答；不完整/未知/越权/超界/混合澄清与草案 → paused `goal_draft_invalid`；回合请求工具审批 → paused `agent_approval_required`，不自动批准；回合超时 → `superbot_timeout`；节点/Agent 错误沿用既有稳定码。草案通过后保存并使用 `draft_digest` 进入 `awaiting_confirmation`；`raw_goal` 不变。

### 确认后启动、prompt 终态与替换细节

- 确认创建 Ticket：事务前预分配 `ticket_id`、`spec_id`、`attempt_id` 与 `crit_`/`ms_` ID，并用 `PrepareCommand` 为绑定这些预分配 ID 的 `resolve` 与 `start` 生成完整签名信封（不在事务内签名）；`RawGoal=原用户目标`，`StructuredGoal`、`AcceptanceCriteria`（使用预分配 `crit_` ID）、`Milestones`（使用预分配 `ms_` ID 与 `pending`）、`WorkspaceSpec`（使用预分配 `SpecID`、`TicketID`、roots 规范化）来自已确认草案；`AllowedNodes=resolved_allowed_nodes`；`AgentPreference=selected_agent`；`AutonomyLevel` 为请求/草案更窄者；`Budget`/`Deadline` 请求设置时取请求值，否则取合法草案值；`StopConditions` 请求与草案合并去重；`Creator="superbot"`、`Owner=确认设备 ID`、`Participants` 含确认设备与 `superbot`。确认事务直接以预分配 ID 插入 Ticket/Attempt（不调用内部自生成 ID 的 `ticketCreate`/`attemptCreate` handler），按 change 8 合法边 `open→ready` 后插入首个 queued Attempt（使用预分配 `attempt_id`，`Slice` 引用首个 milestone 或 criterion，`NodeID=selected_node_id`、`Agent=selected_agent`、`State=queued`）并 `ready→in_progress`，同时持久化两个信封、Goal `starting`/递增 `version` 与 `ticket_created:<ticket_id>` 提醒；两条 CaseRecord：确认设备人工确认与 SuperBot 建单，明确授权依据与草案摘要。`Attempt.WorkspaceResolutionRef` 在全部 lease active 后的 running 事务中填写（resolve 成功不写 refs）；测试断言持久化信封的 command ID/载荷引用创建的 Ticket/Attempt/Spec ID。
- 启动与 prompt：按“工作区解析、节点侧绑定与租约/检查点”完成 resolve/start/租约/Attempt running/Goal active（每次状态/语义变更递增 `version`）并写 `session_started` 提醒后才持久化并提交 `session.send_prompt`（`...:g<gen>:prompt`，包含原始目标、完成标准、里程碑与工作区声明，不含路径）。prompt `accepted` 仅 pending，必须等待 `GetCommandResult` 权威终态：`completed`+`state=waiting_input` 为正常完成（保持 active、递增 `version`、记录检查点）；`completed`+`state=waiting_approval` 或返回 `approval_id` 为等待审批（保持 active、记录检查点并写 `approval_required` 提醒，不代批准）；权威失败或超时（session 已存在）→ Goal 由 active 置 `paused`（递增 `version`）、保留 session 与 running Attempt、尝试记录检查点并写 `goal_paused` 提醒；`goal.retry` 返回 `invalid_state` 提示显式替换。启动/解析/租约失败或超时保留 Ticket/queued Attempt 并暂停；若 start 未确认运行或标签不符，best-effort `stop` 清理且不置 running。
- 替换会话：授权事务校验、`ListAgents` 选择与持久意图/栅栏、阶段一/二/三、旧停止后的不可回滚提交和失败恢复均按状态机节的 `superbot_replacements` 规则执行。无可用组合保留原状态并写 `replace_failed:<replace_seq>`；阶段一/二失败（旧会话未确认停止）stop-new/权威 epoch 释放清理，保留旧状态并写 `replace_failed` 返回具体码或 `session_replace_failed`，记录 `phase='failed'`/`failure_code` 且清理新会话权威完成后置 `status='failed'`（清理未决保持 `status='in_progress'` 供对账）；阶段三 entering `committing` 后 best-effort 记录旧 lease 检查点/释放/清理，最终提交事务用意图新引用幂等创建 queued→running 新 Attempt 并填 refs、旧 Attempt `cancelled` reason `replaced`、Ticket 身份/目标不变、Goal 更新并 `active`（递增 `version`）、写 `session_replaced`（等待审批同事务另写 `approval_required`）、意图置 `status='committed'`/`phase='committed'`；最终提交失败或重启时保持 `committing` 重试，不声称回滚旧会话或成功。

### 共享词汇、错误码与提醒

- 新增目标域稳定码：`goal_draft_changed`、`no_available_agent_model`、`superbot_executor_unavailable`、`superbot_timeout`、`agent_approval_required`、`goal_draft_invalid`、`goal_clarification_required`、`model_label_mismatch`、`session_replace_failed`、`superbot_interrupted`。其中 `session_replace_failed` 是 `superbot.session.replace` 在替换意图/阶段推进、失败清理或对账中出现无更具体映射的替换失败时的稳定结果码（可映射到同一中文恢复下一步）；已知原因保留具体码（如 `no_available_agent_model`、`model_label_mismatch`、`lease_conflict`、`superbot_timeout`、`command_expired`、`invalid_state`）。复用 change 1/6/7/8 已冻结码：`invalid_signature`、`space_mismatch`、`membership_revoked`、`membership_not_active`、`insufficient_role`、`node_out_of_scope`、`invalid_payload`、`command_id_conflict`、`command_expired`、`request_expired`、`invalid_state`、`not_found`、`offline_write_paused`、`agent_unavailable`、`agent_protocol_error`、`unsupported_capability`、`path_unavailable`、`node_revoked`、`credential_expired`、`authorization_unavailable`、`lease_conflict`、`lease_not_active`、`stale_lease`、`invalid_base_ref`、`unsafe_workspace_path`、`worktree_conflict`、`dirty_workspace`、`checkpoint_limit`。写命令窗口过期在 SuperBot 命令边界把共享 `validWindow` 的 `request_expired` 显式映射为 `command_expired`；签名读窗口/凭证过期沿用既有 `request_expired`/`credential_expired`。移动端既有出范围写守卫在线返回 `unsupported_capability`，离线沿用 change 9 返回 `offline_write_paused`（不改为 `insufficient_role`；目标写授权发生在桌面/控制面，viewer 写返回 `insufficient_role`）。
- 共享词典 `superbot` 包提供 `state_label/icon/status`、每个原因码的中文说明与唯一下一步、提醒标题与对象标签；桌面与移动端 HTTP 响应包含这些服务端字段，UI 不直接显示 `state`/`reason_code` 原始值；未知值 fallback 为统一“状态未知”。`/api/dictionary`（移动端只读）与桌面接口暴露 SuperBot 状态/原因词汇。颜色不单独传意，状态有图标与文字。`request_expired` 纳入共享中文词汇与测试。
- 提醒由控制面在状态迁移/阻塞/替换事务内按上节 `emission_key`/`seq` 规则幂等落库：`draft_ready`、`goal_paused`、`ticket_created`、`session_started`、`approval_required`、`session_replaced`、`replace_failed`。`approval_required`、`replace_failed` 即使 Goal 状态不变也分配持久 `seq`；同一事务多提醒（如替换成功且等待审批）分配连续不同 `seq`。不存 assistant 内容或会话正文；推送投影仅 8 字段。

### 存储、离线与恢复

控制面迁移新增（SQLite，单写者）：

- `superbot_goals(goal_id PK, space_id, state, body_json, draft_digest, version, message_seq, created_at, updated_at)` 与必要索引；`version` 每次已提交 Goal 状态/语义变更递增并用于 CAS 与 `goal_paused:<version>`。
- `superbot_messages(event_id PK, goal_id, ticket_id, reminder_kind, reason_code, seq, emission_key, body_json, created_at)`，唯一 `(goal_id, emission_key)`；
- `superbot_actions(action_id PK, goal_id, ticket_id, attempt_id, kind, generation, replace_seq, state, command_id, command_type, node_id, session_id, envelope_blob, body_json, result_json, created_at, updated_at)`，用于幂等动作、完整签名信封、workspace/lease/checkpoint 引用与恢复；`audit_log` 追加 `superbot.*` 条目，不修改既有表语义。
- `superbot_replacements(goal_id, replace_seq, command_id, status, phase, from_attempt_id, from_node_id, from_session_id, new_attempt_id, new_node_id, new_agent, new_model_label, new_session_id, workspace_resolution_ref, new_lease_refs_json, new_checkpoint_refs_json, approval_id, failure_code, created_at, updated_at, PRIMARY KEY(goal_id, replace_seq))`。`replace_seq` 按 Goal 独立递增；`status` 取 `in_progress|committed|failed`，新意图行固定 `status='in_progress'`，并用部分唯一索引 `UNIQUE(goal_id) WHERE status='in_progress'` 作为持久并发栅栏。`phase` 取 `new_starting|new_ready|old_stopping|committing|committed|failed`。最终提交事务把意图置 `status='committed'`、`phase='committed'`；进入 `committing` 前的失败记录 `phase='failed'` 与 `failure_code`，清理新会话动作权威全部完成后置 `status='failed'`（清理未决时保持 `status='in_progress'` 供恢复对账），进入 `committing` 后保持 `status='in_progress'`/`phase='committing'` 直至幂等提交成功。`committed`/`failed` 不再匹配部分唯一索引，释放栅栏后同一 Goal 可用下一个 `replace_seq` 再次替换。无可用组合或并发拒绝不创建意图行。provisional `new_attempt_id` 与候选选择先在此行持久化，成功最终提交前不插入 `delivery_attempts`。
- 授权与审计：写命令使用与 change 8 相同的签名/角色/范围/窗口/撤销校验，拒绝也追加审计；SuperBot 自动动作审计 `actor_kind="superbot"`、`actor_id=goal_id`，detail 包含 `delegated_by_device_id`、所选 node/agent/model 与命令/结果引用，不包含密钥、会话正文或原始错误。读请求同样验签与角色/快照/节点范围可见性；不可见目标返回 `node_out_of_scope`（沿用 change 8 可见性口径）；不存在的 SuperBot 目标返回 `not_found`（SuperBot 读自有稳定码，不沿用 change 8 的 `ticket_not_found`）；viewer 可读目标但不能写，拒绝审计（append-only）。

### UX 与步骤门槛

- 桌面工作台新增 SuperBot 目标入口与草案/进展面板：输入自然语言目标（允许节点/仓库根/预算/期限/停止条件/Agent 偏好可选，不强制），提交后显示整理中；草案就绪显示目标摘要、完成标准、WorkspaceSpec、里程碑与确认按钮；确认后显示工单创建、会话启动、等待审批、替换进展与提醒。
- 主流程目标确认执行 ≤ 2 步：主用户步骤为说出目标 1 步、确认草案 1 步；异常只显示一个主要下一步（配置本机 Agent、重试、补充信息或处理审批）；本 change 仅引入 1 个新概念（SuperBot 目标草案）。安全/范围/权限/不可逆确认单独计。
- 移动端只读展示 SuperBot 目标进展、草案与提醒（经既有 change 9 签名读/只读路由与词典），不新增目标写路由；在线时 `/api/superbot/goals` 等 out-of-scope 写保持 `unsupported_capability`，离线沿用 change 9 的 `offline_write_paused`。
- 普通界面不出现 `goal_id`、`ticket_id`、`attempt_id`、`session_id`、command ID、协议、租约、worktree、endpoint、`node_id`、mDNS、TXT、Noise、Provider 或 API Key 输入；技术细节仅在折叠诊断且脱敏。状态同时有图标、文字与 `status` 语义，颜色不单独传意；桌面与移动端共用 `superbot` 词汇，不复制两套文案。移动端仍复用 change 9 的一次配对、签名读与离线恢复，不重建配对/路径/授权。

### 生产接线与验证计划

- 生产桌面 `cmd/lemonade-desktop` 内嵌控制面启动时创建基于设备身份与节点连接（本地 node socket 与远程 connector）的执行器并注入 `control.Service`；桌面 backend 暴露 SuperBot HTTP API/UI；独立 `cmd/lemonade-control` 无执行器时明确暂停 `superbot_executor_unavailable`，不伪造调度（MVP 边界）。移动端 `cmd/lemonade-mobile`/`internal/mobile` 仅新增 SuperBot 只读视图/提醒/词典接入，不注册目标写路由且保留既有出范围写 E2E 行为。
- 节点运行时在本 change 增补受管 `session.start` 的 `lemonade_workspace` 绑定解析与有效 Scenario `cwd` 注入（`attempt` 取已解析 worktree；`draft` 用 workspace-root 内只读隔离沙箱），不改既有节点命令字段/proto/旧 Scenario 行为；`tests/fakecli/codex` 仅增加测试环境变量夹具（默认草案 JSON、审批行为、线程 `model_label` 覆写与 cwd 记录，不改变默认模型列表/行为）。
- E2E 覆盖：桌面目标提交（省略/空数组解析全部与显式非空 allowed_nodes、repo_roots）、草案沙箱 cwd 不落 daemon cwd 且 stop 后仅删空目录、严格草案校验/预算期限同值/澄清混合/越权字段、模型标签不匹配/无默认标签 Agent 不可选/超时/审批以 fake 环境覆写触发、GetSessionCursor 权威游标写入 checkpoint、确认建单合法状态迁移与预分配 ID/信封引用/`ticket_created` 提醒幂等、全签名 envelope 幂等与时间戳/签名变化 `command_id_conflict`、`clarifications[]` 澄清问题签名读/回答重试与无效草案新 run 重试、`workspace.resolve` + start + lease acquire/checkpoint/release/cleanup 与 Attempt refs（resolve 成功不写 refs，仅全部 lease active 的 running 事务写入）、`GetLease` 权威 epoch 处理过期/已释放租约清理、`accepted` 不推进直到终态、prompt 等待审批/成功/失败、替换跨节点/换 Agent 模型成功与失败保留旧会话（含旧会话已终态、stop invalid_state 经 GetSession 确认、并发替换栅栏、旧停止后最终提交失败与重启幂等恢复、旧停止后不可回滚）、无可用组合保留原状态、提醒 `seq`/`event_id` 去重与同事务双提醒、Goal.version 重复暂停不撞 key、原始信封重放/重启恢复/in-flight 替换恢复/终态失败新代次不重复 Attempt/会话、离线暂停（含移动离线 `offline_write_paused`）、viewer/已撤销/越权节点拒绝、移动端在线写拒绝与只读、哨兵密钥/会话正文不泄漏。请求/错误码/词表测试覆盖 `session_replace_failed` 映射、`not_found` 缺失读、Actor `Kind=superbot`/`ID=goal_id` 节点事件与审计。

## 不变量的证明口径

1. 所有目标写命令返回前经过签名 envelope 与授权/幂等校验；读请求经过签名读校验与节点范围可见性；无未授权写路径；移动端无目标写路由且既有 out-of-scope 写被拒。
2. `no_available_agent_model` 与草案生成失败路径不产生 Ticket、Attempt、Session 或“已开始”提醒；只产生 paused（或替换时 Goal 原状态不变）与唯一下一步/失败提醒。
3. 确认与建单原子且合法迁移：同一 command_id 重复提交只产生一个 Ticket/Attempt 与一条 `ticket_created` 提醒；`draft_digest` 不匹配不建单；原始目标不被 Agent 草案改写；草案未知/越权字段被拒；请求已设预算/期限/停止条件不被放宽或改写；Ticket 不出现 `open→in_progress` 非法边；预分配 ID 与持久化信封一致。
4. 每个草案/Attempt/替换会话运行在节点 bind 的受管目录而非 daemon cwd；确认/重试/替换使用既有 change 4 `workspace.resolve`、`lease.*`、`workspace.checkpoint` 与 release/cleanup，Attempt 在会话 running+标签匹配且全部 lease active 后才 running 并填充 refs；租约冲突不推进；检查点使用非空权威 `GetSessionCursor` 游标；释放/过期租约清理用 `GetLease` 权威 epoch，活跃/缺失租约不清理且脏 worktree 保留；路径不出节点。
5. 会话启动/替换只在节点权威 `GetCommandResult` 终态且模型标签匹配、prompt 终态为 normal/waiting_approval 后推进；`accepted` 回执不推进；等待审批保持 active；替换失败在进入 `committing` 前保留旧会话/Attempt；进入 `committing` 后不可回滚并幂等重试最终提交；终态旧会话与 `not_found` 视为已停止；当前 Attempt 终态或并发替换在 in-flight 时被拒；新 Attempt 先 queued 再 running。
6. 所有节点动作（含普通 cleanup stop、`replace_stop_new`/`replace_stop_old`）在首次提交前持久化完整签名信封与 `Actor{Kind:"superbot",ID:goal_id}`；结果未知时用原 command ID/原信封对账，不重签同一 ID；幂等匹配完整签名 envelope，同 command_id 任何字段变化 `command_id_conflict`；只有权威终态失败且无运行会话后才新代次/新 Attempt 重试；重启按 `superbot_replacements` phase 恢复，不自动重复建单/建会话。
7. 提醒按 `(goal_id, emission_key)` 去重并分配持久 `seq`，`event_id` 含 `reminder_kind` 与 `seq` 不碰撞，同事务多提醒不丢失；`Goal.version` 每次已提交变更递增，重复暂停不撞 `goal_paused` key；提醒只来自权威观察，不含会话正文/assistant/tool/diff/密钥（用户原始目标原文除外）；推送只投影 change 9 白名单 8 字段；所有审计 append-only，密钥哨兵不出现在控制面持久化、响应、日志或提醒；SuperBot 节点事件/审计 actor 为 superbot 而非确认设备。
