package sshbootstrap

import (
	"context"
	"fmt"

	"github.com/lemonade-app/lemonade/internal/control"
	"github.com/lemonade-app/lemonade/internal/domain"
)

// mapControlCode translates change 1 control error codes into the bootstrap
// flow's stable codes where the spec promises a specific one.
func mapControlCode(err error) error {
	de, ok := domain.AsError(err)
	if !ok {
		return err
	}
	switch de.Code {
	case domain.CodeNodeKeyConflict, domain.CodeNodeKeyMismatch:
		return fail(CodeNodeKeyMismatch, "register_node")
	case domain.CodeNodeRevoked:
		return fail(CodeTicketRevoked, "register_node")
	case domain.CodeRoleDenied:
		return fail(CodeInsufficientRole, "register_node")
	case CodeTicketReused, CodeTicketExpired, CodeTicketRevoked, CodeTicketSpaceMismatch,
		CodeTicketDeviceMismatch, CodeTicketOperatorMismatch, CodeTicketRegionMismatch,
		CodePermissionCeilingExceeded, CodeInsufficientRole:
		return fail(de.Code, "register_node")
	default:
		return err
	}
}

// ControlRegistration adapts the change 1 control.Service.RegisterNode to the
// bootstrap RegistrationContract. The control service performs the atomic
// ticket-independent dual-signature verification in a single writer tx.
type ControlRegistration struct {
	Svc *control.Service
}

func (a ControlRegistration) RegisterNode(ctx context.Context, req RegistrationRequest) (RegistrationResult, error) {
	res, err := a.Svc.RegisterNode(ctx, control.RegisterNodeRequest{
		SpaceID: req.SpaceID, NodeID: req.NodeID,
		Ed25519Public: req.Ed25519Public, X25519Public: req.X25519Public,
		Name: req.Name, Nonce: req.Nonce,
		NodeIssuedAt: req.NodeIssuedAt, NodeExpiresAt: req.NodeExpiresAt,
		NodeSignature: req.NodeSignature,
		OwnerOpID:     req.OwnerOpID, OwnerDeviceID: req.OwnerDeviceID,
		OwnerIssuedAt: req.OwnerIssuedAt, OwnerExpiresAt: req.OwnerExpiresAt,
		OwnerSignature: req.OwnerSignature,
	})
	if err != nil {
		return RegistrationResult{}, mapControlCode(err)
	}
	snapshotValid := false
	if res.Snapshot != nil {
		if _, verr := domain.VerifyDirectorySnapshot(res.AuthorityPublicKey, res.Snapshot.Blob, res.Snapshot.Signature); verr == nil {
			snapshotValid = true
		}
	}
	if !snapshotValid {
		return RegistrationResult{}, fmt.Errorf("control returned unverifiable signed snapshot")
	}
	return RegistrationResult{
		NodeID: res.NodeID, AuthorityPublicKey: res.AuthorityPublicKey,
		AuthorityFingerprint: res.AuthorityFingerprint,
		DirectorySeq:         res.DirectorySeq, AuthVersion: res.AuthVersion,
		SnapshotValid: snapshotValid,
	}, nil
}

// VerifyPinnedAuthority confirms a fetched snapshot is signed by the pinned
// Space authority public key returned at registration.
func VerifyPinnedAuthority(authorityPub []byte, spaceID string, snap *domain.SignedSnapshot) error {
	if snap == nil {
		return domain.Err(domain.CodeSpaceMismatch)
	}
	dir, err := domain.VerifyDirectorySnapshot(authorityPub, snap.Blob, snap.Signature)
	if err != nil {
		return err
	}
	if dir.SpaceID != spaceID {
		return domain.Err(domain.CodeSpaceMismatch)
	}
	return nil
}
