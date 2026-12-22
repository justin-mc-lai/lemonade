package desktop

import (
	"context"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"connectrpc.com/connect"
	"github.com/lemonade-app/lemonade/internal/client"
	"github.com/lemonade-app/lemonade/internal/domain"
	lemonadev1 "github.com/lemonade-app/lemonade/internal/protocol/gen/lemonade/v1"
	"github.com/lemonade-app/lemonade/internal/protocol/gen/lemonade/v1/lemonadev1connect"
)

type fakeNodeService struct {
	lemonadev1connect.UnimplementedNodeServiceHandler
	managed         []*lemonadev1.SessionView
	observed        []*lemonadev1.ObservedSessionView
	observedErrs    []*lemonadev1.ObservedSourceError
	observedListE   error
	sessions        map[string]*lemonadev1.SessionView
	sessionErr      map[string]error
	agents          []*lemonadev1.AgentView
	agentErr        error
	observedOne     *lemonadev1.GetObservedSessionResponse
	observedOneEr   error
	submitResp      *lemonadev1.SubmitCommandResponse
	submitErr       error
	lastSubmit      *lemonadev1.CommandEnvelope
	snapshot        *lemonadev1.SnapshotView
	observedReads   []string
	getSessionCalls int
}

func (f *fakeNodeService) SubmitCommand(_ context.Context, req *connect.Request[lemonadev1.SubmitCommandRequest]) (*connect.Response[lemonadev1.SubmitCommandResponse], error) {
	f.lastSubmit = req.Msg.GetCommand()
	if f.submitErr != nil {
		return nil, f.submitErr
	}
	return connect.NewResponse(f.submitResp), nil
}

func (f *fakeNodeService) GetSession(_ context.Context, req *connect.Request[lemonadev1.GetSessionRequest]) (*connect.Response[lemonadev1.GetSessionResponse], error) {
	f.getSessionCalls++
	sid := req.Msg.GetSessionId()
	if err, ok := f.sessionErr[sid]; ok {
		return nil, err
	}
	sv := f.sessions[sid]
	if sv == nil {
		return nil, connect.NewError(connect.CodeNotFound, domain.Err(domain.CodeNotFound))
	}
	return connect.NewResponse(&lemonadev1.GetSessionResponse{Session: sv}), nil
}

func (f *fakeNodeService) ListAgents(context.Context, *connect.Request[lemonadev1.ListAgentsRequest]) (*connect.Response[lemonadev1.ListAgentsResponse], error) {
	if f.agentErr != nil {
		return nil, f.agentErr
	}
	return connect.NewResponse(&lemonadev1.ListAgentsResponse{Agents: f.agents}), nil
}

func (f *fakeNodeService) ListManagedSessions(context.Context, *connect.Request[lemonadev1.ListManagedSessionsRequest]) (*connect.Response[lemonadev1.ListManagedSessionsResponse], error) {
	return connect.NewResponse(&lemonadev1.ListManagedSessionsResponse{Sessions: f.managed}), nil
}

func (f *fakeNodeService) ListObservedSessions(_ context.Context, req *connect.Request[lemonadev1.ListObservedSessionsRequest]) (*connect.Response[lemonadev1.ListObservedSessionsResponse], error) {
	if f.observedListE != nil {
		return nil, f.observedListE
	}
	sessions := f.observed
	if adapterName := req.Msg.GetAdapter(); adapterName != "" {
		sessions = nil
		for _, s := range f.observed {
			if s.GetAdapter() == adapterName {
				sessions = append(sessions, s)
			}
		}
	}
	return connect.NewResponse(&lemonadev1.ListObservedSessionsResponse{Sessions: sessions, Errors: f.observedErrs}), nil
}

func (f *fakeNodeService) GetObservedSession(_ context.Context, req *connect.Request[lemonadev1.GetObservedSessionRequest]) (*connect.Response[lemonadev1.GetObservedSessionResponse], error) {
	f.observedReads = append(f.observedReads, req.Msg.GetReadRequest().GetTargetId())
	if f.observedOneEr != nil {
		return nil, f.observedOneEr
	}
	return connect.NewResponse(f.observedOne), nil
}

func (f *fakeNodeService) GetSnapshot(context.Context, *connect.Request[lemonadev1.GetSnapshotRequest]) (*connect.Response[lemonadev1.GetSnapshotResponse], error) {
	return connect.NewResponse(&lemonadev1.GetSnapshotResponse{Snapshot: f.snapshot}), nil
}

func newFakeAdapter(t *testing.T, nodes map[string]*fakeNodeService) (*ClientAdapter, map[string]*fakeNodeService) {
	t.Helper()
	identity := testIdentityForApp()
	clientNodes := map[string]*client.Node{}
	servers := []*httptest.Server{}
	t.Cleanup(func() {
		for _, s := range servers {
			s.Close()
		}
	})
	for id, svc := range nodes {
		mux := http.NewServeMux()
		path, handler := lemonadev1connect.NewNodeServiceHandler(svc)
		mux.Handle(path, handler)
		srv := httptest.NewServer(mux)
		servers = append(servers, srv)
		clientNodes[id] = client.NewNodeFromRaw(lemonadev1connect.NewNodeServiceClient(srv.Client(), srv.URL))
	}
	return &ClientAdapter{Identity: identity, Nodes: clientNodes, Clock: domain.RealClock{}}, nodes
}

func testReadRequest() domain.ReadRequest {
	now := time.Now().UnixMilli()
	return domain.ReadRequest{SpaceID: "sp", IssuedAt: now, ExpiresAt: now + 60000}
}

func TestClientAdapterSessionsDedupesWithoutNPlusOne(t *testing.T) {
	svc := &fakeNodeService{
		managed: []*lemonadev1.SessionView{{SessionId: "ses_m", Adapter: "codex", State: "running", NativeSessionRef: "codex:native-1"}},
		observed: []*lemonadev1.ObservedSessionView{
			{Adapter: "codex", NativeSessionId: "native-1", Title: "native one", ReadOnly: true, RestoreSupported: true},
			{Adapter: "claude", NativeSessionId: "native-2", Title: "native two", ReadOnly: true},
		},
		sessions: map[string]*lemonadev1.SessionView{
			"ses_m": {SessionId: "ses_m", Adapter: "codex", ObservedSource: "codex:native-1", NativeSessionRef: "codex:native-1"},
		},
	}
	adapter, _ := newFakeAdapter(t, map[string]*fakeNodeService{"node_1": svc})
	out, err := adapter.Sessions(context.Background(), testReadRequest())
	if err != nil {
		t.Fatal(err)
	}
	ids := map[string]bool{}
	for _, s := range out {
		ids[s.SessionID] = true
		if s.SessionID == "native-1" {
			t.Fatalf("managed-linked observed session was not hidden: %+v", out)
		}
	}
	if !ids["ses_m"] || !ids["native-2"] {
		t.Fatalf("sessions missing: %+v", out)
	}
	if svc.getSessionCalls != 0 {
		t.Fatalf("workbench session list must not call GetSession per row: calls=%d", svc.getSessionCalls)
	}
	for _, s := range out {
		if s.SessionID == "native-2" && (!s.IsObserved || s.Title != "native two") {
			t.Fatalf("observed fields wrong: %+v", s)
		}
		if s.SessionID == "ses_m" && s.IsObserved {
			t.Fatalf("managed session downgraded: %+v", s)
		}
	}
}

func TestClientAdapterSessionsGetSessionFailureIsConservative(t *testing.T) {
	svc := &fakeNodeService{
		managed: []*lemonadev1.SessionView{{SessionId: "ses_m", Adapter: "codex", State: "running"}},
		observed: []*lemonadev1.ObservedSessionView{
			{Adapter: "codex", NativeSessionId: "native-1", Title: "native one", ReadOnly: true},
		},
		sessions:   map[string]*lemonadev1.SessionView{},
		sessionErr: map[string]error{"ses_m": connect.NewError(connect.CodeUnavailable, domain.Err(domain.CodePathUnavailable))},
	}
	adapter, _ := newFakeAdapter(t, map[string]*fakeNodeService{"node_1": svc})
	out, err := adapter.Sessions(context.Background(), testReadRequest())
	if err != nil {
		t.Fatal(err)
	}
	seen := map[string]bool{}
	for _, s := range out {
		seen[s.SessionID] = true
	}
	if !seen["ses_m"] || !seen["native-1"] {
		t.Fatalf("failed GetSession must not hide observed row or managed row: %+v", out)
	}
}

func TestClientAdapterSessionsRecordsPerAdapterNotices(t *testing.T) {
	svc := &fakeNodeService{
		managed:      []*lemonadev1.SessionView{},
		observed:     []*lemonadev1.ObservedSessionView{},
		observedErrs: []*lemonadev1.ObservedSourceError{{Agent: "codex", ReasonCode: "agent_not_logged_in"}},
		sessions:     map[string]*lemonadev1.SessionView{},
	}
	adapter, _ := newFakeAdapter(t, map[string]*fakeNodeService{"node_1": svc})
	if _, err := adapter.Sessions(context.Background(), testReadRequest()); err != nil {
		t.Fatal(err)
	}
	notices := adapter.SessionNotices()
	if len(notices) != 1 || notices[0].Agent != "codex" || !strings.Contains(notices[0].Text, "尚未登录") {
		t.Fatalf("notices = %+v", notices)
	}
	if strings.Contains(notices[0].Text, "agent_not_logged_in") {
		t.Fatalf("raw code leaked in notice: %+v", notices[0])
	}
}

func TestClientAdapterResolversAndObservedRead(t *testing.T) {
	svcA := &fakeNodeService{
		agents: []*lemonadev1.AgentView{{Agent: "codex", Available: true, Capabilities: []string{"session.start"}, Models: []*lemonadev1.ModelLabel{{Id: "gpt-5", DisplayName: "GPT-5"}}}},
		observed: []*lemonadev1.ObservedSessionView{
			{Adapter: "claude", NativeSessionId: "native-1", Title: "t", ReadOnly: true, RestoreSupported: false},
			{Adapter: "codex", NativeSessionId: "native-r", ReadOnly: true, RestoreSupported: true},
		},
		observedOne: &lemonadev1.GetObservedSessionResponse{
			Session: &lemonadev1.ObservedSessionView{Adapter: "claude", NativeSessionId: "native-1", Title: "t", ReadOnly: true, EventCount: 1},
			Events:  []*lemonadev1.ObservedEventView{{Seq: 1, Kind: "message", Role: "user", Text: "hi"}},
		},
		sessions: map[string]*lemonadev1.SessionView{},
	}
	svcB := &fakeNodeService{
		agents:   []*lemonadev1.AgentView{{Agent: "codex", Available: true, Capabilities: []string{"session.start"}, Models: []*lemonadev1.ModelLabel{{Id: "gpt-5", DisplayName: "GPT-5"}}}},
		observed: []*lemonadev1.ObservedSessionView{},
		sessions: map[string]*lemonadev1.SessionView{},
	}
	adapter, _ := newFakeAdapter(t, map[string]*fakeNodeService{"node_b": svcB, "node_a": svcA})
	ctx := context.Background()
	rr := testReadRequest()

	node, err := adapter.ResolveAgentNode(ctx, rr, "codex", "session.start")
	if err != nil || node != "node_a" {
		t.Fatalf("agent node = %q err=%v (want deterministic lowest node_a)", node, err)
	}
	if _, err := adapter.ResolveAgentNode(ctx, rr, "codex", "session.stop"); !isDomainCode(err, domain.CodeUnsupportedCapability) {
		t.Fatalf("missing capability err=%v", err)
	}
	if _, err := adapter.ResolveAgentNode(ctx, rr, "claude", "session.start"); !isDomainCode(err, domain.CodeNotFound) {
		t.Fatalf("unknown agent err=%v", err)
	}
	models, err := adapter.AgentModels(ctx, rr, "node_a", "codex")
	if err != nil || len(models) != 1 || models[0].ID != "gpt-5" {
		t.Fatalf("models = %+v err=%v", models, err)
	}
	obsNode, err := adapter.ResolveObservedSessionNode(ctx, rr, "codex", "native-r")
	if err != nil || obsNode != "node_a" {
		t.Fatalf("restorable node = %q err=%v", obsNode, err)
	}
	if _, err := adapter.ResolveObservedSessionNode(ctx, rr, "claude", "native-1"); !isDomainCode(err, domain.CodeUnsupportedCapability) {
		t.Fatalf("non-restorable err=%v", err)
	}
	if _, err := adapter.ResolveSessionNode(ctx, rr, "native-r"); !isDomainCode(err, domain.CodeUnsupportedCapability) {
		t.Fatalf("observed resolve err=%v", err)
	}
	obsRR := testReadRequest()
	obsRR.TargetID = "claude:native-1"
	data, err := adapter.ObservedSession(ctx, "node_a", obsRR, "claude", "native-1")
	if err != nil || len(data.Events) != 1 || !data.Session.ReadOnly || data.Session.EventCount != 1 {
		t.Fatalf("observed session read: %+v %v", data, err)
	}
	if len(svcA.observedReads) != 1 || svcA.observedReads[0] != "claude:native-1" {
		t.Fatalf("observed read target = %+v", svcA.observedReads)
	}
}

func TestClientAdapterSubmitSignedResultCapturesSessionAndMapsErrors(t *testing.T) {
	svc := &fakeNodeService{
		submitResp: &lemonadev1.SubmitCommandResponse{CommandId: "cmd_x", Status: "accepted", SessionId: "ses_new"},
		sessions:   map[string]*lemonadev1.SessionView{},
	}
	adapter, _ := newFakeAdapter(t, map[string]*fakeNodeService{"node_1": svc})
	env := domain.CommandEnvelope{CommandID: "cmd_x", Target: domain.CommandTarget{NodeID: "node_1"}}
	res, err := adapter.SubmitSignedResult(context.Background(), env)
	if err != nil || res.SessionID != "ses_new" || res.Status != "accepted" {
		t.Fatalf("submit result: %+v %v", res, err)
	}
	svc.submitErr = connect.NewError(connect.CodeUnavailable, domain.Err(domain.CodePathUnavailable))
	if _, err := adapter.SubmitSignedResult(context.Background(), env); !isDomainCode(err, domain.CodePathUnavailable) {
		t.Fatalf("transport error not mapped: %v", err)
	}
	if _, err := adapter.SubmitSignedResult(context.Background(), domain.CommandEnvelope{Target: domain.CommandTarget{NodeID: "missing"}}); !isDomainCode(err, domain.CodeNotFound) {
		t.Fatalf("missing node err=%v", err)
	}
}
