# Tasks

## 1. 规格与对齐

- [x] 1.1 完成 `proposal.md`、`design.md`、`specs/ssh-node-bootstrap/spec.md` 与 `docs/app/verification/ssh-node-bootstrap/prd-traceability.md` 的全文一致性自检：确认 requirements 覆盖 SSH 别名与手工输入、系统 OpenSSH 单次主机验证与连接、验签后安装、单次票据与重放、change 1 双签名登记契约、运行时配置与健康检查、SSH 关闭后直连或中继在线、主机密钥变化中止、按 `bootstrap_id` 幂等、无 Provider 入口与模型密钥读写、普通 UI 隐藏内部术语、UX 两个产品决策与 `0 新概念`、异常一键下一步、稳定错误码、不发布生产；确认 design 的数据形状与状态机逐项对应 spec requirement。检查：`git status --short` 只出现本 change 与对齐矩阵两棵目录；用脚本比对四份产物中的 requirement 名称与矩阵行一一对应。
- [x] 1.2 运行 `openspec validate ssh-node-bootstrap --strict`；运行 `python3 scripts/openspec_gate.py --repo . --no-validate`。检查：保存两条命令真实 stdout/stderr 与 exit=0；roadmap change 7 仍为 `planned` 时 gate 跳过该行是预期行为，不修改 roadmap 或 approvals。
- [x] 1.3 按 `scripts/openspec_gate.py::sha256_change` 算法计算契约哈希：对 `openspec/changes/ssh-node-bootstrap/` 下除 `tasks.md` 与 `.openspec.yaml` 外的文件按相对路径排序，累积 `sha256(rel_path + b"\0" + raw_bytes)`。检查：用一条 Python 命令重算并与报告值一致；哈希只在独立评审 PASS 后冻结，本阶段不写入 approvals、不声称人工批准。

## 2. 独立评审与自动批准（规格冻结后，需授权）

- [x] 2.1 由非本规格作者的独立 verifier 终审冻结规格包：审查范围仅为 `proposal.md`、`design.md`、`tasks.md`、`specs/ssh-node-bootstrap/spec.md` 与本对齐矩阵；只把 blocker 和 major 判为阻断，minor 记录不阻断、不触发额外返修轮次；覆盖需求覆盖、场景可验证性、跨产物一致性、与 change 1/2/4/5/6 契约冲突、任务可执行性和未确认事项。检查：输出 reviewer id、verdict 与 blocker/major/minor 计数。
- [x] 2.2 终审 PASS 后把结论写入 `docs/app/verification/ssh-node-bootstrap/spec-review-2026-12-18-round1.md`，记录 reviewer id、verdict、blocker/major/minor 数与证据命令真实输出。检查：blocker 或 major 非零则不冻结、不批准，先按收敛规则返修并重跑 1.2；最多两轮返修。
- [x] 2.3 按个人自动评审流绑定契约哈希，记录 `mode=automated`、`human_approved=false`、`verifier=<id>`、`conclusion=PASS`，evidence 指向 2.2 报告；审批行由 verifier 流程写入 `openspec/approvals/ssh-node-bootstrap.tsv` 的 `plan_review` 与 `auto_approve` 行，哈希与 1.3 一致。检查：不伪造 `human_approve`，不代签人工批准，不声称人工审批；本规格阶段不创建该 approvals 文件，不取得归档或发布授权。

## 3. 目标发现、主机验证与安装计划

- [x] 3.1 实现系统 OpenSSH 目标发现：`HostAlias` 列表只读枚举 `~/.ssh/config` 字面量别名，`ssh -G` 解析生效配置，手工 `user@host[:port]` 走同一解析路径；保留硬件密钥；不读取私钥正文、不复制凭据、不保存密码或 agent 套接字、不读取模型密钥。检查：Go 测试断言别名列表与手工输入都能解析，系统禁止配置返回 `config_parse_failed` 且不自行解释配置；无凭据字段进入状态或日志。
- [x] 3.2 实现 `HostVerification` 与唯一 SSH 会话：未知主机交给系统终端确认，密钥变化以 `host_key_changed` 中止且重试用新作业不复用票据，不设置 `StrictHostKeyChecking=no`、不改写 known_hosts；单个 `bootstrap_id` 从探测到安装使用一个会话，失败与取消也关闭会话。检查：Go 测试或注入 E2E 断言密钥变化中止、无远端写入、无应用内覆盖、会话计数为 1、`ssh_session.closed_at` 非空。
- [x] 3.3 实现只读探测与 `InstallPlan`：探测系统、架构、磁盘、网络、已有 daemon 版本与身份、安装目录、服务方式、运行用户、sudo 需求、运行路径、写入文件、服务变更、登记动作、回滚和卸载；计划绑定制品名称、版本、SHA-256、签名状态与既有 daemon 版本摘要；默认 `run_user` 等于 SSH 登录用户；系统级服务单独确认；已有不同身份进入 `CONFLICT` 并只做采用/替换选择。检查：Go 测试断言确认前无写操作，冲突时不覆盖旧身份，计划字段完整且 sudo 不写入应用状态。

## 4. 验签安装、票据登记与幂等恢复

- [x] 4.1 实现内置发布公钥验签与远端二次验签：用固定信任锚验证 Ed25519 清单签名覆盖名称、版本、摘要、平台、架构，比对安装包 SHA-256，验签先于提权；远端用同一信任锚二次验签后写入版本化目录并原子启动服务。检查：Go 测试与脚本 E2E 断言验签失败不提权、远端验签成功才写入、失败保留旧版本、无 shell 拼接。
- [x] 4.2 实现 `EnrollmentTicket` 控制面签发、原子消费、绑定校验与票据状态机：按 `bootstrap_id` 唯一约束签发，绑定 Space、设备、操作人、区域与权限上限；移交前重放返回同一 `node_id` 与 `replayed=true`，移交后重复或第二张票据返回 `ticket_reused`；过期、撤销、绑定不匹配、权限上限和角色不足分别返回稳定错误码；票据正文不入命令行、日志与审计正文。检查：Go 测试与并发测试断言同一票据只有一个登记成功、重复 `bootstrap_id` 不创建新节点、日志无票据正文。
- [x] 4.3 实现 change 1 双签名登记契约与节点公钥不匹配中止：daemon 本地生成 Ed25519/X25519 密钥，提交 `lemonade.node-register.v1` 登记证明，owner 以 `lemonade.space-op.v1` 的 `register_node` 授权；控制面验证双方签名，返回并让节点固定 Space 权威公钥与已签目录快照；公钥不匹配以 `node_key_mismatch` 拒绝且不注册。检查：Go 测试断言双签名缺失或无效时拒绝、`node_key_mismatch` 无节点写入、权威公钥被固定。
- [x] 4.4 实现 `NodeBootstrap` 状态机与按 `bootstrap_id` 幂等恢复：每个状态有明确出边，持久化阶段与 `retry_stage`，移交前崩溃从桌面本地作业恢复票据，移交后不重签，相同版本与身份直接进入登记或健康检查；多选主机拆为独立作业，单台失败不取消其他，并发有上限。检查：Go 测试覆盖每个状态出边和每个阶段崩溃恢复点，断言 `node_id` 唯一、重放返回 `replayed=true`、并发不超上限。
- [x] 4.5 实现登记后运行时配置、认证心跳与真实链路健康检查：daemon 取得中继 URL/令牌与直连监听配置，发送认证心跳并发布签名 `NodeEndpointUpdate`；桌面端完成一次真实健康检查后关闭 SSH。检查：E2E 断言健康检查通过前不写 `COMPLETED`，心跳与端点发布失败以 `runtime_path_unreachable` 中止，关闭 SSH 后仍可经直连或中继访问，撤销由控制面驱动。

## 5. UX、诊断与端到端验证

- [x] 5.1 实现普通界面与折叠诊断：主流程只保留选择目标和确认安装计划两个产品决策，`0 新概念`，异常一键下一步且只有一个主行动；内部术语只进折叠诊断并脱敏；无 Provider 或 API Key 入口、不读取或存储模型密钥；状态不只靠颜色；普通界面用机器/会话/进展/风险/下一步词汇。检查：浏览器或 CLI E2E 断言默认 DOM/输出不含内部术语与凭据字段，展开诊断仅含脱敏信息，模型配置入口不存在。
- [x] 5.2 真实 SSH E2E：macOS/Linux 目标从别名或手工输入接入，展示绑定制品摘要的计划，验签安装，单次票据与双签名登记，运行时配置与健康检查后关闭 SSH，节点仍经直连或中继在线。检查：保存 E2E 输出与断言日志到 `docs/app/verification/ssh-node-bootstrap/`，包含真实命令、耗时与稳定错误码。
- [x] 5.3 异常与竞态 E2E：主机密钥变化、重复票据、移交前重放、票据过期或撤销、票据绑定不匹配、权限上限与角色不足、验签失败、节点公钥不匹配、服务未启动、运行时路径不可达、多选主机部分失败、移交前后崩溃重试、取消安装。检查：Go 测试与 E2E 断言每个稳定错误码可区分、一键下一步存在且唯一、无重复节点、无半成品服务、无凭据泄漏。
- [x] 5.4 全量验证：`GOPROXY=off go test -race -count=1 ./...`、`go vet ./...`、`go build ./...`、`openspec validate ssh-node-bootstrap --strict`、`python3 scripts/openspec_gate.py --repo . --no-validate`。检查：保存真实命令与输出，全部 exit=0；gate 在 roadmap 仍为 `planned` 时通过属于预期，记录该事实。

## 6. 真实验证收口与单独提交（需授权）

- [x] 6.1 按真实验结果由主 agent 把 `docs/app/roadmap.md` change 7 状态更新为 `verified`，并把验证证据写入 `docs/app/verification/ssh-node-bootstrap/`。检查：更新前已有独立 verifier PASS、契约哈希匹配与真实验证通过；roadmap 行只改状态，不代写 `human_approve`，不声称人工批准，不回写其他行。
- [x] 6.2 由主 agent 单独提交到 `feat/lemonade-mvp`，提交只含本 change 与对齐矩阵的规格产物及授权后的状态/证据回写。检查：`git show --stat` 无归档、无 main 合并、无生产发布内容；提交信息结束附项目规定的 Co-Authored-By 行。

## Workflow follow-up

- 规格阶段只产出规格包与对齐矩阵，不实现代码、不写 approvals、不改 roadmap、不提交、不发布生产。
- 实现完成并验证后只追加真实验证证据；如项目流程写入自动批准，必须标 `mode=automated`、`human_approved=false`，不得伪造 `human_approve` 或人工签名。
- 归档、主规格同步、合并主分支和生产发布不在本 change 自动执行范围内，保留人工授权。
