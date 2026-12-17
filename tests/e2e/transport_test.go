package e2e

import (
	"context"
	"encoding/hex"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
	"time"

	"github.com/lemonade-app/lemonade/internal/client"
	"github.com/lemonade-app/lemonade/internal/domain"
	lemonadev1 "github.com/lemonade-app/lemonade/internal/protocol/gen/lemonade/v1"
	"github.com/lemonade-app/lemonade/internal/protocol/gen/lemonade/v1/lemonadev1connect"
	"github.com/lemonade-app/lemonade/internal/transport"
)

func nodeFromPath(t *testing.T, res *transport.PathResult) *client.Node {
	t.Helper()
	if res == nil || res.HTTPClient == nil {
		t.Fatal("path result missing HTTPClient")
	}
	return client.NewNodeFromRaw(lemonadev1connect.NewNodeServiceClient(res.HTTPClient, "http://node"))
}

func getDirectorySnapshot(ctrl *client.Control, dev *client.Identity, spaceID string, authPub []byte) (*domain.DirectorySnapshot, error) {
	now := time.Now().UnixMilli()
	rr, err := dev.SignedReadRequest(domain.SignerKindDevice, spaceID, domain.TargetServiceControl, domain.RequestKindDirectorySnapshot, spaceID, nil, now, now+5*60*1000)
	if err != nil {
		return nil, err
	}
	ss, err := ctrl.GetDirectorySnapshot(context.Background(), rr)
	if err != nil {
		return nil, err
	}
	return domain.VerifyDirectorySnapshot(authPub, ss.Blob, ss.Signature)
}

func startPlainSession(t *testing.T, node *client.Node, dev *client.Identity, spaceID, nodeID string) (string, *lemonadev1.SubmitCommandResponse) {
	t.Helper()
	now := time.Now().UnixMilli()
	scenario := []byte(`{"mode":"plain","assistant":"assistant-ok"}`)
	payload := domain.EncodeSessionStartPayload(domain.SessionStartPayload{Adapter: "fake", Scenario: scenario})
	env, err := dev.SignedCommand(spaceID, domain.NewID("cmd"), domain.CommandTypeSessionStart, domain.CommandTarget{NodeID: nodeID}, domain.CommandPreconditions{}, payload, now, now+5*60*1000)
	if err != nil {
		t.Fatal(err)
	}
	res := submitCommand(t, node, env)
	if res.GetSessionId() == "" {
		t.Fatalf("plain session.start returned no session id: %+v", res)
	}
	return res.GetSessionId(), res
}

type sessionFlowSummary struct {
	StartStatus   string
	PromptStatus  string
	PromptOutcome string
	DupSameID     bool
	DupStatus     string
	ConflictCode  string
	SnapshotState string
	EventTypes    []string
	BadReadCode   string
}

func runSessionFlow(t *testing.T, node *client.Node, dev *client.Identity, spaceID, nodeID, toolCallID string) sessionFlowSummary {
	t.Helper()
	var s sessionFlowSummary
	sessionID, _, startRes := startToolSession(t, node, dev, spaceID, nodeID, toolCallID, "Run demo action")
	s.StartStatus = startRes.GetStatus()
	if startRes.GetStatus() == domain.CommandRejected {
		t.Fatalf("session.start rejected: %s", startRes.GetReasonCode())
	}
	waitSessionStateIn(t, node, dev, spaceID, sessionID, []string{domain.IncarnationRunning, domain.IncarnationWaitingInput}, 5*time.Second)
	promptRes, promptEnv := sendPrompt(t, node, dev, spaceID, nodeID, sessionID, "please run the demo")
	s.PromptStatus = promptRes.GetStatus()
	s.PromptOutcome = promptRes.GetOutcome()
	if promptRes.GetStatus() == domain.CommandRejected {
		t.Fatalf("send_prompt rejected: %s", promptRes.GetReasonCode())
	}
	snapWait := waitSessionState(t, node, dev, spaceID, sessionID, domain.IncarnationWaitingApproval, 5*time.Second)
	if len(snapWait.GetPendingApprovals()) != 1 {
		t.Fatalf("expected one pending approval, got %d", len(snapWait.GetPendingApprovals()))
	}
	resolveApproval(t, node, dev, spaceID, nodeID, sessionID, snapWait.GetPendingApprovals()[0].GetApprovalId(), "approve")
	snapFinal := waitSessionState(t, node, dev, spaceID, sessionID, domain.IncarnationWaitingInput, 5*time.Second)
	s.SnapshotState = snapFinal.GetSession().GetState()
	events := collectEvents(t, node, dev, spaceID, sessionID, 0, func(e *lemonadev1.EventView) bool {
		return e.GetType() == "tool.completed"
	}, 5*time.Second)
	for _, e := range events {
		s.EventTypes = append(s.EventTypes, e.GetType())
	}
	dupRes := submitCommand(t, node, promptEnv)
	s.DupSameID = dupRes.GetCommandId() == promptRes.GetCommandId()
	s.DupStatus = dupRes.GetStatus()
	conflictEnv := promptEnv
	conflictEnv.Payload = domain.EncodeSessionSendPromptPayload(domain.SessionSendPromptPayload{Text: "different payload"})
	conflictEnv.PayloadHash = domain.SHA256(conflictEnv.Payload)
	if err := domain.SignCommandEnvelope(dev.EdPriv, &conflictEnv); err != nil {
		t.Fatal(err)
	}
	if _, err := node.SubmitCommand(context.Background(), conflictEnv); err == nil {
		t.Fatal("conflicting command id accepted")
	} else {
		s.ConflictCode = connectErrCode(err)
	}
	badRR := deviceReadReq(t, dev, spaceID, domain.TargetServiceNode, domain.RequestKindSession, sessionID, 5*time.Minute)
	if _, err := node.GetSnapshot(context.Background(), badRR, sessionID, sessionID); err == nil {
		t.Fatal("wrong read kind accepted")
	} else {
		s.BadReadCode = connectErrCode(err)
	}
	return s
}

func assertFlowConsistent(t *testing.T, label string, want, got sessionFlowSummary) {
	t.Helper()
	if want.StartStatus != got.StartStatus || want.PromptStatus != got.PromptStatus || want.PromptOutcome != got.PromptOutcome ||
		want.DupSameID != got.DupSameID || want.DupStatus != got.DupStatus || want.ConflictCode != got.ConflictCode ||
		want.SnapshotState != got.SnapshotState || want.BadReadCode != got.BadReadCode || !reflect.DeepEqual(want.EventTypes, got.EventTypes) {
		t.Fatalf("%s flow differs from local socket:\nlocal=%+v\n%s=%+v", label, want, label, got)
	}
}

func TestE2ETransport(t *testing.T) {
	ctx := context.Background()
	tmp := shortDir(t)
	ctrlProc, ctrlSock := startControl(t, tmp)
	_ = ctrlProc
	ctrl := client.DialControl(ctrlSock)
	owner := newIdentity(t, filepath.Join(tmp, "owner-keys"), "dev_owner")
	initRes := mustInitSpace(t, ctrl, owner, "Transport Space")
	spaceID := initRes.GetSpaceId()
	authPub := initRes.GetAuthorityPublicKey()
	authHex := hex.EncodeToString(authPub)
	baseOpts := nodeOpts{controlSock: ctrlSock, spaceID: spaceID, authPubHex: authHex}

	// Default daemon opens no TCP listener.
	defaultNode := "node_default"
	mustRegisterNode(t, ctrl, owner, spaceID, defaultNode, filepath.Join(tmp, defaultNode, "keys"), "Default Node")
	defaultProc, _ := startNodeNamed(t, tmp, defaultNode, nodeOpts{controlSock: ctrlSock, spaceID: spaceID, nodeID: defaultNode, authPubHex: authHex})
	assertNoTCPListen(t, defaultProc)

	// Relay startup requires token and TLS certificate/key.
	pki := newRelayPKI(t, filepath.Join(tmp, "pki"))
	otherPKI := newRelayPKI(t, filepath.Join(tmp, "other-pki"))
	relayToken := "relay-token-e2e-6f2b1c"
	relay1 := startRelayBinary(t, tmp, "relay1", pki, relayToken)
	relayTokenFile := filepath.Join(relay1.dir, "token")

	runBinaryExpectFailure(t, "lemonade-relay", []string{
		"--listen", freeLocalAddr(t, "127.0.0.1"), "--tls-cert-file", pki.certFile, "--tls-key-file", pki.keyFile,
	}, envWithoutToken())
	runBinaryExpectFailure(t, "lemonade-relay", []string{
		"--listen", freeLocalAddr(t, "127.0.0.1"), "--tls-cert-file", filepath.Join(tmp, "missing.crt"),
		"--tls-key-file", pki.keyFile, "--relay-token-file", relayTokenFile,
	}, envWithoutToken())

	// Relay-only daemon: outbound tunnel only, no inbound TCP listener.
	relayOnlyNode := "node_relayonly"
	mustRegisterNode(t, ctrl, owner, spaceID, relayOnlyNode, filepath.Join(tmp, relayOnlyNode, "keys"), "Relay Only")
	relayOnlyOpts := baseOpts
	relayOnlyOpts.nodeID = relayOnlyNode
	relayOnlyOpts.extra = []string{"--relay-url", relay1.url, "--relay-ca", pki.caFile, "--relay-token-file", relayTokenFile}
	relayOnlyProc, _ := startNodeNamed(t, tmp, relayOnlyNode, relayOnlyOpts)
	waitFor(t, 5*time.Second, "relay-only tunnel", func() (bool, error) {
		tunnels, _, err := relayHealthCounts(relay1.url, pki.tlsConfig)
		return err == nil && tunnels >= 1, err
	})
	assertNoTCPListen(t, relayOnlyProc)

	// Daemon configured with an untrusted relay CA never registers a tunnel.
	badCANode := "node_badca"
	mustRegisterNode(t, ctrl, owner, spaceID, badCANode, filepath.Join(tmp, badCANode, "keys"), "Bad CA")
	badCAOpts := baseOpts
	badCAOpts.nodeID = badCANode
	badCAOpts.extra = []string{"--relay-url", relay1.url, "--relay-ca", otherPKI.caFile, "--relay-token-file", relayTokenFile}
	_, _ = startNodeNamed(t, tmp, badCANode, badCAOpts)
	time.Sleep(700 * time.Millisecond)
	if tunnels, _, err := relayHealthCounts(relay1.url, pki.tlsConfig); err != nil || tunnels != 1 {
		t.Fatalf("bad-CA daemon registered tunnel: tunnels=%d err=%v", tunnels, err)
	}

	// Main daemon with explicit LAN and Tailscale listeners plus relay tunnel.
	lanHost := pickLANHost(t)
	lanAddr := freeLocalAddr(t, lanHost)
	tsAddr := freeLocalAddr(t, "127.0.0.1")
	if lanAddr == tsAddr {
		t.Fatal("LAN and Tailscale listeners must differ")
	}
	mainNode := "node_main"
	mustRegisterNode(t, ctrl, owner, spaceID, mainNode, filepath.Join(tmp, mainNode, "keys"), "Main Node")
	mainOpts := baseOpts
	mainOpts.nodeID = mainNode
	mainOpts.extra = []string{
		"--direct-listen", lanAddr, "--tailscale-listen", tsAddr,
		"--relay-url", relay1.url, "--relay-ca", pki.caFile, "--relay-token-file", relayTokenFile,
		"--mdns",
	}
	mainProc, mainSock := startNodeNamed(t, tmp, mainNode, mainOpts)
	assertTCPListenContains(t, mainProc, lanAddr, tsAddr)
	waitFor(t, 5*time.Second, "main tunnel", func() (bool, error) {
		tunnels, _, err := relayHealthCounts(relay1.url, pki.tlsConfig)
		return err == nil && tunnels == 2, err
	})

	// Tailscale-only listener with --mdns must not announce.
	tsOnlyNode := "node_tsonly"
	mustRegisterNode(t, ctrl, owner, spaceID, tsOnlyNode, filepath.Join(tmp, tsOnlyNode, "keys"), "TS Only")
	tsOnlyAddr := freeLocalAddr(t, "127.0.0.1")
	tsOnlyOpts := baseOpts
	tsOnlyOpts.nodeID = tsOnlyNode
	tsOnlyOpts.extra = []string{"--tailscale-listen", tsOnlyAddr, "--mdns"}
	tsOnlyProc, _ := startNodeNamed(t, tmp, tsOnlyNode, tsOnlyOpts)
	time.Sleep(300 * time.Millisecond)
	assertNoUDP(t, tsOnlyProc)
	if strings.Contains(tsOnlyProc.log.String(), "mdns_announce_degraded") || strings.Contains(tsOnlyProc.log.String(), "mdns") {
		t.Fatalf("tailscale-only daemon attempted mDNS announce:\n%s", tsOnlyProc.log.String())
	}
	assertTCPListenContains(t, tsOnlyProc, tsOnlyAddr)

	// Device joins the space; directory cache pins node key and endpoint hints.
	devAlpha := addSpaceDevice(t, ctrl, owner, tmp, spaceID, "dev_alpha", "collaborator")

	var mainEndpoints []domain.EndpointHint
	waitFor(t, 5*time.Second, "published node endpoints", func() (bool, error) {
		snap, err := getDirectorySnapshot(ctrl, devAlpha, spaceID, authPub)
		if err != nil {
			return false, err
		}
		mainEndpoints = nil
		for _, n := range snap.Nodes {
			if n.NodeID == mainNode {
				mainEndpoints = append([]domain.EndpointHint(nil), n.Endpoints...)
			}
		}
		return len(mainEndpoints) == 2, nil
	})
	endpointKinds := map[string]string{}
	for _, ep := range mainEndpoints {
		endpointKinds[ep.Address] = ep.Kind
	}
	if endpointKinds[lanAddr] != domain.EndpointKindLAN || endpointKinds[tsAddr] != domain.EndpointKindTailscale {
		t.Fatalf("snapshot endpoints do not match listeners: %+v", mainEndpoints)
	}

	cachePath := filepath.Join(tmp, "directory-cache.json")
	cache := newDirectoryCache(t, devAlpha, spaceID, authPub, ctrl, cachePath)
	if err := cache.Refresh(ctx); err != nil {
		t.Fatalf("directory cache refresh: %v", err)
	}
	if cache.Source() != "directory" {
		t.Fatalf("cache source: %s", cache.Source())
	}
	if fi, err := os.Stat(cachePath); err != nil || fi.Mode().Perm() != 0o600 {
		t.Fatalf("directory cache file mode: %v %v", fi, err)
	}
	scanFiles(t, "directory cache", []string{cachePath}, devAlpha.EdPriv, devAlpha.XPriv, owner.EdPriv)
	dirCands, nodePub, source := candidatesFromCache(t, cache, mainNode)
	if source != "directory" || len(dirCands) != 2 {
		t.Fatalf("directory candidates: source=%s %+v", source, dirCands)
	}
	if len(nodePub) != 32 {
		t.Fatalf("node x25519 public length: %d", len(nodePub))
	}
	if cache.SpaceShortFingerprint() == "" {
		t.Fatal("missing space short fingerprint")
	}

	// Tailscale wins over LAN and directory/cache/QR sources are preserved.
	installFakeTailscale(t, `echo '{"BackendState":"Running","Self":{"Online":true,"TailscaleIPs":["100.64.0.1"]}}'`)
	baseTarget := transport.PathTarget{
		SpaceID: spaceID, NodeID: mainNode, NodeX25519Public: nodePub,
		Device: credsFor(devAlpha, 0, 0), Clock: domain.RealClock{},
	}
	selectOK := func(target transport.PathTarget) *transport.PathResult {
		t.Helper()
		res, err := transport.SelectPath(ctx, target)
		if err != nil {
			t.Fatalf("select path: %v attempts=%+v", err, res.Attempts)
		}
		return res
	}

	res := selectOK(transport.PathTarget{
		SpaceID: spaceID, NodeID: mainNode, NodeX25519Public: nodePub, Device: credsFor(devAlpha, 0, 0),
		Clock: domain.RealClock{}, Candidates: dirCands,
	})
	if res.Kind != domain.EndpointKindTailscale || res.Source != "directory" || res.NodeID != mainNode {
		t.Fatalf("directory tailscale path: %+v", res)
	}
	if err := res.Conn.Ping(ctx); err != nil {
		t.Fatalf("tailscale path ping: %v", err)
	}
	closePathResult(res)

	res = selectOK(transport.PathTarget{
		SpaceID: spaceID, NodeID: mainNode, NodeX25519Public: nodePub, Device: credsFor(devAlpha, 0, 0),
		Clock: domain.RealClock{}, Candidates: []transport.DirectCandidate{{Kind: "tailscale", Source: "qr", Address: tsAddr}},
	})
	if res.Kind != domain.EndpointKindTailscale || res.Source != "qr" {
		t.Fatalf("qr tailscale path: %+v", res)
	}
	closePathResult(res)

	cache2 := newDirectoryCache(t, devAlpha, spaceID, authPub, ctrl, cachePath)
	if cache2.Source() != "cache" {
		t.Fatalf("reloaded cache source: %s", cache2.Source())
	}
	cacheCands, cachePub, cacheSource := candidatesFromCache(t, cache2, mainNode)
	if cacheSource != "cache" || len(cacheCands) != 2 {
		t.Fatalf("cache candidates: source=%s %+v", cacheSource, cacheCands)
	}
	res = selectOK(transport.PathTarget{
		SpaceID: spaceID, NodeID: mainNode, NodeX25519Public: cachePub, Device: credsFor(devAlpha, 0, 0),
		Clock: domain.RealClock{}, Candidates: cacheCands,
	})
	if res.Kind != domain.EndpointKindTailscale || res.Source != "cache" {
		t.Fatalf("cache tailscale path: %+v", res)
	}
	closePathResult(res)

	for _, src := range []string{"mdns", "qr", "directory", "cache"} {
		res = selectOK(transport.PathTarget{
			SpaceID: spaceID, NodeID: mainNode, NodeX25519Public: nodePub, Device: credsFor(devAlpha, 0, 0),
			Clock: domain.RealClock{}, Candidates: []transport.DirectCandidate{{Kind: "lan", Source: src, Address: lanAddr}},
		})
		if res.Kind != domain.EndpointKindLAN || res.Source != src {
			t.Fatalf("lan source %s: %+v", src, res)
		}
		closePathResult(res)
	}
	res = selectOK(transport.PathTarget{
		SpaceID: spaceID, NodeID: mainNode, NodeX25519Public: nodePub, Device: credsFor(devAlpha, 0, 0),
		Clock: domain.RealClock{}, Candidates: []transport.DirectCandidate{
			{Kind: "lan", Source: "cache", Address: lanAddr},
			{Kind: "lan", Source: "directory", Address: lanAddr},
			{Kind: "lan", Source: "qr", Address: lanAddr},
			{Kind: "lan", Source: "mdns", Address: lanAddr},
		},
	})
	if res.Kind != domain.EndpointKindLAN || res.Source != "mdns" {
		t.Fatalf("lan source order: %+v", res)
	}
	closePathResult(res)

	// LAN direct session flow matches the local Unix socket behavior.
	lanRes := selectOK(transport.PathTarget{
		SpaceID: spaceID, NodeID: mainNode, NodeX25519Public: nodePub, Device: credsFor(devAlpha, 0, 0),
		Clock: domain.RealClock{}, Candidates: []transport.DirectCandidate{{Kind: "lan", Source: "mdns", Address: lanAddr}},
	})
	if lanRes.Kind != domain.EndpointKindLAN || lanRes.Source != "mdns" {
		t.Fatalf("lan direct path: %+v", lanRes)
	}
	remoteLAN := nodeFromPath(t, lanRes)
	lanSummary := runSessionFlow(t, remoteLAN, devAlpha, spaceID, mainNode, "tool-lan")
	closePathResult(lanRes)

	localNode := client.DialNode(mainSock)
	localSummary := runSessionFlow(t, localNode, devAlpha, spaceID, mainNode, "tool-local")
	assertFlowConsistent(t, "lan", localSummary, lanSummary)

	// Direct unreachable falls back to relay; relay flow matches local socket.
	closedAddr := freeLocalAddr(t, "127.0.0.1")
	relayTarget := baseTarget
	relayTarget.Candidates = []transport.DirectCandidate{{Kind: "lan", Source: "directory", Address: closedAddr}}
	relayTarget.RelayURL = relay1.url
	relayTarget.RelayTLSConfig = pki.tlsConfig
	relayRes, err := transport.SelectPath(ctx, relayTarget)
	if err != nil {
		t.Fatalf("relay fallback: %v attempts=%+v", err, relayRes.Attempts)
	}
	if relayRes.Kind != "relay" || relayRes.Source != "relay" || relayRes.NodeID != mainNode {
		t.Fatalf("relay path: %+v", relayRes)
	}
	if len(relayRes.Attempts) < 2 || relayRes.Attempts[0].Success || !relayRes.Attempts[1].Success || relayRes.Attempts[1].Kind != "relay" {
		t.Fatalf("relay attempts: %+v", relayRes.Attempts)
	}
	remoteRelay := nodeFromPath(t, relayRes)
	relaySummary := runSessionFlow(t, remoteRelay, devAlpha, spaceID, mainNode, "tool-relay")
	assertFlowConsistent(t, "relay", localSummary, relaySummary)
	nodeDB := filepath.Join(tmp, mainNode, "node.db")
	if got := queryInt(t, openReadOnly(t, nodeDB), `SELECT COUNT(*) FROM fake_effects`); got != 3 {
		t.Fatalf("expected one effect per session flow (3), got %d", got)
	}
	closePathResult(relayRes)
	waitFor(t, 3*time.Second, "relay streams closed", func() (bool, error) {
		_, streams, err := relayHealthCounts(relay1.url, pki.tlsConfig)
		return err == nil && streams == 0, err
	})

	// Untrusted CA is rejected for relay connections.
	untrustedTarget := relayTarget
	untrustedTarget.RelayTLSConfig = otherPKI.tlsConfig
	badRes, badErr := transport.SelectPath(ctx, untrustedTarget)
	if badErr == nil {
		closePathResult(badRes)
		t.Fatal("untrusted relay CA accepted")
	}
	if de, ok := domain.AsError(badErr); !ok || de.Code != domain.CodePathUnavailable {
		t.Fatalf("untrusted relay error: %v", badErr)
	}
	if badRes == nil || len(badRes.Attempts) < 2 || badRes.Attempts[len(badRes.Attempts)-1].Success {
		t.Fatalf("untrusted relay attempts: %+v", badRes)
	}
	if _, err := transport.DialRelay(ctx, transport.RelayDialConfig{
		RelayURL: relay1.url, NodeID: mainNode, SpaceID: spaceID, NodeX25519Public: nodePub,
		Device: credsFor(devAlpha, 0, 0), TLSConfig: otherPKI.tlsConfig, Timeout: 2 * time.Second,
	}); err == nil || connectErrCode(err) != domain.CodeRelayUnavailable {
		t.Fatalf("DialRelay untrusted CA: got %v code=%s", err, connectErrCode(err))
	}

	// PathSelector authorizes with device identity and renews short credentials.
	renewTarget := transport.PathTarget{
		SpaceID: spaceID, NodeID: mainNode, NodeX25519Public: nodePub,
		Device: credsFor(devAlpha, 300*time.Millisecond, 150*time.Millisecond), Clock: domain.RealClock{},
		RelayURL: relay1.url, RelayTLSConfig: pki.tlsConfig,
	}
	renewRes := selectOK(renewTarget)
	if renewRes.Kind != "relay" {
		t.Fatalf("renew path kind: %+v", renewRes)
	}
	exp1 := renewRes.Conn.Channel.ExpiresAt()
	time.Sleep(800 * time.Millisecond)
	pingCtx, cancel := context.WithTimeout(ctx, 2*time.Second)
	if err := renewRes.Conn.Ping(pingCtx); err != nil {
		cancel()
		t.Fatalf("ping after renewal window: %v", err)
	}
	cancel()
	rr := deviceReadReq(t, devAlpha, spaceID, domain.TargetServiceNode, domain.RequestKindSnapshot, "missing_session", 5*time.Minute)
	renewNode := nodeFromPath(t, renewRes)
	if _, err := renewNode.GetSnapshot(ctx, rr, "missing_session", "missing_session"); err == nil || connectErrCode(err) != domain.CodeNotFound {
		t.Fatalf("renewed channel read: got %v code=%s", err, connectErrCode(err))
	}
	exp2 := renewRes.Conn.Channel.ExpiresAt()
	if exp2 <= exp1 {
		t.Fatalf("credential did not renew: %d -> %d", exp1, exp2)
	}
	closePathResult(renewRes)
}
