package e2e

import (
	"bytes"
	"context"
	"crypto/ed25519"
	"crypto/rand"
	"crypto/sha256"
	"database/sql"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"io"
	"net"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"

	"github.com/lemonade-app/lemonade/internal/client"
	"github.com/lemonade-app/lemonade/internal/domain"
	lemonadev1 "github.com/lemonade-app/lemonade/internal/protocol/gen/lemonade/v1"
	"github.com/lemonade-app/lemonade/internal/sshbootstrap"
	"github.com/lemonade-app/lemonade/internal/transport"
)

const (
	e2eBootstrapVersion = "0.7.0-e2e"
	e2eManualTarget     = "tester@remote.test"

	// E2E signs release content with the development release key whose public
	// half is the compiled-in trust anchor. Runtime config never carries a key.
	e2eTestReleaseSeedHex = "c6135a179022a47058801450d56515a71d402eb41665a3234e916dc2a81aa187"
)

type bootstrapOptions struct {
	sshMode       string
	releaseMode   string
	launchctlFail bool
}

type bootstrapEnv struct {
	t             *testing.T
	tmp           string
	remoteHome    string
	sshLog        string
	launchctlDir  string
	desktopData   string
	controlData   string
	controlSock   string
	desktopConfig string
	desktopAddr   string
	desktopURL    string
	desktop       *exec.Cmd
	desktopLog    *syncBuffer
	desktopDone   chan error
	ident         *client.Identity
	initRes       *lemonadev1.InitializeSpaceResponse
	ctrl          *client.Control
	releaseSHA    string
	releasePath   string
}

func writeExecutable(t *testing.T, path, content string) {
	t.Helper()
	if err := os.WriteFile(path, []byte(content), 0o755); err != nil {
		t.Fatal(err)
	}
}

func freeDesktopAddr(t *testing.T) string {
	t.Helper()
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	addr := ln.Addr().String()
	_ = ln.Close()
	return addr
}

func startBootstrapEnv(t *testing.T, opts bootstrapOptions) *bootstrapEnv {
	t.Helper()
	tmp := shortDir(t)
	env := &bootstrapEnv{t: t, tmp: tmp}
	env.controlData = filepath.Join(tmp, "control")
	env.controlSock = filepath.Join(tmp, "control.sock")
	startControl(t, tmp)
	env.ctrl = client.DialControl(env.controlSock)

	deviceKeys := filepath.Join(tmp, "device-keys")
	env.ident = newIdentity(t, deviceKeys, "dev_owner_e2e")
	env.initRes = mustInitSpace(t, env.ctrl, env.ident, "Home")
	spaceID := env.initRes.GetSpaceId()
	authPubHex := hex.EncodeToString(env.initRes.GetAuthorityPublicKey())

	// Build a signed release-channel document whose artifact is the real
	// lemonade-daemon binary built for this test run.
	env.releasePath = filepath.Join(binDir, "lemonade-daemon")
	payload, err := os.ReadFile(env.releasePath)
	if err != nil {
		t.Fatal(err)
	}
	sum := sha256.Sum256(payload)
	sha := hex.EncodeToString(sum[:])
	if opts.releaseMode == "bad_checksum" {
		tampered := sha256.Sum256([]byte("different artifact bytes"))
		sha = hex.EncodeToString(tampered[:])
	}
	env.releaseSHA = sha
	manifest := sshbootstrap.ArtifactManifest{
		SchemaVersion: 1, Name: "lemonade-daemon", Version: e2eBootstrapVersion,
		SHA256: sha, Platform: runtime.GOOS, Arch: runtime.GOARCH,
	}
	seed, err := hex.DecodeString(e2eTestReleaseSeedHex)
	if err != nil {
		t.Fatal(err)
	}
	signKey := ed25519.NewKeyFromSeed(seed)
	pub := signKey.Public().(ed25519.PublicKey)
	if !bytes.Equal(pub, sshbootstrap.PinnedReleasePublicKey()) {
		t.Fatal("E2E release key does not match the built-in trust anchor")
	}
	if opts.releaseMode == "bad_signature" {
		_, other, err := ed25519.GenerateKey(rand.Reader)
		if err != nil {
			t.Fatal(err)
		}
		signKey = other
	}
	canonical, err := json.Marshal(manifest)
	if err != nil {
		t.Fatal(err)
	}
	sig := ed25519.Sign(signKey, canonical)
	channel := map[string]any{
		"manifest": manifest, "signature": base64.StdEncoding.EncodeToString(sig),
		"artifact_path": env.releasePath,
	}
	channelBytes, err := json.Marshal(channel)
	if err != nil {
		t.Fatal(err)
	}
	releaseManifest := filepath.Join(tmp, "release-channel.json")
	if err := os.WriteFile(releaseManifest, channelBytes, 0o600); err != nil {
		t.Fatal(err)
	}

	shimDir := filepath.Join(tmp, "shim")
	if err := os.MkdirAll(shimDir, 0o755); err != nil {
		t.Fatal(err)
	}
	env.remoteHome = filepath.Join(tmp, "remote-home")
	if err := os.MkdirAll(env.remoteHome, 0o700); err != nil {
		t.Fatal(err)
	}
	env.sshLog = filepath.Join(tmp, "ssh.log")
	env.launchctlDir = filepath.Join(tmp, "launchctl")
	if err := os.MkdirAll(env.launchctlDir, 0o700); err != nil {
		t.Fatal(err)
	}
	sshShim := `#!/bin/sh
if [ "$1" = "-G" ]; then
  printf 'hostname remote.test\nuser tester\nport 2222\nhostkeyalgorithms ssh-ed25519\nuserknownhostsfile ~/.ssh/known_hosts\nidentityfile ~/.ssh/id_ed25519\n'
  exit 0
fi
log="${LEMONADE_E2E_SSH_LOG:?}"
printf 'start %s\n' "$$" >> "$log"
mode="${LEMONADE_E2E_SSH_MODE:-}"
if [ "$mode" = "host_key_unknown" ]; then
  printf 'The authenticity of host can not be established.\nHost key verification failed.\n' >&2
  printf 'end %s 255\n' "$$" >> "$log"
  exit 255
fi
if [ "$mode" = "host_key_changed" ]; then
  printf 'WARNING: REMOTE HOST IDENTIFICATION HAS CHANGED!\n' >&2
  printf 'end %s 255\n' "$$" >> "$log"
  exit 255
fi
if [ "$mode" = "auth_failed" ]; then
  printf 'Permission denied (publickey).\n' >&2
  printf 'end %s 255\n' "$$" >> "$log"
  exit 255
fi
cmd=""
for arg in "$@"; do cmd="$arg"; done
HOME="${LEMONADE_E2E_REMOTE_HOME:?}" /bin/sh -c "$cmd" 2>>"${log}.err"
rc=$?
printf 'end %s %s\n' "$$" "$rc" >> "$log"
exit $rc
`
	launchctlShim := `#!/bin/sh
dir="${LEMONADE_E2E_LAUNCHCTL_DIR:?}"
mkdir -p "$dir"
printf 'invoke %s\n' "$*" >> "$dir/debug.log"
if [ "${LEMONADE_E2E_LAUNCHCTL_FAIL:-}" = "1" ]; then
  exit 1
fi
sub="$1"
case "$sub" in
  bootout)
    label="${2##*/}"
    pf="$dir/$label.pid"
    if [ -f "$pf" ]; then
      pid="$(cat "$pf" 2>/dev/null)"
      if [ -n "$pid" ]; then
        kill "$pid" 2>/dev/null || true
        sleep 0.2
        kill -9 "$pid" 2>/dev/null || true
      fi
      rm -f "$pf"
    fi
    exit 0
    ;;
  bootstrap)
    plist="$3"
    ;;
  load)
    plist="$2"
    ;;
  *)
    exit 0
    ;;
esac
label="$(sed -n 's:.*<key>Label</key><string>\([^<]*\)</string>.*:\1:p' "$plist" | head -1)"
prog="$(sed -n 's:.*<key>ProgramArguments</key><array><string>\([^<]*\)</string>.*:\1:p' "$plist" | head -1)"
out="$(sed -n 's:.*<key>StandardOutPath</key><string>\([^<]*\)</string>.*:\1:p' "$plist" | head -1)"
if [ -z "$label" ] || [ -z "$prog" ]; then
  printf 'parse fail label=%s prog=%s plist=%s\n' "$label" "$prog" "$plist" >> "$dir/debug.log"
  exit 1
fi
if [ ! -x "$prog" ]; then
  printf 'not executable prog=%s\n' "$prog" >> "$dir/debug.log"
  exit 1
fi
"$prog" >> "$out" 2>&1 &
pid=$!
printf '%s\n' "$pid" > "$dir/$label.pid"
sleep 0.05
exit 0
`
	writeExecutable(t, filepath.Join(shimDir, "ssh"), sshShim)
	writeExecutable(t, filepath.Join(shimDir, "launchctl"), launchctlShim)

	env.desktopData = filepath.Join(tmp, "desktop-data")
	if err := os.MkdirAll(env.desktopData, 0o700); err != nil {
		t.Fatal(err)
	}
	cfg := map[string]any{
		"space_id":             spaceID,
		"device_id":            env.ident.ID,
		"device_keys_dir":      deviceKeys,
		"authority_public_key": authPubHex,
		"data_dir":             env.desktopData,
		"control_socket":       env.controlSock,
		"node_control_socket":  env.controlSock,
		"release_manifest":     releaseManifest,
		"direct_listen":        []string{"127.0.0.1:0"},
		"node_name":            "e2e-node",
		"target_region":        "local",
		"permission_ceiling":   "collaborator",
		"requested_role":       "collaborator",
		"operator_tag":         env.ident.ID,
	}
	cfgBytes, err := json.Marshal(cfg)
	if err != nil {
		t.Fatal(err)
	}
	env.desktopConfig = filepath.Join(tmp, "desktop-config.json")
	if err := os.WriteFile(env.desktopConfig, cfgBytes, 0o600); err != nil {
		t.Fatal(err)
	}

	env.desktopAddr = freeDesktopAddr(t)
	env.desktopURL = "http://" + env.desktopAddr
	cmd := exec.Command(filepath.Join(binDir, "lemonade-desktop"), "-config", env.desktopConfig)
	env.desktopLog = &syncBuffer{}
	logPath := filepath.Join(tmp, "desktop.log")
	logFile, err := os.OpenFile(logPath, os.O_CREATE|os.O_WRONLY|os.O_APPEND, 0o600)
	if err != nil {
		t.Fatal(err)
	}
	cmd.Stdout = io.MultiWriter(env.desktopLog, logFile)
	cmd.Stderr = io.MultiWriter(env.desktopLog, logFile)
	cmd.Env = append(os.Environ(),
		"PATH="+shimDir+":"+os.Getenv("PATH"),
		"LEMONADE_DESKTOP_ADDR="+env.desktopAddr,
		"LEMONADE_E2E_REMOTE_HOME="+env.remoteHome,
		"LEMONADE_E2E_SSH_LOG="+env.sshLog,
		"LEMONADE_E2E_SSH_MODE="+opts.sshMode,
		"LEMONADE_E2E_LAUNCHCTL_DIR="+env.launchctlDir,
		"LEMONADE_E2E_LAUNCHCTL_FAIL="+boolFlag(opts.launchctlFail),
	)
	if err := cmd.Start(); err != nil {
		_ = logFile.Close()
		t.Fatal(err)
	}
	env.desktop = cmd
	env.desktopDone = make(chan error, 1)
	go func() { env.desktopDone <- cmd.Wait() }()
	t.Cleanup(func() {
		env.cleanup()
	})
	env.waitDesktopReady(logFile)
	return env
}

func boolFlag(v bool) string {
	if v {
		return "1"
	}
	return ""
}

func (e *bootstrapEnv) waitDesktopReady(logFile *os.File) {
	e.t.Helper()
	deadline := time.Now().Add(10 * time.Second)
	for time.Now().Before(deadline) {
		resp, err := http.Get(e.desktopURL + "/api/add-machine")
		if err == nil {
			_ = resp.Body.Close()
			if resp.StatusCode == http.StatusOK {
				return
			}
		}
		select {
		case err := <-e.desktopDone:
			e.t.Fatalf("desktop exited before ready: %v\nlog:\n%s", err, e.desktopLog.String())
		default:
		}
		time.Sleep(30 * time.Millisecond)
	}
	e.t.Fatalf("desktop HTTP not ready\nlog:\n%s", e.desktopLog.String())
}

func (e *bootstrapEnv) cleanup() {
	if e.desktop != nil && e.desktop.Process != nil {
		_ = e.desktop.Process.Kill()
		select {
		case <-e.desktopDone:
		case <-time.After(3 * time.Second):
		}
	}
	entries, _ := os.ReadDir(e.launchctlDir)
	for _, entry := range entries {
		if !strings.HasSuffix(entry.Name(), ".pid") {
			continue
		}
		raw, err := os.ReadFile(filepath.Join(e.launchctlDir, entry.Name()))
		if err != nil {
			continue
		}
		var pid int
		if _, err := fmt.Sscanf(strings.TrimSpace(string(raw)), "%d", &pid); err == nil && pid > 0 {
			_ = exec.Command("kill", "-9", fmt.Sprintf("%d", pid)).Run()
		}
	}
}

func (e *bootstrapEnv) postJSON(path string, body any) (int, []byte) {
	e.t.Helper()
	raw, err := json.Marshal(body)
	if err != nil {
		e.t.Fatal(err)
	}
	resp, err := http.Post(e.desktopURL+path, "application/json", bytes.NewReader(raw))
	if err != nil {
		e.t.Fatal(err)
	}
	defer resp.Body.Close()
	out, err := io.ReadAll(resp.Body)
	if err != nil {
		e.t.Fatal(err)
	}
	return resp.StatusCode, out
}

func (e *bootstrapEnv) getJSON(path string, out any) int {
	e.t.Helper()
	resp, err := http.Get(e.desktopURL + path)
	if err != nil {
		e.t.Fatal(err)
	}
	defer resp.Body.Close()
	raw, err := io.ReadAll(resp.Body)
	if err != nil {
		e.t.Fatal(err)
	}
	if out != nil {
		if err := json.Unmarshal(raw, out); err != nil {
			e.t.Fatalf("decode %s: %v body=%s", path, err, raw)
		}
	}
	return resp.StatusCode
}

type addMachineView struct {
	Step   string `json:"step"`
	Title  string `json:"title"`
	Status any    `json:"status"`
	Error  *struct {
		Title        string `json:"title"`
		WhatHappened string `json:"what_happened"`
		NextAction   struct {
			ID   string `json:"id"`
			Kind string `json:"kind"`
		} `json:"next_action"`
	} `json:"error"`
	Plan *struct {
		ArtifactName          string `json:"artifact_name"`
		ArtifactVersion       string `json:"artifact_version"`
		ArtifactSHA256        string `json:"artifact_sha256"`
		ArtifactPlatform      string `json:"artifact_platform"`
		ArtifactArch          string `json:"artifact_arch"`
		SignatureState        string `json:"signature_state"`
		ExistingDaemonVersion string `json:"existing_daemon_version"`
		OS                    string `json:"os"`
		RunUser               string `json:"run_user"`
		PlanDigest            string `json:"plan_digest"`
	} `json:"plan"`
	Diagnostics diagnosticsView `json:"diagnostics"`
	NextAction  struct {
		ID   string `json:"id"`
		Kind string `json:"kind"`
	} `json:"next_action"`
}

type diagnosticsView struct {
	ConnectionPath  string `json:"connection_path"`
	EndpointHint    string `json:"endpoint_hint"`
	KeyFingerprint  string `json:"key_fingerprint"`
	ProtocolStatus  string `json:"protocol_status"`
	ReasonCode      string `json:"reason_code"`
	WorktreeSummary string `json:"worktree_summary"`
}

func (e *bootstrapEnv) selectTarget(target string) addMachineView {
	e.t.Helper()
	status, raw := e.postJSON("/api/add-machine/target", map[string]string{"target": target})
	if status != http.StatusOK {
		e.t.Fatalf("target HTTP %d: %s", status, raw)
	}
	var view addMachineView
	if err := json.Unmarshal(raw, &view); err != nil {
		e.t.Fatalf("decode target: %v body=%s", err, raw)
	}
	return view
}

func (e *bootstrapEnv) confirm(digest string) addMachineView {
	e.t.Helper()
	status, raw := e.postJSON("/api/add-machine/confirm", map[string]string{"plan_digest": digest})
	if status != http.StatusOK {
		e.t.Fatalf("confirm HTTP %d: %s", status, raw)
	}
	var view addMachineView
	if err := json.Unmarshal(raw, &view); err != nil {
		e.t.Fatalf("decode confirm: %v body=%s", err, raw)
	}
	return view
}

func (e *bootstrapEnv) diagnostics() diagnosticsView {
	e.t.Helper()
	var d diagnosticsView
	if status := e.getJSON("/api/add-machine/diagnostics", &d); status != http.StatusOK {
		e.t.Fatalf("diagnostics HTTP %d", status)
	}
	return d
}

func (e *bootstrapEnv) persistedJobs() []*sshbootstrap.NodeBootstrap {
	e.t.Helper()
	dir := filepath.Join(e.desktopData, "bootstrap", "jobs")
	entries, err := os.ReadDir(dir)
	if err != nil {
		e.t.Fatalf("read jobs dir: %v", err)
	}
	var jobs []*sshbootstrap.NodeBootstrap
	for _, entry := range entries {
		if !strings.HasSuffix(entry.Name(), ".json") {
			continue
		}
		raw, err := os.ReadFile(filepath.Join(dir, entry.Name()))
		if err != nil {
			e.t.Fatal(err)
		}
		var job sshbootstrap.NodeBootstrap
		if err := json.Unmarshal(raw, &job); err != nil {
			e.t.Fatalf("decode job %s: %v", entry.Name(), err)
		}
		jobs = append(jobs, &job)
	}
	return jobs
}

func (e *bootstrapEnv) sshLogLines() []string {
	e.t.Helper()
	raw, err := os.ReadFile(e.sshLog)
	if os.IsNotExist(err) {
		return nil
	}
	if err != nil {
		e.t.Fatal(err)
	}
	var lines []string
	for _, line := range strings.Split(strings.TrimSpace(string(raw)), "\n") {
		if line != "" {
			lines = append(lines, line)
		}
	}
	return lines
}

func (e *bootstrapEnv) waitForSSHSessionClosed() {
	e.t.Helper()
	deadline := time.Now().Add(5 * time.Second)
	for time.Now().Before(deadline) {
		starts, ends := 0, 0
		for _, line := range e.sshLogLines() {
			if strings.HasPrefix(line, "start ") {
				starts++
			}
			if strings.HasPrefix(line, "end ") {
				ends++
			}
		}
		if starts == 1 && ends == 1 {
			return
		}
		time.Sleep(30 * time.Millisecond)
	}
	e.t.Fatalf("expected exactly one SSH start/end pair, got %v", e.sshLogLines())
}

func (e *bootstrapEnv) secretFiles() []string {
	e.t.Helper()
	entries, err := os.ReadDir(filepath.Join(e.desktopData, "bootstrap-secrets"))
	if os.IsNotExist(err) {
		return nil
	}
	if err != nil {
		e.t.Fatal(err)
	}
	var names []string
	for _, entry := range entries {
		names = append(names, entry.Name())
	}
	return names
}

func (e *bootstrapEnv) controlQuery(query string, args ...any) string {
	e.t.Helper()
	db, err := sql.Open("sqlite", "file:"+filepath.Join(e.controlData, "control.db")+"?mode=ro")
	if err != nil {
		e.t.Fatalf("open control db: %v", err)
	}
	defer db.Close()
	var out string
	if err := db.QueryRow(query, args...).Scan(&out); err != nil {
		e.t.Fatalf("query %q: %v", query, err)
	}
	return out
}

func TestProductionDesktopBootstrapSuccessPathAndPostCloseReachability(t *testing.T) {
	env := startBootstrapEnv(t, bootstrapOptions{})
	view := env.selectTarget(e2eManualTarget)
	if view.Step != "confirm_plan" || view.Plan == nil {
		t.Fatalf("target view = %+v diagnostics=%+v", view, view.Diagnostics)
	}
	if view.Plan.SignatureState != sshbootstrap.SignatureVerified || view.Plan.ArtifactVersion != e2eBootstrapVersion ||
		view.Plan.ArtifactSHA256 != env.releaseSHA || view.Plan.SignatureState == sshbootstrap.SignatureUnverified {
		t.Fatalf("plan not bound to verified release: %+v", view.Plan)
	}
	for _, banned := range []string{"ticket", "ticket_id", "ticket_body", "secret", "hostname", "password", "private_key"} {
		if strings.Contains(strings.ToLower(string(mustJSON(t, view))), banned) {
			t.Fatalf("ordinary plan view leaked %q", banned)
		}
	}
	if len(env.sshLogLines()) != 1 || !strings.HasPrefix(env.sshLogLines()[0], "start ") {
		t.Fatalf("expected one live SSH session after probe, got %v", env.sshLogLines())
	}

	// Wrong digest is rejected without writing or closing the single session.
	wrong := env.confirm("not-the-digest")
	if wrong.Error == nil || wrong.Error.NextAction.ID == "" {
		t.Fatalf("wrong digest view = %+v", wrong)
	}
	if d := env.diagnostics(); d.ReasonCode != sshbootstrap.CodeArtifactSignatureInvalid {
		t.Fatalf("wrong digest diagnostics = %+v", d)
	}
	if len(env.sshLogLines()) != 1 {
		t.Fatalf("wrong digest must not open another session: %v", env.sshLogLines())
	}

	done := env.confirm(view.Plan.PlanDigest)
	if done.Step != "done" || done.Error != nil || done.Plan == nil {
		t.Fatalf("confirm done = %+v diagnostics=%+v\n%s", done, env.diagnostics(), env.debugState())
	}
	env.waitForSSHSessionClosed()
	d := env.diagnostics()
	if d.ProtocolStatus != sshbootstrap.StateCompleted || d.ConnectionPath == "" || d.ReasonCode != "" {
		t.Fatalf("completion diagnostics = %+v", d)
	}
	if d.KeyFingerprint != "[redacted]" {
		t.Fatalf("diagnostics not redacted: %+v", d)
	}
	if len(env.secretFiles()) != 0 {
		t.Fatalf("ticket secret files remained after handoff: %v", env.secretFiles())
	}

	// Persisted job is complete, closed, and contains no ticket secret.
	jobs := env.persistedJobs()
	if len(jobs) != 1 {
		t.Fatalf("expected one persisted job, got %d", len(jobs))
	}
	job := jobs[0]
	if job.State != sshbootstrap.StateCompleted || job.Result.NodeID == "" || job.Result.ServiceState != "running" ||
		!job.Result.RuntimeCheck.Reachable || !job.Result.RuntimeCheck.CapabilityOK || job.SSH.Closed == false || job.SSH.ClosedAt == "" {
		t.Fatalf("persisted job not complete: %+v", job)
	}
	jobRaw, err := os.ReadFile(filepath.Join(env.desktopData, "bootstrap", "jobs", job.BootstrapID+".json"))
	if err != nil {
		t.Fatal(err)
	}
	lowerJob := strings.ToLower(string(jobRaw))
	for _, needle := range []string{"ticket_body", "\"body\"", "ticket_id", "ticket"} {
		if strings.Contains(lowerJob, needle) {
			t.Fatalf("persisted job leaked %q: %s", needle, jobRaw)
		}
	}
	if strings.Contains(strings.ToLower(string(mustJSON(t, d))), "ticket") {
		t.Fatal("diagnostics leaked ticket vocabulary")
	}

	// Ticket was consumed atomically and handed off; node is active.
	if st := env.controlQuery(`SELECT state FROM enrollment_tickets ORDER BY created_at DESC LIMIT 1`); st != "HANDED_OFF" {
		t.Fatalf("ticket state = %q, want HANDED_OFF", st)
	}
	if st := env.controlQuery(`SELECT status FROM nodes WHERE node_id=?`, job.Result.NodeID); st != domain.StatusActive {
		t.Fatalf("node status = %q, want active", st)
	}

	// Independent proof of post-close reachability: fetch the signed directory
	// snapshot with the device identity, verify it, and dial the node over the
	// real TLS+Noise+channel transport with GET /health.
	node, dir := verifiedSnapshotNode(t, env, job.Result.NodeID)
	if node.Status != domain.StatusActive || len(node.Endpoints) == 0 {
		t.Fatalf("snapshot node = %+v", node)
	}
	pathKind := ""
	for _, ep := range node.Endpoints {
		if ep.Kind != domain.EndpointKindLAN && ep.Kind != domain.EndpointKindTailscale {
			continue
		}
		dialCtx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		conn, err := transport.DialDirect(dialCtx, transport.DirectDialConfig{
			Address: ep.Address, SpaceID: env.initRes.GetSpaceId(), NodeID: job.Result.NodeID,
			NodeX25519Public: node.X25519Public,
			Device: transport.DeviceCredentials{
				DeviceID: env.ident.ID, Ed25519Private: env.ident.EdPriv, X25519Private: env.ident.XPriv,
			},
			Clock: domain.RealClock{}, Timeout: 3 * time.Second,
		})
		if err != nil {
			cancel()
			continue
		}
		req, _ := http.NewRequestWithContext(dialCtx, http.MethodGet, "http://node/health", nil)
		resp, err := conn.HTTPClient().Do(req)
		if err == nil {
			body, _ := io.ReadAll(resp.Body)
			_ = resp.Body.Close()
			if resp.StatusCode == http.StatusOK && strings.Contains(string(body), "true") {
				pathKind = ep.Kind
			}
		}
		_ = conn.Close()
		cancel()
		if pathKind != "" {
			break
		}
	}
	if pathKind == "" {
		t.Fatalf("node not reachable after SSH close through snapshot endpoints: %+v dirseq=%d", node.Endpoints, dir.DirectorySeq)
	}

	// Repeating confirmation returns ticket_reused without creating a node or
	// opening another SSH session.
	before := len(jobs)
	repeat := env.confirm(view.Plan.PlanDigest)
	if repeat.Error == nil {
		t.Fatalf("repeat confirm should fail: %+v", repeat)
	}
	if d := env.diagnostics(); d.ReasonCode != sshbootstrap.CodeTicketReused {
		t.Fatalf("repeat confirm diagnostics = %+v", d)
	}
	env.waitForSSHSessionClosed()
	if got := len(env.persistedJobs()); got != before {
		t.Fatalf("repeat confirm created jobs: %d -> %d", before, got)
	}
	if st := env.controlQuery(`SELECT status FROM nodes WHERE node_id=?`, job.Result.NodeID); st != domain.StatusActive {
		t.Fatalf("repeat confirm changed node status: %q", st)
	}
}

func (e *bootstrapEnv) debugState() string {
	var b strings.Builder
	fmt.Fprintf(&b, "desktop log:\n%s\n", e.desktopLog.String())
	base := filepath.Join(e.remoteHome, ".local", "share", "lemonade")
	if raw, err := os.ReadFile(filepath.Join(base, "node", "service.log")); err == nil {
		fmt.Fprintf(&b, "service log:\n%s\n", raw)
	}
	entries, _ := os.ReadDir(e.launchctlDir)
	for _, entry := range entries {
		if entry.Name() == "debug.log" {
			continue
		}
		raw, _ := os.ReadFile(filepath.Join(e.launchctlDir, entry.Name()))
		fmt.Fprintf(&b, "launchctl %s=%s\n", entry.Name(), raw)
	}
	if raw, err := os.ReadFile(filepath.Join(e.launchctlDir, "debug.log")); err == nil {
		fmt.Fprintf(&b, "launchctl debug:\n%s\n", raw)
	}
	if raw, err := os.ReadFile(filepath.Join(e.tmp, "control.log")); err == nil {
		fmt.Fprintf(&b, "control log:\n%s\n", raw)
	}
	if raw, err := os.ReadFile(e.sshLog + ".err"); err == nil {
		fmt.Fprintf(&b, "ssh command stderr:\n%s\n", raw)
	}
	if raw, err := os.ReadFile(e.sshLog); err == nil {
		fmt.Fprintf(&b, "ssh log:\n%s\n", raw)
	}
	return b.String()
}

func mustJSON(t *testing.T, v any) []byte {
	t.Helper()
	raw, err := json.Marshal(v)
	if err != nil {
		t.Fatal(err)
	}
	return raw
}

func verifiedSnapshotNode(t *testing.T, env *bootstrapEnv, nodeID string) (*domain.NodeEntry, *domain.DirectorySnapshot) {
	t.Helper()
	now := time.Now().UnixMilli()
	rr, err := env.ident.SignedReadRequest(
		domain.SignerKindDevice, env.initRes.GetSpaceId(), domain.TargetServiceControl,
		domain.RequestKindDirectorySnapshot, env.initRes.GetSpaceId(), nil, now, now+5*60*1000,
	)
	if err != nil {
		t.Fatal(err)
	}
	snap, err := env.ctrl.GetDirectorySnapshot(context.Background(), rr)
	if err != nil {
		t.Fatalf("snapshot: %v", err)
	}
	dir, err := domain.VerifyDirectorySnapshot(env.initRes.GetAuthorityPublicKey(), snap.Blob, snap.Signature)
	if err != nil {
		t.Fatalf("verify snapshot: %v", err)
	}
	for i := range dir.Nodes {
		if dir.Nodes[i].NodeID == nodeID {
			return &dir.Nodes[i], dir
		}
	}
	t.Fatalf("node %s missing from signed directory", nodeID)
	return nil, dir
}

func TestProductionDesktopBootstrapArtifactVerificationFailuresDoNoWrites(t *testing.T) {
	for _, tc := range []struct {
		name string
		mode string
		code string
	}{
		{"bad signature", "bad_signature", sshbootstrap.CodeArtifactSignatureInvalid},
		{"bad checksum", "bad_checksum", sshbootstrap.CodeArtifactChecksumMismatch},
	} {
		t.Run(tc.name, func(t *testing.T) {
			env := startBootstrapEnv(t, bootstrapOptions{releaseMode: tc.mode})
			view := env.selectTarget(e2eManualTarget)
			if view.Error == nil {
				t.Fatalf("expected verification failure, got %+v", view)
			}
			d := env.diagnostics()
			if d.ReasonCode != tc.code {
				t.Fatalf("diagnostics = %+v want %s", d, tc.code)
			}
			if d.ProtocolStatus != sshbootstrap.StateFailed {
				t.Fatalf("state = %q", d.ProtocolStatus)
			}
			env.waitForSSHSessionClosed()
			if _, err := os.Stat(filepath.Join(env.remoteHome, ".local", "share", "lemonade")); !os.IsNotExist(err) {
				t.Fatalf("verification failure wrote remote state: %v", err)
			}
			if n := env.controlQuery(`SELECT COUNT(*) FROM nodes`); n != "0" {
				t.Fatalf("nodes created = %s", n)
			}
			if n := env.controlQuery(`SELECT COUNT(*) FROM enrollment_tickets`); n != "0" {
				t.Fatalf("tickets issued = %s", n)
			}
			if names := env.secretFiles(); len(names) != 0 {
				t.Fatalf("ticket secrets persisted: %v", names)
			}
			if len(env.persistedJobs()) != 1 {
				t.Fatalf("expected failed job persisted")
			}
		})
	}
}

func TestProductionDesktopBootstrapHostKeyChangedAbortsBeforeWrites(t *testing.T) {
	env := startBootstrapEnv(t, bootstrapOptions{sshMode: "host_key_changed"})
	view := env.selectTarget(e2eManualTarget)
	if view.Error == nil {
		t.Fatalf("expected host_key_changed error, got %+v", view)
	}
	d := env.diagnostics()
	if d.ReasonCode != sshbootstrap.CodeHostKeyChanged || d.ProtocolStatus != sshbootstrap.StateHostKeyChanged {
		t.Fatalf("diagnostics = %+v", d)
	}
	env.waitForSSHSessionClosed()
	if _, err := os.Stat(filepath.Join(env.remoteHome, ".local", "share", "lemonade")); !os.IsNotExist(err) {
		t.Fatalf("host key failure wrote remote state: %v", err)
	}
	jobs := env.persistedJobs()
	if len(jobs) != 1 || jobs[0].State != sshbootstrap.StateHostKeyChanged || !jobs[0].SSH.Closed ||
		!jobs[0].HostVerification.Changed || jobs[0].HostVerification.State != sshbootstrap.HostKeyChanged {
		t.Fatalf("jobs = %+v", jobs)
	}
}

func TestProductionDesktopBootstrapHostKeyUnknownOffersTerminalStep(t *testing.T) {
	env := startBootstrapEnv(t, bootstrapOptions{sshMode: "host_key_unknown"})
	view := env.selectTarget(e2eManualTarget)
	if view.Error == nil {
		t.Fatalf("expected host_key_unknown error, got %+v", view)
	}
	d := env.diagnostics()
	if d.ReasonCode != sshbootstrap.CodeHostKeyUnknown {
		t.Fatalf("diagnostics = %+v", d)
	}
	if view.Error.NextAction.Kind != "open_terminal" || view.NextAction.Kind != "open_terminal" {
		t.Fatalf("host key confirmation must offer exactly one terminal step: %+v", view)
	}
	if _, err := os.Stat(filepath.Join(env.remoteHome, ".local", "share", "lemonade")); !os.IsNotExist(err) {
		t.Fatalf("host key failure wrote remote state: %v", err)
	}
	env.waitForSSHSessionClosed()
}

func TestProductionDesktopBootstrapCancelRouteCleansState(t *testing.T) {
	env := startBootstrapEnv(t, bootstrapOptions{})
	view := env.selectTarget(e2eManualTarget)
	if view.Step != "confirm_plan" || view.Plan == nil {
		t.Fatalf("target view = %+v", view)
	}
	body, _ := json.Marshal(map[string]any{})
	status, resp := env.postJSON("/api/add-machine/cancel", body)
	if status != http.StatusOK {
		t.Fatalf("cancel HTTP %d: %s", status, resp)
	}
	var cancelled addMachineView
	if err := json.Unmarshal(resp, &cancelled); err != nil {
		t.Fatal(err)
	}
	if cancelled.Step != "choose_target" || cancelled.Error != nil {
		t.Fatalf("cancelled view = %+v", cancelled)
	}
	for _, job := range env.persistedJobs() {
		if job.State != sshbootstrap.StateCancelled || !job.SSH.Closed {
			t.Fatalf("cancelled job = %+v", job)
		}
	}
	if names := env.secretFiles(); len(names) != 0 {
		t.Fatalf("ticket secrets remained after cancel: %v", names)
	}
}

func TestProductionDesktopBootstrapServiceNotStartedRollsBackAndRevokesNode(t *testing.T) {
	env := startBootstrapEnv(t, bootstrapOptions{launchctlFail: true})
	view := env.selectTarget(e2eManualTarget)
	if view.Step != "confirm_plan" || view.Plan == nil {
		t.Fatalf("target view = %+v diagnostics=%+v", view, env.diagnostics())
	}
	done := env.confirm(view.Plan.PlanDigest)
	if done.Error == nil {
		t.Fatalf("expected service_not_started, got %+v", done)
	}
	d := env.diagnostics()
	if d.ReasonCode != sshbootstrap.CodeServiceNotStarted || d.ProtocolStatus != sshbootstrap.StateFailed {
		t.Fatalf("diagnostics = %+v", d)
	}
	env.waitForSSHSessionClosed()
	jobs := env.persistedJobs()
	if len(jobs) != 1 {
		t.Fatalf("jobs = %d", len(jobs))
	}
	job := jobs[0]
	if job.State != sshbootstrap.StateFailed || job.Result.RetryStage != "provision" || !job.SSH.Closed || job.Result.NodeID == "" {
		t.Fatalf("job = %+v", job)
	}
	if st := env.controlQuery(`SELECT status FROM nodes WHERE node_id=?`, job.Result.NodeID); st != domain.StatusRevoked {
		t.Fatalf("node status = %q, want revoked", st)
	}
	base := filepath.Join(env.remoteHome, ".local", "share", "lemonade")
	for _, leftover := range []string{
		filepath.Join(base, "current"),
		filepath.Join(base, "versions", e2eBootstrapVersion),
		filepath.Join(base, "node"),
		filepath.Join(base, "run-service.sh"),
		filepath.Join(env.remoteHome, "Library", "LaunchAgents", "com.lemonade.node."+job.Result.NodeID+".plist"),
	} {
		if _, err := os.Stat(leftover); !os.IsNotExist(err) {
			t.Fatalf("rollback left %s behind (err=%v)", leftover, err)
		}
	}
	if names := env.secretFiles(); len(names) != 0 {
		t.Fatalf("ticket secrets remained: %v", names)
	}
}

func TestProductionDesktopBootstrapMissingReleaseConfigFailsVerification(t *testing.T) {
	// A config without an explicit release channel falls back to the default
	// path under DataDir. Without a channel document there, verification fails;
	// it never falls through to the old nil ConfirmFn service_not_started stub.
	env := startBootstrapEnv(t, bootstrapOptions{})
	rawCfg, err := os.ReadFile(env.desktopConfig)
	if err != nil {
		t.Fatal(err)
	}
	var cfg map[string]any
	if err := json.Unmarshal(rawCfg, &cfg); err != nil {
		t.Fatal(err)
	}
	delete(cfg, "release_manifest")
	newCfg, _ := json.Marshal(cfg)
	cfgPath := filepath.Join(env.tmp, "desktop-config-norelease.json")
	if err := os.WriteFile(cfgPath, newCfg, 0o600); err != nil {
		t.Fatal(err)
	}
	// Stop the original desktop and start a second one against the same data.
	_ = env.desktop.Process.Kill()
	<-env.desktopDone
	addr := freeDesktopAddr(t)
	cmd := exec.Command(filepath.Join(binDir, "lemonade-desktop"), "-config", cfgPath)
	cmd.Env = append(os.Environ(),
		"LEMONADE_DESKTOP_ADDR="+addr,
		"PATH="+filepath.Join(env.tmp, "shim")+":"+os.Getenv("PATH"),
		"LEMONADE_E2E_REMOTE_HOME="+env.remoteHome,
		"LEMONADE_E2E_SSH_LOG="+env.sshLog,
		"LEMONADE_E2E_SSH_MODE=",
		"LEMONADE_E2E_LAUNCHCTL_DIR="+env.launchctlDir,
		"LEMONADE_E2E_LAUNCHCTL_FAIL=0",
	)
	buf := &syncBuffer{}
	cmd.Stdout, cmd.Stderr = buf, buf
	if err := cmd.Start(); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = cmd.Process.Kill() })
	ready := false
	deadline := time.Now().Add(8 * time.Second)
	for time.Now().Before(deadline) {
		resp, err := http.Get("http://" + addr + "/api/add-machine")
		if err == nil {
			_ = resp.Body.Close()
			if resp.StatusCode == http.StatusOK {
				ready = true
				break
			}
		}
		time.Sleep(30 * time.Millisecond)
	}
	if !ready {
		t.Fatalf("desktop not ready: %s", buf.String())
	}
	body, _ := json.Marshal(map[string]string{"target": e2eManualTarget})
	resp, err := http.Post("http://"+addr+"/api/add-machine/target", "application/json", bytes.NewReader(body))
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	var view addMachineView
	if err := json.NewDecoder(resp.Body).Decode(&view); err != nil {
		t.Fatal(err)
	}
	if view.Error == nil {
		t.Fatalf("missing release config should fail, got %+v", view)
	}
	if view.Diagnostics.ReasonCode == sshbootstrap.CodeServiceNotStarted {
		t.Fatalf("missing release config fell through to service_not_started: %+v", view.Diagnostics)
	}
	if view.Diagnostics.ReasonCode != sshbootstrap.CodeArtifactSignatureInvalid {
		t.Fatalf("missing release config reason = %+v", view.Diagnostics)
	}
}
