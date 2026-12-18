package e2e

import (
	"database/sql"
	"net/http"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/lemonade-app/lemonade/internal/domain"
)

func TestMobileCompanionUXAuditBoundariesAndAppendOnly(t *testing.T) {
	b := newMobileBase(t, "UX Home")
	node := b.startNode("uxnode", withDirect)
	h := b.startMobile("uxphone")

	const (
		promptSentinel = "UX_SESSION_BODY_SENTINEL_61ae"
		secretSentinel = "UX_SECRET_SENTINEL_42bd"
		pushLabel      = "UX_PUSH_LABEL_SENTINEL_25cf"
		pushHint       = "UX_PUSH_HINT_SENTINEL_78de"
		pushAction     = "UX_PUSH_ACTION_SENTINEL_33ab"
	)

	// Pairing uses exactly the two documented steps: scan/invite and owner
	// confirmation. The generated invite token must never leak into audit or
	// mobile storage.
	token, _, _ := b.issueInvite("owner", domain.NodeScope{All: true}, 10*time.Minute)
	qr := mobileQRPayload(b.spaceID, b.authHex, token, "Mobile Home", "", nil)
	scan := h.mustPost("/api/pairing/scan", map[string]any{"payload": qr})
	if str(scan, "state") != "confirming_owner" || int(num(scan, "steps_required")) != 2 || str(scan, "claim_id") == "" {
		t.Fatalf("UX pairing scan=%v", scan)
	}
	claimID := str(scan, "claim_id")
	b.approveClaim(claimID)
	proj := waitNodeOnline(t, h, node.nodeID)
	member := objField(proj, "member")
	if member == nil || str(member, "device_id") == "" {
		t.Fatalf("UX member missing: %v", proj)
	}
	deviceID := str(member, "device_id")

	// One manual approval through the shared two-step flow (view then decide).
	sid, _ := node.startCodexSession("fake-file", "")
	approvalID := node.promptAndWaitApproval(sid, promptSentinel)
	waitFor(t, 12*time.Second, "UX approval visible", func() (bool, error) {
		status, obj, _ := h.post("/api/refresh", nil)
		if status != http.StatusOK {
			return false, nil
		}
		proj = obj
		nv := findMap(listField(obj, "nodes"), "node_id", node.nodeID)
		return nv != nil && findMap(listField(nv, "approvals"), "approval_id", approvalID) != nil, nil
	})
	submitted := h.mustPost("/api/approvals", map[string]any{"approval_id": approvalID, "decision": "approve"})
	cmdID := str(submitted, "command_id")
	if cmdID == "" || str(submitted, "display_state") != "已发送，等待确认" {
		t.Fatalf("UX approval submit=%v", submitted)
	}
	reconciled := h.mustPost("/api/approvals/"+cmdID+"/reconcile", nil)
	if str(reconciled, "state") != "confirmed_approved" || str(reconciled, "display_state") != "已批准" {
		t.Fatalf("UX approval reconcile=%v", reconciled)
	}

	// Push delivery audit exists and stores only the whitelisted envelope
	// encrypted; an unknown event is ignored and audited.
	allowedPush := h.mustPost("/api/push", map[string]any{
		"event_id": "pevt_ux_allow", "event_type": "agent_blocked", "space_label": "Mobile Home",
		"object_kind": "agent", "object_label": pushLabel, "occurred_at": time.Now().UnixMilli(),
		"state_hint": pushHint, "next_action": pushAction,
	})
	if !boolean(allowedPush, "accepted") || boolean(allowedPush, "ignored") {
		t.Fatalf("UX allowed push=%v", allowedPush)
	}
	unknownPush := h.mustPost("/api/push", map[string]any{
		"event_id": "pevt_ux_unknown", "event_type": "ux_unknown_event", "space_label": "Mobile Home",
		"object_kind": "agent", "object_label": "忽略", "occurred_at": time.Now().UnixMilli(),
		"state_hint": "忽略", "next_action": "刷新",
	})
	if !boolean(unknownPush, "ignored") || str(unknownPush, "code") != "unknown_push_event" {
		t.Fatalf("UX unknown push=%v", unknownPush)
	}

	// Dictionary exposes shared state definitions, connection statuses and UX
	// gates; every status carries icon + label so color is never the only cue.
	dict := h.mustGet("/api/dictionary")
	wantStatuses := []string{"loading", "empty", "offline", "in_progress", "success", "failure", "stale", "unsupported"}
	statuses := listField(dict, "statuses")
	if len(statuses) != len(wantStatuses) {
		t.Fatalf("UX statuses=%v", statuses)
	}
	seenStatus := map[string]bool{}
	for _, item := range statuses {
		row := item.(map[string]any)
		st := str(row, "status")
		seenStatus[st] = true
		if str(row, "label") == "" || str(row, "icon") == "" || str(row, "meaning") == "" {
			t.Fatalf("UX status row incomplete: %v", row)
		}
	}
	for _, st := range wantStatuses {
		if !seenStatus[st] {
			t.Fatalf("UX status missing %s: %v", st, statuses)
		}
	}
	byValue := objField(dict, "status_by_value")
	if len(byValue) != len(wantStatuses) {
		t.Fatalf("UX status_by_value=%v", byValue)
	}
	for _, st := range wantStatuses {
		row := objField(byValue, st)
		if row == nil || str(row, "label") == "" || str(row, "icon") == "" {
			t.Fatalf("UX status_by_value[%s]=%v", st, row)
		}
	}
	groupValues := map[string][]string{
		"connections":   {"direct_lan", "tailscale", "relay", "offline", "unknown"},
		"control_plane": {"online", "degraded_offline", "reconnecting"},
		"freshness":     {"fresh", "stale", "offline"},
	}
	for group, wants := range groupValues {
		rows := listField(dict, group)
		if len(rows) != len(wants) {
			t.Fatalf("UX %s=%v", group, rows)
		}
		seen := map[string]bool{}
		for _, item := range rows {
			row := item.(map[string]any)
			seen[str(row, "value")] = true
			if str(row, "label") == "" || str(row, "icon") == "" {
				t.Fatalf("UX %s row incomplete: %v", group, row)
			}
		}
		for _, want := range wants {
			if !seen[want] {
				t.Fatalf("UX %s missing %s: %v", group, want, rows)
			}
		}
	}
	if shared := listField(dict, "shared_status_texts"); len(shared) < 11 {
		t.Fatalf("UX shared_status_texts=%v", shared)
	} else {
		for _, item := range shared {
			row := item.(map[string]any)
			if str(row, "label") == "" || str(row, "icon") == "" {
				t.Fatalf("UX shared status incomplete: %v", row)
			}
		}
	}
	ux := objField(dict, "ux_gates")
	if ux == nil || int(num(ux, "pairing_steps")) != 2 || int(num(ux, "approval_steps")) != 2 ||
		!boolean(ux, "safety_confirmation_separate") {
		t.Fatalf("UX gates=%v", ux)
	}
	concepts := listField(ux, "new_concepts")
	if len(concepts) != 1 || concepts[0] != "伴侣" {
		t.Fatalf("UX new_concepts=%v", concepts)
	}
	concept := objField(dict, "concept")
	if concept == nil || str(concept, "term") != "伴侣" ||
		!strings.Contains(str(concept, "explanation"), "伴侣") {
		t.Fatalf("UX concept=%v", concept)
	}

	// Live embedded UI assets: partner concept, two steps, collapsed redacted
	// diagnostics, icon+label status, and no internal terms or secret inputs.
	assets := map[string]string{}
	for _, path := range []string{"/", "/app.js", "/app.css"} {
		status, _, raw := h.get(path)
		if status != http.StatusOK || len(raw) == 0 {
			t.Fatalf("UX asset %s status=%d", path, status)
		}
		assets[path] = string(raw)
	}
	forbiddenTerms := []string{
		"协议", "租约", "票据", "worktree", "endpoint", "node_id", "ticket_id", "attempt_id",
		"mdns", "txt", "noise", "provider", "api key", "api_key", "模型密钥", "密钥",
		`type="password"`, `type='password'`, "<input", "password",
	}
	for path, body := range assets {
		lower := strings.ToLower(body)
		for _, term := range forbiddenTerms {
			if strings.Contains(lower, strings.ToLower(term)) {
				t.Fatalf("UX asset %s contains forbidden term %q", path, term)
			}
		}
	}
	htmlJS := assets["/"] + assets["/app.js"]
	for _, needle := range []string{
		"伴侣", "伴侣帮你随时查看和确认自己的机器正在做什么。", "第 1 步", "第 2 步",
		"扫描邀请", "确认配对", "批准", "拒绝", "连接详情 / 诊断",
	} {
		if !strings.Contains(htmlJS, needle) {
			t.Fatalf("UX assets missing %q", needle)
		}
	}
	if strings.Contains(htmlJS, "第 3 步") {
		t.Fatal("UX assets imply a third pairing step")
	}
	if !strings.Contains(assets["/"], `<details id="diagnostics">`) ||
		strings.Contains(assets["/"], `<details id="diagnostics" open`) {
		t.Fatal("UX diagnostics must be collapsed by default")
	}
	if !strings.Contains(assets["/app.js"], `status-icon`) ||
		!strings.Contains(assets["/app.js"], `status-label`) ||
		!strings.Contains(assets["/app.js"], `api("/api/dictionary")`) {
		t.Fatal("UX status must render icon+label from the shared dictionary")
	}
	if strings.Contains(htmlJS, "已批准") || !strings.Contains(assets["/app.js"], "cmd.display_state") {
		t.Fatal("UX must render the server display_state and never hardcode approved")
	}
	diag := h.mustGet("/api/diagnostics")
	if !boolean(diag, "redacted") {
		t.Fatalf("UX diagnostics not redacted: %v", diag)
	}
	assertNoNeedles(t, "UX diagnostics", []byte(formatJSON(diag)), []byte(node.directAddr), []byte(promptSentinel), []byte(secretSentinel))

	// Out-of-scope writes are refused without creating business objects or
	// changing authorization, and each denial is audited with a stable code.
	cdb := openReadOnly(t, filepath.Join(b.tmp, "control", "control.db"))
	controlState := func() map[string]int {
		return map[string]int{
			"devices":       queryInt(t, cdb, `SELECT COUNT(*) FROM devices`),
			"nodes":         queryInt(t, cdb, `SELECT COUNT(*) FROM nodes`),
			"invites":       queryInt(t, cdb, `SELECT COUNT(*) FROM invites`),
			"claims":        queryInt(t, cdb, `SELECT COUNT(*) FROM invite_claims`),
			"tickets":       queryInt(t, cdb, `SELECT COUNT(*) FROM delivery_tickets`),
			"attempts":      queryInt(t, cdb, `SELECT COUNT(*) FROM delivery_attempts`),
			"bundles":       queryInt(t, cdb, `SELECT COUNT(*) FROM delivery_bundles`),
			"decisions":     queryInt(t, cdb, `SELECT COUNT(*) FROM delivery_decisions`),
			"auth_version":  queryInt(t, cdb, `SELECT auth_version FROM spaces WHERE id=1`),
			"directory_seq": queryInt(t, cdb, `SELECT directory_seq FROM spaces WHERE id=1`),
		}
	}
	beforeControl := controlState()
	outOfScopePaths := []string{
		"/api/tickets", "/api/sessions/start", "/api/sessions/replace", "/api/delivery/submit",
		"/api/devices/revoke", "/api/agents/scope", "/api/relay/renew", "/api/revoke-sync",
		"/api/providers", "/api/providers/test", "/api/api-keys", "/api/model-keys",
		"/api/agent-credentials", "/api/credentials/test", "/api/model-secrets",
		"/api/superbot/goals", "/api/delegations", "/api/ssh/bootstrap", "/api/release", "/api/archive",
	}
	for _, path := range outOfScopePaths {
		status, obj, raw := h.post(path, map[string]any{
			"api_key": secretSentinel, "model_key": secretSentinel, "session_body": promptSentinel,
		})
		if status != http.StatusForbidden || str(obj, "code") != domain.CodeUnsupportedCapability ||
			boolean(obj, "created") || str(obj, "description") == "" || objField(obj, "next_action") == nil {
			t.Fatalf("UX out-of-scope %s status=%d body=%s", path, status, raw)
		}
		assertNoNeedles(t, "UX out-of-scope response "+path, raw, []byte(secretSentinel), []byte(promptSentinel))
	}
	afterControl := controlState()
	for k, v := range beforeControl {
		if afterControl[k] != v {
			t.Fatalf("UX out-of-scope write mutated control %s before=%d after=%d", k, v, afterControl[k])
		}
	}

	// Revocation is observed, audited, and closes all visibility/commands.
	revokeDeviceNow(t, b.ctrl, b.owner, b.spaceID, deviceID)
	revErr := h.expectErrorCode("/api/refresh", nil, domain.CodeMembershipRevoked)
	if str(revErr, "description") == "" || objField(revErr, "next_action") == nil {
		t.Fatalf("UX revoked error=%v", revErr)
	}
	rov := h.mustGet("/api/overview")
	if str(rov, "pairing_state") != "revoked" || len(listField(rov, "nodes")) != 0 ||
		len(listField(rov, "tickets")) != 0 {
		t.Fatalf("UX revoked overview=%v", rov)
	}

	audit := h.mustGet("/api/audit")
	entries := listField(audit, "entries")
	for _, item := range entries {
		m := item.(map[string]any)
		if str(m, "actor") == "" || num(m, "at") <= 0 || str(m, "action") == "" || str(m, "result") == "" {
			t.Fatalf("UX audit entry incomplete: %v", m)
		}
	}
	if !hasAudit(entries, "pairing_claimed", "success", "", "") {
		t.Fatalf("UX audit missing pairing_claimed: %v", audit)
	}
	if !hasAudit(entries, "pairing_active", "success", "", "") {
		t.Fatalf("UX audit missing pairing_active: %v", audit)
	}
	if !hasAudit(entries, "approval_submitted", "submitted", "", cmdID) {
		t.Fatalf("UX audit missing approval_submitted: %v", audit)
	}
	if !hasAudit(entries, "approval_confirmed", "confirmed_approved", "", cmdID) {
		t.Fatalf("UX audit missing approval_confirmed: %v", audit)
	}
	if !hasAudit(entries, "member_revoked", "observed", domain.CodeMembershipRevoked, "") {
		t.Fatalf("UX audit missing member_revoked: %v", audit)
	}
	if !hasAudit(entries, "unknown_push_event", "ignored", "unknown_push_event", "") {
		t.Fatalf("UX audit missing unknown_push_event: %v", audit)
	}
	delivered := false
	for _, item := range entries {
		m := item.(map[string]any)
		if str(m, "action") == "push_delivered" && str(m, "result") == "delivered" &&
			str(m, "target_id") == "pevt_ux_allow" {
			delivered = true
		}
	}
	if !delivered {
		t.Fatalf("UX audit missing push_delivered: %v", audit)
	}
	auditedTargets := map[string]bool{}
	for _, item := range entries {
		m := item.(map[string]any)
		if str(m, "action") == "out_of_scope_write" && str(m, "result") == "denied" &&
			str(m, "reason_code") == domain.CodeUnsupportedCapability {
			auditedTargets[str(m, "target_id")] = true
		}
	}
	for _, path := range outOfScopePaths {
		target := strings.TrimPrefix(path, "/api/")
		if !auditedTargets[target] {
			t.Fatalf("UX audit missing out_of_scope_write %s: %v", target, audit)
		}
	}

	needles := [][]byte{
		[]byte(token), []byte(promptSentinel), []byte(secretSentinel),
		[]byte(pushLabel), []byte(pushHint), []byte(pushAction), []byte(e2eSecret),
	}
	auditRaw := []byte(formatJSON(audit) + formatJSON(h.mustGet("/api/overview")) + formatJSON(dict) + formatJSON(diag))
	assertNoNeedles(t, "UX audit/responses secrets", auditRaw, needles...)
	scanFiles(t, "UX mobile files secrets", h.dataDirFiles(), needles...)
	assertNoNeedles(t, "UX mobile log secrets", []byte(mobileLog(h)), needles...)

	// Append-only mobile audit rejects direct UPDATE/DELETE and preserves rows.
	dbPath := filepath.Join(h.dataDir, "mobile.db")
	rw, err := sql.Open("sqlite", "file:"+dbPath+"?_pragma=busy_timeout(5000)")
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = rw.Close() }()
	beforeRows := queryInt(t, rw, `SELECT COUNT(*) FROM mobile_audit`)
	if beforeRows != len(entries) {
		// Audit API is capped; the table may hold the same or more rows.
		if beforeRows < len(entries) {
			t.Fatalf("mobile_audit rows=%d audit entries=%d", beforeRows, len(entries))
		}
	}
	for _, stmt := range []string{
		`UPDATE mobile_audit SET result='tampered' WHERE id=(SELECT MIN(id) FROM mobile_audit)`,
		`DELETE FROM mobile_audit WHERE id=(SELECT MIN(id) FROM mobile_audit)`,
	} {
		_, err := rw.Exec(stmt)
		if err == nil || !strings.Contains(strings.ToLower(err.Error()), "append_only") {
			t.Fatalf("UX direct audit mutation %q err=%v", stmt, err)
		}
	}
	if got := queryInt(t, rw, `SELECT COUNT(*) FROM mobile_audit`); got != beforeRows {
		t.Fatalf("UX mobile_audit row count changed %d -> %d", beforeRows, got)
	}
	if got := queryInt(t, rw, `SELECT COUNT(*) FROM mobile_audit WHERE result='tampered'`); got != 0 {
		t.Fatalf("UX mobile_audit tampered rows=%d", got)
	}
}
