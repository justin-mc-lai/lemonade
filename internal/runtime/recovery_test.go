package runtime_test

import (
	"bytes"
	"context"
	"encoding/json"
	"path/filepath"
	"strings"
	"sync"
	"testing"

	"github.com/lemonade-app/lemonade/internal/domain"
	"github.com/lemonade-app/lemonade/internal/keystore"
	"github.com/lemonade-app/lemonade/internal/runtime"
	"github.com/lemonade-app/lemonade/internal/store"
)

func TestRestartRecoveryInFlightAcceptedCommand(t *testing.T) {
	h := newHarness(t)
	scenario, _ := json.Marshal(map[string]any{"mode": "plain", "delay_ms": 5000, "assistant": "slow"})
	sessionID, incID := h.startSession(scenario)

	res, env := h.sendPrompt(h.owner, sessionID, "slow prompt")
	if res.Status != domain.CommandAccepted {
		t.Fatalf("send_prompt status = %s, want accepted", res.Status)
	}
	if got := h.queryString(`SELECT status FROM command_inbox WHERE command_id = ?`, env.CommandID); got != domain.CommandAccepted {
		t.Fatalf("in-flight inbox status = %s, want accepted", got)
	}
	eventsBefore := h.eventCount(sessionID)

	h.close()
	if got := h.queryString(`SELECT status FROM command_inbox WHERE command_id = ?`, env.CommandID); got != domain.CommandAccepted {
		t.Fatalf("inbox status after close = %s, want accepted", got)
	}
	h.reopen()

	term := h.commandResult(env.CommandID)
	if term.Status != domain.CommandInterrupted || term.Outcome != domain.OutcomeInterrupted || term.ReasonCode != domain.OutcomeInterrupted {
		t.Fatalf("interrupted command result: %+v", term)
	}
	if got := resultField(t, term, "status"); got != domain.CommandInterrupted {
		t.Fatalf("result json status = %v", got)
	}
	view := h.view(sessionID)
	if view.State != domain.IncarnationRunning || view.Epoch != 1 || view.IncarnationID != incID {
		t.Fatalf("session after in-flight recovery: %+v", view)
	}
	// The adapter call was never committed, so no user/assistant events exist;
	// only the recovery command.completed event was appended.
	if n := h.eventCountType(sessionID, runtime.EventMessageUser); n != 0 {
		t.Fatalf("message.user count = %d, want 0", n)
	}
	if n := h.eventCountType(sessionID, runtime.EventMessageAssistantCompleted); n != 0 {
		t.Fatalf("assistant event count = %d, want 0", n)
	}
	events := h.events(sessionID)
	if len(events) != eventsBefore+1 {
		t.Fatalf("events after recovery = %d, want %d", len(events), eventsBefore+1)
	}
	last := events[len(events)-1]
	if last.Type != runtime.EventCommandCompleted {
		t.Fatalf("last event type = %s", last.Type)
	}
	payload := eventPayloadMap(t, last)
	if payload["command_id"] != env.CommandID || payload["outcome"] != domain.OutcomeInterrupted || payload["reason_code"] != domain.OutcomeInterrupted {
		t.Fatalf("recovery event payload: %v", payload)
	}

	// The session remains usable after recovery.
	plain, _ := json.Marshal(map[string]any{"mode": "plain", "assistant": "recovered"})
	h.execDirect(`UPDATE sessions SET adapter_config = ? WHERE session_id = ?`, plain, sessionID)
	term2, env2 := h.sendPrompt(h.owner, sessionID, "after recovery")
	if term2.Status != domain.CommandAccepted {
		t.Fatalf("post-recovery prompt status = %s", term2.Status)
	}
	h.waitIdle()
	final := h.commandResult(env2.CommandID)
	if final.Status != domain.CommandCompleted || final.Outcome != domain.OutcomeCompleted || resultField(t, final, "assistant") != "recovered" {
		t.Fatalf("post-recovery terminal result: %+v", final)
	}
}

func TestRestartRecoveryWaitingApprovalConvergesAndAllowsNewEpochApproval(t *testing.T) {
	h := newHarness(t)
	sessionID, incID := h.startToolSession("tool-1", "Run demo action")
	approval1, _ := h.promptTool(sessionID, "run")
	eventsBefore := h.eventCount(sessionID)

	h.close()
	h.reopen()

	view := h.view(sessionID)
	if view.State != domain.IncarnationWaitingInput || view.Epoch != 2 || view.IncarnationID != incID {
		t.Fatalf("session after waiting_approval recovery: %+v", view)
	}
	approvals := h.approvals(sessionID)
	if len(approvals) != 1 || approvals[0].ApprovalID != approval1 || approvals[0].Status != domain.ApprovalSuperseded ||
		approvals[0].ResolvedAt == 0 || approvals[0].Epoch != 1 {
		t.Fatalf("approvals after recovery: %+v", approvals)
	}
	if snap := h.snapshot(sessionID); len(snap.PendingApprovals) != 0 {
		t.Fatalf("pending approvals after recovery: %+v", snap.PendingApprovals)
	}
	if got := h.eventCount(sessionID); got != eventsBefore+2 {
		t.Fatalf("events after recovery = %d, want %d", got, eventsBefore+2)
	}
	var sawState, sawResolved bool
	for _, ev := range h.events(sessionID) {
		p := eventPayloadMap(t, ev)
		switch ev.Type {
		case runtime.EventSessionStateChanged:
			if p["from"] == domain.IncarnationWaitingApproval && p["to"] == domain.IncarnationWaitingInput && p["epoch"] == float64(2) {
				sawState = true
			}
		case runtime.EventApprovalResolved:
			if p["approval_id"] == approval1 && p["status"] == domain.ApprovalSuperseded {
				sawResolved = true
			}
		}
	}
	if !sawState || !sawResolved {
		t.Fatalf("missing recovery events: state=%v resolved=%v", sawState, sawResolved)
	}

	// The superseded approval cannot execute.
	oldRes, _ := h.resolveApproval(h.owner, sessionID, approval1, "approve")
	if oldRes.Status != domain.CommandRejected || oldRes.ReasonCode != domain.CodeApprovalNotPending {
		t.Fatalf("resolving superseded approval: %+v", oldRes)
	}
	if h.effects() != 0 {
		t.Fatalf("effects after resolving superseded approval = %d", h.effects())
	}

	// A new prompt under the new epoch with the same tool_call_id creates a new approval.
	approval2, _ := h.promptTool(sessionID, "run again")
	if approval2 == approval1 {
		t.Fatal("expected a new approval id under the new epoch")
	}
	approvals = h.approvals(sessionID)
	if len(approvals) != 2 {
		t.Fatalf("approvals = %d, want 2", len(approvals))
	}
	var a2 *runtime.ApprovalView
	for i := range approvals {
		if approvals[i].ApprovalID == approval2 {
			a2 = &approvals[i]
		}
	}
	if a2 == nil || a2.Status != domain.ApprovalPending || a2.Epoch != 2 || a2.ToolCallID != "tool-1" {
		t.Fatalf("new approval: %+v", a2)
	}
	res2, env2 := h.resolveApproval(h.owner, sessionID, approval2, "approve")
	if res2.Status != domain.CommandAccepted {
		t.Fatalf("approve new approval status = %s", res2.Status)
	}
	h.waitIdle()
	term := h.commandResult(env2.CommandID)
	if term.Status != domain.CommandCompleted || term.Outcome != domain.OutcomeCompleted {
		t.Fatalf("approve new approval terminal result: %+v", term)
	}
	if h.effects() != 1 || h.eventCountType(sessionID, runtime.EventToolStarted) != 1 || h.eventCountType(sessionID, runtime.EventToolCompleted) != 1 {
		t.Fatalf("effects=%d started=%d completed=%d", h.effects(), h.eventCountType(sessionID, runtime.EventToolStarted), h.eventCountType(sessionID, runtime.EventToolCompleted))
	}
	final := h.view(sessionID)
	if final.State != domain.IncarnationWaitingInput || final.Epoch != 2 {
		t.Fatalf("final session view: %+v", final)
	}
}

func TestRestartRecoveryInterruptsQueuedExecution(t *testing.T) {
	h := newHarness(t)
	sessionID, incID := h.startToolSession("tool-1", "Run demo action")
	approvalID, _ := h.promptTool(sessionID, "run")
	res, resolveEnv := h.resolveApproval(h.owner, sessionID, approvalID, "approve")
	if res.Status != domain.CommandAccepted {
		t.Fatalf("approve status = %s", res.Status)
	}
	h.waitIdle()
	if h.effects() != 1 {
		t.Fatalf("effects = %d, want 1", h.effects())
	}
	executionID, _ := resultField(t, res, "execution_id").(string)
	if executionID == "" {
		t.Fatalf("missing execution id in %s", res.ResultJSON)
	}

	// Simulate a crash that left the execution queued and the session in
	// waiting_approval.
	h.withStore(func(db *store.DB) {
		if _, err := db.WriteDB().Exec(`UPDATE approval_executions SET status = ?, result_code = '', output = '' WHERE execution_id = ?`, "queued", executionID); err != nil {
			t.Fatal(err)
		}
		if _, err := db.WriteDB().Exec(`DELETE FROM fake_effects`); err != nil {
			t.Fatal(err)
		}
		if _, err := db.WriteDB().Exec(`UPDATE session_incarnations SET state = ? WHERE incarnation_id = ?`, domain.IncarnationWaitingApproval, incID); err != nil {
			t.Fatal(err)
		}
	})
	h.reopen()

	view := h.view(sessionID)
	if view.State != domain.IncarnationWaitingInput || view.Epoch != 2 || view.IncarnationID != incID {
		t.Fatalf("session after queued execution recovery: %+v", view)
	}
	if h.effects() != 0 {
		t.Fatalf("effects after recovery = %d, want 0", h.effects())
	}
	if got := h.queryString(`SELECT status FROM approval_executions WHERE execution_id = ?`, executionID); got != "interrupted" {
		t.Fatalf("execution status = %s, want interrupted", got)
	}
	if got := h.queryString(`SELECT result_code FROM approval_executions WHERE execution_id = ?`, executionID); got != "interrupted" {
		t.Fatalf("execution result_code = %s, want interrupted", got)
	}
	approvals := h.approvals(sessionID)
	if len(approvals) != 1 || approvals[0].ApprovalID != approvalID || approvals[0].Status != domain.ApprovalApproved {
		t.Fatalf("approvals after execution recovery: %+v", approvals)
	}
	// Last tool.completed records the interruption without execution.
	var lastTool map[string]any
	for _, ev := range h.events(sessionID) {
		if ev.Type == runtime.EventToolCompleted {
			lastTool = eventPayloadMap(t, ev)
		}
	}
	if lastTool == nil || lastTool["executed"] != false || lastTool["status"] != "interrupted" || lastTool["reason_code"] != "interrupted" {
		t.Fatalf("interruption tool.completed payload: %v", lastTool)
	}
	if n := h.eventCountType(sessionID, runtime.EventToolStarted); n != 1 {
		t.Fatalf("tool.started count = %d, want 1 (no new start)", n)
	}

	// The old approve command remains terminal, and repeating the decision is
	// idempotent and reports the interrupted execution without a new effect.
	oldCmd := h.commandResult(resolveEnv.CommandID)
	if oldCmd.Status != domain.CommandCompleted {
		t.Fatalf("old approve command result: %+v", oldCmd)
	}
	res2, env2 := h.resolveApproval(h.owner, sessionID, approvalID, "approve")
	if res2.Status != domain.CommandCompleted || res2.Outcome != domain.OutcomeCompleted {
		t.Fatalf("idempotent approve status: %+v", res2)
	}
	if got := resultField(t, res2, "idempotent"); got != true {
		t.Fatalf("idempotent field = %v", got)
	}
	if got := resultField(t, res2, "execution_status"); got != "interrupted" {
		t.Fatalf("execution_status = %v, want interrupted", got)
	}
	term2 := h.commandResult(env2.CommandID)
	if term2.Status != domain.CommandCompleted || resultField(t, term2, "execution_status") != "interrupted" {
		t.Fatalf("idempotent approve terminal: %+v", term2)
	}
	if h.effects() != 0 || h.eventCountType(sessionID, runtime.EventToolStarted) != 1 {
		t.Fatalf("idempotent approve created side effects: effects=%d started=%d", h.effects(), h.eventCountType(sessionID, runtime.EventToolStarted))
	}

	// A new approval under the new epoch for the same tool_call_id executes once.
	approval2, _ := h.promptTool(sessionID, "run after recovery")
	if approval2 == approvalID {
		t.Fatal("expected new approval id under new epoch")
	}
	res3, env3 := h.resolveApproval(h.owner, sessionID, approval2, "approve")
	if res3.Status != domain.CommandAccepted {
		t.Fatalf("approve new approval status = %s", res3.Status)
	}
	h.waitIdle()
	term3 := h.commandResult(env3.CommandID)
	if term3.Status != domain.CommandCompleted || term3.Outcome != domain.OutcomeCompleted {
		t.Fatalf("new approval terminal: %+v", term3)
	}
	if h.effects() != 1 {
		t.Fatalf("effects after new approval = %d, want 1", h.effects())
	}
	if n := h.eventCountType(sessionID, runtime.EventToolStarted); n != 2 {
		t.Fatalf("tool.started count = %d, want 2", n)
	}
	if got := h.queryString(`SELECT status FROM approval_executions WHERE approval_id = ?`, approval2); got != "completed" {
		t.Fatalf("new execution status = %s, want completed", got)
	}
	if view := h.view(sessionID); view.State != domain.IncarnationWaitingInput || view.Epoch != 2 {
		t.Fatalf("final view: %+v", view)
	}
}

func TestRestartPreservesPausedTerminalIdleAndCompletedCommands(t *testing.T) {
	h := newHarness(t)
	pausedSession, pausedInc := h.startPlainSession("ok")
	_, promptEnv := h.promptPlain(pausedSession, "hello")
	completedRes := h.commandResult(promptEnv.CommandID)
	if res := h.pause(pausedSession); res.Status != domain.CommandCompleted {
		t.Fatalf("pause status = %s", res.Status)
	}
	pausedEvents := h.eventCount(pausedSession)

	exitedSession, exitedInc := h.startPlainSession("ok")
	if res := h.stop(exitedSession, "done"); res.Status != domain.CommandCompleted {
		t.Fatalf("stop status = %s", res.Status)
	}
	exitedEvents := h.eventCount(exitedSession)

	idleSession, idleInc := h.startPlainSession("ok")
	_, _ = h.promptPlain(idleSession, "hello")
	idleEvents := h.eventCount(idleSession)
	snapBefore := h.snapshot(idleSession)

	h.close()
	h.reopen()

	pv := h.view(pausedSession)
	if pv.State != domain.IncarnationPaused || pv.Epoch != 2 || pv.IncarnationID != pausedInc {
		t.Fatalf("paused view after restart: %+v", pv)
	}
	if got := h.eventCount(pausedSession); got != pausedEvents {
		t.Fatalf("paused events changed: %d -> %d", pausedEvents, got)
	}
	ev := h.view(exitedSession)
	if ev.State != domain.IncarnationExited || ev.Epoch != 1 || ev.IncarnationID != exitedInc {
		t.Fatalf("exited view after restart: %+v", ev)
	}
	if got := h.eventCount(exitedSession); got != exitedEvents {
		t.Fatalf("exited events changed: %d -> %d", exitedEvents, got)
	}
	iv := h.view(idleSession)
	if iv.State != domain.IncarnationWaitingInput || iv.Epoch != 1 || iv.IncarnationID != idleInc {
		t.Fatalf("idle view after restart: %+v", iv)
	}
	if got := h.eventCount(idleSession); got != idleEvents {
		t.Fatalf("idle events changed: %d -> %d", idleEvents, got)
	}
	snapAfter := h.snapshot(idleSession)
	if snapAfter.SnapshotSeq != snapBefore.SnapshotSeq {
		t.Fatalf("snapshot seq changed: %d -> %d", snapBefore.SnapshotSeq, snapAfter.SnapshotSeq)
	}

	// Resubmitting a completed command returns the stored terminal result
	// without re-executing or appending events.
	dup := h.mustSubmit(promptEnv)
	if dup.Status != domain.CommandCompleted || dup.Outcome != domain.OutcomeCompleted ||
		!bytes.Equal(dup.ResultJSON, completedRes.ResultJSON) {
		t.Fatalf("completed retry: %+v want %+v", dup, completedRes)
	}
	if got := h.eventCount(idleSession); got != idleEvents {
		t.Fatalf("idle events changed after duplicate: %d -> %d", idleEvents, got)
	}

	// Paused sessions resume under a new epoch with the same incarnation.
	res := h.resume(pausedSession)
	if res.Status != domain.CommandCompleted {
		t.Fatalf("resume status = %s", res.Status)
	}
	rv := h.view(pausedSession)
	if rv.State != domain.IncarnationRunning || rv.Epoch != 3 || rv.IncarnationID != pausedInc {
		t.Fatalf("resumed view: %+v", rv)
	}
}

func TestRuntimeApprovalExecutionSkippedOnTamperedInput(t *testing.T) {
	h := newHarness(t)
	sessionID, _ := h.startToolSession("tool-1", "Run demo action")
	approvalID, _ := h.promptTool(sessionID, "run")
	h.execDirect(`UPDATE approval_requests SET canonical_action = ? WHERE approval_id = ?`, []byte("tampered-action"), approvalID)

	res, env := h.resolveApproval(h.owner, sessionID, approvalID, "approve")
	if res.Status != domain.CommandAccepted {
		t.Fatalf("approve status = %s", res.Status)
	}
	h.waitIdle()
	term := h.commandResult(env.CommandID)
	if term.Status != domain.CommandCompleted || term.Outcome != domain.OutcomeCompleted || term.ReasonCode != domain.CodeApprovalInputChanged {
		t.Fatalf("skipped execution terminal: %+v", term)
	}
	if got := resultField(t, term, "execution_status"); got != "skipped" {
		t.Fatalf("execution_status = %v, want skipped", got)
	}
	if got := resultField(t, term, "reason_code"); got != domain.CodeApprovalInputChanged {
		t.Fatalf("reason_code = %v", got)
	}
	if h.effects() != 0 || h.eventCountType(sessionID, runtime.EventToolStarted) != 0 {
		t.Fatalf("skipped execution side effects: effects=%d started=%d", h.effects(), h.eventCountType(sessionID, runtime.EventToolStarted))
	}
	if n := h.eventCountType(sessionID, runtime.EventToolCompleted); n != 1 {
		t.Fatalf("tool.completed count = %d, want 1", n)
	}
	for _, ev := range h.events(sessionID) {
		if ev.Type == runtime.EventToolCompleted {
			p := eventPayloadMap(t, ev)
			if p["executed"] != false || p["status"] != "skipped" || p["reason_code"] != domain.CodeApprovalInputChanged {
				t.Fatalf("skipped tool.completed payload: %v", p)
			}
		}
	}
	view := h.view(sessionID)
	if view.State != domain.IncarnationWaitingInput || view.Epoch != 1 {
		t.Fatalf("session after skipped execution: %+v", view)
	}
	if snap := h.snapshot(sessionID); len(snap.PendingApprovals) != 0 {
		t.Fatalf("pending approvals after skip: %+v", snap.PendingApprovals)
	}
	approvals := h.approvals(sessionID)
	if len(approvals) != 1 || approvals[0].Status != domain.ApprovalApproved {
		t.Fatalf("approval after skip: %+v", approvals)
	}
}

func TestConcurrentSameCommandOnlyOnceAndSingleEffect(t *testing.T) {
	h := newHarness(t)
	const workers = 20

	scenario, _ := json.Marshal(map[string]any{
		"mode": "tool", "tool_call_id": "tool-concurrent", "action_kind": "shell", "action_summary": "Concurrent action",
	})
	startPayload := domain.EncodeSessionStartPayload(domain.SessionStartPayload{Adapter: "fake", Scenario: scenario})
	startEnv := h.newCommand(h.owner, domain.CommandTypeSessionStart, "", "", domain.CommandPreconditions{}, startPayload)

	results := make([]*runtime.CommandResult, workers)
	errs := make([]error, workers)
	var wg sync.WaitGroup
	for i := 0; i < workers; i++ {
		wg.Add(1)
		go func(i int) {
			defer wg.Done()
			results[i], errs[i] = h.submit(startEnv)
		}(i)
	}
	wg.Wait()
	sessionID, incID := "", ""
	for i := 0; i < workers; i++ {
		if errs[i] != nil {
			t.Fatalf("session.start[%d]: %v", i, errs[i])
		}
		r := results[i]
		if r.Status != domain.CommandCompleted || r.Outcome != domain.OutcomeCompleted || r.SessionID == "" {
			t.Fatalf("session.start[%d] result: %+v", i, r)
		}
		if i == 0 {
			sessionID, incID = r.SessionID, r.IncarnationID
		} else if r.SessionID != sessionID || r.IncarnationID != incID {
			t.Fatalf("session.start[%d] returned different ids: %+v", i, r)
		}
	}
	if n := h.queryInt(`SELECT COUNT(*) FROM sessions`); n != 1 {
		t.Fatalf("sessions = %d, want 1", n)
	}
	if n := h.queryInt(`SELECT COUNT(*) FROM command_inbox WHERE command_id = ?`, startEnv.CommandID); n != 1 {
		t.Fatalf("inbox rows = %d, want 1", n)
	}
	if n := h.eventCountType(sessionID, runtime.EventSessionIncarnationCreated); n != 1 {
		t.Fatalf("incarnation created events = %d, want 1", n)
	}

	// 20 concurrent copies of the same send_prompt produce one user message and
	// one approval request.
	view := h.view(sessionID)
	promptPayload := domain.EncodeSessionSendPromptPayload(domain.SessionSendPromptPayload{Text: "run concurrent"})
	promptEnv := h.newCommand(h.owner, domain.CommandTypeSessionSend, sessionID, incID,
		domain.CommandPreconditions{Epoch: view.Epoch, State: view.State}, promptPayload)
	results = make([]*runtime.CommandResult, workers)
	errs = make([]error, workers)
	for i := 0; i < workers; i++ {
		wg.Add(1)
		go func(i int) {
			defer wg.Done()
			results[i], errs[i] = h.submit(promptEnv)
		}(i)
	}
	wg.Wait()
	for i := 0; i < workers; i++ {
		if errs[i] != nil {
			t.Fatalf("send_prompt[%d]: %v", i, errs[i])
		}
		r := results[i]
		if r.CommandID != promptEnv.CommandID || (r.Status != domain.CommandAccepted && r.Status != domain.CommandCompleted) {
			t.Fatalf("send_prompt[%d] result: %+v", i, r)
		}
	}
	h.waitIdle()
	promptTerm := h.commandResult(promptEnv.CommandID)
	if promptTerm.Status != domain.CommandCompleted || promptTerm.Outcome != domain.OutcomeCompleted || promptTerm.ApprovalID == "" {
		t.Fatalf("send_prompt terminal: %+v", promptTerm)
	}
	if n := h.eventCountType(sessionID, runtime.EventMessageUser); n != 1 {
		t.Fatalf("message.user count = %d, want 1", n)
	}
	if n := h.eventCountType(sessionID, runtime.EventApprovalRequested); n != 1 {
		t.Fatalf("approval.requested count = %d, want 1", n)
	}
	snap := h.snapshot(sessionID)
	if snap.Session == nil || snap.Session.State != domain.IncarnationWaitingApproval || len(snap.PendingApprovals) != 1 {
		t.Fatalf("snapshot after concurrent prompt: %+v", snap)
	}
	approvalID := snap.PendingApprovals[0].ApprovalID

	// 20 concurrent copies of the same approve command create one execution and
	// one effect.
	view = h.view(sessionID)
	resolvePayload := domain.EncodeApprovalResolvePayload(domain.ApprovalResolvePayload{ApprovalID: approvalID, Decision: "approve"})
	resolveEnv := h.newCommand(h.owner, domain.CommandTypeApprovalResolve, sessionID, incID,
		domain.CommandPreconditions{Epoch: view.Epoch, State: view.State}, resolvePayload)
	results = make([]*runtime.CommandResult, workers)
	errs = make([]error, workers)
	for i := 0; i < workers; i++ {
		wg.Add(1)
		go func(i int) {
			defer wg.Done()
			results[i], errs[i] = h.submit(resolveEnv)
		}(i)
	}
	wg.Wait()
	for i := 0; i < workers; i++ {
		if errs[i] != nil {
			t.Fatalf("approval.resolve[%d]: %v", i, errs[i])
		}
		r := results[i]
		if r.CommandID != resolveEnv.CommandID || (r.Status != domain.CommandAccepted && r.Status != domain.CommandCompleted) {
			t.Fatalf("approval.resolve[%d] result: %+v", i, r)
		}
	}
	h.waitIdle()
	resolveTerm := h.commandResult(resolveEnv.CommandID)
	if resolveTerm.Status != domain.CommandCompleted || resolveTerm.Outcome != domain.OutcomeCompleted {
		t.Fatalf("approval.resolve terminal: %+v", resolveTerm)
	}
	if h.effects() != 1 {
		t.Fatalf("effects = %d, want 1", h.effects())
	}
	if n := h.eventCountType(sessionID, runtime.EventToolStarted); n != 1 {
		t.Fatalf("tool.started count = %d, want 1", n)
	}
	if n := h.eventCountType(sessionID, runtime.EventToolCompleted); n != 1 {
		t.Fatalf("tool.completed count = %d, want 1", n)
	}
	if n := h.queryInt(`SELECT COUNT(*) FROM approval_executions`); n != 1 {
		t.Fatalf("approval_executions = %d, want 1", n)
	}
	evs := h.events(sessionID)
	for i, ev := range evs {
		if ev.Seq != uint64(i+1) {
			t.Fatalf("event[%d] seq = %d, want %d", i, ev.Seq, i+1)
		}
	}
	if final := h.view(sessionID); final.State != domain.IncarnationWaitingInput || final.Epoch != 1 {
		t.Fatalf("final session view: %+v", final)
	}
}

func TestSecretSentinelAndKeyMaterialNeverLeak(t *testing.T) {
	h := newHarness(t)
	sentinel := []byte("SENTINEL_SECRET_DO_NOT_PERSIST_7c1f")

	// Rejected session.start payload carrying the sentinel.
	badScenario := []byte(`{"mode":"bogus","assistant":"` + string(sentinel) + `"}`)
	payload := domain.EncodeSessionStartPayload(domain.SessionStartPayload{Adapter: "fake", Scenario: badScenario})
	env := h.newCommand(h.owner, domain.CommandTypeSessionStart, "", "", domain.CommandPreconditions{}, payload)
	res := h.mustReject(env, domain.CodeInvalidPayload)
	if bytes.Contains(res.ResultJSON, sentinel) || strings.Contains(res.ReasonCode, string(sentinel)) {
		t.Fatal("rejected command result leaked sentinel")
	}

	// Unsupported adapter payload carrying the sentinel.
	payload2 := domain.EncodeSessionStartPayload(domain.SessionStartPayload{Adapter: "real", Scenario: []byte(`{"mode":"plain","assistant":"` + string(sentinel) + `"}`)})
	env2 := h.newCommand(h.owner, domain.CommandTypeSessionStart, "", "", domain.CommandPreconditions{}, payload2)
	res2 := h.mustReject(env2, domain.CodeUnsupportedCapability)
	if bytes.Contains(res2.ResultJSON, sentinel) {
		t.Fatal("unsupported adapter result leaked sentinel")
	}

	// Invalid signature with a sentinel payload returns only an error code and
	// does not create an inbox row.
	env3 := h.newCommand(h.owner, domain.CommandTypeSessionStart, "", "", domain.CommandPreconditions{}, payload)
	env3.Signature = append([]byte(nil), env3.Signature...)
	env3.Signature[0] ^= 0xff
	_, err := h.submit(env3)
	requireCode(t, err, domain.CodeInvalidSignature)
	if strings.Contains(err.Error(), string(sentinel)) {
		t.Fatal("invalid signature error leaked sentinel")
	}
	if n := h.queryInt(`SELECT COUNT(*) FROM command_inbox WHERE command_id = ?`, env3.CommandID); n != 0 {
		t.Fatalf("invalid signature command stored inbox rows = %d", n)
	}

	// Read errors do not echo attacker-controlled identifiers.
	rr := h.ownerRead(domain.RequestKindSession, string(sentinel))
	if _, err := h.node.GetSession(context.Background(), rr, string(sentinel)); err == nil {
		t.Fatal("expected not_found for sentinel session id")
	} else {
		requireCode(t, err, domain.CodeNotFound)
		if strings.Contains(err.Error(), string(sentinel)) {
			t.Fatal("read error leaked sentinel")
		}
	}

	// Events never contain the sentinel payload.
	for _, ev := range h.events("node:" + h.nodeID) {
		if bytes.Contains(ev.Payload, sentinel) {
			t.Fatalf("event %s payload leaked sentinel", ev.Type)
		}
	}

	// Private key material must not appear in the database, WAL or logs.
	ks, err := keystore.NewFileKeyStore(filepath.Join(h.cfg.DataDir, "keys"))
	if err != nil {
		t.Fatal(err)
	}
	nodePriv, err := ks.Get(context.Background(), h.cfg.NodeID, keystore.KindEd25519)
	if err != nil {
		t.Fatal(err)
	}
	nodeXPriv, err := ks.Get(context.Background(), h.cfg.NodeID, keystore.KindX25519)
	if err != nil {
		t.Fatal(err)
	}
	needles := [][]byte{sentinel, h.authPriv, nodePriv, nodeXPriv}
	for _, d := range h.devices {
		needles = append(needles, d.priv)
	}
	h.scanFileFor(needles...)

	logs := h.logs.String()
	if strings.Contains(logs, string(sentinel)) {
		t.Fatal("logs leaked sentinel")
	}
	for _, n := range needles[1:] {
		if strings.Contains(logs, string(n)) || strings.Contains(logs, hexStringForTest(n)) {
			t.Fatal("logs leaked private key material")
		}
	}
}

func hexStringForTest(b []byte) string {
	const digits = "0123456789abcdef"
	out := make([]byte, len(b)*2)
	for i, v := range b {
		out[i*2] = digits[v>>4]
		out[i*2+1] = digits[v&0x0f]
	}
	return string(out)
}
