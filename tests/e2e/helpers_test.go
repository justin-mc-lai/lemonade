package e2e

import (
	"bytes"
	"context"
	"database/sql"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"net"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"sync"
	"syscall"
	"testing"
	"time"

	"connectrpc.com/connect"

	"github.com/lemonade-app/lemonade/internal/client"
	"github.com/lemonade-app/lemonade/internal/domain"
	"github.com/lemonade-app/lemonade/internal/keystore"
	lemonadev1 "github.com/lemonade-app/lemonade/internal/protocol/gen/lemonade/v1"
	_ "modernc.org/sqlite"
)

var (
	binDir   string
	repoRoot string
)

func TestMain(m *testing.M) {
	root, err := findRepoRoot()
	if err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(1)
	}
	repoRoot = root
	dir, err := os.MkdirTemp("", "lemonade-e2e-bin-")
	if err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(1)
	}
	binDir = dir
	for name, pkg := range map[string]string{
		"lemonade-control": "./cmd/lemonade-control",
		"lemonade-desktop": "./cmd/lemonade-desktop",
		"lemonade-daemon":  "./cmd/lemonade-daemon",
		"lemonade-relay":   "./cmd/lemonade-relay",
		"lemonade":         "./cmd/lemonade",
		"lemonade-mobile":  "./cmd/lemonade-mobile",
		"fake-codex":       "./tests/fakecli/codex",
		"fake-claude":      "./tests/fakecli/claude",
		"fake-opencode":    "./tests/fakecli/opencode",
	} {
		cmd := exec.Command("go", "build", "-o", filepath.Join(dir, name), pkg)
		cmd.Dir = root
		out, err := cmd.CombinedOutput()
		if err != nil {
			fmt.Fprintf(os.Stderr, "build %s: %v\n%s\n", pkg, err, out)
			_ = os.RemoveAll(dir)
			os.Exit(1)
		}
	}
	code := m.Run()
	_ = os.RemoveAll(dir)
	os.Exit(code)
}

func findRepoRoot() (string, error) {
	_, file, _, ok := runtime.Caller(0)
	if !ok {
		return "", fmt.Errorf("cannot locate test file")
	}
	dir := filepath.Dir(file)
	for {
		if _, err := os.Stat(filepath.Join(dir, "go.mod")); err == nil {
			return dir, nil
		}
		parent := filepath.Dir(dir)
		if parent == dir {
			return "", fmt.Errorf("go.mod not found")
		}
		dir = parent
	}
}

// shortDir returns a short temp directory so Unix socket paths stay under the
// platform limit while remaining real files on disk.
func shortDir(t *testing.T) string {
	t.Helper()
	dir, err := os.MkdirTemp("/tmp", "lm")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.RemoveAll(dir) })
	return dir
}

type syncBuffer struct {
	mu  sync.Mutex
	buf bytes.Buffer
}

func (b *syncBuffer) Write(p []byte) (int, error) {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.buf.Write(p)
}

func (b *syncBuffer) String() string {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.buf.String()
}

type proc struct {
	name    string
	cmd     *exec.Cmd
	sock    string
	log     *syncBuffer
	logPath string
	done    chan error
	once    sync.Once
}

func startProc(t *testing.T, name, binary string, args []string, sock string) *proc {
	return startProcEnv(t, name, binary, args, sock, nil)
}

func startProcEnv(t *testing.T, name, binary string, args []string, sock string, env []string) *proc {
	t.Helper()
	logBuf := &syncBuffer{}
	logPath := filepath.Join(filepath.Dir(sock), name+".log")
	logFile, err := os.OpenFile(logPath, os.O_CREATE|os.O_WRONLY|os.O_APPEND, 0o600)
	if err != nil {
		t.Fatal(err)
	}
	cmd := exec.Command(filepath.Join(binDir, binary), args...)
	cmd.Env = append(os.Environ(), env...)
	cmd.Stdout = io.MultiWriter(logBuf, logFile)
	cmd.Stderr = io.MultiWriter(logBuf, logFile)
	if err := cmd.Start(); err != nil {
		_ = logFile.Close()
		t.Fatal(err)
	}
	p := &proc{name: name, cmd: cmd, sock: sock, log: logBuf, logPath: logPath, done: make(chan error, 1)}
	go func() { p.done <- cmd.Wait() }()
	t.Cleanup(func() { p.stop(true) })
	waitSocket(t, sock, p)
	return p
}

func waitSocket(t *testing.T, sock string, p *proc) {
	t.Helper()
	deadline := time.Now().Add(8 * time.Second)
	for time.Now().Before(deadline) {
		if fi, err := os.Stat(sock); err == nil && fi.Mode()&os.ModeSocket != 0 {
			conn, err := net.DialTimeout("unix", sock, 100*time.Millisecond)
			if err == nil {
				_ = conn.Close()
				return
			}
		}
		select {
		case err := <-p.done:
			t.Fatalf("%s exited before listening: %v\nlog:\n%s", p.name, err, p.log.String())
		default:
		}
		time.Sleep(20 * time.Millisecond)
	}
	t.Fatalf("%s socket %s not ready\nlog:\n%s", p.name, sock, p.log.String())
}

func (p *proc) stop(force bool) {
	p.once.Do(func() {
		if p.cmd.Process == nil {
			return
		}
		if force {
			_ = p.cmd.Process.Signal(syscall.SIGKILL)
		} else {
			_ = p.cmd.Process.Signal(syscall.SIGTERM)
		}
		select {
		case <-p.done:
		case <-time.After(5 * time.Second):
			_ = p.cmd.Process.Kill()
			<-p.done
		}
	})
}

func (p *proc) terminateGracefully(t *testing.T) {
	t.Helper()
	p.once.Do(func() {
		if err := p.cmd.Process.Signal(syscall.SIGTERM); err != nil {
			t.Fatalf("signal %s: %v", p.name, err)
		}
		select {
		case <-p.done:
		case <-time.After(5 * time.Second):
			_ = p.cmd.Process.Kill()
			t.Fatalf("%s did not exit on SIGTERM\nlog:\n%s", p.name, p.log.String())
		}
	})
}

func startControl(t *testing.T, tmp string, extra ...string) (*proc, string) {
	t.Helper()
	dir := filepath.Join(tmp, "control")
	sock := filepath.Join(tmp, "control.sock")
	args := append([]string{"--data-dir", dir, "--socket", sock}, extra...)
	return startProc(t, "control", "lemonade-control", args, sock), sock
}

type nodeOpts struct {
	controlSock string
	spaceID     string
	nodeID      string
	authPubHex  string
	extra       []string
	env         []string
}

func startDaemon(t *testing.T, tmp string, o nodeOpts) (*proc, string) {
	t.Helper()
	dir := filepath.Join(tmp, "node")
	sock := filepath.Join(tmp, "node.sock")
	args := []string{
		"--data-dir", dir, "--socket", sock, "--control-socket", o.controlSock,
		"--space-id", o.spaceID, "--node-id", o.nodeID, "--authority-public-key", o.authPubHex,
	}
	args = append(args, o.extra...)
	return startProcEnv(t, "node", "lemonade-daemon", args, sock, o.env), sock
}

func newIdentity(t *testing.T, keysDir, id string) *client.Identity {
	t.Helper()
	ks, err := keystore.NewFileKeyStore(keysDir)
	if err != nil {
		t.Fatal(err)
	}
	ident, err := client.LoadOrCreateIdentity(context.Background(), ks, id)
	if err != nil {
		t.Fatal(err)
	}
	return ident
}

func mustInitSpace(t *testing.T, ctrl *client.Control, owner *client.Identity, name string) *lemonadev1.InitializeSpaceResponse {
	t.Helper()
	now := time.Now().UnixMilli()
	req, err := owner.SignedInitRequest(name, domain.NewID("nonce"), domain.NewID("idem"), now, now+5*60*1000)
	if err != nil {
		t.Fatal(err)
	}
	res, err := ctrl.InitializeSpace(context.Background(), req)
	if err != nil {
		t.Fatalf("initialize space: %v", err)
	}
	if len(res.GetAuthorityPublicKey()) != 32 || res.GetSpaceId() == "" {
		t.Fatalf("bad init response: %+v", res)
	}
	return res
}

func mustRegisterNode(t *testing.T, ctrl *client.Control, owner *client.Identity, spaceID, nodeID, nodeKeysDir, name string) *lemonadev1.RegisterNodeResponse {
	t.Helper()
	nodeIdent := newIdentity(t, nodeKeysDir, nodeID)
	now := time.Now().UnixMilli()
	nonce := domain.NewID("nonce")
	nodeSig, err := nodeIdent.SignNodeRegistration(spaceID, nodeID, nodeIdent.EdPub, nodeIdent.XPub, name, nonce, now, now+5*60*1000)
	if err != nil {
		t.Fatal(err)
	}
	req, err := owner.SignedRegisterNodeRequest(spaceID, nodeID, nodeIdent.EdPub, nodeIdent.XPub, name, nonce, now, now+5*60*1000, nodeSig, domain.NewID("op"), now, now+5*60*1000)
	if err != nil {
		t.Fatal(err)
	}
	res, err := ctrl.RegisterNode(context.Background(), req)
	if err != nil {
		t.Fatalf("register node: %v", err)
	}
	return res
}

func deviceReadReq(t *testing.T, dev *client.Identity, spaceID, service, kind, targetID string, ttl time.Duration) domain.ReadRequest {
	t.Helper()
	now := time.Now().UnixMilli()
	rr, err := dev.SignedReadRequest(domain.SignerKindDevice, spaceID, service, kind, targetID, nil, now, now+int64(ttl/time.Millisecond))
	if err != nil {
		t.Fatal(err)
	}
	return rr
}

func openReadOnly(t *testing.T, dbPath string) *sql.DB {
	t.Helper()
	db, err := sql.Open("sqlite", "file:"+dbPath+"?mode=ro&_pragma=busy_timeout(5000)")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = db.Close() })
	return db
}

func queryInt(t *testing.T, db *sql.DB, query string, args ...any) int {
	t.Helper()
	var n int
	if err := db.QueryRow(query, args...).Scan(&n); err != nil {
		t.Fatalf("query %q: %v", query, err)
	}
	return n
}

func queryString(t *testing.T, db *sql.DB, query string, args ...any) string {
	t.Helper()
	var s sql.NullString
	if err := db.QueryRow(query, args...).Scan(&s); err != nil {
		t.Fatalf("query %q: %v", query, err)
	}
	return s.String
}

func assertNoNeedles(t *testing.T, label string, data []byte, needles ...[]byte) {
	t.Helper()
	for _, n := range needles {
		if len(n) == 0 {
			continue
		}
		if bytes.Contains(data, n) {
			t.Fatalf("%s leaked sentinel %q", label, truncate(n))
		}
		if bytes.Contains(data, []byte(hex.EncodeToString(n))) {
			t.Fatalf("%s leaked sentinel hex %q", label, truncate(n))
		}
	}
}

func truncate(b []byte) string {
	if len(b) > 16 {
		return string(b[:16]) + "..."
	}
	return string(b)
}

func scanFiles(t *testing.T, label string, paths []string, needles ...[]byte) {
	t.Helper()
	for _, p := range paths {
		data, err := os.ReadFile(p)
		if err != nil {
			if os.IsNotExist(err) {
				continue
			}
			t.Fatal(err)
		}
		assertNoNeedles(t, label+" "+p, data, needles...)
	}
}

func waitFor(t *testing.T, timeout time.Duration, what string, fn func() (bool, error)) {
	t.Helper()
	deadline := time.Now().Add(timeout)
	var lastErr error
	for time.Now().Before(deadline) {
		ok, err := fn()
		if err == nil && ok {
			return
		}
		lastErr = err
		time.Sleep(25 * time.Millisecond)
	}
	t.Fatalf("timeout waiting for %s: %v", what, lastErr)
}

func connectErrCode(err error) string {
	if err == nil {
		return ""
	}
	var ce *connect.Error
	if errors.As(err, &ce) {
		for _, d := range ce.Details() {
			v, verr := d.Value()
			if verr != nil {
				continue
			}
			if ed, ok := v.(*lemonadev1.ErrorDetail); ok {
				return ed.GetCode()
			}
		}
		return ce.Code().String()
	}
	if e, ok := domain.AsError(err); ok {
		return e.Code
	}
	return err.Error()
}
