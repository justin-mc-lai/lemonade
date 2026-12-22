package codex

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"os/exec"
	"sort"
	"strings"
	"sync"
	"time"
	"unicode/utf8"

	"github.com/lemonade-app/lemonade/internal/adapter"
	"github.com/lemonade-app/lemonade/internal/domain"
)

const (
	AgentName    = "codex"
	AgentVersion = "1.0.0"

	maxOutputBytes   = 4 * 1024 * 1024
	maxEventText     = 64 * 1024
	maxObservedEvent = 500
	maxThreads       = 100
	maxModels        = 100
	observeBudget    = 5 * time.Second
	probeTimeout     = 8 * time.Second
	observeTimeout   = 10 * time.Second
	commandTimeout   = 20 * time.Second
)

type Adapter struct {
	bin      string
	mu       sync.Mutex
	sessions map[string]*sessionState
	closed   bool
}

type config struct {
	Cwd            string `json:"cwd"`
	Model          string `json:"model"`
	ApprovalPolicy string `json:"approval_policy"`
	Sandbox        string `json:"sandbox"`
	ResumeThreadID string `json:"resume_thread_id"`
}

type sessionState struct {
	adapter      *Adapter
	sessionID    string
	opMu         sync.Mutex
	mu           sync.Mutex
	threadID     string
	nativeRef    string
	cfg          config
	proc         *rpcClient
	pending      *pendingApproval
	waitCh       chan waitEvent
	assistant    strings.Builder
	finalText    string
	activeTurnID string
}

type pendingApproval struct {
	id       json.RawMessage
	method   string
	params   json.RawMessage
	tool     adapter.ToolRequest
	threadID string
	turnID   string
}

type waitEvent struct {
	approval *pendingApproval
	turn     *turnResult
	err      error
}

type turnResult struct {
	status    string
	assistant string
}

var _ adapter.Adapter = (*Adapter)(nil)
var _ adapter.Driver = (*Adapter)(nil)
var _ adapter.AgentProber = (*Adapter)(nil)
var _ adapter.ObservedSessionSource = (*Adapter)(nil)
var _ adapter.SessionRestorer = (*Adapter)(nil)
var _ adapter.ApprovalController = (*Adapter)(nil)
var _ adapter.SessionResumer = (*Adapter)(nil)
var _ adapter.Interrupter = (*Adapter)(nil)

func New(bin string) *Adapter {
	if bin == "" {
		bin = "codex"
	}
	return &Adapter{bin: bin, sessions: map[string]*sessionState{}}
}

func (a *Adapter) Name() string    { return AgentName }
func (a *Adapter) Version() string { return AgentVersion }

func codexCapabilities() adapter.Capabilities {
	return adapter.Capabilities{
		SessionStart: true, SendPrompt: true, Pause: true, Resume: true, Stop: true,
		Interrupt: true, ApprovalInterception: true, HistoryDiscovery: true, TranscriptRead: true, Takeover: true, Probe: true,
	}
}

func (a *Adapter) Capabilities() adapter.Capabilities { return codexCapabilities() }

func (a *Adapter) Descriptor() adapter.DriverDescriptor {
	caps := codexCapabilities()
	return adapter.DriverDescriptor{
		DriverID: adapter.DriverIDCodex, AgentName: AgentName,
		Protocol: "codex-app-server", ProtocolVersions: []string{"experimentalApi"},
		StaticCapabilities: caps, StaticCapabilityIDs: caps.List(),
		SupportedEntryKinds: []string{
			adapter.ObservedKindMessageUser, adapter.ObservedKindMessageAssistant,
			adapter.ObservedKindToolCall, adapter.ObservedKindToolResult,
			adapter.ObservedKindApprovalSettled,
		},
		ProbeMethod:  "version+app-server.initialize+account/read+model/list",
		ControlMode:  adapter.ControlManaged,
		Restrictions: []string{"app_server_experimental"},
	}
}

func (a *Adapter) NegotiateCapabilities() (adapter.Capabilities, error) {
	pctx, cancel := context.WithTimeout(context.Background(), probeTimeout)
	defer cancel()
	proc, err := startRPC(pctx, a.bin, nil, nil, nil)
	if err != nil {
		return adapter.Capabilities{}, domain.Err(domain.CodeAgentUnavailable)
	}
	defer proc.Close()
	if err := initRPC(pctx, proc); err != nil {
		return adapter.Capabilities{}, mapRPCError(err)
	}
	return codexCapabilities(), nil
}

func parseConfig(raw []byte) (config, error) {
	var cfg config
	if len(raw) > 0 {
		if err := json.Unmarshal(raw, &cfg); err != nil {
			return config{}, domain.Err(domain.CodeInvalidPayload)
		}
	}
	if cfg.ApprovalPolicy == "" {
		cfg.ApprovalPolicy = "on-request"
	}
	if cfg.Sandbox == "" {
		cfg.Sandbox = "workspace-write"
	}
	if cfg.Cwd == "" {
		if wd, err := os.Getwd(); err == nil {
			cfg.Cwd = wd
		}
	}
	return cfg, nil
}

func truncateText(s string, max int) string {
	if len(s) <= max {
		return s
	}
	if max <= 0 {
		return ""
	}
	cut := max
	for cut > 0 && !utf8.RuneStart(s[cut]) {
		cut--
	}
	return s[:cut]
}

func normalizeMillis(v int64) int64 {
	if v <= 0 {
		return 0
	}
	switch {
	case v < 1_000_000_000_000:
		return v * 1000
	case v < 1_000_000_000_000_000:
		return v
	default:
		return v / 1_000_000
	}
}

func parseThreadID(nativeRef string) string {
	if strings.HasPrefix(nativeRef, "codex:") {
		return strings.TrimPrefix(nativeRef, "codex:")
	}
	return nativeRef
}

func (a *Adapter) StartSession(ctx context.Context, sessionID string, scenario []byte) (adapter.StartResult, error) {
	cfg, err := parseConfig(scenario)
	if err != nil {
		return adapter.StartResult{}, err
	}
	st, err := a.newAttachedState(ctx, sessionID, cfg, "", false)
	if err != nil {
		return adapter.StartResult{}, err
	}
	params := map[string]any{
		"cwd": cfg.Cwd, "approvalPolicy": cfg.ApprovalPolicy, "approvalsReviewer": "user", "sandbox": cfg.Sandbox,
	}
	if cfg.Model != "" {
		params["model"] = cfg.Model
	}
	raw, err := st.proc.Call(ctx, "thread/start", params)
	if err != nil {
		st.closeProc()
		return adapter.StartResult{}, mapRPCError(err)
	}
	var resp struct {
		Thread struct {
			ID string `json:"id"`
		} `json:"thread"`
		Model string `json:"model"`
	}
	if json.Unmarshal(raw, &resp) != nil || resp.Thread.ID == "" {
		st.closeProc()
		return adapter.StartResult{}, domain.Err(domain.CodeAgentProtocolError)
	}
	st.mu.Lock()
	st.threadID = resp.Thread.ID
	st.nativeRef = "codex:" + resp.Thread.ID
	st.cfg = cfg
	st.mu.Unlock()
	return adapter.StartResult{NativeSessionRef: st.nativeRef, Capabilities: codexCapabilities(), ModelLabel: resp.Model}, nil
}

func (a *Adapter) RestoreSession(ctx context.Context, sessionID, observedNativeID string, scenario []byte) (adapter.StartResult, error) {
	threadID := parseThreadID(strings.TrimSpace(observedNativeID))
	if threadID == "" {
		return adapter.StartResult{}, domain.Err(domain.CodeInvalidPayload)
	}
	cfg, err := parseConfig(scenario)
	if err != nil {
		return adapter.StartResult{}, err
	}
	st, err := a.newAttachedState(ctx, sessionID, cfg, "", false)
	if err != nil {
		return adapter.StartResult{}, err
	}
	params := map[string]any{
		"threadId": threadID, "cwd": cfg.Cwd, "approvalPolicy": cfg.ApprovalPolicy,
		"approvalsReviewer": "user", "sandbox": cfg.Sandbox,
	}
	if cfg.Model != "" {
		params["model"] = cfg.Model
	}
	raw, err := st.proc.Call(ctx, "thread/resume", params)
	if err != nil {
		st.closeProc()
		if isNotFoundRPC(err) {
			return adapter.StartResult{}, domain.Err(domain.CodeNotFound)
		}
		return adapter.StartResult{}, mapRPCError(err)
	}
	var resp struct {
		Thread struct {
			ID string `json:"id"`
		} `json:"thread"`
		Model string `json:"model"`
	}
	if json.Unmarshal(raw, &resp) != nil || (resp.Thread.ID != "" && resp.Thread.ID != threadID) {
		st.closeProc()
		return adapter.StartResult{}, domain.Err(domain.CodeAgentProtocolError)
	}
	st.mu.Lock()
	st.threadID = threadID
	st.nativeRef = "codex:" + threadID
	st.mu.Unlock()
	return adapter.StartResult{NativeSessionRef: "codex:" + threadID, Capabilities: codexCapabilities(), ModelLabel: resp.Model}, nil
}

func isNotFoundRPC(err error) bool {
	var re *rpcError
	if !errors.As(err, &re) {
		return false
	}
	msg := strings.ToLower(re.Message)
	return strings.Contains(msg, "not found") || strings.Contains(msg, "no such") || strings.Contains(msg, "unknown thread")
}

func (a *Adapter) newAttachedState(ctx context.Context, sessionID string, cfg config, resumeThreadID string, skipResume bool) (*sessionState, error) {
	a.mu.Lock()
	if a.closed {
		a.mu.Unlock()
		return nil, domain.Err(domain.CodeAgentUnavailable)
	}
	if existing := a.sessions[sessionID]; existing != nil {
		a.mu.Unlock()
		existing.closeProc()
		a.mu.Lock()
		delete(a.sessions, sessionID)
	}
	st := &sessionState{adapter: a, sessionID: sessionID, cfg: cfg, threadID: resumeThreadID}
	if resumeThreadID != "" {
		st.nativeRef = "codex:" + resumeThreadID
	}
	a.sessions[sessionID] = st
	a.mu.Unlock()
	if err := st.attach(ctx, resumeThreadID); err != nil {
		a.mu.Lock()
		if a.sessions[sessionID] == st {
			delete(a.sessions, sessionID)
		}
		a.mu.Unlock()
		return nil, err
	}
	return st, nil
}

func (st *sessionState) attach(ctx context.Context, resumeThreadID string) error {
	proc, err := startRPC(ctx, st.adapter.bin, st.onRequest, st.onNotify, st.onProcClose)
	if err != nil {
		return err
	}
	st.mu.Lock()
	st.proc = proc
	st.mu.Unlock()
	if _, err := proc.Call(ctx, "initialize", map[string]any{
		"clientInfo":   map[string]any{"name": "lemonade", "version": AgentVersion},
		"capabilities": map[string]any{"experimentalApi": true},
	}); err != nil {
		proc.Close()
		st.mu.Lock()
		st.proc = nil
		st.mu.Unlock()
		return mapRPCError(err)
	}
	if err := proc.Notify("initialized", map[string]any{}); err != nil {
		proc.Close()
		st.mu.Lock()
		st.proc = nil
		st.mu.Unlock()
		return mapRPCError(err)
	}
	if resumeThreadID != "" {
		params := map[string]any{
			"threadId": resumeThreadID, "cwd": st.cfg.Cwd, "approvalPolicy": st.cfg.ApprovalPolicy,
			"approvalsReviewer": "user", "sandbox": st.cfg.Sandbox,
		}
		if st.cfg.Model != "" {
			params["model"] = st.cfg.Model
		}
		if _, err := proc.Call(ctx, "thread/resume", params); err != nil {
			proc.Close()
			st.mu.Lock()
			st.proc = nil
			st.mu.Unlock()
			if isNotFoundRPC(err) {
				return domain.Err(domain.CodeNotFound)
			}
			return mapRPCError(err)
		}
	}
	return nil
}

func (st *sessionState) closeProc() {
	st.mu.Lock()
	proc := st.proc
	st.proc = nil
	st.pending = nil
	st.mu.Unlock()
	if proc != nil {
		proc.Close()
	}
}

func (st *sessionState) onProcClose(err error) {
	st.mu.Lock()
	if proc := st.proc; proc != nil && proc.isClosed() {
		st.proc = nil
	}
	ch := st.waitCh
	st.waitCh = nil
	st.pending = nil
	st.mu.Unlock()
	if ch != nil {
		select {
		case ch <- waitEvent{err: domain.Err(domain.CodeAgentUnavailable)}:
		default:
		}
	}
}

func (st *sessionState) armWait() chan waitEvent {
	ch := make(chan waitEvent, 8)
	st.mu.Lock()
	st.waitCh = ch
	st.mu.Unlock()
	return ch
}

func (st *sessionState) signal(ev waitEvent) {
	st.mu.Lock()
	ch := st.waitCh
	st.mu.Unlock()
	if ch == nil {
		return
	}
	select {
	case ch <- ev:
	default:
	}
}

func (st *sessionState) await(ctx context.Context, ch chan waitEvent) (waitEvent, error) {
	select {
	case <-ctx.Done():
		return waitEvent{}, domain.Err(domain.CodeAgentUnavailable)
	case ev := <-ch:
		return ev, nil
	}
}

func (st *sessionState) onRequest(method string, id json.RawMessage, params json.RawMessage) {
	pa, ok := parseApproval(method, id, params)
	if !ok {
		// Unsupported server requests are declined with a protocol error so
		// the server can continue instead of hanging.
		if proc := st.currentProc(); proc != nil {
			_ = proc.RespondError(id, -32601, "unsupported request")
		}
		return
	}
	st.mu.Lock()
	st.pending = pa
	if pa.turnID != "" {
		st.activeTurnID = pa.turnID
	}
	st.mu.Unlock()
	st.signal(waitEvent{approval: pa})
}

func (st *sessionState) onNotify(method string, params json.RawMessage) {
	switch method {
	case "item/agentMessage/delta":
		var p struct {
			ThreadID string `json:"threadId"`
			Delta    string `json:"delta"`
		}
		if json.Unmarshal(params, &p) == nil && (p.ThreadID == "" || st.threadMatches(p.ThreadID)) {
			st.mu.Lock()
			st.assistant.WriteString(p.Delta)
			st.mu.Unlock()
		}
	case "item/completed":
		var p struct {
			ThreadID string `json:"threadId"`
			Item     struct {
				Type string `json:"type"`
				Text string `json:"text"`
			} `json:"item"`
		}
		if json.Unmarshal(params, &p) == nil && p.Item.Type == "agentMessage" && p.Item.Text != "" && (p.ThreadID == "" || st.threadMatches(p.ThreadID)) {
			st.mu.Lock()
			st.finalText = p.Item.Text
			st.mu.Unlock()
		}
	case "turn/completed":
		var p struct {
			ThreadID string `json:"threadId"`
			Turn     struct {
				ID     string `json:"id"`
				Status string `json:"status"`
				Items  []struct {
					Type string `json:"type"`
					Text string `json:"text"`
				} `json:"items"`
			} `json:"turn"`
		}
		if json.Unmarshal(params, &p) != nil {
			st.signal(waitEvent{err: domain.Err(domain.CodeAgentProtocolError)})
			return
		}
		st.mu.Lock()
		assistant := st.finalText
		if assistant == "" {
			assistant = st.assistant.String()
		}
		if assistant == "" {
			for _, it := range p.Turn.Items {
				if it.Type == "agentMessage" && it.Text != "" {
					assistant += it.Text
				}
			}
		}
		st.activeTurnID = ""
		ch := st.waitCh
		st.waitCh = nil
		st.mu.Unlock()
		if ch != nil {
			tr := turnResult{status: p.Turn.Status, assistant: assistant}
			select {
			case ch <- waitEvent{turn: &tr}:
			default:
			}
		}
	}
}

func (st *sessionState) threadMatches(threadID string) bool {
	st.mu.Lock()
	defer st.mu.Unlock()
	return st.threadID == "" || st.threadID == threadID
}

func (st *sessionState) currentProc() *rpcClient {
	st.mu.Lock()
	defer st.mu.Unlock()
	return st.proc
}

func (a *Adapter) ensureState(ctx context.Context, sessionID, nativeRef string, scenario []byte) (*sessionState, error) {
	a.mu.Lock()
	st := a.sessions[sessionID]
	a.mu.Unlock()
	if st == nil {
		cfg, err := parseConfig(scenario)
		if err != nil {
			return nil, err
		}
		threadID := parseThreadID(nativeRef)
		if threadID == "" {
			return nil, domain.Err(domain.CodeAgentUnavailable)
		}
		return a.newAttachedState(ctx, sessionID, cfg, threadID, false)
	}
	st.mu.Lock()
	proc := st.proc
	native := st.nativeRef
	st.mu.Unlock()
	if proc == nil {
		threadID := parseThreadID(native)
		if threadID == "" {
			threadID = parseThreadID(nativeRef)
		}
		if threadID == "" {
			return nil, domain.Err(domain.CodeAgentUnavailable)
		}
		if scenario != nil {
			if cfg, err := parseConfig(scenario); err == nil {
				st.mu.Lock()
				st.cfg = cfg
				st.mu.Unlock()
			}
		}
		if err := st.attach(ctx, threadID); err != nil {
			return nil, err
		}
	}
	return st, nil
}

func (a *Adapter) SendPrompt(ctx context.Context, req adapter.PromptRequest) (adapter.PromptResult, error) {
	st, err := a.ensureState(ctx, req.SessionID, req.NativeSessionRef, req.Scenario)
	if err != nil {
		return adapter.PromptResult{}, err
	}
	st.opMu.Lock()
	defer st.opMu.Unlock()
	proc := st.currentProc()
	if proc == nil {
		return adapter.PromptResult{}, domain.Err(domain.CodeAgentUnavailable)
	}
	st.mu.Lock()
	st.assistant.Reset()
	st.finalText = ""
	threadID := st.threadID
	model := st.cfg.Model
	st.mu.Unlock()
	ch := st.armWait()
	params := map[string]any{
		"threadId": threadID,
		"input":    []map[string]any{{"type": "text", "text": req.Text}},
	}
	if model != "" {
		params["model"] = model
	}
	raw, err := proc.Call(ctx, "turn/start", params)
	if err != nil {
		return adapter.PromptResult{}, mapRPCError(err)
	}
	var tr struct {
		Turn struct {
			ID string `json:"id"`
		} `json:"turn"`
	}
	if json.Unmarshal(raw, &tr) == nil && tr.Turn.ID != "" {
		st.mu.Lock()
		st.activeTurnID = tr.Turn.ID
		st.mu.Unlock()
	}
	return st.waitResult(ctx, ch)
}

func (st *sessionState) waitResult(ctx context.Context, ch chan waitEvent) (adapter.PromptResult, error) {
	ev, err := st.await(ctx, ch)
	if err != nil {
		return adapter.PromptResult{}, err
	}
	if ev.err != nil {
		return adapter.PromptResult{}, ev.err
	}
	if ev.approval != nil {
		tool := ev.approval.tool
		return adapter.PromptResult{Tool: &tool}, nil
	}
	if ev.turn != nil {
		if ev.turn.status == "completed" {
			return adapter.PromptResult{AssistantText: ev.turn.assistant}, nil
		}
		return adapter.PromptResult{}, domain.Err(domain.CodeAgentProtocolError)
	}
	return adapter.PromptResult{}, domain.Err(domain.CodeAgentProtocolError)
}

func (a *Adapter) ResolveApproval(ctx context.Context, req adapter.ApprovalDecisionRequest) (adapter.PromptResult, error) {
	a.mu.Lock()
	st := a.sessions[req.SessionID]
	a.mu.Unlock()
	if st == nil {
		return adapter.PromptResult{}, domain.Err(domain.CodeInvalidState)
	}
	st.opMu.Lock()
	defer st.opMu.Unlock()
	st.mu.Lock()
	pa := st.pending
	proc := st.proc
	st.mu.Unlock()
	if pa == nil || proc == nil || pa.tool.ToolCallID != req.ToolCallID {
		return adapter.PromptResult{}, domain.Err(domain.CodeInvalidState)
	}
	decision := req.Decision
	if decision != adapter.DecisionApprove && decision != adapter.DecisionDeny {
		return adapter.PromptResult{}, domain.Err(domain.CodeInvalidPayload)
	}
	resp, err := approvalResponse(pa.method, decision, pa.params)
	if err != nil {
		return adapter.PromptResult{}, err
	}
	st.mu.Lock()
	st.pending = nil
	st.mu.Unlock()
	ch := st.armWait()
	if err := proc.Respond(pa.id, resp); err != nil {
		return adapter.PromptResult{}, mapRPCError(err)
	}
	return st.waitResult(ctx, ch)
}

func (a *Adapter) Pause(ctx context.Context, sessionID string) error {
	return a.interruptSession(ctx, sessionID, true)
}

func (a *Adapter) Interrupt(ctx context.Context, sessionID string) error {
	return a.interruptSession(ctx, sessionID, false)
}

func (a *Adapter) interruptSession(ctx context.Context, sessionID string, pause bool) error {
	a.mu.Lock()
	st := a.sessions[sessionID]
	a.mu.Unlock()
	if st == nil {
		return nil
	}
	st.mu.Lock()
	pa := st.pending
	proc := st.proc
	turnID := st.activeTurnID
	threadID := st.threadID
	ch := st.waitCh
	st.pending = nil
	st.mu.Unlock()
	if proc != nil {
		if pa != nil {
			if resp, err := approvalResponse(pa.method, "pause", pa.params); err == nil {
				_ = proc.Respond(pa.id, resp)
			}
		}
		if turnID != "" {
			cctx, cancel := context.WithTimeout(ctx, commandTimeout)
			_, _ = proc.Call(cctx, "turn/interrupt", map[string]any{"threadId": threadID, "turnId": turnID})
			cancel()
		}
	}
	if ch != nil {
		select {
		case ch <- waitEvent{err: domain.Err(domain.CodeAgentUnavailable)}:
		default:
		}
	}
	_ = pause
	return nil
}

func (a *Adapter) Resume(ctx context.Context, sessionID string, newIncarnation bool) error {
	a.mu.Lock()
	st := a.sessions[sessionID]
	a.mu.Unlock()
	if st == nil {
		return domain.Err(domain.CodeAgentUnavailable)
	}
	st.mu.Lock()
	req := adapter.ResumeRequest{
		SessionID: sessionID, IncarnationID: "", NativeSessionRef: st.nativeRef, Scenario: nil, NewIncarnation: newIncarnation,
	}
	st.mu.Unlock()
	return a.ResumeSession(ctx, req)
}

func (a *Adapter) ResumeSession(ctx context.Context, req adapter.ResumeRequest) error {
	a.mu.Lock()
	st := a.sessions[req.SessionID]
	a.mu.Unlock()
	cfg := config{}
	if len(req.Scenario) > 0 {
		parsed, err := parseConfig(req.Scenario)
		if err != nil {
			return err
		}
		cfg = parsed
	}
	if st == nil {
		threadID := parseThreadID(req.NativeSessionRef)
		if threadID == "" {
			return domain.Err(domain.CodeAgentUnavailable)
		}
		if cfg.ApprovalPolicy == "" {
			cfg, _ = parseConfig(nil)
		}
		_, err := a.newAttachedState(ctx, req.SessionID, cfg, threadID, false)
		return err
	}
	st.mu.Lock()
	proc := st.proc
	threadID := st.threadID
	if cfg.ApprovalPolicy != "" {
		st.cfg = cfg
	}
	st.mu.Unlock()
	if proc != nil && !req.NewIncarnation {
		return nil
	}
	if threadID == "" {
		threadID = parseThreadID(req.NativeSessionRef)
	}
	if threadID == "" {
		return domain.Err(domain.CodeAgentUnavailable)
	}
	st.mu.Lock()
	st.threadID = threadID
	st.nativeRef = "codex:" + threadID
	if st.cfg.Cwd == "" {
		st.cfg, _ = parseConfig(req.Scenario)
	}
	st.mu.Unlock()
	if proc != nil {
		st.closeProc()
	}
	return st.attach(ctx, threadID)
}

func (a *Adapter) Stop(ctx context.Context, sessionID string) error {
	a.mu.Lock()
	st := a.sessions[sessionID]
	a.mu.Unlock()
	if st == nil {
		return nil
	}
	_ = a.interruptSession(ctx, sessionID, true)
	st.closeProc()
	return nil
}

func (a *Adapter) Close() error {
	a.mu.Lock()
	if a.closed {
		a.mu.Unlock()
		return nil
	}
	a.closed = true
	states := make([]*sessionState, 0, len(a.sessions))
	for _, st := range a.sessions {
		states = append(states, st)
	}
	a.sessions = map[string]*sessionState{}
	a.mu.Unlock()
	for _, st := range states {
		st.closeProc()
	}
	return nil
}

// Probe implements adapter.AgentProber.
func (a *Adapter) Probe(ctx context.Context) (adapter.ProbeResult, error) {
	desc := a.Descriptor()
	res := adapter.ProbeResult{
		Agent: AgentName, DriverID: desc.DriverID, ControlMode: string(desc.ControlMode),
		Capabilities: codexCapabilities().List(), ModelSelection: "cli_default",
		Restrictions:      append([]string(nil), desc.Restrictions...),
		CapabilitySources: []adapter.CapabilitySource{{Source: "manifest", Capabilities: codexCapabilities().List()}},
	}
	version, installed, err := probeVersion(ctx, a.bin)
	if err != nil {
		return res, err
	}
	res.Version = version
	if !installed {
		res.Status = adapter.ProbeStatusNotInstalled
		res.ReasonCode = adapter.ReasonNotInstalled
		return res, nil
	}
	res.Installed = true
	pctx, cancel := context.WithTimeout(ctx, probeTimeout)
	defer cancel()
	proc, err := startRPC(pctx, a.bin, nil, nil, nil)
	if err != nil {
		res.Status = adapter.ProbeStatusUnavailable
		res.ReasonCode = adapter.ReasonProbeFailed
		return res, nil
	}
	defer proc.Close()
	if _, err := proc.Call(pctx, "initialize", map[string]any{
		"clientInfo":   map[string]any{"name": "lemonade", "version": AgentVersion},
		"capabilities": map[string]any{"experimentalApi": true},
	}); err != nil {
		if isAuthRPC(err) {
			res.Status = adapter.ProbeStatusNeedsAuth
			res.ReasonCode = adapter.ReasonNotLoggedIn
		} else {
			res.Status = adapter.ProbeStatusUnavailable
			res.ReasonCode = adapter.ReasonProbeFailed
		}
		return res, nil
	}
	_ = proc.Notify("initialized", map[string]any{})
	acctRaw, acctErr := proc.Call(pctx, "account/read", map[string]any{})
	if acctErr != nil {
		if isAuthRPC(acctErr) {
			res.Status = adapter.ProbeStatusNeedsAuth
			res.ReasonCode = adapter.ReasonNotLoggedIn
			return res, nil
		}
		var re *rpcError
		if !errors.As(acctErr, &re) || !strings.Contains(strings.ToLower(re.Message), "method not found") {
			res.Status = adapter.ProbeStatusUnavailable
			res.ReasonCode = adapter.ReasonProbeFailed
			return res, nil
		}
	} else {
		var acct struct {
			Account            json.RawMessage `json:"account"`
			RequiresOpenaiAuth bool            `json:"requiresOpenaiAuth"`
		}
		if json.Unmarshal(acctRaw, &acct) != nil {
			res.Status = adapter.ProbeStatusUnavailable
			res.ReasonCode = adapter.ReasonProbeFailed
			return res, nil
		}
		hasAccount := len(acct.Account) > 0 && string(acct.Account) != "null" && string(acct.Account) != "{}"
		if acct.RequiresOpenaiAuth && !hasAccount {
			res.Status = adapter.ProbeStatusNeedsAuth
			res.ReasonCode = adapter.ReasonNotLoggedIn
			return res, nil
		}
	}
	raw, err := proc.Call(pctx, "model/list", map[string]any{"limit": maxModels})
	if err != nil {
		if isAuthRPC(err) {
			res.Status = adapter.ProbeStatusNeedsAuth
			res.ReasonCode = adapter.ReasonNotLoggedIn
		} else {
			res.Status = adapter.ProbeStatusUnavailable
			res.ReasonCode = adapter.ReasonProbeFailed
		}
		return res, nil
	}
	var list struct {
		Data []struct {
			ID          string `json:"id"`
			DisplayName string `json:"displayName"`
			IsDefault   bool   `json:"isDefault"`
			Hidden      bool   `json:"hidden"`
		} `json:"data"`
	}
	if json.Unmarshal(raw, &list) != nil {
		res.Status = adapter.ProbeStatusUnavailable
		res.ReasonCode = adapter.ReasonProbeFailed
		return res, nil
	}
	for _, m := range list.Data {
		if m.Hidden || m.ID == "" || len(res.Models) >= maxModels {
			continue
		}
		dn := m.DisplayName
		if dn == "" {
			dn = m.ID
		}
		res.Models = append(res.Models, adapter.ModelLabel{ID: m.ID, DisplayName: dn, IsDefault: m.IsDefault})
	}
	sort.SliceStable(res.Models, func(i, j int) bool { return res.Models[i].ID < res.Models[j].ID })
	res.Available = true
	res.Status = adapter.ProbeStatusAvailable
	res.CapabilitySources = append(res.CapabilitySources, adapter.CapabilitySource{Source: "probe", Capabilities: codexCapabilities().List()})
	return res, nil
}

func isAuthRPC(err error) bool {
	var re *rpcError
	if !errors.As(err, &re) {
		return false
	}
	msg := strings.ToLower(re.Message)
	return strings.Contains(msg, "login") || strings.Contains(msg, "not logged in") || strings.Contains(msg, "auth")
}

func probeVersion(ctx context.Context, bin string) (string, bool, error) {
	cctx, cancel := context.WithTimeout(ctx, commandTimeout)
	defer cancel()
	cmd := exec.CommandContext(cctx, bin, "--version")
	cmd.Stderr = nil
	out, err := cmd.Output()
	if err != nil {
		if errors.Is(err, exec.ErrNotFound) || errors.Is(err, os.ErrNotExist) {
			return "", false, nil
		}
		var ee *exec.Error
		if errors.As(err, &ee) {
			return "", false, nil
		}
		if ctx.Err() != nil {
			return "", false, domain.Err(domain.CodeAgentUnavailable)
		}
		// A binary that exists but fails --version is unavailable.
		return "", false, nil
	}
	line := strings.TrimSpace(strings.SplitN(string(out), "\n", 2)[0])
	if len(line) > 128 {
		line = line[:128]
	}
	return line, true, nil
}

// DiscoverObserved lists Codex threads via official thread/list and thread/read.
func (a *Adapter) DiscoverObserved(ctx context.Context) ([]adapter.ObservedSession, error) {
	pctx, cancel := context.WithTimeout(ctx, observeTimeout)
	defer cancel()
	proc, err := startRPC(pctx, a.bin, nil, nil, nil)
	if err != nil {
		return nil, err
	}
	defer proc.Close()
	if err := initRPC(pctx, proc); err != nil {
		return nil, mapRPCError(err)
	}
	raw, err := proc.Call(pctx, "thread/list", map[string]any{"limit": maxThreads})
	if err != nil {
		return nil, mapRPCError(err)
	}
	var list struct {
		Data []json.RawMessage `json:"data"`
	}
	if json.Unmarshal(raw, &list) != nil {
		return nil, domain.Err(domain.CodeAgentProtocolError)
	}
	out := make([]adapter.ObservedSession, 0, len(list.Data))
	budget, bcancel := context.WithTimeout(pctx, observeBudget)
	defer bcancel()
	for i, item := range list.Data {
		if i >= maxThreads || budget.Err() != nil {
			break
		}
		detail, ok := readThread(budget, proc, item)
		if !ok {
			continue
		}
		out = append(out, detail.ObservedSession)
	}
	return out, nil
}

func initRPC(ctx context.Context, proc *rpcClient) error {
	if _, err := proc.Call(ctx, "initialize", map[string]any{
		"clientInfo":   map[string]any{"name": "lemonade", "version": AgentVersion},
		"capabilities": map[string]any{"experimentalApi": true},
	}); err != nil {
		return err
	}
	return proc.Notify("initialized", map[string]any{})
}

func (a *Adapter) ReadObserved(ctx context.Context, nativeSessionID string) (adapter.ObservedSessionDetail, error) {
	threadID := parseThreadID(strings.TrimSpace(nativeSessionID))
	if threadID == "" {
		return adapter.ObservedSessionDetail{}, domain.Err(domain.CodeInvalidPayload)
	}
	pctx, cancel := context.WithTimeout(ctx, observeTimeout)
	defer cancel()
	proc, err := startRPC(pctx, a.bin, nil, nil, nil)
	if err != nil {
		return adapter.ObservedSessionDetail{}, err
	}
	defer proc.Close()
	if err := initRPC(pctx, proc); err != nil {
		return adapter.ObservedSessionDetail{}, mapRPCError(err)
	}
	raw, err := proc.Call(pctx, "thread/read", map[string]any{"threadId": threadID, "includeTurns": true})
	if err != nil {
		if isNotFoundRPC(err) {
			return adapter.ObservedSessionDetail{}, domain.Err(domain.CodeNotFound)
		}
		return adapter.ObservedSessionDetail{}, mapRPCError(err)
	}
	var resp struct {
		Thread json.RawMessage `json:"thread"`
	}
	if json.Unmarshal(raw, &resp) != nil || len(resp.Thread) == 0 {
		return adapter.ObservedSessionDetail{}, domain.Err(domain.CodeAgentProtocolError)
	}
	detail, ok := threadDetail(resp.Thread, threadID)
	if !ok {
		return adapter.ObservedSessionDetail{}, domain.Err(domain.CodeAgentProtocolError)
	}
	return detail, nil
}

func readThread(ctx context.Context, proc *rpcClient, threadRaw json.RawMessage) (adapter.ObservedSessionDetail, bool) {
	var meta struct {
		ID string `json:"id"`
	}
	if json.Unmarshal(threadRaw, &meta) != nil || meta.ID == "" {
		return adapter.ObservedSessionDetail{}, false
	}
	raw, err := proc.Call(ctx, "thread/read", map[string]any{"threadId": meta.ID, "includeTurns": true})
	if err != nil {
		return adapter.ObservedSessionDetail{}, false
	}
	var resp struct {
		Thread json.RawMessage `json:"thread"`
	}
	if json.Unmarshal(raw, &resp) != nil || len(resp.Thread) == 0 {
		return adapter.ObservedSessionDetail{}, false
	}
	return threadDetail(resp.Thread, meta.ID)
}

func threadDetail(raw json.RawMessage, fallbackID string) (adapter.ObservedSessionDetail, bool) {
	var th struct {
		ID        string            `json:"id"`
		Name      string            `json:"name"`
		Preview   string            `json:"preview"`
		Cwd       string            `json:"cwd"`
		Model     string            `json:"model"`
		UpdatedAt int64             `json:"updatedAt"`
		Turns     []json.RawMessage `json:"turns"`
	}
	if json.Unmarshal(raw, &th) != nil {
		return adapter.ObservedSessionDetail{}, false
	}
	id := th.ID
	if id == "" {
		id = fallbackID
	}
	if id == "" {
		return adapter.ObservedSessionDetail{}, false
	}
	updated := normalizeMillis(th.UpdatedAt)
	events := normalizeTurns(id, th.Turns, updated)
	sess := adapter.ObservedSession{
		Adapter: AgentName, NativeSessionID: id, Title: th.Name, Summary: truncateText(th.Preview, 512),
		Cwd: th.Cwd, Model: th.Model, UpdatedAt: updated, EventCount: len(events),
		Cursor: "codex:" + id + ":0", ReadOnly: true, Capabilities: []string{}, RestoreSupported: true,
	}
	if len(events) > 0 {
		sess.Cursor = events[len(events)-1].Cursor
	}
	return adapter.ObservedSessionDetail{ObservedSession: sess, Events: events}, true
}

func normalizeTurns(threadID string, turns []json.RawMessage, occurredAt int64) []adapter.ObservedEvent {
	var events []adapter.ObservedEvent
	add := func(kind, role, text, toolName string, itemTS int64) {
		if len(events) >= maxObservedEvent {
			return
		}
		seq := uint64(len(events) + 1)
		event := adapter.ObservedEvent{
			Seq: seq, Kind: kind, Role: role, Text: truncateText(text, maxEventText),
			ToolName: toolName, Cursor: "codex:" + threadID + ":" + itoa(seq),
		}
		if itemTS > 0 {
			event.OccurredAt = itemTS
			event.TimeSource = "source_timestamp"
		} else {
			event.OccurredAtUnknown = true
			event.TimeSource = "unknown"
		}
		events = append(events, event)
	}
	for _, rawTurn := range turns {
		var turn struct {
			Items []json.RawMessage `json:"items"`
		}
		if json.Unmarshal(rawTurn, &turn) != nil {
			continue
		}
		for _, rawItem := range turn.Items {
			var item struct {
				Type      string          `json:"type"`
				Timestamp json.RawMessage `json:"timestamp"`
				Text      string          `json:"text"`
				Content   json.RawMessage `json:"content"`
				Command   json.RawMessage `json:"command"`
				Name      string          `json:"name"`
				Tool      string          `json:"tool"`
				Path      string          `json:"path"`
			}
			if json.Unmarshal(rawItem, &item) != nil {
				continue
			}
			itemTS := observedItemTimestamp(item.Timestamp)
			switch item.Type {
			case "userMessage":
				add(adapter.ObservedKindMessageUser, "user", extractUserInput(item.Content), "", itemTS)
			case "agentMessage":
				add(adapter.ObservedKindMessageAssistant, "assistant", item.Text, "", itemTS)
			case "commandExecution":
				add(adapter.ObservedKindToolCall, "tool", extractCommand(item.Command), "command_execution", itemTS)
			case "fileChange":
				add(adapter.ObservedKindToolCall, "tool", "file_change", "file_change", itemTS)
			case "mcpToolCall":
				name := item.Tool
				if name == "" {
					name = item.Name
				}
				add(adapter.ObservedKindToolCall, "tool", name, name, itemTS)
			}
		}
	}
	return events
}

func extractUserInput(raw json.RawMessage) string {
	if len(raw) == 0 {
		return ""
	}
	var parts []struct {
		Type string `json:"type"`
		Text string `json:"text"`
	}
	if json.Unmarshal(raw, &parts) != nil {
		return ""
	}
	var sb strings.Builder
	for _, p := range parts {
		if p.Type == "text" {
			sb.WriteString(p.Text)
		}
	}
	return sb.String()
}

func extractCommand(raw json.RawMessage) string {
	if len(raw) == 0 {
		return ""
	}
	var s string
	if json.Unmarshal(raw, &s) == nil {
		return s
	}
	var arr []string
	if json.Unmarshal(raw, &arr) == nil {
		return strings.Join(arr, " ")
	}
	return ""
}

func itoa(n uint64) string {
	if n == 0 {
		return "0"
	}
	var buf [20]byte
	i := len(buf)
	for n > 0 {
		i--
		buf[i] = byte('0' + n%10)
		n /= 10
	}
	return string(buf[i:])
}

func parseApproval(method string, id json.RawMessage, params json.RawMessage) (*pendingApproval, bool) {
	var p map[string]any
	if json.Unmarshal(params, &p) != nil {
		return nil, false
	}
	pa := &pendingApproval{id: id, method: method, params: append(json.RawMessage(nil), params...)}
	getStr := func(key string) string {
		if v, ok := p[key]; ok {
			if s, ok := v.(string); ok {
				return s
			}
		}
		return ""
	}
	approvalID := getStr("approvalId")
	callID := getStr("callId")
	itemID := getStr("itemId")
	toolCallID := approvalID
	if toolCallID == "" {
		toolCallID = callID
	}
	if toolCallID == "" {
		toolCallID = itemID
	}
	if toolCallID == "" {
		toolCallID = "codex-" + string(id)
	}
	pa.turnID = getStr("turnId")
	switch method {
	case "item/commandExecution/requestApproval":
		pa.threadID = getStr("threadId")
		cmd := extractCommandFromAny(p["command"])
		summary := getStr("reason")
		if summary == "" {
			summary = "Run command"
			if cmd != "" {
				summary = "Run command: " + cmd
			}
		}
		pa.tool = adapter.ToolRequest{ToolCallID: toolCallID, ActionKind: "command_execution", ActionSummary: truncateText(summary, 512)}
	case "item/fileChange/requestApproval":
		pa.threadID = getStr("threadId")
		summary := getStr("reason")
		if summary == "" {
			summary = "Apply file changes"
		}
		pa.tool = adapter.ToolRequest{ToolCallID: toolCallID, ActionKind: "file_change", ActionSummary: truncateText(summary, 512)}
	case "item/permissions/requestApproval":
		pa.threadID = getStr("threadId")
		summary := getStr("reason")
		if summary == "" {
			summary = "Grant additional permissions"
		}
		pa.tool = adapter.ToolRequest{ToolCallID: toolCallID, ActionKind: "permissions", ActionSummary: truncateText(summary, 512)}
	case "execCommandApproval":
		pa.threadID = getStr("conversationId")
		cmd := extractCommandFromAny(p["command"])
		summary := getStr("reason")
		if summary == "" {
			summary = "Run command"
			if cmd != "" {
				summary = "Run command: " + cmd
			}
		}
		pa.tool = adapter.ToolRequest{ToolCallID: toolCallID, ActionKind: "command_execution", ActionSummary: truncateText(summary, 512)}
	case "applyPatchApproval":
		pa.threadID = getStr("conversationId")
		summary := getStr("reason")
		if summary == "" {
			summary = "Apply patch"
		}
		pa.tool = adapter.ToolRequest{ToolCallID: toolCallID, ActionKind: "file_change", ActionSummary: truncateText(summary, 512)}
	default:
		return nil, false
	}
	canonical, err := json.Marshal(map[string]any{"method": method, "params": p})
	if err != nil {
		return nil, false
	}
	pa.tool.CanonicalAction = canonical
	return pa, true
}

func extractCommandFromAny(v any) string {
	switch x := v.(type) {
	case string:
		return x
	case []any:
		parts := make([]string, 0, len(x))
		for _, it := range x {
			if s, ok := it.(string); ok {
				parts = append(parts, s)
			}
		}
		return strings.Join(parts, " ")
	default:
		return ""
	}
}

func approvalResponse(method, decision string, params json.RawMessage) (any, error) {
	var p map[string]any
	if json.Unmarshal(params, &p) != nil {
		return nil, domain.Err(domain.CodeAgentProtocolError)
	}
	switch method {
	case "item/commandExecution/requestApproval", "item/fileChange/requestApproval":
		switch decision {
		case adapter.DecisionApprove:
			return map[string]any{"decision": "accept"}, nil
		case adapter.DecisionDeny:
			return map[string]any{"decision": "decline"}, nil
		case "pause", "cancel":
			return map[string]any{"decision": "cancel"}, nil
		}
	case "item/permissions/requestApproval":
		switch decision {
		case adapter.DecisionApprove:
			perms, ok := p["permissions"]
			if !ok || perms == nil {
				perms = map[string]any{}
			}
			return map[string]any{"permissions": perms, "scope": "turn"}, nil
		case adapter.DecisionDeny, "pause", "cancel":
			return map[string]any{"permissions": map[string]any{}, "scope": "turn"}, nil
		}
	case "execCommandApproval", "applyPatchApproval":
		switch decision {
		case adapter.DecisionApprove:
			return map[string]any{"decision": "approved"}, nil
		case adapter.DecisionDeny:
			return map[string]any{"decision": map[string]any{"denied": map[string]any{"rejection": "denied by user"}}}, nil
		case "pause", "cancel":
			return map[string]any{"decision": "abort"}, nil
		}
	}
	return nil, domain.Err(domain.CodeInvalidPayload)
}

func observedItemTimestamp(raw json.RawMessage) int64 {
	if len(raw) == 0 {
		return 0
	}
	var number int64
	if json.Unmarshal(raw, &number) == nil {
		if number > 1_000_000_000_000 {
			return number
		}
		if number > 1_000_000_000 {
			return number * 1000
		}
		return 0
	}
	var text string
	if json.Unmarshal(raw, &text) != nil {
		return 0
	}
	if t, err := time.Parse(time.RFC3339Nano, strings.TrimSpace(text)); err == nil {
		return t.UnixMilli()
	}
	return 0
}
