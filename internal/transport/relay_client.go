package transport

import (
	"bytes"
	"context"
	"crypto/tls"
	"errors"
	"io"
	"net"
	"sync"
	"time"

	"github.com/coder/websocket"

	"github.com/lemonade-app/lemonade/internal/domain"
)

type clientRelayStreamConn struct {
	ws       *websocket.Conn
	streamID uint64
	ctx      context.Context
	cancel   context.CancelFunc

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

func newClientRelayStreamConn(parent context.Context, ws *websocket.Conn, streamID uint64) *clientRelayStreamConn {
	ctx, cancel := context.WithCancel(parent)
	c := &clientRelayStreamConn{ws: ws, streamID: streamID, ctx: ctx, cancel: cancel, notify: make(chan struct{}), done: make(chan struct{})}
	go c.readLoop()
	return c
}

func (c *clientRelayStreamConn) readLoop() {
	defer c.remoteClose()
	for {
		_, data, err := c.ws.Read(c.ctx)
		if err != nil {
			return
		}
		op, sid, payload, err := parseRelayFrame(data)
		if err != nil {
			return
		}
		switch op {
		case RelayOpData:
			if sid != c.streamID {
				continue
			}
			c.mu.Lock()
			if c.closed || c.inbuf.Len()+len(payload) > MaxReadBuffer {
				c.mu.Unlock()
				return
			}
			_, _ = c.inbuf.Write(payload)
			c.wakeLocked()
			c.mu.Unlock()
		case RelayOpClose:
			if sid == c.streamID {
				return
			}
		case RelayOpPing:
			frame := encodeRelayFrame(RelayOpPong, sid, nil)
			_ = c.writeFrame(frame)
		case RelayOpPong:
		}
	}
}

func (c *clientRelayStreamConn) wakeLocked() {
	close(c.notify)
	c.notify = make(chan struct{})
}

func (c *clientRelayStreamConn) remoteClose() {
	c.closeOnce.Do(func() {
		c.mu.Lock()
		c.closed = true
		if c.readErr == nil {
			c.readErr = io.EOF
		}
		c.wakeLocked()
		c.mu.Unlock()
		c.cancel()
		close(c.done)
		_ = c.ws.Close(websocket.StatusNormalClosure, "closed")
	})
}

func (c *clientRelayStreamConn) writeFrame(frame []byte) error {
	c.writeMu.Lock()
	defer c.writeMu.Unlock()
	select {
	case <-c.done:
		return net.ErrClosed
	default:
	}
	timeout := 5 * time.Second
	if wd := c.getWriteDeadline(); !wd.IsZero() {
		timeout = time.Until(wd)
		if timeout <= 0 {
			return timeoutError{}
		}
	}
	ctx, cancel := context.WithTimeout(c.ctx, timeout)
	defer cancel()
	if err := c.ws.Write(ctx, websocket.MessageBinary, frame); err != nil {
		c.remoteClose()
		return err
	}
	return nil
}

func (c *clientRelayStreamConn) Read(p []byte) (int, error) {
	if len(p) == 0 {
		return 0, nil
	}
	for {
		c.mu.Lock()
		if c.inbuf.Len() > 0 {
			n, _ := c.inbuf.Read(p)
			c.mu.Unlock()
			return n, nil
		}
		if c.readErr != nil {
			err := c.readErr
			c.mu.Unlock()
			return 0, err
		}
		notify := c.notify
		c.mu.Unlock()
		deadline := c.getReadDeadline()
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
		case <-c.done:
			if timer != nil {
				stopTimer(timer)
			}
		}
	}
}

func (c *clientRelayStreamConn) Write(p []byte) (int, error) {
	if len(p) == 0 {
		return 0, nil
	}
	total := 0
	for len(p) > 0 {
		n := len(p)
		if n > RelayChunkSize {
			n = RelayChunkSize
		}
		frame := encodeRelayFrame(RelayOpData, c.streamID, p[:n])
		if err := c.writeFrame(frame); err != nil {
			return total, err
		}
		total += n
		p = p[n:]
	}
	return total, nil
}

func (c *clientRelayStreamConn) Close() error {
	c.closeOnce.Do(func() {
		frame := encodeRelayFrame(RelayOpClose, c.streamID, nil)
		_ = c.writeFrame(frame)
		c.mu.Lock()
		c.closed = true
		if c.readErr == nil {
			c.readErr = net.ErrClosed
		}
		c.wakeLocked()
		c.mu.Unlock()
		c.cancel()
		close(c.done)
		_ = c.ws.Close(websocket.StatusNormalClosure, "closed")
	})
	return nil
}

func (c *clientRelayStreamConn) LocalAddr() net.Addr  { return tunnelAddr("relay-client") }
func (c *clientRelayStreamConn) RemoteAddr() net.Addr { return tunnelAddr("relay") }

func (c *clientRelayStreamConn) SetDeadline(t time.Time) error {
	_ = c.SetReadDeadline(t)
	_ = c.SetWriteDeadline(t)
	return nil
}

func (c *clientRelayStreamConn) SetReadDeadline(t time.Time) error {
	c.mu.Lock()
	c.deadlineMu.Lock()
	c.readDeadline = t
	c.deadlineMu.Unlock()
	c.wakeLocked()
	c.mu.Unlock()
	return nil
}

func (c *clientRelayStreamConn) SetWriteDeadline(t time.Time) error {
	c.deadlineMu.Lock()
	c.writeDeadline = t
	c.deadlineMu.Unlock()
	return nil
}

func (c *clientRelayStreamConn) getReadDeadline() time.Time {
	c.deadlineMu.Lock()
	defer c.deadlineMu.Unlock()
	return c.readDeadline
}

func (c *clientRelayStreamConn) getWriteDeadline() time.Time {
	c.deadlineMu.Lock()
	defer c.deadlineMu.Unlock()
	return c.writeDeadline
}

// DialRelayStream opens a relay /connect WebSocket and an OPEN stream, returning
// a net.Conn that carries the relayed byte stream.
func DialRelayStream(ctx context.Context, relayURL, nodeID string, tlsCfg *tls.Config, timeout time.Duration) (net.Conn, error) {
	if relayURL == "" || nodeID == "" {
		return nil, domain.Err(domain.CodeInvalidPayload)
	}
	wsURL, err := buildWSURL(relayURL, "/connect", nodeID)
	if err != nil {
		return nil, err
	}
	ws, err := dialWebsocket(ctx, wsURL, "", tlsCfg, timeout)
	if err != nil {
		return nil, err
	}
	conn := newClientRelayStreamConn(context.WithoutCancel(ctx), ws, 1)
	if err := conn.writeFrame(encodeRelayFrame(RelayOpOpen, 1, nil)); err != nil {
		conn.remoteClose()
		return nil, domain.Err(domain.CodeRelayUnavailable)
	}
	return conn, nil
}

type RelayDialConfig struct {
	RelayURL         string
	NodeID           string
	SpaceID          string
	NodeX25519Public []byte
	Device           DeviceCredentials
	TLSConfig        *tls.Config
	Clock            domain.Clock
	Timeout          time.Duration
	AuthTimeout      time.Duration
	HTTP2PingTimeout time.Duration
}

// DialRelay establishes an authorized Noise/HTTP2 connection to a node through
// the relay.
func DialRelay(ctx context.Context, cfg RelayDialConfig) (*DirectClient, error) {
	if cfg.RelayURL == "" || cfg.NodeID == "" || len(cfg.NodeX25519Public) != 32 {
		return nil, domain.Err(domain.CodeInvalidPayload)
	}
	timeout := cfg.Timeout
	if timeout <= 0 {
		timeout = 3 * time.Second
	}
	dctx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()
	raw, err := DialRelayStream(ctx, cfg.RelayURL, cfg.NodeID, cfg.TLSConfig, timeout)
	if err != nil {
		return nil, err
	}
	noiseConn, err := ClientHandshake(dctx, raw, HandshakeConfig{StaticPrivate: cfg.Device.X25519Private, PeerStatic: cfg.NodeX25519Public})
	if err != nil {
		_ = raw.Close()
		return nil, err
	}
	cc, err := AuthenticateChannel(dctx, noiseConn, ChannelClientOptions{
		SpaceID: cfg.SpaceID, NodeID: cfg.NodeID, Device: cfg.Device, Clock: cfg.Clock, AuthTimeout: cfg.AuthTimeout,
	})
	if err != nil {
		_ = noiseConn.Close()
		return nil, err
	}
	return newClientFromNoise(noiseConn, raw, cc, cfg.HTTP2PingTimeout)
}

var _ = errors.Is
