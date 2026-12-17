package eventstore_test

import (
	"context"
	"crypto/sha256"
	"database/sql"
	"fmt"
	"sync"
	"testing"
	"time"

	"github.com/lemonade-app/lemonade/internal/domain"
	"github.com/lemonade-app/lemonade/internal/eventstore"
	"github.com/lemonade-app/lemonade/internal/store"
)

func openDB(t *testing.T) *store.DB {
	t.Helper()
	db, err := store.Open(store.Config{Dir: t.TempDir(), DBName: "events"})
	if err != nil {
		t.Fatalf("open: %v", err)
	}
	t.Cleanup(func() { _ = db.Close() })
	if err := store.Migrate(context.Background(), db, eventstore.Migrations()); err != nil {
		t.Fatalf("migrate: %v", err)
	}
	return db
}

func appendEvent(t *testing.T, db *store.DB, stream, typ string, at int64, payload string) eventstore.Event {
	t.Helper()
	var ev eventstore.Event
	err := db.WithWriteTx(context.Background(), func(tx *sql.Tx) error {
		var err error
		ev, err = eventstore.AppendTx(context.Background(), tx, eventstore.AppendInput{
			StreamID: stream, Type: typ, OccurredAt: at, Payload: []byte(payload), Visibility: eventstore.VisibilityContent,
		})
		return err
	})
	if err != nil {
		t.Fatalf("append: %v", err)
	}
	return ev
}

func TestMigrationsReentrantAndReopen(t *testing.T) {
	dir := t.TempDir()
	db, err := store.Open(store.Config{Dir: dir, DBName: "events"})
	if err != nil {
		t.Fatal(err)
	}
	if err := store.Migrate(context.Background(), db, eventstore.Migrations()); err != nil {
		t.Fatal(err)
	}
	if err := store.Migrate(context.Background(), db, eventstore.Migrations()); err != nil {
		t.Fatalf("reentrant migrate: %v", err)
	}
	appendEvent(t, db, "s1", "x", 10, "p")
	if err := db.Close(); err != nil {
		t.Fatal(err)
	}
	db2, err := store.Open(store.Config{Dir: dir, DBName: "events"})
	if err != nil {
		t.Fatal(err)
	}
	defer db2.Close()
	if err := store.Migrate(context.Background(), db2, eventstore.Migrations()); err != nil {
		t.Fatal(err)
	}
	head, err := eventstore.GetStreamHead(context.Background(), db2.ReadDB(), "s1")
	if err != nil || head.LastSeq != 1 {
		t.Fatalf("head after reopen: %+v err=%v", head, err)
	}
}

func TestAppendConcurrentContinuousSeqAndOrdering(t *testing.T) {
	db := openDB(t)
	const producers = 20
	const per = 5
	var wg sync.WaitGroup
	ids := make(chan string, producers*per)
	for p := 0; p < producers; p++ {
		wg.Add(1)
		go func(p int) {
			defer wg.Done()
			for i := 0; i < per; i++ {
				// Deliberately out-of-order timestamps; ordering must follow seq.
				ev := appendEvent(t, db, "s1", "evt", int64(1000-p*10-i), fmt.Sprintf("p%d-%d", p, i))
				ids <- ev.EventID
			}
		}(p)
	}
	wg.Wait()
	close(ids)
	seen := map[string]bool{}
	for id := range ids {
		if seen[id] {
			t.Fatalf("duplicate event_id %q", id)
		}
		seen[id] = true
	}
	head, err := eventstore.GetStreamHead(context.Background(), db.ReadDB(), "s1")
	if err != nil {
		t.Fatal(err)
	}
	if head.LastSeq != producers*per {
		t.Fatalf("last_seq = %d, want %d", head.LastSeq, producers*per)
	}
	evs, err := eventstore.ListAfter(context.Background(), db.ReadDB(), "s1", 0, 0)
	if err != nil {
		t.Fatal(err)
	}
	if len(evs) != producers*per {
		t.Fatalf("events = %d", len(evs))
	}
	for i, ev := range evs {
		if ev.Seq != uint64(i+1) {
			t.Fatalf("seq gap at %d: %d", i, ev.Seq)
		}
		if len(ev.PayloadSHA256) != sha256.Size {
			t.Fatalf("payload sha missing")
		}
	}
}

func TestEventsImmutableAndAppendOnly(t *testing.T) {
	db := openDB(t)
	ev := appendEvent(t, db, "s1", "x", 1, "original")
	if _, err := db.WriteDB().Exec(`UPDATE events SET payload = 'hacked' WHERE event_id = ?`, ev.EventID); err == nil {
		t.Fatal("UPDATE on events must be rejected")
	}
	if _, err := db.WriteDB().Exec(`DELETE FROM events WHERE event_id = ?`, ev.EventID); err == nil {
		t.Fatal("DELETE on events must be rejected")
	}
	got, err := eventstore.GetEvent(context.Background(), db.ReadDB(), ev.EventID)
	if err != nil {
		t.Fatal(err)
	}
	if string(got.Payload) != "original" {
		t.Fatalf("event changed: %q", got.Payload)
	}
}

func TestSecretVisibilityRejectsInlinePayload(t *testing.T) {
	db := openDB(t)
	sentinel := "SECRET-SENTINEL-DO-NOT-STORE"
	err := db.WithWriteTx(context.Background(), func(tx *sql.Tx) error {
		_, err := eventstore.AppendTx(context.Background(), tx, eventstore.AppendInput{
			StreamID: "s1", Type: "message", OccurredAt: 1, Visibility: eventstore.VisibilitySecret,
			Payload: []byte(sentinel),
		})
		return err
	})
	de, ok := domain.AsError(err)
	if !ok || de.Code != domain.CodeSecretInlinePayload {
		t.Fatalf("expected secret_inline_payload, got %v", err)
	}
	head, _ := eventstore.GetStreamHead(context.Background(), db.ReadDB(), "s1")
	if head.LastSeq != 0 {
		t.Fatalf("rejected secret event advanced seq: %+v", head)
	}
	// Missing content ref/sha is also rejected.
	for _, in := range []eventstore.AppendInput{
		{StreamID: "s1", Type: "message", OccurredAt: 1, Visibility: eventstore.VisibilitySecret, ContentRef: "ref"},
		{StreamID: "s1", Type: "message", OccurredAt: 1, Visibility: eventstore.VisibilitySecret, PayloadSHA256: domain.SHA256([]byte("x"))},
	} {
		err := db.WithWriteTx(context.Background(), func(tx *sql.Tx) error {
			_, err := eventstore.AppendTx(context.Background(), tx, in)
			return err
		})
		if err == nil {
			t.Fatalf("expected secret rejection for %+v", in)
		}
	}
	// Opaque ref + digest is accepted with empty payload.
	sha := domain.SHA256([]byte(sentinel))
	var ev eventstore.Event
	err = db.WithWriteTx(context.Background(), func(tx *sql.Tx) error {
		var err error
		ev, err = eventstore.AppendTx(context.Background(), tx, eventstore.AppendInput{
			StreamID: "s1", Type: "message", OccurredAt: 1, Visibility: eventstore.VisibilitySecret,
			ContentRef: "blob://node/1", PayloadSHA256: sha,
		})
		return err
	})
	if err != nil {
		t.Fatalf("opaque secret event rejected: %v", err)
	}
	if len(ev.Payload) != 0 || ev.ContentRef != "blob://node/1" || eventstore.HasSecretPayload(ev) {
		t.Fatalf("secret event leaked payload: %+v", ev)
	}
	var count int
	if err := db.ReadDB().QueryRow(`SELECT COUNT(*) FROM events WHERE payload LIKE ?`, "%"+sentinel+"%").Scan(&count); err != nil {
		t.Fatal(err)
	}
	if count != 0 {
		t.Fatalf("sentinel stored in events: %d", count)
	}
}

func TestRollbackAtomicity(t *testing.T) {
	db := openDB(t)
	boom := domain.Err(domain.CodeConflict)
	err := db.WithWriteTx(context.Background(), func(tx *sql.Tx) error {
		if _, err := eventstore.AppendTx(context.Background(), tx, eventstore.AppendInput{
			StreamID: "s1", Type: "x", OccurredAt: 1, Payload: []byte("a"),
		}); err != nil {
			return err
		}
		return boom
	})
	if err != boom {
		t.Fatalf("expected rollback error, got %v", err)
	}
	head, _ := eventstore.GetStreamHead(context.Background(), db.ReadDB(), "s1")
	if head.LastSeq != 0 {
		t.Fatalf("rolled back append left head %+v", head)
	}
	evs, _ := eventstore.ListAfter(context.Background(), db.ReadDB(), "s1", 0, 0)
	if len(evs) != 0 {
		t.Fatalf("rolled back append left events: %d", len(evs))
	}
	pending, _ := eventstore.PendingOutbox(context.Background(), db.ReadDB(), 10)
	if len(pending) != 0 {
		t.Fatalf("rolled back append left outbox: %d", len(pending))
	}
}

func TestOutboxAtLeastOnceRetryAndDedupe(t *testing.T) {
	db := openDB(t)
	ev := appendEvent(t, db, "s1", "x", 100, "payload")
	pending, err := eventstore.PendingOutbox(context.Background(), db.ReadDB(), 10)
	if err != nil || len(pending) != 1 || pending[0].EventID != ev.EventID {
		t.Fatalf("outbox pending: %+v err=%v", pending, err)
	}
	// Handler failure keeps row pending and bumps attempts.
	var delivered []eventstore.Event
	calls := 0
	n, err := eventstore.DeliverOutbox(context.Background(), db, 10, 101, func(e eventstore.Event) error {
		calls++
		if calls == 1 {
			return domain.Err(domain.CodeConflict)
		}
		delivered = append(delivered, e)
		return nil
	})
	if err != nil || n != 0 {
		t.Fatalf("first delivery: n=%d err=%v", n, err)
	}
	stats, _ := eventstore.GetOutboxStats(context.Background(), db.ReadDB())
	if stats.Pending != 1 || stats.MaxAttempts != 1 {
		t.Fatalf("outbox stats after failure: %+v", stats)
	}
	// Retry delivers same event_id/seq, then ack.
	n, err = eventstore.DeliverOutbox(context.Background(), db, 10, 102, func(e eventstore.Event) error {
		delivered = append(delivered, e)
		return nil
	})
	if err != nil || n != 1 {
		t.Fatalf("second delivery: n=%d err=%v", n, err)
	}
	if len(delivered) != 1 || delivered[0].EventID != ev.EventID || delivered[0].Seq != ev.Seq {
		t.Fatalf("delivered event mismatch: %+v", delivered)
	}
	// Simulated crash after delivery but before ack: row is still pending on
	// another event, and redelivery carries the same event_id/seq.
	ev2 := appendEvent(t, db, "s1", "y", 103, "p2")
	seen := map[string]int{}
	applied := map[string]int{}
	consume := func(e eventstore.Event) error {
		seen[e.EventID]++
		if applied[e.EventID] == 0 {
			applied[e.EventID]++
		}
		return nil
	}
	// Simulate first consumer delivery without acking.
	first, _ := eventstore.GetEvent(context.Background(), db.ReadDB(), ev2.EventID)
	_ = consume(first)
	// Process rest normally (pending row for ev2 still exists).
	if _, err := eventstore.DeliverOutbox(context.Background(), db, 10, 104, consume); err != nil {
		t.Fatal(err)
	}
	if seen[ev2.EventID] != 2 {
		t.Fatalf("expected redelivery of same event id, seen=%v", seen)
	}
	if applied[ev2.EventID] != 1 {
		t.Fatalf("consumer dedupe by event_id failed: %v", applied)
	}
	stats, _ = eventstore.GetOutboxStats(context.Background(), db.ReadDB())
	if stats.Pending != 0 || stats.Delivered != 2 {
		t.Fatalf("final outbox stats: %+v", stats)
	}
}

func TestPruneBothThresholdsAndReopen(t *testing.T) {
	dir := t.TempDir()
	db, err := store.Open(store.Config{Dir: dir, DBName: "events"})
	if err != nil {
		t.Fatal(err)
	}
	if err := store.Migrate(context.Background(), db, eventstore.Migrations()); err != nil {
		t.Fatal(err)
	}
	now := int64(10 * time.Hour / time.Millisecond)
	old := now - (2 * time.Hour).Milliseconds()
	recent := now - (10 * time.Minute).Milliseconds()
	// Stream A: 8 events; seq1-3 old, seq4-8 recent. keepCount=5, keepDuration=1h:
	// count threshold allows pruning up to seq3, time threshold only seq1-3 => prune 1-3.
	for i := 1; i <= 8; i++ {
		at := old
		if i >= 4 {
			at = recent
		}
		appendEvent(t, db, "A", "x", at, fmt.Sprintf("%d", i))
	}
	// Stream B: 8 old events; keepCount=5 => count threshold allows 1-3, all old => prune 1-3.
	for i := 1; i <= 8; i++ {
		appendEvent(t, db, "B", "x", old, fmt.Sprintf("%d", i))
	}
	// Stream C: 8 events, only seq1 old, rest recent; contiguous prefix stops at seq1
	// even though count threshold allows 1-3.
	appendEvent(t, db, "C", "x", old, "1")
	for i := 2; i <= 8; i++ {
		appendEvent(t, db, "C", "x", recent, fmt.Sprintf("%d", i))
	}
	pruned, deleted, err := eventstore.Prune(context.Background(), db, "A", now, 5, time.Hour)
	if err != nil || pruned != 3 || deleted != 3 {
		t.Fatalf("prune A: pruned=%d deleted=%d err=%v", pruned, deleted, err)
	}
	head, _ := eventstore.GetStreamHead(context.Background(), db.ReadDB(), "A")
	if head.PrunedThroughSeq != 3 || head.LastSeq != 8 {
		t.Fatalf("head A: %+v", head)
	}
	evs, _ := eventstore.ListAfter(context.Background(), db.ReadDB(), "A", 0, 0)
	if len(evs) != 5 || evs[0].Seq != 4 {
		t.Fatalf("A remaining: %+v", evs)
	}
	pruned, deleted, err = eventstore.Prune(context.Background(), db, "B", now, 5, time.Hour)
	if err != nil || pruned != 3 || deleted != 3 {
		t.Fatalf("prune B: pruned=%d deleted=%d err=%v", pruned, deleted, err)
	}
	pruned, deleted, err = eventstore.Prune(context.Background(), db, "C", now, 5, time.Hour)
	if err != nil || pruned != 1 || deleted != 1 {
		t.Fatalf("prune C: pruned=%d deleted=%d err=%v", pruned, deleted, err)
	}
	// Both thresholds must be exceeded: with keepCount=100 nothing prunes.
	pruned, deleted, err = eventstore.Prune(context.Background(), db, "B", now, 100, time.Hour)
	if err != nil || deleted != 0 || pruned != 3 {
		t.Fatalf("prune B count-guarded: pruned=%d deleted=%d err=%v", pruned, deleted, err)
	}
	// After prune, direct DELETE is still rejected by the trigger.
	if _, err := db.WriteDB().Exec(`DELETE FROM events WHERE stream_id = 'A' AND seq = 4`); err == nil {
		t.Fatal("direct delete after prune must be rejected")
	}
	// pruned_through_seq persists across reopen.
	if err := db.Close(); err != nil {
		t.Fatal(err)
	}
	db2, err := store.Open(store.Config{Dir: dir, DBName: "events"})
	if err != nil {
		t.Fatal(err)
	}
	defer db2.Close()
	if err := store.Migrate(context.Background(), db2, eventstore.Migrations()); err != nil {
		t.Fatal(err)
	}
	head, err = eventstore.GetStreamHead(context.Background(), db2.ReadDB(), "A")
	if err != nil || head.PrunedThroughSeq != 3 || head.LastSeq != 8 {
		t.Fatalf("head after reopen: %+v err=%v", head, err)
	}
}

func TestHubSlowConsumerIsolation(t *testing.T) {
	hub := eventstore.NewHub(2)
	slow := hub.Subscribe("s1")
	fast := hub.Subscribe("s1")
	otherStream := hub.Subscribe("s2")
	fastGot := make(chan eventstore.Event, 20)
	fastDone := make(chan struct{})
	go func() {
		defer close(fastDone)
		for i := 0; i < 10; i++ {
			select {
			case ev := <-fast.Events():
				fastGot <- ev
			case <-time.After(time.Second):
				return
			}
		}
	}()
	done := make(chan struct{})
	go func() {
		defer close(done)
		for i := 1; i <= 10; i++ {
			hub.Publish(eventstore.Event{StreamID: "s1", Seq: uint64(i), EventID: fmt.Sprintf("e%d", i)})
			time.Sleep(time.Millisecond)
		}
	}()
	select {
	case <-done:
	case <-time.After(time.Second):
		t.Fatal("Publish blocked on slow consumer")
	}
	// Slow subscriber never read; it must be overflowed and removed.
	select {
	case <-slow.Overflowed():
	case <-time.After(time.Second):
		t.Fatal("slow subscriber was not overflowed")
	}
	<-fastDone
	if hub.SubscriberCount("s1") != 1 {
		t.Fatalf("subscriber count after overflow = %d, want 1", hub.SubscriberCount("s1"))
	}
	close(fastGot)
	seq := uint64(0)
	for ev := range fastGot {
		seq++
		if ev.Seq != seq {
			t.Fatalf("fast seq = %d, want %d", ev.Seq, seq)
		}
	}
	if seq != 10 {
		t.Fatalf("fast subscriber received %d events, want 10", seq)
	}
	// Other stream subscriber unaffected and still active.
	if hub.SubscriberCount("s2") != 1 {
		t.Fatalf("other stream subscriber removed")
	}
	hub.Publish(eventstore.Event{StreamID: "s2", Seq: 1, EventID: "o1"})
	select {
	case ev := <-otherStream.Events():
		if ev.EventID != "o1" {
			t.Fatalf("other stream event mismatch: %+v", ev)
		}
	case <-time.After(time.Second):
		t.Fatal("other stream subscriber did not receive event")
	}
	hub.Unsubscribe(fast)
	hub.Unsubscribe(otherStream)
	if hub.SubscriberCount("s1") != 0 || hub.SubscriberCount("s2") != 0 {
		t.Fatal("unsubscribe left subscribers")
	}
}
