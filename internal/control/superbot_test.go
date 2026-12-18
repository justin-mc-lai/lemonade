package control

import (
	"context"
	"crypto/ed25519"
	"database/sql"
	"encoding/json"
	"sort"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/lemonade-app/lemonade/internal/domain"
	"github.com/lemonade-app/lemonade/internal/superbot"
)

type fakeSBSession struct {
	NodeID     string
	State      string
	ModelLabel string
	ApprovalID string
	Scenario   map[string]any
	DraftMode  bool
}

type fakeSuperBotExecutor struct {
	mu                   sync.Mutex
	owner                *testDevice
	spaceID              string
	probes               []superbot.NodeAgentProbe
	draftAssistant       string
	attemptState         string
	attemptApprovalID    string
	promptFailCode       string
	startLabelOverride   string
	seq                  int
	results              map[string]*superbot.CommandAck
	sessions             map[string]*fakeSBSession
	leases               map[string]*superbot.LeaseView
	workspaces           map[string][]string
	snapSeq              map[string]uint64
	submitted            []string
	promptTexts          []string
	prepInputs           []superbot.PrepareCommandInput
	listErr              error
	failStartCode        string
	resolveFailCode      string
	resolveFailCommandID string
	stopRejectCode       string
	stopRejectSessionID  string
	cursorOverride       *string
	promptPending        bool
	leaseAcquireFailRepo string
	leaseAcquirePending  bool
	leaseReleaseFail     bool
	leaseReleaseExpire   bool
	cleanupFailCode      string
	startPending         bool
	stopPending          bool
	stopPendingSessionID string
	stopRejectTransition string
	submittedEnvelopes   []domain.CommandEnvelope
}

func newFakeSuperBotExecutor(owner *testDevice, spaceID, nodeID string) *fakeSuperBotExecutor {
	return &fakeSuperBotExecutor{
		owner: owner, spaceID: spaceID,
		probes: []superbot.NodeAgentProbe{{
			NodeID: nodeID,
			Agents: []superbot.AgentProbe{{
				Agent: "codex", Installed: true, Available: true, Status: "available",
				Capabilities:   []string{domain.CommandTypeSessionStart, domain.CommandTypeSessionSend, domain.CommandTypeSessionStop},
				Models:         []superbot.ModelLabel{{ID: "model-a", DisplayName: "Model A", IsDefault: true}},
				ModelSelection: "cli_default",
			}},
		}},
		draftAssistant: "{}",
		attemptState:   domain.IncarnationWaitingInput,
		results:        map[string]*superbot.CommandAck{},
		sessions:       map[string]*fakeSBSession{},
		leases:         map[string]*superbot.LeaseView{},
		workspaces:     map[string][]string{},
		snapSeq:        map[string]uint64{},
	}
}

func (f *fakeSuperBotExecutor) ExecutorDeviceID() string { return f.owner.id }

func (f *fakeSuperBotExecutor) PrepareCommand(in superbot.PrepareCommandInput) (domain.CommandEnvelope, error) {
	f.mu.Lock()
	f.prepInputs = append(f.prepInputs, in)
	f.mu.Unlock()
	env := domain.CommandEnvelope{
		SchemaVersion: 1, SpaceID: in.SpaceID, CommandID: in.CommandID, Type: in.CommandType,
		Target: in.Target, Actor: in.Actor, IssuedAt: in.IssuedAt, ExpiresAt: in.ExpiresAt,
		Payload: append([]byte(nil), in.Payload...), PayloadHash: domain.SHA256(in.Payload),
		SignerID: f.owner.id,
	}
	if err := domain.SignCommandEnvelope(ed25519.PrivateKey(f.owner.edPriv), &env); err != nil {
		return domain.CommandEnvelope{}, err
	}
	return env, nil
}

func (f *fakeSuperBotExecutor) setResult(env domain.CommandEnvelope, ack *superbot.CommandAck) {
	f.results[env.CommandID] = ack
}

func (f *fakeSuperBotExecutor) SubmitCommand(ctx context.Context, spaceID string, env domain.CommandEnvelope) (*superbot.CommandAck, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if ack, ok := f.results[env.CommandID]; ok {
		cp := *ack
		return &cp, nil
	}
	f.submitted = append(f.submitted, env.CommandID)
	f.submittedEnvelopes = append(f.submittedEnvelopes, env)
	f.seq++
	mk := func(status string, result map[string]any, extra func(*superbot.CommandAck)) *superbot.CommandAck {
		b, _ := json.Marshal(result)
		ack := &superbot.CommandAck{CommandID: env.CommandID, Status: status, Outcome: domain.OutcomeCompleted, ResultJSON: b}
		if status == domain.CommandFailed || status == domain.CommandRejected {
			ack.Outcome = domain.OutcomeFailed
		}
		if extra != nil {
			extra(ack)
		}
		f.results[env.CommandID] = ack
		cp := *ack
		return &cp
	}
	switch env.Type {
	case domain.CommandTypeSessionStart:
		payload, err := domain.DecodeSessionStartPayload(env.Payload)
		if err != nil {
			return nil, err
		}
		if f.failStartCode != "" {
			return mk(domain.CommandFailed, map[string]any{"status": domain.CommandFailed, "reason_code": f.failStartCode}, nil), nil
		}
		if f.startPending {
			return mk(domain.CommandAccepted, map[string]any{"command_id": env.CommandID, "status": domain.CommandAccepted}, nil), nil
		}
		sid := "ses_" + domain.NewID("x")
		var sc map[string]any
		_ = json.Unmarshal(payload.Scenario, &sc)
		draftMode := false
		if lw, ok := sc["lemonade_workspace"].(map[string]any); ok && lw["mode"] == "draft" {
			draftMode = true
		}
		label := ""
		for _, p := range f.probes {
			for _, a := range p.Agents {
				if a.Agent == payload.Adapter {
					for _, m := range a.Models {
						if m.IsDefault {
							label = m.ID
						}
					}
				}
			}
		}
		if f.startLabelOverride != "" {
			label = f.startLabelOverride
		}
		f.sessions[sid] = &fakeSBSession{NodeID: env.Target.NodeID, State: domain.IncarnationRunning, ModelLabel: label, Scenario: sc, DraftMode: draftMode}
		f.snapSeq[sid] = 5
		return mk(domain.CommandCompleted, map[string]any{
			"command_id": env.CommandID, "status": domain.CommandCompleted, "session_id": sid,
			"incarnation_id": "inc_" + sid, "state": domain.IncarnationRunning, "model_label": label,
		}, func(a *superbot.CommandAck) { a.SessionID = sid; a.IncarnationID = "inc_" + sid }), nil
	case domain.CommandTypeSessionSend:
		payload, err := domain.DecodeSessionSendPromptPayload(env.Payload)
		if err != nil {
			return nil, err
		}
		sess := f.sessions[env.Target.SessionID]
		if sess == nil {
			return mk(domain.CommandFailed, map[string]any{"status": domain.CommandFailed, "reason_code": domain.CodeNotFound}, nil), nil
		}
		f.promptTexts = append(f.promptTexts, payload.Text)
		f.snapSeq[env.Target.SessionID] = f.snapSeq[env.Target.SessionID] + 1
		if f.promptPending && !sess.DraftMode {
			return mk(domain.CommandAccepted, map[string]any{
				"command_id": env.CommandID, "status": domain.CommandAccepted, "session_id": env.Target.SessionID,
			}, nil), nil
		}
		if sess.DraftMode {
			assistant := f.draftAssistant
			_ = payload
			return mk(domain.CommandCompleted, map[string]any{
				"command_id": env.CommandID, "status": domain.CommandCompleted, "session_id": env.Target.SessionID,
				"state": domain.IncarnationWaitingInput, "assistant": assistant,
			}, nil), nil
		}
		if f.promptFailCode != "" {
			return mk(domain.CommandFailed, map[string]any{
				"status": domain.CommandFailed, "reason_code": f.promptFailCode, "session_id": env.Target.SessionID,
			}, nil), nil
		}
		st := f.attemptState
		if st == "" {
			st = domain.IncarnationWaitingInput
		}
		res := map[string]any{"command_id": env.CommandID, "status": domain.CommandCompleted, "session_id": env.Target.SessionID, "state": st}
		if st == domain.IncarnationWaitingApproval || f.attemptApprovalID != "" {
			res["approval_id"] = f.attemptApprovalID
			if f.attemptApprovalID == "" {
				res["approval_id"] = "ap_" + env.CommandID
			}
		}
		return mk(domain.CommandCompleted, res, nil), nil
	case domain.CommandTypeSessionStop:
		sess := f.sessions[env.Target.SessionID]
		if f.stopPending && (f.stopPendingSessionID == "" || f.stopPendingSessionID == env.Target.SessionID) {
			return mk(domain.CommandAccepted, map[string]any{"command_id": env.CommandID, "status": domain.CommandAccepted, "session_id": env.Target.SessionID}, nil), nil
		}
		if f.stopRejectCode != "" && (f.stopRejectSessionID == "" || f.stopRejectSessionID == env.Target.SessionID) {
			switch f.stopRejectTransition {
			case "delete":
				delete(f.sessions, env.Target.SessionID)
			case "":
			default:
				if sess := f.sessions[env.Target.SessionID]; sess != nil {
					sess.State = f.stopRejectTransition
				}
			}
			return mk(domain.CommandRejected, map[string]any{"status": domain.CommandRejected, "reason_code": f.stopRejectCode}, nil), nil
		}
		if sess != nil {
			sess.State = domain.IncarnationExited
		}
		return mk(domain.CommandCompleted, map[string]any{"command_id": env.CommandID, "status": domain.CommandCompleted, "session_id": env.Target.SessionID, "state": domain.IncarnationExited}, nil), nil
	case domain.CommandTypeWorkspaceResolve:
		payload, err := domain.DecodeWorkspaceResolvePayload(env.Payload)
		if err != nil {
			return nil, err
		}
		if f.resolveFailCode != "" && (f.resolveFailCommandID == "" || f.resolveFailCommandID == env.CommandID) {
			return mk(domain.CommandFailed, map[string]any{"status": domain.CommandFailed, "reason_code": f.resolveFailCode}, nil), nil
		}
		spec, err := domain.DecodeWorkspaceSpec(payload.Spec)
		if err != nil {
			return nil, err
		}
		seen := map[string]bool{}
		var ids []string
		for _, r := range spec.Roots {
			if !seen[r.RepoID] {
				seen[r.RepoID] = true
				ids = append(ids, "wt_"+r.RepoID)
			}
		}
		key := payload.AttemptID
		f.workspaces[key] = ids
		return mk(domain.CommandCompleted, map[string]any{
			"command_id": env.CommandID, "status": domain.CommandCompleted,
			"workspace":    map[string]any{"spec_id": spec.SpecID, "attempt_id": sourceAttemptFromSpecKey(env.CommandID), "worktree_ids": ids},
			"worktree_ids": ids,
		}, nil), nil
	case domain.CommandTypeWorkspaceLeaseAcquire:
		payload, err := domain.DecodeWorkspaceLeaseAcquirePayload(env.Payload)
		if err != nil {
			return nil, err
		}
		if f.leaseAcquireFailRepo != "" && payload.RepoID == f.leaseAcquireFailRepo {
			return mk(domain.CommandRejected, map[string]any{"status": domain.CommandRejected, "reason_code": domain.CodeLeaseConflict}, nil), nil
		}
		if f.leaseAcquirePending {
			return mk(domain.CommandAccepted, map[string]any{"command_id": env.CommandID, "status": domain.CommandAccepted}, nil), nil
		}
		lid := "lease_" + domain.NewID("x")
		lv := &superbot.LeaseView{LeaseID: lid, WorktreeID: "wt_" + payload.RepoID, RepositoryID: payload.RepoID, AttemptID: payload.AttemptID, SessionID: payload.SessionID, Epoch: 1, State: domain.LeaseStateActive}
		f.leases[lid] = lv
		return mk(domain.CommandCompleted, map[string]any{
			"command_id": env.CommandID, "status": domain.CommandCompleted,
			"workspace": map[string]any{"lease_id": lid, "lease_epoch": uint64(1), "worktree_id": lv.WorktreeID, "repo_id": payload.RepoID, "spec_id": payload.SpecID, "attempt_id": payload.AttemptID},
		}, nil), nil
	case domain.CommandTypeWorkspaceLeaseRelease:
		payload, err := domain.DecodeWorkspaceLeaseReleasePayload(env.Payload)
		if err != nil {
			return nil, err
		}
		lv := f.leases[payload.LeaseID]
		if lv == nil || f.leaseReleaseFail {
			return mk(domain.CommandRejected, map[string]any{"status": domain.CommandRejected, "reason_code": domain.CodeLeaseNotActive}, nil), nil
		}
		if f.leaseReleaseExpire {
			lv.State = domain.LeaseStateExpired
			lv.Epoch++
			return mk(domain.CommandRejected, map[string]any{"status": domain.CommandRejected, "reason_code": domain.CodeCommandExpired}, nil), nil
		}
		lv.State = domain.LeaseStateReleased
		lv.Epoch++
		return mk(domain.CommandCompleted, map[string]any{"command_id": env.CommandID, "status": domain.CommandCompleted, "workspace": map[string]any{"lease_id": lv.LeaseID, "lease_epoch": lv.Epoch}}, nil), nil
	case domain.CommandTypeWorkspaceCheckpoint:
		payload, err := domain.DecodeWorkspaceCheckpointPayload(env.Payload)
		if err != nil {
			return nil, err
		}
		if _, ok := f.leases[payload.LeaseID]; !ok {
			return mk(domain.CommandRejected, map[string]any{"status": domain.CommandRejected, "reason_code": domain.CodeLeaseNotActive}, nil), nil
		}
		cid := "cp_" + domain.NewID("x")
		return mk(domain.CommandCompleted, map[string]any{"command_id": env.CommandID, "status": domain.CommandCompleted, "workspace": map[string]any{"checkpoint_id": cid, "lease_id": payload.LeaseID, "checkpoint_seq": uint64(1)}}, nil), nil
	case domain.CommandTypeWorkspaceCleanup:
		payload, err := domain.DecodeWorkspaceCleanupPayload(env.Payload)
		if err != nil {
			return nil, err
		}
		if f.cleanupFailCode != "" {
			return mk(domain.CommandRejected, map[string]any{"status": domain.CommandRejected, "reason_code": f.cleanupFailCode}, nil), nil
		}
		return mk(domain.CommandCompleted, map[string]any{"command_id": env.CommandID, "status": domain.CommandCompleted, "workspace": map[string]any{"worktree_id": payload.WorktreeID, "lease_id": payload.LeaseID}}, nil), nil
	}
	return mk(domain.CommandRejected, map[string]any{"status": domain.CommandRejected, "reason_code": domain.CodeUnsupportedCapability}, nil), nil
}

// sourceAttemptFromSpecKey is replaced by looking up workspace attempts map; kept simple.
func sourceAttemptFromSpecKey(commandID string) string { return "" }

func (f *fakeSuperBotExecutor) GetCommandResult(ctx context.Context, spaceID, nodeID, commandID string) (*superbot.CommandAck, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	ack, ok := f.results[commandID]
	if !ok {
		return nil, domain.Err(domain.CodeNotFound)
	}
	cp := *ack
	return &cp, nil
}

func (f *fakeSuperBotExecutor) GetSession(ctx context.Context, spaceID, nodeID, sessionID string) (*superbot.SessionSnapshot, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	s, ok := f.sessions[sessionID]
	if !ok {
		return nil, domain.Err(domain.CodeNotFound)
	}
	return &superbot.SessionSnapshot{SessionID: sessionID, State: s.State, IncarnationID: "inc_" + sessionID, ModelLabel: s.ModelLabel}, nil
}

func (f *fakeSuperBotExecutor) GetSessionCursor(ctx context.Context, spaceID, nodeID, sessionID string) (string, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if _, ok := f.sessions[sessionID]; !ok {
		return "", domain.Err(domain.CodeNotFound)
	}
	if f.cursorOverride != nil {
		return *f.cursorOverride, nil
	}
	seq := f.snapSeq[sessionID]
	if seq == 0 {
		seq = 5
	}
	return "session:" + sessionID + ":" + strconv.FormatUint(seq, 10), nil
}

func (f *fakeSuperBotExecutor) GetLease(ctx context.Context, spaceID, nodeID, leaseID string) (*superbot.LeaseView, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	lv, ok := f.leases[leaseID]
	if !ok {
		return nil, domain.Err(domain.CodeNotFound)
	}
	cp := *lv
	return &cp, nil
}

func (f *fakeSuperBotExecutor) ListAgents(ctx context.Context, spaceID string, nodeIDs []string) ([]superbot.NodeAgentProbe, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.listErr != nil {
		return nil, f.listErr
	}
	var out []superbot.NodeAgentProbe
	for _, p := range f.probes {
		found := false
		for _, id := range nodeIDs {
			if id == p.NodeID {
				found = true
			}
		}
		if found {
			out = append(out, p)
		}
	}
	return out, nil
}

type sbTestEnv struct {
	*testEnv
	owner   *testDevice
	spaceID string
	nodeID  string
	fake    *fakeSuperBotExecutor
}

func newSBTestEnv(t *testing.T) *sbTestEnv {
	env := newEnv(t, func(c *Config) {
		c.SuperBotCommandTimeout = 2 * time.Second
		c.SuperBotPromptTimeout = 2 * time.Second
		c.SuperBotPollInterval = 5 * time.Millisecond
		c.SuperBotReconcileInterval = 10 * time.Millisecond
	})
	owner, init := env.initOwner()
	nodeDev := newTestDevice(t, "node")
	env.registerNode(owner, init.SpaceID, nodeDev, "本机")
	fake := newFakeSuperBotExecutor(owner, init.SpaceID, nodeDev.id)
	env.svc.SetSuperBotExecutor(fake)
	return &sbTestEnv{testEnv: env, owner: owner, spaceID: init.SpaceID, nodeID: nodeDev.id, fake: fake}
}

func (e *sbTestEnv) submitCommand(t *testing.T, goalID string, cmdID string, cmdType string, payload any) (*superbot.CommandResult, error) {
	t.Helper()
	raw, err := json.Marshal(payload)
	if err != nil {
		t.Fatalf("marshal: %v", err)
	}
	issued, exp := e.window(5 * time.Minute)
	env := domain.CommandEnvelope{
		SchemaVersion: 1, SpaceID: e.spaceID, CommandID: cmdID, Type: cmdType,
		Actor:    domain.CommandActor{Kind: "device", ID: e.owner.id, DeviceID: e.owner.id},
		IssuedAt: issued, ExpiresAt: exp, Payload: raw, PayloadHash: domain.SHA256(raw), SignerID: e.owner.id,
	}
	if err := domain.SignCommandEnvelope(ed25519.PrivateKey(e.owner.edPriv), &env); err != nil {
		t.Fatalf("sign: %v", err)
	}
	return e.svc.SubmitSuperBotCommand(context.Background(), SuperBotCommandRequest{Envelope: env})
}

func (e *sbTestEnv) waitGoal(t *testing.T, goalID string, cond func(*superbotGoalRecord) bool) *superbotGoalRecord {
	t.Helper()
	deadline := time.Now().Add(4 * time.Second)
	for time.Now().Before(deadline) {
		rec, err := e.svc.loadGoal(goalID)
		if err != nil {
			t.Fatalf("loadGoal: %v", err)
		}
		if rec != nil && cond(rec) {
			return rec
		}
		time.Sleep(10 * time.Millisecond)
	}
	rec, _ := e.svc.loadGoal(goalID)
	t.Fatalf("timeout waiting goal state; last=%+v", rec)
	return nil
}

func validDraftJSON(allowedNodes []string) string {
	m := map[string]any{
		"title": "实现登录修复",
		"structured_goal": map[string]any{
			"summary": "修复登录失败", "constraints": []string{"仅使用本地 Agent"}, "deliverables": []string{"修复结果"},
		},
		"acceptance_criteria": []map[string]any{{"text": "测试通过", "verified_by": "go test"}},
		"milestones":          []map[string]any{{"text": "完成实现"}, {"text": "验证结果"}},
		"workspace_spec": map[string]any{"roots": []map[string]any{{
			"repo_id": "repo1", "path_prefix": "app", "base_ref": "main", "role": "primary", "purpose": "主仓库",
		}}},
		"allowed_nodes":   allowedNodes,
		"autonomy_level":  "confirm_execute",
		"stop_conditions": []string{"用户要求停止"},
	}
	b, _ := json.Marshal(m)
	return string(b)
}

func TestSuperBotDraftConfirmStartupPromptAndCheckpoint(t *testing.T) {
	e := newSBTestEnv(t)
	e.fake.draftAssistant = validDraftJSON([]string{e.nodeID})
	cmdID := domain.NewID("cmd")
	res, err := e.submitCommand(t, "", cmdID, superbot.CommandSubmitGoal, map[string]any{
		"raw_goal": "修复登录失败", "agent_preference": "codex",
	})
	if err != nil {
		t.Fatalf("submit: %v", err)
	}
	if res.State != superbot.GoalStateDrafting {
		t.Fatalf("state=%s", res.State)
	}
	rec := e.waitGoal(t, res.GoalID, func(r *superbotGoalRecord) bool {
		return r.Goal.State == superbot.GoalStateAwaitingConfirmation
	})
	if rec.Goal.Draft == nil || rec.Goal.DraftDigest == "" {
		t.Fatalf("missing draft: %+v", rec.Goal)
	}
	// Verify draft start scenario shape and intake prompt.
	e.fake.mu.Lock()
	var sawDraft bool
	for _, envID := range e.fake.submitted {
		ack := e.fake.results[envID]
		_ = ack
	}
	_ = sawDraft
	var startSc map[string]any
	for _, s := range e.fake.sessions {
		if s.DraftMode {
			startSc = s.Scenario
		}
	}
	e.fake.mu.Unlock()
	if startSc == nil {
		t.Fatalf("no draft session created")
	}
	if startSc["sandbox"] != "read-only" {
		t.Fatalf("draft scenario=%v", startSc)
	}
	if lw, ok := startSc["lemonade_workspace"].(map[string]any); !ok || lw["mode"] != "draft" {
		t.Fatalf("draft binding=%v", startSc)
	}

	// Confirm.
	conf, err := e.submitCommand(t, res.GoalID, domain.NewID("cmd"), superbot.CommandConfirmGoal, map[string]any{
		"goal_id": res.GoalID, "draft_digest": rec.Goal.DraftDigest,
	})
	if err != nil {
		t.Fatalf("confirm: %v", err)
	}
	if conf.State != superbot.GoalStateStarting || conf.TicketID == "" || conf.AttemptID == "" {
		t.Fatalf("confirm res=%+v", conf)
	}
	rec2 := e.waitGoal(t, res.GoalID, func(r *superbotGoalRecord) bool {
		return r.Goal.State == superbot.GoalStateActive && r.ProcessedPromptID != ""
	})
	if rec2.Goal.SessionID == "" || rec2.Goal.TicketID == "" {
		t.Fatalf("active goal=%+v", rec2.Goal)
	}
	var ticket *domain.TicketTargetShape
	var attempt *domain.AttemptShape
	var msgs []superbot.Message
	if err := e.svc.db.WithReadTx(context.Background(), func(tx *sql.Tx) error {
		var e1 error
		ticket, e1 = loadTicketTX(context.Background(), tx, rec2.Goal.TicketID)
		if e1 != nil {
			return e1
		}
		attempt, e1 = loadAttemptTX(context.Background(), tx, rec2.Goal.AttemptID)
		if e1 != nil {
			return e1
		}
		msgs, e1 = loadMessagesTX(context.Background(), tx, rec2.Goal.GoalID)
		return e1
	}); err != nil {
		t.Fatalf("read: %v", err)
	}
	if ticket == nil || ticket.State != domain.TicketInProgress || ticket.RawGoal != "修复登录失败" || ticket.Creator != "superbot" {
		t.Fatalf("ticket=%+v", ticket)
	}
	if len(ticket.WorkspaceSpec.Roots) != 1 || ticket.Owner != e.owner.id || len(ticket.Participants) < 2 {
		t.Fatalf("ticket shape=%+v", ticket)
	}
	if attempt == nil || attempt.State != domain.AttemptRunning || attempt.PrimarySessionID != rec2.Goal.SessionID ||
		attempt.WorkspaceResolutionRef != ticket.WorkspaceSpec.SpecID+"/"+attempt.AttemptID ||
		len(attempt.LeaseRefs) != 1 || len(attempt.CheckpointRefs) != 1 {
		t.Fatalf("attempt=%+v", attempt)
	}
	var kinds []string
	for _, m := range msgs {
		kinds = append(kinds, m.ReminderKind)
	}
	if strings.Join(kinds, ",") != "draft_ready,ticket_created,session_started" {
		t.Fatalf("messages=%v", kinds)
	}
	// Replaying the confirm envelope returns the same result with Replayed=true.
	env := domain.CommandEnvelope{SpaceID: e.spaceID}
	_ = env
	// Idempotent submit replay check.
	dup, err := e.submitCommand(t, res.GoalID, cmdID, superbot.CommandSubmitGoal, map[string]any{
		"raw_goal": "修复登录失败", "agent_preference": "codex",
	})
	if err != nil || dup.GoalID != res.GoalID || !dup.Replayed {
		t.Fatalf("replay=%+v err=%v", dup, err)
	}
}

func toString(v any) string { s, _ := v.(string); return s }

func (e *sbTestEnv) startGoalToActive(t *testing.T) *superbotGoalRecord {
	t.Helper()
	e.fake.mu.Lock()
	e.fake.draftAssistant = validDraftJSON([]string{e.nodeID})
	e.fake.mu.Unlock()
	res, err := e.submitCommand(t, "", domain.NewID("cmd"), superbot.CommandSubmitGoal, map[string]any{
		"raw_goal": "修复登录失败", "agent_preference": "codex",
	})
	if err != nil {
		t.Fatalf("submit: %v", err)
	}
	rec := e.waitGoal(t, res.GoalID, func(r *superbotGoalRecord) bool {
		return r.Goal.State == superbot.GoalStateAwaitingConfirmation
	})
	if _, err := e.submitCommand(t, res.GoalID, domain.NewID("cmd"), superbot.CommandConfirmGoal, map[string]any{
		"goal_id": res.GoalID, "draft_digest": rec.Goal.DraftDigest,
	}); err != nil {
		t.Fatalf("confirm: %v", err)
	}
	return e.waitGoal(t, res.GoalID, func(r *superbotGoalRecord) bool {
		return r.Goal.State == superbot.GoalStateActive && r.ProcessedPromptID != ""
	})
}

func TestSuperBotPromptWaitingApproval(t *testing.T) {
	e := newSBTestEnv(t)
	e.fake.mu.Lock()
	e.fake.attemptState = domain.IncarnationWaitingApproval
	e.fake.attemptApprovalID = "ap_test_1"
	e.fake.mu.Unlock()
	rec := e.startGoalToActive(t)
	rec = e.waitGoal(t, rec.Goal.GoalID, func(r *superbotGoalRecord) bool {
		return r.ApprovalID == "ap_test_1"
	})
	if rec.Goal.State != superbot.GoalStateActive || rec.ApprovalID != "ap_test_1" {
		t.Fatalf("goal=%+v", rec.Goal)
	}
	var msgs []superbot.Message
	_ = e.svc.db.WithReadTx(context.Background(), func(tx *sql.Tx) error {
		var err error
		msgs, err = loadMessagesTX(context.Background(), tx, rec.Goal.GoalID)
		return err
	})
	found := false
	for _, m := range msgs {
		if m.ReminderKind == superbot.ReminderApprovalRequired {
			found = true
			if m.EmissionKey != "approval_required:"+superbot.AttemptCommandID(rec.Goal.GoalID, rec.Goal.AttemptID, rec.Generation, "prompt") {
				t.Fatalf("approval emission key=%s", m.EmissionKey)
			}
		}
	}
	if !found {
		t.Fatalf("missing approval_required reminder")
	}
}

func TestSuperBotPromptFailurePausesAndRetainsSession(t *testing.T) {
	e := newSBTestEnv(t)
	e.fake.draftAssistant = validDraftJSON([]string{e.nodeID})
	res, err := e.submitCommand(t, "", domain.NewID("cmd"), superbot.CommandSubmitGoal, map[string]any{"raw_goal": "修复登录失败", "agent_preference": "codex"})
	if err != nil {
		t.Fatalf("submit: %v", err)
	}
	rec := e.waitGoal(t, res.GoalID, func(r *superbotGoalRecord) bool {
		return r.Goal.State == superbot.GoalStateAwaitingConfirmation
	})
	e.fake.mu.Lock()
	e.fake.promptFailCode = domain.CodeAgentProtocolError
	e.fake.mu.Unlock()
	if _, err := e.submitCommand(t, res.GoalID, domain.NewID("cmd"), superbot.CommandConfirmGoal, map[string]any{
		"goal_id": res.GoalID, "draft_digest": rec.Goal.DraftDigest,
	}); err != nil {
		t.Fatalf("confirm: %v", err)
	}
	rec = e.waitGoal(t, res.GoalID, func(r *superbotGoalRecord) bool {
		return r.Goal.State == superbot.GoalStatePaused && r.ProcessedPromptID != ""
	})
	if rec.Goal.ReasonCode != domain.CodeAgentProtocolError || rec.Goal.SessionID == "" || rec.Goal.AttemptID == "" {
		t.Fatalf("goal=%+v", rec.Goal)
	}
	var attempt *domain.AttemptShape
	_ = e.svc.db.WithReadTx(context.Background(), func(tx *sql.Tx) error {
		var err error
		attempt, err = loadAttemptTX(context.Background(), tx, rec.Goal.AttemptID)
		return err
	})
	if attempt == nil || attempt.State != domain.AttemptRunning || attempt.PrimarySessionID != rec.Goal.SessionID {
		t.Fatalf("attempt=%+v", attempt)
	}
	if _, err := e.submitCommand(t, rec.Goal.GoalID, domain.NewID("cmd"), superbot.CommandRetryGoal, map[string]any{"goal_id": rec.Goal.GoalID}); err == nil || codeOf(t, err) != domain.CodeInvalidState {
		t.Fatalf("retry with session err=%v", err)
	}
	var msgs []superbot.Message
	_ = e.svc.db.WithReadTx(context.Background(), func(tx *sql.Tx) error {
		var err error
		msgs, err = loadMessagesTX(context.Background(), tx, rec.Goal.GoalID)
		return err
	})
	found := false
	for _, m := range msgs {
		if m.ReminderKind == superbot.ReminderGoalPaused {
			found = true
		}
	}
	if !found {
		t.Fatalf("missing goal_paused reminder")
	}
}

func TestSuperBotClarificationAndRetry(t *testing.T) {
	e := newSBTestEnv(t)
	e.fake.draftAssistant = `{"clarification_question":"需要哪个仓库？"}`
	res, err := e.submitCommand(t, "", domain.NewID("cmd"), superbot.CommandSubmitGoal, map[string]any{"raw_goal": "修复登录"})
	if err != nil {
		t.Fatalf("submit: %v", err)
	}
	rec := e.waitGoal(t, res.GoalID, func(r *superbotGoalRecord) bool {
		return r.Goal.State == superbot.GoalStatePaused
	})
	if rec.Goal.ReasonCode != domain.CodeGoalClarificationRequired || len(rec.Goal.Clarifications) != 1 || rec.Goal.Clarifications[0].Question != "需要哪个仓库？" {
		t.Fatalf("goal=%+v", rec.Goal)
	}
	if _, err := e.submitCommand(t, res.GoalID, domain.NewID("cmd"), superbot.CommandRetryGoal, map[string]any{"goal_id": res.GoalID}); err == nil || codeOf(t, err) != domain.CodeGoalClarificationRequired {
		t.Fatalf("missing answer err=%v", err)
	}
	if _, err := e.submitCommand(t, res.GoalID, domain.NewID("cmd"), superbot.CommandRetryGoal, map[string]any{"goal_id": res.GoalID, "clarification_answer": "  "}); err == nil || codeOf(t, err) != domain.CodeGoalClarificationRequired {
		t.Fatalf("blank answer err=%v", err)
	}
	e.fake.mu.Lock()
	e.fake.draftAssistant = validDraftJSON([]string{e.nodeID})
	e.fake.mu.Unlock()
	if _, err := e.submitCommand(t, res.GoalID, domain.NewID("cmd"), superbot.CommandRetryGoal, map[string]any{"goal_id": res.GoalID, "clarification_answer": "repo1"}); err != nil {
		t.Fatalf("answer retry: %v", err)
	}
	rec = e.waitGoal(t, res.GoalID, func(r *superbotGoalRecord) bool {
		return r.Goal.State == superbot.GoalStateAwaitingConfirmation
	})
	if rec.Goal.DraftRunSeq != 2 || len(rec.Goal.Clarifications) != 1 || rec.Goal.Clarifications[0].Answer != "repo1" {
		t.Fatalf("goal=%+v", rec.Goal)
	}
	e.fake.mu.Lock()
	joined := strings.Join(e.fake.promptTexts, "\n")
	e.fake.mu.Unlock()
	if !strings.Contains(joined, "需要哪个仓库？") || !strings.Contains(joined, "repo1") {
		t.Fatalf("intake prompt missing clarification context: %s", joined)
	}
}

func TestSuperBotReplaceSuccess(t *testing.T) {
	e := newSBTestEnv(t)
	rec := e.startGoalToActive(t)
	oldSession := rec.Goal.SessionID
	oldAttempt := rec.Goal.AttemptID
	e.fake.mu.Lock()
	e.fake.probes = []superbot.NodeAgentProbe{{
		NodeID: e.nodeID,
		Agents: []superbot.AgentProbe{{
			Agent: "claude", Installed: true, Available: true, Status: "available",
			Capabilities:   []string{domain.CommandTypeSessionStart, domain.CommandTypeSessionSend, domain.CommandTypeSessionStop},
			Models:         []superbot.ModelLabel{{ID: "model-b", DisplayName: "Model B", IsDefault: true}},
			ModelSelection: "cli_default",
		}},
	}}
	e.fake.mu.Unlock()
	if _, err := e.submitCommand(t, rec.Goal.GoalID, domain.NewID("cmd"), superbot.CommandReplace, map[string]any{
		"goal_id": rec.Goal.GoalID, "from_session_id": oldSession,
	}); err != nil {
		t.Fatalf("replace: %v", err)
	}
	rec = e.waitGoal(t, rec.Goal.GoalID, func(r *superbotGoalRecord) bool {
		return r.Goal.State == superbot.GoalStateActive && r.Goal.SessionID != oldSession && r.Goal.ReplaceSeq == 1
	})
	if rec.Goal.SelectedAgent != "claude" || rec.Goal.SelectedModelLabel != "model-b" || rec.Goal.AttemptID == oldAttempt {
		t.Fatalf("goal=%+v", rec.Goal)
	}
	var oldAt, newAt *domain.AttemptShape
	var repl *superbotReplacement
	_ = e.svc.db.WithReadTx(context.Background(), func(tx *sql.Tx) error {
		var err error
		oldAt, err = loadAttemptTX(context.Background(), tx, oldAttempt)
		if err != nil {
			return err
		}
		newAt, err = loadAttemptTX(context.Background(), tx, rec.Goal.AttemptID)
		if err != nil {
			return err
		}
		repl, err = loadReplacementTX(context.Background(), tx, rec.Goal.GoalID, 1)
		return err
	})
	if oldAt == nil || oldAt.State != domain.AttemptCancelled || oldAt.Reason != "replaced" {
		t.Fatalf("old attempt=%+v", oldAt)
	}
	if newAt == nil || newAt.State != domain.AttemptRunning || newAt.PrimarySessionID != rec.Goal.SessionID || len(newAt.LeaseRefs) != 1 || len(newAt.CheckpointRefs) != 1 {
		t.Fatalf("new attempt=%+v", newAt)
	}
	if repl == nil || repl.Status != superbot.ReplacementStatusCommitted || repl.Phase != superbot.PhaseCommitted {
		t.Fatalf("replacement=%+v", repl)
	}
	var msgs []superbot.Message
	_ = e.svc.db.WithReadTx(context.Background(), func(tx *sql.Tx) error {
		var err error
		msgs, err = loadMessagesTX(context.Background(), tx, rec.Goal.GoalID)
		return err
	})
	found := false
	for _, m := range msgs {
		if m.ReminderKind == superbot.ReminderSessionReplaced && m.EmissionKey == "session_replaced:1" {
			found = true
		}
	}
	if !found {
		t.Fatalf("missing session_replaced reminder: %+v", msgs)
	}
}

func TestSuperBotReplaceNoCandidateAndReplay(t *testing.T) {
	e := newSBTestEnv(t)
	rec := e.startGoalToActive(t)
	e.fake.mu.Lock()
	e.fake.probes = []superbot.NodeAgentProbe{{
		NodeID: e.nodeID,
		Agents: []superbot.AgentProbe{{
			Agent: "codex", Installed: true, Available: true, Status: "available",
			Capabilities:   []string{domain.CommandTypeSessionStart, domain.CommandTypeSessionSend, domain.CommandTypeSessionStop},
			Models:         []superbot.ModelLabel{{ID: "model-a", DisplayName: "Model A", IsDefault: false}},
			ModelSelection: "cli_default",
		}},
	}}
	e.fake.mu.Unlock()
	beforeVersion := rec.Goal.Version
	cmdID := domain.NewID("cmd")
	_, err := e.submitCommand(t, rec.Goal.GoalID, cmdID, superbot.CommandReplace, map[string]any{
		"goal_id": rec.Goal.GoalID, "from_session_id": rec.Goal.SessionID,
	})
	if err == nil || codeOf(t, err) != domain.CodeNoAvailableAgentModel {
		t.Fatalf("replace err=%v", err)
	}
	rec2 := e.waitGoal(t, rec.Goal.GoalID, func(r *superbotGoalRecord) bool { return r.Goal.ReplaceSeq == 1 })
	if rec2.Goal.State != superbot.GoalStateActive || rec2.Goal.SessionID != rec.Goal.SessionID || rec2.Goal.AttemptID != rec.Goal.AttemptID || rec2.Goal.Version != beforeVersion+1 {
		t.Fatalf("goal mutated unexpectedly: old=%+v new=%+v", rec.Goal, rec2.Goal)
	}
	_, err = e.submitCommand(t, rec.Goal.GoalID, cmdID, superbot.CommandReplace, map[string]any{
		"goal_id": rec.Goal.GoalID, "from_session_id": rec.Goal.SessionID,
	})
	if err == nil || codeOf(t, err) != domain.CodeNoAvailableAgentModel {
		t.Fatalf("replay err=%v", err)
	}
	rec3, _ := e.svc.loadGoal(rec.Goal.GoalID)
	if rec3.Goal.ReplaceSeq != 1 {
		t.Fatalf("replay bumped seq=%d", rec3.Goal.ReplaceSeq)
	}
	var msgs []superbot.Message
	_ = e.svc.db.WithReadTx(context.Background(), func(tx *sql.Tx) error {
		var err error
		msgs, err = loadMessagesTX(context.Background(), tx, rec.Goal.GoalID)
		return err
	})
	found := false
	for _, m := range msgs {
		if m.ReminderKind == superbot.ReminderReplaceFailed && m.EmissionKey == "replace_failed:1" {
			found = true
		}
	}
	if !found {
		t.Fatalf("missing replace_failed reminder")
	}
}

func TestSuperBotReplaceFailurePreservesOldSession(t *testing.T) {
	e := newSBTestEnv(t)
	rec := e.startGoalToActive(t)
	oldSession := rec.Goal.SessionID
	oldAttempt := rec.Goal.AttemptID
	e.fake.mu.Lock()
	e.fake.probes = []superbot.NodeAgentProbe{{
		NodeID: e.nodeID,
		Agents: []superbot.AgentProbe{{
			Agent: "claude", Installed: true, Available: true, Status: "available",
			Capabilities:   []string{domain.CommandTypeSessionStart, domain.CommandTypeSessionSend, domain.CommandTypeSessionStop},
			Models:         []superbot.ModelLabel{{ID: "model-b", DisplayName: "Model B", IsDefault: true}},
			ModelSelection: "cli_default",
		}},
	}}
	e.fake.stopRejectCode = domain.CodeInvalidState
	e.fake.stopRejectSessionID = oldSession
	e.fake.mu.Unlock()
	if _, err := e.submitCommand(t, rec.Goal.GoalID, domain.NewID("cmd"), superbot.CommandReplace, map[string]any{
		"goal_id": rec.Goal.GoalID, "from_session_id": oldSession,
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
	if repl == nil || repl.Status != superbot.ReplacementStatusFailed || repl.Phase != superbot.PhaseFailed {
		rows, _ := e.svc.db.ReadDB().Query(`SELECT action_id, kind, state, replace_seq, command_type, result_json FROM superbot_actions WHERE goal_id=? ORDER BY action_id`, rec.Goal.GoalID)
		if rows != nil {
			for rows.Next() {
				var aid, kind, state, ctype, rj string
				var seq int
				_ = rows.Scan(&aid, &kind, &state, &seq, &ctype, &rj)
				t.Logf("ACTION %s kind=%s state=%s seq=%d type=%s result=%s", aid, kind, state, seq, ctype, rj)
			}
			rows.Close()
		}
		t.Fatalf("replacement=%+v", repl)
	}
	rec2, _ := e.svc.loadGoal(rec.Goal.GoalID)
	if rec2.Goal.State != superbot.GoalStateActive || rec2.Goal.SessionID != oldSession || rec2.Goal.AttemptID != oldAttempt {
		t.Fatalf("goal changed: %+v", rec2.Goal)
	}
	e.fake.mu.Lock()
	oldState := ""
	if s := e.fake.sessions[oldSession]; s != nil {
		oldState = s.State
	}
	e.fake.mu.Unlock()
	if oldState != domain.IncarnationRunning {
		t.Fatalf("old session state=%s", oldState)
	}
}

func TestSuperBotRetryStartupFailureCreatesNewGeneration(t *testing.T) {
	e := newSBTestEnv(t)
	e.fake.mu.Lock()
	e.fake.draftAssistant = validDraftJSON([]string{e.nodeID})
	e.fake.mu.Unlock()
	res, err := e.submitCommand(t, "", domain.NewID("cmd"), superbot.CommandSubmitGoal, map[string]any{
		"raw_goal": "修复登录失败", "agent_preference": "codex",
	})
	if err != nil {
		t.Fatalf("submit: %v", err)
	}
	rec := e.waitGoal(t, res.GoalID, func(r *superbotGoalRecord) bool {
		return r.Goal.State == superbot.GoalStateAwaitingConfirmation
	})
	e.fake.mu.Lock()
	e.fake.failStartCode = domain.CodeAgentUnavailable
	e.fake.mu.Unlock()
	if _, err := e.submitCommand(t, res.GoalID, domain.NewID("cmd"), superbot.CommandConfirmGoal, map[string]any{
		"goal_id": res.GoalID, "draft_digest": rec.Goal.DraftDigest,
	}); err != nil {
		t.Fatalf("confirm: %v", err)
	}
	rec = e.waitGoal(t, res.GoalID, func(r *superbotGoalRecord) bool {
		return r.Goal.State == superbot.GoalStatePaused && r.Goal.TicketID != "" && r.Goal.SessionID == ""
	})
	oldAttempt := rec.Goal.AttemptID
	e.fake.mu.Lock()
	e.fake.failStartCode = ""
	e.fake.mu.Unlock()
	if _, err := e.submitCommand(t, res.GoalID, domain.NewID("cmd"), superbot.CommandRetryGoal, map[string]any{"goal_id": res.GoalID}); err != nil {
		t.Fatalf("retry: %v", err)
	}
	rec = e.waitGoal(t, res.GoalID, func(r *superbotGoalRecord) bool {
		return r.Goal.State == superbot.GoalStateActive && r.Goal.AttemptID != oldAttempt
	})
	var oldAt, newAt *domain.AttemptShape
	_ = e.svc.db.WithReadTx(context.Background(), func(tx *sql.Tx) error {
		var err error
		oldAt, err = loadAttemptTX(context.Background(), tx, oldAttempt)
		if err != nil {
			return err
		}
		newAt, err = loadAttemptTX(context.Background(), tx, rec.Goal.AttemptID)
		return err
	})
	if oldAt == nil || oldAt.State != domain.AttemptCancelled || oldAt.Reason != "start_failed" {
		t.Fatalf("old attempt=%+v", oldAt)
	}
	if newAt == nil || newAt.State != domain.AttemptRunning || rec.Generation != 2 {
		t.Fatalf("new attempt=%+v gen=%d", newAt, rec.Generation)
	}
}

func TestSuperBotReplaceCleanupWaitsForPendingStartAuthority(t *testing.T) {
	e := newSBTestEnv(t)
	e.svc.sbCmdTimeout = 150 * time.Millisecond
	rec := e.startGoalToActive(t)
	oldSession := rec.Goal.SessionID
	e.fake.mu.Lock()
	e.fake.probes = []superbot.NodeAgentProbe{{
		NodeID: e.nodeID,
		Agents: []superbot.AgentProbe{{
			Agent: "claude", Installed: true, Available: true, Status: "available",
			Capabilities:   []string{domain.CommandTypeSessionStart, domain.CommandTypeSessionSend, domain.CommandTypeSessionStop},
			Models:         []superbot.ModelLabel{{ID: "model-b", DisplayName: "Model B", IsDefault: true}},
			ModelSelection: "cli_default",
		}},
	}}
	e.fake.startPending = true
	e.fake.mu.Unlock()
	if _, err := e.submitCommand(t, rec.Goal.GoalID, domain.NewID("cmd"), superbot.CommandReplace, map[string]any{
		"goal_id": rec.Goal.GoalID, "from_session_id": oldSession,
	}); err != nil {
		t.Fatalf("replace: %v", err)
	}
	startID := superbot.ReplaceCommandID(rec.Goal.GoalID, 1, "start")
	deadline := time.Now().Add(5 * time.Second)
	var repl *superbotReplacement
	for time.Now().Before(deadline) {
		_ = e.svc.db.WithReadTx(context.Background(), func(tx *sql.Tx) error {
			var err error
			repl, err = loadReplacementTX(context.Background(), tx, rec.Goal.GoalID, 1)
			return err
		})
		if repl != nil && repl.Phase == superbot.PhaseFailed {
			break
		}
		time.Sleep(10 * time.Millisecond)
	}
	if repl == nil || repl.Phase != superbot.PhaseFailed || repl.Status != superbot.ReplacementStatusInProgress {
		t.Fatalf("pending start should keep failed cleanup in_progress: %+v", repl)
	}
	act, err := e.svc.loadAction(startID)
	if err != nil || act == nil || act.State == superbot.ActionStateCompleted || act.State == superbot.ActionStateFailed {
		t.Fatalf("start action should still be pending: %+v err=%v", act, err)
	}
	// Node finally reveals the start succeeded with a session. Restart
	// recovery must clean that session before marking the replacement failed.
	sid := "ses_late_start"
	e.fake.mu.Lock()
	result, _ := json.Marshal(map[string]any{
		"command_id": startID, "status": domain.CommandCompleted, "session_id": sid,
		"state": domain.IncarnationRunning, "model_label": "model-b",
	})
	e.fake.results[startID] = &superbot.CommandAck{
		CommandID: startID, Status: domain.CommandCompleted, Outcome: domain.OutcomeCompleted, ResultJSON: result, SessionID: sid,
	}
	e.fake.sessions[sid] = &fakeSBSession{NodeID: e.nodeID, State: domain.IncarnationRunning, ModelLabel: "model-b"}
	e.fake.mu.Unlock()
	e.svc.SetSuperBotExecutor(e.fake)
	deadline = time.Now().Add(5 * time.Second)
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
		t.Fatalf("replacement should become failed after authoritative cleanup: %+v", repl)
	}
	e.fake.mu.Lock()
	if sess := e.fake.sessions[sid]; sess == nil || sess.State != domain.IncarnationExited {
		e.fake.mu.Unlock()
		t.Fatalf("late session should be stopped before failed: %+v", sess)
	}
	e.fake.mu.Unlock()
	after, _ := e.svc.loadGoal(rec.Goal.GoalID)
	if after.Goal.State != superbot.GoalStateActive || after.Goal.SessionID != oldSession || after.Generation != rec.Generation {
		t.Fatalf("old goal state changed: goal=%+v generation=%d want=%d", after.Goal, after.Generation, rec.Generation)
	}
}

func TestSuperBotReplaceCleanupExpiredReleaseUsesLeaseAuthority(t *testing.T) {
	e := newSBTestEnv(t)
	e.svc.sbCmdTimeout = 300 * time.Millisecond
	rec := e.startGoalToActive(t)
	oldSession := rec.Goal.SessionID
	e.fake.mu.Lock()
	e.fake.probes = []superbot.NodeAgentProbe{{
		NodeID: e.nodeID,
		Agents: []superbot.AgentProbe{{
			Agent: "claude", Installed: true, Available: true, Status: "available",
			Capabilities:   []string{domain.CommandTypeSessionStart, domain.CommandTypeSessionSend, domain.CommandTypeSessionStop},
			Models:         []superbot.ModelLabel{{ID: "model-b", DisplayName: "Model B", IsDefault: true}},
			ModelSelection: "cli_default",
		}},
	}}
	e.fake.stopRejectCode = domain.CodeInvalidState
	e.fake.stopRejectSessionID = oldSession
	e.fake.leaseReleaseExpire = true
	e.fake.mu.Unlock()
	if _, err := e.submitCommand(t, rec.Goal.GoalID, domain.NewID("cmd"), superbot.CommandReplace, map[string]any{
		"goal_id": rec.Goal.GoalID, "from_session_id": oldSession,
	}); err != nil {
		t.Fatalf("replace: %v", err)
	}
	deadline := time.Now().Add(5 * time.Second)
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
	if repl == nil || repl.Status != superbot.ReplacementStatusFailed || repl.Phase != superbot.PhaseFailed {
		t.Fatalf("expired release with authoritative lease expiry should fail: %+v", repl)
	}
}

func TestSuperBotReplaceStopOldAcceptedTimeoutFailsBeforeCommit(t *testing.T) {
	e := newSBTestEnv(t)
	e.svc.sbCmdTimeout = 150 * time.Millisecond
	rec := e.startGoalToActive(t)
	oldSession := rec.Goal.SessionID
	e.fake.mu.Lock()
	e.fake.probes = []superbot.NodeAgentProbe{{
		NodeID: e.nodeID,
		Agents: []superbot.AgentProbe{{
			Agent: "claude", Installed: true, Available: true, Status: "available",
			Capabilities:   []string{domain.CommandTypeSessionStart, domain.CommandTypeSessionSend, domain.CommandTypeSessionStop},
			Models:         []superbot.ModelLabel{{ID: "model-b", DisplayName: "Model B", IsDefault: true}},
			ModelSelection: "cli_default",
		}},
	}}
	e.fake.stopPending = true
	e.fake.stopPendingSessionID = oldSession
	e.fake.mu.Unlock()
	if _, err := e.submitCommand(t, rec.Goal.GoalID, domain.NewID("cmd"), superbot.CommandReplace, map[string]any{
		"goal_id": rec.Goal.GoalID, "from_session_id": oldSession,
	}); err != nil {
		t.Fatalf("replace: %v", err)
	}
	deadline := time.Now().Add(5 * time.Second)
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
	if repl == nil || repl.Status != superbot.ReplacementStatusFailed || repl.FailureCode != domain.CodeSuperBotTimeout {
		t.Fatalf("accepted stop-old timeout should fail replacement: %+v", repl)
	}
	e.fake.mu.Lock()
	if sess := e.fake.sessions[oldSession]; sess == nil || sess.State != domain.IncarnationRunning {
		e.fake.mu.Unlock()
		t.Fatalf("old session must remain running: %+v", sess)
	}
	e.fake.mu.Unlock()
	after, _ := e.svc.loadGoal(rec.Goal.GoalID)
	if after.Goal.State != superbot.GoalStateActive || after.Goal.SessionID != oldSession || after.Goal.AttemptID != rec.Goal.AttemptID {
		t.Fatalf("failed stop-old must preserve goal: %+v", after.Goal)
	}
}

func TestSuperBotRetryActionPriorityFamilies(t *testing.T) {
	cases := map[string]int{
		"resolve": 1, "replace_resolve": 1,
		"start": 2, "replace_start": 2, "draft_start": 2,
		"lease": 3, "replace_lease": 3,
		"prompt": 4, "replace_prompt": 4, "draft_prompt": 4,
		"checkpoint": 5, "replace_cp_new": 5, "replace_cp_old": 5,
		"stop": 6, "replace_stop_new": 6, "replace_stop_old": 6, "draft_stop": 6,
		"release": 7, "replace_release_new": 7, "replace_release_old": 7,
		"cleanup": 8, "replace_cleanup_new": 8, "replace_cleanup_old": 8,
		"unknown_kind": 9,
	}
	for kind, want := range cases {
		if got := retryActionPriority(kind); got != want {
			t.Fatalf("retryActionPriority(%q)=%d want %d", kind, got, want)
		}
	}
	kinds := []string{"cleanup", "release", "replace_cp_old", "draft_start"}
	sort.SliceStable(kinds, func(i, j int) bool {
		pi, pj := retryActionPriority(kinds[i]), retryActionPriority(kinds[j])
		if pi != pj {
			return pi < pj
		}
		return kinds[i] < kinds[j]
	})
	want := []string{"draft_start", "replace_cp_old", "release", "cleanup"}
	for i := range want {
		if kinds[i] != want[i] {
			t.Fatalf("priority order=%v want %v", kinds, want)
		}
	}
}

func seedDraftPausedWithRunningSession(t *testing.T, e *sbTestEnv, goalID string) string {
	t.Helper()
	acts, err := e.svc.listActions(goalID, 0)
	if err != nil {
		t.Fatalf("list actions: %v", err)
	}
	sid := ""
	for _, a := range acts {
		if a.Kind == "draft_start" && a.Result != nil && a.Result.SessionID != "" {
			sid = a.Result.SessionID
		}
	}
	if sid == "" {
		t.Fatalf("draft start action has no session: %+v", acts)
	}
	if err := e.svc.db.WithWriteTx(context.Background(), func(tx *sql.Tx) error {
		if _, err := tx.ExecContext(context.Background(), `DELETE FROM superbot_actions WHERE goal_id=?`, goalID); err != nil {
			return err
		}
		rec, err := loadGoalTX(context.Background(), tx, goalID)
		if err != nil {
			return err
		}
		rec.DraftSessionID = sid
		rec.DraftNodeID = e.nodeID
		if rec.Goal.SelectedNodeID == "" {
			rec.Goal.SelectedNodeID = e.nodeID
		}
		return saveGoalTX(context.Background(), tx, rec, domain.NowMillis(e.svc.clock))
	}); err != nil {
		t.Fatalf("seed paused draft session: %v", err)
	}
	e.fake.mu.Lock()
	if sess := e.fake.sessions[sid]; sess != nil {
		sess.State = domain.IncarnationRunning
	} else {
		e.fake.sessions[sid] = &fakeSBSession{NodeID: e.nodeID, State: domain.IncarnationRunning, ModelLabel: "model-a", DraftMode: true}
	}
	e.fake.mu.Unlock()
	return sid
}

func TestSuperBotRetryInvalidPayloadPreflightHasNoSideEffects(t *testing.T) {
	t.Run("clarification_overlong_answer", func(t *testing.T) {
		e := newSBTestEnv(t)
		e.fake.mu.Lock()
		e.fake.draftAssistant = `{"clarification_question":"需要哪个仓库？"}`
		e.fake.mu.Unlock()
		res := specSubmitGoal(t, e)
		e.waitGoal(t, res.GoalID, func(r *superbotGoalRecord) bool {
			return r.Goal.State == superbot.GoalStatePaused && r.Goal.ReasonCode == domain.CodeGoalClarificationRequired
		})
		sid := seedDraftPausedWithRunningSession(t, e, res.GoalID)
		e.fake.mu.Lock()
		prepBefore, subBefore := len(e.fake.prepInputs), len(e.fake.submitted)
		e.fake.mu.Unlock()
		_, err := e.submitCommand(t, res.GoalID, domain.NewID("cmd"), superbot.CommandRetryGoal, map[string]any{
			"goal_id": res.GoalID, "clarification_answer": strings.Repeat("a", 2001),
		})
		requireCode(t, err, domain.CodeInvalidPayload)
		e.fake.mu.Lock()
		prepAfter, subAfter := len(e.fake.prepInputs), len(e.fake.submitted)
		sess := e.fake.sessions[sid]
		sessState := ""
		if sess != nil {
			sessState = sess.State
		}
		e.fake.mu.Unlock()
		if prepAfter != prepBefore || subAfter != subBefore {
			t.Fatalf("invalid retry preflight had side effects: prep %d->%d submitted %d->%d", prepBefore, prepAfter, subBefore, subAfter)
		}
		if sessState != domain.IncarnationRunning {
			t.Fatalf("invalid retry preflight stopped draft session: %s", sessState)
		}
		acts, err := e.svc.listActions(res.GoalID, 0)
		if err != nil || len(acts) != 0 {
			t.Fatalf("invalid retry preflight created actions: %+v err=%v", acts, err)
		}
	})

	t.Run("non_clarification_answer", func(t *testing.T) {
		e := newSBTestEnv(t)
		e.fake.mu.Lock()
		e.fake.draftAssistant = `{"assistant":"secret","title":"x"}`
		e.fake.mu.Unlock()
		res := specSubmitGoal(t, e)
		e.waitGoal(t, res.GoalID, func(r *superbotGoalRecord) bool {
			return r.Goal.State == superbot.GoalStatePaused && r.Goal.ReasonCode == domain.CodeGoalDraftInvalid
		})
		sid := seedDraftPausedWithRunningSession(t, e, res.GoalID)
		e.fake.mu.Lock()
		prepBefore, subBefore := len(e.fake.prepInputs), len(e.fake.submitted)
		e.fake.mu.Unlock()
		_, err := e.submitCommand(t, res.GoalID, domain.NewID("cmd"), superbot.CommandRetryGoal, map[string]any{
			"goal_id": res.GoalID, "clarification_answer": "unexpected",
		})
		requireCode(t, err, domain.CodeInvalidPayload)
		e.fake.mu.Lock()
		prepAfter, subAfter := len(e.fake.prepInputs), len(e.fake.submitted)
		sess := e.fake.sessions[sid]
		sessState := ""
		if sess != nil {
			sessState = sess.State
		}
		e.fake.mu.Unlock()
		if prepAfter != prepBefore || subAfter != subBefore {
			t.Fatalf("invalid non-clarification retry preflight had side effects: prep %d->%d submitted %d->%d", prepBefore, prepAfter, subBefore, subAfter)
		}
		if sessState != domain.IncarnationRunning {
			t.Fatalf("invalid non-clarification retry preflight stopped draft session: %s", sessState)
		}
		acts, err := e.svc.listActions(res.GoalID, 0)
		if err != nil || len(acts) != 0 {
			t.Fatalf("invalid non-clarification retry preflight created actions: %+v err=%v", acts, err)
		}
	})
}

func TestSuperBotExpiredStartPreservesSessionIDForCleanup(t *testing.T) {
	e := newSBTestEnv(t)
	e.svc.SetSuperBotExecutor(nil)
	res := specSubmitGoal(t, e)
	goalID := res.GoalID
	e.svc.sbMu.Lock()
	e.svc.sbExec = e.fake
	e.svc.sbMu.Unlock()

	startID := superbot.DraftCommandID(goalID, 1, "start")
	payload := domain.EncodeSessionStartPayload(domain.SessionStartPayload{Adapter: "codex", Scenario: draftScenario(goalID, 1)})
	act, err := e.svc.ensureAction(context.Background(), goalID, superbotActionSpec{
		CommandID: startID, CommandType: domain.CommandTypeSessionStart, NodeID: e.nodeID,
		Payload: payload, Window: 2 * time.Second,
		Meta: superbotActionMeta{Kind: "draft_start", Generation: 1, DraftRunSeq: 1, Agent: "codex", ModelLabel: "model-a"},
	})
	if err != nil {
		t.Fatalf("ensure draft start: %v", err)
	}
	sid := "ses_draft_late"
	e.fake.mu.Lock()
	e.fake.sessions[sid] = &fakeSBSession{NodeID: e.nodeID, State: domain.IncarnationRunning, ModelLabel: "model-a", DraftMode: true}
	e.fake.mu.Unlock()
	ack := &superbot.CommandAck{
		CommandID: startID, Status: domain.CommandAccepted, SessionID: sid,
		ResultJSON: []byte(`{"status":"accepted","session_id":"` + sid + `"}`),
	}
	if err := e.svc.recordActionOutcome(context.Background(), act, ack); err != nil {
		t.Fatalf("record accepted start: %v", err)
	}
	e.clock.Advance(3 * time.Second)
	out, err := e.svc.driveAction(context.Background(), startID, time.Second)
	if err != nil {
		t.Fatalf("drive expired start: %v", err)
	}
	if out == nil || out.Status != "failed" || out.Code != domain.CodeCommandExpired || out.Result == nil || out.Result.SessionID != sid || out.Ack == nil || out.Ack.SessionID != sid {
		t.Fatalf("expired start lost session id: %+v result=%+v ack=%+v", out, out.Result, out.Ack)
	}
	reloaded, err := e.svc.loadAction(startID)
	if err != nil || reloaded == nil || reloaded.State != superbot.ActionStateFailed || reloaded.SessionID != sid ||
		reloaded.Result == nil || reloaded.Result.SessionID != sid {
		t.Fatalf("reloaded expired start=%+v err=%v", reloaded, err)
	}
	rec, err := e.svc.loadGoal(goalID)
	if err != nil || rec == nil {
		t.Fatalf("load goal: %v", err)
	}
	rec.DraftNodeID = e.nodeID
	rec.Goal.SelectedNodeID = e.nodeID
	e.svc.bestEffortDraftStop(context.Background(), goalID, rec, out.Result.SessionID, 1, "start_failed")
	e.fake.mu.Lock()
	sess := e.fake.sessions[sid]
	sessState := ""
	if sess != nil {
		sessState = sess.State
	}
	e.fake.mu.Unlock()
	if sessState != domain.IncarnationExited {
		t.Fatalf("draft late session not stopped: %s", sessState)
	}
	stopAct, err := e.svc.loadAction(superbot.DraftCommandID(goalID, 1, "stop"))
	if err != nil || stopAct == nil || stopAct.State != superbot.ActionStateCompleted {
		t.Fatalf("draft stop action=%+v err=%v", stopAct, err)
	}

	replStartID := superbot.ReplaceCommandID(goalID, 1, "start")
	rpayload := domain.EncodeSessionStartPayload(domain.SessionStartPayload{Adapter: "claude", Scenario: attemptScenario("spec_x", "att_x", "repo1")})
	ract, err := e.svc.ensureAction(context.Background(), goalID, superbotActionSpec{
		CommandID: replStartID, CommandType: domain.CommandTypeSessionStart, NodeID: e.nodeID,
		Payload: rpayload, Window: 2 * time.Second,
		Meta: superbotActionMeta{Kind: "replace_start", ReplaceSeq: 1, AttemptID: "att_x", Agent: "claude", ModelLabel: "model-b"},
	})
	if err != nil {
		t.Fatalf("ensure replace start: %v", err)
	}
	rsid := "ses_replace_late"
	e.fake.mu.Lock()
	e.fake.sessions[rsid] = &fakeSBSession{NodeID: e.nodeID, State: domain.IncarnationRunning, ModelLabel: "model-b"}
	e.fake.mu.Unlock()
	rack := &superbot.CommandAck{
		CommandID: replStartID, Status: domain.CommandAccepted, SessionID: rsid,
		ResultJSON: []byte(`{"status":"accepted","session_id":"` + rsid + `"}`),
	}
	if err := e.svc.recordActionOutcome(context.Background(), ract, rack); err != nil {
		t.Fatalf("record accepted replace start: %v", err)
	}
	e.clock.Advance(3 * time.Second)
	rout, err := e.svc.driveAction(context.Background(), replStartID, time.Second)
	if err != nil {
		t.Fatalf("drive expired replace start: %v", err)
	}
	if rout == nil || rout.Status != "failed" || rout.Result == nil || rout.Result.SessionID != rsid {
		t.Fatalf("expired replace start lost session id: %+v", rout)
	}
	repl := &superbotReplacement{
		GoalID: goalID, ReplaceSeq: 1, NewNodeID: e.nodeID, NewAttemptID: "att_x",
		NewAgent: "claude", NewModelLabel: "model-b",
		Status: superbot.ReplacementStatusInProgress, Phase: superbot.PhaseFailed,
	}
	if got := e.svc.replacementCleanupSessionID(context.Background(), rec, repl); got != rsid {
		t.Fatalf("replacement cleanup session=%q want %q", got, rsid)
	}
	if !e.svc.reconcileReplacementCleanup(context.Background(), rec, repl) {
		t.Fatalf("reconcile replacement cleanup did not complete")
	}
	e.fake.mu.Lock()
	rsess := e.fake.sessions[rsid]
	rsessState := ""
	if rsess != nil {
		rsessState = rsess.State
	}
	e.fake.mu.Unlock()
	if rsessState != domain.IncarnationExited {
		t.Fatalf("replacement late session not stopped: %s", rsessState)
	}
	rstop, err := e.svc.loadAction(superbot.ReplaceCommandID(goalID, 1, "stop-new"))
	if err != nil || rstop == nil || rstop.State != superbot.ActionStateCompleted {
		t.Fatalf("replace stop-new action=%+v err=%v", rstop, err)
	}
}

func TestSuperBotReplaceCleanupReconcilesWithoutRestart(t *testing.T) {
	e := newSBTestEnv(t)
	e.svc.sbCmdTimeout = 150 * time.Millisecond
	rec := e.startGoalToActive(t)
	oldSession := rec.Goal.SessionID
	e.fake.mu.Lock()
	e.fake.probes = []superbot.NodeAgentProbe{{
		NodeID: e.nodeID,
		Agents: []superbot.AgentProbe{{
			Agent: "claude", Installed: true, Available: true, Status: "available",
			Capabilities:   []string{domain.CommandTypeSessionStart, domain.CommandTypeSessionSend, domain.CommandTypeSessionStop},
			Models:         []superbot.ModelLabel{{ID: "model-b", DisplayName: "Model B", IsDefault: true}},
			ModelSelection: "cli_default",
		}},
	}}
	e.fake.startPending = true
	e.fake.mu.Unlock()
	if _, err := e.submitCommand(t, rec.Goal.GoalID, domain.NewID("cmd"), superbot.CommandReplace, map[string]any{
		"goal_id": rec.Goal.GoalID, "from_session_id": oldSession,
	}); err != nil {
		t.Fatalf("replace: %v", err)
	}
	startID := superbot.ReplaceCommandID(rec.Goal.GoalID, 1, "start")
	deadline := time.Now().Add(5 * time.Second)
	var repl *superbotReplacement
	for time.Now().Before(deadline) {
		_ = e.svc.db.WithReadTx(context.Background(), func(tx *sql.Tx) error {
			var err error
			repl, err = loadReplacementTX(context.Background(), tx, rec.Goal.GoalID, 1)
			return err
		})
		if repl != nil && repl.Phase == superbot.PhaseFailed && repl.Status == superbot.ReplacementStatusInProgress {
			break
		}
		time.Sleep(10 * time.Millisecond)
	}
	if repl == nil || repl.Phase != superbot.PhaseFailed || repl.Status != superbot.ReplacementStatusInProgress {
		t.Fatalf("pending start should keep failed cleanup in_progress: %+v", repl)
	}
	sid := "ses_late_reconcile"
	result, _ := json.Marshal(map[string]any{
		"command_id": startID, "status": domain.CommandCompleted, "session_id": sid,
		"state": domain.IncarnationRunning, "model_label": "model-b",
	})
	e.fake.mu.Lock()
	e.fake.results[startID] = &superbot.CommandAck{
		CommandID: startID, Status: domain.CommandCompleted, Outcome: domain.OutcomeCompleted, ResultJSON: result, SessionID: sid,
	}
	e.fake.sessions[sid] = &fakeSBSession{NodeID: e.nodeID, State: domain.IncarnationRunning, ModelLabel: "model-b"}
	e.fake.mu.Unlock()
	deadline = time.Now().Add(5 * time.Second)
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
		t.Fatalf("scheduled reconciliation should mark failed after authoritative cleanup: %+v", repl)
	}
	e.fake.mu.Lock()
	sess := e.fake.sessions[sid]
	sessState := ""
	if sess != nil {
		sessState = sess.State
	}
	e.fake.mu.Unlock()
	if sessState != domain.IncarnationExited {
		t.Fatalf("late session not stopped by scheduled reconciliation: %s", sessState)
	}
	after, _ := e.svc.loadGoal(rec.Goal.GoalID)
	if after.Goal.State != superbot.GoalStateActive || after.Goal.SessionID != oldSession || after.Generation != rec.Generation {
		t.Fatalf("old goal state changed: goal=%+v generation=%d want=%d", after.Goal, after.Generation, rec.Generation)
	}
}

func TestSuperBotReplaceCrossNodeCandidateSwap(t *testing.T) {
	e := newSBTestEnv(t)
	nodeB := newTestDevice(t, "nodeb")
	e.registerNode(e.owner, e.spaceID, nodeB, "第二节点")
	e.fake.mu.Lock()
	e.fake.draftAssistant = validDraftJSON([]string{e.nodeID, nodeB.id})
	e.fake.mu.Unlock()
	res, err := e.submitCommand(t, "", domain.NewID("cmd"), superbot.CommandSubmitGoal, map[string]any{
		"raw_goal": "跨节点替换目标", "agent_preference": "codex",
	})
	if err != nil {
		t.Fatalf("submit: %v", err)
	}
	rec := e.waitGoal(t, res.GoalID, func(r *superbotGoalRecord) bool {
		return r.Goal.State == superbot.GoalStateAwaitingConfirmation
	})
	if _, err := e.submitCommand(t, res.GoalID, domain.NewID("cmd"), superbot.CommandConfirmGoal, map[string]any{
		"goal_id": res.GoalID, "draft_digest": rec.Goal.DraftDigest,
	}); err != nil {
		t.Fatalf("confirm: %v", err)
	}
	active := e.waitGoal(t, res.GoalID, func(r *superbotGoalRecord) bool {
		return r.Goal.State == superbot.GoalStateActive && r.ProcessedPromptID != ""
	})
	if active.Goal.SelectedNodeID != e.nodeID || active.Goal.SelectedAgent != "codex" {
		t.Fatalf("initial selection=%+v", active.Goal)
	}
	oldSession := active.Goal.SessionID
	e.fake.mu.Lock()
	e.fake.probes = []superbot.NodeAgentProbe{
		{NodeID: e.nodeID, Agents: []superbot.AgentProbe{{
			Agent: "codex", Installed: true, Available: false, Status: "unavailable",
			Capabilities:   []string{domain.CommandTypeSessionStart, domain.CommandTypeSessionSend, domain.CommandTypeSessionStop},
			Models:         []superbot.ModelLabel{{ID: "model-a", DisplayName: "Model A", IsDefault: true}},
			ModelSelection: "cli_default",
		}}},
		{NodeID: nodeB.id, Agents: []superbot.AgentProbe{{
			Agent: "claude", Installed: true, Available: true, Status: "available",
			Capabilities:   []string{domain.CommandTypeSessionStart, domain.CommandTypeSessionSend, domain.CommandTypeSessionStop},
			Models:         []superbot.ModelLabel{{ID: "model-b", DisplayName: "Model B", IsDefault: true}},
			ModelSelection: "cli_default",
		}}},
	}
	e.fake.mu.Unlock()
	if _, err := e.submitCommand(t, res.GoalID, domain.NewID("cmd"), superbot.CommandReplace, map[string]any{
		"goal_id": res.GoalID, "from_session_id": oldSession,
	}); err != nil {
		t.Fatalf("replace: %v", err)
	}
	replaced := e.waitGoal(t, res.GoalID, func(r *superbotGoalRecord) bool {
		return r.Goal.State == superbot.GoalStateActive && r.Goal.ReplaceSeq == 1 &&
			r.Goal.SessionID != oldSession && r.Goal.SelectedNodeID == nodeB.id
	})
	if replaced.Goal.SelectedAgent != "claude" || replaced.Goal.SelectedModelLabel != "model-b" || replaced.Goal.SessionID == "" {
		t.Fatalf("cross-node replaced goal=%+v", replaced.Goal)
	}
	var repl *superbotReplacement
	if err := e.svc.db.WithReadTx(context.Background(), func(tx *sql.Tx) error {
		var err error
		repl, err = loadReplacementTX(context.Background(), tx, res.GoalID, 1)
		return err
	}); err != nil {
		t.Fatal(err)
	}
	if repl == nil || repl.Status != superbot.ReplacementStatusCommitted || repl.FromNodeID != e.nodeID ||
		repl.NewNodeID != nodeB.id || repl.NewAgent != "claude" || repl.NewModelLabel != "model-b" ||
		repl.NewSessionID != replaced.Goal.SessionID {
		t.Fatalf("replacement=%+v", repl)
	}
	startAction, err := e.svc.loadAction(superbot.ReplaceCommandID(res.GoalID, 1, "start"))
	if err != nil || startAction == nil || startAction.NodeID != nodeB.id ||
		startAction.Envelope.Target.NodeID != nodeB.id || startAction.Envelope.Actor.Kind != superbotActorKind ||
		startAction.Envelope.Actor.ID != res.GoalID {
		t.Fatalf("start action=%+v err=%v", startAction, err)
	}
	stopAction, err := e.svc.loadAction(superbot.ReplaceCommandID(res.GoalID, 1, "stop-old"))
	if err != nil || stopAction == nil || stopAction.NodeID != e.nodeID ||
		stopAction.Envelope.Target.NodeID != e.nodeID || stopAction.Envelope.Target.SessionID != oldSession {
		t.Fatalf("stop-old action=%+v err=%v", stopAction, err)
	}
	for _, suffix := range []string{"lease:1", "prompt", "cp-new:1"} {
		act, err := e.svc.loadAction(superbot.ReplaceCommandID(res.GoalID, 1, suffix))
		if err != nil || act == nil || act.NodeID != nodeB.id || act.Envelope.Target.NodeID != nodeB.id {
			t.Fatalf("new-node action %s=%+v err=%v", suffix, act, err)
		}
	}
	var oldAttempt *domain.AttemptShape
	if err := e.svc.db.WithReadTx(context.Background(), func(tx *sql.Tx) error {
		var err error
		oldAttempt, err = loadAttemptTX(context.Background(), tx, active.Goal.AttemptID)
		return err
	}); err != nil || oldAttempt == nil || oldAttempt.State != domain.AttemptCancelled || oldAttempt.Reason != "replaced" {
		t.Fatalf("old attempt=%+v err=%v", oldAttempt, err)
	}
}

func setReplacementClaudeProbe(e *sbTestEnv) {
	e.fake.mu.Lock()
	defer e.fake.mu.Unlock()
	e.fake.probes = []superbot.NodeAgentProbe{{
		NodeID: e.nodeID,
		Agents: []superbot.AgentProbe{{
			Agent: "claude", Installed: true, Available: true, Status: "available",
			Capabilities:   []string{domain.CommandTypeSessionStart, domain.CommandTypeSessionSend, domain.CommandTypeSessionStop},
			Models:         []superbot.ModelLabel{{ID: "model-b", DisplayName: "Model B", IsDefault: true}},
			ModelSelection: "cli_default",
		}},
	}}
}

func (e *sbTestEnv) waitReplacementState(t *testing.T, goalID string, seq int, cond func(*superbotReplacement) bool) *superbotReplacement {
	t.Helper()
	deadline := time.Now().Add(6 * time.Second)
	var last *superbotReplacement
	for time.Now().Before(deadline) {
		var repl *superbotReplacement
		if err := e.svc.db.WithReadTx(context.Background(), func(tx *sql.Tx) error {
			var err error
			repl, err = loadReplacementTX(context.Background(), tx, goalID, seq)
			return err
		}); err != nil {
			t.Fatal(err)
		}
		last = repl
		if repl != nil && cond(repl) {
			return repl
		}
		time.Sleep(10 * time.Millisecond)
	}
	t.Fatalf("timeout waiting replacement state goal=%s seq=%d last=%+v", goalID, seq, last)
	return nil
}

func (e *sbTestEnv) completeLateLeaseAcquire(actionID, leaseID, repoID, worktreeID, attemptID, sessionID string) {
	result, _ := json.Marshal(map[string]any{
		"command_id": actionID, "status": domain.CommandCompleted,
		"workspace": map[string]any{
			"lease_id": leaseID, "lease_epoch": uint64(1), "worktree_id": worktreeID,
			"repo_id": repoID, "attempt_id": attemptID,
		},
	})
	e.fake.mu.Lock()
	e.fake.leases[leaseID] = &superbot.LeaseView{
		LeaseID: leaseID, WorktreeID: worktreeID, RepositoryID: repoID,
		AttemptID: attemptID, SessionID: sessionID, Epoch: 1, State: domain.LeaseStateActive,
	}
	e.fake.results[actionID] = &superbot.CommandAck{
		CommandID: actionID, Status: domain.CommandCompleted,
		Outcome: domain.OutcomeCompleted, ResultJSON: result,
	}
	e.fake.mu.Unlock()
}

func TestSuperBotReplaceCleanupWaitsForPendingLeaseAcquire(t *testing.T) {
	e := newSBTestEnv(t)
	e.svc.sbCmdTimeout = 150 * time.Millisecond
	rec := e.startGoalToActive(t)
	goalID := rec.Goal.GoalID
	oldSession, oldAttempt := rec.Goal.SessionID, rec.Goal.AttemptID
	setReplacementClaudeProbe(e)
	e.fake.mu.Lock()
	e.fake.leaseAcquirePending = true
	e.fake.mu.Unlock()
	if _, err := e.submitCommand(t, goalID, domain.NewID("cmd"), superbot.CommandReplace, map[string]any{
		"goal_id": goalID, "from_session_id": oldSession,
	}); err != nil {
		t.Fatalf("replace: %v", err)
	}
	repl := e.waitReplacementState(t, goalID, 1, func(r *superbotReplacement) bool {
		return r.Phase == superbot.PhaseFailed && r.Status == superbot.ReplacementStatusInProgress
	})
	leaseActionID := superbot.ReplaceCommandID(goalID, 1, "lease:1")
	startAct, err := e.svc.loadAction(superbot.ReplaceCommandID(goalID, 1, "start"))
	if err != nil || startAct == nil {
		t.Fatalf("start action=%+v err=%v", startAct, err)
	}
	sessionID := actionSessionIDForCleanup(startAct)
	if sessionID == "" {
		t.Fatal("replacement start action has no session id")
	}
	leaseAct, err := e.svc.loadAction(leaseActionID)
	if err != nil || leaseAct == nil || (leaseAct.State != superbot.ActionStatePrepared && leaseAct.State != superbot.ActionStatePending) {
		t.Fatalf("pending lease acquire action=%+v err=%v", leaseAct, err)
	}
	// Cleanup must not release the fence while the lease acquire may still
	// create a lease at the node.
	if _, err := e.submitCommand(t, goalID, domain.NewID("cmd"), superbot.CommandReplace, map[string]any{
		"goal_id": goalID, "from_session_id": oldSession,
	}); err == nil || codeOf(t, err) != domain.CodeInvalidState {
		t.Fatalf("concurrent replace while cleanup pending err=%v", err)
	}
	if got, _ := e.svc.loadGoal(goalID); got.Goal.ReplaceSeq != 1 || got.Goal.SessionID != oldSession || got.Goal.AttemptID != oldAttempt {
		t.Fatalf("pending cleanup mutated goal=%+v", got.Goal)
	}
	leaseID := "lease_late_replace"
	e.completeLateLeaseAcquire(leaseActionID, leaseID, "repo1", "wt_repo1", repl.NewAttemptID, sessionID)
	final := e.waitReplacementState(t, goalID, 1, func(r *superbotReplacement) bool {
		return r.Status == superbot.ReplacementStatusFailed && r.Phase == superbot.PhaseFailed
	})
	if final.FailureCode == "" {
		t.Fatalf("failed replacement missing failure code: %+v", final)
	}
	acts, err := e.svc.listActions(goalID, 1)
	if err != nil {
		t.Fatal(err)
	}
	var leaseDone, releaseDone, cleanupDone bool
	for _, a := range acts {
		switch {
		case a.Kind == "replace_lease" && a.ActionID == leaseActionID && a.State == superbot.ActionStateCompleted &&
			a.Result != nil && a.Result.LeaseID == leaseID:
			leaseDone = true
		case a.Kind == "replace_release_new" && a.State == superbot.ActionStateCompleted:
			releaseDone = true
		case a.Kind == "replace_cleanup_new" && a.State == superbot.ActionStateCompleted:
			cleanupDone = true
		}
	}
	if !leaseDone || !releaseDone || !cleanupDone {
		t.Fatalf("late lease cleanup incomplete lease=%v release=%v cleanup=%v", leaseDone, releaseDone, cleanupDone)
	}
	e.fake.mu.Lock()
	lv := e.fake.leases[leaseID]
	e.fake.mu.Unlock()
	if lv == nil || lv.State != domain.LeaseStateReleased {
		t.Fatalf("late lease state=%+v", lv)
	}
	after, _ := e.svc.loadGoal(goalID)
	if after.Goal.State != superbot.GoalStateActive || after.Goal.SessionID != oldSession || after.Goal.AttemptID != oldAttempt {
		t.Fatalf("old goal changed after late lease cleanup: %+v", after.Goal)
	}
}

func TestSuperBotReplaceCleanupFailedReleaseKeepsFence(t *testing.T) {
	e := newSBTestEnv(t)
	e.svc.sbCmdTimeout = 150 * time.Millisecond
	rec := e.startGoalToActive(t)
	goalID := rec.Goal.GoalID
	oldSession, oldAttempt := rec.Goal.SessionID, rec.Goal.AttemptID
	setReplacementClaudeProbe(e)
	e.fake.mu.Lock()
	e.fake.promptFailCode = domain.CodeAgentProtocolError
	e.fake.leaseReleaseFail = true
	e.fake.mu.Unlock()
	if _, err := e.submitCommand(t, goalID, domain.NewID("cmd"), superbot.CommandReplace, map[string]any{
		"goal_id": goalID, "from_session_id": oldSession,
	}); err != nil {
		t.Fatalf("replace: %v", err)
	}
	repl := e.waitReplacementState(t, goalID, 1, func(r *superbotReplacement) bool {
		return r.Phase == superbot.PhaseFailed && r.Status == superbot.ReplacementStatusInProgress
	})
	// Wait until the first release action reached a failed terminal state while
	// the authoritative lease view is still active.
	deadline := time.Now().Add(5 * time.Second)
	releaseFailed := false
	for time.Now().Before(deadline) {
		acts, err := e.svc.listActions(goalID, 1)
		if err != nil {
			t.Fatal(err)
		}
		for _, a := range acts {
			if a.Kind == "replace_release_new" && a.State == superbot.ActionStateFailed {
				releaseFailed = true
			}
		}
		if releaseFailed {
			break
		}
		time.Sleep(10 * time.Millisecond)
	}
	if !releaseFailed {
		t.Fatal("release action never reached failed state")
	}
	e.fake.mu.Lock()
	var activeLease *superbot.LeaseView
	for _, lv := range e.fake.leases {
		if lv.AttemptID == repl.NewAttemptID {
			cp := *lv
			activeLease = &cp
		}
	}
	e.fake.mu.Unlock()
	if activeLease == nil || activeLease.State != domain.LeaseStateActive {
		t.Fatalf("new lease must remain active after failed release: %+v", activeLease)
	}
	// Fence remains held and no cleanup is submitted for an active lease.
	if _, err := e.submitCommand(t, goalID, domain.NewID("cmd"), superbot.CommandReplace, map[string]any{
		"goal_id": goalID, "from_session_id": oldSession,
	}); err == nil || codeOf(t, err) != domain.CodeInvalidState {
		t.Fatalf("fence should reject concurrent replace err=%v", err)
	}
	// Advancing the fake clock lets scheduled reconciliation retry the release;
	// while the authority lease stays active the fence must remain held.
	e.clock.Advance(600 * time.Millisecond)
	deadline = time.Now().Add(5 * time.Second)
	for time.Now().Before(deadline) {
		acts, err := e.svc.listActions(goalID, 1)
		if err != nil {
			t.Fatal(err)
		}
		failedReleases := 0
		for _, a := range acts {
			if a.Kind == "replace_cleanup_new" {
				t.Fatalf("cleanup submitted while lease active: %+v", a)
			}
			if a.Kind == "replace_release_new" && a.State == superbot.ActionStateFailed {
				failedReleases++
			}
		}
		if failedReleases >= 2 {
			break
		}
		time.Sleep(10 * time.Millisecond)
	}
	if got := e.waitReplacementState(t, goalID, 1, func(r *superbotReplacement) bool {
		return r.Status == superbot.ReplacementStatusInProgress
	}); got.Status != superbot.ReplacementStatusInProgress {
		t.Fatalf("replacement released fence while lease active: %+v", got)
	}
	// Clearing the node release failure lets scheduled reconciliation retry the
	// release, observe the terminal authority view, clean up and close the fence.
	e.fake.mu.Lock()
	e.fake.leaseReleaseFail = false
	e.fake.mu.Unlock()
	e.clock.Advance(600 * time.Millisecond)
	final := e.waitReplacementState(t, goalID, 1, func(r *superbotReplacement) bool {
		return r.Status == superbot.ReplacementStatusFailed
	})
	if final.Phase != superbot.PhaseFailed {
		t.Fatalf("final replacement=%+v", final)
	}
	acts, err := e.svc.listActions(goalID, 1)
	if err != nil {
		t.Fatal(err)
	}
	var releaseDone, cleanupDone bool
	for _, a := range acts {
		if a.Kind == "replace_release_new" && a.State == superbot.ActionStateCompleted {
			releaseDone = true
		}
		if a.Kind == "replace_cleanup_new" && a.State == superbot.ActionStateCompleted {
			cleanupDone = true
		}
	}
	if !releaseDone || !cleanupDone {
		t.Fatalf("cleanup did not complete release=%v cleanup=%v", releaseDone, cleanupDone)
	}
	e.fake.mu.Lock()
	lv := e.fake.leases[activeLease.LeaseID]
	e.fake.mu.Unlock()
	if lv == nil || lv.State != domain.LeaseStateReleased {
		t.Fatalf("lease state=%+v", lv)
	}
	after, _ := e.svc.loadGoal(goalID)
	if after.Goal.State != superbot.GoalStateActive || after.Goal.SessionID != oldSession || after.Goal.AttemptID != oldAttempt {
		t.Fatalf("failed release cleanup changed old goal: %+v", after.Goal)
	}
}

func TestSuperBotReplaceStopOldRejectedConfirmedTerminal(t *testing.T) {
	for _, tc := range []struct {
		name       string
		code       string
		transition string
	}{
		{"invalid_state_then_exited", domain.CodeInvalidState, domain.IncarnationExited},
		{"not_found_then_deleted", domain.CodeNotFound, "delete"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			e := newSBTestEnv(t)
			rec := e.startGoalToActive(t)
			goalID := rec.Goal.GoalID
			oldSession, oldAttempt := rec.Goal.SessionID, rec.Goal.AttemptID
			setReplacementClaudeProbe(e)
			e.fake.mu.Lock()
			e.fake.stopRejectCode = tc.code
			e.fake.stopRejectSessionID = oldSession
			e.fake.stopRejectTransition = tc.transition
			e.fake.mu.Unlock()
			if _, err := e.submitCommand(t, goalID, domain.NewID("cmd"), superbot.CommandReplace, map[string]any{
				"goal_id": goalID, "from_session_id": oldSession,
			}); err != nil {
				t.Fatalf("replace: %v", err)
			}
			replaced := e.waitGoal(t, goalID, func(r *superbotGoalRecord) bool {
				return r.Goal.State == superbot.GoalStateActive && r.Goal.ReplaceSeq == 1 &&
					r.Goal.SessionID != oldSession && r.Goal.AttemptID != oldAttempt
			})
			repl := e.waitReplacementState(t, goalID, 1, func(r *superbotReplacement) bool {
				return r.Status == superbot.ReplacementStatusCommitted && r.Phase == superbot.PhaseCommitted
			})
			if repl.NewSessionID != replaced.Goal.SessionID || repl.NewAttemptID != replaced.Goal.AttemptID {
				t.Fatalf("replacement=%+v goal=%+v", repl, replaced.Goal)
			}
			acts, err := e.svc.listActions(goalID, 1)
			if err != nil {
				t.Fatal(err)
			}
			stopOldCount := 0
			for _, a := range acts {
				if a.Kind == "replace_stop_old" {
					stopOldCount++
					if a.State != superbot.ActionStateFailed || a.Result == nil || a.Result.ReasonCode != tc.code {
						t.Fatalf("stop-old action=%+v result=%+v want failed %s", a, a.Result, tc.code)
					}
				}
			}
			if stopOldCount != 1 {
				t.Fatalf("stop-old action count=%d want 1", stopOldCount)
			}
			var oldAt, newAt *domain.AttemptShape
			if err := e.svc.db.WithReadTx(context.Background(), func(tx *sql.Tx) error {
				var e1 error
				if oldAt, e1 = loadAttemptTX(context.Background(), tx, oldAttempt); e1 != nil {
					return e1
				}
				newAt, e1 = loadAttemptTX(context.Background(), tx, repl.NewAttemptID)
				return e1
			}); err != nil {
				t.Fatal(err)
			}
			if oldAt == nil || oldAt.State != domain.AttemptCancelled || oldAt.Reason != "replaced" {
				t.Fatalf("old attempt=%+v", oldAt)
			}
			if newAt == nil || newAt.State != domain.AttemptRunning || newAt.PrimarySessionID != repl.NewSessionID {
				t.Fatalf("new attempt=%+v", newAt)
			}
			var replacedMsgs int
			if err := e.svc.db.WithReadTx(context.Background(), func(tx *sql.Tx) error {
				msgs, e1 := loadMessagesTX(context.Background(), tx, goalID)
				if e1 != nil {
					return e1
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
			if replacedMsgs != 1 {
				t.Fatalf("session_replaced reminders=%d want 1", replacedMsgs)
			}
			e.fake.mu.Lock()
			oldSess := e.fake.sessions[oldSession]
			newSess := e.fake.sessions[repl.NewSessionID]
			e.fake.mu.Unlock()
			if tc.transition == "delete" {
				if oldSess != nil {
					t.Fatalf("old session should be absent: %+v", oldSess)
				}
			} else if oldSess == nil || oldSess.State != tc.transition {
				t.Fatalf("old session=%+v want %s", oldSess, tc.transition)
			}
			if newSess == nil || newSess.State != domain.IncarnationRunning {
				t.Fatalf("new session=%+v", newSess)
			}
		})
	}
}

func TestSuperBotStartupCleanupReconcilesPendingLeaseAcquire(t *testing.T) {
	e := newSBTestEnv(t)
	e.svc.sbCmdTimeout = 150 * time.Millisecond
	e.fake.mu.Lock()
	e.fake.draftAssistant = validDraftJSON([]string{e.nodeID})
	e.fake.mu.Unlock()
	res, err := e.submitCommand(t, "", domain.NewID("cmd"), superbot.CommandSubmitGoal, map[string]any{
		"raw_goal": "修复登录失败", "agent_preference": "codex",
	})
	if err != nil {
		t.Fatalf("submit: %v", err)
	}
	rec := e.waitGoal(t, res.GoalID, func(r *superbotGoalRecord) bool {
		return r.Goal.State == superbot.GoalStateAwaitingConfirmation
	})
	e.fake.mu.Lock()
	e.fake.leaseAcquirePending = true
	e.fake.mu.Unlock()
	if _, err := e.submitCommand(t, res.GoalID, domain.NewID("cmd"), superbot.CommandConfirmGoal, map[string]any{
		"goal_id": res.GoalID, "draft_digest": rec.Goal.DraftDigest,
	}); err != nil {
		t.Fatalf("confirm: %v", err)
	}
	paused := e.waitGoal(t, res.GoalID, func(r *superbotGoalRecord) bool {
		return r.Goal.State == superbot.GoalStatePaused && r.Goal.TicketID != "" && r.Goal.SessionID == ""
	})
	goalID := res.GoalID
	gen := paused.Generation
	if gen < 1 {
		gen = 1
	}
	startAct, err := e.svc.loadAction(superbot.AttemptCommandID(goalID, paused.Goal.AttemptID, gen, "start"))
	if err != nil || startAct == nil {
		t.Fatalf("start action=%+v err=%v", startAct, err)
	}
	sessionID := actionSessionIDForCleanup(startAct)
	if sessionID == "" {
		t.Fatal("startup start action missing session id")
	}
	leaseActionID := superbot.AttemptCommandID(goalID, paused.Goal.AttemptID, gen, "lease:1")
	leaseAct, err := e.svc.loadAction(leaseActionID)
	if err != nil || leaseAct == nil || (leaseAct.State != superbot.ActionStatePrepared && leaseAct.State != superbot.ActionStatePending) {
		t.Fatalf("pending startup lease action=%+v err=%v", leaseAct, err)
	}
	leaseID := "lease_late_startup"
	e.completeLateLeaseAcquire(leaseActionID, leaseID, "repo1", "wt_repo1", paused.Goal.AttemptID, sessionID)
	deadline := time.Now().Add(6 * time.Second)
	var leaseDone, releaseDone, cleanupDone bool
	for time.Now().Before(deadline) {
		acts, err := e.svc.listActions(goalID, 0)
		if err != nil {
			t.Fatal(err)
		}
		leaseDone, releaseDone, cleanupDone = false, false, false
		for _, a := range acts {
			switch {
			case a.Kind == "lease" && a.ActionID == leaseActionID && a.State == superbot.ActionStateCompleted &&
				a.Result != nil && a.Result.LeaseID == leaseID:
				leaseDone = true
			case a.Kind == "release" && a.State == superbot.ActionStateCompleted:
				releaseDone = true
			case a.Kind == "cleanup" && a.State == superbot.ActionStateCompleted:
				cleanupDone = true
			}
		}
		if leaseDone && releaseDone && cleanupDone {
			break
		}
		time.Sleep(15 * time.Millisecond)
	}
	if !leaseDone || !releaseDone || !cleanupDone {
		t.Fatalf("startup late lease cleanup incomplete lease=%v release=%v cleanup=%v", leaseDone, releaseDone, cleanupDone)
	}
	e.fake.mu.Lock()
	lv := e.fake.leases[leaseID]
	sess := e.fake.sessions[sessionID]
	e.fake.mu.Unlock()
	if lv == nil || lv.State != domain.LeaseStateReleased {
		t.Fatalf("startup late lease=%+v", lv)
	}
	if sess == nil || sess.State != domain.IncarnationExited {
		t.Fatalf("startup session=%+v", sess)
	}
	after, _ := e.svc.loadGoal(goalID)
	if after.Goal.State != superbot.GoalStatePaused || after.Goal.SessionID != "" || after.Goal.AttemptID != paused.Goal.AttemptID {
		t.Fatalf("startup goal changed: %+v", after.Goal)
	}
	var at *domain.AttemptShape
	if err := e.svc.db.WithReadTx(context.Background(), func(tx *sql.Tx) error {
		var e1 error
		at, e1 = loadAttemptTX(context.Background(), tx, paused.Goal.AttemptID)
		return e1
	}); err != nil || at == nil || at.State != domain.AttemptQueued {
		t.Fatalf("startup attempt=%+v err=%v", at, err)
	}
}

func (e *sbTestEnv) setExecutorWithoutKick(exec superbot.Executor) {
	e.svc.sbMu.Lock()
	e.svc.sbExec = exec
	e.svc.sbMu.Unlock()
}

func (e *sbTestEnv) rewriteInterruptedGoal(t *testing.T, goalID, attemptID, goalState, reasonCode string) {
	t.Helper()
	if err := e.svc.runOp(context.Background(), "test.rewrite_interrupted", func(tx *sql.Tx) (bool, *domain.Error, error) {
		cur, err := loadGoalTX(context.Background(), tx, goalID)
		if err != nil || cur == nil {
			return false, nil, err
		}
		at, err := loadAttemptTX(context.Background(), tx, attemptID)
		if err != nil || at == nil {
			return false, nil, err
		}
		cur.Goal.State = goalState
		cur.Goal.ReasonCode = reasonCode
		cur.Goal.SessionID = ""
		cur.Goal.Version++
		cur.ProcessedPromptID = ""
		cur.Goal.UpdatedAt = domain.NowMillis(e.svc.clock)
		if err := saveGoalTX(context.Background(), tx, cur, cur.Goal.UpdatedAt); err != nil {
			return false, nil, err
		}
		at.State = domain.AttemptQueued
		at.PrimarySessionID = ""
		at.UpdatedAt = domain.NowMillis(e.svc.clock)
		if err := saveAttemptTX(context.Background(), tx, at, at.UpdatedAt); err != nil {
			return false, nil, err
		}
		return true, nil, nil
	}); err != nil {
		t.Fatalf("rewrite interrupted goal: %v", err)
	}
}

func (e *sbTestEnv) leaseSnapshot(leaseID string) *superbot.LeaseView {
	e.fake.mu.Lock()
	defer e.fake.mu.Unlock()
	lv := e.fake.leases[leaseID]
	if lv == nil {
		return nil
	}
	cp := *lv
	return &cp
}

func (e *sbTestEnv) actionCounts(goalID string) map[string]int {
	acts, _ := e.svc.listActions(goalID, 0)
	out := map[string]int{}
	for _, a := range acts {
		if a != nil {
			out[a.Kind]++
		}
	}
	return out
}

func TestSuperBotRetryDuringInterruptedStartupReusesActiveLease(t *testing.T) {
	e := newSBTestEnv(t)
	rec := e.startGoalToActive(t)
	goalID := rec.Goal.GoalID
	oldSession, oldAttempt, oldGen := rec.Goal.SessionID, rec.Goal.AttemptID, rec.Generation
	leaseActionID := superbot.AttemptCommandID(goalID, oldAttempt, oldGen, "lease:1")
	leaseAct, err := e.svc.loadAction(leaseActionID)
	if err != nil || leaseAct == nil || leaseAct.Result == nil || leaseAct.Result.LeaseID == "" {
		t.Fatalf("lease action=%+v err=%v", leaseAct, err)
	}
	leaseID := leaseAct.Result.LeaseID
	e.setExecutorWithoutKick(nil)
	e.rewriteInterruptedGoal(t, goalID, oldAttempt, superbot.GoalStatePaused, domain.CodeSuperBotInterrupted)
	e.setExecutorWithoutKick(e.fake)
	if _, err := e.submitCommand(t, goalID, domain.NewID("cmd"), superbot.CommandRetryGoal, map[string]any{"goal_id": goalID}); err != nil {
		t.Fatalf("retry during interrupted startup: %v", err)
	}
	recovered := e.waitGoal(t, goalID, func(r *superbotGoalRecord) bool {
		return r.Goal.State == superbot.GoalStateActive && r.Goal.SessionID == oldSession && r.Goal.AttemptID == oldAttempt
	})
	if recovered.Generation != oldGen {
		t.Fatalf("recovery changed generation=%d want=%d", recovered.Generation, oldGen)
	}
	lv := e.leaseSnapshot(leaseID)
	if lv == nil || lv.State != domain.LeaseStateActive {
		t.Fatalf("recovery must reuse active lease, got %+v", lv)
	}
	acts, err := e.svc.listActions(goalID, 0)
	if err != nil {
		t.Fatal(err)
	}
	startCount, leaseCount := 0, 0
	for _, a := range acts {
		if a == nil {
			continue
		}
		if a.Kind == "release" || a.Kind == "cleanup" {
			t.Fatalf("recovery released/cleaned matching startup lease: %+v", a)
		}
		if a.ActionID == superbot.AttemptCommandID(goalID, oldAttempt, oldGen, "start") {
			startCount++
		}
		if a.ActionID == leaseActionID {
			leaseCount++
		}
	}
	if startCount != 1 || leaseCount != 1 {
		t.Fatalf("start actions=%d lease actions=%d want 1/1", startCount, leaseCount)
	}
	e.fake.mu.Lock()
	sess := e.fake.sessions[oldSession]
	e.fake.mu.Unlock()
	if sess == nil || sess.State != domain.IncarnationRunning {
		t.Fatalf("recovered session=%+v", sess)
	}
}

func TestSuperBotRecoverOnOpenMarksInterrupted(t *testing.T) {
	t.Run("drafting_becomes_paused_interrupted", func(t *testing.T) {
		e := newSBTestEnv(t)
		e.fake.mu.Lock()
		e.fake.draftAssistant = validDraftJSON([]string{e.nodeID})
		e.fake.mu.Unlock()
		res, err := e.submitCommand(t, "", domain.NewID("cmd"), superbot.CommandSubmitGoal, map[string]any{
			"raw_goal": "修复登录失败", "agent_preference": "codex",
		})
		if err != nil {
			t.Fatalf("submit: %v", err)
		}
		rec := e.waitGoal(t, res.GoalID, func(r *superbotGoalRecord) bool {
			return r.Goal.State == superbot.GoalStateAwaitingConfirmation
		})
		e.setExecutorWithoutKick(nil)
		if err := e.svc.runOp(context.Background(), "test.force_drafting", func(tx *sql.Tx) (bool, *domain.Error, error) {
			cur, err := loadGoalTX(context.Background(), tx, res.GoalID)
			if err != nil || cur == nil {
				return false, nil, err
			}
			cur.Goal.State = superbot.GoalStateDrafting
			cur.Goal.ReasonCode = ""
			cur.Goal.Draft = nil
			cur.Goal.DraftDigest = ""
			cur.Goal.Version++
			cur.Goal.UpdatedAt = domain.NowMillis(e.svc.clock)
			if err := saveGoalTX(context.Background(), tx, cur, cur.Goal.UpdatedAt); err != nil {
				return false, nil, err
			}
			return true, nil, nil
		}); err != nil {
			t.Fatalf("force drafting: %v", err)
		}
		before := e.actionCounts(res.GoalID)
		if err := e.svc.recoverSuperbotOnOpen(); err != nil {
			t.Fatalf("recoverSuperbotOnOpen: %v", err)
		}
		after := e.waitGoal(t, res.GoalID, func(r *superbotGoalRecord) bool {
			return r.Goal.State == superbot.GoalStatePaused && r.Goal.ReasonCode == domain.CodeSuperBotInterrupted
		})
		if after.Goal.Version <= rec.Goal.Version {
			t.Fatalf("recovery did not advance version: before=%d after=%d", rec.Goal.Version, after.Goal.Version)
		}
		if len(e.actionCounts(res.GoalID)) != len(before) {
			t.Fatalf("recovery created actions before=%v after=%v", before, e.actionCounts(res.GoalID))
		}
		var pausedMsg bool
		if err := e.svc.db.WithReadTx(context.Background(), func(tx *sql.Tx) error {
			msgs, err := loadMessagesTX(context.Background(), tx, res.GoalID)
			if err != nil {
				return err
			}
			for _, m := range msgs {
				if m.ReminderKind == superbot.ReminderGoalPaused && m.ReasonCode == domain.CodeSuperBotInterrupted {
					pausedMsg = true
				}
			}
			return nil
		}); err != nil {
			t.Fatal(err)
		}
		if !pausedMsg {
			t.Fatal("missing goal_paused superbot_interrupted reminder after Open recovery")
		}
	})

	t.Run("starting_recovery_reuses_running_session", func(t *testing.T) {
		e := newSBTestEnv(t)
		rec := e.startGoalToActive(t)
		goalID := rec.Goal.GoalID
		oldSession, oldAttempt, oldGen := rec.Goal.SessionID, rec.Goal.AttemptID, rec.Generation
		leaseActionID := superbot.AttemptCommandID(goalID, oldAttempt, oldGen, "lease:1")
		leaseAct, err := e.svc.loadAction(leaseActionID)
		if err != nil || leaseAct == nil || leaseAct.Result == nil || leaseAct.Result.LeaseID == "" {
			t.Fatalf("lease action=%+v err=%v", leaseAct, err)
		}
		leaseID := leaseAct.Result.LeaseID
		e.setExecutorWithoutKick(nil)
		e.rewriteInterruptedGoal(t, goalID, oldAttempt, superbot.GoalStateStarting, "")
		if err := e.svc.recoverSuperbotOnOpen(); err != nil {
			t.Fatalf("recoverSuperbotOnOpen: %v", err)
		}
		paused := e.waitGoal(t, goalID, func(r *superbotGoalRecord) bool {
			return r.Goal.State == superbot.GoalStatePaused && r.Goal.ReasonCode == domain.CodeSuperBotInterrupted
		})
		if paused.Goal.SessionID != "" || paused.Goal.AttemptID != oldAttempt {
			t.Fatalf("interrupted goal=%+v", paused.Goal)
		}
		e.svc.SetSuperBotExecutor(e.fake)
		recovered := e.waitGoal(t, goalID, func(r *superbotGoalRecord) bool {
			return r.Goal.State == superbot.GoalStateActive && r.Goal.SessionID == oldSession && r.Goal.AttemptID == oldAttempt
		})
		if recovered.Generation != oldGen {
			t.Fatalf("recovery generation=%d want=%d", recovered.Generation, oldGen)
		}
		lv := e.leaseSnapshot(leaseID)
		if lv == nil || lv.State != domain.LeaseStateActive {
			t.Fatalf("startup recovery must reuse active lease: %+v", lv)
		}
		acts, err := e.svc.listActions(goalID, 0)
		if err != nil {
			t.Fatal(err)
		}
		for _, a := range acts {
			if a != nil && (a.Kind == "release" || a.Kind == "cleanup") {
				t.Fatalf("startup recovery released/cleaned lease: %+v", a)
			}
		}
		e.fake.mu.Lock()
		sess := e.fake.sessions[oldSession]
		e.fake.mu.Unlock()
		if sess == nil || sess.State != domain.IncarnationRunning {
			t.Fatalf("recovered session=%+v", sess)
		}
	})
}

func TestSuperBotReplaceCleanupRetriesFailedStopNew(t *testing.T) {
	e := newSBTestEnv(t)
	e.svc.sbCmdTimeout = 150 * time.Millisecond
	rec := e.startGoalToActive(t)
	goalID := rec.Goal.GoalID
	oldSession, oldAttempt := rec.Goal.SessionID, rec.Goal.AttemptID
	setReplacementClaudeProbe(e)
	e.fake.mu.Lock()
	e.fake.promptFailCode = domain.CodeAgentProtocolError
	e.fake.stopRejectCode = domain.CodeInvalidState
	e.fake.mu.Unlock()
	if _, err := e.submitCommand(t, goalID, domain.NewID("cmd"), superbot.CommandReplace, map[string]any{
		"goal_id": goalID, "from_session_id": oldSession,
	}); err != nil {
		t.Fatalf("replace: %v", err)
	}
	repl := e.waitReplacementState(t, goalID, 1, func(r *superbotReplacement) bool {
		return r.Phase == superbot.PhaseFailed && r.Status == superbot.ReplacementStatusInProgress
	})
	startAct, err := e.svc.loadAction(superbot.ReplaceCommandID(goalID, 1, "start"))
	if err != nil || startAct == nil {
		t.Fatalf("start action=%+v err=%v", startAct, err)
	}
	newSessionID := actionSessionIDForCleanup(startAct)
	if newSessionID == "" {
		t.Fatal("missing new session id")
	}
	waitStopState := func(wantFailed int) int {
		t.Helper()
		deadline := time.Now().Add(5 * time.Second)
		for time.Now().Before(deadline) {
			acts, err := e.svc.listActions(goalID, 1)
			if err != nil {
				t.Fatal(err)
			}
			failed := 0
			for _, a := range acts {
				if a.Kind == "replace_stop_new" && a.State == superbot.ActionStateFailed {
					failed++
				}
			}
			if failed >= wantFailed {
				return failed
			}
			time.Sleep(10 * time.Millisecond)
		}
		t.Fatalf("timeout waiting %d failed stop-new actions", wantFailed)
		return 0
	}
	waitStopState(1)
	e.fake.mu.Lock()
	newSess := e.fake.sessions[newSessionID]
	e.fake.mu.Unlock()
	if newSess == nil || newSess.State != domain.IncarnationRunning {
		t.Fatalf("new session should still be running after rejected stop: %+v", newSess)
	}
	e.clock.Advance(600 * time.Millisecond)
	waitStopState(2)
	if got := e.waitReplacementState(t, goalID, 1, func(r *superbotReplacement) bool {
		return r.Status == superbot.ReplacementStatusInProgress
	}); got.Status != superbot.ReplacementStatusInProgress {
		t.Fatalf("replacement fence released before stop succeeded: %+v", got)
	}
	e.fake.mu.Lock()
	e.fake.stopRejectCode = ""
	e.fake.mu.Unlock()
	e.clock.Advance(600 * time.Millisecond)
	final := e.waitReplacementState(t, goalID, 1, func(r *superbotReplacement) bool {
		return r.Status == superbot.ReplacementStatusFailed
	})
	if final.Phase != superbot.PhaseFailed || final.NewAttemptID != repl.NewAttemptID {
		t.Fatalf("final replacement=%+v", final)
	}
	acts, err := e.svc.listActions(goalID, 1)
	if err != nil {
		t.Fatal(err)
	}
	var completedStop bool
	for _, a := range acts {
		if a.Kind == "replace_stop_new" && a.State == superbot.ActionStateCompleted {
			completedStop = true
		}
	}
	if !completedStop {
		t.Fatalf("no completed retry stop-new action: %+v", acts)
	}
	e.fake.mu.Lock()
	newSess = e.fake.sessions[newSessionID]
	e.fake.mu.Unlock()
	if newSess == nil || newSess.State != domain.IncarnationExited {
		t.Fatalf("new session after retry stop=%+v", newSess)
	}
	after, _ := e.svc.loadGoal(goalID)
	if after.Goal.State != superbot.GoalStateActive || after.Goal.SessionID != oldSession || after.Goal.AttemptID != oldAttempt {
		t.Fatalf("old goal changed after failed replacement cleanup: %+v", after.Goal)
	}
}

func TestSuperBotRetryFailedStartupReleasesLeaseBeforeNewGeneration(t *testing.T) {
	e := newSBTestEnv(t)
	rec := e.startGoalToActive(t)
	goalID := rec.Goal.GoalID
	oldSession, oldAttempt, oldGen := rec.Goal.SessionID, rec.Goal.AttemptID, rec.Generation
	leaseActionID := superbot.AttemptCommandID(goalID, oldAttempt, oldGen, "lease:1")
	leaseAct, err := e.svc.loadAction(leaseActionID)
	if err != nil || leaseAct == nil || leaseAct.Result == nil || leaseAct.Result.LeaseID == "" {
		t.Fatalf("lease action=%+v err=%v", leaseAct, err)
	}
	leaseID := leaseAct.Result.LeaseID
	e.setExecutorWithoutKick(nil)
	e.rewriteInterruptedGoal(t, goalID, oldAttempt, superbot.GoalStatePaused, domain.CodeLeaseConflict)
	e.fake.mu.Lock()
	e.fake.sessions[oldSession].State = domain.IncarnationExited
	e.fake.mu.Unlock()
	e.setExecutorWithoutKick(e.fake)
	if _, err := e.submitCommand(t, goalID, domain.NewID("cmd"), superbot.CommandRetryGoal, map[string]any{"goal_id": goalID}); err != nil {
		t.Fatalf("retry failed startup: %v", err)
	}
	upgraded := e.waitGoal(t, goalID, func(r *superbotGoalRecord) bool {
		return r.Goal.State == superbot.GoalStateActive && r.Goal.AttemptID != oldAttempt && r.Generation > oldGen
	})
	lv := e.leaseSnapshot(leaseID)
	if lv == nil || lv.State != domain.LeaseStateReleased {
		t.Fatalf("old lease must be released before new generation: %+v", lv)
	}
	acts, err := e.svc.listActions(goalID, 0)
	if err != nil {
		t.Fatal(err)
	}
	oldReleaseID := superbot.AttemptCommandID(goalID, oldAttempt, oldGen, "release:1")
	oldCleanupID := superbot.AttemptCommandID(goalID, oldAttempt, oldGen, "cleanup:1")
	var released, cleaned bool
	for _, a := range acts {
		if a == nil {
			continue
		}
		if a.ActionID == oldReleaseID && a.State == superbot.ActionStateCompleted {
			released = true
		}
		if a.ActionID == oldCleanupID && a.State == superbot.ActionStateCompleted {
			cleaned = true
		}
	}
	if !released || !cleaned {
		t.Fatalf("old startup cleanup incomplete release=%v cleanup=%v", released, cleaned)
	}
	var oldAt *domain.AttemptShape
	_ = e.svc.db.WithReadTx(context.Background(), func(tx *sql.Tx) error {
		var e1 error
		oldAt, e1 = loadAttemptTX(context.Background(), tx, oldAttempt)
		return e1
	})
	if oldAt == nil || oldAt.State != domain.AttemptCancelled || oldAt.Reason != "start_failed" {
		t.Fatalf("old attempt=%+v", oldAt)
	}
	if upgraded.Goal.SessionID == oldSession {
		t.Fatalf("new generation reused old session %s", oldSession)
	}
}

func (e *sbTestEnv) rewriteActionState(t *testing.T, actionID, state string, result *superbotActionResult, sessionID string) {
	t.Helper()
	if err := e.svc.runOp(context.Background(), "test.rewrite_action_state", func(tx *sql.Tx) (bool, *domain.Error, error) {
		act, err := loadActionTX(context.Background(), tx, actionID)
		if err != nil || act == nil {
			return false, nil, err
		}
		act.State = state
		act.Result = result
		act.SessionID = sessionID
		now := domain.NowMillis(e.svc.clock)
		act.UpdatedAt = now
		if err := updateActionTX(context.Background(), tx, act, now); err != nil {
			return false, nil, err
		}
		return true, nil, nil
	}); err != nil {
		t.Fatalf("rewrite action %s: %v", actionID, err)
	}
}

func (e *sbTestEnv) removeFakeResult(commandID string) {
	e.fake.mu.Lock()
	delete(e.fake.results, commandID)
	e.fake.mu.Unlock()
}

func (e *sbTestEnv) fakeSubmitted() []string {
	e.fake.mu.Lock()
	defer e.fake.mu.Unlock()
	return append([]string(nil), e.fake.submitted...)
}

func (e *sbTestEnv) fakeResult(commandID string) *superbot.CommandAck {
	e.fake.mu.Lock()
	defer e.fake.mu.Unlock()
	ack := e.fake.results[commandID]
	if ack == nil {
		return nil
	}
	cp := *ack
	return &cp
}

func (e *sbTestEnv) fakeSessionCount() int {
	e.fake.mu.Lock()
	defer e.fake.mu.Unlock()
	return len(e.fake.sessions)
}

func (e *sbTestEnv) loadAttempt(t *testing.T, attemptID string) *domain.AttemptShape {
	t.Helper()
	var at *domain.AttemptShape
	if err := e.svc.db.WithReadTx(context.Background(), func(tx *sql.Tx) error {
		var e1 error
		at, e1 = loadAttemptTX(context.Background(), tx, attemptID)
		return e1
	}); err != nil {
		t.Fatalf("load attempt: %v", err)
	}
	return at
}

func TestSuperBotRetryFailedResolveDoesNotSubmitPreparedStart(t *testing.T) {
	e := newSBTestEnv(t)
	e.fake.mu.Lock()
	e.fake.draftAssistant = validDraftJSON([]string{e.nodeID})
	e.fake.mu.Unlock()
	res, err := e.submitCommand(t, "", domain.NewID("cmd"), superbot.CommandSubmitGoal, map[string]any{
		"raw_goal": "修复登录失败", "agent_preference": "codex",
	})
	if err != nil {
		t.Fatalf("submit: %v", err)
	}
	rec := e.waitGoal(t, res.GoalID, func(r *superbotGoalRecord) bool {
		return r.Goal.State == superbot.GoalStateAwaitingConfirmation
	})
	e.fake.mu.Lock()
	e.fake.resolveFailCode = domain.CodeAgentProtocolError
	e.fake.mu.Unlock()
	if _, err := e.submitCommand(t, res.GoalID, domain.NewID("cmd"), superbot.CommandConfirmGoal, map[string]any{
		"goal_id": res.GoalID, "draft_digest": rec.Goal.DraftDigest,
	}); err != nil {
		t.Fatalf("confirm: %v", err)
	}
	paused := e.waitGoal(t, res.GoalID, func(r *superbotGoalRecord) bool {
		return r.Goal.State == superbot.GoalStatePaused && r.Goal.TicketID != "" && r.Goal.AttemptID != "" && r.Goal.SessionID == ""
	})
	goalID := res.GoalID
	oldAttempt := paused.Goal.AttemptID
	oldGen := paused.Generation
	if oldGen < 1 {
		oldGen = 1
	}
	resolveID := superbot.AttemptCommandID(goalID, oldAttempt, oldGen, "resolve")
	startID := superbot.AttemptCommandID(goalID, oldAttempt, oldGen, "start")
	if act, err := e.svc.loadAction(resolveID); err != nil || act == nil || act.State != superbot.ActionStateFailed {
		t.Fatalf("resolve action=%+v err=%v", act, err)
	}
	if act, err := e.svc.loadAction(startID); err != nil || act == nil || act.State != superbot.ActionStatePrepared || act.Result != nil {
		t.Fatalf("start action=%+v err=%v", act, err)
	}
	e.fake.mu.Lock()
	e.fake.resolveFailCode = ""
	e.fake.mu.Unlock()
	if _, err := e.submitCommand(t, goalID, domain.NewID("cmd"), superbot.CommandRetryGoal, map[string]any{"goal_id": goalID}); err != nil {
		t.Fatalf("retry: %v", err)
	}
	active := e.waitGoal(t, goalID, func(r *superbotGoalRecord) bool {
		return r.Goal.State == superbot.GoalStateActive && r.Goal.AttemptID != oldAttempt && r.Generation > oldGen
	})
	if active.Goal.SessionID == "" {
		t.Fatalf("new generation has no session: %+v", active.Goal)
	}
	if got := e.fakeResult(startID); got != nil {
		t.Fatalf("dependent old start got authoritative result: %+v", got)
	}
	for _, id := range e.fakeSubmitted() {
		if id == startID {
			t.Fatalf("dependent old start was submitted during retry")
		}
	}
	if act, err := e.svc.loadAction(startID); err != nil || act == nil || act.State != superbot.ActionStatePrepared || act.Result != nil {
		t.Fatalf("old start action changed after retry: %+v err=%v", act, err)
	}
	oldAt := e.loadAttempt(t, oldAttempt)
	if oldAt == nil || oldAt.State != domain.AttemptCancelled || oldAt.Reason != "start_failed" {
		t.Fatalf("old attempt=%+v", oldAt)
	}
}

func TestSuperBotRetrySkipsDependentActionWhenResolveFailsDuringPreflight(t *testing.T) {
	e := newSBTestEnv(t)
	rec := e.startGoalToActive(t)
	goalID := rec.Goal.GoalID
	oldAttempt, oldGen := rec.Goal.AttemptID, rec.Generation
	if oldGen < 1 {
		oldGen = 1
	}
	resolveID := superbot.AttemptCommandID(goalID, oldAttempt, oldGen, "resolve")
	startID := superbot.AttemptCommandID(goalID, oldAttempt, oldGen, "start")
	e.setExecutorWithoutKick(nil)
	e.rewriteActionState(t, resolveID, superbot.ActionStatePrepared, nil, "")
	e.rewriteActionState(t, startID, superbot.ActionStatePrepared, nil, "")
	e.removeFakeResult(resolveID)
	e.removeFakeResult(startID)
	e.fake.mu.Lock()
	e.fake.resolveFailCode = domain.CodeAgentProtocolError
	e.fake.resolveFailCommandID = resolveID
	e.fake.mu.Unlock()
	e.rewriteInterruptedGoal(t, goalID, oldAttempt, superbot.GoalStatePaused, domain.CodeAgentProtocolError)
	e.setExecutorWithoutKick(e.fake)
	submittedBefore := len(e.fakeSubmitted())
	if _, err := e.submitCommand(t, goalID, domain.NewID("cmd"), superbot.CommandRetryGoal, map[string]any{"goal_id": goalID}); err != nil {
		t.Fatalf("retry: %v", err)
	}
	active := e.waitGoal(t, goalID, func(r *superbotGoalRecord) bool {
		return r.Goal.State == superbot.GoalStateActive && r.Goal.AttemptID != oldAttempt && r.Generation > oldGen
	})
	if active.Goal.SessionID == "" {
		t.Fatalf("new generation has no session: %+v", active.Goal)
	}
	resolveAct, err := e.svc.loadAction(resolveID)
	if err != nil || resolveAct == nil || resolveAct.State != superbot.ActionStateFailed || resolveAct.Result == nil || resolveAct.Result.ReasonCode != domain.CodeAgentProtocolError {
		t.Fatalf("resolve action=%+v err=%v", resolveAct, err)
	}
	startAct, err := e.svc.loadAction(startID)
	if err != nil || startAct == nil || startAct.State != superbot.ActionStatePrepared || startAct.Result != nil {
		t.Fatalf("start action=%+v err=%v", startAct, err)
	}
	if got := e.fakeResult(startID); got != nil {
		t.Fatalf("dependent old start got authoritative result: %+v", got)
	}
	for _, id := range e.fakeSubmitted()[submittedBefore:] {
		if id == startID {
			t.Fatalf("dependent old start was submitted after resolve failed")
		}
	}
	oldAt := e.loadAttempt(t, oldAttempt)
	if oldAt == nil || oldAt.State != domain.AttemptCancelled || oldAt.Reason != "start_failed" {
		t.Fatalf("old attempt=%+v", oldAt)
	}
}

func TestSuperBotRecoverPreparedStartReadOnlyBoundary(t *testing.T) {
	prepare := func(t *testing.T, state string, seedAccepted bool) (*sbTestEnv, *superbotGoalRecord, string, string, string) {
		t.Helper()
		e := newSBTestEnv(t)
		e.svc.sbCmdTimeout = 150 * time.Millisecond
		rec := e.startGoalToActive(t)
		goalID := rec.Goal.GoalID
		oldSession, oldAttempt, oldGen := rec.Goal.SessionID, rec.Goal.AttemptID, rec.Generation
		if oldGen < 1 {
			oldGen = 1
		}
		startID := superbot.AttemptCommandID(goalID, oldAttempt, oldGen, "start")
		e.setExecutorWithoutKick(nil)
		e.rewriteActionState(t, startID, state, nil, "")
		e.removeFakeResult(startID)
		if seedAccepted {
			e.fake.mu.Lock()
			e.fake.results[startID] = &superbot.CommandAck{
				CommandID:  startID,
				Status:     domain.CommandAccepted,
				ResultJSON: []byte(`{"command_id":"` + startID + `","status":"accepted"}`),
			}
			e.fake.mu.Unlock()
		}
		e.rewriteInterruptedGoal(t, goalID, oldAttempt, superbot.GoalStateStarting, "")
		if err := e.svc.recoverSuperbotOnOpen(); err != nil {
			t.Fatalf("recoverSuperbotOnOpen: %v", err)
		}
		paused := e.waitGoal(t, goalID, func(r *superbotGoalRecord) bool {
			return r.Goal.State == superbot.GoalStatePaused && r.Goal.ReasonCode == domain.CodeSuperBotInterrupted
		})
		if paused.Goal.SessionID != "" || paused.Goal.AttemptID != oldAttempt {
			t.Fatalf("paused goal=%+v", paused.Goal)
		}
		return e, paused, goalID, oldSession, startID
	}
	for _, tc := range []struct {
		name         string
		state        string
		seedAccepted bool
	}{
		{name: "prepared_not_found", state: superbot.ActionStatePrepared},
		{name: "pending_not_found", state: superbot.ActionStatePending},
		{name: "pending_accepted", state: superbot.ActionStatePending, seedAccepted: true},
		{name: "prepared_accepted", state: superbot.ActionStatePrepared, seedAccepted: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			e, paused, goalID, _, startID := prepare(t, tc.state, tc.seedAccepted)
			version := paused.Goal.Version
			submittedBefore := len(e.fakeSubmitted())
			sessionsBefore := e.fakeSessionCount()
			e.svc.SetSuperBotExecutor(e.fake)
			time.Sleep(350 * time.Millisecond)
			after, err := e.svc.loadGoal(goalID)
			if err != nil || after == nil {
				t.Fatalf("load goal: %v", err)
			}
			if after.Goal.State != superbot.GoalStatePaused || after.Goal.ReasonCode != domain.CodeSuperBotInterrupted ||
				after.Goal.SessionID != "" || after.Goal.Version != version {
				t.Fatalf("recovery mutated interrupted goal: %+v want version=%d", after.Goal, version)
			}
			if got := len(e.fakeSubmitted()); got != submittedBefore {
				t.Fatalf("recovery submitted new node commands: before=%d after=%d submitted=%v", submittedBefore, got, e.fakeSubmitted())
			}
			if got := e.fakeSessionCount(); got != sessionsBefore {
				t.Fatalf("recovery created session: before=%d after=%d", sessionsBefore, got)
			}
			act, err := e.svc.loadAction(startID)
			if err != nil || act == nil || act.State != tc.state || act.Result != nil {
				t.Fatalf("start action=%+v err=%v", act, err)
			}
			ack := e.fakeResult(startID)
			if tc.seedAccepted && (ack == nil || ack.Status != domain.CommandAccepted) {
				t.Fatalf("accepted result changed: %+v", ack)
			}
			if !tc.seedAccepted && ack != nil {
				t.Fatalf("start got fabricated result: %+v", ack)
			}
		})
	}
}

func TestSuperBotRecoverCompletedStartRequiresRunningSession(t *testing.T) {
	for _, tc := range []struct {
		name   string
		mutate func(e *sbTestEnv, sessionID string)
	}{
		{name: "exited", mutate: func(e *sbTestEnv, sid string) {
			e.fake.mu.Lock()
			e.fake.sessions[sid].State = domain.IncarnationExited
			e.fake.mu.Unlock()
		}},
		{name: "failed", mutate: func(e *sbTestEnv, sid string) {
			e.fake.mu.Lock()
			e.fake.sessions[sid].State = domain.IncarnationFailed
			e.fake.mu.Unlock()
		}},
		{name: "not_found", mutate: func(e *sbTestEnv, sid string) {
			e.fake.mu.Lock()
			delete(e.fake.sessions, sid)
			e.fake.mu.Unlock()
		}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			e := newSBTestEnv(t)
			rec := e.startGoalToActive(t)
			goalID := rec.Goal.GoalID
			oldSession, oldAttempt := rec.Goal.SessionID, rec.Goal.AttemptID
			e.setExecutorWithoutKick(nil)
			tc.mutate(e, oldSession)
			e.rewriteInterruptedGoal(t, goalID, oldAttempt, superbot.GoalStateStarting, "")
			if err := e.svc.recoverSuperbotOnOpen(); err != nil {
				t.Fatalf("recoverSuperbotOnOpen: %v", err)
			}
			paused := e.waitGoal(t, goalID, func(r *superbotGoalRecord) bool {
				return r.Goal.State == superbot.GoalStatePaused && r.Goal.ReasonCode == domain.CodeSuperBotInterrupted
			})
			version := paused.Goal.Version
			submittedBefore := len(e.fakeSubmitted())
			e.svc.SetSuperBotExecutor(e.fake)
			time.Sleep(250 * time.Millisecond)
			after, err := e.svc.loadGoal(goalID)
			if err != nil || after == nil {
				t.Fatalf("load goal: %v", err)
			}
			if after.Goal.State != superbot.GoalStatePaused || after.Goal.ReasonCode != domain.CodeSuperBotInterrupted ||
				after.Goal.SessionID != "" || after.Goal.Version != version {
				t.Fatalf("recovery activated non-running session: %+v", after.Goal)
			}
			if got := len(e.fakeSubmitted()); got != submittedBefore {
				t.Fatalf("recovery submitted commands for non-running session: %v", e.fakeSubmitted())
			}
		})
	}
}

func TestSuperBotRecoverConfirmedRunningStartContinuesMissingLease(t *testing.T) {
	e := newSBTestEnv(t)
	rec := e.startGoalToActive(t)
	goalID := rec.Goal.GoalID
	oldSession, oldAttempt, oldGen := rec.Goal.SessionID, rec.Goal.AttemptID, rec.Generation
	if oldGen < 1 {
		oldGen = 1
	}
	startID := superbot.AttemptCommandID(goalID, oldAttempt, oldGen, "start")
	leaseID := superbot.AttemptCommandID(goalID, oldAttempt, oldGen, "lease:1")
	e.setExecutorWithoutKick(nil)
	e.rewriteActionState(t, startID, superbot.ActionStatePrepared, nil, "")
	e.rewriteActionState(t, leaseID, superbot.ActionStatePrepared, nil, oldSession)
	e.removeFakeResult(leaseID)
	e.rewriteInterruptedGoal(t, goalID, oldAttempt, superbot.GoalStateStarting, "")
	if err := e.svc.recoverSuperbotOnOpen(); err != nil {
		t.Fatalf("recoverSuperbotOnOpen: %v", err)
	}
	paused := e.waitGoal(t, goalID, func(r *superbotGoalRecord) bool {
		return r.Goal.State == superbot.GoalStatePaused && r.Goal.ReasonCode == domain.CodeSuperBotInterrupted
	})
	if paused.Goal.SessionID != "" || paused.Goal.AttemptID != oldAttempt {
		t.Fatalf("paused goal=%+v", paused.Goal)
	}
	submittedBefore := len(e.fakeSubmitted())
	e.svc.SetSuperBotExecutor(e.fake)
	recovered := e.waitGoal(t, goalID, func(r *superbotGoalRecord) bool {
		return r.Goal.State == superbot.GoalStateActive && r.Goal.SessionID == oldSession && r.Goal.AttemptID == oldAttempt
	})
	if recovered.Generation != oldGen {
		t.Fatalf("recovery generation=%d want=%d", recovered.Generation, oldGen)
	}
	newSubmits := e.fakeSubmitted()[submittedBefore:]
	var leaseSubmitted bool
	for _, id := range newSubmits {
		if id == startID {
			t.Fatalf("recovery submitted second session.start")
		}
		if id == leaseID {
			leaseSubmitted = true
		}
	}
	if !leaseSubmitted {
		t.Fatalf("recovery did not submit persisted lease envelope: %v", newSubmits)
	}
	startAct, err := e.svc.loadAction(startID)
	if err != nil || startAct == nil || startAct.State != superbot.ActionStateCompleted || startAct.Result == nil || startAct.Result.SessionID != oldSession {
		t.Fatalf("start action after recovery=%+v err=%v", startAct, err)
	}
	leaseAct, err := e.svc.loadAction(leaseID)
	if err != nil || leaseAct == nil || leaseAct.State != superbot.ActionStateCompleted || leaseAct.Result == nil || leaseAct.Result.LeaseID == "" {
		t.Fatalf("lease action after recovery=%+v err=%v", leaseAct, err)
	}
	lv := e.leaseSnapshot(leaseAct.Result.LeaseID)
	if lv == nil || lv.State != domain.LeaseStateActive || lv.SessionID != oldSession || lv.AttemptID != oldAttempt {
		t.Fatalf("recovery lease=%+v", lv)
	}
	acts, err := e.svc.listActions(goalID, 0)
	if err != nil {
		t.Fatal(err)
	}
	startCount := 0
	for _, a := range acts {
		if a == nil {
			continue
		}
		if a.ActionID == startID {
			startCount++
		}
		if a.Kind == "release" || a.Kind == "cleanup" {
			t.Fatalf("successful recovery released/cleaned lease: %+v", a)
		}
	}
	if startCount != 1 {
		t.Fatalf("start action count=%d want 1", startCount)
	}
	at := e.loadAttempt(t, oldAttempt)
	if at == nil || at.State != domain.AttemptRunning || at.PrimarySessionID != oldSession || len(at.LeaseRefs) != 1 {
		t.Fatalf("attempt after recovery=%+v", at)
	}
}

func TestSuperBotRecoverLabelMismatchStopsSessionAndPauses(t *testing.T) {
	e := newSBTestEnv(t)
	rec := e.startGoalToActive(t)
	goalID := rec.Goal.GoalID
	oldSession, oldAttempt, oldGen := rec.Goal.SessionID, rec.Goal.AttemptID, rec.Generation
	if oldGen < 1 {
		oldGen = 1
	}
	startID := superbot.AttemptCommandID(goalID, oldAttempt, oldGen, "start")
	stopID := superbot.AttemptCommandID(goalID, oldAttempt, oldGen, "stop")
	e.setExecutorWithoutKick(nil)
	e.fake.mu.Lock()
	e.fake.sessions[oldSession].ModelLabel = "wrong-model"
	e.fake.mu.Unlock()
	e.rewriteInterruptedGoal(t, goalID, oldAttempt, superbot.GoalStateStarting, "")
	if err := e.svc.recoverSuperbotOnOpen(); err != nil {
		t.Fatalf("recoverSuperbotOnOpen: %v", err)
	}
	e.waitGoal(t, goalID, func(r *superbotGoalRecord) bool {
		return r.Goal.State == superbot.GoalStatePaused && r.Goal.ReasonCode == domain.CodeSuperBotInterrupted
	})
	submittedBefore := len(e.fakeSubmitted())
	e.svc.SetSuperBotExecutor(e.fake)
	paused := e.waitGoal(t, goalID, func(r *superbotGoalRecord) bool {
		return r.Goal.State == superbot.GoalStatePaused && r.Goal.ReasonCode == domain.CodeModelLabelMismatch
	})
	if paused.Goal.SessionID != "" || paused.Goal.AttemptID != oldAttempt {
		t.Fatalf("mismatch paused goal=%+v", paused.Goal)
	}
	stopAct, err := e.svc.loadAction(stopID)
	if err != nil || stopAct == nil || stopAct.State != superbot.ActionStateCompleted {
		t.Fatalf("stop action=%+v err=%v", stopAct, err)
	}
	newSubmits := e.fakeSubmitted()[submittedBefore:]
	var stopSubmitted bool
	for _, id := range newSubmits {
		if id == startID {
			t.Fatalf("label mismatch recovery started second session")
		}
		if id == stopID {
			stopSubmitted = true
		}
	}
	if !stopSubmitted {
		t.Fatalf("label mismatch recovery did not submit stop: %v", newSubmits)
	}
	e.fake.mu.Lock()
	sess := e.fake.sessions[oldSession]
	e.fake.mu.Unlock()
	if sess == nil || sess.State != domain.IncarnationExited {
		t.Fatalf("mismatched session after recovery=%+v", sess)
	}
}

func TestSuperBotRetryDraftSkipsPromptAfterFailedStart(t *testing.T) {
	e := newSBTestEnv(t)
	e.fake.mu.Lock()
	e.fake.draftAssistant = validDraftJSON([]string{e.nodeID})
	e.fake.mu.Unlock()
	res, err := e.submitCommand(t, "", domain.NewID("cmd"), superbot.CommandSubmitGoal, map[string]any{
		"raw_goal": "修复登录失败", "agent_preference": "codex",
	})
	if err != nil {
		t.Fatalf("submit: %v", err)
	}
	rec := e.waitGoal(t, res.GoalID, func(r *superbotGoalRecord) bool {
		return r.Goal.State == superbot.GoalStateAwaitingConfirmation && r.Goal.Draft != nil
	})
	goalID := res.GoalID
	if rec.Goal.DraftRunSeq != 1 {
		t.Fatalf("draft_run_seq=%d want 1", rec.Goal.DraftRunSeq)
	}
	startID := superbot.DraftCommandID(goalID, 1, "start")
	promptID := superbot.DraftCommandID(goalID, 1, "prompt")
	e.setExecutorWithoutKick(nil)
	e.rewriteActionState(t, startID, superbot.ActionStateFailed, &superbotActionResult{Status: domain.CommandFailed, ReasonCode: domain.CodeAgentProtocolError}, "")
	e.rewriteActionState(t, promptID, superbot.ActionStatePrepared, nil, "")
	e.removeFakeResult(promptID)
	if err := e.svc.runOp(context.Background(), "test.pause_draft", func(tx *sql.Tx) (bool, *domain.Error, error) {
		cur, err := loadGoalTX(context.Background(), tx, goalID)
		if err != nil || cur == nil {
			return false, nil, err
		}
		now := domain.NowMillis(e.svc.clock)
		cur.Goal.State = superbot.GoalStatePaused
		cur.Goal.ReasonCode = domain.CodeGoalDraftInvalid
		cur.Goal.Version++
		cur.Goal.UpdatedAt = now
		if err := saveGoalTX(context.Background(), tx, cur, now); err != nil {
			return false, nil, err
		}
		return true, nil, nil
	}); err != nil {
		t.Fatalf("pause draft goal: %v", err)
	}
	e.setExecutorWithoutKick(e.fake)
	submittedBefore := len(e.fakeSubmitted())
	if _, err := e.submitCommand(t, goalID, domain.NewID("cmd"), superbot.CommandRetryGoal, map[string]any{"goal_id": goalID}); err != nil {
		t.Fatalf("retry: %v", err)
	}
	updated := e.waitGoal(t, goalID, func(r *superbotGoalRecord) bool {
		return r.Goal.State == superbot.GoalStateAwaitingConfirmation && r.Goal.DraftRunSeq == 2 && r.Goal.Draft != nil
	})
	if updated.Goal.DraftDigest == "" {
		t.Fatalf("new draft missing digest: %+v", updated.Goal)
	}
	promptAct, err := e.svc.loadAction(promptID)
	if err != nil || promptAct == nil || promptAct.State != superbot.ActionStatePrepared || promptAct.Result != nil {
		t.Fatalf("old draft prompt action=%+v err=%v", promptAct, err)
	}
	if got := e.fakeResult(promptID); got != nil {
		t.Fatalf("dependent old draft prompt got result: %+v", got)
	}
	for _, id := range e.fakeSubmitted()[submittedBefore:] {
		if id == promptID {
			t.Fatalf("dependent old draft prompt submitted after start failed")
		}
	}
}

func TestSuperBotSecondRetryNotBlockedByStaleIgnoredStart(t *testing.T) {
	e := newSBTestEnv(t)
	e.fake.mu.Lock()
	e.fake.draftAssistant = validDraftJSON([]string{e.nodeID})
	e.fake.resolveFailCode = domain.CodeAgentProtocolError
	e.fake.mu.Unlock()
	res, err := e.submitCommand(t, "", domain.NewID("cmd"), superbot.CommandSubmitGoal, map[string]any{
		"raw_goal": "修复登录失败", "agent_preference": "codex",
	})
	if err != nil {
		t.Fatalf("submit: %v", err)
	}
	rec := e.waitGoal(t, res.GoalID, func(r *superbotGoalRecord) bool {
		return r.Goal.State == superbot.GoalStateAwaitingConfirmation
	})
	goalID := res.GoalID
	if _, err := e.submitCommand(t, goalID, domain.NewID("cmd"), superbot.CommandConfirmGoal, map[string]any{
		"goal_id": goalID, "draft_digest": rec.Goal.DraftDigest,
	}); err != nil {
		t.Fatalf("confirm: %v", err)
	}
	paused1 := e.waitGoal(t, goalID, func(r *superbotGoalRecord) bool {
		return r.Goal.State == superbot.GoalStatePaused && r.Goal.TicketID != "" && r.Goal.AttemptID != "" && r.Goal.SessionID == ""
	})
	attempt1, gen1 := paused1.Goal.AttemptID, paused1.Generation
	if gen1 < 1 {
		gen1 = 1
	}
	startID1 := superbot.AttemptCommandID(goalID, attempt1, gen1, "start")
	if act, err := e.svc.loadAction(startID1); err != nil || act == nil || act.State != superbot.ActionStatePrepared || act.Result != nil {
		t.Fatalf("gen1 start action=%+v err=%v", act, err)
	}
	if _, err := e.submitCommand(t, goalID, domain.NewID("cmd"), superbot.CommandRetryGoal, map[string]any{"goal_id": goalID}); err != nil {
		t.Fatalf("retry1: %v", err)
	}
	paused2 := e.waitGoal(t, goalID, func(r *superbotGoalRecord) bool {
		return r.Goal.State == superbot.GoalStatePaused && r.Goal.TicketID != "" && r.Goal.AttemptID != "" &&
			r.Goal.AttemptID != attempt1 && r.Goal.SessionID == ""
	})
	attempt2, gen2 := paused2.Goal.AttemptID, paused2.Generation
	if gen2 != gen1+1 {
		t.Fatalf("generation after retry1=%d want=%d", gen2, gen1+1)
	}
	startID2 := superbot.AttemptCommandID(goalID, attempt2, gen2, "start")
	if act, err := e.svc.loadAction(startID2); err != nil || act != nil {
		t.Fatalf("gen2 start action=%+v err=%v, want nil because resolve failed first", act, err)
	}
	e.fake.mu.Lock()
	e.fake.resolveFailCode = ""
	e.fake.mu.Unlock()
	submittedBefore := len(e.fakeSubmitted())
	retry2, err := e.submitCommand(t, goalID, domain.NewID("cmd"), superbot.CommandRetryGoal, map[string]any{"goal_id": goalID})
	if err != nil {
		t.Fatalf("retry2: %v", err)
	}
	if retry2.ActionState == "pending" {
		t.Fatalf("retry2 blocked by stale ignored prepared action: %+v", retry2)
	}
	active := e.waitGoal(t, goalID, func(r *superbotGoalRecord) bool {
		return r.Goal.State == superbot.GoalStateActive && r.Goal.AttemptID != attempt2 && r.Generation > gen2
	})
	if active.Goal.SessionID == "" {
		t.Fatalf("generation3 active goal missing session: %+v", active.Goal)
	}
	if got := e.fakeResult(startID1); got != nil {
		t.Fatalf("stale gen1 start got result: %+v", got)
	}
	if act, err := e.svc.loadAction(startID1); err != nil || act == nil || act.State != superbot.ActionStatePrepared || act.Result != nil {
		t.Fatalf("stale gen1 start action=%+v err=%v", act, err)
	}
	if got := e.fakeResult(startID2); got != nil {
		t.Fatalf("gen2 start got result: %+v", got)
	}
	for _, id := range e.fakeSubmitted()[submittedBefore:] {
		if id == startID1 || id == startID2 {
			t.Fatalf("stale start %s submitted during retry2", id)
		}
	}
	for _, attemptID := range []string{attempt1, attempt2} {
		at := e.loadAttempt(t, attemptID)
		if at == nil || at.State != domain.AttemptCancelled || at.Reason != "start_failed" {
			t.Fatalf("old attempt %s=%+v", attemptID, at)
		}
	}
}

func TestSuperBotStartupRetryNotBlockedByStaleDraftPrompt(t *testing.T) {
	e := newSBTestEnv(t)
	e.fake.mu.Lock()
	e.fake.draftAssistant = validDraftJSON([]string{e.nodeID})
	e.fake.mu.Unlock()
	res, err := e.submitCommand(t, "", domain.NewID("cmd"), superbot.CommandSubmitGoal, map[string]any{
		"raw_goal": "修复登录失败", "agent_preference": "codex",
	})
	if err != nil {
		t.Fatalf("submit: %v", err)
	}
	e.waitGoal(t, res.GoalID, func(r *superbotGoalRecord) bool {
		return r.Goal.State == superbot.GoalStateAwaitingConfirmation && r.Goal.Draft != nil
	})
	goalID := res.GoalID
	startID := superbot.DraftCommandID(goalID, 1, "start")
	promptID := superbot.DraftCommandID(goalID, 1, "prompt")
	e.setExecutorWithoutKick(nil)
	e.rewriteActionState(t, startID, superbot.ActionStateFailed, &superbotActionResult{Status: domain.CommandFailed, ReasonCode: domain.CodeAgentProtocolError}, "")
	e.rewriteActionState(t, promptID, superbot.ActionStatePrepared, nil, "")
	e.removeFakeResult(promptID)
	if err := e.svc.runOp(context.Background(), "test.pause_draft", func(tx *sql.Tx) (bool, *domain.Error, error) {
		cur, err := loadGoalTX(context.Background(), tx, goalID)
		if err != nil || cur == nil {
			return false, nil, err
		}
		now := domain.NowMillis(e.svc.clock)
		cur.Goal.State = superbot.GoalStatePaused
		cur.Goal.ReasonCode = domain.CodeGoalDraftInvalid
		cur.Goal.Version++
		cur.Goal.UpdatedAt = now
		if err := saveGoalTX(context.Background(), tx, cur, now); err != nil {
			return false, nil, err
		}
		return true, nil, nil
	}); err != nil {
		t.Fatalf("pause draft goal: %v", err)
	}
	e.setExecutorWithoutKick(e.fake)
	if _, err := e.submitCommand(t, goalID, domain.NewID("cmd"), superbot.CommandRetryGoal, map[string]any{"goal_id": goalID}); err != nil {
		t.Fatalf("draft retry: %v", err)
	}
	draftReady := e.waitGoal(t, goalID, func(r *superbotGoalRecord) bool {
		return r.Goal.State == superbot.GoalStateAwaitingConfirmation && r.Goal.DraftRunSeq == 2 && r.Goal.Draft != nil
	})
	if act, err := e.svc.loadAction(promptID); err != nil || act == nil || act.State != superbot.ActionStatePrepared || act.Result != nil {
		t.Fatalf("stale draft prompt action=%+v err=%v", act, err)
	}
	e.fake.mu.Lock()
	e.fake.resolveFailCode = domain.CodeAgentProtocolError
	e.fake.mu.Unlock()
	if _, err := e.submitCommand(t, goalID, domain.NewID("cmd"), superbot.CommandConfirmGoal, map[string]any{
		"goal_id": goalID, "draft_digest": draftReady.Goal.DraftDigest,
	}); err != nil {
		t.Fatalf("confirm: %v", err)
	}
	paused := e.waitGoal(t, goalID, func(r *superbotGoalRecord) bool {
		return r.Goal.State == superbot.GoalStatePaused && r.Goal.TicketID != "" && r.Goal.AttemptID != "" && r.Goal.SessionID == ""
	})
	attempt1, gen1 := paused.Goal.AttemptID, paused.Generation
	if gen1 < 1 {
		gen1 = 1
	}
	e.fake.mu.Lock()
	e.fake.resolveFailCode = ""
	e.fake.mu.Unlock()
	retry, err := e.submitCommand(t, goalID, domain.NewID("cmd"), superbot.CommandRetryGoal, map[string]any{"goal_id": goalID})
	if err != nil {
		t.Fatalf("startup retry: %v", err)
	}
	if retry.ActionState == "pending" {
		t.Fatalf("startup retry blocked by stale draft prompt: %+v", retry)
	}
	active := e.waitGoal(t, goalID, func(r *superbotGoalRecord) bool {
		return r.Goal.State == superbot.GoalStateActive && r.Goal.AttemptID != attempt1 && r.Generation > gen1
	})
	if active.Goal.SessionID == "" {
		t.Fatalf("active goal missing session: %+v", active.Goal)
	}
	if act, err := e.svc.loadAction(promptID); err != nil || act == nil || act.State != superbot.ActionStatePrepared || act.Result != nil {
		t.Fatalf("stale draft prompt changed after startup retry: %+v err=%v", act, err)
	}
}
