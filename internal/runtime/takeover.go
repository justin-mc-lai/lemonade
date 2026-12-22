package runtime

import (
	"context"
	"database/sql"
	"strings"

	"github.com/lemonade-app/lemonade/internal/adapter"
	"github.com/lemonade-app/lemonade/internal/approval"
	"github.com/lemonade-app/lemonade/internal/command"
	"github.com/lemonade-app/lemonade/internal/domain"
	"github.com/lemonade-app/lemonade/internal/eventstore"
)

// handleSessionTakeoverTx performs the read-only qualification for a verified
// running-session takeover. External process work happens only after the
// accepted command has been committed, so a failure never leaves a half-owned
// incarnation.
func (n *Node) handleSessionTakeoverTx(ctx context.Context, tx *sql.Tx, ap *eventstore.Appender, env domain.CommandEnvelope, now int64) (*CommandResult, func(), error) {
	payload, err := domain.DecodeSessionTakeoverPayload(env.Payload)
	if err != nil || env.Target.SessionID == "" {
		res, _, rerr := n.rejectNewCommandTx(ctx, tx, ap, env, domain.CodeInvalidPayload, now)
		return res, nil, rerr
	}
	sess, inc, rejected, err := n.loadCommandSessionTx(ctx, tx, ap, env, now)
	if err != nil || rejected != nil {
		return rejected, nil, err
	}
	// Double fence: the signed preconditions were checked by
	// loadCommandSessionTx; the payload generation is checked again here.
	// A drifted or stale binding must never stop a process or create an
	// incarnation.
	binding := bindingOf(sess)
	if binding.Status != domain.WorkspaceBindingBound {
		res, _, rerr := n.rejectInTx(ctx, tx, ap, env, sess.SessionID, sess.SessionID, inc.IncarnationID, domain.CodeWorkspaceStale, now)
		return res, nil, rerr
	}
	if payload.ExpectedWorkspaceGeneration != 0 && payload.ExpectedWorkspaceGeneration != binding.Generation {
		res, _, rerr := n.rejectInTx(ctx, tx, ap, env, sess.SessionID, sess.SessionID, inc.IncarnationID, domain.CodeWorkspaceDriftDetected, now)
		return res, nil, rerr
	}
	if sess.Adapter == adapter.NameFake || sess.Adapter == "" {
		res, _, rerr := n.rejectInTx(ctx, tx, ap, env, sess.SessionID, sess.SessionID, inc.IncarnationID, domain.CodeUnsupportedCapability, now)
		return res, nil, rerr
	}
	ad := n.adapterByName(sess.Adapter)
	if ad == nil {
		res, _, rerr := n.rejectInTx(ctx, tx, ap, env, sess.SessionID, sess.SessionID, inc.IncarnationID, domain.CodeAgentUnavailable, now)
		return res, nil, rerr
	}
	drv, ok := ad.(adapter.Driver)
	if !ok || !drv.Descriptor().StaticCapabilities.Supports(domain.CommandTypeSessionTakeover) {
		res, _, rerr := n.rejectInTx(ctx, tx, ap, env, sess.SessionID, sess.SessionID, inc.IncarnationID, domain.CodeUnsupportedCapability, now)
		return res, nil, rerr
	}
	if _, ok := ad.(adapter.SessionResumer); !ok {
		res, _, rerr := n.rejectInTx(ctx, tx, ap, env, sess.SessionID, sess.SessionID, inc.IncarnationID, domain.CodeUnsupportedCapability, now)
		return res, nil, rerr
	}
	switch inc.State {
	case domain.IncarnationRunning, domain.IncarnationWaitingInput, domain.IncarnationWaitingApproval, domain.IncarnationPaused:
	default:
		res, _, rerr := n.rejectInTx(ctx, tx, ap, env, sess.SessionID, sess.SessionID, inc.IncarnationID, domain.CodeTakeoverUnsafe, now)
		return res, nil, rerr
	}
	// The native thread in the payload must be the same one this incarnation
	// owns. A mismatch is an unsafe handoff and changes nothing.
	if payload.NativeSessionID != "" && !strings.HasSuffix(sess.NativeSessionRef, ":"+payload.NativeSessionID) {
		res, _, rerr := n.rejectInTx(ctx, tx, ap, env, sess.SessionID, sess.SessionID, inc.IncarnationID, domain.CodeTakeoverUnsafe, now)
		return res, nil, rerr
	}
	if payload.ModelLabel != "" && sess.ModelLabel != "" && payload.ModelLabel != sess.ModelLabel {
		res, _, rerr := n.rejectInTx(ctx, tx, ap, env, sess.SessionID, sess.SessionID, inc.IncarnationID, domain.CodeModelNotAvailable, now)
		return res, nil, rerr
	}
	n.takeoverMu.Lock()
	if n.takeoverBusy[sess.SessionID] != "" {
		n.takeoverMu.Unlock()
		res, _, rerr := n.rejectInTx(ctx, tx, ap, env, sess.SessionID, sess.SessionID, inc.IncarnationID, domain.CodeTakeoverBusy, now)
		return res, nil, rerr
	}
	n.takeoverBusy[sess.SessionID] = env.CommandID
	n.takeoverMu.Unlock()

	if err := n.acceptManagedTx(ctx, tx, ap, env, sess.SessionID, sess.SessionID, inc.IncarnationID, "", ad.Name(), sess.NativeSessionRef, now); err != nil {
		n.clearTakeoverBusy(sess.SessionID, env.CommandID)
		return nil, nil, err
	}
	accepted := encodeResult(resultPayload{
		CommandID: env.CommandID, Status: domain.CommandAccepted,
		SessionID: sess.SessionID, IncarnationID: inc.IncarnationID,
		StreamID: sess.SessionID, Adapter: ad.Name(),
	})
	oldIncID := inc.IncarnationID
	oldEpoch := sess.ControlEpoch
	expectedGen := binding.Generation
	return &CommandResult{
		CommandID: env.CommandID, Status: domain.CommandAccepted,
		ResultJSON: accepted, SessionID: sess.SessionID, IncarnationID: oldIncID,
	}, func() {
		n.executeSessionTakeover(env, ad, payload, sess.Adapter, sess.NativeSessionRef, sess.SessionID, oldIncID, oldEpoch, expectedGen, now)
	}, nil
}

func (n *Node) clearTakeoverBusy(sessionID, commandID string) {
	n.takeoverMu.Lock()
	if n.takeoverBusy[sessionID] == commandID {
		delete(n.takeoverBusy, sessionID)
	}
	n.takeoverMu.Unlock()
}

func (n *Node) executeSessionTakeover(env domain.CommandEnvelope, ad adapter.Adapter, payload domain.SessionTakeoverPayload, adapterName, nativeRef, sessionID, oldIncID string, oldEpoch, expectedGen uint64, now int64) {
	defer n.clearTakeoverBusy(sessionID, env.CommandID)
	// Re-read the binding before touching the external process. A binding that
	// went stale between acceptance and execution must not stop the app.
	var fenceCode string
	_ = n.db.WithReadTx(n.ctx, func(tx *sql.Tx) error {
		sess, err := loadSessionQ(n.ctx, tx, sessionID)
		if err != nil || sess == nil {
			fenceCode = domain.CodeWorkspaceStale
			return nil
		}
		b := bindingOf(sess)
		if b.Status != domain.WorkspaceBindingBound || b.Generation != expectedGen {
			fenceCode = domain.CodeWorkspaceStale
		}
		return nil
	})
	if fenceCode != "" {
		n.finishTakeoverFailed(env, sessionID, oldIncID, adapterName, nativeRef, fenceCode, now)
		return
	}
	ctx, cancel := context.WithTimeout(n.ctx, managedLifecycleTimeout)
	defer cancel()
	resumer, ok := ad.(adapter.SessionResumer)
	if !ok {
		n.finishTakeoverFailed(env, sessionID, oldIncID, adapterName, nativeRef, domain.CodeUnsupportedCapability, now)
		return
	}
	// The official stop closes the old app-server connection. ResumeSession
	// then re-attaches to the same native thread through thread/resume.
	_ = ad.Stop(ctx, sessionID)
	newIncID := domain.NewID("inc")
	req := adapter.ResumeRequest{
		SessionID: sessionID, IncarnationID: newIncID, NativeSessionRef: nativeRef,
		Epoch: oldEpoch + 1, Scenario: append([]byte(nil), payload.Scenario...), NewIncarnation: true,
	}
	if err := resumer.ResumeSession(ctx, req); err != nil {
		n.finishTakeoverFailed(env, sessionID, oldIncID, adapterName, nativeRef, managedErrorCode(err), now)
		return
	}
	caps := effectiveDriverCapabilities(ad, ad.Capabilities()).List()
	actorKind, actorID := commandActor(env)
	err := n.applyManagedTx(func(ctx context.Context, tx *sql.Tx, ap *eventstore.Appender) error {
		sess, inc, err := n.loadCurrentSession(ctx, tx, sessionID)
		if err != nil {
			return err
		}
		if sess == nil || inc == nil || sess.CurrentIncarnationID != oldIncID || sess.ControlEpoch != oldEpoch {
			return n.managedInterruptCommandTx(ctx, tx, ap, env, sessionID, oldIncID, "", sessionID, adapterName, nativeRef, now)
		}
		binding := bindingOf(sess)
		if binding.Status != domain.WorkspaceBindingBound || binding.Generation != expectedGen {
			return n.managedInterruptCommandTx(ctx, tx, ap, env, sessionID, oldIncID, "", sessionID, adapterName, nativeRef, now)
		}
		if err := n.transitionTx(ctx, tx, ap, sess, inc, domain.IncarnationExited, oldEpoch, now, env.CommandID, actorKind, actorID); err != nil {
			return err
		}
		if _, err := approval.CancelPendingTx(ctx, tx, ap, sessionID, oldIncID, now, env.CommandID); err != nil {
			return err
		}
		newEpoch := oldEpoch + 1
		if _, err := tx.ExecContext(ctx, `UPDATE sessions SET current_incarnation_id = ?, control_epoch = ?, updated_at = ? WHERE session_id = ?`, newIncID, newEpoch, now, sessionID); err != nil {
			return domain.Err(domain.CodeInternal)
		}
		sess.CurrentIncarnationID = newIncID
		sess.ControlEpoch = newEpoch
		newInc, err := n.insertIncarnationTx(ctx, tx, sess, newIncID, newEpoch, now, caps)
		if err != nil {
			return err
		}
		if _, err := appendEvent(ctx, ap, sessionID, EventSessionIncarnationCreated, eventstore.VisibilityMetadata, now,
			actorKind, actorID, env.CommandID, adapterName, n.adapterVersion(adapterName), nativeRef,
			eventPayload{SessionID: sessionID, IncarnationID: newIncID, Epoch: newEpoch, Adapter: adapterName,
				NativeSessionRef: nativeRef, Capabilities: caps, StreamID: sessionID, Type: env.Type}); err != nil {
			return err
		}
		if err := n.transitionTx(ctx, tx, ap, sess, newInc, domain.IncarnationRunning, newEpoch, now, env.CommandID, actorKind, actorID); err != nil {
			return err
		}
		resJSON := encodeResult(resultPayload{
			CommandID: env.CommandID, SessionID: sessionID, IncarnationID: newIncID,
			State: domain.IncarnationRunning, Epoch: newEpoch, Capabilities: caps,
			Adapter: adapterName, NativeSessionRef: nativeRef, StreamID: sessionID,
			Idempotent: false,
		})
		if err := command.UpdateResultTx(ctx, tx, env.CommandID, domain.CommandCompleted, domain.OutcomeCompleted, "", resJSON, sessionID, newIncID, "", now); err != nil {
			return err
		}
		if _, err := appendEvent(ctx, ap, sessionID, EventCommandCompleted, eventstore.VisibilityMetadata, now,
			actorKind, actorID, env.CommandID, adapterName, n.adapterVersion(adapterName), nativeRef,
			eventPayload{CommandID: env.CommandID, Type: env.Type, Outcome: domain.OutcomeCompleted,
				SessionID: sessionID, IncarnationID: newIncID, StreamID: sessionID}); err != nil {
			return err
		}
		return nil
	})
	if err != nil {
		n.finishTakeoverFailed(env, sessionID, oldIncID, adapterName, nativeRef, managedErrorCode(err), now)
	}
}

func (n *Node) finishTakeoverFailed(env domain.CommandEnvelope, sessionID, incID, adapterName, nativeRef, reason string, now int64) {
	_ = n.applyManagedTx(func(ctx context.Context, tx *sql.Tx, ap *eventstore.Appender) error {
		return n.managedFailCommandTx(ctx, tx, ap, env, sessionID, incID, "", sessionID, adapterName, nativeRef, reason, now)
	})
}

// validateExecutorSelection re-checks the SuperBot choice against the latest
// official probe before any session is created. It never accepts a stale
// model list or a driver/agent mismatch.
func (n *Node) validateExecutorSelection(ctx context.Context, ad adapter.Adapter, payload domain.SessionStartPayload) string {
	if payload.ExecutorAgent == "" && payload.ExecutorModelLabel == "" && payload.ExecutorDriverID == "" {
		return ""
	}
	if payload.ExecutorAgent != "" && payload.ExecutorAgent != payload.Adapter {
		return domain.CodeExecutorUnavailable
	}
	prober, ok := ad.(adapter.AgentProber)
	if !ok {
		return domain.CodeExecutorUnavailable
	}
	pctx, cancel := context.WithTimeout(ctx, probeAdapterTimeout)
	defer cancel()
	res, err := prober.Probe(pctx)
	if err != nil || pctx.Err() != nil || res.Status != adapter.ProbeStatusAvailable || !res.Available {
		return domain.CodeExecutorUnavailable
	}
	if drv, ok := ad.(adapter.Driver); ok && payload.ExecutorDriverID != "" {
		if drv.Descriptor().DriverID != payload.ExecutorDriverID {
			return domain.CodeExecutorUnavailable
		}
	}
	if payload.ExecutorModelLabel != "" {
		found := false
		for _, m := range res.Models {
			if m.ID == payload.ExecutorModelLabel {
				found = true
				break
			}
		}
		if !found {
			return domain.CodeModelNotAvailable
		}
	}
	if !effectiveDriverCapabilities(ad, ad.Capabilities()).Supports(domain.CommandTypeSessionStart) {
		return domain.CodeUnsupportedCapability
	}
	return ""
}
