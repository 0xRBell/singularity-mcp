package httpapi

import (
	"net/http"

	"github.com/0xRBell/singularity-mcp/internal/runner"
)

type API struct {
	runner  *runner.Runner
	version string
}

func New(r *runner.Runner, version string) *API {
	if version == "" {
		version = "0.1.0"
	}
	return &API{
		runner:  r,
		version: version,
	}
}

func (a *API) Handler() http.Handler {
	mux := http.NewServeMux()
	mux.HandleFunc("GET /api/health", a.handleHealth)
	mux.HandleFunc("GET /api/providers", a.handleListProviders)
	mux.HandleFunc("PUT /api/providers/{id}", a.handleUpsertProvider)
	mux.HandleFunc("POST /api/providers/{id}/test", a.handleTestProvider)
	mux.HandleFunc("GET /api/providers/{id}/catalog", a.handleProviderCatalog)
	mux.HandleFunc("GET /api/sessions", a.handleListSessions)
	mux.HandleFunc("POST /api/sessions", a.handleCreateSession)
	mux.HandleFunc("GET /api/sessions/{id}", a.handleGetSession)
	mux.HandleFunc("DELETE /api/sessions/{id}/checklist", a.handleDismissChecklist)
	mux.HandleFunc("POST /api/sessions/{id}/runs", a.handleCreateRun)
	mux.HandleFunc("POST /api/runs/{id}/cancel", a.handleCancelRun)
	mux.HandleFunc("POST /api/permissions/{id}/resolve", a.handleResolvePermission)
	mux.HandleFunc("GET /api/events", a.handleSSE)

	return CORSMiddleware(AuthMiddleware(a.runner.Config(), mux))
}

func (a *API) handleHealth(w http.ResponseWriter, r *http.Request) {
	writeJSON(w, http.StatusOK, map[string]any{
		"status":  "ok",
		"version": a.version,
	})
}
