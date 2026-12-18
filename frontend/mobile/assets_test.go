package mobileui

import (
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

func fetchAsset(t *testing.T, h http.Handler, path string) string {
	t.Helper()
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, path, nil))
	if rec.Code != http.StatusOK {
		t.Fatalf("GET %s = %d", path, rec.Code)
	}
	return rec.Body.String()
}

func TestMobileUIAssetsRespectUXGates(t *testing.T) {
	h := AssetHandler()
	html := fetchAsset(t, h, "/")
	js := fetchAsset(t, h, "/app.js")
	css := fetchAsset(t, h, "/app.css")

	forbidden := []string{
		"协议", "租约", "票据", "worktree", "endpoint", "node_id", "ticket_id", "attempt_id",
		"mdns", "txt", "noise", "provider", "api key", "api_key", "模型密钥", "密钥",
	}
	for name, body := range map[string]string{"index.html": html, "app.js": js, "app.css": css} {
		lower := strings.ToLower(body)
		for _, term := range forbidden {
			if strings.Contains(lower, strings.ToLower(term)) {
				t.Fatalf("%s contains forbidden term %q", name, term)
			}
		}
	}
	if strings.Contains(strings.ToLower(html+js), `type="password"`) || strings.Contains(strings.ToLower(html+js), "type='password'") {
		t.Fatal("mobile UI must not offer secret inputs")
	}
	for _, needle := range []string{"伴侣", "伴侣帮你随时查看和确认自己的机器正在做什么。", "第 1 步", "第 2 步", "扫描邀请", "确认配对", "批准", "拒绝", "连接详情 / 诊断"} {
		if !strings.Contains(html+js, needle) {
			t.Fatalf("mobile UI missing %q", needle)
		}
	}
	if !strings.Contains(html, "<details id=\"diagnostics\">") {
		t.Fatal("diagnostics must be collapsed by default")
	}
	if strings.Contains(html, "<details id=\"diagnostics\" open") {
		t.Fatal("diagnostics must not be open by default")
	}
	// Status must always render both icon and label, not color alone.
	if !strings.Contains(js, `el("span", "status-icon", "[" + item.icon + "]")`) ||
		!strings.Contains(js, `el("span", "status-label", item.label)`) {
		t.Fatal("status chips must render icon and text label")
	}
	if !strings.Contains(js, `api("/api/dictionary")`) {
		t.Fatal("mobile UI must load the shared status dictionary")
	}
	// The UI must never hardcode a confirmed approval state; it renders the
	// server's authoritative display state only.
	if strings.Contains(js, "已批准") || strings.Contains(html, "已批准") {
		t.Fatal("mobile UI must not hardcode approved state")
	}
	if !strings.Contains(js, "cmd.display_state") {
		t.Fatal("mobile UI must render server display_state")
	}
	if !strings.Contains(js, "/api/approvals") || !strings.Contains(js, "/api/pauses") || !strings.Contains(js, "/api/pairing/scan") || !strings.Contains(js, "/api/pairing/confirm") || !strings.Contains(js, "/api/pairing/refresh") {
		t.Fatal("mobile UI actions must call production endpoints")
	}
	if !strings.Contains(html, `id="superbot-goals"`) || !strings.Contains(html, "目标进展") {
		t.Fatal("mobile UI must include the read-only SuperBot goals section")
	}
	if !strings.Contains(js, `api("/api/superbot/goals")`) {
		t.Fatal("mobile UI must load SuperBot goals from the read-only endpoint")
	}
	if strings.Count(js, "/api/superbot") != 1 || strings.Count(html, "/api/superbot") != 0 {
		t.Fatal("mobile UI must only read SuperBot goals and expose no SuperBot write route")
	}
	if strings.Contains(js, `api("/api/superbot/goals", {method: "POST"`) || strings.Contains(js, `api("/api/superbot/goals", { method: "POST"`) {
		t.Fatal("mobile UI must not submit SuperBot goal writes")
	}
	for _, field := range []string{
		"state_label", "state_icon", "state_status", "reason_label", "reason_meaning", "reason_description",
		"reason_icon", "reason_status", "next_action", "state_hint", "reminder_label", "occurred_at",
		"clarifications", "acceptance_criteria", "milestones", "workspace_roots",
	} {
		if !strings.Contains(js, field) {
			t.Fatalf("mobile UI must render SuperBot field %s", field)
		}
	}
	if strings.Contains(js, `return {label: value || "", icon: "info"}`) || !strings.Contains(js, `label: "状态未知"`) {
		t.Fatal("mobile UI must not fall back to raw status values")
	}
	for _, field := range []string{"state_label", "state_icon", "review_label", "review_icon", "error_label", "error_icon"} {
		if !strings.Contains(js, field) {
			t.Fatalf("mobile UI must render server-mapped %s", field)
		}
	}
	if strings.Contains(html+js, "<input") || strings.Contains(html, "type=\"file\"") {
		t.Fatal("mobile UI must not expose extra input surfaces")
	}
	// Every button id in HTML has a wired listener in JS.
	for _, id := range []string{"scan-btn", "refresh-btn", "reconnect-btn", "diagnostics", "confirm-pair-btn"} {
		if !strings.Contains(js, `byId("`+id+`")`) {
			t.Fatalf("button %s is not wired in app.js", id)
		}
	}
	if !strings.Contains(html, `id="owner-confirm"`) || !strings.Contains(html, `id="confirm-code"`) ||
		!strings.Contains(html, `id="confirm-pair-btn"`) || !strings.Contains(html, `id="confirm-result"`) {
		t.Fatal("owner confirmation surface missing")
	}
	if !strings.Contains(html, `id="invite-input"`) || !strings.Contains(html, `<textarea id="invite-input"`) {
		t.Fatal("pairing invite input missing")
	}
	if !strings.Contains(css, ".status-icon") {
		t.Fatal("status icon styling missing")
	}
	// Unknown asset falls back to the single-page app shell.
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/unknown", nil))
	if rec.Code != http.StatusOK || !strings.Contains(rec.Body.String(), "伴侣") {
		t.Fatalf("fallback asset response = %d", rec.Code)
	}
	rec = httptest.NewRecorder()
	h.ServeHTTP(rec, httptest.NewRequest(http.MethodPost, "/app.js", nil))
	if rec.Code != http.StatusMethodNotAllowed {
		t.Fatalf("POST asset = %d", rec.Code)
	}
	_, _ = io.Copy(io.Discard, strings.NewReader(""))
}
