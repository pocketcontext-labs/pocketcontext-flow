package flow

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"time"
)

// ApprovalRequest describes a Human-in-the-Loop approval prompt rendered
// directly in the Flow Activity UI.
type ApprovalRequest struct {
	Title       string `json:"title"`
	Description string `json:"description,omitempty"`
	Summary     any    `json:"summary,omitempty"`
	ApproveText string `json:"approve_text,omitempty"`
	RejectText  string `json:"reject_text,omitempty"`
}

// ApprovalDecision is returned by WaitForApproval once the owner acts in the UI.
type ApprovalDecision struct {
	Approved  bool            `json:"approved"`
	Comment   string          `json:"comment,omitempty"`
	DecidedBy string          `json:"decided_by,omitempty"`
	DecidedAt time.Time       `json:"decided_at"`
	Edited    json.RawMessage `json:"edited,omitempty"`
}

// SuspendReason distinguishes durable pauses from step failures.
type SuspendReason struct {
	Kind       string // "timer" or "approval"
	Key        string
	WakeAt     time.Time
	ApprovalID string
}

func (s *SuspendReason) Error() string {
	return fmt.Sprintf("flow step suspended (%s:%s)", s.Kind, s.Key)
}

// IsSuspend extracts a SuspendReason if the step paused for a durable timer or approval.
func IsSuspend(err error) (*SuspendReason, bool) {
	var sr *SuspendReason
	if errors.As(err, &sr) {
		return sr, true
	}
	return nil, false
}

// StepContext provides durable workflow primitives inside a step handler.
type StepContext interface {
	context.Context

	RunID() string
	StepID() string
	Attempt() int
	Now() time.Time

	// IdempotencyKey returns a deterministic key for external mutating API calls
	// derived from (runID, stepID, attemptGroup).
	IdempotencyKey() string

	// Secret reads a decrypted secret configured in the app's Setup UI.
	Secret(name string) (string, error)

	// Setting reads a live editable setting (or its compile-time default).
	Setting(name string) (any, error)
	SettingString(name string) string
	SettingInt(name string) int
	SettingFloat(name string) float64
	SettingBool(name string) bool

	// HTTPClient returns a timeout-safe HTTP client that logs sanitized request
	// summaries into the step's activity timeline.
	HTTPClient() *http.Client

	// OAuthClient returns an HTTP client automatically attaching and refreshing
	// tokens for the declared OAuth2 provider (with single-flight refresh lock).
	OAuthClient(providerID string) (*http.Client, error)

	// Sleep durably pauses the step until the duration elapses (survives VM sleep and restarts).
	Sleep(key string, d time.Duration) error

	// WaitForApproval durably pauses the step until the owner approves or rejects in the UI.
	WaitForApproval(key string, req ApprovalRequest) (ApprovalDecision, error)

	// RunSubStep checkpoints an arbitrary JSON-serializable sub-step so retries
	// and resumes after Sleep/WaitForApproval skip already-completed work.
	RunSubStep(key string, fn func() (json.RawMessage, error)) (json.RawMessage, error)

	// BlobPut stores large binary/text payloads outside SQLite and returns a blob ref.
	BlobPut(contentType string, data []byte) (string, error)

	// BlobGet reads back a previously stored blob by ref.
	BlobGet(ref string) ([]byte, string, error)

	// Log writes a structured log entry visible in the Activity UI for this step.
	Log(level, message string, fields ...any)
}

// SubStep is a typed generic helper over StepContext.RunSubStep.
func SubStep[T any](ctx StepContext, key string, fn func() (T, error)) (T, error) {
	var zero T
	raw, err := ctx.RunSubStep(key, func() (json.RawMessage, error) {
		out, err := fn()
		if err != nil {
			return nil, err
		}
		b, err := json.Marshal(out)
		if err != nil {
			return nil, fmt.Errorf("marshal substep %q: %w", key, err)
		}
		return b, nil
	})
	if err != nil {
		return zero, err
	}
	var res T
	if err := json.Unmarshal(raw, &res); err != nil {
		return zero, fmt.Errorf("unmarshal substep %q: %w", key, err)
	}
	return res, nil
}
