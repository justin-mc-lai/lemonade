package desktop

import (
	"context"
	"encoding/json"
	"sync"
	"time"

	"github.com/lemonade-app/lemonade/internal/client"
	"github.com/lemonade-app/lemonade/internal/domain"
)

// TicketControl is the signed control-plane surface used by the desktop goal
// review. It is intentionally narrow so tests never need a live control daemon.
type TicketControl interface {
	ReadTicket(ctx context.Context, identity *client.Identity, spaceID, kind, targetID string, issuedAt, expiresAt int64) ([]byte, error)
	SubmitTicketCommand(ctx context.Context, identity *client.Identity, in client.TicketCommandInput) (*client.TicketResult, error)
	SubmitEvidenceBundle(ctx context.Context, identity *client.Identity, spaceID string, bundle domain.EvidenceBundleShape) (*client.TicketResult, error)
	SubmitDelivery(ctx context.Context, identity *client.Identity, spaceID, ticketID, bundleID string) (*client.TicketResult, error)
}

// ticketHolder is the in-memory current-ticket slot. The production write path
// sets it after a ticket.create or from a configured ticket id; a mutex keeps
// concurrent HTTP reads and writes from racing on the string.
type ticketHolder struct {
	mu       sync.RWMutex
	ticketID string
}

func (h *ticketHolder) set(id string) {
	h.mu.Lock()
	h.ticketID = id
	h.mu.Unlock()
}

func (h *ticketHolder) get() string {
	h.mu.RLock()
	defer h.mu.RUnlock()
	return h.ticketID
}

// ControlTicketReader reads the current ticket and its evidence bundle through
// signed control reads. No secrets, provider keys, or model credentials are
// involved.
type ControlTicketReader struct {
	Control  TicketControl
	Identity *client.Identity
	SpaceID  string
	Clock    domain.Clock
	Current  *ticketHolder
}

// NewControlTicketReader builds a production reader. An empty initial ticket id
// is allowed; the write path sets it once a ticket exists.
func NewControlTicketReader(ctrl TicketControl, identity *client.Identity, spaceID, ticketID string, clock domain.Clock) *ControlTicketReader {
	if clock == nil {
		clock = domain.RealClock{}
	}
	return &ControlTicketReader{
		Control: ctrl, Identity: identity, SpaceID: spaceID, Clock: clock,
		Current: &ticketHolder{ticketID: ticketID},
	}
}

func (r *ControlTicketReader) read(ctx context.Context, kind, targetID string, out any) error {
	if r.Control == nil || r.Identity == nil || targetID == "" {
		return domain.Err(domain.CodeNotFound)
	}
	now := domain.NowMillis(r.Clock)
	raw, err := r.Control.ReadTicket(ctx, r.Identity, r.SpaceID, kind, targetID, now, now+int64(time.Minute/time.Millisecond))
	if err != nil {
		return err
	}
	return json.Unmarshal(raw, out)
}

// ReadCurrent loads the current ticket and, when available, its evidence
// bundle. A missing bundle is not an error: the four-step view still renders
// the goal and progress while evidence is being collected.
func (r *ControlTicketReader) ReadCurrent(ctx context.Context) (*domain.TicketTargetShape, *domain.EvidenceBundleShape, error) {
	return r.ReadCurrentWithContext(ctx)
}

// ReadCurrentWithContext is ReadCurrent with the caller's request context.
func (r *ControlTicketReader) ReadCurrentWithContext(ctx context.Context) (*domain.TicketTargetShape, *domain.EvidenceBundleShape, error) {
	ticketID := r.Current.get()
	if ticketID == "" {
		return nil, nil, nil
	}
	var ticket domain.TicketTargetShape
	if err := r.read(ctx, domain.ReadRequestKindTicket, ticketID, &ticket); err != nil {
		return nil, nil, err
	}
	var bundle domain.EvidenceBundleShape
	// The control evidence read is keyed by bundle_id, not ticket_id. Use the
	// bundle reference the ticket was delivered with; that is the current
	// review candidate and avoids showing a stale evidence bundle.
	bundleRef := ticket.Delivery.BundleRef
	if bundleRef == "" {
		return &ticket, nil, nil
	}
	if err := r.read(ctx, domain.ReadRequestKindEvidence, bundleRef, &bundle); err != nil {
		return &ticket, nil, nil
	}
	return &ticket, &bundle, nil
}

// SetCurrentTicketID updates the ticket the reader shows. Production calls
// this from the goal-review write path after a successful ticket.create.
func (r *ControlTicketReader) SetCurrentTicketID(ticketID string) { r.Current.set(ticketID) }

// ForwardEvidenceBundle submits a node-collected bundle through the signed
// control command surface and then moves the ticket into review. Ingest is
// signed by the node; delivery is signed by the owner device.
func ForwardEvidenceBundle(ctx context.Context, ctrl TicketControl, nodeIdentity, deviceIdentity *client.Identity, spaceID string, bundle domain.EvidenceBundleShape) error {
	if _, err := ctrl.SubmitEvidenceBundle(ctx, nodeIdentity, spaceID, bundle); err != nil {
		return err
	}
	_, err := ctrl.SubmitDelivery(ctx, deviceIdentity, spaceID, bundle.TicketID, bundle.BundleID)
	return err
}

// ControlTicketWriter submits signed ticket commands for user-facing actions.
type ControlTicketWriter struct {
	Control  TicketControl
	Identity *client.Identity
	SpaceID  string
	Clock    domain.Clock
	Reader   *ControlTicketReader
}

// NewControlTicketWriter builds the production writer bound to the reader's
// current-ticket holder.
func NewControlTicketWriter(ctrl TicketControl, identity *client.Identity, spaceID string, clock domain.Clock, reader *ControlTicketReader) *ControlTicketWriter {
	if clock == nil {
		clock = domain.RealClock{}
	}
	return &ControlTicketWriter{Control: ctrl, Identity: identity, SpaceID: spaceID, Clock: clock, Reader: reader}
}

func (w *ControlTicketWriter) submit(ctx context.Context, cmdType string, payload domain.TicketCommandPayload) (*client.TicketResult, error) {
	if w.Control == nil || w.Identity == nil {
		return nil, domain.Err(domain.CodeUnauthenticated)
	}
	now := domain.NowMillis(w.Clock)
	in := client.TicketCommandInput{
		CommandID: domain.NewID("cmd"),
		Type:      cmdType,
		SpaceID:   w.SpaceID,
		Payload:   payload,
		IssuedAt:  now,
		ExpiresAt: now + int64(5*time.Minute/time.Millisecond),
	}
	return w.Control.SubmitTicketCommand(ctx, w.Identity, in)
}

// NewTicket creates a ticket from a short user goal. The workspace root is a
// logical declaration, not a filesystem path, and contains no secret.
func (w *ControlTicketWriter) NewTicket(ctx context.Context, goal string) (*client.TicketResult, error) {
	if goal == "" {
		return nil, domain.Err(domain.CodeInvalidPayload)
	}
	res, err := w.submit(ctx, domain.CommandTypeTicketCreate, domain.TicketCommandPayload{
		Title:    goal,
		RawGoal:  goal,
		WorkspaceSpec: &domain.WorkspaceSpec{Roots: []domain.WorkspaceRoot{{RepoID: "goal", PathPrefix: ".", Role: "primary"}}},
	})
	if err != nil {
		return nil, err
	}
	if res != nil && res.TicketID != "" && w.Reader != nil {
		w.Reader.SetCurrentTicketID(res.TicketID)
	}
	return res, nil
}

// Accept submits a human review decision bound to the evidence bundle digest.
func (w *ControlTicketWriter) Accept(ctx context.Context, ticketID, bundleID, digest string) (*client.TicketResult, error) {
	if ticketID == "" || bundleID == "" || digest == "" {
		return nil, domain.Err(domain.CodeInvalidPayload)
	}
	return w.submit(ctx, domain.CommandTypeReviewDecide, domain.TicketCommandPayload{
		TicketID:          ticketID,
		BundleID:          bundleID,
		Decision:          domain.DecisionAccept,
		DeciderKind:       domain.DeciderKindHuman,
		DeciderID:         w.identityID(),
		EvidenceAckDigest: digest,
	})
}

func (w *ControlTicketWriter) identityID() string {
	if w.Identity == nil {
		return ""
	}
	return w.Identity.ID
}
