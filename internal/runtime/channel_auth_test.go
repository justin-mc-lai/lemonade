package runtime_test

import (
	"bytes"
	"context"
	"crypto/ed25519"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/lemonade-app/lemonade/internal/domain"
	"github.com/lemonade-app/lemonade/internal/runtime"
)

const channelTestNonce = "AAECAwQFBgcICQoLDA0ODw"

var channelTestDeviceX = bytes.Repeat([]byte{7}, 32)

func signChannelAuth(t *testing.T, h *harness, dev *testDevice, now int64, mutate func(*domain.TransportAuth)) domain.TransportAuth {
	t.Helper()
	a := domain.TransportAuth{
		SchemaVersion: 1, SpaceID: h.spaceID, NodeID: h.nodeID, DeviceID: dev.id,
		DeviceX25519Public: append([]byte(nil), channelTestDeviceX...),
		NodeX25519Public:   h.node.NodeX25519Public(),
		ChannelBinding:     bytes.Repeat([]byte{9}, 32),
		Nonce:              channelTestNonce,
		IssuedAt:           now,
		ExpiresAt:          now + int64(5*time.Minute/time.Millisecond),
	}
	if mutate != nil {
		mutate(&a)
	}
	if err := domain.SignTransportAuth(dev.priv, &a); err != nil {
		t.Fatalf("SignTransportAuth: %v", err)
	}
	return a
}

func TestAuthorizeChannelMatrix(t *testing.T) {
	h := newHarness(t)
	ctx := context.Background()
	now := domain.NowMillis(h.clock)

	// Active owner, collaborator in scope and viewer succeed.
	for _, dev := range []*testDevice{h.owner, h.collab, h.viewer} {
		a := signChannelAuth(t, h, dev, now, nil)
		exp, err := h.node.AuthorizeChannel(ctx, a, channelTestDeviceX)
		if err != nil {
			t.Fatalf("%s authorize: %v", dev.id, err)
		}
		if exp != a.ExpiresAt {
			t.Fatalf("%s expiry=%d want %d", dev.id, exp, a.ExpiresAt)
		}
	}

	cases := []struct {
		name    string
		dev     *testDevice
		mutate  func(*domain.TransportAuth)
		remote  []byte
		wantErr string
	}{
		{"unknown device", &testDevice{id: "dev_unknown", priv: h.owner.priv}, nil, channelTestDeviceX, domain.CodeMembershipNotActive},
		{"out of scope", h.outOfScope, nil, channelTestDeviceX, domain.CodeNodeOutOfScope},
		{"revoked", h.revoked, nil, channelTestDeviceX, domain.CodeMembershipRevoked},
		{"pending", h.pending, nil, channelTestDeviceX, domain.CodeMembershipNotActive},
		{"device x mismatch", h.collab, func(a *domain.TransportAuth) { a.DeviceX25519Public = bytes.Repeat([]byte{8}, 32) }, channelTestDeviceX, domain.CodeInvalidSignature},
		{"remote static mismatch", h.collab, nil, bytes.Repeat([]byte{8}, 32), domain.CodeInvalidSignature},
		{"node key mismatch", h.collab, func(a *domain.TransportAuth) { a.NodeX25519Public = bytes.Repeat([]byte{5}, 32) }, channelTestDeviceX, domain.CodeInvalidSignature},
		{"space mismatch", h.collab, func(a *domain.TransportAuth) { a.SpaceID = "space_other" }, channelTestDeviceX, domain.CodeInvalidSignature},
		{"node id mismatch", h.collab, func(a *domain.TransportAuth) { a.NodeID = "node_other" }, channelTestDeviceX, domain.CodeInvalidSignature},
		{"future issued", h.collab, func(a *domain.TransportAuth) {
			a.IssuedAt = now + int64(10*time.Minute/time.Millisecond)
			a.ExpiresAt = a.IssuedAt + 1000
		}, channelTestDeviceX, domain.CodeInvalidPayload},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			a := signChannelAuth(t, h, tc.dev, now, tc.mutate)
			_, err := h.node.AuthorizeChannel(ctx, a, tc.remote)
			if err == nil {
				t.Fatalf("expected %s", tc.wantErr)
			}
			de, ok := domain.AsError(err)
			if !ok || de.Code != tc.wantErr {
				t.Fatalf("got %v want %s", err, tc.wantErr)
			}
		})
	}

	// Structurally invalid auth frame is rejected before signature checks.
	badNonce := signChannelAuth(t, h, h.collab, now, nil)
	badNonce.Nonce = "short"
	if _, err := h.node.AuthorizeChannel(ctx, badNonce, channelTestDeviceX); err == nil {
		t.Fatal("bad nonce accepted")
	} else if de, ok := domain.AsError(err); !ok || de.Code != domain.CodeInvalidPayload {
		t.Fatalf("bad nonce error: %v", err)
	}

	// Tampered signature is rejected.
	a := signChannelAuth(t, h, h.collab, now, nil)
	a.Signature = append([]byte(nil), a.Signature...)
	a.Signature[0] ^= 0x01
	if _, err := h.node.AuthorizeChannel(ctx, a, channelTestDeviceX); err == nil {
		t.Fatal("tampered signature accepted")
	} else if de, ok := domain.AsError(err); !ok || de.Code != domain.CodeInvalidSignature {
		t.Fatalf("tampered signature error: %v", err)
	}

	// Expired credential is rejected before directory checks.
	expired := signChannelAuth(t, h, h.collab, now-int64(2*time.Minute/time.Millisecond), func(x *domain.TransportAuth) {
		x.ExpiresAt = now - 1000
	})
	if _, err := h.node.AuthorizeChannel(ctx, expired, channelTestDeviceX); err == nil {
		t.Fatal("expired credential accepted")
	} else if de, ok := domain.AsError(err); !ok || de.Code != domain.CodeCredentialExpired {
		t.Fatalf("expired credential error: %v", err)
	}
}

func TestAuthorizeChannelInvalidRole(t *testing.T) {
	h := newHarness(t)
	ctx := context.Background()
	now := domain.NowMillis(h.clock)
	h.publishVersion(2, 2, func(snap *domain.DirectorySnapshot) {
		for i := range snap.Devices {
			if snap.Devices[i].DeviceID == h.collab.id {
				snap.Devices[i].Role = "superuser"
			}
		}
	})
	a := signChannelAuth(t, h, h.collab, now, nil)
	_, err := h.node.AuthorizeChannel(ctx, a, channelTestDeviceX)
	if err == nil {
		t.Fatal("invalid role accepted")
	}
	if de, ok := domain.AsError(err); !ok || de.Code != domain.CodeRoleDenied {
		t.Fatalf("invalid role error: %v", err)
	}
}

func TestAuthorizeChannelOfflineAndExpiry(t *testing.T) {
	h := newHarness(t)
	ctx := context.Background()
	h.sync()
	now := domain.NowMillis(h.clock)

	// Control plane offline with a still-valid snapshot: channels keep working.
	h.client.setError(domain.Err(domain.CodeAuthorizationUnavailable))
	a := signChannelAuth(t, h, h.collab, now, nil)
	if _, err := h.node.AuthorizeChannel(ctx, a, channelTestDeviceX); err != nil {
		t.Fatalf("offline authorize with valid snapshot: %v", err)
	}
	// Recheck also works offline within validity.
	if err := h.node.RecheckChannel(ctx, a, channelTestDeviceX, now); err != nil {
		t.Fatalf("offline recheck: %v", err)
	}

	// Past the snapshot validity: fail closed with authorization_unavailable.
	h.clock.Advance(13 * time.Hour) // past OfflineGrace (12h)
	later := domain.NowMillis(h.clock)
	a2 := signChannelAuth(t, h, h.collab, later, nil)
	if _, err := h.node.AuthorizeChannel(ctx, a2, channelTestDeviceX); err == nil {
		t.Fatal("expired offline snapshot accepted")
	} else if de, ok := domain.AsError(err); !ok || de.Code != domain.CodeAuthorizationUnavailable {
		t.Fatalf("expired snapshot error: %v", err)
	}

	// Past credential expiry: fail closed with credential_expired.
	a3 := signChannelAuth(t, h, h.collab, later, nil)
	if err := h.node.RecheckChannel(ctx, a3, channelTestDeviceX, a3.ExpiresAt+1); err == nil {
		t.Fatal("expired credential recheck accepted")
	} else if de, ok := domain.AsError(err); !ok || de.Code != domain.CodeCredentialExpired {
		t.Fatalf("expired recheck error: %v", err)
	}
}

func TestRecheckChannelDetectsRevocation(t *testing.T) {
	h := newHarness(t)
	ctx := context.Background()
	now := domain.NowMillis(h.clock)
	a := signChannelAuth(t, h, h.collab, now, nil)
	if _, err := h.node.AuthorizeChannel(ctx, a, channelTestDeviceX); err != nil {
		t.Fatalf("authorize: %v", err)
	}
	if err := h.node.RecheckChannel(ctx, a, channelTestDeviceX, now); err != nil {
		t.Fatalf("recheck: %v", err)
	}
	// New signed snapshot marks the device revoked; recheck syncs and rejects.
	h.clock.Advance(500 * time.Millisecond)
	h.publishVersion(2, 2, func(snap *domain.DirectorySnapshot) {
		for i := range snap.Devices {
			if snap.Devices[i].DeviceID == h.collab.id {
				snap.Devices[i].Status = domain.StatusRevoked
			}
		}
	})
	now2 := domain.NowMillis(h.clock)
	if err := h.node.RecheckChannel(ctx, a, channelTestDeviceX, now2); err == nil {
		t.Fatal("revoked device recheck accepted")
	} else if de, ok := domain.AsError(err); !ok || de.Code != domain.CodeMembershipRevoked {
		t.Fatalf("revoked recheck error: %v", err)
	}
}

type blockingDirClient struct {
	inner        runtime.DirectoryClient
	block        atomic.Bool
	mu           sync.Mutex
	lastDeadline time.Duration
	sawDeadline  bool
}

func (b *blockingDirClient) GetDirectorySnapshot(ctx context.Context, rr domain.ReadRequest) (*domain.SignedSnapshot, error) {
	if b.block.Load() {
		if dl, ok := ctx.Deadline(); ok {
			b.mu.Lock()
			b.lastDeadline = time.Until(dl)
			b.sawDeadline = true
			b.mu.Unlock()
		}
		<-ctx.Done()
		return nil, ctx.Err()
	}
	return b.inner.GetDirectorySnapshot(ctx, rr)
}

func TestChannelDirectorySyncBudget(t *testing.T) {
	var blocker *blockingDirClient
	h := newHarnessWith(t, func(h *harness, cfg *runtime.Config) {
		blocker = &blockingDirClient{inner: h.client}
		cfg.DirectoryClient = blocker
		cfg.ChannelSyncBudget = 80 * time.Millisecond
	})
	ctx := context.Background()
	now := domain.NowMillis(h.clock)
	a := signChannelAuth(t, h, h.collab, now, nil)

	blocker.block.Store(true)
	start := time.Now()
	if _, err := h.node.AuthorizeChannel(ctx, a, channelTestDeviceX); err != nil {
		t.Fatalf("authorize with blocked directory sync: %v", err)
	}
	elapsed := time.Since(start)
	if elapsed > 500*time.Millisecond {
		t.Fatalf("directory sync not bounded: %v", elapsed)
	}
	blocker.mu.Lock()
	saw, dl := blocker.sawDeadline, blocker.lastDeadline
	blocker.mu.Unlock()
	if !saw || dl > 120*time.Millisecond {
		t.Fatalf("sync context deadline: saw=%v deadline=%v", saw, dl)
	}

	// Recheck also bounds its sync.
	start = time.Now()
	if err := h.node.RecheckChannel(ctx, a, channelTestDeviceX, now); err != nil {
		t.Fatalf("recheck with blocked directory sync: %v", err)
	}
	if elapsed := time.Since(start); elapsed > 500*time.Millisecond {
		t.Fatalf("recheck sync not bounded: %v", elapsed)
	}

	// A short-lived credential further shrinks the sync budget.
	blocker.block.Store(true)
	shortAuth := signChannelAuth(t, h, h.collab, now, func(x *domain.TransportAuth) {
		x.ExpiresAt = now + 30
	})
	start = time.Now()
	if _, err := h.node.AuthorizeChannel(ctx, shortAuth, channelTestDeviceX); err != nil {
		t.Fatalf("short auth authorize: %v", err)
	}
	if elapsed := time.Since(start); elapsed > 300*time.Millisecond {
		t.Fatalf("short credential sync not bounded: %v", elapsed)
	}
}

func TestNodeX25519KeyAccessorsReturnCopies(t *testing.T) {
	h := newHarness(t)
	pub := h.node.NodeX25519Public()
	priv := h.node.NodeX25519Private()
	if len(pub) != 32 || len(priv) != 32 {
		t.Fatalf("key lengths: %d %d", len(pub), len(priv))
	}
	derived, err := domain.X25519Public(priv)
	if err != nil || !bytes.Equal(derived, pub) {
		t.Fatalf("public/private mismatch: %v", err)
	}
	pub[0] ^= 0xff
	priv[0] ^= 0xff
	if bytes.Equal(h.node.NodeX25519Public(), pub) || bytes.Equal(h.node.NodeX25519Private(), priv) {
		t.Fatal("accessors exposed internal key slices")
	}
	_ = ed25519.PublicKeySize
}
