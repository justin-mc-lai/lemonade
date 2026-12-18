package e2e

import (
	"encoding/json"
	"strings"
	"testing"
	"time"

	"github.com/lemonade-app/lemonade/internal/domain"
	"github.com/lemonade-app/lemonade/internal/superbot"
)

type sbReplacementView struct {
	Status         string
	Phase          string
	FailureCode    string
	FromAttempt    string
	FromSession    string
	NewAttempt     string
	NewNode        string
	NewAgent       string
	NewModel       string
	NewSession     string
	WsRef          string
	LeaseRefs      string
	CheckpointRefs string
	ApprovalID     string
}

func (h *sbHarness) loadReplacement(goalID string, seq int) (sbReplacementView, bool) {
	var r sbReplacementView
	err := h.ctrlDB.QueryRow(`SELECT status, phase, failure_code, from_attempt_id, from_session_id,
		new_attempt_id, new_node_id, new_agent, new_model_label, new_session_id,
		workspace_resolution_ref, new_lease_refs_json, new_checkpoint_refs_json, approval_id
		FROM superbot_replacements WHERE goal_id=? AND replace_seq=?`, goalID, seq).Scan(
		&r.Status, &r.Phase, &r.FailureCode, &r.FromAttempt, &r.FromSession,
		&r.NewAttempt, &r.NewNode, &r.NewAgent, &r.NewModel, &r.NewSession,
		&r.WsRef, &r.LeaseRefs, &r.CheckpointRefs, &r.ApprovalID)
	if err != nil {
		return sbReplacementView{}, false
	}
	return r, true
}

func (h *sbHarness) waitReplacement(goalID string, seq int, cond func(sbReplacementView) bool) sbReplacementView {
	h.t.Helper()
	var last sbReplacementView
	ok := false
	deadline := time.Now().Add(25 * time.Second)
	for time.Now().Before(deadline) {
		if r, found := h.loadReplacement(goalID, seq); found {
			last, ok = r, true
			if cond(r) {
				return r
			}
		}
		time.Sleep(40 * time.Millisecond)
	}
	h.t.Fatalf("timeout waiting replacement %s seq=%d last=%+v found=%v", goalID, seq, last, ok)
	return last
}

func (h *sbHarness) waitNodeQuery(query string, args ...any) int {
	h.t.Helper()
	deadline := time.Now().Add(10 * time.Second)
	for time.Now().Before(deadline) {
		var n int
		if err := h.nodeDB.QueryRow(query, args...).Scan(&n); err == nil && n > 0 {
			return n
		}
		time.Sleep(40 * time.Millisecond)
	}
	h.t.Fatalf("timeout waiting node query %q args=%v", query, args)
	return 0
}

func (h *sbHarness) replacementStartSessionMaybe(goalID string, seq int) string {
	var raw string
	if err := h.ctrlDB.QueryRow(`SELECT result_json FROM superbot_actions WHERE action_id=?`, superbot.ReplaceCommandID(goalID, seq, "start")).Scan(&raw); err != nil {
		return ""
	}
	var res struct {
		SessionID string `json:"session_id"`
	}
	if err := json.Unmarshal([]byte(raw), &res); err != nil {
		return ""
	}
	return res.SessionID
}

func (h *sbHarness) replacementStartSession(goalID string, seq int) string {
	h.t.Helper()
	sid := h.replacementStartSessionMaybe(goalID, seq)
	if sid == "" {
		raw := queryString(h.t, h.ctrlDB, `SELECT result_json FROM superbot_actions WHERE action_id=?`, superbot.ReplaceCommandID(goalID, seq, "start"))
		h.t.Fatalf("replacement start seq=%d missing session result=%q", seq, raw)
	}
	return sid
}

func (h *sbHarness) msgCount(goalID, kind, emissionKey string) int {
	h.t.Helper()
	if emissionKey == "" {
		return queryInt(h.t, h.ctrlDB, `SELECT COUNT(*) FROM superbot_messages WHERE goal_id=? AND reminder_kind=?`, goalID, kind)
	}
	return queryInt(h.t, h.ctrlDB, `SELECT COUNT(*) FROM superbot_messages WHERE goal_id=? AND reminder_kind=? AND emission_key=?`, goalID, kind, emissionKey)
}

func TestSuperBotGoalIntakeReplacementMatrixE2E(t *testing.T) {
	h := startSBHarness(t, func(c *sbHarnessConfig) {
		c.PromptTimeout = 2 * time.Second
		c.PollInterval = 20 * time.Millisecond
	})
	h.setDraftJSON(sbDraftTemplate(h.nodeID))
	goalID := h.submitGoalJSON(`{"goal":"替换矩阵目标"}`)
	h.waitDraftReady(goalID)
	h.mustPostOK("/api/superbot/goals/confirm", `{}`)
	initial := h.waitGoalID(goalID, func(r sbGoalRecordView) bool {
		return r.Goal.State == superbot.GoalStateActive && r.Goal.TicketID != "" && r.Goal.AttemptID != "" &&
			r.Goal.SessionID != "" && r.ProcessedPromptID != ""
	})
	oldSession0 := initial.Goal.SessionID
	oldAttempt0 := initial.Goal.AttemptID
	ticketID := initial.Goal.TicketID

	// Step A: replacement succeeds with a new model and waiting approval yields
	// two reminders in one commit with consecutive seq and distinct event ids.
	h.setModels([]map[string]any{{"id": "model-b", "displayName": "Model B", "isDefault": true}})
	h.setLabel("model-b")
	h.setBehavior("approval")
	code, raw := sbHTTP(t, "GET", h.url+"/api/superbot", "")
	if code != 200 {
		t.Fatalf("panel before replace status=%d body=%s", code, raw)
	}
	h.mustPostOK("/api/superbot/goals/replace", `{}`)
	repl1 := h.waitReplacement(goalID, 1, func(r sbReplacementView) bool {
		return r.Status == superbot.ReplacementStatusCommitted && r.Phase == superbot.PhaseCommitted
	})
	replaced := h.waitGoalID(goalID, func(r sbGoalRecordView) bool {
		return r.Goal.State == superbot.GoalStateActive && r.Goal.ReplaceSeq == 1 &&
			r.Goal.SessionID != oldSession0 && r.Goal.AttemptID != oldAttempt0 && r.Goal.SelectedModelLabel == "model-b"
	})
	if replaced.Goal.SelectedModelDisplayName != "Model B" || replaced.Goal.TicketID != ticketID {
		t.Fatalf("replaced goal=%+v", replaced.Goal)
	}
	if repl1.NewAttempt != replaced.Goal.AttemptID || repl1.NewSession != replaced.Goal.SessionID ||
		repl1.NewModel != "model-b" || repl1.NewAgent != "codex" || repl1.NewNode != h.nodeID ||
		repl1.FromAttempt != oldAttempt0 || repl1.FromSession != oldSession0 ||
		repl1.WsRef == "" || repl1.LeaseRefs == "[]" || repl1.CheckpointRefs == "[]" || repl1.ApprovalID == "" {
		t.Fatalf("replacement row=%+v goal=%+v", repl1, replaced.Goal)
	}
	if replaced.ApprovalID == "" {
		t.Fatalf("goal approval id not persisted")
	}
	// Old session/attempt/lease/worktree are stopped, cancelled, released and cleaned.
	h.waitSessionState(oldSession0, "exited")
	oldAttemptBody := queryString(t, h.ctrlDB, `SELECT body_json FROM delivery_attempts WHERE attempt_id=?`, oldAttempt0)
	if !strings.Contains(oldAttemptBody, `"state":"cancelled"`) || !strings.Contains(oldAttemptBody, `"reason":"replaced"`) {
		t.Fatalf("old attempt not cancelled/replaced: %s", oldAttemptBody)
	}
	newAttemptBody := queryString(t, h.ctrlDB, `SELECT body_json FROM delivery_attempts WHERE attempt_id=?`, replaced.Goal.AttemptID)
	if !strings.Contains(newAttemptBody, `"state":"running"`) || !strings.Contains(newAttemptBody, `"primary_session_id":"`+replaced.Goal.SessionID+`"`) {
		t.Fatalf("new attempt not running: %s", newAttemptBody)
	}
	if n := queryInt(t, h.nodeDB, `SELECT COUNT(*) FROM leases WHERE attempt_id=? AND state='released'`, oldAttempt0); n < 1 {
		t.Fatalf("old lease not released")
	}
	if n := queryInt(t, h.nodeDB, `SELECT COUNT(*) FROM worktrees WHERE attempt_id=? AND cleaned=1`, oldAttempt0); n < 1 {
		t.Fatalf("old worktree not cleaned")
	}
	if n := queryInt(t, h.nodeDB, `SELECT COUNT(*) FROM leases WHERE attempt_id=? AND state='active'`, replaced.Goal.AttemptID); n < 1 {
		t.Fatalf("new lease not active")
	}
	// Replacement checkpoint uses the new session authoritative cursor.
	cpCur := queryString(t, h.nodeDB, `SELECT event_cursor FROM checkpoints WHERE lease_id IN (SELECT lease_id FROM leases WHERE attempt_id=?) ORDER BY created_at DESC, rowid DESC LIMIT 1`, replaced.Goal.AttemptID)
	if !strings.HasPrefix(cpCur, "session:"+replaced.Goal.SessionID+":") {
		t.Fatalf("replacement checkpoint cursor=%q", cpCur)
	}
	if n := queryInt(t, h.ctrlDB, `SELECT COUNT(*) FROM superbot_actions WHERE goal_id=? AND kind='replace_cp_new' AND replace_seq=1 AND state='completed'`, goalID); n < 1 {
		t.Fatalf("replace_cp_new missing")
	}
	// Double reminder in the same commit: session_replaced + approval_required.
	rows, err := h.ctrlDB.Query(`SELECT seq, event_id, reminder_kind, emission_key FROM superbot_messages WHERE goal_id=? AND emission_key IN (?, ?) ORDER BY seq`, goalID, "session_replaced:1", "approval_required:"+superbot.ReplaceCommandID(goalID, 1, "prompt"))
	if err != nil {
		t.Fatal(err)
	}
	var dseqs []int64
	var eventIDs []string
	var kinds []string
	for rows.Next() {
		var seq int64
		var eid, kind, key string
		if err := rows.Scan(&seq, &eid, &kind, &key); err != nil {
			t.Fatal(err)
		}
		dseqs = append(dseqs, seq)
		eventIDs = append(eventIDs, eid)
		kinds = append(kinds, kind)
	}
	rows.Close()
	if len(dseqs) != 2 || dseqs[1] != dseqs[0]+1 || eventIDs[0] == eventIDs[1] ||
		kinds[0] != "session_replaced" || kinds[1] != "approval_required" {
		t.Fatalf("double reminder seqs=%v ids=%v kinds=%v", dseqs, eventIDs, kinds)
	}
	if h.approvalGrantCount() != 0 {
		t.Fatalf("replacement approval got automatic grant")
	}

	// Step B: replacement failure (model label mismatch) preserves the old
	// active goal/session/attempt and cleans up the new session/lease/worktree.
	oldSessionB := replaced.Goal.SessionID
	oldAttemptB := replaced.Goal.AttemptID
	h.setBehavior("complete")
	h.setModels([]map[string]any{{"id": "model-c", "displayName": "Model C", "isDefault": true}})
	h.setLabel("wrong-model")
	if code, raw = sbHTTP(t, "GET", h.url+"/api/superbot", ""); code != 200 {
		t.Fatalf("panel before failing replace status=%d body=%s", code, raw)
	}
	h.mustPostOK("/api/superbot/goals/replace", `{}`)
	repl2 := h.waitReplacement(goalID, 2, func(r sbReplacementView) bool {
		return r.Status == superbot.ReplacementStatusFailed && r.Phase == superbot.PhaseFailed
	})
	newSession2 := h.replacementStartSession(goalID, 2)
	if repl2.FailureCode != "model_label_mismatch" || repl2.NewAttempt == replaced.Goal.AttemptID {
		t.Fatalf("failed replacement row=%+v", repl2)
	}
	failedGoal := h.waitGoalID(goalID, func(r sbGoalRecordView) bool { return r.Goal.ReplaceSeq == 2 })
	if failedGoal.Goal.State != superbot.GoalStateActive || failedGoal.Goal.SessionID != oldSessionB ||
		failedGoal.Goal.AttemptID != oldAttemptB || failedGoal.Goal.SelectedModelLabel != "model-b" {
		t.Fatalf("failed replacement mutated goal=%+v", failedGoal.Goal)
	}
	if st := h.sessionState(oldSessionB); st == "exited" || st == "failed" || st == "" {
		t.Fatalf("old session B changed state=%q", st)
	}
	if st := h.sessionState(newSession2); st != "exited" && st != "failed" {
		t.Fatalf("failed new session not stopped state=%q", st)
	}
	if n := queryInt(t, h.ctrlDB, `SELECT COUNT(*) FROM superbot_actions WHERE goal_id=? AND replace_seq=2 AND kind='replace_stop_new' AND state='completed'`, goalID); n != 1 {
		t.Fatalf("failed replacement stop-new action n=%d", n)
	}
	if n := queryInt(t, h.ctrlDB, `SELECT COUNT(*) FROM delivery_attempts WHERE attempt_id=?`, repl2.NewAttempt); n != 0 {
		t.Fatalf("failed replacement inserted provisional attempt n=%d", n)
	}
	if n := queryInt(t, h.ctrlDB, `SELECT COUNT(*) FROM delivery_attempts WHERE ticket_id=?`, ticketID); n != 2 {
		t.Fatalf("attempts after failed replace=%d want 2", n)
	}
	if n := queryInt(t, h.nodeDB, `SELECT COUNT(*) FROM worktrees WHERE attempt_id=? AND cleaned=1`, oldAttemptB); n != 0 {
		t.Fatalf("failed replacement cleaned old worktree")
	}
	if n := queryInt(t, h.nodeDB, `SELECT COUNT(*) FROM leases WHERE attempt_id=? AND state='active'`, oldAttemptB); n != 1 {
		t.Fatalf("failed replacement broke old lease")
	}
	if n := h.msgCount(goalID, "replace_failed", "replace_failed:2"); n != 1 {
		t.Fatalf("replace_failed:2 reminders=%d", n)
	}

	// Step C: no available combination keeps original state and writes replace_failed.
	h.setProbeError("not_logged_in")
	if code, raw = sbHTTP(t, "GET", h.url+"/api/superbot", ""); code != 200 {
		t.Fatalf("panel before no-candidate replace status=%d body=%s", code, raw)
	}
	h.expectError("/api/superbot/goals/replace", `{}`, "no_available_agent_model")
	noCand := h.waitGoalID(goalID, func(r sbGoalRecordView) bool { return r.Goal.ReplaceSeq == 3 })
	if noCand.Goal.State != superbot.GoalStateActive || noCand.Goal.SessionID != oldSessionB || noCand.Goal.AttemptID != oldAttemptB {
		t.Fatalf("no-candidate replace mutated goal=%+v", noCand.Goal)
	}
	if _, found := h.loadReplacement(goalID, 3); found {
		t.Fatalf("no-candidate replace created intent row")
	}
	if n := h.msgCount(goalID, "replace_failed", "replace_failed:3"); n != 1 {
		t.Fatalf("replace_failed:3 reminders=%d", n)
	}
	h.setProbeError("")

	// Step D: concurrent replacement is fenced; hung replacement times out,
	// preserves the old session and reconciles new-session cleanup.
	h.setModels([]map[string]any{{"id": "model-d", "displayName": "Model D", "isDefault": true}})
	h.setLabel("model-d")
	h.setBehavior("hang")
	if code, raw = sbHTTP(t, "GET", h.url+"/api/superbot", ""); code != 200 {
		t.Fatalf("panel before concurrent replace status=%d body=%s", code, raw)
	}
	h.mustPostOK("/api/superbot/goals/replace", `{}`)
	h.waitReplacement(goalID, 4, func(r sbReplacementView) bool { return true })
	h.expectError("/api/superbot/goals/replace", `{}`, "invalid_state")
	repl4 := h.waitReplacement(goalID, 4, func(r sbReplacementView) bool {
		return r.Status == superbot.ReplacementStatusFailed && r.Phase == superbot.PhaseFailed
	})
	newSession4 := h.replacementStartSession(goalID, 4)
	if repl4.FailureCode != "superbot_timeout" {
		t.Fatalf("timeout replacement row=%+v", repl4)
	}
	afterTimeout := h.waitGoalID(goalID, func(r sbGoalRecordView) bool { return r.Goal.ReplaceSeq == 4 })
	if afterTimeout.Goal.State != superbot.GoalStateActive || afterTimeout.Goal.SessionID != oldSessionB || afterTimeout.Goal.AttemptID != oldAttemptB {
		t.Fatalf("timeout replacement mutated goal=%+v", afterTimeout.Goal)
	}
	if st := h.sessionState(newSession4); st != "exited" && st != "failed" {
		t.Fatalf("timeout new session not cleaned state=%q", st)
	}
	if n := queryInt(t, h.ctrlDB, `SELECT COUNT(*) FROM superbot_actions WHERE goal_id=? AND replace_seq=4 AND kind='replace_stop_new' AND state='completed'`, goalID); n != 1 {
		t.Fatalf("timeout replacement stop-new action n=%d", n)
	}
	if n := queryInt(t, h.nodeDB, `SELECT COUNT(*) FROM leases WHERE session_id=? AND state IN ('released','expired','revoked')`, newSession4); n < 1 {
		t.Fatalf("timeout new lease not released")
	}
	if n := queryInt(t, h.nodeDB, `SELECT COUNT(*) FROM worktrees WHERE worktree_id IN (SELECT worktree_id FROM leases WHERE session_id=?) AND cleaned=1`, newSession4); n < 1 {
		t.Fatalf("timeout new worktree not cleaned")
	}
	if n := h.msgCount(goalID, "replace_failed", "replace_failed:4"); n != 1 {
		t.Fatalf("replace_failed:4 reminders=%d", n)
	}
	if n := queryInt(t, h.nodeDB, `SELECT COUNT(*) FROM worktrees WHERE attempt_id=? AND cleaned=1`, oldAttemptB); n != 0 {
		t.Fatalf("timeout replacement cleaned old worktree")
	}

	// Step E: an already terminal old session is authoritatively detected via
	// GetSession and replaced without an invalid-state stop action.
	h.setBehavior("complete")
	h.setModels([]map[string]any{{"id": "model-e", "displayName": "Model E", "isDefault": true}})
	h.setLabel("model-e")
	h.nodeStopSession(oldSessionB)
	if code, raw = sbHTTP(t, "GET", h.url+"/api/superbot", ""); code != 200 {
		t.Fatalf("panel before terminal-session replace status=%d body=%s", code, raw)
	}
	h.mustPostOK("/api/superbot/goals/replace", `{}`)
	h.waitReplacement(goalID, 5, func(r sbReplacementView) bool {
		return r.Status == superbot.ReplacementStatusCommitted && r.Phase == superbot.PhaseCommitted
	})
	replaced5 := h.waitGoalID(goalID, func(r sbGoalRecordView) bool {
		return r.Goal.State == superbot.GoalStateActive && r.Goal.ReplaceSeq == 5 &&
			r.Goal.SessionID != oldSessionB && r.Goal.SelectedModelLabel == "model-e"
	})
	if n := queryInt(t, h.ctrlDB, `SELECT COUNT(*) FROM superbot_actions WHERE goal_id=? AND replace_seq=5 AND kind='replace_stop_old'`, goalID); n != 0 {
		t.Fatalf("terminal old session still got stop-old action n=%d", n)
	}
	oldAttemptBBody := queryString(t, h.ctrlDB, `SELECT body_json FROM delivery_attempts WHERE attempt_id=?`, oldAttemptB)
	if !strings.Contains(oldAttemptBBody, `"state":"cancelled"`) {
		t.Fatalf("terminal old attempt not cancelled: %s", oldAttemptBBody)
	}
	if n := queryInt(t, h.nodeDB, `SELECT COUNT(*) FROM worktrees WHERE attempt_id=? AND cleaned=1`, oldAttemptB); n < 1 {
		t.Fatalf("terminal old worktree not cleaned after commit")
	}
	if n := h.msgCount(goalID, "session_replaced", "session_replaced:5"); n != 1 {
		t.Fatalf("session_replaced:5 reminders=%d", n)
	}
	if n := queryInt(t, h.ctrlDB, `SELECT COUNT(*) FROM superbot_messages WHERE goal_id=? AND reminder_kind='approval_required' AND emission_key LIKE 'approval_required:sbot:%'`, goalID); n != 1 {
		t.Fatalf("unexpected extra approval reminders n=%d", n)
	}
	activeBeforeRestart := replaced5
	ticketCountBefore := queryInt(t, h.ctrlDB, `SELECT COUNT(*) FROM delivery_tickets`)
	attemptCountBefore := queryInt(t, h.ctrlDB, `SELECT COUNT(*) FROM delivery_attempts`)
	msgCountBefore := queryInt(t, h.ctrlDB, `SELECT COUNT(*) FROM superbot_messages`)

	// Step F: restart recovery preserves the active goal and does not duplicate
	// tickets, attempts, sessions or reminders.
	h.restart()
	afterRestart, ok := h.loadGoal(goalID)
	if !ok || afterRestart.Goal.State != superbot.GoalStateActive ||
		afterRestart.Goal.SessionID != activeBeforeRestart.Goal.SessionID ||
		afterRestart.Goal.AttemptID != activeBeforeRestart.Goal.AttemptID {
		t.Fatalf("restart changed goal=%+v ok=%v", afterRestart.Goal, ok)
	}
	if code, raw = sbHTTP(t, "GET", h.url+"/api/superbot", ""); code != 200 || !strings.Contains(string(raw), "替换") {
		t.Fatalf("panel after restart status=%d body=%s", code, raw)
	}
	if got := queryInt(t, h.ctrlDB, `SELECT COUNT(*) FROM delivery_tickets`); got != ticketCountBefore {
		t.Fatalf("restart tickets=%d want %d", got, ticketCountBefore)
	}
	if got := queryInt(t, h.ctrlDB, `SELECT COUNT(*) FROM delivery_attempts`); got != attemptCountBefore {
		t.Fatalf("restart attempts=%d want %d", got, attemptCountBefore)
	}
	if got := queryInt(t, h.ctrlDB, `SELECT COUNT(*) FROM superbot_messages`); got != msgCountBefore {
		t.Fatalf("restart messages=%d want %d", got, msgCountBefore)
	}

	// Step G: an in-flight replacement survives a desktop restart and converges
	// to a failed state with cleaned new resources while the old active goal,
	// session and attempt remain intact and no Attempt/Ticket is duplicated.
	h.setModels([]map[string]any{{"id": "model-g", "displayName": "Model G", "isDefault": true}})
	h.setLabel("model-g")
	h.setBehavior("hang")
	if code, raw = sbHTTP(t, "GET", h.url+"/api/superbot", ""); code != 200 {
		t.Fatalf("panel before in-flight replace status=%d body=%s", code, raw)
	}
	h.mustPostOK("/api/superbot/goals/replace", `{}`)
	h.waitReplacement(goalID, 6, func(r sbReplacementView) bool { return true })
	h.restart()
	repl6 := h.waitReplacement(goalID, 6, func(r sbReplacementView) bool {
		return r.Status == superbot.ReplacementStatusFailed && r.Phase == superbot.PhaseFailed
	})
	switch repl6.FailureCode {
	case "superbot_timeout", "interrupted", domain.CodeSessionReplaceFailed:
	default:
		t.Fatalf("in-flight restart replacement row=%+v", repl6)
	}
	newSession6 := h.replacementStartSessionMaybe(goalID, 6)
	if newSession6 != "" {
		if st := h.sessionState(newSession6); st != "exited" && st != "failed" {
			t.Fatalf("in-flight restart new session not cleaned state=%q", st)
		}
		if n := queryInt(t, h.ctrlDB, `SELECT COUNT(*) FROM superbot_actions WHERE goal_id=? AND replace_seq=6 AND kind='replace_stop_new' AND state='completed'`, goalID); n != 1 {
			t.Fatalf("in-flight restart stop-new action n=%d", n)
		}
	}
	afterG := h.waitGoalID(goalID, func(r sbGoalRecordView) bool { return r.Goal.ReplaceSeq == 6 })
	if afterG.Goal.State != superbot.GoalStateActive ||
		afterG.Goal.SessionID != activeBeforeRestart.Goal.SessionID ||
		afterG.Goal.AttemptID != activeBeforeRestart.Goal.AttemptID ||
		afterG.Goal.SelectedModelLabel != "model-e" {
		t.Fatalf("in-flight restart replacement mutated goal=%+v", afterG.Goal)
	}
	if n := h.msgCount(goalID, "replace_failed", "replace_failed:6"); n != 1 {
		t.Fatalf("replace_failed:6 reminders=%d", n)
	}
	if got := queryInt(t, h.ctrlDB, `SELECT COUNT(*) FROM delivery_attempts`); got != attemptCountBefore {
		t.Fatalf("in-flight restart attempts=%d want %d", got, attemptCountBefore)
	}
	if got := queryInt(t, h.ctrlDB, `SELECT COUNT(*) FROM delivery_tickets`); got != ticketCountBefore {
		t.Fatalf("in-flight restart tickets=%d want %d", got, ticketCountBefore)
	}
	if newSession6 != "" {
		if newLeases := queryInt(t, h.nodeDB, `SELECT COUNT(*) FROM leases WHERE session_id=?`, newSession6); newLeases > 0 {
			if n := queryInt(t, h.nodeDB, `SELECT COUNT(*) FROM worktrees WHERE worktree_id IN (SELECT worktree_id FROM leases WHERE session_id=?) AND cleaned=1`, newSession6); n < 1 {
				t.Fatalf("in-flight restart new worktree not cleaned")
			}
			if n := queryInt(t, h.nodeDB, `SELECT COUNT(*) FROM leases WHERE session_id=? AND state IN ('released','expired','revoked')`, newSession6); n < 1 {
				t.Fatalf("in-flight restart new lease not released")
			}
		}
	}
	if strings.Contains(h.logBuf.String(), sbMatrixSecret) {
		t.Fatalf("desktop log leaked secret sentinel")
	}
}
