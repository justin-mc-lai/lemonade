package localapi

import (
	"context"

	"connectrpc.com/connect"

	"github.com/lemonade-app/lemonade/internal/control"
	"github.com/lemonade-app/lemonade/internal/domain"
	lemonadev1 "github.com/lemonade-app/lemonade/internal/protocol/gen/lemonade/v1"
	"github.com/lemonade-app/lemonade/internal/protocol/gen/lemonade/v1/lemonadev1connect"
)

type ControlHandler struct {
	svc *control.Service
}

func NewControlHandler(svc *control.Service) *ControlHandler { return &ControlHandler{svc: svc} }

var _ lemonadev1connect.ControlServiceHandler = (*ControlHandler)(nil)

func (h *ControlHandler) InitializeSpace(ctx context.Context, req *connect.Request[lemonadev1.InitializeSpaceRequest]) (*connect.Response[lemonadev1.InitializeSpaceResponse], error) {
	m := req.Msg
	dev := m.GetDevice()
	if dev == nil {
		return nil, ToConnectError(domain.Err(domain.CodeInvalidPayload))
	}
	res, err := h.svc.InitializeSpace(ctx, control.InitRequest{
		SpaceName: m.GetSpaceName(), DeviceID: dev.GetDeviceId(),
		Ed25519Public: dev.GetEd25519PublicKey(), X25519Public: dev.GetX25519PublicKey(),
		Nonce: m.GetNonce(), IssuedAt: m.GetIssuedAt(), ExpiresAt: m.GetExpiresAt(),
		IdempotencyKey: m.GetIdempotencyKey(), Signature: m.GetSignature(),
	})
	if err != nil {
		return nil, ToConnectError(err)
	}
	return connect.NewResponse(&lemonadev1.InitializeSpaceResponse{
		SpaceId: res.SpaceID, AuthorityPublicKey: res.AuthorityPublicKey,
		AuthorityFingerprint: res.AuthorityFingerprint,
		AuthVersion:          res.AuthVersion, DirectorySeq: res.DirectorySeq,
	}), nil
}

func (h *ControlHandler) IssueInvite(ctx context.Context, req *connect.Request[lemonadev1.IssueInviteRequest]) (*connect.Response[lemonadev1.IssueInviteResponse], error) {
	m := req.Msg
	res, err := h.svc.IssueInvite(ctx, control.IssueInviteRequest{
		SpaceID: m.GetSpaceId(), OpID: m.GetOpId(), DeviceID: m.GetDeviceId(), Role: m.GetRole(),
		NodeScope: scopeFromProto(m.GetNodeScope()), IssuedAt: m.GetIssuedAt(), ExpiresAt: m.GetExpiresAt(),
		Signature: m.GetSignature(),
	})
	if err != nil {
		return nil, ToConnectError(err)
	}
	return connect.NewResponse(&lemonadev1.IssueInviteResponse{
		InviteId: res.InviteID, Token: res.Token, Role: res.Role, NodeScope: scopeToProto(res.NodeScope),
		ExpiresAt: res.ExpiresAt, Status: res.Status, TokenReturned: res.TokenReturned,
	}), nil
}

func (h *ControlHandler) ClaimInvite(ctx context.Context, req *connect.Request[lemonadev1.ClaimInviteRequest]) (*connect.Response[lemonadev1.ClaimInviteResponse], error) {
	m := req.Msg
	dev := m.GetDevice()
	if dev == nil {
		return nil, ToConnectError(domain.Err(domain.CodeInvalidPayload))
	}
	res, err := h.svc.ClaimInvite(ctx, control.ClaimInviteRequest{
		Token: m.GetToken(), DeviceID: dev.GetDeviceId(),
		Ed25519Public: dev.GetEd25519PublicKey(), X25519Public: dev.GetX25519PublicKey(),
		Nonce: m.GetNonce(), IssuedAt: m.GetIssuedAt(), ExpiresAt: m.GetExpiresAt(), Signature: m.GetSignature(),
	})
	if err != nil {
		return nil, ToConnectError(err)
	}
	return connect.NewResponse(&lemonadev1.ClaimInviteResponse{
		ClaimId: res.ClaimID, InviteId: res.InviteID, Status: res.Status, ExpiresAt: res.ExpiresAt,
	}), nil
}

func (h *ControlHandler) ApproveInviteClaim(ctx context.Context, req *connect.Request[lemonadev1.ApproveInviteClaimRequest]) (*connect.Response[lemonadev1.ApproveInviteClaimResponse], error) {
	m := req.Msg
	res, err := h.svc.ApproveInviteClaim(ctx, control.ApproveInviteClaimRequest{
		SpaceID: m.GetSpaceId(), OpID: m.GetOpId(), DeviceID: m.GetDeviceId(), ClaimID: m.GetClaimId(),
		IssuedAt: m.GetIssuedAt(), ExpiresAt: m.GetExpiresAt(), Signature: m.GetSignature(),
	})
	if err != nil {
		return nil, ToConnectError(err)
	}
	return connect.NewResponse(&lemonadev1.ApproveInviteClaimResponse{
		DeviceId: res.DeviceID, Role: res.Role, NodeScope: scopeToProto(res.NodeScope),
		AuthVersion: res.AuthVersion, DirectorySeq: res.DirectorySeq,
	}), nil
}

func (h *ControlHandler) RevokeInvite(ctx context.Context, req *connect.Request[lemonadev1.RevokeInviteRequest]) (*connect.Response[lemonadev1.RevokeInviteResponse], error) {
	m := req.Msg
	res, err := h.svc.RevokeInvite(ctx, control.RevokeInviteRequest{
		SpaceID: m.GetSpaceId(), OpID: m.GetOpId(), DeviceID: m.GetDeviceId(), InviteID: m.GetInviteId(),
		IssuedAt: m.GetIssuedAt(), ExpiresAt: m.GetExpiresAt(), Signature: m.GetSignature(),
	})
	if err != nil {
		return nil, ToConnectError(err)
	}
	return connect.NewResponse(&lemonadev1.RevokeInviteResponse{
		InviteId: res.InviteID, Status: res.Status, AuthVersion: res.AuthVersion, DirectorySeq: res.DirectorySeq,
	}), nil
}

func (h *ControlHandler) UpdateDeviceAuthorization(ctx context.Context, req *connect.Request[lemonadev1.UpdateDeviceAuthorizationRequest]) (*connect.Response[lemonadev1.UpdateDeviceAuthorizationResponse], error) {
	m := req.Msg
	res, err := h.svc.UpdateDeviceAuthorization(ctx, control.UpdateDeviceAuthRequest{
		SpaceID: m.GetSpaceId(), OpID: m.GetOpId(), DeviceID: m.GetDeviceId(), TargetDeviceID: m.GetTargetDeviceId(),
		Role: m.GetRole(), NodeScope: scopeFromProto(m.GetNodeScope()),
		IssuedAt: m.GetIssuedAt(), ExpiresAt: m.GetExpiresAt(), Signature: m.GetSignature(),
	})
	if err != nil {
		return nil, ToConnectError(err)
	}
	return connect.NewResponse(&lemonadev1.UpdateDeviceAuthorizationResponse{
		DeviceId: res.DeviceID, Role: res.Role, NodeScope: scopeToProto(res.NodeScope),
		AuthVersion: res.AuthVersion, DirectorySeq: res.DirectorySeq,
	}), nil
}

func (h *ControlHandler) RevokeDevice(ctx context.Context, req *connect.Request[lemonadev1.RevokeDeviceRequest]) (*connect.Response[lemonadev1.RevokeDeviceResponse], error) {
	m := req.Msg
	res, err := h.svc.RevokeDevice(ctx, control.RevokeDeviceRequest{
		SpaceID: m.GetSpaceId(), OpID: m.GetOpId(), DeviceID: m.GetDeviceId(), TargetDeviceID: m.GetTargetDeviceId(),
		IssuedAt: m.GetIssuedAt(), ExpiresAt: m.GetExpiresAt(), Signature: m.GetSignature(),
	})
	if err != nil {
		return nil, ToConnectError(err)
	}
	return connect.NewResponse(&lemonadev1.RevokeDeviceResponse{
		TargetDeviceId: res.TargetDeviceID, Status: res.Status, AuthVersion: res.AuthVersion, DirectorySeq: res.DirectorySeq,
	}), nil
}

func (h *ControlHandler) RegisterNode(ctx context.Context, req *connect.Request[lemonadev1.RegisterNodeRequest]) (*connect.Response[lemonadev1.RegisterNodeResponse], error) {
	m := req.Msg
	res, err := h.svc.RegisterNode(ctx, control.RegisterNodeRequest{
		SpaceID: m.GetSpaceId(), NodeID: m.GetNodeId(),
		Ed25519Public: m.GetEd25519PublicKey(), X25519Public: m.GetX25519PublicKey(),
		Name: m.GetName(), Nonce: m.GetNonce(),
		NodeIssuedAt: m.GetNodeIssuedAt(), NodeExpiresAt: m.GetNodeExpiresAt(), NodeSignature: m.GetNodeSignature(),
		OwnerOpID: m.GetOwnerOpId(), OwnerDeviceID: m.GetOwnerDeviceId(),
		OwnerIssuedAt: m.GetOwnerIssuedAt(), OwnerExpiresAt: m.GetOwnerExpiresAt(), OwnerSignature: m.GetOwnerSignature(),
		TicketID: m.GetTicketId(), TicketBody: m.GetTicketBody(), TicketBootstrapID: m.GetTicketBootstrapId(),
		TicketDeviceTag: m.GetTicketDeviceTag(), TicketOperatorTag: m.GetTicketOperatorTag(),
		TicketTargetRegion: m.GetTicketTargetRegion(), TicketPermissionCeiling: m.GetTicketPermissionCeiling(),
		TicketRequestedRole: m.GetTicketRequestedRole(),
	})
	if err != nil {
		return nil, ToConnectError(err)
	}
	return connect.NewResponse(&lemonadev1.RegisterNodeResponse{
		NodeId: res.NodeID, SpaceId: res.SpaceID, AuthorityPublicKey: res.AuthorityPublicKey,
		AuthorityFingerprint: res.AuthorityFingerprint, AuthVersion: res.AuthVersion,
		DirectorySeq: res.DirectorySeq, Snapshot: SignedSnapshotToProto(res.Snapshot),
		Replayed: res.Replayed, TicketState: res.TicketState,
	}), nil
}

func (h *ControlHandler) RevokeNode(ctx context.Context, req *connect.Request[lemonadev1.RevokeNodeRequest]) (*connect.Response[lemonadev1.RevokeNodeResponse], error) {
	m := req.Msg
	res, err := h.svc.RevokeNode(ctx, control.RevokeNodeRequest{
		SpaceID: m.GetSpaceId(), OpID: m.GetOpId(), DeviceID: m.GetDeviceId(), NodeID: m.GetNodeId(),
		IssuedAt: m.GetIssuedAt(), ExpiresAt: m.GetExpiresAt(), Signature: m.GetSignature(),
	})
	if err != nil {
		return nil, ToConnectError(err)
	}
	return connect.NewResponse(&lemonadev1.RevokeNodeResponse{
		NodeId: res.NodeID, Status: res.Status, AuthVersion: res.AuthVersion, DirectorySeq: res.DirectorySeq,
	}), nil
}

func (h *ControlHandler) UpdateNodeEndpoints(ctx context.Context, req *connect.Request[lemonadev1.UpdateNodeEndpointsRequest]) (*connect.Response[lemonadev1.UpdateNodeEndpointsResponse], error) {
	m := req.Msg
	endpoints := make([]domain.EndpointHint, 0, len(m.GetEndpoints()))
	for _, ep := range m.GetEndpoints() {
		endpoints = append(endpoints, domain.EndpointHint{Kind: ep.GetKind(), Address: ep.GetAddress()})
	}
	res, err := h.svc.UpdateNodeEndpoints(ctx, control.UpdateNodeEndpointsRequest{
		SpaceID: m.GetSpaceId(), NodeID: m.GetNodeId(), OpID: m.GetOpId(),
		Endpoints: endpoints, Nonce: m.GetNonce(),
		IssuedAt: m.GetIssuedAt(), ExpiresAt: m.GetExpiresAt(), Signature: m.GetSignature(),
	})
	if err != nil {
		return nil, ToConnectError(err)
	}
	return connect.NewResponse(&lemonadev1.UpdateNodeEndpointsResponse{
		NodeId: res.NodeID, SpaceId: res.SpaceID, AuthVersion: res.AuthVersion,
		DirectorySeq: res.DirectorySeq, AppliedDirectorySeq: res.AppliedDirectorySeq,
		Replayed: res.Replayed, Snapshot: SignedSnapshotToProto(res.Snapshot),
	}), nil
}

func (h *ControlHandler) IssueEnrollmentTicket(ctx context.Context, req *connect.Request[lemonadev1.IssueEnrollmentTicketRequest]) (*connect.Response[lemonadev1.IssueEnrollmentTicketResponse], error) {
	m := req.Msg
	res, err := h.svc.IssueEnrollmentTicket(ctx, control.IssueEnrollmentTicketRequest{
		SpaceID: m.GetSpaceId(), OpID: m.GetOpId(), DeviceID: m.GetDeviceId(),
		BootstrapID: m.GetBootstrapId(), DeviceTag: m.GetDeviceTag(), OperatorTag: m.GetOperatorTag(),
		TargetRegion: m.GetTargetRegion(), PermissionCeiling: m.GetPermissionCeiling(),
		IssuedAt: m.GetIssuedAt(), ExpiresAt: m.GetExpiresAt(), Signature: m.GetSignature(),
	})
	if err != nil {
		return nil, ToConnectError(err)
	}
	return connect.NewResponse(&lemonadev1.IssueEnrollmentTicketResponse{
		TicketId: res.TicketID, TicketBody: res.TicketBody, State: res.State,
		IssuedAt: res.IssuedAt, ExpiresAt: res.ExpiresAt, Reissued: res.Reissued,
	}), nil
}

func (h *ControlHandler) HandoffEnrollmentTicket(ctx context.Context, req *connect.Request[lemonadev1.HandoffEnrollmentTicketRequest]) (*connect.Response[lemonadev1.HandoffEnrollmentTicketResponse], error) {
	m := req.Msg
	res, err := h.svc.HandoffEnrollmentTicket(ctx, control.HandoffEnrollmentTicketRequest{
		SpaceID: m.GetSpaceId(), OpID: m.GetOpId(), DeviceID: m.GetDeviceId(), TicketID: m.GetTicketId(),
		IssuedAt: m.GetIssuedAt(), ExpiresAt: m.GetExpiresAt(), Signature: m.GetSignature(),
	})
	if err != nil {
		return nil, ToConnectError(err)
	}
	return connect.NewResponse(&lemonadev1.HandoffEnrollmentTicketResponse{TicketId: res.TicketID, State: res.State}), nil
}

func (h *ControlHandler) RevokeEnrollmentTicket(ctx context.Context, req *connect.Request[lemonadev1.RevokeEnrollmentTicketRequest]) (*connect.Response[lemonadev1.RevokeEnrollmentTicketResponse], error) {
	m := req.Msg
	res, err := h.svc.RevokeEnrollmentTicket(ctx, control.RevokeEnrollmentTicketRequest{
		SpaceID: m.GetSpaceId(), OpID: m.GetOpId(), DeviceID: m.GetDeviceId(), TicketID: m.GetTicketId(),
		IssuedAt: m.GetIssuedAt(), ExpiresAt: m.GetExpiresAt(), Signature: m.GetSignature(),
	})
	if err != nil {
		return nil, ToConnectError(err)
	}
	return connect.NewResponse(&lemonadev1.RevokeEnrollmentTicketResponse{TicketId: res.TicketID, State: res.State}), nil
}

func (h *ControlHandler) GetDirectorySnapshot(ctx context.Context, req *connect.Request[lemonadev1.GetDirectorySnapshotRequest]) (*connect.Response[lemonadev1.GetDirectorySnapshotResponse], error) {
	snap, err := h.svc.GetDirectorySnapshot(ctx, FromProtoReadRequest(req.Msg.GetReadRequest()))
	if err != nil {
		return nil, ToConnectError(err)
	}
	return connect.NewResponse(&lemonadev1.GetDirectorySnapshotResponse{Snapshot: SignedSnapshotToProto(snap)}), nil
}

func (h *ControlHandler) WatchDirectoryVersion(ctx context.Context, req *connect.Request[lemonadev1.WatchDirectoryVersionRequest], stream *connect.ServerStream[lemonadev1.WatchDirectoryVersionResponse]) error {
	err := h.svc.WatchDirectoryVersion(ctx, FromProtoReadRequest(req.Msg.GetReadRequest()), func(v domain.DirectoryVersion) error {
		return stream.Send(DirectoryVersionToProto(v))
	})
	if err != nil {
		return ToConnectError(err)
	}
	return nil
}

func (h *ControlHandler) SubmitTicketCommand(ctx context.Context, req *connect.Request[lemonadev1.SubmitTicketCommandRequest]) (*connect.Response[lemonadev1.SubmitTicketCommandResponse], error) {
	m := req.Msg.GetEnvelope()
	if m == nil {
		return nil, ToConnectError(domain.Err(domain.CodeInvalidPayload))
	}
	env := domain.CommandEnvelope{
		SchemaVersion: m.GetSchemaVersion(), SpaceID: m.GetSpaceId(), CommandID: m.GetCommandId(), Type: m.GetType(),
		Target:   domain.CommandTarget{NodeID: m.GetTargetNodeId(), SessionID: m.GetTargetSessionId(), IncarnationID: m.GetTargetIncarnationId()},
		Actor:    domain.CommandActor{Kind: m.GetActorKind(), ID: m.GetActorId(), DeviceID: m.GetActorDeviceId()},
		IssuedAt: m.GetIssuedAt(), ExpiresAt: m.GetExpiresAt(),
		Preconditions: domain.CommandPreconditions{Epoch: m.GetPreconditionEpoch(), State: m.GetPreconditionState(), ExpectedSeq: m.GetPreconditionExpectedSeq(), WorkspaceGeneration: m.GetPreconditionWorkspaceGeneration(), LeaseEpoch: m.GetPreconditionLeaseEpoch()},
		Payload:       m.GetPayload(), PayloadHash: m.GetPayloadHash(), SignerID: m.GetSignerId(), Signature: m.GetSignature(),
	}
	res, err := h.svc.SubmitTicketCommand(ctx, control.TicketCommandRequest{Envelope: env})
	if err != nil {
		return nil, ToConnectError(err)
	}
	return connect.NewResponse(&lemonadev1.SubmitTicketCommandResponse{
		TicketId: res.TicketID, AttemptId: res.AttemptID, BundleId: res.BundleID,
		DecisionId: res.DecisionID, State: res.State, Replayed: res.Replayed,
	}), nil
}

func (h *ControlHandler) ReadTicket(ctx context.Context, req *connect.Request[lemonadev1.ReadTicketRequest]) (*connect.Response[lemonadev1.ReadTicketResponse], error) {
	m := req.Msg.GetReadRequest()
	if m == nil {
		return nil, ToConnectError(domain.Err(domain.CodeInvalidReadRequest))
	}
	rr := domain.ReadRequest{
		SchemaVersion: m.GetSchemaVersion(), SpaceID: m.GetSpaceId(), RequestID: m.GetRequestId(),
		SignerKind: m.GetSignerKind(), SignerID: m.GetSignerId(), TargetService: m.GetTargetService(),
		RequestKind: m.GetRequestKind(), TargetID: m.GetTargetId(), Query: m.GetQuery(),
		IssuedAt: m.GetIssuedAt(), ExpiresAt: m.GetExpiresAt(), Signature: m.GetSignature(),
	}
	body, err := h.svc.ReadTicket(ctx, control.TicketReadRequest{Request: rr})
	if err != nil {
		return nil, ToConnectError(err)
	}
	return connect.NewResponse(&lemonadev1.ReadTicketResponse{PayloadJson: string(body)}), nil
}

func (h *ControlHandler) SubmitSuperBotCommand(ctx context.Context, req *connect.Request[lemonadev1.SubmitSuperBotCommandRequest]) (*connect.Response[lemonadev1.SubmitSuperBotCommandResponse], error) {
	m := req.Msg.GetEnvelope()
	if m == nil {
		return nil, ToConnectError(domain.Err(domain.CodeInvalidPayload))
	}
	env := domain.CommandEnvelope{
		SchemaVersion: m.GetSchemaVersion(), SpaceID: m.GetSpaceId(), CommandID: m.GetCommandId(), Type: m.GetType(),
		Target:   domain.CommandTarget{NodeID: m.GetTargetNodeId(), SessionID: m.GetTargetSessionId(), IncarnationID: m.GetTargetIncarnationId()},
		Actor:    domain.CommandActor{Kind: m.GetActorKind(), ID: m.GetActorId(), DeviceID: m.GetActorDeviceId()},
		IssuedAt: m.GetIssuedAt(), ExpiresAt: m.GetExpiresAt(),
		Preconditions: domain.CommandPreconditions{Epoch: m.GetPreconditionEpoch(), State: m.GetPreconditionState(), ExpectedSeq: m.GetPreconditionExpectedSeq(), WorkspaceGeneration: m.GetPreconditionWorkspaceGeneration(), LeaseEpoch: m.GetPreconditionLeaseEpoch()},
		Payload:       m.GetPayload(), PayloadHash: m.GetPayloadHash(), SignerID: m.GetSignerId(), Signature: m.GetSignature(),
	}
	res, err := h.svc.SubmitSuperBotCommand(ctx, control.SuperBotCommandRequest{Envelope: env})
	if err != nil {
		return nil, ToConnectError(err)
	}
	return connect.NewResponse(&lemonadev1.SubmitSuperBotCommandResponse{
		GoalId: res.GoalID, DraftDigest: res.DraftDigest, State: res.State, TicketId: res.TicketID,
		AttemptId: res.AttemptID, SessionId: res.SessionID, ReasonCode: res.ReasonCode,
		ActionState: res.ActionState, Replayed: res.Replayed,
	}), nil
}

func (h *ControlHandler) ReadSuperBot(ctx context.Context, req *connect.Request[lemonadev1.ReadSuperBotRequest]) (*connect.Response[lemonadev1.ReadSuperBotResponse], error) {
	m := req.Msg.GetReadRequest()
	if m == nil {
		return nil, ToConnectError(domain.Err(domain.CodeInvalidReadRequest))
	}
	rr := domain.ReadRequest{
		SchemaVersion: m.GetSchemaVersion(), SpaceID: m.GetSpaceId(), RequestID: m.GetRequestId(),
		SignerKind: m.GetSignerKind(), SignerID: m.GetSignerId(), TargetService: m.GetTargetService(),
		RequestKind: m.GetRequestKind(), TargetID: m.GetTargetId(), Query: m.GetQuery(),
		IssuedAt: m.GetIssuedAt(), ExpiresAt: m.GetExpiresAt(), Signature: m.GetSignature(),
	}
	body, err := h.svc.ReadSuperBot(ctx, control.SuperBotReadRequest{Request: rr})
	if err != nil {
		return nil, ToConnectError(err)
	}
	return connect.NewResponse(&lemonadev1.ReadSuperBotResponse{PayloadJson: string(body)}), nil
}
