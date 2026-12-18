package flow_test

import (
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"

	"github.com/pocketcontext-labs/pocketcontext-flow/flow"
	"github.com/pocketcontext-labs/pocketcontext-flow/flowtest"
)

func TestMCPOAuth21EndToEndFlow(t *testing.T) {
	wf := flow.NewWorkflow("oauth-mcp", "OAuth MCP", "Test OAuth 2.1 MCP")
	flow.AddStep(wf, "noop", "Noop", func(_ flow.StepContext, in map[string]any) (map[string]any, error) {
		return in, nil
	})
	app := flow.NewApp(flow.AppConfig{Slug: "oauth-mcp", Name: "OAuth MCP App", Version: "1.0.0"}, wf)
	h := flowtest.NewDropMode(t, app, "owner@example.com", "dev-flow.example.com")
	handler := h.Runtime.HTTPHandler

	// 1. Unauthenticated /mcp returns 401 with RFC 9728 WWW-Authenticate discovery header.
	rr := httptest.NewRecorder()
	handler.ServeHTTP(rr, httptest.NewRequest(http.MethodPost, "/mcp", strings.NewReader(`{}`)))
	if rr.Code != http.StatusUnauthorized {
		t.Fatalf("expected 401 on unauthenticated /mcp, got %d", rr.Code)
	}
	wwwAuth := rr.Header().Get("WWW-Authenticate")
	wantMeta := `resource_metadata="https://dev-flow.example.com/.well-known/oauth-protected-resource/mcp"`
	if !strings.Contains(wwwAuth, wantMeta) || !strings.Contains(wwwAuth, `scope="flow"`) {
		t.Fatalf("unexpected WWW-Authenticate header: %q", wwwAuth)
	}

	// 2. Discovery endpoints return expected metadata.
	rr = httptest.NewRecorder()
	handler.ServeHTTP(rr, httptest.NewRequest(http.MethodGet, "/.well-known/oauth-protected-resource/mcp", nil))
	if rr.Code != http.StatusOK {
		t.Fatalf("protected-resource status %d: %s", rr.Code, rr.Body.String())
	}
	var prMeta map[string]any
	_ = json.Unmarshal(rr.Body.Bytes(), &prMeta)
	if prMeta["resource"] != "https://dev-flow.example.com/mcp" {
		t.Fatalf("unexpected protected resource metadata: %v", prMeta)
	}

	rr = httptest.NewRecorder()
	handler.ServeHTTP(rr, httptest.NewRequest(http.MethodGet, "/.well-known/oauth-authorization-server", nil))
	if rr.Code != http.StatusOK {
		t.Fatalf("auth-server metadata status %d: %s", rr.Code, rr.Body.String())
	}
	var asMeta map[string]any
	_ = json.Unmarshal(rr.Body.Bytes(), &asMeta)
	if asMeta["authorization_endpoint"] != "https://dev-flow.example.com/oauth/authorize" ||
		asMeta["token_endpoint"] != "https://dev-flow.example.com/oauth/token" ||
		asMeta["registration_endpoint"] != "https://dev-flow.example.com/oauth/register" {
		t.Fatalf("unexpected authorization server metadata: %v", asMeta)
	}

	// 3. Dynamic Client Registration rejects non-loopback HTTP redirect URI.
	badReg := httptest.NewRequest(http.MethodPost, "/oauth/register", strings.NewReader(`{"client_name":"Bad","redirect_uris":["http://evil.example.com/cb"],"token_endpoint_auth_method":"none"}`))
	badReg.Header.Set("Content-Type", "application/json")
	rr = httptest.NewRecorder()
	handler.ServeHTTP(rr, badReg)
	if rr.Code != http.StatusBadRequest {
		t.Fatalf("expected 400 for non-loopback HTTP redirect URI, got %d", rr.Code)
	}

	// Valid public PKCE client registration (e.g. Antigravity / Codex loopback).
	redirectURI := "http://127.0.0.1:43210/callback"
	regReq := httptest.NewRequest(http.MethodPost, "/oauth/register", strings.NewReader(`{"client_name":"Antigravity CLI","redirect_uris":["`+redirectURI+`"],"token_endpoint_auth_method":"none"}`))
	regReq.Header.Set("Content-Type", "application/json")
	rr = httptest.NewRecorder()
	handler.ServeHTTP(rr, regReq)
	if rr.Code != http.StatusCreated {
		t.Fatalf("register status %d: %s", rr.Code, rr.Body.String())
	}
	var regResp map[string]any
	_ = json.Unmarshal(rr.Body.Bytes(), &regResp)
	clientID := regResp["client_id"].(string)

	// 4. Sign in owner via OTP to obtain session cookie (or Drop SSO).
	var otp string
	h.Runtime.SetSendCodeFunc(func(code string) error { otp = code; return nil })
	sendReq := httptest.NewRequest(http.MethodPost, "/auth/send", nil)
	sendReq.Header.Set("Origin", "https://dev-flow.example.com")
	rr = httptest.NewRecorder()
	handler.ServeHTTP(rr, sendReq)
	if rr.Code != http.StatusOK {
		t.Fatalf("/auth/send status %d: %s", rr.Code, rr.Body.String())
	}
	verifyReq := httptest.NewRequest(http.MethodPost, "/auth/verify", strings.NewReader(`{"code":"`+otp+`"}`))
	verifyReq.Header.Set("Origin", "https://dev-flow.example.com")
	verifyReq.Header.Set("Content-Type", "application/json")
	rr = httptest.NewRecorder()
	handler.ServeHTTP(rr, verifyReq)
	if rr.Code != http.StatusOK {
		t.Fatalf("/auth/verify status %d: %s", rr.Code, rr.Body.String())
	}
	cookies := rr.Result().Cookies()
	if len(cookies) == 0 {
		t.Fatalf("expected session cookie after verify")
	}

	// 5. GET /oauth/authorize shows consent page, POST approves and returns code.
	verifier := "abcdefghijklmnopqrstuvwxyzABCDEFGHIJKLMNOPQRSTUVWXYZ0123456789-._~"
	sum := sha256.Sum256([]byte(verifier))
	challenge := base64.RawURLEncoding.EncodeToString(sum[:])
	authQuery := url.Values{
		"client_id":             {clientID},
		"redirect_uri":          {redirectURI},
		"response_type":         {"code"},
		"code_challenge":        {challenge},
		"code_challenge_method": {"S256"},
		"resource":              {"https://dev-flow.example.com/mcp"},
		"scope":                 {"flow"},
		"state":                 {"xyz123"},
	}.Encode()

	getAuth := httptest.NewRequest(http.MethodGet, "/oauth/authorize?"+authQuery, nil)
	for _, c := range cookies {
		getAuth.AddCookie(c)
	}
	rr = httptest.NewRecorder()
	handler.ServeHTTP(rr, getAuth)
	if rr.Code != http.StatusOK || !strings.Contains(rr.Body.String(), "Allow Antigravity CLI to access OAuth MCP App?") {
		t.Fatalf("unexpected consent page: %d %s", rr.Code, rr.Body.String())
	}

	postAuth := httptest.NewRequest(http.MethodPost, "/oauth/authorize?"+authQuery, strings.NewReader(`{"approve":true}`))
	postAuth.Header.Set("Content-Type", "application/json")
	postAuth.Header.Set("Origin", "https://dev-flow.example.com")
	for _, c := range cookies {
		postAuth.AddCookie(c)
	}
	rr = httptest.NewRecorder()
	handler.ServeHTTP(rr, postAuth)
	if rr.Code != http.StatusOK {
		t.Fatalf("POST /oauth/authorize status %d: %s", rr.Code, rr.Body.String())
	}
	var authResp map[string]string
	_ = json.Unmarshal(rr.Body.Bytes(), &authResp)
	parsedRedir, err := url.Parse(authResp["redirect"])
	if err != nil {
		t.Fatalf("parse redirect: %v", err)
	}
	authCode := parsedRedir.Query().Get("code")
	if authCode == "" || parsedRedir.Query().Get("state") != "xyz123" {
		t.Fatalf("unexpected redirect URL: %s", authResp["redirect"])
	}

	// 6. Exchange authorization code + PKCE verifier at /oauth/token.
	tokForm := url.Values{
		"grant_type":    {"authorization_code"},
		"client_id":     {clientID},
		"code":          {authCode},
		"redirect_uri":  {redirectURI},
		"code_verifier": {verifier},
		"resource":      {"https://dev-flow.example.com/mcp"},
	}.Encode()
	tokReq := httptest.NewRequest(http.MethodPost, "/oauth/token", strings.NewReader(tokForm))
	tokReq.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	rr = httptest.NewRecorder()
	handler.ServeHTTP(rr, tokReq)
	if rr.Code != http.StatusOK {
		t.Fatalf("POST /oauth/token status %d: %s", rr.Code, rr.Body.String())
	}
	var tokResp map[string]any
	_ = json.Unmarshal(rr.Body.Bytes(), &tokResp)
	accessToken := tokResp["access_token"].(string)
	refreshToken := tokResp["refresh_token"].(string)
	if accessToken == "" || refreshToken == "" {
		t.Fatalf("expected access and refresh tokens, got %v", tokResp)
	}

	// 7. Call /mcp with OAuth access token.
	out, _ := callMCPTool(t, handler, accessToken, "flow_overview", map[string]any{})
	if out["app"] != "oauth-mcp" {
		t.Fatalf("unexpected flow_overview output: %v", out)
	}

	// 8. Refresh token rotates for public client; replaying old refresh revokes grant!
	refForm := url.Values{
		"grant_type":    {"refresh_token"},
		"client_id":     {clientID},
		"refresh_token": {refreshToken},
		"resource":      {"https://dev-flow.example.com/mcp"},
	}.Encode()
	refReq := httptest.NewRequest(http.MethodPost, "/oauth/token", strings.NewReader(refForm))
	refReq.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	rr = httptest.NewRecorder()
	handler.ServeHTTP(rr, refReq)
	if rr.Code != http.StatusOK {
		t.Fatalf("refresh status %d: %s", rr.Code, rr.Body.String())
	}
	var refResp map[string]any
	_ = json.Unmarshal(rr.Body.Bytes(), &refResp)
	newAccess := refResp["access_token"].(string)
	newRefresh := refResp["refresh_token"].(string)
	if newRefresh == refreshToken {
		t.Fatalf("expected public client refresh token rotation")
	}

	// 9. List connected assistants and disconnect from UI API.
	listReq := httptest.NewRequest(http.MethodGet, "/api/v1/mcp/connections", nil)
	for _, c := range cookies {
		listReq.AddCookie(c)
	}
	rr = httptest.NewRecorder()
	handler.ServeHTTP(rr, listReq)
	if rr.Code != http.StatusOK {
		t.Fatalf("GET /api/v1/mcp/connections status %d: %s", rr.Code, rr.Body.String())
	}
	var connResp struct {
		Connections []struct {
			ID   string `json:"id"`
			Name string `json:"name"`
		} `json:"connections"`
	}
	_ = json.Unmarshal(rr.Body.Bytes(), &connResp)
	if len(connResp.Connections) != 1 || connResp.Connections[0].Name != "Antigravity CLI" {
		t.Fatalf("unexpected connections list: %+v", connResp.Connections)
	}

	delReq := httptest.NewRequest(http.MethodDelete, "/api/v1/mcp/connections/"+connResp.Connections[0].ID, nil)
	delReq.Header.Set("Origin", "https://dev-flow.example.com")
	for _, c := range cookies {
		delReq.AddCookie(c)
	}
	rr = httptest.NewRecorder()
	handler.ServeHTTP(rr, delReq)
	if rr.Code != http.StatusOK {
		t.Fatalf("DELETE connection status %d: %s", rr.Code, rr.Body.String())
	}

	// After disconnect, the access token is immediately rejected with 401.
	revokedMCP := httptest.NewRequest(http.MethodPost, "/mcp", strings.NewReader(`{"jsonrpc":"2.0","id":1,"method":"tools/list"}`))
	revokedMCP.Header.Set("Authorization", "Bearer "+newAccess)
	rr = httptest.NewRecorder()
	handler.ServeHTTP(rr, revokedMCP)
	if rr.Code != http.StatusUnauthorized {
		t.Fatalf("expected 401 after disconnecting assistant, got %d", rr.Code)
	}
}
