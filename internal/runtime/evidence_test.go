package runtime_test

import (
	"context"
	"encoding/json"
	"sync"
	"testing"
	"time"

	"github.com/lemonade-app/lemonade/internal/domain"
	"github.com/lemonade-app/lemonade/internal/evidence"
)

// TestEvidenceCollectForwardsVerifiedBundleToControl proves the production
// bridge forwards the real collected bundle after the node result is stored.
func TestEvidenceCollectForwardsVerifiedBundleToControl(t *testing.T) {
	h := newWSHarness(t)
	h.resolveAndWait("attempt_forward")

	var mu sync.Mutex
	var forwarded []domain.EvidenceBundleShape
	h.node.SetEvidenceIngest(func(_ context.Context, b domain.EvidenceBundleShape) error {
		mu.Lock()
		forwarded = append(forwarded, b)
		mu.Unlock()
		return nil
	})

	p := domain.TicketCommandPayload{
		BundleID: "bundle_forward", TicketID: "ticket_forward", AttemptID: "attempt_forward",
		EvidenceWorkspaceSpec: &h.spec, TestCommands: []string{"true"},
	}
	env := h.newCommand(h.owner, domain.CommandTypeEvidenceCollect, "", "", domain.CommandPreconditions{}, domain.EncodeTicketCommandPayload(p))
	res := h.submitAndWait(env)
	if res.Status != domain.CommandCompleted {
		t.Fatalf("evidence.collect status=%s reason=%s", res.Status, res.ReasonCode)
	}
	mu.Lock()
	defer mu.Unlock()
	if len(forwarded) != 1 {
		t.Fatalf("hook called %d times, want 1", len(forwarded))
	}
	b := forwarded[0]
	if b.BundleID != p.BundleID || b.TicketID != p.TicketID || b.AttemptID != p.AttemptID {
		t.Fatalf("forwarded identity: %+v", b)
	}
	if len(b.CommitEvidence) != 2 || len(b.DiffEvidence) != 2 || len(b.TestEvidence) != 2 {
		t.Fatalf("forwarded evidence incomplete: %+v", b)
	}
	if b.Integrity.BundleDigest == "" || evidence.DigestBundle(&b) != b.Integrity.BundleDigest {
		t.Fatalf("forwarded bundle digest invalid: %+v", b.Integrity)
	}
	// The result stored in the node inbox must match what was forwarded.
	var resultBundle domain.EvidenceBundleShape
	if err := json.Unmarshal(res.ResultJSON, &resultBundle); err != nil {
		t.Fatal(err)
	}
	if resultBundle.Integrity.BundleDigest != b.Integrity.BundleDigest {
		t.Fatalf("stored result and forwarded bundle differ")
	}
}

// TestEvidenceCollectReusesWorkspaceAndRecordsRealArtifacts drives the real
// node command path: change 4 workspace.resolve creates one worktree per
// repo_id, then evidence.collect runs real git commands on those worktrees.
func TestEvidenceCollectReusesWorkspaceAndRecordsRealArtifacts(t *testing.T) {
	h := newWSHarness(t)
	h.resolveAndWait("attempt_evidence")

	p := domain.TicketCommandPayload{
		BundleID: "bundle_evidence", TicketID: "ticket_evidence", AttemptID: "attempt_evidence",
		EvidenceWorkspaceSpec: &h.spec, TestCommands: []string{"true"},
	}
	env := h.newCommand(h.owner, domain.CommandTypeEvidenceCollect, "", "", domain.CommandPreconditions{}, domain.EncodeTicketCommandPayload(p))
	res := h.submitAndWait(env)
	if res.Status != domain.CommandCompleted {
		t.Fatalf("evidence.collect status=%s reason=%s", res.Status, res.ReasonCode)
	}
	var bundle domain.EvidenceBundleShape
	if err := json.Unmarshal(res.ResultJSON, &bundle); err != nil {
		t.Fatal(err)
	}
	if bundle.BundleID != "bundle_evidence" || bundle.TicketID != "ticket_evidence" {
		t.Fatalf("bundle identity: %+v", bundle)
	}
	// Two repos means two commit/diff evidence entries. The duplicated
	// repo_a root must not create a second worktree.
	if len(bundle.CommitEvidence) != 2 || len(bundle.DiffEvidence) != 2 {
		t.Fatalf("commit=%d diff=%d want 2 each", len(bundle.CommitEvidence), len(bundle.DiffEvidence))
	}
	for _, e := range bundle.CommitEvidence {
		if e.ExitCode != 0 || e.OutputRef == "" {
			t.Fatalf("commit evidence: %+v", e)
		}
	}
	if len(bundle.TestEvidence) != 2 || bundle.TestEvidence[0].Status != "passed" {
		t.Fatalf("test evidence: %+v", bundle.TestEvidence)
	}
	if bundle.Integrity.BundleDigest == "" || len(bundle.Integrity.ArtifactDigests) == 0 {
		t.Fatal("integrity missing")
	}
	// Raw artifacts are readable through the signed node read path.
	ref := bundle.CommitEvidence[0].OutputRef
	rr := h.readRequest(h.owner, domain.RequestKindEvidenceArtifact, ref, 5*time.Minute)
	data, err := h.node.GetEvidenceArtifact(context.Background(), rr, ref)
	if err != nil {
		t.Fatalf("artifact read: %v", err)
	}
	if _, ok := bundle.Integrity.ArtifactDigests[ref]; !ok {
		t.Fatalf("artifact ref %s missing from digests", ref)
	}
	// The artifact blob may be empty for git log with no new commits, but the
	// read path must still resolve it. A missing ref would return an error.
	_ = data
}
