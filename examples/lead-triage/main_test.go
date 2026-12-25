package main

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"sync/atomic"
	"testing"
	"time"

	"github.com/pocketcontext-labs/pocketcontext-flow/flowtest"
)

func TestLeadTriageHighValueWithApprovalAndSleep(t *testing.T) {
	var crmHits atomic.Int32
	var gotKey string
	crmSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		crmHits.Add(1)
		gotKey = r.Header.Get("Idempotency-Key")
		if r.Header.Get("Authorization") != "Bearer sk_test_secret_999" {
			http.Error(w, "unauthorized", http.StatusUnauthorized)
			return
		}
		w.WriteHeader(http.StatusOK)
	}))
	defer crmSrv.Close()

	h := flowtest.New(t, buildApp())
	h.SetSecret("CRM_API_KEY", "sk_test_secret_999")
	h.SetSetting("crm_webhook_url", crmSrv.URL)
	h.SetSetting("sync_delay_sec", 120)

	run := h.Run(LeadInput{
		Email:     "cto@acme.io",
		Company:   "Acme Corp",
		SeatCount: 80,
		Message:   "Enterprise deployment",
	})
	if run.Status != "waiting_approval" {
		t.Fatalf("expected waiting_approval, got %s (err=%s)", run.Status, run.Error)
	}

	approvals := h.PendingApprovals()
	if len(approvals) != 1 {
		t.Fatalf("expected 1 pending approval, got %d", len(approvals))
	}
	h.Approve(approvals[0].ID, "Ship it!")

	// Now paused in durable Sleep(120s).
	run = h.GetRun(run.ID)
	if run.Status != "waiting_timer" {
		t.Fatalf("expected waiting_timer after approval, got %s", run.Status)
	}
	if crmHits.Load() != 0 {
		t.Fatalf("CRM should not be called before timer matures")
	}

	// Advance fake clock by 3 minutes -> timer fires -> CRM synced!
	woken := h.Advance(3 * time.Minute)
	if woken != 1 {
		t.Fatalf("expected 1 woken timer, got %d", woken)
	}

	run = h.GetRun(run.ID)
	if run.Status != "completed" {
		t.Fatalf("expected completed, got %s (err=%s)", run.Status, run.Error)
	}
	if crmHits.Load() != 1 || gotKey == "" {
		t.Fatalf("expected 1 CRM call with idempotency key, got hits=%d key=%q", crmHits.Load(), gotKey)
	}
}

func TestLeadTriageStandardBranchAndReplay(t *testing.T) {
	h := flowtest.New(t, buildApp())
	run := h.Run(LeadInput{
		Email:     "solo@gmail.com",
		Company:   "Solo Dev",
		SeatCount: 1,
	})
	if run.Status != "completed" {
		t.Fatalf("expected completed, got %s", run.Status)
	}
	var out TriageResult
	if err := json.Unmarshal(run.Output, &out); err != nil {
		t.Fatalf("unmarshal output: %v", err)
	}
	if out.Action != "archived_standard" {
		t.Fatalf("expected archived_standard, got %s", out.Action)
	}

	// Failed run + partial replay with fixed email
	bad := h.Run(LeadInput{Email: "not-an-email", Company: "Broken Co", SeatCount: 100})
	if bad.Status != "failed" {
		t.Fatalf("expected failed run for invalid email, got %s", bad.Status)
	}
	h.SetSetting("require_approval", false)
	replayed := h.Replay(bad.ID, "score_lead", LeadInput{Email: "fixed@broken.io", Company: "Broken Co", SeatCount: 100})
	if replayed.Status != "completed" {
		t.Fatalf("expected replayed run to complete, got %s (err=%s)", replayed.Status, replayed.Error)
	}
}

func TestShortIdempSuffix(t *testing.T) {
	cases := []struct {
		in   string
		want string
	}{
		{"flow_0123456789abcdef", "01234567"},
		{"flow_abc", "abc"},
		{"flow_", "unknown"},
		{"", "unknown"},
		{"  custom_key_long  ", "custom_k"},
		{"ab", "ab"},
	}
	for _, tc := range cases {
		if got := shortIdempSuffix(tc.in); got != tc.want {
			t.Errorf("shortIdempSuffix(%q) = %q, want %q", tc.in, got, tc.want)
		}
	}
}
