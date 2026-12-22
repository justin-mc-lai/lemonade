package runtime

import (
	"context"
	"database/sql"
	"strings"
	"time"

	"github.com/lemonade-app/lemonade/internal/adapter"
	"github.com/lemonade-app/lemonade/internal/approval"
	"github.com/lemonade-app/lemonade/internal/command"
	"github.com/lemonade-app/lemonade/internal/domain"
	"github.com/lemonade-app/lemonade/internal/eventstore"
)

const (
	managedLifecycleTimeout = 30 * time.Second
	managedTurnTimeout      = 5 * time.Minute
)

func managedErrorCode(err error) string {
	if de, ok := domain.AsError(err); ok {
		switch de.Code {
		case domain.CodeAgentUnavailable, domain.CodeAgentProtocolError, domain.CodeInvalidState,
			domain.CodeUnsupportedCapability, domain.CodeNotFound, domain.CodeInvalidPayload:
			return de.Code
		}
	}
	return domain.CodeAgentProtocolError
}

func managedApprovalErrorCode(err error) string {
	if de, ok := domain.AsError(err); ok && de.Code == domain.CodeAgentUnavailable {
		return domain.CodeAgentUnavailable
	}
	return domain.CodeAgentProtocolError
}

func normalizeDecisionString(d string) string {
	switch d {
	case "approve", "approved":
		return adapter.DecisionApprove
	case "deny", "denied":
		return adapter.DecisionDeny
	}
	return d
}

func (n *Node) applyManagedTx(fn func(ctx context.Context, tx *sql.Tx, ap *eventstore.Appender) error) error {
	n.mu.Lock()
	defer n.mu.Unlock()
	if n.closed {
		return domain.Err(domain.CodeInternal)
	}
	var events []eventstore.Event
	err := n.db.WithWriteTx(n.ctx, func(tx *sql.Tx) error {
		ap := eventstore.NewAppender(tx)
		if err := fn(context.Background(), tx, ap); err != nil {
			return err
		}
		events = ap.Events()
		return nil
	})
	if err != nil {
		return err
	}
	n.publishLocked(events)
	return nil
}

func (n *Node) acceptManagedTx(ctx context.Context, tx *sql.Tx, ap *eventstore.Appender, env domain.CommandEnvelope, streamID, sessionID, incarnationID, approvalID, adapterName, nativeRef string, now int64) error {
	if err := command.InsertAcceptedTx(ctx, tx, env, sessionID, incarnationID, approvalID, now); err != nil {
		return err
	}
	actorKind, actorID := commandActor(env)
	_, err := appendEvent(ctx, ap, streamID, EventCommandAccepted, eventstore.VisibilityMetadata, now,
		actorKind, actorID, env.CommandID, adapterName, n.adapterVersion(adapterName), nativeRef,
		eventPayload{CommandID: env.CommandID, Type: env.Type, ApprovalID: approvalID, SessionID: sessionID, IncarnationID: incarnationID, StreamID: streamID})
	return err
}

func (n *Node) managedFailCommandTx(ctx context.Context, tx *sql.Tx, ap *eventstore.Appender, env domain.CommandEnvelope, sessionID, incarnationID, approvalID, streamID, adapterName, nativeRef, reason string, now int64) error {
	if streamID == "" {
		streamID = n.nodeStreamID()
	}
	resJSON := encodeResult(resultPayload{CommandID: env.CommandID, Status: domain.CommandFailed, ReasonCode: reason, ApprovalID: approvalID, SessionID: sessionID, IncarnationID: incarnationID, StreamID: streamID})
	if err := command.UpdateResultTx(ctx, tx, env.CommandID, domain.CommandFailed, domain.OutcomeFailed, reason, resJSON, sessionID, incarnationID, approvalID, now); err != nil {
		return err
	}
	actorKind, actorID := commandActor(env)
	_, err := appendEvent(ctx, ap, streamID, EventCommandCompleted, eventstore.VisibilityMetadata, now,
		actorKind, actorID, env.CommandID, adapterName, n.adapterVersion(adapterName), nativeRef,
		eventPayload{CommandID: env.CommandID, Type: env.Type, Outcome: domain.OutcomeFailed, ReasonCode: reason, ApprovalID: approvalID, SessionID: sessionID, IncarnationID: incarnationID, StreamID: streamID})
	return err
}

func (n *Node) managedInterruptCommandTx(ctx context.Context, tx *sql.Tx, ap *eventstore.Appender, env domain.CommandEnvelope, sessionID, incarnationID, approvalID, streamID, adapterName, nativeRef string, now int64) error {
	if streamID == "" {
		streamID = n.nodeStreamID()
	}
	reason := domain.OutcomeInterrupted
	resJSON := encodeResult(resultPayload{CommandID: env.CommandID, Status: domain.CommandInterrupted, ReasonCode: reason, ApprovalID: approvalID, SessionID: sessionID, IncarnationID: incarnationID, StreamID: streamID})
	if err := command.UpdateResultTx(ctx, tx, env.CommandID, domain.CommandInterrupted, domain.OutcomeInterrupted, reason, resJSON, sessionID, incarnationID, approvalID, now); err != nil {
		return err
	}
	actorKind, actorID := commandActor(env)
	_, err := appendEvent(ctx, ap, streamID, EventCommandCompleted, eventstore.VisibilityMetadata, now,
		actorKind, actorID, env.CommandID, adapterName, n.adapterVersion(adapterName), nativeRef,
		eventPayload{CommandID: env.CommandID, Type: env.Type, Outcome: domain.OutcomeInterrupted, ReasonCode: reason, ApprovalID: approvalID, SessionID: sessionID, IncarnationID: incarnationID, StreamID: streamID})
	return err
}

func (n *Node) managedCompleteCommandTx(ctx context.Context, tx *sql.Tx, ap *eventstore.Appender, env domain.CommandEnvelope, sessionID, incarnationID, approvalID, streamID, adapterName, nativeRef string, payload resultPayload, now int64) ([]byte, error) {
	if streamID == "" {
		streamID = sessionID
	}
	if payload.CommandID == "" {
		payload.CommandID = env.CommandID
	}
	if payload.Status == "" {
		payload.Status = domain.CommandCompleted
	}
	if payload.SessionID == "" {
		payload.SessionID = sessionID
	}
	if payload.IncarnationID == "" {
		payload.IncarnationID = incarnationID
	}
	if payload.StreamID == "" {
		payload.StreamID = streamID
	}
	resJSON := encodeResult(payload)
	if err := command.UpdateResultTx(ctx, tx, env.CommandID, domain.CommandCompleted, domain.OutcomeCompleted, "", resJSON, sessionID, incarnationID, approvalID, now); err != nil {
		return nil, err
	}
	actorKind, actorID := commandActor(env)
	if _, err := appendEvent(ctx, ap, streamID, EventCommandCompleted, eventstore.VisibilityMetadata, now,
		actorKind, actorID, env.CommandID, adapterName, n.adapterVersion(adapterName), nativeRef,
		eventPayload{CommandID: env.CommandID, Type: env.Type, Outcome: domain.OutcomeCompleted, ApprovalID: approvalID, SessionID: sessionID, IncarnationID: incarnationID, StreamID: streamID}); err != nil {
		return nil, err
	}
	return resJSON, nil
}

func (n *Node) failAsync(env domain.CommandEnvelope, sessionID, incarnationID, approvalID, streamID, adapterName, nativeRef, reason string) {
	if n.ctx.Err() != nil {
		return
	}
	now := domain.NowMillis(n.clock)
	_ = n.applyManagedTx(func(ctx context.Context, tx *sql.Tx, ap *eventstore.Appender) error {
		return n.managedFailCommandTx(ctx, tx, ap, env, sessionID, incarnationID, approvalID, streamID, adapterName, nativeRef, reason, now)
	})
}

func (n *Node) adapterForSession(sess *sessionRecord) adapter.Adapter {
	if sess == nil {
		return nil
	}
	return n.adapterByName(sess.Adapter)
}

// ---- start ----

func (n *Node) handleManagedStartTx(ctx context.Context, tx *sql.Tx, ap *eventstore.Appender, env domain.CommandEnvelope, payload domain.SessionStartPayload, ad adapter.Adapter, now int64) (*CommandResult, func(), error) {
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
	incarnationID := domain.NewID("inc")
	if err := n.acceptManagedTx(ctx, tx, ap, env, sessionID, sessionID, "", "", ad.Name(), "", now); err != nil {
		return nil, nil, err
	}
	acceptedJSON := encodeResult(resultPayload{CommandID: env.CommandID, Status: domain.CommandAccepted, SessionID: sessionID, StreamID: sessionID, Adapter: ad.Name()})
	launch := func() {
		n.executeManagedStart(env, sessionID, incarnationID, payload, ad)
	}
	return &CommandResult{CommandID: env.CommandID, Status: domain.CommandAccepted, ResultJSON: acceptedJSON, SessionID: sessionID}, launch, nil
}

func (n *Node) executeManagedStart(env domain.CommandEnvelope, sessionID, incarnationID string, payload domain.SessionStartPayload, ad adapter.Adapter) {
	ctx, cancel := context.WithTimeout(n.ctx, managedLifecycleTimeout)
	start, err := ad.StartSession(ctx, sessionID, payload.Scenario)
	cancel()
	if err != nil {
		if n.ctx.Err() != nil {
			return
		}
		n.failAsync(env, sessionID, "", "", sessionID, ad.Name(), "", managedErrorCode(err))
		n.cleanupDraftSandbox(payload.Scenario)
		return
	}
	caps := effectiveDriverCapabilities(ad, start.Capabilities).List()
	if len(caps) == 0 {
		caps = effectiveDriverCapabilities(ad, ad.Capabilities()).List()
	}
	now := domain.NowMillis(n.clock)
	txErr := n.applyManagedTx(func(ctx context.Context, tx *sql.Tx, ap *eventstore.Appender) error {
		existing, err := loadSessionQ(ctx, tx, sessionID)
		if err != nil {
			return err
		}
		if existing != nil {
			return domain.Err(domain.CodeInternal)
		}
		epoch := uint64(1)
		sess := &sessionRecord{
			SessionID: sessionID, Adapter: ad.Name(), NativeSessionRef: start.NativeSessionRef,
			CurrentIncarnationID: incarnationID, ControlEpoch: epoch,
			AdapterConfig: nonNilBytes(payload.Scenario), ModelLabel: start.ModelLabel,
			CreatedAt: now, UpdatedAt: now,
		}
		bindingRaw, requestedRaw, executionRaw := n.initSessionWorkspaceBinding(sess, now)
		if _, err := tx.ExecContext(ctx, `INSERT INTO sessions(session_id, adapter, native_session_ref, current_incarnation_id, control_epoch, adapter_config, observed_source, model_label, created_at, updated_at, workspace_binding, workspace_requested_ref, workspace_execution_ref)
			VALUES(?,?,?,?,?,?,?,?,?,?,?,?,?)`, sess.SessionID, sess.Adapter, sess.NativeSessionRef, sess.CurrentIncarnationID, sess.ControlEpoch, sess.AdapterConfig, sess.ObservedSource, sess.ModelLabel, now, now, bindingRaw, requestedRaw, executionRaw); err != nil {
			return domain.Err(domain.CodeInternal)
		}
		inc, err := n.insertIncarnationTx(ctx, tx, sess, incarnationID, epoch, now, caps)
		if err != nil {
			return err
		}
		actorKind, actorID := commandActor(env)
		version := n.adapterVersion(ad.Name())
		if _, err := appendEvent(ctx, ap, sessionID, EventSessionIncarnationCreated, eventstore.VisibilityMetadata, now,
			actorKind, actorID, env.CommandID, ad.Name(), version, start.NativeSessionRef,
			eventPayload{
				SessionID: sessionID, IncarnationID: incarnationID, Epoch: epoch,
				Adapter: ad.Name(), NativeSessionRef: start.NativeSessionRef, Capabilities: caps,
				ModelLabel: start.ModelLabel, StreamID: sessionID,
			}); err != nil {
			return err
		}
		if err := n.transitionTx(ctx, tx, ap, sess, inc, domain.IncarnationRunning, epoch, now, env.CommandID, actorKind, actorID); err != nil {
			return err
		}
		_, err = n.managedCompleteCommandTx(ctx, tx, ap, env, sessionID, incarnationID, "", sessionID, ad.Name(), start.NativeSessionRef, resultPayload{
			State: domain.IncarnationRunning, Epoch: epoch, Capabilities: caps,
			NativeSessionRef: start.NativeSessionRef, Adapter: ad.Name(), ModelLabel: start.ModelLabel,
		}, now)
		return err
	})
	if txErr != nil {
		sctx, scancel := context.WithTimeout(context.Background(), managedLifecycleTimeout)
		_ = ad.Stop(sctx, sessionID)
		scancel()
		n.cleanupDraftSandbox(payload.Scenario)
	}
}

// ---- restore ----

func (n *Node) handleSessionRestoreTx(ctx context.Context, tx *sql.Tx, ap *eventstore.Appender, env domain.CommandEnvelope, now int64) (*CommandResult, func(), error) {
	payload, err := domain.DecodeSessionRestorePayload(env.Payload)
	if err != nil {
		res, _, rerr := n.rejectNewCommandTx(ctx, tx, ap, env, domain.CodeInvalidPayload, now)
		return res, nil, rerr
	}
	if payload.Adapter == "" || payload.NativeSessionID == "" {
		res, _, rerr := n.rejectNewCommandTx(ctx, tx, ap, env, domain.CodeInvalidPayload, now)
		return res, nil, rerr
	}
	if env.Target.SessionID != "" || env.Target.IncarnationID != "" {
		res, _, rerr := n.rejectNewCommandTx(ctx, tx, ap, env, domain.CodeInvalidPayload, now)
		return res, nil, rerr
	}
	if env.Preconditions.Epoch != 0 || env.Preconditions.State != "" || env.Preconditions.ExpectedSeq != 0 {
		res, _, rerr := n.rejectNewCommandTx(ctx, tx, ap, env, domain.CodePreconditionFailed, now)
		return res, nil, rerr
	}
	ad := n.adapterByName(payload.Adapter)
	if ad == nil || payload.Adapter == adapter.NameFake {
		res, _, rerr := n.rejectNewCommandTx(ctx, tx, ap, env, domain.CodeUnsupportedCapability, now)
		return res, nil, rerr
	}
	restorer, ok := ad.(adapter.SessionRestorer)
	if !ok || !effectiveDriverCapabilities(ad, ad.Capabilities()).Supports(domain.CommandTypeSessionRestore) {
		res, _, rerr := n.rejectNewCommandTx(ctx, tx, ap, env, domain.CodeUnsupportedCapability, now)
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
	sessionID := domain.NewID("ses")
	incarnationID := domain.NewID("inc")
	if err := n.acceptManagedTx(ctx, tx, ap, env, sessionID, sessionID, "", "", ad.Name(), "", now); err != nil {
		return nil, nil, err
	}
	acceptedJSON := encodeResult(resultPayload{CommandID: env.CommandID, Status: domain.CommandAccepted, SessionID: sessionID, StreamID: sessionID, Adapter: ad.Name()})
	launch := func() {
		n.executeManagedRestore(env, sessionID, incarnationID, payload, ad, restorer)
	}
	return &CommandResult{CommandID: env.CommandID, Status: domain.CommandAccepted, ResultJSON: acceptedJSON, SessionID: sessionID}, launch, nil
}

func (n *Node) executeManagedRestore(env domain.CommandEnvelope, sessionID, incarnationID string, payload domain.SessionRestorePayload, ad adapter.Adapter, restorer adapter.SessionRestorer) {
	ctx, cancel := context.WithTimeout(n.ctx, managedLifecycleTimeout)
	start, err := restorer.RestoreSession(ctx, sessionID, payload.NativeSessionID, payload.Scenario)
	cancel()
	if err != nil {
		if n.ctx.Err() != nil {
			return
		}
		code := managedErrorCode(err)
		if de, ok := domain.AsError(err); ok && (de.Code == domain.CodeNotFound || de.Code == domain.CodeUnsupportedCapability || de.Code == domain.CodeInvalidPayload) {
			code = de.Code
		}
		n.failAsync(env, sessionID, "", "", sessionID, ad.Name(), "", code)
		n.cleanupDraftSandbox(payload.Scenario)
		return
	}
	caps := effectiveDriverCapabilities(ad, start.Capabilities).List()
	if len(caps) == 0 {
		caps = effectiveDriverCapabilities(ad, ad.Capabilities()).List()
	}
	observedSource := ad.Name() + ":" + payload.NativeSessionID
	now := domain.NowMillis(n.clock)
	txErr := n.applyManagedTx(func(ctx context.Context, tx *sql.Tx, ap *eventstore.Appender) error {
		existing, err := loadSessionQ(ctx, tx, sessionID)
		if err != nil {
			return err
		}
		if existing != nil {
			return domain.Err(domain.CodeInternal)
		}
		epoch := uint64(1)
		sess := &sessionRecord{
			SessionID: sessionID, Adapter: ad.Name(), NativeSessionRef: start.NativeSessionRef,
			CurrentIncarnationID: incarnationID, ControlEpoch: epoch,
			AdapterConfig: nonNilBytes(payload.Scenario), ObservedSource: observedSource,
			ModelLabel: start.ModelLabel, CreatedAt: now, UpdatedAt: now,
		}
		bindingRaw, requestedRaw, executionRaw := n.initSessionWorkspaceBinding(sess, now)
		if _, err := tx.ExecContext(ctx, `INSERT INTO sessions(session_id, adapter, native_session_ref, current_incarnation_id, control_epoch, adapter_config, observed_source, model_label, created_at, updated_at, workspace_binding, workspace_requested_ref, workspace_execution_ref)
			VALUES(?,?,?,?,?,?,?,?,?,?,?,?,?)`, sess.SessionID, sess.Adapter, sess.NativeSessionRef, sess.CurrentIncarnationID, sess.ControlEpoch, sess.AdapterConfig, sess.ObservedSource, sess.ModelLabel, now, now, bindingRaw, requestedRaw, executionRaw); err != nil {
			return domain.Err(domain.CodeInternal)
		}
		inc, err := n.insertIncarnationTx(ctx, tx, sess, incarnationID, epoch, now, caps)
		if err != nil {
			return err
		}
		actorKind, actorID := commandActor(env)
		version := n.adapterVersion(ad.Name())
		if _, err := appendEvent(ctx, ap, sessionID, EventSessionIncarnationCreated, eventstore.VisibilityMetadata, now,
			actorKind, actorID, env.CommandID, ad.Name(), version, start.NativeSessionRef,
			eventPayload{
				SessionID: sessionID, IncarnationID: incarnationID, Epoch: epoch,
				Adapter: ad.Name(), NativeSessionRef: start.NativeSessionRef, Capabilities: caps,
				ObservedSource: observedSource, ModelLabel: start.ModelLabel, StreamID: sessionID,
			}); err != nil {
			return err
		}
		if err := n.transitionTx(ctx, tx, ap, sess, inc, domain.IncarnationRunning, epoch, now, env.CommandID, actorKind, actorID); err != nil {
			return err
		}
		_, err = n.managedCompleteCommandTx(ctx, tx, ap, env, sessionID, incarnationID, "", sessionID, ad.Name(), start.NativeSessionRef, resultPayload{
			State: domain.IncarnationRunning, Epoch: epoch, Capabilities: caps,
			NativeSessionRef: start.NativeSessionRef, ObservedSource: observedSource,
			ModelLabel: start.ModelLabel, Adapter: ad.Name(),
		}, now)
		return err
	})
	if txErr != nil {
		sctx, scancel := context.WithTimeout(context.Background(), managedLifecycleTimeout)
		_ = ad.Stop(sctx, sessionID)
		scancel()
		n.cleanupDraftSandbox(payload.Scenario)
	}
}

// ---- send_prompt ----

func (n *Node) handleManagedSendPromptTx(ctx context.Context, tx *sql.Tx, ap *eventstore.Appender, env domain.CommandEnvelope, sess *sessionRecord, inc *incarnationRecord, now int64) (*CommandResult, func(), error) {
	if inc.State != domain.IncarnationRunning && inc.State != domain.IncarnationWaitingInput {
		res, _, err := n.rejectInTx(ctx, tx, ap, env, sess.SessionID, sess.SessionID, inc.IncarnationID, domain.CodeInvalidState, now)
		return res, nil, err
	}
	payload, err := domain.DecodeSessionSendPromptPayload(env.Payload)
	if err != nil {
		res, _, rerr := n.rejectInTx(ctx, tx, ap, env, sess.SessionID, sess.SessionID, inc.IncarnationID, domain.CodeInvalidPayload, now)
		return res, nil, rerr
	}
	if err := n.acceptManagedTx(ctx, tx, ap, env, sess.SessionID, sess.SessionID, inc.IncarnationID, "", sess.Adapter, sess.NativeSessionRef, now); err != nil {
		return nil, nil, err
	}
	acceptedJSON := encodeResult(resultPayload{CommandID: env.CommandID, Status: domain.CommandAccepted, SessionID: sess.SessionID, IncarnationID: inc.IncarnationID, StreamID: sess.SessionID, Adapter: sess.Adapter})
	sessionID := sess.SessionID
	incarnationID := inc.IncarnationID
	epoch := sess.ControlEpoch
	nativeRef := sess.NativeSessionRef
	scenario := append([]byte(nil), sess.AdapterConfig...)
	adapterName := sess.Adapter
	text := payload.Text
	launch := func() {
		n.executeManagedSendPrompt(env, adapterName, sessionID, incarnationID, epoch, nativeRef, scenario, text)
	}
	return &CommandResult{CommandID: env.CommandID, Status: domain.CommandAccepted, ResultJSON: acceptedJSON, SessionID: sessionID, IncarnationID: incarnationID}, launch, nil
}

func (n *Node) executeManagedSendPrompt(env domain.CommandEnvelope, adapterName, sessionID, incarnationID string, epoch uint64, nativeRef string, scenario []byte, text string) {
	ad := n.adapterByName(adapterName)
	if ad == nil {
		n.failAsync(env, sessionID, incarnationID, "", sessionID, adapterName, nativeRef, domain.CodeUnsupportedCapability)
		return
	}
	ctx, cancel := context.WithTimeout(n.ctx, managedTurnTimeout)
	res, err := ad.SendPrompt(ctx, adapter.PromptRequest{
		SessionID: sessionID, IncarnationID: incarnationID, NativeSessionRef: nativeRef,
		Epoch: epoch, Text: text, Scenario: scenario,
	})
	cancel()
	if n.ctx.Err() != nil {
		return
	}
	now := domain.NowMillis(n.clock)
	txErr := n.applyManagedTx(func(ctx context.Context, tx *sql.Tx, ap *eventstore.Appender) error {
		sess, inc, lerr := n.loadCurrentSession(ctx, tx, sessionID)
		if lerr != nil {
			return lerr
		}
		if sess == nil || inc == nil {
			return n.managedFailCommandTx(ctx, tx, ap, env, sessionID, incarnationID, "", sessionID, adapterName, nativeRef, domain.CodeNotFound, now)
		}
		version := n.adapterVersion(adapterName)
		if sess.CurrentIncarnationID != incarnationID || sess.ControlEpoch != epoch ||
			(inc.State != domain.IncarnationRunning && inc.State != domain.IncarnationWaitingInput) {
			return n.managedInterruptCommandTx(ctx, tx, ap, env, sessionID, incarnationID, "", sessionID, adapterName, nativeRef, now)
		}
		if err != nil {
			return n.managedFailCommandTx(ctx, tx, ap, env, sessionID, incarnationID, "", sessionID, adapterName, nativeRef, managedErrorCode(err), now)
		}
		if res.Tool != nil && len(res.Tool.CanonicalAction) == 0 {
			return n.managedFailCommandTx(ctx, tx, ap, env, sessionID, incarnationID, "", sessionID, adapterName, nativeRef, domain.CodeAgentProtocolError, now)
		}
		actorKind, actorID := commandActor(env)
		if _, err := appendEvent(ctx, ap, sess.SessionID, EventMessageUser, eventstore.VisibilityContent, now,
			actorKind, actorID, env.CommandID, adapterName, version, sess.NativeSessionRef,
			eventPayload{SessionID: sess.SessionID, IncarnationID: inc.IncarnationID, Epoch: epoch, Text: text, StreamID: sess.SessionID}); err != nil {
			return err
		}
		if inc.State == domain.IncarnationWaitingInput {
			if err := n.transitionTx(ctx, tx, ap, sess, inc, domain.IncarnationRunning, epoch, now, env.CommandID, actorKind, actorID); err != nil {
				return err
			}
		}
		if res.Tool == nil {
			if _, err := appendEvent(ctx, ap, sess.SessionID, EventMessageAssistantCompleted, eventstore.VisibilityContent, now,
				"agent", adapterName, env.CommandID, adapterName, version, sess.NativeSessionRef,
				eventPayload{SessionID: sess.SessionID, IncarnationID: inc.IncarnationID, Epoch: epoch, Assistant: res.AssistantText, StreamID: sess.SessionID}); err != nil {
				return err
			}
			if err := n.transitionTx(ctx, tx, ap, sess, inc, domain.IncarnationWaitingInput, epoch, now, env.CommandID, actorKind, actorID); err != nil {
				return err
			}
			_, err := n.managedCompleteCommandTx(ctx, tx, ap, env, sessionID, incarnationID, "", sessionID, adapterName, sess.NativeSessionRef, resultPayload{
				State: domain.IncarnationWaitingInput, Epoch: epoch, Assistant: res.AssistantText,
			}, now)
			return err
		}
		inputHash, err := domain.ComputeApprovalInputHash(domain.ApprovalInput{
			SpaceID: n.cfg.SpaceID, NodeID: n.cfg.NodeID, SessionID: sess.SessionID,
			IncarnationID: inc.IncarnationID, Epoch: epoch, ToolCallID: res.Tool.ToolCallID,
			ActionKind: res.Tool.ActionKind, ActionSummary: res.Tool.ActionSummary,
			CanonicalAction: res.Tool.CanonicalAction,
		})
		if err != nil {
			return n.managedFailCommandTx(ctx, tx, ap, env, sessionID, incarnationID, "", sessionID, adapterName, sess.NativeSessionRef, domain.CodeAgentProtocolError, now)
		}
		if err := n.transitionTx(ctx, tx, ap, sess, inc, domain.IncarnationWaitingApproval, epoch, now, env.CommandID, actorKind, actorID); err != nil {
			return err
		}
		req, created, err := approval.CreateTx(ctx, tx, ap, approval.CreateInput{
			SpaceID: n.cfg.SpaceID, NodeID: n.cfg.NodeID, SessionID: sess.SessionID,
			IncarnationID: inc.IncarnationID, ControlEpoch: epoch, ToolCallID: res.Tool.ToolCallID,
			ActionKind: res.Tool.ActionKind, ActionSummary: res.Tool.ActionSummary,
			CanonicalAction: res.Tool.CanonicalAction, InputHash: inputHash,
			AllowedDecisions: []string{approval.DecisionApprove, approval.DecisionDeny},
			ExpiresAt:        now + n.cfg.ApprovalTTL.Milliseconds(),
		}, now)
		if err != nil {
			return err
		}
		state := domain.IncarnationWaitingApproval
		if !created && req.Status != domain.ApprovalPending {
			if err := n.transitionTx(ctx, tx, ap, sess, inc, domain.IncarnationWaitingInput, epoch, now, env.CommandID, actorKind, actorID); err != nil {
				return err
			}
			state = domain.IncarnationWaitingInput
		}
		_, err = n.managedCompleteCommandTx(ctx, tx, ap, env, sessionID, incarnationID, req.ApprovalID, sessionID, adapterName, sess.NativeSessionRef, resultPayload{
			State: state, Epoch: epoch, ApprovalID: req.ApprovalID, ToolCallID: res.Tool.ToolCallID,
		}, now)
		return err
	})
	if txErr != nil {
		if de, ok := domain.AsError(txErr); ok && de.Code == domain.CodeApprovalConflict {
			_ = n.applyManagedTx(func(ctx context.Context, tx *sql.Tx, ap *eventstore.Appender) error {
				return n.managedFailCommandTx(ctx, tx, ap, env, sessionID, incarnationID, "", sessionID, adapterName, nativeRef, de.Code, now)
			})
		}
	}
}

// ---- approval.resolve ----

func (n *Node) handleManagedApprovalResolveTx(ctx context.Context, tx *sql.Tx, ap *eventstore.Appender, env domain.CommandEnvelope, payload domain.ApprovalResolvePayload, sess *sessionRecord, inc *incarnationRecord, now int64) (*CommandResult, func(), error) {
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
	outcome, err := approval.ResolveManagedTx(ctx, tx, ap, approval.ResolveInput{
		ApprovalID: payload.ApprovalID, Decision: payload.Decision, CausationID: env.CommandID,
	}, now)
	if err != nil {
		return nil, nil, err
	}
	if outcome.RejectCode != "" {
		res, _, rerr := n.rejectInTx(ctx, tx, ap, env, sess.SessionID, sess.SessionID, inc.IncarnationID, outcome.RejectCode, now)
		return res, nil, rerr
	}
	decision := adapter.DecisionDeny
	if outcome.Status == domain.ApprovalApproved {
		decision = adapter.DecisionApprove
	}
	if outcome.Execution != nil && !outcome.Idempotent {
		if err := n.acceptManagedTx(ctx, tx, ap, env, sess.SessionID, sess.SessionID, inc.IncarnationID, payload.ApprovalID, sess.Adapter, sess.NativeSessionRef, now); err != nil {
			return nil, nil, err
		}
		resJSON := encodeResult(resultPayload{
			CommandID: env.CommandID, Status: domain.CommandAccepted, ApprovalID: payload.ApprovalID,
			Decision: decision, ExecutionID: outcome.Execution.ExecutionID, ExecutionStatus: approval.ExecutionQueued,
			SessionID: sess.SessionID, IncarnationID: inc.IncarnationID, StreamID: sess.SessionID,
		})
		sessionID := sess.SessionID
		incarnationID := inc.IncarnationID
		epoch := sess.ControlEpoch
		nativeRef := sess.NativeSessionRef
		adapterName := sess.Adapter
		toolCallID := ""
		if outcome.Request != nil {
			toolCallID = outcome.Request.ToolCallID
		}
		execID := outcome.Execution.ExecutionID
		approvalID := payload.ApprovalID
		launch := func() {
			n.executeManagedApproval(env, adapterName, sessionID, incarnationID, epoch, nativeRef, toolCallID, decision, execID, approvalID)
		}
		return &CommandResult{CommandID: env.CommandID, Status: domain.CommandAccepted, ResultJSON: resJSON, SessionID: sessionID, IncarnationID: incarnationID, ApprovalID: approvalID}, launch, nil
	}
	execStatus := ""
	execID := ""
	if outcome.Execution != nil {
		execStatus = outcome.Execution.Status
		execID = outcome.Execution.ExecutionID
	}
	resJSON := encodeResult(resultPayload{
		CommandID: env.CommandID, Status: domain.CommandCompleted, ApprovalID: payload.ApprovalID,
		Decision: decision, ExecutionID: execID, ExecutionStatus: execStatus, Idempotent: outcome.Idempotent,
		SessionID: sess.SessionID, IncarnationID: inc.IncarnationID, StreamID: sess.SessionID,
	})
	if err := command.InsertTerminalTx(ctx, tx, env, domain.CommandCompleted, domain.OutcomeCompleted, "", resJSON, sess.SessionID, inc.IncarnationID, payload.ApprovalID, now); err != nil {
		return nil, nil, err
	}
	actorKind, actorID := commandActor(env)
	if _, err := appendEvent(ctx, ap, sess.SessionID, EventCommandCompleted, eventstore.VisibilityMetadata, now,
		actorKind, actorID, env.CommandID, sess.Adapter, n.adapterVersion(sess.Adapter), sess.NativeSessionRef,
		eventPayload{CommandID: env.CommandID, Type: env.Type, Outcome: domain.OutcomeCompleted, ApprovalID: payload.ApprovalID, SessionID: sess.SessionID, IncarnationID: inc.IncarnationID, StreamID: sess.SessionID}); err != nil {
		return nil, nil, err
	}
	return &CommandResult{CommandID: env.CommandID, Status: domain.CommandCompleted, Outcome: domain.OutcomeCompleted, ResultJSON: resJSON, SessionID: sess.SessionID, IncarnationID: inc.IncarnationID, ApprovalID: payload.ApprovalID}, nil, nil
}

func (n *Node) executeManagedApproval(env domain.CommandEnvelope, adapterName, sessionID, incarnationID string, epoch uint64, nativeRef, toolCallID, decision, executionID, approvalID string) {
	ad := n.adapterByName(adapterName)
	var res adapter.PromptResult
	var err error
	if ad == nil {
		err = domain.Err(domain.CodeAgentProtocolError)
	} else if controller, ok := ad.(adapter.ApprovalController); !ok {
		err = domain.Err(domain.CodeAgentProtocolError)
	} else {
		ctx, cancel := context.WithTimeout(n.ctx, managedTurnTimeout)
		res, err = controller.ResolveApproval(ctx, adapter.ApprovalDecisionRequest{
			SessionID: sessionID, IncarnationID: incarnationID, NativeSessionRef: nativeRef,
			Epoch: epoch, ToolCallID: toolCallID, Decision: decision,
		})
		cancel()
	}
	if n.ctx.Err() != nil {
		return
	}
	now := domain.NowMillis(n.clock)
	deny := decision == adapter.DecisionDeny
	_ = n.applyManagedTx(func(ctx context.Context, tx *sql.Tx, ap *eventstore.Appender) error {
		sess, inc, lerr := n.loadCurrentSession(ctx, tx, sessionID)
		if lerr != nil {
			return lerr
		}
		if sess == nil || inc == nil || sess.CurrentIncarnationID != incarnationID || sess.ControlEpoch != epoch || inc.State != domain.IncarnationRunning {
			if _, uerr := tx.ExecContext(ctx, `UPDATE approval_executions SET status = ?, result_code = ?, updated_at = ? WHERE execution_id = ?`,
				approval.ExecutionInterrupted, domain.OutcomeInterrupted, now, executionID); uerr != nil {
				return domain.Err(domain.CodeInternal)
			}
			return n.managedInterruptCommandTx(ctx, tx, ap, env, sessionID, incarnationID, approvalID, sessionID, adapterName, nativeRef, now)
		}
		version := n.adapterVersion(adapterName)
		actorKind, actorID := commandActor(env)
		req, _ := approval.GetRequest(ctx, tx, approvalID)
		toolCallID := toolCallID
		actionKind, actionSummary := "", ""
		if req != nil {
			toolCallID = req.ToolCallID
			actionKind = req.ActionKind
			actionSummary = req.ActionSummary
		}
		if err != nil || (res.Tool != nil && len(res.Tool.CanonicalAction) == 0) {
			code := domain.CodeAgentProtocolError
			if err != nil {
				code = managedApprovalErrorCode(err)
			}
			if _, uerr := tx.ExecContext(ctx, `UPDATE approval_executions SET status = ?, result_code = ?, updated_at = ? WHERE execution_id = ?`,
				approval.ExecutionSkipped, code, now, executionID); uerr != nil {
				return domain.Err(domain.CodeInternal)
			}
			executed := false
			if _, aerr := appendEvent(ctx, ap, sessionID, EventToolCompleted, eventstore.VisibilityMetadata, now,
				"system", "daemon", env.CommandID, adapterName, version, sess.NativeSessionRef,
				eventPayload{ApprovalID: approvalID, ExecutionID: executionID, SessionID: sessionID, IncarnationID: incarnationID, Epoch: epoch, ToolCallID: toolCallID, ActionKind: actionKind, ActionSummary: actionSummary, Executed: &executed, ResultCode: code, StreamID: sessionID}); aerr != nil {
				return aerr
			}
			if terr := n.transitionTx(ctx, tx, ap, sess, inc, domain.IncarnationFailed, epoch, now, env.CommandID, actorKind, actorID); terr != nil {
				return terr
			}
			return n.managedFailCommandTx(ctx, tx, ap, env, sessionID, incarnationID, approvalID, sessionID, adapterName, sess.NativeSessionRef, code, now)
		}
		resultCode := ""
		output := ""
		if deny {
			resultCode = "denied"
		} else if res.AssistantText != "" {
			output = res.AssistantText
		}
		if _, uerr := tx.ExecContext(ctx, `UPDATE approval_executions SET status = ?, result_code = ?, output = ?, updated_at = ? WHERE execution_id = ?`,
			approval.ExecutionCompleted, resultCode, output, now, executionID); uerr != nil {
			return domain.Err(domain.CodeInternal)
		}
		if !deny {
			if _, aerr := appendEvent(ctx, ap, sessionID, EventToolStarted, eventstore.VisibilityMetadata, now,
				"agent", adapterName, env.CommandID, adapterName, version, sess.NativeSessionRef,
				eventPayload{ApprovalID: approvalID, ExecutionID: executionID, SessionID: sessionID, IncarnationID: incarnationID, Epoch: epoch, ToolCallID: toolCallID, ActionKind: actionKind, ActionSummary: actionSummary, StreamID: sessionID}); aerr != nil {
				return aerr
			}
		}
		executed := !deny
		if _, aerr := appendEvent(ctx, ap, sessionID, EventToolCompleted, eventstore.VisibilityMetadata, now,
			"agent", adapterName, env.CommandID, adapterName, version, sess.NativeSessionRef,
			eventPayload{ApprovalID: approvalID, ExecutionID: executionID, SessionID: sessionID, IncarnationID: incarnationID, Epoch: epoch, ToolCallID: toolCallID, ActionKind: actionKind, ActionSummary: actionSummary, Executed: &executed, ResultCode: resultCode, StreamID: sessionID}); aerr != nil {
			return aerr
		}
		if res.Tool == nil {
			if _, aerr := appendEvent(ctx, ap, sessionID, EventMessageAssistantCompleted, eventstore.VisibilityContent, now,
				"agent", adapterName, env.CommandID, adapterName, version, sess.NativeSessionRef,
				eventPayload{SessionID: sessionID, IncarnationID: incarnationID, Epoch: epoch, Assistant: res.AssistantText, StreamID: sessionID}); aerr != nil {
				return aerr
			}
			if terr := n.transitionTx(ctx, tx, ap, sess, inc, domain.IncarnationWaitingInput, epoch, now, env.CommandID, actorKind, actorID); terr != nil {
				return terr
			}
			_, cerr := n.managedCompleteCommandTx(ctx, tx, ap, env, sessionID, incarnationID, approvalID, sessionID, adapterName, sess.NativeSessionRef, resultPayload{
				State: domain.IncarnationWaitingInput, Epoch: epoch, Assistant: res.AssistantText,
				ExecutionID: executionID, ExecutionStatus: approval.ExecutionCompleted, Decision: decision,
			}, now)
			return cerr
		}
		inputHash, herr := domain.ComputeApprovalInputHash(domain.ApprovalInput{
			SpaceID: n.cfg.SpaceID, NodeID: n.cfg.NodeID, SessionID: sessionID,
			IncarnationID: incarnationID, Epoch: epoch, ToolCallID: res.Tool.ToolCallID,
			ActionKind: res.Tool.ActionKind, ActionSummary: res.Tool.ActionSummary,
			CanonicalAction: res.Tool.CanonicalAction,
		})
		if herr != nil {
			return herr
		}
		if terr := n.transitionTx(ctx, tx, ap, sess, inc, domain.IncarnationWaitingApproval, epoch, now, env.CommandID, actorKind, actorID); terr != nil {
			return terr
		}
		nextReq, created, cerr := approval.CreateTx(ctx, tx, ap, approval.CreateInput{
			SpaceID: n.cfg.SpaceID, NodeID: n.cfg.NodeID, SessionID: sessionID,
			IncarnationID: incarnationID, ControlEpoch: epoch, ToolCallID: res.Tool.ToolCallID,
			ActionKind: res.Tool.ActionKind, ActionSummary: res.Tool.ActionSummary,
			CanonicalAction: res.Tool.CanonicalAction, InputHash: inputHash,
			AllowedDecisions: []string{approval.DecisionApprove, approval.DecisionDeny},
			ExpiresAt:        now + n.cfg.ApprovalTTL.Milliseconds(),
		}, now)
		if cerr != nil {
			if de, ok := domain.AsError(cerr); ok && de.Code == domain.CodeApprovalConflict {
				if _, uerr := tx.ExecContext(ctx, `UPDATE approval_executions SET status = ?, result_code = ?, updated_at = ? WHERE execution_id = ?`,
					approval.ExecutionCompleted, resultCode, now, executionID); uerr != nil {
					return domain.Err(domain.CodeInternal)
				}
				return n.managedFailCommandTx(ctx, tx, ap, env, sessionID, incarnationID, approvalID, sessionID, adapterName, sess.NativeSessionRef, de.Code, now)
			}
			return cerr
		}
		state := domain.IncarnationWaitingApproval
		if !created && nextReq.Status != domain.ApprovalPending {
			if terr := n.transitionTx(ctx, tx, ap, sess, inc, domain.IncarnationWaitingInput, epoch, now, env.CommandID, actorKind, actorID); terr != nil {
				return terr
			}
			state = domain.IncarnationWaitingInput
		}
		_, cerr = n.managedCompleteCommandTx(ctx, tx, ap, env, sessionID, incarnationID, nextReq.ApprovalID, sessionID, adapterName, sess.NativeSessionRef, resultPayload{
			State: state, Epoch: epoch, ApprovalID: nextReq.ApprovalID, ToolCallID: res.Tool.ToolCallID,
			ExecutionID: executionID, ExecutionStatus: approval.ExecutionCompleted, Decision: decision,
		}, now)
		return cerr
	})
}

// ---- pause ----

func (n *Node) handleManagedPauseTx(ctx context.Context, tx *sql.Tx, ap *eventstore.Appender, env domain.CommandEnvelope, sess *sessionRecord, inc *incarnationRecord, now int64) (*CommandResult, func(), error) {
	if err := domain.DecodeSessionPausePayload(env.Payload); err != nil {
		res, _, rerr := n.rejectInTx(ctx, tx, ap, env, sess.SessionID, sess.SessionID, inc.IncarnationID, domain.CodeInvalidPayload, now)
		return res, nil, rerr
	}
	if !domain.CanIncarnationTransition(inc.State, domain.IncarnationPaused) {
		res, _, rerr := n.rejectInTx(ctx, tx, ap, env, sess.SessionID, sess.SessionID, inc.IncarnationID, domain.CodeInvalidState, now)
		return res, nil, rerr
	}
	if err := n.acceptManagedTx(ctx, tx, ap, env, sess.SessionID, sess.SessionID, inc.IncarnationID, "", sess.Adapter, sess.NativeSessionRef, now); err != nil {
		return nil, nil, err
	}
	acceptedJSON := encodeResult(resultPayload{CommandID: env.CommandID, Status: domain.CommandAccepted, SessionID: sess.SessionID, IncarnationID: inc.IncarnationID, StreamID: sess.SessionID})
	sessionID, incarnationID, epoch, nativeRef, adapterName := sess.SessionID, inc.IncarnationID, sess.ControlEpoch, sess.NativeSessionRef, sess.Adapter
	launch := func() { n.executeManagedPause(env, adapterName, sessionID, incarnationID, epoch, nativeRef) }
	return &CommandResult{CommandID: env.CommandID, Status: domain.CommandAccepted, ResultJSON: acceptedJSON, SessionID: sessionID, IncarnationID: incarnationID}, launch, nil
}

func (n *Node) executeManagedPause(env domain.CommandEnvelope, adapterName, sessionID, incarnationID string, epoch uint64, nativeRef string) {
	ad := n.adapterByName(adapterName)
	var err error
	if ad == nil {
		err = domain.Err(domain.CodeAgentProtocolError)
	} else {
		ctx, cancel := context.WithTimeout(n.ctx, managedLifecycleTimeout)
		err = ad.Pause(ctx, sessionID)
		cancel()
	}
	if n.ctx.Err() != nil {
		return
	}
	now := domain.NowMillis(n.clock)
	_ = n.applyManagedTx(func(ctx context.Context, tx *sql.Tx, ap *eventstore.Appender) error {
		sess, inc, lerr := n.loadCurrentSession(ctx, tx, sessionID)
		if lerr != nil {
			return lerr
		}
		if sess == nil || inc == nil || sess.CurrentIncarnationID != incarnationID || sess.ControlEpoch != epoch || inc.State == "" {
			return n.managedInterruptCommandTx(ctx, tx, ap, env, sessionID, incarnationID, "", sessionID, adapterName, nativeRef, now)
		}
		if err != nil {
			return n.managedFailCommandTx(ctx, tx, ap, env, sessionID, incarnationID, "", sessionID, adapterName, nativeRef, managedErrorCode(err), now)
		}
		if !domain.CanIncarnationTransition(inc.State, domain.IncarnationPaused) {
			return n.managedInterruptCommandTx(ctx, tx, ap, env, sessionID, incarnationID, "", sessionID, adapterName, nativeRef, now)
		}
		newEpoch := sess.ControlEpoch + 1
		if _, uerr := tx.ExecContext(ctx, `UPDATE sessions SET control_epoch = ?, updated_at = ? WHERE session_id = ?`, newEpoch, now, sess.SessionID); uerr != nil {
			return domain.Err(domain.CodeInternal)
		}
		sess.ControlEpoch = newEpoch
		actorKind, actorID := commandActor(env)
		if terr := n.transitionTx(ctx, tx, ap, sess, inc, domain.IncarnationPaused, newEpoch, now, env.CommandID, actorKind, actorID); terr != nil {
			return terr
		}
		if _, serr := approval.SupersedePendingTx(ctx, tx, ap, sess.SessionID, inc.IncarnationID, now, env.CommandID); serr != nil {
			return serr
		}
		_, cerr := n.managedCompleteCommandTx(ctx, tx, ap, env, sessionID, incarnationID, "", sessionID, adapterName, sess.NativeSessionRef, resultPayload{
			State: domain.IncarnationPaused, Epoch: newEpoch,
		}, now)
		return cerr
	})
}

// ---- resume ----

func (n *Node) handleManagedResumeTx(ctx context.Context, tx *sql.Tx, ap *eventstore.Appender, env domain.CommandEnvelope, sess *sessionRecord, inc *incarnationRecord, now int64) (*CommandResult, func(), error) {
	if err := domain.DecodeSessionResumePayload(env.Payload); err != nil {
		res, _, rerr := n.rejectInTx(ctx, tx, ap, env, sess.SessionID, sess.SessionID, inc.IncarnationID, domain.CodeInvalidPayload, now)
		return res, nil, rerr
	}
	newIncarnation := false
	switch inc.State {
	case domain.IncarnationPaused:
	case domain.IncarnationExited, domain.IncarnationFailed:
		newIncarnation = true
	default:
		res, _, rerr := n.rejectInTx(ctx, tx, ap, env, sess.SessionID, sess.SessionID, inc.IncarnationID, domain.CodeInvalidState, now)
		return res, nil, rerr
	}
	if err := n.acceptManagedTx(ctx, tx, ap, env, sess.SessionID, sess.SessionID, inc.IncarnationID, "", sess.Adapter, sess.NativeSessionRef, now); err != nil {
		return nil, nil, err
	}
	acceptedJSON := encodeResult(resultPayload{CommandID: env.CommandID, Status: domain.CommandAccepted, SessionID: sess.SessionID, IncarnationID: inc.IncarnationID, StreamID: sess.SessionID})
	sessionID, incarnationID, epoch, nativeRef, adapterName := sess.SessionID, inc.IncarnationID, sess.ControlEpoch, sess.NativeSessionRef, sess.Adapter
	scenario := append([]byte(nil), sess.AdapterConfig...)
	launch := func() {
		n.executeManagedResume(env, adapterName, sessionID, incarnationID, epoch, nativeRef, scenario, newIncarnation)
	}
	return &CommandResult{CommandID: env.CommandID, Status: domain.CommandAccepted, ResultJSON: acceptedJSON, SessionID: sessionID, IncarnationID: incarnationID}, launch, nil
}

func (n *Node) executeManagedResume(env domain.CommandEnvelope, adapterName, sessionID, incarnationID string, epoch uint64, nativeRef string, scenario []byte, newIncarnation bool) {
	ad := n.adapterByName(adapterName)
	var err error
	if ad == nil {
		err = domain.Err(domain.CodeAgentProtocolError)
	} else if resumer, ok := ad.(adapter.SessionResumer); ok {
		ctx, cancel := context.WithTimeout(n.ctx, managedLifecycleTimeout)
		err = resumer.ResumeSession(ctx, adapter.ResumeRequest{
			SessionID: sessionID, IncarnationID: incarnationID, NativeSessionRef: nativeRef,
			Epoch: epoch, Scenario: scenario, NewIncarnation: newIncarnation,
		})
		cancel()
	} else {
		ctx, cancel := context.WithTimeout(n.ctx, managedLifecycleTimeout)
		err = ad.Resume(ctx, sessionID, newIncarnation)
		cancel()
	}
	if n.ctx.Err() != nil {
		return
	}
	now := domain.NowMillis(n.clock)
	_ = n.applyManagedTx(func(ctx context.Context, tx *sql.Tx, ap *eventstore.Appender) error {
		sess, inc, lerr := n.loadCurrentSession(ctx, tx, sessionID)
		if lerr != nil {
			return lerr
		}
		if sess == nil || inc == nil || sess.CurrentIncarnationID != incarnationID || sess.ControlEpoch != epoch {
			return n.managedInterruptCommandTx(ctx, tx, ap, env, sessionID, incarnationID, "", sessionID, adapterName, nativeRef, now)
		}
		if err != nil {
			return n.managedFailCommandTx(ctx, tx, ap, env, sessionID, incarnationID, "", sessionID, adapterName, nativeRef, managedErrorCode(err), now)
		}
		actorKind, actorID := commandActor(env)
		newEpoch := sess.ControlEpoch + 1
		if newIncarnation {
			if !domain.IsTerminalIncarnation(inc.State) {
				return n.managedInterruptCommandTx(ctx, tx, ap, env, sessionID, incarnationID, "", sessionID, adapterName, nativeRef, now)
			}
			newIncID := domain.NewID("inc")
			caps := inc.Capabilities
			if ad != nil {
				caps = effectiveDriverCapabilities(ad, ad.Capabilities()).List()
			}
			if _, uerr := tx.ExecContext(ctx, `UPDATE sessions SET current_incarnation_id = ?, control_epoch = ?, updated_at = ? WHERE session_id = ?`, newIncID, newEpoch, now, sess.SessionID); uerr != nil {
				return domain.Err(domain.CodeInternal)
			}
			sess.CurrentIncarnationID = newIncID
			sess.ControlEpoch = newEpoch
			newInc, ierr := n.insertIncarnationTx(ctx, tx, sess, newIncID, newEpoch, now, caps)
			if ierr != nil {
				return ierr
			}
			version := n.adapterVersion(adapterName)
			if _, aerr := appendEvent(ctx, ap, sess.SessionID, EventSessionIncarnationCreated, eventstore.VisibilityMetadata, now,
				actorKind, actorID, env.CommandID, adapterName, version, sess.NativeSessionRef,
				eventPayload{SessionID: sess.SessionID, IncarnationID: newIncID, Epoch: newEpoch, Adapter: adapterName, NativeSessionRef: sess.NativeSessionRef, Capabilities: caps, StreamID: sess.SessionID}); aerr != nil {
				return aerr
			}
			if terr := n.transitionTx(ctx, tx, ap, sess, newInc, domain.IncarnationRunning, newEpoch, now, env.CommandID, actorKind, actorID); terr != nil {
				return terr
			}
			_, cerr := n.managedCompleteCommandTx(ctx, tx, ap, env, sessionID, newIncID, "", sessionID, adapterName, sess.NativeSessionRef, resultPayload{
				State: domain.IncarnationRunning, Epoch: newEpoch, Capabilities: caps,
			}, now)
			return cerr
		}
		if inc.State != domain.IncarnationPaused {
			return n.managedInterruptCommandTx(ctx, tx, ap, env, sessionID, incarnationID, "", sessionID, adapterName, nativeRef, now)
		}
		if _, uerr := tx.ExecContext(ctx, `UPDATE sessions SET control_epoch = ?, updated_at = ? WHERE session_id = ?`, newEpoch, now, sess.SessionID); uerr != nil {
			return domain.Err(domain.CodeInternal)
		}
		sess.ControlEpoch = newEpoch
		if terr := n.transitionTx(ctx, tx, ap, sess, inc, domain.IncarnationRunning, newEpoch, now, env.CommandID, actorKind, actorID); terr != nil {
			return terr
		}
		_, cerr := n.managedCompleteCommandTx(ctx, tx, ap, env, sessionID, incarnationID, "", sessionID, adapterName, sess.NativeSessionRef, resultPayload{
			State: domain.IncarnationRunning, Epoch: newEpoch,
		}, now)
		return cerr
	})
}

// ---- stop ----

func (n *Node) handleManagedStopTx(ctx context.Context, tx *sql.Tx, ap *eventstore.Appender, env domain.CommandEnvelope, sess *sessionRecord, inc *incarnationRecord, now int64) (*CommandResult, func(), error) {
	payload, err := domain.DecodeSessionStopPayload(env.Payload)
	if err != nil {
		res, _, rerr := n.rejectInTx(ctx, tx, ap, env, sess.SessionID, sess.SessionID, inc.IncarnationID, domain.CodeInvalidPayload, now)
		return res, nil, rerr
	}
	target := domain.IncarnationExited
	if payload.Reason == "fail" || payload.Reason == "failed" {
		target = domain.IncarnationFailed
	}
	if !domain.CanIncarnationTransition(inc.State, target) {
		res, _, rerr := n.rejectInTx(ctx, tx, ap, env, sess.SessionID, sess.SessionID, inc.IncarnationID, domain.CodeInvalidState, now)
		return res, nil, rerr
	}
	if err := n.acceptManagedTx(ctx, tx, ap, env, sess.SessionID, sess.SessionID, inc.IncarnationID, "", sess.Adapter, sess.NativeSessionRef, now); err != nil {
		return nil, nil, err
	}
	acceptedJSON := encodeResult(resultPayload{CommandID: env.CommandID, Status: domain.CommandAccepted, SessionID: sess.SessionID, IncarnationID: inc.IncarnationID, StreamID: sess.SessionID})
	sessionID, incarnationID, epoch, nativeRef, adapterName := sess.SessionID, inc.IncarnationID, sess.ControlEpoch, sess.NativeSessionRef, sess.Adapter
	launch := func() { n.executeManagedStop(env, adapterName, sessionID, incarnationID, epoch, nativeRef, target) }
	return &CommandResult{CommandID: env.CommandID, Status: domain.CommandAccepted, ResultJSON: acceptedJSON, SessionID: sessionID, IncarnationID: incarnationID}, launch, nil
}

func (n *Node) executeManagedStop(env domain.CommandEnvelope, adapterName, sessionID, incarnationID string, epoch uint64, nativeRef, target string) {
	ad := n.adapterByName(adapterName)
	var err error
	if ad == nil {
		err = domain.Err(domain.CodeAgentProtocolError)
	} else {
		ctx, cancel := context.WithTimeout(n.ctx, managedLifecycleTimeout)
		err = ad.Stop(ctx, sessionID)
		cancel()
	}
	if n.ctx.Err() != nil {
		return
	}
	now := domain.NowMillis(n.clock)
	var draftConfig []byte
	_ = n.applyManagedTx(func(ctx context.Context, tx *sql.Tx, ap *eventstore.Appender) error {
		sess, inc, lerr := n.loadCurrentSession(ctx, tx, sessionID)
		if lerr != nil {
			return lerr
		}
		if sess == nil || inc == nil || sess.CurrentIncarnationID != incarnationID || sess.ControlEpoch != epoch {
			return n.managedInterruptCommandTx(ctx, tx, ap, env, sessionID, incarnationID, "", sessionID, adapterName, nativeRef, now)
		}
		if err != nil {
			return n.managedFailCommandTx(ctx, tx, ap, env, sessionID, incarnationID, "", sessionID, adapterName, nativeRef, managedErrorCode(err), now)
		}
		if !domain.CanIncarnationTransition(inc.State, target) {
			return n.managedInterruptCommandTx(ctx, tx, ap, env, sessionID, incarnationID, "", sessionID, adapterName, nativeRef, now)
		}
		actorKind, actorID := commandActor(env)
		if terr := n.transitionTx(ctx, tx, ap, sess, inc, target, sess.ControlEpoch, now, env.CommandID, actorKind, actorID); terr != nil {
			return terr
		}
		if _, cerr := approval.CancelPendingTx(ctx, tx, ap, sess.SessionID, inc.IncarnationID, now, env.CommandID); cerr != nil {
			return cerr
		}
		draftConfig = append([]byte(nil), sess.AdapterConfig...)
		_, cerr := n.managedCompleteCommandTx(ctx, tx, ap, env, sessionID, incarnationID, "", sessionID, adapterName, sess.NativeSessionRef, resultPayload{
			State: target, Epoch: sess.ControlEpoch,
		}, now)
		return cerr
	})
	if len(draftConfig) > 0 {
		n.cleanupDraftSandbox(draftConfig)
	}
}

// ---- interrupt ----

func (n *Node) handleInterruptTx(ctx context.Context, tx *sql.Tx, ap *eventstore.Appender, env domain.CommandEnvelope, now int64) (*CommandResult, func(), error) {
	sess, inc, rejected, err := n.loadCommandSessionTx(ctx, tx, ap, env, now)
	if err != nil || rejected != nil {
		return rejected, nil, err
	}
	if !adapter.CapabilitiesFromList(inc.Capabilities).Supports(env.Type) {
		res, _, rerr := n.rejectInTx(ctx, tx, ap, env, sess.SessionID, sess.SessionID, inc.IncarnationID, domain.CodeUnsupportedCapability, now)
		return res, nil, rerr
	}
	if err := domain.DecodeSessionInterruptPayload(env.Payload); err != nil {
		res, _, rerr := n.rejectInTx(ctx, tx, ap, env, sess.SessionID, sess.SessionID, inc.IncarnationID, domain.CodeInvalidPayload, now)
		return res, nil, rerr
	}
	if inc.State != domain.IncarnationRunning && inc.State != domain.IncarnationWaitingApproval {
		res, _, rerr := n.rejectInTx(ctx, tx, ap, env, sess.SessionID, sess.SessionID, inc.IncarnationID, domain.CodeInvalidState, now)
		return res, nil, rerr
	}
	if err := n.acceptManagedTx(ctx, tx, ap, env, sess.SessionID, sess.SessionID, inc.IncarnationID, "", sess.Adapter, sess.NativeSessionRef, now); err != nil {
		return nil, nil, err
	}
	acceptedJSON := encodeResult(resultPayload{CommandID: env.CommandID, Status: domain.CommandAccepted, SessionID: sess.SessionID, IncarnationID: inc.IncarnationID, StreamID: sess.SessionID})
	sessionID, incarnationID, epoch, nativeRef, adapterName := sess.SessionID, inc.IncarnationID, sess.ControlEpoch, sess.NativeSessionRef, sess.Adapter
	launch := func() { n.executeManagedInterrupt(env, adapterName, sessionID, incarnationID, epoch, nativeRef) }
	return &CommandResult{CommandID: env.CommandID, Status: domain.CommandAccepted, ResultJSON: acceptedJSON, SessionID: sessionID, IncarnationID: incarnationID}, launch, nil
}

func (n *Node) executeManagedInterrupt(env domain.CommandEnvelope, adapterName, sessionID, incarnationID string, epoch uint64, nativeRef string) {
	ad := n.adapterByName(adapterName)
	var err error
	if ad == nil {
		err = domain.Err(domain.CodeAgentProtocolError)
	} else if intr, ok := ad.(adapter.Interrupter); ok {
		ctx, cancel := context.WithTimeout(n.ctx, managedLifecycleTimeout)
		err = intr.Interrupt(ctx, sessionID)
		cancel()
	} else {
		err = domain.Err(domain.CodeUnsupportedCapability)
	}
	if n.ctx.Err() != nil {
		return
	}
	now := domain.NowMillis(n.clock)
	_ = n.applyManagedTx(func(ctx context.Context, tx *sql.Tx, ap *eventstore.Appender) error {
		sess, inc, lerr := n.loadCurrentSession(ctx, tx, sessionID)
		if lerr != nil {
			return lerr
		}
		if sess == nil || inc == nil || sess.CurrentIncarnationID != incarnationID || sess.ControlEpoch != epoch {
			return n.managedInterruptCommandTx(ctx, tx, ap, env, sessionID, incarnationID, "", sessionID, adapterName, nativeRef, now)
		}
		if err != nil {
			return n.managedFailCommandTx(ctx, tx, ap, env, sessionID, incarnationID, "", sessionID, adapterName, nativeRef, managedErrorCode(err), now)
		}
		if inc.State != domain.IncarnationRunning && inc.State != domain.IncarnationWaitingApproval {
			return n.managedInterruptCommandTx(ctx, tx, ap, env, sessionID, incarnationID, "", sessionID, adapterName, nativeRef, now)
		}
		newEpoch := sess.ControlEpoch + 1
		if _, uerr := tx.ExecContext(ctx, `UPDATE sessions SET control_epoch = ?, updated_at = ? WHERE session_id = ?`, newEpoch, now, sess.SessionID); uerr != nil {
			return domain.Err(domain.CodeInternal)
		}
		sess.ControlEpoch = newEpoch
		actorKind, actorID := commandActor(env)
		if terr := n.transitionTx(ctx, tx, ap, sess, inc, domain.IncarnationWaitingInput, newEpoch, now, env.CommandID, actorKind, actorID); terr != nil {
			return terr
		}
		if _, cerr := approval.CancelPendingTx(ctx, tx, ap, sess.SessionID, inc.IncarnationID, now, env.CommandID); cerr != nil {
			return cerr
		}
		_, cerr := n.managedCompleteCommandTx(ctx, tx, ap, env, sessionID, incarnationID, "", sessionID, adapterName, sess.NativeSessionRef, resultPayload{
			State: domain.IncarnationWaitingInput, Epoch: newEpoch,
		}, now)
		return cerr
	})
}

func nonNilBytes(b []byte) []byte {
	if b == nil {
		return []byte{}
	}
	return append([]byte{}, b...)
}

const (
	bindingReasonAligned       = "选定范围与执行位置一致"
	bindingReasonIsolated      = "执行时自动隔离到独立位置，属正常行为"
	bindingReasonObserved      = "已有会话只能查看"
	bindingReasonReconfirm     = "执行位置需要重新确认"
	bindingReasonRebindPending = "重新确认位置尚未完成"
	bindingDefaultSelected     = "选定工作区"
	bindingDefaultActual       = "当前执行位置"
)

var driftReasonLabels = map[string]string{
	driftReasonMissing:          "原执行位置已不可用",
	driftReasonMoved:            "执行位置已变更",
	driftReasonBase:             "基线已发生变化",
	"workspace_drift_detected":  "执行位置发生变化",
	"workspace_rebind_conflict": "重新确认位置时出现冲突",
	"workspace_stale":           "位置信息已过期",
	"unsupported_rebind":        "当前会话无法重新确认位置",
	driftReasonGeneration:       bindingReasonReconfirm,
	driftReasonStale:            bindingReasonReconfirm,
}

// WorkspaceBindingSummary is the authoritative safe projection for a managed
// session. It loads the persisted binding and requested/execution references
// on demand for read paths that did not already carry them.
func (n *Node) WorkspaceBindingSummary(sessionID string) *WorkspaceBindingSummary {
	if n == nil || n.db == nil || sessionID == "" {
		return nil
	}
	var out *WorkspaceBindingSummary
	_ = n.db.WithReadTx(n.ctx, func(tx *sql.Tx) error {
		sess, err := loadSessionQ(n.ctx, tx, sessionID)
		if err != nil || sess == nil {
			return err
		}
		out = n.projectWorkspaceBindingSummary(sess.WorkspaceBinding, sess.RequestedWorkspaceRef, sess.ExecutionWorkspaceRef, false, "")
		return nil
	})
	return out
}

// ObservedWorkspaceBindingSummary projects the safe read-only summary for an
// observed native session. cwdHandle must already be an opaque digest.
func ObservedWorkspaceBindingSummary(cwdHandle string) *WorkspaceBindingSummary {
	return projectWorkspaceBindingSummary(nil, nil, nil, true, cwdHandle)
}

func (n *Node) projectWorkspaceBindingSummary(b *domain.WorkspaceBinding, requested, execution *domain.WorkspaceRef, observed bool, cwdHandle string) *WorkspaceBindingSummary {
	return projectWorkspaceBindingSummary(b, requested, execution, observed, cwdHandle)
}

func projectWorkspaceBindingSummary(b *domain.WorkspaceBinding, requested, execution *domain.WorkspaceRef, observed bool, cwdHandle string) *WorkspaceBindingSummary {
	if b == nil && !observed {
		return nil
	}
	s := &WorkspaceBindingSummary{
		RequestedRef: safeWorkspaceRefSummary(requested),
		ExecutionRef: safeWorkspaceRefSummary(execution),
	}
	if b != nil {
		s.Status = b.Status
		s.Generation = b.Generation
		s.LeaseEpoch = b.LeaseEpoch
		s.LastConfirmedAt = b.LastConfirmedAt
		s.DriftReasons = safeDriftReasons(b.DriftReasons)
	}
	if observed {
		if s.ExecutionRef == nil {
			s.ExecutionRef = &WorkspaceRefSummary{}
		}
		if handle := safeCwdDigest(cwdHandle); handle != "" {
			s.ExecutionRef.CwdHandle = handle
		}
		s.WritePaused = true
		s.Reason = bindingReasonObserved
		return s
	}
	status := s.Status
	if status == domain.WorkspaceBindingStale || status == domain.WorkspaceBindingRebind || domain.WorkspaceBindingTerminal(status) {
		s.WritePaused = true
		s.Reason = bindingReasonReconfirm
		if len(s.DriftReasons) > 0 {
			s.Reason = "原因：" + s.DriftReasons[0]
		} else if status == domain.WorkspaceBindingRebind {
			s.Reason = bindingReasonRebindPending
		}
		return s
	}
	selected := firstNonEmpty(s.SelectedWorkspace, bindingDefaultSelected)
	actual := firstNonEmpty(s.ActualExecutionLocation, bindingDefaultActual)
	if s.isolated(selected, actual) {
		s.Reason = bindingReasonIsolated
		if s.ActualExecutionLocation == "" {
			s.ActualExecutionLocation = "独立执行位置"
		}
	} else {
		s.Reason = bindingReasonAligned
	}
	return s
}

func (s *WorkspaceBindingSummary) isolated(selected, actual string) bool {
	if s == nil {
		return false
	}
	if s.ExecutionRef != nil && len(s.ExecutionRef.Worktrees) > 0 {
		return true
	}
	if s.RequestedRef != nil && (s.RequestedRef.IsolationPreference == "isolated" || s.RequestedRef.IsolationPreference == domain.RebindModeNodeIsolated) {
		return true
	}
	if s.RequestedRef != nil && s.ExecutionRef != nil && s.RequestedRef.WorkspaceID != "" &&
		s.ExecutionRef.WorkspaceID != "" && s.RequestedRef.WorkspaceID != s.ExecutionRef.WorkspaceID {
		return true
	}
	return selected != actual
}

func firstNonEmpty(values ...string) string {
	for _, v := range values {
		if v != "" {
			return v
		}
	}
	return ""
}

func safeDriftReasons(reasons []string) []string {
	out := make([]string, 0, len(reasons))
	for _, reason := range reasons {
		label, ok := driftReasonLabels[reason]
		if !ok {
			label = bindingReasonReconfirm
		}
		seen := false
		for _, existing := range out {
			if existing == label {
				seen = true
				break
			}
		}
		if !seen {
			out = append(out, label)
		}
	}
	return out
}

func safeWorkspaceRefSummary(ref *domain.WorkspaceRef) *WorkspaceRefSummary {
	if ref == nil {
		return nil
	}
	out := &WorkspaceRefSummary{
		WorkspaceID:         safeWorkspaceID(ref.WorkspaceID),
		CwdHandle:           safeCwdDigest(ref.CwdHandle),
		IsolationPreference: safeShortLabel(ref.IsolationPreference),
		VerifiedAt:          safeShortLabel(ref.VerifiedAt),
	}
	for _, wt := range ref.Worktrees {
		repo := safeRepositoryID(wt.RepositoryID)
		if repo == "" {
			continue
		}
		out.Worktrees = append(out.Worktrees, WorkspaceRefTreeSummary{
			RepositoryID: repo,
			BaseSHA:      safeShortDigest(wt.BaseSHA),
		})
	}
	return out
}

func safeRepositoryID(value string) string {
	if value == "" || len(value) > 256 || strings.ContainsAny(value, "\\ \t\r\n") ||
		strings.Contains(value, "..") || strings.Contains(value, "://") ||
		strings.HasPrefix(value, "/") || strings.HasSuffix(value, "/") ||
		strings.Count(value, "/") > 1 {
		return ""
	}
	return value
}

func safeWorkspaceID(value string) string {
	if value == "" || len(value) > 256 || strings.ContainsAny(value, "/\\ \t\r\n") ||
		strings.Contains(value, "..") || strings.Contains(value, "://") {
		return ""
	}
	return value
}

func safeShortLabel(value string) string {
	if value == "" || len(value) > 64 || strings.ContainsAny(value, "/\\ \t\r\n") {
		return ""
	}
	return value
}

func safeShortDigest(value string) string {
	if value == "" || len(value) > 64 || strings.ContainsAny(value, "/\\ \t\r\n") {
		return ""
	}
	if len(value) > 8 {
		return value[:8]
	}
	return value
}

func safeCwdDigest(value string) string {
	if len(value) != 64 {
		return ""
	}
	for i := 0; i < len(value); i++ {
		c := value[i]
		if !((c >= '0' && c <= '9') || (c >= 'a' && c <= 'f')) {
			return ""
		}
	}
	return value
}
