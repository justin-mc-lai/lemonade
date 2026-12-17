package command

import (
	"bytes"
	"context"
	"crypto/ed25519"
	"database/sql"

	"github.com/lemonade-app/lemonade/internal/domain"
)

type Querier interface {
	QueryContext(ctx context.Context, query string, args ...any) (*sql.Rows, error)
	QueryRowContext(ctx context.Context, query string, args ...any) *sql.Row
}

type InboxEntry struct {
	CommandID      string
	SignerID       string
	EnvelopeDigest string
	PayloadHash    []byte
	CommandType    string
	Status         string
	Outcome        string
	ReasonCode     string
	ResultJSON     []byte
	SessionID      string
	IncarnationID  string
	ApprovalID     string
	CreatedAt      int64
	UpdatedAt      int64
}

// ValidateEnvelope checks structural limits before any signature work. It
// does not verify the Ed25519 signature or payload hash; VerifySignature does
// that once a device public key is known.
func ValidateEnvelope(env domain.CommandEnvelope) error {
	if env.SchemaVersion != 1 || env.SpaceID == "" || env.CommandID == "" || env.Type == "" ||
		env.SignerID == "" || env.ExpiresAt <= env.IssuedAt {
		return domain.Err(domain.CodeInvalidSignature)
	}
	if len(env.CommandID) > 256 || len(env.Type) > 128 || len(env.SpaceID) > 256 || len(env.SignerID) > 256 {
		return domain.Err(domain.CodeInvalidPayload)
	}
	if len(env.Payload) > domain.MaxEncodedSize {
		return domain.Err(domain.CodeInvalidPayload)
	}
	if len(env.PayloadHash) != 32 || len(env.Signature) != ed25519.SignatureSize {
		return domain.Err(domain.CodeInvalidSignature)
	}
	return nil
}

func VerifySignature(pub ed25519.PublicKey, env domain.CommandEnvelope) error {
	return domain.VerifyCommandEnvelope(pub, env)
}

// InboxMatch reports whether an existing inbox row belongs to the same signed
// envelope: same signer, same full envelope digest and same payload hash.
func InboxMatch(entry *InboxEntry, env domain.CommandEnvelope) bool {
	if entry == nil {
		return false
	}
	if entry.SignerID != env.SignerID {
		return false
	}
	if entry.EnvelopeDigest != domain.CommandEnvelopeDigest(env) {
		return false
	}
	return bytes.Equal(entry.PayloadHash, env.PayloadHash)
}

const inboxColumns = `command_id, signer_id, envelope_digest, payload_hash, command_type,
	status, outcome, reason_code, result_json, session_id, incarnation_id, approval_id, created_at, updated_at`

type rowScanner interface {
	Scan(dest ...any) error
}

func scanInbox(s rowScanner) (*InboxEntry, error) {
	var e InboxEntry
	if err := s.Scan(&e.CommandID, &e.SignerID, &e.EnvelopeDigest, &e.PayloadHash, &e.CommandType,
		&e.Status, &e.Outcome, &e.ReasonCode, &e.ResultJSON, &e.SessionID, &e.IncarnationID, &e.ApprovalID, &e.CreatedAt, &e.UpdatedAt); err != nil {
		return nil, err
	}
	if e.ResultJSON == nil {
		e.ResultJSON = []byte{}
	}
	return &e, nil
}

func LookupTx(ctx context.Context, tx *sql.Tx, commandID string) (*InboxEntry, error) {
	e, err := scanInbox(tx.QueryRowContext(ctx, `SELECT `+inboxColumns+` FROM command_inbox WHERE command_id = ?`, commandID))
	if err == sql.ErrNoRows {
		return nil, nil
	}
	if err != nil {
		return nil, domain.Err(domain.CodeInternal)
	}
	return e, nil
}

func Lookup(ctx context.Context, q Querier, commandID string) (*InboxEntry, error) {
	e, err := scanInbox(q.QueryRowContext(ctx, `SELECT `+inboxColumns+` FROM command_inbox WHERE command_id = ?`, commandID))
	if err == sql.ErrNoRows {
		return nil, nil
	}
	if err != nil {
		return nil, domain.Err(domain.CodeInternal)
	}
	return e, nil
}

func insertTx(ctx context.Context, tx *sql.Tx, env domain.CommandEnvelope, status, outcome, reasonCode string, resultJSON []byte, sessionID, incarnationID, approvalID string, now int64) error {
	if resultJSON == nil {
		resultJSON = []byte{}
	}
	_, err := tx.ExecContext(ctx, `INSERT INTO command_inbox(
		command_id, signer_id, envelope_digest, payload_hash, command_type,
		status, outcome, reason_code, result_json, session_id, incarnation_id, approval_id, created_at, updated_at
	) VALUES(?,?,?,?,?,?,?,?,?,?,?,?,?,?)`,
		env.CommandID, env.SignerID, domain.CommandEnvelopeDigest(env), env.PayloadHash, env.Type,
		status, outcome, reasonCode, resultJSON, sessionID, incarnationID, approvalID, now, now)
	if err != nil {
		if isUnique(err) {
			return domain.Err(domain.CodeCommandIDConflict)
		}
		return domain.Err(domain.CodeInternal)
	}
	return nil
}

func InsertAcceptedTx(ctx context.Context, tx *sql.Tx, env domain.CommandEnvelope, sessionID, incarnationID, approvalID string, now int64) error {
	return insertTx(ctx, tx, env, domain.CommandAccepted, "", "", nil, sessionID, incarnationID, approvalID, now)
}

func InsertTerminalTx(ctx context.Context, tx *sql.Tx, env domain.CommandEnvelope, status, outcome, reasonCode string, resultJSON []byte, sessionID, incarnationID, approvalID string, now int64) error {
	return insertTx(ctx, tx, env, status, outcome, reasonCode, resultJSON, sessionID, incarnationID, approvalID, now)
}

func InsertRejectedTx(ctx context.Context, tx *sql.Tx, env domain.CommandEnvelope, reasonCode string, resultJSON []byte, sessionID, incarnationID, approvalID string, now int64) error {
	return insertTx(ctx, tx, env, domain.CommandRejected, "", reasonCode, resultJSON, sessionID, incarnationID, approvalID, now)
}

func UpdateResultTx(ctx context.Context, tx *sql.Tx, commandID, status, outcome, reasonCode string, resultJSON []byte, sessionID, incarnationID, approvalID string, now int64) error {
	if resultJSON == nil {
		resultJSON = []byte{}
	}
	_, err := tx.ExecContext(ctx, `UPDATE command_inbox SET
		status = ?, outcome = ?, reason_code = ?, result_json = ?,
		session_id = CASE WHEN ? <> '' THEN ? ELSE session_id END,
		incarnation_id = CASE WHEN ? <> '' THEN ? ELSE incarnation_id END,
		approval_id = CASE WHEN ? <> '' THEN ? ELSE approval_id END,
		updated_at = ?
		WHERE command_id = ?`,
		status, outcome, reasonCode, resultJSON,
		sessionID, sessionID,
		incarnationID, incarnationID,
		approvalID, approvalID,
		now, commandID)
	if err != nil {
		return domain.Err(domain.CodeInternal)
	}
	return nil
}

func isUnique(err error) bool {
	if err == nil {
		return false
	}
	s := err.Error()
	for i := 0; i+5 < len(s); i++ {
		if s[i:i+5] == "UNIQU" || s[i:i+8] == "constrai" {
			return true
		}
	}
	return false
}

func EnvelopeDigest(env domain.CommandEnvelope) string {
	return domain.CommandEnvelopeDigest(env)
}
