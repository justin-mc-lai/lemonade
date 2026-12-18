# Proposal

## Why

change 1–5 已交付节点运行时、一次性邀请与撤销、加密中继与发现降级、真实 Agent 适配和桌面工作台，但 M1「多机互通」的产品承诺尚未成为可验收规格：PRD §3.1、§6.6、§6.7、§6.8、§10 和 roadmap change 6 要求一次扫码获得 Space 级访问、查看全部已授权内网节点、创建者关机不中断其他节点、mDNS 被阻断或 AP 隔离时 5 秒内确定降级、控制面离线保留会话且暂停全局写。这些行为横跨 C4 授权与 C5 发现连接，若只在各自 change 里零散约定，会出现「发现当授权」「创建者当 hub」「离线伪装成最新」「新配对未暂停」等用户可见错误。本 change 把这些跨能力规则固化为统一规格，不改变 change 1/2/5 已验证的目录签名、传输和桌面视图模型契约。

## What Changes

- 定义 Space 级成员身份模型：一次二维码/邀请配对产生 Space 级成员身份，节点按 Space 目录授权范围裁剪可见资源；配对一次即可查看同 Space 全部已授权内网节点的 Agent 会话，不逐台配对；加入或撤销只经控制面目录签名版本，局域网可见性、mDNS 提示、IP 或 Tailscale 身份都不授予权限。
- 定义节点独立可达模型：每台已授权节点各自接受客户端直连或中继连接，创建者电脑不作为流量 hub；创建者关机只影响其自身节点，其他节点的会话、直连读与事件继续。
- 统一候选发现与确定性降级规格：复用 change 2 的 `DirectCandidate{Kind, Source, Address}`、`PathSelector`、`PathBudget` 和已签目录端点提示，定义候选去重、稳定排序、整体共享截止时间、Tailscale → 局域网（mDNS、二维码/邀请、控制面目录端点提示、缓存端点）→ 中继顺序、5 秒硬上限与 `path_unavailable` 收口；发现结果只进候选池，永不作为授权来源，也不降低 Noise/签名/撤销校验。
- 定义控制面离线门控状态机：节点 daemon、已有会话与已配对客户端直连读继续；全局写、新配对/邀请签发、撤销同步、新工单、SuperBot 调度、新中继授权与租约续期暂停；已有有效中继连接在租约内继续；重连按幂等键补齐，不重放旧状态转换。客户端把最后已知投影标记为可能过期，不冒充最新权威状态。
- 定义共享视图与状态词汇：桌面和移动端复用同一 `ConnectionStatus`/`ControlPlaneStatus`/`Freshness`、状态字典与用户文案；普通界面只显示机器、节点、会话、模型、设备、目标、进展、风险、连接状态与下一步，协议、端点、Noise、mDNS、票据、租约、worktree 只进折叠诊断；不存在 Provider 或 API Key 入口。
- 明确范围边界：SSH 节点引导执行（change 7）、工单交付（change 8）、移动 UI 实现（change 9）、SuperBot 目标接收（change 10）与生产发布不在本 change；BYOK 只消费节点只读探测；节点 daemon 拥有运行时，控制面拥有目录，中继只转发端到端加密流。

## Capabilities

### New Capabilities

- `local-space-and-lan-discovery`: Space 级一次配对授权、节点独立直连、候选发现与确定性路径降级、控制面离线门控与幂等恢复、跨端共享连接状态词汇与 UX 门槛。

### Modified Capabilities

- 无。`node-runtime`、`relay-and-path-fallback`、`agent-adapters-and-existing-sessions`、`desktop-workbench` 的命令、读请求、签名、授权、视图模型与事件语义保持兼容；本 change 不修改这些已交付能力。本目录是规格提案：本阶段只产出可验收规格与对齐矩阵，不改业务代码；`tasks.md` 列出的实现、E2E 验证、roadmap 状态回写、批准记录与提交属于规格冻结并通过独立评审后的后续交付流程，需按流程授权后执行，不在本阶段完成。

## Impact

- 新增规格包 `openspec/changes/local-space-and-lan-discovery/` 与对齐矩阵 `docs/app/verification/local-space-and-lan-discovery/`；本阶段不新增或修改业务代码、roadmap、approvals、生成文件或其他文档。
- 复用 change 1 的目录签名与一次性邀请、change 2 的 `PathSelector`/`DirectCandidate`/`DirectoryCache`/`Noise`/relay 契约、change 3 的 Agent 探测、change 5 的共享状态字典与折叠诊断约定；不新开第二条网络栈、授权系统或视图定义。
- 规格规定但本阶段不实现：控制面离线门控在客户端与 daemon/control 的执行、候选源统一转换、跨端状态词汇绑定。实现与 E2E 验证在规格冻结与自动批准后按 `tasks.md` 进入交付流程。
- 验收门槛按 roadmap change 6 与 PRD §6.13/§6.14 写入 spec 与对齐矩阵：扫码配对 ≤ 2 步、添加机器产品决策 ≤ 2（SSH 属 change 7）、审批 ≤ 2、选择节点已有 Agent 与已配置模型 ≤ 2、SuperBot 自动选择 0 步（change 10 未实现）、`0 新概念`、异常一键下一步、内部术语仅折叠诊断。
