# Spec Delta

## Purpose

为自托管 Space 提供零账号的本地信任域能力，管理设备本机生成的密钥、一次性邀请、Space 级角色与节点范围、撤销版本、已签名目录快照和不可变审计证据，不依赖云端账号。

## ADDED Requirements

### Requirement: 零账号创建本地 Space

本机首次创建 Space 时，系统 SHALL 接受本机生成设备的公钥与持有证明，在不创建账号、邮箱、密码或云端凭据的前提下原子创建唯一 Space 与 owner 成员；未认证的远程创建请求 MUST 被拒绝。

#### Scenario: 首次本地初始化
- **WHEN** 本机尚无 Space 且本地所有者提交设备公钥与有效持有证明
- **THEN** 系统创建恰好一个 Space 和一个 active owner 成员并返回 `space_id` 与 Space 权威公钥，不创建任何账号或密码

#### Scenario: 重试或并发初始化
- **WHEN** 同一初始化请求被重复或并发提交
- **THEN** 系统只保留一个 Space 和一个 owner 成员，并返回相同的 `space_id`

#### Scenario: 未认证远程创建
- **WHEN** 未认证的远端请求尝试创建 Space
- **THEN** 系统拒绝请求且不写入 Space 或成员记录

### Requirement: Space 权威密钥隔离

Space 主机 SHALL 为本 Space 在本机生成独立于任何设备密钥的权威签名密钥，并只发布权威公钥与指纹；权威私钥 MUST 仅存在于受保护的本机密钥存储中，不得进入业务数据库、日志、错误、审计正文或导出。

#### Scenario: 签发可验证目录
- **WHEN** Space 创建完成并签发目录快照
- **THEN** 快照可用 Space 权威公钥验签，目录中只出现权威公钥与指纹

#### Scenario: 导出不泄露权威私钥
- **WHEN** 导出数据库、审计、诊断或错误记录
- **THEN** 输出不包含 Space 权威私钥、设备私钥或邀请令牌原值

### Requirement: 设备本机生成密钥

每台新设备 SHALL 在本机生成互不共用的 Ed25519 身份签名密钥和通道静态密钥并提交持有证明；控制面 MUST 只保存公钥、角色、节点范围、状态和授权版本，不保存任何设备私钥。

#### Scenario: 设备初始化并提交公钥
- **WHEN** 新设备在本机初始化并提交有效持有证明
- **THEN** 两把私钥只保存在本机受保护存储，控制面保存的公钥互不相同且可验证对应持有证明

#### Scenario: 持有证明无效
- **WHEN** 设备提交与公钥不匹配或无效的持有证明
- **THEN** 系统拒绝该公钥且不创建待确认认领或成员

### Requirement: 一次性邀请签发与保密

只有具有管理权限的现有 owner 设备 SHALL 能签发短期邀请，邀请绑定目标角色、节点范围和可信时钟过期时间；系统 MUST 只交付一次高熵原始令牌并只保存带域分离摘要，后续查询、日志和审计不得返回令牌原值。

#### Scenario: owner 签发邀请
- **WHEN** 有效 owner 设备签发包含角色、节点范围和过期时间的邀请
- **THEN** 系统返回邀请标识、一次性令牌与过期时间，后续查询只返回状态和元数据且不返回令牌

#### Scenario: 非 owner 签发
- **WHEN** collaborator、viewer、待确认设备或已撤销设备尝试签发邀请
- **THEN** 系统拒绝请求且不创建邀请

#### Scenario: 签发请求重试
- **WHEN** 使用同一幂等键重试已提交的邀请签发请求
- **THEN** 系统返回原邀请元数据，不创建第二个邀请，不再次返回令牌原值且不使原令牌失效（过期或撤销前仍可使用一次）

### Requirement: 邀请单次认领

未加入设备 SHALL 使用邀请令牌和本机公钥提交认领；首个有效认领 MUST 原子绑定邀请、设备公钥与随机数并进入待确认态，同一设备相同证明可幂等重试，其他设备、已使用、已撤销或已过期邀请 MUST 被拒绝。

#### Scenario: 首个设备认领
- **WHEN** 未加入设备提交有效令牌、本机公钥和有效持有证明
- **THEN** 邀请进入待确认态并返回认领标识，设备在所有者确认前不能读取节点或下发命令

#### Scenario: 相同设备重试认领
- **WHEN** 已认领设备用相同令牌、公钥和随机数重试
- **THEN** 系统返回同一认领标识且不创建第二个认领

#### Scenario: 不同设备并发认领
- **WHEN** 两个不同设备并发认领同一未使用邀请
- **THEN** 最多一个认领进入待确认态，另一个请求被拒绝

#### Scenario: 邀请过期或撤销
- **WHEN** 设备使用已过期或已撤销的邀请提交认领
- **THEN** 系统拒绝请求且不创建成员

### Requirement: 邀请撤销与终态不可回退

只有 active owner 设备 SHALL 能撤销尚未接受的邀请；撤销 MUST 在同一事务将 `issued`/`claimed` 邀请置为终态 `revoked`、记录审计与幂等结果，并阻止该邀请的待确认认领继续被确认。非 owner、已撤销设备或终态邀请的重复撤销 MUST 返回稳定拒绝或幂等原状态且不产生额外副作用。

#### Scenario: owner 撤销未接受邀请
- **WHEN** 有效 owner 撤销一个 `issued` 或 `claimed` 邀请
- **THEN** 邀请转为终态 `revoked`，其待确认认领不能确认，系统写入审计且不创建成员

#### Scenario: 非 owner 撤销邀请
- **WHEN** collaborator、viewer 或已撤销设备尝试撤销邀请
- **THEN** 系统拒绝请求且邀请保持原状态

#### Scenario: 重复撤销邀请
- **WHEN** owner 对已处于 `revoked` 的邀请重复提交相同撤销请求
- **THEN** 系统幂等返回原终态，不重复递增版本或产生新的状态副作用

### Requirement: 所有者确认后成员生效

待确认认领 SHALL 仅能由有效 owner 设备确认，并在同一事务中转为 active 成员及授予声明的角色和节点范围；未确认、被拒绝、已过期或已撤销的认领 MUST 不能读取节点、下发命令或占用成员名额。

#### Scenario: owner 确认认领
- **WHEN** 有效 owner 在邀请到期前确认待确认认领
- **THEN** 系统原子创建 active 成员、将邀请标记为 accepted 并将授权版本递增一次

#### Scenario: 非 owner 确认
- **WHEN** 非 owner 设备尝试确认认领
- **THEN** 系统拒绝请求且认领保持原状态

#### Scenario: 过期后确认
- **WHEN** owner 在邀请过期或撤销后尝试确认认领
- **THEN** 系统拒绝请求且不创建成员

#### Scenario: 未确认设备访问
- **WHEN** 处于待确认态的未加入设备尝试读取节点事件或下发命令
- **THEN** 系统以稳定拒绝码拒绝且不泄露节点或会话数据

### Requirement: 角色与节点范围默认拒绝

节点访问与控制命令 SHALL 按 active 成员的角色和节点范围做默认拒绝校验，owner 管理 Space，collaborator 可在授权节点控制并审批，viewer 仅可读取授权节点；请求 MUST 不能通过发现结果、网络地址或旧凭证扩大权限。

#### Scenario: viewer 尝试控制
- **WHEN** viewer 设备向授权节点下发控制命令或提交审批决定
- **THEN** 系统拒绝请求且不改变会话或审批状态

#### Scenario: 超出节点范围
- **WHEN** collaborator 访问或控制其节点范围之外的节点
- **THEN** 系统拒绝请求且不返回该节点的事件或快照

#### Scenario: 授权范围收窄
- **WHEN** owner 移除某成员对某节点的范围授权并签发新目录版本
- **THEN** 后续请求按新范围拒绝，且客户端不能通过请求参数、网络地址或旧快照声明扩大权限

### Requirement: 设备撤销不可恢复

撤销设备 SHALL 原子将该成员置为不可恢复的 revoked、递增 Space 授权/撤销版本并使未接受邀请及旧快照中的该成员授权失效；被撤销身份 MUST 不能通过重试或重新邀请恢复，再入 MUST 使用新设备身份。

#### Scenario: owner 撤销 active 设备
- **WHEN** 有效 owner 撤销一个 active 设备
- **THEN** 成员状态变为 revoked、授权版本递增一次，该设备签发的未接受邀请在同一事务转为 revoked，已接受邀请历史记录不变，重复撤销同一成员不再递增版本

#### Scenario: 非 owner 撤销
- **WHEN** collaborator、viewer 或已撤销设备尝试撤销其他设备
- **THEN** 系统以稳定授权拒绝码拒绝请求且目标成员保持原状态

#### Scenario: 撤销身份再次加入
- **WHEN** 使用被撤销设备的原公钥或原身份认领新邀请
- **THEN** 系统拒绝并保持原成员为 revoked，重新加入必须生成新的设备身份

### Requirement: 最后所有者保护

任何撤销设备、降级角色或收窄范围的操作 MUST 保证 Space 至少保留一个 active owner；当操作会使 active owner 数量变为零时，系统 SHALL 拒绝且不改变成员状态或授权版本。

#### Scenario: 唯一 owner 自撤或降级
- **WHEN** 唯一 active owner 撤销自己或把自身角色改为 collaborator 或 viewer
- **THEN** 系统以 `last_owner_required` 拒绝且成员保持 active，不递增授权版本

#### Scenario: 非 owner 尝试撤销唯一 owner
- **WHEN** collaborator、viewer 或已撤销设备尝试撤销唯一 active owner
- **THEN** 系统先按行为者身份与角色以 `role_denied` 或 `membership_revoked` 拒绝，不进入最后所有者判断，目标成员保持 active

#### Scenario: 并发撤销两个 owner
- **WHEN** 两个仅有的 active owner 并发互相撤销
- **THEN** 单一写者只允许先提交的一个撤销生效；后提交的请求因行为者已被撤销以 `membership_revoked` 拒绝，Space 始终至少保留一个 active owner

#### Scenario: 降级唯一 owner
- **WHEN** 操作试图把唯一 active owner 改为 collaborator 或 viewer
- **THEN** 系统以 `last_owner_required` 拒绝且不递增授权版本

### Requirement: 在线拒绝与离线撤销收敛

在线节点 SHALL 在处理新命令前校验最新已签名目录快照，收到更高撤销版本后立即关闭被撤销设备的活动流并拒绝其命令；离线节点 MUST 在重连后先完成同步，无法同步时只能在快照有限有效期内继续授权，过期后拒绝新命令并保持本机运行。

#### Scenario: 在线撤销立即生效
- **WHEN** 在线节点同步到撤销某设备的新目录版本后该设备发送命令或保持活动流
- **THEN** 节点关闭该活动流并拒绝后续命令且不产生副作用

#### Scenario: 离线节点重连先同步
- **WHEN** 离线节点持有来自随后被撤销设备、尚未写入收件箱的新命令，并在重连时收到更高授权版本
- **THEN** 节点先应用新版本再受理新命令，并拒绝该设备的全部新命令；已写入收件箱且有终态的旧命令按幂等规则返回原终态，不重新执行也不产生新副作用

#### Scenario: 离线超过授权有效期
- **WHEN** 节点持续无法同步且已签名目录快照超过有效期或配置的离线宽限期
- **THEN** 节点拒绝新的远程命令，已运行的本地会话继续但不再接受过期授权

#### Scenario: 客户端伪造时间或复用旧凭证
- **WHEN** 客户端在命令中伪造更早的签发时间或更晚的过期时间，或复用旧快照中的旧凭证以绕过撤销
- **THEN** 节点只使用自身可信时钟和最新有效快照校验，拒绝该命令

### Requirement: 节点身份登记与防覆盖

节点 SHALL 在本机生成独立于桌面和移动设备的 Ed25519 与 X25519 密钥，提交由自身密钥按 `lemonade.node-register.v1` 域签名的登记证明（覆盖 `space_id`、`node_id`、两把公钥、名称、nonce、签发与过期时间），并由有效 owner 通过 `lemonade.space-op.v1` 的 `register_node` 操作签名授权；控制面 MUST 在单一写者事务中验证双方签名并创建唯一 active 节点身份，响应 MUST 返回并让节点固定 Space 权威公钥与当前已签名目录快照。重复同一登记 MUST 返回原结果且不重复递增版本，同一节点标识更换公钥或已撤销节点复用原身份 MUST 被拒绝且不覆盖原记录。

#### Scenario: owner 登记节点
- **WHEN** 节点提交由自身密钥签名的有效登记证明且 owner 提交有效签名授权
- **THEN** 控制面原子创建一个 active 节点记录并保存其公钥、授权版本与登记来源，响应返回 Space 权威公钥、指纹、当前版本与已签名目录快照

#### Scenario: 非 owner 或无效节点证明
- **WHEN** 非 owner 设备提交登记授权，或节点登记证明签名无效、过期、跨 Space 或字段被篡改
- **THEN** 系统以稳定授权或签名错误拒绝且不创建节点、不递增版本

#### Scenario: 重复登记
- **WHEN** 同一节点使用同一登记标识、公钥和相同请求重试
- **THEN** 系统返回原节点记录且不创建第二个节点、不重复递增授权版本

#### Scenario: 公钥冲突或已撤销重登
- **WHEN** 同一节点标识提交不同公钥，或已撤销节点复用原身份重登
- **THEN** 系统分别以 `node_key_conflict` 或 `node_revoked` 拒绝且不修改原节点记录

### Requirement: 已签名目录快照与版本单调

控制面 SHALL 在 active 成员、角色、节点范围或节点状态变化时递增 `auth_version` 并签发新 `directory_seq`；无授权变化时有效期续签 MUST 递增 `directory_seq` 且保持 `auth_version` 与授权状态不变。快照 MUST 绑定 Space、两个版本、签发与有效时间及授权状态；节点 MUST 拒绝签名无效、Space 不符、任一版本倒退或同序号不同摘要的快照，只有 active 节点签名请求可获取或订阅新快照。

#### Scenario: 授权变更签发新快照
- **WHEN** 控制面确认成员、调整范围或撤销设备
- **THEN** 控制面签发 `directory_seq` 与 `auth_version` 都递增且可用 Space 权威公钥验证的目录快照

#### Scenario: 无授权变化的有效期续签
- **WHEN** 当前快照接近 `valid_until` 但授权成员、角色、范围和节点状态未变化
- **THEN** 控制面签发 `directory_seq` 更高、`auth_version` 相同、授权状态相同且 `valid_until` 延长的新快照

#### Scenario: 篡改或跨 Space 快照
- **WHEN** 节点收到签名被篡改或 `space_id` 不匹配的目录快照
- **THEN** 节点拒绝快照并保留最后一次有效授权状态，不应用其中任何变更

#### Scenario: 旧版本重放
- **WHEN** 节点收到 `directory_seq` 更低的旧快照，或相同 `directory_seq` 但摘要不同的快照
- **THEN** 节点拒绝且不降低本地授权版本或延长旧快照有效期

#### Scenario: 未授权节点读取快照
- **WHEN** 未登记、已撤销或签名无效的节点请求目录快照或目录变更订阅
- **THEN** 控制面拒绝且不返回设备、角色或节点目录

### Requirement: 不可变安全审计

Space 初始化、邀请生命周期、认领确认、设备和节点登记/撤销、授权拒绝及目录快照签发 SHALL 写入仅追加审计记录，包含可信时间、Space、行为者、目标、动作、结果、稳定原因码与授权版本；审计 MUST 与权威状态同事务提交且不得记录秘密原值。

#### Scenario: 成功操作审计原子提交
- **WHEN** owner 成功撤销设备
- **THEN** 成员状态、授权版本与对应审计记录在同一事务可见，审计包含行为者、目标、动作、结果和版本

#### Scenario: 拒绝操作仍可审计
- **WHEN** 无权限设备尝试签发邀请或被撤销设备尝试重登
- **THEN** 系统记录稳定原因码且不记录原始令牌、私钥或请求授权头

#### Scenario: 事务回滚
- **WHEN** 状态变更在提交前失败或进程终止
- **THEN** 权威状态与审计记录都不可见，不留下单边成功记录

#### Scenario: 审计不可改删
- **WHEN** 通过正常存储接口尝试更新或删除既有审计记录
- **THEN** 存储拒绝该修改且原记录保持不变

### Requirement: 管理操作单一写者与幂等

Space 管理操作 SHALL 由控制面单一写者原子提交；同一幂等键与相同请求 MUST 返回已存结果且不重复副作用，同一幂等键不同载荷 MUST 返回冲突且不改变权威状态，并发重复 MUST 只提交一次。

#### Scenario: 并发重复管理请求
- **WHEN** 二十个相同初始化、认领确认或撤销请求并发到达
- **THEN** 权威状态只改变一次，所有请求观察到同一对象与同一授权版本

#### Scenario: 幂等键载荷冲突
- **WHEN** 同一幂等键被用于参数不同的管理请求
- **THEN** 系统返回冲突且不修改原状态或原结果

#### Scenario: 提交后崩溃重试
- **WHEN** 管理操作已提交而调用方未收到响应，重启后以相同幂等键重试
- **THEN** 系统返回已存结果且不重复递增版本或创建对象
