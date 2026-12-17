# core-protocol-and-edge-skeleton PRD 对齐矩阵

- 日期：2026-12-17
- Change：`core-protocol-and-edge-skeleton`（C1 节点运行时、C4 本地 Space 身份）
- 真源：`lemonade.md` v1.5、`docs/app/architecture.md`、`docs/app/decisions.tsv`、`docs/app/roadmap.md`
- 说明：本矩阵依据 change 1 已完成的验证证据补记，不改动已批准的规格契约。

## 对齐矩阵

| PRD / roadmap acceptance | Spec requirement | Verification evidence | Status |
|---|---|---|---|
| PRD §5.8、§6.10、roadmap change 1「零账号创建 Space，设备本机生成密钥」 | `local-space-identity`：零账号创建本地 Space；Space 权威密钥隔离；设备本机生成密钥；一次性邀请签发与保密；邀请单次认领；邀请撤销与终态不可回退；所有者确认后成员生效 | `verification/e2e-core.txt`；`verification/e2e-secrets.txt`；`verification/go-test-race.txt` | verified |
| PRD §6.10、roadmap change 1「撤销版本生效」「最后 owner 保护」 | `local-space-identity`：角色与节点范围默认拒绝；设备撤销不可恢复；最后所有者保护；在线拒绝与离线撤销收敛 | `verification/e2e-core.txt`；`verification/e2e-recovery.txt`；`verification/go-test-race.txt` | verified |
| PRD §5.1、§6.10、roadmap change 1「节点登记、签名目录快照、审计与幂等」 | `local-space-identity`：节点身份登记与防覆盖；已签名目录快照与版本单调；不可变安全审计；管理操作单一写者与幂等 | `verification/e2e-core.txt`；`verification/e2e-recovery.txt`；`verification/go-test-race.txt` | verified |
| PRD §4.1–4.2、§6.5、roadmap change 1「事件与命令幂等、重启不重放、断线续传」 | `node-runtime`：节点运行时单一写者与原子提交；会话运行实例状态机；本地接管递增会话纪元；事件序号与不可变性；outbox 至少一次与去重；快照与断线续传；慢订阅背压隔离；签名命令统一校验；命令收件箱幂等；签名读取与订阅授权；重启不自动重放命令 | `verification/e2e-core.txt`；`verification/e2e-recovery.txt`；`verification/go-test-race.txt` | verified |
| PRD §4.3、§6.3、roadmap change 1「审批、假适配器、秘密边界」 | `node-runtime`：秘密正文不进入事件日志；审批请求绑定与状态机；审批后执行前再校验；假适配器边界与审批拦截；适配器能力声明 | `verification/e2e-core.txt`；`verification/e2e-secrets.txt`；`verification/go-test-race.txt` | verified |
| 工程门禁与本地运行约束 | 严格校验、协议生成可复现、race/vet/build、gate、干净目录 smoke | `verification/openspec-validate.txt`；`verification/proto-repro.txt`；`verification/go-vet.txt`；`verification/go-build.txt`；`verification/openspec-gate.txt`；`verification/smoke.txt` | verified |
| 极简体验门槛：本 change 无界面 | proposal 与验证文档的 UX 声明 | `verification.md` 记录 `0 用户步骤 / 0 新概念 / 无界面 / 异常路径一键下一步 N/A` | verified |
