package e2e

import (
	"context"
	"net/http"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/lemonade-app/lemonade/internal/domain"
)

func TestSuperBotGoalIntakeMobileReadOnlyOnlineAndOfflineE2E(t *testing.T) {
	h := startSBHarness(t)
	h.setDraftJSON(sbDraftTemplate(h.nodeID))
	goalID := h.submitGoalJSON(`{"goal":"移动端只读目标"}`)
	h.waitDraftReady(goalID)

	dataDir := filepath.Join(h.tmp, "mobile-sb-data")
	m := startMobile(t, h.tmp, "sb-mobile", dataDir, h.homeSock)
	now := time.Now().UnixMilli()
	invReq, err := h.owner.SignedIssueInviteRequest(h.spaceID, domain.NewID("op"), "owner", domain.NodeScope{All: true}, now, now+5*60*1000)
	if err != nil {
		t.Fatal(err)
	}
	invRes, err := h.control.IssueInvite(context.Background(), invReq)
	if err != nil {
		t.Fatalf("issue invite: %v", err)
	}
	qr := mobileQRPayload(h.spaceID, h.authHex, invRes.GetToken(), "SB Mobile Home", "", nil)
	scan := m.mustPost("/api/pairing/scan", map[string]any{"payload": qr})
	claimID := str(scan, "claim_id")
	if str(scan, "state") != "confirming_owner" || claimID == "" {
		t.Fatalf("pairing scan=%v", scan)
	}
	approveReq, err := h.owner.SignedApproveInviteClaimRequest(h.spaceID, domain.NewID("op"), claimID, now, now+5*60*1000)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := h.control.ApproveInviteClaim(context.Background(), approveReq); err != nil {
		t.Fatalf("approve claim: %v", err)
	}
	var pairProj map[string]any
	waitFor(t, 15*time.Second, "mobile paired active", func() (bool, error) {
		status, obj, _ := m.post("/api/refresh", nil)
		if status != http.StatusOK {
			return false, nil
		}
		pairProj = obj
		return str(obj, "pairing_state") == "active", nil
	})
	if str(pairProj, "space_label") != "SB Mobile Home" && str(pairProj, "space_label") == "" {
		t.Fatalf("mobile paired projection=%v", pairProj)
	}

	// The mobile projection shows the draft state, safe vocabulary and
	// reminders without any internal identifiers, digests, keys or sentinels.
	status, draftProj, rawDraft := m.get("/api/superbot/goals")
	if status != http.StatusOK {
		t.Fatalf("GET /api/superbot/goals status=%d body=%s", status, rawDraft)
	}
	goals := listField(draftProj, "goals")
	if len(goals) != 1 {
		t.Fatalf("mobile superbot goals=%v", draftProj)
	}
	mg := goals[0].(map[string]any)
	if str(mg, "title") != "实现登录修复" || str(mg, "state_label") == "" || str(mg, "state_status") == "" ||
		objField(mg, "draft") == nil || str(objField(mg, "draft"), "title") != "实现登录修复" {
		t.Fatalf("mobile draft goal=%v", mg)
	}
	foundDraftReminder := false
	for _, it := range listField(mg, "reminders") {
		rem := it.(map[string]any)
		if str(rem, "reminder_kind") == "draft_ready" && str(rem, "reminder_label") != "" &&
			str(rem, "state_hint") != "" && str(rem, "next_action") != "" && num(rem, "seq") > 0 {
			foundDraftReminder = true
		}
	}
	if !foundDraftReminder {
		t.Fatalf("mobile draft reminder missing: %v", mg["reminders"])
	}
	draftRaw := string(rawDraft)
	for _, needle := range []string{
		goalID, h.spaceID, h.nodeID, "goal_id", "ticket_id", "attempt_id", "session_id",
		"event_id", "emission_key", "evidence_ref", "reason_code", "command_id", "draft_digest", "raw_goal", sbMatrixSecret,
	} {
		if strings.Contains(draftRaw, needle) {
			t.Fatalf("mobile read-only projection leaked %q: %s", needle, draftRaw)
		}
	}

	// Online mobile writes are rejected as unsupported capability and never
	// create goals or tickets.
	beforeGoals := queryInt(t, h.ctrlDB, `SELECT COUNT(*) FROM superbot_goals`)
	beforeTickets := queryInt(t, h.ctrlDB, `SELECT COUNT(*) FROM delivery_tickets`)
	for _, path := range []string{"/api/superbot/goals", "/api/superbot/goals/confirm", "/api/superbot/goals/replace", "/api/superbot/goals/retry"} {
		rej := m.expectError(path, map[string]any{"raw_goal": "不应写入"}, http.StatusForbidden, domain.CodeUnsupportedCapability)
		if boolean(rej, "created") {
			t.Fatalf("online mobile write %s reported created", path)
		}
	}
	if got := queryInt(t, h.ctrlDB, `SELECT COUNT(*) FROM superbot_goals`); got != beforeGoals {
		t.Fatalf("mobile write changed goals %d->%d", beforeGoals, got)
	}
	if got := queryInt(t, h.ctrlDB, `SELECT COUNT(*) FROM delivery_tickets`); got != beforeTickets {
		t.Fatalf("mobile write changed tickets %d->%d", beforeTickets, got)
	}

	// Desktop confirmation makes the goal active; the mobile read still shows
	// active progress and reminders only as a safe read-only projection.
	h.mustPostOK("/api/superbot/goals/confirm", `{}`)
	h.waitActive(goalID)
	waitFor(t, 10*time.Second, "mobile active projection", func() (bool, error) {
		st, obj, _ := m.get("/api/superbot/goals")
		if st != http.StatusOK {
			return false, nil
		}
		gs := listField(obj, "goals")
		if len(gs) != 1 {
			return false, nil
		}
		g := gs[0].(map[string]any)
		return str(g, "title") == "实现登录修复" && str(g, "state_label") != "" && len(listField(g, "reminders")) >= 2, nil
	})
	_, _, rawActive := m.get("/api/superbot/goals")
	for _, needle := range []string{goalID, h.spaceID, h.nodeID, "goal_id", "ticket_id", "attempt_id", "session_id", "event_id", "emission_key", "evidence_ref", "reason_code", "command_id", "raw_goal", sbMatrixSecret} {
		if strings.Contains(string(rawActive), needle) {
			t.Fatalf("mobile active projection leaked %q: %s", needle, rawActive)
		}
	}

	// When control goes offline the mobile read returns the last safe cached
	// projection marked offline, and any SuperBot write is paused with
	// offline_write_paused instead of being accepted.
	h.stop()
	status, offlineProj, rawOffline := m.get("/api/superbot/goals")
	if status != http.StatusOK || str(offlineProj, "freshness") != "offline" ||
		str(offlineProj, "control_plane_status") != "degraded_offline" ||
		len(listField(offlineProj, "goals")) != 1 ||
		str(listField(offlineProj, "goals")[0].(map[string]any), "title") != "实现登录修复" {
		t.Fatalf("mobile offline superbot status=%d body=%s", status, rawOffline)
	}
	if strings.Contains(string(rawOffline), sbMatrixSecret) || strings.Contains(string(rawOffline), goalID) {
		t.Fatalf("mobile offline projection leaked: %s", rawOffline)
	}
	offlineWrite := m.expectError("/api/superbot/goals", map[string]any{"raw_goal": "离线不写"}, http.StatusServiceUnavailable, domain.CodeOfflineWritePaused)
	if boolean(offlineWrite, "created") {
		t.Fatalf("offline mobile write reported created")
	}
	if strings.Contains(m.proc.log.String(), sbMatrixSecret) {
		t.Fatalf("mobile log leaked secret sentinel")
	}
}
