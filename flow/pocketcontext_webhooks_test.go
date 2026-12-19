package flow

import (
	"crypto/hmac"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

func TestVerifyPocketContextWebhook(t *testing.T) {
	verifier := VerifyPocketContextWebhook()
	secret := "whsec_shared_test_secret_1234"
	body := []byte(`{"event":"form.submission","site":"demo.example.test"}`)

	mac := hmac.New(sha256.New, []byte(secret))
	mac.Write(body)
	sig := "sha256=" + hex.EncodeToString(mac.Sum(nil))

	// Valid X-PocketContext-Signature
	req := httptest.NewRequest(http.MethodPost, "/hooks/lead", strings.NewReader(string(body)))
	req.Header.Set(PocketContextSignatureHeader, sig)
	if err := verifier(req, body, secret); err != nil {
		t.Fatalf("expected valid signature, got %v", err)
	}

	// Fallback X-Flow-Signature
	reqFallback := httptest.NewRequest(http.MethodPost, "/hooks/lead", strings.NewReader(string(body)))
	reqFallback.Header.Set("X-Flow-Signature", sig)
	if err := verifier(reqFallback, body, secret); err != nil {
		t.Fatalf("expected valid fallback signature, got %v", err)
	}

	// Tampered body fails
	if err := verifier(req, append(body, '!'), secret); err == nil {
		t.Fatalf("expected signature failure on tampered body")
	}

	// Missing secret fails
	if err := verifier(req, body, ""); err == nil {
		t.Fatalf("expected error when secret is unconfigured")
	}
}

func TestParseInboundFormPayload(t *testing.T) {
	// 1. PocketContext Sites envelope
	sitesRaw := json.RawMessage(`{
		"event": "form.submission",
		"site": "launch.example.test",
		"form": "leads",
		"submission": {
			"id": "sub_123",
			"form_slug": "leads",
			"sender_name": "Elena Rossi",
			"sender_email": "elena@northstar.io",
			"summary": "Enterprise rollout",
			"payload": {"company": "Northstar Labs", "seat_count": "80"}
		}
	}`)
	sp, err := ParseInboundFormPayload(sitesRaw)
	if err != nil {
		t.Fatalf("parse sites: %v", err)
	}
	if sp.Source != "sites" || sp.FormSlug != "leads" || sp.SenderEmail != "elena@northstar.io" || sp.String("company") != "Northstar Labs" || sp.Int("seat_count") != 80 {
		t.Fatalf("unexpected sites parsed payload: %+v", sp)
	}

	// 2. PocketContext Forms envelope
	formsRaw := json.RawMessage(`{
		"event": "form.response",
		"form": {"id": "frm_1", "slug": "demo-request", "title": "Demo Request"},
		"response": {
			"id": "resp_456",
			"status": "completed",
			"payload": {
				"full_name": "Marco Bianchi",
				"work_email": "marco@acme.io",
				"company": "Acme Srl",
				"seat_count": 45,
				"message": "Interested in HubSpot sync"
			}
		}
	}`)
	fp, err := ParseInboundFormPayload(formsRaw)
	if err != nil {
		t.Fatalf("parse forms: %v", err)
	}
	if fp.Source != "forms" || fp.FormSlug != "demo-request" || fp.SenderName != "Marco Bianchi" || fp.SenderEmail != "marco@acme.io" || fp.Int("seat_count") != 45 {
		t.Fatalf("unexpected forms parsed payload: %+v", fp)
	}

	// 3. Direct flat JSON (Run Now)
	directRaw := json.RawMessage(`{"name":"Ada","email":"ada@example.com","company":"Engines","seat_count":25,"message":"Hello"}`)
	dp, err := ParseInboundFormPayload(directRaw)
	if err != nil {
		t.Fatalf("parse direct: %v", err)
	}
	if dp.Source != "direct" || dp.SenderEmail != "ada@example.com" || dp.Int("seat_count") != 25 {
		t.Fatalf("unexpected direct parsed payload: %+v", dp)
	}
}
