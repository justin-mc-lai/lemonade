package desktop

import (
	"context"
	"crypto/ed25519"
	"crypto/rand"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/lemonade-app/lemonade/internal/domain"
)

type fakeSources struct {
	snapshot *domain.DirectorySnapshot
	agents   []AgentObservation
	sessions []SessionObservation
	dirErr   error
	agentErr error
	sessErr  error
}

func (f *fakeSources) Directory(context.Context, domain.ReadRequest) (*domain.DirectorySnapshot, error) {
	return f.snapshot, f.dirErr
}
func (f *fakeSources) Agents(context.Context, domain.ReadRequest) ([]AgentObservation, error) {
	return f.agents, f.agentErr
}
func (f *fakeSources) Sessions(context.Context, domain.ReadRequest) ([]SessionObservation, error) {
	return f.sessions, f.sessErr
}

func testSigner(t *testing.T, src Sources) *Signer {
	t.Helper()
	pub, priv, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	_ = pub
	return &Signer{ID: "dev_test", EdPriv: priv, Sources: src}
}

func testSnapshot() *domain.DirectorySnapshot {
	return &domain.DirectorySnapshot{
		SpaceID: "sp_test", DirectorySeq: 1, AuthVersion: 1,
		Nodes: []domain.NodeEntry{{NodeID: "node_1", Name: "MacBook", Status: domain.StatusActive,
			Endpoints: []domain.EndpointHint{{Kind: domain.EndpointKindLAN, Address: "192.168.1.2:9000"}}}},
	}
}

func TestWorkbenchViewHasFourElementsAndOnePrimaryAction(t *testing.T) {
	src := &fakeSources{
		snapshot: testSnapshot(),
		agents: []AgentObservation{{Agent: "codex", Available: true, Status: "ok",
			Models: []string{"gpt-5"}, Capabilities: []string{"node:node_1", "send_prompt"}}},
		sessions: []SessionObservation{{SessionID: "s1", NodeID: "node_1", Adapter: "codex", State: "idle"}},
	}
	b := NewBuilder(Config{Clock: domain.NewFakeClock(time.UnixMilli(1700000000000))})
	view, err := b.BuildWorkbench(context.Background(), testSigner(t, src), "sp_test", nil)
	if err != nil {
		t.Fatal(err)
	}
	if view.Goal == "" || view.Progress == "" || view.Risk == "" || view.NextAction.ID == "" {
		t.Fatalf("first-screen elements missing: %+v", view)
	}
	if len(view.Nodes) != 1 || len(view.Nodes[0].Agents) != 1 {
		t.Fatalf("nodes not projected: %+v", view.Nodes)
	}
	if view.Freshness != StatusSuccess {
		t.Fatalf("freshness: got %s", view.Freshness)
	}
	blobs, _ := json.Marshal(view)
	for _, forbidden := range []string{"api_key", "private_key", "token", "192.168.1.2"} {
		if strings.Contains(strings.ToLower(string(blobs)), forbidden) {
			t.Fatalf("ordinary view leaked %s", forbidden)
		}
	}
}

func TestReadFailureKeepsLastViewAndMarksStale(t *testing.T) {
	good := &fakeSources{snapshot: testSnapshot()}
	b := NewBuilder(Config{Clock: domain.NewFakeClock(time.UnixMilli(1700000000000))})
	last, err := b.BuildWorkbench(context.Background(), testSigner(t, good), "sp_test", nil)
	if err != nil {
		t.Fatal(err)
	}
	bad := &fakeSources{dirErr: domain.Err(domain.CodePathUnavailable)}
	view, err := b.BuildWorkbench(context.Background(), testSigner(t, bad), "sp_test", last)
	if err != nil {
		t.Fatal(err)
	}
	// A cached projection must never be presented as fresh or as a live
	// offline reading. With last-known data it is stale, with a retry action.
	if view.Freshness != StatusStale {
		t.Fatalf("freshness: got %s, want %s", view.Freshness, StatusStale)
	}
	if len(view.Nodes) != 1 || view.Nodes[0].DisplayName != "MacBook" {
		t.Fatalf("last view not preserved: %+v", view.Nodes)
	}
	if view.NextAction.Kind != "retry" {
		t.Fatalf("next action: got %s", view.NextAction.Kind)
	}
}

func TestNoUsableModelShowsUnsupportedNextAction(t *testing.T) {
	src := &fakeSources{
		snapshot: testSnapshot(),
		agents: []AgentObservation{{Agent: "codex", Available: true, Status: "ok",
			Capabilities: []string{"node:node_1"}}},
	}
	b := NewBuilder(Config{Clock: domain.NewFakeClock(time.UnixMilli(1700000000000))})
	view, err := b.BuildWorkbench(context.Background(), testSigner(t, src), "sp_test", nil)
	if err != nil {
		t.Fatal(err)
	}
	if view.NextAction.Kind != "configure_native_agent" {
		t.Fatalf("next action: got %s", view.NextAction.Kind)
	}
	if view.Nodes[0].Agents[0].Status != StatusUnsupported {
		t.Fatalf("agent status: got %s", view.Nodes[0].Agents[0].Status)
	}
}

func TestStatusDictionaryTextAndIcon(t *testing.T) {
	d := StatusDictionary()
	if len(d) != 8 {
		t.Fatalf("dictionary length: %d", len(d))
	}
	seen := map[Status]bool{}
	for _, s := range d {
		seen[s.Status] = true
		if s.Label == "" || s.Icon == "" {
			t.Fatalf("status missing text/icon: %+v", s)
		}
	}
	for _, s := range []Status{StatusLoading, StatusEmpty, StatusOffline, StatusInProgress, StatusSuccess, StatusFailure, StatusStale, StatusUnsupported} {
		if !seen[s] {
			t.Fatalf("status missing: %s", s)
		}
	}
}

func TestCommandSubmitOnlyAdvancesOnTerminalResult(t *testing.T) {
	signer := testSigner(t, &fakeSources{})
	sink := &fakeSink{}
	clock := domain.NewFakeClock(time.UnixMilli(1700000000000))
	svc := NewCommandService(clock, 5*time.Minute, signer, sink)
	req := CommandRequest{Kind: "send_prompt", SpaceID: "sp_test", NodeID: "node_1", SessionID: "s1", Text: "hello"}
	res, err := svc.Submit(context.Background(), req)
	if err != nil {
		t.Fatal(err)
	}
	if res.State != CommandInProgress || res.Status != StatusInProgress {
		t.Fatalf("submit state: %+v", res)
	}
	if len(sink.envs) != 1 {
		t.Fatalf("signed submissions: %d", len(sink.envs))
	}
	if err := domain.VerifyCommandEnvelope(ed25519.PublicKey(mustPub(t, signer)), sink.envs[0]); err != nil {
		t.Fatalf("signature invalid: %v", err)
	}
	svc.ApplyResult(res.CommandID, domain.CommandAccepted)
	if svc.ApplyResult(res.CommandID, domain.CommandCompleted).State != CommandSuccess {
		t.Fatal("completed result did not advance")
	}
	if svc.ApplyResult(res.CommandID, domain.CommandFailed).State != CommandSuccess {
		t.Fatal("late failure changed terminal state")
	}
	again, _ := svc.Submit(context.Background(), req)
	if again.CommandID != res.CommandID || len(sink.envs) != 1 {
		t.Fatalf("duplicate submission was not idempotent: %+v, %d", again, len(sink.envs))
	}
}

func mustPub(t *testing.T, s *Signer) []byte {
	t.Helper()
	priv := ed25519.PrivateKey(s.EdPriv)
	return priv.Public().(ed25519.PublicKey)
}

type fakeSink struct{ envs []domain.CommandEnvelope }

func (f *fakeSink) SubmitSigned(_ context.Context, env domain.CommandEnvelope) error {
	f.envs = append(f.envs, env)
	return nil
}

func TestHTTPContractAssetsDictionaryAndViewModel(t *testing.T) {
	src := &fakeSources{snapshot: testSnapshot(), agents: []AgentObservation{{Agent: "codex", Available: true,
		Models: []string{"gpt-5"}, Capabilities: []string{"node:node_1"}}}}
	signer := testSigner(t, src)
	b := NewBuilder(Config{Clock: domain.NewFakeClock(time.UnixMilli(1700000000000))})
	cache := NewCache(t.TempDir() + "/view.json")
	svc := NewCommandService(domain.NewFakeClock(time.UnixMilli(1700000000000)), 5*time.Minute, signer, &fakeSink{})
	app := NewApp(b, svc, cache, "sp_test", signer, AssetHandler())
	srv := httptest.NewServer(app.Handler())
	defer srv.Close()

	for _, path := range []string{"/index.html", "/app.js", "/app.css"} {
		res, err := http.Get(srv.URL + path)
		if err != nil {
			t.Fatal(err)
		}
		_ = res.Body.Close()
		if res.StatusCode != http.StatusOK {
			t.Fatalf("GET %s: %d", path, res.StatusCode)
		}
	}
	res, err := http.Get(srv.URL + "/api/dictionary")
	if err != nil {
		t.Fatal(err)
	}
	var dict struct {
		Statuses []StatusText `json:"statuses"`
	}
	if err := json.NewDecoder(res.Body).Decode(&dict); err != nil {
		t.Fatal(err)
	}
	_ = res.Body.Close()
	if len(dict.Statuses) != 8 {
		t.Fatalf("dictionary statuses: %d", len(dict.Statuses))
	}
	res, err = http.Get(srv.URL + "/api/workbench")
	if err != nil {
		t.Fatal(err)
	}
	var view WorkbenchView
	if err := json.NewDecoder(res.Body).Decode(&view); err != nil {
		t.Fatal(err)
	}
	_ = res.Body.Close()
	if view.NextAction.ID != "open-session" || view.Freshness != StatusSuccess {
		t.Fatalf("view model: %+v", view)
	}
}

func TestCacheRedactsAndDropsSessionBody(t *testing.T) {
	cache := NewCache(t.TempDir() + "/view.json")
	view := &WorkbenchView{
		Goal: "ship", Nodes: []NodeView{{DisplayName: "MacBook", Sessions: []SessionView{{Summary: "secret body"}}}},
		Diagnostics: Diagnostics{ReasonCode: "token=abc"},
	}
	if err := cache.Save(view); err != nil {
		t.Fatal(err)
	}
	data, err := readFile(cache.path)
	if err != nil {
		t.Fatal(err)
	}
	for _, forbidden := range []string{"secret body", "token=abc"} {
		if strings.Contains(data, forbidden) {
			t.Fatalf("cache leaked %s", forbidden)
		}
	}
}

func readFile(path string) (string, error) {
	b, err := os.ReadFile(path)
	return string(b), err
}
