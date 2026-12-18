package control

import (
	"context"
	"crypto/ed25519"
	"database/sql"
	"encoding/json"

	"github.com/lemonade-app/lemonade/internal/domain"
)

type ticketReadActor struct {
	signerKind string
	signerID   string
	nodeID     string
	scope      domain.NodeScope
	scopeAll   bool
}

func (a ticketReadActor) visible(t *domain.TicketTargetShape) bool {
	if t == nil {
		return false
	}
	if a.signerKind == domain.SignerKindNode {
		if len(t.AllowedNodes) == 0 {
			return true
		}
		return nodeAllowed(t, a.nodeID)
	}
	if a.scopeAll {
		return true
	}
	if len(t.AllowedNodes) == 0 {
		return false
	}
	for _, nodeID := range t.AllowedNodes {
		if domain.ScopeAllows(a.scope, nodeID) {
			return true
		}
	}
	return false
}

// ReadTicket is the signed read path for ticket/attempt/evidence/review/delivery
// views and the Space-scoped ticket list. It returns user-facing summaries only;
// raw artifacts and secrets stay on the node and never enter this response.
// Authorization checks signature, Space, role, node scope, revocation version,
// credential expiry and snapshot validity before any row is returned.
func (s *Service) ReadTicket(ctx context.Context, req TicketReadRequest) ([]byte, error) {
	rr := req.Request
	if rr.TargetService != domain.TargetServiceControl {
		return nil, domain.Err(domain.CodeInvalidReadRequest)
	}
	switch rr.RequestKind {
	case domain.ReadRequestKindTicket, domain.ReadRequestKindTicketList, domain.ReadRequestKindAttempt,
		domain.ReadRequestKindEvidence, domain.ReadRequestKindReview, domain.ReadRequestKindDelivery:
	default:
		return nil, domain.Err(domain.CodeUnsupportedCapability)
	}
	now := domain.NowMillis(s.clock)
	if derr := validWindow(now, rr.IssuedAt, rr.ExpiresAt); derr != nil {
		_ = s.recordTicketReadDenial(ctx, rr, derr.Code)
		return nil, derr
	}
	var out []byte
	err := s.db.WithReadTx(ctx, func(tx *sql.Tx) error {
		space, err := loadSpace(ctx, tx)
		if err != nil || space == nil {
			return domain.Err(domain.CodeSpaceNotInitialized)
		}
		if rr.SpaceID != space.SpaceID {
			return domain.Err(domain.CodeSpaceMismatch)
		}
		latest, err := loadLatestSnapshot(ctx, tx)
		if err != nil {
			return err
		}
		if latest == nil {
			return domain.Err(domain.CodeAuthorizationUnavailable)
		}
		if now > latest.ValidUntil || now < latest.IssuedAt {
			return domain.Err(domain.CodeCredentialExpired)
		}
		actor := ticketReadActor{signerKind: rr.SignerKind, signerID: rr.SignerID}
		var pub []byte
		switch rr.SignerKind {
		case domain.SignerKindDevice:
			dev, err := loadDeviceByID(ctx, tx, rr.SignerID)
			if err != nil {
				return err
			}
			if dev == nil {
				return domain.Err(domain.CodeMembershipNotActive)
			}
			pub = dev.Ed25519Public
			if err := domain.VerifyReadRequest(ed25519.PublicKey(pub), rr); err != nil {
				return domain.Err(domain.CodeInvalidSignature)
			}
			if dev.Status == domain.StatusRevoked ||
				(dev.RevokedAtVersion > 0 && latest.AuthVersion >= dev.RevokedAtVersion) {
				return domain.Err(domain.CodeMembershipRevoked)
			}
			if dev.Status != domain.StatusActive {
				return domain.Err(domain.CodeMembershipNotActive)
			}
			if !domain.ValidRole(dev.Role) {
				return domain.Err(domain.CodeRoleDenied)
			}
			actor.scope = domain.NormalizeScope(dev.NodeScope)
			actor.scopeAll = actor.scope.All
		case domain.SignerKindNode:
			pub, err = loadNodePublic(ctx, tx, rr.SignerID)
			if err != nil {
				return err
			}
			if pub == nil {
				return domain.Err(domain.CodeNodeRevoked)
			}
			if err := domain.VerifyReadRequest(ed25519.PublicKey(pub), rr); err != nil {
				return domain.Err(domain.CodeInvalidSignature)
			}
			node, err := loadNodeByID(ctx, tx, rr.SignerID)
			if err != nil {
				return err
			}
			if node == nil || node.Status != domain.StatusActive {
				return domain.Err(domain.CodeNodeRevoked)
			}
			actor.nodeID = node.NodeID
		default:
			return domain.Err(domain.CodeInvalidReadRequest)
		}
		out, err = s.buildTicketView(ctx, tx, rr, space.SpaceID, actor)
		return err
	})
	if err != nil {
		if de, ok := domain.AsError(err); ok && de.Code != domain.CodeInternal {
			_ = s.recordTicketReadDenial(ctx, rr, de.Code)
		}
		return nil, err
	}
	return out, nil
}

func (s *Service) recordTicketReadDenial(ctx context.Context, rr domain.ReadRequest, code string) error {
	return s.runOp(ctx, "read_ticket", func(tx *sql.Tx) (bool, *domain.Error, error) {
		now := domain.NowMillis(s.clock)
		space, err := loadSpace(ctx, tx)
		if err != nil {
			return false, nil, err
		}
		spaceID := rr.SpaceID
		var av, ds uint64
		if space != nil {
			spaceID = space.SpaceID
			av = space.AuthVersion
			ds = space.DirectorySeq
		}
		rec := auditRecord{
			At: now, SpaceID: spaceID, ActorKind: readActorKind(rr), ActorID: rr.SignerID,
			Action: "read_ticket", TargetKind: "ticket", TargetID: rr.TargetID,
			AuthVersion: av, DirectorySeq: ds, CorrelationID: rr.RequestID,
		}
		_, derr, aerr := s.failAudit(ctx, tx, rec, code)
		return false, derr, aerr
	})
}

func (s *Service) ticketForTarget(ctx context.Context, tx *sql.Tx, kind, targetID string) (*domain.TicketTargetShape, error) {
	ticketID := targetID
	switch kind {
	case domain.ReadRequestKindTicket, domain.ReadRequestKindDelivery:
	case domain.ReadRequestKindAttempt:
		a, err := loadAttemptTX(ctx, tx, targetID)
		if err != nil {
			return nil, err
		}
		if a == nil {
			return nil, domain.Err(domain.CodeTicketNotFound)
		}
		ticketID = a.TicketID
	case domain.ReadRequestKindEvidence:
		b, err := loadBundleTX(ctx, tx, targetID)
		if err != nil {
			return nil, err
		}
		if b == nil {
			return nil, domain.Err(domain.CodeEvidenceIncomplete)
		}
		ticketID = b.TicketID
	case domain.ReadRequestKindReview:
		d, err := loadDecisionTX(ctx, tx, targetID)
		if err != nil {
			return nil, err
		}
		if d == nil {
			return nil, domain.Err(domain.CodeTicketNotFound)
		}
		ticketID = d.TicketID
	default:
		return nil, domain.Err(domain.CodeUnsupportedCapability)
	}
	t, err := loadTicketTX(ctx, tx, ticketID)
	if err != nil {
		return nil, err
	}
	if t == nil {
		return nil, domain.Err(domain.CodeTicketNotFound)
	}
	return t, nil
}

func (s *Service) buildTicketView(ctx context.Context, tx *sql.Tx, rr domain.ReadRequest, spaceID string, actor ticketReadActor) ([]byte, error) {
	targetID := rr.TargetID
	switch rr.RequestKind {
	case domain.ReadRequestKindTicketList:
		if targetID != "" && targetID != spaceID {
			return nil, domain.Err(domain.CodeSpaceMismatch)
		}
		rows, err := tx.QueryContext(ctx, `SELECT body_json FROM delivery_tickets WHERE space_id=? ORDER BY created_at, ticket_id`, spaceID)
		if err != nil {
			return nil, err
		}
		defer rows.Close()
		entries := make([]map[string]any, 0)
		for rows.Next() {
			var body string
			if err := rows.Scan(&body); err != nil {
				return nil, err
			}
			var t domain.TicketTargetShape
			if err := json.Unmarshal([]byte(body), &t); err != nil {
				return nil, domain.Err(domain.CodeInternal)
			}
			if !actor.visible(&t) {
				continue
			}
			attemptRows, err := tx.QueryContext(ctx, `SELECT attempt_id FROM delivery_attempts WHERE ticket_id=? ORDER BY created_at, attempt_id`, t.TicketID)
			if err != nil {
				return nil, err
			}
			attemptIDs := make([]string, 0)
			for attemptRows.Next() {
				var id string
				if err := attemptRows.Scan(&id); err != nil {
					attemptRows.Close()
					return nil, err
				}
				attemptIDs = append(attemptIDs, id)
			}
			if err := attemptRows.Err(); err != nil {
				attemptRows.Close()
				return nil, err
			}
			attemptRows.Close()
			entries = append(entries, map[string]any{"ticket_id": t.TicketID, "attempt_ids": attemptIDs})
		}
		if err := rows.Err(); err != nil {
			return nil, err
		}
		return json.Marshal(map[string]any{"tickets": entries})
	case domain.ReadRequestKindTicket:
		t, err := s.ticketForTarget(ctx, tx, rr.RequestKind, targetID)
		if err != nil {
			return nil, err
		}
		if !actor.visible(t) {
			return nil, domain.Err(domain.CodeNodeOutOfScope)
		}
		return json.Marshal(t)
	case domain.ReadRequestKindAttempt:
		a, err := loadAttemptTX(ctx, tx, targetID)
		if err != nil {
			return nil, err
		}
		if a == nil {
			return nil, domain.Err(domain.CodeTicketNotFound)
		}
		t, err := loadTicketTX(ctx, tx, a.TicketID)
		if err != nil {
			return nil, err
		}
		if t == nil {
			return nil, domain.Err(domain.CodeTicketNotFound)
		}
		if !actor.visible(t) {
			return nil, domain.Err(domain.CodeNodeOutOfScope)
		}
		return json.Marshal(a)
	case domain.ReadRequestKindEvidence:
		b, err := loadBundleTX(ctx, tx, targetID)
		if err != nil {
			return nil, err
		}
		if b == nil {
			return nil, domain.Err(domain.CodeEvidenceIncomplete)
		}
		t, err := loadTicketTX(ctx, tx, b.TicketID)
		if err != nil {
			return nil, err
		}
		if t == nil {
			return nil, domain.Err(domain.CodeTicketNotFound)
		}
		if !actor.visible(t) {
			return nil, domain.Err(domain.CodeNodeOutOfScope)
		}
		return json.Marshal(b)
	case domain.ReadRequestKindReview:
		d, err := loadDecisionTX(ctx, tx, targetID)
		if err != nil {
			return nil, err
		}
		if d == nil {
			return nil, domain.Err(domain.CodeTicketNotFound)
		}
		t, err := loadTicketTX(ctx, tx, d.TicketID)
		if err != nil {
			return nil, err
		}
		if t == nil {
			return nil, domain.Err(domain.CodeTicketNotFound)
		}
		if !actor.visible(t) {
			return nil, domain.Err(domain.CodeNodeOutOfScope)
		}
		return json.Marshal(d)
	case domain.ReadRequestKindDelivery:
		t, err := s.ticketForTarget(ctx, tx, rr.RequestKind, targetID)
		if err != nil {
			return nil, err
		}
		if !actor.visible(t) {
			return nil, domain.Err(domain.CodeNodeOutOfScope)
		}
		return json.Marshal(t.Delivery)
	default:
		return nil, domain.Err(domain.CodeUnsupportedCapability)
	}
}

func loadNodePublic(ctx context.Context, q queryer, nodeID string) ([]byte, error) {
	var pub []byte
	err := q.QueryRowContext(ctx, `SELECT ed25519_public FROM nodes WHERE node_id=?`, nodeID).Scan(&pub)
	if err == sql.ErrNoRows {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	return pub, nil
}
