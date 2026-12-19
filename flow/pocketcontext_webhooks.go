package flow

import (
	"crypto/hmac"
	"crypto/sha256"
	"crypto/subtle"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"strconv"
	"strings"
)

const (
	PocketContextSignatureHeader = "X-PocketContext-Signature"
	PocketContextEventHeader     = "X-PocketContext-Event"
	PocketContextDeliveryHeader  = "X-PocketContext-Delivery"
)

// VerifyPocketContextWebhook returns a WebhookVerifier validating HMAC-SHA256
// signatures sent by PocketContext Sites and PocketContext Forms in the
// X-PocketContext-Signature header (format "sha256=<hex>"), with fallback to
// X-Flow-Signature for compatibility.
func VerifyPocketContextWebhook() WebhookVerifier {
	return func(r *http.Request, body []byte, secret string) error {
		if secret == "" {
			return errors.New("webhook signing secret is not configured in Setup")
		}
		raw := strings.TrimSpace(r.Header.Get(PocketContextSignatureHeader))
		if raw == "" {
			raw = strings.TrimSpace(r.Header.Get("X-Flow-Signature"))
		}
		got, ok := strings.CutPrefix(raw, "sha256=")
		if !ok || got == "" {
			return errors.New("missing sha256= signature prefix in X-PocketContext-Signature")
		}
		mac := hmac.New(sha256.New, []byte(secret))
		mac.Write(body)
		want := hex.EncodeToString(mac.Sum(nil))
		if subtle.ConstantTimeCompare([]byte(strings.ToLower(got)), []byte(want)) != 1 {
			return errors.New("invalid webhook signature")
		}
		return nil
	}
}

// SitesSubmission mirrors the submission payload emitted by PocketContext Sites
// on POST form webhook deliveries (event: "form.submission").
type SitesSubmission struct {
	ID          string         `json:"id"`
	FormID      string         `json:"form_id,omitempty"`
	FormSlug    string         `json:"form_slug,omitempty"`
	Status      string         `json:"status,omitempty"`
	SenderName  string         `json:"sender_name,omitempty"`
	SenderEmail string         `json:"sender_email,omitempty"`
	Summary     string         `json:"summary,omitempty"`
	Payload     map[string]any `json:"payload,omitempty"`
	PagePath    string         `json:"page_path,omitempty"`
	Country     string         `json:"country,omitempty"`
	Created     string         `json:"created,omitempty"`
}

// SitesSubmissionEvent is the top-level JSON envelope sent by PocketContext Sites.
type SitesSubmissionEvent struct {
	Event      string          `json:"event"`
	Site       string          `json:"site,omitempty"`
	Form       string          `json:"form,omitempty"`
	Test       bool            `json:"test,omitempty"`
	Submission SitesSubmission `json:"submission"`
}

// FormsResponseForm identifies the source form in a PocketContext Forms webhook.
type FormsResponseForm struct {
	ID    string `json:"id"`
	Slug  string `json:"slug"`
	Title string `json:"title"`
}

// FormsResponseField represents one answered question block in PocketContext Forms.
type FormsResponseField struct {
	BlockID string `json:"block_id"`
	Title   string `json:"title"`
	Type    string `json:"type"`
	Value   any    `json:"value"`
}

// FormsResponse holds the respondent's completed answers in PocketContext Forms.
type FormsResponse struct {
	ID          string               `json:"id"`
	Status      string               `json:"status,omitempty"`
	StartedAt   string               `json:"started_at,omitempty"`
	CompletedAt string               `json:"completed_at,omitempty"`
	Answers     map[string]any       `json:"answers,omitempty"`
	Fields      []FormsResponseField `json:"fields,omitempty"`
	Payload     map[string]any       `json:"payload,omitempty"`
}

// FormsResponseEvent is the top-level JSON envelope sent by PocketContext Forms
// on completed response webhook deliveries (event: "form.response").
type FormsResponseEvent struct {
	Event    string            `json:"event"`
	Form     FormsResponseForm `json:"form"`
	Test     bool              `json:"test,omitempty"`
	Response FormsResponse     `json:"response"`
}

// InboundFormPayload is a normalized view over a PocketContext Sites webhook,
// a PocketContext Forms webhook, or a direct flat JSON object (e.g. Run Now).
type InboundFormPayload struct {
	Source      string         `json:"source"` // "sites", "forms", or "direct"
	Event       string         `json:"event,omitempty"`
	Site        string         `json:"site,omitempty"`
	FormSlug    string         `json:"form_slug,omitempty"`
	FormTitle   string         `json:"form_title,omitempty"`
	RecordID    string         `json:"record_id,omitempty"`
	SenderName  string         `json:"sender_name,omitempty"`
	SenderEmail string         `json:"sender_email,omitempty"`
	Summary     string         `json:"summary,omitempty"`
	IsTest      bool           `json:"is_test,omitempty"`
	Fields      map[string]any `json:"fields"`
}

// ParseInboundFormPayload normalizes a Sites form.submission envelope, a Forms
// form.response envelope, or a direct JSON object into one consistent struct.
func ParseInboundFormPayload(raw json.RawMessage) (InboundFormPayload, error) {
	if len(strings.TrimSpace(string(raw))) == 0 {
		return InboundFormPayload{}, errors.New("empty inbound payload")
	}
	var peek struct {
		Event string `json:"event"`
	}
	if err := json.Unmarshal(raw, &peek); err != nil {
		return InboundFormPayload{}, fmt.Errorf("decode inbound payload: %w", err)
	}

	switch peek.Event {
	case "form.submission":
		var ev SitesSubmissionEvent
		if err := json.Unmarshal(raw, &ev); err != nil {
			return InboundFormPayload{}, fmt.Errorf("decode sites submission event: %w", err)
		}
		fields := cloneFieldMap(ev.Submission.Payload)
		out := InboundFormPayload{
			Source:      "sites",
			Event:       ev.Event,
			Site:        ev.Site,
			FormSlug:    firstNonEmpty(ev.Form, ev.Submission.FormSlug),
			RecordID:    ev.Submission.ID,
			SenderName:  ev.Submission.SenderName,
			SenderEmail: ev.Submission.SenderEmail,
			Summary:     ev.Submission.Summary,
			IsTest:      ev.Test || ev.Submission.ID == "test",
			Fields:      fields,
		}
		return out, nil

	case "form.response":
		var ev FormsResponseEvent
		if err := json.Unmarshal(raw, &ev); err != nil {
			return InboundFormPayload{}, fmt.Errorf("decode forms response event: %w", err)
		}
		fields := cloneFieldMap(ev.Response.Payload)
		for _, f := range ev.Response.Fields {
			if f.Title != "" {
				if _, exists := fields[strings.ToLower(strings.TrimSpace(f.Title))]; !exists {
					fields[f.Title] = f.Value
				}
			}
		}
		out := InboundFormPayload{
			Source:    "forms",
			Event:     ev.Event,
			FormSlug:  ev.Form.Slug,
			FormTitle: ev.Form.Title,
			RecordID:  ev.Response.ID,
			IsTest:    ev.Test || ev.Response.ID == "test",
			Fields:    fields,
		}
		out.SenderName = out.String("name", "full_name", "your_name", "sender_name")
		out.SenderEmail = out.String("email", "work_email", "email_address", "sender_email")
		out.Summary = out.String("message", "notes", "inquiry", "details", "comment")
		return out, nil

	default:
		var flat map[string]any
		if err := json.Unmarshal(raw, &flat); err != nil {
			return InboundFormPayload{}, fmt.Errorf("decode direct json payload: %w", err)
		}
		if flat == nil {
			flat = map[string]any{}
		}
		isTest, _ := flat["test"].(bool)
		out := InboundFormPayload{
			Source: "direct",
			Event:  peek.Event,
			IsTest: isTest,
			Fields: flat,
		}
		out.SenderName = out.String("name", "full_name", "your_name", "sender_name")
		out.SenderEmail = out.String("email", "work_email", "email_address", "sender_email")
		out.Summary = out.String("message", "notes", "inquiry", "details", "comment")
		return out, nil
	}
}

// String returns the first non-empty string value matching any candidate key
// (case-insensitive, ignoring underscores/hyphens/spaces).
func (p InboundFormPayload) String(keys ...string) string {
	for _, want := range keys {
		wn := normalizeLookupKey(want)
		for k, v := range p.Fields {
			if normalizeLookupKey(k) == wn && v != nil {
				s := strings.TrimSpace(fmt.Sprint(v))
				if s != "" && s != "<nil>" {
					return s
				}
			}
		}
	}
	return ""
}

// Int returns the first integer value matching any candidate key.
func (p InboundFormPayload) Int(keys ...string) int {
	for _, want := range keys {
		wn := normalizeLookupKey(want)
		for k, v := range p.Fields {
			if normalizeLookupKey(k) != wn || v == nil {
				continue
			}
			switch n := v.(type) {
			case float64:
				return int(n)
			case int:
				return n
			case int64:
				return int(n)
			case json.Number:
				if i, err := n.Int64(); err == nil {
					return int(i)
				}
			case string:
				if i, err := strconv.Atoi(strings.TrimSpace(n)); err == nil {
					return i
				}
			}
		}
	}
	return 0
}

func normalizeLookupKey(s string) string {
	var b strings.Builder
	for _, r := range strings.ToLower(strings.TrimSpace(s)) {
		if (r >= 'a' && r <= 'z') || (r >= '0' && r <= '9') {
			b.WriteRune(r)
		}
	}
	return b.String()
}

func cloneFieldMap(src map[string]any) map[string]any {
	out := make(map[string]any, len(src))
	for k, v := range src {
		out[k] = v
	}
	return out
}

func firstNonEmpty(vals ...string) string {
	for _, v := range vals {
		if s := strings.TrimSpace(v); s != "" {
			return s
		}
	}
	return ""
}
