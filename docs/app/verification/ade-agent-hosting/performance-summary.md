# /api/workbench 200×500 夹具前后实测

- 环境：本机 Go 测试进程 + `httptest` 真实 HTTP handler/view builder；夹具 200 会话 × 500 事件计数。
- 基线：`git archive HEAD` 到临时目录，加入同一测试文件后运行；原始输出见 `performance-baseline.log`。
- 改动后：当前工作树，原始输出见 `performance-after.log`。
- 命令：`go test ./frontend/desktop/backend -run TestWorkbenchFixturePerformance -v -count=1`

| 版本 | p50 | p95 | 响应字节 | 判据 |
| --- | --- | --- | --- | --- |
| baseline | 0ms | 0ms | 51265 | 全量摘要，随会话数线性增长 |
| after | 0ms | 0ms | 13707 | p95 ≤500ms、≤512KiB、首屏仅 50 摘要且不含 transcript 正文 |

说明：测试进程本机耗时低于 1ms 粒度，p50/p95 均记录为 0ms；两版均通过阈值。响应字节由 51265 降至 13707（约 73% 减少），证明首屏不再携带全量会话摘要。浏览器首屏交互检查另见 `ui-browser.log` 与截图。
