package desktop

import (
	"context"
	"crypto/ed25519"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"sort"
	"strings"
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

// Config controls read lifetime and cached projection handling.
type Config struct {
	Clock    domain.Clock
	TTL      time.Duration
	History  time.Duration
	NodeName func(nodeID string) string
	Sources  Sources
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
func (b *Builder) BuildWorkbench(ctx context.Context, identity *Signer, spaceID string, last *WorkbenchView) (*WorkbenchView, error) {
	now := b.cfg.Clock.Now()
	view := cloneWorkbench(last)
	if view == nil {
		view = emptyWorkbench()
	}
	view.GeneratedAt = unixMilli(now)
	view.Status = statusText(StatusLoading)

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
	view.Diagnostics = Diagnostics{ConnectionPath: "last-known", ProtocolStatus: "read-ok"}
	resolveNextAction(view, true)
	return view, nil
}

func (b *Builder) readRequest(identity *Signer, spaceID, kind string) (domain.ReadRequest, error) {
	now := domain.NowMillis(b.cfg.Clock)
	return identity.SignedReadRequest(domain.SignerKindDevice, spaceID, domain.TargetServiceControl, kind, spaceID, nil, now, now+int64(b.cfg.TTL/time.Millisecond))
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
	if code == domain.CodePathUnavailable || code == domain.CodeRelayUnavailable ||
		code == domain.CodeAuthorizationUnavailable || code == domain.CodeCredentialExpired {
		view.Freshness = StatusOffline
		view.Status = statusText(StatusOffline)
		view.Diagnostics.ReasonCode = code
		return
	}
	if code == domain.CodeUnsupportedCapability {
		view.Freshness = StatusUnsupported
		view.Status = statusText(StatusUnsupported)
		view.Diagnostics.ReasonCode = code
		return
	}
	if len(view.Nodes) > 0 {
		view.Freshness = StatusStale
		view.Status = statusText(StatusStale)
	} else {
		view.Freshness = StatusOffline
		view.Status = statusText(StatusOffline)
	}
	view.Diagnostics.ReasonCode = code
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
	states map[string]CommandState
}

func NewCommandTracker() *CommandTracker {
	return &CommandTracker{states: map[string]CommandState{}}
}

func (t *CommandTracker) Submit(commandID string) {
	t.states[commandID] = CommandInProgress
}

func (t *CommandTracker) Apply(commandID, status string) {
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
