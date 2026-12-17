package approval

import (
	"bytes"
	"context"
	"crypto/subtle"
	"database/sql"
	"encoding/json"
	"strings"

	"github.com/lemonade-app/lemonade/internal/domain"
	"github.com/lemonade-app/lemonade/internal/eventstore"
)

const (
	ExecutionQueued      = "queued"
	ExecutionRunning     = "running"
	ExecutionCompleted   = "completed"
	ExecutionSkipped     = "skipped"
	ExecutionInterrupted = "interrupted"

	DecisionApprove = "approve"
	DecisionDeny    = "deny"
)

type Request struct {
	ApprovalID       string
	SpaceID          string
	NodeID           string
	SessionID        string
	IncarnationID    string
	ControlEpoch     uint64
	ToolCallID       string
	ActionKind       string
	ActionSummary    string
	CanonicalAction  []byte
	InputHash        []byte
	AllowedDecisions []string
	Status           string
	ExpiresAt        int64
	CreatedAt        int64
	ResolvedAt       int64
}

type Execution struct {
	ExecutionID string
	ApprovalID  string
	Status      string
	ResultCode  string
	EffectKey   string
	Output      string
	CreatedAt   int64
	UpdatedAt   int64
}

type Querier interface {
	QueryContext(ctx context.Context, query string, args ...any) (*sql.Rows, error)
	QueryRowContext(ctx context.Context, query string, args ...any) *sql.Row
}

type CreateInput struct {
	SpaceID          string
	NodeID           string
	SessionID        string
	IncarnationID    string
	ControlEpoch     uint64
	ToolCallID       string
	ActionKind       string
	ActionSummary    string
	CanonicalAction  []byte
	InputHash        []byte
	AllowedDecisions []string
	ExpiresAt        int64
}

type eventPayload struct {
	ApprovalID       string   `json:"approval_id,omitempty"`
	ExecutionID      string   `json:"execution_id,omitempty"`
	SessionID        string   `json:"session_id,omitempty"`
	IncarnationID    string   `json:"incarnation_id,omitempty"`
	Epoch            uint64   `json:"epoch,omitempty"`
	ToolCallID       string   `json:"tool_call_id,omitempty"`
	ActionKind       string   `json:"action_kind,omitempty"`
	ActionSummary    string   `json:"action_summary,omitempty"`
	InputHash        string   `json:"input_hash,omitempty"`
	AllowedDecisions []string `json:"allowed_decisions,omitempty"`
	ExpiresAt        int64    `json:"expires_at,omitempty"`
	Status           string   `json:"status,omitempty"`
	ReasonCode       string   `json:"reason_code,omitempty"`
	Executed         *bool    `json:"executed,omitempty"`
	ResultCode       string   `json:"result_code,omitempty"`
	Output           string   `json:"output,omitempty"`
	From             string   `json:"from,omitempty"`
	To               string   `json:"to,omitempty"`
	EffectKey        string   `json:"effect_key,omitempty"`
}

func appendEvent(ctx context.Context, ap *eventstore.Appender, streamID, eventType, visibility string, now int64, actorKind, actorID, causation, adapterName, adapterVersion, nativeRef string, payload any) (eventstore.Event, error) {
	b, err := json.Marshal(payload)
	if err != nil {
		return eventstore.Event{}, domain.Err(domain.CodeInternal)
	}
	return ap.Append(ctx, eventstore.AppendInput{
		StreamID:        streamID,
		Type:            eventType,
		OccurredAt:      now,
		ActorKind:       actorKind,
		ActorID:         actorID,
		CausationID:     causation,
		AdapterName:     adapterName,
		AdapterVersion:  adapterVersion,
		NativeSessionID: nativeRef,
		Visibility:      visibility,
		Payload:         b,
	})
}

func normalizeDecision(d string) (string, bool) {
	switch strings.ToLower(strings.TrimSpace(d)) {
	case "approve", "approved":
		return DecisionApprove, true
	case "deny", "denied":
		return DecisionDeny, true
	default:
		return "", false
	}
}

func normalizeAllowed(list []string) ([]string, error) {
	var out []string
	seen := map[string]bool{}
	for _, d := range list {
		n, ok := normalizeDecision(d)
		if !ok {
			return nil, domain.Err(domain.CodeInvalidPayload)
		}
		if !seen[n] {
			seen[n] = true
			out = append(out, n)
		}
	}
	if len(out) == 0 {
		return nil, domain.Err(domain.CodeInvalidPayload)
	}
	return out, nil
}

func allowedContains(list []string, d string) bool {
	for _, x := range list {
		if x == d {
			return true
		}
	}
	return false
}

const requestColumns = `approval_id, space_id, node_id, session_id, incarnation_id, control_epoch,
	tool_call_id, action_kind, action_summary, canonical_action, input_hash, allowed_decisions,
	status, expires_at, created_at, resolved_at`

type rowScanner interface {
	Scan(dest ...any) error
}

func scanRequest(s rowScanner) (*Request, error) {
	var r Request
	var allowedJSON string
	if err := s.Scan(&r.ApprovalID, &r.SpaceID, &r.NodeID, &r.SessionID, &r.IncarnationID, &r.ControlEpoch,
		&r.ToolCallID, &r.ActionKind, &r.ActionSummary, &r.CanonicalAction, &r.InputHash, &allowedJSON,
		&r.Status, &r.ExpiresAt, &r.CreatedAt, &r.ResolvedAt); err != nil {
		return nil, err
	}
	if err := json.Unmarshal([]byte(allowedJSON), &r.AllowedDecisions); err != nil {
		return nil, domain.Err(domain.CodeInternal)
	}
	if r.CanonicalAction == nil {
		r.CanonicalAction = []byte{}
	}
	return &r, nil
}

func GetRequest(ctx context.Context, q Querier, approvalID string) (*Request, error) {
	r, err := scanRequest(q.QueryRowContext(ctx, `SELECT `+requestColumns+` FROM approval_requests WHERE approval_id = ?`, approvalID))
	if err == sql.ErrNoRows {
		return nil, domain.Err(domain.CodeNotFound)
	}
	if err != nil {
		return nil, domain.Err(domain.CodeInternal)
	}
	return r, nil
}

func ListBySession(ctx context.Context, q Querier, sessionID string) ([]Request, error) {
	rows, err := q.QueryContext(ctx, `SELECT `+requestColumns+` FROM approval_requests WHERE session_id = ? ORDER BY created_at, rowid`, sessionID)
	if err != nil {
		return nil, domain.Err(domain.CodeInternal)
	}
	defer rows.Close()
	var out []Request
	for rows.Next() {
		r, err := scanRequest(rows)
		if err != nil {
			return nil, domain.Err(domain.CodeInternal)
		}
		out = append(out, *r)
	}
	if err := rows.Err(); err != nil {
		return nil, domain.Err(domain.CodeInternal)
	}
	return out, nil
}

const executionColumns = `execution_id, approval_id, status, result_code, effect_key, output, created_at, updated_at`

func scanExecution(s rowScanner) (*Execution, error) {
	var e Execution
	if err := s.Scan(&e.ExecutionID, &e.ApprovalID, &e.Status, &e.ResultCode, &e.EffectKey, &e.Output, &e.CreatedAt, &e.UpdatedAt); err != nil {
		return nil, err
	}
	return &e, nil
}

func GetExecution(ctx context.Context, q Querier, executionID string) (*Execution, error) {
	e, err := scanExecution(q.QueryRowContext(ctx, `SELECT `+executionColumns+` FROM approval_executions WHERE execution_id = ?`, executionID))
	if err == sql.ErrNoRows {
		return nil, domain.Err(domain.CodeNotFound)
	}
	if err != nil {
		return nil, domain.Err(domain.CodeInternal)
	}
	return e, nil
}

func GetExecutionByApproval(ctx context.Context, q Querier, approvalID string) (*Execution, error) {
	e, err := scanExecution(q.QueryRowContext(ctx, `SELECT `+executionColumns+` FROM approval_executions WHERE approval_id = ?`, approvalID))
	if err == sql.ErrNoRows {
		return nil, domain.Err(domain.CodeNotFound)
	}
	if err != nil {
		return nil, domain.Err(domain.CodeInternal)
	}
	return e, nil
}

func EffectExists(ctx context.Context, q Querier, effectKey string) (bool, error) {
	var one int
	err := q.QueryRowContext(ctx, `SELECT 1 FROM fake_effects WHERE effect_key = ?`, effectKey).Scan(&one)
	if err == sql.ErrNoRows {
		return false, nil
	}
	if err != nil {
		return false, domain.Err(domain.CodeInternal)
	}
	return true, nil
}

func CountEffects(ctx context.Context, q Querier) (int, error) {
	var n int
	if err := q.QueryRowContext(ctx, `SELECT COUNT(*) FROM fake_effects`).Scan(&n); err != nil {
		return 0, domain.Err(domain.CodeInternal)
	}
	return n, nil
}

type sessionInfo struct {
	SessionID            string
	ControlEpoch         uint64
	CurrentIncarnationID string
	NativeSessionRef     string
	Adapter              string
	IncarnationID        string
	State                string
}

func loadSessionInfo(ctx context.Context, q Querier, sessionID, incarnationID string) (*sessionInfo, error) {
	info := &sessionInfo{SessionID: sessionID, IncarnationID: incarnationID}
	err := q.QueryRowContext(ctx, `SELECT control_epoch, current_incarnation_id, native_session_ref, adapter FROM sessions WHERE session_id = ?`, sessionID).
		Scan(&info.ControlEpoch, &info.CurrentIncarnationID, &info.NativeSessionRef, &info.Adapter)
	if err == sql.ErrNoRows {
		return nil, domain.Err(domain.CodeNotFound)
	}
	if err != nil {
		return nil, domain.Err(domain.CodeInternal)
	}
	err = q.QueryRowContext(ctx, `SELECT state FROM session_incarnations WHERE incarnation_id = ? AND session_id = ?`, incarnationID, sessionID).
		Scan(&info.State)
	if err == sql.ErrNoRows {
		info.State = ""
	} else if err != nil {
		return nil, domain.Err(domain.CodeInternal)
	}
	return info, nil
}

func transitionSessionTx(ctx context.Context, tx *sql.Tx, ap *eventstore.Appender, info *sessionInfo, to string, epoch uint64, now int64, causation string) error {
	from := info.State
	if from == "" || !domain.CanIncarnationTransition(from, to) {
		return domain.Err(domain.CodeInvalidState)
	}
	endedAt := int64(0)
	if domain.IsTerminalIncarnation(to) {
		endedAt = now
	}
	res, err := tx.ExecContext(ctx, `UPDATE session_incarnations SET state = ?, updated_at = ?, ended_at = CASE WHEN ? > 0 THEN ? ELSE ended_at END
		WHERE incarnation_id = ? AND session_id = ? AND state = ?`, to, now, endedAt, endedAt, info.IncarnationID, info.SessionID, from)
	if err != nil {
		return domain.Err(domain.CodeInternal)
	}
	if n, _ := res.RowsAffected(); n != 1 {
		return domain.Err(domain.CodeInvalidState)
	}
	if _, err := tx.ExecContext(ctx, `UPDATE sessions SET updated_at = ? WHERE session_id = ?`, now, info.SessionID); err != nil {
		return domain.Err(domain.CodeInternal)
	}
	info.State = to
	_, err = appendEvent(ctx, ap, info.SessionID, "session.state.changed", eventstore.VisibilityMetadata, now,
		"system", "daemon", causation, info.Adapter, "1.0.0", info.NativeSessionRef,
		eventPayload{SessionID: info.SessionID, IncarnationID: info.IncarnationID, From: from, To: to, Epoch: epoch})
	return err
}

func convergeWaitingApprovalTx(ctx context.Context, tx *sql.Tx, ap *eventstore.Appender, info *sessionInfo, now int64, causation string) error {
	if info.State != domain.IncarnationWaitingApproval {
		return nil
	}
	return transitionSessionTx(ctx, tx, ap, info, domain.IncarnationWaitingInput, info.ControlEpoch, now, causation)
}

// CreateTx creates a pending approval request bound to
// (incarnation_id, control_epoch, tool_call_id). The input hash is recomputed
// from the bound fields and must match. Same content returns the original
// request; changed content is rejected with approval_conflict.
func CreateTx(ctx context.Context, tx *sql.Tx, ap *eventstore.Appender, in CreateInput, nowMillis int64) (*Request, bool, error) {
	if in.SpaceID == "" || in.NodeID == "" || in.SessionID == "" || in.IncarnationID == "" ||
		in.ToolCallID == "" || in.ActionKind == "" || len(in.CanonicalAction) == 0 || len(in.InputHash) != 32 {
		return nil, false, domain.Err(domain.CodeInvalidPayload)
	}
	allowed, err := normalizeAllowed(in.AllowedDecisions)
	if err != nil {
		return nil, false, err
	}
	recomputed, err := domain.ComputeApprovalInputHash(domain.ApprovalInput{
		SpaceID:         in.SpaceID,
		NodeID:          in.NodeID,
		SessionID:       in.SessionID,
		IncarnationID:   in.IncarnationID,
		Epoch:           in.ControlEpoch,
		ToolCallID:      in.ToolCallID,
		ActionKind:      in.ActionKind,
		ActionSummary:   in.ActionSummary,
		CanonicalAction: in.CanonicalAction,
	})
	if err != nil {
		return nil, false, domain.Err(domain.CodeInvalidPayload)
	}
	if subtle.ConstantTimeCompare(recomputed, in.InputHash) != 1 {
		return nil, false, domain.Err(domain.CodeInvalidPayload)
	}
	existing, err := scanRequest(tx.QueryRowContext(ctx, `SELECT `+requestColumns+` FROM approval_requests
		WHERE incarnation_id = ? AND control_epoch = ? AND tool_call_id = ?`, in.IncarnationID, in.ControlEpoch, in.ToolCallID))
	if err != nil && err != sql.ErrNoRows {
		return nil, false, domain.Err(domain.CodeInternal)
	}
	if existing != nil {
		if existing.ActionKind == in.ActionKind && existing.ActionSummary == in.ActionSummary &&
			bytes.Equal(existing.CanonicalAction, in.CanonicalAction) && bytes.Equal(existing.InputHash, in.InputHash) {
			return existing, false, nil
		}
		return nil, false, domain.Err(domain.CodeApprovalConflict)
	}
	allowedJSON, _ := json.Marshal(allowed)
	approvalID := domain.NewID("apr")
	if _, err := tx.ExecContext(ctx, `INSERT INTO approval_requests(
		approval_id, space_id, node_id, session_id, incarnation_id, control_epoch,
		tool_call_id, action_kind, action_summary, canonical_action, input_hash, allowed_decisions,
		status, expires_at, created_at, resolved_at
	) VALUES(?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,0)`,
		approvalID, in.SpaceID, in.NodeID, in.SessionID, in.IncarnationID, in.ControlEpoch,
		in.ToolCallID, in.ActionKind, in.ActionSummary, in.CanonicalAction, in.InputHash, string(allowedJSON),
		domain.ApprovalPending, in.ExpiresAt, nowMillis); err != nil {
		return nil, false, domain.Err(domain.CodeInternal)
	}
	info, _ := loadSessionInfo(ctx, tx, in.SessionID, in.IncarnationID)
	adapterName, nativeRef := "fake", ""
	if info != nil {
		if info.Adapter != "" {
			adapterName = info.Adapter
		}
		nativeRef = info.NativeSessionRef
	}
	_, err = appendEvent(ctx, ap, in.SessionID, "approval.requested", eventstore.VisibilityContent, nowMillis,
		"agent", adapterName, "", adapterName, "1.0.0", nativeRef,
		eventPayload{
			ApprovalID:       approvalID,
			SessionID:        in.SessionID,
			IncarnationID:    in.IncarnationID,
			Epoch:            in.ControlEpoch,
			ToolCallID:       in.ToolCallID,
			ActionKind:       in.ActionKind,
			ActionSummary:    in.ActionSummary,
			InputHash:        hexString(in.InputHash),
			AllowedDecisions: allowed,
			ExpiresAt:        in.ExpiresAt,
			Status:           domain.ApprovalPending,
		})
	if err != nil {
		return nil, false, err
	}
	req := &Request{
		ApprovalID:       approvalID,
		SpaceID:          in.SpaceID,
		NodeID:           in.NodeID,
		SessionID:        in.SessionID,
		IncarnationID:    in.IncarnationID,
		ControlEpoch:     in.ControlEpoch,
		ToolCallID:       in.ToolCallID,
		ActionKind:       in.ActionKind,
		ActionSummary:    in.ActionSummary,
		CanonicalAction:  append([]byte(nil), in.CanonicalAction...),
		InputHash:        append([]byte(nil), in.InputHash...),
		AllowedDecisions: allowed,
		Status:           domain.ApprovalPending,
		ExpiresAt:        in.ExpiresAt,
		CreatedAt:        nowMillis,
	}
	return req, true, nil
}

type ResolveInput struct {
	ApprovalID  string
	Decision    string
	CausationID string
}

type ResolveOutcome struct {
	Request    *Request
	Status     string
	Idempotent bool
	Execution  *Execution
	RejectCode string
}

func setApprovalTerminalTx(ctx context.Context, tx *sql.Tx, ap *eventstore.Appender, req *Request, status string, now int64, causation string) error {
	if !domain.CanApprovalTransition(req.Status, status) {
		return domain.Err(domain.CodeInvalidState)
	}
	res, err := tx.ExecContext(ctx, `UPDATE approval_requests SET status = ?, resolved_at = ? WHERE approval_id = ? AND status = ?`,
		status, now, req.ApprovalID, req.Status)
	if err != nil {
		return domain.Err(domain.CodeInternal)
	}
	if n, _ := res.RowsAffected(); n != 1 {
		return domain.Err(domain.CodeInvalidState)
	}
	old := req.Status
	req.Status = status
	req.ResolvedAt = now
	info, _ := loadSessionInfo(ctx, tx, req.SessionID, req.IncarnationID)
	adapterName, nativeRef := "fake", ""
	if info != nil {
		if info.Adapter != "" {
			adapterName = info.Adapter
		}
		nativeRef = info.NativeSessionRef
	}
	_, err = appendEvent(ctx, ap, req.SessionID, "approval.resolved", eventstore.VisibilityContent, now,
		"system", "daemon", causation, adapterName, "1.0.0", nativeRef,
		eventPayload{
			ApprovalID:    req.ApprovalID,
			SessionID:     req.SessionID,
			IncarnationID: req.IncarnationID,
			Epoch:         req.ControlEpoch,
			ToolCallID:    req.ToolCallID,
			ActionKind:    req.ActionKind,
			Status:        status,
		})
	_ = old
	return err
}

func expireOneTx(ctx context.Context, tx *sql.Tx, ap *eventstore.Appender, req *Request, now int64, causation string) error {
	if req.Status != domain.ApprovalPending {
		return nil
	}
	if err := setApprovalTerminalTx(ctx, tx, ap, req, domain.ApprovalExpired, now, causation); err != nil {
		return err
	}
	info, err := loadSessionInfo(ctx, tx, req.SessionID, req.IncarnationID)
	if err != nil {
		return err
	}
	return convergeWaitingApprovalTx(ctx, tx, ap, info, now, causation)
}

// ResolveTx applies an approval decision. Business rejections are returned as
// ResolveOutcome.RejectCode so callers can persist the command rejection and
// any required expiry transition in the same transaction.
func ResolveTx(ctx context.Context, tx *sql.Tx, ap *eventstore.Appender, in ResolveInput, nowMillis int64) (*ResolveOutcome, error) {
	req, err := GetRequest(ctx, tx, in.ApprovalID)
	if err != nil {
		if de, ok := domain.AsError(err); ok && de.Code == domain.CodeNotFound {
			return &ResolveOutcome{RejectCode: domain.CodeNotFound}, nil
		}
		return nil, err
	}
	decision, ok := normalizeDecision(in.Decision)
	if !ok {
		return &ResolveOutcome{Request: req, RejectCode: domain.CodeInvalidPayload}, nil
	}
	targetStatus := domain.ApprovalDenied
	if decision == DecisionApprove {
		targetStatus = domain.ApprovalApproved
	}
	switch req.Status {
	case domain.ApprovalPending:
		info, err := loadSessionInfo(ctx, tx, req.SessionID, req.IncarnationID)
		if err != nil {
			if de, ok := domain.AsError(err); ok && de.Code == domain.CodeNotFound {
				return &ResolveOutcome{Request: req, RejectCode: domain.CodeNotFound}, nil
			}
			return nil, err
		}
		if req.ControlEpoch != info.ControlEpoch || info.CurrentIncarnationID != req.IncarnationID {
			if err := setApprovalTerminalTx(ctx, tx, ap, req, domain.ApprovalSuperseded, nowMillis, in.CausationID); err != nil {
				return nil, err
			}
			return &ResolveOutcome{Request: req, Status: domain.ApprovalSuperseded, RejectCode: domain.CodeStaleEpoch}, nil
		}
		if nowMillis > req.ExpiresAt {
			if err := expireOneTx(ctx, tx, ap, req, nowMillis, in.CausationID); err != nil {
				return nil, err
			}
			return &ResolveOutcome{Request: req, Status: domain.ApprovalExpired, RejectCode: domain.CodeApprovalExpired}, nil
		}
		if info.State != domain.IncarnationWaitingApproval {
			return &ResolveOutcome{Request: req, RejectCode: domain.CodeInvalidState}, nil
		}
		if !allowedContains(req.AllowedDecisions, decision) {
			return &ResolveOutcome{Request: req, RejectCode: domain.CodeInvalidPayload}, nil
		}
		if err := setApprovalTerminalTx(ctx, tx, ap, req, targetStatus, nowMillis, in.CausationID); err != nil {
			return nil, err
		}
		if targetStatus == domain.ApprovalDenied {
			if err := convergeWaitingApprovalTx(ctx, tx, ap, info, nowMillis, in.CausationID); err != nil {
				return nil, err
			}
			return &ResolveOutcome{Request: req, Status: domain.ApprovalDenied}, nil
		}
		execID := domain.NewID("exec")
		if _, err := tx.ExecContext(ctx, `INSERT INTO approval_executions(
			execution_id, approval_id, status, result_code, effect_key, output, created_at, updated_at
		) VALUES(?,?,?,?,?,?,?,?)`,
			execID, req.ApprovalID, ExecutionQueued, "", execID, "", nowMillis, nowMillis); err != nil {
			return nil, domain.Err(domain.CodeInternal)
		}
		exec := &Execution{ExecutionID: execID, ApprovalID: req.ApprovalID, Status: ExecutionQueued, EffectKey: execID, CreatedAt: nowMillis, UpdatedAt: nowMillis}
		return &ResolveOutcome{Request: req, Status: domain.ApprovalApproved, Execution: exec}, nil
	case domain.ApprovalApproved, domain.ApprovalDenied:
		if req.Status == targetStatus {
			var exec *Execution
			if req.Status == domain.ApprovalApproved {
				exec, _ = GetExecutionByApproval(ctx, tx, req.ApprovalID)
			}
			return &ResolveOutcome{Request: req, Status: req.Status, Idempotent: true, Execution: exec}, nil
		}
		return &ResolveOutcome{Request: req, RejectCode: domain.CodeApprovalConflict}, nil
	case domain.ApprovalExpired:
		return &ResolveOutcome{Request: req, Status: domain.ApprovalExpired, RejectCode: domain.CodeApprovalExpired}, nil
	default:
		return &ResolveOutcome{Request: req, Status: req.Status, RejectCode: domain.CodeApprovalNotPending}, nil
	}
}

type ExecOutcome struct {
	ExecutionID string
	Status      string
	ReasonCode  string
	ResultCode  string
	Output      string
	AlreadyDone bool
}

// ExecuteTx re-validates an approved request and executes its tool at most
// once. Pre-execution mismatches skip deterministically without tool.started
// or effect.
func ExecuteTx(ctx context.Context, tx *sql.Tx, ap *eventstore.Appender, tool domain.ToolPort, executionID string, nowMillis int64) (*ExecOutcome, error) {
	exec, err := GetExecution(ctx, tx, executionID)
	if err != nil {
		return nil, err
	}
	if exec.Status != ExecutionQueued {
		return &ExecOutcome{ExecutionID: exec.ExecutionID, Status: exec.Status, ReasonCode: exec.ResultCode, ResultCode: exec.ResultCode, Output: exec.Output, AlreadyDone: true}, nil
	}
	req, err := GetRequest(ctx, tx, exec.ApprovalID)
	if err != nil {
		return nil, err
	}
	info, err := loadSessionInfo(ctx, tx, req.SessionID, req.IncarnationID)
	if err != nil {
		return nil, err
	}
	skipReason := ""
	switch {
	case req.ControlEpoch != info.ControlEpoch || info.CurrentIncarnationID != req.IncarnationID:
		skipReason = domain.CodeStaleEpoch
	case nowMillis > req.ExpiresAt:
		skipReason = domain.CodeApprovalExpired
	case req.Status != domain.ApprovalApproved || info.State != domain.IncarnationWaitingApproval:
		skipReason = domain.CodeInvalidState
	default:
		recomputed, herr := domain.ComputeApprovalInputHash(domain.ApprovalInput{
			SpaceID:         req.SpaceID,
			NodeID:          req.NodeID,
			SessionID:       req.SessionID,
			IncarnationID:   req.IncarnationID,
			Epoch:           req.ControlEpoch,
			ToolCallID:      req.ToolCallID,
			ActionKind:      req.ActionKind,
			ActionSummary:   req.ActionSummary,
			CanonicalAction: req.CanonicalAction,
		})
		if herr != nil || subtle.ConstantTimeCompare(recomputed, req.InputHash) != 1 {
			skipReason = domain.CodeApprovalInputChanged
		} else {
			canonical, cerr := tool.CanonicalAction(domain.ToolSpec{
				SpaceID:       req.SpaceID,
				NodeID:        req.NodeID,
				SessionID:     req.SessionID,
				IncarnationID: req.IncarnationID,
				Epoch:         req.ControlEpoch,
				ToolCallID:    req.ToolCallID,
				ActionKind:    req.ActionKind,
				ActionSummary: req.ActionSummary,
			})
			if cerr != nil || !bytes.Equal(canonical, req.CanonicalAction) {
				skipReason = domain.CodeApprovalInputChanged
			}
		}
	}
	if skipReason != "" {
		if _, err := tx.ExecContext(ctx, `UPDATE approval_executions SET status = ?, result_code = ?, updated_at = ? WHERE execution_id = ? AND status = ?`,
			ExecutionSkipped, skipReason, nowMillis, exec.ExecutionID, ExecutionQueued); err != nil {
			return nil, domain.Err(domain.CodeInternal)
		}
		executed := false
		_, err = appendEvent(ctx, ap, req.SessionID, "tool.completed", eventstore.VisibilityContent, nowMillis,
			"system", "daemon", "", info.Adapter, "1.0.0", info.NativeSessionRef,
			eventPayload{
				ApprovalID:    req.ApprovalID,
				ExecutionID:   exec.ExecutionID,
				SessionID:     req.SessionID,
				IncarnationID: req.IncarnationID,
				Epoch:         req.ControlEpoch,
				ToolCallID:    req.ToolCallID,
				ActionKind:    req.ActionKind,
				ActionSummary: req.ActionSummary,
				EffectKey:     exec.EffectKey,
				Executed:      &executed,
				Status:        ExecutionSkipped,
				ReasonCode:    skipReason,
			})
		if err != nil {
			return nil, err
		}
		if err := convergeWaitingApprovalTx(ctx, tx, ap, info, nowMillis, ""); err != nil {
			return nil, err
		}
		return &ExecOutcome{ExecutionID: exec.ExecutionID, Status: ExecutionSkipped, ReasonCode: skipReason}, nil
	}

	res, err := tool.ExecuteTool(domain.ToolExecution{
		EffectKey:  exec.EffectKey,
		ToolCallID: req.ToolCallID,
		InputHash:  req.InputHash,
	})
	if err != nil {
		return nil, err
	}
	if err := transitionSessionTx(ctx, tx, ap, info, domain.IncarnationRunning, info.ControlEpoch, nowMillis, ""); err != nil {
		return nil, err
	}
	executed := true
	_, err = appendEvent(ctx, ap, req.SessionID, "tool.started", eventstore.VisibilityContent, nowMillis,
		"agent", info.Adapter, "", info.Adapter, "1.0.0", info.NativeSessionRef,
		eventPayload{
			ApprovalID:    req.ApprovalID,
			ExecutionID:   exec.ExecutionID,
			SessionID:     req.SessionID,
			IncarnationID: req.IncarnationID,
			Epoch:         req.ControlEpoch,
			ToolCallID:    req.ToolCallID,
			ActionKind:    req.ActionKind,
			ActionSummary: req.ActionSummary,
			EffectKey:     exec.EffectKey,
		})
	if err != nil {
		return nil, err
	}
	if _, err := tx.ExecContext(ctx, `INSERT INTO fake_effects(effect_key, tool_call_id, input_hash, applied_at) VALUES(?,?,?,?)`,
		exec.EffectKey, req.ToolCallID, req.InputHash, nowMillis); err != nil {
		return nil, domain.Err(domain.CodeConflict)
	}
	_, err = appendEvent(ctx, ap, req.SessionID, "tool.completed", eventstore.VisibilityContent, nowMillis,
		"agent", info.Adapter, "", info.Adapter, "1.0.0", info.NativeSessionRef,
		eventPayload{
			ApprovalID:    req.ApprovalID,
			ExecutionID:   exec.ExecutionID,
			SessionID:     req.SessionID,
			IncarnationID: req.IncarnationID,
			Epoch:         req.ControlEpoch,
			ToolCallID:    req.ToolCallID,
			ActionKind:    req.ActionKind,
			ActionSummary: req.ActionSummary,
			EffectKey:     exec.EffectKey,
			Executed:      &executed,
			Status:        ExecutionCompleted,
			ResultCode:    res.ResultCode,
			Output:        res.Output,
		})
	if err != nil {
		return nil, err
	}
	if _, err := tx.ExecContext(ctx, `UPDATE approval_executions SET status = ?, result_code = ?, output = ?, updated_at = ? WHERE execution_id = ?`,
		ExecutionCompleted, res.ResultCode, res.Output, nowMillis, exec.ExecutionID); err != nil {
		return nil, domain.Err(domain.CodeInternal)
	}
	if err := transitionSessionTx(ctx, tx, ap, info, domain.IncarnationWaitingInput, info.ControlEpoch, nowMillis, ""); err != nil {
		return nil, err
	}
	return &ExecOutcome{ExecutionID: exec.ExecutionID, Status: ExecutionCompleted, ResultCode: res.ResultCode, Output: res.Output}, nil
}

// SupersedePendingTx marks all pending approvals for a session incarnation as
// superseded (pause, local takeover, epoch increment).
func SupersedePendingTx(ctx context.Context, tx *sql.Tx, ap *eventstore.Appender, sessionID, incarnationID string, nowMillis int64, causation string) (int, error) {
	return resolvePendingBy(ctx, tx, ap, sessionID, incarnationID, domain.ApprovalSuperseded, nowMillis, causation)
}

// CancelPendingTx marks all pending approvals for a session incarnation as
// cancelled (session exited/failed).
func CancelPendingTx(ctx context.Context, tx *sql.Tx, ap *eventstore.Appender, sessionID, incarnationID string, nowMillis int64, causation string) (int, error) {
	return resolvePendingBy(ctx, tx, ap, sessionID, incarnationID, domain.ApprovalCancelled, nowMillis, causation)
}

func resolvePendingBy(ctx context.Context, tx *sql.Tx, ap *eventstore.Appender, sessionID, incarnationID, status string, nowMillis int64, causation string) (int, error) {
	rows, err := tx.QueryContext(ctx, `SELECT approval_id FROM approval_requests WHERE session_id = ? AND incarnation_id = ? AND status = ? ORDER BY created_at, rowid`,
		sessionID, incarnationID, domain.ApprovalPending)
	if err != nil {
		return 0, domain.Err(domain.CodeInternal)
	}
	var ids []string
	for rows.Next() {
		var id string
		if err := rows.Scan(&id); err != nil {
			_ = rows.Close()
			return 0, domain.Err(domain.CodeInternal)
		}
		ids = append(ids, id)
	}
	if err := rows.Err(); err != nil {
		_ = rows.Close()
		return 0, domain.Err(domain.CodeInternal)
	}
	_ = rows.Close()
	n := 0
	for _, id := range ids {
		req, err := GetRequest(ctx, tx, id)
		if err != nil {
			return n, err
		}
		if req.Status != domain.ApprovalPending {
			continue
		}
		if err := setApprovalTerminalTx(ctx, tx, ap, req, status, nowMillis, causation); err != nil {
			return n, err
		}
		n++
	}
	return n, nil
}

// ExpireTx transitions all pending requests past expires_at to expired using
// the trusted clock and converges waiting_approval sessions to waiting_input.
func ExpireTx(ctx context.Context, tx *sql.Tx, ap *eventstore.Appender, nowMillis int64) (int, error) {
	rows, err := tx.QueryContext(ctx, `SELECT approval_id FROM approval_requests WHERE status = ? AND expires_at < ? ORDER BY created_at, rowid`,
		domain.ApprovalPending, nowMillis)
	if err != nil {
		return 0, domain.Err(domain.CodeInternal)
	}
	var ids []string
	for rows.Next() {
		var id string
		if err := rows.Scan(&id); err != nil {
			_ = rows.Close()
			return 0, domain.Err(domain.CodeInternal)
		}
		ids = append(ids, id)
	}
	if err := rows.Err(); err != nil {
		_ = rows.Close()
		return 0, domain.Err(domain.CodeInternal)
	}
	_ = rows.Close()
	n := 0
	for _, id := range ids {
		req, err := GetRequest(ctx, tx, id)
		if err != nil {
			return n, err
		}
		if req.Status != domain.ApprovalPending || nowMillis <= req.ExpiresAt {
			continue
		}
		if err := expireOneTx(ctx, tx, ap, req, nowMillis, ""); err != nil {
			return n, err
		}
		n++
	}
	return n, nil
}

// RecoverTx interrupts queued/running executions without executing them and
// converges waiting_approval sessions to waiting_input with a higher
// control_epoch, superseding their pending approvals.
func RecoverTx(ctx context.Context, tx *sql.Tx, ap *eventstore.Appender, nowMillis int64) (int, int, error) {
	type execRow struct {
		executionID   string
		approvalID    string
		toolCallID    string
		sessionID     string
		incarnationID string
		epoch         uint64
	}
	rows, err := tx.QueryContext(ctx, `SELECT e.execution_id, e.approval_id, a.tool_call_id, a.session_id, a.incarnation_id, a.control_epoch
		FROM approval_executions e JOIN approval_requests a ON a.approval_id = e.approval_id
		WHERE e.status IN (?, ?) ORDER BY e.created_at, e.rowid`, ExecutionQueued, ExecutionRunning)
	if err != nil {
		return 0, 0, domain.Err(domain.CodeInternal)
	}
	var execs []execRow
	for rows.Next() {
		var r execRow
		if err := rows.Scan(&r.executionID, &r.approvalID, &r.toolCallID, &r.sessionID, &r.incarnationID, &r.epoch); err != nil {
			_ = rows.Close()
			return 0, 0, domain.Err(domain.CodeInternal)
		}
		execs = append(execs, r)
	}
	if err := rows.Err(); err != nil {
		_ = rows.Close()
		return 0, 0, domain.Err(domain.CodeInternal)
	}
	_ = rows.Close()
	interrupted := 0
	for _, r := range execs {
		if _, err := tx.ExecContext(ctx, `UPDATE approval_executions SET status = ?, result_code = ?, updated_at = ? WHERE execution_id = ? AND status IN (?, ?)`,
			ExecutionInterrupted, ExecutionInterrupted, nowMillis, r.executionID, ExecutionQueued, ExecutionRunning); err != nil {
			return interrupted, 0, domain.Err(domain.CodeInternal)
		}
		info, _ := loadSessionInfo(ctx, tx, r.sessionID, r.incarnationID)
		adapterName, nativeRef := "fake", ""
		if info != nil {
			if info.Adapter != "" {
				adapterName = info.Adapter
			}
			nativeRef = info.NativeSessionRef
		}
		executed := false
		_, err := appendEvent(ctx, ap, r.sessionID, "tool.completed", eventstore.VisibilityContent, nowMillis,
			"system", "daemon", "", adapterName, "1.0.0", nativeRef,
			eventPayload{
				ApprovalID:    r.approvalID,
				ExecutionID:   r.executionID,
				SessionID:     r.sessionID,
				IncarnationID: r.incarnationID,
				Epoch:         r.epoch,
				ToolCallID:    r.toolCallID,
				Executed:      &executed,
				Status:        ExecutionInterrupted,
				ReasonCode:    ExecutionInterrupted,
			})
		if err != nil {
			return interrupted, 0, err
		}
		interrupted++
	}

	type sessionRow struct {
		sessionID     string
		incarnationID string
	}
	rows, err = tx.QueryContext(ctx, `SELECT si.session_id, si.incarnation_id
		FROM session_incarnations si JOIN sessions s ON s.session_id = si.session_id
		WHERE si.state = ? AND s.current_incarnation_id = si.incarnation_id ORDER BY si.session_id`,
		domain.IncarnationWaitingApproval)
	if err != nil {
		return interrupted, 0, domain.Err(domain.CodeInternal)
	}
	var sessions []sessionRow
	for rows.Next() {
		var r sessionRow
		if err := rows.Scan(&r.sessionID, &r.incarnationID); err != nil {
			_ = rows.Close()
			return interrupted, 0, domain.Err(domain.CodeInternal)
		}
		sessions = append(sessions, r)
	}
	if err := rows.Err(); err != nil {
		_ = rows.Close()
		return interrupted, 0, domain.Err(domain.CodeInternal)
	}
	_ = rows.Close()
	converged := 0
	for _, sr := range sessions {
		info, err := loadSessionInfo(ctx, tx, sr.sessionID, sr.incarnationID)
		if err != nil {
			return interrupted, converged, err
		}
		newEpoch := info.ControlEpoch + 1
		if _, err := tx.ExecContext(ctx, `UPDATE sessions SET control_epoch = ?, updated_at = ? WHERE session_id = ?`, newEpoch, nowMillis, sr.sessionID); err != nil {
			return interrupted, converged, domain.Err(domain.CodeInternal)
		}
		info.ControlEpoch = newEpoch
		if err := transitionSessionTx(ctx, tx, ap, info, domain.IncarnationWaitingInput, newEpoch, nowMillis, ""); err != nil {
			return interrupted, converged, err
		}
		if _, err := resolvePendingBy(ctx, tx, ap, sr.sessionID, sr.incarnationID, domain.ApprovalSuperseded, nowMillis, ""); err != nil {
			return interrupted, converged, err
		}
		converged++
	}
	return interrupted, converged, nil
}

func hexString(b []byte) string {
	const digits = "0123456789abcdef"
	out := make([]byte, len(b)*2)
	for i, v := range b {
		out[i*2] = digits[v>>4]
		out[i*2+1] = digits[v&0x0f]
	}
	return string(out)
}

// ResolveManagedTx applies an approval decision for a managed adapter session.
// Both approve and deny create a queued execution and move the session from
// waiting_approval to running so the runtime can continue the adapter turn
// outside the write transaction.
func ResolveManagedTx(ctx context.Context, tx *sql.Tx, ap *eventstore.Appender, in ResolveInput, nowMillis int64) (*ResolveOutcome, error) {
	req, err := GetRequest(ctx, tx, in.ApprovalID)
	if err != nil {
		if de, ok := domain.AsError(err); ok && de.Code == domain.CodeNotFound {
			return &ResolveOutcome{RejectCode: domain.CodeNotFound}, nil
		}
		return nil, err
	}
	decision, ok := normalizeDecision(in.Decision)
	if !ok {
		return &ResolveOutcome{Request: req, RejectCode: domain.CodeInvalidPayload}, nil
	}
	targetStatus := domain.ApprovalDenied
	if decision == DecisionApprove {
		targetStatus = domain.ApprovalApproved
	}
	switch req.Status {
	case domain.ApprovalPending:
		info, err := loadSessionInfo(ctx, tx, req.SessionID, req.IncarnationID)
		if err != nil {
			if de, ok := domain.AsError(err); ok && de.Code == domain.CodeNotFound {
				return &ResolveOutcome{Request: req, RejectCode: domain.CodeNotFound}, nil
			}
			return nil, err
		}
		if req.ControlEpoch != info.ControlEpoch || info.CurrentIncarnationID != req.IncarnationID {
			if err := setApprovalTerminalTx(ctx, tx, ap, req, domain.ApprovalSuperseded, nowMillis, in.CausationID); err != nil {
				return nil, err
			}
			return &ResolveOutcome{Request: req, Status: domain.ApprovalSuperseded, RejectCode: domain.CodeStaleEpoch}, nil
		}
		if nowMillis > req.ExpiresAt {
			if err := expireOneTx(ctx, tx, ap, req, nowMillis, in.CausationID); err != nil {
				return nil, err
			}
			return &ResolveOutcome{Request: req, Status: domain.ApprovalExpired, RejectCode: domain.CodeApprovalExpired}, nil
		}
		if info.State != domain.IncarnationWaitingApproval {
			return &ResolveOutcome{Request: req, RejectCode: domain.CodeInvalidState}, nil
		}
		if !allowedContains(req.AllowedDecisions, decision) {
			return &ResolveOutcome{Request: req, RejectCode: domain.CodeInvalidPayload}, nil
		}
		if err := setApprovalTerminalTx(ctx, tx, ap, req, targetStatus, nowMillis, in.CausationID); err != nil {
			return nil, err
		}
		execID := domain.NewID("exec")
		if _, err := tx.ExecContext(ctx, `INSERT INTO approval_executions(
			execution_id, approval_id, status, result_code, effect_key, output, created_at, updated_at
		) VALUES(?,?,?,?,?,?,?,?)`,
			execID, req.ApprovalID, ExecutionQueued, "", execID, "", nowMillis, nowMillis); err != nil {
			return nil, domain.Err(domain.CodeInternal)
		}
		if err := transitionSessionTx(ctx, tx, ap, info, domain.IncarnationRunning, info.ControlEpoch, nowMillis, in.CausationID); err != nil {
			return nil, err
		}
		exec := &Execution{ExecutionID: execID, ApprovalID: req.ApprovalID, Status: ExecutionQueued, EffectKey: execID, CreatedAt: nowMillis, UpdatedAt: nowMillis}
		return &ResolveOutcome{Request: req, Status: targetStatus, Execution: exec}, nil
	case domain.ApprovalApproved, domain.ApprovalDenied:
		if req.Status == targetStatus {
			exec, _ := GetExecutionByApproval(ctx, tx, req.ApprovalID)
			return &ResolveOutcome{Request: req, Status: req.Status, Idempotent: true, Execution: exec}, nil
		}
		return &ResolveOutcome{Request: req, RejectCode: domain.CodeApprovalConflict}, nil
	case domain.ApprovalExpired:
		return &ResolveOutcome{Request: req, Status: domain.ApprovalExpired, RejectCode: domain.CodeApprovalExpired}, nil
	default:
		return &ResolveOutcome{Request: req, Status: req.Status, RejectCode: domain.CodeApprovalNotPending}, nil
	}
}
