package httpapi

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/0xRBell/singularity-mcp/internal/acp"
	"github.com/0xRBell/singularity-mcp/internal/config"
	"github.com/0xRBell/singularity-mcp/internal/domain"
	"github.com/0xRBell/singularity-mcp/internal/events"
	"github.com/0xRBell/singularity-mcp/internal/runner"
	"github.com/0xRBell/singularity-mcp/internal/store"
)

func setupTestAPI(t *testing.T, authToken string) (*API, *runner.Runner) {
	t.Helper()
	ctx := context.Background()
	st, err := store.Open(ctx, ":memory:")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = st.Close() })

	cfgPath := filepath.Join(t.TempDir(), "config.yaml")
	if authToken != "" {
		_ = os.WriteFile(cfgPath, []byte("server:\n  auth_token: "+authToken+"\n"), 0o600)
	}
	cfgMgr, err := config.Load(cfgPath, func(bin string) (string, error) {
		return "/usr/bin/" + bin, nil
	})
	if err != nil {
		t.Fatal(err)
	}

	bus := events.NewBus()
	pool := acp.NewPool(nil, 5*time.Second)
	gate := acp.NewPermissionGate(5 * time.Second)
	r := runner.New(cfgMgr, st, bus, pool, gate)
	t.Cleanup(func() { r.Shutdown() })
	return New(r, "test"), r
}

func TestBearerAuthMiddleware(t *testing.T) {
	api, _ := setupTestAPI(t, "top-secret-token")
	h := api.Handler()

	// Unauthenticated /api/health and /api/providers -> 401 when auth_token is set.
	for _, p := range []string{"/api/health", "/api/providers"} {
		rec := httptest.NewRecorder()
		h.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, p, nil))
		if rec.Code != http.StatusUnauthorized {
			t.Fatalf("expected 401 without token on %s, got %d", p, rec.Code)
		}
	}

	// Valid Bearer token -> 200.
	rec := httptest.NewRecorder()
	req := httptest.NewRequest(http.MethodGet, "/api/providers", nil)
	req.Header.Set("Authorization", "Bearer top-secret-token")
	h.ServeHTTP(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("expected 200 with valid bearer token, got %d", rec.Code)
	}

	// Spoofed localhost prefix origin must NOT receive CORS allow header.
	rec = httptest.NewRecorder()
	corsReq := httptest.NewRequest(http.MethodGet, "/api/providers", nil)
	corsReq.Header.Set("Authorization", "Bearer top-secret-token")
	corsReq.Header.Set("Origin", "http://localhost:80.evil.com")
	h.ServeHTTP(rec, corsReq)
	if got := rec.Header().Get("Access-Control-Allow-Origin"); got != "" {
		t.Fatalf("expected empty CORS header for spoofed origin, got %q", got)
	}
}

func TestDuplicatePermissionResolveReturns409(t *testing.T) {
	api, r := setupTestAPI(t, "")
	h := api.Handler()

	ctx := context.Background()
	now := domain.NowUTC()
	sessID := domain.NewID()
	runID := domain.NewID()
	prID := domain.NewID()
	_ = r.Store().CreateSession(ctx, domain.Session{
		ID: sessID, ProviderID: "agy", Cwd: "/tmp", Title: "t", PermissionPolicy: domain.PolicyAskUI, Status: domain.SessionWaitingPermission, CreatedAt: now, UpdatedAt: now,
	})
	_ = r.Store().CreateRun(ctx, domain.Run{
		ID: runID, SessionID: sessID, Prompt: "p", Status: domain.RunWaitingPermission, StartedAt: now,
	})
	_ = r.Store().CreatePermissionRequest(ctx, domain.PermissionRequest{
		ID: prID, RunID: runID, SessionID: sessID, ToolName: "bash", Kind: domain.PermShell, DetailsJSON: `{}`, Status: domain.PermPending, CreatedAt: now,
	})

	rec1 := httptest.NewRecorder()
	req1 := httptest.NewRequest(http.MethodPost, "/api/permissions/"+prID+"/resolve", bytes.NewBufferString(`{"decision":"approve","option_id":"allow_once"}`))
	req1.Header.Set("Content-Type", "application/json")
	h.ServeHTTP(rec1, req1)
	if rec1.Code != http.StatusOK {
		t.Fatalf("expected 200 on first resolve, got %d: %s", rec1.Code, rec1.Body.String())
	}

	rec2 := httptest.NewRecorder()
	req2 := httptest.NewRequest(http.MethodPost, "/api/permissions/"+prID+"/resolve", bytes.NewBufferString(`{"decision":"deny"}`))
	req2.Header.Set("Content-Type", "application/json")
	h.ServeHTTP(rec2, req2)
	if rec2.Code != http.StatusConflict {
		t.Fatalf("expected 409 Conflict on duplicate resolve, got %d: %s", rec2.Code, rec2.Body.String())
	}
	if !strings.Contains(rec2.Body.String(), `"permission_request"`) || !strings.Contains(rec2.Body.String(), `"approved"`) {
		t.Fatalf("expected 409 response to include resolved permission_request, got %s", rec2.Body.String())
	}
}

type pipeResponseWriter struct {
	header http.Header
	w      *io.PipeWriter
	code   int
}

func (p *pipeResponseWriter) Header() http.Header         { return p.header }
func (p *pipeResponseWriter) WriteHeader(statusCode int)  { p.code = statusCode }
func (p *pipeResponseWriter) Write(b []byte) (int, error) { return p.w.Write(b) }
func (p *pipeResponseWriter) Flush()                      {}

func TestSSEStreamsEventsInOrder(t *testing.T) {
	api, r := setupTestAPI(t, "")
	h := api.Handler()

	pr, pw := io.Pipe()
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()

	req := httptest.NewRequest(http.MethodGet, "/api/events", nil).WithContext(ctx)
	rw := &pipeResponseWriter{header: make(http.Header), w: pw}

	done := make(chan struct{})
	go func() {
		defer close(done)
		h.ServeHTTP(rw, req)
		_ = pw.Close()
	}()

	scanner := bufio.NewScanner(pr)
	// Read initial ": connected" comment + blank line.
	scanner.Scan()
	scanner.Scan()

	r.Bus().PublishRunEvent(domain.RunEvent{ID: 1, RunID: "r1", SessionID: "s1", Kind: domain.EventTextChunk, PayloadJSON: `{"text":"hi"}`})
	r.Bus().PublishPermissionRequested(domain.PermissionRequest{ID: "p1", RunID: "r1", SessionID: "s1", ToolName: "bash", Kind: domain.PermShell})
	r.Bus().PublishRunUpdated(domain.Run{ID: "r1", SessionID: "s1", Status: domain.RunCompleted})

	expected := []string{"run.event", "permission.requested", "run.updated"}
	for _, want := range expected {
		var eventName, dataLine string
		for scanner.Scan() {
			line := scanner.Text()
			if strings.HasPrefix(line, "event: ") {
				eventName = strings.TrimPrefix(line, "event: ")
			} else if strings.HasPrefix(line, "data: ") {
				dataLine = strings.TrimPrefix(line, "data: ")
			} else if line == "" && eventName != "" {
				break
			}
		}
		if eventName != want {
			t.Fatalf("expected SSE event %q, got %q (data=%s)", want, eventName, dataLine)
		}
		var parsed map[string]any
		if err := json.Unmarshal([]byte(dataLine), &parsed); err != nil {
			t.Fatalf("invalid SSE JSON payload: %v", err)
		}
	}
	cancel()
	_ = pr.Close()
	<-done
}
