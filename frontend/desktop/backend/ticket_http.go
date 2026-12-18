package desktop

import (
	"context"
	"encoding/json"
	"net/http"

	"github.com/lemonade-app/lemonade/internal/domain"
)

// TicketReader supplies the cached user-facing ticket view. The desktop app
// wires it to a signed control read; tests can inject a deterministic value.
type TicketReader interface {
	ReadCurrent(ctx context.Context) (*domain.TicketTargetShape, *domain.EvidenceBundleShape, error)
}

func (a *App) SetTicketReader(r TicketReader) { a.ticketReader = r }

func (a *App) ticketReview(w http.ResponseWriter, r *http.Request) {
	if a.ticketReader == nil {
		writeJSON(w, http.StatusOK, TicketReviewView{
			Status: StatusEmpty, Goal: "暂无工单", Progress: "尚无工单",
			Concept: "工单是一次目标的完整记录，包含目标、进展和验收结果。",
			Steps: []ReviewStep{
				{ID: "goal", Label: "查看目标与进展"},
				{ID: "evidence", Label: "评审证据"},
				{ID: "decision", Label: "验收或退回"},
				{ID: "result", Label: "查看交付结果"},
			},
			NextAction: NextAction{ID: "new", Kind: "new_ticket", Label: "创建新目标", Enabled: true},
		})
		return
	}
	t, bundle, err := a.ticketReader.ReadCurrent(r.Context())
	if err != nil {
		writeJSON(w, http.StatusOK, BuildTicketReviewView(&domain.TicketTargetShape{
			State: domain.TicketOpen, RawGoal: "暂无工单",
		}, nil, true))
		return
	}
	if t == nil {
		writeJSON(w, http.StatusOK, BuildTicketReviewView(&domain.TicketTargetShape{
			State: domain.TicketOpen, RawGoal: "暂无工单",
		}, nil, false))
		return
	}
	writeJSON(w, http.StatusOK, BuildTicketReviewView(t, bundle, false))
}

// goalReviewRequest is the only user-facing write payload. It carries a plain
// action and an optional short goal; no protocol, lease, endpoint, or internal
// identifiers cross this boundary.
type goalReviewRequest struct {
	Action string `json:"action"`
	Goal   string `json:"goal,omitempty"`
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
			code := domain.CodeInternal
			if de, ok := domainError(err); ok {
				code = de
			}
			writeJSON(w, http.StatusBadRequest, map[string]string{"error": code})
			return
		}
		writeJSON(w, http.StatusOK, map[string]string{"status": "submitted"})
	case "review_accept":
		if a.ticketControl == nil {
			writeJSON(w, http.StatusBadRequest, map[string]string{"error": domain.CodeOfflineWritePaused})
			return
		}
		ticket, bundle, err := a.ticketControl.ReadCurrentWithContext(r.Context())
		if err != nil || ticket == nil || bundle == nil || bundle.BundleID == "" || bundle.Integrity.BundleDigest == "" {
			writeJSON(w, http.StatusBadRequest, map[string]string{"error": domain.CodeEvidenceIncomplete})
			return
		}
		if _, err := a.ticketWriter.Accept(r.Context(), ticket.TicketID, bundle.BundleID, bundle.Integrity.BundleDigest); err != nil {
			code := domain.CodeInternal
			if de, ok := domainError(err); ok {
				code = de
			}
			writeJSON(w, http.StatusBadRequest, map[string]string{"error": code})
			return
		}
		writeJSON(w, http.StatusOK, map[string]string{"status": "submitted"})
	case "refresh", "wait", "result":
		writeJSON(w, http.StatusOK, map[string]string{"status": "ok"})
	default:
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": domain.CodeInvalidPayload})
	}
}
