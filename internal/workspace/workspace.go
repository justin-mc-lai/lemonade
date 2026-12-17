// Package workspace is the only node-local orchestration layer for git
// worktrees. It depends solely on the standard library and internal/domain,
// runs controlled git subprocesses without a shell, and keeps records in
// memory so that runtime can persist them later.
package workspace

import (
	"bytes"
	"context"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"sort"
	"strings"
	"sync"
	"time"

	"github.com/lemonade-app/lemonade/internal/domain"
)

const (
	DefaultGitPath    = "git"
	DefaultTimeout    = 30 * time.Second
	DefaultLeaseTTL   = 15 * time.Minute
	MaxLeaseDuration  = 24 * time.Hour
	MaxGitOutputBytes = 4 << 20
	MaxUntrackedFiles = 1000
)

// RepoSource identifies a managed clone that is used as the git source for
// one repository. Its path must live inside the configured workspace root and
// must never be a user main checkout.
type RepoSource struct {
	RepoID string
	Path   string
}

// Config configures a Manager. WorkspaceRoot must be an absolute path to an
// existing directory; all managed worktrees resolve inside it.
type Config struct {
	WorkspaceRoot     string
	RepoSources       map[string]RepoSource
	UserCheckoutPaths []string
	GitPath           string
	Timeout           time.Duration
	Clock             domain.Clock
}

type worktreeState struct {
	domain.Worktree
	Conflict bool
	Cleaned  bool
}

// RecoveryItem is an observable recovery result; it carries no paths or raw
// git output so it is safe to log or surface in diagnostics.
type RecoveryItem struct {
	WorktreeID string
	Status     string
	Code       string
}

// Manager orchestrates workspace resolution, worktrees, leases, checkpoints,
// cleanup and crash recovery. All methods are safe for concurrent use.
type Manager struct {
	cfg Config

	mu               sync.Mutex
	rootEval         string
	userCheckouts    []string
	worktrees        map[string]*worktreeState
	byAttemptRepo    map[string]string
	leases           map[string]*domain.WorktreeLease
	activeByWorktree map[string]string
	lastEpoch        map[string]uint64
	checkpoints      map[string][]domain.WorkspaceCheckpoint
	nextSeq          uint64
}

func New(cfg Config) (*Manager, error) {
	if cfg.WorkspaceRoot == "" || !filepath.IsAbs(cfg.WorkspaceRoot) {
		return nil, domain.Err(domain.CodeUnsafeWorkspacePath)
	}
	rootAbs := filepath.Clean(cfg.WorkspaceRoot)
	info, err := os.Stat(rootAbs)
	if err != nil || !info.IsDir() {
		return nil, domain.Err(domain.CodeUnsafeWorkspacePath)
	}
	rootEval, err := filepath.EvalSymlinks(rootAbs)
	if err != nil {
		return nil, domain.Err(domain.CodeUnsafeWorkspacePath)
	}
	if err := checkNoNetworkPath(rootAbs); err != nil {
		return nil, err
	}

	m := &Manager{
		cfg:              cfg,
		rootEval:         rootEval,
		worktrees:        make(map[string]*worktreeState),
		byAttemptRepo:    make(map[string]string),
		leases:           make(map[string]*domain.WorktreeLease),
		activeByWorktree: make(map[string]string),
		lastEpoch:        make(map[string]uint64),
		checkpoints:      make(map[string][]domain.WorkspaceCheckpoint),
	}
	for _, p := range cfg.UserCheckoutPaths {
		if !filepath.IsAbs(p) {
			return nil, domain.Err(domain.CodeUnsafeWorkspacePath)
		}
		eval, err := filepath.EvalSymlinks(filepath.Clean(p))
		if err != nil {
			return nil, domain.Err(domain.CodeUnsafeWorkspacePath)
		}
		m.userCheckouts = append(m.userCheckouts, eval)
	}
	if m.cfg.GitPath == "" {
		m.cfg.GitPath = DefaultGitPath
	}
	if m.cfg.Timeout <= 0 {
		m.cfg.Timeout = DefaultTimeout
	}
	for repoID, src := range cfg.RepoSources {
		if src.RepoID != "" && src.RepoID != repoID {
			return nil, domain.Err(domain.CodeInvalidPayload)
		}
		if !filepath.IsAbs(src.Path) || !validBranchSegment(repoID) {
			return nil, domain.Err(domain.CodeUnsafeWorkspacePath)
		}
		safe, err := m.safePath(filepath.Clean(src.Path))
		if err != nil {
			return nil, err
		}
		if m.isUserCheckout(safe) {
			return nil, domain.Err(domain.CodeUnsafeWorkspacePath)
		}
		src.Path = safe
		src.RepoID = repoID
		m.cfg.RepoSources[repoID] = src
	}
	return m, nil
}

// Restore seeds records loaded from runtime-owned persistence. It lets a
// daemon restart with its previous worktrees, leases and checkpoints before
// calling Recover; no database dependency is introduced here.
func (m *Manager) Restore(worktrees []domain.Worktree, leases []domain.WorktreeLease, checkpoints []domain.WorkspaceCheckpoint) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	for _, w := range worktrees {
		if w.WorktreeID == "" || w.RepositoryID == "" || w.AttemptID == "" {
			return domain.Err(domain.CodeInvalidState)
		}
		if !domain.ValidWorktreeStatus(w.Status) {
			return domain.Err(domain.CodeInvalidState)
		}
		if _, exists := m.worktrees[w.WorktreeID]; exists {
			return domain.Err(domain.CodeInvalidState)
		}
		copyWorktree := w
		m.worktrees[w.WorktreeID] = &worktreeState{Worktree: copyWorktree}
		m.byAttemptRepo[attemptRepoKey(w.AttemptID, w.RepositoryID)] = w.WorktreeID
	}
	for _, l := range leases {
		if l.LeaseID == "" || !domain.ValidLeaseState(l.State) || l.Epoch == 0 {
			return domain.Err(domain.CodeInvalidState)
		}
		if _, exists := m.leases[l.LeaseID]; exists {
			return domain.Err(domain.CodeInvalidState)
		}
		copyLease := l
		m.leases[l.LeaseID] = &copyLease
		if l.State == domain.LeaseStateActive {
			if _, conflict := m.activeByWorktree[l.WorktreeID]; conflict {
				return domain.Err(domain.CodeLeaseConflict)
			}
			m.activeByWorktree[l.WorktreeID] = l.LeaseID
		}
		if l.Epoch > m.lastEpoch[l.WorktreeID] {
			m.lastEpoch[l.WorktreeID] = l.Epoch
		}
	}
	for _, c := range checkpoints {
		if c.WorktreeID == "" || c.CheckpointID == "" {
			return domain.Err(domain.CodeInvalidState)
		}
		m.checkpoints[c.WorktreeID] = append(m.checkpoints[c.WorktreeID], c)
		if c.Seq > m.nextSeq {
			m.nextSeq = c.Seq
		}
	}
	return nil
}

// Resolve validates the declaration, groups roots by repository, resolves each
// base_ref into an immutable commit, and creates one worktree per repository.
// Repeated calls for the same (attempt_id, repo_id) return the existing record.
func (m *Manager) Resolve(ctx context.Context, spec domain.WorkspaceSpec, attemptID, spaceShort string) (*domain.ResolvedWorkspace, error) {
	if _, err := domain.EncodeWorkspaceSpec(spec); err != nil {
		return nil, err
	}
	if !validBranchSegment(attemptID) || !validBranchSegment(spaceShort) {
		return nil, domain.Err(domain.CodeUnsafeWorkspacePath)
	}

	groups, err := groupRoots(spec)
	if err != nil {
		return nil, err
	}

	// Resolve every base reference before creating any worktree so an invalid
	// reference leaves no partial state behind.
	baseByRepo := make(map[string]string, len(groups))
	for repoID, group := range groups {
		source, ok := m.cfg.RepoSources[repoID]
		if !ok || source.Path == "" {
			return nil, domain.Err(domain.CodeInvalidBaseRef)
		}
		base, err := m.resolveBase(ctx, source.Path, group.BaseRef)
		if err != nil {
			return nil, err
		}
		baseByRepo[repoID] = base
	}

	m.mu.Lock()
	defer m.mu.Unlock()

	repoIDs := make([]string, 0, len(groups))
	for repoID := range groups {
		repoIDs = append(repoIDs, repoID)
	}
	sort.Strings(repoIDs)

	result := &domain.ResolvedWorkspace{
		SpecID:     spec.SpecID,
		AttemptID:  attemptID,
		SpaceShort: spaceShort,
		Worktrees:  make([]domain.Worktree, 0, len(repoIDs)),
		Prefixes:   make(map[string][]string, len(groups)),
	}
	for _, repoID := range repoIDs {
		group := groups[repoID]
		result.Prefixes[repoID] = group.Prefixes
		key := attemptRepoKey(attemptID, repoID)
		if id, exists := m.byAttemptRepo[key]; exists {
			state := m.worktrees[id]
			if state == nil || state.Cleaned {
				return nil, domain.Err(domain.CodeWorktreeConflict)
			}
			if state.Status == domain.WorktreeStatusCreating {
				if err := m.recoverOneLocked(ctx, state); err != nil {
					return nil, err
				}
			}
			if state.Conflict || state.Status != domain.WorktreeStatusReady {
				return nil, domain.Err(domain.CodeWorktreeConflict)
			}
			result.Worktrees = append(result.Worktrees, state.Worktree)
			continue
		}
		state, err := m.createWorktreeLocked(ctx, attemptID, spaceShort, repoID, group.BaseRef, baseByRepo[repoID])
		if err != nil {
			return nil, err
		}
		result.Worktrees = append(result.Worktrees, state.Worktree)
	}
	return result, nil
}

type AcquireLeaseInput struct {
	WorktreeID string
	SessionID  string
	TTL        time.Duration
}

func (m *Manager) AcquireLease(_ context.Context, in AcquireLeaseInput) (*domain.WorktreeLease, error) {
	if in.WorktreeID == "" || in.SessionID == "" {
		return nil, domain.Err(domain.CodeInvalidPayload)
	}
	ttl := in.TTL
	if ttl == 0 {
		ttl = DefaultLeaseTTL
	}
	if ttl < 0 || ttl > MaxLeaseDuration {
		return nil, domain.Err(domain.CodeInvalidPayload)
	}

	m.mu.Lock()
	defer m.mu.Unlock()

	state := m.worktrees[in.WorktreeID]
	if state == nil || state.Cleaned || state.Conflict || state.Status != domain.WorktreeStatusReady {
		return nil, domain.Err(domain.CodeInvalidState)
	}
	if activeID, exists := m.activeByWorktree[in.WorktreeID]; exists {
		active := m.leases[activeID]
		if active != nil && active.State == domain.LeaseStateActive && active.ExpiresAt > m.nowMillis() {
			return nil, domain.Err(domain.CodeLeaseConflict)
		}
		// An expired lease is not handed to a new session implicitly, but it no
		// longer blocks an explicit acquire.
		delete(m.activeByWorktree, in.WorktreeID)
	}

	epoch := m.lastEpoch[in.WorktreeID] + 1
	lease := &domain.WorktreeLease{
		LeaseID:      domain.NewID("les"),
		WorktreeID:   in.WorktreeID,
		RepositoryID: state.RepositoryID,
		AttemptID:    state.AttemptID,
		SessionID:    in.SessionID,
		Epoch:        epoch,
		State:        domain.LeaseStateActive,
		ExpiresAt:    m.nowMillis() + ttl.Milliseconds(),
	}
	m.leases[lease.LeaseID] = lease
	m.activeByWorktree[in.WorktreeID] = lease.LeaseID
	m.lastEpoch[in.WorktreeID] = epoch
	copyLease := *lease
	return &copyLease, nil
}

type RenewLeaseInput struct {
	LeaseID       string
	SessionID     string
	ExpectedEpoch uint64
	ExtendMS      int64
}

func (m *Manager) RenewLease(_ context.Context, in RenewLeaseInput) (*domain.WorktreeLease, error) {
	if in.LeaseID == "" || in.ExtendMS <= 0 || in.ExtendMS > MaxLeaseDuration.Milliseconds() {
		return nil, domain.Err(domain.CodeInvalidPayload)
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	lease, err := m.activeLease(in.LeaseID, in.SessionID, in.ExpectedEpoch)
	if err != nil {
		return nil, err
	}
	now := m.nowMillis()
	base := lease.ExpiresAt
	if base < now {
		base = now
	}
	lease.ExpiresAt = base + in.ExtendMS
	if maxExpiry := now + MaxLeaseDuration.Milliseconds(); lease.ExpiresAt > maxExpiry {
		lease.ExpiresAt = maxExpiry
	}
	copyLease := *lease
	return &copyLease, nil
}

type ReleaseLeaseInput struct {
	LeaseID       string
	SessionID     string
	ExpectedEpoch uint64
	Reason        string
}

func (m *Manager) ReleaseLease(_ context.Context, in ReleaseLeaseInput) (*domain.WorktreeLease, error) {
	if !domain.ValidLeaseReason(in.Reason) {
		return nil, domain.Err(domain.CodeInvalidPayload)
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	lease, err := m.activeLease(in.LeaseID, in.SessionID, in.ExpectedEpoch)
	if err != nil {
		return nil, err
	}
	lease.State = domain.LeaseStateReleased
	lease.Epoch++
	delete(m.activeByWorktree, lease.WorktreeID)
	m.lastEpoch[lease.WorktreeID] = lease.Epoch
	copyLease := *lease
	return &copyLease, nil
}

type CheckpointInput struct {
	LeaseID       string
	SessionID     string
	ExpectedEpoch uint64
	EventCursor   string
}

func (m *Manager) Checkpoint(ctx context.Context, in CheckpointInput) (*domain.WorkspaceCheckpoint, error) {
	m.mu.Lock()
	lease, err := m.activeLease(in.LeaseID, in.SessionID, in.ExpectedEpoch)
	if err != nil {
		m.mu.Unlock()
		return nil, err
	}
	state := m.worktrees[lease.WorktreeID]
	if state == nil || state.Cleaned || state.Status != domain.WorktreeStatusReady {
		m.mu.Unlock()
		return nil, domain.Err(domain.CodeInvalidState)
	}
	worktreePath := state.Path
	m.mu.Unlock()

	head, err := m.gitOutput(ctx, worktreePath, "rev-parse", "HEAD")
	if err != nil {
		return nil, domain.Err(domain.CodeInternal)
	}
	tree, err := m.gitOutput(ctx, worktreePath, "rev-parse", "HEAD^{tree}")
	if err != nil {
		return nil, domain.Err(domain.CodeInternal)
	}
	status, err := m.gitOutput(ctx, worktreePath, "status", "--porcelain")
	if err != nil {
		return nil, domain.Err(domain.CodeInternal)
	}
	untracked := untrackedFiles(status)
	if len(untracked) > MaxUntrackedFiles {
		return nil, domain.Err(domain.CodeCheckpointLimit)
	}
	if !validCommitSHA(head) || !validCommitSHA(tree) {
		return nil, domain.Err(domain.CodeInternal)
	}

	m.mu.Lock()
	defer m.mu.Unlock()
	// Revalidate after git work: the lease may have been released meanwhile.
	lease, err = m.activeLease(in.LeaseID, in.SessionID, in.ExpectedEpoch)
	if err != nil {
		return nil, err
	}
	m.nextSeq++
	c := domain.WorkspaceCheckpoint{
		CheckpointID:   domain.NewID("ckp"),
		WorktreeID:     lease.WorktreeID,
		LeaseID:        lease.LeaseID,
		HeadSHA:        head,
		TreeSHA:        tree,
		UntrackedFiles: untracked,
		EventCursor:    in.EventCursor,
		Seq:            m.nextSeq,
		CreatedAt:      m.nowMillis(),
	}
	m.checkpoints[lease.WorktreeID] = append(m.checkpoints[lease.WorktreeID], c)
	lease.CheckpointSeq = c.Seq
	return &c, nil
}

type CleanupInput struct {
	WorktreeID string
	LeaseID    string
}

func (m *Manager) Cleanup(ctx context.Context, in CleanupInput) error {
	if in.WorktreeID == "" || in.LeaseID == "" {
		return domain.Err(domain.CodeInvalidPayload)
	}
	m.mu.Lock()
	state := m.worktrees[in.WorktreeID]
	if state == nil || state.Cleaned || state.Status != domain.WorktreeStatusReady {
		m.mu.Unlock()
		return domain.Err(domain.CodeInvalidState)
	}
	lease := m.leases[in.LeaseID]
	if lease == nil || lease.WorktreeID != in.WorktreeID || lease.State == domain.LeaseStateActive {
		m.mu.Unlock()
		return domain.Err(domain.CodeLeaseNotActive)
	}
	if lease.ExpiresAt > m.nowMillis() && lease.State == domain.LeaseStateActive {
		m.mu.Unlock()
		return domain.Err(domain.CodeLeaseNotActive)
	}
	worktreePath := state.Path
	branch := state.Branch
	source, ok := m.cfg.RepoSources[state.RepositoryID]
	if !ok {
		m.mu.Unlock()
		return domain.Err(domain.CodeInvalidState)
	}
	m.mu.Unlock()

	status, err := m.gitOutput(ctx, worktreePath, "status", "--porcelain")
	if err != nil {
		return domain.Err(domain.CodeInternal)
	}
	unmerged, err := m.gitOutput(ctx, worktreePath, "diff", "--name-only", "--diff-filter=U")
	if err != nil {
		return domain.Err(domain.CodeInternal)
	}
	if strings.TrimSpace(status) != "" || strings.TrimSpace(unmerged) != "" {
		return domain.Err(domain.CodeDirtyWorkspace)
	}

	if _, err := m.gitOutput(ctx, source.Path, "worktree", "remove", worktreePath); err != nil {
		return domain.Err(domain.CodeInternal)
	}
	if _, err := m.gitOutput(ctx, source.Path, "branch", "-D", branch); err != nil {
		return domain.Err(domain.CodeInternal)
	}

	m.mu.Lock()
	defer m.mu.Unlock()
	current := m.worktrees[in.WorktreeID]
	if current == nil {
		return domain.Err(domain.CodeInvalidState)
	}
	current.Cleaned = true
	delete(m.activeByWorktree, in.WorktreeID)
	return nil
}

// Recover promotes consistent creating worktrees to ready, recreates missing
// ones, marks inconsistent paths as conflicts, and expires stale leases. It
// never assigns a worktree to a session.
func (m *Manager) Recover(ctx context.Context) ([]RecoveryItem, error) {
	m.mu.Lock()
	defer m.mu.Unlock()

	ids := make([]string, 0, len(m.worktrees))
	for id, state := range m.worktrees {
		if state.Status == domain.WorktreeStatusCreating && !state.Cleaned {
			ids = append(ids, id)
		}
	}
	sort.Strings(ids)
	items := make([]RecoveryItem, 0, len(ids))
	for _, id := range ids {
		state := m.worktrees[id]
		item := RecoveryItem{WorktreeID: id}
		if err := m.recoverOneLocked(ctx, state); err != nil {
			item.Code = errorCode(err)
			item.Status = domain.WorktreeStatusCreating
		} else if state.Conflict {
			item.Code = domain.CodeWorktreeConflict
			item.Status = domain.WorktreeStatusCreating
		} else {
			item.Status = domain.WorktreeStatusReady
		}
		items = append(items, item)
	}

	now := m.nowMillis()
	for _, lease := range m.leases {
		if lease.State == domain.LeaseStateActive && lease.ExpiresAt <= now {
			lease.State = domain.LeaseStateExpired
			lease.Epoch++
			delete(m.activeByWorktree, lease.WorktreeID)
			m.lastEpoch[lease.WorktreeID] = lease.Epoch
		}
	}
	return items, nil
}

func (m *Manager) Worktree(id string) (domain.Worktree, bool) {
	m.mu.Lock()
	defer m.mu.Unlock()
	state := m.worktrees[id]
	if state == nil {
		return domain.Worktree{}, false
	}
	return state.Worktree, true
}

func (m *Manager) Lease(id string) (domain.WorktreeLease, bool) {
	m.mu.Lock()
	defer m.mu.Unlock()
	lease := m.leases[id]
	if lease == nil {
		return domain.WorktreeLease{}, false
	}
	return *lease, true
}

func (m *Manager) Checkpoints(worktreeID string) []domain.WorkspaceCheckpoint {
	m.mu.Lock()
	defer m.mu.Unlock()
	out := append([]domain.WorkspaceCheckpoint(nil), m.checkpoints[worktreeID]...)
	sort.Slice(out, func(i, j int) bool { return out[i].Seq < out[j].Seq })
	return out
}

func (m *Manager) activeLease(leaseID, sessionID string, epoch uint64) (*domain.WorktreeLease, error) {
	lease := m.leases[leaseID]
	if lease == nil {
		return nil, domain.Err(domain.CodeLeaseNotActive)
	}
	if lease.State != domain.LeaseStateActive || lease.ExpiresAt <= m.nowMillis() {
		return nil, domain.Err(domain.CodeLeaseNotActive)
	}
	if sessionID != "" && lease.SessionID != sessionID {
		return nil, domain.Err(domain.CodeLeaseNotActive)
	}
	if lease.Epoch != epoch {
		return nil, domain.Err(domain.CodeStaleLease)
	}
	return lease, nil
}

func (m *Manager) nowMillis() int64 {
	return domain.NowMillis(m.cfg.Clock)
}

type rootGroup struct {
	BaseRef  string
	Prefixes []string
}

func groupRoots(spec domain.WorkspaceSpec) (map[string]rootGroup, error) {
	groups := make(map[string]rootGroup)
	for _, root := range spec.Roots {
		if root.RepoID == "" || root.PathPrefix == "" || root.BaseRef == "" {
			return nil, domain.Err(domain.CodeInvalidPayload)
		}
		if strings.Contains(root.PathPrefix, "..") || filepath.IsAbs(root.PathPrefix) {
			return nil, domain.Err(domain.CodeUnsafeWorkspacePath)
		}
		if strings.ContainsAny(root.PathPrefix, "\x00\\") || checkNoNetworkPath(root.PathPrefix) != nil {
			return nil, domain.Err(domain.CodeUnsafeWorkspacePath)
		}
		for _, part := range strings.Split(root.PathPrefix, "/") {
			if part == "" || part == "." || part == ".." {
				return nil, domain.Err(domain.CodeUnsafeWorkspacePath)
			}
		}
		g, exists := groups[root.RepoID]
		if !exists {
			g = rootGroup{BaseRef: root.BaseRef}
		} else if g.BaseRef != root.BaseRef {
			return nil, domain.Err(domain.CodeInvalidPayload)
		}
		g.Prefixes = append(g.Prefixes, root.PathPrefix)
		groups[root.RepoID] = g
	}
	for repoID, g := range groups {
		groups[repoID] = rootGroup{BaseRef: g.BaseRef, Prefixes: mergePrefixes(g.Prefixes)}
	}
	return groups, nil
}

func mergePrefixes(prefixes []string) []string {
	sort.Strings(prefixes)
	out := make([]string, 0, len(prefixes))
	for _, p := range prefixes {
		nested := false
		for _, kept := range out {
			if strings.HasPrefix(p, kept+"/") {
				nested = true
				break
			}
		}
		if !nested {
			out = append(out, p)
		}
	}
	return out
}

func (m *Manager) resolveBase(ctx context.Context, sourcePath, ref string) (string, error) {
	if !validBaseRef(ref) {
		return "", domain.Err(domain.CodeInvalidBaseRef)
	}
	out, err := m.gitOutput(ctx, sourcePath, "rev-parse", "--verify", "--quiet", "--end-of-options", ref+"^{commit}")
	if err != nil {
		return "", domain.Err(domain.CodeInvalidBaseRef)
	}
	if !validCommitSHA(out) {
		return "", domain.Err(domain.CodeInvalidBaseRef)
	}
	return out, nil
}

func (m *Manager) createWorktreeLocked(ctx context.Context, attemptID, spaceShort, repoID, baseRef, baseSHA string) (*worktreeState, error) {
	source, ok := m.cfg.RepoSources[repoID]
	if !ok || source.Path == "" {
		return nil, domain.Err(domain.CodeInvalidBaseRef)
	}
	branch := "lemonade/" + spaceShort + "/" + repoID + "/" + attemptID
	id := domain.NewID("wtr")
	target := filepath.Join(m.rootEval, "worktrees", spaceShort, repoID, attemptID)
	safeTarget, err := m.safePath(target)
	if err != nil {
		return nil, err
	}
	state := &worktreeState{Worktree: domain.Worktree{
		WorktreeID:   id,
		RepositoryID: repoID,
		AttemptID:    attemptID,
		BaseSHA:      baseSHA,
		Branch:       branch,
		Path:         safeTarget,
		Status:       domain.WorktreeStatusCreating,
		Clean:        true,
	}}
	m.worktrees[id] = state
	m.byAttemptRepo[attemptRepoKey(attemptID, repoID)] = id

	if err := m.gitCreateWorktree(ctx, source.Path, branch, safeTarget, baseSHA); err != nil {
		delete(m.worktrees, id)
		delete(m.byAttemptRepo, attemptRepoKey(attemptID, repoID))
		return nil, err
	}
	if err := m.finishCreatingLocked(ctx, state); err != nil {
		state.Conflict = true
		return nil, domain.Err(domain.CodeWorktreeConflict)
	}
	return state, nil
}

func (m *Manager) recoverOneLocked(ctx context.Context, state *worktreeState) error {
	source, ok := m.cfg.RepoSources[state.RepositoryID]
	if !ok || source.Path == "" {
		state.Conflict = true
		return domain.Err(domain.CodeInvalidBaseRef)
	}
	safeTarget, err := m.safePath(state.Path)
	if err != nil {
		state.Conflict = true
		return err
	}
	state.Path = safeTarget
	_, statErr := os.Lstat(state.Path)
	if statErr != nil {
		if !os.IsNotExist(statErr) {
			state.Conflict = true
			return domain.Err(domain.CodeWorktreeConflict)
		}
		if err := m.gitCreateWorktree(ctx, source.Path, state.Branch, state.Path, state.BaseSHA); err != nil {
			return err
		}
		return m.finishCreatingLocked(ctx, state)
	}
	branch, err := m.gitOutput(ctx, state.Path, "rev-parse", "--abbrev-ref", "HEAD")
	if err != nil || branch != state.Branch {
		state.Conflict = true
		return domain.Err(domain.CodeWorktreeConflict)
	}
	head, err := m.gitOutput(ctx, state.Path, "rev-parse", "HEAD")
	if err != nil || head != state.BaseSHA {
		state.Conflict = true
		return domain.Err(domain.CodeWorktreeConflict)
	}
	list, err := m.gitOutput(ctx, source.Path, "worktree", "list", "--porcelain")
	if err != nil || !worktreeListContains(list, state.Path) {
		state.Conflict = true
		return domain.Err(domain.CodeWorktreeConflict)
	}
	return m.finishCreatingLocked(ctx, state)
}

func (m *Manager) finishCreatingLocked(ctx context.Context, state *worktreeState) error {
	head, err := m.gitOutput(ctx, state.Path, "rev-parse", "HEAD")
	if err != nil || !validCommitSHA(head) {
		return domain.Err(domain.CodeInternal)
	}
	tree, err := m.gitOutput(ctx, state.Path, "rev-parse", "HEAD^{tree}")
	if err != nil || !validCommitSHA(tree) {
		return domain.Err(domain.CodeInternal)
	}
	status, err := m.gitOutput(ctx, state.Path, "status", "--porcelain")
	if err != nil {
		return domain.Err(domain.CodeInternal)
	}
	state.HeadSHA = head
	state.TreeSHA = tree
	state.Clean = strings.TrimSpace(status) == ""
	state.Status = domain.WorktreeStatusReady
	state.Conflict = false
	return nil
}

func (m *Manager) gitCreateWorktree(ctx context.Context, sourcePath, branch, target, baseSHA string) error {
	if err := os.MkdirAll(filepath.Dir(target), 0o755); err != nil {
		return domain.Err(domain.CodeInternal)
	}
	if _, err := m.gitOutput(ctx, sourcePath, "worktree", "add", "-b", branch, target, baseSHA); err != nil {
		return domain.Err(domain.CodeWorktreeConflict)
	}
	return nil
}

func (m *Manager) gitOutput(ctx context.Context, dir string, args ...string) (string, error) {
	callCtx := ctx
	if callCtx == nil {
		callCtx = context.Background()
	}
	callCtx, cancel := context.WithTimeout(callCtx, m.cfg.Timeout)
	defer cancel()
	cmd := exec.CommandContext(callCtx, m.cfg.GitPath, append([]string{"-C", dir}, args...)...)
	cmd.Env = append(os.Environ(), "GIT_OPTIONAL_LOCKS=0", "LC_ALL=C")
	var stdout limitedBuffer
	var stderr limitedBuffer
	cmd.Stdout = &stdout
	cmd.Stderr = &stderr
	err := cmd.Run()
	if err != nil || stdout.overflow || stderr.overflow {
		return "", fmt.Errorf("git command failed: %w", err)
	}
	return strings.TrimSpace(stdout.String()), nil
}

type limitedBuffer struct {
	buf      bytes.Buffer
	overflow bool
}

func (w *limitedBuffer) Write(p []byte) (int, error) {
	if w.buf.Len()+len(p) > MaxGitOutputBytes {
		w.overflow = true
		return 0, fmt.Errorf("git output exceeds limit")
	}
	return w.buf.Write(p)
}

func (w *limitedBuffer) String() string { return w.buf.String() }

func (m *Manager) safePath(target string) (string, error) {
	target = filepath.Clean(target)
	if err := checkNoNetworkPath(target); err != nil {
		return "", err
	}
	ancestor := target
	for {
		if _, err := os.Lstat(ancestor); err == nil {
			break
		}
		parent := filepath.Dir(ancestor)
		if parent == ancestor {
			return "", domain.Err(domain.CodeUnsafeWorkspacePath)
		}
		ancestor = parent
	}
	evalAncestor, err := filepath.EvalSymlinks(ancestor)
	if err != nil {
		return "", domain.Err(domain.CodeUnsafeWorkspacePath)
	}
	rel, err := filepath.Rel(ancestor, target)
	if err != nil {
		return "", domain.Err(domain.CodeUnsafeWorkspacePath)
	}
	resolved := filepath.Join(evalAncestor, rel)
	if !isInside(m.rootEval, resolved) {
		return "", domain.Err(domain.CodeUnsafeWorkspacePath)
	}
	if m.isUserCheckout(resolved) {
		return "", domain.Err(domain.CodeUnsafeWorkspacePath)
	}
	return resolved, nil
}

func (m *Manager) isUserCheckout(path string) bool {
	for _, checkout := range m.userCheckouts {
		if isInside(checkout, path) {
			return true
		}
	}
	return false
}

func isInside(parent, child string) bool {
	rel, err := filepath.Rel(parent, child)
	if err != nil {
		return false
	}
	return rel == "." || (rel != ".." && !strings.HasPrefix(rel, ".."+string(filepath.Separator)))
}

func checkNoNetworkPath(p string) error {
	if strings.Contains(p, "://") || strings.HasPrefix(p, "\\\\") || strings.HasPrefix(p, "//") {
		return domain.Err(domain.CodeUnsafeWorkspacePath)
	}
	for _, part := range strings.Split(p, string(filepath.Separator)) {
		if strings.Contains(part, ":") {
			return domain.Err(domain.CodeUnsafeWorkspacePath)
		}
	}
	return nil
}

func validBranchSegment(s string) bool {
	if s == "" || len(s) > 128 {
		return false
	}
	if !isASCIILetter(s[0]) && !isASCIIDigit(s[0]) {
		return false
	}
	for i := 0; i < len(s); i++ {
		c := s[i]
		ok := isASCIILetter(c) || isASCIIDigit(c) || c == '.' || c == '_' || c == '-'
		if !ok {
			return false
		}
	}
	if strings.Contains(s, "..") || strings.HasSuffix(s, ".lock") {
		return false
	}
	return true
}

func validBaseRef(ref string) bool {
	if ref == "" || len(ref) > 256 || strings.HasPrefix(ref, "-") {
		return false
	}
	if strings.ContainsAny(ref, "\x00 \t\r\n\\~^:?*[") || strings.Contains(ref, "..") || strings.Contains(ref, "@{") {
		return false
	}
	for _, part := range strings.Split(ref, "/") {
		if part == "" || part == "." || part == ".." {
			return false
		}
	}
	return true
}

func isASCIILetter(c byte) bool {
	return (c >= 'a' && c <= 'z') || (c >= 'A' && c <= 'Z')
}

func isASCIIDigit(c byte) bool { return c >= '0' && c <= '9' }

func validCommitSHA(s string) bool {
	if len(s) != 40 {
		return false
	}
	for i := 0; i < len(s); i++ {
		c := s[i]
		if !isASCIIDigit(c) && !(c >= 'a' && c <= 'f') {
			return false
		}
	}
	return true
}

func untrackedFiles(status string) []string {
	var files []string
	for _, line := range strings.Split(status, "\n") {
		if strings.HasPrefix(line, "?? ") {
			files = append(files, strings.TrimPrefix(line, "?? "))
		}
	}
	return files
}

func worktreeListContains(list, path string) bool {
	for _, line := range strings.Split(list, "\n") {
		if line == "worktree "+path {
			return true
		}
	}
	return false
}

func attemptRepoKey(attemptID, repoID string) string {
	return attemptID + "\x00" + repoID
}

func errorCode(err error) string {
	if de, ok := domain.AsError(err); ok {
		return de.Code
	}
	return domain.CodeInternal
}
