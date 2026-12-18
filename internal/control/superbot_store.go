package control

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"strings"
	"unicode/utf8"

	"github.com/lemonade-app/lemonade/internal/domain"
	"github.com/lemonade-app/lemonade/internal/superbot"
)

type superbotGoalRecord struct {
	Goal                    superbot.Goal `json:"goal"`
	Generation              int           `json:"generation,omitempty"`
	DraftSessionID          string        `json:"draft_session_id,omitempty"`
	DraftNodeID             string        `json:"draft_node_id,omitempty"`
	DraftAgent              string        `json:"draft_agent,omitempty"`
	DraftModel              string        `json:"draft_model_label,omitempty"`
	ApprovalID              string        `json:"approval_id,omitempty"`
	ProcessedPromptID       string        `json:"processed_prompt_id,omitempty"`
	ReplaceModelDisplayName string        `json:"replace_model_display_name,omitempty"`
}

func loadGoalTX(ctx context.Context, q queryer, goalID string) (*superbotGoalRecord, error) {
	var body string
	var messageSeq int64
	err := q.QueryRowContext(ctx, `SELECT body_json, message_seq FROM superbot_goals WHERE goal_id=?`, goalID).Scan(&body, &messageSeq)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	var rec superbotGoalRecord
	if err := json.Unmarshal([]byte(body), &rec); err != nil {
		return nil, domain.Err(domain.CodeInternal)
	}
	rec.Goal.MessageSeq = messageSeq
	if rec.Goal.Clarifications == nil {
		rec.Goal.Clarifications = []superbot.Clarification{}
	}
	if rec.Goal.ResolvedAllowedNodes == nil {
		rec.Goal.ResolvedAllowedNodes = []string{}
	}
	return &rec, nil
}

func insertGoalTX(ctx context.Context, tx *sql.Tx, spaceID string, rec *superbotGoalRecord, now int64) error {
	body, err := json.Marshal(rec)
	if err != nil {
		return err
	}
	_, err = tx.ExecContext(ctx, `INSERT INTO superbot_goals(goal_id, space_id, state, body_json, draft_digest, version, message_seq, created_at, updated_at)
		VALUES(?,?,?,?,?,?,?,?,?)`, rec.Goal.GoalID, spaceID, rec.Goal.State, string(body), rec.Goal.DraftDigest,
		int64(rec.Goal.Version), rec.Goal.MessageSeq, rec.Goal.CreatedAt, rec.Goal.UpdatedAt)
	return err
}

func saveGoalTX(ctx context.Context, tx *sql.Tx, rec *superbotGoalRecord, now int64) error {
	rec.Goal.UpdatedAt = now
	body, err := json.Marshal(rec)
	if err != nil {
		return err
	}
	_, err = tx.ExecContext(ctx, `UPDATE superbot_goals SET state=?, body_json=?, draft_digest=?, version=?, message_seq=?, updated_at=? WHERE goal_id=?`,
		rec.Goal.State, string(body), rec.Goal.DraftDigest, int64(rec.Goal.Version), rec.Goal.MessageSeq, now, rec.Goal.GoalID)
	return err
}

func (s *Service) loadGoal(goalID string) (*superbotGoalRecord, error) {
	var rec *superbotGoalRecord
	err := s.db.WithReadTx(context.Background(), func(tx *sql.Tx) error {
		var err error
		rec, err = loadGoalTX(context.Background(), tx, goalID)
		return err
	})
	return rec, err
}

func (s *Service) loadGoalByID(ctx context.Context, q queryer, goalID string) (*superbotGoalRecord, error) {
	return loadGoalTX(ctx, q, goalID)
}

func loadActionTX(ctx context.Context, q queryer, actionID string) (*superbotActionRecord, error) {
	var (
		rec                  superbotActionRecord
		envBlob              []byte
		metaJSON, resultJSON string
		gen, replaceSeq      int64
	)
	err := q.QueryRowContext(ctx, `SELECT action_id, goal_id, ticket_id, attempt_id, kind, generation, replace_seq, state,
		command_id, command_type, node_id, session_id, envelope_blob, body_json, result_json, created_at, updated_at
		FROM superbot_actions WHERE action_id=?`, actionID).Scan(
		&rec.ActionID, &rec.GoalID, &rec.TicketID, &rec.AttemptID, &rec.Kind, &gen, &replaceSeq, &rec.State,
		&rec.CommandID, &rec.CommandType, &rec.NodeID, &rec.SessionID, &envBlob, &metaJSON, &resultJSON, &rec.CreatedAt, &rec.UpdatedAt)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	rec.Generation = int(gen)
	rec.ReplaceSeq = int(replaceSeq)
	if err := json.Unmarshal(envBlob, &rec.Envelope); err != nil {
		return nil, domain.Err(domain.CodeInternal)
	}
	if err := json.Unmarshal([]byte(metaJSON), &rec.Meta); err != nil {
		return nil, domain.Err(domain.CodeInternal)
	}
	rec.ActionID = rec.CommandID
	if rec.Meta.Kind != "" {
		rec.Kind = rec.Meta.Kind
	}
	if resultJSON != "" {
		var res superbotActionResult
		if err := json.Unmarshal([]byte(resultJSON), &res); err == nil {
			rec.Result = &res
		}
	}
	return &rec, nil
}

func insertActionTX(ctx context.Context, tx *sql.Tx, rec *superbotActionRecord, now int64) error {
	envBlob, err := json.Marshal(rec.Envelope)
	if err != nil {
		return err
	}
	meta := rec.Meta
	if meta.Kind == "" {
		meta.Kind = rec.Kind
	}
	metaJSON, err := json.Marshal(meta)
	if err != nil {
		return err
	}
	_, err = tx.ExecContext(ctx, `INSERT INTO superbot_actions(action_id, goal_id, ticket_id, attempt_id, kind, generation, replace_seq, state,
		command_id, command_type, node_id, session_id, envelope_blob, body_json, result_json, created_at, updated_at)
		VALUES(?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?)`,
		rec.ActionID, rec.GoalID, rec.TicketID, rec.AttemptID, rec.Kind, rec.Generation, rec.ReplaceSeq, rec.State,
		rec.CommandID, rec.CommandType, rec.NodeID, rec.SessionID, envBlob, string(metaJSON), "", now, now)
	return err
}

func updateActionTX(ctx context.Context, tx *sql.Tx, rec *superbotActionRecord, now int64) error {
	resultJSON := ""
	if rec.Result != nil {
		b, err := json.Marshal(rec.Result)
		if err != nil {
			return err
		}
		resultJSON = string(b)
	}
	_, err := tx.ExecContext(ctx, `UPDATE superbot_actions SET state=?, session_id=?, result_json=?, updated_at=? WHERE action_id=?`,
		rec.State, rec.SessionID, resultJSON, now, rec.ActionID)
	return err
}

func actionListTX(ctx context.Context, q queryer, goalID string, replaceSeq int, kindPrefix string) ([]*superbotActionRecord, error) {
	rows, err := q.QueryContext(ctx, `SELECT action_id FROM superbot_actions WHERE goal_id=? AND replace_seq=? ORDER BY created_at, action_id`, goalID, replaceSeq)
	if err != nil {
		return nil, err
	}
	var ids []string
	for rows.Next() {
		var id string
		if err := rows.Scan(&id); err != nil {
			rows.Close()
			return nil, err
		}
		ids = append(ids, id)
	}
	if err := rows.Err(); err != nil {
		rows.Close()
		return nil, err
	}
	rows.Close()
	var out []*superbotActionRecord
	for _, id := range ids {
		rec, err := loadActionTX(ctx, q, id)
		if err != nil {
			return nil, err
		}
		if rec == nil {
			continue
		}
		if kindPrefix != "" && !strings.HasPrefix(rec.Kind, kindPrefix) {
			continue
		}
		out = append(out, rec)
	}
	return out, nil
}

func (s *Service) listActions(goalID string, replaceSeq int) ([]*superbotActionRecord, error) {
	var out []*superbotActionRecord
	err := s.db.WithReadTx(context.Background(), func(tx *sql.Tx) error {
		var err error
		out, err = actionListTX(context.Background(), tx, goalID, replaceSeq, "")
		return err
	})
	return out, err
}

type superbotActionResult struct {
	Status        string   `json:"status,omitempty"`
	Outcome       string   `json:"outcome,omitempty"`
	ReasonCode    string   `json:"reason_code,omitempty"`
	SessionID     string   `json:"session_id,omitempty"`
	IncarnationID string   `json:"incarnation_id,omitempty"`
	State         string   `json:"state,omitempty"`
	Epoch         uint64   `json:"epoch,omitempty"`
	ModelLabel    string   `json:"model_label,omitempty"`
	ApprovalID    string   `json:"approval_id,omitempty"`
	WorktreeIDs   []string `json:"worktree_ids,omitempty"`
	LeaseID       string   `json:"lease_id,omitempty"`
	LeaseEpoch    uint64   `json:"lease_epoch,omitempty"`
	RepoID        string   `json:"repo_id,omitempty"`
	WorktreeID    string   `json:"worktree_id,omitempty"`
	CheckpointID  string   `json:"checkpoint_id,omitempty"`
	CheckpointSeq uint64   `json:"checkpoint_seq,omitempty"`
	Cleaned       bool     `json:"cleaned,omitempty"`
}

type superbotActionMeta struct {
	Kind            string `json:"kind"`
	Generation      int    `json:"generation,omitempty"`
	ReplaceSeq      int    `json:"replace_seq,omitempty"`
	TicketID        string `json:"ticket_id,omitempty"`
	AttemptID       string `json:"attempt_id,omitempty"`
	DraftRunSeq     int    `json:"draft_run_seq,omitempty"`
	SpecID          string `json:"spec_id,omitempty"`
	RepoID          string `json:"repo_id,omitempty"`
	RepoOrdinal     int    `json:"repo_ordinal,omitempty"`
	TurnOrdinal     int    `json:"turn_ordinal,omitempty"`
	LeaseID         string `json:"lease_id,omitempty"`
	ExpectedEpoch   uint64 `json:"expected_epoch,omitempty"`
	EventCursor     string `json:"event_cursor,omitempty"`
	ReleaseReason   string `json:"release_reason,omitempty"`
	TargetSessionID string `json:"target_session_id,omitempty"`
	Agent           string `json:"agent,omitempty"`
	ModelLabel      string `json:"model_label,omitempty"`
}

type superbotActionRecord struct {
	ActionID    string
	GoalID      string
	TicketID    string
	AttemptID   string
	Kind        string
	Generation  int
	ReplaceSeq  int
	State       string
	CommandID   string
	CommandType string
	NodeID      string
	SessionID   string
	Envelope    domain.CommandEnvelope
	Meta        superbotActionMeta
	Result      *superbotActionResult
	CreatedAt   int64
	UpdatedAt   int64
}

type superbotReplacement struct {
	GoalID                 string
	ReplaceSeq             int
	CommandID              string
	Status                 string
	Phase                  string
	FromAttemptID          string
	FromNodeID             string
	FromSessionID          string
	NewAttemptID           string
	NewNodeID              string
	NewAgent               string
	NewModelLabel          string
	NewSessionID           string
	WorkspaceResolutionRef string
	NewLeaseRefs           []string
	NewCheckpointRefs      []string
	ApprovalID             string
	FailureCode            string
	CreatedAt              int64
	UpdatedAt              int64
}

func loadReplacementTX(ctx context.Context, q queryer, goalID string, seq int) (*superbotReplacement, error) {
	var (
		r                 superbotReplacement
		leaseJSON, cpJSON string
	)
	err := q.QueryRowContext(ctx, `SELECT goal_id, replace_seq, command_id, status, phase, from_attempt_id, from_node_id, from_session_id,
		new_attempt_id, new_node_id, new_agent, new_model_label, new_session_id, workspace_resolution_ref,
		new_lease_refs_json, new_checkpoint_refs_json, approval_id, failure_code, created_at, updated_at
		FROM superbot_replacements WHERE goal_id=? AND replace_seq=?`, goalID, seq).Scan(
		&r.GoalID, &r.ReplaceSeq, &r.CommandID, &r.Status, &r.Phase, &r.FromAttemptID, &r.FromNodeID, &r.FromSessionID,
		&r.NewAttemptID, &r.NewNodeID, &r.NewAgent, &r.NewModelLabel, &r.NewSessionID, &r.WorkspaceResolutionRef,
		&leaseJSON, &cpJSON, &r.ApprovalID, &r.FailureCode, &r.CreatedAt, &r.UpdatedAt)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	r.ReplaceSeq = seq
	_ = json.Unmarshal([]byte(leaseJSON), &r.NewLeaseRefs)
	_ = json.Unmarshal([]byte(cpJSON), &r.NewCheckpointRefs)
	if r.NewLeaseRefs == nil {
		r.NewLeaseRefs = []string{}
	}
	if r.NewCheckpointRefs == nil {
		r.NewCheckpointRefs = []string{}
	}
	return &r, nil
}

func loadInProgressReplacementTX(ctx context.Context, q queryer, goalID string) (*superbotReplacement, error) {
	var seq int
	err := q.QueryRowContext(ctx, `SELECT replace_seq FROM superbot_replacements WHERE goal_id=? AND status=? LIMIT 1`, goalID, superbot.ReplacementStatusInProgress).Scan(&seq)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	return loadReplacementTX(ctx, q, goalID, seq)
}

func loadLatestReplacementTX(ctx context.Context, q queryer, goalID string, seq int) (*superbotReplacement, error) {
	return loadReplacementTX(ctx, q, goalID, seq)
}

func insertReplacementTX(ctx context.Context, tx *sql.Tx, r *superbotReplacement, now int64) error {
	leaseJSON, _ := json.Marshal(r.NewLeaseRefs)
	cpJSON, _ := json.Marshal(r.NewCheckpointRefs)
	_, err := tx.ExecContext(ctx, `INSERT INTO superbot_replacements(goal_id, replace_seq, command_id, status, phase, from_attempt_id, from_node_id, from_session_id,
		new_attempt_id, new_node_id, new_agent, new_model_label, new_session_id, workspace_resolution_ref,
		new_lease_refs_json, new_checkpoint_refs_json, approval_id, failure_code, created_at, updated_at)
		VALUES(?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?)`,
		r.GoalID, r.ReplaceSeq, r.CommandID, r.Status, r.Phase, r.FromAttemptID, r.FromNodeID, r.FromSessionID,
		r.NewAttemptID, r.NewNodeID, r.NewAgent, r.NewModelLabel, r.NewSessionID, r.WorkspaceResolutionRef,
		string(leaseJSON), string(cpJSON), r.ApprovalID, r.FailureCode, r.CreatedAt, r.UpdatedAt)
	return err
}

func saveReplacementTX(ctx context.Context, tx *sql.Tx, r *superbotReplacement, now int64) error {
	leaseJSON, _ := json.Marshal(r.NewLeaseRefs)
	cpJSON, _ := json.Marshal(r.NewCheckpointRefs)
	_, err := tx.ExecContext(ctx, `UPDATE superbot_replacements SET status=?, phase=?, new_session_id=?, workspace_resolution_ref=?,
		new_lease_refs_json=?, new_checkpoint_refs_json=?, approval_id=?, failure_code=?, updated_at=? WHERE goal_id=? AND replace_seq=?`,
		r.Status, r.Phase, r.NewSessionID, r.WorkspaceResolutionRef, string(leaseJSON), string(cpJSON), r.ApprovalID, r.FailureCode, now, r.GoalID, r.ReplaceSeq)
	return err
}

func loadMessagesTX(ctx context.Context, q queryer, goalID string) ([]superbot.Message, error) {
	rows, err := q.QueryContext(ctx, `SELECT body_json FROM superbot_messages WHERE goal_id=? ORDER BY seq`, goalID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []superbot.Message
	for rows.Next() {
		var body string
		if err := rows.Scan(&body); err != nil {
			return nil, err
		}
		var m superbot.Message
		if err := json.Unmarshal([]byte(body), &m); err != nil {
			continue
		}
		out = append(out, m)
	}
	return out, rows.Err()
}

func truncateLabel(s string, maxRunes int) string {
	s = strings.TrimSpace(strings.ReplaceAll(s, "\n", " "))
	if utf8.RuneCountInString(s) <= maxRunes {
		return s
	}
	r := []rune(s)
	return string(r[:maxRunes]) + "…"
}

// appendSuperbotMessageTx deduplicates by (goal_id, emission_key), assigns the
// next persistent seq and deterministic event_id, and allocates no seq on replay.
func appendSuperbotMessageTx(ctx context.Context, tx *sql.Tx, rec *superbotGoalRecord, spaceLabel string, kind, reasonCode, ticketID, evidenceRef, emissionExtra string, now int64) (*superbot.Message, bool, error) {
	emissionKey := superbotEmissionKey(kind, rec, ticketID, emissionExtra)
	var existingBody string
	err := tx.QueryRowContext(ctx, `SELECT body_json FROM superbot_messages WHERE goal_id=? AND emission_key=?`, rec.Goal.GoalID, emissionKey).Scan(&existingBody)
	if err == nil {
		var m superbot.Message
		if uerr := json.Unmarshal([]byte(existingBody), &m); uerr != nil {
			return nil, false, domain.Err(domain.CodeInternal)
		}
		return &m, false, nil
	}
	if !errors.Is(err, sql.ErrNoRows) {
		return nil, false, err
	}
	seq := rec.Goal.MessageSeq + 1
	eventID := superbot.MessageEventID(rec.Goal.GoalID, kind, reasonCode, seq)
	label := superbotMessageLabel(rec)
	stateHint, nextAction := superbotMessageHint(kind, rec, reasonCode)
	m := superbot.Message{
		EventID: eventID, EventType: superbot.EventTypeMessage, GoalID: rec.Goal.GoalID,
		TicketID: ticketID, Category: superbot.ReminderCategory(kind), ReminderKind: kind,
		Seq: seq, EmissionKey: emissionKey, ObjectKind: "目标", ObjectLabel: label,
		StateHint: stateHint, NextAction: nextAction, ReasonCode: reasonCode,
		EvidenceRef: evidenceRef, SpaceLabel: spaceLabel, OccurredAt: now, CreatedAt: now,
	}
	if rec.Goal.TicketID != "" && m.TicketID == "" {
		m.TicketID = rec.Goal.TicketID
	}
	body, err := json.Marshal(m)
	if err != nil {
		return nil, false, err
	}
	if _, err := tx.ExecContext(ctx, `INSERT INTO superbot_messages(event_id, goal_id, ticket_id, reminder_kind, reason_code, seq, emission_key, body_json, created_at)
		VALUES(?,?,?,?,?,?,?,?,?)`, m.EventID, m.GoalID, m.TicketID, m.ReminderKind, m.ReasonCode, m.Seq, m.EmissionKey, string(body), now); err != nil {
		return nil, false, err
	}
	rec.Goal.MessageSeq = seq
	goalBody, err := json.Marshal(rec)
	if err != nil {
		return nil, false, err
	}
	if _, err := tx.ExecContext(ctx, `UPDATE superbot_goals SET message_seq=?, body_json=? WHERE goal_id=?`, seq, string(goalBody), rec.Goal.GoalID); err != nil {
		return nil, false, err
	}
	return &m, true, nil
}

func superbotEmissionKey(kind string, rec *superbotGoalRecord, ticketID, extra string) string {
	switch kind {
	case superbot.ReminderDraftReady:
		return "draft_ready:" + intStr(rec.Goal.DraftRunSeq)
	case superbot.ReminderGoalPaused:
		return "goal_paused:" + uintStr(rec.Goal.Version)
	case superbot.ReminderTicketCreated:
		return "ticket_created:" + ticketID
	case superbot.ReminderSessionStarted:
		return "session_started:" + rec.Goal.AttemptID + ":g" + intStr(rec.Generation)
	case superbot.ReminderApprovalRequired:
		return "approval_required:" + extra
	case superbot.ReminderSessionReplaced:
		return "session_replaced:" + intStr(rec.Goal.ReplaceSeq)
	case superbot.ReminderReplaceFailed:
		return "replace_failed:" + intStr(rec.Goal.ReplaceSeq)
	}
	return kind + ":" + extra
}

func superbotMessageLabel(rec *superbotGoalRecord) string {
	if rec.Goal.Draft != nil && strings.TrimSpace(rec.Goal.Draft.Title) != "" {
		return truncateLabel(rec.Goal.Draft.Title, 48)
	}
	if strings.TrimSpace(rec.Goal.Request.Title) != "" {
		return truncateLabel(rec.Goal.Request.Title, 48)
	}
	if strings.TrimSpace(rec.Goal.RawGoal) != "" {
		return truncateLabel(rec.Goal.RawGoal, 48)
	}
	return "目标"
}

func superbotMessageHint(kind string, rec *superbotGoalRecord, reasonCode string) (string, string) {
	switch kind {
	case superbot.ReminderDraftReady:
		return "草案已就绪，等待确认", "确认草案"
	case superbot.ReminderTicketCreated:
		return "目标已创建，正在启动", "查看进展"
	case superbot.ReminderSessionStarted:
		return "会话进行中", "查看会话进展"
	case superbot.ReminderApprovalRequired:
		return "等待审批", "处理审批"
	case superbot.ReminderSessionReplaced:
		return "会话已替换", "查看会话进展"
	case superbot.ReminderReplaceFailed:
		if reasonCode != "" {
			rt := superbot.ReasonTextFor(reasonCode)
			return "替换失败：" + rt.Label, rt.NextAction.Label
		}
		return "替换会话失败，原状态保留", "重试替换会话"
	case superbot.ReminderGoalPaused:
		if reasonCode != "" {
			rt := superbot.ReasonTextFor(reasonCode)
			return "已暂停：" + rt.Label, rt.NextAction.Label
		}
		return "已暂停", "重试"
	}
	return superbot.StateTextFor(rec.Goal.State).Label, "查看进展"
}

func intStr(n int) string {
	if n == 0 {
		return "0"
	}
	neg := n < 0
	if neg {
		n = -n
	}
	var buf [24]byte
	i := len(buf)
	for n > 0 {
		i--
		buf[i] = byte('0' + n%10)
		n /= 10
	}
	if neg {
		i--
		buf[i] = '-'
	}
	return string(buf[i:])
}

func uintStr(n uint64) string {
	if n == 0 {
		return "0"
	}
	var buf [24]byte
	i := len(buf)
	for n > 0 {
		i--
		buf[i] = byte('0' + n%10)
		n /= 10
	}
	return string(buf[i:])
}
