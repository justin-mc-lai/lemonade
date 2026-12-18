package desktop

import (
	"encoding/json"
	"errors"
	"net/http"
	"strings"

	"github.com/lemonade-app/lemonade/internal/client"
	"github.com/lemonade-app/lemonade/internal/domain"
	"github.com/lemonade-app/lemonade/internal/localspace"
	"github.com/lemonade-app/lemonade/internal/superbot"
)

// App is the local API surface. It owns no protocol logic; all reads and
// writes go through the view builder and command service.
type App struct {
	builder       *Builder
	commander     *CommandService
	cache         *Cache
	spaceID       string
	signer        *Signer
	assets        http.Handler
	sshFlow       SSHFlow
	ticketReader  TicketReader
	ticketWriter  *ControlTicketWriter
	ticketControl *ControlTicketReader
	superBot      *SuperBotController
}

func NewApp(builder *Builder, commander *CommandService, cache *Cache, spaceID string, signer *Signer, assets http.Handler) *App {
	return &App{builder: builder, commander: commander, cache: cache, spaceID: spaceID, signer: signer, assets: assets}
}

// SetSSHFlow wires the add-machine flow used by the local API.
func (a *App) SetSSHFlow(flow SSHFlow) { a.sshFlow = flow }

// SetTicketControl wires the production signed ticket review reader and
// writer. Lead calls this from main.go after the desktop client is available.
// ctrl is a *client.Control (it satisfies TicketControl); identity is the
// loaded device identity. The current ticket starts empty and is set by the
// goal-review write path after a ticket.create, or by SetCurrentTicketID when
// a configured ticket is supplied.
func (a *App) SetTicketControl(ctrl TicketControl, identity *client.Identity, spaceID string) {
	clock := domain.RealClock{}
	reader := NewControlTicketReader(ctrl, identity, spaceID, "", clock)
	a.ticketControl = reader
	a.ticketReader = reader
	a.ticketWriter = NewControlTicketWriter(ctrl, identity, spaceID, clock, reader)
}

// SetCurrentTicketID sets the ticket the review view shows. Production can
// call it with a configured ticket ID when resuming an existing goal.
func (a *App) SetCurrentTicketID(ticketID string) {
	if a.ticketControl != nil {
		a.ticketControl.SetCurrentTicketID(ticketID)
	}
}

func (a *App) Handler() http.Handler {
	mux := http.NewServeMux()
	mux.HandleFunc("GET /api/dictionary", a.dictionary)
	mux.HandleFunc("GET /api/workbench", a.workbench)
	mux.HandleFunc("GET /api/session-detail", a.sessionDetail)
	mux.HandleFunc("POST /api/commands", a.commands)
	mux.HandleFunc("GET /api/command-result", a.commandResult)
	mux.HandleFunc("GET /api/add-machine", a.addMachineInitial)
	mux.HandleFunc("POST /api/add-machine/target", a.addMachineTarget)
	mux.HandleFunc("POST /api/add-machine/confirm", a.addMachineConfirm)
	mux.HandleFunc("POST /api/add-machine/cancel", a.addMachineCancel)
	mux.HandleFunc("GET /api/add-machine/diagnostics", a.addMachineDiagnostics)
	mux.HandleFunc("GET /api/goal-review", a.ticketReview)
	mux.HandleFunc("POST /api/goal-review", a.goalReviewAction)
	mux.HandleFunc("GET /api/superbot", a.superbotPanel)
	mux.HandleFunc("POST /api/superbot/goals", a.superbotSubmit)
	mux.HandleFunc("POST /api/superbot/goals/confirm", a.superbotConfirm)
	mux.HandleFunc("POST /api/superbot/goals/retry", a.superbotRetry)
	mux.HandleFunc("POST /api/superbot/goals/replace", a.superbotReplace)
	// The embedded asset fallback serves unmatched paths, so register the
	// method-less SuperBot paths explicitly to keep wrong methods at 405.
	for _, path := range []string{
		"/api/superbot",
		"/api/superbot/goals",
		"/api/superbot/goals/confirm",
		"/api/superbot/goals/retry",
		"/api/superbot/goals/replace",
	} {
		mux.HandleFunc(path, a.superbotMethodNotAllowed)
	}
	mux.Handle("/", a.assets)
	return mux
}

func (a *App) superbotMethodNotAllowed(w http.ResponseWriter, _ *http.Request) {
	writeJSON(w, http.StatusMethodNotAllowed, map[string]string{"error": "method_not_allowed"})
}

func (a *App) dictionary(w http.ResponseWriter, r *http.Request) {
	// Connection, control-plane and freshness vocabulary comes from the single
	// shared definition; mobile and desktop consume the same dictionary.
	writeJSON(w, http.StatusOK, map[string]any{
		"statuses":            StatusDictionary(),
		"connections":         sharedConnections(),
		"control_plane":       sharedControlPlane(),
		"freshness":           sharedFreshness(),
		"shared_status_texts": localspace.StatusDictionary(),
		"superbot":            superbot.Dictionary(),
	})
}

func sharedConnections() []string {
	return []string{
		string(localspace.ConnectionDirectLAN), string(localspace.ConnectionTailscale),
		string(localspace.ConnectionRelay), string(localspace.ConnectionOffline),
		string(localspace.ConnectionUnknown),
	}
}

func sharedControlPlane() []string {
	return []string{
		string(localspace.ControlOnline), string(localspace.ControlDegradedOffline),
		string(localspace.ControlReconnecting),
	}
}

func sharedFreshness() []string {
	return []string{string(localspace.Fresh), string(localspace.Stale), string(localspace.Offline)}
}

func (a *App) workbench(w http.ResponseWriter, r *http.Request) {
	view, err := a.builder.BuildWorkbench(r.Context(), a.signer, a.spaceID, a.cache.Load())
	if err != nil {
		writeJSON(w, http.StatusInternalServerError, map[string]string{"error": "internal"})
		return
	}
	if err := a.cache.Save(view); err != nil {
		writeJSON(w, http.StatusInternalServerError, map[string]string{"error": "internal"})
		return
	}
	writeJSON(w, http.StatusOK, view)
}

func (a *App) commands(w http.ResponseWriter, r *http.Request) {
	var req CommandRequest
	dec := json.NewDecoder(r.Body)
	dec.DisallowUnknownFields()
	if err := dec.Decode(&req); err != nil {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": "invalid_request"})
		return
	}
	req.SpaceID = a.spaceID
	// The UI never supplies internal node identifiers. Resolve the target from
	// the submitted session: the last-known view first, then an authoritative
	// node read so a freshly created managed session is reachable even when the
	// cached workbench view has not seen it yet.
	if req.NodeID == "" && req.SessionID != "" {
		nodeID, err := a.builder.ResolveSessionNode(r.Context(), a.signer, a.spaceID, req.SessionID, a.cache.Load())
		if err != nil {
			code := "internal"
			if de, ok := domainError(err); ok {
				code = de
			}
			writeJSON(w, http.StatusBadRequest, map[string]string{"error": code})
			return
		}
		req.NodeID = nodeID
	}
	res, err := a.commander.Submit(r.Context(), req)
	if err != nil {
		code := "internal"
		if de, ok := domainError(err); ok {
			code = de
		}
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": code})
		return
	}
	writeJSON(w, http.StatusAccepted, res)
}

func (a *App) sessionDetail(w http.ResponseWriter, r *http.Request) {
	sessionID := r.URL.Query().Get("session_id")
	if sessionID == "" {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": "invalid_request"})
		return
	}
	view, err := a.builder.BuildSessionDetail(r.Context(), a.signer, a.spaceID, sessionID, a.cache.Load())
	if err != nil {
		code := "internal"
		if de, ok := domainError(err); ok {
			code = de
		}
		writeJSON(w, http.StatusNotFound, map[string]string{"error": code})
		return
	}
	writeJSON(w, http.StatusOK, view)
}

// commandResult reads the authoritative terminal state of a previously
// submitted command from the node through a signed read. It never accepts a
// client-chosen status: only domain terminal statuses advance the tracker.
func (a *App) commandResult(w http.ResponseWriter, r *http.Request) {
	commandID := r.URL.Query().Get("command_id")
	if commandID == "" || !strings.HasPrefix(commandID, "cmd_") {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": "invalid_request"})
		return
	}
	res, err := a.commander.ReadResult(r.Context(), a.spaceID, commandID)
	if err != nil {
		code := "internal"
		if de, ok := domainError(err); ok {
			code = de
		}
		writeJSON(w, http.StatusBadGateway, map[string]string{"error": code})
		return
	}
	writeJSON(w, http.StatusOK, res)
}

func writeJSON(w http.ResponseWriter, status int, v any) {
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	w.Header().Set("Cache-Control", "no-store")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(v)
}

func domainError(err error) (string, bool) {
	var de *domain.Error
	if errors.As(err, &de) {
		return de.Code, true
	}
	return "", false
}

// Health is used by the launcher to wait for the local server.
func (a *App) Health(w http.ResponseWriter, _ *http.Request) {
	w.WriteHeader(http.StatusNoContent)
}

func (a *App) sshFlowOrSystem() SSHFlow {
	if a.sshFlow != nil {
		return a.sshFlow
	}
	return &SystemSSHFlow{}
}

func (a *App) addMachineInitial(w http.ResponseWriter, r *http.Request) {
	view, err := a.sshFlowOrSystem().Initial(r.Context())
	if err != nil {
		writeJSON(w, http.StatusInternalServerError, map[string]string{"error": "internal"})
		return
	}
	writeJSON(w, http.StatusOK, view)
}

func (a *App) addMachineTarget(w http.ResponseWriter, r *http.Request) {
	var req SelectTargetRequest
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": "invalid_request"})
		return
	}
	if req.Alias == "" && req.Target == "" {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": "invalid_request"})
		return
	}
	view, err := a.sshFlowOrSystem().SelectTarget(r.Context(), req)
	if err != nil {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": "internal"})
		return
	}
	writeJSON(w, http.StatusOK, view)
}

func (a *App) addMachineConfirm(w http.ResponseWriter, r *http.Request) {
	var req ConfirmPlanRequest
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": "invalid_request"})
		return
	}
	view, err := a.sshFlowOrSystem().ConfirmPlan(r.Context(), req)
	if err != nil {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": "internal"})
		return
	}
	writeJSON(w, http.StatusOK, view)
}

func (a *App) addMachineCancel(w http.ResponseWriter, r *http.Request) {
	view, err := a.sshFlowOrSystem().Cancel(r.Context())
	if err != nil {
		writeJSON(w, http.StatusInternalServerError, map[string]string{"error": "internal"})
		return
	}
	writeJSON(w, http.StatusOK, view)
}

func (a *App) addMachineDiagnostics(w http.ResponseWriter, r *http.Request) {
	diag, err := a.sshFlowOrSystem().Diagnostics(r.Context())
	if err != nil {
		writeJSON(w, http.StatusInternalServerError, map[string]string{"error": "internal"})
		return
	}
	writeJSON(w, http.StatusOK, diag)
}
