package runtime

import (
	"context"
	"database/sql"
	"encoding/json"
	"sort"

	"github.com/lemonade-app/lemonade/internal/adapter"
	"github.com/lemonade-app/lemonade/internal/domain"
	"github.com/lemonade-app/lemonade/internal/eventstore"
)

const (
	EventSessionIncarnationCreated = "session.incarnation.created"
	EventSessionStateChanged       = "session.state.changed"
	EventMessageUser               = "message.user"
	EventMessageAssistantCompleted = "message.assistant.completed"
	EventApprovalRequested         = "approval.requested"
	EventApprovalResolved          = "approval.resolved"
	EventToolStarted               = "tool.started"
	EventToolCompleted             = "tool.completed"
	EventCommandAccepted           = "command.accepted"
	EventCommandRejected           = "command.rejected"
	EventCommandCompleted          = "command.completed"

	EventWorkspaceBindingVerified        = "workspace.binding.verified"
	EventWorkspaceBindingDriftDetected   = "workspace.binding.drift_detected"
	EventWorkspaceBindingStaleMarked     = "workspace.binding.stale_marked"
	EventWorkspaceBindingRebindAccepted  = "workspace.binding.rebind.accepted"
	EventWorkspaceBindingRebindCompleted = "workspace.binding.rebind.completed"
	EventWorkspaceBindingRebindFailed    = "workspace.binding.rebind.failed"
	EventWorkspaceBindingForked          = "workspace.binding.forked"
)

type sessionRecord struct {
	SessionID             string
	Adapter               string
	NativeSessionRef      string
	CurrentIncarnationID  string
	ControlEpoch          uint64
	AdapterConfig         []byte
	ObservedSource        string
	ModelLabel            string
	CreatedAt             int64
	UpdatedAt             int64
	WorkspaceBinding      *domain.WorkspaceBinding
	RequestedWorkspaceRef *domain.WorkspaceRef
	ExecutionWorkspaceRef *domain.WorkspaceRef
}

type incarnationRecord struct {
	IncarnationID    string
	SessionID        string
	Adapter          string
	NativeSessionRef string
	State            string
	Capabilities     []string
	CreatedEpoch     uint64
	StartedAt        int64
	EndedAt          int64
	CreatedAt        int64
	UpdatedAt        int64
}

func loadSessionQ(ctx context.Context, q interface {
	QueryRowContext(ctx context.Context, query string, args ...any) *sql.Row
}, sessionID string) (*sessionRecord, error) {
	var s sessionRecord
	var cfg []byte
	var bindingRaw, requestedRaw, executionRaw []byte
	err := q.QueryRowContext(ctx, `SELECT session_id, adapter, native_session_ref, current_incarnation_id, control_epoch, adapter_config, observed_source, model_label, created_at, updated_at, workspace_binding, workspace_requested_ref, workspace_execution_ref FROM sessions WHERE session_id = ?`, sessionID).
		Scan(&s.SessionID, &s.Adapter, &s.NativeSessionRef, &s.CurrentIncarnationID, &s.ControlEpoch, &cfg, &s.ObservedSource, &s.ModelLabel, &s.CreatedAt, &s.UpdatedAt, &bindingRaw, &requestedRaw, &executionRaw)
	if err == sql.ErrNoRows {
		return nil, nil
	}
	if err != nil {
		return nil, domain.Err(domain.CodeInternal)
	}
	s.AdapterConfig = cfg
	if len(bindingRaw) > 0 {
		binding, err := domain.DecodeWorkspaceBinding(bindingRaw)
		if err != nil {
			return nil, err
		}
		s.WorkspaceBinding = &binding
	}
	if len(requestedRaw) > 0 {
		ref, err := domain.DecodeWorkspaceRef(requestedRaw)
		if err != nil {
			return nil, err
		}
		s.RequestedWorkspaceRef = &ref
	}
	if len(executionRaw) > 0 {
		ref, err := domain.DecodeWorkspaceRef(executionRaw)
		if err != nil {
			return nil, err
		}
		s.ExecutionWorkspaceRef = &ref
	}
	return &s, nil
}

func loadIncarnationQ(ctx context.Context, q interface {
	QueryRowContext(ctx context.Context, query string, args ...any) *sql.Row
}, incarnationID string) (*incarnationRecord, error) {
	var inc incarnationRecord
	var capsJSON string
	err := q.QueryRowContext(ctx, `SELECT incarnation_id, session_id, adapter, native_session_ref, state, capabilities, created_epoch, started_at, ended_at, created_at, updated_at FROM session_incarnations WHERE incarnation_id = ?`, incarnationID).
		Scan(&inc.IncarnationID, &inc.SessionID, &inc.Adapter, &inc.NativeSessionRef, &inc.State, &capsJSON, &inc.CreatedEpoch, &inc.StartedAt, &inc.EndedAt, &inc.CreatedAt, &inc.UpdatedAt)
	if err == sql.ErrNoRows {
		return nil, nil
	}
	if err != nil {
		return nil, domain.Err(domain.CodeInternal)
	}
	if err := decodeCapabilities(capsJSON, &inc.Capabilities); err != nil {
		return nil, err
	}
	return &inc, nil
}

func decodeCapabilities(raw string, dst *[]string) error {
	if err := json.Unmarshal([]byte(raw), dst); err != nil {
		return domain.Err(domain.CodeInternal)
	}
	return nil
}

func (n *Node) loadCurrentSession(ctx context.Context, q interface {
	QueryRowContext(ctx context.Context, query string, args ...any) *sql.Row
}, sessionID string) (*sessionRecord, *incarnationRecord, error) {
	sess, err := loadSessionQ(ctx, q, sessionID)
	if err != nil || sess == nil {
		return nil, nil, err
	}
	inc, err := loadIncarnationQ(ctx, q, sess.CurrentIncarnationID)
	if err != nil {
		return nil, nil, err
	}
	if inc == nil {
		return nil, nil, domain.Err(domain.CodeInternal)
	}
	return sess, inc, nil
}

func (n *Node) sessionView(sess *sessionRecord, inc *incarnationRecord) *SessionView {
	if sess == nil {
		return nil
	}
	v := &SessionView{
		SessionID:        sess.SessionID,
		Adapter:          sess.Adapter,
		NativeSessionRef: sess.NativeSessionRef,
		IncarnationID:    sess.CurrentIncarnationID,
		Epoch:            sess.ControlEpoch,
		ObservedSource:   sess.ObservedSource,
		ModelLabel:       sess.ModelLabel,
		CreatedAt:        sess.CreatedAt,
		UpdatedAt:        sess.UpdatedAt,
	}
	if inc != nil {
		v.IncarnationID = inc.IncarnationID
		v.State = inc.State
		v.Capabilities = append([]string(nil), inc.Capabilities...)
	}
	n.applyDriverMetadata(v, sess.Adapter)
	return v
}

func (n *Node) applyDriverMetadata(v *SessionView, adapterName string) {
	if v == nil || n == nil {
		return
	}
	drv, ok := n.adapterByName(adapterName).(adapter.Driver)
	if !ok {
		return
	}
	desc := drv.Descriptor()
	v.DriverID = desc.DriverID
	v.ControlMode = string(desc.ControlMode)
	v.Degraded = desc.Degraded
	v.Restrictions = append([]string(nil), desc.Restrictions...)
	v.CapabilitySources = []adapter.CapabilitySource{{Source: "manifest", Capabilities: append([]string(nil), desc.StaticCapabilityIDs...)}}
	if len(v.Capabilities) > 0 {
		v.CapabilitySources = append(v.CapabilitySources, adapter.CapabilitySource{Source: "effective", Capabilities: append([]string(nil), v.Capabilities...)})
	}
}

func effectiveDriverCapabilities(ad adapter.Adapter, caps adapter.Capabilities) adapter.Capabilities {
	if drv, ok := ad.(adapter.Driver); ok {
		return caps.Intersect(drv.Descriptor().StaticCapabilities)
	}
	return caps
}

func approvalView(r *approvalRow) ApprovalView {
	return ApprovalView{
		ApprovalID:       r.ApprovalID,
		SessionID:        r.SessionID,
		IncarnationID:    r.IncarnationID,
		Epoch:            r.ControlEpoch,
		ToolCallID:       r.ToolCallID,
		ActionKind:       r.ActionKind,
		ActionSummary:    r.ActionSummary,
		Status:           r.Status,
		ExpiresAt:        r.ExpiresAt,
		AllowedDecisions: append([]string(nil), r.AllowedDecisions...),
		CreatedAt:        r.CreatedAt,
		ResolvedAt:       r.ResolvedAt,
	}
}

type eventPayload struct {
	SessionID           string   `json:"session_id,omitempty"`
	IncarnationID       string   `json:"incarnation_id,omitempty"`
	CommandID           string   `json:"command_id,omitempty"`
	Type                string   `json:"type,omitempty"`
	Outcome             string   `json:"outcome,omitempty"`
	ReasonCode          string   `json:"reason_code,omitempty"`
	ApprovalID          string   `json:"approval_id,omitempty"`
	ExecutionID         string   `json:"execution_id,omitempty"`
	From                string   `json:"from,omitempty"`
	To                  string   `json:"to,omitempty"`
	State               string   `json:"state,omitempty"`
	Epoch               uint64   `json:"epoch,omitempty"`
	Adapter             string   `json:"adapter,omitempty"`
	NativeSessionRef    string   `json:"native_session_ref,omitempty"`
	Capabilities        []string `json:"capabilities,omitempty"`
	Text                string   `json:"text,omitempty"`
	Assistant           string   `json:"assistant,omitempty"`
	ToolCallID          string   `json:"tool_call_id,omitempty"`
	ActionKind          string   `json:"action_kind,omitempty"`
	ActionSummary       string   `json:"action_summary,omitempty"`
	StreamID            string   `json:"stream_id,omitempty"`
	Status              string   `json:"status,omitempty"`
	ExecutionStatus     string   `json:"execution_status,omitempty"`
	ResultCode          string   `json:"result_code,omitempty"`
	Output              string   `json:"output,omitempty"`
	Executed            *bool    `json:"executed,omitempty"`
	ObservedSource      string   `json:"observed_source,omitempty"`
	ModelLabel          string   `json:"model_label,omitempty"`
	Model               string   `json:"model,omitempty"`
	WorkspaceBindingID  string   `json:"workspace_binding_id,omitempty"`
	WorkspaceGeneration uint64   `json:"workspace_generation,omitempty"`
	WorkspaceLeaseEpoch uint64   `json:"workspace_lease_epoch,omitempty"`
	WorkspaceStatus     string   `json:"workspace_status,omitempty"`
	LastConfirmedAt     string   `json:"last_confirmed_at,omitempty"`
	DriftReasons        []string `json:"drift_reasons,omitempty"`
	RebindCount         uint32   `json:"rebind_count,omitempty"`
	Reason              string   `json:"reason,omitempty"`
	TargetSessionID     string   `json:"target_session_id,omitempty"`
}

func appendEvent(ctx context.Context, ap *eventstore.Appender, streamID, eventType, visibility string, now int64,
	actorKind, actorID, causation, adapterName, adapterVersion, nativeRef string, payload any) (eventstore.Event, error) {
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

func (n *Node) transitionTx(ctx context.Context, tx *sql.Tx, ap *eventstore.Appender, sess *sessionRecord, inc *incarnationRecord,
	to string, epoch uint64, now int64, causation, actorKind, actorID string) error {
	from := inc.State
	if from == "" || !domain.CanIncarnationTransition(from, to) {
		return domain.Err(domain.CodeInvalidState)
	}
	endedAt := int64(0)
	if domain.IsTerminalIncarnation(to) {
		endedAt = now
	}
	res, err := tx.ExecContext(ctx, `UPDATE session_incarnations SET state = ?, updated_at = ?, ended_at = CASE WHEN ? > 0 THEN ? ELSE ended_at END
		WHERE incarnation_id = ? AND session_id = ? AND state = ?`, to, now, endedAt, endedAt, inc.IncarnationID, sess.SessionID, from)
	if err != nil {
		return domain.Err(domain.CodeInternal)
	}
	if rows, _ := res.RowsAffected(); rows != 1 {
		return domain.Err(domain.CodeInvalidState)
	}
	if _, err := tx.ExecContext(ctx, `UPDATE sessions SET updated_at = ? WHERE session_id = ?`, now, sess.SessionID); err != nil {
		return domain.Err(domain.CodeInternal)
	}
	inc.State = to
	inc.UpdatedAt = now
	inc.EndedAt = endedAt
	sess.UpdatedAt = now
	if actorKind == "" {
		actorKind = "system"
	}
	if actorID == "" {
		actorID = "daemon"
	}
	_, err = appendEvent(ctx, ap, sess.SessionID, EventSessionStateChanged, eventstore.VisibilityMetadata, now,
		actorKind, actorID, causation, sess.Adapter, n.adapterVersion(sess.Adapter), sess.NativeSessionRef,
		eventPayload{SessionID: sess.SessionID, IncarnationID: inc.IncarnationID, From: from, To: to, Epoch: epoch})
	return err
}

func (n *Node) insertIncarnationTx(ctx context.Context, tx *sql.Tx, sess *sessionRecord, incarnationID string, epoch uint64, now int64, caps []string) (*incarnationRecord, error) {
	if caps == nil {
		caps = []string{}
	}
	capsJSON, _ := json.Marshal(caps)
	if _, err := tx.ExecContext(ctx, `INSERT INTO session_incarnations(
		incarnation_id, session_id, adapter, native_session_ref, state, capabilities, created_epoch, started_at, ended_at, created_at, updated_at
	) VALUES(?,?,?,?,?,?,?,?,0,?,?)`,
		incarnationID, sess.SessionID, sess.Adapter, sess.NativeSessionRef, domain.IncarnationCreated, string(capsJSON), epoch, now, now, now); err != nil {
		return nil, domain.Err(domain.CodeInternal)
	}
	return &incarnationRecord{
		IncarnationID:    incarnationID,
		SessionID:        sess.SessionID,
		Adapter:          sess.Adapter,
		NativeSessionRef: sess.NativeSessionRef,
		State:            domain.IncarnationCreated,
		Capabilities:     caps,
		CreatedEpoch:     epoch,
		StartedAt:        now,
		CreatedAt:        now,
		UpdatedAt:        now,
	}, nil
}

func (n *Node) nodeStreamID() string { return "node:" + n.cfg.NodeID }

func (n *Node) adapterByName(name string) adapter.Adapter {
	if name == adapter.NameFake {
		return n.fake
	}
	if n.adapters == nil {
		return nil
	}
	return n.adapters[name]
}

func (n *Node) adapterVersion(name string) string {
	if name == "" || name == adapter.NameFake {
		return adapter.VersionFake
	}
	if ad := n.adapterByName(name); ad != nil {
		if v := ad.Version(); v != "" {
			return v
		}
	}
	return "1.0.0"
}

func (n *Node) adapterList() []adapter.Adapter {
	names := make([]string, 0, len(n.adapters))
	for name := range n.adapters {
		names = append(names, name)
	}
	sort.Strings(names)
	out := make([]adapter.Adapter, 0, len(names))
	for _, name := range names {
		out = append(out, n.adapters[name])
	}
	return out
}

func eventView(ev eventstore.Event) *EventView {
	return &EventView{
		SchemaVersion:   ev.SchemaVersion,
		EventID:         ev.EventID,
		StreamID:        ev.StreamID,
		Seq:             ev.Seq,
		Type:            ev.Type,
		OccurredAt:      ev.OccurredAt,
		ActorKind:       ev.ActorKind,
		ActorID:         ev.ActorID,
		CausationID:     ev.CausationID,
		AdapterName:     ev.AdapterName,
		AdapterVersion:  ev.AdapterVersion,
		NativeSessionID: ev.NativeSessionID,
		NativeCursor:    ev.NativeCursor,
		Visibility:      ev.Visibility,
		Payload:         append([]byte(nil), ev.Payload...),
		PayloadSHA256:   append([]byte(nil), ev.PayloadSHA256...),
		ContentRef:      ev.ContentRef,
	}
}

type approvalRow struct {
	ApprovalID       string
	SessionID        string
	IncarnationID    string
	ControlEpoch     uint64
	ToolCallID       string
	ActionKind       string
	ActionSummary    string
	Status           string
	ExpiresAt        int64
	AllowedDecisions []string
	CreatedAt        int64
	ResolvedAt       int64
}
