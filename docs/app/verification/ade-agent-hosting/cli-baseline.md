# CLI baseline (official read-only probes)

- collected_at (UTC): 2026-12-22T02:19:28Z
- sanitization: home path -> `<HOME>`, emails -> `<email>`, token-like strings -> `<redacted>`
- script: `scripts/ade-driver-probe.py` (official CLI/protocol handshakes only; no credential files or private storage read)

## Versions

- claude: `2.1.339 (Claude Code)` (rc=0)
- opencode: `opencode v2.4.3` (rc=0)
- codex: `codex-cli 0.178.0` (rc=0)

## Claude

- `claude auth status` rc=0; `loggedIn=true` field present in sanitized output
- `claude agents --json --all` rc=0; sanitized output recorded in cli-baseline.json
- control initialize handshake ok=True duration_ms=249
  - capabilities: ui_surface_v1, mcp_call_result_not_for_model_v1, mcp_call_soft_error_result_v1, mcp_call_check_permissions_v1, voice_call_talk_line_v1, ui_pane_widget_v1, reload_plugins_refuse_if_busy_v1, get_usage_detached_v1, side_question_message_v1, rewind_replaces_restart_v1, draft_activity_no_model_request_v1
  - models returned: 139 (sample: default, opus, fable, sonnet, haiku)
  - current_permission_mode: default
  - commands returned: 250

## OpenCode

- `opencode models` rc=0; lines=146
- ACP initialize+session/list ok=True cwd=<HOME> duration_ms=278
  - sessions_returned=2; next_cursor_present=True; ids=['ses_dc539ecd...', 'ses_df8e8564...']

## Codex

- `codex login status` rc=1 stderr='Not logged in'
- app-server initialize+account/read+model/list ok=True duration_ms=326
  - requiresOpenaiAuth=False; account_present=False; models=20 sample=['group/free', 'group/daily', 'group/strong', 'group/free-max', 'auto/deepseek-v4.1-flash', 'group/free-base', 'group/free-burst', 'group/research']

## Interpretation

- Codex: `codex login status` is non-zero (`Not logged in`) while app-server initialize succeeds, `account/read` reports `requiresOpenaiAuth=false`, and `model/list` returns models; availability MUST be judged by app-server protocol + model/list, not login status.
- Claude: control initialize succeeds and returns models/permission mode/commands; current lemonade manifest remains read-only (`history.discover`, `probe`) until managed bridge verification (P3.2).
- OpenCode: ACP initialize and session/list succeed and return local sessions; current manifest remains read-only (`history.discover`, `probe`) until full ACP control verification (P3.3).
