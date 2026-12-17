package domain

import (
	"bytes"
	"crypto/ed25519"
	"encoding/hex"
	"testing"
	"time"
)

func TestCanonicalGoldenVectors(t *testing.T) {
	cases := []struct {
		name string
		v    Value
		want []byte
	}{
		{"none", None(), []byte{0x00}},
		{"bool true", BoolValue(true), []byte{0x01, 0x01}},
		{"bool false", BoolValue(false), []byte{0x01, 0x00}},
		{"u32", U32Value(1), []byte{0x02, 0, 0, 0, 1}},
		{"u64", U64Value(0x0102030405060708), []byte{0x03, 1, 2, 3, 4, 5, 6, 7, 8}},
		{"bytes", BytesValue([]byte{1, 2}), []byte{0x04, 0, 0, 0, 2, 1, 2}},
		{"text", TextValue("hi"), []byte{0x05, 0, 0, 0, 2, 'h', 'i'}},
		{"list", ListValue(BoolValue(true), BoolValue(false)), []byte{0x06, 0, 0, 0, 2, 0x01, 0x01, 0x01, 0x00}},
		{"struct sorted", StructValue(F(2, TextValue("a")), F(1, U32Value(7))), []byte{
			0x07, 0, 0, 0, 2,
			0x00, 0x01, 0x02, 0, 0, 0, 7,
			0x00, 0x02, 0x05, 0, 0, 0, 1, 'a',
		}},
		{"empty struct", StructValue(), []byte{0x07, 0, 0, 0, 0}},
	}
	for _, tc := range cases {
		got, err := Encode(tc.v)
		if err != nil {
			t.Fatalf("%s: encode: %v", tc.name, err)
		}
		if !bytes.Equal(got, tc.want) {
			t.Fatalf("%s: got %x want %x", tc.name, got, tc.want)
		}
		back, err := Decode(tc.want)
		if err != nil {
			t.Fatalf("%s: decode: %v", tc.name, err)
		}
		again, err := Encode(back)
		if err != nil || !bytes.Equal(again, tc.want) {
			t.Fatalf("%s: roundtrip mismatch %x err=%v", tc.name, again, err)
		}
	}
}

func TestCanonicalSignedBytesGolden(t *testing.T) {
	b, err := SignedBytes("d", StructValue())
	if err != nil {
		t.Fatal(err)
	}
	want := []byte{0, 0, 0, 1, 'd', 0x07, 0, 0, 0, 0}
	if !bytes.Equal(b, want) {
		t.Fatalf("got %x want %x", b, want)
	}
	dom, v, err := DecodeSigned(b)
	if err != nil || dom != "d" || v.Kind != KindStruct {
		t.Fatalf("decode signed: %q %v %v", dom, v, err)
	}
}

func TestCanonicalRejectsMalformed(t *testing.T) {
	bad := [][]byte{
		{0x08},                         // unknown kind
		{0x01, 0x02},                   // bad bool
		{0x02, 0, 0, 0},                // truncated u32
		{0x03, 0, 0, 0, 0, 0, 0, 0},    // truncated u64
		{0x04, 0, 0, 0, 5, 1, 2},       // bytes overrun
		{0x05, 0, 0, 0, 2, 0xff, 0xfe}, // invalid utf-8
		{0x06, 0, 0, 0, 2, 0x01, 0x01}, // list underrun
		{0x07, 0, 0, 0, 2, 0x00, 0x01, 0x01, 0x00, 0x00, 0x01, 0x01, 0x00}, // duplicate tag
		{0x07, 0, 0, 0, 2, 0x00, 0x02, 0x01, 0x00, 0x00, 0x01, 0x01, 0x00}, // descending tag
		{0x07, 0, 0, 0, 1, 0x00, 0x01, 0x01, 0x00, 0x00},                   // trailing byte
		{0x07, 0, 0, 0, 65},         // struct field overflow
		{0x06, 0, 0, 0x10, 0x01},    // list over limit
		{0x04, 0, 0x10, 0x00, 0x01}, // bytes over limit
	}
	for i, in := range bad {
		if _, err := Decode(in); err == nil {
			t.Fatalf("case %d accepted malformed %x", i, in)
		}
	}
	if _, err := Encode(StructValue(F(1, BoolValue(true)), F(1, BoolValue(false)))); err == nil {
		t.Fatal("encode accepted duplicate tags")
	}
	if _, err := Encode(TextValue(string([]byte{0xff}))); err == nil {
		t.Fatal("encode accepted invalid utf-8")
	}
	if _, _, err := DecodeSigned([]byte{0, 0, 0, 0}); err == nil {
		t.Fatal("empty domain accepted")
	}
}

func TestCanonicalDepthLimit(t *testing.T) {
	v := Value{Kind: KindBool, Bool: true}
	for i := 0; i < MaxDepth+1; i++ {
		v = ListValue(v)
	}
	if _, err := Encode(v); err == nil {
		t.Fatal("encode accepted over-depth value")
	}
}

func fixedEdKey(t *testing.T) (ed25519.PublicKey, ed25519.PrivateKey) {
	t.Helper()
	seed := make([]byte, ed25519.SeedSize)
	for i := range seed {
		seed[i] = byte(i + 1)
	}
	priv := ed25519.NewKeyFromSeed(seed)
	return priv.Public().(ed25519.PublicKey), priv
}

func TestDomainSeparatedSignatures(t *testing.T) {
	pub, priv := fixedEdKey(t)
	msg := StructValue(F(1, TextValue("hello")))
	sig, err := SignEd25519(priv, DomainSpaceOp, msg)
	if err != nil {
		t.Fatal(err)
	}
	if err := VerifyEd25519(pub, DomainSpaceOp, msg, sig); err != nil {
		t.Fatalf("valid signature rejected: %v", err)
	}
	if err := VerifyEd25519(pub, DomainCommand, msg, sig); err == nil {
		t.Fatal("cross-domain signature accepted")
	}
	tampered := StructValue(F(1, TextValue("hellp")))
	if err := VerifyEd25519(pub, DomainSpaceOp, tampered, sig); err == nil {
		t.Fatal("tampered message accepted")
	}
	badSig := append([]byte(nil), sig...)
	badSig[0] ^= 1
	if err := VerifyEd25519(pub, DomainSpaceOp, msg, badSig); err == nil {
		t.Fatal("tampered signature accepted")
	}
	if _, err := SignEd25519(priv[:10], DomainSpaceOp, msg); err == nil {
		t.Fatal("short key accepted")
	}
}

func TestKeyGenerationAndInviteDigest(t *testing.T) {
	edPub, edPriv, err := GenerateEd25519()
	if err != nil || len(edPub) != ed25519.PublicKeySize || len(edPriv) != ed25519.PrivateKeySize {
		t.Fatalf("ed25519 generation: %v", err)
	}
	xPriv, xPub, err := GenerateX25519()
	if err != nil || len(xPriv) != 32 || len(xPub) != 32 {
		t.Fatalf("x25519 generation: %v", err)
	}
	derived, err := X25519Public(xPriv)
	if err != nil || !bytes.Equal(derived, xPub) {
		t.Fatalf("x25519 public derivation: %v", err)
	}
	if err := ValidatePublicKeys(edPub, xPub); err != nil {
		t.Fatal(err)
	}
	if err := ValidatePublicKeys(edPub, make([]byte, 32)); err == nil {
		t.Fatal("all-zero x25519 key accepted")
	}

	raw := make([]byte, 32)
	for i := range raw {
		raw[i] = byte(i)
	}
	if got := InviteTokenDigestFromRaw(raw); hex.EncodeToString(got) != "76892f90e6c3e77f28068c5196d78f2a2b0f1a860a3a6d3fe3995f8307bab31e" {
		t.Fatalf("unexpected digest %x", got)
	}
	token := "AAECAwQFBgcICQoLDA0ODxAREhMUFRYXGBkaGxwdHh8"
	got, err := InviteTokenDigest(token)
	if err != nil || hex.EncodeToString(got) != "76892f90e6c3e77f28068c5196d78f2a2b0f1a860a3a6d3fe3995f8307bab31e" {
		t.Fatalf("token digest: %x %v", got, err)
	}
	if _, err := InviteTokenDigest("short"); err == nil {
		t.Fatal("short token accepted")
	}
	genToken, _, genDigest, err := GenerateInviteToken()
	if err != nil || len(genToken) != 43 || len(genDigest) != 32 {
		t.Fatalf("generate invite token: %v len=%d", err, len(genToken))
	}
}

func TestSnapshotSignVerify(t *testing.T) {
	pub, priv := fixedEdKey(t)
	snap := &DirectorySnapshot{
		SpaceID: "space_1", DirectorySeq: 3, AuthVersion: 2,
		IssuedAt: 1000, ValidUntil: 2000, AuthorityKeyID: "authority",
		Devices: []DeviceEntry{{DeviceID: "dev_b", Ed25519Public: bytes.Repeat([]byte{1}, 32), X25519Public: bytes.Repeat([]byte{2}, 32), Role: string(RoleOwner), Status: StatusActive, NodeScope: NodeScope{All: true}}},
		Nodes:   []NodeEntry{{NodeID: "node_1", Ed25519Public: bytes.Repeat([]byte{3}, 32), X25519Public: bytes.Repeat([]byte{4}, 32), Name: "n", Status: StatusActive}},
	}
	blob, sig, digest, err := SignDirectorySnapshot(priv, snap)
	if err != nil {
		t.Fatal(err)
	}
	if len(digest) != 32 || len(sig) != ed25519.SignatureSize {
		t.Fatalf("unexpected lengths")
	}
	decoded, err := VerifyDirectorySnapshot(pub, blob, sig)
	if err != nil {
		t.Fatal(err)
	}
	if decoded.SpaceID != snap.SpaceID || decoded.DirectorySeq != 3 || len(decoded.Devices) != 1 || decoded.Devices[0].NodeScope.All != true {
		t.Fatalf("decoded mismatch: %+v", decoded)
	}
	tampered := append([]byte(nil), blob...)
	tampered[len(tampered)-1] ^= 1
	if _, err := VerifyDirectorySnapshot(pub, tampered, sig); err == nil {
		t.Fatal("tampered snapshot accepted")
	}
	_, otherPriv := func() (ed25519.PublicKey, ed25519.PrivateKey) {
		seed := bytes.Repeat([]byte{9}, ed25519.SeedSize)
		p := ed25519.NewKeyFromSeed(seed)
		return p.Public().(ed25519.PublicKey), p
	}()
	if _, err := VerifyDirectorySnapshot(pub, blob, ed25519.Sign(otherPriv, blob)); err == nil {
		t.Fatal("wrong key snapshot accepted")
	}
}

func TestOpsReadRequestCommandAndApprovalBindings(t *testing.T) {
	pub, priv := fixedEdKey(t)
	op := SpaceOp{SpaceID: "space_1", OpID: "op_1", OpType: "revoke_node", DeviceID: "dev_1", IssuedAt: 1000, ExpiresAt: 2000, TargetID: "node_1", Payload: EncodeRevokeNodePayload("node_1")}
	sig, err := SignSpaceOp(priv, op)
	if err != nil {
		t.Fatal(err)
	}
	if err := VerifySpaceOp(pub, op, sig); err != nil {
		t.Fatal(err)
	}
	op.Payload = EncodeRevokeNodePayload("node_2")
	if err := VerifySpaceOp(pub, op, sig); err == nil {
		t.Fatal("op payload mutation accepted")
	}

	initSig, err := SignInitProof(priv, "space", "dev_1", bytes.Repeat([]byte{1}, 32), bytes.Repeat([]byte{2}, 32), "nonce", 1000, 2000, "idem")
	if err != nil {
		t.Fatal(err)
	}
	if err := VerifyInitProof(pub, "space", "dev_1", bytes.Repeat([]byte{1}, 32), bytes.Repeat([]byte{2}, 32), "nonce", 1000, 2000, "idem", initSig); err != nil {
		t.Fatal(err)
	}
	if err := VerifyInitProof(pub, "space", "dev_1", bytes.Repeat([]byte{1}, 32), bytes.Repeat([]byte{2}, 32), "nonce", 1000, 2000, "idem2", initSig); err == nil {
		t.Fatal("init proof idem mutation accepted")
	}
	claimSig, err := SignClaimProof(priv, bytes.Repeat([]byte{5}, 32), "dev_1", bytes.Repeat([]byte{1}, 32), bytes.Repeat([]byte{2}, 32), "n", 1000, 2000)
	if err != nil {
		t.Fatal(err)
	}
	if err := VerifyClaimProof(pub, bytes.Repeat([]byte{5}, 32), "dev_1", bytes.Repeat([]byte{1}, 32), bytes.Repeat([]byte{2}, 32), "n", 1000, 2000, claimSig); err != nil {
		t.Fatal(err)
	}
	nodeSig, err := SignNodeRegistration(priv, "space", "node_1", bytes.Repeat([]byte{1}, 32), bytes.Repeat([]byte{2}, 32), "name", "n", 1000, 2000)
	if err != nil {
		t.Fatal(err)
	}
	if err := VerifyNodeRegistration(pub, "space", "node_1", bytes.Repeat([]byte{1}, 32), bytes.Repeat([]byte{2}, 32), "name", "n", 1000, 2000, nodeSig); err != nil {
		t.Fatal(err)
	}

	rr := ReadRequest{SchemaVersion: 1, SpaceID: "space", RequestID: "req", SignerKind: SignerKindNode, SignerID: "node_1", TargetService: TargetServiceControl, RequestKind: RequestKindDirectorySnapshot, TargetID: "", Query: []byte{1}, IssuedAt: 1000, ExpiresAt: 2000}
	if err := SignReadRequest(priv, &rr); err != nil {
		t.Fatal(err)
	}
	if err := VerifyReadRequest(pub, rr); err != nil {
		t.Fatal(err)
	}
	rr2 := rr
	rr2.RequestKind = RequestKindSnapshot
	if err := VerifyReadRequest(pub, rr2); err == nil {
		t.Fatal("read request purpose mutation accepted")
	}

	env := CommandEnvelope{SchemaVersion: 1, SpaceID: "space", CommandID: "cmd_1", Type: CommandTypeSessionStart, Target: CommandTarget{NodeID: "node_1"}, Actor: CommandActor{Kind: "device", ID: "dev_1", DeviceID: "dev_1"}, IssuedAt: 1000, ExpiresAt: 2000, SignerID: "dev_1", Payload: EncodeSessionStartPayload(SessionStartPayload{Adapter: "fake", Scenario: []byte(`{"mode":"tool"}`)})}
	if err := SignCommandEnvelope(priv, &env); err != nil {
		t.Fatal(err)
	}
	if err := VerifyCommandEnvelope(pub, env); err != nil {
		t.Fatal(err)
	}
	d1 := CommandEnvelopeDigest(env)
	env2 := env
	env2.Payload = EncodeSessionStartPayload(SessionStartPayload{Adapter: "fake", Scenario: []byte(`{"mode":"plain"}`)})
	if err := VerifyCommandEnvelope(pub, env2); err == nil {
		t.Fatal("payload mutation accepted")
	}
	env3 := env
	env3.Target.NodeID = "node_2"
	if err := VerifyCommandEnvelope(pub, env3); err == nil {
		t.Fatal("target mutation accepted")
	}
	if d1 == "" || d1 != CommandEnvelopeDigest(env) {
		t.Fatal("envelope digest unstable")
	}

	in := ApprovalInput{SpaceID: "space", NodeID: "node_1", SessionID: "s", IncarnationID: "i", Epoch: 2, ToolCallID: "tool-1", ActionKind: "shell", ActionSummary: "run", CanonicalAction: []byte("action")}
	h1, err := ComputeApprovalInputHash(in)
	if err != nil {
		t.Fatal(err)
	}
	in2 := in
	in2.Epoch = 3
	h2, _ := ComputeApprovalInputHash(in2)
	if bytes.Equal(h1, h2) {
		t.Fatal("approval hash ignored epoch")
	}
	in3 := in
	in3.CanonicalAction = []byte("action2")
	h3, _ := ComputeApprovalInputHash(in3)
	if bytes.Equal(h1, h3) {
		t.Fatal("approval hash ignored canonical action")
	}
}

func TestStateMachineMatrices(t *testing.T) {
	allowed := map[string]map[string]bool{
		IncarnationCreated:         {IncarnationRunning: true, IncarnationFailed: true},
		IncarnationRunning:         {IncarnationWaitingInput: true, IncarnationWaitingApproval: true, IncarnationPaused: true, IncarnationExited: true, IncarnationFailed: true},
		IncarnationWaitingInput:    {IncarnationRunning: true, IncarnationPaused: true, IncarnationExited: true, IncarnationFailed: true},
		IncarnationWaitingApproval: {IncarnationRunning: true, IncarnationWaitingInput: true, IncarnationPaused: true, IncarnationExited: true, IncarnationFailed: true},
		IncarnationPaused:          {IncarnationRunning: true, IncarnationExited: true, IncarnationFailed: true},
		IncarnationExited:          {},
		IncarnationFailed:          {},
	}
	for _, from := range IncarnationStates() {
		for _, to := range IncarnationStates() {
			if got := CanIncarnationTransition(from, to); got != allowed[from][to] {
				t.Fatalf("incarnation %s->%s got %v want %v", from, to, got, allowed[from][to])
			}
		}
		if IsTerminalIncarnation(from) != (len(allowed[from]) == 0) {
			t.Fatalf("terminal mismatch for %s", from)
		}
	}
	for _, from := range ApprovalStates() {
		for _, to := range ApprovalStates() {
			want := from == ApprovalPending && to != ApprovalPending
			if got := CanApprovalTransition(from, to); got != want {
				t.Fatalf("approval %s->%s got %v", from, to, got)
			}
		}
	}
	for _, from := range InviteStates() {
		for _, to := range InviteStates() {
			want := (from == InviteIssued && (to == InviteClaimed || to == InviteRevoked || to == InviteExpired)) ||
				(from == InviteClaimed && (to == InviteAccepted || to == InviteRevoked || to == InviteExpired))
			if got := CanInviteTransition(from, to); got != want {
				t.Fatalf("invite %s->%s got %v", from, to, got)
			}
		}
	}
	for _, s := range []string{CommandCompleted, CommandFailed, CommandRejected, CommandInterrupted} {
		if !IsTerminalCommandStatus(s) {
			t.Fatalf("%s should be terminal", s)
		}
	}
	for _, s := range []string{CommandAccepted, CommandRunning} {
		if IsTerminalCommandStatus(s) {
			t.Fatalf("%s should not be terminal", s)
		}
	}
}

func TestScopeAndIDs(t *testing.T) {
	scope := NormalizeScope(NodeScope{NodeIDs: []string{"b", "a", "b", " "}})
	if scope.All || len(scope.NodeIDs) != 2 || scope.NodeIDs[0] != "a" || scope.NodeIDs[1] != "b" {
		t.Fatalf("scope not normalized: %+v", scope)
	}
	if !ScopeAllows(NodeScope{All: true}, "x") || !ScopeAllows(scope, "a") || ScopeAllows(scope, "c") {
		t.Fatal("scope allow mismatch")
	}
	id := NewULID()
	if len(id) != 26 {
		t.Fatalf("ulid length %d", len(id))
	}
	for _, c := range id {
		if !bytes.ContainsRune([]byte(crockford), c) {
			t.Fatalf("invalid ulid char %q", c)
		}
	}
	if !ValidID(NewID("dev"), "dev") || ValidID("bad", "dev") {
		t.Fatal("id validation mismatch")
	}
	clock := NewFakeClock(time.UnixMilli(1234))
	if NowMillis(clock) != 1234 {
		t.Fatal("fake clock millis mismatch")
	}
	clock.Advance(time.Second)
	if NowMillis(clock) != 2234 {
		t.Fatal("fake clock advance mismatch")
	}
}
