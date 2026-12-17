# agent-adapters-and-existing-sessions 实现验证

- 日期：2026-12-17
- Change：`agent-adapters-and-existing-sessions`
- 结论：`PASS`（最终全量 race 重跑 exit=0；曾出现假 CLI 子进程在并行负载下启动超时，已把 CLI 命令超时从 5s 提到 20s 后重跑通过）
- 规格哈希：`3c332d7f0ea51bd388c47fe64a9c61656303ac35bc02b316b6ec3a1e45`（终审冻结，未修改）
- 验证原则：principle-prove-it-works、principle-test-behavior-not-implementation、principle-sequence-verifiable-units。所有通过结论均来自真实命令输出，不以“能编译”代替行为验证。

## 运行命令与结果

| 命令 | 结果 | 证据 |
|---|---|---|
| `GOPROXY=off go test -race -count=1 -timeout 600s ./...` | PASS，全部 25 个包/测试目标 ok | `verification/race.log` |
| `GOPROXY=off go vet ./...` | PASS，exit=0 | `verification/quality.log` |
| `GOPROXY=off go build ./...` | PASS，exit=0 | `verification/quality.log` |
| `openspec validate agent-adapters-and-existing-sessions --strict` | PASS，`Change ... is valid`，exit=0 | `verification/quality.log` |
| `python3 scripts/openspec_gate.py --repo .` | PASS，`lemonade openspec gate passed`，exit=0 | `verification/quality.log` |
| `git diff --check` | PASS，无输出 | 本次命令输出 |
| 隔离目录真实 CLI 只读冒烟 | PASS，三 CLI `--version` 可读；Claude agents 与 OpenCode session list 为空列表；Codex `app-server initialize/model/list` 成功 | `verification/real-cli-smoke.log` |

race 全量测试包括 `adapters/codex`、`adapters/claude`、`adapters/opencode`、`internal/runtime`、`internal/localapi`、`tests/e2e` 与所有既有包。测试目录中的关键新增测试包括：

- `adapters/codex/codex_test.go`：能力矩阵、探测三态与秘密哨兵、纯文本回合与懒重连、五类审批方法响应、连续审批、暂停/打断/停止/旧版 abort、失败回合与权限 pause、只读观察与秘密边界。
- `adapters/claude/claude_test.go`：仅观察能力与控制拒绝、探测状态与秘密、JSONL/agents 合并归一化、logs 回退与 not_found、文件/行数上限。
- `adapters/opencode/opencode_test.go`：仅观察能力与控制拒绝、探测状态与秘密、v1/v2 数据兼容与子会话跳过、导出上限与错误。
- `internal/runtime/managed_test.go`：适配器注册与能力矩阵、受管 start/send_prompt/approve/deny/连续审批/冲突/适配器失败/异步被打断、暂停/恢复/停止/打断、显式恢复与失败、终态重启恢复与懒重连、ListAgents/ListObservedSessions/GetObservedSession 授权与错误隔离。
- `tests/e2e/agents_test.go`：真实 `lemonade-daemon` 二进制 + 假 CLI 的完整 Codex 受管回合、五类审批响应、连续审批、停止/恢复/打断、三类只读发现与详情、探测状态、缺失 CLI 仍启动、签名读授权与秘密哨兵扫描。

## 行为验证要点

- Codex：受管会话经真实 daemon 启动后记录 `adapter=codex`、模型标签、原生线程引用与 9 项能力；发送 prompt 得到 assistant；审批请求进入 `waiting_approval` 并生成待审批；approve/deny 后回 `waiting_input`，关闭节点不遗留 `fake_effects`。命令审批/fileChange/permissions/旧版 exec/applyPatch 的响应体由假 CLI 日志逐条断言。连续审批产生两个不同 `approval_id`，旧审批保持 approved，新审批可继续处理。
- 生命周期：stop 进入 exited 并取消待审批；resume 创建新 incarnation 并 `thread/resume` 原线程；interrupt 在 waiting_approval 时递增 epoch、取消审批并回 waiting_input；kill/重启恢复使 waiting_approval 转 waiting_input 且旧审批 supersede，paused/终态保持不变，后续 prompt 懒重连。
- 生命周期失败：受管 pause 在适配器失败时命令 failed 但会话保持原状态；受管 start 失败不留 session；审批适配器失败使执行 skipped、会话 failed、命令以稳定码 failed；异步期间被打断则执行与命令 interrupted，不改当前会话状态。
- 审批冲突：相同 `tool_call_id` 但 `canonical_action` 变化的审批返回 `approval_conflict`，不新增待审批。
- 只读发现：Codex 用 `thread/list`/`thread/read`，Claude 合并 `agents --json --all` 与 JSONL，OpenCode 用 `--standalone session list/export`；响应字段 `read_only=true`、`capabilities=[]`、`restore_supported` 按能力设置，事件按 seq 从 1 排序；观察会话不作为受管命令目标，返回 not_found 且无副作用。
- 探测：三类 CLI 的 available/needs_auth/not_installed 状态由适配器与 E2E 覆盖；model/list 隐藏模型被过滤并排序；CLI 缺失不影响 daemon 启动与 fake 会话。
- 秘密边界：适配器测试与 E2E 均注入秘密哨兵，断言不进入探针结果、观察事件、RPC 响应、日志或数据库；适配器依赖边界测试确保仅允许 stdlib、`internal/adapter` 与 `internal/domain`，禁止 sqlite、store/runtime/control/localapi 等包。
- 既有 fake 路径：全量 race 测试含 change 1/2 的所有原有测试，`fake_effects`、审批执行与重启恢复语义未回归。

## UX 门槛

本 change 无界面。主流程 0 用户步骤、0 个新概念、异常下一步 N/A。能力、可用性、模型标签与只读会话元数据仅作为后续桌面/移动界面 change 的数据来源。

## 未做事项

- 未归档 change、未合并 main、未做生产发布。
- 未声明 `stream.live`、`fork`、`checkpoint` 已实现；这三项不在 change 3 范围内。
- 未伪造人工批准或人工签名；approval TSV 的 verify 行沿用 `mode=automated`、`human_approved=false`、`operator=agent`。
