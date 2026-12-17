package discovery

import (
	"context"
	"errors"
	"fmt"
	"net"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/lemonade-app/lemonade/internal/domain"
)

const (
	ServiceType     = "_lemonade._tcp"
	Domain          = "local."
	ServiceTypeFull = "_lemonade._tcp.local."
	DefaultTimeout  = time.Second
)

var txtKeys = map[string]struct{}{
	"proto": {}, "space": {}, "node": {}, "caps": {}, "pk": {},
}

type TXT struct {
	Proto int
	Space string
	Node  string
	Caps  string
	PK    string
}

type ServiceInfo struct {
	Instance string
	Space    string
	NodeID   string
	Caps     string
	PK       string
	Host     string
	Port     int
	IPs      []string
}

type Hint struct {
	Instance  string
	Space     string
	NodeID    string
	Caps      string
	PK        string
	Host      string
	Port      int
	Address   string
	Addresses []string
}

type Candidate struct {
	Kind    string
	Source  string
	Address string
}

type BrowseResult struct {
	Hints    []Hint
	Degraded bool
	Reason   string
}

type Transport interface {
	Announce(ctx context.Context, info ServiceInfo) error
	Browse(ctx context.Context, service string) ([]Hint, error)
}

// ShouldAnnounce reports whether mDNS announcement may run. It requires the
// explicit flag and at least one non-wildcard LAN listener; Tailscale-only
// listeners never enable announcement.
func ShouldAnnounce(mdnsEnabled bool, lanListeners []string) bool {
	if !mdnsEnabled {
		return false
	}
	for _, addr := range lanListeners {
		if validLANListener(addr) {
			return true
		}
	}
	return false
}

func validLANListener(addr string) bool {
	host, port, err := net.SplitHostPort(addr)
	if err != nil || host == "" || port == "" {
		return false
	}
	if host == "*" || strings.ContainsAny(host, " \t\r\n") {
		return false
	}
	if ip := net.ParseIP(strings.Trim(host, "[]")); ip != nil && ip.IsUnspecified() {
		return false
	}
	n, err := strconv.ParseUint(port, 10, 16)
	return err == nil && n > 0
}

func validCaps(caps string) bool {
	if caps == "" {
		return true
	}
	for _, part := range strings.Split(caps, ",") {
		if part == "" || strings.TrimSpace(part) != part {
			return false
		}
	}
	return true
}

func ValidateServiceInfo(info ServiceInfo) error {
	if info.Instance == "" || info.NodeID == "" || info.Space == "" || info.PK == "" || !validCaps(info.Caps) {
		return domain.Err(domain.CodeInvalidPayload)
	}
	if info.Port <= 0 || info.Port > 65535 {
		return domain.Err(domain.CodeInvalidPayload)
	}
	if info.Host == "" && len(info.IPs) == 0 {
		return domain.Err(domain.CodeInvalidPayload)
	}
	return nil
}

func TXTRecords(info ServiceInfo) []string {
	return []string{
		"proto=1",
		"space=" + info.Space,
		"node=" + info.NodeID,
		"caps=" + info.Caps,
		"pk=" + info.PK,
	}
}

func ParseTXT(records []string) (TXT, error) {
	seen := make(map[string]string, len(records))
	for _, rec := range records {
		idx := strings.IndexByte(rec, '=')
		if idx <= 0 {
			return TXT{}, domain.Err(domain.CodeInvalidPayload)
		}
		k, v := rec[:idx], rec[idx+1:]
		if _, ok := txtKeys[k]; !ok {
			return TXT{}, domain.Err(domain.CodeInvalidPayload)
		}
		if _, dup := seen[k]; dup {
			return TXT{}, domain.Err(domain.CodeInvalidPayload)
		}
		seen[k] = v
	}
	if len(seen) != len(txtKeys) {
		return TXT{}, domain.Err(domain.CodeInvalidPayload)
	}
	if seen["proto"] != "1" || seen["space"] == "" || seen["node"] == "" || seen["pk"] == "" || !validCaps(seen["caps"]) {
		return TXT{}, domain.Err(domain.CodeInvalidPayload)
	}
	return TXT{Proto: 1, Space: seen["space"], Node: seen["node"], Caps: seen["caps"], PK: seen["pk"]}, nil
}

func HintFromEntry(instance string, text []string, host string, port int, ips []string) (Hint, bool) {
	txt, err := ParseTXT(text)
	if err != nil || port <= 0 || port > 65535 {
		return Hint{}, false
	}
	h := Hint{Instance: instance, Space: txt.Space, NodeID: txt.Node, Caps: txt.Caps, PK: txt.PK, Host: host, Port: port}
	for _, ip := range ips {
		ip = strings.TrimSpace(ip)
		if ip == "" {
			continue
		}
		if parsed := net.ParseIP(ip); parsed == nil {
			continue
		}
		addr := net.JoinHostPort(ip, strconv.Itoa(port))
		h.Addresses = append(h.Addresses, addr)
		if h.Address == "" {
			h.Address = addr
		}
	}
	if h.Address == "" && host != "" {
		cleanHost := strings.TrimSuffix(host, ".")
		if net.ParseIP(cleanHost) != nil || cleanHost != "" {
			addr := net.JoinHostPort(cleanHost, strconv.Itoa(port))
			h.Addresses = append(h.Addresses, addr)
			h.Address = addr
		}
	}
	if h.Address == "" {
		return Hint{}, false
	}
	return h, true
}

// FilterHints keeps only hints matching the signed directory's Space short
// fingerprint, node ID and node public-key fingerprint.
func FilterHints(hints []Hint, spaceShort, nodeID, pkFingerprint string) []Hint {
	if spaceShort == "" || nodeID == "" || pkFingerprint == "" {
		return nil
	}
	out := make([]Hint, 0, len(hints))
	for _, h := range hints {
		if h.Space != spaceShort || h.NodeID != nodeID || h.PK != pkFingerprint {
			continue
		}
		if h.Address == "" && len(h.Addresses) == 0 {
			continue
		}
		out = append(out, h)
	}
	return out
}

func HintCandidates(hints []Hint) []Candidate {
	out := make([]Candidate, 0, len(hints))
	for _, h := range hints {
		if len(h.Addresses) == 0 {
			if h.Address != "" {
				out = append(out, Candidate{Kind: "lan", Source: "mdns", Address: h.Address})
			}
			continue
		}
		for _, addr := range h.Addresses {
			out = append(out, Candidate{Kind: "lan", Source: "mdns", Address: addr})
		}
	}
	return out
}

// Browse runs a bounded mDNS browse and converts transport errors or silent
// timeouts into a degraded result rather than blocking path selection.
func Browse(ctx context.Context, t Transport, service string, timeout time.Duration) BrowseResult {
	if timeout <= 0 {
		timeout = DefaultTimeout
	}
	if t == nil {
		return BrowseResult{Degraded: true, Reason: "no_transport"}
	}
	bctx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()
	type out struct {
		hints []Hint
		err   error
	}
	ch := make(chan out, 1)
	go func() {
		h, err := t.Browse(bctx, service)
		ch <- out{hints: h, err: err}
	}()
	select {
	case res := <-ch:
		if res.err != nil {
			reason := "browse_failed"
			if de, ok := domain.AsError(res.err); ok && de.Code != "" {
				reason = de.Code
			}
			return BrowseResult{Hints: res.hints, Degraded: true, Reason: reason}
		}
		return BrowseResult{Hints: res.hints}
	case <-bctx.Done():
		return BrowseResult{Degraded: true, Reason: "browse_timeout"}
	}
}

type MemoryTransport struct {
	mu       sync.Mutex
	services map[string][]Hint
	fail     error
	block    bool
}

func NewMemoryTransport() *MemoryTransport {
	return &MemoryTransport{services: map[string][]Hint{}}
}

func (m *MemoryTransport) SetError(err error) {
	m.mu.Lock()
	m.fail = err
	m.mu.Unlock()
}

func (m *MemoryTransport) SetBlock(block bool) {
	m.mu.Lock()
	m.block = block
	m.mu.Unlock()
}

func (m *MemoryTransport) Announce(ctx context.Context, info ServiceInfo) error {
	if err := ValidateServiceInfo(info); err != nil {
		return err
	}
	m.mu.Lock()
	if m.fail != nil {
		err := m.fail
		m.mu.Unlock()
		return err
	}
	block := m.block
	m.mu.Unlock()
	if block {
		<-ctx.Done()
		return nil
	}
	hint, ok := HintFromEntry(info.Instance, TXTRecords(info), info.Host, info.Port, info.IPs)
	if !ok {
		return domain.Err(domain.CodeInvalidPayload)
	}
	service := ServiceTypeFull
	m.mu.Lock()
	m.services[service] = append(m.services[service], hint)
	m.mu.Unlock()
	<-ctx.Done()
	m.mu.Lock()
	list := m.services[service]
	for i := range list {
		if list[i].NodeID == hint.NodeID && list[i].Address == hint.Address {
			list = append(list[:i], list[i+1:]...)
			break
		}
	}
	m.services[service] = list
	m.mu.Unlock()
	return nil
}

func (m *MemoryTransport) Browse(ctx context.Context, service string) ([]Hint, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.fail != nil {
		return nil, m.fail
	}
	if m.block {
		<-ctx.Done()
		return nil, ctx.Err()
	}
	list := append([]Hint(nil), m.services[service]...)
	return list, nil
}

var _ = errors.Is
var _ = fmt.Sprintf
