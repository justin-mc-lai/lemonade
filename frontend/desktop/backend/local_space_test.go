package desktop

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/lemonade-app/lemonade/internal/localspace"
)

func TestSharedConnectionVocabularySource(t *testing.T) {
	b, err := json.Marshal(StatusDictionary())
	if err != nil {
		t.Fatal(err)
	}
	// The dictionary origin is the shared localspace definition.
	shared := localspace.StatusDictionary()
	if len(shared) == 0 {
		t.Fatal("empty shared dictionary")
	}
	stringShared := ""
	for _, s := range shared {
		stringShared += s.Label + s.Icon
	}
	for _, want := range []string{"局域网直连", "经中继", "控制面离线 / 节点直连可用", "信息可能过期"} {
		if !strings.Contains(stringShared, want) {
			t.Fatalf("shared dictionary missing %q", want)
		}
	}
	if !strings.Contains(string(b), "正在加载") {
		t.Fatal("desktop dictionary lost its status copy")
	}
}

func TestDictionaryExposesSharedVocabulary(t *testing.T) {
	app := &App{}
	rec := httptest.NewRecorder()
	app.dictionary(rec, httptest.NewRequest(http.MethodGet, "/api/dictionary", nil))
	var payload map[string]any
	if err := json.Unmarshal(rec.Body.Bytes(), &payload); err != nil {
		t.Fatal(err)
	}
	connections, ok := payload["connections"].([]any)
	if !ok || len(connections) != 5 {
		t.Fatalf("connections = %v", payload["connections"])
	}
	want := map[string]bool{
		"direct_lan": false, "tailscale": false, "relay": false, "offline": false, "unknown": false,
	}
	for _, v := range connections {
		s, _ := v.(string)
		if _, ok := want[s]; ok {
			want[s] = true
		}
	}
	for s, found := range want {
		if !found {
			t.Fatalf("connection %q missing from dictionary", s)
		}
	}
	if _, ok := payload["control_plane"]; !ok {
		t.Fatal("control plane vocabulary missing")
	}
	if _, ok := payload["freshness"]; !ok {
		t.Fatal("freshness vocabulary missing")
	}
}

func TestOrdinaryViewCopyHasNoInternalTerms(t *testing.T) {
	view := emptyWorkbench()
	b, err := json.Marshal(view)
	if err != nil {
		t.Fatal(err)
	}
	ordinary := strings.ToLower(string(b))
	for _, term := range []string{"mdns", "noise", "endpoint", "worktree", "api_key", "private_key", "ticket", "node_id"} {
		if strings.Contains(ordinary, term) {
			t.Fatalf("ordinary view leaks %q: %s", term, ordinary)
		}
	}
}
