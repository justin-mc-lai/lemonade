package control

import (
	"context"
	"crypto/ed25519"
	"database/sql"
	"encoding/json"

	"github.com/lemonade-app/lemonade/internal/domain"
)

const ticketCommandIDMScope = "ticket_command"

// authorizeTicketCommand verifies the lemonade.command.v1 envelope against the
// signer's device key in the control directory, then applies the same business
// authorization shape as space ops: active membership, owner/collaborator
// role, node scope, credential window and idempotency.
func (s *Service) authorizeTicketCommand(ctx context.Context, tx *sql.Tx, env domain.CommandEnvelope, now int64) (*spaceRow, *deviceRow, []byte, *idemRow, *domain.Error, error) {
	actorKind := env.Actor.Kind
	if actorKind == "" {
		actorKind = domain.SignerKindDevice
	}
	base := auditRecord{
		At: now, SpaceID: env.SpaceID, ActorKind: actorKind, ActorID: env.SignerID,
		Action: env.Type, TargetKind: "ticket", TargetID: env.Target.SessionID,
		CorrelationID: env.CommandID,
	}
	space, err := loadSpace(ctx, tx)
	if err != nil {
		return nil, nil, nil, nil, nil, err
	}
	if space == nil {
		_, derr, aerr := s.failAudit(ctx, tx, base, domain.CodeSpaceNotInitialized)
		return nil, nil, nil, nil, derr, aerr
	}
	base.SpaceID = space.SpaceID
	base.AuthVersion = space.AuthVersion
	base.DirectorySeq = space.DirectorySeq
	if env.SpaceID != space.SpaceID {
		_, derr, aerr := s.failAudit(ctx, tx, base, domain.CodeSpaceMismatch)
		return nil, nil, nil, nil, derr, aerr
	}
	var actor *deviceRow
	if actorKind == domain.SignerKindNode {
		if env.Type != domain.CommandTypeEvidenceIngest {
			_, derr, aerr := s.failAudit(ctx, tx, base, domain.CodeUnsupportedCapability)
			return nil, nil, nil, nil, derr, aerr
		}
		node, err := loadNodeByID(ctx, tx, env.SignerID)
		if err != nil {
			return nil, nil, nil, nil, nil, err
		}
		if node == nil || node.Status == domain.StatusRevoked || node.Status != domain.StatusActive {
			_, derr, aerr := s.failAudit(ctx, tx, base, domain.CodeMembershipNotActive)
			return nil, nil, nil, nil, derr, aerr
		}
		if err := domain.VerifyCommandEnvelope(ed25519.PublicKey(node.Ed25519Public), env); err != nil {
			_, derr, aerr := s.failAudit(ctx, tx, base, domain.CodeInvalidSignature)
			return nil, nil, nil, nil, derr, aerr
		}
		actor = &deviceRow{DeviceID: node.NodeID, Ed25519Public: node.Ed25519Public, Status: node.Status, Role: string(domain.RoleCollaborator)}
	}
	if actor == nil {
		actor, err = loadDeviceByID(ctx, tx, env.SignerID)
		if err != nil {
			return nil, nil, nil, nil, nil, err
		}
	}
	if actor == nil {
		_, derr, aerr := s.failAudit(ctx, tx, base, domain.CodeMembershipNotActive)
		return nil, nil, nil, nil, derr, aerr
	}
	if err := domain.VerifyCommandEnvelope(ed25519.PublicKey(actor.Ed25519Public), env); err != nil {
		_, derr, aerr := s.failAudit(ctx, tx, base, domain.CodeInvalidSignature)
		return nil, nil, nil, nil, derr, aerr
	}
	if actor.Status == domain.StatusRevoked {
		_, derr, aerr := s.failAudit(ctx, tx, base, domain.CodeMembershipRevoked)
		return nil, nil, nil, nil, derr, aerr
	}
	if actor.Status != domain.StatusActive {
		_, derr, aerr := s.failAudit(ctx, tx, base, domain.CodeMembershipNotActive)
		return nil, nil, nil, nil, derr, aerr
	}
	if actor.Role != string(domain.RoleOwner) && actor.Role != string(domain.RoleCollaborator) {
		_, derr, aerr := s.failAudit(ctx, tx, base, domain.CodeInsufficientRole)
		return nil, nil, nil, nil, derr, aerr
	}
	if env.Target.NodeID != "" && !domain.ScopeAllows(actor.NodeScope, env.Target.NodeID) {
		_, derr, aerr := s.failAudit(ctx, tx, base, domain.CodeNodeOutOfScope)
		return nil, nil, nil, nil, derr, aerr
	}
	raw, err := domain.Encode(domain.CommandEnvelopeValueForControl(env))
	if err != nil {
		return nil, nil, nil, nil, nil, err
	}
	digest := domain.SHA256(raw)
	idem, err := loadIdem(ctx, tx, ticketCommandIDMScope, env.CommandID)
	if err != nil {
		return nil, nil, nil, nil, nil, err
	}
	if idem != nil {
		if string(idem.RequestDigest) != string(digest) {
			_, derr, aerr := s.failAudit(ctx, tx, base, domain.CodeCommandIDConflict)
			return nil, nil, nil, nil, derr, aerr
		}
		return space, actor, digest, idem, nil, nil
	}
	if derr := validWindow(now, env.IssuedAt, env.ExpiresAt); derr != nil {
		_, derr2, aerr := s.failAudit(ctx, tx, base, derr.Code)
		return nil, nil, nil, nil, derr2, aerr
	}
	return space, actor, digest, idem, nil, nil
}

func insertIdemForTicket(ctx context.Context, q queryer, key string, requestDigest, resultDigest []byte, resultJSON string, now int64) error {
	_, err := q.ExecContext(ctx, `INSERT INTO idempotency_ops(scope, idem_key, request_digest, result_digest, result_json, created_at)
		VALUES(?,?,?,?,?,?)`, ticketCommandIDMScope, key, requestDigest, resultDigest, resultJSON, now)
	return err
}

func decodeTicketResult(s string) *TicketResult {
	var r TicketResult
	if err := json.Unmarshal([]byte(s), &r); err != nil {
		return nil
	}
	return &r
}
