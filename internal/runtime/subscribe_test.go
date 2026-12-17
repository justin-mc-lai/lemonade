package runtime_test

import (
	"context"
	"testing"
	"time"

	"github.com/lemonade-app/lemonade/internal/domain"
	"github.com/lemonade-app/lemonade/internal/runtime"
)

func subscribeCtx(t *testing.T, h *harness, rr domain.ReadRequest, streamID string, afterSeq uint64) (<-chan runtime.SubscriptionFrame, context.CancelFunc) {
	t.Helper()
	ctx, cancel := context.WithCancel(context.Background())
	ch, err := h.node.SubscribeEvents(ctx, rr, streamID, afterSeq)
	if err != nil {
		cancel()
		t.Fatalf("subscribe events: %v", err)
	}
	return ch, cancel
}

func recvFrame(t *testing.T, ch <-chan runtime.SubscriptionFrame, timeout time.Duration) (runtime.SubscriptionFrame, bool) {
	t.Helper()
	timer := time.NewTimer(timeout)
	defer timer.Stop()
	select {
	case f, ok := <-ch:
		return f, ok
	case <-timer.C:
		t.Fatalf("timeout waiting for subscription frame")
		return runtime.SubscriptionFrame{}, false
	}
}

func collectEventsUntil(t *testing.T, ch <-chan runtime.SubscriptionFrame, wantSeq uint64, timeout time.Duration) []runtime.SubscriptionFrame {
	t.Helper()
	deadline := time.Now().Add(timeout)
	var frames []runtime.SubscriptionFrame
	for {
		remaining := time.Until(deadline)
		if remaining <= 0 {
			t.Fatalf("timeout waiting for seq %d; got %d frames", wantSeq, len(frames))
		}
		f, ok := recvFrame(t, ch, remaining)
		if !ok {
			t.Fatalf("subscription closed before seq %d; got %d frames", wantSeq, len(frames))
		}
		frames = append(frames, f)
		if f.Event != nil && f.Event.Seq == wantSeq {
			return frames
		}
	}
}

func readUntilClosed(t *testing.T, ch <-chan runtime.SubscriptionFrame, timeout time.Duration) []runtime.SubscriptionFrame {
	t.Helper()
	deadline := time.Now().Add(timeout)
	var frames []runtime.SubscriptionFrame
	for {
		remaining := time.Until(deadline)
		if remaining <= 0 {
			t.Fatalf("subscription did not close; got %d frames", len(frames))
		}
		select {
		case f, ok := <-ch:
			if !ok {
				return frames
			}
			frames = append(frames, f)
		case <-time.After(remaining):
			t.Fatalf("subscription did not close; got %d frames", len(frames))
		}
	}
}

func frameEvents(t *testing.T, frames []runtime.SubscriptionFrame, wantStart uint64) []*runtime.EventView {
	t.Helper()
	var out []*runtime.EventView
	seen := map[string]bool{}
	for _, f := range frames {
		if f.Reset || f.ErrorCode != "" {
			t.Fatalf("unexpected reset/error frame in event collection: %+v", f)
		}
		if f.Event == nil {
			t.Fatalf("frame with no event: %+v", f)
		}
		if f.Event.Seq != wantStart+uint64(len(out)) {
			t.Fatalf("event seq = %d, want %d", f.Event.Seq, wantStart+uint64(len(out)))
		}
		if f.Event.EventID == "" || f.Event.StreamID == "" || f.Event.Type == "" || len(f.Event.PayloadSHA256) != 32 {
			t.Fatalf("incomplete event view: %+v", f.Event)
		}
		if seen[f.Event.EventID] {
			t.Fatalf("duplicate event id %s", f.Event.EventID)
		}
		seen[f.Event.EventID] = true
		out = append(out, f.Event)
	}
	return out
}

func TestSubscriptionCatchupLiveDedupeAndResetAcrossReopen(t *testing.T) {
	h := newHarnessWith(t, func(h *harness, cfg *runtime.Config) {
		cfg.RetentionCount = 3
		cfg.RetentionDuration = time.Minute
	})
	sessionID, _ := h.startPlainSession("first")
	_, _ = h.promptPlain(sessionID, "hello")
	head := uint64(h.eventCount(sessionID))
	if head < 6 {
		t.Fatalf("expected several events, got %d", head)
	}

	// Catch-up from 0 delivers contiguous events with unique ids, then live tail.
	rr := h.ownerRead(domain.RequestKindSubscribeEvents, sessionID)
	ch, cancel := subscribeCtx(t, h, rr, sessionID, 0)
	frames := collectEventsUntil(t, ch, head, 2*time.Second)
	events := frameEvents(t, frames, 1)
	if len(events) != int(head) {
		t.Fatalf("catchup events = %d, want %d", len(events), head)
	}
	if !hasString(h.eventTypes(sessionID), "message.assistant.completed") {
		t.Fatal("missing assistant event in stream")
	}
	// Live event delivery after catch-up.
	_, liveEnv := h.sendPrompt(h.owner, sessionID, "live")
	if liveEnv.CommandID == "" {
		t.Fatal("missing live command")
	}
	h.waitIdle()
	newHead := uint64(h.eventCount(sessionID))
	liveFrames := collectEventsUntil(t, ch, newHead, 2*time.Second)
	liveEvents := frameEvents(t, liveFrames, head+1)
	if uint64(len(liveEvents)) != newHead-head {
		t.Fatalf("live events = %d, want %d", len(liveEvents), newHead-head)
	}
	cancel()

	// Reconnect from a mid-stream cursor delivers exactly the remaining events once.
	mid := uint64(4)
	rr2 := h.ownerRead(domain.RequestKindSubscribeEvents, sessionID)
	ch2, cancel2 := subscribeCtx(t, h, rr2, sessionID, mid)
	frames2 := collectEventsUntil(t, ch2, newHead, 2*time.Second)
	events2 := frameEvents(t, frames2, mid+1)
	if uint64(len(events2)) != newHead-mid {
		t.Fatalf("mid catchup = %d, want %d", len(events2), newHead-mid)
	}
	cancel2()

	// Advance the trusted clock so old events cross the retention duration, then
	// prune with a small count threshold.
	h.clock.Advance(2 * time.Minute)
	if err := h.node.RunMaintenance(context.Background()); err != nil {
		t.Fatalf("run maintenance: %v", err)
	}
	pruned := uint64(h.queryInt(`SELECT pruned_through_seq FROM stream_heads WHERE stream_id = ?`, sessionID))
	if pruned == 0 || pruned >= newHead {
		t.Fatalf("pruned_through_seq = %d, head = %d", pruned, newHead)
	}
	if got := h.queryInt(`SELECT COUNT(*) FROM events WHERE stream_id = ?`, sessionID); got != int(newHead-pruned) {
		t.Fatalf("remaining events = %d, want %d", got, newHead-pruned)
	}
	// Cursor at/after pruned_through_seq resumes from persisted events without reset.
	rr3 := h.ownerRead(domain.RequestKindSubscribeEvents, sessionID)
	ch3, cancel3 := subscribeCtx(t, h, rr3, sessionID, pruned)
	frames3 := collectEventsUntil(t, ch3, newHead, 2*time.Second)
	events3 := frameEvents(t, frames3, pruned+1)
	if uint64(len(events3)) != newHead-pruned {
		t.Fatalf("post-prune catchup = %d, want %d", len(events3), newHead-pruned)
	}
	cancel3()

	// Cursor before pruned_through_seq gets a reset frame with the current snapshot.
	rr4 := h.ownerRead(domain.RequestKindSubscribeEvents, sessionID)
	ch4, cancel4 := subscribeCtx(t, h, rr4, sessionID, 0)
	resetFrame, ok := recvFrame(t, ch4, 2*time.Second)
	if !ok || !resetFrame.Reset || resetFrame.Snapshot == nil || resetFrame.Event != nil {
		t.Fatalf("reset frame: %+v ok=%v", resetFrame, ok)
	}
	snap := resetFrame.Snapshot
	if snap.StreamID != sessionID || snap.SnapshotSeq != newHead || snap.PrunedThroughSeq != pruned ||
		snap.Session == nil || snap.Session.State != domain.IncarnationWaitingInput || len(snap.AdapterCapabilities) != 6 {
		t.Fatalf("reset snapshot: %+v", snap)
	}
	// Events after reset continue from snapshot_seq without gaps.
	_, liveEnv2 := h.sendPrompt(h.owner, sessionID, "after reset")
	if liveEnv2.CommandID == "" {
		t.Fatal("missing post-reset command")
	}
	h.waitIdle()
	newHead2 := uint64(h.queryInt(`SELECT last_seq FROM stream_heads WHERE stream_id = ?`, sessionID))
	afterReset := collectEventsUntil(t, ch4, newHead2, 2*time.Second)
	frameEvents(t, afterReset, newHead+1)
	cancel4()

	// Close and reopen: persisted pruned_through_seq still triggers reset, and
	// the reset snapshot carries the persisted head/session state.
	h.close()
	h.reopen()
	rr5 := h.ownerRead(domain.RequestKindSubscribeEvents, sessionID)
	ch5, cancel5 := subscribeCtx(t, h, rr5, sessionID, 0)
	resetFrame2, ok := recvFrame(t, ch5, 2*time.Second)
	if !ok || !resetFrame2.Reset || resetFrame2.Snapshot == nil {
		t.Fatalf("reset frame after reopen: %+v ok=%v", resetFrame2, ok)
	}
	if resetFrame2.Snapshot.PrunedThroughSeq != pruned || resetFrame2.Snapshot.SnapshotSeq != newHead2 ||
		resetFrame2.Snapshot.Session == nil || resetFrame2.Snapshot.Session.State != domain.IncarnationWaitingInput {
		t.Fatalf("reset snapshot after reopen: %+v", resetFrame2.Snapshot)
	}
	_, liveEnv3 := h.sendPrompt(h.owner, sessionID, "after reopen")
	if liveEnv3.CommandID == "" {
		t.Fatal("missing reopen command")
	}
	h.waitIdle()
	newHead3 := uint64(h.queryInt(`SELECT last_seq FROM stream_heads WHERE stream_id = ?`, sessionID))
	afterReopen := collectEventsUntil(t, ch5, newHead3, 2*time.Second)
	frameEvents(t, afterReopen, newHead2+1)
	cancel5()
}

func TestSubscriptionAuthRecheckCloseAndResume(t *testing.T) {
	h := newHarness(t)
	sessionID, _ := h.startPlainSession("ok")
	_, _ = h.promptPlain(sessionID, "hello")
	head := uint64(h.eventCount(sessionID))

	// Scope narrowing closes the active subscription with node_out_of_scope.
	rr := h.readRequest(h.collab, domain.RequestKindSubscribeEvents, sessionID, time.Minute)
	ch, cancel := subscribeCtx(t, h, rr, sessionID, 0)
	frameEvents(t, collectEventsUntil(t, ch, head, 2*time.Second), 1)
	h.publishVersion(2, 1, func(s *domain.DirectorySnapshot) {
		for i := range s.Devices {
			if s.Devices[i].DeviceID == h.collab.id {
				s.Devices[i].NodeScope = domain.NodeScope{NodeIDs: []string{"node_other"}}
			}
		}
	})
	h.sync()
	closedFrames := readUntilClosed(t, ch, 2*time.Second)
	sawScopeError := false
	for _, f := range closedFrames {
		if f.ErrorCode != "" {
			if f.ErrorCode != domain.CodeNodeOutOfScope {
				t.Fatalf("scope close error code = %s", f.ErrorCode)
			}
			sawScopeError = true
		}
	}
	if !sawScopeError {
		t.Fatalf("expected node_out_of_scope error frame, got %+v", closedFrames)
	}
	cancel()

	// Restore scope and resume from the last received seq.
	h.publishVersion(3, 1, func(s *domain.DirectorySnapshot) {
		for i := range s.Devices {
			if s.Devices[i].DeviceID == h.collab.id {
				s.Devices[i].NodeScope = domain.NodeScope{All: true}
			}
		}
	})
	h.sync()
	rrResume := h.readRequest(h.collab, domain.RequestKindSubscribeEvents, sessionID, time.Minute)
	chResume, cancelResume := subscribeCtx(t, h, rrResume, sessionID, head)
	_, env := h.sendPrompt(h.owner, sessionID, "after scope restore")
	if env.CommandID == "" {
		t.Fatal("missing command")
	}
	h.waitIdle()
	head2 := uint64(h.eventCount(sessionID))
	frameEvents(t, collectEventsUntil(t, chResume, head2, 2*time.Second), head+1)
	cancelResume()

	// Device revocation closes the active subscription with membership_revoked.
	rr2 := h.readRequest(h.collab, domain.RequestKindSubscribeEvents, sessionID, time.Minute)
	ch2, cancel2 := subscribeCtx(t, h, rr2, sessionID, head2)
	h.publishVersion(4, 1, func(s *domain.DirectorySnapshot) {
		for i := range s.Devices {
			if s.Devices[i].DeviceID == h.collab.id {
				s.Devices[i].Status = domain.StatusRevoked
				s.Devices[i].RevokedAtVersion = 4
			}
		}
	})
	h.sync()
	closed2 := readUntilClosed(t, ch2, 2*time.Second)
	if len(closed2) == 0 || closed2[0].ErrorCode != domain.CodeMembershipRevoked {
		t.Fatalf("revocation close frames: %+v", closed2)
	}
	cancel2()

	// Restore the device; read-request expiry closes an active subscription.
	h.publishVersion(5, 1, func(s *domain.DirectorySnapshot) {
		for i := range s.Devices {
			if s.Devices[i].DeviceID == h.collab.id {
				s.Devices[i].Status = domain.StatusActive
			}
		}
	})
	h.sync()
	rr3 := h.readRequest(h.collab, domain.RequestKindSubscribeEvents, sessionID, time.Second)
	ch3, cancel3 := subscribeCtx(t, h, rr3, sessionID, head2)
	h.clock.Advance(2 * time.Second)
	closed3 := readUntilClosed(t, ch3, 2*time.Second)
	if len(closed3) == 0 || closed3[0].ErrorCode != domain.CodeReadExpired {
		t.Fatalf("expiry close frames: %+v", closed3)
	}
	cancel3()

	// Re-sign and resume from the last seq after expiry.
	rr4 := h.readRequest(h.collab, domain.RequestKindSubscribeEvents, sessionID, time.Minute)
	ch4, cancel4 := subscribeCtx(t, h, rr4, sessionID, head2)
	_, env2 := h.sendPrompt(h.owner, sessionID, "after expiry")
	if env2.CommandID == "" {
		t.Fatal("missing command")
	}
	h.waitIdle()
	head3 := uint64(h.eventCount(sessionID))
	frameEvents(t, collectEventsUntil(t, ch4, head3, 2*time.Second), head2+1)
	cancel4()

	// Node revocation from a signed snapshot closes the active subscription.
	rr5 := h.ownerRead(domain.RequestKindSubscribeEvents, sessionID)
	ch5, cancel5 := subscribeCtx(t, h, rr5, sessionID, head3)
	h.publishVersion(6, 1, func(s *domain.DirectorySnapshot) {
		s.Nodes[0].Status = domain.StatusRevoked
		s.Nodes[0].RevokedAtVersion = 6
	})
	h.sync()
	closed5 := readUntilClosed(t, ch5, 2*time.Second)
	if len(closed5) == 0 || closed5[0].ErrorCode != domain.CodeNodeRevoked {
		t.Fatalf("node revocation close frames: %+v", closed5)
	}
	cancel5()
}

func TestSubscriptionSlowConsumerIsolation(t *testing.T) {
	h := newHarnessWith(t, func(h *harness, cfg *runtime.Config) {
		cfg.SubscriptionBuffer = 8
		cfg.SubscriptionWriteTimeout = 50 * time.Millisecond
	})
	sessionID, _ := h.startPlainSession("ok")
	_, _ = h.promptPlain(sessionID, "hello")
	head := uint64(h.eventCount(sessionID))

	// Fast subscriber: drain catch-up then continuously drain live events.
	rrFast := h.ownerRead(domain.RequestKindSubscribeEvents, sessionID)
	chFast, cancelFast := subscribeCtx(t, h, rrFast, sessionID, 0)
	frameEvents(t, collectEventsUntil(t, chFast, head, 2*time.Second), 1)
	fastEvents := make(chan *runtime.EventView, 200)
	fastDone := make(chan struct{})
	go func() {
		defer close(fastDone)
		for f := range chFast {
			if f.Event != nil {
				fastEvents <- f.Event
			}
		}
	}()

	// Slow subscriber never reads.
	rrSlow := h.ownerRead(domain.RequestKindSubscribeEvents, sessionID)
	chSlow, cancelSlow := subscribeCtx(t, h, rrSlow, sessionID, head)

	// Generate 3 prompts (18 events) while the slow subscriber is blocked.
	for i := 0; i < 3; i++ {
		_, env := h.sendPrompt(h.owner, sessionID, "burst")
		if env.CommandID == "" {
			t.Fatal("missing burst command")
		}
		h.waitIdle()
	}
	newHead := uint64(h.eventCount(sessionID))
	if newHead-head != 18 {
		t.Fatalf("burst events = %d, want 18", newHead-head)
	}
	// Slow subscriber is disconnected without blocking the writer.
	slowFrames := readUntilClosed(t, chSlow, 2*time.Second)
	for _, f := range slowFrames {
		if f.ErrorCode != "" && f.ErrorCode != domain.CodeSlowConsumer {
			t.Fatalf("slow consumer error code = %s", f.ErrorCode)
		}
	}
	cancelSlow()
	// Fast subscriber received every event in order.
	got := make([]*runtime.EventView, 0, 18)
	deadline := time.After(2 * time.Second)
	for uint64(len(got)) < newHead-head {
		select {
		case ev := <-fastEvents:
			got = append(got, ev)
		case <-deadline:
			t.Fatalf("fast subscriber got %d events, want %d", len(got), newHead-head)
		}
	}
	for i, ev := range got {
		if ev.Seq != head+1+uint64(i) {
			t.Fatalf("fast event[%d] seq = %d, want %d", i, ev.Seq, head+1+uint64(i))
		}
	}
	// The node stays responsive and the slow client can resume from its last seq.
	if snap := h.snapshot(sessionID); snap.Session == nil || snap.Session.State != domain.IncarnationWaitingInput {
		t.Fatalf("snapshot while slow consumer disconnected: %+v", snap)
	}
	rrResume := h.ownerRead(domain.RequestKindSubscribeEvents, sessionID)
	chResume, cancelResume := subscribeCtx(t, h, rrResume, sessionID, head)
	frameEvents(t, collectEventsUntil(t, chResume, newHead, 2*time.Second), head+1)
	cancelResume()
	cancelFast()
	<-fastDone
}
