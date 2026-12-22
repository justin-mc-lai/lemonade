package control

import (
	"context"
	"crypto/ed25519"
	"database/sql"
	"sort"
	"time"

	"github.com/lemonade-app/lemonade/internal/domain"
	"github.com/lemonade-app/lemonade/internal/superbot"
)

type SuperBotCommandRequest struct {
	Envelope domain.CommandEnvelope
}

type confirmPrepared struct {
	TicketID    string
	SpecID      string
	AttemptID   string
	CritIDs     []string
	MsIDs       []string
	ResolveEnv  domain.CommandEnvelope
	StartEnv    domain.CommandEnvelope
	ResolveMeta superbotActionMeta
	StartMeta   superbotActionMeta
}

func (s *Service) recoverSuperbotOnOpen() error {
	return s.db.WithWriteTx(context.Background(), func(tx *sql.Tx) error {
		now := domain.NowMillis(s.clock)
		sp, err := loadSpace(context.Background(), tx)
		if err != nil || sp == nil {
			return err
		}
		rows, err := tx.QueryContext(context.Background(), `SELECT goal_id FROM superbot_goals WHERE state IN ('drafting','starting') ORDER BY created_at, goal_id`)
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
			rec, err := loadGoalTX(context.Background(), tx, id)
			if err != nil || rec == nil {
				if err != nil {
					return err
				}
				continue
			}
			if rec.Goal.State != superbot.GoalStateDrafting && rec.Goal.State != superbot.GoalStateStarting {
				continue
			}
			rec.Goal.State = superbot.GoalStatePaused
			rec.Goal.ReasonCode = domain.CodeSuperBotInterrupted
			rec.Goal.Version++
			if err := saveGoalTX(context.Background(), tx, rec, now); err != nil {
				return err
			}
			if _, _, err := appendSuperbotMessageTx(context.Background(), tx, rec, s.spaceLabelTX(context.Background(), tx),
				superbot.ReminderGoalPaused, domain.CodeSuperBotInterrupted, "", "", "", now); err != nil {
				return err
			}
			if err := s.appendSuperbotAutoAuditTX(context.Background(), tx, id, "superbot.goal.recovered", "", map[string]any{
				"state": rec.Goal.State, "reason_code": rec.Goal.ReasonCode, "version": rec.Goal.Version,
			}, "", now); err != nil {
				return err
			}
		}
		return nil
	})
}

// SubmitSuperBotCommand is the single control-plane write entry for SuperBot
// goal submission, confirmation, retry and session replacement.
func (s *Service) SubmitSuperBotCommand(ctx context.Context, req SuperBotCommandRequest) (*superbot.CommandResult, error) {
	env := req.Envelope
	if !superbot.IsCommandType(env.Type) {
		return nil, domain.Err(domain.CodeUnsupportedCapability)
	}
	canonical := superbot.CanonicalCommandType(env.Type)
	if s.superbotOffline() {
		return nil, domain.Err(domain.CodeOfflineWritePaused)
	}
	var (
		submitReq superbot.GoalRequest
		confirmP  superbot.ConfirmPayload
		retryP    superbot.RetryPayload
		replaceP  superbot.ReplacePayload
		decodeErr error
	)
	switch canonical {
	case superbot.CommandSubmitGoal:
		submitReq, decodeErr = superbot.DecodeSubmitPayload(env.Payload)
	case superbot.CommandConfirmGoal:
		confirmP, decodeErr = superbot.DecodeConfirmPayload(env.Payload)
	case superbot.CommandRetryGoal:
		retryP, decodeErr = superbot.DecodeRetryPayload(env.Payload)
	case superbot.CommandReplace:
		replaceP, decodeErr = superbot.DecodeReplacePayload(env.Payload)
	default:
		return nil, domain.Err(domain.CodeUnsupportedCapability)
	}
	if decodeErr != nil {
		if derr, ok := domain.AsError(decodeErr); ok {
			return nil, derr
		}
		return nil, domain.Err(domain.CodeInvalidPayload)
	}

	var (
		prepared   *confirmPrepared
		confirmPre *domain.Error
		replaceSel *replaceSelection
		retryPre   *retryPreflight
	)
	if canonical == superbot.CommandConfirmGoal || canonical == superbot.CommandReplace ||
		canonical == superbot.CommandRetryGoal {
		if s.superbotPreflightAuthorized(ctx, env, domain.NowMillis(s.clock)) {
			switch canonical {
			case superbot.CommandConfirmGoal:
				prepared, confirmPre = s.preflightConfirm(ctx, env, confirmP)
			case superbot.CommandReplace:
				replaceSel = s.preflightReplace(ctx, env, replaceP)
			case superbot.CommandRetryGoal:
				var preErr *domain.Error
				retryPre, preErr = s.preflightRetry(ctx, env, retryP)
				if preErr != nil {
					retryPre = &retryPreflight{Err: preErr}
				}
			}
		}
	}

	var result *superbot.CommandResult
	var postErrCode string
	var kickGoalID string
	runErr := s.runOp(ctx, canonical, func(tx *sql.Tx) (bool, *domain.Error, error) {
		now := domain.NowMillis(s.clock)
		space, actor, digest, idem, derr, aerr := s.authorizeSuperbotCommand(ctx, tx, env, canonical, now)
		if aerr != nil {
			return false, nil, aerr
		}
		if derr != nil {
			return false, derr, nil
		}
		if idem != nil {
			stored, ok := decodeSuperbotStored(idem.ResultJSON)
			if !ok {
				return false, domain.Err(domain.CodeInternal), nil
			}
			if stored.ErrorCode != "" {
				postErrCode = stored.ErrorCode
				return false, nil, nil
			}
			cached := stored.Result
			cached.Replayed = true
			result = &cached
			return false, nil, nil
		}
		var goalID string
		var res superbot.CommandResult
		var sideErr string
		var dispErr *domain.Error
		var ierr error
		switch canonical {
		case superbot.CommandSubmitGoal:
			goalID, res, dispErr, ierr = s.dispatchGoalSubmit(ctx, tx, space, actor, env, submitReq, now)
		case superbot.CommandConfirmGoal:
			goalID = confirmP.GoalID
			res, dispErr, ierr = s.dispatchGoalConfirm(ctx, tx, space, actor, env, confirmP, prepared, confirmPre, now)
		case superbot.CommandRetryGoal:
			goalID = retryP.GoalID
			res, dispErr, ierr = s.dispatchGoalRetry(ctx, tx, space, actor, env, retryP, retryPre, now)
		case superbot.CommandReplace:
			goalID = replaceP.GoalID
			res, sideErr, dispErr, ierr = s.dispatchSessionReplace(ctx, tx, space, actor, env, replaceP, replaceSel, now)
		}
		if ierr != nil {
			return false, nil, ierr
		}
		if dispErr != nil {
			rec := superbotCommandAudit(space, actor, env, canonical, goalID, now)
			_, failed, aerr := s.failAudit(ctx, tx, rec, dispErr.Code)
			if aerr != nil {
				return false, nil, aerr
			}
			return false, failed, nil
		}
		stored := superbotStoredResult{Result: res, ErrorCode: sideErr}
		rawJSON, resDigest, merr := encodeMeta(stored)
		if merr != nil {
			return false, nil, merr
		}
		if err := insertIdemForSuperbot(ctx, tx, env.CommandID, digest, resDigest, rawJSON, now); err != nil {
			return false, nil, err
		}
		if sideErr != "" {
			postErrCode = sideErr
			return false, nil, nil
		}
		result = &res
		kickGoalID = goalID
		return true, nil, nil
	})
	if runErr != nil {
		return nil, runErr
	}
	if postErrCode != "" {
		return nil, domain.Err(postErrCode)
	}
	if result == nil {
		return nil, domain.Err(domain.CodeInternal)
	}
	if kickGoalID != "" && !result.Replayed {
		s.kickGoal(kickGoalID)
	}
	return result, nil
}

func superbotCommandAudit(space *spaceRow, actor *deviceRow, env domain.CommandEnvelope, canonical, goalID string, now int64) auditRecord {
	actorKind := env.Actor.Kind
	if actorKind == "" {
		actorKind = domain.SignerKindDevice
	}
	targetID := goalID
	if targetID == "" {
		targetID = env.CommandID
	}
	return auditRecord{
		At: now, SpaceID: space.SpaceID, ActorKind: actorKind, ActorID: actor.DeviceID,
		Action: canonical, TargetKind: "superbot_goal", TargetID: targetID,
		AuthVersion: space.AuthVersion, DirectorySeq: space.DirectorySeq, CorrelationID: env.CommandID,
	}
}

func (s *Service) okSuperbotCommandAudit(ctx context.Context, tx *sql.Tx, space *spaceRow, actor *deviceRow, env domain.CommandEnvelope, canonical, goalID string, detail map[string]any, now int64) error {
	rec := superbotCommandAudit(space, actor, env, canonical, goalID, now)
	rec.Detail = detailJSON(detail)
	return s.okAudit(ctx, tx, rec)
}

func (s *Service) dispatchGoalSubmit(ctx context.Context, tx *sql.Tx, space *spaceRow, actor *deviceRow, env domain.CommandEnvelope, raw superbot.GoalRequest, now int64) (string, superbot.CommandResult, *domain.Error, error) {
	req, derr := superbot.ValidateRequest(raw, now)
	if derr != nil {
		return "", superbot.CommandResult{}, derr, nil
	}
	nodes, err := listNodes(ctx, tx)
	if err != nil {
		return "", superbot.CommandResult{}, nil, err
	}
	active := map[string]bool{}
	var activeInScope []string
	for _, n := range nodes {
		if n.Status == domain.StatusActive {
			active[n.NodeID] = true
			if domain.ScopeAllows(actor.NodeScope, n.NodeID) {
				activeInScope = append(activeInScope, n.NodeID)
			}
		}
	}
	var resolved []string
	if len(req.AllowedNodes) == 0 {
		resolved = append([]string(nil), activeInScope...)
		sort.Strings(resolved)
	} else {
		for _, nodeID := range req.AllowedNodes {
			if !active[nodeID] || !domain.ScopeAllows(actor.NodeScope, nodeID) {
				return "", superbot.CommandResult{}, domain.Err(domain.CodeNodeOutOfScope), nil
			}
		}
		resolved = append([]string(nil), req.AllowedNodes...)
	}
	if resolved == nil {
		resolved = []string{}
	}
	goalID := domain.NewID("goal")
	rec := &superbotGoalRecord{
		Goal: superbot.Goal{
			GoalID: goalID, State: superbot.GoalStateDrafting, RawGoal: req.RawGoal, Request: req,
			ResolvedAllowedNodes: resolved, Clarifications: []superbot.Clarification{},
			CreatedByDeviceID: actor.DeviceID, DraftRunSeq: 1, ReplaceSeq: 0, MessageSeq: 0,
			Version: 1, CreatedAt: now, UpdatedAt: now,
		},
	}
	if err := insertGoalTX(ctx, tx, space.SpaceID, rec, now); err != nil {
		return "", superbot.CommandResult{}, nil, err
	}
	if err := s.okSuperbotCommandAudit(ctx, tx, space, actor, env, superbot.CommandSubmitGoal, goalID, map[string]any{
		"goal_id": goalID, "state": rec.Goal.State, "draft_run_seq": rec.Goal.DraftRunSeq,
	}, now); err != nil {
		return "", superbot.CommandResult{}, nil, err
	}
	return goalID, superbot.CommandResult{GoalID: goalID, State: rec.Goal.State}, nil, nil
}

// superbotPreflightAuthorized performs the same read-only authorization and
// idempotency checks as authorizeSuperbotCommand without writing audit rows.
// It gates any node-side reconciliation so unauthorized, expired, replayed or
// conflicting envelopes never cause executor side effects.
func (s *Service) superbotPreflightAuthorized(ctx context.Context, env domain.CommandEnvelope, now int64) bool {
	allowed := false
	err := s.db.WithReadTx(ctx, func(tx *sql.Tx) error {
		space, err := loadSpace(ctx, tx)
		if err != nil || space == nil || env.SpaceID != space.SpaceID {
			return nil
		}
		actorKind := env.Actor.Kind
		if actorKind == "" {
			actorKind = domain.SignerKindDevice
		}
		if actorKind != domain.SignerKindDevice {
			return nil
		}
		actor, err := loadDeviceByID(ctx, tx, env.SignerID)
		if err != nil || actor == nil || actor.Status != domain.StatusActive {
			return nil
		}
		if actor.Role != string(domain.RoleOwner) && actor.Role != string(domain.RoleCollaborator) {
			return nil
		}
		if err := domain.VerifyCommandEnvelope(ed25519.PublicKey(actor.Ed25519Public), env); err != nil {
			return nil
		}
		if env.Target.NodeID != "" && !domain.ScopeAllows(actor.NodeScope, env.Target.NodeID) {
			return nil
		}
		idem, err := loadIdem(ctx, tx, superbotCommandIDMScope, env.CommandID)
		if err != nil || idem != nil {
			return nil
		}
		if validWindow(now, env.IssuedAt, env.ExpiresAt) != nil {
			return nil
		}
		allowed = true
		return nil
	})
	return err == nil && allowed
}

// preflightActorAllowsGoal ensures read-only reconciliation or command
// preparation never acts on a goal outside the signer's node scope. The
// authorizing write transaction repeats the same checks and records the denial.
func (s *Service) preflightActorAllowsGoal(ctx context.Context, env domain.CommandEnvelope, rec *superbotGoalRecord) bool {
	if rec == nil {
		return false
	}
	allowed := false
	err := s.db.WithReadTx(ctx, func(tx *sql.Tx) error {
		dev, err := loadDeviceByID(ctx, tx, env.SignerID)
		if err != nil || dev == nil {
			return err
		}
		if dev.Status != domain.StatusActive {
			return nil
		}
		if dev.Role != string(domain.RoleOwner) && dev.Role != string(domain.RoleCollaborator) {
			return nil
		}
		for _, nodeID := range rec.Goal.ResolvedAllowedNodes {
			if !domain.ScopeAllows(dev.NodeScope, nodeID) {
				return nil
			}
		}
		allowed = true
		return nil
	})
	return err == nil && allowed
}

func (s *Service) preflightConfirm(ctx context.Context, env domain.CommandEnvelope, p superbot.ConfirmPayload) (*confirmPrepared, *domain.Error) {
	var idem *idemRow
	_ = s.db.WithReadTx(ctx, func(tx *sql.Tx) error {
		var err error
		idem, err = loadIdem(ctx, tx, superbotCommandIDMScope, env.CommandID)
		return err
	})
	if idem != nil {
		return nil, nil
	}
	rec, err := s.loadGoal(p.GoalID)
	if err != nil || rec == nil || rec.Goal.State != superbot.GoalStateAwaitingConfirmation || rec.Goal.Draft == nil || rec.Goal.DraftDigest != p.DraftDigest {
		return nil, nil
	}
	if !s.preflightActorAllowsGoal(ctx, env, rec) {
		return nil, nil
	}
	exec := s.superbotExecutor()
	if exec == nil {
		return nil, domain.Err(domain.CodeSuperBotExecutorUnavail)
	}
	spaceID, de := s.validateExecutorDevice(ctx, exec)
	if de != nil {
		return nil, de
	}
	if de := s.validateExecutorScope(ctx, exec, rec.Goal.SelectedNodeID); de != nil {
		return nil, de
	}
	now := domain.NowMillis(s.clock)
	prep, derr, err := s.buildConfirmPrepared(ctx, exec, env.SpaceID, p.GoalID, spaceID, rec, env.SignerID, now)
	if err != nil {
		return nil, domain.Err(domain.CodeInternal)
	}
	if derr != nil {
		return nil, derr
	}
	return prep, nil
}

func (s *Service) buildConfirmPrepared(ctx context.Context, exec superbot.Executor, spaceID, goalID, actualSpaceID string, rec *superbotGoalRecord, actorID string, now int64) (*confirmPrepared, *domain.Error, error) {
	_ = actualSpaceID
	d := rec.Goal.Draft
	if d == nil || rec.Goal.SelectedNodeID == "" || rec.Goal.SelectedAgent == "" {
		return nil, domain.Err(domain.CodeInvalidState), nil
	}
	prep := &confirmPrepared{
		TicketID: domain.NewTicketID(), SpecID: domain.NewID("ws"), AttemptID: domain.NewAttemptID(),
	}
	for range d.AcceptanceCriteria {
		prep.CritIDs = append(prep.CritIDs, domain.NewID("crit"))
	}
	for range d.Milestones {
		prep.MsIDs = append(prep.MsIDs, domain.NewID("ms"))
	}
	roots := make([]domain.WorkspaceRoot, 0, len(d.WorkspaceSpec.Roots))
	primaryRepo := ""
	for _, r := range d.WorkspaceSpec.Roots {
		roots = append(roots, domain.WorkspaceRoot{RepoID: r.RepoID, PathPrefix: r.PathPrefix, BaseRef: r.BaseRef, Role: r.Role, Purpose: r.Purpose})
		if r.Role == "primary" {
			primaryRepo = r.RepoID
		}
	}
	spec := domain.WorkspaceSpec{SpecID: prep.SpecID, TicketID: prep.TicketID, Roots: roots}
	specBytes, err := domain.EncodeWorkspaceSpec(spec)
	if err != nil {
		return nil, domain.Err(domain.CodeInvalidPayload), nil
	}
	resolvePayload := domain.EncodeWorkspaceResolvePayload(domain.WorkspaceResolvePayload{Spec: specBytes, AttemptID: prep.AttemptID})
	scenario := attemptScenario(prep.SpecID, prep.AttemptID, primaryRepo)
	sel := rec.Goal.ExecutorSelection
	if sel == nil {
		cand := &superbot.Candidate{
			NodeID:       rec.Goal.SelectedNodeID,
			MachineLabel: superbot.MachineLabelForNode(rec.Goal.ResolvedAllowedNodes, rec.Goal.SelectedNodeID),
			Agent:        rec.Goal.SelectedAgent,
			AgentLabel:   rec.Goal.SelectedAgent,
			ModelLabel:   rec.Goal.SelectedModelLabel,
			ModelName:    firstNonEmpty(rec.Goal.SelectedModelDisplayName, rec.Goal.SelectedModelLabel),
		}
		if row, driverID, ok := superbot.MatrixDriverForAgent(cand.Agent); ok {
			cand.DriverID = driverID
			cand.CapabilityReason = superbot.CapabilityReasonForDriver(row)
		}
		sel = newExecutorSelection(cand, rec.Goal.Version+1, superbot.SelectionSourceAuto, requestedWorkspaceRef(goalID, prep.SpecID, prep.AttemptID), 1, now)
	}
	scenario = superbotDispatchScenario(scenario, sel)
	driverID := sel.DriverID
	startPayload := domain.EncodeSessionStartPayload(domain.SessionStartPayload{
		Adapter: rec.Goal.SelectedAgent, Scenario: scenario,
		ExecutorAgent: rec.Goal.SelectedAgent, ExecutorModelLabel: rec.Goal.SelectedModelLabel, ExecutorDriverID: driverID,
	})
	resolveID := superbot.AttemptCommandID(goalID, prep.AttemptID, 1, "resolve")
	startID := superbot.AttemptCommandID(goalID, prep.AttemptID, 1, "start")
	resolveEnv, derr := s.prepareSignedEnvelope(ctx, exec, spaceID, goalID, resolveID, domain.CommandTypeWorkspaceResolve, rec.Goal.SelectedNodeID, "", resolvePayload, now, s.sbCmdTimeout+time.Minute)
	if derr != nil {
		return nil, derr, nil
	}
	startEnv, derr := s.prepareSignedEnvelope(ctx, exec, spaceID, goalID, startID, domain.CommandTypeSessionStart, rec.Goal.SelectedNodeID, "", startPayload, now, s.sbCmdTimeout+time.Minute)
	if derr != nil {
		return nil, derr, nil
	}
	prep.ResolveEnv, prep.StartEnv = resolveEnv, startEnv
	prep.ResolveMeta = superbotActionMeta{Kind: "resolve", Generation: 1, TicketID: prep.TicketID, AttemptID: prep.AttemptID, SpecID: prep.SpecID, Agent: rec.Goal.SelectedAgent, ModelLabel: rec.Goal.SelectedModelLabel}
	prep.StartMeta = superbotActionMeta{Kind: "start", Generation: 1, TicketID: prep.TicketID, AttemptID: prep.AttemptID, SpecID: prep.SpecID, Agent: rec.Goal.SelectedAgent, ModelLabel: rec.Goal.SelectedModelLabel}
	return prep, nil, nil
}

func (s *Service) prepareSignedEnvelope(ctx context.Context, exec superbot.Executor, spaceID, goalID, commandID, commandType, nodeID, targetSessionID string, payload []byte, now int64, window time.Duration) (domain.CommandEnvelope, *domain.Error) {
	env, err := exec.PrepareCommand(superbot.PrepareCommandInput{
		SpaceID: spaceID, GoalID: goalID, CommandID: commandID, CommandType: commandType,
		Target:  domain.CommandTarget{NodeID: nodeID, SessionID: targetSessionID},
		Actor:   domain.CommandActor{Kind: superbotActorKind, ID: goalID, DeviceID: exec.ExecutorDeviceID()},
		Payload: payload, IssuedAt: now, ExpiresAt: now + window.Milliseconds(),
	})
	if err != nil {
		if de, ok := domain.AsError(err); ok {
			return env, de
		}
		return env, domain.Err(domain.CodeSuperBotExecutorUnavail)
	}
	if env.CommandID != commandID || env.Type != commandType || env.SpaceID != spaceID || env.Target.NodeID != nodeID || env.Target.SessionID != targetSessionID ||
		env.Actor.Kind != superbotActorKind || env.Actor.ID != goalID || env.SignerID != exec.ExecutorDeviceID() {
		return env, domain.Err(domain.CodeSuperBotExecutorUnavail)
	}
	if de := s.checkExecutorEnvelope(ctx, exec, env); de != nil {
		return env, de
	}
	return env, nil
}

type replaceSelection struct {
	Found     bool
	Candidate *superbot.Candidate
	Code      string
}

func (s *Service) dispatchGoalRetry(ctx context.Context, tx *sql.Tx, space *spaceRow, actor *deviceRow, env domain.CommandEnvelope, p superbot.RetryPayload, pre *retryPreflight, now int64) (superbot.CommandResult, *domain.Error, error) {
	return s.dispatchGoalRetryImpl(ctx, tx, space, actor, env, p, pre, now)
}

func (s *Service) preflightReplace(ctx context.Context, env domain.CommandEnvelope, p superbot.ReplacePayload) *replaceSelection {
	return s.preflightReplaceImpl(ctx, env, p)
}

func (s *Service) dispatchSessionReplace(ctx context.Context, tx *sql.Tx, space *spaceRow, actor *deviceRow, env domain.CommandEnvelope, p superbot.ReplacePayload, sel *replaceSelection, now int64) (superbot.CommandResult, string, *domain.Error, error) {
	return s.dispatchSessionReplaceImpl(ctx, tx, space, actor, env, p, sel, now)
}
