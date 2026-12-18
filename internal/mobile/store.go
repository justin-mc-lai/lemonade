package mobile

import (
	"context"
	"crypto/aes"
	"crypto/cipher"
	"crypto/rand"
	"database/sql"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"time"

	"github.com/lemonade-app/lemonade/internal/domain"
	"github.com/lemonade-app/lemonade/internal/store"
)

type mobileDB struct {
	db      *store.DB
	pushKey []byte
}

const mobileMigrationSQL = `
CREATE TABLE meta (
	key TEXT PRIMARY KEY,
	value BLOB NOT NULL,
	updated_at INTEGER NOT NULL
);
CREATE TABLE mobile_commands (
	command_id TEXT PRIMARY KEY,
	kind TEXT NOT NULL,
	approval_id TEXT NOT NULL DEFAULT '',
	node_id TEXT NOT NULL,
	session_id TEXT NOT NULL,
	incarnation_id TEXT NOT NULL DEFAULT '',
	epoch INTEGER NOT NULL DEFAULT 0,
	target_epoch INTEGER NOT NULL DEFAULT 0,
	decision TEXT NOT NULL DEFAULT '',
	target_state TEXT NOT NULL DEFAULT '',
	state TEXT NOT NULL,
	authoritative_source TEXT NOT NULL DEFAULT '',
	reason_code TEXT NOT NULL DEFAULT '',
	submitted_at INTEGER NOT NULL,
	confirmed_at INTEGER NOT NULL DEFAULT 0,
	updated_at INTEGER NOT NULL,
	envelope_json BLOB NOT NULL
);
CREATE INDEX idx_mobile_commands_approval ON mobile_commands(approval_id);
CREATE INDEX idx_mobile_commands_session ON mobile_commands(session_id);
CREATE TABLE push_events (
	event_id TEXT PRIMARY KEY,
	event_type TEXT NOT NULL,
	nonce BLOB NOT NULL,
	ciphertext BLOB NOT NULL,
	received_at INTEGER NOT NULL,
	delivery_count INTEGER NOT NULL DEFAULT 1
);
CREATE TABLE mobile_audit (
	id INTEGER PRIMARY KEY AUTOINCREMENT,
	at INTEGER NOT NULL,
	actor TEXT NOT NULL,
	action TEXT NOT NULL,
	target_kind TEXT NOT NULL DEFAULT '',
	target_id TEXT NOT NULL DEFAULT '',
	basis TEXT NOT NULL DEFAULT '',
	result TEXT NOT NULL,
	reason_code TEXT NOT NULL DEFAULT '',
	correlation_id TEXT NOT NULL DEFAULT ''
);
CREATE TRIGGER mobile_audit_no_update BEFORE UPDATE ON mobile_audit
BEGIN SELECT RAISE(ABORT, 'append_only'); END;
CREATE TRIGGER mobile_audit_no_delete BEFORE DELETE ON mobile_audit
BEGIN SELECT RAISE(ABORT, 'append_only'); END;
`

func openMobileDB(ctx context.Context, dataDir string) (*mobileDB, error) {
	if dataDir == "" {
		return nil, domain.Err(domain.CodeInvalidPayload)
	}
	db, err := store.Open(store.Config{Dir: dataDir, DBName: "mobile"})
	if err != nil {
		return nil, err
	}
	if err := store.Migrate(ctx, db, []store.Migration{{Version: 1, Name: "mobile_companion", SQL: mobileMigrationSQL}}); err != nil {
		_ = db.Close()
		return nil, err
	}
	key, err := loadOrCreatePushKey(dataDir)
	if err != nil {
		_ = db.Close()
		return nil, err
	}
	return &mobileDB{db: db, pushKey: key}, nil
}

func loadOrCreatePushKey(dataDir string) ([]byte, error) {
	path := filepath.Join(dataDir, "push.key")
	if data, err := os.ReadFile(path); err == nil {
		if len(data) != 32 {
			return nil, domain.Err(domain.CodeInvalidKey)
		}
		_ = os.Chmod(path, 0o600)
		return data, nil
	} else if !errors.Is(err, os.ErrNotExist) {
		return nil, domain.Err(domain.CodeInternal)
	}
	key := make([]byte, 32)
	if _, err := rand.Read(key); err != nil {
		return nil, domain.Err(domain.CodeInternal)
	}
	f, err := os.OpenFile(path, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0o600)
	if err != nil {
		if errors.Is(err, os.ErrExist) {
			data, rerr := os.ReadFile(path)
			if rerr != nil || len(data) != 32 {
				return nil, domain.Err(domain.CodeInvalidKey)
			}
			return data, nil
		}
		return nil, domain.Err(domain.CodeInternal)
	}
	if _, err := f.Write(key); err != nil {
		_ = f.Close()
		_ = os.Remove(path)
		return nil, domain.Err(domain.CodeInternal)
	}
	if err := f.Close(); err != nil {
		_ = os.Remove(path)
		return nil, domain.Err(domain.CodeInternal)
	}
	return key, nil
}

func (m *mobileDB) Close() error {
	if m == nil || m.db == nil {
		return nil
	}
	return m.db.Close()
}

func (m *mobileDB) getMeta(ctx context.Context, key string) ([]byte, bool, error) {
	var value []byte
	err := m.db.WithReadTx(ctx, func(tx *sql.Tx) error {
		err := tx.QueryRowContext(ctx, `SELECT value FROM meta WHERE key = ?`, key).Scan(&value)
		if err == sql.ErrNoRows {
			return nil
		}
		return err
	})
	if err != nil {
		return nil, false, domain.Err(domain.CodeInternal)
	}
	if value == nil {
		return nil, false, nil
	}
	return append([]byte(nil), value...), true, nil
}

func (m *mobileDB) setMeta(ctx context.Context, key string, value []byte) error {
	return m.db.WithWriteTx(ctx, func(tx *sql.Tx) error {
		return setMetaTx(ctx, tx, key, value)
	})
}

func setMetaTx(ctx context.Context, tx *sql.Tx, key string, value []byte) error {
	_, err := tx.ExecContext(ctx, `INSERT INTO meta(key, value, updated_at) VALUES(?,?,?)
		ON CONFLICT(key) DO UPDATE SET value=excluded.value, updated_at=excluded.updated_at`,
		key, value, time.Now().UnixMilli())
	if err != nil {
		return domain.Err(domain.CodeInternal)
	}
	return nil
}

func getMetaTx(ctx context.Context, tx *sql.Tx, key string) ([]byte, bool, error) {
	var value []byte
	err := tx.QueryRowContext(ctx, `SELECT value FROM meta WHERE key = ?`, key).Scan(&value)
	if err == sql.ErrNoRows {
		return nil, false, nil
	}
	if err != nil {
		return nil, false, domain.Err(domain.CodeInternal)
	}
	return value, true, nil
}

func (m *mobileDB) getJSON(ctx context.Context, key string, dst any) (bool, error) {
	data, ok, err := m.getMeta(ctx, key)
	if err != nil || !ok {
		return ok, err
	}
	if err := json.Unmarshal(data, dst); err != nil {
		return false, domain.Err(domain.CodeInternal)
	}
	return true, nil
}

func (m *mobileDB) setJSON(ctx context.Context, key string, v any) error {
	data, err := json.Marshal(v)
	if err != nil {
		return domain.Err(domain.CodeInternal)
	}
	return m.setMeta(ctx, key, data)
}

const (
	metaPendingClaimsKey = "pending_claims"
	pendingClaimsAAD     = "lemonade.mobile.pending.v1"
)

func (m *mobileDB) sealPendingClaims(plain []byte) ([]byte, error) {
	block, err := aes.NewCipher(m.pushKey)
	if err != nil {
		return nil, domain.Err(domain.CodeInternal)
	}
	gcm, err := cipher.NewGCM(block)
	if err != nil {
		return nil, domain.Err(domain.CodeInternal)
	}
	nonce := make([]byte, gcm.NonceSize())
	if _, err := rand.Read(nonce); err != nil {
		return nil, domain.Err(domain.CodeInternal)
	}
	out := make([]byte, 0, len(nonce)+len(plain)+gcm.Overhead())
	out = append(out, nonce...)
	out = gcm.Seal(out, nonce, plain, []byte(pendingClaimsAAD))
	return out, nil
}

func (m *mobileDB) openPendingClaims(blob []byte) ([]byte, error) {
	block, err := aes.NewCipher(m.pushKey)
	if err != nil {
		return nil, domain.Err(domain.CodeInternal)
	}
	gcm, err := cipher.NewGCM(block)
	if err != nil {
		return nil, domain.Err(domain.CodeInternal)
	}
	if len(blob) < gcm.NonceSize()+gcm.Overhead() {
		return nil, domain.Err(domain.CodeInvalidPayload)
	}
	nonce := blob[:gcm.NonceSize()]
	plain, err := gcm.Open(nil, nonce, blob[gcm.NonceSize():], []byte(pendingClaimsAAD))
	if err != nil {
		return nil, domain.Err(domain.CodeInvalidPayload)
	}
	return plain, nil
}

func (m *mobileDB) savePendingClaims(ctx context.Context, claims map[string]pendingClaim) error {
	if len(claims) == 0 {
		return m.db.WithWriteTx(ctx, func(tx *sql.Tx) error {
			if _, err := tx.ExecContext(ctx, `DELETE FROM meta WHERE key = ?`, metaPendingClaimsKey); err != nil {
				return domain.Err(domain.CodeInternal)
			}
			return nil
		})
	}
	plain, err := json.Marshal(claims)
	if err != nil {
		return domain.Err(domain.CodeInternal)
	}
	sealed, err := m.sealPendingClaims(plain)
	if err != nil {
		return err
	}
	return m.setMeta(ctx, metaPendingClaimsKey, sealed)
}

func (m *mobileDB) loadPendingClaims(ctx context.Context) (map[string]pendingClaim, error) {
	blob, ok, err := m.getMeta(ctx, metaPendingClaimsKey)
	if err != nil {
		return nil, err
	}
	if !ok || len(blob) == 0 {
		return map[string]pendingClaim{}, nil
	}
	plain, err := m.openPendingClaims(blob)
	if err != nil {
		return nil, err
	}
	claims := map[string]pendingClaim{}
	if err := json.Unmarshal(plain, &claims); err != nil {
		return nil, domain.Err(domain.CodeInternal)
	}
	return claims, nil
}

type commandRecord struct {
	CommandID           string
	Kind                string
	ApprovalID          string
	NodeID              string
	SessionID           string
	IncarnationID       string
	Epoch               uint64
	TargetEpoch         uint64
	Decision            string
	TargetState         string
	State               string
	AuthoritativeSource string
	ReasonCode          string
	SubmittedAt         int64
	ConfirmedAt         int64
	UpdatedAt           int64
	Envelope            domain.CommandEnvelope
}

func (m *mobileDB) saveCommand(ctx context.Context, rec commandRecord) error {
	return m.db.WithWriteTx(ctx, func(tx *sql.Tx) error {
		return saveCommandTx(ctx, tx, rec)
	})
}

func saveCommandTx(ctx context.Context, tx *sql.Tx, rec commandRecord) error {
	env, err := json.Marshal(rec.Envelope)
	if err != nil {
		return domain.Err(domain.CodeInternal)
	}
	_, err = tx.ExecContext(ctx, `INSERT INTO mobile_commands(
		command_id, kind, approval_id, node_id, session_id, incarnation_id, epoch, target_epoch,
		decision, target_state, state, authoritative_source, reason_code, submitted_at, confirmed_at, updated_at, envelope_json
	) VALUES(?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?)
	ON CONFLICT(command_id) DO UPDATE SET
		state=excluded.state, authoritative_source=excluded.authoritative_source, reason_code=excluded.reason_code,
		confirmed_at=excluded.confirmed_at, updated_at=excluded.updated_at`,
		rec.CommandID, rec.Kind, rec.ApprovalID, rec.NodeID, rec.SessionID, rec.IncarnationID,
		rec.Epoch, rec.TargetEpoch, rec.Decision, rec.TargetState, rec.State,
		rec.AuthoritativeSource, rec.ReasonCode, rec.SubmittedAt, rec.ConfirmedAt, rec.UpdatedAt, env)
	if err != nil {
		return domain.Err(domain.CodeInternal)
	}
	return nil
}

func scanCommand(scanner interface{ Scan(...any) error }) (*commandRecord, error) {
	var rec commandRecord
	var env []byte
	if err := scanner.Scan(&rec.CommandID, &rec.Kind, &rec.ApprovalID, &rec.NodeID, &rec.SessionID,
		&rec.IncarnationID, &rec.Epoch, &rec.TargetEpoch, &rec.Decision, &rec.TargetState,
		&rec.State, &rec.AuthoritativeSource, &rec.ReasonCode, &rec.SubmittedAt,
		&rec.ConfirmedAt, &rec.UpdatedAt, &env); err != nil {
		return nil, err
	}
	if err := json.Unmarshal(env, &rec.Envelope); err != nil {
		return nil, domain.Err(domain.CodeInternal)
	}
	return &rec, nil
}

const commandColumns = `command_id, kind, approval_id, node_id, session_id, incarnation_id, epoch, target_epoch,
	decision, target_state, state, authoritative_source, reason_code, submitted_at, confirmed_at, updated_at, envelope_json`

func (m *mobileDB) getCommand(ctx context.Context, commandID string) (*commandRecord, error) {
	var rec *commandRecord
	err := m.db.WithReadTx(ctx, func(tx *sql.Tx) error {
		row := tx.QueryRowContext(ctx, `SELECT `+commandColumns+` FROM mobile_commands WHERE command_id = ?`, commandID)
		r, err := scanCommand(row)
		if err == sql.ErrNoRows {
			return nil
		}
		if err != nil {
			return err
		}
		rec = r
		return nil
	})
	if err != nil {
		if de, ok := domain.AsError(err); ok {
			return nil, de
		}
		return nil, domain.Err(domain.CodeInternal)
	}
	return rec, nil
}

func (m *mobileDB) findLatestCommandByApproval(ctx context.Context, approvalID string) (*commandRecord, error) {
	var rec *commandRecord
	err := m.db.WithReadTx(ctx, func(tx *sql.Tx) error {
		row := tx.QueryRowContext(ctx, `SELECT `+commandColumns+` FROM mobile_commands WHERE approval_id = ? ORDER BY submitted_at DESC, command_id DESC LIMIT 1`, approvalID)
		r, err := scanCommand(row)
		if err == sql.ErrNoRows {
			return nil
		}
		if err != nil {
			return err
		}
		rec = r
		return nil
	})
	if err != nil {
		if de, ok := domain.AsError(err); ok {
			return nil, de
		}
		return nil, domain.Err(domain.CodeInternal)
	}
	return rec, nil
}

func (m *mobileDB) findLatestPause(ctx context.Context, sessionID string) (*commandRecord, error) {
	var rec *commandRecord
	err := m.db.WithReadTx(ctx, func(tx *sql.Tx) error {
		row := tx.QueryRowContext(ctx, `SELECT `+commandColumns+` FROM mobile_commands WHERE kind = 'session.pause' AND session_id = ? ORDER BY submitted_at DESC, command_id DESC LIMIT 1`, sessionID)
		r, err := scanCommand(row)
		if err == sql.ErrNoRows {
			return nil
		}
		if err != nil {
			return err
		}
		rec = r
		return nil
	})
	if err != nil {
		if de, ok := domain.AsError(err); ok {
			return nil, de
		}
		return nil, domain.Err(domain.CodeInternal)
	}
	return rec, nil
}

func (m *mobileDB) listCommands(ctx context.Context) ([]commandRecord, error) {
	var out []commandRecord
	err := m.db.WithReadTx(ctx, func(tx *sql.Tx) error {
		rows, err := tx.QueryContext(ctx, `SELECT `+commandColumns+` FROM mobile_commands ORDER BY submitted_at, command_id`)
		if err != nil {
			return err
		}
		defer rows.Close()
		for rows.Next() {
			rec, err := scanCommand(rows)
			if err != nil {
				return err
			}
			out = append(out, *rec)
		}
		return rows.Err()
	})
	if err != nil {
		return nil, domain.Err(domain.CodeInternal)
	}
	return out, nil
}

func appendAuditTx(ctx context.Context, tx *sql.Tx, e AuditEntry) error {
	if e.At == 0 {
		e.At = time.Now().UnixMilli()
	}
	_, err := tx.ExecContext(ctx, `INSERT INTO mobile_audit(at, actor, action, target_kind, target_id, basis, result, reason_code, correlation_id)
		VALUES(?,?,?,?,?,?,?,?,?)`,
		e.At, e.Actor, e.Action, e.TargetKind, e.TargetID, e.Basis, e.Result, e.ReasonCode, e.CorrelationID)
	if err != nil {
		return domain.Err(domain.CodeInternal)
	}
	return nil
}

func (m *mobileDB) appendAudit(ctx context.Context, e AuditEntry) error {
	return m.db.WithWriteTx(ctx, func(tx *sql.Tx) error {
		return appendAuditTx(ctx, tx, e)
	})
}

func (m *mobileDB) listAudit(ctx context.Context, limit int) ([]AuditEntry, error) {
	if limit <= 0 || limit > 1000 {
		limit = 200
	}
	out := make([]AuditEntry, 0)
	err := m.db.WithReadTx(ctx, func(tx *sql.Tx) error {
		rows, err := tx.QueryContext(ctx, `SELECT id, at, actor, action, target_kind, target_id, basis, result, reason_code, correlation_id
			FROM mobile_audit ORDER BY id DESC LIMIT ?`, limit)
		if err != nil {
			return err
		}
		defer rows.Close()
		for rows.Next() {
			var e AuditEntry
			if err := rows.Scan(&e.ID, &e.At, &e.Actor, &e.Action, &e.TargetKind, &e.TargetID, &e.Basis, &e.Result, &e.ReasonCode, &e.CorrelationID); err != nil {
				return err
			}
			out = append(out, e)
		}
		return rows.Err()
	})
	if err != nil {
		return nil, domain.Err(domain.CodeInternal)
	}
	return out, nil
}

func (m *mobileDB) sealPushPayload(plain []byte) (nonce, ciphertext []byte, err error) {
	block, err := aes.NewCipher(m.pushKey)
	if err != nil {
		return nil, nil, domain.Err(domain.CodeInternal)
	}
	gcm, err := cipher.NewGCM(block)
	if err != nil {
		return nil, nil, domain.Err(domain.CodeInternal)
	}
	nonce = make([]byte, gcm.NonceSize())
	if _, err := rand.Read(nonce); err != nil {
		return nil, nil, domain.Err(domain.CodeInternal)
	}
	ciphertext = gcm.Seal(nil, nonce, plain, []byte("lemonade.push.v1"))
	return nonce, ciphertext, nil
}

func (m *mobileDB) openPushPayload(nonce, ciphertext []byte) ([]byte, error) {
	block, err := aes.NewCipher(m.pushKey)
	if err != nil {
		return nil, domain.Err(domain.CodeInternal)
	}
	gcm, err := cipher.NewGCM(block)
	if err != nil {
		return nil, domain.Err(domain.CodeInternal)
	}
	if len(nonce) != gcm.NonceSize() {
		return nil, domain.Err(domain.CodeInvalidPayload)
	}
	plain, err := gcm.Open(nil, nonce, ciphertext, []byte("lemonade.push.v1"))
	if err != nil {
		return nil, domain.Err(domain.CodeInvalidPayload)
	}
	return plain, nil
}

// storePushEvent inserts an encrypted envelope. A duplicate event_id increments
// delivery_count and returns duplicate=true without writing another row.
func (m *mobileDB) storePushEvent(ctx context.Context, env PushEnvelope, receivedAt int64) (duplicate bool, err error) {
	plain, err := json.Marshal(env)
	if err != nil {
		return false, domain.Err(domain.CodeInternal)
	}
	nonce, ciphertext, err := m.sealPushPayload(plain)
	if err != nil {
		return false, err
	}
	err = m.db.WithWriteTx(ctx, func(tx *sql.Tx) error {
		var existing int
		qerr := tx.QueryRowContext(ctx, `SELECT delivery_count FROM push_events WHERE event_id = ?`, env.EventID).Scan(&existing)
		if qerr == nil {
			if _, err := tx.ExecContext(ctx, `UPDATE push_events SET delivery_count = delivery_count + 1 WHERE event_id = ?`, env.EventID); err != nil {
				return domain.Err(domain.CodeInternal)
			}
			duplicate = true
			return nil
		}
		if qerr != sql.ErrNoRows {
			return domain.Err(domain.CodeInternal)
		}
		if _, err := tx.ExecContext(ctx, `INSERT INTO push_events(event_id, event_type, nonce, ciphertext, received_at, delivery_count) VALUES(?,?,?,?,?,1)`,
			env.EventID, env.EventType, nonce, ciphertext, receivedAt); err != nil {
			return domain.Err(domain.CodeInternal)
		}
		return nil
	})
	if err != nil {
		if de, ok := domain.AsError(err); ok {
			return false, de
		}
		return false, domain.Err(domain.CodeInternal)
	}
	return duplicate, nil
}

func (m *mobileDB) listPushEvents(ctx context.Context) ([]PushEventView, error) {
	out := make([]PushEventView, 0)
	err := m.db.WithReadTx(ctx, func(tx *sql.Tx) error {
		rows, err := tx.QueryContext(ctx, `SELECT nonce, ciphertext, received_at FROM push_events ORDER BY received_at DESC, event_id DESC LIMIT 100`)
		if err != nil {
			return err
		}
		defer rows.Close()
		for rows.Next() {
			var nonce, ciphertext []byte
			var receivedAt int64
			if err := rows.Scan(&nonce, &ciphertext, &receivedAt); err != nil {
				return err
			}
			plain, err := m.openPushPayload(nonce, ciphertext)
			if err != nil {
				return err
			}
			var env PushEnvelope
			if err := json.Unmarshal(plain, &env); err != nil {
				return domain.Err(domain.CodeInternal)
			}
			out = append(out, PushEventView{
				EventID: env.EventID, EventType: env.EventType, ObjectKind: env.ObjectKind,
				ObjectLabel: env.ObjectLabel, OccurredAt: env.OccurredAt, StateHint: env.StateHint,
				NextAction: env.NextAction, ReceivedAt: receivedAt, Authoritative: false,
			})
		}
		return rows.Err()
	})
	if err != nil {
		return nil, domain.Err(domain.CodeInternal)
	}
	return out, nil
}
