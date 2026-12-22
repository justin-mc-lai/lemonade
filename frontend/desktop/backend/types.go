// Package desktop owns only user-facing view models for the workbench.
// It never imports Wails, React, protocol packages, or network transports.
package desktop

import "time"

// Status is the single shared dictionary for desktop and future mobile views.
// The string value is the contract exposed to TypeScript and the HTTP API.
type Status string

const (
	StatusLoading     Status = "loading"
	StatusEmpty       Status = "empty"
	StatusOffline     Status = "offline"
	StatusInProgress  Status = "in_progress"
	StatusSuccess     Status = "success"
	StatusFailure     Status = "failure"
	StatusStale       Status = "stale"
	StatusUnsupported Status = "unsupported"
)

// StatusText is the single source of user-facing status copy and icon state.
// Icons are names, not colors, so color is never the only signal.
type StatusText struct {
	Status  Status `json:"status"`
	Label   string `json:"label"`
	Icon    string `json:"icon"`
	Meaning string `json:"meaning"`
}

var statusDictionary = []StatusText{
	{StatusLoading, "正在加载", "spinner", "正在读取最新信息"},
	{StatusEmpty, "暂无内容", "inbox", "当前还没有可显示的内容"},
	{StatusOffline, "连接中断", "cloud-off", "暂时无法连接，已保留上次内容"},
	{StatusInProgress, "正在处理", "clock", "已提交，正在等待设备确认"},
	{StatusSuccess, "已完成", "check", "设备已确认完成"},
	{StatusFailure, "未完成", "alert", "操作没有成功，保留了上次内容"},
	{StatusStale, "信息可能过期", "history", "正在显示上次保留的内容"},
	{StatusUnsupported, "暂不支持", "info", "当前会话或设备不支持此操作"},
}

func StatusDictionary() []StatusText {
	out := make([]StatusText, len(statusDictionary))
	copy(out, statusDictionary)
	return out
}

func statusText(s Status) StatusText {
	for _, t := range statusDictionary {
		if t.Status == s {
			return t
		}
	}
	return StatusText{Status: s, Label: string(s), Icon: "info", Meaning: ""}
}

// Connection is the last known user-visible path. Internal endpoint kinds are
// deliberately mapped here; raw kinds stay in Diagnostics only.
type Connection string

const (
	ConnectionLAN     Connection = "lan"
	ConnectionRelay   Connection = "relay"
	ConnectionOffline Connection = "offline"
	ConnectionUnknown Connection = "unknown"
)

// NextAction is the only primary action on a screen.
type NextAction struct {
	ID         string `json:"id"`
	Kind       string `json:"kind"`
	Label      string `json:"label"`
	Target     string `json:"target"`
	Enabled    bool   `json:"enabled"`
	ReasonCode string `json:"-"`
}

// SessionNotice explains that one Agent's observed sessions could not be read.
// It never carries a raw reason code.
type SessionNotice struct {
	Agent string `json:"agent"`
	Text  string `json:"text"`
}

// WorkbenchView is the read-only first screen. Model keys and secrets never
// enter this type.
type WorkbenchView struct {
	GeneratedAt    string               `json:"generated_at"`
	Freshness      Status               `json:"freshness"`
	LastObservedAt string               `json:"last_observed_at,omitempty"`
	Goal           string               `json:"goal"`
	Progress       string               `json:"progress"`
	Risk           string               `json:"risk"`
	NextAction     NextAction           `json:"next_action"`
	Nodes          []NodeView           `json:"nodes"`
	Status         StatusText           `json:"status"`
	SessionNotices []SessionNotice      `json:"session_notices"`
	ScheduleState  Status               `json:"schedule_state,omitempty"`
	ScheduleNote   string               `json:"schedule_note,omitempty"`
	Diagnostics    Diagnostics          `json:"diagnostics,omitempty"`
	NextCursor     string               `json:"next_cursor,omitempty"`
	HasMore        bool                 `json:"has_more"`
	PageLimit      int                  `json:"page_limit,omitempty"`
	SnapshotSeq    string               `json:"snapshot_seq,omitempty"`
	Bots           []BotView            `json:"bots"`
	WorkspaceViews []WorkspaceGroupView `json:"workspace_views"`
	Schedule       ScheduleView         `json:"schedule"`
}

// NodeView is a machine in the current Space.
type NodeView struct {
	DisplayName string        `json:"display_name"`
	Connection  Connection    `json:"connection"`
	LastSeen    string        `json:"last_seen"`
	Reachable   bool          `json:"reachable"`
	Agents      []AgentView   `json:"agents"`
	Sessions    []SessionView `json:"sessions"`
	NodeID      string        `json:"-"`
}

// ModelOption is one real model ID reported by the node probe. ID is the value
// passed back to the adapter; DisplayName is display-only.
type ModelOption struct {
	ID          string `json:"id"`
	DisplayName string `json:"display_name"`
	IsDefault   bool   `json:"is_default"`
}

// AgentView lists what a machine reports. ModelLabels are labels only.
type AgentView struct {
	Name              string        `json:"name"`
	Version           string        `json:"version,omitempty"`
	Installed         bool          `json:"installed"`
	Available         bool          `json:"available"`
	Availability      string        `json:"availability,omitempty"`
	Status            Status        `json:"status"`
	ModelLabels       []string      `json:"model_labels"`
	Models            []ModelOption `json:"models"`
	ModelSelection    string        `json:"model_selection,omitempty"`
	Capabilities      []string      `json:"capabilities"`
	Restrictions      []string      `json:"restrictions,omitempty"`
	UnavailableReason string        `json:"unavailable_reason,omitempty"`
}

// SessionView describes a session without raw paths or terminal content.
// Location fields are safe summaries projected from the node's authoritative
// workspace binding; no native path or internal identifier is carried here.
type SessionView struct {
	SessionID               string                `json:"session_id"`
	DetailKey               string                `json:"detail_key,omitempty"`
	Adapter                 string                `json:"adapter"`
	ModelLabel              string                `json:"model_label"`
	State                   string                `json:"state"`
	Capabilities            []string              `json:"capabilities"`
	IsObserved              bool                  `json:"is_observed"`
	ReadOnly                bool                  `json:"read_only"`
	Title                   string                `json:"title"`
	Summary                 string                `json:"summary"`
	EventCount              int                   `json:"event_count"`
	RestoreSupported        bool                  `json:"restore_supported"`
	NodeID                  string                `json:"-"`
	UpdatedAt               string                `json:"updated_at"`
	CapabilityNotes         []string              `json:"capability_notes,omitempty"`
	SessionKind             string                `json:"session_kind"`
	SelectedWorkspace       string                `json:"selected_workspace,omitempty"`
	ActualExecutionLocation string                `json:"actual_execution_location,omitempty"`
	WorkspaceBinding        WorkspaceBindingView  `json:"workspace_binding"`
	Reason                  string                `json:"reason,omitempty"`
	LastConfirmedAt         string                `json:"last_confirmed_at,omitempty"`
	InternalVersion         uint64                `json:"internal_version,omitempty"`
	OccupancyEpoch          uint64                `json:"occupancy_epoch,omitempty"`
	DriftReasons            []string              `json:"drift_reasons,omitempty"`
	ExecutionLocation       ExecutionLocationView `json:"execution_location"`
	WritePaused             bool                  `json:"write_paused"`
	WritePausedReason       string                `json:"write_paused_reason,omitempty"`
	CanTakeover             bool                  `json:"can_takeover"`
	CanRebind               bool                  `json:"can_rebind"`
	CanFork                 bool                  `json:"can_fork"`
	Sticky                  bool                  `json:"sticky"`
	Effort                  string                `json:"effort,omitempty"`
	PermissionMode          string                `json:"permission_mode,omitempty"`
	Skills                  []string              `json:"skills,omitempty"`
	BotWorkspaces           []string              `json:"workspaces,omitempty"`
	SessionScope            []string              `json:"session_scope,omitempty"`
	FollowedTickets         []string              `json:"followed_tickets,omitempty"`
	BotName                 string                `json:"bot_name,omitempty"`
}

// WorkspaceBindingView is the user-readable three-state projection of the
// node's binding. Status is one of aligned, isolated or stale.
type WorkspaceBindingView struct {
	Status          string   `json:"status"`
	StatusLabel     string   `json:"status_label,omitempty"`
	Reason          string   `json:"reason,omitempty"`
	LastConfirmedAt string   `json:"last_confirmed_at,omitempty"`
	InternalVersion uint64   `json:"internal_version,omitempty"`
	OccupancyEpoch  uint64   `json:"occupancy_epoch,omitempty"`
	DriftReasons    []string `json:"drift_reasons,omitempty"`
}

// ExecutionLocationView carries only safe, redacted location summaries.
type ExecutionLocationView struct {
	Repo             string `json:"repo,omitempty"`
	Branch           string `json:"branch,omitempty"`
	Base             string `json:"base,omitempty"`
	DiffSummary      string `json:"diff_summary,omitempty"`
	RedactedLocation string `json:"redacted_location,omitempty"`
}

// BotView is the right-hand context for a bot conversation. It is built from
// authoritative bot sessions and never invents a model or agent.
type BotView struct {
	Name            string   `json:"name"`
	Kind            string   `json:"kind"`
	Agent           string   `json:"agent,omitempty"`
	Model           string   `json:"model,omitempty"`
	Effort          string   `json:"effort,omitempty"`
	Skills          []string `json:"skills"`
	Workspaces      []string `json:"workspaces"`
	SessionScope    []string `json:"session_scope"`
	FollowedTickets []string `json:"followed_tickets"`
	ReadOnly        bool     `json:"read_only"`
	Status          Status   `json:"status"`
	Note            string   `json:"note,omitempty"`
}

// WorkspaceGroupView groups sessions by effective execution location. Sticky
// and bot sessions are listed in their own groups, never under a location.
type WorkspaceGroupView struct {
	ID          string        `json:"id"`
	Label       string        `json:"label"`
	Kind        string        `json:"kind"`
	Repo        string        `json:"repo,omitempty"`
	Branch      string        `json:"branch,omitempty"`
	Status      string        `json:"status,omitempty"`
	StatusLabel string        `json:"status_label,omitempty"`
	Sessions    []SessionView `json:"sessions"`
}

// ScheduleView is a read-only list. No create, trigger or scheduling control
// is declared until a signed Schedule/Run backend exists.
type ScheduleView struct {
	Available bool               `json:"available"`
	Items     []ScheduleItemView `json:"items"`
	Note      string             `json:"note,omitempty"`
	Status    Status             `json:"status,omitempty"`
}

type ScheduleItemView struct {
	Label string `json:"label"`
	Mode  string `json:"mode,omitempty"`
	State string `json:"state,omitempty"`
}

// RiskActionView is the confirmation contract for one dangerous action.
type RiskActionView struct {
	ID                   string `json:"id"`
	Kind                 string `json:"kind"`
	Label                string `json:"label"`
	Impact               string `json:"impact"`
	Consequence          string `json:"consequence"`
	Reversible           bool   `json:"reversible"`
	ConfirmTokenRequired bool   `json:"confirm_token_required"`
	Enabled              bool   `json:"enabled"`
	Reason               string `json:"reason,omitempty"`
}

// ExecutorCandidateView is one safe choice from the authoritative executor
// object. Internal node, driver and protocol fields are never present.
type ExecutorCandidateView struct {
	Label   string `json:"label"`
	Agent   string `json:"agent"`
	Model   string `json:"model"`
	Machine string `json:"machine"`
	Current bool   `json:"current"`
}

// SessionDetailView is loaded on demand for one session.
type SessionDetailView struct {
	Session         SessionView          `json:"session"`
	Terminal        TerminalView         `json:"terminal"`
	FileTree        []FileEntry          `json:"file_tree"`
	FileTreeStatus  Status               `json:"file_tree_status,omitempty"`
	FileTreeNote    string               `json:"file_tree_note,omitempty"`
	DiffPreview     DiffPreview          `json:"diff_preview"`
	Approvals       []ApprovalView       `json:"approvals"`
	Capabilities    []string             `json:"capabilities"`
	ObservedSession *ObservedSessionMeta `json:"observed_session,omitempty"`
	ObservedEvents  []ObservedEventView  `json:"observed_events"`
	DetailStatus    Status               `json:"detail_status,omitempty"`
	DetailNote      string               `json:"detail_note,omitempty"`
	NextAction      *NextAction          `json:"next_action,omitempty"`
	Diagnostics     Diagnostics          `json:"diagnostics,omitempty"`
	RiskActions     []RiskActionView     `json:"risk_actions"`
	Bot             *BotView             `json:"bot,omitempty"`
}

// ObservedSessionMeta is the safe metadata of an observed native session.
type ObservedSessionMeta struct {
	Title            string `json:"title"`
	Summary          string `json:"summary,omitempty"`
	Model            string `json:"model"`
	UpdatedAt        string `json:"updated_at"`
	EventCount       int    `json:"event_count"`
	ReadOnly         bool   `json:"read_only"`
	RestoreSupported bool   `json:"restore_supported"`
}

// ObservedEventView is one normalized event from an observed native session.
type ObservedEventView struct {
	Seq               uint64 `json:"seq"`
	Kind              string `json:"kind"`
	Role              string `json:"role"`
	Text              string `json:"text"`
	ToolName          string `json:"tool_name,omitempty"`
	ApprovalStatus    string `json:"approval_status,omitempty"`
	OccurredAt        string `json:"occurred_at,omitempty"`
	TimeSource        string `json:"time_source,omitempty"`
	OccurredAtUnknown bool   `json:"occurred_at_unknown,omitempty"`
	Cursor            string `json:"cursor,omitempty"`
}

// TerminalView holds a bounded page of redacted terminal lines. Status is
// empty when lines came from an authoritative read, otherwise it names the
// unsupported/offline state and Note explains why in user vocabulary.
type TerminalView struct {
	Lines      []TerminalLine `json:"lines"`
	NextCursor string         `json:"next_cursor,omitempty"`
	Status     Status         `json:"status,omitempty"`
	Note       string         `json:"note,omitempty"`
}

type TerminalLine struct {
	Cursor string `json:"cursor"`
	Text   string `json:"text"`
}

type FileEntry struct {
	Path   string `json:"path"`
	IsDir  bool   `json:"is_dir"`
	Status string `json:"status,omitempty"`
}

type DiffPreview struct {
	Status Status     `json:"status"`
	Hunks  []DiffHunk `json:"hunks,omitempty"`
}

type DiffHunk struct {
	Path    string `json:"path"`
	Summary string `json:"summary"`
	Content string `json:"content,omitempty"`
}

type ApprovalView struct {
	ApprovalID    string   `json:"approval_id"`
	ActionSummary string   `json:"action_summary"`
	Status        string   `json:"status"`
	Allowed       []string `json:"allowed"`
	ExpiresAt     string   `json:"expires_at,omitempty"`
}

// Diagnostics is collapsed by default and redacted. It carries internal
// vocabulary by design and must never contain keys or raw credentials.
type Diagnostics struct {
	ConnectionPath   string `json:"connection_path,omitempty"`
	EndpointHint     string `json:"-"`
	KeyFingerprint   string `json:"device_fingerprint,omitempty"`
	ProtocolStatus   string `json:"connection_status,omitempty"`
	ReasonCode       string `json:"-"`
	ReasonNote       string `json:"reason_note,omitempty"`
	WorkspaceSummary string `json:"workspace_summary,omitempty"`
	LocationSummary  string `json:"location_summary,omitempty"`
}

func unixMilli(t time.Time) string {
	if t.IsZero() {
		return ""
	}
	return t.UTC().Format(time.RFC3339Nano)
}
