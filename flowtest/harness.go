package flowtest

import (
	"bytes"
	"crypto/hmac"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"sync"
	"testing"
	"time"

	"github.com/pocketcontext-labs/pocketcontext-flow/flow"
	"github.com/pocketcontext-labs/pocketcontext-flow/internal/store"
)

// FakeClock allows tests to advance durable timers instantaneously.
type FakeClock struct {
	mu  sync.Mutex
	now time.Time
}

func NewFakeClock(start time.Time) *FakeClock {
	return &FakeClock{now: start.UTC()}
}

func (c *FakeClock) Now() time.Time {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.now
}

func (c *FakeClock) Advance(d time.Duration) {
	c.mu.Lock()
	c.now = c.now.Add(d)
	c.mu.Unlock()
}

// Harness runs a real Flow app against a temporary SQLite directory with deterministic timing.
type Harness struct {
	T         *testing.T
	DataDir   string
	Clock     *FakeClock
	HookToken string
	Runtime   *flow.TestRuntime
}

// New boots a Flow app in local test mode backed by t.TempDir().
func New(t *testing.T, app *flow.App) *Harness {
	t.Helper()
	return newHarness(t, app, t.TempDir(), true, "owner@example.com", "http://127.0.0.1:8080")
}

// NewDropMode boots a Flow app with Drop owner authentication enabled.
func NewDropMode(t *testing.T, app *flow.App, ownerEmail, hostname string) *Harness {
	t.Helper()
	return newHarness(t, app, t.TempDir(), false, ownerEmail, "https://"+hostname)
}

func newHarness(t *testing.T, app *flow.App, dir string, local bool, ownerEmail, origin string) *Harness {
	t.Helper()
	clk := NewFakeClock(time.Date(2026, 12, 5, 12, 0, 0, 0, time.UTC))
	hookToken := "test-hook-token-1234567890"
	rt, err := flow.NewTestRuntime(app, dir, clk, local, ownerEmail, origin, hookToken)
	if err != nil {
		t.Fatalf("flowtest.New: %v", err)
	}
	h := &Harness{
		T:         t,
		DataDir:   dir,
		Clock:     clk,
		HookToken: hookToken,
		Runtime:   rt,
	}
	t.Cleanup(func() { _ = h.Runtime.Close() })
	return h
}

func (h *Harness) SetSecret(name, value string) {
	h.T.Helper()
	if err := h.Runtime.SetSecret(name, value); err != nil {
		h.T.Fatalf("SetSecret(%s): %v", name, err)
	}
}

func (h *Harness) SetSetting(name string, value any) {
	h.T.Helper()
	if err := h.Runtime.SetSetting(name, value); err != nil {
		h.T.Fatalf("SetSetting(%s): %v", name, err)
	}
}

func (h *Harness) Run(input any) *store.RunRecord {
	h.T.Helper()
	run, err := h.Runtime.RunSync("manual", "test", input)
	if err != nil {
		h.T.Fatalf("Run: %v", err)
	}
	return run
}

func (h *Harness) Replay(runID, stepID string, override any) *store.RunRecord {
	h.T.Helper()
	run, err := h.Runtime.ReplaySync(runID, stepID, override)
	if err != nil {
		h.T.Fatalf("Replay(%s, %s): %v", runID, stepID, err)
	}
	return run
}

func (h *Harness) Advance(d time.Duration) int {
	h.T.Helper()
	h.Clock.Advance(d)
	return h.Runtime.FireDueTimersSync()
}

func (h *Harness) PendingApprovals() []store.ApprovalRecord {
	h.T.Helper()
	list, err := h.Runtime.Store.ListApprovals("pending")
	if err != nil {
		h.T.Fatalf("ListApprovals: %v", err)
	}
	return list
}

func (h *Harness) Approve(approvalID, comment string) {
	h.T.Helper()
	if _, err := h.Runtime.ResolveApprovalSync(approvalID, true, comment); err != nil {
		h.T.Fatalf("Approve: %v", err)
	}
}

func (h *Harness) Reject(approvalID, comment string) {
	h.T.Helper()
	if _, err := h.Runtime.ResolveApprovalSync(approvalID, false, comment); err != nil {
		h.T.Fatalf("Reject: %v", err)
	}
}

func (h *Harness) GetRun(runID string) *store.RunRecord {
	h.T.Helper()
	r, err := h.Runtime.Store.GetRun(runID)
	if err != nil || r == nil {
		h.T.Fatalf("GetRun(%s): %v", runID, err)
	}
	return r
}

func (h *Harness) Steps(runID string) []store.StepRunRecord {
	h.T.Helper()
	steps, err := h.Runtime.Store.ListStepRuns(runID)
	if err != nil {
		h.T.Fatalf("ListStepRuns: %v", err)
	}
	return steps
}

// RestartWithApp closes v1 and boots v2 over the exact same SQLite directory,
// running boot recovery to verify v1->v2 upgrade safety.
func (h *Harness) RestartWithApp(v2 *flow.App) {
	h.T.Helper()
	if err := h.Runtime.Close(); err != nil {
		h.T.Fatalf("close v1: %v", err)
	}
	rt, err := flow.NewTestRuntime(v2, h.DataDir, h.Clock, true, "owner@example.com", "http://127.0.0.1:8080", h.HookToken)
	if err != nil {
		h.T.Fatalf("boot v2: %v", err)
	}
	h.Runtime = rt
	if err := h.Runtime.RecoverSync(); err != nil {
		h.T.Fatalf("RecoverSync v2: %v", err)
	}
}

// PostSignedWebhook sends an HMAC-SHA256 signed POST to /hooks/<path>.
func (h *Harness) PostSignedWebhook(path, header, prefix, secret string, payload any) *httptest.ResponseRecorder {
	h.T.Helper()
	body, _ := json.Marshal(payload)
	req := httptest.NewRequest(http.MethodPost, "/hooks/"+path, bytes.NewReader(body))
	req.Header.Set("Content-Type", "application/json")
	if secret != "" {
		mac := hmac.New(sha256.New, []byte(secret))
		mac.Write(body)
		req.Header.Set(header, prefix+hex.EncodeToString(mac.Sum(nil)))
	}
	rr := httptest.NewRecorder()
	h.Runtime.HTTPHandler.ServeHTTP(rr, req)
	return rr
}

// CallHook invokes Drop's private hook/control listener with valid Bearer auth.
func (h *Harness) CallHook(method, path string, body io.Reader, headers map[string]string) *httptest.ResponseRecorder {
	h.T.Helper()
	req := httptest.NewRequest(method, path, body)
	req.Header.Set("Authorization", "Bearer "+h.HookToken)
	for k, v := range headers {
		req.Header.Set(k, v)
	}
	rr := httptest.NewRecorder()
	h.Runtime.HookHandler.ServeHTTP(rr, req)
	return rr
}
