package e2e

import (
	"encoding/json"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/lemonade-app/lemonade/internal/domain"
)

func scanDirFiles(t *testing.T, root string) []string {
	t.Helper()
	var paths []string
	_ = filepath.Walk(root, func(path string, info os.FileInfo, err error) error {
		if err == nil && !info.IsDir() {
			paths = append(paths, path)
		}
		return nil
	})
	return paths
}

func TestMobileCompanionReadOnlyOverviewPrivacy(t *testing.T) {
	b := newMobileBase(t, "Full Home")
	alpha := b.startNode("alpha", withDirect)
	beta := b.startNode("beta", withDirect)

	const (
		promptSentinel   = "SESSION_BODY_SENTINEL_4a1f"
		observedSentinel = "OBSERVED_TEXT_SENTINEL_9c2d"
		rawEvidenceOnly  = "RAW_EVIDENCE_SENTINEL_7b3e"
		riskSummary      = "低风险：仅测试数据"
	)
	alphaSID, _ := alpha.startCodexSession("fake-file", "")
	approvalID := alpha.promptAndWaitApproval(alphaSID, promptSentinel)
	// Observed fixtures include raw title/body/cwd; the mobile projection must
	// keep only read-only metadata summaries.
	b.installObservedFixtures(beta, observedSentinel)
	ticketID := b.createTicketWithEvidence(alpha, "支付修复", "完成支付校验", riskSummary, rawEvidenceOnly)

	h := b.startMobile("overview")
	b.pairMobile(h, "owner", domain.NodeScope{All: true})

	var proj map[string]any
	waitFor(t, 12*time.Second, "overview with nodes, observed and ticket", func() (bool, error) {
		status, obj, _ := h.post("/api/refresh", nil)
		if status != http.StatusOK {
			return false, nil
		}
		proj = obj
		av := findMap(listField(proj, "nodes"), "node_id", alpha.nodeID)
		bv := findMap(listField(proj, "nodes"), "node_id", beta.nodeID)
		if av == nil || bv == nil || !boolean(av, "online") || !boolean(bv, "online") {
			return false, nil
		}
		if findMap(listField(proj, "tickets"), "ticket_id", ticketID) == nil {
			return false, nil
		}
		hasObserved := false
		for _, s := range listField(bv, "sessions") {
			sm := s.(map[string]any)
			if boolean(sm, "observed") && boolean(sm, "read_only") {
				hasObserved = true
			}
		}
		return hasObserved, nil
	})

	alphaView := findMap(listField(proj, "nodes"), "node_id", alpha.nodeID)
	betaView := findMap(listField(proj, "nodes"), "node_id", beta.nodeID)
	for _, nv := range []map[string]any{alphaView, betaView} {
		agents := listField(nv, "agents")
		if len(agents) != 3 {
			t.Fatalf("agents=%v", agents)
		}
		modelLabels := 0
		for _, av := range agents {
			am := av.(map[string]any)
			if str(am, "agent") == "" || str(am, "status") == "" || len(listField(am, "capabilities")) == 0 {
				t.Fatalf("agent probe view incomplete: %v", am)
			}
			for _, mv := range listField(am, "models") {
				modelLabels++
				mm := mv.(map[string]any)
				if str(mm, "id") == "" || str(mm, "display_name") == "" {
					t.Fatalf("model label missing id/display_name: %v", mm)
				}
			}
		}
		if modelLabels == 0 {
			t.Fatalf("no model labels in agent overview: %v", agents)
		}
	}

	// Managed session summary carries state, adapter and model label but not the
	// prompt or assistant text.
	sess := findMap(listField(alphaView, "sessions"), "session_id", alphaSID)
	if sess == nil || str(sess, "summary") == "" || str(sess, "state") != domain.IncarnationWaitingApproval ||
		str(sess, "adapter") != "codex" || boolean(sess, "observed") {
		t.Fatalf("managed session summary=%v", sess)
	}
	ap := findMap(listField(alphaView, "approvals"), "approval_id", approvalID)
	if ap == nil || str(ap, "status") != domain.ApprovalPending || str(ap, "action_kind") == "" ||
		str(ap, "action_summary") == "" || len(listField(ap, "allowed_decisions")) == 0 {
		t.Fatalf("pending approval view=%v", ap)
	}
	// Observed Claude/OpenCode sessions are read-only metadata summaries.
	observedClaude, observedOpencode := false, false
	for _, s := range listField(betaView, "sessions") {
		sm := s.(map[string]any)
		if boolean(sm, "observed") && boolean(sm, "read_only") {
			if str(sm, "adapter") == "claude" && strings.HasPrefix(str(sm, "session_id"), "claude:") {
				observedClaude = true
				if str(sm, "summary") == "" {
					t.Fatalf("observed claude summary missing: %v", sm)
				}
			}
			if str(sm, "adapter") == "opencode" && strings.HasPrefix(str(sm, "session_id"), "opencode:") {
				observedOpencode = true
				if str(sm, "summary") == "" || str(sm, "model_label") == "" {
					t.Fatalf("observed opencode summary=%v", sm)
				}
			}
		}
	}
	if !observedClaude || !observedOpencode {
		t.Fatalf("observed sessions missing claude=%v opencode=%v sessions=%v", observedClaude, observedOpencode, listField(betaView, "sessions"))
	}

	ticketView := findMap(listField(proj, "tickets"), "ticket_id", ticketID)
	if ticketView == nil || str(ticketView, "label") != "支付修复" || str(ticketView, "state") == "" ||
		str(ticketView, "progress") == "" || str(ticketView, "review_state") == "" ||
		str(ticketView, "risk") != riskSummary || objField(ticketView, "next_action") == nil {
		t.Fatalf("ticket summary=%v", ticketView)
	}
	ms := listField(ticketView, "milestones")
	if len(ms) != 1 || str(ms[0].(map[string]any), "text") != "完成支付校验" || str(ms[0].(map[string]any), "state") == "" {
		t.Fatalf("ticket milestones=%v", ms)
	}
	attempts := listField(ticketView, "attempts")
	if len(attempts) != 1 || str(attempts[0].(map[string]any), "node_id") != alpha.nodeID ||
		str(attempts[0].(map[string]any), "attempt_id") == "" || str(attempts[0].(map[string]any), "state") == "" {
		t.Fatalf("ticket attempts=%v", attempts)
	}
	groups := listField(ticketView, "evidence_groups")
	if len(groups) == 0 {
		t.Fatalf("ticket evidence groups missing=%v", ticketView)
	}
	for _, g := range groups {
		gm := g.(map[string]any)
		if str(gm, "group") == "" || str(gm, "state") == "" || int(num(gm, "count")) <= 0 {
			t.Fatalf("evidence group shape invalid: %v", gm)
		}
	}

	// Privacy: responses, mobile files/cache/logs and control storage never carry
	// session bodies, observed raw text or adapter secrets. Raw evidence refs
	// stored on control are opaque metadata, never artifact contents, and never
	// reach mobile.
	needles := [][]byte{[]byte(promptSentinel), []byte(observedSentinel), []byte(rawEvidenceOnly), []byte(e2eSecret)}
	scanFiles(t, "mobile overview files", h.dataDirFiles(), needles...)
	scanFiles(t, "control overview files", scanDirFiles(t, filepath.Join(b.tmp, "control")),
		[]byte(promptSentinel), []byte(observedSentinel), []byte(e2eSecret))
	projRaw := formatJSON(proj)
	assertNoNeedles(t, "overview response", []byte(projRaw),
		[]byte(promptSentinel), []byte(observedSentinel), []byte(rawEvidenceOnly), []byte(e2eSecret))
	assertNoNeedles(t, "overview mobile log", []byte(mobileLog(h)),
		[]byte(promptSentinel), []byte(observedSentinel), []byte(rawEvidenceOnly), []byte(e2eSecret))
	lower := strings.ToLower(projRaw)
	for _, field := range []string{`"api_key"`, `"model_key"`, `"provider_secret"`, `"session_body"`, `"assistant_text"`, `"tool_output"`, `"raw_evidence"`} {
		if strings.Contains(lower, field) {
			t.Fatalf("overview exposed forbidden field %s", field)
		}
	}
	// Nodes carry no raw endpoint address in the read-only projection.
	for _, nv := range []map[string]any{alphaView, betaView} {
		data, _ := json.Marshal(nv)
		raw := string(data)
		if strings.Contains(raw, alpha.directAddr) || strings.Contains(raw, beta.directAddr) {
			t.Fatalf("overview node leaked raw endpoint: %s", raw)
		}
	}
}

func TestMobileCompanionBYOKReadOnlyNoAvailableCombo(t *testing.T) {
	b := newMobileBase(t, "BYOK Home")
	node := b.startNode("byok", withDirect, withEnv(
		"FAKE_CODEX_PROBE_ERROR=not_logged_in",
		`FAKE_CLAUDE_AUTH_JSON={"loggedIn":false}`,
		"FAKE_OPENCODE_MODELS_FAIL=not logged in",
	))
	h := b.startMobile("byokphone")
	b.pairMobile(h, "owner", domain.NodeScope{All: true})
	proj := waitNodeOnline(t, h, node.nodeID)
	nv := findMap(listField(proj, "nodes"), "node_id", node.nodeID)
	if nv == nil || str(nv, "pause_reason") == "" || str(nv, "model_guidance") == "" {
		t.Fatalf("no-combo pause guidance missing: %v", nv)
	}
	if !strings.Contains(str(nv, "pause_reason"), "本机 Agent") || !strings.Contains(str(nv, "pause_reason"), "配置模型") {
		t.Fatalf("pause_reason does not point to local Agent config: %v", nv["pause_reason"])
	}
	na := objField(nv, "next_action")
	if na == nil || str(na, "kind") != "configure_agent" || str(na, "target") != "/api/diagnostics" || str(na, "label") == "" || !boolean(na, "enabled") {
		t.Fatalf("configure_agent next_action=%v", nv["next_action"])
	}
	agents := listField(nv, "agents")
	if len(agents) != 3 {
		t.Fatalf("agents=%v", agents)
	}
	for _, av := range agents {
		am := av.(map[string]any)
		if boolean(am, "available") && len(listField(am, "models")) > 0 {
			t.Fatalf("fabricated available model combo: %v", am)
		}
		if str(am, "status") == "available" {
			t.Fatalf("fabricated available agent status: %v", am)
		}
	}

	// Live UI and API expose no Provider/API Key/model secret input or route.
	for _, path := range []string{"/", "/app.js", "/app.css"} {
		status, _, raw := h.get(path)
		if status != http.StatusOK {
			t.Fatalf("GET %s status=%d", path, status)
		}
		lower := strings.ToLower(string(raw))
		for _, term := range []string{"provider", "api key", "api_key", "apikey", "模型密钥", `type="password"`, "type='password'", "password"} {
			if strings.Contains(lower, term) {
				t.Fatalf("asset %s exposes forbidden secret surface %q", path, term)
			}
		}
	}
	for _, path := range []string{
		"/api/providers", "/api/providers/test", "/api/api-keys", "/api/model-keys",
		"/api/agent-credentials", "/api/credentials/test", "/api/model-secrets",
	} {
		status, obj, raw := h.post(path, map[string]any{"api_key": "MOBILE_KEY_SENTINEL", "model_key": "MODEL_KEY_SENTINEL"})
		if status != http.StatusForbidden || str(obj, "code") != domain.CodeUnsupportedCapability || boolean(obj, "created") {
			t.Fatalf("secret route %s status=%d body=%s", path, status, raw)
		}
		if strings.Contains(string(raw), "MOBILE_KEY_SENTINEL") || strings.Contains(string(raw), "MODEL_KEY_SENTINEL") {
			t.Fatalf("secret route echoed secrets: %s", raw)
		}
	}

	// No available combo does not block manual viewing or approval.
	sid, _ := node.startCodexSession("fake-file", "")
	approvalID := node.promptAndWaitApproval(sid, "please confirm manually")
	proj = waitNodeOnline(t, h, node.nodeID)
	nv = findMap(listField(proj, "nodes"), "node_id", node.nodeID)
	if nv == nil || findMap(listField(nv, "approvals"), "approval_id", approvalID) == nil ||
		findMap(listField(nv, "sessions"), "session_id", sid) == nil {
		t.Fatalf("manual view unavailable without model combos: %v", nv)
	}
	submitted := h.mustPost("/api/approvals", map[string]any{"approval_id": approvalID, "decision": "approve"})
	cmdID := str(submitted, "command_id")
	if cmdID == "" || str(submitted, "display_state") != "已发送，等待确认" {
		t.Fatalf("manual approval submit=%v", submitted)
	}
	reconciled := h.mustPost("/api/approvals/"+cmdID+"/reconcile", nil)
	if str(reconciled, "state") != "confirmed_approved" || str(reconciled, "display_state") != "已批准" {
		t.Fatalf("manual approval reconcile=%v", reconciled)
	}
	// Adapter secrets were never copied into mobile storage/logs/responses.
	scanFiles(t, "byok mobile files", h.dataDirFiles(), []byte(e2eSecret), []byte("MOBILE_KEY_SENTINEL"), []byte("MODEL_KEY_SENTINEL"))
	assertNoNeedles(t, "byok projection", []byte(formatJSON(proj)+formatJSON(submitted)+formatJSON(reconciled)),
		[]byte(e2eSecret), []byte("MOBILE_KEY_SENTINEL"), []byte("MODEL_KEY_SENTINEL"))
}
