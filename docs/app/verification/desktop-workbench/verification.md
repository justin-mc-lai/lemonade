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
