package e2e

import (
	"bytes"
	"context"
	"encoding/hex"
	"encoding/json"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/lemonade-app/lemonade/internal/client"
	"github.com/lemonade-app/lemonade/internal/discovery"
	"github.com/lemonade-app/lemonade/internal/domain"
	"github.com/lemonade-app/lemonade/internal/localspace"
	"github.com/lemonade-app/lemonade/internal/transport"
)

// TestE2ELocalSpaceRuntimeAuthCodes exercises the real Noise channel admission
// path and asserts the frozen stable rejection codes.
func TestE2ELocalSpaceRuntimeAuthCodes(t *testing.T) {
	ctx := context.Background()
	tmp := shortDir(t)
	_, ctrlSock := startControl(t, tmp)
	ctrl := client.DialControl(ctrlSock)
	owner := newIdentity(t, filepath.Join(tmp, "owner-keys"), "dev_owner")
	initRes := mustInitSpace(t, ctrl, owner, "Auth Codes Space")
	spaceID := initRes.GetSpaceId()
	authPub := initRes.GetAuthorityPublicKey()
	nodeID := "node_auth"
	mustRegisterNode(t, ctrl, owner, spaceID, nodeID, filepath.Join(tmp, nodeID, "keys"), "Auth Node")

	lanAddr := freeLocalAddr(t, "127.0.0.1")
	_, _ = startNodeNamed(t, tmp, nodeID, nodeOpts{
		controlSock: ctrlSock, spaceID: spaceID, nodeID: nodeID, authPubHex: hex.EncodeToString(authPub),
		extra: []string{"--direct-listen", lanAddr},
	})
	dev := addSpaceDevice(t, ctrl, owner, tmp, spaceID, "dev_auth", "collaborator")
	cache := newDirectoryCache(t, dev, spaceID, authPub, ctrl, filepath.Join(tmp, "auth-cache.json"))
	var nodePub []byte
	waitFor(t, 5*time.Second, "auth node endpoints", func() (bool, error) {
		if err := cache.Refresh(ctx); err != nil {
			return false, err
		}
		eps, _, err := cache.Endpoints(nodeID)
		if err != nil || len(eps) == 0 {
			return false, nil
		}
		pub, err := cache.NodeX25519Public(nodeID)
		if err != nil {
			return false, err
		}
		nodePub = pub
		return true, nil
	})

	// The pinned handshake succeeds with directory values.
	okConn, err := transport.DialDirect(ctx, transport.DirectDialConfig{
		Address: lanAddr, SpaceID: spaceID, NodeID: nodeID, NodeX25519Public: nodePub,
		Device: credsFor(dev, 0, 0), Clock: domain.RealClock{}, Timeout: 3 * time.Second,
	})
	if err != nil {
		t.Fatalf("valid direct channel failed: %v", err)
	}
	_ = okConn.Close()

	// Cross-Space auth frame is rejected at the runtime channel boundary.
	_, err = transport.DialDirect(ctx, transport.DirectDialConfig{
		Address: lanAddr, SpaceID: "space_other", NodeID: nodeID, NodeX25519Public: nodePub,
		Device: credsFor(dev, 0, 0), Clock: domain.RealClock{}, Timeout: 3 * time.Second,
	})
	if de, ok := domain.AsError(err); !ok || de.Code != domain.CodeSpaceMismatch {
		t.Fatalf("cross-space channel error = %v, want %s", err, domain.CodeSpaceMismatch)
	}

	// A handshake key that differs from the signed directory fails pinned-key
	// verification before any business request is sent.
	_, err = transport.DialDirect(ctx, transport.DirectDialConfig{
		Address: lanAddr, SpaceID: spaceID, NodeID: nodeID, NodeX25519Public: bytes.Repeat([]byte{0x99}, 32),
		Device: credsFor(dev, 0, 0), Clock: domain.RealClock{}, Timeout: 3 * time.Second,
	})
	if de, ok := domain.AsError(err); !ok || de.Code != domain.CodeKeyMismatch {
		t.Fatalf("pinned-key channel error = %v, want %s", err, domain.CodeKeyMismatch)
	}
}

// TestE2EConnectorBlockedMDNSFallsBackToRelay exercises the production
// Connector: signed-directory authorization, candidate pool, blocked mDNS
// browse, bounded fallback to relay, and the CLI surface wired to it.
func TestE2EConnectorBlockedMDNSFallsBackToRelay(t *testing.T) {
	ctx := context.Background()
	tmp := shortDir(t)
	_, ctrlSock := startControl(t, tmp)
	ctrl := client.DialControl(ctrlSock)
	owner := newIdentity(t, filepath.Join(tmp, "owner-keys"), "dev_owner")
	initRes := mustInitSpace(t, ctrl, owner, "Connector Space")
	spaceID := initRes.GetSpaceId()
	authPub := initRes.GetAuthorityPublicKey()
	authHex := hex.EncodeToString(authPub)
	nodeID := "node_relay"
	mustRegisterNode(t, ctrl, owner, spaceID, nodeID, filepath.Join(tmp, nodeID, "keys"), "Relay Node")

	pki := newRelayPKI(t, filepath.Join(tmp, "pki"))
	relayToken := "relay-token-fix-91c2"
	relay := startRelayBinary(t, tmp, "relay", pki, relayToken)
	tokenFile := filepath.Join(relay.dir, "token")
	_, _ = startNodeNamed(t, tmp, nodeID, nodeOpts{
		controlSock: ctrlSock, spaceID: spaceID, nodeID: nodeID, authPubHex: authHex,
		extra: []string{"--relay-url", relay.url, "--relay-ca", pki.caFile, "--relay-token-file", tokenFile},
	})
	waitFor(t, 5*time.Second, "relay tunnel", func() (bool, error) {
		tunnels, _, err := relayHealthCounts(relay.url, pki.tlsConfig)
		return err == nil && tunnels == 1, err
	})
	dev := addSpaceDevice(t, ctrl, owner, tmp, spaceID, "dev_conn", "collaborator")

	mem := discovery.NewMemoryTransport()
	mem.SetBlock(true)
	closedAddr := freeLocalAddr(t, "127.0.0.1")
	connector, err := client.NewConnector(client.ConnectorConfig{
		SpaceID: spaceID, AuthorityPublicKey: authPub, Device: dev, Control: ctrl,
		Clock: domain.RealClock{}, CachePath: filepath.Join(tmp, "connector-cache.json"),
		Discovery: mem,
		QRHints:   []client.QRHint{{NodeID: nodeID, Kind: domain.EndpointKindLAN, Address: closedAddr}},
		RelayURL:  relay.url, RelayTLSConfig: pki.tlsConfig,
		Budget: localspace.Budget{
			OverallTimeout: 2 * time.Second, RelayReserve: 800 * time.Millisecond,
			DiscoveryTimeout: 300 * time.Millisecond, MaxCandidates: 8,
		},
	})
	if err != nil {
		t.Fatalf("new connector: %v", err)
	}
	start := time.Now()
	view, node, err := connector.Connect(ctx, nodeID)
	elapsed := time.Since(start)
	if err != nil {
		t.Fatalf("connector connect: %v view=%+v", err, view)
	}
	if view.Conn != nil {
		defer func() { _ = view.Conn.Close() }()
	}
	if view.Kind != localspace.ConnectionRelay || view.Source != "relay" {
		t.Fatalf("blocked mDNS did not fall back to relay: %+v", view)
	}
	if view.Diagnostics.DowngradeReason != "browse_timeout" || view.Diagnostics.CandidateSource != "relay" {
		t.Fatalf("relay diagnostics: %+v", view.Diagnostics)
	}
	if view.Control != localspace.ControlOnline || view.Freshness != localspace.Fresh {
		t.Fatalf("connector state: control=%s fresh=%s", view.Control, view.Freshness)
	}
	if view.UserText != localspace.StatusText(string(localspace.ConnectionRelay)).Label {
		t.Fatalf("relay user text: %q", view.UserText)
	}
	if elapsed > 3*time.Second {
		t.Fatalf("blocked mDNS relay fallback exceeded budget: %v", elapsed)
	}
	if len(view.Diagnostics.Attempts) < 2 || !strings.Contains(strings.Join(view.Diagnostics.Attempts, ","), "relay") {
		t.Fatalf("attempts missing relay fallback: %+v", view.Diagnostics.Attempts)
	}
	if node == nil {
		t.Fatal("connector returned no node client")
	}
	rr := deviceReadReq(t, dev, spaceID, domain.TargetServiceNode, domain.RequestKindListManaged, nodeID, 5*time.Minute)
	if _, err := node.ListManagedSessions(ctx, rr); err != nil {
		t.Fatalf("read through relay connector: %v", err)
	}

	// The production CLI command uses the same connector and exposes only
	// redacted diagnostics.
	var stdout, stderr bytes.Buffer
	cmd := exec.Command(filepath.Join(binDir, "lemonade"), "connect",
		"--control-socket", ctrlSock,
		"--keys-dir", filepath.Join(tmp, "dev_conn-keys"),
		"--device-id", "dev_conn",
		"--space-id", spaceID,
		"--authority-public-key", authHex,
		"--node-id", nodeID,
		"--cache-file", filepath.Join(tmp, "cli-cache.json"),
		"--relay-url", relay.url,
		"--relay-ca", pki.caFile,
		"--qr-hint", "lan="+closedAddr,
	)
	cmd.Stdout = &stdout
	cmd.Stderr = &stderr
	if err := cmd.Run(); err != nil {
		t.Fatalf("lemonade connect failed: %v stderr=%s", err, stderr.String())
	}
	var cliView localspace.PathResultView
	if err := json.Unmarshal(stdout.Bytes(), &cliView); err != nil {
		t.Fatalf("parse connect output: %v\n%s", err, stdout.String())
	}
	if cliView.Kind != localspace.ConnectionRelay || cliView.Source != "relay" {
		t.Fatalf("cli connect view: %+v", cliView)
	}
	if strings.Contains(stdout.String(), closedAddr) || strings.Contains(stdout.String(), relay.url) {
		t.Fatalf("connect JSON leaked raw endpoint:\n%s", stdout.String())
	}
}

// TestE2EOfflineGatePausesWritesAndReplays exercises the real control client
// with the production ControlGate: offline writes pause, reads continue, the
// reconnect drains pending work idempotently and repeated operations report
// replayed=true.
func TestE2EOfflineGatePausesWritesAndReplays(t *testing.T) {
	ctx := context.Background()
	tmp := shortDir(t)
	_, ctrlSock := startControl(t, tmp)
	ctrl := client.DialControl(ctrlSock)
	owner := newIdentity(t, filepath.Join(tmp, "owner-keys"), "dev_owner")
	initRes := mustInitSpace(t, ctrl, owner, "Offline Gate Space")
	spaceID := initRes.GetSpaceId()
	authPub := initRes.GetAuthorityPublicKey()

	nodeID := "node_gate"
	nodeKeysDir := filepath.Join(tmp, "gate-node-keys")
	mustRegisterNode(t, ctrl, owner, spaceID, nodeID, nodeKeysDir, "Gate Node")
	nodeIdent := newIdentity(t, nodeKeysDir, nodeID)

	gate, err := client.NewControlGate(ctrl, owner, spaceID, authPub, time.Hour, localspace.VersionState{})
	if err != nil {
		t.Fatalf("new control gate: %v", err)
	}
	ctrl.SetGate(gate)

	now := time.Now().UnixMilli()
	expires := now + int64(5*time.Minute/time.Millisecond)
	opEp := "op_ep_replay"
	updReq, err := nodeIdent.SignedUpdateNodeEndpointsRequest(spaceID, nodeID, opEp,
		[]domain.EndpointHint{{Kind: domain.EndpointKindLAN, Address: "192.168.1.50:7443"}}, now, expires)
	if err != nil {
		t.Fatal(err)
	}
	res, err := ctrl.UpdateNodeEndpoints(ctx, updReq)
	if err != nil {
		t.Fatalf("online endpoint publish: %v", err)
	}
	if res.GetReplayed() {
		t.Fatal("first endpoint publish was replayed")
	}

	// Control becomes degraded offline with the endpoint op pending again.
	if err := gate.Offline(localspace.PendingOp{OpKey: opEp, Operation: localspace.OpRelayAuthorize}); err != nil {
		t.Fatal(err)
	}
	if gate.State().State != localspace.ControlDegradedOffline || gate.AllowGlobalWrite() {
		t.Fatalf("gate not offline: %+v", gate.State())
	}

	// Global writes from every paused class are rejected with the stable code
	// and recorded as pending.
	invReq, err := owner.SignedIssueInviteRequest(spaceID, "op_invite_offline", "collaborator", domain.NodeScope{All: true}, now, expires)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := ctrl.IssueInvite(ctx, invReq); err == nil {
		t.Fatal("offline invite was issued")
	} else if de, ok := domain.AsError(err); !ok || de.Code != domain.CodeControlPlaneOffline {
		t.Fatalf("offline invite error: %v", err)
	}
	// Repeating the same paused write while offline is a replay, not a new
	// pending entry, and still does not reach control.
	pendingBefore := len(gate.State().Pending)
	if _, err := ctrl.IssueInvite(ctx, invReq); err == nil {
		t.Fatal("repeated offline invite was issued")
	}
	if len(gate.State().Pending) != pendingBefore {
		t.Fatalf("duplicate offline op changed pending: %+v", gate.State().Pending)
	}
	authReq, err := owner.SignedUpdateDeviceAuthorizationRequest(spaceID, "op_authorize_offline", owner.ID, "collaborator", domain.NodeScope{All: true}, now, expires)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := ctrl.UpdateDeviceAuthorization(ctx, authReq); err == nil {
		t.Fatal("offline directory write reached control")
	} else if de, ok := domain.AsError(err); !ok || de.Code != domain.CodeControlPlaneOffline {
		t.Fatalf("offline directory write error: %v", err)
	}
	revReq, err := owner.SignedRevokeDeviceRequest(spaceID, "op_revoke_offline", "dev_missing", now, expires)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := ctrl.RevokeDevice(ctx, revReq); err == nil {
		t.Fatal("offline revoke sync reached control")
	} else if de, ok := domain.AsError(err); !ok || de.Code != domain.CodeControlPlaneOffline {
		t.Fatalf("offline revoke error: %v", err)
	}
	pairReq, err := owner.SignedInitRequest("Second Space", domain.NewID("nonce"), "op_pair_offline", now, expires)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := ctrl.InitializeSpace(ctx, pairReq); err == nil {
		t.Fatal("offline pairing reached control")
	} else if de, ok := domain.AsError(err); !ok || de.Code != domain.CodeControlPlaneOffline {
		t.Fatalf("offline pairing error: %v", err)
	}
	if _, err := ctrl.UpdateNodeEndpoints(ctx, updReq); err == nil {
		t.Fatal("offline endpoint publish reached control")
	} else if de, ok := domain.AsError(err); !ok || de.Code != domain.CodeControlPlaneOffline {
		t.Fatalf("offline endpoint error: %v", err)
	}
	// Every global operation class (tickets, SuperBot, relay renew, pairing,
	// revocation, directory writes) is paused by the gate.
	for _, op := range localspace.GlobalOperations() {
		accepted, replayed, err := gate.Submit(localspace.PendingOp{OpKey: "op_kind_" + string(op), Operation: op})
		if err != nil || accepted || replayed {
			t.Fatalf("offline submit %s = %v %v %v", op, accepted, replayed, err)
		}
	}

	// Existing signed reads continue while the gate is offline.
	rr, err := owner.SignedReadRequest(domain.SignerKindDevice, spaceID, domain.TargetServiceControl, domain.RequestKindDirectorySnapshot, spaceID, nil, now, expires)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := ctrl.GetDirectorySnapshot(ctx, rr); err != nil {
		t.Fatalf("signed read paused while offline: %v", err)
	}

	// Reconnect verifies a fresh signed snapshot and drains pending ops.
	reconnect, err := gate.Reconnect(ctx)
	if err != nil {
		t.Fatalf("gate reconnect: %v", err)
	}
	if gate.State().State != localspace.ControlOnline || len(gate.State().Pending) != 0 {
		t.Fatalf("gate after reconnect: %+v", gate.State())
	}
	if len(reconnect.Replayed) != 1 || reconnect.Replayed[0] != opEp {
		t.Fatalf("reconnect replayed = %v, want [%s]", reconnect.Replayed, opEp)
	}
	applied := map[string]bool{}
	for _, op := range reconnect.Applied {
		applied[op.OpKey] = true
	}
	wantApplied := []string{"op_invite_offline", "op_authorize_offline", "op_revoke_offline", "op_pair_offline"}
	for _, op := range localspace.GlobalOperations() {
		wantApplied = append(wantApplied, "op_kind_"+string(op))
	}
	for _, key := range wantApplied {
		if !applied[key] {
			t.Fatalf("reconnect applied missing %q: %+v", key, reconnect.Applied)
		}
	}
	if applied[opEp] {
		t.Fatalf("reconnect treated already-applied key as new: %+v", reconnect.Applied)
	}

	// Repeated operations after reconnect return replayed=true and the
	// control endpoint replay reports the same idempotency key.
	res2, err := ctrl.UpdateNodeEndpoints(ctx, updReq)
	if err != nil {
		t.Fatalf("post-reconnect endpoint replay: %v", err)
	}
	if !res2.GetReplayed() {
		t.Fatalf("post-reconnect endpoint was not replayed: %+v", res2)
	}
	for _, key := range []string{opEp, "op_invite_offline", "op_pair_offline"} {
		accepted, replayed, err := gate.Submit(localspace.PendingOp{OpKey: key, Operation: localspace.OpIssueInvite})
		if err != nil || accepted || !replayed {
			t.Fatalf("post-reconnect submit %s = %v %v %v", key, accepted, replayed, err)
		}
	}
	// A real unreachable control socket moves the gate offline and keeps the
	// failed global write pending instead of claiming completion.
	deadCtrl := client.DialControl(filepath.Join(tmp, "dead-control.sock"))
	deadGate, err := client.NewControlGate(deadCtrl, owner, spaceID, authPub, time.Hour, localspace.VersionState{})
	if err != nil {
		t.Fatal(err)
	}
	deadCtrl.SetGate(deadGate)
	deadReq, err := owner.SignedIssueInviteRequest(spaceID, "op_dead_invite", "collaborator", domain.NodeScope{All: true}, now, expires)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := deadCtrl.IssueInvite(ctx, deadReq); err == nil {
		t.Fatal("unreachable control accepted invite")
	} else if de, ok := domain.AsError(err); !ok || de.Code != domain.CodeControlPlaneOffline {
		t.Fatalf("unreachable control error: %v", err)
	}
	deadState := deadGate.State()
	if deadState.State != localspace.ControlDegradedOffline || len(deadState.Pending) != 1 || deadState.Pending[0].OpKey != "op_dead_invite" {
		t.Fatalf("dead control gate state: %+v", deadState)
	}
	if _, err := deadCtrl.IssueInvite(ctx, deadReq); err == nil {
		t.Fatal("offline unreachable control accepted repeated invite")
	} else if de, ok := domain.AsError(err); !ok || de.Code != domain.CodeControlPlaneOffline {
		t.Fatalf("repeat unreachable control error: %v", err)
	}
	if len(deadGate.State().Pending) != 1 {
		t.Fatalf("repeat unreachable op duplicated: %+v", deadGate.State().Pending)
	}

	// A signed read still works after reconnect.
	if _, err := ctrl.GetDirectorySnapshot(ctx, rr); err != nil {
		t.Fatalf("post-reconnect signed read: %v", err)
	}
}
