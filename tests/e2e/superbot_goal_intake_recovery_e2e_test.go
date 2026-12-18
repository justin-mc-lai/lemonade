package e2e

import (
	"database/sql"
	"encoding/json"
	"path/filepath"
	"testing"
	"time"

	"github.com/lemonade-app/lemonade/internal/domain"
	"github.com/lemonade-app/lemonade/internal/superbot"
)

func sbOpenWritable(t *testing.T, dbPath string) *sql.DB {
	t.Helper()
	db, err := sql.Open("sqlite", "file:"+dbPath+"?_pragma=busy_timeout(5000)")
	if err != nil {
		t.Fatal(err)
	}
	return db
}

func TestSuperBotGoalIntakeRestartInterruptedRecoveryE2E(t *testing.T) {
	h := startSBHarness(t)
	h.setDraftJSON(sbDraftTemplate(h.nodeID))
	goalID := h.submitGoalJSON(`{"goal":"重启恢复目标"}`)
	h.waitDraftReady(goalID)
	h.mustPostOK("/api/superbot/goals/confirm", `{}`)
	active := h.waitActive(goalID)
	oldSession, oldAttempt := active.Goal.SessionID, active.Goal.AttemptID
	oldGen := active.Generation
	if oldSession == "" || oldAttempt == "" || oldGen < 1 {
		t.Fatalf("active goal incomplete=%+v", active)
	}
	ticketCount := queryInt(t, h.ctrlDB, `SELECT COUNT(*) FROM delivery_tickets`)
	attemptCount := queryInt(t, h.ctrlDB, `SELECT COUNT(*) FROM delivery_attempts`)
	startID := superbot.AttemptCommandID(goalID, oldAttempt, oldGen, "start")
	h.stop()

	w := sbOpenWritable(t, filepath.Join(h.home, "control", "control.db"))
	var body string
	var version int64
	if err := w.QueryRow(`SELECT body_json, version FROM superbot_goals WHERE goal_id=?`, goalID).Scan(&body, &version); err != nil {
		t.Fatal(err)
	}
	var rec map[string]any
	if err := json.Unmarshal([]byte(body), &rec); err != nil {
		t.Fatal(err)
	}
	goal, ok := rec["goal"].(map[string]any)
	if !ok {
		t.Fatalf("goal body shape unexpected")
	}
	goal["state"] = superbot.GoalStateStarting
	goal["reason_code"] = ""
	goal["session_id"] = ""
	goal["version"] = float64(version + 1)
	rec["processed_prompt_id"] = ""
	newBody, err := json.Marshal(rec)
	if err != nil {
		t.Fatal(err)
	}
	now := time.Now().UnixMilli()
	if _, err := w.Exec(`UPDATE superbot_goals SET state=?, body_json=?, version=?, updated_at=? WHERE goal_id=?`,
		superbot.GoalStateStarting, string(newBody), version+1, now, goalID); err != nil {
		t.Fatal(err)
	}
	var attemptBody string
	if err := w.QueryRow(`SELECT body_json FROM delivery_attempts WHERE attempt_id=?`, oldAttempt).Scan(&attemptBody); err != nil {
		t.Fatal(err)
	}
	var attempt map[string]any
	if err := json.Unmarshal([]byte(attemptBody), &attempt); err != nil {
		t.Fatal(err)
	}
	attempt["state"] = "queued"
	delete(attempt, "primary_session_id")
	attemptRaw, err := json.Marshal(attempt)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := w.Exec(`UPDATE delivery_attempts SET state=?, body_json=?, updated_at=? WHERE attempt_id=?`,
		"queued", string(attemptRaw), now, oldAttempt); err != nil {
		t.Fatal(err)
	}
	_ = w.Close()

	h.start()
	h.waitReady()
	h.loadClients()
	recovered := h.waitActive(goalID)
	if recovered.Goal.SessionID != oldSession || recovered.Goal.AttemptID != oldAttempt || recovered.Generation != oldGen {
		t.Fatalf("restart recovery changed session/attempt/gen: got session=%s attempt=%s gen=%d want %s/%s/%d",
			recovered.Goal.SessionID, recovered.Goal.AttemptID, recovered.Generation, oldSession, oldAttempt, oldGen)
	}
	if got := queryInt(t, h.ctrlDB, `SELECT COUNT(*) FROM superbot_messages WHERE goal_id=? AND reminder_kind='goal_paused' AND reason_code=?`, goalID, domain.CodeSuperBotInterrupted); got != 1 {
		t.Fatalf("goal_paused superbot_interrupted reminders=%d want 1", got)
	}
	if got := queryInt(t, h.ctrlDB, `SELECT COUNT(*) FROM delivery_tickets`); got != ticketCount {
		t.Fatalf("restart recovery tickets=%d want %d", got, ticketCount)
	}
	if got := queryInt(t, h.ctrlDB, `SELECT COUNT(*) FROM delivery_attempts`); got != attemptCount {
		t.Fatalf("restart recovery attempts=%d want %d", got, attemptCount)
	}
	for _, kind := range []string{"resolve", "start", "lease", "prompt"} {
		if got := queryInt(t, h.ctrlDB, `SELECT COUNT(*) FROM superbot_actions WHERE goal_id=? AND kind=?`, goalID, kind); got != 1 {
			t.Fatalf("restart recovery duplicated %s action count=%d want 1", kind, got)
		}
	}
	if got := queryInt(t, h.ctrlDB, `SELECT COUNT(*) FROM superbot_actions WHERE goal_id=? AND kind IN ('stop','release','cleanup')`, goalID); got != 0 {
		t.Fatalf("restart recovery unexpected cleanup action count=%d want 0", got)
	}
	if got := queryInt(t, h.ctrlDB, `SELECT COUNT(*) FROM superbot_actions WHERE action_id=? AND state='completed'`, startID); got != 1 {
		t.Fatalf("restart recovery start action state count=%d want 1", got)
	}
	if got := queryInt(t, h.nodeDB, `SELECT COUNT(*) FROM session_incarnations WHERE session_id=? AND state NOT IN ('exited','failed')`, oldSession); got != 1 {
		t.Fatalf("restart recovery live session incarnations=%d want 1", got)
	}
	if got := queryInt(t, h.nodeDB, `SELECT COUNT(*) FROM session_incarnations WHERE session_id=?`, oldSession); got != 1 {
		t.Fatalf("restart recovery session incarnations=%d want 1", got)
	}
}
