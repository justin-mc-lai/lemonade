package transport

import (
	"context"
	"crypto/subtle"
	"encoding/json"
	"errors"
	"io"
	"log/slog"
	"net/http"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/coder/websocket"

	"github.com/lemonade-app/lemonade/internal/domain"
)

type RelayConfig struct {
	Token                string
	AllowPlaintext       bool
	WriteTimeout         time.Duration
	TunnelReadTimeout    time.Duration
	TunnelPingInterval   time.Duration
	StreamIdleTimeout    time.Duration
	MaxStreamsPerNode    int
	MaxFrameSize         int
	MaxStreamQueueFrames int
	MaxStreamQueueBytes  int
	MaxTunnelQueueFrames int
	MaxTunnelQueueBytes  int
	Logger               *slog.Logger
	Observer             func(direction string, raw []byte)
	Now                  func() time.Time
}

type RelayServer struct {
	cfg RelayConfig
	log *slog.Logger
	now func() time.Time

	mu      sync.Mutex
	tunnels map[string]*relayTunnel
	clients map[*relayClient]struct{}
	closed  bool

	ctx    context.Context
	cancel context.CancelFunc
	wg     sync.WaitGroup
}

func NewRelayServer(cfg RelayConfig) (*RelayServer, error) {
	if cfg.Token == "" {
		return nil, domain.Err(domain.CodeInvalidPayload)
	}
	if cfg.WriteTimeout <= 0 {
		cfg.WriteTimeout = 5 * time.Second
	}
	if cfg.TunnelReadTimeout <= 0 {
		cfg.TunnelReadTimeout = 45 * time.Second
	}
	if cfg.TunnelPingInterval <= 0 {
		cfg.TunnelPingInterval = 15 * time.Second
	}
	if cfg.StreamIdleTimeout <= 0 {
		cfg.StreamIdleTimeout = 2 * time.Minute
	}
	if cfg.MaxStreamsPerNode <= 0 {
		cfg.MaxStreamsPerNode = RelayDefaultMaxStreams
	}
	if cfg.MaxFrameSize <= 0 {
		cfg.MaxFrameSize = RelayMaxFrameSize
	}
	if cfg.MaxStreamQueueFrames <= 0 {
		cfg.MaxStreamQueueFrames = 64
	}
	if cfg.MaxStreamQueueBytes <= 0 {
		cfg.MaxStreamQueueBytes = 256 * 1024
	}
	if cfg.MaxTunnelQueueFrames <= 0 {
		cfg.MaxTunnelQueueFrames = 256
	}
	if cfg.MaxTunnelQueueBytes <= 0 {
		cfg.MaxTunnelQueueBytes = 1024 * 1024
	}
	if cfg.Logger == nil {
		cfg.Logger = slog.New(slog.NewTextHandler(io.Discard, nil))
	}
	if cfg.Now == nil {
		cfg.Now = time.Now
	}
	ctx, cancel := context.WithCancel(context.Background())
	return &RelayServer{cfg: cfg, log: cfg.Logger, now: cfg.Now, tunnels: map[string]*relayTunnel{}, clients: map[*relayClient]struct{}{}, ctx: ctx, cancel: cancel}, nil
}

type RelayHealth struct {
	OK      bool `json:"ok"`
	Tunnels int  `json:"tunnels"`
	Streams int  `json:"streams"`
}

func (s *RelayServer) Health() RelayHealth {
	s.mu.Lock()
	defer s.mu.Unlock()
	streams := 0
	for _, t := range s.tunnels {
		t.mu.Lock()
		streams += len(t.streams)
		t.mu.Unlock()
	}
	return RelayHealth{OK: true, Tunnels: len(s.tunnels), Streams: streams}
}

func (s *RelayServer) Handler() http.Handler { return http.HandlerFunc(s.ServeHTTP) }

func (s *RelayServer) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	switch r.URL.Path {
	case "/healthz":
		if r.Method != http.MethodGet {
			http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
			return
		}
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(s.Health())
	case "/tunnel":
		s.handleTunnel(w, r)
	case "/connect":
		s.handleConnect(w, r)
	default:
		http.NotFound(w, r)
	}
}

func (s *RelayServer) requireTLS(w http.ResponseWriter, r *http.Request) bool {
	if !s.cfg.AllowPlaintext && r.TLS == nil {
		http.Error(w, "tls required", http.StatusForbidden)
		return false
	}
	return true
}

func (s *RelayServer) authorizeTunnel(w http.ResponseWriter, r *http.Request) bool {
	auth := r.Header.Get("Authorization")
	const prefix = "Bearer "
	if !strings.HasPrefix(auth, prefix) {
		http.Error(w, "unauthorized", http.StatusUnauthorized)
		return false
	}
	got := []byte(strings.TrimPrefix(auth, prefix))
	want := []byte(s.cfg.Token)
	if len(got) != len(want) || subtle.ConstantTimeCompare(got, want) != 1 {
		http.Error(w, "unauthorized", http.StatusUnauthorized)
		return false
	}
	return true
}

func nodeIDFromRequest(r *http.Request) string {
	if id := r.URL.Query().Get("node_id"); id != "" {
		return id
	}
	return r.Header.Get("X-Lemonade-Node-Id")
}

func (s *RelayServer) handleTunnel(w http.ResponseWriter, r *http.Request) {
	if !s.requireTLS(w, r) {
		return
	}
	if !s.authorizeTunnel(w, r) {
		return
	}
	nodeID := nodeIDFromRequest(r)
	if nodeID == "" {
		http.Error(w, "missing node_id", http.StatusBadRequest)
		return
	}
	ws, err := websocket.Accept(w, r, &websocket.AcceptOptions{InsecureSkipVerify: true, CompressionMode: websocket.CompressionDisabled})
	if err != nil {
		return
	}
	ws.SetReadLimit(int64(s.cfg.MaxFrameSize))
	t := newRelayTunnel(s, nodeID, ws)
	s.mu.Lock()
	if s.closed {
		s.mu.Unlock()
		_ = ws.Close(websocket.StatusGoingAway, "closed")
		return
	}
	old := s.tunnels[nodeID]
	s.tunnels[nodeID] = t
	s.mu.Unlock()
	if old != nil {
		old.closeWithReason("tunnel_replaced")
	}
	s.wg.Add(1)
	go func() {
		defer s.wg.Done()
		t.run()
	}()
	s.log.Info("relay tunnel connected", "node_id", nodeID)
}

func (s *RelayServer) handleConnect(w http.ResponseWriter, r *http.Request) {
	if !s.requireTLS(w, r) {
		return
	}
	nodeID := nodeIDFromRequest(r)
	if nodeID == "" {
		http.Error(w, "missing node_id", http.StatusBadRequest)
		return
	}
	s.mu.Lock()
	t := s.tunnels[nodeID]
	s.mu.Unlock()
	if t == nil || t.isClosed() {
		http.Error(w, "node unavailable", http.StatusNotFound)
		return
	}
	ws, err := websocket.Accept(w, r, &websocket.AcceptOptions{InsecureSkipVerify: true, CompressionMode: websocket.CompressionDisabled})
	if err != nil {
		return
	}
	ws.SetReadLimit(int64(s.cfg.MaxFrameSize))
	c := newRelayClient(s, nodeID, ws)
	s.mu.Lock()
	if s.closed {
		s.mu.Unlock()
		_ = ws.Close(websocket.StatusGoingAway, "closed")
		return
	}
	s.clients[c] = struct{}{}
	s.mu.Unlock()
	s.wg.Add(1)
	go func() {
		defer s.wg.Done()
		c.run()
	}()
}

func (s *RelayServer) Close() error {
	s.mu.Lock()
	if s.closed {
		s.mu.Unlock()
		return nil
	}
	s.closed = true
	tunnels := make([]*relayTunnel, 0, len(s.tunnels))
	for _, t := range s.tunnels {
		tunnels = append(tunnels, t)
	}
	clients := make([]*relayClient, 0, len(s.clients))
	for c := range s.clients {
		clients = append(clients, c)
	}
	s.mu.Unlock()
	s.cancel()
	for _, t := range tunnels {
		t.closeWithReason("server_closed")
	}
	for _, c := range clients {
		c.closeWithReason("server_closed")
	}
	s.wg.Wait()
	return nil
}

func (s *RelayServer) observe(direction string, raw []byte) {
	if s.cfg.Observer != nil {
		cp := append([]byte(nil), raw...)
		s.cfg.Observer(direction, cp)
	}
}

func (s *RelayServer) logStreamEvent(msg string, nodeID string, streamID uint64, bytes int, code string) {
	attrs := []any{"node_id", nodeID}
	if streamID != 0 {
		attrs = append(attrs, "stream_id", streamID)
	}
	if bytes > 0 {
		attrs = append(attrs, "bytes", bytes)
	}
	if code != "" {
		attrs = append(attrs, "error_code", code)
	}
	s.log.Info(msg, attrs...)
}

type frameQueue struct {
	mu       sync.Mutex
	ch       chan []byte
	bytes    int
	maxF     int
	maxBytes int
	closed   bool
}

func newFrameQueue(maxFrames, maxBytes int) *frameQueue {
	return &frameQueue{ch: make(chan []byte, maxFrames), maxF: maxFrames, maxBytes: maxBytes}
}

func (q *frameQueue) push(frame []byte) bool {
	q.mu.Lock()
	defer q.mu.Unlock()
	if q.closed {
		return false
	}
	if len(q.ch) >= q.maxF || q.bytes+len(frame) > q.maxBytes {
		return false
	}
	q.bytes += len(frame)
	select {
	case q.ch <- frame:
		return true
	default:
		q.bytes -= len(frame)
		return false
	}
}

func (q *frameQueue) pop(ctx context.Context) ([]byte, bool) {
	select {
	case <-ctx.Done():
		return nil, false
	case frame, ok := <-q.ch:
		if !ok {
			return nil, false
		}
		q.mu.Lock()
		q.bytes -= len(frame)
		if q.bytes < 0 {
			q.bytes = 0
		}
		q.mu.Unlock()
		return frame, true
	}
}

func (q *frameQueue) close() {
	q.mu.Lock()
	if !q.closed {
		q.closed = true
		close(q.ch)
	}
	q.mu.Unlock()
}

func writeRelayWS(ctx context.Context, ws *websocket.Conn, frame []byte, timeout time.Duration) error {
	wctx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()
	return ws.Write(wctx, websocket.MessageBinary, frame)
}

type relayTunnel struct {
	s      *RelayServer
	nodeID string
	ws     *websocket.Conn
	ctx    context.Context
	cancel context.CancelFunc
	queue  *frameQueue

	mu           sync.Mutex
	streams      map[uint64]*relayStream
	nextStreamID uint64
	closed       atomic.Bool
	lastActivity atomic.Int64
	closeOnce    sync.Once
}

func newRelayTunnel(s *RelayServer, nodeID string, ws *websocket.Conn) *relayTunnel {
	ctx, cancel := context.WithCancel(s.ctx)
	t := &relayTunnel{s: s, nodeID: nodeID, ws: ws, ctx: ctx, cancel: cancel, queue: newFrameQueue(s.cfg.MaxTunnelQueueFrames, s.cfg.MaxTunnelQueueBytes), streams: map[uint64]*relayStream{}}
	t.lastActivity.Store(s.now().UnixNano())
	return t
}

func (t *relayTunnel) isClosed() bool { return t.closed.Load() }

func (t *relayTunnel) touch() { t.lastActivity.Store(t.s.now().UnixNano()) }

func (t *relayTunnel) closeWithReason(code string) {
	t.closeOnce.Do(func() {
		t.closed.Store(true)
		t.cancel()
		t.queue.close()
		_ = t.ws.Close(websocket.StatusNormalClosure, code)
		t.s.mu.Lock()
		if t.s.tunnels[t.nodeID] == t {
			delete(t.s.tunnels, t.nodeID)
		}
		t.s.mu.Unlock()
		t.mu.Lock()
		streams := make([]*relayStream, 0, len(t.streams))
		for _, st := range t.streams {
			streams = append(streams, st)
		}
		t.mu.Unlock()
		for _, st := range streams {
			t.s.closeStream(st, code)
			// Close associated client connections as required on tunnel disconnect.
			st.client.closeWithReason(code)
		}
		t.s.logStreamEvent("relay tunnel closed", t.nodeID, 0, 0, code)
	})
}

func (t *relayTunnel) run() {
	defer t.closeWithReason("tunnel_disconnected")
	go t.writeLoop()
	go t.watchdog()
	readCtx := t.ctx
	for {
		rctx, cancel := context.WithTimeout(readCtx, t.s.cfg.TunnelReadTimeout)
		msgType, data, err := t.ws.Read(rctx)
		cancel()
		if err != nil {
			return
		}
		if msgType != websocket.MessageBinary {
			t.s.logStreamEvent("relay tunnel protocol error", t.nodeID, 0, 0, "invalid_frame")
			return
		}
		t.touch()
		op, sid, payload, err := parseRelayFrame(data)
		if err != nil {
			t.s.logStreamEvent("relay tunnel protocol error", t.nodeID, 0, 0, "invalid_frame")
			return
		}
		switch op {
		case RelayOpPing:
			if sid != 0 {
				t.mu.Lock()
				st := t.streams[sid]
				t.mu.Unlock()
				if st != nil {
					st.touch()
				}
			}
			if !t.queue.push(encodeRelayFrame(RelayOpPong, sid, nil)) {
				t.s.logStreamEvent("relay tunnel queue overflow", t.nodeID, sid, 0, "queue_overflow")
				return
			}
		case RelayOpPong:
			if sid != 0 {
				t.mu.Lock()
				st := t.streams[sid]
				t.mu.Unlock()
				if st != nil {
					st.touch()
				}
			}
		case RelayOpOpen:
			// Nodes do not open streams toward clients.
			t.queue.push(encodeRelayFrame(RelayOpClose, sid, nil))
		case RelayOpData:
			t.mu.Lock()
			st := t.streams[sid]
			t.mu.Unlock()
			if st == nil {
				t.queue.push(encodeRelayFrame(RelayOpClose, sid, nil))
				continue
			}
			st.touch()
			t.forwardToClient(st, payload)
		case RelayOpClose:
			t.mu.Lock()
			st := t.streams[sid]
			t.mu.Unlock()
			if st != nil {
				t.s.closeStream(st, "closed")
			}
		}
	}
}

func (t *relayTunnel) forwardToClient(st *relayStream, payload []byte) {
	if !st.reserve(len(payload)) {
		t.s.closeStream(st, "queue_overflow")
		return
	}
	frame := encodeRelayFrame(RelayOpData, st.clientStreamID, payload)
	if !st.client.queue.push(frame) {
		st.release(len(payload))
		t.s.closeStream(st, "queue_overflow")
		return
	}
	t.s.observe("tunnel->client", frame)
}

func (t *relayTunnel) writeLoop() {
	for {
		frame, ok := t.queue.pop(t.ctx)
		if !ok {
			return
		}
		if err := writeRelayWS(t.ctx, t.ws, frame, t.s.cfg.WriteTimeout); err != nil {
			t.s.logStreamEvent("relay tunnel write failed", t.nodeID, 0, len(frame), "write_timeout")
			t.closeWithReason("write_timeout")
			return
		}
	}
}

func (t *relayTunnel) watchdog() {
	interval := t.s.cfg.TunnelReadTimeout / 4
	if interval > time.Second {
		interval = time.Second
	}
	if interval < 10*time.Millisecond {
		interval = 10 * time.Millisecond
	}
	ticker := time.NewTicker(interval)
	defer ticker.Stop()
	for {
		select {
		case <-t.ctx.Done():
			return
		case <-ticker.C:
			now := t.s.now()
			if now.Sub(time.Unix(0, t.lastActivity.Load())) > t.s.cfg.TunnelReadTimeout {
				t.s.logStreamEvent("relay tunnel heartbeat timeout", t.nodeID, 0, 0, "heartbeat_timeout")
				t.closeWithReason("heartbeat_timeout")
				return
			}
			t.mu.Lock()
			streams := make([]*relayStream, 0, len(t.streams))
			for _, st := range t.streams {
				streams = append(streams, st)
			}
			t.mu.Unlock()
			for _, st := range streams {
				if now.Sub(time.Unix(0, st.lastActivity.Load())) > t.s.cfg.StreamIdleTimeout {
					t.s.closeStream(st, "idle_timeout")
				}
			}
		}
	}
}

type relayClient struct {
	s      *RelayServer
	nodeID string
	ws     *websocket.Conn
	ctx    context.Context
	cancel context.CancelFunc
	queue  *frameQueue

	mu        sync.Mutex
	streams   map[uint64]*relayStream
	closed    atomic.Bool
	closeOnce sync.Once
}

func newRelayClient(s *RelayServer, nodeID string, ws *websocket.Conn) *relayClient {
	ctx, cancel := context.WithCancel(s.ctx)
	return &relayClient{s: s, nodeID: nodeID, ws: ws, ctx: ctx, cancel: cancel, queue: newFrameQueue(s.cfg.MaxTunnelQueueFrames, s.cfg.MaxTunnelQueueBytes), streams: map[uint64]*relayStream{}}
}

func (c *relayClient) closeWithReason(code string) {
	c.closeOnce.Do(func() {
		c.closed.Store(true)
		c.cancel()
		c.queue.close()
		_ = c.ws.Close(websocket.StatusNormalClosure, code)
		c.s.mu.Lock()
		delete(c.s.clients, c)
		c.s.mu.Unlock()
		c.mu.Lock()
		streams := make([]*relayStream, 0, len(c.streams))
		for _, st := range c.streams {
			streams = append(streams, st)
		}
		c.mu.Unlock()
		for _, st := range streams {
			c.s.closeStream(st, code)
		}
	})
}

func (c *relayClient) run() {
	defer c.closeWithReason("client_disconnected")
	go c.writeLoop()
	for {
		_, data, err := c.ws.Read(c.ctx)
		if err != nil {
			return
		}
		op, sid, payload, err := parseRelayFrame(data)
		if err != nil {
			c.s.logStreamEvent("relay client protocol error", "", 0, 0, "invalid_frame")
			return
		}
		switch op {
		case RelayOpOpen:
			c.handleOpen(sid)
		case RelayOpData:
			c.mu.Lock()
			st := c.streams[sid]
			c.mu.Unlock()
			if st == nil {
				c.queue.push(encodeRelayFrame(RelayOpClose, sid, nil))
				continue
			}
			st.touch()
			frame := encodeRelayFrame(RelayOpData, st.tunnelStreamID, payload)
			if !st.tunnel.queue.push(frame) {
				c.s.closeStream(st, "queue_overflow")
				continue
			}
			c.s.observe("client->tunnel", frame)
		case RelayOpClose:
			c.mu.Lock()
			st := c.streams[sid]
			c.mu.Unlock()
			if st != nil {
				c.s.closeStream(st, "closed")
			}
		case RelayOpPing:
			if sid != 0 {
				c.mu.Lock()
				st := c.streams[sid]
				c.mu.Unlock()
				if st != nil {
					st.touch()
				}
			}
			c.queue.push(encodeRelayFrame(RelayOpPong, sid, nil))
		case RelayOpPong:
			if sid != 0 {
				c.mu.Lock()
				st := c.streams[sid]
				c.mu.Unlock()
				if st != nil {
					st.touch()
				}
			}
		}
	}
}

func (c *relayClient) handleOpen(clientStreamID uint64) {
	if clientStreamID == 0 {
		return
	}
	nodeID := c.nodeID
	if nodeID == "" {
		c.queue.push(encodeRelayFrame(RelayOpClose, clientStreamID, nil))
		return
	}
	c.s.mu.Lock()
	t := c.s.tunnels[nodeID]
	c.s.mu.Unlock()
	if t == nil || t.isClosed() {
		c.queue.push(encodeRelayFrame(RelayOpClose, clientStreamID, nil))
		return
	}
	c.mu.Lock()
	if _, exists := c.streams[clientStreamID]; exists {
		c.mu.Unlock()
		c.queue.push(encodeRelayFrame(RelayOpClose, clientStreamID, nil))
		return
	}
	c.mu.Unlock()
	t.mu.Lock()
	if len(t.streams) >= c.s.cfg.MaxStreamsPerNode {
		t.mu.Unlock()
		c.s.logStreamEvent("relay stream limit", t.nodeID, 0, 0, "stream_limit")
		c.queue.push(encodeRelayFrame(RelayOpClose, clientStreamID, nil))
		return
	}
	t.nextStreamID++
	if t.nextStreamID == 0 {
		t.nextStreamID = 1
	}
	tunnelStreamID := t.nextStreamID
	st := &relayStream{tunnel: t, client: c, clientStreamID: clientStreamID, tunnelStreamID: tunnelStreamID}
	st.touch()
	t.streams[tunnelStreamID] = st
	t.mu.Unlock()
	c.mu.Lock()
	c.streams[clientStreamID] = st
	c.mu.Unlock()
	frame := encodeRelayFrame(RelayOpOpen, tunnelStreamID, nil)
	if !t.queue.push(frame) {
		c.s.closeStream(st, "queue_overflow")
		return
	}
	c.s.observe("client->tunnel", frame)
	c.s.logStreamEvent("relay stream opened", t.nodeID, tunnelStreamID, 0, "")
}

func (c *relayClient) writeLoop() {
	for {
		frame, ok := c.queue.pop(c.ctx)
		if !ok {
			return
		}
		if err := writeRelayWS(c.ctx, c.ws, frame, c.s.cfg.WriteTimeout); err != nil {
			c.s.logStreamEvent("relay client write failed", "", 0, len(frame), "write_timeout")
			c.closeWithReason("write_timeout")
			return
		}
		if len(frame) >= RelayHeaderSize && frame[0] == RelayOpData {
			sid := uint64(frame[1])<<56 | uint64(frame[2])<<48 | uint64(frame[3])<<40 | uint64(frame[4])<<32 |
				uint64(frame[5])<<24 | uint64(frame[6])<<16 | uint64(frame[7])<<8 | uint64(frame[8])
			c.mu.Lock()
			st := c.streams[sid]
			c.mu.Unlock()
			if st != nil {
				st.release(len(frame) - RelayHeaderSize)
			}
		}
	}
}

type relayStream struct {
	tunnel         *relayTunnel
	client         *relayClient
	clientStreamID uint64
	tunnelStreamID uint64
	lastActivity   atomic.Int64

	mu         sync.Mutex
	pendFrames int
	pendBytes  int
	closed     bool
	closeOnce  sync.Once
}

func (st *relayStream) touch() { st.lastActivity.Store(st.tunnel.s.now().UnixNano()) }

func (st *relayStream) reserve(n int) bool {
	st.mu.Lock()
	defer st.mu.Unlock()
	if st.closed {
		return false
	}
	if st.pendFrames+1 > st.tunnel.s.cfg.MaxStreamQueueFrames || st.pendBytes+n > st.tunnel.s.cfg.MaxStreamQueueBytes {
		return false
	}
	st.pendFrames++
	st.pendBytes += n
	return true
}

func (st *relayStream) release(n int) {
	st.mu.Lock()
	if st.pendFrames > 0 {
		st.pendFrames--
	}
	st.pendBytes -= n
	if st.pendBytes < 0 {
		st.pendBytes = 0
	}
	st.mu.Unlock()
}

func (s *RelayServer) closeStream(st *relayStream, code string) {
	st.closeOnce.Do(func() {
		st.mu.Lock()
		st.closed = true
		st.mu.Unlock()
		t := st.tunnel
		c := st.client
		t.mu.Lock()
		if t.streams[st.tunnelStreamID] == st {
			delete(t.streams, st.tunnelStreamID)
		}
		t.mu.Unlock()
		c.mu.Lock()
		if c.streams[st.clientStreamID] == st {
			delete(c.streams, st.clientStreamID)
		}
		c.mu.Unlock()
		closeToTunnel := encodeRelayFrame(RelayOpClose, st.tunnelStreamID, nil)
		if t.queue.push(closeToTunnel) {
			s.observe("client->tunnel", closeToTunnel)
		}
		closeToClient := encodeRelayFrame(RelayOpClose, st.clientStreamID, nil)
		if c.queue.push(closeToClient) {
			s.observe("tunnel->client", closeToClient)
		}
		s.logStreamEvent("relay stream closed", t.nodeID, st.tunnelStreamID, 0, code)
	})
}

var _ = errors.Is
