package runtime

import (
	"context"
	"database/sql"
	"encoding/hex"

	"github.com/lemonade-app/lemonade/internal/adapter"
	"github.com/lemonade-app/lemonade/internal/approval"
	"github.com/lemonade-app/lemonade/internal/command"
	"github.com/lemonade-app/lemonade/internal/domain"
	"github.com/lemonade-app/lemonade/internal/eventstore"
)

const (
	driftReasonMissing    = "workspace_missing"
	driftReasonMoved      = "workspace_moved"
	driftReasonBase       = "workspace_base_changed"
	driftReasonGeneration = "workspace_generation_mismatch"
	driftReasonStale      = "workspace_binding_stale"
)

// workspaceHandle is an opaque, node-local digest. It is the only form of a
// workspace location that may cross a node boundary.
func workspaceHandle(nodeID, sessionID, nativeRef string) string {
	sum := domain.SHA256([]byte(nodeID + "|" + sessionID + "|" + nativeRef))
	return hex.EncodeToString(sum)
}

func workspaceRootsDigest(config []byte) string {
	sum := domain.SHA256(config)
	return hex.EncodeToString(sum)
}

// initSessionWorkspaceBinding creates the single authoritative binding for a
// new session and returns the encoded columns for the sessions insert.
func (n *Node) initSessionWorkspaceBinding(sess *sessionRecord, now int64) ([]byte, []byte, []byte) {
	confirmed := domain.FormatConfirmTime(now)
	binding := domain.WorkspaceBinding{
		BindingID:       domain.NewID("wsb"),
		Generation:      1,
		Status:          domain.WorkspaceBindingBound,
		LeaseEpoch:      1,
		ControlEpoch:    sess.ControlEpoch,
		LastConfirmedAt: confirmed,
		DriftReasons:    []string{},
	}
	handle := workspaceHandle(n.cfg.NodeID, sess.SessionID, sess.NativeSessionRef)
	ref := domain.WorkspaceRef{
		NodeID:              n.cfg.NodeID,
		WorkspaceID:         sess.SessionID,
		RootsDigest:         workspaceRootsDigest(sess.AdapterConfig),
		IsolationPreference: "session",
		CwdHandle:           handle,
		VerifiedAt:          confirmed,
		Worktrees:           []domain.WorktreeRef{},
	}
	sess.WorkspaceBinding = &binding
	sess.RequestedWorkspaceRef = &ref
	execution := ref
	execution.Worktrees = append([]domain.WorktreeRef(nil), ref.Worktrees...)
	sess.ExecutionWorkspaceRef = &execution
	bindingRaw, _ := domain.EncodeWorkspaceBinding(binding)
	requestedRaw, _ := domain.EncodeWorkspaceRef(ref)
	executionRaw, _ := domain.EncodeWorkspaceRef(execution)
	return bindingRaw, requestedRaw, executionRaw
}

// bindingOf returns a conservative default for legacy sessions that predate
// the binding columns. Modern sessions always persist a binding at start.
func bindingOf(sess *sessionRecord) domain.WorkspaceBinding {
	if sess != nil && sess.WorkspaceBinding != nil {
		return *sess.WorkspaceBinding
	}
	return domain.WorkspaceBinding{
		BindingID:       "wsb-legacy",
		Generation:      1,
		Status:          domain.WorkspaceBindingBound,
		LeaseEpoch:      1,
		ControlEpoch:    1,
		LastConfirmedAt: "",
		DriftReasons:    []string{},
	}
}

// workspaceWriteGuard is the synchronous fence run before any write command
// reaches a Driver. Zero-valued preconditions are wildcards for backward
// compatibility; non-zero values must match the persisted binding exactly.
func workspaceWriteGuard(env domain.CommandEnvelope, sess *sessionRecord) string {
	b := bindingOf(sess)
	if b.Status == domain.WorkspaceBindingStale || b.Status == domain.WorkspaceBindingRebind || domain.WorkspaceBindingTerminal(b.Status) {
		return domain.CodeWorkspaceStale
	}
	if env.Preconditions.WorkspaceGeneration != 0 && env.Preconditions.WorkspaceGeneration != b.Generation {
		return domain.CodeWorkspaceDriftDetected
	}
	if env.Preconditions.LeaseEpoch != 0 && env.Preconditions.LeaseEpoch != b.LeaseEpoch {
		return domain.CodeWorkspaceStale
	}
	return ""
}

// computeDriftReasons rechecks the execution reference against the current
// node-local facts without touching the workspace or the Driver.
func (n *Node) computeDriftReasons(sess *sessionRecord, b domain.WorkspaceBinding) []string {
	var reasons []string
	ref := sess.ExecutionWorkspaceRef
	if ref == nil || ref.CwdHandle == "" {
		return append(reasons, driftReasonMissing)
	}
	if ref.CwdHandle != workspaceHandle(n.cfg.NodeID, sess.SessionID, sess.NativeSessionRef) {
		reasons = append(reasons, driftReasonMoved)
	}
	if ref.RootsDigest != "" && ref.RootsDigest != workspaceRootsDigest(sess.AdapterConfig) {
		reasons = append(reasons, driftReasonBase)
	}
	return reasons
}

// emitWorkspaceBindingEvent writes one workspace.binding.* event into the
// existing subscription stream. Payload fields are all safe summaries.
func (n *Node) emitWorkspaceBindingEvent(ctx context.Context, ap *eventstore.Appender, sess *sessionRecord,
	eventType string, env domain.CommandEnvelope, b domain.WorkspaceBinding, reasons []string, now int64, reason string) error {
	actorKind, actorID := commandActor(env)
	_, err := appendEvent(ctx, ap, sess.SessionID, eventType, eventstore.VisibilityMetadata, now,
		actorKind, actorID, env.CommandID, sess.Adapter, n.adapterVersion(sess.Adapter), sess.NativeSessionRef,
		eventPayload{
			SessionID:           sess.SessionID,
			CommandID:           env.CommandID,
			WorkspaceBindingID:  b.BindingID,
			WorkspaceGeneration: b.Generation,
			WorkspaceLeaseEpoch: b.LeaseEpoch,
			WorkspaceStatus:     b.Status,
			LastConfirmedAt:     b.LastConfirmedAt,
			DriftReasons:        append([]string(nil), reasons...),
			RebindCount:         b.RebindCount,
			Reason:              reason,
		})
	return err
}

func (n *Node) storeWorkspaceBindingTx(ctx context.Context, tx *sql.Tx, sessionID string, b domain.WorkspaceBinding, execution *domain.WorkspaceRef) error {
	raw, err := domain.EncodeWorkspaceBinding(b)
	if err != nil {
		return err
	}
	if execution != nil {
		eref, err := domain.EncodeWorkspaceRef(*execution)
		if err != nil {
			return err
		}
		if _, err := tx.ExecContext(ctx, `UPDATE sessions SET workspace_binding = ?, workspace_execution_ref = ?, updated_at = ? WHERE session_id = ?`,
			raw, eref, domain.NowMillis(n.clock), sessionID); err != nil {
			return domain.Err(domain.CodeInternal)
		}
		return nil
	}
	if _, err := tx.ExecContext(ctx, `UPDATE sessions SET workspace_binding = ?, updated_at = ? WHERE session_id = ?`,
		raw, domain.NowMillis(n.clock), sessionID); err != nil {
		return domain.Err(domain.CodeInternal)
	}
	return nil
}

// handleWorkspaceVerifyTx is a read-only recheck. It never rebinds or changes
// the execution cwd. On drift it marks the binding stale so write commands are
// fenced, and it always returns a deterministic drift report.
func (n *Node) handleWorkspaceVerifyTx(ctx context.Context, tx *sql.Tx, ap *eventstore.Appender, env domain.CommandEnvelope, now int64) (*CommandResult, func(), error) {
	payload, err := domain.DecodeWorkspaceVerifyPayload(env.Payload)
	if err != nil || env.Target.SessionID == "" {
		res, _, rerr := n.rejectNewCommandTx(ctx, tx, ap, env, domain.CodeInvalidPayload, now)
		return res, nil, rerr
	}
	sess, err := loadSessionQ(ctx, tx, env.Target.SessionID)
	if err != nil {
		return nil, nil, err
	}
	if sess == nil {
		res, _, rerr := n.rejectNewCommandTx(ctx, tx, ap, env, domain.CodeWorkspaceMissing, now)
		return res, nil, rerr
	}
	b := bindingOf(sess)
	reasons := append([]string(nil), b.DriftReasons...)
	if payload.ExpectedGeneration != 0 && payload.ExpectedGeneration != b.Generation {
		reasons = append(reasons, driftReasonGeneration)
	}
	reasons = append(reasons, n.computeDriftReasons(sess, b)...)
	drifted := len(reasons) > 0
	eventType := EventWorkspaceBindingVerified
	if drifted {
		eventType = EventWorkspaceBindingDriftDetected
	}
	if err := n.emitWorkspaceBindingEvent(ctx, ap, sess, eventType, env, b, reasons, now, payload.Reason); err != nil {
		return nil, nil, err
	}
	status := b.Status
	if drifted && b.Status == domain.WorkspaceBindingBound {
		updated := b
		updated.Status = domain.WorkspaceBindingStale
		updated.DriftReasons = append([]string(nil), reasons...)
		if err := n.storeWorkspaceBindingTx(ctx, tx, sess.SessionID, updated, nil); err != nil {
			return nil, nil, err
		}
		if err := n.emitWorkspaceBindingEvent(ctx, ap, sess, EventWorkspaceBindingStaleMarked, env, updated, reasons, now, payload.Reason); err != nil {
			return nil, nil, err
		}
		status = updated.Status
	}
	resJSON := encodeResult(resultPayload{
		CommandID: env.CommandID, Status: domain.CommandCompleted,
		SessionID: sess.SessionID, WorkspaceBindingID: b.BindingID,
		WorkspaceGeneration: b.Generation, WorkspaceStatus: status,
		LastConfirmedAt: b.LastConfirmedAt, DriftReasons: reasons, Drifted: drifted,
	})
	if err := command.InsertTerminalTx(ctx, tx, env, domain.CommandCompleted, domain.OutcomeCompleted, "", resJSON, sess.SessionID, sess.CurrentIncarnationID, "", now); err != nil {
		return nil, nil, err
	}
	actorKind, actorID := commandActor(env)
	if _, err := appendEvent(ctx, ap, sess.SessionID, EventCommandCompleted, eventstore.VisibilityMetadata, now,
		actorKind, actorID, env.CommandID, sess.Adapter, n.adapterVersion(sess.Adapter), sess.NativeSessionRef,
		eventPayload{CommandID: env.CommandID, Type: env.Type, Outcome: domain.OutcomeCompleted, SessionID: sess.SessionID,
			WorkspaceGeneration: b.Generation, WorkspaceStatus: status}); err != nil {
		return nil, nil, err
	}
	return &CommandResult{
		CommandID: env.CommandID, Status: domain.CommandCompleted, Outcome: domain.OutcomeCompleted,
		ResultJSON: resJSON, SessionID: sess.SessionID, IncarnationID: sess.CurrentIncarnationID,
	}, nil, nil
}

// handleSessionRebindTx is phase one of an explicit rebind. It only marks the
// binding as rebind and accepts the command. The execution cwd never changes
// here and never changes implicitly.
func (n *Node) handleSessionRebindTx(ctx context.Context, tx *sql.Tx, ap *eventstore.Appender, env domain.CommandEnvelope, now int64) (*CommandResult, func(), error) {
	payload, err := domain.DecodeSessionRebindWorkspacePayload(env.Payload)
	if err != nil || env.Target.SessionID == "" {
		res, _, rerr := n.rejectNewCommandTx(ctx, tx, ap, env, domain.CodeInvalidPayload, now)
		return res, nil, rerr
	}
	sess, err := loadSessionQ(ctx, tx, env.Target.SessionID)
	if err != nil {
		return nil, nil, err
	}
	if sess == nil {
		res, _, rerr := n.rejectNewCommandTx(ctx, tx, ap, env, domain.CodeWorkspaceMissing, now)
		return res, nil, rerr
	}
	b := bindingOf(sess)
	if domain.WorkspaceBindingTerminal(b.Status) || b.Status == domain.WorkspaceBindingStale {
		res, _, rerr := n.rejectInTx(ctx, tx, ap, env, sess.SessionID, sess.SessionID, sess.CurrentIncarnationID, domain.CodeWorkspaceStale, now)
		return res, nil, rerr
	}
	if payload.ExpectedGeneration != 0 && payload.ExpectedGeneration != b.Generation {
		res, _, rerr := n.rejectInTx(ctx, tx, ap, env, sess.SessionID, sess.SessionID, sess.CurrentIncarnationID, domain.CodeWorkspaceDriftDetected, now)
		return res, nil, rerr
	}
	if payload.ConfirmRisk != domain.ConfirmRiskToken {
		res, _, rerr := n.rejectInTx(ctx, tx, ap, env, sess.SessionID, sess.SessionID, sess.CurrentIncarnationID, domain.CodeWorkspaceRebindConflict, now)
		return res, nil, rerr
	}
	ad := n.adapterForSession(sess)
	if ad != nil {
		if drv, ok := ad.(adapter.Driver); ok {
			if drv.Descriptor().ControlMode == adapter.ControlReadOnly {
				res, _, rerr := n.rejectInTx(ctx, tx, ap, env, sess.SessionID, sess.SessionID, sess.CurrentIncarnationID, domain.CodeUnsupportedRebind, now)
				return res, nil, rerr
			}
		}
	}
	pending := b
	pending.Status = domain.WorkspaceBindingRebind
	pending.DriftReasons = []string{}
	if err := n.storeWorkspaceBindingTx(ctx, tx, sess.SessionID, pending, nil); err != nil {
		return nil, nil, err
	}
	if err := n.emitWorkspaceBindingEvent(ctx, ap, sess, EventWorkspaceBindingRebindAccepted, env, pending, nil, now, payload.Reason); err != nil {
		return nil, nil, err
	}
	if err := n.acceptManagedTx(ctx, tx, ap, env, sess.SessionID, sess.SessionID, sess.CurrentIncarnationID, "", sess.Adapter, sess.NativeSessionRef, now); err != nil {
		return nil, nil, err
	}
	resJSON := encodeResult(resultPayload{
		CommandID: env.CommandID, Status: domain.CommandAccepted, SessionID: sess.SessionID,
		WorkspaceBindingID: b.BindingID, WorkspaceGeneration: pending.Generation, WorkspaceStatus: pending.Status,
	})
	sessionID := sess.SessionID
	generation := b.Generation
	return &CommandResult{
		CommandID: env.CommandID, Status: domain.CommandAccepted,
		ResultJSON: resJSON, SessionID: sessionID, IncarnationID: sess.CurrentIncarnationID,
	}, func() { n.executeSessionRebind(env, sessionID, payload.Mode, generation, payload.Reason) }, nil
}

// executeSessionRebind is phase two. It converges the binding to a new
// generation and invalidates every command and approval issued under the old
// one. No process cwd is changed.
func (n *Node) executeSessionRebind(env domain.CommandEnvelope, sessionID, mode string, expectedGeneration uint64, reason string) {
	now := domain.NowMillis(n.clock)
	var events []eventstore.Event
	err := n.applyManagedTx(func(ctx context.Context, tx *sql.Tx, ap *eventstore.Appender) error {
		sess, err := loadSessionQ(ctx, tx, sessionID)
		if err != nil {
			return err
		}
		if sess == nil {
			return domain.Err(domain.CodeWorkspaceMissing)
		}
		b := bindingOf(sess)
		if b.Status != domain.WorkspaceBindingRebind || b.Generation != expectedGeneration {
			return domain.Err(domain.CodeWorkspaceRebindConflict)
		}
		newGeneration := b.Generation + 1
		updated := b
		updated.Generation = newGeneration
		updated.LeaseEpoch = b.LeaseEpoch + 1
		updated.ControlEpoch = sess.ControlEpoch + 1
		updated.Status = domain.WorkspaceBindingBound
		updated.LastConfirmedAt = domain.FormatConfirmTime(now)
		updated.DriftReasons = []string{}
		updated.RebindCount = b.RebindCount + 1

		var execution *domain.WorkspaceRef
		if mode == domain.RebindModeNodeIsolated {
			ref := domain.WorkspaceRef{}
			if sess.ExecutionWorkspaceRef != nil {
				ref = *sess.ExecutionWorkspaceRef
			}
			ref.WorkspaceID = domain.NewID("ws")
			ref.CwdHandle = workspaceHandle(n.cfg.NodeID, sessionID, ref.WorkspaceID)
			ref.VerifiedAt = updated.LastConfirmedAt
			ref.Worktrees = append([]domain.WorktreeRef(nil), ref.Worktrees...)
			execution = &ref
		}
		if err := n.storeWorkspaceBindingTx(ctx, tx, sessionID, updated, execution); err != nil {
			return err
		}
		if _, err := tx.ExecContext(ctx, `UPDATE sessions SET control_epoch = ?, updated_at = ? WHERE session_id = ?`,
			updated.ControlEpoch, now, sessionID); err != nil {
			return domain.Err(domain.CodeInternal)
		}
		if _, err := approval.SupersedePendingTx(ctx, tx, ap, sessionID, sess.CurrentIncarnationID, now, env.CommandID); err != nil {
			return err
		}
		if err := n.emitWorkspaceBindingEvent(ctx, ap, sess, EventWorkspaceBindingRebindCompleted, env, updated, nil, now, reason); err != nil {
			return err
		}
		events = ap.Events()
		actorKind, actorID := commandActor(env)
		resJSON := encodeResult(resultPayload{
			CommandID: env.CommandID, Status: domain.CommandCompleted, SessionID: sessionID,
			WorkspaceBindingID: updated.BindingID, WorkspaceGeneration: updated.Generation,
			WorkspaceStatus: updated.Status, LastConfirmedAt: updated.LastConfirmedAt,
		})
		if err := command.UpdateResultTx(ctx, tx, env.CommandID, domain.CommandCompleted, domain.OutcomeCompleted, "", resJSON,
			sessionID, sess.CurrentIncarnationID, "", now); err != nil {
			return err
		}
		if _, err := appendEvent(ctx, ap, sessionID, EventCommandCompleted, eventstore.VisibilityMetadata, now,
			actorKind, actorID, env.CommandID, sess.Adapter, n.adapterVersion(sess.Adapter), sess.NativeSessionRef,
			eventPayload{CommandID: env.CommandID, Type: env.Type, Outcome: domain.OutcomeCompleted,
				SessionID: sessionID, WorkspaceGeneration: updated.Generation, WorkspaceStatus: updated.Status}); err != nil {
			return err
		}
		return nil
	})
	if err != nil {
		_ = n.applyManagedTx(func(ctx context.Context, tx *sql.Tx, ap *eventstore.Appender) error {
			sess, serr := loadSessionQ(ctx, tx, sessionID)
			if serr != nil || sess == nil {
				return serr
			}
			b := bindingOf(sess)
			failed := b
			failed.Status = domain.WorkspaceBindingStale
			failed.DriftReasons = []string{domain.CodeWorkspaceRebindConflict}
			if serr := n.storeWorkspaceBindingTx(ctx, tx, sessionID, failed, nil); serr != nil {
				return serr
			}
			if serr := n.emitWorkspaceBindingEvent(ctx, ap, sess, EventWorkspaceBindingRebindFailed, env, failed, failed.DriftReasons, now, reason); serr != nil {
				return serr
			}
			if serr := n.failCommandTx(ctx, tx, ap, env, sessionID, sess.CurrentIncarnationID, "", domain.CodeWorkspaceRebindConflict, now); serr != nil {
				return serr
			}
			events = ap.Events()
			return nil
		})
	}
	n.publishLocked(events)
}

// handleSessionForkTx copies the transcript into a fresh session and archives
// the original binding. The original session becomes read-only by virtue of
// its terminal forked binding.
func (n *Node) handleSessionForkTx(ctx context.Context, tx *sql.Tx, ap *eventstore.Appender, env domain.CommandEnvelope, now int64) (*CommandResult, func(), error) {
	// Legacy callers probed "session.fork" as an unknown command with no
	// target and no payload. Preserve that stable rejection.
	if env.Target.SessionID == "" && len(env.Payload) == 0 {
		res, _, rerr := n.rejectNewCommandTx(ctx, tx, ap, env, domain.CodeUnsupportedCapability, now)
		return res, nil, rerr
	}
	payload, err := domain.DecodeSessionForkPayload(env.Payload)
	if err != nil || env.Target.SessionID == "" {
		res, _, rerr := n.rejectNewCommandTx(ctx, tx, ap, env, domain.CodeInvalidPayload, now)
		return res, nil, rerr
	}
	sess, err := loadSessionQ(ctx, tx, env.Target.SessionID)
	if err != nil {
		return nil, nil, err
	}
	if sess == nil {
		res, _, rerr := n.rejectNewCommandTx(ctx, tx, ap, env, domain.CodeWorkspaceMissing, now)
		return res, nil, rerr
	}
	b := bindingOf(sess)
	if domain.WorkspaceBindingTerminal(b.Status) || b.Status == domain.WorkspaceBindingStale {
		res, _, rerr := n.rejectInTx(ctx, tx, ap, env, sess.SessionID, sess.SessionID, sess.CurrentIncarnationID, domain.CodeWorkspaceStale, now)
		return res, nil, rerr
	}
	if payload.ExpectedGeneration != 0 && payload.ExpectedGeneration != b.Generation {
		res, _, rerr := n.rejectInTx(ctx, tx, ap, env, sess.SessionID, sess.SessionID, sess.CurrentIncarnationID, domain.CodeWorkspaceDriftDetected, now)
		return res, nil, rerr
	}
	newSessionID := domain.NewID("ses")
	newIncarnationID := domain.NewID("inc")
	newSess := &sessionRecord{
		SessionID: newSessionID, Adapter: sess.Adapter, NativeSessionRef: sess.NativeSessionRef,
		CurrentIncarnationID: newIncarnationID, ControlEpoch: 1,
		AdapterConfig: append([]byte(nil), sess.AdapterConfig...), ModelLabel: sess.ModelLabel,
		ObservedSource: sess.ObservedSource, CreatedAt: now, UpdatedAt: now,
	}
	bindingRaw, requestedRaw, executionRaw := n.initSessionWorkspaceBinding(newSess, now)
	if _, err := tx.ExecContext(ctx, `INSERT INTO sessions(session_id, adapter, native_session_ref, current_incarnation_id, control_epoch, adapter_config, observed_source, model_label, created_at, updated_at, workspace_binding, workspace_requested_ref, workspace_execution_ref)
		VALUES(?,?,?,?,?,?,?,?,?,?,?,?,?)`, newSess.SessionID, newSess.Adapter, newSess.NativeSessionRef, newSess.CurrentIncarnationID,
		newSess.ControlEpoch, newSess.AdapterConfig, newSess.ObservedSource, newSess.ModelLabel, now, now,
		bindingRaw, requestedRaw, executionRaw); err != nil {
		return nil, nil, domain.Err(domain.CodeInternal)
	}
	if _, err := n.insertIncarnationTx(ctx, tx, newSess, newIncarnationID, 1, now, []string{}); err != nil {
		return nil, nil, err
	}
	transcript, err := eventstore.ListAfter(ctx, tx, sess.SessionID, 0, 0)
	if err != nil {
		return nil, nil, err
	}
	for _, ev := range transcript {
		if _, err := eventstore.AppendTx(ctx, tx, eventstore.AppendInput{
			StreamID: newSessionID, Type: ev.Type, OccurredAt: ev.OccurredAt,
			ActorKind: ev.ActorKind, ActorID: ev.ActorID, CausationID: ev.CausationID,
			AdapterName: ev.AdapterName, AdapterVersion: ev.AdapterVersion,
			NativeSessionID: ev.NativeSessionID, NativeCursor: ev.NativeCursor,
			Visibility: ev.Visibility, Payload: append([]byte(nil), ev.Payload...),
		}); err != nil {
			return nil, nil, err
		}
	}
	archived := b
	archived.Status = domain.WorkspaceBindingArchived
	archived.DriftReasons = []string{}
	if err := n.storeWorkspaceBindingTx(ctx, tx, sess.SessionID, archived, nil); err != nil {
		return nil, nil, err
	}
	if err := n.emitWorkspaceBindingEvent(ctx, ap, sess, EventWorkspaceBindingForked, env, archived, nil, now, payload.Reason+":"+newSessionID); err != nil {
		return nil, nil, err
	}
	resJSON := encodeResult(resultPayload{
		CommandID: env.CommandID, Status: domain.CommandCompleted, SessionID: newSessionID,
		TargetSessionID: newSessionID, WorkspaceGeneration: b.Generation, WorkspaceStatus: archived.Status,
	})
	if err := command.InsertTerminalTx(ctx, tx, env, domain.CommandCompleted, domain.OutcomeCompleted, "", resJSON,
		newSessionID, newIncarnationID, "", now); err != nil {
		return nil, nil, err
	}
	actorKind, actorID := commandActor(env)
	if _, err := appendEvent(ctx, ap, newSessionID, EventCommandCompleted, eventstore.VisibilityMetadata, now,
		actorKind, actorID, env.CommandID, sess.Adapter, n.adapterVersion(sess.Adapter), sess.NativeSessionRef,
		eventPayload{CommandID: env.CommandID, Type: env.Type, Outcome: domain.OutcomeCompleted,
			SessionID: newSessionID, TargetSessionID: newSessionID}); err != nil {
		return nil, nil, err
	}
	return &CommandResult{
		CommandID: env.CommandID, Status: domain.CommandCompleted, Outcome: domain.OutcomeCompleted,
		ResultJSON: resJSON, SessionID: newSessionID, IncarnationID: newIncarnationID,
	}, nil, nil
}
