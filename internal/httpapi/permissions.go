package httpapi

import (
	"encoding/json"
	"errors"
	"net/http"

	"github.com/0xRBell/singularity-mcp/internal/domain"
)

type resolvePermissionRequest struct {
	Decision string `json:"decision"`
	OptionID string `json:"option_id,omitempty"`
}

func (a *API) handleResolvePermission(w http.ResponseWriter, r *http.Request) {
	id := r.PathValue("id")
	var req resolvePermissionRequest
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		writeJSONError(w, http.StatusBadRequest, "invalid_json", err.Error())
		return
	}

	var approved bool
	switch req.Decision {
	case "approve":
		approved = true
	case "deny":
		approved = false
	default:
		writeJSONError(w, http.StatusBadRequest, "invalid_decision", "decision must be 'approve' or 'deny'")
		return
	}

	pr, err := a.runner.ResolvePermission(r.Context(), id, approved, req.OptionID)
	if err != nil {
		if errors.Is(err, domain.ErrAlreadyResolved) {
			writeJSON(w, http.StatusConflict, map[string]any{
				"error": map[string]string{
					"code":    domain.ErrAlreadyResolved.Code,
					"message": err.Error(),
				},
				"permission_request": pr,
			})
			return
		}
		writeDomainError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"permission_request": pr,
	})
}
