package desktop

import (
	"context"
	"crypto/ed25519"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"sort"
	"strings"
	"sync"
	"time"

	"github.com/lemonade-app/lemonade/internal/domain"
)

// Source is the smallest surface the view builder needs. The adapter in app.go
// satisfies it with internal/client; tests can satisfy it with local fakes.
// All reads include a signed ReadRequest created by the desktop identity.
type Sources interface {
	Directory(ctx context.Context, rr domain.ReadRequest) (*domain.DirectorySnapshot, error)
	Agents(ctx context.Context, rr domain.ReadRequest) ([]AgentObservation, error)
	Sessions(ctx context.Context, rr domain.ReadRequest) ([]SessionObservation, error)
}

type AgentObservation struct {
	Agent        string
	Available    bool
	Status       string
	ReasonCode   string
	Models       []string
	Capabilities []string
}

type SessionObservation struct {
	SessionID    string
	Adapter      string
	ModelLabel   string
	State        string
	Capabilities []string
	IsObserved   bool
	Summary      string
	NodeID       string
	UpdatedAt    time.Time
}

// NodeResolver resolves a session to the node that owns it from an
// authoritative read. The desktop ClientAdapter implements it with the signed
// managed-session list; it never accepts a client-supplied node id.
type NodeResolver interface {
	ResolveSessionNode(ctx context.Context, rr domain.ReadRequest, sessionID string) (string, error)
}

// Config controls read lifetime and cached projection handling.
type Config struct {
	Clock    domain.Clock
	TTL      time.Duration
	History  time.Duration
	NodeName func(nodeID string) string
	Sources  Sources
	Detail   DetailSource
	Resolver NodeResolver
}

// Builder produces user-facing views from signed reads.
type Builder struct {
	cfg Config
}

func NewBuilder(cfg Config) *Builder {
	if cfg.Clock == nil {
		cfg.Clock = domain.RealClock{}
	}
	if cfg.TTL <= 0 {
		cfg.TTL = 5 * time.Minute
	}
	if cfg.History <= 0 {
		cfg.History = 5 * time.Minute
	}
	if cfg.Sources == nil {
		cfg.Sources = &noSources{}
	}
	return &Builder{cfg: cfg}
}

func (b *Builder) sourcesFor(identity *Signer) Sources {
	if identity != nil && identity.Sources != nil {
		return identity.Sources
	}
	return b.cfg.Sources
}

func (b *Builder) detailFor(identity *Signer) DetailSource {
	if identity != nil && identity.Detail != nil {
		return identity.Detail
	}
	return b.cfg.Detail
}

type noSources struct{}

func (*noSources) Directory(context.Context, domain.ReadRequest) (*domain.DirectorySnapshot, error) {
	return nil, domain.Err(domain.CodePathUnavailable)
}
func (*noSources) Agents(context.Context, domain.ReadRequest) ([]AgentObservation, error) {
	return nil, domain.Err(domain.CodePathUnavailable)
}
func (*noSources) Sessions(context.Context, domain.ReadRequest) ([]SessionObservation, error) {
	return nil, domain.Err(domain.CodePathUnavailable)
}

// BuildWorkbench reads the directory, agents and sessions. A failed read keeps
// the last projection and marks it stale or offline; it never invents data.
// Cached projections carry no authoritative observation time, so they are only
// ever shown with stale/offline status, never success.
func (b *Builder) BuildWorkbench(ctx context.Context, identity *Signer, spaceID string, last *WorkbenchView) (*WorkbenchView, error) {
	now := b.cfg.Clock.Now()
	view := cloneWorkbench(last)
	if view == nil {
		view = emptyWorkbench()
	}
	// A last-known projection is untrusted until this read succeeds. Clear any
	// fresh success state before attempting the authoritative read.
	if view.Freshness == StatusSuccess || view.Freshness == StatusLoading {
		view.Freshness = StatusStale
		view.Status = statusText(StatusStale)
		if len(view.Nodes) == 0 {
			view.Freshness = StatusEmpty
			view.Status = statusText(StatusEmpty)
		}
	}
	view.GeneratedAt = unixMilli(now)

	snapshot, err := b.directory(ctx, identity, spaceID)
	if err != nil {
		applyReadFailure(view, err)
		resolveNextAction(view, false)
		return view, nil
	}

	agents, err := b.agents(ctx, identity, spaceID)
	if err != nil {
		applyReadFailure(view, err)
		resolveNextAction(view, false)
		return view, nil
	}

	sessions, err := b.sessions(ctx, identity, spaceID)
	if err != nil {
		applyReadFailure(view, err)
		resolveNextAction(view, false)
		return view, nil
	}

	view.Nodes = buildNodes(snapshot, agents, sessions, b.cfg.NodeName, now, b.cfg.History)
	view.Freshness = StatusSuccess
	view.Status = statusText(StatusSuccess)
	view.LastObservedAt = unixMilli(now)
	// Diagnostics stay redacted and internal-only; no raw endpoint or key data.
	view.Diagnostics = Diagnostics{ConnectionPath: "last-known", ProtocolStatus: "read-ok"}
	resolveNextAction(view, true)
	return view, nil
}

func (b *Builder) readRequest(identity *Signer, spaceID, kind string) (domain.ReadRequest, error) {
	now := domain.NowMillis(b.cfg.Clock)
	return identity.SignedReadRequest(domain.SignerKindDevice, spaceID, domain.TargetServiceControl, kind, spaceID, nil, now, now+int64(b.cfg.TTL/time.Millisecond))
}

func (b *Builder) nodeReadRequest(identity *Signer, spaceID, kind, targetID string) (domain.ReadRequest, error) {
	now := domain.NowMillis(b.cfg.Clock)
	return identity.SignedReadRequest(domain.SignerKindDevice, spaceID, domain.TargetServiceNode, kind, targetID, nil, now, now+int64(b.cfg.TTL/time.Millisecond))
}

// ResolveSessionNode finds the node that owns a session. The cached workbench
// view is the fast path; a session that is not in the cache, such as one created
// after the last read, is resolved from authoritative node reads so command
// submission never depends only on a stale view.
func (b *Builder) ResolveSessionNode(ctx context.Context, identity *Signer, spaceID, sessionID string, last *WorkbenchView) (string, error) {
	if _, nodeID := findSession(last, sessionID); nodeID != "" {
		return nodeID, nil
	}
	resolver := b.cfg.Resolver
	if identity != nil && identity.Resolver != nil {
		resolver = identity.Resolver
	}
	if resolver == nil {
		return "", domain.Err(domain.CodeNotFound)
	}
	rr, err := b.readRequest(identity, spaceID, domain.RequestKindListManaged)
	if err != nil {
		return "", err
	}
	return resolver.ResolveSessionNode(ctx, rr, sessionID)
}

// BuildSessionDetail resolves a session from the last-known workbench view,
// then reads authoritative snapshot data through a signed node read request.
// Content that has no authoritative read in the existing contract is shown in
// the spec's unsupported state, never filled with fake data.
func (b *Builder) BuildSessionDetail(ctx context.Context, identity *Signer, spaceID, sessionID string, last *WorkbenchView) (*SessionDetailView, error) {
	s, nodeID := findSession(last, sessionID)
	if s == nil {
		return nil, domain.Err(domain.CodeNotFound)
	}
	source := b.detailFor(identity)
	if source == nil {
		return nil, domain.Err(domain.CodeUnsupportedCapability)
	}

	// Try the authoritative managed-session snapshot first. An observed-only
	// session has no managed incarnation, so the signed read fails and the
	// detail falls back to the read-only unsupported state. A managed session
	// with the same id resolves here and exposes its declared controls.
	rr, err := b.nodeReadRequest(identity, spaceID, domain.RequestKindSnapshot, s.SessionID)
	if err != nil {
		return nil, err
	}
	data, err := source.Snapshot(ctx, nodeID, rr, s.SessionID)
	if err != nil || data == nil {
		code := "internal"
		var de *domain.Error
		if errors.As(err, &de) {
			code = de.Code
		}
		detail := BuildSessionDetail(*s, nil, nil,
			DiffPreview{Status: StatusUnsupported}, nil,
			Diagnostics{ConnectionPath: "last-known", ReasonCode: RedactDiagnostics(code)})
		note := "暂无法读取终端流，请在本机 Agent CLI 查看"
		if s.IsObserved {
			note = "只读会话暂不提供终端流，请在本机 Agent CLI 查看"
		}
		detail.Terminal = TerminalUnsupported(note)
		return &detail, nil
	}

	// No terminal/file/diff read exists in the signed contract, so those areas
	// use the unsupported state even when the snapshot itself was read OK.
	detail := BuildSessionDetail(
		data.Session, nil, nil,
		DiffPreview{Status: StatusUnsupported},
		data.Approvals,
		Diagnostics{ConnectionPath: "signed-read", ProtocolStatus: "read-ok"},
	)
	detail.Terminal = TerminalUnsupported("暂不支持实时终端流，请在本机 Agent CLI 查看")
	return &detail, nil
}

func (b *Builder) directory(ctx context.Context, identity *Signer, spaceID string) (*domain.DirectorySnapshot, error) {
	rr, err := b.readRequest(identity, spaceID, domain.RequestKindDirectorySnapshot)
	if err != nil {
		return nil, err
	}
	return b.sourcesFor(identity).Directory(ctx, rr)
}

func (b *Builder) agents(ctx context.Context, identity *Signer, spaceID string) ([]AgentObservation, error) {
	rr, err := b.readRequest(identity, spaceID, domain.RequestKindListAgents)
	if err != nil {
		return nil, err
	}
	return b.sourcesFor(identity).Agents(ctx, rr)
}

func (b *Builder) sessions(ctx context.Context, identity *Signer, spaceID string) ([]SessionObservation, error) {
	rr, err := b.readRequest(identity, spaceID, domain.RequestKindListObserved)
	if err != nil {
		return nil, err
	}
	return b.sourcesFor(identity).Sessions(ctx, rr)
}

// Signer keeps the signing key behind one method set so view construction
// cannot read private material. It is implemented by client.Identity.
type Signer struct {
	ID     string
	EdPriv []byte
	Sources
	Detail   DetailSource
	Resolver NodeResolver
}

func (s *Signer) SignedReadRequest(signerKind, spaceID, targetService, requestKind, targetID string, query []byte, issuedAt, expiresAt int64) (domain.ReadRequest, error) {
	rr := domain.ReadRequest{
		SchemaVersion: 1, SpaceID: spaceID, RequestID: domain.NewID("req"), SignerKind: signerKind,
		SignerID: s.ID, TargetService: targetService, RequestKind: requestKind, TargetID: targetID,
		Query: query, IssuedAt: issuedAt, ExpiresAt: expiresAt,
	}
	if err := domain.SignReadRequest(ed25519.PrivateKey(s.EdPriv), &rr); err != nil {
		return domain.ReadRequest{}, err
	}
	return rr, nil
}

func findSession(view *WorkbenchView, sessionID string) (*SessionView, string) {
	if view == nil {
		return nil, ""
	}
	for i := range view.Nodes {
		for j := range view.Nodes[i].Sessions {
			if view.Nodes[i].Sessions[j].SessionID == sessionID {
				s := &view.Nodes[i].Sessions[j]
				return s, s.NodeID
			}
		}
	}
	return nil, ""
}

func emptyWorkbench() *WorkbenchView {
	return &WorkbenchView{
		GeneratedAt: "", Freshness: StatusEmpty, Goal: "暂无目标", Progress: "暂无进展",
		Risk: "暂无风险信息", Nodes: []NodeView{}, Status: statusText(StatusEmpty),
		Diagnostics: Diagnostics{},
	}
}

func cloneWorkbench(v *WorkbenchView) *WorkbenchView {
	if v == nil {
		return nil
	}
	c := *v
	c.Nodes = append([]NodeView(nil), v.Nodes...)
	return &c
}

func applyReadFailure(view *WorkbenchView, err error) {
	code := "internal"
	var de *domain.Error
	if errors.As(err, &de) {
		code = de.Code
	}
	view.Diagnostics.ReasonCode = code
	hasLastKnown := len(view.Nodes) > 0
	// A cached projection is never authoritative. When there is last-known data
	// it must be shown as stale regardless of why the fresh read failed.
	if hasLastKnown {
		view.Freshness = StatusStale
		view.Status = statusText(StatusStale)
		return
	}
	if code == domain.CodeUnsupportedCapability {
		view.Freshness = StatusUnsupported
		view.Status = statusText(StatusUnsupported)
		return
	}
	view.Freshness = StatusOffline
	view.Status = statusText(StatusOffline)
}

func resolveNextAction(view *WorkbenchView, fresh bool) {
	if !fresh || len(view.Nodes) == 0 {
		view.NextAction = NextAction{
			ID: "retry", Kind: "retry", Label: "重试读取", Target: "workbench", Enabled: true,
			ReasonCode: view.Diagnostics.ReasonCode,
		}
		return
	}
	hasUsable := false
	for _, n := range view.Nodes {
		for _, a := range n.Agents {
			if a.Available && len(a.ModelLabels) > 0 {
				hasUsable = true
			}
		}
	}
	if !hasUsable {
		view.NextAction = NextAction{
			ID: "configure-native-agent", Kind: "configure_native_agent",
			Label: "在本机 Agent CLI 配置模型或切换节点", Target: "workbench", Enabled: true,
		}
		return
	}
	view.NextAction = NextAction{
		ID: "open-session", Kind: "open_session", Label: "查看会话", Target: "sessions", Enabled: true,
	}
}

func buildNodes(snapshot *domain.DirectorySnapshot, agents []AgentObservation, sessions []SessionObservation, name func(string) string, now time.Time, history time.Duration) []NodeView {
	nodes := make([]NodeView, 0, len(snapshot.Nodes))
	agentByID := map[string][]AgentObservation{}
	for _, a := range agents {
		// Agents are reported per node by the node-scoped read. In the shared
		// view the node id is carried in the observation's capability prefix.
		nodeID := nodeIDFromCapability(a.Capabilities)
		agentByID[nodeID] = append(agentByID[nodeID], a)
	}
	sessionByID := map[string][]SessionObservation{}
	for _, s := range sessions {
		sessionByID[s.NodeID] = append(sessionByID[s.NodeID], s)
	}
	for _, n := range snapshot.Nodes {
		if n.Status != domain.StatusActive {
			continue
		}
		nv := NodeView{
			DisplayName: n.Name,
			Connection:  connectionFromEndpoints(n.Endpoints, now, history),
			LastSeen:    unixMilli(now.Add(-history)),
			Reachable:   len(n.Endpoints) > 0,
			Agents:      []AgentView{},
			Sessions:    []SessionView{},
		}
		if nv.DisplayName == "" && name != nil {
			nv.DisplayName = name(n.NodeID)
		}
		for _, a := range agentByID[n.NodeID] {
			av := AgentView{
				Name: a.Agent, Available: a.Available, Status: StatusSuccess,
				ModelLabels: append([]string(nil), a.Models...), Capabilities: append([]string(nil), a.Capabilities...),
			}
			if !a.Available || len(a.Models) == 0 {
				av.Status = StatusUnsupported
				av.UnavailableReason = "当前没有可用的模型组合"
			}
			nv.Agents = append(nv.Agents, av)
		}
		for _, s := range sessionByID[n.NodeID] {
			sv := SessionView{
				SessionID: s.SessionID, Adapter: s.Adapter, ModelLabel: s.ModelLabel,
				State: s.State, Capabilities: append([]string(nil), s.Capabilities...),
				IsObserved: s.IsObserved, Summary: s.Summary, NodeID: s.NodeID,
				UpdatedAt: unixMilli(s.UpdatedAt),
			}
			if s.IsObserved {
				sv.CapabilityNotes = append(sv.CapabilityNotes, "这是已有会话，只能查看")
			}
			nv.Sessions = append(nv.Sessions, sv)
		}
		nodes = append(nodes, nv)
	}
	return nodes
}

func nodeIDFromCapability(caps []string) string {
	for _, c := range caps {
		if strings.HasPrefix(c, "node:") {
			return strings.TrimPrefix(c, "node:")
		}
	}
	return ""
}

func connectionFromEndpoints(eps []domain.EndpointHint, now time.Time, history time.Duration) Connection {
	if len(eps) == 0 {
		return ConnectionOffline
	}
	for _, ep := range eps {
		if ep.Kind == domain.EndpointKindLAN {
			return ConnectionLAN
		}
	}
	for _, ep := range eps {
		if ep.Kind == domain.EndpointKindTailscale {
			return ConnectionLAN
		}
	}
	return ConnectionRelay
}

// RedactDiagnostics removes key-like material from a diagnostic string before
// it is cached or shown in the collapsed panel.
func RedactDiagnostics(s string) string {
	lower := strings.ToLower(s)
	for _, marker := range []string{"api_key", "private_key", "secret", "token", "password"} {
		if strings.Contains(lower, marker) {
			return "[redacted]"
		}
	}
	return s
}

// Fingerprint produces a short, non-reversible display fingerprint.
func Fingerprint(pub []byte) string {
	sum := sha256.Sum256(pub)
	return hex.EncodeToString(sum[:6])
}

// CommandState is a small state machine. Only a matching, terminal command
// result can advance in_progress; duplicate or late results are ignored.
type CommandState string

const (
	CommandIdle       CommandState = "idle"
	CommandInProgress CommandState = "in_progress"
	CommandSuccess    CommandState = "success"
	CommandFailure    CommandState = "failure"
)

type CommandTracker struct {
	mu     sync.RWMutex
	states map[string]CommandState
}

func NewCommandTracker() *CommandTracker {
	return &CommandTracker{states: map[string]CommandState{}}
}

func (t *CommandTracker) Submit(commandID string) {
	t.mu.Lock()
	defer t.mu.Unlock()
	t.states[commandID] = CommandInProgress
}

func (t *CommandTracker) Apply(commandID, status string) {
	t.mu.Lock()
	defer t.mu.Unlock()
	current := t.states[commandID]
	if current != CommandInProgress || current.IsTerminal() {
		return
	}
	switch status {
	case domain.CommandCompleted:
		t.states[commandID] = CommandSuccess
	case domain.CommandFailed, domain.CommandRejected:
		t.states[commandID] = CommandFailure
	}
}

func (t *CommandTracker) State(commandID string) CommandState {
	t.mu.RLock()
	defer t.mu.RUnlock()
	if s, ok := t.states[commandID]; ok {
		return s
	}
	return CommandIdle
}

func (s CommandState) IsTerminal() bool { return s == CommandSuccess || s == CommandFailure }

// SortNodes keeps the view stable for keyboard navigation.
func SortNodes(nodes []NodeView) {
	sort.SliceStable(nodes, func(i, j int) bool { return nodes[i].DisplayName < nodes[j].DisplayName })
}
