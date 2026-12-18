package mobile

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"strings"

	desktop "github.com/lemonade-app/lemonade/frontend/desktop/backend"
	"github.com/lemonade-app/lemonade/internal/domain"
	"github.com/lemonade-app/lemonade/internal/localspace"
)

func writeJSON(w http.ResponseWriter, status int, v any) {
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	w.Header().Set("Cache-Control", "no-store")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(v)
}

func statusForCode(code string) int {
	switch code {
	case domain.CodeOfflineWritePaused, domain.CodeControlPlaneOffline, domain.CodePathUnavailable, domain.CodeRelayUnavailable:
		return http.StatusServiceUnavailable
	case domain.CodeMembershipRevoked, domain.CodeMembershipNotActive, domain.CodeRoleDenied, domain.CodeNodeOutOfScope,
		domain.CodeCredentialExpired, domain.CodeInvalidSignature, domain.CodeSpaceMismatch, domain.CodeKeyMismatch,
		domain.CodeUnsupportedCapability, domain.CodeNodeRevoked:
		return http.StatusForbidden
	case domain.CodeNotFound, domain.CodeTicketNotFound:
		return http.StatusNotFound
	default:
		return http.StatusBadRequest
	}
}

func writeError(w http.ResponseWriter, ev *ErrorView) {
	if ev == nil {
		ev = errorViewFor(domain.CodeInternal, "")
	}
	writeJSON(w, statusForCode(ev.Code), map[string]any{
		"code": ev.Code, "message": ev.Description, "description": ev.Description,
		"retained_state": ev.RetainedState, "next_action": ev.NextAction, "error": ev,
	})
}

func decodeBody(r *http.Request, dst any) error {
	defer r.Body.Close()
	data, err := io.ReadAll(io.LimitReader(r.Body, 64*1024+1))
	if err != nil || len(data) > 64*1024 {
		return domain.Err(domain.CodeInvalidPayload)
	}
	dec := json.NewDecoder(strings.NewReader(string(data)))
	dec.DisallowUnknownFields()
	if err := dec.Decode(dst); err != nil {
		return domain.Err(domain.CodeInvalidPayload)
	}
	return nil
}

func (s *Service) Handler() http.Handler {
	mux := http.NewServeMux()
	mux.HandleFunc("GET /api/dictionary", s.handleDictionary)
	mux.HandleFunc("GET /api/pairing", s.handlePairing)
	mux.HandleFunc("POST /api/pairing/scan", s.handlePairingScan)
	mux.HandleFunc("POST /api/pairing/confirm", s.handlePairingConfirm)
	mux.HandleFunc("POST /api/pairing/refresh", s.handlePairingRefresh)
	mux.HandleFunc("GET /api/member", s.handleMember)
	mux.HandleFunc("POST /api/refresh", s.handleRefresh)
	mux.HandleFunc("GET /api/overview", s.handleOverview)
	mux.HandleFunc("GET /api/superbot/goals", s.handleSuperBotGoals)
	mux.HandleFunc("POST /api/connect", s.handleConnect)
	mux.HandleFunc("POST /api/approvals", s.handleSubmitApproval)
	mux.HandleFunc("GET /api/approvals", s.handleListApprovals)
	mux.HandleFunc("GET /api/approvals/{id}", s.handleGetApproval)
	mux.HandleFunc("POST /api/approvals/{id}/reconcile", s.handleReconcile)
	mux.HandleFunc("POST /api/pauses", s.handleSubmitPause)
	mux.HandleFunc("GET /api/pauses", s.handleListPauses)
	mux.HandleFunc("GET /api/pauses/{id}", s.handleGetApproval)
	mux.HandleFunc("POST /api/push", s.handlePush)
	mux.HandleFunc("GET /api/push/events", s.handlePushEvents)
	mux.HandleFunc("GET /api/push/platform", s.handlePushPlatform)
	mux.HandleFunc("GET /api/diagnostics", s.handleDiagnostics)
	mux.HandleFunc("POST /api/reconnect", s.handleReconnect)
	mux.HandleFunc("GET /api/audit", s.handleAudit)
	for _, path := range []string{
		"POST /api/tickets", "POST /api/sessions/start", "POST /api/sessions/replace",
		"POST /api/delivery/submit", "POST /api/devices/revoke", "POST /api/agents/scope",
		"POST /api/relay/renew", "POST /api/revoke-sync",
	} {
		mux.HandleFunc(path, s.handleOutOfScopeWrite)
	}
	// Other API writes (SuperBot goals, delegation, SSH bootstrap, release) are
	// also outside the mobile companion boundary: reject and audit them.
	mux.HandleFunc("POST /api/", s.handleOutOfScopeWrite)
	if s.cfg.Assets != nil {
		mux.Handle("/", s.cfg.Assets)
	}
	return mux
}

func (s *Service) handleDictionary(w http.ResponseWriter, r *http.Request) {
	statuses := desktop.StatusDictionary()
	byStatus := map[string]desktop.StatusText{}
	for _, st := range statuses {
		byStatus[string(st.Status)] = st
	}
	connectionValues := []string{
		string(localspace.ConnectionDirectLAN), string(localspace.ConnectionTailscale),
		string(localspace.ConnectionRelay), string(localspace.ConnectionOffline), string(localspace.ConnectionUnknown),
	}
	controlValues := []string{
		string(localspace.ControlOnline), string(localspace.ControlDegradedOffline), string(localspace.ControlReconnecting),
	}
	freshValues := []string{string(localspace.Fresh), string(localspace.Stale), string(localspace.Offline)}
	conns := make([]map[string]string, 0, len(connectionValues))
	for _, v := range connectionValues {
		st := localspace.StatusText(v)
		conns = append(conns, map[string]string{"value": v, "label": st.Label, "icon": st.Icon})
	}
	controls := make([]map[string]string, 0, len(controlValues))
	for _, v := range controlValues {
		st := localspace.StatusText(v)
		controls = append(controls, map[string]string{"value": v, "label": st.Label, "icon": st.Icon})
	}
	fresh := make([]map[string]string, 0, len(freshValues))
	for _, v := range freshValues {
		st := localspace.StatusText(v)
		fresh = append(fresh, map[string]string{"value": v, "label": st.Label, "icon": st.Icon})
	}
	vocab := localspace.VocabDictionary()
	writeJSON(w, http.StatusOK, map[string]any{
		"statuses":            statuses,
		"status_by_value":     byStatus,
		"connections":         conns,
		"control_plane":       controls,
		"freshness":           fresh,
		"shared_status_texts": localspace.StatusDictionary(),
		"ticket_states":       vocab["ticket_states"],
		"milestone_states":    vocab["milestone_states"],
		"attempt_states":      vocab["attempt_states"],
		"evidence_states":     vocab["evidence_states"],
		"review_states":       vocab["review_states"],
		"delivery_states":     vocab["delivery_states"],
		"errors":              errorVocabulary(),
		"superbot":            safeSuperBotDictionary(),
		"ux_gates": map[string]any{
			"pairing_steps": 2, "approval_steps": 2, "new_concepts": []string{"伴侣"},
			"safety_confirmation_separate": true,
		},
		"concept": map[string]string{
			"term": "伴侣", "explanation": "伴侣帮你随时查看和确认自己的机器正在做什么。",
		},
	})
}

func (s *Service) handlePairing(w http.ResponseWriter, r *http.Request) {
	writeJSON(w, http.StatusOK, s.Pairing())
}

func (s *Service) handlePairingScan(w http.ResponseWriter, r *http.Request) {
	var body struct {
		Payload string `json:"payload"`
		QR      string `json:"qr"`
		Invite  string `json:"invite"`
	}
	if err := decodeBody(r, &body); err != nil {
		writeError(w, errorViewFor(domain.CodeInvalidPayload, ""))
		return
	}
	raw := body.Payload
	if raw == "" {
		raw = body.QR
	}
	if raw == "" {
		raw = body.Invite
	}
	view, ev := s.ScanPairing(r.Context(), raw)
	if ev != nil {
		writeError(w, ev)
		return
	}
	writeJSON(w, http.StatusOK, view)
}

func (s *Service) handlePairingConfirm(w http.ResponseWriter, r *http.Request) {
	var body struct {
		ClaimID string `json:"claim_id"`
	}
	if err := decodeBody(r, &body); err != nil {
		writeError(w, errorViewFor(domain.CodeInvalidPayload, ""))
		return
	}
	view, ev := s.ConfirmPairing(r.Context(), body.ClaimID)
	if ev != nil {
		writeError(w, ev)
		return
	}
	writeJSON(w, http.StatusOK, view)
}

// handlePairingRefresh runs the same signed refresh path the production UI
// uses while waiting for the owner's confirmation. It returns the derived
// pairing view after the signed directory read (or pending state) updates.
func (s *Service) handlePairingRefresh(w http.ResponseWriter, r *http.Request) {
	if _, ev := s.RefreshProjection(r.Context()); ev != nil {
		writeError(w, ev)
		return
	}
	writeJSON(w, http.StatusOK, s.Pairing())
}

func (s *Service) handleMember(w http.ResponseWriter, r *http.Request) {
	s.mu.Lock()
	member := s.proj.Member
	pairing := s.pairingViewLocked()
	s.mu.Unlock()
	writeJSON(w, http.StatusOK, map[string]any{"member": member, "pairing": pairing})
}

func (s *Service) handleRefresh(w http.ResponseWriter, r *http.Request) {
	proj, ev := s.RefreshProjection(r.Context())
	if ev != nil {
		writeError(w, ev)
		return
	}
	writeJSON(w, http.StatusOK, proj)
}

func (s *Service) handleOverview(w http.ResponseWriter, r *http.Request) {
	if r.URL.Query().Get("refresh") == "1" {
		proj, ev := s.RefreshProjection(r.Context())
		if ev != nil {
			writeError(w, ev)
			return
		}
		writeJSON(w, http.StatusOK, proj)
		return
	}
	writeJSON(w, http.StatusOK, s.Projection())
}

func (s *Service) handleSuperBotGoals(w http.ResponseWriter, r *http.Request) {
	proj, ev := s.ReadSuperBotProjection(r.Context())
	if ev != nil {
		writeError(w, ev)
		return
	}
	writeJSON(w, http.StatusOK, proj)
}

func (s *Service) handleConnect(w http.ResponseWriter, r *http.Request) {
	var body struct {
		NodeID string `json:"node_id"`
	}
	if err := decodeBody(r, &body); err != nil {
		writeError(w, errorViewFor(domain.CodeInvalidPayload, ""))
		return
	}
	view, ev := s.ConnectNode(r.Context(), strings.TrimSpace(body.NodeID))
	if ev != nil {
		writeJSON(w, statusForCode(ev.Code), map[string]any{
			"code": ev.Code, "message": ev.Description, "description": ev.Description,
			"retained_state": ev.RetainedState, "next_action": ev.NextAction, "error": ev,
			"node_id": view.NodeID, "diagnostics": diagnosticsFromView(view),
			"budget_used_ms": view.BudgetUsedMs, "retryable": view.Retryable || ev.Code == domain.CodePathUnavailable,
			"downgrade_reason": view.DowngradeReason,
		})
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"node_id": view.NodeID, "kind": view.Kind, "source": view.Source,
		"diagnostics": diagnosticsFromView(view), "control_plane_status": view.Control,
		"freshness": view.Freshness, "budget_used_ms": view.BudgetUsedMs,
		"retryable": view.Retryable, "user_text": view.UserText,
		"downgrade_reason": view.DowngradeReason,
	})
}

func (s *Service) handleSubmitApproval(w http.ResponseWriter, r *http.Request) {
	var req ApprovalSubmitRequest
	if err := decodeBody(r, &req); err != nil {
		writeError(w, errorViewFor(domain.CodeInvalidPayload, ""))
		return
	}
	view, ev := s.SubmitApproval(r.Context(), req)
	if ev != nil && view.CommandID == "" {
		writeError(w, ev)
		return
	}
	writeJSON(w, http.StatusOK, view)
}

func (s *Service) handleListApprovals(w http.ResponseWriter, r *http.Request) {
	writeJSON(w, http.StatusOK, map[string]any{"approvals": s.Approvals()})
}

func (s *Service) handleGetApproval(w http.ResponseWriter, r *http.Request) {
	view, ev := s.Approval(r.PathValue("id"))
	if ev != nil {
		writeError(w, ev)
		return
	}
	writeJSON(w, http.StatusOK, view)
}

func (s *Service) handleReconcile(w http.ResponseWriter, r *http.Request) {
	view, ev := s.Reconcile(r.Context(), r.PathValue("id"))
	if ev != nil && view.CommandID == "" {
		writeError(w, ev)
		return
	}
	writeJSON(w, http.StatusOK, view)
}

func (s *Service) handleSubmitPause(w http.ResponseWriter, r *http.Request) {
	var req PauseSubmitRequest
	if err := decodeBody(r, &req); err != nil {
		writeError(w, errorViewFor(domain.CodeInvalidPayload, ""))
		return
	}
	view, ev := s.SubmitPause(r.Context(), req)
	if ev != nil && view.CommandID == "" {
		writeError(w, ev)
		return
	}
	writeJSON(w, http.StatusOK, view)
}

func (s *Service) handleListPauses(w http.ResponseWriter, r *http.Request) {
	all := s.Approvals()
	pauses := make([]MobileCommandView, 0)
	for _, v := range all {
		if v.Kind == "session.pause" {
			pauses = append(pauses, v)
		}
	}
	writeJSON(w, http.StatusOK, map[string]any{"pauses": pauses})
}

func (s *Service) handlePush(w http.ResponseWriter, r *http.Request) {
	defer r.Body.Close()
	buf := make([]byte, 0, 4096)
	tmp := make([]byte, 1024)
	for {
		n, err := r.Body.Read(tmp)
		if n > 0 {
			if len(buf)+n > 4096 {
				writeJSON(w, http.StatusOK, s.ignorePush(r.Context()))
				return
			}
			buf = append(buf, tmp[:n]...)
		}
		if err != nil {
			break
		}
	}
	writeJSON(w, http.StatusOK, s.HandlePush(r.Context(), buf))
}

func (s *Service) handlePushEvents(w http.ResponseWriter, r *http.Request) {
	events, err := s.PushEvents()
	if err != nil {
		writeError(w, errorViewFor(domain.CodeInternal, ""))
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"events": events, "authoritative": false})
}

func (s *Service) handlePushPlatform(w http.ResponseWriter, r *http.Request) {
	writeJSON(w, http.StatusOK, s.PushPlatform())
}

func (s *Service) handleDiagnostics(w http.ResponseWriter, r *http.Request) {
	writeJSON(w, http.StatusOK, s.Diagnostics())
}

func (s *Service) handleReconnect(w http.ResponseWriter, r *http.Request) {
	res, ev := s.Reconnect(r.Context())
	if ev != nil {
		writeError(w, ev)
		return
	}
	writeJSON(w, http.StatusOK, res)
}

func (s *Service) handleAudit(w http.ResponseWriter, r *http.Request) {
	writeJSON(w, http.StatusOK, map[string]any{"entries": s.Audit(200)})
}

func (s *Service) handleOutOfScopeWrite(w http.ResponseWriter, r *http.Request) {
	s.mu.Lock()
	offline := s.isGateOfflineLocked()
	spaceID := s.meta.SpaceID
	s.mu.Unlock()
	code := domain.CodeUnsupportedCapability
	status := http.StatusForbidden
	if offline {
		code = domain.CodeOfflineWritePaused
		status = http.StatusServiceUnavailable
	}
	actionName := "out_of_scope_write"
	target := strings.TrimPrefix(r.URL.Path, "/api/")
	_ = s.db.appendAudit(context.Background(), AuditEntry{
		At: s.nowMillis(), Actor: s.identity.ID, Action: actionName, TargetKind: "capability",
		TargetID: target, Basis: "mobile_scope_boundary", Result: "denied", ReasonCode: code,
	})
	ev := errorViewFor(code, "")
	writeJSON(w, status, map[string]any{
		"code": ev.Code, "message": ev.Description, "description": ev.Description,
		"retained_state": ev.RetainedState, "next_action": ev.NextAction, "error": ev,
		"space_id": spaceID, "created": false,
	})
}
