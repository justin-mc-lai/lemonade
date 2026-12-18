# ssh-node-bootstrap

- 能力：C10 SSH 辅助节点引导
- 依赖：`relay-and-path-fallback`、`worktree-isolation`、`desktop-workbench`、`local-space-and-lan-discovery`
- 里程碑：M1 节点接入
- 范围：桌面端列出当前用户系统 OpenSSH 配置中的字面量 Host 别名作为便利入口，也接受手工输入 `user@host[:port]`；解析和连接全部委托系统 OpenSSH（`ssh -G` 读取生效配置，系统 `ssh` 建立连接），保留 Include、Match、ProxyJump、ProxyCommand、证书、硬件密钥、ssh-agent 和主机密钥策略。执行任何远端写入前完成只读探测并展示绑定制品摘要的安装计划，用户只做「选择目标」和「确认安装计划」两个产品决策。控制面为单个 `bootstrap_id` 签发短期单次 `EnrollmentTicket`，桌面端用内置发布公钥验证签名与校验和，再经确认后的 SSH 连接安装到版本化目录并原子启动 launchd/systemd 服务。daemon 在本地生成 Ed25519/X25519 设备密钥，凭票据并按 change 1 的节点自签名登记证明与 owner 授权经出站 HTTPS 登记公钥，取得中继与直连配置、发送认证心跳并发布签名端点更新；控制面持有节点身份和撤销状态；桌面端通过真实运行链路完成健康检查后关闭 SSH，节点随后经直连或中继保持在线，不把 SSH 作为运行时回退。安装按 `bootstrap_id` 幂等；同一票据移交前重放返回同一节点与 `replayed=true`，移交后重复或失效票据按稳定错误码拒绝，崩溃或主动重试不产生重复节点；主机密钥变化、验签失败、票据失效、节点公钥不匹配立即中止。普通界面只用机器/会话/进展/风险/下一步等用户词汇，协议、票据、租约、worktree 和内部对象仅进入折叠诊断；不含 Provider 或 API Key 入口，不读取或存储模型密钥。
- 范围外：工单交付（change 8）、移动 UI 实现（change 9）、SuperBot 目标接收（change 10）、已有节点采用与升级管理（v1.1）、安装后的升级执行、Windows 自动安装、生产发布；BYOK 保持只读节点探测。控制面不读取 `~/.ssh/config`，不持有 SSH 私钥、密码、硬件密钥或代理套接字；SSH 私钥、密码、代理套接字和长期运行连接明确不属于本 change 的持久状态。
- 阶段：本目录是规格提案。本阶段只交付规格包与对齐矩阵，验证证据写入 `docs/app/verification/ssh-node-bootstrap/`；`tasks.md` 中的独立评审、哈希冻结、自动批准、实现、E2E/full race/vet/build、roadmap 状态回写与单独提交属于规格冻结并通过独立评审后的后续交付流程，需按流程授权后执行，不在本阶段完成。
