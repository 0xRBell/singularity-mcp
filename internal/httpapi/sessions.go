package httpapi

import (
	"encoding/json"
	"net/http"
	"strconv"

	"github.com/0xRBell/singularity-mcp/internal/domain"
	"github.com/0xRBell/singularity-mcp/internal/runner"
)

type createSessionRequest struct {
	Provider         string                  `json:"provider"`
	Prompt           string                  `json:"prompt"`
	Cwd              string                  `json:"cwd"`
	Model            string                  `json:"model,omitempty"`
	Effort           string                  `json:"effort,omitempty"`
	Mode             string                  `json:"mode,omitempty"`
	PermissionPolicy domain.PermissionPolicy `json:"permission_policy,omitempty"`
	Title            string                  `json:"title,omitempty"`
}

type createRunRequest struct {
	Prompt           string                  `json:"prompt"`
	Model            string                  `json:"model,omitempty"`
	Effort           string                  `json:"effort,omitempty"`
	PermissionPolicy domain.PermissionPolicy `json:"permission_policy,omitempty"`
}

func (a *API) handleListSessions(w http.ResponseWriter, r *http.Request) {
	q := r.URL.Query()
	limit := 50
	if raw := q.Get("limit"); raw != "" {
		if n, err := strconv.Atoi(raw); err == nil && n > 0 {
			limit = n
		}
	}
	sessions, err := a.runner.Store().ListSessions(r.Context(), domain.SessionFilter{
		ProviderID: q.Get("provider"),
		Status:     domain.SessionStatus(q.Get("status")),
		Cwd:        q.Get("cwd"),
		Limit:      limit,
	})
	if err != nil {
		writeDomainError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"sessions": sessions,
	})
}

func (a *API) handleCreateSession(w http.ResponseWriter, r *http.Request) {
	var req createSessionRequest
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		writeJSONError(w, http.StatusBadRequest, "invalid_json", err.Error())
		return
	}
	sess, run, err := a.runner.CreateSession(r.Context(), runner.CreateSessionParams{
		ProviderID:       req.Provider,
		Prompt:           req.Prompt,
		Cwd:              req.Cwd,
		Model:            req.Model,
		Effort:           req.Effort,
		Mode:             req.Mode,
		PermissionPolicy: req.PermissionPolicy,
		Title:            req.Title,
		HarnessName:      "dashboard",
	})
	if err != nil {
		writeDomainError(w, err)
		return
	}
	writeJSON(w, http.StatusCreated, map[string]any{
		"session": sess,
		"run":     run,
	})
}

func (a *API) handleGetSession(w http.ResponseWriter, r *http.Request) {
	id := r.PathValue("id")
	st := a.runner.Store()
	sess, err := st.GetSession(r.Context(), id)
	if err != nil {
		writeDomainError(w, err)
		return
	}
	runs, err := st.ListRunsBySession(r.Context(), id)
	if err != nil {
		writeDomainError(w, err)
		return
	}
	evs, err := st.ListRunEventsBySession(r.Context(), id)
	if err != nil {
		writeDomainError(w, err)
		return
	}
	pending, err := st.ListPendingPermissionsBySession(r.Context(), id)
	if err != nil {
		writeDomainError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"session":             sess,
		"runs":                runs,
		"events":              evs,
		"pending_permissions": pending,
	})
}

func (a *API) handleCreateRun(w http.ResponseWriter, r *http.Request) {
	sessionID := r.PathValue("id")
	var req createRunRequest
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		writeJSONError(w, http.StatusBadRequest, "invalid_json", err.Error())
		return
	}
	_, run, err := a.runner.ResumeSession(r.Context(), runner.ResumeSessionParams{
		SessionID:        sessionID,
		Prompt:           req.Prompt,
		Model:            req.Model,
		Effort:           req.Effort,
		PermissionPolicy: req.PermissionPolicy,
	})
	if err != nil {
		writeDomainError(w, err)
		return
	}
	writeJSON(w, http.StatusCreated, map[string]any{
		"run": run,
	})
}

func (a *API) handleCancelRun(w http.ResponseWriter, r *http.Request) {
	runID := r.PathValue("id")
	run, err := a.runner.CancelRun(r.Context(), runID)
	if err != nil {
		writeDomainError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"run": run,
	})
}

func (a *API) handleDismissChecklist(w http.ResponseWriter, r *http.Request) {
	sessionID := r.PathValue("id")
	sess, err := a.runner.DismissSessionChecklist(r.Context(), sessionID)
	if err != nil {
		writeDomainError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"session": sess,
	})
}
