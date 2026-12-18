# Tasks

## 1. 规格与对齐

- [x] 1.1 完成 `proposal.md`/`design.md`/`specs/local-space-and-lan-discovery/spec.md` 与 `docs/app/verification/local-space-and-lan-discovery/prd-traceability.md` 全文一致性自检：确认 requirements 覆盖一次配对/节点独立/候选非授权/5 秒降级/离线门控与幂等/共享状态词汇/无 Provider/UX 门槛/范围边界；确认无代码、roadmap、approvals、生成文件或其他文档改动。检查：`git status --short` 仅出现本 change 与对齐矩阵两棵目录；用脚本比对 6 份产物中的 requirement 名称与矩阵行一一对应。
- [x] 1.2 `openspec validate local-space-and-lan-discovery --strict` 通过；`python3 scripts/openspec_gate.py --repo . --no-validate` 在 roadmap change 6 仍为 `planned` 时实测通过（门禁跳过 planned 行）。检查：保存两条命令真实 stdout/stderr 与 exit=0，不修改 roadmap 或 approvals。
- [x] 1.3 计算契约哈希：按 `scripts/openspec_gate.py::sha256_change` 同算法，对 `openspec/changes/local-space-and-lan-discovery/` 下除 `tasks.md` 与 `.openspec.yaml` 外的文件按相对路径排序，`sha256(rel_path + b"\0" + bytes)` 累积。检查：用一条 Python 命令重算并与报告值一致；哈希只在独立评审 PASS 后冻结，本阶段不写入 approvals。

## 2. 独立评审与自动批准（规格冻结后）

- [x] 2.1 独立 verifier 终审冻结规格包：审查范围仅为 `proposal.md`、`design.md`、`tasks.md`、`specs/local-space-and-lan-discovery/spec.md` 与对齐矩阵；只把 blocker 和 major 判为阻断，minor 记录不阻断、不触发额外返修轮次；覆盖需求覆盖、场景可验证性、跨产物一致性、与 change 1/2/5 契约冲突、任务可执行性和未确认事项。检查：审查者非本规格作者，输出 reviewer id、verdict 与 blocker/major/minor 计数。
- [x] 2.2 终审 PASS 后把结论写入 `docs/app/verification/local-space-and-lan-discovery/spec-review-2026-12-17-round1.md`，记录 reviewer id、verdict、blocker/major/minor 数与证据命令真实输出。检查：blocker 或 major 非零则不进入冻结与批准，先按收敛规则返修并重跑 1.2。
- [x] 2.3 按个人自动评审流绑定契约哈希，记录 `mode=automated`、`human_approved=false`、`verifier=<id>`、`conclusion=PASS`，evidence 指向 2.2 报告；不伪造 `human_approve`，不代签人工批准，不声称人工审批。检查：approval 行由 verifier 流程写入 `openspec/approvals/local-space-and-lan-discovery.tsv` 的 `plan_review` 与 `auto_approve` 行，哈希与 1.3 一致；本规格阶段不创建该 approvals 文件。

## 3. Space 级配对与授权实现

- [x] 3.1 复用 change 1 的一次性邀请与目录签名，派生 `SpaceMember{space_id, device_id, member_state, role, node_scope, auth_version, directory_seq, credential_expires_at, authority_public_key}`；配对一次即可列出同 Space 全部已授权节点。检查：Go 测试断言配对后成员视图覆盖全部授权节点、无逐台配对字段；撤销/角色/范围/过期/跨 Space 场景返回稳定错误码且不泄露节点列表。
- [x] 3.2 节点 `AuthorizationDecision` 只消费已签目录公钥、设备凭证、角色、节点范围、撤销版本与有效期，拒绝把 mDNS/IP/Tailscale 身份作为授权输入。检查：Go 测试注入伪造发现提示与未授权设备，断言握手固定公钥失败或 `role_denied`/`membership_revoked`/`node_out_of_scope`，无业务请求发出。

## 4. 候选发现与确定性路径降级实现

- [x] 4.1 统一 `DirectCandidate{Kind, Source, Address}` 与 `CandidatePool` 转换：mDNS 严格五键、二维码/邀请标明 Kind、目录/缓存端点提示绑定节点 ID 与公钥指纹；按 `(node_id, kind, address)` 去重、稳定排序 `tailscale` → `lan`（来源 `tailscale`、`mdns`、`qr`、`directory`、`cache`）、上限 8。检查：Go 测试断言伪造/未绑定候选被丢弃、去重后来源优先级正确、排序可复现。
- [x] 4.2 复用 `PathSelector`/`PathBudget`：整体默认 3 秒、硬上限 5 秒，`RelayReserve` 默认 1 秒，mDNS 超时 `min(1s, 剩余直连预算)`，直连结束后在预留内尝试中继；降级原因保留在 `PathResult.discovery`。检查：Go 测试覆盖组播阻断、静默超时、AP 隔离、阻塞 Browse、8 个不可达候选，断言总耗时 ≤3 秒（上限 5 秒）、中继被尝试、`kind=relay`、`source=relay`、降级原因非空且无 goroutine 泄漏。
- [x] 4.3 无可用路径返回 `path_unavailable` 与完整 `attempts[]`（脱敏地址、稳定错误码）。检查：Go 测试断言失败记录字段完整且不含地址明文或密钥，界面可按一键重试消费该结果。

## 5. 控制面离线门控与幂等恢复实现

- [x] 5.1 实现 `OfflineGate` 状态机 `ONLINE → DEGRADED_OFFLINE → RECONNECTING → ONLINE`：离线时保留节点会话/事件/租约与直连读、已有中继租约内继续；暂停新配对、撤销同步、新工单、SuperBot 调度、新中继授权与租约续期及全局目录写。检查：Go 测试逐项断言允许与暂停集合，断言客户端 `freshness=stale` 且显示「控制面离线 / 节点直连可用」。
- [x] 5.2 重连按幂等键补齐：验签并校验 `directory_seq`/`auth_version` 单调，pending 操作去重，重复请求 `replayed=true`，不重复创建对象或调度 SuperBot。检查：Go 测试覆盖重复补齐、版本倒退拒绝、旧状态转换不重放、过期凭证/快照 fail-closed。

## 6. 共享状态词汇、诊断与 UX 实现

- [x] 6.1 定义共享 `ConnectionStatus`/`ControlPlaneStatus`/`Freshness` 与状态字典、文案表为单一来源，桌面和未来移动端引用同一定义。检查：类型生成或镜像检查通过；Go 测试断言状态含义与文案唯一来源，移动端不另建字典。
- [x] 6.2 普通视图只显示用户词汇；路径、候选来源、端点、mDNS/TXT/Noise、票据、租约、worktree 只进折叠诊断且脱敏；无 Provider/API Key 入口。检查：浏览器或 CLI E2E 断言默认 DOM/输出不含内部术语与凭据字段，诊断展开后仅含脱敏信息；代码路径审查无模型密钥读取。
- [x] 6.3 UX 步骤门槛：配对 ≤2 步、添加机器产品决策 ≤2（SSH 属 change 7）、审批 ≤2、选择节点已有 Agent 与已配置模型 ≤2、SuperBot 自动选择 0 步、`0 新概念`、异常一键下一步、颜色非唯一状态。检查：E2E 步骤计数断言记录 `0 账号 / 0 网络配置 / 0 新概念`，新概念无未解释项，状态文字/图标断言通过，系统安全确认单独计。

## 7. 端到端与验证收口

- [x] 7.1 真实多节点 E2E：一次扫码配对后查看全部授权节点；创建者关机后其他节点直连读继续；mDNS 阻断/AP 隔离下 5 秒内降级并显示路径；控制面离线保留会话与直连读、暂停全局写。检查：保存 E2E 输出与断言日志到 `docs/app/verification/local-space-and-lan-discovery/`，包含真实命令与耗时。
- [x] 7.2 断连重连 E2E：离线期间写操作被拒或暂停，重连按幂等键补齐且单调，过期凭证 fail-closed。检查：Go E2E 测试通过并留下输出，断言无重复对象/重复调度。
- [x] 7.3 全量验证：`GOPROXY=off go test -race -count=1 ./...`、`go vet ./...`、`go build ./...`、`openspec validate local-space-and-lan-discovery --strict`、`python3 scripts/openspec_gate.py --repo . --no-validate`。检查：保存真实命令与输出，全部 exit=0；若 gate 在 roadmap 仍为 planned 时通过，记录该预期行为。
- [x] 7.4 按真实验结果由主 agent 把 `docs/app/roadmap.md` change 6 状态更新为 `verified`，并把验证证据写入 `docs/app/verification/local-space-and-lan-discovery/`；更新 roadmap 与 approvals 前必须已有独立 verifier PASS、契约哈希匹配与真实验证通过。检查：roadmap 行仅状态改为 `verified`，不代写 `human_approve`，不声称人工批准，不回写其他行。
- [x] 7.5 由主 agent 单独提交到 `feat/lemonade-mvp`，提交只含本 change 与对齐矩阵的规格产物（及授权后的状态/证据回写）。检查：`git show --stat` 无归档、无 main 合并、无生产发布内容；提交信息结束附项目规定的 Co-Authored-By 行。

## Workflow follow-up

- 规格阶段只产出规格包与对齐矩阵，不实现代码、不写 approvals、不改 roadmap、不提交。
- 实现完成并验证后只追加真实验证证据；如项目流程写入自动批准，必须标 `mode=automated`、`human_approved=false`，不得伪造 `human_approve` 或人工签名。
- 归档、主规格同步、合并主分支和生产发布不在本 change 自动执行范围内，保留人工授权。
