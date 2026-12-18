# Spec Delta

## Purpose

把 change 1–6 已交付的节点运行时、加密传输、Space 授权、桌面视图与发现非授权规则接到一条可验收的 SSH 首次接入路径：桌面端从系统 OpenSSH 配置发现目标并接受手工目标，系统 OpenSSH 完成主机验证和唯一一次连接，签名制品经确认后安装，短期单次票据配合 change 1 的节点自签名登记证明与 owner 授权登记节点，真实运行链路健康检查后关闭 SSH，节点继续经直连或中继在线。本规格覆盖幂等重试、票据消费与重放、主机密钥变化中止、无 Provider/API Key 与极简 UX 门槛，不覆盖生产发布。

## ADDED Requirements

### Requirement: 从系统 SSH 配置发现目标并接受手工输入

桌面端 MUST 列出当前用户 `~/.ssh/config` 中解析前的字面量 Host 别名作为便利入口，并 MUST 接受手工输入 `user@host[:port]`；别名列表不可用时手工输入 MUST 仍可用。配置解析 MUST 由系统 OpenSSH 的 `ssh -G` 完成，连接 MUST 由系统 `ssh` 完成，MUST 保留 Include、Match、ProxyJump、ProxyCommand、证书、ssh-agent、硬件密钥（FIDO2/PIV）、证书认证和主机密钥策略。系统禁止或无法解析配置时 MUST 显示明确原因与稳定错误码 `config_parse_failed`，MUST NOT 假装支持或自行实现第二套 SSH 配置解释器。桌面端 MUST NOT 读取私钥正文、复制私钥或证书、保存 SSH 密码或 agent 套接字，MUST NOT 读取或存储模型密钥。

#### Scenario: 使用已有别名解析目标
- **WHEN** 用户选择一个来自 `~/.ssh/config` 的 Host 别名
- **THEN** 桌面端用系统 `ssh -G` 取得生效的 hostname、user、port、identity、proxy 和主机密钥设置，且不读取私钥正文

#### Scenario: 手工输入目标
- **WHEN** 用户在没有可用别名或别名不可解析时输入 `user@host[:port]`
- **THEN** 桌面端仍进入解析与探测流程，不因别名列表为空而阻止添加机器

#### Scenario: 配置解析被系统拒绝
- **WHEN** 系统 OpenSSH 禁止读取配置或 `ssh -G` 返回无法解析
- **THEN** 桌面端以稳定错误码 `config_parse_failed` 显示明确原因，允许手工输入，不自行解释配置、不绕过系统策略

### Requirement: 系统 OpenSSH 完成主机验证且只连接一次

引导连接 MUST 只由系统 OpenSSH 建立，主机密钥验证 MUST 完全遵循系统 OpenSSH 规则：首次未知主机由用户在系统终端确认，密钥匹配后继续，密钥变化立即中止。桌面端 MUST NOT 设置 `StrictHostKeyChecking=no`，MUST NOT 自动写入或修改 known_hosts，MUST NOT 在应用内覆盖主机密钥失败。一个 `bootstrap_id` 从探测到安装 MUST 使用同一个 SSH 会话；健康检查通过后 MUST 关闭该会话，失败或取消时也 MUST 关闭该会话并清理临时凭据，后续 MUST NOT 自动回退 SSH。

#### Scenario: 首次未知主机由终端确认
- **WHEN** 系统 OpenSSH 报告目标主机密钥未知
- **THEN** 桌面端把确认交给系统终端，用户按 OpenSSH 规则确认后才继续探测，应用不修改 known_hosts

#### Scenario: 主机密钥变化中止
- **WHEN** 系统 OpenSSH 报告目标主机密钥与已知记录不同
- **THEN** 引导以稳定错误码 `host_key_changed` 立即中止，不提示在应用内跳过，不写远端，不登记节点；桌面端不重新签发票据，用户按系统规则处理 known_hosts 后以新作业重试，一键下一步为在本机终端处理主机密钥

#### Scenario: 连接或认证失败
- **WHEN** 系统 `ssh` 连接失败或认证失败
- **THEN** 引导以 `ssh_connect_failed` 或 `auth_failed` 中止，会话关闭，一键下一步为重试连接或查看诊断

#### Scenario: 单次连接与关闭
- **WHEN** 健康检查通过进入完成状态，或作业失败、取消
- **THEN** 桌面端关闭该 SSH 会话并写 `ssh_session.closed_at`，清理临时文件与票据引用，后续会话、文件、审批与事件不经 SSH

### Requirement: 只读探测后展示安装计划并取得确认

执行任何远端写入前，桌面端 MUST 通过已验证的 SSH 会话完成只读探测，取得系统、CPU 架构、磁盘、网络条件、已有 daemon 版本与节点身份、安装目录、服务方式、运行用户、sudo 需求、可用运行路径、将写入的文件、服务变更、登记动作、回滚与卸载方式，并 MUST 展示安装计划。默认运行用户 MUST 等于 SSH 登录用户；系统级服务 MUST 单独显示并确认。检测到不同身份的已有 daemon 时 MUST 停止覆盖（进入 `CONFLICT`），让用户选择采用已有节点或明确替换，MUST NOT 静默删除。签名制品 MUST 只在用户确认安装计划之后安装。确认前的安装计划 MUST 包含制品名称、版本、SHA-256 摘要与验签状态，以及目标机器已安装的 daemon 版本；确认动作 MUST 绑定该计划摘要。

#### Scenario: 写入前只读探测
- **WHEN** 用户选择目标并进入探测
- **THEN** 桌面端只执行只读命令，安装计划字段完整，且远端在确认前没有写入或启动服务

#### Scenario: 运行用户等于 SSH 登录用户
- **WHEN** 探测结果未要求系统级服务
- **THEN** 安装计划的 `run_user` 等于 SSH 登录用户，不以 root 或其他账户运行，且不显示 sudo 提权步骤

#### Scenario: 系统级服务单独确认
- **WHEN** 探测结果显示需要系统级服务或 sudo
- **THEN** 安装计划单独显示运行用户、影响范围与撤销性，并在执行前取得用户确认；sudo 只经系统终端或可信提权接口，应用不保存密码；缺少 sudo 时以 `missing_sudo` 中止，一键下一步为在目标机配置 sudo 后重试

#### Scenario: 已有不同身份节点
- **WHEN** 远端已有不同身份的 lemonade daemon
- **THEN** 引导以稳定错误码 `node_conflict` 进入 `CONFLICT`，停止覆盖，用户选择采用已有节点或明确替换后才继续，不静默删除旧身份；采用已有节点走登记或健康检查，不重新签发票据；替换以新作业用新 `bootstrap_id` 重新探测

#### Scenario: 不支持的平台
- **WHEN** 只读探测发现目标系统不在 macOS/Linux 自动安装范围
- **THEN** 作业以 `unsupported_os` 进入 `FAILED`，一键下一步为查看手动安装说明，不尝试自动写入

### Requirement: 签名制品验签后才安装

桌面端 MUST 从发布渠道取得带签名的 daemon 制品清单与安装包，使用随应用固定内置的发布公钥（pinned release public key）作为唯一信任锚，按 Ed25519 签名方案验证清单签名。签名覆盖的规范载荷 MUST 至少包含制品名称、版本、SHA-256 摘要、目标平台与架构；桌面端 MUST 计算并比对实际下载包的 SHA-256，且 MUST 在验签通过后才能请求提权或写入远端。远端 MUST 写入前使用同一内置发布公钥与规范载荷二次验证签名与摘要，按安装计划写入版本化目录并原子启动 launchd 或 systemd 服务。失败 MUST 保留旧版本和旧身份，停止半成品服务并清理临时文件。扩展的发布公钥集合 MUST 只能随应用签名的正式版本更新，不由远端输入或运行时配置提供。

#### Scenario: 签名与摘要验证
- **WHEN** 桌面端取得带签名的制品清单与安装包
- **THEN** 用内置发布公钥验证清单签名覆盖名称、版本、摘要、平台、架构，并比对安装包 SHA-256，两者通过后才允许提权

#### Scenario: 验签失败不提权
- **WHEN** 发布签名、摘要或远端二次验签失败
- **THEN** 引导以 `artifact_signature_invalid` 或 `artifact_checksum_mismatch` 中止，不请求 sudo、不传输、不写远端、不登记节点

#### Scenario: 远端二次验签成功
- **WHEN** 远端在临时目录对制品完成二次验签和摘要比对
- **THEN** 才写入版本化目录并原子启动服务，保留旧版本和旧身份

#### Scenario: 失败保留旧版本
- **WHEN** 远端安装或启动服务失败，或服务未启动
- **THEN** 旧版本和旧身份保持不变，半成品服务停止，临时文件清理，作业以 `service_not_started` 或其他对应错误码进入 `FAILED` 并给出可重试阶段

#### Scenario: 升级只显示就绪状态
- **WHEN** 已安装节点收到后续版本
- **THEN** 升级经签名制品自更新或系统包管理完成，本 change 只显示升级就绪状态与版本信息，不执行升级、不重新建立 SSH 引导连接

### Requirement: 单次票据登记与重放拒绝

控制面 MUST 为单个 `bootstrap_id` 签发绑定 Space、设备标签、操作人标签、目标区域和权限上限的短期单次 `EnrollmentTicket`，并 MUST 按 `bootstrap_id` 唯一约束与原子消费保证一次登记。票据只是引导期授权上限，MUST NOT 单独构成节点登记授权。票据过期、已使用或被撤销时 MUST 拒绝登记并返回稳定错误码 `ticket_expired`、`ticket_reused` 或 `ticket_revoked`，MUST NOT 创建新节点。票据本体 MUST NOT 进入命令行参数、日志或审计正文。移交边界定义为桌面确认节点已登记并写入本地 `result.node_id`；移交前重放返回同一 `node_id` 与 `replayed=true`，移交后重复请求按 `ticket_reused` 拒绝，不把移交后重放当作成功完成。

#### Scenario: 首次登记成功
- **WHEN** 节点凭未过期且 `ISSUED` 的票据、有效节点自签名证明与 owner 签名授权经出站 HTTPS 登记
- **THEN** 控制面原子消费票据，验证双方签名，记录 `node_id` 与撤销状态，返回 Space 权威公钥与已签名目录快照；节点固定该权威公钥

#### Scenario: 同一票据移交前重放
- **WHEN** 同一 `EnrollmentTicket` 在控制面首次成功登记但桌面尚未完成移交之前再次提交
- **THEN** 控制面返回同一 `node_id` 与 `replayed=true`，不创建新节点、不扩大权限；桌面从同一 `bootstrap_id` 本地作业继续健康检查

#### Scenario: 移交后重放或重复使用
- **WHEN** 同一票据在移交完成后再次提交，或同一 `bootstrap_id` 出示第二张不同票据
- **THEN** 控制面返回 `ticket_reused`，不创建新节点；桌面不得把重放当作成功完成

#### Scenario: 票据过期或撤销
- **WHEN** 票据超过 `expires_at` 或已被控制面撤销
- **THEN** 登记返回 `ticket_expired` 或 `ticket_revoked`，作业中止且不写节点身份

#### Scenario: 并发同一票据登记
- **WHEN** 同一票据被并发登记
- **THEN** 控制面以 `(ticket_id, bootstrap_id)` 原子消费，仅一个请求成功，其余返回同一 `node_id` 与 `replayed=true` 或对应拒绝码，不产生第二个节点

### Requirement: 登记沿用 change 1 双签名契约

登记 MUST 沿用 change 1 契约：daemon 在本地生成 Ed25519 与 X25519 设备密钥，提交由自身密钥按 `lemonade.node-register.v1` 域签名的登记证明（覆盖 `space_id`、`node_id`、两把公钥、名称、nonce、签发与过期时间），并由有效 owner 通过 `lemonade.space-op.v1` 的 `register_node` 操作签名授权；控制面 MUST 在单一写者事务中验证双方签名与票据，创建唯一 active 节点身份，返回并让节点固定 Space 权威公钥与当前已签名目录快照。票据单独存在 MUST NOT 构成登记授权；缺少任一签名、签名无效、过期或跨 Space 时 MUST 拒绝，不创建节点、不递增版本。

#### Scenario: 双签名登记成功
- **WHEN** 节点提交 `lemonade.node-register.v1` 签名的登记证明且 owner 提交 `lemonade.space-op.v1` 的 `register_node` 有效签名授权
- **THEN** 控制面原子创建唯一 active 节点，返回 Space 权威公钥与已签目录快照，节点固定该权威公钥

#### Scenario: 票据单独不构成授权
- **WHEN** 请求只有有效票据但缺少节点自签名证明或 owner 授权
- **THEN** 控制面以稳定授权或签名错误拒绝，不创建节点、不递增版本

#### Scenario: 节点公钥不匹配
- **WHEN** 登记证明中的公钥或节点出示的公钥与既有节点记录不一致
- **THEN** 控制面以 `node_key_mismatch` 拒绝，不创建或覆盖节点，不返回可用节点身份；作业进入 `FAILED`，一键下一步为查看诊断

### Requirement: 票据绑定校验与权限上限

控制面 MUST 在消费票据前校验请求的 Space、设备标签、操作人标签、目标区域与请求角色，任一与票据绑定不一致 MUST 拒绝，错误码为 `ticket_space_mismatch`、`ticket_device_mismatch`、`ticket_operator_mismatch`、`ticket_region_mismatch`、`permission_ceiling_exceeded` 或 `insufficient_role`；票据中的权限上限 MUST 限制本次登记节点的最高权限，MUST NOT 提升既有 Space 角色。发现结果 MUST NOT 用于授权。

#### Scenario: 绑定维度不匹配
- **WHEN** 登记请求的 Space、设备、操作人或区域与票据绑定不一致
- **THEN** 控制面分别返回 `ticket_space_mismatch`、`ticket_device_mismatch`、`ticket_operator_mismatch` 或 `ticket_region_mismatch`，不消费票据、不创建节点

#### Scenario: 权限上限与角色不足
- **WHEN** 请求权限超过票据 `permission_ceiling`，或操作人 Space 角色不足
- **THEN** 控制面返回 `permission_ceiling_exceeded` 或 `insufficient_role`，不创建节点、不扩大权限

### Requirement: 节点登记后经运行链路保持在线

daemon MUST 在本地生成设备密钥，凭单次票据经出站 HTTPS 登记公钥。登记成功后 daemon MUST 取得中继 URL 与短期令牌、直连或 Tailscale 监听配置，主动连接中继或进入可直连状态，发送认证心跳，并用节点自身 Ed25519 密钥签发 `NodeEndpointUpdate` 发布到已签目录。桌面端 MUST 通过真实运行链路完成一次健康检查，确认节点在线、服务可访问、基本能力可用，然后 MUST 关闭 SSH。SSH 关闭后节点 MUST 仍经直连或中继保持在线，撤销 MUST 由控制面驱动，不以 SSH 作为信任根或自动回退。

#### Scenario: 运行时配置与健康检查
- **WHEN** 登记成功
- **THEN** daemon 取得中继 URL/令牌与直连监听配置，发送认证心跳并发布签名 NodeEndpointUpdate；桌面端经真实链路确认节点在线、服务可达、能力可用后才进入完成

#### Scenario: 健康检查后关闭 SSH
- **WHEN** 节点登记完成且真实链路健康检查通过
- **THEN** 桌面端关闭 SSH 会话，节点显示在线，后续会话、文件、审批和事件走直连或中继

#### Scenario: 运行时路径不可达
- **WHEN** 节点登记成功但健康检查无法通过直连或中继到达，或认证心跳/签名端点发布失败
- **THEN** 作业以 `runtime_path_unreachable` 进入 `FAILED`，一键下一步为重试健康检查或查看诊断，不重复安装

#### Scenario: SSH 关闭后仍可达
- **WHEN** 引导 SSH 会话已关闭且节点在线
- **THEN** 客户端仍能经直连或中继访问该节点，且不尝试用 SSH 重连

#### Scenario: 控制面撤销节点
- **WHEN** 控制面撤销已登记节点
- **THEN** 节点按已签目录与撤销状态拒绝访问，撤销收敛不依赖 SSH

### Requirement: 按 bootstrap_id 幂等恢复且不产生重复节点

桌面端 MUST 是本机 `NodeBootstrap` 作业与票据正文的唯一持有者，控制面 MUST 只按 `bootstrap_id` 查找引导状态，MUST NOT 读取本机 SSH 配置或票据正文。每个目标主机 MUST 使用独立且稳定的 `bootstrap_id`，桌面崩溃或主动重试 MUST 从持久化的当前状态和 `retry_stage` 恢复，不重复执行已完成阶段，不产生重复节点。票据在节点登记移交前由桌面本地作业持有：移交前崩溃或丢失票据正文 MUST 只能从同一本地作业恢复，不重新签发新票据；移交后崩溃或过期 MUST NOT 重新签发，按票据状态稳定拒绝。相同版本且相同身份的节点 MUST 直接进入登记或健康检查。取消 MUST 不留半启动服务，临时文件与票据引用 MUST 可清理。多选主机 MUST 拆为独立作业，单台失败 MUST NOT 取消其他主机，批量并发 MUST 有上限。

#### Scenario: 移交前崩溃恢复
- **WHEN** 桌面在票据移交节点前崩溃后以同一 `bootstrap_id` 重试
- **THEN** 从同一本地作业恢复票据正文与已持久化阶段，不重新签发票据，控制面不产生第二节点

#### Scenario: 移交后崩溃或票据失效
- **WHEN** 桌面在节点登记移交后崩溃，或票据已消费、过期、撤销
- **THEN** 不重新签发票据；按 `ticket_reused`、`ticket_expired` 或 `ticket_revoked` 拒绝，已有节点身份从控制面按 `bootstrap_id` 幂等读取，作业进入可恢复 `FAILED` 或按重放返回同一 `node_id`

#### Scenario: 崩溃后重试恢复
- **WHEN** 桌面在安装或登记阶段崩溃后以同一 `bootstrap_id` 重试
- **THEN** 作业从已持久化阶段继续，控制面返回同一 `node_id`，不创建新节点，不重复安装

#### Scenario: 相同版本与身份跳过安装
- **WHEN** 目标节点已安装相同版本且身份一致
- **THEN** 作业直接进入登记或健康检查，不重复写版本化目录

#### Scenario: 多选主机部分失败
- **WHEN** 多台主机并行引导且其中一台失败
- **THEN** 该台进入 `FAILED` 并保留原因，其他主机继续，批量并发不超过配置上限

#### Scenario: 取消不留半启动服务
- **WHEN** 用户在安装中取消作业
- **THEN** 半成品服务停止，临时文件、SSH 会话与票据引用清理，旧版本和旧身份保留

### Requirement: 稳定错误码

桌面端 MUST 区分并展示配置、连接、认证、主机密钥、平台、sudo、冲突、验签、公钥不匹配、票据、服务与运行时状态，每个状态 MUST 使用稳定错误码。连接与安装类错误码固定为 `config_parse_failed`、`ssh_connect_failed`、`auth_failed`、`host_key_unknown`、`host_key_changed`、`unsupported_os`、`missing_sudo`、`node_conflict`、`artifact_signature_invalid`、`artifact_checksum_mismatch`、`node_key_mismatch`、`service_not_started`、`runtime_path_unreachable`。

#### Scenario: 稳定错误码与唯一下一步
- **WHEN** 任一连接或安装异常发生
- **THEN** 界面显示对应稳定错误码的用户可读说明，并只提供一个主要下一步，不出现多个并列主行动

### Requirement: 票据与授权错误码

票据与授权类错误码固定为 `ticket_reused`、`ticket_expired`、`ticket_revoked`、`ticket_space_mismatch`、`ticket_device_mismatch`、`ticket_operator_mismatch`、`ticket_region_mismatch`、`permission_ceiling_exceeded`、`insufficient_role`；每个 MUST 对应唯一主要下一步，不创建新节点、不扩大权限。

#### Scenario: 票据与授权失败
- **WHEN** 票据失效、绑定不匹配、权限超限或角色不足
- **THEN** 界面显示对应稳定错误码的用户可读说明，只提供一个主要下一步，不创建新节点

### Requirement: 一键下一步与诊断收口

每个稳定错误码 MUST 只提供一个主要下一步（重试、在本机终端处理主机密钥、采用已有节点或查看诊断）。日志和诊断 MUST 脱敏 hostname、用户名、密钥路径、known_hosts 和票据，远端输出 MUST NOT 用于拼接本地或远端 shell 命令。

#### Scenario: 运行时路径不可达
- **WHEN** 节点登记成功但健康检查无法通过直连或中继到达
- **THEN** 作业进入 `FAILED`，错误码 `runtime_path_unreachable`，一键下一步为重试健康检查或查看诊断，不重复安装

#### Scenario: 诊断脱敏
- **WHEN** 用户展开失败诊断
- **THEN** 诊断不含票据正文、私钥、密码、agent 套接字、模型密钥、hostname 明文、用户名或 known_hosts 路径

#### Scenario: 远端输出不可拼接命令
- **WHEN** 远端脚本返回不可信输出
- **THEN** 桌面端只把它作为数据记录，不用于拼接本地或远端命令，不触发额外执行

### Requirement: 极简 UX 与无 Provider 入口

添加一台机器的主流程 MUST 至多包含两个产品决策：选择目标、确认安装计划。主机密钥确认、sudo 提权和替换已有节点 MUST 作为系统安全确认单独列出但不计入两个产品决策。普通界面 MUST 只使用机器、会话、进展、风险、下一步等用户词汇，MUST NOT 出现协议、票据、租约、worktree、端点、节点 ID 或内部对象术语，MUST NOT 提供 Provider 或 API Key 配置入口；这些内部信息只进入折叠的「连接详情/诊断」并脱敏。主流程 MUST 声明 `0 新概念`，异常路径 MUST 提供一键下一步，状态 MUST NOT 仅用颜色表达。

#### Scenario: 两个产品决策
- **WHEN** 用户从入口添加一台机器直到安装计划确认
- **THEN** 只要求选择目标和确认安装计划两个产品决策，主机密钥、sudo 和冲突替换作为安全确认单独出现

#### Scenario: 普通界面隐藏内部术语
- **WHEN** 用户打开普通引导界面
- **THEN** 界面不出现 `EnrollmentTicket`、`bootstrap_id`、worktree、租约、端点、协议状态或内部对象名称，且不出现 Provider 或 API Key 入口；内部术语仅在折叠诊断出现

#### Scenario: 异常一键恢复
- **WHEN** 任一稳定错误码出现
- **THEN** 界面用用户词汇说明发生了什么、保留了什么，并只提供一个主要下一步（重试、终端处理主机密钥、采用已有节点或查看诊断）

#### Scenario: 状态不只靠颜色
- **WHEN** 界面显示进行中、成功、失败或过期状态
- **THEN** 每个状态同时提供文字或图标，颜色不是唯一区分手段

### Requirement: 范围与平台边界

首版自动安装 MUST 只支持 macOS 与 Linux 的 launchd/systemd；Windows MUST 使用手动安装，不纳入系统 OpenSSH 自动安装。已有节点的采用与升级管理属于 v1.1 范围；本 change 只处理不同身份 daemon 的冲突停止、采用或替换选择，不实现完整采用与升级管理。本 change MUST 只交付规格，不实现代码、不修改 roadmap、不写 approvals、不归档、不发布生产。工单交付、移动 UI、SuperBot 目标接收、安装后升级执行和 BYOK 模型配置均不在本 change 范围；BYOK 只消费节点只读探测结果，不读取或存储模型密钥。

#### Scenario: 规格阶段边界
- **WHEN** 本 change 的规格包交付
- **THEN** 只包含本规格包与对齐矩阵，不产生业务代码、roadmap 状态变更、approval 记录、主 specs 更新或生产发布

#### Scenario: 已有节点采用属于 v1.1
- **WHEN** 用户请求超出冲突处理的已有节点采用或升级管理
- **THEN** 本 change 不实现该功能，仅保留不同身份冲突时的采用或替换选择，完整采用与升级管理明确属于 v1.1
