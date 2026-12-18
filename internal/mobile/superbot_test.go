package mobile

import (
	"context"
	"crypto/ed25519"
	"encoding/json"
	"errors"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"sync"
	"testing"
	"time"

	"connectrpc.com/connect"

	"github.com/lemonade-app/lemonade/internal/client"
	"github.com/lemonade-app/lemonade/internal/domain"
	"github.com/lemonade-app/lemonade/internal/keystore"
	"github.com/lemonade-app/lemonade/internal/localapi"
	"github.com/lemonade-app/lemonade/internal/localspace"
	lemonadev1 "github.com/lemonade-app/lemonade/internal/protocol/gen/lemonade/v1"
	"github.com/lemonade-app/lemonade/internal/protocol/gen/lemonade/v1/lemonadev1connect"
	"github.com/lemonade-app/lemonade/internal/superbot"
)

type fakeSuperBotControl struct {
	lemonadev1connect.UnimplementedControlServiceHandler
	mu          sync.Mutex
	pub         ed25519.PublicKey
	payload     []byte
	offline     bool
	reads       []domain.ReadRequest
	submitCalls int
}

func (f *fakeSuperBotControl) ReadSuperBot(ctx context.Context, req *connect.Request[lemonadev1.ReadSuperBotRequest]) (*connect.Response[lemonadev1.ReadSuperBotResponse], error) {
	m := req.Msg.GetReadRequest()
	if m == nil {
		return nil, connect.NewError(connect.CodeInvalidArgument, errors.New("missing read request"))
	}
	rr := domain.ReadRequest{
		SchemaVersion: m.GetSchemaVersion(), SpaceID: m.GetSpaceId(), RequestID: m.GetRequestId(),
		SignerKind: m.GetSignerKind(), SignerID: m.GetSignerId(), TargetService: m.GetTargetService(),
		RequestKind: m.GetRequestKind(), TargetID: m.GetTargetId(), Query: m.GetQuery(),
		IssuedAt: m.GetIssuedAt(), ExpiresAt: m.GetExpiresAt(), Signature: m.GetSignature(),
	}
	f.mu.Lock()
	defer f.mu.Unlock()
	f.reads = append(f.reads, rr)
	if err := domain.VerifyReadRequest(f.pub, rr); err != nil {
		return nil, connect.NewError(connect.CodeUnauthenticated, err)
	}
	if f.offline {
		return nil, connect.NewError(connect.CodeUnavailable, errors.New("control offline"))
	}
	return connect.NewResponse(&lemonadev1.ReadSuperBotResponse{PayloadJson: string(f.payload)}), nil
}

func (f *fakeSuperBotControl) SubmitSuperBotCommand(ctx context.Context, req *connect.Request[lemonadev1.SubmitSuperBotCommandRequest]) (*connect.Response[lemonadev1.SubmitSuperBotCommandResponse], error) {
	f.mu.Lock()
	f.submitCalls++
	f.mu.Unlock()
	return nil, connect.NewError(connect.CodeUnimplemented, errors.New("not available"))
}

func (f *fakeSuperBotControl) setOffline(offline bool) {
	f.mu.Lock()
	f.offline = offline
	f.mu.Unlock()
}

func (f *fakeSuperBotControl) readRequests() []domain.ReadRequest {
	f.mu.Lock()
	defer f.mu.Unlock()
	return append([]domain.ReadRequest(nil), f.reads...)
}

func (f *fakeSuperBotControl) submits() int {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.submitCalls
}

func startFakeSuperBotControl(t *testing.T, h *fakeSuperBotControl) string {
	t.Helper()
	// Unix socket paths are limited on macOS, so keep the temp dir short.
	dir, err := os.MkdirTemp("/tmp", "lmm")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.RemoveAll(dir) })
	sock := filepath.Join(dir, "c.sock")
	mux := http.NewServeMux()
	path, handler := lemonadev1connect.NewControlServiceHandler(h)
	mux.Handle(path, handler)
	ctx, cancel := context.WithCancel(context.Background())
	errCh := make(chan error, 1)
	go func() { errCh <- localapi.ServeUnix(ctx, sock, mux) }()
	t.Cleanup(func() { cancel(); _ = os.Remove(sock) })
	deadline := time.Now().Add(5 * time.Second)
	for time.Now().Before(deadline) {
		if conn, err := net.DialTimeout("unix", sock, 100*time.Millisecond); err == nil {
			_ = conn.Close()
			return sock
		}
		select {
		case err := <-errCh:
			t.Fatalf("fake control ServeUnix: %v", err)
		default:
		}
		time.Sleep(10 * time.Millisecond)
	}
	t.Fatal("fake control socket not ready")
	return ""
}

func newSuperBotTestService(t *testing.T, payload []byte) (*Service, *fakeSuperBotControl) {
	t.Helper()
	ctx := context.Background()
	dir := t.TempDir()
	ks, err := keystore.NewFileKeyStore(filepath.Join(dir, "keys"))
	if err != nil {
		t.Fatal(err)
	}
	identity, err := client.LoadOrCreateIdentity(ctx, ks, "dev_mobile")
	if err != nil {
		t.Fatal(err)
	}
	fc := &fakeSuperBotControl{pub: ed25519.PublicKey(identity.EdPub), payload: payload}
	sock := startFakeSuperBotControl(t, fc)
	db, err := openMobileDB(ctx, filepath.Join(dir, "data"))
	if err != nil {
		t.Fatal(err)
	}
	s := &Service{
		cfg:   Config{DataDir: filepath.Join(dir, "data"), ReadTTL: 5 * time.Minute},
		clock: domain.NewFakeClock(time.UnixMilli(1_700_000_000_000)),
		db:    db, identity: identity, control: client.DialControl(sock),
		meta:    PairingMeta{DeviceID: "dev_mobile", SpaceID: "space_mobile", SpaceLabel: "演示空间"},
		pending: map[string]pendingClaim{},
	}
	t.Cleanup(func() { _ = s.Close() })
	return s, fc
}

func attachTestGate(t *testing.T, s *Service, offline bool) {
	t.Helper()
	gate, err := client.NewControlGate(s.control, s.identity, s.meta.SpaceID, make([]byte, 32), time.Hour, localspace.VersionState{})
	if err != nil {
		t.Fatal(err)
	}
	s.gate = gate
	s.control.SetGate(gate)
	if offline {
		if err := gate.Offline(); err != nil {
			t.Fatal(err)
		}
	}
}

func testSuperBotPayload(t *testing.T) []byte {
	t.Helper()
	goal := superbot.Goal{
		GoalID:  "goal_secret_123",
		State:   superbot.GoalStateAwaitingConfirmation,
		RawGoal: "修复登录失败",
		Request: superbot.GoalRequest{
			RawGoal: "修复登录失败", Title: "修复登录失败",
			RepoRoots: []superbot.RepoRoot{{RepoID: "repo-main", PathPrefix: "apps/web", BaseRef: "main", Role: "primary", Purpose: "修复登录"}},
		},
		ResolvedAllowedNodes: []string{"node_secret_999"},
		Draft: &superbot.Draft{
			Title: "修复登录失败",
			StructuredGoal: superbot.StructuredGoal{
				Summary: "修复登录失败并补充测试", Constraints: []string{"保持现有接口"}, Deliverables: []string{"修复补丁"},
			},
			AcceptanceCriteria: []superbot.AcceptanceCriterion{{Text: "登录成功", VerifiedBy: "自动化测试"}},
			Milestones:         []superbot.Milestone{{Text: "定位问题"}, {Text: "提交修复"}},
			WorkspaceSpec: superbot.WorkspaceSpecDraft{Roots: []superbot.RepoRoot{
				{RepoID: "repo-main", PathPrefix: "apps/web", BaseRef: "main", Role: "primary", Purpose: "修复登录"},
			}},
			AllowedNodes:   []string{"node_secret_999"},
			AutonomyLevel:  superbot.AutonomyConfirmExecute,
			StopConditions: []string{"测试失败"},
		},
		ReasonCode:        domain.CodeGoalDraftChanged,
		Clarifications:    []superbot.Clarification{{Question: "需要哪个仓库？", Answer: "repo-main"}},
		TicketID:          "ticket_secret_123",
		AttemptID:         "attempt_secret_123",
		SessionID:         "session_secret_123",
		CreatedByDeviceID: "device_secret_123",
		CreatedAt:         1766000000000,
		UpdatedAt:         1766000001000,
		Version:           3,
	}
	msgs := []superbot.Message{{
		EventID: "evt_secret_123", EventType: superbot.EventTypeMessage, GoalID: goal.GoalID,
		TicketID: goal.TicketID, Category: "progress", ReminderKind: superbot.ReminderDraftReady,
		Seq: 1, EmissionKey: "emission_secret_123", ObjectKind: "目标", ObjectLabel: "修复登录失败",
		StateHint: "草案已就绪，等待确认", NextAction: "确认草案", ReasonCode: domain.CodeGoalDraftChanged,
		EvidenceRef: "evidence_secret_123", SpaceLabel: "演示空间", OccurredAt: 1766000000500, CreatedAt: 1766000000500,
	}}
	unknown := superbot.Goal{
		GoalID: "goal_unknown_456", State: "future_state", RawGoal: "未知目标",
		ReasonCode: "future_reason", Clarifications: []superbot.Clarification{},
	}
	views := []superbot.GoalView{superbot.ViewFor(goal, msgs), superbot.ViewFor(unknown, nil)}
	body, err := json.Marshal(map[string]any{"goals": views, "dictionary": superbot.Dictionary()})
	if err != nil {
		t.Fatal(err)
	}
	return body
}

func TestReadSuperBotProjectionSignedReadFiltersAndUsesSharedVocabulary(t *testing.T) {
	payload := testSuperBotPayload(t)
	s, fc := newSuperBotTestService(t, payload)
	attachTestGate(t, s, false)
	rec := httptest.NewRecorder()
	s.Handler().ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/api/superbot/goals", nil))
	if rec.Code != http.StatusOK {
		t.Fatalf("GET /api/superbot/goals status=%d body=%s", rec.Code, rec.Body.String())
	}
	body := rec.Body.String()
	var proj MobileSuperBotProjection
	if err := json.Unmarshal(rec.Body.Bytes(), &proj); err != nil {
		t.Fatal(err)
	}
	reads := fc.readRequests()
	if len(reads) != 1 {
		t.Fatalf("signed reads=%d want 1", len(reads))
	}
	rr := reads[0]
	if rr.RequestKind != superbot.ReadKindList || rr.TargetID != "space_mobile" || rr.SpaceID != "space_mobile" ||
		rr.TargetService != domain.TargetServiceControl || rr.SignerKind != domain.SignerKindDevice || rr.SignerID != "dev_mobile" {
		t.Fatalf("unexpected read request: %+v", rr)
	}
	if rr.ExpiresAt-rr.IssuedAt != int64(5*time.Minute/time.Millisecond) {
		t.Fatalf("read window=%d", rr.ExpiresAt-rr.IssuedAt)
	}
	if fc.submits() != 0 {
		t.Fatal("GET /api/superbot/goals submitted a command")
	}
	if proj.Freshness != string(localspace.Fresh) || len(proj.Goals) != 2 {
		t.Fatalf("projection freshness=%q goals=%d", proj.Freshness, len(proj.Goals))
	}
	g := proj.Goals[0]
	if g.Title != "修复登录失败" || g.StateLabel != "等待确认草案" || g.StateIcon != "check-circle" || g.StateStatus != superbot.StatusPending {
		t.Fatalf("goal state projection=%+v", g)
	}
	if g.ReasonLabel != "草案已更新" || g.ReasonMeaning == "" || g.ReasonIcon != "refresh-cw" || g.ReasonStatus != superbot.StatusPaused {
		t.Fatalf("goal reason projection=%+v", g)
	}
	if g.NextAction == nil || g.NextAction.Label != "确认最新草案" {
		t.Fatalf("goal next action=%+v", g.NextAction)
	}
	if g.Draft == nil || g.Draft.Title != "修复登录失败" || g.Draft.StructuredGoal.Summary != "修复登录失败并补充测试" ||
		len(g.Draft.StructuredGoal.Constraints) != 1 || len(g.Draft.StructuredGoal.Deliverables) != 1 ||
		len(g.Draft.AcceptanceCriteria) != 1 || g.Draft.AcceptanceCriteria[0].Text != "登录成功" ||
		g.Draft.AcceptanceCriteria[0].VerifiedBy != "自动化测试" || len(g.Draft.Milestones) != 2 ||
		g.Draft.Milestones[0].Text != "定位问题" || len(g.Draft.WorkspaceRoots) != 1 ||
		g.Draft.WorkspaceRoots[0].RepoID != "repo-main" || g.Draft.WorkspaceRoots[0].PathPrefix != "apps/web" ||
		g.Draft.WorkspaceRoots[0].BaseRef != "main" || g.Draft.WorkspaceRoots[0].Role != "primary" ||
		g.Draft.WorkspaceRoots[0].Purpose != "修复登录" {
		t.Fatalf("draft projection=%+v", g.Draft)
	}
	if len(g.Clarifications) != 1 || g.Clarifications[0].Question != "需要哪个仓库？" || g.Clarifications[0].Answer != "repo-main" {
		t.Fatalf("clarifications=%+v", g.Clarifications)
	}
	if len(g.Reminders) != 1 {
		t.Fatalf("reminders=%+v", g.Reminders)
	}
	r := g.Reminders[0]
	if r.ReminderKind != superbot.ReminderDraftReady || r.ReminderLabel != "草案已就绪" || r.Icon != "file-check" ||
		r.Status != superbot.StatusPending || r.ObjectKind != "目标" || r.ObjectLabel != "修复登录失败" ||
		r.StateHint != "草案已就绪，等待确认" || r.NextAction != "确认草案" || r.SpaceLabel != "演示空间" ||
		r.OccurredAt != 1766000000500 || r.Seq != 1 {
		t.Fatalf("reminder projection=%+v", r)
	}
	u := proj.Goals[1]
	if u.StateLabel != superbot.UnknownStatus || u.StateIcon == "" || u.StateStatus == "" ||
		u.ReasonLabel != superbot.UnknownStatus || u.ReasonMeaning == "" || u.ReasonIcon == "" || u.ReasonStatus == "" ||
		u.NextAction == nil || u.NextAction.Label != superbotUnknownNextAction {
		t.Fatalf("unknown fallback=%+v", u)
	}
	for _, secret := range []string{
		"goal_secret_123", "goal_id", "ticket_secret_123", "ticket_id",
		"attempt_secret_123", "attempt_id", "session_secret_123", "session_id",
		"evt_secret_123", "event_id", "emission_secret_123", "emission_key",
		"evidence_secret_123", "evidence_ref", "node_secret_999", "device_secret_123",
		"allowed_nodes", "goal_draft_changed", "reason_code", "awaiting_confirmation",
		"future_state", "future_reason",
	} {
		if strings.Contains(body, secret) {
			t.Fatalf("projection leaked %q: %s", secret, body)
		}
	}
}

func TestSuperBotProjectionOfflineCacheAndWriteBoundary(t *testing.T) {
	payload := testSuperBotPayload(t)
	s, fc := newSuperBotTestService(t, payload)
	attachTestGate(t, s, false)
	h := s.Handler()

	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/api/superbot/goals", nil))
	if rec.Code != http.StatusOK {
		t.Fatalf("online GET status=%d body=%s", rec.Code, rec.Body.String())
	}
	var online MobileSuperBotProjection
	if err := json.Unmarshal(rec.Body.Bytes(), &online); err != nil {
		t.Fatal(err)
	}
	if online.Freshness != string(localspace.Fresh) {
		t.Fatalf("online freshness=%q", online.Freshness)
	}

	auditBefore := len(s.Audit(200))
	rec = httptest.NewRecorder()
	h.ServeHTTP(rec, httptest.NewRequest(http.MethodPost, "/api/superbot/goals", strings.NewReader(`{"raw_goal":"新目标"}`)))
	if rec.Code != http.StatusForbidden {
		t.Fatalf("online POST status=%d body=%s", rec.Code, rec.Body.String())
	}
	var resp map[string]any
	if err := json.Unmarshal(rec.Body.Bytes(), &resp); err != nil {
		t.Fatal(err)
	}
	if resp["code"] != domain.CodeUnsupportedCapability || resp["created"] != false {
		t.Fatalf("online POST body=%s", rec.Body.String())
	}
	auditAfter := s.Audit(200)
	if len(auditAfter) != auditBefore+1 {
		t.Fatalf("online POST audit count=%d want %d", len(auditAfter), auditBefore+1)
	}
	entry := auditAfter[0]
	if entry.Action != "out_of_scope_write" || entry.TargetID != "superbot/goals" || entry.Result != "denied" || entry.ReasonCode != domain.CodeUnsupportedCapability {
		t.Fatalf("online POST audit entry=%+v", entry)
	}
	if fc.submits() != 0 {
		t.Fatal("online POST invoked a SuperBot command")
	}
	rec = httptest.NewRecorder()
	h.ServeHTTP(rec, httptest.NewRequest(http.MethodPost, "/api/superbot/goals/confirm", strings.NewReader(`{}`)))
	if rec.Code != http.StatusForbidden || !strings.Contains(rec.Body.String(), domain.CodeUnsupportedCapability) {
		t.Fatalf("nested POST status=%d body=%s", rec.Code, rec.Body.String())
	}

	// Simulate control outage: the signed read fails and the cached projection
	// is returned marked offline without an error.
	fc.setOffline(true)
	if err := s.gate.Offline(); err != nil {
		t.Fatal(err)
	}
	rec = httptest.NewRecorder()
	h.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/api/superbot/goals", nil))
	if rec.Code != http.StatusOK {
		t.Fatalf("offline cached GET status=%d body=%s", rec.Code, rec.Body.String())
	}
	var cached MobileSuperBotProjection
	if err := json.Unmarshal(rec.Body.Bytes(), &cached); err != nil {
		t.Fatal(err)
	}
	if cached.Freshness != string(localspace.Offline) || cached.Freshness == string(localspace.Fresh) {
		t.Fatalf("offline freshness=%q", cached.Freshness)
	}
	if cached.ControlPlaneStatus != string(localspace.ControlDegradedOffline) {
		t.Fatalf("offline control plane=%q", cached.ControlPlaneStatus)
	}
	if len(cached.Goals) != len(online.Goals) || cached.Goals[0].StateLabel != online.Goals[0].StateLabel ||
		len(cached.Goals[0].Reminders) != len(online.Goals[0].Reminders) {
		t.Fatalf("offline cache changed content: %+v vs %+v", cached, online)
	}

	auditBefore = len(s.Audit(200))
	rec = httptest.NewRecorder()
	h.ServeHTTP(rec, httptest.NewRequest(http.MethodPost, "/api/superbot/goals", strings.NewReader(`{"raw_goal":"离线目标"}`)))
	if rec.Code != http.StatusServiceUnavailable {
		t.Fatalf("offline POST status=%d body=%s", rec.Code, rec.Body.String())
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &resp); err != nil {
		t.Fatal(err)
	}
	if resp["code"] != domain.CodeOfflineWritePaused || resp["created"] != false {
		t.Fatalf("offline POST body=%s", rec.Body.String())
	}
	auditAfter = s.Audit(200)
	if len(auditAfter) != auditBefore+1 {
		t.Fatalf("offline POST audit count=%d want %d", len(auditAfter), auditBefore+1)
	}
	entry = auditAfter[0]
	if entry.Action != "out_of_scope_write" || entry.TargetID != "superbot/goals" || entry.ReasonCode != domain.CodeOfflineWritePaused {
		t.Fatalf("offline POST audit entry=%+v", entry)
	}
	if fc.submits() != 0 {
		t.Fatal("offline POST invoked a SuperBot command")
	}
}

func TestSuperBotProjectionNoCacheOfflineReturnsErrorView(t *testing.T) {
	payload := testSuperBotPayload(t)
	s, fc := newSuperBotTestService(t, payload)
	fc.setOffline(true)
	attachTestGate(t, s, true)
	rec := httptest.NewRecorder()
	s.Handler().ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/api/superbot/goals", nil))
	if rec.Code != http.StatusServiceUnavailable {
		t.Fatalf("offline no-cache GET status=%d body=%s", rec.Code, rec.Body.String())
	}
	var resp map[string]any
	if err := json.Unmarshal(rec.Body.Bytes(), &resp); err != nil {
		t.Fatal(err)
	}
	if resp["code"] != domain.CodeControlPlaneOffline {
		t.Fatalf("offline no-cache error code=%v body=%s", resp["code"], rec.Body.String())
	}
}

func TestDictionaryIncludesSharedSuperBotVocabularyAndSafeErrors(t *testing.T) {
	ctx := context.Background()
	dir := t.TempDir()
	svc, err := NewService(ctx, Config{DataDir: dir, ControlSocket: filepath.Join(dir, "missing-control.sock")})
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = svc.Close() }()
	rec := httptest.NewRecorder()
	svc.Handler().ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/api/dictionary", nil))
	if rec.Code != http.StatusOK {
		t.Fatalf("dictionary status=%d", rec.Code)
	}
	var dict map[string]any
	if err := json.Unmarshal(rec.Body.Bytes(), &dict); err != nil {
		t.Fatal(err)
	}
	sb, ok := dict["superbot"].(map[string]any)
	if !ok {
		t.Fatalf("dictionary missing superbot vocabulary: %s", rec.Body.String())
	}
	for _, key := range []string{"states", "reasons", "reminders", "unknown_label", "next_actions"} {
		if _, exists := sb[key]; !exists {
			t.Fatalf("superbot dictionary missing %q", key)
		}
	}
	if sb["unknown_label"] != superbot.UnknownStatus {
		t.Fatalf("unknown_label=%v", sb["unknown_label"])
	}
	states, _ := sb["states"].(map[string]any)
	awaiting, _ := states[superbot.GoalStateAwaitingConfirmation].(map[string]any)
	if awaiting["label"] != "等待确认草案" || awaiting["icon"] == "" || awaiting["status"] != superbot.StatusPending {
		t.Fatalf("awaiting state vocab=%v", awaiting)
	}
	reasons, _ := sb["reasons"].(map[string]any)
	noAgent, _ := reasons[domain.CodeNoAvailableAgentModel].(map[string]any)
	noAgentNext, _ := noAgent["next_action"].(map[string]any)
	if noAgent["label"] == "" || noAgent["icon"] == "" || noAgent["status"] == "" || noAgentNext["label"] == "" {
		t.Fatalf("no_available_agent_model reason vocab=%v", noAgent)
	}
	reminders, _ := sb["reminders"].(map[string]any)
	ready, _ := reminders[superbot.ReminderDraftReady].(map[string]any)
	if ready["label"] != "草案已就绪" || ready["icon"] != "file-check" || ready["status"] != superbot.StatusPending {
		t.Fatalf("draft_ready reminder vocab=%v", ready)
	}

	errorsMap, _ := dict["errors"].(map[string]any)
	for _, code := range []string{
		domain.CodeGoalDraftChanged, domain.CodeNoAvailableAgentModel, domain.CodeSuperBotExecutorUnavail,
		domain.CodeSuperBotTimeout, domain.CodeAgentApprovalRequired, domain.CodeGoalDraftInvalid,
		domain.CodeGoalClarificationRequired, domain.CodeModelLabelMismatch, domain.CodeSessionReplaceFailed,
		domain.CodeSuperBotInterrupted, domain.CodeLeaseConflict, domain.CodeLeaseNotActive, domain.CodeStaleLease,
		domain.CodeInvalidBaseRef, domain.CodeUnsafeWorkspacePath, domain.CodeWorktreeConflict,
		domain.CodeDirtyWorkspace, domain.CodeCheckpointLimit,
	} {
		entry, ok := errorsMap[code].(map[string]any)
		if !ok {
			t.Fatalf("errors vocabulary missing %s", code)
		}
		label, _ := entry["label"].(string)
		icon, _ := entry["icon"].(string)
		status, _ := entry["status"].(string)
		meaning, _ := entry["meaning"].(string)
		next, _ := entry["next_action"].(map[string]any)
		if label == "" || label == code || strings.Contains(label, "_") || icon == "" || status == "" || meaning == "" {
			t.Fatalf("incomplete error vocab for %s: %v", code, entry)
		}
		if next == nil || next["label"] == "" || next["label"] == code {
			t.Fatalf("missing next_action for %s: %v", code, entry)
		}
	}
	body := rec.Body.String()
	for _, forbidden := range []string{"协议", "租约", "API Key", "模型密钥"} {
		if strings.Contains(body, forbidden) {
			t.Fatalf("dictionary leaks forbidden term %q", forbidden)
		}
	}
}

func TestMobileServiceHasNoSuperBotGoalWriteMethod(t *testing.T) {
	typ := reflect.TypeOf(&Service{})
	for i := 0; i < typ.NumMethod(); i++ {
		name := typ.Method(i).Name
		lower := strings.ToLower(name)
		if strings.Contains(lower, "superbot") && name != "ReadSuperBotProjection" {
			t.Fatalf("unexpected SuperBot method on mobile Service: %s", name)
		}
		switch name {
		case "SubmitSuperBotCommand", "SubmitGoal", "CreateGoal", "ConfirmGoal", "RetryGoal", "ReplaceSession":
			t.Fatalf("mobile Service exposes write method %s", name)
		}
	}
}
