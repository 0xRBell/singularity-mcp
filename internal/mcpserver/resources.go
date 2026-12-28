package mcpserver

import (
	"context"
	"fmt"
	"strings"

	"github.com/modelcontextprotocol/go-sdk/mcp"

	"github.com/0xRBell/singularity-mcp/internal/domain"
)

const runResourcePrefix = "singularity://runs/"

func RunResourceURI(runID string) string {
	return runResourcePrefix + runID
}

func parseRunResourceURI(uri string) (string, bool) {
	if !strings.HasPrefix(uri, runResourcePrefix) {
		return "", false
	}
	id := strings.TrimPrefix(uri, runResourcePrefix)
	if id == "" || strings.Contains(id, "/") {
		return "", false
	}
	return id, true
}

func (s *Server) registerResources() {
	s.mcp.AddResourceTemplate(&mcp.ResourceTemplate{
		Name:        "run",
		Title:       "ACP Run State",
		Description: "Compact status and final output of an ACP Run; subscribable for push completion notifications.",
		MIMEType:    "application/json",
		URITemplate: "singularity://runs/{run_id}",
	}, s.handleReadRunResource)
}

func (s *Server) handleReadRunResource(ctx context.Context, req *mcp.ReadResourceRequest) (*mcp.ReadResourceResult, error) {
	uri := req.Params.URI
	runID, ok := parseRunResourceURI(uri)
	if !ok {
		return nil, mcp.ResourceNotFoundError(uri)
	}
	run, err := s.runner.Store().GetRun(ctx, runID)
	if err != nil {
		return nil, mcp.ResourceNotFoundError(uri)
	}
	payload := s.buildRunOutput(ctx, run, !run.Status.IsTerminal())
	return &mcp.ReadResourceResult{
		Contents: []*mcp.ResourceContents{
			{
				URI:      uri,
				MIMEType: "application/json",
				Text:     toJSONText(payload),
			},
		},
	}, nil
}

func (s *Server) handleSubscribe(_ context.Context, req *mcp.SubscribeRequest) error {
	uri := req.Params.URI
	if _, ok := parseRunResourceURI(uri); !ok {
		return fmt.Errorf("unsupported resource URI %q", uri)
	}
	s.subMu.Lock()
	s.subscriptions[uri]++
	s.subMu.Unlock()
	return nil
}

func (s *Server) handleUnsubscribe(_ context.Context, req *mcp.UnsubscribeRequest) error {
	uri := req.Params.URI
	s.subMu.Lock()
	if n := s.subscriptions[uri]; n <= 1 {
		delete(s.subscriptions, uri)
	} else {
		s.subscriptions[uri] = n - 1
	}
	s.subMu.Unlock()
	return nil
}

func (s *Server) notifyRunUpdated(run domain.Run) {
	uri := RunResourceURI(run.ID)
	s.subMu.RLock()
	hasSub := s.subscriptions[uri] > 0
	s.subMu.RUnlock()
	if !hasSub {
		return
	}
	_ = s.mcp.ResourceUpdated(context.Background(), &mcp.ResourceUpdatedNotificationParams{
		URI: uri,
	})
}
