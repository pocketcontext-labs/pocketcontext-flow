package flow

import (
	"context"
	"encoding/json"
	"net/http"
	"time"

	"github.com/pocketcontext-labs/pocketcontext-flow/internal/store"
	"github.com/pocketcontext-labs/pocketcontext-flow/internal/vault"
)

// TestRuntime exposes deterministic control over a real Flow app (SQLite store,
// encrypted vault, engine, HTTP handler, and Drop hook handler) for package flowtest.
type TestRuntime struct {
	App         *App
	Store       *store.Store
	Vault       *vault.Vault
	OAuth       *vault.OAuthManager
	HTTPHandler http.Handler
	HookHandler http.Handler
	eng         *engine
	auth        *authManager
}

// NewTestRuntime boots a Flow app in a temporary dataDir with a controllable clock.
func NewTestRuntime(app *App, dataDir string, clk Clock, local bool, ownerEmail, origin, hookToken string) (*TestRuntime, error) {
	if err := app.Validate(); err != nil {
		return nil, err
	}
	st, err := store.Open(dataDir)
	if err != nil {
		return nil, err
	}
	v, err := vault.Open(st)
	if err != nil {
		_ = st.Close()
		return nil, err
	}
	providers := make([]vault.OAuthProviderConfig, 0, len(app.OAuth2Providers))
	for _, p := range app.OAuth2Providers {
		providers = append(providers, vault.OAuthProviderConfig{
			ID:                 p.ID,
			Label:              p.Label,
			AuthURL:            p.AuthURL,
			TokenURL:           p.TokenURL,
			Scopes:             p.Scopes,
			ClientIDSecret:     p.ClientIDSecret,
			ClientSecretSecret: p.ClientSecretSecret,
		})
	}
	om := vault.NewOAuthManager(v, st, providers)
	eng := newEngine(app, st, v, om, clk)
	auth, err := newAuthManager(st, local, false, ownerEmail, origin)
	if err != nil {
		_ = st.Close()
		return nil, err
	}
	auth.appName = app.Name
	return &TestRuntime{
		App:         app,
		Store:       st,
		Vault:       v,
		OAuth:       om,
		HTTPHandler: newHTTPServer(app, eng, auth, app.uiFS, local, "", ""),
		HookHandler: &dropHookHandler{app: app, eng: eng, token: hookToken},
		eng:         eng,
		auth:        auth,
	}, nil
}

func (tr *TestRuntime) Close() error {
	tr.eng.Close()
	return tr.Store.Close()
}

func (tr *TestRuntime) SetSecret(name, value string) error {
	_, err := tr.Vault.SetSecret(name, value, tr.eng.clock.Now())
	return err
}

func (tr *TestRuntime) SetSetting(name string, value any) error {
	b, err := json.Marshal(value)
	if err != nil {
		return err
	}
	return tr.Store.PutSetting(name, b, tr.eng.clock.Now())
}

func (tr *TestRuntime) RunSync(triggerKind, triggerID string, input any) (*store.RunRecord, error) {
	raw, err := json.Marshal(input)
	if err != nil {
		return nil, err
	}
	return tr.eng.StartRunSync(triggerKind, triggerID, raw)
}

func (tr *TestRuntime) ReplaySync(parentRunID, stepID string, override any) (*store.RunRecord, error) {
	var raw json.RawMessage
	if override != nil {
		b, err := json.Marshal(override)
		if err != nil {
			return nil, err
		}
		raw = b
	}
	return tr.eng.ReplayFromStep(parentRunID, stepID, raw, true)
}

func (tr *TestRuntime) ResolveApprovalSync(approvalID string, approved bool, comment string) (*store.ApprovalRecord, error) {
	return tr.eng.ResolveApproval(approvalID, approved, comment, "test-owner", nil, true)
}

func (tr *TestRuntime) FireDueTimersSync() int {
	return tr.eng.ProcessDueTimers(true)
}

func (tr *TestRuntime) RecoverSync() error {
	return tr.eng.RecoverOnBoot(true)
}

func (tr *TestRuntime) CreateAuthToken() (string, error) {
	return tr.auth.CreateAPIToken()
}

func (tr *TestRuntime) SetSendCodeFunc(fn func(code string) error) {
	tr.auth.sendCodeFn = func(_ context.Context, code string) error {
		return fn(code)
	}
}

func (tr *TestRuntime) ConfigureIdentityLogin(rawJSON, appID string, httpClient *http.Client) error {
	idLogin, err := parseDropIdentityLogin(rawJSON, appID, tr.auth.origin)
	if err != nil {
		return err
	}
	if idLogin != nil && httpClient != nil {
		idLogin.client = httpClient
	}
	tr.auth.identity = idLogin
	return nil
}

func (tr *TestRuntime) SetDropLinks(manageURL, supportURL string) {
	if srv, ok := tr.HTTPHandler.(*httpServer); ok {
		srv.manageURL = sanitizeExternalHTTPSURL(manageURL)
		srv.supportURL = sanitizeExternalHTTPSURL(supportURL)
	}
}

func (tr *TestRuntime) Now() time.Time {
	return tr.eng.clock.Now()
}
