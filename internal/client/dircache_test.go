package client

import (
	"bytes"
	"context"
	"crypto/ed25519"
	"encoding/hex"
	"encoding/json"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/lemonade-app/lemonade/internal/domain"
)

type fakeDirControl struct {
	snap    *domain.SignedSnapshot
	err     error
	calls   int
	lastReq domain.ReadRequest
}

func (f *fakeDirControl) GetDirectorySnapshot(ctx context.Context, rr domain.ReadRequest) (*domain.SignedSnapshot, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	f.calls++
	f.lastReq = rr
	if f.err != nil {
		return nil, f.err
	}
	if f.snap == nil {
		return nil, nil
	}
	cp := *f.snap
	cp.Blob = append([]byte(nil), f.snap.Blob...)
	cp.Signature = append([]byte(nil), f.snap.Signature...)
	cp.Digest = append([]byte(nil), f.snap.Digest...)
	return &cp, nil
}

func dirTestKeys(t *testing.T) (ed25519.PublicKey, ed25519.PrivateKey) {
	t.Helper()
	pub, priv, err := domain.GenerateEd25519()
	if err != nil {
		t.Fatal(err)
	}
	return pub, priv
}

func dirTestDevice(t *testing.T) *Identity {
	t.Helper()
	edPub, edPriv, err := domain.GenerateEd25519()
	if err != nil {
		t.Fatal(err)
	}
	xPriv, xPub, err := domain.GenerateX25519()
	if err != nil {
		t.Fatal(err)
	}
	return &Identity{ID: "dev_1", EdPriv: edPriv, EdPub: edPub, XPriv: xPriv, XPub: xPub}
}

func dirTestSnapshot(t *testing.T, priv ed25519.PrivateKey, spaceID string, seq, authVersion uint64, issued, validUntil int64, endpoints []domain.EndpointHint) *domain.SignedSnapshot {
	t.Helper()
	xPub := bytes.Repeat([]byte{0x42}, 32)
	snap := domain.DirectorySnapshot{
		SpaceID: spaceID, DirectorySeq: seq, AuthVersion: authVersion,
		IssuedAt: issued, ValidUntil: validUntil, AuthorityKeyID: "authority",
		Devices: []domain.DeviceEntry{{
			DeviceID: "dev_1", Ed25519Public: bytes.Repeat([]byte{1}, 32), X25519Public: bytes.Repeat([]byte{2}, 32),
			Role: string(domain.RoleCollaborator), Status: domain.StatusActive, NodeScope: domain.NodeScope{All: true},
		}},
		Nodes: []domain.NodeEntry{{
			NodeID: "node_1", Ed25519Public: bytes.Repeat([]byte{3}, 32), X25519Public: xPub,
			Name: "node-a", Status: domain.StatusActive, Endpoints: endpoints,
		}},
	}
	blob, sig, digest, err := domain.SignDirectorySnapshot(priv, &snap)
	if err != nil {
		t.Fatal(err)
	}
	return &domain.SignedSnapshot{Blob: blob, Signature: sig, Digest: digest, DirectorySeq: seq, AuthVersion: authVersion, IssuedAt: issued, ValidUntil: validUntil, SpaceID: spaceID}
}

func TestDirectoryCacheRefreshLoadAndPermissions(t *testing.T) {
	ctx := context.Background()
	authPub, authPriv := dirTestKeys(t)
	dev := dirTestDevice(t)
	clock := domain.NewFakeClock(time.UnixMilli(1_700_000_000_000))
	now := clock.Now().UnixMilli()
	eps := []domain.EndpointHint{
		{Kind: domain.EndpointKindTailscale, Address: "100.64.0.1:8443"},
		{Kind: domain.EndpointKindLAN, Address: "192.168.1.20:8443"},
	}
	ss := dirTestSnapshot(t, authPriv, "space_1", 1, 1, now, now+int64(time.Hour/time.Millisecond), eps)
	ctrl := &fakeDirControl{snap: ss}
	path := filepath.Join(t.TempDir(), "cache", "directory.json")
	cache, err := NewDirectoryCache(DirectoryCacheConfig{
		SpaceID: "space_1", AuthorityPublicKey: authPub, Device: dev, Control: ctrl, Clock: clock, CachePath: path,
	})
	if err != nil {
		t.Fatal(err)
	}
	if !cache.Expired() || cache.Source() != "" {
		t.Fatalf("empty cache state: expired=%v source=%q", cache.Expired(), cache.Source())
	}
	if _, err := cache.Snapshot(); err == nil {
		t.Fatal("empty cache snapshot accepted")
	}
	if err := cache.Refresh(ctx); err != nil {
		t.Fatalf("Refresh: %v", err)
	}
	// The control request must be a device-signed directory snapshot read.
	if ctrl.calls != 1 || ctrl.lastReq.SignerKind != domain.SignerKindDevice || ctrl.lastReq.SignerID != "dev_1" ||
		ctrl.lastReq.TargetService != domain.TargetServiceControl || ctrl.lastReq.RequestKind != domain.RequestKindDirectorySnapshot ||
		ctrl.lastReq.TargetID != "space_1" || ctrl.lastReq.SpaceID != "space_1" {
		t.Fatalf("request: %+v", ctrl.lastReq)
	}
	if err := domain.VerifyReadRequest(dev.EdPub, ctrl.lastReq); err != nil {
		t.Fatalf("request signature: %v", err)
	}
	if cache.Source() != "directory" || cache.Expired() {
		t.Fatalf("source=%q expired=%v", cache.Source(), cache.Expired())
	}
	gotEps, source, err := cache.Endpoints("node_1")
	if err != nil || source != "directory" || len(gotEps) != 2 || gotEps[0].Kind != domain.EndpointKindLAN || gotEps[1].Kind != domain.EndpointKindTailscale {
		t.Fatalf("Endpoints: %+v %q %v", gotEps, source, err)
	}
	if _, _, err := cache.Endpoints("node_missing"); err == nil {
		t.Fatal("unknown node endpoint lookup succeeded")
	}
	xPub, err := cache.NodeX25519Public("node_1")
	if err != nil || !bytes.Equal(xPub, bytes.Repeat([]byte{0x42}, 32)) {
		t.Fatalf("NodeX25519Public: %x %v", xPub, err)
	}
	if _, err := cache.NodeX25519Public("node_missing"); err == nil {
		t.Fatal("unknown node key lookup succeeded")
	}
	wantFP := hex.EncodeToString(domain.SHA256(authPub))[:12]
	if fp := cache.SpaceShortFingerprint(); fp != wantFP {
		t.Fatalf("fingerprint=%q want %q", fp, wantFP)
	}

	// Cache file must be 0600 and contain no private key material.
	fi, err := os.Stat(path)
	if err != nil {
		t.Fatalf("stat cache: %v", err)
	}
	if fi.Mode().Perm() != 0o600 {
		t.Fatalf("cache mode=%v want 0600", fi.Mode().Perm())
	}
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	for _, needle := range [][]byte{dev.EdPriv, dev.XPriv, []byte("PRIVATE KEY")} {
		if bytes.Contains(data, needle) {
			t.Fatalf("cache file contains private material")
		}
	}

	// Reload across restart with control offline: the verified cache is usable.
	offline := &fakeDirControl{err: domain.Err(domain.CodeAuthorizationUnavailable)}
	reloaded, err := NewDirectoryCache(DirectoryCacheConfig{
		SpaceID: "space_1", AuthorityPublicKey: authPub, Device: dev, Control: offline, Clock: clock, CachePath: path,
	})
	if err != nil {
		t.Fatalf("reload: %v", err)
	}
	if reloaded.Source() != "cache" || reloaded.Expired() {
		t.Fatalf("reloaded state: source=%q expired=%v", reloaded.Source(), reloaded.Expired())
	}
	gotEps, source, err = reloaded.Endpoints("node_1")
	if err != nil || source != "cache" || len(gotEps) != 2 {
		t.Fatalf("offline Endpoints: %+v %q %v", gotEps, source, err)
	}
	if err := reloaded.Refresh(ctx); err == nil {
		t.Fatal("offline refresh succeeded")
	}
	// Failed refresh keeps the cache usable and marks it as cache-sourced.
	if reloaded.Source() != "cache" {
		t.Fatalf("source after failed refresh: %q", reloaded.Source())
	}
	if _, _, err := reloaded.Endpoints("node_1"); err != nil {
		t.Fatalf("cache unusable after failed refresh: %v", err)
	}

	// Expired cache fails closed.
	clock.Advance(2 * time.Hour)
	if !reloaded.Expired() {
		t.Fatal("expired cache not reported expired")
	}
	if _, _, err := reloaded.Endpoints("node_1"); err == nil {
		t.Fatal("expired cache served endpoints")
	} else if de, ok := domain.AsError(err); !ok || de.Code != domain.CodeAuthorizationUnavailable {
		t.Fatalf("expired endpoints error: %v", err)
	}
	if _, err := reloaded.Snapshot(); err == nil {
		t.Fatal("expired cache served snapshot")
	}
	if reloaded.SpaceShortFingerprint() != "" {
		t.Fatal("expired cache exposed fingerprint")
	}
}

func TestDirectoryCacheRollbackTamperAndUnknownKey(t *testing.T) {
	ctx := context.Background()
	authPub, authPriv := dirTestKeys(t)
	dev := dirTestDevice(t)
	clock := domain.NewFakeClock(time.UnixMilli(1_700_000_000_000))
	now := clock.Now().UnixMilli()
	eps := []domain.EndpointHint{{Kind: domain.EndpointKindLAN, Address: "192.168.1.20:8443"}}
	ss1 := dirTestSnapshot(t, authPriv, "space_1", 1, 1, now, now+int64(time.Hour/time.Millisecond), eps)
	ss2 := dirTestSnapshot(t, authPriv, "space_1", 2, 1, now, now+int64(time.Hour/time.Millisecond), eps)
	ctrl := &fakeDirControl{snap: ss1}
	path := filepath.Join(t.TempDir(), "directory.json")
	cache, err := NewDirectoryCache(DirectoryCacheConfig{
		SpaceID: "space_1", AuthorityPublicKey: authPub, Device: dev, Control: ctrl, Clock: clock, CachePath: path,
	})
	if err != nil {
		t.Fatal(err)
	}
	if err := cache.Refresh(ctx); err != nil {
		t.Fatal(err)
	}
	ctrl.snap = ss2
	if err := cache.Refresh(ctx); err != nil {
		t.Fatalf("refresh seq2: %v", err)
	}
	// Rollback to lower sequence is rejected and keeps seq2.
	ctrl.snap = ss1
	if err := cache.Refresh(ctx); err == nil {
		t.Fatal("rollback accepted")
	} else if de, ok := domain.AsError(err); !ok || de.Code != domain.CodeConflict {
		t.Fatalf("rollback error: %v", err)
	}
	snap, err := cache.Snapshot()
	if err != nil || snap.DirectorySeq != 2 {
		t.Fatalf("snapshot after rollback: %+v err=%v", snap, err)
	}
	// Same sequence with a different digest is rejected.
	ss2diff := dirTestSnapshot(t, authPriv, "space_1", 2, 1, now, now+int64(time.Hour/time.Millisecond), []domain.EndpointHint{{Kind: domain.EndpointKindLAN, Address: "192.168.1.21:8443"}})
	ctrl.snap = ss2diff
	if err := cache.Refresh(ctx); err == nil {
		t.Fatal("same-seq different digest accepted")
	} else if de, ok := domain.AsError(err); !ok || de.Code != domain.CodeConflict {
		t.Fatalf("same-seq diff error: %v", err)
	}
	// Tampered blob from control is rejected.
	tampered := *ss2
	tampered.Blob = append([]byte(nil), ss2.Blob...)
	tampered.Blob[len(tampered.Blob)-1] ^= 0xff
	ctrl.snap = &tampered
	if err := cache.Refresh(ctx); err == nil {
		t.Fatal("tampered snapshot accepted")
	} else if de, ok := domain.AsError(err); !ok || de.Code != domain.CodeInvalidSignature {
		t.Fatalf("tampered error: %v", err)
	}
	// Wrong space snapshot rejected.
	ctrl.snap = dirTestSnapshot(t, authPriv, "space_other", 3, 1, now, now+int64(time.Hour/time.Millisecond), eps)
	if err := cache.Refresh(ctx); err == nil {
		t.Fatal("wrong space accepted")
	}
	// Expired snapshot from control rejected.
	ctrl.snap = dirTestSnapshot(t, authPriv, "space_1", 3, 1, now-2*int64(time.Hour/time.Millisecond), now-int64(time.Hour/time.Millisecond), eps)
	if err := cache.Refresh(ctx); err == nil {
		t.Fatal("expired control snapshot accepted")
	}

	// Tampered cache file fails closed on load.
	raw, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	var f directoryCacheFile
	if err := json.Unmarshal(raw, &f); err != nil {
		t.Fatal(err)
	}
	f.SnapshotBytes[0] ^= 0x01
	bad, _ := json.Marshal(f)
	if err := os.WriteFile(path, bad, 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := NewDirectoryCache(DirectoryCacheConfig{
		SpaceID: "space_1", AuthorityPublicKey: authPub, Device: dev, Control: ctrl, Clock: clock, CachePath: path,
	}); err == nil {
		t.Fatal("tampered cache loaded")
	}

	// Cache signed by an unknown authority key is rejected.
	otherPub, otherPriv := dirTestKeys(t)
	_ = otherPub
	foreign := dirTestSnapshot(t, otherPriv, "space_1", 1, 1, now, now+int64(time.Hour/time.Millisecond), eps)
	foreignFile, _ := json.Marshal(directoryCacheFile{SchemaVersion: 1, SnapshotBytes: foreign.Blob, Signature: foreign.Signature})
	if err := os.WriteFile(path, foreignFile, 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := NewDirectoryCache(DirectoryCacheConfig{
		SpaceID: "space_1", AuthorityPublicKey: authPub, Device: dev, Control: ctrl, Clock: clock, CachePath: path,
	}); err == nil {
		t.Fatal("cache signed by unknown authority loaded")
	}
}

func TestDirectoryCacheValidationAndNoCachePath(t *testing.T) {
	authPub, authPriv := dirTestKeys(t)
	dev := dirTestDevice(t)
	if _, err := NewDirectoryCache(DirectoryCacheConfig{}); err == nil {
		t.Fatal("empty config accepted")
	}
	// Without CachePath, refresh works in memory only.
	clock := domain.NewFakeClock(time.UnixMilli(1_700_000_000_000))
	now := clock.Now().UnixMilli()
	ctrl := &fakeDirControl{snap: dirTestSnapshot(t, authPriv, "space_1", 1, 1, now, now+int64(time.Hour/time.Millisecond), nil)}
	cache, err := NewDirectoryCache(DirectoryCacheConfig{
		SpaceID: "space_1", AuthorityPublicKey: authPub, Device: dev, Control: ctrl, Clock: clock,
	})
	if err != nil {
		t.Fatal(err)
	}
	if err := cache.Refresh(context.Background()); err != nil {
		t.Fatal(err)
	}
	if _, err := cache.Snapshot(); err != nil {
		t.Fatalf("memory cache snapshot: %v", err)
	}
	// Control returning nil snapshot is rejected.
	ctrl.snap = nil
	if err := cache.Refresh(context.Background()); err == nil {
		t.Fatal("nil snapshot accepted")
	}
}
