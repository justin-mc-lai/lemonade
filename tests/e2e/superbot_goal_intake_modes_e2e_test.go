package e2e

import (
	"encoding/json"
	"strings"
	"testing"
	"time"
)

func (h *sbHarness) approvalResponseCount() int {
	n := 0
	for _, ev := range h.codexEvents() {
		if ev["event"] == "approval_response" {
			n++
		}
	}
	return n
}

func (h *sbHarness) approvalGrantCount() int {
	n := 0
	for _, ev := range h.codexEvents() {
		if ev["event"] != "approval_response" {
			continue
		}
		raw, _ := json.Marshal(ev["result"])
		text := string(raw)
		if strings.Contains(text, `"decision":"accept"`) || strings.Contains(text, `"decision":"approved"`) || strings.Contains(text, `"permissions":{`) {
			n++
		}
	}
	return n
}

func TestSuperBotGoalIntakeNoDefaultModelE2E(t *testing.T) {
	h := startSBHarness(t, func(c *sbHarnessConfig) {
		c.ClaudeJSON = `[{"id":"agt-1","name":"Only Agent","model":"claude-fake-model"}]`
	})
	h.setProbeError("not_logged_in")
	h.setDraftJSON(sbDraftTemplate(h.nodeID))
	id := h.submitGoalJSON(`{"goal":"无默认模型目标"}`)
	rec := h.waitPaused(id, "no_available_agent_model")
	if len(rec.Goal.Draft) > 0 || rec.Goal.TicketID != "" || rec.Goal.AttemptID != "" || rec.Goal.SessionID != "" {
		t.Fatalf("no-default paused goal created side effects: %+v", rec.Goal)
	}
	if n := h.expectedDraftActionCount(id, 1); n != 0 {
		t.Fatalf("draft actions=%d want 0", n)
	}
	if n := queryInt(t, h.ctrlDB, `SELECT COUNT(*) FROM delivery_tickets`); n != 0 {
		t.Fatalf("tickets=%d want 0", n)
	}
	if n := queryInt(t, h.ctrlDB, `SELECT COUNT(*) FROM delivery_attempts`); n != 0 {
		t.Fatalf("attempts=%d want 0", n)
	}
	if n := queryInt(t, h.nodeDB, `SELECT COUNT(*) FROM session_incarnations`); n != 0 {
		t.Fatalf("sessions=%d want 0", n)
	}
}

func TestSuperBotGoalIntakeDraftMismatchApprovalAndTimeoutE2E(t *testing.T) {
	h := startSBHarness(t, func(c *sbHarnessConfig) {
		c.PromptTimeout = 700 * time.Millisecond
		c.PollInterval = 20 * time.Millisecond
	})
	draft := func() map[string]any { return sbDraftTemplate(h.nodeID) }

	// Model label mismatch pauses without sending any draft prompt.
	h.setDraftJSON(draft())
	h.setLabel("wrong-model")
	g1 := h.submitGoalJSON(`{"goal":"标签不匹配目标"}`)
	rec1 := h.waitPaused(g1, "model_label_mismatch")
	if rec1.Goal.SelectedModelLabel != "fake-codex-model" || len(rec1.Goal.Draft) != 0 {
		t.Fatalf("mismatch goal=%+v", rec1.Goal)
	}
	if n := h.codexMethodCount("turn/start"); n != 0 {
		t.Fatalf("mismatch started %d turns", n)
	}
	h.setLabel("")

	// Draft turn requesting approval pauses without auto approval.
	h.setDraftJSON(nil)
	h.setBehavior("approval")
	g2 := h.submitGoalJSON(`{"goal":"草案审批目标"}`)
	rec2 := h.waitPaused(g2, "agent_approval_required")
	if len(rec2.Goal.Draft) != 0 || rec2.Goal.TicketID != "" || rec2.Goal.AttemptID != "" {
		t.Fatalf("approval draft goal=%+v", rec2.Goal)
	}
	if h.approvalGrantCount() != 0 {
		t.Fatalf("draft approval got automatic approval grant")
	}
	if n := queryInt(t, h.ctrlDB, `SELECT COUNT(*) FROM superbot_actions WHERE goal_id=? AND kind='draft_stop' AND state='completed'`, g2); n < 1 {
		t.Fatalf("draft_stop after approval missing")
	}

	// Draft turn timeout pauses with superbot_timeout and cleans up the draft session.
	h.setBehavior("hang")
	g3 := h.submitGoalJSON(`{"goal":"草案超时目标"}`)
	rec3 := h.waitPaused(g3, "superbot_timeout")
	if len(rec3.Goal.Draft) != 0 || rec3.Goal.TicketID != "" || rec3.Goal.AttemptID != "" {
		t.Fatalf("timeout draft goal=%+v", rec3.Goal)
	}
	if n := queryInt(t, h.ctrlDB, `SELECT COUNT(*) FROM delivery_tickets`); n != 0 {
		t.Fatalf("draft failures created tickets=%d", n)
	}
	if n := queryInt(t, h.nodeDB, `SELECT COUNT(*) FROM session_incarnations WHERE state NOT IN ('exited','failed')`); n != 0 {
		t.Fatalf("draft sessions not cleaned n=%d", n)
	}
}

func TestSuperBotGoalIntakePromptAcceptanceApprovalAndFailureE2E(t *testing.T) {
	h := startSBHarness(t, func(c *sbHarnessConfig) {
		c.PromptTimeout = 1200 * time.Millisecond
		c.PollInterval = 20 * time.Millisecond
	})
	draft := func() map[string]any { return sbDraftTemplate(h.nodeID) }
	h.setDraftJSON(draft())

	// Prompt waiting approval stays active, records approval_required and never
	// auto-resolves the agent approval.
	g1 := h.submitGoalJSON(`{"goal":"等待审批目标"}`)
	h.waitDraftReady(g1)
	h.setBehavior("approval")
	h.mustPostOK("/api/superbot/goals/confirm", `{}`)
	active1 := h.waitActive(g1)
	if active1.Goal.ReasonCode != "" {
		t.Fatalf("approval active reason=%q", active1.Goal.ReasonCode)
	}
	// Wait for approval_required message.
	deadline := time.Now().Add(5 * time.Second)
	for time.Now().Before(deadline) {
		if queryInt(t, h.ctrlDB, `SELECT COUNT(*) FROM superbot_messages WHERE goal_id=? AND reminder_kind='approval_required'`, g1) == 1 {
			break
		}
		time.Sleep(40 * time.Millisecond)
	}
	if n := queryInt(t, h.ctrlDB, `SELECT COUNT(*) FROM superbot_messages WHERE goal_id=? AND reminder_kind='approval_required'`, g1); n != 1 {
		t.Fatalf("approval_required reminders=%d", n)
	}
	if h.approvalResponseCount() != 0 {
		t.Fatalf("prompt approval auto-resolved")
	}
	if h.sessionState(active1.Goal.SessionID) == "" || h.sessionState(active1.Goal.SessionID) == "exited" {
		t.Fatalf("approved prompt session not alive: %s", h.sessionState(active1.Goal.SessionID))
	}
	if n := queryInt(t, h.ctrlDB, `SELECT COUNT(*) FROM superbot_actions WHERE goal_id=? AND kind='prompt' AND state='completed'`, g1); n != 1 {
		t.Fatalf("prompt action not completed n=%d", n)
	}
	if n := queryInt(t, h.ctrlDB, `SELECT COUNT(*) FROM superbot_actions WHERE goal_id=? AND kind='checkpoint' AND state='completed'`, g1); n < 1 {
		t.Fatalf("approval prompt did not record checkpoint")
	}
	// Reset behavior for next goal.
	h.setBehavior("")

	// Prompt failure pauses retaining running attempt/session and writes goal_paused.
	g2 := h.submitGoalJSON(`{"goal":"失败提示目标"}`)
	h.waitDraftReady(g2)
	h.setBehavior("fail")
	h.mustPostOK("/api/superbot/goals/confirm", `{}`)
	paused := h.waitGoalID(g2, func(r sbGoalRecordView) bool {
		return r.Goal.State == "paused" && r.Goal.ReasonCode == "agent_protocol_error" && r.Goal.SessionID != "" && r.Goal.TicketID != "" && r.Goal.AttemptID != ""
	})
	if paused.Goal.ReasonCode != "agent_protocol_error" {
		t.Fatalf("prompt failure reason=%q", paused.Goal.ReasonCode)
	}
	if n := queryInt(t, h.ctrlDB, `SELECT COUNT(*) FROM delivery_attempts WHERE attempt_id=? AND state='running'`, paused.Goal.AttemptID); n != 1 {
		t.Fatalf("failed prompt attempt not retained running")
	}
	if n := queryInt(t, h.ctrlDB, `SELECT COUNT(*) FROM superbot_messages WHERE goal_id=? AND reminder_kind='goal_paused'`, g2); n != 1 {
		t.Fatalf("goal_paused reminders=%d", n)
	}
	if paused.Goal.DraftRunSeq < 1 {
		t.Fatalf("goal unexpected")
	}
	h.setBehavior("")
	h.expectError("/api/superbot/goals/retry", `{}`, "invalid_state")

	// Prompt accepted but still running must not advance until authoritative
	// terminal result; after timeout the goal pauses with retained session.
	g3 := h.submitGoalJSON(`{"goal":"等待终态目标"}`)
	h.waitDraftReady(g3)
	h.setBehavior("hang")
	h.mustPostOK("/api/superbot/goals/confirm", `{}`)
	active3 := h.waitActive(g3)
	time.Sleep(250 * time.Millisecond)
	mid, _ := h.loadGoal(g3)
	if mid.Goal.State != "active" || mid.Goal.ReasonCode != "" {
		t.Fatalf("accepted pending advanced prematurely: %+v", mid.Goal)
	}
	if n := queryInt(t, h.ctrlDB, `SELECT COUNT(*) FROM superbot_actions WHERE goal_id=? AND kind='prompt' AND state IN ('pending','prepared')`, g3); n < 1 {
		t.Fatalf("expected pending prompt action while hanging")
	}
	if active3.Goal.Version >= mid.Goal.Version+1 {
		t.Fatalf("unexpected version jump")
	}
	paused3 := h.waitGoalID(g3, func(r sbGoalRecordView) bool {
		return r.Goal.State == "paused" && r.Goal.ReasonCode == "superbot_timeout" && r.Goal.SessionID != ""
	})
	if paused3.Goal.SessionID == "" || paused3.Goal.TicketID == "" || paused3.Goal.AttemptID == "" {
		t.Fatalf("timeout goal lost session refs: %+v", paused3.Goal)
	}
	if n := queryInt(t, h.ctrlDB, `SELECT COUNT(*) FROM superbot_messages WHERE goal_id=? AND reminder_kind='goal_paused'`, g3); n != 1 {
		t.Fatalf("timeout goal_paused reminders=%d", n)
	}
	if strings.Contains(h.logBuf.String(), sbMatrixSecret) {
		t.Fatalf("desktop log leaked secret sentinel")
	}
}
