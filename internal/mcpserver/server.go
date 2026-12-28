package mcpserver

import (
	"context"
	"encoding/json"
	"net/http"
	"sync"

	"github.com/modelcontextprotocol/go-sdk/mcp"

	"github.com/0xRBell/singularity-mcp/internal/domain"
	"github.com/0xRBell/singularity-mcp/internal/events"
	"github.com/0xRBell/singularity-mcp/internal/runner"
)

type Server struct {
	runner *runner.Runner
	mcp    *mcp.Server

	subMu         sync.RWMutex
	subscriptions map[string]int // resource URI -> subscriber count

	stopCh chan struct{}
	wg     sync.WaitGroup
}

func New(r *runner.Runner, version string) *Server {
	if version == "" {
		version = "0.1.0"
	}

	s := &Server{
		runner:        r,
		subscriptions: make(map[string]int),
		stopCh:        make(chan struct{}),
	}

	opts := &mcp.ServerOptions{
		Instructions: "Singularity MCP bridges Harnesses to ACP Providers. Call list_providers before starting new work, use async: true on create_session/resume_session when running Providers in parallel, never retry create_session on timeout fallback (the Run keeps executing — follow up with get_run or subscribe to singularity://runs/{run_id}), and on waiting_permission surface dashboard_url instead of retrying or cancelling. For multi-step workflows, read singularity://skills/orchestrate or invoke the singularity-orchestrate prompt.",
		HasTools:     true,
		HasResources: true,
		Capabilities: &mcp.ServerCapabilities{
			Tools:   &mcp.ToolCapabilities{},
			Prompts: &mcp.PromptCapabilities{},
			Resources: &mcp.ResourceCapabilities{
				Subscribe: true,
			},
			Logging: &mcp.LoggingCapabilities{},
			Experimental: map[string]any{
				"io.modelcontextprotocol/tasks": map[string]any{
					"list":   false,
					"cancel": true,
					"requests": map[string]any{
						"tools": map[string]any{
							"call": map[string]any{},
						},
					},
				},
				"io.modelcontextprotocol/events": map[string]any{
					"types": []string{
						"run.permission_requested",
						"run.completed",
						"run.failed",
						"run.cancelled",
					},
				},
			},
		},
		SubscribeHandler:   s.handleSubscribe,
		UnsubscribeHandler: s.handleUnsubscribe,
	}

	s.mcp = mcp.NewServer(&mcp.Implementation{
		Name:    "singularity-mcp",
		Version: version,
	}, opts)

	s.registerTools()
	s.registerResources()
	s.registerSkills()

	s.wg.Add(1)
	go s.eventLoop()

	return s
}

func (s *Server) MCPServer() *mcp.Server {
	return s.mcp
}

func (s *Server) HTTPHandler() http.Handler {
	base := mcp.NewStreamableHTTPHandler(func(*http.Request) *mcp.Server {
		return s.mcp
	}, nil)
	return s.wrapTasksHTTP(base)
}

func (s *Server) Close() {
	close(s.stopCh)
	s.wg.Wait()
}

func (s *Server) eventLoop() {
	defer s.wg.Done()
	sub, unsub := s.runner.Bus().Subscribe(128)
	defer unsub()

	for {
		select {
		case <-s.stopCh:
			return
		case msg, ok := <-sub:
			if !ok {
				return
			}
			switch msg.Type {
			case events.TypeRunUpdated:
				run, ok := msg.Payload.(domain.Run)
				if !ok {
					continue
				}
				if run.Status == domain.RunWaitingPermission || run.Status.IsTerminal() {
					s.notifyRunUpdated(run)
					s.emitTaskStatus(run)
					s.emitMCPEvent(runEventName(run.Status), map[string]any{
						"run_id":        run.ID,
						"session_id":    run.SessionID,
						"status":        run.Status,
						"task_status":   mapRunStatusToTaskStatus(run.Status),
						"stop_reason":   run.StopReason,
						"error":         run.Error,
						"dashboard_url": s.runner.DashboardURL(run.SessionID),
					})
				}
			case events.TypePermissionRequested:
				pr, ok := msg.Payload.(domain.PermissionRequest)
				if !ok {
					continue
				}
				s.emitMCPEvent("run.permission_requested", map[string]any{
					"permission_id": pr.ID,
					"run_id":        pr.RunID,
					"session_id":    pr.SessionID,
					"tool_name":     pr.ToolName,
					"kind":          pr.Kind,
					"dashboard_url": s.runner.DashboardURL(pr.SessionID),
				})
			}
		}
	}
}

func (s *Server) emitTaskStatus(run domain.Run) {
	handle := runToTaskHandle(run)
	for ss := range s.mcp.Sessions() {
		_ = ss.Log(context.Background(), &mcp.LoggingMessageParams{
			Level:  "info",
			Logger: "io.modelcontextprotocol/tasks",
			Data: map[string]any{
				"method": "notifications/tasks/status",
				"params": handle,
			},
		})
	}
}

func (s *Server) emitMCPEvent(eventType string, data map[string]any) {
	if eventType == "" {
		return
	}
	payload := map[string]any{
		"event": eventType,
		"data":  data,
	}
	for ss := range s.mcp.Sessions() {
		_ = ss.Log(context.Background(), &mcp.LoggingMessageParams{
			Level:  "info",
			Logger: "io.modelcontextprotocol/events",
			Data:   payload,
		})
	}
}

func runEventName(status domain.RunStatus) string {
	switch status {
	case domain.RunCompleted:
		return "run.completed"
	case domain.RunFailed, domain.RunInterrupted:
		return "run.failed"
	case domain.RunCancelled:
		return "run.cancelled"
	default:
		return ""
	}
}

func toJSONText(v any) string {
	b, _ := json.Marshal(v)
	return string(b)
}
