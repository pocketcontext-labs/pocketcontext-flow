package flow

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/pocketcontext-labs/pocketcontext-flow/internal/store"
	"github.com/pocketcontext-labs/pocketcontext-flow/internal/vault"
)

func TestActionInboxEventDrivenPush(t *testing.T) {
	// Verify loopback guard rejects non-loopback endpoints.
	t.Setenv("DROP_INBOX_ENDPOINT", "https://example.com")
	t.Setenv("AWS_ENDPOINT_URL_S3", "http://127.0.0.1:9000")
	if got := detectInboxPushEndpoint(); got != "http://127.0.0.1:9000/_drop/inbox" {
		t.Fatalf("expected fallback loopback endpoint, got %q", got)
	}

	var mu sync.Mutex
	var pushed []inboxSnapshot
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodPost || r.URL.Path != "/_drop/inbox" {
			w.WriteHeader(http.StatusNotFound)
			return
		}
		var snap inboxSnapshot
		if err := json.NewDecoder(r.Body).Decode(&snap); err != nil {
			w.WriteHeader(http.StatusBadRequest)
			return
		}
		mu.Lock()
		pushed = append(pushed, snap)
		mu.Unlock()
		w.WriteHeader(http.StatusNoContent)
	}))
	defer srv.Close()

	wf := NewWorkflow("push-demo", "Push Demo", "Tests event-driven inbox push")
	AddStep(wf, "gate", "Human Gate", func(ctx StepContext, in map[string]any) (map[string]any, error) {
		res, err := ctx.WaitForApproval("approve_gate", ApprovalRequest{
			Title:       "Approve push item",
			Description: "Trigger push automatically",
			Summary:     map[string]any{"company": "Nordics Cloud"},
		})
		if err != nil {
			return nil, err
		}
		return map[string]any{"approved": res.Approved}, nil
	})

	app := NewApp(AppConfig{Slug: "push-demo", Name: "Push Demo", Version: "0.2.0"}, wf)
	st, err := store.Open(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()
	v, err := vault.Open(st)
	if err != nil {
		t.Fatal(err)
	}
	eng := newEngine(app, st, v, vault.NewOAuthManager(v, st, nil), realClock{})
	defer eng.Close()

	ctx, cancel := context.WithCancel(context.Background())
	pusher := newInboxPusher(srv.URL+"/_drop/inbox", func() (inboxSnapshot, error) {
		return buildInboxSnapshot(app, eng)
	})
	defer func() {
		cancel()
		pusher.Wait()
	}()
	pusher.debounce = 20 * time.Millisecond
	eng.inboxPusher = pusher
	pusher.Start(ctx)

	// Starting a run creates a pending approval which should push automatically without any pull.
	if _, err := eng.StartRun("manual", "", json.RawMessage(`{}`)); err != nil {
		t.Fatalf("StartRun failed: %v", err)
	}
	deadline := time.Now().Add(3 * time.Second)
	gotApproval := false
	for time.Now().Before(deadline) {
		mu.Lock()
		for _, s := range pushed {
			if s.Counts.Approvals == 1 && len(s.Items) == 1 && s.Items[0].Title == "Approve push item" {
				gotApproval = true
				break
			}
		}
		mu.Unlock()
		if gotApproval {
			break
		}
		time.Sleep(25 * time.Millisecond)
	}
	if !gotApproval {
		t.Fatalf("expected event-driven push with 1 approval, got %d pushes", len(pushed))
	}

	// Second PushNow with identical state should be deduplicated (no extra HTTP request).
	mu.Lock()
	countBefore := len(pushed)
	mu.Unlock()
	if err := pusher.PushNow(ctx, false); err != nil {
		t.Fatalf("PushNow dedup failed: %v", err)
	}
	mu.Lock()
	countAfter := len(pushed)
	mu.Unlock()
	if countAfter != countBefore {
		t.Fatalf("expected identical revision to be deduplicated (before=%d after=%d)", countBefore, countAfter)
	}
}

func TestFlowAPIAndMCPParity(t *testing.T) {
	wf := NewWorkflow("parity-demo", "Parity Demo", "Verifies HTTP API and MCP parity")
	AddStep(wf, "boom", "Exploding Step", func(ctx StepContext, in map[string]any) (map[string]any, error) {
		sec, _ := ctx.Secret("API_KEY")
		return nil, errors.New("upstream rejected key " + sec)
	})
	app := NewApp(AppConfig{Slug: "parity-demo", Name: "Parity Demo", Version: "0.2.1"}, wf)
	app.DefineSecret(SecretSpec{Name: "API_KEY", Label: "API Key"})

	st, err := store.Open(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()
	v, err := vault.Open(st)
	if err != nil {
		t.Fatal(err)
	}
	const secretVal = "sk_live_SUPER_SECRET_PARITY_999"
	if _, err := v.SetSecret("API_KEY", secretVal, time.Now().UTC()); err != nil {
		t.Fatal(err)
	}
	eng := newEngine(app, st, v, vault.NewOAuthManager(v, st, nil), realClock{})
	defer eng.Close()
	auth, err := newAuthManager(st, true, false, "owner@localhost", "https://flow-parity.bigconfig.space")
	if err != nil {
		t.Fatal(err)
	}
	srv := newHTTPServer(app, eng, auth, nil, true, "", "")

	r1, err := eng.StartRunSync("manual", "test", json.RawMessage(`{"x":1}`))
	if err != nil {
		t.Fatal(err)
	}
	if _, err := eng.StartRunSync("manual", "test", json.RawMessage(`{"x":2}`)); err != nil {
		t.Fatal(err)
	}

	// 1. GET /api/v1/runs?limit=1 honors limit just like MCP flow_list_runs.
	rrList := httptest.NewRecorder()
	srv.ServeHTTP(rrList, httptest.NewRequest(http.MethodGet, "/api/v1/runs?limit=1", nil))
	if rrList.Code != http.StatusOK {
		t.Fatalf("GET /api/v1/runs?limit=1: %d %s", rrList.Code, rrList.Body.String())
	}
	var listRes struct {
		Runs []store.RunRecord `json:"runs"`
	}
	_ = json.Unmarshal(rrList.Body.Bytes(), &listRes)
	if len(listRes.Runs) != 1 {
		t.Fatalf("expected limit=1 to return 1 run, got %d", len(listRes.Runs))
	}

	// 2. GET /api/v1/runs/{id} redacts secrets identically to MCP flow_get_run.
	rrGet := httptest.NewRecorder()
	srv.ServeHTTP(rrGet, httptest.NewRequest(http.MethodGet, "/api/v1/runs/"+r1.ID, nil))
	if rrGet.Code != http.StatusOK || strings.Contains(rrGet.Body.String(), secretVal) {
		t.Fatalf("GET /api/v1/runs/{id} failed or leaked secret: %d %s", rrGet.Code, rrGet.Body.String())
	}

	// 3. GET /api/v1/runs/{id}/ai-bundle and MCP flow_error_bundle both return MCP-aware prompt_for_ai & mcp_url, secret-free.
	rrBundle := httptest.NewRecorder()
	srv.ServeHTTP(rrBundle, httptest.NewRequest(http.MethodGet, "/api/v1/runs/"+r1.ID+"/ai-bundle", nil))
	if rrBundle.Code != http.StatusOK {
		t.Fatalf("ai-bundle failed: %d %s", rrBundle.Code, rrBundle.Body.String())
	}
	if strings.Contains(rrBundle.Body.String(), secretVal) {
		t.Fatal("ai-bundle leaked secret")
	}
	var apiBundle map[string]any
	_ = json.Unmarshal(rrBundle.Body.Bytes(), &apiBundle)
	apiPrompt, _ := apiBundle["prompt_for_ai"].(string)
	if !strings.Contains(apiPrompt, "flow_error_bundle") || !strings.Contains(apiPrompt, "drop_read") || apiBundle["mcp_url"] == "" {
		t.Fatalf("ai-bundle missing MCP prompt parity: %+v", apiBundle)
	}

	mcpReqBody, _ := json.Marshal(map[string]any{
		"jsonrpc": "2.0",
		"id":      1,
		"method":  "tools/call",
		"params":  map[string]any{"name": "flow_error_bundle", "arguments": map[string]any{"run_id": r1.ID}},
	})
	rrMCP := httptest.NewRecorder()
	reqMCP := httptest.NewRequest(http.MethodPost, "/mcp", bytes.NewReader(mcpReqBody))
	reqMCP.Header.Set("Content-Type", "application/json")
	srv.ServeHTTP(rrMCP, reqMCP)
	if rrMCP.Code != http.StatusOK || strings.Contains(rrMCP.Body.String(), secretVal) || !strings.Contains(rrMCP.Body.String(), "flow_error_bundle") {
		t.Fatalf("MCP flow_error_bundle parity failed: %d %s", rrMCP.Code, rrMCP.Body.String())
	}

	// 4. POST /api/v1/runs/{id}/cancel returns 404 for unknown run and preserves current_step_id on valid run.
	rrMissing := httptest.NewRecorder()
	srv.ServeHTTP(rrMissing, httptest.NewRequest(http.MethodPost, "/api/v1/runs/run_missing/cancel", nil))
	if rrMissing.Code != http.StatusNotFound {
		t.Fatalf("expected 404 cancelling missing run, got %d", rrMissing.Code)
	}
	rrCancel := httptest.NewRecorder()
	srv.ServeHTTP(rrCancel, httptest.NewRequest(http.MethodPost, "/api/v1/runs/"+r1.ID+"/cancel", nil))
	if rrCancel.Code != http.StatusOK {
		t.Fatalf("cancel failed: %d %s", rrCancel.Code, rrCancel.Body.String())
	}
	cancelledRun, _ := st.GetRun(r1.ID)
	if cancelledRun.Status != "cancelled" || cancelledRun.CurrentStepID != "boom" {
		t.Fatalf("expected cancel to preserve current_step_id=boom, got status=%q step=%q", cancelledRun.Status, cancelledRun.CurrentStepID)
	}
}
