package e2e

// Workspace end-to-end coverage for change 4. These tests drive the real
// lemonade-daemon binary against real temporary git repositories and exercise
// the signed command/read protocol, not internal helpers.
//
// UX boundary: this change has no UI. Worktree, lease and checkpoint terms live
// only in protocol payloads, diagnostics and tests. TestWorkspaceUITerminologyBoundary
// records that boundary explicitly.

import (
	"context"
	"database/sql"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
	"time"

	lemonadev1 "github.com/lemonade-app/lemonade/internal/protocol/gen/lemonade/v1"

	"github.com/lemonade-app/lemonade/internal/client"
	"github.com/lemonade-app/lemonade/internal/domain"
)

const (
	wsRepoA          = "repo_a"
	wsRepoB          = "repo_b"
	wsSpecID         = "spec_workspace_e2e"
	wsTicketID       = "ticket_workspace_e2e"
	wsSecretSentinel = "WORKSPACE_E2E_SECRET_9d2f4b"
)

type workspaceE2EEnv struct {
	t            *testing.T
	tmp          string
	ctrlProc     *proc
	ctrlSock     string
	ctrl         *client.Control
	owner        *client.Identity
	spaceID      string
	nodeID       string
	authHex      string
	nodeProc     *proc
	nodeSock     string
	node         *client.Node
	dbPath       string
	wsRoot       string
	sources      map[string]string
	baseSHA      map[string]string
	userCheckout string
	configPath   string
	opts         nodeOpts
}

type wsCommandResult struct {
	CommandID  string `json:"command_id"`
	Status     string `json:"status"`
	ReasonCode string `json:"reason_code"`
	SessionID  string `json:"session_id"`
	Workspace  struct {
		SpecID        string   `json:"spec_id"`
		AttemptID     string   `json:"attempt_id"`
		WorktreeID    string   `json:"worktree_id"`
		WorktreeIDs   []string `json:"worktree_ids"`
		LeaseID       string   `json:"lease_id"`
		LeaseEpoch    uint64   `json:"lease_epoch"`
		RepositoryID  string   `json:"repo_id"`
		BaseSHA       string   `json:"base_sha"`
		HeadSHA       string   `json:"head_sha"`
		TreeSHA       string   `json:"tree_sha"`
		CheckpointID  string   `json:"checkpoint_id"`
		CheckpointSeq uint64   `json:"checkpoint_seq"`
	} `json:"workspace"`
	raw []byte
}

func wsGit(t *testing.T, dir string, args ...string) string {
	t.Helper()
	cmd := exec.Command("git", append([]string{"-C", dir}, args...)...)
	out, err := cmd.CombinedOutput()
	if err != nil {
		t.Fatalf("git %v in %s: %v\n%s", args, dir, err, out)
	}
	return strings.TrimSpace(string(out))
}

func wsInitRepo(t *testing.T, path string) string {
	t.Helper()
	if err := os.MkdirAll(path, 0o700); err != nil {
		t.Fatal(err)
	}
	wsGit(t, path, "init", "-q")
	wsGit(t, path, "config", "user.email", "workspace-e2e@example.invalid")
	wsGit(t, path, "config", "user.name", "Workspace E2E")
	if err := os.WriteFile(filepath.Join(path, "README.md"), []byte("workspace e2e\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(path, "secret.txt"), []byte(wsSecretSentinel+"\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	wsGit(t, path, "add", ".")
	wsGit(t, path, "commit", "-q", "-m", "init")
	return wsGit(t, path, "rev-parse", "HEAD")
}

func wsSpec(roots ...domain.WorkspaceRoot) domain.WorkspaceSpec {
	return domain.WorkspaceSpec{SpecID: wsSpecID, TicketID: wsTicketID, Roots: roots}
}

func wsMonoRoots() []domain.WorkspaceRoot {
	return []domain.WorkspaceRoot{
		{RepoID: wsRepoA, PathPrefix: "packages/a", BaseRef: "HEAD", Role: "code", Purpose: "e2e"},
		{RepoID: wsRepoA, PathPrefix: "packages/a/nested", BaseRef: "HEAD", Role: "code", Purpose: "e2e"},
		{RepoID: wsRepoB, PathPrefix: "packages/b", BaseRef: "HEAD", Role: "code", Purpose: "e2e"},
	}
}

func startWorkspaceE2E(t *testing.T) *workspaceE2EEnv {
	t.Helper()
	tmp := shortDir(t)
	wsRoot := filepath.Join(tmp, "workspaces")
	sourcesDir := filepath.Join(wsRoot, "sources")
	if err := os.MkdirAll(sourcesDir, 0o700); err != nil {
		t.Fatal(err)
	}
	userCheckout := filepath.Join(tmp, "user-checkout")
	if err := os.MkdirAll(userCheckout, 0o700); err != nil {
		t.Fatal(err)
	}

	sources := map[string]string{}
	baseSHA := map[string]string{}
	for _, repoID := range []string{wsRepoA, wsRepoB} {
		path := filepath.Join(sourcesDir, repoID)
		sources[repoID] = path
		baseSHA[repoID] = wsInitRepo(t, path)
	}

	cfgPath := filepath.Join(tmp, "workspace-config.json")
	cfg := map[string]any{
		"workspace_root":      wsRoot,
		"git_bin":             "git",
		"user_checkout_paths": []string{userCheckout},
		"repo_sources": []map[string]string{
			{"repo_id": wsRepoA, "path": sources[wsRepoA]},
			{"repo_id": wsRepoB, "path": sources[wsRepoB]},
		},
	}
	cfgBytes, err := json.Marshal(cfg)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(cfgPath, cfgBytes, 0o600); err != nil {
		t.Fatal(err)
	}

	ctrlProc, ctrlSock := startControl(t, tmp)
	ctrl := client.DialControl(ctrlSock)
	owner := newIdentity(t, filepath.Join(tmp, "owner-keys"), "dev_ws_owner")
	initRes := mustInitSpace(t, ctrl, owner, "Workspace Home")
	spaceID := initRes.GetSpaceId()
	nodeID := "node_workspace"
	mustRegisterNode(t, ctrl, owner, spaceID, nodeID, filepath.Join(tmp, "node", "keys"), "Workspace Node")
	authHex := hex.EncodeToString(initRes.GetAuthorityPublicKey())

	opts := nodeOpts{
		controlSock: ctrlSock,
		spaceID:     spaceID,
		nodeID:      nodeID,
		authPubHex:  authHex,
		extra: []string{
			"--workspace-root", wsRoot,
			"--git-bin", "git",
			"--workspace-config", cfgPath,
		},
	}
	nodeProc, nodeSock := startDaemon(t, tmp, opts)
	return &workspaceE2EEnv{
		t: t, tmp: tmp, ctrlProc: ctrlProc, ctrlSock: ctrlSock, ctrl: ctrl,
		owner: owner, spaceID: spaceID, nodeID: nodeID, authHex: authHex,
		nodeProc: nodeProc, nodeSock: nodeSock, node: client.DialNode(nodeSock),
		dbPath: filepath.Join(tmp, "node", "node.db"), wsRoot: wsRoot,
		sources: sources, baseSHA: baseSHA, userCheckout: userCheckout,
		configPath: cfgPath, opts: opts,
	}
}

func (e *workspaceE2EEnv) restartDaemon() {
	e.t.Helper()
	e.nodeProc.stop(true)
	e.nodeProc, e.nodeSock = startDaemon(e.t, e.tmp, e.opts)
	e.node = client.DialNode(e.nodeSock)
}

func (e *workspaceE2EEnv) signedCmd(dev *client.Identity, cmdType string, target domain.CommandTarget, payload []byte) domain.CommandEnvelope {
	e.t.Helper()
	now := time.Now().UnixMilli()
	env, err := dev.SignedCommand(e.spaceID, domain.NewID("cmd"), cmdType, target,
		domain.CommandPreconditions{}, payload, now, now+5*60*1000)
	if err != nil {
		e.t.Fatal(err)
	}
	return env
}

// run submits a signed command and waits for its terminal result. Workspace
// commands are accepted synchronously and finished by the node's single writer,
// so the terminal result must be read back, not inferred from SubmitCommand.
func (e *workspaceE2EEnv) run(dev *client.Identity, env domain.CommandEnvelope) wsCommandResult {
	e.t.Helper()
	submitCommand(e.t, e.node, env)
	rr := deviceReadReq(e.t, dev, e.spaceID, domain.TargetServiceNode,
		domain.RequestKindCommandResult, env.CommandID, 5*time.Minute)
	var res *lemonadev1.SubmitCommandResponse
	waitFor(e.t, 8*time.Second, "workspace command result "+env.Type, func() (bool, error) {
		r, err := e.node.GetCommandResult(context.Background(), rr, env.CommandID)
		if err != nil {
			return false, err
		}
		if r.GetStatus() == domain.CommandAccepted {
			return false, nil
		}
		res = r
		return true, nil
	})
	out := wsCommandResult{CommandID: env.CommandID, raw: append([]byte(nil), res.GetResultJson()...)}
	if len(out.raw) > 0 {
		if err := json.Unmarshal(out.raw, &out); err != nil {
			e.t.Fatalf("decode workspace command result: %v\n%s", err, out.raw)
		}
	}
	if out.Status == "" {
		out.Status = res.GetStatus()
	}
	if out.ReasonCode == "" {
		out.ReasonCode = res.GetReasonCode()
	}
	return out
}

func (e *workspaceE2EEnv) mustRun(dev *client.Identity, env domain.CommandEnvelope) wsCommandResult {
	e.t.Helper()
	out := e.run(dev, env)
	if out.Status != domain.CommandCompleted {
		e.t.Fatalf("workspace command %s: status=%s reason=%s raw=%s", env.Type, out.Status, out.ReasonCode, out.raw)
	}
	return out
}

func (e *workspaceE2EEnv) resolve(dev *client.Identity, attemptID string, spec domain.WorkspaceSpec) domain.CommandEnvelope {
	e.t.Helper()
	specBytes, err := domain.EncodeWorkspaceSpec(spec)
	if err != nil {
		e.t.Fatal(err)
	}
	payload := domain.EncodeWorkspaceResolvePayload(domain.WorkspaceResolvePayload{Spec: specBytes, AttemptID: attemptID})
	return e.signedCmd(dev, domain.CommandTypeWorkspaceResolve, domain.CommandTarget{NodeID: e.nodeID}, payload)
}

func (e *workspaceE2EEnv) startSession(name string) string {
	e.t.Helper()
	sessionID, _, res := startToolSession(e.t, e.node, e.owner, e.spaceID, e.nodeID, "ws-"+name, "workspace e2e")
	if res.GetStatus() == domain.CommandRejected {
		e.t.Fatalf("session.start rejected: %s", res.GetReasonCode())
	}
	waitSessionStateIn(e.t, e.node, e.owner, e.spaceID, sessionID,
		[]string{domain.IncarnationRunning, domain.IncarnationWaitingInput}, 5*time.Second)
	return sessionID
}

func (e *workspaceE2EEnv) acquire(dev *client.Identity, sessionID, attemptID, repoID string) domain.CommandEnvelope {
	e.t.Helper()
	payload := domain.EncodeWorkspaceLeaseAcquirePayload(domain.WorkspaceLeaseAcquirePayload{
		SpecID: wsSpecID, AttemptID: attemptID, RepoID: repoID, SessionID: sessionID,
	})
	return e.signedCmd(dev, domain.CommandTypeWorkspaceLeaseAcquire,
		domain.CommandTarget{NodeID: e.nodeID, SessionID: sessionID}, payload)
}

func (e *workspaceE2EEnv) renew(dev *client.Identity, sessionID, leaseID string, epoch uint64, extendMS int64) domain.CommandEnvelope {
	e.t.Helper()
	payload := domain.EncodeWorkspaceLeaseRenewPayload(domain.WorkspaceLeaseRenewPayload{
		LeaseID: leaseID, ExpectedEpoch: epoch, ExtendMS: extendMS,
	})
	return e.signedCmd(dev, domain.CommandTypeWorkspaceLeaseRenew,
		domain.CommandTarget{NodeID: e.nodeID, SessionID: sessionID}, payload)
}

func (e *workspaceE2EEnv) release(dev *client.Identity, sessionID, leaseID string, epoch uint64) domain.CommandEnvelope {
	e.t.Helper()
	payload := domain.EncodeWorkspaceLeaseReleasePayload(domain.WorkspaceLeaseReleasePayload{
		LeaseID: leaseID, ExpectedEpoch: epoch, Reason: domain.LeaseReasonMerged,
	})
	return e.signedCmd(dev, domain.CommandTypeWorkspaceLeaseRelease,
		domain.CommandTarget{NodeID: e.nodeID, SessionID: sessionID}, payload)
}

func (e *workspaceE2EEnv) checkpoint(dev *client.Identity, sessionID, leaseID string, epoch uint64, cursor string) domain.CommandEnvelope {
	e.t.Helper()
	payload := domain.EncodeWorkspaceCheckpointPayload(domain.WorkspaceCheckpointPayload{
		LeaseID: leaseID, ExpectedEpoch: epoch, EventCursor: cursor,
	})
	return e.signedCmd(dev, domain.CommandTypeWorkspaceCheckpoint,
		domain.CommandTarget{NodeID: e.nodeID, SessionID: sessionID}, payload)
}

func (e *workspaceE2EEnv) cleanup(dev *client.Identity, repoID, worktreeID, leaseID string, epoch uint64) domain.CommandEnvelope {
	e.t.Helper()
	payload := domain.EncodeWorkspaceCleanupPayload(domain.WorkspaceCleanupPayload{
		RepoID: repoID, WorktreeID: worktreeID, LeaseID: leaseID, ExpectedEpoch: epoch,
	})
	return e.signedCmd(dev, domain.CommandTypeWorkspaceCleanup,
		domain.CommandTarget{NodeID: e.nodeID}, payload)
}

func (e *workspaceE2EEnv) workspaceView(dev *client.Identity, specID string) (*client.WorkspaceView, error) {
	e.t.Helper()
	return e.node.GetWorkspace(context.Background(),
		deviceReadReq(e.t, dev, e.spaceID, domain.TargetServiceNode, domain.RequestKindWorkspace, specID, 5*time.Minute), specID)
}

func (e *workspaceE2EEnv) worktreeView(dev *client.Identity, worktreeID string) (*client.WorktreeView, error) {
	e.t.Helper()
	return e.node.GetWorktree(context.Background(),
		deviceReadReq(e.t, dev, e.spaceID, domain.TargetServiceNode, domain.RequestKindWorktree, worktreeID, 5*time.Minute), worktreeID)
}

func (e *workspaceE2EEnv) leaseView(dev *client.Identity, leaseID string) (*client.WorktreeLeaseView, error) {
	e.t.Helper()
	return e.node.GetLease(context.Background(),
		deviceReadReq(e.t, dev, e.spaceID, domain.TargetServiceNode, domain.RequestKindLease, leaseID, 5*time.Minute), leaseID)
}

func (e *workspaceE2EEnv) checkpointViews(dev *client.Identity, worktreeID string) ([]client.WorkspaceCheckpointView, error) {
	e.t.Helper()
	return e.node.ListCheckpoints(context.Background(),
		deviceReadReq(e.t, dev, e.spaceID, domain.TargetServiceNode, domain.RequestKindCheckpoint, worktreeID, 5*time.Minute), worktreeID)
}

func (e *workspaceE2EEnv) worktreePath(worktreeID string) string {
	e.t.Helper()
	db := openReadOnly(e.t, e.dbPath)
	return queryString(e.t, db, `SELECT path FROM worktrees WHERE worktree_id=?`, worktreeID)
}

func (e *workspaceE2EEnv) eventPayloads(eventType string) []string {
	e.t.Helper()
	db := openReadOnly(e.t, e.dbPath)
	rows, err := db.Query(`SELECT payload FROM events WHERE type=? ORDER BY seq`, eventType)
	if err != nil {
		e.t.Fatal(err)
	}
	defer rows.Close()
	var out []string
	for rows.Next() {
		var payload []byte
		if err := rows.Scan(&payload); err != nil {
			e.t.Fatal(err)
		}
		out = append(out, string(payload))
	}
	if err := rows.Err(); err != nil {
		e.t.Fatal(err)
	}
	return out
}

func (e *workspaceE2EEnv) assertSourceClean(repoID, wantHEAD string) {
	e.t.Helper()
	path := e.sources[repoID]
	if head := wsGit(e.t, path, "rev-parse", "HEAD"); head != wantHEAD {
		e.t.Fatalf("source %s HEAD changed: %s -> %s", repoID, wantHEAD, head)
	}
	if status := wsGit(e.t, path, "status", "--porcelain"); status != "" {
		e.t.Fatalf("source %s is dirty: %s", repoID, status)
	}
}

// inviteDevice issues, claims and approves an invite, returning a signed device
// identity with the requested role and node scope.
func (e *workspaceE2EEnv) inviteDevice(id, role string, scope domain.NodeScope) *client.Identity {
	e.t.Helper()
	now := time.Now().UnixMilli()
	inv, err := e.owner.SignedIssueInviteRequest(e.spaceID, domain.NewID("op"), role, scope, now, now+5*60*1000)
	if err != nil {
		e.t.Fatal(err)
	}
	res, err := e.ctrl.IssueInvite(context.Background(), inv)
	if err != nil {
		e.t.Fatal(err)
	}
	dev := newIdentity(e.t, filepath.Join(e.tmp, id+"-keys"), id)
	claim, err := dev.SignedClaimRequest(res.GetToken(), domain.NewID("nonce"), now, now+5*60*1000)
	if err != nil {
		e.t.Fatal(err)
	}
	claimRes, err := e.ctrl.ClaimInvite(context.Background(), claim)
	if err != nil {
		e.t.Fatal(err)
	}
	appr, err := e.owner.SignedApproveInviteClaimRequest(e.spaceID, domain.NewID("op"), claimRes.GetClaimId(), now, now+5*60*1000)
	if err != nil {
		e.t.Fatal(err)
	}
	if _, err := e.ctrl.ApproveInviteClaim(context.Background(), appr); err != nil {
		e.t.Fatal(err)
	}
	return dev
}

func (e *workspaceE2EEnv) updateScope(dev *client.Identity, scope domain.NodeScope) {
	e.t.Helper()
	now := time.Now().UnixMilli()
	req, err := e.owner.SignedUpdateDeviceAuthorizationRequest(e.spaceID, domain.NewID("op"), dev.ID, "collaborator", scope, now, now+5*60*1000)
	if err != nil {
		e.t.Fatal(err)
	}
	if _, err := e.ctrl.UpdateDeviceAuthorization(context.Background(), req); err != nil {
		e.t.Fatal(err)
	}
}

func (e *workspaceE2EEnv) setDB(query string, args ...any) {
	e.t.Helper()
	db, err := sql.Open("sqlite", "file:"+e.dbPath+"?_pragma=busy_timeout(5000)")
	if err != nil {
		e.t.Fatal(err)
	}
	defer db.Close()
	if _, err := db.Exec(query, args...); err != nil {
		e.t.Fatalf("update node db: %v", err)
	}
}

func TestWorkspaceMonorepoGroupingAndRepoIsolation(t *testing.T) {
	e := startWorkspaceE2E(t)
	spec := wsSpec(wsMonoRoots()...)

	resolved := e.mustRun(e.owner, e.resolve(e.owner, "attempt_group", spec))
	if len(resolved.Workspace.WorktreeIDs) != 2 {
		e.t.Fatalf("worktree ids=%v, want 2 (two repos)", resolved.Workspace.WorktreeIDs)
	}

	view, err := e.workspaceView(e.owner, wsSpecID)
	if err != nil {
		t.Fatal(err)
	}
	if len(view.Worktrees) != 2 {
		t.Fatalf("workspace view has %d worktrees, want 2", len(view.Worktrees))
	}
	if got := len(view.Prefixes[wsRepoA]); got != 1 {
		t.Fatalf("repo_a prefixes=%d, want 1 after nested merge", got)
	}
	if got := len(view.Prefixes[wsRepoB]); got != 1 {
		t.Fatalf("repo_b prefixes=%d, want 1", got)
	}
	byRepo := map[string]client.WorktreeView{}
	for _, w := range view.Worktrees {
		byRepo[w.RepositoryID] = w
		if w.BaseSHA != e.baseSHA[w.RepositoryID] {
			t.Fatalf("repo %s base=%s, want %s", w.RepositoryID, w.BaseSHA, e.baseSHA[w.RepositoryID])
		}
		wantBranch := fmt.Sprintf("lemonade/%s/%s/attempt_group", strings.ReplaceAll(e.spaceID, "-", "_"), w.RepositoryID)
		if w.Branch != wantBranch {
			t.Fatalf("repo %s branch=%s, want %s", w.RepositoryID, w.Branch, wantBranch)
		}
	}
	if len(byRepo) != 2 {
		t.Fatalf("worktrees not keyed by two repos: %v", byRepo)
	}

	sess1 := e.startSession("group-one")
	sess2 := e.startSession("group-two")
	a1 := e.mustRun(e.owner, e.acquire(e.owner, sess1, "attempt_group", wsRepoA))
	a2 := e.mustRun(e.owner, e.acquire(e.owner, sess2, "attempt_group", wsRepoB))
	if a1.Workspace.WorktreeID == a2.Workspace.WorktreeID || a1.Workspace.LeaseID == a2.Workspace.LeaseID {
		t.Fatalf("two repos share worktree/lease: %+v %+v", a1.Workspace, a2.Workspace)
	}
	l1, err := e.leaseView(e.owner, a1.Workspace.LeaseID)
	if err != nil || l1.State != domain.LeaseStateActive || l1.SessionID != sess1 {
		t.Fatalf("lease1: %+v %v", l1, err)
	}
	l2, err := e.leaseView(e.owner, a2.Workspace.LeaseID)
	if err != nil || l2.State != domain.LeaseStateActive || l2.SessionID != sess2 {
		t.Fatalf("lease2: %+v %v", l2, err)
	}

	// Repeating resolve for the same attempt is idempotent: no new worktree.
	again := e.mustRun(e.owner, e.resolve(e.owner, "attempt_group", spec))
	if len(again.Workspace.WorktreeIDs) != len(resolved.Workspace.WorktreeIDs) {
		t.Fatalf("resolve not idempotent: %v -> %v", resolved.Workspace.WorktreeIDs, again.Workspace.WorktreeIDs)
	}
	db := openReadOnly(t, e.dbPath)
	if got := queryInt(t, db, `SELECT COUNT(*) FROM worktrees WHERE attempt_id='attempt_group'`); got != 2 {
		t.Fatalf("worktree rows=%d after repeat resolve, want 2", got)
	}
}

func TestWorkspaceMainCheckoutUnchanged(t *testing.T) {
	e := startWorkspaceE2E(t)
	heads := map[string]string{}
	for repoID, path := range e.sources {
		heads[repoID] = wsGit(t, path, "rev-parse", "HEAD")
		if status := wsGit(t, path, "status", "--porcelain"); status != "" {
			t.Fatalf("source %s dirty before test: %s", repoID, status)
		}
	}

	resolved := e.mustRun(e.owner, e.resolve(e.owner, "attempt_clean", wsSpec(wsMonoRoots()...)))
	for _, wtID := range resolved.Workspace.WorktreeIDs {
		w, err := e.worktreeView(e.owner, wtID)
		if err != nil {
			t.Fatal(err)
		}
		if w.HeadSHA != e.baseSHA[w.RepositoryID] {
			t.Fatalf("worktree %s head=%s, want base %s", wtID, w.HeadSHA, e.baseSHA[w.RepositoryID])
		}
		e.assertSourceClean(w.RepositoryID, heads[w.RepositoryID])
	}

	sess := e.startSession("clean")
	leaseA := e.mustRun(e.owner, e.acquire(e.owner, sess, "attempt_clean", wsRepoA))
	leaseB := e.mustRun(e.owner, e.acquire(e.owner, sess, "attempt_clean", wsRepoB))
	e.mustRun(e.owner, e.checkpoint(e.owner, sess, leaseA.Workspace.LeaseID, leaseA.Workspace.LeaseEpoch, "cursor-clean-a"))
	e.mustRun(e.owner, e.checkpoint(e.owner, sess, leaseB.Workspace.LeaseID, leaseB.Workspace.LeaseEpoch, "cursor-clean-b"))
	for repoID, head := range heads {
		e.assertSourceClean(repoID, head)
	}

	releasedA := e.mustRun(e.owner, e.release(e.owner, sess, leaseA.Workspace.LeaseID, leaseA.Workspace.LeaseEpoch))
	releasedB := e.mustRun(e.owner, e.release(e.owner, sess, leaseB.Workspace.LeaseID, leaseB.Workspace.LeaseEpoch))
	e.mustRun(e.owner, e.cleanup(e.owner, wsRepoA, leaseA.Workspace.WorktreeID, leaseA.Workspace.LeaseID, releasedA.Workspace.LeaseEpoch))
	e.mustRun(e.owner, e.cleanup(e.owner, wsRepoB, leaseB.Workspace.WorktreeID, leaseB.Workspace.LeaseID, releasedB.Workspace.LeaseEpoch))
	for repoID, head := range heads {
		e.assertSourceClean(repoID, head)
	}
}

func TestWorkspaceConcurrentLeaseConflict(t *testing.T) {
	e := startWorkspaceE2E(t)
	e.mustRun(e.owner, e.resolve(e.owner, "attempt_conflict", wsSpec(wsMonoRoots()...)))
	sess1 := e.startSession("conflict-one")
	sess2 := e.startSession("conflict-two")

	winner := e.mustRun(e.owner, e.acquire(e.owner, sess1, "attempt_conflict", wsRepoA))
	loser := e.run(e.owner, e.acquire(e.owner, sess2, "attempt_conflict", wsRepoA))
	if loser.Status != domain.CommandRejected || loser.ReasonCode != domain.CodeLeaseConflict {
		t.Fatalf("loser: status=%s reason=%s raw=%s", loser.Status, loser.ReasonCode, loser.raw)
	}

	db := openReadOnly(t, e.dbPath)
	if got := queryInt(t, db, `SELECT COUNT(*) FROM leases WHERE worktree_id=? AND state='active'`, winner.Workspace.WorktreeID); got != 1 {
		t.Fatalf("active leases=%d, want 1", got)
	}
	if got := queryInt(t, db, `SELECT COUNT(*) FROM worktrees WHERE attempt_id='attempt_conflict' AND repo_id=?`, wsRepoA); got != 1 {
		t.Fatalf("conflict created another worktree: %d", got)
	}
	lease, err := e.leaseView(e.owner, winner.Workspace.LeaseID)
	if err != nil || lease.SessionID != sess1 || lease.State != domain.LeaseStateActive {
		t.Fatalf("winner lease changed: %+v %v", lease, err)
	}
	if got := queryString(t, db, `SELECT head_sha FROM worktrees WHERE worktree_id=?`, winner.Workspace.WorktreeID); got != e.baseSHA[wsRepoA] {
		t.Fatalf("loser changed worktree head: %s", got)
	}
}

func TestWorkspaceLeaseRenewReleaseAndStaleEpoch(t *testing.T) {
	e := startWorkspaceE2E(t)
	e.mustRun(e.owner, e.resolve(e.owner, "attempt_epoch", wsSpec(wsMonoRoots()...)))
	sess := e.startSession("epoch")
	acquired := e.mustRun(e.owner, e.acquire(e.owner, sess, "attempt_epoch", wsRepoA))
	leaseID := acquired.Workspace.LeaseID
	epoch := acquired.Workspace.LeaseEpoch
	if epoch == 0 {
		t.Fatal("acquire returned epoch 0")
	}

	before, err := e.leaseView(e.owner, leaseID)
	if err != nil {
		t.Fatal(err)
	}
	renewed := e.mustRun(e.owner, e.renew(e.owner, sess, leaseID, epoch, int64(time.Hour/time.Millisecond)))
	if renewed.Workspace.LeaseEpoch != epoch {
		t.Fatalf("renew changed epoch: %d -> %d", epoch, renewed.Workspace.LeaseEpoch)
	}
	after, err := e.leaseView(e.owner, leaseID)
	if err != nil {
		t.Fatal(err)
	}
	if after.ExpiresAt <= before.ExpiresAt {
		t.Fatalf("renew did not extend expiry: %d -> %d", before.ExpiresAt, after.ExpiresAt)
	}

	released := e.mustRun(e.owner, e.release(e.owner, sess, leaseID, epoch))
	if released.Workspace.LeaseEpoch <= epoch {
		t.Fatalf("release did not bump epoch: %d -> %d", epoch, released.Workspace.LeaseEpoch)
	}
	state, err := e.leaseView(e.owner, leaseID)
	if err != nil || state.State != domain.LeaseStateReleased {
		t.Fatalf("lease after release: %+v %v", state, err)
	}

	for _, stale := range []wsCommandResult{
		e.run(e.owner, e.checkpoint(e.owner, sess, leaseID, epoch, "late-cp")),
		e.run(e.owner, e.renew(e.owner, sess, leaseID, epoch, int64(time.Minute/time.Millisecond))),
	} {
		if stale.Status != domain.CommandRejected {
			t.Fatalf("old-epoch command accepted: %+v", stale)
		}
		if stale.ReasonCode != domain.CodeStaleLease && stale.ReasonCode != domain.CodeLeaseNotActive {
			t.Fatalf("old-epoch reason=%s, want stale_lease or lease_not_active", stale.ReasonCode)
		}
	}
	checkpoints, err := e.checkpointViews(e.owner, acquired.Workspace.WorktreeID)
	if err != nil {
		t.Fatal(err)
	}
	if len(checkpoints) != 0 {
		t.Fatalf("late checkpoint wrote %d checkpoints", len(checkpoints))
	}

	// An explicit new acquire is the only way to get a fresh active lease.
	fresh := e.mustRun(e.owner, e.acquire(e.owner, sess, "attempt_epoch", wsRepoA))
	if fresh.Workspace.LeaseID == leaseID || fresh.Workspace.LeaseEpoch <= released.Workspace.LeaseEpoch {
		t.Fatalf("re-acquire reused old lease/epoch: %+v", fresh.Workspace)
	}
}

func TestWorkspaceCheckpointAndSignedReadAuthorization(t *testing.T) {
	e := startWorkspaceE2E(t)
	e.mustRun(e.owner, e.resolve(e.owner, "attempt_cp", wsSpec(wsMonoRoots()...)))
	sess := e.startSession("checkpoint")
	acquired := e.mustRun(e.owner, e.acquire(e.owner, sess, "attempt_cp", wsRepoA))
	wtID, leaseID, epoch := acquired.Workspace.WorktreeID, acquired.Workspace.LeaseID, acquired.Workspace.LeaseEpoch

	if err := os.WriteFile(filepath.Join(e.worktreePath(wtID), "notes.txt"), []byte("cursor notes\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	cp := e.mustRun(e.owner, e.checkpoint(e.owner, sess, leaseID, epoch, "cursor-42"))

	worktree, err := e.worktreeView(e.owner, wtID)
	if err != nil {
		t.Fatal(err)
	}
	list, err := e.checkpointViews(e.owner, wtID)
	if err != nil {
		t.Fatal(err)
	}
	if len(list) != 1 {
		t.Fatalf("checkpoints=%d, want 1", len(list))
	}
	got := list[0]
	if got.HeadSHA != worktree.HeadSHA || got.TreeSHA != worktree.TreeSHA {
		t.Fatalf("checkpoint head/tree mismatch: %+v vs %+v", got, worktree)
	}
	if got.EventCursor != "cursor-42" || got.CheckpointID != cp.Workspace.CheckpointID {
		t.Fatalf("checkpoint payload mismatch: %+v vs %+v", got, cp.Workspace)
	}
	if len(got.UntrackedFiles) != 1 || got.UntrackedFiles[0] != "notes.txt" {
		t.Fatalf("untracked files=%v, want [notes.txt]", got.UntrackedFiles)
	}
	payloads := e.eventPayloads("checkpoint.recorded")
	if len(payloads) == 0 || !strings.Contains(payloads[0], "checkpoint_seq") {
		t.Fatalf("checkpoint.recorded payload missing internal terms: %v", payloads)
	}

	// Wrong target, unsigned and out-of-scope reads are rejected.
	wrongTarget := deviceReadReq(t, e.owner, e.spaceID, domain.TargetServiceNode,
		domain.RequestKindWorktree, "not-this-worktree", 5*time.Minute)
	if _, err := e.node.GetWorktree(context.Background(), wrongTarget, wtID); err == nil || connectErrCode(err) != domain.CodeInvalidReadRequest {
		t.Fatalf("wrong target read: got %v code=%s", err, connectErrCode(err))
	}
	unsigned := deviceReadReq(t, e.owner, e.spaceID, domain.TargetServiceNode, domain.RequestKindWorktree, wtID, 5*time.Minute)
	unsigned.Signature = nil
	if _, err := e.node.GetWorktree(context.Background(), unsigned, wtID); err == nil || connectErrCode(err) != domain.CodeInvalidSignature {
		t.Fatalf("unsigned read: got %v code=%s", err, connectErrCode(err))
	}
	collab := e.inviteDevice("dev_cp_collab", "collaborator", domain.NodeScope{All: true})
	e.updateScope(collab, domain.NodeScope{NodeIDs: []string{"node_other"}})
	if _, err := e.worktreeView(collab, wtID); err == nil || connectErrCode(err) != domain.CodeNodeOutOfScope {
		t.Fatalf("out-of-scope read: got %v code=%s", err, connectErrCode(err))
	}

	// Viewer is allowed to read the stable-ID summary.
	viewer := e.inviteDevice("dev_cp_viewer", "viewer", domain.NodeScope{All: true})
	if _, err := e.worktreeView(viewer, wtID); err != nil {
		t.Fatalf("viewer read: %v", err)
	}
}

func TestWorkspaceCleanupPreservesDirtyAndRemovesClean(t *testing.T) {
	e := startWorkspaceE2E(t)
	e.mustRun(e.owner, e.resolve(e.owner, "attempt_cleanup", wsSpec(wsMonoRoots()...)))
	sess := e.startSession("cleanup")
	acquired := e.mustRun(e.owner, e.acquire(e.owner, sess, "attempt_cleanup", wsRepoA))
	wtID, leaseID := acquired.Workspace.WorktreeID, acquired.Workspace.LeaseID
	released := e.mustRun(e.owner, e.release(e.owner, sess, leaseID, acquired.Workspace.LeaseEpoch))
	epoch := released.Workspace.LeaseEpoch
	path := e.worktreePath(wtID)
	source := e.sources[wsRepoA]
	head := wsGit(t, source, "rev-parse", "HEAD")

	dirtyPath := filepath.Join(path, "draft.txt")
	if err := os.WriteFile(dirtyPath, []byte("do not delete\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	dirty := e.run(e.owner, e.cleanup(e.owner, wsRepoA, wtID, leaseID, epoch))
	if dirty.Status != domain.CommandRejected || dirty.ReasonCode != domain.CodeDirtyWorkspace {
		t.Fatalf("dirty cleanup: status=%s reason=%s raw=%s", dirty.Status, dirty.ReasonCode, dirty.raw)
	}
	if _, err := os.Stat(dirtyPath); err != nil {
		t.Fatalf("dirty worktree was removed: %v", err)
	}
	if got := e.eventPayloads("worktree.preserved"); len(got) == 0 {
		t.Fatal("missing worktree.preserved event")
	}
	e.assertSourceClean(wsRepoA, head)

	if err := os.Remove(dirtyPath); err != nil {
		t.Fatal(err)
	}
	clean := e.mustRun(e.owner, e.cleanup(e.owner, wsRepoA, wtID, leaseID, epoch))
	if clean.Workspace.WorktreeID != wtID {
		t.Fatalf("cleanup result worktree=%s, want %s", clean.Workspace.WorktreeID, wtID)
	}
	if _, err := os.Stat(path); !os.IsNotExist(err) {
		t.Fatalf("clean worktree still exists: %v", err)
	}
	if _, err := e.worktreeView(e.owner, wtID); err == nil || connectErrCode(err) != domain.CodeNotFound {
		t.Fatalf("cleaned worktree read: got %v code=%s", err, connectErrCode(err))
	}
	if got := e.eventPayloads("worktree.cleaned"); len(got) == 0 {
		t.Fatal("missing worktree.cleaned event")
	}
	e.assertSourceClean(wsRepoA, head)
}

func TestWorkspaceDaemonRestartRecovery(t *testing.T) {
	e := startWorkspaceE2E(t)
	resolved := e.mustRun(e.owner, e.resolve(e.owner, "attempt_restart", wsSpec(wsMonoRoots()...)))
	wtID := resolved.Workspace.WorktreeIDs[0]
	path := e.worktreePath(wtID)
	if _, err := os.Stat(path); err != nil {
		t.Fatalf("worktree missing before crash: %v", err)
	}

	// Simulate a crash after git created the worktree but before the ready
	// commit. Recovery must converge to the same worktree without assigning it.
	e.nodeProc.stop(true)
	e.setDB(`UPDATE worktrees SET status='creating' WHERE worktree_id=?`, wtID)
	e.restartDaemon()

	after, err := e.workspaceView(e.owner, wsSpecID)
	if err != nil {
		t.Fatal(err)
	}
	if len(after.Worktrees) != len(resolved.Workspace.WorktreeIDs) {
		t.Fatalf("recovery changed worktree count: %d -> %d", len(resolved.Workspace.WorktreeIDs), len(after.Worktrees))
	}
	recovered, err := e.worktreeView(e.owner, wtID)
	if err != nil || recovered.Status != domain.WorktreeStatusReady {
		t.Fatalf("recovered worktree: %+v %v", recovered, err)
	}
	db := openReadOnly(t, e.dbPath)
	if got := queryInt(t, db, `SELECT COUNT(*) FROM leases WHERE worktree_id=?`, wtID); got != 0 {
		t.Fatalf("recovery assigned %d leases without explicit acquire", got)
	}

	// A fresh explicit acquire, then an expired lease across restart: the lease
	// is expired with a bumped epoch and is never transferred to another session.
	sess1 := e.startSession("restart-one")
	acquired := e.mustRun(e.owner, e.acquire(e.owner, sess1, "attempt_restart", wsRepoA))
	leaseID, epoch := acquired.Workspace.LeaseID, acquired.Workspace.LeaseEpoch
	e.nodeProc.stop(true)
	e.setDB(`UPDATE leases SET expires_at=? WHERE lease_id=?`, time.Now().UnixMilli()-1000, leaseID)
	e.restartDaemon()

	expired, err := e.leaseView(e.owner, leaseID)
	if err != nil {
		t.Fatal(err)
	}
	if expired.State != domain.LeaseStateExpired || expired.Epoch <= epoch || expired.SessionID != sess1 {
		t.Fatalf("expired lease: %+v (old epoch %d)", expired, epoch)
	}
	stale := e.run(e.owner, e.renew(e.owner, sess1, leaseID, epoch, int64(time.Minute/time.Millisecond)))
	if stale.Status != domain.CommandRejected || (stale.ReasonCode != domain.CodeLeaseNotActive && stale.ReasonCode != domain.CodeStaleLease) {
		t.Fatalf("expired lease renew: status=%s reason=%s", stale.Status, stale.ReasonCode)
	}

	sess2 := e.startSession("restart-two")
	fresh := e.mustRun(e.owner, e.acquire(e.owner, sess2, "attempt_restart", wsRepoA))
	if fresh.Workspace.LeaseID == leaseID || fresh.Workspace.LeaseEpoch <= expired.Epoch {
		t.Fatalf("expired lease transferred: %+v", fresh.Workspace)
	}
	active, err := e.leaseView(e.owner, fresh.Workspace.LeaseID)
	if err != nil || active.SessionID != sess2 || active.State != domain.LeaseStateActive {
		t.Fatalf("new lease: %+v %v", active, err)
	}
}

func TestWorkspaceNoSecretOrPathLeak(t *testing.T) {
	e := startWorkspaceE2E(t)
	badSpec := wsSpec(domain.WorkspaceRoot{
		RepoID: wsRepoA, PathPrefix: "packages/a", BaseRef: "no-such-ref", Role: "code", Purpose: "e2e",
	})
	bad := e.run(e.owner, e.resolve(e.owner, "attempt_bad_ref", badSpec))
	if bad.Status != domain.CommandRejected || bad.ReasonCode != domain.CodeInvalidBaseRef {
		t.Fatalf("invalid base ref: status=%s reason=%s", bad.Status, bad.ReasonCode)
	}

	e.mustRun(e.owner, e.resolve(e.owner, "attempt_leak", wsSpec(wsMonoRoots()...)))
	sess := e.startSession("leak")
	acquired := e.mustRun(e.owner, e.acquire(e.owner, sess, "attempt_leak", wsRepoA))
	if err := os.WriteFile(filepath.Join(e.worktreePath(acquired.Workspace.WorktreeID), "notes.txt"), []byte("relative only\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	e.mustRun(e.owner, e.checkpoint(e.owner, sess, acquired.Workspace.LeaseID, acquired.Workspace.LeaseEpoch, "cursor-leak"))

	view, err := e.workspaceView(e.owner, wsSpecID)
	if err != nil {
		t.Fatal(err)
	}
	lease, err := e.leaseView(e.owner, acquired.Workspace.LeaseID)
	if err != nil {
		t.Fatal(err)
	}
	checkpoints, err := e.checkpointViews(e.owner, acquired.Workspace.WorktreeID)
	if err != nil {
		t.Fatal(err)
	}
	for _, cp := range checkpoints {
		for _, f := range cp.UntrackedFiles {
			if filepath.IsAbs(f) || strings.Contains(f, "..") {
				t.Fatalf("checkpoint leaked path: %q", f)
			}
		}
	}

	var responses strings.Builder
	responses.Write(bad.raw)
	encoded, err := json.Marshal(map[string]any{
		"workspace": view, "lease": lease, "checkpoints": checkpoints,
	})
	if err != nil {
		t.Fatal(err)
	}
	responses.Write(encoded)
	for _, payloads := range [][]string{
		e.eventPayloads("worktree.resolved"), e.eventPayloads("lease.acquired"), e.eventPayloads("checkpoint.recorded"),
	} {
		for _, p := range payloads {
			responses.WriteString(p)
		}
	}
	logBytes, err := os.ReadFile(e.nodeProc.logPath)
	if err != nil {
		t.Fatal(err)
	}
	responses.Write(logBytes)

	needles := [][]byte{
		[]byte(wsSecretSentinel),
		[]byte(e.wsRoot),
		[]byte(e.sources[wsRepoA]),
		[]byte(e.sources[wsRepoB]),
		[]byte(e.userCheckout),
		[]byte(e.worktreePath(acquired.Workspace.WorktreeID)),
		[]byte("fatal:"),
		[]byte("error:"),
	}
	assertNoNeedles(t, "workspace RPC/events/log", []byte(responses.String()), needles...)
}

func TestWorkspaceUITerminologyBoundary(t *testing.T) {
	e := startWorkspaceE2E(t)
	e.mustRun(e.owner, e.resolve(e.owner, "attempt_ux", wsSpec(wsMonoRoots()...)))
	sess := e.startSession("ux")
	acquired := e.mustRun(e.owner, e.acquire(e.owner, sess, "attempt_ux", wsRepoA))
	e.mustRun(e.owner, e.release(e.owner, sess, acquired.Workspace.LeaseID, acquired.Workspace.LeaseEpoch))

	// Protocol and events intentionally carry internal terms; ordinary client
	// view methods expose only stable IDs and observable summaries.
	payloads := e.eventPayloads("lease.acquired")
	if len(payloads) == 0 || !strings.Contains(payloads[0], "worktree_id") {
		t.Fatalf("event payload missing internal terms: %v", payloads)
	}
	viewTypes := []reflect.Type{
		reflect.TypeOf(client.WorkspaceView{}),
		reflect.TypeOf(client.WorktreeView{}),
		reflect.TypeOf(client.WorktreeLeaseView{}),
		reflect.TypeOf(client.WorkspaceCheckpointView{}),
	}
	for _, typ := range viewTypes {
		for i := 0; i < typ.NumField(); i++ {
			name := strings.ToLower(typ.Field(i).Name)
			if strings.Contains(name, "path") || strings.Contains(name, "secret") || strings.Contains(name, "stderr") {
				t.Fatalf("client view %s exposes internal field %s", typ.Name(), typ.Field(i).Name)
			}
		}
	}
	workspace, err := e.workspaceView(e.owner, wsSpecID)
	if err != nil {
		t.Fatal(err)
	}
	encoded, err := json.Marshal(workspace)
	if err != nil {
		t.Fatal(err)
	}
	assertNoNeedles(t, "client workspace view", encoded,
		[]byte(e.wsRoot), []byte(e.sources[wsRepoA]), []byte(e.sources[wsRepoB]),
		[]byte(e.userCheckout), []byte(wsSecretSentinel))

	// No UI ships with this change: 0 user steps, 0 new concepts, no exception
	// next step. Internal terms stay in protocol, diagnostics and folded info.
	t.Log("worktree-isolation UX: 0 user steps / 0 new concepts / no UI / exception next step N/A")
}
