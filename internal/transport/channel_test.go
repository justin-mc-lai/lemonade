package transport

import (
	"bytes"
	"context"
	"crypto/ed25519"
	"crypto/rand"
	"encoding/base64"
	"io"
	"net"
	"sync"
	"testing"
	"time"

	"github.com/lemonade-app/lemonade/internal/domain"
)

type fakeAuthorizer struct {
	mu      sync.Mutex
	err     error
	calls   int
	recheck int
}

func (f *fakeAuthorizer) setErr(err error) {
	f.mu.Lock()
	f.err = err
	f.mu.Unlock()
}

func (f *fakeAuthorizer) AuthorizeChannel(ctx context.Context, auth domain.TransportAuth, remoteStatic []byte) (int64, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.calls++
	if f.err != nil {
		return 0, f.err
	}
	return auth.ExpiresAt, nil
}

func (f *fakeAuthorizer) RecheckChannel(ctx context.Context, auth domain.TransportAuth, remoteStatic []byte, nowMillis int64) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.recheck++
	if f.err != nil {
		return f.err
	}
	if nowMillis > auth.ExpiresAt {
		return domain.Err(domain.CodeCredentialExpired)
	}
	return nil
}

func makeDevice(t *testing.T) (DeviceCredentials, []byte, []byte) {
	t.Helper()
	_, edPriv, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	xPriv := make([]byte, 32)
	if _, err := io.ReadFull(rand.Reader, xPriv); err != nil {
		t.Fatal(err)
	}
	xPub, err := domain.X25519Public(xPriv)
	if err != nil {
		t.Fatal(err)
	}
	return DeviceCredentials{DeviceID: "dev_1", Ed25519Private: edPriv, X25519Private: xPriv, CredentialTTL: 5 * time.Minute}, xPriv, xPub
}

func makeNodeKey(t *testing.T) ([]byte, []byte) {
	t.Helper()
	priv := make([]byte, 32)
	if _, err := io.ReadFull(rand.Reader, priv); err != nil {
		t.Fatal(err)
	}
	pub, err := domain.X25519Public(priv)
	if err != nil {
		t.Fatal(err)
	}
	return priv, pub
}

func pipeNoise(t *testing.T, clientPriv []byte) (*NoiseConn, *NoiseConn) {
	t.Helper()
	serverPriv, serverPub := makeNodeKey(t)
	c1, c2 := net.Pipe()
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	var client, server *NoiseConn
	var cerr, serr error
	var wg sync.WaitGroup
	wg.Add(2)
	go func() {
		defer wg.Done()
		client, cerr = ClientHandshake(ctx, c1, HandshakeConfig{StaticPrivate: clientPriv, PeerStatic: serverPub})
	}()
	go func() {
		defer wg.Done()
		server, serr = ServerHandshake(ctx, c2, HandshakeConfig{StaticPrivate: serverPriv})
	}()
	wg.Wait()
	if cerr != nil || serr != nil {
		t.Fatalf("handshake client=%v server=%v", cerr, serr)
	}
	t.Cleanup(func() { _ = client.Close(); _ = server.Close() })
	return client, server
}

func TestChannelAuthorizeAndRenew(t *testing.T) {
	dev, _, _ := makeDevice(t)
	clientConn, serverConn := pipeNoise(t, dev.X25519Private)
	authz := &fakeAuthorizer{}
	cs := NewChannelServer(serverConn, authz, ChannelServerOptions{RecheckInterval: 50 * time.Millisecond})
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	serverErr := make(chan error, 1)
	go func() {
		if err := cs.Authenticate(ctx); err != nil {
			serverErr <- err
			return
		}
		serverErr <- cs.Run(ctx)
	}()
	dev.CredentialTTL = 300 * time.Millisecond
	dev.RenewBefore = 150 * time.Millisecond
	cc, err := AuthenticateChannel(ctx, clientConn, ChannelClientOptions{SpaceID: "space_1", NodeID: "node_1", Device: dev})
	if err != nil {
		t.Fatalf("authenticate: %v", err)
	}
	defer cc.Close()
	if !clientConn.Authorized() || !serverConn.Authorized() {
		t.Fatal("connections not marked authorized")
	}
	if _, err := clientConn.Write([]byte("ping")); err != nil {
		t.Fatal(err)
	}
	buf := make([]byte, 4)
	if _, err := io.ReadFull(serverConn, buf); err != nil || string(buf) != "ping" {
		t.Fatalf("read app: %v %q", err, buf)
	}
	initialExpiry := cc.ExpiresAt()
	time.Sleep(750 * time.Millisecond)
	select {
	case err := <-serverErr:
		t.Fatalf("server loop exited early: %v", err)
	default:
	}
	if cc.ExpiresAt() <= initialExpiry {
		t.Fatalf("credential not renewed: before=%d after=%d", initialExpiry, cc.ExpiresAt())
	}
	if cs.ExpiresAt() <= initialExpiry {
		t.Fatalf("server expiry not renewed: before=%d after=%d", initialExpiry, cs.ExpiresAt())
	}
	if _, err := serverConn.Write([]byte("pong")); err != nil {
		t.Fatal(err)
	}
	if _, err := io.ReadFull(clientConn, buf); err != nil || string(buf) != "pong" {
		t.Fatalf("read reply: %v %q", err, buf)
	}
}

func TestChannelRenewalRevokedCloses(t *testing.T) {
	dev, _, _ := makeDevice(t)
	clientConn, serverConn := pipeNoise(t, dev.X25519Private)
	authz := &fakeAuthorizer{}
	cs := NewChannelServer(serverConn, authz, ChannelServerOptions{RecheckInterval: 30 * time.Millisecond})
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	go func() {
		if cs.Authenticate(ctx) == nil {
			_ = cs.Run(ctx)
		}
	}()
	dev.CredentialTTL = 400 * time.Millisecond
	dev.RenewBefore = 200 * time.Millisecond
	cc, err := AuthenticateChannel(ctx, clientConn, ChannelClientOptions{SpaceID: "space_1", NodeID: "node_1", Device: dev})
	if err != nil {
		t.Fatalf("authenticate: %v", err)
	}
	defer cc.Close()
	authz.setErr(domain.Err(domain.CodeMembershipRevoked))
	select {
	case <-clientConn.Done():
	case <-time.After(2 * time.Second):
		t.Fatal("connection not closed after revocation")
	}
}

func TestChannelInitialAuthError(t *testing.T) {
	dev, _, _ := makeDevice(t)
	clientConn, serverConn := pipeNoise(t, dev.X25519Private)
	authz := &fakeAuthorizer{err: domain.Err(domain.CodeNodeOutOfScope)}
	cs := NewChannelServer(serverConn, authz, ChannelServerOptions{})
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	go func() { _ = cs.Authenticate(ctx) }()
	_, err := AuthenticateChannel(ctx, clientConn, ChannelClientOptions{SpaceID: "space_1", NodeID: "node_1", Device: dev})
	if err == nil {
		t.Fatal("expected auth failure")
	}
	de, ok := domain.AsError(err)
	if !ok || de.Code != domain.CodeNodeOutOfScope {
		t.Fatalf("error code: %v", err)
	}
}

func TestChannelReplayDifferentBindingRejected(t *testing.T) {
	dev, _, _ := makeDevice(t)
	clientConn, serverConn := pipeNoise(t, dev.X25519Private)
	authz := &fakeAuthorizer{}
	cs := NewChannelServer(serverConn, authz, ChannelServerOptions{})
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	serverErr := make(chan error, 1)
	go func() { serverErr <- cs.Authenticate(ctx) }()
	xpub, err := domain.X25519Public(dev.X25519Private)
	if err != nil {
		t.Fatal(err)
	}
	nonce := make([]byte, 16)
	_, _ = rand.Read(nonce)
	now := time.Now().UnixMilli()
	auth := domain.TransportAuth{
		SchemaVersion: 1, SpaceID: "space_1", NodeID: "node_1", DeviceID: dev.DeviceID,
		DeviceX25519Public: xpub, NodeX25519Public: serverConn.PeerStatic(), ChannelBinding: bytes.Repeat([]byte{1}, 32),
		Nonce: base64.RawURLEncoding.EncodeToString(nonce), IssuedAt: now, ExpiresAt: now + 60_000,
	}
	if err := domain.SignTransportAuth(ed25519.PrivateKey(dev.Ed25519Private), &auth); err != nil {
		t.Fatal(err)
	}
	payload, err := domain.EncodeTransportAuth(auth)
	if err != nil {
		t.Fatal(err)
	}
	if err := clientConn.SendControl(FrameTypeAuth, payload); err != nil {
		t.Fatal(err)
	}
	if err := <-serverErr; err == nil {
		t.Fatal("expected binding mismatch rejection")
	}
	select {
	case <-clientConn.Done():
	case <-time.After(time.Second):
		t.Fatal("client not closed after auth rejection")
	}
}
