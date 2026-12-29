package main

import (
	"bytes"
	"context"
	"io"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/alecthomas/kong"

	"github.com/0xRBell/singularity-mcp/internal/acp"
	"github.com/0xRBell/singularity-mcp/internal/config"
	"github.com/0xRBell/singularity-mcp/internal/events"
	"github.com/0xRBell/singularity-mcp/internal/mcpserver"
	"github.com/0xRBell/singularity-mcp/internal/runner"
	"github.com/0xRBell/singularity-mcp/internal/store"
)

func TestCLIParsing(t *testing.T) {
	t.Setenv("SINGULARITY_MCP_CONFIG", "")
	t.Setenv("SINGULARITY_MCP_HOST", "")
	t.Setenv("SINGULARITY_MCP_PORT", "")

	tests := []struct {
		name      string
		args      []string
		wantCmd   string
		wantCfg   string
		wantHost  string
		wantPort  int
		wantURL   string
		wantError bool
	}{
		{
			name:    "default serve with no args",
			args:    []string{},
			wantCmd: "serve",
		},
		{
			name:     "default serve with flags",
			args:     []string{"--config", "/tmp/cfg.yaml", "--host", "0.0.0.0", "--port", "9000"},
			wantCmd:  "serve",
			wantCfg:  "/tmp/cfg.yaml",
			wantHost: "0.0.0.0",
			wantPort: 9000,
		},
		{
			name:     "explicit serve subcommand",
			args:     []string{"serve", "-c", "/tmp/cfg.yaml", "--host", "127.0.0.1", "--port", "4738"},
			wantCmd:  "serve",
			wantCfg:  "/tmp/cfg.yaml",
			wantHost: "127.0.0.1",
			wantPort: 4738,
		},
		{
			name:    "stdio subcommand",
			args:    []string{"stdio", "--config", "/tmp/cfg.yaml", "--url", "http://127.0.0.1:4738/mcp"},
			wantCmd: "stdio",
			wantCfg: "/tmp/cfg.yaml",
			wantURL: "http://127.0.0.1:4738/mcp",
		},
		{
			name:    "config before stdio subcommand",
			args:    []string{"--config", "/tmp/cfg.yaml", "stdio"},
			wantCmd: "stdio",
			wantCfg: "/tmp/cfg.yaml",
		},
		{
			name:      "unknown subcommand rejected",
			args:      []string{"bogus"},
			wantError: true,
		},
		{
			name:      "unknown flag rejected",
			args:      []string{"stdio", "--port", "4737"},
			wantError: true,
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			var app cli
			parser, err := newParser(&app, kong.Writers(io.Discard, io.Discard), kong.Exit(func(int) {}))
			if err != nil {
				t.Fatalf("newParser: %v", err)
			}
			ctx, err := parser.Parse(tc.args)
			if tc.wantError {
				if err == nil {
					t.Fatalf("expected parse error for %v, got command %q", tc.args, ctx.Command())
				}
				return
			}
			if err != nil {
				t.Fatalf("unexpected parse error for %v: %v", tc.args, err)
			}
			if ctx.Command() != tc.wantCmd {
				t.Fatalf("command = %q, want %q", ctx.Command(), tc.wantCmd)
			}
			if app.Config != tc.wantCfg {
				t.Fatalf("config = %q, want %q", app.Config, tc.wantCfg)
			}
			if app.Serve.Host != tc.wantHost {
				t.Fatalf("host = %q, want %q", app.Serve.Host, tc.wantHost)
			}
			if app.Serve.Port != tc.wantPort {
				t.Fatalf("port = %d, want %d", app.Serve.Port, tc.wantPort)
			}
			if app.Stdio.URL != tc.wantURL {
				t.Fatalf("url = %q, want %q", app.Stdio.URL, tc.wantURL)
			}
		})
	}
}

func TestRootHandlerServesUIHealthAndMCP(t *testing.T) {
	ctx := context.Background()
	st, err := store.Open(ctx, ":memory:")
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = st.Close() }()

	cfgMgr, err := config.Load(filepath.Join(t.TempDir(), "config.yaml"), func(string) (string, error) {
		return "/usr/bin/agy", nil
	})
	if err != nil {
		t.Fatal(err)
	}

	bus := events.NewBus()
	pool := acp.NewPool(nil, 5*time.Second)
	gate := acp.NewPermissionGate(5 * time.Second)
	r := runner.New(cfgMgr, st, bus, pool, gate)
	defer r.Shutdown()

	mcpSrv := mcpserver.New(r, "test")
	defer mcpSrv.Close()

	h := buildRootHandler(cfgMgr, r, mcpSrv)

	// 1. /api/health -> 200 JSON
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/api/health", nil))
	if rec.Code != http.StatusOK || !strings.Contains(rec.Body.String(), `"status":"ok"`) {
		t.Fatalf("unexpected /api/health response: %d %s", rec.Code, rec.Body.String())
	}

	// 2. / and /sessions/123 -> 200 HTML (embedded Svelte 5 SPA)
	for _, p := range []string{"/", "/sessions/123"} {
		rec = httptest.NewRecorder()
		h.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, p, nil))
		if rec.Code != http.StatusOK || !strings.Contains(rec.Header().Get("Content-Type"), "text/html") {
			t.Fatalf("unexpected SPA response for %s: %d ct=%q", p, rec.Code, rec.Header().Get("Content-Type"))
		}
	}

	// 3. /mcp tasks/get missing -> 200 JSON-RPC error (proves /mcp is mounted)
	rec = httptest.NewRecorder()
	req := httptest.NewRequest(http.MethodPost, "/mcp", bytes.NewBufferString(`{"jsonrpc":"2.0","id":1,"method":"tasks/get","params":{"taskId":"missing"}}`))
	req.Header.Set("Content-Type", "application/json")
	h.ServeHTTP(rec, req)
	if rec.Code != http.StatusOK || !strings.Contains(rec.Body.String(), `"jsonrpc":"2.0"`) {
		t.Fatalf("unexpected /mcp response: %d %s", rec.Code, rec.Body.String())
	}
}
