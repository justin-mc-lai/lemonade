package workspace_test

import (
	"context"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync"
	"testing"

	"github.com/lemonade-app/lemonade/internal/domain"
	"github.com/lemonade-app/lemonade/internal/workspace"
)

type testEnv struct {
	t         *testing.T
	base      string
	root      string
	sourceA   string
	sourceB   string
	userCheck string
	baseSHA   string
	manager   *workspace.Manager
}

func newTestEnv(t *testing.T) *testEnv {
	t.Helper()
	if _, err := exec.LookPath("git"); err != nil {
		t.Skip("git not available")
	}
	base := t.TempDir()
	root := filepath.Join(base, "workspaces")
	// Managed clones live inside the workspace root per the safety boundary.
	sourceA := filepath.Join(root, "sources", "source-a")
	sourceB := filepath.Join(root, "sources", "source-b")
	userCheck := filepath.Join(base, "user-checkout")
	for _, dir := range []string{sourceA, sourceB, userCheck, root} {
		if err := os.MkdirAll(dir, 0o755); err != nil {
			t.Fatal(err)
		}
	}
	initRepo := func(dir string) {
		t.Helper()
		runGit(t, dir, "init", "-q", "-b", "main")
		runGit(t, dir, "config", "user.email", "test@example.invalid")
		runGit(t, dir, "config", "user.name", "Test")
		if err := os.WriteFile(filepath.Join(dir, "README.md"), []byte("init\n"), 0o644); err != nil {
			t.Fatal(err)
		}
		runGit(t, dir, "add", "README.md")
		runGit(t, dir, "commit", "-q", "-m", "init")
	}
	initRepo(sourceA)
	initRepo(sourceB)
	initRepo(userCheck)
	baseSHA := strings.TrimSpace(gitOut(t, sourceA, "rev-parse", "HEAD"))

	mgr, err := workspace.New(workspace.Config{
		WorkspaceRoot:     root,
		RepoSources:       map[string]workspace.RepoSource{"repo_a": {RepoID: "repo_a", Path: sourceA}, "repo_b": {RepoID: "repo_b", Path: sourceB}},
		UserCheckoutPaths: []string{userCheck},
	})
	if err != nil {
		t.Fatal(err)
	}
	return &testEnv{t: t, base: base, root: root, sourceA: sourceA, sourceB: sourceB, userCheck: userCheck, baseSHA: baseSHA, manager: mgr}
}

func runGit(t *testing.T, dir string, args ...string) {
	t.Helper()
	cmd := exec.Command("git", append([]string{"-C", dir}, args...)...)
	if out, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("git %v: %v: %s", args, err, out)
	}
}

func gitOut(t *testing.T, dir string, args ...string) string {
	t.Helper()
	cmd := exec.Command("git", append([]string{"-C", dir}, args...)...)
	out, err := cmd.Output()
	if err != nil {
		t.Fatalf("git %v: %v", args, err)
	}
	return string(out)
}

func (e *testEnv) spec(roots ...domain.WorkspaceRoot) domain.WorkspaceSpec {
	return domain.WorkspaceSpec{SpecID: "wsp_1", TicketID: "tkt_1", Roots: roots}
}

func codeIs(err error, code string) bool {
	de, ok := domain.AsError(err)
	return ok && de.Code == code
}

func TestResolveGroupsRootsCreatesWorktreesAndIsIdempotent(t *testing.T) {
	e := newTestEnv(t)
	ctx := context.Background()
	spec := e.spec(
		domain.WorkspaceRoot{RepoID: "repo_a", PathPrefix: "packages/a", BaseRef: "main"},
		domain.WorkspaceRoot{RepoID: "repo_a", PathPrefix: "packages/a/nested", BaseRef: "main"},
		domain.WorkspaceRoot{RepoID: "repo_b", PathPrefix: "lib", BaseRef: "main"},
	)
	resolved, err := e.manager.Resolve(ctx, spec, "att_1", "space")
	if err != nil {
		t.Fatal(err)
	}
	if len(resolved.Worktrees) != 2 {
		t.Fatalf("worktrees = %d, want 2", len(resolved.Worktrees))
	}
	if prefixes := resolved.Prefixes["repo_a"]; len(prefixes) != 1 || prefixes[0] != "packages/a" {
		t.Fatalf("nested prefixes not merged: %v", prefixes)
	}
	head := strings.TrimSpace(gitOut(t, resolved.Worktrees[0].Path, "rev-parse", "HEAD"))
	if head != e.baseSHA {
		t.Fatalf("head = %q, want %q", head, e.baseSHA)
	}
	branch := strings.TrimSpace(gitOut(t, resolved.Worktrees[0].Path, "rev-parse", "--abbrev-ref", "HEAD"))
	wantBranch := "lemonade/space/repo_a/att_1"
	if branch != wantBranch {
		t.Fatalf("branch = %q, want %q", branch, wantBranch)
	}
	// Main checkout must remain untouched.
	if got := strings.TrimSpace(gitOut(t, e.sourceA, "rev-parse", "--abbrev-ref", "HEAD")); got != "main" {
		t.Fatalf("main checkout branch changed: %q", got)
	}
	if got := strings.TrimSpace(gitOut(t, e.sourceA, "status", "--porcelain")); got != "" {
		t.Fatalf("main checkout dirty: %q", got)
	}

	again, err := e.manager.Resolve(ctx, spec, "att_1", "space")
	if err != nil {
		t.Fatal(err)
	}
	if again.Worktrees[0].WorktreeID != resolved.Worktrees[0].WorktreeID {
		t.Fatal("repeated resolve created a new worktree")
	}
	list := strings.TrimSpace(gitOut(t, e.sourceA, "worktree", "list"))
	if n := strings.Count(list, "lemonade/space/repo_a/att_1"); n != 1 {
		t.Fatalf("worktree list count = %d: %q", n, list)
	}
}

func TestInvalidBaseRefHasNoSideEffects(t *testing.T) {
	e := newTestEnv(t)
	ctx := context.Background()
	spec := e.spec(
		domain.WorkspaceRoot{RepoID: "repo_a", PathPrefix: "packages/a", BaseRef: "main"},
		domain.WorkspaceRoot{RepoID: "repo_b", PathPrefix: "lib", BaseRef: "does-not-exist"},
	)
	if _, err := e.manager.Resolve(ctx, spec, "att_bad", "space"); !codeIs(err, domain.CodeInvalidBaseRef) {
		t.Fatalf("err = %v, want invalid_base_ref", err)
	}
	if got := strings.TrimSpace(gitOut(t, e.sourceA, "worktree", "list")); strings.Contains(got, "att_bad") {
		t.Fatalf("worktree created for invalid spec: %q", got)
	}
}

func TestPathEscapeAndUserCheckoutRejected(t *testing.T) {
	e := newTestEnv(t)
	ctx := context.Background()
	badRoot := filepath.Join(e.base, "outside")
	if err := os.MkdirAll(badRoot, 0o755); err != nil {
		t.Fatal(err)
	}
	runGit(t, badRoot, "init", "-q", "-b", "main")
	runGit(t, badRoot, "config", "user.email", "test@example.invalid")
	runGit(t, badRoot, "config", "user.name", "Test")
	if err := os.WriteFile(filepath.Join(badRoot, "f"), []byte("x"), 0o644); err != nil {
		t.Fatal(err)
	}
	runGit(t, badRoot, "add", "f")
	runGit(t, badRoot, "commit", "-q", "-m", "init")

	for _, tc := range []struct {
		name string
		cfg  workspace.Config
	}{
		{name: "outside root", cfg: workspace.Config{WorkspaceRoot: e.root, RepoSources: map[string]workspace.RepoSource{"repo_x": {RepoID: "repo_x", Path: badRoot}}}},
		{name: "user checkout", cfg: workspace.Config{WorkspaceRoot: e.root, RepoSources: map[string]workspace.RepoSource{"repo_x": {RepoID: "repo_x", Path: e.userCheck}}}},
		{name: "relative path", cfg: workspace.Config{WorkspaceRoot: e.root, RepoSources: map[string]workspace.RepoSource{"repo_x": {RepoID: "repo_x", Path: "../source-a"}}}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			if _, err := workspace.New(tc.cfg); !codeIs(err, domain.CodeUnsafeWorkspacePath) {
				t.Fatalf("err = %v, want unsafe_workspace_path", err)
			}
		})
	}
	spec := e.spec(domain.WorkspaceRoot{RepoID: "repo_a", PathPrefix: "../escape", BaseRef: "main"})
	if _, err := e.manager.Resolve(ctx, spec, "att_escape", "space"); !codeIs(err, domain.CodeUnsafeWorkspacePath) {
		t.Fatalf("err = %v, want unsafe_workspace_path", err)
	}
	spec = e.spec(domain.WorkspaceRoot{RepoID: "repo_a", PathPrefix: "packages/a", BaseRef: "main"})
	if _, err := e.manager.Resolve(ctx, spec, "../att", "space"); !codeIs(err, domain.CodeUnsafeWorkspacePath) {
		t.Fatalf("err = %v, want unsafe_workspace_path for bad attempt segment", err)
	}
}

func TestLeaseLifecycleEpochAndConflict(t *testing.T) {
	e := newTestEnv(t)
	ctx := context.Background()
	spec := e.spec(domain.WorkspaceRoot{RepoID: "repo_a", PathPrefix: "packages/a", BaseRef: "main"})
	resolved, err := e.manager.Resolve(ctx, spec, "att_1", "space")
	if err != nil {
		t.Fatal(err)
	}
	wid := resolved.Worktrees[0].WorktreeID

	l1, err := e.manager.AcquireLease(ctx, workspace.AcquireLeaseInput{WorktreeID: wid, SessionID: "ses_1"})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := e.manager.AcquireLease(ctx, workspace.AcquireLeaseInput{WorktreeID: wid, SessionID: "ses_2"}); !codeIs(err, domain.CodeLeaseConflict) {
		t.Fatalf("err = %v, want lease_conflict", err)
	}

	renewed, err := e.manager.RenewLease(ctx, workspace.RenewLeaseInput{LeaseID: l1.LeaseID, SessionID: "ses_1", ExpectedEpoch: l1.Epoch, ExtendMS: 60000})
	if err != nil {
		t.Fatal(err)
	}
	if renewed.Epoch != l1.Epoch || renewed.ExpiresAt <= l1.ExpiresAt {
		t.Fatalf("renew changed epoch or did not extend: %+v", renewed)
	}

	released, err := e.manager.ReleaseLease(ctx, workspace.ReleaseLeaseInput{LeaseID: l1.LeaseID, SessionID: "ses_1", ExpectedEpoch: l1.Epoch, Reason: domain.LeaseReasonMerged})
	if err != nil {
		t.Fatal(err)
	}
	if released.Epoch != l1.Epoch+1 {
		t.Fatalf("epoch not incremented: %d -> %d", l1.Epoch, released.Epoch)
	}
	_, err = e.manager.Checkpoint(ctx, workspace.CheckpointInput{LeaseID: l1.LeaseID, SessionID: "ses_1", ExpectedEpoch: l1.Epoch, EventCursor: "evt_1"})
	if !codeIs(err, domain.CodeLeaseNotActive) && !codeIs(err, domain.CodeStaleLease) {
		t.Fatalf("late command err = %v", err)
	}
	l2, err := e.manager.AcquireLease(ctx, workspace.AcquireLeaseInput{WorktreeID: wid, SessionID: "ses_2"})
	if err != nil {
		t.Fatal(err)
	}
	if l2.Epoch != released.Epoch+1 {
		t.Fatalf("new lease epoch = %d, want %d", l2.Epoch, released.Epoch+1)
	}
}

func TestCheckpointAndDirtyCleanup(t *testing.T) {
	e := newTestEnv(t)
	ctx := context.Background()
	spec := e.spec(domain.WorkspaceRoot{RepoID: "repo_a", PathPrefix: "packages/a", BaseRef: "main"})
	resolved, err := e.manager.Resolve(ctx, spec, "att_1", "space")
	if err != nil {
		t.Fatal(err)
	}
	wid := resolved.Worktrees[0].WorktreeID
	lease, err := e.manager.AcquireLease(ctx, workspace.AcquireLeaseInput{WorktreeID: wid, SessionID: "ses_1"})
	if err != nil {
		t.Fatal(err)
	}
	path := resolved.Worktrees[0].Path
	if err := os.WriteFile(filepath.Join(path, "untracked.txt"), []byte("u"), 0o644); err != nil {
		t.Fatal(err)
	}
	cp, err := e.manager.Checkpoint(ctx, workspace.CheckpointInput{LeaseID: lease.LeaseID, SessionID: "ses_1", ExpectedEpoch: lease.Epoch, EventCursor: "evt_7"})
	if err != nil {
		t.Fatal(err)
	}
	if len(cp.UntrackedFiles) != 1 || cp.UntrackedFiles[0] != "untracked.txt" || cp.EventCursor != "evt_7" {
		t.Fatalf("checkpoint mismatch: %+v", cp)
	}
	if cp.HeadSHA != e.baseSHA {
		t.Fatalf("checkpoint head = %q", cp.HeadSHA)
	}
	if got := e.manager.Checkpoints(wid); len(got) != 1 || got[0].CheckpointID != cp.CheckpointID {
		t.Fatalf("checkpoints = %+v", got)
	}

	// Dirty worktree must be preserved on cleanup.
	if _, err := e.manager.ReleaseLease(ctx, workspace.ReleaseLeaseInput{LeaseID: lease.LeaseID, SessionID: "ses_1", ExpectedEpoch: lease.Epoch, Reason: domain.LeaseReasonAbandoned}); err != nil {
		t.Fatal(err)
	}
	released, _ := e.manager.Lease(lease.LeaseID)
	if err := e.manager.Cleanup(ctx, workspace.CleanupInput{WorktreeID: wid, LeaseID: released.LeaseID}); !codeIs(err, domain.CodeDirtyWorkspace) {
		t.Fatalf("err = %v, want dirty_workspace", err)
	}
	if _, err := os.Stat(filepath.Join(path, "untracked.txt")); err != nil {
		t.Fatalf("dirty file removed: %v", err)
	}
}

func TestCleanNonMergedWorktreeIsCleaned(t *testing.T) {
	e := newTestEnv(t)
	ctx := context.Background()
	spec := e.spec(domain.WorkspaceRoot{RepoID: "repo_a", PathPrefix: "packages/a", BaseRef: "main"})
	resolved, err := e.manager.Resolve(ctx, spec, "att_1", "space")
	if err != nil {
		t.Fatal(err)
	}
	wid := resolved.Worktrees[0].WorktreeID
	lease, err := e.manager.AcquireLease(ctx, workspace.AcquireLeaseInput{WorktreeID: wid, SessionID: "ses_1"})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := e.manager.ReleaseLease(ctx, workspace.ReleaseLeaseInput{LeaseID: lease.LeaseID, SessionID: "ses_1", ExpectedEpoch: lease.Epoch, Reason: domain.LeaseReasonMerged}); err != nil {
		t.Fatal(err)
	}
	released, _ := e.manager.Lease(lease.LeaseID)
	if err := e.manager.Cleanup(ctx, workspace.CleanupInput{WorktreeID: wid, LeaseID: released.LeaseID}); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(resolved.Worktrees[0].Path); !os.IsNotExist(err) {
		t.Fatalf("worktree path still exists: %v", err)
	}
	if got := strings.TrimSpace(gitOut(t, e.sourceA, "worktree", "list")); strings.Contains(got, "att_1") {
		t.Fatalf("worktree still registered: %q", got)
	}
}

func TestRecoverCreatingWorktreeAndConflict(t *testing.T) {
	e := newTestEnv(t)
	ctx := context.Background()
	spec := e.spec(domain.WorkspaceRoot{RepoID: "repo_a", PathPrefix: "packages/a", BaseRef: "main"})
	resolved, err := e.manager.Resolve(ctx, spec, "att_1", "space")
	if err != nil {
		t.Fatal(err)
	}
	wid := resolved.Worktrees[0].WorktreeID
	original := resolved.Worktrees[0]

	// Restore a fresh manager with the same records in creating state, as a
	// daemon would after a crash before the ready commit.
	conflictMgr, err := workspace.New(workspace.Config{
		WorkspaceRoot: e.root,
		RepoSources:   map[string]workspace.RepoSource{"repo_a": {RepoID: "repo_a", Path: e.sourceA}},
	})
	if err != nil {
		t.Fatal(err)
	}
	creating := original
	creating.Status = domain.WorktreeStatusCreating
	if err := conflictMgr.Restore([]domain.Worktree{creating}, nil, nil); err != nil {
		t.Fatal(err)
	}
	items, err := conflictMgr.Recover(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if len(items) != 1 || items[0].Status != domain.WorktreeStatusReady {
		t.Fatalf("recovery items = %+v", items)
	}
	got, ok := conflictMgr.Worktree(wid)
	if !ok || got.Status != domain.WorktreeStatusReady {
		t.Fatalf("worktree not ready after recovery: %+v ok=%v", got, ok)
	}

	// A worktree whose branch/HEAD differs from the record is a conflict and
	// stays unassignable.
	branchChanged := original
	branchChanged.Branch = "lemonade/space/repo_a/other"
	branchChanged.Status = domain.WorktreeStatusCreating
	conflictMgr2, err := workspace.New(workspace.Config{
		WorkspaceRoot: e.root,
		RepoSources:   map[string]workspace.RepoSource{"repo_a": {RepoID: "repo_a", Path: e.sourceA}},
	})
	if err != nil {
		t.Fatal(err)
	}
	if err := conflictMgr2.Restore([]domain.Worktree{branchChanged}, nil, nil); err != nil {
		t.Fatal(err)
	}
	items, err = conflictMgr2.Recover(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if len(items) != 1 || items[0].Code != domain.CodeWorktreeConflict {
		t.Fatalf("conflict recovery = %+v", items)
	}
	if _, err := conflictMgr2.AcquireLease(ctx, workspace.AcquireLeaseInput{WorktreeID: wid, SessionID: "ses_9"}); !codeIs(err, domain.CodeInvalidState) {
		t.Fatalf("conflict worktree assigned: %v", err)
	}
}

func TestConcurrentAcquireOnlyOneWins(t *testing.T) {
	e := newTestEnv(t)
	ctx := context.Background()
	spec := e.spec(domain.WorkspaceRoot{RepoID: "repo_a", PathPrefix: "packages/a", BaseRef: "main"})
	resolved, err := e.manager.Resolve(ctx, spec, "att_1", "space")
	if err != nil {
		t.Fatal(err)
	}
	wid := resolved.Worktrees[0].WorktreeID
	var wg sync.WaitGroup
	errs := make([]error, 8)
	for i := range errs {
		wg.Add(1)
		go func(i int) {
			defer wg.Done()
			_, errs[i] = e.manager.AcquireLease(ctx, workspace.AcquireLeaseInput{WorktreeID: wid, SessionID: fmt.Sprintf("ses_%d", i)})
		}(i)
	}
	wg.Wait()
	wins := 0
	for _, err := range errs {
		switch {
		case err == nil:
			wins++
		case codeIs(err, domain.CodeLeaseConflict):
		default:
			t.Fatalf("unexpected error: %v", err)
		}
	}
	if wins != 1 {
		t.Fatalf("winners = %d, want 1", wins)
	}
}

func TestExpiredLeaseIsNotTransferred(t *testing.T) {
	e := newTestEnv(t)
	ctx := context.Background()
	spec := e.spec(domain.WorkspaceRoot{RepoID: "repo_a", PathPrefix: "packages/a", BaseRef: "main"})
	resolved, err := e.manager.Resolve(ctx, spec, "att_1", "space")
	if err != nil {
		t.Fatal(err)
	}
	wid := resolved.Worktrees[0].WorktreeID
	lease, err := e.manager.AcquireLease(ctx, workspace.AcquireLeaseInput{WorktreeID: wid, SessionID: "ses_1", TTL: 1})
	if err != nil {
		t.Fatal(err)
	}
	// Go's time.Sleep is not used here; reconstruct an expired manager via
	// Restore instead so the test is deterministic.
	expired := *lease
	expired.ExpiresAt = 0
	expired.State = domain.LeaseStateActive
	mgr, err := workspace.New(workspace.Config{WorkspaceRoot: e.root, RepoSources: map[string]workspace.RepoSource{"repo_a": {RepoID: "repo_a", Path: e.sourceA}}})
	if err != nil {
		t.Fatal(err)
	}
	if err := mgr.Restore([]domain.Worktree{resolved.Worktrees[0]}, []domain.WorktreeLease{expired}, nil); err != nil {
		t.Fatal(err)
	}
	items, err := mgr.Recover(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if len(items) != 0 {
		t.Fatalf("unexpected recovery items: %+v", items)
	}
	got, _ := mgr.Lease(lease.LeaseID)
	if got.State != domain.LeaseStateExpired || got.Epoch != lease.Epoch+1 {
		t.Fatalf("lease not expired: %+v", got)
	}
	if _, err := mgr.RenewLease(ctx, workspace.RenewLeaseInput{LeaseID: lease.LeaseID, SessionID: "ses_new", ExpectedEpoch: got.Epoch, ExtendMS: 1000}); !codeIs(err, domain.CodeLeaseNotActive) {
		t.Fatalf("expired lease renewed: %v", err)
	}
	newLease, err := mgr.AcquireLease(ctx, workspace.AcquireLeaseInput{WorktreeID: wid, SessionID: "ses_new"})
	if err != nil {
		t.Fatal(err)
	}
	if newLease.SessionID != "ses_new" || newLease.Epoch != got.Epoch+1 {
		t.Fatalf("new lease = %+v", newLease)
	}
}
