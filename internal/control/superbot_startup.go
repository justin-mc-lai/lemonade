package control

import (
	"context"
	"database/sql"
	"encoding/json"
	"sort"
	"strconv"
	"strings"
	"time"

	"github.com/lemonade-app/lemonade/internal/domain"
	"github.com/lemonade-app/lemonade/internal/superbot"
)

type sbLeaseAcquired struct {
	Ordinal    int
	RepoID     string
	LeaseID    string
	Epoch      uint64
	WorktreeID string
}

func ticketRepoIDs(t *domain.TicketTargetShape) []string {
	seen := map[string]bool{}
	var out []string
	for _, r := range t.WorkspaceSpec.Roots {
		if !seen[r.RepoID] {
			seen[r.RepoID] = true
			out = append(out, r.RepoID)
		}
	}
	sort.Strings(out)
	return out
}

func ticketPrimaryRepoID(t *domain.TicketTargetShape) string {
	for _, r := range t.WorkspaceSpec.Roots {
		if r.Role == "primary" {
			return r.RepoID
		}
	}
	if len(t.WorkspaceSpec.Roots) > 0 {
		return t.WorkspaceSpec.Roots[0].RepoID
	}
	return ""
}

func (s *Service) loadGoalWithTicketAttempt(ctx context.Context, goalID string) (*superbotGoalRecord, *domain.TicketTargetShape, *domain.AttemptShape, error) {
	var (
		rec     *superbotGoalRecord
		ticket  *domain.TicketTargetShape
		attempt *domain.AttemptShape
	)
	err := s.db.WithReadTx(ctx, func(tx *sql.Tx) error {
		var e error
		rec, e = loadGoalTX(ctx, tx, goalID)
		if e != nil || rec == nil {
			return e
		}
		if rec.Goal.TicketID != "" {
			ticket, e = loadTicketTX(ctx, tx, rec.Goal.TicketID)
			if e != nil {
				return e
			}
		}
		if rec.Goal.AttemptID != "" {
			attempt, e = loadAttemptTX(ctx, tx, rec.Goal.AttemptID)
		}
		return e
	})
	return rec, ticket, attempt, err
}

func (s *Service) stepStarting(ctx context.Context, goalID string) (bool, error) {
	rec, ticket, attempt, err := s.loadGoalWithTicketAttempt(ctx, goalID)
	if err != nil || rec == nil || ticket == nil || attempt == nil {
		return false, err
	}
	if rec.Goal.State != superbot.GoalStateStarting {
		return false, nil
	}
	activated, code, err := s.runAttemptStartup(ctx, rec, ticket, attempt, rec.Generation)
	if err != nil {
		return false, err
	}
	if activated {
		return true, nil
	}
	if code == "" {
		code = domain.CodeSuperBotTimeout
	}
	return false, s.pauseGoalWith(ctx, goalID, code, nil)
}

func (s *Service) stepRecoverStartup(ctx context.Context, goalID string) (bool, error) {
	rec, ticket, attempt, err := s.loadGoalWithTicketAttempt(ctx, goalID)
	if err != nil || rec == nil || ticket == nil || attempt == nil {
		return false, err
	}
	if rec.Goal.State != superbot.GoalStatePaused || rec.Goal.ReasonCode != domain.CodeSuperBotInterrupted ||
		rec.Goal.SessionID != "" || rec.Goal.AttemptID == "" {
		return false, nil
	}
	exec := s.superbotExecutor()
	if exec == nil {
		return false, nil
	}
	sp, err := s.superbotSpaceRow()
	if err != nil {
		return false, err
	}
	if sp == nil {
		return false, nil
	}
	gen := rec.Generation
	if gen < 1 {
		gen = 1
	}
	nodeID := attempt.NodeID
	if nodeID == "" {
		nodeID = rec.Goal.SelectedNodeID
	}
	if nodeID == "" {
		return false, nil
	}
	startID := superbot.AttemptCommandID(goalID, rec.Goal.AttemptID, gen, "start")
	startAct, err := s.loadAction(startID)
	if err != nil {
		return false, err
	}
	if startAct == nil {
		// Recovery never creates a new start action or submits a new envelope.
		return false, nil
	}
	if startAct.State == superbot.ActionStatePrepared || startAct.State == superbot.ActionStatePending {
		// Authority check is read-only: GetCommandResult only, never SubmitCommand.
		qctx, cancel := context.WithTimeout(ctx, 5*time.Second)
		ack, gerr := exec.GetCommandResult(qctx, sp.SpaceID, nodeID, startID)
		cancel()
		if gerr != nil || ack == nil {
			return false, nil
		}
		out := parseSuperbotAck(ack)
		if out.Status == "pending" {
			return false, nil
		}
		if err := s.recordActionOutcome(ctx, startAct, ack); err != nil {
			return false, err
		}
		startAct, err = s.loadAction(startID)
		if err != nil {
			return false, err
		}
		if startAct == nil {
			return false, nil
		}
	}
	if startAct.State != superbot.ActionStateCompleted || startAct.Result == nil {
		return false, nil
	}
	sessionID := startAct.Result.SessionID
	if sessionID == "" || rec.Goal.SelectedModelLabel == "" {
		return false, nil
	}
	sctx, scancel := context.WithTimeout(ctx, 5*time.Second)
	sess, gerr := exec.GetSession(sctx, sp.SpaceID, nodeID, sessionID)
	scancel()
	if gerr != nil || sess == nil || sess.State == "" || (sess.SessionID != "" && sess.SessionID != sessionID) {
		return false, nil
	}
	switch sess.State {
	case domain.IncarnationExited, domain.IncarnationFailed, "not_found":
		return false, nil
	}
	if sess.ModelLabel != rec.Goal.SelectedModelLabel {
		s.bestEffortAttemptStop(ctx, goalID, rec, rec.Goal.AttemptID, gen, nodeID, sessionID, "model_label_mismatch")
		return false, s.pauseGoalWith(ctx, goalID, domain.CodeModelLabelMismatch, nil)
	}
	agent := attempt.Agent
	if agent == "" {
		agent = rec.Goal.SelectedAgent
	}
	if agent == "" {
		return false, nil
	}
	acquired, code, err := s.acquireStartupLeases(ctx, rec, ticket, rec.Goal.AttemptID, gen, nodeID, agent, sessionID)
	if err != nil {
		return false, err
	}
	if code != "" {
		s.bestEffortStartupCleanup(ctx, goalID, rec, rec.Goal.AttemptID, gen, nodeID, sessionID, "failed")
		return false, s.pauseGoalWith(ctx, goalID, code, nil)
	}
	return s.activateAttempt(ctx, rec, ticket, attempt, sessionID, nodeID, agent, acquired, gen)
}

func (s *Service) runAttemptStartup(ctx context.Context, rec *superbotGoalRecord, ticket *domain.TicketTargetShape, attempt *domain.AttemptShape, generation int) (bool, string, error) {
	goalID := rec.Goal.GoalID
	attemptID := rec.Goal.AttemptID
	nodeID := attempt.NodeID
	if nodeID == "" {
		nodeID = rec.Goal.SelectedNodeID
	}
	agent := attempt.Agent
	if agent == "" {
		agent = rec.Goal.SelectedAgent
	}
	if nodeID == "" || agent == "" || rec.Goal.SelectedModelLabel == "" {
		return false, domain.CodeInvalidState, nil
	}
	specID := ticket.WorkspaceSpec.SpecID
	if specID == "" {
		specID = domain.NewID("ws")
	}
	roots := ticketRepoIDs(ticket)
	// Resolve.
	resolveID := superbot.AttemptCommandID(goalID, attemptID, generation, "resolve")
	resolveAct, err := s.loadAction(resolveID)
	if err != nil {
		return false, "", err
	}
	if resolveAct == nil {
		specBytes, e := domain.EncodeWorkspaceSpec(ticket.WorkspaceSpec)
		if e != nil {
			return false, domain.CodeInvalidPayload, nil
		}
		payload := domain.EncodeWorkspaceResolvePayload(domain.WorkspaceResolvePayload{Spec: specBytes, AttemptID: attemptID})
		_, err := s.ensureAction(ctx, goalID, superbotActionSpec{
			CommandID: resolveID, CommandType: domain.CommandTypeWorkspaceResolve, NodeID: nodeID, Payload: payload,
			Window: s.sbCmdTimeout + time.Minute,
			Meta:   superbotActionMeta{Kind: "resolve", Generation: generation, TicketID: rec.Goal.TicketID, AttemptID: attemptID, SpecID: specID, Agent: agent, ModelLabel: rec.Goal.SelectedModelLabel},
		})
		if err != nil {
			return false, superbotExecCode(err), nil
		}
	}
	rout, err := s.driveAction(ctx, resolveID, s.sbCmdTimeout)
	if err != nil {
		return false, superbotExecCode(err), nil
	}
	if rout.Status == "pending" {
		return false, firstNonEmpty(rout.Code, domain.CodeSuperBotTimeout), nil
	}
	if rout.Status == "failed" {
		return false, firstNonEmpty(rout.Code, domain.CodeAgentProtocolError), nil
	}
	if rout.Result == nil || len(rout.Result.WorktreeIDs) != len(roots) {
		return false, domain.CodeWorktreeConflict, nil
	}

	// Start.
	startID := superbot.AttemptCommandID(goalID, attemptID, generation, "start")
	startAct, err := s.loadAction(startID)
	if err != nil {
		return false, "", err
	}
	if startAct == nil {
		workspaceRef := requestedWorkspaceRef(goalID, specID, attemptID)
		sel := s.ensureExecutorSelection(ctx, goalID, superbot.SelectionSourceAuto, workspaceRef, uint64(generation))
		scenario := attemptScenario(specID, attemptID, ticketPrimaryRepoID(ticket))
		driverID, modelLabel := "", rec.Goal.SelectedModelLabel
		if sel != nil {
			scenario = superbotDispatchScenario(scenario, sel)
			driverID = sel.DriverID
			modelLabel = sel.ModelLabel
		}
		payload := domain.EncodeSessionStartPayload(domain.SessionStartPayload{
			Adapter: agent, Scenario: scenario,
			ExecutorAgent: agent, ExecutorModelLabel: modelLabel, ExecutorDriverID: driverID,
		})
		_, err := s.ensureAction(ctx, goalID, superbotActionSpec{
			CommandID: startID, CommandType: domain.CommandTypeSessionStart, NodeID: nodeID, Payload: payload,
			Window: s.sbCmdTimeout + time.Minute,
			Meta:   superbotActionMeta{Kind: "start", Generation: generation, TicketID: rec.Goal.TicketID, AttemptID: attemptID, SpecID: specID, Agent: agent, ModelLabel: modelLabel},
		})
		if err != nil {
			return false, superbotExecCode(err), nil
		}
	}
	sout, err := s.driveAction(ctx, startID, s.sbCmdTimeout)
	if err != nil {
		return false, superbotExecCode(err), nil
	}
	if sout.Status == "pending" {
		return false, firstNonEmpty(sout.Code, domain.CodeSuperBotTimeout), nil
	}
	if sout.Status == "failed" {
		if sout.Result != nil && sout.Result.SessionID != "" {
			s.bestEffortAttemptStop(ctx, goalID, rec, attemptID, generation, nodeID, sout.Result.SessionID, "start_failed")
		}
		return false, firstNonEmpty(sout.Code, domain.CodeAgentProtocolError), nil
	}
	sres := sout.Result
	if sres == nil || sres.SessionID == "" || sres.State != domain.IncarnationRunning {
		if sres != nil && sres.SessionID != "" {
			s.bestEffortAttemptStop(ctx, goalID, rec, attemptID, generation, nodeID, sres.SessionID, "start_invalid")
		}
		return false, domain.CodeAgentProtocolError, nil
	}
	if sres.ModelLabel != rec.Goal.SelectedModelLabel {
		s.bestEffortAttemptStop(ctx, goalID, rec, attemptID, generation, nodeID, sres.SessionID, "model_label_mismatch")
		return false, domain.CodeModelLabelMismatch, nil
	}
	sessionID := sres.SessionID
	acquired, code, err := s.acquireStartupLeases(ctx, rec, ticket, attemptID, generation, nodeID, agent, sessionID)
	if err != nil {
		return false, "", err
	}
	if code != "" {
		s.bestEffortStartupCleanup(ctx, goalID, rec, attemptID, generation, nodeID, sessionID, "failed")
		return false, code, nil
	}
	activated, err := s.activateAttempt(ctx, rec, ticket, attempt, sessionID, nodeID, agent, acquired, generation)
	if err != nil {
		return false, "", err
	}
	return activated, "", nil
}

func (s *Service) acquireStartupLeases(ctx context.Context, rec *superbotGoalRecord, ticket *domain.TicketTargetShape, attemptID string, generation int, nodeID, agent, sessionID string) ([]sbLeaseAcquired, string, error) {
	goalID := rec.Goal.GoalID
	specID := ticket.WorkspaceSpec.SpecID
	if specID == "" {
		specID = domain.NewID("ws")
	}
	roots := ticketRepoIDs(ticket)
	var acquired []sbLeaseAcquired
	for i, repoID := range roots {
		ord := i + 1
		leaseID := superbot.AttemptCommandID(goalID, attemptID, generation, "lease:"+strconv.Itoa(ord))
		act, err := s.loadAction(leaseID)
		if err != nil {
			return nil, "", err
		}
		if act == nil {
			payload := domain.EncodeWorkspaceLeaseAcquirePayload(domain.WorkspaceLeaseAcquirePayload{SpecID: specID, AttemptID: attemptID, RepoID: repoID, SessionID: sessionID})
			_, err := s.ensureAction(ctx, goalID, superbotActionSpec{
				CommandID: leaseID, CommandType: domain.CommandTypeWorkspaceLeaseAcquire, NodeID: nodeID, TargetSessionID: sessionID,
				Payload: payload, Window: s.sbCmdTimeout + time.Minute,
				Meta: superbotActionMeta{Kind: "lease", Generation: generation, TicketID: rec.Goal.TicketID, AttemptID: attemptID, SpecID: specID, RepoID: repoID, RepoOrdinal: ord, TargetSessionID: sessionID, Agent: agent, ModelLabel: rec.Goal.SelectedModelLabel},
			})
			if err != nil {
				return nil, superbotExecCode(err), nil
			}
		}
		lout, err := s.driveAction(ctx, leaseID, s.sbCmdTimeout)
		if err != nil {
			return nil, superbotExecCode(err), nil
		}
		if lout == nil || lout.Status == "pending" {
			code := domain.CodeSuperBotTimeout
			if lout != nil && lout.Code != "" {
				code = lout.Code
			}
			return nil, code, nil
		}
		if lout.Status == "failed" || lout.Result == nil || lout.Result.LeaseID == "" {
			code := domain.CodeAgentProtocolError
			if lout.Code != "" {
				code = lout.Code
			}
			return nil, code, nil
		}
		acquired = append(acquired, sbLeaseAcquired{Ordinal: ord, RepoID: repoID, LeaseID: lout.Result.LeaseID, Epoch: lout.Result.LeaseEpoch, WorktreeID: lout.Result.WorktreeID})
	}
	return acquired, "", nil
}

func superbotExecCode(err error) string {
	if err == nil {
		return ""
	}
	if de, ok := domain.AsError(err); ok {
		return de.Code
	}
	return domain.CodeSuperBotExecutorUnavail
}

func (s *Service) activateAttempt(ctx context.Context, rec *superbotGoalRecord, ticket *domain.TicketTargetShape, attempt *domain.AttemptShape, sessionID, nodeID, agent string, leases []sbLeaseAcquired, generation int) (bool, error) {
	now := domain.NowMillis(s.clock)
	activated := false
	err := s.runOp(ctx, "superbot.goal.session_started", func(tx *sql.Tx) (bool, *domain.Error, error) {
		cur, err := loadGoalTX(ctx, tx, rec.Goal.GoalID)
		if err != nil || cur == nil {
			return false, nil, err
		}
		if cur.Goal.State == superbot.GoalStateActive && cur.Goal.SessionID == sessionID && cur.Goal.AttemptID == attempt.AttemptID {
			activated = true
			return false, nil, nil
		}
		if cur.Goal.AttemptID != attempt.AttemptID || cur.Generation != generation {
			return false, nil, nil
		}
		if cur.Goal.State != superbot.GoalStateStarting && cur.Goal.State != superbot.GoalStatePaused {
			return false, nil, nil
		}
		at, err := loadAttemptTX(ctx, tx, attempt.AttemptID)
		if err != nil || at == nil {
			return false, nil, err
		}
		if at.State == domain.AttemptQueued {
			if !domain.CanAttemptTransition(at.State, domain.AttemptRunning) {
				return false, nil, domain.Err(domain.CodeIllegalTransition)
			}
			at.State = domain.AttemptRunning
		} else if at.State != domain.AttemptRunning {
			return false, nil, nil
		}
		leaseRefs := make([]string, 0, len(leases))
		for _, l := range leases {
			leaseRefs = append(leaseRefs, l.LeaseID)
		}
		at.WorkspaceResolutionRef = ticket.WorkspaceSpec.SpecID + "/" + attempt.AttemptID
		at.LeaseRefs = leaseRefs
		at.PrimarySessionID = sessionID
		at.NodeID = nodeID
		at.Agent = agent
		at.UpdatedAt = now
		if err := saveAttemptTX(ctx, tx, at, now); err != nil {
			return false, nil, err
		}
		cur.Goal.State = superbot.GoalStateActive
		cur.Goal.ReasonCode = ""
		cur.Goal.SessionID = sessionID
		cur.Goal.SelectedNodeID = nodeID
		cur.Goal.SelectedAgent = agent
		cur.Goal.AttemptID = attempt.AttemptID
		cur.Generation = generation
		confirmExecutorSelectionTX(cur, superbot.ConfirmStateActive, true, now)
		cur.Goal.Version++
		cur.ProcessedPromptID = ""
		if err := saveGoalTX(ctx, tx, cur, now); err != nil {
			return false, nil, err
		}
		startID := superbot.AttemptCommandID(cur.Goal.GoalID, attempt.AttemptID, generation, "start")
		if _, _, err := appendSuperbotMessageTx(ctx, tx, cur, s.spaceLabelTX(ctx, tx), superbot.ReminderSessionStarted, "", cur.Goal.TicketID, "action:"+startID, "", now); err != nil {
			return false, nil, err
		}
		if err := s.appendSuperbotAutoAuditTX(ctx, tx, cur.Goal.GoalID, "superbot.goal.session_started", startID, map[string]any{
			"state": cur.Goal.State, "attempt_id": attempt.AttemptID, "generation": generation,
			"session_id": sessionID, "node_id": nodeID, "agent": agent, "model": cur.Goal.SelectedModelLabel,
		}, "", now); err != nil {
			return false, nil, err
		}
		activated = true
		return true, nil, nil
	})
	return activated, err
}

func (s *Service) bestEffortAttemptStop(ctx context.Context, goalID string, rec *superbotGoalRecord, attemptID string, generation int, nodeID, sessionID, reason string) {
	if sessionID == "" || nodeID == "" {
		return
	}
	stopID := superbot.AttemptCommandID(goalID, attemptID, generation, "stop")
	if _, err := s.ensureAction(ctx, goalID, superbotActionSpec{
		CommandID: stopID, CommandType: domain.CommandTypeSessionStop, NodeID: nodeID, TargetSessionID: sessionID,
		Payload: domain.EncodeSessionStopPayload(domain.SessionStopPayload{Reason: reason}), Window: s.sbCmdTimeout + time.Minute,
		Meta: superbotActionMeta{Kind: "stop", Generation: generation, TicketID: rec.Goal.TicketID, AttemptID: attemptID, TargetSessionID: sessionID},
	}); err != nil {
		return
	}
	sctx, cancel := context.WithTimeout(ctx, 5*time.Second)
	defer cancel()
	_, _ = s.driveAction(sctx, stopID, 5*time.Second)
}

func (s *Service) startupLeaseCleanupScope(rec *superbotGoalRecord, attemptID string, generation int, nodeID, sessionID, releaseReason string) sbLeaseCleanupScope {
	goalID := rec.Goal.GoalID
	return sbLeaseCleanupScope{
		GoalID: goalID, TicketID: rec.Goal.TicketID, AttemptID: attemptID, Generation: generation, ReplaceSeq: 0,
		NodeID: nodeID, SessionID: sessionID,
		AcquireKind: "lease", ReleaseKind: "release", CleanupKind: "cleanup",
		ReleaseReason: releaseReason, ReleasePrefix: "release:", CleanupPrefix: "cleanup:",
		CommandID: func(suffix string) string {
			return superbot.AttemptCommandID(goalID, attemptID, generation, suffix)
		},
	}
}

func (s *Service) reconcileStartupLeaseCleanup(ctx context.Context, rec *superbotGoalRecord, attemptID string, generation int, nodeID, sessionID, releaseReason string) bool {
	return s.reconcileLeaseCleanup(ctx, s.startupLeaseCleanupScope(rec, attemptID, generation, nodeID, sessionID, releaseReason))
}

// bestEffortStartupCleanup is the startup failure cleanup path: stop the new
// session, reconcile every lease acquire action (including pending/prepared
// envelopes), release acquired leases, and clean up only leases whose
// authoritative view is released/expired/revoked with the current epoch.
func (s *Service) bestEffortStartupCleanup(ctx context.Context, goalID string, rec *superbotGoalRecord, attemptID string, generation int, nodeID, sessionID, releaseReason string) {
	if sessionID != "" {
		s.bestEffortAttemptStop(ctx, goalID, rec, attemptID, generation, nodeID, sessionID, "start_failed")
	}
	if !s.reconcileStartupLeaseCleanup(ctx, rec, attemptID, generation, nodeID, sessionID, releaseReason) {
		s.scheduleSuperbotReconcile(goalID)
	}
}

func (s *Service) stepPausedStartupCleanup(ctx context.Context, rec *superbotGoalRecord) (bool, error) {
	if rec == nil || rec.Goal.State != superbot.GoalStatePaused || rec.Goal.TicketID == "" || rec.Goal.SessionID != "" || rec.Goal.AttemptID == "" {
		return false, nil
	}
	goalID := rec.Goal.GoalID
	gen := rec.Generation
	if gen < 1 {
		gen = 1
	}
	startAct, err := s.loadAction(superbot.AttemptCommandID(goalID, rec.Goal.AttemptID, gen, "start"))
	if err != nil {
		return false, err
	}
	if startAct == nil {
		return false, nil
	}
	sessionID := actionSessionIDForCleanup(startAct)
	if sessionID == "" {
		return false, nil
	}
	nodeID := startAct.NodeID
	if nodeID == "" {
		nodeID = rec.Goal.SelectedNodeID
	}
	s.bestEffortAttemptStop(ctx, goalID, rec, rec.Goal.AttemptID, gen, nodeID, sessionID, "start_failed")
	if !s.reconcileStartupLeaseCleanup(ctx, rec, rec.Goal.AttemptID, gen, nodeID, sessionID, "failed") {
		s.scheduleSuperbotReconcile(goalID)
	}
	return false, nil
}

func (s *Service) cleanupLeaseAfterFailure(ctx context.Context, goalID string, rec *superbotGoalRecord, attemptID string, generation, replaceSeq int, nodeID, sessionID string, l sbLeaseAcquired, releaseReason, relID, cleanID, releaseKind, cleanupKind string) {
	_, err := s.ensureAction(ctx, goalID, superbotActionSpec{
		CommandID: relID, CommandType: domain.CommandTypeWorkspaceLeaseRelease, NodeID: nodeID, TargetSessionID: sessionID,
		Payload: domain.EncodeWorkspaceLeaseReleasePayload(domain.WorkspaceLeaseReleasePayload{LeaseID: l.LeaseID, ExpectedEpoch: l.Epoch, Reason: releaseReason}),
		Window:  s.sbCmdTimeout + time.Minute,
		Meta:    superbotActionMeta{Kind: releaseKind, Generation: generation, ReplaceSeq: replaceSeq, TicketID: rec.Goal.TicketID, AttemptID: attemptID, RepoID: l.RepoID, RepoOrdinal: l.Ordinal, LeaseID: l.LeaseID, ExpectedEpoch: l.Epoch, TargetSessionID: sessionID, ReleaseReason: releaseReason},
	})
	if err != nil {
		return
	}
	rctx, cancel := context.WithTimeout(ctx, 10*time.Second)
	_, _ = s.driveAction(rctx, relID, 10*time.Second)
	cancel()
	// Authoritative view read; never clean up active/missing leases.
	exec := s.superbotExecutor()
	if exec == nil {
		return
	}
	sp, _ := s.superbotSpaceRow()
	if sp == nil {
		return
	}
	lctx, lcancel := context.WithTimeout(ctx, 5*time.Second)
	view, gerr := exec.GetLease(lctx, sp.SpaceID, nodeID, l.LeaseID)
	lcancel()
	if gerr != nil || view == nil {
		return
	}
	switch view.State {
	case domain.LeaseStateReleased, domain.LeaseStateExpired, domain.LeaseStateRevoked:
	default:
		return
	}
	if view.LeaseID != "" && view.LeaseID != l.LeaseID {
		return
	}
	if view.RepositoryID != l.RepoID || view.AttemptID != attemptID || view.SessionID != sessionID || view.WorktreeID == "" {
		return
	}
	expectedEpoch := view.Epoch
	_, err = s.ensureAction(ctx, goalID, superbotActionSpec{
		CommandID: cleanID, CommandType: domain.CommandTypeWorkspaceCleanup, NodeID: nodeID,
		Payload: domain.EncodeWorkspaceCleanupPayload(domain.WorkspaceCleanupPayload{RepoID: l.RepoID, WorktreeID: view.WorktreeID, LeaseID: l.LeaseID, ExpectedEpoch: expectedEpoch}),
		Window:  s.sbCmdTimeout + time.Minute,
		Meta:    superbotActionMeta{Kind: cleanupKind, Generation: generation, ReplaceSeq: replaceSeq, TicketID: rec.Goal.TicketID, AttemptID: attemptID, RepoID: l.RepoID, RepoOrdinal: l.Ordinal, LeaseID: l.LeaseID, ExpectedEpoch: expectedEpoch, TargetSessionID: sessionID},
	})
	if err != nil {
		return
	}
	cctx, ccancel := context.WithTimeout(ctx, 10*time.Second)
	_, _ = s.driveAction(cctx, cleanID, 10*time.Second)
	ccancel()
}

// ---- active prompt and checkpoint flow ----

func (s *Service) stepActive(ctx context.Context, goalID string) (bool, error) {
	rec, ticket, attempt, err := s.loadGoalWithTicketAttempt(ctx, goalID)
	if err != nil || rec == nil || ticket == nil || attempt == nil {
		return false, err
	}
	if rec.Goal.State != superbot.GoalStateActive || rec.Goal.SessionID == "" || rec.Goal.AttemptID == "" {
		return false, nil
	}
	gen := rec.Generation
	if gen < 1 {
		gen = 1
	}
	promptID := superbot.AttemptCommandID(goalID, rec.Goal.AttemptID, gen, "prompt")
	if rec.ProcessedPromptID == promptID {
		return false, nil
	}
	nodeID := rec.Goal.SelectedNodeID
	if nodeID == "" {
		nodeID = attempt.NodeID
	}
	if _, err := s.loadAction(promptID); err != nil {
		return false, err
	} else {
		act, _ := s.loadAction(promptID)
		if act == nil {
			_, err := s.ensureAction(ctx, goalID, superbotActionSpec{
				CommandID: promptID, CommandType: domain.CommandTypeSessionSend, NodeID: nodeID, TargetSessionID: rec.Goal.SessionID,
				Payload: domain.EncodeSessionSendPromptPayload(domain.SessionSendPromptPayload{Text: superbot.GoalTargetPrompt(rec.Goal, ticket)}),
				Window:  s.sbPromptTimeout + time.Minute,
				Meta:    superbotActionMeta{Kind: "prompt", Generation: gen, TicketID: rec.Goal.TicketID, AttemptID: rec.Goal.AttemptID, TurnOrdinal: 1, TargetSessionID: rec.Goal.SessionID, Agent: rec.Goal.SelectedAgent, ModelLabel: rec.Goal.SelectedModelLabel},
			})
			if err != nil {
				code := superbotExecCode(err)
				return false, s.pauseGoalWith(ctx, goalID, code, func(r *superbotGoalRecord) { r.ProcessedPromptID = promptID })
			}
		}
	}
	pout, err := s.driveAction(ctx, promptID, s.sbPromptTimeout)
	if err != nil {
		code := superbotErrorCode(err)
		if code == "" || code == domain.CodeInternal || strings.Contains(err.Error(), "deadline") {
			code = domain.CodeSuperBotTimeout
		}
		return false, s.processPromptFailure(ctx, rec, nodeID, rec.Goal.AttemptID, gen, rec.Goal.SessionID, promptID, code)
	}
	if pout.Status == "pending" {
		code := firstNonEmpty(pout.Code, domain.CodeSuperBotTimeout)
		return false, s.processPromptFailure(ctx, rec, nodeID, rec.Goal.AttemptID, gen, rec.Goal.SessionID, promptID, code)
	}
	if pout.Status == "failed" {
		code := firstNonEmpty(pout.Code, domain.CodeAgentProtocolError)
		return false, s.processPromptFailure(ctx, rec, nodeID, rec.Goal.AttemptID, gen, rec.Goal.SessionID, promptID, code)
	}
	res := pout.Result
	if res != nil && (res.State == domain.IncarnationWaitingApproval || res.ApprovalID != "") {
		cps, failCode := s.runCheckpoints(ctx, rec, rec.Goal.AttemptID, gen, nodeID, rec.Goal.SessionID, promptID, false)
		if failCode != "" {
			return false, s.pauseGoalWith(ctx, goalID, failCode, func(r *superbotGoalRecord) { r.ProcessedPromptID = promptID })
		}
		now := domain.NowMillis(s.clock)
		err := s.runOp(ctx, "superbot.goal.approval_required", func(tx *sql.Tx) (bool, *domain.Error, error) {
			cur, err := loadGoalTX(ctx, tx, goalID)
			if err != nil || cur == nil {
				return false, nil, err
			}
			if cur.ProcessedPromptID == promptID {
				return false, nil, nil
			}
			at, err := loadAttemptTX(ctx, tx, cur.Goal.AttemptID)
			if err != nil || at == nil {
				return false, nil, err
			}
			at.CheckpointRefs = appendUniqueStrings(at.CheckpointRefs, cps)
			at.UpdatedAt = now
			if err := saveAttemptTX(ctx, tx, at, now); err != nil {
				return false, nil, err
			}
			cur.ApprovalID = res.ApprovalID
			cur.ProcessedPromptID = promptID
			cur.Goal.Version++
			if err := saveGoalTX(ctx, tx, cur, now); err != nil {
				return false, nil, err
			}
			if _, _, err := appendSuperbotMessageTx(ctx, tx, cur, s.spaceLabelTX(ctx, tx), superbot.ReminderApprovalRequired, "", cur.Goal.TicketID, "action:"+promptID, promptID, now); err != nil {
				return false, nil, err
			}
			return true, nil, nil
		})
		return false, err
	}
	if res == nil || res.State != domain.IncarnationWaitingInput {
		return false, s.processPromptFailure(ctx, rec, nodeID, rec.Goal.AttemptID, gen, rec.Goal.SessionID, promptID, domain.CodeAgentProtocolError)
	}
	cps, failCode := s.runCheckpoints(ctx, rec, rec.Goal.AttemptID, gen, nodeID, rec.Goal.SessionID, promptID, false)
	if failCode != "" {
		return false, s.pauseGoalWith(ctx, goalID, failCode, func(r *superbotGoalRecord) { r.ProcessedPromptID = promptID })
	}
	now := domain.NowMillis(s.clock)
	err = s.runOp(ctx, "superbot.goal.prompt_completed", func(tx *sql.Tx) (bool, *domain.Error, error) {
		cur, err := loadGoalTX(ctx, tx, goalID)
		if err != nil || cur == nil {
			return false, nil, err
		}
		if cur.ProcessedPromptID == promptID {
			return false, nil, nil
		}
		at, err := loadAttemptTX(ctx, tx, cur.Goal.AttemptID)
		if err != nil || at == nil {
			return false, nil, err
		}
		at.CheckpointRefs = appendUniqueStrings(at.CheckpointRefs, cps)
		at.UpdatedAt = now
		if err := saveAttemptTX(ctx, tx, at, now); err != nil {
			return false, nil, err
		}
		cur.ProcessedPromptID = promptID
		cur.Goal.Version++
		if err := saveGoalTX(ctx, tx, cur, now); err != nil {
			return false, nil, err
		}
		return true, nil, nil
	})
	return false, err
}

func appendUniqueStrings(dst []string, add []string) []string {
	seen := map[string]bool{}
	for _, s := range dst {
		seen[s] = true
	}
	for _, s := range add {
		if s == "" || seen[s] {
			continue
		}
		seen[s] = true
		dst = append(dst, s)
	}
	return dst
}

func (s *Service) processPromptFailure(ctx context.Context, rec *superbotGoalRecord, nodeID, attemptID string, gen int, sessionID, promptID, code string) error {
	// Checkpoint is attempted best-effort on prompt failure/timeout.
	cps, _ := s.runCheckpoints(ctx, rec, attemptID, gen, nodeID, sessionID, promptID, true)
	if len(cps) > 0 {
		now := domain.NowMillis(s.clock)
		_ = s.runOp(ctx, "superbot.goal.prompt_failed_checkpoint", func(tx *sql.Tx) (bool, *domain.Error, error) {
			at, err := loadAttemptTX(ctx, tx, attemptID)
			if err != nil || at == nil {
				return false, nil, err
			}
			at.CheckpointRefs = appendUniqueStrings(at.CheckpointRefs, cps)
			at.UpdatedAt = now
			return true, nil, saveAttemptTX(ctx, tx, at, now)
		})
	}
	return s.pauseGoalWith(ctx, rec.Goal.GoalID, code, func(r *superbotGoalRecord) { r.ProcessedPromptID = promptID })
}

func (s *Service) attemptLeaseInfos(ctx context.Context, goalID, attemptID string, generation int) []sbLeaseAcquired {
	var out []sbLeaseAcquired
	_ = s.db.WithReadTx(ctx, func(tx *sql.Tx) error {
		acts, err := actionListTX(ctx, tx, goalID, 0, "")
		if err != nil {
			return err
		}
		for _, a := range acts {
			if a.Kind != "lease" || a.Generation != generation || a.AttemptID != attemptID || a.Result == nil || a.Result.LeaseID == "" {
				continue
			}
			out = append(out, sbLeaseAcquired{Ordinal: a.Meta.RepoOrdinal, RepoID: a.Meta.RepoID, LeaseID: a.Result.LeaseID, Epoch: a.Result.LeaseEpoch, WorktreeID: a.Result.WorktreeID})
		}
		return nil
	})
	sort.Slice(out, func(i, j int) bool { return out[i].Ordinal < out[j].Ordinal })
	return out
}

func (s *Service) runCheckpoints(ctx context.Context, rec *superbotGoalRecord, attemptID string, generation int, nodeID, sessionID, promptID string, bestEffort bool) ([]string, string) {
	exec := s.superbotExecutor()
	if exec == nil {
		return nil, domain.CodeSuperBotExecutorUnavail
	}
	sp, err := s.superbotSpaceRow()
	if err != nil || sp == nil {
		return nil, domain.CodeInternal
	}
	cctx, cancel := context.WithTimeout(ctx, s.sbCmdTimeout)
	cursor, err := exec.GetSessionCursor(cctx, sp.SpaceID, nodeID, sessionID)
	cancel()
	if err != nil {
		if de, ok := domain.AsError(err); ok {
			return nil, de.Code
		}
		return nil, domain.CodeAgentProtocolError
	}
	if !validSessionCursor(cursor, sessionID) {
		return nil, domain.CodeAgentProtocolError
	}
	leases := s.attemptLeaseInfos(ctx, rec.Goal.GoalID, attemptID, generation)
	if len(leases) == 0 {
		return nil, domain.CodeInvalidState
	}
	var cps []string
	for _, l := range leases {
		cpID := superbot.AttemptCommandID(rec.Goal.GoalID, attemptID, generation, "cp:1:"+strconv.Itoa(l.Ordinal))
		_, err := s.ensureAction(ctx, rec.Goal.GoalID, superbotActionSpec{
			CommandID: cpID, CommandType: domain.CommandTypeWorkspaceCheckpoint, NodeID: nodeID, TargetSessionID: sessionID,
			Payload: domain.EncodeWorkspaceCheckpointPayload(domain.WorkspaceCheckpointPayload{LeaseID: l.LeaseID, ExpectedEpoch: l.Epoch, EventCursor: cursor}),
			Window:  s.sbCmdTimeout + time.Minute,
			Meta:    superbotActionMeta{Kind: "checkpoint", Generation: generation, TicketID: rec.Goal.TicketID, AttemptID: attemptID, RepoID: l.RepoID, RepoOrdinal: l.Ordinal, TurnOrdinal: 1, LeaseID: l.LeaseID, ExpectedEpoch: l.Epoch, EventCursor: cursor, TargetSessionID: sessionID},
		})
		if err != nil {
			if bestEffort {
				continue
			}
			return nil, superbotExecCode(err)
		}
		timeout := s.sbCmdTimeout
		if bestEffort {
			timeout = 5 * time.Second
		}
		out, derr := s.driveAction(ctx, cpID, timeout)
		if derr != nil {
			if bestEffort {
				continue
			}
			return nil, superbotExecCode(derr)
		}
		if out.Status != "completed" {
			if bestEffort {
				continue
			}
			code := firstNonEmpty(out.Code, domain.CodeSuperBotTimeout)
			if out.Status == "pending" && code == "" {
				code = domain.CodeSuperBotTimeout
			}
			return nil, code
		}
		if out.Result == nil || out.Result.CheckpointID == "" {
			if bestEffort {
				continue
			}
			return nil, domain.CodeAgentProtocolError
		}
		cps = append(cps, out.Result.CheckpointID)
	}
	return cps, ""
}

func validSessionCursor(cursor, sessionID string) bool {
	prefix := "session:" + sessionID + ":"
	if !strings.HasPrefix(cursor, prefix) {
		return false
	}
	rest := strings.TrimPrefix(cursor, prefix)
	if rest == "" {
		return false
	}
	seq, err := strconv.ParseUint(rest, 10, 64)
	return err == nil && seq > 0
}

var _ = json.Marshal
