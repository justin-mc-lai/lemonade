package control

import (
	"context"
	"sync"
	"testing"
	"time"

	"github.com/lemonade-app/lemonade/internal/domain"
)

func TestUpdateDeviceAuthorization(t *testing.T) {
	env := newEnv(t, nil)
	owner, initRes := env.initOwner()
	spaceID := initRes.SpaceID
	node1 := newTestDevice(t, "node")
	node2 := newTestDevice(t, "node")
	env.registerNode(owner, spaceID, node1, "node-1")
	env.registerNode(owner, spaceID, node2, "node-2")
	collab, _ := env.addMember(owner, spaceID, string(domain.RoleCollaborator), domain.NodeScope{All: true})
	baseAv, baseDs := env.spaceVersions()
	baseSnapshots := env.countRows("directory_snapshots")
	baseAudit := env.countAudit("update_device_authorization", "ok", "")

	scope := domain.NodeScope{NodeIDs: []string{node1.id, node1.id}}
	res, err := env.svc.UpdateDeviceAuthorization(context.Background(),
		env.updateAuthReq(owner, spaceID, "op-upd-1", collab.id, string(domain.RoleViewer), scope))
	if err != nil {
		t.Fatalf("UpdateDeviceAuthorization: %v", err)
	}
	if res.DeviceID != collab.id || res.Role != string(domain.RoleViewer) {
		t.Fatalf("unexpected update result: %+v", res)
	}
	if res.NodeScope.All || len(res.NodeScope.NodeIDs) != 1 || res.NodeScope.NodeIDs[0] != node1.id {
		t.Fatalf("scope not normalized: %+v", res.NodeScope)
	}
	if res.AuthVersion != baseAv+1 || res.DirectorySeq != baseDs+1 {
		t.Fatalf("unexpected versions %d/%d", res.AuthVersion, res.DirectorySeq)
	}
	var role, scopeAll, scopeIDs string
	var allInt int
	if err := env.svc.DB().ReadDB().QueryRow(`SELECT role, scope_all, scope_node_ids FROM devices WHERE device_id = ?`, collab.id).
		Scan(&role, &allInt, &scopeIDs); err != nil {
		t.Fatalf("device row: %v", err)
	}
	_ = scopeAll
	if role != string(domain.RoleViewer) || allInt != 0 || scopeIDs != `["`+node1.id+`"]` {
		t.Fatalf("unexpected device row %s %d %s", role, allInt, scopeIDs)
	}
	if env.countRows("directory_snapshots") != baseSnapshots+1 {
		t.Fatalf("update did not persist snapshot")
	}
	if n := env.countAudit("update_device_authorization", "ok", ""); n != baseAudit+1 {
		t.Fatalf("expected update audit, got %d", n)
	}
	// Snapshot at the returned sequence is signed and carries the new scope.
	read := env.readReq(spaceID, node1, domain.RequestKindDirectorySnapshot, 5*60*1e9)
	latest, err := env.svc.GetDirectorySnapshot(context.Background(), read)
	if err != nil {
		t.Fatalf("GetDirectorySnapshot: %v", err)
	}
	if latest.DirectorySeq != res.DirectorySeq || latest.AuthVersion != res.AuthVersion {
		t.Fatalf("latest snapshot versions %d/%d != %d/%d", latest.DirectorySeq, latest.AuthVersion, res.DirectorySeq, res.AuthVersion)
	}
	decoded := verifySnapshot(t, env.svc.AuthorityPublicKey(), latest)
	d := findDevice(decoded, collab.id)
	if d == nil || d.Role != string(domain.RoleViewer) || d.Status != domain.StatusActive {
		t.Fatalf("snapshot device mismatch: %+v", d)
	}
	if !domain.ScopeAllows(d.NodeScope, node1.id) || domain.ScopeAllows(d.NodeScope, node2.id) {
		t.Fatalf("snapshot scope mismatch: %+v", d.NodeScope)
	}

	// No-op update returns current versions without a new snapshot.
	snapCount := env.countRows("directory_snapshots")
	noop, err := env.svc.UpdateDeviceAuthorization(context.Background(),
		env.updateAuthReq(owner, spaceID, domain.NewID("op"), collab.id, string(domain.RoleViewer), scope))
	if err != nil {
		t.Fatalf("noop update: %v", err)
	}
	if noop.AuthVersion != res.AuthVersion || noop.DirectorySeq != res.DirectorySeq {
		t.Fatalf("noop changed versions: %+v", noop)
	}
	if env.countRows("directory_snapshots") != snapCount {
		t.Fatalf("noop issued snapshot")
	}

	// Invalid role is rejected.
	_, err = env.svc.UpdateDeviceAuthorization(context.Background(),
		env.updateAuthReq(owner, spaceID, domain.NewID("op"), collab.id, "admin", scope))
	requireCode(t, err, domain.CodeInvalidRole)
	if n := env.countAudit("update_device_authorization", "failed", domain.CodeInvalidRole); n != 1 {
		t.Fatalf("expected invalid role audit, got %d", n)
	}

	// Non-owner actor is rejected.
	_, err = env.svc.UpdateDeviceAuthorization(context.Background(),
		env.updateAuthReq(collab, spaceID, domain.NewID("op"), collab.id, string(domain.RoleCollaborator), domain.NodeScope{All: true}))
	requireCode(t, err, domain.CodeRoleDenied)

	// Unknown and revoked targets are rejected.
	_, err = env.svc.UpdateDeviceAuthorization(context.Background(),
		env.updateAuthReq(owner, spaceID, domain.NewID("op"), "dev_missing", string(domain.RoleViewer), domain.NodeScope{All: true}))
	requireCode(t, err, domain.CodeNotFound)

	temp, _ := env.addMember(owner, spaceID, string(domain.RoleViewer), domain.NodeScope{All: true})
	if _, err := env.svc.RevokeDevice(context.Background(), env.revokeDeviceReq(owner, spaceID, domain.NewID("op"), temp.id)); err != nil {
		t.Fatalf("revoke temp: %v", err)
	}
	_, err = env.svc.UpdateDeviceAuthorization(context.Background(),
		env.updateAuthReq(owner, spaceID, domain.NewID("op"), temp.id, string(domain.RoleCollaborator), domain.NodeScope{All: true}))
	requireCode(t, err, domain.CodeMembershipRevoked)

	// Promotion to owner normalizes scope to all; demotion is allowed while another owner remains.
	viewer2, _ := env.addMember(owner, spaceID, string(domain.RoleViewer), domain.NodeScope{All: true})
	promoted, err := env.svc.UpdateDeviceAuthorization(context.Background(),
		env.updateAuthReq(owner, spaceID, domain.NewID("op"), viewer2.id, string(domain.RoleOwner), domain.NodeScope{NodeIDs: []string{node1.id}}))
	if err != nil {
		t.Fatalf("promote: %v", err)
	}
	if promoted.Role != string(domain.RoleOwner) || !promoted.NodeScope.All {
		t.Fatalf("promotion scope not normalized: %+v", promoted)
	}
	demoted, err := env.svc.UpdateDeviceAuthorization(context.Background(),
		env.updateAuthReq(owner, spaceID, domain.NewID("op"), viewer2.id, string(domain.RoleCollaborator), domain.NodeScope{All: true}))
	if err != nil {
		t.Fatalf("demote with two owners: %v", err)
	}
	if demoted.Role != string(domain.RoleCollaborator) {
		t.Fatalf("unexpected demote result: %+v", demoted)
	}
	if n := countActiveOwnersDB(t, env.svc.DB().ReadDB()); n != 1 {
		t.Fatalf("expected 1 active owner, got %d", n)
	}
}

func TestLastOwnerProtection(t *testing.T) {
	env := newEnv(t, nil)
	owner, initRes := env.initOwner()
	spaceID := initRes.SpaceID
	av0, ds0 := env.spaceVersions()

	_, err := env.svc.UpdateDeviceAuthorization(context.Background(),
		env.updateAuthReq(owner, spaceID, "op-dg-1", owner.id, string(domain.RoleCollaborator), domain.NodeScope{All: true}))
	requireCode(t, err, domain.CodeLastOwnerRequired)
	_, err = env.svc.UpdateDeviceAuthorization(context.Background(),
		env.updateAuthReq(owner, spaceID, "op-dg-2", owner.id, string(domain.RoleViewer), domain.NodeScope{All: true}))
	requireCode(t, err, domain.CodeLastOwnerRequired)
	_, err = env.svc.RevokeDevice(context.Background(), env.revokeDeviceReq(owner, spaceID, "op-self-rv", owner.id))
	requireCode(t, err, domain.CodeLastOwnerRequired)
	if av, ds := env.spaceVersions(); av != av0 || ds != ds0 {
		t.Fatalf("last-owner denials changed versions: %d/%d", av, ds)
	}
	var status, role string
	if err := env.svc.DB().ReadDB().QueryRow(`SELECT status, role FROM devices WHERE device_id = ?`, owner.id).Scan(&status, &role); err != nil {
		t.Fatalf("owner row: %v", err)
	}
	if status != domain.StatusActive || role != string(domain.RoleOwner) {
		t.Fatalf("owner changed: %s/%s", status, role)
	}
	if n := env.countAudit("update_device_authorization", "denied", domain.CodeLastOwnerRequired); n != 2 {
		t.Fatalf("expected 2 last-owner update audits, got %d", n)
	}
	if n := env.countAudit("revoke_device", "denied", domain.CodeLastOwnerRequired); n != 1 {
		t.Fatalf("expected 1 last-owner revoke audit, got %d", n)
	}

	// Non-owner attempts are rejected by actor authorization before last-owner checks.
	collab, _ := env.addMember(owner, spaceID, string(domain.RoleCollaborator), domain.NodeScope{All: true})
	_, err = env.svc.RevokeDevice(context.Background(), env.revokeDeviceReq(collab, spaceID, domain.NewID("op"), owner.id))
	requireCode(t, err, domain.CodeRoleDenied)
	revokedDev, _ := env.addMember(owner, spaceID, string(domain.RoleViewer), domain.NodeScope{All: true})
	if _, err := env.svc.RevokeDevice(context.Background(), env.revokeDeviceReq(owner, spaceID, domain.NewID("op"), revokedDev.id)); err != nil {
		t.Fatalf("revoke member: %v", err)
	}
	_, err = env.svc.RevokeDevice(context.Background(), env.revokeDeviceReq(revokedDev, spaceID, domain.NewID("op"), owner.id))
	requireCode(t, err, domain.CodeMembershipRevoked)
	if n := countActiveOwnersDB(t, env.svc.DB().ReadDB()); n != 1 {
		t.Fatalf("owner count changed: %d", n)
	}

	// With two owners, downgrading one is allowed; the remaining sole owner stays protected.
	promoted, err := env.svc.UpdateDeviceAuthorization(context.Background(),
		env.updateAuthReq(owner, spaceID, domain.NewID("op"), collab.id, string(domain.RoleOwner), domain.NodeScope{All: true}))
	if err != nil {
		t.Fatalf("promote collab: %v", err)
	}
	if n := countActiveOwnersDB(t, env.svc.DB().ReadDB()); n != 2 {
		t.Fatalf("expected 2 owners, got %d", n)
	}
	if _, err := env.svc.UpdateDeviceAuthorization(context.Background(),
		env.updateAuthReq(owner, spaceID, domain.NewID("op"), collab.id, string(domain.RoleCollaborator), domain.NodeScope{All: true})); err != nil {
		t.Fatalf("downgrade one of two owners: %v", err)
	}
	if promoted.AuthVersion == 0 {
		t.Fatalf("missing version")
	}
	_, err = env.svc.UpdateDeviceAuthorization(context.Background(),
		env.updateAuthReq(owner, spaceID, domain.NewID("op"), owner.id, string(domain.RoleCollaborator), domain.NodeScope{All: true}))
	requireCode(t, err, domain.CodeLastOwnerRequired)
}

func TestRevokeDeviceAndCascade(t *testing.T) {
	env := newEnv(t, nil)
	owner1, initRes := env.initOwner()
	spaceID := initRes.SpaceID
	owner2, _ := env.addMember(owner1, spaceID, string(domain.RoleOwner), domain.NodeScope{All: true})

	invA := env.issueInvite(owner2, spaceID, string(domain.RoleViewer), domain.NodeScope{All: true})
	invB := env.issueInvite(owner2, spaceID, string(domain.RoleCollaborator), domain.NodeScope{All: true})
	devX := newTestDevice(t, "dev")
	claimB := env.claim(devX, invB.Token, "nonce-"+devX.id)
	invC := env.issueInvite(owner2, spaceID, string(domain.RoleViewer), domain.NodeScope{All: true})
	devY := newTestDevice(t, "dev")
	claimC := env.claim(devY, invC.Token, "nonce-"+devY.id)
	if _, err := env.svc.ApproveInviteClaim(context.Background(), env.approveReq(owner2, spaceID, domain.NewID("op"), claimC.ClaimID)); err != nil {
		t.Fatalf("approve C: %v", err)
	}

	baseAv, baseDs := env.spaceVersions()
	baseSnapshots := env.countRows("directory_snapshots")
	req := env.revokeDeviceReq(owner1, spaceID, "op-revoke-owner2", owner2.id)
	res, err := env.svc.RevokeDevice(context.Background(), req)
	if err != nil {
		t.Fatalf("RevokeDevice: %v", err)
	}
	if res.TargetDeviceID != owner2.id || res.Status != domain.StatusRevoked || res.AuthVersion != baseAv+1 || res.DirectorySeq != baseDs+1 {
		t.Fatalf("unexpected revoke result: %+v", res)
	}
	var status string
	var revokedAt int64
	if err := env.svc.DB().ReadDB().QueryRow(`SELECT status, revoked_at_version FROM devices WHERE device_id = ?`, owner2.id).Scan(&status, &revokedAt); err != nil {
		t.Fatalf("owner2 row: %v", err)
	}
	if status != domain.StatusRevoked || uint64(revokedAt) != res.AuthVersion {
		t.Fatalf("unexpected owner2 row %s/%d", status, revokedAt)
	}
	for _, id := range []string{invA.InviteID, invB.InviteID} {
		if err := env.svc.DB().ReadDB().QueryRow(`SELECT status FROM invites WHERE invite_id = ?`, id).Scan(&status); err != nil {
			t.Fatalf("invite status: %v", err)
		}
		if status != domain.InviteRevoked {
			t.Fatalf("cascaded invite %s status %s", id, status)
		}
	}
	if err := env.svc.DB().ReadDB().QueryRow(`SELECT status FROM invites WHERE invite_id = ?`, invC.InviteID).Scan(&status); err != nil {
		t.Fatalf("inviteC status: %v", err)
	}
	if status != domain.InviteAccepted {
		t.Fatalf("accepted invite history changed: %s", status)
	}
	var claimStatus string
	if err := env.svc.DB().ReadDB().QueryRow(`SELECT status FROM invite_claims WHERE claim_id = ?`, claimB.ClaimID).Scan(&claimStatus); err != nil {
		t.Fatalf("claimB status: %v", err)
	}
	if claimStatus != domain.ClaimRejected {
		t.Fatalf("pending claim not rejected: %s", claimStatus)
	}
	if err := env.svc.DB().ReadDB().QueryRow(`SELECT status FROM devices WHERE device_id = ?`, devY.id).Scan(&status); err != nil {
		t.Fatalf("devY row: %v", err)
	}
	if status != domain.StatusActive {
		t.Fatalf("accepted member devY changed: %s", status)
	}
	_, err = env.svc.ApproveInviteClaim(context.Background(), env.approveReq(owner1, spaceID, domain.NewID("op"), claimB.ClaimID))
	requireCode(t, err, domain.CodeInviteUnavailable)
	if av, ds := env.spaceVersions(); av != res.AuthVersion || ds != res.DirectorySeq {
		t.Fatalf("cascade changed versions again: %d/%d", av, ds)
	}
	if env.countRows("directory_snapshots") != baseSnapshots+1 {
		t.Fatalf("expected one new snapshot for revoke")
	}
	if n := env.countAudit("revoke_device", "ok", ""); n != 1 {
		t.Fatalf("expected 1 revoke_device audit, got %d", n)
	}
	if n := env.countAudit("revoke_invite", "ok", "issuer_revoked"); n != 2 {
		t.Fatalf("expected 2 cascade invite audits, got %d", n)
	}

	// Duplicate revoke is idempotent and writes no extra state/audit/snapshot.
	snapBefore := env.countRows("directory_snapshots")
	dup, err := env.svc.RevokeDevice(context.Background(), req)
	if err != nil || dup.AuthVersion != res.AuthVersion || dup.DirectorySeq != res.DirectorySeq {
		t.Fatalf("duplicate revoke: %+v, %v", dup, err)
	}
	dup2, err := env.svc.RevokeDevice(context.Background(), env.revokeDeviceReq(owner1, spaceID, domain.NewID("op"), owner2.id))
	if err != nil || dup2.Status != domain.StatusRevoked || dup2.AuthVersion != res.AuthVersion || dup2.DirectorySeq != res.DirectorySeq {
		t.Fatalf("new-op duplicate revoke: %+v, %v", dup2, err)
	}
	if env.countRows("directory_snapshots") != snapBefore {
		t.Fatalf("duplicate revoke issued snapshot")
	}
	if n := env.countAudit("revoke_device", "ok", ""); n != 1 {
		t.Fatalf("duplicate revoke wrote audit: %d", n)
	}

	// Latest snapshot contains revoked owner2 and still-active devY.
	node := newTestDevice(t, "node")
	env.registerNode(owner1, spaceID, node, "node-1")
	read := env.readReq(spaceID, node, domain.RequestKindDirectorySnapshot, 5*time.Minute)
	snap, err := env.svc.GetDirectorySnapshot(context.Background(), read)
	if err != nil {
		t.Fatalf("GetDirectorySnapshot: %v", err)
	}
	decoded := verifySnapshot(t, env.svc.AuthorityPublicKey(), snap)
	d2 := findDevice(decoded, owner2.id)
	if d2 == nil || d2.Status != domain.StatusRevoked || d2.RevokedAtVersion != res.AuthVersion {
		t.Fatalf("snapshot owner2 entry mismatch: %+v", d2)
	}
	if dy := findDevice(decoded, devY.id); dy == nil || dy.Status != domain.StatusActive {
		t.Fatalf("snapshot devY entry mismatch: %+v", dy)
	}

	// Non-owner and revoked actors are rejected.
	_, err = env.svc.RevokeDevice(context.Background(), env.revokeDeviceReq(devY, spaceID, domain.NewID("op"), owner1.id))
	requireCode(t, err, domain.CodeRoleDenied)
	_, err = env.svc.RevokeDevice(context.Background(), env.revokeDeviceReq(owner2, spaceID, domain.NewID("op"), owner1.id))
	requireCode(t, err, domain.CodeMembershipRevoked)
	_, err = env.svc.RevokeDevice(context.Background(), env.revokeDeviceReq(owner1, spaceID, domain.NewID("op"), "dev_missing"))
	requireCode(t, err, domain.CodeNotFound)
}

func TestRevokedIdentityCannotRejoin(t *testing.T) {
	env := newEnv(t, nil)
	owner, initRes := env.initOwner()
	spaceID := initRes.SpaceID
	devX, _ := env.addMember(owner, spaceID, string(domain.RoleCollaborator), domain.NodeScope{All: true})
	if _, err := env.svc.RevokeDevice(context.Background(), env.revokeDeviceReq(owner, spaceID, domain.NewID("op"), devX.id)); err != nil {
		t.Fatalf("revoke devX: %v", err)
	}

	tryClaim := func(inv *IssueInviteResult, d *testDevice) error {
		_, err := env.svc.ClaimInvite(context.Background(), env.claimReq(d, inv.Token, "nonce-"+d.id))
		return err
	}
	inv1 := env.issueInvite(owner, spaceID, string(domain.RoleViewer), domain.NodeScope{All: true})
	requireCode(t, tryClaim(inv1, devX), domain.CodeMembershipRevoked)

	sameIDNewKeys := newTestDevice(t, "dev")
	sameIDNewKeys.id = devX.id
	inv2 := env.issueInvite(owner, spaceID, string(domain.RoleViewer), domain.NodeScope{All: true})
	requireCode(t, tryClaim(inv2, sameIDNewKeys), domain.CodeMembershipRevoked)

	sameEdKey := newTestDevice(t, "dev")
	sameEdKey.edPub, sameEdKey.edPriv = devX.edPub, devX.edPriv
	inv3 := env.issueInvite(owner, spaceID, string(domain.RoleViewer), domain.NodeScope{All: true})
	requireCode(t, tryClaim(inv3, sameEdKey), domain.CodeMembershipRevoked)

	sameXKey := newTestDevice(t, "dev")
	sameXKey.xPub, sameXKey.xPriv = devX.xPub, devX.xPriv
	inv4 := env.issueInvite(owner, spaceID, string(domain.RoleViewer), domain.NodeScope{All: true})
	requireCode(t, tryClaim(inv4, sameXKey), domain.CodeMembershipRevoked)

	fresh := newTestDevice(t, "dev")
	inv5 := env.issueInvite(owner, spaceID, string(domain.RoleViewer), domain.NodeScope{All: true})
	claim := env.claim(fresh, inv5.Token, "nonce-"+fresh.id)
	if _, err := env.svc.ApproveInviteClaim(context.Background(), env.approveReq(owner, spaceID, domain.NewID("op"), claim.ClaimID)); err != nil {
		t.Fatalf("fresh identity join: %v", err)
	}
	var status string
	if err := env.svc.DB().ReadDB().QueryRow(`SELECT status FROM devices WHERE device_id = ?`, devX.id).Scan(&status); err != nil {
		t.Fatalf("devX row: %v", err)
	}
	if status != domain.StatusRevoked {
		t.Fatalf("revoked identity changed: %s", status)
	}
}

func TestConcurrentOwnerRevocationAndDowngrade(t *testing.T) {
	t.Run("mutual revoke", func(t *testing.T) {
		env := newEnv(t, nil)
		ownerA, initRes := env.initOwner()
		spaceID := initRes.SpaceID
		ownerB, _ := env.addMember(ownerA, spaceID, string(domain.RoleOwner), domain.NodeScope{All: true})
		baseAv, baseDs := env.spaceVersions()
		reqAB := env.revokeDeviceReq(ownerA, spaceID, "op-a-revokes-b", ownerB.id)
		reqBA := env.revokeDeviceReq(ownerB, spaceID, "op-b-revokes-a", ownerA.id)
		var wg sync.WaitGroup
		var errAB, errBA error
		var resAB, resBA *RevokeDeviceResult
		start := make(chan struct{})
		wg.Add(2)
		go func() {
			defer wg.Done()
			<-start
			resAB, errAB = env.svc.RevokeDevice(context.Background(), reqAB)
		}()
		go func() {
			defer wg.Done()
			<-start
			resBA, errBA = env.svc.RevokeDevice(context.Background(), reqBA)
		}()
		close(start)
		wg.Wait()
		if (errAB == nil) == (errBA == nil) {
			t.Fatalf("expected exactly one success: errAB=%v errBA=%v", errAB, errBA)
		}
		if errAB != nil {
			requireCode(t, errAB, domain.CodeMembershipRevoked)
			if resBA == nil || resBA.AuthVersion != baseAv+1 || resBA.DirectorySeq != baseDs+1 {
				t.Fatalf("unexpected resBA: %+v", resBA)
			}
		} else {
			requireCode(t, errBA, domain.CodeMembershipRevoked)
			if resAB == nil || resAB.AuthVersion != baseAv+1 || resAB.DirectorySeq != baseDs+1 {
				t.Fatalf("unexpected resAB: %+v", resAB)
			}
		}
		if n := countActiveOwnersDB(t, env.svc.DB().ReadDB()); n != 1 {
			t.Fatalf("expected 1 active owner, got %d", n)
		}
		if av, ds := env.spaceVersions(); av != baseAv+1 || ds != baseDs+1 {
			t.Fatalf("versions changed more than once: %d/%d", av, ds)
		}
	})

	t.Run("self revoke 20 concurrent", func(t *testing.T) {
		env := newEnv(t, nil)
		ownerA, initRes := env.initOwner()
		spaceID := initRes.SpaceID
		ownerB, _ := env.addMember(ownerA, spaceID, string(domain.RoleOwner), domain.NodeScope{All: true})
		_ = ownerB
		baseAv, baseDs := env.spaceVersions()
		req := env.revokeDeviceReq(ownerA, spaceID, "op-self-revoke", ownerA.id)
		const n = 20
		errs := make([]error, n)
		var wg sync.WaitGroup
		start := make(chan struct{})
		for i := 0; i < n; i++ {
			wg.Add(1)
			go func(i int) {
				defer wg.Done()
				<-start
				_, errs[i] = env.svc.RevokeDevice(context.Background(), req)
			}(i)
		}
		close(start)
		wg.Wait()
		success := 0
		for i := 0; i < n; i++ {
			if errs[i] == nil {
				success++
			} else {
				requireCode(t, errs[i], domain.CodeMembershipRevoked)
			}
		}
		if success != 1 {
			t.Fatalf("expected 1 success, got %d", success)
		}
		if n := countActiveOwnersDB(t, env.svc.DB().ReadDB()); n != 1 {
			t.Fatalf("expected 1 active owner, got %d", n)
		}
		if av, ds := env.spaceVersions(); av != baseAv+1 || ds != baseDs+1 {
			t.Fatalf("versions changed more than once: %d/%d", av, ds)
		}
		if cnt := env.countAudit("revoke_device", "ok", ""); cnt != 1 {
			t.Fatalf("expected 1 revoke success audit, got %d", cnt)
		}
		if cnt := env.countAudit("revoke_device", "denied", domain.CodeMembershipRevoked); cnt != n-1 {
			t.Fatalf("expected %d revoked denials, got %d", n-1, cnt)
		}
	})

	t.Run("self downgrade 20 concurrent", func(t *testing.T) {
		env := newEnv(t, nil)
		ownerA, initRes := env.initOwner()
		spaceID := initRes.SpaceID
		ownerB, _ := env.addMember(ownerA, spaceID, string(domain.RoleOwner), domain.NodeScope{All: true})
		_ = ownerB
		baseAv, baseDs := env.spaceVersions()
		req := env.updateAuthReq(ownerA, spaceID, "op-self-downgrade", ownerA.id, string(domain.RoleCollaborator), domain.NodeScope{All: true})
		const n = 20
		errs := make([]error, n)
		var wg sync.WaitGroup
		start := make(chan struct{})
		for i := 0; i < n; i++ {
			wg.Add(1)
			go func(i int) {
				defer wg.Done()
				<-start
				_, errs[i] = env.svc.UpdateDeviceAuthorization(context.Background(), req)
			}(i)
		}
		close(start)
		wg.Wait()
		success := 0
		for i := 0; i < n; i++ {
			if errs[i] == nil {
				success++
			} else {
				requireCode(t, errs[i], domain.CodeRoleDenied)
			}
		}
		if success != 1 {
			t.Fatalf("expected 1 success, got %d", success)
		}
		if n := countActiveOwnersDB(t, env.svc.DB().ReadDB()); n != 1 {
			t.Fatalf("expected 1 active owner, got %d", n)
		}
		if av, ds := env.spaceVersions(); av != baseAv+1 || ds != baseDs+1 {
			t.Fatalf("versions changed more than once: %d/%d", av, ds)
		}
		if cnt := env.countAudit("update_device_authorization", "ok", ""); cnt != 1 {
			t.Fatalf("expected 1 downgrade success audit, got %d", cnt)
		}
		if cnt := env.countAudit("update_device_authorization", "denied", domain.CodeRoleDenied); cnt != n-1 {
			t.Fatalf("expected %d role denials, got %d", n-1, cnt)
		}
	})

	t.Run("mutual downgrade", func(t *testing.T) {
		env := newEnv(t, nil)
		ownerA, initRes := env.initOwner()
		spaceID := initRes.SpaceID
		ownerB, _ := env.addMember(ownerA, spaceID, string(domain.RoleOwner), domain.NodeScope{All: true})
		baseAv, baseDs := env.spaceVersions()
		reqAB := env.updateAuthReq(ownerA, spaceID, "op-a-dg-b", ownerB.id, string(domain.RoleCollaborator), domain.NodeScope{All: true})
		reqBA := env.updateAuthReq(ownerB, spaceID, "op-b-dg-a", ownerA.id, string(domain.RoleCollaborator), domain.NodeScope{All: true})
		var wg sync.WaitGroup
		var errAB, errBA error
		start := make(chan struct{})
		wg.Add(2)
		go func() {
			defer wg.Done()
			<-start
			_, errAB = env.svc.UpdateDeviceAuthorization(context.Background(), reqAB)
		}()
		go func() {
			defer wg.Done()
			<-start
			_, errBA = env.svc.UpdateDeviceAuthorization(context.Background(), reqBA)
		}()
		close(start)
		wg.Wait()
		if (errAB == nil) == (errBA == nil) {
			t.Fatalf("expected exactly one success: errAB=%v errBA=%v", errAB, errBA)
		}
		if errAB != nil {
			requireCode(t, errAB, domain.CodeRoleDenied)
		} else {
			requireCode(t, errBA, domain.CodeRoleDenied)
		}
		if n := countActiveOwnersDB(t, env.svc.DB().ReadDB()); n != 1 {
			t.Fatalf("expected 1 active owner, got %d", n)
		}
		if av, ds := env.spaceVersions(); av != baseAv+1 || ds != baseDs+1 {
			t.Fatalf("versions changed more than once: %d/%d", av, ds)
		}
	})
}

func TestRolesDenyManagementOpsAndScopeSnapshot(t *testing.T) {
	env := newEnv(t, nil)
	owner, initRes := env.initOwner()
	spaceID := initRes.SpaceID
	node1 := newTestDevice(t, "node")
	node2 := newTestDevice(t, "node")
	env.registerNode(owner, spaceID, node1, "node-1")
	env.registerNode(owner, spaceID, node2, "node-2")
	scope := domain.NodeScope{NodeIDs: []string{node1.id}}
	collab, _ := env.addMember(owner, spaceID, string(domain.RoleCollaborator), scope)
	viewer, _ := env.addMember(owner, spaceID, string(domain.RoleViewer), scope)

	// Snapshot reflects roles and node scopes.
	read := env.readReq(spaceID, node1, domain.RequestKindDirectorySnapshot, 5*60*1e9)
	snap, err := env.svc.GetDirectorySnapshot(context.Background(), read)
	if err != nil {
		t.Fatalf("GetDirectorySnapshot: %v", err)
	}
	decoded := verifySnapshot(t, env.svc.AuthorityPublicKey(), snap)
	cd := findDevice(decoded, collab.id)
	vd := findDevice(decoded, viewer.id)
	if cd == nil || cd.Role != string(domain.RoleCollaborator) || !domain.ScopeAllows(cd.NodeScope, node1.id) || domain.ScopeAllows(cd.NodeScope, node2.id) {
		t.Fatalf("collaborator scope mismatch: %+v", cd)
	}
	if vd == nil || vd.Role != string(domain.RoleViewer) || !domain.ScopeAllows(vd.NodeScope, node1.id) || domain.ScopeAllows(vd.NodeScope, node2.id) {
		t.Fatalf("viewer scope mismatch: %+v", vd)
	}

	inv := env.issueInvite(owner, spaceID, string(domain.RoleViewer), domain.NodeScope{All: true})
	beforeNodes := env.countRows("nodes")
	beforeDevices := env.countRows("devices")
	beforeInvites := env.countRows("invites")
	beforeVersions := func() (uint64, uint64) { return env.spaceVersions() }
	av0, ds0 := beforeVersions()

	for _, actor := range []*testDevice{collab, viewer} {
		_, err := env.svc.IssueInvite(context.Background(), env.issueInviteReq(actor, spaceID, domain.NewID("op"), string(domain.RoleViewer), domain.NodeScope{All: true}))
		requireCode(t, err, domain.CodeRoleDenied)
		_, err = env.svc.UpdateDeviceAuthorization(context.Background(), env.updateAuthReq(actor, spaceID, domain.NewID("op"), viewer.id, string(domain.RoleCollaborator), domain.NodeScope{All: true}))
		requireCode(t, err, domain.CodeRoleDenied)
		_, err = env.svc.RevokeDevice(context.Background(), env.revokeDeviceReq(actor, spaceID, domain.NewID("op"), owner.id))
		requireCode(t, err, domain.CodeRoleDenied)
		_, err = env.svc.RevokeInvite(context.Background(), env.revokeInviteReq(actor, spaceID, domain.NewID("op"), inv.InviteID))
		requireCode(t, err, domain.CodeRoleDenied)
		_, err = env.svc.RevokeNode(context.Background(), env.revokeNodeReq(actor, spaceID, domain.NewID("op"), node1.id))
		requireCode(t, err, domain.CodeRoleDenied)
		newNode := newTestDevice(t, "node")
		_, err = env.svc.RegisterNode(context.Background(), env.registerNodeReq(actor, spaceID, newNode, "new-node", domain.NewID("op")))
		requireCode(t, err, domain.CodeRoleDenied)
	}
	if env.countRows("nodes") != beforeNodes || env.countRows("devices") != beforeDevices || env.countRows("invites") != beforeInvites {
		t.Fatalf("denied management ops changed state")
	}
	if av, ds := env.spaceVersions(); av != av0 || ds != ds0 {
		t.Fatalf("denied management ops changed versions: %d/%d", av, ds)
	}
	if n := env.countAudit("issue_invite", "denied", domain.CodeRoleDenied); n != 2 {
		t.Fatalf("expected 2 issue role denials, got %d", n)
	}
	if n := env.countAudit("revoke_device", "denied", domain.CodeRoleDenied); n != 2 {
		t.Fatalf("expected 2 revoke role denials, got %d", n)
	}
}
