package e2e

import (
	"bytes"
	"context"
	"database/sql"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"connectrpc.com/connect"

	"github.com/lemonade-app/lemonade/internal/client"
	"github.com/lemonade-app/lemonade/internal/domain"
	lemonadev1 "github.com/lemonade-app/lemonade/internal/protocol/gen/lemonade/v1"
	"github.com/lemonade-app/lemonade/internal/superbot"
)

const sbMatrixSecret = "SB_MATRIX_SECRET_SENTINEL_5f7c"

type sbHarnessConfig struct {
	PromptTimeout  time.Duration
	CommandTimeout time.Duration
	PollInterval   time.Duration
	ClaudeJSON     string
	ExtraEnv       []string
}

type sbGoalRecordView struct {
	Goal struct {
		GoalID                   string          `json:"goal_id"`
		State                    string          `json:"state"`
		DraftDigest              string          `json:"draft_digest"`
		ReasonCode               string          `json:"reason_code"`
		RawGoal                  string          `json:"raw_goal"`
		TicketID                 string          `json:"ticket_id"`
		AttemptID                string          `json:"attempt_id"`
		SessionID                string          `json:"session_id"`
		SelectedNodeID           string          `json:"selected_node_id"`
		SelectedAgent            string          `json:"selected_agent"`
		SelectedModelLabel       string          `json:"selected_model_label"`
		SelectedModelDisplayName string          `json:"selected_model_display_name"`
		ResolvedAllowedNodes     []string        `json:"resolved_allowed_nodes"`
		Draft                    json.RawMessage `json:"draft"`
		Clarifications           []struct {
			Question string `json:"question"`
			Answer   string `json:"answer"`
		} `json:"clarifications"`
		Request struct {
			RawGoal      string              `json:"raw_goal"`
			AllowedNodes []string            `json:"allowed_nodes"`
			RepoRoots    []superbot.RepoRoot `json:"repo_roots"`
			Budget       string              `json:"budget"`
			Deadline     int64               `json:"deadline"`
			Stops        []string            `json:"stop_conditions"`
			Autonomy     string              `json:"autonomy_level"`
		} `json:"request"`
		DraftRunSeq int    `json:"draft_run_seq"`
		ReplaceSeq  int    `json:"replace_seq"`
		MessageSeq  int64  `json:"message_seq"`
		Version     uint64 `json:"version"`
		CreatedAt   int64  `json:"created_at"`
		UpdatedAt   int64  `json:"updated_at"`
	} `json:"goal"`
	Generation        int    `json:"generation"`
	DraftSessionID    string `json:"draft_session_id"`
	DraftNodeID       string `json:"draft_node_id"`
	ApprovalID        string `json:"approval_id"`
	ProcessedPromptID string `json:"processed_prompt_id"`
}

type sbHarness struct {
	t           *testing.T
	tmp         string
	home        string
	wsRoot      string
	repoPath    string
	wsRootReal  string
	repoReal    string
	binDir      string
	codexCtl    string
	codexBin    string
	claudeBin   string
	opencodeBin string
	markerFile  string
	addr        string
	url         string
	homeSock    string
	nodeSock    string
	nodeID      string
	deviceID    string
	logBuf      *syncBuffer
	cmd         *exec.Cmd
	done        chan error
	config      sbHarnessConfig

	owner   *client.Identity
	control *client.Control
	node    *client.Node
	spaceID string
	authHex string
	ctrlDB  *sql.DB
	nodeDB  *sql.DB
}

func sbDefaultHarnessConfig() sbHarnessConfig {
	return sbHarnessConfig{}
}

func startSBHarness(t *testing.T, opts ...func(*sbHarnessConfig)) *sbHarness {
	t.Helper()
	cfg := sbDefaultHarnessConfig()
	for _, opt := range opts {
		opt(&cfg)
	}
	h := &sbHarness{t: t, config: cfg}
	h.tmp = shortDir(t)
	h.home = filepath.Join(h.tmp, "h")
	h.wsRoot = filepath.Join(h.tmp, "w")
	h.repoPath = filepath.Join(h.wsRoot, "sources", "repo1")
	h.binDir = filepath.Join(h.tmp, "cx")
	h.codexCtl = filepath.Join(h.binDir, "ctl")
	h.markerFile = filepath.Join(h.codexCtl, "draft-marker.txt")
	h.homeSock = filepath.Join(h.home, "control.sock")
	h.nodeSock = filepath.Join(h.home, "node.sock")
	h.addr = freeDesktopAddr(t)
	h.url = "http://" + h.addr
	sbInitRepo(t, h.repoPath)
	var err error
	h.wsRootReal, err = filepath.EvalSymlinks(h.wsRoot)
	if err != nil {
		t.Fatal(err)
	}
	h.repoReal, err = filepath.EvalSymlinks(h.repoPath)
	if err != nil {
		t.Fatal(err)
	}
	for _, dir := range []string{h.binDir, h.codexCtl, filepath.Join(h.home, "device-keys")} {
		if err := os.MkdirAll(dir, 0o700); err != nil {
			t.Fatal(err)
		}
	}
	raw, err := os.ReadFile(filepath.Join(binDir, "fake-codex"))
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(h.binDir, "codex-real"), raw, 0o700); err != nil {
		t.Fatal(err)
	}
	h.codexBin = filepath.Join(h.binDir, "codex")
	wrapper := fmt.Sprintf(`#!/bin/sh
D=%q
REAL=%q
if [ -s "$D/draft.json" ]; then FAKE_CODEX_DRAFT_JSON="$(cat "$D/draft.json")"; export FAKE_CODEX_DRAFT_JSON; else unset FAKE_CODEX_DRAFT_JSON; fi
if [ -s "$D/behavior.txt" ]; then FAKE_CODEX_TURN_BEHAVIOR="$(cat "$D/behavior.txt")"; export FAKE_CODEX_TURN_BEHAVIOR; fi
if [ -s "$D/label.txt" ]; then FAKE_CODEX_THREAD_MODEL_LABEL="$(cat "$D/label.txt")"; export FAKE_CODEX_THREAD_MODEL_LABEL; else unset FAKE_CODEX_THREAD_MODEL_LABEL; fi
if [ -s "$D/models.json" ]; then FAKE_CODEX_MODELS_JSON="$(cat "$D/models.json")"; export FAKE_CODEX_MODELS_JSON; else unset FAKE_CODEX_MODELS_JSON; fi
if [ -s "$D/probe-error.txt" ]; then FAKE_CODEX_PROBE_ERROR="$(cat "$D/probe-error.txt")"; export FAKE_CODEX_PROBE_ERROR; else unset FAKE_CODEX_PROBE_ERROR; fi
exec "$REAL" "$@"
`, h.codexCtl, filepath.Join(h.binDir, "codex-real"))
	if err := os.WriteFile(h.codexBin, []byte(wrapper), 0o700); err != nil {
		t.Fatal(err)
	}
	h.claudeBin = filepath.Join(h.tmp, "missing-claude")
	if cfg.ClaudeJSON != "" {
		cdata, err := os.ReadFile(filepath.Join(binDir, "fake-claude"))
		if err != nil {
			t.Fatal(err)
		}
		h.claudeBin = filepath.Join(h.tmp, "claude")
		if err := os.WriteFile(h.claudeBin, cdata, 0o700); err != nil {
			t.Fatal(err)
		}
	}
	h.opencodeBin = filepath.Join(h.tmp, "missing-opencode")
	h.deviceID = "dev_" + sbSanitizeID(func() string {
		if host, err := os.Hostname(); err == nil && host != "" {
			return host
		}
		return "local"
	}())
	h.nodeID = h.deviceID + "-node"
	h.logBuf = &syncBuffer{}
	h.env()
	h.start()
	t.Cleanup(func() {
		h.kill()
		if t.Failed() {
			t.Logf("desktop log:\n%s", h.logBuf.String())
		}
	})
	h.waitReady()
	h.loadClients()
	return h
}

func (h *sbHarness) env() []string {
	var base []string
	for _, kv := range os.Environ() {
		key, _, _ := strings.Cut(kv, "=")
		if strings.HasPrefix(key, "FAKE_") || strings.HasPrefix(key, "LEMONADE_DESKTOP_") || key == "CLAUDE_CONFIG_DIR" {
			continue
		}
		base = append(base, kv)
	}
	env := append(base,
		"LEMONADE_DESKTOP_HOME="+h.home,
		"LEMONADE_DESKTOP_ADDR="+h.addr,
		"LEMONADE_DESKTOP_WORKSPACE_ROOT="+h.wsRootReal,
		"LEMONADE_DESKTOP_GIT_BIN=git",
		"LEMONADE_DESKTOP_CODEX_BIN="+h.codexBin,
		"LEMONADE_DESKTOP_CLAUDE_BIN="+h.claudeBin,
		"LEMONADE_DESKTOP_OPENCODE_BIN="+h.opencodeBin,
		"LEMONADE_DESKTOP_REPO_SOURCES=repo1="+h.repoReal,
		"FAKE_CODEX_STATE_FILE="+filepath.Join(h.tmp, "codex-state.json"),
		"FAKE_CODEX_LOG_FILE="+filepath.Join(h.tmp, "codex-log.jsonl"),
		"FAKE_CODEX_CWD_LOG="+filepath.Join(h.tmp, "cwd.log"),
		"FAKE_CODEX_DRAFT_SANDBOX_MARKER="+h.markerFile,
		"FAKE_CODEX_TURN_BEHAVIOR=complete",
		"FAKE_CODEX_SECRET="+sbMatrixSecret,
		"FAKE_CLAUDE_SECRET="+sbMatrixSecret,
		"FAKE_CLAUDE_AGENTS_JSON="+h.config.ClaudeJSON,
		"CLAUDE_CONFIG_DIR="+filepath.Join(h.tmp, "claude-cfg"),
		"FAKE_CLAUDE_LOG_FILE="+filepath.Join(h.tmp, "claude-log.txt"),
		"FAKE_OPENCODE_SECRET="+sbMatrixSecret,
	)
	if h.config.PromptTimeout > 0 {
		env = append(env, "LEMONADE_DESKTOP_SUPERBOT_PROMPT_TIMEOUT="+h.config.PromptTimeout.String())
	}
	if h.config.CommandTimeout > 0 {
		env = append(env, "LEMONADE_DESKTOP_SUPERBOT_COMMAND_TIMEOUT="+h.config.CommandTimeout.String())
	}
	if h.config.PollInterval > 0 {
		env = append(env, "LEMONADE_DESKTOP_SUPERBOT_POLL_INTERVAL="+h.config.PollInterval.String())
	}
	return append(env, h.config.ExtraEnv...)
}

func (h *sbHarness) start() {
	h.t.Helper()
	cmd := exec.Command(filepath.Join(binDir, "lemonade-desktop"))
	cmd.Env = h.env()
	cmd.Stdout = h.logBuf
	cmd.Stderr = h.logBuf
	if err := cmd.Start(); err != nil {
		h.t.Fatal(err)
	}
	h.cmd = cmd
	h.done = make(chan error, 1)
	go func() { h.done <- cmd.Wait() }()
}

func (h *sbHarness) stop() {
	if h.cmd == nil || h.cmd.Process == nil {
		return
	}
	_ = h.cmd.Process.Signal(os.Interrupt)
	select {
	case <-h.done:
	case <-time.After(5 * time.Second):
		_ = h.cmd.Process.Kill()
		<-h.done
	}
	h.cmd = nil
}

func (h *sbHarness) kill() {
	if h.cmd == nil || h.cmd.Process == nil {
		return
	}
	_ = h.cmd.Process.Kill()
	select {
	case <-h.done:
	default:
	}
	h.cmd = nil
}

func (h *sbHarness) restart() {
	h.stop()
	h.start()
	h.waitReady()
	h.loadClients()
}

func (h *sbHarness) waitReady() {
	h.t.Helper()
	deadline := time.Now().Add(20 * time.Second)
	last := ""
	for time.Now().Before(deadline) {
		select {
		case err := <-h.done:
			h.t.Fatalf("desktop exited before ready: %v\n%s", err, h.logBuf.String())
		default:
		}
		resp, err := http.Get(h.url + "/api/superbot")
		if err == nil {
			body, _ := readAll(resp)
			resp.Body.Close()
			if resp.StatusCode == http.StatusOK {
				return
			}
			last = fmt.Sprintf("status=%d body=%s", resp.StatusCode, string(body))
		}
		time.Sleep(50 * time.Millisecond)
	}
	h.t.Fatalf("desktop not ready last=%s\n%s", last, h.logBuf.String())
}

func readAll(resp *http.Response) ([]byte, error) {
	var buf bytes.Buffer
	_, err := buf.ReadFrom(resp.Body)
	return buf.Bytes(), err
}

func (h *sbHarness) loadClients() {
	h.t.Helper()
	h.owner = newIdentity(h.t, filepath.Join(h.home, "device-keys"), h.deviceID)
	h.control = client.DialControl(h.homeSock)
	h.node = client.DialNode(h.nodeSock)
	h.ctrlDB = openReadOnly(h.t, filepath.Join(h.home, "control", "control.db"))
	h.nodeDB = openReadOnly(h.t, filepath.Join(h.home, "node", "node.db"))
	h.spaceID = queryString(h.t, h.ctrlDB, `SELECT space_id FROM spaces WHERE id=1`)
	var pub []byte
	if err := h.ctrlDB.QueryRow(`SELECT authority_public FROM spaces WHERE id=1`).Scan(&pub); err != nil {
		h.t.Fatalf("authority public: %v", err)
	}
	h.authHex = hex.EncodeToString(pub)
	if h.spaceID == "" || len(pub) != 32 {
		h.t.Fatalf("space not ready id=%q pub=%d", h.spaceID, len(pub))
	}
}

func (h *sbHarness) writeControlFile(name string, data []byte) {
	h.t.Helper()
	path := filepath.Join(h.codexCtl, name)
	if data == nil {
		_ = os.Remove(path)
		return
	}
	if err := os.WriteFile(path, data, 0o600); err != nil {
		h.t.Fatal(err)
	}
}

func (h *sbHarness) setDraftJSON(v any) {
	h.t.Helper()
	if v == nil {
		h.writeControlFile("draft.json", nil)
		return
	}
	data, err := json.Marshal(v)
	if err != nil {
		h.t.Fatal(err)
	}
	h.writeControlFile("draft.json", data)
}

func (h *sbHarness) setDraftRaw(raw string) {
	h.t.Helper()
	if raw == "" {
		h.writeControlFile("draft.json", nil)
		return
	}
	h.writeControlFile("draft.json", []byte(raw))
}

func (h *sbHarness) setBehavior(s string) {
	h.t.Helper()
	if s == "" {
		h.writeControlFile("behavior.txt", nil)
		return
	}
	h.writeControlFile("behavior.txt", []byte(s))
}

func (h *sbHarness) setLabel(s string) {
	h.t.Helper()
	if s == "" {
		h.writeControlFile("label.txt", nil)
		return
	}
	h.writeControlFile("label.txt", []byte(s))
}

func (h *sbHarness) setModels(v any) {
	h.t.Helper()
	if v == nil {
		h.writeControlFile("models.json", nil)
		return
	}
	data, err := json.Marshal(v)
	if err != nil {
		h.t.Fatal(err)
	}
	h.writeControlFile("models.json", data)
}

func (h *sbHarness) setProbeError(s string) {
	h.t.Helper()
	if s == "" {
		h.writeControlFile("probe-error.txt", nil)
		return
	}
	h.writeControlFile("probe-error.txt", []byte(s))
}

func (h *sbHarness) keepDraftSandboxFile(name string) {
	h.t.Helper()
	if name == "" {
		_ = os.Remove(h.markerFile)
		return
	}
	if err := os.WriteFile(h.markerFile, []byte(name), 0o600); err != nil {
		h.t.Fatal(err)
	}
}

func sbDraftTemplate(nodeID string) map[string]any {
	return map[string]any{
		"title": "实现登录修复",
		"structured_goal": map[string]any{
			"summary": "修复登录失败", "constraints": []string{"仅使用本地 Agent"}, "deliverables": []string{"修复结果"},
		},
		"acceptance_criteria": []map[string]any{{"text": "测试通过", "verified_by": "go test"}},
		"milestones":          []map[string]any{{"text": "完成实现"}, {"text": "验证结果"}},
		"workspace_spec": map[string]any{"roots": []map[string]any{{
			"repo_id": "repo1", "path_prefix": "app", "base_ref": "HEAD", "role": "primary", "purpose": "主仓库",
		}}},
		"allowed_nodes":   []string{nodeID},
		"autonomy_level":  "confirm_execute",
		"stop_conditions": []string{"用户要求停止"},
	}
}

func (h *sbHarness) postJSON(path, body string) (int, []byte) {
	h.t.Helper()
	return sbHTTP(h.t, http.MethodPost, h.url+path, body)
}

func (h *sbHarness) mustPostOK(path, body string) []byte {
	h.t.Helper()
	code, raw := h.postJSON(path, body)
	if code != http.StatusOK {
		h.t.Fatalf("POST %s status=%d body=%s", path, code, raw)
	}
	if leakedKey(withoutDictionary(string(raw))) {
		h.t.Fatalf("POST %s leaked internal key: %s", path, raw)
	}
	return raw
}

func (h *sbHarness) expectError(path, body string, wantCode string) {
	h.t.Helper()
	code, raw := h.postJSON(path, body)
	if code != http.StatusBadRequest {
		h.t.Fatalf("POST %s want 400/%s got status=%d body=%s", path, wantCode, code, raw)
	}
	var obj struct {
		Error string `json:"error"`
		Label string `json:"label"`
	}
	if err := json.Unmarshal(raw, &obj); err != nil || obj.Error != wantCode || obj.Label == "" {
		h.t.Fatalf("POST %s want error=%s got body=%s", path, wantCode, raw)
	}
}

func (h *sbHarness) goalCount() int {
	return queryInt(h.t, h.ctrlDB, `SELECT COUNT(*) FROM superbot_goals`)
}

func (h *sbHarness) latestGoalID() string {
	return queryString(h.t, h.ctrlDB, `SELECT goal_id FROM superbot_goals ORDER BY created_at DESC, goal_id DESC LIMIT 1`)
}

func (h *sbHarness) loadGoal(goalID string) (sbGoalRecordView, bool) {
	var body string
	var err error
	if goalID == "" {
		err = h.ctrlDB.QueryRow(`SELECT body_json FROM superbot_goals ORDER BY created_at DESC, goal_id DESC LIMIT 1`).Scan(&body)
	} else {
		err = h.ctrlDB.QueryRow(`SELECT body_json FROM superbot_goals WHERE goal_id=?`, goalID).Scan(&body)
	}
	if err != nil {
		return sbGoalRecordView{}, false
	}
	var rec sbGoalRecordView
	if err := json.Unmarshal([]byte(body), &rec); err != nil {
		return sbGoalRecordView{}, false
	}
	return rec, true
}

func (h *sbHarness) waitLatestGoal(cond func(sbGoalRecordView) bool) sbGoalRecordView {
	h.t.Helper()
	var last sbGoalRecordView
	deadline := time.Now().Add(20 * time.Second)
	for time.Now().Before(deadline) {
		if rec, ok := h.loadGoal(""); ok {
			last = rec
			if cond(rec) {
				return rec
			}
		}
		time.Sleep(60 * time.Millisecond)
	}
	h.t.Fatalf("timeout waiting latest goal, last state=%s reason=%s version=%d", last.Goal.State, last.Goal.ReasonCode, last.Goal.Version)
	return last
}

func (h *sbHarness) waitGoalID(goalID string, cond func(sbGoalRecordView) bool) sbGoalRecordView {
	h.t.Helper()
	var last sbGoalRecordView
	deadline := time.Now().Add(20 * time.Second)
	for time.Now().Before(deadline) {
		if rec, ok := h.loadGoal(goalID); ok {
			last = rec
			if cond(rec) {
				return rec
			}
		}
		time.Sleep(60 * time.Millisecond)
	}
	h.t.Fatalf("timeout waiting goal %s, last state=%s reason=%s version=%d", goalID, last.Goal.State, last.Goal.ReasonCode, last.Goal.Version)
	return last
}

func (h *sbHarness) waitState(state, reason string) sbGoalRecordView {
	h.t.Helper()
	return h.waitLatestGoal(func(r sbGoalRecordView) bool {
		return r.Goal.State == state && (reason == "" || r.Goal.ReasonCode == reason)
	})
}

func (h *sbHarness) submitGoalJSON(body string) string {
	h.t.Helper()
	before := h.goalCount()
	h.mustPostOK("/api/superbot/goals", body)
	deadline := time.Now().Add(5 * time.Second)
	for time.Now().Before(deadline) {
		if h.goalCount() > before {
			return h.latestGoalID()
		}
		time.Sleep(30 * time.Millisecond)
	}
	h.t.Fatalf("goal row not created after submit")
	return ""
}

func (h *sbHarness) waitDraftReady(goalID string) sbGoalRecordView {
	h.t.Helper()
	return h.waitGoalID(goalID, func(r sbGoalRecordView) bool {
		return r.Goal.State == superbot.GoalStateAwaitingConfirmation && len(r.Goal.Draft) > 0
	})
}

func (h *sbHarness) waitPaused(goalID, reason string) sbGoalRecordView {
	h.t.Helper()
	return h.waitGoalID(goalID, func(r sbGoalRecordView) bool {
		return r.Goal.State == superbot.GoalStatePaused && r.Goal.ReasonCode == reason
	})
}

func (h *sbHarness) waitActive(goalID string) sbGoalRecordView {
	h.t.Helper()
	return h.waitGoalID(goalID, func(r sbGoalRecordView) bool {
		return r.Goal.State == superbot.GoalStateActive && r.Goal.TicketID != "" && r.Goal.AttemptID != "" && r.Goal.SessionID != ""
	})
}

func (h *sbHarness) sessionState(sessionID string) string {
	var state sql.NullString
	_ = h.nodeDB.QueryRow(`SELECT state FROM session_incarnations WHERE session_id=? ORDER BY started_at DESC, rowid DESC LIMIT 1`, sessionID).Scan(&state)
	return state.String
}

func (h *sbHarness) waitSessionState(sessionID, want string) {
	h.t.Helper()
	deadline := time.Now().Add(10 * time.Second)
	last := ""
	for time.Now().Before(deadline) {
		last = h.sessionState(sessionID)
		if last == want {
			return
		}
		time.Sleep(60 * time.Millisecond)
	}
	h.t.Fatalf("session %s state=%q want %q", sessionID, last, want)
}

func (h *sbHarness) snapshotSeq(sessionID string) uint64 {
	h.t.Helper()
	rr := deviceReadReq(h.t, h.owner, h.spaceID, domain.TargetServiceNode, domain.RequestKindSnapshot, sessionID, 5*time.Minute)
	snap, err := h.node.GetSnapshot(context.Background(), rr, sessionID, sessionID)
	if err != nil {
		h.t.Fatalf("get snapshot %s: %v", sessionID, err)
	}
	return snap.GetSnapshotSeq()
}

func (h *sbHarness) codexEvents() []map[string]any {
	raw, err := os.ReadFile(filepath.Join(h.tmp, "codex-log.jsonl"))
	if err != nil {
		return nil
	}
	var out []map[string]any
	for _, line := range strings.Split(string(raw), "\n") {
		if strings.TrimSpace(line) == "" {
			continue
		}
		var m map[string]any
		if json.Unmarshal([]byte(line), &m) == nil {
			out = append(out, m)
		}
	}
	return out
}

func (h *sbHarness) codexMethodCount(method string) int {
	n := 0
	for _, ev := range h.codexEvents() {
		if ev["event"] == "method" && ev["method"] == method {
			n++
		}
	}
	return n
}

func (h *sbHarness) signedEnvelope(dev *client.Identity, cmdID, cmdType string, payload any, issued, exp int64) domain.CommandEnvelope {
	h.t.Helper()
	raw, err := json.Marshal(payload)
	if err != nil {
		h.t.Fatal(err)
	}
	env, err := dev.SignedCommand(h.spaceID, cmdID, cmdType, domain.CommandTarget{}, domain.CommandPreconditions{}, raw, issued, exp)
	if err != nil {
		h.t.Fatal(err)
	}
	return env
}

func (h *sbHarness) rawSubmit(env domain.CommandEnvelope) (*lemonadev1.SubmitSuperBotCommandResponse, error) {
	wire := &lemonadev1.CommandEnvelopeWire{
		SchemaVersion: env.SchemaVersion, SpaceId: env.SpaceID, CommandId: env.CommandID, Type: env.Type,
		TargetNodeId: env.Target.NodeID, TargetSessionId: env.Target.SessionID, TargetIncarnationId: env.Target.IncarnationID,
		ActorKind: env.Actor.Kind, ActorId: env.Actor.ID, ActorDeviceId: env.Actor.DeviceID,
		IssuedAt: env.IssuedAt, ExpiresAt: env.ExpiresAt,
		PreconditionEpoch: env.Preconditions.Epoch, PreconditionState: env.Preconditions.State, PreconditionExpectedSeq: env.Preconditions.ExpectedSeq,
		Payload: env.Payload, PayloadHash: env.PayloadHash, SignerId: env.SignerID, Signature: env.Signature,
	}
	res, err := h.control.Raw().SubmitSuperBotCommand(context.Background(), connect.NewRequest(&lemonadev1.SubmitSuperBotCommandRequest{Envelope: wire}))
	if err != nil {
		return nil, client.DomainErrorFromConnect(err)
	}
	return res.Msg, nil
}

func sbErrCode(err error) string {
	if err == nil {
		return ""
	}
	if de, ok := domain.AsError(err); ok {
		return de.Code
	}
	return err.Error()
}

func (h *sbHarness) readSignedGoal(dev *client.Identity, goalID string) (*superbot.GoalView, error) {
	now := time.Now().UnixMilli()
	raw, err := h.control.ReadSuperBot(context.Background(), dev, h.spaceID, superbot.ReadKindGoal, goalID, now, now+60_000)
	if err != nil {
		return nil, err
	}
	var view superbot.GoalView
	if err := json.Unmarshal(raw, &view); err != nil {
		return nil, err
	}
	return &view, nil
}

func (h *sbHarness) addDevice(devID, role string, scope domain.NodeScope) *client.Identity {
	h.t.Helper()
	now := time.Now().UnixMilli()
	invReq, err := h.owner.SignedIssueInviteRequest(h.spaceID, domain.NewID("op"), role, scope, now, now+5*60*1000)
	if err != nil {
		h.t.Fatal(err)
	}
	invRes, err := h.control.IssueInvite(context.Background(), invReq)
	if err != nil {
		h.t.Fatalf("issue invite: %v", err)
	}
	dev := newIdentity(h.t, filepath.Join(h.tmp, devID+"-keys"), devID)
	claimReq, err := dev.SignedClaimRequest(invRes.GetToken(), domain.NewID("nonce"), now, now+5*60*1000)
	if err != nil {
		h.t.Fatal(err)
	}
	claimRes, err := h.control.ClaimInvite(context.Background(), claimReq)
	if err != nil {
		h.t.Fatalf("claim invite: %v", err)
	}
	approveReq, err := h.owner.SignedApproveInviteClaimRequest(h.spaceID, domain.NewID("op"), claimRes.GetClaimId(), now, now+5*60*1000)
	if err != nil {
		h.t.Fatal(err)
	}
	if _, err := h.control.ApproveInviteClaim(context.Background(), approveReq); err != nil {
		h.t.Fatalf("approve claim: %v", err)
	}
	return dev
}

func (h *sbHarness) expectedDraftActionCount(goalID string, run int) int {
	return queryInt(h.t, h.ctrlDB, `SELECT COUNT(*) FROM superbot_actions WHERE goal_id=? AND body_json LIKE ?`, goalID, fmt.Sprintf(`%%"draft_run_seq":%d%%`, run))
}

func (h *sbHarness) nodeStopSession(sessionID string) {
	h.t.Helper()
	rr := deviceReadReq(h.t, h.owner, h.spaceID, domain.TargetServiceNode, domain.RequestKindSession, sessionID, 5*time.Minute)
	view, err := h.node.GetSession(context.Background(), rr, sessionID)
	if err != nil {
		h.t.Fatalf("get session %s: %v", sessionID, err)
	}
	now := time.Now().UnixMilli()
	env, err := h.owner.SignedCommand(h.spaceID, domain.NewID("cmd"), domain.CommandTypeSessionStop,
		domain.CommandTarget{NodeID: h.nodeID, SessionID: sessionID, IncarnationID: view.GetIncarnationId()},
		domain.CommandPreconditions{Epoch: view.GetEpoch(), State: view.GetState()},
		domain.EncodeSessionStopPayload(domain.SessionStopPayload{Reason: "user"}), now, now+5*60*1000)
	if err != nil {
		h.t.Fatal(err)
	}
	resp, err := h.node.SubmitCommand(context.Background(), env)
	if err != nil || resp.GetStatus() != domain.CommandAccepted {
		h.t.Fatalf("stop session %s: err=%v resp=%+v", sessionID, err, resp)
	}
	deadline := time.Now().Add(8 * time.Second)
	for time.Now().Before(deadline) {
		if st := h.sessionState(sessionID); st == "exited" || st == "failed" {
			return
		}
		time.Sleep(50 * time.Millisecond)
	}
	h.t.Fatalf("session %s not stopped, state=%s", sessionID, h.sessionState(sessionID))
}
