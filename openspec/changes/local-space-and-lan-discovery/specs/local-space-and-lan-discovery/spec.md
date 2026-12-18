# Spec Delta

## Purpose

把 change 1/2/5 已交付的本地 Space、目录签名、加密中继、发现降级与桌面视图模型之间的跨能力规则固化为可验收规格：一次扫码获得 Space 级授权、查看全部已授权节点、节点独立可达、候选发现与 5 秒确定性降级、控制面离线门控与幂等恢复、共享状态词汇与极简 UX。发现结果只是候选、永不授权；节点 daemon 拥有运行时，控制面拥有目录。

## ADDED Requirements

### Requirement: 一次配对获得 Space 级访问

客户端 MUST 支持通过短期、单次使用的二维码或邀请完成一次配对，产生 Space 级成员身份；配对成功后 MUST 能查看同一 Space 内全部已授权节点的 Agent 会话，MUST NOT 要求对每个节点单独配对。节点 MUST 只按已签目录中的成员、角色、节点范围、撤销版本与凭证有效期裁剪可见资源，且 MUST NOT 把局域网可见性、mDNS 提示、IP 地址或 Tailscale 身份当作授权依据。

#### Scenario: 一次配对查看全部授权节点

- **WHEN** 一台电脑或手机扫码加入 Space 并被确认 active
- **THEN** 该设备能看到同 Space 全部已授权节点的 Agent 会话，全程不逐台配对，且响应不含未授权节点

#### Scenario: 发现可见但未授权

- **WHEN** 设备能收到某节点的局域网公告，但该设备未在目录中被授权或角色/范围不允许
- **THEN** 该设备无法读取该节点会话或发送命令，连接被 `role_denied`/`membership_revoked`/`node_out_of_scope` 拒绝

#### Scenario: 撤销后停止访问

- **WHEN** 控制面撤销设备且目录版本递增，被撤销设备尝试访问节点
- **THEN** 在线节点立即拒绝新命令；离线节点重连后先同步撤销状态，凭证或离线宽限期到期后 fail-closed

#### Scenario: 凭证过期拒绝

- **WHEN** 已配对设备的凭证超过 `credential_expires_at`，或离线宽限期到期，该设备尝试连接节点或发送命令
- **THEN** 节点返回稳定错误码 `credential_expired`，拒绝连接和命令，不读取会话内容，客户端提示重新配对且不显示缓存内容为最新

#### Scenario: 跨 Space 拒绝

- **WHEN** 设备或邀请所属的 `space_id` 与目标节点已签目录的 `space_id` 不一致，或握手公钥与目录权威公钥不匹配
- **THEN** 节点返回稳定错误码 `space_mismatch` 或 `key_mismatch`，拒绝连接，不泄露目标节点的会话列表或端点

### Requirement: 创建者关机不阻断其他节点

每台已授权节点 MUST 独立接受客户端直连或中继连接并自行提供 Agent 会话读与命令，MUST NOT 把创建者电脑作为流量 hub 或转发节点。创建者电脑关机或离线 MUST 只影响其自身节点，其他已授权节点的会话、直连读与事件继续可用。

#### Scenario: 创建者关机后其他节点继续

- **WHEN** 创建者电脑关机，而另一台已授权节点仍在线且可达
- **THEN** 客户端仍能直连或经中继读取该节点的 Agent 会话，创建者节点的离线只作为该节点自身状态显示

#### Scenario: 节点独立授权

- **WHEN** 客户端连接节点 B
- **THEN** 授权由节点 B 按已签目录独立判定，不经过创建者节点 A 的转发或许可

### Requirement: 候选发现只是提示不是授权

mDNS/DNS-SD、二维码/邀请、控制面目录端点提示、缓存端点与 Tailscale 探测产生的节点信息 MUST 只作为候选端点进入候选池，MUST NOT 用于身份确认、授权或在线保证。每个候选 MUST 绑定已签目录中的节点 ID 与公钥指纹；与目录不一致、未绑定公钥或篡改的候选 MUST 被丢弃。候选命中后 MUST 仍以目录公钥完成 Noise 固定公钥握手，并校验设备凭证、角色、节点范围、撤销版本与有效期。

#### Scenario: 伪造公告不能授权

- **WHEN** 攻击者发布与目录公钥指纹不符或指向恶意地址的公告
- **THEN** 客户端丢弃该候选，或握手在固定公钥校验处失败，不发送业务请求

#### Scenario: mDNS 不广播敏感内容

- **WHEN** daemon 发布 `_lemonade._tcp` 服务
- **THEN** TXT 只包含 `proto`、`space`、`node`、`caps`、`pk`，不含用户名、目录、工单、会话正文、邀请令牌或密钥

#### Scenario: 目录与缓存候选可验证

- **WHEN** 已从已签目录获得节点端点提示，控制面随后离线
- **THEN** 客户端使用未过期缓存中的端点提示作为 `cache`/`directory` 候选，并按目录公钥完成握手，缓存过期后 fail-closed

### Requirement: 确定性 5 秒路径降级

客户端 MUST 按 Tailscale 直连 → 局域网直连（mDNS、二维码/邀请、控制面目录端点提示、缓存端点）→ 中继的顺序尝试可用路径，整体默认 3 秒、硬上限 5 秒。候选 MUST 按 `tailscale` 组优先、`lan` 组次之，组内按来源 `tailscale`、`mdns`、`qr`、`directory`、`cache` 稳定排序并去重（上限 8 个）。mDNS 浏览超时 MUST 为 `min(配置值默认 1 秒, 剩余直连预算)`，直连阶段结束后 MUST 在预留（默认 1 秒）内尝试中继，MUST NOT 无限停留在搜索中。降级原因 MUST 保留在结果诊断中，不静默成功。

#### Scenario: 组播阻断 5 秒内降级到中继

- **WHEN** mDNS 组播被阻断、AP 隔离或本地网络权限被拒，且直连候选不可达而中继可达
- **THEN** 客户端在 5 秒内选择 `relay` 路径、来源为 `relay`，显示「经中继」，不显示为局域网直连

#### Scenario: 阻塞的浏览不吞掉中继预留

- **WHEN** mDNS 浏览阻塞不返回，直连候选不可达且中继可达
- **THEN** 浏览在剩余直连预算处被取消，客户端在中继预留内选中继，总耗时不超过默认 3 秒且不超过 5 秒

#### Scenario: 无可用路径

- **WHEN** Tailscale、局域网各来源与中继全部不可用，或总预算到期
- **THEN** 客户端返回 `path_unavailable` 及完整尝试记录与发现降级原因，界面提供一键重试

#### Scenario: 候选来源顺序可观察

- **WHEN** 同一节点同时存在 Tailscale、mDNS、二维码、目录、缓存候选
- **THEN** 路径选择按 Tailscale、mDNS、二维码、目录、缓存顺序尝试，结果保留选中路径的类型与来源供诊断展示

### Requirement: 控制面离线保留节点会话与直连读

控制面不可达时，节点 daemon、已有 Agent 会话、事件日志、worktree 租约与已配对客户端对已有节点的直连查看 MUST 继续工作；已有有效中继连接在租约内 MUST 可继续。客户端 MUST 显示最后已知投影并标记为可能过期，MUST NOT 把缓存投影显示为最新权威状态。

#### Scenario: 离线仍可查看会话

- **WHEN** 控制面离线而某节点的直连读仍可用
- **THEN** 客户端显示最后已知投影、过期标记和「控制面离线 / 节点直连可用」，不把缓存标为最新

#### Scenario: 离线期间会话继续运行

- **WHEN** 控制面离线
- **THEN** 节点上的已有 Agent 会话、事件与 worktree 租约继续由节点 daemon 维护，不因控制面失联而停止

#### Scenario: 中继租约内继续

- **WHEN** 控制面离线但已有中继连接仍在有效租约内
- **THEN** 该连接继续转发端到端加密流；租约到期后新连接或续期暂停，直到控制面恢复

### Requirement: 控制面离线暂停全局写与新配对

控制面离线时 MUST 暂停新设备配对与邀请签发、设备撤销同步、新工单、SuperBot 自动调度、新中继授权与租约续期以及其他全局目录写操作，MUST NOT 在离线期间宣称这些操作已完成。上述操作及重连恢复 MUST 遵循幂等键，不重复创建业务对象或重复调度。

#### Scenario: 离线不能新配对

- **WHEN** 控制面离线时用户生成邀请或尝试配对新设备
- **THEN** 操作暂停并说明原因，不签发邀请、不产生成员身份

#### Scenario: 离线不能撤销同步或调度

- **WHEN** 控制面离线
- **THEN** 设备撤销同步、新工单、SuperBot 调度与中继租约续期暂停；已有会话的本地审批在节点所有权内继续，但不冒充已同步到全局目录

#### Scenario: 重连幂等补齐

- **WHEN** 控制面恢复可达
- **THEN** 客户端与节点先按签名验签并校验 `directory_seq`/`auth_version` 单调，再按幂等键补齐暂停操作；重复请求返回 `replayed=true` 或等价结果，不新增对象、不重放旧状态转换

#### Scenario: 过期凭证 fail-closed

- **WHEN** 离线宽限期或设备凭证到期，或目录快照过期
- **THEN** 节点与客户端拒绝新连接和新命令，不承诺无限离线可用

### Requirement: 发现与路径诊断仅进入折叠视图

连接路径、候选来源、端点、公钥指纹、mDNS/TXT/Noise 等发现协议状态、票据、租约与 worktree 术语 MUST 只出现在可折叠的“连接详情/诊断”区，MUST NOT 出现在普通主视图。诊断内容 MUST 脱敏，MUST NOT 包含模型密钥、SSH 私钥或原始凭据。客户端 MUST 为每条连接保留目标节点、路径类型、候选来源、尝试结果与降级原因。

#### Scenario: 普通界面无内部术语

- **WHEN** 用户查看默认工作视图
- **THEN** 界面只显示机器、节点、会话、模型、设备、目标、进展、风险、连接状态与下一步，不显示 node_id、endpoint、mDNS、TXT、Noise、票据、租约或 worktree

#### Scenario: 诊断按需展开且脱敏

- **WHEN** 用户展开连接详情
- **THEN** 能看到路径类型、候选来源、降级原因与稳定错误码，且不含模型密钥、私钥或原始邀请令牌

### Requirement: 桌面与移动端共享连接状态词汇

桌面与未来移动端 MUST 复用同一连接状态定义、状态字典与用户文案：`ConnectionStatus` 为 `direct_lan`/`tailscale`/`relay`/`offline`/`unknown`，`ControlPlaneStatus` 为 `online`/`degraded_offline`/`reconnecting`，`Freshness` 为 `fresh`/`stale`/`offline`。状态字典沿用 change 5，移动端 MUST NOT 复制桌面布局或另建词汇；颜色 MUST NOT 是状态唯一表达，须同时提供文字或图标。

#### Scenario: 共享状态定义

- **WHEN** 桌面或移动端显示连接与控制面状态
- **THEN** 状态含义与文案来自同一定义，且包含文字或图标，颜色不是唯一线索

#### Scenario: 移动端复用而非复制

- **WHEN** 未来移动端实现同一 Space 的查看与审批
- **THEN** 复用上述状态与词汇并只按查看/审批任务重排，不复制桌面完整布局

### Requirement: 无 Provider 与 API Key 入口

普通界面 MUST NOT 出现 Provider、API Key、模型密钥输入、连通性测试、轮换或跨节点同步入口。模型信息 MUST 只来自节点按官方接口或配置元数据上报的已配置模型标签与可用性；本 change 不读取、保存、测试或显示模型密钥。

#### Scenario: 无模型配置入口

- **WHEN** 用户查看桌面与移动端的普通界面与设置
- **THEN** 不存在 Provider/API Key 配置、测试或同步入口，模型仅以只读标签展示

#### Scenario: BYOK 保持只读探测

- **WHEN** 客户端显示节点模型状态
- **THEN** 数据来自节点只读探测的已配置标签，不含密钥字段，也不触发模型 Provider API 调用

### Requirement: 极简 UX 验收门槛

本 change 主流程 MUST 满足：扫码配对获得 Space 级访问 ≤ 2 步；添加一台机器的产品决策 ≤ 2（SSH 引导属 change 7，不在本 change）；审批 ≤ 2 步；选择节点已有 Agent 与已配置模型 ≤ 2 步（本 change 不实现选择建会话）；SuperBot 自动选择 0 步（change 10 未实现）；每个异常路径 MUST 有一键下一步。系统级安全确认按平台规则单独计。

#### Scenario: 配对与总览步骤

- **WHEN** 用户扫码配对并打开多机总览
- **THEN** 两步内完成配对，自动看到全部已授权节点，无需逐台配对或填写 IP/端口

#### Scenario: 首启步骤与新概念计数

- **WHEN** 验收首次启动与本 change 主流程
- **THEN** 记录 `0 账号 / 0 网络配置 / 0 新概念`，配对 ≤ 2 步、添加机器产品决策 ≤ 2、审批 ≤ 2 步、选择已有 Agent 与已配置模型 ≤ 2 步、SuperBot 自动选择 0 步，系统级安全确认单独计

#### Scenario: 异常一键下一步

- **WHEN** 控制面离线、路径不可达或本地网络权限被拒
- **THEN** 界面显示发生了什么、保留了什么和一个主要恢复动作，不要求用户理解协议或手工选路

### Requirement: 范围边界与所有权

本 change MUST 只交付上述跨能力规格，MUST NOT 实现 SSH 节点引导执行（change 7）、工单交付（change 8）、移动 UI 实现（change 9）、SuperBot 目标接收（change 10）或生产发布。节点 daemon MUST 继续拥有运行时与最终授权判定，控制面 MUST 继续拥有目录与全局写，中继 MUST 只转发端到端加密流。本规格阶段 MUST NOT 修改业务代码、roadmap、approvals、生成文件或其他文档。

#### Scenario: 范围外能力不在本 change

- **WHEN** 规格审查检查交付边界
- **THEN** 交付物只有本规格包与对齐矩阵，SSH 执行、工单、移动 UI、SuperBot 与生产发布均明确排除

#### Scenario: 所有权不被改写

- **WHEN** 规格描述授权、目录与运行时
- **THEN** 节点 daemon 拥有运行时和授权判定，控制面拥有目录，中继不解密、不存储业务内容，客户端不成为业务真相源
