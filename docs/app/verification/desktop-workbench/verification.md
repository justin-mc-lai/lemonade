# desktop-workbench 实现与验证证据

- Change：`desktop-workbench`（C8 桌面工作台）
- 冻结规格 SHA-256：`6dd3e6bba0b07758b1d28bb33c8e9b73edffe9d493c8b0e6a5893cb94fcf7eac`
- 自动评审批准：`openspec/approvals/desktop-workbench.tsv` 的 `auto_approve` 行（`mode=automated`、`human_approved=false`、verifier `verifier:6dd3e6bba0b0`、conclusion=PASS）
- 对齐矩阵：`docs/app/verification/desktop-workbench/prd-traceability.md`
- 证据目录：`docs/app/verification/desktop-workbench/verification/`

## 命令结果

| 命令 | 结果 | 证据 |
| --- | --- | --- |
| `GOPROXY=off go test -race -count=1 ./...` | PASS，exit=0，全部包 `ok` | `verification/race.log`、`verification/race-summary.txt` |
| `GOPROXY=off go vet ./...` | PASS，exit=0 | `verification/vet.log` |
| `GOPROXY=off go build ./...` | PASS，exit=0 | `verification/build.log` |
| `openspec validate desktop-workbench --strict` | PASS，`Change 'desktop-workbench' is valid` | `verification/openspec-validate.log` |
| `python3 scripts/openspec_gate.py --repo . --no-validate` | PASS，`lemonade openspec gate passed` | `verification/gate.log` |

## 行为覆盖

- `frontend/desktop/backend/backend_test.go` 覆盖首屏四要素和唯一主操作、读取失败保留最后视图并标记过期、无可用模型显示不支持和下一步、状态字典文字/图标、命令状态只在节点终态后推进、HTTP/JSON 契约和内嵌资源。
- `cmd/lemonade-desktop/main.go` 无登录步骤，读取本地身份与目录，构造共享 view model；根节点零账号直接启动。
- 普通视图只暴露目标、进展、风险、下一步、机器、会话和模型；协议、连接细节和诊断折叠显示。
- 发送 prompt、暂停、恢复、批准/拒绝通过 `client.Identity.SignedCommand` 提交，沿用幂等键、有效期和签名校验。
- 缓存文件只保存共享 view model，不保存会话正文或模型密钥。

## 有边界回退与诚实限制

- 本环境离线，`npm install --offline` 无法解析缓存的 React/Vite metadata。实现提供同源 HTML/CSS/JS，由 `frontend/desktop/backend` 直接服务；Vite `src/` 保留为后续前端 source of truth。
- 未运行真实 Wails/WebView 或 Playwright 浏览器测试。不能据此声称真实 WebView 渲染、键盘遍历或像素级对比已通过。
- 验证由 Go 后端 HTTP/JSON 契约测试、共享 view model 测试、资源内嵌测试和全仓 race/vet/build 覆盖。浏览器依赖恢复后仍需补跑 E2E 并保存截图。
- 不归档、不合并 main、不做生产发布。

## 独立评审修复复核（2026-12-17T14:23:22Z）

首次独立实现评审在 `0b51f3e` 给出 REQUEST_CHANGES：3 blocker、1 major。修复在工作树完成，没有改写历史提交。

- BLK-1：已加入 `GET /api/session-detail` 和 UI 会话详情入口；终端、文件树、diff 无权威数据时显示 `unsupported`，不伪造内容。证据：`frontend/desktop/backend/http.go:31`、`frontend/desktop/backend/assets/app.js:118`。
- BLK-2：已加入 prompt、暂停、恢复、批准、拒绝控件；通过签名命令提交，只有 `GET /api/command-result` 的权威结果才能推进终态。证据：`frontend/desktop/backend/assets/app.js:145`。
- BLK-3：`cmd/lemonade-desktop/main.go` 支持无 `-config` 首启，经 change 1 流程初始化本地 Space 与设备身份，重启幂等；显式 `-config` 保留。证据：`cmd/lemonade-desktop/main.go:275`。
- MAJ-1：任意客户端 `POST /api/results` 已移除，命令状态只能来自权威读；读取失败时缓存投影标记 `stale/offline`，不会显示 `success`。证据：`frontend/desktop/backend/viewmodel.go:105`、`frontend/desktop/backend/viewmodel.go:305`。

复核命令与结果：

| 命令 | 结果 |
| --- | --- |
| `GOPROXY=off go test -race -count=1 ./...` | PASS，exit=0，全部包 ok |
| `GOPROXY=off go vet ./...` | PASS，exit=0 |
| `GOPROXY=off go build ./...` | PASS，exit=0 |
| `openspec validate desktop-workbench --strict` | PASS，`Change 'desktop-workbench' is valid`，exit=0 |
| `python3 scripts/openspec_gate.py --repo .` | PASS，`lemonade openspec gate passed`，exit=0 |

独立复核确认无剩余 blocker/major；无配置首次启动和重启 smoke 均返回 `freshness=success, nodes=1`，`-race` 与 `vet` 通过。日志见 `frontend/desktop/verification-fix/`。

## 第二次独立复核与受管会话修复（2026-12-17T14:52:25Z）

第二次独立复核用真实 `session.start` 创建受管会话，发现观察会话枚举路径不能让工作台看到受管会话，因此会话详情和指令控件仍不可达。该 blocker 已通过新增 `ListManagedSessions` 权威签名读修复。

- `internal/runtime/managed_list.go:16-56`：节点绑定、签名读、成员/角色/范围/过期校验后，只读投影当前受管会话。
- `proto/lemonade/v1/node.proto:18,218-224`、`internal/localapi/node_handler.go:217-227`、`internal/client/client.go:206-212`：RPC 贯通。
- `frontend/desktop/backend/client_adapter.go:89-134`：工作台合并受管与 observed 会话，受管会话不会被 observed 只读标记降级。
- `frontend/desktop/backend/viewmodel.go:175-195`、`frontend/desktop/backend/http.go:58-93`、`frontend/desktop/backend/client_adapter.go:139-166`：命令仅凭 session id 可通过实时签名读解析拥有节点。
- `frontend/desktop/backend/types.go:122`：`SessionView.NodeID` 标记 `json:"-"`，用户可见 JSON 不含内部 node_id。
- `internal/localapi/managed_desktop_e2e_test.go:94-166`：真实 runtime + localapi E2E 证明受管会话出现在 `/api/workbench`，`IsObserved=false`，详情返回 200 且含 `send_prompt`/`pause` 控件；命令结果可从节点权威读回。
- `internal/localapi/managed_sessions_test.go:11-63`：错误 target 与未签名读被拒绝。

最终独立复核结论：PASS，0 blocker、0 major、2 minor。两个 minor 均不阻断：详情仍从最近一次工作台缓存查找会话，缓存后新建的会话要先刷新；`CommandRequest.NodeID` 仍可由本地调用方提供，但命令仍由本地身份签名且目标节点必须在适配器白名单内。

最终命令结果：

| 命令 | 结果 |
| --- | --- |
| `make proto` | PASS，exit=0，重新生成文件与工作树一致 |
| `GOPROXY=off go test -race -count=1 ./...` | PASS，exit=0，全部包 ok |
| `GOPROXY=off go vet ./...` | PASS，exit=0 |
| `GOPROXY=off go build ./...` | PASS，exit=0 |
| `openspec validate desktop-workbench --strict` | PASS，exit=0 |
| `python3 scripts/openspec_gate.py --repo .` | PASS，exit=0 |

证据：`frontend/desktop/verification-fix/`。
