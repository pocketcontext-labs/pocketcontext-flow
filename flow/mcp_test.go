package flow_test

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/pocketcontext-labs/pocketcontext-flow/flow"
	"github.com/pocketcontext-labs/pocketcontext-flow/flowtest"
)

func callMCP(t *testing.T, handler http.Handler, token string, method string, params any) map[string]any {
	t.Helper()
	payload, err := json.Marshal(map[string]any{
		"jsonrpc": "2.0",
		"id":      1,
		"method":  method,
		"params":  params,
	})
	if err != nil {
		t.Fatalf("marshal rpc: %v", err)
	}
	req := httptest.NewRequest(http.MethodPost, "/mcp", strings.NewReader(string(payload)))
	req.Header.Set("Content-Type", "application/json")
	if token != "" {
		req.Header.Set("Authorization", "Bearer "+token)
	}
	rr := httptest.NewRecorder()
	handler.ServeHTTP(rr, req)
	if rr.Code != http.StatusOK {
		t.Fatalf("MCP %s HTTP %d: %s", method, rr.Code, rr.Body.String())
	}
	var resp map[string]any
	if err := json.Unmarshal(rr.Body.Bytes(), &resp); err != nil {
		t.Fatalf("decode rpc response: %v (%s)", err, rr.Body.String())
	}
	return resp
}

func callMCPTool(t *testing.T, handler http.Handler, token, toolName string, args map[string]any) (map[string]any, string) {
	t.Helper()
	resp := callMCP(t, handler, token, "tools/call", map[string]any{
		"name":      toolName,
		"arguments": args,
	})
	if errObj, hasErr := resp["error"]; hasErr && errObj != nil {
		t.Fatalf("MCP tool %s rpc error: %v", toolName, errObj)
	}
	result := resp["result"].(map[string]any)
	if isErr, _ := result["isError"].(bool); isErr {
		t.Fatalf("MCP tool %s returned isError: %v", toolName, result)
	}
	content := result["content"].([]any)
	text := content[0].(map[string]any)["text"].(string)
	var out map[string]any
	if err := json.Unmarshal([]byte(text), &out); err != nil {
		t.Fatalf("MCP tool %s non-JSON text: %v (%s)", toolName, err, text)
	}
	return out, text
}

func TestMCPFullParityAndSecretRedaction(t *testing.T) {
	type itemIn struct {
		Name string `json:"name"`
	}
	type itemOut struct {
		Status  string `json:"status"`
		Comment string `json:"comment,omitempty"`
	}

	wf := flow.NewWorkflow("mcp-parity", "MCP Parity", "Verify full UI/API/MCP parity")
	s1 := flow.AddStep(wf, "prepare", "Prepare", func(ctx flow.StepContext, in itemIn) (itemIn, error) {
		if in.Name == "boom" {
			sec, _ := ctx.Secret("API_KEY")
			ctx.Log("error", "failed with key "+sec)
			return itemIn{}, errors.New("boom with " + sec)
		}
		ctx.Log("info", "prepared", "name", in.Name)
		return in, nil
	})
	s2 := flow.AddStep(wf, "review", "Review", func(ctx flow.StepContext, in itemIn) (itemOut, error) {
		if ctx.SettingBool("require_review") {
			dec, err := ctx.WaitForApproval("gate", flow.ApprovalRequest{
				Title:   "Approve " + in.Name,
				Summary: map[string]any{"name": in.Name},
			})
			if err != nil {
				return itemOut{}, err
			}
			if !dec.Approved {
				return itemOut{Status: "rejected", Comment: dec.Comment}, nil
			}
			return itemOut{Status: "approved", Comment: dec.Comment}, nil
		}
		return itemOut{Status: "auto"}, nil
	})
	flow.Connect(wf, s1, s2)

	app := flow.NewApp(flow.AppConfig{Slug: "mcp-parity", Name: "MCP Parity", Version: "1.0.0"}, wf)
	app.DefineSetting(flow.SettingSpec{
		Name:    "require_review",
		Label:   "Require Review",
		Kind:    flow.SettingBool,
		Default: true,
	})
	app.DefineSecret(flow.SecretSpec{
		Name:  "API_KEY",
		Label: "API Key",
		TestFunc: func(_ context.Context, val string) error {
			if !strings.HasPrefix(val, "sk_live_") {
				return errors.New("invalid key format: " + val)
			}
			return nil
		},
	})

	h := flowtest.New(t, app)
	token := "" // local mode harness doesn't require bearer token

	// 1. tools/list advertises all parity tools
	listResp := callMCP(t, h.Runtime.HTTPHandler, token, "tools/list", map[string]any{})
	tools := listResp["result"].(map[string]any)["tools"].([]any)
	names := map[string]bool{}
	for _, raw := range tools {
		names[raw.(map[string]any)["name"].(string)] = true
	}
	for _, expected := range []string{
		"flow_overview", "flow_list_runs", "flow_get_run", "flow_error_bundle",
		"flow_start_run", "flow_replay_run", "flow_cancel_run",
		"flow_list_approvals", "flow_decide_approval",
		"flow_update_settings", "flow_set_secret", "flow_test_secret", "flow_delete_secret",
		"flow_disconnect_oauth",
	} {
		if !names[expected] {
			t.Fatalf("expected MCP tool %q in tools/list, got %v", expected, names)
		}
	}

	// 2. Write-only secret set + test + never leaked in overview
	secretVal := "sk_live_super_secret_token_999999"
	setOut, setRaw := callMCPTool(t, h.Runtime.HTTPHandler, token, "flow_set_secret", map[string]any{
		"name":  "API_KEY",
		"value": secretVal,
	})
	if setOut["ok"] != true {
		t.Fatalf("flow_set_secret failed: %v", setOut)
	}
	if strings.Contains(setRaw, secretVal) {
		t.Fatalf("SECURITY: flow_set_secret echoed plaintext secret")
	}

	testOut, _ := callMCPTool(t, h.Runtime.HTTPHandler, token, "flow_test_secret", map[string]any{"name": "API_KEY"})
	if testOut["ok"] != true {
		t.Fatalf("flow_test_secret expected ok=true, got %v", testOut)
	}

	_, overviewRaw := callMCPTool(t, h.Runtime.HTTPHandler, token, "flow_overview", map[string]any{})
	if strings.Contains(overviewRaw, secretVal) {
		t.Fatalf("SECURITY: flow_overview leaked plaintext secret")
	}

	// 3. Start run -> pauses for approval -> list approvals -> decide approval -> completed
	startOut, _ := callMCPTool(t, h.Runtime.HTTPHandler, token, "flow_start_run", map[string]any{
		"input": map[string]any{"name": "acme"},
	})
	runID := startOut["run"].(map[string]any)["id"].(string)

	deadline := time.Now().Add(3 * time.Second)
	var approvalID string
	for time.Now().Before(deadline) {
		apOut, _ := callMCPTool(t, h.Runtime.HTTPHandler, token, "flow_list_approvals", map[string]any{"status": "pending"})
		list, _ := apOut["approvals"].([]any)
		if len(list) > 0 {
			approvalID = list[0].(map[string]any)["id"].(string)
			break
		}
		time.Sleep(25 * time.Millisecond)
	}
	if approvalID == "" {
		t.Fatalf("expected pending approval for run %s", runID)
	}

	callMCPTool(t, h.Runtime.HTTPHandler, token, "flow_decide_approval", map[string]any{
		"approval_id": approvalID,
		"approved":    true,
		"comment":     "approved via mcp",
	})

	deadline = time.Now().Add(3 * time.Second)
	var finalStatus string
	for time.Now().Before(deadline) {
		det, _ := callMCPTool(t, h.Runtime.HTTPHandler, token, "flow_get_run", map[string]any{"run_id": runID})
		finalStatus = det["run"].(map[string]any)["status"].(string)
		if finalStatus == "completed" {
			break
		}
		time.Sleep(25 * time.Millisecond)
	}
	if finalStatus != "completed" {
		t.Fatalf("expected run %s completed after MCP approval, got %q", runID, finalStatus)
	}

	// 4. Failing run -> flow_get_run & flow_error_bundle redact secret
	failStart, _ := callMCPTool(t, h.Runtime.HTTPHandler, token, "flow_start_run", map[string]any{
		"input": map[string]any{"name": "boom"},
	})
	failID := failStart["run"].(map[string]any)["id"].(string)
	deadline = time.Now().Add(3 * time.Second)
	for time.Now().Before(deadline) {
		det, _ := callMCPTool(t, h.Runtime.HTTPHandler, token, "flow_get_run", map[string]any{"run_id": failID})
		if det["run"].(map[string]any)["status"].(string) == "failed" {
			break
		}
		time.Sleep(25 * time.Millisecond)
	}
	_, detRaw := callMCPTool(t, h.Runtime.HTTPHandler, token, "flow_get_run", map[string]any{"run_id": failID})
	if strings.Contains(detRaw, secretVal) {
		t.Fatalf("SECURITY: flow_get_run leaked plaintext secret")
	}
	_, bundleRaw := callMCPTool(t, h.Runtime.HTTPHandler, token, "flow_error_bundle", map[string]any{"run_id": failID})
	if strings.Contains(bundleRaw, secretVal) {
		t.Fatalf("SECURITY: flow_error_bundle leaked plaintext secret")
	}

	// 5. Update settings via MCP (turn off require_review) + replay failed run with fixed input
	updOut, _ := callMCPTool(t, h.Runtime.HTTPHandler, token, "flow_update_settings", map[string]any{
		"settings": map[string]any{"require_review": false},
	})
	if updOut["ok"] != true {
		t.Fatalf("flow_update_settings failed: %v", updOut)
	}

	replayOut, _ := callMCPTool(t, h.Runtime.HTTPHandler, token, "flow_replay_run", map[string]any{
		"run_id":         failID,
		"step_id":        "prepare",
		"override_input": map[string]any{"name": "recovered"},
	})
	replayID := replayOut["run"].(map[string]any)["id"].(string)
	deadline = time.Now().Add(3 * time.Second)
	for time.Now().Before(deadline) {
		det, _ := callMCPTool(t, h.Runtime.HTTPHandler, token, "flow_get_run", map[string]any{"run_id": replayID})
		if det["run"].(map[string]any)["status"].(string) == "completed" {
			break
		}
		time.Sleep(25 * time.Millisecond)
	}

	// 6. Cancel run + delete secret + disconnect oauth
	cancelOut, _ := callMCPTool(t, h.Runtime.HTTPHandler, token, "flow_cancel_run", map[string]any{"run_id": failID})
	if cancelOut["ok"] != true {
		t.Fatalf("flow_cancel_run failed: %v", cancelOut)
	}
	delOut, _ := callMCPTool(t, h.Runtime.HTTPHandler, token, "flow_delete_secret", map[string]any{"name": "API_KEY"})
	if delOut["ok"] != true {
		t.Fatalf("flow_delete_secret failed: %v", delOut)
	}
	oauthOut, _ := callMCPTool(t, h.Runtime.HTTPHandler, token, "flow_disconnect_oauth", map[string]any{"provider_id": "google"})
	if oauthOut["ok"] != true {
		t.Fatalf("flow_disconnect_oauth failed: %v", oauthOut)
	}
}
