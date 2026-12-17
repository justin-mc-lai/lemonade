package runtime_test

import (
	"context"
	"encoding/json"
	"testing"
	"time"

	"github.com/lemonade-app/lemonade/internal/domain"
	"github.com/lemonade-app/lemonade/internal/runtime"
	"github.com/lemonade-app/lemonade/internal/store"
)

func TestOpenMigrationFileLockAndSchema(t *testing.T) {
	h := newHarness(t)
	// A second daemon on the same data directory is rejected by the file lock.
	if _, err := runtime.Open(context.Background(), h.cfg); err == nil {
		t.Fatal("second node open on same dir succeeded")
	} else {
		requireCode(t, err, domain.CodeFileLocked)
	}
	// Invalid config is rejected before touching storage.
	if _, err := runtime.Open(context.Background(), runtime.Config{}); err == nil {
		t.Fatal("empty config accepted")
	} else {
		requireCode(t, err, domain.CodeInvalidPayload)
	}
	// Migration applied the schema and persisted the pinned metadata/snapshot.
	if got := h.queryString(`SELECT space_id FROM node_meta WHERE id = 1`); got != h.spaceID {
		t.Fatalf("node_meta space = %q", got)
	}
	if got := h.queryInt(`SELECT directory_seq FROM node_meta WHERE id = 1`); got != 1 {
		t.Fatalf("node_meta directory_seq = %d, want 1", got)
	}
	if got := h.queryInt(`SELECT auth_version FROM node_meta WHERE id = 1`); got != 1 {
		t.Fatalf("node_meta auth_version = %d, want 1", got)
	}
	// Reopen is idempotent (migrations reentrant) and preserves metadata.
	h.close()
	h.reopen()
	if got := h.queryInt(`SELECT directory_seq FROM node_meta WHERE id = 1`); got != 1 {
		t.Fatalf("directory_seq after reopen = %d", got)
	}
	// Foreign keys are enforced on the node database.
	h.withStore(func(db *store.DB) {
		_, err := db.WriteDB().Exec(`INSERT INTO session_incarnations(
			incarnation_id, session_id, adapter, native_session_ref, state, capabilities, created_epoch, started_at, ended_at, created_at, updated_at
		) VALUES('inc_orphan','ses_missing','fake','fake:ses_missing','created','[]',1,1,0,1,1)`)
		if err == nil {
			t.Fatal("foreign key violation accepted")
		}
	})
	h.reopen()
}

func TestSessionStartPlainPromptSnapshotAndEvents(t *testing.T) {
	h := newHarness(t)
	sessionID, incID := h.startPlainSession("hello-assistant")
	v := h.view(sessionID)
	if v.State != domain.IncarnationRunning || v.Epoch != 1 || v.IncarnationID != incID ||
		v.Adapter != "fake" || v.NativeSessionRef != "fake:"+sessionID {
		t.Fatalf("session view after start: %+v", v)
	}
	if len(v.Capabilities) != 6 || !hasString(v.Capabilities, "approval.intercept") || hasString(v.Capabilities, "fork") {
		t.Fatalf("capabilities: %v", v.Capabilities)
	}
	snap := h.snapshot(sessionID)
	if snap.StreamID != sessionID || snap.SnapshotSeq == 0 || snap.PrunedThroughSeq != 0 ||
		snap.Session == nil || snap.Session.State != domain.IncarnationRunning ||
		len(snap.PendingApprovals) != 0 || len(snap.AdapterCapabilities) != 6 {
		t.Fatalf("snapshot after start: %+v", snap)
	}
	// GetSnapshot tolerates empty stream_id when session_id is provided.
	snap2, err := h.node.GetSnapshot(context.Background(), h.ownerRead(domain.RequestKindSnapshot, sessionID), "", sessionID)
	if err != nil || snap2.StreamID != sessionID || snap2.SnapshotSeq != snap.SnapshotSeq {
		t.Fatalf("empty stream_id snapshot: %+v err=%v", snap2, err)
	}
	// Both stream and session empty is invalid.
	if _, err := h.node.GetSnapshot(context.Background(), h.ownerRead(domain.RequestKindSnapshot, ""), "", ""); err == nil {
		t.Fatal("empty stream/session accepted")
	} else {
		requireCode(t, err, domain.CodeInvalidPayload)
	}
	// Event log is contiguous, globally unique, and ordered by seq.
	evs := h.events(sessionID)
	seen := map[string]bool{}
	for i, ev := range evs {
		if ev.Seq != uint64(i+1) {
			t.Fatalf("event seq gap at %d: %d", i, ev.Seq)
		}
		if seen[ev.EventID] {
			t.Fatalf("duplicate event id %s", ev.EventID)
		}
		seen[ev.EventID] = true
	}
	types := h.eventTypes(sessionID)
	for _, want := range []string{"session.incarnation.created", "session.state.changed", "command.completed"} {
		if !hasString(types, want) {
			t.Fatalf("missing start event %s in %v", want, types)
		}
	}

	// Plain prompt completes asynchronously and converges to waiting_input.
	res, env := h.sendPrompt(h.owner, sessionID, "hello")
	if res.Status != domain.CommandAccepted {
		t.Fatalf("prompt response status = %s, want accepted", res.Status)
	}
	h.waitIdle()
	term := h.commandResult(env.CommandID)
	if term.Status != domain.CommandCompleted || term.Outcome != domain.OutcomeCompleted {
		t.Fatalf("prompt terminal result: %+v", term)
	}
	if got := resultField(t, term, "assistant"); got != "hello-assistant" {
		t.Fatalf("assistant result = %v", got)
	}
	if got := resultField(t, term, "state"); got != domain.IncarnationWaitingInput {
		t.Fatalf("result state = %v", got)
	}
	v = h.view(sessionID)
	if v.State != domain.IncarnationWaitingInput || v.Epoch != 1 || v.IncarnationID != incID {
		t.Fatalf("session view after plain prompt: %+v", v)
	}
	types = h.eventTypes(sessionID)
	for _, want := range []string{"command.accepted", "message.user", "message.assistant.completed", "session.state.changed", "command.completed"} {
		if !hasString(types, want) {
			t.Fatalf("missing prompt event %s in %v", want, types)
		}
	}
	if h.eventCountType(sessionID, "message.user") != 1 || h.eventCountType(sessionID, "message.assistant.completed") != 1 {
		t.Fatal("unexpected message event counts")
	}
	// Snapshot seq is consistent with the persisted event head.
	snap = h.snapshot(sessionID)
	if snap.SnapshotSeq != uint64(h.eventCount(sessionID)) || snap.Session.State != domain.IncarnationWaitingInput {
		t.Fatalf("snapshot after prompt: %+v events=%d", snap, h.eventCount(sessionID))
	}
	// Duplicate command returns the stored terminal result without new events.
	beforeEvents := h.eventCount(sessionID)
	dup := h.mustSubmit(env)
	if dup.Status != term.Status || dup.Outcome != term.Outcome || dup.CommandID != env.CommandID {
		t.Fatalf("duplicate prompt result: %+v vs %+v", dup, term)
	}
	if h.eventCount(sessionID) != beforeEvents {
		t.Fatalf("duplicate prompt appended events: %d -> %d", beforeEvents, h.eventCount(sessionID))
	}
	// ListApprovals returns empty non-nil slice for a session without approvals.
	if list := h.approvals(sessionID); list == nil || len(list) != 0 {
		t.Fatalf("approvals for plain session: %#v", list)
	}
	// Unknown ids return not_found.
	if _, err := h.node.GetSession(context.Background(), h.ownerRead(domain.RequestKindSession, "ses_missing"), "ses_missing"); err == nil {
		t.Fatal("missing session returned")
	} else {
		requireCode(t, err, domain.CodeNotFound)
	}
	if _, err := h.node.GetCommandResult(context.Background(), h.ownerRead(domain.RequestKindCommandResult, "cmd_missing"), "cmd_missing"); err == nil {
		t.Fatal("missing command returned")
	} else {
		requireCode(t, err, domain.CodeNotFound)
	}
	if _, err := h.node.ListApprovals(context.Background(), h.ownerRead(domain.RequestKindListApprovals, "ses_missing"), "ses_missing"); err == nil {
		t.Fatal("missing session approvals returned")
	} else {
		requireCode(t, err, domain.CodeNotFound)
	}
	if _, err := h.node.GetSnapshot(context.Background(), h.ownerRead(domain.RequestKindSnapshot, "ses_missing"), "ses_missing", "ses_missing"); err == nil {
		t.Fatal("missing session snapshot returned")
	} else {
		requireCode(t, err, domain.CodeNotFound)
	}
}

func TestIncarnationTransitionMatrixExhaustive(t *testing.T) {
	allowed := map[string]map[string]bool{
		domain.IncarnationCreated: {
			domain.IncarnationRunning: true, domain.IncarnationFailed: true,
		},
		domain.IncarnationRunning: {
			domain.IncarnationWaitingInput: true, domain.IncarnationWaitingApproval: true,
			domain.IncarnationPaused: true, domain.IncarnationExited: true, domain.IncarnationFailed: true,
		},
		domain.IncarnationWaitingInput: {
			domain.IncarnationRunning: true, domain.IncarnationPaused: true,
			domain.IncarnationExited: true, domain.IncarnationFailed: true,
		},
		domain.IncarnationWaitingApproval: {
			domain.IncarnationRunning: true, domain.IncarnationWaitingInput: true,
			domain.IncarnationPaused: true, domain.IncarnationExited: true, domain.IncarnationFailed: true,
		},
		domain.IncarnationPaused: {
			domain.IncarnationRunning: true, domain.IncarnationExited: true, domain.IncarnationFailed: true,
		},
		domain.IncarnationExited: {},
		domain.IncarnationFailed: {},
	}
	for _, from := range domain.IncarnationStates() {
		for _, to := range domain.IncarnationStates() {
			if got, want := domain.CanIncarnationTransition(from, to), allowed[from][to]; got != want {
				t.Fatalf("CanIncarnationTransition(%s,%s) = %v, want %v", from, to, got, want)
			}
		}
	}
	for _, terminal := range []string{domain.IncarnationExited, domain.IncarnationFailed} {
		if !domain.IsTerminalIncarnation(terminal) {
			t.Fatalf("%s not terminal", terminal)
		}
		for _, to := range domain.IncarnationStates() {
			if domain.CanIncarnationTransition(terminal, to) {
				t.Fatalf("terminal %s has outgoing edge to %s", terminal, to)
			}
		}
	}
}

func TestSessionStateMachineCommandFlows(t *testing.T) {
	h := newHarness(t)
	sessionID, inc1 := h.startPlainSession("ok")

	// running -> paused increments epoch, keeps incarnation.
	res := h.pause(sessionID)
	if res.Status != domain.CommandCompleted || resultField(t, res, "state") != domain.IncarnationPaused {
		t.Fatalf("pause result: %+v", res)
	}
	v := h.view(sessionID)
	if v.State != domain.IncarnationPaused || v.IncarnationID != inc1 || v.Epoch != 2 {
		t.Fatalf("view after pause: %+v", v)
	}
	// A new command carrying the old epoch is rejected stale_epoch without state change.
	oldEpochPayload := domain.EncodeSessionSendPromptPayload(domain.SessionSendPromptPayload{Text: "old epoch"})
	oldEnv := h.newCommand(h.owner, domain.CommandTypeSessionSend, sessionID, inc1,
		domain.CommandPreconditions{Epoch: 1, State: domain.IncarnationRunning}, oldEpochPayload)
	oldRes := h.mustReject(oldEnv, domain.CodeStaleEpoch)
	if oldRes.Status != domain.CommandRejected {
		t.Fatalf("old epoch result: %+v", oldRes)
	}
	if h.eventCountType(sessionID, "command.rejected") != 1 {
		t.Fatal("stale epoch rejection did not append command.rejected")
	}
	if v2 := h.view(sessionID); v2.State != domain.IncarnationPaused || v2.Epoch != 2 {
		t.Fatalf("old epoch command changed state: %+v", v2)
	}

	// paused -> running keeps incarnation_id and increments epoch.
	res = h.resume(sessionID)
	if res.Status != domain.CommandCompleted || resultField(t, res, "state") != domain.IncarnationRunning {
		t.Fatalf("resume result: %+v", res)
	}
	v = h.view(sessionID)
	if v.State != domain.IncarnationRunning || v.IncarnationID != inc1 || v.Epoch != 3 {
		t.Fatalf("view after resume paused: %+v", v)
	}

	// running -> waiting_input -> running -> paused -> resume -> stop(exited).
	_, _ = h.promptPlain(sessionID, "ping")
	v = h.view(sessionID)
	if v.State != domain.IncarnationWaitingInput || v.Epoch != 3 {
		t.Fatalf("view after plain prompt: %+v", v)
	}
	// resume from waiting_input is illegal.
	v = h.view(sessionID)
	resumeEnv := h.newCommand(h.owner, domain.CommandTypeSessionResume, sessionID, inc1,
		domain.CommandPreconditions{Epoch: v.Epoch, State: v.State}, domain.EncodeSessionResumePayload())
	h.mustReject(resumeEnv, domain.CodeInvalidState)

	if r := h.pause(sessionID); r.Status != domain.CommandCompleted {
		t.Fatalf("pause from waiting_input: %+v", r)
	}
	if r := h.resume(sessionID); r.Status != domain.CommandCompleted {
		t.Fatalf("resume from paused: %+v", r)
	}
	if r := h.stop(sessionID, ""); r.Status != domain.CommandCompleted || resultField(t, r, "state") != domain.IncarnationExited {
		t.Fatalf("stop: %+v", r)
	}
	v = h.view(sessionID)
	if v.State != domain.IncarnationExited || v.IncarnationID != inc1 || v.Epoch != 5 {
		t.Fatalf("view after stop: %+v", v)
	}
	// Terminal state rejects pause/stop/send.
	pauseEnv := h.newCommand(h.owner, domain.CommandTypeSessionPause, sessionID, inc1,
		domain.CommandPreconditions{Epoch: v.Epoch, State: v.State}, domain.EncodeSessionPausePayload())
	h.mustReject(pauseEnv, domain.CodeInvalidState)
	stopEnv := h.newCommand(h.owner, domain.CommandTypeSessionStop, sessionID, inc1,
		domain.CommandPreconditions{Epoch: v.Epoch, State: v.State}, domain.EncodeSessionStopPayload(domain.SessionStopPayload{}))
	h.mustReject(stopEnv, domain.CodeInvalidState)
	sendEnv := h.newCommand(h.owner, domain.CommandTypeSessionSend, sessionID, inc1,
		domain.CommandPreconditions{Epoch: v.Epoch, State: v.State}, domain.EncodeSessionSendPromptPayload(domain.SessionSendPromptPayload{Text: "x"}))
	h.mustReject(sendEnv, domain.CodeInvalidState)

	// Resume from exited creates a new incarnation with higher epoch.
	res = h.resume(sessionID)
	if res.Status != domain.CommandCompleted {
		t.Fatalf("resume from exited: %+v", res)
	}
	v = h.view(sessionID)
	inc2 := v.IncarnationID
	if v.State != domain.IncarnationRunning || inc2 == inc1 || v.Epoch != 6 {
		t.Fatalf("view after resume exited: %+v", v)
	}
	// Old incarnation id is rejected.
	wrongInc := h.newCommand(h.owner, domain.CommandTypeSessionSend, sessionID, inc1,
		domain.CommandPreconditions{Epoch: v.Epoch, State: v.State}, domain.EncodeSessionSendPromptPayload(domain.SessionSendPromptPayload{Text: "x"}))
	h.mustReject(wrongInc, domain.CodeInvalidState)

	// stop(fail) -> failed; resume failed creates another incarnation.
	if r := h.stop(sessionID, "fail"); r.Status != domain.CommandCompleted || resultField(t, r, "state") != domain.IncarnationFailed {
		t.Fatalf("stop fail: %+v", r)
	}
	v = h.view(sessionID)
	if v.State != domain.IncarnationFailed || v.IncarnationID != inc2 || v.Epoch != 6 {
		t.Fatalf("view after failed: %+v", v)
	}
	if r := h.resume(sessionID); r.Status != domain.CommandCompleted {
		t.Fatalf("resume from failed: %+v", r)
	}
	v = h.view(sessionID)
	if v.State != domain.IncarnationRunning || v.IncarnationID == inc2 || v.Epoch != 7 {
		t.Fatalf("view after resume failed: %+v", v)
	}
	// resume from running is illegal.
	resumeRunning := h.newCommand(h.owner, domain.CommandTypeSessionResume, sessionID, v.IncarnationID,
		domain.CommandPreconditions{Epoch: v.Epoch, State: v.State}, domain.EncodeSessionResumePayload())
	h.mustReject(resumeRunning, domain.CodeInvalidState)
}

func TestPauseSupersedesAndStopCancelsPendingApprovals(t *testing.T) {
	h := newHarness(t)
	// Pause from waiting_approval supersedes pending approval and bumps epoch.
	sessionID, incID := h.startToolSession("tool-1", "Run demo action")
	approvalID, _ := h.promptTool(sessionID, "run")
	if r := h.pause(sessionID); r.Status != domain.CommandCompleted {
		t.Fatalf("pause waiting_approval: %+v", r)
	}
	v := h.view(sessionID)
	if v.State != domain.IncarnationPaused || v.Epoch != 2 || v.IncarnationID != incID {
		t.Fatalf("view after pause waiting_approval: %+v", v)
	}
	apprs := h.approvals(sessionID)
	if len(apprs) != 1 || apprs[0].Status != domain.ApprovalSuperseded || apprs[0].ResolvedAt == 0 {
		t.Fatalf("approvals after pause: %+v", apprs)
	}
	// Resolving the superseded approval rejects approval_not_pending.
	res, env := h.resolveApproval(h.owner, sessionID, approvalID, "approve")
	if res.Status != domain.CommandRejected || res.ReasonCode != domain.CodeApprovalNotPending {
		t.Fatalf("resolve superseded: %+v", res)
	}
	// Resolve command was recorded as rejected in the inbox.
	if got := h.commandResult(env.CommandID); got.Status != domain.CommandRejected || got.ReasonCode != domain.CodeApprovalNotPending {
		t.Fatalf("stored superseded resolve: %+v", got)
	}
	// pause from paused is illegal.
	if r := h.pause(sessionID); r.Status != domain.CommandRejected || r.ReasonCode != domain.CodeInvalidState {
		t.Fatalf("pause from paused: %+v", r)
	}

	// Stop from waiting_approval cancels pending approval.
	session2, _ := h.startToolSession("tool-2", "Stop action")
	appr2, _ := h.promptTool(session2, "run stop")
	if r := h.stop(session2, ""); r.Status != domain.CommandCompleted || resultField(t, r, "state") != domain.IncarnationExited {
		t.Fatalf("stop waiting_approval: %+v", r)
	}
	apprs2 := h.approvals(session2)
	if len(apprs2) != 1 || apprs2[0].Status != domain.ApprovalCancelled || apprs2[0].ResolvedAt == 0 {
		t.Fatalf("approvals after stop: %+v", apprs2)
	}
	res2, _ := h.resolveApproval(h.owner, session2, appr2, "approve")
	if res2.Status != domain.CommandRejected || res2.ReasonCode != domain.CodeApprovalNotPending {
		t.Fatalf("resolve cancelled: %+v", res2)
	}
}

func TestCommandPreconditionsAndPayloadValidation(t *testing.T) {
	h := newHarness(t)
	sessionID, incID := h.startPlainSession("ok")
	_, _ = h.promptPlain(sessionID, "hello")
	v := h.view(sessionID)
	if v.State != domain.IncarnationWaitingInput {
		t.Fatalf("expected waiting_input, got %s", v.State)
	}
	validPayload := domain.EncodeSessionSendPromptPayload(domain.SessionSendPromptPayload{Text: "next"})
	// Wrong epoch.
	env := h.newCommand(h.owner, domain.CommandTypeSessionSend, sessionID, incID,
		domain.CommandPreconditions{Epoch: v.Epoch + 1, State: v.State}, validPayload)
	h.mustReject(env, domain.CodeStaleEpoch)
	// Wrong state.
	env = h.newCommand(h.owner, domain.CommandTypeSessionSend, sessionID, incID,
		domain.CommandPreconditions{Epoch: v.Epoch, State: domain.IncarnationRunning}, validPayload)
	h.mustReject(env, domain.CodePreconditionFailed)
	// Wrong expected seq.
	env = h.newCommand(h.owner, domain.CommandTypeSessionSend, sessionID, incID,
		domain.CommandPreconditions{Epoch: v.Epoch, State: v.State, ExpectedSeq: 9999}, validPayload)
	h.mustReject(env, domain.CodePreconditionFailed)
	// Matching expected seq succeeds.
	seq := uint64(h.eventCount(sessionID))
	env = h.newCommand(h.owner, domain.CommandTypeSessionSend, sessionID, incID,
		domain.CommandPreconditions{Epoch: v.Epoch, State: v.State, ExpectedSeq: seq}, validPayload)
	if res := h.mustSubmit(env); res.Status != domain.CommandAccepted {
		t.Fatalf("expected_seq command: %+v", res)
	}
	h.waitIdle()
	// Missing session.
	env = h.newCommand(h.owner, domain.CommandTypeSessionSend, "ses_missing", "", domain.CommandPreconditions{}, validPayload)
	h.mustReject(env, domain.CodeNotFound)
	// Missing session_id on session command.
	env = h.newCommand(h.owner, domain.CommandTypeSessionSend, "", "", domain.CommandPreconditions{}, validPayload)
	h.mustReject(env, domain.CodeInvalidPayload)
	// Unknown command type.
	env = h.newCommand(h.owner, "session.fork", "", "", domain.CommandPreconditions{}, nil)
	h.mustReject(env, domain.CodeUnsupportedCapability)
	// Start with unsupported adapter.
	startPayload := domain.EncodeSessionStartPayload(domain.SessionStartPayload{Adapter: "real", Scenario: []byte(`{"mode":"plain"}`)})
	env = h.newCommand(h.owner, domain.CommandTypeSessionStart, "", "", domain.CommandPreconditions{}, startPayload)
	h.mustReject(env, domain.CodeUnsupportedCapability)
	// Start with malformed scenario JSON.
	startPayload = domain.EncodeSessionStartPayload(domain.SessionStartPayload{Adapter: "fake", Scenario: []byte(`{bad`)})
	env = h.newCommand(h.owner, domain.CommandTypeSessionStart, "", "", domain.CommandPreconditions{}, startPayload)
	h.mustReject(env, domain.CodeInvalidPayload)
	// Start with non-canonical payload bytes.
	env = h.newCommand(h.owner, domain.CommandTypeSessionStart, "", "", domain.CommandPreconditions{}, []byte("garbage"))
	h.mustReject(env, domain.CodeInvalidPayload)
	// Start with an existing session id is a precondition failure.
	startPayload = domain.EncodeSessionStartPayload(domain.SessionStartPayload{Adapter: "fake", Scenario: []byte(`{"mode":"plain"}`)})
	env = h.newCommand(h.owner, domain.CommandTypeSessionStart, sessionID, "", domain.CommandPreconditions{}, startPayload)
	h.mustReject(env, domain.CodePreconditionFailed)

	// Invalid payload bytes for each session command.
	v = h.view(sessionID)
	for _, typ := range []string{domain.CommandTypeSessionSend, domain.CommandTypeSessionPause, domain.CommandTypeSessionResume, domain.CommandTypeSessionStop} {
		env := h.newCommand(h.owner, typ, sessionID, v.IncarnationID,
			domain.CommandPreconditions{Epoch: v.Epoch, State: v.State}, []byte("not-canonical"))
		h.mustReject(env, domain.CodeInvalidPayload)
	}
}

func TestToolApprovalApproveFlowAndIdempotency(t *testing.T) {
	h := newHarness(t)
	sessionID, incID := h.startToolSession("tool-1", "Run demo action")
	res, env := h.sendPrompt(h.owner, sessionID, "please run")
	if res.Status != domain.CommandAccepted {
		t.Fatalf("send_prompt status = %s, want accepted", res.Status)
	}
	h.waitIdle()
	term := h.commandResult(env.CommandID)
	if term.Status != domain.CommandCompleted || term.Outcome != domain.OutcomeCompleted || term.ApprovalID == "" {
		t.Fatalf("tool prompt terminal result: %+v", term)
	}
	// Before approval: zero effects and no tool.started.
	if h.effects() != 0 || h.eventCountType(sessionID, "tool.started") != 0 {
		t.Fatalf("effects before approval = %d, tool.started = %d", h.effects(), h.eventCountType(sessionID, "tool.started"))
	}
	snap := h.snapshot(sessionID)
	if snap.Session.State != domain.IncarnationWaitingApproval || len(snap.PendingApprovals) != 1 {
		t.Fatalf("snapshot waiting approval: %+v", snap)
	}
	appr := snap.PendingApprovals[0]
	now := domain.NowMillis(h.clock)
	if appr.SessionID != sessionID || appr.IncarnationID != incID || appr.Epoch != 1 ||
		appr.ToolCallID != "tool-1" || appr.ActionKind != "shell" || appr.ActionSummary != "Run demo action" ||
		appr.Status != domain.ApprovalPending || appr.ExpiresAt != now+h.cfg.ApprovalTTL.Milliseconds() ||
		appr.CreatedAt != now || appr.ResolvedAt != 0 ||
		len(appr.AllowedDecisions) != 2 || appr.AllowedDecisions[0] != "approve" || appr.AllowedDecisions[1] != "deny" {
		t.Fatalf("approval view: %+v", appr)
	}
	if h.eventCountType(sessionID, "approval.requested") != 1 {
		t.Fatal("approval.requested missing")
	}
	list := h.approvals(sessionID)
	if len(list) != 1 || list[0].ApprovalID != appr.ApprovalID {
		t.Fatalf("ListApprovals: %+v", list)
	}

	// Resolve approve: decision accepted, execution queued, then async completion.
	resolveRes, resolveEnv := h.resolveApproval(h.owner, sessionID, appr.ApprovalID, "approve")
	if resolveRes.Status != domain.CommandAccepted || resolveRes.ApprovalID != appr.ApprovalID {
		t.Fatalf("approve response: %+v", resolveRes)
	}
	h.waitIdle()
	term = h.commandResult(resolveEnv.CommandID)
	if term.Status != domain.CommandCompleted || term.Outcome != domain.OutcomeCompleted {
		t.Fatalf("approve terminal result: %+v", term)
	}
	snap = h.snapshot(sessionID)
	if snap.Session.State != domain.IncarnationWaitingInput || len(snap.PendingApprovals) != 0 || snap.Session.Epoch != 1 {
		t.Fatalf("snapshot after approve: %+v", snap)
	}
	if h.effects() != 1 {
		t.Fatalf("effects after approve = %d, want 1", h.effects())
	}
	if h.eventCountType(sessionID, "approval.resolved") != 1 ||
		h.eventCountType(sessionID, "tool.started") != 1 ||
		h.eventCountType(sessionID, "tool.completed") != 1 {
		t.Fatalf("tool events: resolved=%d started=%d completed=%d",
			h.eventCountType(sessionID, "approval.resolved"),
			h.eventCountType(sessionID, "tool.started"),
			h.eventCountType(sessionID, "tool.completed"))
	}
	// Verify session state transitions include waiting_approval -> running -> waiting_input.
	evs := h.events(sessionID)
	transitions := [][2]string{}
	for _, ev := range evs {
		if ev.Type == "session.state.changed" {
			m := eventPayloadMap(t, ev)
			transitions = append(transitions, [2]string{m["from"].(string), m["to"].(string)})
		}
	}
	wantTransitions := [][2]string{
		{domain.IncarnationCreated, domain.IncarnationRunning},
		{domain.IncarnationRunning, domain.IncarnationWaitingApproval},
		{domain.IncarnationWaitingApproval, domain.IncarnationRunning},
		{domain.IncarnationRunning, domain.IncarnationWaitingInput},
	}
	if len(transitions) != len(wantTransitions) {
		t.Fatalf("state transitions = %v, want %v", transitions, wantTransitions)
	}
	for i := range wantTransitions {
		if transitions[i] != wantTransitions[i] {
			t.Fatalf("transition[%d] = %v, want %v", i, transitions[i], wantTransitions[i])
		}
	}
	// approval.resolved and tool.completed payloads carry executed/status fields.
	var sawToolCompleted bool
	for _, ev := range evs {
		if ev.Type == "tool.completed" {
			m := eventPayloadMap(t, ev)
			if m["executed"] != true || m["status"] != "completed" || m["effect_key"] == "" {
				t.Fatalf("tool.completed payload: %v", m)
			}
			sawToolCompleted = true
		}
	}
	if !sawToolCompleted {
		t.Fatal("no tool.completed event")
	}

	// Duplicate same command returns stored result without new effects/events.
	beforeEvents := h.eventCount(sessionID)
	dup := h.mustSubmit(resolveEnv)
	if dup.Status != term.Status || dup.Outcome != term.Outcome || dup.CommandID != resolveEnv.CommandID {
		t.Fatalf("duplicate resolve result: %+v vs %+v", dup, term)
	}
	if h.effects() != 1 || h.eventCount(sessionID) != beforeEvents || h.eventCountType(sessionID, "tool.started") != 1 {
		t.Fatal("duplicate resolve command re-executed")
	}
	// Same decision with a new command id is idempotent and does not re-execute.
	sameDecision, _ := h.resolveApproval(h.owner, sessionID, appr.ApprovalID, "approved")
	if sameDecision.Status != domain.CommandCompleted || sameDecision.Outcome != domain.OutcomeCompleted {
		t.Fatalf("idempotent approve response: %+v", sameDecision)
	}
	if resultField(t, sameDecision, "idempotent") != true || resultField(t, sameDecision, "execution_status") != "completed" {
		t.Fatalf("idempotent approve result json: %s", sameDecision.ResultJSON)
	}
	if h.effects() != 1 || h.eventCountType(sessionID, "tool.started") != 1 || h.eventCountType(sessionID, "approval.resolved") != 1 {
		t.Fatal("idempotent approve produced new effects or tool events")
	}
	// Opposite decision conflicts.
	conflict, _ := h.resolveApproval(h.owner, sessionID, appr.ApprovalID, "deny")
	if conflict.Status != domain.CommandRejected || conflict.ReasonCode != domain.CodeApprovalConflict {
		t.Fatalf("opposite decision: %+v", conflict)
	}
	// ListApprovals now exposes the resolved approval.
	list = h.approvals(sessionID)
	if len(list) != 1 || list[0].Status != domain.ApprovalApproved || list[0].ResolvedAt == 0 {
		t.Fatalf("approvals after approve: %+v", list)
	}
}

func TestToolApprovalDenyFlow(t *testing.T) {
	h := newHarness(t)
	sessionID, _ := h.startToolSession("tool-2", "Denied action")
	approvalID, _ := h.promptTool(sessionID, "run denied")
	res, env := h.resolveApproval(h.owner, sessionID, approvalID, "deny")
	if res.Status != domain.CommandCompleted || res.Outcome != domain.OutcomeCompleted {
		t.Fatalf("deny response: %+v", res)
	}
	v := h.view(sessionID)
	if v.State != domain.IncarnationWaitingInput || v.Epoch != 1 {
		t.Fatalf("view after deny: %+v", v)
	}
	list := h.approvals(sessionID)
	if len(list) != 1 || list[0].Status != domain.ApprovalDenied || list[0].ResolvedAt == 0 {
		t.Fatalf("approvals after deny: %+v", list)
	}
	if h.effects() != 0 || h.eventCountType(sessionID, "tool.started") != 0 || h.eventCountType(sessionID, "tool.completed") != 0 {
		t.Fatalf("deny produced effects/tool events: effects=%d started=%d completed=%d",
			h.effects(), h.eventCountType(sessionID, "tool.started"), h.eventCountType(sessionID, "tool.completed"))
	}
	if h.eventCountType(sessionID, "approval.resolved") != 1 {
		t.Fatal("deny did not append approval.resolved")
	}
	// Duplicate deny command returns stored result without new events.
	before := h.eventCount(sessionID)
	dup := h.mustSubmit(env)
	if dup.Status != domain.CommandCompleted || dup.Outcome != domain.OutcomeCompleted || h.eventCount(sessionID) != before {
		t.Fatalf("duplicate deny: %+v events %d -> %d", dup, before, h.eventCount(sessionID))
	}
	// Same decision new command id is idempotent.
	same, _ := h.resolveApproval(h.owner, sessionID, approvalID, "deny")
	if same.Status != domain.CommandCompleted || resultField(t, same, "idempotent") != true {
		t.Fatalf("idempotent deny: %+v json=%s", same, same.ResultJSON)
	}
	if h.effects() != 0 {
		t.Fatal("deny idempotency produced effect")
	}
	// Opposite decision conflicts.
	opp, _ := h.resolveApproval(h.owner, sessionID, approvalID, "approve")
	if opp.Status != domain.CommandRejected || opp.ReasonCode != domain.CodeApprovalConflict {
		t.Fatalf("approve after deny: %+v", opp)
	}
}

func TestToolApprovalExpiryByTrustedClock(t *testing.T) {
	h := newHarness(t)
	sessionID, _ := h.startToolSession("tool-3", "Expire action")
	approvalID, _ := h.promptTool(sessionID, "run expire")
	h.clock.Advance(h.cfg.ApprovalTTL + time.Millisecond)
	if err := h.node.RunMaintenance(context.Background()); err != nil {
		t.Fatalf("run maintenance: %v", err)
	}
	v := h.view(sessionID)
	if v.State != domain.IncarnationWaitingInput {
		t.Fatalf("state after approval expiry = %s", v.State)
	}
	list := h.approvals(sessionID)
	if len(list) != 1 || list[0].Status != domain.ApprovalExpired || list[0].ResolvedAt == 0 {
		t.Fatalf("approvals after expiry: %+v", list)
	}
	if h.effects() != 0 || h.eventCountType(sessionID, "tool.started") != 0 || h.eventCountType(sessionID, "tool.completed") != 0 {
		t.Fatal("expired approval produced effect or tool event")
	}
	res, _ := h.resolveApproval(h.owner, sessionID, approvalID, "approve")
	if res.Status != domain.CommandRejected || res.ReasonCode != domain.CodeApprovalExpired {
		t.Fatalf("resolve expired approval: %+v", res)
	}
}

func TestApprovalResolvePayloadTargetsAndErrors(t *testing.T) {
	h := newHarness(t)
	sessionID, incID := h.startToolSession("tool-4", "Payload checks")
	approvalID, _ := h.promptTool(sessionID, "run")
	v := h.view(sessionID)

	// Malformed payload -> invalid_payload.
	badPayload := h.newCommand(h.owner, domain.CommandTypeApprovalResolve, sessionID, incID,
		domain.CommandPreconditions{Epoch: v.Epoch, State: v.State}, []byte("garbage"))
	h.mustReject(badPayload, domain.CodeInvalidPayload)
	// Invalid decision -> invalid_payload.
	invalidDecision := domain.EncodeApprovalResolvePayload(domain.ApprovalResolvePayload{ApprovalID: approvalID, Decision: "maybe"})
	env := h.newCommand(h.owner, domain.CommandTypeApprovalResolve, sessionID, incID,
		domain.CommandPreconditions{Epoch: v.Epoch, State: v.State}, invalidDecision)
	h.mustReject(env, domain.CodeInvalidPayload)
	// Unknown approval -> not_found.
	missingPayload := domain.EncodeApprovalResolvePayload(domain.ApprovalResolvePayload{ApprovalID: "apr_missing", Decision: "approve"})
	env = h.newCommand(h.owner, domain.CommandTypeApprovalResolve, sessionID, incID,
		domain.CommandPreconditions{Epoch: v.Epoch, State: v.State}, missingPayload)
	h.mustReject(env, domain.CodeNotFound)
	// Wrong session for an existing approval -> invalid_state.
	otherSession, otherInc := h.startPlainSession("other")
	env = h.newCommand(h.owner, domain.CommandTypeApprovalResolve, otherSession, otherInc,
		domain.CommandPreconditions{Epoch: 1, State: domain.IncarnationRunning},
		domain.EncodeApprovalResolvePayload(domain.ApprovalResolvePayload{ApprovalID: approvalID, Decision: "approve"}))
	h.mustReject(env, domain.CodeInvalidState)
	// Precondition mismatch -> stale_epoch / precondition_failed.
	payload := domain.EncodeApprovalResolvePayload(domain.ApprovalResolvePayload{ApprovalID: approvalID, Decision: "approve"})
	env = h.newCommand(h.owner, domain.CommandTypeApprovalResolve, sessionID, incID,
		domain.CommandPreconditions{Epoch: v.Epoch + 1, State: v.State}, payload)
	h.mustReject(env, domain.CodeStaleEpoch)
	env = h.newCommand(h.owner, domain.CommandTypeApprovalResolve, sessionID, incID,
		domain.CommandPreconditions{Epoch: v.Epoch, State: domain.IncarnationRunning}, payload)
	h.mustReject(env, domain.CodePreconditionFailed)
	// Wrong target incarnation -> invalid_state.
	env = h.newCommand(h.owner, domain.CommandTypeApprovalResolve, sessionID, "inc_other",
		domain.CommandPreconditions{Epoch: v.Epoch, State: v.State}, payload)
	h.mustReject(env, domain.CodeInvalidState)
	// Approval still pending; effects zero.
	if h.effects() != 0 || h.approvals(sessionID)[0].Status != domain.ApprovalPending {
		t.Fatal("rejected resolve attempts mutated approval/effects")
	}

	// Resolve with only target node + approval id derives session/incarnation from the approval.
	noSessionPayload := domain.EncodeApprovalResolvePayload(domain.ApprovalResolvePayload{ApprovalID: approvalID, Decision: "approve"})
	env = domain.CommandEnvelope{
		SchemaVersion: 1, SpaceID: h.spaceID, CommandID: domain.NewID("cmd"),
		Type:     domain.CommandTypeApprovalResolve,
		Target:   domain.CommandTarget{NodeID: h.nodeID},
		Actor:    domain.CommandActor{Kind: "user", ID: h.owner.id, DeviceID: h.owner.id},
		IssuedAt: domain.NowMillis(h.clock), ExpiresAt: domain.NowMillis(h.clock) + 60_000,
		Payload: noSessionPayload, SignerID: h.owner.id,
	}
	env = h.sign(h.owner, env)
	res := h.mustSubmit(env)
	if res.Status != domain.CommandAccepted || res.SessionID != sessionID || res.IncarnationID != incID || res.ApprovalID != approvalID {
		t.Fatalf("resolve without session target: %+v", res)
	}
	h.waitIdle()
	term := h.commandResult(env.CommandID)
	if term.Status != domain.CommandCompleted || term.Outcome != domain.OutcomeCompleted {
		t.Fatalf("derived target resolve result: %+v", term)
	}
	if h.effects() != 1 || h.view(sessionID).State != domain.IncarnationWaitingInput {
		t.Fatalf("effects=%d state=%s", h.effects(), h.view(sessionID).State)
	}
}

func TestApprovalDuplicateToolCallIdSameContentAndConflict(t *testing.T) {
	h := newHarness(t)
	sessionID, _ := h.startToolSession("tool-1", "First action")
	approvalID, _ := h.promptTool(sessionID, "run")
	res, _ := h.resolveApproval(h.owner, sessionID, approvalID, "approve")
	if res.Status != domain.CommandAccepted {
		t.Fatalf("approve: %+v", res)
	}
	h.waitIdle()
	if h.effects() != 1 || h.view(sessionID).State != domain.IncarnationWaitingInput {
		t.Fatalf("after approve: effects=%d state=%s", h.effects(), h.view(sessionID).State)
	}
	// Same tool_call_id and same content under same epoch returns the original
	// approval and does not create a second request or execute again.
	_, env := h.sendPrompt(h.owner, sessionID, "run again")
	if env.CommandID == "" {
		t.Fatal("missing command")
	}
	h.waitIdle()
	term := h.commandResult(env.CommandID)
	if term.Status != domain.CommandCompleted || term.Outcome != domain.OutcomeCompleted || term.ApprovalID != approvalID {
		t.Fatalf("same content tool prompt result: %+v", term)
	}
	if got := resultField(t, term, "state"); got != domain.IncarnationWaitingInput {
		t.Fatalf("same content result state = %v", got)
	}
	if len(h.approvals(sessionID)) != 1 || h.effects() != 1 || h.view(sessionID).State != domain.IncarnationWaitingInput {
		t.Fatalf("same content mutated approvals/effects/state: approvals=%d effects=%d state=%s",
			len(h.approvals(sessionID)), h.effects(), h.view(sessionID).State)
	}
	// Changing the action content for the same tool_call_id under the same epoch
	// is rejected with approval_conflict and leaves the session waiting_input.
	changedScenario, _ := json.Marshal(map[string]any{
		"mode": "tool", "tool_call_id": "tool-1", "action_kind": "shell", "action_summary": "Changed action",
	})
	h.execDirect(`UPDATE sessions SET adapter_config = ? WHERE session_id = ?`, changedScenario, sessionID)
	_, conflictEnv := h.sendPrompt(h.owner, sessionID, "run changed")
	h.waitIdle()
	conflictTerm := h.commandResult(conflictEnv.CommandID)
	if conflictTerm.Status != domain.CommandFailed || conflictTerm.Outcome != domain.OutcomeFailed || conflictTerm.ReasonCode != domain.CodeApprovalConflict {
		t.Fatalf("approval conflict command result: %+v", conflictTerm)
	}
	if h.view(sessionID).State != domain.IncarnationWaitingInput || len(h.approvals(sessionID)) != 1 || h.effects() != 1 {
		t.Fatalf("approval conflict changed state: state=%s approvals=%d effects=%d",
			h.view(sessionID).State, len(h.approvals(sessionID)), h.effects())
	}
	if h.eventCountType(sessionID, "approval.requested") != 1 || h.eventCountType(sessionID, "tool.started") != 1 {
		t.Fatalf("approval conflict events: requested=%d started=%d",
			h.eventCountType(sessionID, "approval.requested"), h.eventCountType(sessionID, "tool.started"))
	}
}
