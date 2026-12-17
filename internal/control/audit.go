package control

import (
	"context"
	"database/sql"
	"encoding/json"

	"github.com/lemonade-app/lemonade/internal/domain"
)

func (s *Service) logOutcome(action, result, code string) {
	s.logger.Info("control", "action", action, "result", result, "code", code)
}

func auditResult(code string) string {
	switch code {
	case domain.CodeInvalidSignature, domain.CodeMembershipNotActive, domain.CodeMembershipRevoked,
		domain.CodeRoleDenied, domain.CodeNodeOutOfScope, domain.CodeUnauthenticated, domain.CodeForbidden,
		domain.CodeLastOwnerRequired, domain.CodeInvalidReadRequest, domain.CodeReadExpired, domain.CodeNodeRevoked:
		return "denied"
	default:
		return "failed"
	}
}

func (s *Service) failAudit(ctx context.Context, tx *sql.Tx, rec auditRecord, code string) (bool, *domain.Error, error) {
	if rec.At == 0 {
		rec.At = domain.NowMillis(s.clock)
	}
	rec.Result = auditResult(code)
	rec.ReasonCode = code
	if rec.Detail == "" {
		rec.Detail = "{}"
	}
	if err := insertAudit(ctx, tx, rec); err != nil {
		return false, nil, err
	}
	return false, domain.Err(code), nil
}

func (s *Service) okAudit(ctx context.Context, tx *sql.Tx, rec auditRecord) error {
	if rec.At == 0 {
		rec.At = domain.NowMillis(s.clock)
	}
	rec.Result = "ok"
	if rec.Detail == "" {
		rec.Detail = "{}"
	}
	return insertAudit(ctx, tx, rec)
}

func detailJSON(v any) string {
	b, err := json.Marshal(v)
	if err != nil {
		return "{}"
	}
	return string(b)
}

type auditRecord struct {
	At            int64
	SpaceID       string
	ActorKind     string
	ActorID       string
	Action        string
	TargetKind    string
	TargetID      string
	Result        string
	ReasonCode    string
	AuthVersion   uint64
	DirectorySeq  uint64
	CorrelationID string
	Detail        string
}

func insertAudit(ctx context.Context, q queryer, rec auditRecord) error {
	_, err := q.ExecContext(ctx, `INSERT INTO audit_log(at, space_id, actor_kind, actor_id, action, target_kind, target_id,
		result, reason_code, auth_version, directory_seq, correlation_id, detail)
		VALUES(?,?,?,?,?,?,?,?,?,?,?,?,?)`,
		rec.At, rec.SpaceID, rec.ActorKind, rec.ActorID, rec.Action, rec.TargetKind, rec.TargetID,
		rec.Result, rec.ReasonCode, int64(rec.AuthVersion), int64(rec.DirectorySeq), rec.CorrelationID, rec.Detail)
	return err
}
