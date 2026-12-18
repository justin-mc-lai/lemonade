package e2e

import (
	"bytes"
	"database/sql"
	"encoding/json"
	"io"
	"net/http"
	"os"
	"os/exec"
	"os/user"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func sbSanitizeID(s string) string {
	out := make([]byte, 0, len(s))
	for i := 0; i < len(s); i++ {
		c := s[i]
		if (c >= 'a' && c <= 'z') || (c >= 'A' && c <= 'Z') || (c >= '0' && c <= '9') || c == '_' || c == '-' {
			out = append(out, c)
		}
	}
	if len(out) == 0 {
		return "local"
	}
	return string(out)
}

func sbDesktopNodeID() string {
	dev := "dev_local"
	if h, err := os.Hostname(); err == nil && h != "" {
		dev = "dev_" + sbSanitizeID(h)
	} else if u, err := user.Current(); err == nil && u.Username != "" {
		dev = "dev_" + sbSanitizeID(u.Username)
	}
	return dev + "-node"
}

func sbGit(t *testing.T, dir string, args ...string) string {
	t.Helper()
	cmd := exec.Command("git", append([]string{"-C", dir}, args...)...)
	out, err := cmd.CombinedOutput()
	if err != nil {
		t.Fatalf("git %v: %v\n%s", args, err, out)
	}
	return strings.TrimSpace(string(out))
}

func sbInitRepo(t *testing.T, dir string) string {
	t.Helper()
	if err := os.MkdirAll(dir, 0o700); err != nil {
		t.Fatal(err)
	}
	sbGit(t, dir, "init", "-q")
	sbGit(t, dir, "config", "user.email", "superbot-e2e@example.invalid")
	sbGit(t, dir, "config", "user.name", "SuperBot E2E")
	if err := os.WriteFile(filepath.Join(dir, "README.md"), []byte("superbot e2e\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	sbGit(t, dir, "add", ".")
	sbGit(t, dir, "commit", "-q", "-m", "init")
	return sbGit(t, dir, "rev-parse", "HEAD")
}

func sbHTTP(t *testing.T, method, url, body string) (int, []byte) {
	t.Helper()
	var rdr io.Reader
	if body != "" {
		rdr = strings.NewReader(body)
	}
	req, err := http.NewRequest(method, url, rdr)
	if err != nil {
		t.Fatal(err)
	}
	if body != "" {
		req.Header.Set("Content-Type", "application/json")
	}
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatalf("%s %s: %v", method, url, err)
	}
	defer resp.Body.Close()
	raw, _ := io.ReadAll(resp.Body)
	return resp.StatusCode, raw
}

type sbDesktopView struct {
	Empty       bool   `json:"empty"`
	StateLabel  string `json:"state_label"`
	StateStatus string `json:"state_status"`
	NextAction  *struct {
		Kind  string `json:"kind"`
		Label string `json:"label"`
	} `json:"next_action"`
	Draft *struct {
		Title string `json:"title"`
	} `json:"draft"`
	ClarificationQuestion string `json:"clarification_question"`
	Reminders             []struct {
		Kind   string `json:"reminder_kind"`
		Label  string `json:"reminder_label"`
		Status string `json:"status"`
		Seq    int64  `json:"seq"`
	} `json:"reminders"`
}

func sbWaitDesktopView(t *testing.T, url string, cond func(sbDesktopView) bool) sbDesktopView {
	t.Helper()
	deadline := time.Now().Add(20 * time.Second)
	var last sbDesktopView
	for time.Now().Before(deadline) {
		code, raw := sbHTTP(t, http.MethodGet, url+"/api/superbot", "")
		if code == http.StatusOK {
			var v sbDesktopView
			if err := json.Unmarshal(raw, &v); err == nil {
				last = v
				if cond(v) {
					return v
				}
			}
		}
		time.Sleep(100 * time.Millisecond)
	}
	t.Fatalf("timeout waiting desktop SuperBot view, last=%+v", last)
	return last
}

func withoutDictionary(raw string) string {
	var m map[string]json.RawMessage
	if err := json.Unmarshal([]byte(raw), &m); err != nil {
		return raw
	}
	delete(m, "dictionary")
	out, err := json.Marshal(m)
	if err != nil {
		return raw
	}
	return string(out)
}

func leakedKey(raw string) bool {
	for _, k := range []string{
		`"goal_id"`, `"ticket_id"`, `"attempt_id"`, `"session_id"`, `"command_id"`, `"node_id"`,
		`"draft_digest"`, `"event_id"`, `"emission_key"`, `"evidence_ref"`, `"workspace_resolution_ref"`,
		`"lease_refs"`, `"primary_session_id"`,
	} {
		if strings.Contains(raw, k) {
			return true
		}
	}
	return false
}

func TestSuperBotGoalIntakeDesktopFlowEndToEnd(t *testing.T) {
	tmp := shortDir(t)
	home := filepath.Join(tmp, "desktop-home")
	wsRoot := filepath.Join(tmp, "workspaces")
	repoPath := filepath.Join(wsRoot, "sources", "repo1")
	baseSHA := sbInitRepo(t, repoPath)
	wsRootReal, err := filepath.EvalSymlinks(wsRoot)
	if err != nil {
		t.Fatal(err)
	}
	repoPathReal, err := filepath.EvalSymlinks(repoPath)
	if err != nil {
		t.Fatal(err)
	}

	fakeCodex := filepath.Join(tmp, "fake-codex")
	data, err := os.ReadFile(filepath.Join(binDir, "fake-codex"))
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(fakeCodex, data, 0o700); err != nil {
		t.Fatal(err)
	}
	cwdLog := filepath.Join(tmp, "cwd.log")
	stateFile := filepath.Join(tmp, "codex-state.json")
	logFile := filepath.Join(tmp, "codex-log.jsonl")
	nodeID := sbDesktopNodeID()
	const secretSentinel = "SB_E2E_SECRET_SENTINEL_9c4a"
	draftJSON, _ := json.Marshal(map[string]any{
		"title": "实现登录修复",
		"structured_goal": map[string]any{
			"summary": "修复登录失败", "constraints": []string{"仅使用本地 Agent"}, "deliverables": []string{"修复结果"},
		},
		"acceptance_criteria": []map[string]any{{"text": "测试通过", "verified_by": "go test"}},
		"milestones":          []map[string]any{{"text": "完成实现"}, {"text": "验证结果"}},
		"workspace_spec": map[string]any{"roots": []map[string]any{{
			"repo_id": "repo1", "path_prefix": "app", "base_ref": "HEAD", "role": "primary", "purpose": "主仓库",
		}}},
		"allowed_nodes":   []string{nodeID},
		"autonomy_level":  "confirm_execute",
		"stop_conditions": []string{"用户要求停止"},
	})
	addr := freeDesktopAddr(t)
	url := "http://" + addr
	cmd := exec.Command(filepath.Join(binDir, "lemonade-desktop"))
	logBuf := &syncBuffer{}
	cmd.Stdout = logBuf
	cmd.Stderr = logBuf
	cmd.Env = append(os.Environ(),
		"LEMONADE_DESKTOP_HOME="+home,
		"LEMONADE_DESKTOP_ADDR="+addr,
		"LEMONADE_DESKTOP_WORKSPACE_ROOT="+wsRootReal,
		"LEMONADE_DESKTOP_GIT_BIN=git",
		"LEMONADE_DESKTOP_CODEX_BIN="+fakeCodex,
		"LEMONADE_DESKTOP_CLAUDE_BIN="+filepath.Join(tmp, "missing-claude"),
		"LEMONADE_DESKTOP_OPENCODE_BIN="+filepath.Join(tmp, "missing-opencode"),
		"LEMONADE_DESKTOP_REPO_SOURCES=repo1="+repoPathReal,
		"FAKE_CODEX_STATE_FILE="+stateFile,
		"FAKE_CODEX_LOG_FILE="+logFile,
		"FAKE_CODEX_CWD_LOG="+cwdLog,
		"FAKE_CODEX_DRAFT_JSON="+string(draftJSON),
		"FAKE_CODEX_TURN_BEHAVIOR=complete",
		"FAKE_CODEX_SECRET="+secretSentinel,
	)
	if err := cmd.Start(); err != nil {
		t.Fatal(err)
	}
	done := make(chan error, 1)
	go func() { done <- cmd.Wait() }()
	t.Cleanup(func() {
		if cmd.Process != nil {
			_ = cmd.Process.Kill()
		}
		select {
		case <-done:
		default:
		}
	})
	// Wait for desktop HTTP ready.
	deadline := time.Now().Add(20 * time.Second)
	ready := false
	for time.Now().Before(deadline) {
		select {
		case err := <-done:
			t.Fatalf("desktop exited before ready: %v\n%s", err, logBuf.String())
		default:
		}
		if resp, err := http.Get(url + "/api/superbot"); err == nil {
			_, _ = io.Copy(io.Discard, resp.Body)
			resp.Body.Close()
			if resp.StatusCode == http.StatusOK {
				ready = true
				break
			}
		}
		select {
		case err := <-done:
			t.Fatalf("desktop exited before ready: %v\n%s", err, logBuf.String())
		default:
		}
		time.Sleep(100 * time.Millisecond)
	}
	if !ready {
		t.Fatalf("desktop not ready\n%s", logBuf.String())
	}

	// Step 1: say the goal.
	code, raw := sbHTTP(t, http.MethodPost, url+"/api/superbot/goals", `{"goal":"修复登录失败"}`)
	if code != http.StatusOK {
		t.Fatalf("submit status=%d body=%s", code, raw)
	}
	submitRaw := withoutDictionary(string(raw))
	if leakedKey(submitRaw) {
		t.Fatalf("submit response leaked internal key: %s", raw)
	}
	v := sbWaitDesktopView(t, url, func(v sbDesktopView) bool {
		return !v.Empty && v.StateLabel == "等待确认草案" && v.Draft != nil && v.Draft.Title == "实现登录修复" &&
			v.NextAction != nil && v.NextAction.Kind == "confirm_draft"
	})
	if v.StateStatus != "pending" || len(v.Reminders) == 0 || v.Reminders[0].Kind != "draft_ready" {
		t.Fatalf("draft view=%+v", v)
	}

	// Draft sandbox must live under workspace root, not daemon cwd, and empty dir is removed after stop.
	cwdRaw, err := os.ReadFile(cwdLog)
	if err != nil {
		t.Fatalf("read cwd log: %v", err)
	}
	var draftDir string
	for _, line := range strings.Split(string(cwdRaw), "\n") {
		if strings.TrimSpace(line) != "" {
			draftDir = strings.TrimSpace(line)
			break
		}
	}
	if !strings.HasPrefix(draftDir, filepath.Join(wsRootReal, "drafts")+string(filepath.Separator)) {
		t.Fatalf("draft cwd=%q not under workspace drafts", draftDir)
	}
	if _, err := os.Stat(draftDir); !os.IsNotExist(err) {
		t.Fatalf("empty draft sandbox should be removed after stop, stat err=%v", err)
	}

	// Step 2: confirm the draft.
	code, raw = sbHTTP(t, http.MethodPost, url+"/api/superbot/goals/confirm", `{}`)
	if code != http.StatusOK {
		t.Fatalf("confirm status=%d body=%s", code, raw)
	}
	confirmRaw := withoutDictionary(string(raw))
	if leakedKey(confirmRaw) {
		t.Fatalf("confirm response leaked internal key: %s", raw)
	}
	deadline2 := time.Now().Add(20 * time.Second)
	active := false
	for time.Now().Before(deadline2) {
		code, raw = sbHTTP(t, http.MethodGet, url+"/api/superbot", "")
		if code == http.StatusOK {
			var vv sbDesktopView
			if json.Unmarshal(raw, &vv) == nil {
				v = vv
				if !vv.Empty && vv.StateLabel == "进行中" && vv.StateStatus == "active" {
					active = true
					break
				}
				if vv.StateStatus == "paused" {
					t.Logf("paused view=%s", raw)
					time.Sleep(200 * time.Millisecond)
					break
				}
			}
		}
		time.Sleep(100 * time.Millisecond)
	}
	if !active {
		t.Fatalf("timeout waiting active, view=%+v\nlogs=%s", v, logBuf.String())
	}
	kinds := map[string]bool{}
	for _, r := range v.Reminders {
		kinds[r.Kind] = true
	}
	if !kinds["ticket_created"] || !kinds["session_started"] {
		t.Fatalf("missing progress reminders: %+v", v.Reminders)
	}

	// Inspect real control and node databases.
	ctrlDB, err := sql.Open("sqlite", "file:"+filepath.Join(home, "control", "control.db")+"?mode=ro&_pragma=busy_timeout(5000)")
	if err != nil {
		t.Fatal(err)
	}
	defer ctrlDB.Close()
	ticketRows, err := ctrlDB.Query(`SELECT ticket_id, body_json FROM delivery_tickets WHERE state='in_progress'`)
	if err != nil {
		t.Fatal(err)
	}
	var ticketID, rawGoal string
	ticketCount := 0
	for ticketRows.Next() {
		var id, body string
		if err := ticketRows.Scan(&id, &body); err != nil {
			t.Fatal(err)
		}
		if strings.Contains(body, `"creator":"superbot"`) {
			ticketCount++
			ticketID, rawGoal = id, body
		}
	}
	ticketRows.Close()
	if ticketCount != 1 || ticketID == "" {
		t.Fatalf("superbot tickets=%d id=%q", ticketCount, ticketID)
	}
	if !strings.Contains(rawGoal, "修复登录失败") || !strings.Contains(rawGoal, `"raw_goal":"修复登录失败"`) {
		t.Fatalf("ticket body missing raw goal: %s", rawGoal)
	}
	attemptRows, err := ctrlDB.Query(`SELECT body_json FROM delivery_attempts WHERE state='running'`)
	if err != nil {
		t.Fatal(err)
	}
	var attemptBodies []string
	for attemptRows.Next() {
		var body string
		if err := attemptRows.Scan(&body); err != nil {
			t.Fatal(err)
		}
		attemptBodies = append(attemptBodies, body)
	}
	attemptRows.Close()
	if len(attemptBodies) != 1 {
		t.Fatalf("running attempts=%d", len(attemptBodies))
	}
	attemptBody := attemptBodies[0]
	if !strings.Contains(attemptBody, `"primary_session_id":"ses_`) || !strings.Contains(attemptBody, `"workspace_resolution_ref":"`) || !strings.Contains(attemptBody, `"lease_refs":["les_`) {
		t.Fatalf("attempt missing refs: %s", attemptBody)
	}
	var goalBody string
	if err := ctrlDB.QueryRow(`SELECT body_json FROM superbot_goals`).Scan(&goalBody); err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(goalBody, `"state":"active"`) || !strings.Contains(goalBody, `"selected_model_label":"fake-codex-model"`) {
		t.Fatalf("goal body=%s", goalBody)
	}
	if n := queryInt(t, ctrlDB, `SELECT COUNT(*) FROM superbot_actions WHERE command_type='session.stop' AND kind='draft_stop' AND state='completed'`); n < 1 {
		t.Fatalf("draft stop action missing/completed n=%d", n)
	}
	if n := queryInt(t, ctrlDB, `SELECT COUNT(*) FROM superbot_messages WHERE reminder_kind='ticket_created'`); n != 1 {
		t.Fatalf("ticket_created messages=%d", n)
	}
	seq := queryInt(t, ctrlDB, `SELECT COUNT(*) FROM superbot_messages`)
	if seq != 3 {
		t.Fatalf("expected draft_ready,ticket_created,session_started messages, got %d", seq)
	}
	goalIDForAudit := queryString(t, ctrlDB, `SELECT goal_id FROM superbot_goals`)
	rows, err := ctrlDB.Query(`SELECT actor_kind, actor_id, action FROM audit_log WHERE action LIKE 'superbot.%'`)
	if err != nil {
		t.Fatal(err)
	}
	autoCount, userCount := 0, 0
	for rows.Next() {
		var kind, id, action string
		if err := rows.Scan(&kind, &id, &action); err != nil {
			t.Fatal(err)
		}
		switch kind {
		case "superbot":
			autoCount++
			if id != goalIDForAudit {
				t.Fatalf("superbot auto audit action=%s actor_id=%q want %q", action, id, goalIDForAudit)
			}
		case "device":
			userCount++
		default:
			t.Fatalf("unexpected superbot audit actor_kind=%s action=%s", kind, action)
		}
	}
	rows.Close()
	if autoCount == 0 || userCount == 0 {
		t.Fatalf("superbot audit auto=%d user=%d", autoCount, userCount)
	}

	// Node session runs inside a managed worktree, not in workspace root or /tmp.
	nodeDB, err := sql.Open("sqlite", "file:"+filepath.Join(home, "node", "node.db")+"?mode=ro&_pragma=busy_timeout(5000)")
	if err != nil {
		t.Fatal(err)
	}
	defer nodeDB.Close()
	wtPath := queryString(t, nodeDB, `SELECT path FROM worktrees LIMIT 1`)
	if !strings.HasPrefix(wtPath, wsRootReal+string(filepath.Separator)) || wtPath == wsRootReal {
		t.Fatalf("worktree path=%q not under workspace root", wtPath)
	}
	if head := sbGit(t, repoPath, "rev-parse", "HEAD"); head != baseSHA {
		t.Fatalf("source repo changed unexpectedly: %s != %s", head, baseSHA)
	}
	// Second cwd log entry is the attempt session's managed worktree.
	cwdRaw, _ = os.ReadFile(cwdLog)
	var cwds []string
	for _, line := range strings.Split(string(cwdRaw), "\n") {
		if s := strings.TrimSpace(line); s != "" {
			cwds = append(cwds, s)
		}
	}
	if len(cwds) < 2 || !strings.HasPrefix(cwds[len(cwds)-1], filepath.Join(wsRootReal, "worktrees")) {
		t.Fatalf("attempt cwd log=%v", cwds)
	}
	// Confirm response/UI/API do not expose internal IDs or forbidden protocol words.
	_, panelRaw := sbHTTP(t, http.MethodGet, url+"/api/superbot", "")
	panel := withoutDictionary(string(panelRaw))
	for _, forbidden := range []string{`"goal_id"`, `"ticket_id"`, `"attempt_id"`, `"session_id"`, `"command_id"`, `"node_id"`, `"draft_digest"`, "协议", "租约", "worktree"} {
		if strings.Contains(panel, forbidden) {
			t.Errorf("GET /api/superbot leaked %q", forbidden)
		}
	}
	goalID := queryString(t, ctrlDB, `SELECT goal_id FROM superbot_goals`)
	attemptID := queryString(t, ctrlDB, `SELECT attempt_id FROM superbot_actions WHERE kind='start' LIMIT 1`)
	cmdID := queryString(t, ctrlDB, `SELECT command_id FROM superbot_actions WHERE kind='start' LIMIT 1`)
	var activeEnvelope struct {
		Goal struct {
			SessionID string `json:"session_id"`
			AttemptID string `json:"attempt_id"`
		} `json:"goal"`
	}
	if err := json.Unmarshal([]byte(goalBody), &activeEnvelope); err != nil {
		t.Fatal(err)
	}
	oldSessionID := activeEnvelope.Goal.SessionID
	oldAttemptIDForReplace := activeEnvelope.Goal.AttemptID
	panelSessionID := oldSessionID
	if oldSessionID == "" || oldAttemptIDForReplace == "" {
		t.Fatalf("active goal missing session/attempt: %s", goalBody)
	}
	for name, tok := range map[string]string{"goal": goalID, "ticket": ticketID, "attempt": attemptID, "session": panelSessionID, "command": cmdID} {
		if tok == "" {
			t.Errorf("missing %s id for leak check", name)
			continue
		}
		for label, body := range map[string]string{"submit": submitRaw, "confirm": confirmRaw, "panel": panel} {
			if strings.Contains(body, tok) {
				t.Errorf("%s response leaked %s id %q", label, name, tok)
			}
		}
	}
	if !bytes.Contains(panelRaw, []byte("进行中")) {
		t.Fatalf("panel missing active state: %s", panelRaw)
	}
	// Replacement: run a real second session through the desktop endpoint and
	// verify goal/attempt/lease/reminder updates plus safe responses.
	code, replaceRaw := sbHTTP(t, http.MethodPost, url+"/api/superbot/goals/replace", `{}`)
	if code != http.StatusOK {
		t.Fatalf("replace status=%d body=%s", code, replaceRaw)
	}
	replaceSafe := withoutDictionary(string(replaceRaw))
	if leakedKey(replaceSafe) {
		t.Fatalf("replace response leaked internal key: %s", replaceRaw)
	}
	deadline3 := time.Now().Add(20 * time.Second)
	var newSessionID, newAttemptID string
	replaced := false
	for time.Now().Before(deadline3) {
		var body string
		if err := ctrlDB.QueryRow(`SELECT body_json FROM superbot_goals`).Scan(&body); err == nil {
			var ge struct {
				Goal struct {
					SessionID string `json:"session_id"`
					AttemptID string `json:"attempt_id"`
					State     string `json:"state"`
				} `json:"goal"`
			}
			if json.Unmarshal([]byte(body), &ge) == nil {
				sid, aid, state := ge.Goal.SessionID, ge.Goal.AttemptID, ge.Goal.State
				if sid != "" && sid != oldSessionID && aid != oldAttemptIDForReplace && state == "active" {
					var status, phase string
					if err := ctrlDB.QueryRow(`SELECT status, phase FROM superbot_replacements WHERE goal_id=? AND replace_seq=1`, goalID).Scan(&status, &phase); err == nil && status == "committed" && phase == "committed" {
						newSessionID, newAttemptID = sid, aid
						replaced = true
						break
					}
				}
			}
		}
		time.Sleep(100 * time.Millisecond)
	}
	if !replaced {
		var st, ph, fc string
		_ = ctrlDB.QueryRow(`SELECT status, phase, failure_code FROM superbot_replacements WHERE goal_id=? AND replace_seq=1`, goalID).Scan(&st, &ph, &fc)
		var gb string
		_ = ctrlDB.QueryRow(`SELECT body_json FROM superbot_goals`).Scan(&gb)
		body, _ := json.Marshal(logBuf.String())
		t.Fatalf("replacement did not commit: status=%s phase=%s failure=%s goal=%s logs=%s", st, ph, fc, gb, body)
	}
	if n := queryInt(t, ctrlDB, `SELECT COUNT(*) FROM superbot_messages WHERE reminder_kind='session_replaced'`); n != 1 {
		t.Fatalf("session_replaced messages=%d", n)
	}
	var oldAttemptBody, newAttemptBody string
	if err := ctrlDB.QueryRow(`SELECT body_json FROM delivery_attempts WHERE attempt_id=?`, oldAttemptIDForReplace).Scan(&oldAttemptBody); err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(oldAttemptBody, `"state":"cancelled"`) || !strings.Contains(oldAttemptBody, `"reason":"replaced"`) {
		t.Fatalf("old attempt not cancelled/replaced: %s", oldAttemptBody)
	}
	if err := ctrlDB.QueryRow(`SELECT body_json FROM delivery_attempts WHERE attempt_id=?`, newAttemptID).Scan(&newAttemptBody); err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(newAttemptBody, `"state":"running"`) || !strings.Contains(newAttemptBody, `"primary_session_id":"`+newSessionID+`"`) {
		t.Fatalf("new attempt not running with new session: %s", newAttemptBody)
	}
	if n := queryInt(t, nodeDB, `SELECT COUNT(*) FROM session_incarnations WHERE session_id='`+oldSessionID+`' AND state='exited'`); n < 1 {
		t.Fatalf("old session not exited in node db")
	}
	if n := queryInt(t, nodeDB, `SELECT COUNT(*) FROM session_incarnations WHERE session_id='`+newSessionID+`' AND state='waiting_input'`); n < 1 {
		t.Fatalf("new session not waiting_input in node db")
	}
	if n := queryInt(t, nodeDB, `SELECT COUNT(*) FROM leases WHERE attempt_id='`+oldAttemptIDForReplace+`' AND state='released'`); n < 1 {
		t.Fatalf("old lease not released in node db")
	}
	if n := queryInt(t, nodeDB, `SELECT COUNT(*) FROM worktrees WHERE attempt_id='`+oldAttemptIDForReplace+`' AND cleaned=1`); n < 1 {
		t.Fatalf("old worktree not cleaned in node db")
	}
	if n := queryInt(t, nodeDB, `SELECT COUNT(*) FROM leases WHERE attempt_id='`+newAttemptID+`' AND state='active'`); n < 1 {
		t.Fatalf("new lease not active in node db")
	}
	code, panelRaw2 := sbHTTP(t, http.MethodGet, url+"/api/superbot", "")
	if code != http.StatusOK {
		t.Fatalf("panel after replace status=%d", code)
	}
	panelAfter := withoutDictionary(string(panelRaw2))
	if leakedKey(panelAfter) {
		t.Fatalf("panel after replace leaked internal key: %s", panelRaw2)
	}
	if strings.Contains(panelAfter, newSessionID) || strings.Contains(panelAfter, newAttemptID) {
		t.Fatalf("panel after replace leaked new ids")
	}
	if !strings.Contains(panelAfter, "替换") {
		t.Fatalf("panel after replace missing replacement reminder: %s", panelRaw2)
	}
	logs := logBuf.String()
	if strings.Contains(logs, secretSentinel) || strings.Contains(logs, "FAKE_CODEX_SECRET") {
		t.Fatalf("desktop log leaked secret sentinel")
	}
	for label, body := range map[string]string{"submit": submitRaw, "confirm": confirmRaw, "panel": string(panelRaw)} {
		if strings.Contains(body, secretSentinel) {
			t.Fatalf("%s response leaked secret sentinel", label)
		}
	}
	for _, dbPath := range []string{filepath.Join(home, "control", "control.db"), filepath.Join(home, "node", "node.db")} {
		db, err := sql.Open("sqlite", "file:"+dbPath+"?mode=ro&_pragma=busy_timeout(5000)")
		if err != nil {
			t.Fatal(err)
		}
		if err := sbScanDBFor(db, secretSentinel); err != nil {
			db.Close()
			t.Fatalf("secret scan %s: %v", dbPath, err)
		}
		if strings.HasSuffix(dbPath, "control.db") {
			if err := sbScanDBFor(db, "fake-codex-assistant"); err != nil {
				db.Close()
				t.Fatalf("assistant content scan %s: %v", dbPath, err)
			}
		}
		db.Close()
	}
	for label, body := range map[string]string{"submit": submitRaw, "confirm": confirmRaw, "panel": string(panelRaw), "replace": replaceSafe, "panel_after": panelAfter, "logs": logs} {
		if strings.Contains(body, "fake-codex-assistant") {
			t.Fatalf("%s leaked assistant content", label)
		}
		if strings.Contains(body, secretSentinel) {
			t.Fatalf("%s leaked secret sentinel", label)
		}
	}
}

func sbScanDBFor(db *sql.DB, needle string) error {
	rows, err := db.Query(`SELECT name FROM sqlite_master WHERE type='table'`)
	if err != nil {
		return err
	}
	var tables []string
	for rows.Next() {
		var name string
		if err := rows.Scan(&name); err != nil {
			rows.Close()
			return err
		}
		tables = append(tables, name)
	}
	if err := rows.Err(); err != nil {
		rows.Close()
		return err
	}
	rows.Close()
	for _, table := range tables {
		if strings.HasPrefix(table, "sqlite_") {
			continue
		}
		qrows, err := db.Query("SELECT * FROM " + table)
		if err != nil {
			return err
		}
		cols, _ := qrows.Columns()
		vals := make([]any, len(cols))
		ptrs := make([]any, len(cols))
		for i := range vals {
			ptrs[i] = &vals[i]
		}
		for qrows.Next() {
			if err := qrows.Scan(ptrs...); err != nil {
				qrows.Close()
				return err
			}
			for _, v := range vals {
				switch x := v.(type) {
				case string:
					if strings.Contains(x, needle) {
						qrows.Close()
						return &sbScanError{table: table, needle: needle}
					}
				case []byte:
					if strings.Contains(string(x), needle) {
						qrows.Close()
						return &sbScanError{table: table, needle: needle}
					}
				}
			}
		}
		if err := qrows.Err(); err != nil {
			qrows.Close()
			return err
		}
		qrows.Close()
	}
	return nil
}

type sbScanError struct {
	table  string
	needle string
}

func (e *sbScanError) Error() string {
	return "table " + e.table + " contains secret sentinel"
}
