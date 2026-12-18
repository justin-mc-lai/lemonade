package sshbootstrap

import (
	"context"
	"crypto/ed25519"
	"time"

	"github.com/lemonade-app/lemonade/internal/client"
	"github.com/lemonade-app/lemonade/internal/domain"
)

// TicketIssueRequest carries only the public binding dimensions. The ticket
// body is a control-plane-generated secret returned once and never logged.
type TicketIssueRequest struct {
	SpaceID           string
	BootstrapID       string
	DeviceTag         string
	OperatorTag       string
	TargetRegion      string
	PermissionCeiling string
}

type TicketIssueResult struct {
	TicketID   string
	TicketBody string
	State      string
	IssuedAt   int64
	ExpiresAt  int64
	Reissued   bool
}

// TicketFields are sent atomically with RegisterNode. Body is secret.
type TicketFields struct {
	TicketID          string
	TicketBody        string
	BootstrapID       string
	DeviceTag         string
	OperatorTag       string
	TargetRegion      string
	PermissionCeiling string
	RequestedRole     string
}

// ProductionControl is the change 1 control plane surface used by the real
// desktop bootstrap flow. All methods talk to the configured control service
// and require no injected in-memory state.
type ProductionControl interface {
	IssueEnrollmentTicket(ctx context.Context, req TicketIssueRequest) (TicketIssueResult, error)
	RegisterNodeWithTicket(ctx context.Context, req RegistrationRequest, ticket TicketFields) (RegistrationResult, error)
	HandoffEnrollmentTicket(ctx context.Context, ticketID string) error
	RevokeEnrollmentTicket(ctx context.Context, ticketID string) error
	RevokeNode(ctx context.Context, nodeID string) error
	GetDirectorySnapshot(ctx context.Context) (*domain.SignedSnapshot, error)
}

// ClientProductionControl adapts the real control client plus device identity
// to ProductionControl. Private keys remain in the desktop key store.
type ClientProductionControl struct {
	Control  *client.Control
	Identity *client.Identity
	SpaceID  string
	Clock    domain.Clock
}

var _ ProductionControl = (*ClientProductionControl)(nil)

func (a *ClientProductionControl) now() int64 {
	if a.Clock == nil {
		return time.Now().UnixMilli()
	}
	return domain.NowMillis(a.Clock)
}

func (a *ClientProductionControl) valid() error {
	if a == nil || a.Control == nil || a.Identity == nil || a.Identity.ID == "" ||
		len(a.Identity.EdPriv) != ed25519.PrivateKeySize || a.SpaceID == "" {
		return fail(CodeServiceNotStarted, "control")
	}
	return nil
}

func mapControlError(err error) error {
	if err == nil {
		return nil
	}
	if _, ok := domain.AsError(err); ok {
		return mapControlCode(err)
	}
	de := client.DomainErrorFromConnect(err)
	if _, ok := domain.AsError(de); ok {
		return mapControlCode(de)
	}
	if ce, ok := de.(*CanonicalError); ok {
		return ce
	}
	return de
}

func (a *ClientProductionControl) IssueEnrollmentTicket(ctx context.Context, req TicketIssueRequest) (TicketIssueResult, error) {
	if err := a.valid(); err != nil {
		return TicketIssueResult{}, err
	}
	if req.SpaceID == "" {
		req.SpaceID = a.SpaceID
	}
	now := a.now()
	ttl := int64((10 * time.Minute) / time.Millisecond)
	protoReq, err := a.Identity.SignedIssueEnrollmentTicketRequest(
		req.SpaceID, domain.NewID("op"), req.BootstrapID, req.DeviceTag, req.OperatorTag,
		req.TargetRegion, req.PermissionCeiling, now, now+ttl,
	)
	if err != nil {
		return TicketIssueResult{}, fail(CodeServiceNotStarted, "issue_ticket")
	}
	res, err := a.Control.IssueEnrollmentTicket(ctx, protoReq)
	if err != nil {
		return TicketIssueResult{}, mapControlError(err)
	}
	return TicketIssueResult{
		TicketID: res.GetTicketId(), TicketBody: res.GetTicketBody(), State: res.GetState(),
		IssuedAt: res.GetIssuedAt(), ExpiresAt: res.GetExpiresAt(), Reissued: res.GetReissued(),
	}, nil
}

func (a *ClientProductionControl) RegisterNodeWithTicket(ctx context.Context, req RegistrationRequest, ticket TicketFields) (RegistrationResult, error) {
	if err := a.valid(); err != nil {
		return RegistrationResult{}, err
	}
	if req.SpaceID == "" {
		req.SpaceID = a.SpaceID
	}
	protoReq, err := a.Identity.SignedRegisterNodeWithTicketRequest(
		req.SpaceID, req.NodeID, req.Ed25519Public, req.X25519Public, req.Name, req.Nonce,
		req.NodeIssuedAt, req.NodeExpiresAt, req.NodeSignature,
		req.OwnerOpID, req.OwnerIssuedAt, req.OwnerExpiresAt,
		client.EnrollmentTicketFields{
			TicketID: ticket.TicketID, TicketBody: ticket.TicketBody,
			BootstrapID: ticket.BootstrapID, DeviceTag: ticket.DeviceTag,
			OperatorTag: ticket.OperatorTag, TargetRegion: ticket.TargetRegion,
			PermissionCeiling: ticket.PermissionCeiling, RequestedRole: ticket.RequestedRole,
		},
	)
	if err != nil {
		return RegistrationResult{}, fail(domain.CodeInvalidState, "register_node")
	}
	res, err := a.Control.RegisterNode(ctx, protoReq)
	if err != nil {
		return RegistrationResult{}, mapControlError(err)
	}
	snap := client.SignedSnapshotFromProto(res.GetSnapshot())
	snapshotValid := false
	if snap != nil {
		if _, verr := domain.VerifyDirectorySnapshot(ed25519.PublicKey(res.GetAuthorityPublicKey()), snap.Blob, snap.Signature); verr == nil {
			snapshotValid = true
		}
	}
	if !snapshotValid {
		return RegistrationResult{}, fail(domain.CodeInvalidSignature, "register_node")
	}
	return RegistrationResult{
		NodeID: res.GetNodeId(), AuthorityPublicKey: res.GetAuthorityPublicKey(),
		AuthorityFingerprint: res.GetAuthorityFingerprint(),
		DirectorySeq:         res.GetDirectorySeq(), AuthVersion: res.GetAuthVersion(),
		SnapshotValid: snapshotValid, Replayed: res.GetReplayed(),
		NodeX25519Public: append([]byte(nil), req.X25519Public...),
		TicketState:      res.GetTicketState(),
	}, nil
}

func (a *ClientProductionControl) HandoffEnrollmentTicket(ctx context.Context, ticketID string) error {
	if err := a.valid(); err != nil {
		return err
	}
	now := a.now()
	ttl := int64((5 * time.Minute) / time.Millisecond)
	req, err := a.Identity.SignedHandoffEnrollmentTicketRequest(a.SpaceID, domain.NewID("op"), ticketID, now, now+ttl)
	if err != nil {
		return fail(domain.CodeInvalidState, "handoff_ticket")
	}
	if _, err := a.Control.HandoffEnrollmentTicket(ctx, req); err != nil {
		return mapControlError(err)
	}
	return nil
}

func (a *ClientProductionControl) RevokeEnrollmentTicket(ctx context.Context, ticketID string) error {
	if err := a.valid(); err != nil {
		return err
	}
	now := a.now()
	ttl := int64((5 * time.Minute) / time.Millisecond)
	req, err := a.Identity.SignedRevokeEnrollmentTicketRequest(a.SpaceID, domain.NewID("op"), ticketID, now, now+ttl)
	if err != nil {
		return fail(domain.CodeInvalidState, "revoke_ticket")
	}
	if _, err := a.Control.RevokeEnrollmentTicket(ctx, req); err != nil {
		return mapControlError(err)
	}
	return nil
}

func (a *ClientProductionControl) RevokeNode(ctx context.Context, nodeID string) error {
	if err := a.valid(); err != nil {
		return err
	}
	now := a.now()
	ttl := int64((5 * time.Minute) / time.Millisecond)
	req, err := a.Identity.SignedRevokeNodeRequest(a.SpaceID, domain.NewID("op"), nodeID, now, now+ttl)
	if err != nil {
		return fail(domain.CodeInvalidState, "revoke_node")
	}
	if _, err := a.Control.RevokeNode(ctx, req); err != nil {
		return mapControlError(err)
	}
	return nil
}

func (a *ClientProductionControl) GetDirectorySnapshot(ctx context.Context) (*domain.SignedSnapshot, error) {
	if err := a.valid(); err != nil {
		return nil, err
	}
	now := a.now()
	ttl := int64((5 * time.Minute) / time.Millisecond)
	rr, err := a.Identity.SignedReadRequest(
		domain.SignerKindDevice, a.SpaceID, domain.TargetServiceControl,
		domain.RequestKindDirectorySnapshot, a.SpaceID, nil, now, now+ttl,
	)
	if err != nil {
		return nil, fail(domain.CodeInvalidState, "directory_snapshot")
	}
	snap, err := a.Control.GetDirectorySnapshot(ctx, rr)
	if err != nil {
		return nil, mapControlError(err)
	}
	return snap, nil
}
