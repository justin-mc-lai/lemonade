package desktop

import (
	"encoding/json"
	"errors"
	"net/http"
	"strings"

	"github.com/lemonade-app/lemonade/internal/domain"
)

// App is the local API surface. It owns no protocol logic; all reads and
// writes go through the view builder and command service.
type App struct {
	builder   *Builder
	commander *CommandService
	cache     *Cache
	spaceID   string
	signer    *Signer
	assets    http.Handler
}

func NewApp(builder *Builder, commander *CommandService, cache *Cache, spaceID string, signer *Signer, assets http.Handler) *App {
	return &App{builder: builder, commander: commander, cache: cache, spaceID: spaceID, signer: signer, assets: assets}
}

func (a *App) Handler() http.Handler {
	mux := http.NewServeMux()
	mux.HandleFunc("GET /api/dictionary", a.dictionary)
	mux.HandleFunc("GET /api/workbench", a.workbench)
	mux.HandleFunc("POST /api/commands", a.commands)
	mux.HandleFunc("POST /api/results", a.results)
	mux.Handle("/", a.assets)
	return mux
}

func (a *App) dictionary(w http.ResponseWriter, r *http.Request) {
	writeJSON(w, http.StatusOK, map[string]any{
		"statuses":    StatusDictionary(),
		"connections": []string{string(ConnectionLAN), string(ConnectionRelay), string(ConnectionOffline), string(ConnectionUnknown)},
	})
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

func (a *App) results(w http.ResponseWriter, r *http.Request) {
	var req struct {
		CommandID string `json:"command_id"`
		Status    string `json:"status"`
	}
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil || req.CommandID == "" {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": "invalid_request"})
		return
	}
	if !strings.HasPrefix(req.CommandID, "cmd_") {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": "invalid_request"})
		return
	}
	writeJSON(w, http.StatusOK, a.commander.ApplyResult(req.CommandID, req.Status))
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
