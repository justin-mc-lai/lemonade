# Proposal

## Why

lemonade 要把会话与运行真相留在节点，把授权与业务真相留在控制面。首个骨架必须先把零账号本地 Space 的身份、一次性设备配对与撤销，以及节点可恢复的会话、事件、幂等命令和审批闭环跑通，后续真实 Agent、worktree、网络、桌面端和移动端才有稳定地基。

## What Changes

- 建立本地 Space 的零账号初始化、设备本机密钥生成、一次性邀请认领与所有者确认流程。
- 建立 Space 角色、节点范围、单调授权/撤销版本、有限离线授权快照和不可变审计。
- 建立节点 daemon 的 Session/SessionIncarnation 状态机、持久事件日志、快照重连、签名命令收件箱和审批状态机。
- 提供受管假适配器，通过真实 SQLite WAL、事件、收件箱、审批和本地服务边界验证端到端骨架行为。
- 不实现真实 Agent 适配、局域网发现、中继、Noise、worktree、工单、桌面/移动 UI、SSH 首装、SuperBot 或模型 Provider。
- 不开放匿名远程 Space 创建或公网监听；本 change 只交付本机服务边界和本地/回环运行路径。

## Capabilities

### New Capabilities

- `local-space-identity`: 本地 Space、零账号设备密钥、一次性邀请、角色与节点范围、撤销版本、目录快照和审计。
- `node-runtime`: 节点登记、受管会话运行实例、持久事件与快照、签名幂等命令、审批状态机及假适配器。

### Modified Capabilities

无。

## Impact

- 新增 Go 控制面与节点运行时模块、SQLite WAL 数据目录、Protobuf/ConnectRPC 服务契约和最小可启动二进制。
- 新增设备密钥与 Space 权威签名密钥的分离存储、邀请与命令签名校验、审计和秘密脱敏规则。
- 后续 change 2 接入加密传输与中继，change 3 接入真实 Agent，change 4 处理 worktree；本 change 不提前实现这些能力。
- 本 change 没有用户界面，UX 验收为 0 个新增面板、0 个主流程新概念、主流程 0 用户步骤、异常路径一键下一步 N/A；内部诊断字段留给后续客户端折叠展示。
