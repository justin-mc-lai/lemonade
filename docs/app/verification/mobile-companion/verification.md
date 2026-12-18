# mobile-companion 实现与验证证据

- Change：`mobile-companion`（C9 移动伴侣）
- 冻结变更集 SHA-256：`ef5befc7547992dd0bf5f5ba462f6255cabec87e06c26f5c56a6c43dea03deb3`
- 自动评审批准：`openspec/approvals/mobile-companion.tsv` 的 `plan_review` / `auto_approve` / `verify` 行（`mode=automated`、`human_approved=false`、规格 verifier `verifier:8257f7ede744`、实现终审 verifier `verifier:a156cf09658ab5b54`）
- 对齐矩阵：`docs/app/verification/mobile-companion/prd-traceability.md`
- 终审规格证据：`docs/app/verification/mobile-companion/spec-review-2026-12-18-final.md`
- 独立实现复核：最终 PASS，0 blocker、0 major、4 minor（不阻断）

## 独立实现复核

实现经历两轮独立复核。首轮 `REQUEST_CHANGES`（2 blocker / 2 major / 7 minor）：移动 UI 无法从 `confirming_owner` 进入 `active`；带待确认 claim 重启时因无目录快照误判 `revoked` / `credential_expired` 并暂停；active owner 的移动端确认路径不可达；普通 UI 原样显示 ticket / milestone / attempt / evidence / error 代码。

返修后第二轮独立复核 PASS（2 blocker / 2 major 全部确认修复，0 blocker / 0 major / 4 minor）。4 个 minor 记录为：`ticket_list` 为 change 8 读契约的增量扩展并有授权/拒绝测试；待确认投影为空并标 `fresh` 但无虚假内容；前端 `snake()` 动态字典键使静态 grep 断言较弱，Node 行为测试直接覆盖运行结果；极端情况下既有 `revoked` 成员记录与新的 pending claim 并存时刷新前可能短暂派生 `revoked`，刷新后纠正，测试流未触发。

## 已实现行为

- 生产入口 `cmd/lemonade-mobile/main.go` 组装真实控制面 socket、本机设备 keystore、签名目录缓存、relay TLS、discovery、QR hints、离线宽限、签名读 TTL 与确认超时。`POST /api/pairing/refresh` 经 `RefreshProjection` 刷新配对与投影，移动 UI 用该路由完成 `confirming_owner` 到 `active`；无隐藏直接 API 旁路。
- 一次性配对复用 change 1 邀请状态与认领状态，仅 active owner 可在同一 Space 确认；邀请重放、过期与撤销分别返回 `invite_consumed`、`invite_expired`、`invite_unavailable`。待确认 claim 使用既有 push key 与独立 AAD 的 AES-GCM 加密持久化，重启后先恢复待确认态，重连与刷新回放后恢复 `active`，不误判 `credential_expired`、不写离线暂停。
- 只读总览通过签名读请求复用 change 1 会话快照、change 3 `ListAgents` / `ListObservedSessions` / `GetObservedSession`、change 8 `ticket` / `attempt` / `evidence` / `review` / `delivery` 与带角色、范围和审计校验的 `ticket_list`；展示节点在线、Agent 与已配置模型标签、会话摘要、里程碑、Attempt、证据分组、风险与下一步。投影带 freshness，持久缓存不保存完整会话正文或原始证据。
- 连接路径复用 change 2/6 `Connector`、`DirectoryCache`、`OfflineGate`、`SelectPath`、Noise/TLS、QR 与 discovery、固定目录公钥；候选顺序保持 Tailscale → 局域网 → 中继，直连优先于中继；候选上限 8、默认 3 秒、硬上限 5 秒、中继预留 1 秒。
- 审批 `approval.resolve` 仅接受 approve / deny，提交后显示等待确认，匹配节点 `accepted` 结果、`approval.resolved` 的 `causation_id` / `epoch` / `status` 与签名快照后才显示已批准或已拒绝；暂停走独立 `session.pause`，以签名快照显示 `paused` 与控制纪元递增确认。
- 推送按六类事件白名单构造 `PushEnvelope`，校验禁用字段，本地静态加密持久化，按 `event_id` 去重并只触发签名读刷新；未知事件返回 `unknown_push_event` 并忽略。离线门复用 change 6，本地 last-sync 宽限跨重启生效、过期 fail-closed；重连校验签名与 `directory_seq` / `auth_version` 单调并幂等补 pending claim。
- 普通移动 UI 通过 `/api/dictionary` 与服务器填充的中文标签、图标与状态展示 ticket / milestone / attempt / evidence / review / delivery 状态和 57 个错误码，未知状态 fallback 为“状态未知”，不泄漏原始码；共享词汇 `internal/localspace/vocab.go` 同时供桌面 `frontend/desktop/backend/ticket_view.go` 复用。
- 授权与审计覆盖签名读/写、Space、角色、范围、撤销版本、有效期与快照有效性；移动端审计表为 append-only SQLite 触发器，不含模型密钥或邀请令牌。无 Provider / API Key 配置或密钥读写入口。

## 验证命令

最终日志位于 `docs/app/verification/mobile-companion/evidence/` 与 `tests/e2e/evidence-mobile-companion/`。

| 命令 | 结果 | 证据 |
| --- | --- | --- |
| `GOPROXY=off go test -race -count=1 ./...` | PASS，exit=0（`tests/e2e` 159.119s） | `docs/app/verification/mobile-companion/evidence/fix-go-test-race.txt` |
| `GOPROXY=off go vet ./...` | PASS，exit=0 | `docs/app/verification/mobile-companion/evidence/fix-go-vet.txt` |
| `GOPROXY=off go build ./...` | PASS，exit=0 | `docs/app/verification/mobile-companion/evidence/fix-go-build.txt` |
| `GOPROXY=off go test -race -count=1 ./tests/e2e -run TestMobileCompanion` | PASS，exit=0，18 个移动 E2E 测试全部通过（82.517s） | `docs/app/verification/mobile-companion/evidence/fix-mobile-companion-e2e.txt` |
| `openspec validate mobile-companion --strict` | PASS，exit=0，`Change 'mobile-companion' is valid` | `docs/app/verification/mobile-companion/evidence/fix-openspec-validate.txt` |
| `python3 scripts/openspec_gate.py --repo . --no-validate` | PASS，exit=0，`lemonade openspec gate passed` | `docs/app/verification/mobile-companion/evidence/fix-openspec-gate.txt` |

收口后（roadmap 改为 `verified` 并写入 `verify` 行）重新运行严格校验与完整 gate，输出记录于本文件末尾。

## 真实验收 E2E 覆盖

18 个 `TestMobileCompanion*` E2E 测试覆盖：配对重放、角色与范围拒绝、过期邀请、跨 Space 与密钥不匹配、缓存篡改、只读总览隐私、BYOK 无可用组合、路径优先级与降级预算、无路径恢复、审批错误与未确认、审批确认与独立暂停、推送白名单与脱敏加密、非权威推送、离线降级与重连幂等、离线宽限跨重启与过期 fail-closed、active owner 移动确认与生产刷新、待确认 claim 跨重启恢复、共享状态字典中文标签且无原始码、UX 边界与 append-only 审计。

## 非阻断边界

- 仓库离线构建不包含 APNS / FCM 厂商 SDK；`internal/mobile/push.go` 对真实平台推送显式返回 `push_platform_unavailable` 与 `apns_fcm_sdk_unavailable`，不伪造投递成功。白名单校验、加密持久化、去重与刷新触发链路均已实现并测试。
- 推送白名单保留 `superbot_message` 类别仅为 change 10 的 SuperBot 通知预留；本 change 不实现 SuperBot 目标接收、委托调度或聊天。
- 不接入模型 Provider、不读取或测试模型密钥；不归档、不合并 main、不发布生产。仓库无 remote，推送仍阻塞，未声称已推送。

## 收口校验日志

收口后（roadmap 改为 `verified`、写入 `verify` 行并勾选 tasks）运行：

| 命令 | 真实输出 | exit | 证据 |
| --- | --- | --- | --- |
| `openspec validate mobile-companion --strict` | `Change 'mobile-companion' is valid` | 0 | `docs/app/verification/mobile-companion/evidence/closure-openspec-validate.txt` |
| `python3 scripts/openspec_gate.py --repo .` | `lemonade openspec gate passed` | 0 | `docs/app/verification/mobile-companion/evidence/closure-openspec-gate.txt` |
