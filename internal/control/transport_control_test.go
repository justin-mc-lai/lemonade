package control

import (
	"bytes"
	"context"
	"database/sql"
	"path/filepath"
	"testing"
	"time"

	"github.com/lemonade-app/lemonade/internal/domain"
)

const testAuthNonce = "AAECAwQFBgcICQoLDA0ODw"

func deviceReadReq(t *testing.T, dev *testDevice, spaceID, kind, targetID string, issued, exp int64) domain.ReadRequest {
	t.Helper()
	rr := domain.ReadRequest{
		SchemaVersion: 1, SpaceID: spaceID, RequestID: domain.NewID("req"),
		SignerKind: domain.SignerKindDevice, SignerID: dev.id,
		TargetService: domain.TargetServiceControl, RequestKind: kind, TargetID: targetID,
		IssuedAt: issued, ExpiresAt: exp,
	}
	if err := domain.SignReadRequest(dev.edPriv, &rr); err != nil {
		t.Fatalf("SignReadRequest: %v", err)
	}
	return rr
}

func TestDeviceDirectoryReadAuthorization(t *testing.T) {
	env := newEnv(t, nil)
	owner, initRes := env.initOwner()
	spaceID := initRes.SpaceID
	member, _ := env.addMember(owner, spaceID, string(domain.RoleCollaborator), domain.NodeScope{All: true})
	issued, exp := env.window(5 * time.Minute)

	// Active device reads the snapshot with a device-signed request.
	rr := deviceReadReq(t, member, spaceID, domain.RequestKindDirectorySnapshot, spaceID, issued, exp)
	snap, err := env.svc.GetDirectorySnapshot(context.Background(), rr)
	if err != nil {
		t.Fatalf("device GetDirectorySnapshot: %v", err)
	}
	decoded := verifySnapshot(t, initRes.AuthorityPublicKey, snap)
	if decoded.SpaceID != spaceID {
		t.Fatalf("snapshot space: %s", decoded.SpaceID)
	}
	// Active device watches directory versions.
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	versions := make(chan domain.DirectoryVersion, 4)
	errCh := make(chan error, 1)
	watchReq := deviceReadReq(t, member, spaceID, domain.RequestKindWatchDirectory, spaceID, issued, exp)
	go func() {
		errCh <- env.svc.WatchDirectoryVersion(ctx, watchReq, func(v domain.DirectoryVersion) error {
			versions <- v
			return nil
		})
	}()
	v0 := receiveVersion(t, versions)
	if v0.SpaceID != spaceID || v0.DirectorySeq != snap.DirectorySeq {
		t.Fatalf("watch initial: %+v snap=%d", v0, snap.DirectorySeq)
	}
	cancel()
	select {
	case err := <-errCh:
		if err != nil {
			t.Fatalf("watch cancel: %v", err)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("watch did not stop on cancel")
	}

	// Wrong request kind for each RPC is rejected.
	_, err = env.svc.GetDirectorySnapshot(context.Background(), deviceReadReq(t, member, spaceID, domain.RequestKindWatchDirectory, spaceID, issued, exp))
	requireCode(t, err, domain.CodeInvalidReadRequest)
	err = env.svc.WatchDirectoryVersion(context.Background(), deviceReadReq(t, member, spaceID, domain.RequestKindDirectorySnapshot, spaceID, issued, exp), func(domain.DirectoryVersion) error { return nil })
	requireCode(t, err, domain.CodeInvalidReadRequest)

	// Out-of-scope target (not the space ID) is rejected.
	_, err = env.svc.GetDirectorySnapshot(context.Background(), deviceReadReq(t, member, spaceID, domain.RequestKindDirectorySnapshot, "node_1", issued, exp))
	requireCode(t, err, domain.CodeInvalidReadRequest)
	_, err = env.svc.GetDirectorySnapshot(context.Background(), deviceReadReq(t, member, spaceID, domain.RequestKindDirectorySnapshot, "space_other", issued, exp))
	requireCode(t, err, domain.CodeInvalidReadRequest)

	// Tampered device signature is rejected.
	tampered := deviceReadReq(t, member, spaceID, domain.RequestKindDirectorySnapshot, spaceID, issued, exp)
	tampered.Signature = append([]byte(nil), tampered.Signature...)
	tampered.Signature[0] ^= 0x01
	_, err = env.svc.GetDirectorySnapshot(context.Background(), tampered)
	requireCode(t, err, domain.CodeInvalidSignature)

	// Unknown device is not active.
	stranger := newTestDevice(t, "dev")
	_, err = env.svc.GetDirectorySnapshot(context.Background(), deviceReadReq(t, stranger, spaceID, domain.RequestKindDirectorySnapshot, spaceID, issued, exp))
	requireCode(t, err, domain.CodeMembershipNotActive)

	// Invalid role stored in the directory is rejected.
	badRole, _ := env.addMember(owner, spaceID, string(domain.RoleCollaborator), domain.NodeScope{All: true})
	if _, err := env.svc.DB().WriteDB().Exec(`UPDATE devices SET role = 'superuser' WHERE device_id = ?`, badRole.id); err != nil {
		t.Fatal(err)
	}
	_, err = env.svc.GetDirectorySnapshot(context.Background(), deviceReadReq(t, badRole, spaceID, domain.RequestKindDirectorySnapshot, spaceID, issued, exp))
	requireCode(t, err, domain.CodeRoleDenied)

	// Expired request is rejected.
	oldIssued := env.now() - (10 * time.Minute).Milliseconds()
	oldExp := env.now() - (5 * time.Minute).Milliseconds()
	_, err = env.svc.GetDirectorySnapshot(context.Background(), deviceReadReq(t, member, spaceID, domain.RequestKindDirectorySnapshot, spaceID, oldIssued, oldExp))
	requireCode(t, err, domain.CodeReadExpired)

	// Revoked device is rejected with membership_revoked, and watch closes.
	if _, err := env.svc.RevokeDevice(context.Background(), env.revokeDeviceReq(owner, spaceID, domain.NewID("op"), member.id)); err != nil {
		t.Fatalf("revoke device: %v", err)
	}
	_, err = env.svc.GetDirectorySnapshot(context.Background(), deviceReadReq(t, member, spaceID, domain.RequestKindDirectorySnapshot, spaceID, issued, exp))
	requireCode(t, err, domain.CodeMembershipRevoked)

	ctx2, cancel2 := context.WithCancel(context.Background())
	defer cancel2()
	errCh2 := make(chan error, 1)
	go func() {
		errCh2 <- env.svc.WatchDirectoryVersion(ctx2, deviceReadReq(t, member, spaceID, domain.RequestKindWatchDirectory, spaceID, issued, exp), func(domain.DirectoryVersion) error { return nil })
	}()
	select {
	case err := <-errCh2:
		requireCode(t, err, domain.CodeMembershipRevoked)
	case <-time.After(2 * time.Second):
		t.Fatal("watch did not reject revoked device")
	}

	// Device denial audits carry actor kind=device.
	deniedDeviceAudit := false
	for _, row := range env.auditRows() {
		if row.Action == "get_directory_snapshot" && row.Result == "denied" && row.ReasonCode == domain.CodeMembershipRevoked && row.ActorKind == "device" && row.ActorID == member.id {
			deniedDeviceAudit = true
		}
	}
	if !deniedDeviceAudit {
		t.Fatalf("missing device denial audit")
	}
}

func signedEndpointUpdate(t *testing.T, spaceID string, node *testDevice, opID string, endpoints []domain.EndpointHint, issued, exp int64) UpdateNodeEndpointsRequest {
	t.Helper()
	u := domain.NodeEndpointUpdate{
		SchemaVersion: 1, SpaceID: spaceID, NodeID: node.id, OpID: opID,
		Endpoints: endpoints, Nonce: testAuthNonce, IssuedAt: issued, ExpiresAt: exp,
	}
	if err := domain.SignNodeEndpointUpdate(node.edPriv, &u); err != nil {
		t.Fatalf("SignNodeEndpointUpdate: %v", err)
	}
	return UpdateNodeEndpointsRequest{
		SpaceID: u.SpaceID, NodeID: u.NodeID, OpID: u.OpID, Endpoints: u.Endpoints,
		Nonce: u.Nonce, IssuedAt: u.IssuedAt, ExpiresAt: u.ExpiresAt, Signature: u.Signature,
	}
}

func TestUpdateNodeEndpointsPublishAndVersionRules(t *testing.T) {
	env := newEnv(t, nil)
	owner, initRes := env.initOwner()
	spaceID := initRes.SpaceID
	nodeA := newTestDevice(t, "node")
	env.registerNode(owner, spaceID, nodeA, "node-a")
	nodeB := newTestDevice(t, "node")
	env.registerNode(owner, spaceID, nodeB, "node-b")
	avBefore, dsBefore := env.spaceVersions()

	issued, exp := env.window(5 * time.Minute)
	eps := []domain.EndpointHint{
		{Kind: domain.EndpointKindTailscale, Address: "100.64.0.1:8443"},
		{Kind: domain.EndpointKindLAN, Address: "192.168.1.20:8443"},
		{Kind: domain.EndpointKindLAN, Address: "192.168.1.10:8443"},
	}
	res, err := env.svc.UpdateNodeEndpoints(context.Background(), signedEndpointUpdate(t, spaceID, nodeA, "op_ep_1", eps, issued, exp))
	if err != nil {
		t.Fatalf("UpdateNodeEndpoints: %v", err)
	}
	if res.Replayed || res.AppliedDirectorySeq != dsBefore+1 || res.DirectorySeq != dsBefore+1 || res.AuthVersion != avBefore {
		t.Fatalf("result: %+v", res)
	}
	avAfter, dsAfter := env.spaceVersions()
	if avAfter != avBefore || dsAfter != dsBefore+1 {
		t.Fatalf("space versions: av %d->%d ds %d->%d", avBefore, avAfter, dsBefore, dsAfter)
	}
	decoded := verifySnapshot(t, initRes.AuthorityPublicKey, res.Snapshot)
	if decoded.DirectorySeq != dsBefore+1 || decoded.AuthVersion != avBefore {
		t.Fatalf("snapshot versions: %+v", decoded)
	}
	// Nodes sorted by node ID; endpoints sorted by kind, stable within kind.
	for i := 1; i < len(decoded.Nodes); i++ {
		if decoded.Nodes[i-1].NodeID > decoded.Nodes[i].NodeID {
			t.Fatalf("nodes not sorted: %+v", decoded.Nodes)
		}
	}
	var gotNode *domain.NodeEntry
	for i := range decoded.Nodes {
		if decoded.Nodes[i].NodeID == nodeA.id {
			gotNode = &decoded.Nodes[i]
		}
	}
	if gotNode == nil || len(gotNode.Endpoints) != 3 {
		t.Fatalf("node endpoints missing: %+v", gotNode)
	}
	wantKinds := []string{domain.EndpointKindLAN, domain.EndpointKindLAN, domain.EndpointKindTailscale}
	wantAddrs := []string{"192.168.1.20:8443", "192.168.1.10:8443", "100.64.0.1:8443"}
	for i := range wantKinds {
		if gotNode.Endpoints[i].Kind != wantKinds[i] || gotNode.Endpoints[i].Address != wantAddrs[i] {
			t.Fatalf("endpoints[%d]=%+v want %s %s", i, gotNode.Endpoints[i], wantKinds[i], wantAddrs[i])
		}
	}

	// Publish a second update: endpoints replaced, sequence increments, auth unchanged.
	eps2 := []domain.EndpointHint{{Kind: domain.EndpointKindLAN, Address: "192.168.1.30:9443"}}
	res2, err := env.svc.UpdateNodeEndpoints(context.Background(), signedEndpointUpdate(t, spaceID, nodeA, "op_ep_2", eps2, issued, exp))
	if err != nil {
		t.Fatalf("second update: %v", err)
	}
	if res2.DirectorySeq != dsBefore+2 || res2.AuthVersion != avBefore || res2.Replayed {
		t.Fatalf("second result: %+v", res2)
	}
	decoded2 := verifySnapshot(t, initRes.AuthorityPublicKey, res2.Snapshot)
	for _, n := range decoded2.Nodes {
		if n.NodeID == nodeA.id && (len(n.Endpoints) != 1 || n.Endpoints[0].Address != "192.168.1.30:9443") {
			t.Fatalf("second endpoints: %+v", n.Endpoints)
		}
	}
	// Control snapshot reads return the latest sequence.
	snap, err := env.svc.GetDirectorySnapshot(context.Background(), env.readReq(spaceID, nodeA, domain.RequestKindDirectorySnapshot, 5*time.Minute))
	if err != nil || snap.DirectorySeq != dsBefore+2 {
		t.Fatalf("latest snapshot: %+v err=%v", snap, err)
	}
	if n := env.countAudit("update_node_endpoints", "ok", ""); n != 2 {
		t.Fatalf("ok audit count: %d", n)
	}
	// Success audit actor is the node.
	rows := env.auditRows()
	found := false
	for _, r := range rows {
		if r.Action == "update_node_endpoints" && r.Result == "ok" && r.ActorKind == "node" && r.ActorID == nodeA.id && r.Correlation == "op_ep_2" {
			found = true
		}
	}
	if !found {
		t.Fatalf("missing node success audit")
	}
}

func TestUpdateNodeEndpointsRejectionsAndAudit(t *testing.T) {
	env := newEnv(t, nil)
	owner, initRes := env.initOwner()
	spaceID := initRes.SpaceID
	node := newTestDevice(t, "node")
	env.registerNode(owner, spaceID, node, "node-a")
	snapshotsBefore := env.countRows("directory_snapshots")
	issued, exp := env.window(5 * time.Minute)
	good := []domain.EndpointHint{{Kind: domain.EndpointKindLAN, Address: "192.168.1.20:8443"}}

	// Invalid endpoints: bad kind, wildcard, unspecified, duplicate, over limit.
	badSets := [][]domain.EndpointHint{
		{{Kind: "public", Address: "1.2.3.4:443"}},
		{{Kind: domain.EndpointKindLAN, Address: "0.0.0.0:8443"}},
		{{Kind: domain.EndpointKindLAN, Address: "[::]:8443"}},
		{{Kind: domain.EndpointKindLAN, Address: "*:8443"}},
		{{Kind: domain.EndpointKindLAN, Address: "host:0"}},
		{{Kind: domain.EndpointKindLAN, Address: "192.168.1.20:8443"}, {Kind: domain.EndpointKindTailscale, Address: "192.168.1.20:8443"}},
		make([]domain.EndpointHint, 9),
	}
	for i, eps := range badSets {
		// Signing rejects invalid endpoints, so construct the request directly:
		// structural validation must fail before signature verification.
		req := UpdateNodeEndpointsRequest{
			SpaceID: spaceID, NodeID: node.id, OpID: "op_bad_" + string(rune('a'+i)),
			Endpoints: eps, Nonce: testAuthNonce, IssuedAt: issued, ExpiresAt: exp, Signature: make([]byte, 64),
		}
		_, err := env.svc.UpdateNodeEndpoints(context.Background(), req)
		requireCode(t, err, domain.CodeInvalidPayload)
	}

	// Wrong signature.
	req := signedEndpointUpdate(t, spaceID, node, "op_sig", good, issued, exp)
	req.Signature = append([]byte(nil), req.Signature...)
	req.Signature[0] ^= 0x01
	_, err := env.svc.UpdateNodeEndpoints(context.Background(), req)
	requireCode(t, err, domain.CodeInvalidSignature)

	// Node signed by a different key.
	other := newTestDevice(t, "node")
	_, err = env.svc.UpdateNodeEndpoints(context.Background(), signedEndpointUpdate(t, spaceID, other, "op_other", good, issued, exp))
	requireCode(t, err, domain.CodeNotFound)

	// Wrong space ID.
	_, err = env.svc.UpdateNodeEndpoints(context.Background(), signedEndpointUpdate(t, "space_other", node, "op_space", good, issued, exp))
	requireCode(t, err, domain.CodeInvalidPayload)

	// Expired windows: already expired, issued too far in past, ttl over 10 minutes.
	now := env.now()
	expiredCases := []struct {
		issued, exp int64
	}{
		{now - 60000, now - 1},
		{now - (6 * time.Minute).Milliseconds(), now + 60000},
		{now, now + (10 * time.Minute).Milliseconds() + 1},
	}
	for i, tc := range expiredCases {
		_, err := env.svc.UpdateNodeEndpoints(context.Background(), signedEndpointUpdate(t, spaceID, node, "op_exp_"+string(rune('a'+i)), good, tc.issued, tc.exp))
		requireCode(t, err, domain.CodeRequestExpired)
	}

	if n := env.countAudit("update_node_endpoints", "ok", ""); n != 0 {
		t.Fatalf("denied updates wrote ok audit: %d", n)
	}
	if n := env.countRows("directory_snapshots"); n != snapshotsBefore {
		t.Fatalf("denied updates created snapshots: %d want %d", n, snapshotsBefore)
	}

	// Revoked node rejected; success audit count stays zero.
	if _, err := env.svc.RevokeNode(context.Background(), env.revokeNodeReq(owner, spaceID, domain.NewID("op"), node.id)); err != nil {
		t.Fatalf("revoke node: %v", err)
	}
	_, err = env.svc.UpdateNodeEndpoints(context.Background(), signedEndpointUpdate(t, spaceID, node, "op_revoked", good, issued, exp))
	requireCode(t, err, domain.CodeNodeRevoked)
	if n := env.countAudit("update_node_endpoints", "ok", ""); n != 0 {
		t.Fatalf("revoked update wrote ok audit: %d", n)
	}
	if n := env.countAudit("update_node_endpoints", "denied", domain.CodeNodeRevoked); n != 1 {
		t.Fatalf("missing revoked denial audit: %d", n)
	}
}

func TestUpdateNodeEndpointsIdempotencyWindowAndReplay(t *testing.T) {
	env := newEnv(t, nil)
	owner, initRes := env.initOwner()
	spaceID := initRes.SpaceID
	node := newTestDevice(t, "node")
	env.registerNode(owner, spaceID, node, "node-a")
	issued, exp := env.window(5 * time.Minute)
	eps := []domain.EndpointHint{{Kind: domain.EndpointKindLAN, Address: "192.168.1.20:8443"}}
	req := signedEndpointUpdate(t, spaceID, node, "op_idem", eps, issued, exp)

	first, err := env.svc.UpdateNodeEndpoints(context.Background(), req)
	if err != nil {
		t.Fatalf("first update: %v", err)
	}
	snapsAfterFirst := env.countRows("directory_snapshots")
	okAuditAfterFirst := env.countAudit("update_node_endpoints", "ok", "")

	// Same key and payload returns the original applied sequence and current latest
	// snapshot without creating a new snapshot or success audit.
	replay, err := env.svc.UpdateNodeEndpoints(context.Background(), req)
	if err != nil {
		t.Fatalf("replay: %v", err)
	}
	if !replay.Replayed || replay.AppliedDirectorySeq != first.AppliedDirectorySeq || replay.DirectorySeq != first.DirectorySeq {
		t.Fatalf("replay result: %+v first=%+v", replay, first)
	}
	if env.countRows("directory_snapshots") != snapsAfterFirst || env.countAudit("update_node_endpoints", "ok", "") != okAuditAfterFirst {
		t.Fatal("replay mutated snapshots or success audit")
	}
	if !bytes.Equal(replay.Snapshot.Blob, first.Snapshot.Blob) {
		t.Fatal("replay snapshot differs")
	}

	// Same key with different payload conflicts.
	changed := signedEndpointUpdate(t, spaceID, node, "op_idem", []domain.EndpointHint{{Kind: domain.EndpointKindLAN, Address: "192.168.1.21:8443"}}, issued, exp)
	_, err = env.svc.UpdateNodeEndpoints(context.Background(), changed)
	requireCode(t, err, domain.CodeIdempotencyConflict)

	// Another update moves the latest sequence; replay still reports original applied
	// sequence and the current latest snapshot.
	issued2, exp2 := env.window(5 * time.Minute)
	second, err := env.svc.UpdateNodeEndpoints(context.Background(), signedEndpointUpdate(t, spaceID, node, "op_idem_2", []domain.EndpointHint{{Kind: domain.EndpointKindLAN, Address: "192.168.1.22:8443"}}, issued2, exp2))
	if err != nil {
		t.Fatalf("second update: %v", err)
	}
	if second.DirectorySeq != first.DirectorySeq+1 {
		t.Fatalf("second seq: %+v", second)
	}
	// Advance well beyond the original validity window: idempotent replay still
	// succeeds and creates nothing new.
	env.clock.Advance(30 * time.Minute)
	replayLate, err := env.svc.UpdateNodeEndpoints(context.Background(), req)
	if err != nil {
		t.Fatalf("late replay: %v", err)
	}
	if !replayLate.Replayed || replayLate.AppliedDirectorySeq != first.AppliedDirectorySeq || replayLate.DirectorySeq != second.DirectorySeq {
		t.Fatalf("late replay: %+v", replayLate)
	}
	if !bytes.Equal(replayLate.Snapshot.Blob, second.Snapshot.Blob) {
		t.Fatal("late replay did not return latest snapshot")
	}
	if env.countRows("directory_snapshots") != snapsAfterFirst+1 || env.countAudit("update_node_endpoints", "ok", "") != okAuditAfterFirst+1 {
		t.Fatal("late replay mutated snapshots or success audit")
	}

	// A stale signed update under a new op id is rejected by the time window.
	_, err = env.svc.UpdateNodeEndpoints(context.Background(), signedEndpointUpdate(t, spaceID, node, "op_stale", eps, issued, exp))
	requireCode(t, err, domain.CodeRequestExpired)
}

func TestControlV1ToV2MigrationPreservesData(t *testing.T) {
	env := newEnv(t, nil)
	owner, initRes := env.initOwner()
	spaceID := initRes.SpaceID
	node := newTestDevice(t, "node")
	env.registerNode(owner, spaceID, node, "node-a")
	dir := env.dir
	clock := env.clock
	if err := env.svc.Close(); err != nil {
		t.Fatalf("close: %v", err)
	}
	// Downgrade the schema to v1 shape and drop the v2 migration record.
	dbPath := filepath.Join(dir, "control.db")
	raw, err := sql.Open("sqlite", "file:"+dbPath)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := raw.Exec(`ALTER TABLE nodes DROP COLUMN endpoints_json`); err != nil {
		t.Fatalf("drop column: %v", err)
	}
	if _, err := raw.Exec(`DROP TABLE enrollment_bootstrap_nodes`); err != nil {
		t.Fatalf("drop enrollment_bootstrap_nodes: %v", err)
	}
	if _, err := raw.Exec(`DROP TABLE enrollment_tickets`); err != nil {
		t.Fatalf("drop enrollment_tickets: %v", err)
	}
	for _, table := range []string{"superbot_replacements", "superbot_actions", "superbot_messages", "superbot_goals"} {
		if _, err := raw.Exec(`DROP TABLE IF EXISTS ` + table); err != nil {
			t.Fatalf("drop %s: %v", table, err)
		}
	}
	if _, err := raw.Exec(`DELETE FROM schema_migrations WHERE version IN (2, 3, 4, 5)`); err != nil {
		t.Fatalf("delete migration rows: %v", err)
	}
	if err := raw.Close(); err != nil {
		t.Fatal(err)
	}
	// Reopen runs migration v2 on the existing v1 database.
	reopened, err := Open(Config{DataDir: dir, Clock: clock})
	if err != nil {
		t.Fatalf("reopen: %v", err)
	}
	defer reopened.Close()
	snap, err := reopened.GetDirectorySnapshot(context.Background(), env.readReq(spaceID, node, domain.RequestKindDirectorySnapshot, 5*time.Minute))
	if err != nil {
		t.Fatalf("snapshot after upgrade: %v", err)
	}
	decoded := verifySnapshot(t, initRes.AuthorityPublicKey, snap)
	if len(decoded.Nodes) != 1 || decoded.Nodes[0].NodeID != node.id || len(decoded.Nodes[0].Endpoints) != 0 {
		t.Fatalf("upgraded snapshot: %+v", decoded.Nodes)
	}
	// Endpoint updates work after upgrade.
	issued, exp := env.window(5 * time.Minute)
	res, err := reopened.UpdateNodeEndpoints(context.Background(), signedEndpointUpdate(t, spaceID, node, "op_after_upgrade", []domain.EndpointHint{{Kind: domain.EndpointKindLAN, Address: "192.168.1.20:8443"}}, issued, exp))
	if err != nil {
		t.Fatalf("update after upgrade: %v", err)
	}
	decoded = verifySnapshot(t, initRes.AuthorityPublicKey, res.Snapshot)
	if len(decoded.Nodes) != 1 || len(decoded.Nodes[0].Endpoints) != 1 {
		t.Fatalf("endpoints after upgrade: %+v", decoded.Nodes)
	}
	_ = owner
}
