package transport

import (
	"context"
	"crypto/ed25519"
	"crypto/rand"
	"crypto/tls"
	"crypto/x509"
	"crypto/x509/pkix"
	"errors"
	"math/big"
	"net"
	"net/http"
	"strconv"
	"strings"
	"sync"
	"time"

	"golang.org/x/net/http2"

	"github.com/lemonade-app/lemonade/internal/domain"
)

// ValidateDirectListenAddress rejects wildcard and unspecified listen hosts.
func ValidateDirectListenAddress(addr string) error {
	host, port, err := net.SplitHostPort(addr)
	if err != nil || host == "" || port == "" {
		return domain.Err(domain.CodeInvalidPayload)
	}
	if host == "*" || strings.ContainsAny(host, " \t\r\n") {
		return domain.Err(domain.CodeInvalidPayload)
	}
	if ip := net.ParseIP(strings.Trim(host, "[]")); ip != nil && ip.IsUnspecified() {
		return domain.Err(domain.CodeInvalidPayload)
	}
	if strings.HasPrefix(port, "+") || strings.HasPrefix(port, "-") {
		return domain.Err(domain.CodeInvalidPayload)
	}
	n, err := strconv.ParseUint(port, 10, 16)
	if err != nil || n == 0 {
		return domain.Err(domain.CodeInvalidPayload)
	}
	return nil
}

// GenerateSelfSignedCertificate creates a short-lived TLS 1.3 certificate for
// a direct listener. Authentication is provided by the inner Noise layer.
func GenerateSelfSignedCertificate() (tls.Certificate, error) {
	_, key, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		return tls.Certificate{}, err
	}
	serial, err := rand.Int(rand.Reader, new(big.Int).Lsh(big.NewInt(1), 128))
	if err != nil {
		return tls.Certificate{}, err
	}
	now := time.Now()
	tmpl := &x509.Certificate{
		SerialNumber: serial,
		Subject:      pkix.Name{CommonName: "lemonade-node"},
		NotBefore:    now.Add(-time.Hour),
		NotAfter:     now.Add(24 * time.Hour),
		KeyUsage:     x509.KeyUsageDigitalSignature | x509.KeyUsageKeyEncipherment,
		ExtKeyUsage:  []x509.ExtKeyUsage{x509.ExtKeyUsageServerAuth},
		DNSNames:     []string{"localhost"},
		IPAddresses:  []net.IP{net.ParseIP("127.0.0.1"), net.ParseIP("::1")},
	}
	der, err := x509.CreateCertificate(rand.Reader, tmpl, tmpl, key.Public(), key)
	if err != nil {
		return tls.Certificate{}, err
	}
	return tls.Certificate{Certificate: [][]byte{der}, PrivateKey: key}, nil
}

type DirectServerConfig struct {
	ListenAddr    string
	StaticPrivate []byte
	Handler       http.Handler
	Authorizer    ChannelAuthorizer
	TLSConfig     *tls.Config
	Clock         domain.Clock
	OnError       func(error)
}

type DirectServer struct {
	cfg       DirectServerConfig
	ln        net.Listener
	tlsConfig *tls.Config

	ctx       context.Context
	cancel    context.CancelFunc
	wg        sync.WaitGroup
	mu        sync.Mutex
	conns     map[net.Conn]struct{}
	closeOnce sync.Once
}

// ListenTCP opens a TCP listener for explicit direct or relay listeners.
func ListenTCP(addr string) (net.Listener, error) {
	return net.Listen("tcp", addr)
}

func StartDirectServer(ctx context.Context, cfg DirectServerConfig) (*DirectServer, error) {
	if err := ValidateDirectListenAddress(cfg.ListenAddr); err != nil {
		return nil, err
	}
	if len(cfg.StaticPrivate) != 32 || cfg.Handler == nil || cfg.Authorizer == nil {
		return nil, domain.Err(domain.CodeInvalidPayload)
	}
	tlsCfg := cfg.TLSConfig
	if tlsCfg == nil {
		cert, err := GenerateSelfSignedCertificate()
		if err != nil {
			return nil, domain.Err(domain.CodeInternal)
		}
		tlsCfg = &tls.Config{Certificates: []tls.Certificate{cert}, MinVersion: tls.VersionTLS13}
	} else {
		tlsCfg = tlsCfg.Clone()
		if tlsCfg.MinVersion < tls.VersionTLS13 {
			tlsCfg.MinVersion = tls.VersionTLS13
		}
	}
	ln, err := net.Listen("tcp", cfg.ListenAddr)
	if err != nil {
		return nil, err
	}
	sctx, cancel := context.WithCancel(ctx)
	s := &DirectServer{cfg: cfg, ln: ln, tlsConfig: tlsCfg, ctx: sctx, cancel: cancel, conns: map[net.Conn]struct{}{}}
	s.wg.Add(1)
	go s.acceptLoop()
	return s, nil
}

func (s *DirectServer) Addr() net.Addr { return s.ln.Addr() }

func (s *DirectServer) acceptLoop() {
	defer s.wg.Done()
	for {
		raw, err := s.ln.Accept()
		if err != nil {
			select {
			case <-s.ctx.Done():
				return
			default:
			}
			if ne, ok := err.(net.Error); ok && ne.Temporary() {
				continue
			}
			return
		}
		s.wg.Add(1)
		go func() {
			defer s.wg.Done()
			s.handleConn(raw)
		}()
	}
}

func (s *DirectServer) track(c net.Conn) func() {
	s.mu.Lock()
	s.conns[c] = struct{}{}
	s.mu.Unlock()
	return func() {
		s.mu.Lock()
		delete(s.conns, c)
		s.mu.Unlock()
	}
}

func (s *DirectServer) handleConn(raw net.Conn) {
	untrack := s.track(raw)
	defer untrack()
	defer raw.Close()
	tlsConn := tls.Server(raw, s.tlsConfig)
	hsCtx, cancel := context.WithTimeout(s.ctx, 10*time.Second)
	err := tlsConn.HandshakeContext(hsCtx)
	cancel()
	if err != nil {
		if s.cfg.OnError != nil {
			s.cfg.OnError(err)
		}
		return
	}
	noiseConn, err := ServerHandshake(s.ctx, tlsConn, HandshakeConfig{StaticPrivate: s.cfg.StaticPrivate})
	if err != nil {
		if s.cfg.OnError != nil {
			s.cfg.OnError(err)
		}
		return
	}
	defer noiseConn.Close()
	s.track(noiseConn)
	defer func() {
		s.mu.Lock()
		delete(s.conns, noiseConn)
		s.mu.Unlock()
	}()
	cs := NewChannelServer(noiseConn, s.cfg.Authorizer, ChannelServerOptions{Clock: s.cfg.Clock})
	if err := cs.Authenticate(s.ctx); err != nil {
		if s.cfg.OnError != nil {
			s.cfg.OnError(err)
		}
		return
	}
	runCtx, runCancel := context.WithCancel(s.ctx)
	defer runCancel()
	go func() {
		_ = cs.Run(runCtx)
		runCancel()
		_ = noiseConn.Close()
	}()
	h2s := &http2.Server{IdleTimeout: 5 * time.Minute, ReadIdleTimeout: 15 * time.Second, PingTimeout: 15 * time.Second}
	h2s.ServeConn(noiseConn, &http2.ServeConnOpts{Handler: s.cfg.Handler, Context: runCtx})
}

func (s *DirectServer) Close() error {
	s.closeOnce.Do(func() {
		s.cancel()
		_ = s.ln.Close()
		s.mu.Lock()
		for c := range s.conns {
			_ = c.Close()
		}
		s.mu.Unlock()
	})
	s.wg.Wait()
	return nil
}

type DirectDialConfig struct {
	Address          string
	SpaceID          string
	NodeID           string
	NodeX25519Public []byte
	Device           DeviceCredentials
	Clock            domain.Clock
	TLSConfig        *tls.Config
	Timeout          time.Duration
	AuthTimeout      time.Duration
	HTTP2PingTimeout time.Duration
}

type DirectClient struct {
	raw        net.Conn
	Noise      *NoiseConn
	Channel    *ChannelClient
	h2cc       *http2.ClientConn
	httpClient *http.Client
	closeOnce  sync.Once
}

func DialDirect(ctx context.Context, cfg DirectDialConfig) (*DirectClient, error) {
	if cfg.Address == "" || len(cfg.NodeX25519Public) != 32 {
		return nil, domain.Err(domain.CodeInvalidPayload)
	}
	tlsCfg := cfg.TLSConfig
	if tlsCfg == nil {
		tlsCfg = &tls.Config{MinVersion: tls.VersionTLS13, InsecureSkipVerify: true} // #nosec G402 -- node identity is pinned by the inner Noise static key
	} else {
		tlsCfg = tlsCfg.Clone()
		if tlsCfg.MinVersion < tls.VersionTLS13 {
			tlsCfg.MinVersion = tls.VersionTLS13
		}
	}
	timeout := cfg.Timeout
	if timeout <= 0 {
		timeout = 3 * time.Second
	}
	dialCtx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()
	var d net.Dialer
	raw, err := d.DialContext(dialCtx, "tcp", cfg.Address)
	if err != nil {
		return nil, domain.Err(domain.CodePathUnavailable)
	}
	tlsConn := tls.Client(raw, tlsCfg)
	if err := tlsConn.HandshakeContext(dialCtx); err != nil {
		_ = raw.Close()
		return nil, domain.Err(domain.CodePathUnavailable)
	}
	noiseConn, err := ClientHandshake(dialCtx, tlsConn, HandshakeConfig{StaticPrivate: cfg.Device.X25519Private, PeerStatic: cfg.NodeX25519Public})
	if err != nil {
		_ = tlsConn.Close()
		return nil, err
	}
	cc, err := AuthenticateChannel(dialCtx, noiseConn, ChannelClientOptions{
		SpaceID: cfg.SpaceID, NodeID: cfg.NodeID, Device: cfg.Device, Clock: cfg.Clock, AuthTimeout: cfg.AuthTimeout,
	})
	if err != nil {
		_ = noiseConn.Close()
		return nil, err
	}
	return newClientFromNoise(noiseConn, tlsConn, cc, cfg.HTTP2PingTimeout)
}

func newClientFromNoise(noiseConn *NoiseConn, raw net.Conn, cc *ChannelClient, pingTimeout time.Duration) (*DirectClient, error) {
	if pingTimeout <= 0 {
		pingTimeout = 5 * time.Second
	}
	tr := &http2.Transport{
		AllowHTTP:       true,
		ReadIdleTimeout: 15 * time.Second,
		PingTimeout:     pingTimeout,
	}
	h2cc, err := tr.NewClientConn(noiseConn)
	if err != nil {
		_ = noiseConn.Close()
		return nil, domain.Err(domain.CodePathUnavailable)
	}
	return &DirectClient{raw: raw, Noise: noiseConn, Channel: cc, h2cc: h2cc, httpClient: &http.Client{Transport: h2cc}}, nil
}

// ClientConn is the transport-independent encrypted client connection used by
// direct and relay paths.
type ClientConn = DirectClient

func (c *DirectClient) HTTPClient() *http.Client { return c.httpClient }

func (c *DirectClient) Ping(ctx context.Context) error {
	if c.h2cc == nil {
		return errors.New("transport: no http2 connection")
	}
	return c.h2cc.Ping(ctx)
}

func (c *DirectClient) Close() error {
	c.closeOnce.Do(func() {
		if c.h2cc != nil {
			_ = c.h2cc.Close()
		}
		if c.Noise != nil {
			_ = c.Noise.Close()
		}
		if c.raw != nil {
			_ = c.raw.Close()
		}
	})
	return nil
}
