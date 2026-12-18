package desktop

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/lemonade-app/lemonade/internal/domain"
)

type stubTicketReader struct {
	ticket *domain.TicketTargetShape
	bundle *domain.EvidenceBundleShape
}

func (s stubTicketReader) ReadCurrent(context.Context) (*domain.TicketTargetShape, *domain.EvidenceBundleShape, error) {
	return s.ticket, s.bundle, nil
}

func TestTicketReviewViewUsesUserVocabularyAndNoInternalTerms(t *testing.T) {
	bundle := &domain.EvidenceBundleShape{
		CommitEvidence: []domain.CommitEvidence{{RepoID: "repo", ExitCode: 0}},
		DiffEvidence:   []domain.DiffEvidence{{RepoID: "repo", ExitCode: 0}},
		TestEvidence:   []domain.TestEvidence{{Status: "passed"}},
		RiskEvidence:   []domain.RiskEvidence{{Text: "测试失败"}},
		Unresolved:     []domain.UnresolvedItem{{Text: "未完成项"}},
	}
	view := BuildTicketReviewView(&domain.TicketTargetShape{
		State: domain.TicketReview, RawGoal: "修复登录",
	}, bundle, false)
	if len(view.Steps) != 4 {
		t.Fatalf("expected four review steps, got %d", len(view.Steps))
	}
	if view.Concept == "" {
		t.Fatal("ticket concept must be explained once")
	}
	if view.Evidence == nil || len(view.Evidence.Commits) != 1 || len(view.Evidence.Diffs) != 1 ||
		len(view.Evidence.Tests) != 1 || len(view.Evidence.Risks) != 1 || len(view.Evidence.Open) != 1 {
		t.Fatalf("evidence groups missing: %+v", view.Evidence)
	}
	body := mustJSONString(t, view)
	for _, term := range []string{"worktree", "lease", "endpoint", "ticket_id", "attempt_id", "Provider", "API Key", "api_key", "protocol"} {
		if strings.Contains(strings.ToLower(body), strings.ToLower(term)) {
			t.Errorf("internal term %q leaked into user view", term)
		}
	}
}

func TestTicketReviewHTTPDefaultHasNoTicketAndNoProviderEntry(t *testing.T) {
	builder := &Builder{}
	app := NewApp(builder, nil, nil, "space", nil, http.FileServer(http.Dir("assets")))
	rec := httptest.NewRecorder()
	app.Handler().ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/api/goal-review", nil))
	if rec.Code != http.StatusOK {
		t.Fatalf("status=%d", rec.Code)
	}
	body := rec.Body.String()
	for _, term := range []string{"Provider", "API Key", "ticket_id", "attempt_id", "worktree", "租约", "endpoint"} {
		if strings.Contains(strings.ToLower(body), strings.ToLower(term)) {
			t.Errorf("forbidden term %q in default view", term)
		}
	}
	if !strings.Contains(body, "工单") {
		t.Error("ticket concept missing")
	}
}

func TestTicketReviewHTTPWithInjectedTicketStillRedacts(t *testing.T) {
	builder := &Builder{}
	app := NewApp(builder, nil, nil, "space", nil, http.FileServer(http.Dir("assets")))
	app.SetTicketReader(stubTicketReader{ticket: &domain.TicketTargetShape{
		State: domain.TicketReview, RawGoal: "修复登录",
	}, bundle: &domain.EvidenceBundleShape{}})
	rec := httptest.NewRecorder()
	app.Handler().ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/api/goal-review", nil))
	body := rec.Body.String()
	for _, term := range []string{"ticket_id", "attempt_id", "worktree", "Provider", "API Key"} {
		if strings.Contains(strings.ToLower(body), strings.ToLower(term)) {
			t.Errorf("forbidden term %q in review view", term)
		}
	}
}

func mustJSONString(t *testing.T, v any) string {
	t.Helper()
	b, err := json.Marshal(v)
	if err != nil {
		t.Fatal(err)
	}
	return string(b)
}
