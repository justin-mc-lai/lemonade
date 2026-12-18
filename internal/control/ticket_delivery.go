package control

import (
	"context"
	"database/sql"
	"encoding/json"

	"github.com/lemonade-app/lemonade/internal/domain"
	"github.com/lemonade-app/lemonade/internal/evidence"
)

func (s *Service) deliverySubmit(ctx context.Context, tx *sql.Tx, now int64, env domain.CommandEnvelope, p domain.TicketCommandPayload, audit auditRecord) (TicketResult, *domain.Error, error) {
	t, err := loadTicketTX(ctx, tx, p.TicketID)
	if err != nil {
		return TicketResult{}, nil, err
	}
	if t == nil {
		return TicketResult{}, domain.Err(domain.CodeTicketNotFound), nil
	}
	bundle, err := loadBundleTX(ctx, tx, p.BundleID)
	if err != nil {
		return TicketResult{}, nil, err
	}
	if bundle == nil {
		return TicketResult{}, domain.Err(domain.CodeEvidenceIncomplete), nil
	}
	if bundle.TicketID != t.TicketID || bundle.State != domain.BundleReady {
		return TicketResult{}, domain.Err(domain.CodeEvidenceIncomplete), nil
	}
	if bundle.Integrity.BundleDigest == "" || len(bundle.Integrity.ArtifactDigests) == 0 {
		return TicketResult{}, domain.Err(domain.CodeEvidenceIncomplete), nil
	}
	if !bundleDigestMatches(bundle) {
		return TicketResult{}, domain.Err(domain.CodeEvidenceDigestMismatch), nil
	}
	if !bundleIntegrityValid(bundle) {
		if bundle.State != domain.BundleStale {
			bundle.State = domain.BundleStale
			if err := saveBundleTX(ctx, tx, bundle, now); err != nil {
				return TicketResult{}, nil, err
			}
		}
		return TicketResult{}, domain.Err(domain.CodeEvidenceDigestMismatch), nil
	}
	if !bundleHasFailures(bundle) {
		// A bundle with no real test evidence is incomplete.
		if len(bundle.TestEvidence) == 0 {
			return TicketResult{}, domain.Err(domain.CodeEvidenceIncomplete), nil
		}
	}

	switch t.State {
	case domain.TicketInProgress, domain.TicketBlocked:
		// acceptable to enter review
	case domain.TicketReview:
		// Idempotent resubmission of the same bundle is handled by command_id
		// above. A different bundle while in review is stale until returned.
		if t.Delivery.BundleRef != "" && t.Delivery.BundleRef != p.BundleID {
			return TicketResult{}, domain.Err(domain.CodeBundleStale), nil
		}
		if t.Delivery.BundleRef == p.BundleID {
			return TicketResult{TicketID: t.TicketID, BundleID: p.BundleID, State: t.State}, nil, nil
		}
	default:
		return TicketResult{}, domain.Err(domain.CodeIllegalTransition), nil
	}

	// Supersede any previous accepted/rejected decision when evidence changes.
	prev, err := loadActiveReviewTX(ctx, tx, t.TicketID)
	if err != nil {
		return TicketResult{}, nil, err
	}
	if prev != nil && prev.BundleID != p.BundleID && domain.CanDecisionTransition(prev.State, domain.DecisionSuperseded) {
		prev.State = domain.DecisionSuperseded
		if err := saveDecisionTX(ctx, tx, prev); err != nil {
			return TicketResult{}, nil, err
		}
	}
	if t.Delivery.BundleRef != "" && t.Delivery.BundleRef != p.BundleID {
		old, err := loadBundleTX(ctx, tx, t.Delivery.BundleRef)
		if err != nil {
			return TicketResult{}, nil, err
		}
		if old != nil && old.State == domain.BundleReady {
			old.State = domain.BundleStale
			if err := saveBundleTX(ctx, tx, old, now); err != nil {
				return TicketResult{}, nil, err
			}
		}
	}

	t.State = domain.TicketReview
	t.Version++
	t.UpdatedAt = now
	t.Delivery = domain.DeliveryRecord{
		DeliveryID: domain.NewID("dlv"), CandidateAttemptID: bundle.AttemptID,
		BundleRef: p.BundleID, State: "candidate",
	}
	for _, ref := range t.EvidenceRefs {
		if ref == p.BundleID {
			goto evidencePresent
		}
	}
	t.EvidenceRefs = append(t.EvidenceRefs, p.BundleID)
evidencePresent:
	if err := saveTicketTX(ctx, tx, t, now); err != nil {
		return TicketResult{}, nil, err
	}
	if err := s.okAudit(ctx, tx, withTarget(audit, t.TicketID)); err != nil {
		return TicketResult{}, nil, err
	}
	return TicketResult{TicketID: t.TicketID, BundleID: p.BundleID, State: t.State}, nil, nil
}

func (s *Service) reviewDecide(ctx context.Context, tx *sql.Tx, now int64, env domain.CommandEnvelope, p domain.TicketCommandPayload, audit auditRecord) (TicketResult, *domain.Error, error) {
	t, err := loadTicketTX(ctx, tx, p.TicketID)
	if err != nil {
		return TicketResult{}, nil, err
	}
	if t == nil {
		return TicketResult{}, domain.Err(domain.CodeTicketNotFound), nil
	}
	if t.State != domain.TicketReview {
		return TicketResult{}, domain.Err(domain.CodeIllegalTransition), nil
	}
	bundle, err := loadBundleTX(ctx, tx, p.BundleID)
	if err != nil {
		return TicketResult{}, nil, err
	}
	if bundle == nil || bundle.State != domain.BundleReady || t.Delivery.BundleRef != p.BundleID {
		return TicketResult{}, domain.Err(domain.CodeBundleStale), nil
	}
	if p.EvidenceAckDigest != bundle.Integrity.BundleDigest {
		return TicketResult{}, domain.Err(domain.CodeEvidenceDigestMismatch), nil
	}
	if p.Decision != domain.DecisionAccept && p.Decision != domain.DecisionReject && p.Decision != domain.DecisionRequestChanges {
		return TicketResult{}, domain.Err(domain.CodeInvalidPayload), nil
	}
	if !bundleIntegrityValid(bundle) {
		return TicketResult{}, domain.Err(domain.CodeEvidenceDigestMismatch), nil
	}

	policyApplicable := false
	policyID := ""
	if p.DeciderKind == domain.DeciderKindPolicy {
		pol, err := loadPolicyTX(ctx, tx, p.PolicyID)
		if err != nil {
			return TicketResult{}, nil, err
		}
		if pol == nil {
			return TicketResult{}, domain.Err(domain.CodePolicyNotApplicable), nil
		}
		policyApplicable = domain.PolicyApplicable(*pol, *t, *bundle, now)
		policyID = p.PolicyID
		if !policyApplicable {
			return TicketResult{}, domain.Err(domain.CodePolicyNotApplicable), nil
		}
	}
	if p.DeciderKind != domain.DeciderKindHuman && p.DeciderKind != domain.DeciderKindPolicy {
		return TicketResult{}, domain.Err(domain.CodePolicyNotApplicable), nil
	}
	if p.Decision == domain.DecisionAccept && !domain.DeliveryAuthorized(p.Decision, p.DeciderKind, policyApplicable) {
		return TicketResult{}, domain.Err(domain.CodeReviewRequired), nil
	}

	decisionState := domain.DecisionPending
	switch p.Decision {
	case domain.DecisionAccept:
		decisionState = domain.DecisionAccepted
	case domain.DecisionReject:
		decisionState = domain.DecisionRejected
	case domain.DecisionRequestChanges:
		decisionState = domain.DecisionChangesRequested
	}
	// A second decision on the same bundle supersedes the first.
	prev, err := loadActiveReviewTX(ctx, tx, t.TicketID)
	if err != nil {
		return TicketResult{}, nil, err
	}
	if prev != nil && domain.CanDecisionTransition(prev.State, domain.DecisionSuperseded) {
		prev.State = domain.DecisionSuperseded
		if err := saveDecisionTX(ctx, tx, prev); err != nil {
			return TicketResult{}, nil, err
		}
	}

	d := &domain.ReviewDecisionShape{
		DecisionID: domain.NewDecisionID(), TicketID: t.TicketID, BundleID: p.BundleID,
		Decision: p.Decision, DeciderKind: p.DeciderKind, DeciderID: p.DeciderID,
		PolicyID: policyID, Reason: p.Reason, EvidenceAckDigest: p.EvidenceAckDigest,
		State: decisionState, CreatedAt: now,
	}
	body, err := jsonMarshal(d)
	if err != nil {
		return TicketResult{}, nil, err
	}
	if _, err := tx.ExecContext(ctx, `INSERT INTO delivery_decisions(decision_id, ticket_id, bundle_id, state, body_json, created_at)
		VALUES(?,?,?,?,?,?)`, d.DecisionID, t.TicketID, p.BundleID, d.State, body, now); err != nil {
		return TicketResult{}, nil, err
	}

	detail := map[string]any{
		"bundle_digest": bundle.Integrity.BundleDigest, "decider_kind": p.DeciderKind,
		"policy_id": policyID, "decision": p.Decision,
	}
	audit.Detail = detailJSON(detail)
	if p.Decision == domain.DecisionAccept && domain.DeliveryAuthorized(p.Decision, p.DeciderKind, policyApplicable) {
		t.State = domain.TicketDelivered
		t.Delivery.State = "accepted"
		t.Delivery.AcceptedAt = now
		t.Delivery.AcceptedBy = p.DeciderID
		t.Delivery.DecisionRef = d.DecisionID
		appendCase(t, p.DeciderID, domain.CaseKindDelivery, "目标已验收交付", p.BundleID, now)
	} else {
		if p.Decision == domain.DecisionAccept {
			return TicketResult{}, domain.Err(domain.CodeReviewRequired), nil
		}
		t.State = domain.TicketInProgress
		if p.Decision == domain.DecisionReject && hasBlockingFailure(bundle) {
			t.State = domain.TicketBlocked
		}
		t.Delivery.State = "rejected"
		t.Delivery.DecisionRef = d.DecisionID
		appendCase(t, p.DeciderID, domain.CaseKindDecision, firstNonEmpty(p.Reason, "评审退回"), p.BundleID, now)
	}
	t.Version++
	t.UpdatedAt = now
	if err := saveTicketTX(ctx, tx, t, now); err != nil {
		return TicketResult{}, nil, err
	}
	if err := s.okAudit(ctx, tx, withTarget(audit, t.TicketID)); err != nil {
		return TicketResult{}, nil, err
	}
	return TicketResult{TicketID: t.TicketID, BundleID: p.BundleID, DecisionID: d.DecisionID, State: t.State}, nil, nil
}

func loadPolicyTX(ctx context.Context, q queryer, policyID string) (*domain.DeliveryPolicy, error) {
	var body string
	err := q.QueryRowContext(ctx, `SELECT body_json FROM delivery_policies WHERE policy_id=?`, policyID).Scan(&body)
	if err == sql.ErrNoRows {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	var p domain.DeliveryPolicy
	if err := jsonUnmarshal([]byte(body), &p); err != nil {
		return nil, err
	}
	return &p, nil
}

// UpsertDeliveryPolicy is an admin/configuration API. It is not a user command
// and is called only by trusted control setup code in this change.
func (s *Service) UpsertDeliveryPolicy(ctx context.Context, p domain.DeliveryPolicy) error {
	now := domain.NowMillis(s.clock)
	if p.PolicyID == "" {
		p.PolicyID = domain.NewPolicyID()
	}
	body, err := jsonMarshal(&p)
	if err != nil {
		return err
	}
	return s.db.WithWriteTx(ctx, func(tx *sql.Tx) error {
		_, err := tx.ExecContext(ctx, `INSERT INTO delivery_policies(policy_id, space_id, body_json, revoked_at, created_at)
			VALUES(?,?,?,?,?) ON CONFLICT(policy_id) DO UPDATE SET body_json=excluded.body_json, revoked_at=excluded.revoked_at`,
			p.PolicyID, p.SpaceID, body, p.RevokedAt, now)
		return err
	})
}

// evidenceIngest records a node-collected bundle through the signed control
// command writer. It validates the bundle and stores it in the same transaction
// as the audit row, with the same row shape as RegisterEvidenceBundleIngest.
func (s *Service) evidenceIngest(ctx context.Context, tx *sql.Tx, now int64, env domain.CommandEnvelope, p domain.TicketCommandPayload, audit auditRecord) (TicketResult, *domain.Error, error) {
	b := p.Bundle
	if b == nil || b.BundleID == "" || b.TicketID == "" || b.State == "" {
		return TicketResult{}, domain.Err(domain.CodeInvalidPayload), nil
	}
	if b.State != domain.BundleReady {
		return TicketResult{}, domain.Err(domain.CodeEvidenceIncomplete), nil
	}
	if b.Integrity.BundleDigest == "" || len(b.Integrity.ArtifactDigests) == 0 {
		return TicketResult{}, domain.Err(domain.CodeEvidenceIncomplete), nil
	}
	if evidence.DigestBundle(b) != b.Integrity.BundleDigest {
		return TicketResult{}, domain.Err(domain.CodeEvidenceDigestMismatch), nil
	}
	if !bundleIntegrityValid(b) {
		return TicketResult{}, domain.Err(domain.CodeEvidenceDigestMismatch), nil
	}
	t, err := loadTicketTX(ctx, tx, b.TicketID)
	if err != nil {
		return TicketResult{}, nil, err
	}
	if t == nil {
		return TicketResult{}, domain.Err(domain.CodeTicketNotFound), nil
	}
	if env.Actor.Kind == domain.SignerKindNode {
		if b.AttemptID == "" {
			return TicketResult{}, domain.Err(domain.CodeNodeOutOfScope), nil
		}
		a, err := loadAttemptTX(ctx, tx, b.AttemptID)
		if err != nil {
			return TicketResult{}, nil, err
		}
		if a == nil || a.TicketID != b.TicketID || a.NodeID != env.SignerID {
			return TicketResult{}, domain.Err(domain.CodeNodeOutOfScope), nil
		}
	}
	if err := writeBundleIngestTX(ctx, tx, b, now); err != nil {
		return TicketResult{}, nil, err
	}
	if err := s.okAudit(ctx, tx, withTarget(audit, b.BundleID)); err != nil {
		return TicketResult{}, nil, err
	}
	return TicketResult{TicketID: b.TicketID, AttemptID: b.AttemptID, BundleID: b.BundleID, State: b.State}, nil, nil
}

// RegisterEvidenceBundleIngest records a node-collected bundle in the control
// plane. It is called by the trusted local bridge after the node verifies
// artifact digests; the bridge is covered by evidence tests. It is kept for
// tests only; production ingests go through the signed evidence.ingest command.
func (s *Service) RegisterEvidenceBundleIngest(ctx context.Context, b domain.EvidenceBundleShape) error {
	if b.BundleID == "" || b.TicketID == "" || b.State == "" {
		return domain.Err(domain.CodeInvalidPayload)
	}
	now := domain.NowMillis(s.clock)
	return s.db.WithWriteTx(ctx, func(tx *sql.Tx) error {
		return writeBundleIngestTX(ctx, tx, &b, now)
	})
}

func writeBundleIngestTX(ctx context.Context, q queryer, b *domain.EvidenceBundleShape, now int64) error {
	body, err := jsonMarshal(b)
	if err != nil {
		return err
	}
	_, err = q.ExecContext(ctx, `INSERT INTO delivery_bundles(bundle_id, ticket_id, attempt_id, state, body_json, body_digest, created_at, updated_at)
		VALUES(?,?,?,?,?,?,?,?) ON CONFLICT(bundle_id) DO UPDATE SET state=excluded.state, body_json=excluded.body_json,
		body_digest=excluded.body_digest, updated_at=excluded.updated_at`,
		b.BundleID, b.TicketID, b.AttemptID, b.State, body, domain.SHA256([]byte(body)), now, now)
	return err
}

func bundleIntegrityValid(b *domain.EvidenceBundleShape) bool {
	for ref, digest := range b.Integrity.ArtifactDigests {
		if ref == "" || digest == "" {
			return false
		}
	}
	for _, e := range b.CommitEvidence {
		if _, ok := b.Integrity.ArtifactDigests[e.OutputRef]; !ok {
			return false
		}
	}
	for _, e := range b.DiffEvidence {
		if _, ok := b.Integrity.ArtifactDigests[e.OutputRef]; !ok {
			return false
		}
		if _, ok := b.Integrity.ArtifactDigests[e.StatsRef]; !ok {
			return false
		}
	}
	for _, e := range b.TestEvidence {
		if e.OutputRef != "" {
			if _, ok := b.Integrity.ArtifactDigests[e.OutputRef]; !ok {
				return false
			}
		}
	}
	for _, r := range b.RiskEvidence {
		if r.SourceRef != "" {
			if _, ok := b.Integrity.ArtifactDigests[r.SourceRef]; !ok {
				return false
			}
		}
	}
	return true
}

func bundleHasFailures(b *domain.EvidenceBundleShape) bool {
	if len(b.RiskEvidence) > 0 || len(b.Unresolved) > 0 {
		return true
	}
	for _, t := range b.TestEvidence {
		if t.Status != "passed" || t.ExitCode != 0 {
			return true
		}
	}
	return false
}

func hasBlockingFailure(b *domain.EvidenceBundleShape) bool { return bundleHasFailures(b) }

func jsonUnmarshal(b []byte, v any) error {
	return json.Unmarshal(b, v)
}

func bundleDigestMatches(b *domain.EvidenceBundleShape) bool {
	// The control plane cannot recompute raw artifact digests, but it can
	// verify that the bundle digest was produced from the declared content.
	// A tampered artifact digest map or ref list changes this fingerprint.
	return evidence.DigestBundle(b) == b.Integrity.BundleDigest
}
