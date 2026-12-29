package acp

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"testing"
	"time"

	acpsdk "github.com/coder/acp-go-sdk"

	"github.com/0xRBell/singularity-mcp/internal/domain"
	"github.com/0xRBell/singularity-mcp/internal/events"
	"github.com/0xRBell/singularity-mcp/internal/store"
)

func TestValidateCwdAndResolveInCwd(t *testing.T) {
	root := t.TempDir()
	allowed := filepath.Join(root, "allowed")
	outside := filepath.Join(root, "outside")
	if err := os.MkdirAll(allowed, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(outside, 0o755); err != nil {
		t.Fatal(err)
	}
	filePath := filepath.Join(allowed, "note.txt")
	if err := os.WriteFile(filePath, []byte("hello"), 0o644); err != nil {
		t.Fatal(err)
	}
	outsideFile := filepath.Join(outside, "secret.txt")
	if err := os.WriteFile(outsideFile, []byte("secret"), 0o644); err != nil {
		t.Fatal(err)
	}
	symlinkEscape := filepath.Join(allowed, "escape.txt")
	if err := os.Symlink(outsideFile, symlinkEscape); err != nil {
		t.Fatal(err)
	}

	// Non-existent path -> ErrInvalidCwd
	if _, err := ValidateCwd(filepath.Join(root, "does-not-exist"), nil); !errors.Is(err, domain.ErrInvalidCwd) {
		t.Fatalf("expected ErrInvalidCwd for non-existent path, got %v", err)
	}
	// File instead of directory -> ErrInvalidCwd
	if _, err := ValidateCwd(filePath, nil); !errors.Is(err, domain.ErrInvalidCwd) {
		t.Fatalf("expected ErrInvalidCwd for file, got %v", err)
	}
	// Outside allowed_roots -> ErrInvalidCwd
	if _, err := ValidateCwd(outside, []string{allowed}); !errors.Is(err, domain.ErrInvalidCwd) {
		t.Fatalf("expected ErrInvalidCwd for outside allowed_roots, got %v", err)
	}
	// Inside allowed_roots -> valid
	canon, err := ValidateCwd(allowed, []string{allowed})
	if err != nil {
		t.Fatalf("expected valid cwd, got %v", err)
	}

	// Leading ~ expands to user home directory
	if home, err := os.UserHomeDir(); err == nil {
		gotHome, err := ValidateCwd("~", nil)
		if err != nil {
			t.Fatalf("expected '~' to resolve to home dir, got %v", err)
		}
		wantHome, _ := filepath.EvalSymlinks(home)
		if gotHome != wantHome {
			t.Fatalf("expected %q, got %q", wantHome, gotHome)
		}
	}

	// ResolveInCwd: inside file succeeds
	if _, err := ResolveInCwd(canon, "note.txt"); err != nil {
		t.Fatalf("expected note.txt inside cwd, got %v", err)
	}
	// Path traversal -> ErrPathOutsideCwd
	if _, err := ResolveInCwd(canon, "../outside/secret.txt"); !errors.Is(err, domain.ErrPathOutsideCwd) {
		t.Fatalf("expected ErrPathOutsideCwd for traversal, got %v", err)
	}
	// Symlink escape -> ErrPathOutsideCwd
	if _, err := ResolveInCwd(canon, "escape.txt"); !errors.Is(err, domain.ErrPathOutsideCwd) {
		t.Fatalf("expected ErrPathOutsideCwd for symlink escape, got %v", err)
	}
	// Dangling symlink escape (target does not exist yet) -> ErrPathOutsideCwd
	danglingEscape := filepath.Join(allowed, "dangling.txt")
	if err := os.Symlink(filepath.Join(outside, "will-be-created.txt"), danglingEscape); err != nil {
		t.Fatal(err)
	}
	if _, err := ResolveInCwd(canon, "dangling.txt"); !errors.Is(err, domain.ErrPathOutsideCwd) {
		t.Fatalf("expected ErrPathOutsideCwd for dangling symlink escape, got %v", err)
	}
}

func TestClientReadWriteAndTerminalConfinementAndPolicy(t *testing.T) {
	ctx := context.Background()
	st, err := store.Open(ctx, ":memory:")
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = st.Close() }()

	bus := events.NewBus()
	gate := NewPermissionGate(200 * time.Millisecond)
	client := NewClient(st, bus, gate)
	defer client.Close()

	cwd, err := ValidateCwd(t.TempDir(), nil)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(cwd, "a.txt"), []byte("line1\nline2\nline3"), 0o644); err != nil {
		t.Fatal(err)
	}

	now := domain.NowUTC()
	sessID := domain.NewID()
	runID := domain.NewID()
	_ = st.CreateSession(ctx, domain.Session{
		ID: sessID, ProviderID: "codex", Cwd: cwd, Title: "t", PermissionPolicy: domain.PolicyReadOnly, Status: domain.SessionRunning, CreatedAt: now, UpdatedAt: now,
	})
	_ = st.CreateRun(ctx, domain.Run{
		ID: runID, SessionID: sessID, Prompt: "p", Status: domain.RunRunning, StartedAt: now,
	})

	// Under read-only: read succeeds, write fails, terminal fails, escape fails.
	client.SetActiveTurn(ctx, sessID, runID, cwd, domain.PolicyReadOnly)

	readResp, err := client.ReadTextFile(ctx, acpsdk.ReadTextFileRequest{Path: "a.txt"})
	if err != nil || readResp.Content != "line1\nline2\nline3" {
		t.Fatalf("expected read success, got resp=%+v err=%v", readResp, err)
	}

	if _, err := client.ReadTextFile(ctx, acpsdk.ReadTextFileRequest{Path: "/etc/hosts"}); !errors.Is(err, domain.ErrPathOutsideCwd) {
		t.Fatalf("expected ErrPathOutsideCwd, got %v", err)
	}

	if _, err := client.WriteTextFile(ctx, acpsdk.WriteTextFileRequest{Path: "b.txt", Content: "no"}); err == nil {
		t.Fatal("expected write denied under read-only")
	}

	if _, err := client.CreateTerminal(ctx, acpsdk.CreateTerminalRequest{Command: "echo", Args: []string{"hi"}}); err == nil {
		t.Fatal("expected terminal denied under read-only")
	}

	// Under auto-approve: write and terminal succeed inside cwd, terminal escape still rejected.
	client.SetActiveTurn(ctx, sessID, runID, cwd, domain.PolicyAutoApprove)

	if _, err := client.WriteTextFile(ctx, acpsdk.WriteTextFileRequest{Path: "b.txt", Content: "ok"}); err != nil {
		t.Fatalf("expected write allowed under auto-approve, got %v", err)
	}

	outside := "/tmp"
	if _, err := client.CreateTerminal(ctx, acpsdk.CreateTerminalRequest{Command: "echo", Cwd: &outside}); !errors.Is(err, domain.ErrPathOutsideCwd) {
		t.Fatalf("expected terminal cwd escape rejected, got %v", err)
	}

	termResp, err := client.CreateTerminal(ctx, acpsdk.CreateTerminalRequest{Command: "echo", Args: []string{"hello-acp"}})
	if err != nil {
		t.Fatalf("CreateTerminal failed: %v", err)
	}
	exitResp, err := client.WaitForTerminalExit(ctx, acpsdk.WaitForTerminalExitRequest{TerminalId: termResp.TerminalId})
	if err != nil || exitResp.ExitCode == nil || *exitResp.ExitCode != 0 {
		t.Fatalf("unexpected terminal exit: %+v err=%v", exitResp, err)
	}
	outResp, err := client.TerminalOutput(ctx, acpsdk.TerminalOutputRequest{TerminalId: termResp.TerminalId})
	if err != nil || outResp.Output != "hello-acp\n" {
		t.Fatalf("unexpected terminal output: %+v err=%v", outResp, err)
	}
	_, _ = client.ReleaseTerminal(ctx, acpsdk.ReleaseTerminalRequest{TerminalId: termResp.TerminalId})
}

func TestPermissionPolicyAndAskUITimeout(t *testing.T) {
	ctx := context.Background()
	st, err := store.Open(ctx, ":memory:")
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = st.Close() }()

	bus := events.NewBus()
	gate := NewPermissionGate(80 * time.Millisecond)
	client := NewClient(st, bus, gate)
	defer client.Close()

	cwd, _ := ValidateCwd(t.TempDir(), nil)
	now := domain.NowUTC()
	sessID := domain.NewID()
	runID := domain.NewID()
	_ = st.CreateSession(ctx, domain.Session{
		ID: sessID, ProviderID: "agy", Cwd: cwd, Title: "t", PermissionPolicy: domain.PolicyAskUI, Status: domain.SessionRunning, CreatedAt: now, UpdatedAt: now,
	})
	_ = st.CreateRun(ctx, domain.Run{
		ID: runID, SessionID: sessID, Prompt: "p", Status: domain.RunRunning, StartedAt: now,
	})

	opts := []acpsdk.PermissionOption{
		{OptionId: "allow_once", Name: "Allow once", Kind: acpsdk.PermissionOptionKindAllowOnce},
		{OptionId: "reject_once", Name: "Reject once", Kind: acpsdk.PermissionOptionKindRejectOnce},
	}

	// 1. read-only approves read, rejects write.
	client.SetActiveTurn(ctx, sessID, runID, cwd, domain.PolicyReadOnly)
	resp, err := client.RequestPermission(ctx, acpsdk.RequestPermissionRequest{
		Options:  opts,
		ToolCall: acpsdk.ToolCallUpdate{Title: acpsdk.PatchSet("read_file"), Kind: acpsdk.PatchSet(acpsdk.ToolKindRead)},
	})
	if err != nil || resp.Outcome.Selected == nil || resp.Outcome.Selected.OptionId != "allow_once" {
		t.Fatalf("expected allow_once for read under read-only, got %+v err=%v", resp, err)
	}

	resp, err = client.RequestPermission(ctx, acpsdk.RequestPermissionRequest{
		Options:  opts,
		ToolCall: acpsdk.ToolCallUpdate{Title: acpsdk.PatchSet("write_file"), Kind: acpsdk.PatchSet(acpsdk.ToolKindEdit)},
	})
	if err != nil || resp.Outcome.Selected == nil || resp.Outcome.Selected.OptionId != "reject_once" {
		t.Fatalf("expected reject_once for write under read-only, got %+v err=%v", resp, err)
	}

	// 2. ask-ui times out and auto-denies with reason=timeout.
	client.SetActiveTurn(ctx, sessID, runID, cwd, domain.PolicyAskUI)
	resp, err = client.RequestPermission(ctx, acpsdk.RequestPermissionRequest{
		Options:  opts,
		ToolCall: acpsdk.ToolCallUpdate{Title: acpsdk.PatchSet("bash"), Kind: acpsdk.PatchSet(acpsdk.ToolKindExecute)},
	})
	if err != nil || resp.Outcome.Selected == nil || resp.Outcome.Selected.OptionId != "reject_once" {
		t.Fatalf("expected reject_once on ask-ui timeout, got %+v err=%v", resp, err)
	}

	// Run should be back to running after timeout unblocks.
	r, _ := st.GetRun(ctx, runID)
	if r.Status != domain.RunRunning {
		t.Fatalf("expected run back to running after permission timeout, got %q", r.Status)
	}
}

func TestExtractCatalogModelsAndEfforts(t *testing.T) {
	modelCat := acpsdk.SessionConfigOptionCategoryModel
	thoughtCat := acpsdk.SessionConfigOptionCategoryThoughtLevel

	ungroupedModels := acpsdk.SessionConfigSelectOptionsUngrouped{
		{Value: "grok-4", Name: "Grok 4"},
		{Value: "grok-4-fast", Name: "Grok 4 Fast"},
	}
	ungroupedEfforts := acpsdk.SessionConfigSelectOptionsUngrouped{
		{Value: "low", Name: "Low"},
		{Value: "high", Name: "High"},
	}

	opts := []acpsdk.SessionConfigOption{
		{
			Select: &acpsdk.SessionConfigOptionSelect{
				Id:           "model",
				Name:         "Model",
				Category:     &modelCat,
				CurrentValue: "grok-4",
				Options:      acpsdk.SessionConfigSelectOptions{Ungrouped: &ungroupedModels},
			},
		},
		{
			Select: &acpsdk.SessionConfigOptionSelect{
				Id:           "reasoning_effort",
				Name:         "Reasoning Effort",
				Category:     &thoughtCat,
				CurrentValue: "high",
				Options:      acpsdk.SessionConfigSelectOptions{Ungrouped: &ungroupedEfforts},
			},
		},
	}

	cat := ExtractCatalog(opts)
	if cat.ModelConfigID != "model" || cat.DefaultModel != "grok-4" || len(cat.Models) != 2 {
		t.Fatalf("unexpected model catalog: %+v", cat)
	}
	if cat.EffortConfigID != "reasoning_effort" || cat.DefaultEffort != "high" || len(cat.Efforts) != 2 {
		t.Fatalf("unexpected effort catalog: %+v", cat)
	}
}

func TestClassifyToolCallPermission(t *testing.T) {
	tests := []struct {
		name string
		tc   acpsdk.ToolCallUpdate
		want domain.PermissionKind
	}{
		{
			name: "mcp get_posts_by_ids classified as read",
			tc: acpsdk.ToolCallUpdate{
				Kind:     acpsdk.PatchSet(acpsdk.ToolKindOther),
				Title:    acpsdk.PatchSet("X__get_posts_by_ids"),
				RawInput: acpsdk.PatchSet(json.RawMessage(`{"variant":"MCPTool","tool_name":"X__get_posts_by_ids"}`)),
			},
			want: domain.PermRead,
		},
		{
			name: "camelCase getPostsByIds classified as read",
			tc: acpsdk.ToolCallUpdate{
				Title: acpsdk.PatchSet("getPostsByIds"),
			},
			want: domain.PermRead,
		},
		{
			name: "post_comment classified as write",
			tc: acpsdk.ToolCallUpdate{
				Kind:  acpsdk.PatchSet(acpsdk.ToolKindOther),
				Title: acpsdk.PatchSet("github__post_comment"),
			},
			want: domain.PermWrite,
		},
		{
			name: "create_post classified as write",
			tc: acpsdk.ToolCallUpdate{
				Title: acpsdk.PatchSet("X__create_post"),
			},
			want: domain.PermWrite,
		},
		{
			name: "delete wins over get",
			tc: acpsdk.ToolCallUpdate{
				Title: acpsdk.PatchSet("get_and_delete_item"),
			},
			want: domain.PermWrite,
		},
		{
			name: "substring get inside budget is not read",
			tc: acpsdk.ToolCallUpdate{
				Title: acpsdk.PatchSet("budget_custom"),
			},
			want: domain.PermOther,
		},
		{
			name: "execute kind is shell",
			tc: acpsdk.ToolCallUpdate{
				Kind:  acpsdk.PatchSet(acpsdk.ToolKindExecute),
				Title: acpsdk.PatchSet("Execute `go env`"),
			},
			want: domain.PermShell,
		},
		{
			name: "x.ai meta read_only promotes unknown tool to read",
			tc: acpsdk.ToolCallUpdate{
				Kind:  acpsdk.PatchSet(acpsdk.ToolKindOther),
				Title: acpsdk.PatchSet("custom_lookup_op"),
				Meta: acpsdk.PatchSet(acpsdk.Meta{
					"x.ai/tool": json.RawMessage(`{"read_only":true}`),
				}),
			},
			want: domain.PermRead,
		},
		{
			name: "meta read_only does not override explicit execute",
			tc: acpsdk.ToolCallUpdate{
				Kind:  acpsdk.PatchSet(acpsdk.ToolKindExecute),
				Title: acpsdk.PatchSet("run_terminal_command"),
				Meta: acpsdk.PatchSet(acpsdk.Meta{
					"read_only": json.RawMessage(`true`),
				}),
			},
			want: domain.PermShell,
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			if got := ClassifyToolCallPermission(tc.tc); got != tc.want {
				t.Fatalf("ClassifyToolCallPermission() = %q, want %q", got, tc.want)
			}
		})
	}
}

func TestTurnPassFailureTracking(t *testing.T) {
	ctx := context.Background()
	st, err := store.Open(ctx, ":memory:")
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = st.Close() }()

	bus := events.NewBus()
	gate := NewPermissionGate(200 * time.Millisecond)
	client := NewClient(st, bus, gate)
	defer client.Close()

	cwd, _ := ValidateCwd(t.TempDir(), nil)
	now := domain.NowUTC()
	sessID := domain.NewID()
	runID := domain.NewID()
	_ = st.CreateSession(ctx, domain.Session{
		ID: sessID, ProviderID: "grok", Cwd: cwd, Title: "t", PermissionPolicy: domain.PolicyReadOnly, Status: domain.SessionRunning, CreatedAt: now, UpdatedAt: now,
	})
	_ = st.CreateRun(ctx, domain.Run{
		ID: runID, SessionID: sessID, Prompt: "p", Status: domain.RunRunning, StartedAt: now,
	})

	acpSess := "acp-pass-1"
	client.SetActiveSessionTurn(ctx, acpSess, sessID, runID, cwd, domain.PolicyReadOnly)

	// Denied permission marks trailing tool failure.
	_, _ = client.RequestPermission(ctx, acpsdk.RequestPermissionRequest{
		SessionId: acpsdk.SessionId(acpSess),
		ToolCall: acpsdk.ToolCallUpdate{
			Title: acpsdk.PatchSet("Execute `ls`"),
			Kind:  acpsdk.PatchSet(acpsdk.ToolKindExecute),
		},
		Options: []acpsdk.PermissionOption{
			{OptionId: "reject-once", Name: "Reject", Kind: acpsdk.PermissionOptionKindRejectOnce},
		},
	})
	// Failed tool update with toolNotRun metadata records failed tool.
	_ = client.SessionUpdate(ctx, acpsdk.SessionNotification{
		SessionId: acpsdk.SessionId(acpSess),
		Update: acpsdk.SessionUpdate{
			ToolCallUpdate: &acpsdk.SessionToolCallUpdate{
				ToolCallId: "tc-1",
				Title:      acpsdk.PatchSet("run_terminal_command"),
				Status:     acpsdk.PatchSet(acpsdk.ToolCallStatusFailed),
				Meta:       acpsdk.PatchSet(acpsdk.Meta{"toolNotRun": json.RawMessage(`"rejected"`)}),
			},
		},
	})

	snap := client.SnapshotTurnPass(acpSess)
	if !snap.HadTrailingToolFailure || len(snap.DeniedTools) != 1 || len(snap.FailedTools) != 1 {
		t.Fatalf("unexpected pass snapshot after failure: %+v", snap)
	}

	// Whitespace-only text does NOT clear HadTrailingToolFailure.
	_ = client.SessionUpdate(ctx, acpsdk.SessionNotification{
		SessionId: acpsdk.SessionId(acpSess),
		Update:    acpsdk.UpdateAgentMessageText("  \n "),
	})
	if !client.SnapshotTurnPass(acpSess).HadTrailingToolFailure {
		t.Fatal("expected whitespace-only chunk not to clear HadTrailingToolFailure")
	}

	// Non-empty assistant text clears HadTrailingToolFailure.
	_ = client.SessionUpdate(ctx, acpsdk.SessionNotification{
		SessionId: acpsdk.SessionId(acpSess),
		Update:    acpsdk.UpdateAgentMessageText("Continuing with read-only audit."),
	})
	snap = client.SnapshotTurnPass(acpSess)
	if snap.HadTrailingToolFailure || !snap.HadAssistantText {
		t.Fatalf("expected non-empty text to clear HadTrailingToolFailure, got %+v", snap)
	}

	// ResetTurnPass clears prior pass tracking.
	client.ResetTurnPass(acpSess)
	snap = client.SnapshotTurnPass(acpSess)
	if snap.HadTrailingToolFailure || snap.HadAssistantText || len(snap.DeniedTools) != 0 || len(snap.FailedTools) != 0 {
		t.Fatalf("expected clean snapshot after ResetTurnPass, got %+v", snap)
	}
}
