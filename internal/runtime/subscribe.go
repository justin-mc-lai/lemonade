package runtime

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"time"

	"github.com/lemonade-app/lemonade/internal/command"
	"github.com/lemonade-app/lemonade/internal/domain"
	"github.com/lemonade-app/lemonade/internal/eventstore"
)

type subscription struct {
	node      *Node
	hubSub    *eventstore.Subscriber
	rr        domain.ReadRequest
	streamID  string
	sessionID string
	notify    chan struct{}
}

var (
	errSlowConsumer = errors.New("slow_consumer")
	errSubCanceled  = errors.New("canceled")
)

func (n *Node) authorizeRead(ctx context.Context, rr domain.ReadRequest, kind, targetID string) error {
	return n.authorizeReadWithSync(ctx, rr, kind, targetID, true)
}

// authorizeReadWithSync validates a signed read request. Direct reads refresh
// the directory best-effort so role/scope/revocation changes take effect;
// per-event subscription checks reuse the latest verified snapshot to keep
// fast subscribers draining bursts while the subscription ticker/notify path
// refreshes the directory.
func (n *Node) authorizeReadWithSync(ctx context.Context, rr domain.ReadRequest, kind, targetID string, syncDir bool) error {
	if rr.SpaceID != n.cfg.SpaceID || rr.TargetService != domain.TargetServiceNode ||
		rr.RequestKind != kind || rr.SignerKind != domain.SignerKindDevice {
		return domain.Err(domain.CodeInvalidReadRequest)
	}
	now := domain.NowMillis(n.clock)
	if syncDir && n.cfg.DirectoryClient != nil {
		_ = n.SyncDirectory(ctx)
	}
	n.mu.Lock()
	defer n.mu.Unlock()
	if n.closed {
		return domain.Err(domain.CodeInternal)
	}
	now = domain.NowMillis(n.clock)
	if n.revokedKnown {
		return domain.Err(domain.CodeNodeRevoked)
	}
	if !n.snapshotValidLocked(now) {
		return domain.ErrRetry(domain.CodeAuthorizationUnavailable)
	}
	snap := n.meta.Snapshot
	nodeEntry := command.FindNode(snap, n.cfg.NodeID)
	if nodeEntry == nil || nodeEntry.Status != domain.StatusActive {
		return domain.Err(domain.CodeNodeRevoked)
	}
	device := command.FindDevice(snap, rr.SignerID)
	if device == nil {
		return domain.Err(domain.CodeMembershipNotActive)
	}
	if err := domain.VerifyReadRequest(device.Ed25519Public, rr); err != nil {
		return err
	}
	if rr.TargetID != targetID {
		return domain.Err(domain.CodeInvalidReadRequest)
	}
	if device.Status == domain.StatusRevoked {
		return domain.Err(domain.CodeMembershipRevoked)
	}
	if device.Status != domain.StatusActive {
		return domain.Err(domain.CodeMembershipNotActive)
	}
	if now > rr.ExpiresAt {
		return domain.Err(domain.CodeReadExpired)
	}
	if !domain.ValidRole(device.Role) {
		return domain.Err(domain.CodeRoleDenied)
	}
	if !domain.ScopeAllows(device.NodeScope, n.cfg.NodeID) {
		return domain.Err(domain.CodeNodeOutOfScope)
	}
	return nil
}

func (n *Node) GetCommandResult(ctx context.Context, rr domain.ReadRequest, commandID string) (*CommandResult, error) {
	if err := n.authorizeRead(ctx, rr, domain.RequestKindCommandResult, commandID); err != nil {
		return nil, err
	}
	e, err := command.Lookup(ctx, n.db.ReadDB(), commandID)
	if err != nil {
		return nil, err
	}
	if e == nil {
		return nil, domain.Err(domain.CodeNotFound)
	}
	return resultFromInbox(e), nil
}

func (n *Node) GetSession(ctx context.Context, rr domain.ReadRequest, sessionID string) (*SessionView, error) {
	if err := n.authorizeRead(ctx, rr, domain.RequestKindSession, sessionID); err != nil {
		return nil, err
	}
	var view *SessionView
	err := n.db.WithReadTx(ctx, func(tx *sql.Tx) error {
		sess, inc, err := n.loadCurrentSession(ctx, tx, sessionID)
		if err != nil {
			return err
		}
		if sess == nil {
			return domain.Err(domain.CodeNotFound)
		}
		view = n.sessionView(sess, inc)
		return nil
	})
	if err != nil {
		return nil, err
	}
	return view, nil
}

func scanApprovalRow(s interface{ Scan(...any) error }) (*approvalRow, error) {
	var r approvalRow
	var allowedJSON string
	if err := s.Scan(&r.ApprovalID, &r.SessionID, &r.IncarnationID, &r.ControlEpoch, &r.ToolCallID,
		&r.ActionKind, &r.ActionSummary, &r.Status, &r.ExpiresAt, &allowedJSON, &r.CreatedAt, &r.ResolvedAt); err != nil {
		return nil, err
	}
	if err := json.Unmarshal([]byte(allowedJSON), &r.AllowedDecisions); err != nil {
		return nil, domain.Err(domain.CodeInternal)
	}
	return &r, nil
}

func (n *Node) ListApprovals(ctx context.Context, rr domain.ReadRequest, sessionID string) ([]ApprovalView, error) {
	if err := n.authorizeRead(ctx, rr, domain.RequestKindListApprovals, sessionID); err != nil {
		return nil, err
	}
	var out []ApprovalView
	err := n.db.WithReadTx(ctx, func(tx *sql.Tx) error {
		sess, err := loadSessionQ(ctx, tx, sessionID)
		if err != nil {
			return err
		}
		if sess == nil {
			return domain.Err(domain.CodeNotFound)
		}
		rows, err := tx.QueryContext(ctx, `SELECT approval_id, session_id, incarnation_id, control_epoch, tool_call_id,
			action_kind, action_summary, status, expires_at, allowed_decisions, created_at, resolved_at
			FROM approval_requests WHERE session_id = ? ORDER BY created_at, rowid`, sessionID)
		if err != nil {
			return domain.Err(domain.CodeInternal)
		}
		defer rows.Close()
		for rows.Next() {
			r, err := scanApprovalRow(rows)
			if err != nil {
				return err
			}
			out = append(out, approvalView(r))
		}
		if err := rows.Err(); err != nil {
			return domain.Err(domain.CodeInternal)
		}
		return nil
	})
	if err != nil {
		return nil, err
	}
	if out == nil {
		out = []ApprovalView{}
	}
	return out, nil
}

func (n *Node) buildSnapshotTx(ctx context.Context, tx *sql.Tx, streamID, sessionID string) (*Snapshot, error) {
	head, err := eventstore.GetStreamHead(ctx, tx, streamID)
	if err != nil {
		return nil, err
	}
	snap := &Snapshot{
		StreamID:         streamID,
		SnapshotSeq:      head.LastSeq,
		PrunedThroughSeq: head.PrunedThroughSeq,
		PendingApprovals: []ApprovalView{},
	}
	if sessionID != "" {
		sess, inc, err := n.loadCurrentSession(ctx, tx, sessionID)
		if err != nil {
			return nil, err
		}
		if sess == nil {
			return nil, domain.Err(domain.CodeNotFound)
		}
		snap.Session = n.sessionView(sess, inc)
		if inc != nil {
			snap.AdapterCapabilities = append([]string(nil), inc.Capabilities...)
		}
		rows, err := tx.QueryContext(ctx, `SELECT approval_id, session_id, incarnation_id, control_epoch, tool_call_id,
			action_kind, action_summary, status, expires_at, allowed_decisions, created_at, resolved_at
			FROM approval_requests WHERE session_id = ? AND status = ? ORDER BY created_at, rowid`, sessionID, domain.ApprovalPending)
		if err != nil {
			return nil, domain.Err(domain.CodeInternal)
		}
		defer rows.Close()
		for rows.Next() {
			r, err := scanApprovalRow(rows)
			if err != nil {
				return nil, err
			}
			snap.PendingApprovals = append(snap.PendingApprovals, approvalView(r))
		}
		if err := rows.Err(); err != nil {
			return nil, domain.Err(domain.CodeInternal)
		}
	}
	return snap, nil
}

func (n *Node) GetSnapshot(ctx context.Context, rr domain.ReadRequest, streamID, sessionID string) (*Snapshot, error) {
	if streamID == "" {
		streamID = sessionID
	}
	if err := n.authorizeRead(ctx, rr, domain.RequestKindSnapshot, streamID); err != nil {
		return nil, err
	}
	if streamID == "" {
		return nil, domain.Err(domain.CodeInvalidPayload)
	}
	if sessionID == "" {
		if sess, err := loadSessionQ(ctx, n.db.ReadDB(), streamID); err == nil && sess != nil {
			sessionID = streamID
		}
	}
	var snap *Snapshot
	err := n.db.WithReadTx(ctx, func(tx *sql.Tx) error {
		var err error
		snap, err = n.buildSnapshotTx(ctx, tx, streamID, sessionID)
		return err
	})
	if err != nil {
		return nil, err
	}
	return snap, nil
}

func (n *Node) SubscribeEvents(ctx context.Context, rr domain.ReadRequest, streamID string, afterSeq uint64) (<-chan SubscriptionFrame, error) {
	if streamID == "" {
		return nil, domain.Err(domain.CodeInvalidPayload)
	}
	if err := n.authorizeRead(ctx, rr, domain.RequestKindSubscribeEvents, streamID); err != nil {
		return nil, err
	}
	sessionID := ""
	if sess, err := loadSessionQ(ctx, n.db.ReadDB(), streamID); err == nil && sess != nil {
		sessionID = streamID
	}
	n.mu.Lock()
	if n.closed {
		n.mu.Unlock()
		return nil, domain.Err(domain.CodeInternal)
	}
	sub := n.hub.Subscribe(streamID)
	var reset bool
	var resetSnap *Snapshot
	var catchup []eventstore.Event
	var cursor uint64
	err := n.db.WithReadTx(ctx, func(tx *sql.Tx) error {
		head, err := eventstore.GetStreamHead(ctx, tx, streamID)
		if err != nil {
			return err
		}
		if sessionID != "" {
			sess, err := loadSessionQ(ctx, tx, sessionID)
			if err != nil {
				return err
			}
			if sess == nil {
				return domain.Err(domain.CodeNotFound)
			}
		}
		if afterSeq < head.PrunedThroughSeq {
			reset = true
			snap, err := n.buildSnapshotTx(ctx, tx, streamID, sessionID)
			if err != nil {
				return err
			}
			resetSnap = snap
			cursor = head.LastSeq
			return nil
		}
		cursor = afterSeq
		catchup, err = eventstore.ListAfter(ctx, tx, streamID, afterSeq, 0)
		return err
	})
	if err != nil {
		n.hub.Unsubscribe(sub)
		n.mu.Unlock()
		return nil, err
	}
	s := &subscription{
		node:      n,
		hubSub:    sub,
		rr:        rr,
		streamID:  streamID,
		sessionID: sessionID,
		notify:    make(chan struct{}, 1),
	}
	n.subs[s] = struct{}{}
	n.wg.Add(1)
	n.mu.Unlock()
	out := make(chan SubscriptionFrame)
	go func() {
		defer n.wg.Done()
		defer close(out)
		defer func() {
			n.mu.Lock()
			delete(n.subs, s)
			n.mu.Unlock()
			n.hub.Unsubscribe(sub)
		}()
		n.runSubscription(ctx, s, out, reset, resetSnap, catchup, cursor)
	}()
	return out, nil
}

func (n *Node) sendFrame(ctx context.Context, sub *eventstore.Subscriber, out chan SubscriptionFrame, frame SubscriptionFrame, wait bool) error {
	timer := time.NewTimer(n.cfg.SubscriptionWriteTimeout)
	defer timer.Stop()
	if !wait {
		select {
		case out <- frame:
			return nil
		case <-sub.Overflowed():
			return errSlowConsumer
		case <-ctx.Done():
			return errSubCanceled
		case <-n.ctx.Done():
			return errSubCanceled
		case <-timer.C:
			return errSlowConsumer
		}
	}
	select {
	case out <- frame:
		return nil
	case <-sub.Overflowed():
		return errSlowConsumer
	case <-ctx.Done():
		return errSubCanceled
	case <-n.ctx.Done():
		return errSubCanceled
	case <-timer.C:
		return errSlowConsumer
	}
}

func sendErrorFrame(out chan SubscriptionFrame, code string, wait time.Duration) {
	frame := SubscriptionFrame{ErrorCode: code}
	if wait <= 0 {
		select {
		case out <- frame:
		default:
		}
		return
	}
	timer := time.NewTimer(wait)
	defer timer.Stop()
	select {
	case out <- frame:
	case <-timer.C:
	}
}

func errorCode(err error) string {
	if de, ok := domain.AsError(err); ok && de.Code != "" {
		return de.Code
	}
	return domain.CodeInternal
}

func (n *Node) runSubscription(ctx context.Context, s *subscription, out chan SubscriptionFrame,
	reset bool, resetSnap *Snapshot, catchup []eventstore.Event, cursor uint64) {
	lastSent := cursor
	checkAuth := func() error {
		return n.authorizeRead(ctx, s.rr, domain.RequestKindSubscribeEvents, s.streamID)
	}
	checkAuthLocal := func() error {
		return n.authorizeReadWithSync(ctx, s.rr, domain.RequestKindSubscribeEvents, s.streamID, false)
	}
	if reset {
		if err := checkAuth(); err != nil {
			sendErrorFrame(out, errorCode(err), 100*time.Millisecond)
			return
		}
		if err := n.sendFrame(ctx, s.hubSub, out, SubscriptionFrame{Reset: true, Snapshot: resetSnap}, true); err != nil {
			if errors.Is(err, errSlowConsumer) {
				sendErrorFrame(out, domain.CodeSlowConsumer, 0)
			}
			return
		}
		lastSent = resetSnap.SnapshotSeq
	}
	for _, ev := range catchup {
		if ev.Seq <= lastSent {
			continue
		}
		if err := checkAuthLocal(); err != nil {
			sendErrorFrame(out, errorCode(err), 100*time.Millisecond)
			return
		}
		frame := SubscriptionFrame{Event: eventView(ev)}
		if err := n.sendFrame(ctx, s.hubSub, out, frame, true); err != nil {
			if errors.Is(err, errSlowConsumer) {
				sendErrorFrame(out, domain.CodeSlowConsumer, 0)
			}
			return
		}
		lastSent = ev.Seq
	}
	ticker := time.NewTicker(50 * time.Millisecond)
	defer ticker.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-n.ctx.Done():
			return
		case <-s.notify:
			if err := checkAuthLocal(); err != nil {
				sendErrorFrame(out, errorCode(err), 100*time.Millisecond)
				return
			}
		case <-ticker.C:
			if err := checkAuth(); err != nil {
				sendErrorFrame(out, errorCode(err), 100*time.Millisecond)
				return
			}
		case <-s.hubSub.Overflowed():
			sendErrorFrame(out, domain.CodeSlowConsumer, 0)
			return
		case ev := <-s.hubSub.Events():
			if ev.Seq <= lastSent {
				continue
			}
			if err := checkAuthLocal(); err != nil {
				sendErrorFrame(out, errorCode(err), 100*time.Millisecond)
				return
			}
			frame := SubscriptionFrame{Event: eventView(ev)}
			if err := n.sendFrame(ctx, s.hubSub, out, frame, true); err != nil {
				if errors.Is(err, errSlowConsumer) {
					sendErrorFrame(out, domain.CodeSlowConsumer, 0)
				}
				return
			}
			lastSent = ev.Seq
		}
	}
}
