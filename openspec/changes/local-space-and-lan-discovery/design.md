# Design

## 先定数据形状

本 change 是跨能力规格，核心是先把三份共享数据形状和两台状态机固定，再让各能力按同一语义实现。依赖方向是：控制面已签目录 → 客户端候选池 → `PathSelector` → 连接结果 → 共享视图状态。业务真相不进入候选层，发现层不产生授权决定。

### SpaceMember 与授权快照

`SpaceMember` 是一次配对后客户端持有的本地成员凭据，字段固定：

- `space_id`、`device_id`、`member_state`（`active`/`revoked`）、`role`（沿用 change 1 角色，不新增等级）、`node_scope[]`（允许访问的 node_id 列表或 Space 级全部）、`auth_version`、`directory_seq`、`credential_expires_at`、`authority_public_key`（配对时固定的 Space 权威公钥）。
- `SpaceMember` 只由控制面签发的目录快照与一次性邀请产生的成员记录派生；客户端本地只缓存它和最后已知投影，不写业务表。

`AuthorizationDecision` 是节点对每个连接的判定结果，字段固定：`allowed`（bool）、`reason_code`（`ok`/`membership_revoked`/`role_denied`/`node_out_of_scope`/`credential_expired`/`key_mismatch`/`space_mismatch`）、`auth_version`、`checked_at`。判定输入是已签目录快照的公钥与撤销版本、设备签名凭证、角色、节点范围、有效期；输入不包括任何发现提示字段。

### DiscoveryCandidate 与候选池

`DirectCandidate` 沿用 change 2 的形状 `{Kind, Source, Address}`，本 change 固定其取值与转换规则，不新增 Kind：

- `Kind`: `tailscale` 或 `lan`。
- `Source`: `tailscale`、`mdns`、`qr`、`directory`、`cache`。
- `Address`: 非通配 `host:port`，来自目录端点提示、二维码/邀请候选、mDNS SRV 或缓存端点；Tailscale 组候选的目标地址只来自已签目录的 `tailscale` 端点提示，或调用方提供的二维码/显式目标地址。`tailscale status` 只解析本机状态与 Tailscale 可用性，不产出目标节点地址。同一地址可在多个来源出现。

候选池 `CandidatePool` 字段固定：

- `items[]`: `DirectCandidate` 加 `node_id`、`node_x25519_public_fingerprint`、`credential_binding`（候选必须绑定的公钥指纹与成员凭据摘要，来自已签目录或邀请）。
- `degraded`: bool，`reason_code`（`multicast_blocked`/`permission_denied`/`no_response`/`ap_isolation_suspected`/`timeout`）、`discovered_at`。
- 候选池只由 `DirectoryCache`（`directory`/`cache`）、二维码/邀请（`qr`）、mDNS 浏览（`mdns`）与调用方提供的 Tailscale 目标（`tailscale`）填充；`tailscale status` 只判定本机 Tailscale 可用性与本机地址，不产出目标节点候选。任何未绑定目录公钥指纹或成员凭据的候选项 MUST 被丢弃，不进入连接尝试。

候选转换与去重规则：

1. mDNS TXT 严格五键 `proto=1`/`space`/`node`/`caps`/`pk`，未知或畸形键忽略；`node` 与 `pk` 必须匹配已签目录中的节点 ID 与公钥指纹，否则丢弃该提示（发现不可信）。
2. 二维码/邀请候选必须显式标明 Kind（`tailscale` 或 `lan`），未标明按 `lan` 处理，Source=`qr`；其公钥绑定同样从已签目录校验。
3. 同 `(node_id, kind, address)` 的候选按来源优先级 `tailscale > mdns > qr > directory > cache` 保留最高来源，去重后进入排序。
4. 排序稳定为 `tailscale` 组优先，其次 `lan` 组；组内按来源 `tailscale`、`mdns`、`qr`、`directory`、`cache`，同来源保持输入顺序；最多 `MaxDirectCandidates`（默认 8，上限 8）个候选进入探测。

### PathSelection 状态机

`PathResult` 字段固定：`kind`（`tailscale`/`lan`/`relay`/`none`）、`source`（对应候选来源或 `relay`）、`node_id`、`attempts[]`（每项含 `node_id`/`kind`/`source`/地址脱敏摘要/`success`/稳定错误码）、`discovery`（`{Attempted, Degraded, Reason}`）、`freshness`（`fresh`/`stale`/`offline`）、`control_plane_status`（见离线门控）、`budget_used_ms`。

状态机（一次连接决策的生命周期）：

```text
IDLE
  → COLLECT_CANDIDATES   (从 DirectoryCache/qr/mdns/tailscale 填充 CandidatePool，标记 degraded)
  → DEDUPE_SORT          (按上述规则去重、排序、截断至 8)
  → TRY_TAILSCALE        (DetectTailscale，子上下文 ≤500ms；命中且授权通过 → CONNECTED)
  → TRY_LAN              (逐候选 ≤400ms；命中且授权通过 → CONNECTED)
  → TRY_RELAY            (预留 RelayReserve 默认 1s；命中 → CONNECTED)
  → CONNECTED            (kind/source/freshness 写入 PathResult)
  → PATH_UNAVAILABLE     (总预算到期或全部失败，附完整 attempts 与 discovery.reason)
```

不变量与边界：

- 整体默认 3 秒、硬上限 5 秒（`OverallTimeout > 5s` 视为配置错误）。`RelayReserve` 默认 1 秒；直连阶段截止 = 总截止 − `RelayReserve`；mDNS `Browse` 超时 = `min(DiscoveryTimeout 默认 1s, 剩余直连预算)`；直连阶段结束后必须在预留内尝试中继，不得因候选阻塞跳过中继。
- 每次候选尝试都记录脱敏结果；失败连接关闭且无 goroutine 泄漏；`degraded` 与 `reason` 无论直连成功、中继成功还是失败都保留到 `PathResult.discovery`，不得静默成功。
- AP 隔离导致所有直连失败时只允许 `kind=relay`、`source=relay`，UI 文案为「经中继」，不得显示为局域网直连。
- 授权判定独立于路径：候选命中后仍须以目录公钥完成 Noise 固定公钥握手与设备凭证/角色/范围/撤销校验；授权失败记录 `AuthorizationDecision.reason_code` 并继续尝试下一候选，不因发现成功提升权限。

### OfflineGate 状态机

控制面在线性以 `ControlPlaneStatus` 表达，字段固定：`state`、`last_sync_at`、`pending_ops[]`（被暂停的全局操作，按幂等键去重）、`resume_policy`。

状态机：

```text
ONLINE  (目录可拉取/订阅，写操作可执行)
  → DEGRADED_OFFLINE  (目录读/心跳失败或快照过期)
      — 允许：已配对客户端 + 未过期缓存目录 + mDNS/候选端点 → 直连已有节点；已有有效中继租约在租期内继续；本地 Agent 会话、事件日志、worktree 租约继续
      — 暂停：新配对/邀请签发、设备撤销同步、新工单、SuperBot 调度、新中继授权/租约续期、任何全局目录写
      — UI：显示「控制面离线 / 节点直连可用」与最后已知投影，freshness=stale
  → RECONNECTING  (控制面恢复可达，先拉取并验签最新目录)
      → ONLINE  (按幂等键顺序补齐 pending_ops，校验 auth_version/directory_seq 单调；不重放旧状态转换)
  → DEGRADED_OFFLINE  (补齐失败或再次失联，保持 stale，不伪造最新)
```

不变量：

- 离线期间「本地可读」与「全局可写」分离：节点会话、直连读、审批的本地确认在节点所有权内继续；全局目录写、撤销收敛和新配对必须等控制面恢复。
- 重连恢复幂等：pending 操作以既有 `op_id`/`bootstrap_id`/命令幂等键去重；控制面按已交付的 `directory_seq`/`auth_version` 单调规则接受，重复请求返回 `replayed=true` 或等价结果，不新增业务对象、不重复调度 SuperBot。
- 离线宽限期到期或被撤销设备凭证过期后 fail-closed，拒绝新连接，不承诺无限离线可用。
- `freshness` 只表达数据新旧，不表达成功：`stale` 投影必须带 `last_sync_at`，界面不得把缓存标成最新。

## 所有权与边界

- 节点 daemon 拥有 Session、SessionIncarnation、Approval、事件、终端内容与 worktree，并拥有对连接的最终 `AuthorizationDecision`；离线时本地会话继续由节点维护。
- 控制面拥有 Space 目录、成员、公钥、撤销版本、授权范围、邀请与全局写；新配对、撤销同步、新工单、SuperBot 调度与中继租约续期都经控制面，离线时暂停。
- 中继只转发端到端加密流与临时路由/租约，不保存业务内容、不解密、不制造 NAT 穿透；已有租约在有效期内可继续，续期需控制面在线。
- 客户端（桌面/未来移动）只持有成员凭据、已签目录缓存、候选池、最后已知投影与共享视图状态，不写业务表、不做授权决定、不读取模型密钥。
- 发现层（mDNS/二维码/目录提示/缓存/Tailscale 探测）只产出候选，不产出身份或权限；发现失败不影响节点本地服务与中继可用性。

## 共享视图与状态词汇

桌面和未来移动端共用同一状态定义来源：

- `ConnectionStatus`: `direct_lan`/`tailscale`/`relay`/`offline`/`unknown`，与 `PathResult.kind` 对齐（直连局域网显示 `direct_lan`）。
- `ControlPlaneStatus.state`: `online`/`degraded_offline`/`reconnecting`。
- `Freshness`: `fresh`/`stale`/`offline`。
- 状态字典沿 change 5：`loading`/`empty`/`offline`/`in_progress`/`success`/`failure`/`stale`/`unsupported`，每种带文字与图标，颜色不单独传意。
- 用户词汇：机器、节点、会话、模型、设备、目标、进展、风险、下一步、连接状态。内部词汇 `node_id`、endpoint、Noise、mDNS、TXT、票据、租约、worktree、协议错误只进折叠诊断且脱敏；诊断不含模型密钥、SSH 私钥或原始凭据。
- 普通界面无 Provider/API Key/模型密钥输入、测试、轮换或同步入口；模型信息只来自节点只读探测的已配置标签。

## UX 与步骤门槛

- 一次扫码配对获得 Space 级成员身份 ≤ 2 步，配对后自动列出全部已授权节点，不逐台配对。
- 主流程新概念数为 `0 新概念`：配对、多机总览、添加机器、审批与选择已有 Agent 均沿用用户已知词汇，不要求用户理解 Space、目录、候选、Noise、中继或 Tailscale；首次启动为 `0 账号 / 0 网络配置`。验收按 `0 账号 / 0 网络配置 / 0 新概念` 记录。
- 加入同一 Space 的新节点自动进入多机总览，用户添加一台机器的产品决策 ≤ 2（SSH 安装属 change 7）。
- 控制面离线与路径降级由系统吸收：不要求用户手工选择协议、端口、IP 或 Tailscale；异常提供一键重试或查看诊断。
- 高风险、不可逆、权限、预算或范围变化在普通流程明确影响与撤销性；OS 本地网络权限按系统规则说明用途，拒绝后自动走可用降级路径。
- 桌面承载完整工作台，移动端按查看/审批/推进重排，两端共用上述状态与词汇，不用配置页或仪表盘承接复杂度。

## 验证策略

本阶段只产出规格，以下为后续实现的可复跑验证契约，不在本阶段执行：

- 授权与配对：签目录快照验签、`SpaceMember` 派生、撤销/角色/范围/过期/跨 Space 拒绝、发现提示不可提权，由 domain/control/client 测试与 E2E 断言。
- 候选与降级：候选去重排序、5 秒上限、mDNS 阻断/超时/AP 隔离下 Tailscale → 局域网 → 中继、降级原因保留、无路径返回 `path_unavailable`，由 discovery/transport 测试与注入传输 E2E 断言。
- 离线门控：离线时直连读/会话继续、全局写/新配对/撤销同步/SuperBot/租约续期暂停、重连按幂等键补齐且单调、过期 fail-closed，由 control/client/runtime 测试与断连重连 E2E 断言。
- 视图与 UX：共享词汇/状态来源、折叠诊断脱敏、无 Provider 入口、配对与异常步骤计数，由共享类型测试与浏览器/CLI E2E 断言。
- 全量：`GOPROXY=off go test -race -count=1 ./...`、`go vet ./...`、`go build ./...`、`openspec validate local-space-and-lan-discovery --strict`、`python3 scripts/openspec_gate.py --repo . --no-validate`，记录真实命令和输出。
- 独立审查：冻结本规格包与对齐矩阵后由独立 verifier 终审，只把 blocker/major 判阻断；PASS 后冻结哈希并按 `mode=automated`、`human_approved=false` 记录自动批准，不声称人工批准。
