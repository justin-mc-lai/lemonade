package desktop

import (
	"encoding/json"
	"errors"
	"io"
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
	handles       *ActionHandles
}

func NewApp(builder *Builder, commander *CommandService, cache *Cache, spaceID string, signer *Signer, assets http.Handler) *App {
	return &App{builder: builder, commander: commander, cache: cache, spaceID: spaceID, signer: signer, assets: assets, handles: NewActionHandles()}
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
	reader.Handles = a.actionHandles()
	if a.builder != nil {
		reader.Detail = a.builder.detailFor(a.signer)
	}
	a.ticketControl = reader
	a.ticketReader = reader
	a.ticketWriter = NewControlTicketWriter(ctrl, identity, spaceID, clock, reader)
}

func (a *App) actionHandles() *ActionHandles {
	if a.handles == nil {
		a.handles = NewActionHandles()
	}
	return a.handles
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
	raw, err := io.ReadAll(io.LimitReader(r.Body, 1<<20))
	if err != nil {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": domain.CodeInvalidPayload})
		return
	}
	var fields map[string]json.RawMessage
	if err := json.Unmarshal(raw, &fields); err != nil {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": domain.CodeInvalidPayload})
		return
	}
	if _, ok := fields["node_id"]; ok {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": domain.CodeInvalidPayload})
		return
	}
	var req CommandRequest
	dec := json.NewDecoder(strings.NewReader(string(raw)))
	dec.DisallowUnknownFields()
	if err := dec.Decode(&req); err != nil {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": "invalid_request"})
		return
	}
	req.SpaceID = a.spaceID
	req.NodeID = ""
	if err := a.resolveCommandTarget(r, &req); err != nil {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": errorCode(err)})
		return
	}
	res, err := a.commander.Submit(r.Context(), req)
	if err != nil {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": errorCode(err)})
		return
	}
	if res.State == CommandFailure {
		status := http.StatusBadRequest
		switch res.ReasonCode {
		case domain.CodeInvalidState, domain.CodePreconditionFailed, domain.CodeStaleEpoch,
			domain.CodeApprovalExpired, domain.CodeApprovalNotPending, domain.CodeApprovalConflict:
			status = http.StatusConflict
		case domain.CodePathUnavailable, domain.CodeControlPlaneOffline, domain.CodeRelayUnavailable,
			domain.CodeAuthorizationUnavailable, domain.CodeAgentUnavailable:
			status = http.StatusBadGateway
		}
		writeJSON(w, status, map[string]any{
			"error": res.ReasonCode, "command_id": res.CommandID, "status": res.Status,
			"state": res.State, "reason_code": res.ReasonCode, "message": res.Message,
		})
		return
	}
	writeJSON(w, http.StatusAccepted, res)
}

// resolveCommandTarget maps user-facing handles (detail keys, approval action
// handles) to real node/session targets and validates start/import inputs.
// The client never supplies a node id.
func (a *App) resolveCommandTarget(r *http.Request, req *CommandRequest) error {
	ctx := r.Context()
	last := a.cacheLoad()
	switch req.Kind {
	case "start_session":
		if req.Adapter == "" {
			req.Adapter = "codex"
		}
		if req.Adapter != "codex" {
			return domain.Err(domain.CodeUnsupportedCapability)
		}
		if req.Sandbox == "" {
			req.Sandbox = "workspace-write"
		}
		if req.ApprovalPolicy == "" {
			req.ApprovalPolicy = "on-request"
		}
		if !validSandbox(req.Sandbox) || !validApprovalPolicy(req.ApprovalPolicy) {
			return domain.Err(domain.CodeInvalidPayload)
		}
		nodeID, err := a.builder.ResolveAgentNode(ctx, a.signer, a.spaceID, req.Adapter, domain.CommandTypeSessionStart, last)
		if err != nil {
			return err
		}
		if req.Model != "" {
			models, merr := a.builder.AgentModels(ctx, a.signer, a.spaceID, nodeID, req.Adapter, last)
			if merr != nil {
				return merr
			}
			valid := false
			for _, m := range models {
				if m.ID == req.Model {
					valid = true
					break
				}
			}
			if !valid {
				return domain.Err(domain.CodeInvalidPayload)
			}
		}
		req.NodeID = nodeID
		req.SessionID = ""
		return nil
	case "import_session":
		if req.Adapter == "" || req.SessionID == "" {
			return domain.Err(domain.CodeInvalidPayload)
		}
		// The UI passes the observed session's detail key or its native id.
		nativeID := req.SessionID
		if ref, ok := a.builder.LookupDetail(req.SessionID); ok {
			if !ref.Observed {
				return domain.Err(domain.CodeUnsupportedCapability)
			}
			nativeID = ref.SessionID
			req.Adapter = ref.Adapter
		} else if s, _ := findSession(last, req.SessionID); s != nil {
			if !s.IsObserved {
				return domain.Err(domain.CodeUnsupportedCapability)
			}
			nativeID = s.SessionID
			req.Adapter = s.Adapter
		}
		nodeID, err := a.builder.ResolveObservedSessionNode(ctx, a.signer, a.spaceID, req.Adapter, nativeID, last)
		if err != nil {
			return err
		}
		req.NodeID = nodeID
		req.SessionID = nativeID
		return nil
	case "approve", "reject":
		if req.SessionID == "" && req.ApprovalID != "" {
			handle, ok := a.actionHandles().Resolve(req.ApprovalID)
			if !ok {
				return domain.Err(domain.CodeNotFound)
			}
			req.NodeID = handle.NodeID
			req.SessionID = handle.SessionID
			req.ApprovalID = handle.ApprovalID
			return nil
		}
	}
	if req.SessionID != "" {
		realID, nodeID, adapter, observed := a.builder.ResolveSessionTarget(req.SessionID, last)
		if observed {
			return domain.Err(domain.CodeUnsupportedCapability)
		}
		if req.Kind == "send_prompt" || req.Kind == "pause" || req.Kind == "resume" || req.Kind == "stop" || req.Kind == "interrupt" || req.Kind == "approve" || req.Kind == "reject" {
			if adapter != "" {
				req.Adapter = adapter
			}
			if cached, _ := findSession(last, realID); cached != nil && cached.IsObserved {
				return domain.Err(domain.CodeUnsupportedCapability)
			}
			// Precheck only when the cached view carries real capabilities; an
			// empty capability list is left to the node's authoritative answer.
			if cached, _ := findSession(last, realID); cached != nil && len(cached.Capabilities) > 0 {
				if !controlAllowed(req.Kind, cached.Capabilities) {
					return domain.Err(domain.CodeUnsupportedCapability)
				}
			}
		}
		req.SessionID = realID
		if nodeID != "" {
			req.NodeID = nodeID
		}
	}
	if req.NodeID == "" && req.SessionID != "" {
		nodeID, err := a.builder.ResolveSessionNode(ctx, a.signer, a.spaceID, req.SessionID, last)
		if err != nil {
			return err
		}
		req.NodeID = nodeID
	}
	if req.NodeID == "" {
		return domain.Err(domain.CodeInvalidPayload)
	}
	return nil
}

func (a *App) cacheLoad() *WorkbenchView {
	if a.cache == nil {
		return nil
	}
	return a.cache.Load()
}

// controlAllowed checks a user action against the cached node capabilities.
// Legacy short names and dotted capability names are both accepted.
func controlAllowed(kind string, caps []string) bool {
	allowed := []string{}
	switch kind {
	case "send_prompt":
		allowed = []string{"send_prompt", "session.send_prompt"}
	case "pause":
		allowed = []string{"pause", "session.pause"}
	case "resume":
		allowed = []string{"resume", "session.resume"}
	case "stop":
		allowed = []string{"stop", "session.stop"}
	case "interrupt":
		allowed = []string{"interrupt", "session.interrupt"}
	case "approve", "reject":
		allowed = []string{"resolve_approval", "approval.intercept", "approval.resolve"}
	default:
		return true
	}
	for _, c := range caps {
		for _, a := range allowed {
			if c == a {
				return true
			}
		}
	}
	return false
}

func (a *App) sessionDetail(w http.ResponseWriter, r *http.Request) {
	sessionID := r.URL.Query().Get("session_id")
	if sessionID == "" {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": "invalid_request"})
		return
	}
	view, err := a.builder.BuildSessionDetail(r.Context(), a.signer, a.spaceID, sessionID, a.cacheLoad())
	if err != nil {
		code := errorCode(err)
		status := http.StatusInternalServerError
		if code == domain.CodeNotFound {
			status = http.StatusNotFound
		}
		writeJSON(w, status, map[string]string{"error": code})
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
		code := errorCode(err)
		status := http.StatusBadGateway
		if code == domain.CodeNotFound {
			status = http.StatusNotFound
		}
		writeJSON(w, status, map[string]string{"error": code})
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
