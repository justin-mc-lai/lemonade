#!/bin/sh
# Reproducible real local acceptance for desktop-conversation-workbench.
# Starts the real desktop binary in -web mode with a zero-account local Space,
# embedded control plane and node daemon connected to local claude/opencode/codex,
# then collects real API evidence into the evidence directory.
set -eu

ROOT="$(cd "$(dirname "$0")/.." && pwd)"
cd "$ROOT"

EV="${EV:-docs/app/verification/desktop-conversation-workbench/evidence}"
BASE="${BASE:-http://127.0.0.1:47840}"
HOME_DIR="${LEMONADE_DESKTOP_HOME:-/tmp/lemonade-dcw-accept}"
BIN="${LEMONADE_DESKTOP_BIN:-/tmp/lemonade-desktop-dcw}"
PID_FILE="/tmp/lemonade-desktop-dcw.pid"

mkdir -p "$EV/screenshots"

echo "== 1. real local CLI baseline =="
{
  echo '$ claude --version'; claude --version; echo "EXIT=$?"
  echo '$ claude agents --json --all'; claude agents --json --all; echo "EXIT=$?"
  echo '$ opencode --version'; opencode --version; echo "EXIT=$?"
  echo '$ opencode --standalone session list --format json --max-count 100'; opencode --standalone session list --format json --max-count 100; echo "EXIT=$?"
  echo '$ codex --version'; codex --version; echo "EXIT=$?"
  echo '$ codex login status'; codex login status; echo "EXIT=$?"
} > "$EV/cli-baseline.txt" 2>&1 || true

echo "== 2. build and start real local Space + node daemon =="
if [ -f "$PID_FILE" ]; then kill "$(cat "$PID_FILE" 2>/dev/null)" 2>/dev/null || true; sleep 0.5; fi
rm -rf "$HOME_DIR"
mkdir -p "$HOME_DIR"
export LEMONADE_DESKTOP_HOME="$HOME_DIR"
export LEMONADE_DESKTOP_ADDR="127.0.0.1:47840"
export LEMONADE_DESKTOP_CODEX_BIN="$(command -v codex)"
export LEMONADE_DESKTOP_CLAUDE_BIN="$(command -v claude)"
export LEMONADE_DESKTOP_OPENCODE_BIN="$(command -v opencode)"
GOPROXY=off go build -o "$BIN" ./cmd/lemonade-desktop
: > "$EV/desktop-web.log"
nohup "$BIN" -web >> "$EV/desktop-web.log" 2>&1 &
echo $! > "$PID_FILE"
trap 'kill "$(cat "$PID_FILE" 2>/dev/null)" 2>/dev/null || true' EXIT
for _ in $(seq 1 120); do
  code="$(curl -s -o /dev/null -w '%{http_code}' "$BASE/api/dictionary" || true)"
  [ "$code" = "200" ] && break
  sleep 0.5
done
[ "$(curl -s -o /dev/null -w '%{http_code}' "$BASE/api/dictionary" || true)" = "200" ] || { echo "desktop backend did not become ready"; cat "$EV/desktop-web.log"; exit 1; }

echo "== 3. collect real API evidence =="
curl -fsS "$BASE/api/dictionary" > "$EV/api-dictionary.json"
curl -fsS "$BASE/api/workbench" > "$EV/api-workbench.json"
curl -fsS "$BASE/api/goal-review" > "$EV/api-goal-review.json"

python3 - "$BASE" "$EV" <<'PY'
import json, sys, urllib.request, urllib.error
base, ev = sys.argv[1], sys.argv[2]
w = json.load(open(ev + '/api-workbench.json'))
observed = []
for n in w.get('nodes', []):
    for s in n.get('sessions', []):
        if s.get('is_observed') and s.get('adapter') == 'claude':
            observed.append(s)
observed.sort(key=lambda s: s.get('updated_at', ''), reverse=True)
for i, s in enumerate(observed[:5], 1):
    dk = s['detail_key']
    with urllib.request.urlopen(base + '/api/session-detail?session_id=' + dk) as r:
        open(f'{ev}/api-session-detail-{i}.json', 'wb').write(r.read())
sample = [{k: s.get(k) for k in ('detail_key', 'adapter', 'title', 'updated_at', 'event_count', 'is_observed', 'read_only', 'restore_supported')} for s in observed[:10]]
open(ev + '/api-observed-sessions-sample.json', 'w').write(json.dumps(sample, ensure_ascii=False, indent=2))
PY

echo "== 4. real Codex managed path =="
curl -sS -X POST "$BASE/api/commands" -H 'content-type: application/json' \
  -d '{"kind":"start_session","adapter":"codex","sandbox":"workspace-write","approval_policy":"on-request"}' \
  -o "$EV/codex-start-request.json"
CID="$(python3 -c "import json;print(json.load(open('$EV/codex-start-request.json')).get('command_id',''))")"
if [ -n "$CID" ]; then
  for _ in $(seq 1 40); do
    curl -sS "$BASE/api/command-result?command_id=$CID" -o "$EV/codex-start-result.json"
    st="$(python3 -c "import json;print(json.load(open('$EV/codex-start-result.json')).get('state',''))")"
    [ "$st" = "success" ] || [ "$st" = "failure" ] && break
    sleep 0.5
  done
fi
echo "codex start result: $(cat "$EV/codex-start-result.json" 2>/dev/null || echo missing)"
echo "If start failed with agent_not_logged_in, record the real blocker; do not mock a pass."

echo "== done =="
