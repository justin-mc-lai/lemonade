package control

import (
	"bytes"
	"context"
	"database/sql"
	"encoding/base64"
	"encoding/hex"
	"fmt"
	"io/fs"
	"log/slog"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/lemonade-app/lemonade/internal/domain"
	"github.com/lemonade-app/lemonade/internal/keystore"
)

func dumpAllTables(t *testing.T, db *sql.DB) []byte {
	t.Helper()
	rows, err := db.Query(`SELECT name FROM sqlite_master WHERE type = 'table' AND name NOT LIKE 'sqlite_%' ORDER BY name`)
	if err != nil {
		t.Fatalf("list tables: %v", err)
	}
	var names []string
	for rows.Next() {
		var name string
		if err := rows.Scan(&name); err != nil {
			t.Fatalf("scan table: %v", err)
		}
		names = append(names, name)
	}
	if err := rows.Err(); err != nil {
		t.Fatalf("list tables err: %v", err)
	}
	_ = rows.Close()
	var out bytes.Buffer
	for _, name := range names {
		r, err := db.Query(`SELECT * FROM ` + name)
		if err != nil {
			t.Fatalf("query %s: %v", name, err)
		}
		cols, err := r.Columns()
		if err != nil {
			t.Fatalf("columns %s: %v", name, err)
		}
		for r.Next() {
			vals := make([]any, len(cols))
			ptrs := make([]any, len(cols))
			for i := range vals {
				ptrs[i] = &vals[i]
			}
			if err := r.Scan(ptrs...); err != nil {
				t.Fatalf("scan %s: %v", name, err)
			}
			out.WriteString(name)
			out.WriteByte(0)
			for _, v := range vals {
				switch x := v.(type) {
				case []byte:
					out.Write(x)
				case string:
					out.WriteString(x)
				default:
					fmt.Fprintf(&out, "%v", x)
				}
				out.WriteByte(0)
			}
		}
		if err := r.Err(); err != nil {
			t.Fatalf("rows %s: %v", name, err)
		}
		_ = r.Close()
	}
	return out.Bytes()
}

func readDBFiles(t *testing.T, dir string) []byte {
	t.Helper()
	var out bytes.Buffer
	err := filepath.WalkDir(dir, func(path string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if d.IsDir() {
			if d.Name() == "keys" {
				return filepath.SkipDir
			}
			return nil
		}
		if strings.HasSuffix(d.Name(), ".lock") {
			return nil
		}
		data, err := os.ReadFile(path)
		if err != nil {
			return err
		}
		out.Write(data)
		return nil
	})
	if err != nil {
		t.Fatalf("readDBFiles: %v", err)
	}
	return out.Bytes()
}

func secretEncodings(raw []byte) [][]byte {
	return [][]byte{
		raw,
		[]byte(base64.StdEncoding.EncodeToString(raw)),
		[]byte(base64.RawURLEncoding.EncodeToString(raw)),
		[]byte(hex.EncodeToString(raw)),
	}
}

func assertNoSecrets(t *testing.T, label string, data []byte, sentinels map[string][][]byte) {
	t.Helper()
	for name, encs := range sentinels {
		for _, enc := range encs {
			if len(enc) == 0 {
				continue
			}
			if bytes.Contains(data, enc) {
				t.Fatalf("%s leaked secret %s", label, name)
			}
		}
	}
}

func TestSecretsNotLeaked(t *testing.T) {
	dir := t.TempDir()
	clock := domain.NewFakeClock(time.Date(2026, 3, 4, 5, 6, 7, 0, time.UTC))
	logBuf := &safeBuffer{}
	cfg := Config{
		DataDir: dir,
		Clock:   clock,
		Logger:  slog.New(slog.NewTextHandler(logBuf, &slog.HandlerOptions{Level: slog.LevelDebug})),
	}
	svc, err := Open(cfg)
	if err != nil {
		t.Fatalf("Open: %v", err)
	}
	t.Cleanup(func() { _ = svc.Close() })
	env := &testEnv{t: t, dir: dir, clock: clock, svc: svc, logBuf: logBuf, cfg: cfg}
	ctx := context.Background()

	owner := newTestDevice(t, "dev")
	ownerPriv := append([]byte(nil), owner.edPriv...)
	ownerXPriv := append([]byte(nil), owner.xPriv...)
	issued, exp := env.window(10 * time.Minute)
	initRes, err := svc.InitializeSpace(ctx, owner.initRequest(t, "Home", "init-nonce", "init-idem", issued, exp))
	if err != nil {
		t.Fatalf("InitializeSpace: %v", err)
	}
	spaceID := initRes.SpaceID

	inv := env.issueInvite(owner, spaceID, string(domain.RoleCollaborator), domain.NodeScope{All: true})
	tokenSentinel := []byte(inv.Token)
	if len(tokenSentinel) == 0 {
		t.Fatalf("empty token")
	}
	// Retry metadata must also not carry the token.
	retry, err := svc.IssueInvite(ctx, env.issueInviteReq(owner, spaceID, "different-op", string(domain.RoleViewer), domain.NodeScope{All: true}))
	if err != nil {
		t.Fatalf("second invite: %v", err)
	}
	_ = retry

	dev2 := newTestDevice(t, "dev")
	dev2Priv := append([]byte(nil), dev2.edPriv...)
	dev2XPriv := append([]byte(nil), dev2.xPriv...)
	claim := env.claim(dev2, inv.Token, "nonce-"+dev2.id)
	if _, err := svc.ApproveInviteClaim(ctx, env.approveReq(owner, spaceID, "op-approve-secret", claim.ClaimID)); err != nil {
		t.Fatalf("ApproveInviteClaim: %v", err)
	}

	node := newTestDevice(t, "node")
	nodePriv := append([]byte(nil), node.edPriv...)
	nodeXPriv := append([]byte(nil), node.xPriv...)
	env.registerNode(owner, spaceID, node, "node-1")

	authPriv, err := svc.keys.Get(ctx, authorityKeyID, keystore.KindEd25519)
	if err != nil {
		t.Fatalf("get authority key: %v", err)
	}

	// Collect error strings from denial paths too.
	var errStrings []string
	collectErr := func(e error) {
		if e != nil {
			errStrings = append(errStrings, e.Error())
		}
	}
	badOp := env.issueInviteReq(owner, spaceID, domain.NewID("op"), string(domain.RoleViewer), domain.NodeScope{All: true})
	badOp.Signature = append([]byte(nil), badOp.Signature...)
	badOp.Signature[0] ^= 0x01
	_, err = svc.IssueInvite(ctx, badOp)
	collectErr(err)

	badClaim := env.claimReq(dev2, inv.Token, "nonce-x")
	badClaim.Token = "invalid-token"
	_, err = svc.ClaimInvite(ctx, badClaim)
	collectErr(err)

	badClaim2 := env.claimReq(newTestDevice(t, "dev"), inv.Token, "nonce-y")
	badClaim2.Signature = append([]byte(nil), badClaim2.Signature...)
	badClaim2.Signature[0] ^= 0x01
	_, err = svc.ClaimInvite(ctx, badClaim2)
	collectErr(err)

	badNode := env.registerNodeReq(owner, spaceID, newTestDevice(t, "node"), "bad-node", domain.NewID("op"))
	badNode.NodeSignature = append([]byte(nil), badNode.NodeSignature...)
	badNode.NodeSignature[0] ^= 0x01
	_, err = svc.RegisterNode(ctx, badNode)
	collectErr(err)

	_, err = svc.GetDirectorySnapshot(ctx, env.readReq(spaceID, newTestDevice(t, "node"), domain.RequestKindDirectorySnapshot, 5*time.Minute))
	collectErr(err)

	// Last-owner protection denial.
	_, err = svc.RevokeDevice(ctx, env.revokeDeviceReq(owner, spaceID, domain.NewID("op"), owner.id))
	collectErr(err)

	for _, s := range errStrings {
		if strings.Contains(s, "\n") || strings.Contains(s, "goroutine") || strings.Contains(s, "runtime.") {
			t.Fatalf("error contains stack-like content: %q", s)
		}
	}

	sentinels := map[string][][]byte{
		"owner-ed25519-private": secretEncodings(ownerPriv),
		"owner-x25519-private":  secretEncodings(ownerXPriv),
		"dev2-ed25519-private":  secretEncodings(dev2Priv),
		"dev2-x25519-private":   secretEncodings(dev2XPriv),
		"node-ed25519-private":  secretEncodings(nodePriv),
		"node-x25519-private":   secretEncodings(nodeXPriv),
		"authority-private":     secretEncodings(authPriv),
		"invite-token":          {tokenSentinel, []byte(base64.StdEncoding.EncodeToString(tokenSentinel))},
	}

	// Error strings.
	assertNoSecrets(t, "errors", []byte(strings.Join(errStrings, "\n")), sentinels)

	// Logs.
	logData := []byte(logBuf.String())
	assertNoSecrets(t, "logs", logData, sentinels)
	if !strings.Contains(logBuf.String(), "action=") {
		t.Fatalf("expected structured logs to be captured")
	}

	// Database dump (all tables, including audit and idempotency metadata).
	dump := dumpAllTables(t, svc.DB().ReadDB())
	assertNoSecrets(t, "database dump", dump, sentinels)

	// Raw database files (WAL included), excluding the protected keystore dir.
	rawDB := readDBFiles(t, dir)
	assertNoSecrets(t, "database files", rawDB, sentinels)

	// Audit rows explicitly: snapshot issuance and authorization changes share versions.
	var latestSeq, latestAuth int64
	if err := svc.DB().ReadDB().QueryRow(`SELECT directory_seq, auth_version FROM spaces WHERE id = 1`).Scan(&latestSeq, &latestAuth); err != nil {
		t.Fatalf("space versions: %v", err)
	}
	var auditAuth, auditSeq int64
	if err := svc.DB().ReadDB().QueryRow(`SELECT auth_version, directory_seq FROM audit_log WHERE action = 'directory_snapshot.issued' ORDER BY audit_id DESC LIMIT 1`).Scan(&auditAuth, &auditSeq); err != nil {
		t.Fatalf("snapshot audit: %v", err)
	}
	if auditAuth != latestAuth || auditSeq != latestSeq {
		t.Fatalf("snapshot audit versions %d/%d != space %d/%d", auditAuth, auditSeq, latestAuth, latestSeq)
	}
	var revokeAuditAuth int64
	if err := svc.DB().ReadDB().QueryRow(`SELECT auth_version FROM audit_log WHERE action = 'revoke_device' AND result = 'denied' ORDER BY audit_id DESC LIMIT 1`).Scan(&revokeAuditAuth); err != nil {
		t.Fatalf("denial audit: %v", err)
	}
	if revokeAuditAuth != latestAuth {
		t.Fatalf("denial audit version %d != current %d", revokeAuditAuth, latestAuth)
	}
	var idemJSON string
	if err := svc.DB().ReadDB().QueryRow(`SELECT result_json FROM idempotency_ops WHERE scope = ? ORDER BY created_at DESC LIMIT 1`, spaceOpScope).Scan(&idemJSON); err != nil {
		t.Fatalf("idempotency json: %v", err)
	}
	assertNoSecrets(t, "idempotency result", []byte(idemJSON), sentinels)

	// Keystore permissions remain restricted.
	info, err := os.Stat(filepath.Join(dir, "keys"))
	if err != nil {
		t.Fatalf("stat keys dir: %v", err)
	}
	if info.Mode().Perm() != 0o700 {
		t.Fatalf("keys dir mode %o", info.Mode().Perm())
	}
	entries, err := os.ReadDir(filepath.Join(dir, "keys"))
	if err != nil {
		t.Fatalf("read keys dir: %v", err)
	}
	if len(entries) == 0 {
		t.Fatalf("authority key file missing")
	}
	for _, e := range entries {
		fi, err := e.Info()
		if err != nil {
			t.Fatalf("stat key file: %v", err)
		}
		if fi.Mode().Perm() != 0o600 {
			t.Fatalf("key file %s mode %o", e.Name(), fi.Mode().Perm())
		}
	}
}
