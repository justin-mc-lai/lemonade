package superbot

import (
	"strings"
	"testing"

	"github.com/lemonade-app/lemonade/internal/domain"
)

const testNow int64 = 1_700_000_000_000

func validRoot() RepoRoot {
	return RepoRoot{
		RepoID: "repo-a", PathPrefix: "src/app", BaseRef: "main",
		Role: "primary", Purpose: "primary application code",
	}
}

func validRequest() GoalRequest {
	return GoalRequest{RawGoal: "Improve the checkout flow"}
}

func requireRequestCode(t *testing.T, got *domain.Error, want string) {
	t.Helper()
	if got == nil {
		t.Fatalf("ValidateRequest() error = nil, want %s", want)
	}
	if got.Code != want {
		t.Fatalf("ValidateRequest() error code = %q, want %q", got.Code, want)
	}
}

func TestValidateRequestRawGoalRequiredAndPreserved(t *testing.T) {
	for _, raw := range []string{"", "   ", "\n\t"} {
		t.Run("reject_"+strings.ReplaceAll(raw, "\n", "n"), func(t *testing.T) {
			req := validRequest()
			req.RawGoal = raw
			_, derr := ValidateRequest(req, testNow)
			requireRequestCode(t, derr, domain.CodeInvalidPayload)
		})
	}

	raw := "  keep  this\nverbatim  "
	req := validRequest()
	req.RawGoal = raw
	got, derr := ValidateRequest(req, testNow)
	if derr != nil {
		t.Fatalf("ValidateRequest() error = %v, want nil", derr)
	}
	if got.RawGoal != raw {
		t.Fatalf("RawGoal = %q, want verbatim %q", got.RawGoal, raw)
	}
}

func TestValidateRequestPayloadSizeLimits(t *testing.T) {
	cases := []struct {
		name   string
		mutate func(*GoalRequest)
	}{
		{"raw_goal_over_4000_bytes", func(r *GoalRequest) { r.RawGoal = strings.Repeat("x", 4001) }},
		{"title_over_200_bytes", func(r *GoalRequest) { r.Title = strings.Repeat("x", 201) }},
		{"agent_preference_over_256_bytes", func(r *GoalRequest) { r.AgentPreference = strings.Repeat("x", 257) }},
		{"budget_over_128_bytes", func(r *GoalRequest) { r.Budget = strings.Repeat("x", 129) }},
		{"stop_condition_over_1000_bytes", func(r *GoalRequest) { r.StopConditions = []string{strings.Repeat("x", 1001)} }},
		{"33_stop_conditions", func(r *GoalRequest) { r.StopConditions = make([]string, 33) }},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			req := validRequest()
			tc.mutate(&req)
			_, derr := ValidateRequest(req, testNow)
			requireRequestCode(t, derr, domain.CodeInvalidPayload)
		})
	}

	req := validRequest()
	req.RawGoal = strings.Repeat("x", 4000)
	req.Title = strings.Repeat("t", 200)
	req.Budget = strings.Repeat("b", 128)
	req.StopConditions = []string{strings.Repeat("s", 1000)}
	if _, derr := ValidateRequest(req, testNow); derr != nil {
		t.Fatalf("ValidateRequest() at documented limits error = %v, want nil", derr)
	}
}

func TestValidateRequestAutonomyLevels(t *testing.T) {
	for _, level := range []string{"", AutonomySuggest, AutonomyConfirmExecute} {
		req := validRequest()
		req.AutonomyLevel = level
		got, derr := ValidateRequest(req, testNow)
		if derr != nil {
			t.Fatalf("autonomy %q error = %v, want nil", level, derr)
		}
		want := level
		if want == "" {
			want = AutonomyConfirmExecute
		}
		if got.AutonomyLevel != want {
			t.Fatalf("autonomy = %q, want %q", got.AutonomyLevel, want)
		}
	}

	req := validRequest()
	req.AutonomyLevel = "auto"
	_, derr := ValidateRequest(req, testNow)
	requireRequestCode(t, derr, domain.CodeInvalidPayload)
}

func TestValidateRequestBudgetAndDeadline(t *testing.T) {
	req := validRequest()
	req.Budget = "  "
	_, derr := ValidateRequest(req, testNow)
	requireRequestCode(t, derr, domain.CodeInvalidPayload)

	for _, deadline := range []int64{0, testNow - 1, testNow, testNow + maxDeadlineAheadMillis + 1} {
		req = validRequest()
		req.Deadline = deadline
		if deadline == 0 {
			continue
		}
		_, derr := ValidateRequest(req, testNow)
		requireRequestCode(t, derr, domain.CodeInvalidPayload)
	}

	req = validRequest()
	req.Budget = "2 engineer-hours"
	req.Deadline = testNow + 60_000
	got, derr := ValidateRequest(req, testNow)
	if derr != nil {
		t.Fatalf("ValidateRequest() error = %v, want nil", derr)
	}
	if got.Budget != req.Budget || got.Deadline != req.Deadline {
		t.Fatalf("budget/deadline = %q/%d, want unchanged %q/%d", got.Budget, got.Deadline, req.Budget, req.Deadline)
	}

	req = validRequest()
	req.Deadline = testNow + maxDeadlineAheadMillis
	if _, derr := ValidateRequest(req, testNow); derr != nil {
		t.Fatalf("deadline at 365-day limit error = %v, want nil", derr)
	}
}

func TestValidateRequestStopConditionsPreserveValues(t *testing.T) {
	req := validRequest()
	req.StopConditions = []string{"stop after first failure", " ask user "}
	got, derr := ValidateRequest(req, testNow)
	if derr != nil {
		t.Fatalf("ValidateRequest() error = %v, want nil", derr)
	}
	if len(got.StopConditions) != 2 || got.StopConditions[0] != req.StopConditions[0] || got.StopConditions[1] != req.StopConditions[1] {
		t.Fatalf("StopConditions = %#v, want unchanged %#v", got.StopConditions, req.StopConditions)
	}

	for _, bad := range []string{"", "   ", strings.Repeat("x", 1001)} {
		req = validRequest()
		req.StopConditions = []string{bad}
		_, derr := ValidateRequest(req, testNow)
		requireRequestCode(t, derr, domain.CodeInvalidPayload)
	}

	got, derr = ValidateRequest(validRequest(), testNow)
	if derr != nil {
		t.Fatalf("ValidateRequest() error = %v, want nil", derr)
	}
	if got.StopConditions == nil || len(got.StopConditions) != 0 {
		t.Fatalf("StopConditions = %#v, want non-nil empty slice", got.StopConditions)
	}
}

func TestValidateRequestAllowedNodesRejectsDuplicatesAndPreservesOrder(t *testing.T) {
	req := validRequest()
	req.AllowedNodes = []string{"node-b", "node-a", "node-b"}
	_, derr := ValidateRequest(req, testNow)
	requireRequestCode(t, derr, domain.CodeInvalidPayload)

	req.AllowedNodes = []string{"node-b", "", "node-a"}
	_, derr = ValidateRequest(req, testNow)
	requireRequestCode(t, derr, domain.CodeInvalidPayload)

	req.AllowedNodes = []string{"node-b", "node-a"}
	got, derr := ValidateRequest(req, testNow)
	if derr != nil {
		t.Fatalf("ValidateRequest() error = %v, want nil", derr)
	}
	if len(got.AllowedNodes) != 2 || got.AllowedNodes[0] != "node-b" || got.AllowedNodes[1] != "node-a" {
		t.Fatalf("AllowedNodes = %#v, want order preserved", got.AllowedNodes)
	}

	got, derr = ValidateRequest(validRequest(), testNow)
	if derr != nil {
		t.Fatalf("ValidateRequest() error = %v, want nil", derr)
	}
	if got.AllowedNodes == nil || len(got.AllowedNodes) != 0 {
		t.Fatalf("AllowedNodes = %#v, want non-nil empty slice", got.AllowedNodes)
	}
}

func TestValidateRequestRepoRootsExactMatchingAndStrictFields(t *testing.T) {
	req := validRequest()
	req.RepoRoots = []RepoRoot{validRoot()}
	req.RepoRootsSet = true
	got, derr := ValidateRequest(req, testNow)
	if derr != nil {
		t.Fatalf("ValidateRequest() error = %v, want nil", derr)
	}
	if len(got.RepoRoots) != 1 || got.RepoRoots[0] != validRoot() || !got.RepoRootsSet {
		t.Fatalf("RepoRoots = %#v (set=%v), want exact preserved root", got.RepoRoots, got.RepoRootsSet)
	}

	cases := []struct {
		name  string
		roots []RepoRoot
		set   bool
	}{
		{"explicit_empty_array", []RepoRoot{}, true},
		{"omitted_but_nil_slice", nil, false},
		{"zero_primary", []RepoRoot{func() RepoRoot { r := validRoot(); r.Role = "secondary"; return r }()}, true},
		{"two_primary_roots", []RepoRoot{validRoot(), func() RepoRoot {
			r := validRoot()
			r.RepoID = "repo-b"
			r.PathPrefix = "src/other"
			return r
		}()}, true},
		{"unknown_role", []RepoRoot{func() RepoRoot { r := validRoot(); r.Role = "owner"; return r }()}, true},
		{"absolute_path", []RepoRoot{func() RepoRoot { r := validRoot(); r.PathPrefix = "/src/app"; return r }()}, true},
		{"dotdot_path", []RepoRoot{func() RepoRoot { r := validRoot(); r.PathPrefix = "src/../app"; return r }()}, true},
		{"windows_path", []RepoRoot{func() RepoRoot { r := validRoot(); r.PathPrefix = `src\app`; return r }()}, true},
		{"empty_segment", []RepoRoot{func() RepoRoot { r := validRoot(); r.PathPrefix = "src//app"; return r }()}, true},
		{"missing_purpose", []RepoRoot{func() RepoRoot { r := validRoot(); r.Purpose = "  "; return r }()}, true},
		{"over_16_roots", func() []RepoRoot {
			roots := make([]RepoRoot, 17)
			roots[0] = validRoot()
			for i := 1; i < 17; i++ {
				roots[i] = validRoot()
				roots[i].RepoID = "repo-" + string(rune('a'+i))
				roots[i].Role = "secondary"
				roots[i].PathPrefix = "src/" + roots[i].RepoID
			}
			return roots
		}(), true},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			req := validRequest()
			req.RepoRoots = tc.roots
			req.RepoRootsSet = tc.set
			if tc.name == "omitted_but_nil_slice" {
				_, derr := ValidateRequest(req, testNow)
				if derr != nil {
					t.Fatalf("ValidateRequest() error = %v, want nil when repo_roots omitted", derr)
				}
				return
			}
			_, derr := ValidateRequest(req, testNow)
			requireRequestCode(t, derr, domain.CodeInvalidPayload)
		})
	}
}
