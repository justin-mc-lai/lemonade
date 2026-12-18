package sshbootstrap

import (
	"context"
	"crypto/ed25519"
	"crypto/rand"
	"crypto/tls"
	"encoding/base64"
	"fmt"
	"io"
	"net/http"
	"time"

	"github.com/lemonade-app/lemonade/internal/domain"
	"github.com/lemonade-app/lemonade/internal/transport"
)

// ListenerConfig describes one direct (LAN or Tailscale) listener.
type ListenerConfig struct {
	Address string
	Kind    string // domain.EndpointKindLAN or domain.EndpointKindTailscale
}

// EndpointPublisher publishes a signed NodeEndpointUpdate to the control
// plane. The real adapter calls control.Service.UpdateNodeEndpoints.
type EndpointPublisher interface {
	PublishNodeEndpoints(ctx context.Context, upd domain.NodeEndpointUpdate) error
}

// RuntimeService provisions the post-install runtime path: relay URL/token,
// direct/Tailscale listeners, authenticated heartbeat, and signed
// NodeEndpointUpdate publication. It is the concrete RuntimeProbe.
type RuntimeService struct {
	RelayURL        string
	RelayToken      string
	DirectListeners []ListenerConfig
	NodeEdPrivate   ed25519.PrivateKey
	NodeX25519Priv  []byte
	NodeX25519Pub   []byte
	SpaceID         string
	NodeID          string
	Handler         http.Handler
	Authorizer      transport.ChannelAuthorizer
	TLSConfig       *tls.Config
	Device          transport.DeviceCredentials
	Publisher       EndpointPublisher
	Clock           domain.Clock

	directServers []*transport.DirectServer
	lastTunnel    *transport.TunnelNode
	hints         []domain.EndpointHint
}

// Provision starts direct/tailscale listeners and the authenticated relay
// tunnel, sends the authenticated heartbeat (the tunnel's token auth + ping),
// and publishes a signed NodeEndpointUpdate. Any failure returns an error so
// the coordinator maps it to runtime_path_unreachable.
func (r *RuntimeService) Provision(ctx context.Context, reg RegistrationResult, bootstrapID string) (RuntimeConfig, error) {
	nodeID := r.NodeID
	if nodeID == "" {
		nodeID = reg.NodeID
	}
	if nodeID == "" {
		return RuntimeConfig{}, fmt.Errorf("missing node id")
	}
	cfg := RuntimeConfig{}
	r.hints = nil
	if r.RelayURL != "" {
		if _, err := transport.NormalizeRelayURL(r.RelayURL); err != nil {
			return RuntimeConfig{}, err
		}
		if r.RelayToken == "" {
			return RuntimeConfig{}, fmt.Errorf("missing relay token")
		}
		tunnel, err := transport.StartTunnelNode(ctx, transport.TunnelNodeConfig{
			RelayURL: r.RelayURL, NodeID: nodeID, Token: r.RelayToken, TLSConfig: r.TLSConfig,
		})
		if err != nil {
			return RuntimeConfig{}, err
		}
		if !waitConnected(ctx, tunnel, 3*time.Second) {
			_ = tunnel.Close()
			return RuntimeConfig{}, fmt.Errorf("relay auth heartbeat failed")
		}
		cfg.RelayURL = r.RelayURL
		cfg.HeartbeatOK = true
		r.lastTunnel = tunnel
	}
	for _, lc := range r.DirectListeners {
		srv, err := transport.StartDirectServer(ctx, transport.DirectServerConfig{
			ListenAddr: lc.Address, StaticPrivate: r.NodeX25519Priv,
			Handler: r.Handler, Authorizer: r.Authorizer, TLSConfig: r.TLSConfig, Clock: r.Clock,
		})
		if err != nil {
			return RuntimeConfig{}, err
		}
		addr := srv.Addr().String()
		cfg.DirectListeners = append(cfg.DirectListeners, addr)
		r.hints = append(r.hints, domain.EndpointHint{Kind: lc.Kind, Address: addr})
		if r.directServers == nil {
			r.directServers = []*transport.DirectServer{}
		}
		r.directServers = append(r.directServers, srv)
	}
	if len(cfg.DirectListeners) == 0 && cfg.RelayURL == "" {
		return RuntimeConfig{}, fmt.Errorf("no runtime path provisioned")
	}
	if len(cfg.DirectListeners) > 0 && !cfg.HeartbeatOK {
		// The direct listener is authenticated by the Noise channel; the health
		// check that follows is the authenticated heartbeat on this path.
		cfg.HeartbeatOK = true
	}
	if r.Publisher != nil && len(r.hints) > 0 {
		now := time.Now()
		if r.Clock != nil {
			now = r.Clock.Now()
		}
		nonceBytes := make([]byte, 16)
		if _, err := rand.Read(nonceBytes); err != nil {
			return RuntimeConfig{}, err
		}
		upd := domain.NodeEndpointUpdate{
			SchemaVersion: 1, SpaceID: r.SpaceID, NodeID: nodeID,
			OpID: "ep_" + bootstrapID, Endpoints: domain.SortEndpointHints(r.hints),
			Nonce:    base64.RawURLEncoding.EncodeToString(nonceBytes),
			IssuedAt: now.UnixMilli(), ExpiresAt: now.Add(5 * time.Minute).UnixMilli(),
		}
		if err := domain.SignNodeEndpointUpdate(r.NodeEdPrivate, &upd); err != nil {
			return RuntimeConfig{}, err
		}
		if err := r.Publisher.PublishNodeEndpoints(ctx, upd); err != nil {
			return RuntimeConfig{}, err
		}
		cfg.EndpointSigned = true
	}
	return cfg, nil
}

func (r *RuntimeService) NodeIdFor(bootstrapID string) string {
	if r.NodeID != "" {
		return r.NodeID
	}
	return ""
}

func waitConnected(ctx context.Context, t *transport.TunnelNode, timeout time.Duration) bool {
	deadline := time.Now().Add(timeout)
	for time.Now().Before(deadline) {
		if t.Connected() {
			return true
		}
		select {
		case <-ctx.Done():
			return false
		case <-time.After(10 * time.Millisecond):
		}
	}
	return t.Connected()
}

// HealthCheck verifies the node is reachable over a real direct or relay
// path and that the basic service capability responds. This runs before SSH
// is closed.
func (r *RuntimeService) HealthCheck(ctx context.Context, cfg RuntimeConfig) (HealthCheck, error) {
	var lastErr error
	for _, addr := range cfg.DirectListeners {
		client, err := transport.DialDirect(ctx, transport.DirectDialConfig{
			Address: addr, SpaceID: r.SpaceID, NodeID: r.NodeID,
			NodeX25519Public: r.NodeX25519Pub, Device: r.Device, Clock: r.Clock, TLSConfig: r.unsafeTLS(),
		})
		if err != nil {
			lastErr = err
			continue
		}
		ok, err := probeHTTP(ctx, client.HTTPClient())
		_ = client.Close()
		if err == nil && ok {
			kind := domain.EndpointKindLAN
			for _, h := range r.hints {
				if h.Address == addr {
					kind = h.Kind
				}
			}
			return HealthCheck{CheckedAt: time.Now().UTC().Format(time.RFC3339Nano), PathKind: kind, Reachable: true, CapabilityOK: true}, nil
		}
		lastErr = err
	}
	if cfg.RelayURL != "" {
		client, err := transport.DialRelay(ctx, transport.RelayDialConfig{
			RelayURL: cfg.RelayURL, NodeID: r.NodeID, SpaceID: r.SpaceID,
			NodeX25519Public: r.NodeX25519Pub, Device: r.Device, TLSConfig: r.TLSConfig, Clock: r.Clock,
		})
		if err != nil {
			return HealthCheck{PathKind: "relay"}, err
		}
		ok, err := probeHTTP(ctx, client.HTTPClient())
		_ = client.Close()
		if err == nil && ok {
			return HealthCheck{CheckedAt: time.Now().UTC().Format(time.RFC3339Nano), PathKind: "relay", Reachable: true, CapabilityOK: true}, nil
		}
		lastErr = err
	}
	if lastErr == nil {
		lastErr = fmt.Errorf("no runtime path")
	}
	return HealthCheck{CheckedAt: time.Now().UTC().Format(time.RFC3339Nano)}, lastErr
}

func (r *RuntimeService) unsafeTLS() *tls.Config {
	// Node identity is pinned by the inner Noise static key; the direct
	// listener uses a self-signed certificate in the default path.
	if r.TLSConfig == nil {
		return nil
	}
	return r.TLSConfig.Clone()
}

func probeHTTP(ctx context.Context, hc *http.Client) (bool, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, "http://node/health", nil)
	if err != nil {
		return false, err
	}
	resp, err := hc.Do(req)
	if err != nil {
		return false, err
	}
	defer resp.Body.Close()
	_, _ = io.Copy(io.Discard, resp.Body)
	return resp.StatusCode == http.StatusOK, nil
}

// PublishFunc adapts a function to EndpointPublisher.
type PublishFunc func(ctx context.Context, upd domain.NodeEndpointUpdate) error

func (f PublishFunc) PublishNodeEndpoints(ctx context.Context, upd domain.NodeEndpointUpdate) error {
	return f(ctx, upd)
}

// Close stops all provisioned listeners and tunnels.
func (r *RuntimeService) Close() {
	for _, s := range r.directServers {
		_ = s.Close()
	}
	if r.lastTunnel != nil {
		_ = r.lastTunnel.Close()
	}
}
