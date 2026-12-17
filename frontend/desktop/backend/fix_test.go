package desktop

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/lemonade-app/lemonade/internal/domain"
)

type fakeDetail struct {
	snapshot    *SnapshotData
	snapshotErr error
	result      *CommandResultData
	resultErr   error
}

func (f *fakeDetail) Snapshot(_ context.Context, _ string, _ domain.ReadRequest, _ string) (*SnapshotData, error) {
	return f.snapshot, f.snapshotErr
}
func (f *fakeDetail) CommandResult(_ context.Context, _ string, _ domain.ReadRequest, _ string) (*CommandResultData, error) {
	return f.result, f.resultErr
}

type fakeResultReader struct {
	data *CommandResultData
	err  error
}

func (f *fakeResultReader) Read(_ context.Context, _, _ string) (*CommandResultData, error) {
	return f.data, f.err
}

func testAppWithSources(t *testing.T, src Sources, detail DetailSource, reader CommandResultReader) (*App, *httptest.Server) {
	t.Helper()
	clock := domain.NewFakeClock(time.UnixMilli(1700000000000))
	signer := testSigner(t, src)
	signer.Detail = detail
	b := NewBuilder(Config{Clock: clock, Sources: src, Detail: detail})
	cache := NewCache(t.TempDir() + "/view.json")
	svc := NewCommandService(clock, 5*time.Minute, signer, &fakeSink{})
	svc.SetResultReader(reader)
	app := NewApp(b, svc, cache, "sp_test", signer, AssetHandler())
	srv := httptest.NewServer(app.Handler())
	return app, srv
}

func TestSessionDetailEndpointShowsUnsupportedContent(t *testing.T) {
	src := &fakeSources{
		snapshot: testSnapshot(),
		agents:   []AgentObservation{{Agent: "codex", Available: true, Capabilities: []string{"node:node_1"}}},
		sessions: []SessionObservation{{SessionID: "s1", NodeID: "node_1", Adapter: "codex", State: "idle",
			Capabilities: []string{"send_prompt", "pause"}}},
	}
	detail := &fakeDetail{snapshot: &SnapshotData{
		Session:   SessionView{SessionID: "s1", NodeID: "node_1", Capabilities: []string{"send_prompt", "pause"}},
		Approvals: []ApprovalView{{ApprovalID: "a1", ActionSummary: "run command", Status: "pending", Allowed: []string{"approve", "reject"}}},
	}}
	_, srv := testAppWithSources(t, src, detail, nil)
	defer srv.Close()

	// Warm the cache so the session is resolvable from the last-known view.
	res, err := http.Get(srv.URL + "/api/workbench")
	if err != nil {
		t.Fatal(err)
	}
	_ = res.Body.Close()

	res, err = http.Get(srv.URL + "/api/session-detail?session_id=s1")
	if err != nil {
		t.Fatal(err)
	}
	defer res.Body.Close()
	if res.StatusCode != http.StatusOK {
		t.Fatalf("session detail status: %d", res.StatusCode)
	}
	var view SessionDetailView
	if err := json.NewDecoder(res.Body).Decode(&view); err != nil {
		t.Fatal(err)
	}
	if view.Terminal.Status != StatusUnsupported || view.Terminal.Note == "" {
		t.Fatalf("terminal unsupported state missing: %+v", view.Terminal)
	}
	if view.FileTreeStatus != StatusUnsupported || len(view.FileTree) != 0 {
		t.Fatalf("file tree unsupported state missing: %+v", view)
	}
	if view.DiffPreview.Status != StatusUnsupported || len(view.DiffPreview.Hunks) != 0 {
		t.Fatalf("diff unsupported state missing: %+v", view.DiffPreview)
	}
	if len(view.Approvals) != 1 || view.Approvals[0].ApprovalID != "a1" {
		t.Fatalf("authoritative approvals missing: %+v", view.Approvals)
	}
	wantCaps := map[string]bool{"send_prompt": true, "pause": true}
	for _, c := range view.Capabilities {
		delete(wantCaps, c)
	}
	if len(wantCaps) != 0 {
		t.Fatalf("reported controls missing: %+v", view.Capabilities)
	}
}

func TestObservedSessionHasNoControls(t *testing.T) {
	src := &fakeSources{
		snapshot: testSnapshot(),
		sessions: []SessionObservation{{SessionID: "s1", NodeID: "node_1", IsObserved: true,
			Capabilities: []string{"send_prompt", "pause"}}},
	}
	_, srv := testAppWithSources(t, src, &fakeDetail{}, nil)
	defer srv.Close()
	res, _ := http.Get(srv.URL + "/api/workbench")
	_ = res.Body.Close()
	res, err := http.Get(srv.URL + "/api/session-detail?session_id=s1")
	if err != nil {
		t.Fatal(err)
	}
	defer res.Body.Close()
	var view SessionDetailView
	if err := json.NewDecoder(res.Body).Decode(&view); err != nil {
		t.Fatal(err)
	}
	if len(view.Capabilities) != 0 {
		t.Fatalf("observed session offered controls: %+v", view.Capabilities)
	}
	if view.Terminal.Status != StatusUnsupported || view.DiffPreview.Status != StatusUnsupported {
		t.Fatalf("observed session shows fake content: %+v", view)
	}
}

func TestCommandSuccessOnlyFromAuthoritativeResult(t *testing.T) {
	src := &fakeSources{
		snapshot: testSnapshot(),
		sessions: []SessionObservation{{SessionID: "s1", NodeID: "node_1", Adapter: "codex", State: "idle"}},
	}
	reader := &fakeResultReader{data: &CommandResultData{Status: domain.CommandCompleted}}
	app, srv := testAppWithSources(t, src, &fakeDetail{}, reader)
	defer srv.Close()

	// Warm the cache so the session id resolves to a node server-side.
	res, err := http.Get(srv.URL + "/api/workbench")
	if err != nil {
		t.Fatal(err)
	}
	_ = res.Body.Close()

	res, err = http.Post(srv.URL+"/api/commands", "application/json", strings.NewReader(
		`{"kind":"pause","session_id":"s1"}`))
	if err != nil {
		t.Fatal(err)
	}
	defer res.Body.Close()
	if res.StatusCode != http.StatusAccepted {
		t.Fatalf("command submit status: %d", res.StatusCode)
	}
	var submit CommandResult
	if err := json.NewDecoder(res.Body).Decode(&submit); err != nil {
		t.Fatal(err)
	}
	if submit.Status != StatusInProgress {
		t.Fatalf("submit claimed terminal state: %+v", submit)
	}

	// No authoritative result yet: a read with no data stays in_progress.
	reader.data = nil
	res2, err := http.Get(srv.URL + "/api/command-result?command_id=" + submit.CommandID)
	if err != nil {
		t.Fatal(err)
	}
	var pending CommandResult
	if err := json.NewDecoder(res2.Body).Decode(&pending); err != nil {
		t.Fatal(err)
	}
	_ = res2.Body.Close()
	if pending.Status != StatusInProgress {
		t.Fatalf("no-result read prematurely succeeded: %+v", pending)
	}

	// Only an authoritative terminal result advances to success.
	reader.data = &CommandResultData{Status: domain.CommandCompleted}
	res3, err := http.Get(srv.URL + "/api/command-result?command_id=" + submit.CommandID)
	if err != nil {
		t.Fatal(err)
	}
	var done CommandResult
	if err := json.NewDecoder(res3.Body).Decode(&done); err != nil {
		t.Fatal(err)
	}
	_ = res3.Body.Close()
	if done.Status != StatusSuccess {
		t.Fatalf("authoritative result did not advance: %+v", done)
	}

	// The tracker must not regress on a late conflicting result.
	reader.data = &CommandResultData{Status: domain.CommandFailed}
	res4, err := http.Get(srv.URL + "/api/command-result?command_id=" + submit.CommandID)
	if err != nil {
		t.Fatal(err)
	}
	var late CommandResult
	if err := json.NewDecoder(res4.Body).Decode(&late); err != nil {
		t.Fatal(err)
	}
	_ = res4.Body.Close()
	if late.Status != StatusSuccess {
		t.Fatalf("late result changed terminal state: %+v", late)
	}
	_ = app
}

func TestClientCannotChooseCommandResult(t *testing.T) {
	src := &fakeSources{snapshot: testSnapshot()}
	_, srv := testAppWithSources(t, src, &fakeDetail{}, &fakeResultReader{})
	defer srv.Close()

	res, err := http.Post(srv.URL+"/api/results", "application/json", strings.NewReader(
		`{"command_id":"cmd_abc","status":"completed"}`))
	if err != nil {
		t.Fatal(err)
	}
	defer res.Body.Close()
	if res.StatusCode != http.StatusNotFound && res.StatusCode != http.StatusMethodNotAllowed {
		t.Fatalf("legacy client result endpoint still accepted a write: %d", res.StatusCode)
	}
}

func TestRealCapabilityNamesMapToControls(t *testing.T) {
	view := BuildSessionDetail(
		SessionView{SessionID: "s1", Capabilities: []string{"session.send_prompt", "session.pause", "session.resume", "approval.intercept"}},
		nil, nil, DiffPreview{}, nil, Diagnostics{},
	)
	want := map[string]bool{"send_prompt": true, "pause": true, "resume": true, "resolve_approval": true}
	for _, c := range view.Capabilities {
		delete(want, c)
	}
	if len(want) != 0 {
		t.Fatalf("real capabilities not mapped: %+v", view.Capabilities)
	}
}

func TestConcurrentCommandSubmitAndResultRead(t *testing.T) {
	src := &fakeSources{snapshot: testSnapshot(), sessions: []SessionObservation{{SessionID: "s1", NodeID: "node_1"}}}
	reader := &fakeResultReader{data: &CommandResultData{Status: domain.CommandRunning}}
	_, srv := testAppWithSources(t, src, &fakeDetail{}, reader)
	defer srv.Close()
	res, _ := http.Get(srv.URL + "/api/workbench")
	_ = res.Body.Close()

	var wg sync.WaitGroup
	for i := 0; i < 12; i++ {
		wg.Add(2)
		go func() {
			defer wg.Done()
			body := `{"kind":"pause","session_id":"s1"}`
			r, err := http.Post(srv.URL+"/api/commands", "application/json", strings.NewReader(body))
			if err == nil {
				_ = r.Body.Close()
			}
		}()
		go func() {
			defer wg.Done()
			// Use a known-shaped id; unknown ids return 404 without touching state.
			r, err := http.Get(srv.URL + "/api/command-result?command_id=cmd_unknown")
			if err == nil {
				_ = r.Body.Close()
			}
		}()
	}
	wg.Wait()
}

func TestCachedViewNeverShownAsFresh(t *testing.T) {
	cache := NewCache(t.TempDir() + "/view.json")
	cached := emptyWorkbench()
	cached.Freshness = StatusSuccess
	cached.Nodes = []NodeView{{DisplayName: "MacBook"}}
	if err := cache.Save(cached); err != nil {
		t.Fatal(err)
	}
	// A brand-new cache object must load the saved projection back.
	reloaded := NewCache(cache.path)
	loaded := reloaded.Load()
	if loaded == nil || loaded.Freshness != StatusSuccess {
		t.Fatalf("cache did not preserve last view: %+v", loaded)
	}

	// BuildWorkbench downgrades a last-known success view before any read.
	b := NewBuilder(Config{Clock: domain.NewFakeClock(time.UnixMilli(1700000000000))})
	view, err := b.BuildWorkbench(context.Background(), testSigner(t, &fakeSources{dirErr: domain.Err(domain.CodeInternal)}), "sp_test", loaded)
	if err != nil {
		t.Fatal(err)
	}
	if view.Freshness == StatusSuccess {
		t.Fatalf("cached projection shown as fresh after failed read: %+v", view)
	}
	if view.Freshness != StatusStale {
		t.Fatalf("cached projection not stale: %s", view.Freshness)
	}
}

func TestViewModelsDoNotExposeNodeID(t *testing.T) {
	view := WorkbenchView{Nodes: []NodeView{{Sessions: []SessionView{{SessionID: "s1", NodeID: "node_internal"}}}}}
	data, err := json.Marshal(view)
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(string(data), "node_internal") || strings.Contains(string(data), "node_id") {
		t.Fatalf("internal node identity exposed in view JSON: %s", data)
	}
}
