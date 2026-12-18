package e2e

import (
	"bytes"
	"net/http"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/lemonade-app/lemonade/internal/domain"
)

func pushEnvelope(eventID, eventType, objectKind, objectLabel, stateHint, nextAction string) map[string]any {
	return map[string]any{
		"event_id": eventID, "event_type": eventType, "space_label": "Mobile Home",
		"object_kind": objectKind, "object_label": objectLabel,
		"occurred_at": time.Now().UnixMilli(), "state_hint": stateHint, "next_action": nextAction,
	}
}

func TestMobileCompanionPushWhitelistEncryptionAndNonAuthoritative(t *testing.T) {
	b := newMobileBase(t, "Push Home")
	node := b.startNode("pushnode", withDirect)
	h := b.startMobile("pushphone")
	b.pairMobile(h, "owner", domain.NodeScope{All: true})
	waitNodeOnline(t, h, node.nodeID)

	const (
		allowedLabel  = "PUSH_ALLOWED_LABEL_71f2"
		allowedHint   = "PUSH_ALLOWED_HINT_93c4"
		allowedAction = "PUSH_ALLOWED_ACTION_5e7a"
		bodySentinel  = "PUSH_SESSION_BODY_SENTINEL_8b1d"
		keySentinel   = "PUSH_API_KEY_SENTINEL_6a9c"
	)
	whitelist := []struct {
		eventType  string
		objectKind string
	}{
		{"approval_requested", "approval"},
		{"approval_resolved", "approval"},
		{"agent_blocked", "agent"},
		{"ticket_state_changed", "ticket"},
		{"delivery_ready", "delivery"},
		{"superbot_message", "message"},
	}
	var eventIDs []string
	for i, tc := range whitelist {
		id := "pevt_" + tc.eventType + "_" + strings.Repeat("a", i)
		eventIDs = append(eventIDs, id)
		label := "对象 " + tc.eventType
		if i == 0 {
			label = allowedLabel
		}
		hint := "等待处理"
		next := "打开查看"
		if i == 0 {
			hint, next = allowedHint, allowedAction
		}
		body := pushEnvelope(id, tc.eventType, tc.objectKind, label, hint, next)
		// Some valid envelopes use the raw Space id label form.
		if i%2 == 1 {
			body["space_label"] = b.spaceID
		}
		res := h.mustPost("/api/push", body)
		if !boolean(res, "accepted") || boolean(res, "duplicate") || boolean(res, "ignored") ||
			str(res, "event_id") != id || str(res, "event_type") != tc.eventType || !boolean(res, "refreshed") {
			t.Fatalf("valid push %s=%v", tc.eventType, res)
		}
	}

	// Encrypted at rest: only the allowed label/hint/action text is inside the
	// encrypted ciphertext; DB and mobile files contain no plaintext copy.
	dbPath := filepath.Join(h.dataDir, "mobile.db")
	db := openReadOnly(t, dbPath)
	if got := queryInt(t, db, `SELECT COUNT(*) FROM push_events`); got != len(whitelist) {
		t.Fatalf("push_events count=%d want=%d", got, len(whitelist))
	}
	if got := queryInt(t, db, `SELECT COUNT(*) FROM push_events WHERE delivery_count = 1`); got != len(whitelist) {
		t.Fatalf("push_events initial delivery_count rows=%d", got)
	}
	var nonce, ciphertext []byte
	var eventType string
	var deliveryCount int
	if err := db.QueryRow(`SELECT event_type, nonce, ciphertext, delivery_count FROM push_events WHERE event_id = ?`, eventIDs[0]).
		Scan(&eventType, &nonce, &ciphertext, &deliveryCount); err != nil {
		t.Fatalf("query push event row: %v", err)
	}
	if eventType != "approval_requested" || len(nonce) != 12 || deliveryCount != 1 || len(ciphertext) == 0 {
		t.Fatalf("push row shape type=%s nonce=%d delivery=%d ciphertext=%d", eventType, len(nonce), deliveryCount, len(ciphertext))
	}
	if bytes.Contains(ciphertext, []byte(allowedLabel)) || bytes.Contains(ciphertext, []byte(allowedHint)) || bytes.Contains(ciphertext, []byte(allowedAction)) {
		t.Fatal("push ciphertext contains plaintext envelope")
	}
	scanFiles(t, "mobile push at-rest files", h.dataDirFiles(),
		[]byte(allowedLabel), []byte(allowedHint), []byte(allowedAction))

	// Dedup by event_id increments delivery_count and audits duplicate without
	// creating another stored event or refreshing again.
	dupBody := pushEnvelope(eventIDs[0], "approval_requested", "approval", allowedLabel, allowedHint, allowedAction)
	dup := h.mustPost("/api/push", dupBody)
	if !boolean(dup, "accepted") || !boolean(dup, "duplicate") || boolean(dup, "refreshed") || str(dup, "event_id") != eventIDs[0] {
		t.Fatalf("duplicate push response=%v", dup)
	}
	if got := queryInt(t, db, `SELECT COUNT(*) FROM push_events`); got != len(whitelist) {
		t.Fatalf("duplicate inserted row count=%d", got)
	}
	if got := queryInt(t, db, `SELECT delivery_count FROM push_events WHERE event_id = ?`, eventIDs[0]); got != 2 {
		t.Fatalf("duplicate delivery_count=%d", got)
	}

	// Unknown, malformed, extra-field and forbidden-content pushes are ignored
	// as unknown_push_event and never stored or reflected in file/log state.
	ignoredCases := []struct {
		name string
		body any
	}{
		{"unknown_type", pushEnvelope("pevt_unknown", "superbot_goal_intake", "goal", "目标", "待处理", "打开")},
		{"malformed", `{"event_id":"pevt_bad",`},
		{"extra_session_body", func() map[string]any {
			m := pushEnvelope("pevt_extra", "agent_blocked", "agent", "阻塞", "待处理", "打开")
			m["session_body"] = bodySentinel
			return m
		}()},
		{"extra_api_key", func() map[string]any {
			m := pushEnvelope("pevt_key", "agent_blocked", "agent", "阻塞", "待处理", "打开")
			m["api_key"] = keySentinel
			return m
		}()},
		{"forbidden_label", pushEnvelope("pevt_label", "agent_blocked", "agent", "assistant_text "+bodySentinel, "待处理", "打开")},
		{"forbidden_invite_label", pushEnvelope("pevt_invite", "agent_blocked", "agent", "invite_token abc", "待处理", "打开")},
		{"wrong_space", func() map[string]any {
			m := pushEnvelope("pevt_space", "agent_blocked", "agent", "阻塞", "待处理", "打开")
			m["space_label"] = "Other Space"
			return m
		}()},
		{"missing_occurred_at", func() map[string]any {
			m := pushEnvelope("pevt_time", "agent_blocked", "agent", "阻塞", "待处理", "打开")
			m["occurred_at"] = 0
			return m
		}()},
		{"oversize", append([]byte(`{"event_id":"pevt_big","session_body":"`+bodySentinel+`","pad":"`),
			bytes.Repeat([]byte("x"), 5000)...),
		},
	}
	for _, tc := range ignoredCases {
		var body any = tc.body
		if raw, ok := tc.body.([]byte); ok {
			body = raw
		}
		status, res, raw := h.post("/api/push", body)
		if status != http.StatusOK || !boolean(res, "ignored") || boolean(res, "accepted") ||
			str(res, "code") != "unknown_push_event" || !boolean(res, "refreshed") {
			t.Fatalf("ignored push %s status=%d body=%s", tc.name, status, raw)
		}
		na := objField(res, "next_action")
		if na == nil || str(na, "target") != "/api/refresh" || str(na, "label") == "" {
			t.Fatalf("ignored push %s next_action=%v", tc.name, res["next_action"])
		}
		if strings.Contains(string(raw), bodySentinel) || strings.Contains(string(raw), keySentinel) {
			t.Fatalf("ignored push %s echoed sentinel: %s", tc.name, raw)
		}
	}
	if got := queryInt(t, db, `SELECT COUNT(*) FROM push_events`); got != len(whitelist) {
		t.Fatalf("ignored pushes stored rows: %d", got)
	}
	if got := queryInt(t, db, `SELECT COUNT(*) FROM push_events WHERE event_type = 'superbot_goal_intake'`); got != 0 {
		t.Fatalf("unknown event type persisted=%d", got)
	}

	// Reading events decrypts the allowed labels only; storage still holds no
	// plaintext sentinel.
	eventsResp := h.mustGet("/api/push/events")
	if boolean(eventsResp, "authoritative") {
		t.Fatalf("push events marked authoritative: %v", eventsResp)
	}
	events := listField(eventsResp, "events")
	if len(events) != len(whitelist) {
		t.Fatalf("push events=%v", events)
	}
	foundAllowed := false
	seenTypes := map[string]bool{}
	for _, e := range events {
		em := e.(map[string]any)
		if boolean(em, "authoritative") {
			t.Fatalf("push event view authoritative: %v", em)
		}
		seenTypes[str(em, "event_type")] = true
		if str(em, "object_label") == allowedLabel {
			foundAllowed = true
			if str(em, "state_hint") != allowedHint || str(em, "next_action") != allowedAction {
				t.Fatalf("allowed push fields=%v", em)
			}
		}
	}
	if !foundAllowed {
		t.Fatalf("decrypted push label missing: %v", events)
	}
	for _, tc := range whitelist {
		if !seenTypes[tc.eventType] {
			t.Fatalf("push events missing whitelist type %s: %v", tc.eventType, events)
		}
	}
	scanFiles(t, "mobile push after GET files", h.dataDirFiles(),
		[]byte(allowedLabel), []byte(allowedHint), []byte(allowedAction))

	// Push is not authoritative: a signed-read refresh sees a newly created
	// pending approval refreshed by push, but an approval_resolved push and a
	// delivery_ready push never write approved/delivered state.
	sid, _ := node.startCodexSession("fake-file", "")
	approvalID := node.promptAndWaitApproval(sid, "push approval request")
	pushNew := h.mustPost("/api/push", pushEnvelope("pevt_refresh_new", "approval_requested", "approval", "新的确认", "等待确认", "打开"))
	if !boolean(pushNew, "accepted") || !boolean(pushNew, "refreshed") {
		t.Fatalf("refresh push=%v", pushNew)
	}
	ov := h.mustGet("/api/overview")
	nv := findMap(listField(ov, "nodes"), "node_id", node.nodeID)
	if nv == nil || findMap(listField(nv, "approvals"), "approval_id", approvalID) == nil {
		t.Fatalf("push did not trigger signed-read refresh to new approval: %v", ov)
	}
	resolved := h.mustPost("/api/push", pushEnvelope("pevt_resolved_claim", "approval_resolved", "approval", "已批准", "approved", "刷新"))
	if !boolean(resolved, "accepted") {
		t.Fatalf("approval_resolved push=%v", resolved)
	}
	stateAfter, _, pendingAfter := node.snapshot(sid)
	if stateAfter != domain.IncarnationWaitingApproval || pendingAfter != approvalID {
		t.Fatalf("push mutated node session state=%s pending=%s", stateAfter, pendingAfter)
	}
	ov = h.mustGet("/api/overview")
	nv = findMap(listField(ov, "nodes"), "node_id", node.nodeID)
	ap := findMap(listField(nv, "approvals"), "approval_id", approvalID)
	if ap == nil || str(ap, "status") != domain.ApprovalPending {
		t.Fatalf("approval_resolved push changed pending approval=%v", ap)
	}
	if approvals := h.mustGet("/api/approvals"); len(listField(approvals, "approvals")) != 0 {
		t.Fatalf("push fabricated command state: %v", approvals)
	}
	ticketID := b.createTicketWithEvidence(node, "推送工单", "完成推送检查", "低风险：测试")
	waitFor(t, 8*time.Second, "ticket visible", func() (bool, error) {
		status, obj, _ := h.post("/api/refresh", nil)
		return status == http.StatusOK && findMap(listField(obj, "tickets"), "ticket_id", ticketID) != nil, nil
	})
	ovBefore := h.mustGet("/api/overview")
	ticketBefore := findMap(listField(ovBefore, "tickets"), "ticket_id", ticketID)
	ticketStateBefore := str(ticketBefore, "state")
	deliveryPush := h.mustPost("/api/push", pushEnvelope("pevt_delivery_ready", "delivery_ready", "ticket", "已交付", "ready", "查看"))
	if !boolean(deliveryPush, "accepted") {
		t.Fatalf("delivery_ready push=%v", deliveryPush)
	}
	ovAfter := h.mustGet("/api/overview")
	ticketAfter := findMap(listField(ovAfter, "tickets"), "ticket_id", ticketID)
	if ticketAfter == nil || str(ticketAfter, "state") != ticketStateBefore {
		t.Fatalf("delivery_ready push mutated ticket state before=%s after=%v", ticketStateBefore, ticketAfter)
	}
	audit := h.mustGet("/api/audit")
	entries := listField(audit, "entries")
	if hasAudit(entries, "approval_confirmed", "", "", "") || hasAudit(entries, "pause_confirmed", "", "", "") {
		t.Fatalf("push wrote confirmed audit: %v", audit)
	}
	deliveredIDs := map[string]bool{}
	for _, item := range entries {
		m := item.(map[string]any)
		switch str(m, "action") {
		case "push_delivered":
			if str(m, "result") == "delivered" && str(m, "actor") != "" && num(m, "at") > 0 {
				deliveredIDs[str(m, "target_id")] = true
			}
		}
	}
	for _, id := range eventIDs {
		if !deliveredIDs[id] {
			t.Fatalf("audit missing push_delivered %q delivered=%v: %v", id, deliveredIDs, audit)
		}
	}
	duplicateAudited := false
	for _, item := range entries {
		m := item.(map[string]any)
		if str(m, "action") == "push_duplicate" && str(m, "result") == "duplicate" && str(m, "target_id") == eventIDs[0] {
			duplicateAudited = true
		}
	}
	if !duplicateAudited {
		t.Fatalf("audit missing push_duplicate for %s: %v", eventIDs[0], audit)
	}
	if !hasAudit(entries, "unknown_push_event", "ignored", "unknown_push_event", "") {
		t.Fatalf("audit missing unknown_push_event: %v", audit)
	}
	auditRaw := formatJSON(audit)
	assertNoNeedles(t, "push audit", []byte(auditRaw),
		[]byte(bodySentinel), []byte(keySentinel), []byte(allowedLabel), []byte(allowedHint), []byte(allowedAction))

	// Platform push SDK boundary is honestly unsupported, not fabricated.
	platform := h.mustGet("/api/push/platform")
	if str(platform, "status") != "unsupported" || str(platform, "code") != "push_platform_unavailable" ||
		str(platform, "boundary") != "apns_fcm_sdk_unavailable" || boolean(platform, "authoritative") ||
		str(platform, "message") == "" || objField(platform, "next_action") == nil {
		t.Fatalf("push platform boundary=%v", platform)
	}
	if _, hasAccepted := platform["accepted"]; hasAccepted {
		t.Fatalf("push platform fabricated delivery acceptance: %v", platform)
	}

	// No forbidden sentinel ever entered mobile logs, cache, DB or responses.
	assertNoNeedles(t, "push mobile files", []byte(formatJSON(h.dataDirFiles())+mobileLog(h)),
		[]byte(bodySentinel), []byte(keySentinel))
	scanFiles(t, "push mobile files secrets", h.dataDirFiles(),
		[]byte(bodySentinel), []byte(keySentinel))
}
