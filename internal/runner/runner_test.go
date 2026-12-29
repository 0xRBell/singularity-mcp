package runner

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"strings"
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
	supportsResume    bool
	supportsLoad      bool
	configOpts        []acpsdk.SessionConfigOption
	onSetConfigOption func(context.Context, acpsdk.SetSessionConfigOptionRequest) (acpsdk.SetSessionConfigOptionResponse, error)
	onPrompt          func(ctx context.Context, conn *acpsdk.AgentSideConnection, req acpsdk.PromptRequest) (acpsdk.PromptResponse, error)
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
	return acpsdk.NewSessionResponse{
		SessionId:     acpsdk.SessionId("acp-sess-" + domain.NewID()),
		ConfigOptions: f.configOpts,
	}, nil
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
func (f *fakeAgent) SetSessionConfigOption(ctx context.Context, req acpsdk.SetSessionConfigOptionRequest) (acpsdk.SetSessionConfigOptionResponse, error) {
	if f.onSetConfigOption != nil {
		return f.onSetConfigOption(ctx, req)
	}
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

	// Now test unexpected subprocess crash mid-run (evict the warm agy handle first so the new crashing agent is spawned).
	r.pool.Evict("agy")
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

func TestRunnerModelOverrideErrors(t *testing.T) {
	ctx := context.Background()
	modelCat := acpsdk.SessionConfigOptionCategoryModel
	ungroupedModels := acpsdk.SessionConfigSelectOptionsUngrouped{
		{Value: "grok-4.7", Name: "Grok 4.7"},
	}
	modelOpts := []acpsdk.SessionConfigOption{
		{
			Select: &acpsdk.SessionConfigOptionSelect{
				Id:           "model",
				Name:         "Model",
				Category:     &modelCat,
				CurrentValue: "grok-4.7",
				Options:      acpsdk.SessionConfigSelectOptions{Ungrouped: &ungroupedModels},
			},
		},
	}

	t.Run("unavailable model in catalog", func(t *testing.T) {
		var promptCalled atomic.Bool
		sp := &fakeSpawner{
			makeAgent: func() *fakeAgent {
				return &fakeAgent{
					configOpts: modelOpts,
					onPrompt: func(context.Context, *acpsdk.AgentSideConnection, acpsdk.PromptRequest) (acpsdk.PromptResponse, error) {
						promptCalled.Store(true)
						return acpsdk.PromptResponse{StopReason: acpsdk.StopReasonEndTurn}, nil
					},
				}
			},
		}
		r, cwd := newTestRunner(t, sp, 5*time.Second, 2*time.Second)
		_, run, err := r.CreateSession(ctx, CreateSessionParams{
			ProviderID: "grok",
			Prompt:     "test",
			Cwd:        cwd,
			Model:      "composer 2.5",
		})
		if err != nil {
			t.Fatal(err)
		}
		got, err := r.WaitForRun(ctx, run.ID, 3*time.Second, nil)
		if err != nil || got.Status != domain.RunFailed {
			t.Fatalf("expected failed run, got %+v err=%v", got, err)
		}
		if promptCalled.Load() {
			t.Fatal("expected prompt not to run after invalid model override")
		}
		if got.Error == "" || !containsAll(got.Error, "composer 2.5", "grok-4.7") {
			t.Fatalf("expected error mentioning requested and available models, got %q", got.Error)
		}
	})

	t.Run("rpc error from set_config_option", func(t *testing.T) {
		sp := &fakeSpawner{
			makeAgent: func() *fakeAgent {
				return &fakeAgent{
					onSetConfigOption: func(context.Context, acpsdk.SetSessionConfigOptionRequest) (acpsdk.SetSessionConfigOptionResponse, error) {
						return acpsdk.SetSessionConfigOptionResponse{}, errors.New("unknown model: composer 2.5")
					},
				}
			},
		}
		r, cwd := newTestRunner(t, sp, 5*time.Second, 2*time.Second)
		_, run, err := r.CreateSession(ctx, CreateSessionParams{
			ProviderID: "grok",
			Prompt:     "test",
			Cwd:        cwd,
			Model:      "composer 2.5",
		})
		if err != nil {
			t.Fatal(err)
		}
		got, err := r.WaitForRun(ctx, run.ID, 3*time.Second, nil)
		if err != nil || got.Status != domain.RunFailed {
			t.Fatalf("expected failed run, got %+v err=%v", got, err)
		}
		if !containsAll(got.Error, "failed to set model", "unknown model: composer 2.5") {
			t.Fatalf("unexpected error: %q", got.Error)
		}
	})

	t.Run("provider ignores requested model", func(t *testing.T) {
		sp := &fakeSpawner{
			makeAgent: func() *fakeAgent {
				return &fakeAgent{
					onSetConfigOption: func(context.Context, acpsdk.SetSessionConfigOptionRequest) (acpsdk.SetSessionConfigOptionResponse, error) {
						return acpsdk.SetSessionConfigOptionResponse{ConfigOptions: modelOpts}, nil
					},
				}
			},
		}
		r, cwd := newTestRunner(t, sp, 5*time.Second, 2*time.Second)
		_, run, err := r.CreateSession(ctx, CreateSessionParams{
			ProviderID: "grok",
			Prompt:     "test",
			Cwd:        cwd,
			Model:      "composer 2.5",
		})
		if err != nil {
			t.Fatal(err)
		}
		got, err := r.WaitForRun(ctx, run.ID, 3*time.Second, nil)
		if err != nil || got.Status != domain.RunFailed {
			t.Fatalf("expected failed run, got %+v err=%v", got, err)
		}
		if !containsAll(got.Error, "ignored model", "composer 2.5", "grok-4.7") {
			t.Fatalf("unexpected error: %q", got.Error)
		}
	})
}

func containsAll(s string, subs ...string) bool {
	for _, sub := range subs {
		if !strings.Contains(s, sub) {
			return false
		}
	}
	return true
}

func TestRunnerMultiplexesSessionsOnSingleProviderProcess(t *testing.T) {
	ctx := context.Background()
	sp := &fakeSpawner{
		makeAgent: func() *fakeAgent {
			return &fakeAgent{
				onPrompt: func(pctx context.Context, conn *acpsdk.AgentSideConnection, req acpsdk.PromptRequest) (acpsdk.PromptResponse, error) {
					// Stream multiple rapid chunks to exercise both multiplexing and batching.
					text := req.Prompt[0].Text.Text
					for _, word := range strings.Split(text, " ") {
						_ = conn.SessionUpdate(pctx, acpsdk.SessionNotification{
							SessionId: req.SessionId,
							Update:    acpsdk.UpdateAgentMessageText(word + " "),
						})
					}
					return acpsdk.PromptResponse{StopReason: acpsdk.StopReasonEndTurn}, nil
				},
			}
		},
	}

	r, cwd := newTestRunner(t, sp, 5*time.Second, 2*time.Second)

	// Launch two concurrent sessions on the same provider.
	_, runA, err := r.CreateSession(ctx, CreateSessionParams{
		ProviderID: "grok",
		Prompt:     "alpha one two three",
		Cwd:        cwd,
	})
	if err != nil {
		t.Fatal(err)
	}
	_, runB, err := r.CreateSession(ctx, CreateSessionParams{
		ProviderID: "grok",
		Prompt:     "beta four five six",
		Cwd:        cwd,
	})
	if err != nil {
		t.Fatal(err)
	}

	gotA, err := r.WaitForRun(ctx, runA.ID, 3*time.Second, nil)
	if err != nil || gotA.Status != domain.RunCompleted || gotA.OutputText != "alpha one two three " {
		t.Fatalf("unexpected runA: %+v err=%v", gotA, err)
	}
	gotB, err := r.WaitForRun(ctx, runB.ID, 3*time.Second, nil)
	if err != nil || gotB.Status != domain.RunCompleted || gotB.OutputText != "beta four five six " {
		t.Fatalf("unexpected runB: %+v err=%v", gotB, err)
	}
	if sp.spawnCount.Load() != 1 {
		t.Fatalf("expected 1 shared provider process for both sessions, got %d spawns", sp.spawnCount.Load())
	}
}

func TestRunnerSkipsRedundantSetConfigOptionOnWarmResume(t *testing.T) {
	ctx := context.Background()
	modelCat := acpsdk.SessionConfigOptionCategoryModel
	ungroupedModels := acpsdk.SessionConfigSelectOptionsUngrouped{
		{Value: "grok-4.7", Name: "Grok 4.7"},
		{Value: "composer-2.5", Name: "Composer 2.5"},
	}
	makeOpts := func(cur string) []acpsdk.SessionConfigOption {
		return []acpsdk.SessionConfigOption{
			{
				Select: &acpsdk.SessionConfigOptionSelect{
					Id:           "model",
					Name:         "Model",
					Category:     &modelCat,
					CurrentValue: acpsdk.SessionConfigValueId(cur),
					Options:      acpsdk.SessionConfigSelectOptions{Ungrouped: &ungroupedModels},
				},
			},
		}
	}

	var setCalls atomic.Int32
	sp := &fakeSpawner{
		makeAgent: func() *fakeAgent {
			return &fakeAgent{
				configOpts: makeOpts("grok-4.7"),
				onSetConfigOption: func(_ context.Context, req acpsdk.SetSessionConfigOptionRequest) (acpsdk.SetSessionConfigOptionResponse, error) {
					setCalls.Add(1)
					val := string(req.ValueId.Value)
					return acpsdk.SetSessionConfigOptionResponse{ConfigOptions: makeOpts(val)}, nil
				},
			}
		},
	}

	r, cwd := newTestRunner(t, sp, 5*time.Second, 2*time.Second)

	// Initial session requests composer-2.5 -> 1 SetSessionConfigOption call.
	sess, run1, err := r.CreateSession(ctx, CreateSessionParams{
		ProviderID: "grok",
		Prompt:     "turn 1",
		Cwd:        cwd,
		Model:      "composer-2.5",
	})
	if err != nil {
		t.Fatal(err)
	}
	got1, err := r.WaitForRun(ctx, run1.ID, 3*time.Second, nil)
	if err != nil || got1.Status != domain.RunCompleted {
		t.Fatalf("run1 failed: %+v err=%v", got1, err)
	}
	if setCalls.Load() != 1 {
		t.Fatalf("expected 1 SetSessionConfigOption call on initial override, got %d", setCalls.Load())
	}

	// Warm resume without changing model -> 0 additional calls.
	_, run2, err := r.ResumeSession(ctx, ResumeSessionParams{
		SessionID: sess.ID,
		Prompt:    "turn 2",
	})
	if err != nil {
		t.Fatal(err)
	}
	got2, err := r.WaitForRun(ctx, run2.ID, 3*time.Second, nil)
	if err != nil || got2.Status != domain.RunCompleted {
		t.Fatalf("run2 failed: %+v err=%v", got2, err)
	}
	if setCalls.Load() != 1 {
		t.Fatalf("expected no redundant SetSessionConfigOption on warm resume, got %d total calls", setCalls.Load())
	}

	// Warm resume switching model -> 1 additional call (2 total).
	_, run3, err := r.ResumeSession(ctx, ResumeSessionParams{
		SessionID: sess.ID,
		Prompt:    "turn 3",
		Model:     "grok-4.7",
	})
	if err != nil {
		t.Fatal(err)
	}
	got3, err := r.WaitForRun(ctx, run3.ID, 3*time.Second, nil)
	if err != nil || got3.Status != domain.RunCompleted {
		t.Fatalf("run3 failed: %+v err=%v", got3, err)
	}
	if setCalls.Load() != 2 {
		t.Fatalf("expected 2 total SetSessionConfigOption calls after model switch, got %d", setCalls.Load())
	}
}

func TestRunnerPersistsCatalogAcrossRestarts(t *testing.T) {
	ctx := context.Background()
	st, err := store.Open(ctx, ":memory:")
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = st.Close() }()

	cfgPath := t.TempDir() + "/config.yaml"
	cfgMgr, err := config.Load(cfgPath, func(bin string) (string, error) {
		return "/usr/bin/" + bin, nil
	})
	if err != nil {
		t.Fatal(err)
	}

	modelCat := acpsdk.SessionConfigOptionCategoryModel
	ungroupedModels := acpsdk.SessionConfigSelectOptionsUngrouped{
		{Value: "grok-4.7", Name: "Grok 4.7"},
		{Value: "composer-2.5", Name: "Composer 2.5"},
	}
	sp := &fakeSpawner{
		makeAgent: func() *fakeAgent {
			return &fakeAgent{
				configOpts: []acpsdk.SessionConfigOption{
					{
						Select: &acpsdk.SessionConfigOptionSelect{
							Id:           "model",
							Name:         "Model",
							Category:     &modelCat,
							CurrentValue: "grok-4.7",
							Options:      acpsdk.SessionConfigSelectOptions{Ungrouped: &ungroupedModels},
						},
					},
				},
			}
		},
	}

	bus := events.NewBus()
	pool1 := acp.NewPool(sp, 5*time.Second)
	gate := acp.NewPermissionGate(2 * time.Second)
	r1 := New(cfgMgr, st, bus, pool1, gate)

	_, run1, err := r1.CreateSession(ctx, CreateSessionParams{
		ProviderID: "grok",
		Prompt:     "hello",
		Cwd:        t.TempDir(),
	})
	if err != nil {
		t.Fatal(err)
	}
	_, _ = r1.WaitForRun(ctx, run1.ID, 3*time.Second, nil)
	r1.Shutdown()

	// Create a fresh Runner against the same SQLite store (simulating daemon restart).
	pool2 := acp.NewPool(sp, 5*time.Second)
	r2 := New(cfgMgr, st, bus, pool2, gate)
	defer r2.Shutdown()

	cat := r2.CachedCatalog("grok")
	if cat == nil || len(cat.Models) != 2 || cat.DefaultModel != "grok-4.7" {
		t.Fatalf("expected persisted grok catalog on fresh runner, got %+v", cat)
	}
}

func TestRunnerAutoContinuesOnPolicyDenialCancel(t *testing.T) {
	ctx := context.Background()
	var promptCalls atomic.Int32
	var secondPrompt string
	var promptMu sync.Mutex

	sp := &fakeSpawner{
		makeAgent: func() *fakeAgent {
			return &fakeAgent{
				onPrompt: func(pctx context.Context, conn *acpsdk.AgentSideConnection, req acpsdk.PromptRequest) (acpsdk.PromptResponse, error) {
					n := promptCalls.Add(1)
					if n == 1 {
						_ = conn.SessionUpdate(pctx, acpsdk.SessionNotification{
							SessionId: req.SessionId,
							Update:    acpsdk.UpdateAgentMessageText("Starting audit...\n"),
						})
						// Simulate a read-only policy rejection causing provider to abort turn with StopReasonCancelled.
						permResp, err := conn.RequestPermission(pctx, acpsdk.RequestPermissionRequest{
							SessionId: req.SessionId,
							ToolCall: acpsdk.ToolCallUpdate{
								ToolCallId: "tc-shell",
								Title:      acpsdk.PatchSet("Execute `go env GOMODCACHE`"),
								Kind:       acpsdk.PatchSet(acpsdk.ToolKindExecute),
							},
							Options: []acpsdk.PermissionOption{
								{OptionId: "allow-once", Name: "Yes", Kind: acpsdk.PermissionOptionKindAllowOnce},
								{OptionId: "reject-once", Name: "No, and tell Grok what to do differently", Kind: acpsdk.PermissionOptionKindRejectOnce},
							},
						})
						if err != nil {
							return acpsdk.PromptResponse{}, err
						}
						if permResp.Outcome.Selected == nil || permResp.Outcome.Selected.OptionId != "reject-once" {
							t.Errorf("expected reject-once under read-only, got %+v", permResp)
						}
						_ = conn.SessionUpdate(pctx, acpsdk.SessionNotification{
							SessionId: req.SessionId,
							Update: acpsdk.SessionUpdate{
								ToolCallUpdate: &acpsdk.SessionToolCallUpdate{
									ToolCallId: "tc-shell",
									Title:      acpsdk.PatchSet("Execute `go env GOMODCACHE`"),
									Status:     acpsdk.PatchSet(acpsdk.ToolCallStatusFailed),
									Meta:       acpsdk.PatchSet(acpsdk.Meta{"toolNotRun": json.RawMessage(`"rejected"`)}),
								},
							},
						})
						return acpsdk.PromptResponse{StopReason: acpsdk.StopReasonCancelled}, nil
					}

					promptMu.Lock()
					secondPrompt = req.Prompt[0].Text.Text
					promptMu.Unlock()
					_ = conn.SessionUpdate(pctx, acpsdk.SessionNotification{
						SessionId: req.SessionId,
						Update:    acpsdk.UpdateAgentMessageText("Final audit report delivered."),
					})
					return acpsdk.PromptResponse{StopReason: acpsdk.StopReasonEndTurn}, nil
				},
			}
		},
	}

	r, cwd := newTestRunner(t, sp, 5*time.Second, 2*time.Second)
	sess, run, err := r.CreateSession(ctx, CreateSessionParams{
		ProviderID:       "grok",
		Prompt:           "Perform a performance audit",
		Cwd:              cwd,
		PermissionPolicy: domain.PolicyReadOnly,
	})
	if err != nil {
		t.Fatal(err)
	}

	got, err := r.WaitForRun(ctx, run.ID, 5*time.Second, nil)
	if err != nil {
		t.Fatal(err)
	}
	if got.Status != domain.RunCompleted {
		t.Fatalf("expected completed run after auto-continuation, got status=%q stop=%q err=%q", got.Status, got.StopReason, got.Error)
	}
	if !strings.Contains(got.OutputText, "Final audit report delivered.") {
		t.Fatalf("expected final report in output_text, got %q", got.OutputText)
	}
	if promptCalls.Load() != 2 {
		t.Fatalf("expected 2 prompt calls (initial + continuation), got %d", promptCalls.Load())
	}

	promptMu.Lock()
	cont := secondPrompt
	promptMu.Unlock()
	if !containsAll(cont, "read-only", "Execute `go env GOMODCACHE`") {
		t.Fatalf("expected continuation prompt to mention read-only policy and denied tool, got %q", cont)
	}

	evs, err := r.Store().ListRunEventsBySession(ctx, sess.ID)
	if err != nil {
		t.Fatal(err)
	}
	foundAutoContinue := false
	for _, ev := range evs {
		if ev.Kind == domain.EventStatusChanged && strings.Contains(ev.PayloadJSON, `"auto_continue"`) {
			foundAutoContinue = true
			break
		}
	}
	if !foundAutoContinue {
		t.Fatal("expected auto_continue status_changed event persisted in run_events")
	}
}

func TestRunnerAutoContinuesOnUnsolicitedCancelRPCError(t *testing.T) {
	ctx := context.Background()
	var promptCalls atomic.Int32

	sp := &fakeSpawner{
		makeAgent: func() *fakeAgent {
			return &fakeAgent{
				onPrompt: func(pctx context.Context, conn *acpsdk.AgentSideConnection, req acpsdk.PromptRequest) (acpsdk.PromptResponse, error) {
					if promptCalls.Add(1) == 1 {
						return acpsdk.PromptResponse{}, acpsdk.NewRequestCancelled(map[string]any{"error": "tool interrupted"})
					}
					_ = conn.SessionUpdate(pctx, acpsdk.SessionNotification{
						SessionId: req.SessionId,
						Update:    acpsdk.UpdateAgentMessageText("recovered-after-rpc-cancel"),
					})
					return acpsdk.PromptResponse{StopReason: acpsdk.StopReasonEndTurn}, nil
				},
			}
		},
	}

	r, cwd := newTestRunner(t, sp, 5*time.Second, 2*time.Second)
	_, run, err := r.CreateSession(ctx, CreateSessionParams{
		ProviderID: "grok",
		Prompt:     "inspect repo",
		Cwd:        cwd,
	})
	if err != nil {
		t.Fatal(err)
	}
	got, err := r.WaitForRun(ctx, run.ID, 5*time.Second, nil)
	if err != nil || got.Status != domain.RunCompleted || got.OutputText != "recovered-after-rpc-cancel" {
		t.Fatalf("expected recovery after unsolicited -32800 error, got %+v err=%v", got, err)
	}
	if promptCalls.Load() != 2 {
		t.Fatalf("expected 2 prompt calls, got %d", promptCalls.Load())
	}
}

func TestRunnerAutoContinuesOnTrailingToolFailureEndTurn(t *testing.T) {
	ctx := context.Background()

	t.Run("continues when no text follows failed tool", func(t *testing.T) {
		var promptCalls atomic.Int32
		sp := &fakeSpawner{
			makeAgent: func() *fakeAgent {
				return &fakeAgent{
					onPrompt: func(pctx context.Context, conn *acpsdk.AgentSideConnection, req acpsdk.PromptRequest) (acpsdk.PromptResponse, error) {
						if promptCalls.Add(1) == 1 {
							_ = conn.SessionUpdate(pctx, acpsdk.SessionNotification{
								SessionId: req.SessionId,
								Update: acpsdk.SessionUpdate{
									ToolCallUpdate: &acpsdk.SessionToolCallUpdate{
										ToolCallId: "tc-fail",
										Title:      acpsdk.PatchSet("grep"),
										Status:     acpsdk.PatchSet(acpsdk.ToolCallStatusFailed),
									},
								},
							})
							return acpsdk.PromptResponse{StopReason: acpsdk.StopReasonEndTurn}, nil
						}
						_ = conn.SessionUpdate(pctx, acpsdk.SessionNotification{
							SessionId: req.SessionId,
							Update:    acpsdk.UpdateAgentMessageText("worked around grep failure"),
						})
						return acpsdk.PromptResponse{StopReason: acpsdk.StopReasonEndTurn}, nil
					},
				}
			},
		}

		r, cwd := newTestRunner(t, sp, 5*time.Second, 2*time.Second)
		_, run, err := r.CreateSession(ctx, CreateSessionParams{
			ProviderID: "grok",
			Prompt:     "search codebase",
			Cwd:        cwd,
		})
		if err != nil {
			t.Fatal(err)
		}
		got, err := r.WaitForRun(ctx, run.ID, 5*time.Second, nil)
		if err != nil || got.Status != domain.RunCompleted || got.OutputText != "worked around grep failure" {
			t.Fatalf("unexpected run result: %+v err=%v", got, err)
		}
		if promptCalls.Load() != 2 {
			t.Fatalf("expected 2 prompt calls, got %d", promptCalls.Load())
		}
	})

	t.Run("does not continue when agent already responded in text after tool failure", func(t *testing.T) {
		var promptCalls atomic.Int32
		sp := &fakeSpawner{
			makeAgent: func() *fakeAgent {
				return &fakeAgent{
					onPrompt: func(pctx context.Context, conn *acpsdk.AgentSideConnection, req acpsdk.PromptRequest) (acpsdk.PromptResponse, error) {
						promptCalls.Add(1)
						_ = conn.SessionUpdate(pctx, acpsdk.SessionNotification{
							SessionId: req.SessionId,
							Update: acpsdk.SessionUpdate{
								ToolCallUpdate: &acpsdk.SessionToolCallUpdate{
									ToolCallId: "tc-fail-2",
									Title:      acpsdk.PatchSet("read_file"),
									Status:     acpsdk.PatchSet(acpsdk.ToolCallStatusFailed),
								},
							},
						})
						_ = conn.SessionUpdate(pctx, acpsdk.SessionNotification{
							SessionId: req.SessionId,
							Update:    acpsdk.UpdateAgentMessageText("File was missing, continuing anyway."),
						})
						return acpsdk.PromptResponse{StopReason: acpsdk.StopReasonEndTurn}, nil
					},
				}
			},
		}

		r, cwd := newTestRunner(t, sp, 5*time.Second, 2*time.Second)
		_, run, err := r.CreateSession(ctx, CreateSessionParams{
			ProviderID: "grok",
			Prompt:     "read missing file",
			Cwd:        cwd,
		})
		if err != nil {
			t.Fatal(err)
		}
		got, err := r.WaitForRun(ctx, run.ID, 5*time.Second, nil)
		if err != nil || got.Status != domain.RunCompleted || got.OutputText != "File was missing, continuing anyway." {
			t.Fatalf("unexpected run result: %+v err=%v", got, err)
		}
		if promptCalls.Load() != 1 {
			t.Fatalf("expected single prompt call without continuation, got %d", promptCalls.Load())
		}
	})
}

func TestRunnerExplicitCancelDoesNotAutoContinue(t *testing.T) {
	ctx := context.Background()
	started := make(chan struct{})
	var promptCalls atomic.Int32

	sp := &fakeSpawner{
		makeAgent: func() *fakeAgent {
			return &fakeAgent{
				onPrompt: func(pctx context.Context, _ *acpsdk.AgentSideConnection, _ acpsdk.PromptRequest) (acpsdk.PromptResponse, error) {
					if promptCalls.Add(1) == 1 {
						close(started)
					}
					<-pctx.Done()
					return acpsdk.PromptResponse{StopReason: acpsdk.StopReasonCancelled}, nil
				},
			}
		},
	}

	r, cwd := newTestRunner(t, sp, 5*time.Second, 2*time.Second)
	_, run, err := r.CreateSession(ctx, CreateSessionParams{
		ProviderID: "grok",
		Prompt:     "long task",
		Cwd:        cwd,
	})
	if err != nil {
		t.Fatal(err)
	}
	<-started

	cancelled, err := r.CancelRun(ctx, run.ID)
	if err != nil {
		t.Fatal(err)
	}
	if cancelled.Status != domain.RunCancelled {
		t.Fatalf("expected RunCancelled, got %+v", cancelled)
	}
	if promptCalls.Load() != 1 {
		t.Fatalf("expected explicit user cancel not to auto-continue, got %d prompt calls", promptCalls.Load())
	}
}

func TestRunnerExhaustedAutoContinuationMarksInterrupted(t *testing.T) {
	ctx := context.Background()
	var promptCalls atomic.Int32

	sp := &fakeSpawner{
		makeAgent: func() *fakeAgent {
			return &fakeAgent{
				onPrompt: func(pctx context.Context, _ *acpsdk.AgentSideConnection, _ acpsdk.PromptRequest) (acpsdk.PromptResponse, error) {
					promptCalls.Add(1)
					return acpsdk.PromptResponse{StopReason: acpsdk.StopReasonCancelled}, nil
				},
			}
		},
	}

	r, cwd := newTestRunner(t, sp, 5*time.Second, 2*time.Second)
	sess, run, err := r.CreateSession(ctx, CreateSessionParams{
		ProviderID: "grok",
		Prompt:     "always cancelled",
		Cwd:        cwd,
	})
	if err != nil {
		t.Fatal(err)
	}

	got, err := r.WaitForRun(ctx, run.ID, 5*time.Second, nil)
	if err != nil {
		t.Fatal(err)
	}
	if got.Status != domain.RunInterrupted {
		t.Fatalf("expected RunInterrupted after exhausting continuations, got %+v", got)
	}
	if !strings.Contains(got.Error, "recovery attempts exhausted") {
		t.Fatalf("expected diagnostic error message, got %q", got.Error)
	}
	if wantCalls := int32(1 + defaultMaxTurnContinuations); promptCalls.Load() != wantCalls {
		t.Fatalf("expected %d total prompt calls, got %d", wantCalls, promptCalls.Load())
	}
	updatedSess, err := r.Store().GetSession(ctx, sess.ID)
	if err != nil || updatedSess.Status != domain.SessionError {
		t.Fatalf("expected session status error after interrupted run, got %+v err=%v", updatedSess, err)
	}
}
