package runtime_test

import (
	"context"
	"encoding/json"
	"sync"
	"testing"
	"time"

	"github.com/lemonade-app/lemonade/internal/adapter"
	"github.com/lemonade-app/lemonade/internal/domain"
	"github.com/lemonade-app/lemonade/internal/runtime"
)

func managedAllCaps() adapter.Capabilities {
	return adapter.Capabilities{
		SessionStart: true, SendPrompt: true, Pause: true, Resume: true, Stop: true,
		Interrupt: true, ApprovalInterception: true, HistoryDiscovery: true, Probe: true,
	}
}

type managedTestAdapter struct {
	name    string
	version string
	caps    adapter.Capabilities

	mu            sync.Mutex
	closed        bool
	starts        []string
	prompts       []adapter.PromptRequest
	resolves      []adapter.ApprovalDecisionRequest
	pauses        []string
	resumes       []adapter.ResumeRequest
	plainResumes  []bool
	stops         []string
	interrupts    []string
	restores      []string
	probeCalls    int
	discoverCalls int
	readCalls     []string

	startFn          func(ctx context.Context, sessionID string, scenario []byte) (adapter.StartResult, error)
	promptFn         func(ctx context.Context, req adapter.PromptRequest) (adapter.PromptResult, error)
	resolveFn        func(ctx context.Context, req adapter.ApprovalDecisionRequest) (adapter.PromptResult, error)
	pauseFn          func(ctx context.Context, sessionID string) error
	resumeFn         func(ctx context.Context, sessionID string, newIncarnation bool) error
	resumeSession    func(ctx context.Context, req adapter.ResumeRequest) error
	stopFn           func(ctx context.Context, sessionID string) error
	interruptFn      func(ctx context.Context, sessionID string) error
	restoreFn        func(ctx context.Context, sessionID, observedNativeID string, scenario []byte) (adapter.StartResult, error)
	probeFn          func(ctx context.Context) (adapter.ProbeResult, error)
	discoverFn       func(ctx context.Context) ([]adapter.ObservedSession, error)
	readFn           func(ctx context.Context, nativeSessionID string) (adapter.ObservedSessionDetail, error)
	transcriptPageFn func(ctx context.Context, req adapter.TranscriptPageRequest) (adapter.TranscriptPage, error)
}

func newManagedAdapter(name string, caps adapter.Capabilities) *managedTestAdapter {
	return &managedTestAdapter{name: name, version: "test-1.0.0", caps: caps}
}

func (a *managedTestAdapter) Name() string                       { return a.name }
func (a *managedTestAdapter) Version() string                    { return a.version }
func (a *managedTestAdapter) Capabilities() adapter.Capabilities { return a.caps }

func (a *managedTestAdapter) Descriptor() adapter.DriverDescriptor {
	return adapter.DriverDescriptor{
		DriverID: "test-" + a.name, AgentName: a.name, Protocol: "test",
		StaticCapabilities: a.caps, StaticCapabilityIDs: a.caps.List(),
		ControlMode: adapter.ControlManaged,
	}
}

func (a *managedTestAdapter) StartSession(ctx context.Context, sessionID string, scenario []byte) (adapter.StartResult, error) {
	a.mu.Lock()
	a.starts = append(a.starts, sessionID)
	fn := a.startFn
	a.mu.Unlock()
	if fn != nil {
		return fn(ctx, sessionID, scenario)
	}
	return adapter.StartResult{NativeSessionRef: a.name + ":" + sessionID, Capabilities: a.caps, ModelLabel: "model-" + a.name}, nil
}

func (a *managedTestAdapter) SendPrompt(ctx context.Context, req adapter.PromptRequest) (adapter.PromptResult, error) {
	a.mu.Lock()
	a.prompts = append(a.prompts, req)
	fn := a.promptFn
	a.mu.Unlock()
	if fn != nil {
		return fn(ctx, req)
	}
	return adapter.PromptResult{AssistantText: "assistant:" + req.Text}, nil
}

func (a *managedTestAdapter) Pause(ctx context.Context, sessionID string) error {
	a.mu.Lock()
	a.pauses = append(a.pauses, sessionID)
	fn := a.pauseFn
	a.mu.Unlock()
	if fn != nil {
		return fn(ctx, sessionID)
	}
	return nil
}

func (a *managedTestAdapter) Resume(ctx context.Context, sessionID string, newIncarnation bool) error {
	a.mu.Lock()
	a.plainResumes = append(a.plainResumes, newIncarnation)
	fn := a.resumeFn
	a.mu.Unlock()
	if fn != nil {
		return fn(ctx, sessionID, newIncarnation)
	}
	return nil
}

func (a *managedTestAdapter) ResumeSession(ctx context.Context, req adapter.ResumeRequest) error {
	a.mu.Lock()
	a.resumes = append(a.resumes, req)
	fn := a.resumeSession
	a.mu.Unlock()
	if fn != nil {
		return fn(ctx, req)
	}
	return nil
}

func (a *managedTestAdapter) Stop(ctx context.Context, sessionID string) error {
	a.mu.Lock()
	a.stops = append(a.stops, sessionID)
	fn := a.stopFn
	a.mu.Unlock()
	if fn != nil {
		return fn(ctx, sessionID)
	}
	return nil
}

func (a *managedTestAdapter) Interrupt(ctx context.Context, sessionID string) error {
	a.mu.Lock()
	a.interrupts = append(a.interrupts, sessionID)
	fn := a.interruptFn
	a.mu.Unlock()
	if fn != nil {
		return fn(ctx, sessionID)
	}
	return nil
}

func (a *managedTestAdapter) ResolveApproval(ctx context.Context, req adapter.ApprovalDecisionRequest) (adapter.PromptResult, error) {
	a.mu.Lock()
	a.resolves = append(a.resolves, req)
	fn := a.resolveFn
	a.mu.Unlock()
	if fn != nil {
		return fn(ctx, req)
	}
	return adapter.PromptResult{AssistantText: "resolved:" + req.Decision}, nil
}

func (a *managedTestAdapter) RestoreSession(ctx context.Context, sessionID, observedNativeID string, scenario []byte) (adapter.StartResult, error) {
	a.mu.Lock()
	a.restores = append(a.restores, observedNativeID)
	fn := a.restoreFn
	a.mu.Unlock()
	if fn != nil {
		return fn(ctx, sessionID, observedNativeID, scenario)
	}
	return adapter.StartResult{NativeSessionRef: a.name + ":" + observedNativeID, Capabilities: a.caps, ModelLabel: "restored-model"}, nil
}

func (a *managedTestAdapter) ReadTranscriptPage(ctx context.Context, req adapter.TranscriptPageRequest) (adapter.TranscriptPage, error) {
	a.mu.Lock()
	fn := a.transcriptPageFn
	a.mu.Unlock()
	if fn != nil {
		return fn(ctx, req)
	}
	return adapter.TranscriptPage{}, domain.Err(domain.CodeUnsupportedCapability)
}

func (a *managedTestAdapter) Probe(ctx context.Context) (adapter.ProbeResult, error) {
	a.mu.Lock()
	a.probeCalls++
	fn := a.probeFn
	a.mu.Unlock()
	if fn != nil {
		return fn(ctx)
	}
	return adapter.ProbeResult{
		Agent: a.name, Version: a.version, Installed: true, Available: true,
		Status: adapter.ProbeStatusAvailable, Capabilities: a.caps.List(),
		Models:         []adapter.ModelLabel{{ID: "model-" + a.name, DisplayName: "Model " + a.name, IsDefault: true}},
		ModelSelection: "cli_default",
	}, nil
}

func (a *managedTestAdapter) DiscoverObserved(ctx context.Context) ([]adapter.ObservedSession, error) {
	a.mu.Lock()
	a.discoverCalls++
	fn := a.discoverFn
	a.mu.Unlock()
	if fn != nil {
		return fn(ctx)
	}
	return []adapter.ObservedSession{}, nil
}

func (a *managedTestAdapter) ReadObserved(ctx context.Context, nativeSessionID string) (adapter.ObservedSessionDetail, error) {
	a.mu.Lock()
	a.readCalls = append(a.readCalls, nativeSessionID)
	fn := a.readFn
	a.mu.Unlock()
	if fn != nil {
		return fn(ctx, nativeSessionID)
	}
	return adapter.ObservedSessionDetail{}, domain.Err(domain.CodeNotFound)
}

func (a *managedTestAdapter) Close() error {
	a.mu.Lock()
	a.closed = true
	a.mu.Unlock()
	return nil
}

func (a *managedTestAdapter) isClosed() bool {
	a.mu.Lock()
	defer a.mu.Unlock()
	return a.closed
}

func (a *managedTestAdapter) promptTexts() []string {
	a.mu.Lock()
	defer a.mu.Unlock()
	out := make([]string, len(a.prompts))
	for i, p := range a.prompts {
		out[i] = p.Text
	}
	return out
}

func (a *managedTestAdapter) resolveCalls() []adapter.ApprovalDecisionRequest {
	a.mu.Lock()
	defer a.mu.Unlock()
	return append([]adapter.ApprovalDecisionRequest(nil), a.resolves...)
}

func (a *managedTestAdapter) resumeCalls() []adapter.ResumeRequest {
	a.mu.Lock()
	defer a.mu.Unlock()
	return append([]adapter.ResumeRequest(nil), a.resumes...)
}

func (a *managedTestAdapter) stopCalls() []string {
	a.mu.Lock()
	defer a.mu.Unlock()
	return append([]string(nil), a.stops...)
}

func (a *managedTestAdapter) interruptCalls() []string {
	a.mu.Lock()
	defer a.mu.Unlock()
	return append([]string(nil), a.interrupts...)
}

func (a *managedTestAdapter) restoreCalls() []string {
	a.mu.Lock()
	defer a.mu.Unlock()
	return append([]string(nil), a.restores...)
}

func (a *managedTestAdapter) pauseCalls() []string {
	a.mu.Lock()
	defer a.mu.Unlock()
	return append([]string(nil), a.pauses...)
}

func withAdapters(adapters map[string]adapter.Adapter) func(h *harness, cfg *runtime.Config) {
	return func(h *harness, cfg *runtime.Config) { cfg.Adapters = adapters }
}

func resultString(t *testing.T, res *runtime.CommandResult, key string) string {
	t.Helper()
	s, _ := resultField(t, res, key).(string)
	return s
}

func resultNumber(t *testing.T, res *runtime.CommandResult, key string) float64 {
	t.Helper()
	f, _ := resultField(t, res, key).(float64)
	return f
}

func resultBool(t *testing.T, res *runtime.CommandResult, key string) bool {
	t.Helper()
	b, _ := resultField(t, res, key).(bool)
	return b
}

func startManaged(t *testing.T, h *harness, adapterName string, scenario []byte) *runtime.CommandResult {
	t.Helper()
	payload := domain.EncodeSessionStartPayload(domain.SessionStartPayload{Adapter: adapterName, Scenario: scenario})
	env := h.newCommand(h.owner, domain.CommandTypeSessionStart, "", "", domain.CommandPreconditions{}, payload)
	res := h.mustSubmit(env)
	if res.Status == domain.CommandCompleted && res.Outcome == domain.OutcomeCompleted {
		return res
	}
	if res.Status != domain.CommandAccepted {
		t.Fatalf("managed session.start status=%s reason=%s, want accepted", res.Status, res.ReasonCode)
	}
	h.waitIdle()
	term := h.commandResult(env.CommandID)
	if term.Status != domain.CommandCompleted || term.Outcome != domain.OutcomeCompleted {
		t.Fatalf("managed session.start terminal=%+v", term)
	}
	return term
}

func submitManagedLifecycle(t *testing.T, h *harness, cmdType, sessionID string, payload []byte) (*runtime.CommandResult, domain.CommandEnvelope) {
	t.Helper()
	v := h.view(sessionID)
	env := h.newCommand(h.owner, cmdType, sessionID, v.IncarnationID,
		domain.CommandPreconditions{Epoch: v.Epoch, State: v.State}, payload)
	res := h.mustSubmit(env)
	if res.Status != domain.CommandAccepted {
		t.Fatalf("%s status=%s reason=%s, want accepted", cmdType, res.Status, res.ReasonCode)
	}
	h.waitIdle()
	return h.commandResult(env.CommandID), env
}

func resolveManaged(t *testing.T, h *harness, sessionID, approvalID, decision string) (*runtime.CommandResult, domain.CommandEnvelope) {
	t.Helper()
	res, env := h.resolveApproval(h.owner, sessionID, approvalID, decision)
	if res.Status != domain.CommandAccepted {
		t.Fatalf("approval.resolve status=%s reason=%s, want accepted", res.Status, res.ReasonCode)
	}
	h.waitIdle()
	return h.commandResult(env.CommandID), env
}

func submitManagedRestore(t *testing.T, h *harness, payload []byte, pre domain.CommandPreconditions, targetSession string) (*runtime.CommandResult, domain.CommandEnvelope) {
	t.Helper()
	env := h.newCommand(h.owner, domain.CommandTypeSessionRestore, targetSession, "", pre, payload)
	res := h.mustSubmit(env)
	if res.Status != domain.CommandAccepted {
		t.Fatalf("session.restore status=%s reason=%s, want accepted", res.Status, res.ReasonCode)
	}
	h.waitIdle()
	return h.commandResult(env.CommandID), env
}

func TestManagedAdapterStartCapabilitiesAndRegistry(t *testing.T) {
	ad := newManagedAdapter("managed", managedAllCaps())
	evil := newManagedAdapter("fake", managedAllCaps())
	noStart := newManagedAdapter("no-start", adapter.Capabilities{SendPrompt: true})
	minimal := newManagedAdapter("minimal", adapter.Capabilities{SessionStart: true})
	h := newHarnessWith(t, withAdapters(map[string]adapter.Adapter{
		"managed": ad, "fake": evil, "no-start": noStart, "minimal": minimal,
	}))

	term := startManaged(t, h, "managed", []byte(`{"mode":"plain"}`))
	sid, inc := term.SessionID, term.IncarnationID
	if sid == "" || inc == "" {
		t.Fatalf("managed start missing ids: %+v", term)
	}
	if got := resultString(t, term, "adapter"); got != "managed" {
		t.Fatalf("result adapter=%q", got)
	}
	if got := resultString(t, term, "model_label"); got != "model-managed" {
		t.Fatalf("result model_label=%q", got)
	}
	if got := resultString(t, term, "native_session_ref"); got != "managed:"+sid {
		t.Fatalf("result native_session_ref=%q", got)
	}
	if got := resultString(t, term, "state"); got != domain.IncarnationRunning {
		t.Fatalf("result state=%q", got)
	}
	if got := resultNumber(t, term, "epoch"); got != 1 {
		t.Fatalf("result epoch=%v", got)
	}
	caps, _ := resultField(t, term, "capabilities").([]any)
	if len(caps) != 9 {
		t.Fatalf("result capabilities=%v, want 9", caps)
	}
	v := h.view(sid)
	if v.Adapter != "managed" || v.ModelLabel != "model-managed" || v.ObservedSource != "" ||
		v.State != domain.IncarnationRunning || v.Epoch != 1 || v.IncarnationID != inc {
		t.Fatalf("view after managed start: %+v", v)
	}
	if len(v.Capabilities) != 9 || !hasString(v.Capabilities, adapter.CapSessionInterrupt) ||
		!hasString(v.Capabilities, adapter.CapHistoryDiscovery) || !hasString(v.Capabilities, adapter.CapProbe) {
		t.Fatalf("view capabilities=%v", v.Capabilities)
	}
	if len(ad.starts) != 1 || ad.starts[0] != sid {
		t.Fatalf("adapter starts=%v", ad.starts)
	}
	if h.effects() != 0 {
		t.Fatalf("fake_effects=%d after managed start", h.effects())
	}
	types := h.eventTypes(sid)
	for _, want := range []string{"session.incarnation.created", "session.state.changed", "command.accepted", "command.completed"} {
		found := false
		for _, typ := range types {
			if typ == want {
				found = true
				break
			}
		}
		if !found {
			t.Fatalf("events %v missing %s", types, want)
		}
	}
	for _, ev := range h.events(sid) {
		if ev.Type == "session.incarnation.created" {
			p := eventPayloadMap(t, ev)
			if p["adapter"] != "managed" || p["model_label"] != "model-managed" || p["native_session_ref"] != "managed:"+sid {
				t.Fatalf("incarnation.created payload=%v", p)
			}
		}
	}

	// Unknown adapter and adapter without session.start capability are rejected.
	payload := domain.EncodeSessionStartPayload(domain.SessionStartPayload{Adapter: "missing"})
	env := h.newCommand(h.owner, domain.CommandTypeSessionStart, "", "", domain.CommandPreconditions{}, payload)
	h.mustReject(env, domain.CodeUnsupportedCapability)
	payload = domain.EncodeSessionStartPayload(domain.SessionStartPayload{Adapter: "no-start"})
	env = h.newCommand(h.owner, domain.CommandTypeSessionStart, "", "", domain.CommandPreconditions{}, payload)
	h.mustReject(env, domain.CodeUnsupportedCapability)
	if h.queryInt(`SELECT COUNT(*) FROM sessions`) != 1 {
		t.Fatalf("rejected starts created session rows")
	}

	// Built-in fake cannot be overridden by a registered adapter named "fake".
	fakeTerm := startManaged(t, h, "fake", []byte(`{"mode":"plain"}`))
	fv := h.view(fakeTerm.SessionID)
	if fv.Adapter != "fake" || len(fv.Capabilities) != 6 || fv.ModelLabel != "" {
		t.Fatalf("fake view=%+v", fv)
	}
	if len(evil.starts) != 0 {
		t.Fatalf("registered fake adapter was used: %v", evil.starts)
	}

	// Capability gating uses the persisted incarnation capabilities.
	minTerm := startManaged(t, h, "minimal", nil)
	minView := h.view(minTerm.SessionID)
	if len(minView.Capabilities) != 1 || minView.Capabilities[0] != adapter.CapSessionStart {
		t.Fatalf("minimal caps=%v", minView.Capabilities)
	}
	promptPayload := domain.EncodeSessionSendPromptPayload(domain.SessionSendPromptPayload{Text: "hi"})
	env = h.newCommand(h.owner, domain.CommandTypeSessionSend, minTerm.SessionID, minView.IncarnationID,
		domain.CommandPreconditions{Epoch: minView.Epoch, State: minView.State}, promptPayload)
	h.mustReject(env, domain.CodeUnsupportedCapability)
	env = h.newCommand(h.owner, domain.CommandTypeSessionPause, minTerm.SessionID, minView.IncarnationID,
		domain.CommandPreconditions{Epoch: minView.Epoch, State: minView.State}, domain.EncodeSessionPausePayload())
	h.mustReject(env, domain.CodeUnsupportedCapability)
	env = h.newCommand(h.owner, domain.CommandTypeSessionInterrupt, minTerm.SessionID, minView.IncarnationID,
		domain.CommandPreconditions{Epoch: minView.Epoch, State: minView.State}, domain.EncodeSessionInterruptPayload())
	h.mustReject(env, domain.CodeUnsupportedCapability)

	noInterrupt := newManagedAdapter("no-interrupt", adapter.Capabilities{SessionStart: true, Interrupt: false, SendPrompt: true})
	h2 := newHarnessWith(t, withAdapters(map[string]adapter.Adapter{"no-interrupt": noInterrupt}))
	term2 := startManaged(t, h2, "no-interrupt", nil)
	v2 := h2.view(term2.SessionID)
	env = h2.newCommand(h2.owner, domain.CommandTypeSessionInterrupt, term2.SessionID, v2.IncarnationID,
		domain.CommandPreconditions{Epoch: v2.Epoch, State: v2.State}, domain.EncodeSessionInterruptPayload())
	h2.mustReject(env, domain.CodeUnsupportedCapability)
}

func TestManagedPromptApprovalFlows(t *testing.T) {
	canonical := func(name string) []byte {
		b, _ := json.Marshal(map[string]any{"method": "item/commandExecution/requestApproval", "params": map[string]any{"command": []string{name}}})
		return b
	}
	ad := newManagedAdapter("managed", managedAllCaps())
	ad.promptFn = func(ctx context.Context, req adapter.PromptRequest) (adapter.PromptResult, error) {
		switch req.Text {
		case "plain":
			return adapter.PromptResult{AssistantText: "plain-reply"}, nil
		case "tool":
			return adapter.PromptResult{Tool: &adapter.ToolRequest{
				ToolCallID: "tool-1", ActionKind: "command_execution", ActionSummary: "Run ls", CanonicalAction: canonical("ls"),
			}}, nil
		case "tool-deny":
			return adapter.PromptResult{Tool: &adapter.ToolRequest{
				ToolCallID: "tool-2", ActionKind: "command_execution", ActionSummary: "Run rm", CanonicalAction: canonical("rm"),
			}}, nil
		case "tool-invalid":
			return adapter.PromptResult{Tool: &adapter.ToolRequest{
				ToolCallID: "tool-3", ActionKind: "command_execution", ActionSummary: "Run pwd", CanonicalAction: canonical("pwd"),
			}}, nil
		case "tool-state":
			return adapter.PromptResult{Tool: &adapter.ToolRequest{
				ToolCallID: "tool-4", ActionKind: "command_execution", ActionSummary: "Run id", CanonicalAction: canonical("id"),
			}}, nil
		}
		return adapter.PromptResult{AssistantText: "unknown"}, nil
	}
	ad.resolveFn = func(ctx context.Context, req adapter.ApprovalDecisionRequest) (adapter.PromptResult, error) {
		if req.Decision == adapter.DecisionApprove {
			return adapter.PromptResult{AssistantText: "approved-reply"}, nil
		}
		return adapter.PromptResult{AssistantText: "denied-reply"}, nil
	}
	h := newHarnessWith(t, withAdapters(map[string]adapter.Adapter{"managed": ad}))

	term := startManaged(t, h, "managed", []byte(`{"mode":"plain"}`))
	sid, inc := term.SessionID, term.IncarnationID

	// Plain prompt: accepted, then assistant completes and returns to waiting_input.
	res, env := h.sendPrompt(h.owner, sid, "plain")
	if res.Status != domain.CommandAccepted {
		t.Fatalf("plain prompt status=%s reason=%s", res.Status, res.ReasonCode)
	}
	h.waitIdle()
	term = h.commandResult(env.CommandID)
	if term.Status != domain.CommandCompleted || term.Outcome != domain.OutcomeCompleted {
		t.Fatalf("plain prompt terminal=%+v", term)
	}
	if got := resultString(t, term, "assistant"); got != "plain-reply" {
		t.Fatalf("assistant=%q", got)
	}
	if got := resultString(t, term, "state"); got != domain.IncarnationWaitingInput {
		t.Fatalf("plain state=%q", got)
	}
	v := h.view(sid)
	if v.State != domain.IncarnationWaitingInput || v.Epoch != 1 {
		t.Fatalf("view after plain prompt: %+v", v)
	}
	if texts := ad.promptTexts(); len(texts) != 1 || texts[0] != "plain" {
		t.Fatalf("prompt calls=%v", texts)
	}
	if len(ad.prompts[0].Scenario) == 0 {
		t.Fatalf("prompt did not carry scenario: %+v", ad.prompts[0])
	}
	assistantPayloads := 0
	for _, ev := range h.events(sid) {
		if ev.Type == "message.user" {
			if p := eventPayloadMap(t, ev); p["text"] != "plain" {
				t.Fatalf("message.user payload=%v", p)
			}
		}
		if ev.Type == "message.assistant.completed" {
			assistantPayloads++
			if p := eventPayloadMap(t, ev); p["assistant"] != "plain-reply" {
				t.Fatalf("assistant payload=%v", p)
			}
		}
	}
	if assistantPayloads != 1 {
		t.Fatalf("assistant events=%d", assistantPayloads)
	}

	// Tool prompt: approval intercepted, waiting_approval, pending approval recorded.
	res, env = h.sendPrompt(h.owner, sid, "tool")
	if res.Status != domain.CommandAccepted {
		t.Fatalf("tool prompt status=%s reason=%s", res.Status, res.ReasonCode)
	}
	h.waitIdle()
	term = h.commandResult(env.CommandID)
	if term.Status != domain.CommandCompleted || term.Outcome != domain.OutcomeCompleted || term.ApprovalID == "" {
		t.Fatalf("tool prompt terminal=%+v", term)
	}
	approvalID := term.ApprovalID
	if got := resultString(t, term, "state"); got != domain.IncarnationWaitingApproval {
		t.Fatalf("tool state=%q", got)
	}
	if got := resultString(t, term, "tool_call_id"); got != "tool-1" {
		t.Fatalf("tool_call_id=%q", got)
	}
	v = h.view(sid)
	if v.State != domain.IncarnationWaitingApproval || v.Epoch != 1 || v.IncarnationID != inc {
		t.Fatalf("view after tool prompt: %+v", v)
	}
	snap := h.snapshot(sid)
	if len(snap.PendingApprovals) != 1 {
		t.Fatalf("pending approvals=%d", len(snap.PendingApprovals))
	}
	ap := snap.PendingApprovals[0]
	if ap.ApprovalID != approvalID || ap.ToolCallID != "tool-1" || ap.ActionKind != "command_execution" ||
		ap.ActionSummary != "Run ls" || ap.Status != domain.ApprovalPending || ap.Epoch != 1 ||
		!hasString(ap.AllowedDecisions, adapter.DecisionApprove) || !hasString(ap.AllowedDecisions, adapter.DecisionDeny) {
		t.Fatalf("pending approval=%+v", ap)
	}
	if h.eventCountType(sid, "approval.requested") != 1 {
		t.Fatalf("approval.requested count=%d", h.eventCountType(sid, "approval.requested"))
	}
	if h.effects() != 0 {
		t.Fatalf("fake_effects=%d after managed tool prompt", h.effects())
	}

	// Approve: accepted, adapter continues, assistant completes, waiting_input.
	term, _ = resolveManaged(t, h, sid, approvalID, "approve")
	if term.Status != domain.CommandCompleted || term.Outcome != domain.OutcomeCompleted {
		t.Fatalf("approve terminal=%+v", term)
	}
	if got := resultString(t, term, "assistant"); got != "approved-reply" {
		t.Fatalf("approve assistant=%q", got)
	}
	if got := resultString(t, term, "state"); got != domain.IncarnationWaitingInput {
		t.Fatalf("approve state=%q", got)
	}
	if got := resultString(t, term, "execution_status"); got != "completed" {
		t.Fatalf("approve execution_status=%q", got)
	}
	if got := resultString(t, term, "decision"); got != adapter.DecisionApprove {
		t.Fatalf("approve decision=%q", got)
	}
	execID := resultString(t, term, "execution_id")
	if execID == "" {
		t.Fatalf("approve missing execution_id")
	}
	v = h.view(sid)
	if v.State != domain.IncarnationWaitingInput || v.Epoch != 1 {
		t.Fatalf("view after approve: %+v", v)
	}
	if got := h.queryString(`SELECT status FROM approval_executions WHERE execution_id = ?`, execID); got != "completed" {
		t.Fatalf("execution status=%q", got)
	}
	resolves := ad.resolveCalls()
	if len(resolves) != 1 {
		t.Fatalf("resolve calls=%d", len(resolves))
	}
	if r := resolves[0]; r.ToolCallID != "tool-1" || r.Decision != adapter.DecisionApprove || r.SessionID != sid ||
		r.IncarnationID != inc || r.Epoch != 1 || r.NativeSessionRef != "managed:"+sid {
		t.Fatalf("resolve request=%+v", r)
	}
	if h.eventCountType(sid, "approval.resolved") != 1 || h.eventCountType(sid, "tool.started") != 1 ||
		h.eventCountType(sid, "tool.completed") != 1 || h.eventCountType(sid, "message.assistant.completed") != 2 {
		t.Fatalf("event counts after approve: resolved=%d started=%d completed=%d assistant=%d",
			h.eventCountType(sid, "approval.resolved"), h.eventCountType(sid, "tool.started"),
			h.eventCountType(sid, "tool.completed"), h.eventCountType(sid, "message.assistant.completed"))
	}
	for _, ev := range h.events(sid) {
		if ev.Type == "tool.completed" {
			p := eventPayloadMap(t, ev)
			if p["executed"] != true || p["tool_call_id"] != "tool-1" {
				t.Fatalf("tool.completed payload=%v", p)
			}
		}
	}
	if h.effects() != 0 {
		t.Fatalf("fake_effects=%d after approve", h.effects())
	}

	// Idempotent repeat of the same decision does not call the adapter again.
	res, env = h.resolveApproval(h.owner, sid, approvalID, "approve")
	if res.Status != domain.CommandCompleted || res.Outcome != domain.OutcomeCompleted {
		t.Fatalf("idempotent resolve=%+v", res)
	}
	if !resultBool(t, res, "idempotent") || resultString(t, res, "execution_status") != "completed" {
		t.Fatalf("idempotent result=%s", res.ResultJSON)
	}
	if len(ad.resolveCalls()) != 1 {
		t.Fatalf("idempotent resolve called adapter: %d", len(ad.resolveCalls()))
	}

	// Conflicting decision is rejected and leaves the resolved approval unchanged.
	res, env = h.resolveApproval(h.owner, sid, approvalID, "deny")
	if res.Status != domain.CommandRejected || res.ReasonCode != domain.CodeApprovalConflict {
		t.Fatalf("conflict resolve=%+v", res)
	}
	if len(ad.resolveCalls()) != 1 {
		t.Fatalf("conflict resolve called adapter: %d", len(ad.resolveCalls()))
	}
	if got := h.queryString(`SELECT status FROM approval_requests WHERE approval_id = ?`, approvalID); got != domain.ApprovalApproved {
		t.Fatalf("original approval status=%q", got)
	}

	// Deny flow: accepted, adapter continues, tool.completed executed=false, no tool.started.
	res, env = h.sendPrompt(h.owner, sid, "tool-deny")
	if res.Status != domain.CommandAccepted {
		t.Fatalf("tool-deny prompt status=%s reason=%s", res.Status, res.ReasonCode)
	}
	h.waitIdle()
	term = h.commandResult(env.CommandID)
	if term.Status != domain.CommandCompleted || term.ApprovalID == "" {
		t.Fatalf("tool-deny prompt terminal=%+v", term)
	}
	denyApproval := term.ApprovalID
	term, _ = resolveManaged(t, h, sid, denyApproval, "deny")
	if term.Status != domain.CommandCompleted || term.Outcome != domain.OutcomeCompleted {
		t.Fatalf("deny terminal=%+v", term)
	}
	if got := resultString(t, term, "assistant"); got != "denied-reply" {
		t.Fatalf("deny assistant=%q", got)
	}
	if got := resultString(t, term, "decision"); got != adapter.DecisionDeny {
		t.Fatalf("deny decision=%q", got)
	}
	if got := resultString(t, term, "state"); got != domain.IncarnationWaitingInput {
		t.Fatalf("deny state=%q", got)
	}
	denyExec := resultString(t, term, "execution_id")
	if got := h.queryString(`SELECT result_code FROM approval_executions WHERE execution_id = ?`, denyExec); got != "denied" {
		t.Fatalf("deny execution result_code=%q", got)
	}
	if h.eventCountType(sid, "tool.started") != 1 {
		t.Fatalf("deny added tool.started: %d", h.eventCountType(sid, "tool.started"))
	}
	if h.eventCountType(sid, "tool.completed") != 2 {
		t.Fatalf("deny tool.completed=%d", h.eventCountType(sid, "tool.completed"))
	}
	foundDenied := false
	for _, ev := range h.events(sid) {
		if ev.Type == "tool.completed" {
			p := eventPayloadMap(t, ev)
			if p["approval_id"] == denyApproval {
				foundDenied = true
				if p["executed"] != false || p["result_code"] != "denied" {
					t.Fatalf("deny tool.completed payload=%v", p)
				}
			}
		}
	}
	if !foundDenied {
		t.Fatalf("missing tool.completed for deny approval")
	}
	if h.effects() != 0 {
		t.Fatalf("fake_effects=%d after deny", h.effects())
	}
	if len(ad.resolveCalls()) != 2 || ad.resolveCalls()[1].Decision != adapter.DecisionDeny {
		t.Fatalf("resolve calls after deny=%+v", ad.resolveCalls())
	}

	// Invalid decision rejected, approval remains pending.
	res, env = h.sendPrompt(h.owner, sid, "tool-invalid")
	if res.Status != domain.CommandAccepted {
		t.Fatalf("tool-invalid prompt status=%s reason=%s", res.Status, res.ReasonCode)
	}
	h.waitIdle()
	term = h.commandResult(env.CommandID)
	invalidApproval := term.ApprovalID
	if invalidApproval == "" {
		t.Fatalf("tool-invalid prompt terminal=%+v", term)
	}
	res, env = h.resolveApproval(h.owner, sid, invalidApproval, "maybe")
	if res.Status != domain.CommandRejected || res.ReasonCode != domain.CodeInvalidPayload {
		t.Fatalf("invalid decision=%+v", res)
	}
	if got := h.queryString(`SELECT status FROM approval_requests WHERE approval_id = ?`, invalidApproval); got != domain.ApprovalPending {
		t.Fatalf("invalid decision changed approval status=%q", got)
	}
	if len(ad.resolveCalls()) != 2 {
		t.Fatalf("invalid decision called adapter: %d", len(ad.resolveCalls()))
	}

	// Stale epoch resolve is rejected before calling the adapter.
	v = h.view(sid)
	env = h.newCommand(h.owner, domain.CommandTypeApprovalResolve, sid, v.IncarnationID,
		domain.CommandPreconditions{Epoch: v.Epoch + 1, State: domain.IncarnationWaitingApproval},
		domain.EncodeApprovalResolvePayload(domain.ApprovalResolvePayload{ApprovalID: invalidApproval, Decision: "approve"}))
	h.mustReject(env, domain.CodeStaleEpoch)
	if len(ad.resolveCalls()) != 2 {
		t.Fatalf("stale epoch called adapter: %d", len(ad.resolveCalls()))
	}
	// Resolve in the wrong session state is rejected.
	v = h.view(sid)
	env = h.newCommand(h.owner, domain.CommandTypeApprovalResolve, sid, v.IncarnationID,
		domain.CommandPreconditions{Epoch: v.Epoch, State: domain.IncarnationRunning},
		domain.EncodeApprovalResolvePayload(domain.ApprovalResolvePayload{ApprovalID: invalidApproval, Decision: "approve"}))
	h.mustReject(env, domain.CodePreconditionFailed)
}

func TestManagedConsecutiveApprovals(t *testing.T) {
	ad := newManagedAdapter("managed", managedAllCaps())
	canonical := func(name string) []byte {
		b, _ := json.Marshal(map[string]any{"method": "item/commandExecution/requestApproval", "params": map[string]any{"command": []string{name}}})
		return b
	}
	ad.promptFn = func(ctx context.Context, req adapter.PromptRequest) (adapter.PromptResult, error) {
		switch req.Text {
		case "first":
			return adapter.PromptResult{Tool: &adapter.ToolRequest{ToolCallID: "t1", ActionKind: "command_execution", ActionSummary: "First", CanonicalAction: canonical("first")}}, nil
		case "second":
			return adapter.PromptResult{Tool: &adapter.ToolRequest{ToolCallID: "t2", ActionKind: "command_execution", ActionSummary: "Second", CanonicalAction: canonical("second")}}, nil
		}
		return adapter.PromptResult{AssistantText: "plain"}, nil
	}
	resolveCount := 0
	ad.resolveFn = func(ctx context.Context, req adapter.ApprovalDecisionRequest) (adapter.PromptResult, error) {
		resolveCount++
		if resolveCount == 1 {
			return adapter.PromptResult{Tool: &adapter.ToolRequest{ToolCallID: "t2", ActionKind: "command_execution", ActionSummary: "Second", CanonicalAction: canonical("second")}}, nil
		}
		return adapter.PromptResult{AssistantText: "done"}, nil
	}
	h := newHarnessWith(t, withAdapters(map[string]adapter.Adapter{"managed": ad}))
	term := startManaged(t, h, "managed", nil)
	sid := term.SessionID

	res, env := h.sendPrompt(h.owner, sid, "first")
	if res.Status != domain.CommandAccepted {
		t.Fatalf("first prompt status=%s", res.Status)
	}
	h.waitIdle()
	term = h.commandResult(env.CommandID)
	firstApproval := term.ApprovalID
	if firstApproval == "" || resultString(t, term, "state") != domain.IncarnationWaitingApproval {
		t.Fatalf("first prompt terminal=%+v", term)
	}
	term, _ = resolveManaged(t, h, sid, firstApproval, "approve")
	if term.Status != domain.CommandCompleted || term.Outcome != domain.OutcomeCompleted {
		t.Fatalf("first approve terminal=%+v", term)
	}
	secondApproval := term.ApprovalID
	if secondApproval == "" || secondApproval == firstApproval {
		t.Fatalf("second approval id=%q first=%q", secondApproval, firstApproval)
	}
	if got := resultString(t, term, "state"); got != domain.IncarnationWaitingApproval {
		t.Fatalf("consecutive state=%q", got)
	}
	if got := resultString(t, term, "tool_call_id"); got != "t2" {
		t.Fatalf("consecutive tool_call_id=%q", got)
	}
	if got := resultString(t, term, "execution_status"); got != "completed" {
		t.Fatalf("consecutive execution_status=%q", got)
	}
	v := h.view(sid)
	if v.State != domain.IncarnationWaitingApproval || v.Epoch != 1 {
		t.Fatalf("view after consecutive approval: %+v", v)
	}
	snap := h.snapshot(sid)
	if len(snap.PendingApprovals) != 1 || snap.PendingApprovals[0].ApprovalID != secondApproval ||
		snap.PendingApprovals[0].ToolCallID != "t2" {
		t.Fatalf("pending approvals after consecutive=%+v", snap.PendingApprovals)
	}
	if got := h.queryString(`SELECT status FROM approval_requests WHERE approval_id = ?`, firstApproval); got != domain.ApprovalApproved {
		t.Fatalf("first approval status=%q", got)
	}
	if h.eventCountType(sid, "approval.requested") != 2 || h.eventCountType(sid, "approval.resolved") != 1 ||
		h.eventCountType(sid, "tool.started") != 1 || h.eventCountType(sid, "tool.completed") != 1 {
		t.Fatalf("event counts after consecutive: requested=%d resolved=%d started=%d completed=%d",
			h.eventCountType(sid, "approval.requested"), h.eventCountType(sid, "approval.resolved"),
			h.eventCountType(sid, "tool.started"), h.eventCountType(sid, "tool.completed"))
	}

	term, _ = resolveManaged(t, h, sid, secondApproval, "approve")
	if term.Status != domain.CommandCompleted || resultString(t, term, "assistant") != "done" ||
		resultString(t, term, "state") != domain.IncarnationWaitingInput {
		t.Fatalf("second approve terminal=%+v", term)
	}
	if h.eventCountType(sid, "approval.requested") != 2 || h.eventCountType(sid, "approval.resolved") != 2 ||
		h.eventCountType(sid, "tool.started") != 2 || h.eventCountType(sid, "tool.completed") != 2 ||
		h.eventCountType(sid, "message.assistant.completed") != 1 {
		t.Fatalf("event counts after second approve")
	}
	if h.effects() != 0 {
		t.Fatalf("fake_effects=%d", h.effects())
	}
}

func TestManagedApprovalConflictAndAdapterErrors(t *testing.T) {
	t.Run("approval conflict on resolve", func(t *testing.T) {
		ad := newManagedAdapter("managed", managedAllCaps())
		ad.promptFn = func(ctx context.Context, req adapter.PromptRequest) (adapter.PromptResult, error) {
			return adapter.PromptResult{Tool: &adapter.ToolRequest{
				ToolCallID: "t1", ActionKind: "command_execution", ActionSummary: "Original",
				CanonicalAction: []byte(`{"method":"item/commandExecution/requestApproval","params":{"command":["a"]}}`),
			}}, nil
		}
		ad.resolveFn = func(ctx context.Context, req adapter.ApprovalDecisionRequest) (adapter.PromptResult, error) {
			return adapter.PromptResult{Tool: &adapter.ToolRequest{
				ToolCallID: "t1", ActionKind: "command_execution", ActionSummary: "Changed",
				CanonicalAction: []byte(`{"method":"item/commandExecution/requestApproval","params":{"command":["b"]}}`),
			}}, nil
		}
		h := newHarnessWith(t, withAdapters(map[string]adapter.Adapter{"managed": ad}))
		term := startManaged(t, h, "managed", nil)
		sid := term.SessionID
		res, env := h.sendPrompt(h.owner, sid, "tool")
		if res.Status != domain.CommandAccepted {
			t.Fatalf("prompt status=%s", res.Status)
		}
		h.waitIdle()
		term = h.commandResult(env.CommandID)
		approvalID := term.ApprovalID
		if approvalID == "" {
			t.Fatalf("prompt terminal=%+v", term)
		}
		term, _ = resolveManaged(t, h, sid, approvalID, "approve")
		if term.Status != domain.CommandFailed || term.ReasonCode != domain.CodeApprovalConflict {
			t.Fatalf("conflict terminal=%+v", term)
		}
		if got := h.queryInt(`SELECT COUNT(*) FROM approval_requests WHERE session_id = ?`, sid); got != 1 {
			t.Fatalf("approval count after conflict=%d", got)
		}
		if got := h.queryString(`SELECT status FROM approval_requests WHERE approval_id = ?`, approvalID); got != domain.ApprovalApproved {
			t.Fatalf("original approval status after conflict=%q", got)
		}
		if got := h.queryInt(`SELECT COUNT(*) FROM approval_requests WHERE status = ?`, domain.ApprovalPending); got != 0 {
			t.Fatalf("pending approvals after conflict=%d", got)
		}
		if h.effects() != 0 {
			t.Fatalf("fake_effects=%d", h.effects())
		}
	})

	t.Run("prompt adapter error keeps state", func(t *testing.T) {
		ad := newManagedAdapter("managed", managedAllCaps())
		ad.promptFn = func(ctx context.Context, req adapter.PromptRequest) (adapter.PromptResult, error) {
			return adapter.PromptResult{}, domain.Err(domain.CodeAgentUnavailable)
		}
		h := newHarnessWith(t, withAdapters(map[string]adapter.Adapter{"managed": ad}))
		term := startManaged(t, h, "managed", nil)
		sid := term.SessionID
		stateEvents := h.eventCountType(sid, "session.state.changed")
		res, env := h.sendPrompt(h.owner, sid, "boom")
		if res.Status != domain.CommandAccepted {
			t.Fatalf("prompt status=%s", res.Status)
		}
		h.waitIdle()
		term = h.commandResult(env.CommandID)
		if term.Status != domain.CommandFailed || term.Outcome != domain.OutcomeFailed || term.ReasonCode != domain.CodeAgentUnavailable {
			t.Fatalf("prompt error terminal=%+v", term)
		}
		v := h.view(sid)
		if v.State != domain.IncarnationRunning || v.Epoch != 1 {
			t.Fatalf("view after prompt error: %+v", v)
		}
		if h.eventCountType(sid, "session.state.changed") != stateEvents {
			t.Fatalf("prompt error changed state events")
		}
		if h.eventCountType(sid, "message.user") != 0 {
			t.Fatalf("prompt error wrote message.user")
		}
	})

	t.Run("approval adapter error fails session", func(t *testing.T) {
		ad := newManagedAdapter("managed", managedAllCaps())
		ad.promptFn = func(ctx context.Context, req adapter.PromptRequest) (adapter.PromptResult, error) {
			return adapter.PromptResult{Tool: &adapter.ToolRequest{
				ToolCallID: "t1", ActionKind: "command_execution", ActionSummary: "Run",
				CanonicalAction: []byte(`{"method":"item/commandExecution/requestApproval","params":{"command":["a"]}}`),
			}}, nil
		}
		ad.resolveFn = func(ctx context.Context, req adapter.ApprovalDecisionRequest) (adapter.PromptResult, error) {
			return adapter.PromptResult{}, domain.Err(domain.CodeAgentProtocolError)
		}
		h := newHarnessWith(t, withAdapters(map[string]adapter.Adapter{"managed": ad}))
		term := startManaged(t, h, "managed", nil)
		sid := term.SessionID
		res, env := h.sendPrompt(h.owner, sid, "tool")
		if res.Status != domain.CommandAccepted {
			t.Fatalf("prompt status=%s", res.Status)
		}
		h.waitIdle()
		term = h.commandResult(env.CommandID)
		approvalID := term.ApprovalID
		if approvalID == "" {
			t.Fatalf("prompt terminal=%+v", term)
		}
		term, _ = resolveManaged(t, h, sid, approvalID, "approve")
		if term.Status != domain.CommandFailed || term.ReasonCode != domain.CodeAgentProtocolError {
			t.Fatalf("approval error terminal=%+v", term)
		}
		v := h.view(sid)
		if v.State != domain.IncarnationFailed {
			t.Fatalf("view after approval error: %+v", v)
		}
		if got := h.queryString(`SELECT status FROM approval_executions WHERE approval_id = ?`, approvalID); got != "skipped" {
			t.Fatalf("execution status after approval error=%q", got)
		}
		if got := h.queryString(`SELECT result_code FROM approval_executions WHERE approval_id = ?`, approvalID); got != domain.CodeAgentProtocolError {
			t.Fatalf("execution result_code=%q", got)
		}
		if h.eventCountType(sid, "tool.started") != 0 || h.eventCountType(sid, "tool.completed") != 1 {
			t.Fatalf("tool events after approval error: started=%d completed=%d",
				h.eventCountType(sid, "tool.started"), h.eventCountType(sid, "tool.completed"))
		}
		for _, ev := range h.events(sid) {
			if ev.Type == "tool.completed" {
				p := eventPayloadMap(t, ev)
				if p["executed"] != false || p["result_code"] != domain.CodeAgentProtocolError {
					t.Fatalf("tool.completed payload after error=%v", p)
				}
			}
		}
		if h.effects() != 0 {
			t.Fatalf("fake_effects=%d", h.effects())
		}
	})

	t.Run("async approval interrupted by interrupt", func(t *testing.T) {
		ad := newManagedAdapter("managed", managedAllCaps())
		ad.promptFn = func(ctx context.Context, req adapter.PromptRequest) (adapter.PromptResult, error) {
			return adapter.PromptResult{Tool: &adapter.ToolRequest{
				ToolCallID: "t1", ActionKind: "command_execution", ActionSummary: "Run",
				CanonicalAction: []byte(`{"method":"item/commandExecution/requestApproval","params":{"command":["a"]}}`),
			}}, nil
		}
		started := make(chan struct{})
		release := make(chan struct{})
		var once sync.Once
		ad.resolveFn = func(ctx context.Context, req adapter.ApprovalDecisionRequest) (adapter.PromptResult, error) {
			once.Do(func() { close(started) })
			<-release
			return adapter.PromptResult{AssistantText: "late"}, nil
		}
		h := newHarnessWith(t, withAdapters(map[string]adapter.Adapter{"managed": ad}))
		term := startManaged(t, h, "managed", nil)
		sid := term.SessionID
		res, env := h.sendPrompt(h.owner, sid, "tool")
		if res.Status != domain.CommandAccepted {
			t.Fatalf("prompt status=%s", res.Status)
		}
		h.waitIdle()
		term = h.commandResult(env.CommandID)
		approvalID := term.ApprovalID
		if approvalID == "" {
			t.Fatalf("prompt terminal=%+v", term)
		}
		res, resolveEnv := h.resolveApproval(h.owner, sid, approvalID, "approve")
		if res.Status != domain.CommandAccepted {
			t.Fatalf("resolve status=%s reason=%s", res.Status, res.ReasonCode)
		}
		select {
		case <-started:
		case <-time.After(3 * time.Second):
			t.Fatal("adapter ResolveApproval was not called")
		}
		v := h.view(sid)
		if v.State != domain.IncarnationRunning || v.Epoch != 1 {
			t.Fatalf("view during async approval: %+v", v)
		}
		intEnv := h.newCommand(h.owner, domain.CommandTypeSessionInterrupt, sid, v.IncarnationID,
			domain.CommandPreconditions{Epoch: v.Epoch, State: v.State}, domain.EncodeSessionInterruptPayload())
		intRes := h.mustSubmit(intEnv)
		if intRes.Status != domain.CommandAccepted {
			t.Fatalf("interrupt status=%s reason=%s", intRes.Status, intRes.ReasonCode)
		}
		waitFor(t, 5*time.Second, "session waiting_input after interrupt", func() bool {
			cur, err := h.node.GetSession(context.Background(), h.ownerRead(domain.RequestKindSession, sid), sid)
			return err == nil && cur.State == domain.IncarnationWaitingInput && cur.Epoch == 2
		})
		close(release)
		h.waitIdle()
		term = h.commandResult(resolveEnv.CommandID)
		if term.Status != domain.CommandInterrupted || term.Outcome != domain.OutcomeInterrupted {
			t.Fatalf("interrupted resolve terminal=%+v", term)
		}
		if got := h.queryString(`SELECT status FROM approval_executions WHERE approval_id = ?`, approvalID); got != "interrupted" {
			t.Fatalf("execution status after interrupt=%q", got)
		}
		v = h.view(sid)
		if v.State != domain.IncarnationWaitingInput || v.Epoch != 2 {
			t.Fatalf("view after interrupted approval: %+v", v)
		}
		if h.eventCountType(sid, "tool.started") != 0 || h.eventCountType(sid, "message.assistant.completed") != 0 {
			t.Fatalf("interrupted approval wrote tool/assistant events")
		}
		intTerm := h.commandResult(intEnv.CommandID)
		if intTerm.Status != domain.CommandCompleted || resultString(t, intTerm, "state") != domain.IncarnationWaitingInput {
			t.Fatalf("interrupt terminal=%+v", intTerm)
		}
	})
}

func TestManagedLifecycleRestoreAndRecovery(t *testing.T) {
	ad := newManagedAdapter("managed", managedAllCaps())
	ad.promptFn = func(ctx context.Context, req adapter.PromptRequest) (adapter.PromptResult, error) {
		if req.Text == "tool" {
			return adapter.PromptResult{Tool: &adapter.ToolRequest{
				ToolCallID: "t1", ActionKind: "command_execution", ActionSummary: "Run",
				CanonicalAction: []byte(`{"method":"item/commandExecution/requestApproval","params":{"command":["a"]}}`),
			}}, nil
		}
		return adapter.PromptResult{AssistantText: "ok:" + req.Text}, nil
	}
	badRestore := newManagedAdapter("badrestore", adapter.Capabilities{SessionStart: true, Resume: true, HistoryDiscovery: true, Probe: true})
	badRestore.restoreFn = func(ctx context.Context, sessionID, observedNativeID string, scenario []byte) (adapter.StartResult, error) {
		return adapter.StartResult{}, domain.Err(domain.CodeNotFound)
	}
	noCapRestore := newManagedAdapter("nocaprestore", adapter.Capabilities{SessionStart: true, HistoryDiscovery: true, Probe: true})
	failing := newManagedAdapter("failing", managedAllCaps())
	failing.pauseFn = func(ctx context.Context, sessionID string) error {
		return domain.Err(domain.CodeAgentUnavailable)
	}
	failStart := newManagedAdapter("failstart", managedAllCaps())
	failStart.startFn = func(ctx context.Context, sessionID string, scenario []byte) (adapter.StartResult, error) {
		return adapter.StartResult{}, domain.Err(domain.CodeAgentUnavailable)
	}
	readonly := &readOnlyTestAdapter{name: "readonly", caps: adapter.Capabilities{HistoryDiscovery: true, Probe: true, Resume: true}}
	adapters := map[string]adapter.Adapter{
		"managed": ad, "badrestore": badRestore, "nocaprestore": noCapRestore,
		"failing": failing, "failstart": failStart, "readonly": readonly,
	}
	h := newHarnessWith(t, withAdapters(adapters))

	// Start, pause, resume from paused.
	term := startManaged(t, h, "managed", []byte(`{"mode":"plain"}`))
	sid := term.SessionID
	pauseTerm, _ := submitManagedLifecycle(t, h, domain.CommandTypeSessionPause, sid, domain.EncodeSessionPausePayload())
	if pauseTerm.Status != domain.CommandCompleted || resultString(t, pauseTerm, "state") != domain.IncarnationPaused ||
		resultNumber(t, pauseTerm, "epoch") != 2 {
		t.Fatalf("pause terminal=%+v", pauseTerm)
	}
	v := h.view(sid)
	if v.State != domain.IncarnationPaused || v.Epoch != 2 {
		t.Fatalf("view after pause: %+v", v)
	}
	if calls := ad.pauseCalls(); len(calls) != 1 || calls[0] != sid {
		t.Fatalf("pause calls=%v", calls)
	}
	resumeTerm, _ := submitManagedLifecycle(t, h, domain.CommandTypeSessionResume, sid, domain.EncodeSessionResumePayload())
	if resumeTerm.Status != domain.CommandCompleted || resultString(t, resumeTerm, "state") != domain.IncarnationRunning ||
		resultNumber(t, resumeTerm, "epoch") != 3 {
		t.Fatalf("resume paused terminal=%+v", resumeTerm)
	}
	v = h.view(sid)
	if v.State != domain.IncarnationRunning || v.Epoch != 3 {
		t.Fatalf("view after resume paused: %+v", v)
	}
	resumes := ad.resumeCalls()
	if len(resumes) != 1 || resumes[0].NewIncarnation || resumes[0].Epoch != 2 {
		t.Fatalf("resume calls=%+v", resumes)
	}
	if h.eventCountType(sid, "session.incarnation.created") != 1 {
		t.Fatalf("incarnation created after paused resume=%d", h.eventCountType(sid, "session.incarnation.created"))
	}

	// Stop cancels pending approvals and enters exited.
	res, env := h.sendPrompt(h.owner, sid, "tool")
	if res.Status != domain.CommandAccepted {
		t.Fatalf("tool prompt status=%s", res.Status)
	}
	h.waitIdle()
	term = h.commandResult(env.CommandID)
	cancelledApproval := term.ApprovalID
	if cancelledApproval == "" {
		t.Fatalf("tool prompt terminal=%+v", term)
	}
	stopTerm, _ := submitManagedLifecycle(t, h, domain.CommandTypeSessionStop, sid, domain.EncodeSessionStopPayload(domain.SessionStopPayload{Reason: "user"}))
	if stopTerm.Status != domain.CommandCompleted || resultString(t, stopTerm, "state") != domain.IncarnationExited {
		t.Fatalf("stop terminal=%+v", stopTerm)
	}
	v = h.view(sid)
	if v.State != domain.IncarnationExited || v.Epoch != 3 {
		t.Fatalf("view after stop: %+v", v)
	}
	if got := h.queryString(`SELECT status FROM approval_requests WHERE approval_id = ?`, cancelledApproval); got != domain.ApprovalCancelled {
		t.Fatalf("approval after stop=%q", got)
	}
	if calls := ad.stopCalls(); len(calls) != 1 || calls[0] != sid {
		t.Fatalf("stop calls=%v", calls)
	}

	// Resume from terminal creates a new incarnation.
	oldInc := v.IncarnationID
	term, _ = submitManagedLifecycle(t, h, domain.CommandTypeSessionResume, sid, domain.EncodeSessionResumePayload())
	if term.Status != domain.CommandCompleted || resultString(t, term, "state") != domain.IncarnationRunning ||
		resultNumber(t, term, "epoch") != 4 || term.IncarnationID == oldInc || term.IncarnationID == "" {
		t.Fatalf("resume terminal terminal=%+v oldInc=%s", term, oldInc)
	}
	v = h.view(sid)
	if v.State != domain.IncarnationRunning || v.Epoch != 4 || v.IncarnationID != term.IncarnationID {
		t.Fatalf("view after resume terminal: %+v", v)
	}
	resumes = ad.resumeCalls()
	if len(resumes) != 2 || !resumes[1].NewIncarnation || resumes[1].Epoch != 3 {
		t.Fatalf("resume calls after terminal=%+v", resumes)
	}
	if got := h.queryString(`SELECT state FROM session_incarnations WHERE incarnation_id = ?`, oldInc); got != domain.IncarnationExited {
		t.Fatalf("old incarnation state=%q", got)
	}
	if h.eventCountType(sid, "session.incarnation.created") != 2 {
		t.Fatalf("incarnation created after terminal resume=%d", h.eventCountType(sid, "session.incarnation.created"))
	}

	// Interrupt: waiting_approval -> waiting_input, epoch+1, pending approval cancelled.
	s2 := startManaged(t, h, "managed", nil)
	sid2 := s2.SessionID
	res, env = h.sendPrompt(h.owner, sid2, "tool")
	if res.Status != domain.CommandAccepted {
		t.Fatalf("s2 tool prompt status=%s", res.Status)
	}
	h.waitIdle()
	term = h.commandResult(env.CommandID)
	a2 := term.ApprovalID
	if a2 == "" {
		t.Fatalf("s2 tool prompt terminal=%+v", term)
	}
	intTerm, _ := submitManagedLifecycle(t, h, domain.CommandTypeSessionInterrupt, sid2, domain.EncodeSessionInterruptPayload())
	if intTerm.Status != domain.CommandCompleted || resultString(t, intTerm, "state") != domain.IncarnationWaitingInput ||
		resultNumber(t, intTerm, "epoch") != 2 {
		t.Fatalf("interrupt terminal=%+v", intTerm)
	}
	v2 := h.view(sid2)
	if v2.State != domain.IncarnationWaitingInput || v2.Epoch != 2 {
		t.Fatalf("view after interrupt: %+v", v2)
	}
	if got := h.queryString(`SELECT status FROM approval_requests WHERE approval_id = ?`, a2); got != domain.ApprovalCancelled {
		t.Fatalf("approval after interrupt=%q", got)
	}
	if calls := ad.interruptCalls(); len(calls) != 1 || calls[0] != sid2 {
		t.Fatalf("interrupt calls=%v", calls)
	}
	// Old epoch approval resolve is stale; current epoch resolve reports not pending.
	env = h.newCommand(h.owner, domain.CommandTypeApprovalResolve, sid2, s2.IncarnationID,
		domain.CommandPreconditions{Epoch: 1, State: domain.IncarnationWaitingApproval},
		domain.EncodeApprovalResolvePayload(domain.ApprovalResolvePayload{ApprovalID: a2, Decision: "approve"}))
	h.mustReject(env, domain.CodeStaleEpoch)
	env = h.newCommand(h.owner, domain.CommandTypeApprovalResolve, sid2, s2.IncarnationID,
		domain.CommandPreconditions{Epoch: 2, State: domain.IncarnationWaitingInput},
		domain.EncodeApprovalResolvePayload(domain.ApprovalResolvePayload{ApprovalID: a2, Decision: "approve"}))
	h.mustReject(env, domain.CodeApprovalNotPending)

	// Restore creates a managed session bound to the observed native session.
	sessionsBefore := h.queryInt(`SELECT COUNT(*) FROM sessions`)
	restorePayload := domain.EncodeSessionRestorePayload(domain.SessionRestorePayload{Adapter: "managed", NativeSessionID: "obs-42", Scenario: []byte(`{"cwd":"/tmp"}`)})
	restoreTerm, _ := submitManagedRestore(t, h, restorePayload, domain.CommandPreconditions{}, "")
	if restoreTerm.Status != domain.CommandCompleted || restoreTerm.Outcome != domain.OutcomeCompleted {
		t.Fatalf("restore terminal=%+v", restoreTerm)
	}
	if resultString(t, restoreTerm, "observed_source") != "managed:obs-42" ||
		resultString(t, restoreTerm, "model_label") != "restored-model" ||
		resultString(t, restoreTerm, "adapter") != "managed" ||
		resultString(t, restoreTerm, "native_session_ref") != "managed:obs-42" ||
		resultString(t, restoreTerm, "state") != domain.IncarnationRunning ||
		resultNumber(t, restoreTerm, "epoch") != 1 {
		t.Fatalf("restore result=%s", restoreTerm.ResultJSON)
	}
	rv := h.view(restoreTerm.SessionID)
	if rv.ObservedSource != "managed:obs-42" || rv.ModelLabel != "restored-model" || rv.Adapter != "managed" ||
		rv.State != domain.IncarnationRunning || rv.Epoch != 1 || rv.NativeSessionRef != "managed:obs-42" {
		t.Fatalf("restore view=%+v", rv)
	}
	if calls := ad.restoreCalls(); len(calls) != 1 || calls[0] != "obs-42" {
		t.Fatalf("restore calls=%v", calls)
	}
	if h.eventCountType(restoreTerm.SessionID, "session.incarnation.created") != 1 {
		t.Fatalf("restore missing incarnation.created event")
	}
	for _, ev := range h.events(restoreTerm.SessionID) {
		if ev.Type == "session.incarnation.created" {
			p := eventPayloadMap(t, ev)
			if p["observed_source"] != "managed:obs-42" || p["model_label"] != "restored-model" {
				t.Fatalf("restore incarnation payload=%v", p)
			}
		}
	}

	// Restore failures and validation.
	missingPayload := domain.EncodeSessionRestorePayload(domain.SessionRestorePayload{Adapter: "badrestore", NativeSessionID: "missing"})
	term, _ = submitManagedRestore(t, h, missingPayload, domain.CommandPreconditions{}, "")
	if term.Status != domain.CommandFailed || term.ReasonCode != domain.CodeNotFound {
		t.Fatalf("restore not_found terminal=%+v", term)
	}
	if h.queryInt(`SELECT COUNT(*) FROM sessions`) != sessionsBefore+1 {
		t.Fatalf("failed restore changed session count")
	}
	for _, tc := range []struct {
		name    string
		payload []byte
		pre     domain.CommandPreconditions
		target  string
		code    string
	}{
		{"unknown adapter", domain.EncodeSessionRestorePayload(domain.SessionRestorePayload{Adapter: "missing", NativeSessionID: "x"}), domain.CommandPreconditions{}, "", domain.CodeUnsupportedCapability},
		{"fake adapter", domain.EncodeSessionRestorePayload(domain.SessionRestorePayload{Adapter: "fake", NativeSessionID: "x"}), domain.CommandPreconditions{}, "", domain.CodeUnsupportedCapability},
		{"no restorer", domain.EncodeSessionRestorePayload(domain.SessionRestorePayload{Adapter: "readonly", NativeSessionID: "x"}), domain.CommandPreconditions{}, "", domain.CodeUnsupportedCapability},
		{"missing restore capability", domain.EncodeSessionRestorePayload(domain.SessionRestorePayload{Adapter: "nocaprestore", NativeSessionID: "x"}), domain.CommandPreconditions{}, "", domain.CodeUnsupportedCapability},
		{"empty adapter", domain.EncodeSessionRestorePayload(domain.SessionRestorePayload{NativeSessionID: "x"}), domain.CommandPreconditions{}, "", domain.CodeInvalidPayload},
		{"empty native", domain.EncodeSessionRestorePayload(domain.SessionRestorePayload{Adapter: "managed"}), domain.CommandPreconditions{}, "", domain.CodeInvalidPayload},
		{"target session", restorePayload, domain.CommandPreconditions{}, "ses_target", domain.CodeInvalidPayload},
		{"precondition epoch", restorePayload, domain.CommandPreconditions{Epoch: 1}, "", domain.CodePreconditionFailed},
	} {
		env := h.newCommand(h.owner, domain.CommandTypeSessionRestore, tc.target, "", tc.pre, tc.payload)
		res := h.mustSubmit(env)
		if res.Status != domain.CommandRejected || res.ReasonCode != tc.code {
			t.Fatalf("restore %s: status=%s reason=%s, want rejected/%s", tc.name, res.Status, res.ReasonCode, tc.code)
		}
	}
	// Lifecycle adapter failure does not migrate state.
	failTerm := startManaged(t, h, "failing", nil)
	fv := h.view(failTerm.SessionID)
	failPauseEnv := h.newCommand(h.owner, domain.CommandTypeSessionPause, failTerm.SessionID, fv.IncarnationID,
		domain.CommandPreconditions{Epoch: fv.Epoch, State: fv.State}, domain.EncodeSessionPausePayload())
	res = h.mustSubmit(failPauseEnv)
	if res.Status != domain.CommandAccepted {
		t.Fatalf("failing pause submit=%+v", res)
	}
	h.waitIdle()
	failPauseTerm := h.commandResult(failPauseEnv.CommandID)
	if failPauseTerm.Status != domain.CommandFailed || failPauseTerm.ReasonCode != domain.CodeAgentUnavailable {
		t.Fatalf("failing pause terminal=%+v", failPauseTerm)
	}
	fv = h.view(failTerm.SessionID)
	if fv.State != domain.IncarnationRunning || fv.Epoch != 1 {
		t.Fatalf("failing pause changed state: %+v", fv)
	}
	// Start failure leaves no session.
	failStartPayload := domain.EncodeSessionStartPayload(domain.SessionStartPayload{Adapter: "failstart"})
	fsEnv := h.newCommand(h.owner, domain.CommandTypeSessionStart, "", "", domain.CommandPreconditions{}, failStartPayload)
	res = h.mustSubmit(fsEnv)
	if res.Status != domain.CommandAccepted {
		t.Fatalf("failstart submit=%+v", res)
	}
	h.waitIdle()
	fsTerm := h.commandResult(fsEnv.CommandID)
	if fsTerm.Status != domain.CommandFailed || fsTerm.ReasonCode != domain.CodeAgentUnavailable {
		t.Fatalf("failstart terminal=%+v", fsTerm)
	}
	if got := h.queryInt(`SELECT COUNT(*) FROM sessions WHERE adapter = ?`, "failstart"); got != 0 {
		t.Fatalf("failstart session rows=%d", got)
	}

	// Prepare sessions across states for restart recovery.
	paused := startManaged(t, h, "managed", nil)
	submitManagedLifecycle(t, h, domain.CommandTypeSessionPause, paused.SessionID, domain.EncodeSessionPausePayload())
	exited := startManaged(t, h, "managed", nil)
	submitManagedLifecycle(t, h, domain.CommandTypeSessionStop, exited.SessionID, domain.EncodeSessionStopPayload(domain.SessionStopPayload{Reason: "user"}))
	waiting := startManaged(t, h, "managed", nil)
	res, env = h.sendPrompt(h.owner, waiting.SessionID, "tool")
	if res.Status != domain.CommandAccepted {
		t.Fatalf("waiting tool prompt status=%s", res.Status)
	}
	h.waitIdle()
	waitingTerm := h.commandResult(env.CommandID)
	waitingApproval := waitingTerm.ApprovalID
	if waitingApproval == "" {
		t.Fatalf("waiting tool prompt terminal=%+v", waitingTerm)
	}

	h.close()
	if !ad.isClosed() {
		t.Fatalf("Node.Close did not close io.Closer adapter")
	}
	ad2 := newManagedAdapter("managed", managedAllCaps())
	ad2.promptFn = ad.promptFn
	h.cfg.Adapters = map[string]adapter.Adapter{
		"managed": ad2, "badrestore": badRestore, "nocaprestore": noCapRestore,
		"failing": failing, "failstart": failStart, "readonly": readonly,
	}
	h.reopen()

	// Waiting approval becomes waiting_input with incremented epoch and superseded approval.
	v = h.view(waiting.SessionID)
	if v.State != domain.IncarnationWaitingInput || v.Epoch != 2 {
		t.Fatalf("waiting session after reopen=%+v", v)
	}
	if got := h.queryString(`SELECT status FROM approval_requests WHERE approval_id = ?`, waitingApproval); got != domain.ApprovalSuperseded {
		t.Fatalf("waiting approval after reopen=%q", got)
	}
	if got := h.queryInt(`SELECT COUNT(*) FROM approval_requests WHERE status = ?`, domain.ApprovalPending); got != 0 {
		t.Fatalf("pending approvals after reopen=%d", got)
	}
	// Paused and terminal sessions keep their state; running keeps running.
	if v := h.view(paused.SessionID); v.State != domain.IncarnationPaused || v.Epoch != 2 {
		t.Fatalf("paused after reopen=%+v", v)
	}
	if v := h.view(exited.SessionID); v.State != domain.IncarnationExited {
		t.Fatalf("exited after reopen=%+v", v)
	}
	if v := h.view(sid); v.State != domain.IncarnationRunning || v.Epoch != 4 {
		t.Fatalf("running after reopen=%+v", v)
	}
	// Lazy reconnect: send prompt on recovered waiting_input session works with the new adapter.
	res, env = h.sendPrompt(h.owner, waiting.SessionID, "after-restart")
	if res.Status != domain.CommandAccepted {
		t.Fatalf("post-restart prompt status=%s reason=%s", res.Status, res.ReasonCode)
	}
	h.waitIdle()
	term = h.commandResult(env.CommandID)
	if term.Status != domain.CommandCompleted || resultString(t, term, "assistant") != "ok:after-restart" ||
		resultString(t, term, "state") != domain.IncarnationWaitingInput {
		t.Fatalf("post-restart prompt terminal=%+v", term)
	}
	if texts := ad2.promptTexts(); len(texts) != 1 || texts[0] != "after-restart" {
		t.Fatalf("new adapter prompts=%v", texts)
	}
	// Resume paused session after reopen calls new adapter.
	resumeTerm, _ = submitManagedLifecycle(t, h, domain.CommandTypeSessionResume, paused.SessionID, domain.EncodeSessionResumePayload())
	if resumeTerm.Status != domain.CommandCompleted || resultString(t, resumeTerm, "state") != domain.IncarnationRunning {
		t.Fatalf("post-restart resume=%+v", resumeTerm)
	}
	if calls := ad2.resumeCalls(); len(calls) != 1 || calls[0].NewIncarnation {
		t.Fatalf("post-restart resume calls=%+v", calls)
	}
}

func TestObservedRuntimeAndReadAuthorization(t *testing.T) {
	alpha := newManagedAdapter("alpha", managedAllCaps())
	alpha.version = "1.2.3"
	alpha.discoverFn = func(ctx context.Context) ([]adapter.ObservedSession, error) {
		return []adapter.ObservedSession{
			{Adapter: "alpha", NativeSessionID: "native-2", Title: "Second", Summary: "s2", Cwd: "/work/2", Model: "alpha-model", UpdatedAt: 2000, EventCount: 3, Cursor: "alpha:native-2:3"},
			{Adapter: "alpha", NativeSessionID: "native-1", Title: "First", Summary: "s1", Cwd: "/work/1", Model: "alpha-model", UpdatedAt: 1000, EventCount: 2, Cursor: "alpha:native-1:2"},
		}, nil
	}
	alpha.readFn = func(ctx context.Context, native string) (adapter.ObservedSessionDetail, error) {
		if native != "native-1" {
			return adapter.ObservedSessionDetail{}, domain.Err(domain.CodeNotFound)
		}
		return adapter.ObservedSessionDetail{
			ObservedSession: adapter.ObservedSession{
				Adapter: "alpha", NativeSessionID: "native-1", Title: "First", Summary: "s1", Cwd: "/work/1",
				Model: "alpha-model", UpdatedAt: 1000, EventCount: 99, Cursor: "stale",
				ReadOnly: false, Capabilities: []string{"session.start"},
			},
			Events: []adapter.ObservedEvent{
				{Seq: 2, Kind: adapter.ObservedKindMessageAssistant, Role: "assistant", Text: "hi", OccurredAt: 1200, Cursor: "alpha:native-1:2"},
				{Seq: 1, Kind: adapter.ObservedKindMessageUser, Role: "user", Text: "hello", OccurredAt: 1100, Cursor: "alpha:native-1:1"},
			},
		}, nil
	}
	beta := newManagedAdapter("beta", adapter.Capabilities{HistoryDiscovery: true, Probe: true})
	beta.discoverFn = func(ctx context.Context) ([]adapter.ObservedSession, error) {
		return []adapter.ObservedSession{{NativeSessionID: "b-1", Title: "Beta one", UpdatedAt: 3000, EventCount: 1, Cursor: "beta:b-1:1"}}, nil
	}
	broken := newManagedAdapter("broken", adapter.Capabilities{HistoryDiscovery: true, Probe: true})
	broken.probeFn = func(ctx context.Context) (adapter.ProbeResult, error) {
		return adapter.ProbeResult{}, domain.Err(domain.CodeAgentUnavailable)
	}
	broken.discoverFn = func(ctx context.Context) ([]adapter.ObservedSession, error) {
		return nil, domain.Err(domain.CodeAgentProtocolError)
	}
	broken.readFn = func(ctx context.Context, native string) (adapter.ObservedSessionDetail, error) {
		return adapter.ObservedSessionDetail{}, domain.Err(domain.CodeInternal)
	}
	h := newHarnessWith(t, withAdapters(map[string]adapter.Adapter{
		"alpha": alpha, "beta": beta, "broken": broken, "fake": alpha,
	}))
	ctx := context.Background()

	// ListAgents: sorted, fake excluded, probe failure isolated.
	agents, err := h.node.ListAgents(ctx, h.ownerRead(domain.RequestKindListAgents, h.nodeID))
	if err != nil {
		t.Fatalf("ListAgents: %v", err)
	}
	if len(agents) != 3 || agents[0].Agent != "alpha" || agents[1].Agent != "beta" || agents[2].Agent != "broken" {
		t.Fatalf("agents=%+v", agents)
	}
	if agents[0].Status != adapter.ProbeStatusAvailable || agents[0].Version != "1.2.3" ||
		len(agents[0].Models) != 1 || agents[0].Models[0].ID != "model-alpha" || !agents[0].Models[0].IsDefault ||
		agents[0].ModelSelection != "cli_default" || len(agents[0].Capabilities) != 9 {
		t.Fatalf("alpha probe=%+v", agents[0])
	}
	if agents[1].Status != adapter.ProbeStatusAvailable || len(agents[1].Capabilities) != 2 {
		t.Fatalf("beta probe=%+v", agents[1])
	}
	if agents[2].Status != adapter.ProbeStatusUnavailable || agents[2].ReasonCode != adapter.ReasonProbeFailed ||
		agents[2].ModelSelection != "cli_default" {
		t.Fatalf("broken probe=%+v", agents[2])
	}
	if _, err := h.node.ListAgents(ctx, h.readRequest(h.viewer, domain.RequestKindListAgents, h.nodeID, time.Minute)); err != nil {
		t.Fatalf("viewer ListAgents denied: %v", err)
	}
	_, err = h.node.ListAgents(ctx, h.readRequest(h.revoked, domain.RequestKindListAgents, h.nodeID, time.Minute))
	requireCode(t, err, domain.CodeMembershipRevoked)
	_, err = h.node.ListAgents(ctx, h.readRequest(h.pending, domain.RequestKindListAgents, h.nodeID, time.Minute))
	requireCode(t, err, domain.CodeMembershipNotActive)
	_, err = h.node.ListAgents(ctx, h.readRequest(h.outOfScope, domain.RequestKindListAgents, h.nodeID, time.Minute))
	requireCode(t, err, domain.CodeNodeOutOfScope)
	expiredRR := h.readRequest(h.owner, domain.RequestKindListAgents, h.nodeID, time.Minute)
	expiredRR.IssuedAt -= 120000
	expiredRR.ExpiresAt -= 120000
	if err := domain.SignReadRequest(h.owner.priv, &expiredRR); err != nil {
		t.Fatalf("sign expired read request: %v", err)
	}
	_, err = h.node.ListAgents(ctx, expiredRR)
	requireCode(t, err, domain.CodeReadExpired)
	_, err = h.node.ListAgents(ctx, h.ownerRead(domain.RequestKindListObserved, h.nodeID))
	requireCode(t, err, domain.CodeInvalidReadRequest)
	_, err = h.node.ListAgents(ctx, h.ownerRead(domain.RequestKindListAgents, "node_other"))
	requireCode(t, err, domain.CodeInvalidReadRequest)

	// ListObservedSessions: merged, sorted, read-only invariants, errors isolated.
	list, err := h.node.ListObservedSessions(ctx, h.ownerRead(domain.RequestKindListObserved, h.nodeID), "")
	if err != nil {
		t.Fatalf("ListObservedSessions: %v", err)
	}
	if len(list.Sessions) != 3 {
		t.Fatalf("observed sessions=%+v", list.Sessions)
	}
	if list.Sessions[0].Adapter != "alpha" || list.Sessions[0].NativeSessionID != "native-1" ||
		list.Sessions[1].Adapter != "alpha" || list.Sessions[1].NativeSessionID != "native-2" ||
		list.Sessions[2].Adapter != "beta" || list.Sessions[2].NativeSessionID != "b-1" {
		t.Fatalf("observed order=%+v", list.Sessions)
	}
	for _, s := range list.Sessions {
		if !s.ReadOnly || len(s.Capabilities) != 0 {
			t.Fatalf("observed session not read-only: %+v", s)
		}
	}
	if !list.Sessions[0].RestoreSupported || list.Sessions[2].RestoreSupported {
		t.Fatalf("restore_supported alpha=%v beta=%v", list.Sessions[0].RestoreSupported, list.Sessions[2].RestoreSupported)
	}
	if len(list.Errors) != 1 || list.Errors[0].Agent != "broken" || list.Errors[0].ReasonCode != domain.CodeAgentProtocolError {
		t.Fatalf("observed errors=%+v", list.Errors)
	}
	// Adapter filter and unsupported filters.
	filtered, err := h.node.ListObservedSessions(ctx, h.readRequest(h.viewer, domain.RequestKindListObserved, h.nodeID, time.Minute), "beta")
	if err != nil {
		t.Fatalf("filtered ListObservedSessions: %v", err)
	}
	if len(filtered.Sessions) != 1 || filtered.Sessions[0].Adapter != "beta" || len(filtered.Errors) != 0 {
		t.Fatalf("filtered beta=%+v", filtered)
	}
	if filtered.Sessions[0].Cursor != "beta:b-1:1" {
		t.Fatalf("beta cursor=%q", filtered.Sessions[0].Cursor)
	}
	for _, filter := range []string{"fake", "unknown"} {
		out, err := h.node.ListObservedSessions(ctx, h.ownerRead(domain.RequestKindListObserved, h.nodeID), filter)
		if err != nil {
			t.Fatalf("filter %s error: %v", filter, err)
		}
		if len(out.Sessions) != 0 || len(out.Errors) != 1 || out.Errors[0].Agent != filter ||
			out.Errors[0].ReasonCode != domain.CodeUnsupportedCapability {
			t.Fatalf("filter %s=%+v", filter, out)
		}
	}
	_, err = h.node.ListObservedSessions(ctx, h.readRequest(h.revoked, domain.RequestKindListObserved, h.nodeID, time.Minute), "")
	requireCode(t, err, domain.CodeMembershipRevoked)

	// GetObservedSession: normalized events, read-only invariants, target checks.
	detail, err := h.node.GetObservedSession(ctx, h.ownerRead(domain.RequestKindObservedSession, "alpha:native-1"), "alpha", "native-1")
	if err != nil {
		t.Fatalf("GetObservedSession: %v", err)
	}
	if !detail.Session.ReadOnly || len(detail.Session.Capabilities) != 0 || !detail.Session.RestoreSupported {
		t.Fatalf("detail invariants=%+v", detail.Session)
	}
	if detail.Session.EventCount != 2 || detail.Session.Cursor != "alpha:native-1:2" {
		t.Fatalf("detail event_count=%d cursor=%q", detail.Session.EventCount, detail.Session.Cursor)
	}
	if len(detail.Events) != 2 || detail.Events[0].Seq != 1 || detail.Events[0].Kind != adapter.ObservedKindMessageUser ||
		detail.Events[1].Seq != 2 || detail.Events[1].Kind != adapter.ObservedKindMessageAssistant {
		t.Fatalf("detail events=%+v", detail.Events)
	}
	if _, err := h.node.GetObservedSession(ctx, h.readRequest(h.viewer, domain.RequestKindObservedSession, "alpha:native-1", time.Minute), "alpha", "native-1"); err != nil {
		t.Fatalf("viewer GetObservedSession denied: %v", err)
	}
	_, err = h.node.GetObservedSession(ctx, h.ownerRead(domain.RequestKindObservedSession, "alpha:native-1"), "alpha", "native-2")
	requireCode(t, err, domain.CodeInvalidReadRequest)
	_, err = h.node.GetObservedSession(ctx, h.ownerRead(domain.RequestKindObservedSession, "alpha:native-1"), "", "native-1")
	requireCode(t, err, domain.CodeInvalidReadRequest)
	_, err = h.node.GetObservedSession(ctx, h.ownerRead(domain.RequestKindObservedSession, "fake:native-1"), "fake", "native-1")
	requireCode(t, err, domain.CodeUnsupportedCapability)
	_, err = h.node.GetObservedSession(ctx, h.ownerRead(domain.RequestKindObservedSession, "unknown:native-1"), "unknown", "native-1")
	requireCode(t, err, domain.CodeUnsupportedCapability)
	_, err = h.node.GetObservedSession(ctx, h.ownerRead(domain.RequestKindObservedSession, "alpha:missing"), "alpha", "missing")
	requireCode(t, err, domain.CodeNotFound)
	_, err = h.node.GetObservedSession(ctx, h.ownerRead(domain.RequestKindObservedSession, "broken:x"), "broken", "x")
	requireCode(t, err, domain.CodeAgentUnavailable)
	_, err = h.node.GetObservedSession(ctx, h.readRequest(h.revoked, domain.RequestKindObservedSession, "alpha:native-1", time.Minute), "alpha", "native-1")
	requireCode(t, err, domain.CodeMembershipRevoked)

	// Observed sessions are not control targets and are not stored in sessions.
	sessionsBefore := h.queryInt(`SELECT COUNT(*) FROM sessions`)
	env := h.newCommand(h.owner, domain.CommandTypeSessionPause, "alpha:native-1", "", domain.CommandPreconditions{}, domain.EncodeSessionPausePayload())
	h.mustReject(env, domain.CodeNotFound)
	if h.queryInt(`SELECT COUNT(*) FROM sessions`) != sessionsBefore {
		t.Fatalf("observed control command created session row")
	}
	if h.queryInt(`SELECT COUNT(*) FROM sessions WHERE session_id = ?`, "alpha:native-1") != 0 {
		t.Fatalf("observed session stored in sessions table")
	}
	if calls := alpha.pauseCalls(); len(calls) != 0 {
		t.Fatalf("observed control command called adapter: %v", calls)
	}

	// Restoring an observed session creates a managed session and leaves observation readable.
	restorePayload := domain.EncodeSessionRestorePayload(domain.SessionRestorePayload{Adapter: "alpha", NativeSessionID: "native-1"})
	term, _ := submitManagedRestore(t, h, restorePayload, domain.CommandPreconditions{}, "")
	if term.Status != domain.CommandCompleted || resultString(t, term, "observed_source") != "alpha:native-1" {
		t.Fatalf("observed restore terminal=%+v", term)
	}
	again, err := h.node.GetObservedSession(ctx, h.ownerRead(domain.RequestKindObservedSession, "alpha:native-1"), "alpha", "native-1")
	if err != nil || len(again.Events) != 2 {
		t.Fatalf("observed detail after restore: %+v err=%v", again, err)
	}
}

type readOnlyTestAdapter struct {
	name string
	caps adapter.Capabilities
}

func (a *readOnlyTestAdapter) Name() string                       { return a.name }
func (a *readOnlyTestAdapter) Version() string                    { return "test-1.0.0" }
func (a *readOnlyTestAdapter) Capabilities() adapter.Capabilities { return a.caps }
func (a *readOnlyTestAdapter) StartSession(ctx context.Context, sessionID string, scenario []byte) (adapter.StartResult, error) {
	return adapter.StartResult{}, domain.Err(domain.CodeUnsupportedCapability)
}
func (a *readOnlyTestAdapter) SendPrompt(ctx context.Context, req adapter.PromptRequest) (adapter.PromptResult, error) {
	return adapter.PromptResult{}, domain.Err(domain.CodeUnsupportedCapability)
}
func (a *readOnlyTestAdapter) Pause(ctx context.Context, sessionID string) error {
	return domain.Err(domain.CodeUnsupportedCapability)
}
func (a *readOnlyTestAdapter) Resume(ctx context.Context, sessionID string, newIncarnation bool) error {
	return domain.Err(domain.CodeUnsupportedCapability)
}
func (a *readOnlyTestAdapter) Stop(ctx context.Context, sessionID string) error {
	return domain.Err(domain.CodeUnsupportedCapability)
}
