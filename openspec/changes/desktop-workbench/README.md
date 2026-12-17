# desktop-workbench

- 能力：C8 桌面工作台
- 依赖：`relay-and-path-fallback`、`agent-adapters-and-existing-sessions`、`worktree-isolation`
- 里程碑：M1 跨机工作
- 范围：只交付 macOS 桌面工作台的最小可用界面与 Go 后端绑定视图模型；零账号直接进入，呈现同一 Space 的节点、已装 Agent 与已配置模型标签、Agent 会话、目标/进展/风险/唯一下一步、会话详情（终端、文件树、diff 预览）、发送指令、管理审批、连接路径与过期/离线/不支持状态、折叠诊断、统一术语与无障碍。桌面只缓存视图并发签名命令/读；会话、进程、审批与 worktree 仍归节点 daemon。
- 本 change 的 proposal、design、tasks 与 spec delta 位于本目录；验证证据写入 `docs/app/verification/desktop-workbench/`。
