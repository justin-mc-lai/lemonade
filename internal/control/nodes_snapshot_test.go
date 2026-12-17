package control

import (
	"bytes"
	"context"
	"crypto/ed25519"
	"errors"
	"log/slog"
	"testing"
	"time"

	"github.com/lemonade-app/lemonade/internal/domain"
)

func signRegisterNodeReq(t *testing.T, owner *testDevice, req RegisterNodeRequest) RegisterNodeRequest {
	t.Helper()
	payload := domain.EncodeRegisterNodePayload(req.SpaceID, req.NodeID, req.Ed25519Public, req.X25519Public,
		req.Name, req.Nonce, req.NodeIssuedAt, req.NodeExpiresAt)
	op := domain.SpaceOp{
		SpaceID: req.SpaceID, OpID: req.OwnerOpID, OpType: OpRegisterNode, DeviceID: owner.id,
		IssuedAt: req.OwnerIssuedAt, ExpiresAt: req.OwnerExpiresAt, TargetID: req.NodeID, Payload: payload,
	}
	req.OwnerDeviceID = owner.id
	req.OwnerSignature = owner.signSpaceOp(t, op)
	return req
}

func TestRegisterNodeAndSnapshot(t *testing.T) {
	env := newEnv(t, nil)
	owner, initRes := env.initOwner()
	spaceID := initRes.SpaceID
	node := newTestDevice(t, "node")
	req := env.registerNodeReq(owner, spaceID, node, "node-1", "op-reg-1")
	res, err := env.svc.RegisterNode(context.Background(), req)
	if err != nil {
		t.Fatalf("RegisterNode: %v", err)
	}
	if res.NodeID != node.id || res.SpaceID != spaceID {
		t.Fatalf("unexpected node result: %+v", res)
	}
	if !bytes.Equal(res.AuthorityPublicKey, initRes.AuthorityPublicKey) || res.AuthorityFingerprint != initRes.AuthorityFingerprint {
		t.Fatalf("authority pin mismatch")
	}
	if res.AuthVersion != 2 || res.DirectorySeq != 2 {
		t.Fatalf("unexpected versions %d/%d", res.AuthVersion, res.DirectorySeq)
	}
	decoded := verifySnapshot(t, res.AuthorityPublicKey, res.Snapshot)
	if decoded.SpaceID != spaceID || decoded.DirectorySeq != 2 || decoded.AuthVersion != 2 {
		t.Fatalf("snapshot header mismatch: %+v", decoded)
	}
	n := findNode(decoded, node.id)
	if n == nil || n.Status != domain.StatusActive || n.Name != "node-1" || !bytes.Equal(n.Ed25519Public, node.edPub) || !bytes.Equal(n.X25519Public, node.xPub) {
		t.Fatalf("unexpected node entry: %+v", n)
	}
	if n.RevokedAtVersion != 0 {
		t.Fatalf("active node has revoked version %d", n.RevokedAtVersion)
	}
	if env.countRows("nodes") != 1 {
		t.Fatalf("expected 1 node row, got %d", env.countRows("nodes"))
	}
	if n := env.countAudit("register_node", "ok", ""); n != 1 {
		t.Fatalf("expected 1 register audit, got %d", n)
	}
	if n := env.countAudit("directory_snapshot.issued", "ok", ""); n != 2 {
		t.Fatalf("expected 2 snapshot audits, got %d", n)
	}

	// Same OwnerOpID retry returns stored result and snapshot.
	retry, err := env.svc.RegisterNode(context.Background(), req)
	if err != nil {
		t.Fatalf("retry RegisterNode: %v", err)
	}
	if retry.AuthVersion != 2 || retry.DirectorySeq != 2 || !bytes.Equal(retry.Snapshot.Digest, res.Snapshot.Digest) {
		t.Fatalf("retry result mismatch: %+v", retry)
	}
	if env.countRows("nodes") != 1 || env.countRows("directory_snapshots") != 2 {
		t.Fatalf("retry changed state")
	}
	if n := env.countAudit("register_node", "ok", ""); n != 1 {
		t.Fatalf("retry wrote extra audit: %d", n)
	}

	// Duplicate registration with a new owner opID returns original result/version.
	reqDup := env.registerNodeReq(owner, spaceID, node, "node-1", "op-reg-dup")
	dup, err := env.svc.RegisterNode(context.Background(), reqDup)
	if err != nil {
		t.Fatalf("duplicate RegisterNode: %v", err)
	}
	if dup.AuthVersion != 2 || dup.DirectorySeq != 2 || !bytes.Equal(dup.Snapshot.Digest, res.Snapshot.Digest) {
		t.Fatalf("duplicate result mismatch: %+v", dup)
	}
	if av, ds := env.spaceVersions(); av != 2 || ds != 2 {
		t.Fatalf("duplicate changed versions: %d/%d", av, ds)
	}
	if env.countRows("nodes") != 1 || env.countRows("directory_snapshots") != 2 {
		t.Fatalf("duplicate changed state")
	}

	// Same node ID with different keys conflicts.
	node2 := newTestDevice(t, "node")
	node2.id = node.id
	_, err = env.svc.RegisterNode(context.Background(), env.registerNodeReq(owner, spaceID, node2, "node-1", domain.NewID("op")))
	requireCode(t, err, domain.CodeNodeKeyConflict)
	// New node ID reusing keys conflicts.
	node3 := newTestDevice(t, "node")
	node3.edPub, node3.edPriv = node.edPub, node.edPriv
	_, err = env.svc.RegisterNode(context.Background(), env.registerNodeReq(owner, spaceID, node3, "node-3", domain.NewID("op")))
	requireCode(t, err, domain.CodeNodeKeyConflict)
	if env.countRows("nodes") != 1 {
		t.Fatalf("conflicts created nodes")
	}
	if n := env.countAudit("register_node", "failed", domain.CodeNodeKeyConflict); n != 2 {
		t.Fatalf("expected 2 key conflict audits, got %d", n)
	}

	// Non-owner is denied.
	collab, _ := env.addMember(owner, spaceID, string(domain.RoleCollaborator), domain.NodeScope{All: true})
	node4 := newTestDevice(t, "node")
	_, err = env.svc.RegisterNode(context.Background(), env.registerNodeReq(collab, spaceID, node4, "node-4", domain.NewID("op")))
	requireCode(t, err, domain.CodeRoleDenied)
	if n := env.countAudit("register_node", "denied", domain.CodeRoleDenied); n != 1 {
		t.Fatalf("expected role denial audit, got %d", n)
	}

	// Invalid owner signature.
	badOwner := env.registerNodeReq(owner, spaceID, node4, "node-4", domain.NewID("op"))
	badOwner.OwnerSignature = append([]byte(nil), badOwner.OwnerSignature...)
	badOwner.OwnerSignature[0] ^= 0x01
	_, err = env.svc.RegisterNode(context.Background(), badOwner)
	requireCode(t, err, domain.CodeInvalidSignature)

	// Invalid node proof signature.
	badNode := env.registerNodeReq(owner, spaceID, node4, "node-4", domain.NewID("op"))
	badNode.NodeSignature = append([]byte(nil), badNode.NodeSignature...)
	badNode.NodeSignature[0] ^= 0x01
	_, err = env.svc.RegisterNode(context.Background(), badNode)
	requireCode(t, err, domain.CodeInvalidSignature)

	// Tampered node metadata with a freshly signed owner op still fails node proof.
	tampered := env.registerNodeReq(owner, spaceID, node4, "node-4", domain.NewID("op"))
	tampered.Name = "evil-name"
	tampered = signRegisterNodeReq(t, owner, tampered)
	_, err = env.svc.RegisterNode(context.Background(), tampered)
	requireCode(t, err, domain.CodeInvalidSignature)

	// Cross-space node proof.
	now := env.now()
	cross := env.registerNodeReq(owner, spaceID, node4, "node-4", domain.NewID("op"))
	crossSig, err := domain.SignNodeRegistration(node4.edPriv, "space_other", node4.id, node4.edPub, node4.xPub,
		cross.Name, cross.Nonce, cross.NodeIssuedAt, cross.NodeExpiresAt)
	if err != nil {
		t.Fatalf("sign cross-space proof: %v", err)
	}
	cross.NodeSignature = crossSig
	cross = signRegisterNodeReq(t, owner, cross)
	_, err = env.svc.RegisterNode(context.Background(), cross)
	requireCode(t, err, domain.CodeInvalidSignature)

	// Expired node proof (owner op valid).
	expiredNode := env.registerNodeReq(owner, spaceID, node4, "node-4", domain.NewID("op"))
	expiredNode.NodeIssuedAt = now - (10 * time.Minute).Milliseconds()
	expiredNode.NodeExpiresAt = now - (5 * time.Minute).Milliseconds()
	expSig, err := domain.SignNodeRegistration(node4.edPriv, spaceID, node4.id, node4.edPub, node4.xPub,
		expiredNode.Name, expiredNode.Nonce, expiredNode.NodeIssuedAt, expiredNode.NodeExpiresAt)
	if err != nil {
		t.Fatalf("sign expired proof: %v", err)
	}
	expiredNode.NodeSignature = expSig
	expiredNode = signRegisterNodeReq(t, owner, expiredNode)
	_, err = env.svc.RegisterNode(context.Background(), expiredNode)
	requireCode(t, err, domain.CodeRequestExpired)

	// Expired owner op.
	expiredOwner := env.registerNodeReq(owner, spaceID, node4, "node-4", domain.NewID("op"))
	expiredOwner.OwnerIssuedAt = now - (10 * time.Minute).Milliseconds()
	expiredOwner.OwnerExpiresAt = now - (5 * time.Minute).Milliseconds()
	expiredOwner = signRegisterNodeReq(t, owner, expiredOwner)
	_, err = env.svc.RegisterNode(context.Background(), expiredOwner)
	requireCode(t, err, domain.CodeRequestExpired)
	if env.countRows("nodes") != 1 {
		t.Fatalf("invalid registrations created nodes")
	}
}

func TestNodeRevocationAndReuse(t *testing.T) {
	env := newEnv(t, nil)
	owner, initRes := env.initOwner()
	spaceID := initRes.SpaceID
	node := newTestDevice(t, "node")
	env.registerNode(owner, spaceID, node, "node-1")
	req := env.revokeNodeReq(owner, spaceID, "op-rn-1", node.id)
	res, err := env.svc.RevokeNode(context.Background(), req)
	if err != nil {
		t.Fatalf("RevokeNode: %v", err)
	}
	if res.NodeID != node.id || res.Status != domain.StatusRevoked || res.AuthVersion != 3 || res.DirectorySeq != 3 {
		t.Fatalf("unexpected revoke result: %+v", res)
	}
	var status string
	var revokedAt int64
	if err := env.svc.DB().ReadDB().QueryRow(`SELECT status, revoked_at_version FROM nodes WHERE node_id = ?`, node.id).Scan(&status, &revokedAt); err != nil {
		t.Fatalf("node row: %v", err)
	}
	if status != domain.StatusRevoked || uint64(revokedAt) != res.AuthVersion {
		t.Fatalf("unexpected node row %s/%d", status, revokedAt)
	}
	if env.countRows("directory_snapshots") != 3 {
		t.Fatalf("expected snapshot for node revoke")
	}
	if n := env.countAudit("revoke_node", "ok", ""); n != 1 {
		t.Fatalf("expected 1 revoke node audit, got %d", n)
	}
	if n := env.countAudit("directory_snapshot.issued", "ok", ""); n != 3 {
		t.Fatalf("expected 3 snapshot audits, got %d", n)
	}

	// Duplicate revoke with same and new OpIDs is idempotent.
	snapBefore := env.countRows("directory_snapshots")
	dup, err := env.svc.RevokeNode(context.Background(), req)
	if err != nil || dup.Status != domain.StatusRevoked || dup.AuthVersion != 3 || dup.DirectorySeq != 3 {
		t.Fatalf("duplicate revoke node: %+v, %v", dup, err)
	}
	dup2, err := env.svc.RevokeNode(context.Background(), env.revokeNodeReq(owner, spaceID, domain.NewID("op"), node.id))
	if err != nil || dup2.Status != domain.StatusRevoked || dup2.AuthVersion != 3 || dup2.DirectorySeq != 3 {
		t.Fatalf("new-op duplicate revoke node: %+v, %v", dup2, err)
	}
	if env.countRows("directory_snapshots") != snapBefore {
		t.Fatalf("duplicate revoke issued snapshot")
	}
	if n := env.countAudit("revoke_node", "ok", ""); n != 1 {
		t.Fatalf("duplicate revoke wrote audit: %d", n)
	}

	// Revoked node identity cannot re-register, same ID or same keys.
	_, err = env.svc.RegisterNode(context.Background(), env.registerNodeReq(owner, spaceID, node, "node-1", domain.NewID("op")))
	requireCode(t, err, domain.CodeNodeRevoked)
	nodeNew := newTestDevice(t, "node")
	nodeNew.edPub, nodeNew.edPriv = node.edPub, node.edPriv
	nodeNew.xPub, nodeNew.xPriv = node.xPub, node.xPriv
	_, err = env.svc.RegisterNode(context.Background(), env.registerNodeReq(owner, spaceID, nodeNew, "node-new", domain.NewID("op")))
	requireCode(t, err, domain.CodeNodeRevoked)
	if av, ds := env.spaceVersions(); av != 3 || ds != 3 {
		t.Fatalf("revoked re-register changed versions: %d/%d", av, ds)
	}

	// Non-owner and unknown node.
	collab, _ := env.addMember(owner, spaceID, string(domain.RoleCollaborator), domain.NodeScope{All: true})
	_, err = env.svc.RevokeNode(context.Background(), env.revokeNodeReq(collab, spaceID, domain.NewID("op"), node.id))
	requireCode(t, err, domain.CodeRoleDenied)
	_, err = env.svc.RevokeNode(context.Background(), env.revokeNodeReq(owner, spaceID, domain.NewID("op"), "node_missing"))
	requireCode(t, err, domain.CodeNotFound)
}

func TestSnapshotReadAndVerification(t *testing.T) {
	env := newEnv(t, func(c *Config) {
		c.OfflineGrace = 2 * time.Hour
		c.RenewalLead = 30 * time.Minute
	})
	owner, initRes := env.initOwner()
	spaceID := initRes.SpaceID
	node := newTestDevice(t, "node")
	reg := env.registerNode(owner, spaceID, node, "node-1")

	read := env.readReq(spaceID, node, domain.RequestKindDirectorySnapshot, 5*time.Minute)
	snap1, err := env.svc.GetDirectorySnapshot(context.Background(), read)
	if err != nil {
		t.Fatalf("GetDirectorySnapshot: %v", err)
	}
	if snap1.DirectorySeq != 2 || snap1.AuthVersion != 2 || !bytes.Equal(snap1.Digest, reg.Snapshot.Digest) {
		t.Fatalf("unexpected snapshot: seq=%d auth=%d", snap1.DirectorySeq, snap1.AuthVersion)
	}
	verifySnapshot(t, env.svc.AuthorityPublicKey(), snap1)

	// Same sequence returns the identical blob/digest.
	snap1b, err := env.svc.GetDirectorySnapshot(context.Background(), env.readReq(spaceID, node, domain.RequestKindDirectorySnapshot, 5*time.Minute))
	if err != nil {
		t.Fatalf("second GetDirectorySnapshot: %v", err)
	}
	if snap1b.DirectorySeq != snap1.DirectorySeq || !bytes.Equal(snap1b.Digest, snap1.Digest) || !bytes.Equal(snap1b.Blob, snap1.Blob) {
		t.Fatalf("same seq snapshot differs")
	}

	// Tampering blob or signature fails verification.
	badBlob := append([]byte(nil), snap1.Blob...)
	badBlob[len(badBlob)-1] ^= 0x01
	if _, err := domain.VerifyDirectorySnapshot(ed25519.PublicKey(env.svc.AuthorityPublicKey()), badBlob, snap1.Signature); err == nil {
		t.Fatalf("tampered blob verified")
	}
	if bytes.Equal(domain.SHA256(badBlob), snap1.Digest) {
		t.Fatalf("tampered blob kept digest")
	}
	badSig := append([]byte(nil), snap1.Signature...)
	badSig[0] ^= 0x01
	if _, err := domain.VerifyDirectorySnapshot(ed25519.PublicKey(env.svc.AuthorityPublicKey()), snap1.Blob, badSig); err == nil {
		t.Fatalf("tampered signature verified")
	}

	// Snapshot from another Space does not verify with this authority key.
	env2 := newEnv(t, nil)
	_, init2 := env2.initOwner()
	if init2.SpaceID == spaceID {
		t.Fatalf("independent spaces share id")
	}
	if _, err := domain.VerifyDirectorySnapshot(ed25519.PublicKey(env2.svc.AuthorityPublicKey()), snap1.Blob, snap1.Signature); err == nil {
		t.Fatalf("cross-space snapshot verified")
	}

	// Authorization change issues a new higher sequence snapshot; old snapshot stays valid history.
	env.addMember(owner, spaceID, string(domain.RoleCollaborator), domain.NodeScope{All: true})
	snap2, err := env.svc.GetDirectorySnapshot(context.Background(), env.readReq(spaceID, node, domain.RequestKindDirectorySnapshot, 5*time.Minute))
	if err != nil {
		t.Fatalf("GetDirectorySnapshot after auth change: %v", err)
	}
	if snap2.DirectorySeq != 3 || snap2.AuthVersion != 3 || bytes.Equal(snap2.Digest, snap1.Digest) {
		t.Fatalf("unexpected new snapshot: seq=%d auth=%d", snap2.DirectorySeq, snap2.AuthVersion)
	}
	verifySnapshot(t, env.svc.AuthorityPublicKey(), snap2)
	if decodedOld, err := domain.VerifyDirectorySnapshot(ed25519.PublicKey(env.svc.AuthorityPublicKey()), snap1.Blob, snap1.Signature); err != nil || decodedOld.DirectorySeq != 2 {
		t.Fatalf("old snapshot no longer verifies: %v", err)
	}

	// Renewal: before lead nothing changes; inside lead sequence advances while auth_version stays.
	baseAv, baseDs := env.spaceVersions()
	env.clock.Advance(time.Hour + 29*time.Minute)
	noRenew, err := env.svc.GetDirectorySnapshot(context.Background(), env.readReq(spaceID, node, domain.RequestKindDirectorySnapshot, 5*time.Minute))
	if err != nil {
		t.Fatalf("GetDirectorySnapshot before renewal: %v", err)
	}
	if noRenew.DirectorySeq != snap2.DirectorySeq || !bytes.Equal(noRenew.Digest, snap2.Digest) {
		t.Fatalf("renewed too early: seq=%d", noRenew.DirectorySeq)
	}
	env.clock.Advance(2 * time.Minute)
	renewAt := env.now()
	renewed, err := env.svc.GetDirectorySnapshot(context.Background(), env.readReq(spaceID, node, domain.RequestKindDirectorySnapshot, 5*time.Minute))
	if err != nil {
		t.Fatalf("GetDirectorySnapshot renewal: %v", err)
	}
	if renewed.DirectorySeq != baseDs+1 || renewed.AuthVersion != baseAv || renewed.IssuedAt != renewAt ||
		renewed.ValidUntil != renewAt+(2*time.Hour).Milliseconds() || bytes.Equal(renewed.Digest, snap2.Digest) {
		t.Fatalf("unexpected renewal snapshot: %+v", renewed)
	}
	verifySnapshot(t, env.svc.AuthorityPublicKey(), renewed)
	if av, ds := env.spaceVersions(); av != baseAv || ds != baseDs+1 {
		t.Fatalf("renewal changed versions unexpectedly: %d/%d", av, ds)
	}
	if n := env.countAudit("directory_snapshot.issued", "ok", ""); n != 4 {
		t.Fatalf("expected 4 snapshot audits, got %d", n)
	}
	var detail string
	if err := env.svc.DB().ReadDB().QueryRow(`SELECT detail FROM audit_log WHERE action = 'directory_snapshot.issued' ORDER BY audit_id DESC LIMIT 1`).Scan(&detail); err != nil {
		t.Fatalf("snapshot audit detail: %v", err)
	}
	if !bytes.Contains([]byte(detail), []byte(`"reason":"renewal"`)) {
		t.Fatalf("renewal audit detail missing reason: %s", detail)
	}

	// Expired snapshot also renews with the same auth_version.
	env.clock.Advance(3 * time.Hour)
	expiredRenew, err := env.svc.GetDirectorySnapshot(context.Background(), env.readReq(spaceID, node, domain.RequestKindDirectorySnapshot, 5*time.Minute))
	if err != nil {
		t.Fatalf("GetDirectorySnapshot expired renewal: %v", err)
	}
	if expiredRenew.DirectorySeq != renewed.DirectorySeq+1 || expiredRenew.AuthVersion != baseAv {
		t.Fatalf("unexpected expired renewal: %+v", expiredRenew)
	}
	verifySnapshot(t, env.svc.AuthorityPublicKey(), expiredRenew)

	// A tampered stored snapshot at a fixed sequence changes digest and fails verification.
	var blob, sig, digest []byte
	if err := env.svc.DB().ReadDB().QueryRow(`SELECT blob, signature, digest FROM directory_snapshots WHERE directory_seq = ?`, snap1.DirectorySeq).Scan(&blob, &sig, &digest); err != nil {
		t.Fatalf("load stored snapshot: %v", err)
	}
	if !bytes.Equal(digest, domain.SHA256(blob)) {
		t.Fatalf("stored digest mismatch")
	}
	blob[len(blob)-1] ^= 0x01
	if _, err := domain.VerifyDirectorySnapshot(ed25519.PublicKey(env.svc.AuthorityPublicKey()), blob, sig); err == nil {
		t.Fatalf("tampered stored snapshot verified")
	}
	if bytes.Equal(domain.SHA256(blob), digest) {
		t.Fatalf("tampered stored snapshot digest matched")
	}
}

func TestEveryAuthChangePersistsSnapshot(t *testing.T) {
	env := newEnv(t, nil)
	owner, initRes := env.initOwner()
	spaceID := initRes.SpaceID

	assertSnapshot := func(seq, auth uint64) *domain.DirectorySnapshot {
		t.Helper()
		var rowAuth, issuedAt, validUntil int64
		var spaceIDRow string
		var blob, sig, digest []byte
		if err := env.svc.DB().ReadDB().QueryRow(`SELECT space_id, auth_version, issued_at, valid_until, blob, signature, digest FROM directory_snapshots WHERE directory_seq = ?`, int64(seq)).
			Scan(&spaceIDRow, &rowAuth, &issuedAt, &validUntil, &blob, &sig, &digest); err != nil {
			t.Fatalf("snapshot row seq %d: %v", seq, err)
		}
		if uint64(rowAuth) != auth {
			t.Fatalf("snapshot seq %d auth %d != %d", seq, rowAuth, auth)
		}
		snap := &domain.SignedSnapshot{Blob: blob, Signature: sig, Digest: digest, DirectorySeq: seq, AuthVersion: auth, IssuedAt: issuedAt, ValidUntil: validUntil, SpaceID: spaceIDRow}
		return verifySnapshot(t, env.svc.AuthorityPublicKey(), snap)
	}
	assertSnapshot(1, 1)

	node := newTestDevice(t, "node")
	reg := env.registerNode(owner, spaceID, node, "node-1")
	if reg.AuthVersion != 2 || reg.DirectorySeq != 2 {
		t.Fatalf("register versions %d/%d", reg.AuthVersion, reg.DirectorySeq)
	}
	assertSnapshot(reg.DirectorySeq, reg.AuthVersion)

	inv := env.issueInvite(owner, spaceID, string(domain.RoleCollaborator), domain.NodeScope{All: true})
	dev := newTestDevice(t, "dev")
	claim := env.claim(dev, inv.Token, "nonce-"+dev.id)
	app, err := env.svc.ApproveInviteClaim(context.Background(), env.approveReq(owner, spaceID, domain.NewID("op"), claim.ClaimID))
	if err != nil {
		t.Fatalf("approve: %v", err)
	}
	if app.AuthVersion != 3 || app.DirectorySeq != 3 {
		t.Fatalf("approve versions %d/%d", app.AuthVersion, app.DirectorySeq)
	}
	snap := assertSnapshot(app.DirectorySeq, app.AuthVersion)
	if findDevice(snap, dev.id) == nil {
		t.Fatalf("approve snapshot missing device")
	}

	upd, err := env.svc.UpdateDeviceAuthorization(context.Background(),
		env.updateAuthReq(owner, spaceID, domain.NewID("op"), dev.id, string(domain.RoleViewer), domain.NodeScope{NodeIDs: []string{node.id}}))
	if err != nil {
		t.Fatalf("update auth: %v", err)
	}
	snap = assertSnapshot(upd.DirectorySeq, upd.AuthVersion)
	if d := findDevice(snap, dev.id); d == nil || d.Role != string(domain.RoleViewer) || !domain.ScopeAllows(d.NodeScope, node.id) {
		t.Fatalf("update snapshot mismatch: %+v", d)
	}

	rn, err := env.svc.RevokeNode(context.Background(), env.revokeNodeReq(owner, spaceID, domain.NewID("op"), node.id))
	if err != nil {
		t.Fatalf("revoke node: %v", err)
	}
	snap = assertSnapshot(rn.DirectorySeq, rn.AuthVersion)
	if n := findNode(snap, node.id); n == nil || n.Status != domain.StatusRevoked {
		t.Fatalf("revoke node snapshot mismatch: %+v", n)
	}

	rd, err := env.svc.RevokeDevice(context.Background(), env.revokeDeviceReq(owner, spaceID, domain.NewID("op"), dev.id))
	if err != nil {
		t.Fatalf("revoke device: %v", err)
	}
	snap = assertSnapshot(rd.DirectorySeq, rd.AuthVersion)
	if d := findDevice(snap, dev.id); d == nil || d.Status != domain.StatusRevoked || d.RevokedAtVersion != rd.AuthVersion {
		t.Fatalf("revoke device snapshot mismatch: %+v", d)
	}
	av, ds := env.spaceVersions()
	if av != rd.AuthVersion || ds != rd.DirectorySeq {
		t.Fatalf("space versions %d/%d != result %d/%d", av, ds, rd.AuthVersion, rd.DirectorySeq)
	}
}

func TestSnapshotReadAuthorization(t *testing.T) {
	env := newEnv(t, nil)
	owner, initRes := env.initOwner()
	spaceID := initRes.SpaceID
	unknown := newTestDevice(t, "node")
	_, err := env.svc.GetDirectorySnapshot(context.Background(), env.readReq(spaceID, unknown, domain.RequestKindDirectorySnapshot, 5*time.Minute))
	requireCode(t, err, domain.CodeMembershipNotActive)
	if n := env.countAudit("get_directory_snapshot", "denied", domain.CodeMembershipNotActive); n != 1 {
		t.Fatalf("expected unknown node denial audit, got %d", n)
	}

	node := newTestDevice(t, "node")
	env.registerNode(owner, spaceID, node, "node-1")
	if _, err := env.svc.GetDirectorySnapshot(context.Background(), env.readReq(spaceID, node, domain.RequestKindDirectorySnapshot, 5*time.Minute)); err != nil {
		t.Fatalf("active node read: %v", err)
	}

	tampered := env.readReq(spaceID, node, domain.RequestKindDirectorySnapshot, 5*time.Minute)
	tampered.Signature = append([]byte(nil), tampered.Signature...)
	tampered.Signature[0] ^= 0x01
	_, err = env.svc.GetDirectorySnapshot(context.Background(), tampered)
	requireCode(t, err, domain.CodeInvalidSignature)

	now := env.now()
	expired := env.readReqWithTimes(spaceID, node, domain.RequestKindDirectorySnapshot,
		now-(10*time.Minute).Milliseconds(), now-(5*time.Minute).Milliseconds())
	_, err = env.svc.GetDirectorySnapshot(context.Background(), expired)
	requireCode(t, err, domain.CodeReadExpired)

	future := env.readReqWithTimes(spaceID, node, domain.RequestKindDirectorySnapshot,
		now+(10*time.Minute).Milliseconds(), now+(20*time.Minute).Milliseconds())
	_, err = env.svc.GetDirectorySnapshot(context.Background(), future)
	requireCode(t, err, domain.CodeReadExpired)

	wrongKind := env.readReq(spaceID, node, domain.RequestKindWatchDirectory, 5*time.Minute)
	_, err = env.svc.GetDirectorySnapshot(context.Background(), wrongKind)
	requireCode(t, err, domain.CodeInvalidReadRequest)

	mutateAndSign := func(fn func(*domain.ReadRequest)) domain.ReadRequest {
		rr := env.readReq(spaceID, node, domain.RequestKindDirectorySnapshot, 5*time.Minute)
		fn(&rr)
		if err := domain.SignReadRequest(node.edPriv, &rr); err != nil {
			t.Fatalf("SignReadRequest: %v", err)
		}
		return rr
	}
	_, err = env.svc.GetDirectorySnapshot(context.Background(), mutateAndSign(func(rr *domain.ReadRequest) {
		rr.TargetService = domain.TargetServiceNode
	}))
	requireCode(t, err, domain.CodeInvalidReadRequest)
	_, err = env.svc.GetDirectorySnapshot(context.Background(), mutateAndSign(func(rr *domain.ReadRequest) {
		rr.SignerKind = domain.SignerKindDevice
	}))
	requireCode(t, err, domain.CodeInvalidReadRequest)
	_, err = env.svc.GetDirectorySnapshot(context.Background(), mutateAndSign(func(rr *domain.ReadRequest) {
		rr.SpaceID = "space_other"
	}))
	requireCode(t, err, domain.CodeInvalidReadRequest)

	if _, err := env.svc.RevokeNode(context.Background(), env.revokeNodeReq(owner, spaceID, domain.NewID("op"), node.id)); err != nil {
		t.Fatalf("revoke node: %v", err)
	}
	_, err = env.svc.GetDirectorySnapshot(context.Background(), env.readReq(spaceID, node, domain.RequestKindDirectorySnapshot, 5*time.Minute))
	requireCode(t, err, domain.CodeNodeRevoked)
	if n := env.countAudit("get_directory_snapshot", "denied", domain.CodeNodeRevoked); n != 1 {
		t.Fatalf("expected revoked node denial audit, got %d", n)
	}
	if n := env.countAudit("get_directory_snapshot", "denied", domain.CodeReadExpired); n != 2 {
		t.Fatalf("expected 2 expired read audits, got %d", n)
	}
	if n := env.countAudit("get_directory_snapshot", "denied", domain.CodeInvalidReadRequest); n != 4 {
		t.Fatalf("expected 4 invalid read audits, got %d", n)
	}

	// Watch rejects unknown and revoked nodes too.
	err = env.svc.WatchDirectoryVersion(context.Background(), env.readReq(spaceID, unknown, domain.RequestKindWatchDirectory, 5*time.Minute), func(domain.DirectoryVersion) error { return nil })
	requireCode(t, err, domain.CodeMembershipNotActive)
	err = env.svc.WatchDirectoryVersion(context.Background(), env.readReq(spaceID, node, domain.RequestKindWatchDirectory, 5*time.Minute), func(domain.DirectoryVersion) error { return nil })
	requireCode(t, err, domain.CodeNodeRevoked)
}

func receiveVersion(t *testing.T, ch <-chan domain.DirectoryVersion) domain.DirectoryVersion {
	t.Helper()
	select {
	case v := <-ch:
		return v
	case <-time.After(3 * time.Second):
		t.Fatalf("timed out waiting for directory version")
		return domain.DirectoryVersion{}
	}
}

func TestWatchDirectoryVersion(t *testing.T) {
	t.Run("updates renewal and revocation", func(t *testing.T) {
		env := newEnv(t, func(c *Config) {
			c.OfflineGrace = 2 * time.Hour
			c.RenewalLead = 30 * time.Minute
		})
		owner, initRes := env.initOwner()
		spaceID := initRes.SpaceID
		node := newTestDevice(t, "node")
		env.registerNode(owner, spaceID, node, "node-1")

		ctx, cancel := context.WithCancel(context.Background())
		defer cancel()
		versions := make(chan domain.DirectoryVersion, 16)
		errCh := make(chan error, 1)
		watchReq := env.readReq(spaceID, node, domain.RequestKindWatchDirectory, 4*time.Hour)
		go func() {
			errCh <- env.svc.WatchDirectoryVersion(ctx, watchReq, func(v domain.DirectoryVersion) error {
				versions <- v
				return nil
			})
		}()
		v0 := receiveVersion(t, versions)
		if v0.DirectorySeq != 2 || v0.AuthVersion != 2 {
			t.Fatalf("unexpected initial version: %+v", v0)
		}

		// Auth change broadcasts a new version.
		env.addMember(owner, spaceID, string(domain.RoleCollaborator), domain.NodeScope{All: true})
		v1 := receiveVersion(t, versions)
		if v1.DirectorySeq != 3 || v1.AuthVersion != 3 {
			t.Fatalf("unexpected auth change version: %+v", v1)
		}
		var latestDigest []byte
		if err := env.svc.DB().ReadDB().QueryRow(`SELECT digest FROM directory_snapshots ORDER BY directory_seq DESC LIMIT 1`).Scan(&latestDigest); err != nil {
			t.Fatalf("latest digest: %v", err)
		}
		if !bytes.Equal(v1.Digest, latestDigest) {
			t.Fatalf("watch digest mismatch")
		}

		// Renewal (no auth change) also broadcasts a new sequence with same auth_version.
		env.clock.Advance(time.Hour + 45*time.Minute)
		renewed, err := env.svc.GetDirectorySnapshot(context.Background(), env.readReq(spaceID, node, domain.RequestKindDirectorySnapshot, 5*time.Minute))
		if err != nil {
			t.Fatalf("renewal snapshot: %v", err)
		}
		if renewed.DirectorySeq != 4 || renewed.AuthVersion != 3 {
			t.Fatalf("unexpected renewal snapshot: %+v", renewed)
		}
		v2 := receiveVersion(t, versions)
		if v2.DirectorySeq != 4 || v2.AuthVersion != 3 || !bytes.Equal(v2.Digest, renewed.Digest) {
			t.Fatalf("unexpected renewal watch version: %+v", v2)
		}

		// Revoking the watching node wakes the watcher and closes it with node_revoked.
		if _, err := env.svc.RevokeNode(context.Background(), env.revokeNodeReq(owner, spaceID, domain.NewID("op"), node.id)); err != nil {
			t.Fatalf("revoke node: %v", err)
		}
		select {
		case err := <-errCh:
			requireCode(t, err, domain.CodeNodeRevoked)
		case <-time.After(3 * time.Second):
			t.Fatalf("watch did not close after node revocation")
		}
		if n := env.countAudit("watch_directory_version", "denied", domain.CodeNodeRevoked); n != 1 {
			t.Fatalf("expected watch revocation audit, got %d", n)
		}
	})

	t.Run("context cancel and callback error", func(t *testing.T) {
		env := newEnv(t, nil)
		owner, initRes := env.initOwner()
		spaceID := initRes.SpaceID
		node := newTestDevice(t, "node")
		env.registerNode(owner, spaceID, node, "node-1")

		ctx, cancel := context.WithCancel(context.Background())
		versions := make(chan domain.DirectoryVersion, 1)
		errCh := make(chan error, 1)
		watchReq := env.readReq(spaceID, node, domain.RequestKindWatchDirectory, 5*time.Minute)
		go func() {
			errCh <- env.svc.WatchDirectoryVersion(ctx, watchReq, func(v domain.DirectoryVersion) error {
				versions <- v
				return nil
			})
		}()
		_ = receiveVersion(t, versions)
		cancel()
		select {
		case err := <-errCh:
			if err != nil {
				t.Fatalf("expected nil on context cancel, got %v", err)
			}
		case <-time.After(3 * time.Second):
			t.Fatalf("watch did not stop on cancel")
		}

		sentinel := errors.New("callback stop")
		err := env.svc.WatchDirectoryVersion(context.Background(), env.readReq(spaceID, node, domain.RequestKindWatchDirectory, 5*time.Minute), func(domain.DirectoryVersion) error {
			return sentinel
		})
		if !errors.Is(err, sentinel) {
			t.Fatalf("expected callback error, got %v", err)
		}
	})

	t.Run("read request expiry closes watch", func(t *testing.T) {
		env := newEnv(t, nil)
		owner, initRes := env.initOwner()
		spaceID := initRes.SpaceID
		node := newTestDevice(t, "node")
		env.registerNode(owner, spaceID, node, "node-1")

		ctx, cancel := context.WithCancel(context.Background())
		defer cancel()
		versions := make(chan domain.DirectoryVersion, 4)
		errCh := make(chan error, 1)
		watchReq := env.readReq(spaceID, node, domain.RequestKindWatchDirectory, time.Minute)
		go func() {
			errCh <- env.svc.WatchDirectoryVersion(ctx, watchReq, func(v domain.DirectoryVersion) error {
				versions <- v
				return nil
			})
		}()
		_ = receiveVersion(t, versions)
		env.clock.Advance(2 * time.Minute)
		// Trigger a snapshot change so the watcher wakes and re-checks expiry.
		env.addMember(owner, spaceID, string(domain.RoleCollaborator), domain.NodeScope{All: true})
		select {
		case err := <-errCh:
			requireCode(t, err, domain.CodeReadExpired)
		case <-time.After(3 * time.Second):
			t.Fatalf("watch did not expire")
		}
		if n := env.countAudit("watch_directory_version", "denied", domain.CodeReadExpired); n != 1 {
			t.Fatalf("expected watch expiry audit, got %d", n)
		}
	})
}

func TestRestartReuse(t *testing.T) {
	dir := t.TempDir()
	clock := domain.NewFakeClock(time.Date(2026, 2, 3, 4, 5, 6, 0, time.UTC))
	logBuf := &safeBuffer{}
	cfg := Config{DataDir: dir, Clock: clock, Logger: slog.New(slog.NewTextHandler(logBuf, &slog.HandlerOptions{Level: slog.LevelDebug}))}
	svc1, err := Open(cfg)
	if err != nil {
		t.Fatalf("Open svc1: %v", err)
	}
	env1 := &testEnv{t: t, dir: dir, clock: clock, svc: svc1, logBuf: logBuf, cfg: cfg}
	owner, initRes := env1.initOwner()
	spaceID := initRes.SpaceID
	node := newTestDevice(t, "node")
	env1.registerNode(owner, spaceID, node, "node-1")
	inv := env1.issueInvite(owner, spaceID, string(domain.RoleCollaborator), domain.NodeScope{All: true})
	dev := newTestDevice(t, "dev")
	claim := env1.claim(dev, inv.Token, "nonce-"+dev.id)
	approveReq := env1.approveReq(owner, spaceID, "op-restart-approve", claim.ClaimID)
	app, err := svc1.ApproveInviteClaim(context.Background(), approveReq)
	if err != nil {
		t.Fatalf("approve: %v", err)
	}
	readReq := env1.readReq(spaceID, node, domain.RequestKindDirectorySnapshot, time.Hour)
	snapBefore, err := svc1.GetDirectorySnapshot(context.Background(), readReq)
	if err != nil {
		t.Fatalf("snapshot before restart: %v", err)
	}
	avBefore, dsBefore := env1.spaceVersions()
	auditBefore := env1.countAudit("approve_invite_claim", "ok", "")
	if err := svc1.Close(); err != nil {
		t.Fatalf("close svc1: %v", err)
	}

	svc2, err := Open(cfg)
	if err != nil {
		t.Fatalf("Open svc2: %v", err)
	}
	t.Cleanup(func() { _ = svc2.Close() })
	env2 := &testEnv{t: t, dir: dir, clock: clock, svc: svc2, logBuf: logBuf, cfg: cfg}
	if !bytes.Equal(svc2.AuthorityPublicKey(), initRes.AuthorityPublicKey) || svc2.AuthorityFingerprint() != initRes.AuthorityFingerprint {
		t.Fatalf("authority key changed across restart")
	}
	snapAfter, err := svc2.GetDirectorySnapshot(context.Background(), readReq)
	if err != nil {
		t.Fatalf("snapshot after restart: %v", err)
	}
	if snapAfter.DirectorySeq != snapBefore.DirectorySeq || !bytes.Equal(snapAfter.Digest, snapBefore.Digest) {
		t.Fatalf("snapshot changed across restart: %+v vs %+v", snapAfter, snapBefore)
	}
	verifySnapshot(t, svc2.AuthorityPublicKey(), snapAfter)
	if av, ds := env2.spaceVersions(); av != avBefore || ds != dsBefore {
		t.Fatalf("versions changed across restart: %d/%d", av, ds)
	}

	// Idempotent retry after restart returns the stored result without a version bump.
	app2, err := svc2.ApproveInviteClaim(context.Background(), approveReq)
	if err != nil {
		t.Fatalf("approve retry after restart: %v", err)
	}
	if app2.DeviceID != app.DeviceID || app2.AuthVersion != app.AuthVersion || app2.DirectorySeq != app.DirectorySeq {
		t.Fatalf("retry after restart mismatch: %+v", app2)
	}
	if av, ds := env2.spaceVersions(); av != avBefore || ds != dsBefore {
		t.Fatalf("retry after restart changed versions")
	}
	if n := env2.countAudit("approve_invite_claim", "ok", ""); n != auditBefore {
		t.Fatalf("retry after restart wrote audit: %d != %d", n, auditBefore)
	}

	// New operations continue to work on the reopened directory.
	inv2 := env2.issueInvite(owner, spaceID, string(domain.RoleViewer), domain.NodeScope{All: true})
	if inv2.Token == "" || !inv2.TokenReturned {
		t.Fatalf("new invite after restart failed: %+v", inv2)
	}
}
