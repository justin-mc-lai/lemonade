package desktop

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"sync"
	"time"

	"github.com/lemonade-app/lemonade/internal/client"
	"github.com/lemonade-app/lemonade/internal/domain"
	"github.com/lemonade-app/lemonade/internal/localspace"
)

// TicketControl is the signed control-plane surface used by the desktop goal
// review. It is intentionally narrow so tests never need a live control daemon.
type TicketControl interface {
	ReadTicket(ctx context.Context, identity *client.Identity, spaceID, kind, targetID string, issuedAt, expiresAt int64) ([]byte, error)
	SubmitTicketCommand(ctx context.Context, identity *client.Identity, in client.TicketCommandInput) (*client.TicketResult, error)
	SubmitEvidenceBundle(ctx context.Context, identity *client.Identity, spaceID string, bundle domain.EvidenceBundleShape) (*client.TicketResult, error)
	SubmitDelivery(ctx context.Context, identity *client.Identity, spaceID, ticketID, bundleID string) (*client.TicketResult, error)
}

// TicketCatalog is the optional signed catalog surface. Keys are opaque
// handles derived from ticket ids; internal ids stay inside the reader.
type TicketCatalog interface {
	ListTickets(ctx context.Context) ([]TicketCatalogEntry, error)
	ReadTicketByKey(ctx context.Context, key string) (*domain.TicketTargetShape, error)
	ReadTicketDetail(ctx context.Context, key string) (*TicketDetail, error)
}

// TicketDetail is the backend-only ticket read result with evidence status.
type TicketDetail struct {
	Ticket         *domain.TicketTargetShape
	Bundle         *domain.EvidenceBundleShape
	EvidenceStatus Status
	EvidenceNote   string
	EvidenceCode   string
}

// ActionHandle maps an opaque approval action handle to the real node,
// session and approval identifiers. It never leaves the backend.
type ActionHandle struct {
	NodeID     string
	SessionID  string
	ApprovalID string
}

// ActionHandles is the in-memory handle table for approvals surfaced in the
// ticket view.
type ActionHandles struct {
	mu   sync.Mutex
	byID map[string]ActionHandle
}

func NewActionHandles() *ActionHandles {
	return &ActionHandles{byID: map[string]ActionHandle{}}
}

func (h *ActionHandles) Register(nodeID, sessionID, approvalID string) string {
	sum := sha256.Sum256([]byte(nodeID + "\x00" + sessionID + "\x00" + approvalID))
	key := "ah_" + hex.EncodeToString(sum[:])[:16]
	h.mu.Lock()
	if h.byID == nil {
		h.byID = map[string]ActionHandle{}
	}
	h.byID[key] = ActionHandle{NodeID: nodeID, SessionID: sessionID, ApprovalID: approvalID}
	h.mu.Unlock()
	return key
}

func (h *ActionHandles) Resolve(key string) (ActionHandle, bool) {
	if h == nil || key == "" {
		return ActionHandle{}, false
	}
	h.mu.Lock()
	defer h.mu.Unlock()
	v, ok := h.byID[key]
	return v, ok
}

func ticketKey(ticketID string) string {
	sum := sha256.Sum256([]byte(ticketID))
	return hex.EncodeToString(sum[:])[:16]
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

// ControlTicketReader reads tickets, evidence and attempts through signed
// control reads. No secrets, provider keys, or model credentials are involved.
type ControlTicketReader struct {
	Control  TicketControl
	Identity *client.Identity
	SpaceID  string
	Clock    domain.Clock
	Current  *ticketHolder
	Handles  *ActionHandles
	Detail   DetailSource

	mu               sync.Mutex
	keys             map[string]string
	attemptsByTicket map[string][]string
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
		Handles: NewActionHandles(),
		keys:    map[string]string{}, attemptsByTicket: map[string][]string{},
	}
}

func (r *ControlTicketReader) read(ctx context.Context, kind, targetID string, out any) error {
	if r.Control == nil || r.Identity == nil || targetID == "" {
		return domain.Err(domain.CodeNotFound)
	}
	now := domain.NowMillis(r.Clock)
	raw, err := r.Control.ReadTicket(ctx, r.Identity, r.SpaceID, kind, targetID, now, now+int64(time.Minute/time.Millisecond))
	if err != nil {
		return convertClientError(err)
	}
	if err := json.Unmarshal(raw, out); err != nil {
		return domain.Err(domain.CodeInternal)
	}
	return nil
}

// ReadCurrent loads the current ticket and, when available, its evidence
// bundle. A missing bundle is not an error: the four-step view still renders
// the goal and progress while evidence is being collected. An evidence read
// failure is returned to the caller, never swallowed.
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
		return &ticket, nil, err
	}
	return &ticket, &bundle, nil
}

// ListTickets reads the signed ticket catalog and records the opaque key and
// attempt mappings for the visible tickets.
func (r *ControlTicketReader) ListTickets(ctx context.Context) ([]TicketCatalogEntry, error) {
	var raw struct {
		Tickets []struct {
			TicketID   string   `json:"ticket_id"`
			AttemptIDs []string `json:"attempt_ids"`
		} `json:"tickets"`
	}
	if err := r.read(ctx, domain.ReadRequestKindTicketList, r.SpaceID, &raw); err != nil {
		return nil, err
	}
	currentID := r.Current.get()
	entries := []TicketCatalogEntry{}
	keys := map[string]string{}
	attempts := map[string][]string{}
	var firstErr error
	for _, item := range raw.Tickets {
		if item.TicketID == "" {
			continue
		}
		var t domain.TicketTargetShape
		if err := r.read(ctx, domain.ReadRequestKindTicket, item.TicketID, &t); err != nil {
			if firstErr == nil {
				firstErr = err
			}
			continue
		}
		key := ticketKey(item.TicketID)
		keys[key] = item.TicketID
		attempts[item.TicketID] = append([]string{}, item.AttemptIDs...)
		entries = append(entries, catalogEntryFromTicket(key, &t, item.TicketID == currentID))
	}
	if len(entries) == 0 && firstErr != nil {
		return nil, firstErr
	}
	r.mu.Lock()
	r.keys = keys
	r.attemptsByTicket = attempts
	r.mu.Unlock()
	return entries, nil
}

func catalogEntryFromTicket(key string, t *domain.TicketTargetShape, current bool) TicketCatalogEntry {
	vocab := localspace.TicketStateVocab(t.State)
	done, total := 0, len(t.Milestones)
	for _, m := range t.Milestones {
		switch m.State {
		case "completed", "done":
			done++
		}
	}
	title := t.Title
	if title == "" {
		title = t.RawGoal
	}
	hint := catalogNextHint(t.State)
	return TicketCatalogEntry{
		Key: key, Title: title, Goal: t.RawGoal, StateLabel: vocab.Label, StateIcon: vocab.Icon,
		StateStatus: vocab.Status, MilestoneDone: done, MilestoneTotal: total, NextHint: hint, Current: current,
	}
}

func catalogNextHint(state string) string {
	switch state {
	case domain.TicketReview:
		return "查看证据并验收"
	case domain.TicketDelivered:
		return "查看交付结果"
	case domain.TicketClosed, domain.TicketCancelled:
		return "目标已结束"
	case domain.TicketBlocked:
		return "暂时受阻，查看原因"
	default:
		return "查看最新进展"
	}
}

// ReadTicketByKey resolves an opaque key against a fresh signed ticket_list
// read, so an unknown or no-longer-visible key is rejected as not_found.
func (r *ControlTicketReader) ReadTicketByKey(ctx context.Context, key string) (*domain.TicketTargetShape, error) {
	if key == "" {
		return nil, domain.Err(domain.CodeNotFound)
	}
	if _, err := r.ListTickets(ctx); err != nil {
		return nil, err
	}
	r.mu.Lock()
	ticketID := r.keys[key]
	r.mu.Unlock()
	if ticketID == "" {
		return nil, domain.Err(domain.CodeNotFound)
	}
	var ticket domain.TicketTargetShape
	if err := r.read(ctx, domain.ReadRequestKindTicket, ticketID, &ticket); err != nil {
		return nil, err
	}
	r.SetCurrentTicketID(ticketID)
	return &ticket, nil
}

// ReadTicketDetail reads the ticket for a key and its evidence bundle,
// degrading evidence failures into a status instead of failing the page.
func (r *ControlTicketReader) ReadTicketDetail(ctx context.Context, key string) (*TicketDetail, error) {
	ticket, err := r.ReadTicketByKey(ctx, key)
	if err != nil {
		return nil, err
	}
	return r.detailForTicket(ctx, ticket), nil
}

func (r *ControlTicketReader) detailForTicket(ctx context.Context, ticket *domain.TicketTargetShape) *TicketDetail {
	td := &TicketDetail{Ticket: ticket}
	bundleRef := ticket.Delivery.BundleRef
	if bundleRef == "" {
		td.EvidenceStatus = StatusEmpty
		td.EvidenceNote = "尚未提交交付证据"
		return td
	}
	var bundle domain.EvidenceBundleShape
	if err := r.read(ctx, domain.ReadRequestKindEvidence, bundleRef, &bundle); err != nil {
		code := errorCode(err)
		td.EvidenceCode = code
		if offlineLikeCode(code) {
			td.EvidenceStatus = StatusOffline
			td.EvidenceNote = "暂时无法读取交付证据，请稍后重试"
		} else {
			td.EvidenceStatus = StatusFailure
			td.EvidenceNote = "交付证据暂时无法读取，请重试"
		}
		return td
	}
	td.Bundle = &bundle
	td.EvidenceStatus = StatusSuccess
	return td
}

// ReadTicketApprovals reads the pending approvals of the ticket's attempts
// through signed attempt and snapshot reads. Snapshot failures degrade into a
// status and never fail the whole ticket view.
func (r *ControlTicketReader) ReadTicketApprovals(ctx context.Context, ticketID string) ([]ApprovalView, Status, string) {
	r.mu.Lock()
	attempts := append([]string{}, r.attemptsByTicket[ticketID]...)
	r.mu.Unlock()
	approvals := []ApprovalView{}
	failed, offline := false, false
	if len(attempts) > 20 {
		attempts = attempts[:20]
	}
	for _, aid := range attempts {
		var a domain.AttemptShape
		if err := r.read(ctx, domain.ReadRequestKindAttempt, aid, &a); err != nil {
			failed = true
			if offlineLikeCode(errorCode(err)) {
				offline = true
			}
			continue
		}
		if a.PrimarySessionID == "" || a.NodeID == "" {
			continue
		}
		if r.Detail == nil || r.Identity == nil {
			failed = true
			continue
		}
		now := domain.NowMillis(r.Clock)
		rr, err := r.Identity.SignedReadRequest(domain.SignerKindDevice, r.SpaceID, domain.TargetServiceNode,
			domain.RequestKindSnapshot, a.PrimarySessionID, nil, now, now+int64(time.Minute/time.Millisecond))
		if err != nil {
			failed = true
			continue
		}
		snap, err := r.Detail.Snapshot(ctx, a.NodeID, rr, a.PrimarySessionID)
		if err != nil || snap == nil {
			failed = true
			if err != nil && offlineLikeCode(errorCode(err)) {
				offline = true
			}
			continue
		}
		for _, ap := range snap.Approvals {
			if ap.Status != "pending" {
				continue
			}
			handle := ap.ApprovalID
			if r.Handles != nil {
				handle = r.Handles.Register(a.NodeID, a.PrimarySessionID, ap.ApprovalID)
			}
			approvals = append(approvals, ApprovalView{
				ApprovalID: handle, ActionSummary: ap.ActionSummary, Status: ap.Status,
				Allowed: append([]string{}, ap.Allowed...), ExpiresAt: ap.ExpiresAt,
			})
		}
	}
	if len(approvals) > 0 {
		if failed {
			return approvals, StatusFailure, "部分待处理审批暂时无法读取"
		}
		return approvals, StatusSuccess, ""
	}
	if failed {
		if offline {
			return approvals, StatusOffline, "暂时无法读取待处理审批"
		}
		return approvals, StatusFailure, "待处理审批暂时无法读取"
	}
	return approvals, StatusEmpty, "暂无待处理审批"
}

// SetCurrentTicketID updates the ticket the reader shows. Production calls
// this from the goal-review write path after a successful ticket.create.
func (r *ControlTicketReader) SetCurrentTicketID(ticketID string) { r.Current.set(ticketID) }

// ForwardEvidenceBundle submits a node-collected bundle through the signed
// control command surface and then moves the ticket into review. Ingest is
// signed by the node; delivery is signed by the owner device.
func ForwardEvidenceBundle(ctx context.Context, ctrl TicketControl, nodeIdentity, deviceIdentity *client.Identity, spaceID string, bundle domain.EvidenceBundleShape) error {
	if _, err := ctrl.SubmitEvidenceBundle(ctx, nodeIdentity, spaceID, bundle); err != nil {
		return convertClientError(err)
	}
	_, err := ctrl.SubmitDelivery(ctx, deviceIdentity, spaceID, bundle.TicketID, bundle.BundleID)
	return convertClientError(err)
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
	res, err := w.Control.SubmitTicketCommand(ctx, w.Identity, in)
	if err != nil {
		return nil, convertClientError(err)
	}
	return res, nil
}

// NewTicket creates a ticket from a short user goal. The workspace root is a
// logical declaration, not a filesystem path, and contains no secret.
func (w *ControlTicketWriter) NewTicket(ctx context.Context, goal string) (*client.TicketResult, error) {
	if goal == "" {
		return nil, domain.Err(domain.CodeInvalidPayload)
	}
	res, err := w.submit(ctx, domain.CommandTypeTicketCreate, domain.TicketCommandPayload{
		Title:         goal,
		RawGoal:       goal,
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
