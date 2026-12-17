package e2e

import (
	"context"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/lemonade-app/lemonade/internal/client"
	"github.com/lemonade-app/lemonade/internal/domain"
	lemonadev1 "github.com/lemonade-app/lemonade/internal/protocol/gen/lemonade/v1"
)

type agentE2EEnv struct {
	tmp       string
	authHex   string
	ctrl      *client.Control
	owner     *client.Identity
	node      *client.Node
	spaceID   string
	nodeID    string
	nodeProc  *proc
	fakePath  string
	stateFile string
	logFile   string
	env       []string
}

func startAgentE2E(t *testing.T, extraDaemonArgs ...string) *agentE2EEnv {
	t.Helper()
	tmp := shortDir(t)
	ctrlProc, ctrlSock := startControl(t, tmp)
	_ = ctrlProc
	ctrl := client.DialControl(ctrlSock)
	owner := newIdentity(t, filepath.Join(tmp, "owner-keys"), "dev_owner")
	initRes := mustInitSpace(t, ctrl, owner, "Agents Home")
	spaceID := initRes.GetSpaceId()
	nodeID := "node_agents"
	mustRegisterNode(t, ctrl, owner, spaceID, nodeID, filepath.Join(tmp, "node", "keys"), "Agents Node")
	authHex := hex.EncodeToString(initRes.GetAuthorityPublicKey())

	fakeDir := filepath.Join(tmp, "fake-bin")
	if err := os.MkdirAll(fakeDir, 0o700); err != nil {
		t.Fatal(err)
	}
	for _, name := range []string{"fake-codex", "fake-claude", "fake-opencode"} {
		data, err := os.ReadFile(filepath.Join(binDir, name))
		if err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(fakeDir, name), data, 0o700); err != nil {
			t.Fatal(err)
		}
	}
	stateFile := filepath.Join(tmp, "codex-state.json")
	logFile := filepath.Join(tmp, "codex-log.jsonl")
	claudeAgentsFile := filepath.Join(tmp, "claude-agents.json")
	opencodeListFile := filepath.Join(tmp, "opencode-list.json")
	opencodeExportDir := filepath.Join(tmp, "opencode-export")
	claudeLog := filepath.Join(tmp, "claude-log.txt")
	opencodeLog := filepath.Join(tmp, "opencode-log.txt")
	env := []string{
		"PATH=" + fakeDir + ":" + os.Getenv("PATH"),
		"FAKE_CODEX_STATE_FILE=" + stateFile,
		"FAKE_CODEX_LOG_FILE=" + logFile,
		"FAKE_OPENCODE_LIST_FILE=" + opencodeListFile,
		"FAKE_CLAUDE_LOG_FILE=" + claudeLog,
		"CLAUDE_CONFIG_DIR=" + filepath.Join(tmp, "claude-home"),
		"FAKE_OPENCODE_LOG_FILE=" + opencodeLog,
		"FAKE_CLAUDE_AGENTS_FILE=" + claudeAgentsFile,
		"FAKE_OPENCODE_LIST_FILE=" + opencodeListFile,
		"FAKE_OPENCODE_EXPORT_DIR=" + opencodeExportDir,
		"FAKE_CODEX_SECRET=" + e2eSecret,
		"FAKE_CLAUDE_SECRET=" + e2eSecret,
		"FAKE_OPENCODE_SECRET=" + e2eSecret,
	}
	args := []string{"--codex-bin", filepath.Join(fakeDir, "fake-codex"),
		"--claude-bin", filepath.Join(fakeDir, "fake-claude"),
		"--opencode-bin", filepath.Join(fakeDir, "fake-opencode")}
	args = append(args, extraDaemonArgs...)
	nodeProc, nodeSock := startDaemon(t, tmp, nodeOpts{
		controlSock: ctrlSock, spaceID: spaceID, nodeID: nodeID, authPubHex: authHex,
		extra: args, env: env,
	})
	return &agentE2EEnv{
		tmp: tmp, authHex: authHex, ctrl: ctrl, owner: owner, node: client.DialNode(nodeSock), nodeProc: nodeProc,
		spaceID: spaceID, nodeID: nodeID, stateFile: stateFile, logFile: logFile,
		fakePath: fakeDir, env: env,
	}
}

func (e *agentE2EEnv) readReq(kind, target string) domain.ReadRequest {
	now := time.Now().UnixMilli()
	rr, err := e.owner.SignedReadRequest(domain.SignerKindDevice, e.spaceID, domain.TargetServiceNode, kind, target, nil, now, now+int64(5*time.Minute/time.Millisecond))
	if err != nil {
		panic(err)
	}
	return rr
}

func signedCmd(t *testing.T, dev *client.Identity, spaceID, nodeID, cmdType, sessionID, incarnationID, state string, epoch uint64, payload []byte) domain.CommandEnvelope {
	t.Helper()
	now := time.Now().UnixMilli()
	env, err := dev.SignedCommand(spaceID, domain.NewID("cmd"), cmdType,
		domain.CommandTarget{NodeID: nodeID, SessionID: sessionID, IncarnationID: incarnationID},
		domain.CommandPreconditions{Epoch: epoch, State: state}, payload, now, now+5*60*1000)
	if err != nil {
		t.Fatal(err)
	}
	return env
}

func (e *agentE2EEnv) startCodex(t *testing.T, behavior, scenario string) (string, string, *lemonadev1.SubmitCommandResponse) {
	t.Helper()
	cfg := map[string]any{"cwd": "/tmp", "model": behavior}
	if scenario != "" {
		var extra map[string]any
		if err := json.Unmarshal([]byte(scenario), &extra); err != nil {
			t.Fatal(err)
		}
		for k, v := range extra {
			cfg[k] = v
		}
	}
	raw, err := json.Marshal(cfg)
	if err != nil {
		t.Fatal(err)
	}
	env := signedCmd(t, e.owner, e.spaceID, e.nodeID, domain.CommandTypeSessionStart, "", "", "", 0,
		domain.EncodeSessionStartPayload(domain.SessionStartPayload{Adapter: "codex", Scenario: raw}))
	res := submitCommand(t, e.node, env)
	if res.GetStatus() != domain.CommandAccepted || res.GetSessionId() == "" {
		t.Fatalf("codex session.start=%+v", res)
	}
	waitFor(t, 8*time.Second, "codex session running", func() (bool, error) {
		s := e.getSession(res.GetSessionId())
		return s != nil && s.GetState() == domain.IncarnationRunning, nil
	})
	return res.GetSessionId(), res.GetIncarnationId(), res
}

func (e *agentE2EEnv) getSession(sessionID string) *lemonadev1.SessionView {
	s, err := e.node.GetSession(context.Background(), e.readReq(domain.RequestKindSession, sessionID), sessionID)
	if err != nil {
		return nil
	}
	return s
}

func (e *agentE2EEnv) snapshot(sessionID string) *lemonadev1.SnapshotView {
	s, err := e.node.GetSnapshot(context.Background(), e.readReq(domain.RequestKindSnapshot, sessionID), sessionID, sessionID)
	if err != nil {
		return nil
	}
	return s
}

func (e *agentE2EEnv) prompt(t *testing.T, sessionID, text string) *lemonadev1.SubmitCommandResponse {
	t.Helper()
	s := e.getSession(sessionID)
	if s == nil {
		t.Fatalf("session %s missing", sessionID)
	}
	env := signedCmd(t, e.owner, e.spaceID, e.nodeID, domain.CommandTypeSessionSend, sessionID, s.GetIncarnationId(), s.GetState(), s.GetEpoch(),
		domain.EncodeSessionSendPromptPayload(domain.SessionSendPromptPayload{Text: text}))
	return submitCommand(t, e.node, env)
}

func (e *agentE2EEnv) resolve(t *testing.T, sessionID, approvalID, decision string) *lemonadev1.SubmitCommandResponse {
	t.Helper()
	s := e.getSession(sessionID)
	if s == nil {
		t.Fatalf("session %s missing", sessionID)
	}
	env := signedCmd(t, e.owner, e.spaceID, e.nodeID, domain.CommandTypeApprovalResolve, sessionID, s.GetIncarnationId(), s.GetState(), s.GetEpoch(),
		domain.EncodeApprovalResolvePayload(domain.ApprovalResolvePayload{ApprovalID: approvalID, Decision: decision}))
	return submitCommand(t, e.node, env)
}

func (e *agentE2EEnv) lifecycle(t *testing.T, cmdType, sessionID string, payload []byte) *lemonadev1.SubmitCommandResponse {
	t.Helper()
	s := e.getSession(sessionID)
	if s == nil {
		t.Fatalf("session %s missing", sessionID)
	}
	env := signedCmd(t, e.owner, e.spaceID, e.nodeID, cmdType, sessionID, s.GetIncarnationId(), s.GetState(), s.GetEpoch(), payload)
	return submitCommand(t, e.node, env)
}

func (e *agentE2EEnv) waitResult(t *testing.T, commandID, want string) *lemonadev1.SubmitCommandResponse {
	t.Helper()
	return waitCommandResult(t, e.node, e.owner, e.spaceID, commandID, want, 10*time.Second)
}

func (e *agentE2EEnv) waitState(sessionID, state string) *lemonadev1.SnapshotView {
	var last *lemonadev1.SnapshotView
	deadline := time.Now().Add(10 * time.Second)
	for time.Now().Before(deadline) {
		last = e.snapshot(sessionID)
		if last != nil && last.GetSession() != nil && last.GetSession().GetState() == state {
			return last
		}
		time.Sleep(20 * time.Millisecond)
	}
	return last
}

func readJSONLines(t *testing.T, path string) []map[string]any {
	t.Helper()
	data, err := os.ReadFile(path)
	if err != nil {
		if os.IsNotExist(err) {
			return nil
		}
		t.Fatal(err)
	}
	var out []map[string]any
	for _, line := range strings.Split(strings.TrimSpace(string(data)), "\n") {
		if line == "" {
			continue
		}
		var m map[string]any
		if err := json.Unmarshal([]byte(line), &m); err != nil {
			t.Fatalf("bad log line %q: %v", line, err)
		}
		out = append(out, m)
	}
	return out
}

func approvalResponses(t *testing.T, path string) []map[string]any {
	t.Helper()
	var out []map[string]any
	for _, line := range readJSONLines(t, path) {
		if line["event"] == "approval_response" {
			if result, ok := line["result"].(map[string]any); ok {
				out = append(out, result)
			}
		}
	}
	return out
}

func TestCodexE2EManagedSession(t *testing.T) {
	e := startAgentE2E(t)

	// Start a plain Codex session through the real daemon binary.
	sid, _, startRes := e.startCodex(t, "fake-plain", "")
	startTerm := e.waitResult(t, startRes.GetCommandId(), domain.CommandCompleted)
	if got := startTerm.GetOutcome(); got != domain.OutcomeCompleted {
		t.Fatalf("codex start outcome=%q", got)
	}
	session := e.getSession(sid)
	if session.GetAdapter() != "codex" || session.GetModelLabel() != "fake-plain" ||
		!strings.HasPrefix(session.GetNativeSessionRef(), "codex:thr-") || session.GetObservedSource() != "" {
		t.Fatalf("codex session=%+v", session)
	}
	if !hasStringE2E(session.GetCapabilities(), domain.CommandTypeSessionInterrupt) ||
		!hasStringE2E(session.GetCapabilities(), adapterCapHistoryDiscover) {
		t.Fatalf("codex capabilities=%v", session.GetCapabilities())
	}
	if effectCount(t, e.tmp) != 0 {
		t.Fatalf("fake_effects=%d", effectCount(t, e.tmp))
	}

	// Send a prompt and wait for the completed assistant result.
	promptRes := e.prompt(t, sid, "hello codex")
	if promptRes.GetStatus() != domain.CommandAccepted {
		t.Fatalf("prompt submit=%+v", promptRes)
	}
	term := e.waitResult(t, promptRes.GetCommandId(), domain.CommandCompleted)
	if term.GetOutcome() != domain.OutcomeCompleted || !strings.Contains(resultJSONString(term, "assistant"), "fake-codex-assistant: hello codex") {
		t.Fatalf("prompt result=%s", term.GetResultJson())
	}
	e.waitState(sid, domain.IncarnationWaitingInput)

	// Command execution approval: start a fresh session whose thread behavior is the approval scenario.
	toolSid, _, _ := e.startCodex(t, "fake-approve", "")
	toolRes := e.prompt(t, toolSid, "approve me")
	if toolRes.GetStatus() != domain.CommandAccepted {
		t.Fatalf("tool prompt submit=%+v", toolRes)
	}
	var snap *lemonadev1.SnapshotView
	waitFor(t, 10*time.Second, "pending approval", func() (bool, error) {
		snap = e.snapshot(toolSid)
		return snap != nil && snap.GetSession().GetState() == domain.IncarnationWaitingApproval &&
			len(snap.GetPendingApprovals()) == 1, nil
	})
	apprID := snap.GetPendingApprovals()[0].GetApprovalId()
	if snap.GetPendingApprovals()[0].GetToolCallId() != "appr-1" ||
		!strings.Contains(snap.GetPendingApprovals()[0].GetActionSummary(), "Run demo command") {
		t.Fatalf("approval=%+v", snap.GetPendingApprovals()[0])
	}
	approveRes := e.resolve(t, toolSid, apprID, "approve")
	if approveRes.GetStatus() != domain.CommandAccepted {
		t.Fatalf("approve submit=%+v", approveRes)
	}
	if term := e.waitResult(t, approveRes.GetCommandId(), domain.CommandCompleted); term.GetOutcome() != domain.OutcomeCompleted {
		t.Fatalf("approve result=%s", term.GetResultJson())
	}
	e.waitState(toolSid, domain.IncarnationWaitingInput)
	responses := approvalResponses(t, e.logFile)
	if len(responses) != 1 || responses[0]["decision"] != "accept" {
		t.Fatalf("approval responses=%v", responses)
	}
	if effectCount(t, e.tmp) != 0 {
		t.Fatalf("managed codex wrote fake_effects=%d", effectCount(t, e.tmp))
	}

	// Deny continues the turn with the CLI's denial output.
	denySid, _, _ := e.startCodex(t, "fake-command", "")
	e.prompt(t, denySid, "deny me")
	e.waitState(denySid, domain.IncarnationWaitingApproval)
	denySnap := e.snapshot(denySid)
	denyID := denySnap.GetPendingApprovals()[0].GetApprovalId()
	denyRes := e.resolve(t, denySid, denyID, "deny")
	if denyRes.GetStatus() != domain.CommandAccepted {
		t.Fatalf("deny submit=%+v", denyRes)
	}
	if term := e.waitResult(t, denyRes.GetCommandId(), domain.CommandCompleted); term.GetOutcome() != domain.OutcomeCompleted {
		t.Fatalf("deny result=%s", term.GetResultJson())
	}
	e.waitState(denySid, domain.IncarnationWaitingInput)
	responses = approvalResponses(t, e.logFile)
	foundDecline := false
	for _, r := range responses {
		if r["decision"] == "decline" {
			foundDecline = true
		}
	}
	if !foundDecline {
		t.Fatalf("no decline response in %v", responses)
	}

	// Consecutive approvals in one turn.
	twoSid, _, _ := e.startCodex(t, "fake-two", "")
	firstPrompt := e.prompt(t, twoSid, "two approvals")
	if firstPrompt.GetStatus() != domain.CommandAccepted {
		t.Fatalf("two prompt submit=%+v", firstPrompt)
	}
	e.waitState(twoSid, domain.IncarnationWaitingApproval)
	firstID := e.snapshot(twoSid).GetPendingApprovals()[0].GetApprovalId()
	firstRes := e.resolve(t, twoSid, firstID, "approve")
	secondTerm := e.waitResult(t, firstRes.GetCommandId(), domain.CommandCompleted)
	secondID := resultJSONString(secondTerm, "approval_id")
	if secondID == "" || secondID == firstID || resultJSONString(secondTerm, "state") != domain.IncarnationWaitingApproval {
		t.Fatalf("consecutive result=%s", secondTerm.GetResultJson())
	}
	e.waitState(twoSid, domain.IncarnationWaitingApproval)
	secondSnap := e.snapshot(twoSid)
	if len(secondSnap.GetPendingApprovals()) != 1 || secondSnap.GetPendingApprovals()[0].GetApprovalId() != secondID {
		t.Fatalf("second approvals=%+v", secondSnap.GetPendingApprovals())
	}
	secondRes := e.resolve(t, twoSid, secondID, "deny")
	if secondRes.GetStatus() != domain.CommandAccepted {
		t.Fatalf("second resolve=%+v", secondRes)
	}
	if term := e.waitResult(t, secondRes.GetCommandId(), domain.CommandCompleted); term.GetOutcome() != domain.OutcomeCompleted {
		t.Fatalf("second resolve result=%s", term.GetResultJson())
	}
	e.waitState(twoSid, domain.IncarnationWaitingInput)
}

func TestCodexE2EApprovalMethodsAndLifecycle(t *testing.T) {
	e := startAgentE2E(t)
	cases := []struct {
		behavior string
		decision string
		check    func(map[string]any) bool
	}{
		{"fake-file", "approve", func(r map[string]any) bool { return r["decision"] == "accept" }},
		{"fake-file", "deny", func(r map[string]any) bool { return r["decision"] == "decline" }},
		{"fake-permissions", "approve", func(r map[string]any) bool {
			perms, _ := r["permissions"].(map[string]any)
			return r["decision"] == nil && len(perms) > 0 && r["scope"] == "turn"
		}},
		{"fake-permissions", "deny", func(r map[string]any) bool {
			perms, _ := r["permissions"].(map[string]any)
			return r["decision"] == nil && len(perms) == 0 && r["scope"] == "turn"
		}},
		{"fake-legacy-exec", "approve", func(r map[string]any) bool { return r["decision"] == "approved" }},
		{"fake-legacy-patch", "deny", func(r map[string]any) bool {
			d, _ := r["decision"].(map[string]any)
			_, denied := d["denied"]
			return denied
		}},
		{"fake-legacy-exec", "deny", func(r map[string]any) bool {
			d, _ := r["decision"].(map[string]any)
			_, denied := d["denied"]
			return denied
		}},
	}
	for i, tc := range cases {
		sid, _, _ := e.startCodex(t, tc.behavior, "")
		res := e.prompt(t, sid, fmt.Sprintf("case-%d", i))
		if res.GetStatus() != domain.CommandAccepted {
			t.Fatalf("case %s prompt=%+v", tc.behavior, res)
		}
		e.waitState(sid, domain.IncarnationWaitingApproval)
		apprID := e.snapshot(sid).GetPendingApprovals()[0].GetApprovalId()
		resolveRes := e.resolve(t, sid, apprID, tc.decision)
		if resolveRes.GetStatus() != domain.CommandAccepted {
			t.Fatalf("case %s %s resolve=%+v", tc.behavior, tc.decision, resolveRes)
		}
		if term := e.waitResult(t, resolveRes.GetCommandId(), domain.CommandCompleted); term.GetOutcome() != domain.OutcomeCompleted {
			t.Fatalf("case %s %s result=%s", tc.behavior, tc.decision, term.GetResultJson())
		}
		e.waitState(sid, domain.IncarnationWaitingInput)
		responses := approvalResponses(t, e.logFile)
		if len(responses) == 0 || !tc.check(responses[len(responses)-1]) {
			t.Fatalf("case %s %s response=%v", tc.behavior, tc.decision, responses[len(responses)-1])
		}
	}

	// Stop enters exited; resume creates a new incarnation and reuses the Codex thread.
	sid, oldInc, _ := e.startCodex(t, "fake-plain", "")
	stopRes := e.lifecycle(t, domain.CommandTypeSessionStop, sid, domain.EncodeSessionStopPayload(domain.SessionStopPayload{Reason: "user"}))
	if stopRes.GetStatus() != domain.CommandAccepted {
		t.Fatalf("stop submit=%+v", stopRes)
	}
	if term := e.waitResult(t, stopRes.GetCommandId(), domain.CommandCompleted); resultJSONString(term, "state") != domain.IncarnationExited {
		t.Fatalf("stop result=%s", term.GetResultJson())
	}
	e.waitState(sid, domain.IncarnationExited)
	resumeRes := e.lifecycle(t, domain.CommandTypeSessionResume, sid, domain.EncodeSessionResumePayload())
	if resumeRes.GetStatus() != domain.CommandAccepted {
		t.Fatalf("resume submit=%+v", resumeRes)
	}
	resumeTerm := e.waitResult(t, resumeRes.GetCommandId(), domain.CommandCompleted)
	if resultJSONString(resumeTerm, "state") != domain.IncarnationRunning || resultJSONString(resumeTerm, "incarnation_id") == oldInc {
		t.Fatalf("resume result=%s oldInc=%s", resumeTerm.GetResultJson(), oldInc)
	}
	e.waitState(sid, domain.IncarnationRunning)
	promptRes := e.prompt(t, sid, "after resume")
	if term := e.waitResult(t, promptRes.GetCommandId(), domain.CommandCompleted); !strings.Contains(resultJSONString(term, "assistant"), "after resume") {
		t.Fatalf("post-resume prompt result=%s", term.GetResultJson())
	}

	// Interrupt a session waiting approval and observe the new epoch.
	intSid, _, _ := e.startCodex(t, "fake-command", "")
	e.prompt(t, intSid, "interrupt me")
	e.waitState(intSid, domain.IncarnationWaitingApproval)
	before := e.getSession(intSid).GetEpoch()
	intRes := e.lifecycle(t, domain.CommandTypeSessionInterrupt, intSid, domain.EncodeSessionInterruptPayload())
	if intRes.GetStatus() != domain.CommandAccepted {
		t.Fatalf("interrupt submit=%+v", intRes)
	}
	if term := e.waitResult(t, intRes.GetCommandId(), domain.CommandCompleted); resultJSONString(term, "state") != domain.IncarnationWaitingInput ||
		int64(resultJSONNumber(term, "epoch")) != int64(before)+1 {
		t.Fatalf("interrupt result=%s before=%d", term.GetResultJson(), before)
	}
	e.waitState(intSid, domain.IncarnationWaitingInput)

	// Unsupported capability and missing CLI rejection.
	badStart := signedCmd(t, e.owner, e.spaceID, e.nodeID, domain.CommandTypeSessionStart, "", "", "", 0,
		domain.EncodeSessionStartPayload(domain.SessionStartPayload{Adapter: "missing-cli"}))
	if res := mustRejectE2E(t, e.node, badStart); res.GetReasonCode() != domain.CodeUnsupportedCapability {
		t.Fatalf("missing adapter=%+v", res)
	}
}

func TestAgentsE2EObservedAndProbe(t *testing.T) {
	e := startAgentE2E(t)

	agents, err := e.node.ListAgents(context.Background(), e.readReq(domain.RequestKindListAgents, e.nodeID))
	if err != nil {
		t.Fatalf("ListAgents: %v", err)
	}
	if len(agents) != 3 || agents[0].GetAgent() != "claude" || agents[1].GetAgent() != "codex" || agents[2].GetAgent() != "opencode" {
		t.Fatalf("agents=%+v", agents)
	}
	for _, a := range agents {
		if a.GetStatus() != adapterStatusAvailable || !a.GetInstalled() || !a.GetAvailable() ||
			a.GetModelSelection() != "cli_default" {
			t.Fatalf("agent %s=%+v", a.GetAgent(), a)
		}
		if a.GetAgent() != "claude" && len(a.GetModels()) == 0 {
			t.Fatalf("agent %s has no models", a.GetAgent())
		}
	}
	codexAgent := agents[1]
	if codexAgent.GetVersion() != "codex-cli 0.178.0-fake" || !strings.Contains(codexAgent.GetRestrictions()[0], "app_server") {
		t.Fatalf("codex agent=%+v", codexAgent)
	}

	// fake CLI fixtures: Codex state from a session, Claude JSONL, OpenCode list/export.
	sid, _, _ := e.startCodex(t, "fake-plain", "")
	e.prompt(t, sid, "observe me")
	e.waitState(sid, domain.IncarnationWaitingInput)
	t.Setenv("CLAUDE_CONFIG_DIR", filepath.Join(e.tmp, "claude-home"))
	claudeDir := filepath.Join(e.tmp, "claude-home", "projects", "demo")
	if err := os.MkdirAll(claudeDir, 0o700); err != nil {
		t.Fatal(err)
	}
	claudeJSONL := filepath.Join(claudeDir, "c-session-1.jsonl")
	claudeLine := `{"type":"session","sessionId":"c-session-1","cwd":"/tmp/c"}
{"type":"user","message":{"content":"hello from claude"},"timestamp":"2026-12-17T10:00:00.000Z"}
{"type":"assistant","message":{"content":[{"type":"text","text":"claude reply"}]},"timestamp":"2026-12-17T10:00:01.000Z"}`
	if err := os.WriteFile(claudeJSONL, []byte(claudeLine+"\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	opencodeList := filepath.Join(e.tmp, "opencode-list.json")
	if err := os.WriteFile(opencodeList, []byte(`[{"id":"o-session-1","title":"OpenCode One","cwd":"/tmp/o","modelID":"fake/opencode-model","time":{"updated":1765960800000},"parentID":""}]`), 0o600); err != nil {
		t.Fatal(err)
	}
	opencodeExportDir := filepath.Join(e.tmp, "opencode-export")
	if err := os.MkdirAll(opencodeExportDir, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(opencodeExportDir, "o-session-1.json"), []byte(`{"messages":[{"info":{"role":"user"},"parts":[{"type":"text","text":"hello opencode"}]},{"info":{"role":"assistant","modelID":"fake/opencode-model"},"parts":[{"type":"text","text":"opencode reply"}]}]}`), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(e.tmp, "claude-agents.json"), []byte(`[{"sessionId":"c-session-2","name":"Background Claude","model":"claude-model","cwd":"/tmp/c2","updatedAt":1765960900000}]`), 0o600); err != nil {
		t.Fatal(err)
	}
	agents, err = e.node.ListAgents(context.Background(), e.readReq(domain.RequestKindListAgents, e.nodeID))
	if err != nil {
		t.Fatalf("ListAgents after fixture: %v", err)
	}
	if len(agents) != 3 {
		t.Fatalf("agents after fixture=%+v", agents)
	}

	list, err := e.node.ListObservedSessions(context.Background(), e.readReq(domain.RequestKindListObserved, e.nodeID), "")
	if err != nil {
		t.Fatalf("ListObservedSessions: %v", err)
	}
	if len(list.GetSessions()) == 0 || len(list.GetErrors()) != 0 {
		t.Fatalf("observed list=%+v", list)
	}
	byKey := map[string]*lemonadev1.ObservedSessionView{}
	for _, s := range list.GetSessions() {
		byKey[s.GetAdapter()+":"+s.GetNativeSessionId()] = s
	}
	if s := byKey["codex:"+sessionIDFromState(t, e.stateFile)]; s == nil || !s.GetReadOnly() || len(s.GetCapabilities()) != 0 || !s.GetRestoreSupported() {
		t.Fatalf("codex observed=%+v", s)
	}
	if s := byKey["claude:c-session-1"]; s == nil || !s.GetReadOnly() || s.GetRestoreSupported() {
		t.Fatalf("claude observed=%+v", s)
	}
	if s := byKey["claude:c-session-2"]; s == nil || !s.GetReadOnly() || s.GetRestoreSupported() {
		t.Fatalf("claude background observed=%+v", s)
	}
	if s := byKey["opencode:o-session-1"]; s == nil || !s.GetReadOnly() || s.GetRestoreSupported() {
		t.Fatalf("opencode observed=%+v", s)
	}

	detail, err := e.node.GetObservedSession(context.Background(), e.readReq(domain.RequestKindObservedSession, "codex:"+sessionIDFromState(t, e.stateFile)), "codex", sessionIDFromState(t, e.stateFile))
	if err != nil {
		t.Fatalf("GetObservedSession codex: %v", err)
	}
	if len(detail.GetEvents()) == 0 || detail.GetSession().GetEventCount() != uint32(len(detail.GetEvents())) ||
		!detail.GetSession().GetReadOnly() || len(detail.GetSession().GetCapabilities()) != 0 {
		t.Fatalf("codex detail=%+v", detail)
	}
	detail2, err := e.node.GetObservedSession(context.Background(), e.readReq(domain.RequestKindObservedSession, "claude:c-session-1"), "claude", "c-session-1")
	if err != nil {
		t.Fatalf("GetObservedSession claude: %v", err)
	}
	if len(detail2.GetEvents()) < 2 || detail2.GetSession().GetRestoreSupported() {
		t.Fatalf("claude detail=%+v", detail2)
	}
	detail3, err := e.node.GetObservedSession(context.Background(), e.readReq(domain.RequestKindObservedSession, "opencode:o-session-1"), "opencode", "o-session-1")
	if err != nil {
		t.Fatalf("GetObservedSession opencode: %v", err)
	}
	if len(detail3.GetEvents()) != 2 || detail3.GetSession().GetRestoreSupported() {
		t.Fatalf("opencode detail=%+v", detail3)
	}

	// Read authorization and target binding.
	if _, err := e.node.ListAgents(context.Background(), e.readReq(domain.RequestKindSnapshot, e.nodeID)); connectErrCode(err) != domain.CodeInvalidReadRequest {
		t.Fatalf("wrong read kind err=%v", err)
	}
	if _, err := e.node.GetObservedSession(context.Background(), e.readReq(domain.RequestKindObservedSession, "codex:wrong"), "codex", sessionIDFromState(t, e.stateFile)); connectErrCode(err) != domain.CodeInvalidReadRequest {
		t.Fatalf("wrong target err=%v", err)
	}
	filtered, err := e.node.ListObservedSessions(context.Background(), e.readReq(domain.RequestKindListObserved, e.nodeID), "fake")
	if err != nil || len(filtered.GetSessions()) != 0 || len(filtered.GetErrors()) != 1 || filtered.GetErrors()[0].GetReasonCode() != domain.CodeUnsupportedCapability {
		t.Fatalf("fake observed filter=%+v err=%v", filtered, err)
	}

	// Observed sessions are not control targets.
	obsEnv := signedCmd(t, e.owner, e.spaceID, e.nodeID, domain.CommandTypeSessionPause, "codex:"+sessionIDFromState(t, e.stateFile), "", domain.IncarnationRunning, 1, domain.EncodeSessionPausePayload())
	if res := mustRejectE2E(t, e.node, obsEnv); res.GetReasonCode() != domain.CodeNotFound {
		t.Fatalf("observed pause=%+v", res)
	}

	// Restore an observed Codex session into a managed session.
	restorePayload := domain.EncodeSessionRestorePayload(domain.SessionRestorePayload{Adapter: "codex", NativeSessionID: sessionIDFromState(t, e.stateFile), Scenario: []byte(`{"cwd":"/tmp","model":"fake-plain"}`)})
	env := signedCmd(t, e.owner, e.spaceID, e.nodeID, domain.CommandTypeSessionRestore, "", "", "", 0, restorePayload)
	res := submitCommand(t, e.node, env)
	if res.GetStatus() != domain.CommandAccepted {
		t.Fatalf("restore submit=%+v", res)
	}
	restoreTerm := e.waitResult(t, res.GetCommandId(), domain.CommandCompleted)
	if !strings.Contains(string(restoreTerm.GetResultJson()), `"observed_source":"codex:thr-`) {
		t.Fatalf("restore result=%s", restoreTerm.GetResultJson())
	}
	restoredSession := e.getSession(restoreTerm.GetSessionId())
	if restoredSession.GetObservedSource() != "codex:"+sessionIDFromState(t, e.stateFile) || restoredSession.GetModelLabel() == "" {
		t.Fatalf("restored session=%+v", restoredSession)
	}

	// Secret sentinel must not leak into any response, log, database, or error.
	if secretHits := scanE2ESecrets(t, e.tmp, e2eSecret); len(secretHits) != 0 {
		t.Fatalf("secret leaked in %v", secretHits)
	}
}

const e2eSecret = "FAKE_E2E_SECRET_7f3a9c"

const (
	adapterCapHistoryDiscover = "history.discover"
	adapterStatusAvailable    = "available"
	adapterStatusNeedsAuth    = "needs_auth"
)

func effectCount(t *testing.T, tmp string) int {
	db := openReadOnly(t, filepath.Join(tmp, "node", "node.db"))
	return queryInt(t, db, `SELECT COUNT(*) FROM fake_effects`)
}

func mustRejectE2E(t *testing.T, node *client.Node, env domain.CommandEnvelope) *lemonadev1.SubmitCommandResponse {
	res, err := node.SubmitCommand(context.Background(), env)
	if err != nil {
		t.Fatalf("submit reject command: %v", err)
	}
	if res.GetStatus() != domain.CommandRejected {
		t.Fatalf("expected rejected, got %+v", res)
	}
	return res
}

func hasStringE2E(list []string, want string) bool {
	for _, s := range list {
		if s == want {
			return true
		}
	}
	return false
}

func scanE2ESecrets(t *testing.T, root, secret string) []string {
	t.Helper()
	var hits []string
	_ = filepath.Walk(root, func(path string, info os.FileInfo, err error) error {
		if err != nil || info.IsDir() {
			return nil
		}
		data, rerr := os.ReadFile(path)
		if rerr != nil {
			return nil
		}
		if strings.Contains(string(data), secret) || strings.Contains(fmt.Sprintf("%x", data), fmt.Sprintf("%x", secret)) {
			hits = append(hits, path)
		}
		return nil
	})
	return hits
}

func resultJSONString(res *lemonadev1.SubmitCommandResponse, key string) string {
	var m map[string]any
	if err := json.Unmarshal(res.GetResultJson(), &m); err != nil {
		return ""
	}
	s, _ := m[key].(string)
	return s
}

func resultJSONNumber(res *lemonadev1.SubmitCommandResponse, key string) float64 {
	var m map[string]any
	if err := json.Unmarshal(res.GetResultJson(), &m); err != nil {
		return 0
	}
	n, _ := m[key].(float64)
	return n
}

func sessionIDFromState(t *testing.T, path string) string {
	t.Helper()
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	var st struct {
		Threads map[string]struct {
			ID string `json:"id"`
		} `json:"threads"`
	}
	if err := json.Unmarshal(data, &st); err != nil {
		t.Fatal(err)
	}
	for id := range st.Threads {
		return id
	}
	t.Fatal("no threads in state file")
	return ""
}

func TestAgentsE2EProbeStatesAndMissingCLI(t *testing.T) {
	tmp := shortDir(t)
	ctrlProc, ctrlSock := startControl(t, tmp)
	_ = ctrlProc
	ctrl := client.DialControl(ctrlSock)
	owner := newIdentity(t, filepath.Join(tmp, "owner-keys"), "dev_owner")
	initRes := mustInitSpace(t, ctrl, owner, "Probe Home")
	spaceID := initRes.GetSpaceId()
	nodeID := "node_probe"
	mustRegisterNode(t, ctrl, owner, spaceID, nodeID, filepath.Join(tmp, "node", "keys"), "Probe Node")
	authHex := hex.EncodeToString(initRes.GetAuthorityPublicKey())
	fakeDir := filepath.Join(tmp, "fake-bin")
	if err := os.MkdirAll(fakeDir, 0o700); err != nil {
		t.Fatal(err)
	}
	for _, name := range []string{"fake-codex", "fake-claude", "fake-opencode"} {
		data, err := os.ReadFile(filepath.Join(binDir, name))
		if err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(fakeDir, name), data, 0o700); err != nil {
			t.Fatal(err)
		}
	}
	env := []string{
		"PATH=" + fakeDir + ":" + os.Getenv("PATH"),
		"FAKE_CODEX_PROBE_ERROR=not_logged_in",
		"FAKE_CLAUDE_AUTH_JSON=" + `{"loggedIn":false}`,
		"FAKE_OPENCODE_MODELS_FAIL=not logged in",
		"FAKE_CODEX_STATE_FILE=" + filepath.Join(tmp, "codex-state.json"),
	}
	_, sock := startDaemon(t, tmp, nodeOpts{
		controlSock: ctrlSock, spaceID: spaceID, nodeID: nodeID, authPubHex: authHex,
		extra: []string{"--codex-bin", filepath.Join(fakeDir, "fake-codex"), "--claude-bin", filepath.Join(fakeDir, "fake-claude"), "--opencode-bin", filepath.Join(fakeDir, "fake-opencode")},
		env:   env,
	})
	node := client.DialNode(sock)
	now := time.Now().UnixMilli()
	rr, err := owner.SignedReadRequest(domain.SignerKindDevice, spaceID, domain.TargetServiceNode, domain.RequestKindListAgents, nodeID, nil, now, now+int64(5*time.Minute/time.Millisecond))
	if err != nil {
		t.Fatal(err)
	}
	agents, err := node.ListAgents(context.Background(), rr)
	if err != nil {
		t.Fatalf("ListAgents: %v", err)
	}
	if len(agents) != 3 {
		t.Fatalf("agents=%+v", agents)
	}
	for _, a := range agents {
		if a.GetStatus() != adapterStatusNeedsAuth || a.GetReasonCode() != "agent_not_logged_in" {
			t.Fatalf("agent %s=%+v", a.GetAgent(), a)
		}
	}

	// Missing binaries do not prevent daemon startup.
	_, plainSock := startDaemon(t, tmp, nodeOpts{
		controlSock: ctrlSock, spaceID: spaceID, nodeID: nodeID, authPubHex: authHex,
		extra: []string{"--codex-bin", filepath.Join(fakeDir, "codex-missing"), "--claude-bin", filepath.Join(fakeDir, "claude-missing"), "--opencode-bin", filepath.Join(fakeDir, "opencode-missing")},
	})
	rr2, err := owner.SignedReadRequest(domain.SignerKindDevice, spaceID, domain.TargetServiceNode, domain.RequestKindListAgents, nodeID, nil, now, now+int64(5*time.Minute/time.Millisecond))
	if err != nil {
		t.Fatal(err)
	}
	if _, err := client.DialNode(plainSock).ListAgents(context.Background(), rr2); err != nil {
		t.Fatalf("daemon with missing CLI binaries failed: %v", err)
	}
}
