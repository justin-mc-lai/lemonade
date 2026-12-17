package localapi

import (
	"context"

	"connectrpc.com/connect"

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
		env.Preconditions = domain.CommandPreconditions{Epoch: p.GetEpoch(), State: p.GetState(), ExpectedSeq: p.GetExpectedSeq()}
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

func sessionToProto(s *runtime.SessionView) *lemonadev1.SessionView {
	if s == nil {
		return nil
	}
	return &lemonadev1.SessionView{
		SessionId: s.SessionID, Adapter: s.Adapter, NativeSessionRef: s.NativeSessionRef,
		IncarnationId: s.IncarnationID, State: s.State, Epoch: s.Epoch,
		Capabilities: append([]string(nil), s.Capabilities...), CreatedAt: s.CreatedAt, UpdatedAt: s.UpdatedAt,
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

func snapshotToProto(s *runtime.Snapshot) *lemonadev1.SnapshotView {
	if s == nil {
		return nil
	}
	out := &lemonadev1.SnapshotView{
		StreamId: s.StreamID, SnapshotSeq: s.SnapshotSeq, PrunedThroughSeq: s.PrunedThroughSeq,
		Session: sessionToProto(s.Session), AdapterCapabilities: append([]string(nil), s.AdapterCapabilities...),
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
	return connect.NewResponse(&lemonadev1.GetSnapshotResponse{Snapshot: snapshotToProto(snap)}), nil
}

func (h *NodeHandler) SubscribeEvents(ctx context.Context, req *connect.Request[lemonadev1.SubscribeEventsRequest], stream *connect.ServerStream[lemonadev1.SubscribeEventsResponse]) error {
	ch, err := h.node.SubscribeEvents(ctx, FromProtoReadRequest(req.Msg.GetReadRequest()), req.Msg.GetStreamId(), req.Msg.GetAfterSeq())
	if err != nil {
		return ToConnectError(err)
	}
	for frame := range ch {
		msg := &lemonadev1.SubscribeEventsResponse{
			Reset_: frame.Reset, Snapshot: snapshotToProto(frame.Snapshot), Event: eventToProto(frame.Event), ErrorCode: frame.ErrorCode,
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
	return connect.NewResponse(&lemonadev1.GetSessionResponse{Session: sessionToProto(s)}), nil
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
