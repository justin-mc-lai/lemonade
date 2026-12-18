// Package localspace owns the cross-capability rules for one Space: signed
// directory membership, candidate-only discovery, bounded path selection, and
// control-plane offline gating. It never reads secrets and never decides
// authority from discovery data.
package localspace

import (
	"bytes"
	"crypto/ed25519"
	"encoding/hex"
	"fmt"
	"sort"
	"strings"
	"time"

	"github.com/lemonade-app/lemonade/internal/command"
	"github.com/lemonade-app/lemonade/internal/domain"
)

// SpaceMember is the local credential view derived from one pairing and the
// signed directory. It contains no per-node pairing fields: one pairing sees
// every node in the signed scope.
type SpaceMember struct {
	SpaceID             string
	DeviceID            string
	MemberState         string
	Role                string
	NodeScope           domain.NodeScope
	AuthVersion         uint64
	DirectorySeq        uint64
	CredentialExpiresAt int64
	AuthorityPublicKey  []byte
}

// AuthorizationDecision is the node boundary result. Discovery hints are not
// inputs: callers pass only signed-directory state plus the signed credential.
type AuthorizationDecision struct {
	Allowed     bool
	ReasonCode  string
	AuthVersion uint64
	CheckedAt   int64
}

// MemberFromSnapshot derives a member view from a verified signed directory.
// It fails closed on missing, revoked, out-of-scope or expired entries.
func MemberFromSnapshot(signed *domain.SignedSnapshot, authorityPublicKey []byte, deviceID string, nowMillis int64) (*SpaceMember, error) {
	if signed == nil || len(authorityPublicKey) != ed25519.PublicKeySize || deviceID == "" {
		return nil, domain.Err(domain.CodeInvalidPayload)
	}
	snap, err := domain.VerifyDirectorySnapshot(authorityPublicKey, signed.Blob, signed.Signature)
	if err != nil {
		return nil, err
	}
	if snap.SpaceID != signed.SpaceID || snap.SpaceID == "" {
		return nil, domain.Err(domain.CodeSpaceMismatch)
	}
	if nowMillis < snap.IssuedAt || nowMillis > snap.ValidUntil {
		return nil, domain.Err(domain.CodeCredentialExpired)
	}
	device := command.FindDevice(snap, deviceID)
	if device == nil {
		return nil, domain.Err(domain.CodeMembershipNotActive)
	}
	if device.Status == domain.StatusRevoked {
		return nil, domain.Err(domain.CodeMembershipRevoked)
	}
	if device.Status != domain.StatusActive {
		return nil, domain.Err(domain.CodeMembershipNotActive)
	}
	if !domain.ValidRole(device.Role) {
		return nil, domain.Err(domain.CodeRoleDenied)
	}
	return &SpaceMember{
		SpaceID: snap.SpaceID, DeviceID: deviceID, MemberState: device.Status,
		Role: device.Role, NodeScope: domain.NormalizeScope(device.NodeScope),
		AuthVersion: snap.AuthVersion, DirectorySeq: snap.DirectorySeq,
		CredentialExpiresAt: snap.ValidUntil,
		AuthorityPublicKey:  append([]byte(nil), authorityPublicKey...),
	}, nil
}

// AuthorizedNodes lists every active, in-scope node. The result is the Space
// view after one pairing; there is no field for per-node pairing.
func AuthorizedNodes(snap *domain.DirectorySnapshot, member *SpaceMember) []string {
	if snap == nil || member == nil || snap.SpaceID != member.SpaceID {
		return nil
	}
	var ids []string
	for _, n := range snap.Nodes {
		if n.Status == domain.StatusActive && domain.ScopeAllows(member.NodeScope, n.NodeID) {
			ids = append(ids, n.NodeID)
		}
	}
	sort.Strings(ids)
	return ids
}

// AuthorizeNode applies the signed-directory boundary for one target node. It
// takes no endpoint, mDNS, IP or Tailscale input, so discovery can never grant
// authority. Reason codes are stable and contain no secrets.
func AuthorizeNode(snap *domain.DirectorySnapshot, member *SpaceMember, nodeID string, nowMillis int64) AuthorizationDecision {
	d := AuthorizationDecision{CheckedAt: nowMillis}
	if member == nil {
		d.ReasonCode = domain.CodeMembershipNotActive
		return d
	}
	d.AuthVersion = member.AuthVersion
	if snap == nil {
		d.ReasonCode = domain.CodeAuthorizationUnavailable
		return d
	}
	if snap.SpaceID == "" || member.SpaceID == "" || snap.SpaceID != member.SpaceID {
		d.ReasonCode = domain.CodeSpaceMismatch
		return d
	}
	if nowMillis > member.CredentialExpiresAt || nowMillis > snap.ValidUntil || nowMillis < snap.IssuedAt {
		d.ReasonCode = domain.CodeCredentialExpired
		return d
	}
	device := command.FindDevice(snap, member.DeviceID)
	if device == nil {
		d.ReasonCode = domain.CodeMembershipNotActive
		return d
	}
	if device.Status == domain.StatusRevoked {
		d.ReasonCode = domain.CodeMembershipRevoked
		return d
	}
	if device.Status != domain.StatusActive {
		d.ReasonCode = domain.CodeMembershipNotActive
		return d
	}
	if !domain.ValidRole(device.Role) {
		d.ReasonCode = domain.CodeRoleDenied
		return d
	}
	if !domain.ScopeAllows(device.NodeScope, nodeID) {
		d.ReasonCode = domain.CodeNodeOutOfScope
		return d
	}
	if node := command.FindNode(snap, nodeID); node == nil || node.Status != domain.StatusActive {
		d.ReasonCode = domain.CodeNodeRevoked
		return d
	}
	if len(member.AuthorityPublicKey) != ed25519.PublicKeySize || !authorityMatchesAuthorityKeyID(member.AuthorityPublicKey, snap.AuthorityKeyID) {
		d.ReasonCode = domain.CodeKeyMismatch
		return d
	}
	d.Allowed = true
	d.ReasonCode = "ok"
	return d
}

// authorityMatchesAuthorityKeyID keeps the pinned authority key check cheap.
// An empty key id means the directory did not publish one; the caller already
// verified the snapshot against the pinned key at member derivation.
func authorityMatchesAuthorityKeyID(pub []byte, keyID string) bool {
	if keyID == "" {
		return true
	}
	digest := hex.EncodeToString(domain.SHA256(pub))
	// Control publishes keystore.FingerprintID ("key_" + 16 hex chars); the
	// short 12-char digest stays accepted for older snapshots and tests.
	return keyID == "key_"+digest[:16] || keyID == digest[:12]
}

// VerifyPinnedKey is the fixed-public-key Noise handshake guard. A peer static
// key that differs from the signed directory fingerprint must fail before any
// business request is sent.
func VerifyPinnedKey(snap *domain.DirectorySnapshot, nodeID string, peerStatic []byte) error {
	node := command.FindNode(snap, nodeID)
	if node == nil || len(node.X25519Public) != 32 || len(peerStatic) != 32 || !bytes.Equal(node.X25519Public, peerStatic) {
		return domain.Err(domain.CodeKeyMismatch)
	}
	return nil
}

// StableReason combines authorization and handshake outcomes into the stable
// code exposed to clients and diagnostics.
func StableReason(err error) string {
	if err == nil {
		return "ok"
	}
	if de, ok := domain.AsError(err); ok && de.Code != "" {
		return de.Code
	}
	return domain.CodeInternal
}

// UserText maps a stable code to short, non-secret client copy.
func UserText(code string) string {
	switch code {
	case "ok":
		return "已连接"
	case domain.CodeCredentialExpired:
		return "需要重新配对"
	case domain.CodeSpaceMismatch, domain.CodeKeyMismatch:
		return "无法确认设备身份"
	case domain.CodeRoleDenied, domain.CodeMembershipRevoked, domain.CodeMembershipNotActive, domain.CodeNodeOutOfScope:
		return "无权访问该节点"
	case domain.CodePathUnavailable, domain.CodeRelayUnavailable:
		return "暂时无法连接，点击重试"
	case domain.CodeControlPlaneOffline:
		return "控制面离线 / 节点直连可用"
	default:
		return "连接失败，点击重试"
	}
}

// Status vocabulary shared by desktop and future mobile clients. Values match
// the frozen spec and are mirrored in frontend/desktop/src/model/types.ts.
type ConnectionStatus string

const (
	ConnectionDirectLAN ConnectionStatus = "direct_lan"
	ConnectionTailscale ConnectionStatus = "tailscale"
	ConnectionRelay     ConnectionStatus = "relay"
	ConnectionOffline   ConnectionStatus = "offline"
	ConnectionUnknown   ConnectionStatus = "unknown"
)

type ControlPlaneStatus string

const (
	ControlOnline          ControlPlaneStatus = "online"
	ControlDegradedOffline ControlPlaneStatus = "degraded_offline"
	ControlReconnecting    ControlPlaneStatus = "reconnecting"
)

type Freshness string

const (
	Fresh   Freshness = "fresh"
	Stale   Freshness = "stale"
	Offline Freshness = "offline"
)

// StatusSentence is one text/icon pair per status so color is never the only
// signal. Copy is shared by every client surface.
type StatusSentence struct {
	Label string `json:"label"`
	Icon  string `json:"icon"`
}

var connectionSentences = map[ConnectionStatus]StatusSentence{
	ConnectionDirectLAN: {"局域网直连", "link"},
	ConnectionTailscale: {"安全直连", "shield"},
	ConnectionRelay:     {"经中继", "relay"},
	ConnectionOffline:   {"连接中断", "cloud-off"},
	ConnectionUnknown:   {"连接状态未知", "help"},
}

var controlSentences = map[ControlPlaneStatus]StatusSentence{
	ControlOnline:          {"控制面在线", "check"},
	ControlDegradedOffline: {"控制面离线 / 节点直连可用", "cloud-off"},
	ControlReconnecting:    {"正在重连", "sync"},
}

var freshnessSentences = map[Freshness]StatusSentence{
	Fresh:   {"最新", "check"},
	Stale:   {"信息可能过期", "history"},
	Offline: {"离线", "cloud-off"},
}

// StatusText returns the single shared text/icon pair for a vocabulary value.
func StatusText(v string) StatusSentence {
	if s, ok := connectionSentences[ConnectionStatus(v)]; ok {
		return s
	}
	if s, ok := controlSentences[ControlPlaneStatus(v)]; ok {
		return s
	}
	if s, ok := freshnessSentences[Freshness(v)]; ok {
		return s
	}
	return StatusSentence{Label: v, Icon: "help"}
}

// StatusDictionary is the complete shared user vocabulary for clients.
func StatusDictionary() []StatusSentence {
	out := make([]StatusSentence, 0, len(connectionSentences)+len(controlSentences)+len(freshnessSentences))
	for _, s := range connectionSentences {
		out = append(out, s)
	}
	for _, s := range controlSentences {
		out = append(out, s)
	}
	for _, s := range freshnessSentences {
		out = append(out, s)
	}
	return out
}

// Diagnostics is collapsed by default and carries only redacted internal
// details. Secret-bearing values never enter this structure.
type Diagnostics struct {
	ConnectionPath  string   `json:"connection_path,omitempty"`
	CandidateSource string   `json:"candidate_source,omitempty"`
	ReasonCode      string   `json:"reason_code,omitempty"`
	DowngradeReason string   `json:"downgrade_reason,omitempty"`
	Attempts        []string `json:"attempts,omitempty"`
}

func (d Diagnostics) Redacted() Diagnostics {
	d.ConnectionPath = redact(d.ConnectionPath)
	d.CandidateSource = redact(d.CandidateSource)
	d.ReasonCode = redact(d.ReasonCode)
	d.DowngradeReason = redact(d.DowngradeReason)
	out := make([]string, 0, len(d.Attempts))
	for _, a := range d.Attempts {
		out = append(out, redact(a))
	}
	d.Attempts = out
	return d
}

func redact(s string) string {
	lower := strings.ToLower(s)
	for _, marker := range []string{"api_key", "private_key", "secret", "token", "password", "invite", "ssh", "-----begin"} {
		if strings.Contains(lower, marker) {
			return "[redacted]"
		}
	}
	return s
}

// PathError converts a stable path error to the user-visible result.
func PathError(code string, control ControlPlaneStatus, fresh Freshness, diag Diagnostics, used time.Duration) PathResultView {
	if code == "" {
		code = domain.CodePathUnavailable
	}
	if control == "" {
		control = ControlOnline
	}
	if fresh == "" {
		fresh = Stale
	}
	return PathResultView{
		Kind: ConnectionOffline, Source: code, Freshness: fresh, Control: control,
		Diagnostics:     diag.Redacted(),
		DowngradeReason: code,
		Retryable:       true,
		UserText:        UserText(code),
		BudgetUsedMs:    used.Milliseconds(),
	}
}

// FormatAttempt produces a stable, address-free attempt record. The address
// is represented only by a short digest computed by the caller.
func FormatAttempt(nodeID, kind, source, addressDigest, code string, success bool, durationMs int64) string {
	return fmt.Sprintf("%s|%s|%s|%s|%t|%s|%dms", nodeID, kind, source, addressDigest, success, code, durationMs)
}
