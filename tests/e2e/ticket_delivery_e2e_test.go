package e2e

import (
	"context"
	"encoding/json"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/lemonade-app/lemonade/internal/client"
	"github.com/lemonade-app/lemonade/internal/domain"
	"github.com/lemonade-app/lemonade/internal/evidence"
)

// TestTicketDeliveryRealControlFlow drives the real control process over its
// signed RPC surface. It asserts stable target identity across attempts,
// evidence-gated delivery, and the explicit human decision gate.
func TestTicketDeliveryRealControlFlow(t *testing.T) {
	tmp := shortDir(t)
	startControl(t, tmp)
	sock := filepath.Join(tmp, "control.sock")
	ctrl := client.DialControl(sock)
	ident := newIdentity(t, filepath.Join(tmp, "ticket-keys"), "dev_ticket_owner")
	initRes := mustInitSpace(t, ctrl, ident, "Ticket Home")
	spaceID := initRes.GetSpaceId()
	nodeID := "node-ticket-evidence"
	mustRegisterNode(t, ctrl, ident, spaceID, nodeID, filepath.Join(tmp, "ticket-node-keys"), "Ticket Evidence Node")
	nodeIdent := newIdentity(t, filepath.Join(tmp, "ticket-node-keys"), nodeID)
	ctx := context.Background()

	now := time.Now()
	issued, expires := now.UnixMilli(), now.Add(10*time.Minute).UnixMilli()
	create := client.TicketCommandInput{
		CommandID: domain.NewID("cmd"), Type: domain.CommandTypeTicketCreate, SpaceID: spaceID,
		Payload: domain.TicketCommandPayload{
			Title: "登录修复", RawGoal: "让用户能登录",
			AcceptanceCriteria: []domain.AcceptanceCriterion{{CriterionID: "crit-1", Text: "登录成功"}},
			WorkspaceSpec:      &domain.WorkspaceSpec{Roots: []domain.WorkspaceRoot{{RepoID: "repo", PathPrefix: "app"}}},
			AllowedNodes:       []string{nodeID},
		},
		IssuedAt: issued, ExpiresAt: expires,
	}
	created, err := ctrl.SubmitTicketCommand(ctx, ident, create)
	if err != nil {
		t.Fatalf("ticket.create: %v", err)
	}
	replayed, err := ctrl.SubmitTicketCommand(ctx, ident, create)
	if err != nil || replayed.TicketID != created.TicketID || !replayed.Replayed {
		t.Fatalf("replay: %+v err=%v", replayed, err)
	}

	attempt := submitTicketCommand(t, ctx, ctrl, ident, spaceID, domain.CommandTypeAttemptCreate, domain.TicketCommandPayload{
		TicketID: created.TicketID, Slice: &domain.AttemptSlice{CriterionID: "crit-1"}, NodeID: nodeID,
	})
	_ = submitTicketCommand(t, ctx, ctrl, ident, spaceID, domain.CommandTypeAttemptCancel, domain.TicketCommandPayload{
		AttemptID: attempt.AttemptID, Reason: "session failed",
	})
	_ = submitTicketCommand(t, ctx, ctrl, ident, spaceID, domain.CommandTypeAttemptCreate, domain.TicketCommandPayload{
		TicketID: created.TicketID, Slice: &domain.AttemptSlice{CriterionID: "crit-1"}, NodeID: nodeID,
	})

	view, err := ctrl.ReadTicket(ctx, ident, spaceID, domain.ReadRequestKindTicket, created.TicketID, issued, expires)
	if err != nil {
		t.Fatalf("read ticket: %v", err)
	}
	var ticket domain.TicketTargetShape
	if err := json.Unmarshal(view, &ticket); err != nil {
		t.Fatal(err)
	}
	if ticket.TicketID != created.TicketID || ticket.RawGoal != "让用户能登录" {
		t.Fatalf("identity changed: %+v", ticket)
	}

	bundleID := domain.NewBundleID()
	bundleDigest := ingestBundle(t, ctx, ctrl, nodeIdent, spaceID, bundleID, created.TicketID, attempt.AttemptID)
	if _, err := ctrl.SubmitDelivery(ctx, ident, spaceID, created.TicketID, bundleID); err != nil {
		t.Fatalf("delivery.submit: %v", err)
	}
	_, err = ctrl.SubmitTicketCommand(ctx, ident, client.TicketCommandInput{
		CommandID: domain.NewID("cmd"), Type: domain.CommandTypeReviewDecide, SpaceID: spaceID,
		Payload: domain.TicketCommandPayload{
			TicketID: created.TicketID, BundleID: bundleID, Decision: domain.DecisionAccept,
			DeciderKind: domain.DeciderKindHuman, DeciderID: "human", EvidenceAckDigest: "wrong",
		}, IssuedAt: issued, ExpiresAt: expires,
	})
	if err == nil || !strings.Contains(err.Error(), domain.CodeEvidenceDigestMismatch) {
		t.Fatalf("digest mismatch must block delivery, got %v", err)
	}
	res := submitTicketCommand(t, ctx, ctrl, ident, spaceID, domain.CommandTypeReviewDecide, domain.TicketCommandPayload{
		TicketID: created.TicketID, BundleID: bundleID, Decision: domain.DecisionAccept,
		DeciderKind: domain.DeciderKindHuman, DeciderID: "human", EvidenceAckDigest: bundleDigest,
	})
	if res.State != domain.TicketDelivered {
		t.Fatalf("not delivered: %+v", res)
	}
}

func submitTicketCommand(t *testing.T, ctx context.Context, ctrl *client.Control, ident *client.Identity, spaceID, kind string, p domain.TicketCommandPayload) *client.TicketResult {
	t.Helper()
	now := time.Now()
	res, err := ctrl.SubmitTicketCommand(ctx, ident, client.TicketCommandInput{
		CommandID: domain.NewID("cmd"), Type: kind, SpaceID: spaceID, Payload: p,
		IssuedAt: now.UnixMilli(), ExpiresAt: now.Add(10 * time.Minute).UnixMilli(),
	})
	if err != nil {
		t.Fatalf("%s: %v", kind, err)
	}
	return res
}

// ingestBundle submits a signed evidence.ingest command through the production
// control client surface. It replaces the old raw-SQL bypass: control verifies
// the digest and writes the bundle in the same transaction as its audit row.
func ingestBundle(t *testing.T, ctx context.Context, ctrl *client.Control, ident *client.Identity, spaceID, bundleID, ticketID, attemptID string) string {
	t.Helper()
	bundle := domain.EvidenceBundleShape{
		BundleID: bundleID, TicketID: ticketID, AttemptID: attemptID,
		State: domain.BundleReady, Generator: "node:e2e",
		CommitEvidence: []domain.CommitEvidence{{RepoID: "repo", ExitCode: 0, OutputRef: "log"}},
		DiffEvidence:   []domain.DiffEvidence{{RepoID: "repo", ExitCode: 0, OutputRef: "diff", StatsRef: "stats"}},
		TestEvidence:   []domain.TestEvidence{{Status: "passed", ExitCode: 0, OutputRef: "test"}},
		Integrity: domain.EvidenceIntegrity{
			ArtifactDigests: map[string]string{"log": "d", "diff": "d", "stats": "d", "test": "d"},
			CollectedBy:     "node:e2e",
		},
	}
	bundle.Integrity.BundleDigest = evidence.DigestBundle(&bundle)
	res, err := ctrl.SubmitEvidenceBundle(ctx, ident, spaceID, bundle)
	if err != nil {
		t.Fatalf("evidence.ingest: %v", err)
	}
	if res.BundleID != bundleID || res.State != domain.BundleReady {
		t.Fatalf("ingest result: %+v", res)
	}
	return bundle.Integrity.BundleDigest
}
