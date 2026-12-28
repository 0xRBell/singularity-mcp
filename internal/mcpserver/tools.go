package mcpserver

import (
	"context"
	"fmt"
	"time"

	"github.com/modelcontextprotocol/go-sdk/mcp"

	"github.com/0xRBell/singularity-mcp/internal/domain"
	"github.com/0xRBell/singularity-mcp/internal/runner"
)

type listProvidersInput struct{}

type listProvidersOutput struct {
	Providers []domain.ProviderSummary `json:"providers"`
}

type createSessionInput struct {
	Provider         string `json:"provider" jsonschema:"Provider ID from list_providers (e.g. agy, codex, claude-code, opencode, grok)"`
	Prompt           string `json:"prompt" jsonschema:"Initial prompt to send to the Provider"`
	Cwd              string `json:"cwd" jsonschema:"Absolute working directory for the Session"`
	Model            string `json:"model,omitempty" jsonschema:"Optional model override"`
	Effort           string `json:"effort,omitempty" jsonschema:"Optional reasoning effort / thought level override"`
	Mode             string `json:"mode,omitempty" jsonschema:"Optional ACP mode override"`
	PermissionPolicy string `json:"permission_policy,omitempty" jsonschema:"Optional Permission Policy: read-only, auto-approve, or ask-ui"`
	Async            bool   `json:"async,omitempty" jsonschema:"If true, return immediately with session_id and run_id"`
	TimeoutSeconds   int    `json:"timeout_seconds,omitempty" jsonschema:"Max seconds to wait synchronously before falling back to background execution (default 120)"`
	Title            string `json:"title,omitempty" jsonschema:"Optional Session title"`
	HarnessName      string `json:"harness_name,omitempty" jsonschema:"Optional calling Harness name"`
}

type resumeSessionInput struct {
	SessionID        string `json:"session_id" jsonschema:"Existing Session ID to resume"`
	Prompt           string `json:"prompt" jsonschema:"Follow-up prompt to execute on the Session"`
	Model            string `json:"model,omitempty" jsonschema:"Optional model override for this Run"`
	Effort           string `json:"effort,omitempty" jsonschema:"Optional reasoning effort override for this Run"`
	PermissionPolicy string `json:"permission_policy,omitempty" jsonschema:"Optional Permission Policy override for this Run"`
	Async            bool   `json:"async,omitempty" jsonschema:"If true, return immediately with run_id"`
	TimeoutSeconds   int    `json:"timeout_seconds,omitempty" jsonschema:"Max seconds to wait synchronously before falling back to background execution (default 120)"`
}

type getRunInput struct {
	RunID       string `json:"run_id" jsonschema:"Run ID to inspect or wait on"`
	WaitSeconds int    `json:"wait_seconds,omitempty" jsonschema:"Optional long-poll wait duration in seconds (0 to 300)"`
}

type listSessionsInput struct {
	Provider string `json:"provider,omitempty" jsonschema:"Filter by Provider ID"`
	Status   string `json:"status,omitempty" jsonschema:"Filter by Session status"`
	Cwd      string `json:"cwd,omitempty" jsonschema:"Filter by canonical cwd"`
	Limit    int    `json:"limit,omitempty" jsonschema:"Max sessions to return (default 20, max 100)"`
}

type cancelRunInput struct {
	RunID string `json:"run_id" jsonschema:"Run ID to cancel"`
}

type pendingPermissionSummary struct {
	ID       string                `json:"id"`
	ToolName string                `json:"tool_name"`
	Kind     domain.PermissionKind `json:"kind"`
}

type runToolOutput struct {
	SessionID         string                    `json:"session_id"`
	RunID             string                    `json:"run_id"`
	Status            domain.RunStatus          `json:"status"`
	Output            string                    `json:"output,omitempty"`
	StopReason        string                    `json:"stop_reason,omitempty"`
	Error             string                    `json:"error,omitempty"`
	DurationMS        int64                     `json:"duration_ms"`
	ToolCallCount     int                       `json:"tool_call_count"`
	DashboardURL      string                    `json:"dashboard_url"`
	ResourceURI       string                    `json:"resource_uri"`
	NextAction        string                    `json:"next_action,omitempty"`
	PendingPermission *pendingPermissionSummary `json:"pending_permission,omitempty"`
}

type sessionListItem struct {
	ID               string                  `json:"id"`
	ProviderID       string                  `json:"provider_id"`
	Title            string                  `json:"title"`
	Cwd              string                  `json:"cwd"`
	Status           domain.SessionStatus    `json:"status"`
	PermissionPolicy domain.PermissionPolicy `json:"permission_policy"`
	UpdatedAt        string                  `json:"updated_at"`
	DashboardURL     string                  `json:"dashboard_url"`
}

type listSessionsOutput struct {
	Sessions []sessionListItem `json:"sessions"`
}

type cancelRunOutput struct {
	RunID  string           `json:"run_id"`
	Status domain.RunStatus `json:"status"`
}

func (s *Server) registerTools() {
	mcp.AddTool(s.mcp, &mcp.Tool{
		Name:        "list_providers",
		Description: "List configured ACP Providers, their enabled/available status, and default Permission Policy.",
	}, s.toolListProviders)

	mcp.AddTool(s.mcp, &mcp.Tool{
		Name:        "create_session",
		Description: "Start a new ACP Session on a Provider and execute an initial prompt Run. Supports sync (with background fallback on timeout) or async execution.",
	}, s.toolCreateSession)

	mcp.AddTool(s.mcp, &mcp.Tool{
		Name:        "resume_session",
		Description: "Execute a follow-up prompt Run on an existing Session.",
	}, s.toolResumeSession)

	mcp.AddTool(s.mcp, &mcp.Tool{
		Name:        "get_run",
		Description: "Fetch status and final output for a Run. Set wait_seconds (up to 300) to long-poll until completion.",
	}, s.toolGetRun)

	mcp.AddTool(s.mcp, &mcp.Tool{
		Name:        "list_sessions",
		Description: "List recent and active ACP Sessions.",
	}, s.toolListSessions)

	mcp.AddTool(s.mcp, &mcp.Tool{
		Name:        "cancel_run",
		Description: "Cancel an active Run via ACP session/cancel.",
	}, s.toolCancelRun)
}

func (s *Server) toolListProviders(_ context.Context, _ *mcp.CallToolRequest, _ listProvidersInput) (*mcp.CallToolResult, listProvidersOutput, error) {
	// includeCommand=false ensures no command paths or env keys/values are ever exposed via MCP.
	out := listProvidersOutput{
		Providers: s.runner.ListProviderSummaries(false),
	}
	return nil, out, nil
}

func (s *Server) toolCreateSession(ctx context.Context, req *mcp.CallToolRequest, in createSessionInput) (*mcp.CallToolResult, runToolOutput, error) {
	sess, run, err := s.runner.CreateSession(ctx, runner.CreateSessionParams{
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
		return nil, runToolOutput{}, err
	}

	if in.Async {
		return nil, s.buildRunOutput(ctx, run, true), nil
	}

	timeout := s.resolveSyncTimeout(in.TimeoutSeconds)
	settled, err := s.runner.WaitForRun(ctx, run.ID, timeout, s.progressCallback(ctx, req, run.ID))
	if err != nil {
		return nil, runToolOutput{}, err
	}
	_ = sess
	return nil, s.buildRunOutput(ctx, settled, !settled.Status.IsTerminal()), nil
}

func (s *Server) toolResumeSession(ctx context.Context, req *mcp.CallToolRequest, in resumeSessionInput) (*mcp.CallToolResult, runToolOutput, error) {
	_, run, err := s.runner.ResumeSession(ctx, runner.ResumeSessionParams{
		SessionID:        in.SessionID,
		Prompt:           in.Prompt,
		Model:            in.Model,
		Effort:           in.Effort,
		PermissionPolicy: domain.PermissionPolicy(in.PermissionPolicy),
	})
	if err != nil {
		return nil, runToolOutput{}, err
	}

	if in.Async {
		return nil, s.buildRunOutput(ctx, run, true), nil
	}

	timeout := s.resolveSyncTimeout(in.TimeoutSeconds)
	settled, err := s.runner.WaitForRun(ctx, run.ID, timeout, s.progressCallback(ctx, req, run.ID))
	if err != nil {
		return nil, runToolOutput{}, err
	}
	return nil, s.buildRunOutput(ctx, settled, !settled.Status.IsTerminal()), nil
}

func (s *Server) toolGetRun(ctx context.Context, req *mcp.CallToolRequest, in getRunInput) (*mcp.CallToolResult, runToolOutput, error) {
	waitSecs := in.WaitSeconds
	if waitSecs < 0 {
		waitSecs = 0
	}
	if waitSecs > 300 {
		waitSecs = 300
	}

	var (
		run domain.Run
		err error
	)
	if waitSecs > 0 {
		run, err = s.runner.WaitForRun(ctx, in.RunID, time.Duration(waitSecs)*time.Second, s.progressCallback(ctx, req, in.RunID))
	} else {
		run, err = s.runner.Store().GetRun(ctx, in.RunID)
	}
	if err != nil {
		return nil, runToolOutput{}, err
	}
	return nil, s.buildRunOutput(ctx, run, !run.Status.IsTerminal()), nil
}

func (s *Server) toolListSessions(ctx context.Context, _ *mcp.CallToolRequest, in listSessionsInput) (*mcp.CallToolResult, listSessionsOutput, error) {
	sessions, err := s.runner.Store().ListSessions(ctx, domain.SessionFilter{
		ProviderID: in.Provider,
		Status:     domain.SessionStatus(in.Status),
		Cwd:        in.Cwd,
		Limit:      in.Limit,
	})
	if err != nil {
		return nil, listSessionsOutput{}, err
	}
	items := make([]sessionListItem, 0, len(sessions))
	for _, sess := range sessions {
		items = append(items, sessionListItem{
			ID:               sess.ID,
			ProviderID:       sess.ProviderID,
			Title:            sess.Title,
			Cwd:              sess.Cwd,
			Status:           sess.Status,
			PermissionPolicy: sess.PermissionPolicy,
			UpdatedAt:        sess.UpdatedAt.Format(time.RFC3339Nano),
			DashboardURL:     s.runner.DashboardURL(sess.ID),
		})
	}
	return nil, listSessionsOutput{Sessions: items}, nil
}

func (s *Server) toolCancelRun(ctx context.Context, _ *mcp.CallToolRequest, in cancelRunInput) (*mcp.CallToolResult, cancelRunOutput, error) {
	run, err := s.runner.CancelRun(ctx, in.RunID)
	if err != nil {
		return nil, cancelRunOutput{}, err
	}
	return nil, cancelRunOutput{
		RunID:  run.ID,
		Status: run.Status,
	}, nil
}

func (s *Server) resolveSyncTimeout(requested int) time.Duration {
	if requested > 0 {
		return time.Duration(requested) * time.Second
	}
	def := s.runner.Config().Get().Runtime.DefaultSyncTimeoutSeconds
	if def <= 0 {
		def = 120
	}
	return time.Duration(def) * time.Second
}

func (s *Server) progressCallback(ctx context.Context, req *mcp.CallToolRequest, runID string) func(time.Duration) {
	if req == nil || req.Session == nil {
		return nil
	}
	token := req.Params.GetProgressToken()
	if token == nil {
		return nil
	}
	return func(elapsed time.Duration) {
		_ = req.Session.NotifyProgress(ctx, &mcp.ProgressNotificationParams{
			ProgressToken: token,
			Progress:      elapsed.Seconds(),
			Message:       fmt.Sprintf("run %s still running (%.0fs elapsed)", runID, elapsed.Seconds()),
		})
	}
}

func (s *Server) buildRunOutput(ctx context.Context, run domain.Run, stillActive bool) runToolOutput {
	out := runToolOutput{
		SessionID:     run.SessionID,
		RunID:         run.ID,
		Status:        run.Status,
		Output:        run.OutputText,
		StopReason:    run.StopReason,
		Error:         run.Error,
		DurationMS:    run.DurationMS(),
		ToolCallCount: run.ToolCallCount,
		DashboardURL:  s.runner.DashboardURL(run.SessionID),
		ResourceURI:   RunResourceURI(run.ID),
	}
	if stillActive {
		out.NextAction = "call get_run with wait_seconds or subscribe to " + out.ResourceURI
	}
	if run.Status == domain.RunWaitingPermission {
		if pr, err := s.runner.Store().GetPendingPermissionByRun(ctx, run.ID); err == nil && pr != nil {
			out.PendingPermission = &pendingPermissionSummary{
				ID:       pr.ID,
				ToolName: pr.ToolName,
				Kind:     pr.Kind,
			}
		}
	}
	return out
}
