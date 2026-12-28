package acp

import (
	"context"
	"strings"
	"sync"
	"time"

	acpsdk "github.com/coder/acp-go-sdk"

	"github.com/0xRBell/singularity-mcp/internal/domain"
)

type PermissionDecision struct {
	Approved bool
	OptionID string
	Reason   domain.PermissionResolutionReason
}

// PermissionGate coordinates ask-ui Permission Requests between ACP callbacks and dashboard REST resolutions.
type PermissionGate struct {
	mu      sync.Mutex
	waiters map[string]chan PermissionDecision
	timeout time.Duration
}

func NewPermissionGate(timeout time.Duration) *PermissionGate {
	if timeout <= 0 {
		timeout = 300 * time.Second
	}
	return &PermissionGate{
		waiters: make(map[string]chan PermissionDecision),
		timeout: timeout,
	}
}

func (g *PermissionGate) Timeout() time.Duration {
	return g.timeout
}

func (g *PermissionGate) Register(requestID string) <-chan PermissionDecision {
	ch := make(chan PermissionDecision, 1)
	g.mu.Lock()
	g.waiters[requestID] = ch
	g.mu.Unlock()
	return ch
}

func (g *PermissionGate) Unregister(requestID string) {
	g.mu.Lock()
	delete(g.waiters, requestID)
	g.mu.Unlock()
}

// Resolve delivers a decision to a waiting ask-ui Permission Request. Returns false if no waiter exists.
func (g *PermissionGate) Resolve(requestID string, dec PermissionDecision) bool {
	g.mu.Lock()
	ch, ok := g.waiters[requestID]
	if ok {
		delete(g.waiters, requestID)
	}
	g.mu.Unlock()
	if !ok {
		return false
	}
	ch <- dec
	close(ch)
	return true
}

func (g *PermissionGate) Wait(ctx context.Context, requestID string, ch <-chan PermissionDecision) PermissionDecision {
	defer g.Unregister(requestID)
	timer := time.NewTimer(g.timeout)
	defer timer.Stop()

	select {
	case dec := <-ch:
		return dec
	case <-timer.C:
		return PermissionDecision{
			Approved: false,
			Reason:   domain.ReasonTimeout,
		}
	case <-ctx.Done():
		return PermissionDecision{
			Approved: false,
			Reason:   domain.ReasonCancelled,
		}
	}
}

// ClassifyPermissionKind maps an ACP tool call kind/title to our domain PermissionKind.
func ClassifyPermissionKind(toolKind string, title string) domain.PermissionKind {
	k := strings.ToLower(strings.TrimSpace(toolKind))
	switch k {
	case "read", "search", "fetch", "think":
		return domain.PermRead
	case "edit", "delete", "move":
		return domain.PermWrite
	case "execute":
		return domain.PermShell
	}
	t := strings.ToLower(title)
	switch {
	case strings.Contains(t, "bash") || strings.Contains(t, "shell") || strings.Contains(t, "exec") || strings.Contains(t, "terminal") || strings.Contains(t, "command"):
		return domain.PermShell
	case strings.Contains(t, "write") || strings.Contains(t, "edit") || strings.Contains(t, "delete") || strings.Contains(t, "patch") || strings.Contains(t, "create"):
		return domain.PermWrite
	case strings.Contains(t, "read") || strings.Contains(t, "search") || strings.Contains(t, "grep") || strings.Contains(t, "list") || strings.Contains(t, "glob") || strings.Contains(t, "view"):
		return domain.PermRead
	default:
		return domain.PermOther
	}
}

// EvaluatePolicy checks whether policy resolves a PermissionKind immediately without user interaction.
// Returns (resolved, approved).
func EvaluatePolicy(policy domain.PermissionPolicy, kind domain.PermissionKind) (resolved bool, approved bool) {
	switch policy {
	case domain.PolicyAutoApprove:
		return true, true
	case domain.PolicyReadOnly:
		return true, kind == domain.PermRead
	case domain.PolicyAskUI:
		return false, false
	default:
		return true, false
	}
}

func PickAllowOption(options []acpsdk.PermissionOption) (acpsdk.PermissionOptionId, bool) {
	for _, opt := range options {
		if opt.Kind == acpsdk.PermissionOptionKindAllowOnce {
			return opt.OptionId, true
		}
	}
	for _, opt := range options {
		if opt.Kind == acpsdk.PermissionOptionKindAllowAlways {
			return opt.OptionId, true
		}
	}
	if len(options) > 0 {
		return options[0].OptionId, true
	}
	return "", false
}

func PickRejectOption(options []acpsdk.PermissionOption) (acpsdk.PermissionOptionId, bool) {
	for _, opt := range options {
		if opt.Kind == acpsdk.PermissionOptionKindRejectOnce {
			return opt.OptionId, true
		}
	}
	for _, opt := range options {
		if opt.Kind == acpsdk.PermissionOptionKindRejectAlways {
			return opt.OptionId, true
		}
	}
	return "", false
}
