package flow

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/pocketcontext-labs/pocketcontext-flow/internal/store"
	"github.com/pocketcontext-labs/pocketcontext-flow/internal/vault"
)

// Clock abstracts time so flowtest can advance durable timers deterministically.
type Clock interface {
	Now() time.Time
}

type realClock struct{}

func (realClock) Now() time.Time { return time.Now().UTC() }

// UIEvent is broadcast over SSE whenever runs, steps, logs, or approvals change.
type UIEvent struct {
	Type  string `json:"type"`
	RunID string `json:"run_id,omitempty"`
	At    string `json:"at"`
}

type engine struct {
	app   *App
	store *store.Store
	vault *vault.Vault
	oauth *vault.OAuthManager
	clock Clock

	mu       sync.Mutex
	draining bool
	paused   bool
	active   sync.WaitGroup
	baseCtx  context.Context
	cancel   context.CancelFunc

	subMu       sync.Mutex
	subs        map[chan UIEvent]struct{}
	inboxPusher *inboxPusher
}

func newEngine(app *App, st *store.Store, v *vault.Vault, om *vault.OAuthManager, clk Clock) *engine {
	if clk == nil {
		clk = realClock{}
	}
	ctx, cancel := context.WithCancel(context.Background())
	return &engine{
		app:     app,
		store:   st,
		vault:   v,
		oauth:   om,
		clock:   clk,
		baseCtx: ctx,
		cancel:  cancel,
		subs:    make(map[chan UIEvent]struct{}),
	}
}

func (e *engine) Subscribe() (chan UIEvent, func()) {
	ch := make(chan UIEvent, 32)
	e.subMu.Lock()
	e.subs[ch] = struct{}{}
	e.subMu.Unlock()
	return ch, func() {
		e.subMu.Lock()
		delete(e.subs, ch)
		e.subMu.Unlock()
	}
}

func (e *engine) broadcast(typ, runID string) {
	ev := UIEvent{Type: typ, RunID: runID, At: e.clock.Now().UTC().Format(time.RFC3339Nano)}
	e.subMu.Lock()
	for ch := range e.subs {
		select {
		case ch <- ev:
		default:
		}
	}
	e.subMu.Unlock()
	if e.inboxPusher != nil {
		switch typ {
		case "approval.created", "approval.resolved", "run.updated", "run.completed":
			e.inboxPusher.Trigger()
		}
	}
}

func (e *engine) setDraining(draining, paused bool) {
	e.mu.Lock()
	e.draining = draining
	e.paused = paused
	e.mu.Unlock()
}

func (e *engine) isClosed() bool {
	e.mu.Lock()
	defer e.mu.Unlock()
	return e.draining || e.paused
}

// Drain stops accepting new work and waits for in-flight steps to finish within ctx.
func (e *engine) Drain(ctx context.Context, keepPaused bool) error {
	e.setDraining(true, keepPaused)
	done := make(chan struct{})
	go func() {
		e.active.Wait()
		close(done)
	}()
	select {
	case <-done:
		return nil
	case <-ctx.Done():
		return ctx.Err()
	}
}

// Resume re-opens execution after a suspend/terminate hook.
func (e *engine) Resume() {
	e.setDraining(false, false)
}

func (e *engine) Close() {
	e.cancel()
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	_ = e.Drain(ctx, true)
}

// StartRun creates a new run in SQLite and launches it asynchronously.
func (e *engine) StartRun(triggerKind, triggerID string, input json.RawMessage) (*store.RunRecord, error) {
	if e.isClosed() {
		return nil, errors.New("workflow engine is draining; retry shortly")
	}
	if len(bytes.TrimSpace(input)) == 0 {
		input = json.RawMessage("{}")
	}
	now := e.clock.Now().UTC()
	ts := now.Format(time.RFC3339Nano)
	run := store.RunRecord{
		ID:            store.NewID("run"),
		WorkflowID:    e.app.Workflow.ID,
		GraphVersion:  e.app.Workflow.GraphVersion(),
		TriggerKind:   triggerKind,
		TriggerID:     triggerID,
		Status:        "queued",
		Input:         input,
		CurrentStepID: e.app.Workflow.EntryStepID,
		CreatedAt:     ts,
		UpdatedAt:     ts,
	}
	if err := e.store.CreateRun(run); err != nil {
		return nil, err
	}
	e.broadcast("run.created", run.ID)
	e.launchRun(run.ID, e.app.Workflow.EntryStepID, input)
	return &run, nil
}

// StartRunSync executes a run synchronously until it completes, fails, pauses, or needs attention.
// Used by flowtest and synchronous triggers.
func (e *engine) StartRunSync(triggerKind, triggerID string, input json.RawMessage) (*store.RunRecord, error) {
	if len(bytes.TrimSpace(input)) == 0 {
		input = json.RawMessage("{}")
	}
	now := e.clock.Now().UTC()
	ts := now.Format(time.RFC3339Nano)
	run := store.RunRecord{
		ID:            store.NewID("run"),
		WorkflowID:    e.app.Workflow.ID,
		GraphVersion:  e.app.Workflow.GraphVersion(),
		TriggerKind:   triggerKind,
		TriggerID:     triggerID,
		Status:        "queued",
		Input:         input,
		CurrentStepID: e.app.Workflow.EntryStepID,
		CreatedAt:     ts,
		UpdatedAt:     ts,
	}
	if err := e.store.CreateRun(run); err != nil {
		return nil, err
	}
	e.executeFrom(run.ID, e.app.Workflow.EntryStepID, input)
	return e.store.GetRun(run.ID)
}

// ReplayFromStep forks an existing run from stepID, copying prior completed step outputs
// so side effects from earlier steps are NOT re-executed.
func (e *engine) ReplayFromStep(parentRunID, stepID string, overrideInput json.RawMessage, syncExec bool) (*store.RunRecord, error) {
	if e.isClosed() {
		return nil, errors.New("workflow engine is draining; retry shortly")
	}
	parent, err := e.store.GetRun(parentRunID)
	if err != nil || parent == nil {
		return nil, fmt.Errorf("run %q not found", parentRunID)
	}
	if e.app.Workflow.Step(stepID) == nil {
		return nil, fmt.Errorf("step %q does not exist in current workflow version", stepID)
	}
	prevSteps, err := e.store.ListStepRuns(parentRunID)
	if err != nil {
		return nil, err
	}

	stepInput := overrideInput
	var copiedSteps []store.StepRunRecord
	for _, sr := range prevSteps {
		if sr.StepID == stepID {
			if len(bytes.TrimSpace(stepInput)) == 0 {
				stepInput = sr.Input
			}
			break
		}
		if sr.Status == "completed" {
			copiedSteps = append(copiedSteps, sr)
		}
	}
	if len(bytes.TrimSpace(stepInput)) == 0 {
		if stepID == e.app.Workflow.EntryStepID {
			stepInput = parent.Input
		} else if len(copiedSteps) > 0 {
			stepInput = copiedSteps[len(copiedSteps)-1].Output
		} else {
			stepInput = json.RawMessage("{}")
		}
	}

	now := e.clock.Now().UTC()
	ts := now.Format(time.RFC3339Nano)
	fork := store.RunRecord{
		ID:             store.NewID("run"),
		WorkflowID:     e.app.Workflow.ID,
		GraphVersion:   e.app.Workflow.GraphVersion(),
		TriggerKind:    "replay",
		TriggerID:      stepID,
		Status:         "queued",
		Input:          parent.Input,
		CurrentStepID:  stepID,
		ParentRunID:    parentRunID,
		ForkedFromStep: stepID,
		CreatedAt:      ts,
		UpdatedAt:      ts,
	}
	if err := e.store.CreateRun(fork); err != nil {
		return nil, err
	}
	for _, sr := range copiedSteps {
		sr.RunID = fork.ID
		_ = e.store.UpsertStepRun(sr)
	}
	e.broadcast("run.created", fork.ID)
	if syncExec {
		e.executeFrom(fork.ID, stepID, stepInput)
		return e.store.GetRun(fork.ID)
	}
	e.launchRun(fork.ID, stepID, stepInput)
	return &fork, nil
}

// ResolveApproval records the owner's decision and wakes the waiting run.
func (e *engine) ResolveApproval(approvalID string, approved bool, comment, actor string, edited json.RawMessage, syncExec bool) (*store.ApprovalRecord, error) {
	ap, err := e.store.GetApproval(approvalID)
	if err != nil || ap == nil {
		return nil, errors.New("approval not found")
	}
	if ap.Status != "pending" {
		return nil, errors.New("approval already decided")
	}
	now := e.clock.Now().UTC()
	dec := ApprovalDecision{
		Approved:  approved,
		Comment:   comment,
		DecidedBy: actor,
		DecidedAt: now,
		Edited:    edited,
	}
	decRaw, err := json.Marshal(dec)
	if err != nil {
		return nil, err
	}
	status := "rejected"
	if approved {
		status = "approved"
	}
	if err := e.store.ResolveApproval(approvalID, status, decRaw, now); err != nil {
		return nil, err
	}
	// Checkpoint decision into substeps so WaitForApproval returns it immediately on resume.
	_ = e.store.PutSubStep(store.SubStepRecord{
		RunID:     ap.RunID,
		StepID:    ap.StepID,
		Key:       "approval:" + ap.Key,
		Status:    "completed",
		Output:    decRaw,
		UpdatedAt: now.Format(time.RFC3339Nano),
	})
	e.broadcast("approval.resolved", ap.RunID)

	if syncExec {
		e.resumeRunAtCurrentStep(ap.RunID, true)
	} else {
		e.resumeRunAtCurrentStep(ap.RunID, false)
	}
	return e.store.GetApproval(approvalID)
}

// ProcessDueTimers wakes any sleeping runs whose timer has elapsed.
// Called by both the local ticker and Drop's /control/cron tick.
func (e *engine) ProcessDueTimers(syncExec bool) int {
	if e.isClosed() {
		return 0
	}
	now := e.clock.Now().UTC()
	timers, err := e.store.ListDueTimers(now)
	if err != nil || len(timers) == 0 {
		return 0
	}
	fired := 0
	for _, t := range timers {
		if err := e.store.CompleteTimer(t.ID); err != nil {
			continue
		}
		_ = e.store.PutSubStep(store.SubStepRecord{
			RunID:     t.RunID,
			StepID:    t.StepID,
			Key:       "sleep:" + t.Key,
			Status:    "completed",
			Output:    json.RawMessage(`{"woke_at":"` + now.Format(time.RFC3339) + `"}`),
			UpdatedAt: now.Format(time.RFC3339Nano),
		})
		fired++
		e.resumeRunAtCurrentStep(t.RunID, syncExec)
	}
	return fired
}

// RecoverOnBoot inspects in-flight/queued/waiting runs after restart or v1->v2 deploy.
// Interrupted SideEffect steps or deleted/incompatible steps are parked in "needs_attention"
// instead of double-executing or crash-looping.
func (e *engine) RecoverOnBoot(syncExec bool) error {
	runs, err := e.store.ListRunsByStatuses("running", "queued", "waiting_timer", "waiting_approval")
	if err != nil {
		return err
	}
	now := e.clock.Now().UTC()
	for _, r := range runs {
		stepID := r.CurrentStepID
		if stepID == "" {
			stepID = e.app.Workflow.EntryStepID
		}
		def := e.app.Workflow.Step(stepID)
		if def == nil {
			msg := fmt.Sprintf("Workflow upgraded: step %q no longer exists in this version (%s). Retry from an earlier step or cancel.", stepID, e.app.Workflow.GraphVersion())
			_ = e.store.UpdateRun(r.ID, "needs_attention", stepID, msg, nil, now, false)
			e.broadcast("run.updated", r.ID)
			continue
		}
		if r.Status == "waiting_timer" || r.Status == "waiting_approval" {
			// Check if step input still decodes cleanly against v2 if version changed?
			// It will be checked on wake; leave waiting runs intact!
			continue
		}
		if r.Status == "running" && def.SideEffect {
			msg := fmt.Sprintf("Interrupted mid-flight during external action %q (%s). Review whether the action completed before retrying.", def.Label, stepID)
			_ = e.store.UpdateRun(r.ID, "needs_attention", stepID, msg, nil, now, false)
			_ = e.store.UpsertStepRun(store.StepRunRecord{
				RunID:      r.ID,
				StepID:     stepID,
				Status:     "needs_attention",
				Attempt:    1,
				Error:      msg,
				StartedAt:  r.UpdatedAt,
				FinishedAt: now.Format(time.RFC3339Nano),
			})
			e.broadcast("run.updated", r.ID)
			continue
		}
		// Safe to resume queued or idempotent interrupted step.
		e.resumeRunAtCurrentStep(r.ID, syncExec)
	}
	// Also fire any timers that became due while VM was asleep or stopped.
	e.ProcessDueTimers(syncExec)
	return nil
}

func (e *engine) resumeRunAtCurrentStep(runID string, syncExec bool) {
	r, err := e.store.GetRun(runID)
	if err != nil || r == nil {
		return
	}
	if r.Status == "completed" || r.Status == "failed" || r.Status == "cancelled" {
		return
	}
	stepID := r.CurrentStepID
	if stepID == "" {
		stepID = e.app.Workflow.EntryStepID
	}
	if e.app.Workflow.Step(stepID) == nil {
		msg := fmt.Sprintf("Workflow upgraded: step %q no longer exists in this version (%s).", stepID, e.app.Workflow.GraphVersion())
		_ = e.store.UpdateRun(r.ID, "needs_attention", stepID, msg, nil, e.clock.Now().UTC(), false)
		e.broadcast("run.updated", r.ID)
		return
	}
	stepInput := r.Input
	if steps, err := e.store.ListStepRuns(runID); err == nil {
		for _, sr := range steps {
			if sr.StepID == stepID && len(sr.Input) > 0 {
				stepInput = sr.Input
				break
			}
		}
	}
	if syncExec {
		e.executeFrom(runID, stepID, stepInput)
	} else {
		e.launchRun(runID, stepID, stepInput)
	}
}

func (e *engine) launchRun(runID, startStepID string, input json.RawMessage) {
	e.active.Add(1)
	go func() {
		defer e.active.Done()
		e.executeFrom(runID, startStepID, input)
	}()
}

func (e *engine) executeFrom(runID, startStepID string, input json.RawMessage) {
	type queuedStep struct {
		stepID string
		input  json.RawMessage
	}
	queue := []queuedStep{{stepID: startStepID, input: input}}
	var lastOutput json.RawMessage

	for len(queue) > 0 {
		item := queue[0]
		queue = queue[1:]

		def := e.app.Workflow.Step(item.stepID)
		if def == nil {
			msg := fmt.Sprintf("step %q not found in workflow version %s", item.stepID, e.app.Workflow.GraphVersion())
			_ = e.store.UpdateRun(runID, "needs_attention", item.stepID, msg, nil, e.clock.Now().UTC(), false)
			e.broadcast("run.updated", runID)
			return
		}

		now := e.clock.Now().UTC()
		_ = e.store.UpdateRun(runID, "running", def.ID, "", nil, now, false)
		e.broadcast("run.updated", runID)

		out, suspend, err := e.runStepWithRetry(runID, def, item.input)
		if suspend != nil {
			waitStatus := "waiting_timer"
			if suspend.Kind == "approval" {
				waitStatus = "waiting_approval"
			}
			_ = e.store.UpsertStepRun(store.StepRunRecord{
				RunID:     runID,
				StepID:    def.ID,
				Status:    waitStatus,
				Attempt:   1,
				Input:     item.input,
				StartedAt: now.Format(time.RFC3339Nano),
			})
			_ = e.store.UpdateRun(runID, waitStatus, def.ID, "", nil, e.clock.Now().UTC(), false)
			e.broadcast("run.updated", runID)
			return
		}
		if err != nil {
			status := "failed"
			if IsSchemaMismatch(err) {
				status = "needs_attention"
			}
			fin := e.clock.Now().UTC()
			_ = e.store.UpsertStepRun(store.StepRunRecord{
				RunID:      runID,
				StepID:     def.ID,
				Status:     status,
				Attempt:    def.MaxAttempts,
				Input:      item.input,
				Error:      err.Error(),
				StartedAt:  now.Format(time.RFC3339Nano),
				FinishedAt: fin.Format(time.RFC3339Nano),
			})
			_ = e.store.UpdateRun(runID, status, def.ID, err.Error(), nil, fin, status == "failed")
			e.broadcast("run.updated", runID)
			return
		}

		lastOutput = out
		fin := e.clock.Now().UTC()
		_ = e.store.UpsertStepRun(store.StepRunRecord{
			RunID:      runID,
			StepID:     def.ID,
			Status:     "completed",
			Attempt:    1,
			Input:      item.input,
			Output:     out,
			StartedAt:  now.Format(time.RFC3339Nano),
			FinishedAt: fin.Format(time.RFC3339Nano),
		})
		e.broadcast("step.completed", runID)

		// Evaluate outgoing edges to enqueue next step(s).
		for _, edge := range e.app.Workflow.OutgoingEdges(def.ID) {
			if edge.HasCond && edge.Condition != nil {
				ok, cerr := edge.Condition(out)
				if cerr != nil {
					_ = e.store.UpdateRun(runID, "needs_attention", def.ID, "edge condition failed: "+cerr.Error(), nil, e.clock.Now().UTC(), false)
					e.broadcast("run.updated", runID)
					return
				}
				if !ok {
					continue
				}
			}
			queue = append(queue, queuedStep{stepID: edge.To, input: out})
		}
	}

	_ = e.store.UpdateRun(runID, "completed", "", "", lastOutput, e.clock.Now().UTC(), true)
	e.broadcast("run.completed", runID)
}

func (e *engine) runStepWithRetry(runID string, def *StepDef, input json.RawMessage) (json.RawMessage, *SuspendReason, error) {
	maxAttempts := def.MaxAttempts
	if maxAttempts < 1 {
		maxAttempts = 1
	}
	backoff := def.InitialBackoff
	if backoff <= 0 {
		backoff = 500 * time.Millisecond
	}
	timeout := def.Timeout
	if timeout <= 0 {
		timeout = 60 * time.Second
	}

	var lastErr error
	for attempt := 1; attempt <= maxAttempts; attempt++ {
		started := e.clock.Now().UTC()
		_ = e.store.UpsertStepRun(store.StepRunRecord{
			RunID:     runID,
			StepID:    def.ID,
			Status:    "running",
			Attempt:   attempt,
			Input:     input,
			StartedAt: started.Format(time.RFC3339Nano),
		})

		sctx, cancel := context.WithTimeout(e.baseCtx, timeout)
		sc := &stepContext{
			Context: sctx,
			eng:     e,
			runID:   runID,
			stepID:  def.ID,
			attempt: attempt,
		}
		out, err := func() (res json.RawMessage, rerr error) {
			defer func() {
				if p := recover(); p != nil {
					rerr = fmt.Errorf("step panicked: %v", p)
				}
			}()
			return def.Handler(sc, input)
		}()
		cancel()

		if err == nil {
			return out, nil, nil
		}
		if sr, ok := IsSuspend(err); ok {
			return nil, sr, nil
		}
		if IsSchemaMismatch(err) {
			return nil, nil, err
		}
		lastErr = err
		sc.Log("error", fmt.Sprintf("attempt %d/%d failed: %v", attempt, maxAttempts, err))
		if attempt < maxAttempts && !e.isClosed() {
			// In real clock mode sleep briefly; in test fake clock mode skip wall-clock stall.
			if _, isReal := e.clock.(realClock); isReal {
				wait := backoff * time.Duration(1<<(attempt-1))
				if wait > 15*time.Second {
					wait = 15 * time.Second
				}
				select {
				case <-time.After(wait):
				case <-e.baseCtx.Done():
					return nil, nil, lastErr
				}
			}
		}
	}
	return nil, nil, lastErr
}

// stepContext implements StepContext for a running step attempt.
type stepContext struct {
	context.Context
	eng     *engine
	runID   string
	stepID  string
	attempt int
}

func (c *stepContext) RunID() string  { return c.runID }
func (c *stepContext) StepID() string { return c.stepID }
func (c *stepContext) Attempt() int   { return c.attempt }
func (c *stepContext) Now() time.Time { return c.eng.clock.Now().UTC() }

func (c *stepContext) IdempotencyKey() string {
	sum := sha256.Sum256([]byte(c.runID + ":" + c.stepID))
	return "flow_" + hex.EncodeToString(sum[:12])
}

func (c *stepContext) Secret(name string) (string, error) {
	return c.eng.vault.GetSecret(name)
}

func (c *stepContext) Setting(name string) (any, error) {
	saved, err := c.eng.store.GetSettings()
	if err != nil {
		return nil, err
	}
	if raw, ok := saved[name]; ok {
		var val any
		if err := json.Unmarshal(raw, &val); err == nil {
			return val, nil
		}
	}
	for _, spec := range c.eng.app.Settings {
		if spec.Name == name {
			return spec.Default, nil
		}
	}
	return nil, fmt.Errorf("unknown setting %q", name)
}

func (c *stepContext) SettingString(name string) string {
	v, err := c.Setting(name)
	if err != nil || v == nil {
		return ""
	}
	return fmt.Sprintf("%v", v)
}

func (c *stepContext) SettingInt(name string) int {
	v, err := c.Setting(name)
	if err != nil || v == nil {
		return 0
	}
	switch n := v.(type) {
	case float64:
		return int(n)
	case int:
		return n
	case int64:
		return int(n)
	case string:
		i, _ := strconv.Atoi(n)
		return i
	default:
		return 0
	}
}

func (c *stepContext) SettingFloat(name string) float64 {
	v, err := c.Setting(name)
	if err != nil || v == nil {
		return 0
	}
	switch n := v.(type) {
	case float64:
		return n
	case int:
		return float64(n)
	case string:
		f, _ := strconv.ParseFloat(n, 64)
		return f
	default:
		return 0
	}
}

func (c *stepContext) SettingBool(name string) bool {
	v, err := c.Setting(name)
	if err != nil || v == nil {
		return false
	}
	switch b := v.(type) {
	case bool:
		return b
	case string:
		return strings.EqualFold(b, "true") || b == "1"
	default:
		return false
	}
}

func (c *stepContext) HTTPClient() *http.Client {
	return &http.Client{
		Timeout:   25 * time.Second,
		Transport: &loggingTransport{sc: c, base: http.DefaultTransport},
	}
}

type loggingTransport struct {
	sc   *stepContext
	base http.RoundTripper
}

func (t *loggingTransport) RoundTrip(req *http.Request) (*http.Response, error) {
	start := time.Now()
	res, err := t.base.RoundTrip(req)
	dur := time.Since(start).Milliseconds()
	// Log method + host + path only (never headers or query strings that may carry secrets).
	target := req.URL.Scheme + "://" + req.URL.Host + req.URL.Path
	if err != nil {
		t.sc.Log("warn", fmt.Sprintf("HTTP %s %s failed (%dms): %v", req.Method, target, dur, err))
		return nil, err
	}
	t.sc.Log("info", fmt.Sprintf("HTTP %s %s -> %d (%dms)", req.Method, target, res.StatusCode, dur))
	return res, nil
}

func (c *stepContext) OAuthClient(providerID string) (*http.Client, error) {
	return c.eng.oauth.Client(providerID)
}

func (c *stepContext) Sleep(key string, d time.Duration) error {
	ssKey := "sleep:" + key
	if existing, err := c.eng.store.GetSubStep(c.runID, c.stepID, ssKey); err == nil && existing != nil && existing.Status == "completed" {
		return nil
	}
	now := c.Now()
	wakeAt := now.Add(d)
	tid := store.NewID("tmr")
	if err := c.eng.store.CreateTimer(store.TimerRecord{
		ID:        tid,
		RunID:     c.runID,
		StepID:    c.stepID,
		Key:       key,
		WakeAt:    wakeAt.Format(time.RFC3339Nano),
		Status:    "pending",
		CreatedAt: now.Format(time.RFC3339Nano),
	}); err != nil {
		return err
	}
	c.Log("info", fmt.Sprintf("Waiting %s (until %s)", d, wakeAt.Format(time.RFC3339)))
	return &SuspendReason{Kind: "timer", Key: key, WakeAt: wakeAt}
}

func (c *stepContext) WaitForApproval(key string, req ApprovalRequest) (ApprovalDecision, error) {
	ssKey := "approval:" + key
	if existing, err := c.eng.store.GetSubStep(c.runID, c.stepID, ssKey); err == nil && existing != nil && existing.Status == "completed" {
		var dec ApprovalDecision
		if err := json.Unmarshal(existing.Output, &dec); err == nil {
			return dec, nil
		}
	}
	now := c.Now()
	aid := store.NewID("apr")
	var sumRaw json.RawMessage
	if req.Summary != nil {
		sumRaw, _ = json.Marshal(req.Summary)
	}
	approveText := req.ApproveText
	if approveText == "" {
		approveText = "Approve"
	}
	rejectText := req.RejectText
	if rejectText == "" {
		rejectText = "Reject"
	}
	if err := c.eng.store.CreateApproval(store.ApprovalRecord{
		ID:          aid,
		RunID:       c.runID,
		StepID:      c.stepID,
		Key:         key,
		Title:       req.Title,
		Description: req.Description,
		Summary:     sumRaw,
		ApproveText: approveText,
		RejectText:  rejectText,
		Status:      "pending",
		CreatedAt:   now.Format(time.RFC3339Nano),
	}); err != nil {
		return ApprovalDecision{}, err
	}
	c.Log("info", fmt.Sprintf("Waiting for approval: %s", req.Title))
	c.eng.broadcast("approval.created", c.runID)
	return ApprovalDecision{}, &SuspendReason{Kind: "approval", Key: key, ApprovalID: aid}
}

func (c *stepContext) RunSubStep(key string, fn func() (json.RawMessage, error)) (json.RawMessage, error) {
	ssKey := "substep:" + key
	if existing, err := c.eng.store.GetSubStep(c.runID, c.stepID, ssKey); err == nil && existing != nil && existing.Status == "completed" {
		return existing.Output, nil
	}
	out, err := fn()
	if err != nil {
		return nil, err
	}
	if len(out) == 0 {
		out = json.RawMessage("null")
	}
	if err := c.eng.store.PutSubStep(store.SubStepRecord{
		RunID:     c.runID,
		StepID:    c.stepID,
		Key:       ssKey,
		Status:    "completed",
		Output:    out,
		UpdatedAt: c.Now().Format(time.RFC3339Nano),
	}); err != nil {
		return nil, err
	}
	c.Log("info", fmt.Sprintf("Completed sub-step %q", key))
	return out, nil
}

func (c *stepContext) BlobPut(contentType string, data []byte) (string, error) {
	return c.eng.store.PutBlob(contentType, data)
}

func (c *stepContext) BlobGet(ref string) ([]byte, string, error) {
	return c.eng.store.GetBlob(ref)
}

func (c *stepContext) Log(level, message string, fields ...any) {
	var raw json.RawMessage
	if len(fields) > 0 {
		m := make(map[string]any)
		for i := 0; i+1 < len(fields); i += 2 {
			k := fmt.Sprintf("%v", fields[i])
			m[k] = fields[i+1]
		}
		if len(m) > 0 {
			raw, _ = json.Marshal(m)
		}
	}
	_ = c.eng.store.AppendLog(c.runID, c.stepID, level, message, raw, c.Now())
}

// RedactSensitive ensures no configured secret value appears in an exported error bundle.
func (e *engine) RedactText(input string) string {
	rows, err := e.store.ListSecrets()
	if err != nil {
		return input
	}
	out := input
	for _, r := range rows {
		val, err := e.vault.GetSecret(r.Name)
		if err == nil && len(val) >= 4 {
			out = strings.ReplaceAll(out, val, "[REDACTED:"+r.Name+"]")
		}
	}
	return out
}

// Helper to drain body safely
func readBoundedBody(r io.Reader, limit int64) ([]byte, error) {
	b, err := io.ReadAll(io.LimitReader(r, limit+1))
	if err != nil {
		return nil, err
	}
	if int64(len(b)) > limit {
		return nil, errors.New("request body too large")
	}
	return b, nil
}
