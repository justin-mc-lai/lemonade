package e2e

import (
	"context"
	"encoding/hex"
	"path/filepath"
	"testing"
	"time"

	"github.com/lemonade-app/lemonade/internal/client"
	"github.com/lemonade-app/lemonade/internal/domain"
	"github.com/lemonade-app/lemonade/internal/transport"
)

func TestE2ETransportRevocation(t *testing.T) {
	ctx := context.Background()
	tmp := shortDir(t)
	_, ctrlSock := startControl(t, tmp)
	ctrl := client.DialControl(ctrlSock)
	owner := newIdentity(t, filepath.Join(tmp, "owner-keys"), "dev_owner")
	initRes := mustInitSpace(t, ctrl, owner, "Revocation Space")
	spaceID := initRes.GetSpaceId()
	authPub := initRes.GetAuthorityPublicKey()
	authHex := hex.EncodeToString(authPub)
	nodeID := "node_rev"
	mustRegisterNode(t, ctrl, owner, spaceID, nodeID, filepath.Join(tmp, nodeID, "keys"), "Revocation Node")

	pki := newRelayPKI(t, filepath.Join(tmp, "pki"))
	relay := startRelayBinary(t, tmp, "relay", pki, "relay-token-rev-4c1d")
	lanAddr := freeLocalAddr(t, "127.0.0.1")
	tokenFile := filepath.Join(relay.dir, "token")
	opts := nodeOpts{controlSock: ctrlSock, spaceID: spaceID, nodeID: nodeID, authPubHex: authHex}
	opts.extra = []string{"--direct-listen", lanAddr, "--relay-url", relay.url, "--relay-ca", pki.caFile, "--relay-token-file", tokenFile}
	_, nodeSock := startNodeNamed(t, tmp, nodeID, opts)
	waitFor(t, 5*time.Second, "tunnel connected", func() (bool, error) {
		tunnels, _, err := relayHealthCounts(relay.url, pki.tlsConfig)
		return err == nil && tunnels == 1, err
	})
	localNode := client.DialNode(nodeSock)
	sessionID, _ := startPlainSession(t, localNode, owner, spaceID, nodeID)

	devRev := addSpaceDevice(t, ctrl, owner, tmp, spaceID, "dev_rev", "collaborator")
	cache := newDirectoryCache(t, devRev, spaceID, authPub, ctrl, filepath.Join(tmp, "dir-cache.json"))
	if err := cache.Refresh(ctx); err != nil {
		t.Fatalf("cache refresh: %v", err)
	}
	nodePub, err := cache.NodeX25519Public(nodeID)
	if err != nil {
		t.Fatal(err)
	}

	// Active direct and relay channels for the same device, each with a live subscription.
	directRes, err := transport.SelectPath(ctx, transport.PathTarget{
		SpaceID: spaceID, NodeID: nodeID, NodeX25519Public: nodePub, Device: credsFor(devRev, 0, 0),
		Clock: domain.RealClock{}, Candidates: []transport.DirectCandidate{{Kind: "lan", Source: "directory", Address: lanAddr}},
	})
	if err != nil {
		t.Fatalf("direct path: %v", err)
	}
	defer closePathResult(directRes)
	if directRes.Kind != domain.EndpointKindLAN {
		t.Fatalf("direct path kind: %+v", directRes)
	}
	relayRes, err := transport.SelectPath(ctx, transport.PathTarget{
		SpaceID: spaceID, NodeID: nodeID, NodeX25519Public: nodePub, Device: credsFor(devRev, 0, 0),
		Clock: domain.RealClock{}, RelayURL: relay.url, RelayTLSConfig: pki.tlsConfig,
	})
	if err != nil {
		t.Fatalf("relay path: %v", err)
	}
	defer closePathResult(relayRes)
	if relayRes.Kind != "relay" || relayRes.Source != "relay" {
		t.Fatalf("relay path: %+v", relayRes)
	}
	remoteDirect := nodeFromPath(t, directRes)
	remoteRelay := nodeFromPath(t, relayRes)

	startSub := func(label string, node *client.Node) (context.CancelFunc, <-chan string) {
		t.Helper()
		sctx, cancel := context.WithCancel(context.Background())
		rr := deviceReadReq(t, devRev, spaceID, domain.TargetServiceNode, domain.RequestKindSubscribeEvents, sessionID, 60*time.Second)
		stream, serr := node.SubscribeEvents(sctx, rr, sessionID, 0)
		if serr != nil {
			cancel()
			t.Fatalf("%s subscribe: %v", label, serr)
		}
		if !stream.Receive() {
			cancel()
			t.Fatalf("%s initial subscribe frame: %v", label, stream.Err())
		}
		if code := stream.Msg().GetErrorCode(); code != "" {
			cancel()
			t.Fatalf("%s initial subscribe error frame: %s", label, code)
		}
		codeCh := make(chan string, 1)
		go func() {
			last := ""
			for stream.Receive() {
				if c := stream.Msg().GetErrorCode(); c != "" {
					last = c
				}
			}
			if sctx.Err() != nil {
				codeCh <- ""
				return
			}
			if last == "" {
				if serr := stream.Err(); serr != nil {
					last = "stream:" + connectErrCode(serr)
				} else {
					last = "clean"
				}
			}
			codeCh <- last
		}()
		return cancel, codeCh
	}
	cancelDirect, directSubErr := startSub("direct", remoteDirect)
	defer cancelDirect()
	cancelRelay, relaySubErr := startSub("relay", remoteRelay)
	defer cancelRelay()

	// Revoke the device: both active channels and subscriptions close with membership_revoked.
	revokeDeviceNow(t, ctrl, owner, spaceID, devRev.ID)
	for label, ch := range map[string]<-chan string{"direct": directSubErr, "relay": relaySubErr} {
		select {
		case code := <-ch:
			if code != domain.CodeMembershipRevoked {
				t.Fatalf("%s subscription ended with code %q after revocation", label, code)
			}
		case <-time.After(6 * time.Second):
			t.Fatalf("%s subscription did not terminate after revocation", label)
		}
	}
	waitFor(t, 4*time.Second, "direct channel closed", func() (bool, error) {
		pctx, cancel := context.WithTimeout(ctx, 300*time.Millisecond)
		defer cancel()
		return directRes.Conn.Ping(pctx) != nil, nil
	})
	waitFor(t, 4*time.Second, "relay channel closed", func() (bool, error) {
		pctx, cancel := context.WithTimeout(ctx, 300*time.Millisecond)
		defer cancel()
		return relayRes.Conn.Ping(pctx) != nil, nil
	})

	// Old credentials cannot reconnect over direct or relay.
	if _, err := transport.DialDirect(ctx, transport.DirectDialConfig{
		Address: lanAddr, SpaceID: spaceID, NodeID: nodeID, NodeX25519Public: nodePub,
		Device: credsFor(devRev, 0, 0), Clock: domain.RealClock{}, Timeout: 3 * time.Second,
	}); err == nil || connectErrCode(err) != domain.CodeMembershipRevoked {
		t.Fatalf("revoked direct reconnect: got %v code=%s", err, connectErrCode(err))
	}
	if _, err := transport.DialRelay(ctx, transport.RelayDialConfig{
		RelayURL: relay.url, NodeID: nodeID, SpaceID: spaceID, NodeX25519Public: nodePub,
		Device: credsFor(devRev, 0, 0), Clock: domain.RealClock{}, TLSConfig: pki.tlsConfig, Timeout: 3 * time.Second,
	}); err == nil || connectErrCode(err) != domain.CodeMembershipRevoked {
		t.Fatalf("revoked relay reconnect: got %v code=%s", err, connectErrCode(err))
	}

	// Viewer can read and subscribe, but writes are rejected with role_denied
	// and recorded as a rejected command plus command.rejected event.
	devView := addSpaceDevice(t, ctrl, owner, tmp, spaceID, "dev_view", "viewer")
	viewCache := newDirectoryCache(t, devView, spaceID, authPub, ctrl, filepath.Join(tmp, "view-cache.json"))
	if err := viewCache.Refresh(ctx); err != nil {
		t.Fatalf("viewer cache refresh: %v", err)
	}
	viewPub, err := viewCache.NodeX25519Public(nodeID)
	if err != nil {
		t.Fatal(err)
	}
	viewRes, err := transport.SelectPath(ctx, transport.PathTarget{
		SpaceID: spaceID, NodeID: nodeID, NodeX25519Public: viewPub, Device: credsFor(devView, 0, 0),
		Clock: domain.RealClock{}, RelayURL: relay.url, RelayTLSConfig: pki.tlsConfig,
	})
	if err != nil {
		t.Fatalf("viewer relay path: %v", err)
	}
	defer closePathResult(viewRes)
	remoteViewer := nodeFromPath(t, viewRes)
	snapView := getNodeSnapshot(t, remoteViewer, devView, spaceID, sessionID)
	if snapView.GetSession().GetSessionId() != sessionID {
		t.Fatalf("viewer snapshot: %+v", snapView.GetSession())
	}
	viewSubCtx, viewSubCancel := context.WithCancel(ctx)
	viewSubRR := deviceReadReq(t, devView, spaceID, domain.TargetServiceNode, domain.RequestKindSubscribeEvents, sessionID, 30*time.Second)
	viewStream, err := remoteViewer.SubscribeEvents(viewSubCtx, viewSubRR, sessionID, 0)
	if err != nil || !viewStream.Receive() {
		viewSubCancel()
		t.Fatalf("viewer subscribe: err=%v streamErr=%v", err, viewStream.Err())
	}
	viewSubCancel()

	nodeDB := openReadOnly(t, filepath.Join(tmp, nodeID, "node.db"))
	effectsBefore := queryInt(t, nodeDB, `SELECT COUNT(*) FROM fake_effects`)
	viewerWrite := sendPromptAs(t, remoteViewer, devView, spaceID, nodeID, sessionID, "viewer attempt 7f2c")
	if viewerWrite.GetStatus() != domain.CommandRejected || viewerWrite.GetReasonCode() != domain.CodeRoleDenied {
		t.Fatalf("viewer write: %+v", viewerWrite)
	}
	if got := queryInt(t, nodeDB, `SELECT COUNT(*) FROM command_inbox WHERE command_id=? AND status='rejected' AND reason_code='role_denied'`, viewerWrite.GetCommandId()); got != 1 {
		t.Fatalf("viewer rejected command inbox rows: %d", got)
	}
	if got := queryInt(t, nodeDB, `SELECT COUNT(*) FROM events WHERE stream_id=? AND type='command.rejected' AND instr(CAST(payload AS TEXT), 'role_denied') > 0`, sessionID); got != 1 {
		t.Fatalf("viewer command.rejected events: %d", got)
	}
	if got := queryInt(t, nodeDB, `SELECT COUNT(*) FROM events WHERE instr(CAST(payload AS TEXT), 'viewer attempt 7f2c') > 0`); got != 0 {
		t.Fatalf("viewer text persisted in events: %d", got)
	}
	if got := queryInt(t, nodeDB, `SELECT COUNT(*) FROM fake_effects`); got != effectsBefore {
		t.Fatalf("viewer write executed an effect: %d -> %d", effectsBefore, got)
	}

	// Offline control: cached snapshot allows direct access until expiry, then fail-closed.
	tmp2 := shortDir(t)
	offCtrl, offSock := startControl(t, tmp2, "--offline-grace", "4s")
	offCtrlClient := client.DialControl(offSock)
	offOwner := newIdentity(t, filepath.Join(tmp2, "owner-keys"), "dev_owner")
	offInit := mustInitSpace(t, offCtrlClient, offOwner, "Offline Space")
	offSpace := offInit.GetSpaceId()
	offAuth := offInit.GetAuthorityPublicKey()
	offAuthHex := hex.EncodeToString(offAuth)
	offNode := "node_offline"
	mustRegisterNode(t, offCtrlClient, offOwner, offSpace, offNode, filepath.Join(tmp2, offNode, "keys"), "Offline Node")
	offDev := addSpaceDevice(t, offCtrlClient, offOwner, tmp2, offSpace, "dev_offline", "collaborator")
	offLAN := freeLocalAddr(t, "127.0.0.1")
	offOpts := nodeOpts{controlSock: offSock, spaceID: offSpace, nodeID: offNode, authPubHex: offAuthHex}
	offOpts.extra = []string{"--direct-listen", offLAN}
	_, offNodeSock := startNodeNamed(t, tmp2, offNode, offOpts)
	offLocal := client.DialNode(offNodeSock)
	offSession, _ := startPlainSession(t, offLocal, offOwner, offSpace, offNode)

	cachePath := filepath.Join(tmp2, "offline-cache.json")
	offCache := newDirectoryCache(t, offDev, offSpace, offAuth, offCtrlClient, cachePath)
	waitFor(t, 5*time.Second, "offline node endpoint published", func() (bool, error) {
		if err := offCache.Refresh(ctx); err != nil {
			return false, err
		}
		eps, _, err := offCache.Endpoints(offNode)
		if err != nil {
			return false, err
		}
		return len(eps) == 1, nil
	})
	offSnap, err := offCache.Snapshot()
	if err != nil {
		t.Fatal(err)
	}
	offNodePub, err := offCache.NodeX25519Public(offNode)
	if err != nil {
		t.Fatal(err)
	}

	// Control goes offline; reload cache from disk.
	offCtrl.terminateGracefully(t)
	offlineCache := newDirectoryCache(t, offDev, offSpace, offAuth, offCtrlClient, cachePath)
	if offlineCache.Source() != "cache" {
		t.Fatalf("offline cache source: %s", offlineCache.Source())
	}
	offCands, offPub, offSource := candidatesFromCache(t, offlineCache, offNode)
	if offSource != "cache" || len(offCands) != 1 {
		t.Fatalf("offline candidates: source=%s %+v", offSource, offCands)
	}
	offPath, err := transport.SelectPath(ctx, transport.PathTarget{
		SpaceID: offSpace, NodeID: offNode, NodeX25519Public: offPub,
		Device: credsFor(offDev, 400*time.Millisecond, 250*time.Millisecond), Clock: domain.RealClock{},
		Candidates: offCands,
	})
	if err != nil {
		t.Fatalf("offline cached direct path: %v", err)
	}
	if offPath.Kind != domain.EndpointKindLAN || offPath.Source != "cache" {
		t.Fatalf("offline path: %+v", offPath)
	}
	offRemote := nodeFromPath(t, offPath)
	offSnapView := getNodeSnapshot(t, offRemote, offDev, offSpace, offSession)
	if offSnapView.GetSession().GetSessionId() != offSession {
		t.Fatalf("offline read snapshot: %+v", offSnapView.GetSession())
	}

	// Wait until the cached snapshot is expired; new and existing channels fail closed.
	waitUntil := time.UnixMilli(offSnap.ValidUntil).Add(400 * time.Millisecond)
	if d := time.Until(waitUntil); d > 0 {
		time.Sleep(d)
	}
	waitFor(t, 4*time.Second, "offline channel closed after snapshot expiry", func() (bool, error) {
		pctx, cancel := context.WithTimeout(ctx, 300*time.Millisecond)
		defer cancel()
		return offPath.Conn.Ping(pctx) != nil, nil
	})
	closePathResult(offPath)
	if _, err := transport.DialDirect(ctx, transport.DirectDialConfig{
		Address: offLAN, SpaceID: offSpace, NodeID: offNode, NodeX25519Public: offNodePub,
		Device: credsFor(offDev, 0, 0), Clock: domain.RealClock{}, Timeout: 3 * time.Second,
	}); err == nil || connectErrCode(err) != domain.CodeAuthorizationUnavailable {
		t.Fatalf("expired snapshot reconnect: got %v code=%s", err, connectErrCode(err))
	}
	if offlineCache.Expired() != true {
		t.Fatal("offline cache should report expired")
	}
	if _, err := offlineCache.Snapshot(); err == nil {
		t.Fatal("expired cache snapshot still returned")
	}
}
