package control

import (
	"context"
	"database/sql"

	"github.com/lemonade-app/lemonade/internal/domain"
	"github.com/lemonade-app/lemonade/internal/superbot"
)

func (s *Service) allResolvedNodesInScope(rec *superbotGoalRecord, actor *deviceRow) bool {
	for _, nodeID := range rec.Goal.ResolvedAllowedNodes {
		if !domain.ScopeAllows(actor.NodeScope, nodeID) {
			return false
		}
	}
	return true
}

func (s *Service) insertPreparedActionTX(ctx context.Context, tx *sql.Tx, goalID string, env domain.CommandEnvelope, meta superbotActionMeta, now int64) error {
	cur, err := loadActionTX(ctx, tx, env.CommandID)
	if err != nil {
		return err
	}
	if cur != nil {
		return nil
	}
	rec := &superbotActionRecord{
		ActionID: env.CommandID, GoalID: goalID, TicketID: meta.TicketID, AttemptID: meta.AttemptID,
		Kind: meta.Kind, Generation: meta.Generation, ReplaceSeq: meta.ReplaceSeq,
		State: superbot.ActionStatePrepared, CommandID: env.CommandID, CommandType: env.Type,
		NodeID: env.Target.NodeID, SessionID: env.Target.SessionID, Envelope: env, Meta: meta,
		CreatedAt: now, UpdatedAt: now,
	}
	if err := insertActionTX(ctx, tx, rec, now); err != nil {
		return err
	}
	if err := s.appendSuperbotAutoAuditTX(ctx, tx, goalID, "superbot.action.prepare", env.CommandID, map[string]any{
		"action_id": env.CommandID, "kind": meta.Kind, "command_id": env.CommandID,
		"command_type": env.Type, "node_id": env.Target.NodeID, "agent": meta.Agent,
		"model": meta.ModelLabel, "attempt_id": meta.AttemptID, "replace_seq": meta.ReplaceSeq,
	}, "", now); err != nil {
		return err
	}
	return nil
}

func (s *Service) dispatchGoalConfirm(ctx context.Context, tx *sql.Tx, space *spaceRow, actor *deviceRow, env domain.CommandEnvelope, p superbot.ConfirmPayload, prepared *confirmPrepared, preCode *domain.Error, now int64) (superbot.CommandResult, *domain.Error, error) {
	rec, err := loadGoalTX(ctx, tx, p.GoalID)
	if err != nil {
		return superbot.CommandResult{}, nil, err
	}
	if rec == nil {
		return superbot.CommandResult{}, domain.Err(domain.CodeNotFound), nil
	}
	if !s.allResolvedNodesInScope(rec, actor) {
		return superbot.CommandResult{}, domain.Err(domain.CodeNodeOutOfScope), nil
	}
	if rec.Goal.State != superbot.GoalStateAwaitingConfirmation || rec.Goal.Draft == nil {
		return superbot.CommandResult{}, domain.Err(domain.CodeInvalidState), nil
	}
	if rec.Goal.DraftDigest != p.DraftDigest {
		return superbot.CommandResult{}, domain.Err(domain.CodeGoalDraftChanged), nil
	}
	if prepared == nil {
		if preCode != nil {
			return superbot.CommandResult{}, preCode, nil
		}
		return superbot.CommandResult{}, domain.Err(domain.CodeSuperBotExecutorUnavail), nil
	}
	d := rec.Goal.Draft
	if len(prepared.CritIDs) != len(d.AcceptanceCriteria) || len(prepared.MsIDs) != len(d.Milestones) {
		return superbot.CommandResult{}, domain.Err(domain.CodeInternal), nil
	}
	roots := make([]domain.WorkspaceRoot, 0, len(d.WorkspaceSpec.Roots))
	for _, r := range d.WorkspaceSpec.Roots {
		roots = append(roots, domain.WorkspaceRoot{RepoID: r.RepoID, PathPrefix: r.PathPrefix, BaseRef: r.BaseRef, Role: r.Role, Purpose: r.Purpose})
	}
	autonomy, budget, deadline, stops := superbot.ConfirmValues(rec.Goal.Request, d)
	t := &domain.TicketTargetShape{
		TicketID: prepared.TicketID, SpaceID: space.SpaceID, Title: d.Title, RawGoal: rec.Goal.RawGoal,
		StructuredGoal:  domain.StructuredGoal{Summary: d.StructuredGoal.Summary, Constraints: append([]string(nil), d.StructuredGoal.Constraints...), Deliverables: append([]string(nil), d.StructuredGoal.Deliverables...)},
		WorkspaceSpec:   domain.WorkspaceSpec{SpecID: prepared.SpecID, TicketID: prepared.TicketID, Roots: roots},
		AllowedNodes:    append([]string(nil), rec.Goal.ResolvedAllowedNodes...),
		AgentPreference: rec.Goal.SelectedAgent, AutonomyLevel: autonomy, Budget: budget, Deadline: deadline,
		StopConditions: append([]string(nil), stops...), Creator: "superbot", Owner: actor.DeviceID,
		Participants: []string{actor.DeviceID, "superbot"}, State: domain.TicketOpen, Version: 1,
		CaseRecords: []domain.CaseRecord{}, EvidenceRefs: []string{}, ReviewRefs: []string{},
		Delivery: domain.DeliveryRecord{State: "none"}, CreatedAt: now, UpdatedAt: now,
	}
	for i, c := range d.AcceptanceCriteria {
		t.AcceptanceCriteria = append(t.AcceptanceCriteria, domain.AcceptanceCriterion{CriterionID: prepared.CritIDs[i], Text: c.Text, VerifiedBy: c.VerifiedBy})
	}
	for i, m := range d.Milestones {
		t.Milestones = append(t.Milestones, domain.Milestone{MilestoneID: prepared.MsIDs[i], Text: m.Text, State: "pending"})
	}
	if err := appendSuperbotCase(t, actor.DeviceID, domain.CaseKindDecision, "用户确认目标草案", "draft_digest:"+rec.Goal.DraftDigest, now); err != nil {
		return superbot.CommandResult{}, nil, err
	}
	appendCase(t, "superbot", domain.CaseKindDecision, "SuperBot 创建目标工单", "draft_digest:"+rec.Goal.DraftDigest, now)
	body, err := jsonMarshal(t)
	if err != nil {
		return superbot.CommandResult{}, nil, err
	}
	// Insert through the legal Ticket transition edges open -> ready -> in_progress.
	if _, err := tx.ExecContext(ctx, `INSERT INTO delivery_tickets(ticket_id, space_id, state, version, body_json, body_digest, created_at, updated_at)
		VALUES(?,?,?,?,?,?,?,?)`, t.TicketID, space.SpaceID, t.State, t.Version, body, domain.SHA256([]byte(body)), now, now); err != nil {
		return superbot.CommandResult{}, nil, err
	}
	for _, next := range []string{domain.TicketReady, domain.TicketInProgress} {
		if !domain.CanTicketTransition(t.State, next) {
			return superbot.CommandResult{}, domain.Err(domain.CodeIllegalTransition), nil
		}
		t.State = next
		t.Version++
		t.UpdatedAt = now
		if err := saveTicketTX(ctx, tx, t, now); err != nil {
			return superbot.CommandResult{}, nil, err
		}
	}
	slice := domain.AttemptSlice{MilestoneID: t.Milestones[0].MilestoneID, Description: t.Milestones[0].Text}
	attempt := &domain.AttemptShape{
		AttemptID: prepared.AttemptID, TicketID: t.TicketID, Creator: "superbot", Reason: "superbot_goal",
		Slice: slice, NodeID: rec.Goal.SelectedNodeID, Agent: rec.Goal.SelectedAgent,
		Budget: budget, Deadline: deadline, State: domain.AttemptQueued, CreatedAt: now, UpdatedAt: now,
		ChildSessionIDs: []string{}, LeaseRefs: []string{}, CheckpointRefs: []string{}, EvidenceRefs: []string{},
	}
	abody, err := jsonMarshal(attempt)
	if err != nil {
		return superbot.CommandResult{}, nil, err
	}
	if _, err := tx.ExecContext(ctx, `INSERT INTO delivery_attempts(attempt_id, ticket_id, state, body_json, created_at, updated_at)
		VALUES(?,?,?,?,?,?)`, attempt.AttemptID, t.TicketID, attempt.State, abody, now, now); err != nil {
		return superbot.CommandResult{}, nil, err
	}
	rec.Goal.State = superbot.GoalStateStarting
	rec.Goal.ReasonCode = ""
	rec.Goal.TicketID = prepared.TicketID
	rec.Goal.AttemptID = prepared.AttemptID
	rec.Goal.SessionID = ""
	rec.Generation = 1
	rec.ApprovalID = ""
	rec.ProcessedPromptID = ""
	rec.Goal.Version++
	if err := saveGoalTX(ctx, tx, rec, now); err != nil {
		return superbot.CommandResult{}, nil, err
	}
	if err := s.insertPreparedActionTX(ctx, tx, rec.Goal.GoalID, prepared.ResolveEnv, prepared.ResolveMeta, now); err != nil {
		return superbot.CommandResult{}, nil, err
	}
	if err := s.insertPreparedActionTX(ctx, tx, rec.Goal.GoalID, prepared.StartEnv, prepared.StartMeta, now); err != nil {
		return superbot.CommandResult{}, nil, err
	}
	if _, _, err := appendSuperbotMessageTx(ctx, tx, rec, s.spaceLabelTX(ctx, tx), superbot.ReminderTicketCreated, "", t.TicketID, "ticket:"+t.TicketID, t.TicketID, now); err != nil {
		return superbot.CommandResult{}, nil, err
	}
	if err := s.okSuperbotCommandAudit(ctx, tx, space, actor, env, superbot.CommandConfirmGoal, rec.Goal.GoalID, map[string]any{
		"goal_id": rec.Goal.GoalID, "state": rec.Goal.State, "ticket_id": t.TicketID,
		"attempt_id": attempt.AttemptID, "draft_digest": rec.Goal.DraftDigest,
	}, now); err != nil {
		return superbot.CommandResult{}, nil, err
	}
	return superbot.CommandResult{
		GoalID: rec.Goal.GoalID, DraftDigest: rec.Goal.DraftDigest, State: rec.Goal.State,
		TicketID: t.TicketID, AttemptID: attempt.AttemptID,
	}, nil, nil
}

func appendSuperbotCase(t *domain.TicketTargetShape, actor, kind, text, evidenceRef string, now int64) error {
	appendCase(t, actor, kind, text, evidenceRef, now)
	return nil
}
