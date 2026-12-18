package control

import (
	"context"
	"crypto/ed25519"
	"database/sql"
	"encoding/json"

	"github.com/lemonade-app/lemonade/internal/domain"
	"github.com/lemonade-app/lemonade/internal/superbot"
)

const superbotCommandIDMScope = "superbot_command"

// authorizeSuperbotCommand verifies the signed envelope and applies the same
// active membership, owner/collaborator role, node scope, credential window
// and command idempotency rules used by ticket delivery.
func (s *Service) authorizeSuperbotCommand(ctx context.Context, tx *sql.Tx, env domain.CommandEnvelope, canonical string, now int64) (*spaceRow, *deviceRow, []byte, *idemRow, *domain.Error, error) {
	actorKind := env.Actor.Kind
	if actorKind == "" {
		actorKind = domain.SignerKindDevice
	}
	base := auditRecord{
		At: now, SpaceID: env.SpaceID, ActorKind: actorKind, ActorID: env.SignerID,
		Action: canonical, TargetKind: "superbot_goal", TargetID: env.CommandID,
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
	if actorKind != domain.SignerKindDevice && actorKind != "" {
		_, derr, aerr := s.failAudit(ctx, tx, base, domain.CodeInsufficientRole)
		return nil, nil, nil, nil, derr, aerr
	}
	raw, err := domain.Encode(domain.CommandEnvelopeValueForControl(env))
	if err != nil {
		return nil, nil, nil, nil, nil, err
	}
	digest := domain.SHA256(raw)
	// The frozen contract maps any field change on an existing command ID,
	// including its signature, to command_id_conflict before signature checks.
	idem, err := loadIdem(ctx, tx, superbotCommandIDMScope, env.CommandID)
	if err != nil {
		return nil, nil, nil, nil, nil, err
	}
	if idem != nil && string(idem.RequestDigest) != string(digest) {
		_, derr, aerr := s.failAudit(ctx, tx, base, domain.CodeCommandIDConflict)
		return nil, nil, nil, nil, derr, aerr
	}
	actor, err := loadDeviceByID(ctx, tx, env.SignerID)
	if err != nil {
		return nil, nil, nil, nil, nil, err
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
	if idem != nil {
		return space, actor, digest, idem, nil, nil
	}
	if derr := validWindow(now, env.IssuedAt, env.ExpiresAt); derr != nil {
		code := derr.Code
		if code == domain.CodeRequestExpired {
			code = domain.CodeCommandExpired
		}
		_, derr2, aerr := s.failAudit(ctx, tx, base, code)
		return nil, nil, nil, nil, derr2, aerr
	}
	return space, actor, digest, idem, nil, nil
}

func insertIdemForSuperbot(ctx context.Context, q queryer, key string, requestDigest, resultDigest []byte, resultJSON string, now int64) error {
	_, err := q.ExecContext(ctx, `INSERT INTO idempotency_ops(scope, idem_key, request_digest, result_digest, result_json, created_at)
		VALUES(?,?,?,?,?,?)`, superbotCommandIDMScope, key, requestDigest, resultDigest, resultJSON, now)
	return err
}

type superbotStoredResult struct {
	Result    superbot.CommandResult `json:"result"`
	ErrorCode string                 `json:"error_code,omitempty"`
}

func decodeSuperbotStored(s string) (*superbotStoredResult, bool) {
	var st superbotStoredResult
	if err := json.Unmarshal([]byte(s), &st); err == nil && (st.Result.GoalID != "" || st.Result.State != "" || st.ErrorCode != "") {
		return &st, true
	}
	var r superbot.CommandResult
	if err := json.Unmarshal([]byte(s), &r); err == nil && (r.GoalID != "" || r.State != "") {
		return &superbotStoredResult{Result: r}, true
	}
	return nil, false
}

func decodeSuperbotResult(s string) *superbot.CommandResult {
	st, ok := decodeSuperbotStored(s)
	if !ok {
		return nil
	}
	r := st.Result
	return &r
}

func superbotAuditRecord(space *spaceRow, actor *deviceRow, env domain.CommandEnvelope, canonical, goalID string, now int64) auditRecord {
	actorKind := env.Actor.Kind
	if actorKind == "" {
		actorKind = domain.SignerKindDevice
	}
	targetID := goalID
	if targetID == "" {
		targetID = env.CommandID
	}
	return auditRecord{
		At: now, SpaceID: space.SpaceID, ActorKind: actorKind, ActorID: actor.DeviceID,
		Action: canonical, TargetKind: "superbot_goal", TargetID: targetID,
		AuthVersion: space.AuthVersion, DirectorySeq: space.DirectorySeq, CorrelationID: env.CommandID,
	}
}
