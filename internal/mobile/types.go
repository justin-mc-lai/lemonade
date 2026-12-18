// Package mobile implements the mobile companion: one-scan Space pairing,
// read-only projection over signed reads, node-confirmed approvals, push
// boundary validation, offline gating and append-only audit. It never stores
// session bodies, raw evidence, invite tokens or model secrets.
package mobile

import (
	"crypto/tls"
	"net/http"
	"time"

	desktop "github.com/lemonade-app/lemonade/frontend/desktop/backend"
	"github.com/lemonade-app/lemonade/internal/client"
	"github.com/lemonade-app/lemonade/internal/discovery"
	"github.com/lemonade-app/lemonade/internal/domain"
	"github.com/lemonade-app/lemonade/internal/localspace"
)

const (
	CodeApprovalUnconfirmed     = "approval_unconfirmed"
	CodeUnknownPushEvent        = "unknown_push_event"
	CodePushPlatformUnavailable = "push_platform_unavailable"
)

// Config wires the mobile companion to real control, node, store and UI
// dependencies. All paths are explicit so tests use the production surface.
type Config struct {
	DataDir            string
	ControlSocket      string
	KeysDir            string
	DeviceID           string
	SpaceID            string
	AuthorityPublicKey []byte
	RelayURL           string
	RelayTLSConfig     *tls.Config
	QRHints            []client.QRHint
	Discovery          discovery.Transport
	Clock              domain.Clock
	OfflineGrace       time.Duration
	ReadTTL            time.Duration
	ConfirmTimeout     time.Duration
	Budget             localspace.Budget
	Assets             http.Handler
}

type PairingMeta struct {
	DeviceID           string          `json:"device_id"`
	SpaceID            string          `json:"space_id,omitempty"`
	AuthorityPublicKey string          `json:"authority_public_key,omitempty"`
	SpaceLabel         string          `json:"space_label,omitempty"`
	RelayURL           string          `json:"relay_url,omitempty"`
	QRHints            []client.QRHint `json:"qr_hints,omitempty"`
	InviteID           string          `json:"invite_id,omitempty"`
	ClaimID            string          `json:"claim_id,omitempty"`
	PendingDeviceID    string          `json:"pending_device_id,omitempty"`
	InviteState        string          `json:"invite_state,omitempty"`
	ClaimState         string          `json:"claim_state,omitempty"`
	ExpiresAt          int64           `json:"expires_at,omitempty"`
	MemberState        string          `json:"member_state,omitempty"`
}

type MobileMember struct {
	SpaceID             string   `json:"space_id"`
	DeviceID            string   `json:"device_id"`
	MemberState         string   `json:"member_state"`
	Role                string   `json:"role"`
	NodeScope           []string `json:"node_scope"`
	AuthVersion         uint64   `json:"auth_version"`
	DirectorySeq        uint64   `json:"directory_seq"`
	CredentialExpiresAt int64    `json:"credential_expires_at"`
	AuthorityPublicKey  string   `json:"authority_public_key"`
}

type MobilePairingView struct {
	InviteID        string              `json:"invite_id,omitempty"`
	ClaimID         string              `json:"claim_id,omitempty"`
	SpaceID         string              `json:"space_id,omitempty"`
	SpaceLabel      string              `json:"space_label,omitempty"`
	PendingDeviceID string              `json:"pending_device_id,omitempty"`
	InviteState     string              `json:"invite_state,omitempty"`
	ClaimState      string              `json:"claim_state,omitempty"`
	ExpiresAt       int64               `json:"expires_at,omitempty"`
	CanConfirm      bool                `json:"can_confirm"`
	State           string              `json:"state"`
	StepsRequired   int                 `json:"steps_required"`
	Member          *MobileMember       `json:"member,omitempty"`
	NextAction      *desktop.NextAction `json:"next_action,omitempty"`
}

type ModelLabel struct {
	ID          string `json:"id"`
	DisplayName string `json:"display_name"`
	IsDefault   bool   `json:"is_default"`
}

type MobileAgentView struct {
	Agent        string       `json:"agent"`
	Version      string       `json:"version"`
	Installed    bool         `json:"installed"`
	Available    bool         `json:"available"`
	Status       string       `json:"status"`
	ReasonCode   string       `json:"reason_code,omitempty"`
	Capabilities []string     `json:"capabilities"`
	Models       []ModelLabel `json:"models"`
	Restrictions []string     `json:"restrictions"`
}

type MobileApproval struct {
	ApprovalID       string   `json:"approval_id"`
	SessionID        string   `json:"session_id"`
	IncarnationID    string   `json:"incarnation_id,omitempty"`
	Epoch            uint64   `json:"epoch"`
	ActionKind       string   `json:"action_kind,omitempty"`
	ActionSummary    string   `json:"action_summary,omitempty"`
	Status           string   `json:"status"`
	ExpiresAt        int64    `json:"expires_at,omitempty"`
	AllowedDecisions []string `json:"allowed_decisions,omitempty"`
}

type MobileSessionSummary struct {
	SessionID     string `json:"session_id"`
	Adapter       string `json:"adapter"`
	ModelLabel    string `json:"model_label,omitempty"`
	State         string `json:"state"`
	Epoch         uint64 `json:"epoch"`
	IncarnationID string `json:"incarnation_id,omitempty"`
	Summary       string `json:"summary"`
	Observed      bool   `json:"observed"`
	ReadOnly      bool   `json:"read_only"`
	UpdatedAt     int64  `json:"updated_at,omitempty"`
	EventCount    uint32 `json:"event_count,omitempty"`
}

type MobileNodeSummary struct {
	NodeID             string                 `json:"node_id"`
	Label              string                 `json:"label"`
	Online             bool                   `json:"online"`
	ConnectionStatus   string                 `json:"connection_status"`
	ConnectionText     string                 `json:"connection_text"`
	ConnectionIcon     string                 `json:"connection_icon"`
	ControlPlaneStatus string                 `json:"control_plane_status"`
	Freshness          string                 `json:"freshness"`
	Agents             []MobileAgentView      `json:"agents"`
	TicketRefs         []string               `json:"ticket_refs"`
	Sessions           []MobileSessionSummary `json:"sessions"`
	Approvals          []MobileApproval       `json:"approvals"`
	NextAction         desktop.NextAction     `json:"next_action"`
	ReasonCode         string                 `json:"reason_code,omitempty"`
	PauseReason        string                 `json:"pause_reason,omitempty"`
	ModelGuidance      string                 `json:"model_guidance,omitempty"`
	Diagnostics        DiagnosticsView        `json:"diagnostics"`
}

type MilestoneView struct {
	MilestoneID string `json:"milestone_id"`
	Text        string `json:"text"`
	State       string `json:"state"`
	StateLabel  string `json:"state_label"`
	StateIcon   string `json:"state_icon"`
	StateStatus string `json:"state_status"`
}

type AttemptView struct {
	AttemptID        string `json:"attempt_id"`
	NodeID           string `json:"node_id,omitempty"`
	Agent            string `json:"agent,omitempty"`
	State            string `json:"state"`
	StateLabel       string `json:"state_label"`
	StateIcon        string `json:"state_icon"`
	StateStatus      string `json:"state_status"`
	SliceDescription string `json:"slice_description,omitempty"`
	PrimarySessionID string `json:"primary_session_id,omitempty"`
	UpdatedAt        int64  `json:"updated_at,omitempty"`
}

type EvidenceGroupView struct {
	Group       string `json:"group"`
	State       string `json:"state"`
	StateLabel  string `json:"state_label"`
	StateIcon   string `json:"state_icon"`
	StateStatus string `json:"state_status"`
	Count       int    `json:"count"`
}

type MobileTicketSummary struct {
	TicketID       string              `json:"ticket_id"`
	Label          string              `json:"label"`
	State          string              `json:"state"`
	StateLabel     string              `json:"state_label"`
	StateIcon      string              `json:"state_icon"`
	StateStatus    string              `json:"state_status"`
	Progress       string              `json:"progress"`
	Risk           string              `json:"risk"`
	NextAction     desktop.NextAction  `json:"next_action"`
	ReviewState    string              `json:"review_state"`
	ReviewLabel    string              `json:"review_label"`
	ReviewIcon     string              `json:"review_icon"`
	ReviewStatus   string              `json:"review_status"`
	EvidenceRefs   []string            `json:"evidence_refs"`
	EvidenceGroups []EvidenceGroupView `json:"evidence_groups"`
	Milestones     []MilestoneView     `json:"milestones"`
	Attempts       []AttemptView       `json:"attempts"`
	UpdatedAt      int64               `json:"updated_at,omitempty"`
}

type MobileProjection struct {
	SpaceID            string                `json:"space_id,omitempty"`
	SpaceLabel         string                `json:"space_label,omitempty"`
	AuthVersion        uint64                `json:"auth_version"`
	DirectorySeq       uint64                `json:"directory_seq"`
	Freshness          string                `json:"freshness"`
	ControlPlaneStatus string                `json:"control_plane_status"`
	Nodes              []MobileNodeSummary   `json:"nodes"`
	Tickets            []MobileTicketSummary `json:"tickets"`
	LastSyncAt         int64                 `json:"last_sync_at,omitempty"`
	PendingRefresh     []string              `json:"pending_refresh"`
	ErrorCode          string                `json:"error_code,omitempty"`
	ErrorLabel         string                `json:"error_label,omitempty"`
	ErrorIcon          string                `json:"error_icon,omitempty"`
	ErrorStatus        string                `json:"error_status,omitempty"`
	NextAction         *desktop.NextAction   `json:"next_action,omitempty"`
	Member             *MobileMember         `json:"member,omitempty"`
	PairingState       string                `json:"pairing_state"`
}

type DiagnosticsView struct {
	ConnectionPath  string   `json:"connection_path,omitempty"`
	CandidateSource string   `json:"candidate_source,omitempty"`
	ReasonCode      string   `json:"reason_code,omitempty"`
	DowngradeReason string   `json:"downgrade_reason,omitempty"`
	Attempts        []string `json:"attempts,omitempty"`
	BudgetUsedMs    int64    `json:"budget_used_ms,omitempty"`
	Redacted        bool     `json:"redacted"`
}

type MobileCommandView struct {
	CommandID           string              `json:"command_id"`
	Kind                string              `json:"kind"`
	ApprovalID          string              `json:"approval_id,omitempty"`
	NodeID              string              `json:"node_id"`
	SessionID           string              `json:"session_id"`
	IncarnationID       string              `json:"incarnation_id,omitempty"`
	Epoch               uint64              `json:"epoch"`
	TargetEpoch         uint64              `json:"target_epoch,omitempty"`
	Decision            string              `json:"decision,omitempty"`
	State               string              `json:"state"`
	DisplayState        string              `json:"display_state"`
	UserText            string              `json:"user_text"`
	AuthoritativeSource string              `json:"authoritative_source"`
	ReasonCode          string              `json:"reason_code,omitempty"`
	SubmittedAt         int64               `json:"submitted_at"`
	ConfirmedAt         int64               `json:"confirmed_at,omitempty"`
	Idempotent          bool                `json:"idempotent,omitempty"`
	ActionSummary       string              `json:"action_summary,omitempty"`
	NextAction          *desktop.NextAction `json:"next_action,omitempty"`
	Error               *ErrorView          `json:"error,omitempty"`
}

type ErrorView struct {
	Code          string             `json:"code"`
	Description   string             `json:"description"`
	RetainedState string             `json:"retained_state"`
	NextAction    desktop.NextAction `json:"next_action"`
}

type PushEnvelope struct {
	EventID     string `json:"event_id"`
	EventType   string `json:"event_type"`
	SpaceLabel  string `json:"space_label"`
	ObjectKind  string `json:"object_kind"`
	ObjectLabel string `json:"object_label"`
	OccurredAt  int64  `json:"occurred_at"`
	StateHint   string `json:"state_hint"`
	NextAction  string `json:"next_action"`
}

type PushEventView struct {
	EventID       string `json:"event_id"`
	EventType     string `json:"event_type"`
	ObjectKind    string `json:"object_kind"`
	ObjectLabel   string `json:"object_label"`
	OccurredAt    int64  `json:"occurred_at"`
	StateHint     string `json:"state_hint"`
	NextAction    string `json:"next_action"`
	ReceivedAt    int64  `json:"received_at"`
	Authoritative bool   `json:"authoritative"`
}

type AuditEntry struct {
	ID            int64  `json:"id"`
	At            int64  `json:"at"`
	Actor         string `json:"actor"`
	Action        string `json:"action"`
	TargetKind    string `json:"target_kind,omitempty"`
	TargetID      string `json:"target_id,omitempty"`
	Basis         string `json:"basis,omitempty"`
	Result        string `json:"result"`
	ReasonCode    string `json:"reason_code,omitempty"`
	CorrelationID string `json:"correlation_id,omitempty"`
}

type QRPayload struct {
	Version            int             `json:"v"`
	SpaceID            string          `json:"space_id"`
	AuthorityPublicKey string          `json:"authority_public_key"`
	InviteToken        string          `json:"invite_token"`
	SpaceLabel         string          `json:"space_label,omitempty"`
	RelayURL           string          `json:"relay_url,omitempty"`
	QRHints            []QRHintPayload `json:"qr_hints,omitempty"`
}

type QRHintPayload struct {
	NodeID  string `json:"node_id"`
	Kind    string `json:"kind"`
	Address string `json:"address"`
}
