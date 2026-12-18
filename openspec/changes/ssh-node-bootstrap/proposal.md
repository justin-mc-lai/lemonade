# Proposal

## Why

change 1–6 已交付节点运行时、一次性邀请与撤销、加密中继与发现降级、真实 Agent 适配、桌面工作台和一次配对后的 Space 级访问，但 M1「节点接入」仍缺一条可验收的首次安装路径。PRD §6.11、§9、§10、流程 E 与 roadmap change 7 要求：用户已经能 SSH 登录一台 Mac 或 Linux 机器时，不必先手动下载 daemon、配置服务或复制密钥；桌面端复用现有 SSH 配置，展示安装计划，验签安装并登记，关闭 SSH 后节点仍在线。这条路径把桌面本机作业、控制面单次票据和节点本地密钥串在一起，任何一处失守都会造成主机密钥绕过、未验签代码执行、重复节点或凭据泄漏。architecture §7.6、D-018、D-021、D-025、D-026 已给出边界，但 roadmap change 7 的验收行没有声明主流程步骤数、新概念数和异常下一步，按 roadmap 的 UX 门槛尚未进入实现。本 change 把这些跨能力规则固化为可验收规格，不实现代码，不改变 change 1–6 已验证的目录签名、传输、授权和桌面视图模型契约。

## What Changes

- 定义 SSH 目标发现规格：桌面端列出 `~/.ssh/config` 的字面量 Host 别名，也接受手工 `user@host[:port]`；配置枚举只是便利入口，解析与连接全部交给系统 OpenSSH，`ssh -G` 取得生效配置，系统 `ssh` 建立连接，保留 Include、Match、ProxyJump、ProxyCommand、证书、硬件密钥、ssh-agent 和主机密钥策略；系统禁止或无法解析时给出明确原因和稳定错误码，不读取私钥正文，不复制私钥或证书，不保存密码或 agent 套接字，不读取或存储模型密钥。
- 定义安装前只读探测与安装计划规格：远端写入前探测系统、架构、磁盘、网络、已有 daemon 版本与身份、安装目录、服务方式、运行用户、sudo 需求和可用运行路径；计划包含制品名称、版本、SHA-256 摘要、签名状态和既有 daemon 版本，确认动作绑定该计划摘要；默认运行用户等于 SSH 登录用户，系统级服务单独显示并确认；已有不同身份 daemon 时停止覆盖，让用户选择采用或替换，完整采用管理属于 v1.1。
- 定义单次引导与验签安装规格：控制面为单个 `bootstrap_id` 签发绑定 Space、设备、操作人标签、目标区域和权限上限的短期单次 `EnrollmentTicket`；桌面端用随应用固定内置的发布公钥验证 Ed25519 清单签名（载荷覆盖名称、版本、摘要、平台、架构）与校验和后才允许提权，经唯一一次系统 OpenSSH 会话把制品传到受限临时目录，远端用同一信任锚二次验签后写入版本化目录并原子启动服务；sudo 只经系统终端或可信提权接口，应用不保存密码。
- 定义节点登记与运行时脱离 SSH 规格：daemon 本地生成 Ed25519/X25519 设备密钥，凭票据并沿用 change 1 的节点自签名登记证明与 owner 签名 `register_node` 授权经出站 HTTPS 登记公钥，控制面验证双方签名并记录 node_id、撤销状态、Space 权威公钥与已签目录快照；daemon 取得中继 URL/令牌与直连监听配置，发送认证心跳并发布签名 NodeEndpointUpdate；桌面端通过真实运行链路完成健康检查后关闭 SSH，后续会话、文件、审批和事件只走直连或中继。
- 定义 `NodeBootstrap`、票据与主机验证状态机、幂等恢复规格：按 `bootstrap_id` 收敛，每个状态有明确出边，多选主机拆为独立作业，单台失败不取消其他主机，批量并发有上限；同一票据移交前重放返回同一节点与 `replayed=true`，移交后重复或失效票据按稳定错误码拒绝；移交前崩溃只能从桌面本地作业恢复票据，移交后不重新签发；相同版本且相同身份的节点直接进入登记或健康检查；失败保留旧版本和旧身份，取消不留半启动服务。
- 定义主机密钥变更与失败收口规格：主机密钥确认只由系统 OpenSSH 完成，变化立即中止且禁止关闭 `StrictHostKeyChecking` 或改写 known_hosts，重试用新作业不复用票据；每个稳定错误码对应唯一一键下一步；日志和诊断脱敏 hostname、用户名、密钥路径、known_hosts 和票据；失败或取消关闭 SSH 并清理临时文件与票据引用。
- 定义 UX 与界面风格门槛：添加一台机器主流程 ≤ 2 个产品决策（选择目标、确认安装计划），`0 新概念`，异常一键下一步；主机密钥确认、sudo 提权和替换已有节点是不可绕过的系统安全确认，单独列出但不计入两个产品决策；普通界面只用机器/会话/进展/风险/下一步等用户词汇，不出现协议、票据、租约、worktree 或内部对象，不提供 Provider 或 API Key 入口。
- 明确范围边界：不实现工单交付、移动 UI、SuperBot 目标接收、安装后升级执行、Windows 自动安装或生产发布；已有节点采用与升级管理属于 v1.1，本 change 只做冲突停止与采用/替换选择；BYOK 只消费节点只读探测，不读取或存储模型密钥。桌面持有本机引导作业（显式能力增量）、移交前票据正文与脱敏诊断，控制面持有票据与节点身份，节点持有设备密钥和服务安装清单。

## Capabilities

### New Capabilities

- `ssh-node-bootstrap`: 从系统 OpenSSH 配置发现目标、单次连接下的验签安装、单次票据配合 change 1 登记契约登记节点、运行时配置与健康检查、主机密钥变化中止和按 `bootstrap_id` 幂等恢复的可验收规格。

### Modified Capabilities

- `desktop-workbench`: 显式增加桌面 Wails Go 后端对 `NodeBootstrap` 本机作业（状态、`retry_stage`、移交前票据正文、脱敏诊断）的持久化授权。change 5 的桌面存储原本只允许最后视图、草稿与设备密钥；本 change 只增加引导作业这一类持久化数据，不改变共享状态字典、视图模型和折叠诊断既有契约。
- 其余 `node-runtime`、`relay-and-path-fallback`、`agent-adapters-and-existing-sessions`、`worktree-isolation` 与 `local-space-and-lan-discovery` 的命令、读请求、签名、授权、路径选择、视图模型和事件语义保持兼容；本 change 只消费这些已交付契约，不修改它们。本目录是规格提案：本阶段只产出可验收规格与对齐矩阵，不改业务代码；`tasks.md` 列出的独立评审、哈希冻结、自动批准、实现、E2E 验证、roadmap 状态回写、批准记录与提交属于规格冻结并通过独立评审后的后续交付流程，需按流程授权后执行，不在本阶段完成。

## Impact

- 新增规格包 `openspec/changes/ssh-node-bootstrap/` 与对齐矩阵 `docs/app/verification/ssh-node-bootstrap/`；本阶段不新增或修改业务代码、roadmap、approvals、生成文件或其他文档。
- 复用 change 1 的节点运行时、命令幂等、目录签名、一次性邀请与 `node-register.v1`/`space-op.v1` 双签名登记契约；change 2 的 `PathSelector`、`DirectCandidate`、`DirectoryCache` 和加密传输；change 4 的 worktree 与写租约边界；change 5 的桌面视图模型、共享状态字典和折叠诊断；change 6 的 Space 级配对与发现非授权规则。不新开第二条网络栈、授权系统或视图定义。
- 规格规定但本阶段不实现：系统 OpenSSH 目标发现、单次连接探测与安装、票据登记、运行时配置与健康检查和幂等恢复。实现与 E2E 验证在规格冻结与自动批准后按 `tasks.md` 进入交付流程。
- 验收门槛按 roadmap change 7、PRD §6.11、§6.13、§6.14 和 D-026 写入 spec 与对齐矩阵：添加机器主流程 ≤ 2 个产品决策、`0 新概念`、异常一键下一步、内部术语仅折叠诊断、无 Provider/API Key、安全确认单独列出。roadmap 的 UX 声明由负责人按流程补齐，本阶段不改 roadmap；本 change 不声称人工批准，也不取得归档或发布授权。
