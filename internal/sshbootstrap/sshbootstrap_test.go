package sshbootstrap

import (
	"bytes"
	"context"
	"crypto/ed25519"
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/lemonade-app/lemonade/internal/control"
	"github.com/lemonade-app/lemonade/internal/domain"
	"github.com/lemonade-app/lemonade/internal/transport"
)

// --- fakes ---------------------------------------------------------------

type scriptRunner struct {
	mu      sync.Mutex
	calls   [][]string
	handler func(name string, args []string) ([]byte, error)
}

func (r *scriptRunner) Run(ctx context.Context, name string, args ...string) ([]byte, error) {
	r.mu.Lock()
	r.calls = append(r.calls, append([]string{name}, args...))
	r.mu.Unlock()
	if r.handler != nil {
		return r.handler(name, args)
	}
	return nil, nil
}

func (r *scriptRunner) count() int {
	r.mu.Lock()
	defer r.mu.Unlock()
	return len(r.calls)
}

func (r *scriptRunner) allArgs() []string {
	r.mu.Lock()
	defer r.mu.Unlock()
	var out []string
	for _, c := range r.calls {
		out = append(out, c[1:]...)
	}
	return out
}

func sshGOutput(extra string) []byte {
	return []byte("hostname example.internal\nuser alice\nport 22\nhostkeyalgorithms ssh-ed25519\n" + extra)
}

type fakeControl struct {
	mu            sync.Mutex
	ownerPub      ed25519.PublicKey
	authority     ed25519.PublicKey
	nodes         map[string]string // nodeID -> key fingerprint
	registrations int32
}

func (f *fakeControl) RegisterNode(_ context.Context, req RegistrationRequest) (RegistrationResult, error) {
	atomic.AddInt32(&f.registrations, 1)
	payload := domain.EncodeRegisterNodePayload(req.SpaceID, req.NodeID, req.Ed25519Public, req.X25519Public,
		req.Name, req.Nonce, req.NodeIssuedAt, req.NodeExpiresAt)
	op := domain.SpaceOp{
		SpaceID: req.SpaceID, OpID: req.OwnerOpID, OpType: OpRegisterNode, DeviceID: req.OwnerDeviceID,
		IssuedAt: req.OwnerIssuedAt, ExpiresAt: req.OwnerExpiresAt, TargetID: req.NodeID, Payload: payload,
	}
	if err := domain.VerifySpaceOp(f.ownerPub, op, req.OwnerSignature); err != nil {
		return RegistrationResult{}, domain.Err(domain.CodeInvalidSignature)
	}
	if err := domain.VerifyNodeRegistration(ed25519.PublicKey(req.Ed25519Public), req.SpaceID, req.NodeID,
		req.Ed25519Public, req.X25519Public, req.Name, req.Nonce, req.NodeIssuedAt, req.NodeExpiresAt, req.NodeSignature); err != nil {
		return RegistrationResult{}, domain.Err(domain.CodeInvalidSignature)
	}
	fp := NodeKeyFingerprint(req.Ed25519Public, req.X25519Public)
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.nodes == nil {
		f.nodes = map[string]string{}
	}
	if prev, ok := f.nodes[req.NodeID]; ok && prev != fp {
		return RegistrationResult{}, &domain.Error{Code: CodeNodeKeyMismatch}
	}
	f.nodes[req.NodeID] = fp
	return RegistrationResult{
		NodeID: req.NodeID, AuthorityPublicKey: f.authority, AuthorityFingerprint: "fp",
		DirectorySeq: 1, AuthVersion: 1, SnapshotValid: true,
	}, nil
}

type fakeRuntime struct {
	provisionErr error
	cfg          RuntimeConfig
	check        HealthCheck
	provisions   int
}

func (f *fakeRuntime) Provision(_ context.Context, reg RegistrationResult, _ string) (RuntimeConfig, error) {
	f.provisions++
	if f.provisionErr != nil {
		return RuntimeConfig{}, f.provisionErr
	}
	if f.cfg.DirectListeners == nil {
		f.cfg.DirectListeners = []string{"127.0.0.1:1"}
	}
	if f.cfg.RelayURL == "" {
		f.cfg.RelayURL = "https://relay.example"
	}
	f.cfg.HeartbeatOK, f.cfg.EndpointSigned = true, true
	return f.cfg, nil
}

func (f *fakeRuntime) HealthCheck(_ context.Context, _ RuntimeConfig) (HealthCheck, error) {
	return f.check, nil
}

type fakeInstaller struct {
	calls int
	err   error
}

func (f *fakeInstaller) VerifyAndInstall(_ context.Context, _ ed25519.PublicKey, _ SignedManifest, _ []byte, _ InstallPlan) error {
	f.calls++
	return f.err
}

type fakePublisher struct {
	mu   sync.Mutex
	upds []domain.NodeEndpointUpdate
	err  error
}

func (p *fakePublisher) PublishNodeEndpoints(_ context.Context, upd domain.NodeEndpointUpdate) error {
	p.mu.Lock()
	defer p.mu.Unlock()
	if p.err != nil {
		return p.err
	}
	p.upds = append(p.upds, upd)
	return nil
}

type acceptAuthorizer struct {
	mu      sync.Mutex
	revoked bool
}

func (a *acceptAuthorizer) AuthorizeChannel(_ context.Context, auth domain.TransportAuth, _ []byte) (int64, error) {
	a.mu.Lock()
	defer a.mu.Unlock()
	if a.revoked {
		return 0, domain.Err(domain.CodeMembershipRevoked)
	}
	return auth.ExpiresAt, nil
}

func (a *acceptAuthorizer) RecheckChannel(_ context.Context, auth domain.TransportAuth, _ []byte, nowMillis int64) error {
	a.mu.Lock()
	defer a.mu.Unlock()
	if a.revoked {
		return domain.Err(domain.CodeMembershipRevoked)
	}
	if nowMillis > auth.ExpiresAt {
		return domain.Err(domain.CodeCredentialExpired)
	}
	return nil
}

// --- helpers -------------------------------------------------------------

// The tests sign release content with the development release key whose public
// half is compiled into the binary as builtinReleasePublicKeyHex. No trust
// anchor override is needed or possible.
const testReleaseSeedHex = "c6135a179022a47058801450d56515a71d402eb41665a3234e916dc2a81aa187"

func useTestReleaseKey(t *testing.T) ed25519.PrivateKey {
	t.Helper()
	seed, err := hex.DecodeString(testReleaseSeedHex)
	if err != nil {
		t.Fatal(err)
	}
	priv := ed25519.NewKeyFromSeed(seed)
	pub := priv.Public().(ed25519.PublicKey)
	if !bytes.Equal(pub, PinnedReleasePublicKey()) {
		t.Fatal("test release key does not match the built-in trust anchor")
	}
	return priv
}

func testNow() time.Time { return time.Date(2026, 12, 18, 10, 0, 0, 0, time.UTC) }

func newTestEnv(t *testing.T) (*Coordinator, *fakeControl, *fakeRuntime, *fakeInstaller, *TicketStore, *scriptRunner, ed25519.PublicKey, *NodeBootstrap) {
	t.Helper()
	useTestReleaseKey(t)
	verifier, err := NewArtifactVerifier()
	if err != nil {
		t.Fatal(err)
	}
	ownerPub, _, _ := ed25519.GenerateKey(rand.Reader)
	authorityPub, _, _ := ed25519.GenerateKey(rand.Reader)
	ctl := &fakeControl{ownerPub: ownerPub, authority: authorityPub}
	rt := &fakeRuntime{check: HealthCheck{Reachable: true, CapabilityOK: true, PathKind: "direct_lan"}}
	inst := &fakeInstaller{}
	tickets := NewTicketStore(func() time.Time { return testNow() })
	store, err := NewJobStore(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	runner := &scriptRunner{handler: func(name string, args []string) ([]byte, error) {
		if name == "ssh" && len(args) > 0 && args[0] == "-G" {
			return sshGOutput("identityfile ~/.ssh/id_ed25519\n"), nil
		}
		return []byte("os=linux\narch=amd64\ndisk_free_kb=1000\nexisting_version=\nlogin_user=alice\n"), nil
	}}
	coord, err := NewCoordinator(CoordinatorConfig{
		Store: store, Runner: runner, Verifier: verifier, Installer: inst,
		Tickets: tickets, Register: ctl, Runtime: rt, Authority: authorityPub,
		Now: testNow,
	})
	if err != nil {
		t.Fatal(err)
	}
	job := NewNodeBootstrap("boot-1", "space-1", "dev-1", "owner", Target{User: "alice", Host: "example.internal", Port: 22})
	return coord, ctl, rt, inst, tickets, runner, ownerPub, job
}

func probeOK() ProbeResult {
	return ProbeResult{
		OS: "linux", Arch: "amd64", DiskOK: true,
		NetworkPaths:          []string{"direct", "relay"},
		ExistingDaemonVersion: "0.9.0",
		InstallDir:            "~/.local/share/lemonade", ServiceMode: "user",
		RunUser: "alice", SSHLoginUser: "alice",
		Writes:           []string{"~/.local/share/lemonade/v0.9.0"},
		ServiceChanges:   []string{"user service"},
		EnrollmentAction: "register", Rollback: "keep old", Uninstall: "remove versioned directory",
	}
}

func signedManifest(t *testing.T, priv ed25519.PrivateKey, payload []byte) SignedManifest {
	t.Helper()
	sum := sha256Hex(payload)
	m := ArtifactManifest{
		SchemaVersion: 1, Name: "lemonade-daemon", Version: "1.0.0",
		SHA256: sum, Platform: "linux", Arch: "amd64",
	}
	b, _ := m.canonicalBytes()
	return SignedManifest{Manifest: m, Signature: ed25519.Sign(priv, b)}
}

func sha256Hex(b []byte) string {
	s := sha256.Sum256(b)
	return fmt.Sprintf("%x", s)
}

// --- tests ---------------------------------------------------------------

func TestHostAliasesAndManualTarget(t *testing.T) {
	home := t.TempDir()
	if err := os.MkdirAll(filepath.Join(home, ".ssh"), 0o700); err != nil {
		t.Fatal(err)
	}
	cfg := "Host alpha beta\n  User alice\nHost *.wild\nHost gamma\nHost alpha\n"
	if err := os.WriteFile(filepath.Join(home, ".ssh", "config"), []byte(cfg), 0o600); err != nil {
		t.Fatal(err)
	}
	aliases, err := ListHostAliases(home)
	if err != nil {
		t.Fatal(err)
	}
	if strings.Join(aliases, ",") != "alpha,beta,gamma" {
		t.Fatalf("aliases = %v", aliases)
	}
	// Missing config is not an error: manual input remains available.
	empty, err := ListHostAliases(t.TempDir())
	if err != nil || len(empty) != 0 {
		t.Fatalf("missing config should be empty: %v %v", empty, err)
	}
	// A config that cannot be read (directory) reports config_parse_failed.
	badHome := t.TempDir()
	if err := os.MkdirAll(filepath.Join(badHome, ".ssh", "config"), 0o700); err != nil {
		t.Fatal(err)
	}
	if _, err := ListHostAliases(badHome); err == nil {
		t.Fatal("expected config_parse_failed")
	} else if codeOf(err, "") != CodeConfigParseFailed {
		t.Fatalf("code = %v", err)
	}

	target, err := ParseManualTarget("alice@example.internal:2222")
	if err != nil {
		t.Fatal(err)
	}
	if target.User != "alice" || target.Host != "example.internal" || target.Port != 2222 {
		t.Fatalf("target = %+v", target)
	}
	for _, bad := range []string{"", "alice", "@host", "alice@host:0", "alice@host:99999", "alice@host;rm"} {
		if _, err := ParseManualTarget(bad); err == nil {
			t.Fatalf("expected reject %q", bad)
		}
	}

	runner := &scriptRunner{handler: func(name string, args []string) ([]byte, error) {
		return sshGOutput("identityfile ~/.ssh/id_ed25519_sk\n"), nil
	}}
	resolved, err := ResolveTarget(context.Background(), runner, Target{Alias: "alpha"})
	if err != nil {
		t.Fatal(err)
	}
	if resolved.User != "alice" || resolved.Hostname != "example.internal" || resolved.Port != 22 {
		t.Fatalf("resolved = %+v", resolved)
	}
	if !resolved.UsesHardwareKey {
		t.Fatal("expected hardware key preserved")
	}
	if runner.calls[0][0] != "ssh" || runner.calls[0][1] != "-G" || runner.calls[0][2] != "alpha" {
		t.Fatalf("ssh -G not used: %v", runner.calls[0])
	}
	resolvedManual, err := ResolveTarget(context.Background(), runner, target)
	if err != nil {
		t.Fatal(err)
	}
	if resolvedManual.User != "alice" || resolvedManual.Hostname != "example.internal" {
		t.Fatalf("manual resolved = %+v", resolvedManual)
	}
	// System refuses config -> stable config_parse_failed, no fallback parser.
	deny := &scriptRunner{handler: func(string, []string) ([]byte, error) { return nil, errors.New("Read config: permission denied") }}
	if _, err := ResolveTarget(context.Background(), deny, Target{Alias: "alpha"}); err == nil || codeOf(err, "") != CodeConfigParseFailed {
		t.Fatalf("expected config_parse_failed, got %v", err)
	}
}

func TestHostKeyChangedAbortsNoWritesAndClosesSingleSession(t *testing.T) {
	coord, _, _, inst, tickets, runner, _, job := newTestEnv(t)
	runner.handler = func(name string, args []string) ([]byte, error) {
		if len(args) > 0 && args[0] == "-G" {
			return sshGOutput(""), nil
		}
		return nil, errors.New("REMOTE HOST IDENTIFICATION HAS CHANGED! Offending key in known_hosts")
	}
	_, err := coord.ResolveAndProbe(context.Background(), job, probeOK())
	if err == nil || codeOf(err, "") != CodeHostKeyChanged {
		t.Fatalf("expected host_key_changed, got %v", err)
	}
	if job.State != StateHostKeyChanged || job.Result.ErrorCode != CodeHostKeyChanged {
		t.Fatalf("state=%s code=%s", job.State, job.Result.ErrorCode)
	}
	if !job.SSH.Closed || job.SSH.ClosedAt == "" {
		t.Fatalf("ssh session not closed: %+v", job.SSH)
	}
	if job.HostVerification.State != HostKeyChanged || !job.HostVerification.Changed {
		t.Fatalf("verification = %+v", job.HostVerification)
	}
	if inst.calls != 0 {
		t.Fatalf("installer called on host key change")
	}
	// Exactly one connection attempt and no host-key bypass option.
	connCalls := 0
	for _, c := range runner.calls {
		if len(c) >= 2 && c[0] == "ssh" && c[1] != "-G" {
			connCalls++
		}
	}
	if connCalls != 1 {
		t.Fatalf("expected 1 ssh connection, got %d", connCalls)
	}
	for _, arg := range runner.allArgs() {
		if strings.Contains(arg, "StrictHostKeyChecking=no") || strings.Contains(arg, "UserKnownHostsFile") {
			t.Fatalf("must not override host key policy: %q", arg)
		}
	}
	// No ticket was issued or consumed.
	if node, ok := tickets.NodeByBootstrap(context.Background(), job.BootstrapID); ok || node != "" {
		t.Fatalf("node registered on host key change: %q", node)
	}
}

func TestConfigParseAndConnectFailuresAreDistinct(t *testing.T) {
	coord, _, _, _, _, runner, _, job := newTestEnv(t)
	runner.handler = func(name string, args []string) ([]byte, error) {
		if len(args) > 0 && args[0] == "-G" {
			return nil, errors.New("Bad configuration option")
		}
		return nil, nil
	}
	if _, err := coord.ResolveAndProbe(context.Background(), job, probeOK()); codeOf(err, "") != CodeConfigParseFailed {
		t.Fatalf("expected config_parse_failed, got %v", err)
	}

	job2 := NewNodeBootstrap("boot-2", "space-1", "dev-1", "owner", Target{User: "alice", Host: "example.internal"})
	runner.handler = func(name string, args []string) ([]byte, error) {
		if len(args) > 0 && args[0] == "-G" {
			return sshGOutput(""), nil
		}
		return nil, errors.New("ssh: connect to host example.internal port 22: Connection refused")
	}
	if _, err := coord.ResolveAndProbe(context.Background(), job2, probeOK()); codeOf(err, "") != CodeSSHConnectFailed {
		t.Fatalf("expected ssh_connect_failed, got %v", err)
	}
	if !job2.SSH.Closed {
		t.Fatal("session not closed on connect failure")
	}

	job3 := NewNodeBootstrap("boot-3", "space-1", "dev-1", "owner", Target{User: "alice", Host: "example.internal"})
	runner.handler = func(name string, args []string) ([]byte, error) {
		if len(args) > 0 && args[0] == "-G" {
			return sshGOutput(""), nil
		}
		return nil, errors.New("alice@example.internal: Permission denied (publickey)")
	}
	if _, err := coord.ResolveAndProbe(context.Background(), job3, probeOK()); codeOf(err, "") != CodeAuthFailed {
		t.Fatalf("expected auth_failed, got %v", err)
	}
}

func TestInstallPlanBindsArtifactAndExistingDaemonVersion(t *testing.T) {
	coord, _, _, _, _, _, _, job := newTestEnv(t)
	probe := probeOK()
	probe.ExistingDaemonVersion = "0.8.0"
	plan, err := coord.ResolveAndProbe(context.Background(), job, probe)
	if err != nil {
		t.Fatal(err)
	}
	if plan.RunUser != "alice" || plan.SUDORequired {
		t.Fatalf("run user / sudo = %+v", plan)
	}
	if plan.ArtifactName != "" || plan.SignatureState != SignatureUnverified {
		t.Fatalf("plan artifact fields = %+v", plan)
	}
	base := PlanDigest(plan)
	changedVersion := plan
	changedVersion.ArtifactVersion = "2.0.0"
	if PlanDigest(changedVersion) == base {
		t.Fatal("digest must bind artifact version")
	}
	changedSHA := plan
	changedSHA.ArtifactSHA256 = "deadbeef"
	if PlanDigest(changedSHA) == base {
		t.Fatal("digest must bind artifact sha256")
	}
	changedExisting := plan
	changedExisting.ExistingDaemonVersion = "0.7.0"
	if PlanDigest(changedExisting) == base {
		t.Fatal("digest must bind existing daemon version")
	}
	changedSig := plan
	changedSig.SignatureState = SignatureVerified
	if PlanDigest(changedSig) == base {
		t.Fatal("digest must bind signature state")
	}
	if err := ConfirmPlan(job, changedSHA); err == nil {
		t.Fatal("stale/changed plan must not be confirmable")
	}
	if err := ConfirmPlan(job, plan); err != nil {
		t.Fatal(err)
	}
	if job.Plan.AcknowledgedPlanDigest != PlanDigest(*job.Plan) {
		t.Fatal("ack digest not bound")
	}
	if job.State != StateInstalling {
		t.Fatalf("state = %s", job.State)
	}
}

func TestUnsupportedOSAndConflictAndSudo(t *testing.T) {
	coord, _, _, _, _, _, _, job := newTestEnv(t)
	p := probeOK()
	p.OS = "windows"
	if _, err := coord.ResolveAndProbe(context.Background(), job, p); codeOf(err, "") != CodeUnsupportedOS {
		t.Fatalf("expected unsupported_os, got %v", err)
	}
	if job.State != StateFailed || job.Result.ErrorCode != CodeUnsupportedOS {
		t.Fatalf("job = %s %s", job.State, job.Result.ErrorCode)
	}

	conflictJob := NewNodeBootstrap("boot-c", "space-1", "dev-1", "owner", Target{User: "alice", Host: "example.internal"})
	p2 := probeOK()
	p2.ExistingNodeIdentity = "space-other"
	if _, err := coord.ResolveAndProbe(context.Background(), conflictJob, p2); codeOf(err, "") != CodeNodeConflict {
		t.Fatalf("expected node_conflict, got %v", err)
	}
	if conflictJob.State != StateConflict {
		t.Fatalf("state = %s", conflictJob.State)
	}
	if conflictJob.Plan != nil {
		t.Fatal("conflict must stop before plan")
	}

	sudoJob := NewNodeBootstrap("boot-s", "space-1", "dev-1", "owner", Target{User: "alice", Host: "example.internal"})
	p3 := probeOK()
	p3.RunUser = "root"
	if _, err := coord.ResolveAndProbe(context.Background(), sudoJob, p3); codeOf(err, "") != CodeMissingSudo {
		t.Fatalf("expected missing_sudo, got %v", err)
	}
}

func TestArtifactSignatureAndChecksumFailuresDoNotInstall(t *testing.T) {
	releasePriv := useTestReleaseKey(t)
	_, wrongPriv, _ := ed25519.GenerateKey(rand.Reader)
	verifier, err := NewArtifactVerifier()
	if err != nil {
		t.Fatal(err)
	}
	payload := []byte("daemon-binary-v1")

	// Tampered signature.
	bad := signedManifest(t, wrongPriv, payload)
	inst := &fakeInstaller{}
	plan := InstallPlan{ArtifactName: "lemonade-daemon", ArtifactVersion: "1.0.0", ArtifactSHA256: sha256Hex(payload), ArtifactPlatform: "linux", ArtifactArch: "amd64", SignatureState: SignatureUnverified}
	plan.Acknowledge()
	if _, err := InstallPipeline(context.Background(), verifier, inst, bad, payload, plan); codeOf(err, "") != CodeArtifactSignatureInvalid {
		t.Fatalf("expected artifact_signature_invalid, got %v", err)
	}
	if inst.calls != 0 {
		t.Fatal("installer must not run on bad signature")
	}
	// Tampered payload.
	good := signedManifest(t, releasePriv, payload)
	if _, err := InstallPipeline(context.Background(), verifier, inst, good, []byte("tampered"), plan); codeOf(err, "") != CodeArtifactChecksumMismatch {
		t.Fatalf("expected artifact_checksum_mismatch, got %v", err)
	}
	if inst.calls != 0 {
		t.Fatal("installer must not run on checksum mismatch")
	}
	// Signature covers every bound field.
	for name, mutate := range map[string]func(*ArtifactManifest){
		"name":     func(m *ArtifactManifest) { m.Name = "other" },
		"version":  func(m *ArtifactManifest) { m.Version = "9.9.9" },
		"sha256":   func(m *ArtifactManifest) { m.SHA256 = "00" },
		"platform": func(m *ArtifactManifest) { m.Platform = "darwin" },
		"arch":     func(m *ArtifactManifest) { m.Arch = "arm64" },
	} {
		tampered := good
		mutate(&tampered.Manifest)
		if err := verifier.VerifyManifest(tampered); codeOf(err, "") != CodeArtifactSignatureInvalid {
			t.Fatalf("%s tamper not detected: %v", name, err)
		}
	}
	// Remote second verification failure preserves old version and stops.
	remoteFail := &fakeInstaller{err: &CanonicalError{Code: CodeServiceNotStarted, Stage: "install"}}
	if _, err := InstallPipeline(context.Background(), verifier, remoteFail, good, payload, plan); codeOf(err, "") != CodeServiceNotStarted {
		t.Fatalf("expected service_not_started, got %v", err)
	}
	if remoteFail.calls != 1 {
		t.Fatalf("remote calls = %d", remoteFail.calls)
	}
	// Valid path succeeds.
	okInst := &fakeInstaller{}
	art, err := InstallPipeline(context.Background(), verifier, okInst, good, payload, plan)
	if err != nil {
		t.Fatal(err)
	}
	if art.SignatureState != SignatureVerified || !art.ChecksumVerified || okInst.calls != 1 {
		t.Fatalf("artifact = %+v calls=%d", art, okInst.calls)
	}
}

func TestDualSignatureRegistrationAndKeyMismatch(t *testing.T) {
	ownerPub, ownerPriv, _ := ed25519.GenerateKey(rand.Reader)
	authority, _, _ := ed25519.GenerateKey(rand.Reader)
	ctl := &fakeControl{ownerPub: ownerPub, authority: authority}
	ctx := context.Background()
	in, err := GenerateNodeIdentity("space-1", "machine-1", "dev-owner", testNow())
	if err != nil {
		t.Fatal(err)
	}
	if deg, err := BuildRegistrationRequest(in); err != nil {
		t.Fatalf("node proof should verify before owner op: %+v %v", deg, err)
	}
	// Ticket alone / missing owner authorization is rejected.
	if _, err := ctl.RegisterNode(ctx, RegistrationRequest{
		SpaceID: "space-1", NodeID: in.Node.NodeID,
		Ed25519Public: in.Node.Ed25519Public, X25519Public: in.Node.X25519Public,
		Name: in.Node.Name, Nonce: in.Node.Nonce,
		NodeIssuedAt: in.Node.IssuedAt, NodeExpiresAt: in.Node.ExpiresAt,
		NodeSignature: in.Node.NodeSignature,
	}); err == nil {
		t.Fatal("expected missing owner signature rejection")
	}
	// Invalid node signature is rejected.
	badNode := in.Node
	badNode.NodeSignature = append([]byte(nil), in.Node.NodeSignature...)
	badNode.NodeSignature[0] ^= 0xff
	if _, err := ctl.RegisterNode(ctx, RegistrationRequest{
		SpaceID: "space-1", NodeID: badNode.NodeID,
		Ed25519Public: badNode.Ed25519Public, X25519Public: badNode.X25519Public,
		Name: badNode.Name, Nonce: badNode.Nonce,
		NodeIssuedAt: badNode.IssuedAt, NodeExpiresAt: badNode.ExpiresAt,
		NodeSignature: badNode.NodeSignature,
		OwnerOpID:     "op-1", OwnerDeviceID: "dev-owner",
		OwnerIssuedAt: testNow().UnixMilli(), OwnerExpiresAt: testNow().Add(time.Minute).UnixMilli(),
		OwnerSignature: []byte("bogus"),
	}); err == nil {
		t.Fatal("expected invalid node signature rejection")
	}
	if atomic.LoadInt32(&ctl.registrations) != 2 {
		t.Fatal("registration attempts not counted")
	}
	// Valid dual signatures succeed and return authority key/snapshot valid.
	if err := OwnerAuthorizeWithSpace(in, ownerPriv, "op-1", testNow()); err != nil {
		t.Fatal(err)
	}
	req, err := BuildRegistrationRequest(in)
	if err != nil {
		t.Fatal(err)
	}
	res, err := ctl.RegisterNode(ctx, req)
	if err != nil {
		t.Fatal(err)
	}
	if res.NodeID != in.Node.NodeID || !res.SnapshotValid || len(res.AuthorityPublicKey) != ed25519.PublicKeySize {
		t.Fatalf("result = %+v", res)
	}
	// Cross-space owner op rejected (same signature, other space).
	op := OwnerSpaceOp(in)
	op.SpaceID = "space-2"
	if err := domain.VerifySpaceOp(ownerPub, op, in.Node.OwnerSignature); err == nil {
		t.Fatal("owner op must bind space")
	}
	// Same node id with different keys -> node_key_mismatch. The new keys
	// must sign their own node-register.v1 proof over the existing node id.
	otherIn, err := GenerateNodeIdentity("space-1", "machine-1", "dev-owner", testNow())
	if err != nil {
		t.Fatal(err)
	}
	newSig, err := domain.SignNodeRegistration(otherIn.EdPrivate, "space-1", in.Node.NodeID,
		otherIn.Node.Ed25519Public, otherIn.Node.X25519Public, otherIn.Node.Name,
		otherIn.Node.Nonce, otherIn.Node.IssuedAt, otherIn.Node.ExpiresAt)
	if err != nil {
		t.Fatal(err)
	}
	otherIn.Node.NodeID = in.Node.NodeID
	otherIn.Node.NodeSignature = newSig
	if err := OwnerAuthorizeWithSpace(otherIn, ownerPriv, "op-2", testNow()); err != nil {
		t.Fatal(err)
	}
	otherReq, err := BuildRegistrationRequest(otherIn)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := ctl.RegisterNode(ctx, otherReq); codeOf(err, "") != CodeNodeKeyMismatch {
		t.Fatalf("expected node_key_mismatch, got %v", err)
	}
}

func TestTicketBindingsReplayExpiryRevokedAndConcurrency(t *testing.T) {
	now := testNow()
	store := NewTicketStore(func() time.Time { return now })
	ctx := context.Background()
	ticket := EnrollmentTicket{
		TicketID: "tkt-1", BootstrapID: "boot-1", SpaceID: "space-1",
		DeviceTag: "dev-1", OperatorTag: "op-1", TargetRegion: "cn-east",
		PermissionCeiling: "member", IssuedAt: now, ExpiresAt: now.Add(time.Minute),
	}
	id, err := store.Issue(ctx, ticket)
	if err != nil || id != "tkt-1" {
		t.Fatalf("issue = %q %v", id, err)
	}
	again, _ := store.Issue(ctx, EnrollmentTicket{TicketID: "tkt-2", BootstrapID: "boot-1", SpaceID: "space-1"})
	if again != "tkt-1" {
		t.Fatalf("duplicate bootstrap_id must return existing ticket, got %q", again)
	}
	good := RegistrationAttempt{
		TicketID: "tkt-1", NodeKeyFingerprint: "key-a",
		Binding: TicketBinding{
			BootstrapID: "boot-1", SpaceID: "space-1", DeviceTag: "dev-1",
			OperatorTag: "op-1", TargetRegion: "cn-east",
			RequestedRole: "member", OperatorRole: "owner",
		},
	}
	mutate := func(f func(*TicketBinding)) RegistrationAttempt {
		a := good
		f(&a.Binding)
		return a
	}
	for name, tc := range map[string]struct {
		attempt RegistrationAttempt
		code    string
	}{
		"space":    {mutate(func(b *TicketBinding) { b.SpaceID = "space-2" }), CodeTicketSpaceMismatch},
		"device":   {mutate(func(b *TicketBinding) { b.DeviceTag = "dev-2" }), CodeTicketDeviceMismatch},
		"operator": {mutate(func(b *TicketBinding) { b.OperatorTag = "op-2" }), CodeTicketOperatorMismatch},
		"region":   {mutate(func(b *TicketBinding) { b.TargetRegion = "us-west" }), CodeTicketRegionMismatch},
		"ceiling":  {mutate(func(b *TicketBinding) { b.RequestedRole = "owner" }), CodePermissionCeilingExceeded},
		"role":     {mutate(func(b *TicketBinding) { b.OperatorRole = "guest" }), CodeInsufficientRole},
	} {
		out, err := store.Register(ctx, tc.attempt)
		if err != nil || out.ErrorCode != tc.code {
			t.Fatalf("%s: expected %s, got %+v err=%v", name, tc.code, out, err)
		}
		if out.NodeID != "" {
			t.Fatalf("%s created node", name)
		}
	}
	// Binding failures did not consume the ticket.
	out, err := store.Register(ctx, good)
	if err != nil || out.ErrorCode != "" || out.NodeID == "" || out.Replayed {
		t.Fatalf("first register = %+v err=%v", out, err)
	}
	nodeID := out.NodeID
	// Replay before handoff -> same node, replayed=true.
	out2, _ := store.Register(ctx, good)
	if !out2.Replayed || out2.NodeID != nodeID {
		t.Fatalf("replay = %+v", out2)
	}
	// Node key mismatch rejected without creating node.
	mismatch := good
	mismatch.NodeKeyFingerprint = "key-b"
	if out3, _ := store.Register(ctx, mismatch); out3.ErrorCode != CodeNodeKeyMismatch {
		t.Fatalf("expected node_key_mismatch, got %+v", out3)
	}
	// Handoff boundary: after handoff repeats are ticket_reused.
	store.Handoff(ctx, "tkt-1")
	if out4, _ := store.Register(ctx, good); out4.ErrorCode != CodeTicketReused {
		t.Fatalf("expected ticket_reused after handoff, got %+v", out4)
	}
	if id2, ok := store.NodeByBootstrap(ctx, "boot-1"); !ok || id2 != nodeID {
		t.Fatalf("node lookup = %q %v", id2, ok)
	}

	// Expired ticket.
	expStore := NewTicketStore(func() time.Time { return now.Add(2 * time.Minute) })
	expStore.Issue(ctx, EnrollmentTicket{TicketID: "tkt-exp", BootstrapID: "boot-exp", SpaceID: "space-1", DeviceTag: "dev-1", OperatorTag: "op-1", TargetRegion: "cn-east", PermissionCeiling: "member", ExpiresAt: now.Add(time.Minute)})
	expAttempt := good
	expAttempt.TicketID = "tkt-exp"
	expAttempt.Binding.BootstrapID = "boot-exp"
	if o, _ := expStore.Register(ctx, expAttempt); o.ErrorCode != CodeTicketExpired {
		t.Fatalf("expected ticket_expired, got %+v", o)
	}
	// Revoked ticket.
	revStore := NewTicketStore(func() time.Time { return now })
	revStore.Issue(ctx, EnrollmentTicket{TicketID: "tkt-rev", BootstrapID: "boot-rev", SpaceID: "space-1", DeviceTag: "dev-1", OperatorTag: "op-1", TargetRegion: "cn-east", PermissionCeiling: "member", ExpiresAt: now.Add(time.Minute)})
	revStore.Revoke(ctx, "tkt-rev")
	revAttempt := good
	revAttempt.TicketID = "tkt-rev"
	revAttempt.Binding.BootstrapID = "boot-rev"
	if o, _ := revStore.Register(ctx, revAttempt); o.ErrorCode != CodeTicketRevoked {
		t.Fatalf("expected ticket_revoked, got %+v", o)
	}

	// Concurrent registration: exactly one first success, rest replay, one node.
	concStore := NewTicketStore(func() time.Time { return now })
	concStore.Issue(ctx, EnrollmentTicket{TicketID: "tkt-conc", BootstrapID: "boot-conc", SpaceID: "space-1", DeviceTag: "dev-1", OperatorTag: "op-1", TargetRegion: "cn-east", PermissionCeiling: "member", ExpiresAt: now.Add(time.Minute)})
	concAttempt := good
	concAttempt.TicketID = "tkt-conc"
	concAttempt.Binding.BootstrapID = "boot-conc"
	var wg sync.WaitGroup
	results := make([]RegistrationOutcome, 16)
	for i := 0; i < 16; i++ {
		wg.Add(1)
		go func(i int) {
			defer wg.Done()
			results[i], _ = concStore.Register(ctx, concAttempt)
		}(i)
	}
	wg.Wait()
	first := 0
	var nodeSeen string
	for _, r := range results {
		if r.ErrorCode != "" {
			t.Fatalf("concurrent error %+v", r)
		}
		if !r.Replayed {
			first++
		}
		if nodeSeen == "" {
			nodeSeen = r.NodeID
		}
		if r.NodeID != nodeSeen {
			t.Fatalf("different node ids %q vs %q", r.NodeID, nodeSeen)
		}
	}
	if first != 1 {
		t.Fatalf("expected exactly one first success, got %d", first)
	}
}

// helper variant exposing owner private and release private keys.
func newFullEnv(t *testing.T) (*Coordinator, *fakeControl, *fakeRuntime, *fakeInstaller, *TicketStore, ed25519.PrivateKey, ed25519.PrivateKey, ed25519.PublicKey, *NodeBootstrap) {
	t.Helper()
	releasePriv := useTestReleaseKey(t)
	verifier, _ := NewArtifactVerifier()
	ownerPub, ownerPriv, _ := ed25519.GenerateKey(rand.Reader)
	authority, _, _ := ed25519.GenerateKey(rand.Reader)
	ctl := &fakeControl{ownerPub: ownerPub, authority: authority}
	rt := &fakeRuntime{check: HealthCheck{Reachable: true, CapabilityOK: true, PathKind: "direct_lan"}}
	inst := &fakeInstaller{}
	tickets := NewTicketStore(func() time.Time { return testNow() })
	store, _ := NewJobStore(t.TempDir())
	runner := &scriptRunner{handler: func(name string, args []string) ([]byte, error) {
		if len(args) > 0 && args[0] == "-G" {
			return sshGOutput(""), nil
		}
		return []byte("os=linux\narch=amd64\ndisk_free_kb=1000\nexisting_version=\nlogin_user=alice\n"), nil
	}}
	coord, err := NewCoordinator(CoordinatorConfig{
		Store: store, Runner: runner, Verifier: verifier, Installer: inst, Tickets: tickets,
		Register: ctl, Runtime: rt, Authority: authority, Now: testNow,
	})
	if err != nil {
		t.Fatal(err)
	}
	job := NewNodeBootstrap("boot-full", "space-1", "dev-1", "owner", Target{Alias: "alpha"})
	return coord, ctl, rt, inst, tickets, releasePriv, ownerPriv, authority, job
}

func TestCoordinatorFullSuccessFlow(t *testing.T) {
	coord, ctl, _, inst, tickets, releasePriv, ownerPriv, _, job := newFullEnv(t)
	ctx := context.Background()
	plan, err := coord.ResolveAndProbe(ctx, job, probeOK())
	if err != nil {
		t.Fatal(err)
	}
	payload := []byte("daemon-binary")
	manifest := signedManifest(t, releasePriv, payload)
	job.Plan.ArtifactName = manifest.Manifest.Name
	job.Plan.ArtifactVersion = manifest.Manifest.Version
	job.Plan.ArtifactSHA256 = manifest.Manifest.SHA256
	job.Plan.ArtifactPlatform = manifest.Manifest.Platform
	job.Plan.ArtifactArch = manifest.Manifest.Arch
	plan = *job.Plan
	if err := ConfirmPlan(job, plan); err != nil {
		t.Fatal(err)
	}
	if err := coord.Install(ctx, job, manifest, payload); err != nil {
		t.Fatal(err)
	}
	if inst.calls != 1 {
		t.Fatalf("installer calls = %d", inst.calls)
	}
	tickets.Issue(ctx, EnrollmentTicket{
		TicketID: "tkt-full", BootstrapID: job.BootstrapID, SpaceID: job.SpaceID,
		DeviceTag: "dev-1", OperatorTag: "owner", TargetRegion: "cn-east",
		PermissionCeiling: "member", IssuedAt: testNow(), ExpiresAt: testNow().Add(time.Minute),
	})
	job.SetTicket(&EnrollmentTicket{TicketID: "tkt-full"})
	in, err := GenerateNodeIdentity(job.SpaceID, "machine-1", "dev-1", testNow())
	if err != nil {
		t.Fatal(err)
	}
	attempt := RegistrationAttempt{
		TicketID: "tkt-full",
		Binding: TicketBinding{
			BootstrapID: job.BootstrapID, SpaceID: job.SpaceID, DeviceTag: "dev-1",
			OperatorTag: "owner", TargetRegion: "cn-east", RequestedRole: "member", OperatorRole: "owner",
		},
	}
	reg, err := coord.Enroll(ctx, job, in, ownerPriv, attempt)
	if err != nil {
		t.Fatal(err)
	}
	if reg.NodeID == "" || !reg.SnapshotValid {
		t.Fatalf("reg = %+v", reg)
	}
	if job.State != StateHealthCheck {
		t.Fatalf("state = %s", job.State)
	}
	if err := coord.HealthCheck(ctx, job, reg); err != nil {
		t.Fatal(err)
	}
	if job.State != StateCompleted {
		t.Fatalf("state = %s", job.State)
	}
	if job.Result.NodeID == "" || job.Result.RuntimeCheck.PathKind == "" {
		t.Fatalf("result = %+v", job.Result)
	}
	if !job.SSH.Closed || job.SSH.ClosedAt == "" {
		t.Fatal("ssh not closed after health check")
	}
	if job.Ticket() != nil {
		t.Fatal("ticket body must be cleared after handoff")
	}
	// Reload persisted job from disk: state and result survive, ticket body does not.
	store := coord.store
	loaded, err := store.Load(job.BootstrapID)
	if err != nil || loaded == nil {
		t.Fatalf("load: %v", err)
	}
	if loaded.State != StateCompleted || loaded.Result.NodeID != job.Result.NodeID {
		t.Fatalf("loaded = %+v", loaded)
	}
	raw, _ := json.Marshal(loaded)
	if strings.Contains(string(raw), "tkt-full") {
		t.Fatal("ticket body leaked into persisted job")
	}
	// Retry enrollment with same ticket after handoff must be rejected, not create another node.
	out, _ := tickets.Register(ctx, attempt)
	if out.ErrorCode != CodeTicketReused {
		t.Fatalf("expected ticket_reused, got %+v", out)
	}
	if atomic.LoadInt32(&ctl.registrations) != 1 {
		t.Fatalf("control registrations = %d", ctl.registrations)
	}
}

func TestCoordinatorRuntimeFailureAndCancelCleanup(t *testing.T) {
	coord, _, rt, _, tickets, releasePriv, ownerPriv, _, job := newFullEnv(t)
	ctx := context.Background()
	plan, err := coord.ResolveAndProbe(ctx, job, probeOK())
	if err != nil {
		t.Fatal(err)
	}
	payload := []byte("daemon")
	manifest := signedManifest(t, releasePriv, payload)
	plan.ArtifactName, plan.ArtifactVersion, plan.ArtifactSHA256 = manifest.Manifest.Name, manifest.Manifest.Version, manifest.Manifest.SHA256
	plan.ArtifactPlatform, plan.ArtifactArch = manifest.Manifest.Platform, manifest.Manifest.Arch
	*job.Plan = plan
	if err := ConfirmPlan(job, plan); err != nil {
		t.Fatal(err)
	}
	if err := coord.Install(ctx, job, manifest, payload); err != nil {
		t.Fatal(err)
	}
	tickets.Issue(ctx, EnrollmentTicket{TicketID: "tkt-rt", BootstrapID: job.BootstrapID, SpaceID: job.SpaceID, DeviceTag: "dev-1", OperatorTag: "owner", TargetRegion: "cn-east", PermissionCeiling: "member", IssuedAt: testNow(), ExpiresAt: testNow().Add(time.Minute)})
	job.SetTicket(&EnrollmentTicket{TicketID: "tkt-rt"})
	in, _ := GenerateNodeIdentity(job.SpaceID, "machine", "dev-1", testNow())
	attempt := RegistrationAttempt{TicketID: "tkt-rt", Binding: TicketBinding{BootstrapID: job.BootstrapID, SpaceID: job.SpaceID, DeviceTag: "dev-1", OperatorTag: "owner", TargetRegion: "cn-east", RequestedRole: "member", OperatorRole: "owner"}}
	reg, err := coord.Enroll(ctx, job, in, ownerPriv, attempt)
	if err != nil {
		t.Fatal(err)
	}
	rt.check = HealthCheck{Reachable: false, CapabilityOK: false}
	if err := coord.HealthCheck(ctx, job, reg); err == nil {
		t.Fatal("expected runtime_path_unreachable")
	}
	if job.State != StateFailed || job.Result.ErrorCode != CodeRuntimePathUnreachable {
		t.Fatalf("state=%s code=%s", job.State, job.Result.ErrorCode)
	}
	if job.Result.RetryStage != "health_check" {
		t.Fatalf("retry stage = %q", job.Result.RetryStage)
	}
	if !job.SSH.Closed {
		t.Fatal("ssh should close on failure")
	}
	// Check ssh closed_at persisted.
	loaded, _ := coord.store.Load(job.BootstrapID)
	if loaded == nil || !loaded.SSH.Closed || loaded.SSH.ClosedAt == "" {
		t.Fatal("closed_at not persisted")
	}

	// Cancel flow cleans up ticket reference and marks cancelled.
	job2 := NewNodeBootstrap("boot-cancel", "space-1", "dev-1", "owner", Target{Alias: "alpha"})
	if _, err := coord.ResolveAndProbe(ctx, job2, probeOK()); err != nil {
		t.Fatal(err)
	}
	job2.SetTicket(&EnrollmentTicket{TicketID: "tkt-c"})
	if err := coord.Cancel(ctx, job2); err != nil {
		t.Fatal(err)
	}
	if job2.State != StateCancelled || job2.Ticket() != nil || !job2.SSH.Closed || job2.SSH.ClosedAt == "" {
		t.Fatalf("cancel cleanup = %+v ticket=%v", job2, job2.Ticket())
	}
}

func TestBatchLimiterBoundsConcurrency(t *testing.T) {
	lim := NewBatchLimiter(2)
	var cur, max int32
	var wg sync.WaitGroup
	for i := 0; i < 8; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			if err := lim.Acquire(context.Background()); err != nil {
				return
			}
			n := atomic.AddInt32(&cur, 1)
			for {
				m := atomic.LoadInt32(&max)
				if n <= m || atomic.CompareAndSwapInt32(&max, m, n) {
					break
				}
			}
			time.Sleep(2 * time.Millisecond)
			atomic.AddInt32(&cur, -1)
			lim.Release()
		}()
	}
	wg.Wait()
	if max > 2 {
		t.Fatalf("max concurrency = %d", max)
	}
}

func TestDiagnosticsRedactedAndTicketNeverSerialized(t *testing.T) {
	job := NewNodeBootstrap("boot-secret", "space-1", "dev-1", "owner", Target{User: "alice", Host: "secret-host.internal", Port: 22})
	job.SetTicket(&EnrollmentTicket{TicketID: "tkt-xyz", Body: "SUPER-SECRET-TICKET-BODY"})
	raw, err := json.Marshal(job)
	if err != nil {
		t.Fatal(err)
	}
	for _, needle := range []string{"SUPER-SECRET-TICKET-BODY", "tkt-xyz"} {
		if strings.Contains(string(raw), needle) {
			t.Fatalf("job JSON leaked %q: %s", needle, raw)
		}
	}
	diag := job.RedactedDiagnostics()
	d, _ := json.Marshal(diag)
	for _, needle := range []string{"SUPER-SECRET-TICKET-BODY", "tkt-xyz", "secret-host.internal", "alice", "known_hosts", ".ssh"} {
		if strings.Contains(string(d), needle) {
			t.Fatalf("diagnostics leaked %q: %s", needle, d)
		}
	}
	// Diagnostics include internal state only in the collapsed diag structure.
	if diag["state"] != StatePendingConfirm {
		t.Fatalf("state missing: %v", diag)
	}
}

func TestRuntimeServiceSignedEndpointAndReachabilityAfterSSHClosed(t *testing.T) {
	// Build a real direct listener + registration/health check flow so the
	// runtime path is actually exercised, then verify it stays reachable after
	// SSH is closed and is revoked only by control-plane state.
	nodePub, nodePriv, _ := ed25519.GenerateKey(rand.Reader)
	var xPriv [32]byte
	if _, err := io.ReadFull(rand.Reader, xPriv[:]); err != nil {
		t.Fatal(err)
	}
	xPub, err := domain.X25519Public(xPriv[:])
	if err != nil {
		t.Fatal(err)
	}
	// Device credentials for the client side.
	devEdPub, devEdPriv, _ := ed25519.GenerateKey(rand.Reader)
	_ = devEdPub
	var devXPriv [32]byte
	if _, err := io.ReadFull(rand.Reader, devXPriv[:]); err != nil {
		t.Fatal(err)
	}
	dev := transport.DeviceCredentials{
		DeviceID: "dev-1", Ed25519Private: devEdPriv, X25519Private: devXPriv[:],
		CredentialTTL: 5 * time.Minute,
	}
	authz := &acceptAuthorizer{}
	handler := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/health" {
			w.WriteHeader(http.StatusOK)
			_, _ = w.Write([]byte("ok"))
			return
		}
		w.WriteHeader(http.StatusNotFound)
	})
	// Pick a free direct address.
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	addr := ln.Addr().String()
	_ = ln.Close()

	pub := &fakePublisher{}
	rt := &RuntimeService{
		SpaceID: "space-1", NodeID: "node_1",
		NodeEdPrivate: nodePriv, NodeX25519Priv: xPriv[:], NodeX25519Pub: xPub,
		DirectListeners: []ListenerConfig{{Address: addr, Kind: domain.EndpointKindLAN}},
		Handler:         handler, Authorizer: authz, Device: dev,
		Publisher: PublishFunc(func(_ context.Context, upd domain.NodeEndpointUpdate) error {
			if err := domain.VerifyNodeEndpointUpdate(nodePub, upd); err != nil {
				return err
			}
			pub.PublishNodeEndpoints(context.Background(), upd)
			return nil
		}),
	}
	defer rt.Close()
	reg := RegistrationResult{NodeID: "node_1", NodeX25519Public: xPub, AuthorityPublicKey: nodePub, SnapshotValid: true}
	cfg, err := rt.Provision(context.Background(), reg, "boot-1")
	if err != nil {
		t.Fatalf("provision: %v", err)
	}
	if !cfg.HeartbeatOK || !cfg.EndpointSigned || len(cfg.DirectListeners) != 1 {
		t.Fatalf("cfg = %+v", cfg)
	}
	if len(pub.upds) != 1 {
		t.Fatalf("published endpoint updates = %d", len(pub.upds))
	}
	if err := domain.VerifyNodeEndpointUpdate(nodePub, pub.upds[0]); err != nil {
		t.Fatalf("endpoint update signature invalid: %v", err)
	}
	check, err := rt.HealthCheck(context.Background(), cfg)
	if err != nil || !check.Reachable || !check.CapabilityOK || check.PathKind != domain.EndpointKindLAN {
		t.Fatalf("health = %+v err=%v", check, err)
	}
	// Simulate the desktop closing its SSH session and continuing to reach the
	// node over the direct runtime path.
	closedAt := testNow().UTC().Format(time.RFC3339Nano)
	if closedAt == "" {
		t.Fatal("closed_at empty")
	}
	client, err := transport.DialDirect(context.Background(), transport.DirectDialConfig{
		Address: cfg.DirectListeners[0], SpaceID: "space-1", NodeID: "node_1",
		NodeX25519Public: xPub, Device: dev,
	})
	if err != nil {
		t.Fatalf("dial after ssh closed: %v", err)
	}
	req, _ := http.NewRequestWithContext(context.Background(), http.MethodGet, "http://node/health", nil)
	resp, err := client.HTTPClient().Do(req)
	if err != nil || resp.StatusCode != http.StatusOK {
		t.Fatalf("health after ssh closed: status=%v err=%v", resp, err)
	}
	_ = resp.Body.Close()
	_ = client.Close()
	// Control-plane revocation makes the runtime path reject, with no SSH fallback.
	authz.revoked = true
	if _, err := transport.DialDirect(context.Background(), transport.DirectDialConfig{
		Address: cfg.DirectListeners[0], SpaceID: "space-1", NodeID: "node_1",
		NodeX25519Public: xPub, Device: dev,
	}); err == nil {
		t.Fatal("expected revoked runtime path to reject")
	}
}

func TestControlRegistrationAdapterUsesChange1DualSignatureAndSnapshot(t *testing.T) {
	// Ensure the real change 1 control service can be driven through the
	// bootstrap adapter, with both signatures verified and the signed snapshot
	// pinned to the Space authority public key.
	svc, err := control.Open(control.Config{DataDir: t.TempDir(), Clock: domain.NewFakeClock(testNow())})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = svc.Close() })
	ctx := context.Background()
	ownerPub, ownerPriv, err := domain.GenerateEd25519()
	if err != nil {
		t.Fatal(err)
	}
	ownerXPriv, ownerXPub, err := domain.GenerateX25519()
	if err != nil {
		t.Fatal(err)
	}
	_ = ownerXPriv
	issued, expires := testNow().UnixMilli(), testNow().Add(10*time.Minute).UnixMilli()
	initSig, err := domain.SignInitProof(ownerPriv, "Home", "dev_owner", ownerPub, ownerXPub, "init-nonce", issued, expires, "init-idem")
	if err != nil {
		t.Fatal(err)
	}
	initRes, err := svc.InitializeSpace(ctx, control.InitRequest{
		SpaceName: "Home", DeviceID: "dev_owner", Ed25519Public: ownerPub, X25519Public: ownerXPub,
		Nonce: "init-nonce", IssuedAt: issued, ExpiresAt: expires, IdempotencyKey: "init-idem", Signature: initSig,
	})
	if err != nil {
		t.Fatal(err)
	}
	adapter := ControlRegistration{Svc: svc}
	in, err := GenerateNodeIdentity(initRes.SpaceID, "machine-1", "dev_owner", testNow())
	if err != nil {
		t.Fatal(err)
	}
	// Missing owner signature is rejected by the real control service.
	reqNoOwner, err := BuildRegistrationRequest(in)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := adapter.RegisterNode(ctx, reqNoOwner); err == nil {
		t.Fatal("expected rejection without owner authorization")
	}
	if err := OwnerAuthorizeWithSpace(in, ownerPriv, "op-register-1", testNow()); err != nil {
		t.Fatal(err)
	}
	req, err := BuildRegistrationRequest(in)
	if err != nil {
		t.Fatal(err)
	}
	reg, err := adapter.RegisterNode(ctx, req)
	if err != nil {
		t.Fatal(err)
	}
	if reg.NodeID != in.Node.NodeID || !reg.SnapshotValid {
		t.Fatalf("reg = %+v", reg)
	}
	if !bytes.Equal(reg.AuthorityPublicKey, initRes.AuthorityPublicKey) {
		t.Fatal("authority public key not pinned from control")
	}
	// Authority pinning helper accepts snapshots signed by the pinned key and
	// rejects a different key.
	res2, err := svc.RegisterNode(ctx, control.RegisterNodeRequest{
		SpaceID: req.SpaceID, NodeID: req.NodeID, Ed25519Public: req.Ed25519Public, X25519Public: req.X25519Public,
		Name: req.Name, Nonce: req.Nonce, NodeIssuedAt: req.NodeIssuedAt, NodeExpiresAt: req.NodeExpiresAt,
		NodeSignature: req.NodeSignature, OwnerOpID: req.OwnerOpID, OwnerDeviceID: req.OwnerDeviceID,
		OwnerIssuedAt: req.OwnerIssuedAt, OwnerExpiresAt: req.OwnerExpiresAt, OwnerSignature: req.OwnerSignature,
	})
	if err != nil || res2.Snapshot == nil {
		t.Fatalf("snapshot fetch: %v", err)
	}
	if err := VerifyPinnedAuthority(reg.AuthorityPublicKey, initRes.SpaceID, res2.Snapshot); err != nil {
		t.Fatalf("valid snapshot rejected: %v", err)
	}
	otherPub, _, _ := ed25519.GenerateKey(rand.Reader)
	if err := VerifyPinnedAuthority(otherPub, initRes.SpaceID, res2.Snapshot); err == nil {
		t.Fatal("snapshot must not verify under another authority key")
	}
	// Same node id with different keys maps change 1 node_key_conflict to
	// bootstrap node_key_mismatch and does not overwrite the node.
	otherIn, err := GenerateNodeIdentity(initRes.SpaceID, "machine-1", "dev_owner", testNow())
	if err != nil {
		t.Fatal(err)
	}
	nodeSig, err := domain.SignNodeRegistration(otherIn.EdPrivate, initRes.SpaceID, in.Node.NodeID,
		otherIn.Node.Ed25519Public, otherIn.Node.X25519Public, otherIn.Node.Name,
		otherIn.Node.Nonce, otherIn.Node.IssuedAt, otherIn.Node.ExpiresAt)
	if err != nil {
		t.Fatal(err)
	}
	otherIn.Node.NodeID = in.Node.NodeID
	otherIn.Node.NodeSignature = nodeSig
	if err := OwnerAuthorizeWithSpace(otherIn, ownerPriv, "op-register-2", testNow()); err != nil {
		t.Fatal(err)
	}
	otherReq, err := BuildRegistrationRequest(otherIn)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := adapter.RegisterNode(ctx, otherReq); codeOf(err, "") != CodeNodeKeyMismatch {
		t.Fatalf("expected node_key_mismatch, got %v", err)
	}
}

func TestUpgradeIsReadinessOnly(t *testing.T) {
	r := CheckUpgradeReadiness("1.0.0", "1.1.0")
	if !r.Ready || r.Executed {
		t.Fatalf("readiness = %+v", r)
	}
	if r := CheckUpgradeReadiness("1.0.0", "1.0.0"); r.Ready || r.Executed {
		t.Fatalf("same version readiness = %+v", r)
	}
}

func TestHostKeyUnknownClassification(t *testing.T) {
	if code, ok := ClassifyHostKeyError("The authenticity of host 'x' can't be established."); !ok || code != CodeHostKeyUnknown {
		t.Fatalf("unknown host classification = %q %v", code, ok)
	}
	if code, ok := ClassifyHostKeyError("REMOTE HOST IDENTIFICATION HAS CHANGED!"); !ok || code != CodeHostKeyChanged {
		t.Fatalf("changed classification = %q %v", code, ok)
	}
}
