# mobile-companion

- 能力：C9 移动端伴侣
- 依赖：`relay-and-path-fallback`、`agent-adapters-and-existing-sessions`、`local-space-and-lan-discovery`、`ticket-delivery`
- 里程碑：M2 交付闭环
- 范围：移动端扫码一次配对获得 Space 级成员身份；查看同一 Space 全部已授权节点、Agent 与已配置模型标签、工单、里程碑、Attempt 与交付证据；在一键审批与查看间重用桌面状态和词汇；直连优先于中继，候选按 Tailscale → 局域网 → 中继冻结顺序，受限或外网经 Tailscale 或中继，5 秒内确定性降级；审批决定只有收到节点确认后才显示已批准；推送只含事件类型、对象标签与唯一下一步，不含会话正文、模型密钥或模型请求体；BYOK 只读使用节点已装 Agent CLI 与已配置模型。
- 范围外：不实现 SuperBot 目标接收（change 10）、委托监督（change 11）、工单交付规则变更（change 8）、SSH 节点引导（change 7）、生产发布、归档或主分支合并。不引入 Provider、API Key 输入、密钥保存、密钥轮换、密钥测试或跨节点同步。不新增第二套会话、租约、目录、授权或工单语义。
- 规格产物：本目录的 `proposal.md`、`design.md`、`tasks.md`、`specs/mobile-companion/spec.md` 与 `docs/app/verification/mobile-companion/prd-traceability.md`、`spec-validation.md`；本阶段只做规格，不实现代码，不改 roadmap，不写 approvals，不提交。
