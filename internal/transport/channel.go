package transport

import (
	"bytes"
	"context"
	"crypto/ed25519"
	"crypto/rand"
	"encoding/base64"
	"errors"
	"sync"
	"time"

	"github.com/lemonade-app/lemonade/internal/domain"
)

const (
	defaultCredentialTTL = 5 * time.Minute
	defaultAuthTimeout   = 10 * time.Second
	defaultRecheckPeriod = 50 * time.Millisecond
)

type ChannelAuthorizer interface {
	AuthorizeChannel(ctx context.Context, auth domain.TransportAuth, remoteStatic []byte) (int64, error)
	RecheckChannel(ctx context.Context, auth domain.TransportAuth, remoteStatic []byte, nowMillis int64) error
}

type DeviceCredentials struct {
	DeviceID       string
	Ed25519Private []byte
	X25519Private  []byte
	CredentialTTL  time.Duration
	RenewBefore    time.Duration
}

type ChannelServerOptions struct {
	AuthTimeout     time.Duration
	RecheckInterval time.Duration
	Clock           domain.Clock
}

type ChannelServer struct {
	conn       *NoiseConn
	authz      ChannelAuthorizer
	opts       ChannelServerOptions
	peerStatic []byte

	mu        sync.Mutex
	auth      domain.TransportAuth
	expiresAt int64
}

func NewChannelServer(conn *NoiseConn, authz ChannelAuthorizer, opts ChannelServerOptions) *ChannelServer {
	if opts.AuthTimeout <= 0 {
		opts.AuthTimeout = defaultAuthTimeout
	}
	if opts.RecheckInterval <= 0 {
		opts.RecheckInterval = defaultRecheckPeriod
	}
	return &ChannelServer{conn: conn, authz: authz, opts: opts, peerStatic: conn.PeerStatic()}
}

func (s *ChannelServer) nowMillis() int64 {
	if s.opts.Clock != nil {
		return domain.NowMillis(s.opts.Clock)
	}
	return time.Now().UnixMilli()
}

func (s *ChannelServer) reject(code string) {
	payload, err := EncodeAuthError(code)
	if err == nil {
		_ = s.conn.SendControl(FrameTypeAuthError, payload)
	}
	_ = s.conn.Close()
}

// Authenticate waits for the initial authorization frame and confirms it with
// type 0x02. It only returns nil after the connection is marked authorized.
func (s *ChannelServer) Authenticate(ctx context.Context) error {
	waitCtx := ctx
	var cancel context.CancelFunc
	if s.opts.AuthTimeout > 0 {
		waitCtx, cancel = context.WithTimeout(ctx, s.opts.AuthTimeout)
		defer cancel()
	}
	select {
	case <-s.conn.Done():
		return netClosedErr()
	case <-waitCtx.Done():
		s.reject(domain.CodeUnauthenticated)
		return domain.Err(domain.CodeUnauthenticated)
	case frame := <-s.conn.Control():
		if frame.Type != FrameTypeAuth {
			s.reject(domain.CodeInvalidPayload)
			return domain.Err(domain.CodeInvalidPayload)
		}
		auth, err := s.verifyFrame(frame.Payload)
		if err != nil {
			s.reject(errorCode(err))
			return err
		}
		expiresAt, err := s.authz.AuthorizeChannel(waitCtx, auth, s.peerStatic)
		if err != nil {
			s.reject(errorCode(err))
			return err
		}
		s.mu.Lock()
		s.auth = auth
		s.expiresAt = expiresAt
		s.mu.Unlock()
		s.conn.SetAuthorized(true)
		if err := s.conn.SendControl(FrameTypeAuthOK, nil); err != nil {
			_ = s.conn.Close()
			return err
		}
		return nil
	}
}

func (s *ChannelServer) verifyFrame(payload []byte) (domain.TransportAuth, error) {
	auth, err := domain.DecodeTransportAuth(payload)
	if err != nil {
		return domain.TransportAuth{}, err
	}
	if !bytes.Equal(auth.ChannelBinding, s.conn.Binding()) {
		return domain.TransportAuth{}, domain.Err(domain.CodeInvalidSignature)
	}
	if len(auth.DeviceX25519Public) != 32 || !bytes.Equal(auth.DeviceX25519Public, s.peerStatic) {
		return domain.TransportAuth{}, domain.Err(domain.CodeInvalidSignature)
	}
	return *auth, nil
}

// Run handles credential renewals and periodic revocation/expiry checks. It
// closes the connection when revalidation fails or the context is cancelled.
func (s *ChannelServer) Run(ctx context.Context) error {
	ticker := time.NewTicker(s.opts.RecheckInterval)
	defer ticker.Stop()
	for {
		select {
		case <-ctx.Done():
			_ = s.conn.Close()
			return ctx.Err()
		case <-s.conn.Done():
			return nil
		case frame := <-s.conn.Control():
			if frame.Type != FrameTypeAuth {
				_ = s.conn.Close()
				return protocolErr("unexpected control frame")
			}
			auth, err := s.verifyFrame(frame.Payload)
			if err != nil {
				s.reject(errorCode(err))
				return err
			}
			s.mu.Lock()
			prevDevice := s.auth.DeviceID
			s.mu.Unlock()
			if prevDevice != "" && auth.DeviceID != prevDevice {
				s.reject(domain.CodeInvalidSignature)
				return domain.Err(domain.CodeInvalidSignature)
			}
			expiresAt, err := s.authz.AuthorizeChannel(ctx, auth, s.peerStatic)
			if err != nil {
				s.reject(errorCode(err))
				return err
			}
			s.mu.Lock()
			s.auth = auth
			s.expiresAt = expiresAt
			s.mu.Unlock()
			if err := s.conn.SendControl(FrameTypeAuthOK, nil); err != nil {
				_ = s.conn.Close()
				return err
			}
		case <-ticker.C:
			s.mu.Lock()
			auth := s.auth
			s.mu.Unlock()
			now := s.nowMillis()
			if err := s.authz.RecheckChannel(ctx, auth, s.peerStatic, now); err != nil {
				s.reject(errorCode(err))
				return err
			}
		}
	}
}

func (s *ChannelServer) CurrentAuth() domain.TransportAuth {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.auth
}

func (s *ChannelServer) ExpiresAt() int64 {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.expiresAt
}

type ChannelClientOptions struct {
	SpaceID     string
	NodeID      string
	Device      DeviceCredentials
	Clock       domain.Clock
	AuthTimeout time.Duration
}

type ChannelClient struct {
	conn        *NoiseConn
	opts        ChannelClientOptions
	deviceXPub  []byte
	ttl         time.Duration
	renewBefore time.Duration
	clock       domain.Clock

	mu        sync.Mutex
	auth      domain.TransportAuth
	expiresAt int64

	stopOnce sync.Once
	stopCh   chan struct{}
	loopDone chan struct{}
}

func (c *ChannelClient) nowMillis() int64 {
	if c.clock != nil {
		return domain.NowMillis(c.clock)
	}
	return time.Now().UnixMilli()
}

func (c *ChannelClient) buildAuth(now int64) (domain.TransportAuth, []byte, error) {
	nonceRaw := make([]byte, 16)
	if _, err := rand.Read(nonceRaw); err != nil {
		return domain.TransportAuth{}, nil, domain.Err(domain.CodeInternal)
	}
	auth := domain.TransportAuth{
		SchemaVersion:      1,
		SpaceID:            c.opts.SpaceID,
		NodeID:             c.opts.NodeID,
		DeviceID:           c.opts.Device.DeviceID,
		DeviceX25519Public: append([]byte(nil), c.deviceXPub...),
		NodeX25519Public:   c.conn.PeerStatic(),
		ChannelBinding:     c.conn.Binding(),
		Nonce:              base64.RawURLEncoding.EncodeToString(nonceRaw),
		IssuedAt:           now,
		ExpiresAt:          now + c.ttl.Milliseconds(),
	}
	if err := domain.SignTransportAuth(ed25519.PrivateKey(c.opts.Device.Ed25519Private), &auth); err != nil {
		return domain.TransportAuth{}, nil, err
	}
	payload, err := domain.EncodeTransportAuth(auth)
	if err != nil {
		return domain.TransportAuth{}, nil, err
	}
	return auth, payload, nil
}

// AuthenticateChannel performs initial channel authorization on an established
// Noise connection and starts renewal and expiry maintenance.
func AuthenticateChannel(ctx context.Context, conn *NoiseConn, opts ChannelClientOptions) (*ChannelClient, error) {
	if opts.Device.DeviceID == "" || len(opts.Device.Ed25519Private) != ed25519.PrivateKeySize || len(opts.Device.X25519Private) != 32 {
		return nil, domain.Err(domain.CodeInvalidKey)
	}
	xpub, err := domain.X25519Public(opts.Device.X25519Private)
	if err != nil {
		return nil, err
	}
	ttl := opts.Device.CredentialTTL
	if ttl <= 0 {
		ttl = defaultCredentialTTL
	}
	if ttl > domain.TransportAuthTTLMax {
		return nil, domain.Err(domain.CodeInvalidPayload)
	}
	renewBefore := opts.Device.RenewBefore
	if renewBefore <= 0 {
		renewBefore = ttl / 3
		if renewBefore > time.Minute {
			renewBefore = time.Minute
		}
		if renewBefore < 10*time.Millisecond {
			renewBefore = ttl / 4
		}
	}
	if renewBefore >= ttl {
		renewBefore = ttl / 2
	}
	clock := opts.Clock
	cc := &ChannelClient{
		conn:        conn,
		opts:        opts,
		deviceXPub:  xpub,
		ttl:         ttl,
		renewBefore: renewBefore,
		clock:       clock,
		stopCh:      make(chan struct{}),
		loopDone:    make(chan struct{}),
	}
	auth, payload, err := cc.buildAuth(cc.nowMillis())
	if err != nil {
		_ = conn.Close()
		return nil, err
	}
	if err := conn.SendControl(FrameTypeAuth, payload); err != nil {
		_ = conn.Close()
		return nil, err
	}
	timeout := opts.AuthTimeout
	if timeout <= 0 {
		timeout = defaultAuthTimeout
	}
	timer := time.NewTimer(timeout)
	defer timer.Stop()
	select {
	case <-ctx.Done():
		_ = conn.Close()
		return nil, ctx.Err()
	case <-timer.C:
		_ = conn.Close()
		return nil, domain.Err(domain.CodeUnauthenticated)
	case <-conn.Done():
		return nil, netClosedErr()
	case frame := <-conn.Control():
		if frame.Type == FrameTypeAuthError {
			_ = conn.Close()
			return nil, domain.Err(string(frame.Payload))
		}
		if frame.Type != FrameTypeAuthOK {
			_ = conn.Close()
			return nil, protocolErr("unexpected auth response")
		}
		cc.mu.Lock()
		cc.auth = auth
		cc.expiresAt = auth.ExpiresAt
		cc.mu.Unlock()
		conn.SetAuthorized(true)
		go cc.loop()
		return cc, nil
	}
}

func (c *ChannelClient) loop() {
	defer close(c.loopDone)
	ticker := time.NewTicker(20 * time.Millisecond)
	defer ticker.Stop()
	renewing := false
	var renewDeadline time.Time
	for {
		select {
		case <-c.stopCh:
			return
		case <-c.conn.Done():
			return
		case frame := <-c.conn.Control():
			switch frame.Type {
			case FrameTypeAuthOK:
				renewing = false
				c.mu.Lock()
				c.expiresAt = c.auth.ExpiresAt
				c.mu.Unlock()
			case FrameTypeAuthError:
				_ = c.conn.Close()
				return
			default:
				_ = c.conn.Close()
				return
			}
		case <-ticker.C:
			now := c.nowMillis()
			c.mu.Lock()
			expiresAt := c.expiresAt
			c.mu.Unlock()
			if now >= expiresAt {
				_ = c.conn.Close()
				return
			}
			if renewing && time.Now().After(renewDeadline) {
				_ = c.conn.Close()
				return
			}
			if !renewing && expiresAt-now <= c.renewBefore.Milliseconds() {
				auth, payload, err := c.buildAuth(now)
				if err != nil {
					_ = c.conn.Close()
					return
				}
				if err := c.conn.SendControl(FrameTypeAuth, payload); err != nil {
					_ = c.conn.Close()
					return
				}
				c.mu.Lock()
				c.auth = auth
				c.mu.Unlock()
				renewing = true
				renewDeadline = time.Now().Add(defaultAuthTimeout)
			}
		}
	}
}

func (c *ChannelClient) Close() error {
	c.stopOnce.Do(func() { close(c.stopCh) })
	return c.conn.Close()
}

func (c *ChannelClient) CurrentAuth() domain.TransportAuth {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.auth
}

func (c *ChannelClient) ExpiresAt() int64 {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.expiresAt
}

func (c *ChannelClient) Done() <-chan struct{} { return c.conn.Done() }

func netClosedErr() error {
	return errors.New("transport: connection closed")
}

func errorCode(err error) string {
	if de, ok := domain.AsError(err); ok && de.Code != "" {
		return de.Code
	}
	if errors.Is(err, context.DeadlineExceeded) || errors.Is(err, context.Canceled) {
		return domain.CodeUnauthenticated
	}
	return domain.CodeInternal
}
