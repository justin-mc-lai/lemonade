# Design

## 先定数据形状

本 change 是跨能力规格，核心是先把 `NodeBootstrap`、`EnrollmentTicket`、安装计划和登记结果四份数据形状，以及引导状态机、票据状态机、主机密钥状态机固定下来，再让桌面、控制面和节点按同一语义实现。依赖方向是：桌面本机作业 → 系统 OpenSSH 只读探测 → 用户确认安装计划 → 单次票据与验签制品 → 远端原子安装 → 节点本地密钥登记 → 真实运行链路健康检查 → 关闭 SSH。控制面不读取本机 SSH 配置，不接触 SSH 凭据；SSH 只在一次引导连接内存在，不进入运行时信任。

本 change 只消费 change 1–6 已交付契约，不修改它们；增量仅在桌面本机作业存储中增加 `NodeBootstrap` 持久化授权，作为桌面能力增量在 proposal 的 Modified Capabilities 中显式声明。

### NodeBootstrap 作业形状

`NodeBootstrap` 是桌面 Wails Go 后端持有的本机作业记录，字段固定：

- `bootstrap_id`（稳定 UUID，一次目标主机一条，重试复用同一值）、`space_id`、`initiator_device_id`、`initiator_user_tag`。
- `target`: `{alias, user, host, port, resolved_fingerprint_summary}`。`alias` 为空时表示手工输入；`resolved_fingerprint_summary` 是系统 OpenSSH 报告的主机密钥摘要，只用于展示脱敏确认，不用于绕过 OpenSSH 校验。
- `plan`: `{os, arch, disk_ok, network_paths[], existing_daemon_version, existing_node_identity, install_dir, service_mode, run_user, sudo_required, writes[], service_changes[], enrollment_action, rollback, uninstall, artifact_name, artifact_version, artifact_sha256, signature_state, acknowledged_plan_digest}`。
- `artifact`: `{name, version, sha256, platform, arch, signature_state, checksum_verified, remote_temp_dir}`。
- `result`: `{node_id, daemon_version, service_state, runtime_check, retry_stage, error_code}`，其中 `runtime_check` 为 `{checked_at, path_kind, reachable, capability_ok}`。
- `ssh_session`: `{session_id, host_verified, connected_at, closed_at}`。会话只在引导期保存；健康检查通过、失败或取消时 `closed_at` 必填，且 `connected_at` 到关闭之间只允许一个系统 `ssh` 会话。

`NodeBootstrap` 只存在于桌面本机作业存储；桌面只持久化脱敏诊断，不保存私钥正文、密码、agent 套接字或票据正文。控制面不得以 `bootstrap_id` 之外的字段读取本机作业。

### EnrollmentTicket 票据形状

`EnrollmentTicket` 是控制面签发的短期单次票据，字段固定：

- `ticket_id`、`bootstrap_id`、`space_id`、`device_tag`、`operator_tag`、`target_region`、`permission_ceiling`、`issued_at`、`expires_at`、`used_at`、`state`。

`state` 枚举为 `ISSUED`、`CONSUMED`、`EXPIRED`、`REVOKED`。票据正文只经安全通道交给节点，移交后桌面删除本地票据正文；`ticket_id` 可进诊断但票据本体不进命令行、日志或审计正文。控制面按 `bootstrap_id` 唯一约束签发；同一 `bootstrap_id` 的重复签发请求返回既有票据的脱敏引用，不生成第二张有效票据。移交前桌面崩溃只能从同一 `NodeBootstrap` 本地作业恢复票据正文；移交后不重新签发，按票据状态稳定拒绝。

### 安装计划与登记结果形状

`InstallPlan` 即 `NodeBootstrap.plan`，只有 `sudo_required=false` 或用户已按系统规则完成 sudo 确认时才可执行。系统级服务把 `service_mode=system`、`run_user!=SSH 登录用户` 单独显示并请求确认；`existing_node_identity` 非空且与当前 Space 身份不一致时进入 `CONFLICT` 分支，不静默覆盖。确认计划时把 `acknowledged_plan_digest` 绑定到含制品名称、版本、SHA-256、签名状态与既有 daemon 版本的计划摘要。

`EnrollmentResult` 字段固定：`node_id`、`node_public_key_fingerprint`、`registered_at`、`revocation_state`、`replayed`。节点登记沿用 change 1 契约：daemon 本地生成 Ed25519 与 X25519 密钥，提交 `lemonade.node-register.v1` 域签名的登记证明，owner 以 `lemonade.space-op.v1` 的 `register_node` 操作签名授权，控制面在单一写者事务中验证双方签名与票据，返回并让节点固定 Space 权威公钥与当前已签名目录快照。票据只承载权限上限，不构成独立授权。控制面以 `bootstrap_id` 为幂等键保存节点身份：同一票据移交前重放返回同一 `node_id` 与 `replayed=true`；移交后重复请求或第二张票据返回 `ticket_reused`。

### NodeBootstrap 状态机

状态枚举沿用 PRD §5.7：`PENDING_CONFIRM`、`PROBING`、`INSTALLING`、`ENROLLING`、`HEALTH_CHECK`、`COMPLETED`、`FAILED`、`CANCELLED`，并补充 `HOST_KEY_CHANGED`、`CONFLICT` 两个可恢复中止状态。迁移按当前状态逐条定义：

```text
PENDING_CONFIRM
  → PROBING              (ssh -G 解析；系统 ssh 建立唯一一次连接；只读探测)
  → CANCELLED            (用户在确认前取消)

PROBING
  → HOST_KEY_CHANGED     (OpenSSH 报告密钥变化 → 立即中止)
  → CONFLICT             (已有不同身份 daemon → 停止覆盖)
  → PENDING_CONFIRM      (展示 InstallPlan；用户确认后进入安装)
  → FAILED               (config_parse_failed/ssh_connect_failed/auth_failed/unsupported_os/missing_sudo)

HOST_KEY_CHANGED
  → CANCELLED            (用户放弃或处理 known_hosts 后以新作业重试；本作业不重新签发票据)

CONFLICT
  → PENDING_CONFIRM      (选择采用已有节点：走登记或健康检查，不重新签发票据)
  → PENDING_CONFIRM      (选择替换：以新 bootstrap_id 新作业重新探测；不复用本票)

PENDING_CONFIRM → INSTALLING  (用户确认计划且验签先于提权完成)

INSTALLING
  → ENROLLING            (远端二次验签、版本化目录、原子启动服务成功)
  → FAILED               (artifact_signature_invalid/artifact_checksum_mismatch/service_not_started；保留旧版本)

ENROLLING
  → HEALTH_CHECK         (票据消费、双方签名验证、node_id 返回成功)
  → FAILED               (ticket_*/node_key_mismatch/insufficient_role/permission_ceiling_exceeded)

HEALTH_CHECK
  → COMPLETED            (真实链路通过；关闭 SSH；写 result)
  → FAILED               (runtime_path_unreachable；不重复安装)

COMPLETED / FAILED / CANCELLED
  → 关闭 SSH 会话、清理临时文件与票据引用；保留旧版本和旧身份
```

不变量：

- 每个 `bootstrap_id` 只有一个活跃状态；任何重试都从持久化的当前状态和 `retry_stage` 恢复，不重新执行已完成阶段。
- `INSTALLING` 之前必须完成 `artifact.signature_verified` 与 `artifact.checksum_verified`，且用户已确认计划并绑定 `acknowledged_plan_digest`；验签失败进入 `FAILED`，错误码 `artifact_signature_invalid` 或 `artifact_checksum_mismatch`，不提权、不写远端。
- `ENROLLING` 之前必须存在 `state=ISSUED` 且未过期的票据；票据 `CONSUMED`/`EXPIRED`/`REVOKED` 进入 `FAILED`，错误码 `ticket_reused`/`ticket_expired`/`ticket_revoked`，不创建新节点。移交前重放返回同一 `node_id` 与 `replayed=true`；移交后重放视为 `ticket_reused`，不是成功完成。
- `HEALTH_CHECK` 必须经真实运行链路完成；失败只重试登记或健康检查，不重复安装。
- `COMPLETED` 的 `result.node_id` 非空、`ssh_session.closed_at` 非空；任何 `FAILED`/`CANCELLED` 都清理临时文件与票据引用，保留旧版本和旧身份。
- 多选主机拆为多个 `bootstrap_id` 作业，单台失败不取消其他作业；并发上限由桌面配置限制，逐台显示状态。

### EnrollmentTicket 状态机

```text
ISSUED
  → CONSUMED    (节点首次成功登记，原子写 used_at；返回同一 node_id)
  → EXPIRED     (超过 expires_at 仍未使用)
  → REVOKED     (控制面主动撤销或主机密钥变化中止)

CONSUMED / EXPIRED / REVOKED
  → 拒绝任何登记请求，错误码 ticket_reused / ticket_expired / ticket_revoked

ISSUED 或 CONSUMED 的移交前重放
  → 同一 (ticket_id, bootstrap_id) 返回同一 node_id 与 replayed=true
```

不变量：控制面对 `(ticket_id, bootstrap_id)` 做原子消费；同一票据并发登记只有一个成功，其余返回 `replayed=true` 或对应拒绝码，不产生第二个节点。`bootstrap_id` 相同但票据不同的请求按 `ticket_reused` 拒绝，不生成重复节点。移交边界定义为桌面确认节点已登记并写入本地 `result.node_id`；移交前票据正文只在桌面本地作业，移交后桌面删除票据正文且不重新签发。

### HostVerification 状态机

主机密钥验证全部委托系统 OpenSSH，应用不实现自己的校验器：

```text
UNKNOWN
  → USER_CONFIRMED   (首次未知主机，用户在系统终端按 OpenSSH 规则确认；继续连接)
  → FAILED           (用户未确认或终端确认失败，错误码 host_key_unknown)

USER_CONFIRMED / VERIFIED
  → VERIFIED         (known_hosts 中密钥匹配；继续连接)
  → CHANGED          (OpenSSH 报告密钥变化 → 立即中止，错误码 host_key_changed)

CHANGED
  → CANCELLED        (用户按系统规则处理 known_hosts 后以新作业重试；本票据不复用)
```

不变量：桌面不设置 `StrictHostKeyChecking=no`，不自动写入或修改 known_hosts；`CHANGED` 无法在应用内跳过，只能由用户按系统规则处理 known_hosts 后以新作业重试。`host_key_changed` 与 `auth_failed`、`ssh_connect_failed` 是可区分的稳定错误码。

### 制品验签与远端安装流程

1. 桌面从发布渠道取得带签名的 daemon 制品清单和安装包，用随应用固定内置的发布公钥作为唯一信任锚，验证清单的 Ed25519 签名；签名覆盖制品名称、版本、SHA-256 摘要、平台与架构的规范载荷，并比对安装包 SHA-256，再允许任何提权请求。
2. 桌面通过唯一一次系统 `ssh` 会话，用参数数组调用固定远端脚本，把制品传到受限临时目录；参数经 stdin 传递，远端输出视为不可信输入，不用于拼接本地或远端命令。
3. 远端在写入前用同一内置发布公钥与规范载荷二次验证签名与摘要，检查系统、架构、磁盘和运行路径，按安装计划写入版本化目录并原子切换 launchd/systemd 服务。
4. 需要 sudo 时只通过系统终端或可信提权接口；应用不保存密码。取消或失败时停止半成品服务、关闭 SSH、清理临时文件和票据引用，保留旧版本和旧身份。
5. 安装后的升级经签名制品或系统包管理完成，本 change 只显示升级就绪状态与版本信息，不执行升级、不重新启用 SSH。

### 所有权与边界

- 桌面 Wails Go 后端是唯一能调用本机 OpenSSH、终端和本地 sudo 提示的组件；独占本机 `NodeBootstrap` 作业、票据正文（移交前）、脱敏诊断和唯一一次 SSH 会话。
- 控制面持有 `EnrollmentTicket`、节点身份、公钥和撤销状态；以 `bootstrap_id` 为唯一查询键，不读取 `~/.ssh/config`，不接触 SSH 私钥、密码、硬件密钥或代理套接字。
- 节点 daemon 持有 Ed25519/X25519 设备密钥、服务安装清单和运行时；设备密钥在本地生成，私钥不上行，凭票据与 owner 授权登记公钥，固定 Space 权威公钥并发布签名 NodeEndpointUpdate。
- 中继只转发端到端加密流；安装完成后信任根切换为控制面登记的 daemon 公钥，撤销由控制面驱动，SSH 不参与后续信任，也不作为自动回退。
- 模型密钥只由原 Agent CLI 本机管理；本 change 不读取、不存储、不展示模型密钥。

### UX 与步骤门槛

- 主流程 `≤ 2 个产品决策`：选择目标（别名或手工输入）、确认安装计划。主机密钥确认、sudo 提权和替换冲突节点属于系统安全确认，单独列出但不计入两个产品决策。
- `0 新概念`：普通界面只用机器、会话、进展、风险、下一步等用户词汇；`EnrollmentTicket`、`bootstrap_id`、worktree、租约、端点、协议状态只进折叠的「连接详情/诊断」且脱敏。
- 异常路径一键下一步：每个稳定错误码对应一个主要动作（重试、在本机终端处理主机密钥、查看诊断、采用已有节点或返回列表），不出现多个并列主行动。
- 普通界面和设置中无 Provider 或 API Key 入口；模型配置留在原 Agent CLI。
- 页面按 PRD §6.14 呈现目标、进展、风险与唯一下一步；颜色不单独传意，状态用文字或图标补强；安全确认说明影响、后果和撤销性。

### 验证策略

本阶段只产出规格，以下为后续实现的可复跑验证契约，不在本阶段执行：

- 目标发现与主机密钥：系统 OpenSSH 配置解析、手工输入、硬件密钥、未知主机确认、密钥变化中止、无 `StrictHostKeyChecking` 覆盖，由桌面 Go 测试与注入式 E2E 断言。
- 验签与安装：内置发布公钥签名验证、载荷字段覆盖、远端二次验签、验签先于提权、版本化目录原子切换、失败保留旧版本，由 domain/安装脚本测试与 E2E 断言。
- 票据与幂等：单次消费、移交前重放、移交后拒绝、崩溃恢复、重试不产生重复节点、多选独立作业，由 control/桌面测试与断连重连 E2E 断言。
- 运行时脱离 SSH：中继 URL/令牌与直连监听配置、认证心跳、签名 NodeEndpointUpdate、真实链路健康检查、关闭 SSH 后直连或中继在线、撤销由控制面驱动，由 transport/节点 E2E 断言。
- UX 与诊断：两个产品决策、`0 新概念`、异常一键下一步、无内部术语与无 Provider 入口，由 UI E2E 与类型/文案检查断言。
- 独立审查：冻结本规格包与对齐矩阵后由独立 verifier 终审，只把 blocker/major 判阻断；PASS 后冻结哈希并按 `mode=automated`、`human_approved=false` 记录自动批准，不声称人工批准。
