package desktop

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"

	"github.com/lemonade-app/lemonade/internal/domain"
)

// TicketReader supplies the cached user-facing ticket view. The desktop app
// wires it to a signed control read; tests can inject a deterministic value.
type TicketReader interface {
	ReadCurrent(ctx context.Context) (*domain.TicketTargetShape, *domain.EvidenceBundleShape, error)
}

func (a *App) SetTicketReader(r TicketReader) { a.ticketReader = r }

func emptyTicketView() TicketReviewView {
	return TicketReviewView{
		Status: StatusEmpty, StatusIcon: "inbox", Goal: "暂无工单", Progress: "尚无工单",
		Concept: "工单是一次目标的完整记录，包含目标、进展和验收结果。",
		Steps:   reviewSteps(), Milestones: []TicketMilestoneView{}, Catalog: []TicketCatalogEntry{},
		Approvals: []ApprovalView{}, EvidenceStatus: StatusEmpty, EvidenceNote: "尚未提交交付证据",
		ApprovalStatus: StatusEmpty, ApprovalNote: "暂无待处理审批",
		ScheduleState: StatusUnsupported, ScheduleNote: ScheduleNote,
		NextAction: NextAction{ID: "new", Kind: "new_ticket", Label: "创建新目标", Enabled: true},
	}
}

func offlineTicketView(code string) TicketReviewView {
	v := emptyTicketView()
	v.Status = StatusOffline
	v.StatusIcon = "cloud-off"
	v.Goal = "暂无工单"
	v.Progress = "暂时无法读取"
	v.Risk = "连接中断，已保留上次内容"
	v.Diagnostic = reasonNote(code)
	v.NextAction = NextAction{ID: "retry", Kind: "retry", Label: "重试读取", Enabled: true}
	v.ApprovalStatus = StatusOffline
	v.ApprovalNote = "暂时无法读取待处理审批"
	return v
}

func (a *App) ticketReview(w http.ResponseWriter, r *http.Request) {
	key := r.URL.Query().Get("key")
	if a.ticketReader == nil {
		writeJSON(w, http.StatusOK, emptyTicketView())
		return
	}
	if catalog, ok := a.ticketReader.(TicketCatalog); ok {
		a.catalogTicketReview(w, r, catalog, key)
		return
	}
	if key != "" {
		writeJSON(w, http.StatusNotFound, map[string]string{"error": domain.CodeNotFound})
		return
	}
	t, bundle, err := a.ticketReader.ReadCurrent(r.Context())
	if err != nil {
		view := BuildTicketReviewView(&domain.TicketTargetShape{State: domain.TicketOpen, RawGoal: "暂无工单"}, nil, true)
		view.Catalog = []TicketCatalogEntry{}
		view.ApprovalStatus = StatusOffline
		view.ApprovalNote = "暂时无法读取待处理审批"
		writeJSON(w, http.StatusOK, view)
		return
	}
	if t == nil {
		writeJSON(w, http.StatusOK, emptyTicketView())
		return
	}
	view := BuildTicketReviewView(t, bundle, false)
	if bundle == nil && t.Delivery.BundleRef != "" {
		view.EvidenceStatus = StatusFailure
		view.EvidenceNote = "交付证据暂时无法读取，请重试"
	}
	writeJSON(w, http.StatusOK, view)
}

func (a *App) catalogTicketReview(w http.ResponseWriter, r *http.Request, catalog TicketCatalog, key string) {
	ctx := r.Context()
	entries, err := catalog.ListTickets(ctx)
	if err != nil {
		if key != "" {
			if isDomainCode(err, domain.CodeNotFound) {
				writeJSON(w, http.StatusNotFound, map[string]string{"error": domain.CodeNotFound})
				return
			}
			writeJSON(w, http.StatusOK, offlineTicketView(errorCode(err)))
			return
		}
		writeJSON(w, http.StatusOK, offlineTicketView(errorCode(err)))
		return
	}
	if entries == nil {
		entries = []TicketCatalogEntry{}
	}
	if key != "" {
		detail, derr := catalog.ReadTicketDetail(ctx, key)
		if derr != nil {
			if isDomainCode(derr, domain.CodeNotFound) {
				writeJSON(w, http.StatusNotFound, map[string]string{"error": domain.CodeNotFound})
				return
			}
			writeJSON(w, http.StatusOK, offlineTicketView(errorCode(derr)))
			return
		}
		view := ticketDetailView(detail)
		view.Catalog = markCurrent(entries, key)
		view.CurrentKey = key
		if detail != nil && detail.Ticket != nil {
			a.fillTicketExtras(ctx, &view, detail.Ticket)
		}
		writeJSON(w, http.StatusOK, view)
		return
	}
	if len(entries) == 0 {
		view := emptyTicketView()
		writeJSON(w, http.StatusOK, view)
		return
	}
	selected := ""
	for _, e := range entries {
		if e.Current {
			selected = e.Key
			break
		}
	}
	if selected == "" {
		selected = entries[0].Key
	}
	detail, derr := catalog.ReadTicketDetail(ctx, selected)
	if derr != nil {
		if isDomainCode(derr, domain.CodeNotFound) {
			// The catalog changed between reads; return the safe empty view.
			writeJSON(w, http.StatusOK, emptyTicketView())
			return
		}
		view := offlineTicketView(errorCode(derr))
		view.Catalog = markCurrent(entries, selected)
		writeJSON(w, http.StatusOK, view)
		return
	}
	view := ticketDetailView(detail)
	view.Catalog = markCurrent(entries, selected)
	view.CurrentKey = selected
	if detail != nil && detail.Ticket != nil {
		a.fillTicketExtras(ctx, &view, detail.Ticket)
	}
	writeJSON(w, http.StatusOK, view)
}

func markCurrent(entries []TicketCatalogEntry, key string) []TicketCatalogEntry {
	out := make([]TicketCatalogEntry, len(entries))
	for i, e := range entries {
		e.Current = e.Key == key
		out[i] = e
	}
	return out
}

func ticketDetailView(detail *TicketDetail) TicketReviewView {
	if detail == nil || detail.Ticket == nil {
		return emptyTicketView()
	}
	view := BuildTicketReviewView(detail.Ticket, detail.Bundle, false)
	view.EvidenceStatus = detail.EvidenceStatus
	view.EvidenceNote = detail.EvidenceNote
	if detail.EvidenceStatus == StatusSuccess && detail.Bundle != nil {
		view.Evidence = buildEvidenceView(detail.Bundle)
	} else {
		view.Evidence = nil
	}
	return view
}

func (a *App) fillTicketExtras(ctx context.Context, view *TicketReviewView, t *domain.TicketTargetShape) {
	if view == nil || t == nil {
		return
	}
	if ctrl, ok := a.ticketReader.(*ControlTicketReader); ok {
		approvals, status, note := ctrl.ReadTicketApprovals(ctx, t.TicketID)
		view.Approvals = approvals
		view.ApprovalStatus = status
		view.ApprovalNote = note
	}
	if view.ScheduleState == "" {
		view.ScheduleState = StatusUnsupported
		view.ScheduleNote = ScheduleNote
	}
}

// goalReviewRequest is the only user-facing write payload. It carries a plain
// action, an optional short goal and an opaque ticket key; no protocol, lease,
// endpoint, or internal identifiers cross this boundary.
type goalReviewRequest struct {
	Action string `json:"action"`
	Goal   string `json:"goal,omitempty"`
	Key    string `json:"key,omitempty"`
}

// goalReviewAction dispatches a user action to the signed ticket command
// writer. The response is user vocabulary only; the UI refreshes the view
// after a successful submit.
func (a *App) goalReviewAction(w http.ResponseWriter, r *http.Request) {
	if a.ticketWriter == nil {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": domain.CodeOfflineWritePaused})
		return
	}
	var req goalReviewRequest
	dec := json.NewDecoder(r.Body)
	dec.DisallowUnknownFields()
	if err := dec.Decode(&req); err != nil {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": domain.CodeInvalidPayload})
		return
	}
	switch req.Action {
	case "new_ticket":
		if req.Goal == "" {
			writeJSON(w, http.StatusBadRequest, map[string]string{"error": domain.CodeInvalidPayload})
			return
		}
		if _, err := a.ticketWriter.NewTicket(r.Context(), req.Goal); err != nil {
			writeJSON(w, http.StatusBadRequest, map[string]string{"error": errorCode(err)})
			return
		}
		writeJSON(w, http.StatusOK, map[string]string{"status": "submitted"})
	case "review_accept":
		if a.ticketControl == nil {
			writeJSON(w, http.StatusBadRequest, map[string]string{"error": domain.CodeOfflineWritePaused})
			return
		}
		a.reviewAccept(w, r, req)
	case "refresh", "wait", "result":
		writeJSON(w, http.StatusOK, map[string]string{"status": "ok"})
	default:
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": domain.CodeInvalidPayload})
	}
}

func (a *App) reviewAccept(w http.ResponseWriter, r *http.Request, req goalReviewRequest) {
	ctx := r.Context()
	var ticket *domain.TicketTargetShape
	var bundle *domain.EvidenceBundleShape
	if req.Key != "" {
		if _, ok := a.ticketReader.(TicketCatalog); !ok {
			writeJSON(w, http.StatusNotFound, map[string]string{"error": domain.CodeNotFound})
			return
		}
		t, err := a.ticketControl.ReadTicketByKey(ctx, req.Key)
		if err != nil {
			writeReviewError(w, err)
			return
		}
		ticket = t
	} else {
		t, b, err := a.ticketControl.ReadCurrentWithContext(ctx)
		if err != nil {
			if t == nil {
				writeReviewError(w, err)
				return
			}
			// Ticket loaded but evidence read failed: fall through with the
			// state check first so an illegal transition is reported as such.
			ticket, bundle = t, nil
			if ticket.State != domain.TicketReview {
				writeJSON(w, http.StatusConflict, map[string]string{"error": domain.CodeIllegalTransition})
				return
			}
			writeReviewError(w, err)
			return
		}
		ticket, bundle = t, b
	}
	if ticket == nil {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": domain.CodeEvidenceIncomplete})
		return
	}
	if ticket.State != domain.TicketReview {
		writeJSON(w, http.StatusConflict, map[string]string{"error": domain.CodeIllegalTransition})
		return
	}
	if req.Key != "" {
		var readErr error
		bundle, readErr = a.ticketControl.evidenceForTicket(ctx, ticket)
		if readErr != nil {
			writeReviewError(w, readErr)
			return
		}
	}
	if ticket.Delivery.BundleRef == "" || bundle == nil || bundle.BundleID == "" || bundle.Integrity.BundleDigest == "" {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": domain.CodeEvidenceIncomplete})
		return
	}
	if _, err := a.ticketWriter.Accept(ctx, ticket.TicketID, bundle.BundleID, bundle.Integrity.BundleDigest); err != nil {
		writeReviewError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]string{"status": "submitted"})
}

func (r *ControlTicketReader) evidenceForTicket(ctx context.Context, ticket *domain.TicketTargetShape) (*domain.EvidenceBundleShape, error) {
	if ticket.Delivery.BundleRef == "" {
		return nil, nil
	}
	var bundle domain.EvidenceBundleShape
	if err := r.read(ctx, domain.ReadRequestKindEvidence, ticket.Delivery.BundleRef, &bundle); err != nil {
		return nil, err
	}
	return &bundle, nil
}

func writeReviewError(w http.ResponseWriter, err error) {
	code := errorCode(err)
	status := http.StatusBadRequest
	switch code {
	case domain.CodeIllegalTransition, domain.CodeBundleStale, domain.CodeApprovalConflict:
		status = http.StatusConflict
	case domain.CodeNotFound, domain.CodeTicketNotFound:
		status = http.StatusNotFound
	case domain.CodePathUnavailable, domain.CodeControlPlaneOffline, domain.CodeRelayUnavailable, domain.CodeAuthorizationUnavailable:
		status = http.StatusBadGateway
	case domain.CodeUnauthenticated, domain.CodeForbidden, domain.CodeRoleDenied, domain.CodeNodeOutOfScope:
		status = http.StatusForbidden
	case domain.CodeInternal:
		status = http.StatusBadGateway
	}
	writeJSON(w, status, map[string]string{"error": code})
}

var _ = errors.As
