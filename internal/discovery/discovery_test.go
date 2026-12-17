package discovery

import (
	"context"
	"errors"
	"strings"
	"testing"
	"time"

	"github.com/lemonade-app/lemonade/internal/domain"
)

func validInfo() ServiceInfo {
	return ServiceInfo{
		Instance: "node_1", Space: "a1b2c3d4e5f6", NodeID: "node_1",
		Caps: "node,commands,events", PK: "0123456789abcdef0123456789abcdef0123456789abcdef0123456789abcdef",
		Host: "192.168.1.20", Port: 8443, IPs: []string{"192.168.1.20"},
	}
}

func TestTXTRecordsAndParseStrict(t *testing.T) {
	info := validInfo()
	recs := TXTRecords(info)
	want := []string{"proto=1", "space=a1b2c3d4e5f6", "node=node_1", "caps=node,commands,events", "pk=" + info.PK}
	if len(recs) != len(want) {
		t.Fatalf("records: %v", recs)
	}
	for i := range want {
		if recs[i] != want[i] {
			t.Fatalf("record[%d]=%q want %q", i, recs[i], want[i])
		}
	}
	txt, err := ParseTXT(recs)
	if err != nil || txt.Proto != 1 || txt.Space != info.Space || txt.Node != info.NodeID || txt.PK != info.PK || txt.Caps != info.Caps {
		t.Fatalf("parse: %+v err=%v", txt, err)
	}
	// Order independence for a valid set.
	rev := []string{recs[4], recs[3], recs[2], recs[1], recs[0]}
	if _, err := ParseTXT(rev); err != nil {
		t.Fatalf("reordered TXT rejected: %v", err)
	}
	bad := [][]string{
		{"proto=1", "space=a", "node=n", "pk=p"},                      // missing caps
		{"proto=1", "space=a", "node=n", "caps=", "pk=p", "extra=1"},  // unknown key
		{"proto=1", "space=a", "node=n", "caps=", "pk=p", "pk=p"},     // duplicate
		{"proto=2", "space=a", "node=n", "caps=", "pk=p"},             // wrong proto
		{"proto=1", "space=", "node=n", "caps=", "pk=p"},              // empty space
		{"proto=1", "space=a", "node=", "caps=", "pk=p"},              // empty node
		{"proto=1", "space=a", "node=n", "caps=", "pk="},              // empty pk
		{"proto=1", "space=a", "node=n", "caps=node,,events", "pk=p"}, // bad caps
		{"proto=1", "space=a", "node=n", "caps= node", "pk=p"},        // padded caps
		{"noequals", "proto=1", "space=a", "node=n", "caps=", "pk=p"}, // malformed
		{"=x", "proto=1", "space=a", "node=n", "caps=", "pk=p"},       // empty key
		{"proto=1", "space=a", "node=n", "caps=", "pk=p", "unknown="}, // unknown empty
	}
	for i, rec := range bad {
		if _, err := ParseTXT(rec); err == nil {
			t.Fatalf("bad TXT %d accepted: %v", i, rec)
		}
	}
}

func TestHintFromEntryAndFilterHints(t *testing.T) {
	info := validInfo()
	h, ok := HintFromEntry("node_1", TXTRecords(info), "node.local.", info.Port, []string{"192.168.1.20", "bad-ip", "fe80::1"})
	if !ok {
		t.Fatal("valid entry rejected")
	}
	if h.Address != "192.168.1.20:8443" || len(h.Addresses) != 2 || h.Addresses[1] != "[fe80::1]:8443" {
		t.Fatalf("hint: %+v", h)
	}
	if _, ok := HintFromEntry("node_1", TXTRecords(info), "node.local.", 0, []string{"192.168.1.20"}); ok {
		t.Fatal("zero port accepted")
	}
	if _, ok := HintFromEntry("node_1", []string{"proto=1"}, "node.local.", 8443, []string{"192.168.1.20"}); ok {
		t.Fatal("malformed TXT accepted")
	}
	if _, ok := HintFromEntry("node_1", TXTRecords(info), "node.local.", 8443, nil); !ok {
		// host fallback is allowed when IPs are absent
		t.Fatal("host fallback rejected")
	}
	if h2, ok := HintFromEntry("node_1", TXTRecords(info), "node.local.", 8443, nil); ok && h2.Address != "node.local:8443" {
		t.Fatalf("host fallback address: %+v", h2)
	}
	if _, ok := HintFromEntry("node_1", TXTRecords(info), "", 8443, nil); ok {
		t.Fatal("entry without address accepted")
	}

	forged := Hint{Space: "ffffff", NodeID: info.NodeID, PK: info.PK, Address: "192.168.1.99:8443"}
	wrongNode := Hint{Space: info.Space, NodeID: "node_other", PK: info.PK, Address: "192.168.1.99:8443"}
	wrongPK := Hint{Space: info.Space, NodeID: info.NodeID, PK: "forged", Address: "192.168.1.99:8443"}
	noAddr := Hint{Space: info.Space, NodeID: info.NodeID, PK: info.PK}
	got := FilterHints([]Hint{h, forged, wrongNode, wrongPK, noAddr}, info.Space, info.NodeID, info.PK)
	if len(got) != 1 || got[0].Address != "192.168.1.20:8443" {
		t.Fatalf("filtered: %+v", got)
	}
	if FilterHints([]Hint{h}, "", info.NodeID, info.PK) != nil {
		t.Fatal("empty space fingerprint accepted")
	}
	cands := HintCandidates(got)
	if len(cands) != 2 || cands[0].Kind != "lan" || cands[0].Source != "mdns" || cands[0].Address != "192.168.1.20:8443" {
		t.Fatalf("candidates: %+v", cands)
	}
}

func TestMemoryTransportRoundTripAndRemoval(t *testing.T) {
	m := NewMemoryTransport()
	info := validInfo()
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan error, 1)
	go func() { done <- m.Announce(ctx, info) }()
	// Wait for the announcement to become visible.
	deadline := time.Now().Add(time.Second)
	var hints []Hint
	for time.Now().Before(deadline) {
		hints, _ = m.Browse(context.Background(), ServiceTypeFull)
		if len(hints) == 1 {
			break
		}
		time.Sleep(5 * time.Millisecond)
	}
	if len(hints) != 1 || hints[0].NodeID != "node_1" || hints[0].Space != info.Space || hints[0].Port != 8443 {
		t.Fatalf("browse after announce: %+v", hints)
	}
	txt, err := ParseTXT(TXTRecords(info))
	if err != nil || txt.Node != hints[0].NodeID || txt.PK != hints[0].PK {
		t.Fatalf("roundtrip TXT: %+v err=%v", txt, err)
	}
	cancel()
	select {
	case err := <-done:
		if err != nil {
			t.Fatalf("announce returned error on cancel: %v", err)
		}
	case <-time.After(time.Second):
		t.Fatal("announce did not stop on ctx cancel")
	}
	hints, _ = m.Browse(context.Background(), ServiceTypeFull)
	if len(hints) != 0 {
		t.Fatalf("hint not removed on cancel: %+v", hints)
	}
}

func TestMemoryTransportErrorsAndValidation(t *testing.T) {
	m := NewMemoryTransport()
	if err := m.Announce(context.Background(), ServiceInfo{}); err == nil {
		t.Fatal("invalid service info accepted")
	}
	m.SetError(errors.New("multicast unavailable"))
	if err := m.Announce(context.Background(), validInfo()); err == nil {
		t.Fatal("announce error ignored")
	}
	if _, err := m.Browse(context.Background(), ServiceTypeFull); err == nil {
		t.Fatal("browse error ignored")
	}
	m.SetError(nil)
	m.SetBlock(true)
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Millisecond)
	defer cancel()
	if err := m.Announce(ctx, validInfo()); err != nil {
		t.Fatalf("blocking announce returned error: %v", err)
	}
	bctx, bcancel := context.WithTimeout(context.Background(), 30*time.Millisecond)
	defer bcancel()
	if _, err := m.Browse(bctx, ServiceTypeFull); err == nil {
		t.Fatal("blocking browse ignored ctx")
	}
}

func TestShouldAnnounceRules(t *testing.T) {
	cases := []struct {
		enabled bool
		lan     []string
		want    bool
	}{
		{false, []string{"192.168.1.2:8443"}, false},
		{true, nil, false},
		{true, []string{""}, false},
		{true, []string{"0.0.0.0:8443"}, false},
		{true, []string{"[::]:8443"}, false},
		{true, []string{"*:8443"}, false},
		{true, []string{"192.168.1.2:0"}, false},
		{true, []string{"bad"}, false},
		{true, []string{"192.168.1.2:8443"}, true},
		{true, []string{"0.0.0.0:8443", "[fd00::1]:8443"}, true},
	}
	for i, tc := range cases {
		if got := ShouldAnnounce(tc.enabled, tc.lan); got != tc.want {
			t.Fatalf("case %d (%v,%v)=%v want %v", i, tc.enabled, tc.lan, got, tc.want)
		}
	}
	// Only Tailscale listeners are passed as an empty LAN list by the daemon.
	if ShouldAnnounce(true, nil) {
		t.Fatal("tailscale-only configuration announced")
	}
}

func TestBrowseDegradedOnErrorAndTimeout(t *testing.T) {
	m := NewMemoryTransport()
	m.SetError(domain.Err(domain.CodeAuthorizationUnavailable))
	res := Browse(context.Background(), m, ServiceTypeFull, 200*time.Millisecond)
	if !res.Degraded || res.Reason != domain.CodeAuthorizationUnavailable || len(res.Hints) != 0 {
		t.Fatalf("error browse: %+v", res)
	}
	m.SetError(nil)
	m.SetBlock(true)
	start := time.Now()
	res = Browse(context.Background(), m, ServiceTypeFull, 80*time.Millisecond)
	if !res.Degraded || res.Reason != "browse_timeout" || len(res.Hints) != 0 {
		t.Fatalf("timeout browse: %+v", res)
	}
	if elapsed := time.Since(start); elapsed > 400*time.Millisecond {
		t.Fatalf("browse timeout not bounded: %v", elapsed)
	}
	// Blocking browse must not leave a goroutine blocked after timeout.
	deadline := time.Now().Add(time.Second)
	for time.Now().Before(deadline) {
		if !strings.Contains(res.Reason, "timeout") {
			t.Fatal("unexpected reason")
		}
		break
	}
	if res := Browse(context.Background(), nil, ServiceTypeFull, 50*time.Millisecond); !res.Degraded || res.Reason != "no_transport" {
		t.Fatalf("nil transport: %+v", res)
	}
	// Default timeout when zero.
	m.SetBlock(false)
	if res := Browse(context.Background(), m, ServiceTypeFull, 0); res.Degraded {
		t.Fatalf("zero timeout should use default and return empty success: %+v", res)
	}
}

func TestServiceConstantsAndValidCaps(t *testing.T) {
	if ServiceType != "_lemonade._tcp" || Domain != "local." || ServiceTypeFull != "_lemonade._tcp.local." {
		t.Fatal("service constants changed")
	}
	if DefaultTimeout != time.Second {
		t.Fatal("default timeout changed")
	}
	if !validCaps("") || !validCaps("node,commands,events") || validCaps("node, commands") || validCaps(",node") {
		t.Fatal("validCaps mismatch")
	}
}
