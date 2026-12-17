package transport

import (
	"bytes"
	"context"
	"crypto/tls"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/coder/websocket"
)

func startTestRelay(t *testing.T, mutate func(*RelayConfig)) (*RelayServer, *httptest.Server, *tls.Config, string) {
	t.Helper()
	cfg := RelayConfig{Token: "test-token"}
	if mutate != nil {
		mutate(&cfg)
	}
	relay, err := NewRelayServer(cfg)
	if err != nil {
		t.Fatal(err)
	}
	srv := httptest.NewTLSServer(relay.Handler())
	t.Cleanup(func() {
		srv.Close()
		_ = relay.Close()
	})
	tr := srv.Client().Transport.(*http.Transport)
	tlsCfg := tr.TLSClientConfig.Clone()
	tlsCfg.MinVersion = tls.VersionTLS13
	return relay, srv, tlsCfg, srv.URL
}

func TestRelayTunnelAuthAndForwarding(t *testing.T) {
	var obsMu sync.Mutex
	var observed [][]byte
	relay, srv, tlsCfg, relayURL := startTestRelay(t, func(c *RelayConfig) {
		c.Observer = func(direction string, raw []byte) {
			obsMu.Lock()
			observed = append(observed, raw)
			obsMu.Unlock()
		}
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
			go func(c io.ReadWriteCloser) {
				defer c.Close()
				_, _ = io.Copy(c, c)
			}(conn)
		}
	}()
	deadline := time.Now().Add(3 * time.Second)
	for !tunnel.Connected() && time.Now().Before(deadline) {
		time.Sleep(20 * time.Millisecond)
	}
	if !tunnel.Connected() {
		t.Fatal("tunnel not connected")
	}

	// Wrong token cannot replace the existing tunnel.
	wsURL := strings.Replace(relayURL, "https://", "wss://", 1) + "/tunnel?node_id=node_1"
	httpClient := &http.Client{Transport: &http.Transport{TLSClientConfig: tlsCfg, ForceAttemptHTTP2: false}}
	_, resp, err := websocket.Dial(ctx, wsURL, &websocket.DialOptions{HTTPClient: httpClient, HTTPHeader: http.Header{"Authorization": []string{"Bearer bad-token"}}})
	if err == nil {
		t.Fatal("expected unauthorized tunnel rejection")
	}
	if resp == nil || resp.StatusCode != http.StatusUnauthorized {
		t.Fatalf("expected 401, got %v", resp)
	}

	// Missing node route rejected.
	if _, err := DialRelayStream(ctx, relayURL, "missing", tlsCfg, time.Second); err == nil {
		t.Fatal("expected missing node route rejection")
	}

	conn, err := DialRelayStream(ctx, relayURL, "node_1", tlsCfg, 3*time.Second)
	if err != nil {
		t.Fatalf("dial relay stream: %v", err)
	}
	defer conn.Close()
	msg := []byte("relay-hello")
	if _, err := conn.Write(msg); err != nil {
		t.Fatal(err)
	}
	buf := make([]byte, len(msg))
	if _, err := io.ReadFull(conn, buf); err != nil || !bytes.Equal(buf, msg) {
		t.Fatalf("echo: %v %q", err, buf)
	}
	h := relay.Health()
	if !h.OK || h.Tunnels != 1 || h.Streams < 1 {
		t.Fatalf("health: %+v", h)
	}
	obsMu.Lock()
	n := len(observed)
	obsMu.Unlock()
	if n == 0 {
		t.Fatal("observer saw no forwarded frames")
	}
	_ = srv
}

func TestRelayTunnelHeartbeatAndTimeout(t *testing.T) {
	relay, _, tlsCfg, relayURL := startTestRelay(t, func(c *RelayConfig) {
		c.TunnelReadTimeout = 250 * time.Millisecond
		c.WriteTimeout = time.Second
	})
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	// A raw tunnel that never sends PING must be closed by the read timeout.
	wsURL := strings.Replace(relayURL, "https://", "wss://", 1) + "/tunnel?node_id=silent"
	httpClient := &http.Client{Transport: &http.Transport{TLSClientConfig: tlsCfg, ForceAttemptHTTP2: false}}
	raw, _, err := websocket.Dial(ctx, wsURL, &websocket.DialOptions{HTTPClient: httpClient, HTTPHeader: http.Header{"Authorization": []string{"Bearer test-token"}}})
	if err != nil {
		t.Fatal(err)
	}
	defer raw.Close(websocket.StatusNormalClosure, "")
	waitForCondition(t, 2*time.Second, func() bool { return relay.Health().Tunnels == 1 }, "silent tunnel registered")
	time.Sleep(600 * time.Millisecond)
	if h := relay.Health(); h.Tunnels != 0 {
		t.Fatalf("expected silent tunnel cleaned, health=%+v", h)
	}
	if _, err := DialRelayStream(ctx, relayURL, "silent", tlsCfg, time.Second); err == nil {
		t.Fatal("expected no route after timeout")
	}

	// A tunnel sending PING within the timeout stays registered.
	keep, err := StartTunnelNode(ctx, TunnelNodeConfig{
		RelayURL: relayURL, NodeID: "keepalive", Token: "test-token", TLSConfig: tlsCfg,
		PingInterval: 60 * time.Millisecond, ReadTimeout: 250 * time.Millisecond,
	})
	if err != nil {
		t.Fatal(err)
	}
	defer keep.Close()
	time.Sleep(600 * time.Millisecond)
	if !keep.Connected() {
		t.Fatal("keepalive tunnel disconnected")
	}
	if h := relay.Health(); h.Tunnels != 1 {
		t.Fatalf("expected keepalive tunnel, health=%+v", h)
	}
}

func waitForCondition(t *testing.T, timeout time.Duration, fn func() bool, what string) {
	t.Helper()
	deadline := time.Now().Add(timeout)
	for time.Now().Before(deadline) {
		if fn() {
			return
		}
		time.Sleep(10 * time.Millisecond)
	}
	t.Fatalf("timeout waiting for %s", what)
}

func TestRelayUntrustedCARejected(t *testing.T) {
	_, _, _, relayURL := startTestRelay(t, nil)
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer cancel()
	if _, err := DialRelayStream(ctx, relayURL, "node_1", &tls.Config{MinVersion: tls.VersionTLS13}, time.Second); err == nil {
		t.Fatal("expected untrusted CA rejection")
	}
}

func TestRelayRawPingPong(t *testing.T) {
	_, _, tlsCfg, relayURL := startTestRelay(t, nil)
	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
	defer cancel()
	wsURL := strings.Replace(relayURL, "https://", "wss://", 1) + "/tunnel?node_id=raw"
	httpClient := &http.Client{Transport: &http.Transport{TLSClientConfig: tlsCfg, ForceAttemptHTTP2: false}}
	ws, _, err := websocket.Dial(ctx, wsURL, &websocket.DialOptions{HTTPClient: httpClient, HTTPHeader: http.Header{"Authorization": []string{"Bearer test-token"}}})
	if err != nil {
		t.Fatal(err)
	}
	defer ws.Close(websocket.StatusNormalClosure, "")
	if err := ws.Write(ctx, websocket.MessageBinary, encodeRelayFrame(RelayOpPing, 0, nil)); err != nil {
		t.Fatal(err)
	}
	_, data, err := ws.Read(ctx)
	if err != nil {
		t.Fatal(err)
	}
	op, sid, _, err := parseRelayFrame(data)
	if err != nil || op != RelayOpPong || sid != 0 {
		t.Fatalf("expected pong, got op=%x sid=%d err=%v", op, sid, err)
	}
}

func TestRelayTunnelDisconnectClosesStreams(t *testing.T) {
	_, _, tlsCfg, relayURL := startTestRelay(t, nil)
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	tunnel, err := StartTunnelNode(ctx, TunnelNodeConfig{RelayURL: relayURL, NodeID: "n1", Token: "test-token", TLSConfig: tlsCfg})
	if err != nil {
		t.Fatal(err)
	}
	accepted := make(chan io.ReadWriteCloser, 1)
	go func() {
		c, err := tunnel.Accept(ctx)
		if err == nil {
			accepted <- c
		}
	}()
	deadline := time.Now().Add(2 * time.Second)
	for !tunnel.Connected() && time.Now().Before(deadline) {
		time.Sleep(10 * time.Millisecond)
	}
	conn, err := DialRelayStream(ctx, relayURL, "n1", tlsCfg, 2*time.Second)
	if err != nil {
		t.Fatal(err)
	}
	defer conn.Close()
	select {
	case c := <-accepted:
		_ = c
	case <-time.After(2 * time.Second):
		t.Fatal("node did not accept stream")
	}
	_ = tunnel.Close()
	readDone := make(chan error, 1)
	go func() {
		buf := make([]byte, 1)
		_, err := conn.Read(buf)
		readDone <- err
	}()
	select {
	case err := <-readDone:
		if err == nil {
			t.Fatal("expected stream close error")
		}
	case <-time.After(2 * time.Second):
		t.Fatal("client stream not closed on tunnel disconnect")
	}
}
