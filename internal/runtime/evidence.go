package runtime

import (
	"context"
	"database/sql"
	"encoding/hex"
	"encoding/json"
	"time"

	"github.com/lemonade-app/lemonade/internal/command"
	"github.com/lemonade-app/lemonade/internal/domain"
	"github.com/lemonade-app/lemonade/internal/eventstore"
	"github.com/lemonade-app/lemonade/internal/evidence"
)

// handleEvidenceCollectTx collects evidence from real node worktrees using
// the change 4 workspace resolution. It is synchronous: git and test commands
// run inline and the bundle is returned in the terminal command result. Raw
// artifacts stay on the node.
func (n *Node) handleEvidenceCollectTx(ctx context.Context, tx *sql.Tx, ap *eventstore.Appender, env domain.CommandEnvelope, now int64) (*CommandResult, func(), error) {
	p, err := domain.DecodeTicketCommandPayload(env.Payload)
	if err != nil {
		res, _, rerr := n.rejectNewCommandTx(ctx, tx, ap, env, domain.CodeInvalidPayload, now)
		return res, nil, rerr
	}
	if p.BundleID == "" || p.TicketID == "" || p.AttemptID == "" {
		res, _, rerr := n.rejectNewCommandTx(ctx, tx, ap, env, domain.CodeInvalidPayload, now)
		return res, nil, rerr
	}
	if err := command.InsertAcceptedTx(ctx, tx, env, "", "", "", now); err != nil {
		return nil, nil, err
	}

	// Reuse change 4 workspace.resolve when the attempt has no worktrees yet.
	// This keeps one worktree per repo_id and one write lease contract.
	if p.EvidenceWorkspaceSpec != nil && len(p.EvidenceWorkspaceSpec.Roots) > 0 {
		if _, err := n.workspaceMgr.Resolve(ctx, *p.EvidenceWorkspaceSpec, p.AttemptID, workspaceSpaceShort(n.cfg.SpaceID)); err != nil {
			return n.completeEvidenceCommand(ctx, tx, env, workspaceErrorCode(err), nil, now)
		}
	}
	// Resolve the immutable worktree paths recorded by change 4.
	rows, err := tx.QueryContext(ctx, `SELECT repo_id, base_sha, head_sha, path FROM worktrees WHERE attempt_id=?`, p.AttemptID)
	if err != nil {
		return nil, nil, err
	}
	type wtRow struct{ repoID, baseSHA, headSHA, path string }
	var worktrees []wtRow
	for rows.Next() {
		var w wtRow
		if err := rows.Scan(&w.repoID, &w.baseSHA, &w.headSHA, &w.path); err != nil {
			_ = rows.Close()
			return nil, nil, err
		}
		worktrees = append(worktrees, w)
	}
	_ = rows.Close()

	if len(worktrees) == 0 {
		return n.completeEvidenceCommand(ctx, tx, env, domain.CodeNotFound, nil, now)
	}
	// Evidence from every repo is merged into one bundle. Each repo's refs are
	// namespaced by repo_id so artifact digests never collide.
	merged := domain.EvidenceBundleShape{
		BundleID: p.BundleID, TicketID: p.TicketID, AttemptID: p.AttemptID,
		GeneratedAt: now, Generator: "node:" + n.cfg.NodeID, State: domain.BundleReady,
		CommitEvidence: []domain.CommitEvidence{}, DiffEvidence: []domain.DiffEvidence{},
		TestEvidence: []domain.TestEvidence{}, RiskEvidence: []domain.RiskEvidence{},
		CheckpointRefs: append([]string{}, p.CheckpointRefs...), Unresolved: []domain.UnresolvedItem{},
		Integrity: domain.EvidenceIntegrity{ArtifactDigests: map[string]string{}, CollectedBy: "node:" + n.cfg.NodeID, VerifiedAt: now},
	}
	allArtifacts := map[string][]byte{}
	for _, w := range worktrees {
		collected, err := evidence.Collect(evidence.CollectorConfig{
			RepoID: w.repoID, Dir: w.path, BaseSHA: w.baseSHA, HeadSHA: w.headSHA,
			TestCommands: p.TestCommands, CheckpointRefs: p.CheckpointRefs,
			Generator: "node:" + n.cfg.NodeID,
		}, p.BundleID, p.TicketID, p.AttemptID, domain.TimeFromMillis(now))
		if err != nil {
			return n.completeEvidenceCommand(ctx, tx, env, domain.CodeInvalidState, nil, now)
		}
		merged.CommitEvidence = append(merged.CommitEvidence, collected.Bundle.CommitEvidence...)
		merged.DiffEvidence = append(merged.DiffEvidence, collected.Bundle.DiffEvidence...)
		merged.TestEvidence = append(merged.TestEvidence, collected.Bundle.TestEvidence...)
		merged.RiskEvidence = append(merged.RiskEvidence, collected.Bundle.RiskEvidence...)
		for ref, digest := range collected.Bundle.Integrity.ArtifactDigests {
			merged.Integrity.ArtifactDigests[ref] = digest
		}
		for ref, data := range collected.Artifacts {
			allArtifacts[ref] = data
		}
	}
	merged.Integrity.BundleDigest = evidence.DigestBundle(&merged)
	if !bundleArtifactsValid(&merged, allArtifacts) {
		return n.completeEvidenceCommand(ctx, tx, env, domain.CodeInvalidState, nil, now)
	}
	// Persist raw artifacts on the node for later review reads.
	for ref, data := range allArtifacts {
		if _, err := tx.ExecContext(ctx, `INSERT INTO evidence_artifacts(ref, bundle_id, data, created_at) VALUES(?,?,?,?)
			ON CONFLICT(ref) DO UPDATE SET data=excluded.data`, ref, p.BundleID, data, now); err != nil {
			return nil, nil, err
		}
	}
	buf, err := json.Marshal(&merged)
	if err != nil {
		return nil, nil, err
	}
	res, _, err := n.completeEvidenceCommand(ctx, tx, env, "", buf, now)
	if err != nil {
		return nil, nil, err
	}
	return res, func() { n.forwardEvidenceBundle(merged) }, nil
}

// bundleArtifactsValid recomputes each raw artifact digest and confirms the
// bundle digest covers the merged summary before the bundle is forwarded.
func bundleArtifactsValid(b *domain.EvidenceBundleShape, artifacts map[string][]byte) bool {
	if evidence.DigestBundle(b) != b.Integrity.BundleDigest {
		return false
	}
	for ref, digest := range b.Integrity.ArtifactDigests {
		raw, ok := artifacts[ref]
		if !ok {
			return false
		}
		if hex.EncodeToString(domain.SHA256(raw)) != digest {
			return false
		}
	}
	return true
}

func (n *Node) forwardEvidenceBundle(bundle domain.EvidenceBundleShape) {
	n.mu.Lock()
	hook := n.evidenceIngest
	n.mu.Unlock()
	if hook == nil {
		return
	}
	ctx, cancel := context.WithTimeout(n.ctx, 10*time.Second)
	defer cancel()
	if err := hook(ctx, bundle); err != nil {
		n.log.Warn("evidence_ingest_failed", "bundle_id", bundle.BundleID, "error", err.Error())
	}
}

func (n *Node) completeEvidenceCommand(ctx context.Context, tx *sql.Tx, env domain.CommandEnvelope, reasonCode string, resultJSON []byte, now int64) (*CommandResult, func(), error) {
	status := domain.CommandCompleted
	if reasonCode != "" {
		status = domain.CommandFailed
	}
	if err := command.UpdateResultTx(ctx, tx, env.CommandID, status, "", reasonCode, resultJSON, "", "", "", now); err != nil {
		return nil, nil, err
	}
	res := &CommandResult{CommandID: env.CommandID, Status: status, ReasonCode: reasonCode, ResultJSON: resultJSON}
	return res, nil, nil
}

// GetEvidenceArtifact returns a raw node artifact by reference. It uses the
// same signed read contract as workspace reads and only exposes artifacts
// recorded by evidence.collect.
func (n *Node) GetEvidenceArtifact(ctx context.Context, rr domain.ReadRequest, ref string) ([]byte, error) {
	if err := n.authorizeRead(ctx, rr, domain.RequestKindEvidenceArtifact, ref); err != nil {
		return nil, err
	}
	var data []byte
	err := n.db.WithReadTx(ctx, func(tx *sql.Tx) error {
		if err := tx.QueryRowContext(ctx, `SELECT data FROM evidence_artifacts WHERE ref=?`, ref).Scan(&data); err != nil {
			if err == sql.ErrNoRows {
				return domain.Err(domain.CodeNotFound)
			}
			return domain.Err(domain.CodeInternal)
		}
		return nil
	})
	return data, err
}
