package main

import (
	"bytes"
	"context"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/0xRBell/singularity-mcp/internal/acp"
	"github.com/0xRBell/singularity-mcp/internal/config"
	"github.com/0xRBell/singularity-mcp/internal/events"
	"github.com/0xRBell/singularity-mcp/internal/mcpserver"
	"github.com/0xRBell/singularity-mcp/internal/runner"
	"github.com/0xRBell/singularity-mcp/internal/store"
)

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
