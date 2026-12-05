package flow_test

import (
	"archive/zip"
	"bytes"
	"crypto/hmac"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/pocketcontext-labs/pocketcontext-flow/flow"
	"github.com/pocketcontext-labs/pocketcontext-flow/flowtest"
)

func TestDAGValidationAndManifest(t *testing.T) {
	// Cycle detection
	wf := flow.NewWorkflow("cyclic", "Cyclic", "")
	a := flow.AddStep(wf, "step_a", "A", func(_ flow.StepContext, in map[string]any) (map[string]any, error) { return in, nil })
	b := flow.AddStep(wf, "step_b", "B", func(_ flow.StepContext, in map[string]any) (map[string]any, error) { return in, nil })
	flow.Connect(wf, a, b)
	flow.Connect(wf, b, a)
	if err := wf.Validate(); err == nil || !strings.Contains(err.Error(), "cycle") {
		t.Fatalf("expected cycle validation error, got %v", err)
	}

	// Valid Drop manifest
	wf2 := flow.NewWorkflow("clean", "Clean", "")
	flow.AddStep(wf2, "only", "Only", func(_ flow.StepContext, in map[string]any) (map[string]any, error) { return in, nil })
	app := flow.NewApp(flow.AppConfig{Slug: "clean-flow", Name: "Clean Flow", Version: "0.2.0"}, wf2)
	raw, err := app.DropManifest()
	if err != nil {
		t.Fatalf("DropManifest failed: %v", err)
	}
	var m map[string]any
	if err := json.Unmarshal(raw, &m); err != nil {
		t.Fatalf("unmarshal manifest: %v", err)
	}
	if m["schema"] != "drop.manifest/v1" || m["app"] != "clean-flow" || m["health"] != "tcp" {
		t.Fatalf("unexpected manifest: %s", raw)
	}
}

func TestSecretsEncryptionWriteOnlyAndRedaction(t *testing.T) {
	const sentinel = "sk_super_secret_sentinel_987654321"
	wf := flow.NewWorkflow("sec-test", "Secret Test", "")
	flow.AddStep(wf, "fail_step", "Fail", func(ctx flow.StepContext, _ map[string]any) (map[string]any, error) {
		sec, err := ctx.Secret("API_KEY")
		if err != nil {
			return nil, err
		}
		ctx.Log("error", "accidentally echoed "+sec)
		return nil, fmt.Errorf("upstream failed with key %s", sec)
	}, flow.WithRetry(1, time.Millisecond))

	app := flow.NewApp(flow.AppConfig{Slug: "sec-test", Version: "0.1.0"}, wf)
	app.DefineSecret(flow.SecretSpec{Name: "API_KEY", Label: "API Key", Required: true})

	h := flowtest.New(t, app)
	h.SetSecret("API_KEY", sentinel)

	// 1. Verify sentinel does NOT appear in plaintext in flow.db
	_ = h.Runtime.Store.Checkpoint()
	dbBytes, err := os.ReadFile(h.Runtime.Store.DBPath())
	if err != nil {
		t.Fatalf("read db: %v", err)
	}
	if bytes.Contains(dbBytes, []byte(sentinel)) {
		t.Fatalf("SECURITY FAILURE: plaintext secret found inside flow.db")
	}

	// 2. Verify GET /api/v1/secrets never returns plaintext
	rr := httptest.NewRecorder()
	h.Runtime.HTTPHandler.ServeHTTP(rr, httptest.NewRequest(http.MethodGet, "/api/v1/secrets", nil))
	if bytes.Contains(rr.Body.Bytes(), []byte(sentinel)) {
		t.Fatalf("SECURITY FAILURE: plaintext secret returned by /api/v1/secrets")
	}

	// 3. Run failing step and verify Fix-with-AI bundle redacts sentinel
	run := h.Run(map[string]any{"x": 1})
	if run.Status != "failed" {
		t.Fatalf("expected failed run, got %s", run.Status)
	}
	rr = httptest.NewRecorder()
	h.Runtime.HTTPHandler.ServeHTTP(rr, httptest.NewRequest(http.MethodGet, "/api/v1/runs/"+run.ID+"/ai-bundle", nil))
	if rr.Code != http.StatusOK {
		t.Fatalf("ai-bundle status %d: %s", rr.Code, rr.Body.String())
	}
	if bytes.Contains(rr.Body.Bytes(), []byte(sentinel)) {
		t.Fatalf("SECURITY FAILURE: plaintext secret leaked into ai-bundle: %s", rr.Body.String())
	}
	if !strings.Contains(rr.Body.String(), "[REDACTED:API_KEY]") {
		t.Fatalf("expected redaction marker in ai-bundle: %s", rr.Body.String())
	}
}

func TestBlobSpillOver16KiB(t *testing.T) {
	largeText := strings.Repeat("A", 32*1024)
	type payload struct {
		Body string `json:"body"`
	}
	wf := flow.NewWorkflow("blob-test", "Blob Test", "")
	s1 := flow.AddStep(wf, "produce", "Produce Large", func(_ flow.StepContext, _ map[string]any) (payload, error) {
		return payload{Body: largeText}, nil
	})
	s2 := flow.AddStep(wf, "consume", "Consume Large", func(_ flow.StepContext, in payload) (map[string]int, error) {
		return map[string]int{"len": len(in.Body)}, nil
	})
	flow.Connect(wf, s1, s2)

	app := flow.NewApp(flow.AppConfig{Slug: "blob-test", Version: "0.1.0"}, wf)
	h := flowtest.New(t, app)
	run := h.Run(map[string]any{})
	if run.Status != "completed" {
		t.Fatalf("expected completed, got %s (err=%s)", run.Status, run.Error)
	}
	var out map[string]int
	_ = json.Unmarshal(run.Output, &out)
	if out["len"] != len(largeText) {
		t.Fatalf("expected hydrated len %d, got %d", len(largeText), out["len"])
	}
	// Verify blob file was written under blobs/
	entries, err := os.ReadDir(filepath.Join(h.DataDir, "blobs"))
	if err != nil || len(entries) == 0 {
		t.Fatalf("expected spilled blob files in blobs/, got err=%v count=%d", err, len(entries))
	}
}

func TestOAuthSingleFlightRefresh(t *testing.T) {
	var refreshCalls atomic.Int32
	oauthSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_ = r.ParseForm()
		switch r.FormValue("grant_type") {
		case "authorization_code":
			_ = json.NewEncoder(w).Encode(map[string]any{
				"access_token":  "expired_tok",
				"refresh_token": "rot_ref_1",
				"expires_in":    1, // expires immediately within 60s skew window
			})
		case "refresh_token":
			n := refreshCalls.Add(1)
			time.Sleep(40 * time.Millisecond)
			if r.FormValue("refresh_token") != "rot_ref_1" {
				http.Error(w, "reused refresh token", http.StatusBadRequest)
				return
			}
			_ = json.NewEncoder(w).Encode(map[string]any{
				"access_token":  fmt.Sprintf("fresh_tok_%d", n),
				"refresh_token": "rot_ref_2",
				"expires_in":    3600,
			})
		}
	}))
	defer oauthSrv.Close()

	wf := flow.NewWorkflow("oauth-test", "OAuth Test", "")
	flow.AddStep(wf, "noop", "Noop", func(_ flow.StepContext, in map[string]any) (map[string]any, error) { return in, nil })
	app := flow.NewApp(flow.AppConfig{Slug: "oauth-test", Version: "0.1.0"}, wf)
	app.DefineSecret(flow.SecretSpec{Name: "DEMO_CLIENT_ID", Label: "Client ID"})
	app.DefineSecret(flow.SecretSpec{Name: "DEMO_CLIENT_SECRET", Label: "Client Secret"})
	app.DefineOAuth2(flow.OAuth2Spec{
		ID:       "demo",
		Label:    "Demo OAuth",
		AuthURL:  oauthSrv.URL + "/auth",
		TokenURL: oauthSrv.URL + "/token",
		Scopes:   []string{"read"},
	})

	h := flowtest.New(t, app)
	h.SetSecret("DEMO_CLIENT_ID", "cid-1")
	h.SetSecret("DEMO_CLIENT_SECRET", "csec-1")

	_, state, err := h.Runtime.OAuth.StartAuth("demo", "https://flow.example.com")
	if err != nil {
		t.Fatalf("StartAuth: %v", err)
	}
	if err := h.Runtime.OAuth.HandleCallback(t.Context(), "demo", state, state, "auth-code-123"); err != nil {
		t.Fatalf("HandleCallback: %v", err)
	}

	// Fire 5 concurrent token reads on an expiring token -> single-flight must refresh ONCE!
	var wg sync.WaitGroup
	errs := make(chan error, 5)
	for i := 0; i < 5; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			tok, err := h.Runtime.OAuth.AccessToken(t.Context(), "demo")
			if err != nil {
				errs <- err
				return
			}
			if tok != "fresh_tok_1" {
				errs <- fmt.Errorf("expected fresh_tok_1, got %s", tok)
			}
		}()
	}
	wg.Wait()
	close(errs)
	for err := range errs {
		t.Fatalf("concurrent OAuth refresh failed: %v", err)
	}
	if refreshCalls.Load() != 1 {
		t.Fatalf("expected exactly 1 single-flight refresh call, got %d", refreshCalls.Load())
	}
}

func TestDropAuthBoundaryHooksCronAndBackupRestore(t *testing.T) {
	wf := flow.NewWorkflow("drop-contract", "Drop Contract", "")
	flow.AddStep(wf, "echo", "Echo", func(ctx flow.StepContext, in map[string]any) (map[string]any, error) {
		if delay, ok := in["delay_sec"].(float64); ok && delay > 0 {
			if err := ctx.Sleep("wait", time.Duration(delay)*time.Second); err != nil {
				return nil, err
			}
		}
		return map[string]any{"echo": in["msg"], "tone": ctx.SettingString("tone")}, nil
	})
	app := flow.NewApp(flow.AppConfig{Slug: "drop-contract", Version: "0.1.0"}, wf)
	app.DefineSecret(flow.SecretSpec{Name: "HOOK_SEC", Label: "Hook Secret"})
	app.DefineSetting(flow.SettingSpec{Name: "tone", Label: "Tone", Kind: flow.SettingText, Default: "calm"})
	app.AddWebhook(flow.WebhookTrigger{
		ID:         "wh1",
		Path:       "ping",
		Label:      "Ping",
		SecretName: "HOOK_SEC",
		Verifier:   flow.VerifyHMACSHA256("X-Sig", "sha256="),
	})
	app.AddCron(flow.CronTrigger{ID: "hourly", Expr: "0 * * * *", Timezone: "UTC", Label: "Hourly", InputJSON: `{"msg":"from-cron"}`})

	h := flowtest.NewDropMode(t, app, "owner@example.com", "dev-flow.example.com")
	h.SetSecret("HOOK_SEC", "my-hook-secret-123")
	h.SetSetting("tone", "bold")

	// 1. Trust-zone check: /up public, /api/v1/* and /mcp blocked (401)
	for _, tc := range []struct {
		method, path string
		want         int
	}{
		{"GET", "/up", 200},
		{"GET", "/api/v1/app", 401},
		{"GET", "/api/v1/runs", 401},
		{"POST", "/mcp", 401},
	} {
		rr := httptest.NewRecorder()
		h.Runtime.HTTPHandler.ServeHTTP(rr, httptest.NewRequest(tc.method, tc.path, nil))
		if rr.Code != tc.want {
			t.Fatalf("%s %s: want %d got %d", tc.method, tc.path, tc.want, rr.Code)
		}
	}

	// 2. Owner email OTP login flow
	var sentCode string
	h.Runtime.SetSendCodeFunc(func(code string) error {
		sentCode = code
		return nil
	})
	sendReq := httptest.NewRequest(http.MethodPost, "/auth/send", strings.NewReader("{}"))
	sendReq.Header.Set("Origin", "https://dev-flow.example.com")
	rr := httptest.NewRecorder()
	h.Runtime.HTTPHandler.ServeHTTP(rr, sendReq)
	if rr.Code != 200 || len(sentCode) != 6 {
		t.Fatalf("/auth/send failed: code=%d sent=%q body=%s", rr.Code, sentCode, rr.Body.String())
	}
	verReq := httptest.NewRequest(http.MethodPost, "/auth/verify", strings.NewReader(`{"code":"`+sentCode+`"}`))
	verReq.Header.Set("Origin", "https://dev-flow.example.com")
	rr = httptest.NewRecorder()
	h.Runtime.HTTPHandler.ServeHTTP(rr, verReq)
	if rr.Code != 200 {
		t.Fatalf("/auth/verify failed: %d %s", rr.Code, rr.Body.String())
	}
	cookies := rr.Result().Cookies()
	if len(cookies) == 0 {
		t.Fatalf("expected session cookie")
	}

	// Authenticated /api/v1/app works now!
	appReq := httptest.NewRequest(http.MethodGet, "/api/v1/app", nil)
	appReq.AddCookie(cookies[0])
	rr = httptest.NewRecorder()
	h.Runtime.HTTPHandler.ServeHTTP(rr, appReq)
	if rr.Code != 200 {
		t.Fatalf("authed /api/v1/app failed: %d", rr.Code)
	}

	// 3. Public signed webhook works without login!
	whRes := h.PostSignedWebhook("ping", "X-Sig", "sha256=", "my-hook-secret-123", map[string]any{"msg": "hello"})
	if whRes.Code != http.StatusAccepted {
		t.Fatalf("signed webhook want 202 got %d: %s", whRes.Code, whRes.Body.String())
	}
	// Bad signature rejected (401)
	badWh := h.PostSignedWebhook("ping", "X-Sig", "sha256=", "wrong", map[string]any{"msg": "hello"})
	if badWh.Code != http.StatusUnauthorized {
		t.Fatalf("bad webhook signature want 401 got %d", badWh.Code)
	}

	// 4. Drop lifecycle hooks (/hooks/suspend, /hooks/terminate, /hooks/resume)
	for _, ep := range []string{"/hooks/suspend", "/hooks/terminate", "/hooks/resume"} {
		res := h.CallHook(http.MethodPost, ep, nil, nil)
		if res.Code != 200 {
			t.Fatalf("%s failed: %d %s", ep, res.Code, res.Body.String())
		}
	}

	// 5. Drop cron_webhook_v1 + deduplication + waking durable Sleep timer
	sleepingRun := h.Run(map[string]any{"msg": "wake-me", "delay_sec": 60})
	if sleepingRun.Status != "waiting_timer" {
		t.Fatalf("expected waiting_timer, got %s", sleepingRun.Status)
	}
	h.Clock.Advance(2 * time.Minute)
	cronRes := h.CallHook(http.MethodPost, "/control/cron", strings.NewReader(`{"job":"hourly","params":{}}`), map[string]string{
		"X-Drop-Delivery-Id": "deliv-001",
		"X-Drop-Schedule-Id": "sched-001",
	})
	if cronRes.Code != 200 || !strings.Contains(cronRes.Body.String(), `"timers_woken":1`) {
		t.Fatalf("/control/cron unexpected response: %d %s", cronRes.Code, cronRes.Body.String())
	}
	// Duplicate delivery ID is deduplicated!
	dupRes := h.CallHook(http.MethodPost, "/control/cron", strings.NewReader(`{"job":"hourly","params":{}}`), map[string]string{
		"X-Drop-Delivery-Id": "deliv-001",
	})
	if dupRes.Code != 200 || !strings.Contains(dupRes.Body.String(), `"deduplicated":true`) {
		t.Fatalf("expected deduplicated cron response, got %d %s", dupRes.Code, dupRes.Body.String())
	}

	// 6. Drop platform_backup_v1: backup-peer proof + backup capture (secrets stripped!) + restore
	challenge := strings.Repeat("a", 64)
	peerReq := httptest.NewRequest(http.MethodGet, "/control/backup-peer", nil)
	peerReq.Header.Set("X-Drop-Challenge", challenge)
	peerRes := httptest.NewRecorder()
	h.Runtime.HookHandler.ServeHTTP(peerRes, peerReq)
	mac := hmac.New(sha256.New, []byte(h.HookToken))
	_, _ = io.WriteString(mac, "drop-backup-peer/v1:"+challenge)
	if peerRes.Code != 200 || peerRes.Header().Get("X-Drop-Proof") != hex.EncodeToString(mac.Sum(nil)) {
		t.Fatalf("backup-peer proof mismatch: code=%d proof=%q", peerRes.Code, peerRes.Header().Get("X-Drop-Proof"))
	}

	capRes := h.CallHook(http.MethodGet, "/control/backup", nil, map[string]string{"X-Drop-Job": "job_cap_1"})
	if capRes.Code != 200 {
		t.Fatalf("/control/backup failed: %d %s", capRes.Code, capRes.Body.String())
	}
	zipBytes := capRes.Body.Bytes()
	zr, err := zip.NewReader(bytes.NewReader(zipBytes), int64(len(zipBytes)))
	if err != nil {
		t.Fatalf("invalid backup zip: %v", err)
	}
	var sawManifest, sawDB bool
	for _, f := range zr.File {
		if f.Name == "manifest.json" {
			sawManifest = true
		}
		if f.Name == "flow.db" {
			sawDB = true
			rc, _ := f.Open()
			b, _ := io.ReadAll(rc)
			rc.Close()
			if bytes.Contains(b, []byte("my-hook-secret-123")) {
				t.Fatalf("SECURITY FAILURE: backup ZIP contains secret value!")
			}
		}
	}
	if !sawManifest || !sawDB {
		t.Fatalf("backup zip missing manifest.json or flow.db")
	}

	// Restore into a fresh Drop instance and verify settings + runs were restored!
	h2 := flowtest.NewDropMode(t, app, "owner@example.com", "dev-flow.example.com")
	restRes := h2.CallHook(http.MethodPost, "/control/restore", bytes.NewReader(zipBytes), map[string]string{
		"X-Drop-Job":        "job_rest_1",
		"X-Drop-Source-App": "d-source",
	})
	if restRes.Code != 200 {
		t.Fatalf("/control/restore failed: %d %s", restRes.Code, restRes.Body.String())
	}
	statRes := h2.CallHook(http.MethodGet, "/control/restore-status", nil, map[string]string{"X-Drop-Job": "job_rest_1"})
	if statRes.Code != 200 {
		t.Fatalf("/control/restore-status failed: %d", statRes.Code)
	}
	savedSettings, _ := h2.Runtime.Store.GetSettings()
	if string(savedSettings["tone"]) != `"bold"` {
		t.Fatalf("expected restored setting tone=bold, got %s", string(savedSettings["tone"]))
	}

	// 7. Diagnostic MCP endpoint with bearer token
	tok, err := h.Runtime.CreateAuthToken()
	if err != nil {
		t.Fatalf("CreateAuthToken: %v", err)
	}
	mcpReq := httptest.NewRequest(http.MethodPost, "/mcp", strings.NewReader(`{"jsonrpc":"2.0","id":1,"method":"tools/call","params":{"name":"flow_overview","arguments":{}}}`))
	mcpReq.Header.Set("Authorization", "Bearer "+tok)
	mcpRes := httptest.NewRecorder()
	h.Runtime.HTTPHandler.ServeHTTP(mcpRes, mcpReq)
	if mcpRes.Code != 200 || !strings.Contains(mcpRes.Body.String(), "drop-contract") {
		t.Fatalf("MCP flow_overview failed: %d %s", mcpRes.Code, mcpRes.Body.String())
	}
}

func TestV1ToV2UpgradeSafetyAndQuarantine(t *testing.T) {
	type v1In struct {
		Email string `json:"email"`
	}
	type v2In struct {
		Email string `json:"email"`
		OrgID string `json:"org_id"` // New required field in v2!
	}

	// Build v1 workflow that sleeps inside step_b
	wf1 := flow.NewWorkflow("upgrade-wf", "Upgrade Test", "")
	s1 := flow.AddStep(wf1, "step_a", "Step A", func(_ flow.StepContext, in v1In) (v1In, error) { return in, nil })
	s2 := flow.AddStep(wf1, "step_b", "Step B", func(ctx flow.StepContext, in v1In) (map[string]string, error) {
		if err := ctx.Sleep("wait_v2", 10*time.Minute); err != nil {
			return nil, err
		}
		return map[string]string{"done": in.Email}, nil
	})
	flow.Connect(wf1, s1, s2)
	appV1 := flow.NewApp(flow.AppConfig{Slug: "upgrade-wf", Version: "1.0.0"}, wf1)

	h := flowtest.New(t, appV1)
	run := h.Run(v1In{Email: "alice@acme.io"})
	if run.Status != "waiting_timer" {
		t.Fatalf("expected v1 run to pause on timer, got %s", run.Status)
	}

	// Upgrade to v2 where step_b now requires org_id -> waking run must quarantine as needs_attention!
	wf2 := flow.NewWorkflow("upgrade-wf", "Upgrade Test", "")
	s1v2 := flow.AddStep(wf2, "step_a", "Step A", func(_ flow.StepContext, in v1In) (v1In, error) { return in, nil })
	s2v2 := flow.AddStep(wf2, "step_b", "Step B v2", func(ctx flow.StepContext, in v2In) (map[string]string, error) {
		if err := ctx.Sleep("wait_v2", 10*time.Minute); err != nil {
			return nil, err
		}
		return map[string]string{"done": in.Email + ":" + in.OrgID}, nil
	})
	flow.Connect(wf2, s1v2, s2v2)
	appV2 := flow.NewApp(flow.AppConfig{Slug: "upgrade-wf", Version: "2.0.0"}, wf2)

	h.Clock.Advance(15 * time.Minute)
	h.RestartWithApp(appV2)

	after := h.GetRun(run.ID)
	if after.Status != "needs_attention" || !strings.Contains(after.Error, `missing required field "org_id"`) {
		t.Fatalf("expected v2 schema mismatch quarantine, got status=%s err=%q", after.Status, after.Error)
	}

	// Operator can immediately replay from step_b with patched input and succeed!
	fixed := h.Replay(run.ID, "step_b", v2In{Email: "alice@acme.io", OrgID: "org_42"})
	if fixed.Status != "waiting_timer" {
		t.Fatalf("expected patched replay to pause on timer, got %s (err=%s)", fixed.Status, fixed.Error)
	}
	h.Advance(11 * time.Minute)
	fixed = h.GetRun(fixed.ID)
	if fixed.Status != "completed" {
		t.Fatalf("expected patched replay to complete after timer, got %s (err=%s)", fixed.Status, fixed.Error)
	}
}

func TestV1ToV2NonBreakingUpgradeAndSideEffectCrashSafety(t *testing.T) {
	type item struct {
		Name string `json:"name"`
	}
	// Non-breaking upgrade: v1 sleeps, v2 changes output logic with same input struct -> resumes cleanly!
	wf1 := flow.NewWorkflow("nb-wf", "NB", "")
	flow.AddStep(wf1, "work", "Work", func(ctx flow.StepContext, in item) (map[string]string, error) {
		if err := ctx.Sleep("nap", 5*time.Minute); err != nil {
			return nil, err
		}
		return map[string]string{"ver": "v1", "name": in.Name}, nil
	})
	h := flowtest.New(t, flow.NewApp(flow.AppConfig{Slug: "nb-wf", Version: "1.0.0"}, wf1))
	run := h.Run(item{Name: "bob"})
	if run.Status != "waiting_timer" {
		t.Fatalf("want waiting_timer got %s", run.Status)
	}

	wf2 := flow.NewWorkflow("nb-wf", "NB", "")
	flow.AddStep(wf2, "work", "Work v2", func(ctx flow.StepContext, in item) (map[string]string, error) {
		if err := ctx.Sleep("nap", 5*time.Minute); err != nil {
			return nil, err
		}
		return map[string]string{"ver": "v2", "name": in.Name}, nil
	})
	h.Clock.Advance(6 * time.Minute)
	h.RestartWithApp(flow.NewApp(flow.AppConfig{Slug: "nb-wf", Version: "2.0.0"}, wf2))
	after := h.GetRun(run.ID)
	if after.Status != "completed" || !strings.Contains(string(after.Output), `"ver":"v2"`) {
		t.Fatalf("expected non-breaking v2 resume to complete with v2 output, got status=%s out=%s", after.Status, string(after.Output))
	}

	// SideEffect crash safety: simulate a run stuck in "running" on a SideEffect step -> RecoverOnBoot must quarantine!
	var sideCalls atomic.Int32
	wfSE := flow.NewWorkflow("se-wf", "SE", "")
	flow.AddStep(wfSE, "charge", "Charge Card", func(_ flow.StepContext, in item) (item, error) {
		sideCalls.Add(1)
		return in, nil
	}, flow.WithSideEffect())
	appSE := flow.NewApp(flow.AppConfig{Slug: "se-wf", Version: "1.0.0"}, wfSE)
	hSE := flowtest.New(t, appSE)
	runSE := hSE.Run(item{Name: "card"})
	if sideCalls.Load() != 1 {
		t.Fatalf("expected 1 call")
	}
	// Force row back to running as if process crashed mid-HTTP call
	_ = hSE.Runtime.Store.UpdateRun(runSE.ID, "running", "charge", "", nil, hSE.Clock.Now(), false)
	hSE.RestartWithApp(appSE)
	if sideCalls.Load() != 1 {
		t.Fatalf("SECURITY/SAFETY FAILURE: SideEffect step auto-re-executed on crash recovery!")
	}
	if st := hSE.GetRun(runSE.ID).Status; st != "needs_attention" {
		t.Fatalf("expected interrupted SideEffect run to park in needs_attention, got %s", st)
	}
}
