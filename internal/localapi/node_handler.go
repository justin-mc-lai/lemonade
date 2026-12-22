package localapi

import (
	"context"
	"encoding/hex"

	"connectrpc.com/connect"

	"github.com/lemonade-app/lemonade/internal/adapter"
	"github.com/lemonade-app/lemonade/internal/domain"
	lemonadev1 "github.com/lemonade-app/lemonade/internal/protocol/gen/lemonade/v1"
	"github.com/lemonade-app/lemonade/internal/protocol/gen/lemonade/v1/lemonadev1connect"
	"github.com/lemonade-app/lemonade/internal/runtime"
)

type NodeHandler struct {
	node *runtime.Node
}

func NewNodeHandler(node *runtime.Node) *NodeHandler { return &NodeHandler{node: node} }

var _ lemonadev1connect.NodeServiceHandler = (*NodeHandler)(nil)

func fromProtoCommandEnvelope(m *lemonadev1.CommandEnvelope) domain.CommandEnvelope {
	if m == nil {
		return domain.CommandEnvelope{}
	}
	env := domain.CommandEnvelope{
		SchemaVersion: m.GetSchemaVersion(), SpaceID: m.GetSpaceId(), CommandID: m.GetCommandId(),
		Type: m.GetType(), IssuedAt: m.GetIssuedAt(), ExpiresAt: m.GetExpiresAt(),
		Payload: m.GetPayload(), PayloadHash: m.GetPayloadHash(), SignerID: m.GetSignerId(), Signature: m.GetSignature(),
	}
	if t := m.GetTarget(); t != nil {
		env.Target = domain.CommandTarget{NodeID: t.GetNodeId(), SessionID: t.GetSessionId(), IncarnationID: t.GetIncarnationId()}
	}
	if a := m.GetActor(); a != nil {
		env.Actor = domain.CommandActor{Kind: a.GetKind(), ID: a.GetId(), DeviceID: a.GetDeviceId()}
	}
	if p := m.GetPreconditions(); p != nil {
		env.Preconditions = domain.CommandPreconditions{
			Epoch: p.GetEpoch(), State: p.GetState(), ExpectedSeq: p.GetExpectedSeq(),
			WorkspaceGeneration: p.GetWorkspaceGeneration(), LeaseEpoch: p.GetLeaseEpoch(),
		}
	}
	return env
}

func commandResultToProto(r *runtime.CommandResult) *lemonadev1.SubmitCommandResponse {
	if r == nil {
		return nil
	}
	return &lemonadev1.SubmitCommandResponse{
		CommandId: r.CommandID, Status: r.Status, Outcome: r.Outcome, ReasonCode: r.ReasonCode,
		ResultJson: r.ResultJSON, SessionId: r.SessionID, IncarnationId: r.IncarnationID, ApprovalId: r.ApprovalID,
	}
}

func capabilitySourcesToProto(in []adapter.CapabilitySource) []*lemonadev1.CapabilitySourceView {
	out := make([]*lemonadev1.CapabilitySourceView, 0, len(in))
	for _, src := range in {
		out = append(out, &lemonadev1.CapabilitySourceView{
			Source: src.Source, Capabilities: append([]string(nil), src.Capabilities...),
		})
	}
	return out
}

func workspaceRefSummaryToProto(s *runtime.WorkspaceRefSummary) *lemonadev1.WorkspaceRefSummary {
	if s == nil {
		return nil
	}
	out := &lemonadev1.WorkspaceRefSummary{
		WorkspaceId: s.WorkspaceID, CwdHandle: s.CwdHandle,
		IsolationPreference: s.IsolationPreference, VerifiedAt: s.VerifiedAt,
	}
	for _, wt := range s.Worktrees {
		out.Worktrees = append(out.Worktrees, &lemonadev1.WorktreeRefSummary{
			RepositoryId: wt.RepositoryID, BaseSha: wt.BaseSHA,
		})
	}
	return out
}

// BindingSummaryToProto maps the node's safe binding summary to its proto
// read view. It never emits a raw path, bare cwd, internal node id, or raw
// error code.
func BindingSummaryToProto(s *runtime.WorkspaceBindingSummary) *lemonadev1.WorkspaceBindingSummary {
	if s == nil {
		return nil
	}
	return &lemonadev1.WorkspaceBindingSummary{
		Status: s.Status, Generation: s.Generation, LeaseEpoch: s.LeaseEpoch,
		LastConfirmedAt: s.LastConfirmedAt, DriftReasons: append([]string(nil), s.DriftReasons...),
		SelectedWorkspace: s.SelectedWorkspace, ActualExecutionLocation: s.ActualExecutionLocation,
		WritePaused: s.WritePaused, Reason: s.Reason,
		RequestedRef: workspaceRefSummaryToProto(s.RequestedRef),
		ExecutionRef: workspaceRefSummaryToProto(s.ExecutionRef),
	}
}

func (h *NodeHandler) sessionToProto(s *runtime.SessionView) *lemonadev1.SessionView {
	if s == nil {
		return nil
	}
	summary := s.BindingSummary
	if summary == nil && h.node != nil {
		summary = h.node.WorkspaceBindingSummary(s.SessionID)
	}
	return &lemonadev1.SessionView{
		SessionId: s.SessionID, Adapter: s.Adapter, NativeSessionRef: s.NativeSessionRef,
		IncarnationId: s.IncarnationID, State: s.State, Epoch: s.Epoch,
		Capabilities: append([]string(nil), s.Capabilities...), CreatedAt: s.CreatedAt, UpdatedAt: s.UpdatedAt,
		ObservedSource: s.ObservedSource, ModelLabel: s.ModelLabel,
		DriverId: s.DriverID, ControlMode: s.ControlMode, Degraded: s.Degraded,
		Restrictions: append([]string(nil), s.Restrictions...), CapabilitySources: capabilitySourcesToProto(s.CapabilitySources),
		BindingSummary: BindingSummaryToProto(summary),
	}
}

func approvalToProto(a runtime.ApprovalView) *lemonadev1.ApprovalView {
	return &lemonadev1.ApprovalView{
		ApprovalId: a.ApprovalID, SessionId: a.SessionID, IncarnationId: a.IncarnationID, Epoch: a.Epoch,
		ToolCallId: a.ToolCallID, ActionKind: a.ActionKind, ActionSummary: a.ActionSummary, Status: a.Status,
		ExpiresAt: a.ExpiresAt, AllowedDecisions: append([]string(nil), a.AllowedDecisions...),
		CreatedAt: a.CreatedAt, ResolvedAt: a.ResolvedAt,
	}
}

func (h *NodeHandler) snapshotToProto(s *runtime.Snapshot) *lemonadev1.SnapshotView {
	if s == nil {
		return nil
	}
	out := &lemonadev1.SnapshotView{
		StreamId: s.StreamID, SnapshotSeq: s.SnapshotSeq, PrunedThroughSeq: s.PrunedThroughSeq,
		Session: h.sessionToProto(s.Session), AdapterCapabilities: append([]string(nil), s.AdapterCapabilities...),
	}
	for _, a := range s.PendingApprovals {
		out.PendingApprovals = append(out.PendingApprovals, approvalToProto(a))
	}
	return out
}

func eventToProto(e *runtime.EventView) *lemonadev1.EventView {
	if e == nil {
		return nil
	}
	return &lemonadev1.EventView{
		SchemaVersion: e.SchemaVersion, EventId: e.EventID, StreamId: e.StreamID, Seq: e.Seq, Type: e.Type,
		OccurredAt: e.OccurredAt, ActorKind: e.ActorKind, ActorId: e.ActorID, CausationId: e.CausationID,
		AdapterName: e.AdapterName, AdapterVersion: e.AdapterVersion, NativeSessionId: e.NativeSessionID,
		NativeCursor: e.NativeCursor, Visibility: e.Visibility, Payload: e.Payload,
		PayloadSha256: e.PayloadSHA256, ContentRef: e.ContentRef,
	}
}

func (h *NodeHandler) SubmitCommand(ctx context.Context, req *connect.Request[lemonadev1.SubmitCommandRequest]) (*connect.Response[lemonadev1.SubmitCommandResponse], error) {
	res, err := h.node.SubmitCommand(ctx, fromProtoCommandEnvelope(req.Msg.GetCommand()))
	if err != nil {
		return nil, ToConnectError(err)
	}
	return connect.NewResponse(commandResultToProto(res)), nil
}

func (h *NodeHandler) GetCommandResult(ctx context.Context, req *connect.Request[lemonadev1.GetCommandResultRequest]) (*connect.Response[lemonadev1.GetCommandResultResponse], error) {
	res, err := h.node.GetCommandResult(ctx, FromProtoReadRequest(req.Msg.GetReadRequest()), req.Msg.GetCommandId())
	if err != nil {
		return nil, ToConnectError(err)
	}
	return connect.NewResponse(&lemonadev1.GetCommandResultResponse{Result: commandResultToProto(res)}), nil
}

func (h *NodeHandler) GetSnapshot(ctx context.Context, req *connect.Request[lemonadev1.GetSnapshotRequest]) (*connect.Response[lemonadev1.GetSnapshotResponse], error) {
	snap, err := h.node.GetSnapshot(ctx, FromProtoReadRequest(req.Msg.GetReadRequest()), req.Msg.GetStreamId(), req.Msg.GetSessionId())
	if err != nil {
		return nil, ToConnectError(err)
	}
	return connect.NewResponse(&lemonadev1.GetSnapshotResponse{Snapshot: h.snapshotToProto(snap)}), nil
}

func (h *NodeHandler) SubscribeEvents(ctx context.Context, req *connect.Request[lemonadev1.SubscribeEventsRequest], stream *connect.ServerStream[lemonadev1.SubscribeEventsResponse]) error {
	ch, err := h.node.SubscribeEvents(ctx, FromProtoReadRequest(req.Msg.GetReadRequest()), req.Msg.GetStreamId(), req.Msg.GetAfterSeq())
	if err != nil {
		return ToConnectError(err)
	}
	for frame := range ch {
		msg := &lemonadev1.SubscribeEventsResponse{
			Reset_: frame.Reset, Snapshot: h.snapshotToProto(frame.Snapshot), Event: eventToProto(frame.Event), ErrorCode: frame.ErrorCode,
		}
		if err := stream.Send(msg); err != nil {
			return err
		}
	}
	return nil
}

func (h *NodeHandler) GetSession(ctx context.Context, req *connect.Request[lemonadev1.GetSessionRequest]) (*connect.Response[lemonadev1.GetSessionResponse], error) {
	s, err := h.node.GetSession(ctx, FromProtoReadRequest(req.Msg.GetReadRequest()), req.Msg.GetSessionId())
	if err != nil {
		return nil, ToConnectError(err)
	}
	return connect.NewResponse(&lemonadev1.GetSessionResponse{Session: h.sessionToProto(s)}), nil
}

func (h *NodeHandler) ListApprovals(ctx context.Context, req *connect.Request[lemonadev1.ListApprovalsRequest]) (*connect.Response[lemonadev1.ListApprovalsResponse], error) {
	list, err := h.node.ListApprovals(ctx, FromProtoReadRequest(req.Msg.GetReadRequest()), req.Msg.GetSessionId())
	if err != nil {
		return nil, ToConnectError(err)
	}
	out := &lemonadev1.ListApprovalsResponse{}
	for _, a := range list {
		out.Approvals = append(out.Approvals, approvalToProto(a))
	}
	return connect.NewResponse(out), nil
}

func modelLabelToProto(m adapter.ModelLabel) *lemonadev1.ModelLabel {
	return &lemonadev1.ModelLabel{Id: m.ID, DisplayName: m.DisplayName, IsDefault: m.IsDefault}
}

func (h *NodeHandler) observedSessionToProto(s adapter.ObservedSession) *lemonadev1.ObservedSessionView {
	cwdHandle := safeCwdHandle(s.Cwd)
	return &lemonadev1.ObservedSessionView{
		Adapter: s.Adapter, NativeSessionId: s.NativeSessionID, Title: s.Title, Summary: s.Summary,
		CwdHandle: cwdHandle, Model: s.Model, UpdatedAt: s.UpdatedAt, EventCount: uint32(s.EventCount),
		Cursor: s.Cursor, ReadOnly: s.ReadOnly, Capabilities: append([]string(nil), s.Capabilities...),
		RestoreSupported: s.RestoreSupported, DriverId: s.DriverID, ControlMode: s.ControlMode,
		Degraded: s.Degraded, Restrictions: append([]string(nil), s.Restrictions...),
		BindingSummary: BindingSummaryToProto(runtime.ObservedWorkspaceBindingSummary(cwdHandle)),
	}
}

// safeCwdHandle replaces a raw node-local path with an opaque digest before it
// crosses the node boundary. An empty cwd stays empty.
func safeCwdHandle(cwd string) string {
	if cwd == "" {
		return ""
	}
	return hex.EncodeToString(domain.SHA256([]byte(cwd)))
}

func observedEventToProto(e adapter.ObservedEvent) *lemonadev1.ObservedEventView {
	return &lemonadev1.ObservedEventView{
		Seq: e.Seq, Kind: e.Kind, Role: e.Role, Text: e.Text, ToolName: e.ToolName,
		ApprovalStatus: e.ApprovalStatus, OccurredAt: e.OccurredAt, Cursor: e.Cursor,
		TimeSource: e.TimeSource, OccurredAtUnknown: e.OccurredAtUnknown,
	}
}

func (h *NodeHandler) ListAgents(ctx context.Context, req *connect.Request[lemonadev1.ListAgentsRequest]) (*connect.Response[lemonadev1.ListAgentsResponse], error) {
	results, err := h.node.ListAgents(ctx, FromProtoReadRequest(req.Msg.GetReadRequest()))
	if err != nil {
		return nil, ToConnectError(err)
	}
	out := &lemonadev1.ListAgentsResponse{}
	for _, r := range results {
		view := &lemonadev1.AgentView{
			Agent: r.Agent, Version: r.Version, Installed: r.Installed, Available: r.Available,
			Status: r.Status, ReasonCode: r.ReasonCode, Capabilities: append([]string(nil), r.Capabilities...),
			ModelSelection: r.ModelSelection, Restrictions: append([]string(nil), r.Restrictions...),
			DriverId: r.DriverID, ControlMode: r.ControlMode, Degraded: r.Degraded,
			CapabilitySources: capabilitySourcesToProto(r.CapabilitySources),
		}
		for _, m := range r.Models {
			view.Models = append(view.Models, modelLabelToProto(m))
		}
		out.Agents = append(out.Agents, view)
	}
	return connect.NewResponse(out), nil
}

func (h *NodeHandler) ListObservedSessions(ctx context.Context, req *connect.Request[lemonadev1.ListObservedSessionsRequest]) (*connect.Response[lemonadev1.ListObservedSessionsResponse], error) {
	list, err := h.node.ListObservedSessions(ctx, FromProtoReadRequest(req.Msg.GetReadRequest()), req.Msg.GetAdapter())
	if err != nil {
		return nil, ToConnectError(err)
	}
	out := &lemonadev1.ListObservedSessionsResponse{}
	for _, s := range list.Sessions {
		out.Sessions = append(out.Sessions, h.observedSessionToProto(s))
	}
	for _, e := range list.Errors {
		out.Errors = append(out.Errors, &lemonadev1.ObservedSourceError{Agent: e.Agent, ReasonCode: e.ReasonCode})
	}
	return connect.NewResponse(out), nil
}

func (h *NodeHandler) ListManagedSessions(ctx context.Context, req *connect.Request[lemonadev1.ListManagedSessionsRequest]) (*connect.Response[lemonadev1.ListManagedSessionsResponse], error) {
	list, err := h.node.ListManagedSessions(ctx, FromProtoReadRequest(req.Msg.GetReadRequest()))
	if err != nil {
		return nil, ToConnectError(err)
	}
	out := &lemonadev1.ListManagedSessionsResponse{}
	for _, s := range list {
		out.Sessions = append(out.Sessions, h.sessionToProto(&s))
	}
	return connect.NewResponse(out), nil
}

func (h *NodeHandler) GetObservedSession(ctx context.Context, req *connect.Request[lemonadev1.GetObservedSessionRequest]) (*connect.Response[lemonadev1.GetObservedSessionResponse], error) {
	detail, err := h.node.GetObservedSession(ctx, FromProtoReadRequest(req.Msg.GetReadRequest()), req.Msg.GetAdapter(), req.Msg.GetNativeSessionId())
	if err != nil {
		return nil, ToConnectError(err)
	}
	out := &lemonadev1.GetObservedSessionResponse{Session: h.observedSessionToProto(detail.Session)}
	for _, e := range detail.Events {
		out.Events = append(out.Events, observedEventToProto(e))
	}
	return connect.NewResponse(out), nil
}

func (h *NodeHandler) GetTranscriptPage(ctx context.Context, req *connect.Request[lemonadev1.GetTranscriptPageRequest]) (*connect.Response[lemonadev1.GetTranscriptPageResponse], error) {
	limit := int(req.Msg.GetLimit())
	page, err := h.node.GetTranscriptPage(ctx, FromProtoReadRequest(req.Msg.GetReadRequest()),
		req.Msg.GetAdapter(), req.Msg.GetNativeSessionId(), req.Msg.GetDirection(), req.Msg.GetCursor(), limit)
	if err != nil {
		return nil, ToConnectError(err)
	}
	out := &lemonadev1.GetTranscriptPageResponse{
		Generation: page.Generation, OlderCursor: page.OlderCursor, NewerCursor: page.NewerCursor,
		HasOlder: page.HasOlder, HasNewer: page.HasNewer, Reset_: page.Reset,
		SnapshotSeq: 0, PageBytes: uint32(page.PageBytes),
	}
	for _, e := range page.Entries {
		out.Events = append(out.Events, observedEventToProto(e))
	}
	return connect.NewResponse(out), nil
}

func worktreeToProto(w *domain.Worktree) *lemonadev1.WorktreeView {
	if w == nil {
		return nil
	}
	return &lemonadev1.WorktreeView{
		WorktreeId: w.WorktreeID, RepositoryId: w.RepositoryID, AttemptId: w.AttemptID,
		BaseSha: w.BaseSHA, HeadSha: w.HeadSHA, TreeSha: w.TreeSHA,
		Branch: w.Branch, Status: w.Status, Clean: w.Clean,
	}
}

func resolvedWorkspaceToProto(r *domain.ResolvedWorkspace) *lemonadev1.WorkspaceView {
	if r == nil {
		return nil
	}
	out := &lemonadev1.WorkspaceView{SpecId: r.SpecID, AttemptId: r.AttemptID}
	for i := range r.Worktrees {
		out.Worktrees = append(out.Worktrees, worktreeToProto(&r.Worktrees[i]))
	}
	for repoID, prefixes := range r.Prefixes {
		out.Prefixes = append(out.Prefixes, &lemonadev1.WorkspacePrefixView{
			RepositoryId: repoID, PathPrefixes: append([]string(nil), prefixes...),
		})
	}
	return out
}

func leaseToProto(l *domain.WorktreeLease) *lemonadev1.WorktreeLeaseView {
	if l == nil {
		return nil
	}
	return &lemonadev1.WorktreeLeaseView{
		LeaseId: l.LeaseID, WorktreeId: l.WorktreeID, RepositoryId: l.RepositoryID,
		AttemptId: l.AttemptID, SessionId: l.SessionID, Epoch: l.Epoch,
		State: l.State, ExpiresAt: l.ExpiresAt, CheckpointSeq: l.CheckpointSeq,
	}
}

func checkpointToProto(c domain.WorkspaceCheckpoint) *lemonadev1.WorkspaceCheckpointView {
	return &lemonadev1.WorkspaceCheckpointView{
		CheckpointId: c.CheckpointID, WorktreeId: c.WorktreeID, LeaseId: c.LeaseID,
		HeadSha: c.HeadSHA, TreeSha: c.TreeSHA,
		UntrackedFiles: append([]string(nil), c.UntrackedFiles...),
		EventCursor:    c.EventCursor, Seq: c.Seq, CreatedAt: c.CreatedAt,
	}
}

// workspaceTargetMismatch returns invalid_read_request when a signed read
// request's target_id does not match the resource ID carried by the RPC.
func workspaceTargetMismatch(rr domain.ReadRequest, id string) error {
	if rr.TargetID != id {
		return domain.Err(domain.CodeInvalidReadRequest)
	}
	return nil
}

func (h *NodeHandler) GetWorkspace(ctx context.Context, req *connect.Request[lemonadev1.GetWorkspaceRequest]) (*connect.Response[lemonadev1.GetWorkspaceResponse], error) {
	rr := FromProtoReadRequest(req.Msg.GetReadRequest())
	if err := workspaceTargetMismatch(rr, req.Msg.GetSpecId()); err != nil {
		return nil, ToConnectError(err)
	}
	res, err := h.node.GetWorkspace(ctx, rr, req.Msg.GetSpecId())
	if err != nil {
		return nil, ToConnectError(err)
	}
	return connect.NewResponse(&lemonadev1.GetWorkspaceResponse{Workspace: resolvedWorkspaceToProto(res)}), nil
}

func (h *NodeHandler) GetWorktree(ctx context.Context, req *connect.Request[lemonadev1.GetWorktreeRequest]) (*connect.Response[lemonadev1.GetWorktreeResponse], error) {
	rr := FromProtoReadRequest(req.Msg.GetReadRequest())
	if err := workspaceTargetMismatch(rr, req.Msg.GetWorktreeId()); err != nil {
		return nil, ToConnectError(err)
	}
	res, err := h.node.GetWorktree(ctx, rr, req.Msg.GetWorktreeId())
	if err != nil {
		return nil, ToConnectError(err)
	}
	return connect.NewResponse(&lemonadev1.GetWorktreeResponse{Worktree: worktreeToProto(res)}), nil
}

func (h *NodeHandler) GetLease(ctx context.Context, req *connect.Request[lemonadev1.GetLeaseRequest]) (*connect.Response[lemonadev1.GetLeaseResponse], error) {
	rr := FromProtoReadRequest(req.Msg.GetReadRequest())
	if err := workspaceTargetMismatch(rr, req.Msg.GetLeaseId()); err != nil {
		return nil, ToConnectError(err)
	}
	res, err := h.node.GetLease(ctx, rr, req.Msg.GetLeaseId())
	if err != nil {
		return nil, ToConnectError(err)
	}
	return connect.NewResponse(&lemonadev1.GetLeaseResponse{Lease: leaseToProto(res)}), nil
}

func (h *NodeHandler) ListCheckpoints(ctx context.Context, req *connect.Request[lemonadev1.ListCheckpointsRequest]) (*connect.Response[lemonadev1.ListCheckpointsResponse], error) {
	rr := FromProtoReadRequest(req.Msg.GetReadRequest())
	if err := workspaceTargetMismatch(rr, req.Msg.GetWorktreeId()); err != nil {
		return nil, ToConnectError(err)
	}
	list, err := h.node.ListCheckpoints(ctx, rr, req.Msg.GetWorktreeId())
	if err != nil {
		return nil, ToConnectError(err)
	}
	out := &lemonadev1.ListCheckpointsResponse{}
	for _, c := range list {
		out.Checkpoints = append(out.Checkpoints, checkpointToProto(c))
	}
	return connect.NewResponse(out), nil
}

func (h *NodeHandler) GetEvidenceArtifact(ctx context.Context, req *connect.Request[lemonadev1.GetEvidenceArtifactRequest]) (*connect.Response[lemonadev1.GetEvidenceArtifactResponse], error) {
	rr := FromProtoReadRequest(req.Msg.GetReadRequest())
	ref := req.Msg.GetRef()
	if rr.TargetID != ref {
		return nil, ToConnectError(domain.Err(domain.CodeInvalidReadRequest))
	}
	data, err := h.node.GetEvidenceArtifact(ctx, rr, ref)
	if err != nil {
		return nil, ToConnectError(err)
	}
	return connect.NewResponse(&lemonadev1.GetEvidenceArtifactResponse{Data: data}), nil
}
