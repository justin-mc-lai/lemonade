package superbot

import (
	"encoding/json"
	"fmt"
	"strings"
	"testing"

	"github.com/lemonade-app/lemonade/internal/adapter"
	"github.com/lemonade-app/lemonade/internal/domain"
)

func validDraft() Draft {
	return Draft{
		Title: "Checkout improvement draft",
		StructuredGoal: StructuredGoal{
			Summary:      "Reduce checkout failures",
			Constraints:  []string{"no provider keys"},
			Deliverables: []string{"updated checkout"},
		},
		AcceptanceCriteria: []AcceptanceCriterion{{Text: "checkout succeeds end to end"}},
		Milestones:         []Milestone{{Text: "ship the change"}},
		WorkspaceSpec:      WorkspaceSpecDraft{Roots: []RepoRoot{validRoot()}},
		AllowedNodes:       []string{"node-a"},
		AutonomyLevel:      AutonomyConfirmExecute,
		StopConditions:     []string{"stop on failure"},
	}
}

func draftJSON(t *testing.T, d Draft) string {
	t.Helper()
	raw, err := json.Marshal(d)
	if err != nil {
		t.Fatalf("json.Marshal(draft) error = %v", err)
	}
	return string(raw)
}

func requireDraftCode(t *testing.T, got *domain.Error, want string) {
	t.Helper()
	if got == nil {
		t.Fatalf("error = nil, want %s", want)
	}
	if got.Code != want {
		t.Fatalf("error code = %q, want %q", got.Code, want)
	}
}

func reqWithRoots() GoalRequest {
	req := validRequest()
	req.RepoRoots = []RepoRoot{validRoot()}
	req.RepoRootsSet = true
	return req
}

func TestParseDraftOutputStrictJSON(t *testing.T) {
	req := reqWithRoots()
	resolved := []string{"node-a", "node-b"}
	valid := draftJSON(t, validDraft())

	t.Run("accepts_bare_object", func(t *testing.T) {
		res, derr := ParseDraftOutput(valid, req, resolved, 0, testNow)
		if derr != nil {
			t.Fatalf("ParseDraftOutput() error = %v, want nil", derr)
		}
		if res.Draft == nil || res.Draft.Title != "Checkout improvement draft" {
			t.Fatalf("Draft = %#v, want parsed draft", res.Draft)
		}
	})

	t.Run("accepts_single_json_fence", func(t *testing.T) {
		res, derr := ParseDraftOutput("```json\n"+valid+"\n```", req, resolved, 0, testNow)
		if derr != nil {
			t.Fatalf("ParseDraftOutput() fenced error = %v, want nil", derr)
		}
		if res.Draft == nil {
			t.Fatal("Draft = nil, want parsed draft")
		}
	})

	bad := []struct {
		name string
		text string
	}{
		{"markdown_prose", "Here is the draft: " + valid},
		{"multiple_objects", valid + valid},
		{"trailing_garbage", valid + " oops"},
		{"plain_fence", "```" + valid + "```"},
		{"unknown_field", strings.Replace(valid, `"title":`, `"surprise":1,"title":`, 1)},
		{"secret_field", strings.Replace(valid, `"title":`, `"api_key":"x","title":`, 1)},
		{"provider_field", strings.Replace(valid, `"title":`, `"provider":"openai","title":`, 1)},
		{"duplicate_field", strings.Replace(valid, `"title":`, `"title":"other","title":`, 1)},
	}
	for _, tc := range bad {
		t.Run(tc.name, func(t *testing.T) {
			_, derr := ParseDraftOutput(tc.text, req, resolved, 0, testNow)
			requireDraftCode(t, derr, domain.CodeGoalDraftInvalid)
		})
	}
}

func TestParseDraftOutputClarificationOnlyAndMixed(t *testing.T) {
	req := reqWithRoots()
	resolved := []string{"node-a"}

	res, derr := ParseDraftOutput(`{"clarification_question":"  Which repo?  "}`, req, resolved, 0, testNow)
	if derr != nil {
		t.Fatalf("clarification error = %v, want nil", derr)
	}
	if res.Draft != nil || res.Clarification != "Which repo?" {
		t.Fatalf("result = %#v, want clarification only, trimmed", res)
	}

	res, derr = ParseDraftOutput(`{"clarification_question":"Which repo?"}`, req, resolved, maxClarifications-1, testNow)
	if derr != nil || res.Clarification == "" {
		t.Fatalf("clarification at limit error = %v, result = %#v", derr, res)
	}

	for _, text := range []string{
		`{"clarification_question":"Which repo?","title":"draft"}`,
		`{"title":"draft","clarification_question":"Which repo?"}`,
		`{"clarification_question":""}`,
		`{"clarification_question":"   "}`,
		fmt.Sprintf(`{"clarification_question":"%s"}`, strings.Repeat("x", maxClarificationBytes+1)),
	} {
		_, derr := ParseDraftOutput(text, req, resolved, 0, testNow)
		requireDraftCode(t, derr, domain.CodeGoalDraftInvalid)
	}

	_, derr = ParseDraftOutput(`{"clarification_question":"Which repo?"}`, req, resolved, maxClarifications, testNow)
	requireDraftCode(t, derr, domain.CodeGoalDraftInvalid)
}

func TestParseDraftOutputRequiredFields(t *testing.T) {
	req := reqWithRoots()
	resolved := []string{"node-a"}
	full := validDraft()

	cases := []struct {
		name   string
		mutate func(*Draft)
	}{
		{"missing_title", func(d *Draft) { d.Title = "" }},
		{"missing_summary", func(d *Draft) { d.StructuredGoal.Summary = "" }},
		{"missing_acceptance_criteria", func(d *Draft) { d.AcceptanceCriteria = nil }},
		{"missing_milestones", func(d *Draft) { d.Milestones = nil }},
		{"missing_roots", func(d *Draft) { d.WorkspaceSpec.Roots = nil }},
		{"missing_allowed_nodes", func(d *Draft) { d.AllowedNodes = nil }},
		{"missing_stop_conditions", func(d *Draft) { d.StopConditions = nil }},
		{"missing_autonomy", func(d *Draft) { d.AutonomyLevel = "" }},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			d := full
			tc.mutate(&d)
			_, derr := ParseDraftOutput(draftJSON(t, d), req, resolved, 0, testNow)
			requireDraftCode(t, derr, domain.CodeGoalDraftInvalid)
		})
	}

	// A structurally present draft with nil text inside an item is also invalid.
	text := strings.Replace(draftJSON(t, full), `"text":"checkout succeeds end to end"`, `"verified_by":"x"`, 1)
	_, derr := ParseDraftOutput(text, req, resolved, 0, testNow)
	requireDraftCode(t, derr, domain.CodeGoalDraftInvalid)
}

func TestValidateDraftAllowedNodesMustBeUniqueSubset(t *testing.T) {
	req := reqWithRoots()
	resolved := []string{"node-a", "node-b"}

	for _, nodes := range [][]string{nil, {"outside"}, {"node-a", "node-a"}, {"node-a", ""}} {
		d := validDraft()
		d.AllowedNodes = nodes
		derr := ValidateDraft(d, req, resolved, 0, testNow)
		requireDraftCode(t, derr, domain.CodeGoalDraftInvalid)
	}

	d := validDraft()
	d.AllowedNodes = []string{"node-b", "node-a"}
	if derr := ValidateDraft(d, req, resolved, 0, testNow); derr != nil {
		t.Fatalf("out-of-order unique subset error = %v, want nil", derr)
	}
}

func TestValidateDraftRootsSafetyAndExactRequestMatch(t *testing.T) {
	req := reqWithRoots()
	resolved := []string{"node-a"}

	safeProposed := func() RepoRoot {
		r := validRoot()
		r.RepoID = "repo-proposed"
		r.PathPrefix = "tools/cli"
		r.Purpose = "shared tooling"
		return r
	}

	// With no request roots, a safe proposal with exactly one primary is valid.
	d := validDraft()
	d.WorkspaceSpec.Roots = []RepoRoot{safeProposed()}
	if derr := ValidateDraft(d, validRequest(), resolved, 0, testNow); derr != nil {
		t.Fatalf("safe proposed root error = %v, want nil", derr)
	}

	unsafe := []struct {
		name   string
		mutate func(*RepoRoot)
	}{
		{"absolute", func(r *RepoRoot) { r.PathPrefix = "/abs/path" }},
		{"dotdot", func(r *RepoRoot) { r.PathPrefix = "src/../secret" }},
		{"empty_segment", func(r *RepoRoot) { r.PathPrefix = "src//app" }},
		{"dot_segment", func(r *RepoRoot) { r.PathPrefix = "src/./app" }},
		{"windows", func(r *RepoRoot) { r.PathPrefix = `src\app` }},
		{"empty_repo_id", func(r *RepoRoot) { r.RepoID = " " }},
		{"unknown_role", func(r *RepoRoot) { r.Role = "admin" }},
		{"no_primary", func(r *RepoRoot) { r.Role = "secondary" }},
	}
	for _, tc := range unsafe {
		t.Run(tc.name, func(t *testing.T) {
			r := safeProposed()
			tc.mutate(&r)
			d := validDraft()
			d.WorkspaceSpec.Roots = []RepoRoot{r}
			derr := ValidateDraft(d, validRequest(), resolved, 0, testNow)
			requireDraftCode(t, derr, domain.CodeGoalDraftInvalid)
		})
	}

	twoPrimary := validDraft()
	twoPrimary.WorkspaceSpec.Roots = []RepoRoot{validRoot(), safeProposed()}
	requireDraftCode(t, ValidateDraft(twoPrimary, validRequest(), resolved, 0, testNow), domain.CodeGoalDraftInvalid)

	// When request fixed roots, every field must match exactly, including purpose.
	for _, mutate := range []func(*RepoRoot){
		func(r *RepoRoot) { r.RepoID = "repo-b" },
		func(r *RepoRoot) { r.PathPrefix = "src/other" },
		func(r *RepoRoot) { r.BaseRef = "develop" },
		func(r *RepoRoot) { r.Role = "secondary" },
		func(r *RepoRoot) { r.Purpose = "different purpose" },
	} {
		r := validRoot()
		mutate(&r)
		d := validDraft()
		d.WorkspaceSpec.Roots = []RepoRoot{r}
		requireDraftCode(t, ValidateDraft(d, req, resolved, 0, testNow), domain.CodeGoalDraftInvalid)
	}

	// A subset of request roots with exactly one primary is allowed.
	secondary := validRoot()
	secondary.RepoID = "repo-b"
	secondary.PathPrefix = "src/other"
	secondary.Role = "secondary"
	secondary.Purpose = "secondary library"
	reqBoth := reqWithRoots()
	reqBoth.RepoRoots = append(reqBoth.RepoRoots, secondary)
	d = validDraft()
	d.WorkspaceSpec.Roots = []RepoRoot{validRoot(), secondary}
	if derr := ValidateDraft(d, reqBoth, resolved, 0, testNow); derr != nil {
		t.Fatalf("exact roots subset error = %v, want nil", derr)
	}
}

func TestValidateDraftAutonomyBudgetDeadlineStops(t *testing.T) {
	resolved := []string{"node-a"}

	// A narrower draft autonomy is allowed, a broader one is not.
	req := validRequest()
	req.AutonomyLevel = AutonomySuggest
	d := validDraft()
	d.AutonomyLevel = AutonomyConfirmExecute
	requireDraftCode(t, ValidateDraft(d, req, resolved, 0, testNow), domain.CodeGoalDraftInvalid)
	d.AutonomyLevel = AutonomySuggest
	if derr := ValidateDraft(d, req, resolved, 0, testNow); derr != nil {
		t.Fatalf("narrower autonomy error = %v, want nil", derr)
	}

	// Budget/deadline match request byte-for-byte when the request set them.
	req = validRequest()
	req.Budget = "2 hours"
	req.Deadline = testNow + 60_000
	for _, mutate := range []func(*Draft){
		func(d *Draft) { d.Budget = "3 hours" },
		func(d *Draft) { d.Deadline = testNow + 120_000 },
	} {
		d := validDraft()
		mutate(&d)
		requireDraftCode(t, ValidateDraft(d, req, resolved, 0, testNow), domain.CodeGoalDraftInvalid)
	}
	d.Budget = req.Budget
	d.Deadline = req.Deadline
	if derr := ValidateDraft(d, req, resolved, 0, testNow); derr != nil {
		t.Fatalf("matching budget/deadline error = %v, want nil", derr)
	}

	// When the request omits them, the draft may omit or propose a valid value.
	d = validDraft()
	if derr := ValidateDraft(d, validRequest(), resolved, 0, testNow); derr != nil {
		t.Fatalf("omitted budget/deadline error = %v, want nil", derr)
	}
	d.Budget = "4 hours"
	d.Deadline = testNow + 30_000
	if derr := ValidateDraft(d, validRequest(), resolved, 0, testNow); derr != nil {
		t.Fatalf("proposed budget/deadline error = %v, want nil", derr)
	}
	d.Deadline = testNow - 1
	requireDraftCode(t, ValidateDraft(d, validRequest(), resolved, 0, testNow), domain.CodeGoalDraftInvalid)

	// Stop conditions: at least one, unique after parse, within bounds.
	d = validDraft()
	d.StopConditions = nil
	requireDraftCode(t, ValidateDraft(d, validRequest(), resolved, 0, testNow), domain.CodeGoalDraftInvalid)
	d = validDraft()
	d.StopConditions = []string{strings.Repeat("s", 1001)}
	requireDraftCode(t, ValidateDraft(d, validRequest(), resolved, 0, testNow), domain.CodeGoalDraftInvalid)

	// Clarification limit bounds.
	d = validDraft()
	requireDraftCode(t, ValidateDraft(d, validRequest(), resolved, maxClarifications+1, testNow), domain.CodeGoalDraftInvalid)
}

func TestValidateDraftListBoundsAndConfirmationValues(t *testing.T) {
	resolved := []string{"node-a"}
	req := validRequest()
	req.StopConditions = []string{"request stop", "shared stop"}
	req.Budget = "request budget"
	req.Deadline = testNow + 60_000

	d := validDraft()
	d.StopConditions = []string{"shared stop", "draft stop"}
	d.Budget = "ignored draft budget"
	d.Deadline = testNow + 120_000
	d.AutonomyLevel = AutonomySuggest

	autonomy, budget, deadline, stops := ConfirmValues(req, &d)
	if autonomy != AutonomySuggest {
		t.Fatalf("autonomy = %q, want narrower suggest", autonomy)
	}
	if budget != req.Budget || deadline != req.Deadline {
		t.Fatalf("budget/deadline = %q/%d, want request-authoritative %q/%d", budget, deadline, req.Budget, req.Deadline)
	}
	wantStops := []string{"request stop", "shared stop", "draft stop"}
	if len(stops) != len(wantStops) {
		t.Fatalf("stops = %#v, want %#v", stops, wantStops)
	}
	for i := range wantStops {
		if stops[i] != wantStops[i] {
			t.Fatalf("stops = %#v, want %#v", stops, wantStops)
		}
	}

	// 33 acceptance criteria or milestones are rejected.
	d = validDraft()
	d.AcceptanceCriteria = make([]AcceptanceCriterion, 33)
	for i := range d.AcceptanceCriteria {
		d.AcceptanceCriteria[i].Text = "criterion"
	}
	requireDraftCode(t, ValidateDraft(d, validRequest(), resolved, 0, testNow), domain.CodeGoalDraftInvalid)

	d = validDraft()
	d.Milestones = make([]Milestone, 33)
	for i := range d.Milestones {
		d.Milestones[i].Text = "milestone"
	}
	requireDraftCode(t, ValidateDraft(d, validRequest(), resolved, 0, testNow), domain.CodeGoalDraftInvalid)
}

func usableAgent(name string) AgentProbe {
	driverID := adapter.DriverIDCodex
	if strings.EqualFold(name, adapter.NameFake) {
		driverID = adapter.DriverIDFake
	}
	return AgentProbe{
		Agent: name, DriverID: driverID, Installed: true, Available: true, Status: "available",
		Capabilities:   []string{domain.CommandTypeSessionStart, domain.CommandTypeSessionSend},
		Models:         []ModelLabel{{ID: "m-" + name, DisplayName: strings.ToUpper(name), IsDefault: true}},
		ModelSelection: "cli_default",
	}
}

func TestCandidateAgentUsableFilters(t *testing.T) {
	good := usableAgent("codex")
	if !CandidateAgentUsable(good) {
		t.Fatal("CandidateAgentUsable(usable codex) = false, want true")
	}

	cases := []struct {
		name   string
		mutate func(*AgentProbe)
	}{
		{"fake", func(a *AgentProbe) { a.Agent = "fake" }},
		{"blank_name", func(a *AgentProbe) { a.Agent = " " }},
		{"not_installed", func(a *AgentProbe) { a.Installed = false }},
		{"not_available", func(a *AgentProbe) { a.Available = false }},
		{"wrong_status", func(a *AgentProbe) { a.Status = "error" }},
		{"missing_start_capability", func(a *AgentProbe) { a.Capabilities = []string{domain.CommandTypeSessionSend} }},
		{"missing_prompt_capability", func(a *AgentProbe) { a.Capabilities = []string{domain.CommandTypeSessionStart} }},
		{"wrong_model_selection", func(a *AgentProbe) { a.ModelSelection = "interactive" }},
		{"no_default_model", func(a *AgentProbe) { a.Models = []ModelLabel{{ID: "m", DisplayName: "M"}} }},
		{"blank_default_model_id", func(a *AgentProbe) { a.Models = []ModelLabel{{ID: " ", DisplayName: "M", IsDefault: true}} }},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			a := usableAgent("codex")
			tc.mutate(&a)
			if CandidateAgentUsable(a) {
				t.Fatalf("CandidateAgentUsable(%s) = true, want false", tc.name)
			}
		})
	}
}

func TestSelectCandidateDeterministicOrderAndLabels(t *testing.T) {
	nodes := []string{"node-a", "node-b"}
	probes := []NodeAgentProbe{
		{NodeID: "node-b", Agents: []AgentProbe{usableAgent("zeta"), usableAgent("alpha")}},
		{NodeID: "node-a", Agents: []AgentProbe{usableAgent("beta"), usableAgent("gamma")}},
	}
	// Without a preference, earlier allowed node wins, then agent name.
	c := SelectCandidate(nodes, probes, "")
	if c == nil {
		t.Fatal("SelectCandidate() = nil, want beta on node-a")
	}
	if c.NodeID != "node-a" || c.Agent != "beta" {
		t.Fatalf("candidate = %#v, want node-a/beta", c)
	}
	if c.ModelLabel != "m-beta" || c.ModelName != "BETA" {
		t.Fatalf("model = %q/%q, want default id m-beta and display BETA", c.ModelLabel, c.ModelName)
	}

	// Preference outranks node order and is case-insensitive.
	c = SelectCandidate(nodes, probes, "ZETA")
	if c == nil || c.NodeID != "node-b" || c.Agent != "zeta" {
		t.Fatalf("preferred candidate = %#v, want node-b/zeta", c)
	}

	// An unavailable preference falls back to the normal order.
	c = SelectCandidate(nodes, probes, "missing")
	if c == nil || c.NodeID != "node-a" || c.Agent != "beta" {
		t.Fatalf("fallback candidate = %#v, want node-a/beta", c)
	}

	// Default model with the smallest ID wins for the same agent/node.
	multi := usableAgent("codex")
	multi.Models = []ModelLabel{
		{ID: "m-z", DisplayName: "Z", IsDefault: true},
		{ID: "m-a", DisplayName: "A", IsDefault: true},
		{ID: "m-nondefault", DisplayName: "N", IsDefault: false},
	}
	c = SelectCandidate([]string{"node-a"}, []NodeAgentProbe{{NodeID: "node-a", Agents: []AgentProbe{multi}}}, "")
	if c == nil || c.ModelLabel != "m-a" || c.ModelName != "A" {
		t.Fatalf("smallest default model candidate = %#v, want m-a/A", c)
	}
}

func TestSelectCandidateExcludesUnavailableSources(t *testing.T) {
	nodes := []string{"node-a", "node-b"}
	probes := []NodeAgentProbe{
		{NodeID: "node-a", Agents: []AgentProbe{usableAgent("fake"), func() AgentProbe {
			a := usableAgent("broken")
			a.Available = false
			return a
		}()}, Error: ""},
		{NodeID: "node-b", Agents: []AgentProbe{usableAgent("codex")}, Error: "probe failed"},
	}
	if c := SelectCandidate(nodes, probes, ""); c != nil {
		t.Fatalf("SelectCandidate() = %#v, want nil when all probes unusable", c)
	}

	// A node outside the allowed set is never selected.
	c := SelectCandidate([]string{"node-a"}, []NodeAgentProbe{{NodeID: "node-b", Agents: []AgentProbe{usableAgent("codex")}}}, "")
	if c != nil {
		t.Fatalf("SelectCandidate() = %#v, want nil for out-of-scope node", c)
	}
}

func TestDraftDigestDeterministicAndSensitive(t *testing.T) {
	d := validDraft()
	first := DraftDigest(d)
	if first != DraftDigest(validDraft()) {
		t.Fatal("DraftDigest is not deterministic for identical drafts")
	}

	mutations := []struct {
		name   string
		mutate func(*Draft)
	}{
		{"title", func(x *Draft) { x.Title = "different title" }},
		{"summary", func(x *Draft) { x.StructuredGoal.Summary = "different summary" }},
		{"constraint", func(x *Draft) { x.StructuredGoal.Constraints = []string{"different constraint"} }},
		{"acceptance", func(x *Draft) { x.AcceptanceCriteria[0].Text = "different criterion" }},
		{"milestone", func(x *Draft) { x.Milestones[0].Text = "different milestone" }},
		{"root", func(x *Draft) { x.WorkspaceSpec.Roots[0].BaseRef = "develop" }},
		{"allowed_node", func(x *Draft) { x.AllowedNodes = []string{"node-b"} }},
		{"autonomy", func(x *Draft) { x.AutonomyLevel = AutonomySuggest }},
		{"budget", func(x *Draft) { x.Budget = "1 hour" }},
		{"deadline", func(x *Draft) { x.Deadline = testNow + 1000 }},
		{"stop", func(x *Draft) { x.StopConditions = []string{"different stop"} }},
	}
	for _, tc := range mutations {
		t.Run(tc.name, func(t *testing.T) {
			changed := validDraft()
			tc.mutate(&changed)
			if DraftDigest(changed) == first {
				t.Fatalf("DraftDigest unchanged after %s mutation", tc.name)
			}
		})
	}

	// Clarification is not part of the confirmed draft digest.
	withClarification := validDraft()
	withClarification.ClarificationQuestion = "ignored"
	if DraftDigest(withClarification) != first {
		t.Fatal("DraftDigest must ignore the transient clarification_question")
	}

	// Parse output digest must match the published digest function.
	res, derr := ParseDraftOutput(draftJSON(t, validDraft()), reqWithRoots(), []string{"node-a"}, 0, testNow)
	if derr != nil {
		t.Fatalf("ParseDraftOutput() error = %v, want nil", derr)
	}
	if res.Digest != first {
		t.Fatalf("ParseDraftOutput digest = %q, want DraftDigest = %q", res.Digest, first)
	}
}

func TestIntakePromptContents(t *testing.T) {
	goal := Goal{
		RawGoal:              "  Keep my raw goal exactly! \n",
		ResolvedAllowedNodes: []string{"node-b", "node-a"},
		Clarifications: []Clarification{
			{Question: "Which repo?", Answer: "repo-a"},
			{Question: "Budget?", Answer: "4 hours"},
		},
		Request: GoalRequest{
			RepoRoots:      []RepoRoot{validRoot()},
			RepoRootsSet:   true,
			Budget:         "4 hours",
			Deadline:       testNow + 1000,
			StopConditions: []string{"stop on failure"},
		},
	}
	prompt := IntakePrompt(goal)

	if !strings.Contains(prompt, goal.RawGoal) {
		t.Fatal("IntakePrompt does not contain raw goal verbatim")
	}
	if !strings.Contains(prompt, "Q1: Which repo?\nA1: repo-a") || !strings.Contains(prompt, "Q2: Budget?\nA2: 4 hours") {
		t.Fatalf("IntakePrompt missing clarifications: %q", prompt)
	}
	for _, want := range []string{
		`["node-b","node-a"]`, `"repo_id":"repo-a"`, `"path_prefix":"src/app"`,
		"autonomy_level=confirm_execute", "budget=4 hours", "deadline=1700000001000",
		`["stop on failure"]`, "structured_goal", "acceptance_criteria", "workspace_spec",
		"clarification_question", "Return ONLY a single JSON object",
	} {
		if !strings.Contains(prompt, want) {
			t.Fatalf("IntakePrompt missing %q: %q", want, prompt)
		}
	}

	withoutRoots := IntakePrompt(Goal{RawGoal: "x"})
	if !strings.Contains(withoutRoots, "No repo_roots were fixed by the user") {
		t.Fatalf("IntakePrompt without roots missing guidance: %q", withoutRoots)
	}
}

func TestGoalTargetPromptContents(t *testing.T) {
	goal := Goal{RawGoal: "Build the feature"}
	ticket := &domain.TicketTargetShape{
		StructuredGoal: domain.StructuredGoal{Summary: "Ship feature"},
		AcceptanceCriteria: []domain.AcceptanceCriterion{
			{Text: "tests pass"},
		},
		Milestones: []domain.Milestone{{Text: "release"}},
		WorkspaceSpec: domain.WorkspaceSpec{Roots: []domain.WorkspaceRoot{{
			RepoID: "repo-a", PathPrefix: "src/app", BaseRef: "main", Role: "primary",
		}}},
		StopConditions: []string{"stop on failure"},
	}
	prompt := GoalTargetPrompt(goal, ticket)
	for _, want := range []string{
		"Build the feature", "Summary: Ship feature", "- tests pass", "- release",
		"- repo-a prefix=src/app base=main role=primary", "Stop conditions:", "- stop on failure",
	} {
		if !strings.Contains(prompt, want) {
			t.Fatalf("GoalTargetPrompt missing %q: %q", want, prompt)
		}
	}

	minimal := GoalTargetPrompt(goal, nil)
	if minimal != "You are working on the confirmed goal.\nRaw goal:\nBuild the feature\n" {
		t.Fatalf("GoalTargetPrompt(nil ticket) = %q", minimal)
	}
}
