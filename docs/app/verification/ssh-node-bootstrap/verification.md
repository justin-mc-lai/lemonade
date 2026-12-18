# ssh-node-bootstrap 实现与验证证据

- Change：`ssh-node-bootstrap`（C10 SSH 节点首装）
- 冻结规格 SHA-256：`c49c5023461adda1c0c0857c53aaf434a93fabf9f701195d9b74d255a8d08b37`
- 自动评审批准：`openspec/approvals/ssh-node-bootstrap.tsv` 的 `auto_approve` 行（`mode=automated`、`human_approved=false`、verifier `verifier:c49c5023461a`、conclusion=PASS）
- 对齐矩阵：`docs/app/verification/ssh-node-bootstrap/prd-traceability.md`
- 终审规格证据：`docs/app/verification/ssh-node-bootstrap/spec-review-2026-12-18-final.md`

## 验证结果

实现过程中两次独立复核未通过：第一版只有领域包和 fake 测试，桌面确认回调未接生产路径；第二版发布信任锚来自运行时配置，零配置首启不可用。修复后最终独立复核 PASS，0 blocker、0 major、6 minor 非阻断。

| 命令 | 结果 | 证据 |
| --- | --- | --- |
| `make proto` | PASS，exit=0 | `tests/e2e/evidence-ssh-bootstrap-fix/verification.log` |
| `GOPROXY=off go test -race -count=1 ./...` | PASS，exit=0，全部包 ok | `tests/e2e/evidence-ssh-bootstrap-fix/go-test-race.log` |
| `GOPROXY=off go vet ./...` | PASS，exit=0 | `tests/e2e/evidence-ssh-bootstrap-fix/verification.log` |
| `GOPROXY=off go build ./...` | PASS，exit=0 | `tests/e2e/evidence-ssh-bootstrap-fix/verification.log` |
| `openspec validate ssh-node-bootstrap --strict` | PASS，exit=0 | `tests/e2e/evidence-ssh-bootstrap-fix/verification.log` |
| `python3 scripts/openspec_gate.py --repo .` | PASS，exit=0 | `tests/e2e/evidence-ssh-bootstrap-fix/verification.log` |

## 行为证据

- 桌面从系统 OpenSSH 配置列别名并接受 `user@host[:port]`；OpenSSH 负责主机验证，未知主机交给终端，主机密钥变化中止且不写远端。
- 发布公钥是 `internal/sshbootstrap/artifact.go` 中的 Go `const`，不能由配置、环境变量或 linker 覆盖；清单签名和包 SHA-256 在提权和写入前验证，远端二次验签后才安装。
- 控制面使用持久化 SQLite 票据，按 `bootstrap_id` 原子消费，绑定 Space、设备、操作人、区域和权限上限；移交前重放返回同一 node_id，移交后拒绝。节点登记沿用 change 1 双签名契约。
- 生产确认流程经系统 SSH 单会话安装、节点登记、运行时配置、认证心跳和签名端点发布；健康检查通过后关闭 SSH，节点仍经直连或中继可达。
- 普通界面只显示机器、会话、进展、风险、下一步；票据正文、私钥、密钥路径、内部稳定码和 `enrollment_action` 不进入普通 JSON。诊断折叠且脱敏。
- 取消路由、崩溃后 `retry_stage` 恢复、相同版本和身份跳过、首次主机确认路径均接入生产桌面流程并有测试覆盖。
- E2E 使用真实桌面 HTTP、控制面 SQLite、节点 daemon、制品验签和传输层；只把操作系统 SSH/launchd 边界替换为测试 shim。没有声称运行真实远端 SSH 或 Linux systemd。

## 非阻断 minor

1. 重试阶段有单元和 E2E 状态断言，但没有从桌面 HTTP 失败确认一路跑到 `COMPLETED` 并证明已完成阶段不重放的完整测试。
2. 相同版本跳过返回码 2 已接线，但没有单独行为测试断言零写入。
3. 取消 E2E 发生在确认计划前，票据撤销和远端回滚分支已接线但未被该测试断言。
4. 零配置首启使用编译内置信任锚，但 release channel 文档仍是独立输入；缺失时按稳定错误提示。
5. `insufficient_role` 有绑定测试和 UI 映射，但控制面角色分支没有单独服务测试。
6. 主机密钥未知的 OpenSSH 参数不覆盖由单元测试断言，E2E 证明用户下一步和无远端写入。

## 边界

不实现工单交付、移动 UI、SuperBot 目标接收、安装后升级执行或 BYOK 模型配置。不归档、不合并 main、不做生产发布。
