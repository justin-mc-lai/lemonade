package control

import (
	"context"
	"database/sql"
	"strings"

	"github.com/lemonade-app/lemonade/internal/domain"
	"github.com/lemonade-app/lemonade/internal/superbot"
)

func (s *Service) dispatchGoalRetryImpl(ctx context.Context, tx *sql.Tx, space *spaceRow, actor *deviceRow, env domain.CommandEnvelope, p superbot.RetryPayload, pre *retryPreflight, now int64) (superbot.CommandResult, *domain.Error, error) {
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
	if rec.Goal.State != superbot.GoalStatePaused {
		return superbot.CommandResult{}, domain.Err(domain.CodeInvalidState), nil
	}
	repl, err := loadInProgressReplacementTX(ctx, tx, p.GoalID)
	if err != nil {
		return superbot.CommandResult{}, nil, err
	}
	if repl != nil {
		return superbot.CommandResult{}, domain.Err(domain.CodeInvalidState), nil
	}
	if pre != nil {
		if pre.Err != nil {
			return superbot.CommandResult{}, pre.Err, nil
		}
		if pre.Pending {
			if err := s.okSuperbotCommandAudit(ctx, tx, space, actor, env, superbot.CommandRetryGoal, p.GoalID, map[string]any{
				"goal_id": p.GoalID, "state": rec.Goal.State, "action_state": "pending", "attempt_id": rec.Goal.AttemptID,
			}, now); err != nil {
				return superbot.CommandResult{}, nil, err
			}
			return superbot.CommandResult{GoalID: p.GoalID, State: rec.Goal.State, TicketID: rec.Goal.TicketID, AttemptID: rec.Goal.AttemptID, ActionState: "pending"}, nil, nil
		}
		if pre.DraftBlocked {
			return superbot.CommandResult{}, domain.Err(domain.CodeInvalidState), nil
		}
		if pre.RequestRecovery {
			if rec.Goal.ReasonCode != domain.CodeSuperBotInterrupted {
				rec.Goal.ReasonCode = domain.CodeSuperBotInterrupted
				rec.Goal.Version++
				rec.Goal.UpdatedAt = now
				if err := saveGoalTX(ctx, tx, rec, now); err != nil {
					return superbot.CommandResult{}, nil, err
				}
			}
			if err := s.okSuperbotCommandAudit(ctx, tx, space, actor, env, superbot.CommandRetryGoal, p.GoalID, map[string]any{
				"goal_id": p.GoalID, "state": rec.Goal.State, "action_state": "reconcile", "attempt_id": rec.Goal.AttemptID,
			}, now); err != nil {
				return superbot.CommandResult{}, nil, err
			}
			return superbot.CommandResult{GoalID: p.GoalID, State: rec.Goal.State, TicketID: rec.Goal.TicketID, AttemptID: rec.Goal.AttemptID, ActionState: "pending"}, nil, nil
		}
	}
	acts, err := actionListTX(ctx, tx, p.GoalID, 0, "")
	if err != nil {
		return superbot.CommandResult{}, nil, err
	}
	ignored := func(actionID string) bool {
		return pre != nil && pre.IgnoredActionIDs != nil && pre.IgnoredActionIDs[actionID]
	}
	hasPending := func(pred func(*superbotActionRecord) bool) bool {
		for _, a := range acts {
			if a == nil || ignored(a.ActionID) || !pred(a) {
				continue
			}
			if a.State == superbot.ActionStatePrepared || a.State == superbot.ActionStatePending {
				return true
			}
		}
		return false
	}
	if rec.Goal.TicketID == "" {
		prefix := superbot.DraftCommandID(p.GoalID, rec.Goal.DraftRunSeq, "")
		if hasPending(func(a *superbotActionRecord) bool { return strings.HasPrefix(a.ActionID, prefix) }) {
			if err := s.okSuperbotCommandAudit(ctx, tx, space, actor, env, superbot.CommandRetryGoal, p.GoalID, map[string]any{
				"goal_id": p.GoalID, "state": rec.Goal.State, "action_state": "pending", "draft_run_seq": rec.Goal.DraftRunSeq,
			}, now); err != nil {
				return superbot.CommandResult{}, nil, err
			}
			return superbot.CommandResult{GoalID: p.GoalID, State: rec.Goal.State, ActionState: "pending"}, nil, nil
		}
		// Clarification answer validation.
		switch rec.Goal.ReasonCode {
		case domain.CodeGoalClarificationRequired:
			if !p.AnswerSet || strings.TrimSpace(p.ClarificationAnswer) == "" {
				return superbot.CommandResult{}, domain.Err(domain.CodeGoalClarificationRequired), nil
			}
			answer := strings.TrimSpace(p.ClarificationAnswer)
			if len(answer) > 2000 {
				return superbot.CommandResult{}, domain.Err(domain.CodeInvalidPayload), nil
			}
			idx := -1
			for i := len(rec.Goal.Clarifications) - 1; i >= 0; i-- {
				if strings.TrimSpace(rec.Goal.Clarifications[i].Answer) == "" {
					idx = i
					break
				}
			}
			if idx < 0 {
				return superbot.CommandResult{}, domain.Err(domain.CodeGoalClarificationRequired), nil
			}
			rec.Goal.Clarifications[idx].Answer = answer
		default:
			if p.AnswerSet {
				return superbot.CommandResult{}, domain.Err(domain.CodeInvalidPayload), nil
			}
		}
		rec.Goal.DraftRunSeq++
		rec.Goal.State = superbot.GoalStateDrafting
		rec.Goal.ReasonCode = ""
		rec.Goal.Draft = nil
		rec.Goal.DraftDigest = ""
		rec.DraftSessionID = ""
		rec.DraftNodeID = ""
		rec.DraftAgent = ""
		rec.DraftModel = ""
		rec.ProcessedPromptID = ""
		rec.Goal.SelectedNodeID = ""
		rec.Goal.SelectedAgent = ""
		rec.Goal.SelectedModelLabel = ""
		rec.Goal.SelectedModelDisplayName = ""
		rec.Goal.ExecutorSelection = nil
		rec.Goal.Version++
		rec.Goal.UpdatedAt = now
		if err := saveGoalTX(ctx, tx, rec, now); err != nil {
			return superbot.CommandResult{}, nil, err
		}
		if err := s.okSuperbotCommandAudit(ctx, tx, space, actor, env, superbot.CommandRetryGoal, p.GoalID, map[string]any{
			"goal_id": p.GoalID, "state": rec.Goal.State, "draft_run_seq": rec.Goal.DraftRunSeq,
		}, now); err != nil {
			return superbot.CommandResult{}, nil, err
		}
		return superbot.CommandResult{GoalID: p.GoalID, State: rec.Goal.State}, nil, nil
	}

	// Ticket exists but no session: only startup retry is legal.
	if rec.Goal.SessionID != "" {
		return superbot.CommandResult{}, domain.Err(domain.CodeInvalidState), nil
	}
	if p.AnswerSet {
		return superbot.CommandResult{}, domain.Err(domain.CodeInvalidPayload), nil
	}
	curAttemptPrefix := ""
	if rec.Goal.AttemptID != "" {
		curAttemptPrefix = "sbot:" + p.GoalID + ":" + rec.Goal.AttemptID + ":"
	}
	if hasPending(func(a *superbotActionRecord) bool {
		return curAttemptPrefix != "" && strings.HasPrefix(a.ActionID, curAttemptPrefix)
	}) {
		if err := s.okSuperbotCommandAudit(ctx, tx, space, actor, env, superbot.CommandRetryGoal, p.GoalID, map[string]any{
			"goal_id": p.GoalID, "state": rec.Goal.State, "action_state": "pending", "attempt_id": rec.Goal.AttemptID,
		}, now); err != nil {
			return superbot.CommandResult{}, nil, err
		}
		return superbot.CommandResult{GoalID: p.GoalID, State: rec.Goal.State, TicketID: rec.Goal.TicketID, AttemptID: rec.Goal.AttemptID, ActionState: "pending"}, nil, nil
	}
	ticket, err := loadTicketTX(ctx, tx, rec.Goal.TicketID)
	if err != nil {
		return superbot.CommandResult{}, nil, err
	}
	if ticket == nil {
		return superbot.CommandResult{}, domain.Err(domain.CodeNotFound), nil
	}
	oldAttempt, err := loadAttemptTX(ctx, tx, rec.Goal.AttemptID)
	if err != nil {
		return superbot.CommandResult{}, nil, err
	}
	if oldAttempt == nil {
		return superbot.CommandResult{}, domain.Err(domain.CodeInvalidState), nil
	}
	if oldAttempt.State == domain.AttemptQueued {
		if !domain.CanAttemptTransition(oldAttempt.State, domain.AttemptCancelled) {
			return superbot.CommandResult{}, domain.Err(domain.CodeIllegalTransition), nil
		}
		oldAttempt.State = domain.AttemptCancelled
		oldAttempt.Reason = "start_failed"
		oldAttempt.UpdatedAt = now
		if err := saveAttemptTX(ctx, tx, oldAttempt, now); err != nil {
			return superbot.CommandResult{}, nil, err
		}
	} else if oldAttempt.State != domain.AttemptFailed && oldAttempt.State != domain.AttemptCancelled {
		return superbot.CommandResult{}, domain.Err(domain.CodeInvalidState), nil
	}
	newAttemptID := domain.NewAttemptID()
	gen := rec.Generation
	if gen < 1 {
		gen = 1
	}
	gen++
	var slice domain.AttemptSlice
	if len(ticket.Milestones) > 0 {
		slice = domain.AttemptSlice{MilestoneID: ticket.Milestones[0].MilestoneID, Description: ticket.Milestones[0].Text}
	}
	na := &domain.AttemptShape{
		AttemptID: newAttemptID, TicketID: ticket.TicketID, Creator: "superbot", Reason: "superbot_goal_retry",
		Slice: slice, NodeID: rec.Goal.SelectedNodeID, Agent: rec.Goal.SelectedAgent,
		Budget: ticket.Budget, Deadline: ticket.Deadline, State: domain.AttemptQueued, CreatedAt: now, UpdatedAt: now,
		ChildSessionIDs: []string{}, LeaseRefs: []string{}, CheckpointRefs: []string{}, EvidenceRefs: []string{},
	}
	abody, err := jsonMarshal(na)
	if err != nil {
		return superbot.CommandResult{}, nil, err
	}
	if _, err := tx.ExecContext(ctx, `INSERT INTO delivery_attempts(attempt_id, ticket_id, state, body_json, created_at, updated_at)
		VALUES(?,?,?,?,?,?)`, na.AttemptID, ticket.TicketID, na.State, abody, now, now); err != nil {
		return superbot.CommandResult{}, nil, err
	}
	rec.Goal.AttemptID = newAttemptID
	rec.Generation = gen
	rec.Goal.State = superbot.GoalStateStarting
	rec.Goal.ReasonCode = ""
	rec.Goal.SessionID = ""
	rec.ApprovalID = ""
	rec.ProcessedPromptID = ""
	if rec.Goal.ExecutorSelection != nil {
		sel := rec.Goal.ExecutorSelection
		sel.ConfirmState = superbot.ConfirmStatePending
		sel.ConfirmedByNode = false
		sel.ConfirmedAt = 0
		sel.ConfirmFailureCode = ""
		sel.ConfirmFailureReason = ""
		sel.ExpectedWorkspaceGeneration = uint64(gen)
		sel.RequestedWorkspaceRef = requestedWorkspaceRef(p.GoalID, rec.Goal.TicketID, newAttemptID)
	}
	rec.Goal.Version++
	rec.Goal.UpdatedAt = now
	if err := saveGoalTX(ctx, tx, rec, now); err != nil {
		return superbot.CommandResult{}, nil, err
	}
	if err := s.okSuperbotCommandAudit(ctx, tx, space, actor, env, superbot.CommandRetryGoal, p.GoalID, map[string]any{
		"goal_id": p.GoalID, "state": rec.Goal.State, "attempt_id": newAttemptID, "generation": gen,
	}, now); err != nil {
		return superbot.CommandResult{}, nil, err
	}
	return superbot.CommandResult{GoalID: p.GoalID, State: rec.Goal.State, TicketID: rec.Goal.TicketID, AttemptID: newAttemptID}, nil, nil
}
