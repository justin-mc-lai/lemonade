package desktop

import (
	"context"
	"crypto/ed25519"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"sort"
	"strings"
	"sync"
	"time"

	"github.com/lemonade-app/lemonade/internal/domain"
)

// ScheduleNote is the single user-facing explanation for scheduled tasks.
const ScheduleNote = "定时任务尚未接入，当前版本不提供创建或开关"

// Source is the smallest surface the view builder needs. The adapter in app.go
// satisfies it with internal/client; tests can satisfy it with local fakes.
// All reads include a signed ReadRequest created by the desktop identity.
type Sources interface {
	Directory(ctx context.Context, rr domain.ReadRequest) (*domain.DirectorySnapshot, error)
	Agents(ctx context.Context, rr domain.ReadRequest) ([]AgentObservation, error)
	Sessions(ctx context.Context, rr domain.ReadRequest) ([]SessionObservation, error)
}

type AgentObservation struct {
	Agent          string
	NodeID         string
	Version        string
	Installed      bool
	Available      bool
	Status         string
	Availability   string
	ReasonCode     string
	Models         []string
	ModelOptions   []ModelOption
	ModelSelection string
	Restrictions   []string
	Capabilities   []string
}

type SessionObservation struct {
	SessionID        string
	Adapter          string
	ModelLabel       string
	State            string
	Capabilities     []string
	IsObserved       bool
	Title            string
	Summary          string
	EventCount       int
	RestoreSupported bool
	NodeID           string
	UpdatedAt        time.Time
}

// NodeResolver resolves a session to the node that owns it from an
// authoritative read. The desktop ClientAdapter implements it with the signed
// managed-session list; it never accepts a client-supplied node id.
type NodeResolver interface {
	ResolveSessionNode(ctx context.Context, rr domain.ReadRequest, sessionID string) (string, error)
}

// AgentNodeResolver is the optional authoritative resolver for managed starts.
// It returns the node that has an available agent with the requested
// capability, or a stable domain error.
type AgentNodeResolver interface {
	ResolveAgentNode(ctx context.Context, rr domain.ReadRequest, adapterName, commandType string) (string, error)
	AgentModels(ctx context.Context, rr domain.ReadRequest, nodeID, adapterName string) ([]ModelOption, error)
}

// ObservedNodeResolver locates the node that owns a read-only native session
// and confirms whether it can be restored as a managed session.
type ObservedNodeResolver interface {
	ResolveObservedSessionNode(ctx context.Context, rr domain.ReadRequest, adapterName, nativeSessionID string) (string, error)
}

// SessionNoticeSource reports per-adapter read failures recorded during the
// last signed session read.
type SessionNoticeSource interface {
	SessionNotices() []SessionNotice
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

// DetailRef is the backend-only mapping behind an opaque detail key.
type DetailRef struct {
	NodeID    string
	SessionID string
	Adapter   string
	Observed  bool
}

// Builder produces user-facing views from signed reads.
type Builder struct {
	cfg Config

	mu      sync.Mutex
	details map[string]DetailRef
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
	return &Builder{cfg: cfg, details: map[string]DetailRef{}}
}

func (b *Builder) clock() domain.Clock {
	if b.cfg.Clock != nil {
		return b.cfg.Clock
	}
	return domain.RealClock{}
}

func (b *Builder) ttl() time.Duration {
	if b.cfg.TTL > 0 {
		return b.cfg.TTL
	}
	return 5 * time.Minute
}

func (b *Builder) history() time.Duration {
	if b.cfg.History > 0 {
		return b.cfg.History
	}
	return 5 * time.Minute
}

func (b *Builder) sourcesFor(identity *Signer) Sources {
	if identity != nil && identity.Sources != nil {
		return identity.Sources
	}
	if b.cfg.Sources != nil {
		return b.cfg.Sources
	}
	return &noSources{}
}

func (b *Builder) detailFor(identity *Signer) DetailSource {
	if identity != nil && identity.Detail != nil {
		return identity.Detail
	}
	return b.cfg.Detail
}

func (b *Builder) resolverFor(identity *Signer) NodeResolver {
	if identity != nil && identity.Resolver != nil {
		return identity.Resolver
	}
	return b.cfg.Resolver
}

// DetailKey derives the opaque API handle for a session. It is a local handle,
// not a node or control-plane identifier.
func DetailKey(nodeID, adapter, sessionID string) string {
	sum := sha256.Sum256([]byte(nodeID + "\x00" + adapter + "\x00" + sessionID))
	return "dk_" + hex.EncodeToString(sum[:])[:16]
}

func (b *Builder) registerDetail(key string, ref DetailRef) {
	if key == "" {
		return
	}
	b.mu.Lock()
	if b.details == nil {
		b.details = map[string]DetailRef{}
	}
	b.details[key] = ref
	b.mu.Unlock()
}

// LookupDetail returns the backend-only mapping for an opaque detail key.
func (b *Builder) LookupDetail(key string) (DetailRef, bool) {
	if b == nil || key == "" {
		return DetailRef{}, false
	}
	b.mu.Lock()
	defer b.mu.Unlock()
	ref, ok := b.details[key]
	return ref, ok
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
	now := b.clock().Now()
	view := cloneWorkbench(last)
	if view == nil {
		view = emptyWorkbench()
	}
	view.ScheduleState = StatusUnsupported
	view.ScheduleNote = ScheduleNote
	if view.SessionNotices == nil {
		view.SessionNotices = []SessionNotice{}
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

	view.Nodes = b.buildNodes(snapshot, agents, sessions, b.cfg.NodeName, now, b.history())
	view.Freshness = StatusSuccess
	view.Status = statusText(StatusSuccess)
	view.LastObservedAt = unixMilli(now)
	view.SessionNotices = []SessionNotice{}
	if ns, ok := b.sourcesFor(identity).(SessionNoticeSource); ok {
		if got := ns.SessionNotices(); len(got) > 0 {
			view.SessionNotices = append([]SessionNotice(nil), got...)
		}
	}
	// Diagnostics stay redacted and internal-only; no raw endpoint or key data.
	view.Diagnostics = Diagnostics{
		ConnectionPath:   "本机节点",
		ProtocolStatus:   "连接状态正常",
		KeyFingerprint:   signerFingerprint(identity),
		WorkspaceSummary: workspaceSummary(view),
	}
	resolveNextAction(view, true)
	return view, nil
}

func signerFingerprint(identity *Signer) string {
	if identity == nil || len(identity.EdPriv) != ed25519.PrivateKeySize {
		return ""
	}
	pub := ed25519.PrivateKey(identity.EdPriv).Public().(ed25519.PublicKey)
	return Fingerprint(pub)
}

func workspaceSummary(view *WorkbenchView) string {
	if view == nil {
		return ""
	}
	agents, sessions := 0, 0
	for _, n := range view.Nodes {
		agents += len(n.Agents)
		sessions += len(n.Sessions)
	}
	return fmt.Sprintf("%d 台设备，%d 个 Agent，%d 个会话", len(view.Nodes), agents, sessions)
}

func (b *Builder) readRequest(identity *Signer, spaceID, kind string) (domain.ReadRequest, error) {
	now := domain.NowMillis(b.clock())
	return identity.SignedReadRequest(domain.SignerKindDevice, spaceID, domain.TargetServiceControl, kind, spaceID, nil, now, now+int64(b.ttl()/time.Millisecond))
}

func (b *Builder) nodeReadRequest(identity *Signer, spaceID, kind, targetID string) (domain.ReadRequest, error) {
	now := domain.NowMillis(b.clock())
	return identity.SignedReadRequest(domain.SignerKindDevice, spaceID, domain.TargetServiceNode, kind, targetID, nil, now, now+int64(b.ttl()/time.Millisecond))
}

// ResolveSessionNode finds the node that owns a session. The cached workbench
// view is the fast path; a session that is not in the cache, such as one created
// after the last read, is resolved from authoritative node reads so command
// submission never depends only on a stale view. Read-only observed sessions
// are never writable and resolve to unsupported_capability.
func (b *Builder) ResolveSessionNode(ctx context.Context, identity *Signer, spaceID, sessionID string, last *WorkbenchView) (string, error) {
	if s, nodeID := findSession(last, sessionID); s != nil {
		if s.IsObserved {
			return "", domain.Err(domain.CodeUnsupportedCapability)
		}
		if nodeID != "" {
			return nodeID, nil
		}
	}
	resolver := b.resolverFor(identity)
	if resolver == nil {
		return "", domain.Err(domain.CodeNotFound)
	}
	rr, err := b.readRequest(identity, spaceID, domain.RequestKindListManaged)
	if err != nil {
		return "", err
	}
	nodeID, err := resolver.ResolveSessionNode(ctx, rr, sessionID)
	if err == nil {
		return nodeID, nil
	}
	if isDomainCode(err, domain.CodeNotFound) && last != nil {
		for i := range last.Nodes {
			for _, s := range last.Nodes[i].Sessions {
				if s.IsObserved && (s.SessionID == sessionID || s.DetailKey == sessionID) {
					return "", domain.Err(domain.CodeUnsupportedCapability)
				}
			}
		}
	}
	return "", err
}

// ResolveAgentNode picks the node with an available agent that declares the
// requested capability. The cached workbench is checked first, then each node
// is read with a signed ListAgents. The node id stays backend-only.
func (b *Builder) ResolveAgentNode(ctx context.Context, identity *Signer, spaceID, adapterName, commandType string, last *WorkbenchView) (string, error) {
	if adapterName == "" || commandType == "" {
		return "", domain.Err(domain.CodeInvalidPayload)
	}
	cacheFound := false
	var candidates []string
	if last != nil {
		for i := range last.Nodes {
			nodeID := last.Nodes[i].NodeID
			for _, a := range last.Nodes[i].Agents {
				if a.Name != adapterName {
					continue
				}
				cacheFound = true
				if a.Available && len(a.Models) > 0 && containsString(a.Capabilities, commandType) && nodeID != "" {
					candidates = append(candidates, nodeID)
				}
			}
		}
	}
	if len(candidates) > 0 {
		sort.Strings(candidates)
		return candidates[0], nil
	}
	resolver := b.resolverFor(identity)
	if ar, ok := resolver.(AgentNodeResolver); ok && identity != nil {
		rr, err := b.readRequest(identity, spaceID, domain.RequestKindListAgents)
		if err != nil {
			return "", err
		}
		nodeID, err := ar.ResolveAgentNode(ctx, rr, adapterName, commandType)
		if err == nil {
			return nodeID, nil
		}
		if !isDomainCode(err, domain.CodeNotFound) && !isDomainCode(err, domain.CodeUnsupportedCapability) {
			return "", err
		}
		if cacheFound || isDomainCode(err, domain.CodeUnsupportedCapability) {
			return "", domain.Err(domain.CodeUnsupportedCapability)
		}
		return "", domain.Err(domain.CodeNotFound)
	}
	if cacheFound {
		return "", domain.Err(domain.CodeUnsupportedCapability)
	}
	return "", domain.Err(domain.CodeNotFound)
}

// AgentModels returns the real model options reported by a node's probe. The
// cached workbench is used when it carries the node's agent; otherwise a signed
// ListAgents read is performed.
func (b *Builder) AgentModels(ctx context.Context, identity *Signer, spaceID, nodeID, adapterName string, last *WorkbenchView) ([]ModelOption, error) {
	if nodeID == "" || adapterName == "" {
		return nil, domain.Err(domain.CodeInvalidPayload)
	}
	if last != nil {
		for i := range last.Nodes {
			if last.Nodes[i].NodeID != nodeID {
				continue
			}
			for _, a := range last.Nodes[i].Agents {
				if a.Name == adapterName && len(a.Models) > 0 {
					return append([]ModelOption(nil), a.Models...), nil
				}
			}
		}
	}
	resolver := b.resolverFor(identity)
	if ar, ok := resolver.(AgentNodeResolver); ok && identity != nil {
		rr, err := b.readRequest(identity, spaceID, domain.RequestKindListAgents)
		if err != nil {
			return nil, err
		}
		return ar.AgentModels(ctx, rr, nodeID, adapterName)
	}
	return nil, domain.Err(domain.CodeNotFound)
}

// ResolveObservedSessionNode locates the node that owns a read-only native
// session and confirms the adapter reports it as restorable. Found but not
// restorable returns unsupported_capability; absent returns not_found.
func (b *Builder) ResolveObservedSessionNode(ctx context.Context, identity *Signer, spaceID, adapterName, nativeSessionID string, last *WorkbenchView) (string, error) {
	if adapterName == "" || nativeSessionID == "" {
		return "", domain.Err(domain.CodeInvalidPayload)
	}
	if last != nil {
		for i := range last.Nodes {
			for _, s := range last.Nodes[i].Sessions {
				if !s.IsObserved || s.Adapter != adapterName || s.SessionID != nativeSessionID {
					continue
				}
				if !s.RestoreSupported {
					return "", domain.Err(domain.CodeUnsupportedCapability)
				}
				nodeID := s.NodeID
				if nodeID == "" {
					nodeID = last.Nodes[i].NodeID
				}
				if nodeID != "" {
					return nodeID, nil
				}
			}
		}
	}
	resolver := b.resolverFor(identity)
	if or, ok := resolver.(ObservedNodeResolver); ok && identity != nil {
		rr, err := b.readRequest(identity, spaceID, domain.RequestKindListObserved)
		if err != nil {
			return "", err
		}
		return or.ResolveObservedSessionNode(ctx, rr, adapterName, nativeSessionID)
	}
	return "", domain.Err(domain.CodeNotFound)
}

// BuildSessionDetail resolves a session from the last-known workbench view,
// then reads authoritative data through signed node read requests. Observed
// sessions use the observed-session read and stay read-only. Content that has
// no authoritative read stays in the unsupported state; a failed read returns a
// safe failure view with a retry action instead of invented or cached events.
func (b *Builder) BuildSessionDetail(ctx context.Context, identity *Signer, spaceID, sessionID string, last *WorkbenchView) (*SessionDetailView, error) {
	s, nodeID := b.findSessionRef(last, sessionID)
	if s == nil {
		return nil, domain.Err(domain.CodeNotFound)
	}
	source := b.detailFor(identity)
	if source == nil {
		return safeDetailFailure(*s, nodeID, domain.CodeUnsupportedCapability, s.IsObserved), nil
	}
	if s.IsObserved {
		return b.buildObservedDetail(ctx, identity, spaceID, source, *s, nodeID, last)
	}
	return b.buildManagedDetail(ctx, identity, spaceID, source, *s, nodeID, last)
}

// ResolveSessionTarget maps a detail key or raw session id to the real
// session id, node and observed flag. The mapping is backend-only.
func (b *Builder) ResolveSessionTarget(key string, last *WorkbenchView) (sessionID, nodeID, adapter string, observed bool) {
	if ref, ok := b.LookupDetail(key); ok {
		return ref.SessionID, ref.NodeID, ref.Adapter, ref.Observed
	}
	if s, n := findSession(last, key); s != nil {
		return s.SessionID, n, s.Adapter, s.IsObserved
	}
	return key, "", "", false
}

func (b *Builder) findSessionRef(view *WorkbenchView, key string) (*SessionView, string) {
	if view == nil {
		return nil, ""
	}
	var ref *DetailRef
	if strings.HasPrefix(key, "dk_") {
		if d, ok := b.LookupDetail(key); ok {
			ref = &d
		}
	}
	for i := range view.Nodes {
		for j := range view.Nodes[i].Sessions {
			s := &view.Nodes[i].Sessions[j]
			match := s.DetailKey == key || s.SessionID == key
			if !match && ref != nil && s.SessionID == ref.SessionID && (s.NodeID == ref.NodeID || s.NodeID == "" || ref.NodeID == "") {
				match = true
			}
			if !match {
				continue
			}
			nodeID := s.NodeID
			if nodeID == "" {
				nodeID = view.Nodes[i].NodeID
			}
			if nodeID == "" && ref != nil {
				nodeID = ref.NodeID
			}
			return s, nodeID
		}
	}
	return nil, ""
}

func (b *Builder) buildObservedDetail(ctx context.Context, identity *Signer, spaceID string, source DetailSource, s SessionView, nodeID string, last *WorkbenchView) (*SessionDetailView, error) {
	od, ok := source.(ObservedDetailSource)
	if !ok {
		return b.buildSnapshotFallback(ctx, identity, spaceID, source, s, nodeID, last)
	}
	if nodeID == "" {
		if resolved, err := b.resolveObservedNode(ctx, identity, spaceID, s.Adapter, s.SessionID, last); err == nil {
			nodeID = resolved
		}
	}
	if nodeID == "" {
		return safeDetailFailure(s, "", domain.CodePathUnavailable, true), nil
	}
	rr, err := b.nodeReadRequest(identity, spaceID, domain.RequestKindObservedSession, s.Adapter+":"+s.SessionID)
	if err != nil {
		return safeDetailFailure(s, nodeID, errorCode(err), true), nil
	}
	data, err := od.ObservedSession(ctx, nodeID, rr, s.Adapter, s.SessionID)
	if err != nil || data == nil {
		code := domain.CodeInternal
		if err != nil {
			code = errorCode(err)
		}
		return safeDetailFailure(s, nodeID, code, true), nil
	}
	meta := data.Session
	meta.ReadOnly = true
	s.Title = meta.Title
	s.Summary = meta.Summary
	if meta.Model != "" {
		s.ModelLabel = meta.Model
	}
	if meta.UpdatedAt != "" {
		s.UpdatedAt = meta.UpdatedAt
	}
	s.EventCount = meta.EventCount
	s.RestoreSupported = meta.RestoreSupported
	s.IsObserved = true
	s.ReadOnly = true
	s.Capabilities = []string{}
	s.CapabilityNotes = []string{"这是已有会话，只能查看"}
	if s.DetailKey == "" {
		s.DetailKey = DetailKey(nodeID, s.Adapter, s.SessionID)
	}
	s.NodeID = nodeID
	events := make([]ObservedEventView, 0, len(data.Events))
	events = append(events, data.Events...)
	detail := BuildSessionDetail(s, nil, nil, DiffPreview{Status: StatusUnsupported}, []ApprovalView{}, Diagnostics{
		ConnectionPath: "本机节点", ProtocolStatus: "连接状态正常", KeyFingerprint: signerFingerprint(identity),
	})
	detail.Terminal = TerminalUnsupported("只读会话暂不提供终端流，请在本机 Agent CLI 查看")
	detail.ObservedSession = &meta
	detail.ObservedEvents = events
	detail.DetailStatus = StatusSuccess
	detail.NextAction = nil
	return &detail, nil
}

func (b *Builder) resolveObservedNode(ctx context.Context, identity *Signer, spaceID, adapterName, nativeSessionID string, last *WorkbenchView) (string, error) {
	if last != nil {
		for i := range last.Nodes {
			for _, s := range last.Nodes[i].Sessions {
				if s.IsObserved && s.Adapter == adapterName && s.SessionID == nativeSessionID {
					if s.NodeID != "" {
						return s.NodeID, nil
					}
					if last.Nodes[i].NodeID != "" {
						return last.Nodes[i].NodeID, nil
					}
				}
			}
		}
	}
	resolver := b.resolverFor(identity)
	if or, ok := resolver.(ObservedNodeResolver); ok && identity != nil {
		rr, err := b.readRequest(identity, spaceID, domain.RequestKindListObserved)
		if err != nil {
			return "", err
		}
		return or.ResolveObservedSessionNode(ctx, rr, adapterName, nativeSessionID)
	}
	return "", domain.Err(domain.CodeNotFound)
}

// buildSnapshotFallback keeps the original managed-snapshot path for detail
// sources that do not implement ObservedDetailSource (legacy test doubles).
func (b *Builder) buildSnapshotFallback(ctx context.Context, identity *Signer, spaceID string, source DetailSource, s SessionView, nodeID string, last *WorkbenchView) (*SessionDetailView, error) {
	if nodeID == "" {
		if resolved, err := b.ResolveSessionNode(ctx, identity, spaceID, s.SessionID, last); err == nil {
			nodeID = resolved
		}
	}
	rr, err := b.nodeReadRequest(identity, spaceID, domain.RequestKindSnapshot, s.SessionID)
	if err != nil {
		return nil, err
	}
	data, err := source.Snapshot(ctx, nodeID, rr, s.SessionID)
	if err != nil || data == nil {
		code := domain.CodeInternal
		if err != nil {
			code = errorCode(err)
		}
		return safeDetailFailure(s, nodeID, code, s.IsObserved), nil
	}
	return b.managedDetailFromSnapshot(identity, s, nodeID, data), nil
}

func (b *Builder) buildManagedDetail(ctx context.Context, identity *Signer, spaceID string, source DetailSource, s SessionView, nodeID string, last *WorkbenchView) (*SessionDetailView, error) {
	if nodeID == "" {
		if resolved, err := b.ResolveSessionNode(ctx, identity, spaceID, s.SessionID, last); err == nil {
			nodeID = resolved
		}
	}
	if nodeID == "" {
		return safeDetailFailure(s, "", domain.CodePathUnavailable, false), nil
	}
	rr, err := b.nodeReadRequest(identity, spaceID, domain.RequestKindSnapshot, s.SessionID)
	if err != nil {
		return safeDetailFailure(s, nodeID, errorCode(err), false), nil
	}
	data, err := source.Snapshot(ctx, nodeID, rr, s.SessionID)
	if err != nil || data == nil {
		code := domain.CodeInternal
		if err != nil {
			code = errorCode(err)
		}
		return safeDetailFailure(s, nodeID, code, false), nil
	}
	return b.managedDetailFromSnapshot(identity, s, nodeID, data), nil
}

func (b *Builder) managedDetailFromSnapshot(identity *Signer, cached SessionView, nodeID string, data *SnapshotData) *SessionDetailView {
	merged := data.Session
	merged.SessionID = cached.SessionID
	merged.NodeID = nodeID
	if merged.Adapter == "" {
		merged.Adapter = cached.Adapter
	}
	if merged.ModelLabel == "" {
		merged.ModelLabel = cached.ModelLabel
	}
	if merged.State == "" {
		merged.State = cached.State
	}
	if merged.DetailKey == "" {
		merged.DetailKey = cached.DetailKey
	}
	if merged.DetailKey == "" {
		merged.DetailKey = DetailKey(nodeID, merged.Adapter, merged.SessionID)
	}
	b.registerDetail(merged.DetailKey, DetailRef{NodeID: nodeID, SessionID: merged.SessionID, Adapter: merged.Adapter, Observed: false})
	merged.IsObserved = false
	merged.ReadOnly = false
	merged.Title = ""
	merged.Summary = ""
	merged.EventCount = 0
	merged.RestoreSupported = false
	if len(merged.Capabilities) == 0 && len(cached.Capabilities) > 0 {
		merged.Capabilities = append([]string(nil), cached.Capabilities...)
	}
	detail := BuildSessionDetail(
		merged, nil, nil,
		DiffPreview{Status: StatusUnsupported},
		data.Approvals,
		Diagnostics{
			ConnectionPath: "本机节点", ProtocolStatus: "连接状态正常", KeyFingerprint: signerFingerprint(identity),
		},
	)
	detail.Terminal = TerminalUnsupported("暂不支持实时终端流，请在本机 Agent CLI 查看")
	detail.ObservedEvents = []ObservedEventView{}
	detail.DetailStatus = StatusSuccess
	return &detail
}

// safeDetailFailure builds the HTTP 200 safe failure view for a session that
// exists but whose signed read failed. It never exposes cached events or
// fabricated controls.
func safeDetailFailure(s SessionView, nodeID, code string, observed bool) *SessionDetailView {
	status := StatusFailure
	if offlineLikeCode(code) {
		status = StatusOffline
	}
	base := s
	if observed {
		base.IsObserved = true
		base.ReadOnly = true
		base.Capabilities = []string{}
		base.CapabilityNotes = []string{"这是已有会话，只能查看"}
	} else {
		base.IsObserved = false
		base.ReadOnly = false
		base.Capabilities = []string{}
	}
	if base.DetailKey == "" {
		base.DetailKey = DetailKey(nodeID, base.Adapter, base.SessionID)
	}
	detail := BuildSessionDetail(base, nil, nil, DiffPreview{Status: StatusUnsupported}, []ApprovalView{}, Diagnostics{
		ConnectionPath: "上次记录", ProtocolStatus: "连接状态异常", ReasonCode: code, ReasonNote: reasonNote(code),
	})
	note := "读取会话详情失败，请重试"
	if observed {
		note = "读取只读会话失败，请重试"
		detail.Terminal = TerminalUnsupported("只读会话暂不提供终端流，请在本机 Agent CLI 查看")
	} else {
		detail.Terminal = TerminalUnsupported("暂无法读取终端流，请在本机 Agent CLI 查看")
	}
	if offlineLikeCode(code) {
		note = "暂时无法连接节点，请稍后重试"
	}
	detail.ObservedEvents = []ObservedEventView{}
	detail.DetailStatus = status
	detail.DetailNote = note
	detail.NextAction = &NextAction{ID: "retry", Kind: "retry", Label: "重试读取", Target: "session_detail", Enabled: true}
	return &detail
}

func offlineLikeCode(code string) bool {
	switch code {
	case domain.CodePathUnavailable, domain.CodeControlPlaneOffline, domain.CodeRelayUnavailable,
		domain.CodeAuthorizationUnavailable, domain.CodeAgentUnavailable, domain.CodeSlowConsumer,
		domain.CodeReadExpired, domain.CodeMembershipNotActive, domain.CodeMembershipRevoked,
		domain.CodeRoleDenied, domain.CodeNodeOutOfScope, domain.CodeForbidden, domain.CodeUnauthenticated,
		domain.CodeInternal:
		return true
	}
	return false
}

func errorCode(err error) string {
	if err == nil {
		return ""
	}
	var de *domain.Error
	if errors.As(err, &de) {
		return de.Code
	}
	return domain.CodeInternal
}

func isDomainCode(err error, code string) bool {
	if err == nil {
		return false
	}
	var de *domain.Error
	if errors.As(err, &de) {
		return de.Code == code
	}
	return false
}

func containsString(list []string, v string) bool {
	for _, item := range list {
		if item == v {
			return true
		}
	}
	return false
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
			s := &view.Nodes[i].Sessions[j]
			if s.SessionID == sessionID || (s.DetailKey != "" && s.DetailKey == sessionID) {
				nodeID := s.NodeID
				if nodeID == "" {
					nodeID = view.Nodes[i].NodeID
				}
				return s, nodeID
			}
		}
	}
	return nil, ""
}

func emptyWorkbench() *WorkbenchView {
	return &WorkbenchView{
		GeneratedAt: "", Freshness: StatusEmpty, Goal: "暂无目标", Progress: "暂无进展",
		Risk: "暂无风险信息", Nodes: []NodeView{}, Status: statusText(StatusEmpty),
		SessionNotices: []SessionNotice{}, ScheduleState: StatusUnsupported, ScheduleNote: ScheduleNote,
		Diagnostics: Diagnostics{},
	}
}

func cloneWorkbench(v *WorkbenchView) *WorkbenchView {
	if v == nil {
		return nil
	}
	c := *v
	c.Nodes = make([]NodeView, len(v.Nodes))
	for i := range v.Nodes {
		n := v.Nodes[i]
		n.Agents = make([]AgentView, len(v.Nodes[i].Agents))
		for j, a := range v.Nodes[i].Agents {
			a.ModelLabels = append([]string{}, a.ModelLabels...)
			a.Models = append([]ModelOption{}, a.Models...)
			a.Capabilities = append([]string{}, a.Capabilities...)
			a.Restrictions = append([]string{}, a.Restrictions...)
			n.Agents[j] = a
		}
		n.Sessions = make([]SessionView, len(v.Nodes[i].Sessions))
		for j, s := range v.Nodes[i].Sessions {
			s.Capabilities = append([]string{}, s.Capabilities...)
			s.CapabilityNotes = append([]string{}, s.CapabilityNotes...)
			n.Sessions[j] = s
		}
		c.Nodes[i] = n
	}
	c.SessionNotices = append([]SessionNotice{}, v.SessionNotices...)
	return &c
}

func applyReadFailure(view *WorkbenchView, err error) {
	code := errorCode(err)
	view.Diagnostics.ReasonCode = code
	view.Diagnostics.ReasonNote = reasonNote(code)
	view.Diagnostics.ProtocolStatus = "连接状态异常"
	hasLastKnown := len(view.Nodes) > 0
	if hasLastKnown {
		view.Diagnostics.ConnectionPath = "上次记录"
		view.Freshness = StatusStale
		view.Status = statusText(StatusStale)
		return
	}
	view.Diagnostics.ConnectionPath = "未连接"
	// A cached projection is never authoritative. When there is last-known data
	// it must be shown as stale regardless of why the fresh read failed.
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

var exposedAgentCapabilities = map[string]bool{
	"session.start": true, "session.send_prompt": true, "session.pause": true, "session.resume": true,
	"session.stop": true, "session.interrupt": true, "approval.intercept": true, "history.discover": true,
	"probe": true, "stream.live": true, "fork": true, "checkpoint": true,
}

func whitelistAgentCapabilities(in []string) []string {
	out := []string{}
	for _, c := range in {
		if exposedAgentCapabilities[c] {
			out = appendUnique(out, c)
		}
	}
	return out
}

func agentUnavailableReason(a AgentObservation) string {
	availability := a.Availability
	if availability == "" && !a.Available {
		availability = a.Status
	}
	switch availability {
	case "needs_auth":
		return "尚未登录本机 Agent CLI"
	case "not_installed":
		return "本机尚未安装该 Agent CLI"
	case "unavailable":
		if a.ReasonCode == "agent_probe_failed" {
			return "本机 Agent CLI 探测失败，请在本机 Agent CLI 检查配置"
		}
		return "本机 Agent CLI 暂不可用"
	}
	switch a.ReasonCode {
	case "agent_not_logged_in":
		return "尚未登录本机 Agent CLI"
	case "agent_not_installed":
		return "本机尚未安装该 Agent CLI"
	case "agent_probe_failed":
		return "本机 Agent CLI 探测失败，请在本机 Agent CLI 检查配置"
	}
	return "当前没有可用的模型组合"
}

func (b *Builder) buildNodes(snapshot *domain.DirectorySnapshot, agents []AgentObservation, sessions []SessionObservation, name func(string) string, now time.Time, history time.Duration) []NodeView {
	if snapshot == nil {
		return []NodeView{}
	}
	nodes := make([]NodeView, 0, len(snapshot.Nodes))
	agentByID := map[string][]AgentObservation{}
	for _, a := range agents {
		nodeID := a.NodeID
		if nodeID == "" {
			// Older test doubles carried the node id in a capability prefix.
			nodeID = nodeIDFromCapability(a.Capabilities)
		}
		agentByID[nodeID] = append(agentByID[nodeID], a)
	}
	sessionByID := map[string][]SessionObservation{}
	for _, s := range sessions {
		nodeID := s.NodeID
		if nodeID == "" && len(snapshot.Nodes) == 1 {
			nodeID = snapshot.Nodes[0].NodeID
		}
		sessionByID[nodeID] = append(sessionByID[nodeID], s)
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
			NodeID:      n.NodeID,
		}
		if nv.DisplayName == "" && name != nil {
			nv.DisplayName = name(n.NodeID)
		}
		for _, a := range agentByID[n.NodeID] {
			labels := append([]string{}, a.Models...)
			models := append([]ModelOption{}, a.ModelOptions...)
			if len(models) == 0 {
				for _, m := range labels {
					models = append(models, ModelOption{ID: m, DisplayName: m})
				}
			}
			if len(labels) == 0 {
				for _, m := range models {
					if m.DisplayName != "" {
						labels = append(labels, m.DisplayName)
					}
				}
			}
			av := AgentView{
				Name: a.Agent, Version: a.Version, Installed: a.Installed, Available: a.Available,
				Availability: a.Availability, Status: StatusSuccess,
				ModelLabels: labels, Models: models, ModelSelection: a.ModelSelection,
				Capabilities: whitelistAgentCapabilities(a.Capabilities),
				Restrictions: append([]string{}, a.Restrictions...),
			}
			if av.Restrictions == nil {
				av.Restrictions = []string{}
			}
			if !a.Available || len(labels) == 0 || len(models) == 0 {
				av.Status = StatusUnsupported
				av.UnavailableReason = agentUnavailableReason(a)
			}
			nv.Agents = append(nv.Agents, av)
		}
		for _, s := range sessionByID[n.NodeID] {
			sv := SessionView{
				SessionID: s.SessionID, Adapter: s.Adapter, ModelLabel: s.ModelLabel,
				State: s.State, Capabilities: filterSessionCapabilities(s.Capabilities),
				IsObserved: s.IsObserved, ReadOnly: s.IsObserved, NodeID: n.NodeID,
				UpdatedAt: unixMilli(s.UpdatedAt),
			}
			if s.IsObserved {
				sv.Title = s.Title
				sv.Summary = s.Summary
				sv.EventCount = s.EventCount
				sv.RestoreSupported = s.RestoreSupported
				sv.Capabilities = []string{}
				sv.CapabilityNotes = append(sv.CapabilityNotes, "这是已有会话，只能查看")
			} else {
				sv.Title = ""
				sv.Summary = ""
				sv.EventCount = 0
				sv.RestoreSupported = false
			}
			sv.DetailKey = DetailKey(n.NodeID, s.Adapter, s.SessionID)
			b.registerDetail(sv.DetailKey, DetailRef{NodeID: n.NodeID, SessionID: s.SessionID, Adapter: s.Adapter, Observed: s.IsObserved})
			nv.Sessions = append(nv.Sessions, sv)
		}
		nodes = append(nodes, nv)
	}
	return nodes
}

func filterSessionCapabilities(in []string) []string {
	out := []string{}
	for _, c := range in {
		if strings.HasPrefix(c, "node:") || c == "" {
			continue
		}
		out = appendUnique(out, c)
	}
	return out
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

// reasonNote maps a stable backend reason code to user-facing Chinese copy.
// The raw code never reaches the main interface.
func reasonNote(code string) string {
	switch code {
	case "":
		return ""
	case domain.CodePathUnavailable, domain.CodeControlPlaneOffline, domain.CodeRelayUnavailable,
		domain.CodeAuthorizationUnavailable, domain.CodeSlowConsumer:
		return "暂时无法连接，请稍后重试"
	case domain.CodeUnsupportedCapability:
		return "当前环境暂不支持此操作"
	case domain.CodeNotFound, domain.CodeTicketNotFound:
		return "未找到对应内容"
	case domain.CodeInvalidState, domain.CodePreconditionFailed:
		return "当前状态不允许此操作"
	case domain.CodeInvalidPayload:
		return "请求内容无效"
	case domain.CodeUnauthenticated, domain.CodeForbidden, domain.CodeRoleDenied, domain.CodeNodeOutOfScope,
		domain.CodeMembershipNotActive, domain.CodeMembershipRevoked, domain.CodePermissionCeilingExceeded,
		domain.CodeInsufficientRole:
		return "当前设备没有权限执行此操作"
	case "agent_not_logged_in":
		return "本机 Agent CLI 尚未登录"
	case "agent_not_installed":
		return "本机尚未安装该 Agent CLI"
	case domain.CodeAgentUnavailable:
		return "本机 Agent CLI 暂不可用"
	case domain.CodeAgentProtocolError:
		return "本机 Agent CLI 响应异常"
	case domain.CodeOfflineWritePaused:
		return "当前离线，暂时无法提交"
	case domain.CodeApprovalExpired:
		return "审批已过期"
	case domain.CodeApprovalNotPending, domain.CodeApprovalConflict:
		return "审批状态已变化"
	case "artifact_signature_invalid":
		return "安装包签名校验未通过，未写入任何机器"
	case "artifact_checksum_mismatch":
		return "安装包校验值不一致，未写入任何机器"
	case "host_key_changed":
		return "目标机器身份已变化，已停止连接"
	case "host_key_unknown":
		return "需要先确认目标机器的主机指纹"
	case "ssh_connect_failed":
		return "无法通过 SSH 连接目标机器"
	case "auth_failed":
		return "SSH 认证失败"
	case "unsupported_os":
		return "目标机器系统暂不支持"
	case "missing_sudo":
		return "目标机器缺少 sudo 权限"
	case "node_conflict":
		return "目标机器已有冲突的节点"
	case "node_key_mismatch":
		return "目标机器节点身份不一致"
	case "service_not_started":
		return "节点服务未能启动，已回滚并撤销"
	case "runtime_path_unreachable":
		return "节点网络路径不可达，已停止接入"
	}
	return "操作未完成，请稍后重试"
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
	if t.states == nil {
		t.states = map[string]CommandState{}
	}
	t.states[commandID] = CommandInProgress
}

// TrySubmit atomically records a new in-progress command. It returns the
// existing state and false when the command was already submitted, so a
// duplicate request never enqueues a second envelope.
func (t *CommandTracker) TrySubmit(commandID string) (CommandState, bool) {
	t.mu.Lock()
	defer t.mu.Unlock()
	if t.states == nil {
		t.states = map[string]CommandState{}
	}
	if s, ok := t.states[commandID]; ok {
		return s, false
	}
	t.states[commandID] = CommandInProgress
	return CommandInProgress, true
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
