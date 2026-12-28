package mcpserver

import (
	"bytes"
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"testing"
	"time"

	acpsdk "github.com/coder/acp-go-sdk"
	"github.com/modelcontextprotocol/go-sdk/mcp"

	"github.com/0xRBell/singularity-mcp/internal/acp"
	"github.com/0xRBell/singularity-mcp/internal/config"
	"github.com/0xRBell/singularity-mcp/internal/domain"
	"github.com/0xRBell/singularity-mcp/internal/events"
	"github.com/0xRBell/singularity-mcp/internal/runner"
	"github.com/0xRBell/singularity-mcp/internal/store"
)

type testFakeAgent struct {
	conn     *acpsdk.AgentSideConnection
	onPrompt func(ctx context.Context, conn *acpsdk.AgentSideConnection, req acpsdk.PromptRequest) (acpsdk.PromptResponse, error)
}

func (f *testFakeAgent) Authenticate(context.Context, acpsdk.AuthenticateRequest) (acpsdk.AuthenticateResponse, error) {
	return acpsdk.AuthenticateResponse{}, nil
}
func (f *testFakeAgent) Logout(context.Context, acpsdk.LogoutRequest) (acpsdk.LogoutResponse, error) {
	return acpsdk.LogoutResponse{}, nil
}
func (f *testFakeAgent) Initialize(context.Context, acpsdk.InitializeRequest) (acpsdk.InitializeResponse, error) {
	return acpsdk.InitializeResponse{
		ProtocolVersion: acpsdk.ProtocolVersionNumber,
		AgentCapabilities: acpsdk.AgentCapabilities{
			SessionCapabilities: acpsdk.SessionCapabilities{Resume: &acpsdk.SessionResumeCapabilities{}},
		},
	}, nil
}
func (f *testFakeAgent) NewSession(context.Context, acpsdk.NewSessionRequest) (acpsdk.NewSessionResponse, error) {
	return acpsdk.NewSessionResponse{SessionId: acpsdk.SessionId("acp-" + domain.NewID())}, nil
}
func (f *testFakeAgent) ResumeSession(context.Context, acpsdk.ResumeSessionRequest) (acpsdk.ResumeSessionResponse, error) {
	return acpsdk.ResumeSessionResponse{}, nil
}
func (f *testFakeAgent) CloseSession(context.Context, acpsdk.CloseSessionRequest) (acpsdk.CloseSessionResponse, error) {
	return acpsdk.CloseSessionResponse{}, nil
}
func (f *testFakeAgent) DeleteSession(context.Context, acpsdk.DeleteSessionRequest) (acpsdk.DeleteSessionResponse, error) {
	return acpsdk.DeleteSessionResponse{}, nil
}
func (f *testFakeAgent) ListSessions(context.Context, acpsdk.ListSessionsRequest) (acpsdk.ListSessionsResponse, error) {
	return acpsdk.ListSessionsResponse{}, nil
}
func (f *testFakeAgent) SetSessionConfigOption(context.Context, acpsdk.SetSessionConfigOptionRequest) (acpsdk.SetSessionConfigOptionResponse, error) {
	return acpsdk.SetSessionConfigOptionResponse{}, nil
}
func (f *testFakeAgent) SetSessionMode(context.Context, acpsdk.SetSessionModeRequest) (acpsdk.SetSessionModeResponse, error) {
	return acpsdk.SetSessionModeResponse{}, nil
}
func (f *testFakeAgent) Cancel(context.Context, acpsdk.CancelNotification) error { return nil }
func (f *testFakeAgent) Prompt(ctx context.Context, req acpsdk.PromptRequest) (acpsdk.PromptResponse, error) {
	if f.onPrompt != nil {
		return f.onPrompt(ctx, f.conn, req)
	}
	_ = f.conn.SessionUpdate(ctx, acpsdk.SessionNotification{
		SessionId: req.SessionId,
		Update:    acpsdk.UpdateAgentMessageText("done: " + req.Prompt[0].Text.Text),
	})
	return acpsdk.PromptResponse{StopReason: acpsdk.StopReasonEndTurn}, nil
}

type testSpawner struct {
	onPrompt func(ctx context.Context, conn *acpsdk.AgentSideConnection, req acpsdk.PromptRequest) (acpsdk.PromptResponse, error)
}

func (s *testSpawner) Spawn(ctx context.Context, prov domain.ProviderConfig, _ string, client *acp.Client) (*acp.ProcessHandle, error) {
	a := &testFakeAgent{onPrompt: s.onPrompt}
	c2aR, c2aW := io.Pipe()
	a2cR, a2cW := io.Pipe()
	a.conn = acpsdk.NewAgentSideConnection(a, a2cW, c2aR)
	return acp.NewHandleFromPipes(ctx, prov.ID, client, c2aW, a2cR, func() {
		_ = c2aW.Close()
		_ = c2aR.Close()
		_ = a2cW.Close()
		_ = a2cR.Close()
	})
}

func setupTestMCP(t *testing.T, sp acp.Spawner) (*Server, *runner.Runner, string) {
	t.Helper()
	ctx := context.Background()
	st, err := store.Open(ctx, ":memory:")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = st.Close() })

	cfgPath := filepath.Join(t.TempDir(), "config.yaml")
	cfgMgr, err := config.Load(cfgPath, func(bin string) (string, error) { return "/usr/bin/" + bin, nil })
	if err != nil {
		t.Fatal(err)
	}
	_, _ = cfgMgr.UpsertProvider("agy", domain.ProviderConfig{
		Name:                    "Antigravity",
		Command:                 "agy",
		Args:                    []string{"acp"},
		Env:                     map[string]string{"SECRET_API_KEY": "do-not-leak"},
		Enabled:                 true,
		DefaultPermissionPolicy: domain.PolicyReadOnly,
	})

	bus := events.NewBus()
	pool := acp.NewPool(sp, 5*time.Second)
	gate := acp.NewPermissionGate(5 * time.Second)
	r := runner.New(cfgMgr, st, bus, pool, gate)
	t.Cleanup(func() { r.Shutdown() })

	srv := New(r, "test")
	t.Cleanup(func() { srv.Close() })
	return srv, r, t.TempDir()
}

func TestMCPToolsTimeoutFallbackAndResourceSubscription(t *testing.T) {
	ctx := context.Background()
	release := make(chan struct{})
	sp := &testSpawner{
		onPrompt: func(pctx context.Context, conn *acpsdk.AgentSideConnection, req acpsdk.PromptRequest) (acpsdk.PromptResponse, error) {
			select {
			case <-release:
				_ = conn.SessionUpdate(pctx, acpsdk.SessionNotification{
					SessionId: req.SessionId,
					Update:    acpsdk.UpdateAgentMessageText("final-review-output"),
				})
				return acpsdk.PromptResponse{StopReason: acpsdk.StopReasonEndTurn}, nil
			case <-pctx.Done():
				return acpsdk.PromptResponse{StopReason: acpsdk.StopReasonCancelled}, nil
			}
		},
	}

	srv, _, cwd := setupTestMCP(t, sp)

	resourceUpdatedCh := make(chan string, 8)
	eventLogCh := make(chan string, 8)

	client := mcp.NewClient(&mcp.Implementation{Name: "test-harness", Version: "1.0.0"}, &mcp.ClientOptions{
		ResourceUpdatedHandler: func(_ context.Context, req *mcp.ResourceUpdatedNotificationRequest) {
			resourceUpdatedCh <- req.Params.URI
		},
		LoggingMessageHandler: func(_ context.Context, req *mcp.LoggingMessageRequest) {
			if req.Params.Logger == "io.modelcontextprotocol/events" {
				b, _ := json.Marshal(req.Params.Data)
				eventLogCh <- string(b)
			}
		},
	})

	c2s, s2c := mcp.NewInMemoryTransports()
	if _, err := srv.MCPServer().Connect(ctx, s2c, nil); err != nil {
		t.Fatal(err)
	}
	cs, err := client.Connect(ctx, c2s, nil)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = cs.Close() }()

	// 1. list_providers must NOT leak env secrets.
	lpRes, err := cs.CallTool(ctx, &mcp.CallToolParams{Name: "list_providers"})
	if err != nil {
		t.Fatalf("list_providers failed: %v", err)
	}
	lpJSON, _ := json.Marshal(lpRes)
	if strings.Contains(string(lpJSON), "do-not-leak") || strings.Contains(string(lpJSON), "SECRET_API_KEY") {
		t.Fatalf("list_providers leaked secret env: %s", lpJSON)
	}

	// 2. Sync create_session with 1s timeout falls back to background running without cancelling.
	csRes, err := cs.CallTool(ctx, &mcp.CallToolParams{
		Name: "create_session",
		Arguments: map[string]any{
			"provider":        "agy",
			"prompt":          "review PR",
			"cwd":             cwd,
			"timeout_seconds": 1,
		},
	})
	if err != nil {
		t.Fatalf("create_session failed: %v", err)
	}
	var out runToolOutput
	rawStructured, _ := json.Marshal(csRes.StructuredContent)
	if err := json.Unmarshal(rawStructured, &out); err != nil {
		t.Fatalf("unmarshal structured output: %v", err)
	}
	if out.Status != domain.RunRunning || out.RunID == "" || out.DashboardURL == "" || out.NextAction == "" {
		t.Fatalf("expected running background fallback, got %+v", out)
	}

	// 3. Subscribe to singularity://runs/{run_id}, enable info logging for events, and release agent.
	if err := cs.SetLoggingLevel(ctx, &mcp.SetLoggingLevelParams{Level: "info"}); err != nil {
		t.Fatalf("SetLoggingLevel failed: %v", err)
	}
	if err := cs.Subscribe(ctx, &mcp.SubscribeParams{URI: out.ResourceURI}); err != nil {
		t.Fatalf("Subscribe failed: %v", err)
	}
	close(release)

	select {
	case uri := <-resourceUpdatedCh:
		if uri != out.ResourceURI {
			t.Fatalf("expected ResourceUpdated for %s, got %s", out.ResourceURI, uri)
		}
	case <-time.After(3 * time.Second):
		t.Fatal("timed out waiting for notifications/resources/updated")
	}

	select {
	case ev := <-eventLogCh:
		if !strings.Contains(ev, "run.completed") {
			t.Fatalf("expected run.completed event notification, got %s", ev)
		}
	case <-time.After(3 * time.Second):
		t.Fatal("timed out waiting for io.modelcontextprotocol/events notification")
	}

	// 4. Read the subscribed resource -> returns final compact output.
	readRes, err := cs.ReadResource(ctx, &mcp.ReadResourceParams{URI: out.ResourceURI})
	if err != nil || len(readRes.Contents) == 0 {
		t.Fatalf("ReadResource failed: %v", err)
	}
	if !strings.Contains(readRes.Contents[0].Text, "final-review-output") {
		t.Fatalf("unexpected resource text: %s", readRes.Contents[0].Text)
	}

	// 5. get_run returns completed output.
	grRes, err := cs.CallTool(ctx, &mcp.CallToolParams{
		Name:      "get_run",
		Arguments: map[string]any{"run_id": out.RunID, "wait_seconds": 2},
	})
	if err != nil {
		t.Fatalf("get_run failed: %v", err)
	}
	var grOut runToolOutput
	b, _ := json.Marshal(grRes.StructuredContent)
	_ = json.Unmarshal(b, &grOut)
	if grOut.Status != domain.RunCompleted || grOut.Output != "final-review-output" {
		t.Fatalf("unexpected get_run output: %+v", grOut)
	}
}

func TestMCPTasksHTTPLifecycle(t *testing.T) {
	release := make(chan struct{})
	sp := &testSpawner{
		onPrompt: func(pctx context.Context, conn *acpsdk.AgentSideConnection, req acpsdk.PromptRequest) (acpsdk.PromptResponse, error) {
			select {
			case <-release:
				_ = conn.SessionUpdate(pctx, acpsdk.SessionNotification{
					SessionId: req.SessionId,
					Update:    acpsdk.UpdateAgentMessageText("task-result-ok"),
				})
				return acpsdk.PromptResponse{StopReason: acpsdk.StopReasonEndTurn}, nil
			case <-pctx.Done():
				return acpsdk.PromptResponse{StopReason: acpsdk.StopReasonCancelled}, nil
			}
		},
	}

	srv, r, cwd := setupTestMCP(t, sp)
	h := srv.HTTPHandler()

	postRPC := func(payload map[string]any) map[string]any {
		b, _ := json.Marshal(payload)
		rec := httptest.NewRecorder()
		req := httptest.NewRequest(http.MethodPost, "/mcp", bytes.NewReader(b))
		req.Header.Set("Content-Type", "application/json")
		h.ServeHTTP(rec, req)
		if rec.Code != http.StatusOK {
			t.Fatalf("expected 200, got %d: %s", rec.Code, rec.Body.String())
		}
		var out map[string]any
		if err := json.Unmarshal(rec.Body.Bytes(), &out); err != nil {
			t.Fatalf("unmarshal rpc response: %v", err)
		}
		return out
	}

	// 1. Task-augmented tools/call for create_session.
	resp := postRPC(map[string]any{
		"jsonrpc": "2.0",
		"id":      1,
		"method":  "tools/call",
		"params": map[string]any{
			"name": "create_session",
			"arguments": map[string]any{
				"provider": "agy",
				"prompt":   "task prompt",
				"cwd":      cwd,
			},
			"task": map[string]any{"ttl": 60000},
		},
	})
	resMap := resp["result"].(map[string]any)
	taskMap := resMap["task"].(map[string]any)
	taskID := taskMap["taskId"].(string)
	if taskMap["status"] != "working" || taskID == "" {
		t.Fatalf("unexpected task handle: %+v", taskMap)
	}

	// 2. tasks/get while running -> working.
	getResp := postRPC(map[string]any{
		"jsonrpc": "2.0",
		"id":      2,
		"method":  "tasks/get",
		"params":  map[string]any{"taskId": taskID},
	})
	if getResp["result"].(map[string]any)["status"] != "working" {
		t.Fatalf("expected working, got %+v", getResp)
	}

	// 3. Complete run and fetch tasks/result.
	close(release)
	_, _ = r.WaitForRun(context.Background(), taskID, 3*time.Second, nil)

	resResp := postRPC(map[string]any{
		"jsonrpc": "2.0",
		"id":      3,
		"method":  "tasks/result",
		"params":  map[string]any{"taskId": taskID},
	})
	sc := resResp["result"].(map[string]any)["structuredContent"].(map[string]any)
	if sc["status"] != "completed" || sc["output"] != "task-result-ok" {
		t.Fatalf("unexpected tasks/result: %+v", sc)
	}
}

func TestMCPSkillResourceAndPrompt(t *testing.T) {
	ctx := context.Background()
	srv, _, _ := setupTestMCP(t, &testSpawner{})

	client := mcp.NewClient(&mcp.Implementation{Name: "test-harness", Version: "1.0.0"}, nil)
	c2s, s2c := mcp.NewInMemoryTransports()
	if _, err := srv.MCPServer().Connect(ctx, s2c, nil); err != nil {
		t.Fatal(err)
	}
	cs, err := client.Connect(ctx, c2s, nil)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = cs.Close() }()

	// Server instructions should point clients to the skill resource and core guardrails.
	initRes := cs.InitializeResult()
	if initRes == nil || !strings.Contains(initRes.Instructions, orchestrateSkillResourceURI) {
		t.Fatalf("expected server instructions to reference %s, got %+v", orchestrateSkillResourceURI, initRes)
	}

	// Concrete resource should be listed and readable as markdown.
	listRes, err := cs.ListResources(ctx, nil)
	if err != nil {
		t.Fatalf("ListResources failed: %v", err)
	}
	foundResource := false
	for _, r := range listRes.Resources {
		if r.URI == orchestrateSkillResourceURI {
			foundResource = true
			if r.MIMEType != "text/markdown" {
				t.Fatalf("expected text/markdown MIME type, got %q", r.MIMEType)
			}
		}
	}
	if !foundResource {
		t.Fatalf("expected %s in ListResources, got %+v", orchestrateSkillResourceURI, listRes.Resources)
	}

	readRes, err := cs.ReadResource(ctx, &mcp.ReadResourceParams{URI: orchestrateSkillResourceURI})
	if err != nil || len(readRes.Contents) == 0 {
		t.Fatalf("ReadResource(%s) failed: %v", orchestrateSkillResourceURI, err)
	}
	if !strings.Contains(readRes.Contents[0].Text, "name: singularity-orchestrate") {
		t.Fatalf("unexpected skill content: %s", readRes.Contents[0].Text)
	}

	// Prompt should be listed and return the playbook (plus optional goal message).
	promptsRes, err := cs.ListPrompts(ctx, nil)
	if err != nil {
		t.Fatalf("ListPrompts failed: %v", err)
	}
	foundPrompt := false
	for _, p := range promptsRes.Prompts {
		if p.Name == orchestrateSkillName {
			foundPrompt = true
		}
	}
	if !foundPrompt {
		t.Fatalf("expected %s prompt in ListPrompts, got %+v", orchestrateSkillName, promptsRes.Prompts)
	}

	noGoal, err := cs.GetPrompt(ctx, &mcp.GetPromptParams{Name: orchestrateSkillName})
	if err != nil {
		t.Fatalf("GetPrompt failed: %v", err)
	}
	if len(noGoal.Messages) != 1 {
		t.Fatalf("expected 1 message without goal, got %d", len(noGoal.Messages))
	}

	withGoal, err := cs.GetPrompt(ctx, &mcp.GetPromptParams{
		Name:      orchestrateSkillName,
		Arguments: map[string]string{"goal": "run parallel code reviews"},
	})
	if err != nil {
		t.Fatalf("GetPrompt with goal failed: %v", err)
	}
	if len(withGoal.Messages) != 2 {
		t.Fatalf("expected 2 messages with goal, got %d", len(withGoal.Messages))
	}
	tc, ok := withGoal.Messages[1].Content.(*mcp.TextContent)
	if !ok || !strings.Contains(tc.Text, "run parallel code reviews") {
		t.Fatalf("expected goal text in second prompt message, got %#v", withGoal.Messages[1].Content)
	}
}
