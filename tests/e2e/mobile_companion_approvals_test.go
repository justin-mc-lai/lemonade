package e2e

import (
	"context"
	"net/http"
	"strings"
	"testing"
	"time"

	"github.com/lemonade-app/lemonade/internal/domain"
	lemonadev1 "github.com/lemonade-app/lemonade/internal/protocol/gen/lemonade/v1"
)

func (n *mobileNode) pauseOwned(sessionID string) *lemonadev1.SubmitCommandResponse {
	n.b.t.Helper()
	s := n.getSession(sessionID)
	if s == nil {
		n.b.t.Fatalf("pauseOwned session %s missing", sessionID)
	}
	env := signedCmd(n.b.t, n.b.owner, n.b.spaceID, n.nodeID, domain.CommandTypeSessionPause,
		sessionID, s.incarnationID, s.state, s.epoch, domain.EncodeSessionPausePayload())
	res := submitCommand(n.b.t, n.node, env)
	if res.GetStatus() != domain.CommandAccepted && res.GetStatus() != domain.CommandCompleted {
		n.b.t.Fatalf("pauseOwned submit=%+v", res)
	}
	n.waitSessionState(sessionID, domain.IncarnationPaused)
	return res
}

func approvalStatus(t *testing.T, n *mobileNode, sessionID, approvalID string) string {
	t.Helper()
	rr := deviceReadReq(t, n.b.owner, n.b.spaceID, domain.TargetServiceNode, domain.RequestKindListApprovals, sessionID, 5*time.Minute)
	views, err := n.node.ListApprovals(context.Background(), rr, sessionID)
	if err != nil {
		t.Fatalf("ListApprovals %s: %v", sessionID, err)
	}
	for _, v := range views {
		if v.GetApprovalId() == approvalID {
			return v.GetStatus()
		}
	}
	return ""
}

func approvalBody(nodeID, sessionID, approvalID, decision string, s *lemonadeSessionView) map[string]any {
	body := map[string]any{
		"approval_id": approvalID, "decision": decision, "node_id": nodeID, "session_id": sessionID,
	}
	if s != nil {
		body["incarnation_id"] = s.incarnationID
		body["epoch"] = s.epoch
		body["state"] = s.state
	}
	return body
}

func assertFailedView(t *testing.T, label string, view map[string]any, wantCode string) {
	t.Helper()
	if str(view, "state") != "failed" || str(view, "reason_code") != wantCode || str(view, "display_state") != "未完成" {
		t.Fatalf("%s view=%v", label, view)
	}
	if str(view, "command_id") == "" {
		t.Fatalf("%s missing command_id: %v", label, view)
	}
	if strings.Contains(formatJSON(view), "已批准") || str(view, "state") == "confirmed_approved" {
		t.Fatalf("%s displayed approved after failure: %v", label, view)
	}
	ev := objField(view, "error")
	if ev == nil || str(ev, "code") != wantCode || str(ev, "description") == "" ||
		str(ev, "retained_state") == "" || objField(ev, "next_action") == nil {
		t.Fatalf("%s error view=%v", label, view)
	}
	na := objField(ev, "next_action")
	if str(na, "label") == "" || str(na, "target") == "" || !boolean(na, "enabled") {
		t.Fatalf("%s next_action=%v", label, na)
	}
	if top := objField(view, "next_action"); top == nil || str(top, "target") == "" {
		t.Fatalf("%s missing top-level next_action=%v", label, view)
	}
}

func auditEntries(h *mobileHandle) []any {
	h.t.Helper()
	return listField(h.mustGet("/api/audit"), "entries")
}

func hasAudit(entries []any, action, result, reason, corr string) bool {
	for _, item := range entries {
		m := item.(map[string]any)
		if str(m, "action") != action {
			continue
		}
		if result != "" && str(m, "result") != result {
			continue
		}
		if reason != "" && str(m, "reason_code") != reason {
			continue
		}
		if corr != "" && str(m, "correlation_id") != corr {
			continue
		}
		if str(m, "actor") == "" || num(m, "at") <= 0 {
			continue
		}
		return true
	}
	return false
}

func TestMobileCompanionApprovalErrorsAndUnconfirmed(t *testing.T) {
	b := newMobileBase(t, "Approval Home")
	node := b.startNode("approval", withDirect)
	expireNode := b.startNode("expiry", withDirect, withExtraArgs("--approval-ttl", "250ms"))
	h := b.startMobile("approvalphone", "--confirm-timeout", "250ms")
	b.pairMobile(h, "owner", domain.NodeScope{All: true})
	waitNodeOnline(t, h, node.nodeID)
	waitNodeOnline(t, h, expireNode.nodeID)

	// stale_epoch: explicit old epoch is rejected by the node; no approval
	// transition is shown and the pending approval remains pending.
	s1, _ := node.startCodexSession("fake-file", "")
	a1 := node.promptAndWaitApproval(s1, "stale epoch scenario")
	fresh1 := node.getSession(s1)
	// Epoch 0 in preconditions means "unchecked" in the frozen command
	// contract, so use a non-zero mismatched epoch to exercise stale_epoch.
	staleEpoch := fresh1.epoch + 7
	if fresh1.epoch > 1 {
		staleEpoch = fresh1.epoch - 1
	}
	if staleEpoch == 0 {
		staleEpoch = 1
	}
	body := approvalBody(node.nodeID, s1, a1, "approve", fresh1)
	body["epoch"] = staleEpoch
	staleView := h.mustPost("/api/approvals", body)
	assertFailedView(t, "stale_epoch", staleView, domain.CodeStaleEpoch)
	if str(objField(objField(staleView, "error"), "next_action"), "target") != "/api/refresh" {
		t.Fatalf("stale_epoch next action=%v", staleView["error"])
	}
	if got := approvalStatus(t, node, s1, a1); got != domain.ApprovalPending {
		t.Fatalf("stale_epoch changed approval status=%s", got)
	}
	if st, _, pending := node.snapshot(s1); st != domain.IncarnationWaitingApproval || pending != a1 {
		t.Fatalf("stale_epoch changed session state=%s pending=%s", st, pending)
	}

	// invalid_state: approval from one session cannot be resolved using another
	// session's identity/preconditions.
	sA, _ := node.startCodexSession("fake-file", "")
	aA := node.promptAndWaitApproval(sA, "mismatch approval")
	sB, _ := node.startCodexSession("fake-file", "")
	aB := node.promptAndWaitApproval(sB, "mismatch other session")
	freshB := node.getSession(sB)
	mismatchView := h.mustPost("/api/approvals", approvalBody(node.nodeID, sB, aA, "approve", freshB))
	assertFailedView(t, "invalid_state", mismatchView, domain.CodeInvalidState)
	if got := approvalStatus(t, node, sA, aA); got != domain.ApprovalPending {
		t.Fatalf("mismatched session resolved approval=%s", got)
	}
	if st, _, _ := node.snapshot(sA); st != domain.IncarnationWaitingApproval {
		t.Fatalf("mismatched session changed source session state=%s", st)
	}
	if got := approvalStatus(t, node, sB, aB); got != domain.ApprovalPending {
		t.Fatalf("mismatched session changed target approval=%s", got)
	}

	// approval_conflict: a prior owner denial wins; mobile approve does not
	// overwrite it or approve.
	sC, _ := node.startCodexSession("fake-file", "")
	aC := node.promptAndWaitApproval(sC, "conflict scenario")
	node.resolveApprovalOwned(sC, aC, "deny")
	node.waitSessionState(sC, domain.IncarnationWaitingInput)
	if got := approvalStatus(t, node, sC, aC); got != domain.ApprovalDenied {
		t.Fatalf("conflict setup status=%s", got)
	}
	freshC := node.getSession(sC)
	conflictView := h.mustPost("/api/approvals", approvalBody(node.nodeID, sC, aC, "approve", freshC))
	assertFailedView(t, "approval_conflict", conflictView, domain.CodeApprovalConflict)
	if got := approvalStatus(t, node, sC, aC); got != domain.ApprovalDenied {
		t.Fatalf("conflict changed approval status=%s", got)
	}
	if st, _, pending := node.snapshot(sC); st != domain.IncarnationWaitingInput || pending != "" {
		t.Fatalf("conflict changed session state=%s pending=%s", st, pending)
	}

	// approval_not_pending: pausing the session supersedes the pending request.
	sP, _ := node.startCodexSession("fake-file", "")
	aP := node.promptAndWaitApproval(sP, "not pending scenario")
	node.pauseOwned(sP)
	if got := approvalStatus(t, node, sP, aP); got != domain.ApprovalSuperseded {
		t.Fatalf("pause superseded status=%s", got)
	}
	freshP := node.getSession(sP)
	notPendingView := h.mustPost("/api/approvals", approvalBody(node.nodeID, sP, aP, "approve", freshP))
	assertFailedView(t, "approval_not_pending", notPendingView, domain.CodeApprovalNotPending)
	if got := approvalStatus(t, node, sP, aP); got != domain.ApprovalSuperseded {
		t.Fatalf("not_pending changed approval status=%s", got)
	}
	if st, _, pending := node.snapshot(sP); st != domain.IncarnationPaused || pending != "" {
		t.Fatalf("not_pending changed session state=%s pending=%s", st, pending)
	}

	// approval_expired: node expires the pending request; mobile shows
	// approval_expired and never transitions to approved.
	sE, _ := expireNode.startCodexSession("fake-file", "")
	aE := expireNode.promptAndWaitApproval(sE, "expired scenario")
	waitFor(t, 5*time.Second, "node expires approval", func() (bool, error) {
		st, _, _ := expireNode.snapshot(sE)
		return approvalStatus(t, expireNode, sE, aE) == domain.ApprovalExpired && st == domain.IncarnationWaitingInput, nil
	})
	freshE := expireNode.getSession(sE)
	if freshE == nil || freshE.state != domain.IncarnationWaitingInput {
		t.Fatalf("expired session fresh state=%v", freshE)
	}
	expiredView := h.mustPost("/api/approvals", approvalBody(expireNode.nodeID, sE, aE, "approve", freshE))
	assertFailedView(t, "approval_expired", expiredView, domain.CodeApprovalExpired)
	if got := approvalStatus(t, expireNode, sE, aE); got != domain.ApprovalExpired {
		t.Fatalf("approval_expired changed status=%s", got)
	}
	if st, _, pending := expireNode.snapshot(sE); st != domain.IncarnationWaitingInput || pending != "" {
		t.Fatalf("approval_expired changed session state=%s pending=%s", st, pending)
	}

	// Unconfirmed: submit while node is reachable stays awaiting_confirmation;
	// after node stop, reconcile reports approval_unconfirmed by command_id and
	// never approved.
	sT, _ := node.startCodexSession("fake-file", "")
	aT := node.promptAndWaitApproval(sT, "timeout scenario")
	sU, _ := node.startCodexSession("fake-file", "")
	aU := node.promptAndWaitApproval(sU, "offline submit scenario")
	waitFor(t, 8*time.Second, "pending approvals visible", func() (bool, error) {
		status, obj, _ := h.post("/api/refresh", nil)
		if status != http.StatusOK {
			return false, nil
		}
		nv := findMap(listField(obj, "nodes"), "node_id", node.nodeID)
		return nv != nil && findMap(listField(nv, "approvals"), "approval_id", aT) != nil &&
			findMap(listField(nv, "approvals"), "approval_id", aU) != nil, nil
	})
	submitted := h.mustPost("/api/approvals", map[string]any{"approval_id": aT, "decision": "approve"})
	cmd1 := str(submitted, "command_id")
	if cmd1 == "" || str(submitted, "state") != "awaiting_confirmation" || str(submitted, "display_state") != "已发送，等待确认" {
		t.Fatalf("awaiting confirmation view=%v", submitted)
	}
	if strings.Contains(formatJSON(submitted), "已批准") {
		t.Fatalf("submitted approval prematurely approved=%v", submitted)
	}
	node.proc.stop(false)
	time.Sleep(350 * time.Millisecond)
	unconfirmed := h.mustPost("/api/approvals/"+cmd1+"/reconcile", nil)
	if str(unconfirmed, "state") != "unconfirmed" || str(unconfirmed, "display_state") != "已发送，等待确认" ||
		str(unconfirmed, "reason_code") != "approval_unconfirmed" {
		t.Fatalf("unconfirmed reconcile=%v", unconfirmed)
	}
	if strings.Contains(formatJSON(unconfirmed), "已批准") {
		t.Fatalf("unconfirmed reconcile displayed approved=%v", unconfirmed)
	}
	uerr := objField(unconfirmed, "error")
	if uerr == nil || str(uerr, "code") != "approval_unconfirmed" || str(uerr, "description") == "" {
		t.Fatalf("unconfirmed error=%v", unconfirmed)
	}
	una := objField(uerr, "next_action")
	if una == nil || str(una, "kind") != "reconcile" || str(una, "target") != "/api/approvals/"+cmd1+"/reconcile" {
		t.Fatalf("unconfirmed next_action=%v", una)
	}
	gotView := h.mustGet("/api/approvals/" + cmd1)
	if str(gotView, "state") != "unconfirmed" || str(gotView, "display_state") != "已发送，等待确认" ||
		str(objField(gotView, "error"), "code") != "approval_unconfirmed" {
		t.Fatalf("GET unconfirmed command=%v", gotView)
	}

	// Submit another approval while the node is offline/unreachable: the view
	// stays unconfirmed and points at its own command query.
	offlineView := h.mustPost("/api/approvals", map[string]any{"approval_id": aU, "decision": "deny"})
	cmd2 := str(offlineView, "command_id")
	if cmd2 == "" || str(offlineView, "state") != "unconfirmed" || str(offlineView, "display_state") != "已发送，等待确认" ||
		str(offlineView, "reason_code") != "approval_unconfirmed" {
		t.Fatalf("offline submit view=%v", offlineView)
	}
	if strings.Contains(formatJSON(offlineView), "已批准") {
		t.Fatalf("offline submit displayed approved=%v", offlineView)
	}
	ona := objField(objField(offlineView, "error"), "next_action")
	if ona == nil || str(ona, "target") != "/api/approvals/"+cmd2+"/reconcile" {
		t.Fatalf("offline submit next_action=%v", offlineView["error"])
	}
	// Idempotent query by command_id remains consistent.
	again := h.mustGet("/api/approvals/" + cmd2)
	if str(again, "command_id") != cmd2 || str(again, "state") != "unconfirmed" || str(again, "display_state") != "已发送，等待确认" {
		t.Fatalf("offline command query=%v", again)
	}
	online := h.mustGet("/api/overview")
	if str(online, "freshness") == "" {
		t.Fatalf("overview missing freshness=%v", online)
	}

	// Audit records each stable failure/unconfirmed with reason and command
	// correlation, and never records approved for failed commands.
	entries := auditEntries(h)
	for _, view := range []map[string]any{staleView, mismatchView, conflictView, notPendingView, expiredView} {
		cmdID := str(view, "command_id")
		if !hasAudit(entries, "approval_failed", "failed", str(view, "reason_code"), cmdID) {
			t.Fatalf("audit missing approval_failed for %v:\n%s", view, formatJSON(entries))
		}
	}
	for _, cmdID := range []string{str(staleView, "command_id"), str(mismatchView, "command_id"), str(conflictView, "command_id"), str(notPendingView, "command_id"), str(expiredView, "command_id")} {
		if hasAudit(entries, "approval_confirmed", "", "", cmdID) {
			t.Fatalf("audit unexpectedly confirmed failed command %s", cmdID)
		}
	}
	if !hasAudit(entries, "approval_unconfirmed", "unconfirmed", "approval_unconfirmed", cmd1) {
		t.Fatalf("audit missing unconfirmed after reconcile:\n%s", formatJSON(entries))
	}
	if !hasAudit(entries, "approval_unconfirmed", "unconfirmed", "approval_unconfirmed", cmd2) {
		t.Fatalf("audit missing offline unconfirmed:\n%s", formatJSON(entries))
	}
}
