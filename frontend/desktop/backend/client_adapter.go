package desktop

import (
	"context"
	"crypto/ed25519"
	"errors"
	"sort"
	"strings"
	"sync"
	"time"

	"connectrpc.com/connect"
	"github.com/lemonade-app/lemonade/internal/client"
	"github.com/lemonade-app/lemonade/internal/domain"
	lemonadev1 "github.com/lemonade-app/lemonade/internal/protocol/gen/lemonade/v1"
)

// DetailSource is the on-demand read surface used by session detail. It uses
// the same signed ReadRequest contract as the workbench reads.
type DetailSource interface {
	Snapshot(ctx context.Context, nodeID string, rr domain.ReadRequest, sessionID string) (*SnapshotData, error)
	CommandResult(ctx context.Context, nodeID string, rr domain.ReadRequest, commandID string) (*CommandResultData, error)
}

// ObservedDetailSource is the optional read surface for read-only native
// sessions. Detail sources that do not implement it keep the legacy snapshot
// fallback used by older test doubles.
type ObservedDetailSource interface {
	ObservedSession(ctx context.Context, nodeID string, rr domain.ReadRequest, adapterName, nativeSessionID string) (*ObservedSessionData, error)
}

// SnapshotData is the redacted projection of a node snapshot. It contains no
// absolute paths, terminal body, or raw event payloads.
type SnapshotData struct {
	Session      SessionView
	Approvals    []ApprovalView
	Capabilities []string
}

// ObservedSessionData is the normalized read of one observed native session.
type ObservedSessionData struct {
	Session ObservedSessionMeta
	Events  []ObservedEventView
}

// CommandResultData is the authoritative command result returned by a signed
// node read. Only terminal statuses are carried into the view.
type CommandResultData struct {
	CommandID  string
	Status     string
	Outcome    string
	ReasonCode string
	SessionID  string
}

// CommandSubmitResult is the node's acknowledgement of a submitted command.
type CommandSubmitResult struct {
	CommandID  string
	Status     string
	Outcome    string
	ReasonCode string
	SessionID  string
}

// ClientAdapter is the only bridge to internal/client. It holds client
// identities and uses signed reads and commands exclusively.
type ClientAdapter struct {
	Identity           *client.Identity
	Control            *client.Control
	Nodes              map[string]*client.Node
	AuthorityPublicKey []byte
	Clock              domain.Clock

	noticeMu sync.Mutex
	notices  []SessionNotice
}

func (a *ClientAdapter) Sources() Sources     { return a }
func (a *ClientAdapter) Detail() DetailSource { return a }

func (a *ClientAdapter) Node(id string) *client.Node { return a.Nodes[id] }

func (a *ClientAdapter) nodeIDs() []string {
	ids := make([]string, 0, len(a.Nodes))
	for id := range a.Nodes {
		ids = append(ids, id)
	}
	sort.Strings(ids)
	return ids
}

// convertClientError turns raw connect transport errors into stable domain
// errors so the desktop and UI never show transport-specific codes.
func convertClientError(err error) error {
	if err == nil {
		return nil
	}
	var de *domain.Error
	if errors.As(err, &de) {
		return err
	}
	if converted := client.DomainErrorFromConnect(err); converted != err {
		if _, ok := domain.AsError(converted); ok {
			return converted
		}
	}
	if errors.Is(err, context.DeadlineExceeded) || errors.Is(err, context.Canceled) {
		return domain.Err(domain.CodePathUnavailable)
	}
	var ce *connect.Error
	if errors.As(err, &ce) {
		switch ce.Code() {
		case connect.CodeUnavailable, connect.CodeDeadlineExceeded, connect.CodeCanceled:
			return domain.Err(domain.CodePathUnavailable)
		case connect.CodeUnauthenticated:
			return domain.Err(domain.CodeUnauthenticated)
		case connect.CodePermissionDenied:
			return domain.Err(domain.CodeForbidden)
		case connect.CodeNotFound:
			return domain.Err(domain.CodeNotFound)
		case connect.CodeUnimplemented:
			return domain.Err(domain.CodeUnsupportedCapability)
		case connect.CodeInvalidArgument:
			return domain.Err(domain.CodeInvalidPayload)
		case connect.CodeFailedPrecondition:
			return domain.Err(domain.CodeInvalidState)
		case connect.CodeResourceExhausted:
			return domain.Err(domain.CodeSlowConsumer)
		default:
			return domain.Err(domain.CodeInternal)
		}
	}
	return domain.Err(domain.CodeInternal)
}

// nodeRead re-signs a read request for a node-scoped target. The builder's
// incoming request carries the space, signer and validity window; only the
// target service, kind and target id change for the node RPC.
func (a *ClientAdapter) nodeRead(rr domain.ReadRequest, kind, nodeID string) (domain.ReadRequest, error) {
	return a.nodeReadTarget(rr, kind, nodeID, nodeID)
}

func (a *ClientAdapter) nodeReadTarget(rr domain.ReadRequest, kind, nodeID, targetID string) (domain.ReadRequest, error) {
	if a.Identity == nil {
		return domain.ReadRequest{}, domain.Err(domain.CodeUnauthenticated)
	}
	return a.Identity.SignedReadRequest(domain.SignerKindDevice, rr.SpaceID, domain.TargetServiceNode,
		kind, targetID, nil, rr.IssuedAt, rr.ExpiresAt)
}

func (a *ClientAdapter) Directory(ctx context.Context, rr domain.ReadRequest) (*domain.DirectorySnapshot, error) {
	if a.Control == nil {
		return nil, domain.Err(domain.CodePathUnavailable)
	}
	signed, err := a.Control.GetDirectorySnapshot(ctx, rr)
	if err != nil {
		return nil, convertClientError(err)
	}
	snap, err := domain.VerifyDirectorySnapshot(ed25519.PublicKey(a.AuthorityPublicKey), signed.Blob, signed.Signature)
	if err != nil {
		return nil, convertClientError(err)
	}
	return snap, nil
}

func (a *ClientAdapter) Agents(ctx context.Context, rr domain.ReadRequest) ([]AgentObservation, error) {
	out := []AgentObservation{}
	for _, nodeID := range a.nodeIDs() {
		n := a.Nodes[nodeID]
		if n == nil {
			continue
		}
		scoped, err := a.nodeRead(rr, domain.RequestKindListAgents, nodeID)
		if err != nil {
			return nil, err
		}
		views, err := n.ListAgents(ctx, scoped)
		if err != nil {
			return nil, convertClientError(err)
		}
		for _, v := range views {
			out = append(out, agentFromProto(v, nodeID))
		}
	}
	return out, nil
}

// Sessions merges each node's authoritative managed sessions with read-only
// observed sessions. The node session list already carries the native
// reference, so dedupe needs no per-session GetSession call.
func (a *ClientAdapter) Sessions(ctx context.Context, rr domain.ReadRequest) ([]SessionObservation, error) {
	out := []SessionObservation{}
	seen := map[string]bool{}
	hidden := map[string]bool{}
	var notices []SessionNotice
	for _, nodeID := range a.nodeIDs() {
		n := a.Nodes[nodeID]
		if n == nil {
			continue
		}
		managedRead, err := a.nodeRead(rr, domain.RequestKindListManaged, nodeID)
		if err != nil {
			return nil, err
		}
		managed, err := n.ListManagedSessions(ctx, managedRead)
		if err != nil {
			return nil, convertClientError(err)
		}
		for _, v := range managed {
			sid := v.GetSessionId()
			key := nodeID + ":" + sid
			if seen[key] {
				continue
			}
			seen[key] = true
			if native := nativeIDFromManagedSession(v); native != "" {
				hidden[nodeID+"\x00"+v.GetAdapter()+"\x00"+native] = true
			}
			out = append(out, sessionFromProto(v, nodeID))
		}

		observedRead, err := a.nodeRead(rr, domain.RequestKindListObserved, nodeID)
		if err != nil {
			return nil, err
		}
		observed, err := n.ListObservedSessions(ctx, observedRead, "")
		if err != nil {
			return nil, convertClientError(err)
		}
		for _, e := range observed.GetErrors() {
			notices = append(notices, SessionNotice{Agent: e.GetAgent(), Text: observedNoticeText(e.GetReasonCode())})
		}
		for _, v := range observed.GetSessions() {
			native := v.GetNativeSessionId()
			if hidden[nodeID+"\x00"+v.GetAdapter()+"\x00"+native] {
				continue
			}
			key := nodeID + ":" + native
			if seen[key] {
				continue
			}
			seen[key] = true
			out = append(out, observedFromProto(v, nodeID))
		}
	}
	a.noticeMu.Lock()
	a.notices = notices
	a.noticeMu.Unlock()
	return out, nil
}

func managedReferencesNative(detail *lemonadev1.SessionView, adapterName, nativeID string) bool {
	if detail == nil || nativeID == "" {
		return false
	}
	qualified := adapterName + ":" + nativeID
	if src := detail.GetObservedSource(); src != "" && src == qualified {
		return true
	}
	ref := detail.GetNativeSessionRef()
	if ref == "" {
		return false
	}
	if ref == qualified || ref == nativeID {
		return true
	}
	return strings.HasSuffix(ref, ":"+nativeID)
}

func observedNoticeText(code string) string {
	switch code {
	case "agent_not_logged_in":
		return "尚未登录本机 Agent CLI，已有会话暂时无法读取"
	case "agent_not_installed":
		return "本机尚未安装该 Agent CLI，已有会话暂时无法读取"
	case "agent_probe_failed", "agent_unavailable":
		return "本机 Agent CLI 暂不可用，已有会话暂时无法读取"
	default:
		return "本机 Agent CLI 状态暂不可用"
	}
}

func nativeIDFromManagedSession(v *lemonadev1.SessionView) string {
	ref := v.GetNativeSessionRef()
	if src := v.GetObservedSource(); src != "" {
		ref = src
	}
	if ref == "" {
		return ""
	}
	if i := strings.Index(ref, ":"); i >= 0 && i+1 < len(ref) {
		return ref[i+1:]
	}
	return ref
}

func (a *ClientAdapter) SessionNotices() []SessionNotice {
	a.noticeMu.Lock()
	defer a.noticeMu.Unlock()
	return append([]SessionNotice{}, a.notices...)
}

// ResolveSessionNode resolves a submitted session to the node that owns it from
// authoritative reads. Managed sessions resolve to their node; read-only
// observed sessions resolve to unsupported_capability; unknown ids return
// not_found.
func (a *ClientAdapter) ResolveSessionNode(ctx context.Context, rr domain.ReadRequest, sessionID string) (string, error) {
	if sessionID == "" {
		return "", domain.Err(domain.CodeInvalidPayload)
	}
	var readErr error
	for _, nodeID := range a.nodeIDs() {
		n := a.Nodes[nodeID]
		if n == nil {
			continue
		}
		scoped, err := a.nodeRead(rr, domain.RequestKindListManaged, nodeID)
		if err != nil {
			return "", err
		}
		managed, err := n.ListManagedSessions(ctx, scoped)
		if err != nil {
			if readErr == nil {
				readErr = convertClientError(err)
			}
			continue
		}
		for _, v := range managed {
			if v.GetSessionId() == sessionID {
				return nodeID, nil
			}
		}
	}
	for _, nodeID := range a.nodeIDs() {
		n := a.Nodes[nodeID]
		if n == nil {
			continue
		}
		observedRead, err := a.nodeRead(rr, domain.RequestKindListObserved, nodeID)
		if err != nil {
			return "", err
		}
		res, err := n.ListObservedSessions(ctx, observedRead, "")
		if err != nil {
			if readErr == nil {
				readErr = convertClientError(err)
			}
			continue
		}
		for _, v := range res.GetSessions() {
			if v.GetNativeSessionId() == sessionID {
				return "", domain.Err(domain.CodeUnsupportedCapability)
			}
		}
	}
	if readErr != nil {
		return "", readErr
	}
	return "", domain.Err(domain.CodeNotFound)
}

// ResolveAgentNode picks the lowest node id whose signed ListAgents reports an
// available agent with the requested capability. Found but unavailable returns
// unsupported_capability; no matching agent returns not_found.
func (a *ClientAdapter) ResolveAgentNode(ctx context.Context, rr domain.ReadRequest, adapterName, commandType string) (string, error) {
	if adapterName == "" || commandType == "" {
		return "", domain.Err(domain.CodeInvalidPayload)
	}
	found := false
	var readErr error
	for _, nodeID := range a.nodeIDs() {
		n := a.Nodes[nodeID]
		if n == nil {
			continue
		}
		scoped, err := a.nodeRead(rr, domain.RequestKindListAgents, nodeID)
		if err != nil {
			return "", err
		}
		views, err := n.ListAgents(ctx, scoped)
		if err != nil {
			if readErr == nil {
				readErr = convertClientError(err)
			}
			continue
		}
		for _, v := range views {
			if v.GetAgent() != adapterName {
				continue
			}
			found = true
			if v.GetAvailable() && containsString(v.GetCapabilities(), commandType) {
				return nodeID, nil
			}
		}
	}
	if found {
		return "", domain.Err(domain.CodeUnsupportedCapability)
	}
	if readErr != nil {
		return "", readErr
	}
	return "", domain.Err(domain.CodeNotFound)
}

// AgentModels returns the real model options reported by one node's probe.
func (a *ClientAdapter) AgentModels(ctx context.Context, rr domain.ReadRequest, nodeID, adapterName string) ([]ModelOption, error) {
	n := a.Nodes[nodeID]
	if n == nil {
		return nil, domain.Err(domain.CodeNotFound)
	}
	scoped, err := a.nodeRead(rr, domain.RequestKindListAgents, nodeID)
	if err != nil {
		return nil, err
	}
	views, err := n.ListAgents(ctx, scoped)
	if err != nil {
		return nil, convertClientError(err)
	}
	for _, v := range views {
		if v.GetAgent() != adapterName {
			continue
		}
		out := []ModelOption{}
		for _, m := range v.GetModels() {
			out = append(out, ModelOption{ID: m.GetId(), DisplayName: m.GetDisplayName(), IsDefault: m.GetIsDefault()})
		}
		return out, nil
	}
	return nil, domain.Err(domain.CodeNotFound)
}

// ResolveObservedSessionNode finds the node that owns a read-only native
// session and whether it is restorable.
func (a *ClientAdapter) ResolveObservedSessionNode(ctx context.Context, rr domain.ReadRequest, adapterName, nativeSessionID string) (string, error) {
	if adapterName == "" || nativeSessionID == "" {
		return "", domain.Err(domain.CodeInvalidPayload)
	}
	foundNonRestorable := false
	var readErr error
	for _, nodeID := range a.nodeIDs() {
		n := a.Nodes[nodeID]
		if n == nil {
			continue
		}
		scoped, err := a.nodeRead(rr, domain.RequestKindListObserved, nodeID)
		if err != nil {
			return "", err
		}
		res, err := n.ListObservedSessions(ctx, scoped, adapterName)
		if err != nil {
			if readErr == nil {
				readErr = convertClientError(err)
			}
			continue
		}
		for _, v := range res.GetSessions() {
			if v.GetAdapter() != adapterName || v.GetNativeSessionId() != nativeSessionID {
				continue
			}
			if v.GetRestoreSupported() {
				return nodeID, nil
			}
			foundNonRestorable = true
		}
	}
	if foundNonRestorable {
		return "", domain.Err(domain.CodeUnsupportedCapability)
	}
	if readErr != nil {
		return "", readErr
	}
	return "", domain.Err(domain.CodeNotFound)
}

func (a *ClientAdapter) SubmitSigned(ctx context.Context, env domain.CommandEnvelope) error {
	_, err := a.SubmitSignedResult(ctx, env)
	return err
}

// SubmitSignedResult submits a signed command and returns the node's
// acknowledgement, including the session id assigned by a start or restore.
func (a *ClientAdapter) SubmitSignedResult(ctx context.Context, env domain.CommandEnvelope) (*CommandSubmitResult, error) {
	n := a.Nodes[env.Target.NodeID]
	if n == nil {
		return nil, domain.Err(domain.CodeNotFound)
	}
	res, err := n.SubmitCommand(ctx, env)
	if err != nil {
		return nil, convertClientError(err)
	}
	if res == nil {
		return &CommandSubmitResult{}, nil
	}
	return &CommandSubmitResult{
		CommandID: res.GetCommandId(), Status: res.GetStatus(), Outcome: res.GetOutcome(),
		ReasonCode: res.GetReasonCode(), SessionID: res.GetSessionId(),
	}, nil
}

// Snapshot reads a managed session's authoritative snapshot through a signed
// device read request. Absent or failed reads return an error; no content is
// synthesized.
func (a *ClientAdapter) Snapshot(ctx context.Context, nodeID string, rr domain.ReadRequest, sessionID string) (*SnapshotData, error) {
	n := a.Nodes[nodeID]
	if n == nil {
		return nil, domain.Err(domain.CodeNotFound)
	}
	view, err := n.GetSnapshot(ctx, rr, sessionID, sessionID)
	if err != nil {
		return nil, convertClientError(err)
	}
	if view == nil || view.GetSession() == nil {
		return nil, domain.Err(domain.CodeNotFound)
	}
	sv := view.GetSession()
	out := &SnapshotData{
		Session: SessionView{
			SessionID: sv.GetSessionId(), Adapter: sv.GetAdapter(), ModelLabel: sv.GetModelLabel(),
			State: sv.GetState(), Capabilities: filterSessionCapabilities(sv.GetCapabilities()),
			IsObserved: false, ReadOnly: false, NodeID: nodeID, UpdatedAt: unixMilli(time.UnixMilli(sv.GetUpdatedAt())),
			SessionKind: sessionKindCoding,
		},
		Capabilities: append([]string{}, view.GetAdapterCapabilities()...),
	}
	obs := sessionFromProto(sv, nodeID)
	bindView := projectSessionView(obs, nodeID)
	out.Session.WorkspaceBinding = bindView.WorkspaceBinding
	out.Session.SelectedWorkspace = bindView.SelectedWorkspace
	out.Session.ActualExecutionLocation = bindView.ActualExecutionLocation
	out.Session.Reason = bindView.Reason
	out.Session.LastConfirmedAt = bindView.LastConfirmedAt
	out.Session.InternalVersion = bindView.InternalVersion
	out.Session.OccupancyEpoch = bindView.OccupancyEpoch
	out.Session.DriftReasons = bindView.DriftReasons
	out.Session.ExecutionLocation = bindView.ExecutionLocation
	out.Session.WritePaused = bindView.WritePaused || sv.GetBindingSummary().GetWritePaused()
	out.Session.WritePausedReason = bindView.WritePausedReason
	out.Session.CanTakeover = bindView.CanTakeover
	if sv.GetBindingSummary().GetWritePaused() {
		if out.Session.WritePausedReason == "" {
			out.Session.WritePausedReason = "需先重新确认位置"
		}
		out.Session.CanTakeover = false
	}
	out.Session.CanRebind = bindView.CanRebind
	out.Session.CanFork = bindView.CanFork
	out.Session.Sticky = bindView.Sticky
	out.Approvals = []ApprovalView{}
	for _, ap := range view.GetPendingApprovals() {
		out.Approvals = append(out.Approvals, ApprovalView{
			ApprovalID: ap.GetApprovalId(), ActionSummary: ap.GetActionSummary(),
			Status: ap.GetStatus(), Allowed: append([]string{}, ap.GetAllowedDecisions()...),
			ExpiresAt: unixMilli(time.UnixMilli(ap.GetExpiresAt())),
		})
	}
	return out, nil
}

// ObservedSession reads one read-only native session and its normalized
// events through a signed observed_session read.
func (a *ClientAdapter) ObservedSession(ctx context.Context, nodeID string, rr domain.ReadRequest, adapterName, nativeSessionID string) (*ObservedSessionData, error) {
	n := a.Nodes[nodeID]
	if n == nil {
		return nil, domain.Err(domain.CodeNotFound)
	}
	res, err := n.GetObservedSession(ctx, rr, adapterName, nativeSessionID)
	if err != nil {
		return nil, convertClientError(err)
	}
	if res == nil || res.GetSession() == nil {
		return nil, domain.Err(domain.CodeNotFound)
	}
	sv := res.GetSession()
	out := &ObservedSessionData{
		Session: ObservedSessionMeta{
			Title: sv.GetTitle(), Summary: sv.GetSummary(), Model: sv.GetModel(),
			UpdatedAt: unixMilli(time.UnixMilli(sv.GetUpdatedAt())), EventCount: int(sv.GetEventCount()),
			ReadOnly: true, RestoreSupported: sv.GetRestoreSupported(),
		},
		Events: []ObservedEventView{},
	}
	for _, ev := range res.GetEvents() {
		out.Events = append(out.Events, observedEventFromProto(ev))
	}
	return out, nil
}

// CommandResult reads the authoritative terminal result for a submitted
// command. The caller must supply a signed read request scoped to that command.
func (a *ClientAdapter) CommandResult(ctx context.Context, nodeID string, rr domain.ReadRequest, commandID string) (*CommandResultData, error) {
	n := a.Nodes[nodeID]
	if n == nil {
		return nil, domain.Err(domain.CodeNotFound)
	}
	res, err := n.GetCommandResult(ctx, rr, commandID)
	if err != nil {
		return nil, convertClientError(err)
	}
	if res == nil {
		return nil, domain.Err(domain.CodeNotFound)
	}
	return &CommandResultData{
		CommandID: res.GetCommandId(), Status: res.GetStatus(),
		Outcome: res.GetOutcome(), ReasonCode: res.GetReasonCode(), SessionID: res.GetSessionId(),
	}, nil
}

// CommandResultReaderAdapter reads command results through signed device
// reads. It is the only way the UI can learn that a command finished.
type CommandResultReaderAdapter struct {
	Detail  DetailSource
	Builder *Builder
	Signer  *Signer
	NodeOf  func(commandID string) string
}

func (r *CommandResultReaderAdapter) Read(ctx context.Context, spaceID, commandID string) (*CommandResultData, error) {
	nodeID := r.NodeOf(commandID)
	if nodeID == "" {
		return nil, domain.Err(domain.CodeNotFound)
	}
	rr, err := r.Builder.nodeReadRequest(r.Signer, spaceID, domain.RequestKindCommandResult, commandID)
	if err != nil {
		return nil, err
	}
	return r.Detail.CommandResult(ctx, nodeID, rr, commandID)
}

func agentFromProto(v *lemonadev1.AgentView, nodeID string) AgentObservation {
	models := []string{}
	options := []ModelOption{}
	for _, m := range v.GetModels() {
		options = append(options, ModelOption{ID: m.GetId(), DisplayName: m.GetDisplayName(), IsDefault: m.GetIsDefault()})
		if m.GetDisplayName() != "" {
			models = append(models, m.GetDisplayName())
		} else {
			models = append(models, m.GetId())
		}
	}
	return AgentObservation{
		Agent: v.GetAgent(), NodeID: nodeID, Version: v.GetVersion(), Installed: v.GetInstalled(),
		Available: v.GetAvailable(), Status: v.GetStatus(), Availability: v.GetStatus(),
		ReasonCode: v.GetReasonCode(), Models: models, ModelOptions: options,
		ModelSelection: v.GetModelSelection(), Restrictions: append([]string{}, v.GetRestrictions()...),
		Capabilities: filterSessionCapabilities(v.GetCapabilities()),
	}
}

func applyBindingSummary(obs *SessionObservation, summary *lemonadev1.WorkspaceBindingSummary) {
	if obs == nil {
		return
	}
	obs.Binding, obs.RequestedRef, obs.ExecutionRef = client.WorkspaceBindingFromProto(summary)
	if summary == nil {
		return
	}
	obs.SelectedWorkspace = safeBindingText(summary.GetSelectedWorkspace())
	obs.ActualExecutionLocation = safeBindingText(summary.GetActualExecutionLocation())
}

func safeBindingText(value string) string {
	if value == "" || len(value) > 128 || strings.ContainsAny(value, "/\\\t\r\n") ||
		strings.Contains(value, "..") || strings.Contains(value, "://") {
		return ""
	}
	return value
}

func sessionFromProto(v *lemonadev1.SessionView, nodeID string) SessionObservation {
	obs := SessionObservation{
		SessionID: v.GetSessionId(), Adapter: v.GetAdapter(), ModelLabel: v.GetModelLabel(),
		NativeRef: v.GetNativeSessionRef(),
		State:     v.GetState(), Capabilities: filterSessionCapabilities(v.GetCapabilities()),
		IsObserved: false, NodeID: nodeID, SessionKind: sessionKindCoding,
		UpdatedAt: time.UnixMilli(v.GetUpdatedAt()),
	}
	applyBindingSummary(&obs, v.GetBindingSummary())
	return obs
}

func observedFromProto(v *lemonadev1.ObservedSessionView, nodeID string) SessionObservation {
	obs := SessionObservation{
		SessionID: v.GetNativeSessionId(), Adapter: v.GetAdapter(), ModelLabel: v.GetModel(),
		NativeRef: v.GetNativeSessionId(),
		State:     "observed", Capabilities: []string{},
		IsObserved: true, Title: v.GetTitle(), Summary: v.GetSummary(),
		EventCount: int(v.GetEventCount()), RestoreSupported: v.GetRestoreSupported(),
		NodeID: nodeID, UpdatedAt: time.UnixMilli(v.GetUpdatedAt()),
	}
	applyBindingSummary(&obs, v.GetBindingSummary())
	return obs
}

func observedEventFromProto(v *lemonadev1.ObservedEventView) ObservedEventView {
	return ObservedEventView{
		Seq: v.GetSeq(), Kind: v.GetKind(), Role: v.GetRole(), Text: v.GetText(),
		ToolName: v.GetToolName(), ApprovalStatus: v.GetApprovalStatus(),
		OccurredAt: unixMilli(time.UnixMilli(v.GetOccurredAt())), Cursor: v.GetCursor(),
		TimeSource: v.GetTimeSource(), OccurredAtUnknown: v.GetOccurredAtUnknown(),
	}
}
