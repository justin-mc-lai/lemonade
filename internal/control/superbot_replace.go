package control

import (
	"context"
	"database/sql"
	"errors"
	"strconv"
	"time"

	"github.com/lemonade-app/lemonade/internal/domain"
	"github.com/lemonade-app/lemonade/internal/superbot"
)

func (s *Service) preflightReplaceImpl(ctx context.Context, env domain.CommandEnvelope, p superbot.ReplacePayload) *replaceSelection {
	exec := s.superbotExecutor()
	if exec == nil {
		return &replaceSelection{Code: domain.CodeSuperBotExecutorUnavail}
	}
	var rec *superbotGoalRecord
	var repl *superbotReplacement
	var oldAttempt *domain.AttemptShape
	err := s.db.WithReadTx(ctx, func(tx *sql.Tx) error {
		var e error
		rec, e = loadGoalTX(ctx, tx, p.GoalID)
		if e != nil || rec == nil {
			return e
		}
		repl, e = loadInProgressReplacementTX(ctx, tx, p.GoalID)
		if e != nil {
			return e
		}
		oldAttempt, e = loadAttemptTX(ctx, tx, rec.Goal.AttemptID)
		return e
	})
	if err != nil || rec == nil {
		return &replaceSelection{Code: domain.CodeInvalidState}
	}
	if rec.Goal.State != superbot.GoalStateActive && rec.Goal.State != superbot.GoalStatePaused {
		return &replaceSelection{Code: domain.CodeInvalidState}
	}
	if rec.Goal.SessionID == "" || rec.Goal.SessionID != p.FromSessionID {
		return &replaceSelection{Code: domain.CodeInvalidState}
	}
	if repl != nil || oldAttempt == nil {
		return &replaceSelection{Code: domain.CodeInvalidState}
	}
	switch oldAttempt.State {
	case domain.AttemptQueued, domain.AttemptRunning, domain.AttemptBlocked:
	default:
		return &replaceSelection{Code: domain.CodeInvalidState}
	}
	if !s.preflightActorAllowsGoal(ctx, env, rec) {
		return &replaceSelection{}
	}
	if _, de := s.validateExecutorDevice(ctx, exec); de != nil {
		return &replaceSelection{Code: de.Code}
	}
	spaceID, _ := s.superbotSpaceRow()
	if spaceID == nil {
		return &replaceSelection{Code: domain.CodeInternal}
	}
	nctx, cancel := context.WithTimeout(ctx, s.sbCmdTimeout)
	defer cancel()
	probes, err := exec.ListAgents(nctx, spaceID.SpaceID, rec.Goal.ResolvedAllowedNodes)
	if err != nil {
		if de, ok := domain.AsError(err); ok {
			return &replaceSelection{Code: de.Code}
		}
		return &replaceSelection{Code: domain.CodeSuperBotExecutorUnavail}
	}
	cand := superbot.SelectCandidate(rec.Goal.ResolvedAllowedNodes, probes, rec.Goal.Request.AgentPreference)
	if cand == nil {
		return &replaceSelection{Code: domain.CodeNoAvailableAgentModel}
	}
	if de := s.validateExecutorScope(ctx, exec, cand.NodeID); de != nil {
		return &replaceSelection{Code: de.Code}
	}
	return &replaceSelection{Found: true, Candidate: cand}
}

func (s *Service) dispatchSessionReplaceImpl(ctx context.Context, tx *sql.Tx, space *spaceRow, actor *deviceRow, env domain.CommandEnvelope, p superbot.ReplacePayload, sel *replaceSelection, now int64) (superbot.CommandResult, string, *domain.Error, error) {
	rec, err := loadGoalTX(ctx, tx, p.GoalID)
	if err != nil {
		return superbot.CommandResult{}, "", nil, err
	}
	if rec == nil {
		return superbot.CommandResult{}, "", domain.Err(domain.CodeNotFound), nil
	}
	if !s.allResolvedNodesInScope(rec, actor) {
		return superbot.CommandResult{}, "", domain.Err(domain.CodeNodeOutOfScope), nil
	}
	if rec.Goal.State != superbot.GoalStateActive && rec.Goal.State != superbot.GoalStatePaused {
		return superbot.CommandResult{}, "", domain.Err(domain.CodeInvalidState), nil
	}
	if rec.Goal.SessionID == "" || rec.Goal.SessionID != p.FromSessionID {
		return superbot.CommandResult{}, "", domain.Err(domain.CodeInvalidState), nil
	}
	if repl, err := loadInProgressReplacementTX(ctx, tx, p.GoalID); err != nil {
		return superbot.CommandResult{}, "", nil, err
	} else if repl != nil {
		return superbot.CommandResult{}, "", domain.Err(domain.CodeInvalidState), nil
	}
	oldAttempt, err := loadAttemptTX(ctx, tx, rec.Goal.AttemptID)
	if err != nil {
		return superbot.CommandResult{}, "", nil, err
	}
	if oldAttempt == nil {
		return superbot.CommandResult{}, "", domain.Err(domain.CodeInvalidState), nil
	}
	switch oldAttempt.State {
	case domain.AttemptQueued, domain.AttemptRunning, domain.AttemptBlocked:
	default:
		return superbot.CommandResult{}, "", domain.Err(domain.CodeInvalidState), nil
	}
	if sel == nil {
		return superbot.CommandResult{}, "", domain.Err(domain.CodeInternal), nil
	}
	if sel.Code == domain.CodeSuperBotExecutorUnavail {
		return superbot.CommandResult{}, "", domain.Err(domain.CodeSuperBotExecutorUnavail), nil
	}
	if sel.Code != "" && !sel.Found && sel.Code != domain.CodeNoAvailableAgentModel {
		return superbot.CommandResult{}, "", domain.Err(sel.Code), nil
	}
	if !sel.Found || sel.Candidate == nil {
		// No usable node/agent/model: bump seq/version, keep goal/session/attempt unchanged, write reminder.
		rec.Goal.ReplaceSeq++
		rec.Goal.Version++
		rec.Goal.UpdatedAt = now
		if err := saveGoalTX(ctx, tx, rec, now); err != nil {
			return superbot.CommandResult{}, "", nil, err
		}
		if _, _, err := appendSuperbotMessageTx(ctx, tx, rec, s.spaceLabelTX(ctx, tx), superbot.ReminderReplaceFailed, domain.CodeNoAvailableAgentModel, rec.Goal.TicketID, "", "", now); err != nil {
			return superbot.CommandResult{}, "", nil, err
		}
		if err := s.appendSuperbotAutoAuditTX(ctx, tx, p.GoalID, "superbot.session.replace.failed", env.CommandID, map[string]any{
			"goal_id": p.GoalID, "replace_seq": rec.Goal.ReplaceSeq,
		}, domain.CodeNoAvailableAgentModel, now); err != nil {
			return superbot.CommandResult{}, "", nil, err
		}
		return superbot.CommandResult{GoalID: p.GoalID, State: rec.Goal.State, TicketID: rec.Goal.TicketID, AttemptID: rec.Goal.AttemptID, SessionID: rec.Goal.SessionID, ActionState: "failed"}, domain.CodeNoAvailableAgentModel, nil, nil
	}
	if !domain.ScopeAllows(actor.NodeScope, sel.Candidate.NodeID) {
		return superbot.CommandResult{}, "", domain.Err(domain.CodeNodeOutOfScope), nil
	}
	seq := rec.Goal.ReplaceSeq + 1
	rec.Goal.ReplaceSeq = seq
	rec.Goal.Version++
	rec.ReplaceModelDisplayName = sel.Candidate.ModelName
	if rec.ReplaceModelDisplayName == "" {
		rec.ReplaceModelDisplayName = sel.Candidate.ModelLabel
	}
	rec.Goal.UpdatedAt = now
	if err := saveGoalTX(ctx, tx, rec, now); err != nil {
		return superbot.CommandResult{}, "", nil, err
	}
	newAttemptID := domain.NewAttemptID()
	fromNode := oldAttempt.NodeID
	if fromNode == "" {
		fromNode = rec.Goal.SelectedNodeID
	}
	replRec := &superbotReplacement{
		GoalID: p.GoalID, ReplaceSeq: seq, CommandID: env.CommandID,
		Status: superbot.ReplacementStatusInProgress, Phase: superbot.PhaseNewStarting,
		FromAttemptID: oldAttempt.AttemptID, FromNodeID: fromNode, FromSessionID: rec.Goal.SessionID,
		NewAttemptID: newAttemptID, NewNodeID: sel.Candidate.NodeID, NewAgent: sel.Candidate.Agent, NewModelLabel: sel.Candidate.ModelLabel,
		NewLeaseRefs: []string{}, NewCheckpointRefs: []string{},
		CreatedAt: now, UpdatedAt: now,
	}
	if err := insertReplacementTX(ctx, tx, replRec, now); err != nil {
		return superbot.CommandResult{}, "", nil, err
	}
	if err := s.okSuperbotCommandAudit(ctx, tx, space, actor, env, superbot.CommandReplace, p.GoalID, map[string]any{
		"goal_id": p.GoalID, "replace_seq": seq, "from_session_id": rec.Goal.SessionID,
		"new_attempt_id": newAttemptID, "new_node_id": sel.Candidate.NodeID, "new_agent": sel.Candidate.Agent, "new_model": sel.Candidate.ModelLabel,
	}, now); err != nil {
		return superbot.CommandResult{}, "", nil, err
	}
	return superbot.CommandResult{GoalID: p.GoalID, State: rec.Goal.State, TicketID: rec.Goal.TicketID, AttemptID: rec.Goal.AttemptID, SessionID: rec.Goal.SessionID, ActionState: "pending"}, "", nil, nil
}

func (s *Service) superbotReplacementInProgress(ctx context.Context, goalID string) bool {
	var repl *superbotReplacement
	err := s.db.WithReadTx(ctx, func(tx *sql.Tx) error {
		var e error
		repl, e = loadInProgressReplacementTX(ctx, tx, goalID)
		return e
	})
	return err == nil && repl != nil
}

func (s *Service) loadReplacement(ctx context.Context, goalID string, seq int) (*superbotReplacement, error) {
	var r *superbotReplacement
	err := s.db.WithReadTx(ctx, func(tx *sql.Tx) error {
		var e error
		r, e = loadReplacementTX(ctx, tx, goalID, seq)
		return e
	})
	return r, err
}

func (s *Service) stepReplacementImpl(ctx context.Context, rec *superbotGoalRecord, repl *superbotReplacement) (bool, error) {
	goalID := rec.Goal.GoalID
	if repl == nil {
		return false, nil
	}
	if repl.Status == superbot.ReplacementStatusCommitted || repl.Status == superbot.ReplacementStatusFailed {
		return false, nil
	}
	// Failed intent: ensure cleanup authority completed before marking status failed.
	if repl.Phase == superbot.PhaseFailed {
		done := s.reconcileReplacementCleanup(ctx, rec, repl)
		if done {
			err := s.runOp(ctx, "superbot.session.replace.failed_cleanup", func(tx *sql.Tx) (bool, *domain.Error, error) {
				cur, e := loadReplacementTX(ctx, tx, goalID, repl.ReplaceSeq)
				if e != nil || cur == nil {
					return false, nil, e
				}
				if cur.Status == superbot.ReplacementStatusInProgress {
					cur.Status = superbot.ReplacementStatusFailed
					cur.UpdatedAt = domain.NowMillis(s.clock)
					if e := saveReplacementTX(ctx, tx, cur, cur.UpdatedAt); e != nil {
						return false, nil, e
					}
				}
				return true, nil, nil
			})
			return false, err
		}
		s.scheduleSuperbotReconcile(goalID)
		return false, nil
	}

	var ticket *domain.TicketTargetShape
	err := s.db.WithReadTx(ctx, func(tx *sql.Tx) error {
		var e error
		ticket, e = loadTicketTX(ctx, tx, rec.Goal.TicketID)
		return e
	})
	if err != nil || ticket == nil {
		return false, err
	}

	switch repl.Phase {
	case superbot.PhaseNewStarting:
		ok, code := s.runReplacementNewPhase(ctx, rec, ticket, repl)
		if !ok {
			if code == "" {
				code = domain.CodeSessionReplaceFailed
			}
			return false, s.failReplacement(ctx, rec, repl, code)
		}
		// Reload to observe phase=new_ready.
		r2, err := s.loadReplacement(ctx, goalID, repl.ReplaceSeq)
		if err != nil || r2 == nil {
			return false, err
		}
		repl = r2
		if repl.Phase != superbot.PhaseNewReady {
			return false, nil
		}
		fallthrough
	case superbot.PhaseNewReady, superbot.PhaseOldStopping:
		stopped, code, err := s.runReplacementStopOldPhase(ctx, rec, repl)
		if err != nil {
			return false, err
		}
		if !stopped {
			if code != "" {
				return false, s.failReplacement(ctx, rec, repl, code)
			}
			return false, nil
		}
		// Enter irreversible committing phase transactionally.
		if err := s.runOp(ctx, "superbot.session.replace.committing", func(tx *sql.Tx) (bool, *domain.Error, error) {
			cur, e := loadReplacementTX(ctx, tx, goalID, repl.ReplaceSeq)
			if e != nil || cur == nil {
				return false, nil, e
			}
			if cur.Status != superbot.ReplacementStatusInProgress {
				return false, nil, nil
			}
			if cur.Phase != superbot.PhaseCommitting {
				cur.Phase = superbot.PhaseCommitting
				cur.UpdatedAt = domain.NowMillis(s.clock)
				if e := saveReplacementTX(ctx, tx, cur, cur.UpdatedAt); e != nil {
					return false, nil, e
				}
			}
			return true, nil, nil
		}); err != nil {
			return false, err
		}
		return true, nil
	case superbot.PhaseCommitting:
		return s.runReplacementCommitPhase(ctx, rec, ticket, repl)
	}
	return false, nil
}

func (s *Service) runReplacementNewPhase(ctx context.Context, rec *superbotGoalRecord, ticket *domain.TicketTargetShape, repl *superbotReplacement) (bool, string) {
	goalID := rec.Goal.GoalID
	seq := repl.ReplaceSeq
	nodeID := repl.NewNodeID
	specID := ticket.WorkspaceSpec.SpecID
	roots := ticketRepoIDs(ticket)
	cmdID := func(suffix string) string { return superbot.ReplaceCommandID(goalID, seq, suffix) }
	kind := func(base string) string { return "replace_" + base }
	if nodeID == "" || repl.NewAgent == "" || repl.NewModelLabel == "" {
		return false, domain.CodeInvalidState
	}
	// Resolve.
	resolveID := cmdID("resolve")
	if act, err := s.loadAction(resolveID); err != nil {
		return false, domain.CodeInternal
	} else if act == nil {
		specBytes, e := domain.EncodeWorkspaceSpec(ticket.WorkspaceSpec)
		if e != nil {
			return false, domain.CodeInvalidPayload
		}
		_, err := s.ensureAction(ctx, goalID, superbotActionSpec{
			CommandID: resolveID, CommandType: domain.CommandTypeWorkspaceResolve, NodeID: nodeID,
			Payload: domain.EncodeWorkspaceResolvePayload(domain.WorkspaceResolvePayload{Spec: specBytes, AttemptID: repl.NewAttemptID}),
			Window:  s.sbCmdTimeout + time.Minute,
			Meta:    superbotActionMeta{Kind: kind("resolve"), ReplaceSeq: seq, TicketID: rec.Goal.TicketID, AttemptID: repl.NewAttemptID, SpecID: specID, Agent: repl.NewAgent, ModelLabel: repl.NewModelLabel},
		})
		if err != nil {
			return false, superbotExecCode(err)
		}
	}
	rout, err := s.driveAction(ctx, resolveID, s.sbCmdTimeout)
	if err != nil {
		return false, superbotExecCode(err)
	}
	if rout.Status != "completed" || rout.Result == nil || len(rout.Result.WorktreeIDs) != len(roots) {
		code := firstNonEmpty(rout.Code, domain.CodeWorktreeConflict)
		if rout.Status == "pending" {
			code = firstNonEmpty(rout.Code, domain.CodeSuperBotTimeout)
		}
		return false, code
	}
	// Start.
	startID := cmdID("start")
	if act, err := s.loadAction(startID); err != nil {
		return false, domain.CodeInternal
	} else if act == nil {
		scenario := attemptScenario(specID, repl.NewAttemptID, ticketPrimaryRepoID(ticket))
		workspaceRef := requestedWorkspaceRef(goalID, specID, repl.NewAttemptID)
		gen := uint64(rec.Generation)
		if gen == 0 {
			gen = 1
		}
		prevVersion := uint64(0)
		if rec.Goal.ExecutorSelection != nil {
			prevVersion = rec.Goal.ExecutorSelection.Version
		}
		sel := &superbot.ExecutorSelection{
			Version:                     prevVersion + 1,
			NodeID:                      nodeID,
			MachineLabel:                superbot.MachineLabelForNode(rec.Goal.ResolvedAllowedNodes, nodeID),
			Agent:                       repl.NewAgent,
			AgentLabel:                  repl.NewAgent,
			ModelLabel:                  repl.NewModelLabel,
			ModelDisplayName:            firstNonEmpty(rec.ReplaceModelDisplayName, repl.NewModelLabel),
			Source:                      superbot.SelectionSourceUser,
			Reason:                      "用户确认替换后由节点确认",
			RequestedWorkspaceRef:       workspaceRef,
			ExpectedWorkspaceGeneration: gen,
		}
		if row, driverID, ok := superbot.MatrixDriverForAgent(repl.NewAgent); ok {
			sel.DriverID = driverID
			sel.Reason = superbot.CapabilityReasonForDriver(row)
		}
		scenario = superbotDispatchScenario(scenario, sel)
		_, err := s.ensureAction(ctx, goalID, superbotActionSpec{
			CommandID: startID, CommandType: domain.CommandTypeSessionStart, NodeID: nodeID,
			Payload: domain.EncodeSessionStartPayload(domain.SessionStartPayload{
				Adapter: repl.NewAgent, Scenario: scenario,
				ExecutorAgent: repl.NewAgent, ExecutorModelLabel: sel.ModelLabel, ExecutorDriverID: sel.DriverID,
			}),
			Window: s.sbCmdTimeout + time.Minute,
			Meta:   superbotActionMeta{Kind: kind("start"), ReplaceSeq: seq, TicketID: rec.Goal.TicketID, AttemptID: repl.NewAttemptID, SpecID: specID, Agent: repl.NewAgent, ModelLabel: repl.NewModelLabel},
		})
		if err != nil {
			return false, superbotExecCode(err)
		}
	}
	sout, err := s.driveAction(ctx, startID, s.sbCmdTimeout)
	if err != nil {
		return false, superbotExecCode(err)
	}
	if sout.Status != "completed" {
		return false, firstNonEmpty(sout.Code, domain.CodeSessionReplaceFailed)
	}
	if sout.Result == nil || sout.Result.SessionID == "" || sout.Result.State != domain.IncarnationRunning {
		return false, domain.CodeAgentProtocolError
	}
	if sout.Result.ModelLabel != repl.NewModelLabel {
		return false, domain.CodeModelLabelMismatch
	}
	newSessionID := sout.Result.SessionID
	// Leases in repo order.
	var leases []sbLeaseAcquired
	for i, repoID := range roots {
		ord := i + 1
		leaseID := cmdID("lease:" + strconv.Itoa(ord))
		if act, err := s.loadAction(leaseID); err != nil {
			return false, domain.CodeInternal
		} else if act == nil {
			_, err := s.ensureAction(ctx, goalID, superbotActionSpec{
				CommandID: leaseID, CommandType: domain.CommandTypeWorkspaceLeaseAcquire, NodeID: nodeID, TargetSessionID: newSessionID,
				Payload: domain.EncodeWorkspaceLeaseAcquirePayload(domain.WorkspaceLeaseAcquirePayload{SpecID: specID, AttemptID: repl.NewAttemptID, RepoID: repoID, SessionID: newSessionID}),
				Window:  s.sbCmdTimeout + time.Minute,
				Meta:    superbotActionMeta{Kind: kind("lease"), ReplaceSeq: seq, TicketID: rec.Goal.TicketID, AttemptID: repl.NewAttemptID, SpecID: specID, RepoID: repoID, RepoOrdinal: ord, TargetSessionID: newSessionID, Agent: repl.NewAgent, ModelLabel: repl.NewModelLabel},
			})
			if err != nil {
				return false, superbotExecCode(err)
			}
		}
		lout, err := s.driveAction(ctx, leaseID, s.sbCmdTimeout)
		if err != nil {
			return false, superbotExecCode(err)
		}
		if lout.Status != "completed" || lout.Result == nil || lout.Result.LeaseID == "" {
			return false, firstNonEmpty(lout.Code, domain.CodeSessionReplaceFailed)
		}
		leases = append(leases, sbLeaseAcquired{Ordinal: ord, RepoID: repoID, LeaseID: lout.Result.LeaseID, Epoch: lout.Result.LeaseEpoch, WorktreeID: lout.Result.WorktreeID})
	}
	// Prompt.
	promptID := cmdID("prompt")
	if act, err := s.loadAction(promptID); err != nil {
		return false, domain.CodeInternal
	} else if act == nil {
		_, err := s.ensureAction(ctx, goalID, superbotActionSpec{
			CommandID: promptID, CommandType: domain.CommandTypeSessionSend, NodeID: nodeID, TargetSessionID: newSessionID,
			Payload: domain.EncodeSessionSendPromptPayload(domain.SessionSendPromptPayload{Text: superbot.GoalTargetPrompt(rec.Goal, ticket)}),
			Window:  s.sbPromptTimeout + time.Minute,
			Meta:    superbotActionMeta{Kind: kind("prompt"), ReplaceSeq: seq, TicketID: rec.Goal.TicketID, AttemptID: repl.NewAttemptID, TurnOrdinal: 1, TargetSessionID: newSessionID, Agent: repl.NewAgent, ModelLabel: repl.NewModelLabel},
		})
		if err != nil {
			return false, superbotExecCode(err)
		}
	}
	pout, err := s.driveAction(ctx, promptID, s.sbPromptTimeout)
	if err != nil {
		code := superbotExecCode(err)
		if code == "" || code == domain.CodeInternal {
			code = domain.CodeSuperBotTimeout
		}
		return false, code
	}
	if pout.Status != "completed" || pout.Result == nil {
		code := firstNonEmpty(pout.Code, domain.CodeSessionReplaceFailed)
		if pout.Status == "pending" {
			code = firstNonEmpty(pout.Code, domain.CodeSuperBotTimeout)
		}
		return false, code
	}
	waitingNormal := pout.Result.State == domain.IncarnationWaitingInput
	waitingApproval := pout.Result.State == domain.IncarnationWaitingApproval || pout.Result.ApprovalID != ""
	if !waitingNormal && !waitingApproval {
		return false, domain.CodeAgentProtocolError
	}
	// New lease checkpoints with authoritative session cursor.
	exec := s.superbotExecutor()
	if exec == nil {
		return false, domain.CodeSuperBotExecutorUnavail
	}
	sp, err := s.superbotSpaceRow()
	if err != nil || sp == nil {
		return false, domain.CodeInternal
	}
	cctx, cancel := context.WithTimeout(ctx, s.sbCmdTimeout)
	cursor, err := exec.GetSessionCursor(cctx, sp.SpaceID, nodeID, newSessionID)
	cancel()
	if err != nil {
		if de, ok := domain.AsError(err); ok {
			return false, de.Code
		}
		return false, domain.CodeAgentProtocolError
	}
	if !validSessionCursor(cursor, newSessionID) {
		return false, domain.CodeAgentProtocolError
	}
	var cpIDs []string
	for _, l := range leases {
		cpID := cmdID("cp-new:" + strconv.Itoa(l.Ordinal))
		if act, err := s.loadAction(cpID); err != nil {
			return false, domain.CodeInternal
		} else if act == nil {
			_, err := s.ensureAction(ctx, goalID, superbotActionSpec{
				CommandID: cpID, CommandType: domain.CommandTypeWorkspaceCheckpoint, NodeID: nodeID, TargetSessionID: newSessionID,
				Payload: domain.EncodeWorkspaceCheckpointPayload(domain.WorkspaceCheckpointPayload{LeaseID: l.LeaseID, ExpectedEpoch: l.Epoch, EventCursor: cursor}),
				Window:  s.sbCmdTimeout + time.Minute,
				Meta:    superbotActionMeta{Kind: "replace_cp_new", ReplaceSeq: seq, TicketID: rec.Goal.TicketID, AttemptID: repl.NewAttemptID, RepoID: l.RepoID, RepoOrdinal: l.Ordinal, TurnOrdinal: 1, LeaseID: l.LeaseID, ExpectedEpoch: l.Epoch, EventCursor: cursor, TargetSessionID: newSessionID},
			})
			if err != nil {
				return false, superbotExecCode(err)
			}
		}
		cout, err := s.driveAction(ctx, cpID, s.sbCmdTimeout)
		if err != nil {
			return false, superbotExecCode(err)
		}
		if cout.Status != "completed" || cout.Result == nil || cout.Result.CheckpointID == "" {
			return false, firstNonEmpty(cout.Code, domain.CodeAgentProtocolError)
		}
		cpIDs = append(cpIDs, cout.Result.CheckpointID)
	}
	leaseIDs := make([]string, 0, len(leases))
	for _, l := range leases {
		leaseIDs = append(leaseIDs, l.LeaseID)
	}
	approvalID := ""
	if waitingApproval {
		approvalID = pout.Result.ApprovalID
	}
	now := domain.NowMillis(s.clock)
	moved := false
	err = s.runOp(ctx, "superbot.session.replace.new_ready", func(tx *sql.Tx) (bool, *domain.Error, error) {
		cur, e := loadReplacementTX(ctx, tx, goalID, seq)
		if e != nil || cur == nil {
			return false, nil, e
		}
		if cur.Status != superbot.ReplacementStatusInProgress || cur.Phase != superbot.PhaseNewStarting {
			return false, nil, nil
		}
		cur.Phase = superbot.PhaseNewReady
		cur.NewSessionID = newSessionID
		cur.WorkspaceResolutionRef = specID + "/" + repl.NewAttemptID
		cur.NewLeaseRefs = leaseIDs
		cur.NewCheckpointRefs = cpIDs
		cur.ApprovalID = approvalID
		cur.UpdatedAt = now
		if e := saveReplacementTX(ctx, tx, cur, now); e != nil {
			return false, nil, e
		}
		moved = true
		return true, nil, nil
	})
	if err != nil {
		return false, domain.CodeInternal
	}
	_ = moved
	return true, ""
}

func (s *Service) runReplacementStopOldPhase(ctx context.Context, rec *superbotGoalRecord, repl *superbotReplacement) (bool, string, error) {
	goalID := rec.Goal.GoalID
	exec := s.superbotExecutor()
	if exec == nil {
		return false, domain.CodeSuperBotExecutorUnavail, nil
	}
	sp, err := s.superbotSpaceRow()
	if err != nil || sp == nil {
		return false, domain.CodeInternal, nil
	}
	sess, gerr := exec.GetSession(ctx, sp.SpaceID, repl.FromNodeID, repl.FromSessionID)
	stopped := false
	if gerr == nil && sess != nil {
		switch sess.State {
		case domain.IncarnationExited, domain.IncarnationFailed:
			stopped = true
		}
	} else if gerr != nil {
		if de, ok := domain.AsError(gerr); ok && de.Code == domain.CodeNotFound {
			stopped = true
		} else {
			return false, superbotExecCode(gerr), nil
		}
	} else if sess == nil {
		stopped = true
	}
	if !stopped {
		if repl.Phase == superbot.PhaseNewReady {
			if err := s.runOp(ctx, "superbot.session.replace.old_stopping", func(tx *sql.Tx) (bool, *domain.Error, error) {
				cur, e := loadReplacementTX(ctx, tx, goalID, repl.ReplaceSeq)
				if e != nil || cur == nil {
					return false, nil, e
				}
				if cur.Status == superbot.ReplacementStatusInProgress && cur.Phase == superbot.PhaseNewReady {
					cur.Phase = superbot.PhaseOldStopping
					cur.UpdatedAt = domain.NowMillis(s.clock)
					if e := saveReplacementTX(ctx, tx, cur, cur.UpdatedAt); e != nil {
						return false, nil, e
					}
				}
				return true, nil, nil
			}); err != nil {
				return false, "", err
			}
		}
		stopID := superbot.ReplaceCommandID(goalID, repl.ReplaceSeq, "stop-old")
		if act, err := s.loadAction(stopID); err != nil {
			return false, "", err
		} else if act == nil {
			if _, err := s.ensureAction(ctx, goalID, superbotActionSpec{
				CommandID: stopID, CommandType: domain.CommandTypeSessionStop, NodeID: repl.FromNodeID, TargetSessionID: repl.FromSessionID,
				Payload: domain.EncodeSessionStopPayload(domain.SessionStopPayload{Reason: "replaced"}), Window: s.sbCmdTimeout + time.Minute,
				Meta: superbotActionMeta{Kind: "replace_stop_old", ReplaceSeq: repl.ReplaceSeq, TicketID: rec.Goal.TicketID, AttemptID: repl.FromAttemptID, TargetSessionID: repl.FromSessionID, Agent: rec.Goal.SelectedAgent, ModelLabel: rec.Goal.SelectedModelLabel},
			}); err != nil {
				return false, superbotExecCode(err), nil
			}
		}
		out, derr := s.driveAction(ctx, stopID, s.sbCmdTimeout)
		if derr != nil {
			return false, superbotExecCode(derr), nil
		}
		if out.Status == "pending" {
			// A stop-old that never reaches an authoritative terminal result within
			// the bounded wait fails before committing and keeps the old session.
			return false, firstNonEmpty(out.Code, domain.CodeSuperBotTimeout), nil
		}
		if out.Status == "failed" {
			// rejected invalid_state or not_found: confirm authority via GetSession.
			if out.Code == domain.CodeInvalidState || out.Code == domain.CodeNotFound {
				s2, e2 := exec.GetSession(ctx, sp.SpaceID, repl.FromNodeID, repl.FromSessionID)
				if e2 == nil && s2 != nil && (s2.State == domain.IncarnationExited || s2.State == domain.IncarnationFailed) {
					stopped = true
				} else if e2 != nil {
					if de, ok := domain.AsError(e2); ok && de.Code == domain.CodeNotFound {
						stopped = true
					}
				}
				if stopped {
					return true, "", nil
				}
			}
			return false, firstNonEmpty(out.Code, domain.CodeSessionReplaceFailed), nil
		}
		s2, e2 := exec.GetSession(ctx, sp.SpaceID, repl.FromNodeID, repl.FromSessionID)
		if e2 == nil && s2 != nil && (s2.State == domain.IncarnationExited || s2.State == domain.IncarnationFailed) {
			stopped = true
		} else if e2 != nil {
			if de, ok := domain.AsError(e2); ok && de.Code == domain.CodeNotFound {
				stopped = true
			} else {
				return false, superbotExecCode(e2), nil
			}
		} else if s2 == nil {
			stopped = true
		}
		if !stopped {
			return false, domain.CodeSessionReplaceFailed, nil
		}
	}
	return true, "", nil
}

func (s *Service) failReplacement(ctx context.Context, rec *superbotGoalRecord, repl *superbotReplacement, code string) error {
	goalID := rec.Goal.GoalID
	now := domain.NowMillis(s.clock)
	if err := s.runOp(ctx, "superbot.session.replace.failed", func(tx *sql.Tx) (bool, *domain.Error, error) {
		cur, e := loadReplacementTX(ctx, tx, goalID, repl.ReplaceSeq)
		if e != nil || cur == nil {
			return false, nil, e
		}
		if cur.Status != superbot.ReplacementStatusInProgress || cur.Phase == superbot.PhaseCommitting || cur.Phase == superbot.PhaseCommitted {
			return false, nil, nil
		}
		gcur, e := loadGoalTX(ctx, tx, goalID)
		if e != nil || gcur == nil {
			return false, nil, e
		}
		cur.Phase = superbot.PhaseFailed
		cur.FailureCode = code
		cur.UpdatedAt = now
		if e := saveReplacementTX(ctx, tx, cur, now); e != nil {
			return false, nil, e
		}
		if _, _, e := appendSuperbotMessageTx(ctx, tx, gcur, s.spaceLabelTX(ctx, tx), superbot.ReminderReplaceFailed, code, gcur.Goal.TicketID, "", "", now); e != nil {
			return false, nil, e
		}
		if e := s.appendSuperbotAutoAuditTX(ctx, tx, goalID, "superbot.session.replace.failed", cur.CommandID, map[string]any{
			"goal_id": goalID, "replace_seq": cur.ReplaceSeq, "failure_code": code,
		}, code, now); e != nil {
			return false, nil, e
		}
		return true, nil, nil
	}); err != nil {
		return err
	}
	done := s.reconcileReplacementCleanup(ctx, rec, repl)
	if done {
		_ = s.runOp(ctx, "superbot.session.replace.failed_cleanup", func(tx *sql.Tx) (bool, *domain.Error, error) {
			cur, e := loadReplacementTX(ctx, tx, goalID, repl.ReplaceSeq)
			if e != nil || cur == nil {
				return false, nil, e
			}
			if cur.Status == superbot.ReplacementStatusInProgress && cur.Phase == superbot.PhaseFailed {
				cur.Status = superbot.ReplacementStatusFailed
				cur.UpdatedAt = domain.NowMillis(s.clock)
				if e := saveReplacementTX(ctx, tx, cur, cur.UpdatedAt); e != nil {
					return false, nil, e
				}
			}
			return true, nil, nil
		})
	} else {
		s.scheduleSuperbotReconcile(goalID)
	}
	if superbot.IsWorkspaceDriftCode(code) {
		_ = s.pauseGoalWith(ctx, goalID, code, nil)
	}
	return domain.Err(code)
}

func sortLeaseAcquired(in []sbLeaseAcquired) {
	for i := 1; i < len(in); i++ {
		for j := i; j > 0 && in[j].Ordinal < in[j-1].Ordinal; j-- {
			in[j], in[j-1] = in[j-1], in[j]
		}
	}
}

func (s *Service) replacementCleanupSessionID(ctx context.Context, rec *superbotGoalRecord, repl *superbotReplacement) string {
	goalID := rec.Goal.GoalID
	seq := repl.ReplaceSeq
	sessionID := repl.NewSessionID
	if sessionID == "" {
		if act, err := s.loadAction(superbot.ReplaceCommandID(goalID, seq, "start")); err == nil {
			sessionID = actionSessionIDForCleanup(act)
		}
	}
	if sessionID == "" {
		if act, err := s.loadAction(superbot.ReplaceCommandID(goalID, seq, "prompt")); err == nil && act != nil {
			sessionID = act.Meta.TargetSessionID
		}
	}
	return sessionID
}

// reconcileReplacementStart resolves a start-new action whose outcome is still
// unknown so cleanup never reports authoritative completion while a new session
// may still appear at the node.
func (s *Service) reconcileReplacementStart(ctx context.Context, goalID string, seq int) bool {
	startID := superbot.ReplaceCommandID(goalID, seq, "start")
	act, err := s.loadAction(startID)
	if err != nil {
		return false
	}
	if act == nil {
		return true
	}
	if act.State != superbot.ActionStateCompleted && act.State != superbot.ActionStateFailed {
		timeout := s.sbCmdTimeout
		if timeout <= 0 || timeout > 5*time.Second {
			timeout = 5 * time.Second
		}
		cctx, cancel := context.WithTimeout(ctx, timeout)
		_, _ = s.driveAction(cctx, startID, timeout)
		cancel()
		act, err = s.loadAction(startID)
		if err != nil || act == nil {
			return false
		}
	}
	if act.State != superbot.ActionStateCompleted && act.State != superbot.ActionStateFailed {
		return false
	}
	if act.State == superbot.ActionStateCompleted && actionSessionIDForCleanup(act) == "" {
		return false
	}
	return true
}

func (s *Service) replacementSessionStopped(ctx context.Context, nodeID, sessionID string) bool {
	if nodeID == "" || sessionID == "" {
		return false
	}
	exec := s.superbotExecutor()
	if exec == nil {
		return false
	}
	sp, err := s.superbotSpaceRow()
	if err != nil || sp == nil {
		return false
	}
	cctx, cancel := context.WithTimeout(ctx, 5*time.Second)
	sess, gerr := exec.GetSession(cctx, sp.SpaceID, nodeID, sessionID)
	cancel()
	if gerr != nil {
		if de, ok := domain.AsError(gerr); ok && de.Code == domain.CodeNotFound {
			return true
		}
		return false
	}
	if sess == nil {
		return true
	}
	return sess.State == domain.IncarnationExited || sess.State == domain.IncarnationFailed
}

func replacementCleanupFailedAuthority(code string) bool {
	switch code {
	case domain.CodeDirtyWorkspace, domain.CodeStaleLease, domain.CodeLeaseNotActive,
		domain.CodeInvalidState, domain.CodeNotFound, domain.CodeUnsafeWorkspacePath:
		return true
	}
	return false
}

func (s *Service) ensureReplacementStopNewAction(ctx context.Context, rec *superbotGoalRecord, repl *superbotReplacement, sessionID, actionID string) error {
	_, err := s.ensureAction(ctx, rec.Goal.GoalID, superbotActionSpec{
		CommandID: actionID, CommandType: domain.CommandTypeSessionStop, NodeID: repl.NewNodeID, TargetSessionID: sessionID,
		Payload: domain.EncodeSessionStopPayload(domain.SessionStopPayload{Reason: "replace_failed"}), Window: s.sbCmdTimeout + time.Minute,
		Meta: superbotActionMeta{Kind: "replace_stop_new", ReplaceSeq: repl.ReplaceSeq, TicketID: rec.Goal.TicketID, AttemptID: repl.NewAttemptID, TargetSessionID: sessionID, Agent: repl.NewAgent, ModelLabel: repl.NewModelLabel},
	})
	return err
}

func (s *Service) reconcileReplacementStopNew(ctx context.Context, rec *superbotGoalRecord, repl *superbotReplacement, sessionID string) bool {
	if sessionID == "" {
		return true
	}
	goalID := rec.Goal.GoalID
	seq := repl.ReplaceSeq
	for pass := 0; pass < 2; pass++ {
		acts, err := s.listActions(goalID, seq)
		if err != nil {
			return false
		}
		var stops []*superbotActionRecord
		for _, a := range acts {
			if a != nil && a.Kind == "replace_stop_new" {
				stops = append(stops, a)
			}
		}
		if len(stops) == 0 {
			if err := s.ensureReplacementStopNewAction(ctx, rec, repl, sessionID, superbot.ReplaceCommandID(goalID, seq, "stop-new")); err != nil {
				return false
			}
			continue
		}
		drove := false
		for _, a := range stops {
			if a.State == superbot.ActionStatePrepared || a.State == superbot.ActionStatePending {
				timeout := 5 * time.Second
				if s.sbCmdTimeout > 0 && s.sbCmdTimeout < timeout {
					timeout = s.sbCmdTimeout
				}
				cctx, cancel := context.WithTimeout(ctx, timeout)
				_, _ = s.driveAction(cctx, a.ActionID, timeout)
				cancel()
				drove = true
			}
		}
		if drove {
			acts, err = s.listActions(goalID, seq)
			if err != nil {
				return false
			}
			stops = stops[:0]
			for _, a := range acts {
				if a != nil && a.Kind == "replace_stop_new" {
					stops = append(stops, a)
				}
			}
			for _, a := range stops {
				if a.State == superbot.ActionStatePrepared || a.State == superbot.ActionStatePending {
					return false
				}
			}
		}
		if s.replacementSessionStopped(ctx, repl.NewNodeID, sessionID) {
			return true
		}
		last := lastScopeAction(stops)
		if last == nil || !s.cleanupRetryAllowed(last) {
			return false
		}
		nextID := superbot.ReplaceCommandID(goalID, seq, "stop-new:r"+strconv.Itoa(len(stops)))
		if err := s.ensureReplacementStopNewAction(ctx, rec, repl, sessionID, nextID); err != nil {
			return false
		}
	}
	return false
}

// reconcileReplacementCleanup drives the deterministic stop-new/release-new/
// cleanup-new actions for a failed replacement, reconciling any pending action
// with its original envelope and authority read. It reports whether cleanup is
// authoritatively finished; unresolved actions keep the replacement in_progress.
func (s *Service) reconcileReplacementCleanup(ctx context.Context, rec *superbotGoalRecord, repl *superbotReplacement) bool {
	goalID := rec.Goal.GoalID
	seq := repl.ReplaceSeq
	if !s.reconcileReplacementStart(ctx, goalID, seq) {
		return false
	}
	sessionID := s.replacementCleanupSessionID(ctx, rec, repl)
	complete := true
	if !s.reconcileReplacementStopNew(ctx, rec, repl, sessionID) {
		complete = false
	}
	sc := sbLeaseCleanupScope{
		GoalID: goalID, TicketID: rec.Goal.TicketID, AttemptID: repl.NewAttemptID, ReplaceSeq: seq,
		NodeID: repl.NewNodeID, SessionID: sessionID,
		AcquireKind: "replace_lease", ReleaseKind: "replace_release_new", CleanupKind: "replace_cleanup_new",
		ReleaseReason: "failed", ReleasePrefix: "release-new:", CleanupPrefix: "cleanup-new:",
		CommandID: func(suffix string) string { return superbot.ReplaceCommandID(goalID, seq, suffix) },
	}
	if !s.reconcileLeaseCleanup(ctx, sc) {
		complete = false
	}
	return complete
}

func (s *Service) runReplacementCommitPhase(ctx context.Context, rec *superbotGoalRecord, ticket *domain.TicketTargetShape, repl *superbotReplacement) (bool, error) {
	goalID := rec.Goal.GoalID
	seq := repl.ReplaceSeq
	// Phase 3 old lease checkpoint/release/cleanup best-effort.
	oldLeases := s.oldLeaseInfos(ctx, rec, repl)
	s.bestEffortOldLeases(ctx, rec, repl, oldLeases)
	now := domain.NowMillis(s.clock)
	committed := false
	err := s.runOp(ctx, "superbot.session.replaced", func(tx *sql.Tx) (bool, *domain.Error, error) {
		curRepl, e := loadReplacementTX(ctx, tx, goalID, seq)
		if e != nil || curRepl == nil {
			return false, nil, e
		}
		if curRepl.Status == superbot.ReplacementStatusCommitted {
			committed = true
			return false, nil, nil
		}
		if curRepl.Status != superbot.ReplacementStatusInProgress || curRepl.Phase != superbot.PhaseCommitting {
			return false, nil, nil
		}
		curGoal, e := loadGoalTX(ctx, tx, goalID)
		if e != nil || curGoal == nil {
			return false, nil, e
		}
		if curGoal.Goal.ReplaceSeq != seq {
			return false, nil, domain.Err(domain.CodeInvalidState)
		}
		// New attempt created queued with Slice then queued->running.
		na, e := loadAttemptTX(ctx, tx, curRepl.NewAttemptID)
		if e != nil {
			return false, nil, e
		}
		if na == nil {
			var slice domain.AttemptSlice
			if len(ticket.Milestones) > 0 {
				slice = domain.AttemptSlice{MilestoneID: ticket.Milestones[0].MilestoneID, Description: ticket.Milestones[0].Text}
			}
			na = &domain.AttemptShape{
				AttemptID: curRepl.NewAttemptID, TicketID: ticket.TicketID, Creator: "superbot", Reason: "superbot_session_replace",
				Slice: slice, NodeID: curRepl.NewNodeID, Agent: curRepl.NewAgent,
				Budget: ticket.Budget, Deadline: ticket.Deadline, State: domain.AttemptQueued, CreatedAt: now, UpdatedAt: now,
				ChildSessionIDs: []string{}, LeaseRefs: []string{}, CheckpointRefs: []string{}, EvidenceRefs: []string{},
			}
			abody, jerr := jsonMarshal(na)
			if jerr != nil {
				return false, nil, jerr
			}
			if _, e := tx.ExecContext(ctx, `INSERT INTO delivery_attempts(attempt_id, ticket_id, state, body_json, created_at, updated_at)
				VALUES(?,?,?,?,?,?)`, na.AttemptID, ticket.TicketID, na.State, abody, now, now); e != nil {
				return false, nil, e
			}
		}
		if na.State == domain.AttemptQueued {
			if !domain.CanAttemptTransition(na.State, domain.AttemptRunning) {
				return false, nil, domain.Err(domain.CodeIllegalTransition)
			}
			na.State = domain.AttemptRunning
		} else if na.State != domain.AttemptRunning {
			return false, nil, domain.Err(domain.CodeInvalidState)
		}
		na.NodeID = curRepl.NewNodeID
		na.Agent = curRepl.NewAgent
		na.WorkspaceResolutionRef = curRepl.WorkspaceResolutionRef
		na.LeaseRefs = append([]string(nil), curRepl.NewLeaseRefs...)
		na.CheckpointRefs = append([]string(nil), curRepl.NewCheckpointRefs...)
		na.PrimarySessionID = curRepl.NewSessionID
		na.UpdatedAt = now
		if e := saveAttemptTX(ctx, tx, na, now); e != nil {
			return false, nil, e
		}
		oldAttempt, e := loadAttemptTX(ctx, tx, curRepl.FromAttemptID)
		if e != nil {
			return false, nil, e
		}
		if oldAttempt != nil && oldAttempt.State != domain.AttemptCancelled {
			if !domain.CanAttemptTransition(oldAttempt.State, domain.AttemptCancelled) {
				return false, nil, domain.Err(domain.CodeIllegalTransition)
			}
			oldAttempt.State = domain.AttemptCancelled
			oldAttempt.Reason = "replaced"
			oldAttempt.UpdatedAt = now
			if e := saveAttemptTX(ctx, tx, oldAttempt, now); e != nil {
				return false, nil, e
			}
		}
		curGoal.Goal.SelectedNodeID = curRepl.NewNodeID
		curGoal.Goal.SelectedAgent = curRepl.NewAgent
		curGoal.Goal.SelectedModelLabel = curRepl.NewModelLabel
		if curGoal.ReplaceModelDisplayName != "" {
			curGoal.Goal.SelectedModelDisplayName = curGoal.ReplaceModelDisplayName
		} else {
			curGoal.Goal.SelectedModelDisplayName = curRepl.NewModelLabel
		}
		prevVersion := uint64(0)
		if curGoal.Goal.ExecutorSelection != nil {
			prevVersion = curGoal.Goal.ExecutorSelection.Version
		}
		gen := uint64(curGoal.Generation)
		if gen == 0 {
			gen = 1
		}
		sel := &superbot.ExecutorSelection{
			Version:                     prevVersion + 1,
			NodeID:                      curRepl.NewNodeID,
			MachineLabel:                superbot.MachineLabelForNode(curGoal.Goal.ResolvedAllowedNodes, curRepl.NewNodeID),
			Agent:                       curRepl.NewAgent,
			AgentLabel:                  curRepl.NewAgent,
			ModelLabel:                  curRepl.NewModelLabel,
			ModelDisplayName:            curGoal.Goal.SelectedModelDisplayName,
			ConfirmState:                superbot.ConfirmStateActive,
			ConfirmedByNode:             true,
			ConfirmedAt:                 now,
			Reason:                      "用户确认替换后由节点确认",
			Source:                      superbot.SelectionSourceUser,
			RequestedWorkspaceRef:       requestedWorkspaceRef(goalID, curRepl.WorkspaceResolutionRef),
			ExpectedWorkspaceGeneration: gen,
			SelectionKey:                "sel_" + itoaUint64(prevVersion+1),
		}
		if row, driverID, ok := superbot.MatrixDriverForAgent(curRepl.NewAgent); ok {
			sel.DriverID = driverID
			sel.Reason = superbot.CapabilityReasonForDriver(row)
		}
		recordExecutorSelectionTX(curGoal, sel, now)
		curGoal.Goal.AttemptID = curRepl.NewAttemptID
		curGoal.Goal.SessionID = curRepl.NewSessionID
		curGoal.Goal.State = superbot.GoalStateActive
		curGoal.Goal.ReasonCode = ""
		curGoal.ApprovalID = curRepl.ApprovalID
		curGoal.Goal.Version++
		curGoal.Goal.UpdatedAt = now
		// Advance the attempt generation only at the final commit; a failed or
		// in-progress replacement keeps the old attempt generation intact so the
		// active goal loop never prompts the old session through a new slot.
		if curGoal.Generation < 1 {
			curGoal.Generation = 1
		}
		curGoal.Generation++
		curGoal.ProcessedPromptID = superbot.AttemptCommandID(goalID, curRepl.NewAttemptID, curGoal.Generation, "prompt")
		if e := saveGoalTX(ctx, tx, curGoal, now); e != nil {
			return false, nil, e
		}
		if _, _, e := appendSuperbotMessageTx(ctx, tx, curGoal, s.spaceLabelTX(ctx, tx), superbot.ReminderSessionReplaced, "", curGoal.Goal.TicketID, "action:"+superbot.ReplaceCommandID(goalID, seq, "start"), "", now); e != nil {
			return false, nil, e
		}
		waitingApproval := curRepl.ApprovalID != ""
		if !waitingApproval {
			if pact, e := loadActionTX(ctx, tx, superbot.ReplaceCommandID(goalID, seq, "prompt")); e == nil && pact != nil && pact.Result != nil && pact.Result.State == domain.IncarnationWaitingApproval {
				waitingApproval = true
			}
		}
		if waitingApproval {
			promptID := superbot.ReplaceCommandID(goalID, seq, "prompt")
			if _, _, e := appendSuperbotMessageTx(ctx, tx, curGoal, s.spaceLabelTX(ctx, tx), superbot.ReminderApprovalRequired, "", curGoal.Goal.TicketID, "action:"+promptID, promptID, now); e != nil {
				return false, nil, e
			}
		}
		curRepl.Status = superbot.ReplacementStatusCommitted
		curRepl.Phase = superbot.PhaseCommitted
		curRepl.UpdatedAt = now
		if e := saveReplacementTX(ctx, tx, curRepl, now); e != nil {
			return false, nil, e
		}
		if e := s.appendSuperbotAutoAuditTX(ctx, tx, goalID, "superbot.session.replace.committed", curRepl.CommandID, map[string]any{
			"goal_id": goalID, "replace_seq": seq, "attempt_id": curRepl.NewAttemptID, "session_id": curRepl.NewSessionID,
			"node_id": curRepl.NewNodeID, "agent": curRepl.NewAgent, "model": curRepl.NewModelLabel,
		}, "", now); e != nil {
			return false, nil, e
		}
		committed = true
		return true, nil, nil
	})
	if err != nil {
		return false, err
	}
	return committed, nil
}

func (s *Service) oldLeaseInfos(ctx context.Context, rec *superbotGoalRecord, repl *superbotReplacement) []sbLeaseAcquired {
	var out []sbLeaseAcquired
	_ = s.db.WithReadTx(ctx, func(tx *sql.Tx) error {
		rows, err := tx.QueryContext(ctx, `SELECT action_id FROM superbot_actions
			WHERE goal_id=? AND attempt_id=? AND kind IN ('lease','replace_lease') ORDER BY created_at, action_id`, rec.Goal.GoalID, repl.FromAttemptID)
		if err != nil {
			return err
		}
		var ids []string
		for rows.Next() {
			var id string
			if err := rows.Scan(&id); err != nil {
				rows.Close()
				return err
			}
			ids = append(ids, id)
		}
		if err := rows.Err(); err != nil {
			rows.Close()
			return err
		}
		rows.Close()
		for _, id := range ids {
			a, err := loadActionTX(ctx, tx, id)
			if err != nil || a == nil || a.Result == nil || a.Result.LeaseID == "" {
				continue
			}
			out = append(out, sbLeaseAcquired{Ordinal: a.Meta.RepoOrdinal, RepoID: a.Meta.RepoID, LeaseID: a.Result.LeaseID, Epoch: a.Result.LeaseEpoch, WorktreeID: a.Result.WorktreeID})
		}
		return nil
	})
	sortLeaseAcquired(out)
	return out
}

func (s *Service) bestEffortOldLeases(ctx context.Context, rec *superbotGoalRecord, repl *superbotReplacement, leases []sbLeaseAcquired) {
	goalID := rec.Goal.GoalID
	seq := repl.ReplaceSeq
	// Best-effort old lease checkpoint at authoritative old session cursor.
	if len(leases) > 0 && repl.FromSessionID != "" {
		exec := s.superbotExecutor()
		if exec != nil {
			if sp, err := s.superbotSpaceRow(); err == nil && sp != nil {
				cctx, cancel := context.WithTimeout(ctx, 5*time.Second)
				cursor, err := exec.GetSessionCursor(cctx, sp.SpaceID, repl.FromNodeID, repl.FromSessionID)
				cancel()
				if err == nil && validSessionCursor(cursor, repl.FromSessionID) {
					for _, l := range leases {
						cpID := superbot.ReplaceCommandID(goalID, seq, "cp-old:"+strconv.Itoa(l.Ordinal))
						if act, _ := s.loadAction(cpID); act == nil {
							_, _ = s.ensureAction(ctx, goalID, superbotActionSpec{
								CommandID: cpID, CommandType: domain.CommandTypeWorkspaceCheckpoint, NodeID: repl.FromNodeID, TargetSessionID: repl.FromSessionID,
								Payload: domain.EncodeWorkspaceCheckpointPayload(domain.WorkspaceCheckpointPayload{LeaseID: l.LeaseID, ExpectedEpoch: l.Epoch, EventCursor: cursor}),
								Window:  s.sbCmdTimeout + time.Minute,
								Meta:    superbotActionMeta{Kind: "replace_cp_old", ReplaceSeq: seq, TicketID: rec.Goal.TicketID, AttemptID: repl.FromAttemptID, RepoID: l.RepoID, RepoOrdinal: l.Ordinal, TurnOrdinal: 1, LeaseID: l.LeaseID, ExpectedEpoch: l.Epoch, EventCursor: cursor, TargetSessionID: repl.FromSessionID},
							})
						}
						c2, cancel2 := context.WithTimeout(ctx, 3*time.Second)
						_, _ = s.driveAction(c2, cpID, 3*time.Second)
						cancel2()
					}
				}
			}
		}
	}
	for _, l := range leases {
		ord := strconv.Itoa(l.Ordinal)
		s.cleanupLeaseAfterFailure(ctx, goalID, rec, repl.FromAttemptID, 0, seq, repl.FromNodeID, repl.FromSessionID, l, "abandoned",
			superbot.ReplaceCommandID(goalID, seq, "release-old:"+ord),
			superbot.ReplaceCommandID(goalID, seq, "cleanup-old:"+ord),
			"replace_release_old", "replace_cleanup_old",
		)
	}
}

var _ = errors.Is
