package localapi

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	backend "github.com/lemonade-app/lemonade/frontend/desktop/backend"
	"github.com/lemonade-app/lemonade/internal/client"
	"github.com/lemonade-app/lemonade/internal/domain"
)

type managedDesktopEnv struct {
	app    *backend.App
	server *httptest.Server
	env    *localEnv
}

// startManagedDesktop wires the desktop workbench to the real localapi node
// service and returns an HTTP surface driven by the real ClientAdapter.
func startManagedDesktop(t *testing.T) *managedDesktopEnv {
	t.Helper()
	env := setupLocalEnv(t)
	adapter := &backend.ClientAdapter{
		Identity:           env.owner,
		Control:            env.ctrlClient,
		Nodes:              map[string]*client.Node{env.nodeID: env.nodeClient},
		AuthorityPublicKey: env.authPub,
		Clock:              env.clock,
	}
	signer := &backend.Signer{ID: env.owner.ID, EdPriv: env.owner.EdPriv,
		Sources: adapter.Sources(), Detail: adapter.Detail(), Resolver: adapter}
	builder := backend.NewBuilder(backend.Config{
		Clock: env.clock, Sources: adapter.Sources(), Detail: adapter.Detail(), Resolver: adapter,
	})
	commander := backend.NewCommandService(env.clock, 5*time.Minute, signer, adapter)
	commander.SetResultReader(&backend.CommandResultReaderAdapter{
		Detail: adapter, Builder: builder, Signer: signer, NodeOf: commander.NodeForCommand,
	})
	cache := backend.NewCache(t.TempDir() + "/view.json")
	app := backend.NewApp(builder, commander, cache, env.spaceID, signer, backend.AssetHandler())
	srv := httptest.NewServer(app.Handler())
	t.Cleanup(srv.Close)
	return &managedDesktopEnv{app: app, server: srv, env: env}
}

func (m *managedDesktopEnv) startSession(t *testing.T, assistant string) string {
	t.Helper()
	ctx := context.Background()
	now := m.env.clock.Now().UnixMilli()
	payload := domain.EncodeSessionStartPayload(domain.SessionStartPayload{
		Adapter: "fake", Scenario: []byte(`{"mode":"plain","assistant":"` + assistant + `"}`),
	})
	env, err := m.env.owner.SignedCommand(m.env.spaceID, domain.NewID("cmd"),
		domain.CommandTypeSessionStart, domain.CommandTarget{NodeID: m.env.nodeID},
		domain.CommandPreconditions{}, payload, now, now+60_000)
	if err != nil {
		t.Fatal(err)
	}
	res, err := m.env.nodeClient.SubmitCommand(ctx, env)
	if err != nil {
		t.Fatalf("session.start: %v", err)
	}
	if res.GetSessionId() == "" {
		t.Fatalf("no session id: %+v", res)
	}
	if err := m.env.node.WaitIdle(ctx); err != nil {
		t.Fatal(err)
	}
	return res.GetSessionId()
}

func getJSON(t *testing.T, url string, dst any) int {
	t.Helper()
	res, err := http.Get(url)
	if err != nil {
		t.Fatal(err)
	}
	defer res.Body.Close()
	if err := json.NewDecoder(res.Body).Decode(dst); err != nil {
		t.Fatalf("decode %s: %v", url, err)
	}
	return res.StatusCode
}

// TestManagedSessionReachableInDesktop proves the full blocker: a real managed
// session created by signed session.start appears in /api/workbench, its detail
// read succeeds, command controls are not suppressed, and a command submitted
// with only the session id reaches that node even when the cache is cold.
func TestManagedSessionReachableInDesktop(t *testing.T) {
	m := startManagedDesktop(t)
	sessionID := m.startSession(t, "ok")

	// First session is created before the first workbench read. Warm the cache.
	var view backend.WorkbenchView
	if code := getJSON(t, m.server.URL+"/api/workbench", &view); code != http.StatusOK {
		t.Fatalf("workbench status: %d", code)
	}
	if view.Freshness != backend.StatusSuccess {
		t.Fatalf("workbench not fresh: %+v", view)
	}
	found := false
	for _, n := range view.Nodes {
		for _, s := range n.Sessions {
			if s.SessionID == sessionID {
				found = true
				if s.IsObserved {
					t.Fatal("managed session marked observed")
				}
				if len(s.Capabilities) == 0 {
					t.Fatal("managed session lost its capabilities")
				}
			}
		}
	}
	if !found {
		t.Fatalf("managed session missing from workbench: %+v", view.Nodes)
	}

	var detail backend.SessionDetailView
	code := getJSON(t, m.server.URL+"/api/session-detail?session_id="+sessionID, &detail)
	if code != http.StatusOK {
		t.Fatalf("session detail status: %d", code)
	}
	if len(detail.Capabilities) == 0 {
		t.Fatalf("managed session controls suppressed: %+v", detail.Capabilities)
	}
	wantControls := map[string]bool{"send_prompt": true, "pause": true}
	for _, c := range detail.Capabilities {
		delete(wantControls, c)
	}
	if len(wantControls) != 0 {
		t.Fatalf("expected controls missing: %+v", detail.Capabilities)
	}

	// A second managed session is created after the workbench read. The cache
	// does not know it, so command routing must resolve the node from the session.
	coldID := m.startSession(t, "cold")
	res, err := http.Post(m.server.URL+"/api/commands", "application/json",
		strings.NewReader(`{"kind":"send_prompt","session_id":"`+coldID+`","text":"hello"}`))
	if err != nil {
		t.Fatal(err)
	}
	defer res.Body.Close()
	if res.StatusCode != http.StatusAccepted {
		t.Fatalf("cold-session command status: %d", res.StatusCode)
	}
	var submitted backend.CommandResult
	if err := json.NewDecoder(res.Body).Decode(&submitted); err != nil {
		t.Fatal(err)
	}
	if submitted.Status != backend.StatusInProgress {
		t.Fatalf("submit claimed terminal state: %+v", submitted)
	}
	// The command reached the node: an authoritative result is readable from the
	// same node with a signed read. No fake success is synthesized.
	rr := m.env.readReq(m.env.owner, domain.RequestKindCommandResult, submitted.CommandID, time.Minute)
	result, err := m.env.nodeClient.GetCommandResult(context.Background(), rr, submitted.CommandID)
	if err != nil || result.GetCommandId() != submitted.CommandID {
		t.Fatalf("command did not reach node: %v %+v", err, result)
	}
}
