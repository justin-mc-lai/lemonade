package e2e

import (
	"context"
	"net/http"
	"testing"
	"time"

	"github.com/lemonade-app/lemonade/internal/client"
	"github.com/lemonade-app/lemonade/internal/domain"
	"github.com/lemonade-app/lemonade/internal/evidence"
)

// TestMobileCompanionOwnerConfirmAndProductionRefresh covers the production
// mobile owner-confirmation route and the same signed pairing refresh route the
// embedded UI button calls. The pending phone only reaches active through those
// mobile HTTP routes, not through direct control-client approval.
func TestMobileCompanionOwnerConfirmAndProductionRefresh(t *testing.T) {
	b := newMobileBase(t, "Owner Confirm Home")
	node := b.startNode("confirmnode", withDirect)
	ownerPhone := b.startMobile("ownerphone")
	b.pairMobile(ownerPhone, "owner", domain.NodeScope{All: true})
	waitNodeOnline(t, ownerPhone, node.nodeID)
	ticketID := b.createTicketWithEvidence(node, "确认流程工单", "完成确认流程", "低风险：确认")

	ownerView := ownerPhone.mustGet("/api/pairing")
	if str(ownerView, "state") != "active" || !boolean(ownerView, "can_confirm") {
		t.Fatalf("active owner pairing view must allow confirming another phone: %v", ownerView)
	}

	token, _, _ := b.issueInvite("collaborator", domain.NodeScope{All: true}, 10*time.Minute)
	qr := mobileQRPayload(b.spaceID, b.authHex, token, "Owner Confirm Home", "", nil)
	newPhone := b.startMobile("confirmphone")
	scan := newPhone.mustPost("/api/pairing/scan", map[string]any{"payload": qr})
	claimID := str(scan, "claim_id")
	if str(scan, "state") != "confirming_owner" || claimID == "" || boolean(scan, "can_confirm") {
		t.Fatalf("new phone scan view=%v", scan)
	}
	pendingView := newPhone.mustGet("/api/pairing")
	if str(pendingView, "state") != "confirming_owner" || str(pendingView, "claim_id") != claimID {
		t.Fatalf("pending phone pairing view=%v", pendingView)
	}
	pendingProj := newPhone.mustPost("/api/refresh", nil)
	if str(pendingProj, "pairing_state") != "confirming_owner" || str(pendingProj, "error_code") != "" ||
		len(listField(pendingProj, "nodes")) != 0 || len(listField(pendingProj, "tickets")) != 0 {
		t.Fatalf("pending projection=%v", pendingProj)
	}

	// Active owner confirms the claim from the mobile HTTP route.
	confirmed := ownerPhone.mustPost("/api/pairing/confirm", map[string]any{"claim_id": claimID})
	if str(confirmed, "state") != "active" || !boolean(confirmed, "can_confirm") {
		t.Fatalf("owner confirm response=%v", confirmed)
	}
	// A plain GET stays derived until the production UI refresh route runs.
	if got := newPhone.mustGet("/api/pairing"); str(got, "state") != "confirming_owner" {
		t.Fatalf("pending phone should stay confirming_owner before signed refresh: %v", got)
	}
	refreshed := newPhone.mustPost("/api/pairing/refresh", nil)
	if str(refreshed, "state") != "active" || boolean(refreshed, "can_confirm") {
		t.Fatalf("pending phone refresh pairing view=%v", refreshed)
	}
	var activeProj map[string]any
	waitFor(t, 15*time.Second, "new phone active projection", func() (bool, error) {
		status, obj, _ := newPhone.post("/api/refresh", nil)
		if status != http.StatusOK {
			return false, nil
		}
		activeProj = obj
		nv := findMap(listField(obj, "nodes"), "node_id", node.nodeID)
		return str(obj, "pairing_state") == "active" && str(obj, "freshness") == "fresh" &&
			nv != nil && boolean(nv, "online") &&
			findMap(listField(obj, "tickets"), "ticket_id", ticketID) != nil, nil
	})
	member := objField(activeProj, "member")
	if member == nil || str(member, "member_state") != domain.StatusActive || str(member, "role") != "collaborator" {
		t.Fatalf("new phone member=%v", member)
	}

	// A non-owner active mobile device cannot confirm another pending claim.
	token2, _, _ := b.issueInvite("collaborator", domain.NodeScope{All: true}, 10*time.Minute)
	thirdPhone := b.startMobile("thirdphone")
	scan2 := thirdPhone.mustPost("/api/pairing/scan", map[string]any{"payload": mobileQRPayload(b.spaceID, b.authHex, token2, "Owner Confirm Home", "", nil)})
	claim2 := str(scan2, "claim_id")
	if claim2 == "" {
		t.Fatalf("third phone scan=%v", scan2)
	}
	newPhone.expectError("/api/pairing/confirm", map[string]any{"claim_id": claim2}, http.StatusForbidden, domain.CodeRoleDenied)
	if view := thirdPhone.mustGet("/api/pairing"); str(view, "state") != "confirming_owner" {
		t.Fatalf("non-owner confirm changed claim state: %v", view)
	}
	ownerPhone.mustPost("/api/pairing/confirm", map[string]any{"claim_id": claim2})
	if view := thirdPhone.mustPost("/api/pairing/refresh", nil); str(view, "state") != "active" {
		t.Fatalf("third phone refresh view=%v", view)
	}
}

// TestMobileCompanionPendingClaimSurvivesRestart covers restart while a claim
// is pending before approval, after approval before refresh, and while an
// offline scan is held encrypted. None may turn into credential_expired or
// offline_write_paused, and each reaches active via the production mobile path.
func TestMobileCompanionPendingClaimSurvivesRestart(t *testing.T) {
	b := newMobileBase(t, "Pending Restart Home")
	node := b.startNode("restartnode", withDirect)
	ownerPhone := b.startMobile("restartowner")
	b.pairMobile(ownerPhone, "owner", domain.NodeScope{All: true})
	waitNodeOnline(t, ownerPhone, node.nodeID)
	ticketID := b.createTicketWithEvidence(node, "重启待确认工单", "完成重启验证", "低风险：重启")

	// Case 1: pending claim scanned online, process restarts before approval.
	token1, _, _ := b.issueInvite("collaborator", domain.NodeScope{All: true}, 10*time.Minute)
	qr1 := mobileQRPayload(b.spaceID, b.authHex, token1, "Pending Restart Home", "", nil)
	phone1 := b.startMobile("restartpending1")
	scan1 := phone1.mustPost("/api/pairing/scan", map[string]any{"payload": qr1})
	claim1 := str(scan1, "claim_id")
	if str(scan1, "state") != "confirming_owner" || claim1 == "" {
		t.Fatalf("scan before restart=%v", scan1)
	}
	assertNoNeedles(t, "scan response", []byte(formatJSON(scan1)), []byte(token1))
	phone1.proc.stop(true)
	restarted1 := startMobile(t, b.tmp, "restartpending1b", phone1.dataDir, b.ctrlSock)
	pv := restarted1.mustGet("/api/pairing")
	if str(pv, "state") != "confirming_owner" || str(pv, "claim_id") != claim1 ||
		str(pv, "claim_state") != domain.ClaimPending || str(pv, "invite_state") != domain.InviteClaimed ||
		boolean(pv, "can_confirm") {
		t.Fatalf("pairing view after pending restart=%v", pv)
	}
	ov := restarted1.mustGet("/api/overview")
	if str(ov, "pairing_state") == "revoked" || str(ov, "error_code") == domain.CodeCredentialExpired ||
		str(ov, "error_code") != "" || len(listField(ov, "nodes")) != 0 || len(listField(ov, "tickets")) != 0 {
		t.Fatalf("overview after pending restart=%v", ov)
	}
	// Re-scanning the same invite must be idempotent, not offline_write_paused.
	rescan := restarted1.mustPost("/api/pairing/scan", map[string]any{"payload": qr1})
	if str(rescan, "state") != "confirming_owner" || str(rescan, "claim_id") != claim1 {
		t.Fatalf("rescan after pending restart=%v", rescan)
	}
	ownerPhone.mustPost("/api/pairing/confirm", map[string]any{"claim_id": claim1})
	if view := restarted1.mustPost("/api/pairing/refresh", nil); str(view, "state") != "active" {
		t.Fatalf("refresh after owner confirm=%v", view)
	}
	waitFor(t, 15*time.Second, "restarted pending phone active", func() (bool, error) {
		status, obj, _ := restarted1.post("/api/refresh", nil)
		if status != http.StatusOK {
			return false, nil
		}
		nv := findMap(listField(obj, "nodes"), "node_id", node.nodeID)
		return str(obj, "pairing_state") == "active" && str(obj, "freshness") == "fresh" &&
			nv != nil && boolean(nv, "online") &&
			findMap(listField(obj, "tickets"), "ticket_id", ticketID) != nil, nil
	})
	restarted1.assertNoSecrets("pending restart files token", []byte(token1))
	assertNoNeedles(t, "pending restart responses token",
		[]byte(formatJSON(restarted1.mustGet("/api/audit"))+formatJSON(restarted1.mustGet("/api/pairing"))+formatJSON(restarted1.mustGet("/api/overview"))),
		[]byte(token1))

	// Case 2: owner approved before refresh, process restarts; reconnect must
	// verify the signed directory and restore active state.
	token2, _, _ := b.issueInvite("collaborator", domain.NodeScope{All: true}, 10*time.Minute)
	phone2 := b.startMobile("restartapproved")
	scan2 := phone2.mustPost("/api/pairing/scan", map[string]any{"payload": mobileQRPayload(b.spaceID, b.authHex, token2, "Pending Restart Home", "", nil)})
	claim2 := str(scan2, "claim_id")
	if claim2 == "" {
		t.Fatalf("scan before approved restart=%v", scan2)
	}
	ownerPhone.mustPost("/api/pairing/confirm", map[string]any{"claim_id": claim2})
	phone2.proc.stop(true)
	restarted2 := startMobile(t, b.tmp, "restartapproved2", phone2.dataDir, b.ctrlSock)
	if view := restarted2.mustGet("/api/pairing"); str(view, "state") == "revoked" {
		t.Fatalf("approved pending restart revoked=%v", view)
	}
	reconnect := restarted2.mustPost("/api/reconnect", nil)
	if str(reconnect, "state") != "online" || num(reconnect, "directory_seq") <= 0 || num(reconnect, "auth_version") <= 0 {
		t.Fatalf("approved pending restart reconnect=%v", reconnect)
	}
	if view := restarted2.mustGet("/api/pairing"); str(view, "state") != "active" {
		t.Fatalf("approved pending restart pairing=%v", view)
	}

	// Case 3: offline scan pending is persisted encrypted, replayed after a
	// restart and reaches active after the owner confirms.
	token3, _, _ := b.issueInvite("collaborator", domain.NodeScope{All: true}, 10*time.Minute)
	b.stopControl()
	phone3 := b.startMobile("restartoffline")
	scanErr := phone3.expectError("/api/pairing/scan", map[string]any{"payload": mobileQRPayload(b.spaceID, b.authHex, token3, "Pending Restart Home", "", nil)},
		http.StatusServiceUnavailable, domain.CodeOfflineWritePaused)
	assertNoNeedles(t, "offline restart scan error", []byte(formatJSON(scanErr)), []byte(token3))
	phone3.assertNoSecrets("offline pending files before restart", []byte(token3))
	phone3.proc.stop(true)
	restarted3 := startMobile(t, b.tmp, "restartoffline2", phone3.dataDir, b.ctrlSock)
	if view := restarted3.mustGet("/api/pairing"); str(view, "state") != "unpaired" {
		t.Fatalf("offline pending restart pairing=%v", view)
	}
	b.restartControl()
	replayed := restarted3.mustPost("/api/reconnect", nil)
	if str(replayed, "state") != "confirming_owner" || int(num(replayed, "replayed")) != 1 ||
		boolean(replayed, "directory_verified") || !boolean(replayed, "pending_claim") {
		t.Fatalf("offline pending restart reconnect=%v", replayed)
	}
	view3 := restarted3.mustGet("/api/pairing")
	claim3 := str(view3, "claim_id")
	if str(view3, "state") != "confirming_owner" || claim3 == "" {
		t.Fatalf("offline pending restart pairing view=%v", view3)
	}
	ownerPhone.mustPost("/api/refresh", nil)
	ownerPhone.mustPost("/api/pairing/confirm", map[string]any{"claim_id": claim3})
	if view := restarted3.mustPost("/api/pairing/refresh", nil); str(view, "state") != "active" {
		t.Fatalf("offline pending restart refresh=%v", view)
	}
	restarted3.assertNoSecrets("offline pending restart files token", []byte(token3))
	scanFiles(t, "offline pending restart old log token", []string{phone3.proc.logPath}, []byte(token3))
}

// TestMobileCompanionStatusLabelsUseSharedVocabulary verifies the mobile
// projection exposes shared user-facing labels/icons for ticket, review,
// milestone, attempt and evidence states, including delivered and blocked.
func TestMobileCompanionStatusLabelsUseSharedVocabulary(t *testing.T) {
	b := newMobileBase(t, "Labels Home")
	node := b.startNode("labelnode", withDirect)
	phone := b.startMobile("labelphone")
	b.pairMobile(phone, "owner", domain.NodeScope{All: true})
	waitNodeOnline(t, phone, node.nodeID)

	reviewTicket := b.createTicketWithEvidence(node, "等待验收工单", "完成验收", "低风险：标签")
	deliveredTicket, deliveredBundle, deliveredDigest := createTicketAndBundle(t, b, node, "已交付工单", false)
	if res := submitTicketCommand(t, context.Background(), b.ctrl, b.owner, b.spaceID, domain.CommandTypeReviewDecide, domain.TicketCommandPayload{
		TicketID: deliveredTicket, BundleID: deliveredBundle, Decision: domain.DecisionAccept,
		DeciderKind: domain.DeciderKindHuman, DeciderID: "human", EvidenceAckDigest: deliveredDigest,
	}); res.State != domain.TicketDelivered {
		t.Fatalf("delivered decision state=%s", res.State)
	}
	blockedTicket, blockedBundle, blockedDigest := createTicketAndBundle(t, b, node, "受阻工单", true)
	if res := submitTicketCommand(t, context.Background(), b.ctrl, b.owner, b.spaceID, domain.CommandTypeReviewDecide, domain.TicketCommandPayload{
		TicketID: blockedTicket, BundleID: blockedBundle, Decision: domain.DecisionReject,
		DeciderKind: domain.DeciderKindHuman, DeciderID: "human", EvidenceAckDigest: blockedDigest,
	}); res.State != domain.TicketBlocked {
		t.Fatalf("blocked decision state=%s", res.State)
	}

	var proj map[string]any
	waitFor(t, 15*time.Second, "all labeled tickets visible", func() (bool, error) {
		status, obj, _ := phone.post("/api/refresh", nil)
		if status != http.StatusOK {
			return false, nil
		}
		proj = obj
		tickets := listField(obj, "tickets")
		return findMap(tickets, "ticket_id", reviewTicket) != nil &&
			findMap(tickets, "ticket_id", deliveredTicket) != nil &&
			findMap(tickets, "ticket_id", blockedTicket) != nil, nil
	})
	tickets := listField(proj, "tickets")
	review := findMap(tickets, "ticket_id", reviewTicket)
	if str(review, "state") != domain.TicketReview || str(review, "state_label") != "等待验收" ||
		str(review, "state_icon") == "" || str(review, "state_status") == "" {
		t.Fatalf("review ticket labels=%v", review)
	}
	if str(review, "review_state") != "candidate" || str(review, "review_label") != "等待验收" ||
		str(review, "review_icon") == "" || str(review, "review_status") == "" {
		t.Fatalf("review state labels=%v", review)
	}
	milestones := listField(review, "milestones")
	if len(milestones) == 0 {
		t.Fatalf("review ticket milestones=%v", review)
	}
	mv := milestones[0].(map[string]any)
	if str(mv, "state") != "pending" || str(mv, "state_label") != "待开始" || str(mv, "state_icon") == "" {
		t.Fatalf("milestone labels=%v", mv)
	}
	attempts := listField(review, "attempts")
	if len(attempts) == 0 {
		t.Fatalf("review ticket attempts=%v", review)
	}
	av := attempts[0].(map[string]any)
	if str(av, "state") != domain.AttemptQueued || str(av, "state_label") != "排队中" || str(av, "state_icon") == "" {
		t.Fatalf("attempt labels=%v", av)
	}
	groups := listField(review, "evidence_groups")
	if len(groups) == 0 {
		t.Fatalf("review ticket evidence groups=%v", review)
	}
	gv := findMap(groups, "group", "测试")
	if gv == nil || str(gv, "state") != domain.BundleReady || str(gv, "state_label") != "已收集" || str(gv, "state_icon") == "" {
		t.Fatalf("evidence group labels=%v", groups)
	}

	delivered := findMap(tickets, "ticket_id", deliveredTicket)
	if str(delivered, "state") != domain.TicketDelivered || str(delivered, "state_label") != "已交付" ||
		str(delivered, "review_state") != domain.DecisionAccepted || str(delivered, "review_label") != "已接受" {
		t.Fatalf("delivered ticket labels=%v", delivered)
	}
	blocked := findMap(tickets, "ticket_id", blockedTicket)
	if str(blocked, "state") != domain.TicketBlocked || str(blocked, "state_label") != "暂时受阻" ||
		str(blocked, "review_state") != domain.DecisionRejected || str(blocked, "review_label") != "已拒绝" {
		t.Fatalf("blocked ticket labels=%v", blocked)
	}

	dict := phone.mustGet("/api/dictionary")
	ticketStates := listField(dict, "ticket_states")
	if findMap(ticketStates, "value", domain.TicketBlocked) == nil || str(findMap(ticketStates, "value", domain.TicketBlocked), "label") != "暂时受阻" {
		t.Fatalf("dictionary ticket_states=%v", ticketStates)
	}
	errs := objField(dict, "errors")
	expired := objField(errs, domain.CodeCredentialExpired)
	if expired == nil || str(expired, "label") != "访问已过期" || str(expired, "icon") == "" || str(expired, "status") == "" {
		t.Fatalf("dictionary errors credential_expired=%v", expired)
	}
}

func createTicketAndBundle(t *testing.T, b *mobileBase, node *mobileNode, title string, failing bool) (ticketID, bundleID, digest string) {
	t.Helper()
	ctx := context.Background()
	now := time.Now()
	create := client.TicketCommandInput{
		CommandID: domain.NewID("cmd"), Type: domain.CommandTypeTicketCreate, SpaceID: b.spaceID,
		Payload: domain.TicketCommandPayload{
			Title: title, RawGoal: "完成 " + title,
			AcceptanceCriteria: []domain.AcceptanceCriterion{{CriterionID: "crit-1", Text: "可验证"}},
			Milestones:         []domain.Milestone{{MilestoneID: "ms-1", Text: "完成里程碑", State: "pending"}},
			WorkspaceSpec:      &domain.WorkspaceSpec{Roots: []domain.WorkspaceRoot{{RepoID: "repo", PathPrefix: "app"}}},
			AllowedNodes:       []string{node.nodeID},
		},
		IssuedAt: now.UnixMilli(), ExpiresAt: now.Add(10 * time.Minute).UnixMilli(),
	}
	created, err := b.ctrl.SubmitTicketCommand(ctx, b.owner, create)
	if err != nil {
		t.Fatalf("ticket.create: %v", err)
	}
	attempt := submitTicketCommand(t, ctx, b.ctrl, b.owner, b.spaceID, domain.CommandTypeAttemptCreate, domain.TicketCommandPayload{
		TicketID: created.TicketID, Slice: &domain.AttemptSlice{CriterionID: "crit-1", Description: "实现"}, NodeID: node.nodeID,
	})
	bundleID = domain.NewBundleID()
	testStatus, testExit := "passed", 0
	if failing {
		testStatus, testExit = "failed", 1
	}
	bundle := domain.EvidenceBundleShape{
		BundleID: bundleID, TicketID: created.TicketID, AttemptID: attempt.AttemptID,
		State: domain.BundleReady, Generator: "node:e2e",
		CommitEvidence: []domain.CommitEvidence{{RepoID: "repo", ExitCode: 0, OutputRef: "log"}},
		DiffEvidence:   []domain.DiffEvidence{{RepoID: "repo", ExitCode: 0, OutputRef: "diff", StatsRef: "stats"}},
		TestEvidence:   []domain.TestEvidence{{Status: testStatus, ExitCode: testExit, OutputRef: "test"}},
		Integrity: domain.EvidenceIntegrity{
			ArtifactDigests: map[string]string{"log": "d", "diff": "d", "stats": "d", "test": "d"},
			CollectedBy:     "node:e2e",
		},
	}
	bundle.Integrity.BundleDigest = evidence.DigestBundle(&bundle)
	if _, err := b.ctrl.SubmitEvidenceBundle(ctx, newIdentity(t, node.keysDir, node.nodeID), b.spaceID, bundle); err != nil {
		t.Fatalf("evidence.ingest: %v", err)
	}
	if _, err := b.ctrl.SubmitDelivery(ctx, b.owner, b.spaceID, created.TicketID, bundleID); err != nil {
		t.Fatalf("delivery.submit: %v", err)
	}
	return created.TicketID, bundleID, bundle.Integrity.BundleDigest
}
