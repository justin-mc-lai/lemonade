package desktop

import (
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func superbotReadAsset(t *testing.T, path string) string {
	t.Helper()
	b, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	return string(b)
}

func assertSuperBotClean(t *testing.T, name, content string) {
	t.Helper()
	lower := strings.ToLower(content)
	for _, banned := range []string{
		"goal_id", "ticket_id", "attempt_id", "session_id", "command_id", "draft_digest",
		"reason_code", "node_id", "event_id", "emission_key", "evidence_ref",
		"worktree", "endpoint", "provider", "api key", "api_key", "model_key",
		"private_key", "password", "密钥", "协议", "租约", "model_key", "mdns", "noise",
	} {
		if strings.Contains(lower, banned) {
			t.Errorf("%s contains forbidden term %q", name, banned)
		}
	}
}

func TestSuperBotUIAssetsHaveControlsVocabularyAndCollapsedDiagnostics(t *testing.T) {
	type assetSet struct {
		html, js, css string
	}
	sets := []assetSet{
		{html: filepath.Join("..", "src", "index.html"), js: filepath.Join("..", "src", "app.js"), css: filepath.Join("..", "src", "app.css")},
		{html: filepath.Join("assets", "index.html"), js: filepath.Join("assets", "app.js"), css: filepath.Join("assets", "app.css")},
	}
	for _, set := range sets {
		html := superbotReadAsset(t, set.html)
		js := superbotReadAsset(t, set.js)
		css := superbotReadAsset(t, set.css)

		for _, want := range []string{
			`<section id="superbot"`,
			`<form id="superbot-form">`,
			`<textarea id="superbot-goal"`,
			`<button id="superbot-submit"`,
			`id="superbot-status"`,
			`id="superbot-reason"`,
			`id="superbot-feedback"`,
			`id="superbot-draft"`,
			`id="superbot-criteria"`,
			`id="superbot-milestones"`,
			`id="superbot-stops"`,
			`id="superbot-roots"`,
			`id="superbot-clarifications"`,
			`id="superbot-answer"`,
			`id="superbot-next"`,
			`id="superbot-reminders"`,
			`<details id="superbot-diagnostics">`,
			`确认草案`, `提交目标`, `说出你的目标`,
			`完成标准`, `里程碑`, `停止条件`, `技术诊断`, `补充信息（可选）`,
		} {
			if !strings.Contains(html, want) {
				t.Errorf("%s missing %q", set.html, want)
			}
		}
		if strings.Contains(strings.ToLower(html), `type="password"`) || strings.Contains(strings.ToLower(html), `type='password'`) {
			t.Errorf("%s must not contain password inputs", set.html)
		}
		// Diagnostics must be collapsed by default and carry no secrets.
		start := strings.Index(html, `<details id="superbot-diagnostics"`)
		if start < 0 {
			t.Fatalf("%s missing SuperBot diagnostics details", set.html)
		}
		end := strings.Index(html[start:], ">")
		if end < 0 {
			t.Fatalf("%s malformed diagnostics tag", set.html)
		}
		if strings.Contains(html[start:start+end], " open") {
			t.Errorf("%s diagnostics must be collapsed by default", set.html)
		}
		assertSuperBotClean(t, set.html, html)

		marker := "SuperBot goal intake"
		idx := strings.Index(js, marker)
		if idx < 0 {
			t.Fatalf("%s missing SuperBot script block marker", set.js)
		}
		jsSlice := js[idx:]
		for _, want := range []string{
			`"/api/superbot"`,
			`"/api/superbot/goals"`,
			`"/api/superbot/goals/confirm"`,
			`"/api/superbot/goals/retry"`,
			`"/api/superbot/goals/replace"`,
			`{goal:goal}`,
			`clarification_answer`,
			`"正在整理目标"`,
			`state_status`, `state_icon`, `state_label`,
			`reason_label`, `reason_meaning`,
			`reminder_label`, `reminder_kind`,
			`dataset.status`, `dataset.icon`,
			`superbotGlyph`,
			`superbotForm.addEventListener("submit"`,
			`superbotNextBtn.addEventListener("click",superbotNextAction)`,
			`next.kind!=="wait"`,
		} {
			if !strings.Contains(jsSlice, want) {
				t.Errorf("%s SuperBot script missing %q", set.js, want)
			}
		}
		if strings.Contains(jsSlice, "data.error") || strings.Contains(jsSlice, "payload.error") {
			t.Errorf("%s SuperBot script must render vocabulary, not raw error codes", set.js)
		}
		// Icon plus text label, not color alone.
		if !strings.Contains(jsSlice, `superbotGlyph(icon)+" "`) {
			t.Errorf("%s SuperBot status must render icon plus label text", set.js)
		}
		assertSuperBotClean(t, set.js+" (SuperBot block)", jsSlice)

		for _, want := range []string{
			`#superbot`, `.superbot-status[data-status="pending"]`, `.superbot-status[data-status="active"]`,
			`.superbot-status[data-status="paused"]`, `.superbot-status[data-status="error"]`,
			`#superbot-diagnostics`, `[hidden]`,
		} {
			if !strings.Contains(css, want) {
				t.Errorf("%s missing SuperBot style %q", set.css, want)
			}
		}
		assertSuperBotClean(t, set.css, css)
	}
}

func TestSuperBotUIAssetsEmbeddedAndServed(t *testing.T) {
	app := NewApp(&Builder{}, nil, nil, "space", nil, AssetHandler())
	rec := httptest.NewRecorder()
	app.Handler().ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/index.html", nil))
	if rec.Code != http.StatusOK {
		t.Fatalf("GET /index.html status=%d", rec.Code)
	}
	html := rec.Body.String()
	if !strings.Contains(html, `id="superbot"`) || !strings.Contains(html, `确认草案`) {
		t.Fatal("embedded index.html missing SuperBot panel")
	}
	res, err := http.Get(httptest.NewServer(app.Handler()).URL + "/app.js")
	if err != nil {
		t.Fatal(err)
	}
	defer res.Body.Close()
	b, err := io.ReadAll(res.Body)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(b), `"/api/superbot/goals/confirm"`) {
		t.Fatal("embedded app.js missing SuperBot handlers")
	}
}

func TestSuperBotProductionWiringInDesktopMain(t *testing.T) {
	main := superbotReadAsset(t, filepath.Join("..", "..", "..", "cmd", "lemonade-desktop", "main.go"))
	for _, want := range []string{
		"func bootstrapLocal(ctx context.Context) (configFile, *control.Service, error)",
		"embeddedControl.SetSuperBotExecutor(client.NewSuperBotExecutor(identity, cfg.SpaceID, adapter.Nodes))",
		"app.SetSuperBotControl(adapter.Control, identity, cfg.SpaceID)",
		"_ = embeddedControl.Close()",
	} {
		if !strings.Contains(main, want) {
			t.Errorf("cmd/lemonade-desktop/main.go missing production wiring %q", want)
		}
	}
}
