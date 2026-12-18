package runtime_test

import (
	"bytes"
	"context"
	"crypto/ed25519"
	"database/sql"
	"encoding/json"
	"fmt"
	"log/slog"
	"os"
	"path/filepath"
	"sync"
	"testing"
	"time"

	_ "modernc.org/sqlite"

	"github.com/lemonade-app/lemonade/internal/domain"
	"github.com/lemonade-app/lemonade/internal/keystore"
	"github.com/lemonade-app/lemonade/internal/runtime"
	"github.com/lemonade-app/lemonade/internal/store"
)

type lockedBuffer struct {
	mu  sync.Mutex
	buf bytes.Buffer
}

func (b *lockedBuffer) Write(p []byte) (int, error) {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.buf.Write(p)
}

func (b *lockedBuffer) String() string {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.buf.String()
}

type fakeDirectoryClient struct {
	mu       sync.Mutex
	snap     *domain.SignedSnapshot
	err      error
	calls    int
	requests []domain.ReadRequest
}

func (f *fakeDirectoryClient) GetDirectorySnapshot(ctx context.Context, rr domain.ReadRequest) (*domain.SignedSnapshot, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	f.mu.Lock()
	defer f.mu.Unlock()
	f.calls++
	f.requests = append(f.requests, rr)
	if f.err != nil {
		return nil, f.err
	}
	if f.snap == nil {
		return nil, nil
	}
	return cloneSigned(f.snap), nil
}

func (f *fakeDirectoryClient) set(ss *domain.SignedSnapshot) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.snap = ss
	f.err = nil
}

func (f *fakeDirectoryClient) setError(err error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.err = err
}

func (f *fakeDirectoryClient) clearError() {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.err = nil
}

func (f *fakeDirectoryClient) callCount() int {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.calls
}

func (f *fakeDirectoryClient) lastRequest() domain.ReadRequest {
	f.mu.Lock()
	defer f.mu.Unlock()
	if len(f.requests) == 0 {
		return domain.ReadRequest{}
	}
	return f.requests[len(f.requests)-1]
}

func (f *fakeDirectoryClient) snapshotCopy() *domain.SignedSnapshot {
	f.mu.Lock()
	defer f.mu.Unlock()
	return cloneSigned(f.snap)
}

func cloneSigned(ss *domain.SignedSnapshot) *domain.SignedSnapshot {
	if ss == nil {
		return nil
	}
	cp := *ss
	cp.Blob = append([]byte(nil), ss.Blob...)
	cp.Signature = append([]byte(nil), ss.Signature...)
	cp.Digest = append([]byte(nil), ss.Digest...)
	return &cp
}

type testDevice struct {
	id     string
	role   string
	status string
	scope  domain.NodeScope
	pub    ed25519.PublicKey
	priv   ed25519.PrivateKey
}

type harness struct {
	t       *testing.T
	dir     string
	clock   *domain.FakeClock
	spaceID string
	nodeID  string

	authPub  ed25519.PublicKey
	authPriv ed25519.PrivateKey

	owner      *testDevice
	collab     *testDevice
	viewer     *testDevice
	revoked    *testDevice
	pending    *testDevice
	outOfScope *testDevice
	devices    []*testDevice

	nodeXPub []byte

	client  *fakeDirectoryClient
	logs    *lockedBuffer
	cfg     runtime.Config
	node    *runtime.Node
	snapTTL time.Duration
}

func newHarness(t *testing.T) *harness {
	t.Helper()
	return newHarnessWith(t, nil)
}

func newHarnessWith(t *testing.T, tweak func(h *harness, cfg *runtime.Config)) *harness {
	t.Helper()
	authPub, authPriv, err := domain.GenerateEd25519()
	if err != nil {
		t.Fatal(err)
	}
	h := &harness{
		t:        t,
		dir:      t.TempDir(),
		clock:    domain.NewFakeClock(time.UnixMilli(1_700_000_000_000).UTC()),
		spaceID:  "spc_1",
		nodeID:   "node_1",
		authPub:  authPub,
		authPriv: authPriv,
		client:   &fakeDirectoryClient{},
		logs:     &lockedBuffer{},
		snapTTL:  24 * time.Hour,
	}
	mk := func(id, role, status string, scope domain.NodeScope) *testDevice {
		pub, priv, err := domain.GenerateEd25519()
		if err != nil {
			t.Fatal(err)
		}
		d := &testDevice{id: id, role: role, status: status, scope: scope, pub: pub, priv: priv}
		h.devices = append(h.devices, d)
		return d
	}
	h.owner = mk("dev_owner", string(domain.RoleOwner), domain.StatusActive, domain.NodeScope{All: true})
	h.collab = mk("dev_collab", string(domain.RoleCollaborator), domain.StatusActive, domain.NodeScope{NodeIDs: []string{h.nodeID}})
	h.viewer = mk("dev_viewer", string(domain.RoleViewer), domain.StatusActive, domain.NodeScope{All: true})
	h.revoked = mk("dev_revoked", string(domain.RoleCollaborator), domain.StatusRevoked, domain.NodeScope{All: true})
	h.pending = mk("dev_pending", string(domain.RoleCollaborator), "pending", domain.NodeScope{All: true})
	h.outOfScope = mk("dev_out_of_scope", string(domain.RoleCollaborator), domain.StatusActive, domain.NodeScope{NodeIDs: []string{"node_other"}})

	// Pre-create the node key so the signed directory snapshot pins the real
	// Noise static key the runtime will present at the channel boundary.
	ks, err := keystore.NewFileKeyStore(filepath.Join(h.dir, "node", "keys"))
	if err != nil {
		t.Fatal(err)
	}
	xPriv, err := ks.GetOrCreate(context.Background(), h.nodeID, keystore.KindX25519)
	if err != nil {
		t.Fatal(err)
	}
	h.nodeXPub, err = domain.X25519Public(xPriv)
	if err != nil {
		t.Fatal(err)
	}

	h.publish(h.buildSnapshot(1, 1, nil))
	cfg := runtime.Config{
		DataDir:                  filepath.Join(h.dir, "node"),
		NodeID:                   h.nodeID,
		SpaceID:                  h.spaceID,
		AuthorityPublicKey:       h.authPub,
		Keys:                     ks,
		Clock:                    h.clock,
		DirectoryClient:          h.client,
		ApprovalTTL:              2 * time.Minute,
		ReadRequestTTL:           time.Minute,
		OfflineGrace:             12 * time.Hour,
		RetentionCount:           1000,
		RetentionDuration:        24 * time.Hour,
		SubscriptionBuffer:       32,
		SubscriptionWriteTimeout: 500 * time.Millisecond,
		Logger:                   slog.New(slog.NewTextHandler(h.logs, nil)),
	}
	if tweak != nil {
		tweak(h, &cfg)
	}
	h.cfg = cfg
	h.open()
	t.Cleanup(func() {
		if h.node != nil {
			_ = h.node.Close()
			h.node = nil
		}
	})
	return h
}

func (h *harness) open() {
	h.t.Helper()
	node, err := runtime.Open(context.Background(), h.cfg)
	if err != nil {
		h.t.Fatalf("open node: %v", err)
	}
	h.node = node
}

func (h *harness) close() {
	h.t.Helper()
	if h.node == nil {
		return
	}
	if err := h.node.Close(); err != nil {
		h.t.Fatalf("close node: %v", err)
	}
	h.node = nil
}

func (h *harness) reopen() {
	h.t.Helper()
	h.open()
}

func (h *harness) buildSnapshot(seq, auth uint64, mutate func(*domain.DirectorySnapshot)) *domain.DirectorySnapshot {
	now := domain.NowMillis(h.clock)
	snap := &domain.DirectorySnapshot{
		SpaceID:        h.spaceID,
		DirectorySeq:   seq,
		AuthVersion:    auth,
		IssuedAt:       now,
		ValidUntil:     now + h.snapTTL.Milliseconds(),
		AuthorityKeyID: keystore.FingerprintID(h.authPub),
	}
	for _, d := range h.devices {
		snap.Devices = append(snap.Devices, domain.DeviceEntry{
			DeviceID:      d.id,
			Ed25519Public: append([]byte(nil), d.pub...),
			X25519Public:  bytes.Repeat([]byte{7}, 32),
			Role:          d.role,
			Status:        d.status,
			NodeScope:     d.scope,
		})
	}
	snap.Nodes = []domain.NodeEntry{{
		NodeID: h.nodeID, Ed25519Public: bytes.Repeat([]byte{2}, 32),
		X25519Public: append([]byte(nil), h.nodeXPub...), Name: "test-node", Status: domain.StatusActive,
	}}
	if mutate != nil {
		mutate(snap)
	}
	return snap
}

func (h *harness) publish(snap *domain.DirectorySnapshot) *domain.SignedSnapshot {
	blob, sig, digest, err := domain.SignDirectorySnapshot(h.authPriv, snap)
	if err != nil {
		h.t.Fatalf("sign snapshot: %v", err)
	}
	ss := &domain.SignedSnapshot{
		Blob: blob, Signature: sig, Digest: digest, DirectorySeq: snap.DirectorySeq,
		AuthVersion: snap.AuthVersion, IssuedAt: snap.IssuedAt, ValidUntil: snap.ValidUntil, SpaceID: snap.SpaceID,
	}
	h.client.set(ss)
	return ss
}

func (h *harness) publishVersion(seq, auth uint64, mutate func(*domain.DirectorySnapshot)) *domain.SignedSnapshot {
	return h.publish(h.buildSnapshot(seq, auth, mutate))
}

func (h *harness) sync() {
	h.t.Helper()
	if err := h.node.SyncDirectory(context.Background()); err != nil {
		h.t.Fatalf("sync directory: %v", err)
	}
}

func (h *harness) sign(dev *testDevice, env domain.CommandEnvelope) domain.CommandEnvelope {
	h.t.Helper()
	if err := domain.SignCommandEnvelope(dev.priv, &env); err != nil {
		h.t.Fatalf("sign command: %v", err)
	}
	return env
}

func (h *harness) newCommandAt(dev *testDevice, cmdType, sessionID, incarnationID string, pre domain.CommandPreconditions, payload []byte, issued, expires int64) domain.CommandEnvelope {
	h.t.Helper()
	env := domain.CommandEnvelope{
		SchemaVersion: 1,
		SpaceID:       h.spaceID,
		CommandID:     domain.NewID("cmd"),
		Type:          cmdType,
		Target:        domain.CommandTarget{NodeID: h.nodeID, SessionID: sessionID, IncarnationID: incarnationID},
		Actor:         domain.CommandActor{Kind: "user", ID: dev.id, DeviceID: dev.id},
		IssuedAt:      issued,
		ExpiresAt:     expires,
		Preconditions: pre,
		Payload:       payload,
		SignerID:      dev.id,
	}
	return h.sign(dev, env)
}

func (h *harness) newCommand(dev *testDevice, cmdType, sessionID, incarnationID string, pre domain.CommandPreconditions, payload []byte) domain.CommandEnvelope {
	now := domain.NowMillis(h.clock)
	return h.newCommandAt(dev, cmdType, sessionID, incarnationID, pre, payload, now, now+60_000)
}

func (h *harness) submit(env domain.CommandEnvelope) (*runtime.CommandResult, error) {
	return h.node.SubmitCommand(context.Background(), env)
}

func (h *harness) mustSubmit(env domain.CommandEnvelope) *runtime.CommandResult {
	h.t.Helper()
	res, err := h.submit(env)
	if err != nil {
		h.t.Fatalf("submit %s: %v", env.Type, err)
	}
	return res
}

func (h *harness) mustReject(env domain.CommandEnvelope, code string) *runtime.CommandResult {
	h.t.Helper()
	res := h.mustSubmit(env)
	if res.Status != domain.CommandRejected || res.ReasonCode != code {
		h.t.Fatalf("command %s: status=%s reason=%s, want rejected/%s", env.Type, res.Status, res.ReasonCode, code)
	}
	return res
}

func (h *harness) waitIdle() {
	h.t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	if err := h.node.WaitIdle(ctx); err != nil {
		h.t.Fatalf("wait idle: %v", err)
	}
}

func (h *harness) readRequest(dev *testDevice, kind, targetID string, ttl time.Duration) domain.ReadRequest {
	h.t.Helper()
	now := domain.NowMillis(h.clock)
	rr := domain.ReadRequest{
		SchemaVersion: 1,
		SpaceID:       h.spaceID,
		RequestID:     domain.NewID("req"),
		SignerKind:    domain.SignerKindDevice,
		SignerID:      dev.id,
		TargetService: domain.TargetServiceNode,
		RequestKind:   kind,
		TargetID:      targetID,
		IssuedAt:      now,
		ExpiresAt:     now + ttl.Milliseconds(),
	}
	if err := domain.SignReadRequest(dev.priv, &rr); err != nil {
		h.t.Fatalf("sign read request: %v", err)
	}
	return rr
}

func (h *harness) ownerRead(kind, targetID string) domain.ReadRequest {
	return h.readRequest(h.owner, kind, targetID, time.Minute)
}

func (h *harness) view(sessionID string) *runtime.SessionView {
	h.t.Helper()
	v, err := h.node.GetSession(context.Background(), h.ownerRead(domain.RequestKindSession, sessionID), sessionID)
	if err != nil {
		h.t.Fatalf("get session: %v", err)
	}
	return v
}

func (h *harness) snapshot(sessionID string) *runtime.Snapshot {
	h.t.Helper()
	s, err := h.node.GetSnapshot(context.Background(), h.ownerRead(domain.RequestKindSnapshot, sessionID), sessionID, sessionID)
	if err != nil {
		h.t.Fatalf("get snapshot: %v", err)
	}
	return s
}

func (h *harness) approvals(sessionID string) []runtime.ApprovalView {
	h.t.Helper()
	list, err := h.node.ListApprovals(context.Background(), h.ownerRead(domain.RequestKindListApprovals, sessionID), sessionID)
	if err != nil {
		h.t.Fatalf("list approvals: %v", err)
	}
	return list
}

func (h *harness) commandResult(commandID string) *runtime.CommandResult {
	h.t.Helper()
	r, err := h.node.GetCommandResult(context.Background(), h.ownerRead(domain.RequestKindCommandResult, commandID), commandID)
	if err != nil {
		h.t.Fatalf("get command result %s: %v", commandID, err)
	}
	return r
}

func (h *harness) startSession(scenario []byte) (sessionID, incarnationID string) {
	h.t.Helper()
	payload := domain.EncodeSessionStartPayload(domain.SessionStartPayload{Adapter: "fake", Scenario: scenario})
	env := h.newCommand(h.owner, domain.CommandTypeSessionStart, "", "", domain.CommandPreconditions{}, payload)
	res := h.mustSubmit(env)
	if res.Status != domain.CommandCompleted || res.SessionID == "" || res.IncarnationID == "" {
		h.t.Fatalf("session.start result: %+v", res)
	}
	return res.SessionID, res.IncarnationID
}

func (h *harness) startToolSession(toolCallID, summary string) (string, string) {
	h.t.Helper()
	scenario, _ := json.Marshal(map[string]any{
		"mode": "tool", "tool_call_id": toolCallID, "action_kind": "shell", "action_summary": summary,
	})
	return h.startSession(scenario)
}

func (h *harness) startPlainSession(assistant string) (string, string) {
	h.t.Helper()
	scenario, _ := json.Marshal(map[string]any{"mode": "plain", "assistant": assistant})
	return h.startSession(scenario)
}

func (h *harness) sendPrompt(dev *testDevice, sessionID, text string) (*runtime.CommandResult, domain.CommandEnvelope) {
	h.t.Helper()
	v := h.view(sessionID)
	payload := domain.EncodeSessionSendPromptPayload(domain.SessionSendPromptPayload{Text: text})
	env := h.newCommand(dev, domain.CommandTypeSessionSend, sessionID, v.IncarnationID,
		domain.CommandPreconditions{Epoch: v.Epoch, State: v.State}, payload)
	res := h.mustSubmit(env)
	return res, env
}

func (h *harness) promptPlain(sessionID, text string) (*runtime.CommandResult, domain.CommandEnvelope) {
	h.t.Helper()
	res, env := h.sendPrompt(h.owner, sessionID, text)
	if res.Status != domain.CommandAccepted {
		h.t.Fatalf("send_prompt status = %s, want accepted", res.Status)
	}
	h.waitIdle()
	term := h.commandResult(env.CommandID)
	if term.Status != domain.CommandCompleted || term.Outcome != domain.OutcomeCompleted {
		h.t.Fatalf("prompt terminal result: %+v", term)
	}
	return term, env
}

func (h *harness) promptTool(sessionID, text string) (approvalID string, env domain.CommandEnvelope) {
	h.t.Helper()
	res, env := h.sendPrompt(h.owner, sessionID, text)
	if res.Status != domain.CommandAccepted {
		h.t.Fatalf("send_prompt status = %s, want accepted", res.Status)
	}
	h.waitIdle()
	term := h.commandResult(env.CommandID)
	if term.Status != domain.CommandCompleted || term.Outcome != domain.OutcomeCompleted || term.ApprovalID == "" {
		h.t.Fatalf("tool prompt terminal result: %+v", term)
	}
	snap := h.snapshot(sessionID)
	if snap.Session == nil || snap.Session.State != domain.IncarnationWaitingApproval || len(snap.PendingApprovals) != 1 {
		h.t.Fatalf("snapshot after tool prompt: %+v", snap)
	}
	return snap.PendingApprovals[0].ApprovalID, env
}

func (h *harness) pause(sessionID string) *runtime.CommandResult {
	h.t.Helper()
	v := h.view(sessionID)
	env := h.newCommand(h.owner, domain.CommandTypeSessionPause, sessionID, v.IncarnationID,
		domain.CommandPreconditions{Epoch: v.Epoch, State: v.State}, domain.EncodeSessionPausePayload())
	return h.mustSubmit(env)
}

func (h *harness) resume(sessionID string) *runtime.CommandResult {
	h.t.Helper()
	v := h.view(sessionID)
	env := h.newCommand(h.owner, domain.CommandTypeSessionResume, sessionID, v.IncarnationID,
		domain.CommandPreconditions{Epoch: v.Epoch, State: v.State}, domain.EncodeSessionResumePayload())
	return h.mustSubmit(env)
}

func (h *harness) stop(sessionID, reason string) *runtime.CommandResult {
	h.t.Helper()
	v := h.view(sessionID)
	env := h.newCommand(h.owner, domain.CommandTypeSessionStop, sessionID, v.IncarnationID,
		domain.CommandPreconditions{Epoch: v.Epoch, State: v.State}, domain.EncodeSessionStopPayload(domain.SessionStopPayload{Reason: reason}))
	return h.mustSubmit(env)
}

func (h *harness) resolveApproval(dev *testDevice, sessionID, approvalID, decision string) (*runtime.CommandResult, domain.CommandEnvelope) {
	h.t.Helper()
	v := h.view(sessionID)
	payload := domain.EncodeApprovalResolvePayload(domain.ApprovalResolvePayload{ApprovalID: approvalID, Decision: decision})
	env := h.newCommand(dev, domain.CommandTypeApprovalResolve, sessionID, v.IncarnationID,
		domain.CommandPreconditions{Epoch: v.Epoch, State: v.State}, payload)
	res := h.mustSubmit(env)
	return res, env
}

func (h *harness) dbPath() string {
	return filepath.Join(h.cfg.DataDir, "node.db")
}

func (h *harness) queryInt(query string, args ...any) int {
	h.t.Helper()
	db, err := sql.Open("sqlite", "file:"+h.dbPath()+"?mode=ro&_pragma=busy_timeout(5000)")
	if err != nil {
		h.t.Fatal(err)
	}
	defer db.Close()
	var n int
	if err := db.QueryRow(query, args...).Scan(&n); err != nil {
		h.t.Fatalf("query %q: %v", query, err)
	}
	return n
}

func (h *harness) queryString(query string, args ...any) string {
	h.t.Helper()
	db, err := sql.Open("sqlite", "file:"+h.dbPath()+"?mode=ro&_pragma=busy_timeout(5000)")
	if err != nil {
		h.t.Fatal(err)
	}
	defer db.Close()
	var s sql.NullString
	if err := db.QueryRow(query, args...).Scan(&s); err != nil {
		h.t.Fatalf("query %q: %v", query, err)
	}
	return s.String
}

func (h *harness) execDirect(query string, args ...any) {
	h.t.Helper()
	db, err := sql.Open("sqlite", "file:"+h.dbPath()+"?_pragma=busy_timeout(5000)")
	if err != nil {
		h.t.Fatal(err)
	}
	defer db.Close()
	if _, err := db.Exec(query, args...); err != nil {
		h.t.Fatalf("exec %q: %v", query, err)
	}
}

func (h *harness) effects() int {
	return h.queryInt(`SELECT COUNT(*) FROM fake_effects`)
}

func (h *harness) eventCount(streamID string) int {
	return h.queryInt(`SELECT COUNT(*) FROM events WHERE stream_id = ?`, streamID)
}

func (h *harness) eventCountType(streamID, typ string) int {
	return h.queryInt(`SELECT COUNT(*) FROM events WHERE stream_id = ? AND type = ?`, streamID, typ)
}

type eventRow struct {
	Seq        uint64
	EventID    string
	Type       string
	Visibility string
	Payload    []byte
}

func (h *harness) events(streamID string) []eventRow {
	h.t.Helper()
	db, err := sql.Open("sqlite", "file:"+h.dbPath()+"?mode=ro&_pragma=busy_timeout(5000)")
	if err != nil {
		h.t.Fatal(err)
	}
	defer db.Close()
	rows, err := db.Query(`SELECT seq, event_id, type, visibility, payload FROM events WHERE stream_id = ? ORDER BY seq`, streamID)
	if err != nil {
		h.t.Fatal(err)
	}
	defer rows.Close()
	var out []eventRow
	for rows.Next() {
		var r eventRow
		if err := rows.Scan(&r.Seq, &r.EventID, &r.Type, &r.Visibility, &r.Payload); err != nil {
			h.t.Fatal(err)
		}
		out = append(out, r)
	}
	if err := rows.Err(); err != nil {
		h.t.Fatal(err)
	}
	return out
}

func (h *harness) eventTypes(streamID string) []string {
	evs := h.events(streamID)
	out := make([]string, len(evs))
	for i, ev := range evs {
		out[i] = ev.Type
	}
	return out
}

func (h *harness) withStore(fn func(db *store.DB)) {
	h.t.Helper()
	h.close()
	db, err := store.Open(store.Config{Dir: h.cfg.DataDir, DBName: "node"})
	if err != nil {
		h.t.Fatalf("open store: %v", err)
	}
	defer func() {
		if err := db.Close(); err != nil {
			h.t.Fatalf("close store: %v", err)
		}
	}()
	fn(db)
}

func (h *harness) nodeKeyPub() []byte {
	h.t.Helper()
	ks, err := keystore.NewFileKeyStore(filepath.Join(h.cfg.DataDir, "keys"))
	if err != nil {
		h.t.Fatal(err)
	}
	pub, err := ks.PublicKey(context.Background(), h.cfg.NodeID, keystore.KindEd25519)
	if err != nil {
		h.t.Fatal(err)
	}
	return pub
}

func (h *harness) scanFileFor(needles ...[]byte) {
	h.t.Helper()
	base := h.dbPath()
	for _, path := range []string{base, base + "-wal"} {
		data, err := readFileIfExists(path)
		if err != nil {
			h.t.Fatal(err)
		}
		for _, n := range needles {
			if len(n) == 0 {
				continue
			}
			if bytes.Contains(data, n) || bytes.Contains(data, []byte(fmt.Sprintf("%x", n))) {
				h.t.Fatalf("file %s leaked sentinel %q", path, truncateBytes(n))
			}
		}
	}
}

func readFileIfExists(path string) ([]byte, error) {
	data, err := os.ReadFile(path)
	if os.IsNotExist(err) {
		return nil, nil
	}
	return data, err
}

func truncateBytes(b []byte) string {
	if len(b) > 32 {
		return string(b[:32]) + "..."
	}
	return string(b)
}

func errCode(err error) string {
	if err == nil {
		return ""
	}
	if de, ok := domain.AsError(err); ok {
		return de.Code
	}
	return err.Error()
}

func requireCode(t *testing.T, err error, code string) {
	t.Helper()
	if err == nil {
		t.Fatalf("expected error %s, got nil", code)
	}
	de, ok := domain.AsError(err)
	if !ok || de.Code != code {
		t.Fatalf("error = %v, want code %s", err, code)
	}
}

func requireRetryable(t *testing.T, err error, code string) {
	t.Helper()
	requireCode(t, err, code)
	de, _ := domain.AsError(err)
	if !de.Retryable {
		t.Fatalf("error %s not retryable", code)
	}
}

func waitFor(t *testing.T, timeout time.Duration, desc string, fn func() bool) {
	t.Helper()
	deadline := time.Now().Add(timeout)
	for {
		if fn() {
			return
		}
		if time.Now().After(deadline) {
			t.Fatalf("timeout waiting for %s", desc)
		}
		time.Sleep(5 * time.Millisecond)
	}
}

func resultField(t *testing.T, res *runtime.CommandResult, key string) any {
	t.Helper()
	var m map[string]any
	if err := json.Unmarshal(res.ResultJSON, &m); err != nil {
		t.Fatalf("result json %q: %v", string(res.ResultJSON), err)
	}
	return m[key]
}

func eventPayloadMap(t *testing.T, ev eventRow) map[string]any {
	t.Helper()
	var m map[string]any
	if err := json.Unmarshal(ev.Payload, &m); err != nil {
		t.Fatalf("event payload %q: %v", string(ev.Payload), err)
	}
	return m
}

func hasString(list []string, want string) bool {
	for _, s := range list {
		if s == want {
			return true
		}
	}
	return false
}
