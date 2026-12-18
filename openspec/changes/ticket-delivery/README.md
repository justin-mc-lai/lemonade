# ticket-delivery

- 能力：C6 目标工单与交付
- 依赖：`core-protocol-and-edge-skeleton`、`agent-adapters-and-existing-sessions`、`worktree-isolation`
- 里程碑：M2 交付闭环
- 范围：控制面拥有目标工单、WorkspaceSpec、Attempt、里程碑、Case 记录、验收条件、评审决定与交付证据。工单绑定一个或多个仓库目录；同一工单可创建、失败、并行和替换多个 Attempt；会话失败或替换不改动 `ticket_id`、目标与完成标准；评审展示来自真实 Git 与测试产物的提交、diff、测试与风险证据；只有明确人工验收或明确策略通过才进入 `delivered`；证据收集保留原始产物引用和失败状态，不把 Agent 自报或会话退出当作成功；普通界面隐藏协议、租约、worktree 与内部对象术语，只呈现目标、会话、进展、风险与唯一下一步。
- 范围外：不实现移动 UI（change 9）、SuperBot 目标接收（change 10）、委托监督（change 11）、SSH 执行（change 7）、生产发布或代码。不提供 Provider/API Key 配置入口，不读取或存储模型密钥。
- 规格产物：本目录的 `proposal.md`、`design.md`、`tasks.md`、`specs/ticket-delivery/spec.md` 与 `docs/app/verification/ticket-delivery/prd-traceability.md`；本阶段只做规格，不实现、不改 roadmap、不写 approvals、不提交。
