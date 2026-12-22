package claude

import (
	"context"
	"encoding/json"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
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
		dir, err := os.MkdirTemp("", "lemonade-fake-claude-")
		if err != nil {
			buildErr = err
			return
		}
		fakeBin = filepath.Join(dir, "fake-claude")
		cmd := exec.Command("go", "build", "-o", fakeBin, "./tests/fakecli/claude")
		cmd.Dir = filepath.Join("..", "..")
		_, err = cmd.CombinedOutput()
		if err != nil {
			buildErr = err
		}
	})
	if buildErr != nil {
		t.Fatalf("build fake claude: %v", buildErr)
	}
	return fakeBin
}

func writeFixture(t *testing.T, dir, rel, content string) string {
	t.Helper()
	path := filepath.Join(dir, rel)
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte(content), 0o600); err != nil {
		t.Fatal(err)
	}
	return path
}

func TestCapabilitiesAndUnsupportedControl(t *testing.T) {
	ad := New("claude")
	got := ad.Capabilities().List()
	if strings.Join(got, ",") != adapter.CapHistoryDiscovery+","+adapter.CapProbe {
		t.Fatalf("caps=%v", got)
	}
	if _, err := ad.StartSession(context.Background(), "ses", nil); !isCode(err, domain.CodeUnsupportedCapability) {
		t.Fatalf("start err=%v", err)
	}
	if err := ad.Pause(context.Background(), "ses"); !isCode(err, domain.CodeUnsupportedCapability) {
		t.Fatalf("pause err=%v", err)
	}
}

func TestProbeStatesAndSecret(t *testing.T) {
	bin := testBin(t)
	cfgDir := t.TempDir()
	t.Setenv("CLAUDE_CONFIG_DIR", cfgDir)
	logFile := filepath.Join(t.TempDir(), "claude.log")
	t.Setenv("FAKE_CLAUDE_LOG_FILE", logFile)
	secret := "claude-secret-sentinel-123"
	t.Setenv("FAKE_CLAUDE_SECRET", secret)
	t.Setenv("FAKE_CLAUDE_AGENTS_JSON", `[{"id":"agt-1","name":"Background","model":"claude-fake-model","secret":"`+secret+`"}]`)
	writeFixture(t, cfgDir, "projects/proj/s1.jsonl", strings.Join([]string{
		`{"type":"assistant","sessionId":"s1","cwd":"/tmp/p","timestamp":"2026-01-02T03:04:05Z","message":{"role":"assistant","model":"claude-jsonl-model","content":[{"type":"text","text":"hi"}]}}`,
		`{"type":"assistant","sessionId":"s1","timestamp":1767323045,"message":{"role":"assistant","model":"claude-jsonl-model","content":[{"type":"text","text":"again"}]}}`,
	}, "\n")+"\n")
	ad := New(bin)
	res, err := ad.Probe(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	if res.Status != adapter.ProbeStatusAvailable || !res.Available || res.Version != "2.1.339 (Claude Code) fake" {
		t.Fatalf("probe=%+v", res)
	}
	if len(res.Models) != 2 || res.Models[0].ID != "claude-fake-model" || res.Models[1].ID != "claude-handshake-model" {
		t.Fatalf("models=%+v", res.Models)
	}
	if res.ModelSelection != "cli_default" || len(res.Restrictions) != 2 {
		t.Fatalf("meta=%+v", res)
	}
	raw, _ := json.Marshal(res)
	if strings.Contains(string(raw), secret) {
		t.Fatalf("probe leaked secret: %s", raw)
	}
	logData, _ := os.ReadFile(logFile)
	if strings.Contains(string(logData), "doctor") {
		t.Fatalf("doctor was invoked: %s", logData)
	}
	if !strings.Contains(string(logData), "auth status") || !strings.Contains(string(logData), "agents --json --all") || !strings.Contains(string(logData), "--permission-prompt-tool stdio") {
		t.Fatalf("expected auth/agents/handshake invocations: %s", logData)
	}

	t.Setenv("FAKE_CLAUDE_AUTH_JSON", `{"loggedIn":false,"apiProvider":"none"}`)
	res, err = ad.Probe(context.Background())
	if err != nil || res.Status != adapter.ProbeStatusNeedsAuth || res.ReasonCode != adapter.ReasonNotLoggedIn {
		t.Fatalf("needs_auth=%+v err=%v", res, err)
	}
	t.Setenv("FAKE_CLAUDE_AUTH_FAIL", "1")
	res, err = ad.Probe(context.Background())
	if err != nil || res.Status != adapter.ProbeStatusUnavailable || res.ReasonCode != adapter.ReasonProbeFailed {
		t.Fatalf("auth fail=%+v err=%v", res, err)
	}
	t.Setenv("FAKE_CLAUDE_AUTH_FAIL", "")
	t.Setenv("FAKE_CLAUDE_HANDSHAKE_FAIL", "1")
	res, err = ad.Probe(context.Background())
	if err != nil || res.Status != adapter.ProbeStatusNeedsAuth || res.ReasonCode != adapter.ReasonNotLoggedIn {
		t.Fatalf("handshake fail=%+v err=%v", res, err)
	}
	t.Setenv("FAKE_CLAUDE_HANDSHAKE_FAIL", "")
	t.Setenv("FAKE_CLAUDE_AGENTS_FAIL", "1")
	res, err = ad.Probe(context.Background())
	if err != nil || res.Status != adapter.ProbeStatusUnavailable || res.ReasonCode != adapter.ReasonProbeFailed {
		t.Fatalf("agents fail=%+v err=%v", res, err)
	}
	t.Setenv("FAKE_CLAUDE_AGENTS_FAIL", "")

	missing := New(filepath.Join(t.TempDir(), "missing-claude"))
	res, err = missing.Probe(context.Background())
	if err != nil || res.Status != adapter.ProbeStatusNotInstalled || res.ReasonCode != adapter.ReasonNotInstalled || res.Installed {
		t.Fatalf("missing=%+v err=%v", res, err)
	}
}

func TestObservedMergeAndNormalization(t *testing.T) {
	bin := testBin(t)
	cfgDir := t.TempDir()
	t.Setenv("CLAUDE_CONFIG_DIR", cfgDir)
	t.Setenv("FAKE_CLAUDE_LOG_FILE", "")
	t.Setenv("FAKE_CLAUDE_AGENTS_JSON", `[
		{"id":"s1","name":"Agent Title","model":"claude-fake-model"},
		{"id":"s2","name":"Only Agent","model":"claude-agent-model","updatedAt":1700000000000},
		{"id":"s1","name":"Duplicate"}
	]`)
	jsonl := strings.Join([]string{
		`{"type":"user","sessionId":"s1","cwd":"/tmp/proj","timestamp":"2026-01-02T03:04:05Z","message":{"role":"user","content":"hello first"}}`,
		`{"type":"assistant","sessionId":"s1","timestamp":"2026-01-02T03:04:06Z","message":{"role":"assistant","model":"claude-jsonl-model","content":[{"type":"text","text":"reply text"},{"type":"tool_use","name":"Read","input":{"path":"a.txt"}}]}}`,
		`{"type":"user","sessionId":"s1","timestamp":"2026-01-02T03:04:07Z","message":{"role":"user","content":[{"type":"tool_result","tool_use_id":"t1","content":"file body"}]}}`,
		`{"type":"assistant","sessionId":"s1","timestamp":"2026-01-02T03:04:08Z","permissionDecision":"allow","message":{"role":"assistant","content":"after permission"}}`,
		`not json`,
	}, "\n") + "\n"
	path := writeFixture(t, cfgDir, "projects/proj/s1.jsonl", jsonl)
	writeFixture(t, cfgDir, "projects/proj/agent-sidechain.jsonl", `{"type":"user","sessionId":"side","message":{"role":"user","content":"should skip"}}`+"\n")
	writeFixture(t, cfgDir, "projects/proj/subagents/nested.jsonl", `{"type":"user","sessionId":"nested","message":{"role":"user","content":"should skip nested"}}`+"\n")
	before, _ := os.Stat(path)

	ad := New(bin)
	sessions, err := ad.DiscoverObserved(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	byID := map[string]adapter.ObservedSession{}
	for _, s := range sessions {
		byID[s.NativeSessionID] = s
	}
	if len(byID) != 2 {
		t.Fatalf("sessions=%+v", sessions)
	}
	if _, ok := byID["side"]; ok {
		t.Fatal("sidechain should be skipped")
	}
	if _, ok := byID["nested"]; ok {
		t.Fatal("nested subagents should be skipped")
	}
	s1 := byID["s1"]
	if s1.Adapter != "claude" || s1.Cwd != "/tmp/proj" || s1.Summary != "hello first" || s1.Model != "claude-jsonl-model" {
		t.Fatalf("s1=%+v", s1)
	}
	wantUpdated := time.Date(2026, 1, 2, 3, 4, 8, 0, time.UTC).UnixMilli()
	if s1.UpdatedAt != wantUpdated {
		t.Fatalf("updated=%d want %d", s1.UpdatedAt, wantUpdated)
	}
	if s1.EventCount != 6 || s1.Cursor != "claude:s1:6" || !s1.ReadOnly || s1.RestoreSupported {
		t.Fatalf("s1 meta=%+v", s1)
	}
	s2 := byID["s2"]
	if s2.Title != "Only Agent" || s2.Model != "claude-agent-model" || s2.UpdatedAt != 1700000000000 {
		t.Fatalf("s2=%+v", s2)
	}

	detail, err := ad.ReadObserved(context.Background(), "s1")
	if err != nil {
		t.Fatal(err)
	}
	if len(detail.Events) != 6 {
		t.Fatalf("events=%+v", detail.Events)
	}
	kinds := make([]string, len(detail.Events))
	for i, e := range detail.Events {
		if e.Seq != uint64(i+1) || e.Cursor != "claude:s1:"+strconv.Itoa(i+1) {
			t.Fatalf("event seq/cursor %+v", e)
		}
		kinds[i] = e.Kind
	}
	wantKinds := []string{
		adapter.ObservedKindMessageUser, adapter.ObservedKindMessageAssistant, adapter.ObservedKindToolCall,
		adapter.ObservedKindToolResult, adapter.ObservedKindApprovalSettled, adapter.ObservedKindMessageAssistant,
	}
	if strings.Join(kinds, ",") != strings.Join(wantKinds, ",") {
		t.Fatalf("kinds=%v", kinds)
	}
	if detail.Events[2].ToolName != "Read" || detail.Events[3].ToolName != "t1" {
		t.Fatalf("tool events=%+v", detail.Events)
	}
	if detail.Events[4].ApprovalStatus != "allow" || detail.Events[4].ApprovalStatus == "pending" {
		t.Fatalf("approval settled=%+v", detail.Events[4])
	}
	if !detail.ReadOnly || len(detail.Capabilities) != 0 || detail.EventCount != 6 {
		t.Fatalf("detail meta=%+v", detail.ObservedSession)
	}
	after, _ := os.Stat(path)
	if before.ModTime() != after.ModTime() || before.Size() != after.Size() {
		t.Fatal("fixture modified")
	}
	data, _ := os.ReadFile(path)
	if string(data) != jsonl {
		t.Fatal("fixture content changed")
	}
}

func TestObservedLogsFallbackAndNotFound(t *testing.T) {
	bin := testBin(t)
	cfgDir := t.TempDir()
	t.Setenv("CLAUDE_CONFIG_DIR", cfgDir)
	t.Setenv("FAKE_CLAUDE_LOG_FILE", "")
	t.Setenv("FAKE_CLAUDE_AGENTS_JSON", `[{"id":"agent-only","name":"Agent Only"}]`)
	big := strings.Repeat("z", maxEventText+5000)
	t.Setenv("FAKE_CLAUDE_LOGS_TEXT", big)
	ad := New(bin)
	detail, err := ad.ReadObserved(context.Background(), "agent-only")
	if err != nil {
		t.Fatal(err)
	}
	if len(detail.Events) != 1 || detail.Events[0].Kind != adapter.ObservedKindTerminalOutput {
		t.Fatalf("events=%+v", detail.Events)
	}
	if len(detail.Events[0].Text) != maxEventText {
		t.Fatalf("terminal output not truncated: %d", len(detail.Events[0].Text))
	}
	t.Setenv("FAKE_CLAUDE_LOGS_TEXT", "")
	_, err = ad.ReadObserved(context.Background(), "agent-only")
	if !isCode(err, domain.CodeNotFound) {
		t.Fatalf("missing logs err=%v", err)
	}
	_, err = ad.ReadObserved(context.Background(), "does-not-exist")
	if !isCode(err, domain.CodeNotFound) {
		t.Fatalf("unknown err=%v", err)
	}
}

func TestBoundedFilesAndLines(t *testing.T) {
	bin := testBin(t)
	cfgDir := t.TempDir()
	t.Setenv("CLAUDE_CONFIG_DIR", cfgDir)
	t.Setenv("FAKE_CLAUDE_LOG_FILE", "")
	t.Setenv("FAKE_CLAUDE_AGENTS_JSON", `[]`)
	// 210 files: only 200 should be considered.
	for i := 0; i < 210; i++ {
		rel := filepath.Join("projects", "p", "f"+itoa(i)+".jsonl")
		writeFixture(t, cfgDir, rel, `{"type":"user","sessionId":"f`+itoa(i)+`","message":{"role":"user","content":"x"}}`+"\n")
	}
	ad := New(bin)
	sessions, err := ad.DiscoverObserved(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	if len(sessions) != maxFiles {
		t.Fatalf("files cap=%d", len(sessions))
	}
}

func itoa(n int) string {
	if n == 0 {
		return "0"
	}
	var b [8]byte
	i := len(b)
	for n > 0 {
		i--
		b[i] = byte('0' + n%10)
		n /= 10
	}
	return string(b[i:])
}

func isCode(err error, code string) bool {
	if err == nil {
		return false
	}
	de, ok := domain.AsError(err)
	return ok && de.Code == code
}
