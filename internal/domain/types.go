package domain

import (
	"errors"
	"fmt"
	"time"

	"github.com/google/uuid"
)

// PermissionPolicy governs how the service responds to a Provider's Permission Requests.
type PermissionPolicy string

const (
	PolicyReadOnly    PermissionPolicy = "read-only"
	PolicyAutoApprove PermissionPolicy = "auto-approve"
	PolicyAskUI       PermissionPolicy = "ask-ui"
)

func (p PermissionPolicy) IsValid() bool {
	switch p {
	case PolicyReadOnly, PolicyAutoApprove, PolicyAskUI:
		return true
	default:
		return false
	}
}

type SessionStatus string

const (
	SessionIdle              SessionStatus = "idle"
	SessionRunning           SessionStatus = "running"
	SessionWaitingPermission SessionStatus = "waiting_permission"
	SessionError             SessionStatus = "error"
)

type RunStatus string

const (
	RunRunning           RunStatus = "running"
	RunWaitingPermission RunStatus = "waiting_permission"
	RunCompleted         RunStatus = "completed"
	RunFailed            RunStatus = "failed"
	RunCancelled         RunStatus = "cancelled"
	RunInterrupted       RunStatus = "interrupted"
)

func (s RunStatus) IsTerminal() bool {
	switch s {
	case RunCompleted, RunFailed, RunCancelled, RunInterrupted:
		return true
	default:
		return false
	}
}

func (s RunStatus) IsActive() bool {
	return s == RunRunning || s == RunWaitingPermission
}

type RunEventKind string

const (
	EventTextChunk           RunEventKind = "text_chunk"
	EventThoughtChunk        RunEventKind = "thought_chunk"
	EventToolCall            RunEventKind = "tool_call"
	EventToolUpdate          RunEventKind = "tool_update"
	EventPlan                RunEventKind = "plan"
	EventPermissionRequested RunEventKind = "permission_requested"
	EventPermissionResolved  RunEventKind = "permission_resolved"
	EventStatusChanged       RunEventKind = "status_changed"
	EventError               RunEventKind = "error"
)

type PermissionKind string

const (
	PermRead  PermissionKind = "read"
	PermWrite PermissionKind = "write"
	PermShell PermissionKind = "shell"
	PermOther PermissionKind = "other"
)

type PermissionStatus string

const (
	PermPending  PermissionStatus = "pending"
	PermApproved PermissionStatus = "approved"
	PermDenied   PermissionStatus = "denied"
)

type PermissionResolutionReason string

const (
	ReasonPolicy          PermissionResolutionReason = "policy"
	ReasonUser            PermissionResolutionReason = "user"
	ReasonTimeout         PermissionResolutionReason = "timeout"
	ReasonCancelled       PermissionResolutionReason = "cancelled"
	ReasonDaemonRestarted PermissionResolutionReason = "daemon_restarted"
)

// DomainError carries a stable machine-readable error code alongside a human message.
type DomainError struct {
	Code    string
	Message string
	Err     error
}

func (e *DomainError) Error() string {
	if e.Err != nil {
		return fmt.Sprintf("%s: %s: %v", e.Code, e.Message, e.Err)
	}
	return fmt.Sprintf("%s: %s", e.Code, e.Message)
}

func (e *DomainError) Unwrap() error {
	return e.Err
}

func (e *DomainError) Is(target error) bool {
	t, ok := target.(*DomainError)
	if !ok {
		return false
	}
	return e.Code == t.Code
}

var (
	ErrSessionBusy         = &DomainError{Code: "session_busy", Message: "session already has an active run"}
	ErrSessionNotResumable = &DomainError{Code: "session_not_resumable", Message: "provider cannot reload cold session"}
	ErrInvalidCwd          = &DomainError{Code: "invalid_cwd", Message: "invalid working directory"}
	ErrPathOutsideCwd      = &DomainError{Code: "path_outside_cwd", Message: "path escapes session working directory"}
	ErrNotFound            = &DomainError{Code: "not_found", Message: "resource not found"}
	ErrAlreadyResolved     = &DomainError{Code: "already_resolved", Message: "permission request already resolved"}
	ErrProviderDisabled    = &DomainError{Code: "provider_disabled", Message: "provider is disabled"}
	ErrProviderNotFound    = &DomainError{Code: "provider_not_found", Message: "provider not found"}
	ErrInvalidPolicy       = &DomainError{Code: "invalid_policy", Message: "invalid permission policy"}
	ErrInvalidInput        = &DomainError{Code: "invalid_input", Message: "invalid input"}
)

func WrapError(sentinel *DomainError, msg string, err error) error {
	return &DomainError{Code: sentinel.Code, Message: msg, Err: err}
}

func ErrorCode(err error) string {
	var de *DomainError
	if errors.As(err, &de) {
		return de.Code
	}
	return "internal_error"
}

func NewID() string {
	id, err := uuid.NewV7()
	if err != nil {
		return uuid.NewString()
	}
	return id.String()
}

func NowUTC() time.Time {
	return time.Now().UTC()
}

type ConfigChoice struct {
	ID          string `json:"id"`
	Name        string `json:"name"`
	Description string `json:"description,omitempty"`
}

// ProviderCatalog holds the live model and reasoning effort options reported by an ACP Provider.
type ProviderCatalog struct {
	ModelConfigID  string         `json:"model_config_id,omitempty"`
	Models         []ConfigChoice `json:"models,omitempty"`
	DefaultModel   string         `json:"default_model,omitempty"`
	EffortConfigID string         `json:"effort_config_id,omitempty"`
	Efforts        []ConfigChoice `json:"efforts,omitempty"`
	DefaultEffort  string         `json:"default_effort,omitempty"`
}

type ProviderConfig struct {
	ID                      string            `yaml:"-" json:"id"`
	Name                    string            `yaml:"name" json:"name"`
	Command                 string            `yaml:"command" json:"command"`
	Args                    []string          `yaml:"args,omitempty" json:"args"`
	Env                     map[string]string `yaml:"env,omitempty" json:"-"`
	Enabled                 bool              `yaml:"enabled" json:"enabled"`
	DefaultPermissionPolicy PermissionPolicy  `yaml:"default_permission_policy" json:"default_permission_policy"`
	DefaultModel            string            `yaml:"default_model,omitempty" json:"default_model,omitempty"`
	DefaultEffort           string            `yaml:"default_effort,omitempty" json:"default_effort,omitempty"`
}

// ProviderSummary is the secret-safe view of a Provider returned over REST and MCP.
type ProviderSummary struct {
	ID                      string           `json:"id"`
	Name                    string           `json:"name"`
	Command                 string           `json:"command,omitempty"`
	Args                    []string         `json:"args,omitempty"`
	EnvKeys                 []string         `json:"env_keys,omitempty"`
	Enabled                 bool             `json:"enabled"`
	Available               bool             `json:"available"`
	DefaultPermissionPolicy PermissionPolicy `json:"default_permission_policy"`
	DefaultModel            string           `json:"default_model,omitempty"`
	DefaultEffort           string           `json:"default_effort,omitempty"`
	Catalog                 *ProviderCatalog `json:"catalog,omitempty"`
}

type Session struct {
	ID               string           `json:"id"`
	ProviderID       string           `json:"provider_id"`
	ACPSessionID     string           `json:"acp_session_id,omitempty"`
	Cwd              string           `json:"cwd"`
	Title            string           `json:"title"`
	Model            string           `json:"model,omitempty"`
	Effort           string           `json:"effort,omitempty"`
	Mode             string           `json:"mode,omitempty"`
	PermissionPolicy PermissionPolicy `json:"permission_policy"`
	HarnessName      string           `json:"harness_name,omitempty"`
	Status           SessionStatus    `json:"status"`
	Checklist        *Checklist       `json:"checklist,omitempty"`
	CreatedAt        time.Time        `json:"created_at"`
	UpdatedAt        time.Time        `json:"updated_at"`
}

type Run struct {
	ID            string     `json:"id"`
	SessionID     string     `json:"session_id"`
	Prompt        string     `json:"prompt"`
	Status        RunStatus  `json:"status"`
	OutputText    string     `json:"output_text"`
	StopReason    string     `json:"stop_reason,omitempty"`
	Error         string     `json:"error,omitempty"`
	ToolCallCount int        `json:"tool_call_count"`
	UsageJSON     string     `json:"usage_json,omitempty"`
	StartedAt     time.Time  `json:"started_at"`
	CompletedAt   *time.Time `json:"completed_at,omitempty"`
}

func (r Run) DurationMS() int64 {
	end := NowUTC()
	if r.CompletedAt != nil {
		end = *r.CompletedAt
	}
	ms := end.Sub(r.StartedAt).Milliseconds()
	if ms < 0 {
		return 0
	}
	return ms
}

type RunEvent struct {
	ID          int64        `json:"id"`
	RunID       string       `json:"run_id"`
	SessionID   string       `json:"session_id"`
	Kind        RunEventKind `json:"kind"`
	PayloadJSON string       `json:"payload_json"`
	CreatedAt   time.Time    `json:"created_at"`
}

type PermissionRequest struct {
	ID               string                     `json:"id"`
	RunID            string                     `json:"run_id"`
	SessionID        string                     `json:"session_id"`
	ToolName         string                     `json:"tool_name"`
	Kind             PermissionKind             `json:"kind"`
	DetailsJSON      string                     `json:"details_json"`
	Status           PermissionStatus           `json:"status"`
	SelectedOptionID string                     `json:"selected_option_id,omitempty"`
	ResolutionReason PermissionResolutionReason `json:"resolution_reason,omitempty"`
	CreatedAt        time.Time                  `json:"created_at"`
	ResolvedAt       *time.Time                 `json:"resolved_at,omitempty"`
}

type SessionFilter struct {
	ProviderID string
	Status     SessionStatus
	Cwd        string
	Limit      int
}
