package control

import (
	"context"
	"testing"

	"github.com/lemonade-app/lemonade/internal/domain"
	"github.com/lemonade-app/lemonade/internal/evidence"
)

// TestNodeSignedEvidenceIngest asserts that a registered node can forward its
// own collected bundle through the signed control command surface, while a
// node cannot ingest a bundle for an attempt assigned to another node.
func TestNodeSignedEvidenceIngest(t *testing.T) {
	e := newTicketTestEnv(t)
	node := newTestDevice(t, "node-ingest")
	reg := e.registerNode(e.owner, e.spaceID, node, "ingest node")
	nodeID := reg.NodeID
	t.Logf("node.id=%q reg.NodeID=%q", node.id, nodeID)

	created := e.mustCommand(t, domain.CommandTypeTicketCreate, domain.TicketCommandPayload{
		Title: "node evidence", RawGoal: "collect on node",
		AcceptanceCriteria: []domain.AcceptanceCriterion{{CriterionID: "crit-1", Text: "done"}},
		WorkspaceSpec:      &domain.WorkspaceSpec{Roots: []domain.WorkspaceRoot{{RepoID: "repo", PathPrefix: "app"}}},
		AllowedNodes:       []string{nodeID},
	})
	attempt := e.mustCommand(t, domain.CommandTypeAttemptCreate, domain.TicketCommandPayload{
		TicketID: created.TicketID, Slice: &domain.AttemptSlice{CriterionID: "crit-1"}, NodeID: nodeID,
	})

	bundle := goodBundle(created.TicketID, attempt.AttemptID)
	bundle.Generator = "node:" + nodeID
	bundle.Integrity.CollectedBy = "node:" + nodeID
	bundle.Integrity.BundleDigest = bundleDigestForTest(bundle)

	nodeCmd := e.command(t, node, domain.CommandTypeEvidenceIngest, domain.TicketCommandPayload{Bundle: &bundle})
	nodeCmd.Envelope.Actor.Kind = domain.SignerKindNode
	nodeCmd.Envelope.Actor.DeviceID = ""
	if err := domain.SignCommandEnvelope(node.edPriv, &nodeCmd.Envelope); err != nil {
		t.Fatalf("sign node command: %v", err)
	}
	got, err := e.svc.SubmitTicketCommand(context.Background(), nodeCmd)
	if err != nil {
		t.Fatalf("node evidence.ingest: %v", err)
	}
	if got.BundleID != bundle.BundleID || got.State != domain.BundleReady {
		t.Fatalf("ingest result = %+v", got)
	}

	foreign := goodBundle(created.TicketID, domain.NewAttemptID())
	foreign.Integrity.BundleDigest = bundleDigestForTest(foreign)
	foreignCmd := e.command(t, node, domain.CommandTypeEvidenceIngest, domain.TicketCommandPayload{Bundle: &foreign})
	foreignCmd.Envelope.Actor.Kind = domain.SignerKindNode
	foreignCmd.Envelope.Actor.DeviceID = ""
	if err := domain.SignCommandEnvelope(node.edPriv, &foreignCmd.Envelope); err != nil {
		t.Fatalf("sign foreign command: %v", err)
	}
	_, err = e.svc.SubmitTicketCommand(context.Background(), foreignCmd)
	if codeOf(t, err) != domain.CodeNodeOutOfScope {
		t.Fatalf("foreign node ingest code = %s, want %s", codeOf(t, err), domain.CodeNodeOutOfScope)
	}
}

func bundleDigestForTest(b domain.EvidenceBundleShape) string {
	return evidence.DigestBundle(&b)
}
