package control

import (
	"context"
	"database/sql"
	"encoding/hex"
	"encoding/json"
	"errors"
	"strings"
	"time"

	"github.com/lemonade-app/lemonade/internal/domain"
	"github.com/lemonade-app/lemonade/internal/superbot"
)

const superbotActorKind = "superbot"

func (s *Service) SetSuperBotExecutor(e superbot.Executor) {
	s.sbMu.Lock()
	s.sbExec = e
	s.sbMu.Unlock()
	s.kickRecoveredSuperbot()
}

func (s *Service) superbotExecutor() superbot.Executor {
	s.sbMu.Lock()
	defer s.sbMu.Unlock()
	return s.sbExec
}

func (s *Service) superbotOffline() bool { return s.ticketOffline() }

func (s *Service) kickRecoveredSuperbot() {
	if s.superbotExecutor() == nil {
		return
	}
	ids, err := s.recoverableGoalIDs()
	if err != nil {
		return
	}
	for _, id := range ids {
		s.kickGoal(id)
	}
}

func (s *Service) recoverableGoalIDs() ([]string, error) {
	var ids []string
	err := s.db.WithReadTx(context.Background(), func(tx *sql.Tx) error {
		rows, err := tx.QueryContext(context.Background(), `SELECT DISTINCT g.goal_id FROM superbot_goals g
			LEFT JOIN superbot_actions a ON a.goal_id = g.goal_id
			LEFT JOIN superbot_replacements r ON r.goal_id = g.goal_id AND r.status = 'in_progress'
			WHERE g.state IN ('drafting','starting','active','paused') OR a.state IN ('prepared','pending') OR r.goal_id IS NOT NULL
			ORDER BY g.created_at, g.goal_id`)
		if err != nil {
			return err
		}
		defer rows.Close()
		for rows.Next() {
			var id string
			if err := rows.Scan(&id); err != nil {
				return err
			}
			ids = append(ids, id)
		}
		return rows.Err()
	})
	return ids, err
}

func (s *Service) kickGoal(goalID string) {
	s.sbMu.Lock()
	if s.sbExec == nil || s.sbClosed {
		s.sbMu.Unlock()
		return
	}
	if s.sbActive[goalID] {
		// Coalesce commands that arrive while a step is still driving this goal;
		// the loop below runs another pass before releasing the slot.
		s.sbPending[goalID] = true
		s.sbMu.Unlock()
		return
	}
	s.sbActive[goalID] = true
	s.sbMu.Unlock()
	go func() {
		for {
			s.runGoal(goalID)
			s.sbMu.Lock()
			if s.sbPending[goalID] && s.sbExec != nil && !s.sbClosed {
				delete(s.sbPending, goalID)
				s.sbMu.Unlock()
				continue
			}
			delete(s.sbPending, goalID)
			delete(s.sbActive, goalID)
			s.sbMu.Unlock()
			return
		}
	}()
}

func (s *Service) scheduleSuperbotReconcile(goalID string) {
	if goalID == "" {
		return
	}
	s.sbMu.Lock()
	defer s.sbMu.Unlock()
	if s.sbClosed || s.sbExec == nil {
		return
	}
	if _, ok := s.sbReconcile[goalID]; ok {
		return
	}
	interval := s.sbReconcileInterval
	if interval <= 0 {
		interval = 500 * time.Millisecond
	}
	var timer *time.Timer
	timer = time.AfterFunc(interval, func() {
		s.sbMu.Lock()
		if s.sbReconcile[goalID] == timer {
			delete(s.sbReconcile, goalID)
		}
		inactive := s.sbClosed || s.sbExec == nil
		s.sbMu.Unlock()
		if inactive {
			return
		}
		s.kickGoal(goalID)
	})
	s.sbReconcile[goalID] = timer
}

func (s *Service) runGoal(goalID string) {
	ctx := context.Background()
	for i := 0; i < 64; i++ {
		again, err := s.stepGoal(ctx, goalID)
		if err != nil {
			s.logger.Info("superbot", "goal_id", goalID, "result", "step_error", "code", superbotErrorCode(err))
			return
		}
		if !again {
			return
		}
	}
}

func superbotErrorCode(err error) string {
	if err == nil {
		return ""
	}
	if de, ok := domain.AsError(err); ok {
		return de.Code
	}
	return domain.CodeInternal
}

// ---- authoritative executor selection ----

const scenarioWorkspaceGenerationKey = "expected_workspace_generation"
const scenarioWorkspaceRefKey = "requested_workspace_ref"

func requestedWorkspaceRef(parts ...string) string {
	sum := domain.SHA256([]byte(strings.Join(parts, "|")))
	return "ws_" + hex.EncodeToString(sum[:12])
}

// superbotDispatchScenario binds the authoritative workspace generation and
// requested workspace reference to a signed start/resume/takeover scenario.
// The node-side scenario resolver preserves top-level keys, so these travel in
// the signed payload hash without exposing paths or internal IDs.
func superbotDispatchScenario(base []byte, sel *superbot.ExecutorSelection) []byte {
	if sel == nil || len(base) == 0 {
		return base
	}
	var obj map[string]json.RawMessage
	if err := json.Unmarshal(base, &obj); err != nil || obj == nil {
		return base
	}
	if gen := sel.ExpectedWorkspaceGeneration; gen > 0 {
		if _, exists := obj[scenarioWorkspaceGenerationKey]; !exists {
			b, _ := json.Marshal(gen)
			obj[scenarioWorkspaceGenerationKey] = b
		}
	}
	if ref := sel.RequestedWorkspaceRef; ref != "" {
		if _, exists := obj[scenarioWorkspaceRefKey]; !exists {
			b, _ := json.Marshal(ref)
			obj[scenarioWorkspaceRefKey] = b
		}
	}
	out, err := json.Marshal(obj)
	if err != nil {
		return base
	}
	return out
}

// decorateStartPayload is the single dispatch choke point for session.start.
// It binds the authoritative selection (including the workspace generation
// fence) to every signed start envelope, including envelopes prepared before
// the startup loop runs.
func (s *Service) decorateStartPayload(ctx context.Context, goalID string, spec superbotActionSpec) []byte {
	if spec.CommandType != domain.CommandTypeSessionStart || len(spec.Payload) == 0 {
		return spec.Payload
	}
	p, err := domain.DecodeSessionStartPayload(spec.Payload)
	if err != nil {
		return spec.Payload
	}
	rec, err := s.loadGoal(goalID)
	if err != nil || rec == nil || rec.Goal.ExecutorSelection == nil {
		return spec.Payload
	}
	sel := rec.Goal.ExecutorSelection
	p.Scenario = superbotDispatchScenario(p.Scenario, sel)
	if p.ExecutorAgent == "" {
		p.ExecutorAgent = sel.Agent
	}
	if p.ExecutorModelLabel == "" {
		p.ExecutorModelLabel = sel.ModelLabel
	}
	if p.ExecutorDriverID == "" {
		p.ExecutorDriverID = sel.DriverID
	}
	return domain.EncodeSessionStartPayload(p)
}

func newExecutorSelection(cand *superbot.Candidate, version uint64, source, workspaceRef string, generation uint64, now int64) *superbot.ExecutorSelection {
	if cand == nil {
		return nil
	}
	if source == "" {
		source = superbot.SelectionSourceAuto
	}
	if generation == 0 {
		generation = 1
	}
	return &superbot.ExecutorSelection{
		Version:                     version,
		NodeID:                      cand.NodeID,
		MachineLabel:                cand.MachineLabel,
		Agent:                       cand.Agent,
		AgentLabel:                  firstNonEmpty(cand.AgentLabel, cand.Agent),
		DriverID:                    cand.DriverID,
		ModelLabel:                  cand.ModelLabel,
		ModelDisplayName:            firstNonEmpty(cand.ModelName, cand.ModelLabel),
		ConfirmState:                superbot.ConfirmStatePending,
		ConfirmedByNode:             false,
		Reason:                      cand.CapabilityReason,
		Source:                      source,
		RequestedWorkspaceRef:       workspaceRef,
		ExpectedWorkspaceGeneration: generation,
		SelectionKey:                "sel_" + itoaUint64(version),
		CreatedAt:                   now,
	}
}

func recordExecutorSelectionTX(cur *superbotGoalRecord, sel *superbot.ExecutorSelection, now int64) {
	if cur == nil || sel == nil {
		return
	}
	if cur.Goal.ExecutorSelection != nil {
		cur.Goal.ExecutorSelectionHistory = append(cur.Goal.ExecutorSelectionHistory, *cur.Goal.ExecutorSelection)
	}
	cur.Goal.ExecutorSelection = sel
	cur.Goal.SelectedNodeID = sel.NodeID
	cur.Goal.SelectedAgent = sel.Agent
	cur.Goal.SelectedModelLabel = sel.ModelLabel
	cur.Goal.SelectedModelDisplayName = sel.ModelDisplayName
}

func confirmExecutorSelectionTX(cur *superbotGoalRecord, state string, byNode bool, now int64) {
	if cur == nil || cur.Goal.ExecutorSelection == nil {
		return
	}
	sel := cur.Goal.ExecutorSelection
	sel.ConfirmState = state
	if byNode {
		sel.ConfirmedByNode = true
		sel.ConfirmedAt = now
	}
	sel.ConfirmFailureCode = ""
	sel.ConfirmFailureReason = ""
}

func executorConfirmStateForFailure(code string) string {
	if superbot.IsWorkspaceDriftCode(code) {
		return superbot.ConfirmStatePaused
	}
	switch code {
	case domain.CodeExecutorUnavailable, domain.CodeModelNotAvailable, domain.CodeModelLabelMismatch,
		domain.CodeAgentUnavailable, domain.CodeAgentProtocolError, domain.CodeUnsupportedCapability,
		domain.CodeSuperBotExecutorUnavail, domain.CodeSuperBotTimeout:
		return superbot.ConfirmStateUnavailable
	}
	return superbot.ConfirmStatePaused
}

func itoaUint64(n uint64) string {
	if n == 0 {
		return "0"
	}
	var buf [32]byte
	i := len(buf)
	for n > 0 {
		i--
		buf[i] = byte('0' + n%10)
		n /= 10
	}
	return string(buf[i:])
}

// ensureExecutorSelection materializes the single authoritative selection for
// an already-chosen goal when an older persisted record predates the field. It
// never chooses a different node/agent/model.
func (s *Service) ensureExecutorSelection(ctx context.Context, goalID, source, workspaceRef string, generation uint64) *superbot.ExecutorSelection {
	var sel *superbot.ExecutorSelection
	now := domain.NowMillis(s.clock)
	err := s.runOp(ctx, "superbot.goal.select", func(tx *sql.Tx) (bool, *domain.Error, error) {
		cur, err := loadGoalTX(ctx, tx, goalID)
		if err != nil || cur == nil {
			return false, nil, err
		}
		if cur.Goal.ExecutorSelection != nil {
			sel = cur.Goal.ExecutorSelection
			return false, nil, nil
		}
		if cur.Goal.SelectedAgent == "" || cur.Goal.SelectedModelLabel == "" {
			return false, nil, nil
		}
		cand := &superbot.Candidate{
			NodeID:       cur.Goal.SelectedNodeID,
			MachineLabel: superbot.MachineLabelForNode(cur.Goal.ResolvedAllowedNodes, cur.Goal.SelectedNodeID),
			Agent:        cur.Goal.SelectedAgent,
			AgentLabel:   cur.Goal.SelectedAgent,
			ModelLabel:   cur.Goal.SelectedModelLabel,
			ModelName:    firstNonEmpty(cur.Goal.SelectedModelDisplayName, cur.Goal.SelectedModelLabel),
		}
		if row, driverID, ok := superbot.MatrixDriverForAgent(cand.Agent); ok {
			cand.DriverID = driverID
			cand.CapabilityReason = superbot.CapabilityReasonForDriver(row)
		}
		sel = newExecutorSelection(cand, cur.Goal.Version+1, source, workspaceRef, generation, now)
		recordExecutorSelectionTX(cur, sel, now)
		cur.Goal.Version++
		return true, nil, saveGoalTX(ctx, tx, cur, now)
	})
	if err != nil {
		return nil
	}
	return sel
}

func (s *Service) stepGoal(ctx context.Context, goalID string) (bool, error) {
	rec, err := s.loadGoal(goalID)
	if err != nil || rec == nil {
		return false, err
	}
	var repl *superbotReplacement
	err = s.db.WithReadTx(ctx, func(tx *sql.Tx) error {
		var e error
		repl, e = loadInProgressReplacementTX(ctx, tx, goalID)
		return e
	})
	if err != nil {
		return false, err
	}
	if repl != nil {
		again, err := s.stepReplacement(ctx, rec, repl)
		if err != nil {
			if s.superbotReplacementInProgress(ctx, goalID) {
				s.scheduleSuperbotReconcile(goalID)
			}
			return false, err
		}
		if !again && s.superbotReplacementInProgress(ctx, goalID) {
			s.scheduleSuperbotReconcile(goalID)
		}
		return again, nil
	}
	switch rec.Goal.State {
	case superbot.GoalStateDrafting:
		return s.stepDrafting(ctx, goalID)
	case superbot.GoalStateStarting:
		return s.stepStarting(ctx, goalID)
	case superbot.GoalStateActive:
		return s.stepActive(ctx, goalID)
	case superbot.GoalStatePaused:
		if rec.Goal.TicketID != "" && rec.Goal.SessionID == "" && rec.Goal.ReasonCode == domain.CodeSuperBotInterrupted {
			return s.stepRecoverStartup(ctx, goalID)
		}
		if rec.Goal.TicketID != "" && rec.Goal.SessionID == "" {
			return s.stepPausedStartupCleanup(ctx, rec)
		}
	}
	return false, nil
}

// ---- space/executor helpers ----

func (s *Service) loadSpaceAndLabel(ctx context.Context, q queryer) (*spaceRow, string, error) {
	sp, err := loadSpace(ctx, q)
	if err != nil || sp == nil {
		return sp, "", err
	}
	return sp, sp.Name, nil
}

func (s *Service) superbotSpaceRow() (*spaceRow, error) {
	var sp *spaceRow
	err := s.db.WithReadTx(context.Background(), func(tx *sql.Tx) error {
		var e error
		sp, e = loadSpace(context.Background(), tx)
		return e
	})
	return sp, err
}

func (s *Service) validateExecutorDevice(ctx context.Context, exec superbot.Executor) (string, *domain.Error) {
	if exec == nil {
		return "", domain.Err(domain.CodeSuperBotExecutorUnavail)
	}
	var space *spaceRow
	var dev *deviceRow
	err := s.db.WithReadTx(ctx, func(tx *sql.Tx) error {
		var e error
		if space, e = loadSpace(ctx, tx); e != nil {
			return e
		}
		if space == nil {
			return domain.Err(domain.CodeSpaceNotInitialized)
		}
		dev, e = loadDeviceByID(ctx, tx, exec.ExecutorDeviceID())
		return e
	})
	if err != nil {
		if de, ok := domain.AsError(err); ok {
			return "", de
		}
		return "", domain.Err(domain.CodeInternal)
	}
	if dev == nil || dev.Status == domain.StatusRevoked || dev.Status != domain.StatusActive {
		return "", domain.Err(domain.CodeSuperBotExecutorUnavail)
	}
	if dev.Role != string(domain.RoleOwner) && dev.Role != string(domain.RoleCollaborator) {
		return "", domain.Err(domain.CodeInsufficientRole)
	}
	return space.SpaceID, nil
}

func (s *Service) validateExecutorScope(ctx context.Context, exec superbot.Executor, nodeID string) *domain.Error {
	if exec == nil {
		return domain.Err(domain.CodeSuperBotExecutorUnavail)
	}
	var dev *deviceRow
	err := s.db.WithReadTx(ctx, func(tx *sql.Tx) error {
		var e error
		dev, e = loadDeviceByID(ctx, tx, exec.ExecutorDeviceID())
		return e
	})
	if err != nil {
		return domain.Err(domain.CodeInternal)
	}
	if dev == nil || dev.Status != domain.StatusActive {
		return domain.Err(domain.CodeSuperBotExecutorUnavail)
	}
	if dev.Role != string(domain.RoleOwner) && dev.Role != string(domain.RoleCollaborator) {
		return domain.Err(domain.CodeInsufficientRole)
	}
	if nodeID != "" && !domain.ScopeAllows(dev.NodeScope, nodeID) {
		return domain.Err(domain.CodeNodeOutOfScope)
	}
	return nil
}

func (s *Service) checkExecutorEnvelope(ctx context.Context, exec superbot.Executor, env domain.CommandEnvelope) *domain.Error {
	if env.SchemaVersion != 1 || env.SpaceID == "" || env.CommandID == "" || env.Type == "" || env.SignerID != exec.ExecutorDeviceID() ||
		env.Actor.Kind != superbotActorKind || env.Actor.ID == "" || env.Actor.DeviceID != exec.ExecutorDeviceID() || len(env.Signature) == 0 {
		return domain.Err(domain.CodeSuperBotExecutorUnavail)
	}
	var dev *deviceRow
	err := s.db.WithReadTx(ctx, func(tx *sql.Tx) error {
		var e error
		dev, e = loadDeviceByID(ctx, tx, env.SignerID)
		return e
	})
	if err != nil {
		return domain.Err(domain.CodeInternal)
	}
	if dev == nil {
		return domain.Err(domain.CodeSuperBotExecutorUnavail)
	}
	if err := domain.VerifyCommandEnvelope(dev.Ed25519Public, env); err != nil {
		return domain.Err(domain.CodeSuperBotExecutorUnavail)
	}
	return nil
}

// ---- action persistence and execution ----

type superbotActionSpec struct {
	CommandID       string
	CommandType     string
	NodeID          string
	TargetSessionID string
	Payload         []byte
	Meta            superbotActionMeta
	Window          time.Duration
}

func (s *Service) ensureAction(ctx context.Context, goalID string, spec superbotActionSpec) (*superbotActionRecord, error) {
	var existing *superbotActionRecord
	err := s.db.WithReadTx(ctx, func(tx *sql.Tx) error {
		var e error
		existing, e = loadActionTX(ctx, tx, spec.CommandID)
		return e
	})
	if err != nil {
		return nil, err
	}
	if existing != nil {
		return existing, nil
	}
	spec.Payload = s.decorateStartPayload(ctx, goalID, spec)
	exec := s.superbotExecutor()
	if exec == nil {
		return nil, domain.Err(domain.CodeSuperBotExecutorUnavail)
	}
	spaceID, de := s.validateExecutorDevice(ctx, exec)
	if de != nil {
		return nil, de
	}
	if de := s.validateExecutorScope(ctx, exec, spec.NodeID); de != nil {
		return nil, de
	}
	now := domain.NowMillis(s.clock)
	window := spec.Window
	if window <= 0 {
		window = s.sbCmdTimeout + time.Minute
	}
	env, err := exec.PrepareCommand(superbot.PrepareCommandInput{
		SpaceID: spaceID, GoalID: goalID, CommandID: spec.CommandID, CommandType: spec.CommandType,
		Target:  domain.CommandTarget{NodeID: spec.NodeID, SessionID: spec.TargetSessionID},
		Actor:   domain.CommandActor{Kind: superbotActorKind, ID: goalID, DeviceID: exec.ExecutorDeviceID()},
		Payload: spec.Payload, IssuedAt: now, ExpiresAt: now + window.Milliseconds(),
	})
	if err != nil {
		var de *domain.Error
		if e, ok := domain.AsError(err); ok {
			de = e
		} else {
			de = domain.Err(domain.CodeSuperBotExecutorUnavail)
		}
		return nil, de
	}
	if env.CommandID != spec.CommandID || env.Type != spec.CommandType || env.SpaceID != spaceID ||
		env.Target.NodeID != spec.NodeID || env.Target.SessionID != spec.TargetSessionID || env.Actor.Kind != superbotActorKind ||
		env.Actor.ID != goalID || env.SignerID != exec.ExecutorDeviceID() {
		return nil, domain.Err(domain.CodeSuperBotExecutorUnavail)
	}
	if de := s.checkExecutorEnvelope(ctx, exec, env); de != nil {
		return nil, de
	}
	meta := spec.Meta
	if meta.Kind == "" {
		meta.Kind = strings.TrimPrefix(spec.CommandID, "sbot:")
	}
	rec := &superbotActionRecord{
		ActionID: spec.CommandID, GoalID: goalID, TicketID: spec.Meta.TicketID, AttemptID: spec.Meta.AttemptID,
		Kind: spec.Meta.Kind, Generation: spec.Meta.Generation, ReplaceSeq: spec.Meta.ReplaceSeq,
		State: superbot.ActionStatePrepared, CommandID: spec.CommandID, CommandType: spec.CommandType,
		NodeID: spec.NodeID, SessionID: spec.TargetSessionID, Envelope: env, Meta: meta,
		CreatedAt: now, UpdatedAt: now,
	}
	var inserted bool
	err = s.runOp(ctx, "superbot.action.prepare", func(tx *sql.Tx) (bool, *domain.Error, error) {
		cur, e := loadActionTX(ctx, tx, spec.CommandID)
		if e != nil {
			return false, nil, e
		}
		if cur != nil {
			existing = cur
			return false, nil, nil
		}
		if e := insertActionTX(ctx, tx, rec, now); e != nil {
			return false, nil, e
		}
		if e := s.appendSuperbotAutoAuditTX(ctx, tx, goalID, "superbot.action.prepare", spec.CommandID, map[string]any{
			"action_id": spec.CommandID, "kind": spec.Meta.Kind, "command_id": spec.CommandID,
			"command_type": spec.CommandType, "node_id": spec.NodeID, "agent": spec.Meta.Agent,
			"model": spec.Meta.ModelLabel, "attempt_id": spec.Meta.AttemptID, "replace_seq": spec.Meta.ReplaceSeq,
		}, "", now); e != nil {
			return false, nil, e
		}
		inserted = true
		return true, nil, nil
	})
	if err != nil {
		return nil, err
	}
	if existing != nil {
		return existing, nil
	}
	if inserted {
		return rec, nil
	}
	return nil, domain.Err(domain.CodeInternal)
}

func (s *Service) appendSuperbotAutoAuditTX(ctx context.Context, tx *sql.Tx, goalID, action, detailID string, detail map[string]any, reasonCode string, now int64) error {
	sp, err := loadSpace(ctx, tx)
	if err != nil {
		return err
	}
	rec, err := loadGoalTX(ctx, tx, goalID)
	if err != nil {
		return err
	}
	delegated := ""
	if rec != nil {
		delegated = rec.Goal.CreatedByDeviceID
	}
	payload := map[string]any{"delegated_by_device_id": delegated}
	if detailID != "" {
		payload["ref"] = detailID
	}
	for k, v := range detail {
		payload[k] = v
	}
	detailJSON, err := json.Marshal(payload)
	if err != nil {
		return err
	}
	spaceID := ""
	var av, ds uint64
	if sp != nil {
		spaceID = sp.SpaceID
		av, ds = sp.AuthVersion, sp.DirectorySeq
	}
	arec := auditRecord{
		At: now, SpaceID: spaceID, ActorKind: superbotActorKind, ActorID: goalID,
		Action: action, TargetKind: "superbot_goal", TargetID: goalID,
		AuthVersion: av, DirectorySeq: ds, CorrelationID: detailID, Detail: string(detailJSON),
	}
	if reasonCode != "" {
		arec.Result = auditResult(reasonCode)
		arec.ReasonCode = reasonCode
		return insertAudit(ctx, tx, arec)
	}
	return s.okAudit(ctx, tx, arec)
}

type superbotAckOutcome struct {
	Ack           *superbot.CommandAck
	Result        *superbotActionResult
	RawResultJSON []byte
	Status        string // completed, failed, pending
	Code          string
}

func (o *superbotAckOutcome) succeeded() bool { return o != nil && o.Status == "completed" }

func parseSuperbotAck(ack *superbot.CommandAck) *superbotAckOutcome {
	out := &superbotAckOutcome{Ack: ack, RawResultJSON: append([]byte(nil), ack.ResultJSON...)}
	res := &superbotActionResult{}
	if len(ack.ResultJSON) > 0 {
		var parsed struct {
			Status        string `json:"status"`
			Outcome       string `json:"outcome"`
			ReasonCode    string `json:"reason_code"`
			SessionID     string `json:"session_id"`
			IncarnationID string `json:"incarnation_id"`
			State         string `json:"state"`
			Epoch         uint64 `json:"epoch"`
			ModelLabel    string `json:"model_label"`
			ApprovalID    string `json:"approval_id"`
			Workspace     struct {
				SpecID        string   `json:"spec_id"`
				AttemptID     string   `json:"attempt_id"`
				WorktreeID    string   `json:"worktree_id"`
				LeaseID       string   `json:"lease_id"`
				LeaseEpoch    uint64   `json:"lease_epoch"`
				RepositoryID  string   `json:"repo_id"`
				CheckpointID  string   `json:"checkpoint_id"`
				CheckpointSeq uint64   `json:"checkpoint_seq"`
				WorktreeIDs   []string `json:"worktree_ids"`
			} `json:"workspace"`
		}
		_ = json.Unmarshal(ack.ResultJSON, &parsed)
		res.Status, res.Outcome, res.ReasonCode = parsed.Status, parsed.Outcome, parsed.ReasonCode
		res.SessionID, res.IncarnationID, res.State, res.Epoch = parsed.SessionID, parsed.IncarnationID, parsed.State, parsed.Epoch
		res.ModelLabel, res.ApprovalID = parsed.ModelLabel, parsed.ApprovalID
		res.WorktreeIDs = parsed.Workspace.WorktreeIDs
		res.LeaseID, res.LeaseEpoch, res.RepoID = parsed.Workspace.LeaseID, parsed.Workspace.LeaseEpoch, parsed.Workspace.RepositoryID
		res.WorktreeID, res.CheckpointID, res.CheckpointSeq = parsed.Workspace.WorktreeID, parsed.Workspace.CheckpointID, parsed.Workspace.CheckpointSeq
		if parsed.Workspace.SpecID != "" {
			res.RepoID = firstNonEmpty(res.RepoID, parsed.Workspace.RepositoryID)
		}
	}
	if ack.Status != "" {
		res.Status = ack.Status
	}
	if ack.Outcome != "" {
		res.Outcome = ack.Outcome
	}
	if ack.ReasonCode != "" {
		res.ReasonCode = ack.ReasonCode
	}
	if res.SessionID == "" {
		res.SessionID = ack.SessionID
	}
	if res.IncarnationID == "" {
		res.IncarnationID = ack.IncarnationID
	}
	if res.ApprovalID == "" {
		res.ApprovalID = ack.ApprovalID
	}
	out.Result = res
	switch ack.Status {
	case domain.CommandCompleted:
		if ack.Outcome == domain.OutcomeFailed || ack.Outcome == domain.OutcomeInterrupted || res.Outcome == domain.OutcomeFailed || res.Outcome == domain.OutcomeInterrupted {
			out.Status = "failed"
			out.Code = firstNonEmpty(ack.ReasonCode, res.ReasonCode)
		} else {
			out.Status = "completed"
		}
	case domain.CommandFailed, domain.CommandRejected, domain.CommandInterrupted:
		out.Status = "failed"
		out.Code = firstNonEmpty(ack.ReasonCode, res.ReasonCode)
	default:
		out.Status = "pending"
	}
	return out
}

func (s *Service) recordActionOutcome(ctx context.Context, act *superbotActionRecord, ack *superbot.CommandAck) error {
	out := parseSuperbotAck(ack)
	state := superbot.ActionStatePending
	reason := out.Code
	if out.Status == "completed" {
		state = superbot.ActionStateCompleted
	} else if out.Status == "failed" {
		state = superbot.ActionStateFailed
		if reason == "" {
			reason = domain.CodeAgentProtocolError
		}
	}
	now := domain.NowMillis(s.clock)
	return s.runOp(ctx, "superbot.action.result", func(tx *sql.Tx) (bool, *domain.Error, error) {
		cur, err := loadActionTX(ctx, tx, act.ActionID)
		if err != nil || cur == nil {
			return false, nil, err
		}
		if cur.State == superbot.ActionStateCompleted || cur.State == superbot.ActionStateFailed {
			return false, nil, nil
		}
		cur.State = state
		if out.Result.SessionID != "" {
			cur.SessionID = out.Result.SessionID
		}
		cur.Result = out.Result
		if state == superbot.ActionStatePending && reason == "" {
			// keep sanitized snapshot only
		}
		if err := updateActionTX(ctx, tx, cur, now); err != nil {
			return false, nil, err
		}
		if err := s.appendSuperbotAutoAuditTX(ctx, tx, cur.GoalID, "superbot.action.result", cur.ActionID, map[string]any{
			"action_id": cur.ActionID, "kind": cur.Kind, "command_id": cur.CommandID, "command_type": cur.CommandType,
			"node_id": cur.NodeID, "status": out.Result.Status, "outcome": out.Result.Outcome, "action_state": state,
		}, func() string {
			if state == superbot.ActionStateFailed {
				return reason
			}
			return ""
		}(), now); err != nil {
			return false, nil, err
		}
		return true, nil, nil
	})
}

func (s *Service) driveAction(ctx context.Context, actionID string, timeout time.Duration) (*superbotAckOutcome, error) {
	exec := s.superbotExecutor()
	if exec == nil {
		return nil, domain.Err(domain.CodeSuperBotExecutorUnavail)
	}
	deadline := time.Now().Add(timeout)
	act, err := s.loadAction(actionID)
	if err != nil {
		return nil, err
	}
	if act == nil {
		return nil, domain.Err(domain.CodeNotFound)
	}
	for {
		if act.State == superbot.ActionStateCompleted || act.State == superbot.ActionStateFailed {
			if act.Result == nil {
				return nil, domain.Err(domain.CodeInternal)
			}
			out := &superbotAckOutcome{Result: act.Result}
			ack := &superbot.CommandAck{Status: act.Result.Status, Outcome: act.Result.Outcome, ReasonCode: act.Result.ReasonCode,
				SessionID: act.Result.SessionID, IncarnationID: act.Result.IncarnationID, ApprovalID: act.Result.ApprovalID}
			out.Ack = ack
			if act.State == superbot.ActionStateCompleted {
				out.Status = "completed"
			} else {
				out.Status = "failed"
				out.Code = firstNonEmpty(act.Result.ReasonCode, out.Code)
			}
			return out, nil
		}
		now := domain.NowMillis(s.clock)
		expired := now > act.Envelope.ExpiresAt
		var ack *superbot.CommandAck
		useSubmit := false
		if act.State == superbot.ActionStatePrepared {
			// Reconcile before re-submitting in case a previous attempt reached the node.
			got, gerr := exec.GetCommandResult(ctx, act.Envelope.SpaceID, act.NodeID, act.CommandID)
			if gerr == nil && got != nil {
				ack = got
			} else if gerr != nil && isNotFoundErr(gerr) && expired {
				return s.failExpiredAction(ctx, act)
			} else if gerr != nil && isNotFoundErr(gerr) {
				useSubmit = true
			} else {
				// unknown/transport error; retry reconciliation until deadline
				if time.Now().After(deadline) || ctx.Err() != nil {
					return &superbotAckOutcome{Status: "pending", Code: domain.CodeSuperBotTimeout}, nil
				}
				if !sleepCtx(ctx, s.sbPollInterval) {
					return &superbotAckOutcome{Status: "pending", Code: domain.CodeSuperBotTimeout}, nil
				}
				continue
			}
		} else { // pending
			got, gerr := exec.GetCommandResult(ctx, act.Envelope.SpaceID, act.NodeID, act.CommandID)
			if gerr == nil && got != nil {
				ack = got
			} else if gerr != nil && isNotFoundErr(gerr) {
				if expired {
					return s.failExpiredAction(ctx, act)
				}
				useSubmit = true
			} else {
				if time.Now().After(deadline) || ctx.Err() != nil {
					return &superbotAckOutcome{Status: "pending", Code: domain.CodeSuperBotTimeout}, nil
				}
				if !sleepCtx(ctx, s.sbPollInterval) {
					return &superbotAckOutcome{Status: "pending", Code: domain.CodeSuperBotTimeout}, nil
				}
				continue
			}
		}
		if useSubmit {
			if expired {
				return s.failExpiredAction(ctx, act)
			}
			sub, serr := exec.SubmitCommand(ctx, act.Envelope.SpaceID, act.Envelope)
			if serr != nil {
				if de, ok := domain.AsError(serr); ok {
					if de.Code == domain.CodeCommandExpired || de.Code == domain.CodeRequestExpired {
						return s.failExpiredAction(ctx, act)
					}
					if !de.Retryable && de.Code != domain.CodePathUnavailable && de.Code != domain.CodeAuthorizationUnavailable && de.Code != domain.CodeInternal {
						return s.failRejectedAction(ctx, act, de.Code)
					}
					if time.Now().After(deadline) || ctx.Err() != nil {
						return &superbotAckOutcome{Status: "pending", Code: de.Code}, nil
					}
					if !sleepCtx(ctx, s.sbPollInterval) {
						return &superbotAckOutcome{Status: "pending", Code: de.Code}, nil
					}
					act, _ = s.loadAction(actionID)
					continue
				}
				if time.Now().After(deadline) || ctx.Err() != nil {
					return &superbotAckOutcome{Status: "pending", Code: domain.CodeSuperBotTimeout}, nil
				}
				if !sleepCtx(ctx, s.sbPollInterval) {
					return &superbotAckOutcome{Status: "pending", Code: domain.CodeSuperBotTimeout}, nil
				}
				act, _ = s.loadAction(actionID)
				continue
			}
			ack = sub
		}
		if ack == nil {
			if time.Now().After(deadline) || ctx.Err() != nil {
				return &superbotAckOutcome{Status: "pending", Code: domain.CodeSuperBotTimeout}, nil
			}
			if !sleepCtx(ctx, s.sbPollInterval) {
				return &superbotAckOutcome{Status: "pending", Code: domain.CodeSuperBotTimeout}, nil
			}
			act, _ = s.loadAction(actionID)
			continue
		}
		if sid := actionSessionIDForCleanup(act); sid != "" && ack.SessionID == "" {
			ack.SessionID = sid
		}
		out := parseSuperbotAck(ack)
		if err := s.recordActionOutcome(ctx, act, ack); err != nil {
			return nil, err
		}
		if out.Status != "pending" {
			return out, nil
		}
		if time.Now().After(deadline) || ctx.Err() != nil {
			if ctx.Err() == context.DeadlineExceeded {
				return &superbotAckOutcome{Status: "pending", Code: domain.CodeSuperBotTimeout}, nil
			}
			return out, nil
		}
		if !sleepCtx(ctx, s.sbPollInterval) {
			return out, nil
		}
		act, err = s.loadAction(actionID)
		if err != nil || act == nil {
			return nil, domain.Err(domain.CodeInternal)
		}
	}
}

func isNotFoundErr(err error) bool {
	if de, ok := domain.AsError(err); ok {
		return de.Code == domain.CodeNotFound
	}
	return false
}

func actionSessionIDForCleanup(act *superbotActionRecord) string {
	if act == nil || act.CommandType != domain.CommandTypeSessionStart {
		return ""
	}
	if act.Result != nil && act.Result.SessionID != "" {
		return act.Result.SessionID
	}
	if act.SessionID != "" && act.SessionID != act.Meta.TargetSessionID {
		return act.SessionID
	}
	return ""
}

func (s *Service) markActionFailed(ctx context.Context, act *superbotActionRecord, code string) (*superbotAckOutcome, error) {
	sid := actionSessionIDForCleanup(act)
	ack := &superbot.CommandAck{Status: domain.CommandFailed, ReasonCode: code, SessionID: sid}
	if err := s.recordActionOutcome(ctx, act, ack); err != nil {
		return nil, err
	}
	act.State = superbot.ActionStateFailed
	act.Result = &superbotActionResult{Status: domain.CommandFailed, ReasonCode: code, SessionID: sid}
	if sid != "" {
		act.SessionID = sid
	}
	return &superbotAckOutcome{Ack: ack, Result: act.Result, Status: "failed", Code: code}, nil
}

func (s *Service) failExpiredAction(ctx context.Context, act *superbotActionRecord) (*superbotAckOutcome, error) {
	return s.markActionFailed(ctx, act, domain.CodeCommandExpired)
}

func (s *Service) failRejectedAction(ctx context.Context, act *superbotActionRecord, code string) (*superbotAckOutcome, error) {
	return s.markActionFailed(ctx, act, code)
}

func sleepCtx(ctx context.Context, d time.Duration) bool {
	if d <= 0 {
		d = time.Millisecond
	}
	t := time.NewTimer(d)
	defer t.Stop()
	select {
	case <-ctx.Done():
		return false
	case <-t.C:
		return true
	}
}

func (s *Service) loadAction(actionID string) (*superbotActionRecord, error) {
	var act *superbotActionRecord
	err := s.db.WithReadTx(context.Background(), func(tx *sql.Tx) error {
		var e error
		act, e = loadActionTX(context.Background(), tx, actionID)
		return e
	})
	return act, err
}

// ---- goal mutation helpers ----

func (s *Service) pauseGoalWith(ctx context.Context, goalID, reason string, mutate func(rec *superbotGoalRecord)) error {
	now := domain.NowMillis(s.clock)
	return s.runOp(ctx, "superbot.goal.paused", func(tx *sql.Tx) (bool, *domain.Error, error) {
		rec, err := loadGoalTX(ctx, tx, goalID)
		if err != nil || rec == nil {
			return false, nil, err
		}
		if mutate != nil {
			mutate(rec)
		}
		if rec.Goal.ExecutorSelection != nil && reason != "" {
			sel := rec.Goal.ExecutorSelection
			sel.ConfirmState = executorConfirmStateForFailure(reason)
			sel.ConfirmFailureCode = reason
			sel.ConfirmFailureReason = superbot.ConfirmFailureLabel(reason)
		}
		rec.Goal.State = superbot.GoalStatePaused
		rec.Goal.ReasonCode = reason
		rec.Goal.Version++
		if err := saveGoalTX(ctx, tx, rec, now); err != nil {
			return false, nil, err
		}
		_, _, err = appendSuperbotMessageTx(ctx, tx, rec, s.spaceLabelTX(ctx, tx), superbot.ReminderGoalPaused, reason, "", "", "", now)
		if err != nil {
			return false, nil, err
		}
		if err := s.appendSuperbotAutoAuditTX(ctx, tx, goalID, "superbot.goal.paused", "", map[string]any{
			"state": rec.Goal.State, "reason_code": reason, "version": rec.Goal.Version,
		}, "", now); err != nil {
			return false, nil, err
		}
		return true, nil, nil
	})
}

func (s *Service) spaceLabelTX(ctx context.Context, q queryer) string {
	sp, err := loadSpace(ctx, q)
	if err != nil || sp == nil || strings.TrimSpace(sp.Name) == "" {
		return "当前空间"
	}
	return sp.Name
}

func (s *Service) setGoalAwaiting(ctx context.Context, goalID string, draft *superbot.Draft, digest string) error {
	now := domain.NowMillis(s.clock)
	return s.runOp(ctx, "superbot.goal.draft_ready", func(tx *sql.Tx) (bool, *domain.Error, error) {
		rec, err := loadGoalTX(ctx, tx, goalID)
		if err != nil || rec == nil {
			return false, nil, err
		}
		if rec.Goal.State != superbot.GoalStateDrafting {
			return false, nil, nil
		}
		rec.Goal.Draft = draft
		rec.Goal.DraftDigest = digest
		rec.Goal.State = superbot.GoalStateAwaitingConfirmation
		rec.Goal.ReasonCode = ""
		rec.Goal.Version++
		if err := saveGoalTX(ctx, tx, rec, now); err != nil {
			return false, nil, err
		}
		if _, _, err := appendSuperbotMessageTx(ctx, tx, rec, s.spaceLabelTX(ctx, tx), superbot.ReminderDraftReady, "", "", "", "", now); err != nil {
			return false, nil, err
		}
		if err := s.appendSuperbotAutoAuditTX(ctx, tx, goalID, "superbot.goal.draft_ready", "", map[string]any{
			"state": rec.Goal.State, "draft_digest": digest, "version": rec.Goal.Version,
		}, "", now); err != nil {
			return false, nil, err
		}
		return true, nil, nil
	})
}

func (s *Service) addClarificationAndPause(ctx context.Context, goalID, question string) error {
	now := domain.NowMillis(s.clock)
	return s.runOp(ctx, "superbot.goal.clarification", func(tx *sql.Tx) (bool, *domain.Error, error) {
		rec, err := loadGoalTX(ctx, tx, goalID)
		if err != nil || rec == nil {
			return false, nil, err
		}
		if rec.Goal.State != superbot.GoalStateDrafting {
			return false, nil, nil
		}
		rec.Goal.Clarifications = append(rec.Goal.Clarifications, superbot.Clarification{Question: question})
		rec.Goal.State = superbot.GoalStatePaused
		rec.Goal.ReasonCode = domain.CodeGoalClarificationRequired
		rec.Goal.Version++
		if err := saveGoalTX(ctx, tx, rec, now); err != nil {
			return false, nil, err
		}
		if _, _, err := appendSuperbotMessageTx(ctx, tx, rec, s.spaceLabelTX(ctx, tx), superbot.ReminderGoalPaused, domain.CodeGoalClarificationRequired, "", "", "", now); err != nil {
			return false, nil, err
		}
		if err := s.appendSuperbotAutoAuditTX(ctx, tx, goalID, "superbot.goal.clarification", "", map[string]any{
			"state": rec.Goal.State, "reason_code": domain.CodeGoalClarificationRequired, "version": rec.Goal.Version,
		}, "", now); err != nil {
			return false, nil, err
		}
		return true, nil, nil
	})
}

// ---- draft flow ----

func draftScenario(goalID string, run int) []byte {
	return []byte(`{"lemonade_workspace":{"mode":"draft","goal_id":"` + goalID + `","draft_run_seq":` + intStr(run) + `},"approval_policy":"on-request","sandbox":"read-only"}`)
}

func attemptScenario(specID, attemptID, primaryRepoID string) []byte {
	sc := map[string]any{
		"lemonade_workspace": map[string]any{"mode": "attempt", "spec_id": specID, "attempt_id": attemptID, "repo_id": primaryRepoID},
		"approval_policy":    "on-request",
		"sandbox":            "workspace-write",
	}
	b, _ := json.Marshal(sc)
	return b
}

func (s *Service) stepDrafting(ctx context.Context, goalID string) (bool, error) {
	rec, err := s.loadGoal(goalID)
	if err != nil || rec == nil {
		return false, err
	}
	run := rec.Goal.DraftRunSeq
	if run < 1 {
		run = 1
	}
	startID := superbot.DraftCommandID(goalID, run, "start")
	act, err := s.loadAction(startID)
	if err != nil {
		return false, err
	}
	exec := s.superbotExecutor()
	if act == nil {
		if exec == nil {
			return false, s.pauseGoalWith(ctx, goalID, domain.CodeSuperBotExecutorUnavail, nil)
		}
		if _, de := s.validateExecutorDevice(ctx, exec); de != nil {
			return false, s.pauseGoalWith(ctx, goalID, de.Code, nil)
		}
		sp, err := s.superbotSpaceRow()
		if err != nil || sp == nil {
			if err == nil {
				err = domain.Err(domain.CodeSpaceNotInitialized)
			}
			return false, err
		}
		probeCtx, cancel := context.WithTimeout(ctx, s.sbCmdTimeout)
		probes, perr := exec.ListAgents(probeCtx, sp.SpaceID, rec.Goal.ResolvedAllowedNodes)
		cancel()
		if perr != nil {
			code := superbotErrorCode(perr)
			if errors.Is(perr, context.DeadlineExceeded) {
				code = domain.CodeSuperBotTimeout
			}
			if code == "" || code == domain.CodeInternal {
				code = domain.CodeSuperBotExecutorUnavail
			}
			return false, s.pauseGoalWith(ctx, goalID, code, nil)
		}
		pref := rec.Goal.Request.AgentPreference
		cand := superbot.SelectCandidate(rec.Goal.ResolvedAllowedNodes, probes, pref)
		if cand == nil {
			return false, s.pauseGoalWith(ctx, goalID, domain.CodeNoAvailableAgentModel, nil)
		}
		if de := s.validateExecutorScope(ctx, exec, cand.NodeID); de != nil {
			return false, s.pauseGoalWith(ctx, goalID, de.Code, nil)
		}
		now := domain.NowMillis(s.clock)
		workspaceRef := requestedWorkspaceRef(goalID, "draft", itoaUint64(uint64(run)))
		version := rec.Goal.Version + 1
		sel := newExecutorSelection(cand, version, superbot.SelectionSourceAuto, workspaceRef, 1, now)
		err = s.runOp(ctx, "superbot.goal.select", func(tx *sql.Tx) (bool, *domain.Error, error) {
			cur, err := loadGoalTX(ctx, tx, goalID)
			if err != nil || cur == nil {
				return false, nil, err
			}
			if cur.Goal.State != superbot.GoalStateDrafting {
				return false, nil, nil
			}
			recordExecutorSelectionTX(cur, sel, now)
			cur.DraftNodeID = cand.NodeID
			cur.DraftAgent = cand.Agent
			cur.DraftModel = cand.ModelLabel
			cur.Goal.Version++
			if e := s.appendSuperbotAutoAuditTX(ctx, tx, goalID, "superbot.goal.select", sel.SelectionKey, map[string]any{
				"selection_key": sel.SelectionKey, "version": sel.Version, "source": sel.Source,
				"agent": sel.Agent, "driver_id": sel.DriverID, "model": sel.ModelLabel,
				"expected_workspace_generation": sel.ExpectedWorkspaceGeneration,
			}, "", now); e != nil {
				return false, nil, e
			}
			return true, nil, saveGoalTX(ctx, tx, cur, now)
		})
		if err != nil {
			return false, err
		}
		rec.Goal.ExecutorSelection = sel
		rec.Goal.SelectedNodeID = cand.NodeID
		rec.Goal.SelectedAgent = cand.Agent
		rec.Goal.SelectedModelLabel = cand.ModelLabel
		rec.Goal.SelectedModelDisplayName = cand.ModelName
		rec.DraftNodeID = cand.NodeID
		rec.DraftAgent = cand.Agent
		rec.DraftModel = cand.ModelLabel
		scenario := superbotDispatchScenario(draftScenario(goalID, run), sel)
		payload := domain.EncodeSessionStartPayload(domain.SessionStartPayload{Adapter: cand.Agent, Scenario: scenario, ExecutorAgent: cand.Agent, ExecutorModelLabel: cand.ModelLabel, ExecutorDriverID: cand.DriverID})
		act, err = s.ensureAction(ctx, goalID, superbotActionSpec{
			CommandID: startID, CommandType: domain.CommandTypeSessionStart, NodeID: cand.NodeID,
			Payload: payload, Window: s.sbCmdTimeout + time.Minute,
			Meta: superbotActionMeta{Kind: "draft_start", Generation: 1, DraftRunSeq: run, Agent: cand.Agent, ModelLabel: cand.ModelLabel},
		})
		if err != nil {
			code := superbotErrorCode(err)
			if code == "" || code == domain.CodeInternal {
				code = domain.CodeSuperBotExecutorUnavail
			}
			return false, s.pauseGoalWith(ctx, goalID, code, nil)
		}
	}
	// Drive draft start.
	out, err := s.driveAction(ctx, startID, s.sbCmdTimeout)
	if err != nil {
		code := superbotErrorCode(err)
		if code == "" || code == domain.CodeInternal {
			code = domain.CodeSuperBotTimeout
		}
		return false, s.pauseGoalWith(ctx, goalID, code, nil)
	}
	if out.Status == "pending" {
		code := firstNonEmpty(out.Code, domain.CodeSuperBotTimeout)
		return false, s.pauseGoalWith(ctx, goalID, code, nil)
	}
	if out.Status == "failed" {
		code := firstNonEmpty(out.Code, domain.CodeAgentProtocolError)
		if out.Result != nil && out.Result.SessionID != "" {
			s.bestEffortDraftStop(ctx, goalID, rec, out.Result.SessionID, run, "start_failed")
		}
		return false, s.pauseGoalWith(ctx, goalID, code, nil)
	}
	res := out.Result
	if res == nil || res.SessionID == "" || res.State != domain.IncarnationRunning {
		if res != nil && res.SessionID != "" {
			s.bestEffortDraftStop(ctx, goalID, rec, res.SessionID, run, "start_failed")
		}
		return false, s.pauseGoalWith(ctx, goalID, domain.CodeAgentProtocolError, nil)
	}
	if res.ModelLabel != rec.Goal.SelectedModelLabel {
		s.bestEffortDraftStop(ctx, goalID, rec, res.SessionID, run, "model_label_mismatch")
		return false, s.pauseGoalWith(ctx, goalID, domain.CodeModelLabelMismatch, func(r *superbotGoalRecord) {
			r.DraftSessionID = res.SessionID
			r.DraftNodeID = r.Goal.SelectedNodeID
			r.DraftAgent = r.Goal.SelectedAgent
			r.DraftModel = r.Goal.SelectedModelLabel
		})
	}
	// Persist draft session id and the node-confirmed selection state.
	now := domain.NowMillis(s.clock)
	_ = s.runOp(ctx, "superbot.goal.draft_session", func(tx *sql.Tx) (bool, *domain.Error, error) {
		cur, err := loadGoalTX(ctx, tx, goalID)
		if err != nil || cur == nil {
			return false, nil, err
		}
		if cur.DraftSessionID == res.SessionID {
			return false, nil, nil
		}
		cur.DraftSessionID = res.SessionID
		cur.DraftNodeID = cur.Goal.SelectedNodeID
		cur.DraftAgent = cur.Goal.SelectedAgent
		cur.DraftModel = cur.Goal.SelectedModelLabel
		confirmExecutorSelectionTX(cur, superbot.ConfirmStateConfirmed, true, now)
		return true, nil, saveGoalTX(ctx, tx, cur, now)
	})
	// Prepare and drive draft prompt.
	promptID := superbot.DraftCommandID(goalID, run, "prompt")
	_, err = s.ensureAction(ctx, goalID, superbotActionSpec{
		CommandID: promptID, CommandType: domain.CommandTypeSessionSend, NodeID: rec.Goal.SelectedNodeID,
		TargetSessionID: res.SessionID, Payload: domain.EncodeSessionSendPromptPayload(domain.SessionSendPromptPayload{Text: superbot.IntakePrompt(rec.Goal)}),
		Window: s.sbPromptTimeout + time.Minute,
		Meta:   superbotActionMeta{Kind: "draft_prompt", Generation: 1, DraftRunSeq: run, TargetSessionID: res.SessionID, Agent: rec.Goal.SelectedAgent, ModelLabel: rec.Goal.SelectedModelLabel},
	})
	if err != nil {
		code := superbotErrorCode(err)
		if code == "" || code == domain.CodeInternal {
			code = domain.CodeSuperBotExecutorUnavail
		}
		s.bestEffortDraftStop(ctx, goalID, rec, res.SessionID, run, "prompt_failed")
		return false, s.pauseGoalWith(ctx, goalID, code, nil)
	}
	pout, err := s.driveAction(ctx, promptID, s.sbPromptTimeout)
	if err != nil {
		code := superbotErrorCode(err)
		if code == "" || code == domain.CodeInternal {
			code = domain.CodeSuperBotTimeout
		}
		s.bestEffortDraftStop(ctx, goalID, rec, res.SessionID, run, "prompt_failed")
		return false, s.pauseGoalWith(ctx, goalID, code, nil)
	}
	if pout.Status == "pending" {
		code := firstNonEmpty(pout.Code, domain.CodeSuperBotTimeout)
		s.bestEffortDraftStop(ctx, goalID, rec, res.SessionID, run, "prompt_timeout")
		return false, s.pauseGoalWith(ctx, goalID, code, nil)
	}
	if pout.Status == "failed" {
		code := firstNonEmpty(pout.Code, domain.CodeAgentProtocolError)
		s.bestEffortDraftStop(ctx, goalID, rec, res.SessionID, run, "prompt_failed")
		return false, s.pauseGoalWith(ctx, goalID, code, nil)
	}
	pres := pout.Result
	if pres != nil && (pres.State == domain.IncarnationWaitingApproval || pres.ApprovalID != "") {
		s.bestEffortDraftStop(ctx, goalID, rec, res.SessionID, run, "approval_required")
		return false, s.pauseGoalWith(ctx, goalID, domain.CodeAgentApprovalRequired, nil)
	}
	assistant := extractAssistantText(pout.RawResultJSON)
	s.bestEffortDraftStop(ctx, goalID, rec, res.SessionID, run, "draft_turn_done")
	now = domain.NowMillis(s.clock)
	parsed, derr := superbot.ParseDraftOutput(assistant, rec.Goal.Request, rec.Goal.ResolvedAllowedNodes, len(rec.Goal.Clarifications), now)
	if derr != nil {
		return false, s.pauseGoalWith(ctx, goalID, domain.CodeGoalDraftInvalid, nil)
	}
	if parsed.Clarification != "" {
		return false, s.addClarificationAndPause(ctx, goalID, parsed.Clarification)
	}
	return false, s.setGoalAwaiting(ctx, goalID, parsed.Draft, parsed.Digest)
}

func extractAssistantText(raw []byte) string {
	if len(raw) == 0 {
		return ""
	}
	var m struct {
		Assistant string `json:"assistant"`
	}
	if err := json.Unmarshal(raw, &m); err != nil {
		return ""
	}
	return m.Assistant
}

func (s *Service) bestEffortDraftStop(ctx context.Context, goalID string, rec *superbotGoalRecord, sessionID string, run int, reason string) {
	if sessionID == "" || rec == nil {
		return
	}
	stopID := superbot.DraftCommandID(goalID, run, "stop")
	nodeID := rec.DraftNodeID
	if nodeID == "" {
		nodeID = rec.Goal.SelectedNodeID
	}
	_, err := s.ensureAction(ctx, goalID, superbotActionSpec{
		CommandID: stopID, CommandType: domain.CommandTypeSessionStop, NodeID: nodeID, TargetSessionID: sessionID,
		Payload: domain.EncodeSessionStopPayload(domain.SessionStopPayload{Reason: reason}), Window: s.sbCmdTimeout + time.Minute,
		Meta: superbotActionMeta{Kind: "draft_stop", Generation: 1, DraftRunSeq: run, TargetSessionID: sessionID},
	})
	if err != nil {
		return
	}
	stopCtx, cancel := context.WithTimeout(ctx, 5*time.Second)
	defer cancel()
	_, _ = s.driveAction(stopCtx, stopID, 5*time.Second)
}

// ---- placeholders filled by later steps ----

func (s *Service) stepReplacement(ctx context.Context, rec *superbotGoalRecord, repl *superbotReplacement) (bool, error) {
	return s.stepReplacementImpl(ctx, rec, repl)
}
