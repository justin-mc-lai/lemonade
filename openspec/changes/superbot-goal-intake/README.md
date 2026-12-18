# superbot-goal-intake

- 能力：C7 SuperBot 与通知（MVP 目标接收与确认执行）
- 依赖：`desktop-workbench`、`ticket-delivery`、`mobile-companion`
- 里程碑：M3 目标入口
- 范围：桌面端直接说出目标，移动端只读展示 SuperBot 进展、草案与提醒（沿用 change 9 冻结边界，不提供目标写路由；在线出范围写 `unsupported_capability`、离线沿用 `offline_write_paused`）；SuperBot 只从节点当前可用已装 Agent 及至少一个已配置默认模型中选择，经既有节点 Agent 会话生成目标工单、完成标准、WorkspaceSpec 与里程碑草案；无可用组合或草案不可用时暂停并提示唯一主要下一步；用户确认草案后预分配 ID 创建工单与首个 Attempt，复用既有 `workspace.resolve`/lease/checkpoint（经 `GetSessionCursor` 取权威事件游标、`GetLease` 取权威状态/epoch）与节点侧 worktree 绑定启动会话并发送目标上下文；草案澄清问题保存并签名读返回、由 `goal.retry` 回答后新 run 重试（完整但无效草案同样经 retry 新 run），目标/替换 prompt 有界超时短于默认 lease TTL 且不隐式续期；可按授权显式替换会话（持久替换意图按 Goal `(goal_id, replace_seq)` 主键、`status` 终态释放并发栅栏、phase/status 恢复、旧停止后不可回滚提交）、基于权威状态汇报进度和生成应用内提醒；节点动作先持久化完整签名信封并确定性重放/代次重试；完整签名 envelope 幂等；所有动作带授权、节点范围、幂等和 append-only 审计。
- 范围外：不实现委托执行、预算自动调度、子工单自动拆分、自动交付/验收（change 11 或 change 8 规则不变）；不接入模型 Provider、API Key 配置、密钥读取/保存/测试/同步；不修改 change 1–9 已冻结 requirement、命令字段或既有旧 Scenario 行为，仅在节点运行时增补对受管 `session.start` 可选 `lemonade_workspace` 绑定的处理；不归档、不合并 main、不发布生产；无 APNS/FCM SDK 时应用内提醒不伪造厂商推送送达。
- 规格产物：本目录的 `.openspec.yaml`、`README.md`、`proposal.md`、`design.md`、`tasks.md`、`specs/superbot-goal-intake/spec.md` 与 `docs/app/verification/superbot-goal-intake/prd-traceability.md`、`spec-validation.md`；本阶段只做规格，不实现代码，不改 roadmap，不写 approvals，不提交。
