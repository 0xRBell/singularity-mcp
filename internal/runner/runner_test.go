package runner

import (
	"context"
	"errors"
	"io"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	acpsdk "github.com/coder/acp-go-sdk"

	"github.com/0xRBell/singularity-mcp/internal/acp"
	"github.com/0xRBell/singularity-mcp/internal/config"
	"github.com/0xRBell/singularity-mcp/internal/domain"
	"github.com/0xRBell/singularity-mcp/internal/events"
	"github.com/0xRBell/singularity-mcp/internal/store"
)

type fakeAgent struct {
	conn           *acpsdk.AgentSideConnection
	supportsResume bool
	supportsLoad   bool
	onPrompt       func(ctx context.Context, conn *acpsdk.AgentSideConnection, req acpsdk.PromptRequest) (acpsdk.PromptResponse, error)
	resumeCalls    atomic.Int32
	loadCalls      atomic.Int32
}

func (f *fakeAgent) Authenticate(context.Context, acpsdk.AuthenticateRequest) (acpsdk.AuthenticateResponse, error) {
	return acpsdk.AuthenticateResponse{}, nil
}
func (f *fakeAgent) Logout(context.Context, acpsdk.LogoutRequest) (acpsdk.LogoutResponse, error) {
	return acpsdk.LogoutResponse{}, nil
}
func (f *fakeAgent) Initialize(context.Context, acpsdk.InitializeRequest) (acpsdk.InitializeResponse, error) {
	caps := acpsdk.AgentCapabilities{
		LoadSession: f.supportsLoad,
	}
	if f.supportsResume {
		caps.SessionCapabilities.Resume = &acpsdk.SessionResumeCapabilities{}
	}
	return acpsdk.InitializeResponse{
		ProtocolVersion:   acpsdk.ProtocolVersionNumber,
		AgentCapabilities: caps,
		AgentInfo:         &acpsdk.Implementation{Name: "fake-acp", Version: "1.0.0"},
	}, nil
}
func (f *fakeAgent) NewSession(context.Context, acpsdk.NewSessionRequest) (acpsdk.NewSessionResponse, error) {
	return acpsdk.NewSessionResponse{SessionId: acpsdk.SessionId("acp-sess-" + domain.NewID())}, nil
}
func (f *fakeAgent) ResumeSession(context.Context, acpsdk.ResumeSessionRequest) (acpsdk.ResumeSessionResponse, error) {
	f.resumeCalls.Add(1)
	return acpsdk.ResumeSessionResponse{}, nil
}
func (f *fakeAgent) LoadSession(context.Context, acpsdk.LoadSessionRequest) (acpsdk.LoadSessionResponse, error) {
	f.loadCalls.Add(1)
	return acpsdk.LoadSessionResponse{}, nil
}
func (f *fakeAgent) CloseSession(context.Context, acpsdk.CloseSessionRequest) (acpsdk.CloseSessionResponse, error) {
	return acpsdk.CloseSessionResponse{}, nil
}
func (f *fakeAgent) DeleteSession(context.Context, acpsdk.DeleteSessionRequest) (acpsdk.DeleteSessionResponse, error) {
	return acpsdk.DeleteSessionResponse{}, nil
}
func (f *fakeAgent) ListSessions(context.Context, acpsdk.ListSessionsRequest) (acpsdk.ListSessionsResponse, error) {
	return acpsdk.ListSessionsResponse{}, nil
}
func (f *fakeAgent) SetSessionConfigOption(context.Context, acpsdk.SetSessionConfigOptionRequest) (acpsdk.SetSessionConfigOptionResponse, error) {
	return acpsdk.SetSessionConfigOptionResponse{}, nil
}
func (f *fakeAgent) SetSessionMode(context.Context, acpsdk.SetSessionModeRequest) (acpsdk.SetSessionModeResponse, error) {
	return acpsdk.SetSessionModeResponse{}, nil
}
func (f *fakeAgent) Cancel(context.Context, acpsdk.CancelNotification) error { return nil }
func (f *fakeAgent) Prompt(ctx context.Context, req acpsdk.PromptRequest) (acpsdk.PromptResponse, error) {
	if f.onPrompt != nil {
		return f.onPrompt(ctx, f.conn, req)
	}
	_ = f.conn.SessionUpdate(ctx, acpsdk.SessionNotification{
		SessionId: req.SessionId,
		Update:    acpsdk.UpdateAgentMessageText("echo: " + req.Prompt[0].Text.Text),
	})
	return acpsdk.PromptResponse{StopReason: acpsdk.StopReasonEndTurn}, nil
}

type fakeSpawner struct {
	mu           sync.Mutex
	spawnCount   atomic.Int32
	makeAgent    func() *fakeAgent
	lastCloseFns []func()
}

func (s *fakeSpawner) Spawn(ctx context.Context, prov domain.ProviderConfig, _ string, client *acp.Client) (*acp.ProcessHandle, error) {
	s.spawnCount.Add(1)
	agent := s.makeAgent()

	c2aR, c2aW := io.Pipe()
	a2cR, a2cW := io.Pipe()
	agent.conn = acpsdk.NewAgentSideConnection(agent, a2cW, c2aR)

	closeFn := func() {
		_ = c2aW.Close()
		_ = c2aR.Close()
		_ = a2cW.Close()
		_ = a2cR.Close()
	}
	s.mu.Lock()
	s.lastCloseFns = append(s.lastCloseFns, closeFn)
	s.mu.Unlock()

	return acp.NewHandleFromPipes(ctx, prov.ID, client, c2aW, a2cR, closeFn)
}

func (s *fakeSpawner) crashLast() {
	s.mu.Lock()
	defer s.mu.Unlock()
	if len(s.lastCloseFns) > 0 {
		s.lastCloseFns[len(s.lastCloseFns)-1]()
	}
}

func newTestRunner(t *testing.T, spawner acp.Spawner, idleTTL, permTimeout time.Duration) (*Runner, string) {
	t.Helper()
	ctx := context.Background()
	st, err := store.Open(ctx, ":memory:")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = st.Close() })

	cfgPath := t.TempDir() + "/config.yaml"
	cfgMgr, err := config.Load(cfgPath, func(bin string) (string, error) {
		return "/usr/bin/" + bin, nil
	})
	if err != nil {
		t.Fatal(err)
	}

	bus := events.NewBus()
	pool := acp.NewPool(spawner, idleTTL)
	gate := acp.NewPermissionGate(permTimeout)
	r := New(cfgMgr, st, bus, pool, gate)
	t.Cleanup(func() { r.Shutdown() })
	return r, t.TempDir()
}

func TestRunnerCreateWarmResumeAndColdResume(t *testing.T) {
	ctx := context.Background()
	var lastAgent *fakeAgent
	sp := &fakeSpawner{
		makeAgent: func() *fakeAgent {
			a := &fakeAgent{supportsResume: true}
			lastAgent = a
			return a
		},
	}

	r, cwd := newTestRunner(t, sp, 120*time.Millisecond, 2*time.Second)

	sess, run1, err := r.CreateSession(ctx, CreateSessionParams{
		ProviderID: "agy",
		Prompt:     "hello world",
		Cwd:        cwd,
	})
	if err != nil {
		t.Fatalf("CreateSession failed: %v", err)
	}
	got1, err := r.WaitForRun(ctx, run1.ID, 3*time.Second, nil)
	if err != nil || got1.Status != domain.RunCompleted || got1.OutputText != "echo: hello world" {
		t.Fatalf("unexpected run1: %+v err=%v", got1, err)
	}
	if sp.spawnCount.Load() != 1 {
		t.Fatalf("expected 1 spawn, got %d", sp.spawnCount.Load())
	}

	// Warm resume within idle TTL reuses live process (spawnCount stays 1).
	_, run2, err := r.ResumeSession(ctx, ResumeSessionParams{
		SessionID: sess.ID,
		Prompt:    "follow up",
	})
	if err != nil {
		t.Fatalf("warm ResumeSession failed: %v", err)
	}
	got2, err := r.WaitForRun(ctx, run2.ID, 3*time.Second, nil)
	if err != nil || got2.Status != domain.RunCompleted || got2.OutputText != "echo: follow up" {
		t.Fatalf("unexpected run2: %+v err=%v", got2, err)
	}
	if sp.spawnCount.Load() != 1 {
		t.Fatalf("expected warm pool reuse (spawnCount=1), got %d", sp.spawnCount.Load())
	}

	// Wait for idle TTL eviction -> cold resume spawns new process and calls ResumeSession.
	time.Sleep(250 * time.Millisecond)
	_, run3, err := r.ResumeSession(ctx, ResumeSessionParams{
		SessionID: sess.ID,
		Prompt:    "after eviction",
	})
	if err != nil {
		t.Fatalf("cold ResumeSession failed: %v", err)
	}
	got3, err := r.WaitForRun(ctx, run3.ID, 3*time.Second, nil)
	if err != nil || got3.Status != domain.RunCompleted || got3.OutputText != "echo: after eviction" {
		t.Fatalf("unexpected run3: %+v err=%v", got3, err)
	}
	if sp.spawnCount.Load() != 2 || lastAgent.resumeCalls.Load() != 1 {
		t.Fatalf("expected cold respawn + ResumeSession call, spawns=%d resumes=%d", sp.spawnCount.Load(), lastAgent.resumeCalls.Load())
	}
}

func TestRunnerColdResumeNotResumable(t *testing.T) {
	ctx := context.Background()
	sp := &fakeSpawner{
		makeAgent: func() *fakeAgent {
			return &fakeAgent{supportsResume: false, supportsLoad: false}
		},
	}

	r, cwd := newTestRunner(t, sp, 60*time.Millisecond, 2*time.Second)

	sess, run1, err := r.CreateSession(ctx, CreateSessionParams{
		ProviderID: "codex",
		Prompt:     "turn 1",
		Cwd:        cwd,
	})
	if err != nil {
		t.Fatal(err)
	}
	_, _ = r.WaitForRun(ctx, run1.ID, 2*time.Second, nil)

	// Evict immediately and try cold resume -> fails with session_not_resumable.
	r.pool.Evict(sess.ID)
	_, run2, err := r.ResumeSession(ctx, ResumeSessionParams{
		SessionID: sess.ID,
		Prompt:    "turn 2",
	})
	if err != nil {
		t.Fatal(err)
	}
	got2, err := r.WaitForRun(ctx, run2.ID, 2*time.Second, nil)
	if err != nil || got2.Status != domain.RunFailed || got2.Error == "" {
		t.Fatalf("expected failed run with session_not_resumable, got %+v err=%v", got2, err)
	}
}

func TestRunnerConcurrentResumeRejectedAsBusy(t *testing.T) {
	ctx := context.Background()
	releasePrompt := make(chan struct{})
	sp := &fakeSpawner{
		makeAgent: func() *fakeAgent {
			return &fakeAgent{
				onPrompt: func(pctx context.Context, conn *acpsdk.AgentSideConnection, req acpsdk.PromptRequest) (acpsdk.PromptResponse, error) {
					select {
					case <-releasePrompt:
						return acpsdk.PromptResponse{StopReason: acpsdk.StopReasonEndTurn}, nil
					case <-pctx.Done():
						return acpsdk.PromptResponse{StopReason: acpsdk.StopReasonCancelled}, nil
					}
				},
			}
		},
	}

	r, cwd := newTestRunner(t, sp, 5*time.Second, 2*time.Second)
	sess, run1, err := r.CreateSession(ctx, CreateSessionParams{
		ProviderID: "agy",
		Prompt:     "slow turn",
		Cwd:        cwd,
	})
	if err != nil {
		t.Fatal(err)
	}

	// Concurrent resume on busy session must fail with ErrSessionBusy.
	_, _, err = r.ResumeSession(ctx, ResumeSessionParams{
		SessionID: sess.ID,
		Prompt:    "overlapping turn",
	})
	if !errors.Is(err, domain.ErrSessionBusy) {
		t.Fatalf("expected ErrSessionBusy, got %v", err)
	}

	close(releasePrompt)
	got1, _ := r.WaitForRun(ctx, run1.ID, 2*time.Second, nil)
	if got1.Status != domain.RunCompleted {
		t.Fatalf("expected original run to complete cleanly, got %+v", got1)
	}
}

func TestRunnerAskUIApproveAndCrashHandling(t *testing.T) {
	ctx := context.Background()
	sp := &fakeSpawner{
		makeAgent: func() *fakeAgent {
			return &fakeAgent{
				onPrompt: func(pctx context.Context, conn *acpsdk.AgentSideConnection, req acpsdk.PromptRequest) (acpsdk.PromptResponse, error) {
					resp, err := conn.RequestPermission(pctx, acpsdk.RequestPermissionRequest{
						SessionId: req.SessionId,
						ToolCall:  acpsdk.ToolCallUpdate{Title: acpsdk.PatchSet("bash"), Kind: acpsdk.PatchSet(acpsdk.ToolKindExecute)},
						Options: []acpsdk.PermissionOption{
							{OptionId: "allow_once", Name: "Allow", Kind: acpsdk.PermissionOptionKindAllowOnce},
							{OptionId: "reject_once", Name: "Reject", Kind: acpsdk.PermissionOptionKindRejectOnce},
						},
					})
					if err != nil {
						return acpsdk.PromptResponse{}, err
					}
					if resp.Outcome.Selected != nil && resp.Outcome.Selected.OptionId == "allow_once" {
						_ = conn.SessionUpdate(pctx, acpsdk.SessionNotification{
							SessionId: req.SessionId,
							Update:    acpsdk.UpdateAgentMessageText("approved-and-done"),
						})
					}
					return acpsdk.PromptResponse{StopReason: acpsdk.StopReasonEndTurn}, nil
				},
			}
		},
	}

	r, cwd := newTestRunner(t, sp, 5*time.Second, 5*time.Second)
	sub, unsub := r.Bus().Subscribe(32)
	defer unsub()

	_, run1, err := r.CreateSession(ctx, CreateSessionParams{
		ProviderID:       "agy",
		Prompt:           "run shell",
		Cwd:              cwd,
		PermissionPolicy: domain.PolicyAskUI,
	})
	if err != nil {
		t.Fatal(err)
	}

	// Wait for permission.requested event.
	var pr domain.PermissionRequest
	deadline := time.After(3 * time.Second)
	for pr.ID == "" {
		select {
		case msg := <-sub:
			if msg.Type == events.TypePermissionRequested && msg.RunID == run1.ID {
				pr = msg.Payload.(domain.PermissionRequest)
			}
		case <-deadline:
			t.Fatal("timed out waiting for permission.requested")
		}
	}

	if _, err := r.ResolvePermission(ctx, pr.ID, true, "allow_once"); err != nil {
		t.Fatalf("ResolvePermission failed: %v", err)
	}

	got1, err := r.WaitForRun(ctx, run1.ID, 3*time.Second, nil)
	if err != nil || got1.Status != domain.RunCompleted || got1.OutputText != "approved-and-done" {
		t.Fatalf("expected approved-and-done, got %+v err=%v", got1, err)
	}

	// Now test unexpected subprocess crash mid-run.
	crashStarted := make(chan struct{})
	sp.makeAgent = func() *fakeAgent {
		return &fakeAgent{
			onPrompt: func(pctx context.Context, conn *acpsdk.AgentSideConnection, req acpsdk.PromptRequest) (acpsdk.PromptResponse, error) {
				close(crashStarted)
				<-pctx.Done()
				return acpsdk.PromptResponse{}, pctx.Err()
			},
		}
	}
	sessCrash, runCrash, err := r.CreateSession(ctx, CreateSessionParams{
		ProviderID: "agy",
		Prompt:     "crash me",
		Cwd:        cwd,
	})
	if err != nil {
		t.Fatal(err)
	}
	<-crashStarted
	sp.crashLast()

	gotCrash, err := r.WaitForRun(ctx, runCrash.ID, 3*time.Second, nil)
	if err != nil || gotCrash.Status != domain.RunFailed {
		t.Fatalf("expected failed run after subprocess crash, got %+v err=%v", gotCrash, err)
	}
	if _, warm := r.pool.Get(sessCrash.ID); warm {
		t.Fatal("expected dead handle evicted from warm pool")
	}
}
