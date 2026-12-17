package runtime_test

import (
	"context"
	"database/sql"
	"encoding/json"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/lemonade-app/lemonade/internal/domain"
	"github.com/lemonade-app/lemonade/internal/runtime"
	"github.com/lemonade-app/lemonade/internal/workspace"
)

type wsRepo struct {
	path   string
	source workspace.RepoSource
	base   string
}

func wsGit(t *testing.T, dir string, args ...string) string {
	t.Helper()
	cmd := exec.Command("git", append([]string{"-C", dir}, args...)...)
	cmd.Env = append(os.Environ(), "GIT_AUTHOR_NAME=test", "GIT_AUTHOR_EMAIL=test@example.invalid",
		"GIT_COMMITTER_NAME=test", "GIT_COMMITTER_EMAIL=test@example.invalid")
	out, err := cmd.CombinedOutput()
	if err != nil {
		t.Fatalf("git %v: %v (%s)", args, err, out)
	}
	return strings.TrimSpace(string(out))
}

func newWSRepo(t *testing.T, path, repoID string) wsRepo {
	t.Helper()
	if err := os.MkdirAll(path, 0o755); err != nil {
		t.Fatal(err)
	}
	wsGit(t, path, "init", "-q")
	wsGit(t, path, "config", "user.email", "test@example.invalid")
	wsGit(t, path, "config", "user.name", "test")
	if err := os.WriteFile(filepath.Join(path, "README.md"), []byte("seed\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	wsGit(t, path, "add", "README.md")
	wsGit(t, path, "commit", "-qm", "seed")
	base := wsGit(t, path, "rev-parse", "HEAD")
	return wsRepo{path: path, source: workspace.RepoSource{RepoID: repoID, Path: path}, base: base}
}

type wsHarness struct {
	*harness
	wsRoot string
	repos  map[string]wsRepo
	spec   domain.WorkspaceSpec
}

func newWSHarness(t *testing.T) *wsHarness {
	t.Helper()
	dir := t.TempDir()
	wsRoot := filepath.Join(dir, "workspaces")
	if err := os.MkdirAll(wsRoot, 0o700); err != nil {
		t.Fatal(err)
	}
	repos := map[string]wsRepo{
		"repo_a": newWSRepo(t, filepath.Join(wsRoot, "sources", "repo_a"), "repo_a"),
		"repo_b": newWSRepo(t, filepath.Join(wsRoot, "sources", "repo_b"), "repo_b"),
	}
	userCheckout := filepath.Join(dir, "user-checkout")
	if err := os.MkdirAll(userCheckout, 0o755); err != nil {
		t.Fatal(err)
	}
	var h *harness
	h = newHarnessWith(t, func(hh *harness, cfg *runtime.Config) {
		cfg.WorkspaceRoot = wsRoot
		cfg.GitPath = "git"
		cfg.RepoSources = map[string]workspace.RepoSource{
			"repo_a": repos["repo_a"].source,
			"repo_b": repos["repo_b"].source,
		}
		cfg.UserCheckoutPaths = []string{userCheckout}
	})
	wh := &wsHarness{harness: h, wsRoot: wsRoot, repos: repos}
	wh.spec = domain.WorkspaceSpec{
		SpecID:   "spec_ws_1",
		TicketID: "ticket_1",
		Roots: []domain.WorkspaceRoot{
			{RepoID: "repo_a", PathPrefix: "packages/a", BaseRef: "HEAD", Role: "code", Purpose: "test"},
			{RepoID: "repo_a", PathPrefix: "packages/a/nested", BaseRef: "HEAD", Role: "code", Purpose: "test"},
			{RepoID: "repo_b", PathPrefix: "packages/b", BaseRef: "HEAD", Role: "code", Purpose: "test"},
		},
	}
	return wh
}

func (h *wsHarness) submitAndWait(env domain.CommandEnvelope) *runtime.CommandResult {
	h.t.Helper()
	_ = h.mustSubmit(env)
	h.waitIdle()
	return h.commandResult(env.CommandID)
}

func (h *wsHarness) resolve(attemptID string) *runtime.CommandResult {
	h.t.Helper()
	p := domain.EncodeWorkspaceResolvePayload(domain.WorkspaceResolvePayload{
		Spec:      mustEncodeSpec(h.t, h.spec),
		AttemptID: attemptID,
	})
	env := h.newCommand(h.owner, domain.CommandTypeWorkspaceResolve, "", "", domain.CommandPreconditions{}, p)
	return h.mustSubmit(env)
}

func (h *wsHarness) mustRejectTerminal(env domain.CommandEnvelope, code string) *runtime.CommandResult {
	h.t.Helper()
	res := h.submitAndWait(env)
	if res.Status != domain.CommandRejected || res.ReasonCode != code {
		h.t.Fatalf("command %s: status=%s reason=%s, want rejected/%s", env.Type, res.Status, res.ReasonCode, code)
	}
	return res
}

func mustEncodeSpec(t *testing.T, spec domain.WorkspaceSpec) []byte {
	t.Helper()
	b, err := domain.EncodeWorkspaceSpec(spec)
	if err != nil {
		t.Fatal(err)
	}
	return b
}

func (h *wsHarness) resolveAndWait(attemptID string) *runtime.CommandResult {
	h.t.Helper()
	res := h.resolve(attemptID)
	if res.Status != domain.CommandAccepted {
		h.t.Fatalf("resolve: status=%s reason=%s", res.Status, res.ReasonCode)
	}
	h.waitIdle()
	return h.commandResult(res.CommandID)
}

func wsResult(t *testing.T, res *runtime.CommandResult) map[string]any {
	t.Helper()
	var out map[string]any
	if err := json.Unmarshal(res.ResultJSON, &out); err != nil {
		t.Fatalf("decode result: %v", err)
	}
	return out
}

func wsResultWorktree(t *testing.T, res *runtime.CommandResult) map[string]any {
	t.Helper()
	out := wsResult(t, res)
	w, ok := out["workspace"].(map[string]any)
	if !ok {
		t.Fatalf("workspace result missing: %s", res.ResultJSON)
	}
	return w
}

func TestWorkspaceResolveGroupsByRepoAndPersists(t *testing.T) {
	h := newWSHarness(t)
	h.resolveAndWait("attempt_1")

	worktrees := h.queryInt(`SELECT COUNT(*) FROM worktrees WHERE attempt_id='attempt_1'`)
	if worktrees != 2 {
		t.Fatalf("worktrees=%d, want 2 (monorepo roots share one worktree)", worktrees)
	}
	resolutions := h.queryInt(`SELECT COUNT(*) FROM workspace_resolutions WHERE spec_id='spec_ws_1' AND attempt_id='attempt_1'`)
	if resolutions != 1 {
		t.Fatalf("resolutions=%d, want 1", resolutions)
	}

	resolved, err := h.node.GetWorkspace(context.Background(), h.ownerRead(domain.RequestKindWorkspace, "spec_ws_1"), "spec_ws_1")
	if err != nil {
		t.Fatal(err)
	}
	if len(resolved.Worktrees) != 2 {
		t.Fatalf("resolved worktrees=%d, want 2", len(resolved.Worktrees))
	}
	for _, w := range resolved.Worktrees {
		if w.BaseSHA != h.repos[w.RepositoryID].base {
			t.Fatalf("repo %s base=%s, want %s", w.RepositoryID, w.BaseSHA, h.repos[w.RepositoryID].base)
		}
		if w.Status != domain.WorktreeStatusReady {
			t.Fatalf("worktree status=%s, want ready", w.Status)
		}
		if w.Path == "" {
			t.Fatal("worktree path is empty")
		}
	}
	if got := len(resolved.Prefixes["repo_a"]); got != 1 {
		t.Fatalf("repo_a prefixes=%d, want 1 after nested merge", got)
	}

	evs := h.events("node:" + h.nodeID)
	found := false
	for _, ev := range evs {
		if ev.Type == "worktree.resolved" {
			found = true
			if strings.Contains(string(ev.Payload), "/") && strings.Contains(string(ev.Payload), "workspaces") {
				t.Fatalf("event leaked path: %s", ev.Payload)
			}
		}
	}
	if !found {
		t.Fatal("missing worktree.resolved event")
	}
}

func TestWorkspaceResolveInvalidBaseRef(t *testing.T) {
	h := newWSHarness(t)
	spec := h.spec
	spec.Roots = []domain.WorkspaceRoot{{
		RepoID: "repo_a", PathPrefix: "packages/a", BaseRef: "no-such-ref", Role: "code", Purpose: "test",
	}}
	b, err := domain.EncodeWorkspaceSpec(spec)
	if err != nil {
		t.Fatal(err)
	}
	env := h.newCommand(h.owner, domain.CommandTypeWorkspaceResolve, "", "", domain.CommandPreconditions{}, domain.EncodeWorkspaceResolvePayload(domain.WorkspaceResolvePayload{Spec: b, AttemptID: "attempt_bad"}))
	h.mustRejectTerminal(env, domain.CodeInvalidBaseRef)
	if got := h.queryInt(`SELECT COUNT(*) FROM worktrees WHERE attempt_id='attempt_bad'`); got != 0 {
		t.Fatalf("worktrees=%d, want 0 after invalid base ref", got)
	}
}

func TestWorkspaceLeaseAcquireConflictAndEpoch(t *testing.T) {
	h := newWSHarness(t)
	h.resolveAndWait("attempt_lease")
	sess1, inc1 := h.startPlainSession("one")
	sess2, _ := h.startPlainSession("two")

	acquire := func(sessionID, incarnationID string) *runtime.CommandResult {
		p := domain.EncodeWorkspaceLeaseAcquirePayload(domain.WorkspaceLeaseAcquirePayload{
			SpecID: "spec_ws_1", AttemptID: "attempt_lease", RepoID: "repo_a", SessionID: sessionID,
		})
		return h.mustSubmit(h.newCommand(h.owner, domain.CommandTypeWorkspaceLeaseAcquire, sessionID, incarnationID, domain.CommandPreconditions{}, p))
	}

	res1 := acquire(sess1, inc1)
	h.waitIdle()
	res1 = h.commandResult(res1.CommandID)
	if res1.Status != domain.CommandCompleted {
		t.Fatalf("acquire 1: %s %s", res1.Status, res1.ReasonCode)
	}
	lease1ID := wsResult(t, res1)["workspace"].(map[string]any)["lease_id"].(string)
	lease1, err := h.node.GetLease(context.Background(), h.ownerRead(domain.RequestKindLease, lease1ID), lease1ID)
	if err != nil {
		t.Fatal(err)
	}
	if lease1.Epoch != 1 || lease1.State != domain.LeaseStateActive || lease1.SessionID != sess1 {
		t.Fatalf("lease1=%+v", lease1)
	}
	if got := h.queryInt(`SELECT COUNT(*) FROM leases WHERE worktree_id=? AND state='active'`, lease1.WorktreeID); got != 1 {
		t.Fatalf("active leases=%d, want 1", got)
	}

	conflictEnv := h.newCommand(h.owner, domain.CommandTypeWorkspaceLeaseAcquire, sess2, startIncarnationID(h, sess2), domain.CommandPreconditions{},
		domain.EncodeWorkspaceLeaseAcquirePayload(domain.WorkspaceLeaseAcquirePayload{
			SpecID: "spec_ws_1", AttemptID: "attempt_lease", RepoID: "repo_a", SessionID: sess2,
		}))
	h.mustRejectTerminal(conflictEnv, domain.CodeLeaseConflict)
	if got := h.queryInt(`SELECT COUNT(*) FROM leases WHERE worktree_id=? AND state='active'`, lease1.WorktreeID); got != 1 {
		t.Fatalf("active leases after conflict=%d, want 1", got)
	}
}

// Helpers that bind an acquire result to a fresh signed envelope for rejection assertions.
func startIncarnationID(h *wsHarness, sessionID string) string {
	sess, err := loadSessionForTest(h, sessionID)
	if err != nil {
		h.t.Fatal(err)
	}
	return sess
}

func loadSessionForTest(h *wsHarness, sessionID string) (string, error) {
	v := h.view(sessionID)
	return v.IncarnationID, nil
}

func TestWorkspaceLeaseRenewReleaseStaleEpoch(t *testing.T) {
	h := newWSHarness(t)
	h.resolveAndWait("attempt_epoch")
	sess, inc := h.startPlainSession("epoch")

	acquireEnv := h.newCommand(h.owner, domain.CommandTypeWorkspaceLeaseAcquire, sess, inc, domain.CommandPreconditions{},
		domain.EncodeWorkspaceLeaseAcquirePayload(domain.WorkspaceLeaseAcquirePayload{SpecID: "spec_ws_1", AttemptID: "attempt_epoch", RepoID: "repo_b", SessionID: sess}))
	acquire := h.submitAndWait(acquireEnv)
	leaseID := wsResult(t, acquire)["workspace"].(map[string]any)["lease_id"].(string)

	renewEnv := h.newCommand(h.owner, domain.CommandTypeWorkspaceLeaseRenew, sess, inc, domain.CommandPreconditions{},
		domain.EncodeWorkspaceLeaseRenewPayload(domain.WorkspaceLeaseRenewPayload{LeaseID: leaseID, ExpectedEpoch: 1, ExtendMS: 60_000}))
	renew := h.submitAndWait(renewEnv)
	if renew.Status != domain.CommandCompleted {
		t.Fatalf("renew: %s %s", renew.Status, renew.ReasonCode)
	}
	lease, _ := h.node.GetLease(context.Background(), h.ownerRead(domain.RequestKindLease, leaseID), leaseID)
	if lease.Epoch != 1 {
		t.Fatalf("renew changed epoch to %d", lease.Epoch)
	}

	releaseEnv := h.newCommand(h.owner, domain.CommandTypeWorkspaceLeaseRelease, sess, inc, domain.CommandPreconditions{},
		domain.EncodeWorkspaceLeaseReleasePayload(domain.WorkspaceLeaseReleasePayload{LeaseID: leaseID, ExpectedEpoch: 1, Reason: domain.LeaseReasonMerged}))
	release := h.submitAndWait(releaseEnv)
	if release.Status != domain.CommandCompleted {
		t.Fatalf("release: %s %s", release.Status, release.ReasonCode)
	}
	lease, _ = h.node.GetLease(context.Background(), h.ownerRead(domain.RequestKindLease, leaseID), leaseID)
	if lease.State != domain.LeaseStateReleased || lease.Epoch != 2 {
		t.Fatalf("released lease=%+v", lease)
	}

	late := h.newCommand(h.owner, domain.CommandTypeWorkspaceLeaseRenew, sess, inc, domain.CommandPreconditions{},
		domain.EncodeWorkspaceLeaseRenewPayload(domain.WorkspaceLeaseRenewPayload{LeaseID: leaseID, ExpectedEpoch: 1, ExtendMS: 60_000}))
	h.mustRejectTerminal(late, domain.CodeStaleLease)
}

func TestWorkspaceCheckpointAndCleanupPreservesDirty(t *testing.T) {
	h := newWSHarness(t)
	h.resolveAndWait("attempt_cp")
	sess, inc := h.startPlainSession("cp")

	acquireEnv := h.newCommand(h.owner, domain.CommandTypeWorkspaceLeaseAcquire, sess, inc, domain.CommandPreconditions{},
		domain.EncodeWorkspaceLeaseAcquirePayload(domain.WorkspaceLeaseAcquirePayload{SpecID: "spec_ws_1", AttemptID: "attempt_cp", RepoID: "repo_a", SessionID: sess}))
	acquire := h.submitAndWait(acquireEnv)
	leaseID := wsResult(t, acquire)["workspace"].(map[string]any)["lease_id"].(string)
	wtID := wsResult(t, acquire)["workspace"].(map[string]any)["worktree_id"].(string)

	cpEnv := h.newCommand(h.owner, domain.CommandTypeWorkspaceCheckpoint, sess, inc, domain.CommandPreconditions{},
		domain.EncodeWorkspaceCheckpointPayload(domain.WorkspaceCheckpointPayload{LeaseID: leaseID, ExpectedEpoch: 1, EventCursor: "cursor-1"}))
	cp := h.submitAndWait(cpEnv)
	if cp.Status != domain.CommandCompleted {
		t.Fatalf("checkpoint: %s %s", cp.Status, cp.ReasonCode)
	}
	cps, err := h.node.ListCheckpoints(context.Background(), h.ownerRead(domain.RequestKindCheckpoint, wtID), wtID)
	if err != nil {
		t.Fatal(err)
	}
	if len(cps) != 1 || cps[0].EventCursor != "cursor-1" || cps[0].HeadSHA != h.repos["repo_a"].base {
		t.Fatalf("checkpoints=%+v", cps)
	}

	h.mustSubmit(h.newCommand(h.owner, domain.CommandTypeWorkspaceLeaseRelease, sess, inc, domain.CommandPreconditions{},
		domain.EncodeWorkspaceLeaseReleasePayload(domain.WorkspaceLeaseReleasePayload{LeaseID: leaseID, ExpectedEpoch: 1, Reason: domain.LeaseReasonAbandoned})))
	h.waitIdle()

	cleanupEnv := func() domain.CommandEnvelope {
		return h.newCommand(h.owner, domain.CommandTypeWorkspaceCleanup, "", "", domain.CommandPreconditions{},
			domain.EncodeWorkspaceCleanupPayload(domain.WorkspaceCleanupPayload{RepoID: "repo_a", WorktreeID: wtID, LeaseID: leaseID, ExpectedEpoch: 2}))
	}

	// Add an untracked file to the worktree, so cleanup must preserve it.
	wtPath := h.queryString(`SELECT path FROM worktrees WHERE worktree_id=?`, wtID)
	if wtPath == "" {
		t.Fatal("worktree path missing")
	}
	if err := os.WriteFile(filepath.Join(wtPath, "dirty.txt"), []byte("keep\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	h.mustRejectTerminal(cleanupEnv(), domain.CodeDirtyWorkspace)
	if _, err := os.Stat(filepath.Join(wtPath, "dirty.txt")); err != nil {
		t.Fatalf("dirty file was removed: %v", err)
	}
	if _, err := h.node.GetWorktree(context.Background(), h.ownerRead(domain.RequestKindWorktree, wtID), wtID); err != nil {
		t.Fatalf("dirty worktree must remain visible: %v", err)
	}

	if err := os.Remove(filepath.Join(wtPath, "dirty.txt")); err != nil {
		t.Fatal(err)
	}
	clean := h.mustSubmit(cleanupEnv())
	if clean.Status != domain.CommandAccepted {
		t.Fatalf("clean cleanup: %s %s", clean.Status, clean.ReasonCode)
	}
	h.waitIdle()
	if _, err := h.node.GetWorktree(context.Background(), h.ownerRead(domain.RequestKindWorktree, wtID), wtID); err == nil {
		t.Fatal("cleaned worktree must not be visible")
	}
}

func TestWorkspaceLeaseExpiresOnReopen(t *testing.T) {
	h := newWSHarness(t)
	h.resolveAndWait("attempt_recover")
	sess, inc := h.startPlainSession("recover")

	acquireEnv := h.newCommand(h.owner, domain.CommandTypeWorkspaceLeaseAcquire, sess, inc, domain.CommandPreconditions{},
		domain.EncodeWorkspaceLeaseAcquirePayload(domain.WorkspaceLeaseAcquirePayload{SpecID: "spec_ws_1", AttemptID: "attempt_recover", RepoID: "repo_a", SessionID: sess}))
	acquire := h.submitAndWait(acquireEnv)
	leaseID := wsResult(t, acquire)["workspace"].(map[string]any)["lease_id"].(string)

	// Force the lease to be overdue in storage, then reopen.
	h.execDirect(`UPDATE leases SET expires_at=? WHERE lease_id=?`, domain.NowMillis(h.clock)-1, leaseID)
	h.close()
	h.reopen()
	h.sync()

	lease, err := h.node.GetLease(context.Background(), h.ownerRead(domain.RequestKindLease, leaseID), leaseID)
	if err != nil {
		t.Fatal(err)
	}
	if lease.State != domain.LeaseStateExpired || lease.Epoch != 2 {
		t.Fatalf("lease after restart=%+v, want expired epoch 2", lease)
	}
}

func TestWorkspaceReadAuthAndTargetBinding(t *testing.T) {
	h := newWSHarness(t)
	h.resolveAndWait("attempt_auth")

	resolved, err := h.node.GetWorkspace(context.Background(), h.ownerRead(domain.RequestKindWorkspace, "spec_ws_1"), "spec_ws_1")
	if err != nil || len(resolved.Worktrees) != 2 {
		t.Fatalf("get workspace: %v %+v", err, resolved)
	}

	rr := h.readRequest(h.viewer, domain.RequestKindWorktree, "wrong-id", time.Minute)
	if _, err := h.node.GetWorktree(context.Background(), rr, "actual-id"); err == nil {
		t.Fatal("target mismatch must be rejected")
	}
	rr = h.readRequest(h.revoked, domain.RequestKindWorktree, "actual-id", time.Minute)
	if _, err := h.node.GetWorktree(context.Background(), rr, "actual-id"); err == nil {
		t.Fatal("revoked device must be rejected")
	}
	rr = h.ownerRead(domain.RequestKindWorktree, "missing-id")
	if _, err := h.node.GetWorktree(context.Background(), rr, "missing-id"); !isCode(err, domain.CodeNotFound) {
		t.Fatalf("missing worktree error=%v, want not_found", err)
	}
}

func TestWorkspaceConcurrentAcquireIsSingleWriter(t *testing.T) {
	h := newWSHarness(t)
	h.resolveAndWait("attempt_concurrent")
	sessA, incA := h.startPlainSession("a")
	sessB, incB := h.startPlainSession("b")

	p := func(sess string) []byte {
		return domain.EncodeWorkspaceLeaseAcquirePayload(domain.WorkspaceLeaseAcquirePayload{
			SpecID: "spec_ws_1", AttemptID: "attempt_concurrent", RepoID: "repo_b", SessionID: sess,
		})
	}
	envA := h.newCommand(h.owner, domain.CommandTypeWorkspaceLeaseAcquire, sessA, incA, domain.CommandPreconditions{}, p(sessA))
	envB := h.newCommand(h.owner, domain.CommandTypeWorkspaceLeaseAcquire, sessB, incB, domain.CommandPreconditions{}, p(sessB))

	var wg sync.WaitGroup
	results := make([]*runtime.CommandResult, 2)
	errs := make([]error, 2)
	wg.Add(2)
	go func() { defer wg.Done(); results[0], errs[0] = h.submit(envA) }()
	go func() { defer wg.Done(); results[1], errs[1] = h.submit(envB) }()
	wg.Wait()
	h.waitIdle()
	accepted := 0
	conflicts := 0
	for i := range results {
		if errs[i] != nil {
			t.Fatalf("submit %d: %v", i, errs[i])
		}
		results[i] = h.commandResult(results[i].CommandID)
		switch {
		case results[i].Status == domain.CommandCompleted:
			accepted++
		case results[i].Status == domain.CommandRejected && results[i].ReasonCode == domain.CodeLeaseConflict:
			conflicts++
		default:
			t.Fatalf("result %d: %+v", i, results[i])
		}
	}
	if accepted != 1 || conflicts != 1 {
		t.Fatalf("accepted=%d conflicts=%d, want 1/1", accepted, conflicts)
	}
}

func isCode(err error, code string) bool {
	if err == nil {
		return false
	}
	if de, ok := domain.AsError(err); ok {
		return de.Code == code
	}
	return strings.Contains(err.Error(), code)
}

func TestWorkspaceMigrationV3IdempotentAndPreservesData(t *testing.T) {
	h := newWSHarness(t)
	h.resolveAndWait("attempt_migrate")
	sess, inc := h.startPlainSession("migrate")

	acquireEnv := h.newCommand(h.owner, domain.CommandTypeWorkspaceLeaseAcquire, sess, inc, domain.CommandPreconditions{},
		domain.EncodeWorkspaceLeaseAcquirePayload(domain.WorkspaceLeaseAcquirePayload{SpecID: "spec_ws_1", AttemptID: "attempt_migrate", RepoID: "repo_a", SessionID: sess}))
	acquire := h.submitAndWait(acquireEnv)
	leaseID := wsResult(t, acquire)["workspace"].(map[string]any)["lease_id"].(string)

	for _, table := range []string{"worktrees", "leases", "checkpoints", "workspace_resolutions"} {
		if n := h.queryInt(`SELECT COUNT(*) FROM sqlite_master WHERE type='table' AND name=?`, table); n != 1 {
			t.Fatalf("table %s: count=%d", table, n)
		}
	}
	if n := h.queryInt(`SELECT COUNT(*) FROM sqlite_master WHERE type='index' AND name='leases_active_worktree_idx'`); n != 1 {
		t.Fatal("missing leases_active_worktree_idx")
	}

	// The partial unique index forbids a second active lease on the same worktree.
	worktreeID := h.queryString(`SELECT worktree_id FROM leases WHERE lease_id=?`, leaseID)
	dup := "INSERT INTO leases(lease_id, worktree_id, repo_id, attempt_id, session_id, epoch, state, expires_at, created_at, updated_at) VALUES('dup_" + leaseID + "','" + worktreeID + "','repo_a','attempt_migrate','" + sess + "',99,'active',999999,1,1)"
	h.execDirectExpectError(dup)

	h.close()
	h.reopen()
	if got := h.queryInt(`SELECT COUNT(*) FROM worktrees WHERE attempt_id='attempt_migrate'`); got != 2 {
		t.Fatalf("worktrees after reopen=%d, want 2", got)
	}
	if got := h.queryInt(`SELECT COUNT(*) FROM schema_migrations`); got != 3 {
		t.Fatalf("migration rows=%d, want 3", got)
	}
}

func (h *wsHarness) execDirectExpectError(query string) {
	h.t.Helper()
	db, err := sql.Open("sqlite", "file:"+h.dbPath()+"?_pragma=busy_timeout(5000)")
	if err != nil {
		h.t.Fatal(err)
	}
	defer db.Close()
	if _, err := db.Exec(query); err == nil {
		h.t.Fatalf("query unexpectedly succeeded: %s", query)
	}
}
