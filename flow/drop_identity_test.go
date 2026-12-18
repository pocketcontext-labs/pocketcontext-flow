package flow_test

import (
	"crypto"
	"crypto/rand"
	"crypto/rsa"
	"crypto/sha256"
	"crypto/x509"
	"encoding/base64"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"
	"time"

	"github.com/pocketcontext-labs/pocketcontext-flow/flow"
	"github.com/pocketcontext-labs/pocketcontext-flow/flowtest"
)

func signTestRS256JWT(t *testing.T, key *rsa.PrivateKey, kid string, claims map[string]any) string {
	t.Helper()
	hdrJSON, _ := json.Marshal(map[string]any{"alg": "RS256", "typ": "JWT", "kid": kid})
	claimsJSON, _ := json.Marshal(claims)
	signingInput := base64.RawURLEncoding.EncodeToString(hdrJSON) + "." + base64.RawURLEncoding.EncodeToString(claimsJSON)
	sum := sha256.Sum256([]byte(signingInput))
	sig, err := rsa.SignPKCS1v15(rand.Reader, key, crypto.SHA256, sum[:])
	if err != nil {
		t.Fatalf("SignPKCS1v15: %v", err)
	}
	return signingInput + "." + base64.RawURLEncoding.EncodeToString(sig)
}

func TestDropManifestV2AndIdentityLoginFlow(t *testing.T) {
	wf := flow.NewWorkflow("sso-wf", "SSO Demo", "Demonstrates Drop federated SSO and v2 contract.")
	flow.AddStep(wf, "noop", "Noop", func(_ flow.StepContext, in map[string]any) (map[string]any, error) { return in, nil })
	app := flow.NewApp(flow.AppConfig{
		Slug:        "sso-demo",
		Name:        "SSO Demo App",
		Version:     "0.2.0",
		Description: "Line 1\nLine 2 description for Drop catalog.",
	}, wf)

	// 1. Verify drop/v2 manifest fields
	rawManifest, err := app.DropManifest()
	if err != nil {
		t.Fatalf("DropManifest: %v", err)
	}
	var m map[string]any
	if err := json.Unmarshal(rawManifest, &m); err != nil {
		t.Fatalf("unmarshal manifest: %v", err)
	}
	if m["schema"] != "drop.manifest/v1" || m["env_contract"] != "drop/v2" ||
		m["readiness_path"] != "/up" || m["identity_login_path"] != "/api/drop/sign-in" ||
		m["display_name"] != "SSO Demo App" || m["summary"] != "Line 1 Line 2 description for Drop catalog." {
		t.Fatalf("unexpected v2 manifest: %s", string(rawManifest))
	}
	if !strings.Contains(string(rawManifest), `"identity_login_v1"`) {
		t.Fatalf("manifest missing identity_login_v1: %s", string(rawManifest))
	}

	// 2. Boot Drop mode with identity_login_v1 + mock Drop OIDC token endpoint
	h := flowtest.NewDropMode(t, app, "dev@example.com", "dev-sso.example.test")
	h.Runtime.SetDropLinks("https://drop.example.test/#/apps/app123456789012", "https://drop.example.test/#/support/new?app=app123456789012")

	// Before SSO is configured, /api/drop/sign-in returns 404.
	rr := httptest.NewRecorder()
	h.Runtime.HTTPHandler.ServeHTTP(rr, httptest.NewRequest(http.MethodGet, "https://dev-sso.example.test/api/drop/sign-in", nil))
	if rr.Code != http.StatusNotFound {
		t.Fatalf("unconfigured /api/drop/sign-in want 404 got %d", rr.Code)
	}

	primaryKey, err := rsa.GenerateKey(rand.Reader, 2048)
	if err != nil {
		t.Fatal(err)
	}
	rotatedKey, err := rsa.GenerateKey(rand.Reader, 2048)
	if err != nil {
		t.Fatal(err)
	}
	pubDER, _ := x509.MarshalPKIXPublicKey(&primaryKey.PublicKey)
	rotDER, _ := x509.MarshalPKIXPublicKey(&rotatedKey.PublicKey)

	const (
		clientID = "app123456789012"
		subject  = "usr123456789012"
	)

	var (
		capturedCode      = strings.Repeat("c", 43)
		expectedChallenge string
		expectedNonce     string
		tokenSigningKey   = primaryKey
		tokenSigningKID   = "k1"
		overrideAud       string
		overrideSub       string
	)
	issuerSrv := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/oidc/token" || r.Method != http.MethodPost {
			http.NotFound(w, r)
			return
		}
		_ = r.ParseForm()
		if r.Form.Get("grant_type") != "authorization_code" ||
			r.Form.Get("client_id") != clientID ||
			r.Form.Get("redirect_uri") != "https://dev-sso.example.test/" ||
			r.Form.Get("code") != capturedCode {
			http.Error(w, "invalid_grant", http.StatusBadRequest)
			return
		}
		verifier := r.Form.Get("code_verifier")
		sum := sha256.Sum256([]byte(verifier))
		if base64.RawURLEncoding.EncodeToString(sum[:]) != expectedChallenge {
			http.Error(w, "pkce_mismatch", http.StatusBadRequest)
			return
		}
		aud := clientID
		if overrideAud != "" {
			aud = overrideAud
		}
		sub := subject
		if overrideSub != "" {
			sub = overrideSub
		}
		now := time.Now().UTC().Unix()
		idTok := signTestRS256JWT(t, tokenSigningKey, tokenSigningKID, map[string]any{
			"iss":   issuerSrvURL(r),
			"sub":   sub,
			"aud":   []string{aud},
			"nonce": expectedNonce,
			"iat":   now,
			"exp":   now + 60,
		})
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(map[string]string{"id_token": idTok})
	}))
	defer issuerSrv.Close()

	cfgJSON, _ := json.Marshal(map[string]any{
		"issuer":            issuerSrv.URL,
		"authorization_url": issuerSrv.URL + "/",
		"token_url":         issuerSrv.URL + "/oidc/token",
		"subject":           subject,
		"client_id":         clientID,
		"key_id":            "k1",
		"public_key":        base64.StdEncoding.EncodeToString(pubDER),
		"keys": map[string]string{
			"k1": base64.StdEncoding.EncodeToString(pubDER),
			"k2": base64.StdEncoding.EncodeToString(rotDER),
		},
	})
	if err := h.Runtime.ConfigureIdentityLogin(string(cfgJSON), "", issuerSrv.Client()); err != nil {
		t.Fatalf("ConfigureIdentityLogin: %v", err)
	}

	// /auth/state advertises sso_enabled=true
	stateRR := httptest.NewRecorder()
	h.Runtime.HTTPHandler.ServeHTTP(stateRR, httptest.NewRequest(http.MethodGet, "https://dev-sso.example.test/auth/state", nil))
	if stateRR.Code != 200 || !strings.Contains(stateRR.Body.String(), `"sso_enabled":true`) {
		t.Fatalf("/auth/state unexpected: %d %s", stateRR.Code, stateRR.Body.String())
	}

	startLogin := func() (string, *http.Cookie) {
		t.Helper()
		req := httptest.NewRequest(http.MethodGet, "https://dev-sso.example.test/api/drop/sign-in", nil)
		rec := httptest.NewRecorder()
		h.Runtime.HTTPHandler.ServeHTTP(rec, req)
		if rec.Code != http.StatusSeeOther {
			t.Fatalf("GET /api/drop/sign-in want 303 got %d: %s", rec.Code, rec.Body.String())
		}
		loc, err := url.Parse(rec.Header().Get("Location"))
		if err != nil {
			t.Fatalf("parse Location: %v", err)
		}
		q := loc.Query()
		if q.Get("client_id") != clientID || q.Get("redirect_uri") != "https://dev-sso.example.test/" ||
			q.Get("response_type") != "code" || q.Get("response_mode") != "fragment" ||
			q.Get("scope") != "openid" || q.Get("code_challenge_method") != "S256" ||
			len(q.Get("state")) != 43 || len(q.Get("nonce")) != 43 || len(q.Get("code_challenge")) != 43 {
			t.Fatalf("unexpected OIDC authorize query: %s", loc.RawQuery)
		}
		expectedChallenge = q.Get("code_challenge")
		expectedNonce = q.Get("nonce")
		var txCookie *http.Cookie
		for _, c := range rec.Result().Cookies() {
			if c.Name == "__Host-flow-identity-login" {
				txCookie = c
			}
		}
		if txCookie == nil {
			t.Fatalf("missing transaction cookie")
		}
		return q.Get("state"), txCookie
	}

	// 3. Reject forged cookie / wrong state / wrong origin
	state, txCookie := startLogin()
	badOriginReq := httptest.NewRequest(http.MethodPost, "https://dev-sso.example.test/api/drop/sign-in", strings.NewReader(`{"code":"`+capturedCode+`","state":"`+state+`"}`))
	badOriginReq.Header.Set("Origin", "https://evil.example.test")
	badOriginReq.AddCookie(txCookie)
	rec := httptest.NewRecorder()
	h.Runtime.HTTPHandler.ServeHTTP(rec, badOriginReq)
	if rec.Code != http.StatusForbidden {
		t.Fatalf("bad origin want 403 got %d", rec.Code)
	}

	forged := *txCookie
	forged.Value = strings.Repeat("x", 43) + "." + strings.Repeat("y", 43) + "." + strings.Repeat("z", 43) + "." + strings.Repeat("w", 43)
	forgedReq := httptest.NewRequest(http.MethodPost, "https://dev-sso.example.test/api/drop/sign-in", strings.NewReader(`{"code":"`+capturedCode+`","state":"`+strings.Repeat("x", 43)+`"}`))
	forgedReq.Header.Set("Origin", "https://dev-sso.example.test")
	forgedReq.AddCookie(&forged)
	rec = httptest.NewRecorder()
	h.Runtime.HTTPHandler.ServeHTTP(rec, forgedReq)
	if rec.Code != http.StatusBadRequest {
		t.Fatalf("forged cookie want 400 got %d", rec.Code)
	}

	// 4. Reject mismatched audience in ID token
	overrideAud = "wrong-app-id"
	badAudReq := httptest.NewRequest(http.MethodPost, "https://dev-sso.example.test/api/drop/sign-in", strings.NewReader(`{"code":"`+capturedCode+`","state":"`+state+`"}`))
	badAudReq.Header.Set("Origin", "https://dev-sso.example.test")
	badAudReq.AddCookie(txCookie)
	rec = httptest.NewRecorder()
	h.Runtime.HTTPHandler.ServeHTTP(rec, badAudReq)
	if rec.Code != http.StatusForbidden {
		t.Fatalf("wrong aud want 403 got %d: %s", rec.Code, rec.Body.String())
	}
	overrideAud = ""

	// 5. Happy path with rotated signing key k2 -> issues session cookie & unlocks /api/v1/app
	tokenSigningKey = rotatedKey
	tokenSigningKID = "k2"
	state2, txCookie2 := startLogin()
	okReq := httptest.NewRequest(http.MethodPost, "https://dev-sso.example.test/api/drop/sign-in", strings.NewReader(`{"code":"`+capturedCode+`","state":"`+state2+`"}`))
	okReq.Header.Set("Origin", "https://dev-sso.example.test")
	okReq.AddCookie(txCookie2)
	rec = httptest.NewRecorder()
	h.Runtime.HTTPHandler.ServeHTTP(rec, okReq)
	if rec.Code != http.StatusOK {
		t.Fatalf("SSO complete want 200 got %d: %s", rec.Code, rec.Body.String())
	}
	var sessionCookie *http.Cookie
	for _, c := range rec.Result().Cookies() {
		if c.Name == "__Host-flow-session" {
			sessionCookie = c
		}
	}
	if sessionCookie == nil || sessionCookie.Value == "" {
		t.Fatalf("expected __Host-flow-session cookie")
	}

	// Verify /api/v1/app works with SSO session and exposes manage_url & support_url
	appReq := httptest.NewRequest(http.MethodGet, "https://dev-sso.example.test/api/v1/app", nil)
	appReq.AddCookie(sessionCookie)
	appRec := httptest.NewRecorder()
	h.Runtime.HTTPHandler.ServeHTTP(appRec, appReq)
	if appRec.Code != http.StatusOK ||
		!strings.Contains(appRec.Body.String(), `"manage_url":"https://drop.example.test/#/apps/app123456789012"`) ||
		!strings.Contains(appRec.Body.String(), `"support_url":"https://drop.example.test/#/support/new?app=app123456789012"`) {
		t.Fatalf("/api/v1/app unexpected: %d %s", appRec.Code, appRec.Body.String())
	}
}

func issuerSrvURL(r *http.Request) string {
	return "https://" + r.Host
}
