package opencode

import (
	"context"
	"encoding/json"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync"
	"testing"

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
		dir, err := os.MkdirTemp("", "lemonade-fake-opencode-")
		if err != nil {
			buildErr = err
			return
		}
		fakeBin = filepath.Join(dir, "fake-opencode")
		cmd := exec.Command("go", "build", "-o", fakeBin, "./tests/fakecli/opencode")
		cmd.Dir = filepath.Join("..", "..")
		if _, err := cmd.CombinedOutput(); err != nil {
			buildErr = err
		}
	})
	if buildErr != nil {
		t.Fatalf("build fake opencode: %v", buildErr)
	}
	return fakeBin
}

func TestCapabilitiesAndUnsupportedControl(t *testing.T) {
	ad := New("opencode")
	if strings.Join(ad.Capabilities().List(), ",") != adapter.CapHistoryDiscovery+","+adapter.CapProbe {
		t.Fatalf("caps=%v", ad.Capabilities().List())
	}
	if _, err := ad.StartSession(context.Background(), "ses", nil); !isCode(err, domain.CodeUnsupportedCapability) {
		t.Fatalf("start err=%v", err)
	}
	if err := ad.Stop(context.Background(), "ses"); !isCode(err, domain.CodeUnsupportedCapability) {
		t.Fatalf("stop err=%v", err)
	}
}

func TestProbeStatesAndSecret(t *testing.T) {
	bin := testBin(t)
	secret := "opencode-secret-sentinel-456"
	t.Setenv("FAKE_OPENCODE_SECRET", secret)
	t.Setenv("FAKE_OPENCODE_MODELS", "fake/opencode-model\nfake/opencode-fast\nfake/opencode-model extra\n")
	ad := New(bin)
	res, err := ad.Probe(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	if res.Status != adapter.ProbeStatusAvailable || !res.Available || res.Version != "2.4.3-fake" {
		t.Fatalf("probe=%+v", res)
	}
	if len(res.Models) != 2 || res.Models[0].ID != "fake/opencode-fast" || res.Models[1].ID != "fake/opencode-model" {
		t.Fatalf("models=%+v", res.Models)
	}
	if res.ModelSelection != "cli_default" || len(res.Restrictions) != 2 || res.Restrictions[0] != "read_only_observation" || res.Restrictions[1] != "acp_when_available" {
		t.Fatalf("meta=%+v", res)
	}
	raw, _ := json.Marshal(res)
	if strings.Contains(string(raw), secret) {
		t.Fatalf("probe leaked secret: %s", raw)
	}
	t.Setenv("FAKE_OPENCODE_MODELS_FAIL", "not logged in, run auth login")
	res, err = ad.Probe(context.Background())
	if err != nil || res.Status != adapter.ProbeStatusNeedsAuth || res.ReasonCode != adapter.ReasonNotLoggedIn {
		t.Fatalf("needs_auth=%+v err=%v", res, err)
	}
	t.Setenv("FAKE_OPENCODE_MODELS_FAIL", "boom")
	res, err = ad.Probe(context.Background())
	if err != nil || res.Status != adapter.ProbeStatusUnavailable || res.ReasonCode != adapter.ReasonProbeFailed {
		t.Fatalf("unavailable=%+v err=%v", res, err)
	}
	t.Setenv("FAKE_OPENCODE_MODELS_FAIL", "")
	t.Setenv("FAKE_OPENCODE_ACP_AUTH_FAIL", "1")
	res, err = ad.Probe(context.Background())
	if err != nil || res.Status != adapter.ProbeStatusNeedsAuth || res.ReasonCode != adapter.ReasonNotLoggedIn {
		t.Fatalf("acp auth fail=%+v err=%v", res, err)
	}
	t.Setenv("FAKE_OPENCODE_ACP_AUTH_FAIL", "")
	t.Setenv("FAKE_OPENCODE_ACP_FAIL", "1")
	res, err = ad.Probe(context.Background())
	if err != nil || res.Status != adapter.ProbeStatusUnavailable || res.ReasonCode != adapter.ReasonProbeFailed {
		t.Fatalf("acp fail=%+v err=%v", res, err)
	}
	t.Setenv("FAKE_OPENCODE_ACP_FAIL", "")
	missing := New(filepath.Join(t.TempDir(), "missing-opencode"))
	res, err = missing.Probe(context.Background())
	if err != nil || res.Status != adapter.ProbeStatusNotInstalled || res.ReasonCode != adapter.ReasonNotInstalled || res.Installed {
		t.Fatalf("missing=%+v err=%v", res, err)
	}
}

func TestObservedListVariantsAndChildSkip(t *testing.T) {
	bin := testBin(t)
	logFile := filepath.Join(t.TempDir(), "opencode.log")
	t.Setenv("FAKE_OPENCODE_LOG_FILE", logFile)
	exportDir := t.TempDir()
	t.Setenv("FAKE_OPENCODE_EXPORT_DIR", exportDir)
	export := map[string]any{
		"session": map[string]any{"id": "s1", "title": "Export Title", "directory": "/tmp/exp"},
		"messages": []any{
			map[string]any{"role": "user", "parts": []any{map[string]any{"type": "text", "text": "hello"}}},
			map[string]any{"role": "assistant", "parts": []any{
				map[string]any{"type": "reasoning", "text": "thinking"},
				map[string]any{"type": "text", "text": "answer"},
				map[string]any{"type": "tool", "tool": "bash", "state": map[string]any{"status": "completed", "title": "bash"}},
			}},
			map[string]any{"role": "user", "parts": []any{map[string]any{"type": "tool", "tool": "bash", "state": map[string]any{"status": "running"}}}},
		},
		"permission": []any{map[string]any{"id": "perm-1", "status": "pending"}},
	}
	b, _ := json.Marshal(export)
	if err := os.WriteFile(filepath.Join(exportDir, "s1.json"), b, 0o600); err != nil {
		t.Fatal(err)
	}
	list := map[string]any{"sessions": []any{
		map[string]any{"id": "s1", "title": "S1", "directory": "/tmp/p1", "model": "fake/opencode-model", "time": map[string]any{"updated": 1700000000}},
		map[string]any{"sessionID": "s2", "name": "S2", "cwd": "/tmp/p2", "model": map[string]any{"id": "fake/opencode-fast"}, "updatedAt": "2026-01-02T03:04:05Z"},
		map[string]any{"sessionId": "s3", "parentID": "s1", "title": "child"},
		map[string]any{"id": "s4", "parentId": "s2", "title": "child2"},
		map[string]any{"id": "s5", "title": "S5", "updatedAt": int64(1700000000123)},
	}}
	lb, _ := json.Marshal(list)
	if err := os.WriteFile(filepath.Join(t.TempDir(), "list.json"), lb, 0o600); err != nil {
		t.Fatal(err)
	}
	t.Setenv("FAKE_OPENCODE_LIST_FILE", filepath.Join(t.TempDir(), "nonexistent.json"))
	t.Setenv("FAKE_OPENCODE_LIST_JSON", string(lb))
	ad := New(bin)
	sessions, err := ad.DiscoverObserved(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	byID := map[string]adapter.ObservedSession{}
	for _, s := range sessions {
		byID[s.NativeSessionID] = s
	}
	if len(byID) != 3 {
		t.Fatalf("sessions=%+v", sessions)
	}
	if _, ok := byID["s3"]; ok {
		t.Fatal("child s3 should be skipped")
	}
	if _, ok := byID["s4"]; ok {
		t.Fatal("child s4 should be skipped")
	}
	s1 := byID["s1"]
	if s1.Adapter != "opencode" || s1.Cwd != "/tmp/p1" || s1.Model != "fake/opencode-model" || s1.UpdatedAt != 1700000000000 {
		t.Fatalf("s1=%+v", s1)
	}
	if s1.EventCount != 5 || s1.Cursor != "opencode:s1:5" || !s1.ReadOnly || len(s1.Capabilities) != 0 || s1.RestoreSupported {
		t.Fatalf("s1 meta=%+v", s1)
	}
	s2 := byID["s2"]
	if s2.Title != "S2" || s2.Cwd != "/tmp/p2" || s2.Model != "fake/opencode-fast" || s2.UpdatedAt != 1767323045000 {
		t.Fatalf("s2=%+v", s2)
	}
	if s5 := byID["s5"]; s5.UpdatedAt != 1700000000123 {
		t.Fatalf("s5=%+v", s5)
	}
	logData, _ := os.ReadFile(logFile)
	if !strings.Contains(string(logData), "--standalone session list --format json --max-count 100") {
		t.Fatalf("list args missing: %s", logData)
	}

	detail, err := ad.ReadObserved(context.Background(), "s1")
	if err != nil {
		t.Fatal(err)
	}
	if detail.NativeSessionID != "s1" || len(detail.Events) != 5 {
		t.Fatalf("detail=%+v", detail)
	}
	kinds := []string{}
	for _, e := range detail.Events {
		kinds = append(kinds, e.Kind)
		if e.Kind == adapter.ObservedKindApprovalSettled {
			t.Fatalf("persistent permission must not become current approval: %+v", e)
		}
	}
	want := []string{
		adapter.ObservedKindMessageUser, adapter.ObservedKindMessageAssistant, adapter.ObservedKindMessageAssistant,
		adapter.ObservedKindToolResult, adapter.ObservedKindToolCall,
	}
	if strings.Join(kinds, ",") != strings.Join(want, ",") {
		t.Fatalf("kinds=%v want %v", kinds, want)
	}
	if detail.Events[3].ToolName != "bash" || detail.Events[4].ToolName != "bash" {
		t.Fatalf("tool events=%+v", detail.Events)
	}
}

func TestObservedExportBoundsAndErrors(t *testing.T) {
	bin := testBin(t)
	t.Setenv("FAKE_OPENCODE_LOG_FILE", "")
	t.Setenv("FAKE_OPENCODE_LIST_JSON", `[{"id":"many","title":"Many"}]`)
	t.Setenv("FAKE_OPENCODE_EXPORT_DIR", "")
	t.Setenv("FAKE_OPENCODE_EXPORT_JSON", `{"messages":[`+manyMessages(600)+`]}`)
	ad := New(bin)
	detail, err := ad.ReadObserved(context.Background(), "many")
	if err != nil {
		t.Fatal(err)
	}
	if len(detail.Events) != 500 || detail.EventCount != 500 {
		t.Fatalf("events=%d count=%d", len(detail.Events), detail.EventCount)
	}
	if detail.Events[499].Cursor != "opencode:many:500" {
		t.Fatalf("last cursor=%q", detail.Events[499].Cursor)
	}
	// Missing export -> not_found when CLI reports not found.
	t.Setenv("FAKE_OPENCODE_EXPORT_JSON", "")
	_, err = ad.ReadObserved(context.Background(), "missing")
	if !isCode(err, domain.CodeNotFound) {
		t.Fatalf("missing err=%v", err)
	}
	// Malformed export -> protocol error.
	t.Setenv("FAKE_OPENCODE_EXPORT_JSON", "not-json")
	_, err = ad.ReadObserved(context.Background(), "bad")
	if !isCode(err, domain.CodeAgentProtocolError) {
		t.Fatalf("malformed err=%v", err)
	}
	// List failure -> stable error code.
	t.Setenv("FAKE_OPENCODE_LIST_FAIL", "1")
	_, err = ad.DiscoverObserved(context.Background())
	if !isCode(err, domain.CodeAgentUnavailable) {
		t.Fatalf("list fail err=%v", err)
	}
}

func manyMessages(n int) string {
	parts := make([]string, 0, n)
	for i := 0; i < n; i++ {
		parts = append(parts, `{"role":"assistant","parts":[{"type":"text","text":"m"}]}`)
	}
	return strings.Join(parts, ",")
}

func isCode(err error, code string) bool {
	if err == nil {
		return false
	}
	de, ok := domain.AsError(err)
	return ok && de.Code == code
}
