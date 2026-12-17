# Spec Delta

## Purpose

为节点 daemon 提供单一写者可恢复的受管会话运行实例、按序持久事件、快照续传、签名幂等命令、审批状态机和适配器边界，使后续真实 Agent 与网络接入不改变核心运行时语义。

## ADDED Requirements

### Requirement: 节点运行时单一写者与原子提交

节点 daemon SHALL 由单一写者串行提交会话、事件、命令收件箱、审批与 outbox 变更；权威状态、对应持久事件和 outbox MUST 在同一事务原子可见，崩溃后不得暴露半完成状态，同一数据目录 MUST 只允许一个活动写者。

#### Scenario: 并发写入串行化
- **WHEN** 多个命令并发修改同一会话并追加事件
- **THEN** 提交形成无丢失更新的全序，序号与状态一致

#### Scenario: 事务部分失败
- **WHEN** 写入权威状态后追加事件或 outbox 失败并回滚事务
- **THEN** 三类记录均不可见，没有状态与事件不一致

#### Scenario: 重复启动节点进程
- **WHEN** 第二个 daemon 尝试打开已被占用的同一节点数据目录
- **THEN** 第二个实例启动失败且不对数据库执行任何写入

### Requirement: 会话运行实例状态机

每个受管运行 SHALL 绑定唯一 `SessionIncarnation`、所属 `Session` 与单调 `control_epoch`；只有合法迁移可改变状态，`exited` 与 `failed` MUST 为终态，恢复已退出或失败会话 MUST 创建新运行实例而不复活旧实例。

#### Scenario: 合法生命周期迁移
- **WHEN** 受管运行依次经历创建、运行、等待审批、恢复运行、等待输入、暂停、恢复并退出
- **THEN** 每次合法迁移都持久化新状态、递增相关游标并追加对应状态事件

#### Scenario: 非法状态迁移
- **WHEN** 向 `exited` 或 `failed` 运行实例发送回到 `running` 的迁移
- **THEN** daemon 拒绝迁移且不修改持久状态

#### Scenario: 恢复终端运行
- **WHEN** 用户恢复已退出会话的原生上下文
- **THEN** daemon 保留原 `session_id` 并创建新的 `incarnation_id`，旧实例保持终态

### Requirement: 本地接管递增会话纪元

本机用户接管或从暂停恢复受管会话前，daemon SHALL 先退出当前控制边界、递增 `control_epoch` 并持久化状态，再接受新的控制；使用旧 epoch 的延迟命令 MUST 被拒绝且不产生副作用。

#### Scenario: 本机接管使旧命令失效
- **WHEN** 本机用户接管会话时已有一个使用旧 epoch 的远端命令稍后到达
- **THEN** daemon 先完成暂停与 epoch 递增，随后以过期 epoch 拒绝该命令且不改变会话

#### Scenario: 暂停后恢复
- **WHEN** 会话从 `paused` 恢复为运行态
- **THEN** daemon 递增 epoch，暂停前签发的命令不能作用于新控制边界

### Requirement: 事件序号与不可变性

节点 SHALL 为每个 stream 分配从 1 开始连续单调的 `seq` 与全局唯一 `event_id`，按追加顺序不可变持久化；排序 MUST 以 `seq` 为准，`occurred_at` 只用于展示，已提交事件不得更新或删除。

#### Scenario: 并发追加序号连续
- **WHEN** 多个生产者在同一 stream 上并发追加事件
- **THEN** 已提交事件获得连续且不重复的 `seq` 与唯一 `event_id`

#### Scenario: 时间戳不决定顺序
- **WHEN** 两个事件的 `occurred_at` 相同或时钟回拨
- **THEN** 回放仍按 `seq` 顺序返回

#### Scenario: 已提交事件不可改删
- **WHEN** 通过正常存储接口尝试更新或删除已提交事件
- **THEN** 存储拒绝操作且原事件保持不变

### Requirement: 秘密正文不进入事件日志

标记为 `secret` 的事件载荷 MUST 不写入持久事件日志，只能保存节点内容存储中的不透明引用与摘要；事件查询、outbox、日志和审计 MUST 不返回秘密正文。

#### Scenario: 写入秘密可见性事件
- **WHEN** 适配器报告仅带内联正文的 `secret` 事件
- **THEN** daemon 以 `secret_inline_payload` 拒绝写入，事件表与日志中不存在正文；只有带不透明内容引用与摘要的 `secret` 事件才被接受

#### Scenario: 读取秘密事件引用
- **WHEN** 已授权客户端请求读取 `secret` 事件
- **THEN** 响应只含内容引用、摘要和元数据，不通过事件日志返回秘密正文

### Requirement: outbox 至少一次与去重

权威状态、对应持久事件与 outbox SHALL 同事务提交；outbox 投递 MUST 采用至少一次语义，失败重试不得改变 `event_id` 或 `seq`，消费者 MUST 按 `event_id` 去重。

#### Scenario: 发布后崩溃重试
- **WHEN** outbox 投递成功后进程在记录确认前崩溃并重试
- **THEN** 同一条事件以相同 `event_id` 与 `seq` 再次发送，消费者只应用一次

#### Scenario: 状态与 outbox 原子性
- **WHEN** 权威状态写入成功而 outbox 写入失败
- **THEN** 整个事务回滚，不出现无对应事件的状态变化

### Requirement: 快照与断线续传

订阅 SHALL 从与当前状态同一事务一致的快照和 `snapshot_seq` 开始，再按 `seq` 补齐后续事件；重复 `event_id` 被忽略，缺口被补齐，游标早于保留窗口时 MUST 返回 reset 与新快照而非静默跳号。

#### Scenario: 热快照一致性
- **WHEN** 写事务与读取快照并发发生
- **THEN** 快照对应唯一 `snapshot_seq`，从该序号之后订阅不会丢失或重复已提交状态

#### Scenario: 断线后补齐
- **WHEN** 客户端在 `seq=5` 断线，事件 6 到 20 仍在保留窗口内并重新订阅
- **THEN** 系统按序返回 6 到 20 再转入实时流，重复投递的事件按 `event_id` 去重

#### Scenario: 游标早于保留窗口
- **WHEN** 客户端请求的 `after_seq` 早于已清理水位
- **THEN** 系统返回 `reset=true`、当前快照和 `snapshot_seq`，随后只发送该序号之后的事件

### Requirement: 慢订阅背压隔离

每个实时订阅 SHALL 使用有界缓冲与写入超时，慢客户端 MUST 只导致自身订阅以可重试原因断开，不得阻塞持久事件写入或其他订阅者。

#### Scenario: 慢客户端被隔离
- **WHEN** 一个订阅者停止读取并超过缓冲上限或写入超时
- **THEN** 只有该订阅以可重试的背压原因关闭，写者继续提交，其他订阅者继续收到完整事件

#### Scenario: 慢客户端恢复
- **WHEN** 被背压断开的客户端从最后收到的 `seq` 重新订阅
- **THEN** 在保留窗口内补齐缺失事件且不重复效果

### Requirement: 签名命令统一校验

每条控制命令 SHALL 携带唯一 `command_id`、Space、目标、行为者与设备、签发/过期时间、前置条件、载荷哈希和有效 Ed25519 签名；对尚未存在的新命令，daemon MUST 在执行前校验域分离签名、成员、角色、节点范围、撤销版本、可信时钟有效期和前置状态，失败只返回稳定拒绝且不产生业务状态或工具副作用；确定性拒绝写入 `rejected` 终态与 `command.rejected` 事件。

#### Scenario: 篡改签名覆盖字段
- **WHEN** 命令的 Space、目标、类型、时间、前置条件或载荷在签名后被修改
- **THEN** daemon 拒绝签名校验且不改变任何状态

#### Scenario: 无权限或已撤销设备
- **WHEN** 已撤销、待确认、角色不足或节点范围外的设备提交使用新 `command_id` 的有效签名命令
- **THEN** daemon 返回稳定授权拒绝码且不执行动作

#### Scenario: 可信时钟判定过期
- **WHEN** 命令按 daemon 自身时钟已超过 `expires_at`，即使客户端声称时间未过期
- **THEN** daemon 拒绝命令且不产生效果

#### Scenario: 前置条件不匹配
- **WHEN** 命令声明的 epoch、状态或 expected_seq 与当前会话不一致
- **THEN** daemon 拒绝命令并保持当前状态

#### Scenario: 跨目标或跨用途重放
- **WHEN** 已签名命令被改投另一目标、另一 Space 或另一签名用途
- **THEN** 改投另一签名用途因域标签不匹配而验签失败；改投另一目标或 Space 因签名覆盖字段不匹配而验签失败；两者均被拒绝且不改变状态

### Requirement: 命令收件箱幂等

节点 SHALL 在验签并确认设备身份后按 `command_id` 查询持久收件箱；同一 ID 与相同签名信封 MUST 返回已存状态或终态且不再次执行，同一 ID 不同载荷 MUST 冲突拒绝，并发重复 MUST 至多产生一次效果；只有新命令才进行当前授权、有效期和前置校验，拒绝与过期终态 MUST 保留。

#### Scenario: 并发重复命令
- **WHEN** 二十个相同签名命令并发提交
- **THEN** 只产生一次状态迁移与副作用，所有请求得到同一终态结果

#### Scenario: 完成后重试
- **WHEN** 客户端在命令完成后以相同 ID 和载荷重试
- **THEN** 返回已存终态结果且不追加重复业务事件或效果

#### Scenario: 条件变化后的已有终态重试
- **WHEN** 命令完成或拒绝后会话状态、epoch、授权或有效期已变化，客户端以相同 ID 和相同签名信封重试
- **THEN** 系统在验签后直接返回原终态，不重新评估授权或前置条件，也不产生新效果

#### Scenario: 同 ID 不同载荷
- **WHEN** 客户端用已存在的 `command_id` 提交不同载荷、目标或签名者
- **THEN** 返回冲突拒绝且不修改原命令记录或业务状态

#### Scenario: 拒绝或过期不可复用
- **WHEN** 命令因过期或权限不足被拒绝后条件变化，客户端再次使用同一 ID
- **THEN** 系统仍返回原拒绝终态，重试必须使用新 `command_id`

### Requirement: 签名读取与订阅授权

节点 SHALL 对快照、会话、审批、命令结果查询和事件订阅要求与当前目录公钥匹配的有效签名读请求，并校验 Space、设备状态、角色与节点范围；订阅期间 MUST 在授权版本或读请求有效期变化时重新校验，失去权限后关闭且不返回后续数据或内部错误。

#### Scenario: 授权只读访问
- **WHEN** active 且有节点范围权限的 viewer 提交未过期签名读请求
- **THEN** 节点只返回该请求范围内允许的快照、会话或事件数据

#### Scenario: 未授权或越界读取
- **WHEN** 请求缺少签名、签名被篡改、Space 不符，或设备待确认、已撤销、角色不足、目标越界
- **THEN** 节点返回稳定拒绝码且不返回事件、会话、审批或目录数据

#### Scenario: 订阅期间权限失效
- **WHEN** 活动订阅建立后目录版本收窄或撤销该设备，或读请求超过 `expires_at`
- **THEN** 节点在下一次发送前关闭该订阅且不发送后续事件，客户端可重新签名并从最后收到的序号续传

### Requirement: 重启不自动重放命令

节点重启 SHALL 不自动重放已接受、已批准或执行中的旧命令；已有终态 MUST 保持，未记录终态的执行 MUST 转为显式中断且不得产生效果，后续操作 MUST 使用新 `command_id`。

#### Scenario: 已完成命令跨重启
- **WHEN** 命令已记录完成且工具效果已提交，daemon 重启后客户端用同一 ID 重试
- **THEN** 返回原完成结果，效果账本与业务状态均不再次变化

#### Scenario: 执行中崩溃
- **WHEN** daemon 接受命令后、记录终态前进程被强制终止并重启
- **THEN** 该命令显示为 `interrupted`，工具效果未发生，同一 ID 不能触发重放

#### Scenario: 已批准但未执行时重启
- **WHEN** 审批决定提交后、工具执行前进程被终止
- **THEN** 重启不自动执行旧动作，执行记录为 `interrupted`；若会话仍处于 `waiting_approval`，恢复到 `waiting_input` 并递增 `control_epoch`，旧批准因 epoch 不匹配失效，后续继续必须使用新的 `command_id` 和新的 `control_epoch` 创建新审批请求；若会话已暂停或处于终态则保持原状态

### Requirement: 审批请求绑定与状态机

审批请求 SHALL 仅由 `waiting_approval` 的受管运行创建，并绑定 `tool_call_id`、动作摘要、规范动作字节的 `input_hash`、`control_epoch`、过期时间和允许决定集合；决定 MUST 经单写者从 `pending` 一次性进入 `approved`、`denied`、`expired`、`cancelled` 或 `superseded` 终态。

#### Scenario: 创建待审批请求
- **WHEN** 受管运行处于 `waiting_approval` 并上报待执行工具调用
- **THEN** daemon 创建唯一 `pending` 请求并保持工具未执行，重复上报同一 `tool_call_id` 返回原请求

#### Scenario: 相同工具调用但动作内容变化
- **WHEN** 同一 `incarnation` 与 epoch 下重复上报相同 `tool_call_id`，但动作摘要或规范动作字节的 `input_hash` 不同
- **THEN** daemon 以 `approval_conflict` 拒绝，保留原请求不变，不把新内容合并进原批准，也不执行任一动作

#### Scenario: 冲突决定与幂等决定
- **WHEN** 同一待审批请求收到相同决定重复提交或收到相反决定
- **THEN** 相同决定幂等返回原终态，相反决定被拒绝，审批不会进入两个终态

#### Scenario: 审批过期
- **WHEN** 待审批请求超过 `expires_at` 后设备提交批准
- **THEN** daemon 使用自身时钟将请求置为 `expired` 并拒绝批准

#### Scenario: 状态或纪元失效
- **WHEN** 会话暂停或本地接管递增 epoch 使待审批请求失效
- **THEN** 未决定请求确定性转为 `superseded`，旧批准不能继续执行

#### Scenario: 会话终止使待审批请求失效
- **WHEN** 会话进入 `exited` 或 `failed` 使待审批请求失效
- **THEN** 未决定请求确定性转为 `cancelled`，旧批准不能继续执行

#### Scenario: 输入哈希变化使待审批请求失效
- **WHEN** 同一 `tool_call_id` 以不同输入哈希重复上报
- **THEN** 新请求以 `approval_conflict` 拒绝，原请求保持不变，旧批准不得用于新输入

### Requirement: 审批后执行前再校验

批准是决定而非执行完成；daemon SHALL 在动作执行前再次校验审批状态、动作摘要、规范动作字节的 `input_hash`、`control_epoch`、会话状态与有效期，并分别记录审批决定和工具执行结果；校验失败 MUST 不执行动作，旧批准不得复用于新输入。

#### Scenario: 有效批准执行一次
- **WHEN** 审批在有效期内批准且执行前输入哈希、epoch 和会话状态仍匹配
- **THEN** daemon 只启动一次工具并记录独立于审批决定的完成结果

#### Scenario: 执行前条件失效
- **WHEN** 批准提交后动作执行前输入变化、epoch 过期、会话暂停或审批超过有效期
- **THEN** daemon 不启动工具、不产生副作用，并把执行确定性记为 `skipped` 与对应稳定原因码（`approval_expired`、`stale_epoch`、`invalid_state` 或 `approval_input_changed`）；仅当会话仍处于 `waiting_approval` 时迁移到 `waiting_input`，会话已暂停则保持 `paused`，已进入终态则保持终态

#### Scenario: 重复决定不重复动作
- **WHEN** 已批准的请求收到重复批准或另一路径的重试
- **THEN** 审批结果保持幂等且工具只执行至多一次

### Requirement: 假适配器边界与审批拦截

受管假适配器 SHALL 只通过适配器端口接收输入并返回工具请求和结果，不得直接写事件日志、命令收件箱或审批存储；需审批的动作 MUST 在有效批准前保持未执行，拒绝、过期或中断后不得执行。

#### Scenario: 批准前无副作用
- **WHEN** 假适配器产生需要审批的工具请求且尚无有效决定
- **THEN** 会话进入 `waiting_approval`、产生待审批请求，但效果账本没有新增记录

#### Scenario: 批准后一次执行
- **WHEN** 有效批准通过执行前校验
- **THEN** 假适配器动作只记录一次效果并产生对应的工具完成事件

#### Scenario: 拒绝或过期不执行
- **WHEN** 审批被拒绝、过期、取消或被新 epoch 取代
- **THEN** 假适配器不执行该动作且效果账本保持不变

#### Scenario: 重复工具调用不重复建单
- **WHEN** 假适配器重复上报同一 incarnation 与 epoch 下的相同 `tool_call_id`
- **THEN** daemon 只保留一个审批请求且不产生第二次效果

### Requirement: 适配器能力声明

会话 SHALL 暴露适配器实际声明的能力集合，daemon MUST 对未声明能力或当前状态不支持的命令返回稳定拒绝码且不改变状态，不得仅凭 Agent 名称推断能力。

#### Scenario: 不支持的能力
- **WHEN** 客户端向只声明基础能力的假适配器发送 `fork` 等未声明命令
- **THEN** daemon 返回 `unsupported_capability` 且不改变会话状态或事件

#### Scenario: 当前状态不支持操作
- **WHEN** 客户端向已退出会话发送提示词或向仅等待输入的会话发送恢复命令
- **THEN** daemon 返回稳定状态拒绝码且不创建执行任务
