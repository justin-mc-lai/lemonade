package runtime

import (
	"context"
	"database/sql"

	"github.com/lemonade-app/lemonade/internal/adapter"
	"github.com/lemonade-app/lemonade/internal/approval"
	"github.com/lemonade-app/lemonade/internal/command"
	"github.com/lemonade-app/lemonade/internal/domain"
	"github.com/lemonade-app/lemonade/internal/eventstore"
)

func commandActor(env domain.CommandEnvelope) (string, string) {
	kind := env.Actor.Kind
	if kind == "" {
		kind = "user"
	}
	id := env.Actor.ID
	if id == "" {
		id = env.SignerID
	}
	return kind, id
}

func resultFromInbox(e *command.InboxEntry) *CommandResult {
	return &CommandResult{
		CommandID:     e.CommandID,
		Status:        e.Status,
		Outcome:       e.Outcome,
		ReasonCode:    e.ReasonCode,
		ResultJSON:    append([]byte(nil), e.ResultJSON...),
		SessionID:     e.SessionID,
		IncarnationID: e.IncarnationID,
		ApprovalID:    e.ApprovalID,
	}
}

type resultPayload struct {
	CommandID           string   `json:"command_id,omitempty"`
	Status              string   `json:"status,omitempty"`
	ReasonCode          string   `json:"reason_code,omitempty"`
	SessionID           string   `json:"session_id,omitempty"`
	IncarnationID       string   `json:"incarnation_id,omitempty"`
	State               string   `json:"state,omitempty"`
	Epoch               uint64   `json:"epoch,omitempty"`
	Capabilities        []string `json:"capabilities,omitempty"`
	StreamID            string   `json:"stream_id,omitempty"`
	NativeSessionRef    string   `json:"native_session_ref,omitempty"`
	ApprovalID          string   `json:"approval_id,omitempty"`
	ExecutionID         string   `json:"execution_id,omitempty"`
	ExecutionStatus     string   `json:"execution_status,omitempty"`
	Idempotent          bool     `json:"idempotent,omitempty"`
	Assistant           string   `json:"assistant,omitempty"`
	ToolCallID          string   `json:"tool_call_id,omitempty"`
	ResultCode          string   `json:"result_code,omitempty"`
	Output              string   `json:"output,omitempty"`
	ObservedSource      string   `json:"observed_source,omitempty"`
	ModelLabel          string   `json:"model_label,omitempty"`
	Model               string   `json:"model,omitempty"`
	Adapter             string   `json:"adapter,omitempty"`
	Decision            string   `json:"decision,omitempty"`
	TargetSessionID     string   `json:"target_session_id,omitempty"`
	WorkspaceBindingID  string   `json:"workspace_binding_id,omitempty"`
	WorkspaceGeneration uint64   `json:"workspace_generation,omitempty"`
	WorkspaceStatus     string   `json:"workspace_status,omitempty"`
	LastConfirmedAt     string   `json:"last_confirmed_at,omitempty"`
	DriftReasons        []string `json:"drift_reasons,omitempty"`
	Drifted             bool     `json:"drifted,omitempty"`
}

func (n *Node) SubmitCommand(ctx context.Context, env domain.CommandEnvelope) (*CommandResult, error) {
	if err := command.ValidateEnvelope(env); err != nil {
		return nil, err
	}
	syncErr := n.SyncDirectory(ctx)
	n.mu.Lock()
	defer n.mu.Unlock()
	if n.closed {
		return nil, domain.Err(domain.CodeInternal)
	}
	if !n.meta.HasSnapshot {
		return nil, domain.ErrRetry(domain.CodeAuthorizationUnavailable)
	}
	snap := n.meta.Snapshot
	if env.SpaceID != n.cfg.SpaceID || snap.SpaceID != n.cfg.SpaceID {
		return nil, domain.Err(domain.CodeInvalidSignature)
	}
	device := command.FindDevice(snap, env.SignerID)
	if device == nil {
		return nil, domain.Err(domain.CodeInvalidSignature)
	}
	if err := command.VerifySignature(device.Ed25519Public, env); err != nil {
		return nil, err
	}
	now := domain.NowMillis(n.clock)
	var result *CommandResult
	var launch func()
	var events []eventstore.Event
	err := n.db.WithWriteTx(ctx, func(tx *sql.Tx) error {
		ap := eventstore.NewAppender(tx)
		entry, err := command.LookupTx(ctx, tx, env.CommandID)
		if err != nil {
			return err
		}
		if entry != nil {
			if !command.InboxMatch(entry, env) {
				return domain.Err(domain.CodeCommandIDConflict)
			}
			result = resultFromInbox(entry)
			return nil
		}
		res, ln, err := n.processNewCommandTx(ctx, tx, ap, env, syncErr, now)
		if err != nil {
			return err
		}
		result = res
		launch = ln
		events = ap.Events()
		return nil
	})
	if err != nil {
		return nil, err
	}
	n.publishLocked(events)
	if launch != nil {
		n.pendingAsync++
		n.wg.Add(1)
		go func(fn func()) {
			defer n.wg.Done()
			defer n.finishAsync()
			fn()
		}(launch)
	}
	return result, nil
}

func (n *Node) processNewCommandTx(ctx context.Context, tx *sql.Tx, ap *eventstore.Appender, env domain.CommandEnvelope, syncErr error, now int64) (*CommandResult, func(), error) {
	if n.revokedKnown || isCode(syncErr, domain.CodeNodeRevoked) {
		res, _, err := n.rejectNewCommandTx(ctx, tx, ap, env, domain.CodeNodeRevoked, now)
		return res, nil, err
	}
	if !n.snapshotValidLocked(now) {
		return nil, nil, domain.ErrRetry(domain.CodeAuthorizationUnavailable)
	}
	if err := command.AuthorizeNewCommand(n.meta.Snapshot, n.cfg.SpaceID, n.cfg.NodeID, env, now); err != nil {
		if de, ok := domain.AsError(err); ok {
			if de.Retryable {
				return nil, nil, err
			}
			res, _, rerr := n.rejectNewCommandTx(ctx, tx, ap, env, de.Code, now)
			return res, nil, rerr
		}
		return nil, nil, err
	}
	switch env.Type {
	case domain.CommandTypeSessionStart:
		return n.handleSessionStartTx(ctx, tx, ap, env, now)
	case domain.CommandTypeSessionSend:
		return n.handleSendPromptTx(ctx, tx, ap, env, now)
	case domain.CommandTypeSessionPause:
		return n.handlePauseTx(ctx, tx, ap, env, now)
	case domain.CommandTypeSessionResume:
		return n.handleResumeTx(ctx, tx, ap, env, now)
	case domain.CommandTypeSessionStop:
		return n.handleStopTx(ctx, tx, ap, env, now)
	case domain.CommandTypeSessionInterrupt:
		return n.handleInterruptTx(ctx, tx, ap, env, now)
	case domain.CommandTypeSessionRestore:
		return n.handleSessionRestoreTx(ctx, tx, ap, env, now)
	case domain.CommandTypeSessionTakeover:
		return n.handleSessionTakeoverTx(ctx, tx, ap, env, now)
	case domain.CommandTypeApprovalResolve:
		return n.handleApprovalResolveTx(ctx, tx, ap, env, now)
	case domain.CommandTypeWorkspaceVerify:
		return n.handleWorkspaceVerifyTx(ctx, tx, ap, env, now)
	case domain.CommandTypeSessionRebind:
		return n.handleSessionRebindTx(ctx, tx, ap, env, now)
	case domain.CommandTypeSessionFork:
		return n.handleSessionForkTx(ctx, tx, ap, env, now)
	case domain.CommandTypeSessionSetModel, domain.CommandTypeSessionSetPerm:
		return n.handleSessionControlTx(ctx, tx, ap, env, now)
	case domain.CommandTypeWorkspaceResolve, domain.CommandTypeWorkspaceLeaseAcquire,
		domain.CommandTypeWorkspaceLeaseRenew, domain.CommandTypeWorkspaceLeaseRelease,
		domain.CommandTypeWorkspaceCheckpoint, domain.CommandTypeWorkspaceCleanup:
		return n.handleWorkspaceCommandTx(ctx, tx, ap, env, now)
	case domain.CommandTypeEvidenceCollect:
		return n.handleEvidenceCollectTx(ctx, tx, ap, env, now)
	default:
		res, _, err := n.rejectNewCommandTx(ctx, tx, ap, env, domain.CodeUnsupportedCapability, now)
		return res, nil, err
	}
}

func (n *Node) rejectNewCommandTx(ctx context.Context, tx *sql.Tx, ap *eventstore.Appender, env domain.CommandEnvelope, reason string, now int64) (*CommandResult, func(), error) {
	streamID := n.nodeStreamID()
	sessionID := ""
	incarnationID := ""
	if env.Target.SessionID != "" {
		if sess, err := loadSessionQ(ctx, tx, env.Target.SessionID); err == nil && sess != nil {
			streamID = sess.SessionID
			sessionID = sess.SessionID
			incarnationID = sess.CurrentIncarnationID
		}
	}
	return n.rejectInTx(ctx, tx, ap, env, streamID, sessionID, incarnationID, reason, now)
}

func (n *Node) rejectInTx(ctx context.Context, tx *sql.Tx, ap *eventstore.Appender, env domain.CommandEnvelope, streamID, sessionID, incarnationID, reason string, now int64) (*CommandResult, func(), error) {
	resJSON := encodeResult(resultPayload{CommandID: env.CommandID, Status: domain.CommandRejected, ReasonCode: reason, SessionID: sessionID, IncarnationID: incarnationID})
	if err := command.InsertRejectedTx(ctx, tx, env, reason, resJSON, sessionID, incarnationID, "", now); err != nil {
		return nil, nil, err
	}
	actorKind, actorID := commandActor(env)
	if _, err := appendEvent(ctx, ap, streamID, EventCommandRejected, eventstore.VisibilityMetadata, now,
		actorKind, actorID, env.CommandID, "", "", "", eventPayload{
			CommandID: env.CommandID, Type: env.Type, ReasonCode: reason, SessionID: sessionID, IncarnationID: incarnationID,
		}); err != nil {
		return nil, nil, err
	}
	return &CommandResult{
		CommandID:     env.CommandID,
		Status:        domain.CommandRejected,
		ReasonCode:    reason,
		ResultJSON:    resJSON,
		SessionID:     sessionID,
		IncarnationID: incarnationID,
	}, nil, nil
}

// loadCommandSession loads the target session and validates common signed
// preconditions. It writes a deterministic rejection and returns nil records
// when validation fails.
func (n *Node) loadCommandSessionTx(ctx context.Context, tx *sql.Tx, ap *eventstore.Appender, env domain.CommandEnvelope, now int64) (*sessionRecord, *incarnationRecord, *CommandResult, error) {
	if env.Target.SessionID == "" {
		res, _, err := n.rejectNewCommandTx(ctx, tx, ap, env, domain.CodeInvalidPayload, now)
		return nil, nil, res, err
	}
	sess, inc, err := n.loadCurrentSession(ctx, tx, env.Target.SessionID)
	if err != nil {
		return nil, nil, nil, err
	}
	if sess == nil || inc == nil {
		res, _, err := n.rejectNewCommandTx(ctx, tx, ap, env, domain.CodeNotFound, now)
		return nil, nil, res, err
	}
	head, err := eventstore.GetStreamHead(ctx, tx, sess.SessionID)
	if err != nil {
		return nil, nil, nil, err
	}
	if err := command.CheckPreconditions(env, sess.ControlEpoch, inc.State, head.LastSeq); err != nil {
		de, _ := domain.AsError(err)
		code := domain.CodePreconditionFailed
		if de != nil {
			code = de.Code
		}
		res, _, err := n.rejectInTx(ctx, tx, ap, env, sess.SessionID, sess.SessionID, inc.IncarnationID, code, now)
		return nil, nil, res, err
	}
	if env.Target.IncarnationID != "" && env.Target.IncarnationID != sess.CurrentIncarnationID {
		res, _, err := n.rejectInTx(ctx, tx, ap, env, sess.SessionID, sess.SessionID, inc.IncarnationID, domain.CodeInvalidState, now)
		return nil, nil, res, err
	}
	if code := workspaceWriteGuard(env, sess); code != "" {
		res, _, err := n.rejectInTx(ctx, tx, ap, env, sess.SessionID, sess.SessionID, inc.IncarnationID, code, now)
		return nil, nil, res, err
	}
	return sess, inc, nil, nil
}

func (n *Node) handleSessionStartTx(ctx context.Context, tx *sql.Tx, ap *eventstore.Appender, env domain.CommandEnvelope, now int64) (*CommandResult, func(), error) {
	payload, err := domain.DecodeSessionStartPayload(env.Payload)
	if err != nil {
		res, _, rerr := n.rejectNewCommandTx(ctx, tx, ap, env, domain.CodeInvalidPayload, now)
		return res, nil, rerr
	}
	if effScenario, _, berr := n.resolveSuperbotScenario(ctx, tx, env, payload.Scenario); berr != nil {
		code := domain.CodeInvalidState
		if de, ok := domain.AsError(berr); ok {
			code = de.Code
		}
		res, _, rerr := n.rejectNewCommandTx(ctx, tx, ap, env, code, now)
		return res, nil, rerr
	} else {
		payload.Scenario = effScenario
	}
	if payload.Adapter != adapter.NameFake {
		ad := n.adapterByName(payload.Adapter)
		if ad == nil || !effectiveDriverCapabilities(ad, ad.Capabilities()).Supports(domain.CommandTypeSessionStart) {
			res, _, rerr := n.rejectNewCommandTx(ctx, tx, ap, env, domain.CodeUnsupportedCapability, now)
			return res, nil, rerr
		}
		if code := n.validateExecutorSelection(ctx, ad, payload); code != "" {
			res, _, rerr := n.rejectNewCommandTx(ctx, tx, ap, env, code, now)
			return res, nil, rerr
		}
		return n.handleManagedStartTx(ctx, tx, ap, env, payload, ad, now)
	}
	if _, err := adapter.ParseScenario(payload.Scenario); err != nil {
		res, _, rerr := n.rejectNewCommandTx(ctx, tx, ap, env, domain.CodeInvalidPayload, now)
		return res, nil, rerr
	}
	if env.Preconditions.ExpectedSeq != 0 {
		res, _, rerr := n.rejectNewCommandTx(ctx, tx, ap, env, domain.CodePreconditionFailed, now)
		return res, nil, rerr
	}
	sessionID := env.Target.SessionID
	if sessionID == "" {
		sessionID = domain.NewID("ses")
	}
	existing, err := loadSessionQ(ctx, tx, sessionID)
	if err != nil {
		return nil, nil, err
	}
	if existing != nil {
		res, _, rerr := n.rejectInTx(ctx, tx, ap, env, sessionID, sessionID, existing.CurrentIncarnationID, domain.CodePreconditionFailed, now)
		return res, nil, rerr
	}
	start, err := n.fake.StartSession(ctx, sessionID, payload.Scenario)
	if err != nil {
		code := domain.CodeInternal
		if de, ok := domain.AsError(err); ok {
			code = de.Code
		}
		res, _, rerr := n.rejectNewCommandTx(ctx, tx, ap, env, code, now)
		return res, nil, rerr
	}
	epoch := uint64(1)
	incarnationID := domain.NewID("inc")
	sess := &sessionRecord{
		SessionID:            sessionID,
		Adapter:              adapter.NameFake,
		NativeSessionRef:     start.NativeSessionRef,
		CurrentIncarnationID: incarnationID,
		ControlEpoch:         epoch,
		AdapterConfig:        nonNilBytes(payload.Scenario),
		CreatedAt:            now,
		UpdatedAt:            now,
	}
	bindingRaw, requestedRaw, executionRaw := n.initSessionWorkspaceBinding(sess, now)
	if _, err := tx.ExecContext(ctx, `INSERT INTO sessions(session_id, adapter, native_session_ref, current_incarnation_id, control_epoch, adapter_config, created_at, updated_at, workspace_binding, workspace_requested_ref, workspace_execution_ref)
		VALUES(?,?,?,?,?,?,?,?,?,?,?)`, sess.SessionID, sess.Adapter, sess.NativeSessionRef, sess.CurrentIncarnationID, sess.ControlEpoch, sess.AdapterConfig, now, now, bindingRaw, requestedRaw, executionRaw); err != nil {
		return nil, nil, domain.Err(domain.CodeInternal)
	}
	caps := start.Capabilities.List()
	inc, err := n.insertIncarnationTx(ctx, tx, sess, incarnationID, epoch, now, caps)
	if err != nil {
		return nil, nil, err
	}
	actorKind, actorID := commandActor(env)
	if _, err := appendEvent(ctx, ap, sessionID, EventSessionIncarnationCreated, eventstore.VisibilityMetadata, now,
		actorKind, actorID, env.CommandID, adapter.NameFake, adapter.VersionFake, start.NativeSessionRef,
		eventPayload{
			SessionID: sessionID, IncarnationID: incarnationID, Epoch: epoch,
			Adapter: adapter.NameFake, NativeSessionRef: start.NativeSessionRef, Capabilities: caps, StreamID: sessionID,
		}); err != nil {
		return nil, nil, err
	}
	if err := n.transitionTx(ctx, tx, ap, sess, inc, domain.IncarnationRunning, epoch, now, env.CommandID, actorKind, actorID); err != nil {
		return nil, nil, err
	}
	resJSON := encodeResult(resultPayload{
		SessionID: sessionID, IncarnationID: incarnationID, State: domain.IncarnationRunning, Epoch: epoch,
		Capabilities: caps, StreamID: sessionID, NativeSessionRef: start.NativeSessionRef,
	})
	if err := command.InsertTerminalTx(ctx, tx, env, domain.CommandCompleted, domain.OutcomeCompleted, "", resJSON, sessionID, incarnationID, "", now); err != nil {
		return nil, nil, err
	}
	if _, err := appendEvent(ctx, ap, sessionID, EventCommandCompleted, eventstore.VisibilityMetadata, now,
		actorKind, actorID, env.CommandID, adapter.NameFake, adapter.VersionFake, start.NativeSessionRef,
		eventPayload{
			CommandID: env.CommandID, Type: env.Type, Outcome: domain.OutcomeCompleted,
			SessionID: sessionID, IncarnationID: incarnationID, StreamID: sessionID,
		}); err != nil {
		return nil, nil, err
	}
	return &CommandResult{
		CommandID: env.CommandID, Status: domain.CommandCompleted, Outcome: domain.OutcomeCompleted,
		ResultJSON: resJSON, SessionID: sessionID, IncarnationID: incarnationID,
	}, nil, nil
}

func (n *Node) handleSendPromptTx(ctx context.Context, tx *sql.Tx, ap *eventstore.Appender, env domain.CommandEnvelope, now int64) (*CommandResult, func(), error) {
	sess, inc, rejected, err := n.loadCommandSessionTx(ctx, tx, ap, env, now)
	if err != nil || rejected != nil {
		return rejected, nil, err
	}
	if !adapter.CapabilitiesFromList(inc.Capabilities).Supports(env.Type) {
		res, _, err := n.rejectInTx(ctx, tx, ap, env, sess.SessionID, sess.SessionID, inc.IncarnationID, domain.CodeUnsupportedCapability, now)
		return res, nil, err
	}
	if sess.Adapter != adapter.NameFake {
		return n.handleManagedSendPromptTx(ctx, tx, ap, env, sess, inc, now)
	}
	if inc.State != domain.IncarnationRunning && inc.State != domain.IncarnationWaitingInput {
		res, _, err := n.rejectInTx(ctx, tx, ap, env, sess.SessionID, sess.SessionID, inc.IncarnationID, domain.CodeInvalidState, now)
		return res, nil, err
	}
	payload, err := domain.DecodeSessionSendPromptPayload(env.Payload)
	if err != nil {
		res, _, err := n.rejectInTx(ctx, tx, ap, env, sess.SessionID, sess.SessionID, inc.IncarnationID, domain.CodeInvalidPayload, now)
		return res, nil, err
	}
	if err := command.InsertAcceptedTx(ctx, tx, env, sess.SessionID, inc.IncarnationID, "", now); err != nil {
		return nil, nil, err
	}
	actorKind, actorID := commandActor(env)
	if _, err := appendEvent(ctx, ap, sess.SessionID, EventCommandAccepted, eventstore.VisibilityMetadata, now,
		actorKind, actorID, env.CommandID, adapter.NameFake, adapter.VersionFake, sess.NativeSessionRef,
		eventPayload{CommandID: env.CommandID, Type: env.Type, SessionID: sess.SessionID, IncarnationID: inc.IncarnationID, StreamID: sess.SessionID}); err != nil {
		return nil, nil, err
	}
	acceptedJSON := encodeResult(resultPayload{CommandID: env.CommandID, Status: domain.CommandAccepted, SessionID: sess.SessionID, IncarnationID: inc.IncarnationID, StreamID: sess.SessionID})
	sessionID := sess.SessionID
	incarnationID := inc.IncarnationID
	epoch := sess.ControlEpoch
	scenario := append([]byte(nil), sess.AdapterConfig...)
	nativeRef := sess.NativeSessionRef
	text := payload.Text
	launch := func() {
		n.executeSendPrompt(env, sessionID, incarnationID, epoch, scenario, nativeRef, text)
	}
	return &CommandResult{
		CommandID: env.CommandID, Status: domain.CommandAccepted,
		ResultJSON: acceptedJSON, SessionID: sessionID, IncarnationID: incarnationID,
	}, launch, nil
}

func (n *Node) handlePauseTx(ctx context.Context, tx *sql.Tx, ap *eventstore.Appender, env domain.CommandEnvelope, now int64) (*CommandResult, func(), error) {
	sess, inc, rejected, err := n.loadCommandSessionTx(ctx, tx, ap, env, now)
	if err != nil || rejected != nil {
		return rejected, nil, err
	}
	if !adapter.CapabilitiesFromList(inc.Capabilities).Supports(env.Type) {
		res, _, err := n.rejectInTx(ctx, tx, ap, env, sess.SessionID, sess.SessionID, inc.IncarnationID, domain.CodeUnsupportedCapability, now)
		return res, nil, err
	}
	if sess.Adapter != adapter.NameFake {
		return n.handleManagedPauseTx(ctx, tx, ap, env, sess, inc, now)
	}
	if err := domain.DecodeSessionPausePayload(env.Payload); err != nil {
		res, _, err := n.rejectInTx(ctx, tx, ap, env, sess.SessionID, sess.SessionID, inc.IncarnationID, domain.CodeInvalidPayload, now)
		return res, nil, err
	}
	if !domain.CanIncarnationTransition(inc.State, domain.IncarnationPaused) {
		res, _, err := n.rejectInTx(ctx, tx, ap, env, sess.SessionID, sess.SessionID, inc.IncarnationID, domain.CodeInvalidState, now)
		return res, nil, err
	}
	_ = n.fake.Pause(ctx, sess.SessionID)
	newEpoch := sess.ControlEpoch + 1
	if _, err := tx.ExecContext(ctx, `UPDATE sessions SET control_epoch = ?, updated_at = ? WHERE session_id = ?`, newEpoch, now, sess.SessionID); err != nil {
		return nil, nil, domain.Err(domain.CodeInternal)
	}
	sess.ControlEpoch = newEpoch
	actorKind, actorID := commandActor(env)
	if err := n.transitionTx(ctx, tx, ap, sess, inc, domain.IncarnationPaused, newEpoch, now, env.CommandID, actorKind, actorID); err != nil {
		return nil, nil, err
	}
	if _, err := approval.SupersedePendingTx(ctx, tx, ap, sess.SessionID, inc.IncarnationID, now, env.CommandID); err != nil {
		return nil, nil, err
	}
	resJSON := encodeResult(resultPayload{SessionID: sess.SessionID, IncarnationID: inc.IncarnationID, State: domain.IncarnationPaused, Epoch: newEpoch, StreamID: sess.SessionID})
	if err := command.InsertTerminalTx(ctx, tx, env, domain.CommandCompleted, domain.OutcomeCompleted, "", resJSON, sess.SessionID, inc.IncarnationID, "", now); err != nil {
		return nil, nil, err
	}
	if _, err := appendEvent(ctx, ap, sess.SessionID, EventCommandCompleted, eventstore.VisibilityMetadata, now,
		actorKind, actorID, env.CommandID, adapter.NameFake, adapter.VersionFake, sess.NativeSessionRef,
		eventPayload{CommandID: env.CommandID, Type: env.Type, Outcome: domain.OutcomeCompleted, SessionID: sess.SessionID, IncarnationID: inc.IncarnationID, StreamID: sess.SessionID}); err != nil {
		return nil, nil, err
	}
	return &CommandResult{CommandID: env.CommandID, Status: domain.CommandCompleted, Outcome: domain.OutcomeCompleted, ResultJSON: resJSON, SessionID: sess.SessionID, IncarnationID: inc.IncarnationID}, nil, nil
}

func (n *Node) handleResumeTx(ctx context.Context, tx *sql.Tx, ap *eventstore.Appender, env domain.CommandEnvelope, now int64) (*CommandResult, func(), error) {
	sess, inc, rejected, err := n.loadCommandSessionTx(ctx, tx, ap, env, now)
	if err != nil || rejected != nil {
		return rejected, nil, err
	}
	if !adapter.CapabilitiesFromList(inc.Capabilities).Supports(env.Type) {
		res, _, err := n.rejectInTx(ctx, tx, ap, env, sess.SessionID, sess.SessionID, inc.IncarnationID, domain.CodeUnsupportedCapability, now)
		return res, nil, err
	}
	if sess.Adapter != adapter.NameFake {
		return n.handleManagedResumeTx(ctx, tx, ap, env, sess, inc, now)
	}
	if err := domain.DecodeSessionResumePayload(env.Payload); err != nil {
		res, _, err := n.rejectInTx(ctx, tx, ap, env, sess.SessionID, sess.SessionID, inc.IncarnationID, domain.CodeInvalidPayload, now)
		return res, nil, err
	}
	actorKind, actorID := commandActor(env)
	newEpoch := sess.ControlEpoch + 1
	var resultInc *incarnationRecord
	switch inc.State {
	case domain.IncarnationPaused:
		_ = n.fake.Resume(ctx, sess.SessionID, false)
		if _, err := tx.ExecContext(ctx, `UPDATE sessions SET control_epoch = ?, updated_at = ? WHERE session_id = ?`, newEpoch, now, sess.SessionID); err != nil {
			return nil, nil, domain.Err(domain.CodeInternal)
		}
		sess.ControlEpoch = newEpoch
		if err := n.transitionTx(ctx, tx, ap, sess, inc, domain.IncarnationRunning, newEpoch, now, env.CommandID, actorKind, actorID); err != nil {
			return nil, nil, err
		}
		resultInc = inc
	case domain.IncarnationExited, domain.IncarnationFailed:
		_ = n.fake.Resume(ctx, sess.SessionID, true)
		newIncID := domain.NewID("inc")
		if _, err := tx.ExecContext(ctx, `UPDATE sessions SET current_incarnation_id = ?, control_epoch = ?, updated_at = ? WHERE session_id = ?`, newIncID, newEpoch, now, sess.SessionID); err != nil {
			return nil, nil, domain.Err(domain.CodeInternal)
		}
		sess.CurrentIncarnationID = newIncID
		sess.ControlEpoch = newEpoch
		caps := adapter.DefaultCapabilities().List()
		newInc, err := n.insertIncarnationTx(ctx, tx, sess, newIncID, newEpoch, now, caps)
		if err != nil {
			return nil, nil, err
		}
		if _, err := appendEvent(ctx, ap, sess.SessionID, EventSessionIncarnationCreated, eventstore.VisibilityMetadata, now,
			actorKind, actorID, env.CommandID, adapter.NameFake, adapter.VersionFake, sess.NativeSessionRef,
			eventPayload{SessionID: sess.SessionID, IncarnationID: newIncID, Epoch: newEpoch, Adapter: adapter.NameFake, NativeSessionRef: sess.NativeSessionRef, Capabilities: caps, StreamID: sess.SessionID}); err != nil {
			return nil, nil, err
		}
		if err := n.transitionTx(ctx, tx, ap, sess, newInc, domain.IncarnationRunning, newEpoch, now, env.CommandID, actorKind, actorID); err != nil {
			return nil, nil, err
		}
		resultInc = newInc
	default:
		res, _, err := n.rejectInTx(ctx, tx, ap, env, sess.SessionID, sess.SessionID, inc.IncarnationID, domain.CodeInvalidState, now)
		return res, nil, err
	}
	resJSON := encodeResult(resultPayload{SessionID: sess.SessionID, IncarnationID: resultInc.IncarnationID, State: resultInc.State, Epoch: newEpoch, StreamID: sess.SessionID})
	if err := command.InsertTerminalTx(ctx, tx, env, domain.CommandCompleted, domain.OutcomeCompleted, "", resJSON, sess.SessionID, resultInc.IncarnationID, "", now); err != nil {
		return nil, nil, err
	}
	if _, err := appendEvent(ctx, ap, sess.SessionID, EventCommandCompleted, eventstore.VisibilityMetadata, now,
		actorKind, actorID, env.CommandID, adapter.NameFake, adapter.VersionFake, sess.NativeSessionRef,
		eventPayload{CommandID: env.CommandID, Type: env.Type, Outcome: domain.OutcomeCompleted, SessionID: sess.SessionID, IncarnationID: resultInc.IncarnationID, StreamID: sess.SessionID}); err != nil {
		return nil, nil, err
	}
	return &CommandResult{CommandID: env.CommandID, Status: domain.CommandCompleted, Outcome: domain.OutcomeCompleted, ResultJSON: resJSON, SessionID: sess.SessionID, IncarnationID: resultInc.IncarnationID}, nil, nil
}

func (n *Node) handleStopTx(ctx context.Context, tx *sql.Tx, ap *eventstore.Appender, env domain.CommandEnvelope, now int64) (*CommandResult, func(), error) {
	sess, inc, rejected, err := n.loadCommandSessionTx(ctx, tx, ap, env, now)
	if err != nil || rejected != nil {
		return rejected, nil, err
	}
	if !adapter.CapabilitiesFromList(inc.Capabilities).Supports(env.Type) {
		res, _, err := n.rejectInTx(ctx, tx, ap, env, sess.SessionID, sess.SessionID, inc.IncarnationID, domain.CodeUnsupportedCapability, now)
		return res, nil, err
	}
	if sess.Adapter != adapter.NameFake {
		return n.handleManagedStopTx(ctx, tx, ap, env, sess, inc, now)
	}
	payload, err := domain.DecodeSessionStopPayload(env.Payload)
	if err != nil {
		res, _, err := n.rejectInTx(ctx, tx, ap, env, sess.SessionID, sess.SessionID, inc.IncarnationID, domain.CodeInvalidPayload, now)
		return res, nil, err
	}
	target := domain.IncarnationExited
	if payload.Reason == "fail" || payload.Reason == "failed" {
		target = domain.IncarnationFailed
	}
	if !domain.CanIncarnationTransition(inc.State, target) {
		res, _, err := n.rejectInTx(ctx, tx, ap, env, sess.SessionID, sess.SessionID, inc.IncarnationID, domain.CodeInvalidState, now)
		return res, nil, err
	}
	_ = n.fake.Stop(ctx, sess.SessionID)
	actorKind, actorID := commandActor(env)
	if err := n.transitionTx(ctx, tx, ap, sess, inc, target, sess.ControlEpoch, now, env.CommandID, actorKind, actorID); err != nil {
		return nil, nil, err
	}
	if _, err := approval.CancelPendingTx(ctx, tx, ap, sess.SessionID, inc.IncarnationID, now, env.CommandID); err != nil {
		return nil, nil, err
	}
	resJSON := encodeResult(resultPayload{SessionID: sess.SessionID, IncarnationID: inc.IncarnationID, State: target, Epoch: sess.ControlEpoch, StreamID: sess.SessionID})
	if err := command.InsertTerminalTx(ctx, tx, env, domain.CommandCompleted, domain.OutcomeCompleted, "", resJSON, sess.SessionID, inc.IncarnationID, "", now); err != nil {
		return nil, nil, err
	}
	if _, err := appendEvent(ctx, ap, sess.SessionID, EventCommandCompleted, eventstore.VisibilityMetadata, now,
		actorKind, actorID, env.CommandID, adapter.NameFake, adapter.VersionFake, sess.NativeSessionRef,
		eventPayload{CommandID: env.CommandID, Type: env.Type, Outcome: domain.OutcomeCompleted, SessionID: sess.SessionID, IncarnationID: inc.IncarnationID, StreamID: sess.SessionID}); err != nil {
		return nil, nil, err
	}
	draftConfig := append([]byte(nil), sess.AdapterConfig...)
	return &CommandResult{CommandID: env.CommandID, Status: domain.CommandCompleted, Outcome: domain.OutcomeCompleted, ResultJSON: resJSON, SessionID: sess.SessionID, IncarnationID: inc.IncarnationID}, func() { n.cleanupDraftSandbox(draftConfig) }, nil
}

func (n *Node) handleApprovalResolveTx(ctx context.Context, tx *sql.Tx, ap *eventstore.Appender, env domain.CommandEnvelope, now int64) (*CommandResult, func(), error) {
	payload, err := domain.DecodeApprovalResolvePayload(env.Payload)
	if err != nil {
		res, _, err := n.rejectNewCommandTx(ctx, tx, ap, env, domain.CodeInvalidPayload, now)
		return res, nil, err
	}
	if env.Target.SessionID == "" {
		if req, rerr := approval.GetRequest(ctx, tx, payload.ApprovalID); rerr == nil {
			env.Target.SessionID = req.SessionID
			if env.Target.IncarnationID == "" {
				env.Target.IncarnationID = req.IncarnationID
			}
		}
	}
	sess, inc, rejected, err := n.loadCommandSessionTx(ctx, tx, ap, env, now)
	if err != nil || rejected != nil {
		return rejected, nil, err
	}
	if !adapter.CapabilitiesFromList(inc.Capabilities).Supports(env.Type) {
		res, _, rerr := n.rejectInTx(ctx, tx, ap, env, sess.SessionID, sess.SessionID, inc.IncarnationID, domain.CodeUnsupportedCapability, now)
		return res, nil, rerr
	}
	if sess.Adapter != adapter.NameFake {
		return n.handleManagedApprovalResolveTx(ctx, tx, ap, env, payload, sess, inc, now)
	}
	req, err := approval.GetRequest(ctx, tx, payload.ApprovalID)
	if err != nil {
		code := domain.CodeNotFound
		if de, ok := domain.AsError(err); ok {
			code = de.Code
		}
		res, _, rerr := n.rejectInTx(ctx, tx, ap, env, sess.SessionID, sess.SessionID, inc.IncarnationID, code, now)
		return res, nil, rerr
	}
	if req.SessionID != sess.SessionID {
		res, _, rerr := n.rejectInTx(ctx, tx, ap, env, sess.SessionID, sess.SessionID, inc.IncarnationID, domain.CodeInvalidState, now)
		return res, nil, rerr
	}
	outcome, err := approval.ResolveTx(ctx, tx, ap, approval.ResolveInput{
		ApprovalID:  payload.ApprovalID,
		Decision:    payload.Decision,
		CausationID: env.CommandID,
	}, now)
	if err != nil {
		return nil, nil, err
	}
	if outcome.RejectCode != "" {
		res, _, rerr := n.rejectInTx(ctx, tx, ap, env, sess.SessionID, sess.SessionID, inc.IncarnationID, outcome.RejectCode, now)
		return res, nil, rerr
	}
	actorKind, actorID := commandActor(env)
	if outcome.Execution != nil && !outcome.Idempotent {
		if err := command.InsertAcceptedTx(ctx, tx, env, sess.SessionID, inc.IncarnationID, payload.ApprovalID, now); err != nil {
			return nil, nil, err
		}
		if _, err := appendEvent(ctx, ap, sess.SessionID, EventCommandAccepted, eventstore.VisibilityMetadata, now,
			actorKind, actorID, env.CommandID, adapter.NameFake, adapter.VersionFake, sess.NativeSessionRef,
			eventPayload{CommandID: env.CommandID, Type: env.Type, ApprovalID: payload.ApprovalID, SessionID: sess.SessionID, IncarnationID: inc.IncarnationID, StreamID: sess.SessionID}); err != nil {
			return nil, nil, err
		}
		resJSON := encodeResult(resultPayload{CommandID: env.CommandID, Status: domain.CommandAccepted, ApprovalID: payload.ApprovalID, SessionID: sess.SessionID, IncarnationID: inc.IncarnationID, ExecutionID: outcome.Execution.ExecutionID, ExecutionStatus: approval.ExecutionQueued, StreamID: sess.SessionID})
		sessionID := sess.SessionID
		incarnationID := inc.IncarnationID
		execID := outcome.Execution.ExecutionID
		approvalID := payload.ApprovalID
		launch := func() {
			n.executeApprovalCommand(env, sessionID, incarnationID, approvalID, execID)
		}
		return &CommandResult{CommandID: env.CommandID, Status: domain.CommandAccepted, ResultJSON: resJSON, SessionID: sessionID, IncarnationID: incarnationID, ApprovalID: approvalID}, launch, nil
	}
	execStatus := ""
	execID := ""
	if outcome.Execution != nil {
		execStatus = outcome.Execution.Status
		execID = outcome.Execution.ExecutionID
	}
	resJSON := encodeResult(resultPayload{CommandID: env.CommandID, Status: domain.CommandCompleted, ApprovalID: payload.ApprovalID, SessionID: sess.SessionID, IncarnationID: inc.IncarnationID, ExecutionID: execID, ExecutionStatus: execStatus, Idempotent: outcome.Idempotent, StreamID: sess.SessionID})
	if err := command.InsertTerminalTx(ctx, tx, env, domain.CommandCompleted, domain.OutcomeCompleted, "", resJSON, sess.SessionID, inc.IncarnationID, payload.ApprovalID, now); err != nil {
		return nil, nil, err
	}
	if _, err := appendEvent(ctx, ap, sess.SessionID, EventCommandCompleted, eventstore.VisibilityMetadata, now,
		actorKind, actorID, env.CommandID, adapter.NameFake, adapter.VersionFake, sess.NativeSessionRef,
		eventPayload{CommandID: env.CommandID, Type: env.Type, Outcome: domain.OutcomeCompleted, ApprovalID: payload.ApprovalID, SessionID: sess.SessionID, IncarnationID: inc.IncarnationID, StreamID: sess.SessionID}); err != nil {
		return nil, nil, err
	}
	return &CommandResult{CommandID: env.CommandID, Status: domain.CommandCompleted, Outcome: domain.OutcomeCompleted, ResultJSON: resJSON, SessionID: sess.SessionID, IncarnationID: inc.IncarnationID, ApprovalID: payload.ApprovalID}, nil, nil
}

func (n *Node) failCommandTx(ctx context.Context, tx *sql.Tx, ap *eventstore.Appender, env domain.CommandEnvelope, sessionID, incarnationID, approvalID, reason string, now int64) error {
	resJSON := encodeResult(resultPayload{CommandID: env.CommandID, Status: domain.CommandFailed, ReasonCode: reason, ApprovalID: approvalID, SessionID: sessionID, IncarnationID: incarnationID, StreamID: sessionID})
	if err := command.UpdateResultTx(ctx, tx, env.CommandID, domain.CommandFailed, domain.OutcomeFailed, reason, resJSON, sessionID, incarnationID, approvalID, now); err != nil {
		return err
	}
	streamID := sessionID
	if streamID == "" {
		streamID = n.nodeStreamID()
	}
	actorKind, actorID := commandActor(env)
	_, err := appendEvent(ctx, ap, streamID, EventCommandCompleted, eventstore.VisibilityMetadata, now,
		actorKind, actorID, env.CommandID, adapter.NameFake, adapter.VersionFake, "",
		eventPayload{CommandID: env.CommandID, Type: env.Type, Outcome: domain.OutcomeFailed, ReasonCode: reason, ApprovalID: approvalID, SessionID: sessionID, IncarnationID: incarnationID, StreamID: streamID})
	return err
}

func (n *Node) executeSendPrompt(env domain.CommandEnvelope, sessionID, incarnationID string, epoch uint64, scenario []byte, nativeRef, text string) {
	res, err := n.fake.SendPrompt(n.ctx, adapter.PromptRequest{
		SessionID:        sessionID,
		IncarnationID:    incarnationID,
		NativeSessionRef: nativeRef,
		Epoch:            epoch,
		Text:             text,
		Scenario:         scenario,
	})
	if err != nil {
		if n.ctx.Err() != nil {
			return
		}
		code := domain.CodeInternal
		if de, ok := domain.AsError(err); ok {
			code = de.Code
		}
		n.mu.Lock()
		if !n.closed {
			now := domain.NowMillis(n.clock)
			var events []eventstore.Event
			_ = n.db.WithWriteTx(n.ctx, func(tx *sql.Tx) error {
				ap := eventstore.NewAppender(tx)
				if err := n.failCommandTx(context.Background(), tx, ap, env, sessionID, incarnationID, "", code, now); err != nil {
					return err
				}
				events = ap.Events()
				return nil
			})
			n.publishLocked(events)
		}
		n.mu.Unlock()
		return
	}
	n.mu.Lock()
	defer n.mu.Unlock()
	if n.closed {
		return
	}
	now := domain.NowMillis(n.clock)
	var events []eventstore.Event
	err = n.db.WithWriteTx(n.ctx, func(tx *sql.Tx) error {
		ap := eventstore.NewAppender(tx)
		sess, inc, err := n.loadCurrentSession(context.Background(), tx, sessionID)
		if err != nil {
			return err
		}
		if sess == nil || inc == nil {
			return n.failCommandTx(context.Background(), tx, ap, env, sessionID, incarnationID, "", domain.CodeNotFound, now)
		}
		if sess.CurrentIncarnationID != incarnationID || sess.ControlEpoch != epoch {
			return n.failCommandTx(context.Background(), tx, ap, env, sessionID, incarnationID, "", domain.CodeStaleEpoch, now)
		}
		if inc.State != domain.IncarnationRunning && inc.State != domain.IncarnationWaitingInput {
			return n.failCommandTx(context.Background(), tx, ap, env, sessionID, incarnationID, "", domain.CodeInvalidState, now)
		}
		actorKind, actorID := commandActor(env)
		if _, err := appendEvent(context.Background(), ap, sess.SessionID, EventMessageUser, eventstore.VisibilityContent, now,
			actorKind, actorID, env.CommandID, adapter.NameFake, adapter.VersionFake, sess.NativeSessionRef,
			eventPayload{SessionID: sess.SessionID, IncarnationID: inc.IncarnationID, Epoch: epoch, Text: text, StreamID: sess.SessionID}); err != nil {
			return err
		}
		if inc.State == domain.IncarnationWaitingInput {
			if err := n.transitionTx(context.Background(), tx, ap, sess, inc, domain.IncarnationRunning, epoch, now, env.CommandID, actorKind, actorID); err != nil {
				return err
			}
		}
		if res.Tool == nil {
			if _, err := appendEvent(context.Background(), ap, sess.SessionID, EventMessageAssistantCompleted, eventstore.VisibilityContent, now,
				"agent", adapter.NameFake, env.CommandID, adapter.NameFake, adapter.VersionFake, sess.NativeSessionRef,
				eventPayload{SessionID: sess.SessionID, IncarnationID: inc.IncarnationID, Epoch: epoch, Assistant: res.AssistantText, StreamID: sess.SessionID}); err != nil {
				return err
			}
			if err := n.transitionTx(context.Background(), tx, ap, sess, inc, domain.IncarnationWaitingInput, epoch, now, env.CommandID, actorKind, actorID); err != nil {
				return err
			}
			resJSON := encodeResult(resultPayload{SessionID: sess.SessionID, IncarnationID: inc.IncarnationID, State: domain.IncarnationWaitingInput, Epoch: epoch, Assistant: res.AssistantText, StreamID: sess.SessionID})
			if err := command.UpdateResultTx(context.Background(), tx, env.CommandID, domain.CommandCompleted, domain.OutcomeCompleted, "", resJSON, sess.SessionID, inc.IncarnationID, "", now); err != nil {
				return err
			}
			_, err := appendEvent(context.Background(), ap, sess.SessionID, EventCommandCompleted, eventstore.VisibilityMetadata, now,
				actorKind, actorID, env.CommandID, adapter.NameFake, adapter.VersionFake, sess.NativeSessionRef,
				eventPayload{CommandID: env.CommandID, Type: env.Type, Outcome: domain.OutcomeCompleted, SessionID: sess.SessionID, IncarnationID: inc.IncarnationID, StreamID: sess.SessionID})
			if err != nil {
				return err
			}
			events = ap.Events()
			return nil
		}
		spec := domain.ToolSpec{
			SpaceID:       n.cfg.SpaceID,
			NodeID:        n.cfg.NodeID,
			SessionID:     sess.SessionID,
			IncarnationID: inc.IncarnationID,
			Epoch:         epoch,
			ToolCallID:    res.Tool.ToolCallID,
			ActionKind:    res.Tool.ActionKind,
			ActionSummary: res.Tool.ActionSummary,
		}
		canonical, err := n.fake.CanonicalAction(spec)
		if err != nil {
			return err
		}
		inputHash, err := domain.ComputeApprovalInputHash(domain.ApprovalInput{
			SpaceID:         n.cfg.SpaceID,
			NodeID:          n.cfg.NodeID,
			SessionID:       sess.SessionID,
			IncarnationID:   inc.IncarnationID,
			Epoch:           epoch,
			ToolCallID:      res.Tool.ToolCallID,
			ActionKind:      res.Tool.ActionKind,
			ActionSummary:   res.Tool.ActionSummary,
			CanonicalAction: canonical,
		})
		if err != nil {
			return err
		}
		if err := n.transitionTx(context.Background(), tx, ap, sess, inc, domain.IncarnationWaitingApproval, epoch, now, env.CommandID, actorKind, actorID); err != nil {
			return err
		}
		req, created, err := approval.CreateTx(context.Background(), tx, ap, approval.CreateInput{
			SpaceID:          n.cfg.SpaceID,
			NodeID:           n.cfg.NodeID,
			SessionID:        sess.SessionID,
			IncarnationID:    inc.IncarnationID,
			ControlEpoch:     epoch,
			ToolCallID:       res.Tool.ToolCallID,
			ActionKind:       res.Tool.ActionKind,
			ActionSummary:    res.Tool.ActionSummary,
			CanonicalAction:  canonical,
			InputHash:        inputHash,
			AllowedDecisions: []string{approval.DecisionApprove, approval.DecisionDeny},
			ExpiresAt:        now + n.cfg.ApprovalTTL.Milliseconds(),
		}, now)
		if err != nil {
			return err
		}
		state := domain.IncarnationWaitingApproval
		if !created && req.Status != domain.ApprovalPending {
			if err := n.transitionTx(context.Background(), tx, ap, sess, inc, domain.IncarnationWaitingInput, epoch, now, env.CommandID, actorKind, actorID); err != nil {
				return err
			}
			state = domain.IncarnationWaitingInput
		}
		resJSON := encodeResult(resultPayload{SessionID: sess.SessionID, IncarnationID: inc.IncarnationID, State: state, Epoch: epoch, ApprovalID: req.ApprovalID, ToolCallID: res.Tool.ToolCallID, StreamID: sess.SessionID})
		if err := command.UpdateResultTx(context.Background(), tx, env.CommandID, domain.CommandCompleted, domain.OutcomeCompleted, "", resJSON, sess.SessionID, inc.IncarnationID, req.ApprovalID, now); err != nil {
			return err
		}
		_, err = appendEvent(context.Background(), ap, sess.SessionID, EventCommandCompleted, eventstore.VisibilityMetadata, now,
			actorKind, actorID, env.CommandID, adapter.NameFake, adapter.VersionFake, sess.NativeSessionRef,
			eventPayload{CommandID: env.CommandID, Type: env.Type, Outcome: domain.OutcomeCompleted, ApprovalID: req.ApprovalID, SessionID: sess.SessionID, IncarnationID: inc.IncarnationID, StreamID: sess.SessionID})
		if err != nil {
			return err
		}
		events = ap.Events()
		return nil
	})
	if err != nil {
		if de, ok := domain.AsError(err); ok && de.Code == domain.CodeApprovalConflict {
			_ = n.db.WithWriteTx(n.ctx, func(tx *sql.Tx) error {
				ap := eventstore.NewAppender(tx)
				if ferr := n.failCommandTx(context.Background(), tx, ap, env, sessionID, incarnationID, "", de.Code, now); ferr != nil {
					return ferr
				}
				events = ap.Events()
				return nil
			})
		}
	}
	n.publishLocked(events)
}

func (n *Node) executeApprovalCommand(env domain.CommandEnvelope, sessionID, incarnationID, approvalID, executionID string) {
	n.mu.Lock()
	defer n.mu.Unlock()
	if n.closed {
		return
	}
	now := domain.NowMillis(n.clock)
	var events []eventstore.Event
	err := n.db.WithWriteTx(n.ctx, func(tx *sql.Tx) error {
		ap := eventstore.NewAppender(tx)
		outcome, err := approval.ExecuteTx(context.Background(), tx, ap, n.fake, executionID, now)
		if err != nil {
			code := domain.CodeInternal
			if de, ok := domain.AsError(err); ok {
				code = de.Code
			}
			if ferr := n.failCommandTx(context.Background(), tx, ap, env, sessionID, incarnationID, approvalID, code, now); ferr != nil {
				return ferr
			}
			events = ap.Events()
			return nil
		}
		status := domain.CommandCompleted
		outcomeStr := domain.OutcomeCompleted
		reason := outcome.ReasonCode
		execStatus := outcome.Status
		if outcome.AlreadyDone {
			switch outcome.Status {
			case approval.ExecutionCompleted:
				status = domain.CommandCompleted
				outcomeStr = domain.OutcomeCompleted
				reason = ""
			case approval.ExecutionSkipped:
				status = domain.CommandCompleted
				outcomeStr = domain.OutcomeCompleted
				reason = outcome.ReasonCode
			case approval.ExecutionInterrupted:
				status = domain.CommandInterrupted
				outcomeStr = domain.OutcomeInterrupted
				reason = domain.OutcomeInterrupted
			default:
				status = domain.CommandInterrupted
				outcomeStr = domain.OutcomeInterrupted
				reason = domain.OutcomeInterrupted
			}
		} else if outcome.Status == approval.ExecutionSkipped {
			status = domain.CommandCompleted
			outcomeStr = domain.OutcomeCompleted
			reason = outcome.ReasonCode
		}
		resJSON := encodeResult(resultPayload{
			CommandID: env.CommandID, Status: status, ReasonCode: reason,
			ApprovalID: approvalID, ExecutionID: executionID, ExecutionStatus: execStatus,
			ResultCode: outcome.ResultCode, Output: outcome.Output,
			SessionID: sessionID, IncarnationID: incarnationID, StreamID: sessionID,
		})
		if err := command.UpdateResultTx(context.Background(), tx, env.CommandID, status, outcomeStr, reason, resJSON, sessionID, incarnationID, approvalID, now); err != nil {
			return err
		}
		actorKind, actorID := commandActor(env)
		_, err = appendEvent(context.Background(), ap, sessionID, EventCommandCompleted, eventstore.VisibilityMetadata, now,
			actorKind, actorID, env.CommandID, adapter.NameFake, adapter.VersionFake, "",
			eventPayload{CommandID: env.CommandID, Type: env.Type, Outcome: outcomeStr, ReasonCode: reason, ApprovalID: approvalID, ExecutionID: executionID, SessionID: sessionID, IncarnationID: incarnationID, StreamID: sessionID})
		if err != nil {
			return err
		}
		events = ap.Events()
		return nil
	})
	if err != nil {
		_ = err
	}
	n.publishLocked(events)
}

// handleSessionControlTx dispatches model and permission-mode selection. It is
// a capability gate only: when the official Driver does not declare the
// capability, the command is rejected with unsupported_capability and no
// Driver method is invoked.
func (n *Node) handleSessionControlTx(ctx context.Context, tx *sql.Tx, ap *eventstore.Appender, env domain.CommandEnvelope, now int64) (*CommandResult, func(), error) {
	payload, err := domain.DecodeSessionControlValuePayload(env.Payload)
	if err != nil {
		res, _, rerr := n.rejectNewCommandTx(ctx, tx, ap, env, domain.CodeInvalidPayload, now)
		return res, nil, rerr
	}
	sess, inc, rejected, err := n.loadCommandSessionTx(ctx, tx, ap, env, now)
	if err != nil || rejected != nil {
		return rejected, nil, err
	}
	if !adapter.CapabilitiesFromList(inc.Capabilities).Supports(env.Type) {
		res, _, err := n.rejectInTx(ctx, tx, ap, env, sess.SessionID, sess.SessionID, inc.IncarnationID, domain.CodeUnsupportedCapability, now)
		return res, nil, err
	}
	if sess.Adapter != adapter.NameFake {
		ad := n.adapterForSession(sess)
		drv, ok := ad.(adapter.Driver)
		if !ok || !drv.Descriptor().StaticCapabilities.Supports(env.Type) {
			res, _, err := n.rejectInTx(ctx, tx, ap, env, sess.SessionID, sess.SessionID, inc.IncarnationID, domain.CodeUnsupportedCapability, now)
			return res, nil, err
		}
	}
	actorKind, actorID := commandActor(env)
	resJSON := encodeResult(resultPayload{
		CommandID: env.CommandID, Status: domain.CommandCompleted, SessionID: sess.SessionID,
		IncarnationID: inc.IncarnationID, State: inc.State, Epoch: sess.ControlEpoch,
		Adapter: sess.Adapter, Model: payload.Value,
	})
	if err := command.InsertTerminalTx(ctx, tx, env, domain.CommandCompleted, domain.OutcomeCompleted, "", resJSON,
		sess.SessionID, inc.IncarnationID, "", now); err != nil {
		return nil, nil, err
	}
	if _, err := appendEvent(ctx, ap, sess.SessionID, EventCommandCompleted, eventstore.VisibilityMetadata, now,
		actorKind, actorID, env.CommandID, sess.Adapter, n.adapterVersion(sess.Adapter), sess.NativeSessionRef,
		eventPayload{CommandID: env.CommandID, Type: env.Type, Outcome: domain.OutcomeCompleted,
			SessionID: sess.SessionID, IncarnationID: inc.IncarnationID, Model: payload.Value}); err != nil {
		return nil, nil, err
	}
	return &CommandResult{
		CommandID: env.CommandID, Status: domain.CommandCompleted, Outcome: domain.OutcomeCompleted,
		ResultJSON: resJSON, SessionID: sess.SessionID, IncarnationID: inc.IncarnationID,
	}, nil, nil
}
