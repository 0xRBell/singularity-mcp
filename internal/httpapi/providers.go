package httpapi

import (
	"context"
	"encoding/json"
	"net/http"
	"time"

	"github.com/0xRBell/singularity-mcp/internal/domain"
)

type upsertProviderRequest struct {
	Name                    string                  `json:"name"`
	Command                 string                  `json:"command"`
	Args                    []string                `json:"args"`
	Env                     map[string]string       `json:"env,omitempty"`
	Enabled                 bool                    `json:"enabled"`
	DefaultPermissionPolicy domain.PermissionPolicy `json:"default_permission_policy"`
	DefaultModel            string                  `json:"default_model,omitempty"`
	DefaultEffort           string                  `json:"default_effort,omitempty"`
}

func (a *API) handleListProviders(w http.ResponseWriter, r *http.Request) {
	providers := a.runner.ListProviderSummaries(true)
	writeJSON(w, http.StatusOK, map[string]any{
		"providers": providers,
	})
}

func (a *API) handleUpsertProvider(w http.ResponseWriter, r *http.Request) {
	id := r.PathValue("id")
	var req upsertProviderRequest
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		writeJSONError(w, http.StatusBadRequest, "invalid_json", err.Error())
		return
	}

	summary, err := a.runner.Config().UpsertProvider(id, domain.ProviderConfig{
		ID:                      id,
		Name:                    req.Name,
		Command:                 req.Command,
		Args:                    req.Args,
		Env:                     req.Env,
		Enabled:                 req.Enabled,
		DefaultPermissionPolicy: req.DefaultPermissionPolicy,
		DefaultModel:            req.DefaultModel,
		DefaultEffort:           req.DefaultEffort,
	})
	if err != nil {
		writeDomainError(w, err)
		return
	}
	if cat := a.runner.CachedCatalog(id); cat != nil {
		summary.Catalog = cat
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"provider": summary,
	})
}

func (a *API) handleTestProvider(w http.ResponseWriter, r *http.Request) {
	id := r.PathValue("id")
	ctx, cancel := context.WithTimeout(r.Context(), 15*time.Second)
	defer cancel()

	resp, cat, err := a.runner.TestProvider(ctx, id)
	if err != nil {
		writeJSON(w, http.StatusOK, map[string]any{
			"ok":    false,
			"error": err.Error(),
		})
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"ok":               true,
		"protocol_version": resp.ProtocolVersion,
		"agent_info":       resp.AgentInfo,
		"catalog":          cat,
	})
}

func (a *API) handleProviderCatalog(w http.ResponseWriter, r *http.Request) {
	id := r.PathValue("id")
	refresh := r.URL.Query().Get("refresh") == "1" || r.URL.Query().Get("refresh") == "true"
	ctx, cancel := context.WithTimeout(r.Context(), 15*time.Second)
	defer cancel()

	cat, err := a.runner.ProbeProviderCatalog(ctx, id, refresh)
	if err != nil {
		writeDomainError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"catalog": cat,
	})
}
