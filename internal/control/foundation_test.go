package control

import (
	"bytes"
	"context"
	"crypto/ed25519"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/lemonade-app/lemonade/internal/domain"
	"github.com/lemonade-app/lemonade/internal/store"
)

func TestMigrationsReentrantAndUnknown(t *testing.T) {
	ctx := context.Background()
	dir := t.TempDir()
	db, err := store.Open(store.Config{Dir: dir, DBName: "control"})
	if err != nil {
		t.Fatalf("store.Open: %v", err)
	}
	if err := store.Migrate(ctx, db, controlMigrations()); err != nil {
		t.Fatalf("first Migrate: %v", err)
	}
	if err := store.Migrate(ctx, db, controlMigrations()); err != nil {
		t.Fatalf("reentrant Migrate: %v", err)
	}
	if err := store.Migrate(ctx, db, []store.Migration{{Version: 1, Name: "different", SQL: "SELECT 1"}}); err == nil {
		t.Fatalf("expected unknown migration failure on name mismatch")
	} else {
		requireCode(t, err, domain.CodeUnknownMigration)
	}
	if err := db.Close(); err != nil {
		t.Fatalf("close store: %v", err)
	}
	svc, err := Open(Config{DataDir: dir, Clock: domain.NewFakeClock(time.UnixMilli(1000))})
	if err != nil {
		t.Fatalf("Open after existing migration: %v", err)
	}
	if err := svc.Close(); err != nil {
		t.Fatalf("close service: %v", err)
	}

	dir2 := t.TempDir()
	db2, err := store.Open(store.Config{Dir: dir2, DBName: "control"})
	if err != nil {
		t.Fatalf("store.Open dir2: %v", err)
	}
	if err := store.Migrate(ctx, db2, controlMigrations()); err != nil {
		t.Fatalf("Migrate dir2: %v", err)
	}
	if _, err := db2.WriteDB().Exec(`INSERT INTO schema_migrations(version, name, applied_at) VALUES(3, 'future', 0)`); err != nil {
		t.Fatalf("insert future migration: %v", err)
	}
	if err := db2.Close(); err != nil {
		t.Fatalf("close db2: %v", err)
	}
	if _, err := Open(Config{DataDir: dir2, Clock: domain.NewFakeClock(time.UnixMilli(1000))}); err == nil {
		t.Fatalf("expected unknown migration failure for newer schema")
	} else {
		requireCode(t, err, domain.CodeUnknownMigration)
	}
}

func TestAuditAppendOnlyAndAtomic(t *testing.T) {
	env := newEnv(t, nil)
	owner, res := env.initOwner()
	before := env.auditRows()
	if len(before) < 2 {
		t.Fatalf("expected init and snapshot audit rows, got %d", len(before))
	}
	if _, err := env.svc.DB().WriteDB().Exec(`UPDATE audit_log SET result = 'tampered' WHERE audit_id = 1`); err == nil {
		t.Fatalf("expected audit UPDATE rejection")
	}
	if _, err := env.svc.DB().WriteDB().Exec(`DELETE FROM audit_log WHERE audit_id = 1`); err == nil {
		t.Fatalf("expected audit DELETE rejection")
	}
	after := env.auditRows()
	if len(after) != len(before) || after[0] != before[0] {
		t.Fatalf("audit rows changed after rejected mutation")
	}

	// Force the audit insert inside a state-changing transaction to fail and
	// verify the state change rolls back with it.
	if _, err := env.svc.DB().WriteDB().Exec(`CREATE TRIGGER test_fail_audit BEFORE INSERT ON audit_log BEGIN SELECT RAISE(ABORT, 'audit fail'); END`); err != nil {
		t.Fatalf("create trigger: %v", err)
	}
	var idemBefore int
	if err := env.svc.DB().ReadDB().QueryRow(`SELECT COUNT(*) FROM idempotency_ops`).Scan(&idemBefore); err != nil {
		t.Fatalf("count idempotency: %v", err)
	}
	req := env.issueInviteReq(owner, res.SpaceID, domain.NewID("op"), string(domain.RoleViewer), domain.NodeScope{All: true})
	if _, err := env.svc.IssueInvite(context.Background(), req); err == nil {
		t.Fatalf("expected internal error when audit insert fails")
	} else {
		requireCode(t, err, domain.CodeInternal)
	}
	if n := env.countRows("invites"); n != 0 {
		t.Fatalf("invite state leaked after rollback: %d", n)
	}
	if n := env.countRows("idempotency_ops"); n != idemBefore {
		t.Fatalf("idempotency row leaked after rollback: %d != %d", n, idemBefore)
	}
	if n := env.countAudit("issue_invite", "", ""); n != 0 {
		t.Fatalf("unexpected issue_invite audit after rollback: %d", n)
	}
	if _, err := env.svc.DB().WriteDB().Exec(`DROP TRIGGER test_fail_audit`); err != nil {
		t.Fatalf("drop trigger: %v", err)
	}
	if _, err := env.svc.IssueInvite(context.Background(), req); err != nil {
		t.Fatalf("IssueInvite after trigger drop: %v", err)
	}
	if n := env.countRows("invites"); n != 1 {
		t.Fatalf("expected 1 invite, got %d", n)
	}
	if n := env.countAudit("issue_invite", "ok", ""); n != 1 {
		t.Fatalf("expected 1 issue_invite audit, got %d", n)
	}
}

func TestInitializeSpaceSuccessAndIdempotency(t *testing.T) {
	env := newEnv(t, nil)
	owner := newTestDevice(t, "dev")
	start := env.now()
	issued, exp := env.window(10 * time.Minute)
	req := owner.initRequest(t, "Home Space", "init-nonce", "init-idem", issued, exp)
	res, err := env.svc.InitializeSpace(context.Background(), req)
	if err != nil {
		t.Fatalf("InitializeSpace: %v", err)
	}
	if res.SpaceID == "" || !strings.HasPrefix(res.SpaceID, "space_") {
		t.Fatalf("unexpected space id %q", res.SpaceID)
	}
	if len(res.AuthorityPublicKey) != ed25519.PublicKeySize {
		t.Fatalf("unexpected authority key length %d", len(res.AuthorityPublicKey))
	}
	if res.AuthorityFingerprint != domain.Fingerprint(res.AuthorityPublicKey) {
		t.Fatalf("fingerprint mismatch")
	}
	if res.AuthVersion != 1 || res.DirectorySeq != 1 {
		t.Fatalf("unexpected versions %d/%d", res.AuthVersion, res.DirectorySeq)
	}
	if !bytes.Equal(env.svc.AuthorityPublicKey(), res.AuthorityPublicKey) || env.svc.AuthorityFingerprint() != res.AuthorityFingerprint {
		t.Fatalf("service authority accessors mismatch")
	}
	if env.svc.Clock() != env.clock {
		t.Fatalf("Clock accessor mismatch")
	}
	if n := env.countRows("spaces"); n != 1 {
		t.Fatalf("expected 1 space, got %d", n)
	}
	if n := env.countRows("devices"); n != 1 {
		t.Fatalf("expected 1 device, got %d", n)
	}
	if n := env.countRows("directory_snapshots"); n != 1 {
		t.Fatalf("expected 1 snapshot, got %d", n)
	}
	var seq, av, issuedAt, validUntil int64
	var blob, sig, digest []byte
	if err := env.svc.DB().ReadDB().QueryRow(`SELECT directory_seq, auth_version, issued_at, valid_until, blob, signature, digest FROM directory_snapshots`).
		Scan(&seq, &av, &issuedAt, &validUntil, &blob, &sig, &digest); err != nil {
		t.Fatalf("load snapshot: %v", err)
	}
	snap := &domain.SignedSnapshot{Blob: blob, Signature: sig, Digest: digest, DirectorySeq: uint64(seq), AuthVersion: uint64(av), IssuedAt: issuedAt, ValidUntil: validUntil, SpaceID: res.SpaceID}
	decoded := verifySnapshot(t, res.AuthorityPublicKey, snap)
	if decoded.AuthorityKeyID == "" {
		t.Fatalf("missing authority key id")
	}
	if decoded.IssuedAt != start || decoded.ValidUntil != start+(72*time.Hour).Milliseconds() {
		t.Fatalf("unexpected validity %d..%d", decoded.IssuedAt, decoded.ValidUntil)
	}
	d := findDevice(decoded, owner.id)
	if d == nil || d.Role != string(domain.RoleOwner) || d.Status != domain.StatusActive || !d.NodeScope.All {
		t.Fatalf("unexpected owner entry: %+v", d)
	}
	if n := env.countAudit("initialize_space", "ok", ""); n != 1 {
		t.Fatalf("expected 1 init audit, got %d", n)
	}
	if n := env.countAudit("directory_snapshot.issued", "ok", ""); n != 1 {
		t.Fatalf("expected 1 snapshot audit, got %d", n)
	}
	var tableName string
	if err := env.svc.DB().ReadDB().QueryRow(`SELECT name FROM sqlite_master WHERE type='table' AND (lower(name) LIKE '%account%' OR lower(name) LIKE '%password%' OR lower(name) LIKE '%user%') LIMIT 1`).Scan(&tableName); err == nil {
		t.Fatalf("unexpected account-like table %q", tableName)
	}

	// Idempotent retry returns the stored result without side effects.
	res2, err := env.svc.InitializeSpace(context.Background(), req)
	if err != nil {
		t.Fatalf("retry InitializeSpace: %v", err)
	}
	if res2.SpaceID != res.SpaceID || res2.AuthorityFingerprint != res.AuthorityFingerprint || res2.AuthVersion != 1 || res2.DirectorySeq != 1 {
		t.Fatalf("retry result mismatch: %+v", res2)
	}
	if env.countRows("spaces") != 1 || env.countRows("devices") != 1 || env.countRows("directory_snapshots") != 1 {
		t.Fatalf("retry created duplicate state")
	}
	if n := env.countAudit("initialize_space", "", ""); n != 1 {
		t.Fatalf("retry wrote extra init audit: %d", n)
	}

	// Same idempotency key with a different payload conflicts.
	other := newTestDevice(t, "dev")
	issued2, exp2 := env.window(10 * time.Minute)
	conflictReq := other.initRequest(t, "Other Space", "other-nonce", "init-idem", issued2, exp2)
	_, err = env.svc.InitializeSpace(context.Background(), conflictReq)
	requireCode(t, err, domain.CodeIdempotencyConflict)
	if env.countRows("spaces") != 1 || env.countRows("devices") != 1 {
		t.Fatalf("conflict changed state")
	}
	if n := env.countAudit("initialize_space", "failed", domain.CodeIdempotencyConflict); n != 1 {
		t.Fatalf("expected idempotency conflict audit, got %d", n)
	}

	// New idempotency key after initialization is rejected.
	third := newTestDevice(t, "dev")
	issued3, exp3 := env.window(10 * time.Minute)
	_, err = env.svc.InitializeSpace(context.Background(), third.initRequest(t, "Third", "n", "new-idem", issued3, exp3))
	requireCode(t, err, domain.CodeSpaceAlreadyInitialized)

	// Retry of an already committed request still returns stored result after expiry.
	env.clock.Advance(time.Hour)
	res3, err := env.svc.InitializeSpace(context.Background(), req)
	if err != nil || res3.SpaceID != res.SpaceID {
		t.Fatalf("retry after expiry: %+v, %v", res3, err)
	}
}

func TestInitializeSpaceUnauthenticated(t *testing.T) {
	env := newEnv(t, nil)
	owner := newTestDevice(t, "dev")
	issued, exp := env.window(10 * time.Minute)
	base := owner.initRequest(t, "Home", "nonce", "idem", issued, exp)

	tampered := base
	tampered.Signature = append([]byte(nil), base.Signature...)
	tampered.Signature[0] ^= 0x01
	_, err := env.svc.InitializeSpace(context.Background(), tampered)
	requireCode(t, err, domain.CodeInvalidSignature)

	badKeys := base
	badKeys.X25519Public = make([]byte, 32)
	_, err = env.svc.InitializeSpace(context.Background(), badKeys)
	requireCode(t, err, domain.CodeInvalidKey)

	now := env.now()
	expired := owner.initRequest(t, "Home", "nonce", "idem", now-(10*time.Minute).Milliseconds(), now-(5*time.Minute).Milliseconds())
	_, err = env.svc.InitializeSpace(context.Background(), expired)
	requireCode(t, err, domain.CodeRequestExpired)

	future := owner.initRequest(t, "Home", "nonce", "idem", now+(10*time.Minute).Milliseconds(), now+(20*time.Minute).Milliseconds())
	_, err = env.svc.InitializeSpace(context.Background(), future)
	requireCode(t, err, domain.CodeRequestExpired)

	missing := base
	missing.SpaceName = ""
	_, err = env.svc.InitializeSpace(context.Background(), missing)
	requireCode(t, err, domain.CodeInvalidPayload)

	other := newTestDevice(t, "dev")
	wrongSignerSig, err := domain.SignInitProof(other.edPriv, base.SpaceName, base.DeviceID, base.Ed25519Public, base.X25519Public, base.Nonce, base.IssuedAt, base.ExpiresAt, base.IdempotencyKey)
	if err != nil {
		t.Fatalf("sign: %v", err)
	}
	wrongSigner := base
	wrongSigner.Signature = wrongSignerSig
	_, err = env.svc.InitializeSpace(context.Background(), wrongSigner)
	requireCode(t, err, domain.CodeInvalidSignature)

	if n := env.countRows("spaces"); n != 0 {
		t.Fatalf("unauthenticated init created space: %d", n)
	}
	if n := env.countRows("devices"); n != 0 {
		t.Fatalf("unauthenticated init created device: %d", n)
	}
	if n := env.countRows("directory_snapshots"); n != 0 {
		t.Fatalf("unauthenticated init created snapshot: %d", n)
	}
	for _, code := range []string{domain.CodeInvalidSignature, domain.CodeInvalidKey, domain.CodeRequestExpired, domain.CodeInvalidPayload} {
		if n := env.countAudit("initialize_space", "", code); n == 0 {
			t.Fatalf("missing denial audit for %s", code)
		}
	}
}

func TestInitializeSpaceConcurrent20(t *testing.T) {
	env := newEnv(t, nil)
	owner := newTestDevice(t, "dev")
	issued, exp := env.window(10 * time.Minute)
	req := owner.initRequest(t, "Home", "nonce", "idem", issued, exp)
	const n = 20
	results := make([]*InitResult, n)
	errs := make([]error, n)
	var wg sync.WaitGroup
	start := make(chan struct{})
	for i := 0; i < n; i++ {
		wg.Add(1)
		go func(i int) {
			defer wg.Done()
			<-start
			results[i], errs[i] = env.svc.InitializeSpace(context.Background(), req)
		}(i)
	}
	close(start)
	wg.Wait()
	for i := 0; i < n; i++ {
		if errs[i] != nil {
			t.Fatalf("goroutine %d: %v", i, errs[i])
		}
		if results[i] == nil || results[i].SpaceID != results[0].SpaceID || results[i].AuthVersion != 1 || results[i].DirectorySeq != 1 {
			t.Fatalf("goroutine %d result mismatch: %+v", i, results[i])
		}
	}
	if env.countRows("spaces") != 1 || env.countRows("devices") != 1 || env.countRows("directory_snapshots") != 1 {
		t.Fatalf("concurrent init created duplicates: spaces=%d devices=%d snapshots=%d",
			env.countRows("spaces"), env.countRows("devices"), env.countRows("directory_snapshots"))
	}
	if n := env.countAudit("initialize_space", "ok", ""); n != 1 {
		t.Fatalf("expected 1 init audit, got %d", n)
	}
}
