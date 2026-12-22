package control

import (
	"context"
	"database/sql"
	"sort"
	"strings"
	"time"

	"github.com/lemonade-app/lemonade/internal/domain"
	"github.com/lemonade-app/lemonade/internal/superbot"
)

type retryPreflight struct {
	Pending          bool
	DraftBlocked     bool
	RequestRecovery  bool
	Err              *domain.Error
	IgnoredActionIDs map[string]bool
}

func retryActionPriority(kind string) int {
	switch kind {
	case "resolve", "replace_resolve":
		return 1
	case "start", "replace_start", "draft_start":
		return 2
	case "lease", "replace_lease":
		return 3
	case "prompt", "replace_prompt", "draft_prompt":
		return 4
	case "checkpoint", "replace_cp_new", "replace_cp_old":
		return 5
	case "stop", "replace_stop_old", "replace_stop_new", "draft_stop":
		return 6
	case "release", "replace_release_old", "replace_release_new":
		return 7
	case "cleanup", "replace_cleanup_old", "replace_cleanup_new":
		return 8
	}
	switch {
	case strings.HasSuffix(kind, ":resolve"):
		return 1
	case strings.HasSuffix(kind, ":start"):
		return 2
	case strings.Contains(kind, ":lease:"):
		return 3
	case strings.Contains(kind, ":prompt"):
		return 4
	case strings.Contains(kind, ":cp:"):
		return 5
	case strings.HasSuffix(kind, ":stop"):
		return 6
	case strings.Contains(kind, ":release"):
		return 7
	case strings.Contains(kind, ":cleanup"):
		return 8
	}
	return 9
}

func retryActionBefore(a, b *superbotActionRecord) bool {
	pa, pb := retryActionPriority(a.Kind), retryActionPriority(b.Kind)
	if pa != pb {
		return pa < pb
	}
	return a.ActionID < b.ActionID
}

func retryPipelineBlocked(failed []*superbotActionRecord, a *superbotActionRecord) bool {
	if retryActionPriority(a.Kind) > 5 {
		return false
	}
	for _, prior := range failed {
		if prior == nil || prior.ActionID == a.ActionID || retryActionPriority(prior.Kind) > 5 {
			continue
		}
		if retryActionBefore(prior, a) {
			return true
		}
	}
	return false
}

func validateRetryPayloadLegality(rec *superbotGoalRecord, p superbot.RetryPayload) *domain.Error {
	if rec.Goal.TicketID == "" {
		switch rec.Goal.ReasonCode {
		case domain.CodeGoalClarificationRequired:
			if !p.AnswerSet || strings.TrimSpace(p.ClarificationAnswer) == "" {
				return domain.Err(domain.CodeGoalClarificationRequired)
			}
			answer := strings.TrimSpace(p.ClarificationAnswer)
			if len(answer) > 2000 {
				return domain.Err(domain.CodeInvalidPayload)
			}
			idx := -1
			for i := len(rec.Goal.Clarifications) - 1; i >= 0; i-- {
				if strings.TrimSpace(rec.Goal.Clarifications[i].Answer) == "" {
					idx = i
					break
				}
			}
			if idx < 0 {
				return domain.Err(domain.CodeGoalClarificationRequired)
			}
		default:
			if p.AnswerSet {
				return domain.Err(domain.CodeInvalidPayload)
			}
		}
		return nil
	}
	if p.AnswerSet {
		return domain.Err(domain.CodeInvalidPayload)
	}
	return nil
}

func retryActionSessionID(act *superbotActionRecord) string {
	if act == nil {
		return ""
	}
	if act.Result != nil && act.Result.SessionID != "" {
		return act.Result.SessionID
	}
	if act.SessionID != "" {
		return act.SessionID
	}
	return act.Meta.TargetSessionID
}

func (s *Service) sessionRunning(ctx context.Context, exec superbot.Executor, nodeID, sessionID string) (bool, error) {
	if exec == nil || nodeID == "" || sessionID == "" {
		return false, nil
	}
	sp, err := s.superbotSpaceRow()
	if err != nil || sp == nil {
		if err == nil {
			err = domain.Err(domain.CodeSpaceNotInitialized)
		}
		return false, err
	}
	snap, err := exec.GetSession(ctx, sp.SpaceID, nodeID, sessionID)
	if err != nil {
		if isNotFoundErr(err) {
			return false, nil
		}
		return false, err
	}
	if snap == nil {
		return false, nil
	}
	switch snap.State {
	case domain.IncarnationExited, domain.IncarnationFailed, "not_found":
		return false, nil
	}
	return true, nil
}

// preflightRetry reconciles unresolved deterministic actions using their
// persisted signed envelopes before a retry transaction decides whether a new
// draft run or Attempt generation is legal. It never invents new command IDs.
func (s *Service) preflightRetry(ctx context.Context, env domain.CommandEnvelope, p superbot.RetryPayload) (*retryPreflight, *domain.Error) {
	rec, err := s.loadGoal(p.GoalID)
	if err != nil {
		return nil, domain.Err(domain.CodeInternal)
	}
	if rec == nil || rec.Goal.State != superbot.GoalStatePaused {
		return nil, nil
	}
	if !s.preflightActorAllowsGoal(ctx, env, rec) {
		return nil, nil
	}
	var repl *superbotReplacement
	_ = s.db.WithReadTx(ctx, func(tx *sql.Tx) error {
		var e error
		repl, e = loadInProgressReplacementTX(ctx, tx, p.GoalID)
		return e
	})
	if repl != nil {
		return nil, nil
	}
	if rec.Goal.TicketID != "" && rec.Goal.SessionID != "" {
		return nil, nil
	}
	if de := validateRetryPayloadLegality(rec, p); de != nil {
		return nil, de
	}
	acts, err := s.listActions(p.GoalID, 0)
	if err != nil {
		return nil, domain.Err(domain.CodeInternal)
	}
	matchPrefix := ""
	if rec.Goal.TicketID == "" {
		matchPrefix = superbot.DraftCommandID(p.GoalID, rec.Goal.DraftRunSeq, "")
	} else if rec.Goal.AttemptID != "" {
		matchPrefix = "sbot:" + p.GoalID + ":" + rec.Goal.AttemptID + ":"
	}
	var pending []*superbotActionRecord
	var failedPipeline []*superbotActionRecord
	for _, a := range acts {
		if a == nil || (matchPrefix != "" && !strings.HasPrefix(a.ActionID, matchPrefix)) {
			continue
		}
		if a.State == superbot.ActionStateFailed && retryActionPriority(a.Kind) <= 5 {
			failedPipeline = append(failedPipeline, a)
		}
		if a.State == superbot.ActionStatePrepared || a.State == superbot.ActionStatePending {
			pending = append(pending, a)
		}
	}
	exec := s.superbotExecutor()
	if len(pending) > 0 && exec == nil {
		return nil, domain.Err(domain.CodeSuperBotExecutorUnavail)
	}
	sort.SliceStable(pending, func(i, j int) bool {
		pi, pj := retryActionPriority(pending[i].Kind), retryActionPriority(pending[j].Kind)
		if pi != pj {
			return pi < pj
		}
		return pending[i].ActionID < pending[j].ActionID
	})
	ignored := map[string]bool{}
	finalize := func(p *retryPreflight, derr *domain.Error) (*retryPreflight, *domain.Error) {
		if p != nil && len(ignored) > 0 {
			p.IgnoredActionIDs = ignored
		}
		return p, derr
	}
	for _, a := range pending {
		if retryPipelineBlocked(failedPipeline, a) {
			ignored[a.ActionID] = true
			continue
		}
		out, derr := s.driveAction(ctx, a.ActionID, s.sbCmdTimeout)
		if derr != nil {
			if de, ok := domain.AsError(derr); ok {
				if superbot.IsWorkspaceDriftCode(de.Code) {
					_ = s.pauseGoalWith(ctx, p.GoalID, de.Code, nil)
				}
				return nil, de
			}
			return nil, domain.Err(domain.CodeSuperBotExecutorUnavail)
		}
		if out == nil || out.Status == "pending" {
			return &retryPreflight{Pending: true}, nil
		}
		if superbot.IsWorkspaceDriftCode(out.Code) {
			_ = s.pauseGoalWith(ctx, p.GoalID, out.Code, nil)
			return nil, domain.Err(out.Code)
		}
		if out.Status == "failed" && retryActionPriority(a.Kind) <= 5 {
			failedPipeline = append(failedPipeline, a)
		}
	}
	if rec.Goal.TicketID == "" {
		// Ensure no draft session from the reconciled run is still running;
		// stop it deterministically before allowing a new draft run.
		acts, err = s.listActions(p.GoalID, 0)
		if err != nil {
			return nil, domain.Err(domain.CodeInternal)
		}
		startID := superbot.DraftCommandID(p.GoalID, rec.Goal.DraftRunSeq, "start")
		stopID := superbot.DraftCommandID(p.GoalID, rec.Goal.DraftRunSeq, "stop")
		var startAct, stopAct *superbotActionRecord
		for _, a := range acts {
			if a == nil {
				continue
			}
			if a.ActionID == startID {
				startAct = a
			}
			if a.ActionID == stopID {
				stopAct = a
			}
		}
		sessionID := rec.DraftSessionID
		if startAct != nil && retryActionSessionID(startAct) != "" {
			sessionID = retryActionSessionID(startAct)
		}
		nodeID := rec.DraftNodeID
		if startAct != nil && startAct.NodeID != "" {
			nodeID = startAct.NodeID
		}
		if nodeID == "" {
			nodeID = rec.Goal.SelectedNodeID
		}
		if sessionID != "" && exec != nil {
			running, serr := s.sessionRunning(ctx, exec, nodeID, sessionID)
			if serr != nil {
				return &retryPreflight{Pending: true}, nil
			}
			if running {
				if stopAct == nil || stopAct.State == superbot.ActionStatePrepared || stopAct.State == superbot.ActionStatePending {
					if stopAct == nil {
						_, e := s.ensureAction(ctx, p.GoalID, superbotActionSpec{
							CommandID: stopID, CommandType: domain.CommandTypeSessionStop, NodeID: nodeID, TargetSessionID: sessionID,
							Payload: domain.EncodeSessionStopPayload(domain.SessionStopPayload{Reason: "draft_turn_done"}),
							Window:  s.sbCmdTimeout + time.Minute,
							Meta:    superbotActionMeta{Kind: "draft_stop", Generation: 1, DraftRunSeq: rec.Goal.DraftRunSeq, TargetSessionID: sessionID},
						})
						if e != nil {
							if de, ok := domain.AsError(e); ok {
								return nil, de
							}
							return nil, domain.Err(domain.CodeSuperBotExecutorUnavail)
						}
					}
					sctx, cancel := context.WithTimeout(ctx, 10*time.Second)
					out, derr := s.driveAction(sctx, stopID, 10*time.Second)
					cancel()
					if derr != nil || out == nil || out.Status == "pending" {
						return &retryPreflight{Pending: true}, nil
					}
				}
				running, serr = s.sessionRunning(ctx, exec, nodeID, sessionID)
				if serr != nil {
					return &retryPreflight{Pending: true}, nil
				}
				if running {
					return &retryPreflight{DraftBlocked: true}, nil
				}
			}
		}
		return finalize(&retryPreflight{}, nil)
	}

	// Ticket exists without session: inspect authoritative start state.
	acts, err = s.listActions(p.GoalID, 0)
	if err != nil {
		return nil, domain.Err(domain.CodeInternal)
	}
	gen := rec.Generation
	if gen < 1 {
		gen = 1
	}
	startID := superbot.AttemptCommandID(p.GoalID, rec.Goal.AttemptID, gen, "start")
	var startAct *superbotActionRecord
	for _, a := range acts {
		if a != nil && a.ActionID == startID {
			startAct = a
			break
		}
	}
	if startAct == nil {
		return finalize(s.reconcileStartupCleanupBeforeRetry(ctx, rec, gen, "", ""))
	}
	sessionID := retryActionSessionID(startAct)
	if sessionID == "" {
		nodeID := startAct.NodeID
		if nodeID == "" {
			nodeID = rec.Goal.SelectedNodeID
		}
		return finalize(s.reconcileStartupCleanupBeforeRetry(ctx, rec, gen, nodeID, ""))
	}
	if exec == nil {
		return nil, domain.Err(domain.CodeSuperBotExecutorUnavail)
	}
	nodeID := startAct.NodeID
	if nodeID == "" {
		nodeID = rec.Goal.SelectedNodeID
	}
	running, serr := s.sessionRunning(ctx, exec, nodeID, sessionID)
	if serr != nil {
		return &retryPreflight{Pending: true}, nil
	}
	if running {
		if startAct.State == superbot.ActionStateCompleted {
			// An interrupted startup with an authoritative running start and
			// session must finish missing leases on the same session. Do not
			// release/clean the leases it is about to reuse.
			return &retryPreflight{RequestRecovery: true}, nil
		}
		// Start did not complete authoritatively yet a session exists; stop it and
		// require authoritative confirmation before any new generation.
		s.bestEffortAttemptStop(ctx, p.GoalID, rec, rec.Goal.AttemptID, gen, nodeID, sessionID, "start_reconcile")
		running, serr = s.sessionRunning(ctx, exec, nodeID, sessionID)
		if serr != nil {
			return &retryPreflight{Pending: true}, nil
		}
		if running {
			return &retryPreflight{DraftBlocked: true}, nil
		}
	}
	return finalize(s.reconcileStartupCleanupBeforeRetry(ctx, rec, gen, nodeID, sessionID))
}

func (s *Service) reconcileStartupCleanupBeforeRetry(ctx context.Context, rec *superbotGoalRecord, generation int, nodeID, sessionID string) (*retryPreflight, *domain.Error) {
	if nodeID == "" {
		nodeID = rec.Goal.SelectedNodeID
	}
	if !s.reconcileStartupLeaseCleanup(ctx, rec, rec.Goal.AttemptID, generation, nodeID, sessionID, "failed") {
		s.scheduleSuperbotReconcile(rec.Goal.GoalID)
		return &retryPreflight{Pending: true}, nil
	}
	return &retryPreflight{}, nil
}
