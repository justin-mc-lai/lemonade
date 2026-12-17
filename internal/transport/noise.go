package transport

import (
	"bytes"
	"context"
	"encoding/binary"
	"errors"
	"fmt"
	"io"
	"net"
	"sync"
	"sync/atomic"
	"time"
	"unicode/utf8"

	"github.com/flynn/noise"

	"github.com/lemonade-app/lemonade/internal/domain"
)

const (
	FrameTypeApp       byte = 0x00
	FrameTypeAuth      byte = 0x01
	FrameTypeAuthOK    byte = 0x02
	FrameTypeAuthError byte = 0x03

	MaxAppPayload       = 65536
	MaxPlaintextFrame   = MaxAppPayload + 1
	MinCiphertextLength = 1 + 16
	MaxCiphertextLength = MaxPlaintextFrame + 16
	MaxReadBuffer       = 4 << 20
	MaxControlQueue     = 16
	MaxAuthFramePayload = 8192
	MaxAuthErrorCodeLen = 1024
)

var (
	ErrNonceExhausted = errors.New("transport: nonce exhausted")
	ErrProtocol       = errors.New("transport: protocol error")
	ErrFrameTooLarge  = errors.New("transport: frame too large")
)

type ProtocolError struct{ Reason string }

func (e *ProtocolError) Error() string { return "transport: protocol error: " + e.Reason }
func (e *ProtocolError) Unwrap() error { return ErrProtocol }

func protocolErr(reason string) error { return &ProtocolError{Reason: reason} }

type ControlFrame struct {
	Type    byte
	Payload []byte
}

type HandshakeConfig struct {
	StaticPrivate []byte
	PeerStatic    []byte
	Random        io.Reader
}

func cipherSuite() noise.CipherSuite {
	return noise.NewCipherSuite(noise.DH25519, noise.CipherChaChaPoly, noise.HashSHA256)
}

func newHandshake(cfg HandshakeConfig, initiator bool) (*noise.HandshakeState, error) {
	if len(cfg.StaticPrivate) != 32 {
		return nil, domain.Err(domain.CodeInvalidKey)
	}
	pub, err := domain.X25519Public(cfg.StaticPrivate)
	if err != nil {
		return nil, err
	}
	cs := cipherSuite()
	nc := noise.Config{
		CipherSuite:   cs,
		Pattern:       noise.HandshakeXX,
		Initiator:     initiator,
		StaticKeypair: noise.DHKey{Private: append([]byte(nil), cfg.StaticPrivate...), Public: pub},
		Random:        cfg.Random,
	}
	hs, err := noise.NewHandshakeState(nc)
	if err != nil {
		return nil, domain.Err(domain.CodeInvalidKey)
	}
	return hs, nil
}

func writeHandshakeMessage(conn net.Conn, msg []byte) error {
	if len(msg) > 65535 {
		return ErrFrameTooLarge
	}
	var hdr [2]byte
	binary.BigEndian.PutUint16(hdr[:], uint16(len(msg)))
	if err := writeFull(conn, hdr[:]); err != nil {
		return err
	}
	return writeFull(conn, msg)
}

func readHandshakeMessage(conn net.Conn) ([]byte, error) {
	var hdr [2]byte
	if _, err := io.ReadFull(conn, hdr[:]); err != nil {
		return nil, err
	}
	n := int(binary.BigEndian.Uint16(hdr[:]))
	if n > 4096 {
		return nil, protocolErr("handshake message too large")
	}
	buf := make([]byte, n)
	if _, err := io.ReadFull(conn, buf); err != nil {
		return nil, err
	}
	return buf, nil
}

func handshakeContext(ctx context.Context, conn net.Conn) (stop func(), err error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	stopFn := context.AfterFunc(ctx, func() { _ = conn.Close() })
	if deadline, ok := ctx.Deadline(); ok {
		_ = conn.SetDeadline(deadline)
	}
	return func() {
		stopFn()
		_ = conn.SetDeadline(time.Time{})
	}, nil
}

// ClientHandshake performs the Noise XX initiator handshake over conn and
// returns a NoiseConn with the pinned peer static key verified.
func ClientHandshake(ctx context.Context, conn net.Conn, cfg HandshakeConfig) (*NoiseConn, error) {
	if len(cfg.PeerStatic) != 32 {
		return nil, domain.Err(domain.CodeInvalidKey)
	}
	hs, err := newHandshake(cfg, true)
	if err != nil {
		return nil, err
	}
	stop, err := handshakeContext(ctx, conn)
	if err != nil {
		return nil, err
	}
	defer stop()
	msg0, _, _, err := hs.WriteMessage(nil, nil)
	if err != nil {
		_ = conn.Close()
		return nil, domain.Err(domain.CodeInvalidSignature)
	}
	if err := writeHandshakeMessage(conn, msg0); err != nil {
		_ = conn.Close()
		return nil, err
	}
	msg1, err := readHandshakeMessage(conn)
	if err != nil {
		_ = conn.Close()
		return nil, err
	}
	if _, _, _, err := hs.ReadMessage(nil, msg1); err != nil {
		_ = conn.Close()
		return nil, domain.Err(domain.CodeInvalidSignature)
	}
	msg2, cs1, cs2, err := hs.WriteMessage(nil, nil)
	if err != nil {
		_ = conn.Close()
		return nil, domain.Err(domain.CodeInvalidSignature)
	}
	if err := writeHandshakeMessage(conn, msg2); err != nil {
		_ = conn.Close()
		return nil, err
	}
	peer := hs.PeerStatic()
	if len(peer) != 32 || !bytes.Equal(peer, cfg.PeerStatic) {
		_ = conn.Close()
		return nil, domain.Err(domain.CodeInvalidSignature)
	}
	binding := append([]byte(nil), hs.ChannelBinding()...)
	nc := newNoiseConn(conn, cs1, cs2, binding, peer, noiseRoleClient)
	return nc, nil
}

// ServerHandshake performs the Noise XX responder handshake over conn.
func ServerHandshake(ctx context.Context, conn net.Conn, cfg HandshakeConfig) (*NoiseConn, error) {
	hs, err := newHandshake(cfg, false)
	if err != nil {
		return nil, err
	}
	stop, err := handshakeContext(ctx, conn)
	if err != nil {
		return nil, err
	}
	defer stop()
	msg0, err := readHandshakeMessage(conn)
	if err != nil {
		_ = conn.Close()
		return nil, err
	}
	if _, _, _, err := hs.ReadMessage(nil, msg0); err != nil {
		_ = conn.Close()
		return nil, domain.Err(domain.CodeInvalidSignature)
	}
	msg1, _, _, err := hs.WriteMessage(nil, nil)
	if err != nil {
		_ = conn.Close()
		return nil, domain.Err(domain.CodeInvalidSignature)
	}
	if err := writeHandshakeMessage(conn, msg1); err != nil {
		_ = conn.Close()
		return nil, err
	}
	msg2, err := readHandshakeMessage(conn)
	if err != nil {
		_ = conn.Close()
		return nil, err
	}
	if _, cs1, cs2, err := hs.ReadMessage(nil, msg2); err != nil {
		_ = conn.Close()
		return nil, domain.Err(domain.CodeInvalidSignature)
	} else {
		// Responder receives with cs1 and sends with cs2.
		peer := append([]byte(nil), hs.PeerStatic()...)
		binding := append([]byte(nil), hs.ChannelBinding()...)
		nc := newNoiseConn(conn, cs2, cs1, binding, peer, noiseRoleServer)
		return nc, nil
	}
}

type noiseRole int

const (
	noiseRoleClient noiseRole = iota
	noiseRoleServer
)

type NoiseConn struct {
	conn       net.Conn
	send       *noise.CipherState
	recv       *noise.CipherState
	binding    []byte
	peerStatic []byte
	role       noiseRole

	sendMu sync.Mutex

	deadlineMu    sync.Mutex
	readDeadline  time.Time
	writeDeadline time.Time

	mu         sync.Mutex
	readBuf    bytes.Buffer
	readNotify chan struct{}
	readErr    error

	controlCh  chan ControlFrame
	authorized atomic.Bool

	closeOnce sync.Once
	done      chan struct{}
}

func newNoiseConn(conn net.Conn, send, recv *noise.CipherState, binding, peerStatic []byte, role noiseRole) *NoiseConn {
	c := &NoiseConn{
		conn:       conn,
		send:       send,
		recv:       recv,
		binding:    binding,
		peerStatic: peerStatic,
		role:       role,
		readNotify: make(chan struct{}),
		controlCh:  make(chan ControlFrame, MaxControlQueue),
		done:       make(chan struct{}),
	}
	go c.readLoop()
	return c
}

func (c *NoiseConn) Binding() []byte              { return append([]byte(nil), c.binding...) }
func (c *NoiseConn) PeerStatic() []byte           { return append([]byte(nil), c.peerStatic...) }
func (c *NoiseConn) Control() <-chan ControlFrame { return c.controlCh }
func (c *NoiseConn) Done() <-chan struct{}        { return c.done }
func (c *NoiseConn) Authorized() bool             { return c.authorized.Load() }
func (c *NoiseConn) SetAuthorized(v bool)         { c.authorized.Store(v) }
func (c *NoiseConn) LocalAddr() net.Addr          { return c.conn.LocalAddr() }
func (c *NoiseConn) RemoteAddr() net.Addr         { return c.conn.RemoteAddr() }

func (c *NoiseConn) wakeReadLocked() {
	close(c.readNotify)
	c.readNotify = make(chan struct{})
}

func (c *NoiseConn) fail(err error) {
	c.closeOnce.Do(func() {
		c.mu.Lock()
		if c.readErr == nil {
			c.readErr = err
		}
		c.wakeReadLocked()
		c.mu.Unlock()
		_ = c.conn.Close()
		close(c.done)
	})
}

func (c *NoiseConn) Close() error {
	c.fail(net.ErrClosed)
	return nil
}

func (c *NoiseConn) SetDeadline(t time.Time) error {
	_ = c.SetReadDeadline(t)
	_ = c.SetWriteDeadline(t)
	return nil
}

func (c *NoiseConn) SetReadDeadline(t time.Time) error {
	c.mu.Lock()
	c.deadlineMu.Lock()
	c.readDeadline = t
	c.deadlineMu.Unlock()
	c.wakeReadLocked()
	c.mu.Unlock()
	return nil
}

func (c *NoiseConn) SetWriteDeadline(t time.Time) error {
	c.deadlineMu.Lock()
	c.writeDeadline = t
	c.deadlineMu.Unlock()
	return nil
}

func (c *NoiseConn) getReadDeadline() time.Time {
	c.deadlineMu.Lock()
	defer c.deadlineMu.Unlock()
	return c.readDeadline
}

func (c *NoiseConn) getWriteDeadline() time.Time {
	c.deadlineMu.Lock()
	defer c.deadlineMu.Unlock()
	return c.writeDeadline
}

type timeoutError struct{}

func (timeoutError) Error() string   { return "i/o timeout" }
func (timeoutError) Timeout() bool   { return true }
func (timeoutError) Temporary() bool { return true }

func (c *NoiseConn) Read(p []byte) (int, error) {
	if len(p) == 0 {
		return 0, nil
	}
	for {
		c.mu.Lock()
		if c.readBuf.Len() > 0 {
			n, _ := c.readBuf.Read(p)
			c.mu.Unlock()
			return n, nil
		}
		if c.readErr != nil {
			err := c.readErr
			c.mu.Unlock()
			return 0, err
		}
		notify := c.readNotify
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

func stopTimer(t *time.Timer) {
	if !t.Stop() {
		select {
		case <-t.C:
		default:
		}
	}
}

func (c *NoiseConn) Write(p []byte) (int, error) {
	if len(p) == 0 {
		return 0, nil
	}
	total := 0
	for len(p) > 0 {
		n := len(p)
		if n > MaxAppPayload {
			n = MaxAppPayload
		}
		if err := c.writeFrame(FrameTypeApp, p[:n]); err != nil {
			return total, err
		}
		total += n
		p = p[n:]
	}
	return total, nil
}

func (c *NoiseConn) SendControl(typ byte, payload []byte) error {
	if typ != FrameTypeAuth && typ != FrameTypeAuthOK && typ != FrameTypeAuthError {
		return protocolErr("invalid control type")
	}
	return c.writeFrame(typ, payload)
}

func (c *NoiseConn) writeFrame(typ byte, payload []byte) error {
	if 1+len(payload) > MaxPlaintextFrame {
		return ErrFrameTooLarge
	}
	plain := make([]byte, 1+len(payload))
	plain[0] = typ
	copy(plain[1:], payload)
	c.sendMu.Lock()
	defer c.sendMu.Unlock()
	select {
	case <-c.done:
		return net.ErrClosed
	default:
	}
	if c.send.Nonce() > noise.MaxNonce {
		c.fail(ErrNonceExhausted)
		return ErrNonceExhausted
	}
	ct, err := c.send.Encrypt(nil, nil, plain)
	if err != nil {
		c.fail(ErrNonceExhausted)
		return ErrNonceExhausted
	}
	if len(ct) < MinCiphertextLength || len(ct) > MaxCiphertextLength {
		c.fail(protocolErr("ciphertext length out of range"))
		return ErrFrameTooLarge
	}
	var hdr [4]byte
	binary.BigEndian.PutUint32(hdr[:], uint32(len(ct)))
	if wd := c.getWriteDeadline(); !wd.IsZero() {
		_ = c.conn.SetWriteDeadline(wd)
	} else {
		_ = c.conn.SetWriteDeadline(time.Time{})
	}
	if err := writeFull(c.conn, hdr[:]); err != nil {
		c.fail(err)
		return err
	}
	if err := writeFull(c.conn, ct); err != nil {
		c.fail(err)
		return err
	}
	return nil
}

func writeFull(w io.Writer, b []byte) error {
	for len(b) > 0 {
		n, err := w.Write(b)
		if err != nil {
			return err
		}
		if n <= 0 {
			return io.ErrShortWrite
		}
		b = b[n:]
	}
	return nil
}

func (c *NoiseConn) readLoop() {
	for {
		var hdr [4]byte
		if _, err := io.ReadFull(c.conn, hdr[:]); err != nil {
			c.fail(err)
			return
		}
		l := int(binary.BigEndian.Uint32(hdr[:]))
		if l < MinCiphertextLength || l > MaxCiphertextLength {
			c.fail(protocolErr("invalid ciphertext length"))
			return
		}
		ct := make([]byte, l)
		if _, err := io.ReadFull(c.conn, ct); err != nil {
			c.fail(err)
			return
		}
		if c.recv.Nonce() > noise.MaxNonce {
			c.fail(ErrNonceExhausted)
			return
		}
		plain, err := c.recv.Decrypt(nil, nil, ct)
		if err != nil {
			if errors.Is(err, noise.ErrMaxNonce) {
				c.fail(ErrNonceExhausted)
			} else {
				c.fail(protocolErr("decrypt failed"))
			}
			return
		}
		if len(plain) < 1 || len(plain) > MaxPlaintextFrame {
			c.fail(protocolErr("plaintext length out of range"))
			return
		}
		typ := plain[0]
		payload := plain[1:]
		switch typ {
		case FrameTypeApp:
			if !c.authorized.Load() {
				c.fail(protocolErr("app frame before authorization"))
				return
			}
			c.mu.Lock()
			if c.readBuf.Len()+len(payload) > MaxReadBuffer {
				c.mu.Unlock()
				c.fail(protocolErr("read buffer overflow"))
				return
			}
			_, _ = c.readBuf.Write(payload)
			c.wakeReadLocked()
			c.mu.Unlock()
		case FrameTypeAuth:
			if c.role != noiseRoleServer {
				c.fail(protocolErr("unexpected auth frame"))
				return
			}
			if len(payload) == 0 || len(payload) > MaxAuthFramePayload {
				c.fail(protocolErr("invalid auth frame length"))
				return
			}
			if !c.dispatchControl(ControlFrame{Type: typ, Payload: append([]byte(nil), payload...)}) {
				return
			}
		case FrameTypeAuthOK:
			if c.role != noiseRoleClient || len(payload) != 0 {
				c.fail(protocolErr("invalid auth ok frame"))
				return
			}
			// Mark authorized in frame order so an immediately following app
			// frame (for example HTTP/2 server settings) is accepted.
			c.SetAuthorized(true)
			if !c.dispatchControl(ControlFrame{Type: typ}) {
				return
			}
		case FrameTypeAuthError:
			if c.role != noiseRoleClient {
				c.fail(protocolErr("unexpected auth error frame"))
				return
			}
			code, err := DecodeAuthError(payload)
			if err != nil {
				c.fail(protocolErr("malformed auth error frame"))
				return
			}
			if !c.dispatchControl(ControlFrame{Type: typ, Payload: []byte(code)}) {
				return
			}
		default:
			c.fail(protocolErr("unknown frame type"))
			return
		}
	}
}

func (c *NoiseConn) dispatchControl(frame ControlFrame) bool {
	select {
	case c.controlCh <- frame:
		return true
	default:
		c.fail(protocolErr("control queue overflow"))
		return false
	}
}

func EncodeAuthError(code string) ([]byte, error) {
	if code == "" || len(code) > MaxAuthErrorCodeLen || !utf8.ValidString(code) {
		return nil, domain.Err(domain.CodeInvalidPayload)
	}
	out := make([]byte, 2+len(code))
	binary.BigEndian.PutUint16(out[:2], uint16(len(code)))
	copy(out[2:], code)
	return out, nil
}

func DecodeAuthError(payload []byte) (string, error) {
	if len(payload) < 2 {
		return "", fmt.Errorf("short auth error frame")
	}
	n := int(binary.BigEndian.Uint16(payload[:2]))
	if n == 0 || n > MaxAuthErrorCodeLen || len(payload) != 2+n {
		return "", fmt.Errorf("invalid auth error frame length")
	}
	code := string(payload[2:])
	if !utf8.ValidString(code) {
		return "", fmt.Errorf("invalid auth error code encoding")
	}
	return code, nil
}

func authErrorFromErr(err error) string {
	if de, ok := domain.AsError(err); ok && de.Code != "" {
		return de.Code
	}
	return domain.CodeInternal
}
