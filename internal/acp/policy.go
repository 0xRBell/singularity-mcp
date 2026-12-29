package acp

import (
	"context"
	"encoding/json"
	"strings"
	"sync"
	"time"
	"unicode"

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

var (
	shellTokens = map[string]struct{}{
		"bash": {}, "shell": {}, "exec": {}, "execute": {}, "terminal": {},
		"command": {}, "cmd": {}, "sh": {}, "zsh": {}, "powershell": {}, "pwsh": {},
	}
	writeTokens = map[string]struct{}{
		"write": {}, "edit": {}, "delete": {}, "patch": {}, "create": {},
		"remove": {}, "modify": {}, "replace": {}, "append": {}, "mkdir": {},
		"rename": {}, "unlink": {}, "truncate": {}, "chmod": {}, "chown": {},
		"install": {}, "uninstall": {}, "publish": {}, "commit": {}, "deploy": {},
		"migrate": {}, "update": {}, "set": {}, "put": {}, "post": {},
		"move": {}, "mv": {}, "rm": {}, "cp": {}, "del": {}, "drop": {},
		"send": {}, "push": {}, "merge": {}, "apply": {}, "kill": {},
		"cancel": {}, "approve": {}, "reject": {}, "revoke": {}, "grant": {},
		"upsert": {}, "insert": {}, "clear": {}, "reset": {}, "revert": {},
		"checkout": {}, "rebase": {}, "stash": {},
	}
	readTokens = map[string]struct{}{
		"read": {}, "search": {}, "grep": {}, "list": {}, "glob": {}, "view": {},
		"get": {}, "fetch": {}, "find": {}, "query": {}, "describe": {},
		"inspect": {}, "show": {}, "lookup": {}, "stat": {}, "cat": {},
		"head": {}, "tail": {}, "diff": {}, "log": {}, "logs": {},
		"status": {}, "check": {}, "count": {}, "resolve": {}, "ls": {},
		"dir": {}, "tree": {}, "info": {}, "browse": {}, "explore": {},
		"whoami": {}, "pwd": {}, "version": {}, "help": {}, "explain": {},
		"analyze": {}, "audit": {},
	}
)

// tokenizeToolName splits a tool name or title into lowercase identifier tokens across
// non-alphanumeric delimiters and camelCase boundaries (e.g. "X__getPostsByIds" -> ["x","get","posts","by","ids"]).
func tokenizeToolName(s string) []string {
	var tokens []string
	var cur strings.Builder
	flush := func() {
		if cur.Len() > 0 {
			tokens = append(tokens, strings.ToLower(cur.String()))
			cur.Reset()
		}
	}
	runes := []rune(s)
	for i, r := range runes {
		if !unicode.IsLetter(r) && !unicode.IsDigit(r) {
			flush()
			continue
		}
		if cur.Len() > 0 && unicode.IsUpper(r) {
			prev := runes[i-1]
			nextIsLower := i+1 < len(runes) && unicode.IsLower(runes[i+1])
			if unicode.IsLower(prev) || unicode.IsDigit(prev) || (unicode.IsUpper(prev) && nextIsLower) {
				flush()
			}
		}
		cur.WriteRune(r)
	}
	flush()
	return tokens
}

func hasAnyToken(tokens []string, dict map[string]struct{}) bool {
	for _, tok := range tokens {
		if _, ok := dict[tok]; ok {
			return true
		}
	}
	return false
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
	tokens := tokenizeToolName(title)
	switch {
	case strings.Contains(t, "bash") || strings.Contains(t, "shell") || strings.Contains(t, "exec") || strings.Contains(t, "terminal") || strings.Contains(t, "command") || hasAnyToken(tokens, shellTokens):
		return domain.PermShell
	case strings.Contains(t, "write") || strings.Contains(t, "edit") || strings.Contains(t, "delete") || strings.Contains(t, "patch") || strings.Contains(t, "create") || hasAnyToken(tokens, writeTokens):
		return domain.PermWrite
	case strings.Contains(t, "read") || strings.Contains(t, "search") || strings.Contains(t, "grep") || strings.Contains(t, "list") || strings.Contains(t, "glob") || strings.Contains(t, "view") || hasAnyToken(tokens, readTokens):
		return domain.PermRead
	default:
		return domain.PermOther
	}
}

// ClassifyToolCallPermission classifies an ACP ToolCallUpdate using its kind, title, name,
// rawInput tool_name (for MCP wrapper tools), and explicit read-only metadata hints.
func ClassifyToolCallPermission(tc acpsdk.ToolCallUpdate) domain.PermissionKind {
	var toolKind string
	if v, ok := tc.Kind.Value(); ok {
		toolKind = string(v)
	}

	var names []string
	if v, ok := tc.Title.Value(); ok && strings.TrimSpace(v) != "" {
		names = append(names, v)
	}
	if v, ok := tc.Name.Value(); ok && strings.TrimSpace(v) != "" {
		names = append(names, v)
	}
	if raw, ok := tc.RawInput.Value(); ok && len(raw) > 0 {
		var m map[string]any
		if json.Unmarshal(raw, &m) == nil {
			for _, key := range []string{"tool_name", "toolName"} {
				if s, ok := m[key].(string); ok && strings.TrimSpace(s) != "" {
					names = append(names, s)
				}
			}
		}
	}

	kind := ClassifyPermissionKind(toolKind, strings.Join(names, " "))
	if kind != domain.PermOther {
		return kind
	}
	if meta, ok := tc.Meta.Value(); ok && hasReadOnlyMeta(meta) {
		return domain.PermRead
	}
	return domain.PermOther
}

func hasReadOnlyMeta(meta acpsdk.Meta) bool {
	if len(meta) == 0 {
		return false
	}
	for _, key := range []string{"read_only", "readOnly", "readOnlyHint"} {
		if raw, ok := meta[key]; ok {
			var b bool
			if json.Unmarshal(raw, &b) == nil && b {
				return true
			}
		}
	}
	if raw, ok := meta["x.ai/tool"]; ok {
		var xaiTool struct {
			ReadOnly bool `json:"read_only"`
		}
		if json.Unmarshal(raw, &xaiTool) == nil && xaiTool.ReadOnly {
			return true
		}
	}
	return false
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
