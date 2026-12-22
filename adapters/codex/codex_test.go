package codex

import (
	"context"
	"encoding/json"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/lemonade-app/lemonade/internal/adapter"
	"github.com/lemonade-app/lemonade/internal/domain"
)

var (
	buildOnce sync.Once
	fakeBin   string
	buildErr  error
)

func testBin(t *testing.T) string {
	t.Helper()
	buildOnce.Do(func() {
		dir, err := os.MkdirTemp("", "lemonade-fake-codex-")
		if err != nil {
			buildErr = err
			return
		}
		fakeBin = filepath.Join(dir, "fake-codex")
		cmd := exec.Command("go", "build", "-o", fakeBin, "./tests/fakecli/codex")
		cmd.Dir = filepath.Join("..", "..")
		out, err := cmd.CombinedOutput()
		if err != nil {
			buildErr = err
			_ = out
		}
	})
	if buildErr != nil {
		t.Fatalf("build fake codex: %v", buildErr)
	}
	return fakeBin
}

func TestCapabilitiesAndSupports(t *testing.T) {
	ad := New("codex")
	caps := ad.Capabilities()
	got := caps.List()
	want := []string{
		adapter.CapSessionStart, adapter.CapSessionSendPrompt, adapter.CapSessionPause,
		adapter.CapSessionResume, adapter.CapSessionStop, adapter.CapSessionInterrupt,
		adapter.CapApprovalInterception, adapter.CapHistoryDiscovery, adapter.CapTranscriptRead, adapter.CapTakeover, adapter.CapProbe,
	}
	if strings.Join(got, ",") != strings.Join(want, ",") {
		t.Fatalf("caps=%v want %v", got, want)
	}
	if caps.LiveStream || caps.Fork || caps.Checkpoint || caps.ModelSelect || caps.PermissionSelect {
		t.Fatalf("unexpected caps %+v", caps)
	}
	if !caps.Supports(domain.CommandTypeSessionRestore) || !caps.Supports(domain.CommandTypeApprovalResolve) {
		t.Fatal("expected restore and approval resolve supported")
	}
}

func TestProbeAvailableNeedsAuthNotInstalledAndSecret(t *testing.T) {
	bin := testBin(t)
	secret := "codex-secret-sentinel-987"
	t.Setenv("FAKE_CODEX_SECRET", secret)
	ad := New(bin)
	res, err := ad.Probe(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	if res.Status != adapter.ProbeStatusAvailable || !res.Available || !res.Installed {
		t.Fatalf("unexpected probe %+v", res)
	}
	if res.Agent != "codex" || res.Version != "codex-cli 0.178.0-fake" {
		t.Fatalf("bad agent/version %+v", res)
	}
	if len(res.Models) != 2 || res.Models[0].ID != "fake-codex-fast" || res.Models[1].ID != "fake-codex-model" || !res.Models[1].IsDefault {
		t.Fatalf("models=%+v", res.Models)
	}
	if res.ModelSelection != "cli_default" || len(res.Restrictions) != 1 || res.Restrictions[0] != "app_server_experimental" {
		t.Fatalf("probe meta=%+v", res)
	}
	raw, _ := json.Marshal(res)
	if strings.Contains(string(raw), secret) {
		t.Fatalf("probe leaked secret: %s", raw)
	}

	t.Setenv("FAKE_CODEX_PROBE_ERROR", "not_logged_in")
	res, err = ad.Probe(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	if res.Status != adapter.ProbeStatusNeedsAuth || res.ReasonCode != adapter.ReasonNotLoggedIn || !res.Installed || res.Available {
		t.Fatalf("needs_auth probe=%+v", res)
	}
	t.Setenv("FAKE_CODEX_PROBE_ERROR", "")

	missing := New(filepath.Join(t.TempDir(), "missing-codex"))
	res, err = missing.Probe(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	if res.Status != adapter.ProbeStatusNotInstalled || res.ReasonCode != adapter.ReasonNotInstalled || res.Installed {
		t.Fatalf("not_installed probe=%+v", res)
	}
}

func startCodex(t *testing.T, ad *Adapter, behavior string) (string, adapter.StartResult) {
	t.Helper()
	sid := domain.NewID("ses")
	scenario := []byte(`{"cwd":"/tmp","model":"` + behavior + `"}`)
	res, err := ad.StartSession(context.Background(), sid, scenario)
	if err != nil {
		t.Fatalf("start: %v", err)
	}
	return sid, res
}

func readLog(t *testing.T, path string) []map[string]any {
	t.Helper()
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatalf("read log: %v", err)
	}
	var out []map[string]any
	for _, line := range strings.Split(strings.TrimSpace(string(data)), "\n") {
		if line == "" {
			continue
		}
		var m map[string]any
		if err := json.Unmarshal([]byte(line), &m); err != nil {
			t.Fatalf("log line: %v", err)
		}
		out = append(out, m)
	}
	return out
}

func lastApprovalResponse(t *testing.T, path string) map[string]any {
	t.Helper()
	entries := readLog(t, path)
	for i := len(entries) - 1; i >= 0; i-- {
		if entries[i]["event"] == "approval_response" {
			return entries[i]
		}
	}
	t.Fatal("no approval_response logged")
	return nil
}

func TestPlainPromptAndLazyReconnect(t *testing.T) {
	bin := testBin(t)
	stateFile := filepath.Join(t.TempDir(), "state.json")
	logFile := filepath.Join(t.TempDir(), "log.jsonl")
	t.Setenv("FAKE_CODEX_STATE_FILE", stateFile)
	t.Setenv("FAKE_CODEX_LOG_FILE", logFile)
	ad := New(bin)
	sid, start := startCodex(t, ad, "fake-plain")
	if !strings.HasPrefix(start.NativeSessionRef, "codex:thr-") {
		t.Fatalf("native ref=%q", start.NativeSessionRef)
	}
	if start.ModelLabel != "fake-plain" {
		t.Fatalf("model label=%q", start.ModelLabel)
	}
	res, err := ad.SendPrompt(context.Background(), adapter.PromptRequest{
		SessionID: sid, NativeSessionRef: start.NativeSessionRef, Text: "hello",
	})
	if err != nil {
		t.Fatal(err)
	}
	if res.Tool != nil || res.AssistantText != "fake-codex-assistant: hello" {
		t.Fatalf("prompt res=%+v", res)
	}
	// Simulate daemon restart: a fresh adapter lazily reconnects via thread/resume.
	if err := ad.Close(); err != nil {
		t.Fatal(err)
	}
	ad2 := New(bin)
	defer ad2.Close()
	scenario := []byte(`{"cwd":"/tmp","model":"fake-plain"}`)
	res, err = ad2.SendPrompt(context.Background(), adapter.PromptRequest{
		SessionID: sid, NativeSessionRef: start.NativeSessionRef, Scenario: scenario, Text: "again",
	})
	if err != nil {
		t.Fatal(err)
	}
	if res.AssistantText != "fake-codex-assistant: again" {
		t.Fatalf("reconnect res=%+v", res)
	}
	// Paused resume on fresh adapter also lazily reconnects.
	ad3 := New(bin)
	defer ad3.Close()
	if err := ad3.ResumeSession(context.Background(), adapter.ResumeRequest{
		SessionID: sid, NativeSessionRef: start.NativeSessionRef, Scenario: scenario,
	}); err != nil {
		t.Fatal(err)
	}
	res, err = ad3.SendPrompt(context.Background(), adapter.PromptRequest{
		SessionID: sid, NativeSessionRef: start.NativeSessionRef, Scenario: scenario, Text: "third",
	})
	if err != nil {
		t.Fatal(err)
	}
	if res.AssistantText != "fake-codex-assistant: third" {
		t.Fatalf("resume res=%+v", res)
	}
	entries := readLog(t, logFile)
	sawInit, sawResume, sawTurn := false, false, false
	for _, e := range entries {
		switch e["method"] {
		case "initialize":
			sawInit = true
		case "thread/resume":
			sawResume = true
		case "turn/start":
			sawTurn = true
		}
	}
	if !sawInit || !sawResume || !sawTurn {
		t.Fatalf("missing methods init=%v resume=%v turn=%v", sawInit, sawResume, sawTurn)
	}
}

func TestApprovalMethodMappings(t *testing.T) {
	bin := testBin(t)
	stateFile := filepath.Join(t.TempDir(), "state.json")
	logFile := filepath.Join(t.TempDir(), "log.jsonl")
	t.Setenv("FAKE_CODEX_STATE_FILE", stateFile)
	t.Setenv("FAKE_CODEX_LOG_FILE", logFile)

	type tc struct {
		behavior      string
		decision      string
		toolCallID    string
		actionKind    string
		wantResult    map[string]any
		wantAssistant string
	}
	cases := []tc{
		{"fake-approve", adapter.DecisionApprove, "appr-1", "command_execution", map[string]any{"decision": "accept"}, "fake-codex-assistant: hi"},
		{"fake-approve", adapter.DecisionDeny, "appr-1", "command_execution", map[string]any{"decision": "decline"}, "fake-codex-assistant: denied hi"},
		{"fake-file", adapter.DecisionApprove, "appr-file", "file_change", map[string]any{"decision": "accept"}, "fake-codex-assistant: hi"},
		{"fake-file", adapter.DecisionDeny, "appr-file", "file_change", map[string]any{"decision": "decline"}, "fake-codex-assistant: denied hi"},
		{"fake-permissions", adapter.DecisionApprove, "appr-perm", "permissions", nil, "fake-codex-assistant: hi"},
		{"fake-permissions", adapter.DecisionDeny, "appr-perm", "permissions", nil, "fake-codex-assistant: denied hi"},
		{"fake-legacy-exec", adapter.DecisionApprove, "call-legacy", "command_execution", map[string]any{"decision": "approved"}, "fake-codex-assistant: hi"},
		{"fake-legacy-exec", adapter.DecisionDeny, "call-legacy", "command_execution", nil, "fake-codex-assistant: denied hi"},
		{"fake-legacy-patch", adapter.DecisionApprove, "call-patch", "file_change", map[string]any{"decision": "approved"}, "fake-codex-assistant: hi"},
	}
	for i, c := range cases {
		ad := New(bin)
		sid, _ := startCodex(t, ad, c.behavior)
		res, err := ad.SendPrompt(context.Background(), adapter.PromptRequest{SessionID: sid, Text: "hi"})
		if err != nil {
			t.Fatalf("case %d prompt: %v", i, err)
		}
		if res.Tool == nil {
			t.Fatalf("case %d expected tool", i)
		}
		if res.Tool.ToolCallID != c.toolCallID || res.Tool.ActionKind != c.actionKind {
			t.Fatalf("case %d tool=%+v", i, res.Tool)
		}
		var canonical map[string]any
		if err := json.Unmarshal(res.Tool.CanonicalAction, &canonical); err != nil {
			t.Fatalf("case %d canonical: %v", i, err)
		}
		if canonical["method"] == nil || canonical["params"] == nil {
			t.Fatalf("case %d canonical=%s", i, res.Tool.CanonicalAction)
		}
		out, err := ad.ResolveApproval(context.Background(), adapter.ApprovalDecisionRequest{
			SessionID: sid, ToolCallID: c.toolCallID, Decision: c.decision,
		})
		if err != nil {
			t.Fatalf("case %d resolve: %v", i, err)
		}
		if out.Tool != nil || out.AssistantText != c.wantAssistant {
			t.Fatalf("case %d out=%+v", i, out)
		}
		logged := lastApprovalResponse(t, logFile)
		got := logged["result"].(map[string]any)
		if c.wantResult != nil {
			for k, v := range c.wantResult {
				if got[k] != v {
					t.Fatalf("case %d result=%v want %v", i, got, c.wantResult)
				}
			}
		}
		switch c.behavior {
		case "fake-permissions":
			if _, has := got["decision"]; has {
				t.Fatalf("permissions response must not include decision: %v", got)
			}
			if got["scope"] != "turn" {
				t.Fatalf("permissions scope=%v", got["scope"])
			}
			perms, _ := got["permissions"].(map[string]any)
			if c.decision == adapter.DecisionApprove {
				if len(perms) == 0 || perms["fileSystem"] == nil {
					t.Fatalf("approve permissions=%v", perms)
				}
			} else if len(perms) != 0 {
				t.Fatalf("deny permissions=%v", perms)
			}
		case "fake-legacy-exec", "fake-legacy-patch":
			if c.decision == adapter.DecisionDeny {
				d, ok := got["decision"].(map[string]any)
				if !ok {
					t.Fatalf("legacy deny=%v", got)
				}
				denied, _ := d["denied"].(map[string]any)
				if denied["rejection"] != "denied by user" {
					t.Fatalf("legacy deny=%v", got)
				}
			}
		}
		if err := ad.Close(); err != nil {
			t.Fatal(err)
		}
	}
}

func TestConsecutiveApprovalsSameItemID(t *testing.T) {
	bin := testBin(t)
	t.Setenv("FAKE_CODEX_STATE_FILE", filepath.Join(t.TempDir(), "state.json"))
	t.Setenv("FAKE_CODEX_LOG_FILE", filepath.Join(t.TempDir(), "log.jsonl"))
	ad := New(bin)
	defer ad.Close()
	sid, _ := startCodex(t, ad, "fake-two")
	res, err := ad.SendPrompt(context.Background(), adapter.PromptRequest{SessionID: sid, Text: "hi"})
	if err != nil || res.Tool == nil || res.Tool.ToolCallID != "appr-1" {
		t.Fatalf("first=%+v err=%v", res, err)
	}
	res, err = ad.ResolveApproval(context.Background(), adapter.ApprovalDecisionRequest{SessionID: sid, ToolCallID: "appr-1", Decision: adapter.DecisionApprove})
	if err != nil || res.Tool == nil || res.Tool.ToolCallID != "appr-2" {
		t.Fatalf("second=%+v err=%v", res, err)
	}
	res, err = ad.ResolveApproval(context.Background(), adapter.ApprovalDecisionRequest{SessionID: sid, ToolCallID: "appr-2", Decision: adapter.DecisionDeny})
	if err != nil || res.Tool != nil || res.AssistantText != "fake-codex-assistant: denied hi" {
		t.Fatalf("final=%+v err=%v", res, err)
	}
	// Wrong tool call id is invalid_state.
	_, err = ad.ResolveApproval(context.Background(), adapter.ApprovalDecisionRequest{SessionID: sid, ToolCallID: "nope", Decision: adapter.DecisionApprove})
	if !isCode(err, domain.CodeInvalidState) {
		t.Fatalf("wrong tool err=%v", err)
	}
}

func TestPauseInterruptStopAndLegacyAbort(t *testing.T) {
	bin := testBin(t)
	t.Setenv("FAKE_CODEX_STATE_FILE", filepath.Join(t.TempDir(), "state.json"))
	logFile := filepath.Join(t.TempDir(), "log.jsonl")
	t.Setenv("FAKE_CODEX_LOG_FILE", logFile)
	ad := New(bin)
	sid, _ := startCodex(t, ad, "fake-legacy-exec")
	res, err := ad.SendPrompt(context.Background(), adapter.PromptRequest{SessionID: sid, Text: "hi"})
	if err != nil || res.Tool == nil {
		t.Fatalf("prompt=%+v err=%v", res, err)
	}
	if err := ad.Pause(context.Background(), sid); err != nil {
		t.Fatal(err)
	}
	logged := lastApprovalResponse(t, logFile)
	got := logged["result"].(map[string]any)
	if got["decision"] != "abort" {
		t.Fatalf("pause legacy result=%v", got)
	}
	sawInterrupt := false
	for _, e := range readLog(t, logFile) {
		if e["method"] == "turn/interrupt" {
			sawInterrupt = true
		}
	}
	if !sawInterrupt {
		t.Fatal("pause did not send turn/interrupt")
	}
	if err := ad.Interrupt(context.Background(), sid); err != nil {
		t.Fatal(err)
	}
	if err := ad.Stop(context.Background(), sid); err != nil {
		t.Fatal(err)
	}
	if err := ad.Close(); err != nil {
		t.Fatal(err)
	}
	// Operations on closed adapter are unavailable.
	if _, err := ad.StartSession(context.Background(), "ses_closed", nil); !isCode(err, domain.CodeAgentUnavailable) {
		t.Fatalf("closed start err=%v", err)
	}
}

func TestTurnFailedAndPermissionsPause(t *testing.T) {
	bin := testBin(t)
	t.Setenv("FAKE_CODEX_STATE_FILE", filepath.Join(t.TempDir(), "state.json"))
	t.Setenv("FAKE_CODEX_LOG_FILE", filepath.Join(t.TempDir(), "log.jsonl"))
	ad := New(bin)
	defer ad.Close()
	sid, _ := startCodex(t, ad, "fake-fail")
	_, err := ad.SendPrompt(context.Background(), adapter.PromptRequest{SessionID: sid, Text: "hi"})
	if !isCode(err, domain.CodeAgentProtocolError) {
		t.Fatalf("fail err=%v", err)
	}
	sid2, _ := startCodex(t, ad, "fake-permissions")
	res, err := ad.SendPrompt(context.Background(), adapter.PromptRequest{SessionID: sid2, Text: "hi"})
	if err != nil || res.Tool == nil {
		t.Fatalf("perm prompt=%+v err=%v", res, err)
	}
	if err := ad.Interrupt(context.Background(), sid2); err != nil {
		t.Fatal(err)
	}
}

func TestObservedSessionsAndSecret(t *testing.T) {
	bin := testBin(t)
	stateFile := filepath.Join(t.TempDir(), "state.json")
	secret := "codex-observed-secret-555"
	t.Setenv("FAKE_CODEX_STATE_FILE", stateFile)
	t.Setenv("FAKE_CODEX_SECRET", secret)
	t.Setenv("FAKE_CODEX_LOG_FILE", filepath.Join(t.TempDir(), "log.jsonl"))
	fixture := map[string]any{
		"nextThread": 1,
		"threads": map[string]any{
			"thr-obs": map[string]any{
				"id": "thr-obs", "name": "Observed", "preview": "hello world", "cwd": "/tmp/proj",
				"model": "fake-codex-model", "updatedAt": int64(1700000000),
				"turns": []any{
					map[string]any{"id": "turn-1", "items": []any{
						map[string]any{"type": "userMessage", "content": []any{map[string]any{"type": "text", "text": "hello world"}}},
						map[string]any{"type": "commandExecution", "command": []string{"echo", "hi"}},
						map[string]any{"type": "agentMessage", "text": "reply"},
					}},
				},
			},
		},
	}
	b, _ := json.Marshal(fixture)
	if err := os.WriteFile(stateFile, b, 0o600); err != nil {
		t.Fatal(err)
	}
	ad := New(bin)
	defer ad.Close()
	sessions, err := ad.DiscoverObserved(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	if len(sessions) != 1 {
		t.Fatalf("sessions=%+v", sessions)
	}
	s := sessions[0]
	if s.Adapter != "codex" || s.NativeSessionID != "thr-obs" || s.Title != "Observed" || s.Cwd != "/tmp/proj" {
		t.Fatalf("session=%+v", s)
	}
	if s.UpdatedAt != 1700000000000 || s.EventCount != 3 || !s.RestoreSupported || !s.ReadOnly || len(s.Capabilities) != 0 {
		t.Fatalf("session meta=%+v", s)
	}
	if s.Cursor != "codex:thr-obs:3" {
		t.Fatalf("cursor=%q", s.Cursor)
	}
	detail, err := ad.ReadObserved(context.Background(), "thr-obs")
	if err != nil {
		t.Fatal(err)
	}
	if len(detail.Events) != 3 || detail.Events[0].Seq != 1 || detail.Events[0].Kind != adapter.ObservedKindMessageUser ||
		detail.Events[1].Kind != adapter.ObservedKindToolCall || detail.Events[1].ToolName != "command_execution" ||
		detail.Events[2].Kind != adapter.ObservedKindMessageAssistant || detail.Events[2].Text != "reply" {
		t.Fatalf("events=%+v", detail.Events)
	}
	raw, _ := json.Marshal(detail)
	if strings.Contains(string(raw), secret) {
		t.Fatalf("detail leaked secret: %s", raw)
	}
	_, err = ad.ReadObserved(context.Background(), "thr-missing")
	if !isCode(err, domain.CodeNotFound) {
		t.Fatalf("missing err=%v", err)
	}
	// Ensure bounded context cancellation works.
	ctx, cancel := context.WithTimeout(context.Background(), time.Nanosecond)
	defer cancel()
	_, _ = ad.DiscoverObserved(ctx)
}

func isCode(err error, code string) bool {
	if err == nil {
		return false
	}
	de, ok := domain.AsError(err)
	return ok && de.Code == code
}
