package store

import (
	"context"
	"errors"
	"path/filepath"
	"testing"

	"github.com/0xRBell/singularity-mcp/internal/domain"
)

func TestReconcileOrphansOnStartup(t *testing.T) {
	ctx := context.Background()
	dbPath := filepath.Join(t.TempDir(), "state.db")

	s, err := Open(ctx, dbPath)
	if err != nil {
		t.Fatalf("Open failed: %v", err)
	}

	now := domain.NowUTC()
	sessRunning := domain.Session{
		ID:               domain.NewID(),
		ProviderID:       "codex",
		Cwd:              "/tmp",
		Title:            "Running session",
		PermissionPolicy: domain.PolicyAskUI,
		Status:           domain.SessionWaitingPermission,
		CreatedAt:        now,
		UpdatedAt:        now,
	}
	if err := s.CreateSession(ctx, sessRunning); err != nil {
		t.Fatal(err)
	}

	runActive := domain.Run{
		ID:        domain.NewID(),
		SessionID: sessRunning.ID,
		Prompt:    "review code",
		Status:    domain.RunWaitingPermission,
		StartedAt: now,
	}
	if err := s.CreateRun(ctx, runActive); err != nil {
		t.Fatal(err)
	}

	runRunning := domain.Run{
		ID:        domain.NewID(),
		SessionID: sessRunning.ID,
		Prompt:    "second run",
		Status:    domain.RunRunning,
		StartedAt: now,
	}
	if err := s.CreateRun(ctx, runRunning); err != nil {
		t.Fatal(err)
	}

	pr := domain.PermissionRequest{
		ID:          domain.NewID(),
		RunID:       runActive.ID,
		SessionID:   sessRunning.ID,
		ToolName:    "bash",
		Kind:        domain.PermShell,
		DetailsJSON: `{}`,
		Status:      domain.PermPending,
		CreatedAt:   now,
	}
	if err := s.CreatePermissionRequest(ctx, pr); err != nil {
		t.Fatal(err)
	}

	if err := s.Close(); err != nil {
		t.Fatal(err)
	}

	// Re-open simulates daemon restart -> startup reconciliation runs automatically.
	s2, err := Open(ctx, dbPath)
	if err != nil {
		t.Fatalf("re-Open failed: %v", err)
	}
	defer func() { _ = s2.Close() }()

	for _, id := range []string{runActive.ID, runRunning.ID} {
		r, err := s2.GetRun(ctx, id)
		if err != nil {
			t.Fatal(err)
		}
		if r.Status != domain.RunInterrupted || r.Error != string(domain.ReasonDaemonRestarted) || r.CompletedAt == nil {
			t.Fatalf("expected run %s interrupted(daemon_restarted), got %+v", id, r)
		}
	}

	gotPR, err := s2.GetPermissionRequest(ctx, pr.ID)
	if err != nil {
		t.Fatal(err)
	}
	if gotPR.Status != domain.PermDenied || gotPR.ResolutionReason != domain.ReasonDaemonRestarted || gotPR.ResolvedAt == nil {
		t.Fatalf("expected permission denied(daemon_restarted), got %+v", gotPR)
	}

	gotSess, err := s2.GetSession(ctx, sessRunning.ID)
	if err != nil {
		t.Fatal(err)
	}
	if gotSess.Status != domain.SessionError {
		t.Fatalf("expected session error status after orphan reconciliation, got %q", gotSess.Status)
	}
}

func TestResolvePermissionRequestIdempotentConflict(t *testing.T) {
	ctx := context.Background()
	s, err := Open(ctx, ":memory:")
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = s.Close() }()

	now := domain.NowUTC()
	sessID := domain.NewID()
	runID := domain.NewID()
	prID := domain.NewID()

	if err := s.CreateSession(ctx, domain.Session{
		ID: sessID, ProviderID: "agy", Cwd: "/tmp", Title: "t", PermissionPolicy: domain.PolicyAskUI, Status: domain.SessionRunning, CreatedAt: now, UpdatedAt: now,
	}); err != nil {
		t.Fatal(err)
	}
	if err := s.CreateRun(ctx, domain.Run{
		ID: runID, SessionID: sessID, Prompt: "hi", Status: domain.RunWaitingPermission, StartedAt: now,
	}); err != nil {
		t.Fatal(err)
	}
	if err := s.CreatePermissionRequest(ctx, domain.PermissionRequest{
		ID: prID, RunID: runID, SessionID: sessID, ToolName: "write_file", Kind: domain.PermWrite, DetailsJSON: `{}`, Status: domain.PermPending, CreatedAt: now,
	}); err != nil {
		t.Fatal(err)
	}

	resolved, err := s.ResolvePermissionRequest(ctx, prID, domain.PermApproved, "allow_once", domain.ReasonUser)
	if err != nil {
		t.Fatalf("first resolve failed: %v", err)
	}
	if resolved.Status != domain.PermApproved || resolved.SelectedOptionID != "allow_once" {
		t.Fatalf("unexpected resolved state: %+v", resolved)
	}

	_, err = s.ResolvePermissionRequest(ctx, prID, domain.PermDenied, "reject_once", domain.ReasonTimeout)
	if !errors.Is(err, domain.ErrAlreadyResolved) {
		t.Fatalf("expected ErrAlreadyResolved on second resolve, got %v", err)
	}
}
