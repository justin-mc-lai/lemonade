package sshbootstrap

import (
	"context"
	"crypto/ed25519"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"sync"
	"time"

	"github.com/lemonade-app/lemonade/internal/domain"
)

// JobStore persists NodeBootstrap jobs atomically. Writes go through a temp
// file and rename so a crash at any point leaves a recognizable prior state.
type JobStore struct {
	mu  sync.Mutex
	dir string
}

func NewJobStore(dir string) (*JobStore, error) {
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return nil, err
	}
	return &JobStore{dir: dir}, nil
}

func (s *JobStore) path(id string) string { return filepath.Join(s.dir, id+".json") }

// Save writes the job atomically. Ticket bodies are excluded by the type's
// JSON contract.
func (s *JobStore) Save(j *NodeBootstrap) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	b, err := json.MarshalIndent(j, "", "  ")
	if err != nil {
		return err
	}
	tmp := s.path(j.BootstrapID) + ".tmp"
	if err := os.WriteFile(tmp, b, 0o600); err != nil {
		return err
	}
	return os.Rename(tmp, s.path(j.BootstrapID))
}

// Load returns the persisted job for a bootstrap_id, or nil if absent.
func (s *JobStore) Load(id string) (*NodeBootstrap, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	b, err := os.ReadFile(s.path(id))
	if errors.Is(err, os.ErrNotExist) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	var j NodeBootstrap
	if err := json.Unmarshal(b, &j); err != nil {
		return nil, err
	}
	return &j, nil
}

// Delete removes a job and its temp file. Cleanup is idempotent.
func (s *JobStore) Delete(id string) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	for _, p := range []string{s.path(id), s.path(id) + ".tmp"} {
		if err := os.Remove(p); err != nil && !errors.Is(err, os.ErrNotExist) {
			return err
		}
	}
	return nil
}

// RuntimeProbe is the real runtime-path check after registration. A failed
// heartbeat or endpoint publication must yield runtime_path_unreachable.
type RuntimeProbe interface {
	Provision(ctx context.Context, reg RegistrationResult, bootstrapID string) (RuntimeConfig, error)
	HealthCheck(ctx context.Context, cfg RuntimeConfig) (HealthCheck, error)
}

// BatchLimiter bounds concurrent bootstrap jobs.
type BatchLimiter struct{ sem chan struct{} }

func NewBatchLimiter(max int) *BatchLimiter {
	if max < 1 {
		max = 1
	}
	return &BatchLimiter{sem: make(chan struct{}, max)}
}

func (l *BatchLimiter) Acquire(ctx context.Context) error {
	select {
	case l.sem <- struct{}{}:
		return nil
	case <-ctx.Done():
		return ctx.Err()
	}
}

func (l *BatchLimiter) Release() { <-l.sem }

// Coordinator drives one NodeBootstrap job. It owns the single SSH session,
// the ticket body before handoff, and cleanup on every terminal state.
type Coordinator struct {
	store      *JobStore
	runner     CommandRunner
	verifier   *ArtifactVerifier
	installer  RemoteInstaller
	tickets    *TicketStore
	register   RegistrationContract
	runtime    RuntimeProbe
	authority  ed25519.PublicKey
	now        func() time.Time
}

type CoordinatorConfig struct {
	Store      *JobStore
	Runner     CommandRunner
	Verifier   *ArtifactVerifier
	Installer  RemoteInstaller
	Tickets    *TicketStore
	Register   RegistrationContract
	Runtime    RuntimeProbe
	Authority  ed25519.PublicKey
	Now        func() time.Time
}

func NewCoordinator(cfg CoordinatorConfig) (*Coordinator, error) {
	if cfg.Store == nil || cfg.Runner == nil || cfg.Verifier == nil || cfg.Tickets == nil || cfg.Register == nil || cfg.Runtime == nil {
		return nil, errors.New("missing bootstrap dependency")
	}
	now := cfg.Now
	if now == nil {
		now = time.Now
	}
	return &Coordinator{
		store: cfg.Store, runner: cfg.Runner, verifier: cfg.Verifier,
		installer: cfg.Installer, tickets: cfg.Tickets, register: cfg.Register,
		runtime: cfg.Runtime, authority: cfg.Authority, now: now,
	}, nil
}

// sshArgs builds the fixed argv for the single connection. It deliberately
// sets no StrictHostKeyChecking or UserKnownHostsFile options, so system
// OpenSSH rules and the user's config remain authoritative. The destination
// uses the original alias when present so Include/Match/ProxyJump/identity
// settings apply unchanged.
func sshArgs(target Target, resolved ResolvedTarget, command string) []string {
	if target.Alias != "" {
		// The alias carries the user's entire effective config; overriding
		// port or destination here would bypass it.
		return []string{target.Alias, command}
	}
	dest := resolved.User + "@" + resolved.Hostname
	args := []string{}
	if target.Port != 0 {
		args = append(args, "-p", itoa(target.Port))
	} else if resolved.Port != 0 && resolved.Port != 22 {
		args = append(args, "-p", itoa(resolved.Port))
	}
	args = append(args, dest, command)
	return args
}

// probeScript is the fixed, read-only remote probe command. It writes
// structured key=value lines as data; its output is never executed.
const probeScript = `sh -c 'printf "os=%s\n" "$(uname -s | tr A-Z a-z)"; printf "arch=%s\n" "$(uname -m)"; printf "disk_free_kb=%s\n" "$(df -Pk / | awk "NR==2 {print \$4}")"; printf "existing_version=%s\n" "$(command -v lemonade-daemon >/dev/null 2>&1 && lemonade-daemon --version 2>/dev/null || true)"; printf "login_user=%s\n" "$(id -un)"'`

func itoa(n int) string {
	if n == 0 {
		return "0"
	}
	var b [20]byte
	i := len(b)
	for n > 0 {
		i--
		b[i] = byte('0' + n%10)
		n /= 10
	}
	return string(b[i:])
}

// ResolveAndProbe performs only read operations: ssh -G resolution, host
// verification via the system ssh client, and the read-only probe. No plan is
// confirmed and nothing is written remotely.
func (c *Coordinator) ResolveAndProbe(ctx context.Context, j *NodeBootstrap, probe ProbeResult) (InstallPlan, error) {
	if j == nil || j.State != StatePendingConfirm {
		return InstallPlan{}, fail(domain.CodeInvalidState, "resolve_probe")
	}
	resolved, err := ResolveTarget(ctx, c.runner, j.Target)
	if err != nil {
		j.Result.ErrorCode = codeOf(err, CodeConfigParseFailed)
		return InstallPlan{}, err
	}
	if err := j.Transition(StateProbing, "probe"); err != nil {
		return InstallPlan{}, err
	}
	if _, err := c.EstablishSession(ctx, j, resolved); err != nil {
		code := codeOf(err, CodeSSHConnectFailed)
		j.Result.ErrorCode = code
		j.Result.RetryStage = "ssh_session"
		j.CloseSSH(c.now())
		if code == CodeHostKeyChanged && j.State == StateProbing {
			_ = j.Transition(StateHostKeyChanged, "host_key_changed")
		} else if j.State != StateFailed && j.State != StateCancelled {
			j.State = StateFailed
		}
		_ = c.store.Save(j)
		return InstallPlan{}, err
	}
	if probe.OS != "darwin" && probe.OS != "linux" {
		return c.abort(ctx, j, CodeUnsupportedOS, "probe")
	}
	if probe.ExistingNodeIdentity != "" && probe.ExistingNodeIdentity != j.SpaceID {
		j.Result.ErrorCode = CodeNodeConflict
		if err := j.Transition(StateConflict, "conflict"); err != nil {
			return InstallPlan{}, err
		}
		_ = c.store.Save(j)
		return InstallPlan{}, fail(CodeNodeConflict, "probe")
	}
	if probe.RunUser != probe.SSHLoginUser {
		return c.abort(ctx, j, CodeMissingSudo, "probe")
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
		SignatureState: SignatureUnverified,
	}
	j.Plan = &plan
	if err := j.Transition(StatePendingConfirm, "confirm"); err != nil {
		return InstallPlan{}, err
	}
	if err := c.store.Save(j); err != nil {
		return InstallPlan{}, err
	}
	return plan, nil
}

func (c *Coordinator) abort(ctx context.Context, j *NodeBootstrap, code, stage string) (InstallPlan, error) {
	j.Result.ErrorCode = code
	j.Result.RetryStage = stage
	j.CloseSSH(c.now())
	j.ticket = nil
	if j.State != StateFailed && j.State != StateCancelled && j.State != StateHostKeyChanged && j.State != StateConflict {
		j.State = StateFailed
	}
	_ = c.store.Save(j)
	return InstallPlan{}, fail(code, stage)
}

// EstablishSession runs the single system ssh connection for this bootstrap.
// The runner is expected to execute system OpenSSH, which handles host key
// verification; this method only classifies its outcome.
func (c *Coordinator) EstablishSession(ctx context.Context, j *NodeBootstrap, resolved ResolvedTarget) ([]byte, error) {
	if j.SSH.ConnectedAt != "" {
		return nil, errors.New("ssh session already opened for this bootstrap")
	}
	j.SSH.SessionID = "ssh_" + j.BootstrapID
	j.SSH.ConnectedAt = c.now().UTC().Format(time.RFC3339Nano)
	out, err := c.runner.Run(ctx, "ssh", sshArgs(j.Target, resolved, probeScript)...)
	if err != nil {
		verification, verr := VerifyHostKey(resolved, err.Error(), err)
		j.HostVerification = verification
		if code, ok := ClassifyHostKeyError(err.Error()); ok {
			return nil, fail(code, "ssh_session")
		}
		return nil, verr
	}
	j.HostVerification = HostVerification{State: HostKeyVerified, Confirmed: true}
	j.SSH.HostVerified = true
	return out, nil
}

// ConfirmPlan acknowledges the exact plan. The digest is recomputed by the
// installation pipeline; a changed plan cannot be authorized by an old ack.
func ConfirmPlan(j *NodeBootstrap, plan InstallPlan) error {
	if j.Plan == nil || PlanDigest(*j.Plan) != PlanDigest(plan) {
		return errors.New("plan changed since probe")
	}
	j.Plan.Acknowledge()
	return j.Transition(StateInstalling, "install")
}

// Install verifies the artifact locally, then remotely, and records the
// installed artifact. It never escalates privilege on a failed signature.
// If the same artifact version and node identity are already installed, it
// skips the install phase and goes straight to enrollment.
func (c *Coordinator) Install(ctx context.Context, j *NodeBootstrap, s SignedManifest, payload []byte) error {
	if j.State != StateInstalling || j.Plan == nil {
		return fail(domain.CodeInvalidState, "install")
	}
	if j.Plan.ExistingDaemonVersion == s.Manifest.Version && j.Plan.ExistingNodeIdentity == j.SpaceID {
		art := &Artifact{
			Name: s.Manifest.Name, Version: s.Manifest.Version, SHA256: s.Manifest.SHA256,
			Platform: s.Manifest.Platform, Arch: s.Manifest.Arch, SignatureState: SignatureVerified,
		}
		j.Artifact = art
		return j.Transition(StateEnrolling, "enroll")
	}
	plan := *j.Plan
	if plan.AcknowledgedPlanDigest == "" || plan.AcknowledgedPlanDigest != PlanDigest(plan) {
		return fail(CodeArtifactSignatureInvalid, "plan_ack")
	}
	art, err := InstallPipeline(ctx, c.verifier, c.installer, s, payload, plan)
	if err != nil {
		j.Result.ErrorCode = codeOf(err, CodeArtifactSignatureInvalid)
		return err
	}
	j.Artifact = art
	j.Plan.ArtifactName = art.Name
	j.Plan.ArtifactVersion = art.Version
	j.Plan.ArtifactSHA256 = art.SHA256
	j.Plan.ArtifactPlatform = art.Platform
	j.Plan.ArtifactArch = art.Arch
	j.Plan.SignatureState = art.SignatureState
	j.Plan.ChecksumVerified = art.ChecksumVerified
	if err := j.Transition(StateEnrolling, "enroll"); err != nil {
		return err
	}
	return c.store.Save(j)
}

// Enroll consumes the ticket and registers the node with the change 1
// dual-signature contract. The ticket body is held locally until handoff.
func (c *Coordinator) Enroll(ctx context.Context, j *NodeBootstrap, in *RegistrationInput, ownerPrivate ed25519.PrivateKey, attempt RegistrationAttempt) (RegistrationResult, error) {
	if j.State != StateEnrolling || j.ticket == nil {
		return RegistrationResult{}, fail(CodeTicketRevoked, "enroll")
	}
	in.SpaceID = j.SpaceID
	if err := OwnerAuthorizeWithSpace(in, ownerPrivate, j.BootstrapID+"-op", c.now()); err != nil {
		return RegistrationResult{}, fail(domain.CodeInvalidState, "enroll")
	}
	req, err := BuildRegistrationRequest(in)
	if err != nil {
		return RegistrationResult{}, fail(domain.CodeInvalidState, "enroll")
	}
	if attempt.Binding.BootstrapID == "" {
		attempt.Binding.BootstrapID = j.BootstrapID
	}
	if attempt.NodeKeyFingerprint == "" {
		attempt.NodeKeyFingerprint = NodeKeyFingerprint(in.Node.Ed25519Public, in.Node.X25519Public)
	}
	out, err := c.tickets.Register(ctx, attempt)
	if err != nil {
		return RegistrationResult{}, err
	}
	if out.ErrorCode != "" {
		j.Result.ErrorCode = out.ErrorCode
		return RegistrationResult{}, fail(out.ErrorCode, "enroll")
	}
	reg, err := c.register.RegisterNode(ctx, req)
	if err != nil {
		if de, ok := domain.AsError(err); ok {
			j.Result.ErrorCode = de.Code
		}
		return RegistrationResult{}, err
	}
	reg.Replayed = out.Replayed
	if len(reg.NodeX25519Public) == 0 {
		reg.NodeX25519Public = in.Node.X25519Public
	}
	j.Result.NodeID = reg.NodeID
	j.Result.Replayed = out.Replayed
	if err := j.Transition(StateHealthCheck, "health_check"); err != nil {
		return RegistrationResult{}, err
	}
	if err := c.store.Save(j); err != nil {
		return RegistrationResult{}, err
	}
	return reg, nil
}

// HealthCheck performs the real runtime-path check and only then closes SSH.
func (c *Coordinator) HealthCheck(ctx context.Context, j *NodeBootstrap, reg RegistrationResult) error {
	if j.State != StateHealthCheck {
		return fail(domain.CodeInvalidState, "health_check")
	}
	cfg, err := c.runtime.Provision(ctx, reg, j.BootstrapID)
	if err != nil {
		return c.failHealth(ctx, j)
	}
	if !cfg.HeartbeatOK || !cfg.EndpointSigned {
		return c.failHealth(ctx, j)
	}
	check, err := c.runtime.HealthCheck(ctx, cfg)
	if err != nil || !check.Reachable || !check.CapabilityOK {
		return c.failHealth(ctx, j)
	}
	check.CheckedAt = c.now().UTC().Format(time.RFC3339Nano)
	j.Result.RuntimeCheck = check
	j.Result.ServiceState = "running"
	ticketID := ""
	if j.ticket != nil {
		ticketID = j.ticket.TicketID
	}
	j.CloseSSH(c.now())
	j.HandoffTicket()
	if err := j.Transition(StateCompleted, ""); err != nil {
		return err
	}
	if ticketID != "" {
		c.tickets.Handoff(ctx, ticketID)
	}
	return c.store.Save(j)
}

func (c *Coordinator) failHealth(ctx context.Context, j *NodeBootstrap) error {
	j.Result.ErrorCode = CodeRuntimePathUnreachable
	j.Result.RetryStage = "health_check"
	j.CloseSSH(c.now())
	if err := j.Transition(StateFailed, "health_check"); err != nil {
		// A previously failed job stays failed.
		j.State = StateFailed
	}
	if err := c.store.Save(j); err != nil {
		return err
	}
	return fail(CodeRuntimePathUnreachable, "health_check")
}

// Fail moves the job to FAILED with a stable code and a retry stage.
func (c *Coordinator) Fail(ctx context.Context, j *NodeBootstrap, code, stage string) error {
	j.Result.ErrorCode = code
	j.Result.RetryStage = stage
	j.CloseSSH(c.now())
	if j.State != StateFailed && j.State != StateCancelled && j.State != StateHostKeyChanged {
		j.State = StateFailed
	}
	return c.store.Save(j)
}

// Cancel stops half-started work, closes SSH, clears ticket references, and
// preserves old version/identity. It is idempotent.
func (c *Coordinator) Cancel(ctx context.Context, j *NodeBootstrap) error {
	j.CloseSSH(c.now())
	if j.ticket != nil {
		j.ticket = nil
	}
	if j.State != StateCancelled && j.State != StateCompleted {
		j.State = StateCancelled
		j.Result.ErrorCode = "cancelled"
	}
	return c.store.Save(j)
}

func codeOf(err error, fallback string) string {
	var ce *CanonicalError
	if errors.As(err, &ce) {
		return ce.Code
	}
	if de, ok := domain.AsError(err); ok {
		return de.Code
	}
	return fallback
}
