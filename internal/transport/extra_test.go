package transport

import (
	"bytes"
	"context"
	"crypto/tls"
	"crypto/x509"
	"encoding/binary"
	"io"
	"log/slog"
	"net"
	"net/http"
	"runtime"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/coder/websocket"
	"github.com/flynn/noise"

	"github.com/lemonade-app/lemonade/internal/domain"
)

type testLogBuffer struct {
	mu sync.Mutex
	b  bytes.Buffer
}

func (b *testLogBuffer) Write(p []byte) (int, error) {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.b.Write(p)
}

func (b *testLogBuffer) String() string {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.b.String()
}

type recordConn struct {
	net.Conn
	mu  sync.Mutex
	buf bytes.Buffer
}

func (r *recordConn) Write(p []byte) (int, error) {
	r.mu.Lock()
	r.buf.Write(p)
	r.mu.Unlock()
	return r.Conn.Write(p)
}

func (r *recordConn) reset() {
	r.mu.Lock()
	r.buf.Reset()
	r.mu.Unlock()
}

func (r *recordConn) bytes() []byte {
	r.mu.Lock()
	defer r.mu.Unlock()
	return append([]byte(nil), r.buf.Bytes()...)
}

func TestNoiseFrameBoundariesAndWriteSplitting(t *testing.T) {
	// Write 65536 -> one frame; 65537 -> split into 65536 + 1 payload frames.
	cPriv, sPriv := newStaticKey(t), newStaticKey(t)
	sPub := mustXPub(t, sPriv)
	rawC, rawS := net.Pipe()
	rec := &recordConn{Conn: rawC}
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	var client, server *NoiseConn
	var cerr, serr error
	var wg sync.WaitGroup
	wg.Add(2)
	go func() {
		defer wg.Done()
		client, cerr = ClientHandshake(ctx, rec, HandshakeConfig{StaticPrivate: cPriv, PeerStatic: sPub})
	}()
	go func() {
		defer wg.Done()
		server, serr = ServerHandshake(ctx, rawS, HandshakeConfig{StaticPrivate: sPriv})
	}()
	wg.Wait()
	if cerr != nil || serr != nil {
		t.Fatalf("handshake: %v %v", cerr, serr)
	}
	defer client.Close()
	defer server.Close()
	client.SetAuthorized(true)
	server.SetAuthorized(true)
	rec.reset()

	payload := bytes.Repeat([]byte{0xab}, 65536)
	writeDone := make(chan error, 1)
	go func() {
		_, err := client.Write(payload)
		writeDone <- err
	}()
	got := make([]byte, 65536)
	if _, err := io.ReadFull(server, got); err != nil {
		t.Fatalf("read 65536: %v", err)
	}
	if err := <-writeDone; err != nil {
		t.Fatalf("write 65536: %v", err)
	}
	if !bytes.Equal(got, payload) {
		t.Fatal("65536 payload mismatch")
	}
	frames := rec.bytes()
	if len(frames) != 4+65553 || binary.BigEndian.Uint32(frames[:4]) != 65553 {
		t.Fatalf("65536 write frame: len=%d header=%d", len(frames), binary.BigEndian.Uint32(frames[:4]))
	}

	rec.reset()
	payload2 := bytes.Repeat([]byte{0xcd}, 65537)
	go func() {
		_, err := client.Write(payload2)
		writeDone <- err
	}()
	got2 := make([]byte, 65537)
	if _, err := io.ReadFull(server, got2); err != nil {
		t.Fatalf("read 65537: %v", err)
	}
	if err := <-writeDone; err != nil {
		t.Fatalf("write 65537: %v", err)
	}
	if !bytes.Equal(got2, payload2) {
		t.Fatal("65537 payload mismatch")
	}
	frames = rec.bytes()
	firstLen := int(binary.BigEndian.Uint32(frames[:4]))
	if firstLen != 65553 || len(frames) != 4+65553+4+18 {
		t.Fatalf("65537 split frames: first=%d total=%d", firstLen, len(frames))
	}
	secondOff := 4 + 65553
	if secondLen := int(binary.BigEndian.Uint32(frames[secondOff : secondOff+4])); secondLen != 18 {
		t.Fatalf("second frame length=%d want 18", secondLen)
	}
}

func TestNoiseFrameBoundaryL65553ValidAnd65554Rejected(t *testing.T) {
	// Valid L=65553 (65537-byte plaintext: 1 type byte + 65536 app payload).
	client, server, rawC := noisePairWithRaw(t)
	defer client.Close()
	defer server.Close()
	server.SetAuthorized(true)
	plain := make([]byte, MaxPlaintextFrame)
	plain[0] = FrameTypeApp
	for i := 1; i < len(plain); i++ {
		plain[i] = byte(i)
	}
	ct, err := client.send.Encrypt(nil, nil, plain)
	if err != nil {
		t.Fatal(err)
	}
	if len(ct) != 65553 {
		t.Fatalf("ciphertext len=%d", len(ct))
	}
	var hdr [4]byte
	binary.BigEndian.PutUint32(hdr[:], uint32(len(ct)))
	if err := writeFull(rawC, append(hdr[:], ct...)); err != nil {
		t.Fatal(err)
	}
	got := make([]byte, 65536)
	if _, err := io.ReadFull(server, got); err != nil {
		t.Fatalf("read L=65553: %v", err)
	}
	for i := range got {
		if got[i] != byte(i+1) {
			t.Fatalf("payload mismatch at %d", i)
		}
	}

	// Invalid L=65554 closes the connection.
	client2, server2, rawC2 := noisePairWithRaw(t)
	defer client2.Close()
	defer server2.Close()
	binary.BigEndian.PutUint32(hdr[:], 65554)
	if _, err := rawC2.Write(hdr[:]); err != nil {
		t.Fatal(err)
	}
	select {
	case <-server2.Done():
	case <-time.After(time.Second):
		t.Fatal("server did not close on L=65554")
	}
}

func noisePairWithRaw(t *testing.T) (*NoiseConn, *NoiseConn, net.Conn) {
	t.Helper()
	cPriv, sPriv := newStaticKey(t), newStaticKey(t)
	sPub := mustXPub(t, sPriv)
	rawC, rawS := net.Pipe()
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	var client, server *NoiseConn
	var cerr, serr error
	var wg sync.WaitGroup
	wg.Add(2)
	go func() {
		defer wg.Done()
		client, cerr = ClientHandshake(ctx, rawC, HandshakeConfig{StaticPrivate: cPriv, PeerStatic: sPub})
	}()
	go func() {
		defer wg.Done()
		server, serr = ServerHandshake(ctx, rawS, HandshakeConfig{StaticPrivate: sPriv})
	}()
	wg.Wait()
	if cerr != nil || serr != nil {
		t.Fatalf("handshake: %v %v", cerr, serr)
	}
	return client, server, rawC
}

func TestNoiseReferenceStateMachineInterop(t *testing.T) {
	cPriv, sPriv := newStaticKey(t), newStaticKey(t)
	sPub := mustXPub(t, sPriv)
	cPub := mustXPub(t, cPriv)
	rawC, rawS := net.Pipe()
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()

	type refResult struct {
		recv, send *noise.CipherState
		err        error
	}
	refCh := make(chan refResult, 1)
	go func() {
		hs, err := noise.NewHandshakeState(noise.Config{
			CipherSuite: cipherSuite(), Pattern: noise.HandshakeXX, Initiator: false,
			StaticKeypair: noise.DHKey{Private: sPriv, Public: sPub},
		})
		if err != nil {
			refCh <- refResult{err: err}
			return
		}
		msg0, err := readHandshakeMessage(rawS)
		if err != nil {
			refCh <- refResult{err: err}
			return
		}
		if _, _, _, err := hs.ReadMessage(nil, msg0); err != nil {
			refCh <- refResult{err: err}
			return
		}
		msg1, _, _, err := hs.WriteMessage(nil, nil)
		if err != nil {
			refCh <- refResult{err: err}
			return
		}
		if err := writeHandshakeMessage(rawS, msg1); err != nil {
			refCh <- refResult{err: err}
			return
		}
		msg2, err := readHandshakeMessage(rawS)
		if err != nil {
			refCh <- refResult{err: err}
			return
		}
		_, cs1, cs2, err := hs.ReadMessage(nil, msg2)
		if err != nil {
			refCh <- refResult{err: err}
			return
		}
		refCh <- refResult{recv: cs1, send: cs2}
	}()

	client, err := ClientHandshake(ctx, rawC, HandshakeConfig{StaticPrivate: cPriv, PeerStatic: sPub})
	if err != nil {
		t.Fatalf("client handshake against reference: %v", err)
	}
	defer client.Close()
	ref := <-refCh
	if ref.err != nil {
		t.Fatalf("reference responder: %v", ref.err)
	}
	if !bytes.Equal(client.PeerStatic(), sPub) {
		t.Fatal("peer static mismatch")
	}
	client.SetAuthorized(true)

	// Client -> reference responder: NoiseConn frame interoperates with raw cipher state.
	writeCh := make(chan error, 1)
	go func() {
		_, err := client.Write([]byte("interop"))
		writeCh <- err
	}()
	var hdr [4]byte
	if _, err := io.ReadFull(rawS, hdr[:]); err != nil {
		t.Fatal(err)
	}
	ct := make([]byte, binary.BigEndian.Uint32(hdr[:]))
	if _, err := io.ReadFull(rawS, ct); err != nil {
		t.Fatal(err)
	}
	if err := <-writeCh; err != nil {
		t.Fatalf("client write: %v", err)
	}
	plain, err := ref.recv.Decrypt(nil, nil, ct)
	if err != nil || plain[0] != FrameTypeApp || string(plain[1:]) != "interop" {
		t.Fatalf("reference decrypt: %v %q", err, plain)
	}

	// Reference responder -> NoiseConn: client decrypts and delivers app data.
	outPlain := append([]byte{FrameTypeApp}, []byte("from-ref")...)
	outCT, err := ref.send.Encrypt(nil, nil, outPlain)
	if err != nil {
		t.Fatal(err)
	}
	binary.BigEndian.PutUint32(hdr[:], uint32(len(outCT)))
	if err := writeFull(rawS, append(hdr[:], outCT...)); err != nil {
		t.Fatal(err)
	}
	got := make([]byte, len("from-ref"))
	if _, err := io.ReadFull(client, got); err != nil || string(got) != "from-ref" {
		t.Fatalf("client read: %v %q", err, got)
	}
	_ = cPub
}

func TestNoiseReplayOldHandshakeRejectedAndBindingsUnique(t *testing.T) {
	cPriv, sPriv := newStaticKey(t), newStaticKey(t)
	cPub, sPub := mustXPub(t, cPriv), mustXPub(t, sPriv)
	cs := cipherSuite()
	oldInit, err := noise.NewHandshakeState(noise.Config{CipherSuite: cs, Pattern: noise.HandshakeXX, Initiator: true,
		StaticKeypair: noise.DHKey{Private: cPriv, Public: cPub}})
	if err != nil {
		t.Fatal(err)
	}
	oldResp, err := noise.NewHandshakeState(noise.Config{CipherSuite: cs, Pattern: noise.HandshakeXX, Initiator: false,
		StaticKeypair: noise.DHKey{Private: sPriv, Public: sPub}})
	if err != nil {
		t.Fatal(err)
	}
	oldMsg0, _, _, err := oldInit.WriteMessage(nil, nil)
	if err != nil {
		t.Fatal(err)
	}
	if _, _, _, err := oldResp.ReadMessage(nil, oldMsg0); err != nil {
		t.Fatal(err)
	}
	oldMsg1, _, _, err := oldResp.WriteMessage(nil, nil)
	if err != nil {
		t.Fatal(err)
	}
	if _, _, _, err := oldInit.ReadMessage(nil, oldMsg1); err != nil {
		t.Fatal(err)
	}
	oldMsg2, _, _, err := oldInit.WriteMessage(nil, nil)
	if err != nil {
		t.Fatal(err)
	}

	// Replaying old msg0 + old msg2 against a fresh server handshake fails.
	rawC, rawS := net.Pipe()
	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
	defer cancel()
	errCh := make(chan error, 1)
	go func() {
		_, err := ServerHandshake(ctx, rawS, HandshakeConfig{StaticPrivate: sPriv})
		errCh <- err
	}()
	if err := writeHandshakeMessage(rawC, oldMsg0); err != nil {
		t.Fatal(err)
	}
	if _, err := readHandshakeMessage(rawC); err != nil {
		t.Fatalf("read fresh msg1: %v", err)
	}
	_ = writeHandshakeMessage(rawC, oldMsg2)
	select {
	case err := <-errCh:
		if err == nil {
			t.Fatal("replayed old handshake accepted")
		}
	case <-time.After(2 * time.Second):
		t.Fatal("server handshake did not finish")
	}
	_ = rawC.Close()

	// Two fresh handshakes with the same static keys produce different bindings.
	c1, s1 := pipeNoise(t, cPriv)
	c2, s2 := pipeNoise(t, cPriv)
	if bytes.Equal(c1.Binding(), c2.Binding()) || bytes.Equal(s1.Binding(), s2.Binding()) {
		t.Fatal("handshake binding reused across sessions")
	}
}

func TestRelayObserverAndLogsNoPlaintext(t *testing.T) {
	var obsMu sync.Mutex
	var observed [][]byte
	logBuf := &testLogBuffer{}
	_, _, tlsCfg, relayURL := startTestRelay(t, func(c *RelayConfig) {
		c.Logger = slog.New(slog.NewTextHandler(logBuf, &slog.HandlerOptions{Level: slog.LevelDebug}))
		c.Observer = func(direction string, raw []byte) {
			obsMu.Lock()
			observed = append(observed, raw)
			obsMu.Unlock()
		}
	})
	dev, _, _ := makeDevice(t)
	serverPriv, serverPub := makeNodeKey(t)
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	_, stop := startEchoTunnelNode(t, ctx, relayURL, tlsCfg, serverPriv, &fakeAuthorizer{})
	defer stop()
	conn, err := DialRelay(ctx, RelayDialConfig{
		RelayURL: relayURL, NodeID: "node_1", SpaceID: "space_1",
		NodeX25519Public: serverPub, Device: dev, TLSConfig: tlsCfg,
	})
	if err != nil {
		t.Fatalf("dial relay: %v", err)
	}
	defer conn.Close()
	bodySentinel := "SENTINEL_BODY_7f3c9a1e"
	secretSentinel := "SENTINEL_SECRET_4b2d8e0f"
	for _, body := range []string{bodySentinel, secretSentinel} {
		req, _ := http.NewRequestWithContext(ctx, http.MethodPost, "http://node/echo", strings.NewReader(body))
		req.Header.Set("X-Secret", secretSentinel)
		resp, err := conn.HTTPClient().Do(req)
		if err != nil {
			t.Fatalf("request: %v", err)
		}
		rb, _ := io.ReadAll(resp.Body)
		resp.Body.Close()
		if string(rb) != "ok:"+body {
			t.Fatalf("response: %q", rb)
		}
	}
	waitForCondition(t, 2*time.Second, func() bool {
		return strings.Contains(logBuf.String(), "stream_id=")
	}, "relay stream logs")

	obsMu.Lock()
	allObserved := bytes.Join(observed, nil)
	n := len(observed)
	obsMu.Unlock()
	if n == 0 {
		t.Fatal("observer recorded no frames")
	}
	logs := logBuf.String()
	needles := [][]byte{
		[]byte(bodySentinel), []byte(secretSentinel), []byte("test-token"),
		serverPriv, dev.Ed25519Private, dev.X25519Private,
		[]byte("PRI * HTTP/2.0"), []byte("POST /echo"), []byte("X-Secret"),
		[]byte("Authorization"), []byte("Bearer"),
	}
	for _, needle := range needles {
		if len(needle) == 0 {
			continue
		}
		if bytes.Contains(allObserved, needle) {
			t.Fatalf("relay observer leaked %q", needle)
		}
		if strings.Contains(logs, string(needle)) {
			t.Fatalf("relay logs leaked %q\n%s", needle, logs)
		}
	}
	if !strings.Contains(logs, "node_id=node_1") {
		t.Fatalf("relay logs missing node_id: %s", logs)
	}
	if strings.Contains(strings.ToLower(logs), "authorization") || strings.Contains(strings.ToLower(logs), "bearer") {
		t.Fatalf("relay logs leaked auth header: %s", logs)
	}
}

func TestFrameQueueBoundsAndClose(t *testing.T) {
	q := newFrameQueue(2, 10)
	if !q.push([]byte("123456")) {
		t.Fatal("first push rejected")
	}
	if q.push([]byte("12345")) {
		t.Fatal("byte limit not enforced")
	}
	if !q.push([]byte("1234")) {
		t.Fatal("second push rejected")
	}
	if q.push([]byte("x")) {
		t.Fatal("frame count limit not enforced")
	}
	ctx, cancel := context.WithTimeout(context.Background(), time.Second)
	defer cancel()
	frame, ok := q.pop(ctx)
	if !ok || string(frame) != "123456" {
		t.Fatalf("pop: %q %v", frame, ok)
	}
	if !q.push([]byte("12345")) {
		t.Fatal("push after pop rejected")
	}
	q.close()
	if q.push([]byte("z")) {
		t.Fatal("push after close accepted")
	}
	// Buffered frames drain before the closed channel reports exhaustion.
	for i := 0; i < 2; i++ {
		if _, ok := q.pop(ctx); !ok {
			t.Fatalf("drain buffered frame %d failed", i)
		}
	}
	if _, ok := q.pop(ctx); ok {
		t.Fatal("pop after close returned frame")
	}
}

func TestRelaySlowConsumerClosesOnlyItsStream(t *testing.T) {
	_, _, tlsCfg, relayURL := startTestRelay(t, func(c *RelayConfig) {
		c.MaxStreamQueueFrames = 16
		c.MaxStreamQueueBytes = 64
		c.WriteTimeout = 2 * time.Second
	})
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	tunnel, err := StartTunnelNode(ctx, TunnelNodeConfig{RelayURL: relayURL, NodeID: "node_1", Token: "test-token", TLSConfig: tlsCfg})
	if err != nil {
		t.Fatal(err)
	}
	defer tunnel.Close()
	go func() {
		for {
			conn, err := tunnel.Accept(ctx)
			if err != nil {
				return
			}
			go func(c net.Conn) {
				defer c.Close()
				_, _ = io.Copy(c, c)
			}(conn)
		}
	}()
	waitForCondition(t, 3*time.Second, tunnel.Connected, "tunnel connected")

	slow, err := DialRelayStream(ctx, relayURL, "node_1", tlsCfg, 3*time.Second)
	if err != nil {
		t.Fatalf("dial slow stream: %v", err)
	}
	defer slow.Close()
	fast, err := DialRelayStream(ctx, relayURL, "node_1", tlsCfg, 3*time.Second)
	if err != nil {
		t.Fatalf("dial fast stream: %v", err)
	}
	defer fast.Close()
	// Warm the fast stream before the slow stream overflows.
	if _, err := fast.Write([]byte("hi")); err != nil {
		t.Fatal(err)
	}
	buf := make([]byte, 2)
	if _, err := io.ReadFull(fast, buf); err != nil || string(buf) != "hi" {
		t.Fatalf("fast warmup: %v %q", err, buf)
	}

	// The slow stream sends 200 bytes; the relay's per-stream byte cap (64)
	// closes only this stream.
	if _, err := slow.Write(bytes.Repeat([]byte{'x'}, 200)); err != nil {
		t.Fatalf("slow write: %v", err)
	}
	_ = slow.SetReadDeadline(time.Now().Add(2 * time.Second))
	one := make([]byte, 1)
	if _, err := slow.Read(one); err == nil {
		t.Fatal("slow stream was not closed")
	}
	// The fast stream still echoes on the same tunnel.
	if _, err := fast.Write([]byte("ok")); err != nil {
		t.Fatalf("fast write after overflow: %v", err)
	}
	if _, err := io.ReadFull(fast, buf); err != nil || string(buf) != "ok" {
		t.Fatalf("fast stream after overflow: %v %q", err, buf)
	}
	// The tunnel remains healthy for new streams.
	third, err := DialRelayStream(ctx, relayURL, "node_1", tlsCfg, 3*time.Second)
	if err != nil {
		t.Fatalf("new stream after overflow: %v", err)
	}
	defer third.Close()
	if _, err := third.Write([]byte("new")); err != nil {
		t.Fatal(err)
	}
	three := make([]byte, 3)
	if _, err := io.ReadFull(third, three); err != nil || string(three) != "new" {
		t.Fatalf("new stream echo: %v %q", err, three)
	}
}

func TestPathSelectorRelayUntrustedCAAndDiscoveryReason(t *testing.T) {
	_, _, tlsCfg, relayURL := startTestRelay(t, nil)
	dev, _, _ := makeDevice(t)
	serverPriv, serverPub := makeNodeKey(t)
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	_, stop := startEchoTunnelNode(t, ctx, relayURL, tlsCfg, serverPriv, &fakeAuthorizer{})
	defer stop()

	start := time.Now()
	res, err := SelectPath(ctx, PathTarget{
		SpaceID: "space_1", NodeID: "node_1", NodeX25519Public: serverPub, Device: dev,
		RelayURL: relayURL, RelayTLSConfig: &tls.Config{MinVersion: tls.VersionTLS13, RootCAs: x509.NewCertPool()},
		Discover: func(context.Context) DiscoverResult {
			return DiscoverResult{Degraded: true, Reason: "mdns_unavailable"}
		},
	})
	if err == nil {
		t.Fatal("expected path_unavailable with untrusted relay CA")
	}
	if de, ok := domain.AsError(err); !ok || de.Code != domain.CodePathUnavailable {
		t.Fatalf("error: %v", err)
	}
	if time.Since(start) > 3*time.Second {
		t.Fatalf("untrusted CA attempt exceeded budget: %v", time.Since(start))
	}
	if res == nil || !res.Discovery.Attempted || !res.Discovery.Degraded || res.Discovery.Reason != "mdns_unavailable" {
		t.Fatalf("discovery: %+v", res)
	}
	foundRelayFail := false
	for _, a := range res.Attempts {
		if a.Kind == "relay" && a.Source == "relay" && !a.Success && a.ErrorCode == "relay_unavailable" {
			foundRelayFail = true
			if strings.Contains(a.AddressDigest, "127.0.0.1") || strings.Contains(a.AddressDigest, ":") {
				t.Fatalf("relay address digest leaked address: %+v", a)
			}
		}
	}
	if !foundRelayFail {
		t.Fatalf("missing relay failure attempt: %+v", res.Attempts)
	}
}

func TestPathSelectorDiscoveryReasonPreservedOnDirectSuccess(t *testing.T) {
	dev, _, _ := makeDevice(t)
	serverPriv, serverPub := makeNodeKey(t)
	srv, err := StartDirectServer(context.Background(), DirectServerConfig{
		ListenAddr: freeTCPAddr(t), StaticPrivate: serverPriv, Authorizer: &fakeAuthorizer{},
		Handler: http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { _, _ = w.Write([]byte("ok")) }),
	})
	if err != nil {
		t.Fatal(err)
	}
	defer srv.Close()
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	res, err := SelectPath(ctx, PathTarget{
		SpaceID: "space_1", NodeID: "node_1", NodeX25519Public: serverPub, Device: dev,
		Discover: func(context.Context) DiscoverResult {
			return DiscoverResult{
				Candidates: []DirectCandidate{{Kind: "lan", Source: "mdns", Address: srv.Addr().String()}},
				Degraded:   true, Reason: "mdns_timeout",
			}
		},
	})
	if err != nil {
		t.Fatalf("select: %v", err)
	}
	defer res.Conn.Close()
	if res.Kind != "lan" || res.Source != "mdns" {
		t.Fatalf("result: %+v", res)
	}
	if !res.Discovery.Attempted || !res.Discovery.Degraded || res.Discovery.Reason != "mdns_timeout" {
		t.Fatalf("discovery reason not preserved: %+v", res.Discovery)
	}
}

func TestPathSelectorQRTailscaleCandidate(t *testing.T) {
	tsPath := writeFakeTailscale(t, `echo '{"BackendState":"Running","Self":{"Online":true,"TailscaleIPs":["100.64.0.1"]}}'`)
	warmFakeTailscale(t, tsPath)
	dev, _, _ := makeDevice(t)
	serverPriv, serverPub := makeNodeKey(t)
	srv, err := StartDirectServer(context.Background(), DirectServerConfig{
		ListenAddr: freeTCPAddr(t), StaticPrivate: serverPriv, Authorizer: &fakeAuthorizer{},
		Handler: http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { _, _ = w.Write([]byte("ok")) }),
	})
	if err != nil {
		t.Fatal(err)
	}
	defer srv.Close()
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	res, err := SelectPath(ctx, PathTarget{
		SpaceID: "space_1", NodeID: "node_1", NodeX25519Public: serverPub, Device: dev,
		Candidates: []DirectCandidate{
			{Kind: "lan", Source: "qr", Address: srv.Addr().String()},
			{Kind: "tailscale", Source: "qr", Address: srv.Addr().String()},
		},
	})
	if err != nil {
		t.Fatalf("select: %v", err)
	}
	defer res.Conn.Close()
	if res.Kind != "tailscale" || res.Source != "qr" {
		t.Fatalf("expected qr tailscale first: %+v", res)
	}
}

func TestPathSelectorDeviceCredentialRenewal(t *testing.T) {
	dev, _, _ := makeDevice(t)
	dev.CredentialTTL = 300 * time.Millisecond
	dev.RenewBefore = 150 * time.Millisecond
	serverPriv, serverPub := makeNodeKey(t)
	authz := &fakeAuthorizer{}
	srv, err := StartDirectServer(context.Background(), DirectServerConfig{
		ListenAddr: freeTCPAddr(t), StaticPrivate: serverPriv, Authorizer: authz,
		Handler: http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { _, _ = w.Write([]byte("ok")) }),
	})
	if err != nil {
		t.Fatal(err)
	}
	defer srv.Close()
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	res, err := SelectPath(ctx, PathTarget{
		SpaceID: "space_1", NodeID: "node_1", NodeX25519Public: serverPub, Device: dev,
		Candidates: []DirectCandidate{{Kind: "lan", Source: "directory", Address: srv.Addr().String()}},
	})
	if err != nil {
		t.Fatalf("select: %v", err)
	}
	defer res.Conn.Close()
	firstExpiry := res.Conn.Channel.ExpiresAt()
	time.Sleep(750 * time.Millisecond)
	authz.mu.Lock()
	calls := authz.calls
	authz.mu.Unlock()
	if calls < 2 {
		t.Fatalf("expected channel renewal, authorize calls=%d", calls)
	}
	if res.Conn.Channel.ExpiresAt() <= firstExpiry {
		t.Fatalf("expiry not renewed: %d -> %d", firstExpiry, res.Conn.Channel.ExpiresAt())
	}
	if err := res.Conn.Ping(ctx); err != nil {
		t.Fatalf("ping after renewal: %v", err)
	}
	req, _ := http.NewRequestWithContext(ctx, http.MethodPost, "http://node/x", strings.NewReader("y"))
	resp, err := res.HTTPClient.Do(req)
	if err != nil {
		t.Fatalf("request after renewal: %v", err)
	}
	defer resp.Body.Close()
	b, _ := io.ReadAll(resp.Body)
	if string(b) != "ok" {
		t.Fatalf("body: %q", b)
	}
}

func TestPathSelectorAllFailClosesConnectionsAndNoLeak(t *testing.T) {
	blackhole, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer blackhole.Close()
	var closedCount atomic.Int32
	var accepted atomic.Int32
	go func() {
		for {
			c, err := blackhole.Accept()
			if err != nil {
				return
			}
			accepted.Add(1)
			go func(conn net.Conn) {
				defer conn.Close()
				buf := make([]byte, 4096)
				for {
					if _, err := conn.Read(buf); err != nil {
						closedCount.Add(1)
						return
					}
				}
			}(c)
		}
	}()
	dev, _, _ := makeDevice(t)
	_, serverPub := makeNodeKey(t)
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()

	runtime.GC()
	time.Sleep(50 * time.Millisecond)
	baseline := runtime.NumGoroutine()

	res, err := SelectPath(ctx, PathTarget{
		SpaceID: "space_1", NodeID: "node_1", NodeX25519Public: serverPub, Device: dev,
		Candidates: []DirectCandidate{{Kind: "lan", Source: "mdns", Address: blackhole.Addr().String()}},
		Budget:     PathBudget{OverallTimeout: time.Second, RelayReserve: 200 * time.Millisecond, CandidateTimeout: 120 * time.Millisecond},
	})
	if err == nil {
		t.Fatal("expected path_unavailable")
	}
	if res == nil || len(res.Attempts) != 1 || res.Attempts[0].Success {
		t.Fatalf("attempts: %+v", res)
	}
	if accepted.Load() == 0 {
		t.Fatal("blackhole accepted no connection")
	}
	waitForCondition(t, 2*time.Second, func() bool { return closedCount.Load() >= accepted.Load() }, "client connections closed")

	deadline := time.Now().Add(2 * time.Second)
	for time.Now().Before(deadline) {
		if runtime.NumGoroutine() <= baseline+6 {
			break
		}
		time.Sleep(20 * time.Millisecond)
	}
	if after := runtime.NumGoroutine(); after > baseline+6 {
		t.Fatalf("goroutine leak: before=%d after=%d", baseline, after)
	}
}

var _ = websocket.MessageBinary
