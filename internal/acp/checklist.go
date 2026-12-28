package acp

import (
	"encoding/json"
	"regexp"
	"strings"

	acpsdk "github.com/coder/acp-go-sdk"

	"github.com/0xRBell/singularity-mcp/internal/domain"
)

var (
	mcpToolPrefixRe = regexp.MustCompile(`^mcp__[^_]+__`)
	toolSepRe       = regexp.MustCompile(`[\s-]+`)
)

var checklistToolNames = map[string]struct{}{
	"todowrite":    {},
	"todo_write":   {},
	"update_plan":  {},
	"update_steps": {},
}

var checklistInputArrayKeys = []string{
	"todos",
	"plan",
	"steps",
	"items",
	"entries",
}

// IsChecklistToolName returns true when rawName matches a recognized agent checklist tool.
func IsChecklistToolName(rawName string) bool {
	if rawName == "" {
		return false
	}
	norm := strings.ToLower(strings.TrimSpace(rawName))
	norm = mcpToolPrefixRe.ReplaceAllString(norm, "")
	norm = toolSepRe.ReplaceAllString(norm, "_")
	_, ok := checklistToolNames[norm]
	return ok
}

// NormalizeChecklistStatus maps provider-specific status aliases to the canonical 5-value status.
func NormalizeChecklistStatus(raw string) domain.ChecklistItemStatus {
	switch strings.ToLower(strings.TrimSpace(raw)) {
	case "in_progress", "in-progress", "inprogress", "running", "active":
		return domain.ChecklistInProgress
	case "completed", "complete", "done":
		return domain.ChecklistCompleted
	case "skipped", "skip", "cancelled", "canceled":
		return domain.ChecklistSkipped
	case "failed", "fail", "error":
		return domain.ChecklistFailed
	default:
		return domain.ChecklistPending
	}
}

// NormalizePlanEntries normalizes native ACP PlanEntry slices into ChecklistItems.
// Returns (empty, true) for an explicit empty slice, and (nil, false) when invalid or all-blank.
func NormalizePlanEntries(entries []acpsdk.PlanEntry) ([]domain.ChecklistItem, bool) {
	if entries == nil {
		return nil, false
	}
	if len(entries) == 0 {
		return []domain.ChecklistItem{}, true
	}
	items := make([]domain.ChecklistItem, 0, len(entries))
	for _, entry := range entries {
		title := strings.TrimSpace(entry.Content)
		if title == "" {
			continue
		}
		items = append(items, domain.ChecklistItem{
			Title:  title,
			Status: NormalizeChecklistStatus(string(entry.Status)),
		})
	}
	if len(items) == 0 {
		return nil, false
	}
	return items, true
}

func normalizeRawPlanEntries(entries []any) ([]domain.ChecklistItem, bool) {
	if entries == nil {
		return nil, false
	}
	if len(entries) == 0 {
		return []domain.ChecklistItem{}, true
	}
	items := make([]domain.ChecklistItem, 0, len(entries))
	for _, raw := range entries {
		rec, ok := raw.(map[string]any)
		if !ok {
			continue
		}
		var title string
		for _, key := range []string{"content", "title", "step"} {
			if v, ok := rec[key].(string); ok {
				if trimmed := strings.TrimSpace(v); trimmed != "" {
					title = trimmed
					break
				}
			}
		}
		if title == "" {
			continue
		}
		statusStr, _ := rec["status"].(string)
		items = append(items, domain.ChecklistItem{
			Title:  title,
			Status: NormalizeChecklistStatus(statusStr),
		})
	}
	if len(items) == 0 {
		return nil, false
	}
	return items, true
}

// ExtractChecklistStepsFromToolInput extracts and normalizes ChecklistItems from a raw tool input
// (JSON object or JSON-stringified object). Returns (nil, false) if unparseable or invalid.
func ExtractChecklistStepsFromToolInput(rawInput json.RawMessage) ([]domain.ChecklistItem, bool) {
	if len(rawInput) == 0 {
		return nil, false
	}
	var parsed any
	if err := json.Unmarshal(rawInput, &parsed); err != nil {
		return nil, false
	}
	if s, ok := parsed.(string); ok {
		var inner any
		if err := json.Unmarshal([]byte(s), &inner); err != nil {
			return nil, false
		}
		parsed = inner
	}
	rec, ok := parsed.(map[string]any)
	if !ok {
		return nil, false
	}
	for _, key := range checklistInputArrayKeys {
		if arr, ok := rec[key].([]any); ok {
			return normalizeRawPlanEntries(arr)
		}
	}
	return nil, false
}
