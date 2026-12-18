package control

import (
	"context"
	"database/sql"
	"encoding/json"

	"github.com/lemonade-app/lemonade/internal/domain"
)

// SubmitTicketCommand is the single control-plane write entry for all ticket
// commands. It verifies the signed envelope, applies the command under the
// single SQLite writer, writes audit rows atomically with state, and replays
// identical command_id requests from idempotency_ops.
func (s *Service) SubmitTicketCommand(ctx context.Context, req TicketCommandRequest) (*TicketResult, error) {
	env := req.Envelope
	if !domain.IsTicketCommandType(env.Type) {
		return nil, domain.Err(domain.CodeUnsupportedCapability)
	}
	if s.ticketOffline() {
		return nil, domain.Err(domain.CodeOfflineWritePaused)
	}
	payload, err := domain.DecodeTicketCommandPayload(env.Payload)
	if err != nil {
		return nil, err
	}

	var result *TicketResult
	runErr := s.runOp(ctx, env.Type, func(tx *sql.Tx) (bool, *domain.Error, error) {
		now := domain.NowMillis(s.clock)
		space, actor, digest, idem, derr, aerr := s.authorizeTicketCommand(ctx, tx, env, now)
		if aerr != nil {
			return false, nil, aerr
		}
		if derr != nil {
			return false, derr, nil
		}
		if idem != nil {
			cached := decodeTicketResult(idem.ResultJSON)
			if cached == nil {
				return false, domain.Err(domain.CodeInternal), nil
			}
			cached.Replayed = true
			result = cached
			return false, nil, nil
		}

		rec := s.ticketAudit(space, actor, env, payload)
		state, de, err := s.dispatchTicketCommand(ctx, tx, now, env, payload, rec)
		if err != nil {
			return false, nil, err
		}
		if de != nil {
			return false, de, nil
		}
		resJSON, resDigest, err := encodeMeta(state)
		if err != nil {
			return false, nil, err
		}
		if err := insertIdemForTicket(ctx, tx, env.CommandID, digest, resDigest, resJSON, now); err != nil {
			return false, nil, err
		}
		result = &state
		return true, nil, nil
	})
	if runErr != nil {
		return nil, runErr
	}
	return result, nil
}

func (s *Service) ticketAudit(space *spaceRow, actor *deviceRow, env domain.CommandEnvelope, p domain.TicketCommandPayload) auditRecord {
	targetID := p.TicketID
	if targetID == "" {
		targetID = env.CommandID
	}
	actorKind := env.Actor.Kind
	if actorKind == "" {
		actorKind = domain.SignerKindDevice
	}
	return auditRecord{
		At: domain.NowMillis(s.clock), SpaceID: space.SpaceID, ActorKind: actorKind, ActorID: actor.DeviceID,
		Action: env.Type, TargetKind: "ticket", TargetID: targetID,
		AuthVersion: space.AuthVersion, DirectorySeq: space.DirectorySeq, CorrelationID: env.CommandID,
	}
}

func (s *Service) dispatchTicketCommand(ctx context.Context, tx *sql.Tx, now int64, env domain.CommandEnvelope, p domain.TicketCommandPayload, audit auditRecord) (TicketResult, *domain.Error, error) {
	switch env.Type {
	case domain.CommandTypeTicketCreate:
		return s.ticketCreate(ctx, tx, now, env, p, audit)
	case domain.CommandTypeTicketUpdateScope:
		return s.ticketUpdateScope(ctx, tx, now, env, p, audit)
	case domain.CommandTypeTicketClose:
		return s.ticketTerminal(ctx, tx, now, p, audit, domain.TicketClosed)
	case domain.CommandTypeTicketCancel:
		return s.ticketTerminal(ctx, tx, now, p, audit, domain.TicketCancelled)
	case domain.CommandTypeAttemptCreate:
		return s.attemptCreate(ctx, tx, now, env, p, audit)
	case domain.CommandTypeAttemptCancel:
		return s.attemptCancel(ctx, tx, now, p, audit)
	case domain.CommandTypeAttemptTransition:
		return s.attemptTransition(ctx, tx, now, p, audit)
	case domain.CommandTypeDeliverySubmit:
		return s.deliverySubmit(ctx, tx, now, env, p, audit)
	case domain.CommandTypeReviewDecide:
		return s.reviewDecide(ctx, tx, now, env, p, audit)
	case domain.CommandTypeEvidenceIngest:
		return s.evidenceIngest(ctx, tx, now, env, p, audit)
	default:
		return TicketResult{}, domain.Err(domain.CodeUnsupportedCapability), nil
	}
}

// ---- row loaders and writers ----

func loadTicketTX(ctx context.Context, q queryer, ticketID string) (*domain.TicketTargetShape, error) {
	var body string
	err := q.QueryRowContext(ctx, `SELECT body_json FROM delivery_tickets WHERE ticket_id=?`, ticketID).Scan(&body)
	if err == sql.ErrNoRows {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	var t domain.TicketTargetShape
	if err := json.Unmarshal([]byte(body), &t); err != nil {
		return nil, err
	}
	return &t, nil
}

func saveTicketTX(ctx context.Context, q queryer, t *domain.TicketTargetShape, now int64) error {
	body, err := json.Marshal(t)
	if err != nil {
		return err
	}
	_, err = q.ExecContext(ctx, `UPDATE delivery_tickets SET state=?, version=?, body_json=?, body_digest=?, updated_at=? WHERE ticket_id=?`,
		t.State, t.Version, string(body), domain.SHA256(body), now, t.TicketID)
	return err
}

func loadAttemptTX(ctx context.Context, q queryer, attemptID string) (*domain.AttemptShape, error) {
	var body string
	err := q.QueryRowContext(ctx, `SELECT body_json FROM delivery_attempts WHERE attempt_id=?`, attemptID).Scan(&body)
	if err == sql.ErrNoRows {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	var a domain.AttemptShape
	if err := json.Unmarshal([]byte(body), &a); err != nil {
		return nil, err
	}
	return &a, nil
}

func saveAttemptTX(ctx context.Context, q queryer, a *domain.AttemptShape, now int64) error {
	body, err := json.Marshal(a)
	if err != nil {
		return err
	}
	_, err = q.ExecContext(ctx, `UPDATE delivery_attempts SET state=?, body_json=?, updated_at=? WHERE attempt_id=?`,
		a.State, string(body), now, a.AttemptID)
	return err
}

func loadBundleTX(ctx context.Context, q queryer, bundleID string) (*domain.EvidenceBundleShape, error) {
	var body string
	err := q.QueryRowContext(ctx, `SELECT body_json FROM delivery_bundles WHERE bundle_id=?`, bundleID).Scan(&body)
	if err == sql.ErrNoRows {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	var b domain.EvidenceBundleShape
	if err := json.Unmarshal([]byte(body), &b); err != nil {
		return nil, err
	}
	return &b, nil
}

func saveBundleTX(ctx context.Context, q queryer, b *domain.EvidenceBundleShape, now int64) error {
	body, err := json.Marshal(b)
	if err != nil {
		return err
	}
	_, err = q.ExecContext(ctx, `UPDATE delivery_bundles SET state=?, body_json=?, body_digest=?, updated_at=? WHERE bundle_id=?`,
		b.State, string(body), domain.SHA256(body), now, b.BundleID)
	return err
}

func loadDecisionTX(ctx context.Context, q queryer, decisionID string) (*domain.ReviewDecisionShape, error) {
	var body string
	err := q.QueryRowContext(ctx, `SELECT body_json FROM delivery_decisions WHERE decision_id=?`, decisionID).Scan(&body)
	if err == sql.ErrNoRows {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	var d domain.ReviewDecisionShape
	if err := json.Unmarshal([]byte(body), &d); err != nil {
		return nil, err
	}
	return &d, nil
}

func saveDecisionTX(ctx context.Context, q queryer, d *domain.ReviewDecisionShape) error {
	body, err := json.Marshal(d)
	if err != nil {
		return err
	}
	_, err = q.ExecContext(ctx, `UPDATE delivery_decisions SET state=?, body_json=? WHERE decision_id=?`, d.State, string(body), d.DecisionID)
	return err
}

func loadActiveReviewTX(ctx context.Context, q queryer, ticketID string) (*domain.ReviewDecisionShape, error) {
	var body string
	err := q.QueryRowContext(ctx, `SELECT body_json FROM delivery_decisions WHERE ticket_id=? AND state IN (?,?,?)
		ORDER BY rowid DESC LIMIT 1`, ticketID, domain.DecisionPending, domain.DecisionAccepted,
		domain.DecisionRejected).Scan(&body)
	if err == sql.ErrNoRows {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	var d domain.ReviewDecisionShape
	if err := json.Unmarshal([]byte(body), &d); err != nil {
		return nil, err
	}
	return &d, nil
}

func appendCase(t *domain.TicketTargetShape, actor, kind, text, evidenceRef string, now int64) {
	t.CaseRecords = append(t.CaseRecords, domain.CaseRecord{
		CaseID: domain.NewCaseID(), Actor: actor, Kind: kind, Text: text,
		EvidenceRef: evidenceRef, OccurredAt: now,
	})
}
