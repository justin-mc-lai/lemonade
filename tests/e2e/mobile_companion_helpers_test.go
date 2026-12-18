package e2e

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"testing"
	"time"

	"github.com/lemonade-app/lemonade/internal/client"
	"github.com/lemonade-app/lemonade/internal/domain"
	"github.com/lemonade-app/lemonade/internal/evidence"
	lemonadev1 "github.com/lemonade-app/lemonade/internal/protocol/gen/lemonade/v1"
)

type mobileHandle struct {
	t       *testing.T
	name    string
	dataDir string
	proc    *proc
	base    string
	client  *http.Client
}

var mobileReadyRE = regexp.MustCompile(`mobile companion ready addr=([^\s]+)`)

func startMobile(t *testing.T, tmp, name, dataDir, ctrlSock string, extra ...string) *mobileHandle {
	t.Helper()
	if err := os.MkdirAll(dataDir, 0o700); err != nil {
		t.Fatal(err)
	}
	args := []string{"--data-dir", dataDir, "--control-socket", ctrlSock, "--listen", "127.0.0.1:0"}
	args = append(args, extra...)
	runDir := filepath.Join(tmp, name+"-run")
	p := startProcDetached(t, name, "lemonade-mobile", args, runDir)
	deadline := time.Now().Add(10 * time.Second)
	var addr string
	for time.Now().Before(deadline) {
		if m := mobileReadyRE.FindStringSubmatch(p.log.String()); len(m) == 2 {
			addr = m[1]
			break
		}
		time.Sleep(20 * time.Millisecond)
	}
	if addr == "" {
		t.Fatalf("mobile %s did not become ready\nlog:\n%s", name, p.log.String())
	}
	h := &mobileHandle{
		t: t, name: name, dataDir: dataDir, proc: p, base: "http://" + addr,
		client: &http.Client{Timeout: 30 * time.Second},
	}
	waitFor(t, 5*time.Second, "mobile http ready", func() (bool, error) {
		resp, err := h.client.Get(h.base + "/api/pairing")
		if err != nil {
			return false, err
		}
		_ = resp.Body.Close()
		return resp.StatusCode == http.StatusOK, nil
	})
	return h
}

func (h *mobileHandle) req(method, path string, body any) (int, map[string]any, []byte) {
	h.t.Helper()
	var reader io.Reader
	if body != nil {
		switch v := body.(type) {
		case []byte:
			reader = bytes.NewReader(v)
		case string:
			reader = strings.NewReader(v)
		default:
			data, err := json.Marshal(v)
			if err != nil {
				h.t.Fatal(err)
			}
			reader = bytes.NewReader(data)
		}
	}
	req, err := http.NewRequest(method, h.base+path, reader)
	if err != nil {
		h.t.Fatal(err)
	}
	if body != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	resp, err := h.client.Do(req)
	if err != nil {
		h.t.Fatalf("mobile %s %s %s: %v\nlog:\n%s", h.name, method, path, err, h.proc.log.String())
	}
	defer resp.Body.Close()
	raw, err := io.ReadAll(resp.Body)
	if err != nil {
		h.t.Fatal(err)
	}
	var obj map[string]any
	if len(bytes.TrimSpace(raw)) > 0 {
		_ = json.Unmarshal(raw, &obj)
	}
	return resp.StatusCode, obj, raw
}

func (h *mobileHandle) get(path string) (int, map[string]any, []byte) {
	h.t.Helper()
	return h.req(http.MethodGet, path, nil)
}

func (h *mobileHandle) post(path string, body any) (int, map[string]any, []byte) {
	h.t.Helper()
	return h.req(http.MethodPost, path, body)
}

func (h *mobileHandle) mustGet(path string) map[string]any {
	h.t.Helper()
	status, obj, raw := h.get(path)
	if status != http.StatusOK {
		h.t.Fatalf("GET %s status=%d body=%s", path, status, raw)
	}
	return obj
}

func (h *mobileHandle) mustPost(path string, body any) map[string]any {
	h.t.Helper()
	status, obj, raw := h.post(path, body)
	if status != http.StatusOK {
		h.t.Fatalf("POST %s status=%d body=%s", path, status, raw)
	}
	return obj
}

func (h *mobileHandle) expectError(path string, body any, wantStatus int, wantCode string) map[string]any {
	h.t.Helper()
	status, obj, raw := h.post(path, body)
	if status != wantStatus {
		h.t.Fatalf("POST %s status=%d want=%d body=%s", path, status, wantStatus, raw)
	}
	if str(obj, "code") != wantCode {
		h.t.Fatalf("POST %s code=%q want=%q body=%s", path, str(obj, "code"), wantCode, raw)
	}
	return obj
}

func str(m map[string]any, key string) string {
	if m == nil {
		return ""
	}
	v, _ := m[key].(string)
	return v
}

func num(m map[string]any, key string) float64 {
	if m == nil {
		return 0
	}
	v, _ := m[key].(float64)
	return v
}

func boolean(m map[string]any, key string) bool {
	if m == nil {
		return false
	}
	v, _ := m[key].(bool)
	return v
}

func objField(m map[string]any, key string) map[string]any {
	if m == nil {
		return nil
	}
	v, _ := m[key].(map[string]any)
	return v
}

func listField(m map[string]any, key string) []any {
	if m == nil {
		return nil
	}
	v, _ := m[key].([]any)
	return v
}

func findMap(list []any, key, value string) map[string]any {
	for _, item := range list {
		m, _ := item.(map[string]any)
		if str(m, key) == value {
			return m
		}
	}
	return nil
}

func mustContain(t *testing.T, label, haystack, needle string) {
	t.Helper()
	if !strings.Contains(haystack, needle) {
		t.Fatalf("%s missing %q: %s", label, needle, haystack)
	}
}

func mustNotContain(t *testing.T, label, haystack, needle string) {
	t.Helper()
	if strings.Contains(haystack, needle) {
		t.Fatalf("%s unexpectedly contains %q", label, needle)
	}
}

type mobileBase struct {
	t        *testing.T
	tmp      string
	ctrlSock string
	ctrl     *client.Control
	ctrlProc *proc
	owner    *client.Identity
	spaceID  string
	authPub  []byte
	authHex  string
	fakeDir  string
}

func newMobileBase(t *testing.T, spaceName string, controlExtra ...string) *mobileBase {
	t.Helper()
	tmp := shortDir(t)
	ctrlProc, ctrlSock := startControl(t, tmp, controlExtra...)
	ctrl := client.DialControl(ctrlSock)
	owner := newIdentity(t, filepath.Join(tmp, "owner-keys"), "dev_owner")
	initRes := mustInitSpace(t, ctrl, owner, spaceName)
	b := &mobileBase{
		t: t, tmp: tmp, ctrlSock: ctrlSock, ctrl: ctrl, ctrlProc: ctrlProc, owner: owner,
		spaceID: initRes.GetSpaceId(), authPub: initRes.GetAuthorityPublicKey(),
		authHex: hex.EncodeToString(initRes.GetAuthorityPublicKey()),
	}
	b.fakeDir = b.copyFakeAdapters()
	return b
}

func (b *mobileBase) stopControl() {
	b.t.Helper()
	if b.ctrlProc != nil {
		b.ctrlProc.stop(false)
		b.ctrlProc = nil
	}
}

func (b *mobileBase) restartControl() {
	b.t.Helper()
	if b.ctrlProc != nil {
		b.ctrlProc.stop(false)
	}
	ctrlProc, ctrlSock := startControl(b.t, b.tmp)
	b.ctrlProc = ctrlProc
	b.ctrlSock = ctrlSock
	b.ctrl = client.DialControl(ctrlSock)
}

func (b *mobileBase) copyFakeAdapters() string {
	b.t.Helper()
	fakeDir := filepath.Join(b.tmp, "fake-bin")
	if err := os.MkdirAll(fakeDir, 0o700); err != nil {
		b.t.Fatal(err)
	}
	for _, name := range []string{"fake-codex", "fake-claude", "fake-opencode"} {
		data, err := os.ReadFile(filepath.Join(binDir, name))
		if err != nil {
			b.t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(fakeDir, name), data, 0o700); err != nil {
			b.t.Fatal(err)
		}
	}
	return fakeDir
}

func (b *mobileBase) fakeEnv(prefix string, extra ...string) []string {
	env := []string{
		"PATH=" + b.fakeDir + ":" + os.Getenv("PATH"),
		"FAKE_CODEX_STATE_FILE=" + filepath.Join(b.tmp, prefix+"-codex-state.json"),
		"FAKE_CODEX_LOG_FILE=" + filepath.Join(b.tmp, prefix+"-codex-log.jsonl"),
		"FAKE_OPENCODE_LIST_FILE=" + filepath.Join(b.tmp, prefix+"-opencode-list.json"),
		"FAKE_CLAUDE_LOG_FILE=" + filepath.Join(b.tmp, prefix+"-claude-log.txt"),
		"CLAUDE_CONFIG_DIR=" + filepath.Join(b.tmp, prefix+"-claude-home"),
		"FAKE_OPENCODE_LOG_FILE=" + filepath.Join(b.tmp, prefix+"-opencode-log.txt"),
		"FAKE_CLAUDE_AGENTS_FILE=" + filepath.Join(b.tmp, prefix+"-claude-agents.json"),
		"FAKE_OPENCODE_EXPORT_DIR=" + filepath.Join(b.tmp, prefix+"-opencode-export"),
		"FAKE_CODEX_SECRET=" + e2eSecret,
		"FAKE_CLAUDE_SECRET=" + e2eSecret,
		"FAKE_OPENCODE_SECRET=" + e2eSecret,
	}
	return append(env, extra...)
}

func (b *mobileBase) fakeAdapterArgs() []string {
	return []string{
		"--codex-bin", filepath.Join(b.fakeDir, "fake-codex"),
		"--claude-bin", filepath.Join(b.fakeDir, "fake-claude"),
		"--opencode-bin", filepath.Join(b.fakeDir, "fake-opencode"),
	}
}

type mobileNode struct {
	b          *mobileBase
	name       string
	nodeID     string
	display    string
	dataDir    string
	keysDir    string
	sock       string
	proc       *proc
	node       *client.Node
	directAddr string
	tailAddr   string
	env        []string
	extra      []string
}

func (b *mobileBase) startNode(name string, opts ...func(*mobileNode)) *mobileNode {
	b.t.Helper()
	n := &mobileNode{b: b, name: name, nodeID: "node_" + name, display: "节点 " + name}
	n.dataDir = filepath.Join(b.tmp, name)
	n.keysDir = filepath.Join(n.dataDir, "keys")
	n.extra = b.fakeAdapterArgs()
	n.env = b.fakeEnv(name)
	for _, opt := range opts {
		opt(n)
	}
	mustRegisterNode(b.t, b.ctrl, b.owner, b.spaceID, n.nodeID, n.keysDir, n.display)
	n.proc, n.sock = startNodeNamed(b.t, b.tmp, name, nodeOpts{
		controlSock: b.ctrlSock, spaceID: b.spaceID, nodeID: n.nodeID, authPubHex: b.authHex,
		extra: n.extra,
	}, n.env...)
	n.node = client.DialNode(n.sock)
	b.t.Cleanup(func() {
		if b.t.Failed() {
			b.t.Logf("node %s log:\n%s", n.name, n.proc.log.String())
		}
	})
	return n
}

func withDirect(n *mobileNode) {
	n.directAddr = freeLocalAddr(n.b.t, "127.0.0.1")
	n.extra = append(n.extra, "--direct-listen", n.directAddr)
}

func withTailscale(n *mobileNode) {
	n.tailAddr = freeLocalAddr(n.b.t, "127.0.0.1")
	n.extra = append(n.extra, "--tailscale-listen", n.tailAddr)
}

func withEnv(env ...string) func(*mobileNode) {
	return func(n *mobileNode) { n.env = append(n.env, env...) }
}

func (b *mobileBase) issueInvite(role string, scope domain.NodeScope, ttl time.Duration) (token, inviteID string, expiresAt int64) {
	b.t.Helper()
	now := time.Now().UnixMilli()
	exp := now + ttl.Milliseconds()
	req, err := b.owner.SignedIssueInviteRequest(b.spaceID, domain.NewID("op"), role, scope, now, exp)
	if err != nil {
		b.t.Fatal(err)
	}
	res, err := b.ctrl.IssueInvite(context.Background(), req)
	if err != nil {
		b.t.Fatalf("issue invite: %v", err)
	}
	return res.GetToken(), res.GetInviteId(), res.GetExpiresAt()
}

func (b *mobileBase) approveClaim(claimID string) {
	b.t.Helper()
	now := time.Now().UnixMilli()
	req, err := b.owner.SignedApproveInviteClaimRequest(b.spaceID, domain.NewID("op"), claimID, now, now+5*60*1000)
	if err != nil {
		b.t.Fatal(err)
	}
	if _, err := b.ctrl.ApproveInviteClaim(context.Background(), req); err != nil {
		b.t.Fatalf("approve claim %s: %v", claimID, err)
	}
}

func mobileQRPayload(spaceID, authHex, token, label, relayURL string, hints []map[string]string) string {
	payload := map[string]any{
		"v": 1, "space_id": spaceID, "authority_public_key": authHex,
		"invite_token": token, "space_label": label,
	}
	if relayURL != "" {
		payload["relay_url"] = relayURL
	}
	if len(hints) > 0 {
		payload["qr_hints"] = hints
	}
	data, _ := json.Marshal(payload)
	return string(data)
}

func (b *mobileBase) startMobile(name string, extra ...string) *mobileHandle {
	b.t.Helper()
	return startMobile(b.t, b.tmp, name, filepath.Join(b.tmp, name+"-mobile"), b.ctrlSock, extra...)
}

func (b *mobileBase) startMobileForSpace(name, spaceID, authHex string, extra ...string) *mobileHandle {
	b.t.Helper()
	args := []string{"--space-id", spaceID, "--authority-public-key", authHex}
	args = append(args, extra...)
	return startMobile(b.t, b.tmp, name, filepath.Join(b.tmp, name+"-mobile"), b.ctrlSock, args...)
}

func (b *mobileBase) pairMobile(h *mobileHandle, role string, scope domain.NodeScope) (map[string]any, string) {
	b.t.Helper()
	return b.pairMobileWithQR(h, role, scope, nil, "")
}

func (b *mobileBase) pairMobileWithQR(h *mobileHandle, role string, scope domain.NodeScope, hints []map[string]string, relayURL string) (map[string]any, string) {
	b.t.Helper()
	token, _, _ := b.issueInvite(role, scope, 10*time.Minute)
	qr := mobileQRPayload(b.spaceID, b.authHex, token, "Mobile Home", relayURL, hints)
	scan := h.mustPost("/api/pairing/scan", map[string]any{"payload": qr})
	if str(scan, "state") != "confirming_owner" || str(scan, "claim_id") == "" {
		b.t.Fatalf("scan view=%v", scan)
	}
	if int(num(scan, "steps_required")) != 2 {
		b.t.Fatalf("pairing steps=%v", scan["steps_required"])
	}
	claimID := str(scan, "claim_id")
	b.approveClaim(claimID)
	proj := h.mustPost("/api/refresh", nil)
	if str(proj, "pairing_state") != "active" {
		b.t.Fatalf("paired projection=%v", proj)
	}
	return proj, claimID
}

func (b *mobileBase) revokeInvite(inviteID string) {
	b.t.Helper()
	now := time.Now().UnixMilli()
	req, err := b.owner.SignedRevokeInviteRequest(b.spaceID, domain.NewID("op"), inviteID, now, now+5*60*1000)
	if err != nil {
		b.t.Fatal(err)
	}
	if _, err := b.ctrl.RevokeInvite(context.Background(), req); err != nil {
		b.t.Fatalf("revoke invite %s: %v", inviteID, err)
	}
}

func (n *mobileNode) resolveApprovalOwned(sessionID, approvalID, decision string) *lemonadev1.SubmitCommandResponse {
	n.b.t.Helper()
	s := n.getSession(sessionID)
	if s == nil {
		n.b.t.Fatalf("session %s missing", sessionID)
	}
	env := signedCmd(n.b.t, n.b.owner, n.b.spaceID, n.nodeID, domain.CommandTypeApprovalResolve, sessionID, s.incarnationID, s.state, s.epoch,
		domain.EncodeApprovalResolvePayload(domain.ApprovalResolvePayload{ApprovalID: approvalID, Decision: decision}))
	return submitCommand(n.b.t, n.node, env)
}

func (n *mobileNode) waitSessionState(sessionID, want string) {
	n.b.t.Helper()
	waitFor(n.b.t, 8*time.Second, "session "+sessionID+" state "+want, func() (bool, error) {
		s := n.getSession(sessionID)
		return s != nil && s.state == want, nil
	})
}

func (h *mobileHandle) expectErrorCode(path string, body any, wantCode string) map[string]any {
	h.t.Helper()
	status, obj, raw := h.post(path, body)
	if status < 400 {
		h.t.Fatalf("POST %s status=%d want error %q body=%s", path, status, wantCode, raw)
	}
	if str(obj, "code") != wantCode {
		h.t.Fatalf("POST %s status=%d code=%q want=%q body=%s", path, status, str(obj, "code"), wantCode, raw)
	}
	if str(obj, "description") == "" || objField(obj, "next_action") == nil {
		h.t.Fatalf("POST %s error missing description/next_action: %s", path, raw)
	}
	return obj
}

func (h *mobileHandle) expectViewError(path string, body any, view map[string]any, wantCode string) {
	h.t.Helper()
	_ = path
	_ = body
	if str(view, "state") != "failed" || str(view, "reason_code") != wantCode || str(view, "display_state") != "未完成" {
		h.t.Fatalf("expected failed view code %s, got %v", wantCode, view)
	}
	ev := objField(view, "error")
	if ev == nil || str(ev, "code") != wantCode || str(ev, "description") == "" || objField(ev, "next_action") == nil {
		h.t.Fatalf("view error missing %s: %v", wantCode, view)
	}
}

func (b *mobileBase) createTicketForNode(node *mobileNode, title, riskText string) string {
	b.t.Helper()
	return b.createTicketWithEvidence(node, title, "完成里程碑", riskText)
}

func (b *mobileBase) installObservedFixtures(node *mobileNode, sentinel string) {
	b.t.Helper()
	claudeDir := filepath.Join(b.tmp, node.name+"-claude-home", "projects", "demo")
	if err := os.MkdirAll(claudeDir, 0o700); err != nil {
		b.t.Fatal(err)
	}
	claudeJSONL := filepath.Join(claudeDir, "c-session-1.jsonl")
	claudeLine := `{"type":"session","sessionId":"c-session-1","cwd":"/tmp/` + sentinel + `"}
{"type":"user","message":{"content":"` + sentinel + ` claude body"},"timestamp":"2026-12-17T10:00:00.000Z"}
{"type":"assistant","message":{"content":[{"type":"text","text":"` + sentinel + ` claude reply"}]},"timestamp":"2026-12-17T10:00:01.000Z"}`
	if err := os.WriteFile(claudeJSONL, []byte(claudeLine+"\n"), 0o600); err != nil {
		b.t.Fatal(err)
	}
	openList := filepath.Join(b.tmp, node.name+"-opencode-list.json")
	if err := os.WriteFile(openList, []byte(`[{"id":"o-session-1","title":"`+sentinel+` opencode title","cwd":"/tmp/`+sentinel+`","modelID":"fake/opencode-model","time":{"updated":1765960800000},"parentID":""}]`), 0o600); err != nil {
		b.t.Fatal(err)
	}
	openExport := filepath.Join(b.tmp, node.name+"-opencode-export")
	if err := os.MkdirAll(openExport, 0o700); err != nil {
		b.t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(openExport, "o-session-1.json"),
		[]byte(`{"messages":[{"info":{"role":"user"},"parts":[{"type":"text","text":"`+sentinel+` opencode body"}]},{"info":{"role":"assistant","modelID":"fake/opencode-model"},"parts":[{"type":"text","text":"`+sentinel+` opencode reply"}]}]}`), 0o600); err != nil {
		b.t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(b.tmp, node.name+"-claude-agents.json"),
		[]byte(`[{"sessionId":"c-session-2","name":"`+sentinel+` claude background","model":"claude-model","cwd":"/tmp/`+sentinel+`","updatedAt":1765960900000}]`), 0o600); err != nil {
		b.t.Fatal(err)
	}
}

func (n *mobileNode) startCodexSession(behavior, scenario string) (sessionID, incarnationID string) {
	n.b.t.Helper()
	cfg := map[string]any{"cwd": "/tmp", "model": behavior}
	if scenario != "" {
		var extra map[string]any
		if err := json.Unmarshal([]byte(scenario), &extra); err != nil {
			n.b.t.Fatal(err)
		}
		for k, v := range extra {
			cfg[k] = v
		}
	}
	raw, _ := json.Marshal(cfg)
	env := signedCmd(n.b.t, n.b.owner, n.b.spaceID, n.nodeID, domain.CommandTypeSessionStart, "", "", "", 0,
		domain.EncodeSessionStartPayload(domain.SessionStartPayload{Adapter: "codex", Scenario: raw}))
	res := submitCommand(n.b.t, n.node, env)
	if res.GetStatus() != domain.CommandAccepted || res.GetSessionId() == "" {
		n.b.t.Fatalf("session.start=%+v", res)
	}
	waitFor(n.b.t, 8*time.Second, "codex session running", func() (bool, error) {
		s := n.getSession(res.GetSessionId())
		return s != nil && s.state == domain.IncarnationRunning, nil
	})
	return res.GetSessionId(), res.GetIncarnationId()
}

func (n *mobileNode) getSession(sessionID string) *lemonadeSessionView {
	n.b.t.Helper()
	rr := deviceReadReq(n.b.t, n.b.owner, n.b.spaceID, domain.TargetServiceNode, domain.RequestKindSession, sessionID, 5*time.Minute)
	s, err := n.node.GetSession(context.Background(), rr, sessionID)
	if err != nil {
		return nil
	}
	return &lemonadeSessionView{sessionID: s.GetSessionId(), state: s.GetState(), epoch: s.GetEpoch(), incarnationID: s.GetIncarnationId()}
}

type lemonadeSessionView struct {
	sessionID     string
	state         string
	epoch         uint64
	incarnationID string
}

func (n *mobileNode) snapshot(sessionID string) (state string, epoch uint64, pendingApproval string) {
	n.b.t.Helper()
	rr := deviceReadReq(n.b.t, n.b.owner, n.b.spaceID, domain.TargetServiceNode, domain.RequestKindSnapshot, sessionID, 5*time.Minute)
	snap, err := n.node.GetSnapshot(context.Background(), rr, sessionID, sessionID)
	if err != nil {
		n.b.t.Fatalf("get snapshot %s: %v", sessionID, err)
	}
	if snap.GetSession() != nil {
		state = snap.GetSession().GetState()
		epoch = snap.GetSession().GetEpoch()
	}
	for _, ap := range snap.GetPendingApprovals() {
		if ap.GetStatus() == domain.ApprovalPending {
			pendingApproval = ap.GetApprovalId()
		}
	}
	return
}

func (n *mobileNode) promptAndWaitApproval(sessionID, text string) string {
	n.b.t.Helper()
	s := n.getSession(sessionID)
	if s == nil {
		n.b.t.Fatalf("session %s missing", sessionID)
	}
	env := signedCmd(n.b.t, n.b.owner, n.b.spaceID, n.nodeID, domain.CommandTypeSessionSend, sessionID, s.incarnationID, s.state, s.epoch,
		domain.EncodeSessionSendPromptPayload(domain.SessionSendPromptPayload{Text: text}))
	res := submitCommand(n.b.t, n.node, env)
	if res.GetStatus() != domain.CommandAccepted {
		n.b.t.Fatalf("prompt=%+v", res)
	}
	waitFor(n.b.t, 8*time.Second, "session waiting approval", func() (bool, error) {
		st, _, _ := n.snapshot(sessionID)
		return st == domain.IncarnationWaitingApproval, nil
	})
	_, _, approvalID := n.snapshot(sessionID)
	if approvalID == "" {
		n.b.t.Fatalf("no pending approval for %s", sessionID)
	}
	return approvalID
}

func (b *mobileBase) createTicketWithEvidence(node *mobileNode, title, milestoneText, riskText string, raw ...string) (ticketID string) {
	nodeID := node.nodeID
	b.t.Helper()
	ctx := context.Background()
	now := time.Now()
	rawGoal := "完成 " + title
	criterionText := "可验证"
	commitRef, diffRef, statsRef, testRef := "log", "diff", "stats", "test"
	if len(raw) > 0 {
		rawGoal = raw[0]
		criterionText = raw[0]
		commitRef, diffRef, statsRef, testRef = raw[0]+"-commit", raw[0]+"-diff", raw[0]+"-stats", raw[0]+"-test"
	}
	create := client.TicketCommandInput{
		CommandID: domain.NewID("cmd"), Type: domain.CommandTypeTicketCreate, SpaceID: b.spaceID,
		Payload: domain.TicketCommandPayload{
			Title: title, RawGoal: rawGoal,
			AcceptanceCriteria: []domain.AcceptanceCriterion{{CriterionID: "crit-1", Text: criterionText}},
			Milestones:         []domain.Milestone{{MilestoneID: "ms-1", Text: milestoneText, State: "pending"}},
			WorkspaceSpec:      &domain.WorkspaceSpec{Roots: []domain.WorkspaceRoot{{RepoID: "repo", PathPrefix: "app"}}},
			AllowedNodes:       []string{nodeID},
		},
		IssuedAt: now.UnixMilli(), ExpiresAt: now.Add(10 * time.Minute).UnixMilli(),
	}
	created, err := b.ctrl.SubmitTicketCommand(ctx, b.owner, create)
	if err != nil {
		b.t.Fatalf("ticket.create: %v", err)
	}
	attempt := submitTicketCommand(b.t, ctx, b.ctrl, b.owner, b.spaceID, domain.CommandTypeAttemptCreate, domain.TicketCommandPayload{
		TicketID: created.TicketID, Slice: &domain.AttemptSlice{CriterionID: "crit-1", Description: "实现"}, NodeID: nodeID,
	})
	bundleID := domain.NewBundleID()
	digests := map[string]string{"log": "d", "diff": "d", "stats": "d", "test": "d"}
	if len(raw) > 0 {
		digests = map[string]string{commitRef: "d", diffRef: "d", statsRef: "d", testRef: "d"}
	}
	bundle := domain.EvidenceBundleShape{
		BundleID: bundleID, TicketID: created.TicketID, AttemptID: attempt.AttemptID,
		State: domain.BundleReady, Generator: "node:e2e",
		CommitEvidence: []domain.CommitEvidence{{RepoID: "repo", ExitCode: 0, OutputRef: commitRef}},
		DiffEvidence:   []domain.DiffEvidence{{RepoID: "repo", ExitCode: 0, OutputRef: diffRef, StatsRef: statsRef}},
		TestEvidence:   []domain.TestEvidence{{Status: "passed", ExitCode: 0, OutputRef: testRef}},
		RiskEvidence:   []domain.RiskEvidence{{RiskID: "r1", Text: riskText, Severity: "low"}},
		Integrity: domain.EvidenceIntegrity{
			ArtifactDigests: digests,
			CollectedBy:     "node:e2e",
		},
	}
	bundle.Integrity.BundleDigest = evidence.DigestBundle(&bundle)
	if _, err := b.ctrl.SubmitEvidenceBundle(ctx, newIdentity(b.t, node.keysDir, node.nodeID), b.spaceID, bundle); err != nil {
		b.t.Fatalf("evidence.ingest: %v", err)
	}
	if _, err := b.ctrl.SubmitDelivery(ctx, b.owner, b.spaceID, created.TicketID, bundleID); err != nil {
		b.t.Fatalf("delivery.submit: %v", err)
	}
	return created.TicketID
}

func (h *mobileHandle) dataDirFiles() []string {
	var paths []string
	_ = filepath.Walk(h.dataDir, func(path string, info os.FileInfo, err error) error {
		if err == nil && !info.IsDir() {
			paths = append(paths, path)
		}
		return nil
	})
	if h.proc != nil {
		paths = append(paths, h.proc.logPath)
	}
	return paths
}

func mobileCachePath(dataDir, spaceID string) string {
	sum := sha256.Sum256([]byte(spaceID))
	return filepath.Join(dataDir, "directory-"+hex.EncodeToString(sum[:6])+".json")
}

func (h *mobileHandle) assertNoSecrets(label string, needles ...[]byte) {
	h.t.Helper()
	scanFiles(h.t, label, h.dataDirFiles(), needles...)
}

func mobileLog(h *mobileHandle) string { return h.proc.log.String() }

func formatJSON(v any) string {
	data, _ := json.MarshalIndent(v, "", "  ")
	return string(data)
}

var _ = fmt.Sprintf
