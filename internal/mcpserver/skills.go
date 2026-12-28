package mcpserver

import (
	"context"
	_ "embed"
	"strings"

	"github.com/modelcontextprotocol/go-sdk/mcp"
)

const (
	orchestrateSkillName        = "singularity-orchestrate"
	orchestrateSkillResourceURI = "singularity://skills/orchestrate"
)

//go:embed skills/singularity-orchestrate/SKILL.md
var orchestrateSkillMD string

func (s *Server) registerSkills() {
	s.mcp.AddResource(&mcp.Resource{
		URI:         orchestrateSkillResourceURI,
		Name:        orchestrateSkillName,
		Title:       "Singularity Orchestration Playbook",
		Description: "Playbook for coordinating ACP Providers with async fan-out/fan-in, timeout fallback, Session reuse, and permission-policy handling.",
		MIMEType:    "text/markdown",
	}, s.handleReadOrchestrateSkill)

	s.mcp.AddPrompt(&mcp.Prompt{
		Name:        orchestrateSkillName,
		Title:       "Singularity Orchestrate",
		Description: "Load the singularity-orchestrate playbook for coordinating ACP Provider Sessions safely.",
		Arguments: []*mcp.PromptArgument{
			{
				Name:        "goal",
				Description: "Optional task or workflow goal to apply the orchestration playbook to.",
				Required:    false,
			},
		},
	}, s.handleOrchestratePrompt)
}

func (s *Server) handleReadOrchestrateSkill(_ context.Context, _ *mcp.ReadResourceRequest) (*mcp.ReadResourceResult, error) {
	return &mcp.ReadResourceResult{
		Contents: []*mcp.ResourceContents{
			{
				URI:      orchestrateSkillResourceURI,
				MIMEType: "text/markdown",
				Text:     orchestrateSkillMD,
			},
		},
	}, nil
}

func (s *Server) handleOrchestratePrompt(_ context.Context, req *mcp.GetPromptRequest) (*mcp.GetPromptResult, error) {
	msgs := []*mcp.PromptMessage{
		{
			Role:    "user",
			Content: &mcp.TextContent{Text: orchestrateSkillMD},
		},
	}
	if req != nil && req.Params != nil {
		if goal := strings.TrimSpace(req.Params.Arguments["goal"]); goal != "" {
			msgs = append(msgs, &mcp.PromptMessage{
				Role:    "user",
				Content: &mcp.TextContent{Text: "Apply this playbook to the following goal:\n\n" + goal},
			})
		}
	}
	return &mcp.GetPromptResult{
		Description: "Playbook for orchestrating ACP Provider Sessions via singularity-mcp.",
		Messages:    msgs,
	}, nil
}
