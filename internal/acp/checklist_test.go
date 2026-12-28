package acp

import (
	"context"
	"encoding/json"
	"testing"

	acpsdk "github.com/coder/acp-go-sdk"

	"github.com/0xRBell/singularity-mcp/internal/domain"
	"github.com/0xRBell/singularity-mcp/internal/events"
	"github.com/0xRBell/singularity-mcp/internal/store"
)

func TestIsChecklistToolName(t *testing.T) {
	for _, name := range []string{
		"TodoWrite",
		"todowrite",
		"todo_write",
		"update_plan",
		"update-steps",
		"mcp__planner__update_steps",
		"  Update Plan  ",
	} {
		if !IsChecklistToolName(name) {
			t.Errorf("expected %q to be recognized as checklist tool", name)
		}
	}
	for _, name := range []string{"read_file", "run_command", "write_file", ""} {
		if IsChecklistToolName(name) {
			t.Errorf("expected %q NOT to be recognized as checklist tool", name)
		}
	}
}

func TestExtractChecklistStepsFromToolInput(t *testing.T) {
	items, ok := ExtractChecklistStepsFromToolInput(json.RawMessage(`{"todos":[{"content":"Step A","status":"completed"},{"title":"Step B","status":"in-progress"},{"step":"Step C","status":"cancelled"}]}`))
	if !ok || len(items) != 3 {
		t.Fatalf("expected 3 items, got ok=%v len=%d", ok, len(items))
	}
	if items[0].Status != domain.ChecklistCompleted || items[1].Status != domain.ChecklistInProgress || items[2].Status != domain.ChecklistSkipped {
		t.Fatalf("unexpected statuses: %+v", items)
	}

	// Explicit empty array clears
	empty, ok := ExtractChecklistStepsFromToolInput(json.RawMessage(`{"steps":[]}`))
	if !ok || len(empty) != 0 {
		t.Fatalf("expected explicit empty clear, got ok=%v len=%d", ok, len(empty))
	}

	// Non-empty array with all blank titles is invalid (must not clear)
	if _, ok := ExtractChecklistStepsFromToolInput(json.RawMessage(`{"steps":[{"title":"   "}]}`)); ok {
		t.Fatalf("expected all-blank titles to return ok=false")
	}

	// JSON-stringified object
	strItems, ok := ExtractChecklistStepsFromToolInput(json.RawMessage(`"{\"plan\":[{\"step\":\"Run tests\",\"status\":\"done\"}]}"`))
	if !ok || len(strItems) != 1 || strItems[0].Title != "Run tests" || strItems[0].Status != domain.ChecklistCompleted {
		t.Fatalf("unexpected stringified result: ok=%v items=%+v", ok, strItems)
	}
}

func TestClientSuppressesChecklistToolCallsAndPersistsPlan(t *testing.T) {
	ctx := context.Background()
	st, err := store.Open(ctx, ":memory:")
	if err != nil {
		t.Fatalf("open store: %v", err)
	}
	defer func() { _ = st.Close() }()

	bus := events.NewBus()
	gate := NewPermissionGate(0)
	client := NewClient(st, bus, gate)

	now := domain.NowUTC()
	sess := domain.Session{
		ID:               "s1",
		ProviderID:       "claude",
		Cwd:              "/tmp",
		Title:            "test",
		PermissionPolicy: domain.PolicyReadOnly,
		Status:           domain.SessionRunning,
		CreatedAt:        now,
		UpdatedAt:        now,
	}
	if err := st.CreateSession(ctx, sess); err != nil {
		t.Fatalf("create session: %v", err)
	}
	run := domain.Run{
		ID:        "r1",
		SessionID: "s1",
		Prompt:    "hi",
		Status:    domain.RunRunning,
		StartedAt: now,
	}
	if err := st.CreateRun(ctx, run); err != nil {
		t.Fatalf("create run: %v", err)
	}

	client.SetActiveTurn(ctx, "s1", "r1", "/tmp", domain.PolicyReadOnly)
	defer client.ClearActiveTurn()

	toolName := "TodoWrite"
	if err := client.SessionUpdate(ctx, acpsdk.SessionNotification{
		Update: acpsdk.SessionUpdate{
			ToolCall: &acpsdk.SessionUpdateToolCall{
				ToolCallId: "tc-1",
				Name:       &toolName,
				Title:      "TodoWrite",
				RawInput:   json.RawMessage(`{"todos":[{"content":"Inspect code","status":"in_progress"}]}`),
			},
		},
	}); err != nil {
		t.Fatalf("session update: %v", err)
	}

	gotSess, err := st.GetSession(ctx, "s1")
	if err != nil {
		t.Fatalf("get session: %v", err)
	}
	if gotSess.Checklist == nil || len(gotSess.Checklist.Items) != 1 || gotSess.Checklist.Items[0].Title != "Inspect code" {
		t.Fatalf("expected persisted checklist, got %+v", gotSess.Checklist)
	}

	gotRun, err := st.GetRun(ctx, "r1")
	if err != nil {
		t.Fatalf("get run: %v", err)
	}
	if gotRun.ToolCallCount != 0 {
		t.Fatalf("expected suppressed checklist tool not to increment tool_call_count, got %d", gotRun.ToolCallCount)
	}

	evs, err := st.ListRunEventsBySession(ctx, "s1")
	if err != nil {
		t.Fatalf("list events: %v", err)
	}
	for _, ev := range evs {
		if ev.Kind == domain.EventToolCall || ev.Kind == domain.EventToolUpdate {
			t.Fatalf("expected checklist tool call to be suppressed, found %+v", ev)
		}
	}

	// ReconcileOrphans should finalize in_progress items to pending
	if err := st.ReconcileOrphans(ctx); err != nil {
		t.Fatalf("reconcile orphans: %v", err)
	}
	afterReconcile, err := st.GetSession(ctx, "s1")
	if err != nil {
		t.Fatalf("get session after reconcile: %v", err)
	}
	if afterReconcile.Checklist == nil || afterReconcile.Checklist.Items[0].Status != domain.ChecklistPending {
		t.Fatalf("expected in_progress item finalized to pending, got %+v", afterReconcile.Checklist)
	}
}
