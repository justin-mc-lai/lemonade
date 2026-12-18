package desktop

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/lemonade-app/lemonade/internal/client"
	"github.com/lemonade-app/lemonade/internal/domain"
	"github.com/lemonade-app/lemonade/internal/superbot"
)

type superBotReadCall struct {
	spaceID   string
	kind      string
	targetID  string
	issuedAt  int64
	expiresAt int64
}

type fakeSuperBotControl struct {
	goals    []superbot.GoalView
	listErr  error
	writeErr error
	result   *client.SuperBotResult
	reads    []superBotReadCall
	submits  []client.SuperBotCommandInput
}

func (f *fakeSuperBotControl) ReadSuperBot(_ context.Context, _ *client.Identity, spaceID, kind, targetID string, issuedAt, expiresAt int64) ([]byte, error) {
	f.reads = append(f.reads, superBotReadCall{spaceID: spaceID, kind: kind, targetID: targetID, issuedAt: issuedAt, expiresAt: expiresAt})
	if f.listErr != nil {
		return nil, f.listErr
	}
	switch kind {
	case superbot.ReadKindList:
		return json.Marshal(map[string]any{"goals": f.goals, "dictionary": superbot.Dictionary()})
	case superbot.ReadKindGoal:
		for _, g := range f.goals {
			if g.GoalID == targetID {
				return json.Marshal(g)
			}
		}
		return nil, domain.Err(domain.CodeNotFound)
	default:
		return nil, domain.Err(domain.CodeUnsupportedCapability)
	}
}

func (f *fakeSuperBotControl) SubmitSuperBotCommand(_ context.Context, _ *client.Identity, in client.SuperBotCommandInput) (*client.SuperBotResult, error) {
	if f.writeErr != nil {
		return nil, f.writeErr
	}
	f.submits = append(f.submits, in)
	if f.result != nil {
		return f.result, nil
	}
	return &client.SuperBotResult{GoalID: "goal_secret", State: superbot.GoalStateDrafting}, nil
}

func testSuperBotApp(ctrl SuperBotControl) *App {
	app := NewApp(&Builder{}, nil, nil, "space", nil, http.FileServer(http.Dir("assets")))
	if ctrl != nil {
		app.SetSuperBotControl(ctrl, testIdentityForApp(), "space")
	}
	return app
}

func testSuperBotDraft() *superbot.Draft {
	return &superbot.Draft{
		Title: "实现登录修复",
		StructuredGoal: superbot.StructuredGoal{
			Summary: "修复登录失败", Constraints: []string{"仅使用本地 Agent"}, Deliverables: []string{"修复结果"},
		},
		AcceptanceCriteria: []superbot.AcceptanceCriterion{{Text: "登录成功", VerifiedBy: "test"}},
		Milestones:         []superbot.Milestone{{Text: "修复并验证"}},
		WorkspaceSpec: superbot.WorkspaceSpecDraft{Roots: []superbot.RepoRoot{{
			RepoID: "app", PathPrefix: "src/app", BaseRef: "main", Role: "primary", Purpose: "主应用",
		}}},
		AllowedNodes:   []string{"node_secret"},
		AutonomyLevel:  superbot.AutonomyConfirmExecute,
		StopConditions: []string{"测试失败时停止"},
	}
}

func testSuperBotGoalView(state, reason string, draft *superbot.Draft, clarifications []superbot.Clarification, sessionID string) superbot.GoalView {
	g := superbot.Goal{
		GoalID: "goal_secret", State: state, RawGoal: "修复登录失败",
		Request: superbot.GoalRequest{RawGoal: "修复登录失败", AllowedNodes: []string{"node_secret"}},
		Draft:   draft, DraftDigest: "digest_secret", ReasonCode: reason,
		Clarifications: clarifications,
		SelectedNodeID: "node_secret", TicketID: "tkt_secret", AttemptID: "att_secret", SessionID: sessionID,
		CreatedByDeviceID: "dev_secret", CreatedAt: 1700000000000, UpdatedAt: 1700000001000, Version: 3,
	}
	kind := superbot.ReminderDraftReady
	switch state {
	case superbot.GoalStatePaused:
		kind = superbot.ReminderGoalPaused
	case superbot.GoalStateActive:
		kind = superbot.ReminderSessionStarted
	}
	msgs := []superbot.Message{{
		EventID: "evt_secret", EventType: superbot.EventTypeMessage, GoalID: "goal_secret",
		TicketID: "tkt_secret", Category: superbot.ReminderCategory(kind), ReminderKind: kind,
		Seq: 1, EmissionKey: "draft_ready:1", ObjectKind: "目标", ObjectLabel: "实现登录修复",
		StateHint: "草案已就绪，等待确认", NextAction: "确认草案", ReasonCode: reason,
		EvidenceRef: "evidence_secret", SpaceLabel: "本机空间",
		OccurredAt: 1700000000500, CreatedAt: 1700000000500,
	}}
	return superbot.ViewFor(g, msgs)
}

func doSuperBotRequest(t *testing.T, app *App, method, path, body string) *httptest.ResponseRecorder {
	t.Helper()
	var req *http.Request
	if body == "" {
		req = httptest.NewRequest(method, path, nil)
	} else {
		req = httptest.NewRequest(method, path, strings.NewReader(body))
	}
	rec := httptest.NewRecorder()
	app.Handler().ServeHTTP(rec, req)
	return rec
}

func assertNoSuperBotSecrets(t *testing.T, body string, secrets ...string) {
	t.Helper()
	for _, s := range append([]string{
		"goal_secret", "tkt_secret", "att_secret", "sess_secret", "sess_live_secret", "sess_new_secret",
		"digest_secret", "dev_secret", "node_secret", "evt_secret", "evidence_secret",
	}, secrets...) {
		if strings.Contains(body, s) {
			t.Errorf("response leaked internal value %q", s)
		}
	}
	for _, key := range []string{
		`"goal_id"`, `"ticket_id"`, `"attempt_id"`, `"session_id"`, `"command_id"`, `"draft_digest"`,
		`"node_id"`, `"selected_node_id"`, `"created_by_device_id"`, `"event_id"`, `"emission_key"`,
		`"evidence_ref"`, `"reason_code"`, `"allowed_nodes"`,
	} {
		if strings.Contains(body, key) {
			t.Errorf("response leaked internal field %s", key)
		}
	}
}

func TestSuperBotTwoStepFlowSignedCommandsAndSafeResponses(t *testing.T) {
	ctrl := &fakeSuperBotControl{
		goals:  []superbot.GoalView{testSuperBotGoalView(superbot.GoalStateAwaitingConfirmation, "", testSuperBotDraft(), nil, "")},
		result: &client.SuperBotResult{GoalID: "goal_secret", State: superbot.GoalStateDrafting},
	}
	app := testSuperBotApp(ctrl)
	srv := httptest.NewServer(app.Handler())
	defer srv.Close()

	// Step 1: say the goal in natural language.
	res, err := http.Post(srv.URL+"/api/superbot/goals", "application/json", strings.NewReader(`{"goal":"修复登录失败"}`))
	if err != nil {
		t.Fatal(err)
	}
	body := readBody(t, res)
	if res.StatusCode != http.StatusOK {
		t.Fatalf("submit status=%d body=%s", res.StatusCode, body)
	}
	if !strings.Contains(body, "正在整理目标") || !strings.Contains(body, `"dictionary"`) {
		t.Fatalf("submit response missing drafting state or dictionary: %s", body)
	}
	assertNoSuperBotSecrets(t, body)
	if len(ctrl.submits) != 1 {
		t.Fatalf("submit commands=%d", len(ctrl.submits))
	}
	sub := ctrl.submits[0]
	if sub.Type != superbot.CommandSubmitGoal || sub.SpaceID != "space" ||
		!strings.HasPrefix(sub.CommandID, "cmd_") || sub.ExpiresAt <= sub.IssuedAt || sub.IssuedAt <= 0 {
		t.Fatalf("submit command shape wrong: %+v", sub)
	}
	submitPayload, ok := sub.Payload.(superbot.SubmitPayload)
	if !ok || submitPayload.Request.RawGoal != "修复登录失败" {
		t.Fatalf("submit payload = %#v", sub.Payload)
	}

	// Signed list read shows the draft with shared vocabulary and no internals.
	rec := doSuperBotRequest(t, app, http.MethodGet, "/api/superbot", "")
	if rec.Code != http.StatusOK {
		t.Fatalf("GET superbot status=%d body=%s", rec.Code, rec.Body.String())
	}
	body = rec.Body.String()
	assertNoSuperBotSecrets(t, body)
	for _, want := range []string{
		"等待确认草案", "实现登录修复", "修复登录失败", "登录成功", "修复并验证",
		"测试失败时停止", "src/app", "primary", "草案已就绪", "本机空间",
	} {
		if !strings.Contains(body, want) {
			t.Errorf("safe view missing %q: %s", want, body)
		}
	}
	if len(ctrl.reads) == 0 {
		t.Fatal("no signed read recorded")
	}
	read := ctrl.reads[0]
	if read.kind != superbot.ReadKindList || read.spaceID != "space" || read.targetID != "space" ||
		read.issuedAt <= 0 || read.expiresAt <= read.issuedAt {
		t.Fatalf("signed list read shape wrong: %+v", read)
	}
	var view SuperBotView
	if err := json.Unmarshal([]byte(body), &view); err != nil {
		t.Fatal(err)
	}
	if view.StateLabel != "等待确认草案" || view.StateIcon == "" || view.StateStatus != superbot.StatusPending {
		t.Fatalf("state vocabulary missing: %+v", view)
	}
	if view.ReasonLabel != "" {
		t.Fatalf("reason label must stay empty without a reason code: %+v", view)
	}
	if view.NextAction == nil || view.NextAction.Kind != "confirm_draft" || view.NextAction.Label != "确认草案" {
		t.Fatalf("next action = %+v", view.NextAction)
	}
	if view.Draft == nil || view.Draft.Title != "实现登录修复" || view.Draft.StructuredGoal.Summary != "修复登录失败" ||
		len(view.Draft.AcceptanceCriteria) != 1 || len(view.Draft.Milestones) != 1 ||
		len(view.Draft.WorkspaceSpec.Roots) != 1 || view.Draft.WorkspaceSpec.Roots[0].RepoID != "app" ||
		view.Draft.WorkspaceSpec.Roots[0].PathPrefix != "src/app" ||
		len(view.Draft.WorkspaceRoots) != 1 || len(view.Draft.StopConditions) != 1 {
		t.Fatalf("draft projection wrong: %+v", view.Draft)
	}
	if len(view.Reminders) != 1 || view.Reminders[0].ReminderLabel != "草案已就绪" ||
		view.Reminders[0].Icon == "" || view.Reminders[0].Status != superbot.StatusPending ||
		view.Reminders[0].ObjectLabel != "实现登录修复" || view.Reminders[0].Seq != 1 {
		t.Fatalf("reminders projection wrong: %+v", view.Reminders)
	}
	if view.SpaceLabel != "本机空间" {
		t.Fatalf("space label = %q", view.SpaceLabel)
	}
	if view.Dictionary == nil {
		t.Fatal("dictionary missing from GET /api/superbot")
	}

	// Step 2: confirm the draft using the digest retained server-side.
	ctrl.result = &client.SuperBotResult{
		GoalID: "goal_secret", DraftDigest: "digest_secret", State: superbot.GoalStateStarting,
		TicketID: "tkt_secret", AttemptID: "att_secret",
	}
	rec = doSuperBotRequest(t, app, http.MethodPost, "/api/superbot/goals/confirm", `{}`)
	if rec.Code != http.StatusOK {
		t.Fatalf("confirm status=%d body=%s", rec.Code, rec.Body.String())
	}
	body = rec.Body.String()
	if !strings.Contains(body, "正在启动") {
		t.Fatalf("confirm response missing starting state: %s", body)
	}
	assertNoSuperBotSecrets(t, body)
	if len(ctrl.submits) != 2 {
		t.Fatalf("confirm commands=%d", len(ctrl.submits))
	}
	confirm := ctrl.submits[1]
	if confirm.Type != superbot.CommandConfirmGoal {
		t.Fatalf("confirm type=%s", confirm.Type)
	}
	confirmPayload, ok := confirm.Payload.(superbot.ConfirmPayload)
	if !ok || confirmPayload.GoalID != "goal_secret" || confirmPayload.DraftDigest != "digest_secret" {
		t.Fatalf("confirm payload=%#v", confirm.Payload)
	}

	// Retry with clarification answer.
	ctrl.goals = []superbot.GoalView{testSuperBotGoalView(
		superbot.GoalStatePaused, domain.CodeGoalClarificationRequired, nil,
		[]superbot.Clarification{{Question: "使用哪个仓库？"}}, "",
	)}
	rec = doSuperBotRequest(t, app, http.MethodGet, "/api/superbot", "")
	if rec.Code != http.StatusOK {
		t.Fatalf("GET paused status=%d body=%s", rec.Code, rec.Body.String())
	}
	body = rec.Body.String()
	if !strings.Contains(body, "使用哪个仓库？") || !strings.Contains(body, "需要补充信息") {
		t.Fatalf("clarification view missing: %s", body)
	}
	assertNoSuperBotSecrets(t, body)
	var pausedView SuperBotView
	if err := json.Unmarshal([]byte(body), &pausedView); err != nil {
		t.Fatal(err)
	}
	if pausedView.NextAction == nil || pausedView.NextAction.Kind != "answer_clarification" ||
		len(pausedView.Clarifications) != 1 || pausedView.Clarifications[0].Question != "使用哪个仓库？" {
		t.Fatalf("clarification projection wrong: %+v", pausedView)
	}
	ctrl.result = &client.SuperBotResult{GoalID: "goal_secret", State: superbot.GoalStateDrafting}
	rec = doSuperBotRequest(t, app, http.MethodPost, "/api/superbot/goals/retry", `{"clarification_answer":"使用 app 仓库"}`)
	if rec.Code != http.StatusOK {
		t.Fatalf("retry status=%d body=%s", rec.Code, rec.Body.String())
	}
	if len(ctrl.submits) != 3 {
		t.Fatalf("retry commands=%d", len(ctrl.submits))
	}
	retry := ctrl.submits[2]
	if retry.Type != superbot.CommandRetryGoal {
		t.Fatalf("retry type=%s", retry.Type)
	}
	retryPayload, ok := retry.Payload.(superbot.RetryPayload)
	if !ok || retryPayload.GoalID != "goal_secret" || retryPayload.ClarificationAnswer != "使用 app 仓库" {
		t.Fatalf("retry payload=%#v", retry.Payload)
	}

	// Retry without an answer omits clarification_answer entirely.
	ctrl.result = &client.SuperBotResult{GoalID: "goal_secret", State: superbot.GoalStateDrafting}
	rec = doSuperBotRequest(t, app, http.MethodPost, "/api/superbot/goals/retry", `{}`)
	if rec.Code != http.StatusOK {
		t.Fatalf("retry without answer status=%d body=%s", rec.Code, rec.Body.String())
	}
	if len(ctrl.submits) != 4 {
		t.Fatalf("retry commands=%d", len(ctrl.submits))
	}
	rawPayload, _ := json.Marshal(ctrl.submits[3].Payload)
	if strings.Contains(string(rawPayload), "clarification_answer") {
		t.Fatalf("empty answer must be omitted: %s", rawPayload)
	}
	if p, ok := ctrl.submits[3].Payload.(superbot.RetryPayload); !ok || p.ClarificationAnswer != "" {
		t.Fatalf("retry payload=%#v", ctrl.submits[3].Payload)
	}
	// A whitespace-only answer is treated as not supplied too.
	rec = doSuperBotRequest(t, app, http.MethodPost, "/api/superbot/goals/retry", `{"clarification_answer":"   "}`)
	if rec.Code != http.StatusOK {
		t.Fatalf("retry blank answer status=%d body=%s", rec.Code, rec.Body.String())
	}
	rawPayload, _ = json.Marshal(ctrl.submits[4].Payload)
	if strings.Contains(string(rawPayload), "clarification_answer") {
		t.Fatalf("blank answer must be omitted: %s", rawPayload)
	}

	// Replace uses the session ID from the last verbose signed read.
	ctrl.goals = []superbot.GoalView{testSuperBotGoalView(superbot.GoalStateActive, "", nil, nil, "sess_live_secret")}
	rec = doSuperBotRequest(t, app, http.MethodGet, "/api/superbot", "")
	if rec.Code != http.StatusOK {
		t.Fatalf("GET active status=%d body=%s", rec.Code, rec.Body.String())
	}
	assertNoSuperBotSecrets(t, rec.Body.String())
	ctrl.result = &client.SuperBotResult{GoalID: "goal_secret", State: superbot.GoalStateActive, SessionID: "sess_new_secret"}
	rec = doSuperBotRequest(t, app, http.MethodPost, "/api/superbot/goals/replace", `{}`)
	if rec.Code != http.StatusOK {
		t.Fatalf("replace status=%d body=%s", rec.Code, rec.Body.String())
	}
	assertNoSuperBotSecrets(t, rec.Body.String())
	if len(ctrl.submits) != 6 {
		t.Fatalf("replace commands=%d", len(ctrl.submits))
	}
	replace := ctrl.submits[5]
	if replace.Type != superbot.CommandReplace {
		t.Fatalf("replace type=%s", replace.Type)
	}
	replacePayload, ok := replace.Payload.(superbot.ReplacePayload)
	if !ok || replacePayload.GoalID != "goal_secret" || replacePayload.FromSessionID != "sess_live_secret" {
		t.Fatalf("replace payload=%#v", replace.Payload)
	}
}

func TestSuperBotConfirmValidatesAwaitingStateAndUsesRecentDigest(t *testing.T) {
	ctrl := &fakeSuperBotControl{goals: []superbot.GoalView{
		testSuperBotGoalView(superbot.GoalStateDrafting, "", nil, nil, ""),
	}}
	app := testSuperBotApp(ctrl)
	rec := doSuperBotRequest(t, app, http.MethodGet, "/api/superbot", "")
	if rec.Code != http.StatusOK {
		t.Fatalf("GET status=%d", rec.Code)
	}
	rec = doSuperBotRequest(t, app, http.MethodPost, "/api/superbot/goals/confirm", `{}`)
	if rec.Code != http.StatusBadRequest {
		t.Fatalf("confirm drafting status=%d", rec.Code)
	}
	var errView SuperBotErrorView
	if err := json.Unmarshal(rec.Body.Bytes(), &errView); err != nil {
		t.Fatal(err)
	}
	if errView.Error != domain.CodeInvalidState || errView.Label != "当前状态不允许此操作" || errView.NextAction == nil {
		t.Fatalf("confirm drafting error view=%+v", errView)
	}
	if len(ctrl.submits) != 0 {
		t.Fatalf("confirm submitted while drafting: %d", len(ctrl.submits))
	}

	// Direct confirm without a prior GET refreshes through a signed list read
	// and binds the digest from that recent goal view.
	ctrl.goals = []superbot.GoalView{testSuperBotGoalView(superbot.GoalStateAwaitingConfirmation, "", testSuperBotDraft(), nil, "")}
	ctrl.result = &client.SuperBotResult{GoalID: "goal_secret", State: superbot.GoalStateStarting}
	rec = doSuperBotRequest(t, app, http.MethodPost, "/api/superbot/goals/confirm", "")
	if rec.Code != http.StatusOK {
		t.Fatalf("direct confirm status=%d body=%s", rec.Code, rec.Body.String())
	}
	if len(ctrl.submits) != 1 {
		t.Fatalf("direct confirm submits=%d", len(ctrl.submits))
	}
	p, _ := ctrl.submits[0].Payload.(superbot.ConfirmPayload)
	if p.DraftDigest != "digest_secret" {
		t.Fatalf("digest=%q", p.DraftDigest)
	}
}

func TestSuperBotReplaceRequiresCurrentSession(t *testing.T) {
	ctrl := &fakeSuperBotControl{goals: []superbot.GoalView{
		testSuperBotGoalView(superbot.GoalStateAwaitingConfirmation, "", testSuperBotDraft(), nil, ""),
	}}
	app := testSuperBotApp(ctrl)
	rec := doSuperBotRequest(t, app, http.MethodPost, "/api/superbot/goals/replace", `{}`)
	if rec.Code != http.StatusBadRequest {
		t.Fatalf("replace without session status=%d body=%s", rec.Code, rec.Body.String())
	}
	var errView SuperBotErrorView
	_ = json.Unmarshal(rec.Body.Bytes(), &errView)
	if errView.Error != domain.CodeInvalidState {
		t.Fatalf("replace error=%+v", errView)
	}
	if len(ctrl.submits) != 0 {
		t.Fatalf("replace submitted without session")
	}
}

func TestSuperBotDictionaryAndUnwiredEmptyState(t *testing.T) {
	app := testSuperBotApp(nil)

	rec := doSuperBotRequest(t, app, http.MethodGet, "/api/superbot", "")
	if rec.Code != http.StatusOK {
		t.Fatalf("unwired GET status=%d", rec.Code)
	}
	body := rec.Body.String()
	var view SuperBotView
	if err := json.Unmarshal([]byte(body), &view); err != nil {
		t.Fatal(err)
	}
	if !view.Empty || len(view.Reminders) != 0 || view.Dictionary == nil {
		t.Fatalf("unwired view=%+v", view)
	}
	for _, forbidden := range []string{`"goal_id"`, `"ticket_id"`, `"attempt_id"`, `"session_id"`, "Provider", "API Key", "密钥"} {
		if strings.Contains(body, forbidden) {
			t.Errorf("unwired view leaked %q", forbidden)
		}
	}

	for _, tc := range []struct{ path, body string }{
		{"/api/superbot/goals", `{"goal":"修复登录"}`},
		{"/api/superbot/goals/confirm", `{}`},
		{"/api/superbot/goals/retry", `{}`},
		{"/api/superbot/goals/replace", `{}`},
	} {
		rec := doSuperBotRequest(t, app, http.MethodPost, tc.path, tc.body)
		if rec.Code != http.StatusBadRequest {
			t.Fatalf("unwired POST %s status=%d", tc.path, rec.Code)
		}
		var errView SuperBotErrorView
		if err := json.Unmarshal(rec.Body.Bytes(), &errView); err != nil {
			t.Fatal(err)
		}
		if errView.Error != domain.CodeOfflineWritePaused || errView.Label != "控制面离线，写入已暂停" ||
			errView.NextAction == nil || errView.NextAction.Kind != "retry" {
			t.Fatalf("unwired POST %s error=%+v", tc.path, errView)
		}
	}

	rec = doSuperBotRequest(t, app, http.MethodGet, "/api/dictionary", "")
	if rec.Code != http.StatusOK {
		t.Fatalf("dictionary status=%d", rec.Code)
	}
	var dict map[string]json.RawMessage
	if err := json.Unmarshal(rec.Body.Bytes(), &dict); err != nil {
		t.Fatal(err)
	}
	if _, ok := dict["statuses"]; !ok {
		t.Fatal("existing statuses dictionary missing")
	}
	rawSuper, ok := dict["superbot"]
	if !ok {
		t.Fatal("dictionary missing superbot key")
	}
	var sb struct {
		States    map[string]superbot.StateText    `json:"states"`
		Reasons   map[string]superbot.ReasonText   `json:"reasons"`
		Reminders map[string]superbot.ReminderText `json:"reminders"`
	}
	if err := json.Unmarshal(rawSuper, &sb); err != nil {
		t.Fatal(err)
	}
	if sb.States[superbot.GoalStatePaused].Label != "已暂停" ||
		sb.States[superbot.GoalStateDrafting].Label != "正在整理目标" ||
		sb.Reasons[domain.CodeGoalDraftChanged].Label != "草案已更新" ||
		sb.Reasons[domain.CodeGoalClarificationRequired].Label != "需要补充信息" ||
		sb.Reminders[superbot.ReminderSessionStarted].Label != "会话已启动" {
		t.Fatalf("superbot dictionary contents wrong: %+v", sb)
	}
}

func TestSuperBotErrorMappingAndValidation(t *testing.T) {
	t.Run("read error maps to vocabulary", func(t *testing.T) {
		ctrl := &fakeSuperBotControl{listErr: domain.Err(domain.CodePathUnavailable)}
		app := testSuperBotApp(ctrl)
		rec := doSuperBotRequest(t, app, http.MethodGet, "/api/superbot", "")
		if rec.Code != http.StatusBadRequest {
			t.Fatalf("read error status=%d", rec.Code)
		}
		var view SuperBotErrorView
		_ = json.Unmarshal(rec.Body.Bytes(), &view)
		if view.Error != domain.CodePathUnavailable || view.Label != "连接路径不可用" ||
			view.Meaning == "" || view.NextAction == nil || view.NextAction.Label == "" {
			t.Fatalf("read error view=%+v", view)
		}
	})
	t.Run("write error maps to vocabulary", func(t *testing.T) {
		ctrl := &fakeSuperBotControl{writeErr: domain.Err(domain.CodeSuperBotExecutorUnavail)}
		app := testSuperBotApp(ctrl)
		rec := doSuperBotRequest(t, app, http.MethodPost, "/api/superbot/goals", `{"goal":"修复登录"}`)
		if rec.Code != http.StatusBadRequest {
			t.Fatalf("write error status=%d", rec.Code)
		}
		var view SuperBotErrorView
		_ = json.Unmarshal(rec.Body.Bytes(), &view)
		if view.Error != domain.CodeSuperBotExecutorUnavail || view.Label != "自动执行不可用" || view.NextAction == nil {
			t.Fatalf("write error view=%+v", view)
		}
	})
	t.Run("unknown code falls back to unknown status", func(t *testing.T) {
		ctrl := &fakeSuperBotControl{writeErr: domain.Err("something_unmapped")}
		app := testSuperBotApp(ctrl)
		rec := doSuperBotRequest(t, app, http.MethodPost, "/api/superbot/goals", `{"goal":"修复登录"}`)
		var view SuperBotErrorView
		_ = json.Unmarshal(rec.Body.Bytes(), &view)
		if view.Error != "something_unmapped" || view.Label != superbot.UnknownStatus {
			t.Fatalf("unknown error view=%+v", view)
		}
	})
	t.Run("invalid and unknown request fields rejected without submit", func(t *testing.T) {
		ctrl := &fakeSuperBotControl{}
		app := testSuperBotApp(ctrl)
		for _, tc := range []struct{ path, body string }{
			{"/api/superbot/goals", `{}`},
			{"/api/superbot/goals", `{"goal":"   "}`},
			{"/api/superbot/goals", `{"goal":"x","goal_id":"g"}`},
			{"/api/superbot/goals", `{"goal":"x","repo_roots":null}`},
			{"/api/superbot/goals", `{"goal":"x","repo_roots":{}}`},
			{"/api/superbot/goals", `{"goal":"x","repo_roots":[{"repo_id":"repo1","extra":1}]}`},
			{"/api/superbot/goals", `{"goal":"x","goal":"y"}`},
			{"/api/superbot/goals", `{"goal":"x"} garbage`},
			{"/api/superbot/goals", `{"goal":"x","repo_roots":[{"repo_id":"repo1","repo_id":"repo2"}]}`},
			{"/api/superbot/goals/confirm", `{"goal_id":"g"}`},
			{"/api/superbot/goals/confirm", `{"goal_id":"g","goal_id":"h"}`},
			{"/api/superbot/goals/retry", `{"answer":"x"}`},
			{"/api/superbot/goals/retry", `{"answer":"x"} trailing`},
			{"/api/superbot/goals/replace", `{"session_id":"s"}`},
			{"/api/superbot/goals/replace", `{"session_id":"s"} garbage`},
		} {
			rec := doSuperBotRequest(t, app, http.MethodPost, tc.path, tc.body)
			if rec.Code != http.StatusBadRequest {
				t.Errorf("POST %s body=%s status=%d", tc.path, tc.body, rec.Code)
				continue
			}
			var view SuperBotErrorView
			_ = json.Unmarshal(rec.Body.Bytes(), &view)
			if view.Error != domain.CodeInvalidPayload {
				t.Errorf("POST %s error=%q", tc.path, view.Error)
			}
		}
		if len(ctrl.submits) != 0 {
			t.Fatalf("invalid requests submitted %d commands", len(ctrl.submits))
		}
	})
	t.Run("method not allowed", func(t *testing.T) {
		app := testSuperBotApp(nil)
		for _, tc := range []struct{ method, path string }{
			{http.MethodPut, "/api/superbot"},
			{http.MethodGet, "/api/superbot/goals"},
			{http.MethodGet, "/api/superbot/goals/confirm"},
			{http.MethodDelete, "/api/superbot/goals/retry"},
		} {
			rec := doSuperBotRequest(t, app, tc.method, tc.path, "")
			if rec.Code != http.StatusMethodNotAllowed {
				t.Errorf("%s %s status=%d, want 405", tc.method, tc.path, rec.Code)
			}
		}
	})
}

func TestSuperBotEmptyWiredListAndPathPrefixSafety(t *testing.T) {
	ctrl := &fakeSuperBotControl{}
	app := testSuperBotApp(ctrl)
	rec := doSuperBotRequest(t, app, http.MethodGet, "/api/superbot", "")
	if rec.Code != http.StatusOK {
		t.Fatalf("empty wired status=%d", rec.Code)
	}
	var view SuperBotView
	_ = json.Unmarshal(rec.Body.Bytes(), &view)
	if !view.Empty || view.Goal != nil || len(view.Reminders) != 0 || view.Dictionary == nil {
		t.Fatalf("empty wired view=%+v", view)
	}
	if safePathPrefix("src/app") != "src/app" {
		t.Fatal("relative path prefix must be preserved")
	}
	for _, bad := range []string{"/Users/secret", "~/secret", `C:\secret`, "../secret", "src/../../secret"} {
		if safePathPrefix(bad) != "" {
			t.Errorf("unsafe prefix %q was not stripped", bad)
		}
	}
}

func readBody(t *testing.T, res *http.Response) string {
	t.Helper()
	defer res.Body.Close()
	b, err := io.ReadAll(res.Body)
	if err != nil {
		t.Fatal(err)
	}
	return string(b)
}
