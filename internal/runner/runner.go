package runner

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	acpsdk "github.com/coder/acp-go-sdk"

	"github.com/0xRBell/singularity-mcp/internal/acp"
	"github.com/0xRBell/singularity-mcp/internal/config"
	"github.com/0xRBell/singularity-mcp/internal/domain"
	"github.com/0xRBell/singularity-mcp/internal/events"
	"github.com/0xRBell/singularity-mcp/internal/store"
)

const defaultMaxTurnContinuations = 3

type CreateSessionParams struct {
	ProviderID       string
	Prompt           string
	Cwd              string
	Model            string
	Effort           string
	Mode             string
	PermissionPolicy domain.PermissionPolicy
	Title            string
	HarnessName      string
}

type ResumeSessionParams struct {
	SessionID        string
	Prompt           string
	Model            string
	Effort           string
	PermissionPolicy domain.PermissionPolicy
}

type activeRunEntry struct {
	runID     string
	sessionID string
	cancel    context.CancelFunc
	cancelled atomic.Bool
	handle    *acp.ProcessHandle
	mu        sync.Mutex
}

func (a *activeRunEntry) markCancelled() {
	a.cancelled.Store(true)
}

func (a *activeRunEntry) isCancelled(ctx context.Context) bool {
	return a.cancelled.Load() || errors.Is(ctx.Err(), context.Canceled)
}

func (a *activeRunEntry) setHandle(h *acp.ProcessHandle) {
	a.mu.Lock()
	a.handle = h
	a.mu.Unlock()
}

func (a *activeRunEntry) getHandle() *acp.ProcessHandle {
	a.mu.Lock()
	defer a.mu.Unlock()
	return a.handle
}

// Runner coordinates Session/Run lifecycle, per-Session concurrency, ACP subprocesses, and Permission Requests.
type Runner struct {
	cfg   *config.Manager
	store *store.Store
	bus   *events.Bus
	pool  *acp.Pool
	gate  *acp.PermissionGate

	mu        sync.Mutex
	bySession map[string]*activeRunEntry
	byRun     map[string]*activeRunEntry
	catalogs  map[string]domain.ProviderCatalog
	wg        sync.WaitGroup
}

func New(cfg *config.Manager, st *store.Store, bus *events.Bus, pool *acp.Pool, gate *acp.PermissionGate) *Runner {
	catalogs := make(map[string]domain.ProviderCatalog)
	if st != nil {
		if persisted, err := st.LoadProviderCatalogs(context.Background()); err == nil {
			for k, v := range persisted {
				catalogs[k] = v
			}
		}
	}
	return &Runner{
		cfg:       cfg,
		store:     st,
		bus:       bus,
		pool:      pool,
		gate:      gate,
		bySession: make(map[string]*activeRunEntry),
		byRun:     make(map[string]*activeRunEntry),
		catalogs:  catalogs,
	}
}

func (r *Runner) Config() *config.Manager { return r.cfg }
func (r *Runner) Store() *store.Store     { return r.store }
func (r *Runner) Bus() *events.Bus        { return r.bus }

func (r *Runner) DashboardURL(sessionID string) string {
	return fmt.Sprintf("%s/sessions/%s", r.cfg.BaseURL(), sessionID)
}

func (r *Runner) CreateSession(ctx context.Context, p CreateSessionParams) (domain.Session, domain.Run, error) {
	if strings.TrimSpace(p.Prompt) == "" {
		return domain.Session{}, domain.Run{}, domain.WrapError(domain.ErrInvalidInput, "prompt is required", nil)
	}
	prov, ok := r.cfg.Provider(p.ProviderID)
	if !ok {
		return domain.Session{}, domain.Run{}, domain.WrapError(domain.ErrProviderNotFound, p.ProviderID, nil)
	}
	if !prov.Enabled {
		return domain.Session{}, domain.Run{}, domain.WrapError(domain.ErrProviderDisabled, p.ProviderID, nil)
	}

	canonicalCwd, err := acp.ValidateCwd(p.Cwd, r.cfg.Get().Security.AllowedRoots)
	if err != nil {
		return domain.Session{}, domain.Run{}, err
	}

	policy := p.PermissionPolicy
	if policy == "" {
		policy = prov.DefaultPermissionPolicy
	}
	if !policy.IsValid() {
		return domain.Session{}, domain.Run{}, domain.WrapError(domain.ErrInvalidPolicy, string(policy), nil)
	}

	title := strings.TrimSpace(p.Title)
	if title == "" {
		title = truncateTitle(p.Prompt, 80)
	}

	now := domain.NowUTC()
	model := strings.TrimSpace(p.Model)
	if model == "" {
		model = prov.DefaultModel
	}
	effort := strings.TrimSpace(p.Effort)
	if effort == "" {
		effort = prov.DefaultEffort
	}

	sess := domain.Session{
		ID:               domain.NewID(),
		ProviderID:       prov.ID,
		Cwd:              canonicalCwd,
		Title:            title,
		Model:            model,
		Effort:           effort,
		Mode:             p.Mode,
		PermissionPolicy: policy,
		HarnessName:      p.HarnessName,
		Status:           domain.SessionRunning,
		CreatedAt:        now,
		UpdatedAt:        now,
	}
	if err := r.store.CreateSession(ctx, sess); err != nil {
		return domain.Session{}, domain.Run{}, err
	}

	run := domain.Run{
		ID:        domain.NewID(),
		SessionID: sess.ID,
		Prompt:    p.Prompt,
		Status:    domain.RunRunning,
		StartedAt: now,
	}
	if err := r.store.CreateRun(ctx, run); err != nil {
		return domain.Session{}, domain.Run{}, err
	}

	runCtx, cancel := context.WithCancel(context.Background())
	entry := &activeRunEntry{
		runID:     run.ID,
		sessionID: sess.ID,
		cancel:    cancel,
	}

	r.mu.Lock()
	r.bySession[sess.ID] = entry
	r.byRun[run.ID] = entry
	r.mu.Unlock()

	r.bus.PublishSessionUpdated(sess)
	r.bus.PublishRunUpdated(run)

	r.wg.Add(1)
	go func() {
		defer r.wg.Done()
		r.executeRun(runCtx, entry, prov, sess, run, true)
	}()

	return sess, run, nil
}

func (r *Runner) ResumeSession(ctx context.Context, p ResumeSessionParams) (domain.Session, domain.Run, error) {
	if strings.TrimSpace(p.Prompt) == "" {
		return domain.Session{}, domain.Run{}, domain.WrapError(domain.ErrInvalidInput, "prompt is required", nil)
	}
	sess, err := r.store.GetSession(ctx, p.SessionID)
	if err != nil {
		return domain.Session{}, domain.Run{}, err
	}
	prov, ok := r.cfg.Provider(sess.ProviderID)
	if !ok {
		return domain.Session{}, domain.Run{}, domain.WrapError(domain.ErrProviderNotFound, sess.ProviderID, nil)
	}
	if !prov.Enabled {
		return domain.Session{}, domain.Run{}, domain.WrapError(domain.ErrProviderDisabled, sess.ProviderID, nil)
	}

	policy := sess.PermissionPolicy
	if p.PermissionPolicy != "" {
		if !p.PermissionPolicy.IsValid() {
			return domain.Session{}, domain.Run{}, domain.WrapError(domain.ErrInvalidPolicy, string(p.PermissionPolicy), nil)
		}
		policy = p.PermissionPolicy
	}

	now := domain.NowUTC()
	run := domain.Run{
		ID:        domain.NewID(),
		SessionID: sess.ID,
		Prompt:    p.Prompt,
		Status:    domain.RunRunning,
		StartedAt: now,
	}

	runCtx, cancel := context.WithCancel(context.Background())
	entry := &activeRunEntry{
		runID:     run.ID,
		sessionID: sess.ID,
		cancel:    cancel,
	}

	// Atomically claim the Session slot (single active Run per Session invariant).
	r.mu.Lock()
	if _, busy := r.bySession[sess.ID]; busy {
		r.mu.Unlock()
		cancel()
		return domain.Session{}, domain.Run{}, domain.WrapError(domain.ErrSessionBusy, "session "+sess.ID, nil)
	}
	r.bySession[sess.ID] = entry
	r.byRun[run.ID] = entry
	r.mu.Unlock()

	if policy != sess.PermissionPolicy {
		_ = r.store.UpdateSessionPolicy(ctx, sess.ID, policy)
		sess.PermissionPolicy = policy
	}
	newModel := sess.Model
	newEffort := sess.Effort
	if m := strings.TrimSpace(p.Model); m != "" {
		newModel = m
	}
	if e := strings.TrimSpace(p.Effort); e != "" {
		newEffort = e
	}
	if newModel != sess.Model || newEffort != sess.Effort {
		_ = r.store.UpdateSessionModelEffort(ctx, sess.ID, newModel, newEffort)
		sess.Model = newModel
		sess.Effort = newEffort
	}
	if domain.IsChecklistResolved(sess.Checklist) {
		_ = r.store.UpdateSessionChecklist(ctx, sess.ID, nil)
		sess.Checklist = nil
	}
	if err := r.store.CreateRun(ctx, run); err != nil {
		r.clearActive(entry)
		cancel()
		return domain.Session{}, domain.Run{}, err
	}
	_ = r.store.UpdateSessionStatus(ctx, sess.ID, domain.SessionRunning)
	sess.Status = domain.SessionRunning
	sess.UpdatedAt = now

	r.bus.PublishSessionUpdated(sess)
	r.bus.PublishRunUpdated(run)

	r.wg.Add(1)
	go func() {
		defer r.wg.Done()
		r.executeRun(runCtx, entry, prov, sess, run, false)
	}()

	return sess, run, nil
}

func (r *Runner) executeRun(
	ctx context.Context,
	entry *activeRunEntry,
	prov domain.ProviderConfig,
	sess domain.Session,
	run domain.Run,
	isNewSession bool,
) {
	defer r.clearActive(entry)

	handle, acpSessID, err := r.acquireHandle(ctx, prov, sess, isNewSession)
	if err != nil {
		r.finishRun(sess.ID, run.ID, domain.RunFailed, "", err.Error(), "")
		return
	}
	entry.setHandle(handle)
	handle.AcquireTurn()
	defer func() {
		handle.Client.ClearActiveSessionTurn(acpSessID)
		handle.ReleaseTurn()
	}()

	handle.Client.SetActiveSessionTurn(ctx, acpSessID, sess.ID, run.ID, sess.Cwd, sess.PermissionPolicy)

	if isNewSession && sess.Mode != "" {
		_, _ = handle.Conn.SetSessionMode(ctx, acpsdk.SetSessionModeRequest{
			SessionId: acpsdk.SessionId(acpSessID),
			ModeId:    acpsdk.SessionModeId(sess.Mode),
		})
	}
	if sess.Model != "" || sess.Effort != "" {
		cfgState := handle.GetSessionConfig(acpSessID)
		modelToApply := ""
		if sess.Model != "" && sess.Model != cfgState.AppliedModel {
			modelToApply = sess.Model
		}
		effortToApply := ""
		if sess.Effort != "" && sess.Effort != cfgState.AppliedEffort {
			effortToApply = sess.Effort
		}
		if modelToApply != "" || effortToApply != "" {
			cat, newOpts, err := acp.ApplyModelAndEffort(ctx, handle.Conn, acpSessID, cfgState.ConfigOpts, modelToApply, effortToApply)
			r.cacheCatalog(prov.ID, cat)
			if err != nil {
				handle.Client.ClearActiveSessionTurn(acpSessID)
				r.finishRun(sess.ID, run.ID, domain.RunFailed, "", err.Error(), "")
				return
			}
			appliedModel := cfgState.AppliedModel
			if modelToApply != "" {
				appliedModel = modelToApply
			}
			appliedEffort := cfgState.AppliedEffort
			if effortToApply != "" {
				appliedEffort = effortToApply
			}
			handle.SetSessionConfig(acpSessID, newOpts, appliedModel, appliedEffort)
		}
	}

	promptText := run.Prompt
	continuations := 0
	maxContinuations := defaultMaxTurnContinuations
	var lastUsage *acpsdk.Usage

	for {
		handle.Client.ResetTurnPass(acpSessID)

		promptResp, err := handle.Conn.Prompt(ctx, acpsdk.PromptRequest{
			SessionId: acpsdk.SessionId(acpSessID),
			Prompt:    []acpsdk.ContentBlock{acpsdk.TextBlock(promptText)},
		})
		var stopReason string
		if err != nil {
			if entry.isCancelled(ctx) {
				handle.Client.ClearActiveSessionTurn(acpSessID)
				r.finishRun(sess.ID, run.ID, domain.RunCancelled, "cancelled", "", marshalUsage(lastUsage))
				return
			}
			if !handle.IsDead() && isRequestCancelledRPCError(err) {
				stopReason = string(acpsdk.StopReasonCancelled)
			} else {
				// Flush buffered text/thought chunks before finishRun reads final output_text from SQLite.
				handle.Client.ClearActiveSessionTurn(acpSessID)
				errMsg := err.Error()
				if handle.IsDead() {
					if tail := strings.TrimSpace(handle.StderrTail()); tail != "" {
						errMsg = fmt.Sprintf("%s (stderr: %s)", errMsg, tail)
					}
					r.pool.EvictHandle(handle)
				}
				r.denyPendingPermissions(sess.ID, run.ID, domain.ReasonCancelled)
				r.finishRun(sess.ID, run.ID, domain.RunFailed, "", errMsg, marshalUsage(lastUsage))
				return
			}
		} else {
			if promptResp.Usage != nil {
				lastUsage = promptResp.Usage
			}
			stopReason = string(promptResp.StopReason)
		}

		if entry.isCancelled(ctx) {
			handle.Client.ClearActiveSessionTurn(acpSessID)
			r.finishRun(sess.ID, run.ID, domain.RunCancelled, "cancelled", "", marshalUsage(lastUsage))
			return
		}

		handle.Client.FlushSessionTurn(acpSessID)
		pass := handle.Client.SnapshotTurnPass(acpSessID)

		shouldContinue, contReason := shouldAutoContinueTurn(stopReason, pass)
		if !shouldContinue {
			handle.Client.ClearActiveSessionTurn(acpSessID)
			r.finishRun(sess.ID, run.ID, domain.RunCompleted, stopReason, "", marshalUsage(lastUsage))
			return
		}

		if continuations >= maxContinuations {
			handle.Client.ClearActiveSessionTurn(acpSessID)
			if stopReason == string(acpsdk.StopReasonCancelled) {
				errMsg := buildExhaustedContinuationError(contReason, pass, continuations)
				r.finishRun(sess.ID, run.ID, domain.RunInterrupted, stopReason, errMsg, marshalUsage(lastUsage))
				return
			}
			r.finishRun(sess.ID, run.ID, domain.RunCompleted, stopReason, "", marshalUsage(lastUsage))
			return
		}

		continuations++
		promptText = buildContinuationPrompt(sess.PermissionPolicy, contReason, pass)
		r.recordTurnContinuation(sess.ID, run.ID, continuations, maxContinuations, contReason, stopReason, pass)
	}
}

func (r *Runner) acquireHandle(ctx context.Context, prov domain.ProviderConfig, sess domain.Session, isNewSession bool) (*acp.ProcessHandle, string, error) {
	if !isNewSession {
		if warm, ok := r.pool.Get(sess.ID); ok && sess.ACPSessionID != "" {
			return warm, sess.ACPSessionID, nil
		}
		if sess.ACPSessionID == "" {
			return nil, "", domain.WrapError(domain.ErrSessionNotResumable, "session has no acp_session_id", nil)
		}
	}

	handle, err := r.pool.GetOrSpawnProvider(ctx, prov, func() *acp.Client {
		return acp.NewClient(r.store, r.bus, r.gate)
	})
	if err != nil {
		return nil, "", err
	}

	if isNewSession {
		resp, err := handle.Conn.NewSession(ctx, acpsdk.NewSessionRequest{
			Cwd:        sess.Cwd,
			McpServers: []acpsdk.McpServer{},
		})
		if err != nil {
			if handle.IsDead() {
				r.pool.EvictHandle(handle)
			}
			return nil, "", fmt.Errorf("acp session/new: %w", err)
		}
		acpID := string(resp.SessionId)
		cat := acp.ExtractCatalog(resp.ConfigOptions)
		handle.SetSessionConfig(acpID, resp.ConfigOptions, cat.DefaultModel, cat.DefaultEffort)
		r.cacheCatalog(prov.ID, cat)
		_ = r.store.UpdateSessionACPID(context.Background(), sess.ID, acpID)
		r.pool.AttachSession(sess.ID, handle)
		return handle, acpID, nil
	}

	// Cold resume: prefer session/resume, else session/load, else ErrSessionNotResumable.
	if handle.AgentCaps.SessionCapabilities.Resume != nil {
		if _, err := handle.Conn.ResumeSession(ctx, acpsdk.ResumeSessionRequest{
			SessionId: acpsdk.SessionId(sess.ACPSessionID),
			Cwd:       sess.Cwd,
		}); err != nil {
			if handle.IsDead() {
				r.pool.EvictHandle(handle)
			}
			return nil, "", fmt.Errorf("acp session/resume: %w", err)
		}
		r.pool.AttachSession(sess.ID, handle)
		return handle, sess.ACPSessionID, nil
	}

	if handle.AgentCaps.LoadSession {
		if _, err := handle.Conn.LoadSession(ctx, acpsdk.LoadSessionRequest{
			SessionId:  acpsdk.SessionId(sess.ACPSessionID),
			Cwd:        sess.Cwd,
			McpServers: []acpsdk.McpServer{},
		}); err != nil {
			if handle.IsDead() {
				r.pool.EvictHandle(handle)
			}
			return nil, "", fmt.Errorf("acp session/load: %w", err)
		}
		r.pool.AttachSession(sess.ID, handle)
		return handle, sess.ACPSessionID, nil
	}

	return nil, "", domain.WrapError(domain.ErrSessionNotResumable, fmt.Sprintf("provider %q does not support session/resume or session/load", prov.ID), nil)
}

func (r *Runner) finishRun(sessionID, runID string, status domain.RunStatus, stopReason, errMsg, usageJSON string) {
	bg := context.Background()
	_ = r.store.CompleteRun(bg, runID, status, stopReason, errMsg, usageJSON)

	sessStatus := domain.SessionIdle
	if status == domain.RunFailed || status == domain.RunInterrupted {
		sessStatus = domain.SessionError
	}
	_ = r.store.UpdateSessionStatus(bg, sessionID, sessStatus)

	if run, err := r.store.GetRun(bg, runID); err == nil {
		raw, _ := json.Marshal(map[string]any{"status": status, "stop_reason": stopReason, "error": errMsg})
		if ev, eErr := r.store.AppendRunEvent(bg, domain.RunEvent{
			RunID:       runID,
			SessionID:   sessionID,
			Kind:        domain.EventStatusChanged,
			PayloadJSON: string(raw),
			CreatedAt:   domain.NowUTC(),
		}); eErr == nil {
			r.bus.PublishRunEvent(ev)
		}
		r.bus.PublishRunUpdated(run)
	}
	if sess, err := r.store.GetSession(bg, sessionID); err == nil {
		if sess.Checklist != nil && sess.Checklist.RunID == runID {
			terminal := domain.ChecklistPending
			if status == domain.RunFailed {
				terminal = domain.ChecklistFailed
			}
			if finalized, changed := domain.FinalizeChecklistInFlight(sess.Checklist, terminal, domain.NowUTC()); changed {
				_ = r.store.UpdateSessionChecklist(bg, sessionID, finalized)
				sess.Checklist = finalized
			}
		}
		r.bus.PublishSessionUpdated(sess)
	}
}

func (r *Runner) denyPendingPermissions(sessionID, runID string, reason domain.PermissionResolutionReason) {
	bg := context.Background()
	pending, err := r.store.ListPendingPermissionsBySession(bg, sessionID)
	if err != nil {
		return
	}
	for _, pr := range pending {
		if pr.RunID != runID {
			continue
		}
		if resolved, err := r.store.ResolvePermissionRequest(bg, pr.ID, domain.PermDenied, "", reason); err == nil {
			r.gate.Resolve(pr.ID, acp.PermissionDecision{Approved: false, Reason: reason})
			r.bus.PublishPermissionResolved(resolved)
		}
	}
}

func (r *Runner) clearActive(entry *activeRunEntry) {
	r.mu.Lock()
	if cur, ok := r.bySession[entry.sessionID]; ok && cur == entry {
		delete(r.bySession, entry.sessionID)
	}
	if cur, ok := r.byRun[entry.runID]; ok && cur == entry {
		delete(r.byRun, entry.runID)
	}
	r.mu.Unlock()
	entry.cancel()
}

// WaitForRun blocks until runID reaches a terminal state, timeout elapses, or ctx is cancelled.
// If onProgress is non-nil, it is invoked periodically while waiting.
func (r *Runner) WaitForRun(ctx context.Context, runID string, timeout time.Duration, onProgress func(elapsed time.Duration)) (domain.Run, error) {
	sub, unsub := r.bus.Subscribe(32)
	defer unsub()

	run, err := r.store.GetRun(ctx, runID)
	if err != nil {
		return domain.Run{}, err
	}
	if run.Status.IsTerminal() || timeout <= 0 {
		return run, nil
	}

	deadline := time.NewTimer(timeout)
	defer deadline.Stop()

	var progTicker *time.Ticker
	var progC <-chan time.Time
	if onProgress != nil {
		progTicker = time.NewTicker(5 * time.Second)
		defer progTicker.Stop()
		progC = progTicker.C
	}
	start := time.Now()

	for {
		select {
		case msg, ok := <-sub:
			if !ok {
				return r.store.GetRun(ctx, runID)
			}
			if msg.Type == events.TypeRunUpdated && msg.RunID == runID {
				if updated, ok := msg.Payload.(domain.Run); ok && updated.Status.IsTerminal() {
					return updated, nil
				}
			}
		case <-progC:
			onProgress(time.Since(start))
		case <-deadline.C:
			return r.store.GetRun(ctx, runID)
		case <-ctx.Done():
			return r.store.GetRun(context.Background(), runID)
		}
	}
}

func (r *Runner) DismissSessionChecklist(ctx context.Context, sessionID string) (domain.Session, error) {
	sess, err := r.store.GetSession(ctx, sessionID)
	if err != nil {
		return domain.Session{}, err
	}
	r.mu.Lock()
	_, busy := r.bySession[sessionID]
	r.mu.Unlock()
	if busy || sess.Status == domain.SessionRunning || sess.Status == domain.SessionWaitingPermission {
		return domain.Session{}, domain.WrapError(domain.ErrSessionBusy, "cannot dismiss checklist while a run is active", nil)
	}
	if err := r.store.UpdateSessionChecklist(ctx, sessionID, nil); err != nil {
		return domain.Session{}, err
	}
	updated, err := r.store.GetSession(ctx, sessionID)
	if err != nil {
		return domain.Session{}, err
	}
	r.bus.PublishSessionUpdated(updated)
	return updated, nil
}

func (r *Runner) CancelRun(ctx context.Context, runID string) (domain.Run, error) {
	run, err := r.store.GetRun(ctx, runID)
	if err != nil {
		return domain.Run{}, err
	}
	if run.Status.IsTerminal() {
		return run, nil
	}

	r.mu.Lock()
	entry := r.byRun[runID]
	r.mu.Unlock()

	if entry != nil {
		entry.markCancelled()
		if h := entry.getHandle(); h != nil {
			if sess, sErr := r.store.GetSession(ctx, run.SessionID); sErr == nil && sess.ACPSessionID != "" {
				_ = h.Conn.Cancel(context.Background(), acpsdk.CancelNotification{
					SessionId: acpsdk.SessionId(sess.ACPSessionID),
				})
			}
		}
		r.denyPendingPermissions(run.SessionID, run.ID, domain.ReasonCancelled)
		entry.cancel()
	}

	// Wait briefly for executeRun to settle status.
	settled, err := r.WaitForRun(ctx, runID, 2*time.Second, nil)
	if err == nil && settled.Status.IsTerminal() {
		return settled, nil
	}
	return r.store.GetRun(ctx, runID)
}

func (r *Runner) ResolvePermission(ctx context.Context, permissionID string, approved bool, optionID string) (domain.PermissionRequest, error) {
	status := domain.PermDenied
	if approved {
		status = domain.PermApproved
	}
	pr, err := r.store.ResolvePermissionRequest(ctx, permissionID, status, optionID, domain.ReasonUser)
	if err != nil {
		return pr, err
	}

	r.gate.Resolve(pr.ID, acp.PermissionDecision{
		Approved: approved,
		OptionID: optionID,
		Reason:   domain.ReasonUser,
	})

	raw, _ := json.Marshal(pr)
	if ev, eErr := r.store.AppendRunEvent(ctx, domain.RunEvent{
		RunID:       pr.RunID,
		SessionID:   pr.SessionID,
		Kind:        domain.EventPermissionResolved,
		PayloadJSON: string(raw),
		CreatedAt:   domain.NowUTC(),
	}); eErr == nil {
		r.bus.PublishRunEvent(ev)
	}
	r.bus.PublishPermissionResolved(pr)
	return pr, nil
}

func (r *Runner) cacheCatalog(providerID string, cat domain.ProviderCatalog) {
	if len(cat.Models) == 0 && len(cat.Efforts) == 0 {
		return
	}
	r.mu.Lock()
	r.catalogs[providerID] = cat
	r.mu.Unlock()
	if r.store != nil {
		_ = r.store.SaveProviderCatalog(context.Background(), providerID, cat)
	}
}

// WarmEnabledProviders pre-warms the shared ACP process for each enabled and available provider
// in the background, probing its catalog if not yet persisted.
func (r *Runner) WarmEnabledProviders(ctx context.Context) {
	summaries := r.cfg.ListProviderSummaries(false)
	for _, s := range summaries {
		if !s.Enabled || !s.Available {
			continue
		}
		prov, ok := r.cfg.Provider(s.ID)
		if !ok {
			continue
		}
		needsCatalog := r.CachedCatalog(s.ID) == nil
		r.wg.Add(1)
		go func(p domain.ProviderConfig, probe bool) {
			defer r.wg.Done()
			warmCtx, cancel := context.WithTimeout(ctx, 20*time.Second)
			defer cancel()
			cat, err := r.pool.WarmProvider(warmCtx, p, func() *acp.Client {
				return acp.NewClient(r.store, r.bus, r.gate)
			}, probe)
			if err == nil && probe {
				r.cacheCatalog(p.ID, cat)
			}
		}(prov, needsCatalog)
	}
}

func (r *Runner) CachedCatalog(providerID string) *domain.ProviderCatalog {
	r.mu.Lock()
	defer r.mu.Unlock()
	cat, ok := r.catalogs[providerID]
	if !ok {
		return nil
	}
	cp := cat
	return &cp
}

func (r *Runner) ListProviderSummaries(includeCommand bool) []domain.ProviderSummary {
	summaries := r.cfg.ListProviderSummaries(includeCommand)
	for i := range summaries {
		if cat := r.CachedCatalog(summaries[i].ID); cat != nil {
			summaries[i].Catalog = cat
		}
	}
	return summaries
}

func (r *Runner) TestProvider(ctx context.Context, providerID string) (acpsdk.InitializeResponse, domain.ProviderCatalog, error) {
	prov, ok := r.cfg.Provider(providerID)
	if !ok {
		return acpsdk.InitializeResponse{}, domain.ProviderCatalog{}, domain.WrapError(domain.ErrProviderNotFound, providerID, nil)
	}
	client := acp.NewClient(r.store, r.bus, r.gate)
	defer client.Close()
	initResp, cat, err := r.pool.TestProvider(ctx, prov, client)
	if err == nil {
		r.cacheCatalog(providerID, cat)
	}
	return initResp, cat, err
}

func (r *Runner) ProbeProviderCatalog(ctx context.Context, providerID string, refresh bool) (domain.ProviderCatalog, error) {
	if !refresh {
		if cached := r.CachedCatalog(providerID); cached != nil {
			return *cached, nil
		}
	}
	_, cat, err := r.TestProvider(ctx, providerID)
	return cat, err
}

func (r *Runner) Shutdown() {
	r.mu.Lock()
	entries := make([]*activeRunEntry, 0, len(r.byRun))
	for _, e := range r.byRun {
		entries = append(entries, e)
	}
	r.mu.Unlock()
	for _, e := range entries {
		e.markCancelled()
		e.cancel()
	}
	r.wg.Wait()
	r.pool.Close()
}

func marshalUsage(u *acpsdk.Usage) string {
	if u == nil {
		return ""
	}
	raw, err := json.Marshal(u)
	if err != nil {
		return ""
	}
	return string(raw)
}

func isRequestCancelledRPCError(err error) bool {
	var reqErr *acpsdk.RequestError
	return errors.As(err, &reqErr) && reqErr.Code == -32800
}

func hasPolicyDenial(pass acp.TurnPassSummary) bool {
	for _, d := range pass.DeniedTools {
		if d.Reason == domain.ReasonPolicy {
			return true
		}
	}
	return false
}

func shouldAutoContinueTurn(stopReason string, pass acp.TurnPassSummary) (bool, string) {
	if stopReason == string(acpsdk.StopReasonCancelled) {
		switch {
		case hasPolicyDenial(pass):
			return true, "unsolicited_cancel_after_policy_denial"
		case len(pass.DeniedTools) > 0:
			return true, "unsolicited_cancel_after_permission_denial"
		case len(pass.FailedTools) > 0:
			return true, "unsolicited_cancel_after_tool_failure"
		default:
			return true, "unsolicited_cancel"
		}
	}
	if stopReason == string(acpsdk.StopReasonEndTurn) && pass.HadTrailingToolFailure && (len(pass.DeniedTools) > 0 || len(pass.FailedTools) > 0) {
		switch {
		case hasPolicyDenial(pass):
			return true, "trailing_policy_denial"
		case len(pass.DeniedTools) > 0:
			return true, "trailing_permission_denial"
		default:
			return true, "trailing_tool_failure"
		}
	}
	return false, ""
}

func summarizeToolNames(names []string) string {
	seen := make(map[string]struct{}, len(names))
	out := make([]string, 0, min(len(names), 3))
	for _, n := range names {
		trimmed := strings.TrimSpace(n)
		if trimmed == "" {
			continue
		}
		trimmed = truncateTitle(trimmed, 80)
		if _, dup := seen[trimmed]; dup {
			continue
		}
		seen[trimmed] = struct{}{}
		out = append(out, trimmed)
		if len(out) >= 3 {
			break
		}
	}
	return strings.Join(out, ", ")
}

func deniedToolNames(pass acp.TurnPassSummary) []string {
	names := make([]string, 0, len(pass.DeniedTools))
	for _, d := range pass.DeniedTools {
		names = append(names, d.ToolName)
	}
	return names
}

func failedToolNames(pass acp.TurnPassSummary) []string {
	names := make([]string, 0, len(pass.FailedTools))
	for _, f := range pass.FailedTools {
		names = append(names, f.ToolName)
	}
	return names
}

func buildContinuationPrompt(policy domain.PermissionPolicy, reason string, pass acp.TurnPassSummary) string {
	switch reason {
	case "unsolicited_cancel_after_policy_denial", "trailing_policy_denial":
		tools := summarizeToolNames(deniedToolNames(pass))
		if tools == "" {
			tools = "a disallowed tool"
		}
		if policy == domain.PolicyReadOnly {
			return fmt.Sprintf(
				"[System: Your previous turn stopped early after tool call(s) (%s) were denied by this session's \"read-only\" permission policy. Do NOT retry shell commands, file writes, or other disallowed/mutating tools. Continue from where you left off using only permitted read-only tools and complete your response to the user's request.]",
				tools,
			)
		}
		return fmt.Sprintf(
			"[System: Your previous turn stopped early after tool call(s) (%s) were denied by this session's %q permission policy. Do NOT retry disallowed tools. Continue from where you left off using an allowed approach and complete your response to the user's request.]",
			tools, policy,
		)

	case "unsolicited_cancel_after_permission_denial", "trailing_permission_denial":
		tools := summarizeToolNames(deniedToolNames(pass))
		if tools == "" {
			tools = "a tool call"
		}
		denialReason := "denied"
		if len(pass.DeniedTools) > 0 && pass.DeniedTools[0].Reason != "" {
			denialReason = string(pass.DeniedTools[0].Reason)
		}
		return fmt.Sprintf(
			"[System: Your previous turn stopped early after permission for %s was denied (%s). Do NOT retry that denied action. Continue from where you left off using an alternative approach if possible, or summarize your findings and note what was blocked.]",
			tools, denialReason,
		)

	case "unsolicited_cancel_after_tool_failure", "trailing_tool_failure":
		tools := summarizeToolNames(failedToolNames(pass))
		if tools == "" {
			tools = "one or more tool calls"
		}
		return fmt.Sprintf(
			"[System: Your previous turn stopped early after tool call(s) (%s) failed or were interrupted. The user did not cancel the run. Continue from where you left off—retry or work around the failure as needed—and complete your response to the user's request.]",
			tools,
		)

	default:
		return "[System: Your previous turn was interrupted unexpectedly before completion (the user did not cancel the run). Continue from where you left off and complete your response to the user's request.]"
	}
}

func buildExhaustedContinuationError(reason string, pass acp.TurnPassSummary, attempts int) string {
	switch reason {
	case "unsolicited_cancel_after_policy_denial":
		tools := summarizeToolNames(deniedToolNames(pass))
		if tools != "" {
			return fmt.Sprintf("provider repeatedly aborted turn after permission policy denied %s (%d recovery attempts exhausted)", tools, attempts)
		}
		return fmt.Sprintf("provider repeatedly aborted turn after permission policy denial (%d recovery attempts exhausted)", attempts)
	case "unsolicited_cancel_after_permission_denial":
		return fmt.Sprintf("provider repeatedly aborted turn after tool permission denial (%d recovery attempts exhausted)", attempts)
	case "unsolicited_cancel_after_tool_failure":
		tools := summarizeToolNames(failedToolNames(pass))
		if tools != "" {
			return fmt.Sprintf("provider repeatedly aborted turn after tool failure (%s; %d recovery attempts exhausted)", tools, attempts)
		}
		return fmt.Sprintf("provider repeatedly aborted turn after tool failure (%d recovery attempts exhausted)", attempts)
	default:
		return fmt.Sprintf("provider aborted turn unexpectedly with stop_reason=cancelled (%d recovery attempts exhausted)", attempts)
	}
}

func (r *Runner) recordTurnContinuation(
	sessionID, runID string,
	attempt, maxAttempts int,
	reason, stopReason string,
	pass acp.TurnPassSummary,
) {
	payload := map[string]any{
		"status":       domain.RunRunning,
		"event":        "auto_continue",
		"attempt":      attempt,
		"max_attempts": maxAttempts,
		"reason":       reason,
		"stop_reason":  stopReason,
	}
	if denied := deniedToolNames(pass); len(denied) > 0 {
		payload["denied_tools"] = denied
	}
	if failed := failedToolNames(pass); len(failed) > 0 {
		payload["failed_tools"] = failed
	}
	raw, err := json.Marshal(payload)
	if err != nil {
		return
	}
	if ev, eErr := r.store.AppendRunEvent(context.Background(), domain.RunEvent{
		RunID:       runID,
		SessionID:   sessionID,
		Kind:        domain.EventStatusChanged,
		PayloadJSON: string(raw),
		CreatedAt:   domain.NowUTC(),
	}); eErr == nil {
		r.bus.PublishRunEvent(ev)
	}
}

func truncateTitle(s string, max int) string {
	s = strings.TrimSpace(strings.ReplaceAll(s, "\n", " "))
	runes := []rune(s)
	if len(runes) <= max {
		return s
	}
	return string(runes[:max])
}
