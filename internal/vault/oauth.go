package vault

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strings"
	"sync"
	"time"

	"github.com/pocketcontext-labs/pocketcontext-flow/internal/store"
)

// OAuthProviderConfig mirrors flow.OAuth2Spec for the internal engine.
type OAuthProviderConfig struct {
	ID                 string
	Label              string
	AuthURL            string
	TokenURL           string
	Scopes             []string
	ClientIDSecret     string
	ClientSecretSecret string
}

type storedOAuthToken struct {
	AccessToken  string    `json:"access_token"`
	RefreshToken string    `json:"refresh_token,omitempty"`
	TokenType    string    `json:"token_type,omitempty"`
	ExpiresAt    time.Time `json:"expires_at,omitempty"`
}

type pendingAuth struct {
	ProviderID  string
	Verifier    string
	RedirectURI string
	ExpiresAt   time.Time
}

// OAuthManager handles PKCE, CSRF state, encrypted token persistence, and
// single-flight refresh locking so concurrent workflow runs never clobber rotating refresh tokens.
type OAuthManager struct {
	vault     *Vault
	store     *store.Store
	providers map[string]OAuthProviderConfig
	http      *http.Client

	mu        sync.Mutex
	pending   map[string]pendingAuth
	refreshMu map[string]*sync.Mutex
}

func NewOAuthManager(v *Vault, st *store.Store, providers []OAuthProviderConfig) *OAuthManager {
	pm := make(map[string]OAuthProviderConfig, len(providers))
	rm := make(map[string]*sync.Mutex, len(providers))
	for _, p := range providers {
		pm[p.ID] = p
		rm[p.ID] = &sync.Mutex{}
	}
	return &OAuthManager{
		vault:     v,
		store:     st,
		providers: pm,
		http:      &http.Client{Timeout: 20 * time.Second},
		pending:   make(map[string]pendingAuth),
		refreshMu: rm,
	}
}

func randomURLToken(n int) string {
	b := make([]byte, n)
	_, _ = rand.Read(b)
	return base64.RawURLEncoding.EncodeToString(b)
}

func pkceChallenge(verifier string) string {
	sum := sha256.Sum256([]byte(verifier))
	return base64.RawURLEncoding.EncodeToString(sum[:])
}

func (m *OAuthManager) clientCreds(p OAuthProviderConfig) (string, string, error) {
	idKey := p.ClientIDSecret
	if idKey == "" {
		idKey = strings.ToUpper(p.ID) + "_CLIENT_ID"
	}
	secKey := p.ClientSecretSecret
	if secKey == "" {
		secKey = strings.ToUpper(p.ID) + "_CLIENT_SECRET"
	}
	cid, err := m.vault.GetSecret(idKey)
	if err != nil {
		return "", "", err
	}
	csec, err := m.vault.GetSecret(secKey)
	if err != nil {
		return "", "", err
	}
	return cid, csec, nil
}

// StartAuth builds the provider authorization URL with PKCE and returns (authURL, stateToken).
func (m *OAuthManager) StartAuth(providerID, origin string) (string, string, error) {
	p, ok := m.providers[providerID]
	if !ok {
		return "", "", fmt.Errorf("unknown oauth provider %q", providerID)
	}
	cid, _, err := m.clientCreds(p)
	if err != nil {
		return "", "", err
	}
	state := randomURLToken(24)
	verifier := randomURLToken(32)
	redirectURI := strings.TrimRight(origin, "/") + "/auth/oauth/" + providerID + "/callback"

	m.mu.Lock()
	now := time.Now()
	for k, v := range m.pending {
		if now.After(v.ExpiresAt) {
			delete(m.pending, k)
		}
	}
	m.pending[state] = pendingAuth{
		ProviderID:  providerID,
		Verifier:    verifier,
		RedirectURI: redirectURI,
		ExpiresAt:   now.Add(10 * time.Minute),
	}
	m.mu.Unlock()

	u, err := url.Parse(p.AuthURL)
	if err != nil {
		return "", "", err
	}
	q := u.Query()
	q.Set("response_type", "code")
	q.Set("client_id", cid)
	q.Set("redirect_uri", redirectURI)
	q.Set("state", state)
	q.Set("code_challenge", pkceChallenge(verifier))
	q.Set("code_challenge_method", "S256")
	if len(p.Scopes) > 0 {
		q.Set("scope", strings.Join(p.Scopes, " "))
	}
	u.RawQuery = q.Encode()
	return u.String(), state, nil
}

// HandleCallback validates CSRF state, exchanges the code with PKCE, and stores the encrypted token.
func (m *OAuthManager) HandleCallback(ctx context.Context, providerID, state, cookieState, code string) error {
	if state == "" || state != cookieState {
		return errors.New("invalid OAuth state (CSRF check failed)")
	}
	m.mu.Lock()
	pa, ok := m.pending[state]
	delete(m.pending, state)
	m.mu.Unlock()
	if !ok || pa.ProviderID != providerID || time.Now().After(pa.ExpiresAt) {
		return errors.New("expired or unknown OAuth login attempt")
	}
	p := m.providers[providerID]
	cid, csec, err := m.clientCreds(p)
	if err != nil {
		return err
	}
	form := url.Values{
		"grant_type":    {"authorization_code"},
		"code":          {code},
		"redirect_uri":  {pa.RedirectURI},
		"client_id":     {cid},
		"client_secret": {csec},
		"code_verifier": {pa.Verifier},
	}
	tok, err := m.exchangeToken(ctx, p.TokenURL, form)
	if err != nil {
		return err
	}
	return m.saveToken(providerID, tok)
}

func (m *OAuthManager) exchangeToken(ctx context.Context, tokenURL string, form url.Values) (storedOAuthToken, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, tokenURL, strings.NewReader(form.Encode()))
	if err != nil {
		return storedOAuthToken{}, err
	}
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	req.Header.Set("Accept", "application/json")
	res, err := m.http.Do(req)
	if err != nil {
		return storedOAuthToken{}, err
	}
	defer res.Body.Close()
	body, _ := io.ReadAll(io.LimitReader(res.Body, 256<<10))
	if res.StatusCode < 200 || res.StatusCode >= 300 {
		return storedOAuthToken{}, fmt.Errorf("oauth token exchange failed (%d)", res.StatusCode)
	}
	var resp struct {
		AccessToken  string `json:"access_token"`
		RefreshToken string `json:"refresh_token"`
		TokenType    string `json:"token_type"`
		ExpiresIn    int64  `json:"expires_in"`
	}
	if err := json.Unmarshal(body, &resp); err != nil || resp.AccessToken == "" {
		return storedOAuthToken{}, errors.New("invalid oauth token response")
	}
	tok := storedOAuthToken{
		AccessToken:  resp.AccessToken,
		RefreshToken: resp.RefreshToken,
		TokenType:    resp.TokenType,
	}
	if resp.ExpiresIn > 0 {
		tok.ExpiresAt = time.Now().UTC().Add(time.Duration(resp.ExpiresIn) * time.Second)
	}
	return tok, nil
}

func (m *OAuthManager) saveToken(providerID string, tok storedOAuthToken) error {
	raw, err := json.Marshal(tok)
	if err != nil {
		return err
	}
	ct, err := m.vault.Encrypt("oauth:"+providerID, raw)
	if err != nil {
		return err
	}
	return m.store.PutOAuthToken(providerID, ct, tok.ExpiresAt, time.Now().UTC())
}

// AccessToken returns a valid access token, using a per-provider single-flight lock
// to safely refresh expired tokens without concurrent refresh-token destruction.
func (m *OAuthManager) AccessToken(ctx context.Context, providerID string) (string, error) {
	p, ok := m.providers[providerID]
	if !ok {
		return "", fmt.Errorf("unknown oauth provider %q", providerID)
	}
	rm := m.refreshMu[providerID]
	rm.Lock()
	defer rm.Unlock()

	row, err := m.store.GetOAuthToken(providerID)
	if err != nil {
		return "", err
	}
	if row == nil {
		return "", fmt.Errorf("oauth connection %q is not connected (connect it in Setup)", p.Label)
	}
	plain, err := m.vault.Decrypt("oauth:"+providerID, row.Ciphertext)
	if err != nil {
		return "", err
	}
	var tok storedOAuthToken
	if err := json.Unmarshal(plain, &tok); err != nil {
		return "", err
	}
	if tok.ExpiresAt.IsZero() || time.Now().Add(60*time.Second).Before(tok.ExpiresAt) {
		return tok.AccessToken, nil
	}
	if tok.RefreshToken == "" {
		return "", fmt.Errorf("oauth connection %q expired; reconnect it in Setup", p.Label)
	}
	cid, csec, err := m.clientCreds(p)
	if err != nil {
		return "", err
	}
	form := url.Values{
		"grant_type":    {"refresh_token"},
		"refresh_token": {tok.RefreshToken},
		"client_id":     {cid},
		"client_secret": {csec},
	}
	fresh, err := m.exchangeToken(ctx, p.TokenURL, form)
	if err != nil {
		return "", err
	}
	if fresh.RefreshToken == "" {
		fresh.RefreshToken = tok.RefreshToken
	}
	if err := m.saveToken(providerID, fresh); err != nil {
		return "", err
	}
	return fresh.AccessToken, nil
}

// Status reports connection health without leaking token values.
func (m *OAuthManager) Status(providerID string) (connected bool, expiresAt string) {
	row, err := m.store.GetOAuthToken(providerID)
	if err != nil || row == nil {
		return false, ""
	}
	return true, row.ExpiresAt
}

// Disconnect removes a stored OAuth token.
func (m *OAuthManager) Disconnect(providerID string) error {
	return m.store.DeleteOAuthToken(providerID)
}

// Client returns an *http.Client that injects refreshed Bearer tokens automatically.
func (m *OAuthManager) Client(providerID string) (*http.Client, error) {
	if _, ok := m.providers[providerID]; !ok {
		return nil, fmt.Errorf("unknown oauth provider %q", providerID)
	}
	return &http.Client{
		Timeout: 30 * time.Second,
		Transport: &oauthTransport{
			mgr:        m,
			providerID: providerID,
			base:       http.DefaultTransport,
		},
	}, nil
}

type oauthTransport struct {
	mgr        *OAuthManager
	providerID string
	base       http.RoundTripper
}

func (t *oauthTransport) RoundTrip(req *http.Request) (*http.Response, error) {
	tok, err := t.mgr.AccessToken(req.Context(), t.providerID)
	if err != nil {
		return nil, err
	}
	clone := req.Clone(req.Context())
	clone.Header.Set("Authorization", "Bearer "+tok)
	return t.base.RoundTrip(clone)
}
