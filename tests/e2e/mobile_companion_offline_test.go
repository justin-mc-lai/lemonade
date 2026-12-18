package e2e

import (
	"net/http"
	"path/filepath"
	"testing"
	"time"

	"github.com/lemonade-app/lemonade/internal/domain"
)

func TestMobileCompanionOfflineDegradationReconnectAndPendingClaim(t *testing.T) {
	b := newMobileBase(t, "Offline Home")
	node := b.startNode("offnode", withDirect)
	h := b.startMobile("offphone")
	b.pairMobile(h, "owner", domain.NodeScope{All: true})
	waitNodeOnline(t, h, node.nodeID)

	ticketID := b.createTicketWithEvidence(node, "离线前工单", "保留进度", "低风险：离线场景")
	sidPre, _ := node.startCodexSession("fake-file", "")
	aidPre := node.promptAndWaitApproval(sidPre, "离线前等待的请求")

	// An invite pending offline scan is issued while control is online. The
	// unpaired phone has no Space metadata yet.
	tokenPending, _, _ := b.issueInvite("owner", domain.NodeScope{All: true}, 10*time.Minute)
	h2 := b.startMobile("pendingphone")
	if pv := h2.mustGet("/api/pairing"); str(pv, "state") != "unpaired" {
		t.Fatalf("new phone pairing state=%v", pv)
	}

	var onlineProj map[string]any
	waitFor(t, 12*time.Second, "online projection complete", func() (bool, error) {
		status, obj, _ := h.post("/api/refresh", nil)
		if status != http.StatusOK {
			return false, nil
		}
		onlineProj = obj
		nv := findMap(listField(obj, "nodes"), "node_id", node.nodeID)
		return str(obj, "freshness") == "fresh" && str(obj, "control_plane_status") == "online" &&
			nv != nil && boolean(nv, "online") &&
			findMap(listField(obj, "tickets"), "ticket_id", ticketID) != nil &&
			findMap(listField(nv, "approvals"), "approval_id", aidPre) != nil, nil
	})
	lastSync := num(onlineProj, "last_sync_at")
	ticketBefore := findMap(listField(onlineProj, "tickets"), "ticket_id", ticketID)
	ticketStateBefore := str(ticketBefore, "state")
	if lastSync <= 0 || ticketStateBefore == "" {
		t.Fatalf("online baseline incomplete: %v", onlineProj)
	}

	b.stopControl()

	// Local node sessions and direct reads continue while the control plane is
	// offline. The projection stays last-known and stale.
	sidOffline, _ := node.startCodexSession("fake-file", "")
	aidOffline := node.promptAndWaitApproval(sidOffline, "控制面离线时的本地会话")
	var offlineProj map[string]any
	waitFor(t, 12*time.Second, "offline direct session visible", func() (bool, error) {
		status, obj, _ := h.post("/api/refresh", nil)
		if status != http.StatusOK {
			return false, nil
		}
		offlineProj = obj
		nv := findMap(listField(obj, "nodes"), "node_id", node.nodeID)
		return nv != nil && boolean(nv, "online") &&
			findMap(listField(nv, "sessions"), "session_id", sidOffline) != nil &&
			findMap(listField(nv, "approvals"), "approval_id", aidOffline) != nil, nil
	})
	if str(offlineProj, "freshness") != "stale" ||
		str(offlineProj, "control_plane_status") != "degraded_offline" {
		t.Fatalf("offline status=%v", offlineProj)
	}
	if got := num(offlineProj, "last_sync_at"); got != lastSync {
		t.Fatalf("offline last_sync_at=%v want=%v", got, lastSync)
	}
	pendingRefs := listField(offlineProj, "pending_refresh")
	if !containsString(pendingRefs, "tickets") || !containsString(pendingRefs, "nodes") {
		t.Fatalf("offline pending_refresh=%v", pendingRefs)
	}
	offlineNode := findMap(listField(offlineProj, "nodes"), "node_id", node.nodeID)
	if offlineNode == nil || str(offlineNode, "connection_status") != "direct_lan" ||
		str(offlineNode, "freshness") != "stale" ||
		str(offlineNode, "control_plane_status") != "degraded_offline" {
		t.Fatalf("offline node summary=%v", offlineNode)
	}
	offlineTicket := findMap(listField(offlineProj, "tickets"), "ticket_id", ticketID)
	if offlineTicket == nil || str(offlineTicket, "state") != ticketStateBefore {
		t.Fatalf("offline last-known ticket=%v want state=%s", offlineTicket, ticketStateBefore)
	}

	// Direct connect keeps working from the signed cache within the grace
	// window, marked stale/degraded rather than fresh.
	conn := h.mustPost("/api/connect", map[string]any{"node_id": node.nodeID})
	if str(conn, "kind") != "direct_lan" || str(conn, "control_plane_status") != "degraded_offline" ||
		str(conn, "freshness") != "stale" || str(conn, "user_text") != "局域网直连" {
		t.Fatalf("offline connect=%v", conn)
	}
	if diag := objField(conn, "diagnostics"); diag == nil || !boolean(diag, "redacted") {
		t.Fatalf("offline connect diagnostics=%v", conn)
	}

	// Global writes are paused with offline_write_paused while offline.
	for _, path := range []string{"/api/tickets", "/api/delivery/submit", "/api/revoke-sync", "/api/relay/renew", "/api/superbot/goals"} {
		status, obj, raw := h.post(path, map[string]any{"note": "离线暂停检查"})
		if status != http.StatusServiceUnavailable || str(obj, "code") != domain.CodeOfflineWritePaused ||
			boolean(obj, "created") || str(obj, "description") == "" || objField(obj, "next_action") == nil {
			t.Fatalf("offline global write %s status=%d body=%s", path, status, raw)
		}
	}

	// Local approval confirmation continues over the direct node path while
	// control is offline: submit then reconcile against the signed snapshot.
	freshOffline := node.getSession(sidOffline)
	if freshOffline == nil {
		t.Fatalf("offline session %s missing", sidOffline)
	}
	submitted := h.mustPost("/api/approvals", approvalBody(node.nodeID, sidOffline, aidOffline, "approve", freshOffline))
	cmdOffline := str(submitted, "command_id")
	if cmdOffline == "" || str(submitted, "state") != "awaiting_confirmation" ||
		str(submitted, "display_state") != "已发送，等待确认" {
		t.Fatalf("offline approval submit=%v", submitted)
	}
	reconciled := h.mustPost("/api/approvals/"+cmdOffline+"/reconcile", nil)
	if str(reconciled, "state") != "confirmed_approved" || str(reconciled, "display_state") != "已批准" {
		t.Fatalf("offline approval reconcile=%v", reconciled)
	}
	node.waitSessionState(sidOffline, domain.IncarnationWaitingInput)

	// A brand-new pairing is paused while the control plane is offline; the
	// claim is held and replayed once control returns.
	qrPending := mobileQRPayload(b.spaceID, b.authHex, tokenPending, "Mobile Home", "", nil)
	scanErr := h2.expectError("/api/pairing/scan", map[string]any{"payload": qrPending},
		http.StatusServiceUnavailable, domain.CodeOfflineWritePaused)
	if pv := h2.mustGet("/api/pairing"); str(pv, "state") != "unpaired" || str(pv, "claim_id") != "" {
		t.Fatalf("offline scan activated pairing=%v", pv)
	}
	if m := h2.mustGet("/api/member"); objField(m, "member") != nil {
		t.Fatalf("offline scan created member=%v", m)
	}
	assertNoNeedles(t, "offline scan response", []byte(formatJSON(scanErr)), []byte(tokenPending))

	// Control returns: replay the paused claim by its stable idempotency key
	// without directory verification, then wait for the owner's confirmation.
	b.restartControl()
	h2Reconnect := h2.mustPost("/api/reconnect", nil)
	if str(h2Reconnect, "state") != "confirming_owner" || int(num(h2Reconnect, "replayed")) != 1 ||
		boolean(h2Reconnect, "directory_verified") || !boolean(h2Reconnect, "pending_claim") {
		t.Fatalf("pending reconnect=%v", h2Reconnect)
	}
	if na := objField(h2Reconnect, "next_action"); na == nil || str(na, "target") != "/api/pairing" ||
		str(na, "label") == "" {
		t.Fatalf("pending reconnect next_action=%v", h2Reconnect["next_action"])
	}
	pairing := h2.mustGet("/api/pairing")
	if str(pairing, "state") != "confirming_owner" || str(pairing, "claim_id") == "" ||
		str(pairing, "space_id") != b.spaceID || str(pairing, "claim_state") != domain.ClaimPending ||
		str(pairing, "invite_state") != domain.InviteClaimed || int(num(pairing, "steps_required")) != 2 {
		t.Fatalf("pending pairing view=%v", pairing)
	}
	if boolean(pairing, "can_confirm") {
		t.Fatalf("non-owner pending phone can confirm own claim=%v", pairing)
	}
	// While pending owner confirmation, the read-only view stays confirming_owner
	// and exposes no nodes or tickets.
	pendingProj := h2.mustPost("/api/refresh", nil)
	if str(pendingProj, "pairing_state") != "confirming_owner" ||
		len(listField(pendingProj, "nodes")) != 0 || len(listField(pendingProj, "tickets")) != 0 {
		t.Fatalf("pending projection=%v", pendingProj)
	}

	claimID := str(pairing, "claim_id")
	b.approveClaim(claimID)
	var h2Proj map[string]any
	waitFor(t, 15*time.Second, "pending phone active with node and ticket", func() (bool, error) {
		status, obj, _ := h2.post("/api/refresh", nil)
		if status != http.StatusOK {
			return false, nil
		}
		h2Proj = obj
		nv := findMap(listField(obj, "nodes"), "node_id", node.nodeID)
		return str(obj, "pairing_state") == "active" && str(obj, "freshness") == "fresh" &&
			str(obj, "control_plane_status") == "online" &&
			nv != nil && boolean(nv, "online") &&
			findMap(listField(obj, "tickets"), "ticket_id", ticketID) != nil, nil
	})
	member := objField(h2Proj, "member")
	if member == nil || str(member, "member_state") != domain.StatusActive || str(member, "role") != string(domain.RoleOwner) {
		t.Fatalf("pending phone member=%v", member)
	}

	// The previously paired phone reconnects through the verified signed
	// directory and returns to fresh/online state.
	hReconnect := h.mustPost("/api/reconnect", nil)
	if str(hReconnect, "state") != "online" || num(hReconnect, "directory_seq") <= 0 ||
		num(hReconnect, "auth_version") <= 0 {
		t.Fatalf("paired reconnect=%v", hReconnect)
	}
	hProj := h.mustPost("/api/refresh", nil)
	hNode := findMap(listField(hProj, "nodes"), "node_id", node.nodeID)
	if str(hProj, "freshness") != "fresh" || str(hProj, "control_plane_status") != "online" ||
		hNode == nil || !boolean(hNode, "online") ||
		findMap(listField(hProj, "tickets"), "ticket_id", ticketID) == nil {
		t.Fatalf("paired reconnected projection=%v", hProj)
	}

	// Repeated reconnects are idempotent: no duplicate devices, claims,
	// tickets or attempts are created.
	cdb := openReadOnly(t, filepath.Join(b.tmp, "control", "control.db"))
	counts := func() [5]int {
		return [5]int{
			queryInt(t, cdb, `SELECT COUNT(*) FROM devices`),
			queryInt(t, cdb, `SELECT COUNT(*) FROM invite_claims`),
			queryInt(t, cdb, `SELECT COUNT(*) FROM delivery_tickets`),
			queryInt(t, cdb, `SELECT COUNT(*) FROM delivery_attempts`),
			queryInt(t, cdb, `SELECT COUNT(*) FROM delivery_bundles`),
		}
	}
	beforeCounts := counts()
	for i := 0; i < 3; i++ {
		if r := h.mustPost("/api/reconnect", nil); str(r, "state") != "online" || int(num(r, "replayed")) != 0 {
			t.Fatalf("repeat reconnect %d=%v", i, r)
		}
		if r := h2.mustPost("/api/reconnect", nil); str(r, "state") != "online" {
			t.Fatalf("repeat pending reconnect %d=%v", i, r)
		}
		h.mustPost("/api/refresh", nil)
		h2.mustPost("/api/refresh", nil)
	}
	if afterCounts := counts(); afterCounts != beforeCounts {
		t.Fatalf("repeated reconnect created duplicates before=%v after=%v", beforeCounts, afterCounts)
	}

	// Offline replay audits are present, and the invite token is not persisted
	// or echoed in mobile storage/logs, audits or control storage.
	h2Audit := h2.mustGet("/api/audit")
	entries := listField(h2Audit, "entries")
	if !hasAudit(entries, "pairing_scan", "paused", domain.CodeOfflineWritePaused, "") {
		t.Fatalf("offline scan not audited paused: %v", h2Audit)
	}
	if !hasAudit(entries, "pairing_claimed", "success", "", "") ||
		!hasAudit(entries, "pairing_replayed", "success", "", "") {
		t.Fatalf("pending claim replay not audited: %v", h2Audit)
	}
	hAudit := h.mustGet("/api/audit")
	if !hasAudit(listField(hAudit, "entries"), "out_of_scope_write", "denied", domain.CodeOfflineWritePaused, "") {
		t.Fatalf("offline global write not audited paused: %v", hAudit)
	}
	scanFiles(t, "offline mobile files token", append(h.dataDirFiles(), h2.dataDirFiles()...), []byte(tokenPending))
	assertNoNeedles(t, "offline mobile responses token",
		[]byte(formatJSON(h2Audit)+formatJSON(h2.mustGet("/api/pairing"))+formatJSON(h2.mustGet("/api/overview"))+formatJSON(hAudit)),
		[]byte(tokenPending))
	scanFiles(t, "offline control files token", scanDirFiles(t, filepath.Join(b.tmp, "control")), []byte(tokenPending))
}

func TestMobileCompanionOfflineGracePersistsAcrossRestart(t *testing.T) {
	b := newMobileBase(t, "Restart Grace Home")
	node := b.startNode("restartnode", withDirect)
	h := b.startMobile("restartphone1", "--offline-grace", "1s")
	b.pairMobile(h, "owner", domain.NodeScope{All: true})
	waitNodeOnline(t, h, node.nodeID)
	ticketID := b.createTicketWithEvidence(node, "重启宽限工单", "完成重启检查", "低风险：重启")
	waitFor(t, 12*time.Second, "restart grace baseline", func() (bool, error) {
		status, obj, _ := h.post("/api/refresh", nil)
		if status != http.StatusOK {
			return false, nil
		}
		return str(obj, "freshness") == "fresh" &&
			findMap(listField(obj, "tickets"), "ticket_id", ticketID) != nil, nil
	})
	h.proc.stop(true)
	b.stopControl()
	time.Sleep(1300 * time.Millisecond)

	// Restarting after the persisted offline grace window must not reset the
	// grace clock or present last-known content as fresh.
	h2 := startMobile(t, b.tmp, "restartphone2", h.dataDir, b.ctrlSock, "--offline-grace", "1s")
	ov := h2.mustGet("/api/overview")
	if str(ov, "freshness") != "offline" || str(ov, "control_plane_status") != "degraded_offline" ||
		str(ov, "error_code") != domain.CodeCredentialExpired ||
		str(ov, "error_label") != "访问已过期" || str(ov, "error_icon") == "" || str(ov, "error_status") == "" ||
		len(listField(ov, "nodes")) != 0 || len(listField(ov, "tickets")) != 0 ||
		str(ov, "pairing_state") != "revoked" {
		t.Fatalf("restart expired overview=%v", ov)
	}
	if na := objField(ov, "next_action"); na == nil || str(na, "target") == "" || str(na, "label") == "" {
		t.Fatalf("restart expired next_action=%v", ov["next_action"])
	}
	pv := h2.mustGet("/api/pairing")
	if str(pv, "state") != "revoked" || objField(pv, "next_action") == nil {
		t.Fatalf("restart expired pairing view=%v", pv)
	}
	h2.expectError("/api/refresh", nil, http.StatusForbidden, domain.CodeCredentialExpired)
	h2.expectError("/api/connect", map[string]any{"node_id": node.nodeID}, http.StatusForbidden, domain.CodeCredentialExpired)
	h2.expectError("/api/approvals", map[string]any{"approval_id": "apr_expired", "decision": "approve"},
		http.StatusForbidden, domain.CodeCredentialExpired)

	// Once the control plane is reachable again a verified refresh recovers the
	// active membership and fresh projection.
	b.restartControl()
	if r := h2.mustPost("/api/reconnect", nil); str(r, "state") != "online" {
		t.Fatalf("restart recovery reconnect=%v", r)
	}
	recovered := h2.mustPost("/api/refresh", nil)
	if str(recovered, "freshness") != "fresh" || str(recovered, "pairing_state") != "active" ||
		str(recovered, "control_plane_status") != "online" ||
		findMap(listField(recovered, "tickets"), "ticket_id", ticketID) == nil {
		t.Fatalf("restart recovery projection=%v", recovered)
	}
	if pv := h2.mustGet("/api/pairing"); str(pv, "state") != "active" {
		t.Fatalf("restart recovery pairing view=%v", pv)
	}
}

func containsString(list []any, want string) bool {
	for _, item := range list {
		if s, ok := item.(string); ok && s == want {
			return true
		}
	}
	return false
}

func TestMobileCompanionOfflineGraceExpiresFailClosed(t *testing.T) {
	b := newMobileBase(t, "Grace Home")
	node := b.startNode("gracenode", withDirect)
	h := b.startMobile("gracephone", "--offline-grace", "1s")
	b.pairMobile(h, "owner", domain.NodeScope{All: true})
	waitNodeOnline(t, h, node.nodeID)
	ticketID := b.createTicketWithEvidence(node, "离线宽限工单", "完成检查", "低风险：宽限")
	waitFor(t, 12*time.Second, "grace baseline visible", func() (bool, error) {
		status, obj, _ := h.post("/api/refresh", nil)
		if status != http.StatusOK {
			return false, nil
		}
		return str(obj, "freshness") == "fresh" &&
			findMap(listField(obj, "tickets"), "ticket_id", ticketID) != nil, nil
	})

	b.stopControl()
	// Inside the grace window, cached direct reads/connects still work and are
	// marked stale/degraded.
	within := h.mustPost("/api/refresh", nil)
	if str(within, "freshness") != "stale" ||
		str(within, "control_plane_status") != "degraded_offline" ||
		len(listField(within, "nodes")) == 0 || len(listField(within, "tickets")) == 0 {
		t.Fatalf("within grace projection=%v", within)
	}
	if conn := h.mustPost("/api/connect", map[string]any{"node_id": node.nodeID}); str(conn, "kind") != "direct_lan" {
		t.Fatalf("within grace connect=%v", conn)
	}

	time.Sleep(1300 * time.Millisecond)
	// Offline grace expiry fails closed: reads, connects and commands are
	// rejected with credential_expired and visible content is cleared.
	refreshErr := h.expectError("/api/refresh", nil, http.StatusForbidden, domain.CodeCredentialExpired)
	ev := objField(refreshErr, "next_action")
	if ev == nil || str(objField(refreshErr, "error"), "code") != domain.CodeCredentialExpired {
		t.Fatalf("expired refresh error=%v", refreshErr)
	}
	if na := objField(refreshErr, "next_action"); na == nil || str(na, "label") == "" || str(na, "target") == "" {
		t.Fatalf("expired refresh next_action=%v", refreshErr["next_action"])
	}
	ov := h.mustGet("/api/overview")
	if str(ov, "freshness") != "offline" || str(ov, "control_plane_status") != "degraded_offline" ||
		str(ov, "error_code") != domain.CodeCredentialExpired ||
		str(ov, "error_label") != "访问已过期" || str(ov, "error_icon") == "" || str(ov, "error_status") == "" ||
		len(listField(ov, "nodes")) != 0 || len(listField(ov, "tickets")) != 0 {
		t.Fatalf("expired overview=%v", ov)
	}
	if na := objField(ov, "next_action"); na == nil || str(na, "target") == "" || str(na, "label") == "" {
		t.Fatalf("expired overview next_action=%v", ov["next_action"])
	}
	connErr := h.expectError("/api/connect", map[string]any{"node_id": node.nodeID},
		http.StatusForbidden, domain.CodeCredentialExpired)
	if str(connErr, "description") == "" || objField(connErr, "next_action") == nil {
		t.Fatalf("expired connect error=%v", connErr)
	}
	approvalErr := h.expectError("/api/approvals", map[string]any{"approval_id": "apr_expired", "decision": "approve"},
		http.StatusForbidden, domain.CodeCredentialExpired)
	if str(approvalErr, "description") == "" || objField(approvalErr, "next_action") == nil {
		t.Fatalf("expired approval error=%v", approvalErr)
	}
}
