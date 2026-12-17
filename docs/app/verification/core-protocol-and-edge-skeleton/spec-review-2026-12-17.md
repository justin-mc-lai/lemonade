# core-protocol-and-edge-skeleton 规格独立评审记录

- 时间：2026-12-17T06:34:11Z
- Change：`core-protocol-and-edge-skeleton`
- 评审模式：独立 verifier 子代理自动评审（`mode=automated`，`human_approved=false`）
- 评审者：`verifier:aee5032509f5c9ff7`（全新独立子代理，未修改任何产物）
- 完整规格集合摘要（`change_sha256`，算法见 `scripts/openspec_gate.py`）：`05dbc451564905585c086dc7ad28f25c9d6072595cff16b0d833a575ac3f3cf6`
- 严格校验：`openspec validate core-protocol-and-edge-skeleton --strict` 输出 `Change 'core-protocol-and-edge-skeleton' is valid`，退出码 0
- 结论：`PASS`

## 评审范围

完整读取 `openspec/config.yaml`、change 1 的 `README.md`、`proposal.md`、`design.md`、`tasks.md`、`.openspec.yaml`、两份 capability spec，以及 `docs/app/{architecture,decisions,roadmap,tech-stack}.md` 与 `lemonade.md` v1.5 相关章节。

## 前轮问题闭环

- Round 1 的 12 项、Round 2 的 5 项、Round 3 的 4 项已全部修订并在本轮确认：D7 输入变化 `approval_conflict` 与 epoch 变化 `superseded` 分离；D5 `approval_requests` 唯一键为 `(incarnation_id, control_epoch, tool_call_id)` 且列名统一为 `control_epoch`；`control_epoch` 递增清单含重启恢复 `waiting_approval -> waiting_input`；任务 4.4/4.7 补齐恢复后新 epoch 新审批与 `skipped` 收敛断言；邀请重试明确不再次返回令牌且原令牌仍有效一次并落入任务 2.3。

## 非阻塞残余风险（不改变规格，实现与后续 change 注意）

1. 任务 5.3 的验证范围应包含 runtime/approval，因为假适配器为纯内存实现，效果账本计数由运行时/审批层断言。
2. `node-runtime/spec.md` 场景标题“输入哈希变化使待审批请求失效”正文正确为 `approval_conflict`，后续可统一措辞。
3. 任务 4.2 的目录同步仅针对新命令路径；已有 `command_id` 重试不得因目录不可用失败（任务 4.3 已覆盖）。
4. 节点迁移需持久保存 `session_incarnations` 创建时 epoch 列。
5. 任务 6.1–6.4 验收前补明确可复跑测试命令。
6. 可补“未批准请求在重启时转 `superseded`”场景增强可验证性。

## 自动批准边界

本记录与 `openspec/approvals/core-protocol-and-edge-skeleton.tsv` 中的 `auto_approve` 行是用户授权的独立 verifier 自动门禁结论，不是人工批准，不代写 `human_approve`。归档、主规格同步、合并主分支与生产发布仍不在自动授权范围内。
