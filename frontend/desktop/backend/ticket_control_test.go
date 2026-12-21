package desktop

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/lemonade-app/lemonade/internal/client"
	"github.com/lemonade-app/lemonade/internal/domain"
)

// fakeTicketControl is a signed control client double. It records exactly what
// crossed the boundary and returns the two signed reads the goal-review view
// depends on. It intentionally knows nothing about HTTP or view models.
type fakeTicketControl struct {
	ticket   domain.TicketTargetShape
	bundle   domain.EvidenceBundleShape
	submits  []client.TicketCommandInput
	readErr  error
	writeErr error
	// readTargets records the actual target ID for each signed read so tests can
	// prove the reader used the bundle reference, not the ticket ID.
	readTargets map[string][]string
	attempts    []string
	// attemptShapes overrides the default attempt read payload per attempt id.
	attemptShapes map[string]domain.AttemptShape
}

func (f *fakeTicketControl) ReadTicket(_ context.Context, _ *client.Identity, _ string, kind, targetID string, _, _ int64) ([]byte, error) {
	if f.readErr != nil {
		return nil, f.readErr
	}
	if f.readTargets == nil {
		f.readTargets = make(map[string][]string)
	}
	f.readTargets[kind] = append(f.readTargets[kind], targetID)
	switch kind {
	case domain.ReadRequestKindTicket:
		return json.Marshal(f.ticket)
	case domain.ReadRequestKindEvidence:
		return json.Marshal(f.bundle)
	case domain.ReadRequestKindTicketList:
		tickets := []map[string]any{}
		if f.ticket.TicketID != "" {
			attemptIDs := f.attempts
			if attemptIDs == nil {
				attemptIDs = []string{}
			}
			tickets = append(tickets, map[string]any{"ticket_id": f.ticket.TicketID, "attempt_ids": attemptIDs})
		}
		return json.Marshal(map[string]any{"tickets": tickets})
	case domain.ReadRequestKindAttempt:
		if shape, ok := f.attemptShapes[targetID]; ok {
			return json.Marshal(shape)
		}
		if f.ticket.TicketID == "" {
			return nil, domain.Err(domain.CodeTicketNotFound)
		}
		return json.Marshal(domain.AttemptShape{AttemptID: targetID, TicketID: f.ticket.TicketID})
	default:
		return nil, domain.Err(domain.CodeNotFound)
	}
}

func (f *fakeTicketControl) SubmitTicketCommand(_ context.Context, _ *client.Identity, in client.TicketCommandInput) (*client.TicketResult, error) {
	if f.writeErr != nil {
		return nil, f.writeErr
	}
	f.submits = append(f.submits, in)
	return &client.TicketResult{TicketID: "tkt_from_create", State: domain.TicketOpen}, nil
}

func testGoalReviewApp(ctrl *fakeTicketControl) *App {
	builder := &Builder{}
	app := NewApp(builder, nil, nil, "space", nil, http.FileServer(http.Dir("assets")))
	app.SetTicketControl(ctrl, testIdentityForApp(), "space")
	app.SetCurrentTicketID("tkt_1")
	return app
}

func testIdentityForApp() *client.Identity {
	edPub, edPriv, _ := domain.GenerateEd25519()
	xPriv, xPub, _ := domain.GenerateX25519()
	return &client.Identity{ID: "dev_review", EdPriv: edPriv, EdPub: edPub, XPriv: xPriv, XPub: xPub}
}

func TestGoalReviewGETWithRealReaderReturnsReviewView(t *testing.T) {
	ctrl := &fakeTicketControl{
		ticket: domain.TicketTargetShape{TicketID: "tkt_1", State: domain.TicketReview, RawGoal: "修复登录",
			Delivery: domain.DeliveryRecord{BundleRef: "bnd_1"}},
		bundle: domain.EvidenceBundleShape{BundleID: "bnd_1", State: domain.BundleReady,
			TestEvidence: []domain.TestEvidence{{Status: "passed"}},
			Integrity:    domain.EvidenceIntegrity{BundleDigest: "digest-abc"}},
	}
	app := testGoalReviewApp(ctrl)
	rec := httptest.NewRecorder()
	app.Handler().ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/api/goal-review", nil))
	if rec.Code != http.StatusOK {
		t.Fatalf("status=%d", rec.Code)
	}
	var view TicketReviewView
	if err := json.Unmarshal(rec.Body.Bytes(), &view); err != nil {
		t.Fatal(err)
	}
	if view.Status != StatusInProgress || view.Goal != "修复登录" || len(view.Steps) != 4 {
		t.Fatalf("unexpected review view: %+v", view)
	}
	if view.NextAction.Kind != "review_accept" || view.Evidence == nil || len(view.Evidence.Tests) != 1 {
		t.Fatalf("review action or evidence missing: %+v", view)
	}
}

// bundleKeyedFake is a control double that stores evidence by bundle ID, the
// same key the production control read uses. A read with the ticket ID returns
// not found, so the reviewer sees no evidence until the reader passes the real
// bundle reference.
type bundleKeyedFake struct {
	fakeTicketControl
}

func (f *bundleKeyedFake) ReadTicket(_ context.Context, _ *client.Identity, _ string, kind, targetID string, _, _ int64) ([]byte, error) {
	if f.readErr != nil {
		return nil, f.readErr
	}
	if f.readTargets == nil {
		f.readTargets = make(map[string][]string)
	}
	f.readTargets[kind] = append(f.readTargets[kind], targetID)
	switch kind {
	case domain.ReadRequestKindTicket:
		if targetID != f.ticket.TicketID {
			return nil, domain.Err(domain.CodeTicketNotFound)
		}
		return json.Marshal(f.ticket)
	case domain.ReadRequestKindEvidence:
		if targetID != f.bundle.BundleID {
			return nil, domain.Err(domain.CodeEvidenceIncomplete)
		}
		return json.Marshal(f.bundle)
	default:
		return nil, domain.Err(domain.CodeNotFound)
	}
}

// TestControlTicketReaderUsesBundleRefForEvidence fails when the reader passes
// the ticket ID to the evidence read. The production control read keys bundles
// by bundle_id, so a ticket-ID read returns evidence_incomplete and the desktop
// review view has no evidence to show.
func TestControlTicketReaderUsesBundleRefForEvidence(t *testing.T) {
	ctrl := &bundleKeyedFake{fakeTicketControl: fakeTicketControl{
		ticket: domain.TicketTargetShape{
			TicketID: "tkt_1", State: domain.TicketReview, RawGoal: "修复登录",
			Delivery: domain.DeliveryRecord{BundleRef: "bnd_1"},
		},
		bundle: domain.EvidenceBundleShape{BundleID: "bnd_1", TicketID: "tkt_1", State: domain.BundleReady,
			TestEvidence: []domain.TestEvidence{{Status: "passed"}},
			Integrity:    domain.EvidenceIntegrity{BundleDigest: "digest-abc"}},
	}}
	reader := NewControlTicketReader(ctrl, testIdentityForApp(), "space", "tkt_1", domain.RealClock{})
	ticket, bundle, err := reader.ReadCurrent(context.Background())
	if err != nil {
		t.Fatalf("read current: %v", err)
	}
	if ticket == nil || bundle == nil {
		t.Fatalf("ticket or evidence bundle missing: ticket=%v bundle=%v", ticket, bundle)
	}
	targets := ctrl.readTargets[domain.ReadRequestKindEvidence]
	if len(targets) != 1 || targets[0] != "bnd_1" {
		t.Fatalf("evidence read targets = %v, want [bnd_1]", targets)
	}
}

// TestGoalReviewHTTPReviewAcceptWithBundleKeyedEvidence proves the production
// desktop HTTP acceptance path reaches control with evidence present and is not
// rejected as evidence_incomplete when the evidence read is keyed by bundle ID.
func TestGoalReviewHTTPReviewAcceptWithBundleKeyedEvidence(t *testing.T) {
	ctrl := &bundleKeyedFake{fakeTicketControl: fakeTicketControl{
		ticket: domain.TicketTargetShape{
			TicketID: "tkt_1", State: domain.TicketReview, RawGoal: "修复登录",
			Delivery: domain.DeliveryRecord{BundleRef: "bnd_1"},
		},
		bundle: domain.EvidenceBundleShape{BundleID: "bnd_1", TicketID: "tkt_1", State: domain.BundleReady,
			TestEvidence: []domain.TestEvidence{{Status: "passed"}},
			Integrity:    domain.EvidenceIntegrity{BundleDigest: "digest-abc"}},
	}}
	app := NewApp(&Builder{}, nil, nil, "space", nil, http.FileServer(http.Dir("assets")))
	app.SetTicketControl(&ctrl.fakeTicketControl, testIdentityForApp(), "space")
	app.SetCurrentTicketID("tkt_1")
	rec := httptest.NewRecorder()
	app.Handler().ServeHTTP(rec, httptest.NewRequest(http.MethodPost, "/api/goal-review", strings.NewReader(`{"action":"review_accept"}`)))
	if rec.Code != http.StatusOK {
		t.Fatalf("status=%d body=%s", rec.Code, rec.Body.String())
	}
	if len(ctrl.submits) != 1 {
		t.Fatalf("expected one signed review submit, got %d", len(ctrl.submits))
	}
	p := ctrl.submits[0].Payload
	if p.TicketID != "tkt_1" || p.BundleID != "bnd_1" || p.EvidenceAckDigest != "digest-abc" {
		t.Fatalf("review payload mismatch: %+v", p)
	}
}

func TestGoalReviewPOSTReviewAcceptSubmitsSignedHumanDecision(t *testing.T) {
	ctrl := &fakeTicketControl{
		ticket: domain.TicketTargetShape{TicketID: "tkt_1", State: domain.TicketReview, RawGoal: "修复登录",
			Delivery: domain.DeliveryRecord{BundleRef: "bnd_1"}},
		bundle: domain.EvidenceBundleShape{BundleID: "bnd_1", State: domain.BundleReady,
			Integrity: domain.EvidenceIntegrity{BundleDigest: "digest-abc"}},
	}
	app := testGoalReviewApp(ctrl)
	body := strings.NewReader(`{"action":"review_accept"}`)
	rec := httptest.NewRecorder()
	app.Handler().ServeHTTP(rec, httptest.NewRequest(http.MethodPost, "/api/goal-review", body))
	if rec.Code != http.StatusOK {
		t.Fatalf("status=%d body=%s", rec.Code, rec.Body.String())
	}
	if len(ctrl.submits) != 1 {
		t.Fatalf("expected one signed submit, got %d", len(ctrl.submits))
	}
	got := ctrl.submits[0]
	if got.Type != domain.CommandTypeReviewDecide || got.SpaceID != "space" {
		t.Fatalf("wrong command type/space: %+v", got)
	}
	if !strings.HasPrefix(got.CommandID, "cmd_") || got.ExpiresAt <= got.IssuedAt ||
		got.IssuedAt <= time.Now().Add(-time.Minute).UnixMilli() {
		t.Fatalf("command id or time window invalid: %+v", got)
	}
	p := got.Payload
	if p.TicketID != "tkt_1" || p.BundleID != "bnd_1" || p.Decision != domain.DecisionAccept ||
		p.DeciderKind != domain.DeciderKindHuman || p.DeciderID != "dev_review" ||
		p.EvidenceAckDigest != "digest-abc" {
		t.Fatalf("review payload mismatch: %+v", p)
	}
}

func TestGoalReviewPOSTNewTicketSubmitsTicketCreateAndSetsCurrent(t *testing.T) {
	ctrl := &fakeTicketControl{}
	app := testGoalReviewApp(ctrl)
	app.SetTicketControl(ctrl, testIdentityForApp(), "space")
	body := strings.NewReader(`{"action":"new_ticket","goal":"搭建演示环境"}`)
	rec := httptest.NewRecorder()
	app.Handler().ServeHTTP(rec, httptest.NewRequest(http.MethodPost, "/api/goal-review", body))
	if rec.Code != http.StatusOK {
		t.Fatalf("status=%d body=%s", rec.Code, rec.Body.String())
	}
	if len(ctrl.submits) != 1 {
		t.Fatalf("expected one signed submit, got %d", len(ctrl.submits))
	}
	got := ctrl.submits[0]
	if got.Type != domain.CommandTypeTicketCreate || got.SpaceID != "space" ||
		got.Payload.RawGoal != "搭建演示环境" || got.Payload.WorkspaceSpec == nil || len(got.Payload.WorkspaceSpec.Roots) == 0 {
		t.Fatalf("ticket.create payload mismatch: %+v", got)
	}
	if got := app.ticketControl.Current.get(); got != "tkt_from_create" {
		t.Fatalf("current ticket not set after create: %q", got)
	}
}

func TestGoalReviewUIHasGoalNextHandler(t *testing.T) {
	for _, path := range []string{
		filepath.Join("..", "src", "app.js"),
		filepath.Join("assets", "app.js"),
	} {
		contents, err := os.ReadFile(path)
		if err != nil {
			t.Fatal(err)
		}
		js := string(contents)
		for _, want := range []string{
			`$("goal-next").addEventListener("click",goalNextAction)`,
			`dataset.kind`,
			`{action:kind}`,
			`payload.goal=goal.trim()`,
			`"/api/goal-review"`,
		} {
			if !strings.Contains(js, want) {
				t.Errorf("%s missing goal-next handler piece %q", path, want)
			}
		}
	}
}

func TestGoalReviewPOSTRejectsUnknownActionAndUnknownFields(t *testing.T) {
	ctrl := &fakeTicketControl{}
	app := testGoalReviewApp(ctrl)
	for _, body := range []string{`{"action":"delete_all"}`, `{"action":"new_ticket","goal":"x","ticket_id":"tkt_1"}`} {
		rec := httptest.NewRecorder()
		app.Handler().ServeHTTP(rec, httptest.NewRequest(http.MethodPost, "/api/goal-review", strings.NewReader(body)))
		if rec.Code != http.StatusBadRequest {
			t.Errorf("body=%s status=%d", body, rec.Code)
		}
	}
	if len(ctrl.submits) != 0 {
		t.Fatalf("no signed command should be submitted for invalid requests")
	}
}

func (f *fakeTicketControl) SubmitEvidenceBundle(ctx context.Context, identity *client.Identity, spaceID string, bundle domain.EvidenceBundleShape) (*client.TicketResult, error) {
	now := time.Now()
	return f.SubmitTicketCommand(ctx, identity, client.TicketCommandInput{
		CommandID: domain.NewID("cmd"), Type: domain.CommandTypeEvidenceIngest, SpaceID: spaceID,
		Payload:  domain.TicketCommandPayload{Bundle: &bundle},
		IssuedAt: now.UnixMilli(), ExpiresAt: now.Add(5 * time.Minute).UnixMilli(),
		SignerKind: domain.SignerKindNode,
	})
}

func (f *fakeTicketControl) SubmitDelivery(ctx context.Context, identity *client.Identity, spaceID, ticketID, bundleID string) (*client.TicketResult, error) {
	now := time.Now()
	return f.SubmitTicketCommand(ctx, identity, client.TicketCommandInput{
		CommandID: domain.NewID("cmd"), Type: domain.CommandTypeDeliverySubmit, SpaceID: spaceID,
		Payload:  domain.TicketCommandPayload{TicketID: ticketID, BundleID: bundleID},
		IssuedAt: now.UnixMilli(), ExpiresAt: now.Add(5 * time.Minute).UnixMilli(),
	})
}

func TestForwardEvidenceBundleSubmitsIngestThenDelivery(t *testing.T) {
	ctrl := &fakeTicketControl{}
	node := &client.Identity{ID: "node-1"}
	device := &client.Identity{ID: "dev-1"}
	bundle := domain.EvidenceBundleShape{
		BundleID: "bun_1", TicketID: "tkt_1", AttemptID: "att_1",
		State: domain.BundleReady,
	}
	if err := ForwardEvidenceBundle(context.Background(), ctrl, node, device, "sp_1", bundle); err != nil {
		t.Fatalf("forward: %v", err)
	}
	if len(ctrl.submits) != 2 {
		t.Fatalf("submits = %d, want 2", len(ctrl.submits))
	}
	if ctrl.submits[0].Type != domain.CommandTypeEvidenceIngest || ctrl.submits[0].SignerKind != domain.SignerKindNode {
		t.Fatalf("first submit = %+v", ctrl.submits[0])
	}
	if ctrl.submits[1].Type != domain.CommandTypeDeliverySubmit || ctrl.submits[1].SignerKind != "" {
		t.Fatalf("second submit = %+v", ctrl.submits[1])
	}
	if ctrl.submits[1].Payload.TicketID != bundle.TicketID || ctrl.submits[1].Payload.BundleID != bundle.BundleID {
		t.Fatalf("delivery payload = %+v", ctrl.submits[1].Payload)
	}
}
