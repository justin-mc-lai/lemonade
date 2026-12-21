package desktop

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/lemonade-app/lemonade/internal/client"
	"github.com/lemonade-app/lemonade/internal/domain"
	lemonadev1 "github.com/lemonade-app/lemonade/internal/protocol/gen/lemonade/v1"
)

func TestAgentViewExposesProbeMetadataAndWhitelistsCapabilities(t *testing.T) {
	src := &fakeSources{
		snapshot: testSnapshot(),
		agents: []AgentObservation{{
			Agent: "codex", NodeID: "node_1", Version: "codex-cli 0.178.0", Installed: true,
			Available: false, Status: "needs_auth", Availability: "needs_auth", ReasonCode: "agent_not_logged_in",
			Models:         nil,
			ModelOptions:   []ModelOption{{ID: "gpt-5", DisplayName: "GPT-5", IsDefault: true}},
			ModelSelection: "cli_default", Restrictions: []string{"app_server_experimental"},
			Capabilities: []string{"node:node_1", "session.start", "internal.secret", "probe", "history.discover"},
		}},
	}
	b := NewBuilder(Config{Clock: domain.NewFakeClock(time.UnixMilli(1700000000000))})
	view, err := b.BuildWorkbench(context.Background(), testSigner(t, src), "sp_test", nil)
	if err != nil {
		t.Fatal(err)
	}
	if len(view.Nodes) != 1 || len(view.Nodes[0].Agents) != 1 {
		t.Fatalf("agent missing: %+v", view.Nodes)
	}
	a := view.Nodes[0].Agents[0]
	if a.Version != "codex-cli 0.178.0" || !a.Installed || a.Available || a.Availability != "needs_auth" {
		t.Fatalf("probe metadata not mapped: %+v", a)
	}
	if a.UnavailableReason != "尚未登录本机 Agent CLI" {
		t.Fatalf("unavailable reason = %q", a.UnavailableReason)
	}
	if a.Status != StatusUnsupported {
		t.Fatalf("agent status = %s", a.Status)
	}
	if len(a.Models) != 1 || a.Models[0].ID != "gpt-5" || a.Models[0].DisplayName != "GPT-5" || !a.Models[0].IsDefault {
		t.Fatalf("model options not mapped: %+v", a.Models)
	}
	for _, c := range a.Capabilities {
		if strings.HasPrefix(c, "node:") || c == "internal.secret" {
			t.Fatalf("non-whitelisted capability leaked: %+v", a.Capabilities)
		}
	}
	want := map[string]bool{"session.start": true, "probe": true, "history.discover": true}
	for _, c := range a.Capabilities {
		delete(want, c)
	}
	if len(want) != 0 {
		t.Fatalf("whitelisted capabilities missing: %+v", a.Capabilities)
	}
	if len(view.SessionNotices) != 0 || view.ScheduleState != StatusUnsupported || view.ScheduleNote == "" {
		t.Fatalf("schedule/notices missing: %+v", view)
	}
	if view.Diagnostics.ProtocolStatus != "连接状态正常" {
		t.Fatalf("diagnostics status = %q", view.Diagnostics.ProtocolStatus)
	}
}

func TestObservedSessionKeepsReadOnlyFieldsAndDetailKey(t *testing.T) {
	src := &fakeSources{
		snapshot: testSnapshot(),
		agents:   []AgentObservation{{Agent: "claude", NodeID: "node_1", Available: true, Models: []string{"Claude"}, Capabilities: []string{"history.discover"}}},
		sessions: []SessionObservation{{
			SessionID: "native-1", NodeID: "node_1", Adapter: "claude", ModelLabel: "Claude", State: "observed",
			IsObserved: true, Title: "真实标题", Summary: "真实摘要", EventCount: 3, RestoreSupported: false,
			UpdatedAt: time.UnixMilli(1700000000000),
		}},
	}
	b := NewBuilder(Config{Clock: domain.NewFakeClock(time.UnixMilli(1700000000000))})
	view, err := b.BuildWorkbench(context.Background(), testSigner(t, src), "sp_test", nil)
	if err != nil {
		t.Fatal(err)
	}
	s := view.Nodes[0].Sessions[0]
	if !s.IsObserved || !s.ReadOnly || s.Title != "真实标题" || s.Summary != "真实摘要" || s.EventCount != 3 || s.RestoreSupported {
		t.Fatalf("observed fields not mapped: %+v", s)
	}
	if len(s.Capabilities) != 0 {
		t.Fatalf("observed session exposed capabilities: %+v", s.Capabilities)
	}
	if !strings.HasPrefix(s.DetailKey, "dk_") || len(s.DetailKey) != 19 {
		t.Fatalf("detail key = %q", s.DetailKey)
	}
	if ref, ok := b.LookupDetail(s.DetailKey); !ok || ref.SessionID != "native-1" || ref.NodeID != "node_1" || !ref.Observed {
		t.Fatalf("detail key not registered: %+v %v", ref, ok)
	}
	// Observed sessions are never writable.
	if _, err := b.ResolveSessionNode(context.Background(), testSigner(t, src), "sp_test", s.DetailKey, view); !isDomainCode(err, domain.CodeUnsupportedCapability) {
		t.Fatalf("observed resolve err = %v", err)
	}
}

func TestManagedSessionFieldsAreEmptyAndReadOnlyFalse(t *testing.T) {
	src := &fakeSources{
		snapshot: testSnapshot(),
		sessions: []SessionObservation{{SessionID: "s1", NodeID: "node_1", Adapter: "codex", State: "running", Capabilities: []string{"session.send_prompt"}}},
	}
	b := NewBuilder(Config{Clock: domain.NewFakeClock(time.UnixMilli(1700000000000))})
	view, err := b.BuildWorkbench(context.Background(), testSigner(t, src), "sp_test", nil)
	if err != nil {
		t.Fatal(err)
	}
	s := view.Nodes[0].Sessions[0]
	if s.IsObserved || s.ReadOnly || s.Title != "" || s.Summary != "" || s.EventCount != 0 || s.RestoreSupported {
		t.Fatalf("managed fields not clean: %+v", s)
	}
	if s.DetailKey == "" || s.NodeID != "node_1" {
		t.Fatalf("managed detail key/node missing: %+v", s)
	}
}

func TestSessionNoticesCarryChineseTextWithoutRawCodes(t *testing.T) {
	src := &fakeSources{snapshot: testSnapshot()}
	src.agents = []AgentObservation{{Agent: "codex", NodeID: "node_1", Available: true, Models: []string{"m"}}}
	b := NewBuilder(Config{Clock: domain.NewFakeClock(time.UnixMilli(1700000000000))})
	view, err := b.BuildWorkbench(context.Background(), testSigner(t, src), "sp_test", nil)
	if err != nil {
		t.Fatal(err)
	}
	if view.SessionNotices == nil || len(view.SessionNotices) != 0 {
		t.Fatalf("empty notices must be an array: %+v", view.SessionNotices)
	}
	raw := mustJSONString(t, view)
	if strings.Contains(raw, "node_id") {
		t.Fatalf("node id leaked: %s", raw)
	}
}

type observedFakeDetail struct {
	fakeDetail
	data *ObservedSessionData
	err  error
}

func (f *observedFakeDetail) ObservedSession(_ context.Context, _ string, _ domain.ReadRequest, _, _ string) (*ObservedSessionData, error) {
	return f.data, f.err
}

func TestBuildSessionDetailObservedEventsAndReadOnly(t *testing.T) {
	src := &fakeSources{
		snapshot: testSnapshot(),
		sessions: []SessionObservation{{
			SessionID: "native-1", NodeID: "node_1", Adapter: "claude", ModelLabel: "Claude", State: "observed",
			IsObserved: true, Title: "真实标题", Summary: "真实摘要", EventCount: 2, RestoreSupported: false,
		}},
	}
	detail := &observedFakeDetail{data: &ObservedSessionData{
		Session: ObservedSessionMeta{Title: "真实标题", Summary: "真实摘要", Model: "Claude", EventCount: 2, ReadOnly: true},
		Events: []ObservedEventView{
			{Seq: 1, Kind: "message", Role: "user", Text: "你好"},
			{Seq: 2, Kind: "message", Role: "assistant", Text: "收到", ToolName: "bash"},
		},
	}}
	app, srv := testAppWithSources(t, src, detail, nil)
	defer srv.Close()
	res, _ := http.Get(srv.URL + "/api/workbench")
	var wb WorkbenchView
	_ = json.NewDecoder(res.Body).Decode(&wb)
	_ = res.Body.Close()
	key := wb.Nodes[0].Sessions[0].DetailKey
	if key == "" {
		t.Fatalf("detail key missing in workbench: %+v", wb)
	}
	res, err := http.Get(srv.URL + "/api/session-detail?session_id=" + key)
	if err != nil {
		t.Fatal(err)
	}
	defer res.Body.Close()
	if res.StatusCode != http.StatusOK {
		t.Fatalf("status=%d", res.StatusCode)
	}
	var view SessionDetailView
	if err := json.NewDecoder(res.Body).Decode(&view); err != nil {
		t.Fatal(err)
	}
	if view.DetailStatus != StatusSuccess || len(view.ObservedEvents) != 2 || view.ObservedEvents[1].ToolName != "bash" {
		t.Fatalf("observed events missing: %+v", view)
	}
	if len(view.Capabilities) != 0 || !view.Session.ReadOnly || !view.Session.IsObserved {
		t.Fatalf("observed session must stay read-only: %+v", view)
	}
	if view.ObservedSession == nil || !view.ObservedSession.ReadOnly {
		t.Fatalf("observed meta missing: %+v", view.ObservedSession)
	}
	if view.Terminal.Status != StatusUnsupported || view.FileTreeStatus != StatusUnsupported || view.DiffPreview.Status != StatusUnsupported {
		t.Fatalf("unsupported content states missing: %+v", view)
	}
	_ = app
}

func TestBuildSessionDetailFailureReturnsSafeView(t *testing.T) {
	src := &fakeSources{
		snapshot: testSnapshot(),
		sessions: []SessionObservation{{SessionID: "native-1", NodeID: "node_1", Adapter: "claude", IsObserved: true}},
	}
	detail := &observedFakeDetail{err: domain.Err(domain.CodePathUnavailable)}
	app, srv := testAppWithSources(t, src, detail, nil)
	defer srv.Close()
	res, _ := http.Get(srv.URL + "/api/workbench")
	_ = res.Body.Close()
	res, err := http.Get(srv.URL + "/api/session-detail?session_id=native-1")
	if err != nil {
		t.Fatal(err)
	}
	defer res.Body.Close()
	if res.StatusCode != http.StatusOK {
		t.Fatalf("failed detail must be 200 safe view, got %d", res.StatusCode)
	}
	var view SessionDetailView
	if err := json.NewDecoder(res.Body).Decode(&view); err != nil {
		t.Fatal(err)
	}
	if view.DetailStatus != StatusOffline || view.DetailNote == "" || view.NextAction == nil || view.NextAction.Kind != "retry" {
		t.Fatalf("safe failure view missing: %+v", view)
	}
	if len(view.ObservedEvents) != 0 || len(view.Capabilities) != 0 || len(view.Approvals) != 0 {
		t.Fatalf("failure view leaked data/controls: %+v", view)
	}
	// Unknown session is still 404.
	res2, _ := http.Get(srv.URL + "/api/session-detail?session_id=does-not-exist")
	if res2.StatusCode != http.StatusNotFound {
		t.Fatalf("unknown session status=%d", res2.StatusCode)
	}
	_ = app
}

func TestBuildSessionDetailManagedSnapshotFailureClearsControls(t *testing.T) {
	src := &fakeSources{
		snapshot: testSnapshot(),
		sessions: []SessionObservation{{SessionID: "s1", NodeID: "node_1", Adapter: "codex", State: "running",
			Capabilities: []string{"session.send_prompt", "session.pause"}}},
	}
	detail := &fakeDetail{snapshotErr: domain.Err(domain.CodePathUnavailable)}
	_, srv := testAppWithSources(t, src, detail, nil)
	defer srv.Close()
	res, _ := http.Get(srv.URL + "/api/workbench")
	_ = res.Body.Close()
	res, err := http.Get(srv.URL + "/api/session-detail?session_id=s1")
	if err != nil {
		t.Fatal(err)
	}
	defer res.Body.Close()
	if res.StatusCode != http.StatusOK {
		t.Fatalf("status=%d", res.StatusCode)
	}
	var view SessionDetailView
	if err := json.NewDecoder(res.Body).Decode(&view); err != nil {
		t.Fatal(err)
	}
	if view.DetailStatus != StatusOffline || len(view.Capabilities) != 0 || view.NextAction == nil || view.NextAction.Kind != "retry" {
		t.Fatalf("managed failure view wrong: %+v", view)
	}
}

func TestStopAndInterruptControlsMap(t *testing.T) {
	view := BuildSessionDetail(
		SessionView{SessionID: "s1", Capabilities: []string{"session.stop", "session.interrupt", "session.send_prompt"}},
		nil, nil, DiffPreview{}, nil, Diagnostics{},
	)
	want := map[string]bool{"stop": true, "interrupt": true, "send_prompt": true}
	for _, c := range view.Capabilities {
		delete(want, c)
	}
	if len(want) != 0 {
		t.Fatalf("controls missing: %+v", view.Capabilities)
	}
}

type recordingSink struct {
	envs []domain.CommandEnvelope
	res  *CommandSubmitResult
	err  error
}

func (r *recordingSink) SubmitSigned(_ context.Context, env domain.CommandEnvelope) error {
	r.envs = append(r.envs, env)
	return r.err
}

func (r *recordingSink) SubmitSignedResult(_ context.Context, env domain.CommandEnvelope) (*CommandSubmitResult, error) {
	r.envs = append(r.envs, env)
	return r.res, r.err
}

func TestCommandPayloadsForStartImportStopInterrupt(t *testing.T) {
	signer := testSigner(t, &fakeSources{})
	clock := domain.NewFakeClock(time.UnixMilli(1700000000000))
	sink := &recordingSink{}
	svc := NewCommandService(clock, 5*time.Minute, signer, sink)

	// start_session: codex only, validated enums, model id passes through.
	res, err := svc.Submit(context.Background(), CommandRequest{Kind: "start_session", SpaceID: "sp", NodeID: "node_1",
		Adapter: "codex", Model: "gpt-5", Sandbox: "read-only", ApprovalPolicy: "never"})
	if err != nil || res.State != CommandInProgress {
		t.Fatalf("start submit: %+v %v", res, err)
	}
	if len(sink.envs) != 1 || sink.envs[0].Type != domain.CommandTypeSessionStart || sink.envs[0].Target.SessionID != "" {
		t.Fatalf("start envelope: %+v", sink.envs)
	}
	payload, err := domain.DecodeSessionStartPayload(sink.envs[0].Payload)
	if err != nil || payload.Adapter != "codex" {
		t.Fatalf("start payload: %+v %v", payload, err)
	}
	var scenario map[string]any
	if err := json.Unmarshal(payload.Scenario, &scenario); err != nil {
		t.Fatal(err)
	}
	ws, _ := scenario["lemonade_workspace"].(map[string]any)
	if ws["mode"] != "session" || ws["sandbox"] != "read-only" || ws["approval_policy"] != "never" || scenario["model"] != "gpt-5" {
		t.Fatalf("start scenario: %s", payload.Scenario)
	}
	if _, ok := scenario["cwd"]; ok {
		t.Fatalf("desktop must not send a path: %s", payload.Scenario)
	}

	// Unsupported adapter, invalid enums rejected before signing.
	for _, req := range []CommandRequest{
		{Kind: "start_session", SpaceID: "sp", NodeID: "node_1", Adapter: "claude"},
		{Kind: "start_session", SpaceID: "sp", NodeID: "node_1", Adapter: "codex", Sandbox: "full"},
		{Kind: "start_session", SpaceID: "sp", NodeID: "node_1", Adapter: "codex", ApprovalPolicy: "always"},
	} {
		if _, err := svc.Submit(context.Background(), req); err == nil {
			t.Fatalf("invalid start accepted: %+v", req)
		}
	}
	if len(sink.envs) != 1 {
		t.Fatalf("invalid starts were signed: %d", len(sink.envs))
	}

	// import_session: empty target, zero preconditions, mode=observed.
	res, err = svc.Submit(context.Background(), CommandRequest{Kind: "import_session", SpaceID: "sp", NodeID: "node_1",
		Adapter: "codex", SessionID: "native-9"})
	if err != nil || res.State != CommandInProgress {
		t.Fatalf("import submit: %+v %v", res, err)
	}
	imp := sink.envs[1]
	if imp.Type != domain.CommandTypeSessionRestore || imp.Target.SessionID != "" || imp.Target.IncarnationID != "" ||
		imp.Preconditions != (domain.CommandPreconditions{}) {
		t.Fatalf("import envelope: %+v", imp)
	}
	rp, err := domain.DecodeSessionRestorePayload(imp.Payload)
	if err != nil || rp.Adapter != "codex" || rp.NativeSessionID != "native-9" {
		t.Fatalf("import payload: %+v %v", rp, err)
	}
	var rsc map[string]any
	_ = json.Unmarshal(rp.Scenario, &rsc)
	rws, _ := rsc["lemonade_workspace"].(map[string]any)
	if rws["mode"] != "observed" {
		t.Fatalf("import scenario: %s", rp.Scenario)
	}

	// stop/interrupt payloads.
	if _, err := svc.Submit(context.Background(), CommandRequest{Kind: "stop", SpaceID: "sp", NodeID: "node_1", SessionID: "s1"}); err != nil {
		t.Fatal(err)
	}
	stopEnv := sink.envs[2]
	if stopEnv.Type != domain.CommandTypeSessionStop || stopEnv.Target.SessionID != "s1" {
		t.Fatalf("stop envelope: %+v", stopEnv)
	}
	sp, err := domain.DecodeSessionStopPayload(stopEnv.Payload)
	if err != nil || sp.Reason != "user" {
		t.Fatalf("stop payload: %+v %v", sp, err)
	}
	if _, err := svc.Submit(context.Background(), CommandRequest{Kind: "interrupt", SpaceID: "sp", NodeID: "node_1", SessionID: "s1"}); err != nil {
		t.Fatal(err)
	}
	intEnv := sink.envs[3]
	if intEnv.Type != domain.CommandTypeSessionInterrupt || domain.DecodeSessionInterruptPayload(intEnv.Payload) != nil {
		t.Fatalf("interrupt envelope: %+v", intEnv)
	}
}

func TestCommandRetryMakesNewIDAndFailureIsNotReEnqueued(t *testing.T) {
	signer := testSigner(t, &fakeSources{})
	clock := domain.NewFakeClock(time.UnixMilli(1700000000000))
	sink := &recordingSink{res: &CommandSubmitResult{Status: domain.CommandRejected, ReasonCode: domain.CodeUnsupportedCapability}}
	svc := NewCommandService(clock, 5*time.Minute, signer, sink)
	req := CommandRequest{Kind: "pause", SpaceID: "sp", NodeID: "node_1", SessionID: "s1"}
	res, err := svc.Submit(context.Background(), req)
	if err != nil {
		t.Fatal(err)
	}
	if res.State != CommandFailure || res.Status != StatusFailure || res.ReasonCode != domain.CodeUnsupportedCapability {
		t.Fatalf("rejected submit result: %+v", res)
	}
	if len(sink.envs) != 1 {
		t.Fatalf("sink count=%d", len(sink.envs))
	}
	// Same request is not re-enqueued and reports the failure.
	again, _ := svc.Submit(context.Background(), req)
	if again.State != CommandFailure || again.CommandID != res.CommandID || len(sink.envs) != 1 {
		t.Fatalf("duplicate failure re-enqueued: %+v, %d", again, len(sink.envs))
	}
	// Retry increments the sequence and yields a new command id.
	sink.res = &CommandSubmitResult{Status: domain.CommandAccepted}
	retry := req
	retry.Retry = 1
	next, _ := svc.Submit(context.Background(), retry)
	if next.CommandID == res.CommandID || len(sink.envs) != 2 || next.State != CommandInProgress {
		t.Fatalf("retry did not create a new command: %+v", next)
	}
}

func TestCommandStartCapturesNodeSessionID(t *testing.T) {
	signer := testSigner(t, &fakeSources{})
	clock := domain.NewFakeClock(time.UnixMilli(1700000000000))
	sink := &recordingSink{res: &CommandSubmitResult{Status: domain.CommandAccepted, SessionID: "ses_new"}}
	svc := NewCommandService(clock, 5*time.Minute, signer, sink)
	res, err := svc.Submit(context.Background(), CommandRequest{Kind: "start_session", SpaceID: "sp", NodeID: "node_1", Adapter: "codex"})
	if err != nil {
		t.Fatal(err)
	}
	if res.SessionID != "ses_new" || res.State != CommandInProgress {
		t.Fatalf("start submit result: %+v", res)
	}
}

func TestHTTPCommandsRejectClientNodeIDAndObservedWrites(t *testing.T) {
	src := &fakeSources{
		snapshot: testSnapshot(),
		agents:   []AgentObservation{{Agent: "codex", NodeID: "node_1", Available: true, Models: []string{"gpt-5"}, ModelOptions: []ModelOption{{ID: "gpt-5", DisplayName: "GPT-5"}}, Capabilities: []string{"session.start"}}},
		sessions: []SessionObservation{{SessionID: "obs-1", NodeID: "node_1", Adapter: "claude", IsObserved: true}},
	}
	app, srv := testAppWithSources(t, src, &fakeDetail{}, nil)
	defer srv.Close()
	res, _ := http.Get(srv.URL + "/api/workbench")
	_ = res.Body.Close()

	post := func(body string) (int, map[string]any) {
		r, err := http.Post(srv.URL+"/api/commands", "application/json", strings.NewReader(body))
		if err != nil {
			t.Fatal(err)
		}
		defer r.Body.Close()
		var out map[string]any
		_ = json.NewDecoder(r.Body).Decode(&out)
		return r.StatusCode, out
	}
	if code, out := post(`{"kind":"pause","node_id":"node_1","session_id":"obs-1"}`); code != http.StatusBadRequest || out["error"] != domain.CodeInvalidPayload {
		t.Fatalf("node_id accepted: %d %v", code, out)
	}
	if code, out := post(`{"kind":"send_prompt","session_id":"obs-1","text":"hi"}`); code != http.StatusBadRequest || out["error"] != domain.CodeUnsupportedCapability {
		t.Fatalf("observed write accepted: %d %v", code, out)
	}
	if code, out := post(`{"kind":"start_session","adapter":"claude"}`); code != http.StatusBadRequest || out["error"] != domain.CodeUnsupportedCapability {
		t.Fatalf("non-codex start accepted: %d %v", code, out)
	}
	if code, out := post(`{"kind":"start_session","adapter":"codex","model":"not-a-model"}`); code != http.StatusBadRequest || out["error"] != domain.CodeInvalidPayload {
		t.Fatalf("unknown model accepted: %d %v", code, out)
	}
	if code, out := post(`{"kind":"start_session","adapter":"codex","sandbox":"full"}`); code != http.StatusBadRequest || out["error"] != domain.CodeInvalidPayload {
		t.Fatalf("invalid sandbox accepted: %d %v", code, out)
	}
	// Valid start resolves the node from the signed agent read and is accepted.
	if code, out := post(`{"kind":"start_session","adapter":"codex","model":"gpt-5","sandbox":"workspace-write","approval_policy":"on-request"}`); code != http.StatusAccepted || out["status"] != string(StatusInProgress) {
		t.Fatalf("valid start rejected: %d %v", code, out)
	}
	_ = app
}

func TestCommandResolvesApprovalHandleWithoutSessionID(t *testing.T) {
	src := &fakeSources{snapshot: testSnapshot()}
	signer := testSigner(t, src)
	clock := domain.NewFakeClock(time.UnixMilli(1700000000000))
	sink := &recordingSink{res: &CommandSubmitResult{Status: domain.CommandAccepted}}
	svc := NewCommandService(clock, 5*time.Minute, signer, sink)
	b := NewBuilder(Config{Clock: clock, Sources: src})
	cache := NewCache(t.TempDir() + "/view.json")
	app := NewApp(b, svc, cache, "sp_test", signer, AssetHandler())
	srv := httptest.NewServer(app.Handler())
	defer srv.Close()
	handle := app.actionHandles().Register("node_1", "ses_1", "real-approval-1")
	body := `{"kind":"approve","approval_id":"` + handle + `"}`
	res, err := http.Post(srv.URL+"/api/commands", "application/json", strings.NewReader(body))
	if err != nil {
		t.Fatal(err)
	}
	defer res.Body.Close()
	if res.StatusCode != http.StatusAccepted {
		t.Fatalf("status=%d", res.StatusCode)
	}
	if len(sink.envs) != 1 || sink.envs[0].Target.NodeID != "node_1" || sink.envs[0].Target.SessionID != "ses_1" {
		t.Fatalf("handle did not resolve target: %+v", sink.envs)
	}
	p, err := domain.DecodeApprovalResolvePayload(sink.envs[0].Payload)
	if err != nil || p.ApprovalID != "real-approval-1" || p.Decision != "approve" {
		t.Fatalf("approval payload: %+v %v", p, err)
	}
	// Unknown handle is rejected.
	bad, _ := http.Post(srv.URL+"/api/commands", "application/json", strings.NewReader(`{"kind":"reject","approval_id":"ah_unknown"}`))
	if bad.StatusCode != http.StatusBadRequest {
		t.Fatalf("unknown handle status=%d", bad.StatusCode)
	}
}

func TestTicketCatalogUsesOpaqueKeysAndRealEvidence(t *testing.T) {
	ctrl := &fakeTicketControl{
		ticket: domain.TicketTargetShape{TicketID: "tkt_1", State: domain.TicketReview, RawGoal: "修复登录",
			Milestones: []domain.Milestone{{Text: "完成修复", State: "completed"}, {Text: "回归", State: "pending"}},
			Delivery:   domain.DeliveryRecord{BundleRef: "bnd_1", State: "candidate"}},
		bundle: domain.EvidenceBundleShape{BundleID: "bnd_1", State: domain.BundleReady,
			CommitEvidence: []domain.CommitEvidence{{RepoID: "repo-secret", ExitCode: 0}},
			DiffEvidence:   []domain.DiffEvidence{{RepoID: "repo-secret", ExitCode: 1}},
			TestEvidence:   []domain.TestEvidence{{Status: "passed"}, {Status: "failed"}},
			Integrity:      domain.EvidenceIntegrity{BundleDigest: "digest-abc"}},
	}
	app := testGoalReviewApp(ctrl)
	rec := httptest.NewRecorder()
	app.Handler().ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/api/goal-review", nil))
	if rec.Code != http.StatusOK {
		t.Fatalf("status=%d", rec.Code)
	}
	body := rec.Body.String()
	for _, banned := range []string{"tkt_1", "bnd_1", "repo-secret", "ticket_id", "attempt_id", "bundle_id", "node_id", "session_id", "Provider", "API Key", "worktree", "protocol", "endpoint"} {
		if strings.Contains(strings.ToLower(body), strings.ToLower(banned)) {
			t.Fatalf("ticket view leaked %q: %s", banned, body)
		}
	}
	var view TicketReviewView
	if err := json.Unmarshal(rec.Body.Bytes(), &view); err != nil {
		t.Fatal(err)
	}
	if len(view.Catalog) != 1 || view.Catalog[0].Key == "" || view.Catalog[0].Key == "tkt_1" || !view.Catalog[0].Current {
		t.Fatalf("catalog missing/unsafe: %+v", view.Catalog)
	}
	if view.Catalog[0].MilestoneDone != 1 || view.Catalog[0].MilestoneTotal != 2 || view.CurrentKey != view.Catalog[0].Key {
		t.Fatalf("catalog summary wrong: %+v", view.Catalog[0])
	}
	if view.Evidence == nil || len(view.Evidence.Commits) != 1 || view.Evidence.Commits[0].Source != "本机记录" ||
		len(view.Evidence.Diffs) != 1 || view.Evidence.Diffs[0].Result != "失败" || len(view.Evidence.Tests) != 2 {
		t.Fatalf("evidence wrong: %+v", view.Evidence)
	}
	if len(view.Milestones) != 2 || view.Milestones[0].StateLabel != "已完成" || view.Delivery == nil || view.Delivery.StateLabel == "" {
		t.Fatalf("milestones/delivery wrong: %+v %+v", view.Milestones, view.Delivery)
	}
	if view.ApprovalStatus != StatusEmpty || view.ApprovalNote != "暂无待处理审批" {
		t.Fatalf("approval empty state wrong: %+v", view.ApprovalStatus)
	}
	if view.ScheduleState != StatusUnsupported || view.ScheduleNote == "" {
		t.Fatalf("schedule state wrong: %+v", view.ScheduleState)
	}

	// Selecting by key switches the current ticket; unknown key is 404.
	key := view.CurrentKey
	rec2 := httptest.NewRecorder()
	app.Handler().ServeHTTP(rec2, httptest.NewRequest(http.MethodGet, "/api/goal-review?key="+key, nil))
	if rec2.Code != http.StatusOK {
		t.Fatalf("key get status=%d", rec2.Code)
	}
	rec3 := httptest.NewRecorder()
	app.Handler().ServeHTTP(rec3, httptest.NewRequest(http.MethodGet, "/api/goal-review?key=deadbeefdeadbeef", nil))
	if rec3.Code != http.StatusNotFound {
		t.Fatalf("unknown key status=%d", rec3.Code)
	}
}

func TestTicketEvidenceReadFailureSurfacesAndKeepsSummary(t *testing.T) {
	ctrl := &fakeTicketControl{
		ticket: domain.TicketTargetShape{TicketID: "tkt_1", State: domain.TicketReview, RawGoal: "修复登录",
			Milestones: []domain.Milestone{{Text: "完成修复", State: "pending"}},
			Delivery:   domain.DeliveryRecord{BundleRef: "bnd_1"}},
	}
	app := testGoalReviewApp(ctrl)
	ctrl.readErr = nil
	// Make only the evidence read fail.
	evFail := &evidenceFailFake{fakeTicketControl: *ctrl}
	app.SetTicketControl(evFail, testIdentityForApp(), "space")
	app.SetCurrentTicketID("tkt_1")
	rec := httptest.NewRecorder()
	app.Handler().ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/api/goal-review", nil))
	if rec.Code != http.StatusOK {
		t.Fatalf("status=%d", rec.Code)
	}
	var view TicketReviewView
	if err := json.Unmarshal(rec.Body.Bytes(), &view); err != nil {
		t.Fatal(err)
	}
	if view.EvidenceStatus != StatusOffline || view.EvidenceNote == "" || view.Evidence != nil {
		t.Fatalf("evidence failure not surfaced: %+v", view)
	}
	if view.Goal != "修复登录" || len(view.Milestones) != 1 || view.NextAction.Kind != "review_accept" {
		t.Fatalf("summary lost on evidence failure: %+v", view)
	}
}

type evidenceFailFake struct {
	fakeTicketControl
}

func (f *evidenceFailFake) ReadTicket(ctx context.Context, id *client.Identity, spaceID, kind, targetID string, issuedAt, expiresAt int64) ([]byte, error) {
	if kind == domain.ReadRequestKindEvidence {
		return nil, domain.Err(domain.CodePathUnavailable)
	}
	return f.fakeTicketControl.ReadTicket(ctx, id, spaceID, kind, targetID, issuedAt, expiresAt)
}

func TestTicketApprovalsFromSnapshotAndHandleDegrade(t *testing.T) {
	ctrl := &fakeTicketControl{
		ticket: domain.TicketTargetShape{TicketID: "tkt_1", State: domain.TicketInProgress, RawGoal: "修复登录"},
	}
	detail := &fakeDetail{snapshot: &SnapshotData{
		Session:   SessionView{SessionID: "ses_1"},
		Approvals: []ApprovalView{{ApprovalID: "real-ap-1", ActionSummary: "运行命令", Status: "pending", Allowed: []string{"approve", "reject"}}},
	}}
	app := testGoalReviewApp(ctrl)
	app.SetTicketControl(ctrl, testIdentityForApp(), "space")
	app.SetCurrentTicketID("tkt_1")
	ctrl.attempts = []string{"att_1"}
	ctrl.attemptShapes = map[string]domain.AttemptShape{
		"att_1": {AttemptID: "att_1", TicketID: "tkt_1", PrimarySessionID: "ses_1", NodeID: "node_1"},
	}
	app.ticketControl.Detail = detail
	rec := httptest.NewRecorder()
	app.Handler().ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/api/goal-review", nil))
	if rec.Code != http.StatusOK {
		t.Fatalf("status=%d", rec.Code)
	}
	var view TicketReviewView
	if err := json.Unmarshal(rec.Body.Bytes(), &view); err != nil {
		t.Fatal(err)
	}
	if view.ApprovalStatus != StatusSuccess || len(view.Approvals) != 1 {
		t.Fatalf("approvals missing: %+v", view)
	}
	handle := view.Approvals[0].ApprovalID
	if !strings.HasPrefix(handle, "ah_") {
		t.Fatalf("approval handle = %q", handle)
	}
	resolved, ok := app.actionHandles().Resolve(handle)
	if !ok || resolved.NodeID != "node_1" || resolved.SessionID != "ses_1" || resolved.ApprovalID != "real-ap-1" {
		t.Fatalf("handle mapping wrong: %+v %v", resolved, ok)
	}
	body := mustJSONString(t, view)
	if strings.Contains(body, "real-ap-1") || strings.Contains(body, "ses_1") || strings.Contains(body, "node_1") {
		t.Fatalf("internal ids leaked in approval view: %s", body)
	}

	// Snapshot failure degrades without failing the page.
	app.ticketControl.Detail = &fakeDetail{snapshotErr: domain.Err(domain.CodePathUnavailable)}
	rec2 := httptest.NewRecorder()
	app.Handler().ServeHTTP(rec2, httptest.NewRequest(http.MethodGet, "/api/goal-review", nil))
	if rec2.Code != http.StatusOK {
		t.Fatalf("degraded status=%d", rec2.Code)
	}
	var view2 TicketReviewView
	_ = json.Unmarshal(rec2.Body.Bytes(), &view2)
	if view2.ApprovalStatus != StatusOffline || view2.ApprovalNote == "" || view2.Goal != "修复登录" {
		t.Fatalf("snapshot failure not degraded: %+v", view2)
	}
}

func TestTicketReviewAcceptKeyBindingAndErrors(t *testing.T) {
	ctrl := &fakeTicketControl{
		ticket: domain.TicketTargetShape{TicketID: "tkt_1", State: domain.TicketReview, RawGoal: "修复登录",
			Delivery: domain.DeliveryRecord{BundleRef: "bnd_1"}},
		bundle: domain.EvidenceBundleShape{BundleID: "bnd_1", State: domain.BundleReady,
			Integrity: domain.EvidenceIntegrity{BundleDigest: "digest-abc"}},
	}
	app := testGoalReviewApp(ctrl)
	ctrl.attempts = []string{}
	// Find the key from the catalog.
	rec := httptest.NewRecorder()
	app.Handler().ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/api/goal-review", nil))
	var view TicketReviewView
	_ = json.Unmarshal(rec.Body.Bytes(), &view)
	key := view.CurrentKey
	if key == "" {
		t.Fatal("current key missing")
	}
	// Key-bound accept.
	rec2 := httptest.NewRecorder()
	app.Handler().ServeHTTP(rec2, httptest.NewRequest(http.MethodPost, "/api/goal-review", strings.NewReader(`{"action":"review_accept","key":"`+key+`"}`)))
	if rec2.Code != http.StatusOK || len(ctrl.submits) != 1 {
		t.Fatalf("key accept failed: %d %s submits=%d", rec2.Code, rec2.Body.String(), len(ctrl.submits))
	}
	// Unknown key is rejected and never submits.
	rec3 := httptest.NewRecorder()
	app.Handler().ServeHTTP(rec3, httptest.NewRequest(http.MethodPost, "/api/goal-review", strings.NewReader(`{"action":"review_accept","key":"nope"}`)))
	if rec3.Code != http.StatusNotFound || len(ctrl.submits) != 1 {
		t.Fatalf("unknown key accept: %d submits=%d", rec3.Code, len(ctrl.submits))
	}
	// State not review -> 409 illegal_transition.
	ctrl.ticket.State = domain.TicketInProgress
	rec4 := httptest.NewRecorder()
	app.Handler().ServeHTTP(rec4, httptest.NewRequest(http.MethodPost, "/api/goal-review", strings.NewReader(`{"action":"review_accept","key":"`+key+`"}`)))
	if rec4.Code != http.StatusConflict || !strings.Contains(rec4.Body.String(), domain.CodeIllegalTransition) {
		t.Fatalf("illegal transition: %d %s", rec4.Code, rec4.Body.String())
	}
	// Bundle missing -> 400 evidence_incomplete.
	ctrl.ticket.State = domain.TicketReview
	ctrl.ticket.Delivery.BundleRef = ""
	rec5 := httptest.NewRecorder()
	app.Handler().ServeHTTP(rec5, httptest.NewRequest(http.MethodPost, "/api/goal-review", strings.NewReader(`{"action":"review_accept","key":"`+key+`"}`)))
	if rec5.Code != http.StatusBadRequest || !strings.Contains(rec5.Body.String(), domain.CodeEvidenceIncomplete) {
		t.Fatalf("evidence incomplete: %d %s", rec5.Code, rec5.Body.String())
	}
	// Evidence read failure -> 502 with the real reason, not evidence_incomplete.
	ctrl.ticket.Delivery.BundleRef = "bnd_1"
	evFail := &evidenceFailFake{fakeTicketControl: *ctrl}
	app.SetTicketControl(evFail, testIdentityForApp(), "space")
	app.SetCurrentTicketID("tkt_1")
	rec6 := httptest.NewRecorder()
	app.Handler().ServeHTTP(rec6, httptest.NewRequest(http.MethodPost, "/api/goal-review", strings.NewReader(`{"action":"review_accept"}`)))
	if rec6.Code != http.StatusBadGateway || !strings.Contains(rec6.Body.String(), domain.CodePathUnavailable) {
		t.Fatalf("evidence read failure: %d %s", rec6.Code, rec6.Body.String())
	}
	// Control-plane stale bundle -> 409 bundle_stale.
	ctrl.writeErr = domain.Err(domain.CodeBundleStale)
	app.SetTicketControl(ctrl, testIdentityForApp(), "space")
	app.SetCurrentTicketID("tkt_1")
	rec7 := httptest.NewRecorder()
	app.Handler().ServeHTTP(rec7, httptest.NewRequest(http.MethodPost, "/api/goal-review", strings.NewReader(`{"action":"review_accept"}`)))
	if rec7.Code != http.StatusConflict || !strings.Contains(rec7.Body.String(), domain.CodeBundleStale) {
		t.Fatalf("bundle stale mapping: %d %s", rec7.Code, rec7.Body.String())
	}
}

func TestTicketReadFailureReturnsSafeOfflineView(t *testing.T) {
	ctrl := &fakeTicketControl{readErr: domain.Err(domain.CodeControlPlaneOffline)}
	app := testGoalReviewApp(ctrl)
	rec := httptest.NewRecorder()
	app.Handler().ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/api/goal-review", nil))
	if rec.Code != http.StatusOK {
		t.Fatalf("status=%d", rec.Code)
	}
	var view TicketReviewView
	if err := json.Unmarshal(rec.Body.Bytes(), &view); err != nil {
		t.Fatal(err)
	}
	if view.Status != StatusOffline || view.NextAction.Kind != "retry" || !view.NextAction.Enabled || len(view.Catalog) != 0 {
		t.Fatalf("offline view wrong: %+v", view)
	}
	body := rec.Body.String()
	if strings.Contains(body, "tkt_1") || strings.Contains(body, "示例") {
		t.Fatalf("offline view leaked example/internal data: %s", body)
	}
}

func TestManagedReferencesNativeMatchesObservedSourceAndRef(t *testing.T) {
	cases := []struct {
		name string
		view *lemonadev1.SessionView
		want bool
	}{
		{"observed source", &lemonadev1.SessionView{ObservedSource: "codex:native-1"}, true},
		{"qualified ref", &lemonadev1.SessionView{NativeSessionRef: "codex:native-1"}, true},
		{"bare ref", &lemonadev1.SessionView{NativeSessionRef: "native-1"}, true},
		{"suffix ref", &lemonadev1.SessionView{NativeSessionRef: "thread:native-1"}, true},
		{"unrelated", &lemonadev1.SessionView{NativeSessionRef: "codex:other", ObservedSource: "codex:other"}, false},
		{"empty", &lemonadev1.SessionView{}, false},
	}
	for _, tc := range cases {
		if got := managedReferencesNative(tc.view, "codex", "native-1"); got != tc.want {
			t.Errorf("%s: got %v want %v", tc.name, got, tc.want)
		}
	}
	if managedReferencesNative(nil, "codex", "native-1") {
		t.Error("nil view must not match")
	}
}

func TestAgentFromProtoKeepsModelIDsAndDropsNodePrefix(t *testing.T) {
	v := &lemonadev1.AgentView{
		Agent: "codex", Version: "0.178.0", Installed: true, Available: true, Status: "available",
		Capabilities: []string{"session.start", "probe"},
		Models: []*lemonadev1.ModelLabel{
			{Id: "gpt-5", DisplayName: "GPT-5", IsDefault: true},
			{Id: "gpt-5-mini", DisplayName: ""},
		},
		ModelSelection: "cli_default", Restrictions: []string{"app_server_experimental"},
	}
	obs := agentFromProto(v, "node_1")
	if obs.NodeID != "node_1" || obs.Version != "0.178.0" || !obs.Installed || !obs.Available {
		t.Fatalf("agent meta: %+v", obs)
	}
	if len(obs.ModelOptions) != 2 || obs.ModelOptions[0].ID != "gpt-5" || obs.ModelOptions[0].DisplayName != "GPT-5" || !obs.ModelOptions[0].IsDefault {
		t.Fatalf("model options: %+v", obs.ModelOptions)
	}
	if len(obs.Models) != 2 || obs.Models[1] != "gpt-5-mini" {
		t.Fatalf("model labels: %+v", obs.Models)
	}
	for _, c := range obs.Capabilities {
		if strings.HasPrefix(c, "node:") {
			t.Fatalf("node prefix kept in capability: %+v", obs.Capabilities)
		}
	}
}

func TestObservedFromProtoKeepsReadOnlyMetadata(t *testing.T) {
	v := &lemonadev1.ObservedSessionView{
		Adapter: "claude", NativeSessionId: "native-1", Title: "标题", Summary: "摘要", Model: "Claude",
		UpdatedAt: 1700000000000, EventCount: 4, ReadOnly: true, RestoreSupported: true,
		Capabilities: []string{"history.discover"},
	}
	obs := observedFromProto(v, "node_1")
	if !obs.IsObserved || obs.Title != "标题" || obs.Summary != "摘要" || obs.EventCount != 4 || !obs.RestoreSupported {
		t.Fatalf("observed meta: %+v", obs)
	}
	if len(obs.Capabilities) != 0 {
		t.Fatalf("observed capabilities must be empty: %+v", obs.Capabilities)
	}
}

func TestConvertClientErrorMapsTransportCodes(t *testing.T) {
	err := convertClientError(errors.New("boom"))
	if !isDomainCode(err, domain.CodeInternal) {
		t.Fatalf("plain error -> %v", err)
	}
	if !isDomainCode(convertClientError(context.DeadlineExceeded), domain.CodePathUnavailable) {
		t.Fatal("deadline must map to path_unavailable")
	}
	if convertClientError(nil) != nil {
		t.Fatal("nil must stay nil")
	}
}

func TestBuilderResolversUseAuthoritativeFallbacks(t *testing.T) {
	clock := domain.NewFakeClock(time.UnixMilli(1700000000000))
	src := &fakeSources{snapshot: testSnapshot()}
	signer := testSigner(t, src)
	resolver := &fakeResolver{agentNode: "node_2", observedNode: "node_2", models: []ModelOption{{ID: "gpt-5", DisplayName: "GPT-5"}}}
	signer.Resolver = resolver
	b := NewBuilder(Config{Clock: clock, Sources: src})
	ctx := context.Background()

	node, err := b.ResolveAgentNode(ctx, signer, "sp", "codex", "session.start", nil)
	if err != nil || node != "node_2" || resolver.agentCalls != 1 {
		t.Fatalf("agent resolve: %q %v calls=%d", node, err, resolver.agentCalls)
	}
	models, err := b.AgentModels(ctx, signer, "sp", "node_2", "codex", nil)
	if err != nil || len(models) != 1 || models[0].ID != "gpt-5" {
		t.Fatalf("agent models: %+v %v", models, err)
	}
	obsNode, err := b.ResolveObservedSessionNode(ctx, signer, "sp", "claude", "native-1", nil)
	if err != nil || obsNode != "node_2" {
		t.Fatalf("observed resolve: %q %v", obsNode, err)
	}

	// Cache fast path picks the lexicographically smallest node.
	last := &WorkbenchView{Nodes: []NodeView{
		{NodeID: "node_b", Agents: []AgentView{{Name: "codex", Available: true, Models: []ModelOption{{ID: "m"}}, Capabilities: []string{"session.start"}}}},
		{NodeID: "node_a", Agents: []AgentView{{Name: "codex", Available: true, Models: []ModelOption{{ID: "m"}}, Capabilities: []string{"session.start"}}}},
	}}
	node, err = b.ResolveAgentNode(ctx, signer, "sp", "codex", "session.start", last)
	if err != nil || node != "node_a" {
		t.Fatalf("cache agent resolve: %q %v", node, err)
	}
	// Cached observed non-restorable rejects import.
	obsView := &WorkbenchView{Nodes: []NodeView{{NodeID: "node_a", Sessions: []SessionView{{SessionID: "n1", Adapter: "claude", IsObserved: true, RestoreSupported: false}}}}}
	if _, err := b.ResolveObservedSessionNode(ctx, signer, "sp", "claude", "n1", obsView); !isDomainCode(err, domain.CodeUnsupportedCapability) {
		t.Fatalf("non-restorable import err=%v", err)
	}
}

type fakeResolver struct {
	agentNode    string
	observedNode string
	models       []ModelOption
	agentCalls   int
}

func (f *fakeResolver) ResolveSessionNode(context.Context, domain.ReadRequest, string) (string, error) {
	return "", domain.Err(domain.CodeNotFound)
}
func (f *fakeResolver) ResolveAgentNode(context.Context, domain.ReadRequest, string, string) (string, error) {
	f.agentCalls++
	if f.agentNode == "" {
		return "", domain.Err(domain.CodeNotFound)
	}
	return f.agentNode, nil
}
func (f *fakeResolver) AgentModels(context.Context, domain.ReadRequest, string, string) ([]ModelOption, error) {
	return f.models, nil
}
func (f *fakeResolver) ResolveObservedSessionNode(context.Context, domain.ReadRequest, string, string) (string, error) {
	if f.observedNode == "" {
		return "", domain.Err(domain.CodeNotFound)
	}
	return f.observedNode, nil
}
