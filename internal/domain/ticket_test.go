package domain_test

import (
	"testing"

	"github.com/lemonade-app/lemonade/internal/domain"
)

func TestTicketStateMachineEdges(t *testing.T) {
	allowed := map[string][]string{
		domain.TicketOpen:       {domain.TicketReady, domain.TicketClosed, domain.TicketCancelled},
		domain.TicketReady:      {domain.TicketInProgress, domain.TicketClosed, domain.TicketCancelled},
		domain.TicketInProgress: {domain.TicketReview, domain.TicketBlocked, domain.TicketClosed, domain.TicketCancelled},
		domain.TicketBlocked:    {domain.TicketInProgress, domain.TicketReview, domain.TicketClosed, domain.TicketCancelled},
		domain.TicketReview:     {domain.TicketDelivered, domain.TicketInProgress, domain.TicketClosed, domain.TicketCancelled},
	}
	all := domain.TicketStates()
	for from, expected := range allowed {
		for _, to := range all {
			want := false
			for _, e := range expected {
				if e == to {
					want = true
				}
			}
			if got := domain.CanTicketTransition(from, to); got != want {
				t.Errorf("ticket %s -> %s: got %v want %v", from, to, got, want)
			}
		}
	}
	for _, terminal := range []string{domain.TicketDelivered, domain.TicketClosed, domain.TicketCancelled} {
		if !domain.IsTerminalTicketState(terminal) {
			t.Errorf("%s must be terminal", terminal)
		}
		for _, to := range all {
			if domain.CanTicketTransition(terminal, to) {
				t.Errorf("terminal %s must not transition to %s", terminal, to)
			}
		}
	}
}

func TestAttemptStateMachineEdges(t *testing.T) {
	all := domain.AttemptStates()
	allowed := map[string][]string{
		domain.AttemptQueued:  {domain.AttemptRunning, domain.AttemptCancelled},
		domain.AttemptRunning: {domain.AttemptBlocked, domain.AttemptCompleted, domain.AttemptFailed, domain.AttemptCancelled},
		domain.AttemptBlocked: {domain.AttemptRunning, domain.AttemptFailed, domain.AttemptCancelled},
	}
	for from, expected := range allowed {
		for _, to := range all {
			want := false
			for _, e := range expected {
				if e == to {
					want = true
				}
			}
			if got := domain.CanAttemptTransition(from, to); got != want {
				t.Errorf("attempt %s -> %s: got %v want %v", from, to, got, want)
			}
		}
	}
	for _, terminal := range []string{domain.AttemptCompleted, domain.AttemptFailed, domain.AttemptCancelled} {
		if !domain.IsTerminalAttemptState(terminal) {
			t.Errorf("%s must be terminal", terminal)
		}
	}
}

func TestDeliveryRequiresBothDecisionAndAuthority(t *testing.T) {
	cases := []struct {
		decision  string
		kind      string
		policy    bool
		want      bool
	}{
		{domain.DecisionAccept, domain.DeciderKindHuman, false, true},
		{domain.DecisionAccept, domain.DeciderKindPolicy, true, true},
		{domain.DecisionAccept, domain.DeciderKindPolicy, false, false},
		{domain.DecisionAccept, "agent", false, false},
		{domain.DecisionReject, domain.DeciderKindHuman, false, false},
		{domain.DecisionRequestChanges, domain.DeciderKindHuman, false, false},
	}
	for _, c := range cases {
		if got := domain.DeliveryAuthorized(c.decision, c.kind, c.policy); got != c.want {
			t.Errorf("delivery(%s,%s,%v): got %v want %v", c.decision, c.kind, c.policy, got, c.want)
		}
	}
}

func TestPolicyNeedsExplicitScopeCriteriaChecksAndSignals(t *testing.T) {
	ticket := domain.TicketTargetShape{
		SpaceID: "space", WorkspaceSpec: domain.WorkspaceSpec{Roots: []domain.WorkspaceRoot{{RepoID: "repo", PathPrefix: "svc"}}},
	}
	good := domain.EvidenceBundleShape{
		State: domain.BundleReady,
		Integrity: domain.EvidenceIntegrity{BundleDigest: "abc", ArtifactDigests: map[string]string{"ref": "digest"}},
		TestEvidence: []domain.TestEvidence{{Status: "passed", ExitCode: 0, OutputRef: "ref"}},
		CommitEvidence: []domain.CommitEvidence{{ExitCode: 0, OutputRef: "ref"}},
		DiffEvidence: []domain.DiffEvidence{{ExitCode: 0, OutputRef: "ref", StatsRef: "ref"}},
	}
	policy := domain.DeliveryPolicy{
		PolicyID: "pol", SpaceID: "space", ScopeRepos: []string{"repo"},
		AutoAcceptCriteria: []string{"crit"}, RequiredChecks: []string{"tests"},
		ForbiddenSignals: domain.ForbiddenDeliverySignals,
	}
	if !domain.PolicyApplicable(policy, ticket, good, 100) {
		t.Fatal("explicit applicable policy must pass")
	}
	badPolicies := []domain.DeliveryPolicy{
		{}, // no scope, criteria, checks or signals
		func() domain.DeliveryPolicy { p := policy; p.AutoAcceptCriteria = nil; return p }(),
		func() domain.DeliveryPolicy { p := policy; p.ForbiddenSignals = nil; return p }(),
		func() domain.DeliveryPolicy { p := policy; p.ScopeRepos = []string{"other"}; return p }(),
	}
	for _, p := range badPolicies {
		if domain.PolicyApplicable(p, ticket, good, 100) {
			t.Errorf("incomplete policy %+v must not apply", p)
		}
	}
	withAgentSelfReport := good
	withAgentSelfReport.RiskEvidence = []domain.RiskEvidence{{RiskID: "self", Text: "agent reported success"}}
	if domain.PolicyApplicable(policy, ticket, withAgentSelfReport, 100) {
		t.Error("bundle with risk must not be auto-accepted")
	}
}
