package superbot

import (
	"encoding/json"
	"strings"
	"testing"

	"github.com/lemonade-app/lemonade/internal/domain"
)

func requireInvalidPayload(t *testing.T, err error) {
	t.Helper()
	if err == nil {
		t.Fatal("error = nil, want invalid_payload")
	}
	if derr, ok := domain.AsError(err); !ok || derr.Code != domain.CodeInvalidPayload {
		t.Fatalf("error = %v, want invalid_payload domain error", err)
	}
}

func TestGoalRequestUnmarshalStrict(t *testing.T) {
	valid := `{"raw_goal":"build it"}`
	var got GoalRequest
	if err := json.Unmarshal([]byte(valid), &got); err != nil {
		t.Fatalf("valid request error = %v, want nil", err)
	}
	if got.RawGoal != "build it" {
		t.Fatalf("RawGoal = %q", got.RawGoal)
	}

	for _, raw := range []string{
		`{"raw_goal":"x","unknown":1}`,
		`{"raw_goal":"x","api_key":"secret"}`,
		`{"raw_goal":"x","repo_roots":null}`,
		`{"raw_goal":"x","repo_roots":{}}`,
		`{"raw_goal":"x","repo_roots":[{"repo_id":"repo1","extra":1}]}`,
	} {
		var r GoalRequest
		requireInvalidPayload(t, json.Unmarshal([]byte(raw), &r))
	}

	// Trailing JSON is rejected by UnmarshalJSON, but the raw syntax error
	// escapes instead of the documented invalid_payload domain error.
	var r GoalRequest
	if err := json.Unmarshal([]byte(`{"raw_goal":"x"} {"raw_goal":"y"}`), &r); err == nil {
		t.Fatal("json.Unmarshal with trailing object error = nil, want rejection")
	}
}

func TestGoalRequestUnmarshalResetsStaleReceiverState(t *testing.T) {
	r := GoalRequest{
		RawGoal: "old", Title: "old-title", AllowedNodes: []string{"node-old"},
		RepoRoots: []RepoRoot{{RepoID: "old-repo"}}, RepoRootsSet: true,
		AgentPreference: "claude", Budget: "small", Deadline: 123,
		StopConditions: []string{"old-stop"}, AutonomyLevel: AutonomySuggest,
	}
	if err := json.Unmarshal([]byte(`{"raw_goal":"new"}`), &r); err != nil {
		t.Fatalf("Unmarshal error = %v", err)
	}
	if r.RawGoal != "new" || r.RepoRootsSet || r.RepoRoots != nil || len(r.AllowedNodes) != 0 ||
		r.Title != "" || r.AgentPreference != "" || r.Budget != "" || r.Deadline != 0 ||
		len(r.StopConditions) != 0 || r.AutonomyLevel != "" {
		t.Fatalf("stale receiver state retained: %#v", r)
	}
	if err := json.Unmarshal([]byte(`{"raw_goal":"new2","repo_roots":[{"repo_id":"repo2","path_prefix":"src","base_ref":"main","role":"primary","purpose":"edit"}]}`), &r); err != nil {
		t.Fatalf("Unmarshal roots error = %v", err)
	}
	if err := json.Unmarshal([]byte(`{"raw_goal":"new3"}`), &r); err != nil {
		t.Fatalf("Unmarshal omitted roots error = %v", err)
	}
	if r.RepoRootsSet || r.RepoRoots != nil {
		t.Fatalf("stale repo roots retained: %#v", r)
	}
}

func TestGoalRequestMarshalPreservesExplicitEmptyRepoRoots(t *testing.T) {
	r := GoalRequest{RawGoal: "x", RepoRootsSet: true, RepoRoots: nil}
	raw, err := json.Marshal(r)
	if err != nil {
		t.Fatalf("Marshal error = %v", err)
	}
	var obj map[string]json.RawMessage
	if err := json.Unmarshal(raw, &obj); err != nil {
		t.Fatalf("Unmarshal error = %v", err)
	}
	roots, ok := obj["repo_roots"]
	if !ok || string(roots) != "[]" {
		t.Fatalf("repo_roots = %s (present=%v), want explicit []", roots, ok)
	}

	// Omitted repo_roots must not appear in JSON.
	raw, err = json.Marshal(GoalRequest{RawGoal: "x"})
	if err != nil {
		t.Fatalf("Marshal error = %v", err)
	}
	obj = map[string]json.RawMessage{}
	if err := json.Unmarshal(raw, &obj); err != nil {
		t.Fatalf("Unmarshal error = %v", err)
	}
	if _, ok := obj["repo_roots"]; ok {
		t.Fatalf("omitted repo_roots present in %s", raw)
	}
}

func TestParseRequestAndDecodeSubmitPayload(t *testing.T) {
	direct := []byte(`{"raw_goal":"x","allowed_nodes":["node-a","node-b"]}`)
	wrapped := []byte(`{"request":{"raw_goal":"x","allowed_nodes":["node-a","node-b"]}}`)
	for _, decode := range []struct {
		name string
		fn   func([]byte) (GoalRequest, error)
	}{
		{"ParseRequest", ParseRequest},
		{"DecodeSubmitPayload", DecodeSubmitPayload},
	} {
		for _, raw := range [][]byte{direct, wrapped} {
			got, err := decode.fn(raw)
			if err != nil {
				t.Fatalf("%s(%s) error = %v, want nil", decode.name, raw, err)
			}
			if got.RawGoal != "x" || len(got.AllowedNodes) != 2 || got.AllowedNodes[0] != "node-a" {
				t.Fatalf("%s(%s) = %#v", decode.name, raw, got)
			}
		}
	}

	bad := [][]byte{
		[]byte(`{"raw_goal":"x","unknown":1}`),
		[]byte(`{"raw_goal":"x","api_key":"secret"}`),
		[]byte(`{"raw_goal":"x","raw_goal":"y"}`),
		[]byte(`{"request":{"raw_goal":"x"},"extra":1}`),
		[]byte(`{"raw_goal":"x"} {"raw_goal":"y"}`),
		[]byte(``),
	}
	for _, raw := range bad {
		_, err := ParseRequest(raw)
		requireInvalidPayload(t, err)
		_, err = DecodeSubmitPayload(raw)
		requireInvalidPayload(t, err)
	}
}

func TestDecodeSubmitPayloadDuplicateWrapperKey(t *testing.T) {
	for _, raw := range [][]byte{
		[]byte(`{"request":{"raw_goal":"x"},"request":{"raw_goal":"y"}}`),
		[]byte(`{"request":{"request":{"raw_goal":"x"}}}`),
	} {
		_, err := ParseRequest(raw)
		requireInvalidPayload(t, err)
		_, err = DecodeSubmitPayload(raw)
		requireInvalidPayload(t, err)
	}
	var r GoalRequest
	for _, raw := range []string{
		`{"raw_goal":"x","raw_goal":"y"}`,
		`{"raw_goal":"x","unknown":1}`,
		`{"raw_goal":"x","api_key":"secret"}`,
	} {
		err := json.Unmarshal([]byte(raw), &r)
		if err == nil {
			t.Fatalf("json.Unmarshal(%s) error = nil, want invalid_payload", raw)
		}
		de, ok := domain.AsError(err)
		if !ok || de.Code != domain.CodeInvalidPayload {
			t.Fatalf("json.Unmarshal(%s) err = %v, want invalid_payload", raw, err)
		}
	}
	for _, raw := range []string{`{"raw_goal":"x"} {"raw_goal":"y"}`, `{bad`} {
		if err := json.Unmarshal([]byte(raw), &r); err == nil {
			t.Fatalf("json.Unmarshal(%s) error = nil, want error", raw)
		}
	}
}

func TestDecodeCommandPayloads(t *testing.T) {
	confirm, err := DecodeConfirmPayload([]byte(`{"goal_id":"g1","draft_digest":"abc"}`))
	if err != nil || confirm.GoalID != "g1" || confirm.DraftDigest != "abc" {
		t.Fatalf("DecodeConfirmPayload = %#v, %v", confirm, err)
	}
	for _, raw := range []string{
		`{"goal_id":"g1"}`,
		`{"draft_digest":"abc"}`,
		`{"goal_id":"g1","draft_digest":"abc","extra":1}`,
		`{"goal_id":"g1","api_key":"x","draft_digest":"abc"}`,
		`{"goal_id":"g1","draft_digest":"abc","draft_digest":"def"}`,
	} {
		_, err := DecodeConfirmPayload([]byte(raw))
		requireInvalidPayload(t, err)
	}

	retry, err := DecodeRetryPayload([]byte(`{"goal_id":"g1"}`))
	if err != nil || retry.GoalID != "g1" || retry.AnswerSet {
		t.Fatalf("DecodeRetryPayload without answer = %#v, %v", retry, err)
	}
	retry, err = DecodeRetryPayload([]byte(`{"goal_id":"g1","clarification_answer":"repo-a"}`))
	if err != nil || !retry.AnswerSet || retry.ClarificationAnswer != "repo-a" {
		t.Fatalf("DecodeRetryPayload with answer = %#v, %v", retry, err)
	}
	for _, raw := range []string{
		`{"clarification_answer":"x"}`,
		`{"goal_id":"g1","unknown":1}`,
		`{"goal_id":"g1","api_key":"x"}`,
	} {
		_, err := DecodeRetryPayload([]byte(raw))
		requireInvalidPayload(t, err)
	}

	replace, err := DecodeReplacePayload([]byte(`{"goal_id":"g1","from_session_id":"s1"}`))
	if err != nil || replace.GoalID != "g1" || replace.FromSessionID != "s1" {
		t.Fatalf("DecodeReplacePayload = %#v, %v", replace, err)
	}
	for _, raw := range []string{
		`{"goal_id":"g1"}`,
		`{"from_session_id":"s1"}`,
		`{"goal_id":"g1","from_session_id":"s1","reason_code":"x"}`,
	} {
		_, err := DecodeReplacePayload([]byte(raw))
		requireInvalidPayload(t, err)
	}
}

func TestCommandTypesAndAliases(t *testing.T) {
	canonical := []string{CommandSubmitGoal, CommandConfirmGoal, CommandRetryGoal, CommandReplace}
	aliases := []string{"goal.submit", "goal.confirm", "goal.retry", "session.replace"}
	for i, c := range canonical {
		if !IsCommandType(c) {
			t.Fatalf("IsCommandType(%q) = false, want true", c)
		}
		if !IsCommandType(aliases[i]) {
			t.Fatalf("IsCommandType(%q) = false, want true", aliases[i])
		}
		if got := CanonicalCommandType(aliases[i]); got != c {
			t.Fatalf("CanonicalCommandType(%q) = %q, want %q", aliases[i], got, c)
		}
		if got := CanonicalCommandType(c); got != c {
			t.Fatalf("CanonicalCommandType(%q) = %q, want unchanged", c, got)
		}
	}
	for _, bad := range []string{"", "goal.delete", "superbot.goal.ghost", "session.replace.everything"} {
		if IsCommandType(bad) {
			t.Fatalf("IsCommandType(%q) = true, want false", bad)
		}
	}
}

func TestDeterministicCommandIDs(t *testing.T) {
	cases := []struct {
		name string
		got  string
		want string
	}{
		{"draft", DraftCommandID("g1", 2, "prompt"), "sbot:g1:draft:2:prompt"},
		{"draft_zero", DraftCommandID("g1", 0, "start"), "sbot:g1:draft:0:start"},
		{"attempt", AttemptCommandID("g1", "a1", 3, "lease:2"), "sbot:g1:a1:g3:lease:2"},
		{"attempt_negative_generation", AttemptCommandID("g1", "a1", -1, "stop"), "sbot:g1:a1:g-1:stop"},
		{"replace", ReplaceCommandID("g1", 4, "stop-old"), "sbot:g1:replace:4:stop-old"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if tc.got != tc.want {
				t.Fatalf("command ID = %q, want %q", tc.got, tc.want)
			}
		})
	}
	if DraftCommandID("g1", 2, "prompt") != DraftCommandID("g1", 2, "prompt") {
		t.Fatal("DraftCommandID is not deterministic")
	}
}

func TestCommandAckTerminalAndSucceeded(t *testing.T) {
	for _, status := range []string{domain.CommandCompleted, domain.CommandFailed, domain.CommandRejected, domain.CommandInterrupted} {
		if !(CommandAck{Status: status}).Terminal() {
			t.Fatalf("Terminal(%q) = false, want true", status)
		}
	}
	for _, status := range []string{"", domain.CommandAccepted, "pending"} {
		if (CommandAck{Status: status}).Terminal() {
			t.Fatalf("Terminal(%q) = true, want false", status)
		}
	}
	if !(CommandAck{Status: domain.CommandCompleted}).Succeeded() {
		t.Fatal("Succeeded(completed) = false")
	}
	if (CommandAck{Status: domain.CommandAccepted}).Succeeded() {
		t.Fatal("Succeeded(accepted) = true, want false")
	}
}

func TestPushProjectionWhitelist(t *testing.T) {
	msg := Message{
		EventID: "evt_1", EventType: EventTypeMessage, GoalID: "secret-goal", TicketID: "secret-ticket",
		Category: "progress", ReminderKind: ReminderDraftReady, Seq: 3, EmissionKey: "secret-key",
		ObjectKind: "goal", ObjectLabel: "Checkout project", StateHint: "ready",
		NextAction: "confirm", ReasonCode: "secret-reason", EvidenceRef: "secret-evidence",
		SpaceLabel: "Space A", OccurredAt: testNow, CreatedAt: testNow,
	}
	p := msg.PushProjection()
	raw, err := json.Marshal(p)
	if err != nil {
		t.Fatalf("Marshal projection error = %v", err)
	}
	var fields map[string]any
	if err := json.Unmarshal(raw, &fields); err != nil {
		t.Fatalf("Unmarshal projection error = %v", err)
	}
	wantFields := []string{"event_id", "event_type", "space_label", "object_kind", "object_label", "occurred_at", "state_hint", "next_action"}
	if len(fields) != len(wantFields) {
		t.Fatalf("projection fields = %#v, want exactly %v", fields, wantFields)
	}
	for _, f := range wantFields {
		if _, ok := fields[f]; !ok {
			t.Fatalf("projection missing %q: %s", f, raw)
		}
	}
	for _, f := range []string{"goal_id", "ticket_id", "reason_code", "evidence_ref", "clarifications", "emission_key"} {
		if strings.Contains(string(raw), `"`+f+`"`) {
			t.Fatalf("projection leaks %q: %s", f, raw)
		}
	}
	if p.EventID != msg.EventID || p.EventType != msg.EventType || p.SpaceLabel != msg.SpaceLabel ||
		p.ObjectKind != msg.ObjectKind || p.ObjectLabel != msg.ObjectLabel || p.OccurredAt != msg.OccurredAt ||
		p.StateHint != msg.StateHint || p.NextAction != msg.NextAction {
		t.Fatalf("projection = %#v, want copied whitelist fields", p)
	}
}
