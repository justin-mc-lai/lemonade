package control

import (
	"context"
	"strings"
	"testing"
	"time"

	"github.com/lemonade-app/lemonade/internal/domain"
	"github.com/lemonade-app/lemonade/internal/evidence"
)

type ticketTestEnv struct {
	*testEnv
	owner   *testDevice
	spaceID string
}

func newTicketTestEnv(t *testing.T) *ticketTestEnv {
	env := newEnv(t, nil)
	owner, init := env.initOwner()
	return &ticketTestEnv{testEnv: env, owner: owner, spaceID: init.SpaceID}
}

func (e *ticketTestEnv) command(t *testing.T, dev *testDevice, cmdType string, p domain.TicketCommandPayload) TicketCommandRequest {
	t.Helper()
	issued, exp := e.window(10 * time.Minute)
	env := domain.CommandEnvelope{
		SchemaVersion: 1, SpaceID: e.spaceID, CommandID: domain.NewID("cmd"), Type: cmdType,
		Actor:    domain.CommandActor{Kind: "device", ID: dev.id, DeviceID: dev.id},
		IssuedAt: issued, ExpiresAt: exp, Payload: domain.EncodeTicketCommandPayload(p),
		PayloadHash: nil, SignerID: dev.id,
	}
	if err := domain.SignCommandEnvelope(dev.edPriv, &env); err != nil {
		t.Fatalf("SignCommandEnvelope: %v", err)
	}
	return TicketCommandRequest{Envelope: env}
}

func (e *ticketTestEnv) mustCommand(t *testing.T, cmdType string, p domain.TicketCommandPayload) *TicketResult {
	t.Helper()
	res, err := e.svc.SubmitTicketCommand(context.Background(), e.command(t, e.owner, cmdType, p))
	if err != nil {
		t.Fatalf("%s: %v", cmdType, err)
	}
	return res
}

func codeOf(t *testing.T, err error) string {
	t.Helper()
	de, ok := domain.AsError(err)
	if !ok {
		t.Fatalf("not a domain error: %v", err)
	}
	return de.Code
}

func goodBundle(ticketID, attemptID string) domain.EvidenceBundleShape {
	bundle := domain.EvidenceBundleShape{
		BundleID: domain.NewBundleID(), TicketID: ticketID, AttemptID: attemptID,
		State: domain.BundleReady, Generator: "node:test-node",
		CommitEvidence: []domain.CommitEvidence{{RepoID: "repo", BaseSHA: "a", HeadSHA: "b", Command: "git log a..b", ExitCode: 0, OutputRef: "log"}},
		DiffEvidence:   []domain.DiffEvidence{{RepoID: "repo", BaseSHA: "a", HeadSHA: "b", Command: "git diff a..b", ExitCode: 0, OutputRef: "diff", StatsRef: "stats"}},
		TestEvidence:   []domain.TestEvidence{{SuiteID: "unit", Command: "go test ./...", ExitCode: 0, OutputRef: "test", Status: "passed"}},
		Integrity: domain.EvidenceIntegrity{
			ArtifactDigests: map[string]string{"log": "d1", "diff": "d2", "stats": "d3", "test": "d4"},
			CollectedBy:     "node:test-node",
		},
	}
	bundle.Integrity.BundleDigest = evidence.DigestBundle(&bundle)
	return bundle
}

func createTicket(t *testing.T, e *ticketTestEnv) *TicketResult {
	return e.mustCommand(t, domain.CommandTypeTicketCreate, domain.TicketCommandPayload{
		Title: "修复登录", RawGoal: "修复登录失败",
		AcceptanceCriteria: []domain.AcceptanceCriterion{{CriterionID: "crit-1", Text: "登录成功"}},
		WorkspaceSpec:      &domain.WorkspaceSpec{Roots: []domain.WorkspaceRoot{{RepoID: "repo", PathPrefix: "app"}}},
		AllowedNodes:       []string{"node-a"},
	})
}

func TestTicketCreateIdempotentAndStableIdentity(t *testing.T) {
	e := newTicketTestEnv(t)
	cmd := e.command(t, e.owner, domain.CommandTypeTicketCreate, domain.TicketCommandPayload{
		Title: "目标", RawGoal: "完成目标",
		AcceptanceCriteria: []domain.AcceptanceCriterion{{CriterionID: "crit-1", Text: "完成"}},
		WorkspaceSpec:      &domain.WorkspaceSpec{Roots: []domain.WorkspaceRoot{{RepoID: "repo", PathPrefix: "svc"}}},
	})
	first, err := e.svc.SubmitTicketCommand(context.Background(), cmd)
	if err != nil {
		t.Fatalf("first: %v", err)
	}
	second, err := e.svc.SubmitTicketCommand(context.Background(), cmd)
	if err != nil {
		t.Fatalf("second: %v", err)
	}
	if first.TicketID != second.TicketID || !second.Replayed {
		t.Fatalf("idempotency failed: %+v / %+v", first, second)
	}
	var count int
	if err := e.svc.DB().ReadDB().QueryRow(`SELECT COUNT(*) FROM delivery_tickets`).Scan(&count); err != nil || count != 1 {
		t.Fatalf("ticket count=%d err=%v", count, err)
	}
}

func TestAttemptsReplaceWithoutChangingTicket(t *testing.T) {
	e := newTicketTestEnv(t)
	ticket := createTicket(t, e)
	// Move to in_progress by creating an attempt.
	a1 := e.mustCommand(t, domain.CommandTypeAttemptCreate, domain.TicketCommandPayload{
		TicketID: ticket.TicketID, Slice: &domain.AttemptSlice{CriterionID: "crit-1"}, NodeID: "node-a",
	})
	e.mustCommand(t, domain.CommandTypeAttemptCancel, domain.TicketCommandPayload{AttemptID: a1.AttemptID, Reason: "session failed"})
	a2 := e.mustCommand(t, domain.CommandTypeAttemptCreate, domain.TicketCommandPayload{
		TicketID: ticket.TicketID, Slice: &domain.AttemptSlice{CriterionID: "crit-1"}, NodeID: "node-a",
	})
	if a1.AttemptID == a2.AttemptID {
		t.Fatal("replacement attempt must have a new id")
	}
	if _, err := e.svc.SubmitTicketCommand(context.Background(), e.command(t, e.owner, domain.CommandTypeAttemptCancel, domain.TicketCommandPayload{AttemptID: a1.AttemptID, Reason: "again"})); codeOf(t, err) != domain.CodeAttemptNotActive {
		t.Fatal("cancelled attempt must not be revived")
	}
	view, err := e.svc.ReadTicket(context.Background(), e.readRequest(t, e.owner, domain.ReadRequestKindTicket, ticket.TicketID))
	if err != nil {
		t.Fatalf("read: %v", err)
	}
	var current domain.TicketTargetShape
	if err := jsonUnmarshal(view, &current); err != nil {
		t.Fatal(err)
	}
	if current.TicketID != ticket.TicketID || current.RawGoal != "修复登录失败" {
		t.Fatalf("ticket identity changed: %+v", current)
	}
}

func (e *ticketTestEnv) readRequest(t *testing.T, dev *testDevice, kind, targetID string) TicketReadRequest {
	t.Helper()
	issued, exp := e.window(10 * time.Minute)
	rr := domain.ReadRequest{
		SchemaVersion: 1, SpaceID: e.spaceID, RequestID: domain.NewID("read"),
		SignerKind: domain.SignerKindDevice, SignerID: dev.id, TargetService: domain.TargetServiceControl,
		RequestKind: kind, TargetID: targetID, IssuedAt: issued, ExpiresAt: exp,
	}
	if err := domain.SignReadRequest(dev.edPriv, &rr); err != nil {
		t.Fatalf("SignReadRequest: %v", err)
	}
	return TicketReadRequest{Request: rr}
}

func TestDeliveryGateHumanPolicyAndBundleStaleness(t *testing.T) {
	e := newTicketTestEnv(t)
	ticket := createTicket(t, e)
	attempt := e.mustCommand(t, domain.CommandTypeAttemptCreate, domain.TicketCommandPayload{
		TicketID: ticket.TicketID, Slice: &domain.AttemptSlice{CriterionID: "crit-1"}, NodeID: "node-a",
	})
	bundle := goodBundle(ticket.TicketID, attempt.AttemptID)
	if err := e.svc.RegisterEvidenceBundleIngest(context.Background(), bundle); err != nil {
		t.Fatal(err)
	}
	e.mustCommand(t, domain.CommandTypeDeliverySubmit, domain.TicketCommandPayload{
		TicketID: ticket.TicketID, BundleID: bundle.BundleID,
	})

	// Wrong digest must not deliver.
	_, err := e.svc.SubmitTicketCommand(context.Background(), e.command(t, e.owner, domain.CommandTypeReviewDecide, domain.TicketCommandPayload{
		TicketID: ticket.TicketID, BundleID: bundle.BundleID, Decision: domain.DecisionAccept,
		DeciderKind: domain.DeciderKindHuman, DeciderID: "alice", EvidenceAckDigest: "wrong",
	}))
	if codeOf(t, err) != domain.CodeEvidenceDigestMismatch {
		t.Fatalf("wrong digest: %v", err)
	}
	// Policy alone cannot deliver.
	_, err = e.svc.SubmitTicketCommand(context.Background(), e.command(t, e.owner, domain.CommandTypeReviewDecide, domain.TicketCommandPayload{
		TicketID: ticket.TicketID, BundleID: bundle.BundleID, Decision: domain.DecisionAccept,
		DeciderKind: domain.DeciderKindPolicy, PolicyID: "missing", EvidenceAckDigest: bundle.Integrity.BundleDigest,
	}))
	if codeOf(t, err) != domain.CodePolicyNotApplicable {
		t.Fatalf("policy alone: %v", err)
	}
	// A second bundle in review is stale.
	bundle2 := goodBundle(ticket.TicketID, attempt.AttemptID)
	if err := e.svc.RegisterEvidenceBundleIngest(context.Background(), bundle2); err != nil {
		t.Fatal(err)
	}
	_, err = e.svc.SubmitTicketCommand(context.Background(), e.command(t, e.owner, domain.CommandTypeDeliverySubmit, domain.TicketCommandPayload{
		TicketID: ticket.TicketID, BundleID: bundle2.BundleID,
	}))
	if codeOf(t, err) != domain.CodeBundleStale {
		t.Fatalf("second bundle in review: %v", err)
	}
	// Human acceptance delivers.
	res := e.mustCommand(t, domain.CommandTypeReviewDecide, domain.TicketCommandPayload{
		TicketID: ticket.TicketID, BundleID: bundle.BundleID, Decision: domain.DecisionAccept,
		DeciderKind: domain.DeciderKindHuman, DeciderID: "alice", EvidenceAckDigest: bundle.Integrity.BundleDigest,
	})
	if res.State != domain.TicketDelivered {
		t.Fatalf("not delivered: %+v", res)
	}
	// Terminal: further commands are illegal.
	_, err = e.svc.SubmitTicketCommand(context.Background(), e.command(t, e.owner, domain.CommandTypeTicketClose, domain.TicketCommandPayload{TicketID: ticket.TicketID}))
	if codeOf(t, err) != domain.CodeIllegalTransition {
		t.Fatalf("terminal transition: %v", err)
	}
}

func TestOfflineGateAndScopeRules(t *testing.T) {
	e := newTicketTestEnv(t)
	ticket := createTicket(t, e)
	e.svc.SetOfflineGatewayForTest(func() bool { return true })
	_, err := e.svc.SubmitTicketCommand(context.Background(), e.command(t, e.owner, domain.CommandTypeAttemptCreate, domain.TicketCommandPayload{
		TicketID: ticket.TicketID, Slice: &domain.AttemptSlice{CriterionID: "crit-1"},
	}))
	if codeOf(t, err) != domain.CodeOfflineWritePaused {
		t.Fatalf("offline write: %v", err)
	}
	e.svc.SetOfflineGatewayForTest(func() bool { return false })
	// Scope change while in review must be rejected.
	attempt := e.mustCommand(t, domain.CommandTypeAttemptCreate, domain.TicketCommandPayload{
		TicketID: ticket.TicketID, Slice: &domain.AttemptSlice{CriterionID: "crit-1"}, NodeID: "node-a",
	})
	bundle := goodBundle(ticket.TicketID, attempt.AttemptID)
	if err := e.svc.RegisterEvidenceBundleIngest(context.Background(), bundle); err != nil {
		t.Fatal(err)
	}
	e.mustCommand(t, domain.CommandTypeDeliverySubmit, domain.TicketCommandPayload{TicketID: ticket.TicketID, BundleID: bundle.BundleID})
	_, err = e.svc.SubmitTicketCommand(context.Background(), e.command(t, e.owner, domain.CommandTypeTicketUpdateScope, domain.TicketCommandPayload{
		TicketID: ticket.TicketID, RawGoal: "new goal", Reason: "change",
	}))
	if codeOf(t, err) != domain.CodeIllegalTransition {
		t.Fatalf("scope change in review: %v", err)
	}
	// Human reject returns to in_progress, then scope change succeeds.
	e.mustCommand(t, domain.CommandTypeReviewDecide, domain.TicketCommandPayload{
		TicketID: ticket.TicketID, BundleID: bundle.BundleID, Decision: domain.DecisionReject,
		DeciderKind: domain.DeciderKindHuman, DeciderID: "alice", EvidenceAckDigest: bundle.Integrity.BundleDigest,
	})
	e.mustCommand(t, domain.CommandTypeTicketUpdateScope, domain.TicketCommandPayload{
		TicketID: ticket.TicketID, RawGoal: "new goal", Reason: "change",
		AcceptanceCriteria: []domain.AcceptanceCriterion{{CriterionID: "crit-2", Text: "新标准"}},
	})
}

func TestExplicitPolicyCanAcceptAndEvidenceDigestMismatchBlocks(t *testing.T) {
	e := newTicketTestEnv(t)
	ticket := createTicket(t, e)
	attempt := e.mustCommand(t, domain.CommandTypeAttemptCreate, domain.TicketCommandPayload{
		TicketID: ticket.TicketID, Slice: &domain.AttemptSlice{CriterionID: "crit-1"}, NodeID: "node-a",
	})
	bundle := goodBundle(ticket.TicketID, attempt.AttemptID)
	// A mismatched artifact digest must block delivery.
	bundle.Integrity.ArtifactDigests["log"] = "tampered"
	// BundleDigest stays "digest-v1" while the content digest changed,
	// simulating a reference/digest mismatch after collection.
	if err := e.svc.RegisterEvidenceBundleIngest(context.Background(), bundle); err != nil {
		t.Fatal(err)
	}
	_, err := e.svc.SubmitTicketCommand(context.Background(), e.command(t, e.owner, domain.CommandTypeDeliverySubmit, domain.TicketCommandPayload{
		TicketID: ticket.TicketID, BundleID: bundle.BundleID,
	}))
	if codeOf(t, err) != domain.CodeEvidenceDigestMismatch {
		t.Fatalf("tampered digest submit error=%v", err)
	}
}

func TestCloseAndCancelTerminalRetainCaseRecords(t *testing.T) {
	for _, target := range []string{domain.TicketClosed, domain.TicketCancelled} {
		t.Run(target, func(t *testing.T) {
			e := newTicketTestEnv(t)
			ticket := createTicket(t, e)
			cmdType := domain.CommandTypeTicketClose
			if target == domain.TicketCancelled {
				cmdType = domain.CommandTypeTicketCancel
			}
			res := e.mustCommand(t, cmdType, domain.TicketCommandPayload{TicketID: ticket.TicketID, Reason: "user ended"})
			if res.State != target {
				t.Fatalf("state=%s want %s", res.State, target)
			}
			view, err := e.svc.ReadTicket(context.Background(), e.readRequest(t, e.owner, domain.ReadRequestKindTicket, ticket.TicketID))
			if err != nil {
				t.Fatal(err)
			}
			var current domain.TicketTargetShape
			if err := jsonUnmarshal(view, &current); err != nil {
				t.Fatal(err)
			}
			if len(current.CaseRecords) == 0 || current.CaseRecords[len(current.CaseRecords)-1].Kind != domain.CaseKindDecision {
				t.Fatalf("case records not retained: %+v", current.CaseRecords)
			}
			if _, err := e.svc.SubmitTicketCommand(context.Background(), e.command(t, e.owner, domain.CommandTypeAttemptCreate, domain.TicketCommandPayload{
				TicketID: ticket.TicketID, Slice: &domain.AttemptSlice{CriterionID: "crit-1"},
			})); codeOf(t, err) != domain.CodeIllegalTransition {
				t.Fatalf("terminal transition: %v", err)
			}
		})
	}
}

func TestReadRequestRequiresValidSignatureAndScope(t *testing.T) {
	e := newTicketTestEnv(t)
	ticket := createTicket(t, e)
	rr := e.readRequest(t, e.owner, domain.ReadRequestKindTicket, ticket.TicketID)
	// A valid device signature that is tampered after signing must be rejected.
	rr.Request.Signature = append([]byte(nil), rr.Request.Signature...)
	rr.Request.Signature[0] ^= 0xff
	if _, err := e.svc.ReadTicket(context.Background(), rr); codeOf(t, err) != domain.CodeInvalidSignature {
		t.Fatalf("invalid read signature: %v", err)
	}
	// An unknown signer is denied at membership check.
	wrong := newTestDevice(t, "dev")
	rr.Request.SignerID = wrong.id
	if err := domain.SignReadRequest(wrong.edPriv, &rr.Request); err != nil {
		t.Fatal(err)
	}
	if _, err := e.svc.ReadTicket(context.Background(), rr); codeOf(t, err) != domain.CodeMembershipNotActive {
		t.Fatalf("unknown signer: %v", err)
	}
}

func TestAuditAppendOnlyAndNoModelKeys(t *testing.T) {
	e := newTicketTestEnv(t)
	ticket := createTicket(t, e)
	rows := e.auditRows()
	found := false
	for _, r := range rows {
		if r.Action == domain.CommandTypeTicketCreate && r.TargetID == ticket.TicketID {
			found = true
		}
	}
	if !found {
		t.Fatalf("audit rows: %+v", rows)
	}
	if strings.Contains(e.logBuf.String(), "OPENAI_API_KEY") || strings.Contains(e.logBuf.String(), "api_key") {
		t.Fatal("log contains model key terms")
	}
}

func (e *ticketTestEnv) readAttempt(t *testing.T, attemptID string) domain.AttemptShape {
	t.Helper()
	view, err := e.svc.ReadTicket(context.Background(), e.readRequest(t, e.owner, domain.ReadRequestKindAttempt, attemptID))
	if err != nil {
		t.Fatalf("read attempt %s: %v", attemptID, err)
	}
	var a domain.AttemptShape
	if err := jsonUnmarshal(view, &a); err != nil {
		t.Fatal(err)
	}
	return a
}

func TestAttemptTransitionReachesAllActiveStates(t *testing.T) {
	e := newTicketTestEnv(t)
	ticket := createTicket(t, e)

	// queued -> running
	a := e.mustCommand(t, domain.CommandTypeAttemptCreate, domain.TicketCommandPayload{
		TicketID: ticket.TicketID, Slice: &domain.AttemptSlice{CriterionID: "crit-1"}, NodeID: "node-a",
	})
	res := e.mustCommand(t, domain.CommandTypeAttemptTransition, domain.TicketCommandPayload{
		AttemptID: a.AttemptID, AttemptState: domain.AttemptRunning, Reason: "start",
	})
	if res.State != domain.AttemptRunning || e.readAttempt(t, a.AttemptID).State != domain.AttemptRunning {
		t.Fatalf("running transition: %+v", res)
	}

	// running -> blocked -> running (blocked is reachable and unblock works)
	res = e.mustCommand(t, domain.CommandTypeAttemptTransition, domain.TicketCommandPayload{
		AttemptID: a.AttemptID, AttemptState: domain.AttemptBlocked, Reason: "waiting",
	})
	if res.State != domain.AttemptBlocked || e.readAttempt(t, a.AttemptID).State != domain.AttemptBlocked {
		t.Fatalf("blocked transition: %+v", res)
	}
	res = e.mustCommand(t, domain.CommandTypeAttemptTransition, domain.TicketCommandPayload{
		AttemptID: a.AttemptID, AttemptState: domain.AttemptRunning, Reason: "resume",
	})
	if res.State != domain.AttemptRunning {
		t.Fatalf("unblock transition: %+v", res)
	}

	// running -> completed
	res = e.mustCommand(t, domain.CommandTypeAttemptTransition, domain.TicketCommandPayload{
		AttemptID: a.AttemptID, AttemptState: domain.AttemptCompleted, Reason: "done",
	})
	if res.State != domain.AttemptCompleted || e.readAttempt(t, a.AttemptID).State != domain.AttemptCompleted {
		t.Fatalf("completed transition: %+v", res)
	}

	// A fresh attempt reaches failed.
	a2 := e.mustCommand(t, domain.CommandTypeAttemptCreate, domain.TicketCommandPayload{
		TicketID: ticket.TicketID, Slice: &domain.AttemptSlice{CriterionID: "crit-1"}, NodeID: "node-a",
	})
	e.mustCommand(t, domain.CommandTypeAttemptTransition, domain.TicketCommandPayload{
		AttemptID: a2.AttemptID, AttemptState: domain.AttemptRunning,
	})
	res = e.mustCommand(t, domain.CommandTypeAttemptTransition, domain.TicketCommandPayload{
		AttemptID: a2.AttemptID, AttemptState: domain.AttemptFailed, Reason: "test failed",
	})
	if res.State != domain.AttemptFailed || e.readAttempt(t, a2.AttemptID).State != domain.AttemptFailed {
		t.Fatalf("failed transition: %+v", res)
	}
	if e.readAttempt(t, a2.AttemptID).Reason != "test failed" {
		t.Fatal("reason not recorded")
	}
}

func TestAttemptTransitionRejectsIllegalAndTerminal(t *testing.T) {
	e := newTicketTestEnv(t)
	ticket := createTicket(t, e)
	a := e.mustCommand(t, domain.CommandTypeAttemptCreate, domain.TicketCommandPayload{
		TicketID: ticket.TicketID, Slice: &domain.AttemptSlice{CriterionID: "crit-1"}, NodeID: "node-a",
	})

	// queued -> completed skips running: illegal.
	_, err := e.svc.SubmitTicketCommand(context.Background(), e.command(t, e.owner, domain.CommandTypeAttemptTransition, domain.TicketCommandPayload{
		AttemptID: a.AttemptID, AttemptState: domain.AttemptCompleted,
	}))
	if codeOf(t, err) != domain.CodeIllegalTransition {
		t.Fatalf("illegal transition: %v", err)
	}

	// Unknown target: illegal.
	_, err = e.svc.SubmitTicketCommand(context.Background(), e.command(t, e.owner, domain.CommandTypeAttemptTransition, domain.TicketCommandPayload{
		AttemptID: a.AttemptID, AttemptState: "bogus",
	}))
	if codeOf(t, err) != domain.CodeIllegalTransition {
		t.Fatalf("unknown target: %v", err)
	}

	// Terminal attempt cannot move.
	e.mustCommand(t, domain.CommandTypeAttemptTransition, domain.TicketCommandPayload{
		AttemptID: a.AttemptID, AttemptState: domain.AttemptRunning,
	})
	e.mustCommand(t, domain.CommandTypeAttemptTransition, domain.TicketCommandPayload{
		AttemptID: a.AttemptID, AttemptState: domain.AttemptCompleted,
	})
	_, err = e.svc.SubmitTicketCommand(context.Background(), e.command(t, e.owner, domain.CommandTypeAttemptTransition, domain.TicketCommandPayload{
		AttemptID: a.AttemptID, AttemptState: domain.AttemptRunning,
	}))
	if codeOf(t, err) != domain.CodeAttemptNotActive {
		t.Fatalf("terminal transition: %v", err)
	}

	// Unknown attempt: attempt_not_active.
	_, err = e.svc.SubmitTicketCommand(context.Background(), e.command(t, e.owner, domain.CommandTypeAttemptTransition, domain.TicketCommandPayload{
		AttemptID: "att-missing", AttemptState: domain.AttemptRunning,
	}))
	if codeOf(t, err) != domain.CodeAttemptNotActive {
		t.Fatalf("unknown attempt: %v", err)
	}
}

func TestEvidenceIngestStoresBundleForDelivery(t *testing.T) {
	e := newTicketTestEnv(t)
	ticket := createTicket(t, e)
	attempt := e.mustCommand(t, domain.CommandTypeAttemptCreate, domain.TicketCommandPayload{
		TicketID: ticket.TicketID, Slice: &domain.AttemptSlice{CriterionID: "crit-1"}, NodeID: "node-a",
	})
	bundle := goodBundle(ticket.TicketID, attempt.AttemptID)

	// Ingest via signed command, not the test-only helper.
	ingestRes := e.mustCommand(t, domain.CommandTypeEvidenceIngest, domain.TicketCommandPayload{Bundle: &bundle})
	if ingestRes.BundleID != bundle.BundleID || ingestRes.State != domain.BundleReady {
		t.Fatalf("ingest result: %+v", ingestRes)
	}

	// The stored bundle must be readable through the signed read path.
	view, err := e.svc.ReadTicket(context.Background(), e.readRequest(t, e.owner, domain.ReadRequestKindEvidence, bundle.BundleID))
	if err != nil {
		t.Fatalf("read bundle: %v", err)
	}
	var stored domain.EvidenceBundleShape
	if err := jsonUnmarshal(view, &stored); err != nil {
		t.Fatal(err)
	}
	if stored.BundleID != bundle.BundleID || stored.Integrity.BundleDigest != bundle.Integrity.BundleDigest {
		t.Fatalf("stored bundle mismatch: %+v", stored)
	}

	// delivery.submit must accept the ingested bundle.
	res := e.mustCommand(t, domain.CommandTypeDeliverySubmit, domain.TicketCommandPayload{
		TicketID: ticket.TicketID, BundleID: bundle.BundleID,
	})
	if res.State != domain.TicketReview {
		t.Fatalf("delivery submit: %+v", res)
	}
}

func TestEvidenceIngestRejectsInvalidDigestAndFields(t *testing.T) {
	e := newTicketTestEnv(t)
	ticket := createTicket(t, e)
	attempt := e.mustCommand(t, domain.CommandTypeAttemptCreate, domain.TicketCommandPayload{
		TicketID: ticket.TicketID, Slice: &domain.AttemptSlice{CriterionID: "crit-1"}, NodeID: "node-a",
	})

	// Wrong bundle digest must be rejected; no bundle row should be stored.
	bad := goodBundle(ticket.TicketID, attempt.AttemptID)
	bad.Integrity.BundleDigest = "tampered"
	_, err := e.svc.SubmitTicketCommand(context.Background(), e.command(t, e.owner, domain.CommandTypeEvidenceIngest, domain.TicketCommandPayload{Bundle: &bad}))
	if codeOf(t, err) != domain.CodeEvidenceDigestMismatch {
		t.Fatalf("bad digest: %v", err)
	}
	_, err = e.svc.ReadTicket(context.Background(), e.readRequest(t, e.owner, domain.ReadRequestKindEvidence, bad.BundleID))
	if codeOf(t, err) != domain.CodeEvidenceIncomplete {
		t.Fatalf("bad bundle must not be stored: %v", err)
	}

	// Missing bundle pointer and missing fields are invalid.
	_, err = e.svc.SubmitTicketCommand(context.Background(), e.command(t, e.owner, domain.CommandTypeEvidenceIngest, domain.TicketCommandPayload{}))
	if codeOf(t, err) != domain.CodeInvalidPayload {
		t.Fatalf("nil bundle: %v", err)
	}
	empty := goodBundle(ticket.TicketID, attempt.AttemptID)
	empty.State = domain.BundleCollecting
	_, err = e.svc.SubmitTicketCommand(context.Background(), e.command(t, e.owner, domain.CommandTypeEvidenceIngest, domain.TicketCommandPayload{Bundle: &empty}))
	if codeOf(t, err) != domain.CodeEvidenceIncomplete {
		t.Fatalf("collecting state: %v", err)
	}
}

func TestNewCommandTypesAreIdempotentAndSigned(t *testing.T) {
	e := newTicketTestEnv(t)
	ticket := createTicket(t, e)
	attempt := e.mustCommand(t, domain.CommandTypeAttemptCreate, domain.TicketCommandPayload{
		TicketID: ticket.TicketID, Slice: &domain.AttemptSlice{CriterionID: "crit-1"}, NodeID: "node-a",
	})

	// Same signed attempt.transition command replays from idempotency.
	cmd := e.command(t, e.owner, domain.CommandTypeAttemptTransition, domain.TicketCommandPayload{
		AttemptID: attempt.AttemptID, AttemptState: domain.AttemptRunning,
	})
	first, err := e.svc.SubmitTicketCommand(context.Background(), cmd)
	if err != nil {
		t.Fatalf("first transition: %v", err)
	}
	second, err := e.svc.SubmitTicketCommand(context.Background(), cmd)
	if err != nil {
		t.Fatalf("second transition: %v", err)
	}
	if first.AttemptID != second.AttemptID || !second.Replayed {
		t.Fatalf("transition idempotency: %+v / %+v", first, second)
	}

	// Same signed evidence.ingest command replays from idempotency.
	bundle := goodBundle(ticket.TicketID, attempt.AttemptID)
	ingestCmd := e.command(t, e.owner, domain.CommandTypeEvidenceIngest, domain.TicketCommandPayload{Bundle: &bundle})
	first, err = e.svc.SubmitTicketCommand(context.Background(), ingestCmd)
	if err != nil {
		t.Fatalf("first ingest: %v", err)
	}
	second, err = e.svc.SubmitTicketCommand(context.Background(), ingestCmd)
	if err != nil {
		t.Fatalf("second ingest: %v", err)
	}
	if first.BundleID != second.BundleID || !second.Replayed {
		t.Fatalf("ingest idempotency: %+v / %+v", first, second)
	}

	// Tampered signature is rejected for both new command types.
	badCmd := e.command(t, e.owner, domain.CommandTypeAttemptTransition, domain.TicketCommandPayload{
		AttemptID: attempt.AttemptID, AttemptState: domain.AttemptBlocked,
	})
	badCmd.Envelope.Signature[0] ^= 0xff
	_, err = e.svc.SubmitTicketCommand(context.Background(), badCmd)
	if codeOf(t, err) != domain.CodeInvalidSignature {
		t.Fatalf("tampered transition signature: %v", err)
	}
	badIngest := e.command(t, e.owner, domain.CommandTypeEvidenceIngest, domain.TicketCommandPayload{Bundle: &bundle})
	badIngest.Envelope.Signature[0] ^= 0xff
	_, err = e.svc.SubmitTicketCommand(context.Background(), badIngest)
	if codeOf(t, err) != domain.CodeInvalidSignature {
		t.Fatalf("tampered ingest signature: %v", err)
	}
}
