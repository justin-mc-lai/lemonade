package control

import (
	"context"
	"crypto/ed25519"
	"database/sql"
	"encoding/json"

	"github.com/lemonade-app/lemonade/internal/domain"
)

// ReadTicket is the signed read path for ticket/attempt/evidence/review/delivery
// views. It returns user-facing summaries only; raw artifacts and secrets stay
// on the node and never enter this response.
func (s *Service) ReadTicket(ctx context.Context, req TicketReadRequest) ([]byte, error) {
	rr := req.Request
	if rr.TargetService != domain.TargetServiceControl {
		return nil, domain.Err(domain.CodeInvalidReadRequest)
	}
	switch rr.RequestKind {
	case domain.ReadRequestKindTicket, domain.ReadRequestKindAttempt, domain.ReadRequestKindEvidence,
		domain.ReadRequestKindReview, domain.ReadRequestKindDelivery:
	default:
		return nil, domain.Err(domain.CodeUnsupportedCapability)
	}
	now := domain.NowMillis(s.clock)
	if derr := validWindow(now, rr.IssuedAt, rr.ExpiresAt); derr != nil {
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
		var pub []byte
		switch rr.SignerKind {
		case domain.SignerKindDevice:
			dev, err := loadDeviceByID(ctx, tx, rr.SignerID)
			if err != nil {
				return err
			}
			if dev == nil || dev.Status != domain.StatusActive {
				return domain.Err(domain.CodeMembershipNotActive)
			}
			pub = dev.Ed25519Public
		case domain.SignerKindNode:
			var err error
			pub, err = loadNodePublic(ctx, tx, rr.SignerID)
			if err != nil {
				return err
			}
			if pub == nil {
				return domain.Err(domain.CodeNodeRevoked)
			}
		default:
			return domain.Err(domain.CodeInvalidReadRequest)
		}
		if err := domain.VerifyReadRequest(ed25519.PublicKey(pub), rr); err != nil {
			return domain.Err(domain.CodeInvalidSignature)
		}
		out, err = s.buildTicketView(ctx, tx, rr)
		return err
	})
	if err != nil {
		return nil, err
	}
	return out, nil
}

func (s *Service) buildTicketView(ctx context.Context, tx *sql.Tx, rr domain.ReadRequest) ([]byte, error) {
	ticketID := rr.TargetID
	switch rr.RequestKind {
	case domain.ReadRequestKindTicket:
		t, err := loadTicketTX(ctx, tx, ticketID)
		if err != nil {
			return nil, err
		}
		if t == nil {
			return nil, domain.Err(domain.CodeTicketNotFound)
		}
		return json.Marshal(t)
	case domain.ReadRequestKindAttempt:
		a, err := loadAttemptTX(ctx, tx, ticketID)
		if err != nil {
			return nil, err
		}
		if a == nil {
			return nil, domain.Err(domain.CodeTicketNotFound)
		}
		return json.Marshal(a)
	case domain.ReadRequestKindEvidence:
		b, err := loadBundleTX(ctx, tx, ticketID)
		if err != nil {
			return nil, err
		}
		if b == nil {
			return nil, domain.Err(domain.CodeEvidenceIncomplete)
		}
		return json.Marshal(b)
	case domain.ReadRequestKindReview:
		d, err := loadDecisionTX(ctx, tx, ticketID)
		if err != nil {
			return nil, err
		}
		if d == nil {
			return nil, domain.Err(domain.CodeTicketNotFound)
		}
		return json.Marshal(d)
	case domain.ReadRequestKindDelivery:
		t, err := loadTicketTX(ctx, tx, ticketID)
		if err != nil {
			return nil, err
		}
		if t == nil {
			return nil, domain.Err(domain.CodeTicketNotFound)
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
