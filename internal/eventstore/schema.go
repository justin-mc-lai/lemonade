package eventstore

import (
	"context"
	"database/sql"
	"strings"
	"time"

	"github.com/lemonade-app/lemonade/internal/domain"
	"github.com/lemonade-app/lemonade/internal/store"
)

const (
	DefaultRetentionCount    = 10000
	DefaultRetentionDuration = 7 * 24 * time.Hour

	VisibilityMetadata = "metadata"
	VisibilityContent  = "content"
	VisibilitySecret   = "secret"

	OutboxPending   = "pending"
	OutboxDelivered = "delivered"
)

// SchemaSQL creates the append-only event log, stream heads, pruning control
// and outbox tables. It is embedded in the runtime node migration so event
// writes share the runtime's single write transaction.
const SchemaSQL = `
CREATE TABLE stream_heads (
  stream_id TEXT PRIMARY KEY,
  last_seq INTEGER NOT NULL DEFAULT 0,
  pruned_through_seq INTEGER NOT NULL DEFAULT 0
);

CREATE TABLE events (
  stream_id TEXT NOT NULL,
  seq INTEGER NOT NULL,
  event_id TEXT NOT NULL UNIQUE,
  schema_version INTEGER NOT NULL DEFAULT 1,
  type TEXT NOT NULL,
  occurred_at INTEGER NOT NULL,
  actor_kind TEXT NOT NULL DEFAULT '',
  actor_id TEXT NOT NULL DEFAULT '',
  causation_id TEXT NOT NULL DEFAULT '',
  adapter_name TEXT NOT NULL DEFAULT '',
  adapter_version TEXT NOT NULL DEFAULT '',
  native_session_id TEXT NOT NULL DEFAULT '',
  native_cursor TEXT NOT NULL DEFAULT '',
  visibility TEXT NOT NULL DEFAULT 'content',
  payload BLOB NOT NULL DEFAULT x'',
  payload_sha256 BLOB NOT NULL,
  content_ref TEXT NOT NULL DEFAULT '',
  PRIMARY KEY (stream_id, seq),
  CHECK (visibility IN ('metadata', 'content', 'secret')),
  CHECK (visibility != 'secret' OR (length(payload) = 0 AND content_ref <> '' AND length(payload_sha256) = 32))
);

CREATE TABLE event_store_control (
  id INTEGER PRIMARY KEY CHECK (id = 1),
  prune_bypass INTEGER NOT NULL DEFAULT 0
);
INSERT INTO event_store_control(id, prune_bypass) VALUES (1, 0);

CREATE TRIGGER events_no_update BEFORE UPDATE ON events
BEGIN
  SELECT RAISE(ABORT, 'events are append-only');
END;

CREATE TRIGGER events_no_delete BEFORE DELETE ON events
WHEN (SELECT prune_bypass FROM event_store_control WHERE id = 1) = 0
BEGIN
  SELECT RAISE(ABORT, 'events are append-only');
END;

CREATE TABLE runtime_outbox (
  event_id TEXT PRIMARY KEY,
  topic TEXT NOT NULL,
  status TEXT NOT NULL DEFAULT 'pending',
  attempts INTEGER NOT NULL DEFAULT 0,
  last_error TEXT NOT NULL DEFAULT '',
  created_at INTEGER NOT NULL,
  updated_at INTEGER NOT NULL
);
CREATE INDEX runtime_outbox_status_idx ON runtime_outbox(status, created_at);
`

func Migrations() []store.Migration {
	return []store.Migration{{Version: 1, Name: "eventstore", SQL: SchemaSQL}}
}

// Event is a persisted, immutable stream event.
type Event struct {
	SchemaVersion   uint32
	EventID         string
	StreamID        string
	Seq             uint64
	Type            string
	OccurredAt      int64
	ActorKind       string
	ActorID         string
	CausationID     string
	AdapterName     string
	AdapterVersion  string
	NativeSessionID string
	NativeCursor    string
	Visibility      string
	Payload         []byte
	PayloadSHA256   []byte
	ContentRef      string
}

type AppendInput struct {
	StreamID        string
	Type            string
	OccurredAt      int64
	ActorKind       string
	ActorID         string
	CausationID     string
	AdapterName     string
	AdapterVersion  string
	NativeSessionID string
	NativeCursor    string
	Visibility      string
	Payload         []byte
	PayloadSHA256   []byte
	ContentRef      string
}

type Querier interface {
	QueryContext(ctx context.Context, query string, args ...any) (*sql.Rows, error)
	QueryRowContext(ctx context.Context, query string, args ...any) *sql.Row
}

type StreamHead struct {
	StreamID         string
	LastSeq          uint64
	PrunedThroughSeq uint64
}

// Appender appends events inside one write transaction and records every
// appended event so callers can publish them after commit.
type Appender struct {
	tx     *sql.Tx
	events []Event
}

func NewAppender(tx *sql.Tx) *Appender { return &Appender{tx: tx} }

func (a *Appender) Events() []Event {
	out := make([]Event, len(a.events))
	copy(out, a.events)
	return out
}

func (a *Appender) Append(ctx context.Context, in AppendInput) (Event, error) {
	ev, err := appendTx(ctx, a.tx, in)
	if err != nil {
		return Event{}, err
	}
	a.events = append(a.events, ev)
	return ev, nil
}

// AppendTx is a convenience wrapper for callers that append a single event.
func AppendTx(ctx context.Context, tx *sql.Tx, in AppendInput) (Event, error) {
	return appendTx(ctx, tx, in)
}

func normalizeVisibility(v string) (string, error) {
	if v == "" {
		return VisibilityContent, nil
	}
	switch v {
	case VisibilityMetadata, VisibilityContent, VisibilitySecret:
		return v, nil
	default:
		return "", domain.Err(domain.CodeInvalidPayload)
	}
}

func appendTx(ctx context.Context, tx *sql.Tx, in AppendInput) (Event, error) {
	if in.StreamID == "" || in.Type == "" {
		return Event{}, domain.Err(domain.CodeInvalidPayload)
	}
	if len(in.StreamID) > 512 || len(in.Type) > 128 {
		return Event{}, domain.Err(domain.CodeInvalidPayload)
	}
	vis, err := normalizeVisibility(in.Visibility)
	if err != nil {
		return Event{}, err
	}
	if len(in.Payload) > domain.MaxEncodedSize {
		return Event{}, domain.Err(domain.CodeInvalidPayload)
	}
	var payload, payloadHash []byte
	if vis == VisibilitySecret {
		if len(in.Payload) > 0 || in.ContentRef == "" || len(in.PayloadSHA256) != 32 {
			return Event{}, domain.Err(domain.CodeSecretInlinePayload)
		}
		payload = []byte{}
		payloadHash = append([]byte(nil), in.PayloadSHA256...)
	} else {
		if len(in.PayloadSHA256) > 0 {
			if len(in.PayloadSHA256) != 32 || !bytesEqual(in.PayloadSHA256, domain.SHA256(in.Payload)) {
				return Event{}, domain.Err(domain.CodeInvalidPayload)
			}
		}
		payload = append([]byte(nil), in.Payload...)
		if payload == nil {
			payload = []byte{}
		}
		payloadHash = domain.SHA256(payload)
	}

	if _, err := tx.ExecContext(ctx, `INSERT OR IGNORE INTO stream_heads(stream_id, last_seq, pruned_through_seq) VALUES(?, 0, 0)`, in.StreamID); err != nil {
		return Event{}, domain.Err(domain.CodeInternal)
	}
	var lastSeq uint64
	if err := tx.QueryRowContext(ctx, `SELECT last_seq FROM stream_heads WHERE stream_id = ?`, in.StreamID).Scan(&lastSeq); err != nil {
		return Event{}, domain.Err(domain.CodeInternal)
	}
	seq := lastSeq + 1
	eventID := domain.NewID("evt")
	if _, err := tx.ExecContext(ctx, `UPDATE stream_heads SET last_seq = ? WHERE stream_id = ?`, seq, in.StreamID); err != nil {
		return Event{}, domain.Err(domain.CodeInternal)
	}
	if _, err := tx.ExecContext(ctx, `INSERT INTO events(
		stream_id, seq, event_id, schema_version, type, occurred_at,
		actor_kind, actor_id, causation_id, adapter_name, adapter_version,
		native_session_id, native_cursor, visibility, payload, payload_sha256, content_ref
	) VALUES(?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?)`,
		in.StreamID, seq, eventID, 1, in.Type, in.OccurredAt,
		in.ActorKind, in.ActorID, in.CausationID, in.AdapterName, in.AdapterVersion,
		in.NativeSessionID, in.NativeCursor, vis, payload, payloadHash, in.ContentRef,
	); err != nil {
		return Event{}, domain.Err(domain.CodeInternal)
	}
	topic := "stream:" + in.StreamID
	if _, err := tx.ExecContext(ctx, `INSERT INTO runtime_outbox(event_id, topic, status, attempts, created_at, updated_at) VALUES(?,?,?,?,?,?)`,
		eventID, topic, OutboxPending, 0, in.OccurredAt, in.OccurredAt); err != nil {
		return Event{}, domain.Err(domain.CodeInternal)
	}
	return Event{
		SchemaVersion:   1,
		EventID:         eventID,
		StreamID:        in.StreamID,
		Seq:             seq,
		Type:            in.Type,
		OccurredAt:      in.OccurredAt,
		ActorKind:       in.ActorKind,
		ActorID:         in.ActorID,
		CausationID:     in.CausationID,
		AdapterName:     in.AdapterName,
		AdapterVersion:  in.AdapterVersion,
		NativeSessionID: in.NativeSessionID,
		NativeCursor:    in.NativeCursor,
		Visibility:      vis,
		Payload:         payload,
		PayloadSHA256:   payloadHash,
		ContentRef:      in.ContentRef,
	}, nil
}

func bytesEqual(a, b []byte) bool {
	if len(a) != len(b) {
		return false
	}
	for i := range a {
		if a[i] != b[i] {
			return false
		}
	}
	return true
}

const eventColumns = `schema_version, event_id, stream_id, seq, type, occurred_at,
	actor_kind, actor_id, causation_id, adapter_name, adapter_version,
	native_session_id, native_cursor, visibility, payload, payload_sha256, content_ref`

type rowScanner interface {
	Scan(dest ...any) error
}

func scanEvent(s rowScanner) (Event, error) {
	var ev Event
	var schemaVersion uint32
	err := s.Scan(&schemaVersion, &ev.EventID, &ev.StreamID, &ev.Seq, &ev.Type, &ev.OccurredAt,
		&ev.ActorKind, &ev.ActorID, &ev.CausationID, &ev.AdapterName, &ev.AdapterVersion,
		&ev.NativeSessionID, &ev.NativeCursor, &ev.Visibility, &ev.Payload, &ev.PayloadSHA256, &ev.ContentRef)
	if err != nil {
		return Event{}, err
	}
	ev.SchemaVersion = schemaVersion
	if ev.Payload == nil {
		ev.Payload = []byte{}
	}
	return ev, nil
}

func GetStreamHead(ctx context.Context, q Querier, streamID string) (StreamHead, error) {
	head := StreamHead{StreamID: streamID}
	err := q.QueryRowContext(ctx, `SELECT last_seq, pruned_through_seq FROM stream_heads WHERE stream_id = ?`, streamID).
		Scan(&head.LastSeq, &head.PrunedThroughSeq)
	if err == sql.ErrNoRows {
		return head, nil
	}
	if err != nil {
		return StreamHead{}, domain.Err(domain.CodeInternal)
	}
	return head, nil
}

// ListAfter returns persisted events for streamID with seq > afterSeq in
// ascending seq order. A limit <= 0 returns all remaining events.
func ListAfter(ctx context.Context, q Querier, streamID string, afterSeq uint64, limit int) ([]Event, error) {
	query := `SELECT ` + eventColumns + ` FROM events WHERE stream_id = ? AND seq > ? ORDER BY seq`
	args := []any{streamID, afterSeq}
	if limit > 0 {
		query += ` LIMIT ?`
		args = append(args, limit)
	}
	rows, err := q.QueryContext(ctx, query, args...)
	if err != nil {
		return nil, domain.Err(domain.CodeInternal)
	}
	defer rows.Close()
	var out []Event
	for rows.Next() {
		ev, err := scanEvent(rows)
		if err != nil {
			return nil, domain.Err(domain.CodeInternal)
		}
		out = append(out, ev)
	}
	if err := rows.Err(); err != nil {
		return nil, domain.Err(domain.CodeInternal)
	}
	return out, nil
}

func GetEvent(ctx context.Context, q Querier, eventID string) (Event, error) {
	ev, err := scanEvent(q.QueryRowContext(ctx, `SELECT `+eventColumns+` FROM events WHERE event_id = ?`, eventID))
	if err == sql.ErrNoRows {
		return Event{}, domain.Err(domain.CodeNotFound)
	}
	if err != nil {
		return Event{}, domain.Err(domain.CodeInternal)
	}
	return ev, nil
}

// ListStreamIDs returns all stream ids known to stream_heads.
func ListStreamIDs(ctx context.Context, q Querier) ([]string, error) {
	rows, err := q.QueryContext(ctx, `SELECT stream_id FROM stream_heads ORDER BY stream_id`)
	if err != nil {
		return nil, domain.Err(domain.CodeInternal)
	}
	defer rows.Close()
	var ids []string
	for rows.Next() {
		var id string
		if err := rows.Scan(&id); err != nil {
			return nil, domain.Err(domain.CodeInternal)
		}
		ids = append(ids, id)
	}
	if err := rows.Err(); err != nil {
		return nil, domain.Err(domain.CodeInternal)
	}
	return ids, nil
}

// PruneTx deletes the contiguous oldest prefix of events that has crossed both
// retention thresholds and advances pruned_through_seq in the same transaction.
func PruneTx(ctx context.Context, tx *sql.Tx, streamID string, nowMillis int64, keepCount int, keepDuration time.Duration) (uint64, int, error) {
	head, err := GetStreamHead(ctx, tx, streamID)
	if err != nil {
		return 0, 0, err
	}
	if head.LastSeq == 0 {
		return head.PrunedThroughSeq, 0, nil
	}
	if keepCount < 0 {
		keepCount = 0
	}
	if keepDuration < 0 {
		keepDuration = 0
	}
	var maxPrunable uint64
	if head.LastSeq > uint64(keepCount) {
		maxPrunable = head.LastSeq - uint64(keepCount)
	}
	if maxPrunable <= head.PrunedThroughSeq {
		return head.PrunedThroughSeq, 0, nil
	}
	cutoff := nowMillis - keepDuration.Milliseconds()
	rows, err := tx.QueryContext(ctx, `SELECT seq, occurred_at FROM events WHERE stream_id = ? AND seq > ? AND seq <= ? ORDER BY seq`,
		streamID, head.PrunedThroughSeq, maxPrunable)
	if err != nil {
		return 0, 0, domain.Err(domain.CodeInternal)
	}
	var lastGood uint64
	type candidate struct {
		seq uint64
		at  int64
	}
	var candidates []candidate
	for rows.Next() {
		var c candidate
		if err := rows.Scan(&c.seq, &c.at); err != nil {
			_ = rows.Close()
			return 0, 0, domain.Err(domain.CodeInternal)
		}
		candidates = append(candidates, c)
	}
	if err := rows.Err(); err != nil {
		_ = rows.Close()
		return 0, 0, domain.Err(domain.CodeInternal)
	}
	_ = rows.Close()
	expected := head.PrunedThroughSeq + 1
	for _, c := range candidates {
		if c.seq != expected {
			break
		}
		if c.at >= cutoff {
			break
		}
		lastGood = c.seq
		expected++
	}
	if lastGood <= head.PrunedThroughSeq {
		return head.PrunedThroughSeq, 0, nil
	}
	if _, err := tx.ExecContext(ctx, `UPDATE event_store_control SET prune_bypass = 1 WHERE id = 1`); err != nil {
		return 0, 0, domain.Err(domain.CodeInternal)
	}
	res, err := tx.ExecContext(ctx, `DELETE FROM events WHERE stream_id = ? AND seq > ? AND seq <= ?`, streamID, head.PrunedThroughSeq, lastGood)
	if err != nil {
		return 0, 0, domain.Err(domain.CodeInternal)
	}
	deleted, _ := res.RowsAffected()
	if _, err := tx.ExecContext(ctx, `UPDATE event_store_control SET prune_bypass = 0 WHERE id = 1`); err != nil {
		return 0, 0, domain.Err(domain.CodeInternal)
	}
	if _, err := tx.ExecContext(ctx, `UPDATE stream_heads SET pruned_through_seq = ? WHERE stream_id = ?`, lastGood, streamID); err != nil {
		return 0, 0, domain.Err(domain.CodeInternal)
	}
	return lastGood, int(deleted), nil
}

// Prune prunes one stream in its own write transaction.
func Prune(ctx context.Context, db *store.DB, streamID string, nowMillis int64, keepCount int, keepDuration time.Duration) (uint64, int, error) {
	var pruned uint64
	var deleted int
	err := db.WithWriteTx(ctx, func(tx *sql.Tx) error {
		var err error
		pruned, deleted, err = PruneTx(ctx, tx, streamID, nowMillis, keepCount, keepDuration)
		return err
	})
	return pruned, deleted, err
}

// PruneAll prunes every known stream in one write transaction and returns the
// new pruned_through_seq for streams that changed.
func PruneAll(ctx context.Context, db *store.DB, nowMillis int64, keepCount int, keepDuration time.Duration) (map[string]uint64, error) {
	out := map[string]uint64{}
	err := db.WithWriteTx(ctx, func(tx *sql.Tx) error {
		ids, err := ListStreamIDs(ctx, tx)
		if err != nil {
			return err
		}
		for _, id := range ids {
			pruned, deleted, err := PruneTx(ctx, tx, id, nowMillis, keepCount, keepDuration)
			if err != nil {
				return err
			}
			if deleted > 0 {
				out[id] = pruned
			}
		}
		return nil
	})
	if err != nil {
		return nil, err
	}
	return out, nil
}

// Outbox helpers.

type OutboxEntry struct {
	EventID   string
	Topic     string
	Status    string
	Attempts  int
	LastError string
	CreatedAt int64
	UpdatedAt int64
}

func PendingOutbox(ctx context.Context, q Querier, limit int) ([]OutboxEntry, error) {
	if limit <= 0 {
		limit = 100
	}
	rows, err := q.QueryContext(ctx, `SELECT event_id, topic, status, attempts, last_error, created_at, updated_at
		FROM runtime_outbox WHERE status = ? ORDER BY created_at, rowid LIMIT ?`, OutboxPending, limit)
	if err != nil {
		return nil, domain.Err(domain.CodeInternal)
	}
	defer rows.Close()
	var out []OutboxEntry
	for rows.Next() {
		var e OutboxEntry
		if err := rows.Scan(&e.EventID, &e.Topic, &e.Status, &e.Attempts, &e.LastError, &e.CreatedAt, &e.UpdatedAt); err != nil {
			return nil, domain.Err(domain.CodeInternal)
		}
		out = append(out, e)
	}
	if err := rows.Err(); err != nil {
		return nil, domain.Err(domain.CodeInternal)
	}
	return out, nil
}

func MarkOutboxDelivered(ctx context.Context, db *store.DB, eventID string, nowMillis int64) error {
	return db.WithWriteTx(ctx, func(tx *sql.Tx) error {
		_, err := tx.ExecContext(ctx, `UPDATE runtime_outbox SET status = ?, updated_at = ? WHERE event_id = ?`, OutboxDelivered, nowMillis, eventID)
		if err != nil {
			return domain.Err(domain.CodeInternal)
		}
		return nil
	})
}

func MarkOutboxFailed(ctx context.Context, db *store.DB, eventID string, nowMillis int64, reason string) error {
	if reason == "" {
		reason = "delivery_failed"
	}
	if len(reason) > 128 {
		reason = reason[:128]
	}
	return db.WithWriteTx(ctx, func(tx *sql.Tx) error {
		_, err := tx.ExecContext(ctx, `UPDATE runtime_outbox SET attempts = attempts + 1, last_error = ?, updated_at = ? WHERE event_id = ?`, reason, nowMillis, eventID)
		if err != nil {
			return domain.Err(domain.CodeInternal)
		}
		return nil
	})
}

// DeliverOutbox attempts at-least-once delivery of pending outbox rows. The
// row stays pending until the handler succeeds, so a crash before ack causes
// the same event (same event_id/seq) to be delivered again.
func DeliverOutbox(ctx context.Context, db *store.DB, limit int, nowMillis int64, handler func(Event) error) (int, error) {
	entries, err := PendingOutbox(ctx, db.ReadDB(), limit)
	if err != nil {
		return 0, err
	}
	delivered := 0
	for _, e := range entries {
		ev, err := GetEvent(ctx, db.ReadDB(), e.EventID)
		if err != nil {
			if de, ok := domain.AsError(err); ok && de.Code == domain.CodeNotFound {
				// The event was pruned; acknowledge the orphan row so it does
				// not spin forever.
				if err := MarkOutboxDelivered(ctx, db, e.EventID, nowMillis); err != nil {
					return delivered, err
				}
				continue
			}
			return delivered, err
		}
		if err := handler(ev); err != nil {
			reason := "delivery_failed"
			if de, ok := domain.AsError(err); ok && de.Code != "" {
				reason = de.Code
			}
			if err := MarkOutboxFailed(ctx, db, e.EventID, nowMillis, reason); err != nil {
				return delivered, err
			}
			continue
		}
		if err := MarkOutboxDelivered(ctx, db, e.EventID, nowMillis); err != nil {
			return delivered, err
		}
		delivered++
	}
	return delivered, nil
}

// OutboxStats is a small test/diagnostic helper.
type OutboxStats struct {
	Pending     int
	Delivered   int
	MaxAttempts int
}

func GetOutboxStats(ctx context.Context, q Querier) (OutboxStats, error) {
	var s OutboxStats
	rows, err := q.QueryContext(ctx, `SELECT status, attempts FROM runtime_outbox`)
	if err != nil {
		return s, domain.Err(domain.CodeInternal)
	}
	defer rows.Close()
	for rows.Next() {
		var status string
		var attempts int
		if err := rows.Scan(&status, &attempts); err != nil {
			return s, domain.Err(domain.CodeInternal)
		}
		if status == OutboxPending {
			s.Pending++
		} else if status == OutboxDelivered {
			s.Delivered++
		}
		if attempts > s.MaxAttempts {
			s.MaxAttempts = attempts
		}
	}
	if err := rows.Err(); err != nil {
		return s, domain.Err(domain.CodeInternal)
	}
	return s, nil
}

// HasSecretPayload reports whether a secret event carries inline bytes. It is
// used by tests and adapters to assert the storage rule.
func HasSecretPayload(ev Event) bool {
	return ev.Visibility == VisibilitySecret && len(ev.Payload) > 0
}

// String makes StreamHead readable in diagnostics without leaking payloads.
func (h StreamHead) String() string {
	var b strings.Builder
	b.WriteString(h.StreamID)
	b.WriteString(":last=")
	b.WriteString(uintToString(h.LastSeq))
	b.WriteString(":pruned=")
	b.WriteString(uintToString(h.PrunedThroughSeq))
	return b.String()
}

func uintToString(v uint64) string {
	if v == 0 {
		return "0"
	}
	var buf [20]byte
	i := len(buf)
	for v > 0 {
		i--
		buf[i] = byte('0' + v%10)
		v /= 10
	}
	return string(buf[i:])
}
