package superbot

import (
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"strings"
	"testing"

	"github.com/lemonade-app/lemonade/internal/domain"
)

var newReasonCodes = []string{
	"goal_draft_changed",
	"no_available_agent_model",
	"superbot_executor_unavailable",
	"superbot_timeout",
	"agent_approval_required",
	"goal_draft_invalid",
	"goal_clarification_required",
	"model_label_mismatch",
	"session_replace_failed",
	"superbot_interrupted",
}

var sharedReasonCodes = []string{
	"invalid_signature", "space_mismatch", "membership_revoked", "membership_not_active",
	"insufficient_role", "node_out_of_scope", "invalid_payload", "command_id_conflict",
	"command_expired", "request_expired", "invalid_state", "not_found",
	"offline_write_paused", "agent_unavailable", "agent_protocol_error",
	"unsupported_capability", "path_unavailable", "node_revoked", "credential_expired",
	"authorization_unavailable", "lease_conflict", "lease_not_active", "stale_lease",
	"invalid_base_ref", "unsafe_workspace_path", "worktree_conflict", "dirty_workspace",
	"checkpoint_limit",
}

func TestEveryReasonCodeHasLabelMeaningAndNextAction(t *testing.T) {
	seen := map[string]bool{}
	for _, code := range append(append([]string{}, newReasonCodes...), sharedReasonCodes...) {
		t.Run(code, func(t *testing.T) {
			if seen[code] {
				t.Fatalf("duplicate test code %q", code)
			}
			seen[code] = true
			rt := ReasonTextFor(code)
			if rt.Value != code {
				t.Fatalf("Value = %q, want %q", rt.Value, code)
			}
			if strings.TrimSpace(rt.Label) == "" {
				t.Fatal("Label is blank")
			}
			if strings.TrimSpace(rt.Description) == "" {
				t.Fatal("Description is blank")
			}
			if strings.TrimSpace(rt.Icon) == "" {
				t.Fatal("Icon is blank")
			}
			if strings.TrimSpace(rt.Status) == "" {
				t.Fatal("Status is blank")
			}
			if rt.NextAction.ID == "" || rt.NextAction.Kind == "" || strings.TrimSpace(rt.NextAction.Label) == "" {
				t.Fatalf("NextAction incomplete: %#v", rt.NextAction)
			}
			if !rt.NextAction.Enabled {
				t.Fatal("NextAction must be enabled")
			}
			if na := NextActionForCode(code); na != rt.NextAction {
				t.Fatalf("NextActionForCode = %#v, want %#v", na, rt.NextAction)
			}
		})
	}
}

func TestReasonTextForUnknownFallsBack(t *testing.T) {
	rt := ReasonTextFor("never_seen_code")
	if rt.Value != "unknown" || rt.Label != UnknownStatus || rt.Status != StatusNeutral || rt.Icon != "help-circle" {
		t.Fatalf("ReasonTextFor(unknown) = %#v", rt)
	}
	if rt.Description == "" || rt.NextAction.ID == "" || rt.NextAction.Kind == "" || !rt.NextAction.Enabled {
		t.Fatalf("unknown reason missing generic description/action: %#v", rt)
	}
	if reasonVocab["never_seen_code"].Value != "" {
		t.Fatal("unknown reason unexpectedly present in dictionary")
	}

	state := StateTextFor("mystery")
	if state.Value != "unknown" || state.Label != UnknownStatus || state.Status != StatusNeutral {
		t.Fatalf("StateTextFor(unknown) = %#v", state)
	}
}

func TestStateTextForAllStates(t *testing.T) {
	states := []struct {
		value  string
		label  string
		icon   string
		status string
	}{
		{GoalStateDrafting, "正在整理目标", "sparkles", StatusPending},
		{GoalStateAwaitingConfirmation, "等待确认草案", "check-circle", StatusPending},
		{GoalStateStarting, "正在启动", "rocket", StatusPending},
		{GoalStateActive, "进行中", "play-circle", StatusActive},
		{GoalStatePaused, "已暂停", "pause-circle", StatusPaused},
	}
	for _, want := range states {
		got := StateTextFor(want.value)
		if got.Value != want.value || got.Label != want.label || got.Icon != want.icon || got.Status != want.status {
			t.Fatalf("StateTextFor(%q) = %#v, want %#v", want.value, got, want)
		}
		if got.Meaning == "" {
			t.Fatalf("StateTextFor(%q) has blank meaning", want.value)
		}
	}
}

func TestReminderLabelsCategoriesAndUnknown(t *testing.T) {
	reminders := []struct {
		kind     string
		label    string
		icon     string
		status   string
		category string
	}{
		{ReminderDraftReady, "草案已就绪", "file-check", StatusPending, "progress"},
		{ReminderGoalPaused, "目标已暂停", "pause-circle", StatusPaused, "reminder"},
		{ReminderTicketCreated, "目标已创建", "clipboard-check", StatusPending, "progress"},
		{ReminderSessionStarted, "会话已启动", "play-circle", StatusActive, "progress"},
		{ReminderApprovalRequired, "需要处理审批", "shield-alert", StatusPaused, "reminder"},
		{ReminderSessionReplaced, "会话已替换", "repeat", StatusActive, "progress"},
		{ReminderReplaceFailed, "替换会话失败", "repeat", StatusError, "reminder"},
	}
	for _, want := range reminders {
		got := ReminderTextFor(want.kind)
		if got.Value != want.kind || got.Label != want.label || got.Icon != want.icon || got.Status != want.status {
			t.Fatalf("ReminderTextFor(%q) = %#v, want %#v", want.kind, got, want)
		}
		if cat := ReminderCategory(want.kind); cat != want.category {
			t.Fatalf("ReminderCategory(%q) = %q, want %q", want.kind, cat, want.category)
		}
	}
	unknown := ReminderTextFor("unknown-kind")
	if unknown.Value != "unknown" || unknown.Label != UnknownStatus || unknown.Status != StatusNeutral {
		t.Fatalf("ReminderTextFor(unknown) = %#v", unknown)
	}
	if cat := ReminderCategory("unknown-kind"); cat != "reminder" {
		t.Fatalf("ReminderCategory(unknown) = %q, want reminder", cat)
	}
}

func TestMessageEventIDFormula(t *testing.T) {
	cases := []struct {
		goalID, kind, reason string
		seq                  int64
	}{
		{"g1", ReminderGoalPaused, "goal_draft_invalid", 7},
		{"g1", ReminderGoalPaused, "goal_draft_invalid", 8},
		{"g1", ReminderGoalPaused, "superbot_timeout", 7},
		{"g2", ReminderGoalPaused, "goal_draft_invalid", 7},
		{"g1", ReminderTicketCreated, "", 7},
		{"g1", ReminderReplaceFailed, "session_replace_failed", -1},
		{"g1", ReminderDraftReady, "", 0},
	}
	seen := map[string]bool{}
	for _, tc := range cases {
		got := MessageEventID(tc.goalID, tc.kind, tc.reason, tc.seq)
		sum := sha256.Sum256([]byte(fmt.Sprintf("%s|%s|%s|%d", tc.goalID, tc.kind, tc.reason, tc.seq)))
		want := "evt_" + hex.EncodeToString(sum[:])[:24]
		if got != want {
			t.Fatalf("MessageEventID(%q,%q,%q,%d) = %q, want %q", tc.goalID, tc.kind, tc.reason, tc.seq, got, want)
		}
		if seen[got] {
			t.Fatalf("duplicate event ID %q for %#v", got, tc)
		}
		seen[got] = true
		if MessageEventID(tc.goalID, tc.kind, tc.reason, tc.seq) != got {
			t.Fatal("MessageEventID is not deterministic")
		}
	}
}

func TestViewForFillsAllFields(t *testing.T) {
	goal := Goal{
		State: GoalStateActive, ReasonCode: "no_available_agent_model",
		GoalID: "g1", RawGoal: "keep me",
	}
	msgs := []Message{
		{EventID: "e1", ReminderKind: ReminderDraftReady, Seq: 1, ObjectLabel: "Draft"},
		{EventID: "e2", ReminderKind: ReminderApprovalRequired, Seq: 2, ObjectLabel: "Approval"},
	}
	view := ViewFor(goal, msgs)

	st := StateTextFor(goal.State)
	rt := ReasonTextFor(goal.ReasonCode)
	if view.Goal.GoalID != "g1" || view.RawGoal != "keep me" {
		t.Fatalf("embedded Goal not preserved: %#v", view.Goal)
	}
	if view.StateLabel != st.Label || view.StateIcon != st.Icon || view.StateStatus != st.Status {
		t.Fatalf("state fields = %q/%q/%q", view.StateLabel, view.StateIcon, view.StateStatus)
	}
	if view.ReasonLabel != rt.Label || view.ReasonMeaning != rt.Description || view.ReasonIcon != rt.Icon || view.ReasonStatus != rt.Status {
		t.Fatalf("reason fields = %#v", view)
	}
	if view.NextAction == nil || *view.NextAction != rt.NextAction {
		t.Fatalf("NextAction = %#v, want reason action %#v", view.NextAction, rt.NextAction)
	}
	if view.ReminderCount != len(msgs) || len(view.Messages) != len(msgs) {
		t.Fatalf("reminders = %d/%d, want %d", view.ReminderCount, len(view.Messages), len(msgs))
	}
	for i, mv := range view.Messages {
		mt := ReminderTextFor(msgs[i].ReminderKind)
		if mv.Message != msgs[i] || mv.ReminderLabel != mt.Label || mv.Icon != mt.Icon || mv.Status != mt.Status {
			t.Fatalf("message view[%d] = %#v", i, mv)
		}
	}
}

func TestViewForStateNextActions(t *testing.T) {
	cases := []struct {
		state string
		want  *NextAction
	}{
		{GoalStateAwaitingConfirmation, &NextAction{ID: "confirm_draft", Kind: "confirm_draft", Label: "确认草案", Enabled: true}},
		{GoalStateDrafting, &NextAction{ID: "wait", Kind: "wait", Label: "等待整理完成", Enabled: false}},
		{GoalStateStarting, &NextAction{ID: "wait", Kind: "wait", Label: "正在启动", Enabled: false}},
		{GoalStateActive, &NextAction{ID: "open_session", Kind: "open_session", Label: "查看会话进展", Enabled: true}},
		{GoalStatePaused, nil},
	}
	for _, tc := range cases {
		view := ViewFor(Goal{State: tc.state}, nil)
		if tc.want == nil {
			if view.NextAction != nil {
				t.Fatalf("NextAction for %q = %#v, want nil", tc.state, view.NextAction)
			}
			continue
		}
		if view.NextAction == nil || *view.NextAction != *tc.want {
			t.Fatalf("NextAction for %q = %#v, want %#v", tc.state, view.NextAction, tc.want)
		}
	}
}

func TestDictionaryCompleteness(t *testing.T) {
	d := Dictionary()
	states, ok := d["states"].(map[string]StateText)
	if !ok || len(states) != 5 {
		t.Fatalf("dictionary states = %#v, want 5 states", d["states"])
	}
	for _, s := range []string{GoalStateDrafting, GoalStateAwaitingConfirmation, GoalStateStarting, GoalStateActive, GoalStatePaused} {
		if _, ok := states[s]; !ok {
			t.Fatalf("dictionary missing state %q", s)
		}
	}
	reasons, ok := d["reasons"].(map[string]ReasonText)
	if !ok {
		t.Fatalf("dictionary reasons = %#v", d["reasons"])
	}
	for _, code := range append(append([]string{}, newReasonCodes...), sharedReasonCodes...) {
		if _, ok := reasons[code]; !ok {
			t.Fatalf("dictionary missing reason %q", code)
		}
	}
	reminders, ok := d["reminders"].(map[string]ReminderText)
	if !ok || len(reminders) != 7 {
		t.Fatalf("dictionary reminders = %#v, want 7", d["reminders"])
	}
	if d["unknown_label"] != UnknownStatus {
		t.Fatalf("unknown_label = %v, want %q", d["unknown_label"], UnknownStatus)
	}
	actions, ok := d["next_actions"].(map[string]NextAction)
	if !ok || actions["retry"] != (NextAction{ID: "retry", Kind: "retry", Label: "重试", Enabled: true}) {
		t.Fatalf("next_actions = %#v", d["next_actions"])
	}
}

func TestSuperBotDomainCodesHaveVocabulary(t *testing.T) {
	// Codes returned by the pure domain package must be renderable by clients.
	for _, code := range []string{domain.CodeInvalidPayload, domain.CodeGoalDraftInvalid, domain.CodeGoalClarificationRequired} {
		rt := ReasonTextFor(code)
		if rt.Label == UnknownStatus || rt.NextAction.ID == "" {
			t.Fatalf("domain code %q has no vocabulary: %#v", code, rt)
		}
	}
}
