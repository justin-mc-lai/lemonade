package command_test

import (
	"context"
	"database/sql"
	"testing"

	"github.com/lemonade-app/lemonade/internal/command"
	"github.com/lemonade-app/lemonade/internal/domain"
	"github.com/lemonade-app/lemonade/internal/store"
)

const inboxSchema = `CREATE TABLE command_inbox (
  command_id TEXT PRIMARY KEY, signer_id TEXT NOT NULL, envelope_digest TEXT NOT NULL,
  payload_hash BLOB NOT NULL, command_type TEXT NOT NULL, status TEXT NOT NULL,
  outcome TEXT NOT NULL DEFAULT '', reason_code TEXT NOT NULL DEFAULT '', result_json BLOB NOT NULL DEFAULT x'',
  session_id TEXT NOT NULL DEFAULT '', incarnation_id TEXT NOT NULL DEFAULT '', approval_id TEXT NOT NULL DEFAULT '',
  created_at INTEGER NOT NULL, updated_at INTEGER NOT NULL
)`

func openInboxDB(t *testing.T) *store.DB {
	t.Helper()
	db, err := store.Open(store.Config{Dir: t.TempDir(), DBName: "cmd"})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = db.Close() })
	if _, err := db.WriteDB().Exec(inboxSchema); err != nil {
		t.Fatal(err)
	}
	return db
}

func signedEnvelope(t *testing.T, priv []byte, mutate func(*domain.CommandEnvelope)) domain.CommandEnvelope {
	t.Helper()
	env := domain.CommandEnvelope{
		SchemaVersion: 1,
		SpaceID:       "spc_1",
		CommandID:     "cmd_1",
		Type:          domain.CommandTypeSessionPause,
		Target:        domain.CommandTarget{NodeID: "node_1", SessionID: "ses_1"},
		Actor:         domain.CommandActor{Kind: "user", ID: "usr_1", DeviceID: "dev_1"},
		IssuedAt:      1000,
		ExpiresAt:     2000,
		Payload:       []byte("payload"),
		SignerID:      "dev_1",
	}
	if mutate != nil {
		mutate(&env)
	}
	if err := domain.SignCommandEnvelope(priv, &env); err != nil {
		t.Fatal(err)
	}
	return env
}

func TestValidateAndVerifySignature(t *testing.T) {
	pub, priv, err := domain.GenerateEd25519()
	if err != nil {
		t.Fatal(err)
	}
	env := signedEnvelope(t, priv, nil)
	if err := command.ValidateEnvelope(env); err != nil {
		t.Fatalf("valid envelope rejected: %v", err)
	}
	if err := command.VerifySignature(pub, env); err != nil {
		t.Fatalf("valid signature rejected: %v", err)
	}
	// Tamper every signed field class.
	cases := map[string]func(*domain.CommandEnvelope){
		"space":      func(e *domain.CommandEnvelope) { e.SpaceID = "spc_2" },
		"target":     func(e *domain.CommandEnvelope) { e.Target.SessionID = "ses_2" },
		"type":       func(e *domain.CommandEnvelope) { e.Type = domain.CommandTypeSessionStop },
		"time":       func(e *domain.CommandEnvelope) { e.ExpiresAt++ },
		"precond":    func(e *domain.CommandEnvelope) { e.Preconditions.Epoch = 9 },
		"payload":    func(e *domain.CommandEnvelope) { e.Payload = []byte("tampered") },
		"payloadhsh": func(e *domain.CommandEnvelope) { e.PayloadHash = domain.SHA256([]byte("other")) },
		"signer":     func(e *domain.CommandEnvelope) { e.SignerID = "dev_2" },
	}
	for name, mut := range cases {
		bad := env
		mut(&bad)
		if err := command.VerifySignature(pub, bad); err == nil {
			t.Fatalf("tampered %s accepted", name)
		}
	}
	// Cross-purpose signature: sign the envelope value under another domain label.
	// Using a command signed by a different key must also fail.
	_, otherPriv, _ := domain.GenerateEd25519()
	other := signedEnvelope(t, otherPriv, nil)
	if err := command.VerifySignature(pub, other); err == nil {
		t.Fatal("signature from wrong key accepted")
	}
	// Invalid envelope shapes.
	bad := env
	bad.SchemaVersion = 2
	if err := command.ValidateEnvelope(bad); err == nil {
		t.Fatal("bad schema version accepted")
	}
	bad = env
	bad.Payload = make([]byte, domain.MaxEncodedSize+1)
	if err := command.ValidateEnvelope(bad); err == nil {
		t.Fatal("oversized payload accepted")
	}
	bad = env
	bad.Signature = nil
	if err := command.ValidateEnvelope(bad); err == nil {
		t.Fatal("missing signature accepted")
	}
}

func TestInboxIdempotencyAndConflict(t *testing.T) {
	db := openInboxDB(t)
	pub, priv, _ := domain.GenerateEd25519()
	env := signedEnvelope(t, priv, nil)
	ctx := context.Background()
	if err := db.WithWriteTx(ctx, func(tx *sql.Tx) error {
		return command.InsertTerminalTx(ctx, tx, env, domain.CommandCompleted, domain.OutcomeCompleted, "", []byte(`{"ok":true}`), "ses_1", "inc_1", "", 1000)
	}); err != nil {
		t.Fatal(err)
	}
	entry, err := command.Lookup(ctx, db.ReadDB(), "cmd_1")
	if err != nil || entry == nil {
		t.Fatalf("lookup: %+v err=%v", entry, err)
	}
	if !command.InboxMatch(entry, env) {
		t.Fatal("same envelope should match")
	}
	// Different signer but same command id: conflict.
	_, priv2, _ := domain.GenerateEd25519()
	otherSigner := signedEnvelope(t, priv2, func(e *domain.CommandEnvelope) { e.SignerID = "dev_2" })
	if command.InboxMatch(entry, otherSigner) {
		t.Fatal("different signer matched")
	}
	// Same signer, different payload -> different envelope digest.
	otherPayload := signedEnvelope(t, priv, func(e *domain.CommandEnvelope) { e.Payload = []byte("different") })
	if command.InboxMatch(entry, otherPayload) {
		t.Fatal("different payload matched")
	}
	// Same payload/signer but different signature (non-deterministic or tampered) -> digest differs.
	otherSig := env
	otherSig.Signature = append([]byte(nil), env.Signature...)
	otherSig.Signature[0] ^= 0xff
	if command.InboxMatch(entry, otherSig) {
		t.Fatal("different envelope digest matched")
	}
	// Unique insert conflict is surfaced.
	err = db.WithWriteTx(ctx, func(tx *sql.Tx) error {
		return command.InsertAcceptedTx(ctx, tx, env, "ses_1", "inc_1", "", 1001)
	})
	de, ok := domain.AsError(err)
	if !ok || de.Code != domain.CodeCommandIDConflict {
		t.Fatalf("duplicate insert: %v", err)
	}
	// Update to terminal.
	if err := db.WithWriteTx(ctx, func(tx *sql.Tx) error {
		return command.UpdateResultTx(ctx, tx, "cmd_1", domain.CommandInterrupted, domain.OutcomeInterrupted, "interrupted", []byte(`{"x":1}`), "", "", "", 1002)
	}); err != nil {
		t.Fatal(err)
	}
	entry, _ = command.Lookup(ctx, db.ReadDB(), "cmd_1")
	if entry.Status != domain.CommandInterrupted || entry.Outcome != domain.OutcomeInterrupted || entry.SessionID != "ses_1" {
		t.Fatalf("updated entry: %+v", entry)
	}
	if _, err := command.Lookup(ctx, db.ReadDB(), "missing"); err != nil {
		t.Fatal(err)
	}
	_ = pub
}

func TestAuthorizeNewCommandMatrix(t *testing.T) {
	_, priv, _ := domain.GenerateEd25519()
	now := int64(1500)
	base := signedEnvelope(t, priv, nil)
	device := domain.DeviceEntry{
		DeviceID: "dev_1", Role: string(domain.RoleCollaborator), Status: domain.StatusActive,
		NodeScope: domain.NodeScope{NodeIDs: []string{"node_1"}},
	}
	snap := &domain.DirectorySnapshot{
		SpaceID: "spc_1",
		Devices: []domain.DeviceEntry{device},
		Nodes:   []domain.NodeEntry{{NodeID: "node_1", Status: domain.StatusActive}},
	}
	if err := command.AuthorizeNewCommand(snap, "spc_1", "node_1", base, now); err != nil {
		t.Fatalf("valid collaborator rejected: %v", err)
	}
	// owner also allowed.
	ownerSnap := cloneSnap(snap)
	ownerSnap.Devices[0].Role = string(domain.RoleOwner)
	if err := command.AuthorizeNewCommand(ownerSnap, "spc_1", "node_1", base, now); err != nil {
		t.Fatalf("owner rejected: %v", err)
	}
	// viewer denied.
	viewerSnap := cloneSnap(snap)
	viewerSnap.Devices[0].Role = string(domain.RoleViewer)
	assertCode(t, command.AuthorizeNewCommand(viewerSnap, "spc_1", "node_1", base, now), domain.CodeRoleDenied)
	// revoked.
	revokedSnap := cloneSnap(snap)
	revokedSnap.Devices[0].Status = domain.StatusRevoked
	assertCode(t, command.AuthorizeNewCommand(revokedSnap, "spc_1", "node_1", base, now), domain.CodeMembershipRevoked)
	// pending.
	pendingSnap := cloneSnap(snap)
	pendingSnap.Devices[0].Status = "pending"
	assertCode(t, command.AuthorizeNewCommand(pendingSnap, "spc_1", "node_1", base, now), domain.CodeMembershipNotActive)
	// out of scope.
	scopeSnap := cloneSnap(snap)
	scopeSnap.Devices[0].NodeScope = domain.NodeScope{NodeIDs: []string{"node_2"}}
	assertCode(t, command.AuthorizeNewCommand(scopeSnap, "spc_1", "node_1", base, now), domain.CodeNodeOutOfScope)
	// revoked node.
	nodeSnap := cloneSnap(snap)
	nodeSnap.Nodes[0].Status = domain.StatusRevoked
	assertCode(t, command.AuthorizeNewCommand(nodeSnap, "spc_1", "node_1", base, now), domain.CodeNodeRevoked)
	// missing node.
	missingNode := cloneSnap(snap)
	missingNode.Nodes = nil
	assertCode(t, command.AuthorizeNewCommand(missingNode, "spc_1", "node_1", base, now), domain.CodeNodeRevoked)
	// expired by trusted clock.
	assertCode(t, command.AuthorizeNewCommand(snap, "spc_1", "node_1", base, 2001), domain.CodeCommandExpired)
	// cross space.
	assertCode(t, command.AuthorizeNewCommand(snap, "spc_1", "node_1", base, now), "")
	crossSpace := base
	crossSpace.SpaceID = "spc_2"
	assertCode(t, command.AuthorizeNewCommand(snap, "spc_1", "node_1", crossSpace, now), domain.CodeInvalidSignature)
	// target other node.
	targetOther := base
	targetOther.Target.NodeID = "node_2"
	assertCode(t, command.AuthorizeNewCommand(snap, "spc_1", "node_1", targetOther, now), domain.CodeNodeOutOfScope)
	// unknown device.
	unknown := base
	unknown.SignerID = "dev_unknown"
	assertCode(t, command.AuthorizeNewCommand(snap, "spc_1", "node_1", unknown, now), domain.CodeMembershipNotActive)
	// nil snapshot is retryable authorization_unavailable.
	err := command.AuthorizeNewCommand(nil, "spc_1", "node_1", base, now)
	de, ok := domain.AsError(err)
	if !ok || de.Code != domain.CodeAuthorizationUnavailable || !de.Retryable {
		t.Fatalf("nil snapshot error: %v", err)
	}
}

func cloneSnap(s *domain.DirectorySnapshot) *domain.DirectorySnapshot {
	c := *s
	c.Devices = append([]domain.DeviceEntry(nil), s.Devices...)
	c.Nodes = append([]domain.NodeEntry(nil), s.Nodes...)
	return &c
}

func assertCode(t *testing.T, err error, code string) {
	t.Helper()
	if code == "" {
		if err != nil {
			t.Fatalf("unexpected error: %v", err)
		}
		return
	}
	de, ok := domain.AsError(err)
	if !ok || de.Code != code {
		t.Fatalf("error = %v, want code %q", err, code)
	}
}

func TestCheckPreconditions(t *testing.T) {
	env := domain.CommandEnvelope{Preconditions: domain.CommandPreconditions{Epoch: 3, State: "running", ExpectedSeq: 7}}
	if err := command.CheckPreconditions(env, 3, "running", 7); err != nil {
		t.Fatalf("matching preconditions rejected: %v", err)
	}
	assertCode(t, command.CheckPreconditions(env, 2, "running", 7), domain.CodeStaleEpoch)
	assertCode(t, command.CheckPreconditions(env, 3, "paused", 7), domain.CodePreconditionFailed)
	assertCode(t, command.CheckPreconditions(env, 3, "running", 8), domain.CodePreconditionFailed)
	empty := domain.CommandEnvelope{}
	if err := command.CheckPreconditions(empty, 9, "exited", 100); err != nil {
		t.Fatalf("zero preconditions should pass: %v", err)
	}
}
