package control

import (
	"bytes"
	"context"
	"crypto/rand"
	"crypto/sha256"
	"database/sql"
	"encoding/base64"
	"encoding/hex"

	"github.com/lemonade-app/lemonade/internal/domain"
)

const (
	OpIssueEnrollmentTicket   = "issue_enrollment_ticket"
	OpHandoffEnrollmentTicket = "handoff_enrollment_ticket"
	OpRevokeEnrollmentTicket  = "revoke_enrollment_ticket"
)

type IssueEnrollmentTicketRequest struct {
	SpaceID           string
	OpID              string
	DeviceID          string
	BootstrapID       string
	DeviceTag         string
	OperatorTag       string
	TargetRegion      string
	PermissionCeiling string
	IssuedAt          int64
	ExpiresAt         int64
	Signature         []byte
}

type IssueEnrollmentTicketResult struct {
	TicketID   string
	TicketBody string
	State      string
	IssuedAt   int64
	ExpiresAt  int64
	Reissued   bool
}

type HandoffEnrollmentTicketRequest struct {
	SpaceID   string
	OpID      string
	DeviceID  string
	TicketID  string
	IssuedAt  int64
	ExpiresAt int64
	Signature []byte
}

type HandoffEnrollmentTicketResult struct {
	TicketID string
	State    string
}

type RevokeEnrollmentTicketRequest struct {
	SpaceID   string
	OpID      string
	DeviceID  string
	TicketID  string
	IssuedAt  int64
	ExpiresAt int64
	Signature []byte
}

type RevokeEnrollmentTicketResult struct {
	TicketID string
	State    string
}

type issueTicketMeta struct {
	TicketID  string `json:"ticket_id"`
	State     string `json:"state"`
	IssuedAt  int64  `json:"issued_at"`
	ExpiresAt int64  `json:"expires_at"`
}

type ticketTransitionMeta struct {
	TicketID string `json:"ticket_id"`
	State    string `json:"state"`
}

func ticketBodyDigest(body string) []byte {
	sum := sha256.Sum256([]byte(body))
	return sum[:]
}

func nodeKeyFingerprint(edPub, xPub []byte) string {
	h := sha256.New()
	_, _ = h.Write(edPub)
	_, _ = h.Write(xPub)
	return hex.EncodeToString(h.Sum(nil))
}

func randomTicketBody() (string, error) {
	b := make([]byte, 32)
	if _, err := rand.Read(b); err != nil {
		return "", domain.Err(domain.CodeInternal)
	}
	return base64.RawURLEncoding.EncodeToString(b), nil
}

func (s *Service) IssueEnrollmentTicket(ctx context.Context, req IssueEnrollmentTicketRequest) (*IssueEnrollmentTicketResult, error) {
	const action = "issue_enrollment_ticket"
	var result *IssueEnrollmentTicketResult
	err := s.runOp(ctx, action, func(tx *sql.Tx) (bool, *domain.Error, error) {
		now := domain.NowMillis(s.clock)
		op := domain.SpaceOp{
			SpaceID: req.SpaceID, OpID: req.OpID, OpType: OpIssueEnrollmentTicket,
			DeviceID: req.DeviceID, IssuedAt: req.IssuedAt, ExpiresAt: req.ExpiresAt,
			TargetID: req.BootstrapID,
			Payload: domain.EncodeIssueEnrollmentTicketPayload(req.BootstrapID, req.DeviceTag,
				req.OperatorTag, req.TargetRegion, req.PermissionCeiling),
		}
		call := spaceOpCall{
			Action: action, SpaceID: req.SpaceID, OpID: req.OpID, DeviceID: req.DeviceID,
			IssuedAt: req.IssuedAt, ExpiresAt: req.ExpiresAt,
			TargetKind: "enrollment_ticket", TargetID: req.BootstrapID,
			Op: op, Signature: req.Signature,
		}
		space, _, digest, idem, derr, txerr := s.authorizeSpaceOp(ctx, tx, call, now)
		if txerr != nil {
			return false, nil, txerr
		}
		if derr != nil {
			return false, derr, nil
		}
		deny := func(code string) (bool, *domain.Error, error) {
			return s.opDeny(ctx, tx, now, space, action, req.DeviceID, "enrollment_ticket", req.BootstrapID, req.OpID, code)
		}
		if idem != nil {
			var meta issueTicketMeta
			if err := decodeMeta(idem.ResultJSON, &meta); err != nil {
				return false, nil, err
			}
			result = &IssueEnrollmentTicketResult{
				TicketID: meta.TicketID, State: meta.State, IssuedAt: meta.IssuedAt,
				ExpiresAt: meta.ExpiresAt, Reissued: true,
			}
			return false, nil, nil
		}
		if req.BootstrapID == "" || req.DeviceTag == "" || req.OperatorTag == "" ||
			req.TargetRegion == "" || req.PermissionCeiling == "" {
			return deny(domain.CodeInvalidPayload)
		}
		existing, err := loadTicketByBootstrap(ctx, tx, req.BootstrapID)
		if err != nil {
			return false, nil, err
		}
		if existing != nil {
			if existing.SpaceID != space.SpaceID {
				return deny(domain.CodeTicketSpaceMismatch)
			}
			meta := issueTicketMeta{
				TicketID: existing.TicketID, State: existingTicketState(existing, now),
				IssuedAt: existing.IssuedAt, ExpiresAt: existing.ExpiresAt,
			}
			if err := s.okAudit(ctx, tx, auditRecord{
				At: now, SpaceID: space.SpaceID, ActorKind: "device", ActorID: req.DeviceID,
				Action: action, TargetKind: "enrollment_ticket", TargetID: existing.TicketID,
				AuthVersion: space.AuthVersion, DirectorySeq: space.DirectorySeq, CorrelationID: req.OpID,
				Detail: detailJSON(map[string]any{"state": meta.State, "reissued": true}),
			}); err != nil {
				return false, nil, err
			}
			resJSON, resDigest, err := encodeMeta(meta)
			if err != nil {
				return false, nil, err
			}
			if err := insertIdem(ctx, tx, spaceOpScope, spaceOpKey(space.SpaceID, req.OpID), digest, resDigest, resJSON, now); err != nil {
				return false, nil, err
			}
			result = &IssueEnrollmentTicketResult{
				TicketID: meta.TicketID, State: meta.State, IssuedAt: meta.IssuedAt,
				ExpiresAt: meta.ExpiresAt, Reissued: true,
			}
			return false, nil, nil
		}
		ticketID := domain.NewID("tkt")
		body, err := randomTicketBody()
		if err != nil {
			return false, nil, err
		}
		expiresAt := now + s.cfg.EnrollmentTicketTTL.Milliseconds()
		if _, err := tx.ExecContext(ctx, `INSERT INTO enrollment_tickets(ticket_id, bootstrap_id, space_id, body_digest,
			device_tag, operator_tag, target_region, permission_ceiling, state, issued_at, expires_at,
			used_at, handed_off_at, revoked_at, created_at, updated_at)
			VALUES(?,?,?,?,?,?,?,?,?,?,?,0,0,0,?,?)`,
			ticketID, req.BootstrapID, space.SpaceID, ticketBodyDigest(body), req.DeviceTag,
			req.OperatorTag, req.TargetRegion, req.PermissionCeiling, "ISSUED", now, expiresAt, now, now); err != nil {
			return false, nil, err
		}
		if err := s.okAudit(ctx, tx, auditRecord{
			At: now, SpaceID: space.SpaceID, ActorKind: "device", ActorID: req.DeviceID,
			Action: action, TargetKind: "enrollment_ticket", TargetID: ticketID,
			AuthVersion: space.AuthVersion, DirectorySeq: space.DirectorySeq, CorrelationID: req.OpID,
			Detail: detailJSON(map[string]any{"state": "ISSUED", "expires_at": expiresAt}),
		}); err != nil {
			return false, nil, err
		}
		meta := issueTicketMeta{TicketID: ticketID, State: "ISSUED", IssuedAt: now, ExpiresAt: expiresAt}
		resJSON, resDigest, err := encodeMeta(meta)
		if err != nil {
			return false, nil, err
		}
		if err := insertIdem(ctx, tx, spaceOpScope, spaceOpKey(space.SpaceID, req.OpID), digest, resDigest, resJSON, now); err != nil {
			return false, nil, err
		}
		result = &IssueEnrollmentTicketResult{
			TicketID: ticketID, TicketBody: body, State: "ISSUED", IssuedAt: now, ExpiresAt: expiresAt,
		}
		return false, nil, nil
	})
	if err != nil {
		return nil, err
	}
	return result, nil
}

func existingTicketState(t *ticketRow, now int64) string {
	if t.State == "ISSUED" && now > t.ExpiresAt {
		return "EXPIRED"
	}
	return t.State
}

func (s *Service) HandoffEnrollmentTicket(ctx context.Context, req HandoffEnrollmentTicketRequest) (*HandoffEnrollmentTicketResult, error) {
	const action = "handoff_enrollment_ticket"
	var result *HandoffEnrollmentTicketResult
	err := s.runOp(ctx, action, func(tx *sql.Tx) (bool, *domain.Error, error) {
		now := domain.NowMillis(s.clock)
		op := domain.SpaceOp{
			SpaceID: req.SpaceID, OpID: req.OpID, OpType: OpHandoffEnrollmentTicket,
			DeviceID: req.DeviceID, IssuedAt: req.IssuedAt, ExpiresAt: req.ExpiresAt,
			TargetID: req.TicketID, Payload: domain.EncodeHandoffEnrollmentTicketPayload(req.TicketID),
		}
		call := spaceOpCall{
			Action: action, SpaceID: req.SpaceID, OpID: req.OpID, DeviceID: req.DeviceID,
			IssuedAt: req.IssuedAt, ExpiresAt: req.ExpiresAt,
			TargetKind: "enrollment_ticket", TargetID: req.TicketID, Op: op, Signature: req.Signature,
		}
		space, _, digest, idem, derr, txerr := s.authorizeSpaceOp(ctx, tx, call, now)
		if txerr != nil {
			return false, nil, txerr
		}
		if derr != nil {
			return false, derr, nil
		}
		if idem != nil {
			var meta ticketTransitionMeta
			if err := decodeMeta(idem.ResultJSON, &meta); err != nil {
				return false, nil, err
			}
			result = &HandoffEnrollmentTicketResult{TicketID: meta.TicketID, State: meta.State}
			return false, nil, nil
		}
		deny := func(code string) (bool, *domain.Error, error) {
			return s.opDeny(ctx, tx, now, space, action, req.DeviceID, "enrollment_ticket", req.TicketID, req.OpID, code)
		}
		t, err := loadTicketByID(ctx, tx, req.TicketID)
		if err != nil {
			return false, nil, err
		}
		if t == nil || t.SpaceID != space.SpaceID {
			return deny(domain.CodeTicketRevoked)
		}
		state := existingTicketState(t, now)
		switch state {
		case "HANDED_OFF":
			// idempotent
		case "CONSUMED":
			if _, err := tx.ExecContext(ctx, `UPDATE enrollment_tickets SET state=?, handed_off_at=?, updated_at=? WHERE ticket_id=?`,
				"HANDED_OFF", now, now, t.TicketID); err != nil {
				return false, nil, err
			}
			state = "HANDED_OFF"
		case "ISSUED":
			return deny(domain.CodeInvalidState)
		case "EXPIRED":
			return deny(domain.CodeTicketExpired)
		case "REVOKED":
			return deny(domain.CodeTicketRevoked)
		default:
			return deny(domain.CodeTicketReused)
		}
		if err := s.okAudit(ctx, tx, auditRecord{
			At: now, SpaceID: space.SpaceID, ActorKind: "device", ActorID: req.DeviceID,
			Action: action, TargetKind: "enrollment_ticket", TargetID: t.TicketID,
			AuthVersion: space.AuthVersion, DirectorySeq: space.DirectorySeq, CorrelationID: req.OpID,
			Detail: detailJSON(map[string]any{"state": state}),
		}); err != nil {
			return false, nil, err
		}
		meta := ticketTransitionMeta{TicketID: t.TicketID, State: state}
		resJSON, resDigest, err := encodeMeta(meta)
		if err != nil {
			return false, nil, err
		}
		if err := insertIdem(ctx, tx, spaceOpScope, spaceOpKey(space.SpaceID, req.OpID), digest, resDigest, resJSON, now); err != nil {
			return false, nil, err
		}
		result = &HandoffEnrollmentTicketResult{TicketID: t.TicketID, State: state}
		return false, nil, nil
	})
	if err != nil {
		return nil, err
	}
	return result, nil
}

func (s *Service) RevokeEnrollmentTicket(ctx context.Context, req RevokeEnrollmentTicketRequest) (*RevokeEnrollmentTicketResult, error) {
	const action = "revoke_enrollment_ticket"
	var result *RevokeEnrollmentTicketResult
	err := s.runOp(ctx, action, func(tx *sql.Tx) (bool, *domain.Error, error) {
		now := domain.NowMillis(s.clock)
		op := domain.SpaceOp{
			SpaceID: req.SpaceID, OpID: req.OpID, OpType: OpRevokeEnrollmentTicket,
			DeviceID: req.DeviceID, IssuedAt: req.IssuedAt, ExpiresAt: req.ExpiresAt,
			TargetID: req.TicketID, Payload: domain.EncodeRevokeEnrollmentTicketPayload(req.TicketID),
		}
		call := spaceOpCall{
			Action: action, SpaceID: req.SpaceID, OpID: req.OpID, DeviceID: req.DeviceID,
			IssuedAt: req.IssuedAt, ExpiresAt: req.ExpiresAt,
			TargetKind: "enrollment_ticket", TargetID: req.TicketID, Op: op, Signature: req.Signature,
		}
		space, _, digest, idem, derr, txerr := s.authorizeSpaceOp(ctx, tx, call, now)
		if txerr != nil {
			return false, nil, txerr
		}
		if derr != nil {
			return false, derr, nil
		}
		if idem != nil {
			var meta ticketTransitionMeta
			if err := decodeMeta(idem.ResultJSON, &meta); err != nil {
				return false, nil, err
			}
			result = &RevokeEnrollmentTicketResult{TicketID: meta.TicketID, State: meta.State}
			return false, nil, nil
		}
		deny := func(code string) (bool, *domain.Error, error) {
			return s.opDeny(ctx, tx, now, space, action, req.DeviceID, "enrollment_ticket", req.TicketID, req.OpID, code)
		}
		t, err := loadTicketByID(ctx, tx, req.TicketID)
		if err != nil {
			return false, nil, err
		}
		if t == nil || t.SpaceID != space.SpaceID {
			return deny(domain.CodeTicketRevoked)
		}
		state := existingTicketState(t, now)
		if state == "ISSUED" {
			if _, err := tx.ExecContext(ctx, `UPDATE enrollment_tickets SET state=?, revoked_at=?, updated_at=? WHERE ticket_id=?`,
				"REVOKED", now, now, t.TicketID); err != nil {
				return false, nil, err
			}
			state = "REVOKED"
		}
		if err := s.okAudit(ctx, tx, auditRecord{
			At: now, SpaceID: space.SpaceID, ActorKind: "device", ActorID: req.DeviceID,
			Action: action, TargetKind: "enrollment_ticket", TargetID: t.TicketID,
			AuthVersion: space.AuthVersion, DirectorySeq: space.DirectorySeq, CorrelationID: req.OpID,
			Detail: detailJSON(map[string]any{"state": state}),
		}); err != nil {
			return false, nil, err
		}
		meta := ticketTransitionMeta{TicketID: t.TicketID, State: state}
		resJSON, resDigest, err := encodeMeta(meta)
		if err != nil {
			return false, nil, err
		}
		if err := insertIdem(ctx, tx, spaceOpScope, spaceOpKey(space.SpaceID, req.OpID), digest, resDigest, resJSON, now); err != nil {
			return false, nil, err
		}
		result = &RevokeEnrollmentTicketResult{TicketID: t.TicketID, State: state}
		return false, nil, nil
	})
	if err != nil {
		return nil, err
	}
	return result, nil
}

// validateTicketForRegistration performs binding, body, role and state checks.
// It returns the ticket with its effective state; binding failures never
// mutate the ticket. It does not write audit rows; callers use opDeny.
func (s *Service) validateTicketForRegistration(ctx context.Context, tx *sql.Tx, now int64, req RegisterNodeRequest, space *spaceRow, actor *deviceRow) (*ticketRow, *ticketBootstrapNode, string, error) {
	t, err := loadTicketByID(ctx, tx, req.TicketID)
	if err != nil {
		return nil, nil, "", err
	}
	if t == nil {
		return nil, nil, domain.CodeTicketRevoked, nil
	}
	if req.TicketBody == "" || !bytes.Equal(ticketBodyDigest(req.TicketBody), t.BodyDigest) {
		return nil, nil, domain.CodeTicketRevoked, nil
	}
	if req.TicketBootstrapID != "" && req.TicketBootstrapID != t.BootstrapID {
		return nil, nil, domain.CodeTicketDeviceMismatch, nil
	}
	if t.SpaceID != space.SpaceID || req.SpaceID != t.SpaceID {
		return nil, nil, domain.CodeTicketSpaceMismatch, nil
	}
	if req.TicketDeviceTag != t.DeviceTag {
		return nil, nil, domain.CodeTicketDeviceMismatch, nil
	}
	if req.TicketOperatorTag != t.OperatorTag {
		return nil, nil, domain.CodeTicketOperatorMismatch, nil
	}
	if req.TicketTargetRegion != t.TargetRegion {
		return nil, nil, domain.CodeTicketRegionMismatch, nil
	}
	if req.TicketPermissionCeiling != "" && req.TicketPermissionCeiling != t.PermissionCeiling {
		return nil, nil, domain.CodePermissionCeilingExceeded, nil
	}
	if req.TicketRequestedRole != "" && (roleRank(req.TicketRequestedRole) == 0 || roleRank(req.TicketRequestedRole) > roleRank(t.PermissionCeiling)) {
		return nil, nil, domain.CodePermissionCeilingExceeded, nil
	}
	if actor == nil || roleRank(actor.Role) < roleRank(string(domain.RoleCollaborator)) {
		return nil, nil, domain.CodeInsufficientRole, nil
	}
	if t.State == "ISSUED" && now > t.ExpiresAt {
		if _, err := tx.ExecContext(ctx, `UPDATE enrollment_tickets SET state=?, updated_at=? WHERE ticket_id=?`,
			"EXPIRED", now, t.TicketID); err != nil {
			return nil, nil, "", err
		}
		t.State = "EXPIRED"
	}
	if now > t.ExpiresAt && (t.State == "ISSUED" || t.State == "CONSUMED") {
		return nil, nil, domain.CodeTicketExpired, nil
	}
	switch t.State {
	case "ISSUED":
		return t, nil, "", nil
	case "CONSUMED":
		b, err := loadBootstrapNode(ctx, tx, t.BootstrapID)
		if err != nil {
			return nil, nil, "", err
		}
		return t, b, "", nil
	case "HANDED_OFF":
		return t, nil, domain.CodeTicketReused, nil
	case "EXPIRED":
		return t, nil, domain.CodeTicketExpired, nil
	case "REVOKED":
		return t, nil, domain.CodeTicketRevoked, nil
	default:
		return t, nil, domain.CodeTicketReused, nil
	}
}

func roleRank(role string) int {
	switch role {
	case string(domain.RoleOwner):
		return 3
	case string(domain.RoleCollaborator):
		return 2
	case string(domain.RoleViewer):
		return 1
	default:
		return 0
	}
}
