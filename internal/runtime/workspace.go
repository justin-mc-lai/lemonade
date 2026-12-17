package runtime

import (
	"context"
	"database/sql"
	"encoding/json"
	"strings"

	"github.com/lemonade-app/lemonade/internal/command"
	"github.com/lemonade-app/lemonade/internal/domain"
	"github.com/lemonade-app/lemonade/internal/eventstore"
	"github.com/lemonade-app/lemonade/internal/workspace"
)

const (
	EventWorktreeResolved   = "worktree.resolved"
	EventWorktreeCreated    = "worktree.created"
	EventLeaseAcquired      = "lease.acquired"
	EventLeaseRenewed       = "lease.renewed"
	EventLeaseReleased      = "lease.released"
	EventCheckpointRecorded = "checkpoint.recorded"
	EventWorktreeCleaned    = "worktree.cleaned"
	EventWorktreePreserved  = "worktree.preserved"
)

// workspaceEvent is a secret-free, path-free payload for worktree events.
type workspaceEvent struct {
	Kind          string `json:"-"`
	CommandID     string `json:"command_id,omitempty"`
	SpecID        string `json:"spec_id,omitempty"`
	AttemptID     string `json:"attempt_id,omitempty"`
	WorktreeID    string `json:"worktree_id,omitempty"`
	RepositoryID  string `json:"repo_id,omitempty"`
	LeaseID       string `json:"lease_id,omitempty"`
	Epoch         uint64 `json:"epoch,omitempty"`
	BaseSHA       string `json:"base_sha,omitempty"`
	HeadSHA       string `json:"head_sha,omitempty"`
	TreeSHA       string `json:"tree_sha,omitempty"`
	CheckpointSeq uint64 `json:"checkpoint_seq,omitempty"`
	Clean         *bool  `json:"clean,omitempty"`
	Reason        string `json:"reason,omitempty"`
	Code          string `json:"code,omitempty"`
}

type workspaceResult struct {
	SpecID        string   `json:"spec_id,omitempty"`
	AttemptID     string   `json:"attempt_id,omitempty"`
	WorktreeID    string   `json:"worktree_id,omitempty"`
	LeaseID       string   `json:"lease_id,omitempty"`
	LeaseEpoch    uint64   `json:"lease_epoch,omitempty"`
	RepositoryID  string   `json:"repo_id,omitempty"`
	BaseSHA       string   `json:"base_sha,omitempty"`
	HeadSHA       string   `json:"head_sha,omitempty"`
	TreeSHA       string   `json:"tree_sha,omitempty"`
	CheckpointID  string   `json:"checkpoint_id,omitempty"`
	CheckpointSeq uint64   `json:"checkpoint_seq,omitempty"`
	WorktreeIDs   []string `json:"worktree_ids,omitempty"`
}

// initWorkspace creates the manager from config, restores persisted records,
// and runs Recover. It is called during Open before any command is served.
func (n *Node) initWorkspace(ctx context.Context) error {
	mgr, err := workspace.New(workspace.Config{
		WorkspaceRoot:     n.cfg.WorkspaceRoot,
		GitPath:           n.cfg.GitPath,
		RepoSources:       n.cfg.RepoSources,
		UserCheckoutPaths: n.cfg.UserCheckoutPaths,
		Clock:             n.clock,
	})
	if err != nil {
		return err
	}
	worktrees, leases, checkpoints, err := loadWorkspaceState(ctx, n.db.ReadDB())
	if err != nil {
		return err
	}
	if err := mgr.Restore(worktrees, leases, checkpoints); err != nil {
		return err
	}
	items, err := mgr.Recover(ctx)
	if err != nil {
		return err
	}
	for _, item := range items {
		if item.Code != "" {
			// Recovery failures are surfaced as worktree_conflict in persisted
			// state; no raw git detail reaches logs or events.
			n.log.Warn("workspace recovery", "worktree_id", item.WorktreeID, "code", item.Code)
		}
	}
	n.workspaceMgr = mgr
	return nil
}

// persistWorkspaceState converges the database to the manager's current state.
// It reads the authoritative manager state through its public accessors and
// upserts every known record. Rows removed by cleanup are marked cleaned rather
// than deleted so historical reads remain stable.
func (n *Node) persistWorkspaceState(ctx context.Context) error {
	if n.workspaceMgr == nil {
		return nil
	}
	return n.db.WithWriteTx(ctx, func(tx *sql.Tx) error {
		ids, err := workspaceRows(ctx, tx, `SELECT DISTINCT worktree_id FROM worktrees`)
		if err != nil {
			return err
		}
		for _, id := range ids {
			w, ok := n.workspaceMgr.Worktree(id)
			if !ok {
				continue
			}
			conflict, cleaned := workspaceWorktreeFlags(ctx, tx, id)
			if _, err := tx.ExecContext(ctx, `UPDATE worktrees SET
				head_sha=?, tree_sha=?, status=?, clean=?, conflict=?, cleaned=?, updated_at=?
				WHERE worktree_id=?`, w.HeadSHA, w.TreeSHA, w.Status, boolInt(w.Clean), boolInt(conflict), boolInt(cleaned), domain.NowMillis(n.clock), id); err != nil {
				return domain.Err(domain.CodeInternal)
			}
		}
		leaseIDs, err := workspaceRows(ctx, tx, `SELECT DISTINCT lease_id FROM leases`)
		if err != nil {
			return err
		}
		for _, id := range leaseIDs {
			l, ok := n.workspaceMgr.Lease(id)
			if !ok {
				continue
			}
			if _, err := tx.ExecContext(ctx, `UPDATE leases SET state=?, epoch=?, expires_at=?, checkpoint_seq=?, updated_at=? WHERE lease_id=?`,
				l.State, l.Epoch, l.ExpiresAt, l.CheckpointSeq, domain.NowMillis(n.clock), id); err != nil {
				return domain.Err(domain.CodeInternal)
			}
		}
		return nil
	})
}

func workspaceRows(ctx context.Context, tx *sql.Tx, query string) ([]string, error) {
	rows, err := tx.QueryContext(ctx, query)
	if err != nil {
		return nil, domain.Err(domain.CodeInternal)
	}
	defer rows.Close()
	var ids []string
	for rows.Next() {
		var id string
		if err := rows.Scan(&id); err != nil {
			return nil, domain.Err(domain.CodeInternal)
		}
		ids = append(ids, id)
	}
	if err := rows.Err(); err != nil {
		return nil, domain.Err(domain.CodeInternal)
	}
	return ids, nil
}

func workspaceWorktreeFlags(ctx context.Context, tx *sql.Tx, id string) (conflict, cleaned bool) {
	var c, d int
	if err := tx.QueryRowContext(ctx, `SELECT conflict, cleaned FROM worktrees WHERE worktree_id=?`, id).Scan(&c, &d); err != nil {
		return false, false
	}
	return c != 0, d != 0
}

func boolInt(b bool) int {
	if b {
		return 1
	}
	return 0
}

func loadWorkspaceState(ctx context.Context, q interface {
	QueryContext(context.Context, string, ...any) (*sql.Rows, error)
}) ([]domain.Worktree, []domain.WorktreeLease, []domain.WorkspaceCheckpoint, error) {
	rows, err := q.QueryContext(ctx, `SELECT worktree_id, repo_id, attempt_id, base_sha, head_sha, tree_sha, branch, path, status, clean, conflict, cleaned
		FROM worktrees ORDER BY created_at, rowid`)
	if err != nil {
		return nil, nil, nil, domain.Err(domain.CodeInternal)
	}
	var worktrees []domain.Worktree
	for rows.Next() {
		var w domain.Worktree
		var clean, conflict, cleaned int
		if err := rows.Scan(&w.WorktreeID, &w.RepositoryID, &w.AttemptID, &w.BaseSHA, &w.HeadSHA, &w.TreeSHA, &w.Branch, &w.Path, &w.Status, &clean, &conflict, &cleaned); err != nil {
			_ = rows.Close()
			return nil, nil, nil, domain.Err(domain.CodeInternal)
		}
		w.Clean = clean != 0
		worktrees = append(worktrees, w)
	}
	if err := rows.Err(); err != nil {
		_ = rows.Close()
		return nil, nil, nil, domain.Err(domain.CodeInternal)
	}
	_ = rows.Close()

	rows, err = q.QueryContext(ctx, `SELECT lease_id, worktree_id, repo_id, attempt_id, session_id, epoch, state, expires_at, checkpoint_seq
		FROM leases ORDER BY created_at, rowid`)
	if err != nil {
		return nil, nil, nil, domain.Err(domain.CodeInternal)
	}
	var leases []domain.WorktreeLease
	for rows.Next() {
		var l domain.WorktreeLease
		if err := rows.Scan(&l.LeaseID, &l.WorktreeID, &l.RepositoryID, &l.AttemptID, &l.SessionID, &l.Epoch, &l.State, &l.ExpiresAt, &l.CheckpointSeq); err != nil {
			_ = rows.Close()
			return nil, nil, nil, domain.Err(domain.CodeInternal)
		}
		leases = append(leases, l)
	}
	if err := rows.Err(); err != nil {
		_ = rows.Close()
		return nil, nil, nil, domain.Err(domain.CodeInternal)
	}
	_ = rows.Close()

	rows, err = q.QueryContext(ctx, `SELECT checkpoint_id, worktree_id, lease_id, head_sha, tree_sha, untracked_files, event_cursor, seq, created_at
		FROM checkpoints ORDER BY created_at, rowid`)
	if err != nil {
		return nil, nil, nil, domain.Err(domain.CodeInternal)
	}
	var checkpoints []domain.WorkspaceCheckpoint
	for rows.Next() {
		var c domain.WorkspaceCheckpoint
		var files []byte
		if err := rows.Scan(&c.CheckpointID, &c.WorktreeID, &c.LeaseID, &c.HeadSHA, &c.TreeSHA, &files, &c.EventCursor, &c.Seq, &c.CreatedAt); err != nil {
			_ = rows.Close()
			return nil, nil, nil, domain.Err(domain.CodeInternal)
		}
		if len(files) > 0 {
			if err := json.Unmarshal(files, &c.UntrackedFiles); err != nil {
				_ = rows.Close()
				return nil, nil, nil, domain.Err(domain.CodeInternal)
			}
		}
		checkpoints = append(checkpoints, c)
	}
	if err := rows.Err(); err != nil {
		_ = rows.Close()
		return nil, nil, nil, domain.Err(domain.CodeInternal)
	}
	_ = rows.Close()
	return worktrees, leases, checkpoints, nil
}

// workspaceTarget validates node/session binding common to all new commands.
func (n *Node) workspaceTarget(env domain.CommandEnvelope, sessionBound bool) string {
	if env.Target.NodeID != "" && env.Target.NodeID != n.cfg.NodeID {
		return domain.CodeNodeOutOfScope
	}
	if sessionBound {
		if env.Target.SessionID == "" {
			return domain.CodeInvalidPayload
		}
	} else if env.Target.SessionID != "" {
		return domain.CodeInvalidPayload
	}
	return ""
}

func spaceShort(spaceID string) string {
	s := strings.Map(func(r rune) rune {
		if r >= 'a' && r <= 'z' || r >= 'A' && r <= 'Z' || r >= '0' && r <= '9' || r == '_' || r == '-' || r == '.' {
			return r
		}
		return '_'
	}, spaceID)
	if s == "" {
		return "space"
	}
	return s
}

// handleWorkspaceCommandTx validates and accepts a workspace command inside the
// single-writer transaction. The returned closure performs all git work and
// then commits terminal state in a second write transaction.
func (n *Node) handleWorkspaceCommandTx(ctx context.Context, tx *sql.Tx, ap *eventstore.Appender, env domain.CommandEnvelope, now int64) (*CommandResult, func(), error) {
	sessionBound := env.Type != domain.CommandTypeWorkspaceResolve && env.Type != domain.CommandTypeWorkspaceCleanup
	if code := n.workspaceTarget(env, sessionBound); code != "" {
		res, _, err := n.rejectNewCommandTx(ctx, tx, ap, env, code, now)
		return res, nil, err
	}
	actorKind, actorID := commandActor(env)
	streamID := n.nodeStreamID()
	sessionID := ""
	incarnationID := ""
	if sessionBound {
		sess, err := loadSessionQ(ctx, tx, env.Target.SessionID)
		if err != nil {
			return nil, nil, err
		}
		if sess == nil {
			res, _, rerr := n.rejectNewCommandTx(ctx, tx, ap, env, domain.CodeNotFound, now)
			return res, nil, rerr
		}
		sessionID = sess.SessionID
		incarnationID = sess.CurrentIncarnationID
		streamID = sessionID
	}
	var payload workspaceCommand
	var err error
	payload, err = decodeWorkspaceCommand(env)
	if err != nil {
		res, _, rerr := n.rejectInTx(ctx, tx, ap, env, streamID, sessionID, incarnationID, workspaceErrorCode(err), now)
		return res, nil, rerr
	}
	if err := checkWorkspaceSessionBinding(ctx, tx, env, payload, sessionID); err != nil {
		res, _, rerr := n.rejectInTx(ctx, tx, ap, env, streamID, sessionID, incarnationID, workspaceErrorCode(err), now)
		return res, nil, rerr
	}
	if err := command.InsertAcceptedTx(ctx, tx, env, sessionID, incarnationID, "", now); err != nil {
		return nil, nil, err
	}
	if _, err := appendEvent(ctx, ap, streamID, EventCommandAccepted, eventstore.VisibilityMetadata, now,
		actorKind, actorID, env.CommandID, "", "", "", eventPayload{
			CommandID: env.CommandID, Type: env.Type, SessionID: sessionID, IncarnationID: incarnationID, StreamID: streamID,
		}); err != nil {
		return nil, nil, err
	}
	accepted := encodeResult(resultPayload{CommandID: env.CommandID, Status: domain.CommandAccepted, SessionID: sessionID, IncarnationID: incarnationID, StreamID: streamID})
	res := &CommandResult{CommandID: env.CommandID, Status: domain.CommandAccepted, ResultJSON: accepted, SessionID: sessionID, IncarnationID: incarnationID}
	launch := func() {
		n.executeWorkspaceCommand(env, payload, streamID, sessionID, incarnationID)
	}
	return res, launch, nil
}

type workspaceCommand struct {
	resolve    *domain.WorkspaceResolvePayload
	acquire    *domain.WorkspaceLeaseAcquirePayload
	renew      *domain.WorkspaceLeaseRenewPayload
	release    *domain.WorkspaceLeaseReleasePayload
	checkpoint *domain.WorkspaceCheckpointPayload
	cleanup    *domain.WorkspaceCleanupPayload
}

func decodeWorkspaceCommand(env domain.CommandEnvelope) (workspaceCommand, error) {
	switch env.Type {
	case domain.CommandTypeWorkspaceResolve:
		p, err := domain.DecodeWorkspaceResolvePayload(env.Payload)
		if err != nil {
			return workspaceCommand{}, err
		}
		if _, err := domain.DecodeWorkspaceSpec(p.Spec); err != nil {
			return workspaceCommand{}, err
		}
		return workspaceCommand{resolve: &p}, nil
	case domain.CommandTypeWorkspaceLeaseAcquire:
		p, err := domain.DecodeWorkspaceLeaseAcquirePayload(env.Payload)
		return workspaceCommand{acquire: &p}, err
	case domain.CommandTypeWorkspaceLeaseRenew:
		p, err := domain.DecodeWorkspaceLeaseRenewPayload(env.Payload)
		if err == nil && p.ExtendMS <= 0 {
			return workspaceCommand{}, domain.Err(domain.CodeInvalidPayload)
		}
		return workspaceCommand{renew: &p}, err
	case domain.CommandTypeWorkspaceLeaseRelease:
		p, err := domain.DecodeWorkspaceLeaseReleasePayload(env.Payload)
		return workspaceCommand{release: &p}, err
	case domain.CommandTypeWorkspaceCheckpoint:
		p, err := domain.DecodeWorkspaceCheckpointPayload(env.Payload)
		return workspaceCommand{checkpoint: &p}, err
	case domain.CommandTypeWorkspaceCleanup:
		p, err := domain.DecodeWorkspaceCleanupPayload(env.Payload)
		return workspaceCommand{cleanup: &p}, err
	default:
		return workspaceCommand{}, domain.Err(domain.CodeUnsupportedCapability)
	}
}

func checkWorkspaceSessionBinding(ctx context.Context, tx *sql.Tx, env domain.CommandEnvelope, payload workspaceCommand, sessionID string) error {
	nodeOnly := env.Type == domain.CommandTypeWorkspaceResolve || env.Type == domain.CommandTypeWorkspaceCleanup
	if nodeOnly {
		if env.Target.SessionID != "" || env.Target.IncarnationID != "" {
			return domain.Err(domain.CodeInvalidScope)
		}
		return nil
	}
	if env.Target.NodeID == "" || env.Target.SessionID == "" {
		return domain.Err(domain.CodeInvalidScope)
	}
	sess, err := loadSessionQ(ctx, tx, env.Target.SessionID)
	if err != nil {
		return err
	}
	if sess == nil {
		return domain.Err(domain.CodeNotFound)
	}
	boundSession := ""
	switch {
	case payload.acquire != nil:
		boundSession = payload.acquire.SessionID
	case payload.renew != nil:
		boundSession = sessionIDForLease(ctx, tx, payload.renew.LeaseID)
	case payload.release != nil:
		boundSession = sessionIDForLease(ctx, tx, payload.release.LeaseID)
	case payload.checkpoint != nil:
		boundSession = sessionIDForLease(ctx, tx, payload.checkpoint.LeaseID)
	}
	if boundSession != "" && boundSession != env.Target.SessionID {
		return domain.Err(domain.CodeInvalidScope)
	}
	return nil
}

func sessionIDForLease(ctx context.Context, tx *sql.Tx, leaseID string) string {
	var sessionID string
	if err := tx.QueryRowContext(ctx, `SELECT session_id FROM leases WHERE lease_id=?`, leaseID).Scan(&sessionID); err != nil {
		return ""
	}
	return sessionID
}

func workspaceErrorCode(err error) string {
	if err == nil {
		return ""
	}
	if de, ok := domain.AsError(err); ok {
		return de.Code
	}
	return domain.CodeInternal
}

// leasePrecondition applies the deterministic lease error mapping before the
// manager's activeLease check: epoch mismatch wins over non-active state.
func (n *Node) leasePrecondition(ctx context.Context, leaseID string, expectedEpoch uint64, sessionID string) string {
	var epoch uint64
	var state string
	var bound string
	err := n.db.WithReadTx(ctx, func(tx *sql.Tx) error {
		return tx.QueryRowContext(ctx, `SELECT epoch, state, session_id FROM leases WHERE lease_id=?`, leaseID).Scan(&epoch, &state, &bound)
	})
	if err != nil {
		return domain.CodeLeaseNotActive
	}
	if bound != sessionID {
		return domain.CodeLeaseNotActive
	}
	if epoch != expectedEpoch {
		return domain.CodeStaleLease
	}
	if state != domain.LeaseStateActive {
		return domain.CodeLeaseNotActive
	}
	return ""
}

// executeWorkspaceCommand performs all git/manager work outside any SQLite
// transaction, then commits terminal state in a second short transaction.
func (n *Node) executeWorkspaceCommand(env domain.CommandEnvelope, payload workspaceCommand, streamID, sessionID, incarnationID string) {
	now := domain.NowMillis(n.clock)
	var result workspaceResult
	var events []workspaceEvent
	var code string

	switch {
	case payload.resolve != nil:
		spec, err := domain.DecodeWorkspaceSpec(payload.resolve.Spec)
		if err != nil {
			code = workspaceErrorCode(err)
			break
		}
		resolved, err := n.workspaceMgr.Resolve(n.ctx, spec, payload.resolve.AttemptID, workspaceSpaceShort(n.cfg.SpaceID))
		if err != nil {
			code = workspaceErrorCode(err)
			break
		}
		result.SpecID = resolved.SpecID
		result.AttemptID = resolved.AttemptID
		result.WorktreeIDs = make([]string, 0, len(resolved.Worktrees))
		clean := true
		for _, w := range resolved.Worktrees {
			result.WorktreeIDs = append(result.WorktreeIDs, w.WorktreeID)
			if !w.Clean {
				clean = false
			}
		}
		events = append(events, workspaceEvent{Kind: EventWorktreeResolved, CommandID: env.CommandID, SpecID: resolved.SpecID, AttemptID: resolved.AttemptID, Clean: &clean})
		for _, w := range resolved.Worktrees {
			events = append(events, workspaceEvent{
				Kind: EventWorktreeCreated, CommandID: env.CommandID, SpecID: resolved.SpecID, AttemptID: resolved.AttemptID,
				WorktreeID: w.WorktreeID, RepositoryID: w.RepositoryID, BaseSHA: w.BaseSHA,
			})
		}
		if err := n.persistResolved(n.ctx, resolved, resolved.Prefixes, now); err != nil {
			code = workspaceErrorCode(err)
		}
	case payload.acquire != nil:
		wtID, err := workspaceWorktreeID(n.ctx, n.db.ReadDB(), payload.acquire.AttemptID, payload.acquire.RepoID)
		if err != nil {
			code = workspaceErrorCode(err)
			break
		}
		lease, err := n.workspaceMgr.AcquireLease(n.ctx, workspace.AcquireLeaseInput{WorktreeID: wtID, SessionID: payload.acquire.SessionID})
		if err != nil {
			code = workspaceErrorCode(err)
			break
		}
		result.WorktreeID = lease.WorktreeID
		result.LeaseID = lease.LeaseID
		result.LeaseEpoch = lease.Epoch
		result.RepositoryID = lease.RepositoryID
		result.AttemptID = lease.AttemptID
		events = append(events, workspaceEvent{CommandID: env.CommandID, WorktreeID: lease.WorktreeID, RepositoryID: lease.RepositoryID, AttemptID: lease.AttemptID, LeaseID: lease.LeaseID, Epoch: lease.Epoch})
		if err := n.persistLease(n.ctx, lease, now); err != nil {
			code = workspaceErrorCode(err)
		}
	case payload.renew != nil:
		if code = n.leasePrecondition(n.ctx, payload.renew.LeaseID, payload.renew.ExpectedEpoch, sessionID); code != "" {
			break
		}
		lease, err := n.workspaceMgr.RenewLease(n.ctx, workspace.RenewLeaseInput{LeaseID: payload.renew.LeaseID, SessionID: sessionID, ExpectedEpoch: payload.renew.ExpectedEpoch, ExtendMS: payload.renew.ExtendMS})
		applyLeaseResult(&result, lease, err, &code)
		if err == nil {
			events = append(events, workspaceEvent{CommandID: env.CommandID, WorktreeID: lease.WorktreeID, RepositoryID: lease.RepositoryID, AttemptID: lease.AttemptID, LeaseID: lease.LeaseID, Epoch: lease.Epoch})
			if err := n.persistLease(n.ctx, lease, now); err != nil {
				code = workspaceErrorCode(err)
			}
		}
	case payload.release != nil:
		if code = n.leasePrecondition(n.ctx, payload.release.LeaseID, payload.release.ExpectedEpoch, sessionID); code != "" {
			break
		}
		lease, err := n.workspaceMgr.ReleaseLease(n.ctx, workspace.ReleaseLeaseInput{LeaseID: payload.release.LeaseID, SessionID: sessionID, ExpectedEpoch: payload.release.ExpectedEpoch, Reason: payload.release.Reason})
		applyLeaseResult(&result, lease, err, &code)
		if err == nil {
			events = append(events, workspaceEvent{CommandID: env.CommandID, WorktreeID: lease.WorktreeID, RepositoryID: lease.RepositoryID, AttemptID: lease.AttemptID, LeaseID: lease.LeaseID, Epoch: lease.Epoch, Reason: payload.release.Reason})
			if err := n.persistLease(n.ctx, lease, now); err != nil {
				code = workspaceErrorCode(err)
			}
		}
	case payload.checkpoint != nil:
		if code = n.leasePrecondition(n.ctx, payload.checkpoint.LeaseID, payload.checkpoint.ExpectedEpoch, sessionID); code != "" {
			break
		}
		cp, err := n.workspaceMgr.Checkpoint(n.ctx, workspace.CheckpointInput{LeaseID: payload.checkpoint.LeaseID, SessionID: sessionID, ExpectedEpoch: payload.checkpoint.ExpectedEpoch, EventCursor: payload.checkpoint.EventCursor})
		if err != nil {
			code = workspaceErrorCode(err)
			break
		}
		result.WorktreeID = cp.WorktreeID
		result.LeaseID = cp.LeaseID
		result.CheckpointID = cp.CheckpointID
		result.CheckpointSeq = cp.Seq
		result.HeadSHA = cp.HeadSHA
		result.TreeSHA = cp.TreeSHA
		events = append(events, workspaceEvent{CommandID: env.CommandID, WorktreeID: cp.WorktreeID, LeaseID: cp.LeaseID, HeadSHA: cp.HeadSHA, TreeSHA: cp.TreeSHA, CheckpointSeq: cp.Seq})
		if err := n.persistCheckpoint(n.ctx, cp, now); err != nil {
			code = workspaceErrorCode(err)
		}
	case payload.cleanup != nil:
		lease, ok := n.workspaceMgr.Lease(payload.cleanup.LeaseID)
		if !ok || lease.WorktreeID != payload.cleanup.WorktreeID || lease.Epoch != payload.cleanup.ExpectedEpoch {
			code = domain.CodeStaleLease
			break
		}
		if lease.State == domain.LeaseStateActive {
			code = domain.CodeLeaseNotActive
			break
		}
		err := n.workspaceMgr.Cleanup(n.ctx, workspace.CleanupInput{WorktreeID: payload.cleanup.WorktreeID, LeaseID: payload.cleanup.LeaseID})
		if err != nil {
			code = workspaceErrorCode(err)
			if code == domain.CodeDirtyWorkspace {
				events = append(events, workspaceEvent{CommandID: env.CommandID, WorktreeID: payload.cleanup.WorktreeID, RepositoryID: payload.cleanup.RepoID, LeaseID: payload.cleanup.LeaseID, Reason: "preserved", Code: code})
			}
			break
		}
		result.WorktreeID = payload.cleanup.WorktreeID
		result.RepositoryID = payload.cleanup.RepoID
		events = append(events, workspaceEvent{CommandID: env.CommandID, WorktreeID: payload.cleanup.WorktreeID, RepositoryID: payload.cleanup.RepoID, LeaseID: payload.cleanup.LeaseID, Reason: "cleaned"})
		if err := n.markWorktreeCleaned(n.ctx, payload.cleanup.WorktreeID, now); err != nil {
			code = workspaceErrorCode(err)
		}
	}

	n.finishWorkspaceCommand(env, result, events, code, streamID, sessionID, incarnationID)
}

func applyLeaseResult(result *workspaceResult, lease *domain.WorktreeLease, err error, code *string) {
	if err != nil {
		*code = workspaceErrorCode(err)
		return
	}
	result.WorktreeID = lease.WorktreeID
	result.LeaseID = lease.LeaseID
	result.LeaseEpoch = lease.Epoch
	result.RepositoryID = lease.RepositoryID
	result.AttemptID = lease.AttemptID
}

// finishWorkspaceCommand commits the terminal command state and all domain
// events in one short write transaction.
func (n *Node) finishWorkspaceCommand(env domain.CommandEnvelope, result workspaceResult, events []workspaceEvent, code, streamID, sessionID, incarnationID string) {
	n.mu.Lock()
	defer n.mu.Unlock()
	if n.closed {
		return
	}
	now := domain.NowMillis(n.clock)
	actorKind, actorID := commandActor(env)
	var out []eventstore.Event
	err := n.db.WithWriteTx(n.ctx, func(tx *sql.Tx) error {
		ap := eventstore.NewAppender(tx)
		status := domain.CommandCompleted
		outcome := domain.OutcomeCompleted
		reason := ""
		payload := encodeResult(struct {
			CommandID  string          `json:"command_id,omitempty"`
			Status     string          `json:"status,omitempty"`
			ReasonCode string          `json:"reason_code,omitempty"`
			SessionID  string          `json:"session_id,omitempty"`
			Workspace  workspaceResult `json:"workspace,omitempty"`
		}{CommandID: env.CommandID, Status: status, SessionID: sessionID, Workspace: result})
		if code != "" {
			status = domain.CommandRejected
			outcome = ""
			reason = code
			payload = encodeResult(struct {
				CommandID  string `json:"command_id,omitempty"`
				Status     string `json:"status,omitempty"`
				ReasonCode string `json:"reason_code,omitempty"`
				SessionID  string `json:"session_id,omitempty"`
			}{CommandID: env.CommandID, Status: status, ReasonCode: code, SessionID: sessionID})
		}
		if err := command.UpdateResultTx(context.Background(), tx, env.CommandID, status, outcome, reason, payload, sessionID, incarnationID, "", now); err != nil {
			return err
		}
		terminalType := EventCommandCompleted
		if code != "" {
			terminalType = EventCommandRejected
		}
		if _, err := appendEvent(context.Background(), ap, streamID, terminalType, eventstore.VisibilityMetadata, now,
			actorKind, actorID, env.CommandID, "", "", "", eventPayload{
				CommandID: env.CommandID, Type: env.Type, Outcome: outcome, ReasonCode: reason, SessionID: sessionID, IncarnationID: incarnationID, StreamID: streamID,
			}); err != nil {
			return err
		}
		for _, ev := range events {
			eventType := ev.Kind
			if eventType == "" {
				eventType = workspaceEventType(env.Type, code)
			}
			if eventType != "" {
				if _, err := appendEvent(context.Background(), ap, streamID, eventType, eventstore.VisibilityMetadata, now,
					actorKind, actorID, env.CommandID, "", "", "", ev); err != nil {
					return err
				}
			}
		}
		out = ap.Events()
		return nil
	})
	if err != nil {
		n.log.Warn("workspace command commit", "command_id", env.CommandID, "code", workspaceErrorCode(err))
		return
	}
	n.publishLocked(out)
}

func workspaceEventType(commandType, code string) string {
	if code == domain.CodeDirtyWorkspace {
		return EventWorktreePreserved
	}
	switch commandType {
	case domain.CommandTypeWorkspaceResolve:
		return EventWorktreeResolved
	case domain.CommandTypeWorkspaceLeaseAcquire:
		return EventLeaseAcquired
	case domain.CommandTypeWorkspaceLeaseRenew:
		return EventLeaseRenewed
	case domain.CommandTypeWorkspaceLeaseRelease:
		return EventLeaseReleased
	case domain.CommandTypeWorkspaceCheckpoint:
		return EventCheckpointRecorded
	case domain.CommandTypeWorkspaceCleanup:
		return EventWorktreeCleaned
	}
	return ""
}

func workspaceSpaceShort(spaceID string) string {
	short := strings.TrimSpace(spaceID)
	if short == "" {
		return "workspace"
	}
	return short
}

func (n *Node) persistResolved(ctx context.Context, resolved *domain.ResolvedWorkspace, prefixes map[string][]string, now int64) error {
	encoded, err := domain.EncodeResolvedWorkspace(*resolved)
	if err != nil {
		return err
	}
	return n.db.WithWriteTx(ctx, func(tx *sql.Tx) error {
		if _, err := tx.ExecContext(ctx, `INSERT INTO workspace_resolutions(spec_id, attempt_id, space_short, encoded, created_at, updated_at)
			VALUES(?,?,?,?,?,?) ON CONFLICT(spec_id, attempt_id) DO UPDATE SET space_short=excluded.space_short, encoded=excluded.encoded, updated_at=excluded.updated_at`,
			resolved.SpecID, resolved.AttemptID, resolved.SpaceShort, encoded, now, now); err != nil {
			return domain.Err(domain.CodeInternal)
		}
		for _, r := range resolved.Worktrees {
			if _, err := tx.ExecContext(ctx, `INSERT INTO worktrees(worktree_id, spec_id, repo_id, attempt_id, base_sha, head_sha, tree_sha, branch, path, status, clean, created_at, updated_at)
				VALUES(?,?,?,?,?,?,?,?,?,?,?,?,?) ON CONFLICT(worktree_id) DO UPDATE SET
				spec_id=excluded.spec_id, repo_id=excluded.repo_id, attempt_id=excluded.attempt_id,
				base_sha=excluded.base_sha, head_sha=excluded.head_sha, tree_sha=excluded.tree_sha,
				branch=excluded.branch, path=excluded.path, status=excluded.status, clean=excluded.clean, updated_at=excluded.updated_at`,
				r.WorktreeID, resolved.SpecID, r.RepositoryID, r.AttemptID, r.BaseSHA, r.HeadSHA, r.TreeSHA, r.Branch, r.Path, r.Status, boolInt(r.Clean), now, now); err != nil {
				return domain.Err(domain.CodeInternal)
			}
			_ = prefixes
		}
		return nil
	})
}

func (n *Node) persistLease(ctx context.Context, l *domain.WorktreeLease, now int64) error {
	return n.db.WithWriteTx(ctx, func(tx *sql.Tx) error {
		_, err := tx.ExecContext(ctx, `INSERT INTO leases(lease_id, worktree_id, repo_id, attempt_id, session_id, epoch, state, expires_at, checkpoint_seq, created_at, updated_at)
			VALUES(?,?,?,?,?,?,?,?,?,?,?) ON CONFLICT(lease_id) DO UPDATE SET
			state=excluded.state, epoch=excluded.epoch, expires_at=excluded.expires_at,
			checkpoint_seq=excluded.checkpoint_seq, updated_at=excluded.updated_at`,
			l.LeaseID, l.WorktreeID, l.RepositoryID, l.AttemptID, l.SessionID, l.Epoch, l.State, l.ExpiresAt, l.CheckpointSeq, now, now)
		if err != nil {
			return domain.Err(domain.CodeInternal)
		}
		return nil
	})
}

func (n *Node) persistCheckpoint(ctx context.Context, c *domain.WorkspaceCheckpoint, now int64) error {
	files, err := json.Marshal(c.UntrackedFiles)
	if err != nil {
		return domain.Err(domain.CodeInternal)
	}
	return n.db.WithWriteTx(ctx, func(tx *sql.Tx) error {
		if _, err := tx.ExecContext(ctx, `INSERT INTO checkpoints(checkpoint_id, worktree_id, lease_id, head_sha, tree_sha, untracked_files, event_cursor, seq, created_at)
			VALUES(?,?,?,?,?,?,?,?,?)`, c.CheckpointID, c.WorktreeID, c.LeaseID, c.HeadSHA, c.TreeSHA, files, c.EventCursor, c.Seq, c.CreatedAt); err != nil {
			return domain.Err(domain.CodeInternal)
		}
		if _, err := tx.ExecContext(ctx, `UPDATE leases SET checkpoint_seq=?, updated_at=? WHERE lease_id=?`, c.Seq, now, c.LeaseID); err != nil {
			return domain.Err(domain.CodeInternal)
		}
		return nil
	})
}

func (n *Node) markWorktreeCleaned(ctx context.Context, worktreeID string, now int64) error {
	return n.db.WithWriteTx(ctx, func(tx *sql.Tx) error {
		_, err := tx.ExecContext(ctx, `UPDATE worktrees SET status=?, clean=1, cleaned=1, updated_at=? WHERE worktree_id=?`, domain.WorktreeStatusReady, now, worktreeID)
		if err != nil {
			return domain.Err(domain.CodeInternal)
		}
		return nil
	})
}

func workspaceWorktreeID(ctx context.Context, q interface {
	QueryRowContext(context.Context, string, ...any) *sql.Row
}, attemptID, repoID string) (string, error) {
	var id string
	err := q.QueryRowContext(ctx, `SELECT worktree_id FROM worktrees WHERE attempt_id=? AND repo_id=?`, attemptID, repoID).Scan(&id)
	if err == sql.ErrNoRows {
		return "", domain.Err(domain.CodeNotFound)
	}
	if err != nil {
		return "", domain.Err(domain.CodeInternal)
	}
	return id, nil
}

// Exported signed read methods for the control plane.
func (n *Node) GetWorkspace(ctx context.Context, rr domain.ReadRequest, specID string) (*domain.ResolvedWorkspace, error) {
	if err := n.authorizeRead(ctx, rr, domain.RequestKindWorkspace, specID); err != nil {
		return nil, err
	}
	var encoded []byte
	err := n.db.WithReadTx(ctx, func(tx *sql.Tx) error {
		if err := tx.QueryRowContext(ctx, `SELECT encoded FROM workspace_resolutions WHERE spec_id=? ORDER BY updated_at DESC LIMIT 1`, specID).Scan(&encoded); err != nil {
			if err == sql.ErrNoRows {
				return domain.Err(domain.CodeNotFound)
			}
			return domain.Err(domain.CodeInternal)
		}
		return nil
	})
	if err != nil {
		return nil, err
	}
	resolved, err := domain.DecodeResolvedWorkspace(encoded)
	if err != nil {
		return nil, err
	}
	if resolved.SpecID != specID {
		return nil, domain.Err(domain.CodeNotFound)
	}
	return &resolved, nil
}

func (n *Node) GetWorktree(ctx context.Context, rr domain.ReadRequest, worktreeID string) (*domain.Worktree, error) {
	if err := n.authorizeRead(ctx, rr, domain.RequestKindWorktree, worktreeID); err != nil {
		return nil, err
	}
	var w domain.Worktree
	var conflict, cleaned int
	err := n.db.WithReadTx(ctx, func(tx *sql.Tx) error {
		if err := tx.QueryRowContext(ctx, `SELECT worktree_id, repo_id, attempt_id, base_sha, head_sha, tree_sha, branch, path, status, clean, conflict, cleaned
			FROM worktrees WHERE worktree_id=?`, worktreeID).Scan(&w.WorktreeID, &w.RepositoryID, &w.AttemptID, &w.BaseSHA, &w.HeadSHA, &w.TreeSHA, &w.Branch, &w.Path, &w.Status, &w.Clean, &conflict, &cleaned); err != nil {
			if err == sql.ErrNoRows {
				return domain.Err(domain.CodeNotFound)
			}
			return domain.Err(domain.CodeInternal)
		}
		return nil
	})
	if err != nil {
		return nil, err
	}
	if cleaned != 0 || conflict != 0 {
		return nil, domain.Err(domain.CodeNotFound)
	}
	return &w, nil
}

func (n *Node) GetLease(ctx context.Context, rr domain.ReadRequest, leaseID string) (*domain.WorktreeLease, error) {
	if err := n.authorizeRead(ctx, rr, domain.RequestKindLease, leaseID); err != nil {
		return nil, err
	}
	var l domain.WorktreeLease
	err := n.db.WithReadTx(ctx, func(tx *sql.Tx) error {
		if err := tx.QueryRowContext(ctx, `SELECT lease_id, worktree_id, repo_id, attempt_id, session_id, epoch, state, expires_at, checkpoint_seq
			FROM leases WHERE lease_id=?`, leaseID).Scan(&l.LeaseID, &l.WorktreeID, &l.RepositoryID, &l.AttemptID, &l.SessionID, &l.Epoch, &l.State, &l.ExpiresAt, &l.CheckpointSeq); err != nil {
			if err == sql.ErrNoRows {
				return domain.Err(domain.CodeNotFound)
			}
			return domain.Err(domain.CodeInternal)
		}
		return nil
	})
	if err != nil {
		return nil, err
	}
	return &l, nil
}

func (n *Node) ListCheckpoints(ctx context.Context, rr domain.ReadRequest, worktreeID string) ([]domain.WorkspaceCheckpoint, error) {
	if err := n.authorizeRead(ctx, rr, domain.RequestKindCheckpoint, worktreeID); err != nil {
		return nil, err
	}
	var out []domain.WorkspaceCheckpoint
	err := n.db.WithReadTx(ctx, func(tx *sql.Tx) error {
		rows, err := tx.QueryContext(ctx, `SELECT checkpoint_id, worktree_id, lease_id, head_sha, tree_sha, untracked_files, event_cursor, seq, created_at
			FROM checkpoints WHERE worktree_id=? ORDER BY seq`, worktreeID)
		if err != nil {
			return domain.Err(domain.CodeInternal)
		}
		defer rows.Close()
		for rows.Next() {
			var c domain.WorkspaceCheckpoint
			var files []byte
			if err := rows.Scan(&c.CheckpointID, &c.WorktreeID, &c.LeaseID, &c.HeadSHA, &c.TreeSHA, &files, &c.EventCursor, &c.Seq, &c.CreatedAt); err != nil {
				return domain.Err(domain.CodeInternal)
			}
			if len(files) > 0 {
				if err := json.Unmarshal(files, &c.UntrackedFiles); err != nil {
					return domain.Err(domain.CodeInternal)
				}
			}
			out = append(out, c)
		}
		if err := rows.Err(); err != nil {
			return domain.Err(domain.CodeInternal)
		}
		return nil
	})
	if err != nil {
		return nil, err
	}
	if out == nil {
		out = []domain.WorkspaceCheckpoint{}
	}
	return out, nil
}
