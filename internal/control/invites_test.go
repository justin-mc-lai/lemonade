package control

import (
	"bytes"
	"context"
	"sync"
	"testing"
	"time"

	"github.com/lemonade-app/lemonade/internal/domain"
)

func TestIssueInviteAndRetry(t *testing.T) {
	env := newEnv(t, nil)
	owner, initRes := env.initOwner()
	spaceID := initRes.SpaceID
	now := env.now()
	req := env.issueInviteReq(owner, spaceID, "op-issue-1", string(domain.RoleCollaborator), domain.NodeScope{All: true})
	res, err := env.svc.IssueInvite(context.Background(), req)
	if err != nil {
		t.Fatalf("IssueInvite: %v", err)
	}
	if res.InviteID == "" || res.Token == "" || !res.TokenReturned {
		t.Fatalf("unexpected issue result: %+v", res)
	}
	if res.Role != string(domain.RoleCollaborator) || !res.NodeScope.All {
		t.Fatalf("unexpected role/scope: %+v", res)
	}
	if res.ExpiresAt != now+(10*time.Minute).Milliseconds() {
		t.Fatalf("unexpected expiry %d", res.ExpiresAt)
	}
	if res.Status != domain.InviteIssued {
		t.Fatalf("unexpected status %q", res.Status)
	}
	wantDigest, err := domain.InviteTokenDigest(res.Token)
	if err != nil {
		t.Fatalf("InviteTokenDigest: %v", err)
	}
	var digest []byte
	var status, role, issuedBy string
	var expiresAt int64
	if err := env.svc.DB().ReadDB().QueryRow(`SELECT token_digest, status, role, issued_by_device_id, expires_at FROM invites WHERE invite_id = ?`, res.InviteID).
		Scan(&digest, &status, &role, &issuedBy, &expiresAt); err != nil {
		t.Fatalf("load invite: %v", err)
	}
	if !bytes.Equal(digest, wantDigest) {
		t.Fatalf("stored token digest mismatch")
	}
	if status != domain.InviteIssued || role != string(domain.RoleCollaborator) || issuedBy != owner.id || expiresAt != res.ExpiresAt {
		t.Fatalf("unexpected stored invite: %s %s %s %d", status, role, issuedBy, expiresAt)
	}
	av, ds := env.spaceVersions()
	if av != 1 || ds != 1 {
		t.Fatalf("issuing invite changed versions: %d/%d", av, ds)
	}
	if n := env.countAudit("issue_invite", "ok", ""); n != 1 {
		t.Fatalf("expected 1 issue audit, got %d", n)
	}
	if n := env.countRows("directory_snapshots"); n != 1 {
		t.Fatalf("issuing invite issued snapshot: %d", n)
	}

	// Same idempotency key retry returns metadata without the token again.
	retry, err := env.svc.IssueInvite(context.Background(), req)
	if err != nil {
		t.Fatalf("retry IssueInvite: %v", err)
	}
	if retry.InviteID != res.InviteID || retry.Token != "" || retry.TokenReturned || retry.Role != res.Role ||
		retry.ExpiresAt != res.ExpiresAt || retry.Status != res.Status {
		t.Fatalf("unexpected retry result: %+v", retry)
	}
	if env.countRows("invites") != 1 {
		t.Fatalf("retry created second invite")
	}
	if n := env.countAudit("issue_invite", "ok", ""); n != 1 {
		t.Fatalf("retry wrote extra audit: %d", n)
	}

	// The original token remains valid exactly once after the retry.
	dev := newTestDevice(t, "dev")
	claim := env.claim(dev, res.Token, "nonce-"+dev.id)
	if claim.ClaimID == "" || claim.InviteID != res.InviteID || claim.Status != domain.ClaimPending || claim.ExpiresAt != res.ExpiresAt {
		t.Fatalf("unexpected claim result: %+v", claim)
	}
	if env.countRows("invite_claims") != 1 || env.countRows("devices") != 1 {
		t.Fatalf("claim created unexpected rows")
	}
	_, err = env.svc.ClaimInvite(context.Background(), env.claimReq(dev, res.Token, "nonce-"+dev.id))
	if err != nil {
		t.Fatalf("same-device claim retry: %v", err)
	}
	if env.countRows("invite_claims") != 1 {
		t.Fatalf("claim retry created second claim")
	}

	// Same OpID with different payload conflicts.
	conflict := env.issueInviteReq(owner, spaceID, "op-issue-1", string(domain.RoleViewer), domain.NodeScope{All: true})
	_, err = env.svc.IssueInvite(context.Background(), conflict)
	requireCode(t, err, domain.CodeIdempotencyConflict)
	if env.countRows("invites") != 1 {
		t.Fatalf("conflict created invite")
	}
	if n := env.countAudit("issue_invite", "failed", domain.CodeIdempotencyConflict); n != 1 {
		t.Fatalf("expected idempotency conflict audit, got %d", n)
	}

	// Invalid role is rejected.
	badRole := env.issueInviteReq(owner, spaceID, domain.NewID("op"), "admin", domain.NodeScope{All: true})
	_, err = env.svc.IssueInvite(context.Background(), badRole)
	requireCode(t, err, domain.CodeInvalidRole)
	if n := env.countAudit("issue_invite", "failed", domain.CodeInvalidRole); n != 1 {
		t.Fatalf("expected invalid role audit, got %d", n)
	}

	// Owner invites always carry all-node scope.
	ownerInv := env.issueInvite(owner, spaceID, string(domain.RoleOwner), domain.NodeScope{NodeIDs: []string{"node_x"}})
	if !ownerInv.NodeScope.All || len(ownerInv.NodeScope.NodeIDs) != 0 {
		t.Fatalf("owner scope not normalized to all: %+v", ownerInv.NodeScope)
	}
}

func TestIssueInviteNonOwner(t *testing.T) {
	env := newEnv(t, nil)
	owner, initRes := env.initOwner()
	spaceID := initRes.SpaceID
	collab, _ := env.addMember(owner, spaceID, string(domain.RoleCollaborator), domain.NodeScope{All: true})
	viewer, _ := env.addMember(owner, spaceID, string(domain.RoleViewer), domain.NodeScope{All: true})
	revokedDev, _ := env.addMember(owner, spaceID, string(domain.RoleCollaborator), domain.NodeScope{All: true})
	if _, err := env.svc.RevokeDevice(context.Background(), env.revokeDeviceReq(owner, spaceID, domain.NewID("op"), revokedDev.id)); err != nil {
		t.Fatalf("RevokeDevice: %v", err)
	}
	pending := newTestDevice(t, "dev")
	inv := env.issueInvite(owner, spaceID, string(domain.RoleViewer), domain.NodeScope{All: true})
	_ = env.claim(pending, inv.Token, "nonce-"+pending.id)

	before := env.countRows("invites")
	cases := []struct {
		actor *testDevice
		code  string
	}{
		{collab, domain.CodeRoleDenied},
		{viewer, domain.CodeRoleDenied},
		{revokedDev, domain.CodeMembershipRevoked},
		{pending, domain.CodeMembershipNotActive},
	}
	for _, c := range cases {
		req := env.issueInviteReq(c.actor, spaceID, domain.NewID("op"), string(domain.RoleViewer), domain.NodeScope{All: true})
		_, err := env.svc.IssueInvite(context.Background(), req)
		requireCode(t, err, c.code)
	}
	if after := env.countRows("invites"); after != before {
		t.Fatalf("denied issue created invites: %d -> %d", before, after)
	}
	if n := env.countAudit("issue_invite", "denied", domain.CodeRoleDenied); n < 2 {
		t.Fatalf("expected role denial audits, got %d", n)
	}
	if n := env.countAudit("issue_invite", "denied", domain.CodeMembershipRevoked); n != 1 {
		t.Fatalf("expected revoked denial audit, got %d", n)
	}
}

func TestClaimInviteLifecycle(t *testing.T) {
	env := newEnv(t, nil)
	owner, initRes := env.initOwner()
	spaceID := initRes.SpaceID
	inv := env.issueInvite(owner, spaceID, string(domain.RoleCollaborator), domain.NodeScope{All: true})

	devA := newTestDevice(t, "dev")
	reqA := env.claimReq(devA, inv.Token, "nonce-"+devA.id)
	resA, err := env.svc.ClaimInvite(context.Background(), reqA)
	if err != nil {
		t.Fatalf("ClaimInvite: %v", err)
	}
	if resA.ClaimID == "" || resA.InviteID != inv.InviteID || resA.Status != domain.ClaimPending || resA.ExpiresAt != inv.ExpiresAt {
		t.Fatalf("unexpected claim: %+v", resA)
	}
	var invStatus, claimStatus string
	if err := env.svc.DB().ReadDB().QueryRow(`SELECT status FROM invites WHERE invite_id = ?`, inv.InviteID).Scan(&invStatus); err != nil {
		t.Fatalf("invite status: %v", err)
	}
	if err := env.svc.DB().ReadDB().QueryRow(`SELECT status FROM invite_claims WHERE claim_id = ?`, resA.ClaimID).Scan(&claimStatus); err != nil {
		t.Fatalf("claim status: %v", err)
	}
	if invStatus != domain.InviteClaimed || claimStatus != domain.ClaimPending {
		t.Fatalf("unexpected states invite=%s claim=%s", invStatus, claimStatus)
	}
	if env.countRows("invite_claims") != 1 || env.countRows("devices") != 1 {
		t.Fatalf("claim created unexpected rows")
	}

	// Same device, same proof: reuses the claim.
	retry, err := env.svc.ClaimInvite(context.Background(), reqA)
	if err != nil {
		t.Fatalf("same-device retry: %v", err)
	}
	if retry.ClaimID != resA.ClaimID || retry.Status != domain.ClaimPending {
		t.Fatalf("retry claim mismatch: %+v", retry)
	}
	if env.countRows("invite_claims") != 1 {
		t.Fatalf("retry created second claim")
	}
	if n := env.countAudit("claim_invite", "ok", ""); n != 2 {
		t.Fatalf("expected claim + retry audits, got %d", n)
	}

	// Same device, different nonce: rejected.
	_, err = env.svc.ClaimInvite(context.Background(), env.claimReq(devA, inv.Token, "other-nonce"))
	requireCode(t, err, domain.CodeInviteConsumed)

	// Different device: rejected.
	devB := newTestDevice(t, "dev")
	_, err = env.svc.ClaimInvite(context.Background(), env.claimReq(devB, inv.Token, "nonce-"+devB.id))
	requireCode(t, err, domain.CodeInviteConsumed)

	// Invalid proof and invalid tokens.
	devC := newTestDevice(t, "dev")
	badSig := env.claimReq(devC, inv.Token, "nonce-"+devC.id)
	badSig.Signature = append([]byte(nil), badSig.Signature...)
	badSig.Signature[0] ^= 0x01
	_, err = env.svc.ClaimInvite(context.Background(), badSig)
	requireCode(t, err, domain.CodeInvalidSignature)

	badToken := env.claimReq(devC, inv.Token, "nonce-"+devC.id)
	badToken.Token = "not-a-token"
	_, err = env.svc.ClaimInvite(context.Background(), badToken)
	requireCode(t, err, domain.CodeInviteUnavailable)

	unknownToken, _, _, err := domain.GenerateInviteToken()
	if err != nil {
		t.Fatalf("GenerateInviteToken: %v", err)
	}
	_, err = env.svc.ClaimInvite(context.Background(), env.claimReq(devC, unknownToken, "nonce-"+devC.id))
	requireCode(t, err, domain.CodeInviteUnavailable)

	now := env.now()
	expiredReq := env.claimReqWithTimes(devC, inv.Token, "nonce-"+devC.id,
		now-(10*time.Minute).Milliseconds(), now-(5*time.Minute).Milliseconds())
	_, err = env.svc.ClaimInvite(context.Background(), expiredReq)
	requireCode(t, err, domain.CodeRequestExpired)
	if env.countRows("invite_claims") != 1 {
		t.Fatalf("invalid claims created rows")
	}
}

func TestClaimInviteConcurrentDifferentDevices(t *testing.T) {
	env := newEnv(t, nil)
	owner, initRes := env.initOwner()
	inv := env.issueInvite(owner, initRes.SpaceID, string(domain.RoleCollaborator), domain.NodeScope{All: true})
	const n = 8
	reqs := make([]ClaimInviteRequest, n)
	for i := 0; i < n; i++ {
		d := newTestDevice(t, "dev")
		reqs[i] = env.claimReq(d, inv.Token, "nonce-"+d.id)
	}
	results := make([]*ClaimInviteResult, n)
	errs := make([]error, n)
	var wg sync.WaitGroup
	start := make(chan struct{})
	for i := 0; i < n; i++ {
		wg.Add(1)
		go func(i int) {
			defer wg.Done()
			<-start
			results[i], errs[i] = env.svc.ClaimInvite(context.Background(), reqs[i])
		}(i)
	}
	close(start)
	wg.Wait()
	success := 0
	for i := 0; i < n; i++ {
		if errs[i] == nil {
			success++
			if results[i] == nil || results[i].Status != domain.ClaimPending {
				t.Fatalf("bad success result: %+v", results[i])
			}
		} else {
			requireCode(t, errs[i], domain.CodeInviteConsumed)
		}
	}
	if success != 1 {
		t.Fatalf("expected exactly 1 successful claim, got %d", success)
	}
	if env.countRows("invite_claims") != 1 {
		t.Fatalf("expected 1 claim row, got %d", env.countRows("invite_claims"))
	}
}

func TestClaimInviteExpiredAndRevoked(t *testing.T) {
	env := newEnv(t, func(c *Config) { c.InviteTTL = time.Minute })
	owner, initRes := env.initOwner()
	spaceID := initRes.SpaceID

	inv1 := env.issueInvite(owner, spaceID, string(domain.RoleViewer), domain.NodeScope{All: true})
	env.clock.Advance(2 * time.Minute)
	dev1 := newTestDevice(t, "dev")
	_, err := env.svc.ClaimInvite(context.Background(), env.claimReq(dev1, inv1.Token, "nonce-"+dev1.id))
	requireCode(t, err, domain.CodeInviteExpired)
	var status string
	if err := env.svc.DB().ReadDB().QueryRow(`SELECT status FROM invites WHERE invite_id = ?`, inv1.InviteID).Scan(&status); err != nil {
		t.Fatalf("invite status: %v", err)
	}
	if status != domain.InviteExpired {
		t.Fatalf("expected expired invite status, got %s", status)
	}
	if env.countRows("devices") != 1 || env.countRows("invite_claims") != 0 {
		t.Fatalf("expired claim created state")
	}

	inv2 := env.issueInvite(owner, spaceID, string(domain.RoleViewer), domain.NodeScope{All: true})
	dev2 := newTestDevice(t, "dev")
	claim2 := env.claim(dev2, inv2.Token, "nonce-"+dev2.id)
	env.clock.Advance(2 * time.Minute)
	_, err = env.svc.ApproveInviteClaim(context.Background(), env.approveReq(owner, spaceID, domain.NewID("op"), claim2.ClaimID))
	requireCode(t, err, domain.CodeInviteExpired)
	var claimStatus string
	if err := env.svc.DB().ReadDB().QueryRow(`SELECT status FROM invites WHERE invite_id = ?`, inv2.InviteID).Scan(&status); err != nil {
		t.Fatalf("invite2 status: %v", err)
	}
	if err := env.svc.DB().ReadDB().QueryRow(`SELECT status FROM invite_claims WHERE claim_id = ?`, claim2.ClaimID).Scan(&claimStatus); err != nil {
		t.Fatalf("claim2 status: %v", err)
	}
	if status != domain.InviteExpired || claimStatus != domain.ClaimExpired {
		t.Fatalf("expected expired invite/claim, got %s/%s", status, claimStatus)
	}
	if env.countRows("devices") != 1 {
		t.Fatalf("expired approve created device")
	}
	if av, ds := env.spaceVersions(); av != 1 || ds != 1 {
		t.Fatalf("expired approve changed versions: %d/%d", av, ds)
	}
	if n := env.countAudit("approve_invite_claim", "failed", domain.CodeInviteExpired); n != 1 {
		t.Fatalf("expected expired approve audit, got %d", n)
	}

	inv3 := env.issueInvite(owner, spaceID, string(domain.RoleViewer), domain.NodeScope{All: true})
	if _, err := env.svc.RevokeInvite(context.Background(), env.revokeInviteReq(owner, spaceID, domain.NewID("op"), inv3.InviteID)); err != nil {
		t.Fatalf("RevokeInvite inv3: %v", err)
	}
	dev3 := newTestDevice(t, "dev")
	_, err = env.svc.ClaimInvite(context.Background(), env.claimReq(dev3, inv3.Token, "nonce-"+dev3.id))
	requireCode(t, err, domain.CodeInviteUnavailable)

	inv4 := env.issueInvite(owner, spaceID, string(domain.RoleViewer), domain.NodeScope{All: true})
	dev4 := newTestDevice(t, "dev")
	claim4 := env.claim(dev4, inv4.Token, "nonce-"+dev4.id)
	if _, err := env.svc.RevokeInvite(context.Background(), env.revokeInviteReq(owner, spaceID, domain.NewID("op"), inv4.InviteID)); err != nil {
		t.Fatalf("RevokeInvite inv4: %v", err)
	}
	if err := env.svc.DB().ReadDB().QueryRow(`SELECT status FROM invite_claims WHERE claim_id = ?`, claim4.ClaimID).Scan(&claimStatus); err != nil {
		t.Fatalf("claim4 status: %v", err)
	}
	if claimStatus != domain.ClaimRejected {
		t.Fatalf("expected rejected pending claim, got %s", claimStatus)
	}
	_, err = env.svc.ApproveInviteClaim(context.Background(), env.approveReq(owner, spaceID, domain.NewID("op"), claim4.ClaimID))
	requireCode(t, err, domain.CodeInviteUnavailable)
	if env.countRows("devices") != 1 {
		t.Fatalf("revoked invite approve created device")
	}
}

func TestApproveInviteClaimAndConcurrent(t *testing.T) {
	env := newEnv(t, nil)
	owner, initRes := env.initOwner()
	spaceID := initRes.SpaceID

	inv := env.issueInvite(owner, spaceID, string(domain.RoleCollaborator), domain.NodeScope{All: true})
	dev := newTestDevice(t, "dev")
	claim := env.claim(dev, inv.Token, "nonce-"+dev.id)
	approveReq := env.approveReq(owner, spaceID, "op-approve-1", claim.ClaimID)
	app, err := env.svc.ApproveInviteClaim(context.Background(), approveReq)
	if err != nil {
		t.Fatalf("ApproveInviteClaim: %v", err)
	}
	if app.DeviceID != dev.id || app.Role != string(domain.RoleCollaborator) || !app.NodeScope.All || app.AuthVersion != 2 || app.DirectorySeq != 2 {
		t.Fatalf("unexpected approve result: %+v", app)
	}
	var devStatus, role string
	if err := env.svc.DB().ReadDB().QueryRow(`SELECT status, role FROM devices WHERE device_id = ?`, dev.id).Scan(&devStatus, &role); err != nil {
		t.Fatalf("device row: %v", err)
	}
	if devStatus != domain.StatusActive || role != string(domain.RoleCollaborator) {
		t.Fatalf("unexpected device row %s/%s", devStatus, role)
	}
	var invStatus, claimStatus string
	if err := env.svc.DB().ReadDB().QueryRow(`SELECT status FROM invites WHERE invite_id = ?`, inv.InviteID).Scan(&invStatus); err != nil {
		t.Fatalf("invite status: %v", err)
	}
	if err := env.svc.DB().ReadDB().QueryRow(`SELECT status FROM invite_claims WHERE claim_id = ?`, claim.ClaimID).Scan(&claimStatus); err != nil {
		t.Fatalf("claim status: %v", err)
	}
	if invStatus != domain.InviteAccepted || claimStatus != domain.ClaimApproved {
		t.Fatalf("unexpected invite/claim state %s/%s", invStatus, claimStatus)
	}
	if env.countRows("directory_snapshots") != 2 {
		t.Fatalf("expected snapshot for approve")
	}
	if n := env.countAudit("approve_invite_claim", "ok", ""); n != 1 {
		t.Fatalf("expected 1 approve audit, got %d", n)
	}
	if n := env.countAudit("directory_snapshot.issued", "ok", ""); n != 2 {
		t.Fatalf("expected 2 snapshot audits, got %d", n)
	}

	// Retry same request returns stored result without side effects.
	retry, err := env.svc.ApproveInviteClaim(context.Background(), approveReq)
	if err != nil {
		t.Fatalf("retry approve: %v", err)
	}
	if retry.DeviceID != app.DeviceID || retry.AuthVersion != app.AuthVersion || retry.DirectorySeq != app.DirectorySeq {
		t.Fatalf("retry result mismatch: %+v", retry)
	}
	if env.countRows("devices") != 2 || env.countRows("directory_snapshots") != 2 {
		t.Fatalf("retry changed state")
	}
	if n := env.countAudit("approve_invite_claim", "ok", ""); n != 1 {
		t.Fatalf("retry wrote extra approve audit: %d", n)
	}

	// Same OpID with a different claim conflicts.
	invX := env.issueInvite(owner, spaceID, string(domain.RoleViewer), domain.NodeScope{All: true})
	devX := newTestDevice(t, "dev")
	claimX := env.claim(devX, invX.Token, "nonce-"+devX.id)
	conflict := env.approveReq(owner, spaceID, "op-approve-1", claimX.ClaimID)
	_, err = env.svc.ApproveInviteClaim(context.Background(), conflict)
	requireCode(t, err, domain.CodeIdempotencyConflict)
	if n := env.countAudit("approve_invite_claim", "failed", domain.CodeIdempotencyConflict); n != 1 {
		t.Fatalf("expected idempotency conflict audit, got %d", n)
	}

	// Non-owner cannot approve.
	_, err = env.svc.ApproveInviteClaim(context.Background(), env.approveReq(dev, spaceID, domain.NewID("op"), claimX.ClaimID))
	requireCode(t, err, domain.CodeRoleDenied)
	var claimXStatus string
	if err := env.svc.DB().ReadDB().QueryRow(`SELECT status FROM invite_claims WHERE claim_id = ?`, claimX.ClaimID).Scan(&claimXStatus); err != nil {
		t.Fatalf("claimX status: %v", err)
	}
	if claimXStatus != domain.ClaimPending || env.countRows("devices") != 2 {
		t.Fatalf("non-owner approve changed state")
	}
	if n := env.countAudit("approve_invite_claim", "denied", domain.CodeRoleDenied); n != 1 {
		t.Fatalf("expected role denial audit, got %d", n)
	}

	// Unknown claim.
	_, err = env.svc.ApproveInviteClaim(context.Background(), env.approveReq(owner, spaceID, domain.NewID("op"), "claim_missing"))
	requireCode(t, err, domain.CodeNotFound)

	// 20 concurrent identical approvals apply once.
	inv3 := env.issueInvite(owner, spaceID, string(domain.RoleViewer), domain.NodeScope{All: true})
	dev3 := newTestDevice(t, "dev")
	claim3 := env.claim(dev3, inv3.Token, "nonce-"+dev3.id)
	req3 := env.approveReq(owner, spaceID, "op-concurrent", claim3.ClaimID)
	const n = 20
	results := make([]*ApproveInviteClaimResult, n)
	errs := make([]error, n)
	var wg sync.WaitGroup
	start := make(chan struct{})
	for i := 0; i < n; i++ {
		wg.Add(1)
		go func(i int) {
			defer wg.Done()
			<-start
			results[i], errs[i] = env.svc.ApproveInviteClaim(context.Background(), req3)
		}(i)
	}
	close(start)
	wg.Wait()
	for i := 0; i < n; i++ {
		if errs[i] != nil {
			t.Fatalf("concurrent approve %d: %v", i, errs[i])
		}
		if results[i].AuthVersion != 3 || results[i].DirectorySeq != 3 || results[i].DeviceID != dev3.id {
			t.Fatalf("concurrent approve %d result mismatch: %+v", i, results[i])
		}
	}
	if env.countRows("devices") != 3 || env.countRows("directory_snapshots") != 3 {
		t.Fatalf("concurrent approve created duplicates: devices=%d snapshots=%d",
			env.countRows("devices"), env.countRows("directory_snapshots"))
	}
	if n := env.countAudit("approve_invite_claim", "ok", ""); n != 2 {
		t.Fatalf("expected 2 approve audits total, got %d", n)
	}

	// 20 concurrent approvals with different OpIDs: one succeeds, rest are rejected.
	inv4 := env.issueInvite(owner, spaceID, string(domain.RoleViewer), domain.NodeScope{All: true})
	dev4 := newTestDevice(t, "dev")
	claim4 := env.claim(dev4, inv4.Token, "nonce-"+dev4.id)
	reqs := make([]ApproveInviteClaimRequest, n)
	for i := 0; i < n; i++ {
		reqs[i] = env.approveReq(owner, spaceID, domain.NewID("op"), claim4.ClaimID)
	}
	results2 := make([]*ApproveInviteClaimResult, n)
	errs2 := make([]error, n)
	var wg2 sync.WaitGroup
	start2 := make(chan struct{})
	for i := 0; i < n; i++ {
		wg2.Add(1)
		go func(i int) {
			defer wg2.Done()
			<-start2
			results2[i], errs2[i] = env.svc.ApproveInviteClaim(context.Background(), reqs[i])
		}(i)
	}
	close(start2)
	wg2.Wait()
	success := 0
	for i := 0; i < n; i++ {
		if errs2[i] == nil {
			success++
			if results2[i].AuthVersion != 4 || results2[i].DirectorySeq != 4 {
				t.Fatalf("unexpected concurrent result: %+v", results2[i])
			}
		} else {
			requireCode(t, errs2[i], domain.CodeInviteConsumed)
		}
	}
	if success != 1 {
		t.Fatalf("expected 1 successful approval, got %d", success)
	}
	if env.countRows("devices") != 4 || env.countRows("directory_snapshots") != 4 {
		t.Fatalf("different-op approvals duplicated state")
	}
}

func TestRevokeInvite(t *testing.T) {
	env := newEnv(t, nil)
	owner, initRes := env.initOwner()
	spaceID := initRes.SpaceID

	inv1 := env.issueInvite(owner, spaceID, string(domain.RoleViewer), domain.NodeScope{All: true})
	req1 := env.revokeInviteReq(owner, spaceID, "op-rv-1", inv1.InviteID)
	res1, err := env.svc.RevokeInvite(context.Background(), req1)
	if err != nil {
		t.Fatalf("RevokeInvite: %v", err)
	}
	if res1.InviteID != inv1.InviteID || res1.Status != domain.InviteRevoked || res1.AuthVersion != 1 || res1.DirectorySeq != 1 {
		t.Fatalf("unexpected revoke result: %+v", res1)
	}
	var status string
	if err := env.svc.DB().ReadDB().QueryRow(`SELECT status FROM invites WHERE invite_id = ?`, inv1.InviteID).Scan(&status); err != nil {
		t.Fatalf("invite status: %v", err)
	}
	if status != domain.InviteRevoked {
		t.Fatalf("expected revoked status, got %s", status)
	}
	if n := env.countAudit("revoke_invite", "ok", ""); n != 1 {
		t.Fatalf("expected 1 revoke audit, got %d", n)
	}

	retry, err := env.svc.RevokeInvite(context.Background(), req1)
	if err != nil {
		t.Fatalf("retry revoke: %v", err)
	}
	if retry.Status != domain.InviteRevoked || retry.AuthVersion != 1 || retry.DirectorySeq != 1 {
		t.Fatalf("retry revoke mismatch: %+v", retry)
	}
	if n := env.countAudit("revoke_invite", "", ""); n != 1 {
		t.Fatalf("retry revoke wrote audit: %d", n)
	}

	// New OpID on terminal invite returns original terminal state without side effects.
	again, err := env.svc.RevokeInvite(context.Background(), env.revokeInviteReq(owner, spaceID, domain.NewID("op"), inv1.InviteID))
	if err != nil {
		t.Fatalf("terminal revoke: %v", err)
	}
	if again.Status != domain.InviteRevoked || again.AuthVersion != 1 || again.DirectorySeq != 1 {
		t.Fatalf("terminal revoke mismatch: %+v", again)
	}
	if n := env.countAudit("revoke_invite", "", ""); n != 1 {
		t.Fatalf("terminal revoke wrote audit: %d", n)
	}

	// Revoking a claimed invite invalidates its pending claim.
	inv2 := env.issueInvite(owner, spaceID, string(domain.RoleCollaborator), domain.NodeScope{All: true})
	dev2 := newTestDevice(t, "dev")
	claim2 := env.claim(dev2, inv2.Token, "nonce-"+dev2.id)
	if _, err := env.svc.RevokeInvite(context.Background(), env.revokeInviteReq(owner, spaceID, domain.NewID("op"), inv2.InviteID)); err != nil {
		t.Fatalf("revoke claimed invite: %v", err)
	}
	var claimStatus string
	if err := env.svc.DB().ReadDB().QueryRow(`SELECT status FROM invite_claims WHERE claim_id = ?`, claim2.ClaimID).Scan(&claimStatus); err != nil {
		t.Fatalf("claim status: %v", err)
	}
	if claimStatus != domain.ClaimRejected {
		t.Fatalf("expected rejected claim, got %s", claimStatus)
	}
	_, err = env.svc.ApproveInviteClaim(context.Background(), env.approveReq(owner, spaceID, domain.NewID("op"), claim2.ClaimID))
	requireCode(t, err, domain.CodeInviteUnavailable)
	if env.countRows("devices") != 1 {
		t.Fatalf("revoked invite approve created device")
	}
	if n := env.countAudit("revoke_invite", "ok", ""); n != 2 {
		t.Fatalf("expected 2 revoke audits, got %d", n)
	}

	// Non-owner revoke is rejected.
	collab, _ := env.addMember(owner, spaceID, string(domain.RoleCollaborator), domain.NodeScope{All: true})
	viewer, _ := env.addMember(owner, spaceID, string(domain.RoleViewer), domain.NodeScope{All: true})
	revokedDev, _ := env.addMember(owner, spaceID, string(domain.RoleCollaborator), domain.NodeScope{All: true})
	if _, err := env.svc.RevokeDevice(context.Background(), env.revokeDeviceReq(owner, spaceID, domain.NewID("op"), revokedDev.id)); err != nil {
		t.Fatalf("revoke member: %v", err)
	}
	inv3 := env.issueInvite(owner, spaceID, string(domain.RoleViewer), domain.NodeScope{All: true})
	for _, c := range []struct {
		actor *testDevice
		code  string
	}{
		{collab, domain.CodeRoleDenied},
		{viewer, domain.CodeRoleDenied},
		{revokedDev, domain.CodeMembershipRevoked},
	} {
		_, err := env.svc.RevokeInvite(context.Background(), env.revokeInviteReq(c.actor, spaceID, domain.NewID("op"), inv3.InviteID))
		requireCode(t, err, c.code)
	}
	if err := env.svc.DB().ReadDB().QueryRow(`SELECT status FROM invites WHERE invite_id = ?`, inv3.InviteID).Scan(&status); err != nil {
		t.Fatalf("inv3 status: %v", err)
	}
	if status != domain.InviteIssued {
		t.Fatalf("non-owner revoke changed invite: %s", status)
	}

	// Revoking an accepted invite is idempotent and preserves accepted state.
	inv4 := env.issueInvite(owner, spaceID, string(domain.RoleViewer), domain.NodeScope{All: true})
	dev4 := newTestDevice(t, "dev")
	claim4 := env.claim(dev4, inv4.Token, "nonce-"+dev4.id)
	if _, err := env.svc.ApproveInviteClaim(context.Background(), env.approveReq(owner, spaceID, domain.NewID("op"), claim4.ClaimID)); err != nil {
		t.Fatalf("approve inv4: %v", err)
	}
	auditBefore := env.countAudit("revoke_invite", "", "")
	acc, err := env.svc.RevokeInvite(context.Background(), env.revokeInviteReq(owner, spaceID, domain.NewID("op"), inv4.InviteID))
	if err != nil {
		t.Fatalf("revoke accepted invite: %v", err)
	}
	if acc.Status != domain.InviteAccepted {
		t.Fatalf("expected accepted terminal status, got %s", acc.Status)
	}
	if err := env.svc.DB().ReadDB().QueryRow(`SELECT status FROM invites WHERE invite_id = ?`, inv4.InviteID).Scan(&status); err != nil {
		t.Fatalf("inv4 status: %v", err)
	}
	if status != domain.InviteAccepted {
		t.Fatalf("accepted invite changed: %s", status)
	}
	if n := env.countAudit("revoke_invite", "", ""); n != auditBefore {
		t.Fatalf("terminal revoke wrote audit: %d -> %d", auditBefore, n)
	}

	// 20 concurrent identical revokes commit once.
	inv5 := env.issueInvite(owner, spaceID, string(domain.RoleViewer), domain.NodeScope{All: true})
	req5 := env.revokeInviteReq(owner, spaceID, "op-concurrent-rv", inv5.InviteID)
	const n = 20
	results := make([]*RevokeInviteResult, n)
	errs := make([]error, n)
	var wg sync.WaitGroup
	start := make(chan struct{})
	for i := 0; i < n; i++ {
		wg.Add(1)
		go func(i int) {
			defer wg.Done()
			<-start
			results[i], errs[i] = env.svc.RevokeInvite(context.Background(), req5)
		}(i)
	}
	close(start)
	wg.Wait()
	for i := 0; i < n; i++ {
		if errs[i] != nil {
			t.Fatalf("concurrent revoke %d: %v", i, errs[i])
		}
		if results[i].Status != domain.InviteRevoked {
			t.Fatalf("concurrent revoke %d status %s", i, results[i].Status)
		}
	}
	if n := env.countAudit("revoke_invite", "ok", ""); n != 3 {
		t.Fatalf("expected 3 successful revoke audits, got %d", n)
	}

	// Expired invite revoke returns expired status idempotently.
	env.clock.Advance(20 * time.Minute)
	inv6 := env.issueInvite(owner, spaceID, string(domain.RoleViewer), domain.NodeScope{All: true})
	env.clock.Advance(20 * time.Minute)
	auditBefore = env.countAudit("revoke_invite", "", "")
	expRes, err := env.svc.RevokeInvite(context.Background(), env.revokeInviteReq(owner, spaceID, domain.NewID("op"), inv6.InviteID))
	if err != nil {
		t.Fatalf("revoke expired: %v", err)
	}
	if expRes.Status != domain.InviteExpired {
		t.Fatalf("expected expired status, got %s", expRes.Status)
	}
	if n := env.countAudit("revoke_invite", "", ""); n != auditBefore {
		t.Fatalf("expired revoke wrote audit: %d -> %d", auditBefore, n)
	}
}
