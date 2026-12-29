package acp

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"

	acpsdk "github.com/coder/acp-go-sdk"

	"github.com/0xRBell/singularity-mcp/internal/domain"
	"github.com/0xRBell/singularity-mcp/internal/events"
	"github.com/0xRBell/singularity-mcp/internal/store"
)

const textFlushInterval = 50 * time.Millisecond

type activeTurn struct {
	acpSessionID string
	sessionID    string
	runID        string
	cwd          string
	policy       domain.PermissionPolicy
	ctx          context.Context

	checklistMu              sync.Mutex
	suppressedChecklistCalls map[string]struct{}
	lastChecklistItems       []domain.ChecklistItem
	hasLastChecklist         bool

	bufMu          sync.Mutex
	pendingText    strings.Builder
	pendingThought strings.Builder
	flushMu        sync.Mutex
	stopOnce       sync.Once
	stopFlush      chan struct{}
	flusherDone    chan struct{}
}

// Client implements github.com/coder/acp-go-sdk.Client with cwd confinement,
// Permission Policy enforcement, multiplexed per-session routing, and batched RunEvent persistence.
type Client struct {
	store *store.Store
	bus   *events.Bus
	gate  *PermissionGate
	terms *TerminalManager

	mu    sync.RWMutex
	turns map[string]*activeTurn
}

func NewClient(st *store.Store, bus *events.Bus, gate *PermissionGate) *Client {
	return &Client{
		store: st,
		bus:   bus,
		gate:  gate,
		terms: NewTerminalManager(),
		turns: make(map[string]*activeTurn),
	}
}

func (c *Client) SetActiveTurn(ctx context.Context, sessionID, runID, cwd string, policy domain.PermissionPolicy) {
	c.SetActiveSessionTurn(ctx, "", sessionID, runID, cwd, policy)
}

func (c *Client) SetActiveSessionTurn(ctx context.Context, acpSessionID, sessionID, runID, cwd string, policy domain.PermissionPolicy) {
	t := &activeTurn{
		acpSessionID:             acpSessionID,
		sessionID:                sessionID,
		runID:                    runID,
		cwd:                      cwd,
		policy:                   policy,
		ctx:                      ctx,
		suppressedChecklistCalls: make(map[string]struct{}),
		stopFlush:                make(chan struct{}),
		flusherDone:              make(chan struct{}),
	}

	c.mu.Lock()
	prev := c.turns[acpSessionID]
	c.turns[acpSessionID] = t
	c.mu.Unlock()

	if prev != nil {
		c.stopAndFlushTurn(prev)
	}

	go c.runTurnFlusher(t)
}

func (c *Client) ClearActiveTurn() {
	c.ClearActiveSessionTurn("")
}

func (c *Client) ClearActiveSessionTurn(acpSessionID string) {
	c.mu.Lock()
	t := c.turns[acpSessionID]
	delete(c.turns, acpSessionID)
	c.mu.Unlock()

	if t != nil {
		c.stopAndFlushTurn(t)
	}
}

func (c *Client) Close() {
	c.mu.Lock()
	remaining := make([]*activeTurn, 0, len(c.turns))
	for id, t := range c.turns {
		remaining = append(remaining, t)
		delete(c.turns, id)
	}
	c.mu.Unlock()

	for _, t := range remaining {
		c.stopAndFlushTurn(t)
	}
	c.terms.CloseAll()
}

func (c *Client) runTurnFlusher(t *activeTurn) {
	defer close(t.flusherDone)
	ticker := time.NewTicker(textFlushInterval)
	defer ticker.Stop()

	for {
		select {
		case <-ticker.C:
			c.flushTurn(t)
		case <-t.stopFlush:
			c.flushTurn(t)
			return
		}
	}
}

func (c *Client) stopAndFlushTurn(t *activeTurn) {
	t.stopOnce.Do(func() {
		close(t.stopFlush)
	})
	<-t.flusherDone
}

func (c *Client) flushTurn(t *activeTurn) {
	t.flushMu.Lock()
	defer t.flushMu.Unlock()

	t.bufMu.Lock()
	thought := t.pendingThought.String()
	t.pendingThought.Reset()
	text := t.pendingText.String()
	t.pendingText.Reset()
	t.bufMu.Unlock()

	if thought == "" && text == "" {
		return
	}

	bg := context.Background()
	if thought != "" {
		raw, _ := json.Marshal(map[string]any{"text": thought})
		if ev, err := c.store.AppendRunEvent(bg, domain.RunEvent{
			RunID:       t.runID,
			SessionID:   t.sessionID,
			Kind:        domain.EventThoughtChunk,
			PayloadJSON: string(raw),
			CreatedAt:   domain.NowUTC(),
		}); err == nil {
			c.bus.PublishRunEvent(ev)
		}
	}
	if text != "" {
		if ev, err := c.store.AppendRunTextChunk(bg, t.runID, t.sessionID, text); err == nil {
			c.bus.PublishRunEvent(ev)
		}
	}
}

func (c *Client) currentTurn(acpSessionID acpsdk.SessionId) (*activeTurn, error) {
	key := string(acpSessionID)
	c.mu.RLock()
	defer c.mu.RUnlock()
	if t, ok := c.turns[key]; ok {
		return t, nil
	}
	if key == "" && len(c.turns) == 1 {
		for _, t := range c.turns {
			return t, nil
		}
	}
	if t, ok := c.turns[""]; ok && len(c.turns) == 1 {
		return t, nil
	}
	return nil, fmt.Errorf("no active run bound to ACP session %q", key)
}

func (c *Client) emitEvent(ctx context.Context, t *activeTurn, kind domain.RunEventKind, payload any) {
	// Flush buffered text/thought chunks before emitting a non-text event so ordering is preserved.
	c.flushTurn(t)
	raw, _ := json.Marshal(payload)
	ev, err := c.store.AppendRunEvent(ctx, domain.RunEvent{
		RunID:       t.runID,
		SessionID:   t.sessionID,
		Kind:        kind,
		PayloadJSON: string(raw),
		CreatedAt:   domain.NowUTC(),
	})
	if err == nil {
		c.bus.PublishRunEvent(ev)
	}
}

func (c *Client) authorizeClientOp(ctx context.Context, t *activeTurn, toolName string, kind domain.PermissionKind, details any) error {
	resolved, approved := EvaluatePolicy(t.policy, kind)
	if resolved {
		if !approved {
			c.emitEvent(ctx, t, domain.EventError, map[string]any{
				"code":    "permission_denied",
				"tool":    toolName,
				"kind":    kind,
				"policy":  t.policy,
				"details": details,
			})
			return fmt.Errorf("permission denied by policy %q for %s", t.policy, toolName)
		}
		return nil
	}

	// ask-ui policy
	dec, err := c.waitForUserPermission(ctx, t, toolName, kind, details, nil)
	if err != nil {
		return err
	}
	if !dec.Approved {
		return fmt.Errorf("permission denied (%s) for %s", dec.Reason, toolName)
	}
	return nil
}

func (c *Client) waitForUserPermission(
	ctx context.Context,
	t *activeTurn,
	toolName string,
	kind domain.PermissionKind,
	details any,
	options []acpsdk.PermissionOption,
) (PermissionDecision, error) {
	detailsRaw, _ := json.Marshal(map[string]any{
		"details": details,
		"options": options,
	})
	pr := domain.PermissionRequest{
		ID:          domain.NewID(),
		RunID:       t.runID,
		SessionID:   t.sessionID,
		ToolName:    toolName,
		Kind:        kind,
		DetailsJSON: string(detailsRaw),
		Status:      domain.PermPending,
		CreatedAt:   domain.NowUTC(),
	}

	ch := c.gate.Register(pr.ID)
	if err := c.store.CreatePermissionRequest(ctx, pr); err != nil {
		c.gate.Unregister(pr.ID)
		return PermissionDecision{}, err
	}

	_ = c.store.UpdateRunStatus(ctx, t.runID, domain.RunWaitingPermission)
	_ = c.store.UpdateSessionStatus(ctx, t.sessionID, domain.SessionWaitingPermission)
	c.emitEvent(ctx, t, domain.EventPermissionRequested, pr)
	c.bus.PublishPermissionRequested(pr)
	if r, err := c.store.GetRun(ctx, t.runID); err == nil {
		c.bus.PublishRunUpdated(r)
	}
	if s, err := c.store.GetSession(ctx, t.sessionID); err == nil {
		c.bus.PublishSessionUpdated(s)
	}

	waitCtx := ctx
	if t.ctx != nil {
		waitCtx = t.ctx
	}
	dec := c.gate.Wait(waitCtx, pr.ID, ch)

	// Ensure timeout/cancel transitions are persisted in SQLite. If a user raced and
	// already resolved the request in SQLite, honor the persisted user decision.
	if dec.Reason == domain.ReasonTimeout || dec.Reason == domain.ReasonCancelled {
		resolvedPR, err := c.store.ResolvePermissionRequest(context.Background(), pr.ID, domain.PermDenied, "", dec.Reason)
		if err == nil {
			c.emitEvent(context.Background(), t, domain.EventPermissionResolved, resolvedPR)
			c.bus.PublishPermissionResolved(resolvedPR)
		} else if errors.Is(err, domain.ErrAlreadyResolved) {
			dec = PermissionDecision{
				Approved: resolvedPR.Status == domain.PermApproved,
				OptionID: resolvedPR.SelectedOptionID,
				Reason:   resolvedPR.ResolutionReason,
			}
		}
	}

	// Transition back to running only if the turn wasn't cancelled and the Run is still waiting_permission.
	if waitCtx.Err() == nil && dec.Reason != domain.ReasonCancelled {
		if transitioned, _ := c.store.TransitionRunStatus(context.Background(), t.runID, domain.RunWaitingPermission, domain.RunRunning); transitioned {
			_ = c.store.UpdateSessionStatus(context.Background(), t.sessionID, domain.SessionRunning)
			if r, err := c.store.GetRun(context.Background(), t.runID); err == nil {
				c.bus.PublishRunUpdated(r)
			}
			if s, err := c.store.GetSession(context.Background(), t.sessionID); err == nil {
				c.bus.PublishSessionUpdated(s)
			}
		}
	}

	return dec, nil
}

// --- acpsdk.Client implementation ---

func (c *Client) ReadTextFile(ctx context.Context, params acpsdk.ReadTextFileRequest) (acpsdk.ReadTextFileResponse, error) {
	t, err := c.currentTurn(params.SessionId)
	if err != nil {
		return acpsdk.ReadTextFileResponse{}, err
	}
	resolved, err := ResolveInCwd(t.cwd, params.Path)
	if err != nil {
		c.emitEvent(ctx, t, domain.EventError, map[string]any{"code": domain.ErrorCode(err), "path": params.Path, "message": err.Error()})
		return acpsdk.ReadTextFileResponse{}, err
	}
	content, err := readTextFileLines(resolved, params.Line, params.Limit)
	if err != nil {
		return acpsdk.ReadTextFileResponse{}, err
	}
	return acpsdk.ReadTextFileResponse{Content: content}, nil
}

func (c *Client) WriteTextFile(ctx context.Context, params acpsdk.WriteTextFileRequest) (acpsdk.WriteTextFileResponse, error) {
	t, err := c.currentTurn(params.SessionId)
	if err != nil {
		return acpsdk.WriteTextFileResponse{}, err
	}
	resolved, err := ResolveInCwd(t.cwd, params.Path)
	if err != nil {
		c.emitEvent(ctx, t, domain.EventError, map[string]any{"code": domain.ErrorCode(err), "path": params.Path, "message": err.Error()})
		return acpsdk.WriteTextFileResponse{}, err
	}
	if err := c.authorizeClientOp(ctx, t, "fs/write_text_file", domain.PermWrite, map[string]any{"path": resolved}); err != nil {
		return acpsdk.WriteTextFileResponse{}, err
	}
	if err := os.MkdirAll(filepath.Dir(resolved), 0o755); err != nil {
		return acpsdk.WriteTextFileResponse{}, err
	}
	if err := os.WriteFile(resolved, []byte(params.Content), 0o644); err != nil {
		return acpsdk.WriteTextFileResponse{}, err
	}
	return acpsdk.WriteTextFileResponse{}, nil
}

func (c *Client) RequestPermission(ctx context.Context, params acpsdk.RequestPermissionRequest) (acpsdk.RequestPermissionResponse, error) {
	t, err := c.currentTurn(params.SessionId)
	if err != nil {
		return acpsdk.RequestPermissionResponse{Outcome: acpsdk.NewRequestPermissionOutcomeCancelled()}, nil
	}

	title := "tool"
	if v, ok := params.ToolCall.Title.Value(); ok && v != "" {
		title = v
	} else if v, ok := params.ToolCall.Name.Value(); ok && v != "" {
		title = v
	}
	var toolKind string
	if v, ok := params.ToolCall.Kind.Value(); ok {
		toolKind = string(v)
	}
	kind := ClassifyPermissionKind(toolKind, title)

	resolved, approved := EvaluatePolicy(t.policy, kind)
	if resolved {
		status := domain.PermDenied
		var optID acpsdk.PermissionOptionId
		var hasOpt bool
		if approved {
			status = domain.PermApproved
			optID, hasOpt = PickAllowOption(params.Options)
		} else {
			optID, hasOpt = PickRejectOption(params.Options)
		}

		now := domain.NowUTC()
		detailsRaw, _ := json.Marshal(map[string]any{
			"toolCall": params.ToolCall,
			"options":  params.Options,
		})
		pr := domain.PermissionRequest{
			ID:               domain.NewID(),
			RunID:            t.runID,
			SessionID:        t.sessionID,
			ToolName:         title,
			Kind:             kind,
			DetailsJSON:      string(detailsRaw),
			Status:           status,
			SelectedOptionID: string(optID),
			ResolutionReason: domain.ReasonPolicy,
			CreatedAt:        now,
			ResolvedAt:       &now,
		}
		_ = c.store.CreatePermissionRequest(ctx, pr)
		c.emitEvent(ctx, t, domain.EventPermissionResolved, pr)
		c.bus.PublishPermissionResolved(pr)

		if hasOpt {
			return acpsdk.RequestPermissionResponse{
				Outcome: acpsdk.NewRequestPermissionOutcomeSelected(optID),
			}, nil
		}
		return acpsdk.RequestPermissionResponse{
			Outcome: acpsdk.NewRequestPermissionOutcomeCancelled(),
		}, nil
	}

	// ask-ui flow
	dec, err := c.waitForUserPermission(ctx, t, title, kind, params.ToolCall, params.Options)
	if err != nil {
		return acpsdk.RequestPermissionResponse{Outcome: acpsdk.NewRequestPermissionOutcomeCancelled()}, nil
	}
	if dec.Reason == domain.ReasonCancelled {
		return acpsdk.RequestPermissionResponse{Outcome: acpsdk.NewRequestPermissionOutcomeCancelled()}, nil
	}
	if dec.Approved {
		if dec.OptionID != "" {
			return acpsdk.RequestPermissionResponse{
				Outcome: acpsdk.NewRequestPermissionOutcomeSelected(acpsdk.PermissionOptionId(dec.OptionID)),
			}, nil
		}
		if optID, ok := PickAllowOption(params.Options); ok {
			return acpsdk.RequestPermissionResponse{
				Outcome: acpsdk.NewRequestPermissionOutcomeSelected(optID),
			}, nil
		}
	}
	if dec.OptionID != "" {
		return acpsdk.RequestPermissionResponse{
			Outcome: acpsdk.NewRequestPermissionOutcomeSelected(acpsdk.PermissionOptionId(dec.OptionID)),
		}, nil
	}
	if optID, ok := PickRejectOption(params.Options); ok {
		return acpsdk.RequestPermissionResponse{
			Outcome: acpsdk.NewRequestPermissionOutcomeSelected(optID),
		}, nil
	}
	return acpsdk.RequestPermissionResponse{Outcome: acpsdk.NewRequestPermissionOutcomeCancelled()}, nil
}

func (c *Client) applyChecklistUpdate(ctx context.Context, t *activeTurn, items []domain.ChecklistItem) {
	t.checklistMu.Lock()
	if t.hasLastChecklist && domain.ChecklistItemsEqual(t.lastChecklistItems, items) {
		t.checklistMu.Unlock()
		return
	}
	copied := make([]domain.ChecklistItem, len(items))
	copy(copied, items)
	t.lastChecklistItems = copied
	t.hasLastChecklist = true
	t.checklistMu.Unlock()

	var checklist *domain.Checklist
	if len(copied) > 0 {
		checklist = &domain.Checklist{
			Items:     copied,
			RunID:     t.runID,
			UpdatedAt: domain.NowUTC(),
		}
	}
	if err := c.store.UpdateSessionChecklist(ctx, t.sessionID, checklist); err == nil {
		if sess, sErr := c.store.GetSession(ctx, t.sessionID); sErr == nil {
			c.bus.PublishSessionUpdated(sess)
		}
	}
	c.emitEvent(ctx, t, domain.EventPlan, map[string]any{"items": copied})
}

func (c *Client) SessionUpdate(ctx context.Context, params acpsdk.SessionNotification) error {
	t, err := c.currentTurn(params.SessionId)
	if err != nil {
		// Ignore replay updates when no active Run is bound (e.g. during cold session/load).
		return nil
	}

	u := params.Update
	switch {
	case u.AgentMessageChunk != nil:
		if u.AgentMessageChunk.Content.Text != nil {
			text := u.AgentMessageChunk.Content.Text.Text
			t.bufMu.Lock()
			t.pendingText.WriteString(text)
			t.bufMu.Unlock()
		}
	case u.AgentThoughtChunk != nil:
		if u.AgentThoughtChunk.Content.Text != nil {
			t.bufMu.Lock()
			t.pendingThought.WriteString(u.AgentThoughtChunk.Content.Text.Text)
			t.bufMu.Unlock()
		}
	case u.ToolCall != nil:
		name := ""
		if u.ToolCall.Name != nil {
			name = *u.ToolCall.Name
		}
		if IsChecklistToolName(name) || IsChecklistToolName(u.ToolCall.Title) {
			callID := string(u.ToolCall.ToolCallId)
			t.checklistMu.Lock()
			t.suppressedChecklistCalls[callID] = struct{}{}
			t.checklistMu.Unlock()
			if items, ok := ExtractChecklistStepsFromToolInput(u.ToolCall.RawInput); ok {
				c.applyChecklistUpdate(ctx, t, items)
			}
			return nil
		}
		_ = c.store.IncrementToolCalls(ctx, t.runID)
		c.emitEvent(ctx, t, domain.EventToolCall, u.ToolCall)
	case u.ToolCallUpdate != nil:
		callID := string(u.ToolCallUpdate.ToolCallId)
		t.checklistMu.Lock()
		_, suppressed := t.suppressedChecklistCalls[callID]
		t.checklistMu.Unlock()
		if !suppressed {
			if v, ok := u.ToolCallUpdate.Name.Value(); ok && IsChecklistToolName(v) {
				suppressed = true
			} else if v, ok := u.ToolCallUpdate.Title.Value(); ok && IsChecklistToolName(v) {
				suppressed = true
			}
			if suppressed {
				t.checklistMu.Lock()
				t.suppressedChecklistCalls[callID] = struct{}{}
				t.checklistMu.Unlock()
			}
		}
		if suppressed {
			if rawIn, ok := u.ToolCallUpdate.RawInput.Value(); ok {
				if items, parsed := ExtractChecklistStepsFromToolInput(rawIn); parsed {
					c.applyChecklistUpdate(ctx, t, items)
				}
			}
			if st, ok := u.ToolCallUpdate.Status.Value(); ok && (st == acpsdk.ToolCallStatusCompleted || st == acpsdk.ToolCallStatusFailed) {
				t.checklistMu.Lock()
				delete(t.suppressedChecklistCalls, callID)
				t.checklistMu.Unlock()
			}
			return nil
		}
		c.emitEvent(ctx, t, domain.EventToolUpdate, u.ToolCallUpdate)
	case u.Plan != nil:
		if items, ok := NormalizePlanEntries(u.Plan.Entries); ok {
			c.applyChecklistUpdate(ctx, t, items)
		}
	case u.PlanUpdate != nil:
		if raw, mErr := json.Marshal(u.PlanUpdate.Plan); mErr == nil {
			if items, ok := ExtractChecklistStepsFromToolInput(raw); ok {
				c.applyChecklistUpdate(ctx, t, items)
			}
		}
	}
	return nil
}

func (c *Client) CreateTerminal(ctx context.Context, params acpsdk.CreateTerminalRequest) (acpsdk.CreateTerminalResponse, error) {
	t, err := c.currentTurn(params.SessionId)
	if err != nil {
		return acpsdk.CreateTerminalResponse{}, err
	}
	if params.Cwd != nil && *params.Cwd != "" {
		if _, err := ResolveInCwd(t.cwd, *params.Cwd); err != nil {
			c.emitEvent(ctx, t, domain.EventError, map[string]any{"code": domain.ErrorCode(err), "cwd": *params.Cwd, "message": err.Error()})
			return acpsdk.CreateTerminalResponse{}, err
		}
	}
	if err := c.authorizeClientOp(ctx, t, "terminal/create", domain.PermShell, map[string]any{
		"command": params.Command,
		"args":    params.Args,
		"cwd":     params.Cwd,
	}); err != nil {
		return acpsdk.CreateTerminalResponse{}, err
	}
	return c.terms.Create(ctx, t.cwd, params)
}

func (c *Client) KillTerminal(ctx context.Context, params acpsdk.KillTerminalRequest) (acpsdk.KillTerminalResponse, error) {
	return acpsdk.KillTerminalResponse{}, c.terms.Kill(string(params.TerminalId))
}

func (c *Client) TerminalOutput(ctx context.Context, params acpsdk.TerminalOutputRequest) (acpsdk.TerminalOutputResponse, error) {
	return c.terms.Output(string(params.TerminalId))
}

func (c *Client) ReleaseTerminal(ctx context.Context, params acpsdk.ReleaseTerminalRequest) (acpsdk.ReleaseTerminalResponse, error) {
	return acpsdk.ReleaseTerminalResponse{}, c.terms.Release(string(params.TerminalId))
}

func (c *Client) WaitForTerminalExit(ctx context.Context, params acpsdk.WaitForTerminalExitRequest) (acpsdk.WaitForTerminalExitResponse, error) {
	return c.terms.WaitForExit(ctx, string(params.TerminalId))
}

func (c *Client) CompleteElicitation(ctx context.Context, params acpsdk.CompleteElicitationNotification) error {
	return nil
}

func (c *Client) CreateElicitation(ctx context.Context, params acpsdk.CreateElicitationRequest) (acpsdk.CreateElicitationResponse, error) {
	return acpsdk.CreateElicitationResponse{}, fmt.Errorf("elicitation not supported")
}
