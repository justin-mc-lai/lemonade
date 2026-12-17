package e2e

import (
	"bytes"
	"context"
	"crypto/tls"
	"crypto/x509"
	"encoding/binary"
	"encoding/hex"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"

	"github.com/coder/websocket"

	"github.com/lemonade-app/lemonade/internal/client"
	"github.com/lemonade-app/lemonade/internal/domain"
	lemonadev1 "github.com/lemonade-app/lemonade/internal/protocol/gen/lemonade/v1"
	"github.com/lemonade-app/lemonade/internal/transport"
)

func encodeTestRelayFrame(op byte, streamID uint64, payload []byte) []byte {
	out := make([]byte, 9+len(payload))
	out[0] = op
	binary.BigEndian.PutUint64(out[1:9], streamID)
	copy(out[9:], payload)
	return out
}

func TestE2ETransportLongLived(t *testing.T) {
	ctx := context.Background()
	goroutineBase := runtime.NumGoroutine()
	tmp := shortDir(t)
	_, ctrlSock := startControl(t, tmp)
	ctrl := client.DialControl(ctrlSock)
	owner := newIdentity(t, filepath.Join(tmp, "owner-keys"), "dev_owner")
	initRes := mustInitSpace(t, ctrl, owner, "Long Lived Space")
	spaceID := initRes.GetSpaceId()
	authPub := initRes.GetAuthorityPublicKey()
	authHex := hex.EncodeToString(authPub)

	const liveToken = "relay-token-live-8a2c4e"
	relay := startInProcessRelay(t, tmp, "relay_live", transport.RelayConfig{
		Token:              liveToken,
		WriteTimeout:       300 * time.Millisecond,
		TunnelReadTimeout:  10 * time.Second,
		TunnelPingInterval: time.Second,
		StreamIdleTimeout:  500 * time.Millisecond,
		MaxStreamsPerNode:  16,
	})
	tokenFile := filepath.Join(tmp, "relay-token")
	if err := os.WriteFile(tokenFile, []byte(liveToken+"\n"), 0o600); err != nil {
		t.Fatal(err)
	}

	nodeID := "node_live"
	mustRegisterNode(t, ctrl, owner, spaceID, nodeID, filepath.Join(tmp, nodeID, "keys"), "Live Node")
	opts := nodeOpts{controlSock: ctrlSock, spaceID: spaceID, nodeID: nodeID, authPubHex: authHex}
	opts.extra = []string{"--relay-url", relay.url, "--relay-ca", relay.caFile, "--relay-token-file", tokenFile}
	_, _ = startNodeNamed(t, tmp, nodeID, opts)
	waitFor(t, 5*time.Second, "daemon tunnel on in-process relay", func() (bool, error) {
		return relay.server.Health().Tunnels == 1, nil
	})

	dev := addSpaceDevice(t, ctrl, owner, tmp, spaceID, "dev_live", "collaborator")
	cache := newDirectoryCache(t, dev, spaceID, authPub, ctrl, filepath.Join(tmp, "dir-cache.json"))
	if err := cache.Refresh(ctx); err != nil {
		t.Fatalf("cache refresh: %v", err)
	}
	nodePub, err := cache.NodeX25519Public(nodeID)
	if err != nil {
		t.Fatal(err)
	}
	pathRes, err := transport.SelectPath(ctx, transport.PathTarget{
		SpaceID: spaceID, NodeID: nodeID, NodeX25519Public: nodePub,
		Device: credsFor(dev, 400*time.Millisecond, 250*time.Millisecond), Clock: domain.RealClock{},
		RelayURL: relay.url, RelayTLSConfig: relay.tlsCfg,
	})
	if err != nil {
		t.Fatalf("select relay path: %v attempts=%+v", err, pathRes.Attempts)
	}
	if pathRes.Kind != "relay" || pathRes.Source != "relay" {
		t.Fatalf("path: %+v", pathRes)
	}
	remote := nodeFromPath(t, pathRes)
	sessionID, _ := startPlainSession(t, remote, dev, spaceID, nodeID)

	// Long-lived subscription survives several credential TTLs and relay idle
	// timeout windows thanks to channel renewal.
	subCtx, subCancel := context.WithCancel(ctx)
	rr := deviceReadReq(t, dev, spaceID, domain.TargetServiceNode, domain.RequestKindSubscribeEvents, sessionID, 60*time.Second)
	stream, err := remote.SubscribeEvents(subCtx, rr, sessionID, 0)
	if err != nil {
		t.Fatalf("subscribe: %v", err)
	}
	if !stream.Receive() {
		t.Fatalf("initial subscribe frame: %v", stream.Err())
	}
	if code := stream.Msg().GetErrorCode(); code != "" {
		t.Fatalf("initial subscribe error: %s", code)
	}
	exp1 := pathRes.Conn.Channel.ExpiresAt()
	eventsCh := make(chan *lemonadev1.EventView, 64)
	subCodeCh := make(chan string, 1)
	go func() {
		last := ""
		for stream.Receive() {
			if code := stream.Msg().GetErrorCode(); code != "" {
				last = code
				continue
			}
			if ev := stream.Msg().GetEvent(); ev != nil {
				eventsCh <- ev
			}
		}
		if subCtx.Err() != nil {
			subCodeCh <- ""
			return
		}
		if last == "" {
			if serr := stream.Err(); serr != nil {
				last = "stream:" + connectErrCode(serr)
			} else {
				last = "clean"
			}
		}
		subCodeCh <- last
	}()
	waitPromptEvent := func(text string) {
		t.Helper()
		deadline := time.After(5 * time.Second)
		for {
			select {
			case ev := <-eventsCh:
				if ev.GetType() == "message.user" && strings.Contains(string(ev.GetPayload()), text) {
					return
				}
			case code := <-subCodeCh:
				t.Fatalf("subscription ended with %q before event %q", code, text)
			case <-deadline:
				t.Fatalf("subscription did not receive event %q", text)
			}
		}
	}

	time.Sleep(1500 * time.Millisecond)
	select {
	case code := <-subCodeCh:
		t.Fatalf("subscription ended during renewal window: %q", code)
	default:
	}
	pingCtx, cancelPing := context.WithTimeout(ctx, 2*time.Second)
	if err := pathRes.Conn.Ping(pingCtx); err != nil {
		cancelPing()
		t.Fatalf("ping after renewal window: %v", err)
	}
	cancelPing()
	exp2 := pathRes.Conn.Channel.ExpiresAt()
	if exp2 <= exp1 {
		t.Fatalf("credential did not renew: %d -> %d", exp1, exp2)
	}
	firstText := "long-lived subscription prompt 3c9e"
	promptRes, _ := sendPrompt(t, remote, dev, spaceID, nodeID, sessionID, firstText)
	if promptRes.GetStatus() == domain.CommandRejected {
		t.Fatalf("prompt rejected: %s", promptRes.GetReasonCode())
	}
	waitPromptEvent(firstText)
	nodeDB := openReadOnly(t, filepath.Join(tmp, nodeID, "node.db"))
	if got := queryInt(t, nodeDB, `SELECT COUNT(*) FROM events WHERE type='message.user' AND visibility='content' AND instr(CAST(payload AS TEXT), ?) > 0`, firstText); got != 1 {
		t.Fatalf("prompt content events: %d", got)
	}

	// Slow client isolation: a raw relay client that never reads is closed by
	// write timeout / queue overflow while other streams and the node stay usable.
	echoTunnel, err := transport.StartTunnelNode(ctx, transport.TunnelNodeConfig{
		RelayURL: relay.url, NodeID: "node_echo", Token: liveToken, TLSConfig: relay.tlsCfg,
		PingInterval: 200 * time.Millisecond, ReadTimeout: 2 * time.Second,
		ReconnectMin: 50 * time.Millisecond, ReconnectMax: 200 * time.Millisecond, MaxStreams: 8,
	})
	if err != nil {
		t.Fatalf("echo tunnel: %v", err)
	}
	echoCtx, echoCancel := context.WithCancel(ctx)
	go func() {
		for {
			c, err := echoTunnel.Accept(echoCtx)
			if err != nil {
				return
			}
			go func(conn net.Conn) {
				defer conn.Close()
				_, _ = io.Copy(conn, conn)
			}(c)
		}
	}()
	waitFor(t, 3*time.Second, "echo tunnel connected", func() (bool, error) {
		return echoTunnel.Connected() && relay.server.Health().Tunnels == 2, nil
	})
	rawHTTP := &http.Client{Transport: &http.Transport{TLSClientConfig: relay.tlsCfg, ForceAttemptHTTP2: false}}
	rawWS, _, err := websocket.Dial(ctx, "wss://"+strings.TrimPrefix(relay.url, "https://")+"/connect?node_id=node_echo", &websocket.DialOptions{
		HTTPClient: rawHTTP, CompressionMode: websocket.CompressionDisabled,
	})
	if err != nil {
		t.Fatalf("raw relay client dial: %v", err)
	}
	rawWS.SetReadLimit(transport.RelayMaxFrameSize)
	if err := rawWS.Write(ctx, websocket.MessageBinary, encodeTestRelayFrame(transport.RelayOpOpen, 1, nil)); err != nil {
		t.Fatalf("raw open: %v", err)
	}
	if err := rawWS.Write(ctx, websocket.MessageBinary, encodeTestRelayFrame(transport.RelayOpData, 1, bytes.Repeat([]byte("s"), 64*1024))); err != nil {
		t.Fatalf("raw data: %v", err)
	}
	// Never read from rawWS: the relay must close only this slow client.
	waitFor(t, 5*time.Second, "slow client isolated", func() (bool, error) {
		return relay.server.Health().Streams == 1, nil
	})
	rawWS.CloseNow()

	fast, err := transport.DialRelayStream(ctx, relay.url, "node_echo", relay.tlsCfg, 2*time.Second)
	if err != nil {
		t.Fatalf("fast relay stream: %v", err)
	}
	if _, err := fast.Write([]byte("ping-echo")); err != nil {
		t.Fatalf("fast write: %v", err)
	}
	_ = fast.SetReadDeadline(time.Now().Add(3 * time.Second))
	echoBuf := make([]byte, len("ping-echo"))
	if _, err := io.ReadFull(fast, echoBuf); err != nil || string(echoBuf) != "ping-echo" {
		t.Fatalf("fast echo: %q err=%v", echoBuf, err)
	}
	_ = fast.Close()
	waitFor(t, 3*time.Second, "fast stream closed", func() (bool, error) {
		return relay.server.Health().Streams == 1, nil
	})
	secondText := "post-isolation prompt 7b4d"
	secondRes, _ := sendPrompt(t, remote, dev, spaceID, nodeID, sessionID, secondText)
	if secondRes.GetStatus() == domain.CommandRejected {
		t.Fatalf("second prompt rejected: %s", secondRes.GetReasonCode())
	}
	waitPromptEvent(secondText)
	if got := queryInt(t, nodeDB, `SELECT COUNT(*) FROM events WHERE type='message.user' AND visibility='content' AND instr(CAST(payload AS TEXT), ?) > 0`, secondText); got != 1 {
		t.Fatalf("second prompt content events: %d", got)
	}
	echoCancel()
	_ = echoTunnel.Close()

	// Heartbeat: shortened thresholds keep the tunnel alive via PING/PONG, a
	// silent tunnel is reaped, and a cut tunnel reconnects automatically.
	const hbToken = "relay-token-hb-91be"
	hbRelay := startInProcessRelay(t, tmp, "relay_hb", transport.RelayConfig{
		Token:              hbToken,
		WriteTimeout:       500 * time.Millisecond,
		TunnelPingInterval: 100 * time.Millisecond,
		TunnelReadTimeout:  400 * time.Millisecond,
		StreamIdleTimeout:  2 * time.Second,
		MaxStreamsPerNode:  8,
	})
	hbTap := startTCPTap(t, strings.TrimPrefix(hbRelay.url, "https://"))
	hbTunnel, err := transport.StartTunnelNode(ctx, transport.TunnelNodeConfig{
		RelayURL: "https://" + hbTap.Addr(), NodeID: "node_hb", Token: hbToken, TLSConfig: hbRelay.tlsCfg,
		PingInterval: 80 * time.Millisecond, ReadTimeout: 300 * time.Millisecond,
		ReconnectMin: 50 * time.Millisecond, ReconnectMax: 200 * time.Millisecond, MaxStreams: 8,
	})
	if err != nil {
		t.Fatalf("hb tunnel: %v", err)
	}
	hbCtx, hbCancel := context.WithCancel(ctx)
	go func() {
		for {
			c, err := hbTunnel.Accept(hbCtx)
			if err != nil {
				return
			}
			go func(conn net.Conn) {
				defer conn.Close()
				_, _ = io.Copy(conn, conn)
			}(c)
		}
	}()
	waitFor(t, 3*time.Second, "hb tunnel connected", func() (bool, error) {
		return hbTunnel.Connected() && hbRelay.server.Health().Tunnels == 1, nil
	})
	time.Sleep(1200 * time.Millisecond)
	if !hbTunnel.Connected() || hbTunnel.Reconnects() != 0 {
		t.Fatalf("tunnel did not stay alive on heartbeat: connected=%v reconnects=%d", hbTunnel.Connected(), hbTunnel.Reconnects())
	}
	if h := hbRelay.server.Health(); h.Tunnels != 1 || h.Streams != 0 {
		t.Fatalf("hb health while alive: %+v", h)
	}

	// Silent raw tunnel never answers PING; relay reaps it after TunnelReadTimeout.
	silentWS, _, err := websocket.Dial(ctx, "wss://"+strings.TrimPrefix(hbRelay.url, "https://")+"/tunnel?node_id=node_silent", &websocket.DialOptions{
		HTTPClient: &http.Client{Transport: &http.Transport{TLSClientConfig: hbRelay.tlsCfg, ForceAttemptHTTP2: false}},
		HTTPHeader: http.Header{"Authorization": []string{"Bearer " + hbToken}},
	})
	if err != nil {
		t.Fatalf("silent tunnel dial: %v", err)
	}
	waitFor(t, 2*time.Second, "silent tunnel registered", func() (bool, error) {
		return hbRelay.server.Health().Tunnels == 2, nil
	})
	waitFor(t, 4*time.Second, "silent tunnel reaped", func() (bool, error) {
		return hbRelay.server.Health().Tunnels == 1, nil
	})
	silentWS.CloseNow()

	pre, err := transport.DialRelayStream(ctx, hbRelay.url, "node_hb", hbRelay.tlsCfg, 2*time.Second)
	if err != nil {
		t.Fatalf("pre-cut stream: %v", err)
	}
	if _, err := pre.Write([]byte("before-cut")); err != nil {
		t.Fatalf("pre-cut write: %v", err)
	}
	_ = pre.SetReadDeadline(time.Now().Add(2 * time.Second))
	preBuf := make([]byte, len("before-cut"))
	if _, err := io.ReadFull(pre, preBuf); err != nil || string(preBuf) != "before-cut" {
		t.Fatalf("pre-cut echo: %q err=%v", preBuf, err)
	}
	hbTap.CutAll()
	waitFor(t, 4*time.Second, "tunnel reconnected after cut", func() (bool, error) {
		return hbTunnel.Reconnects() >= 1 && hbTunnel.Connected() && hbRelay.server.Health().Tunnels == 1, nil
	})
	_ = pre.SetReadDeadline(time.Now().Add(2 * time.Second))
	var one [1]byte
	if _, err := pre.Read(one[:]); err == nil {
		t.Fatal("old stream still open after tunnel cut")
	}
	_ = pre.Close()
	waitFor(t, 3*time.Second, "streams cleaned after cut", func() (bool, error) {
		return hbRelay.server.Health().Streams == 0, nil
	})
	post, err := transport.DialRelayStream(ctx, hbRelay.url, "node_hb", hbRelay.tlsCfg, 2*time.Second)
	if err != nil {
		t.Fatalf("post-reconnect stream: %v", err)
	}
	if _, err := post.Write([]byte("after-cut")); err != nil {
		t.Fatalf("post-reconnect write: %v", err)
	}
	_ = post.SetReadDeadline(time.Now().Add(2 * time.Second))
	postBuf := make([]byte, len("after-cut"))
	if _, err := io.ReadFull(post, postBuf); err != nil || string(postBuf) != "after-cut" {
		t.Fatalf("post-reconnect echo: %q err=%v", postBuf, err)
	}
	_ = post.Close()
	waitFor(t, 3*time.Second, "post stream closed", func() (bool, error) {
		return hbRelay.server.Health().Streams == 0, nil
	})

	// A tunnel facing a silent relay reconnects after its read timeout.
	silentRelaySrv := httptest.NewUnstartedServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		ws, err := websocket.Accept(w, r, &websocket.AcceptOptions{InsecureSkipVerify: true, CompressionMode: websocket.CompressionDisabled})
		if err != nil {
			return
		}
		defer ws.CloseNow()
		for {
			if _, _, err := ws.Read(r.Context()); err != nil {
				return
			}
		}
	}))
	silentRelaySrv.TLS = &tls.Config{MinVersion: tls.VersionTLS13}
	silentRelaySrv.EnableHTTP2 = false
	silentRelaySrv.StartTLS()
	silentPool := x509.NewCertPool()
	silentPool.AddCert(silentRelaySrv.Certificate())
	silentTLS := &tls.Config{RootCAs: silentPool, MinVersion: tls.VersionTLS13}
	silentNode, err := transport.StartTunnelNode(ctx, transport.TunnelNodeConfig{
		RelayURL: silentRelaySrv.URL, NodeID: "node_silentrelay", Token: "silent-token", TLSConfig: silentTLS,
		PingInterval: 50 * time.Millisecond, ReadTimeout: 150 * time.Millisecond,
		ReconnectMin: 30 * time.Millisecond, ReconnectMax: 100 * time.Millisecond, MaxStreams: 4,
	})
	if err != nil {
		t.Fatalf("silent relay node: %v", err)
	}
	waitFor(t, 4*time.Second, "tunnel reconnects on silent relay", func() (bool, error) {
		return silentNode.Reconnects() >= 2, nil
	})
	_ = silentNode.Close()
	silentRelaySrv.Close()

	// Revocation terminates the long-lived subscription and closes the channel.
	revokeDeviceNow(t, ctrl, owner, spaceID, dev.ID)
	select {
	case code := <-subCodeCh:
		if code != domain.CodeMembershipRevoked {
			t.Fatalf("subscription terminated with %q after revocation", code)
		}
	case <-time.After(6 * time.Second):
		t.Fatal("subscription did not terminate after revocation")
	}
	subCancel()
	waitFor(t, 4*time.Second, "channel closed after revocation", func() (bool, error) {
		pctx, cancel := context.WithTimeout(ctx, 300*time.Millisecond)
		defer cancel()
		return pathRes.Conn.Ping(pctx) != nil, nil
	})
	closePathResult(pathRes)
	waitFor(t, 3*time.Second, "relay streams drained", func() (bool, error) {
		return relay.server.Health().Streams == 0, nil
	})

	// Close in-process resources and assert no connection or goroutine leaks.
	hbCancel()
	_ = hbTunnel.Close()
	hbTap.Close()
	relay.Close()
	hbRelay.Close()
	waitFor(t, 3*time.Second, "relay tunnels drained", func() (bool, error) {
		return relay.server.Health().Tunnels == 0 && hbRelay.server.Health().Tunnels == 0, nil
	})
	waitGoroutines(t, goroutineBase, 15)
}
