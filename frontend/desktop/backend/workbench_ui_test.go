package desktop

import (
	"bytes"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func readUIAsset(t *testing.T, path string) string {
	t.Helper()
	b, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	return string(b)
}

func TestWorkbenchUISourceMatchesEmbeddedAssets(t *testing.T) {
	for _, name := range []string{"index.html", "app.css", "app.js"} {
		src, err := os.ReadFile(filepath.Join("..", "src", name))
		if err != nil {
			t.Fatal(err)
		}
		asset, err := os.ReadFile(filepath.Join("assets", name))
		if err != nil {
			t.Fatal(err)
		}
		if !bytes.Equal(src, asset) {
			t.Errorf("%s differs between src and embedded assets", name)
		}
	}
}

func TestWorkbenchUIHasNoPrototypeSamplesOrDemoLogic(t *testing.T) {
	sets := []struct {
		label string
		html  string
		js    string
		css   string
	}{
		{
			label: "src",
			html:  readUIAsset(t, filepath.Join("..", "src", "index.html")),
			js:    readUIAsset(t, filepath.Join("..", "src", "app.js")),
			css:   readUIAsset(t, filepath.Join("..", "src", "app.css")),
		},
		{
			label: "assets",
			html:  readUIAsset(t, filepath.Join("assets", "index.html")),
			js:    readUIAsset(t, filepath.Join("assets", "app.js")),
			css:   readUIAsset(t, filepath.Join("assets", "app.css")),
		},
	}
	banned := []string{
		"登录校验排查", "回归测试生成", "发布说明整理", "依赖升级记录",
		"修复登录失败并补齐回归测试", "补充登录限流回归测试", "支付重构排查",
		"每日回归巡检", "周报整理", "夜间全量测试",
		"原型预览", "原型演示", "原型示例", "方案 B · 深化", "模式切换未接入真实会话",
		"不接入模型 Provider · 不使用 API Key", "npm test",
		"data-demo-", "data-demo-action", "data-demo-chip",
		"data-b-import", "data-b-import-cancel", "data-b-import-confirm",
		"data-b-open-ticket", "data-bypass-confirm", "data-bypass-cancel",
		"b-bypass-modal", "variant-a", "variant-b", "variant-c",
		"proto-bar", "data-set-variant", "selectVariant",
		"const SESSIONS", "const AGENTS", "const modeState", "const ticketState",
		"const TICKETS", "demoAction", "静态示例", "演示成功",
	}
	for _, set := range sets {
		for name, content := range map[string]string{"index.html": set.html, "app.js": set.js, "app.css": set.css} {
			lower := strings.ToLower(content)
			for _, term := range banned {
				if strings.Contains(lower, strings.ToLower(term)) {
					t.Errorf("%s/%s contains prototype or demo term %q", set.label, name, term)
				}
			}
		}
		if strings.Contains(set.js, "innerHTML") {
			t.Errorf("%s/app.js must render backend text with DOM APIs, not innerHTML", set.label)
		}
		for _, term := range []string{`type="password"`, "api key", "api_key", "provider", "密钥", "private_key", "model_key"} {
			if strings.Contains(strings.ToLower(set.html), term) {
				t.Errorf("%s/index.html contains forbidden credential or provider term %q", set.label, term)
			}
		}
		if strings.Contains(strings.ToLower(set.html), "provider") || strings.Contains(strings.ToLower(set.js), "provider") {
			t.Errorf("%s UI must not mention provider", set.label)
		}
	}
}

func TestWorkbenchUIWiresRealBackendContracts(t *testing.T) {
	js := readUIAsset(t, filepath.Join("..", "src", "app.js"))
	html := readUIAsset(t, filepath.Join("..", "src", "index.html"))
	css := readUIAsset(t, filepath.Join("..", "src", "app.css"))

	for _, want := range []string{
		`"/api/workbench"`,
		`"/api/session-detail?session_id="`,
		`"/api/commands"`,
		`"/api/command-result?command_id="`,
		`"/api/goal-review"`,
		`"/api/goal-review?key="`,
		`"/api/superbot"`,
		`"/api/add-machine"`,
		`"/api/add-machine/target"`,
		`"/api/add-machine/confirm"`,
		`"/api/add-machine/diagnostics"`,
		`"start_session"`,
		`"import_session"`,
		`"send_prompt"`,
		`"approve"`,
		`"reject"`,
		`"pause"`,
		`"resume"`,
		`"stop"`,
		`"interrupt"`,
		`"sandbox"`,
		`approval_policy`,
		`approval_id`,
		`restore_supported`,
		`session_notices`,
		`capability_notes`,
		`observed_events`,
		`observed_session`,
		`detail_status`,
		`unavailable_reason`,
		`schedule_note`,
		`is_observed`,
		`read_only`,
	} {
		if !strings.Contains(js, want) {
			t.Errorf("app.js missing real backend contract %s", want)
		}
	}

	for _, want := range []string{
		"只读观察", "这是已有会话，只能查看", "当前不支持导入",
		"未接入", "高风险", "影响：", "后果：", "撤销性：",
		"当前版本不提供创建或开关",
	} {
		if !strings.Contains(js, want) {
			t.Errorf("app.js missing user-facing truth copy %q", want)
		}
	}
	if !strings.Contains(html, "只使用本机已安装的 Agent CLI 与已配置模型") {
		t.Error("index.html missing BYOK footnote")
	}

	if !strings.Contains(js, `data-risk-cancel`) || !strings.Contains(js, `closeRiskModal(false)`) {
		t.Error("risk modal must cancel without applying the dangerous choice")
	}
	if !strings.Contains(js, `event.key!=="Escape"`) {
		t.Error("popover and risk modal must close on Escape")
	}
	if !strings.Contains(js, "connectionStatusText") || !strings.Contains(js, "connectionPathText") || strings.Contains(js, "d.reason_code") {
		t.Error("add-machine diagnostics must map raw state to user-facing copy and avoid raw reason codes")
	}
	if !strings.Contains(js, `res.state||res.status`) || !strings.Contains(js, `pr.status===404`) {
		t.Error("command polling must read authoritative state and handle not_found")
	}
	if strings.Contains(js, `setStatus("success","已提交`) || strings.Contains(js, `showToast("已批准`) {
		t.Error("UI must not fake success")
	}
	if strings.Contains(js, "data.error") || strings.Contains(js, "payload.error") {
		t.Error("UI must not display raw error fields")
	}

	for _, want := range []string{
		`<section id="superbot"`,
		`<details id="diagnostics">`,
		`<details id="superbot-diagnostics">`,
		`id="mode-popover"`,
		`id="risk-modal"`,
		`id="goal-review"`,
		`data-mode-open="claude"`,
		`data-mode-open="opencode"`,
		`data-mode-open="codex"`,
		`data-session-filter="observed"`,
		`id="view-schedule"`,
		`id="view-agents"`,
		`id="view-review"`,
		`id="detail"`,
	} {
		if !strings.Contains(html, want) {
			t.Errorf("index.html missing contract %s", want)
		}
	}
	if strings.Contains(html, `<details id="diagnostics" open`) || strings.Contains(html, `<details id="superbot-diagnostics" open`) {
		t.Error("diagnostics must be collapsed by default")
	}
	if strings.Contains(strings.ToLower(html), "<script>") || strings.Contains(strings.ToLower(html), "onclick=") {
		t.Error("index.html must not inline scripts")
	}

	for _, want := range []string{
		"#101513", "@media", "prefers-reduced-motion",
		".b-view[hidden]", ".b-mode-option:disabled", ".b-readonly-note",
	} {
		if !strings.Contains(css, want) {
			t.Errorf("app.css missing %q", want)
		}
	}
	if strings.Contains(strings.ToLower(css), "provider") {
		t.Error("app.css must not mention provider")
	}
}
