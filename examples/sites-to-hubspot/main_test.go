package main

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/pocketcontext-labs/pocketcontext-flow/flowtest"
)

func TestSitesSubmissionHighValueApprovalAndCRMSync(t *testing.T) {
	var received map[string]any
	var gotIdemp string
	crm := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		gotIdemp = r.Header.Get("Idempotency-Key")
		_ = json.NewDecoder(r.Body).Decode(&received)
		w.WriteHeader(http.StatusCreated)
	}))
	t.Cleanup(crm.Close)

	h := flowtest.New(t, buildApp())
	h.SetSetting("crm_webhook_url", crm.URL)

	run := h.Run(map[string]any{
		"event": "form.submission",
		"site":  "demo.bigconfig.online",
		"form":  "leads",
		"submission": map[string]any{
			"id":           "sub_1",
			"form_slug":    "leads",
			"sender_name":  "Elena Rossi",
			"sender_email": "elena@northstar.io",
			"summary":      "Enterprise rollout next month",
			"payload": map[string]any{
				"company":    "Northstar Labs",
				"seat_count": 80,
			},
		},
	})
	if run.Status != "waiting_approval" {
		t.Fatalf("expected waiting_approval, got %s (err=%s)", run.Status, run.Error)
	}

	approvals := h.PendingApprovals()
	if len(approvals) != 1 {
		t.Fatalf("expected 1 pending approval, got %d", len(approvals))
	}
	h.Approve(approvals[0].ID, "Looks great, push to CRM!")
	final := h.GetRun(run.ID)
	if final.Status != "completed" {
		t.Fatalf("expected completed, got %s (err=%s)", final.Status, final.Error)
	}
	if received["email"] != "elena@northstar.io" || received["company"] != "Northstar Labs" {
		t.Fatalf("unexpected CRM payload: %+v", received)
	}
	if gotIdemp == "" {
		t.Fatalf("expected Idempotency-Key header on CRM POST")
	}
}

func TestFormsResponseStandardLeadArchived(t *testing.T) {
	h := flowtest.New(t, buildApp())
	run := h.Run(map[string]any{
		"event": "form.response",
		"form":  map[string]any{"id": "frm_1", "slug": "demo", "title": "Demo"},
		"response": map[string]any{
			"id":     "resp_1",
			"status": "completed",
			"payload": map[string]any{
				"full_name":  "Mario",
				"work_email": "mario@gmail.com",
				"company":    "Small Studio",
				"seat_count": 2,
				"message":    "Just looking",
			},
		},
	})
	if run.Status != "completed" {
		t.Fatalf("expected completed, got %s (err=%s)", run.Status, run.Error)
	}
	var out SyncResult
	if err := json.Unmarshal(run.Output, &out); err != nil {
		t.Fatal(err)
	}
	if out.Action != "archived_standard" {
		t.Fatalf("expected archived_standard, got %+v", out)
	}
}

func TestSignedTestPingCompletesWithoutApproval(t *testing.T) {
	h := flowtest.New(t, buildApp())
	run := h.Run(map[string]any{
		"event": "form.submission",
		"site":  "demo.bigconfig.online",
		"form":  "contact",
		"test":  true,
		"submission": map[string]any{
			"id":           "test",
			"sender_name":  "Ada Lovelace",
			"sender_email": "ada@example.com",
			"summary":      "Test ping",
			"payload":      map[string]any{"company": "Analytical Engines", "seat_count": 25},
		},
	})
	if run.Status != "completed" {
		t.Fatalf("expected completed for test ping, got %s (err=%s)", run.Status, run.Error)
	}
	var out SyncResult
	if err := json.Unmarshal(run.Output, &out); err != nil {
		t.Fatal(err)
	}
	if out.Action != "test_verified" {
		t.Fatalf("expected test_verified, got %+v", out)
	}
}
