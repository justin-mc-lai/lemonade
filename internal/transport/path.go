package transport

import (
	"context"
	"crypto/sha256"
	"crypto/tls"
	"encoding/hex"
	"encoding/json"
	"errors"
	"net"
	"net/http"
	"os/exec"
	"sort"
	"strconv"
	"strings"
	"time"

	"github.com/lemonade-app/lemonade/internal/domain"
)

const (
	DefaultOverallTimeout      = 3 * time.Second
	MaxOverallTimeout          = 5 * time.Second
	DefaultRelayReserve        = time.Second
	DefaultCandidateTimeout    = 400 * time.Millisecond
	DefaultTailscaleTimeout    = 500 * time.Millisecond
	DefaultDiscoveryTimeout    = time.Second
	DefaultMaxDirectCandidates = 8
	MaxDirectCandidatesLimit   = 8
)

type PathBudget struct {
	OverallTimeout      time.Duration
	RelayReserve        time.Duration
	CandidateTimeout    time.Duration
	TailscaleTimeout    time.Duration
	DiscoveryTimeout    time.Duration
	MaxDirectCandidates int
}

func (b PathBudget) normalized() (PathBudget, error) {
	if b.OverallTimeout < 0 || b.RelayReserve < 0 || b.CandidateTimeout < 0 || b.TailscaleTimeout < 0 || b.DiscoveryTimeout < 0 || b.MaxDirectCandidates < 0 {
		return b, domain.Err(domain.CodeInvalidPayload)
	}
	if b.OverallTimeout == 0 {
		b.OverallTimeout = DefaultOverallTimeout
	}
	if b.OverallTimeout > MaxOverallTimeout {
		return b, domain.Err(domain.CodeInvalidPayload)
	}
	if b.RelayReserve == 0 {
		b.RelayReserve = DefaultRelayReserve
	}
	if b.RelayReserve >= b.OverallTimeout {
		return b, domain.Err(domain.CodeInvalidPayload)
	}
	if b.CandidateTimeout == 0 {
		b.CandidateTimeout = DefaultCandidateTimeout
	}
	if b.TailscaleTimeout == 0 {
		b.TailscaleTimeout = DefaultTailscaleTimeout
	}
	if b.DiscoveryTimeout == 0 {
		b.DiscoveryTimeout = DefaultDiscoveryTimeout
	}
	if b.MaxDirectCandidates == 0 {
		b.MaxDirectCandidates = DefaultMaxDirectCandidates
	}
	if b.MaxDirectCandidates > MaxDirectCandidatesLimit {
		return b, domain.Err(domain.CodeInvalidPayload)
	}
	return b, nil
}

type DirectCandidate struct {
	Kind    string
	Source  string
	Address string
}

type DiscoverResult struct {
	Candidates []DirectCandidate
	Degraded   bool
	Reason     string
}

type DiscoverFunc func(ctx context.Context) (DiscoverResult, error)

type DiscoveryInfo struct {
	Attempted bool
	Degraded  bool
	Reason    string
}

type DiscoveryStatus = DiscoveryInfo

type PathAttempt struct {
	NodeID        string
	Kind          string
	Source        string
	AddressDigest string
	Success       bool
	ErrorCode     string
	DurationMs    int64
}

type PathResult struct {
	NodeID     string
	Kind       string
	Source     string
	Attempts   []PathAttempt
	Discovery  DiscoveryStatus
	Conn       *ClientConn
	HTTPClient *http.Client
}

type PathTarget struct {
	SpaceID          string
	NodeID           string
	NodeX25519Public []byte
	Device           DeviceCredentials
	Candidates       []DirectCandidate
	RelayURL         string
	RelayTLSConfig   *tls.Config
	Discover         any
	Budget           PathBudget
	Clock            domain.Clock
	DirectTLSConfig  *tls.Config
}

func digestAddress(addr string) string {
	sum := sha256.Sum256([]byte(addr))
	return hex.EncodeToString(sum[:6])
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

func normalizeCandidate(c DirectCandidate) (DirectCandidate, bool) {
	if c.Source == "qr" && c.Kind == "" {
		c.Kind = "lan"
	}
	if kindRank(c.Kind) == 99 || sourceRank(c.Source) == 99 || c.Address == "" {
		return c, false
	}
	host, port, err := net.SplitHostPort(c.Address)
	if err != nil || host == "" || port == "" {
		return c, false
	}
	if n, err := strconv.ParseUint(port, 10, 16); err != nil || n == 0 {
		return c, false
	}
	return c, true
}

func sortCandidates(cands []DirectCandidate) []DirectCandidate {
	out := append([]DirectCandidate(nil), cands...)
	sort.SliceStable(out, func(i, j int) bool {
		ki, kj := kindRank(out[i].Kind), kindRank(out[j].Kind)
		if ki != kj {
			return ki < kj
		}
		return sourceRank(out[i].Source) < sourceRank(out[j].Source)
	})
	return out
}

// TailscaleStatus is the subset of `tailscale status --json` used for local
// capability detection. It is never used as an authorization signal.
type TailscaleStatus struct {
	BackendState string `json:"BackendState"`
	Self         struct {
		Online       bool     `json:"Online"`
		TailscaleIPs []string `json:"TailscaleIPs"`
	} `json:"Self"`
	Running      bool
	TailscaleIPs []string
}

func ParseTailscaleStatus(data []byte) (*TailscaleStatus, error) {
	var st TailscaleStatus
	if err := json.Unmarshal(data, &st); err != nil {
		return nil, domain.Err(domain.CodeInvalidPayload)
	}
	if strings.TrimSpace(st.BackendState) == "" {
		return nil, domain.Err(domain.CodeInvalidPayload)
	}
	st.Running = st.BackendState == "Running"
	st.TailscaleIPs = append([]string(nil), st.Self.TailscaleIPs...)
	return &st, nil
}

// DetectTailscale checks local Tailscale availability with a bounded 500ms
// sub-context. Missing, failed, hung or stopped Tailscale reports unavailable.
func DetectTailscale(ctx context.Context) (bool, error) {
	return DetectTailscaleWithTimeout(ctx, DefaultTailscaleTimeout)
}

func DetectTailscaleWithTimeout(ctx context.Context, timeout time.Duration) (bool, error) {
	if timeout <= 0 {
		timeout = DefaultTailscaleTimeout
	}
	tctx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()
	cmd := exec.CommandContext(tctx, "tailscale", "status", "--json")
	cmd.WaitDelay = 100 * time.Millisecond
	out, err := cmd.Output()
	if err != nil {
		return false, domain.Err(domain.CodePathUnavailable)
	}
	st, err := ParseTailscaleStatus(out)
	if err != nil {
		return false, err
	}
	return st.Running, nil
}

func errorCodeOr(err error, fallback string) string {
	if err == nil {
		return "ok"
	}
	if de, ok := domain.AsError(err); ok && de.Code != "" {
		return de.Code
	}
	if errors.Is(err, context.DeadlineExceeded) {
		return "budget_exhausted"
	}
	return fallback
}

func invokeDiscover(d any, ctx context.Context) (DiscoverResult, error) {
	switch f := d.(type) {
	case func(context.Context) (DiscoverResult, error):
		return f(ctx)
	case func(context.Context) DiscoverResult:
		return f(ctx), nil
	case DiscoverFunc:
		return f(ctx)
	case interface {
		Discover(context.Context) (DiscoverResult, error)
	}:
		return f.Discover(ctx)
	default:
		return DiscoverResult{}, domain.Err(domain.CodeInvalidPayload)
	}
}

// SelectPath tries direct candidates in stable Tailscale -> LAN source order and
// falls back to the relay within the configured budget.
func SelectPath(ctx context.Context, target PathTarget) (*PathResult, error) {
	if target.SpaceID == "" || target.NodeID == "" || len(target.NodeX25519Public) != 32 || target.Device.DeviceID == "" {
		return nil, domain.Err(domain.CodeInvalidPayload)
	}
	budget, err := target.Budget.normalized()
	if err != nil {
		return nil, err
	}
	start := time.Now()
	overallDeadline := start.Add(budget.OverallTimeout)
	directDeadline := overallDeadline.Add(-budget.RelayReserve)
	overallCtx, cancelOverall := context.WithDeadline(ctx, overallDeadline)
	defer cancelOverall()
	directCtx, cancelDirect := context.WithDeadline(overallCtx, directDeadline)
	defer cancelDirect()

	res := &PathResult{NodeID: target.NodeID}
	attempts := make([]PathAttempt, 0, len(target.Candidates)+4)

	candidates := append([]DirectCandidate(nil), target.Candidates...)
	// Discovery runs inside the shared direct budget.
	if target.Discover != nil {
		remaining := time.Until(directDeadline)
		res.Discovery.Attempted = true
		if remaining <= 0 {
			res.Discovery.Degraded = true
			res.Discovery.Reason = "budget_exhausted"
		} else {
			timeout := budget.DiscoveryTimeout
			if remaining < timeout {
				timeout = remaining
			}
			dctx, dcancel := context.WithTimeout(directCtx, timeout)
			type discoverOutcome struct {
				res DiscoverResult
				err error
			}
			ch := make(chan discoverOutcome, 1)
			discover := target.Discover
			go func() {
				dr, derr := invokeDiscover(discover, dctx)
				ch <- discoverOutcome{res: dr, err: derr}
			}()
			select {
			case out := <-ch:
				dcancel()
				if out.err != nil {
					res.Discovery.Degraded = true
					res.Discovery.Reason = errorCodeOr(out.err, "discovery_unavailable")
				} else if out.res.Degraded {
					res.Discovery.Degraded = true
					res.Discovery.Reason = out.res.Reason
				}
				candidates = append(candidates, out.res.Candidates...)
			case <-dctx.Done():
				dcancel()
				res.Discovery.Degraded = true
				res.Discovery.Reason = "discovery_timeout"
			}
		}
	}

	normalized := make([]DirectCandidate, 0, len(candidates))
	invalid := make([]DirectCandidate, 0)
	for _, c := range candidates {
		if nc, ok := normalizeCandidate(c); ok {
			normalized = append(normalized, nc)
		} else {
			invalid = append(invalid, c)
		}
	}
	ordered := sortCandidates(normalized)

	// Tailscale local detection is only performed when Tailscale candidates exist.
	hasTailscale := false
	for _, c := range ordered {
		if c.Kind == "tailscale" {
			hasTailscale = true
			break
		}
	}
	tailscaleUsable := true
	tailscaleChecked := false
	if hasTailscale {
		remaining := time.Until(directDeadline)
		if remaining > 0 {
			timeout := budget.TailscaleTimeout
			if remaining < timeout {
				timeout = remaining
			}
			tctx, tcancel := context.WithTimeout(directCtx, timeout)
			ok, derr := DetectTailscaleWithTimeout(tctx, timeout)
			tcancel()
			tailscaleChecked = true
			if derr != nil || !ok {
				tailscaleUsable = false
			}
		} else {
			tailscaleUsable = false
		}
	}

	for _, c := range invalid {
		attempts = append(attempts, PathAttempt{
			NodeID: target.NodeID, Kind: c.Kind, Source: c.Source, AddressDigest: digestAddress(c.Address),
			Success: false, ErrorCode: domain.CodeInvalidPayload,
		})
	}

	attempted := 0
	for i, c := range ordered {
		if attempted >= budget.MaxDirectCandidates {
			attempts = append(attempts, PathAttempt{
				NodeID: target.NodeID, Kind: c.Kind, Source: c.Source, AddressDigest: digestAddress(c.Address),
				Success: false, ErrorCode: "candidate_limit",
			})
			continue
		}
		if c.Kind == "tailscale" && tailscaleChecked && !tailscaleUsable {
			attempts = append(attempts, PathAttempt{
				NodeID: target.NodeID, Kind: c.Kind, Source: c.Source, AddressDigest: digestAddress(c.Address),
				Success: false, ErrorCode: "tailscale_unavailable",
			})
			continue
		}
		remaining := time.Until(directDeadline)
		if remaining <= time.Millisecond || directCtx.Err() != nil {
			for _, rest := range ordered[i:] {
				attempts = append(attempts, PathAttempt{
					NodeID: target.NodeID, Kind: rest.Kind, Source: rest.Source, AddressDigest: digestAddress(rest.Address),
					Success: false, ErrorCode: "budget_exhausted",
				})
			}
			break
		}
		attempted++
		timeout := budget.CandidateTimeout
		if remaining < timeout {
			timeout = remaining
		}
		attemptStart := time.Now()
		cctx, ccancel := context.WithTimeout(directCtx, timeout)
		conn, derr := DialDirect(cctx, DirectDialConfig{
			Address: c.Address, SpaceID: target.SpaceID, NodeID: target.NodeID,
			NodeX25519Public: target.NodeX25519Public, Device: target.Device, Clock: target.Clock,
			TLSConfig: target.DirectTLSConfig, Timeout: timeout,
		})
		ccancel()
		dur := time.Since(attemptStart).Milliseconds()
		if derr == nil {
			attempts = append(attempts, PathAttempt{
				NodeID: target.NodeID, Kind: c.Kind, Source: c.Source, AddressDigest: digestAddress(c.Address),
				Success: true, ErrorCode: "ok", DurationMs: dur,
			})
			res.Kind = c.Kind
			res.Source = c.Source
			res.Attempts = attempts
			res.Conn = conn
			res.HTTPClient = conn.HTTPClient()
			return res, nil
		}
		code := errorCodeOr(derr, domain.CodePathUnavailable)
		if errors.Is(derr, context.DeadlineExceeded) && time.Until(directDeadline) <= time.Millisecond {
			code = "budget_exhausted"
		}
		attempts = append(attempts, PathAttempt{
			NodeID: target.NodeID, Kind: c.Kind, Source: c.Source, AddressDigest: digestAddress(c.Address),
			Success: false, ErrorCode: code, DurationMs: dur,
		})
	}

	// Relay phase uses the remaining reserve (or whatever remains of overall).
	if target.RelayURL != "" {
		remaining := time.Until(overallDeadline)
		if remaining <= 0 {
			attempts = append(attempts, PathAttempt{
				NodeID: target.NodeID, Kind: "relay", Source: "relay", AddressDigest: digestAddress(target.RelayURL),
				Success: false, ErrorCode: "budget_exhausted",
			})
		} else {
			attemptStart := time.Now()
			rctx, rcancel := context.WithTimeout(overallCtx, remaining)
			conn, derr := DialRelay(rctx, RelayDialConfig{
				RelayURL: target.RelayURL, NodeID: target.NodeID, SpaceID: target.SpaceID,
				NodeX25519Public: target.NodeX25519Public, Device: target.Device,
				TLSConfig: target.RelayTLSConfig, Clock: target.Clock, Timeout: remaining,
			})
			rcancel()
			dur := time.Since(attemptStart).Milliseconds()
			if derr == nil {
				attempts = append(attempts, PathAttempt{
					NodeID: target.NodeID, Kind: "relay", Source: "relay", AddressDigest: digestAddress(target.RelayURL),
					Success: true, ErrorCode: "ok", DurationMs: dur,
				})
				res.Kind = "relay"
				res.Source = "relay"
				res.Attempts = attempts
				res.Conn = conn
				res.HTTPClient = conn.HTTPClient()
				return res, nil
			}
			attempts = append(attempts, PathAttempt{
				NodeID: target.NodeID, Kind: "relay", Source: "relay", AddressDigest: digestAddress(target.RelayURL),
				Success: false, ErrorCode: errorCodeOr(derr, domain.CodeRelayUnavailable), DurationMs: dur,
			})
		}
	}
	res.Attempts = attempts
	return res, domain.Err(domain.CodePathUnavailable)
}
