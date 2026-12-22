package runtime_test

import (
	"context"
	"database/sql"
	"encoding/json"
	"testing"
	"time"

	"github.com/lemonade-app/lemonade/internal/adapter"
	"github.com/lemonade-app/lemonade/internal/domain"
	"github.com/lemonade-app/lemonade/internal/runtime"
)

func wbReadBinding(t *testing.T, h *harness, sessionID string) domain.WorkspaceBinding {
	t.Helper()
	db, err := sql.Open("sqlite", h.dbPath())
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	var raw []byte
	if err := db.QueryRow(`SELECT workspace_binding FROM sessions WHERE session_id=?`, sessionID).Scan(&raw); err != nil {
		t.Fatal(err)
	}
	b, err := domain.DecodeWorkspaceBinding(raw)
	if err != nil {
		t.Fatalf("decode binding: %v", err)
	}
	return b
}

func wbWriteBinding(t *testing.T, h *harness, sessionID string, b domain.WorkspaceBinding) {
	t.Helper()
	raw, err := domain.EncodeWorkspaceBinding(b)
	if err != nil {
		t.Fatal(err)
	}
	h.execDirect(`UPDATE sessions SET workspace_binding=? WHERE session_id=?`, raw, sessionID)
}

func wbSetStatus(t *testing.T, h *harness, sessionID, status string) domain.WorkspaceBinding {
	t.Helper()
	b := wbReadBinding(t, h, sessionID)
	b.Status = status
	wbWriteBinding(t, h, sessionID, b)
	return b
}

func wbExecutionRef(t *testing.T, h *harness, sessionID string) domain.WorkspaceRef {
	t.Helper()
	db, err := sql.Open("sqlite", h.dbPath())
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	var raw []byte
	if err := db.QueryRow(`SELECT workspace_execution_ref FROM sessions WHERE session_id=?`, sessionID).Scan(&raw); err != nil {
		t.Fatal(err)
	}
	ref, err := domain.DecodeWorkspaceRef(raw)
	if err != nil {
		t.Fatalf("decode execution ref: %v", err)
	}
	return ref
}

func wbWriteExecutionRef(t *testing.T, h *harness, sessionID string, ref domain.WorkspaceRef) {
	t.Helper()
	raw, err := domain.EncodeWorkspaceRef(ref)
	if err != nil {
		t.Fatal(err)
	}
	h.execDirect(`UPDATE sessions SET workspace_execution_ref=? WHERE session_id=?`, raw, sessionID)
}

func wbPreconditions(v *runtime.SessionView, b domain.WorkspaceBinding) domain.CommandPreconditions {
	return domain.CommandPreconditions{
		Epoch: v.Epoch, State: v.State,
		WorkspaceGeneration: b.Generation, LeaseEpoch: b.LeaseEpoch,
	}
}

func wbDriverCalls(ad *managedTestAdapter) int {
	ad.mu.Lock()
	defer ad.mu.Unlock()
	return len(ad.prompts) + len(ad.resolves) + len(ad.stops) + len(ad.resumes) + len(ad.starts)
}

func TestStaleBindingFencesSendApprovalAndTakeoverBeforeDriver(t *testing.T) {
	caps := managedAllCaps()
	caps.Takeover = true
	ad := newManagedAdapter("fenced", caps)
	ad.promptFn = func(ctx context.Context, req adapter.PromptRequest) (adapter.PromptResult, error) {
		return adapter.PromptResult{Tool: &adapter.ToolRequest{ToolCallID: "wb-tool", ActionKind: "shell", ActionSummary: "stale", CanonicalAction: []byte(`{"cmd":"stale"}`)}}, nil
	}
	h := newHarnessWith(t, withAdapters(map[string]adapter.Adapter{"fenced": ad}))
	term := startManaged(t, h, "fenced", nil)
	sid := term.SessionID
	b := wbReadBinding(t, h, sid)
	approvalID, _ := h.promptTool(sid, "tool")
	v := h.view(sid)
	baseline := wbDriverCalls(ad)

	wbSetStatus(t, h, sid, domain.WorkspaceBindingStale)

	// send prompt
	sendPayload := domain.EncodeSessionSendPromptPayload(domain.SessionSendPromptPayload{Text: "stale-send"})
	sendEnv := h.newCommand(h.owner, domain.CommandTypeSessionSend, sid, v.IncarnationID,
		wbPreconditions(v, b), sendPayload)
	h.mustReject(sendEnv, domain.CodeWorkspaceStale)

	// approval resolve on a pending approval created before the stale mark
	resolvePayload := domain.EncodeApprovalResolvePayload(domain.ApprovalResolvePayload{ApprovalID: approvalID, Decision: "approve"})
	resolveEnv := h.newCommand(h.owner, domain.CommandTypeApprovalResolve, sid, v.IncarnationID,
		wbPreconditions(v, b), resolvePayload)
	h.mustReject(resolveEnv, domain.CodeWorkspaceStale)

	// takeover
	takeoverPayload := domain.EncodeSessionTakeoverPayload(domain.SessionTakeoverPayload{
		Adapter: "fenced", NativeSessionID: sid, ExpectedWorkspaceGeneration: b.Generation,
	})
	takeoverEnv := h.newCommand(h.owner, domain.CommandTypeSessionTakeover, sid, v.IncarnationID,
		wbPreconditions(v, b), takeoverPayload)
	h.mustReject(takeoverEnv, domain.CodeWorkspaceStale)

	if got := wbDriverCalls(ad); got != baseline {
		t.Fatalf("stale commands touched the driver: calls=%d baseline=%d", got, baseline)
	}
	if got := h.queryInt(`SELECT COUNT(*) FROM session_incarnations WHERE session_id=?`, sid); got != 1 {
		t.Fatalf("stale takeover created incarnations: %d", got)
	}
}

func TestGenerationMismatchRejectsOldCommandAndApproval(t *testing.T) {
	h := newHarness(t)
	sid, inc := h.startToolSession("wb-tool", "old generation")
	b := wbReadBinding(t, h, sid)
	approvalID, _ := h.promptTool(sid, "tool")
	v := h.view(sid)

	old := domain.CommandPreconditions{
		Epoch: v.Epoch, State: v.State,
		WorkspaceGeneration: b.Generation + 10, LeaseEpoch: b.LeaseEpoch,
	}
	sendEnv := h.newCommand(h.owner, domain.CommandTypeSessionSend, sid, inc, old,
		domain.EncodeSessionSendPromptPayload(domain.SessionSendPromptPayload{Text: "old"}))
	h.mustReject(sendEnv, domain.CodeWorkspaceDriftDetected)

	resolveEnv := h.newCommand(h.owner, domain.CommandTypeApprovalResolve, sid, inc, old,
		domain.EncodeApprovalResolvePayload(domain.ApprovalResolvePayload{ApprovalID: approvalID, Decision: "approve"}))
	h.mustReject(resolveEnv, domain.CodeWorkspaceDriftDetected)

	approvals := h.approvals(sid)
	if len(approvals) != 1 || approvals[0].ApprovalID != approvalID || approvals[0].Status != domain.ApprovalPending {
		t.Fatalf("old approval was mutated: %+v", approvals)
	}
}

func TestWorkspaceVerifyDoesNotRebindOrChangeCwd(t *testing.T) {
	h := newHarness(t)
	sid, _ := h.startPlainSession("verify")
	b := wbReadBinding(t, h, sid)
	refBefore := wbExecutionRef(t, h, sid)
	v := h.view(sid)

	verify := func(expected uint64) *runtime.CommandResult {
		env := h.newCommand(h.owner, domain.CommandTypeWorkspaceVerify, sid, v.IncarnationID,
			wbPreconditions(v, b), domain.EncodeWorkspaceVerifyPayload(domain.WorkspaceVerifyPayload{
				ExpectedGeneration: expected, Reason: "scheduled recheck",
			}))
		return h.mustSubmit(env)
	}

	clean := verify(b.Generation)
	if clean.Status != domain.CommandCompleted || clean.Outcome != domain.OutcomeCompleted {
		t.Fatalf("clean verify result=%+v", clean)
	}
	if got := wbReadBinding(t, h, sid); got.Generation != b.Generation || got.Status != domain.WorkspaceBindingBound {
		t.Fatalf("clean verify changed binding: %+v", got)
	}
	if !hasString(h.eventTypes(sid), "workspace.binding.verified") {
		t.Fatalf("missing verified event: %v", h.eventTypes(sid))
	}

	// Simulate a moved workspace by changing only the stored execution handle.
	moved := refBefore
	moved.CwdHandle = "moved-handle"
	wbWriteExecutionRef(t, h, sid, moved)
	drift := verify(b.Generation)
	if drift.Status != domain.CommandCompleted {
		t.Fatalf("drift verify result=%+v", drift)
	}
	after := wbReadBinding(t, h, sid)
	if after.Generation != b.Generation {
		t.Fatalf("verify auto-rebound generation: %d want %d", after.Generation, b.Generation)
	}
	if after.Status != domain.WorkspaceBindingStale {
		t.Fatalf("drift did not fence binding: %s", after.Status)
	}
	if got := wbExecutionRef(t, h, sid); got.CwdHandle != moved.CwdHandle {
		t.Fatalf("verify changed cwd handle: %q", got.CwdHandle)
	}
	types := h.eventTypes(sid)
	if !hasString(types, "workspace.binding.drift_detected") || !hasString(types, "workspace.binding.stale_marked") {
		t.Fatalf("missing drift events: %v", types)
	}
}

func TestRebindIncrementsGenerationAndInvalidatesOldCommands(t *testing.T) {
	ad := newManagedAdapter("rebind", managedAllCaps())
	h := newHarnessWith(t, withAdapters(map[string]adapter.Adapter{"rebind": ad}))
	term := startManaged(t, h, "rebind", nil)
	sid := term.SessionID
	before := wbReadBinding(t, h, sid)
	v := h.view(sid)
	baseline := wbDriverCalls(ad)

	rebindEnv := h.newCommand(h.owner, domain.CommandTypeSessionRebind, sid, v.IncarnationID,
		wbPreconditions(v, before), domain.EncodeSessionRebindWorkspacePayload(domain.SessionRebindWorkspacePayload{
			Mode: domain.RebindModeReuseCurrent, ExpectedGeneration: before.Generation,
			ConfirmRisk: domain.ConfirmRiskToken, Reason: "operator rebind",
		}))
	res := h.mustSubmit(rebindEnv)
	if res.Status != domain.CommandAccepted {
		t.Fatalf("rebind status=%s reason=%s", res.Status, res.ReasonCode)
	}
	h.waitIdle()
	term = h.commandResult(rebindEnv.CommandID)
	if term.Status != domain.CommandCompleted || term.Outcome != domain.OutcomeCompleted {
		t.Fatalf("rebind terminal=%+v", term)
	}
	after := wbReadBinding(t, h, sid)
	if after.Generation != before.Generation+1 || after.LeaseEpoch <= before.LeaseEpoch || after.RebindCount != 1 {
		t.Fatalf("rebind binding=%+v before=%+v", after, before)
	}
	if after.ControlEpoch <= before.ControlEpoch {
		t.Fatalf("rebind did not bump control epoch: %+v", after)
	}
	if got := wbDriverCalls(ad); got != baseline {
		t.Fatalf("rebind touched the driver: %d vs %d", got, baseline)
	}

	// Old generation is fenced after rebind; use the current epoch so the
	// generation mismatch is the only failing precondition.
	current := h.view(sid)
	oldEnv := h.newCommand(h.owner, domain.CommandTypeSessionSend, sid, v.IncarnationID,
		domain.CommandPreconditions{Epoch: current.Epoch, State: current.State, WorkspaceGeneration: before.Generation, LeaseEpoch: before.LeaseEpoch},
		domain.EncodeSessionSendPromptPayload(domain.SessionSendPromptPayload{Text: "old-after-rebind"}))
	h.mustReject(oldEnv, domain.CodeWorkspaceDriftDetected)

	if err := h.queryInt(`SELECT COUNT(*) FROM command_inbox WHERE command_id=?`, rebindEnv.CommandID); err != 1 {
		t.Fatalf("rebind command was not recorded")
	}
	if types := h.eventTypes(sid); !hasString(types, "workspace.binding.rebind.accepted") || !hasString(types, "workspace.binding.rebind.completed") {
		t.Fatalf("missing rebind events: %v", types)
	}
}

func TestRebindSupersedesPendingApprovals(t *testing.T) {
	h := newHarness(t)
	sid, inc := h.startToolSession("rebind-approval", "before rebind")
	approvalID, _ := h.promptTool(sid, "tool")
	b := wbReadBinding(t, h, sid)
	v := h.view(sid)

	env := h.newCommand(h.owner, domain.CommandTypeSessionRebind, sid, inc,
		wbPreconditions(v, b), domain.EncodeSessionRebindWorkspacePayload(domain.SessionRebindWorkspacePayload{
			Mode: domain.RebindModeReuseCurrent, ExpectedGeneration: b.Generation,
			ConfirmRisk: domain.ConfirmRiskToken, Reason: "clear approvals",
		}))
	if res := h.mustSubmit(env); res.Status != domain.CommandAccepted {
		t.Fatalf("rebind status=%s reason=%s", res.Status, res.ReasonCode)
	}
	h.waitIdle()
	for _, a := range h.approvals(sid) {
		if a.ApprovalID == approvalID && a.Status == domain.ApprovalPending {
			t.Fatalf("old approval still pending after rebind: %+v", a)
		}
	}
	current := h.view(sid)
	oldEnv := h.newCommand(h.owner, domain.CommandTypeApprovalResolve, sid, inc,
		domain.CommandPreconditions{Epoch: current.Epoch, State: current.State, WorkspaceGeneration: b.Generation},
		domain.EncodeApprovalResolvePayload(domain.ApprovalResolvePayload{ApprovalID: approvalID, Decision: "approve"}))
	h.mustReject(oldEnv, domain.CodeWorkspaceDriftDetected)
}

func TestNodeIsolatedRebindChangesExecutionHandleOnlyOnSuccess(t *testing.T) {
	ad := newManagedAdapter("isolated", managedAllCaps())
	h := newHarnessWith(t, withAdapters(map[string]adapter.Adapter{"isolated": ad}))
	term := startManaged(t, h, "isolated", nil)
	sid := term.SessionID
	before := wbReadBinding(t, h, sid)
	refBefore := wbExecutionRef(t, h, sid)
	v := h.view(sid)

	env := h.newCommand(h.owner, domain.CommandTypeSessionRebind, sid, v.IncarnationID,
		wbPreconditions(v, before), domain.EncodeSessionRebindWorkspacePayload(domain.SessionRebindWorkspacePayload{
			Mode: domain.RebindModeNodeIsolated, ExpectedGeneration: before.Generation,
			ConfirmRisk: domain.ConfirmRiskToken, Reason: "isolate node",
		}))
	h.mustSubmit(env)
	h.waitIdle()
	after := wbReadBinding(t, h, sid)
	refAfter := wbExecutionRef(t, h, sid)
	if after.Generation != before.Generation+1 {
		t.Fatalf("generation=%d want %d", after.Generation, before.Generation+1)
	}
	if refAfter.CwdHandle == refBefore.CwdHandle {
		t.Fatal("node_isolated rebind did not change the execution handle")
	}
	if refAfter.WorkspaceID == refBefore.WorkspaceID {
		t.Fatal("node_isolated rebind did not change the workspace id")
	}
}

func TestForkCopiesTranscriptAndArchivesOriginal(t *testing.T) {
	h := newHarness(t)
	sid, inc := h.startPlainSession("fork-source")
	_, _ = h.promptPlain(sid, "before fork")
	before := wbReadBinding(t, h, sid)
	v := h.view(sid)

	env := h.newCommand(h.owner, domain.CommandTypeSessionFork, sid, inc,
		wbPreconditions(v, before), domain.EncodeSessionForkPayload(domain.SessionForkPayload{
			ExpectedGeneration: before.Generation, Reason: "handoff",
		}))
	res := h.mustSubmit(env)
	if res.Status != domain.CommandCompleted || res.SessionID == "" || res.SessionID == sid {
		t.Fatalf("fork result=%+v", res)
	}
	newID := res.SessionID
	if got := wbReadBinding(t, h, sid); got.Status != domain.WorkspaceBindingArchived {
		t.Fatalf("original binding=%+v", got)
	}
	newBinding := wbReadBinding(t, h, newID)
	if newBinding.Status != domain.WorkspaceBindingBound || newBinding.Generation != 1 {
		t.Fatalf("forked binding=%+v", newBinding)
	}
	if h.eventCount(newID) < h.eventCount(sid) {
		t.Fatalf("transcript not copied: new=%d old=%d", h.eventCount(newID), h.eventCount(sid))
	}
	oldEnv := h.newCommand(h.owner, domain.CommandTypeSessionSend, sid, inc,
		domain.CommandPreconditions{Epoch: v.Epoch, State: v.State, WorkspaceGeneration: before.Generation},
		domain.EncodeSessionSendPromptPayload(domain.SessionSendPromptPayload{Text: "after fork"}))
	h.mustReject(oldEnv, domain.CodeWorkspaceStale)
	if !hasString(h.eventTypes(sid), "workspace.binding.forked") {
		t.Fatalf("missing forked event: %v", h.eventTypes(sid))
	}
}

func TestTakeoverDriftDoesNotStopProcessOrCreateIncarnation(t *testing.T) {
	caps := managedAllCaps()
	caps.Takeover = true
	ad := newManagedAdapter("takeover-drift", caps)
	h := newHarnessWith(t, withAdapters(map[string]adapter.Adapter{"takeover-drift": ad}))
	term := startManaged(t, h, "takeover-drift", nil)
	sid := term.SessionID
	v := h.view(sid)
	b := wbReadBinding(t, h, sid)
	incarnations := h.queryInt(`SELECT COUNT(*) FROM session_incarnations WHERE session_id=?`, sid)

	payload := domain.EncodeSessionTakeoverPayload(domain.SessionTakeoverPayload{
		Adapter: "takeover-drift", NativeSessionID: sid,
		ExpectedWorkspaceGeneration: b.Generation + 1, Reason: "drifted",
	})
	env := h.newCommand(h.owner, domain.CommandTypeSessionTakeover, sid, v.IncarnationID,
		wbPreconditions(v, b), payload)
	h.mustReject(env, domain.CodeWorkspaceDriftDetected)
	if len(ad.stops) != 0 || len(ad.resumes) != 0 {
		t.Fatalf("drifted takeover touched process: stops=%v resumes=%v", ad.stops, ad.resumes)
	}
	if got := h.queryInt(`SELECT COUNT(*) FROM session_incarnations WHERE session_id=?`, sid); got != incarnations {
		t.Fatalf("drifted takeover created incarnation: %d -> %d", incarnations, got)
	}
}

func TestWorkspaceBindingEventsReachableViaSubscription(t *testing.T) {
	h := newHarness(t)
	sid, inc := h.startPlainSession("events")
	b := wbReadBinding(t, h, sid)
	v := h.view(sid)
	rr := h.ownerRead(domain.RequestKindSubscribeEvents, sid)
	ch, cancel := subscribeCtx(t, h, rr, sid, uint64(h.eventCount(sid)))
	defer cancel()

	env := h.newCommand(h.owner, domain.CommandTypeWorkspaceVerify, sid, inc,
		wbPreconditions(v, b), domain.EncodeWorkspaceVerifyPayload(domain.WorkspaceVerifyPayload{
			ExpectedGeneration: b.Generation, Reason: "subscriber check",
		}))
	res := h.mustSubmit(env)
	if res.Status != domain.CommandCompleted {
		t.Fatalf("verify status=%s", res.Status)
	}
	head := uint64(h.eventCount(sid))
	frames := collectEventsUntil(t, ch, head, 2*time.Second)
	found := false
	for _, f := range frames {
		if f.Event == nil || f.Event.Type != "workspace.binding.verified" {
			continue
		}
		found = true
		var p map[string]any
		if err := json.Unmarshal(f.Event.Payload, &p); err != nil {
			t.Fatalf("event payload: %v", err)
		}
		if p["workspace_generation"] == nil || p["last_confirmed_at"] == nil || p["reason"] == nil {
			t.Fatalf("incomplete binding event payload: %v", p)
		}
	}
	if !found {
		t.Fatalf("subscriber did not see binding event: %+v", frames)
	}
}

func TestSetModelAndPermissionModeCapabilityGate(t *testing.T) {
	caps := managedAllCaps()
	caps.ModelSelect = true
	caps.PermissionSelect = false
	ad := newManagedAdapter("control", caps)
	h := newHarnessWith(t, withAdapters(map[string]adapter.Adapter{"control": ad}))
	term := startManaged(t, h, "control", nil)
	sid := term.SessionID
	v := h.view(sid)
	b := wbReadBinding(t, h, sid)
	baseline := wbDriverCalls(ad)

	modelEnv := h.newCommand(h.owner, domain.CommandTypeSessionSetModel, sid, v.IncarnationID,
		wbPreconditions(v, b), domain.EncodeSessionControlValuePayload(domain.SessionControlValuePayload{Value: "model-a"}))
	if res := h.mustSubmit(modelEnv); res.Status != domain.CommandCompleted {
		t.Fatalf("set_model status=%s reason=%s", res.Status, res.ReasonCode)
	}
	permEnv := h.newCommand(h.owner, domain.CommandTypeSessionSetPerm, sid, v.IncarnationID,
		wbPreconditions(v, b), domain.EncodeSessionControlValuePayload(domain.SessionControlValuePayload{Value: "strict"}))
	h.mustReject(permEnv, domain.CodeUnsupportedCapability)

	if got := wbDriverCalls(ad); got != baseline {
		t.Fatalf("control commands touched the driver: %d vs %d", got, baseline)
	}
}

func TestRebindRequiresExplicitRiskConfirmation(t *testing.T) {
	ad := newManagedAdapter("confirm", managedAllCaps())
	h := newHarnessWith(t, withAdapters(map[string]adapter.Adapter{"confirm": ad}))
	term := startManaged(t, h, "confirm", nil)
	sid := term.SessionID
	v := h.view(sid)
	b := wbReadBinding(t, h, sid)
	env := h.newCommand(h.owner, domain.CommandTypeSessionRebind, sid, v.IncarnationID,
		wbPreconditions(v, b), domain.EncodeSessionRebindWorkspacePayload(domain.SessionRebindWorkspacePayload{
			Mode: domain.RebindModeReuseCurrent, ExpectedGeneration: b.Generation,
		}))
	h.mustReject(env, domain.CodeWorkspaceRebindConflict)
	if got := wbReadBinding(t, h, sid); got.Status != domain.WorkspaceBindingBound {
		t.Fatalf("unconfirmed rebind changed binding: %+v", got)
	}
}
