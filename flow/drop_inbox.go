package flow

import (
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/url"
	"sort"
	"strings"
	"time"
	"unicode/utf8"
)

const (
	inboxSchema           = "drop.inbox/v1"
	inboxMaxItems         = 50
	inboxMaxFailedRuns    = 10
	inboxMaxFailedAge     = 7 * 24 * time.Hour
	inboxMaxSnapshotBytes = 128 << 10
	inboxMaxActionBytes   = 32 << 10
	inboxMaxTitleBytes    = 200
	inboxMaxDescBytes     = 500
	inboxMaxErrBytes      = 1000
	inboxMaxStepLabel     = 120
	inboxMaxSummaryBytes  = 4 << 10
	inboxMaxCommentBytes  = 2000
)

type inboxCounts struct {
	Approvals      int `json:"approvals"`
	NeedsAttention int `json:"needs_attention"`
	Failed         int `json:"failed"`
	Total          int `json:"total"`
}

type inboxItem struct {
	ItemID       string          `json:"item_id"`
	Kind         string          `json:"kind"`
	Status       string          `json:"status"`
	Title        string          `json:"title"`
	Description  string          `json:"description,omitempty"`
	RunID        string          `json:"run_id,omitempty"`
	StepID       string          `json:"step_id,omitempty"`
	StepLabel    string          `json:"step_label,omitempty"`
	CreatedAt    string          `json:"created_at"`
	UpdatedAt    string          `json:"updated_at"`
	Summary      json.RawMessage `json:"summary,omitempty"`
	ApproveText  string          `json:"approve_text,omitempty"`
	RejectText   string          `json:"reject_text,omitempty"`
	ErrorMessage string          `json:"error_message,omitempty"`
	DeepLinkPath string          `json:"deep_link_path"`
	Actions      []string        `json:"actions"`
}

type inboxSnapshot struct {
	Schema      string      `json:"schema"`
	App         string      `json:"app"`
	AppName     string      `json:"app_name"`
	GeneratedAt string      `json:"generated_at"`
	Revision    string      `json:"revision"`
	Counts      inboxCounts `json:"counts"`
	Items       []inboxItem `json:"items"`
}

type inboxActionRequest struct {
	ItemID         string `json:"item_id"`
	Kind           string `json:"kind"`
	Action         string `json:"action"`
	Comment        string `json:"comment,omitempty"`
	ActorEmail     string `json:"actor_email,omitempty"`
	IdempotencyKey string `json:"idempotency_key,omitempty"`
}

func (h *dropHookHandler) handleInboxGet(w http.ResponseWriter, _ *http.Request) {
	snap, err := h.buildInboxSnapshot()
	if err != nil {
		writeError(w, http.StatusInternalServerError, "failed to build inbox snapshot")
		return
	}
	writeJSON(w, http.StatusOK, snap)
}

func (h *dropHookHandler) handleInboxAction(w http.ResponseWriter, r *http.Request) {
	body, err := readBoundedBody(r.Body, inboxMaxActionBytes)
	if err != nil {
		writeError(w, http.StatusRequestEntityTooLarge, err.Error())
		return
	}
	var req inboxActionRequest
	dec := json.NewDecoder(bytes.NewReader(body))
	dec.DisallowUnknownFields()
	if err := dec.Decode(&req); err != nil {
		writeError(w, http.StatusBadRequest, "invalid inbox action payload")
		return
	}
	req.ItemID = strings.TrimSpace(req.ItemID)
	req.Kind = strings.TrimSpace(req.Kind)
	req.Action = strings.TrimSpace(req.Action)
	req.Comment = boundUTF8(strings.TrimSpace(req.Comment), inboxMaxCommentBytes)
	req.ActorEmail = strings.TrimSpace(req.ActorEmail)
	req.IdempotencyKey = strings.TrimSpace(req.IdempotencyKey)

	if req.ItemID == "" || req.Kind == "" || req.Action == "" {
		writeError(w, http.StatusBadRequest, "item_id, kind, and action are required")
		return
	}
	if req.ActorEmail == "" {
		req.ActorEmail = "drop-inbox"
	}

	var actionResult map[string]any
	switch req.Kind {
	case "approval":
		if req.Action != "approve" && req.Action != "reject" {
			writeError(w, http.StatusBadRequest, "approval action must be approve or reject")
			return
		}
		ap, err := h.eng.store.GetApproval(req.ItemID)
		if err != nil {
			writeError(w, http.StatusInternalServerError, "failed to load approval")
			return
		}
		if ap == nil {
			writeError(w, http.StatusNotFound, "approval not found")
			return
		}
		approved := req.Action == "approve"
		wantStatus := "rejected"
		if approved {
			wantStatus = "approved"
		}
		if ap.Status != "pending" {
			if ap.Status == wantStatus {
				actionResult = map[string]any{
					"approval_id": ap.ID,
					"run_id":      ap.RunID,
					"status":      ap.Status,
					"idempotent":  true,
				}
			} else {
				writeError(w, http.StatusConflict, fmt.Sprintf("approval already decided as %s", ap.Status))
				return
			}
		} else {
			updated, err := h.eng.ResolveApproval(ap.ID, approved, req.Comment, req.ActorEmail, nil, false)
			if err != nil {
				writeError(w, http.StatusConflict, err.Error())
				return
			}
			actionResult = map[string]any{
				"approval_id": updated.ID,
				"run_id":      updated.RunID,
				"status":      updated.Status,
				"decided_at":  updated.DecidedAt,
			}
		}

	case "needs_attention", "failed_run":
		if req.Action != "replay" && req.Action != "cancel" {
			writeError(w, http.StatusBadRequest, "run action must be replay or cancel")
			return
		}
		if req.Kind == "failed_run" && req.Action == "cancel" {
			writeError(w, http.StatusBadRequest, "cancel is only supported for needs_attention runs")
			return
		}
		run, err := h.eng.store.GetRun(req.ItemID)
		if err != nil {
			writeError(w, http.StatusInternalServerError, "failed to load run")
			return
		}
		if run == nil {
			writeError(w, http.StatusNotFound, "run not found")
			return
		}
		if req.Action == "replay" {
			// Idempotency guard so retried replay requests never fork duplicate runs.
			if req.IdempotencyKey != "" {
				if prevFork, _ := h.eng.store.GetMeta("inbox_replay:" + req.IdempotencyKey); prevFork != "" {
					actionResult = map[string]any{
						"run_id":        run.ID,
						"forked_run_id": prevFork,
						"status":        "replayed",
						"idempotent":    true,
					}
					break
				}
			}
			stepID := run.CurrentStepID
			if stepID == "" || h.app.Workflow.Step(stepID) == nil {
				stepID = h.app.Workflow.EntryStepID
			}
			fork, err := h.eng.ReplayFromStep(run.ID, stepID, nil, false)
			if err != nil {
				writeError(w, http.StatusConflict, err.Error())
				return
			}
			if req.IdempotencyKey != "" {
				_ = h.eng.store.SetMeta("inbox_replay:"+req.IdempotencyKey, fork.ID)
			}
			actionResult = map[string]any{
				"run_id":           run.ID,
				"forked_run_id":    fork.ID,
				"forked_from_step": stepID,
				"status":           "replayed",
			}
		} else {
			if run.Status == "cancelled" {
				actionResult = map[string]any{
					"run_id":     run.ID,
					"status":     "cancelled",
					"idempotent": true,
				}
				break
			}
			if run.Status != "needs_attention" {
				writeError(w, http.StatusConflict, fmt.Sprintf("run cannot be cancelled from status %s", run.Status))
				return
			}
			reason := "cancelled via Drop Inbox"
			if req.Comment != "" {
				reason = reason + ": " + req.Comment
			}
			if err := h.eng.store.UpdateRun(run.ID, "cancelled", run.CurrentStepID, reason, nil, h.eng.clock.Now(), true); err != nil {
				writeError(w, http.StatusInternalServerError, "failed to cancel run")
				return
			}
			h.eng.broadcast("run.updated", run.ID)
			actionResult = map[string]any{
				"run_id": run.ID,
				"status": "cancelled",
			}
		}

	default:
		writeError(w, http.StatusBadRequest, "unsupported inbox item kind")
		return
	}

	snap, err := h.buildInboxSnapshot()
	if err != nil {
		writeError(w, http.StatusInternalServerError, "action succeeded but failed to build snapshot")
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"ok":      true,
		"item_id": req.ItemID,
		"kind":    req.Kind,
		"action":  req.Action,
		"result":  actionResult,
		"inbox":   snap,
	})
}

func (h *dropHookHandler) buildInboxSnapshot() (inboxSnapshot, error) {
	return buildInboxSnapshot(h.app, h.eng)
}

func buildInboxSnapshot(app *App, eng *engine) (inboxSnapshot, error) {
	h := &dropHookHandler{app: app, eng: eng}
	now := h.eng.clock.Now().UTC()
	items := make([]inboxItem, 0, 16)

	// 1. All pending approvals (highest priority).
	approvals, err := h.eng.store.ListApprovals("pending")
	if err != nil {
		return inboxSnapshot{}, err
	}
	for _, ap := range approvals {
		stepLabel := h.stepLabel(ap.StepID)
		summary := h.redactAndBoundSummary(ap.Summary)
		approveText := boundUTF8(h.eng.RedactText(ap.ApproveText), 80)
		if approveText == "" {
			approveText = "Approve"
		}
		rejectText := boundUTF8(h.eng.RedactText(ap.RejectText), 80)
		if rejectText == "" {
			rejectText = "Reject"
		}
		items = append(items, inboxItem{
			ItemID:       ap.ID,
			Kind:         "approval",
			Status:       "pending",
			Title:        boundUTF8(h.eng.RedactText(ap.Title), inboxMaxTitleBytes),
			Description:  boundUTF8(h.eng.RedactText(ap.Description), inboxMaxDescBytes),
			RunID:        ap.RunID,
			StepID:       ap.StepID,
			StepLabel:    boundUTF8(h.eng.RedactText(stepLabel), inboxMaxStepLabel),
			CreatedAt:    ap.CreatedAt,
			UpdatedAt:    ap.CreatedAt,
			Summary:      summary,
			ApproveText:  approveText,
			RejectText:   rejectText,
			DeepLinkPath: "/?tab=approvals&approval_id=" + url.QueryEscape(ap.ID),
			Actions:      []string{"approve", "reject"},
		})
	}

	// 2. All active needs_attention runs (skip ones already forked/replayed).
	attentionRuns, err := h.eng.store.ListRunsByStatuses("needs_attention")
	if err != nil {
		return inboxSnapshot{}, err
	}
	// ListRunsByStatuses returns oldest first; sort newest first for inbox display.
	sort.Slice(attentionRuns, func(i, j int) bool {
		return attentionRuns[i].UpdatedAt > attentionRuns[j].UpdatedAt
	})
	for _, run := range attentionRuns {
		if replayed, _ := h.eng.store.HasChildRun(run.ID); replayed {
			continue
		}
		stepLabel := h.stepLabel(run.CurrentStepID)
		title := "Run paused and needs attention"
		if stepLabel != "" {
			title = fmt.Sprintf("Needs attention on %s", stepLabel)
		}
		items = append(items, inboxItem{
			ItemID:       run.ID,
			Kind:         "needs_attention",
			Status:       "needs_attention",
			Title:        boundUTF8(h.eng.RedactText(title), inboxMaxTitleBytes),
			Description:  "Run paused safely to avoid duplicate side effects. Review before retrying or cancelling.",
			RunID:        run.ID,
			StepID:       run.CurrentStepID,
			StepLabel:    boundUTF8(h.eng.RedactText(stepLabel), inboxMaxStepLabel),
			CreatedAt:    run.CreatedAt,
			UpdatedAt:    run.UpdatedAt,
			ErrorMessage: boundUTF8(h.eng.RedactText(run.Error), inboxMaxErrBytes),
			DeepLinkPath: "/?tab=runs&run_id=" + url.QueryEscape(run.ID),
			Actions:      []string{"replay", "cancel"},
		})
	}

	// 3. Recent failed runs (within 7 days, capped at 10, skipping already-replayed runs).
	failedRuns, err := h.eng.store.ListRuns(30, "failed")
	if err != nil {
		return inboxSnapshot{}, err
	}
	cutoff := now.Add(-inboxMaxFailedAge)
	addedFailed := 0
	for _, run := range failedRuns {
		if addedFailed >= inboxMaxFailedRuns {
			break
		}
		if t, err := parseFlowTime(run.UpdatedAt); err == nil && t.Before(cutoff) {
			continue
		}
		if replayed, _ := h.eng.store.HasChildRun(run.ID); replayed {
			continue
		}
		stepLabel := h.stepLabel(run.CurrentStepID)
		title := "Workflow run failed"
		if stepLabel != "" {
			title = fmt.Sprintf("Failed on %s", stepLabel)
		}
		items = append(items, inboxItem{
			ItemID:       run.ID,
			Kind:         "failed_run",
			Status:       "failed",
			Title:        boundUTF8(h.eng.RedactText(title), inboxMaxTitleBytes),
			Description:  "Run failed after retries. Retry from the failed step without duplicating completed earlier steps.",
			RunID:        run.ID,
			StepID:       run.CurrentStepID,
			StepLabel:    boundUTF8(h.eng.RedactText(stepLabel), inboxMaxStepLabel),
			CreatedAt:    run.CreatedAt,
			UpdatedAt:    run.UpdatedAt,
			ErrorMessage: boundUTF8(h.eng.RedactText(run.Error), inboxMaxErrBytes),
			DeepLinkPath: "/?tab=runs&run_id=" + url.QueryEscape(run.ID),
			Actions:      []string{"replay"},
		})
		addedFailed++
	}

	if len(items) > inboxMaxItems {
		items = items[:inboxMaxItems]
	}

	snap := h.finalizeInboxSnapshot(items, now)
	// Enforce overall 128 KiB wire ceiling by dropping lowest-priority trailing items if needed.
	for len(snap.Items) > 0 {
		raw, err := json.Marshal(snap)
		if err == nil && len(raw) <= inboxMaxSnapshotBytes {
			break
		}
		snap = h.finalizeInboxSnapshot(snap.Items[:len(snap.Items)-1], now)
	}
	return snap, nil
}

func (h *dropHookHandler) finalizeInboxSnapshot(items []inboxItem, now time.Time) inboxSnapshot {
	var counts inboxCounts
	for _, it := range items {
		switch it.Kind {
		case "approval":
			counts.Approvals++
		case "needs_attention":
			counts.NeedsAttention++
		case "failed_run":
			counts.Failed++
		}
	}
	counts.Total = len(items)

	revPayload, _ := json.Marshal(struct {
		App    string      `json:"app"`
		Counts inboxCounts `json:"counts"`
		Items  []inboxItem `json:"items"`
	}{App: h.app.Slug, Counts: counts, Items: items})
	revSum := sha256.Sum256(revPayload)

	return inboxSnapshot{
		Schema:      inboxSchema,
		App:         h.app.Slug,
		AppName:     boundUTF8(h.eng.RedactText(h.app.Name), 120),
		GeneratedAt: now.Format(time.RFC3339),
		Revision:    hex.EncodeToString(revSum[:]),
		Counts:      counts,
		Items:       items,
	}
}

func (h *dropHookHandler) stepLabel(stepID string) string {
	if stepID == "" {
		return ""
	}
	if h.app != nil && h.app.Workflow != nil {
		if def := h.app.Workflow.Step(stepID); def != nil && def.Label != "" {
			return def.Label
		}
	}
	return stepID
}

func (h *dropHookHandler) redactAndBoundSummary(raw json.RawMessage) json.RawMessage {
	trimmed := bytes.TrimSpace(raw)
	if len(trimmed) == 0 || bytes.Equal(trimmed, []byte("null")) {
		return nil
	}
	var v any
	if err := json.Unmarshal(trimmed, &v); err != nil {
		return nil
	}
	redacted := h.redactAny(v, 0)
	encoded, err := json.Marshal(redacted)
	if err != nil {
		return nil
	}
	if len(encoded) <= inboxMaxSummaryBytes {
		return encoded
	}
	// If summary exceeds 4 KiB, trim long string fields first so valid JSON is preserved.
	if m, ok := redacted.(map[string]any); ok {
		compact := make(map[string]any, len(m))
		keys := make([]string, 0, len(m))
		for k := range m {
			keys = append(keys, k)
		}
		sort.Strings(keys)
		for _, k := range keys {
			val := m[k]
			if s, ok := val.(string); ok {
				val = boundUTF8(s, 300)
			}
			compact[k] = val
			b, err := json.Marshal(compact)
			if err != nil || len(b) > inboxMaxSummaryBytes {
				delete(compact, k)
				break
			}
		}
		if len(compact) > 0 {
			if b, err := json.Marshal(compact); err == nil && len(b) <= inboxMaxSummaryBytes {
				return b
			}
		}
	}
	return nil
}

func (h *dropHookHandler) redactAny(v any, depth int) any {
	if depth > 6 {
		return "[truncated]"
	}
	switch x := v.(type) {
	case string:
		return boundUTF8(h.eng.RedactText(x), 1500)
	case map[string]any:
		out := make(map[string]any, len(x))
		for k, val := range x {
			out[boundUTF8(h.eng.RedactText(k), 80)] = h.redactAny(val, depth+1)
		}
		return out
	case []any:
		limit := len(x)
		if limit > 25 {
			limit = 25
		}
		out := make([]any, limit)
		for i := 0; i < limit; i++ {
			out[i] = h.redactAny(x[i], depth+1)
		}
		return out
	default:
		return v
	}
}

func boundUTF8(s string, maxBytes int) string {
	s = strings.Map(func(r rune) rune {
		if r == 0 {
			return -1
		}
		return r
	}, s)
	if len(s) <= maxBytes {
		return s
	}
	if maxBytes <= 3 {
		return s[:maxBytes]
	}
	cut := s[:maxBytes-1]
	for !utf8.ValidString(cut) && len(cut) > 0 {
		cut = cut[:len(cut)-1]
	}
	return cut + "…"
}

func parseFlowTime(raw string) (time.Time, error) {
	if t, err := time.Parse(time.RFC3339Nano, raw); err == nil {
		return t, nil
	}
	return time.Parse(time.RFC3339, raw)
}

var errInboxUnavailable = errors.New("inbox unavailable")
