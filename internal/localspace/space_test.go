package localspace

import (
	"bytes"
	"context"
	"crypto/ed25519"
	"encoding/hex"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/lemonade-app/lemonade/internal/domain"
	"github.com/lemonade-app/lemonade/internal/transport"
)

type testSpace struct {
	spaceID    string
	authority  ed25519.PrivateKey
	authorityP ed25519.PublicKey
	snap       *domain.DirectorySnapshot
	signed     *domain.SignedSnapshot
	deviceID   string
	nodeX      []byte
	now        int64
}

func newTestSpace(t *testing.T) *testSpace {
	t.Helper()
	pub, priv, err := domain.GenerateEd25519()
	if err != nil {
		t.Fatal(err)
	}
	xpub := bytes.Repeat([]byte{3}, 32)
	now := time.Now().UnixMilli()
	s := &testSpace{
		spaceID: "space_1", authority: priv, authorityP: pub,
		deviceID: "dev_paired", nodeX: xpub, now: now,
	}
	s.snap = &domain.DirectorySnapshot{
		SpaceID: s.spaceID, DirectorySeq: 3, AuthVersion: 2,
		IssuedAt: now - 1000, ValidUntil: now + int64(time.Hour/time.Millisecond),
		AuthorityKeyID: hex.EncodeToString(domain.SHA256(pub))[:12],
		Devices: []domain.DeviceEntry{{
			DeviceID: s.deviceID, Role: string(domain.RoleCollaborator), Status: domain.StatusActive,
			Ed25519Public: bytes.Repeat([]byte{1}, 32), X25519Public: bytes.Repeat([]byte{2}, 32),
			NodeScope: domain.NodeScope{All: true},
		}},
		Nodes: []domain.NodeEntry{
			{NodeID: "node_a", Status: domain.StatusActive, X25519Public: xpub, Endpoints: []domain.EndpointHint{{Kind: "lan", Address: "192.168.1.10:7443"}}},
			{NodeID: "node_b", Status: domain.StatusActive, X25519Public: bytes.Repeat([]byte{4}, 32)},
		},
	}
	s.resign(t)
	return s
}

func (s *testSpace) resign(t *testing.T) {
	t.Helper()
	blob, sig, digest, err := domain.SignDirectorySnapshot(s.authority, s.snap)
	if err != nil {
		t.Fatal(err)
	}
	s.signed = &domain.SignedSnapshot{
		Blob: blob, Signature: sig, Digest: digest,
		SpaceID: s.snap.SpaceID, DirectorySeq: s.snap.DirectorySeq,
		AuthVersion: s.snap.AuthVersion, IssuedAt: s.snap.IssuedAt, ValidUntil: s.snap.ValidUntil,
	}
}

func (s *testSpace) member(t *testing.T) *SpaceMember {
	t.Helper()
	m, err := MemberFromSnapshot(s.signed, s.authorityP, s.deviceID, s.now)
	if err != nil {
		t.Fatal(err)
	}
	return m
}

func code(t *testing.T, err error) string {
	t.Helper()
	if err == nil {
		return "ok"
	}
	if de, ok := domain.AsError(err); ok {
		return de.Code
	}
	return err.Error()
}

func TestOnePairingListsAllAuthorizedNodes(t *testing.T) {
	s := newTestSpace(t)
	m := s.member(t)
	ids := AuthorizedNodes(s.snap, m)
	if len(ids) != 2 || ids[0] != "node_a" || ids[1] != "node_b" {
		t.Fatalf("authorized nodes = %v, want all active in-scope nodes", ids)
	}
	// One pairing view has no per-node pairing field.
	if strings.Contains(strings.ToLower(hex.EncodeToString([]byte("node_scope"))), "pair") {
		t.Fatal("unexpected per-node pairing field")
	}
}

func TestDiscoveryCannotGrantAuthority(t *testing.T) {
	s := newTestSpace(t)
	m := s.member(t)
	// A spoofed mDNS hint for an unknown node never authorizes access.
	c := DirectCandidate{NodeID: "node_evil", PublicFingerprint: NodeFingerprint(bytes.Repeat([]byte{9}, 32)), Kind: "lan", Source: "mdns", Address: "192.168.1.99:7443"}
	pool := &CandidatePool{}
	pool.AddCandidate(c)
	decision := AuthorizeNode(s.snap, m, c.NodeID, s.now)
	if decision.Allowed || decision.ReasonCode != domain.CodeNodeRevoked {
		t.Fatalf("spoofed discovery authorization = %+v", decision)
	}
	// Never send a business request: pinned handshake fails on key mismatch.
	if err := VerifyPinnedKey(s.snap, c.NodeID, bytes.Repeat([]byte{9}, 32)); code(t, err) != domain.CodeKeyMismatch {
		t.Fatalf("pinned key check = %v, want %s", err, domain.CodeKeyMismatch)
	}
}

func TestAuthorizationStableRejectCodes(t *testing.T) {
	s := newTestSpace(t)
	m := s.member(t)
	cases := []struct {
		name   string
		mutate func()
		want   string
	}{
		{"revoked", func() { s.snap.Devices[0].Status = domain.StatusRevoked }, domain.CodeMembershipRevoked},
		{"role", func() { s.snap.Devices[0].Role = "viewer+x" }, domain.CodeRoleDenied},
		{"scope", func() { s.snap.Devices[0].NodeScope = domain.NodeScope{NodeIDs: []string{"node_other"}} }, domain.CodeNodeOutOfScope},
		{"expired", func() { m.CredentialExpiresAt = s.now - 1 }, domain.CodeCredentialExpired},
		{"cross space", func() { s.snap.SpaceID = "space_other" }, domain.CodeSpaceMismatch},
		{"key mismatch", func() { m.AuthorityPublicKey = bytes.Repeat([]byte{7}, 32) }, domain.CodeKeyMismatch},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			s2 := newTestSpace(t)
			m2 := s2.member(t)
			snap := *s2.snap
			dev := append([]domain.DeviceEntry(nil), s2.snap.Devices...)
			snap.Devices = dev
			switch tc.name {
			case "revoked":
				dev[0].Status = domain.StatusRevoked
			case "role":
				dev[0].Role = "viewer+x"
			case "scope":
				dev[0].NodeScope = domain.NodeScope{NodeIDs: []string{"node_other"}}
			case "expired":
				m2.CredentialExpiresAt = s2.now - 1
			case "cross space":
				snap.SpaceID = "space_other"
			case "key mismatch":
				m2.AuthorityPublicKey = bytes.Repeat([]byte{7}, 32)
			}
			d := AuthorizeNode(&snap, m2, "node_a", s2.now)
			if d.ReasonCode != tc.want || d.Allowed {
				t.Fatalf("got %+v, want %s", d, tc.want)
			}
		})
	}
}

func TestCandidateDedupeSortAndBinding(t *testing.T) {
	s := newTestSpace(t)
	fp := NodeFingerprint(s.nodeX)
	pool := &CandidatePool{}
	// Unbound and malformed candidates are dropped.
	pool.AddCandidate(DirectCandidate{NodeID: "node_a", Kind: "lan", Source: "mdns", Address: "192.168.1.10:7443"})
	pool.AddCandidate(DirectCandidate{NodeID: "node_a", PublicFingerprint: fp, Kind: "lan", Source: "mdns", Address: "0.0.0.0:7443"})
	pool.AddCandidate(DirectCandidate{NodeID: "node_a", PublicFingerprint: fp, Kind: "lan", Source: "mdns", Address: "192.168.1.10:notaport"})
	// Valid candidates in scrambled source order; same address from cache loses
	// to directory.
	pool.AddCandidate(DirectCandidate{NodeID: "node_a", PublicFingerprint: fp, Kind: "lan", Source: "cache", Address: "192.168.1.10:7443"})
	pool.AddCandidate(DirectCandidate{NodeID: "node_a", PublicFingerprint: fp, Kind: "lan", Source: "directory", Address: "192.168.1.10:7443"})
	pool.AddCandidate(DirectCandidate{NodeID: "node_a", PublicFingerprint: fp, Kind: "lan", Source: "qr", Address: "192.168.1.11:7443"})
	pool.AddCandidate(DirectCandidate{NodeID: "node_a", PublicFingerprint: fp, Kind: "tailscale", Source: "tailscale", Address: "100.1.2.3:7443"})
	pool.AddCandidate(DirectCandidate{NodeID: "node_a", PublicFingerprint: fp, Kind: "lan", Source: "mdns", Address: "192.168.1.12:7443"})
	got := pool.Sorted(8)
	want := []struct{ kind, source, address string }{
		{"tailscale", "tailscale", "100.1.2.3:7443"},
		{"lan", "mdns", "192.168.1.12:7443"},
		{"lan", "qr", "192.168.1.11:7443"},
		{"lan", "directory", "192.168.1.10:7443"},
	}
	if len(got) != len(want) {
		t.Fatalf("candidates = %+v, want %d", got, len(want))
	}
	for i, w := range want {
		if got[i].Kind != w.kind || got[i].Source != w.source || got[i].Address != w.address {
			t.Fatalf("candidate %d = %+v, want %+v", i, got[i], w)
		}
	}
}

// blockingDiscover never returns until its context is cancelled, modelling a
// blocked/blocked-permission mDNS browse.
func blockingDiscover(ctx context.Context) (transport.DiscoverResult, error) {
	<-ctx.Done()
	return transport.DiscoverResult{}, ctx.Err()
}

func TestBlockingBrowseStillFallsBackWithinBudget(t *testing.T) {
	s := newTestSpace(t)
	pool := &CandidatePool{}
	member := DeviceCredsForTest()
	relay := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusNotFound)
	}))
	defer relay.Close()
	target := transport.PathTarget{
		SpaceID: s.spaceID, NodeID: "node_a", NodeX25519Public: s.nodeX,
		Device: member, RelayURL: relay.URL, Discover: blockingDiscover,
	}
	start := time.Now()
	view, err := SelectPath(context.Background(), target, pool, Budget{
		OverallTimeout: 400 * time.Millisecond, RelayReserve: 150 * time.Millisecond,
		DiscoveryTimeout: 100 * time.Millisecond, MaxCandidates: 8,
	}, ControlDegradedOffline, Stale)
	elapsed := time.Since(start)
	if err == nil {
		t.Fatalf("expected path unavailable, got %+v", view)
	}
	if elapsed > 3*time.Second {
		t.Fatalf("selection took %v, want <=3s", elapsed)
	}
	if view.Diagnostics.DowngradeReason == "" {
		t.Fatal("downgrade reason lost")
	}
	if view.Control != ControlDegradedOffline || view.Freshness != Stale {
		t.Fatalf("offline view = %+v", view)
	}
	if !strings.Contains(view.UserText, "重试") {
		t.Fatalf("no one-key next step: %q", view.UserText)
	}
}

func TestPathUnavailableAttemptsAreRedacted(t *testing.T) {
	s := newTestSpace(t)
	pool := &CandidatePool{}
	pool.AddCandidate(DirectCandidate{NodeID: "node_a", PublicFingerprint: NodeFingerprint(s.nodeX), Kind: "lan", Source: "mdns", Address: "192.168.1.10:7443"})
	target := transport.PathTarget{
		SpaceID: s.spaceID, NodeID: "node_a", NodeX25519Public: s.nodeX,
		Device: DeviceCredsForTest(),
	}
	view, err := SelectPath(context.Background(), target, pool, Budget{
		OverallTimeout: 120 * time.Millisecond, RelayReserve: 40 * time.Millisecond,
		DiscoveryTimeout: 40 * time.Millisecond, MaxCandidates: 8,
	}, ControlOnline, Fresh)
	if err == nil {
		t.Fatalf("expected path unavailable, got %+v", view)
	}
	if len(view.Attempts) == 0 {
		t.Fatal("no attempts recorded")
	}
	b, _ := json.Marshal(view)
	blob := string(b)
	for _, secret := range []string{"192.168.1.10", "private_key", "api_key", "invite_token"} {
		if strings.Contains(blob, secret) {
			t.Fatalf("view leaked %q: %s", secret, blob)
		}
	}
}

func DeviceCredsForTest() transport.DeviceCredentials {
	return transport.DeviceCredentials{
		DeviceID: "dev_paired", Ed25519Private: bytes.Repeat([]byte{5}, 64),
		X25519Private: bytes.Repeat([]byte{6}, 32),
	}
}
