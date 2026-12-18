package e2e

import (
	"encoding/json"
	"net/http"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/lemonade-app/lemonade/internal/domain"
	"github.com/lemonade-app/lemonade/internal/localspace"
)

func withRelay(relay *relayHandle, pki *relayPKI) func(*mobileNode) {
	tokenFile := filepath.Join(relay.dir, "token")
	return func(n *mobileNode) {
		n.extra = append(n.extra,
			"--relay-url", relay.url,
			"--relay-ca", pki.caFile,
			"--relay-token-file", tokenFile)
	}
}

func TestMobileCompanionPathPriorityTailscaleAndLAN(t *testing.T) {
	// Tailscale reachable: tailscale direct is selected before LAN.
	installFakeTailscale(t, `echo '{"BackendState":"Running","Self":{"Online":true,"TailscaleIPs":["100.64.0.1"]}}'`)
	b := newMobileBase(t, "Tailscale Home")
	node := b.startNode("alpha", withDirect, withTailscale)
	h := b.startMobile("ts")
	b.pairMobile(h, "owner", domain.NodeScope{All: true})
	res := h.mustPost("/api/connect", map[string]any{"node_id": node.nodeID})
	if str(res, "kind") != string(localspace.ConnectionTailscale) || str(res, "source") != "directory" {
		t.Fatalf("tailscale connect=%v", res)
	}
	if str(res, "user_text") != "安全直连" || str(res, "downgrade_reason") != "" {
		t.Fatalf("tailscale user text=%v", res)
	}
	diag := objField(res, "diagnostics")
	if diag == nil || !boolean(diag, "redacted") {
		t.Fatalf("tailscale diagnostics=%v", res)
	}
	attempts, _ := json.Marshal(diag["attempts"])
	if !strings.Contains(string(attempts), "tailscale/directory:ok") || strings.Contains(string(attempts), "lan/") {
		t.Fatalf("tailscale attempts=%s", attempts)
	}
	if num(res, "budget_used_ms") > 5000 || num(res, "budget_used_ms") < 0 {
		t.Fatalf("tailscale budget=%v", res["budget_used_ms"])
	}
	raw, _ := json.Marshal(res)
	if strings.Contains(string(raw), node.directAddr) || strings.Contains(string(raw), node.tailAddr) {
		t.Fatalf("tailscale response leaked raw endpoint: %s", raw)
	}
	assertNoNeedles(t, "tailscale mobile log", []byte(mobileLog(h)), []byte(node.directAddr), []byte(node.tailAddr))

	// Tailscale local unavailable: LAN is selected before relay/unavailable.
	installFakeTailscale(t, `echo '{"BackendState":"Stopped"}'`)
	b2 := newMobileBase(t, "LAN Home")
	node2 := b2.startNode("beta", withDirect, withTailscale)
	h2 := b2.startMobile("lan")
	b2.pairMobile(h2, "owner", domain.NodeScope{All: true})
	res2 := h2.mustPost("/api/connect", map[string]any{"node_id": node2.nodeID})
	if str(res2, "kind") != string(localspace.ConnectionDirectLAN) || str(res2, "source") != "directory" {
		t.Fatalf("lan connect=%v", res2)
	}
	if str(res2, "user_text") != "局域网直连" {
		t.Fatalf("lan user text=%v", res2)
	}
	diag2 := objField(res2, "diagnostics")
	attempts2, _ := json.Marshal(diag2["attempts"])
	if !strings.Contains(string(attempts2), "tailscale/directory:tailscale_unavailable") ||
		!strings.Contains(string(attempts2), "lan/directory:ok") {
		t.Fatalf("lan attempts=%s", attempts2)
	}
	if strings.Contains(string(attempts2), "relay") {
		t.Fatalf("lan path used relay: %s", attempts2)
	}
	if num(res2, "budget_used_ms") > 5000 {
		t.Fatalf("lan budget=%v", res2["budget_used_ms"])
	}
	raw2, _ := json.Marshal(res2)
	if strings.Contains(string(raw2), node2.directAddr) || strings.Contains(string(raw2), node2.tailAddr) {
		t.Fatalf("lan response leaked raw endpoint: %s", raw2)
	}
	assertNoNeedles(t, "lan mobile log", []byte(mobileLog(h2)), []byte(node2.directAddr), []byte(node2.tailAddr))
}

func TestMobileCompanionPathRelayFallbackAndBudget(t *testing.T) {
	b := newMobileBase(t, "Relay Home")
	pki := newRelayPKI(t, filepath.Join(b.tmp, "pki"))
	token := "relay-token-mobile-91af"
	relay := startRelayBinary(t, b.tmp, "relay", pki, token)
	node := b.startNode("relaynode", withRelay(relay, pki))
	waitFor(t, 5*time.Second, "relay node tunnel", func() (bool, error) {
		tunnels, _, err := relayHealthCounts(relay.url, pki.tlsConfig)
		return err == nil && tunnels >= 1, err
	})
	// AP isolation / blocked direct: a blackholed LAN hint times out, then the
	// relay reserve succeeds within the overall budget.
	bh := startBlackhole(t)
	h := b.startMobile("relayphone", "--relay-url", relay.url, "--relay-ca", pki.caFile)
	hints := []map[string]string{{"node_id": node.nodeID, "kind": domain.EndpointKindLAN, "address": bh.Addr()}}
	start := time.Now()
	b.pairMobileWithQR(h, "owner", domain.NodeScope{All: true}, hints, relay.url)
	res := h.mustPost("/api/connect", map[string]any{"node_id": node.nodeID})
	elapsed := time.Since(start)
	if str(res, "kind") != string(localspace.ConnectionRelay) || str(res, "source") != "relay" {
		t.Fatalf("relay fallback=%v", res)
	}
	if !strings.Contains(str(res, "user_text"), "中继") {
		t.Fatalf("relay user text=%v", res["user_text"])
	}
	diag := objField(res, "diagnostics")
	attempts, _ := json.Marshal(diag["attempts"])
	if !strings.Contains(string(attempts), "lan/qr:") || !strings.Contains(string(attempts), "relay/relay:ok") {
		t.Fatalf("relay attempts=%s", attempts)
	}
	if !boolean(diag, "redacted") || num(res, "budget_used_ms") > 5000 {
		t.Fatalf("relay diagnostics=%v budget=%v", diag, res["budget_used_ms"])
	}
	if elapsed > 5*time.Second {
		t.Fatalf("relay fallback exceeded 5s: %v", elapsed)
	}
	raw, _ := json.Marshal(res)
	if strings.Contains(string(raw), bh.Addr()) || strings.Contains(string(raw), relay.url) || strings.Contains(string(raw), "https://") {
		t.Fatalf("relay response leaked raw endpoint/url: %s", raw)
	}
	assertNoNeedles(t, "relay mobile log", []byte(mobileLog(h)), []byte(bh.Addr()), []byte(relay.url))
	tunnels, _, err := relayHealthCounts(relay.url, pki.tlsConfig)
	if err != nil || tunnels < 1 {
		t.Fatalf("relay tunnel health tunnels=%d err=%v", tunnels, err)
	}

	// Eight direct hints all blackholed: direct budget is bounded to the 3s
	// overall budget minus the 1s relay reserve, and relay succeeds in the
	// reserve. No candidate exceeds the 8-candidate/5s hard cap.
	relay2 := startRelayBinary(t, b.tmp, "relay2", pki, "relay-token-mobile-2")
	node2 := b.startNode("relaynode2", withRelay(relay2, pki))
	waitFor(t, 5*time.Second, "relay2 node tunnel", func() (bool, error) {
		tunnels, _, err := relayHealthCounts(relay2.url, pki.tlsConfig)
		return err == nil && tunnels >= 1, err
	})
	var hints2 []map[string]string
	var holes []*blackhole
	for i := 0; i < 8; i++ {
		hole := startBlackhole(t)
		holes = append(holes, hole)
		hints2 = append(hints2, map[string]string{"node_id": node2.nodeID, "kind": domain.EndpointKindLAN, "address": hole.Addr()})
	}
	h2 := b.startMobile("relayphone2", "--relay-url", relay2.url, "--relay-ca", pki.caFile)
	b.pairMobileWithQR(h2, "owner", domain.NodeScope{All: true}, hints2, relay2.url)
	start2 := time.Now()
	res2 := h2.mustPost("/api/connect", map[string]any{"node_id": node2.nodeID})
	elapsed2 := time.Since(start2)
	if str(res2, "kind") != string(localspace.ConnectionRelay) || str(res2, "source") != "relay" {
		t.Fatalf("bounded relay fallback=%v", res2)
	}
	if elapsed2 > 5*time.Second || num(res2, "budget_used_ms") > 5000 {
		t.Fatalf("bounded relay exceeded hard cap: elapsed=%v budget=%v", elapsed2, res2["budget_used_ms"])
	}
	diag2 := objField(res2, "diagnostics")
	attempts2, _ := json.Marshal(diag2["attempts"])
	if !strings.Contains(string(attempts2), "budget_exhausted") && !strings.Contains(string(attempts2), "candidate_limit") {
		t.Fatalf("bounded relay missing budget diagnostics: %s", attempts2)
	}
	if !strings.Contains(string(attempts2), "relay/relay:ok") {
		t.Fatalf("bounded relay did not succeed in reserve: %s", attempts2)
	}
	lanAttempts := strings.Count(string(attempts2), "lan/qr:")
	if lanAttempts == 0 || lanAttempts > 8 {
		t.Fatalf("bounded relay direct attempts=%d diagnostics=%s", lanAttempts, attempts2)
	}
	if strings.Contains(string(attempts2), "relay/relay:path_unavailable") {
		t.Fatalf("relay reserve was consumed by direct phase: %s", attempts2)
	}
	raw2, _ := json.Marshal(res2)
	for _, hole := range holes {
		if strings.Contains(string(raw2), hole.Addr()) {
			t.Fatalf("bounded relay response leaked blackhole address")
		}
	}
	if strings.Contains(string(raw2), relay2.url) {
		t.Fatalf("bounded relay response leaked relay url: %s", raw2)
	}
	assertNoNeedles(t, "bounded relay log", []byte(mobileLog(h2)), []byte(relay2.url))
}

func TestMobileCompanionNoPathUnavailableAndHintsLimit(t *testing.T) {
	b := newMobileBase(t, "No Path Home")
	// Registered but never started: authorized in the directory with no
	// endpoints and no relay.
	ghostID := "node_ghost"
	ghostKeys := filepath.Join(b.tmp, "ghost-keys")
	mustRegisterNode(t, b.ctrl, b.owner, b.spaceID, ghostID, ghostKeys, "Ghost Node")
	h := b.startMobile("nopath")
	b.pairMobile(h, "owner", domain.NodeScope{All: true})
	errObj := h.expectErrorCode("/api/connect", map[string]any{"node_id": ghostID}, domain.CodePathUnavailable)
	if str(errObj, "description") == "" || str(errObj, "retained_state") == "" || !boolean(errObj, "retryable") {
		t.Fatalf("path_unavailable error=%v", errObj)
	}
	next := objField(errObj, "next_action")
	if next == nil || str(next, "kind") != "retry" || str(next, "label") == "" || str(next, "target") != "/api/connect" || !boolean(next, "enabled") {
		t.Fatalf("path_unavailable next_action=%v", errObj["next_action"])
	}
	diag := objField(errObj, "diagnostics")
	if diag == nil || !boolean(diag, "redacted") {
		t.Fatalf("path_unavailable diagnostics=%v", errObj)
	}
	proj := h.mustPost("/api/refresh", nil)
	nv := findMap(listField(proj, "nodes"), "node_id", ghostID)
	if nv == nil || boolean(nv, "online") || str(nv, "reason_code") != domain.CodePathUnavailable {
		t.Fatalf("no-path node projection=%v", nv)
	}
	if na := objField(nv, "next_action"); na == nil || str(na, "kind") != "retry" || str(na, "target") != "/api/connect" {
		t.Fatalf("no-path node next_action=%v", nv["next_action"])
	}

	// More than 8 QR hints is invalid payload; candidate count is bounded.
	many := b.startMobile("manyhints")
	token, _, _ := b.issueInvite("owner", domain.NodeScope{All: true}, 10*time.Minute)
	var hints []map[string]string
	for i := 0; i < 9; i++ {
		hints = append(hints, map[string]string{"node_id": ghostID, "kind": domain.EndpointKindLAN, "address": "127.0.0.1:450" + string(rune('0'+i))})
	}
	qr := mobileQRPayload(b.spaceID, b.authHex, token, "No Path Home", "", hints)
	many.expectErrorCode("/api/pairing/scan", map[string]any{"payload": qr}, domain.CodeInvalidPayload)
	_ = http.StatusOK
}
