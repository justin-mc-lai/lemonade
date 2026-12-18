package mobile

import (
	"bytes"
	"context"
	"crypto/ed25519"
	"crypto/rand"
	"database/sql"
	"encoding/hex"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/lemonade-app/lemonade/internal/domain"
)

func TestGuidanceCoversFrozenAndLocalCodes(t *testing.T) {
	required := []string{
		domain.CodeInviteUnavailable, domain.CodeInviteExpired, domain.CodeInviteConsumed,
		domain.CodeMembershipNotActive, domain.CodeInvalidSignature, domain.CodeSpaceMismatch,
		domain.CodeKeyMismatch, domain.CodeMembershipRevoked, domain.CodeRoleDenied,
		domain.CodeNodeOutOfScope, domain.CodeCredentialExpired, domain.CodePathUnavailable,
		domain.CodeOfflineWritePaused, domain.CodeStaleEpoch, domain.CodeApprovalExpired,
		domain.CodeApprovalNotPending, domain.CodeApprovalConflict, domain.CodeInvalidState,
		domain.CodeUnsupportedCapability, domain.CodeEvidenceIncomplete, domain.CodeReviewRequired,
		domain.CodeBundleStale, domain.CodeIllegalTransition, CodeApprovalUnconfirmed, CodeUnknownPushEvent,
	}
	for _, code := range required {
		if !isKnownGuidanceCode(code) {
			t.Fatalf("missing guidance for %s", code)
		}
		ev := guidanceFor(code)
		if ev.Code != code || strings.TrimSpace(ev.Description) == "" || strings.TrimSpace(ev.RetainedState) == "" {
			t.Fatalf("incomplete guidance for %s: %+v", code, ev)
		}
		if ev.NextAction.ID == "" || ev.NextAction.Kind == "" || ev.NextAction.Label == "" || ev.NextAction.Target == "" || !ev.NextAction.Enabled {
			t.Fatalf("missing primary next action for %s: %+v", code, ev.NextAction)
		}
		for _, term := range []string{"协议", "租约", "票据", "worktree", "endpoint", "node_id", "ticket_id", "attempt_id", "mDNS", "TXT", "Noise", "Provider", "API Key", "模型密钥"} {
			if strings.Contains(strings.ToLower(ev.Description+ev.RetainedState+ev.NextAction.Label), strings.ToLower(term)) {
				t.Fatalf("guidance for %s leaks forbidden term %q", code, term)
			}
		}
	}
	unconfirmed := guidanceFor(CodeApprovalUnconfirmed)
	if !strings.Contains(unconfirmed.Description, "已发送，等待确认") || strings.Contains(unconfirmed.Description, "已批准") {
		t.Fatalf("approval_unconfirmed copy: %q", unconfirmed.Description)
	}
	if len(guidanceCodes()) < len(required) {
		t.Fatalf("guidance table too small: %d", len(guidanceCodes()))
	}
}

func TestPushValidationRejectsSecretsAndUnknownEvents(t *testing.T) {
	pub, _, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	s := &Service{meta: PairingMeta{
		SpaceID: "space_push", SpaceLabel: "Home", AuthorityPublicKey: hex.EncodeToString(pub),
	}}
	base := PushEnvelope{
		EventID: "evt_1", EventType: "approval_requested", SpaceLabel: "Home",
		ObjectKind: "approval", ObjectLabel: "运行测试", OccurredAt: 1766000000000,
		StateHint: "waiting", NextAction: "查看请求",
	}
	for _, eventType := range []string{
		"approval_requested", "approval_resolved", "agent_blocked",
		"ticket_state_changed", "delivery_ready", "superbot_message",
	} {
		env := base
		env.EventType = eventType
		if !s.validatePushLocked(env) {
			t.Fatalf("whitelisted event %s rejected", eventType)
		}
	}
	unknown := base
	unknown.EventType = "session_body_dump"
	if s.validatePushLocked(unknown) {
		t.Fatal("unknown event type accepted")
	}
	wrongSpace := base
	wrongSpace.SpaceLabel = "Other Space"
	if s.validatePushLocked(wrongSpace) {
		t.Fatal("wrong Space label accepted")
	}
	sentinels := []string{
		"api_key=sk-live-SENTINEL", "API Key sk-live-SENTINEL", "Bearer OAuth token SENTINEL",
		"模型密钥 SENTINEL", "会话正文 SENTINEL", "request_body SENTINEL", "assistant_text SENTINEL",
		"tool_output SENTINEL", "invite_token SENTINEL", "line1\nline2",
	}
	for _, sentinel := range sentinels {
		env := base
		env.ObjectLabel = sentinel
		if s.validatePushLocked(env) {
			t.Fatalf("forbidden push payload accepted: %q", sentinel)
		}
	}
	if _, ok := decodePushEnvelope([]byte(`{"event_id":"e","unknown_field":1}`)); ok {
		t.Fatal("unknown field accepted")
	}
	if _, ok := decodePushEnvelope([]byte(`{"event_id":"e"}{"event_id":"f"}`)); ok {
		t.Fatal("trailing JSON accepted")
	}
	if _, ok := decodePushEnvelope(bytes.Repeat([]byte("a"), 4097)); ok {
		t.Fatal("oversize push accepted")
	}
	raw, _ := json.Marshal(base)
	env, ok := decodePushEnvelope(raw)
	if !ok || env.EventID != "evt_1" {
		t.Fatalf("valid envelope rejected: %+v", env)
	}
}

func TestPushStoreEncryptsDeduplicatesAndKeepsAuditAppendOnly(t *testing.T) {
	ctx := context.Background()
	dir := t.TempDir()
	db, err := openMobileDB(ctx, dir)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = db.Close() }()
	sentinel := "SENTINEL_BODY_9f3a"
	env := PushEnvelope{
		EventID: "evt_enc_1", EventType: "delivery_ready", SpaceLabel: "Home",
		ObjectKind: "ticket", ObjectLabel: "登录修复 " + sentinel, OccurredAt: 1766000000000,
		StateHint: "ready", NextAction: "查看证据",
	}
	dup, err := db.storePushEvent(ctx, env, 1766000000100)
	if err != nil || dup {
		t.Fatalf("first store dup=%v err=%v", dup, err)
	}
	raw, err := os.ReadFile(db.db.Path())
	if err != nil {
		t.Fatal(err)
	}
	if bytes.Contains(raw, []byte(sentinel)) {
		t.Fatal("push payload stored in plaintext")
	}
	dup, err = db.storePushEvent(ctx, env, 1766000000200)
	if err != nil || !dup {
		t.Fatalf("duplicate store dup=%v err=%v", dup, err)
	}
	var count, deliveries int
	if err := db.db.WithReadTx(ctx, func(tx *sql.Tx) error {
		if err := tx.QueryRow(`SELECT COUNT(*), MAX(delivery_count) FROM push_events`).Scan(&count, &deliveries); err != nil {
			return err
		}
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	if count != 1 || deliveries != 2 {
		t.Fatalf("dedup rows=%d deliveries=%d", count, deliveries)
	}
	events, err := db.listPushEvents(ctx)
	if err != nil || len(events) != 1 || events[0].Authoritative || events[0].ObjectLabel != env.ObjectLabel {
		t.Fatalf("list push events: %+v err=%v", events, err)
	}

	if err := db.appendAudit(ctx, AuditEntry{
		At: 1766000000300, Actor: "dev_mobile", Action: "approval_submitted",
		TargetKind: "approval", TargetID: "apr_1", Basis: "signed_command", Result: "submitted",
	}); err != nil {
		t.Fatal(err)
	}
	entries, err := db.listAudit(ctx, 10)
	if err != nil || len(entries) != 1 || entries[0].Action != "approval_submitted" {
		t.Fatalf("audit entries: %+v err=%v", entries, err)
	}
	for _, stmt := range []string{
		`UPDATE mobile_audit SET result='tampered' WHERE id=1`,
		`DELETE FROM mobile_audit WHERE id=1`,
	} {
		err := db.db.WithWriteTx(ctx, func(tx *sql.Tx) error {
			_, e := tx.Exec(stmt)
			return e
		})
		if err == nil {
			t.Fatalf("append-only audit allowed %s", stmt)
		}
	}
	// The audit row and push DB never hold model keys or session bodies.
	if bytes.Contains(raw, []byte("sk-live")) {
		t.Fatal("secret marker in DB")
	}
}

func TestCommandViewNeverShowsApprovedBeforeConfirmation(t *testing.T) {
	ctx := context.Background()
	db, err := openMobileDB(ctx, t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = db.Close() }()
	s := &Service{db: db, clock: domain.RealClock{}, meta: PairingMeta{SpaceID: "space_1"}}
	base := commandRecord{
		CommandID: "mob_apr_1", Kind: "approval.resolve", ApprovalID: "apr_1",
		NodeID: "node_1", SessionID: "ses_1", Epoch: 2, Decision: "approve",
		SubmittedAt: 1000, UpdatedAt: 1000,
	}
	cases := []struct {
		state       string
		wantDisplay string
		wantCode    string
	}{
		{"sending", "已发送，等待确认", ""},
		{"awaiting_confirmation", "已发送，等待确认", ""},
		{"unconfirmed", "已发送，等待确认", CodeApprovalUnconfirmed},
		{"confirmed_approved", "已批准", ""},
		{"confirmed_denied", "已拒绝", ""},
		{"failed", "未完成", domain.CodeStaleEpoch},
	}
	for _, tc := range cases {
		rec := base
		rec.State = tc.state
		if tc.state == "failed" {
			rec.ReasonCode = domain.CodeStaleEpoch
		}
		view := s.commandViewLocked(&rec)
		if view.DisplayState != tc.wantDisplay || view.UserText != tc.wantDisplay {
			t.Fatalf("state %s display=%q/%q want %q", tc.state, view.DisplayState, view.UserText, tc.wantDisplay)
		}
		if tc.state != "confirmed_approved" && strings.Contains(view.DisplayState, "已批准") {
			t.Fatalf("state %s must not show approved", tc.state)
		}
		if tc.wantCode != "" {
			if view.Error == nil || view.Error.Code != tc.wantCode {
				t.Fatalf("state %s error=%+v want %s", tc.state, view.Error, tc.wantCode)
			}
		}
		if view.NextAction == nil || view.NextAction.Label == "" {
			t.Fatalf("state %s missing next action", tc.state)
		}
		if tc.state == "unconfirmed" {
			if view.Error == nil || !strings.Contains(view.NextAction.Target, "/api/approvals/mob_apr_1/reconcile") {
				t.Fatalf("unconfirmed action target=%+v", view.NextAction)
			}
		}
	}
}

func TestHTTPBoundaryDictionaryAndOutOfScopeAudit(t *testing.T) {
	ctx := context.Background()
	dir := t.TempDir()
	svc, err := NewService(ctx, Config{DataDir: dir, ControlSocket: filepath.Join(dir, "missing-control.sock")})
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = svc.Close() }()
	h := svc.Handler()

	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/api/dictionary", nil))
	if rec.Code != http.StatusOK {
		t.Fatalf("dictionary status=%d", rec.Code)
	}
	var dict map[string]any
	if err := json.Unmarshal(rec.Body.Bytes(), &dict); err != nil {
		t.Fatal(err)
	}
	statuses, _ := dict["statuses"].([]any)
	if len(statuses) != 8 {
		t.Fatalf("shared status dictionary size=%d", len(statuses))
	}
	body := rec.Body.String()
	for _, want := range []string{"loading", "empty", "offline", "in_progress", "success", "failure", "stale", "unsupported", "direct_lan", "tailscale", "relay", "degraded_offline", "伴侣", "pairing_steps", "approval_steps"} {
		if !strings.Contains(body, want) {
			t.Fatalf("dictionary missing %q", want)
		}
	}
	if strings.Contains(body, "协议") || strings.Contains(body, "API Key") || strings.Contains(body, "模型密钥") {
		t.Fatal("dictionary leaks forbidden terms")
	}

	for _, path := range []string{"/api/tickets", "/api/sessions/start", "/api/sessions/replace", "/api/delivery/submit", "/api/devices/revoke", "/api/agents/scope", "/api/relay/renew", "/api/revoke-sync"} {
		rec = httptest.NewRecorder()
		h.ServeHTTP(rec, httptest.NewRequest(http.MethodPost, path, strings.NewReader(`{}`)))
		if rec.Code != http.StatusForbidden || !strings.Contains(rec.Body.String(), domain.CodeUnsupportedCapability) || !strings.Contains(rec.Body.String(), `"created":false`) {
			t.Fatalf("out-of-scope %s status=%d body=%s", path, rec.Code, rec.Body.String())
		}
	}
	rec = httptest.NewRecorder()
	h.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/api/push/platform", nil))
	if rec.Code != http.StatusOK || !strings.Contains(rec.Body.String(), `"status":"unsupported"`) || !strings.Contains(rec.Body.String(), CodePushPlatformUnavailable) {
		t.Fatalf("push platform boundary: %d %s", rec.Code, rec.Body.String())
	}
	rec = httptest.NewRecorder()
	h.ServeHTTP(rec, httptest.NewRequest(http.MethodPost, "/api/approvals", strings.NewReader(`{"approval_id":"a","decision":"pause"}`)))
	if rec.Code == http.StatusOK {
		t.Fatalf("pause via approval.resolve unexpectedly accepted: %s", rec.Body.String())
	}
	audit := svc.Audit(50)
	found := false
	for _, e := range audit {
		if e.Action == "out_of_scope_write" && e.ReasonCode == domain.CodeUnsupportedCapability {
			found = true
		}
		if strings.Contains(e.TargetID+e.ReasonCode, "sk-") {
			t.Fatalf("audit leaked secret: %+v", e)
		}
	}
	if !found {
		t.Fatalf("out-of-scope writes not audited: %+v", audit)
	}
	rec = httptest.NewRecorder()
	h.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/api/audit", nil))
	if rec.Code != http.StatusOK || !strings.Contains(rec.Body.String(), "out_of_scope_write") {
		t.Fatalf("audit endpoint: %d %s", rec.Code, rec.Body.String())
	}
	// Body limit is enforced at the HTTP boundary.
	big := strings.Repeat("x", 70*1024)
	rec = httptest.NewRecorder()
	h.ServeHTTP(rec, httptest.NewRequest(http.MethodPost, "/api/pairing/scan", strings.NewReader(`{"payload":"`+big+`"}`)))
	if rec.Code != http.StatusBadRequest || !strings.Contains(rec.Body.String(), domain.CodeInvalidPayload) {
		t.Fatalf("oversize body: %d %s", rec.Code, rec.Body.String())
	}
	_ = time.Now()
}
