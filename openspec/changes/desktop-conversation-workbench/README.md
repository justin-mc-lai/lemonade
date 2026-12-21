# desktop-conversation-workbench

- 能力：C8 桌面工作台（方案 B 对话中心生产落地）
- 依赖：`desktop-workbench`、`agent-adapters-and-existing-sessions`、`ticket-delivery`、`superbot-goal-intake`、`ssh-node-bootstrap`
- 里程碑：M3 目标入口后的桌面体验与真实本机接入补齐
- 范围：以 Wails 3.1 + 系统 WebView 为桌面壳基线，默认呈现方案 B 深色对话中心；桌面后端新增真实已有会话详情读取、Agent 探测能力元数据、真实 Codex 受管会话启动/指令/审批/暂停/恢复/停止/导入命令、真实工单目录与详情读取、真实待审批汇总；生产 UI 只消费真实后端与节点 daemon 数据；定时任务当前无后端能力时如实显示未接入，不提供假开关。
- 范围外：不接入模型 Provider、不读取或保存 API Key、模型密钥；不新增 Claude/OpenCode 写入控制或模式切换（当前适配器只读观察）；不改变 change 1–10 已冻结契约；不实现定时任务调度器、多层级 SuperBot 编排、委托监督（change 11）；不归档、不合并 main、不做生产发布；不伪造人工批准或人工签名。
- 规格产物：本目录 `.openspec.yaml`、`README.md`、`proposal.md`、`design.md`、`tasks.md`、`specs/desktop-conversation-workbench/spec.md` 与 `docs/app/verification/desktop-conversation-workbench/` 下的追溯与验证文档。
