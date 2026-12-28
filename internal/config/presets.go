package config

import "github.com/0xRBell/singularity-mcp/internal/domain"

// BuiltinPresets returns the default ACP Provider definitions seeded when absent from config.
func BuiltinPresets() map[string]domain.ProviderConfig {
	return map[string]domain.ProviderConfig{
		"claude-code": {
			ID:                      "claude-code",
			Name:                    "Claude Code",
			Command:                 "claude-code-acp",
			Args:                    []string{},
			Env:                     map[string]string{},
			DefaultPermissionPolicy: domain.PolicyReadOnly,
		},
		"codex": {
			ID:                      "codex",
			Name:                    "Codex",
			Command:                 "codex-acp",
			Args:                    []string{},
			Env:                     map[string]string{},
			DefaultPermissionPolicy: domain.PolicyReadOnly,
		},
		"agy": {
			ID:                      "agy",
			Name:                    "Antigravity",
			Command:                 "agy",
			Args:                    []string{"acp"},
			Env:                     map[string]string{},
			DefaultPermissionPolicy: domain.PolicyReadOnly,
		},
		"opencode": {
			ID:                      "opencode",
			Name:                    "OpenCode",
			Command:                 "opencode",
			Args:                    []string{"acp"},
			Env:                     map[string]string{},
			DefaultPermissionPolicy: domain.PolicyReadOnly,
		},
		"grok": {
			ID:                      "grok",
			Name:                    "Grok Build",
			Command:                 "grok",
			Args:                    []string{"agent", "stdio"},
			Env:                     map[string]string{},
			DefaultPermissionPolicy: domain.PolicyReadOnly,
		},
	}
}
