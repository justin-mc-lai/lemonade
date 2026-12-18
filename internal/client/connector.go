package client

import (
	"context"
	"crypto/tls"
	"encoding/hex"
	"time"

	"github.com/lemonade-app/lemonade/internal/discovery"
	"github.com/lemonade-app/lemonade/internal/domain"
	"github.com/lemonade-app/lemonade/internal/localspace"
	lemonadev1connect "github.com/lemonade-app/lemonade/internal/protocol/gen/lemonade/v1/lemonadev1connect"
	"github.com/lemonade-app/lemonade/internal/transport"
)

// QRHint is an endpoint hint carried by an invite or QR handoff. It is only a
// candidate: the directory node key still pins the Noise handshake.
type QRHint struct {
	NodeID  string
	Kind    string
	Address string
}

// ConnectorConfig wires signed-directory authorization, the candidate pool,
// mDNS browsing and bounded path selection into one production connection path.
type ConnectorConfig struct {
	SpaceID            string
	AuthorityPublicKey []byte
	Device             *Identity
	Control            ControlClient
	Clock              domain.Clock
	CachePath          string
	ReadRequestTTL     time.Duration
	Discovery          discovery.Transport
	QRHints            []QRHint
	RelayURL           string
	RelayTLSConfig     *tls.Config
	Budget             localspace.Budget
}

// Connector resolves a Space node through verified directory state, discovery
// candidates and the bounded Tailscale -> LAN -> relay selector.
type Connector struct {
	cfg   ConnectorConfig
	cache *DirectoryCache
	clock domain.Clock
}

func NewConnector(cfg ConnectorConfig) (*Connector, error) {
	if cfg.SpaceID == "" || len(cfg.AuthorityPublicKey) != 32 || cfg.Device == nil || cfg.Control == nil {
		return nil, domain.Err(domain.CodeInvalidPayload)
	}
	if cfg.Clock == nil {
		cfg.Clock = domain.RealClock{}
	}
	cfg.AuthorityPublicKey = append([]byte(nil), cfg.AuthorityPublicKey...)
	cache, err := NewDirectoryCache(DirectoryCacheConfig{
		SpaceID: cfg.SpaceID, AuthorityPublicKey: cfg.AuthorityPublicKey,
		Device: cfg.Device, Control: cfg.Control, Clock: cfg.Clock,
		CachePath: cfg.CachePath, ReadRequestTTL: cfg.ReadRequestTTL,
	})
	if err != nil {
		return nil, err
	}
	return &Connector{cfg: cfg, cache: cache, clock: cfg.Clock}, nil
}

// Cache exposes the verified directory cache used by the connector.
func (c *Connector) Cache() *DirectoryCache { return c.cache }

// Connect authorizes nodeID from the signed directory, then selects a path
// from bound candidates and discovery. The returned view carries kind, source
// and redacted diagnostics; raw endpoints never enter it.
func (c *Connector) Connect(ctx context.Context, nodeID string) (localspace.PathResultView, *Node, error) {
	fail := func(code string, control localspace.ControlPlaneStatus, fresh localspace.Freshness) (localspace.PathResultView, *Node, error) {
		diag := localspace.Diagnostics{ReasonCode: code, DowngradeReason: code}
		return localspace.PathError(code, control, fresh, diag, 0), nil, domain.Err(code)
	}
	if nodeID == "" {
		return fail(domain.CodeInvalidPayload, localspace.ControlOnline, localspace.Stale)
	}
	refreshErr := c.cache.Refresh(ctx)
	source := c.cache.Source()
	fresh := localspace.Stale
	control := localspace.ControlDegradedOffline
	if refreshErr == nil && source == "directory" {
		fresh = localspace.Fresh
		control = localspace.ControlOnline
	}
	signed, err := c.cache.SignedSnapshot()
	if err != nil {
		code := localspace.StableReason(err)
		if c.cache.Source() != "" && c.cache.Expired() {
			code = domain.CodeCredentialExpired
		} else if refreshErr != nil {
			if de, ok := domain.AsError(refreshErr); ok && de.Code != "" {
				code = de.Code
			}
		}
		return fail(code, control, fresh)
	}
	snap, err := domain.VerifyDirectorySnapshot(c.cfg.AuthorityPublicKey, signed.Blob, signed.Signature)
	if err != nil {
		return fail(localspace.StableReason(err), control, fresh)
	}
	now := domain.NowMillis(c.clock)
	member, err := localspace.MemberFromSnapshot(signed, c.cfg.AuthorityPublicKey, c.cfg.Device.ID, now)
	if err != nil {
		return fail(localspace.StableReason(err), control, fresh)
	}
	decision := localspace.AuthorizeNode(snap, member, nodeID, now)
	if !decision.Allowed {
		return fail(decision.ReasonCode, control, fresh)
	}
	var nodeXPub []byte
	for _, n := range snap.Nodes {
		if n.NodeID == nodeID {
			nodeXPub = append([]byte(nil), n.X25519Public...)
			break
		}
	}
	if err := localspace.VerifyPinnedKey(snap, nodeID, nodeXPub); err != nil {
		return fail(localspace.StableReason(err), control, fresh)
	}

	pool := &localspace.CandidatePool{}
	if eps, epSource, err := c.cache.Endpoints(nodeID); err == nil {
		for _, ep := range eps {
			if cand, ok := localspace.FromDirectoryHint(nodeID, nodeXPub, epSource, ep); ok {
				pool.AddCandidate(cand)
			}
		}
	}
	for _, qh := range c.cfg.QRHints {
		if qh.NodeID != nodeID {
			continue
		}
		if cand, ok := localspace.FromQRHint(nodeID, nodeXPub, qh.Kind, qh.Address); ok {
			pool.AddCandidate(cand)
		}
	}

	target := transport.PathTarget{
		SpaceID: c.cfg.SpaceID, NodeID: nodeID,
		NodeX25519Public: append([]byte(nil), nodeXPub...),
		Device: transport.DeviceCredentials{
			DeviceID: c.cfg.Device.ID, Ed25519Private: c.cfg.Device.EdPriv, X25519Private: c.cfg.Device.XPriv,
		},
		RelayURL: c.cfg.RelayURL, RelayTLSConfig: c.cfg.RelayTLSConfig,
		Clock: c.clock,
	}
	if c.cfg.Discovery != nil {
		spaceShort := c.cache.SpaceShortFingerprint()
		pkFull := hex.EncodeToString(domain.SHA256(nodeXPub))
		target.Discover = transport.DiscoverFunc(func(dctx context.Context) (transport.DiscoverResult, error) {
			// Leave a small margin so the browse reports its own degraded
			// reason before the outer direct budget cancels it.
			browseTimeout := discovery.DefaultTimeout
			if deadline, ok := dctx.Deadline(); ok {
				remaining := time.Until(deadline)
				if remaining <= 20*time.Millisecond {
					browseTimeout = remaining
				} else if remaining-20*time.Millisecond < browseTimeout {
					browseTimeout = remaining - 20*time.Millisecond
				}
			}
			br := discovery.Browse(dctx, c.cfg.Discovery, discovery.ServiceTypeFull, browseTimeout)
			out := transport.DiscoverResult{Degraded: br.Degraded, Reason: br.Reason}
			for _, hint := range discovery.FilterHints(br.Hints, spaceShort, nodeID, pkFull) {
				for _, hc := range discovery.HintCandidates([]discovery.Hint{hint}) {
					cand, ok := localspace.FromDiscoveryHint(nodeID, nodeXPub, hc.Source, hc.Address)
					if !ok {
						continue
					}
					sub := &localspace.CandidatePool{}
					sub.AddCandidate(cand)
					out.Candidates = append(out.Candidates, localspace.TransportCandidates(sub.Sorted(0))...)
				}
			}
			return out, nil
		})
	}
	view, err := localspace.SelectPath(ctx, target, pool, c.cfg.Budget, control, fresh)
	if err != nil {
		return view, nil, err
	}
	if view.HTTPClient == nil {
		return fail(domain.CodePathUnavailable, control, fresh)
	}
	node := NewNodeFromRaw(lemonadev1connect.NewNodeServiceClient(view.HTTPClient, "http://node"))
	return view, node, nil
}
