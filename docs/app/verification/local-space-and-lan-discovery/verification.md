# local-space-and-lan-discovery 实现与验证证据

- Change：`local-space-and-lan-discovery`（C4/C5 本地 Space 与发现降级）
- 冻结规格 SHA-256：`80dec1d283618b9158923864abad9e53c00b505a0ebbf649fc6b444e7b901530`
- 自动评审批准：`openspec/approvals/local-space-and-lan-discovery.tsv` 的 `auto_approve` 行（`mode=automated`、`human_approved=false`、verifier `verifier:80dec1d28361`、conclusion=PASS）
- 对齐矩阵：`docs/app/verification/local-space-and-lan-discovery/prd-traceability.md`
- 终审规格证据：`docs/app/verification/local-space-and-lan-discovery/spec-review-2026-12-17-final.md`

## 验证结果

第一次实现评审发现 2 个 major：领域包只有字典调用、没有接入真实生产路径；重连结果没有真实回放标记。修复后独立复核 PASS，0 blocker、0 major、3 minor。

| 命令 | 结果 | 证据 |
| --- | --- | --- |
| `GOPROXY=off go test -race -count=1 ./...` | PASS，exit=0，全部包 ok | `tests/e2e/evidence-local-space-fix/go-test-race.txt` |
| `GOPROXY=off go vet ./...` | PASS，exit=0 | `tests/e2e/evidence-local-space-fix/go-vet.txt` |
| `GOPROXY=off go build ./...` | PASS，exit=0 | `tests/e2e/evidence-local-space-fix/go-build.txt` |
| `openspec validate local-space-and-lan-discovery --strict` | PASS，`Change 'local-space-and-lan-discovery' is valid`，exit=0 | `tests/e2e/evidence-local-space-fix/openspec-validate.txt` |
| `python3 scripts/openspec_gate.py --repo .` | PASS，`lemonade openspec gate passed`，exit=0 | `tests/e2e/evidence-local-space-fix/openspec-gate.txt` |

## 行为证据

- 节点通道准入使用 `localspace.MemberFromSnapshot`、`VerifyPinnedKey` 与 `AuthorizeNode`，签名验证仍在最前面，不提前接受。真实 Noise 通道 E2E 证明跨 Space 与公钥不匹配分别返回稳定错误码。
- 客户端连接使用签名目录缓存、节点授权、候选池与路径选择；mDNS 被阻断时通过 `client.Connector` 在预算内降级到中继，返回 kind、source 和降级原因。CLI 输出不泄露原始端点或凭据。
- 控制面写入统一经过 `OfflineGate`。离线时保持签名直连读可用，全局写入暂停；重连回放返回 `replayed=true`，重复端点发布不会产生重复操作。
- 桌面字典复用 `localspace` 的状态词汇；普通视图不暴露内部术语、端点或密钥。
- 新增 E2E：`tests/e2e/local_space_fix_test.go`。详细行为输出见 `tests/e2e/evidence-local-space-fix/behavior.txt`。

## 非阻断 minor

1. 重连结果中的 `Applied` 多数只记录，不重新投递；当前生产的全局写入者只有 daemon 端点发布，且确实会重发，影响有界。
2. 折叠诊断中仍有截断指纹 `key_fingerprint`，该字段来自 change 5，普通视图不展示。
3. 折叠诊断中仍显示稳定错误码原文，用户视图使用友好文案；这是既有诊断模式。

## 边界

不实现 SSH 节点引导、工单交付、移动 UI、SuperBot 目标接收或生产发布。不接 Provider，不录入或保存模型密钥。不归档、不合并 main。
