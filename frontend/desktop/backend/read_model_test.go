package desktop

import (
	"bytes"
	"context"
	"database/sql"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"reflect"
	"strings"
	"testing"
	"time"

	"github.com/lemonade-app/lemonade/internal/client"
	"github.com/lemonade-app/lemonade/internal/domain"
	"github.com/lemonade-app/lemonade/internal/localapi"
	lemonadev1 "github.com/lemonade-app/lemonade/internal/protocol/gen/lemonade/v1"
	"github.com/lemonade-app/lemonade/internal/runtime"
	"github.com/lemonade-app/lemonade/internal/store"
	"github.com/lemonade-app/lemonade/internal/superbot"
	"google.golang.org/protobuf/proto"
)

func readModelSources() *fakeSources {
	return &fakeSources{
		snapshot: testSnapshot(),
		agents: []AgentObservation{{
			Agent: "codex", NodeID: "node_1", Available: true,
			Models: []string{"gpt-5.5"}, Capabilities: []string{"session.takeover", "session.set_permission_mode"},
		}},
	}
}

func TestStaleSessionIsWritePausedAndExcludedFromLocationGroups(t *testing.T) {
	src := readModelSources()
	src.sessions = []SessionObservation{
		{
			SessionID: "s-stale", NodeID: "node_1", Adapter: "codex", ModelLabel: "gpt-5.5",
			State: "running", Capabilities: []string{"session.send_prompt", "session.takeover"},
			SelectedWorkspace: "payments · 主 checkout",
			Binding: &domain.WorkspaceBinding{
				Status: domain.WorkspaceBindingStale, Generation: 5, LeaseEpoch: 3,
				LastConfirmedAt: "2026-12-22T09:14:00Z", DriftReasons: []string{"workspace_missing"},
			},
			ExecutionRef: &domain.WorkspaceRef{WorkspaceID: "ws-old"},
		},
		{
			SessionID: "s-healthy", NodeID: "node_1", Adapter: "codex", ModelLabel: "gpt-5.5",
			State: "running", Capabilities: []string{"session.send_prompt"},
			SelectedWorkspace: "payments · 主 checkout", ActualExecutionLocation: "payments · 功能分支 api-v2",
			Binding: &domain.WorkspaceBinding{Status: domain.WorkspaceBindingBound, Generation: 3, LeaseEpoch: 2,
				LastConfirmedAt: "2026-12-22T10:02:00Z"},
		},
	}
	b := NewBuilder(Config{Clock: domain.NewFakeClock(time.UnixMilli(1700000000000))})
	view, err := b.BuildWorkbench(context.Background(), testSigner(t, src), "sp_test", nil)
	if err != nil {
		t.Fatal(err)
	}
	sessions := map[string]SessionView{}
	for _, s := range view.Nodes[0].Sessions {
		sessions[s.SessionID] = s
	}
	stale := sessions["s-stale"]
	if !stale.WritePaused || stale.WritePausedReason == "" {
		t.Fatalf("stale session not write paused: %+v", stale)
	}
	if stale.WorkspaceBinding.Status != bindingStale || stale.InternalVersion != 5 || stale.OccupancyEpoch != 3 {
		t.Fatalf("stale binding projection wrong: %+v", stale)
	}
	if stale.LastConfirmedAt != "2026-12-22T09:14:00Z" || len(stale.DriftReasons) != 1 || stale.DriftReasons[0] != "原执行位置已不可用" {
		t.Fatalf("stale reasons/time wrong: %+v", stale)
	}
	if stale.CanTakeover || !stale.CanRebind || !stale.CanFork {
		t.Fatalf("stale recovery flags wrong: %+v", stale)
	}

	groups := map[string]WorkspaceGroupView{}
	for _, g := range view.WorkspaceViews {
		groups[g.Label] = g
	}
	untrusted, ok := groups["位置不可信"]
	if !ok || len(untrusted.Sessions) != 1 || untrusted.Sessions[0].SessionID != "s-stale" {
		t.Fatalf("stale session missing from untrusted group: %+v", view.WorkspaceViews)
	}
	normal, ok := groups["payments · 功能分支 api-v2"]
	if !ok || len(normal.Sessions) != 1 || normal.Sessions[0].SessionID != "s-healthy" {
		t.Fatalf("healthy session missing from location group: %+v", view.WorkspaceViews)
	}
	for _, g := range view.WorkspaceViews {
		if g.Kind == groupKindLocation {
			for _, s := range g.Sessions {
				if s.SessionID == "s-stale" {
					t.Fatal("sticky session attached to a normal execution location group")
				}
			}
		}
	}

	detail := BuildSessionDetail(stale, nil, nil, DiffPreview{}, nil, Diagnostics{})
	if len(detail.Capabilities) != 0 {
		t.Fatalf("stale detail exposed write controls: %+v", detail.Capabilities)
	}
	actions := map[string]RiskActionView{}
	for _, a := range detail.RiskActions {
		actions[a.Kind] = a
	}
	if !actions["session.rebind_workspace"].Enabled || !actions["session.fork"].Enabled {
		t.Fatalf("stale recovery actions disabled: %+v", detail.RiskActions)
	}
	if actions["session.takeover"].Enabled || actions["session.stop"].Enabled {
		t.Fatalf("stale write actions enabled: %+v", detail.RiskActions)
	}
	for _, a := range detail.RiskActions {
		if !a.ConfirmTokenRequired || a.Impact == "" || a.Consequence == "" {
			t.Fatalf("risk action missing confirmation contract: %+v", a)
		}
	}
}

func TestAllSessionsIncludeBotAndCodingSessions(t *testing.T) {
	src := readModelSources()
	src.sessions = []SessionObservation{
		{
			SessionID: "S-49", NodeID: "node_1", Adapter: "codex", ModelLabel: "gpt-5.5",
			State: "running", SessionKind: sessionKindCoding, SelectedWorkspace: "payments · 主 checkout",
			ActualExecutionLocation: "payments · 功能分支 api-v2",
			Binding:                 &domain.WorkspaceBinding{Status: domain.WorkspaceBindingBound, Generation: 3, LeaseEpoch: 2},
		},
		{
			SessionID: "bot-lemon", BotName: "lemon", NodeID: "node_1", Adapter: "codex", ModelLabel: "gpt-5.5",
			State: "running", SessionKind: sessionKindBot, Effort: "high",
			Skills: []string{"目标拆解", "跨会话分析"}, BotWorkspaces: []string{"payments", "web"},
			SessionScope: []string{"跟随工作区"}, FollowedTickets: []string{"支付重试"},
		},
		{
			SessionID: "bot-review", BotName: "review", NodeID: "node_1", Adapter: "claude", ModelLabel: "claude-sonnet-4-6",
			State: "idle", SessionKind: sessionKindBot, Effort: "high",
			Skills: []string{"代码评审"}, BotWorkspaces: []string{"payments"},
		},
	}
	b := NewBuilder(Config{Clock: domain.NewFakeClock(time.UnixMilli(1700000000000))})
	view, err := b.BuildWorkbench(context.Background(), testSigner(t, src), "sp_test", nil)
	if err != nil {
		t.Fatal(err)
	}
	kinds := map[string]string{}
	for _, s := range view.Nodes[0].Sessions {
		kinds[s.SessionID] = s.SessionKind
	}
	if len(kinds) != 3 || kinds["S-49"] != "coding" || kinds["bot-lemon"] != "bot" || kinds["bot-review"] != "bot" {
		t.Fatalf("all sessions view missing bot/coding entries: %+v", kinds)
	}
	groups := map[string]WorkspaceGroupView{}
	for _, g := range view.WorkspaceViews {
		groups[g.Label] = g
	}
	botGroup, ok := groups["不绑定执行位置"]
	if !ok || len(botGroup.Sessions) != 2 {
		t.Fatalf("bot group missing: %+v", view.WorkspaceViews)
	}
	if len(view.Bots) != 2 || view.Bots[0].Name != "lemon" || view.Bots[0].Kind != "默认 bot（不可删除）" {
		t.Fatalf("default lemon bot missing: %+v", view.Bots)
	}
	lemon := view.Bots[0]
	if lemon.Agent != "codex" || lemon.Model != "gpt-5.5" || lemon.Effort != "high" ||
		len(lemon.Skills) != 2 || len(lemon.Workspaces) != 2 || len(lemon.SessionScope) != 1 || len(lemon.FollowedTickets) != 1 {
		t.Fatalf("bot fields not projected: %+v", lemon)
	}
	if view.Bots[1].Name != "review" || view.Bots[1].Kind != "自定义 bot" {
		t.Fatalf("custom bot missing: %+v", view.Bots[1])
	}
	if !view.Schedule.Available && (view.Schedule.Items == nil || view.Schedule.Status != StatusUnsupported) {
		t.Fatalf("schedule read-only empty view wrong: %+v", view.Schedule)
	}
}

func TestDualColumnAndThreeStateProjectionFromBinding(t *testing.T) {
	requested := &domain.WorkspaceRef{WorkspaceID: "ws-requested"}
	execution := &domain.WorkspaceRef{
		WorkspaceID: "ws-isolated",
		Worktrees:   []domain.WorktreeRef{{RepositoryID: "lemonade/payments", BaseSHA: "abcdef1234567890"}},
	}
	src := readModelSources()
	src.sessions = []SessionObservation{
		{
			SessionID: "aligned", NodeID: "node_1", Adapter: "codex", State: "running",
			SelectedWorkspace: "infra · chore/ci-cache", ActualExecutionLocation: "infra · chore/ci-cache",
			Binding:      &domain.WorkspaceBinding{Status: domain.WorkspaceBindingBound, Generation: 1, LeaseEpoch: 1, LastConfirmedAt: "t1"},
			RequestedRef: &domain.WorkspaceRef{WorkspaceID: "ws-a"}, ExecutionRef: &domain.WorkspaceRef{WorkspaceID: "ws-a"},
		},
		{
			SessionID: "isolated", NodeID: "node_1", Adapter: "codex", State: "running",
			SelectedWorkspace: "payments · 主 checkout", ActualExecutionLocation: "payments · 功能分支 api-v2",
			ExecutionBranch: "feat/api-v2", ExecutionDiffSummary: "+487 −96",
			Binding:      &domain.WorkspaceBinding{Status: domain.WorkspaceBindingBound, Generation: 3, LeaseEpoch: 2, LastConfirmedAt: "t2"},
			RequestedRef: requested, ExecutionRef: execution,
		},
		{
			SessionID: "stale", NodeID: "node_1", Adapter: "codex", State: "running",
			SelectedWorkspace: "web · 主 checkout",
			Binding:           &domain.WorkspaceBinding{Status: domain.WorkspaceBindingStale, Generation: 4, LeaseEpoch: 2, LastConfirmedAt: "t3", DriftReasons: []string{"workspace_base_changed"}},
			RequestedRef:      requested,
		},
	}
	b := NewBuilder(Config{Clock: domain.NewFakeClock(time.UnixMilli(1700000000000))})
	view, err := b.BuildWorkbench(context.Background(), testSigner(t, src), "sp_test", nil)
	if err != nil {
		t.Fatal(err)
	}
	got := map[string]SessionView{}
	for _, s := range view.Nodes[0].Sessions {
		got[s.SessionID] = s
	}
	if got["aligned"].WorkspaceBinding.Status != bindingAligned || got["aligned"].WorkspaceBinding.StatusLabel != "与选定一致" {
		t.Fatalf("aligned projection wrong: %+v", got["aligned"])
	}
	iso := got["isolated"]
	if iso.WorkspaceBinding.Status != bindingIsolated || iso.WorkspaceBinding.StatusLabel != "已隔离（正常）" {
		t.Fatalf("isolated projection wrong: %+v", iso.WorkspaceBinding)
	}
	if iso.SelectedWorkspace != "payments · 主 checkout" || iso.ActualExecutionLocation != "payments · 功能分支 api-v2" {
		t.Fatalf("dual columns wrong: %+v", iso)
	}
	if iso.ExecutionLocation.Repo != "lemonade/payments" || iso.ExecutionLocation.Branch != "feat/api-v2" ||
		iso.ExecutionLocation.Base != "abcdef12" || iso.ExecutionLocation.DiffSummary != "+487 −96" ||
		!strings.HasPrefix(iso.ExecutionLocation.RedactedLocation, "loc_") {
		t.Fatalf("execution location projection wrong: %+v", iso.ExecutionLocation)
	}
	if iso.InternalVersion != 3 || iso.OccupancyEpoch != 2 || iso.LastConfirmedAt != "t2" {
		t.Fatalf("diagnostic version fields wrong: %+v", iso)
	}
	if got["stale"].WorkspaceBinding.Status != bindingStale || got["stale"].DriftReasons[0] != "基线已发生变化" {
		t.Fatalf("stale drift reason not mapped: %+v", got["stale"])
	}
}

func TestExecutorChipAndCandidatesComeFromAuthoritativeSelection(t *testing.T) {
	gv := &superbot.GoalView{
		Goal: superbot.Goal{
			State:              superbot.GoalStateActive,
			SelectedAgent:      "codex",
			SelectedModelLabel: "gpt-5.5",
			ExecutorSelection:  &superbot.ExecutorSelection{Agent: "codex", ModelLabel: "gpt-5.5", ConfirmState: "confirmed", NodeID: "node_secret", DriverID: "codex-app-server", SelectionKey: "sel_internal", ReasonCode: "no_available_agent_model"},
			ReasonCode:         "superbot_executor_unavailable",
		},
		StateLabel:  "运行中",
		ReasonLabel: "节点已确认",
	}
	view := buildSuperBotView(gv, nil)
	ex := view.Executor
	if ex == nil || ex.Current == nil || len(ex.Candidates) != 1 {
		t.Fatalf("single executor candidate missing: %+v", ex)
	}
	if ex.Agent != "codex" || ex.Model != "gpt-5.5" || ex.Machine == "" || ex.Status != "已确认" ||
		ex.Reason != "节点已确认" || !ex.CanChange || len(ex.ChangeSteps) == 0 || len(ex.ChangeSteps) > 2 || ex.NextAction == nil {
		t.Fatalf("executor chip projection wrong: %+v", ex)
	}
	if ex.Candidates[0].Agent != ex.Agent || ex.Candidates[0].Model != ex.Model || !ex.Candidates[0].Current {
		t.Fatalf("candidate does not match current chip: %+v", ex.Candidates[0])
	}
	raw, err := json.Marshal(ex)
	if err != nil {
		t.Fatal(err)
	}
	for _, banned := range []string{"node_secret", "sel_internal", "codex-app-server", "no_available_agent_model", "superbot_executor_unavailable"} {
		if bytes.Contains(raw, []byte(banned)) {
			t.Fatalf("executor view leaked %q: %s", banned, raw)
		}
	}
}

func TestReadModelJSONTagsAndCopyAvoidForbiddenVocabulary(t *testing.T) {
	forbidden := []string{"cwd", "worktree", "lease", "protocol", "provider", "api_key", "internal_id", "reason_code", "node_id"}
	for _, typ := range []any{
		WorkbenchView{}, SessionView{}, SessionDetailView{}, WorkspaceBindingView{}, ExecutionLocationView{},
		BotView{}, WorkspaceGroupView{}, ScheduleView{}, RiskActionView{}, SuperBotExecutorView{},
		ExecutorCandidateView{}, WorkbenchViewsResponse{}, WorkbenchCommandRequest{},
	} {
		rt := reflect.TypeOf(typ)
		for i := 0; i < rt.NumField(); i++ {
			tag := strings.ToLower(strings.Split(rt.Field(i).Tag.Get("json"), ",")[0])
			for _, word := range forbidden {
				if strings.Contains(tag, word) {
					t.Errorf("%s.%s json tag contains forbidden %q", rt.Name(), rt.Field(i).Name, word)
				}
			}
		}
	}
	view := WorkbenchView{
		Bots:           BuildBotViews(nil),
		WorkspaceViews: []WorkspaceGroupView{},
		Schedule:       BuildScheduleView(),
		Diagnostics:    Diagnostics{ReasonCode: "workspace_missing", ReasonNote: "执行位置需要重新确认", ProtocolStatus: "连接状态正常"},
	}
	raw, err := json.Marshal(view)
	if err != nil {
		t.Fatal(err)
	}
	for _, word := range []string{"workspace_missing", "worktree", "lease", "protocol", "provider", "api_key", "reason_code", "node_id"} {
		if bytes.Contains(bytes.ToLower(raw), []byte(word)) {
			t.Fatalf("workbench JSON contains forbidden term %q: %s", word, raw)
		}
	}
}

func TestWorkbenchViewsEndpointAndSensitiveCommands(t *testing.T) {
	src := readModelSources()
	src.sessions = []SessionObservation{{
		SessionID: "s1", NodeID: "node_1", Adapter: "codex", ModelLabel: "gpt-5.5", State: "running",
		Capabilities: []string{"session.send_prompt"},
		Binding:      &domain.WorkspaceBinding{Status: domain.WorkspaceBindingBound, Generation: 2, LeaseEpoch: 1},
	}}
	app, srv := testAppWithSources(t, src, &fakeDetail{}, nil)
	defer srv.Close()
	priming, err := http.Get(srv.URL + "/api/workbench")
	if err != nil {
		t.Fatal(err)
	}
	_ = priming.Body.Close()
	res, err := http.Get(srv.URL + "/api/workbench/views")
	if err != nil {
		t.Fatal(err)
	}
	defer res.Body.Close()
	if res.StatusCode != http.StatusOK {
		t.Fatalf("views status=%d", res.StatusCode)
	}
	var views WorkbenchViewsResponse
	if err := json.NewDecoder(res.Body).Decode(&views); err != nil {
		t.Fatal(err)
	}
	if len(views.Bots) != 1 || views.Bots[0].Name != "lemon" || views.Schedule.Available || len(views.Schedule.Items) != 0 {
		t.Fatalf("views response wrong: %+v", views)
	}
	if len(views.RiskActions["s1"]) != 6 {
		t.Fatalf("risk actions missing: %+v", views.RiskActions)
	}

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
	// Missing expected version / occupancy epoch / confirmation token is rejected.
	if code, _ := post(`{"kind":"workspace.verify","session_id":"s1"}`); code != http.StatusBadRequest {
		t.Fatalf("verify without version accepted: %d", code)
	}
	if code, _ := post(`{"kind":"session.rebind_workspace","session_id":"s1","expected_version":2,"rebind_mode":"node_isolated"}`); code != http.StatusBadRequest {
		t.Fatalf("rebind without epoch/token accepted: %d", code)
	}
	if code, out := post(`{"kind":"workspace.verify","session_id":"s1","expected_version":2}`); code != http.StatusAccepted || out["command_id"] == "" {
		t.Fatalf("valid verify rejected: %d %v", code, out)
	}
	if code, _ := post(`{"kind":"session.rebind_workspace","session_id":"s1","expected_version":2,"expected_occupancy_epoch":1,"rebind_mode":"node_isolated","confirm_risk":"confirmed"}`); code != http.StatusAccepted {
		t.Fatalf("valid rebind rejected: %d", code)
	}
	if code, _ := post(`{"kind":"session.fork","session_id":"s1","expected_version":2,"expected_occupancy_epoch":1,"confirm_risk":"confirmed"}`); code != http.StatusAccepted {
		t.Fatalf("valid fork rejected: %d", code)
	}
	if code, _ := post(`{"kind":"session.takeover","session_id":"s1","adapter":"codex","expected_version":2,"expected_occupancy_epoch":1,"confirm_risk":"confirmed"}`); code != http.StatusAccepted {
		t.Fatalf("valid takeover rejected: %d", code)
	}
	if code, _ := post(`{"kind":"executor.replace","session_id":"s1","adapter":"codex","expected_version":2,"expected_occupancy_epoch":1,"confirm_risk":"confirmed"}`); code != http.StatusAccepted {
		t.Fatalf("valid executor.replace rejected: %d", code)
	}
	if code, _ := post(`{"kind":"executor.select","session_id":"s1","adapter":"codex","expected_version":2,"expected_occupancy_epoch":1,"confirm_risk":"confirmed"}`); code != http.StatusAccepted {
		t.Fatalf("valid executor.select rejected: %d", code)
	}
	if code, _ := post(`{"kind":"session.rebind_workspace","session_id":"s1","node_id":"node_1","expected_version":2,"expected_occupancy_epoch":1,"confirm_risk":"confirmed"}`); code != http.StatusBadRequest {
		t.Fatalf("client node id accepted: %d", code)
	}
	_ = app
}

func TestWorkbenchPaginationAndPerformanceStillPass(t *testing.T) {
	src := readModelSources()
	for i := 0; i < 200; i++ {
		src.sessions = append(src.sessions, SessionObservation{
			SessionID: "s" + string(rune('a'+i%26)) + "_" + strings.Repeat("x", 0),
			NodeID:    "node_1", Adapter: "codex", State: "idle",
		})
	}
	// Give every session a unique stable identifier.
	for i := range src.sessions {
		src.sessions[i].SessionID = "sess-" + time.UnixMilli(int64(1700000000000+i)).Format("150405000")
	}
	cache := NewCache(t.TempDir() + "/view.json")
	app := NewApp(NewBuilder(Config{Clock: domain.NewFakeClock(time.UnixMilli(1700000000000)), Sources: src}),
		NewCommandService(domain.RealClock{}, time.Minute, testSigner(t, src), NoCommandSink{}),
		cache, "sp_test", testSigner(t, src), AssetHandler())
	srv := httptest.NewServer(app.Handler())
	defer srv.Close()
	res, err := http.Get(srv.URL + "/api/workbench?limit=50")
	if err != nil {
		t.Fatal(err)
	}
	defer res.Body.Close()
	var first WorkbenchView
	if err := json.NewDecoder(res.Body).Decode(&first); err != nil {
		t.Fatal(err)
	}
	if first.PageLimit != 50 || !first.HasMore || first.NextCursor == "" {
		t.Fatalf("pagination metadata wrong: limit=%d more=%v cursor=%q", first.PageLimit, first.HasMore, first.NextCursor)
	}
	count := 0
	for _, n := range first.Nodes {
		count += len(n.Sessions)
	}
	if count != 50 {
		t.Fatalf("first page sessions=%d want 50", count)
	}
}

func seedBindingSessionRow(t *testing.T, dir, sessionID string, binding domain.WorkspaceBinding, requested, execution domain.WorkspaceRef) {
	t.Helper()
	ctx := context.Background()
	db, err := store.Open(store.Config{Dir: dir, DBName: "node"})
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	if err := store.Migrate(ctx, db, runtime.Migrations()); err != nil {
		t.Fatal(err)
	}
	bindingRaw, err := domain.EncodeWorkspaceBinding(binding)
	if err != nil {
		t.Fatal(err)
	}
	requestedRaw, err := domain.EncodeWorkspaceRef(requested)
	if err != nil {
		t.Fatal(err)
	}
	executionRaw, err := domain.EncodeWorkspaceRef(execution)
	if err != nil {
		t.Fatal(err)
	}
	now := time.UnixMilli(1700000000000).UnixMilli()
	err = db.WithWriteTx(ctx, func(tx *sql.Tx) error {
		_, err := tx.ExecContext(ctx, `INSERT INTO sessions(session_id, adapter, native_session_ref, current_incarnation_id, control_epoch, created_at, updated_at, workspace_binding, workspace_requested_ref, workspace_execution_ref)
			VALUES(?,?,?,?,?,?,?,?,?,?)`, sessionID, "codex", "codex:native", "inc_1", 1, now, now, bindingRaw, requestedRaw, executionRaw)
		return err
	})
	if err != nil {
		t.Fatal(err)
	}
}

func TestBindingSummaryRoundTripDomainProtoDesktop(t *testing.T) {
	ctx := context.Background()
	clock := domain.NewFakeClock(time.UnixMilli(1700000000000).UTC())
	authPub, _, err := domain.GenerateEd25519()
	if err != nil {
		t.Fatal(err)
	}
	dir := t.TempDir()
	digest := strings.Repeat("a", 64)
	staleBinding := domain.WorkspaceBinding{
		BindingID: "wsb_stale", Status: domain.WorkspaceBindingStale, Generation: 5, LeaseEpoch: 3,
		LastConfirmedAt: "2026-12-22T09:14:00Z", DriftReasons: []string{"workspace_missing"},
	}
	requested := domain.WorkspaceRef{
		WorkspaceID: "ws-selected", CwdHandle: digest,
		IsolationPreference: "session", VerifiedAt: "2026-12-22T09:14:00Z",
	}
	staleExecution := domain.WorkspaceRef{
		WorkspaceID: "ws-old", CwdHandle: digest,
		Worktrees: []domain.WorktreeRef{{WorktreeID: "wt_1", RepositoryID: "lemonade/payments", BaseSHA: "abcdef1234567890"}},
	}
	seedBindingSessionRow(t, dir, "s-stale", staleBinding, requested, staleExecution)
	healthyExecution := requested
	seedBindingSessionRow(t, dir, "s-healthy", domain.WorkspaceBinding{
		BindingID: "wsb_healthy", Status: domain.WorkspaceBindingBound, Generation: 3, LeaseEpoch: 2,
		LastConfirmedAt: "2026-12-22T10:02:00Z",
	}, requested, healthyExecution)

	node, err := runtime.Open(ctx, runtime.Config{
		DataDir: dir, NodeID: "node_local", SpaceID: "sp_test",
		AuthorityPublicKey: authPub, Clock: clock,
	})
	if err != nil {
		t.Fatal(err)
	}
	defer node.Close()
	staleSummary := node.WorkspaceBindingSummary("s-stale")
	healthySummary := node.WorkspaceBindingSummary("s-healthy")
	if staleSummary == nil || healthySummary == nil {
		t.Fatal("runtime did not project binding summaries")
	}
	if !staleSummary.WritePaused || staleSummary.Reason != "原因：原执行位置已不可用" ||
		len(staleSummary.DriftReasons) != 1 || staleSummary.DriftReasons[0] != "原执行位置已不可用" {
		t.Fatalf("stale runtime summary wrong: %+v", staleSummary)
	}
	if healthySummary.WritePaused || healthySummary.Reason != "执行时自动隔离到独立位置，属正常行为" {
		t.Fatalf("healthy runtime summary wrong: %+v", healthySummary)
	}
	staleProto := localapi.BindingSummaryToProto(staleSummary)
	healthyProto := localapi.BindingSummaryToProto(healthySummary)
	raw, err := proto.Marshal(staleProto)
	if err != nil {
		t.Fatal(err)
	}
	for _, forbidden := range []string{"workspace_missing", "workspace_base_changed", "node_local", "/Users/", "/tmp/", "cwd"} {
		if bytes.Contains(raw, []byte(forbidden)) {
			t.Fatalf("binding summary proto leaked %q: %q", forbidden, string(raw))
		}
	}
	domainBinding, domainRequested, domainExecution := client.WorkspaceBindingFromProto(staleProto)
	if domainBinding == nil || domainBinding.Status != domain.WorkspaceBindingStale ||
		domainBinding.Generation != 5 || domainBinding.LeaseEpoch != 3 ||
		domainBinding.LastConfirmedAt != "2026-12-22T09:14:00Z" ||
		len(domainBinding.DriftReasons) != 1 || domainBinding.DriftReasons[0] != "workspace_missing" {
		t.Fatalf("proto to domain binding wrong: %+v", domainBinding)
	}
	if domainRequested == nil || domainRequested.WorkspaceID != "ws-selected" ||
		domainExecution == nil || domainExecution.WorkspaceID != "ws-old" ||
		len(domainExecution.Worktrees) != 1 || domainExecution.Worktrees[0].RepositoryID != "lemonade/payments" {
		t.Fatalf("proto to domain refs wrong: %+v %+v", domainRequested, domainExecution)
	}

	observedDigest := strings.Repeat("b", 64)
	observedProto := localapi.BindingSummaryToProto(runtime.ObservedWorkspaceBindingSummary(observedDigest))
	if observedProto.GetStatus() != "" || !observedProto.GetWritePaused() ||
		observedProto.GetExecutionRef().GetCwdHandle() != observedDigest {
		t.Fatalf("observed summary wrong: %+v", observedProto)
	}
	svc := &fakeNodeService{
		managed: []*lemonadev1.SessionView{
			{SessionId: "s-stale", Adapter: "codex", State: "running", Capabilities: []string{"session.send_prompt", "session.takeover"}, BindingSummary: staleProto},
			{SessionId: "s-healthy", Adapter: "codex", State: "running", Capabilities: []string{"session.send_prompt"}, BindingSummary: healthyProto},
		},
		observed: []*lemonadev1.ObservedSessionView{
			{Adapter: "codex", NativeSessionId: "native-obs", CwdHandle: observedDigest, BindingSummary: observedProto},
		},
		snapshot: &lemonadev1.SnapshotView{
			Session: &lemonadev1.SessionView{SessionId: "s-stale", Adapter: "codex", State: "running", BindingSummary: staleProto},
		},
	}
	adapter, _ := newFakeAdapter(t, map[string]*fakeNodeService{"node_1": svc})
	observations, err := adapter.Sessions(ctx, testReadRequest())
	if err != nil {
		t.Fatal(err)
	}
	byID := map[string]SessionObservation{}
	for _, o := range observations {
		byID[o.SessionID] = o
	}
	if byID["s-stale"].Binding == nil || byID["s-stale"].Binding.Status != domain.WorkspaceBindingStale {
		t.Fatalf("stale observation lost binding: %+v", byID["s-stale"])
	}
	if byID["native-obs"].Binding != nil || byID["native-obs"].ExecutionRef == nil ||
		byID["native-obs"].ExecutionRef.CwdHandle != observedDigest {
		t.Fatalf("observed cwd handle not kept as digest: %+v", byID["native-obs"])
	}
	src := readModelSources()
	src.sessions = observations
	builder := NewBuilder(Config{Clock: clock})
	view, err := builder.BuildWorkbench(ctx, testSigner(t, src), "sp_test", nil)
	if err != nil {
		t.Fatal(err)
	}
	sessions := map[string]SessionView{}
	for _, n := range view.Nodes {
		for _, s := range n.Sessions {
			sessions[s.SessionID] = s
		}
	}
	stale := sessions["s-stale"]
	if !stale.WritePaused || stale.WritePausedReason == "" || stale.CanTakeover ||
		stale.WorkspaceBinding.Status != bindingStale || stale.InternalVersion != 5 || stale.OccupancyEpoch != 3 ||
		stale.LastConfirmedAt != "2026-12-22T09:14:00Z" ||
		len(stale.DriftReasons) != 1 || stale.DriftReasons[0] != "原执行位置已不可用" {
		t.Fatalf("stale desktop view wrong: %+v", stale)
	}
	if sessions["s-healthy"].WorkspaceBinding.Status != bindingIsolated || sessions["s-healthy"].WritePaused {
		t.Fatalf("healthy desktop view wrong: %+v", sessions["s-healthy"])
	}
	if !sessions["native-obs"].WritePaused || sessions["native-obs"].Reason != "已有会话只能查看" {
		t.Fatalf("observed desktop view wrong: %+v", sessions["native-obs"])
	}
	groups := map[string]WorkspaceGroupView{}
	for _, g := range view.WorkspaceViews {
		groups[g.Label] = g
	}
	untrusted, ok := groups["位置不可信"]
	if !ok {
		t.Fatalf("untrusted group missing: %+v", view.WorkspaceViews)
	}
	foundStale := false
	for _, s := range untrusted.Sessions {
		if s.SessionID == "s-stale" {
			foundStale = true
		}
	}
	if !foundStale {
		t.Fatalf("stale session missing from untrusted group: %+v", view.WorkspaceViews)
	}
	for _, g := range view.WorkspaceViews {
		if g.Kind != groupKindLocation {
			continue
		}
		for _, s := range g.Sessions {
			if s.SessionID == "s-stale" {
				t.Fatal("stale session attached to a normal execution location group")
			}
		}
	}
	snapshot, err := adapter.Snapshot(ctx, "node_1", testReadRequest(), "s-stale")
	if err != nil {
		t.Fatal(err)
	}
	if !snapshot.Session.WritePaused || snapshot.Session.WritePausedReason == "" ||
		snapshot.Session.CanTakeover || snapshot.Session.WorkspaceBinding.Status != bindingStale ||
		snapshot.Session.InternalVersion != 5 || snapshot.Session.OccupancyEpoch != 3 {
		t.Fatalf("stale snapshot view wrong: %+v", snapshot.Session)
	}
}
