package control

import (
	"context"
	"crypto/ed25519"
	"database/sql"
	"encoding/json"
	"strings"
	"testing"
	"time"

	"github.com/lemonade-app/lemonade/internal/domain"
	"github.com/lemonade-app/lemonade/internal/superbot"
)

func specEnvelope(t *testing.T, e *sbTestEnv, signer *testDevice, cmdID, cmdType string, payload any, issued, exp int64) domain.CommandEnvelope {
	t.Helper()
	raw, err := json.Marshal(payload)
	if err != nil {
		t.Fatalf("spec marshal: %v", err)
	}
	env := domain.CommandEnvelope{
		SchemaVersion: 1, SpaceID: e.spaceID, CommandID: cmdID, Type: cmdType,
		Actor:    domain.CommandActor{Kind: "device", ID: signer.id, DeviceID: signer.id},
		IssuedAt: issued, ExpiresAt: exp, Payload: raw, PayloadHash: domain.SHA256(raw), SignerID: signer.id,
	}
	if err := domain.SignCommandEnvelope(ed25519.PrivateKey(signer.edPriv), &env); err != nil {
		t.Fatalf("spec sign: %v", err)
	}
	return env
}

func specSubmitPayload() map[string]any {
	return map[string]any{"raw_goal": "修复登录失败", "agent_preference": "codex"}
}

func specSubmitGoal(t *testing.T, e *sbTestEnv) *superbot.CommandResult {
	t.Helper()
	issued, exp := e.window(5 * time.Minute)
	env := specEnvelope(t, e, e.owner, domain.NewID("cmd"), superbot.CommandSubmitGoal, specSubmitPayload(), issued, exp)
	res, err := e.svc.SubmitSuperBotCommand(context.Background(), SuperBotCommandRequest{Envelope: env})
	if err != nil {
		t.Fatalf("spec submit: %v", err)
	}
	return res
}

func specWaitTerminal(t *testing.T, e *sbTestEnv, goalID, reason string) *superbotGoalRecord {
	t.Helper()
	return e.waitGoal(t, goalID, func(r *superbotGoalRecord) bool {
		if r.Goal.State == superbot.GoalStateAwaitingConfirmation || r.Goal.State == superbot.GoalStateActive {
			return true
		}
		if r.Goal.State != superbot.GoalStatePaused || r.Goal.ReasonCode == "" {
			return false
		}
		return reason == "" || r.Goal.ReasonCode == reason || r.Goal.ReasonCode == domain.CodeGoalDraftInvalid
	})
}

func specDraftToAwaiting(t *testing.T, e *sbTestEnv) (*superbot.CommandResult, *superbotGoalRecord) {
	t.Helper()
	e.fake.mu.Lock()
	e.fake.draftAssistant = validDraftJSON([]string{e.nodeID})
	e.fake.mu.Unlock()
	res := specSubmitGoal(t, e)
	rec := specWaitTerminal(t, e, res.GoalID, "")
	return res, rec
}

func specActionCount(t *testing.T, e *sbTestEnv, goalID string) int {
	t.Helper()
	var n int
	if err := e.svc.db.WithReadTx(context.Background(), func(tx *sql.Tx) error {
		return tx.QueryRowContext(context.Background(), `SELECT COUNT(*) FROM superbot_actions WHERE goal_id=?`, goalID).Scan(&n)
	}); err != nil {
		t.Fatalf("spec action count: %v", err)
	}
	return n
}

func specAuditCount(t *testing.T, e *sbTestEnv, action, reason string) int {
	t.Helper()
	q := `SELECT COUNT(*) FROM audit_log WHERE action=?`
	args := []any{action}
	if reason != "" {
		q += ` AND reason_code=?`
		args = append(args, reason)
	}
	var n int
	if err := e.svc.db.WithReadTx(context.Background(), func(tx *sql.Tx) error {
		return tx.QueryRowContext(context.Background(), q, args...).Scan(&n)
	}); err != nil {
		t.Fatalf("spec audit count: %v", err)
	}
	return n
}

func TestSuperBotSpecAuthorizationAndOfflineWrites(t *testing.T) {
	cases := []struct {
		name string
		run  func(t *testing.T, e *sbTestEnv, issued, exp int64) domain.CommandEnvelope
		code string
	}{
		{name: "viewer", code: domain.CodeInsufficientRole, run: func(t *testing.T, e *sbTestEnv, issued, exp int64) domain.CommandEnvelope {
			viewer, _ := e.addMember(e.owner, e.spaceID, string(domain.RoleViewer), domain.NodeScope{All: true})
			return specEnvelope(t, e, viewer, domain.NewID("cmd"), superbot.CommandSubmitGoal, specSubmitPayload(), issued, exp)
		}},
		{name: "revoked", code: domain.CodeMembershipRevoked, run: func(t *testing.T, e *sbTestEnv, issued, exp int64) domain.CommandEnvelope {
			member, _ := e.addMember(e.owner, e.spaceID, string(domain.RoleCollaborator), domain.NodeScope{All: true})
			if _, err := e.svc.RevokeDevice(context.Background(), e.revokeDeviceReq(e.owner, e.spaceID, domain.NewID("op"), member.id)); err != nil {
				t.Fatalf("revoke: %v", err)
			}
			return specEnvelope(t, e, member, domain.NewID("cmd"), superbot.CommandSubmitGoal, specSubmitPayload(), issued, exp)
		}},
		{name: "out_of_scope", code: domain.CodeNodeOutOfScope, run: func(t *testing.T, e *sbTestEnv, issued, exp int64) domain.CommandEnvelope {
			member, _ := e.addMember(e.owner, e.spaceID, string(domain.RoleCollaborator), domain.NodeScope{})
			if _, err := e.svc.UpdateDeviceAuthorization(context.Background(), e.updateAuthReq(e.owner, e.spaceID, domain.NewID("op"), member.id, string(domain.RoleCollaborator), domain.NodeScope{})); err != nil {
				t.Fatalf("scope update: %v", err)
			}
			return specEnvelope(t, e, member, domain.NewID("cmd"), superbot.CommandSubmitGoal, map[string]any{
				"raw_goal": "修复登录失败", "agent_preference": "codex", "allowed_nodes": []string{e.nodeID},
			}, issued, exp)
		}},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			e := newSBTestEnv(t)
			issued, exp := e.window(5 * time.Minute)
			env := tc.run(t, e, issued, exp)
			_, err := e.svc.SubmitSuperBotCommand(context.Background(), SuperBotCommandRequest{Envelope: env})
			requireCode(t, err, tc.code)
			if got := e.countRows("superbot_goals"); got != 0 {
				t.Fatalf("goals=%d want 0", got)
			}
			if got := specAuditCount(t, e, superbot.CommandSubmitGoal, tc.code); got != 1 {
				t.Fatalf("audit=%d want 1", got)
			}
		})
	}

	t.Run("tampered_signature", func(t *testing.T) {
		e := newSBTestEnv(t)
		issued, exp := e.window(5 * time.Minute)
		env := specEnvelope(t, e, e.owner, domain.NewID("cmd"), superbot.CommandSubmitGoal, specSubmitPayload(), issued, exp)
		env.Signature[0] ^= 0x01
		_, err := e.svc.SubmitSuperBotCommand(context.Background(), SuperBotCommandRequest{Envelope: env})
		requireCode(t, err, domain.CodeInvalidSignature)
		if got := specAuditCount(t, e, superbot.CommandSubmitGoal, domain.CodeInvalidSignature); got != 1 {
			t.Fatalf("audit=%d want 1", got)
		}
	})

	t.Run("expired", func(t *testing.T) {
		e := newSBTestEnv(t)
		issued, exp := e.window(5 * time.Minute)
		env := specEnvelope(t, e, e.owner, domain.NewID("cmd"), superbot.CommandSubmitGoal, specSubmitPayload(), issued, exp)
		e.clock.Advance(6 * time.Minute)
		_, err := e.svc.SubmitSuperBotCommand(context.Background(), SuperBotCommandRequest{Envelope: env})
		requireCode(t, err, domain.CodeCommandExpired)
		if got := specAuditCount(t, e, superbot.CommandSubmitGoal, domain.CodeCommandExpired); got != 1 {
			t.Fatalf("audit=%d want 1", got)
		}
	})

	t.Run("offline", func(t *testing.T) {
		e := newSBTestEnv(t)
		res, rec := specDraftToAwaiting(t, e)
		if rec.Goal.State != superbot.GoalStateAwaitingConfirmation {
			t.Fatalf("draft state=%s reason=%s", rec.Goal.State, rec.Goal.ReasonCode)
		}
		before, err := e.svc.loadGoal(res.GoalID)
		if err != nil {
			t.Fatal(err)
		}
		e.svc.SetOfflineGatewayForTest(func() bool { return true })
		issued, exp := e.window(5 * time.Minute)
		env := specEnvelope(t, e, e.owner, domain.NewID("cmd"), superbot.CommandSubmitGoal, specSubmitPayload(), issued, exp)
		_, err = e.svc.SubmitSuperBotCommand(context.Background(), SuperBotCommandRequest{Envelope: env})
		requireCode(t, err, domain.CodeOfflineWritePaused)
		after, err := e.svc.loadGoal(res.GoalID)
		if err != nil {
			t.Fatal(err)
		}
		if after.Goal.Version != before.Goal.Version || after.Goal.State != before.Goal.State || e.countRows("superbot_goals") != 1 {
			t.Fatalf("offline mutated goals: before=%+v after=%+v", before.Goal, after.Goal)
		}
	})
}

func TestSuperBotSpecSubmitEnvelopeIdempotencyAndConflict(t *testing.T) {
	e := newSBTestEnv(t)
	e.fake.draftAssistant = validDraftJSON([]string{e.nodeID})
	issued, exp := e.window(5 * time.Minute)
	cmdID := domain.NewID("cmd")
	payload := specSubmitPayload()
	env := specEnvelope(t, e, e.owner, cmdID, superbot.CommandSubmitGoal, payload, issued, exp)
	first, err := e.svc.SubmitSuperBotCommand(context.Background(), SuperBotCommandRequest{Envelope: env})
	if err != nil {
		t.Fatal(err)
	}
	rec := specWaitTerminal(t, e, first.GoalID, "")
	actionsBefore, goalsBefore := specActionCount(t, e, first.GoalID), e.countRows("superbot_goals")

	again, err := e.svc.SubmitSuperBotCommand(context.Background(), SuperBotCommandRequest{Envelope: env})
	if err != nil || again.GoalID != first.GoalID || again.State != first.State || !again.Replayed {
		t.Fatalf("replay=%+v err=%v first=%+v", again, err, first)
	}
	if specActionCount(t, e, first.GoalID) != actionsBefore || e.countRows("superbot_goals") != goalsBefore {
		t.Fatal("replay created state")
	}
	after, _ := e.svc.loadGoal(first.GoalID)
	if after.Goal.Version != rec.Goal.Version || after.Goal.DraftRunSeq != rec.Goal.DraftRunSeq {
		t.Fatalf("replay changed goal: %+v", after.Goal)
	}

	mutations := map[string]domain.CommandEnvelope{}
	for name, mutate := range map[string]func(*domain.CommandEnvelope){
		"payload": func(x *domain.CommandEnvelope) {
			x.Payload = []byte(`{"raw_goal":"不同目标"}`)
			x.PayloadHash = domain.SHA256(x.Payload)
			_ = domain.SignCommandEnvelope(ed25519.PrivateKey(e.owner.edPriv), x)
		},
		"issued_at": func(x *domain.CommandEnvelope) {
			x.IssuedAt++
			_ = domain.SignCommandEnvelope(ed25519.PrivateKey(e.owner.edPriv), x)
		},
		"expires_at": func(x *domain.CommandEnvelope) {
			x.ExpiresAt++
			_ = domain.SignCommandEnvelope(ed25519.PrivateKey(e.owner.edPriv), x)
		},
		"actor": func(x *domain.CommandEnvelope) {
			x.Actor.ID = "dev_other"
			x.Actor.DeviceID = x.Actor.ID
			_ = domain.SignCommandEnvelope(ed25519.PrivateKey(e.owner.edPriv), x)
		},
		"signature": func(x *domain.CommandEnvelope) { x.Signature[0] ^= 0x01 },
	} {
		changed := env
		changed.Signature = append([]byte(nil), env.Signature...)
		mutate(&changed)
		mutations[name] = changed
	}
	for name, changed := range mutations {
		t.Run(name, func(t *testing.T) {
			_, err := e.svc.SubmitSuperBotCommand(context.Background(), SuperBotCommandRequest{Envelope: changed})
			requireCode(t, err, domain.CodeCommandIDConflict)
		})
	}
}

func specDeviceReadReq(t *testing.T, e *sbTestEnv, dev *testDevice, kind, targetID string, issued, exp int64) domain.ReadRequest {
	t.Helper()
	rr := domain.ReadRequest{
		SchemaVersion: 1, SpaceID: e.spaceID, RequestID: domain.NewID("read"), SignerKind: domain.SignerKindDevice,
		SignerID: dev.id, TargetService: domain.TargetServiceControl, RequestKind: kind, TargetID: targetID,
		IssuedAt: issued, ExpiresAt: exp,
	}
	if err := domain.SignReadRequest(dev.edPriv, &rr); err != nil {
		t.Fatalf("spec sign read: %v", err)
	}
	return rr
}

func TestSuperBotSpecSignedReadValidationAndClarifications(t *testing.T) {
	e := newSBTestEnv(t)
	e.fake.draftAssistant = `{"clarification_question":"需要哪个仓库？"}`
	specNode := newTestDevice(t, "spec-node")
	e.registerNode(e.owner, e.spaceID, specNode, "spec-node")
	issued, exp := e.window(5 * time.Minute)
	env := specEnvelope(t, e, e.owner, domain.NewID("cmd"), superbot.CommandSubmitGoal, map[string]any{
		"raw_goal": "修复登录失败", "agent_preference": "codex", "allowed_nodes": []string{e.nodeID, specNode.id},
	}, issued, exp)
	res, err := e.svc.SubmitSuperBotCommand(context.Background(), SuperBotCommandRequest{Envelope: env})
	if err != nil {
		t.Fatalf("spec submit: %v", err)
	}
	rec := e.waitGoal(t, res.GoalID, func(r *superbotGoalRecord) bool {
		return r.Goal.State == superbot.GoalStatePaused && r.Goal.ReasonCode == domain.CodeGoalClarificationRequired
	})
	goodTime, goodExp := e.window(5 * time.Minute)

	good := specDeviceReadReq(t, e, e.owner, superbot.ReadKindGoal, res.GoalID, goodTime, goodExp)
	raw, err := e.svc.ReadSuperBot(context.Background(), SuperBotReadRequest{Request: good})
	if err != nil {
		t.Fatalf("read: %v", err)
	}
	var view superbot.GoalView
	if err := json.Unmarshal(raw, &view); err != nil {
		t.Fatal(err)
	}
	if len(view.Clarifications) != 1 || view.Clarifications[0].Question != rec.Goal.Clarifications[0].Question {
		t.Fatalf("clarifications=%+v", view.Clarifications)
	}

	nodeRead := e.readReqWithTimes(e.spaceID, specNode, superbot.ReadKindGoal, issued, exp)
	nodeRead.TargetID = res.GoalID
	nodeRead.Signature = append([]byte(nil), nodeRead.Signature...)
	nodeRead.Signature[0] ^= 0x01
	_, err = e.svc.ReadSuperBot(context.Background(), SuperBotReadRequest{Request: nodeRead})
	requireCode(t, err, domain.CodeInvalidSignature)

	tampered := good
	tampered.TargetID = domain.NewID("goal")
	_, err = e.svc.ReadSuperBot(context.Background(), SuperBotReadRequest{Request: tampered})
	requireCode(t, err, domain.CodeInvalidSignature)

	emptyScope, _ := e.addMember(e.owner, e.spaceID, string(domain.RoleCollaborator), domain.NodeScope{All: true})
	if _, err := e.svc.UpdateDeviceAuthorization(context.Background(), e.updateAuthReq(e.owner, e.spaceID, domain.NewID("op"), emptyScope.id, string(domain.RoleCollaborator), domain.NodeScope{})); err != nil {
		t.Fatalf("scope update: %v", err)
	}
	_, err = e.svc.ReadSuperBot(context.Background(), SuperBotReadRequest{Request: specDeviceReadReq(t, e, emptyScope, superbot.ReadKindGoal, res.GoalID, goodTime, goodExp)})
	requireCode(t, err, domain.CodeNodeOutOfScope)

	viewer, _ := e.addMember(e.owner, e.spaceID, string(domain.RoleViewer), domain.NodeScope{All: true})
	if _, err := e.svc.ReadSuperBot(context.Background(), SuperBotReadRequest{Request: specDeviceReadReq(t, e, viewer, superbot.ReadKindGoal, res.GoalID, goodTime, goodExp)}); err != nil {
		t.Fatalf("viewer read: %v", err)
	}
	if _, err := e.svc.ReadSuperBot(context.Background(), SuperBotReadRequest{Request: specDeviceReadReq(t, e, e.owner, superbot.ReadKindGoal, "goal_missing", goodTime, goodExp)}); codeOf(t, err) != domain.CodeNotFound {
		t.Fatalf("missing read=%v", err)
	}

	e.clock.Advance(6 * time.Minute)
	_, err = e.svc.ReadSuperBot(context.Background(), SuperBotReadRequest{Request: good})
	requireCode(t, err, domain.CodeRequestExpired)
	if specAuditCount(t, e, "read_superbot", "") == 0 {
		t.Fatal("expected denial audits")
	}
}

func specPrepCount(e *sbTestEnv) int {
	e.fake.mu.Lock()
	defer e.fake.mu.Unlock()
	return len(e.fake.prepInputs)
}

func TestSuperBotSpecPreflightDoesNotPrepareForInvalidCommands(t *testing.T) {
	t.Run("confirm", func(t *testing.T) {
		e := newSBTestEnv(t)
		_, rec := specDraftToAwaiting(t, e)
		prepBefore := specPrepCount(e)
		if rec.Goal.State != superbot.GoalStateAwaitingConfirmation {
			t.Fatalf("draft state=%s reason=%s", rec.Goal.State, rec.Goal.ReasonCode)
		}
		issued, exp := e.window(5 * time.Minute)
		env := specEnvelope(t, e, e.owner, domain.NewID("cmd"), superbot.CommandConfirmGoal, map[string]any{
			"goal_id": rec.Goal.GoalID, "draft_digest": "bad-digest",
		}, issued, exp)
		_, err := e.svc.SubmitSuperBotCommand(context.Background(), SuperBotCommandRequest{Envelope: env})
		requireCode(t, err, domain.CodeGoalDraftChanged)
		if specPrepCount(e) != prepBefore || rec.Goal.State != superbot.GoalStateAwaitingConfirmation {
			t.Fatalf("confirm preflight prepared %d commands state=%s", specPrepCount(e)-prepBefore, rec.Goal.State)
		}
	})
	t.Run("expired_confirm", func(t *testing.T) {
		e := newSBTestEnv(t)
		_, rec := specDraftToAwaiting(t, e)
		prepBefore := specPrepCount(e)
		issued, exp := e.window(5 * time.Minute)
		env := specEnvelope(t, e, e.owner, domain.NewID("cmd"), superbot.CommandConfirmGoal, map[string]any{
			"goal_id": rec.Goal.GoalID, "draft_digest": rec.Goal.DraftDigest,
		}, issued, exp)
		e.clock.Advance(6 * time.Minute)
		_, err := e.svc.SubmitSuperBotCommand(context.Background(), SuperBotCommandRequest{Envelope: env})
		requireCode(t, err, domain.CodeCommandExpired)
		if specPrepCount(e) != prepBefore {
			t.Fatalf("expired confirm prepared %d commands", specPrepCount(e)-prepBefore)
		}
	})
	t.Run("replace", func(t *testing.T) {
		e := newSBTestEnv(t)
		rec := e.startGoalToActive(t)
		prepBefore := specPrepCount(e)
		issued, exp := e.window(5 * time.Minute)
		env := specEnvelope(t, e, e.owner, domain.NewID("cmd"), superbot.CommandReplace, map[string]any{
			"goal_id": rec.Goal.GoalID, "from_session_id": "ses_wrong",
		}, issued, exp)
		_, err := e.svc.SubmitSuperBotCommand(context.Background(), SuperBotCommandRequest{Envelope: env})
		requireCode(t, err, domain.CodeInvalidState)
		if specPrepCount(e) != prepBefore {
			t.Fatalf("invalid replace prepared %d extra commands", specPrepCount(e)-prepBefore)
		}
	})
	t.Run("retry", func(t *testing.T) {
		e := newSBTestEnv(t)
		issued, exp := e.window(5 * time.Minute)
		env := specEnvelope(t, e, e.owner, domain.NewID("cmd"), superbot.CommandRetryGoal, map[string]any{"goal_id": "goal_missing"}, issued, exp)
		_, err := e.svc.SubmitSuperBotCommand(context.Background(), SuperBotCommandRequest{Envelope: env})
		requireCode(t, err, domain.CodeNotFound)
		if specPrepCount(e) != 0 {
			t.Fatalf("invalid retry prepared %d commands", specPrepCount(e))
		}
	})
}

func specSubmitWithPayload(t *testing.T, e *sbTestEnv, payload map[string]any) *superbot.CommandResult {
	t.Helper()
	issued, exp := e.window(5 * time.Minute)
	env := specEnvelope(t, e, e.owner, domain.NewID("cmd"), superbot.CommandSubmitGoal, payload, issued, exp)
	res, err := e.svc.SubmitSuperBotCommand(context.Background(), SuperBotCommandRequest{Envelope: env})
	if err != nil {
		t.Fatalf("spec submit: %v", err)
	}
	return res
}

func specConfirmGoal(t *testing.T, e *sbTestEnv, goalID, digest string) {
	t.Helper()
	issued, exp := e.window(5 * time.Minute)
	env := specEnvelope(t, e, e.owner, domain.NewID("cmd"), superbot.CommandConfirmGoal, map[string]any{
		"goal_id": goalID, "draft_digest": digest,
	}, issued, exp)
	if _, err := e.svc.SubmitSuperBotCommand(context.Background(), SuperBotCommandRequest{Envelope: env}); err != nil {
		t.Fatalf("spec confirm: %v", err)
	}
}

func specGoalMessages(t *testing.T, e *sbTestEnv, goalID string) []superbot.Message {
	t.Helper()
	var msgs []superbot.Message
	if err := e.svc.db.WithReadTx(context.Background(), func(tx *sql.Tx) error {
		var err error
		msgs, err = loadMessagesTX(context.Background(), tx, goalID)
		return err
	}); err != nil {
		t.Fatalf("spec load messages: %v", err)
	}
	return msgs
}

func specActionByKind(t *testing.T, e *sbTestEnv, goalID, kind string) *superbotActionRecord {
	t.Helper()
	acts, err := e.svc.listActions(goalID, 0)
	if err != nil {
		t.Fatalf("spec list actions: %v", err)
	}
	for _, act := range acts {
		if act.Kind == kind {
			return act
		}
	}
	return nil
}

func specAssertNoSentinel(t *testing.T, sentinel string, blobs ...[]byte) {
	t.Helper()
	for i, b := range blobs {
		if strings.Contains(string(b), sentinel) {
			t.Fatalf("blob %d contains secret sentinel %q", i, sentinel)
		}
	}
}

func TestSuperBotSpecDraftSelectionAndPause(t *testing.T) {
	t.Run("no_available_agent_model", func(t *testing.T) {
		e := newSBTestEnv(t)
		e.fake.mu.Lock()
		e.fake.probes = []superbot.NodeAgentProbe{{NodeID: e.nodeID, Agents: []superbot.AgentProbe{{
			Agent: "fake", Installed: true, Available: true, Status: "available",
			Capabilities:   []string{domain.CommandTypeSessionStart, domain.CommandTypeSessionSend, domain.CommandTypeSessionStop},
			Models:         []superbot.ModelLabel{{ID: "model-a", DisplayName: "Model A", IsDefault: true}},
			ModelSelection: "cli_default",
		}}}}
		e.fake.mu.Unlock()
		res := specSubmitGoal(t, e)
		rec := e.waitGoal(t, res.GoalID, func(r *superbotGoalRecord) bool {
			return r.Goal.State == superbot.GoalStatePaused && r.Goal.ReasonCode == domain.CodeNoAvailableAgentModel
		})
		if rec.Goal.Draft != nil || rec.Goal.TicketID != "" || rec.Goal.AttemptID != "" || rec.Goal.SessionID != "" ||
			e.countRows("delivery_tickets") != 0 || e.countRows("delivery_attempts") != 0 || specActionCount(t, e, res.GoalID) != 0 {
			t.Fatalf("paused goal created side effects: %+v", rec.Goal)
		}
	})

	t.Run("fake_and_unusable_agents_excluded", func(t *testing.T) {
		e := newSBTestEnv(t)
		e.fake.mu.Lock()
		e.fake.probes = []superbot.NodeAgentProbe{{NodeID: e.nodeID, Agents: []superbot.AgentProbe{
			{Agent: "fake", Installed: true, Available: true, Status: "available", Capabilities: []string{
				domain.CommandTypeSessionStart, domain.CommandTypeSessionSend, domain.CommandTypeSessionStop,
			}, Models: []superbot.ModelLabel{{ID: "m-fake", DisplayName: "Fake", IsDefault: true}}, ModelSelection: "cli_default"},
			{Agent: "codex", Installed: true, Available: false, Status: "available", Capabilities: []string{
				domain.CommandTypeSessionStart, domain.CommandTypeSessionSend, domain.CommandTypeSessionStop,
			}, Models: []superbot.ModelLabel{{ID: "m-off", DisplayName: "Off", IsDefault: true}}, ModelSelection: "cli_default"},
		}}}
		e.fake.mu.Unlock()
		res := specSubmitGoal(t, e)
		e.waitGoal(t, res.GoalID, func(r *superbotGoalRecord) bool {
			return r.Goal.State == superbot.GoalStatePaused && r.Goal.ReasonCode == domain.CodeNoAvailableAgentModel
		})
	})

	t.Run("model_label_mismatch_draft_start", func(t *testing.T) {
		e := newSBTestEnv(t)
		e.fake.draftAssistant = validDraftJSON([]string{e.nodeID})
		e.fake.mu.Lock()
		e.fake.startLabelOverride = "model-wrong"
		e.fake.mu.Unlock()
		res := specSubmitGoal(t, e)
		rec := e.waitGoal(t, res.GoalID, func(r *superbotGoalRecord) bool {
			return r.Goal.State == superbot.GoalStatePaused && r.Goal.ReasonCode == domain.CodeModelLabelMismatch
		})
		if rec.Goal.SelectedModelLabel != "model-a" || rec.Goal.Draft != nil {
			t.Fatalf("mismatch goal=%+v", rec.Goal)
		}
	})

	t.Run("invalid_and_mixed_draft", func(t *testing.T) {
		assistants := map[string]struct {
			assistant string
			reason    string
		}{
			"invalid_json":   {assistant: `{"title":`, reason: domain.CodeGoalDraftInvalid},
			"mixed_response": {assistant: `{"clarification_question":"哪个仓库？","title":"x"}`, reason: domain.CodeGoalDraftInvalid},
		}
		for name, tc := range assistants {
			t.Run(name, func(t *testing.T) {
				e := newSBTestEnv(t)
				e.fake.draftAssistant = tc.assistant
				res := specSubmitGoal(t, e)
				rec := e.waitGoal(t, res.GoalID, func(r *superbotGoalRecord) bool {
					return r.Goal.State == superbot.GoalStatePaused && r.Goal.ReasonCode == tc.reason
				})
				if rec.Goal.Draft != nil {
					t.Fatalf("invalid draft persisted: %+v", rec.Goal.Draft)
				}
			})
		}
	})

	t.Run("draft_scenario_shape_and_stopped_session_cleanup", func(t *testing.T) {
		e := newSBTestEnv(t)
		res, rec := specDraftToAwaiting(t, e)
		e.fake.mu.Lock()
		var sc map[string]any
		for _, sess := range e.fake.sessions {
			if sess.DraftMode {
				sc = sess.Scenario
			}
		}
		e.fake.mu.Unlock()
		if sc == nil {
			t.Fatal("draft session missing")
		}
		lw, ok := sc["lemonade_workspace"].(map[string]any)
		if !ok || lw["mode"] != "draft" || sc["approval_policy"] != "on-request" || sc["sandbox"] != "read-only" {
			t.Fatalf("draft scenario=%v", sc)
		}
		scenarioJSON, err := json.Marshal(sc)
		if err != nil {
			t.Fatal(err)
		}
		specAssertNoSentinel(t, "cwd", scenarioJSON)
		if stop := specActionByKind(t, e, res.GoalID, "draft_stop"); stop == nil || stop.Result == nil || stop.Result.SessionID == "" {
			t.Fatalf("draft stop action=%+v", stop)
		}
		if rec.Goal.State != superbot.GoalStateAwaitingConfirmation {
			t.Fatalf("draft state=%s", rec.Goal.State)
		}
	})
}

func TestSuperBotSpecConfirmStartupAndPrompt(t *testing.T) {
	t.Run("confirm_digest_mismatch_and_invalid_state", func(t *testing.T) {
		goalMissing := newSBTestEnv(t)
		issued, exp := goalMissing.window(5 * time.Minute)
		env := specEnvelope(t, goalMissing, goalMissing.owner, domain.NewID("cmd"), superbot.CommandConfirmGoal, map[string]any{
			"goal_id": "goal_missing", "draft_digest": "x",
		}, issued, exp)
		_, err := goalMissing.svc.SubmitSuperBotCommand(context.Background(), SuperBotCommandRequest{Envelope: env})
		requireCode(t, err, domain.CodeNotFound)

		e := newSBTestEnv(t)
		res, rec := specDraftToAwaiting(t, e)
		issued, exp = e.window(5 * time.Minute)
		bad := specEnvelope(t, e, e.owner, domain.NewID("cmd"), superbot.CommandConfirmGoal, map[string]any{
			"goal_id": res.GoalID, "draft_digest": "bad",
		}, issued, exp)
		_, err = e.svc.SubmitSuperBotCommand(context.Background(), SuperBotCommandRequest{Envelope: bad})
		requireCode(t, err, domain.CodeGoalDraftChanged)
		e.waitGoal(t, res.GoalID, func(r *superbotGoalRecord) bool { return r.Goal.State == superbot.GoalStateAwaitingConfirmation })
		if specActionByKind(t, e, res.GoalID, "resolve") != nil {
			t.Fatal("digest mismatch prepared startup actions")
		}
		_ = rec
	})

	t.Run("ticket_fields_queued_before_lease_active", func(t *testing.T) {
		e := newSBTestEnv(t)
		res, rec := specDraftToAwaiting(t, e)
		issued, exp := e.window(5 * time.Minute)
		env := specEnvelope(t, e, e.owner, domain.NewID("cmd"), superbot.CommandConfirmGoal, map[string]any{
			"goal_id": res.GoalID, "draft_digest": rec.Goal.DraftDigest,
		}, issued, exp)
		confirm, err := e.svc.SubmitSuperBotCommand(context.Background(), SuperBotCommandRequest{Envelope: env})
		if err != nil {
			t.Fatalf("confirm: %v", err)
		}
		var ticket *domain.TicketTargetShape
		var attempt *domain.AttemptShape
		if err := e.svc.db.WithReadTx(context.Background(), func(tx *sql.Tx) error {
			var e1 error
			ticket, e1 = loadTicketTX(context.Background(), tx, confirm.TicketID)
			if e1 != nil {
				return e1
			}
			attempt, e1 = loadAttemptTX(context.Background(), tx, confirm.AttemptID)
			return e1
		}); err != nil {
			t.Fatalf("load: %v", err)
		}
		if ticket == nil || ticket.RawGoal != "修复登录失败" || ticket.Creator != "superbot" || ticket.Owner != e.owner.id ||
			ticket.AgentPreference != "codex" || len(ticket.AllowedNodes) != 1 || ticket.AllowedNodes[0] != e.nodeID ||
			len(ticket.Participants) != 2 || ticket.Participants[0] != e.owner.id || ticket.Participants[1] != "superbot" {
			t.Fatalf("ticket=%+v", ticket)
		}
		if attempt == nil || attempt.State != domain.AttemptQueued || len(attempt.LeaseRefs) != 0 || len(attempt.CheckpointRefs) != 0 || attempt.PrimarySessionID != "" {
			t.Fatalf("queued attempt=%+v", attempt)
		}
		active := e.waitGoal(t, res.GoalID, func(r *superbotGoalRecord) bool {
			return r.Goal.State == superbot.GoalStateActive && r.ProcessedPromptID != ""
		})
		if err := e.svc.db.WithReadTx(context.Background(), func(tx *sql.Tx) error {
			var e1 error
			attempt, e1 = loadAttemptTX(context.Background(), tx, active.Goal.AttemptID)
			return e1
		}); err != nil {
			t.Fatalf("reload attempt: %v", err)
		}
		if attempt.State != domain.AttemptRunning || len(attempt.LeaseRefs) != 1 || len(attempt.CheckpointRefs) != 1 || attempt.PrimarySessionID != active.Goal.SessionID {
			t.Fatalf("active attempt=%+v", attempt)
		}
		var promptText string
		e.fake.mu.Lock()
		if len(e.fake.promptTexts) > 0 {
			promptText = e.fake.promptTexts[len(e.fake.promptTexts)-1]
		}
		e.fake.mu.Unlock()
		if promptText == "" || !strings.Contains(promptText, "修复登录失败") {
			t.Fatalf("prompt=%q", promptText)
		}
	})

	t.Run("lease_conflict_cleanup_and_cursor_guard", func(t *testing.T) {
		e := newSBTestEnv(t)
		e.fake.mu.Lock()
		e.fake.leaseAcquireFailRepo = "repo1"
		e.fake.mu.Unlock()
		res, rec := specDraftToAwaiting(t, e)
		specConfirmGoal(t, e, res.GoalID, rec.Goal.DraftDigest)
		paused := e.waitGoal(t, res.GoalID, func(r *superbotGoalRecord) bool {
			return r.Goal.State == superbot.GoalStatePaused && r.Goal.ReasonCode == domain.CodeLeaseConflict
		})
		if paused.Goal.SessionID != "" {
			t.Fatalf("lease conflict left session=%s", paused.Goal.SessionID)
		}
		if stop := specActionByKind(t, e, res.GoalID, "stop"); stop == nil || stop.Result == nil || stop.Result.Status != "completed" {
			t.Fatalf("missing authoritative stop after lease conflict: %+v", stop)
		}
	})

	t.Run("invalid_cursor_prevents_checkpoint", func(t *testing.T) {
		e := newSBTestEnv(t)
		e.fake.cursorOverride = func() *string { s := "invalid-cursor"; return &s }()
		res, rec := specDraftToAwaiting(t, e)
		specConfirmGoal(t, e, res.GoalID, rec.Goal.DraftDigest)
		paused := e.waitGoal(t, res.GoalID, func(r *superbotGoalRecord) bool {
			return r.Goal.State == superbot.GoalStatePaused && r.Goal.ReasonCode == domain.CodeAgentProtocolError
		})
		var attempt *domain.AttemptShape
		if err := e.svc.db.WithReadTx(context.Background(), func(tx *sql.Tx) error {
			var err error
			attempt, err = loadAttemptTX(context.Background(), tx, paused.Goal.AttemptID)
			return err
		}); err != nil {
			t.Fatal(err)
		}
		if paused.Goal.SessionID == "" || attempt == nil || len(attempt.CheckpointRefs) != 0 {
			t.Fatalf("invalid cursor goal=%+v attempt=%+v", paused.Goal, attempt)
		}
	})

	t.Run("accepted_prompt_and_waiting_approval", func(t *testing.T) {
		e := newSBTestEnv(t)
		e.fake.mu.Lock()
		e.fake.promptPending = true
		e.fake.mu.Unlock()
		res, rec := specDraftToAwaiting(t, e)
		specConfirmGoal(t, e, res.GoalID, rec.Goal.DraftDigest)
		paused := e.waitGoal(t, res.GoalID, func(r *superbotGoalRecord) bool {
			return r.Goal.State == superbot.GoalStatePaused && r.Goal.ReasonCode == domain.CodeSuperBotTimeout
		})
		if paused.Goal.SessionID == "" || paused.Goal.TicketID == "" {
			t.Fatalf("accepted prompt did not retain session: %+v", paused.Goal)
		}

		a := newSBTestEnv(t)
		a.fake.mu.Lock()
		a.fake.attemptState = domain.IncarnationWaitingApproval
		a.fake.attemptApprovalID = "ap_spec"
		a.fake.mu.Unlock()
		active := a.startGoalToActive(t)
		active = a.waitGoal(t, active.Goal.GoalID, func(r *superbotGoalRecord) bool { return r.ApprovalID == "ap_spec" })
		if active.Goal.State != superbot.GoalStateActive {
			t.Fatalf("approval goal=%+v", active.Goal)
		}
		var approval *superbot.Message
		for i := range specGoalMessages(t, a, active.Goal.GoalID) {
			if specGoalMessages(t, a, active.Goal.GoalID)[i].ReminderKind == superbot.ReminderApprovalRequired {
				approval = &specGoalMessages(t, a, active.Goal.GoalID)[i]
			}
		}
		if approval == nil || approval.PushProjection().NextAction == "" {
			t.Fatalf("missing approval reminder=%+v", approval)
		}
	})

	t.Run("message_seq_event_id_and_dedupe", func(t *testing.T) {
		e := newSBTestEnv(t)
		rec := e.startGoalToActive(t)
		msgs := specGoalMessages(t, e, rec.Goal.GoalID)
		kinds := make([]string, 0, len(msgs))
		for _, m := range msgs {
			kinds = append(kinds, m.ReminderKind)
		}
		if strings.Join(kinds, ",") != "draft_ready,ticket_created,session_started" {
			t.Fatalf("message kinds=%v", kinds)
		}
		seen := map[string]bool{}
		for i, m := range msgs {
			if m.Seq != int64(i+1) || seen[m.EventID] || m.EventID == "" || m.EmissionKey == "" {
				t.Fatalf("message %d=%+v", i, m)
			}
			seen[m.EventID] = true
		}
		_ = seen
	})
}

func TestSuperBotSpecRetryRules(t *testing.T) {
	t.Run("no_ticket_draft_retry_reconciles_original_envelopes", func(t *testing.T) {
		e := newSBTestEnv(t)
		e.fake.draftAssistant = `{"clarification_question":"需要哪个仓库？"}`
		res := specSubmitGoal(t, e)
		rec := e.waitGoal(t, res.GoalID, func(r *superbotGoalRecord) bool {
			return r.Goal.State == superbot.GoalStatePaused && r.Goal.ReasonCode == domain.CodeGoalClarificationRequired
		})
		if _, err := e.submitCommand(t, res.GoalID, domain.NewID("cmd"), superbot.CommandRetryGoal, map[string]any{"goal_id": res.GoalID}); err == nil || codeOf(t, err) != domain.CodeGoalClarificationRequired {
			t.Fatalf("missing answer err=%v", err)
		}
		if _, err := e.submitCommand(t, res.GoalID, domain.NewID("cmd"), superbot.CommandRetryGoal, map[string]any{
			"goal_id": res.GoalID, "clarification_answer": "  ",
		}); err == nil || codeOf(t, err) != domain.CodeGoalClarificationRequired {
			t.Fatalf("blank answer err=%v", err)
		}
		e.fake.mu.Lock()
		e.fake.draftAssistant = validDraftJSON([]string{e.nodeID})
		e.fake.mu.Unlock()
		if _, err := e.submitCommand(t, res.GoalID, domain.NewID("cmd"), superbot.CommandRetryGoal, map[string]any{
			"goal_id": res.GoalID, "clarification_answer": "repo1",
		}); err != nil {
			t.Fatalf("answer retry: %v", err)
		}
		done := e.waitGoal(t, res.GoalID, func(r *superbotGoalRecord) bool { return r.Goal.State == superbot.GoalStateAwaitingConfirmation })
		if done.Goal.DraftRunSeq != 2 || len(done.Goal.Clarifications) != 1 || done.Goal.Clarifications[0].Answer != "repo1" {
			t.Fatalf("retry goal=%+v", done.Goal)
		}
		acts, err := e.svc.listActions(res.GoalID, 0)
		if err != nil {
			t.Fatal(err)
		}
		for _, act := range acts {
			if act.Envelope.CommandID != act.ActionID || act.Envelope.Type != act.CommandType ||
				act.Envelope.Actor.Kind != "superbot" || act.Envelope.Actor.DeviceID != e.fake.owner.id {
				t.Fatalf("action %s envelope mismatch: %+v", act.ActionID, act.Envelope)
			}
		}
		_ = rec
	})

	t.Run("ticket_without_session_retry_and_existing_session_invalid", func(t *testing.T) {
		e := newSBTestEnv(t)
		res, rec := specDraftToAwaiting(t, e)
		e.fake.mu.Lock()
		e.fake.failStartCode = domain.CodeAgentUnavailable
		e.fake.mu.Unlock()
		specConfirmGoal(t, e, res.GoalID, rec.Goal.DraftDigest)
		paused := e.waitGoal(t, res.GoalID, func(r *superbotGoalRecord) bool {
			return r.Goal.State == superbot.GoalStatePaused && r.Goal.TicketID != "" && r.Goal.SessionID == ""
		})
		e.fake.mu.Lock()
		e.fake.failStartCode = ""
		e.fake.mu.Unlock()
		if _, err := e.submitCommand(t, res.GoalID, domain.NewID("cmd"), superbot.CommandRetryGoal, map[string]any{"goal_id": res.GoalID}); err != nil {
			t.Fatalf("startup retry: %v", err)
		}
		active := e.waitGoal(t, res.GoalID, func(r *superbotGoalRecord) bool { return r.Goal.State == superbot.GoalStateActive })
		if active.Generation != 2 || active.Goal.SessionID == "" {
			t.Fatalf("retry goal=%+v gen=%d", active.Goal, active.Generation)
		}
		if _, err := e.submitCommand(t, res.GoalID, domain.NewID("cmd"), superbot.CommandRetryGoal, map[string]any{"goal_id": res.GoalID}); err == nil || codeOf(t, err) != domain.CodeInvalidState {
			t.Fatalf("retry with session err=%v", err)
		}
		_ = paused
	})
}

func TestSuperBotSpecReplacementAndRecovery(t *testing.T) {
	t.Run("replace_failure_preserves_old_session_and_second_replace", func(t *testing.T) {
		e := newSBTestEnv(t)
		rec := e.startGoalToActive(t)
		oldSession := rec.Goal.SessionID
		e.fake.mu.Lock()
		e.fake.probes = []superbot.NodeAgentProbe{{NodeID: e.nodeID, Agents: []superbot.AgentProbe{{
			Agent: "fake", Installed: true, Available: true, Status: "available",
			Capabilities:   []string{domain.CommandTypeSessionStart, domain.CommandTypeSessionSend, domain.CommandTypeSessionStop},
			Models:         []superbot.ModelLabel{{ID: "m-fake", DisplayName: "Fake", IsDefault: true}},
			ModelSelection: "cli_default",
		}}}}
		e.fake.mu.Unlock()
		if _, err := e.submitCommand(t, rec.Goal.GoalID, domain.NewID("cmd"), superbot.CommandReplace, map[string]any{
			"goal_id": rec.Goal.GoalID, "from_session_id": oldSession,
		}); err == nil || codeOf(t, err) != domain.CodeNoAvailableAgentModel {
			t.Fatalf("replace err=%v", err)
		}
		failed := e.waitGoal(t, rec.Goal.GoalID, func(r *superbotGoalRecord) bool { return r.Goal.ReplaceSeq == 1 })
		if failed.Goal.State != superbot.GoalStateActive || failed.Goal.SessionID != oldSession {
			t.Fatalf("failed replace changed goal=%+v", failed.Goal)
		}
		e.fake.mu.Lock()
		e.fake.probes = []superbot.NodeAgentProbe{{NodeID: e.nodeID, Agents: []superbot.AgentProbe{{
			Agent: "claude", Installed: true, Available: true, Status: "available",
			Capabilities:   []string{domain.CommandTypeSessionStart, domain.CommandTypeSessionSend, domain.CommandTypeSessionStop},
			Models:         []superbot.ModelLabel{{ID: "model-b", DisplayName: "Model B", IsDefault: true}},
			ModelSelection: "cli_default",
		}}}}
		e.fake.mu.Unlock()
		if _, err := e.submitCommand(t, rec.Goal.GoalID, domain.NewID("cmd"), superbot.CommandReplace, map[string]any{
			"goal_id": rec.Goal.GoalID, "from_session_id": oldSession,
		}); err != nil {
			t.Fatalf("second replace: %v", err)
		}
		replaced := e.waitGoal(t, rec.Goal.GoalID, func(r *superbotGoalRecord) bool {
			return r.Goal.State == superbot.GoalStateActive && r.Goal.ReplaceSeq == 2 && r.Goal.SessionID != oldSession
		})
		if replaced.Goal.SelectedModelLabel != "model-b" {
			t.Fatalf("second replace goal=%+v", replaced.Goal)
		}
	})

	t.Run("committing_failure_restart_idempotency", func(t *testing.T) {
		e := newSBTestEnv(t)
		rec := e.startGoalToActive(t)
		e.fake.mu.Lock()
		e.fake.probes = []superbot.NodeAgentProbe{{NodeID: e.nodeID, Agents: []superbot.AgentProbe{{
			Agent: "claude", Installed: true, Available: true, Status: "available",
			Capabilities:   []string{domain.CommandTypeSessionStart, domain.CommandTypeSessionSend, domain.CommandTypeSessionStop},
			Models:         []superbot.ModelLabel{{ID: "model-b", DisplayName: "Model B", IsDefault: true}},
			ModelSelection: "cli_default",
		}}}}
		e.fake.stopRejectCode = domain.CodeInvalidState
		e.fake.stopRejectSessionID = rec.Goal.SessionID
		e.fake.mu.Unlock()
		if _, err := e.submitCommand(t, rec.Goal.GoalID, domain.NewID("cmd"), superbot.CommandReplace, map[string]any{
			"goal_id": rec.Goal.GoalID, "from_session_id": rec.Goal.SessionID,
		}); err != nil {
			t.Fatalf("replace: %v", err)
		}
		deadline := time.Now().Add(4 * time.Second)
		var repl *superbotReplacement
		for time.Now().Before(deadline) {
			_ = e.svc.db.WithReadTx(context.Background(), func(tx *sql.Tx) error {
				var err error
				repl, err = loadReplacementTX(context.Background(), tx, rec.Goal.GoalID, 1)
				return err
			})
			if repl != nil && repl.Status == superbot.ReplacementStatusFailed {
				break
			}
			time.Sleep(10 * time.Millisecond)
		}
		if repl == nil || repl.Status != superbot.ReplacementStatusFailed {
			t.Fatalf("replacement=%+v", repl)
		}
		e.svc.SetSuperBotExecutor(e.fake)
		after, _ := e.svc.loadGoal(rec.Goal.GoalID)
		if after.Goal.SessionID != rec.Goal.SessionID || after.Goal.AttemptID != rec.Goal.AttemptID {
			t.Fatalf("restart changed goal=%+v", after.Goal)
		}
	})

	t.Run("final_commit_failure_then_restart_idempotent", func(t *testing.T) {
		e := newSBTestEnv(t)
		rec := e.startGoalToActive(t)
		oldSession, oldAttempt := rec.Goal.SessionID, rec.Goal.AttemptID
		e.fake.mu.Lock()
		e.fake.probes = []superbot.NodeAgentProbe{{NodeID: e.nodeID, Agents: []superbot.AgentProbe{{
			Agent: "claude", Installed: true, Available: true, Status: "available",
			Capabilities:   []string{domain.CommandTypeSessionStart, domain.CommandTypeSessionSend, domain.CommandTypeSessionStop},
			Models:         []superbot.ModelLabel{{ID: "model-b", DisplayName: "Model B", IsDefault: true}},
			ModelSelection: "cli_default",
		}}}}
		e.fake.mu.Unlock()
		if _, err := e.svc.DB().WriteDB().Exec(`CREATE TRIGGER test_fail_replace_commit BEFORE INSERT ON superbot_messages
			WHEN NEW.emission_key = 'session_replaced:1' BEGIN SELECT RAISE(ABORT, 'injected replace commit failure'); END`); err != nil {
			t.Fatalf("create trigger: %v", err)
		}
		if _, err := e.submitCommand(t, rec.Goal.GoalID, domain.NewID("cmd"), superbot.CommandReplace, map[string]any{
			"goal_id": rec.Goal.GoalID, "from_session_id": oldSession,
		}); err != nil {
			t.Fatalf("replace: %v", err)
		}
		deadline := time.Now().Add(5 * time.Second)
		var repl *superbotReplacement
		for time.Now().Before(deadline) {
			if err := e.svc.db.WithReadTx(context.Background(), func(tx *sql.Tx) error {
				var err error
				repl, err = loadReplacementTX(context.Background(), tx, rec.Goal.GoalID, 1)
				return err
			}); err != nil {
				t.Fatal(err)
			}
			if repl != nil && repl.Status == superbot.ReplacementStatusInProgress && repl.Phase == superbot.PhaseCommitting {
				break
			}
			time.Sleep(10 * time.Millisecond)
		}
		if repl == nil || repl.Status != superbot.ReplacementStatusInProgress || repl.Phase != superbot.PhaseCommitting || repl.NewSessionID == "" {
			t.Fatalf("replacement did not stay committing after injected failure: %+v", repl)
		}
		// Old session was already stopped before the irreversible phase; the goal
		// transaction did not commit and must not claim rollback or success.
		e.fake.mu.Lock()
		oldState := ""
		if sess := e.fake.sessions[oldSession]; sess != nil {
			oldState = sess.State
		}
		e.fake.mu.Unlock()
		if oldState != domain.IncarnationExited {
			t.Fatalf("old session state=%q want exited before commit", oldState)
		}
		afterFail, _ := e.svc.loadGoal(rec.Goal.GoalID)
		if afterFail.Goal.State != superbot.GoalStateActive || afterFail.Goal.SessionID != oldSession || afterFail.Goal.AttemptID != oldAttempt {
			t.Fatalf("failed commit mutated goal=%+v", afterFail.Goal)
		}
		var replacedMsgs int
		if err := e.svc.db.WithReadTx(context.Background(), func(tx *sql.Tx) error {
			msgs, err := loadMessagesTX(context.Background(), tx, rec.Goal.GoalID)
			if err != nil {
				return err
			}
			for _, m := range msgs {
				if m.EmissionKey == "session_replaced:1" {
					replacedMsgs++
				}
			}
			return nil
		}); err != nil {
			t.Fatal(err)
		}
		if replacedMsgs != 0 {
			t.Fatalf("failed commit wrote session_replaced reminders=%d", replacedMsgs)
		}
		// Simulate process restart after the injected DB failure is gone.
		e.svc.SetSuperBotExecutor(nil)
		if _, err := e.svc.DB().WriteDB().Exec(`DROP TRIGGER test_fail_replace_commit`); err != nil {
			t.Fatalf("drop trigger: %v", err)
		}
		e.svc.SetSuperBotExecutor(e.fake)
		committed := e.waitGoal(t, rec.Goal.GoalID, func(r *superbotGoalRecord) bool {
			return r.Goal.State == superbot.GoalStateActive && r.Goal.ReplaceSeq == 1 &&
				r.Goal.SessionID == repl.NewSessionID && r.Goal.AttemptID == repl.NewAttemptID
		})
		if committed.Goal.SelectedModelLabel != "model-b" || committed.Goal.TicketID != rec.Goal.TicketID {
			t.Fatalf("committed goal=%+v", committed.Goal)
		}
		var finalRepl *superbotReplacement
		if err := e.svc.db.WithReadTx(context.Background(), func(tx *sql.Tx) error {
			var err error
			finalRepl, err = loadReplacementTX(context.Background(), tx, rec.Goal.GoalID, 1)
			return err
		}); err != nil {
			t.Fatal(err)
		}
		if finalRepl == nil || finalRepl.Status != superbot.ReplacementStatusCommitted || finalRepl.Phase != superbot.PhaseCommitted ||
			finalRepl.NewSessionID != repl.NewSessionID || finalRepl.NewAttemptID != repl.NewAttemptID {
			t.Fatalf("final replacement=%+v", finalRepl)
		}
		var oldAttemptRec *domain.AttemptShape
		var newAttemptRec *domain.AttemptShape
		if err := e.svc.db.WithReadTx(context.Background(), func(tx *sql.Tx) error {
			var err error
			oldAttemptRec, err = loadAttemptTX(context.Background(), tx, oldAttempt)
			if err != nil {
				return err
			}
			newAttemptRec, err = loadAttemptTX(context.Background(), tx, repl.NewAttemptID)
			return err
		}); err != nil {
			t.Fatal(err)
		}
		if oldAttemptRec == nil || oldAttemptRec.State != domain.AttemptCancelled || oldAttemptRec.Reason != "replaced" {
			t.Fatalf("old attempt=%+v", oldAttemptRec)
		}
		if newAttemptRec == nil || newAttemptRec.State != domain.AttemptRunning || newAttemptRec.PrimarySessionID != repl.NewSessionID {
			t.Fatalf("new attempt=%+v", newAttemptRec)
		}
		if err := e.svc.db.WithReadTx(context.Background(), func(tx *sql.Tx) error {
			msgs, err := loadMessagesTX(context.Background(), tx, rec.Goal.GoalID)
			if err != nil {
				return err
			}
			replacedMsgs = 0
			for _, m := range msgs {
				if m.EmissionKey == "session_replaced:1" {
					replacedMsgs++
				}
			}
			return nil
		}); err != nil {
			t.Fatal(err)
		}
		if replacedMsgs != 1 {
			t.Fatalf("post-restart session_replaced reminders=%d want 1", replacedMsgs)
		}
		if got := specActionCount(t, e, rec.Goal.GoalID); got == 0 {
			t.Fatalf("missing action records")
		}
	})

	t.Run("running_draft_blocks_replace_and_secret_absent", func(t *testing.T) {
		const secret = "FAKE_MODEL_KEY_SENTINEL"
		e := newSBTestEnv(t)
		e.fake.draftAssistant = `{"assistant":"` + secret + `","title":"x"}`
		res := specSubmitGoal(t, e)
		paused := e.waitGoal(t, res.GoalID, func(r *superbotGoalRecord) bool {
			return r.Goal.State == superbot.GoalStatePaused && r.Goal.ReasonCode == domain.CodeGoalDraftInvalid
		})
		if _, err := e.submitCommand(t, res.GoalID, domain.NewID("cmd"), superbot.CommandReplace, map[string]any{
			"goal_id": res.GoalID, "from_session_id": "ses_missing",
		}); err == nil || codeOf(t, err) != domain.CodeInvalidState {
			t.Fatalf("running draft replace err=%v", err)
		}
		issued, exp := e.window(5 * time.Minute)
		read := specDeviceReadReq(t, e, e.owner, superbot.ReadKindGoal, res.GoalID, issued, exp)
		raw, err := e.svc.ReadSuperBot(context.Background(), SuperBotReadRequest{Request: read})
		if err != nil {
			t.Fatalf("read: %v", err)
		}
		listRead := specDeviceReadReq(t, e, e.owner, superbot.ReadKindList, e.spaceID, issued, exp)
		listRaw, err := e.svc.ReadSuperBot(context.Background(), SuperBotReadRequest{Request: listRead})
		if err != nil {
			t.Fatalf("list read: %v", err)
		}
		goalJSON, err := json.Marshal(paused.Goal)
		if err != nil {
			t.Fatal(err)
		}
		var msgsRaw strings.Builder
		for _, m := range specGoalMessages(t, e, res.GoalID) {
			b, err := json.Marshal(m)
			if err != nil {
				t.Fatal(err)
			}
			msgsRaw.Write(b)
		}
		var actionsRaw strings.Builder
		acts, err := e.svc.listActions(res.GoalID, 0)
		if err != nil {
			t.Fatal(err)
		}
		for _, act := range acts {
			b, err := json.Marshal(act)
			if err != nil {
				t.Fatal(err)
			}
			actionsRaw.Write(b)
		}
		var auditRaw strings.Builder
		if err := e.svc.db.WithReadTx(context.Background(), func(tx *sql.Tx) error {
			rows, err := tx.QueryContext(context.Background(), `SELECT COALESCE(detail,''), COALESCE(result,'') FROM audit_log WHERE target_id=?`, res.GoalID)
			if err != nil {
				return err
			}
			defer rows.Close()
			for rows.Next() {
				var detail, result string
				if err := rows.Scan(&detail, &result); err != nil {
					return err
				}
				auditRaw.WriteString(detail)
				auditRaw.WriteString(result)
			}
			return rows.Err()
		}); err != nil {
			t.Fatalf("audits: %v", err)
		}
		specAssertNoSentinel(t, secret, goalJSON, []byte(msgsRaw.String()), []byte(actionsRaw.String()), []byte(auditRaw.String()), raw, listRaw)
	})
}
