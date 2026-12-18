# local-space-and-lan-discovery

- 能力：C4 身份、授权与审计 + C5 发现、连接与中继
- 依赖：`relay-and-path-fallback`、`agent-adapters-and-existing-sessions`、`desktop-workbench`
- 里程碑：M1 多机互通
- 范围：一次扫码配对获得 Space 级成员身份即可查看同一 Space 全部已授权内网节点的 Agent 会话，不逐台配对；创建者电脑关机不影响其他节点独立直连；复用并统一 Tailscale → 局域网（mDNS、二维码/邀请、控制面目录端点提示、缓存端点）→ 中继的 5 秒确定性路径降级与明确路径展示；发现只是候选提示、不是授权；控制面离线时保留节点会话与直连读、暂停全局写、新配对、撤销同步与 SuperBot 调度，重连按幂等键恢复，客户端把最后已知投影标记为可能过期；普通 UI 不出现协议/内部术语，桌面与移动端共用状态词汇；不含 Provider/API Key 入口。本目录是规格提案：本阶段只交付规格包与对齐矩阵，验证证据写入 `docs/app/verification/local-space-and-lan-discovery/`；`tasks.md` 中的实现、E2E 验证、roadmap 状态回写、批准记录与提交属于规格冻结并通过独立评审后的后续交付流程，需按流程授权后执行，不在本阶段完成。
- 范围外：SSH 节点引导执行（change 7）、工单交付（change 8）、移动 UI 实现（change 9）、SuperBot 目标接收（change 10）、生产发布；BYOK 保持只读节点探测。节点 daemon 拥有运行时，控制面拥有目录。
