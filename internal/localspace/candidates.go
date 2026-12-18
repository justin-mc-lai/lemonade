package localspace

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"net"
	"net/http"
	"sort"
	"strconv"
	"strings"
	"time"

	"github.com/lemonade-app/lemonade/internal/domain"
	"github.com/lemonade-app/lemonade/internal/transport"
)

// DirectCandidate extends the change 2 shape with the signed-directory binding
// required by change 6. A candidate with no node ID or no public-key
// fingerprint is a hint only and must be dropped before connection attempts.
type DirectCandidate struct {
	NodeID            string
	PublicFingerprint string
	Kind              string
	Source            string
	Address           string
}

// CandidatePool is the result of collecting and validating all discovery
// sources. Degraded reasons are preserved for diagnostics even when a direct
// path later succeeds.
type CandidatePool struct {
	Items      []DirectCandidate
	Degraded   bool
	ReasonCode string
}

func sourceRank(source string) int {
	switch source {
	case "tailscale":
		return 0
	case "mdns":
		return 1
	case "qr":
		return 2
	case "directory":
		return 3
	case "cache":
		return 4
	default:
		return 99
	}
}

func kindRank(kind string) int {
	switch kind {
	case "tailscale":
		return 0
	case "lan":
		return 1
	default:
		return 99
	}
}

func fingerprint(pub []byte) string {
	if len(pub) == 0 {
		return ""
	}
	sum := sha256.Sum256(pub)
	return hex.EncodeToString(sum[:6])
}

// NodeFingerprint returns the same short fingerprint used by mDNS TXT and the
// directory candidate binding. It is safe to show in collapsed diagnostics.
func NodeFingerprint(pub []byte) string { return fingerprint(pub) }

// FromDirectoryHint converts a signed directory or cache endpoint hint into a
// bound candidate. nodeXPublic must be the node public key from that snapshot.
func FromDirectoryHint(nodeID string, nodeXPublic []byte, source string, hint domain.EndpointHint) (DirectCandidate, bool) {
	if source != "directory" && source != "cache" {
		return DirectCandidate{}, false
	}
	if nodeID == "" || len(nodeXPublic) != 32 || domain.ValidateEndpointHint(hint) != nil {
		return DirectCandidate{}, false
	}
	return DirectCandidate{
		NodeID: nodeID, PublicFingerprint: fingerprint(nodeXPublic),
		Kind: hint.Kind, Source: source, Address: hint.Address,
	}, true
}

// FromQRHint converts an invite or QR endpoint hint. An unbound hint is
// dropped; callers must supply the directory node key for verification.
func FromQRHint(nodeID string, nodeXPublic []byte, kind string, address string) (DirectCandidate, bool) {
	if nodeID == "" || len(nodeXPublic) != 32 || kind != "tailscale" && kind != "lan" {
		return DirectCandidate{}, false
	}
	if domain.ValidateEndpointHint(domain.EndpointHint{Kind: kind, Address: address}) != nil {
		return DirectCandidate{}, false
	}
	return DirectCandidate{
		NodeID: nodeID, PublicFingerprint: fingerprint(nodeXPublic),
		Kind: kind, Source: "qr", Address: address,
	}, true
}

// FromDiscoveryHint converts a validated mDNS hint. Space, node ID and public
// key must already match the signed directory via discovery.FilterHints.
func FromDiscoveryHint(nodeID string, nodeXPublic []byte, source string, address string) (DirectCandidate, bool) {
	if source != "mdns" || nodeID == "" || len(nodeXPublic) != 32 {
		return DirectCandidate{}, false
	}
	if domain.ValidateEndpointHint(domain.EndpointHint{Kind: "lan", Address: address}) != nil {
		return DirectCandidate{}, false
	}
	return DirectCandidate{
		NodeID: nodeID, PublicFingerprint: fingerprint(nodeXPublic),
		Kind: "lan", Source: source, Address: address,
	}, true
}

// AddCandidate validates and appends a candidate. Unbound, wildcard or
// malformed candidates are dropped and never reach the connection phase.
func (p *CandidatePool) AddCandidate(c DirectCandidate) {
	if c.NodeID == "" || len(c.PublicFingerprint) != 12 || c.Address == "" ||
		kindRank(c.Kind) == 99 || sourceRank(c.Source) == 99 {
		return
	}
	host, port, err := net.SplitHostPort(c.Address)
	if err != nil || host == "" || host == "*" {
		return
	}
	n, err := strconv.ParseUint(port, 10, 16)
	if err != nil || n == 0 {
		return
	}
	if ip := net.ParseIP(strings.Trim(host, "[]")); ip != nil && ip.IsUnspecified() {
		return
	}
	p.Items = append(p.Items, c)
}

// Sorted returns a stable, deduplicated, capped view. Duplicate
// (node_id, kind, address) keeps the highest-priority source. Order is
// Tailscale before LAN and, within a kind, tailscale, mdns, qr, directory,
// cache. Input order is preserved for ties.
func (p *CandidatePool) Sorted(limit int) []DirectCandidate {
	if limit <= 0 || limit > transport.MaxDirectCandidatesLimit {
		limit = transport.DefaultMaxDirectCandidates
	}
	type key struct{ node, kind, address string }
	best := make(map[key]DirectCandidate)
	for _, c := range p.Items {
		k := key{c.NodeID, c.Kind, c.Address}
		if old, ok := best[k]; !ok || sourceRank(c.Source) < sourceRank(old.Source) {
			best[k] = c
		}
	}
	out := make([]DirectCandidate, 0, len(best))
	for _, c := range best {
		out = append(out, c)
	}
	sort.SliceStable(out, func(i, j int) bool {
		if out[i].NodeID != out[j].NodeID {
			return out[i].NodeID < out[j].NodeID
		}
		ki, kj := kindRank(out[i].Kind), kindRank(out[j].Kind)
		if ki != kj {
			return ki < kj
		}
		return sourceRank(out[i].Source) < sourceRank(out[j].Source)
	})
	if len(out) > limit {
		out = out[:limit]
	}
	return out
}

// TransportCandidates converts bound candidates to the existing change 2
// transport shape for SelectPath.
func TransportCandidates(cands []DirectCandidate) []transport.DirectCandidate {
	out := make([]transport.DirectCandidate, 0, len(cands))
	for _, c := range cands {
		out = append(out, transport.DirectCandidate{Kind: c.Kind, Source: c.Source, Address: c.Address})
	}
	return out
}

// Budget is the change 6 wrapper over the existing change 2 budget. Defaults
// are 3s overall, 1s relay reserve, 1s discovery browse, 8 candidates, and a
// hard 5s upper bound.
type Budget struct {
	OverallTimeout   time.Duration
	RelayReserve     time.Duration
	DiscoveryTimeout time.Duration
	MaxCandidates    int
}

func (b Budget) transportBudget() (transport.PathBudget, error) {
	tb := transport.PathBudget{
		OverallTimeout: b.OverallTimeout, RelayReserve: b.RelayReserve,
		DiscoveryTimeout: b.DiscoveryTimeout, MaxDirectCandidates: b.MaxCandidates,
	}
	// normalized() is unexported; SelectPath applies defaults and validation.
	// Validate the hard limit here so invalid configuration fails at the edge.
	if tb.OverallTimeout > transport.MaxOverallTimeout {
		return tb, domain.Err(domain.CodeInvalidPayload)
	}
	return tb, nil
}

// SelectPath runs the existing bounded selector over validated candidates. The
// returned view exposes the chosen path and reason without raw endpoints.
func SelectPath(ctx context.Context, target transport.PathTarget, pool *CandidatePool, budget Budget, control ControlPlaneStatus, fresh Freshness) (PathResultView, error) {
	tb, err := budget.transportBudget()
	if err != nil {
		return PathResultView{}, err
	}
	if pool == nil {
		pool = &CandidatePool{}
	}
	target.Candidates = TransportCandidates(pool.Sorted(budget.MaxCandidates))
	target.Budget = tb
	start := time.Now()
	res, err := transport.SelectPath(ctx, target)
	used := time.Since(start)
	if res == nil {
		return PathError(StableReason(err), control, fresh, Diagnostics{
			ReasonCode: StableReason(err), DowngradeReason: domain.CodePathUnavailable,
		}, used), err
	}
	diag := Diagnostics{
		ConnectionPath: res.Kind, CandidateSource: res.Source,
		ReasonCode: "ok", DowngradeReason: res.Discovery.Reason,
	}
	for _, a := range res.Attempts {
		diag.Attempts = append(diag.Attempts, formatAttempt(a))
	}
	kind := ConnectionStatus(res.Kind)
	switch res.Kind {
	case "lan":
		kind = ConnectionDirectLAN
	case "tailscale":
		kind = ConnectionTailscale
	case "relay":
		kind = ConnectionRelay
	}
	view := PathResultView{
		NodeID: res.NodeID, Kind: kind, Source: res.Source,
		Diagnostics: diag, Control: control, Freshness: fresh,
		Attempts:     append([]transport.PathAttempt(nil), res.Attempts...),
		BudgetUsedMs: used.Milliseconds(),
		UserText:     StatusText(string(kind)).Label,
		Conn:         res.Conn, HTTPClient: res.HTTPClient,
	}
	if err != nil {
		code := StableReason(err)
		view.Diagnostics.ReasonCode = code
		if view.Diagnostics.DowngradeReason == "" {
			view.Diagnostics.DowngradeReason = code
		}
		view.Diagnostics = view.Diagnostics.Redacted()
		view.Kind = ConnectionOffline
		view.DowngradeReason = code
		view.Retryable = true
		view.UserText = UserText(code)
	}
	return view, err
}

func formatAttempt(a transport.PathAttempt) string {
	code := a.ErrorCode
	if code == "" {
		code = domain.CodeInternal
	}
	return a.Kind + "/" + a.Source + ":" + code
}

// PathResultView is the client-visible connection result. Conn and HTTPClient
// are kept out of JSON so raw endpoints and credentials never enter the UI.
type PathResultView struct {
	NodeID          string                  `json:"node_id,omitempty"`
	Kind            ConnectionStatus        `json:"kind"`
	Source          string                  `json:"source,omitempty"`
	Diagnostics     Diagnostics             `json:"diagnostics"`
	Control         ControlPlaneStatus      `json:"control_plane_status"`
	Freshness       Freshness               `json:"freshness"`
	Attempts        []transport.PathAttempt `json:"-"`
	BudgetUsedMs    int64                   `json:"budget_used_ms"`
	Retryable       bool                    `json:"retryable"`
	UserText        string                  `json:"user_text"`
	DowngradeReason string                  `json:"downgrade_reason,omitempty"`
	Conn            *transport.ClientConn   `json:"-"`
	HTTPClient      *http.Client            `json:"-"`
}
