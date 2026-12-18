package control

import (
	"context"
	"database/sql"

	"github.com/lemonade-app/lemonade/internal/domain"
)

func (s *Service) ticketCreate(ctx context.Context, tx *sql.Tx, now int64, env domain.CommandEnvelope, p domain.TicketCommandPayload, audit auditRecord) (TicketResult, *domain.Error, error) {
	if p.RawGoal == "" || p.WorkspaceSpec == nil || len(p.WorkspaceSpec.Roots) == 0 {
		return TicketResult{}, domain.Err(domain.CodeInvalidPayload), nil
	}
	t := &domain.TicketTargetShape{
		TicketID: domain.NewTicketID(), SpaceID: env.SpaceID, Title: p.Title,
		RawGoal: p.RawGoal, StructuredGoal: domain.StructuredGoal{},
		AllowedNodes: p.AllowedNodes, AgentPreference: p.AgentPreference,
		AutonomyLevel: p.AutonomyLevel, Budget: p.Budget, Deadline: p.Deadline,
		StopConditions: p.StopConditions, Creator: env.SignerID, Owner: env.SignerID,
		Participants: []string{env.SignerID}, State: domain.TicketOpen, Version: 1,
		CaseRecords: []domain.CaseRecord{}, EvidenceRefs: []string{}, ReviewRefs: []string{},
		Delivery: domain.DeliveryRecord{State: "none"}, CreatedAt: now, UpdatedAt: now,
	}
	if p.StructuredGoal != nil {
		t.StructuredGoal = *p.StructuredGoal
	}
	for _, c := range p.AcceptanceCriteria {
		if c.CriterionID == "" {
			c.CriterionID = domain.NewID("crit")
		}
		t.AcceptanceCriteria = append(t.AcceptanceCriteria, c)
	}
	for _, m := range p.Milestones {
		if m.MilestoneID == "" {
			m.MilestoneID = domain.NewID("ms")
		}
		if m.State == "" {
			m.State = "pending"
		}
		t.Milestones = append(t.Milestones, m)
	}
	if p.WorkspaceSpec.SpecID == "" {
		p.WorkspaceSpec.SpecID = domain.NewID("ws")
	}
	p.WorkspaceSpec.TicketID = t.TicketID
	t.WorkspaceSpec = *p.WorkspaceSpec
	appendCase(t, env.SignerID, domain.CaseKindUserMessage, "目标已创建", "", now)

	body, err := jsonMarshal(t)
	if err != nil {
		return TicketResult{}, nil, err
	}
	if _, err := tx.ExecContext(ctx, `INSERT INTO delivery_tickets(ticket_id, space_id, state, version, body_json, body_digest, created_at, updated_at)
		VALUES(?,?,?,?,?,?,?,?)`, t.TicketID, env.SpaceID, t.State, t.Version, body, domain.SHA256([]byte(body)), now, now); err != nil {
		return TicketResult{}, nil, err
	}
	if err := s.okAudit(ctx, tx, withTarget(audit, t.TicketID)); err != nil {
		return TicketResult{}, nil, err
	}
	return TicketResult{TicketID: t.TicketID, State: t.State}, nil, nil
}

func (s *Service) ticketUpdateScope(ctx context.Context, tx *sql.Tx, now int64, env domain.CommandEnvelope, p domain.TicketCommandPayload, audit auditRecord) (TicketResult, *domain.Error, error) {
	t, err := loadTicketTX(ctx, tx, p.TicketID)
	if err != nil {
		return TicketResult{}, nil, err
	}
	if t == nil {
		return TicketResult{}, domain.Err(domain.CodeTicketNotFound), nil
	}
	switch t.State {
	case domain.TicketOpen, domain.TicketReady, domain.TicketInProgress, domain.TicketBlocked:
	case domain.TicketReview:
		return TicketResult{}, domain.Err(domain.CodeIllegalTransition), nil
	default:
		return TicketResult{}, domain.Err(domain.CodeIllegalTransition), nil
	}
	changed := false
	if p.StructuredGoal != nil && (p.StructuredGoal.Summary != t.StructuredGoal.Summary || !equalStrings(p.StructuredGoal.Constraints, t.StructuredGoal.Constraints) || !equalStrings(p.StructuredGoal.Deliverables, t.StructuredGoal.Deliverables)) {
		t.StructuredGoal = *p.StructuredGoal
		changed = true
	}
	if len(p.AcceptanceCriteria) > 0 && !equalCriteria(p.AcceptanceCriteria, t.AcceptanceCriteria) {
		t.AcceptanceCriteria = p.AcceptanceCriteria
		changed = true
	}
	if p.WorkspaceSpec != nil && !equalRoots(p.WorkspaceSpec.Roots, t.WorkspaceSpec.Roots) {
		t.WorkspaceSpec.Roots = p.WorkspaceSpec.Roots
		changed = true
	}
	if len(p.AllowedNodes) > 0 && !equalStrings(p.AllowedNodes, t.AllowedNodes) {
		t.AllowedNodes = p.AllowedNodes
		changed = true
	}
	if !changed {
		return TicketResult{}, domain.Err(domain.CodeScopeUnchanged), nil
	}
	t.Version++
	t.UpdatedAt = now
	appendCase(t, env.SignerID, domain.CaseKindScopeChange, firstNonEmpty(p.Reason, "范围已更新"), "", now)
	if err := saveTicketTX(ctx, tx, t, now); err != nil {
		return TicketResult{}, nil, err
	}
	if err := s.okAudit(ctx, tx, withTarget(audit, t.TicketID)); err != nil {
		return TicketResult{}, nil, err
	}
	return TicketResult{TicketID: t.TicketID, State: t.State}, nil, nil
}

func (s *Service) ticketTerminal(ctx context.Context, tx *sql.Tx, now int64, p domain.TicketCommandPayload, audit auditRecord, target string) (TicketResult, *domain.Error, error) {
	t, err := loadTicketTX(ctx, tx, p.TicketID)
	if err != nil {
		return TicketResult{}, nil, err
	}
	if t == nil {
		return TicketResult{}, domain.Err(domain.CodeTicketNotFound), nil
	}
	if !domain.CanTicketTransition(t.State, target) {
		return TicketResult{}, domain.Err(domain.CodeIllegalTransition), nil
	}
	t.State = target
	t.Version++
	t.UpdatedAt = now
	kind := domain.CaseKindDecision
	text := "目标已结束"
	if target == domain.TicketCancelled {
		text = "目标已放弃"
	}
	appendCase(t, audit.ActorID, kind, firstNonEmpty(p.Reason, text), "", now)
	if err := saveTicketTX(ctx, tx, t, now); err != nil {
		return TicketResult{}, nil, err
	}
	if err := s.okAudit(ctx, tx, withTarget(audit, t.TicketID)); err != nil {
		return TicketResult{}, nil, err
	}
	return TicketResult{TicketID: t.TicketID, State: t.State}, nil, nil
}

func (s *Service) attemptCreate(ctx context.Context, tx *sql.Tx, now int64, env domain.CommandEnvelope, p domain.TicketCommandPayload, audit auditRecord) (TicketResult, *domain.Error, error) {
	t, err := loadTicketTX(ctx, tx, p.TicketID)
	if err != nil {
		return TicketResult{}, nil, err
	}
	if t == nil {
		return TicketResult{}, domain.Err(domain.CodeTicketNotFound), nil
	}
	if t.State != domain.TicketOpen && t.State != domain.TicketReady && t.State != domain.TicketInProgress && t.State != domain.TicketBlocked {
		return TicketResult{}, domain.Err(domain.CodeIllegalTransition), nil
	}
	if p.Slice == nil || (p.Slice.CriterionID == "" && p.Slice.MilestoneID == "") {
		return TicketResult{}, domain.Err(domain.CodeInvalidPayload), nil
	}
	if !sliceReferencesTicket(t, *p.Slice) {
		return TicketResult{}, domain.Err(domain.CodeInvalidPayload), nil
	}
	if p.NodeID != "" && !nodeAllowed(t, p.NodeID) {
		return TicketResult{}, domain.Err(domain.CodeNodeOutOfScope), nil
	}
	id := domain.NewAttemptID()
	a := &domain.AttemptShape{
		AttemptID: id, TicketID: t.TicketID, Creator: env.SignerID, Reason: p.Reason,
		Slice: *p.Slice, NodeID: p.NodeID, Agent: p.Agent,
		PrimarySessionID: p.SessionID, State: domain.AttemptQueued,
		CreatedAt: now, UpdatedAt: now, ChildSessionIDs: []string{}, LeaseRefs: []string{},
		CheckpointRefs: []string{}, EvidenceRefs: []string{},
	}
	body, err := jsonMarshal(a)
	if err != nil {
		return TicketResult{}, nil, err
	}
	if _, err := tx.ExecContext(ctx, `INSERT INTO delivery_attempts(attempt_id, ticket_id, state, body_json, created_at, updated_at)
		VALUES(?,?,?,?,?,?)`, id, t.TicketID, a.State, body, now, now); err != nil {
		return TicketResult{}, nil, err
	}
	if t.State == domain.TicketOpen || t.State == domain.TicketReady || t.State == domain.TicketBlocked {
		t.State = domain.TicketInProgress
		t.Version++
		t.UpdatedAt = now
		if err := saveTicketTX(ctx, tx, t, now); err != nil {
			return TicketResult{}, nil, err
		}
	}
	if err := s.okAudit(ctx, tx, withTarget(audit, id)); err != nil {
		return TicketResult{}, nil, err
	}
	return TicketResult{TicketID: t.TicketID, AttemptID: id, State: a.State}, nil, nil
}

func (s *Service) attemptCancel(ctx context.Context, tx *sql.Tx, now int64, p domain.TicketCommandPayload, audit auditRecord) (TicketResult, *domain.Error, error) {
	a, err := loadAttemptTX(ctx, tx, p.AttemptID)
	if err != nil {
		return TicketResult{}, nil, err
	}
	if a == nil {
		return TicketResult{}, domain.Err(domain.CodeAttemptNotActive), nil
	}
	if !domain.CanAttemptTransition(a.State, domain.AttemptCancelled) {
		return TicketResult{}, domain.Err(domain.CodeAttemptNotActive), nil
	}
	a.State = domain.AttemptCancelled
	a.UpdatedAt = now
	a.Reason = p.Reason
	body, err := jsonMarshal(a)
	if err != nil {
		return TicketResult{}, nil, err
	}
	if _, err := tx.ExecContext(ctx, `UPDATE delivery_attempts SET state=?, body_json=?, updated_at=? WHERE attempt_id=?`,
		a.State, body, now, a.AttemptID); err != nil {
		return TicketResult{}, nil, err
	}
	if err := s.okAudit(ctx, tx, withTarget(audit, a.AttemptID)); err != nil {
		return TicketResult{}, nil, err
	}
	return TicketResult{TicketID: a.TicketID, AttemptID: a.AttemptID, State: a.State}, nil, nil
}

func (s *Service) attemptTransition(ctx context.Context, tx *sql.Tx, now int64, p domain.TicketCommandPayload, audit auditRecord) (TicketResult, *domain.Error, error) {
	a, err := loadAttemptTX(ctx, tx, p.AttemptID)
	if err != nil {
		return TicketResult{}, nil, err
	}
	if a == nil {
		return TicketResult{}, domain.Err(domain.CodeAttemptNotActive), nil
	}
	if p.AttemptState == "" {
		return TicketResult{}, domain.Err(domain.CodeInvalidPayload), nil
	}
	if domain.IsTerminalAttemptState(a.State) {
		return TicketResult{}, domain.Err(domain.CodeAttemptNotActive), nil
	}
	if !domain.CanAttemptTransition(a.State, p.AttemptState) {
		return TicketResult{}, domain.Err(domain.CodeIllegalTransition), nil
	}
	a.State = p.AttemptState
	a.UpdatedAt = now
	if p.Reason != "" {
		a.Reason = p.Reason
	}
	if err := saveAttemptTX(ctx, tx, a, now); err != nil {
		return TicketResult{}, nil, err
	}
	if err := s.okAudit(ctx, tx, withTarget(audit, a.AttemptID)); err != nil {
		return TicketResult{}, nil, err
	}
	return TicketResult{TicketID: a.TicketID, AttemptID: a.AttemptID, State: a.State}, nil, nil
}

func sliceReferencesTicket(t *domain.TicketTargetShape, s domain.AttemptSlice) bool {
	if s.CriterionID != "" {
		for _, c := range t.AcceptanceCriteria {
			if c.CriterionID == s.CriterionID {
				return true
			}
		}
		return false
	}
	for _, m := range t.Milestones {
		if m.MilestoneID == s.MilestoneID {
			return true
		}
	}
	return false
}

func nodeAllowed(t *domain.TicketTargetShape, nodeID string) bool {
	for _, n := range t.AllowedNodes {
		if n == nodeID {
			return true
		}
	}
	return false
}

func withTarget(rec auditRecord, targetID string) auditRecord {
	rec.TargetID = targetID
	return rec
}

func firstNonEmpty(values ...string) string {
	for _, v := range values {
		if v != "" {
			return v
		}
	}
	return ""
}
