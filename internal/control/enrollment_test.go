package control

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"strings"
	"testing"
	"time"

	"github.com/lemonade-app/lemonade/internal/domain"
)

func (e *testEnv) issueTicketReq(actor *testDevice, spaceID, bootstrapID, deviceTag, operatorTag, region, ceiling, opID string) IssueEnrollmentTicketRequest {
	e.t.Helper()
	issued, exp := e.window(10 * time.Minute)
	op := domain.SpaceOp{
		SpaceID: spaceID, OpID: opID, OpType: OpIssueEnrollmentTicket, DeviceID: actor.id,
		IssuedAt: issued, ExpiresAt: exp, TargetID: bootstrapID,
		Payload: domain.EncodeIssueEnrollmentTicketPayload(bootstrapID, deviceTag, operatorTag, region, ceiling),
	}
	return IssueEnrollmentTicketRequest{
		SpaceID: spaceID, OpID: opID, DeviceID: actor.id, BootstrapID: bootstrapID,
		DeviceTag: deviceTag, OperatorTag: operatorTag, TargetRegion: region,
		PermissionCeiling: ceiling, IssuedAt: issued, ExpiresAt: exp,
		Signature: actor.signSpaceOp(e.t, op),
	}
}

func (e *testEnv) handoffTicketReq(actor *testDevice, spaceID, ticketID, opID string) HandoffEnrollmentTicketRequest {
	e.t.Helper()
	issued, exp := e.window(10 * time.Minute)
	op := domain.SpaceOp{
		SpaceID: spaceID, OpID: opID, OpType: OpHandoffEnrollmentTicket, DeviceID: actor.id,
		IssuedAt: issued, ExpiresAt: exp, TargetID: ticketID,
		Payload: domain.EncodeHandoffEnrollmentTicketPayload(ticketID),
	}
	return HandoffEnrollmentTicketRequest{
		SpaceID: spaceID, OpID: opID, DeviceID: actor.id, TicketID: ticketID,
		IssuedAt: issued, ExpiresAt: exp, Signature: actor.signSpaceOp(e.t, op),
	}
}

func (e *testEnv) revokeTicketReq(actor *testDevice, spaceID, ticketID, opID string) RevokeEnrollmentTicketRequest {
	e.t.Helper()
	issued, exp := e.window(10 * time.Minute)
	op := domain.SpaceOp{
		SpaceID: spaceID, OpID: opID, OpType: OpRevokeEnrollmentTicket, DeviceID: actor.id,
		IssuedAt: issued, ExpiresAt: exp, TargetID: ticketID,
		Payload: domain.EncodeRevokeEnrollmentTicketPayload(ticketID),
	}
	return RevokeEnrollmentTicketRequest{
		SpaceID: spaceID, OpID: opID, DeviceID: actor.id, TicketID: ticketID,
		IssuedAt: issued, ExpiresAt: exp, Signature: actor.signSpaceOp(e.t, op),
	}
}

func withTicket(req RegisterNodeRequest, issued *IssueEnrollmentTicketResult, bootstrapID, deviceTag, operatorTag, region, ceiling, role string) RegisterNodeRequest {
	req.TicketID = issued.TicketID
	req.TicketBody = issued.TicketBody
	req.TicketBootstrapID = bootstrapID
	req.TicketDeviceTag = deviceTag
	req.TicketOperatorTag = operatorTag
	req.TicketTargetRegion = region
	req.TicketPermissionCeiling = ceiling
	req.TicketRequestedRole = role
	return req
}

func TestEnrollmentTicketPersistentLifecycleBindingsReplayAndRevocation(t *testing.T) {
	env := newEnv(t, nil)
	owner, init := env.initOwner()
	spaceID := init.SpaceID
	bootstrapID := "bs_test_1"
	deviceTag, operatorTag, region, ceiling := "target:"+bootstrapID, owner.id, "local", "collaborator"

	issued, err := env.svc.IssueEnrollmentTicket(context.Background(),
		env.issueTicketReq(owner, spaceID, bootstrapID, deviceTag, operatorTag, region, ceiling, "op-issue-1"))
	if err != nil {
		t.Fatalf("IssueEnrollmentTicket: %v", err)
	}
	if issued.TicketID == "" || issued.TicketBody == "" || issued.State != "ISSUED" || issued.Reissued {
		t.Fatalf("issued = %+v", issued)
	}
	sum := sha256.Sum256([]byte(issued.TicketBody))
	var digestHex string
	if err := env.svc.DB().ReadDB().QueryRow(`SELECT hex(body_digest) FROM enrollment_tickets WHERE ticket_id=?`, issued.TicketID).Scan(&digestHex); err != nil {
		t.Fatalf("ticket row: %v", err)
	}
	if !strings.EqualFold(digestHex, hex.EncodeToString(sum[:])) {
		t.Fatalf("stored digest mismatch: %s", digestHex)
	}
	if strings.Contains(env.logBuf.String(), issued.TicketBody) {
		t.Fatal("ticket body leaked to logs")
	}
	for _, r := range env.auditRows() {
		if strings.Contains(r.Detail, issued.TicketBody) {
			t.Fatal("ticket body leaked to audit detail")
		}
	}

	// Idempotent issue returns existing metadata with no body; bootstrap_id
	// dedupes even under a new op id.
	again, err := env.svc.IssueEnrollmentTicket(context.Background(),
		env.issueTicketReq(owner, spaceID, bootstrapID, deviceTag, operatorTag, region, ceiling, "op-issue-2"))
	if err != nil || again.TicketID != issued.TicketID || again.TicketBody != "" || !again.Reissued {
		t.Fatalf("reissue = %+v err=%v", again, err)
	}
	again2, err := env.svc.IssueEnrollmentTicket(context.Background(),
		env.issueTicketReq(owner, spaceID, bootstrapID, deviceTag, operatorTag, region, ceiling, "op-issue-3"))
	if err != nil || again2.TicketID != issued.TicketID || again2.TicketBody != "" {
		t.Fatalf("dedupe = %+v err=%v", again2, err)
	}

	node := newTestDevice(t, "node")
	base := env.registerNodeReq(owner, spaceID, node, "node-1", domain.NewID("op"))

	cases := []struct {
		name   string
		mutate func(*RegisterNodeRequest)
		code   string
	}{
		{"unknown ticket", func(r *RegisterNodeRequest) { r.TicketID = "tkt_unknown" }, domain.CodeTicketRevoked},
		{"bad body", func(r *RegisterNodeRequest) { r.TicketBody = "wrong-secret" }, domain.CodeTicketRevoked},
		{"bootstrap mismatch", func(r *RegisterNodeRequest) { r.TicketBootstrapID = "other" }, domain.CodeTicketDeviceMismatch},
		{"device mismatch", func(r *RegisterNodeRequest) { r.TicketDeviceTag = "other" }, domain.CodeTicketDeviceMismatch},
		{"operator mismatch", func(r *RegisterNodeRequest) { r.TicketOperatorTag = "other" }, domain.CodeTicketOperatorMismatch},
		{"region mismatch", func(r *RegisterNodeRequest) { r.TicketTargetRegion = "other" }, domain.CodeTicketRegionMismatch},
		{"ceiling exceeded", func(r *RegisterNodeRequest) { r.TicketRequestedRole = "owner" }, domain.CodePermissionCeilingExceeded},
		{"ceiling field mismatch", func(r *RegisterNodeRequest) { r.TicketPermissionCeiling = "viewer" }, domain.CodePermissionCeilingExceeded},
		{"missing node signature", func(r *RegisterNodeRequest) { r.NodeSignature = nil }, domain.CodeInvalidSignature},
		{"invalid node signature", func(r *RegisterNodeRequest) { r.NodeSignature = append([]byte(nil), r.NodeSignature...); r.NodeSignature[0] ^= 0xff }, domain.CodeInvalidSignature},
		{"missing owner signature", func(r *RegisterNodeRequest) { r.OwnerSignature = nil }, domain.CodeInvalidSignature},
		{"invalid owner signature", func(r *RegisterNodeRequest) { r.OwnerSignature = append([]byte(nil), r.OwnerSignature...); r.OwnerSignature[0] ^= 0xff }, domain.CodeInvalidSignature},
	}
	for i, tc := range cases {
		req := withTicket(base, issued, bootstrapID, deviceTag, operatorTag, region, ceiling, "collaborator")
		req.OwnerOpID = "op-mismatch-" + fmt.Sprintf("%d", i)
		req = signRegisterNodeReq(t, owner, req)
		tc.mutate(&req)
		_, err := env.svc.RegisterNode(context.Background(), req)
		requireCode(t, err, tc.code)
	}

	// Valid registration atomically consumes the ticket.
	valid := signRegisterNodeReq(t, owner, withTicket(base, issued, bootstrapID, deviceTag, operatorTag, region, ceiling, "collaborator"))
	res, err := env.svc.RegisterNode(context.Background(), valid)
	if err != nil {
		t.Fatalf("RegisterNode with ticket: %v", err)
	}
	if res.NodeID != node.id || res.TicketState != "CONSUMED" || res.Replayed {
		t.Fatalf("register result = %+v", res)
	}
	var state string
	var usedAt int64
	if err := env.svc.DB().ReadDB().QueryRow(`SELECT state, used_at FROM enrollment_tickets WHERE ticket_id=?`, issued.TicketID).Scan(&state, &usedAt); err != nil {
		t.Fatalf("ticket state: %v", err)
	}
	if state != "CONSUMED" || usedAt == 0 {
		t.Fatalf("ticket state=%s used_at=%d", state, usedAt)
	}

	// Replay with the same key pair and a fresh owner op is idempotent.
	sameNode := node
	replayReq := env.registerNodeReq(owner, spaceID, sameNode, "node-1", domain.NewID("op"))
	replayReq = signRegisterNodeReq(t, owner, withTicket(replayReq, issued, bootstrapID, deviceTag, operatorTag, region, ceiling, "collaborator"))
	replay, err := env.svc.RegisterNode(context.Background(), replayReq)
	if err != nil {
		t.Fatalf("replay RegisterNode: %v", err)
	}
	if !replay.Replayed || replay.NodeID != node.id || replay.TicketState != "CONSUMED" {
		t.Fatalf("replay = %+v", replay)
	}

	// Different key material with the consumed ticket fails node_key_mismatch.
	other := newTestDevice(t, "node")
	wrongKey := env.registerNodeReq(owner, spaceID, other, "node-1", domain.NewID("op"))
	wrongKey = signRegisterNodeReq(t, owner, withTicket(wrongKey, issued, bootstrapID, deviceTag, operatorTag, region, ceiling, "collaborator"))
	_, err = env.svc.RegisterNode(context.Background(), wrongKey)
	requireCode(t, err, domain.CodeNodeKeyMismatch)

	// Handoff transitions CONSUMED -> HANDED_OFF; replay is then ticket_reused.
	handoff, err := env.svc.HandoffEnrollmentTicket(context.Background(),
		env.handoffTicketReq(owner, spaceID, issued.TicketID, "op-handoff-1"))
	if err != nil || handoff.State != "HANDED_OFF" {
		t.Fatalf("handoff = %+v err=%v", handoff, err)
	}
	replayAfter := env.registerNodeReq(owner, spaceID, sameNode, "node-1", domain.NewID("op"))
	replayAfter = signRegisterNodeReq(t, owner, withTicket(replayAfter, issued, bootstrapID, deviceTag, operatorTag, region, ceiling, "collaborator"))
	_, err = env.svc.RegisterNode(context.Background(), replayAfter)
	requireCode(t, err, domain.CodeTicketReused)

	// Revocation of an unused ticket blocks registration.
	issued2, err := env.svc.IssueEnrollmentTicket(context.Background(),
		env.issueTicketReq(owner, spaceID, "bs_test_2", "target:bs_test_2", operatorTag, region, ceiling, "op-issue-4"))
	if err != nil {
		t.Fatalf("issue2: %v", err)
	}
	revoked, err := env.svc.RevokeEnrollmentTicket(context.Background(),
		env.revokeTicketReq(owner, spaceID, issued2.TicketID, "op-revoke-1"))
	if err != nil || revoked.State != "REVOKED" {
		t.Fatalf("revoke = %+v err=%v", revoked, err)
	}
	node2 := newTestDevice(t, "node")
	revokedReq := env.registerNodeReq(owner, spaceID, node2, "node-2", domain.NewID("op"))
	revokedReq = signRegisterNodeReq(t, owner, withTicket(revokedReq, issued2, "bs_test_2", "target:bs_test_2", operatorTag, region, ceiling, "collaborator"))
	_, err = env.svc.RegisterNode(context.Background(), revokedReq)
	requireCode(t, err, domain.CodeTicketRevoked)

	// Expiry is enforced atomically and marked EXPIRED.
	issued3, err := env.svc.IssueEnrollmentTicket(context.Background(),
		env.issueTicketReq(owner, spaceID, "bs_test_3", "target:bs_test_3", operatorTag, region, ceiling, "op-issue-5"))
	if err != nil {
		t.Fatalf("issue3: %v", err)
	}
	env.clock.Advance(11 * time.Minute)
	node3 := newTestDevice(t, "node")
	expiredReq := env.registerNodeReq(owner, spaceID, node3, "node-3", domain.NewID("op"))
	expiredReq = signRegisterNodeReq(t, owner, withTicket(expiredReq, issued3, "bs_test_3", "target:bs_test_3", operatorTag, region, ceiling, "collaborator"))
	_, err = env.svc.RegisterNode(context.Background(), expiredReq)
	requireCode(t, err, domain.CodeTicketExpired)
	var expiredState string
	if err := env.svc.DB().ReadDB().QueryRow(`SELECT state FROM enrollment_tickets WHERE ticket_id=?`, issued3.TicketID).Scan(&expiredState); err != nil {
		t.Fatalf("expired row: %v", err)
	}
	if expiredState != "EXPIRED" {
		t.Fatalf("expired state = %s", expiredState)
	}
}

func TestEnrollmentTicketSurvivesRestartAndConcurrentConsumptionIsAtomic(t *testing.T) {
	dir := t.TempDir()
	clock := domain.NewFakeClock(time.Date(2026, 2, 3, 4, 5, 6, 0, time.UTC))
	cfg := Config{DataDir: dir, Clock: clock}
	svc, err := Open(cfg)
	if err != nil {
		t.Fatalf("Open: %v", err)
	}
	env := &testEnv{t: t, dir: dir, clock: clock, svc: svc, cfg: cfg}
	owner, init := env.initOwner()
	spaceID := init.SpaceID
	issued, err := env.svc.IssueEnrollmentTicket(context.Background(),
		env.issueTicketReq(owner, spaceID, "bs_restart", "target:bs_restart", owner.id, "local", "collaborator", "op-issue-r"))
	if err != nil {
		t.Fatalf("issue: %v", err)
	}
	if err := svc.Close(); err != nil {
		t.Fatalf("close: %v", err)
	}
	svc2, err := Open(cfg)
	if err != nil {
		t.Fatalf("reopen: %v", err)
	}
	defer svc2.Close()
	env.svc = svc2

	// Dedupe survives restart and returns no body.
	again, err := svc2.IssueEnrollmentTicket(context.Background(),
		env.issueTicketReq(owner, spaceID, "bs_restart", "target:bs_restart", owner.id, "local", "collaborator", "op-issue-r2"))
	if err != nil || again.TicketID != issued.TicketID || again.TicketBody != "" || !again.Reissued {
		t.Fatalf("post-restart dedupe = %+v err=%v", again, err)
	}

	// Concurrent registers with the same ticket: exactly one fresh consumption
	// and the other must observe an idempotent replay or a stable rejection.
	type outcome struct {
		res *RegisterNodeResult
		err error
	}
	results := make(chan outcome, 2)
	for i := 0; i < 2; i++ {
		node := newTestDevice(t, "node")
		req := env.registerNodeReq(owner, spaceID, node, "node-r", domain.NewID("op"))
		req = signRegisterNodeReq(t, owner, withTicket(req, issued, "bs_restart", "target:bs_restart", owner.id, "local", "collaborator", "collaborator"))
		go func(r RegisterNodeRequest) {
			res, err := svc2.RegisterNode(context.Background(), r)
			results <- outcome{res, err}
		}(req)
	}
	var okCount, replayCount, errCount int
	for i := 0; i < 2; i++ {
		out := <-results
		if out.err != nil {
			errCount++
			continue
		}
		if out.res.Replayed {
			replayCount++
		} else {
			okCount++
		}
	}
	if okCount != 1 || errCount != 1 || replayCount != 0 {
		t.Fatalf("concurrent outcomes ok=%d replay=%d err=%d", okCount, replayCount, errCount)
	}
}
