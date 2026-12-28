package config

import (
	"errors"
	"os"
	"path/filepath"
	"testing"

	"github.com/0xRBell/singularity-mcp/internal/domain"
)

func TestLoadSeedsPresetsFromPathWithoutOverwritingUserEntries(t *testing.T) {
	dir := t.TempDir()
	cfgPath := filepath.Join(dir, "config.yaml")

	userYAML := `
server:
  port: 5555
providers:
  agy:
    name: Custom Agy
    command: /custom/bin/agy
    args: ["acp", "--fast"]
    enabled: false
    default_permission_policy: auto-approve
    env:
      SECRET_KEY: super-secret
`
	if err := os.WriteFile(cfgPath, []byte(userYAML), 0o600); err != nil {
		t.Fatal(err)
	}

	fakeLookPath := func(bin string) (string, error) {
		switch bin {
		case "codex-acp", "opencode", "grok":
			return "/usr/local/bin/" + bin, nil
		default:
			return "", errors.New("not found")
		}
	}

	mgr, err := Load(cfgPath, fakeLookPath)
	if err != nil {
		t.Fatalf("Load failed: %v", err)
	}

	cfg := mgr.Get()
	if cfg.Server.Host != "127.0.0.1" {
		t.Fatalf("expected default host 127.0.0.1, got %q", cfg.Server.Host)
	}
	if cfg.Server.Port != 5555 {
		t.Fatalf("expected port 5555, got %d", cfg.Server.Port)
	}

	// User's agy entry must not be overwritten.
	agy, ok := mgr.Provider("agy")
	if !ok {
		t.Fatal("expected agy provider")
	}
	if agy.Name != "Custom Agy" || agy.Command != "/custom/bin/agy" || agy.Enabled != false || agy.DefaultPermissionPolicy != domain.PolicyAutoApprove {
		t.Fatalf("user agy entry overwritten: %+v", agy)
	}

	// Seeded presets: codex & opencode available => enabled; claude-code unavailable => disabled.
	codex, ok := mgr.Provider("codex")
	if !ok || !codex.Enabled {
		t.Fatalf("expected codex enabled, got %+v (ok=%v)", codex, ok)
	}
	opencode, ok := mgr.Provider("opencode")
	if !ok || !opencode.Enabled {
		t.Fatalf("expected opencode enabled, got %+v (ok=%v)", opencode, ok)
	}
	grok, ok := mgr.Provider("grok")
	if !ok || !grok.Enabled || grok.Command != "grok" || len(grok.Args) != 2 || grok.Args[0] != "agent" || grok.Args[1] != "stdio" {
		t.Fatalf("expected grok enabled with 'grok agent stdio', got %+v (ok=%v)", grok, ok)
	}
	claude, ok := mgr.Provider("claude-code")
	if !ok || claude.Enabled {
		t.Fatalf("expected claude-code disabled when missing on PATH, got %+v (ok=%v)", claude, ok)
	}

	// Secret hygiene: MCP summaries must never include env values or keys; REST summaries include keys only.
	mcpSummaries := mgr.ListProviderSummaries(false)
	for _, s := range mcpSummaries {
		if len(s.EnvKeys) != 0 || s.Command != "" {
			t.Fatalf("MCP summary leaked command/env keys: %+v", s)
		}
	}
	restSummaries := mgr.ListProviderSummaries(true)
	foundAgy := false
	for _, s := range restSummaries {
		if s.ID == "agy" {
			foundAgy = true
			if len(s.EnvKeys) != 1 || s.EnvKeys[0] != "SECRET_KEY" {
				t.Fatalf("expected SECRET_KEY in REST env_keys, got %+v", s.EnvKeys)
			}
		}
	}
	if !foundAgy {
		t.Fatal("agy not found in REST summaries")
	}
}

func TestUpsertProviderPersistsAndPreservesEnvWhenOmitted(t *testing.T) {
	dir := t.TempDir()
	cfgPath := filepath.Join(dir, "config.yaml")

	mgr, err := Load(cfgPath, func(string) (string, error) { return "", errors.New("missing") })
	if err != nil {
		t.Fatal(err)
	}

	_, err = mgr.UpsertProvider("custom", domain.ProviderConfig{
		Name:                    "Custom Agent",
		Command:                 "my-agent",
		Args:                    []string{"--acp"},
		Env:                     map[string]string{"API_KEY": "secret123"},
		Enabled:                 true,
		DefaultPermissionPolicy: domain.PolicyAskUI,
	})
	if err != nil {
		t.Fatalf("UpsertProvider failed: %v", err)
	}

	// Update without Env map -> should preserve existing Env.
	_, err = mgr.UpsertProvider("custom", domain.ProviderConfig{
		Name:                    "Custom Agent v2",
		Command:                 "my-agent",
		Args:                    []string{"--acp"},
		Env:                     nil,
		Enabled:                 false,
		DefaultPermissionPolicy: domain.PolicyReadOnly,
	})
	if err != nil {
		t.Fatalf("second UpsertProvider failed: %v", err)
	}

	// Reload from disk.
	reloaded, err := Load(cfgPath, func(string) (string, error) { return "", errors.New("missing") })
	if err != nil {
		t.Fatalf("reload failed: %v", err)
	}
	p, ok := reloaded.Provider("custom")
	if !ok {
		t.Fatal("custom provider missing after reload")
	}
	if p.Name != "Custom Agent v2" || p.Env["API_KEY"] != "secret123" || p.DefaultPermissionPolicy != domain.PolicyReadOnly {
		t.Fatalf("unexpected reloaded provider: %+v", p)
	}
}
