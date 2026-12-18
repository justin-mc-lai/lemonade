package mobile

import (
	"context"
	"crypto/ed25519"
	"crypto/rand"
	"crypto/sha256"
	"database/sql"
	"encoding/hex"
	"errors"
	"strings"
	"sync"
	"time"

	"connectrpc.com/connect"

	desktop "github.com/lemonade-app/lemonade/frontend/desktop/backend"
	"github.com/lemonade-app/lemonade/internal/client"
	"github.com/lemonade-app/lemonade/internal/discovery"
	"github.com/lemonade-app/lemonade/internal/domain"
	"github.com/lemonade-app/lemonade/internal/keystore"
	"github.com/lemonade-app/lemonade/internal/localspace"
)

const (
	metaPairingKey    = "pairing"
	metaProjectionKey = "projection"
)

type pendingClaim struct {
	OpKey              string
	Token              string
	SpaceID            string
	SpaceLabel         string
	AuthorityPublicKey string
	RelayURL           string
	QRHints            []client.QRHint
}

type Service struct {
	cfg           Config
	clock         domain.Clock
	db            *mobileDB
	identity      *client.Identity
	control       *client.Control
	gate          *client.ControlGate
	conn          *client.Connector
	mu            sync.Mutex
	meta          PairingMeta
	proj          MobileProjection
	superbotCache *MobileSuperBotProjection
	pending       map[string]pendingClaim
	discovery     discovery.Transport
}

func NewService(ctx context.Context, cfg Config) (*Service, error) {
	if cfg.DataDir == "" || cfg.ControlSocket == "" {
		return nil, domain.Err(domain.CodeInvalidPayload)
	}
	if cfg.Clock == nil {
		cfg.Clock = domain.RealClock{}
	}
	if cfg.OfflineGrace <= 0 {
		cfg.OfflineGrace = 72 * time.Hour
	}
	if cfg.ReadTTL <= 0 {
		cfg.ReadTTL = 5 * time.Minute
	}
	if cfg.ConfirmTimeout <= 0 {
		cfg.ConfirmTimeout = 3 * time.Second
	}
	if cfg.KeysDir == "" {
		cfg.KeysDir = cfg.DataDir + "/keys"
	}
	db, err := openMobileDB(ctx, cfg.DataDir)
	if err != nil {
		return nil, err
	}
	s := &Service{
		cfg: cfg, clock: cfg.Clock, db: db, pending: map[string]pendingClaim{},
		discovery: cfg.Discovery,
	}
	if ok, err := db.getJSON(ctx, metaPairingKey, &s.meta); err != nil {
		_ = db.Close()
		return nil, err
	} else if ok {
		s.meta.DeviceID = strings.TrimSpace(s.meta.DeviceID)
	}
	if s.meta.DeviceID == "" {
		deviceID := strings.TrimSpace(cfg.DeviceID)
		if deviceID == "" {
			deviceID = "mob_" + randomHex(8)
		}
		s.meta.DeviceID = deviceID
		if err := db.setJSON(ctx, metaPairingKey, s.meta); err != nil {
			_ = db.Close()
			return nil, err
		}
	}
	ks, err := keystore.NewFileKeyStore(cfg.KeysDir)
	if err != nil {
		_ = db.Close()
		return nil, err
	}
	identity, err := client.LoadOrCreateIdentity(ctx, ks, s.meta.DeviceID)
	if err != nil {
		_ = db.Close()
		return nil, err
	}
	s.identity = identity
	s.control = client.DialControl(cfg.ControlSocket)
	if ok, err := db.getJSON(ctx, metaProjectionKey, &s.proj); err != nil {
		_ = db.Close()
		return nil, err
	} else if !ok {
		s.proj = MobileProjection{PairingState: "unpaired", Freshness: string(localspace.Stale), ControlPlaneStatus: string(localspace.ControlOnline), Nodes: []MobileNodeSummary{}, Tickets: []MobileTicketSummary{}, PendingRefresh: []string{}}
	}
	if s.proj.Nodes == nil {
		s.proj.Nodes = []MobileNodeSummary{}
	}
	if s.proj.Tickets == nil {
		s.proj.Tickets = []MobileTicketSummary{}
	}
	if s.proj.PendingRefresh == nil {
		s.proj.PendingRefresh = []string{}
	}
	normalizeProjectionVocab(&s.proj)
	pending, err := db.loadPendingClaims(ctx)
	if err != nil {
		_ = db.Close()
		return nil, err
	}
	s.pending = pending
	if s.meta.SpaceID == "" && len(s.pending) > 0 {
		s.seedPendingMetaLocked()
	}
	if err := s.setupRuntimeLocked(); err != nil {
		_ = db.Close()
		return nil, err
	}
	if s.meta.SpaceID != "" && s.conn != nil {
		graceExpired := s.proj.LastSyncAt > 0 &&
			s.nowMillis()-s.proj.LastSyncAt > s.cfg.OfflineGrace.Milliseconds()
		hasCache := s.conn.Cache().Source() != ""
		cacheExpired := hasCache && s.conn.Cache().Expired()
		if s.hasPendingClaimLocked() {
			// A pending claim is not an active credential: a restart before the
			// owner confirms must not turn it into a revoked/expired pairing.
			p := s.proj
			p.SpaceID = s.meta.SpaceID
			p.SpaceLabel = s.meta.SpaceLabel
			p.Member = nil
			p.Nodes = []MobileNodeSummary{}
			p.Tickets = []MobileTicketSummary{}
			p.PendingRefresh = []string{}
			p.ErrorCode = ""
			p.NextAction = nil
			p.Freshness = string(localspace.Stale)
			p.ControlPlaneStatus = s.controlStatusLocked()
			p.PairingState = s.derivedPairingStateLocked()
			s.saveProjectionLocked(ctx, p)
		} else if cacheExpired || graceExpired {
			_ = s.gate.Offline()
			s.clearProjectionLocked(ctx, "revoked", "", domain.CodeCredentialExpired)
		} else if s.proj.Freshness == string(localspace.Fresh) {
			// A restarted process only holds a cache until a new verified signed
			// read succeeds; never present persisted data as freshly synced.
			s.proj.Freshness = string(localspace.Stale)
			s.saveProjectionLocked(ctx, s.proj)
		}
	}
	return s, nil
}

func (s *Service) hasPendingClaimLocked() bool {
	if len(s.pending) > 0 {
		return true
	}
	if s.meta.ClaimID == "" || s.meta.MemberState == domain.StatusActive {
		return false
	}
	if s.meta.ClaimState == domain.ClaimExpired || s.meta.ClaimState == domain.ClaimRejected {
		return false
	}
	return s.meta.ClaimState == domain.ClaimPending || s.meta.ClaimState == "" || s.meta.MemberState == "pending"
}

func randomHex(n int) string {
	b := make([]byte, n)
	if _, err := rand.Read(b); err != nil {
		return hex.EncodeToString([]byte(time.Now().String()))
	}
	return hex.EncodeToString(b)
}

func (s *Service) Close() error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.db != nil {
		return s.db.Close()
	}
	return nil
}

func (s *Service) setupRuntimeLocked() error {
	auth, ok := parseHex32(s.meta.AuthorityPublicKey)
	if s.meta.SpaceID == "" || !ok {
		s.control.SetGate(nil)
		s.gate = nil
		s.conn = nil
		return nil
	}
	versions := localspace.VersionState{DirectorySeq: s.proj.DirectorySeq, AuthVersion: s.proj.AuthVersion}
	gate, err := client.NewControlGate(s.control, s.identity, s.meta.SpaceID, auth, s.cfg.OfflineGrace, versions)
	if err != nil {
		return err
	}
	if s.proj.LastSyncAt > 0 {
		gate.RestoreLastSync(time.UnixMilli(s.proj.LastSyncAt))
	}
	s.gate = gate
	s.control.SetGate(gate)
	relayURL := s.cfg.RelayURL
	if relayURL == "" {
		relayURL = s.meta.RelayURL
	}
	qrHints := append([]client.QRHint(nil), s.cfg.QRHints...)
	qrHints = append(qrHints, s.meta.QRHints...)
	cachePath := s.cfg.DataDir + "/directory-" + shortHash(s.meta.SpaceID) + ".json"
	conn, err := client.NewConnector(client.ConnectorConfig{
		SpaceID: s.meta.SpaceID, AuthorityPublicKey: auth, Device: s.identity,
		Control: s.control, Clock: s.clock, CachePath: cachePath, ReadRequestTTL: s.cfg.ReadTTL,
		Discovery: s.discovery, QRHints: qrHints, RelayURL: relayURL, RelayTLSConfig: s.cfg.RelayTLSConfig,
		Budget: s.cfg.Budget,
	})
	if err != nil {
		// A stale cache for another Space/key is not a reason to start paired;
		// fail closed and keep the pairing metadata for an explicit rescan.
		s.conn = nil
		return err
	}
	s.conn = conn
	return nil
}

func parseHex32(v string) ([]byte, bool) {
	b, err := hex.DecodeString(strings.TrimSpace(v))
	if err != nil || len(b) != 32 {
		return nil, false
	}
	return b, true
}

func shortHash(v string) string {
	sum := sha256.Sum256([]byte(v))
	return hex.EncodeToString(sum[:6])
}

func (s *Service) nowMillis() int64 { return domain.NowMillis(s.clock) }

func (s *Service) readWindow() (int64, int64) {
	now := s.nowMillis()
	return now, now + int64(s.cfg.ReadTTL/time.Millisecond)
}

func (s *Service) pairingViewLocked() MobilePairingView {
	v := MobilePairingView{
		InviteID: s.meta.InviteID, ClaimID: s.meta.ClaimID, SpaceID: s.meta.SpaceID,
		SpaceLabel: s.meta.SpaceLabel, PendingDeviceID: s.meta.PendingDeviceID,
		InviteState: s.meta.InviteState, ClaimState: s.meta.ClaimState,
		ExpiresAt: s.meta.ExpiresAt, State: "unpaired", StepsRequired: 2,
	}
	if s.meta.SpaceID == "" {
		v.NextAction = ptrAction(action("scan", "scan", "扫码或粘贴邀请", "/pair"))
		return v
	}
	if s.proj.PairingState == "revoked" || s.proj.ErrorCode == domain.CodeCredentialExpired {
		v.State = "revoked"
		v.Member = s.proj.Member
		code := s.proj.ErrorCode
		if code == "" {
			code = domain.CodeMembershipRevoked
		}
		v.NextAction = ptrAction(guidanceFor(code).NextAction)
		return v
	}
	if s.proj.Member != nil {
		v.Member = s.proj.Member
		switch s.proj.Member.MemberState {
		case domain.StatusActive:
			v.State = "active"
			v.CanConfirm = s.isActiveOwnerLocked(s.meta.SpaceID)
			v.NextAction = ptrAction(action("refresh", "refresh", "刷新", "/api/refresh"))
			return v
		case domain.StatusRevoked:
			v.State = "revoked"
			v.NextAction = ptrAction(guidanceFor(domain.CodeMembershipRevoked).NextAction)
			return v
		}
	}
	if s.meta.ClaimID != "" && (s.meta.ClaimState == domain.ClaimPending || s.meta.ClaimState == "") {
		v.State = "confirming_owner"
		if s.meta.ClaimState == "" {
			v.ClaimState = domain.ClaimPending
		}
		if s.meta.InviteState == "" {
			v.InviteState = domain.InviteClaimed
		}
		v.CanConfirm = s.isActiveOwnerLocked(s.meta.SpaceID)
		v.NextAction = ptrAction(action("wait_owner", "refresh", "等待确认", "/api/pairing"))
		return v
	}
	if s.meta.ClaimID != "" && s.meta.ClaimState == domain.ClaimExpired {
		v.State = "unpaired"
		v.NextAction = ptrAction(guidanceFor(domain.CodeInviteExpired).NextAction)
		return v
	}
	v.NextAction = ptrAction(action("scan", "scan", "扫码或粘贴邀请", "/pair"))
	return v
}

func (s *Service) isActiveOwnerLocked(spaceID string) bool {
	if s.proj.Member == nil || s.proj.Member.SpaceID != spaceID {
		return false
	}
	return s.proj.Member.MemberState == domain.StatusActive && s.proj.Member.Role == string(domain.RoleOwner)
}

func ptrAction(a desktop.NextAction) *desktop.NextAction { return &a }

func (s *Service) controlStatusLocked() string {
	if s.gate == nil {
		return string(localspace.ControlOnline)
	}
	return string(s.gate.State().State)
}

func (s *Service) isGateOfflineLocked() bool {
	return s.gate != nil && !s.gate.AllowGlobalWrite()
}

func codeOf(err error, fallback string) string {
	if err == nil {
		return ""
	}
	if de, ok := domain.AsError(err); ok && de.Code != "" {
		return de.Code
	}
	if mapped := client.DomainErrorFromConnect(err); mapped != nil {
		if de, ok := domain.AsError(mapped); ok && de.Code != "" {
			return de.Code
		}
	}
	var ce *connect.Error
	if errors.As(err, &ce) {
		switch ce.Code() {
		case connect.CodeUnavailable, connect.CodeUnknown:
			return fallback
		case connect.CodeDeadlineExceeded, connect.CodeCanceled:
			return fallback
		}
	}
	if errors.Is(err, context.DeadlineExceeded) || errors.Is(err, context.Canceled) {
		return fallback
	}
	return fallback
}

func isControlUnreachableErr(err error) bool {
	if err == nil {
		return false
	}
	if de, ok := domain.AsError(err); ok && (de.Code == domain.CodeControlPlaneOffline || de.Code == domain.CodePathUnavailable) {
		return true
	}
	var ce *connect.Error
	if errors.As(err, &ce) {
		switch ce.Code() {
		case connect.CodeUnavailable, connect.CodeUnknown, connect.CodeDeadlineExceeded:
			return true
		}
	}
	return errors.Is(err, context.DeadlineExceeded)
}

func (s *Service) nodeReadRequest(nodeID, kind, targetID string) (domain.ReadRequest, error) {
	issued, expires := s.readWindow()
	return s.identity.SignedReadRequest(domain.SignerKindDevice, s.meta.SpaceID, domain.TargetServiceNode, kind, targetID, nil, issued, expires)
}

func (s *Service) audit(ctx context.Context, actor, action, targetKind, targetID, basis, result, reason, corr string) {
	_ = s.db.appendAudit(ctx, AuditEntry{
		At: s.nowMillis(), Actor: actor, Action: action, TargetKind: targetKind, TargetID: targetID,
		Basis: basis, Result: result, ReasonCode: reason, CorrelationID: corr,
	})
}

func (s *Service) auditTx(ctx context.Context, tx *sql.Tx, actor, action, targetKind, targetID, basis, result, reason, corr string) error {
	return appendAuditTx(ctx, tx, AuditEntry{
		At: s.nowMillis(), Actor: actor, Action: action, TargetKind: targetKind, TargetID: targetID,
		Basis: basis, Result: result, ReasonCode: reason, CorrelationID: corr,
	})
}

func (s *Service) memberFromSnapshot(signed *domain.SignedSnapshot) (*MobileMember, *domain.DirectorySnapshot, error) {
	auth, _ := parseHex32(s.meta.AuthorityPublicKey)
	now := s.nowMillis()
	snap, err := domain.VerifyDirectorySnapshot(ed25519.PublicKey(auth), signed.Blob, signed.Signature)
	if err != nil {
		return nil, nil, domain.Err(domain.CodeInvalidSignature)
	}
	if snap.SpaceID != s.meta.SpaceID || signed.SpaceID != "" && signed.SpaceID != s.meta.SpaceID {
		return nil, nil, domain.Err(domain.CodeSpaceMismatch)
	}
	member, err := localspace.MemberFromSnapshot(signed, auth, s.identity.ID, now)
	if err != nil {
		return nil, nil, err
	}
	scope := make([]string, 0, len(member.NodeScope.NodeIDs))
	if member.NodeScope.All {
		scope = append(scope, "*")
	} else {
		scope = append(scope, member.NodeScope.NodeIDs...)
	}
	return &MobileMember{
		SpaceID: member.SpaceID, DeviceID: member.DeviceID, MemberState: member.MemberState,
		Role: member.Role, NodeScope: scope, AuthVersion: member.AuthVersion,
		DirectorySeq: member.DirectorySeq, CredentialExpiresAt: member.CredentialExpiresAt,
		AuthorityPublicKey: s.meta.AuthorityPublicKey,
	}, snap, nil
}

func sanitizeDiagnosticText(v string) string {
	if v == "" {
		return ""
	}
	v = localspace.Diagnostics{ConnectionPath: v}.Redacted().ConnectionPath
	replacer := strings.NewReplacer(
		"mdns", "local", "mDNS", "local", "endpoint", "hint", "Endpoint", "Hint",
		"noise", "secure", "Noise", "secure", "TXT", "meta", "txt", "meta",
		"provider", "agent", "Provider", "Agent", "API Key", "secret", "api_key", "secret",
		"worktree", "workspace", "node_id", "id", "ticket_id", "id", "attempt_id", "id",
		"协议", "规则", "租约", "占用", "票据", "凭据", "模型密钥", "密钥",
	)
	return replacer.Replace(v)
}

func diagnosticsView(d localspace.Diagnostics, usedMs int64) DiagnosticsView {
	red := d.Redacted()
	out := DiagnosticsView{
		ConnectionPath:  sanitizeDiagnosticText(red.ConnectionPath),
		CandidateSource: sanitizeDiagnosticText(red.CandidateSource),
		ReasonCode:      red.ReasonCode, DowngradeReason: red.DowngradeReason,
		BudgetUsedMs: usedMs, Redacted: true,
	}
	for _, a := range red.Attempts {
		out.Attempts = append(out.Attempts, sanitizeDiagnosticText(a))
	}
	return out
}

func diagnosticsFromView(v localspace.PathResultView) DiagnosticsView {
	return diagnosticsView(v.Diagnostics, v.BudgetUsedMs)
}

func normalizeConnection(v localspace.PathResultView) (string, string, string) {
	kind := string(v.Kind)
	switch v.Kind {
	case localspace.ConnectionDirectLAN, "lan":
		kind = string(localspace.ConnectionDirectLAN)
	case localspace.ConnectionTailscale:
		kind = string(localspace.ConnectionTailscale)
	case localspace.ConnectionRelay:
		kind = string(localspace.ConnectionRelay)
	case localspace.ConnectionOffline:
		kind = string(localspace.ConnectionOffline)
	default:
		kind = string(localspace.ConnectionUnknown)
	}
	label := v.UserText
	if label == "" {
		label = localspace.StatusText(kind).Label
	}
	icon := localspace.StatusText(kind).Icon
	return kind, label, icon
}
