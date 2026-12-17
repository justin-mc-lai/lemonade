# worktree-isolation

- 能力：C3 Worktree 隔离与写租约
- 依赖：`core-protocol-and-edge-skeleton`
- 里程碑：M1 跨机工作
- 范围：只交付节点 daemon 的工作区解析、worktree 隔离、唯一写租约、检查点、崩溃幂等恢复与安全清理；不交付工单、SuperBot、桌面/移动界面、SSH 首装或生产发布。

本 change 的 proposal、design、tasks 与 spec delta 位于本目录；验证证据写入 `docs/app/verification/worktree-isolation/`。
