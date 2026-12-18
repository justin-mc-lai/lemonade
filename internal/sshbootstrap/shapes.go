// Package sshbootstrap implements the desktop-owned, one-shot SSH node
// bootstrap flow. It deliberately delegates all SSH configuration parsing,
// host verification, and the connection itself to the system OpenSSH client.
//
// The package has no knowledge of private keys, passwords, agent sockets, or
// model provider credentials. Everything persisted here is diagnostic-safe.
package sshbootstrap

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"sort"
	"time"
)

// Stable error codes promised by the frozen spec. These strings are part of
// the product contract and must not be renamed.
const (
	CodeConfigParseFailed        = "config_parse_failed"
	CodeSSHConnectFailed         = "ssh_connect_failed"
	CodeAuthFailed               = "auth_failed"
	CodeHostKeyUnknown           = "host_key_unknown"
	CodeHostKeyChanged           = "host_key_changed"
	CodeUnsupportedOS            = "unsupported_os"
	CodeMissingSudo              = "missing_sudo"
	CodeNodeConflict             = "node_conflict"
	CodeArtifactSignatureInvalid = "artifact_signature_invalid"
	CodeArtifactChecksumMismatch = "artifact_checksum_mismatch"
	CodeNodeKeyMismatch          = "node_key_mismatch"
	CodeServiceNotStarted        = "service_not_started"
	CodeRuntimePathUnreachable   = "runtime_path_unreachable"

	CodeTicketReused              = "ticket_reused"
	CodeTicketExpired             = "ticket_expired"
	CodeTicketRevoked             = "ticket_revoked"
	CodeTicketSpaceMismatch       = "ticket_space_mismatch"
	CodeTicketDeviceMismatch      = "ticket_device_mismatch"
	CodeTicketOperatorMismatch    = "ticket_operator_mismatch"
	CodeTicketRegionMismatch      = "ticket_region_mismatch"
	CodePermissionCeilingExceeded = "permission_ceiling_exceeded"
	CodeInsufficientRole          = "insufficient_role"
)

// Bootstrap state machine states, per design §NodeBootstrap 状态机.
const (
	StatePendingConfirm = "PENDING_CONFIRM"
	StateProbing        = "PROBING"
	StateInstalling     = "INSTALLING"
	StateEnrolling      = "ENROLLING"
	StateHealthCheck    = "HEALTH_CHECK"
	StateCompleted      = "COMPLETED"
	StateFailed         = "FAILED"
	StateCancelled      = "CANCELLED"
	StateHostKeyChanged = "HOST_KEY_CHANGED"
	StateConflict       = "CONFLICT"
)

// Host verification states. The application never validates host keys itself.
const (
	HostKeyUnknown       = "UNKNOWN"
	HostKeyUserConfirmed = "USER_CONFIRMED"
	HostKeyVerified      = "VERIFIED"
	HostKeyChanged       = "CHANGED"
)

// Ticket states.
const (
	TicketIssued    = "ISSUED"
	TicketConsumed  = "CONSUMED"
	TicketExpired   = "EXPIRED"
	TicketRevoked   = "REVOKED"
	TicketHandedOff = "HANDED_OFF"
)

// Target is either a literal alias from ~/.ssh/config or a manually entered
// user@host[:port]. No credential fields exist on this type by design.
type Target struct {
	Alias           string `json:"alias,omitempty"`
	User            string `json:"user"`
	Host            string `json:"host"`
	Port            int    `json:"port,omitempty"`
	ResolvedSummary string `json:"resolved_fingerprint_summary,omitempty"` // redacted host key summary for display only
}

// ResolvedTarget is the authoritative output of system `ssh -G`. It contains
// only the fields the spec requires for display and probe; it never holds the
// private key path or any secret material. IdentityFile and ProxyCommand are
// intentionally absent: the system ssh client uses them directly.
type ResolvedTarget struct {
	User               string
	Hostname           string
	Port               int
	HostKeyAlgorithms  string
	ProxyJump          string
	HasProxyCommand    bool
	UsesHardwareKey    bool
	StrictHostKeyCheck string
}

// HostVerification records the outcome delegated to the system OpenSSH client.
type HostVerification struct {
	State     string `json:"state"`
	Changed   bool   `json:"changed"`
	Confirmed bool   `json:"confirmed"`
}

// SSHSession is the single connection used from probe through install. At most
// one session may exist for a bootstrap_id; closed_at is set on every terminal
// outcome. No socket, password, or agent reference is stored.
type SSHSession struct {
	SessionID    string `json:"session_id"`
	HostVerified bool   `json:"host_verified"`
	ConnectedAt  string `json:"connected_at,omitempty"`
	ClosedAt     string `json:"closed_at,omitempty"`
	Closed       bool   `json:"closed"`
}

// ProbeResult is the read-only fact gathering output collected before any
// remote write happens.
type ProbeResult struct {
	OS                    string   `json:"os"`
	Arch                  string   `json:"arch"`
	DiskOK                bool     `json:"disk_ok"`
	NetworkPaths          []string `json:"network_paths"`
	ExistingDaemonVersion string   `json:"existing_daemon_version"`
	ExistingNodeIdentity  string   `json:"existing_node_identity"`
	InstallDir            string   `json:"install_dir"`
	ServiceMode           string   `json:"service_mode"`
	RunUser               string   `json:"run_user"`
	SSHLoginUser          string   `json:"ssh_login_user"`
	SUDORequired          bool     `json:"sudo_required"`
	AvailableRunPaths     []string `json:"available_run_paths"`
	Writes                []string `json:"writes"`
	ServiceChanges        []string `json:"service_changes"`
	EnrollmentAction      string   `json:"enrollment_action"`
	Rollback              string   `json:"rollback"`
	Uninstall             string   `json:"uninstall"`
}

// InstallPlan is displayed to the user for confirmation. Acknowledging a plan
// binds the digest computed from its artifact fields and existing daemon
// version; the confirmation can never authorize a different artifact.
type InstallPlan struct {
	OS                    string   `json:"os"`
	Arch                  string   `json:"arch"`
	DiskOK                bool     `json:"disk_ok"`
	NetworkPaths          []string `json:"network_paths"`
	ExistingDaemonVersion string   `json:"existing_daemon_version"`
	ExistingNodeIdentity  string   `json:"existing_node_identity"`
	InstallDir            string   `json:"install_dir"`
	ServiceMode           string   `json:"service_mode"`
	RunUser               string   `json:"run_user"`
	SUDORequired          bool     `json:"sudo_required"`
	Writes                []string `json:"writes"`
	ServiceChanges        []string `json:"service_changes"`
	EnrollmentAction      string   `json:"enrollment_action"`
	Rollback              string   `json:"rollback"`
	Uninstall             string   `json:"uninstall"`

	ArtifactName     string `json:"artifact_name"`
	ArtifactVersion  string `json:"artifact_version"`
	ArtifactSHA256   string `json:"artifact_sha256"`
	ArtifactPlatform string `json:"artifact_platform"`
	ArtifactArch     string `json:"artifact_arch"`
	SignatureState   string `json:"signature_state"`
	ChecksumVerified bool   `json:"checksum_verified"`

	AcknowledgedPlanDigest string `json:"acknowledged_plan_digest,omitempty"`
}

// PlanDigest binds exactly the fields promised by the spec. The digest is
// computed over a canonical JSON representation so adding unrelated UI fields
// cannot silently change what the user confirmed.
func PlanDigest(p InstallPlan) string {
	bound := struct {
		ArtifactName          string `json:"artifact_name"`
		ArtifactVersion       string `json:"artifact_version"`
		ArtifactSHA256        string `json:"artifact_sha256"`
		ArtifactPlatform      string `json:"artifact_platform"`
		ArtifactArch          string `json:"artifact_arch"`
		SignatureState        string `json:"signature_state"`
		ExistingDaemonVersion string `json:"existing_daemon_version"`
	}{
		p.ArtifactName, p.ArtifactVersion, p.ArtifactSHA256, p.ArtifactPlatform,
		p.ArtifactArch, p.SignatureState, p.ExistingDaemonVersion,
	}
	b, _ := json.Marshal(bound)
	sum := sha256.Sum256(b)
	return hex.EncodeToString(sum[:])
}

// Acknowledge binds the user confirmation to this exact plan.
func (p *InstallPlan) Acknowledge() {
	p.AcknowledgedPlanDigest = PlanDigest(*p)
}

// Artifact is the signed release artifact selected for installation.
type Artifact struct {
	Name             string `json:"name"`
	Version          string `json:"version"`
	SHA256           string `json:"sha256"`
	Platform         string `json:"platform"`
	Arch             string `json:"arch"`
	SignatureState   string `json:"signature_state"`
	ChecksumVerified bool   `json:"checksum_verified"`
}

// EnrollmentTicket is a short-lived single-use authorization ceiling. The
// ticket body is never serialized into logs, command lines, or audit records.
type EnrollmentTicket struct {
	TicketID          string
	BootstrapID       string
	SpaceID           string
	DeviceTag         string
	OperatorTag       string
	TargetRegion      string
	PermissionCeiling string
	IssuedAt          time.Time
	ExpiresAt         time.Time
	UsedAt            *time.Time
	State             string
	// Body is held only in the desktop local job before handoff. It is excluded
	// from every JSON representation and must never be persisted in diagnostics.
	Body string `json:"-"`
}

// NodeIdentity is the locally generated device identity used for the change 1
// dual-signature registration proof. Private keys never leave the daemon.
type NodeIdentity struct {
	NodeID         string
	Ed25519Public  []byte
	X25519Public   []byte
	OwnerDeviceID  string
	OwnerOpID      string
	OwnerIssuedAt  int64
	OwnerExpiresAt int64
	OwnerSignature []byte
	NodeSignature  []byte
	Nonce          string
	Name           string
	IssuedAt       int64
	ExpiresAt      int64
}

// RuntimeConfig is provisioned after successful registration. The relay token
// is deliberately not present on this type; callers pass it through a secret
// file or environment to the daemon, never through the desktop state store.
type RuntimeConfig struct {
	RelayURL        string   `json:"relay_url"`
	DirectListeners []string `json:"direct_listeners"`
	HeartbeatOK     bool     `json:"heartbeat_ok"`
	EndpointSigned  bool     `json:"endpoint_signed"`
}

// HealthCheck is the real runtime-path check performed before SSH is closed.
type HealthCheck struct {
	CheckedAt    string `json:"checked_at"`
	PathKind     string `json:"path_kind"`
	Reachable    bool   `json:"reachable"`
	CapabilityOK bool   `json:"capability_ok"`
}

// Result is the terminal outcome persisted locally.
type Result struct {
	NodeID        string      `json:"node_id"`
	DaemonVersion string      `json:"daemon_version"`
	ServiceState  string      `json:"service_state"`
	RuntimeCheck  HealthCheck `json:"runtime_check"`
	RetryStage    string      `json:"retry_stage,omitempty"`
	ErrorCode     string      `json:"error_code,omitempty"`
	Replayed      bool        `json:"replayed,omitempty"`
}

// NodeBootstrap is the single desktop-owned job record. It is the only place
// where a bootstrap ticket body may live before handoff.
type NodeBootstrap struct {
	BootstrapID       string           `json:"bootstrap_id"`
	SpaceID           string           `json:"space_id"`
	InitiatorDeviceID string           `json:"initiator_device_id"`
	InitiatorUserTag  string           `json:"initiator_user_tag"`
	Target            Target           `json:"target"`
	State             string           `json:"state"`
	RetryStage        string           `json:"retry_stage,omitempty"`
	HostVerification  HostVerification `json:"host_verification"`
	Plan              *InstallPlan     `json:"plan,omitempty"`
	Artifact          *Artifact        `json:"artifact,omitempty"`
	SSH               SSHSession       `json:"ssh_session"`
	Result            Result           `json:"result"`
	// ticket is unexported and excluded from JSON to guarantee no ticket body
	// can enter diagnostics, logs, or persisted state.
	ticket *EnrollmentTicket
}

// NewNodeBootstrap creates a job in PENDING_CONFIRM.
func NewNodeBootstrap(bootstrapID, spaceID, deviceID, userTag string, target Target) *NodeBootstrap {
	return &NodeBootstrap{
		BootstrapID: bootstrapID, SpaceID: spaceID,
		InitiatorDeviceID: deviceID, InitiatorUserTag: userTag,
		Target: target, State: StatePendingConfirm,
		HostVerification: HostVerification{State: HostKeyUnknown},
	}
}

// SetTicket stores the ticket body in memory only, before handoff.
func (b *NodeBootstrap) SetTicket(t *EnrollmentTicket) { b.ticket = t }

// Ticket returns the locally held ticket body, or nil after handoff.
func (b *NodeBootstrap) Ticket() *EnrollmentTicket { return b.ticket }

// HandoffTicket clears the local ticket body after the node has been registered
// and result.node_id written. It must not be called before that boundary.
func (b *NodeBootstrap) HandoffTicket() { b.ticket = nil }

// CanonicalError is a stable, secret-free error for a bootstrap job.
type CanonicalError struct{ Code, Stage string }

func (e *CanonicalError) Error() string { return e.Code }

func fail(code, stage string) error { return &CanonicalError{Code: code, Stage: stage} }

// AllowedTransitions encodes every state's outgoing edges. Unknown states have
// no transitions, which makes invalid states unrepresentable.
var AllowedTransitions = map[string][]string{
	StatePendingConfirm: {StateProbing, StateInstalling, StateCancelled},
	StateProbing:        {StateHostKeyChanged, StateConflict, StatePendingConfirm, StateFailed},
	StateHostKeyChanged: {StateCancelled},
	StateConflict:       {StatePendingConfirm, StateCancelled},
	StateInstalling:     {StateEnrolling, StateFailed, StateCancelled},
	StateEnrolling:      {StateHealthCheck, StateFailed, StateCancelled},
	StateHealthCheck:    {StateCompleted, StateFailed, StateCancelled},
	StateCompleted:      {},
	StateFailed:         {},
	StateCancelled:      {},
}

// Transition moves the job to next if allowed, persisting the retry stage.
func (b *NodeBootstrap) Transition(next, retryStage string) error {
	allowed := AllowedTransitions[b.State]
	if !contains(allowed, next) {
		return fmt.Errorf("%s: invalid transition %s -> %s", b.BootstrapID, b.State, next)
	}
	b.State = next
	b.RetryStage = retryStage
	return nil
}

func contains(xs []string, v string) bool {
	for _, x := range xs {
		if x == v {
			return true
		}
	}
	return false
}

// CloseSSH records that the single SSH session was closed. It is idempotent.
func (b *NodeBootstrap) CloseSSH(now time.Time) {
	if b.SSH.Closed {
		return
	}
	b.SSH.Closed = true
	b.SSH.ClosedAt = now.UTC().Format(time.RFC3339Nano)
}

// RedactedDiagnostics returns only diagnostic-safe fields. It never includes
// the ticket body, hostname, username, key paths, or known_hosts.
func (b *NodeBootstrap) RedactedDiagnostics() map[string]any {
	d := map[string]any{
		"bootstrap_id": b.BootstrapID,
		"state":        b.State,
		"retry_stage":  b.RetryStage,
		"error_code":   b.Result.ErrorCode,
		"ssh_closed":   b.SSH.Closed,
	}
	if b.Plan != nil {
		d["artifact_name"] = b.Plan.ArtifactName
		d["artifact_version"] = b.Plan.ArtifactVersion
		d["artifact_sha256"] = b.Plan.ArtifactSHA256
		d["signature_state"] = b.Plan.SignatureState
	}
	if b.Result.NodeID != "" {
		d["node_id"] = b.Result.NodeID
	}
	return d
}

// MarshalJSON guarantees a ticket body can never be serialized, even by
// future callers that did not read this file carefully.
func (b *NodeBootstrap) MarshalJSON() ([]byte, error) {
	type plain NodeBootstrap
	return json.Marshal((*plain)(b))
}

// SortStrings returns a stable copy for plan display.
func SortStrings(xs []string) []string {
	out := append([]string(nil), xs...)
	sort.Strings(out)
	return out
}

// UpgradeReadiness reports whether a newer version is available. The
// bootstrap change only displays readiness; it never executes an upgrade and
// never reopens SSH for it.
type UpgradeReadiness struct {
	CurrentVersion   string `json:"current_version"`
	AvailableVersion string `json:"available_version"`
	Ready            bool   `json:"ready"`
	Executed         bool   `json:"executed"`
}

func CheckUpgradeReadiness(current, available string) UpgradeReadiness {
	return UpgradeReadiness{
		CurrentVersion:   current,
		AvailableVersion: available,
		Ready:            available != "" && available != current,
		Executed:         false,
	}
}
