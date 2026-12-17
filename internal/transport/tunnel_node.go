package transport

import (
	"bytes"
	"context"
	"crypto/tls"
	"errors"
	"io"
	"log/slog"
	"net"
	"net/http"
	"net/url"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/coder/websocket"
	"golang.org/x/net/http2"

	"github.com/lemonade-app/lemonade/internal/domain"
)

const (
	defaultTunnelPingInterval = 15 * time.Second
	defaultTunnelReadTimeout  = 45 * time.Second
	defaultReconnectMin       = 200 * time.Millisecond
	defaultReconnectMax       = 5 * time.Second
	defaultMaxInboundBuffer   = 1 << 20
)

type TunnelNodeConfig struct {
	RelayURL         string
	NodeID           string
	Token            string
	TLSConfig        *tls.Config
	PingInterval     time.Duration
	ReadTimeout      time.Duration
	ReconnectMin     time.Duration
	ReconnectMax     time.Duration
	MaxStreams       int
	MaxInboundBuffer int
	Logger           *slog.Logger
	OnConnect        func()
	OnDisconnect     func(error)
}

type TunnelNode struct {
	cfg    TunnelNodeConfig
	ctx    context.Context
	cancel context.CancelFunc
	wg     sync.WaitGroup
	log    *slog.Logger

	mu         sync.Mutex
	ws         *websocket.Conn
	connCtx    context.Context
	queue      *frameQueue
	streams    map[uint64]*tunnelStreamConn
	acceptCh   chan *tunnelStreamConn
	connected  atomic.Bool
	reconnects atomic.Int64
	closeOnce  sync.Once
}

func StartTunnelNode(ctx context.Context, cfg TunnelNodeConfig) (*TunnelNode, error) {
	if cfg.RelayURL == "" || cfg.NodeID == "" || cfg.Token == "" {
		return nil, domain.Err(domain.CodeInvalidPayload)
	}
	if cfg.PingInterval <= 0 {
		cfg.PingInterval = defaultTunnelPingInterval
	}
	if cfg.ReadTimeout <= 0 {
		cfg.ReadTimeout = defaultTunnelReadTimeout
	}
	if cfg.ReconnectMin <= 0 {
		cfg.ReconnectMin = defaultReconnectMin
	}
	if cfg.ReconnectMax <= 0 {
		cfg.ReconnectMax = defaultReconnectMax
	}
	if cfg.ReconnectMax < cfg.ReconnectMin {
		cfg.ReconnectMax = cfg.ReconnectMin
	}
	if cfg.MaxStreams <= 0 {
		cfg.MaxStreams = RelayDefaultMaxStreams
	}
	if cfg.MaxInboundBuffer <= 0 {
		cfg.MaxInboundBuffer = defaultMaxInboundBuffer
	}
	if cfg.Logger == nil {
		cfg.Logger = slog.New(slog.NewTextHandler(io.Discard, nil))
	}
	tctx, cancel := context.WithCancel(ctx)
	t := &TunnelNode{cfg: cfg, ctx: tctx, cancel: cancel, log: cfg.Logger, streams: map[uint64]*tunnelStreamConn{}, acceptCh: make(chan *tunnelStreamConn, cfg.MaxStreams)}
	t.wg.Add(1)
	go t.run()
	return t, nil
}

func (t *TunnelNode) Connected() bool   { return t.connected.Load() }
func (t *TunnelNode) Reconnects() int64 { return t.reconnects.Load() }

func (t *TunnelNode) Close() error {
	t.closeOnce.Do(func() {
		t.cancel()
		t.mu.Lock()
		ws := t.ws
		t.mu.Unlock()
		if ws != nil {
			_ = ws.Close(websocket.StatusNormalClosure, "shutdown")
		}
		t.mu.Lock()
		streams := make([]*tunnelStreamConn, 0, len(t.streams))
		for _, st := range t.streams {
			streams = append(streams, st)
		}
		t.mu.Unlock()
		for _, st := range streams {
			st.closeLocal()
		}
	})
	t.wg.Wait()
	return nil
}

func buildWSURL(base, path, nodeID string) (string, error) {
	u, err := url.Parse(base)
	if err != nil || u.Host == "" {
		return "", domain.Err(domain.CodeInvalidPayload)
	}
	switch u.Scheme {
	case "https":
		u.Scheme = "wss"
	case "http":
		u.Scheme = "ws"
	case "wss", "ws":
	default:
		return "", domain.Err(domain.CodeInvalidPayload)
	}
	u.Path = path
	q := u.Query()
	q.Set("node_id", nodeID)
	switch path {
	case "/tunnel":
		q.Set("tunnel_id", domain.NewID("tun"))
	case "/connect":
		q.Set("conn_id", domain.NewID("conn"))
	}
	u.RawQuery = q.Encode()
	return u.String(), nil
}

func dialWebsocket(ctx context.Context, wsURL, token string, tlsCfg *tls.Config, timeout time.Duration) (*websocket.Conn, error) {
	if timeout <= 0 {
		timeout = 5 * time.Second
	}
	dctx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()
	if tlsCfg == nil {
		tlsCfg = &tls.Config{MinVersion: tls.VersionTLS13}
	} else {
		tlsCfg = tlsCfg.Clone()
		if tlsCfg.MinVersion < tls.VersionTLS13 {
			tlsCfg.MinVersion = tls.VersionTLS13
		}
	}
	httpClient := &http.Client{Transport: &http.Transport{TLSClientConfig: tlsCfg, ForceAttemptHTTP2: false}}
	opts := &websocket.DialOptions{HTTPClient: httpClient, CompressionMode: websocket.CompressionDisabled}
	if token != "" {
		opts.HTTPHeader = http.Header{"Authorization": []string{"Bearer " + token}}
	}
	ws, resp, err := websocket.Dial(dctx, wsURL, opts)
	if resp != nil && resp.Body != nil {
		_ = resp.Body.Close()
	}
	if err != nil {
		return nil, domain.Err(domain.CodeRelayUnavailable)
	}
	ws.SetReadLimit(int64(RelayMaxFrameSize))
	return ws, nil
}

func (t *TunnelNode) run() {
	defer t.wg.Done()
	wsURL, err := buildWSURL(t.cfg.RelayURL, "/tunnel", t.cfg.NodeID)
	if err != nil {
		return
	}
	backoff := t.cfg.ReconnectMin
	for {
		if t.ctx.Err() != nil {
			return
		}
		ws, err := dialWebsocket(t.ctx, wsURL, t.cfg.Token, t.cfg.TLSConfig, 5*time.Second)
		if err != nil {
			if !t.sleep(backoff) {
				return
			}
			backoff = nextBackoff(backoff, t.cfg.ReconnectMax)
			continue
		}
		backoff = t.cfg.ReconnectMin
		select {
		case <-t.ctx.Done():
			_ = ws.Close(websocket.StatusNormalClosure, "shutdown")
			return
		default:
		}
		if t.reconnects.Load() > 0 || t.connected.Load() {
		}
		t.serveConnection(ws)
		t.reconnects.Add(1)
		if !t.sleep(backoff) {
			return
		}
		backoff = nextBackoff(backoff, t.cfg.ReconnectMax)
	}
}

func nextBackoff(cur, max time.Duration) time.Duration {
	next := cur * 2
	if next > max {
		next = max
	}
	return next
}

func (t *TunnelNode) sleep(d time.Duration) bool {
	timer := time.NewTimer(d)
	defer timer.Stop()
	select {
	case <-t.ctx.Done():
		return false
	case <-timer.C:
		return true
	}
}

func (t *TunnelNode) serveConnection(ws *websocket.Conn) {
	connCtx, cancel := context.WithCancel(t.ctx)
	defer cancel()
	q := newFrameQueue(256, 1024*1024)
	t.mu.Lock()
	t.ws = ws
	t.connCtx = connCtx
	t.queue = q
	t.mu.Unlock()
	t.connected.Store(true)
	if t.cfg.OnConnect != nil {
		t.cfg.OnConnect()
	}
	defer func() {
		t.connected.Store(false)
		t.mu.Lock()
		if t.ws == ws {
			t.ws = nil
			t.connCtx = nil
			t.queue = nil
		}
		streams := make([]*tunnelStreamConn, 0, len(t.streams))
		for id, st := range t.streams {
			streams = append(streams, st)
			delete(t.streams, id)
		}
		t.mu.Unlock()
		q.close()
		cancel()
		for _, st := range streams {
			st.remoteClose()
		}
		_ = ws.Close(websocket.StatusNormalClosure, "disconnected")
		if t.cfg.OnDisconnect != nil {
			t.cfg.OnDisconnect(errors.New("tunnel disconnected"))
		}
	}()

	var ioWG sync.WaitGroup
	ioWG.Add(1)
	go func() {
		defer ioWG.Done()
		t.writeLoop(connCtx, ws, q)
	}()
	ioWG.Add(1)
	go func() {
		defer ioWG.Done()
		t.pingLoop(connCtx, q)
	}()

	for {
		rctx, rcancel := context.WithTimeout(connCtx, t.cfg.ReadTimeout)
		msgType, data, err := ws.Read(rctx)
		rcancel()
		if err != nil {
			break
		}
		if msgType != websocket.MessageBinary {
			break
		}
		op, sid, payload, err := parseRelayFrame(data)
		if err != nil {
			break
		}
		switch op {
		case RelayOpOpen:
			t.handleOpen(connCtx, q, sid)
		case RelayOpData:
			t.mu.Lock()
			st := t.streams[sid]
			t.mu.Unlock()
			if st == nil {
				q.push(encodeRelayFrame(RelayOpClose, sid, nil))
				continue
			}
			if !st.deliver(payload) {
				st.closeLocal()
			}
		case RelayOpClose:
			t.mu.Lock()
			st := t.streams[sid]
			t.mu.Unlock()
			if st != nil {
				st.remoteClose()
			}
		case RelayOpPing:
			q.push(encodeRelayFrame(RelayOpPong, sid, nil))
		case RelayOpPong:
		}
	}
	cancel()
	_ = ws.Close(websocket.StatusNormalClosure, "read ended")
	ioWG.Wait()
}

func (t *TunnelNode) writeLoop(ctx context.Context, ws *websocket.Conn, q *frameQueue) {
	for {
		frame, ok := q.pop(ctx)
		if !ok {
			return
		}
		if err := writeRelayWS(ctx, ws, frame, 5*time.Second); err != nil {
			_ = ws.Close(websocket.StatusInternalError, "write failed")
			return
		}
	}
}

func (t *TunnelNode) pingLoop(ctx context.Context, q *frameQueue) {
	ticker := time.NewTicker(t.cfg.PingInterval)
	defer ticker.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
			if !q.push(encodeRelayFrame(RelayOpPing, 0, nil)) {
				return
			}
		}
	}
}

func (t *TunnelNode) handleOpen(connCtx context.Context, q *frameQueue, sid uint64) {
	if sid == 0 {
		return
	}
	t.mu.Lock()
	if _, exists := t.streams[sid]; exists || len(t.streams) >= t.cfg.MaxStreams {
		t.mu.Unlock()
		q.push(encodeRelayFrame(RelayOpClose, sid, nil))
		return
	}
	st := newTunnelStreamConn(t, sid, connCtx)
	t.streams[sid] = st
	t.mu.Unlock()
	select {
	case t.acceptCh <- st:
	default:
		st.closeLocal()
	}
}

// Accept returns the next inbound relay stream as a net.Conn.
func (t *TunnelNode) Accept(ctx context.Context) (net.Conn, error) {
	select {
	case <-ctx.Done():
		return nil, ctx.Err()
	case <-t.ctx.Done():
		return nil, net.ErrClosed
	case st := <-t.acceptCh:
		return st, nil
	}
}

func (t *TunnelNode) removeStream(id uint64, st *tunnelStreamConn) {
	t.mu.Lock()
	if t.streams[id] == st {
		delete(t.streams, id)
	}
	t.mu.Unlock()
}

func (t *TunnelNode) currentQueue() *frameQueue {
	t.mu.Lock()
	defer t.mu.Unlock()
	return t.queue
}

type tunnelStreamConn struct {
	tunnel *TunnelNode
	id     uint64
	ctx    context.Context

	writeMu sync.Mutex
	mu      sync.Mutex
	inbuf   bytes.Buffer
	notify  chan struct{}
	readErr error
	closed  bool

	deadlineMu    sync.Mutex
	readDeadline  time.Time
	writeDeadline time.Time

	closeOnce sync.Once
	done      chan struct{}
}

func newTunnelStreamConn(t *TunnelNode, id uint64, ctx context.Context) *tunnelStreamConn {
	return &tunnelStreamConn{tunnel: t, id: id, ctx: ctx, notify: make(chan struct{}), done: make(chan struct{})}
}

func (s *tunnelStreamConn) deliver(payload []byte) bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.closed {
		return false
	}
	if s.inbuf.Len()+len(payload) > s.tunnel.cfg.MaxInboundBuffer {
		return false
	}
	_, _ = s.inbuf.Write(payload)
	s.wakeLocked()
	return true
}

func (s *tunnelStreamConn) wakeLocked() {
	close(s.notify)
	s.notify = make(chan struct{})
}

func (s *tunnelStreamConn) remoteClose() {
	s.closeOnce.Do(func() {
		s.mu.Lock()
		s.closed = true
		if s.readErr == nil {
			s.readErr = io.EOF
		}
		s.wakeLocked()
		s.mu.Unlock()
		close(s.done)
		s.tunnel.removeStream(s.id, s)
	})
}

func (s *tunnelStreamConn) closeLocal() {
	s.closeOnce.Do(func() {
		s.mu.Lock()
		s.closed = true
		if s.readErr == nil {
			s.readErr = net.ErrClosed
		}
		s.wakeLocked()
		s.mu.Unlock()
		close(s.done)
		s.tunnel.removeStream(s.id, s)
		if q := s.tunnel.currentQueue(); q != nil {
			q.push(encodeRelayFrame(RelayOpClose, s.id, nil))
		}
	})
}

func (s *tunnelStreamConn) Read(p []byte) (int, error) {
	if len(p) == 0 {
		return 0, nil
	}
	for {
		s.mu.Lock()
		if s.inbuf.Len() > 0 {
			n, _ := s.inbuf.Read(p)
			s.mu.Unlock()
			return n, nil
		}
		if s.readErr != nil {
			err := s.readErr
			s.mu.Unlock()
			return 0, err
		}
		notify := s.notify
		s.mu.Unlock()
		deadline := s.getReadDeadline()
		var timer *time.Timer
		var timerC <-chan time.Time
		if !deadline.IsZero() {
			d := time.Until(deadline)
			if d <= 0 {
				return 0, timeoutError{}
			}
			timer = time.NewTimer(d)
			timerC = timer.C
		}
		select {
		case <-notify:
			if timer != nil {
				stopTimer(timer)
			}
		case <-timerC:
			return 0, timeoutError{}
		case <-s.done:
			if timer != nil {
				stopTimer(timer)
			}
		case <-s.ctx.Done():
			if timer != nil {
				stopTimer(timer)
			}
			return 0, net.ErrClosed
		}
	}
}

func (s *tunnelStreamConn) Write(p []byte) (int, error) {
	if len(p) == 0 {
		return 0, nil
	}
	s.writeMu.Lock()
	defer s.writeMu.Unlock()
	total := 0
	for len(p) > 0 {
		n := len(p)
		if n > RelayChunkSize {
			n = RelayChunkSize
		}
		q := s.tunnel.currentQueue()
		if q == nil {
			return total, net.ErrClosed
		}
		frame := encodeRelayFrame(RelayOpData, s.id, p[:n])
		if !q.pushWait(s.ctx, frame, s.getWriteDeadline()) {
			s.closeLocal()
			return total, timeoutError{}
		}
		total += n
		p = p[n:]
	}
	return total, nil
}

func (s *tunnelStreamConn) Close() error {
	s.closeLocal()
	return nil
}

func (s *tunnelStreamConn) LocalAddr() net.Addr  { return tunnelAddr("node-stream") }
func (s *tunnelStreamConn) RemoteAddr() net.Addr { return tunnelAddr("relay") }

type tunnelAddr string

func (a tunnelAddr) Network() string { return "relay" }
func (a tunnelAddr) String() string  { return string(a) }

func (s *tunnelStreamConn) SetDeadline(t time.Time) error {
	_ = s.SetReadDeadline(t)
	_ = s.SetWriteDeadline(t)
	return nil
}

func (s *tunnelStreamConn) SetReadDeadline(t time.Time) error {
	s.mu.Lock()
	s.deadlineMu.Lock()
	s.readDeadline = t
	s.deadlineMu.Unlock()
	s.wakeLocked()
	s.mu.Unlock()
	return nil
}

func (s *tunnelStreamConn) SetWriteDeadline(t time.Time) error {
	s.deadlineMu.Lock()
	s.writeDeadline = t
	s.deadlineMu.Unlock()
	return nil
}

func (s *tunnelStreamConn) getReadDeadline() time.Time {
	s.deadlineMu.Lock()
	defer s.deadlineMu.Unlock()
	return s.readDeadline
}

func (s *tunnelStreamConn) getWriteDeadline() time.Time {
	s.deadlineMu.Lock()
	defer s.deadlineMu.Unlock()
	return s.writeDeadline
}

// pushWait blocks until the queue has room, the context ends, or the deadline
// passes. It returns false on timeout/close.
func (q *frameQueue) pushWait(ctx context.Context, frame []byte, deadline time.Time) bool {
	for {
		q.mu.Lock()
		if q.closed {
			q.mu.Unlock()
			return false
		}
		if len(q.ch) < q.maxF && q.bytes+len(frame) <= q.maxBytes {
			q.bytes += len(frame)
			select {
			case q.ch <- frame:
				q.mu.Unlock()
				return true
			default:
				q.bytes -= len(frame)
			}
		}
		q.mu.Unlock()
		wait := 2 * time.Millisecond
		if !deadline.IsZero() {
			rem := time.Until(deadline)
			if rem <= 0 {
				return false
			}
			if rem < wait {
				wait = rem
			}
		}
		timer := time.NewTimer(wait)
		select {
		case <-ctx.Done():
			timer.Stop()
			return false
		case <-timer.C:
		}
	}
}

type TunnelStreamConfig struct {
	StaticPrivate []byte
	Handler       http.Handler
	Authorizer    ChannelAuthorizer
	Clock         domain.Clock
	OnError       func(error)
}

// ServeTunnelStream runs the Noise responder, channel authorization, renewal
// loop and HTTP/2 NodeService handler over a single relay stream.
func ServeTunnelStream(ctx context.Context, conn net.Conn, cfg TunnelStreamConfig) error {
	if len(cfg.StaticPrivate) != 32 || cfg.Handler == nil || cfg.Authorizer == nil {
		return domain.Err(domain.CodeInvalidPayload)
	}
	hsCtx, cancel := context.WithTimeout(ctx, 10*time.Second)
	noiseConn, err := ServerHandshake(hsCtx, conn, HandshakeConfig{StaticPrivate: cfg.StaticPrivate})
	cancel()
	if err != nil {
		if cfg.OnError != nil {
			cfg.OnError(err)
		}
		_ = conn.Close()
		return err
	}
	defer noiseConn.Close()
	cs := NewChannelServer(noiseConn, cfg.Authorizer, ChannelServerOptions{Clock: cfg.Clock})
	if err := cs.Authenticate(ctx); err != nil {
		if cfg.OnError != nil {
			cfg.OnError(err)
		}
		return err
	}
	runCtx, runCancel := context.WithCancel(ctx)
	defer runCancel()
	go func() {
		_ = cs.Run(runCtx)
		runCancel()
		_ = noiseConn.Close()
	}()
	h2s := &http2.Server{IdleTimeout: 5 * time.Minute, ReadIdleTimeout: 15 * time.Second, PingTimeout: 15 * time.Second}
	h2s.ServeConn(noiseConn, &http2.ServeConnOpts{Handler: cfg.Handler, Context: runCtx})
	return nil
}

// URL helpers for daemon/client use.
func NormalizeRelayURL(raw string) (string, error) {
	u, err := url.Parse(raw)
	if err != nil || u.Host == "" {
		return "", domain.Err(domain.CodeInvalidPayload)
	}
	if !strings.HasPrefix(u.Scheme, "http") && !strings.HasPrefix(u.Scheme, "ws") {
		return "", domain.Err(domain.CodeInvalidPayload)
	}
	return strings.TrimRight(raw, "/"), nil
}
