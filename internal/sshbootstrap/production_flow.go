package sshbootstrap

import (
	"bytes"
	"context"
	"crypto/ed25519"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"sync"
	"time"

	"github.com/lemonade-app/lemonade/internal/client"
	"github.com/lemonade-app/lemonade/internal/domain"
	"github.com/lemonade-app/lemonade/internal/transport"
)

var (
	safeBootstrapID = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9._-]{0,95}$`)
	safeVersion     = regexp.MustCompile(`^[0-9A-Za-z][0-9A-Za-z._-]{0,63}$`)
	safeNodeID      = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9._-]{0,95}$`)
	safeAlias       = regexp.MustCompile(`^[A-Za-z0-9_][A-Za-z0-9_.@:-]{0,127}$`)
)

// sessionHandle is the single-connection surface used by the production flow.
// Production uses *RemoteSession; tests inject a deterministic implementation.
type sessionHandle interface {
	RPC(ctx context.Context, op string, args ...string) (remoteResult, error)
	RPCWithBlob(ctx context.Context, op string, args []string, blob []byte) (remoteResult, error)
	Alive() bool
	Close()
}

// ProductionFlowConfig configures the real desktop bootstrap flow. Every
// dependency is a production adapter: system OpenSSH via StartRemoteSession,
// the change 1 control service over its local protocol, and a release channel
// verified with a pinned Ed25519 key.
type ProductionFlowConfig struct {
	DataDir string

	SpaceID           string
	DeviceID          string
	OperatorTag       string
	TargetRegion      string
	PermissionCeiling string
	RequestedRole     string

	AuthorityPublicKey ed25519.PublicKey
	DeviceIdentity     *client.Identity
	Control            ProductionControl
	ReleaseSource      ReleaseSource

	SSHConfigRunner   CommandRunner
	StartSession      func(Target, ResolvedTarget) (sessionHandle, error)
	RelayURL          string
	RelayToken        string
	DirectListen      []string
	NodeControlSocket string
	NodeName          string
	Clock             domain.Clock
	HealthTimeout     time.Duration
}

// ProductionFlow persists jobs under DataDir and owns at most one live system
// SSH session per bootstrap attempt. The session is held in memory from probe
// through health check and is always closed on terminal outcomes.
type ProductionFlow struct {
	cfg      ProductionFlowConfig
	verifier *ArtifactVerifier
	store    *JobStore
	secDir   string
	secretMu sync.Mutex
	mu       sync.Mutex
	sessions map[string]sessionHandle
	locks    map[string]*sync.Mutex
}

func NewProductionFlow(cfg ProductionFlowConfig) (*ProductionFlow, error) {
	if cfg.DataDir == "" || cfg.SpaceID == "" || cfg.DeviceID == "" {
		return nil, errors.New("incomplete production bootstrap config")
	}
	if len(cfg.AuthorityPublicKey) != ed25519.PublicKeySize {
		return nil, errors.New("invalid authority public key")
	}
	if cfg.DeviceIdentity == nil || cfg.DeviceIdentity.ID != cfg.DeviceID ||
		len(cfg.DeviceIdentity.EdPriv) != ed25519.PrivateKeySize ||
		len(cfg.DeviceIdentity.XPriv) != 32 {
		return nil, errors.New("invalid device identity")
	}
	if cfg.Control == nil {
		return nil, errors.New("missing control service")
	}
	if cfg.ReleaseSource == nil {
		return nil, errors.New("missing release channel")
	}
	verifier, err := NewArtifactVerifier()
	if err != nil {
		return nil, err
	}
	if cfg.SSHConfigRunner == nil {
		cfg.SSHConfigRunner = ExecRunner{}
	}
	if cfg.StartSession == nil {
		cfg.StartSession = func(target Target, resolved ResolvedTarget) (sessionHandle, error) {
			return StartRemoteSession(target, resolved)
		}
	}
	if cfg.OperatorTag == "" {
		cfg.OperatorTag = cfg.DeviceID
	}
	if cfg.TargetRegion == "" {
		cfg.TargetRegion = "local"
	}
	if cfg.PermissionCeiling == "" {
		cfg.PermissionCeiling = string(domain.RoleCollaborator)
	}
	if cfg.RequestedRole == "" {
		cfg.RequestedRole = cfg.PermissionCeiling
	}
	if cfg.NodeName == "" {
		cfg.NodeName = "lemonade-node"
	}
	if cfg.NodeControlSocket == "" {
		return nil, errors.New("missing node control socket")
	}
	if len(cfg.DirectListen) == 0 {
		cfg.DirectListen = []string{"127.0.0.1:0"}
	}
	for _, addr := range cfg.DirectListen {
		if err := validateBootstrapListen(addr); err != nil {
			return nil, err
		}
	}
	if cfg.HealthTimeout <= 0 {
		cfg.HealthTimeout = 20 * time.Second
	}
	if cfg.Clock == nil {
		cfg.Clock = domain.RealClock{}
	}
	store, err := NewJobStore(filepath.Join(cfg.DataDir, "bootstrap", "jobs"))
	if err != nil {
		return nil, err
	}
	secDir := filepath.Join(cfg.DataDir, "bootstrap-secrets")
	if err := os.MkdirAll(secDir, 0o700); err != nil {
		return nil, err
	}
	return &ProductionFlow{
		cfg: cfg, verifier: verifier, store: store, secDir: secDir,
		sessions: map[string]sessionHandle{}, locks: map[string]*sync.Mutex{},
	}, nil
}

func validateBootstrapListen(addr string) error {
	host, port, err := net.SplitHostPort(addr)
	if err != nil || host == "" || port == "" {
		return errors.New("invalid direct listen address")
	}
	if host == "0.0.0.0" || host == "::" || host == "[::]" {
		return errors.New("wildcard direct listen address is not allowed")
	}
	if port != "0" {
		if _, err := net.LookupPort("tcp", port); err != nil {
			return errors.New("invalid direct listen port")
		}
	}
	return nil
}

func (f *ProductionFlow) now() time.Time {
	if f.cfg.Clock == nil {
		return time.Now()
	}
	return f.cfg.Clock.Now()
}

func (f *ProductionFlow) nowMillis() int64 { return f.now().UnixMilli() }

func (f *ProductionFlow) lockFor(id string) *sync.Mutex {
	f.mu.Lock()
	defer f.mu.Unlock()
	l := f.locks[id]
	if l == nil {
		l = &sync.Mutex{}
		f.locks[id] = l
	}
	return l
}

func validateTarget(target Target) error {
	if target.Alias != "" {
		if !safeAlias.MatchString(target.Alias) || strings.HasPrefix(target.Alias, "-") {
			return fail(CodeConfigParseFailed, "parse_target")
		}
		return nil
	}
	if target.User == "" || target.Host == "" || strings.HasPrefix(target.User, "-") || strings.HasPrefix(target.Host, "-") {
		return fail(CodeConfigParseFailed, "parse_target")
	}
	if strings.ContainsAny(target.User+target.Host, " \t\r\n\"'\\$`;&|<>") {
		return fail(CodeConfigParseFailed, "parse_target")
	}
	return nil
}

func targetIdentity(t Target) string {
	if t.Alias != "" {
		return "alias:" + t.Alias
	}
	port := t.Port
	if port == 0 {
		port = 22
	}
	return fmt.Sprintf("manual:%s@%s:%d", t.User, t.Host, port)
}

func deterministicBootstrapID(spaceID, deviceID string, t Target) string {
	sum := sha256.Sum256([]byte(spaceID + "\x00" + deviceID + "\x00" + targetIdentity(t)))
	return "bs_" + hex.EncodeToString(sum[:12])
}

func validateBootstrapID(id string) error {
	if !safeBootstrapID.MatchString(id) || strings.Contains(id, "..") {
		return fail(domain.CodeInvalidPayload, "bootstrap_id")
	}
	return nil
}

// Prepare resolves the target via system ssh -G, opens the single SSH session,
// runs the read-only fixed probe, fetches and verifies the configured release
// artifact, and persists a confirmation-bound plan. It performs no remote
// write and no privilege escalation.
func (f *ProductionFlow) Prepare(ctx context.Context, requestedBootstrapID string, target Target) (*NodeBootstrap, InstallPlan, error) {
	if err := validateTarget(target); err != nil {
		return nil, InstallPlan{}, err
	}
	bootstrapID := strings.TrimSpace(requestedBootstrapID)
	if bootstrapID == "" {
		bootstrapID = deterministicBootstrapID(f.cfg.SpaceID, f.cfg.DeviceID, target)
	}
	if err := validateBootstrapID(bootstrapID); err != nil {
		return nil, InstallPlan{}, err
	}
	lock := f.lockFor(bootstrapID)
	lock.Lock()
	defer lock.Unlock()

	if existing, err := f.store.Load(bootstrapID); err == nil && existing != nil {
		if existing.State == StateCompleted {
			return existing, installPlanOf(existing), fail(CodeTicketReused, "prepare")
		}
		// Retry resumes from the persisted job. Re-probing would create a new
		// plan and lose retry_stage, so only the stored state advances.
		if existing.Plan != nil {
			return existing, *existing.Plan, nil
		}
		if existing.Result.RetryStage != "" {
			code := existing.Result.ErrorCode
			if code == "" {
				code = domain.CodeInvalidState
			}
			return existing, InstallPlan{}, fail(code, existing.Result.RetryStage)
		}
	}
	job := NewNodeBootstrap(bootstrapID, f.cfg.SpaceID, f.cfg.DeviceID, f.cfg.OperatorTag, target)
	if err := job.Transition(StateProbing, "probe"); err != nil {
		return job, InstallPlan{}, fail(domain.CodeInvalidState, "probe")
	}
	if err := f.store.Save(job); err != nil {
		return job, InstallPlan{}, err
	}
	failProbe := func(code, stage string, sharedErr error) (*NodeBootstrap, InstallPlan, error) {
		job.Result.ErrorCode = code
		job.Result.RetryStage = stage
		job.CloseSSH(f.now())
		if code == CodeHostKeyChanged {
			_ = job.Transition(StateHostKeyChanged, "host_key_changed")
		} else if code == CodeNodeConflict && job.State == StateProbing {
			_ = job.Transition(StateConflict, "conflict")
		} else if contains(AllowedTransitions[job.State], StateFailed) {
			_ = job.Transition(StateFailed, stage)
		}
		_ = f.store.Save(job)
		if sharedErr == nil {
			sharedErr = fail(code, stage)
		}
		return job, InstallPlan{}, sharedErr
	}

	resolved, err := ResolveTarget(ctx, f.cfg.SSHConfigRunner, target)
	if err != nil {
		code := codeOf(err, CodeConfigParseFailed)
		return failProbe(code, "resolve_target", fail(code, "resolve_target"))
	}
	session, err := f.cfg.StartSession(target, resolved)
	if err != nil {
		code := codeOf(err, CodeSSHConnectFailed)
		job.HostVerification = HostVerification{State: HostKeyUnknown}
		return failProbe(code, "ssh_session", fail(code, "ssh_session"))
	}
	job.SSH.SessionID = "ssh_" + bootstrapID
	job.SSH.ConnectedAt = f.now().UTC().Format(time.RFC3339Nano)

	probeCtx, cancelProbe := context.WithTimeout(ctx, 2*time.Minute)
	probeRes, err := session.RPC(probeCtx, "PROBE")
	cancelProbe()
	if err != nil {
		code := codeOf(err, CodeSSHConnectFailed)
		session.Close()
		ver := HostVerification{State: HostKeyUnknown}
		if code == CodeHostKeyChanged {
			ver = HostVerification{State: HostKeyChanged, Changed: true}
		}
		job.HostVerification = ver
		return failProbe(code, "ssh_session", err)
	}
	if probeRes.RC != 0 {
		session.Close()
		return failProbe(CodeSSHConnectFailed, "probe", fail(CodeSSHConnectFailed, "probe"))
	}
	probe := ParseProbeOutput(string(probeRes.Body))
	job.HostVerification = HostVerification{State: HostKeyVerified, Confirmed: true}
	job.SSH.HostVerified = true

	if probe.OS != "darwin" && probe.OS != "linux" {
		closeAndForget(f, session, bootstrapID)
		return failProbe(CodeUnsupportedOS, "probe", fail(CodeUnsupportedOS, "probe"))
	}
	if probe.ExistingNodeIdentity != "" && probe.ExistingNodeIdentity != job.SpaceID {
		closeAndForget(f, session, bootstrapID)
		return failProbe(CodeNodeConflict, "conflict", fail(CodeNodeConflict, "probe"))
	}
	if probe.RunUser != probe.SSHLoginUser {
		closeAndForget(f, session, bootstrapID)
		return failProbe(CodeMissingSudo, "probe", fail(CodeMissingSudo, "probe"))
	}
	release, err := f.cfg.ReleaseSource.Fetch(ctx)
	if err != nil {
		closeAndForget(f, session, bootstrapID)
		code := codeOf(err, CodeArtifactSignatureInvalid)
		return failProbe(code, "release_source", fail(code, "release_source"))
	}
	if err := f.verifier.VerifyPackage(release.Signed, release.Payload); err != nil {
		closeAndForget(f, session, bootstrapID)
		code := codeOf(err, CodeArtifactSignatureInvalid)
		return failProbe(code, "release_verify", fail(code, "release_verify"))
	}
	if !safeVersion.MatchString(release.Signed.Manifest.Version) {
		closeAndForget(f, session, bootstrapID)
		return failProbe(CodeArtifactSignatureInvalid, "release_version", fail(CodeArtifactSignatureInvalid, "release_version"))
	}
	plan := InstallPlan{
		OS: probe.OS, Arch: probe.Arch, DiskOK: probe.DiskOK,
		NetworkPaths:          append([]string(nil), probe.NetworkPaths...),
		ExistingDaemonVersion: probe.ExistingDaemonVersion,
		ExistingNodeIdentity:  probe.ExistingNodeIdentity,
		InstallDir:            probe.InstallDir, ServiceMode: probe.ServiceMode,
		RunUser: probe.RunUser, SUDORequired: probe.SUDORequired,
		Writes:           append([]string(nil), probe.Writes...),
		ServiceChanges:   append([]string(nil), probe.ServiceChanges...),
		EnrollmentAction: probe.EnrollmentAction,
		Rollback:         probe.Rollback, Uninstall: probe.Uninstall,
		ArtifactName: release.Signed.Manifest.Name, ArtifactVersion: release.Signed.Manifest.Version,
		ArtifactSHA256: release.Signed.Manifest.SHA256, ArtifactPlatform: release.Signed.Manifest.Platform,
		ArtifactArch:   release.Signed.Manifest.Arch,
		SignatureState: SignatureVerified, ChecksumVerified: true,
	}
	job.Plan = &plan
	if err := job.Transition(StatePendingConfirm, "confirm"); err != nil {
		closeAndForget(f, session, bootstrapID)
		return failProbe(domain.CodeInvalidState, "probe", err)
	}
	f.mu.Lock()
	f.sessions[bootstrapID] = session
	f.mu.Unlock()
	if err := f.store.Save(job); err != nil {
		f.closeSession(bootstrapID)
		return job, plan, err
	}
	return job, plan, nil
}

func installPlanOf(job *NodeBootstrap) InstallPlan {
	if job != nil && job.Plan != nil {
		return *job.Plan
	}
	return InstallPlan{}
}

func closeAndForget(f *ProductionFlow, s sessionHandle, id string) {
	if s != nil {
		s.Close()
	}
	f.mu.Lock()
	delete(f.sessions, id)
	f.mu.Unlock()
}

func (f *ProductionFlow) takeSession(id string) sessionHandle {
	f.mu.Lock()
	defer f.mu.Unlock()
	s := f.sessions[id]
	delete(f.sessions, id)
	return s
}

func (f *ProductionFlow) closeSession(id string) {
	s := f.takeSession(id)
	if s != nil {
		s.Close()
	}
}

type ticketSecret struct {
	TicketID          string `json:"ticket_id"`
	Body              string `json:"body"`
	BootstrapID       string `json:"bootstrap_id"`
	DeviceTag         string `json:"device_tag"`
	OperatorTag       string `json:"operator_tag"`
	TargetRegion      string `json:"target_region"`
	PermissionCeiling string `json:"permission_ceiling"`
	IssuedAt          int64  `json:"issued_at"`
	ExpiresAt         int64  `json:"expires_at"`
}

func (s *ticketSecret) enrollment() *EnrollmentTicket {
	return &EnrollmentTicket{
		TicketID: s.TicketID, BootstrapID: s.BootstrapID,
		SpaceID: "", DeviceTag: s.DeviceTag, OperatorTag: s.OperatorTag,
		TargetRegion: s.TargetRegion, PermissionCeiling: s.PermissionCeiling,
		IssuedAt: time.UnixMilli(s.IssuedAt).UTC(), ExpiresAt: time.UnixMilli(s.ExpiresAt).UTC(),
		State: TicketIssued, Body: s.Body,
	}
}

func (f *ProductionFlow) secretPath(id string) string {
	return filepath.Join(f.secDir, id+".json")
}

func (f *ProductionFlow) saveTicketSecret(sec *ticketSecret) error {
	f.secretMu.Lock()
	defer f.secretMu.Unlock()
	b, err := json.Marshal(sec)
	if err != nil {
		return err
	}
	path := f.secretPath(sec.BootstrapID)
	tmp := path + ".tmp"
	if err := os.WriteFile(tmp, b, 0o600); err != nil {
		return err
	}
	return os.Rename(tmp, path)
}

func (f *ProductionFlow) loadTicketSecret(id string) (*ticketSecret, error) {
	f.secretMu.Lock()
	defer f.secretMu.Unlock()
	b, err := os.ReadFile(f.secretPath(id))
	if errors.Is(err, os.ErrNotExist) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	var sec ticketSecret
	if err := json.Unmarshal(b, &sec); err != nil {
		return nil, err
	}
	return &sec, nil
}

func (f *ProductionFlow) deleteTicketSecret(id string) {
	f.secretMu.Lock()
	defer f.secretMu.Unlock()
	_ = os.Remove(f.secretPath(id))
	_ = os.Remove(f.secretPath(id) + ".tmp")
}

func deviceTagFor(job *NodeBootstrap) string { return "target:" + job.BootstrapID }

func (f *ProductionFlow) ensureTicket(ctx context.Context, job *NodeBootstrap) (*ticketSecret, error) {
	if t := job.Ticket(); t != nil && t.Body != "" {
		return &ticketSecret{
			TicketID: t.TicketID, Body: t.Body, BootstrapID: t.BootstrapID,
			DeviceTag: t.DeviceTag, OperatorTag: t.OperatorTag,
			TargetRegion: t.TargetRegion, PermissionCeiling: t.PermissionCeiling,
			IssuedAt: t.IssuedAt.UnixMilli(), ExpiresAt: t.ExpiresAt.UnixMilli(),
		}, nil
	}
	sec, err := f.loadTicketSecret(job.BootstrapID)
	if err != nil {
		return nil, fail(domain.CodeInternal, "issue_ticket")
	}
	if sec != nil && sec.Body != "" {
		job.SetTicket(sec.enrollment())
		return sec, nil
	}
	res, err := f.cfg.Control.IssueEnrollmentTicket(ctx, TicketIssueRequest{
		SpaceID: job.SpaceID, BootstrapID: job.BootstrapID,
		DeviceTag: deviceTagFor(job), OperatorTag: f.cfg.OperatorTag,
		TargetRegion: f.cfg.TargetRegion, PermissionCeiling: f.cfg.PermissionCeiling,
	})
	if err != nil {
		return nil, err
	}
	if res.TicketID == "" || res.TicketBody == "" || res.Reissued {
		return nil, fail(CodeTicketReused, "issue_ticket")
	}
	sec = &ticketSecret{
		TicketID: res.TicketID, Body: res.TicketBody, BootstrapID: job.BootstrapID,
		DeviceTag: deviceTagFor(job), OperatorTag: f.cfg.OperatorTag,
		TargetRegion: f.cfg.TargetRegion, PermissionCeiling: f.cfg.PermissionCeiling,
		IssuedAt: res.IssuedAt, ExpiresAt: res.ExpiresAt,
	}
	if err := f.saveTicketSecret(sec); err != nil {
		return nil, err
	}
	job.SetTicket(sec.enrollment())
	return sec, nil
}

func (f *ProductionFlow) handoffTicket(ctx context.Context, job *NodeBootstrap) error {
	sec := job.Ticket()
	ticketID := ""
	if sec != nil {
		ticketID = sec.TicketID
	} else if loaded, err := f.loadTicketSecret(job.BootstrapID); err == nil && loaded != nil {
		ticketID = loaded.TicketID
	}
	if ticketID == "" {
		return nil
	}
	if err := f.cfg.Control.HandoffEnrollmentTicket(ctx, ticketID); err != nil {
		return err
	}
	job.HandoffTicket()
	f.deleteTicketSecret(job.BootstrapID)
	return nil
}

func (f *ProductionFlow) revokeUnusedTicket(ctx context.Context, job *NodeBootstrap) {
	sec := job.Ticket()
	ticketID := ""
	if sec != nil {
		ticketID = sec.TicketID
	} else if loaded, err := f.loadTicketSecret(job.BootstrapID); err == nil && loaded != nil {
		ticketID = loaded.TicketID
	}
	if ticketID != "" {
		_ = f.cfg.Control.RevokeEnrollmentTicket(ctx, ticketID)
	}
	job.HandoffTicket()
	f.deleteTicketSecret(job.BootstrapID)
}

func (f *ProductionFlow) liveSession(ctx context.Context, job *NodeBootstrap) (sessionHandle, error) {
	f.mu.Lock()
	s := f.sessions[job.BootstrapID]
	f.mu.Unlock()
	if s != nil && s.Alive() {
		return s, nil
	}
	if s != nil {
		s.Close()
	}
	resolved, err := ResolveTarget(ctx, f.cfg.SSHConfigRunner, job.Target)
	if err != nil {
		return nil, fail(CodeConfigParseFailed, "ssh_session")
	}
	s2, err := f.cfg.StartSession(job.Target, resolved)
	if err != nil {
		return nil, fail(CodeSSHConnectFailed, "ssh_session")
	}
	probeCtx, cancel := context.WithTimeout(ctx, 2*time.Minute)
	res, err := s2.RPC(probeCtx, "PROBE")
	cancel()
	if err != nil {
		s2.Close()
		return nil, err
	}
	if res.RC != 0 {
		s2.Close()
		return nil, fail(CodeSSHConnectFailed, "ssh_session")
	}
	probe := ParseProbeOutput(string(res.Body))
	if job.Plan != nil && (probe.OS != job.Plan.OS || probe.Arch != job.Plan.Arch || probe.ExistingDaemonVersion != job.Plan.ExistingDaemonVersion || probe.ExistingNodeIdentity != job.Plan.ExistingNodeIdentity) {
		s2.Close()
		return nil, fail(CodeArtifactSignatureInvalid, "plan_stale")
	}
	job.SSH.ConnectedAt = f.now().UTC().Format(time.RFC3339Nano)
	job.HostVerification = HostVerification{State: HostKeyVerified, Confirmed: true}
	job.SSH.HostVerified = true
	f.mu.Lock()
	f.sessions[job.BootstrapID] = s2
	f.mu.Unlock()
	return s2, nil
}

func (f *ProductionFlow) remoteInstall(ctx context.Context, session sessionHandle, s SignedManifest, payload []byte, plan InstallPlan) (bool, error) {
	manifestJSON, err := json.Marshal(s.Manifest)
	if err != nil {
		return false, fail(CodeArtifactSignatureInvalid, "install")
	}
	// The daemon re-verifies with its own compiled-in key; send no key over SSH.
	b64Len := ((len(payload) + 2) / 3) * 4
	args := []string{
		base64.StdEncoding.EncodeToString(manifestJSON),
		base64.StdEncoding.EncodeToString(s.Signature),
		s.Manifest.Version,
		base64.StdEncoding.EncodeToString([]byte(plan.ExistingNodeIdentity)),
		fmt.Sprintf("%d", b64Len),
	}
	installCtx, cancel := context.WithTimeout(ctx, 5*time.Minute)
	res, err := session.RPCWithBlob(installCtx, "INSTALL", args, payload)
	cancel()
	if err != nil {
		return false, err
	}
	switch res.RC {
	case 0:
		return true, nil
	case 2:
		// Same version and same identity: no write occurred, safe to proceed.
		return false, nil
	case 10:
		return false, fail(CodeArtifactSignatureInvalid, "remote_verify")
	case 11:
		return false, fail(CodeArtifactChecksumMismatch, "remote_verify")
	default:
		return true, fail(CodeServiceNotStarted, "install")
	}
}

type nodeProofJSON struct {
	NodeID        string `json:"node_id"`
	Name          string `json:"name"`
	Ed25519Public string `json:"ed25519_public"`
	X25519Public  string `json:"x25519_public"`
	Nonce         string `json:"nonce"`
	IssuedAt      int64  `json:"issued_at"`
	ExpiresAt     int64  `json:"expires_at"`
	NodeSignature string `json:"node_signature"`
}

func (f *ProductionFlow) remoteNodeProof(ctx context.Context, job *NodeBootstrap, session sessionHandle) (NodeIdentity, error) {
	args := []string{
		base64.StdEncoding.EncodeToString([]byte(job.SpaceID)),
		base64.StdEncoding.EncodeToString([]byte(f.cfg.NodeName)),
		base64.StdEncoding.EncodeToString([]byte(f.cfg.DeviceID)),
		base64.StdEncoding.EncodeToString([]byte("")),
	}
	proofCtx, cancel := context.WithTimeout(ctx, 2*time.Minute)
	res, err := session.RPC(proofCtx, "NODE_PROOF", args...)
	cancel()
	if err != nil {
		return NodeIdentity{}, err
	}
	if res.RC != 0 {
		return NodeIdentity{}, fail(CodeServiceNotStarted, "node_proof")
	}
	var out nodeProofJSON
	if err := json.Unmarshal(res.Body, &out); err != nil || !safeNodeID.MatchString(out.NodeID) {
		return NodeIdentity{}, fail(CodeNodeKeyMismatch, "node_proof")
	}
	edPub, err1 := base64.StdEncoding.DecodeString(out.Ed25519Public)
	xPub, err2 := base64.StdEncoding.DecodeString(out.X25519Public)
	sig, err3 := base64.StdEncoding.DecodeString(out.NodeSignature)
	if err1 != nil || err2 != nil || err3 != nil || len(edPub) != ed25519.PublicKeySize || len(xPub) != 32 || len(sig) != ed25519.SignatureSize {
		return NodeIdentity{}, fail(CodeNodeKeyMismatch, "node_proof")
	}
	return NodeIdentity{
		NodeID: out.NodeID, Name: out.Name, Ed25519Public: edPub, X25519Public: xPub,
		OwnerDeviceID: f.cfg.DeviceID, Nonce: out.Nonce, IssuedAt: out.IssuedAt,
		ExpiresAt: out.ExpiresAt, NodeSignature: sig,
	}, nil
}

type daemonBootstrapConfig struct {
	DataDir            string   `json:"data_dir"`
	Socket             string   `json:"socket"`
	KeysDir            string   `json:"keys_dir"`
	ControlSocket      string   `json:"control_socket"`
	SpaceID            string   `json:"space_id"`
	NodeID             string   `json:"node_id"`
	AuthorityPublicKey string   `json:"authority_public_key"`
	DirectListen       []string `json:"direct_listen"`
	TailscaleListen    []string `json:"tailscale_listen,omitempty"`
	RelayURL           string   `json:"relay_url,omitempty"`
	RelayTokenFile     string   `json:"relay_token_file,omitempty"`
}

func (f *ProductionFlow) provisionRemote(ctx context.Context, job *NodeBootstrap, session sessionHandle) error {
	nodeID := job.Result.NodeID
	if !safeNodeID.MatchString(nodeID) {
		return fail(domain.CodeInvalidState, "provision")
	}
	base := "~/.local/share/lemonade/node"
	cfg := daemonBootstrapConfig{
		DataDir: base, Socket: base + "/node.sock", KeysDir: base + "/keys",
		ControlSocket: f.cfg.NodeControlSocket, SpaceID: job.SpaceID, NodeID: nodeID,
		AuthorityPublicKey: hex.EncodeToString(f.cfg.AuthorityPublicKey),
		DirectListen:       append([]string(nil), f.cfg.DirectListen...),
		RelayURL:           f.cfg.RelayURL,
		RelayTokenFile:     base + "/relay-token",
	}
	if cfg.RelayURL == "" {
		cfg.RelayTokenFile = ""
	}
	cfgJSON, err := json.Marshal(cfg)
	if err != nil {
		return fail(domain.CodeInternal, "provision")
	}
	token := f.cfg.RelayToken
	args := []string{
		base64.StdEncoding.EncodeToString(cfgJSON),
		base64.StdEncoding.EncodeToString([]byte(token)),
		nodeID,
		base64.StdEncoding.EncodeToString([]byte(job.SpaceID)),
	}
	provCtx, cancel := context.WithTimeout(ctx, 2*time.Minute)
	res, err := session.RPC(provCtx, "PROVISION", args...)
	cancel()
	if err != nil {
		return err
	}
	if res.RC != 0 {
		return fail(CodeServiceNotStarted, "provision")
	}
	if f.cfg.RelayToken != "" {
		// Relay heartbeat is verified by the runtime path check through control
		// and transport; the token is never logged.
	}
	return nil
}

func (f *ProductionFlow) rollbackRemote(session sessionHandle, version, nodeID string) {
	if session == nil || !session.Alive() {
		return
	}
	if !safeVersion.MatchString(version) {
		version = ""
	}
	if nodeID != "" && !safeNodeID.MatchString(nodeID) {
		nodeID = ""
	}
	rctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	defer cancel()
	_, _ = session.RPC(rctx, "ROLLBACK", version, nodeID)
}

func (f *ProductionFlow) snapshotNode(ctx context.Context, spaceID, nodeID string) (*domain.NodeEntry, error) {
	snap, err := f.cfg.Control.GetDirectorySnapshot(ctx)
	if err != nil {
		return nil, err
	}
	if err := VerifyPinnedAuthority(f.cfg.AuthorityPublicKey, spaceID, snap); err != nil {
		return nil, err
	}
	dir, err := domain.VerifyDirectorySnapshot(f.cfg.AuthorityPublicKey, snap.Blob, snap.Signature)
	if err != nil {
		return nil, err
	}
	for i := range dir.Nodes {
		if dir.Nodes[i].NodeID == nodeID {
			return &dir.Nodes[i], nil
		}
	}
	return nil, domain.Err(domain.CodeNotFound)
}

func (f *ProductionFlow) waitForHealth(ctx context.Context, job *NodeBootstrap, nodeID string) (HealthCheck, error) {
	deadline := time.Now().Add(f.cfg.HealthTimeout)
	var lastErr error
	for {
		snapCtx, cancelSnap := context.WithTimeout(ctx, 5*time.Second)
		node, err := f.snapshotNode(snapCtx, job.SpaceID, nodeID)
		cancelSnap()
		if err != nil {
			lastErr = err
		} else if node.Status == domain.StatusActive && len(node.Endpoints) > 0 {
			for _, ep := range node.Endpoints {
				if ep.Kind != domain.EndpointKindLAN && ep.Kind != domain.EndpointKindTailscale {
					continue
				}
				if check, ok := f.probeDirectNode(ctx, job, node, ep); ok {
					return check, nil
				}
			}
			if f.cfg.RelayURL != "" {
				if check, ok := f.probeRelayNode(ctx, job, node); ok {
					return check, nil
				}
			}
			lastErr = domain.Err(domain.CodePathUnavailable)
		} else if node.Status == domain.StatusRevoked {
			return HealthCheck{}, domain.Err(domain.CodeNodeRevoked)
		} else {
			lastErr = domain.Err(domain.CodePathUnavailable)
		}
		if time.Now().After(deadline) {
			if lastErr == nil {
				lastErr = domain.Err(domain.CodePathUnavailable)
			}
			return HealthCheck{}, lastErr
		}
		select {
		case <-ctx.Done():
			return HealthCheck{}, ctx.Err()
		case <-time.After(150 * time.Millisecond):
		}
	}
}

func (f *ProductionFlow) probeDirectNode(ctx context.Context, job *NodeBootstrap, node *domain.NodeEntry, ep domain.EndpointHint) (HealthCheck, bool) {
	dialCtx, cancel := context.WithTimeout(ctx, 4*time.Second)
	defer cancel()
	clientConn, err := transport.DialDirect(dialCtx, transport.DirectDialConfig{
		Address: ep.Address, SpaceID: job.SpaceID, NodeID: node.NodeID,
		NodeX25519Public: node.X25519Public,
		Device: transport.DeviceCredentials{
			DeviceID: f.cfg.DeviceID, Ed25519Private: f.cfg.DeviceIdentity.EdPriv,
			X25519Private: f.cfg.DeviceIdentity.XPriv,
		},
		Clock: domain.RealClock{}, Timeout: 3 * time.Second,
	})
	if err != nil {
		return HealthCheck{}, false
	}
	defer clientConn.Close()
	if !probeHTTPStatus(dialCtx, clientConn.HTTPClient()) {
		return HealthCheck{}, false
	}
	return HealthCheck{
		CheckedAt: f.now().UTC().Format(time.RFC3339Nano), PathKind: ep.Kind,
		Reachable: true, CapabilityOK: true,
	}, true
}

func (f *ProductionFlow) probeRelayNode(ctx context.Context, job *NodeBootstrap, node *domain.NodeEntry) (HealthCheck, bool) {
	dialCtx, cancel := context.WithTimeout(ctx, 5*time.Second)
	defer cancel()
	clientConn, err := transport.DialRelay(dialCtx, transport.RelayDialConfig{
		RelayURL: f.cfg.RelayURL, NodeID: node.NodeID, SpaceID: job.SpaceID,
		NodeX25519Public: node.X25519Public,
		Device: transport.DeviceCredentials{
			DeviceID: f.cfg.DeviceID, Ed25519Private: f.cfg.DeviceIdentity.EdPriv,
			X25519Private: f.cfg.DeviceIdentity.XPriv,
		},
		Clock: domain.RealClock{},
	})
	if err != nil {
		return HealthCheck{}, false
	}
	defer clientConn.Close()
	if !probeHTTPStatus(dialCtx, clientConn.HTTPClient()) {
		return HealthCheck{}, false
	}
	return HealthCheck{
		CheckedAt: f.now().UTC().Format(time.RFC3339Nano), PathKind: "relay",
		Reachable: true, CapabilityOK: true,
	}, true
}

func probeHTTPStatus(ctx context.Context, hc *http.Client) bool {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, "http://node/health", nil)
	if err != nil {
		return false
	}
	resp, err := hc.Do(req)
	if err != nil {
		return false
	}
	defer resp.Body.Close()
	_, _ = io.Copy(io.Discard, resp.Body)
	return resp.StatusCode == http.StatusOK
}

func (f *ProductionFlow) failJob(job *NodeBootstrap, code, stage, retryStage string) error {
	job.Result.ErrorCode = code
	job.Result.RetryStage = retryStage
	if retryStage == "" {
		retryStage = stage
	}
	job.CloseSSH(f.now())
	if job.State != StateFailed && job.State != StateCancelled && job.State != StateHostKeyChanged && job.State != StateConflict {
		if contains(AllowedTransitions[job.State], StateFailed) {
			_ = job.Transition(StateFailed, retryStage)
		} else {
			job.State = StateFailed
			job.RetryStage = retryStage
		}
	} else if job.State == StateFailed {
		job.RetryStage = retryStage
	}
	_ = f.store.Save(job)
	return fail(code, stage)
}

// Cancel stops a live bootstrap, rolls back a half-installed service over the
// same SSH session, revokes any unused ticket, closes SSH, and persists a
// cancelled job. It is idempotent and safe to call twice.
func (f *ProductionFlow) Cancel(ctx context.Context, bootstrapID string) (*NodeBootstrap, error) {
	if err := validateBootstrapID(bootstrapID); err != nil {
		return nil, err
	}
	lock := f.lockFor(bootstrapID)
	lock.Lock()
	defer lock.Unlock()
	job, err := f.store.Load(bootstrapID)
	if err != nil || job == nil {
		return job, fail(domain.CodeNotFound, "cancel")
	}
	if job.State == StateCompleted {
		return job, fail(CodeTicketReused, "cancel")
	}
	if job.State == StateCancelled {
		return job, nil
	}
	session := f.takeSession(bootstrapID)
	if session == nil {
		session = f.liveSessionNoStart(bootstrapID)
	}
	if session != nil && session.Alive() {
		version := ""
		if job.Plan != nil {
			version = job.Plan.ArtifactVersion
		}
		f.rollbackRemote(session, version, job.Result.NodeID)
	}
	f.revokeUnusedTicket(ctx, job)
	if session != nil {
		session.Close()
	}
	job.CloseSSH(f.now())
	job.State = StateCancelled
	job.RetryStage = "cancel"
	job.Result.ErrorCode = "cancelled"
	if err := f.store.Save(job); err != nil {
		return job, err
	}
	return job, nil
}

// Confirm executes the acknowledged plan through install, registration,
// provisioning, health check, and SSH close. It persists state after every
// stage and never stores the ticket body in job JSON.
func (f *ProductionFlow) Confirm(ctx context.Context, bootstrapID, digest string) (*NodeBootstrap, InstallPlan, error) {
	if err := validateBootstrapID(bootstrapID); err != nil {
		return nil, InstallPlan{}, err
	}
	lock := f.lockFor(bootstrapID)
	lock.Lock()
	defer lock.Unlock()

	job, err := f.store.Load(bootstrapID)
	if err != nil {
		return nil, InstallPlan{}, fail(domain.CodeInternal, "confirm")
	}
	if job == nil || job.Plan == nil {
		return nil, InstallPlan{}, fail(domain.CodeInvalidState, "confirm")
	}
	plan := *job.Plan
	if digest == "" || digest != PlanDigest(plan) {
		return job, plan, fail(CodeArtifactSignatureInvalid, "plan_ack")
	}
	if job.State == StateCompleted {
		return job, plan, fail(CodeTicketReused, "confirm")
	}
	if job.State == StateFailed {
		switch job.Result.RetryStage {
		case "health_check":
			if job.Result.NodeID != "" {
				return f.retryHealth(ctx, job, plan)
			}
			job.State = StateHealthCheck
		case "enroll", "handoff", "node_proof", "register":
			job.State = StateEnrolling
		case "provision":
			if job.Result.NodeID != "" {
				job.State = StateHealthCheck
			} else {
				job.State = StateEnrolling
			}
		case "release_source", "release_verify", "release_version", "confirm", "plan_ack":
			job.State = StateInstalling
		case "install", "issue_ticket":
			job.State = StateInstalling
		default:
			code := job.Result.ErrorCode
			if code == "" {
				code = domain.CodeInvalidState
			}
			return job, plan, fail(code, "confirm")
		}
		if err := f.store.Save(job); err != nil {
			return job, plan, err
		}
	}
	if job.State == StatePendingConfirm {
		if err := ConfirmPlan(job, plan); err != nil {
			return job, plan, fail(CodeArtifactSignatureInvalid, "plan_ack")
		}
		plan = *job.Plan
		if err := f.store.Save(job); err != nil {
			return job, plan, err
		}
	}

	// Stage 1: enrollment ticket (persisted only in the 0600 secret store) and
	// remote verified install.
	if job.State == StateInstalling {
		sec, err := f.ensureTicket(ctx, job)
		if err != nil {
			code := codeOf(err, domain.CodeInternal)
			return job, plan, f.failJob(job, code, "issue_ticket", "confirm")
		}
		_ = sec
		session, err := f.liveSession(ctx, job)
		if err != nil {
			code := codeOf(err, CodeSSHConnectFailed)
			f.revokeUnusedTicket(context.Background(), job)
			return job, plan, f.failJob(job, code, "install", "ssh_session")
		}
		release, err := f.cfg.ReleaseSource.Fetch(ctx)
		if err != nil {
			code := codeOf(err, CodeArtifactSignatureInvalid)
			f.revokeUnusedTicket(context.Background(), job)
			closeAndForget(f, session, job.BootstrapID)
			return job, plan, f.failJob(job, code, "release_source", "install")
		}
		if err := f.verifier.VerifyPackage(release.Signed, release.Payload); err != nil {
			code := codeOf(err, CodeArtifactSignatureInvalid)
			f.revokeUnusedTicket(context.Background(), job)
			closeAndForget(f, session, job.BootstrapID)
			return job, plan, f.failJob(job, code, "release_verify", "install")
		}
		if err := f.verifier.VerifyManifest(release.Signed); err != nil || release.Signed.Manifest.SHA256 != plan.ArtifactSHA256 ||
			release.Signed.Manifest.Version != plan.ArtifactVersion || release.Signed.Manifest.Name != plan.ArtifactName {
			f.revokeUnusedTicket(context.Background(), job)
			closeAndForget(f, session, job.BootstrapID)
			return job, plan, f.failJob(job, CodeArtifactSignatureInvalid, "plan_ack", "confirm")
		}
		wrote, err := f.remoteInstall(ctx, session, release.Signed, release.Payload, plan)
		if err != nil {
			code := codeOf(err, CodeServiceNotStarted)
			if wrote {
				f.rollbackRemote(session, plan.ArtifactVersion, "")
			}
			if code == CodeArtifactSignatureInvalid || code == CodeArtifactChecksumMismatch {
				f.revokeUnusedTicket(context.Background(), job)
			}
			closeAndForget(f, session, job.BootstrapID)
			return job, plan, f.failJob(job, code, "install", "install")
		}
		job.Artifact = &Artifact{
			Name: plan.ArtifactName, Version: plan.ArtifactVersion, SHA256: plan.ArtifactSHA256,
			Platform: plan.ArtifactPlatform, Arch: plan.ArtifactArch,
			SignatureState: SignatureVerified, ChecksumVerified: true,
		}
		if err := job.Transition(StateEnrolling, "enroll"); err != nil {
			f.rollbackRemote(session, plan.ArtifactVersion, "")
			closeAndForget(f, session, job.BootstrapID)
			return job, plan, f.failJob(job, domain.CodeInvalidState, "enroll", "enroll")
		}
		if err := f.store.Save(job); err != nil {
			f.rollbackRemote(session, plan.ArtifactVersion, "")
			closeAndForget(f, session, job.BootstrapID)
			return job, plan, err
		}
	}

	// Stage 2: register via the change 1 dual-signature protocol with atomic
	// ticket consumption, write result.node_id, then hand off and clear the
	// ticket body.
	if job.State == StateEnrolling {
		sec, err := f.ensureTicket(ctx, job)
		if err != nil {
			code := codeOf(err, domain.CodeInternal)
			closeAndForget(f, f.liveSessionNoStart(job.BootstrapID), job.BootstrapID)
			return job, plan, f.failJob(job, code, "enroll", "enroll")
		}
		session, err := f.liveSession(ctx, job)
		if err != nil {
			code := codeOf(err, CodeSSHConnectFailed)
			closeAndForget(f, f.liveSessionNoStart(job.BootstrapID), job.BootstrapID)
			return job, plan, f.failJob(job, code, "enroll", "enroll")
		}
		nodeIdent, err := f.remoteNodeProof(ctx, job, session)
		if err != nil {
			code := codeOf(err, CodeNodeKeyMismatch)
			f.rollbackRemote(session, plan.ArtifactVersion, "")
			closeAndForget(f, session, job.BootstrapID)
			return job, plan, f.failJob(job, code, "enroll", "enroll")
		}
		in := &RegistrationInput{
			SpaceID: job.SpaceID, Node: nodeIdent, NodeDomain: domain.DomainNodeRegister,
			OwnerOpType: OpRegisterNode,
		}
		in.Node.OwnerDeviceID = f.cfg.DeviceID
		if err := OwnerAuthorizeWithSpace(in, ed25519.PrivateKey(f.cfg.DeviceIdentity.EdPriv), job.BootstrapID+"-op", f.now()); err != nil {
			f.rollbackRemote(session, plan.ArtifactVersion, nodeIdent.NodeID)
			closeAndForget(f, session, job.BootstrapID)
			return job, plan, f.failJob(job, domain.CodeInvalidSignature, "enroll", "enroll")
		}
		req, err := BuildRegistrationRequest(in)
		if err != nil {
			f.rollbackRemote(session, plan.ArtifactVersion, nodeIdent.NodeID)
			closeAndForget(f, session, job.BootstrapID)
			return job, plan, f.failJob(job, CodeNodeKeyMismatch, "enroll", "enroll")
		}
		reg, err := f.cfg.Control.RegisterNodeWithTicket(ctx, req, TicketFields{
			TicketID: sec.TicketID, TicketBody: sec.Body, BootstrapID: job.BootstrapID,
			DeviceTag: sec.DeviceTag, OperatorTag: sec.OperatorTag,
			TargetRegion: sec.TargetRegion, PermissionCeiling: sec.PermissionCeiling,
			RequestedRole: f.cfg.RequestedRole,
		})
		if err != nil {
			code := codeOf(err, domain.CodeInternal)
			f.rollbackRemote(session, plan.ArtifactVersion, nodeIdent.NodeID)
			f.revokeUnusedTicket(context.Background(), job)
			closeAndForget(f, session, job.BootstrapID)
			return job, plan, f.failJob(job, code, "enroll", "enroll")
		}
		if !bytes.Equal(reg.AuthorityPublicKey, f.cfg.AuthorityPublicKey) || !reg.SnapshotValid {
			f.rollbackRemote(session, plan.ArtifactVersion, nodeIdent.NodeID)
			f.revokeUnusedTicket(context.Background(), job)
			_ = f.cfg.Control.RevokeNode(context.Background(), reg.NodeID)
			closeAndForget(f, session, job.BootstrapID)
			return job, plan, f.failJob(job, CodeNodeKeyMismatch, "enroll", "enroll")
		}
		job.Result.NodeID = reg.NodeID
		job.Result.Replayed = reg.Replayed
		if err := job.Transition(StateHealthCheck, "health_check"); err != nil {
			f.rollbackRemote(session, plan.ArtifactVersion, reg.NodeID)
			_ = f.cfg.Control.RevokeNode(context.Background(), reg.NodeID)
			closeAndForget(f, session, job.BootstrapID)
			return job, plan, f.failJob(job, domain.CodeInvalidState, "health_check", "health_check")
		}
		if err := f.store.Save(job); err != nil {
			f.rollbackRemote(session, plan.ArtifactVersion, reg.NodeID)
			_ = f.cfg.Control.RevokeNode(context.Background(), reg.NodeID)
			closeAndForget(f, session, job.BootstrapID)
			return job, plan, err
		}
		if err := f.handoffTicket(ctx, job); err != nil {
			code := codeOf(err, CodeTicketReused)
			f.rollbackRemote(session, plan.ArtifactVersion, reg.NodeID)
			_ = f.cfg.Control.RevokeNode(context.Background(), reg.NodeID)
			closeAndForget(f, session, job.BootstrapID)
			return job, plan, f.failJob(job, code, "handoff", "health_check")
		}
	}

	// Stage 3: provision runtime, run the real authenticated runtime-path health
	// check, then close SSH and persist COMPLETED.
	if job.State == StateHealthCheck {
		session, err := f.liveSession(ctx, job)
		if err != nil {
			code := codeOf(err, CodeSSHConnectFailed)
			return job, plan, f.failJob(job, code, "provision", "provision")
		}
		if err := f.provisionRemote(ctx, job, session); err != nil {
			code := codeOf(err, CodeServiceNotStarted)
			f.rollbackRemote(session, plan.ArtifactVersion, job.Result.NodeID)
			_ = f.cfg.Control.RevokeNode(context.Background(), job.Result.NodeID)
			closeAndForget(f, session, job.BootstrapID)
			return job, plan, f.failJob(job, code, "provision", "provision")
		}
		check, err := f.waitForHealth(ctx, job, job.Result.NodeID)
		if err != nil {
			closeAndForget(f, session, job.BootstrapID)
			job.Result.RuntimeCheck = HealthCheck{
				CheckedAt: f.now().UTC().Format(time.RFC3339Nano), Reachable: false, CapabilityOK: false,
			}
			return job, plan, f.failJob(job, CodeRuntimePathUnreachable, "health_check", "health_check")
		}
		job.Result.RuntimeCheck = check
		job.Result.ServiceState = "running"
		job.Result.DaemonVersion = plan.ArtifactVersion
		job.Result.ErrorCode = ""
		job.Result.RetryStage = ""
		closeAndForget(f, session, job.BootstrapID)
		job.CloseSSH(f.now())
		if err := job.Transition(StateCompleted, ""); err != nil {
			return job, plan, err
		}
		if err := f.store.Save(job); err != nil {
			return job, plan, err
		}
		f.deleteTicketSecret(job.BootstrapID)
		return job, plan, nil
	}

	if job.Result.ErrorCode != "" {
		return job, plan, fail(job.Result.ErrorCode, "confirm")
	}
	return job, plan, fail(domain.CodeInvalidState, "confirm")
}

func (f *ProductionFlow) liveSessionNoStart(id string) sessionHandle {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.sessions[id]
}

func (f *ProductionFlow) retryHealth(ctx context.Context, job *NodeBootstrap, plan InstallPlan) (*NodeBootstrap, InstallPlan, error) {
	check, err := f.waitForHealth(ctx, job, job.Result.NodeID)
	if err != nil {
		job.Result.RuntimeCheck = HealthCheck{
			CheckedAt: f.now().UTC().Format(time.RFC3339Nano), Reachable: false, CapabilityOK: false,
		}
		_ = f.failJob(job, CodeRuntimePathUnreachable, "health_check", "health_check")
		return job, plan, fail(CodeRuntimePathUnreachable, "health_check")
	}
	job.Result.RuntimeCheck = check
	job.Result.ServiceState = "running"
	job.Result.ErrorCode = ""
	job.Result.RetryStage = ""
	// Explicit retry_health edge: the service and registration are already in
	// place; only the runtime-path check needed to succeed.
	job.State = StateCompleted
	job.SSH.Closed = true
	if job.SSH.ClosedAt == "" {
		job.SSH.ClosedAt = f.now().UTC().Format(time.RFC3339Nano)
	}
	if err := f.store.Save(job); err != nil {
		return job, plan, err
	}
	return job, plan, nil
}

// LoadJob returns a persisted job for diagnostics/resume inspection.
func (f *ProductionFlow) LoadJob(bootstrapID string) (*NodeBootstrap, error) {
	if err := validateBootstrapID(bootstrapID); err != nil {
		return nil, err
	}
	return f.store.Load(bootstrapID)
}

// Close releases live sessions without changing persisted jobs.
func (f *ProductionFlow) Close() {
	f.mu.Lock()
	sessions := f.sessions
	f.sessions = map[string]sessionHandle{}
	f.mu.Unlock()
	for _, s := range sessions {
		s.Close()
	}
}

// Ensure strings and transport remain used if future paths change.
