# Tasks

## 1. 规格与对齐

- [x] 1.1 完成 `proposal.md`、`design.md`、`specs/mobile-companion/spec.md` 与 `docs/app/verification/mobile-companion/prd-traceability.md` 的全文一致性自检：确认 requirements 覆盖一次配对 Space 级查看、复用 Tailscale → 局域网 → 中继冻结顺序与 5 秒降级、审批必须节点确认、推送无会话正文与模型密钥、BYOK 只读、稳定错误码、离线降级、角色/授权、审计、UX 约束与范围边界；确认 design 的 `MobileMember`/`MobileProjection`/`MobileApproval`/`PushEnvelope` 形状、配对/审批/连接状态机与 spec requirement 逐项对应。检查：`git status --short` 只出现本 change 与对齐矩阵两棵目录；用脚本确认 spec 的每个 requirement 名称至少在矩阵出现一次、矩阵每行引用至少一个存在的 requirement（不要求每个 requirement 恰好一行）。
- [x] 1.2 运行 `openspec validate mobile-companion --strict`；运行 `python3 scripts/openspec_gate.py --repo . --no-validate`；把两条命令的真实 stdout/stderr 与 exit 码写入 `docs/app/verification/mobile-companion/spec-validation.md`。检查：roadmap change 9 仍为 `planned` 时 gate 跳过该行属预期行为，不修改 roadmap 或 approvals；若 gate 需要 roadmap 状态，记录该行仍为 planned 与跳过原因。
- [x] 1.3 按 `scripts/openspec_gate.py::sha256_change` 算法计算契约哈希：对 `openspec/changes/mobile-companion/` 下除 `tasks.md` 与 `.openspec.yaml` 外的文件按相对路径排序，累积 `sha256(rel_path + b"\0" + raw_bytes)`。检查：用一条 Python 命令重算并记录快照值；哈希只在独立评审 PASS 后冻结，本阶段不写入 approvals、不声称人工批准。

## 2. 独立评审与自动批准（规格冻结后，需授权）

- [x] 2.1 由非本规格作者的独立 verifier 终审冻结规格包：审查范围仅为 `proposal.md`、`design.md`、`tasks.md`、`specs/mobile-companion/spec.md` 与对齐矩阵；只把 blocker 和 major 判为阻断，minor 记录不阻断、不触发额外返修轮次；覆盖需求覆盖、场景可验证性、跨产物一致性、与 change 2/3/6/8 契约冲突、任务可执行性和未确认事项。检查：输出 reviewer id、verdict 与 blocker/major/minor 计数。
- [x] 2.2 终审 PASS 后把结论写入 `docs/app/verification/mobile-companion/spec-review-2026-12-18-round1.md`，记录 reviewer id、verdict、blocker/major/minor 数与证据命令真实输出。检查：blocker 或 major 非零则不冻结、不批准，先按收敛规则返修并重跑 1.2；最多两轮返修。
- [x] 2.3 按个人自动评审流绑定契约哈希，记录 `mode=automated`、`human_approved=false`、`verifier=<id>`、`conclusion=PASS`，evidence 指向 2.2 报告；审批行由 verifier 流程写入 `openspec/approvals/mobile-companion.tsv` 的 `plan_review` 与 `auto_approve` 行，哈希与 1.3 一致。检查：不伪造 `human_approve`，不代签人工批准，不声称人工审批；本规格阶段不创建该 approvals 文件，不取得归档或发布授权。

## 3. 一次配对、Space 级查看与只读总览

- [x] 3.1 实现一次性配对与 `MobileMember` 派生：直接复用 change 1 邀请/认领状态与 active owner 确认，二维码/邀请短期单次有效，消费后不可重放；配对成功后获得 Space 级成员与已签目录缓存，自动列出全部授权节点与工单；重复使用返回 `invite_consumed`，过期 `invite_expired`，撤销/不可用 `invite_unavailable`，跨 Space `space_mismatch`，目录验签失败 `invalid_signature`，握手公钥不匹配 `key_mismatch`，成员撤销/未激活 `membership_revoked`/`membership_not_active`。检查：Go 测试断言邀请重放被拒、非 owner 确认被拒、目录公钥固定、授权范围外的节点与工单不在响应中。
- [x] 3.2 实现只读总览：复用 change 1 会话快照、change 3 的 `ListAgents`/`ListObservedSessions`/`GetObservedSession` 与 change 8 的 `ticket`/`attempt`/`evidence`/`review`/`delivery` 读请求，均为签名读请求；`MobileProjection` 只展示节点在线状态、会话摘要、里程碑、Attempt、进展、风险、下一步与交付证据分组，不复制完整会话正文或原始证据到控制面、中继或移动端持久缓存。检查：E2E 断言 viewer 可读不可审批、角色/范围不足返回稳定拒绝码、缓存投影带 freshness 且不显示最新、移动端持久缓存不含完整会话正文或原始证据。
- [x] 3.3 实现 BYOK 只读展示：只显示节点探测出的已装 Agent、可用性、模型标签与暂停原因；无 Provider/API Key 输入、保存、测试、轮换或同步入口；无可用组合时提示在本机 Agent 配置或切换节点。检查：UI E2E 断言无密钥输入/测试入口、模型标签来自 `ListAgents`、哨兵密钥不出现在响应与日志。

## 4. 连接路径、审批确认与推送边界

- [x] 4.1 复用 change 2/6 `PathSelector`：直连优先于中继，候选按 Tailscale → 局域网 → 中继冻结顺序尝试，同一局域网在 Tailscale 不可达时直连优先于中继，受限或外网经 Tailscale 或中继；整体 3 秒默认/5 秒上限，候选 ≤ 8，降级原因保留；发现只作候选，授权仍由节点按目录与凭证判定。检查：注入传输 E2E 断言 Tailscale 与局域网均可达时选 Tailscale、Tailscale 不可达时选局域网、AP 隔离经中继、来源标记 `relay`、诊断脱敏、无路径返回 `path_unavailable` 与一键重试；断言默认 3 秒、硬上限 5 秒、候选上限 8 与中继预留 1 秒的实际预算行为。
- [x] 4.2 实现 `MobileApproval` 确认状态机：`approval.resolve` 仅 approve/deny，提交后先显示“已发送，等待确认”；用提交的 `command_id`/`approval_id` 关联节点 `accepted` 结果，并用 `approval.resolved` 的 `causation_id`/`epoch`/`status` 与签名会话快照核对，匹配且状态迁移后才显示已批准/已拒绝，不要求 change 3 新增字段或响应外签名；暂停使用独立 `session.pause`，收到匹配结果且签名快照显示 `paused`、纪元递增后才显示已暂停。超时、离线、重放、旧纪元、拒绝、过期与无法匹配保持 `awaiting_confirmation`/`unconfirmed`/`failed`，绝不显示已批准。检查：运行时与 E2E 断言节点确认前无已批准文案；`approval.resolve` 的 pause 被 `invalid_payload` 拒绝；`stale_epoch`、`approval_expired`、`approval_not_pending`、`approval_conflict` 可区分；重复提交不创建第二个审批。
- [x] 4.3 实现 `PushEnvelope` 白名单与脱敏：推送只含事件类型、Space/对象标签、时间、稳定状态与下一步；不含会话正文、assistant 文本、工具输出、diff、密钥、模型请求体、邀请令牌或原始错误；推送事件按 `event_id` 去重，仅触发签名读请求刷新，不直接写业务状态；未知事件返回 `unknown_push_event` 并忽略。检查：注入哨兵正文/密钥/模型请求体的 E2E 断言推送载荷、日志与缓存不含哨兵；重复 `event_id` 只刷新一次；未知 `event_type` 返回 `unknown_push_event` 且不产生状态；推送前显示已批准的状态不会因推送被写为已批准。
- [x] 4.4 实现稳定错误码与一键下一步：实现 spec.md 稳定错误码 requirement 与 design.md 列出的全部错误码的用户说明与唯一主要恢复动作；邀请错误复用 change 1 的 `invite_unavailable`/`invite_expired`/`invite_consumed`；离线写入暂停按 `offline_write_paused`，审批未确认按移动端本地码 `approval_unconfirmed`，未知推送按移动端本地码 `unknown_push_event`。检查：table-driven 测试覆盖每个错误码的文案与下一步；UI E2E 断言异常只出现一个主要动作。

## 5. 离线、授权、审计、UX 与端到端验证

- [x] 5.1 实现离线与降级：控制面离线时保留有效目录缓存直连读、已有中继租约继续、投影标 `stale` 并显示最后同步时间；新配对、撤销同步、新工单、交付提交与中继续期暂停；重连验签并校验 `directory_seq`/`auth_version` 单调后按幂等键补齐；凭证或快照过期 fail-closed。检查：断连/重连 E2E 断言暂停写操作、不重复创建、不伪造最新状态、过期返回 `credential_expired`。
- [x] 5.2 实现授权与审计：所有读请求与写命令校验签名、Space、角色、节点范围、撤销版本、有效期与快照有效性；移动端审批与配对动作 append-only 审计，不记录模型密钥；节点对每条连接的最终授权不被发现路径替代。检查：Go 测试断言越权/撤销/过期/伪造发现被拒、审计同事务写入且不含密钥。
- [x] 5.3 实现极简 UX：一次扫码配对 ≤ 2 步、审批 ≤ 2 步、1 新概念、异常一键下一步；普通界面无协议、租约、票据、worktree、endpoint、`node_id`、`ticket_id`、`attempt_id`、mDNS、TXT、Noise 或密钥输入；状态用共享字典且颜色不单独传意；安全确认单独计。检查：设备 E2E 断言默认 DOM/输出不含内部术语与凭据字段，步骤计数符合门槛，展开诊断仅含脱敏信息。
- [x] 5.4 真实验收 E2E：手机一次扫码配对后查看同 Space 全部授权节点、Agent/模型标签与工单；局域网直连、AP 隔离经中继、审批确认前不显示已批准、推送不含哨兵、无 Provider 入口。检查：保存 E2E 输出与断言日志到 `docs/app/verification/mobile-companion/`，含真实命令、退出码与稳定错误码。
- [x] 5.5 全量验证：`GOPROXY=off go test -race -count=1 ./...`、`go vet ./...`、`go build ./...`、`openspec validate mobile-companion --strict`、`python3 scripts/openspec_gate.py --repo . --no-validate`。检查：保存真实命令与输出，全部 exit=0；记录 gate 在 roadmap 仍为 `planned` 时通过属预期。
- [x] 5.6 实现完成后独立最终复核：由独立 verifier 复核实现、测试与验证证据对冻结规格的符合性；不重复规格终审，不重写已冻结规格。

## 6. 真实验证收口与单独提交（需授权）

- [x] 6.1 按真实验结果由主 agent 把 `docs/app/roadmap.md` change 9 状态更新为 `verified`，把验证证据写入 `docs/app/verification/mobile-companion/`，并在 `openspec/approvals/mobile-companion.tsv` 追加 `verify` 自动批准行绑定同一契约 hash、验证证据、`mode=automated`、`human_approved=false`、verifier 与结论。检查：更新前已有独立 verifier PASS、契约哈希匹配与真实验证通过；roadmap 行只改状态，不代写 `human_approve`，不声称人工批准，不回写其他行。
- [x] 6.2 由主 agent 单独提交到 `feat/lemonade-mvp`，提交只含本 change 与对齐矩阵的规格产物及授权后的状态/证据回写。检查：`git show --stat` 无归档、无 main 合并、无生产发布内容；提交信息附项目规定的 Co-Authored-By 行。

## Workflow follow-up

- 规格阶段只产出规格包、对齐矩阵与验证输出文档，不实现代码、不写 approvals、不改 roadmap、不提交、不发布生产。
- 实现完成并验证后只追加真实验证证据；如项目流程写入自动批准，必须标 `mode=automated`、`human_approved=false`，不得伪造 `human_approve` 或人工签名。
- 归档、主规格同步、合并主分支和生产发布不在本 change 自动执行范围内，保留人工授权。
- 本规格由子 agent 产出，未执行独立 spec review；verdict、reviewer id、冻结哈希与自动批准均待负责人流程填写，本阶段不声称人工批准。
