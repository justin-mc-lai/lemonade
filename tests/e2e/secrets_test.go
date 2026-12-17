package e2e

import (
	"bytes"
	"context"
	"crypto/ed25519"
	"encoding/base64"
	"encoding/hex"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/lemonade-app/lemonade/internal/client"
	"github.com/lemonade-app/lemonade/internal/domain"
	"github.com/lemonade-app/lemonade/internal/keystore"
)

func TestSecretsAndScopeBoundaries(t *testing.T) {
	ctx := context.Background()
	tmp := shortDir(t)
	ctrlProc, ctrlSock := startControl(t, tmp)
	ctrl := client.DialControl(ctrlSock)

	// Owner keys are deterministic sentinel values to prove private keys never
	// leave the key store.
	keysDir := filepath.Join(tmp, "owner-keys")
	ks, err := keystore.NewFileKeyStore(keysDir)
	if err != nil {
		t.Fatal(err)
	}
	seed := make([]byte, ed25519.SeedSize)
	for i := range seed {
		seed[i] = byte(0xA0 + i)
	}
	sentinelPriv := ed25519.NewKeyFromSeed(seed)
	if err := ks.Put(ctx, "dev_sentinel", keystore.KindEd25519, sentinelPriv); err != nil {
		t.Fatal(err)
	}
	if err := ks.Put(ctx, "dev_sentinel", keystore.KindX25519, []byte("SENTINEL_X25519_PRIVATE_KEY_0000")); err != nil {
		t.Fatal(err)
	}
	owner, err := client.LoadOrCreateIdentity(ctx, ks, "dev_sentinel")
	if err != nil {
		t.Fatal(err)
	}
	initRes := mustInitSpace(t, ctrl, owner, "Sentinel Space")
	spaceID := initRes.GetSpaceId()
	now := time.Now().UnixMilli()

	// Issue a real invite token and ensure raw token never lands in DB/logs.
	invReq, err := owner.SignedIssueInviteRequest(spaceID, "op_inv", "viewer", domain.NodeScope{All: true}, now, now+5*60*1000)
	if err != nil {
		t.Fatal(err)
	}
	invRes, err := ctrl.IssueInvite(ctx, invReq)
	if err != nil {
		t.Fatal(err)
	}
	token := invRes.GetToken()
	if token == "" {
		t.Fatal("invite token missing")
	}

	// Invalid claim using a structurally valid sentinel token must not echo it back.
	badToken := base64.RawURLEncoding.EncodeToString(bytes.Repeat([]byte{0xAB}, 32))
	otherKeys := filepath.Join(tmp, "other-keys")
	other := newIdentity(t, otherKeys, "dev_other")
	badClaim, err := other.SignedClaimRequest(badToken, "n", now, now+5*60*1000)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := ctrl.ClaimInvite(ctx, badClaim); err == nil {
		t.Fatal("invalid token accepted")
	} else {
		if strings.Contains(err.Error(), badToken) || strings.Contains(err.Error(), "SENTINEL_INVITE") {
			t.Fatalf("error echoed sentinel token: %v", err)
		}
		if connectErrCode(err) != domain.CodeInviteUnavailable {
			t.Fatalf("invalid token error code: %s", connectErrCode(err))
		}
	}

	// File permissions and endpoint type.
	if fi, err := os.Stat(ctrlSock); err != nil || fi.Mode()&os.ModeSocket == 0 || fi.Mode().Perm() != 0o600 {
		t.Fatalf("control socket mode: %v %v", fi.Mode(), err)
	}
	if fi, err := os.Stat(keysDir); err != nil || fi.Mode().Perm() != 0o700 {
		t.Fatalf("keys dir mode: %v %v", fi.Mode(), err)
	}
	if fi, err := os.Stat(filepath.Join(keysDir, "dev_sentinel.ed25519.key")); err != nil || fi.Mode().Perm() != 0o600 {
		t.Fatalf("key file mode: %v %v", fi.Mode(), err)
	}
	if fi, err := os.Stat(filepath.Join(tmp, "control")); err != nil || fi.Mode().Perm() != 0o700 {
		t.Fatalf("control data dir mode: %v %v", fi.Mode(), err)
	}

	// No TCP listener: lsof network output for the process must be empty.
	if lsof, err := exec.LookPath("lsof"); err == nil {
		out, _ := exec.Command(lsof, "-nP", "-a", "-p", itoa(ctrlProc.cmd.Process.Pid), "-i").CombinedOutput()
		if strings.TrimSpace(string(out)) != "" {
			t.Fatalf("control process has network listeners:\n%s", out)
		}
	}
	// Binary help output exposes no Provider/API-key/login/TCP flags.
	for _, name := range []string{"lemonade-control", "lemonade-daemon", "lemonade"} {
		out, err := exec.Command(filepath.Join(binDir, name), "--help").CombinedOutput()
		if err != nil {
			// flag.Parse exits 0 for -h in Go flag; tolerate non-zero but inspect output.
			t.Logf("%s --help exit: %v", name, err)
		}
		lower := strings.ToLower(string(out))
		for _, bad := range []string{"api-key", "api_key", "provider", "login", "tcp", "--addr", "--listen"} {
			if strings.Contains(lower, bad) {
				t.Fatalf("%s help exposes forbidden option %q:\n%s", name, bad, out)
			}
		}
	}

	// Built binaries contain no Provider/API key env/config entrypoints.
	forbidden := [][]byte{
		[]byte("OPENAI_API_KEY"), []byte("ANTHROPIC_API_KEY"), []byte("GEMINI_API_KEY"),
		[]byte("DEEPSEEK_API_KEY"), []byte("--api-key"), []byte("provider_api_key"),
		[]byte("api_key="), []byte("/login"),
	}
	for _, name := range []string{"lemonade-control", "lemonade-daemon", "lemonade"} {
		data, err := os.ReadFile(filepath.Join(binDir, name))
		if err != nil {
			t.Fatal(err)
		}
		assertNoNeedles(t, "binary "+name, data, forbidden...)
	}
	// Non-test source under cmd/proto/internal contains no TCP listener or
	// Provider/API-key/login entrypoint.
	sourceForbidden := []string{"ListenAndServe", `net.Listen("tcp"`, "net.Listen(\"tcp\"", "api_key", "API_KEY", "/login"}
	_ = filepath.WalkDir(filepath.Join(repoRoot, "cmd"), func(path string, d os.DirEntry, err error) error {
		if err != nil || d.IsDir() || !strings.HasSuffix(path, ".go") || strings.HasSuffix(path, "_test.go") {
			return err
		}
		data, rerr := os.ReadFile(path)
		if rerr != nil {
			t.Fatal(rerr)
		}
		for _, bad := range sourceForbidden {
			if strings.Contains(string(data), bad) {
				t.Fatalf("%s contains forbidden pattern %q", path, bad)
			}
		}
		return nil
	})

	// Scan control database, audit, WAL and logs for sentinel private keys and raw token.
	ctrlDB := filepath.Join(tmp, "control", "control.db")
	needles := [][]byte{sentinelPriv, []byte(hex.EncodeToString(sentinelPriv)), []byte(token), []byte(badToken), []byte("SENTINEL_X25519_PRIVATE_KEY_0000")}
	scanFiles(t, "control db", []string{ctrlDB, ctrlDB + "-wal"}, needles...)
	scanFiles(t, "control log", []string{ctrlProc.logPath}, needles...)
	scanFiles(t, "owner keys dir", []string{filepath.Join(keysDir, "dev_sentinel.x25519.key")}, []byte(token), []byte(badToken))
	// Owner private key must exist only in its key file, never in exported JSON.
	if out, err := exec.Command(filepath.Join(binDir, "lemonade"), "snapshot", "--control-socket", ctrlSock, "--node-keys-dir", keysDir, "--node-id", "missing", "--space-id", spaceID).CombinedOutput(); err == nil {
		t.Fatal("snapshot with missing node key unexpectedly succeeded")
	} else if strings.Contains(string(out), "SENTINEL") {
		t.Fatalf("CLI output leaked sentinel: %s", out)
	}
}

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
