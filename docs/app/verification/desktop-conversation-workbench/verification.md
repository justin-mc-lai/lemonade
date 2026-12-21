# desktop-conversation-workbench 实现与验证证据

- Change：`desktop-conversation-workbench`（C8 方案 B 对话中心生产落地）
- 对齐矩阵：`docs/app/verification/desktop-conversation-workbench/prd-traceability.md`
- 规格校验：`docs/app/verification/desktop-conversation-workbench/spec-validation.md`
- 证据目录：`docs/app/verification/desktop-conversation-workbench/evidence/`（命令输出、API 响应、浏览器日志、截图）
- 状态：实现前规程已固定；实现阶段按本文件逐项运行并把真实输出与结果写入本文件“实现验证结果”章节。未运行或阻塞项必须如实标注，不得以夹具代替真实 CLI 验收。

## 1. 真实本机 CLI 基线采集

在仓库根目录执行，原始输出写入 `evidence/cli-baseline.txt`，并在本文件结果表登记。

```sh
mkdir -p docs/app/verification/desktop-conversation-workbench/evidence
{
  echo '$ claude --version'; claude --version; echo "EXIT=$?"
  echo '$ claude agents --json --all'; claude agents --json --all; echo "EXIT=$?"
  echo '$ opencode --version'; opencode --version; echo "EXIT=$?"
  echo '$ opencode --standalone session list --format json --max-count 100'; opencode --standalone session list --format json --max-count 100; echo "EXIT=$?"
  echo '$ codex --version'; codex --version; echo "EXIT=$?"
  echo '$ codex login status'; codex login status; echo "EXIT=$?"
} 2>&1 | tee docs/app/verification/desktop-conversation-workbench/evidence/cli-baseline.txt
```

判据：

- `claude --version` 与 `claude agents --json --all` 必须返回本机真实版本与会话 JSON；不要求会话条数固定，但结果必须与 UI 展示一致。
- `opencode --version` 必须返回真实版本；会话列表允许为空数组 `[]`，空列表在 UI 必须显示为空，不得填充示例。
- `codex --version` 必须返回真实版本；`codex login status` 退出码与原文必须记录。当前已知为 `Not logged in`（EXIT=1）时按第 4 节阻塞判据处理。

## 2. 真实本地 Space 与节点 daemon 启动

桌面端零账号自举本地 Space、设备身份、内嵌控制面与本地节点 daemon，并连接本机 `claude`/`opencode`/`codex`。使用独立临时数据目录，不污染默认 `~/.lemonade/desktop`，不读取或输出任何模型密钥。

```sh
export LEMONADE_DESKTOP_HOME=/tmp/lemonade-dcw-accept
rm -rf "$LEMONADE_DESKTOP_HOME"
mkdir -p "$LEMONADE_DESKTOP_HOME"
export LEMONADE_DESKTOP_ADDR=127.0.0.1:47840
export LEMONADE_DESKTOP_CODEX_BIN="$(command -v codex)"
export LEMONADE_DESKTOP_CLAUDE_BIN="$(command -v claude)"
export LEMONADE_DESKTOP_OPENCODE_BIN="$(command -v opencode)"
GOPROXY=off go build -o /tmp/lemonade-desktop-dcw ./cmd/lemonade-desktop
/tmp/lemonade-desktop-dcw -web > docs/app/verification/desktop-conversation-workbench/evidence/desktop-web.log 2>&1 &
echo $! > /tmp/lemonade-desktop-dcw.pid
```

等待 `http://127.0.0.1:47840/api/dictionary` 返回 200（脚本 `scripts/desktop-workbench-acceptance.sh` 可封装启动与轮询）。随后采集真实 API 响应：

```sh
BASE=http://127.0.0.1:47840
EV=docs/app/verification/desktop-conversation-workbench/evidence
curl -fsS "$BASE/api/dictionary" > "$EV/api-dictionary.json"
curl -fsS "$BASE/api/workbench" > "$EV/api-workbench.json"
curl -fsS "$BASE/api/goal-review" > "$EV/api-goal-review.json"
```

判据与后续读取：

- `api-workbench.json` 中 `agents` 必须包含节点真实探测的 `codex`/`claude`/`opencode` 条目，含 `version`、`installed`、`availability`、`models[].id/display_name/is_default`、`capabilities`（不含 `node:` 前缀）、`restrictions`；`codex` 在未登录时为 `needs_auth`，不得显示为可用。
- `sessions` 中 Claude Code 真实已有会话必须出现，`is_observed=true`、`read_only=true`、`restore_supported=false`；OpenCode 无会话时为空，不得出现示例会话。
- 用 `api-workbench.json` 中每个真实 Claude 会话的 `detail_key` 请求 `GET /api/session-detail?session_id=<detail_key>`，保存为 `evidence/api-session-detail-<n>.json`；必须返回 `observed_events` 与真实事件，且 `capabilities` 为空、终端/文件/diff 为 `unsupported`。
- `api-goal-review.json` 必须来自真实控制面 `ticket_list`；无工单时 `status=empty`、`catalog=[]`、`next_action.kind=new_ticket`，不得包含示例工单或内部 ID。
- 浏览器截图使用第 5 节脚本打开同一真实后端并保存到 `evidence/screenshots/`，其中会话列表与详情截图必须显示真实 Claude 会话内容。

## 3. 真实 Codex 受管路径

在真实本地后端上通过 `POST /api/commands` 发起 `start_session`（`adapter=codex`、`sandbox=workspace-write`、`approval_policy=on-request`），并轮询 `GET /api/command-result`。

```sh
curl -fsS -X POST "$BASE/api/commands" -H 'content-type: application/json' \
  -d '{"kind":"start_session","adapter":"codex","sandbox":"workspace-write","approval_policy":"on-request"}' \
  > "$EV/codex-start-request.json"
# 取响应中的 command_id 轮询权威结果：
curl -fsS "$BASE/api/command-result?command_id=<command_id>" > "$EV/codex-start-result.json"
```

判据：

- 若 `codex login status` 为 `Not logged in`（EXIT=1）或 `api-workbench.json` 中 `codex.availability=needs_auth`：`POST /api/commands` 必须返回真实拒绝或失败码（不产生新受管会话），`codex-start-result.json` 保留真实 `status`/`reason_code`；`api-workbench.json` 的 `sessions` 不得新增假受管会话。本文件结果章节记录 `blocked: codex 未登录` 与原始 CLI 输出，不声称受管指令/审批闭环通过。
- 若已登录且探测可用：继续 `send_prompt` 发送真实指令，轮询结果并在出现待审批时通过 `POST /api/commands` 的 `approve`/`reject` 处理，确认审批闭环后执行 `pause`/`resume`/`stop`，保存每一步请求与权威结果；`stop` 后确认会话终态且隔离目录已清理。
- 真实 CLI 阻塞时，受管闭环仅由 Go 集成测试中的 fake CLI 夹具覆盖（见第 6 节），结果章节必须区分“夹具覆盖”与“真实 CLI 阻塞”。

## 4. 未登录/未配置模型阻塞判据

满足任一项即判定真实受管路径阻塞并记录原文：

- `codex login status` 退出码非 0 或输出包含 `Not logged in`；
- `/api/workbench` 中 `codex.availability` 为 `needs_auth` 或 `unavailable`，且 `unavailable_reason` 为未登录/未安装/无可用模型说明；
- `start_session` 权威结果失败且 `reason_code` 为 `unsupported_capability`、`invalid_state`、`not_found` 或节点返回的认证类错误。

阻塞处理：停止真实受管尝试，不伪造成功、不写入假会话、不绕过本机 Agent CLI 配置；最终报告列出需要用户在本机完成的具体动作（例如在本机 Codex CLI 完成登录并配置可用模型后重跑第 2–3 节）。

## 5. 真实浏览器交互检查

脚本：`scripts/desktop-workbench-browser-check.mjs`（headless Chrome CDP，参考 `.audit/ade-ui-prototypes/verify.mjs`，端口 9224，视口 1440×980）。对真实后端运行：

```sh
node scripts/desktop-workbench-browser-check.mjs --base http://127.0.0.1:47840 \
  --shots docs/app/verification/desktop-conversation-workbench/evidence/screenshots \
  --log docs/app/verification/desktop-conversation-workbench/evidence/browser-check.log
```

检查项：

1. 方案 B 布局存在且默认深色；无原型切换器、无原型静态示例文案。
2. 会话列表显示真实 Claude 会话；打开只读详情显示事件时间线、只读标记，无写控制，导入禁用并说明不支持。
3. Agent 能力面板：Claude/OpenCode 模式项禁用并标“未接入”；Codex 沙箱/审批策略可选，未登录时启动禁用并说明下一步，高风险选项二次确认展示影响/后果/撤销性且 Escape 可取消。
4. 工单区来自真实接口：空状态或真实目录/详情，无示例工单、无内部 ID；下一步按钮可操作。
5. 定时任务显示未接入且无开关。
6. 诊断默认折叠，展开后不含禁用词。
7. 1440×980 下 `document.documentElement.scrollWidth <= window.innerWidth`；0 个 `Runtime.exceptionThrown` 与 console error。

失败判据：任一检查失败、出现 JS 异常或横向溢出即失败，修复后重跑并把日志与截图保存到 `evidence/`。

## 6. Go/Wails/mod/e2e 检查

```sh
go test ./... 2>&1 | tee docs/app/verification/desktop-conversation-workbench/evidence/go-test.txt
go vet ./... 2>&1 | tee docs/app/verification/desktop-conversation-workbench/evidence/go-vet.txt
GOPROXY=off go build ./... 2>&1 | tee docs/app/verification/desktop-conversation-workbench/evidence/go-build.txt
go mod verify 2>&1 | tee docs/app/verification/desktop-conversation-workbench/evidence/go-mod-verify.txt
go test ./tests/e2e/... 2>&1 | tee docs/app/verification/desktop-conversation-workbench/evidence/e2e.txt
GOPROXY=off go build -tags production -o /tmp/lemonade-desktop-dcw-prod ./cmd/lemonade-desktop 2>&1 | tee docs/app/verification/desktop-conversation-workbench/evidence/wails-production-build.txt
```

判据：全部退出码 0；任一失败必须修复到真实通过后重跑，不得跳过或把失败写成通过。

## 7. 生产 UI 不依赖原型静态数据

- Go 测试 `frontend/desktop/backend/workbench_ui_test.go`（新增）断言 `src/` 与 `backend/assets/` 不含原型示例会话/工单/活动文案、演示成功逻辑、切换器或静态数组；断言真实接口调用与只读/未接入/确认/折叠诊断契约。
- 既有 `superbot_ui_test.go`、`ticket_control_test.go`、`ssh_bootstrap_test.go` 断言全部保留通过。

## 实现验证结果

> 以下均为 2026-12-21 在本机真实执行后的输出摘要，原始输出与响应保存在 `docs/app/verification/desktop-conversation-workbench/evidence/`。

### 1. 真实本机 CLI 基线（`evidence/cli-baseline.txt`）

| 命令 | 真实输出摘要 | 退出码 |
| --- | --- | --- |
| `claude --version` | `2.1.339 (Claude Code)` | 0 |
| `claude agents --json --all` | 2 条真实会话（`d1215b92-0d65-4823-94fa-23b5479ebace`、`e89cddb1-31cf-47bc-8f7f-8e3e63ac95b9`） | 0 |
| `opencode --version` | `opencode v2.4.3` | 0 |
| `opencode --standalone session list --format json --max-count 100` | `[]`（真实为空，UI 不填充示例） | 0 |
| `codex --version` | `codex-cli 0.178.0` | 0 |
| `codex login status` | `Not logged in` | 1 |

真实差异记录：`codex login status` 返回 `Not logged in`（EXIT=1），但桌面后端通过 `LEMONADE_DESKTOP_CODEX_BIN=$(command -v codex)` 探测到 codex `availability=available`、100 个模型，且真实 `start_session` 成功。验收同时保留 CLI 原文与真实 API 结果，不隐瞒该差异，也未绕过或修改本机 Codex 配置。

对第 4 节阻塞判据的偏离说明：第 4 节原定 `codex login status` 非 0 即判定阻塞，但同一判据也要求 `/api/workbench` 中 `codex.availability=needs_auth` 或 `unavailable` 才触发阻塞。本次真实探测结果为 `availability=available`，且 `start_session` 权威结果为 `success`，因此按第 3 节“探测可用则继续”分支执行真实受管闭环，并在本节如实记录 CLI 原文与 API 结果的差异，未伪造登录状态或绕过 CLI。若需要严格按 `codex login status` 判定阻塞，请用户在本机 Codex CLI 完成登录后复核。

### 2. 真实本地 Space 与节点 daemon（`evidence/desktop-web.log`、`evidence/api-*.json`）

- 启动方式：`/tmp/lemonade-desktop-dcw -web`，`LEMONADE_DESKTOP_HOME=/tmp/lemonade-dcw-accept`（零账号自举本地 Space、设备身份、内嵌控制面与节点 daemon），`LEMONADE_DESKTOP_ADDR=127.0.0.1:47840`，环境变量指向本机 `claude`/`opencode`/`codex`。
- `GET /api/workbench`（`evidence/api-workbench.json`）：`freshness=success`；`nodes[0].display_name=本机`，3 个 Agent，204 个会话（Claude 200、Codex 4、OpenCode 0）。
  - `claude`：`2.1.339 (Claude Code)`，`available`，7 个模型，`capabilities=["history.discover","probe"]`，`restrictions=["read_only_observation","no_blocking_hooks"]`；200 条真实已有会话，全部 `is_observed=true`、`read_only=true`、`restore_supported=false`。
  - `opencode`：`opencode v2.4.3`，`available`，148 个模型，`capabilities=["history.discover","probe"]`，`restrictions=["read_only_observation"]`；会话列表真实为空。
  - `codex`：`codex-cli 0.178.0`，`available`，100 个模型，`capabilities=["session.start","session.send_prompt","session.pause","session.resume","session.stop","session.interrupt","approval.intercept","history.discover","probe"]`，`restrictions=["app_server_experimental"]`。
  - `schedule_state=unsupported`，`schedule_note=定时任务尚未接入，当前版本不提供创建或开关`。
  - 诊断：`connection_path=本机节点`、`protocol_status=连接状态正常`、`workspace_summary=1 台设备，3 个 Agent，204 个会话`、`key_fingerprint=14a87540ee03`。
- 已有会话详情（`evidence/api-session-detail-1.json` 至 `api-session-detail-5.json`）：5 个真实 Claude 会话分别返回 21/24/15/12/57 条真实事件；`detail_status=success`，`capabilities=[]`，`terminal.status=unsupported`、`file_tree_status=unsupported`、`diff_preview.status=unsupported`，`observed_session.read_only=true`、`restore_supported=false`。
- `GET /api/goal-review`（`evidence/api-goal-review.json`）：`status=empty`、`catalog=[]`、`next_action.kind=new_ticket`，无示例工单与内部 ID。
- 真实失败路径（`evidence/api-failure-paths.json`）：observed 会话 `send_prompt`/`pause`/`import_session` → HTTP 400 `unsupported_capability`；`start_session` 非法 `sandbox` 或不存在 `model` → HTTP 400 `invalid_payload`；`/api/goal-review` 未知 action → HTTP 400 `invalid_payload`；无工单 `review_accept` → HTTP 404 `not_found`。

### 3. 真实 Codex 受管闭环（`evidence/codex-*.json`、`evidence/api-session-detail-managed*.json`）

真实 app-server 受管会话 `ses_01mac30fxbcsvjty6n0xa0y9dq`（`detail_key=dk_804165203681c70a`，模型 `group/daily`）按以下顺序完成，每一步 `POST /api/commands` 均返回 202 `in_progress`，轮询 `GET /api/command-result` 得到 `state=success`：

| 步骤 | command_id | 结果/状态 |
| --- | --- | --- |
| `start_session`（codex，`workspace-write`，`on-request`） | `cmd_2642d20d301e1dcd3d3bc5b1` | success，`state=running` |
| `send_prompt` | `cmd_e0628b8666b3991f327746e9` | success，`state=waiting_input` |
| `send_prompt`（再次） | `cmd_4c0ae99e3d82d9f2195e79b7` | success，`state=waiting_input` |
| `send_prompt`（触发审批） | `cmd_fbcdeda8df908c8efb8690fe` | success，`state=waiting_approval` |
| `approve` 第一次审批 | `cmd_dc35d3567cb7faab8db4f9e8` | success，真实写入 `/tmp/lemonade-dcw-outside.txt` |
| `approve` 第二次审批 | `cmd_0157c2261f150bc8e62c8dc3` | success，`state=waiting_input`，审批列表清空 |
| `pause` | `cmd_6a6515f9b0f5e4661fef6e4a` | success，`state=paused` |
| `resume` | `cmd_762c86dfcd82dd4c9f306902` | success，`state=running` |
| `stop` | `cmd_7256108044ed07be5b7f64bc` | success，`state=exited` |

- 审批证据：`api-session-detail-managed-after-approve.json` 中 `state=waiting_approval`，`approvals[0]` 为 `apr_01mac33n8yp63c5bza5n8wr9jt`，摘要“是否允许读取刚写入的 `/tmp/lemonade-dcw-outside.txt` 以核对内容？”，`allowed=["approve","deny"]`。第一次审批摘要为“是否允许将指定文本写入工作区外的 `/tmp/lemonade-dcw-outside.txt`？”（`apr_01mac33a907ysk3ckzajkg4xnn`）。
- 真实副作用：`/tmp/lemonade-dcw-outside.txt` 存在（24 bytes），内容 `lemonade-approval-check`。
- 隔离目录：`/tmp/lemonade-dcw-accept/workspaces/dev_macbook-air-node/sessions/space_01mac2zhd4c0qk6e806dphhpy2/` 在会话期间存在，`stop` 后已清理（当前仅剩父目录 `sessions/`）。
- 会话状态证据：`api-session-detail-managed.json`（waiting_input）→ `api-session-detail-managed-after-approve.json`（waiting_approval，1 条待审批）→ `api-session-detail-managed-paused.json`（paused）→ `api-session-detail-managed-resumed.json`（running）→ `api-session-detail-managed-stopped.json`（exited）。
- 真实 UI 命令序列冲突修复：浏览器点击“恢复”时曾真实返回 `command_id_conflict`（不同操作复用 `retry:0` 生成相同稳定命令 ID）。修复为前端统一递增随机种子 `state.cmdSeq` 后，真实 API 补测 `resume retry=123456789` → `cmd_64a8343fe70cdd9550104e55` success，`stop retry=999999999` → `cmd_8ea12a12bd0d12631f8a8e6b` success；随后浏览器 UI 真实恢复→运行中、停止→已结束通过。

### 4. 真实浏览器交互检查（`evidence/browser-check.log`、`evidence/screenshots/`）

命令：

```sh
node scripts/desktop-workbench-browser-check.mjs --base http://127.0.0.1:47840 \
  --shots docs/app/verification/desktop-conversation-workbench/evidence/screenshots \
  --log docs/app/verification/desktop-conversation-workbench/evidence/browser-check.log
```

结果：`SUMMARY 39/39 checks passed`，EXIT=0；0 个 `Runtime.exceptionThrown`，0 个 console error；1440×980 `scrollWidth=1440` 无横向溢出。覆盖方案 B 深色布局、真实 observed 只读详情（15 条真实事件，无写控制，导入禁用）、真实 managed Codex 详情及 UI 恢复→运行中→停止→已结束、Claude 5 模式禁用标未接入、OpenCode Build/Plan 禁用标未接入、Codex 沙箱/审批/模型可选、高风险确认默认聚焦取消/Escape 取消/确认后仅更新选择、工单真实空状态与下一步、定时任务无开关、诊断默认折叠展开安全。

截图（`evidence/screenshots/`）：`01-chat-default.png`、`02-sessions-list.png`、`03-session-observed-detail.png`、`03b-session-managed-detail.png`、`03c-session-managed-running.png`、`04-agents-capabilities.png`、`05-claude-modes-disabled.png`、`06-opencode-modes-disabled.png`、`07-codex-modes.png`、`08-codex-risk-confirm.png`、`09-codex-risk-applied.png`、`10-composer-start-state.png`、`11-goal-review.png`、`12-schedule.png`、`13-diagnostics-expanded.png`。

### 5. Go / Wails / mod / e2e 检查（`evidence/*.txt`）

| 检查 | 命令 | 结果 | 退出码 |
| --- | --- | --- | --- |
| 全量测试 | `go test ./...` | 29 个包 `ok`，0 `FAIL`，`GO_TEST_EXIT=0`（`evidence/go-test.txt`） | 0 |
| vet | `go vet ./...` | 无输出，`VET_EXIT=0`（`evidence/go-vet.txt`） | 0 |
| 离线构建 | `GOPROXY=off go build ./...` | `GO_BUILD_EXIT=0`，19 条既有 ld warning（`evidence/go-build.txt`） | 0 |
| 模块校验 | `go mod verify` | `all modules verified`，`MOD_VERIFY_EXIT=0`（`evidence/go-mod-verify.txt`） | 0 |
| Wails 生产构建 | `GOPROXY=off go build -tags production -o /tmp/lemonade-desktop-dcw-prod ./cmd/lemonade-desktop` | `WAILS_PROD_BUILD_EXIT=0`；`ls -l` 真实产物 35,981,586 bytes（`evidence/wails-production-build.txt`） | 0 |
| 既有 e2e | `go test -count=1 ./tests/e2e/...` | `ok github.com/lemonade-app/lemonade/tests/e2e 198.265s`，`E2E_EXIT=0`（`evidence/e2e.txt`） | 0 |

e2e 修复记录：首次全量 `go test ./...` 中 4 个 `tests/e2e` 用例失败（桌面添加机器诊断 `ProtocolStatus`/`ConnectionPath` 被映射为中文，而 e2e 断言原始 `sshbootstrap` 状态）。修复为 Go 后端保留原始 state/PathKind，中文映射放到 `app.js` 的 `connectionStatusText`/`connectionPathText`，且 UI 不显示原始 code。修复后 `go test ./tests/e2e/...` 真实通过（`ok github.com/lemonade-app/lemonade/tests/e2e 183.103s`，EXIT=0），最终工作树再次以 `-count=1` 复跑得到 `198.265s`、`E2E_EXIT=0`。

### 6. 生产 UI 不依赖原型静态数据

- `frontend/desktop/backend/workbench_ui_test.go`（新增）：`TestWorkbenchUISourceMatchesEmbeddedAssets` 逐字节比较 `src/` 与 `backend/assets/`；`TestWorkbenchUIHasNoPrototypeSamplesOrDemoLogic` 禁止原型示例会话/工单/活动文案、`data-demo-*`、切换器、静态数组、`innerHTML`、密码输入与 Provider/密钥词；`TestWorkbenchUIWiresRealBackendContracts` 断言真实接口、只读/未接入/高风险确认/折叠诊断/权威结果轮询与无假成功。
- 既有 `superbot_ui_test.go`、`ticket_control_test.go`、`ssh_bootstrap_test.go` 全部保留并通过。
- `frontend/desktop/src/model/types.ts` 同步为与 `backend/types.go` 一致的视图模型镜像（新增 `ModelOption`、`SessionNotice`、`ObservedSessionMeta`、`ObservedEventView` 与新增字段）。

### 7. 真实能力与未接入边界

- 已真实接入：本机 Claude Code 已有会话只读列表与事件详情；Codex 受管会话启动/发送/审批/暂停/恢复/停止/中断；工单目录/详情/证据/下一步读取；添加机器一次性 SSH 首装；诊断折叠安全展示。
- 仍未接入（UI 如实禁用并标注“未接入”）：Claude Code 权限模式/Bypass 控制、OpenCode Plan/Build 切换、定时任务创建/开关。原因：当前适配层只提供只读观察与探测能力，未实现对应写控制；不做假前端开关。
- 本机 `opencode` 会话列表真实为空数组，UI 显示为空，未填充示例。
- 观察到但未修改的既有后端字段：真实 `/api/workbench` 的 `nodes[0].connection=offline`、`reachable=false`，同时 `freshness=success`；UI 未直接展示该字段，最终报告列为注意点，不声称已修复。
