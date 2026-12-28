package domain

import "time"

type ChecklistItemStatus string

const (
	ChecklistPending    ChecklistItemStatus = "pending"
	ChecklistInProgress ChecklistItemStatus = "in_progress"
	ChecklistCompleted  ChecklistItemStatus = "completed"
	ChecklistSkipped    ChecklistItemStatus = "skipped"
	ChecklistFailed     ChecklistItemStatus = "failed"
)

type ChecklistItem struct {
	Title  string              `json:"title"`
	Status ChecklistItemStatus `json:"status"`
}

// Checklist is a live, Provider-maintained list of work steps scoped to a Session.
type Checklist struct {
	Items     []ChecklistItem `json:"items"`
	RunID     string          `json:"run_id,omitempty"`
	UpdatedAt time.Time       `json:"updated_at"`
}

func IsChecklistItemResolved(status ChecklistItemStatus) bool {
	return status == ChecklistCompleted || status == ChecklistSkipped
}

func IsChecklistResolved(c *Checklist) bool {
	if c == nil || len(c.Items) == 0 {
		return false
	}
	for _, item := range c.Items {
		if !IsChecklistItemResolved(item.Status) {
			return false
		}
	}
	return true
}

// FinalizeChecklistInFlight transitions any in_progress items to terminal (pending or failed).
// Returns (updated, true) if any item changed, or (nil, false) if unchanged.
func FinalizeChecklistInFlight(c *Checklist, terminal ChecklistItemStatus, now time.Time) (*Checklist, bool) {
	if c == nil || len(c.Items) == 0 {
		return nil, false
	}
	changed := false
	nextItems := make([]ChecklistItem, len(c.Items))
	for i, item := range c.Items {
		if item.Status == ChecklistInProgress {
			item.Status = terminal
			changed = true
		}
		nextItems[i] = item
	}
	if !changed {
		return nil, false
	}
	return &Checklist{
		Items:     nextItems,
		RunID:     c.RunID,
		UpdatedAt: now,
	}, true
}

func ChecklistItemsEqual(a, b []ChecklistItem) bool {
	if len(a) != len(b) {
		return false
	}
	for i := range a {
		if a[i].Title != b[i].Title || a[i].Status != b[i].Status {
			return false
		}
	}
	return true
}
