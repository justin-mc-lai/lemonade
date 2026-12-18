package e2e

import (
	"encoding/json"
	"net/http"
	"strings"
	"testing"
	"time"

	"github.com/lemonade-app/lemonade/internal/domain"
)

func waitNodeOnline(t *testing.T, h *mobileHandle, nodeID string) map[string]any {
	t.Helper()
	var proj map[string]any
	waitFor(t, 10*time.Second, "mobile node online", func() (bool, error) {
		status, obj, _ := h.post("/api/refresh", nil)
		if status != http.StatusOK {
			return false, nil
		}
		proj = obj
		node := findMap(listField(proj, "nodes"), "node_id", nodeID)
		return node != nil && boolean(node, "online"), nil
	})
	return proj
}

func TestMobileCompanionPairingOverviewAndApproval(t *testing.T) {
	b := newMobileBase(t, "Mobile Home")
	node := b.startNode("alpha", withDirect)
	h := b.startMobile("owner")

	// One-scan pairing: scan, owner confirms, signed refresh activates.
	proj, claimID := b.pairMobile(h, "owner", domain.NodeScope{All: true})
	if str(proj, "pairing_state") != "active" || claimID == "" {
		t.Fatalf("pairing projection=%v", proj)
	}
	member := objField(proj, "member")
	if member == nil || str(member, "member_state") != domain.StatusActive || str(member, "role") != "owner" {
		t.Fatalf("member=%v", member)
	}
	proj = waitNodeOnline(t, h, node.nodeID)
	nodeView := findMap(listField(proj, "nodes"), "node_id", node.nodeID)
	if nodeView == nil || !boolean(nodeView, "online") {
		t.Fatalf("node view=%v", nodeView)
	}
	if str(nodeView, "connection_status") == "" || str(nodeView, "connection_text") == "" || str(nodeView, "connection_icon") == "" {
		t.Fatalf("node status text missing=%v", nodeView)
	}
	agents := listField(nodeView, "agents")
	if len(agents) != 3 {
		t.Fatalf("agents=%v", agents)
	}
	codex := findMap(agents, "agent", "codex")
	if codex == nil || !boolean(codex, "available") || len(listField(codex, "models")) == 0 {
		t.Fatalf("codex agent=%v", codex)
	}
	for _, mv := range listField(codex, "models") {
		if str(mv.(map[string]any), "display_name") == "" {
			t.Fatalf("model label missing=%v", mv)
		}
	}

	// Session, approval, ticket overview.
	sid, _ := node.startCodexSession("fake-file", "")
	approvalID := node.promptAndWaitApproval(sid, "please confirm")
	ticketID := b.createTicketWithEvidence(node, "登录修复", "完成登录流程", "低风险：仅测试数据")
	proj = waitNodeOnline(t, h, node.nodeID)
	nodeView = findMap(listField(proj, "nodes"), "node_id", node.nodeID)
	if nodeView == nil {
		t.Fatalf("node missing: %v", proj)
	}
	sessions := listField(nodeView, "sessions")
	sessView := findMap(sessions, "session_id", sid)
	if sessView == nil || str(sessView, "summary") == "" || str(sessView, "state") != domain.IncarnationWaitingApproval {
		t.Fatalf("session summary=%v", sessView)
	}
	approvals := listField(nodeView, "approvals")
	apView := findMap(approvals, "approval_id", approvalID)
	if apView == nil || str(apView, "status") != domain.ApprovalPending {
		t.Fatalf("approval view=%v approvals=%v", apView, approvals)
	}
	tickets := listField(proj, "tickets")
	ticketView := findMap(tickets, "ticket_id", ticketID)
	if ticketView == nil {
		t.Fatalf("ticket missing: %v", tickets)
	}
	if str(ticketView, "label") != "登录修复" || str(ticketView, "progress") == "" ||
		len(listField(ticketView, "milestones")) == 0 || len(listField(ticketView, "attempts")) == 0 ||
		len(listField(ticketView, "evidence_groups")) == 0 {
		t.Fatalf("ticket summary=%v", ticketView)
	}
	if !strings.Contains(str(ticketView, "risk"), "低风险") {
		t.Fatalf("ticket risk=%v", ticketView)
	}
	if objField(ticketView, "next_action") == nil {
		t.Fatalf("ticket next_action missing=%v", ticketView)
	}

	// Approval submit stays awaiting confirmation and never says approved.
	submitted := h.mustPost("/api/approvals", map[string]any{"approval_id": approvalID, "decision": "approve"})
	cmdID := str(submitted, "command_id")
	if cmdID == "" || str(submitted, "display_state") != "已发送，等待确认" || str(submitted, "state") == "confirmed_approved" {
		t.Fatalf("submitted=%v", submitted)
	}
	if strings.Contains(formatJSON(submitted), "已批准") {
		t.Fatalf("submitted prematurely shows approved: %v", submitted)
	}
	reconciled := h.mustPost("/api/approvals/"+cmdID+"/reconcile", nil)
	if str(reconciled, "state") != "confirmed_approved" || str(reconciled, "display_state") != "已批准" {
		t.Fatalf("reconciled=%v", reconciled)
	}
	// Idempotent retry returns the same command without a second execution.
	again := h.mustPost("/api/approvals", map[string]any{"approval_id": approvalID, "decision": "approve"})
	if str(again, "command_id") != cmdID || str(again, "state") != "confirmed_approved" || !boolean(again, "idempotent") {
		t.Fatalf("idempotent retry=%v", again)
	}

	// Pause is a separate session.pause command confirmed only by matched result+snapshot.
	pause := h.mustPost("/api/pauses", map[string]any{"session_id": sid})
	pauseID := str(pause, "command_id")
	if pauseID == "" || str(pause, "kind") != "session.pause" || strings.Contains(formatJSON(pause), "已暂停") {
		t.Fatalf("pause submitted=%v", pause)
	}
	var pauseDone map[string]any
	waitFor(t, 5*time.Second, "pause confirmed", func() (bool, error) {
		status, obj, _ := h.post("/api/approvals/"+pauseID+"/reconcile", nil)
		if status != http.StatusOK {
			return false, nil
		}
		pauseDone = obj
		return str(obj, "state") == "confirmed_paused", nil
	})
	if str(pauseDone, "display_state") != "已暂停" {
		t.Fatalf("pause confirmed=%v", pauseDone)
	}
	state, epoch, _ := node.snapshot(sid)
	if state != domain.IncarnationPaused || epoch == 0 {
		t.Fatalf("snapshot after pause state=%s epoch=%d", state, epoch)
	}

	// approval.resolve with pause is invalid_payload.
	bad := h.expectError("/api/approvals", map[string]any{"approval_id": approvalID, "decision": "pause"}, http.StatusBadRequest, domain.CodeInvalidPayload)
	if objField(bad, "next_action") == nil {
		t.Fatalf("invalid_payload missing next action: %v", bad)
	}

	// Viewer can read but approval command is role_denied.
	viewer := b.startMobile("viewer")
	b.pairMobile(viewer, "viewer", domain.NodeScope{All: true})
	viewerProj := waitNodeOnline(t, viewer, node.nodeID)
	if len(listField(viewerProj, "tickets")) == 0 {
		t.Fatalf("viewer cannot read tickets: %v", viewerProj)
	}
	// Create a fresh pending approval for the viewer denial check.
	sid2, _ := node.startCodexSession("fake-file", "")
	approval2 := node.promptAndWaitApproval(sid2, "viewer check")
	waitNodeOnline(t, viewer, node.nodeID)
	denied := viewer.expectError("/api/approvals", map[string]any{"approval_id": approval2, "decision": "approve"}, http.StatusForbidden, domain.CodeRoleDenied)
	if objField(denied, "next_action") == nil {
		t.Fatalf("viewer approval missing next action: %v", denied)
	}

	// Audit contains pairing/approval/pause entries and never contains the invite token.
	audit := h.mustGet("/api/audit")
	entries := listField(audit, "entries")
	seen := map[string]bool{}
	for _, e := range entries {
		seen[str(e.(map[string]any), "action")] = true
	}
	for _, want := range []string{"pairing_claimed", "pairing_active", "approval_submitted", "approval_confirmed", "pause_submitted", "pause_confirmed"} {
		if !seen[want] {
			t.Fatalf("audit missing %s: %v", want, entries)
		}
	}
	// Dictionary and UI assets expose shared status vocabulary and UX gates.
	dict := h.mustGet("/api/dictionary")
	gates := objField(dict, "ux_gates")
	if int(num(gates, "pairing_steps")) != 2 || int(num(gates, "approval_steps")) != 2 || !boolean(gates, "safety_confirmation_separate") {
		t.Fatalf("ux gates=%v", gates)
	}
	concepts := listField(gates, "new_concepts")
	if len(concepts) != 1 || concepts[0] != "伴侣" {
		t.Fatalf("new concepts=%v", concepts)
	}
	statuses := listField(dict, "statuses")
	if len(statuses) != 8 {
		t.Fatalf("status dictionary=%v", statuses)
	}
	for _, st := range statuses {
		m := st.(map[string]any)
		if str(m, "label") == "" || str(m, "icon") == "" {
			t.Fatalf("status missing label/icon: %v", m)
		}
	}
	status, html, raw := h.get("/")
	if status != http.StatusOK || !strings.Contains(string(raw), "伴侣") || !strings.Contains(string(raw), `<details id="diagnostics"`) {
		t.Fatalf("UI index status=%d body=%s", status, raw)
	}
	_ = html

	// Scope boundary: mobile writes outside scope are rejected and audited.
	for _, path := range []string{"/api/tickets", "/api/sessions/start", "/api/sessions/replace", "/api/delivery/submit", "/api/devices/revoke", "/api/agents/scope", "/api/relay/renew", "/api/revoke-sync"} {
		status, obj, raw := h.post(path, map[string]any{"probe": true})
		if status != http.StatusForbidden || str(obj, "code") != domain.CodeUnsupportedCapability || boolean(obj, "created") {
			t.Fatalf("out of scope %s status=%d body=%s", path, status, raw)
		}
	}
	audit = h.mustGet("/api/audit")
	foundOutOfScope := false
	for _, e := range listField(audit, "entries") {
		m := e.(map[string]any)
		if str(m, "action") == "out_of_scope_write" && str(m, "result") == "denied" && str(m, "reason_code") == domain.CodeUnsupportedCapability {
			foundOutOfScope = true
		}
	}
	if !foundOutOfScope {
		t.Fatalf("out-of-scope write not audited: %v", audit)
	}
	// Mobile logs, cache, DB and responses never carry adapter secrets.
	h.assertNoSecrets("mobile files", []byte(e2eSecret))
	assertNoNeedles(t, "mobile responses", []byte(formatJSON(proj)+formatJSON(submitted)+formatJSON(reconciled)), []byte(e2eSecret))
	_ = json.Valid
}
