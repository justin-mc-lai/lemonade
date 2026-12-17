package transport

import (
	"context"
	"crypto/tls"
	"io"
	"net"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/lemonade-app/lemonade/internal/domain"
)

func startEchoTunnelNode(t *testing.T, ctx context.Context, relayURL string, tlsCfg *tls.Config, serverPriv []byte, authz ChannelAuthorizer) (*TunnelNode, func()) {
	t.Helper()
	tunnel, err := StartTunnelNode(ctx, TunnelNodeConfig{RelayURL: relayURL, NodeID: "node_1", Token: "test-token", TLSConfig: tlsCfg})
	if err != nil {
		t.Fatal(err)
	}
	handler := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		b, _ := io.ReadAll(r.Body)
		_, _ = w.Write([]byte("ok:" + string(b)))
	})
	go func() {
		for {
			conn, err := tunnel.Accept(ctx)
			if err != nil {
				return
			}
			go func(c net.Conn) {
				if err := ServeTunnelStream(ctx, c, TunnelStreamConfig{StaticPrivate: serverPriv, Handler: handler, Authorizer: authz, OnError: func(err error) { t.Logf("tunnel stream error: %v", err) }}); err != nil {
					t.Logf("serve stream returned: %v", err)
				}
			}(conn)
		}
	}()
	waitForCondition(t, 3*time.Second, func() bool { return tunnel.Connected() }, "tunnel connected")
	return tunnel, func() { _ = tunnel.Close() }
}

func TestRelayNoiseAuthHTTP2(t *testing.T) {
	_, _, tlsCfg, relayURL := startTestRelay(t, nil)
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
	if err := conn.Ping(ctx); err != nil {
		t.Fatalf("ping: %v", err)
	}
	req, _ := http.NewRequestWithContext(ctx, http.MethodPost, "http://node/hello", strings.NewReader("world"))
	resp, err := conn.HTTPClient().Do(req)
	if err != nil {
		t.Fatalf("request: %v", err)
	}
	defer resp.Body.Close()
	body, _ := io.ReadAll(resp.Body)
	if string(body) != "ok:world" {
		t.Fatalf("body: %q", body)
	}
}

func writeFakeTailscale(t *testing.T, script string) string {
	t.Helper()
	dir := t.TempDir()
	path := filepath.Join(dir, "tailscale")
	if err := os.WriteFile(path, []byte("#!/bin/sh\n"+script+"\n"), 0o755); err != nil {
		t.Fatal(err)
	}
	t.Setenv("PATH", dir)
	return path
}

// warmFakeTailscale executes the fake once so the OS finishes its first-run
// executable scan outside the path budget under test.
func warmFakeTailscale(t *testing.T, path string) {
	t.Helper()
	cmd := exec.Command(path, "status", "--json")
	_ = cmd.Run()
}

func TestParseTailscaleStatus(t *testing.T) {
	st, err := ParseTailscaleStatus([]byte(`{"BackendState":"Running","Self":{"Online":true,"TailscaleIPs":["100.64.0.1"]}}`))
	if err != nil || !st.Running || len(st.TailscaleIPs) != 1 {
		t.Fatalf("status: %+v err=%v", st, err)
	}
	st, err = ParseTailscaleStatus([]byte(`{"BackendState":"Stopped"}`))
	if err != nil || st.Running {
		t.Fatalf("stopped: %+v err=%v", st, err)
	}
	if _, err := ParseTailscaleStatus([]byte(`not-json`)); err == nil {
		t.Fatal("expected invalid json error")
	}
}

func TestPathBudgetValidation(t *testing.T) {
	base := PathTarget{SpaceID: "s", NodeID: "n", NodeX25519Public: make([]byte, 32), Device: DeviceCredentials{DeviceID: "d"}}
	target := base
	target.Budget = PathBudget{OverallTimeout: 6 * time.Second}
	if _, err := SelectPath(context.Background(), target); err == nil {
		t.Fatal("expected overall timeout bound error")
	}
	target = base
	target.Budget = PathBudget{MaxDirectCandidates: 9}
	if _, err := SelectPath(context.Background(), target); err == nil {
		t.Fatal("expected max candidate bound error")
	}
	target = base
	target.Budget = PathBudget{OverallTimeout: 3 * time.Second, RelayReserve: 3 * time.Second}
	if _, err := SelectPath(context.Background(), target); err == nil {
		t.Fatal("expected reserve error")
	}
	b, err := (PathBudget{}).normalized()
	if err != nil || b.OverallTimeout != 3*time.Second || b.RelayReserve != time.Second || b.CandidateTimeout != 400*time.Millisecond || b.TailscaleTimeout != 500*time.Millisecond || b.DiscoveryTimeout != time.Second || b.MaxDirectCandidates != 8 {
		t.Fatalf("defaults: %+v err=%v", b, err)
	}
}

func TestSortCandidatesStable(t *testing.T) {
	in := []DirectCandidate{
		{Kind: "lan", Source: "cache", Address: "a:1"},
		{Kind: "lan", Source: "qr", Address: "b:1"},
		{Kind: "lan", Source: "mdns", Address: "c:1"},
		{Kind: "tailscale", Source: "qr", Address: "d:1"},
		{Kind: "lan", Source: "directory", Address: "e:1"},
		{Kind: "tailscale", Source: "directory", Address: "f:1"},
		{Kind: "lan", Source: "mdns", Address: "g:1"},
		{Kind: "", Source: "qr", Address: "h:1"},
	}
	var normalized []DirectCandidate
	for _, c := range in {
		if nc, ok := normalizeCandidate(c); ok {
			normalized = append(normalized, nc)
		}
	}
	got := sortCandidates(normalized)
	want := []string{"d:1", "f:1", "c:1", "g:1", "b:1", "h:1", "e:1", "a:1"}
	for i, w := range want {
		if got[i].Address != w {
			t.Fatalf("order[%d]=%s want %s: %+v", i, got[i].Address, w, got)
		}
	}
}

func TestPathSelectorTailscalePriority(t *testing.T) {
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
			{Kind: "lan", Source: "mdns", Address: srv.Addr().String()},
			{Kind: "tailscale", Source: "directory", Address: srv.Addr().String()},
		},
	})
	if err != nil {
		t.Fatalf("select: %v", err)
	}
	defer res.Conn.Close()
	if res.Kind != "tailscale" || res.Source != "directory" || res.NodeID != "node_1" {
		t.Fatalf("result: %+v", res)
	}
	if res.HTTPClient == nil {
		t.Fatal("missing HTTPClient")
	}
	for _, a := range res.Attempts {
		if a.NodeID != "node_1" || a.AddressDigest == "" || strings.Contains(a.AddressDigest, ":") {
			t.Fatalf("bad attempt: %+v", a)
		}
	}
	if res.Attempts[0].Kind != "tailscale" || !res.Attempts[0].Success {
		t.Fatalf("attempts: %+v", res.Attempts)
	}
}

func TestPathSelectorLANGatedBySourceOrder(t *testing.T) {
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
			{Kind: "lan", Source: "cache", Address: srv.Addr().String()},
			{Kind: "lan", Source: "qr", Address: srv.Addr().String()},
			{Kind: "lan", Source: "directory", Address: srv.Addr().String()},
			{Kind: "lan", Source: "mdns", Address: srv.Addr().String()},
		},
	})
	if err != nil {
		t.Fatalf("select: %v", err)
	}
	defer res.Conn.Close()
	if res.Kind != "lan" || res.Source != "mdns" {
		t.Fatalf("expected mdns first: %+v", res)
	}
}

func TestPathSelectorTailscaleUnavailableFallsBackToLAN(t *testing.T) {
	writeFakeTailscale(t, `/bin/sleep 5`)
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
	start := time.Now()
	res, err := SelectPath(ctx, PathTarget{
		SpaceID: "space_1", NodeID: "node_1", NodeX25519Public: serverPub, Device: dev,
		Candidates: []DirectCandidate{
			{Kind: "tailscale", Source: "directory", Address: "192.0.2.1:1"},
			{Kind: "lan", Source: "directory", Address: srv.Addr().String()},
		},
	})
	if err != nil {
		t.Fatalf("select: %v", err)
	}
	defer res.Conn.Close()
	if res.Kind != "lan" {
		t.Fatalf("expected lan: %+v", res)
	}
	if time.Since(start) > 2*time.Second {
		t.Fatalf("tailscale detection not bounded: %v", time.Since(start))
	}
	foundSkip := false
	for _, a := range res.Attempts {
		if a.Kind == "tailscale" && !a.Success && a.ErrorCode == "tailscale_unavailable" {
			foundSkip = true
		}
	}
	if !foundSkip {
		t.Fatalf("expected tailscale_unavailable attempt: %+v", res.Attempts)
	}
}

func TestPathSelectorRelayFallbackWithBlockedDiscover(t *testing.T) {
	_, _, tlsCfg, relayURL := startTestRelay(t, nil)
	dev, _, _ := makeDevice(t)
	serverPriv, serverPub := makeNodeKey(t)
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	tunnel, stop := startEchoTunnelNode(t, ctx, relayURL, tlsCfg, serverPriv, &fakeAuthorizer{})
	defer stop()
	_ = tunnel
	blackhole, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer blackhole.Close()
	go func() {
		for {
			c, err := blackhole.Accept()
			if err != nil {
				return
			}
			go func(conn net.Conn) { time.Sleep(5 * time.Second); _ = conn.Close() }(c)
		}
	}()
	start := time.Now()
	res, err := SelectPath(ctx, PathTarget{
		SpaceID: "space_1", NodeID: "node_1", NodeX25519Public: serverPub, Device: dev,
		Candidates: []DirectCandidate{{Kind: "lan", Source: "directory", Address: blackhole.Addr().String()}},
		RelayURL:   relayURL, RelayTLSConfig: tlsCfg,
		Discover: func(dctx context.Context) (DiscoverResult, error) {
			<-dctx.Done()
			return DiscoverResult{Degraded: true, Reason: "should_be_replaced_by_timeout"}, dctx.Err()
		},
	})
	elapsed := time.Since(start)
	if err != nil {
		t.Fatalf("select: %v", err)
	}
	defer res.Conn.Close()
	if res.Kind != "relay" || res.Source != "relay" {
		t.Fatalf("expected relay: %+v", res)
	}
	if !res.Discovery.Attempted || !res.Discovery.Degraded || res.Discovery.Reason == "" {
		t.Fatalf("discovery info: %+v", res.Discovery)
	}
	if elapsed > 3*time.Second+150*time.Millisecond {
		t.Fatalf("too slow: %v", elapsed)
	}
	if res.HTTPClient == nil {
		t.Fatal("missing http client")
	}
	req, _ := http.NewRequestWithContext(ctx, http.MethodPost, "http://node/hello", strings.NewReader("x"))
	resp, err := res.HTTPClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	body, _ := io.ReadAll(resp.Body)
	if string(body) != "ok:x" {
		t.Fatalf("body: %q", body)
	}
}

func TestPathSelectorAllFailDiagnostics(t *testing.T) {
	dev, _, _ := makeDevice(t)
	_, serverPub := makeNodeKey(t)
	closedAddr := freeTCPAddr(t)
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	res, err := SelectPath(ctx, PathTarget{
		SpaceID: "space_1", NodeID: "node_1", NodeX25519Public: serverPub, Device: dev,
		Candidates: []DirectCandidate{{Kind: "lan", Source: "qr", Address: closedAddr}},
		Discover: func(ctx context.Context) DiscoverResult {
			return DiscoverResult{Degraded: true, Reason: "mdns_unavailable"}
		},
	})
	if err == nil {
		t.Fatal("expected path_unavailable")
	}
	if de, ok := domain.AsError(err); !ok || de.Code != domain.CodePathUnavailable {
		t.Fatalf("error: %v", err)
	}
	if res == nil || res.NodeID != "node_1" || !res.Discovery.Degraded || res.Discovery.Reason != "mdns_unavailable" {
		t.Fatalf("result: %+v", res)
	}
	if len(res.Attempts) != 1 || res.Attempts[0].Success || res.Attempts[0].ErrorCode == "" || res.Attempts[0].AddressDigest == "" {
		t.Fatalf("attempts: %+v", res.Attempts)
	}
	if strings.Contains(res.Attempts[0].AddressDigest, closedAddr) {
		t.Fatal("address digest leaked raw address")
	}
}

func TestPathSelectorEightBlackholeCandidatesRelay(t *testing.T) {
	_, _, tlsCfg, relayURL := startTestRelay(t, nil)
	dev, _, _ := makeDevice(t)
	serverPriv, serverPub := makeNodeKey(t)
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	_, stop := startEchoTunnelNode(t, ctx, relayURL, tlsCfg, serverPriv, &fakeAuthorizer{})
	defer stop()
	blackhole, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer blackhole.Close()
	go func() {
		for {
			c, err := blackhole.Accept()
			if err != nil {
				return
			}
			go func(conn net.Conn) { time.Sleep(5 * time.Second); _ = conn.Close() }(c)
		}
	}()
	cands := make([]DirectCandidate, 8)
	for i := range cands {
		cands[i] = DirectCandidate{Kind: "lan", Source: "mdns", Address: blackhole.Addr().String()}
	}
	start := time.Now()
	res, err := SelectPath(ctx, PathTarget{
		SpaceID: "space_1", NodeID: "node_1", NodeX25519Public: serverPub, Device: dev,
		Candidates: cands, RelayURL: relayURL, RelayTLSConfig: tlsCfg,
	})
	elapsed := time.Since(start)
	if err != nil {
		t.Fatalf("select: %v", err)
	}
	defer res.Conn.Close()
	if res.Kind != "relay" {
		t.Fatalf("expected relay: %+v", res)
	}
	if elapsed > 3*time.Second+150*time.Millisecond {
		t.Fatalf("too slow: %v", elapsed)
	}
	budgetSkipped := 0
	for _, a := range res.Attempts {
		if a.ErrorCode == "budget_exhausted" {
			budgetSkipped++
		}
	}
	if budgetSkipped == 0 {
		t.Fatalf("expected budget_exhausted attempts: %+v", res.Attempts)
	}
}
