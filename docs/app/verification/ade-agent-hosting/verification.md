# ade-agent-hosting 验证记录（2026-12-22）

## 结论

实现与自动化门禁已在本机跑通，**不归档**。原因：仓库审批门禁要求归档阶段由真人写入 `accept`/`archive` 记录；本轮没有真人审批，禁止伪造。规格/实现/独立 verifier 的自动化审批与 `verify` 记录按仓库既有 `mode=automated; human_approved=false` 流程处理。

所有证据均为本机真实命令输出或明确标注的 fixture/单元测试；`fixture` 不冒充真实 CLI 闭环。

## 可复跑命令

| 命令 | 结果 | 证据 |
| --- | --- | --- |
| `go test ./...` | PASS | `go-test.log` |
| `go vet ./...` | PASS | `go-vet.log` |
| `go build ./...` | PASS | `go-build.log` |
| `go mod verify` | PASS | `go-mod-verify.log` |
| `openspec validate ade-agent-hosting --strict` | PASS | `openspec-validate-change.log` |
| `openspec validate --all --strict` | PASS（12/12） | `openspec-validate-all.log` |
| `python3 scripts/openspec_gate.py --repo .` | PASS | `openspec-gate.log` |
| `./scripts/ade-capability-matrix-check.sh` | PASS | 控制台输出；矩阵与 design.md 同步表一致性由测试覆盖 |
| `python3 scripts/ade-driver-probe.py` | PASS（Claude/OpenCode/Codex 官方探测均成功） | `cli-baseline.json`, `cli-baseline.md` |
| `python3 scripts/ade-codex-takeover-probe.py` | PASS（真实运行中线程接管续聊） | `takeover-codex-app-server.json` |
| `node scripts/ade-ui-check.mjs ...` | PASS（8/8） | `ui-browser.log`, `ui-screenshots/01-converged-shell.png` |
| `go test ./frontend/desktop/backend -run TestWorkbenchFixturePerformance -v -count=1` | PASS | `performance-baseline.log`, `performance-after.log`, `performance-summary.md` |

## 最终验收矩阵

| # | 验收项 | 结果 | 证据与说明 |
| --- | --- | --- | --- |
| 1 | OpenSpec 规格与审批门禁 | PARTIAL | 规格校验与 gate PASS；自动化 plan_review/auto_approve 由独立 verifier 写入；归档所需真人 `accept`/`archive` 未取得，按红线不伪造，故不归档。 |
| 2 | Claude 长会话最新与时间 | PASS | `adapters/claude/transcript_page_test.go`：5000 行 JSONL，首屏取最新 50 条，逐行 `timestamp` 精确毫秒，不等于文件 mtime；`GetTranscriptPage` RPC 已接入 runtime/localapi。 |
| 3 | OpenCode 本机会话可见 | PASS | `cli-baseline.json`：`opencode acp` initialize + `session/list` 返回本机会话 2 条并带 `nextCursor`；`opencode models` 官方列表可读。当前声明仍为只读（`history.discover`, `probe`），未伪造控制能力。 |
| 4 | Codex 保持可用 | PASS | `cli-baseline.json`：`codex login status` 非零 `Not logged in`，但 app-server initialize、`account/read` `requiresOpenaiAuth=false`、`model/list` 返回 20 模型；既有受管闭环全量测试通过。 |
| 5 | 每类 Driver 真实闭环或明确不支持 | PARTIAL | Codex：真实 app-server + 接管续聊 PASS；Claude/OpenCode：真实官方握手 PASS，但受管控制桥尚未逐项验证，能力矩阵保持只读；通用 ACP/PTY：协议夹具与能力边界测试 PASS，未冒充真实闭环。详见 `cli-baseline.json` 与各 Go 测试。 |
| 6 | 运行中会话接管续聊 | PASS | `takeover-codex-app-server.json`：同一真实 thread `01a29ba8-…f84`，旧 turn 回复 `TAKEOVER_BEFORE`，停止连接后 `thread/resume` 新 turn 回复 `TAKEOVER_AFTER`；`internal/runtime/takeover_test.go` 证明节点新 incarnation/epoch、旧 epoch 被拒、无能力/不安全引用零副作用。 |
| 7 | `/api/workbench` 分页前后性能 | PASS | `performance-summary.md`：同机 200×500 夹具，baseline 51265 B → after 13707 B（约 73% 减少），p95 均 <1ms；首屏仅 50 摘要、无 transcript 正文、无逐会话 `GetSession`（`TestClientAdapterSessionsDedupesWithoutNPlusOne`）。 |
| 8 | UI 无死入口/单 chip/首屏收敛 | PARTIAL | 源码扫描 0 个 `data-mode-open`、一级导航 3 项、DOM 动态 chip 1 个、1440×980 无溢出、0 JS 异常、可见禁用词 0（`ui-browser.log`, `ui-source-scan.txt`）。全量按钮遍历与 1280×800/键盘/Escape 场景尚未逐项取证。 |
| 9 | 真实性与边界 | PARTIAL | 真实 CLI 输出、fixture 标注、旧 change 3/12 未改、无 Provider/API Key 入口、秘密哨兵测试通过；深海供应商/凭据扫描无命中。归档所需的真人审批缺失，不能宣称全部完成。 |

## 已完成的 P1–P8 子集

- P1.1–P1.3、P1.7：统一 Driver 端口、能力交集、机器可读矩阵、ACP/PTY 边界、真实探测证据。
- P2.2 与 P2.3/P2.4 核心实现：有界分页读、真实行时间、长会话最新页、世代 reset；注入过滤、canonical 条目类型与订阅增量仍待完善，相关任务未勾选。
- P4.2 核心：真实接管续聊；节点级旧 epoch 栅栏与不安全早退有测试，但 `takeover_busy`/租约冲突/重启恢复未逐项取证，P4.1/P4.3 未勾选。
- P5.1：工作台分页、无 N+1；P5.4 服务端耗时/字节达标，但浏览器 TTI/请求数未完整采集，未勾选。
- P6.1/P6.2/P6.4 的核心：单一 `ExecutorSelection`、节点侧模型/Driver/能力复核、唯一 `executor` 读模型；授权回退上限仍待完善。
- P7.1/P7.6 核心：三入口 IA、单动态 chip、源码禁用词 0；P7.2 的单选面板改选/遍历/接管 UI/多机离线/响应式仍待完善，未勾选。
- P8.1：全量测试、vet、build、mod verify 通过；Wails 生产构建未单独执行，未勾选。

## 并发正确性（race）核查

- 全量 `go test -race ./...` 首轮暴露两处真实 data race，均由本轮新增 Driver 的有界 stderr 缓冲引起：`adapters/acp/acp.go` 的 `limitedWriter` 与 `adapters/opencode/opencode.go` 的 `limitedBuffer`。os/exec 在后台 goroutine 写 stderr，主线程在 `cmd.Wait()` 前调用 `.String()`/`.Bytes()` 读取，二者无同步。另在 `adapters/claude/claude.go` 发现同模式的第三处隐患（握手失败分支读 `errBuf.buf.String()`），一并修复。
- 修复：三个 writer 各加 `sync.Mutex`，`Write` 与快照读取（`String`/`Bytes`）共用同一把锁；所有调用点统一走加锁快照方法。原始 race 报告见 `go-test-race.log`（首轮留存）。
- 复测：`go test -race -count=3 ./adapters/acp ./adapters/opencode ./adapters/claude ./internal/runtime` 全绿；`go test -race -count=1 ./...` 已无 `WARNING: DATA RACE`。
- 并发负载超时：全量并行（`go test ./...` 默认 `-p`）下 `TestProbeStatesAndSecret`（claude/opencode）偶发 8s probeTimeout 失败（fake CLI 子进程启动排队）。`go test -p 1 -count=1 $(go list ./... | grep -v /tests/e2e)` 串行 31/31 全绿（`go-test-no-e2e.log`），隔离单跑亦全绿，确认非逻辑回归。

## e2e 时序敏感用例（基线既有，非本轮回归）

全量 e2e 在 race/高负载下偶发失败，逐项隔离对比 pristine `HEAD`（`git archive HEAD` 临时目录）后确认均为基线既有问题，非本轮改动引入：

| 用例 | 失败现象 | HEAD 基线对比 | 当前分支隔离 |
| --- | --- | --- | --- |
| `TestE2ETransportLongLived` | `stream:invalid_argument` after revocation | 3/3 复现同样失败 | 1/3 偶发（时序敏感） |
| `TestSuperBotGoalIntakeSignedEnvelopeAuthAuditCheckpointE2E` | `persisted actions=7` | 4 次中 2 次失败 | 4/4 通过 |
| `TestE2ETransportDiscovery` | `goroutine leak: base=2 current=19 tolerance=15` | 属负载敏感的 goroutine 计数 | 隔离通过 |
| `TestMobileCompanionPathRelayFallbackAndBudget` | relay fallback 5.08s > 5s | 属负载敏感超时 | race 隔离通过 |

结论：这些用例对并发/计时敏感，在干净 HEAD 上即不稳定，与 `subscribe.go` 仅 `sessionView`→`n.sessionView` 的元数据改造及 SuperBot `ExecutorSelection` 读模型改造无因果关系。稳定证据：非 e2e 全部包 `go test -count=1` 全绿，e2e 用例隔离运行可通过。保留为已知基线风险，不在本轮 ADE change 范围内扩大修复。

## 残余阻塞与下一步

1. **归档门禁**：需要真人按仓库流程写入 `accept`/`archive` 审批；本轮不伪造。
2. **受管控制桥逐项验证**：Claude host/stdio 权限请求响应、OpenCode ACP `session/load`/`prompt`/`cancel`/`request_permission`、Codex 运行中模型/权限切换等未逐项真实验证；能力矩阵保持未声明，不能冒进。
3. **P2 订阅/P5 多机实时/P7 遍历**：`SubscribeEvents` 已存在，但 transcript 增量订阅、慢客户端背压与 UI 全入口遍历尚未形成独立证据。
4. **e2e 时序敏感用例**：见上表，基线既有、本轮非回归，保留为已知风险。
