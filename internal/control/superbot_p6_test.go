package control

import (
	"context"
	"encoding/json"
	"strings"
	"testing"
	"time"

	"github.com/lemonade-app/lemonade/internal/domain"
	"github.com/lemonade-app/lemonade/internal/superbot"
)

func p6StartEnvelopes(e *sbTestEnv) []domain.CommandEnvelope {
	e.fake.mu.Lock()
	defer e.fake.mu.Unlock()
	var out []domain.CommandEnvelope
	for _, env := range e.fake.submittedEnvelopes {
		if env.Type == domain.CommandTypeSessionStart {
			out = append(out, env)
		}
	}
	return out
}

func p6StartScenario(t *testing.T, env domain.CommandEnvelope) map[string]any {
	t.Helper()
	p, err := domain.DecodeSessionStartPayload(env.Payload)
	if err != nil {
		t.Fatal(err)
	}
	var sc map[string]any
	if err := json.Unmarshal(p.Scenario, &sc); err != nil {
		t.Fatal(err)
	}
	return sc
}

func TestSuperBotP6PendingConfirmationThenNodeConfirmed(t *testing.T) {
	e := newSBTestEnv(t)
	e.fake.mu.Lock()
	e.fake.startPending = true
	e.fake.draftAssistant = validDraftJSON([]string{e.nodeID})
	e.fake.mu.Unlock()

	res, err := e.submitCommand(t, "", domain.NewID("cmd"), superbot.CommandSubmitGoal, map[string]any{
		"raw_goal": "修复登录失败", "agent_preference": "codex",
	})
	if err != nil {
		t.Fatalf("submit: %v", err)
	}
	rec := e.waitGoal(t, res.GoalID, func(r *superbotGoalRecord) bool {
		return r.Goal.ExecutorSelection != nil && len(p6StartEnvelopes(e)) > 0
	})
	sel := rec.Goal.ExecutorSelection
	if rec.Goal.State == superbot.GoalStateActive || rec.Goal.SessionID != "" {
		t.Fatalf("marked running before node confirmation: %+v", rec.Goal)
	}
	if sel.ConfirmState != superbot.ConfirmStatePending || sel.ConfirmedByNode || sel.ConfirmedAt != 0 {
		t.Fatalf("unexpected pending selection: %+v", sel)
	}
	if sel.Source != superbot.SelectionSourceAuto || sel.Reason == "" || sel.MachineLabel == "" ||
		sel.DriverID == "" || sel.RequestedWorkspaceRef == "" || sel.ExpectedWorkspaceGeneration == 0 {
		t.Fatalf("missing authoritative selection fields: %+v", sel)
	}
	starts := p6StartEnvelopes(e)
	if len(starts) != 1 {
		t.Fatalf("start envelopes = %d, want 1", len(starts))
	}
	sc := p6StartScenario(t, starts[0])
	if sc["expected_workspace_generation"] == nil || sc["requested_workspace_ref"] != sel.RequestedWorkspaceRef {
		t.Fatalf("dispatch missing workspace fence: %v", sc)
	}

	// Node confirms the same command idempotently by replacing the cached ack
	// for the deterministic command id with the authoritative completed result.
	completed := &superbot.CommandAck{
		CommandID:     starts[0].CommandID,
		Status:        domain.CommandCompleted,
		Outcome:       domain.OutcomeCompleted,
		SessionID:     "ses_confirmed",
		IncarnationID: "inc_confirmed",
		ResultJSON:    []byte(`{"status":"completed","session_id":"ses_confirmed","incarnation_id":"inc_confirmed","state":"running","model_label":"model-a"}`),
	}
	e.fake.mu.Lock()
	e.fake.setResult(starts[0], completed)
	e.fake.sessions["ses_confirmed"] = &fakeSBSession{NodeID: e.nodeID, State: domain.IncarnationRunning, ModelLabel: "model-a", DraftMode: true}
	e.fake.snapSeq["ses_confirmed"] = 5
	e.fake.startPending = false
	e.fake.mu.Unlock()

	rec = e.waitGoal(t, res.GoalID, func(r *superbotGoalRecord) bool {
		return r.Goal.State == superbot.GoalStateAwaitingConfirmation
	})
	if !rec.Goal.ExecutorSelection.ConfirmedByNode || rec.Goal.ExecutorSelection.ConfirmedAt <= 0 ||
		rec.Goal.ExecutorSelection.ConfirmState != superbot.ConfirmStateConfirmed {
		t.Fatalf("draft selection not confirmed: %+v", rec.Goal.ExecutorSelection)
	}
	if _, err := e.submitCommand(t, res.GoalID, domain.NewID("cmd"), superbot.CommandConfirmGoal, map[string]any{
		"goal_id": res.GoalID, "draft_digest": rec.Goal.DraftDigest,
	}); err != nil {
		t.Fatalf("confirm: %v", err)
	}
	rec = e.waitGoal(t, res.GoalID, func(r *superbotGoalRecord) bool {
		return r.Goal.State == superbot.GoalStateActive && r.ProcessedPromptID != ""
	})
	if rec.Goal.ExecutorSelection.ConfirmState != superbot.ConfirmStateActive ||
		!rec.Goal.ExecutorSelection.ConfirmedByNode || rec.Goal.ExecutorSelection.ConfirmedAt <= 0 {
		t.Fatalf("active selection not confirmed: %+v", rec.Goal.ExecutorSelection)
	}
	starts = p6StartEnvelopes(e)
	if len(starts) != 2 || starts[1].CommandID == starts[0].CommandID {
		t.Fatalf("attempt start not dispatched once: %d", len(starts))
	}
	if sc := p6StartScenario(t, starts[1]); sc["expected_workspace_generation"] == nil || sc["requested_workspace_ref"] == nil {
		t.Fatalf("attempt start missing workspace fence: %v", sc)
	}
}

func TestSuperBotP6NodeRejectionDoesNotFallback(t *testing.T) {
	cases := []struct {
		code   string
		label  string
		state  string
		action string
	}{
		{domain.CodeModelNotAvailable, "所选模型已不可用", superbot.ConfirmStateUnavailable, "重新选择模型"},
		{domain.CodeExecutorUnavailable, "当前执行器不可用", superbot.ConfirmStateUnavailable, "检查后重试"},
		{domain.CodeUnsupportedCapability, "当前不支持该操作", superbot.ConfirmStateUnavailable, "返回"},
	}
	for _, tc := range cases {
		t.Run(tc.code, func(t *testing.T) {
			e := newSBTestEnv(t)
			e.fake.mu.Lock()
			e.fake.failStartCode = tc.code
			e.fake.probes = []superbot.NodeAgentProbe{{NodeID: e.nodeID, Agents: []superbot.AgentProbe{
				{Agent: "codex", DriverID: "codex-app-server", Installed: true, Available: true, Status: "available",
					Capabilities:   []string{domain.CommandTypeSessionStart, domain.CommandTypeSessionSend},
					Models:         []superbot.ModelLabel{{ID: "model-a", DisplayName: "Model A", IsDefault: true}},
					ModelSelection: "cli_default"},
				{Agent: "claude", DriverID: "claude-stream-json", Installed: true, Available: true, Status: "available",
					Capabilities:   []string{domain.CommandTypeSessionStart, domain.CommandTypeSessionSend},
					Models:         []superbot.ModelLabel{{ID: "model-b", DisplayName: "Model B", IsDefault: true}},
					ModelSelection: "cli_default"},
			}}}
			e.fake.mu.Unlock()

			res, err := e.submitCommand(t, "", domain.NewID("cmd"), superbot.CommandSubmitGoal, map[string]any{
				"raw_goal": "修复登录失败", "agent_preference": "codex",
			})
			if err != nil {
				t.Fatalf("submit: %v", err)
			}
			rec := e.waitGoal(t, res.GoalID, func(r *superbotGoalRecord) bool {
				return r.Goal.State == superbot.GoalStatePaused && r.Goal.ReasonCode == tc.code
			})
			sel := rec.Goal.ExecutorSelection
			if sel == nil || sel.ConfirmState != tc.state || sel.ConfirmedByNode ||
				sel.ConfirmFailureReason != tc.label || sel.ConfirmFailureCode != tc.code {
				t.Fatalf("confirm failure not recorded with stable text: %+v", sel)
			}
			if sel.Agent != "codex" || len(rec.Goal.ExecutorSelectionHistory) != 0 {
				t.Fatalf("silent fallback to another candidate: %+v", sel)
			}
			if starts := p6StartEnvelopes(e); len(starts) != 1 {
				t.Fatalf("start envelopes = %d, want 1", len(starts))
			}
			if na := superbot.NextActionForCode(tc.code); na.Label != tc.action {
				t.Fatalf("next action = %q, want %q", na.Label, tc.action)
			}
		})
	}
}

func TestSuperBotP6WorkspaceDriftPausesWithoutFallback(t *testing.T) {
	for _, code := range []string{domain.CodeWorkspaceDriftDetected, domain.CodeWorkspaceStale} {
		t.Run(code, func(t *testing.T) {
			e := newSBTestEnv(t)
			e.fake.mu.Lock()
			e.fake.failStartCode = code
			e.fake.probes = []superbot.NodeAgentProbe{{NodeID: e.nodeID, Agents: []superbot.AgentProbe{
				{Agent: "codex", DriverID: "codex-app-server", Installed: true, Available: true, Status: "available",
					Capabilities:   []string{domain.CommandTypeSessionStart, domain.CommandTypeSessionSend},
					Models:         []superbot.ModelLabel{{ID: "model-a", DisplayName: "Model A", IsDefault: true}},
					ModelSelection: "cli_default"},
				{Agent: "claude", DriverID: "claude-stream-json", Installed: true, Available: true, Status: "available",
					Capabilities:   []string{domain.CommandTypeSessionStart, domain.CommandTypeSessionSend},
					Models:         []superbot.ModelLabel{{ID: "model-b", DisplayName: "Model B", IsDefault: true}},
					ModelSelection: "cli_default"},
			}}}
			e.fake.mu.Unlock()

			res, err := e.submitCommand(t, "", domain.NewID("cmd"), superbot.CommandSubmitGoal, map[string]any{
				"raw_goal": "修复登录失败", "agent_preference": "codex",
			})
			if err != nil {
				t.Fatalf("submit: %v", err)
			}
			rec := e.waitGoal(t, res.GoalID, func(r *superbotGoalRecord) bool {
				return r.Goal.State == superbot.GoalStatePaused && r.Goal.ReasonCode == code
			})
			sel := rec.Goal.ExecutorSelection
			if sel == nil || sel.ConfirmState != superbot.ConfirmStatePaused || sel.CanChange() {
				t.Fatalf("drift did not lock selection: %+v", sel)
			}
			if sel.Agent != "codex" || len(rec.Goal.ExecutorSelectionHistory) != 0 {
				t.Fatalf("drift created a fallback selection: %+v", sel)
			}
			if !strings.Contains(sel.ConfirmFailureReason, "位置") || !strings.Contains(sel.ConfirmFailureReason, "暂停") {
				t.Fatalf("drift reason not user-facing: %q", sel.ConfirmFailureReason)
			}
			na := superbot.NextActionForCode(code)
			if na.Label != "重新确认位置 / 另开新会话" || !na.Enabled {
				t.Fatalf("drift next action wrong: %+v", na)
			}
			if starts := p6StartEnvelopes(e); len(starts) != 1 {
				t.Fatalf("start envelopes = %d, want 1", len(starts))
			}
			if e.fakeSessionCount() != 0 {
				t.Fatalf("drift created a session")
			}
		})
	}
}

func TestSuperBotP6LeaseConflictPausesNoFallback(t *testing.T) {
	e := newSBTestEnv(t)
	e.fake.mu.Lock()
	e.fake.draftAssistant = validDraftJSON([]string{e.nodeID})
	e.fake.leaseAcquireFailRepo = "repo1"
	e.fake.mu.Unlock()

	res, err := e.submitCommand(t, "", domain.NewID("cmd"), superbot.CommandSubmitGoal, map[string]any{
		"raw_goal": "修复登录失败", "agent_preference": "codex",
	})
	if err != nil {
		t.Fatalf("submit: %v", err)
	}
	draft := e.waitGoal(t, res.GoalID, func(r *superbotGoalRecord) bool {
		return r.Goal.State == superbot.GoalStateAwaitingConfirmation
	})
	if _, err := e.submitCommand(t, res.GoalID, domain.NewID("cmd"), superbot.CommandConfirmGoal, map[string]any{
		"goal_id": res.GoalID, "draft_digest": draft.Goal.DraftDigest,
	}); err != nil {
		t.Fatalf("confirm: %v", err)
	}
	rec := e.waitGoal(t, res.GoalID, func(r *superbotGoalRecord) bool {
		return r.Goal.State == superbot.GoalStatePaused && r.Goal.ReasonCode == domain.CodeLeaseConflict
	})
	sel := rec.Goal.ExecutorSelection
	if sel == nil || sel.ConfirmState != superbot.ConfirmStatePaused || len(rec.Goal.ExecutorSelectionHistory) != 0 || sel.Agent != "codex" {
		t.Fatalf("lease conflict did not pause without fallback: %+v", sel)
	}
	if sel.ConfirmFailureReason != "工作区正被占用" {
		t.Fatalf("lease conflict reason not user text: %q", sel.ConfirmFailureReason)
	}
	starts := p6StartEnvelopes(e)
	if len(starts) != 2 {
		t.Fatalf("start envelopes = %d, want 2 (draft + one attempt)", len(starts))
	}
}

func TestSuperBotP6RepeatedDispatchSingleSelection(t *testing.T) {
	e := newSBTestEnv(t)
	rec := e.startGoalToActive(t)
	before := e.fakeSubmitted()
	version := rec.Goal.ExecutorSelection.Version
	for i := 0; i < 3; i++ {
		if _, err := e.svc.stepGoal(context.Background(), rec.Goal.GoalID); err != nil {
			t.Fatalf("repeat step: %v", err)
		}
		again, err := e.svc.stepGoal(context.Background(), rec.Goal.GoalID)
		if err != nil || again {
			t.Fatalf("repeat step returned again=%v err=%v", again, err)
		}
	}
	after := e.waitGoal(t, rec.Goal.GoalID, func(r *superbotGoalRecord) bool { return true })
	if after.Goal.ExecutorSelection.Version != version || len(after.Goal.ExecutorSelectionHistory) != 0 {
		t.Fatalf("repeat dispatch created a selection: %+v", after.Goal.ExecutorSelection)
	}
	if got := e.fakeSubmitted(); len(got) != len(before) {
		t.Fatalf("repeat dispatch submitted %d extra commands", len(got)-len(before))
	}
}

func TestSuperBotP6ReadViewTrimsInternalFields(t *testing.T) {
	e := newSBTestEnv(t)
	rec := e.startGoalToActive(t)
	issued, exp := e.window(5 * time.Minute)
	rr := specDeviceReadReq(t, e, e.owner, superbot.ReadKindGoal, rec.Goal.GoalID, issued, exp)
	raw, err := e.svc.ReadSuperBot(context.Background(), SuperBotReadRequest{Request: rr})
	if err != nil {
		t.Fatalf("read: %v", err)
	}
	var parsed map[string]any
	if err := json.Unmarshal(raw, &parsed); err != nil {
		t.Fatal(err)
	}
	selection, _ := parsed["executor_selection"].(map[string]any)
	if selection == nil {
		t.Fatalf("missing executor selection: %s", raw)
	}
	for _, banned := range []string{
		"node_id", "driver_id", "selection_key", "reason_code",
		"expected_workspace_generation", "requested_workspace_ref", "confirm_failure_code",
	} {
		if _, ok := selection[banned]; ok {
			t.Fatalf("signed read leaked selection field %q: %s", banned, raw)
		}
	}
	if _, ok := parsed["selected_node_id"]; ok {
		t.Fatalf("signed read leaked selected_node_id: %s", raw)
	}
	var view struct {
		ExecutorSelection struct {
			Version         uint64 `json:"version"`
			ConfirmState    string `json:"confirm_state"`
			ConfirmedByNode bool   `json:"confirmed_by_node"`
			MachineLabel    string `json:"machine_label"`
			Reason          string `json:"reason"`
			Source          string `json:"source"`
		} `json:"executor_selection"`
	}
	if err := json.Unmarshal(raw, &view); err != nil {
		t.Fatal(err)
	}
	if view.ExecutorSelection.Version == 0 || view.ExecutorSelection.ConfirmState != superbot.ConfirmStateActive ||
		!view.ExecutorSelection.ConfirmedByNode || view.ExecutorSelection.MachineLabel == "" ||
		view.ExecutorSelection.Reason == "" || view.ExecutorSelection.Source != superbot.SelectionSourceAuto {
		t.Fatalf("safe selection view incomplete: %+v", view.ExecutorSelection)
	}
}
