package e2e

import (
	"context"
	"encoding/hex"
	"errors"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"

	"github.com/lemonade-app/lemonade/internal/client"
	"github.com/lemonade-app/lemonade/internal/discovery"
	"github.com/lemonade-app/lemonade/internal/domain"
	"github.com/lemonade-app/lemonade/internal/transport"
)

func TestE2ETransportDiscovery(t *testing.T) {
	ctx := context.Background()
	goroutineBase := runtime.NumGoroutine()
	tmp := shortDir(t)
	_, ctrlSock := startControl(t, tmp)
	ctrl := client.DialControl(ctrlSock)
	owner := newIdentity(t, filepath.Join(tmp, "owner-keys"), "dev_owner")
	initRes := mustInitSpace(t, ctrl, owner, "Discovery Space")
	spaceID := initRes.GetSpaceId()
	authPub := initRes.GetAuthorityPublicKey()
	authHex := hex.EncodeToString(authPub)
	nodeID := "node_disc"
	mustRegisterNode(t, ctrl, owner, spaceID, nodeID, filepath.Join(tmp, nodeID, "keys"), "Discovery Node")

	pki := newRelayPKI(t, filepath.Join(tmp, "pki"))
	relayToken := "relay-token-disc-5e7a"
	relay := startRelayBinary(t, tmp, "relay", pki, relayToken)
	tokenFile := filepath.Join(relay.dir, "token")
	lanAddr := freeLocalAddr(t, "127.0.0.1")
	tsAddr := freeLocalAddr(t, "127.0.0.1")
	opts := nodeOpts{controlSock: ctrlSock, spaceID: spaceID, nodeID: nodeID, authPubHex: authHex}
	opts.extra = []string{
		"--direct-listen", lanAddr, "--tailscale-listen", tsAddr,
		"--relay-url", relay.url, "--relay-ca", pki.caFile, "--relay-token-file", tokenFile,
	}
	_, _ = startNodeNamed(t, tmp, nodeID, opts)
	waitFor(t, 5*time.Second, "tunnel connected", func() (bool, error) {
		tunnels, _, err := relayHealthCounts(relay.url, pki.tlsConfig)
		return err == nil && tunnels == 1, err
	})
	dev := addSpaceDevice(t, ctrl, owner, tmp, spaceID, "dev_disc", "collaborator")
	cache := newDirectoryCache(t, dev, spaceID, authPub, ctrl, filepath.Join(tmp, "dir-cache.json"))
	waitFor(t, 5*time.Second, "directory endpoints published", func() (bool, error) {
		if err := cache.Refresh(ctx); err != nil {
			return false, err
		}
		eps, _, err := cache.Endpoints(nodeID)
		return err == nil && len(eps) == 2, nil
	})
	nodePub, err := cache.NodeX25519Public(nodeID)
	if err != nil {
		t.Fatal(err)
	}
	dirCands, _, _ := candidatesFromCache(t, cache, nodeID)
	if len(dirCands) != 2 {
		t.Fatalf("directory candidates: %+v", dirCands)
	}
	spaceShort := hex.EncodeToString(domain.SHA256(authPub))[:12]
	pk := hex.EncodeToString(domain.SHA256(nodePub))
	baseTarget := transport.PathTarget{
		SpaceID: spaceID, NodeID: nodeID, NodeX25519Public: nodePub,
		Device: credsFor(dev, 0, 0), Clock: domain.RealClock{},
	}

	// Discovery browse degradation and hint filtering.
	mem := discovery.NewMemoryTransport()
	info := discovery.ServiceInfo{
		Instance: nodeID, Space: spaceShort, NodeID: nodeID, Caps: "node,commands,events", PK: pk,
		Host: "127.0.0.1", Port: 4242,
	}
	actx, acancel := context.WithCancel(ctx)
	annCh := make(chan error, 1)
	go func() { annCh <- mem.Announce(actx, info) }()
	var announced discovery.BrowseResult
	waitFor(t, 2*time.Second, "memory announce visible", func() (bool, error) {
		announced = discovery.Browse(ctx, mem, discovery.ServiceTypeFull, 500*time.Millisecond)
		return !announced.Degraded && len(announced.Hints) == 1, nil
	})
	hint := announced.Hints[0]
	if hint.Space != spaceShort || hint.NodeID != nodeID || hint.PK != pk || hint.Address != "127.0.0.1:4242" {
		t.Fatalf("announced hint: %+v", hint)
	}
	if got := discovery.FilterHints(announced.Hints, spaceShort, nodeID, pk); len(got) != 1 {
		t.Fatalf("matching hints filtered out: %+v", got)
	}
	if got := discovery.FilterHints(announced.Hints, "000000000000", nodeID, pk); len(got) != 0 {
		t.Fatalf("wrong space hint accepted: %+v", got)
	}
	if got := discovery.FilterHints(announced.Hints, spaceShort, "other_node", pk); len(got) != 0 {
		t.Fatalf("wrong node hint accepted: %+v", got)
	}
	if got := discovery.FilterHints(announced.Hints, spaceShort, nodeID, "deadbeef"); len(got) != 0 {
		t.Fatalf("wrong pk hint accepted: %+v", got)
	}
	hintCands := discovery.HintCandidates(discovery.FilterHints(announced.Hints, spaceShort, nodeID, pk))
	if len(hintCands) != 1 || hintCands[0].Kind != "lan" || hintCands[0].Source != "mdns" || hintCands[0].Address != "127.0.0.1:4242" {
		t.Fatalf("hint candidates: %+v", hintCands)
	}
	acancel()
	if err := <-annCh; err != nil {
		t.Fatalf("announce shutdown: %v", err)
	}
	mem.SetBlock(true)
	blockStart := time.Now()
	blocked := discovery.Browse(ctx, mem, discovery.ServiceTypeFull, 200*time.Millisecond)
	if !blocked.Degraded || blocked.Reason != "browse_timeout" {
		t.Fatalf("blocked browse: %+v", blocked)
	}
	if d := time.Since(blockStart); d > time.Second {
		t.Fatalf("blocked browse exceeded timeout budget: %v", d)
	}
	mem.SetBlock(false)
	mem.SetError(errors.New("multicast send failed"))
	if res := discovery.Browse(ctx, mem, discovery.ServiceTypeFull, 200*time.Millisecond); !res.Degraded || res.Reason != "browse_failed" {
		t.Fatalf("failed browse: %+v", res)
	}
	mem.SetError(domain.Err(domain.CodePathUnavailable))
	if res := discovery.Browse(ctx, mem, discovery.ServiceTypeFull, 200*time.Millisecond); !res.Degraded || res.Reason != domain.CodePathUnavailable {
		t.Fatalf("coded browse failure: %+v", res)
	}
	mem.SetError(nil)

	// Blocked Discover is bounded by the discovery budget, and its reason is
	// preserved on direct success, relay success and path_unavailable.
	blockingDiscover := func(dctx context.Context) (transport.DiscoverResult, error) {
		<-dctx.Done()
		return transport.DiscoverResult{}, dctx.Err()
	}
	discBudget := transport.PathBudget{OverallTimeout: 3 * time.Second, RelayReserve: time.Second, DiscoveryTimeout: 300 * time.Millisecond}
	directTarget := baseTarget
	directTarget.Candidates = []transport.DirectCandidate{{Kind: "lan", Source: "directory", Address: lanAddr}}
	directTarget.RelayURL = relay.url
	directTarget.RelayTLSConfig = pki.tlsConfig
	directTarget.Discover = blockingDiscover
	directTarget.Budget = discBudget
	start := time.Now()
	directRes, err := transport.SelectPath(ctx, directTarget)
	if err != nil {
		t.Fatalf("direct with blocked discover: %v attempts=%+v", err, directRes.Attempts)
	}
	if directRes.Kind != domain.EndpointKindLAN || directRes.Source != "directory" {
		t.Fatalf("direct path: %+v", directRes)
	}
	if !directRes.Discovery.Attempted || !directRes.Discovery.Degraded || directRes.Discovery.Reason != "discovery_timeout" {
		t.Fatalf("direct discovery info: %+v", directRes.Discovery)
	}
	if d := time.Since(start); d > 2*time.Second {
		t.Fatalf("direct with blocked discover too slow: %v", d)
	}
	closePathResult(directRes)

	closedAddr := freeLocalAddr(t, "127.0.0.1")
	relayTarget := directTarget
	relayTarget.Candidates = []transport.DirectCandidate{{Kind: "lan", Source: "directory", Address: closedAddr}}
	start = time.Now()
	relayRes, err := transport.SelectPath(ctx, relayTarget)
	if err != nil {
		t.Fatalf("relay with blocked discover: %v attempts=%+v", err, relayRes.Attempts)
	}
	if relayRes.Kind != "relay" || relayRes.Source != "relay" {
		t.Fatalf("relay path: %+v", relayRes)
	}
	if !relayRes.Discovery.Degraded || relayRes.Discovery.Reason != "discovery_timeout" {
		t.Fatalf("relay discovery info: %+v", relayRes.Discovery)
	}
	if len(relayRes.Attempts) != 2 || relayRes.Attempts[0].Success || relayRes.Attempts[0].ErrorCode != domain.CodePathUnavailable ||
		!relayRes.Attempts[1].Success || relayRes.Attempts[1].Kind != "relay" || relayRes.Attempts[1].ErrorCode != "ok" {
		t.Fatalf("relay attempts: %+v", relayRes.Attempts)
	}
	if d := time.Since(start); d > 2*time.Second {
		t.Fatalf("relay with blocked discover too slow: %v", d)
	}
	closePathResult(relayRes)

	mem.SetBlock(true)
	browseDiscover := func(dctx context.Context) (transport.DiscoverResult, error) {
		br := discovery.Browse(dctx, mem, discovery.ServiceTypeFull, 300*time.Millisecond)
		cands := make([]transport.DirectCandidate, 0, len(br.Hints))
		for _, hc := range discovery.HintCandidates(br.Hints) {
			cands = append(cands, transport.DirectCandidate{Kind: hc.Kind, Source: hc.Source, Address: hc.Address})
		}
		return transport.DiscoverResult{Degraded: br.Degraded, Reason: br.Reason, Candidates: cands}, nil
	}
	browseTarget := baseTarget
	browseTarget.RelayURL = relay.url
	browseTarget.RelayTLSConfig = pki.tlsConfig
	browseTarget.Discover = browseDiscover
	browseTarget.Budget = transport.PathBudget{OverallTimeout: 3 * time.Second, RelayReserve: time.Second, DiscoveryTimeout: time.Second}
	browseRes, err := transport.SelectPath(ctx, browseTarget)
	if err != nil {
		t.Fatalf("browse degraded relay: %v attempts=%+v", err, browseRes.Attempts)
	}
	if browseRes.Kind != "relay" || !browseRes.Discovery.Degraded || browseRes.Discovery.Reason != "browse_timeout" {
		t.Fatalf("browse degraded result: %+v discovery=%+v", browseRes, browseRes.Discovery)
	}
	if len(browseRes.Attempts) != 1 || !browseRes.Attempts[0].Success || browseRes.Attempts[0].Kind != "relay" {
		t.Fatalf("browse degraded attempts: %+v", browseRes.Attempts)
	}
	closePathResult(browseRes)
	mem.SetBlock(false)

	noRelayTarget := baseTarget
	noRelayTarget.Discover = blockingDiscover
	noRelayTarget.Budget = transport.PathBudget{OverallTimeout: 2 * time.Second, RelayReserve: 500 * time.Millisecond, DiscoveryTimeout: 200 * time.Millisecond}
	noRelayRes, err := transport.SelectPath(ctx, noRelayTarget)
	if err == nil {
		t.Fatal("no-relay blocked discover unexpectedly succeeded")
	}
	if de, ok := domain.AsError(err); !ok || de.Code != domain.CodePathUnavailable {
		t.Fatalf("no-relay error: %v", err)
	}
	if !noRelayRes.Discovery.Degraded || noRelayRes.Discovery.Reason != "discovery_timeout" || len(noRelayRes.Attempts) != 0 {
		t.Fatalf("no-relay diagnostics: %+v discovery=%+v", noRelayRes.Attempts, noRelayRes.Discovery)
	}

	// Tailscale -> LAN (mdns, qr, directory, cache) -> relay ordering.
	installFakeTailscale(t, `echo '{"BackendState":"Running","Self":{"Online":true,"TailscaleIPs":["100.64.0.1"]}}'`)
	tsFirst := baseTarget
	tsFirst.Candidates = []transport.DirectCandidate{
		{Kind: "lan", Source: "cache", Address: lanAddr},
		{Kind: "lan", Source: "directory", Address: lanAddr},
		{Kind: "tailscale", Source: "qr", Address: tsAddr},
		{Kind: "lan", Source: "qr", Address: lanAddr},
		{Kind: "lan", Source: "mdns", Address: lanAddr},
	}
	tsFirst.RelayURL = relay.url
	tsFirst.RelayTLSConfig = pki.tlsConfig
	tsRes, err := transport.SelectPath(ctx, tsFirst)
	if err != nil {
		t.Fatalf("tailscale first: %v attempts=%+v", err, tsRes.Attempts)
	}
	if tsRes.Kind != domain.EndpointKindTailscale || tsRes.Source != "qr" || len(tsRes.Attempts) != 1 {
		t.Fatalf("tailscale first result: %+v attempts=%+v", tsRes, tsRes.Attempts)
	}
	closePathResult(tsRes)
	tsDirTarget := baseTarget
	tsDirTarget.Candidates = []transport.DirectCandidate{
		{Kind: "lan", Source: "cache", Address: lanAddr},
		{Kind: "tailscale", Source: "directory", Address: tsAddr},
	}
	tsDirRes, err := transport.SelectPath(ctx, tsDirTarget)
	if err != nil {
		t.Fatalf("tailscale directory source: %v", err)
	}
	if tsDirRes.Kind != domain.EndpointKindTailscale || tsDirRes.Source != "directory" {
		t.Fatalf("tailscale directory source result: %+v", tsDirRes)
	}
	closePathResult(tsDirRes)

	installFakeTailscale(t, `echo '{"BackendState":"Stopped","Self":{"Online":false,"TailscaleIPs":[]}}'`)
	orderTarget := baseTarget
	orderTarget.Candidates = []transport.DirectCandidate{
		{Kind: "lan", Source: "cache", Address: closedAddr},
		{Kind: "tailscale", Source: "qr", Address: tsAddr},
		{Kind: "lan", Source: "directory", Address: closedAddr},
		{Kind: "lan", Source: "qr", Address: closedAddr},
		{Kind: "lan", Source: "mdns", Address: closedAddr},
	}
	orderTarget.RelayURL = relay.url
	orderTarget.RelayTLSConfig = pki.tlsConfig
	orderRes, err := transport.SelectPath(ctx, orderTarget)
	if err != nil {
		t.Fatalf("ordered fallback: %v attempts=%+v", err, orderRes.Attempts)
	}
	if orderRes.Kind != "relay" || orderRes.Source != "relay" {
		t.Fatalf("ordered fallback result: %+v", orderRes)
	}
	type wantAttempt struct {
		kind, source, code string
		success            bool
	}
	wantOrder := []wantAttempt{
		{"tailscale", "qr", "tailscale_unavailable", false},
		{"lan", "mdns", domain.CodePathUnavailable, false},
		{"lan", "qr", domain.CodePathUnavailable, false},
		{"lan", "directory", domain.CodePathUnavailable, false},
		{"lan", "cache", domain.CodePathUnavailable, false},
		{"relay", "relay", "ok", true},
	}
	if len(orderRes.Attempts) != len(wantOrder) {
		t.Fatalf("ordered attempts count: %+v", orderRes.Attempts)
	}
	for i, want := range wantOrder {
		got := orderRes.Attempts[i]
		if got.NodeID != nodeID || got.Kind != want.kind || got.Source != want.source || got.Success != want.success || got.ErrorCode != want.code {
			t.Fatalf("attempt %d: got %+v want %+v", i, got, want)
		}
		if len(got.AddressDigest) != 12 || strings.Contains(got.AddressDigest, "127.0.0.1") {
			t.Fatalf("attempt %d digest: %q", i, got.AddressDigest)
		}
	}
	closePathResult(orderRes)

	installFakeTailscale(t, `sleep 5`)
	hungTarget := baseTarget
	hungTarget.Candidates = []transport.DirectCandidate{
		{Kind: "tailscale", Source: "qr", Address: tsAddr},
		{Kind: "lan", Source: "directory", Address: lanAddr},
	}
	hungTarget.Budget = transport.PathBudget{TailscaleTimeout: 200 * time.Millisecond}
	start = time.Now()
	hungRes, err := transport.SelectPath(ctx, hungTarget)
	if err != nil {
		t.Fatalf("hung tailscale fallback: %v attempts=%+v", err, hungRes.Attempts)
	}
	if hungRes.Kind != domain.EndpointKindLAN || hungRes.Source != "directory" {
		t.Fatalf("hung tailscale result: %+v", hungRes)
	}
	if len(hungRes.Attempts) != 2 || hungRes.Attempts[0].ErrorCode != "tailscale_unavailable" || !hungRes.Attempts[1].Success {
		t.Fatalf("hung tailscale attempts: %+v", hungRes.Attempts)
	}
	if d := time.Since(start); d > 1500*time.Millisecond {
		t.Fatalf("hung tailscale fallback too slow: %v", d)
	}
	closePathResult(hungRes)

	// Eight unreachable direct candidates still fall back to the reachable
	// relay within the 3s overall budget (upper bound 5s).
	bh := startBlackhole(t)
	eight := make([]transport.DirectCandidate, 0, 8)
	for _, src := range []string{"mdns", "qr", "directory", "cache", "mdns", "qr", "directory", "cache"} {
		eight = append(eight, transport.DirectCandidate{Kind: "lan", Source: src, Address: bh.Addr()})
	}
	bhTarget := baseTarget
	bhTarget.Candidates = eight
	bhTarget.RelayURL = relay.url
	bhTarget.RelayTLSConfig = pki.tlsConfig
	start = time.Now()
	bhRes, err := transport.SelectPath(ctx, bhTarget)
	elapsed := time.Since(start)
	if err != nil {
		t.Fatalf("8 blackhole fallback: %v attempts=%+v", err, bhRes.Attempts)
	}
	if bhRes.Kind != "relay" || bhRes.Source != "relay" {
		t.Fatalf("8 blackhole result: %+v", bhRes)
	}
	if len(bhRes.Attempts) != 9 {
		t.Fatalf("8 blackhole attempts: %d %+v", len(bhRes.Attempts), bhRes.Attempts)
	}
	last := bhRes.Attempts[8]
	if last.Kind != "relay" || last.Source != "relay" || !last.Success || last.ErrorCode != "ok" {
		t.Fatalf("relay attempt: %+v", last)
	}
	budgetExhausted, directFailed := 0, 0
	for i, a := range bhRes.Attempts[:8] {
		if a.NodeID != nodeID || a.Kind != "lan" || a.Success || len(a.AddressDigest) != 12 {
			t.Fatalf("direct attempt %d: %+v", i, a)
		}
		switch a.ErrorCode {
		case "budget_exhausted":
			budgetExhausted++
		case domain.CodePathUnavailable:
			directFailed++
		default:
			t.Fatalf("direct attempt %d unexpected code: %+v", i, a)
		}
	}
	if budgetExhausted == 0 || directFailed == 0 {
		t.Fatalf("expected budget_exhausted and path_unavailable attempts: %+v", bhRes.Attempts)
	}
	if elapsed > 3*time.Second {
		t.Fatalf("8 blackhole fallback exceeded 3s budget: %v attempts=%+v", elapsed, bhRes.Attempts)
	}
	closePathResult(bhRes)
	waitFor(t, 3*time.Second, "blackhole connections closed", func() (bool, error) {
		return bh.Active() == 0, nil
	})

	// All direct candidates unreachable and no relay returns path_unavailable
	// with full attempt diagnostics.
	noRelayBH := baseTarget
	noRelayBH.Candidates = []transport.DirectCandidate{
		{Kind: "lan", Source: "mdns", Address: bh.Addr()},
		{Kind: "lan", Source: "cache", Address: bh.Addr()},
	}
	noRelayBH.Budget = transport.PathBudget{OverallTimeout: time.Second, RelayReserve: 200 * time.Millisecond, CandidateTimeout: 100 * time.Millisecond}
	failRes, err := transport.SelectPath(ctx, noRelayBH)
	if err == nil {
		t.Fatal("unreachable candidates without relay unexpectedly succeeded")
	}
	if de, ok := domain.AsError(err); !ok || de.Code != domain.CodePathUnavailable {
		t.Fatalf("unreachable error: %v", err)
	}
	if failRes.NodeID != nodeID || len(failRes.Attempts) != 2 {
		t.Fatalf("unreachable result: %+v attempts=%+v", failRes, failRes.Attempts)
	}
	for i, a := range failRes.Attempts {
		if a.Success || a.ErrorCode != domain.CodePathUnavailable || a.NodeID != nodeID || a.Kind != "lan" || len(a.AddressDigest) != 12 {
			t.Fatalf("unreachable attempt %d: %+v", i, a)
		}
	}
	waitFor(t, 3*time.Second, "blackhole connections closed after failure", func() (bool, error) {
		return bh.Active() == 0, nil
	})
	bh.Close()
	waitGoroutines(t, goroutineBase, 15)
}
