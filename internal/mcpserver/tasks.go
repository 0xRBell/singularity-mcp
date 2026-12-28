package mcpserver

import (
	"bytes"
	"context"
	"encoding/json"
	"io"
	"net/http"

	"github.com/0xRBell/singularity-mcp/internal/domain"
	"github.com/0xRBell/singularity-mcp/internal/runner"
)

type jsonRPCRequest struct {
	JSONRPC string          `json:"jsonrpc"`
	ID      json.RawMessage `json:"id,omitempty"`
	Method  string          `json:"method"`
	Params  json.RawMessage `json:"params,omitempty"`
}

type jsonRPCResponse struct {
	JSONRPC string          `json:"jsonrpc"`
	ID      json.RawMessage `json:"id,omitempty"`
	Result  any             `json:"result,omitempty"`
	Error   *jsonRPCError   `json:"error,omitempty"`
}

type jsonRPCError struct {
	Code    int    `json:"code"`
	Message string `json:"message"`
}

type mcpTaskHandle struct {
	TaskID        string `json:"taskId"`
	Status        string `json:"status"`
	StatusMessage string `json:"statusMessage,omitempty"`
	CreatedAt     string `json:"createdAt"`
	LastUpdatedAt string `json:"lastUpdatedAt"`
}

func mapRunStatusToTaskStatus(status domain.RunStatus) string {
	switch status {
	case domain.RunRunning:
		return "working"
	case domain.RunWaitingPermission:
		return "input_required"
	case domain.RunCompleted:
		return "completed"
	case domain.RunCancelled:
		return "cancelled"
	case domain.RunFailed, domain.RunInterrupted:
		return "failed"
	default:
		return "working"
	}
}

func runToTaskHandle(run domain.Run) mcpTaskHandle {
	updated := run.StartedAt
	if run.CompletedAt != nil {
		updated = *run.CompletedAt
	}
	msg := run.Error
	if msg == "" && run.StopReason != "" {
		msg = run.StopReason
	}
	return mcpTaskHandle{
		TaskID:        run.ID,
		Status:        mapRunStatusToTaskStatus(run.Status),
		StatusMessage: msg,
		CreatedAt:     run.StartedAt.Format("2006-01-02T15:04:05.999999999Z07:00"),
		LastUpdatedAt: updated.Format("2006-01-02T15:04:05.999999999Z07:00"),
	}
}

// wrapTasksHTTP intercepts io.modelcontextprotocol/tasks JSON-RPC methods (tasks/get, tasks/result, tasks/cancel,
// and task-augmented tools/call for create_session/resume_session) and delegates all other MCP traffic to base.
func (s *Server) wrapTasksHTTP(base http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodPost {
			base.ServeHTTP(w, r)
			return
		}
		body, err := io.ReadAll(r.Body)
		if err != nil {
			base.ServeHTTP(w, r)
			return
		}
		r.Body = io.NopCloser(bytes.NewReader(body))

		var rpcReq jsonRPCRequest
		if err := json.Unmarshal(body, &rpcReq); err != nil {
			base.ServeHTTP(w, r)
			return
		}

		switch rpcReq.Method {
		case "tasks/get":
			s.handleTasksGet(w, r.Context(), rpcReq)
			return
		case "tasks/result":
			s.handleTasksResult(w, r.Context(), rpcReq)
			return
		case "tasks/cancel":
			s.handleTasksCancel(w, r.Context(), rpcReq)
			return
		case "tools/call":
			if handled := s.maybeHandleTaskAugmentedToolCall(w, r.Context(), rpcReq); handled {
				return
			}
		}

		base.ServeHTTP(w, r)
	})
}

func (s *Server) maybeHandleTaskAugmentedToolCall(w http.ResponseWriter, ctx context.Context, rpcReq jsonRPCRequest) bool {
	var params struct {
		Name      string          `json:"name"`
		Arguments json.RawMessage `json:"arguments"`
		Task      json.RawMessage `json:"task,omitempty"`
	}
	if err := json.Unmarshal(rpcReq.Params, &params); err != nil || len(params.Task) == 0 || string(params.Task) == "null" {
		return false
	}

	switch params.Name {
	case "create_session":
		var in createSessionInput
		if err := json.Unmarshal(params.Arguments, &in); err != nil {
			writeRPCError(w, rpcReq.ID, -32602, "invalid create_session arguments: "+err.Error())
			return true
		}
		_, run, err := s.runner.CreateSession(ctx, runner.CreateSessionParams{
			ProviderID:       in.Provider,
			Prompt:           in.Prompt,
			Cwd:              in.Cwd,
			Model:            in.Model,
			Effort:           in.Effort,
			Mode:             in.Mode,
			PermissionPolicy: domain.PermissionPolicy(in.PermissionPolicy),
			Title:            in.Title,
			HarnessName:      in.HarnessName,
		})
		if err != nil {
			writeRPCError(w, rpcReq.ID, -32000, err.Error())
			return true
		}
		writeRPCResult(w, rpcReq.ID, map[string]any{
			"task": runToTaskHandle(run),
		})
		return true

	case "resume_session":
		var in resumeSessionInput
		if err := json.Unmarshal(params.Arguments, &in); err != nil {
			writeRPCError(w, rpcReq.ID, -32602, "invalid resume_session arguments: "+err.Error())
			return true
		}
		_, run, err := s.runner.ResumeSession(ctx, runner.ResumeSessionParams{
			SessionID:        in.SessionID,
			Prompt:           in.Prompt,
			Model:            in.Model,
			Effort:           in.Effort,
			PermissionPolicy: domain.PermissionPolicy(in.PermissionPolicy),
		})
		if err != nil {
			writeRPCError(w, rpcReq.ID, -32000, err.Error())
			return true
		}
		writeRPCResult(w, rpcReq.ID, map[string]any{
			"task": runToTaskHandle(run),
		})
		return true
	default:
		return false
	}
}

func (s *Server) handleTasksGet(w http.ResponseWriter, ctx context.Context, rpcReq jsonRPCRequest) {
	var params struct {
		TaskID string `json:"taskId"`
	}
	if err := json.Unmarshal(rpcReq.Params, &params); err != nil || params.TaskID == "" {
		writeRPCError(w, rpcReq.ID, -32602, "taskId is required")
		return
	}
	run, err := s.runner.Store().GetRun(ctx, params.TaskID)
	if err != nil {
		writeRPCError(w, rpcReq.ID, -32004, err.Error())
		return
	}
	writeRPCResult(w, rpcReq.ID, runToTaskHandle(run))
}

func (s *Server) handleTasksResult(w http.ResponseWriter, ctx context.Context, rpcReq jsonRPCRequest) {
	var params struct {
		TaskID string `json:"taskId"`
	}
	if err := json.Unmarshal(rpcReq.Params, &params); err != nil || params.TaskID == "" {
		writeRPCError(w, rpcReq.ID, -32602, "taskId is required")
		return
	}
	run, err := s.runner.Store().GetRun(ctx, params.TaskID)
	if err != nil {
		writeRPCError(w, rpcReq.ID, -32004, err.Error())
		return
	}
	out := s.buildRunOutput(ctx, run, !run.Status.IsTerminal())
	writeRPCResult(w, rpcReq.ID, map[string]any{
		"content": []map[string]any{
			{"type": "text", "text": toJSONText(out)},
		},
		"structuredContent": out,
		"isError":           run.Status == domain.RunFailed || run.Status == domain.RunInterrupted,
	})
}

func (s *Server) handleTasksCancel(w http.ResponseWriter, ctx context.Context, rpcReq jsonRPCRequest) {
	var params struct {
		TaskID string `json:"taskId"`
	}
	if err := json.Unmarshal(rpcReq.Params, &params); err != nil || params.TaskID == "" {
		writeRPCError(w, rpcReq.ID, -32602, "taskId is required")
		return
	}
	run, err := s.runner.CancelRun(ctx, params.TaskID)
	if err != nil {
		writeRPCError(w, rpcReq.ID, -32004, err.Error())
		return
	}
	writeRPCResult(w, rpcReq.ID, runToTaskHandle(run))
}

func writeRPCResult(w http.ResponseWriter, id json.RawMessage, result any) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(http.StatusOK)
	_ = json.NewEncoder(w).Encode(jsonRPCResponse{
		JSONRPC: "2.0",
		ID:      id,
		Result:  result,
	})
}

func writeRPCError(w http.ResponseWriter, id json.RawMessage, code int, msg string) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(http.StatusOK)
	_ = json.NewEncoder(w).Encode(jsonRPCResponse{
		JSONRPC: "2.0",
		ID:      id,
		Error:   &jsonRPCError{Code: code, Message: msg},
	})
}
