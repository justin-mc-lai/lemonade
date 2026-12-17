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
	ReasonCode string `json:"reason_code,omitempty"`
}

// WorkbenchView is the read-only first screen. Model keys and secrets never
// enter this type.
type WorkbenchView struct {
	GeneratedAt    string      `json:"generated_at"`
	Freshness      Status      `json:"freshness"`
	LastObservedAt string      `json:"last_observed_at,omitempty"`
	Goal           string      `json:"goal"`
	Progress       string      `json:"progress"`
	Risk           string      `json:"risk"`
	NextAction     NextAction  `json:"next_action"`
	Nodes          []NodeView  `json:"nodes"`
	Status         StatusText  `json:"status"`
	Diagnostics    Diagnostics `json:"diagnostics,omitempty"`
}

// NodeView is a machine in the current Space.
type NodeView struct {
	DisplayName string        `json:"display_name"`
	Connection  Connection    `json:"connection"`
	LastSeen    string        `json:"last_seen"`
	Reachable   bool          `json:"reachable"`
	Agents      []AgentView   `json:"agents"`
	Sessions    []SessionView `json:"sessions"`
}

// AgentView lists what a machine reports. ModelLabels are labels only.
type AgentView struct {
	Name              string   `json:"name"`
	Available         bool     `json:"available"`
	Status            Status   `json:"status"`
	ModelLabels       []string `json:"model_labels"`
	Capabilities      []string `json:"capabilities"`
	UnavailableReason string   `json:"unavailable_reason,omitempty"`
}

// SessionView describes a session without raw paths or terminal content.
type SessionView struct {
	SessionID       string   `json:"session_id"`
	Adapter         string   `json:"adapter"`
	ModelLabel      string   `json:"model_label"`
	State           string   `json:"state"`
	Capabilities    []string `json:"capabilities"`
	IsObserved      bool     `json:"is_observed"`
	Summary         string   `json:"summary"`
	NodeID          string   `json:"node_id"`
	UpdatedAt       string   `json:"updated_at"`
	CapabilityNotes []string `json:"capability_notes,omitempty"`
}

// SessionDetailView is loaded on demand for one session.
type SessionDetailView struct {
	Session        SessionView    `json:"session"`
	Terminal       TerminalView   `json:"terminal"`
	FileTree       []FileEntry    `json:"file_tree"`
	FileTreeStatus Status         `json:"file_tree_status,omitempty"`
	FileTreeNote   string         `json:"file_tree_note,omitempty"`
	DiffPreview    DiffPreview    `json:"diff_preview"`
	Approvals      []ApprovalView `json:"approvals"`
	Capabilities   []string       `json:"capabilities"`
	Diagnostics    Diagnostics    `json:"diagnostics,omitempty"`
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
	ConnectionPath  string `json:"connection_path,omitempty"`
	EndpointHint    string `json:"endpoint_hint,omitempty"`
	KeyFingerprint  string `json:"key_fingerprint,omitempty"`
	ProtocolStatus  string `json:"protocol_status,omitempty"`
	ReasonCode      string `json:"reason_code,omitempty"`
	WorktreeSummary string `json:"worktree_summary,omitempty"`
}

func unixMilli(t time.Time) string {
	if t.IsZero() {
		return ""
	}
	return t.UTC().Format(time.RFC3339Nano)
}
