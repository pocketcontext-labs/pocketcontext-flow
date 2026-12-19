package flow

import (
	"crypto/rand"
	"crypto/sha256"
	"crypto/subtle"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"html"
	"io"
	"net"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"
	"unicode"
)

const (
	mcpOAuthScope           = "flow"
	mcpOAuthAccessLifetime  = 10 * time.Minute
	mcpOAuthRefreshLifetime = 30 * 24 * time.Hour
	mcpOAuthMaxClients      = 256
	mcpOAuthMaxGrants       = 100
	mcpOAuthMaxAccess       = 2000
	mcpOAuthMaxCodes        = 200
)

type mcpOAuthClient struct {
	ID         string   `json:"client_id"`
	Name       string   `json:"client_name"`
	Redirects  []string `json:"redirect_uris"`
	Created    int64    `json:"created"`
	Method     string   `json:"method"`
	SecretHash string   `json:"secret_hash,omitempty"`
}

type mcpOAuthGrant struct {
	ID          string `json:"id"`
	Client      string `json:"client"`
	User        string `json:"user"`
	RefreshHash string `json:"refresh_hash"`
	Created     int64  `json:"created"`
	Expires     int64  `json:"expires"`
}

type mcpOAuthAccess struct {
	Grant   string `json:"grant"`
	Expires int64  `json:"expires"`
}

type mcpOAuthState struct {
	Version     int                       `json:"version"`
	Clients     map[string]mcpOAuthClient `json:"clients"`
	Grants      map[string]mcpOAuthGrant  `json:"grants"`
	Access      map[string]mcpOAuthAccess `json:"access"`
	UsedRefresh map[string]mcpOAuthAccess `json:"used_refresh"`
}

type mcpOAuthCode struct {
	Client    string
	Redirect  string
	Challenge string
	User      string
	Expires   time.Time
}

type mcpOAuthServer struct {
	mu    sync.Mutex
	path  string
	state mcpOAuthState
	codes map[string]mcpOAuthCode
	nowFn func() time.Time
}

func newMCPOAuthServer(dataDir string) *mcpOAuthServer {
	o := &mcpOAuthServer{
		path: filepath.Join(dataDir, "mcp-oauth.json"),
		state: mcpOAuthState{
			Version:     1,
			Clients:     map[string]mcpOAuthClient{},
			Grants:      map[string]mcpOAuthGrant{},
			Access:      map[string]mcpOAuthAccess{},
			UsedRefresh: map[string]mcpOAuthAccess{},
		},
		codes: map[string]mcpOAuthCode{},
		nowFn: func() time.Time { return time.Now().UTC() },
	}
	if dataDir != "" {
		if raw, err := os.ReadFile(o.path); err == nil && len(raw) <= 16<<20 {
			var loaded mcpOAuthState
			if json.Unmarshal(raw, &loaded) == nil && loaded.Version == 1 {
				if loaded.Clients == nil {
					loaded.Clients = map[string]mcpOAuthClient{}
				}
				if loaded.Grants == nil {
					loaded.Grants = map[string]mcpOAuthGrant{}
				}
				if loaded.Access == nil {
					loaded.Access = map[string]mcpOAuthAccess{}
				}
				if loaded.UsedRefresh == nil {
					loaded.UsedRefresh = map[string]mcpOAuthAccess{}
				}
				o.state = loaded
			}
		}
	}
	return o
}

func (o *mcpOAuthServer) now() time.Time {
	if o.nowFn != nil {
		return o.nowFn()
	}
	return time.Now().UTC()
}

func mcpOAuthHash(s string) string {
	h := sha256.Sum256([]byte(s))
	return hex.EncodeToString(h[:])
}

func mcpRandomHex(nBytes int) string {
	b := make([]byte, nBytes)
	_, _ = rand.Read(b)
	return hex.EncodeToString(b)
}

func (o *mcpOAuthServer) mutateLocked(fn func(*mcpOAuthState) error) error {
	encoded, err := json.Marshal(o.state)
	if err != nil {
		return err
	}
	var next mcpOAuthState
	if err := json.Unmarshal(encoded, &next); err != nil {
		return err
	}
	nowUnix := o.now().Unix()
	for hash, a := range next.Access {
		if a.Expires <= nowUnix {
			delete(next.Access, hash)
		}
	}
	for hash, a := range next.UsedRefresh {
		if a.Expires <= nowUnix {
			delete(next.UsedRefresh, hash)
		}
	}
	for id, g := range next.Grants {
		if g.Expires <= nowUnix {
			delete(next.Grants, id)
		}
	}
	for hash, a := range next.Access {
		if _, ok := next.Grants[a.Grant]; !ok {
			delete(next.Access, hash)
		}
	}
	for hash, a := range next.UsedRefresh {
		if _, ok := next.Grants[a.Grant]; !ok {
			delete(next.UsedRefresh, hash)
		}
	}

	if err := fn(&next); err != nil {
		return err
	}

	// Prune stale unused clients older than 24h.
	for id, c := range next.Clients {
		if c.Created+86400 > nowUnix {
			continue
		}
		used := false
		for _, g := range next.Grants {
			if g.Client == id {
				used = true
				break
			}
		}
		if !used {
			for _, code := range o.codes {
				if code.Client == id && code.Expires.After(o.now()) {
					used = true
					break
				}
			}
		}
		if !used {
			delete(next.Clients, id)
		}
	}
	for hash, a := range next.Access {
		if _, ok := next.Grants[a.Grant]; !ok {
			delete(next.Access, hash)
		}
	}
	for hash, a := range next.UsedRefresh {
		if _, ok := next.Grants[a.Grant]; !ok {
			delete(next.UsedRefresh, hash)
		}
	}

	if o.path != "" {
		out, err := json.Marshal(next)
		if err != nil {
			return err
		}
		dir := filepath.Dir(o.path)
		f, err := os.CreateTemp(dir, ".mcp-oauth-*")
		if err != nil {
			return err
		}
		tmp := f.Name()
		defer os.Remove(tmp)
		if err = f.Chmod(0600); err == nil {
			_, err = f.Write(out)
		}
		if err == nil {
			err = f.Sync()
		}
		if closeErr := f.Close(); err == nil {
			err = closeErr
		}
		if err == nil {
			err = os.Rename(tmp, o.path)
		}
		if err != nil {
			return err
		}
	}
	o.state = next
	return nil
}

func (o *mcpOAuthServer) verifyAccessToken(token string) (string, bool) {
	if token == "" {
		return "", false
	}
	hash := mcpOAuthHash(token)
	o.mu.Lock()
	defer o.mu.Unlock()
	a, ok := o.state.Access[hash]
	if !ok || a.Expires <= o.now().Unix() {
		return "", false
	}
	g, ok := o.state.Grants[a.Grant]
	if !ok || g.Expires <= o.now().Unix() {
		return "", false
	}
	return g.User, true
}

type mcpConnectedApp struct {
	ID      string `json:"id"`
	Name    string `json:"name"`
	Created int64  `json:"created"`
	Expires int64  `json:"expires"`
}

func (o *mcpOAuthServer) listConnections() []mcpConnectedApp {
	o.mu.Lock()
	defer o.mu.Unlock()
	nowUnix := o.now().Unix()
	out := make([]mcpConnectedApp, 0, len(o.state.Grants))
	for _, g := range o.state.Grants {
		if g.Expires <= nowUnix {
			continue
		}
		name := o.state.Clients[g.Client].Name
		if name == "" {
			name = "MCP client"
		}
		out = append(out, mcpConnectedApp{
			ID:      g.ID,
			Name:    name,
			Created: g.Created,
			Expires: g.Expires,
		})
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Created > out[j].Created })
	return out
}

func (o *mcpOAuthServer) revokeConnection(grantID string) (bool, error) {
	o.mu.Lock()
	defer o.mu.Unlock()
	if _, ok := o.state.Grants[grantID]; !ok {
		return false, nil
	}
	err := o.mutateLocked(func(st *mcpOAuthState) error {
		delete(st.Grants, grantID)
		for k, a := range st.Access {
			if a.Grant == grantID {
				delete(st.Access, k)
			}
		}
		for k, a := range st.UsedRefresh {
			if a.Grant == grantID {
				delete(st.UsedRefresh, k)
			}
		}
		return nil
	})
	return err == nil, err
}

func (s *httpServer) mcpOrigin(r *http.Request) string {
	if !s.local && s.auth.origin != "" {
		return strings.TrimRight(s.auth.origin, "/")
	}
	scheme := "http"
	if r.TLS != nil || strings.EqualFold(r.Header.Get("X-Forwarded-Proto"), "https") {
		scheme = "https"
	}
	host := r.Host
	if host == "" {
		host = "127.0.0.1:8080"
	}
	return scheme + "://" + host
}

func (s *httpServer) isMCPOAuthRoute(p string) bool {
	switch p {
	case "/.well-known/oauth-protected-resource",
		"/.well-known/oauth-protected-resource/mcp",
		"/.well-known/oauth-authorization-server",
		"/oauth/app.js",
		"/oauth/register",
		"/oauth/authorize",
		"/oauth/token",
		"/oauth/revoke":
		return true
	}
	return false
}

func (s *httpServer) handleMCPOAuth(w http.ResponseWriter, r *http.Request, p string) {
	w.Header().Set("Cache-Control", "no-store")
	w.Header().Set("Referrer-Policy", "no-referrer")
	w.Header().Set("X-Frame-Options", "DENY")
	origin := s.mcpOrigin(r)

	switch p {
	case "/.well-known/oauth-protected-resource", "/.well-known/oauth-protected-resource/mcp":
		if r.Method != http.MethodGet {
			writeMCPOAuthError(w, http.StatusMethodNotAllowed, "invalid_request", "GET required")
			return
		}
		writeJSON(w, http.StatusOK, map[string]any{
			"resource":                 origin + "/mcp",
			"authorization_servers":    []string{origin},
			"scopes_supported":         []string{mcpOAuthScope},
			"bearer_methods_supported": []string{"header"},
			"resource_name":            s.app.Name,
		})
	case "/.well-known/oauth-authorization-server":
		if r.Method != http.MethodGet {
			writeMCPOAuthError(w, http.StatusMethodNotAllowed, "invalid_request", "GET required")
			return
		}
		writeJSON(w, http.StatusOK, map[string]any{
			"issuer":                                origin,
			"authorization_endpoint":                origin + "/oauth/authorize",
			"token_endpoint":                        origin + "/oauth/token",
			"registration_endpoint":                 origin + "/oauth/register",
			"revocation_endpoint":                   origin + "/oauth/revoke",
			"response_types_supported":              []string{"code"},
			"grant_types_supported":                 []string{"authorization_code", "refresh_token"},
			"token_endpoint_auth_methods_supported": []string{"none", "client_secret_basic", "client_secret_post"},
			"code_challenge_methods_supported":      []string{"S256"},
			"scopes_supported":                      []string{mcpOAuthScope},
		})
	case "/oauth/app.js":
		if r.Method != http.MethodGet {
			writeMCPOAuthError(w, http.StatusMethodNotAllowed, "invalid_request", "GET required")
			return
		}
		w.Header().Set("Content-Type", "text/javascript; charset=utf-8")
		w.WriteHeader(http.StatusOK)
		_, _ = io.WriteString(w, mcpOAuthConsentScript)
	case "/oauth/register":
		if r.Method != http.MethodPost {
			writeMCPOAuthError(w, http.StatusMethodNotAllowed, "invalid_request", "POST required")
			return
		}
		s.handleMCPOAuthRegister(w, r)
	case "/oauth/authorize":
		if r.Method != http.MethodGet && r.Method != http.MethodPost {
			writeMCPOAuthError(w, http.StatusMethodNotAllowed, "invalid_request", "GET or POST required")
			return
		}
		s.handleMCPOAuthAuthorize(w, r)
	case "/oauth/token":
		if r.Method != http.MethodPost {
			writeMCPOAuthError(w, http.StatusMethodNotAllowed, "invalid_request", "POST required")
			return
		}
		s.handleMCPOAuthToken(w, r)
	case "/oauth/revoke":
		if r.Method != http.MethodPost {
			writeMCPOAuthError(w, http.StatusMethodNotAllowed, "invalid_request", "POST required")
			return
		}
		s.handleMCPOAuthRevoke(w, r)
	default:
		http.NotFound(w, r)
	}
}

func writeMCPOAuthError(w http.ResponseWriter, status int, code, desc string) {
	writeJSON(w, status, map[string]string{
		"error":             code,
		"error_description": desc,
	})
}

func decodeSingleJSON(r *http.Request, dst any) error {
	if !strings.HasPrefix(r.Header.Get("Content-Type"), "application/json") {
		return errors.New("JSON required")
	}
	dec := json.NewDecoder(io.LimitReader(r.Body, 32<<10))
	if err := dec.Decode(dst); err != nil {
		return err
	}
	if dec.Decode(new(any)) != io.EOF {
		return errors.New("one JSON value required")
	}
	return nil
}

func validateMCPOAuthRedirect(raw string) string {
	u, err := url.Parse(raw)
	if err != nil || raw == "" || len(raw) > 2048 || u.Scheme == "" || u.User != nil || u.Opaque != "" ||
		strings.ContainsAny(raw, "\\#*") ||
		strings.IndexFunc(raw, func(r rune) bool { return unicode.IsControl(r) || unicode.IsSpace(r) }) >= 0 {
		return "malformed callback URI"
	}
	decoded, err := url.PathUnescape(raw)
	if err != nil || strings.Contains(decoded, "\\") || strings.IndexFunc(decoded, unicode.IsControl) >= 0 {
		return "malformed callback URI"
	}
	if u.Host == "" && strings.HasPrefix(raw[strings.IndexByte(raw, ':')+1:], "//") {
		return "empty callback authority"
	}
	if u.Scheme == "http" && (u.Hostname() == "127.0.0.1" || u.Hostname() == "::1" || u.Hostname() == "localhost") {
		host := u.Hostname()
		if host == "::1" {
			host = "[::1]"
		}
		if u.Port() != "" {
			host += ":" + u.Port()
		}
		if u.Host != host {
			return "invalid loopback callback authority"
		}
		if u.Port() == "" {
			if !strings.HasSuffix(u.Host, ":") {
				return ""
			}
		} else if port, err := strconv.Atoi(u.Port()); err == nil && port > 0 && port <= 65535 {
			return ""
		}
		return "invalid loopback callback port"
	}
	if u.Scheme == "http" {
		return "HTTP callbacks require loopback or localhost"
	}
	if u.Scheme == "https" {
		host := strings.ToLower(u.Hostname())
		if host == "localhost" || !strings.Contains(host, ".") || strings.HasSuffix(host, ".localhost") ||
			net.ParseIP(host) != nil || strings.HasSuffix(u.Host, ":") || (u.Port() != "" && u.Port() != "443") {
			return "HTTPS callbacks require a public hostname and default HTTPS port"
		}
		return ""
	}
	// Reverse-domain native app scheme without authority (RFC 8252).
	scheme := strings.ToLower(u.Scheme)
	switch scheme {
	case "javascript", "vbscript", "data", "file", "blob", "about", "intent", "ftp", "ftps", "ws", "wss", "mailto", "tel", "sms", "ssh":
		return "unsupported callback scheme"
	}
	labels := strings.Split(scheme, ".")
	if len(labels) < 2 || u.Host != "" || !strings.HasPrefix(u.Path, "/") || strings.HasPrefix(u.Path, "//") {
		return "private callback requires a reverse-domain scheme without authority"
	}
	for _, lbl := range labels {
		if lbl == "" || lbl[0] < 'a' || lbl[0] > 'z' || strings.HasSuffix(lbl, "-") {
			return "invalid reverse-domain callback scheme"
		}
		for _, ch := range lbl {
			if !(ch >= 'a' && ch <= 'z' || ch >= '0' && ch <= '9' || ch == '-') {
				return "invalid reverse-domain callback scheme"
			}
		}
	}
	return ""
}

func (s *httpServer) handleMCPOAuthRegister(w http.ResponseWriter, r *http.Request) {
	var in struct {
		Name          string   `json:"client_name"`
		Redirects     []string `json:"redirect_uris"`
		Method        string   `json:"token_endpoint_auth_method"`
		GrantTypes    []string `json:"grant_types"`
		ResponseTypes []string `json:"response_types"`
	}
	if decodeSingleJSON(r, &in) != nil || len(in.Redirects) == 0 || len(in.Redirects) > 8 ||
		len(in.Name) > 120 || strings.IndexFunc(in.Name, unicode.IsControl) >= 0 ||
		(in.Method != "" && in.Method != "none" && in.Method != "client_secret_basic" && in.Method != "client_secret_post") {
		writeMCPOAuthError(w, http.StatusBadRequest, "invalid_client_metadata", "Use supported exact callback URIs and client authentication.")
		return
	}
	for i, redir := range in.Redirects {
		if reason := validateMCPOAuthRedirect(redir); reason != "" {
			writeMCPOAuthError(w, http.StatusBadRequest, "invalid_redirect_uri", fmt.Sprintf("redirect_uris[%d]: %s", i, reason))
			return
		}
	}
	for _, g := range in.GrantTypes {
		if g != "authorization_code" && g != "refresh_token" {
			writeMCPOAuthError(w, http.StatusBadRequest, "invalid_client_metadata", "Unsupported grant type.")
			return
		}
	}
	for _, rt := range in.ResponseTypes {
		if rt != "code" {
			writeMCPOAuthError(w, http.StatusBadRequest, "invalid_client_metadata", "Only response_type code is supported.")
			return
		}
	}
	if strings.TrimSpace(in.Name) == "" {
		in.Name = "MCP client"
	}
	if in.Method == "" {
		in.Method = "client_secret_basic"
	}
	var secret string
	c := mcpOAuthClient{
		ID:        mcpRandomHex(24),
		Name:      strings.TrimSpace(in.Name),
		Redirects: in.Redirects,
		Created:   s.mcpOAuth.now().Unix(),
		Method:    in.Method,
	}
	if in.Method != "none" {
		secret = mcpRandomHex(32)
		c.SecretHash = mcpOAuthHash(secret)
	}
	s.mcpOAuth.mu.Lock()
	err := s.mcpOAuth.mutateLocked(func(st *mcpOAuthState) error {
		if len(st.Clients) >= mcpOAuthMaxClients {
			return errors.New("client limit reached")
		}
		st.Clients[c.ID] = c
		return nil
	})
	s.mcpOAuth.mu.Unlock()
	if err != nil {
		writeMCPOAuthError(w, http.StatusServiceUnavailable, "temporarily_unavailable", "Could not register client.")
		return
	}
	resp := map[string]any{
		"client_id":                  c.ID,
		"client_id_issued_at":        c.Created,
		"client_name":                c.Name,
		"redirect_uris":              c.Redirects,
		"token_endpoint_auth_method": c.Method,
		"grant_types":                []string{"authorization_code", "refresh_token"},
		"response_types":             []string{"code"},
		"scope":                      mcpOAuthScope,
	}
	if secret != "" {
		resp["client_secret"] = secret
		resp["client_secret_expires_at"] = 0
	}
	writeJSON(w, http.StatusCreated, resp)
}

func (s *httpServer) acceptsMCPResource(values url.Values, reqOrigin string) bool {
	resources, supplied := values["resource"]
	if !supplied {
		return true
	}
	if len(resources) != 1 {
		return false
	}
	want := reqOrigin + "/mcp"
	return resources[0] == want || (s.auth.origin != "" && resources[0] == strings.TrimRight(s.auth.origin, "/")+"/mcp")
}

func (s *httpServer) validateAuthQueryLocked(q url.Values, reqOrigin string) (mcpOAuthClient, error) {
	for _, key := range []string{"client_id", "redirect_uri", "response_type", "code_challenge", "code_challenge_method", "resource", "scope", "state"} {
		if len(q[key]) > 1 {
			return mcpOAuthClient{}, errors.New("duplicate authorization parameter")
		}
	}
	c, ok := s.mcpOAuth.state.Clients[q.Get("client_id")]
	if !ok {
		return c, errors.New("unknown client")
	}
	redir := q.Get("redirect_uri")
	matched := false
	for _, allowed := range c.Redirects {
		if allowed == redir {
			matched = true
			break
		}
	}
	if !matched {
		return c, errors.New("redirect_uri must exactly match a registered callback")
	}
	if q.Get("response_type") != "code" {
		return c, errors.New("response_type must be code")
	}
	if !s.acceptsMCPResource(q, reqOrigin) {
		return c, errors.New("resource must be this MCP endpoint")
	}
	if q.Get("code_challenge_method") != "S256" {
		return c, errors.New("code_challenge_method must be S256")
	}
	challenge, err := base64.RawURLEncoding.DecodeString(q.Get("code_challenge"))
	if err != nil || len(challenge) != 32 || len(q.Get("code_challenge")) != 43 {
		return c, errors.New("code_challenge must be a 43-character base64url-encoded SHA-256 hash")
	}
	if len(q.Get("state")) > 2048 {
		return c, errors.New("state must not exceed 2048 bytes")
	}
	if scope := q.Get("scope"); scope != "" && scope != mcpOAuthScope {
		return c, errors.New("scope is not supported")
	}
	return c, nil
}

func (s *httpServer) handleMCPOAuthAuthorize(w http.ResponseWriter, r *http.Request) {
	reqOrigin := s.mcpOrigin(r)
	s.mcpOAuth.mu.Lock()
	c, err := s.validateAuthQueryLocked(r.URL.Query(), reqOrigin)
	s.mcpOAuth.mu.Unlock()
	if err != nil {
		writeMCPOAuthError(w, http.StatusBadRequest, "invalid_request", err.Error())
		return
	}

	email, signedIn := s.auth.Authenticate(r)
	if r.Method == http.MethodGet {
		s.renderMCPOAuthConsentPage(w, r, c, email, signedIn)
		return
	}

	// POST /oauth/authorize — requires authenticated owner session and same origin.
	if !s.auth.checkOrigin(r) {
		writeMCPOAuthError(w, http.StatusForbidden, "access_denied", "Invalid request origin.")
		return
	}
	if !signedIn {
		writeMCPOAuthError(w, http.StatusUnauthorized, "login_required", "Sign in first to authorize this assistant.")
		return
	}

	approve := false
	wantJSON := strings.HasPrefix(r.Header.Get("Content-Type"), "application/json")
	if wantJSON {
		var in struct {
			Approve bool `json:"approve"`
		}
		if err := decodeSingleJSON(r, &in); err != nil {
			writeMCPOAuthError(w, http.StatusBadRequest, "invalid_request", "JSON approval required.")
			return
		}
		approve = in.Approve
	} else {
		if err := r.ParseForm(); err != nil {
			writeMCPOAuthError(w, http.StatusBadRequest, "invalid_request", "Invalid form submission.")
			return
		}
		approve = r.PostForm.Get("decision") == "approve" || r.PostForm.Get("approve") == "true"
	}

	q := r.URL.Query()
	target, _ := url.Parse(q.Get("redirect_uri"))
	params := target.Query()
	if st := q.Get("state"); st != "" {
		params.Set("state", st)
	}

	if !approve {
		params.Set("error", "access_denied")
	} else {
		s.mcpOAuth.mu.Lock()
		now := s.mcpOAuth.now()
		for k, code := range s.mcpOAuth.codes {
			if !now.Before(code.Expires) {
				delete(s.mcpOAuth.codes, k)
			}
		}
		if len(s.mcpOAuth.codes) >= mcpOAuthMaxCodes {
			s.mcpOAuth.mu.Unlock()
			writeMCPOAuthError(w, http.StatusServiceUnavailable, "temporarily_unavailable", "Too many pending authorizations.")
			return
		}
		code := mcpRandomHex(32)
		s.mcpOAuth.codes[mcpOAuthHash(code)] = mcpOAuthCode{
			Client:    c.ID,
			Redirect:  q.Get("redirect_uri"),
			Challenge: q.Get("code_challenge"),
			User:      email,
			Expires:   now.Add(2 * time.Minute),
		}
		s.mcpOAuth.mu.Unlock()
		params.Set("code", code)
	}

	target.RawQuery = params.Encode()
	if wantJSON {
		writeJSON(w, http.StatusOK, map[string]string{"redirect": target.String()})
		return
	}
	http.Redirect(w, r, target.String(), http.StatusFound)
}

const mcpOAuthConsentScript = `"use strict";
(function () {
  function setButtonsDisabled(disabled) {
    document.querySelectorAll("button[data-oauth-btn]").forEach(function (b) {
      b.disabled = disabled;
    });
  }
  function sendDecision(approve) {
    var errEl = document.getElementById("err");
    setButtonsDisabled(true);
    if (errEl) {
      errEl.hidden = true;
      errEl.textContent = "";
    }
    fetch(window.location.pathname + window.location.search, {
      method: "POST",
      credentials: "same-origin",
      headers: { "Content-Type": "application/json" },
      body: JSON.stringify({ approve: approve })
    })
      .then(function (res) {
        return res.json().then(function (data) {
          return { ok: res.ok, data: data };
        });
      })
      .then(function (r) {
        if (r.ok && r.data && r.data.redirect) {
          window.location.assign(r.data.redirect);
          return;
        }
        throw new Error(
          (r.data && (r.data.error_description || r.data.error)) ||
            "Authorization failed."
        );
      })
      .catch(function (e) {
        setButtonsDisabled(false);
        if (errEl) {
          errEl.hidden = false;
          errEl.textContent =
            (e && e.message) || "Could not complete authorization.";
        }
      });
  }
  function goSignIn(target) {
    try {
      sessionStorage.setItem(
        "flow.post_login_redirect",
        window.location.pathname + window.location.search
      );
    } catch (e) {}
    window.location.assign(target);
  }
  var approveBtn = document.getElementById("approve-btn");
  if (approveBtn) {
    approveBtn.addEventListener("click", function () {
      sendDecision(true);
    });
  }
  var denyBtn = document.getElementById("deny-btn");
  if (denyBtn) {
    denyBtn.addEventListener("click", function () {
      sendDecision(false);
    });
  }
  var dropBtn = document.getElementById("signin-drop-btn");
  if (dropBtn) {
    dropBtn.addEventListener("click", function () {
      goSignIn("/api/drop/sign-in");
    });
  }
  var emailBtn = document.getElementById("signin-email-btn");
  if (emailBtn) {
    emailBtn.addEventListener("click", function () {
      goSignIn("/");
    });
  }
})();
`

func (s *httpServer) renderMCPOAuthConsentPage(w http.ResponseWriter, r *http.Request, c mcpOAuthClient, email string, signedIn bool) {
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	w.Header().Set("Referrer-Policy", "same-origin")
	w.Header().Set("Content-Security-Policy", "default-src 'none'; style-src 'unsafe-inline'; script-src 'self'; connect-src 'self'; frame-ancestors 'none'; base-uri 'none'; form-action 'self'")
	appName := html.EscapeString(s.app.Name)
	clientName := html.EscapeString(c.Name)
	redirHost := html.EscapeString(r.URL.Query().Get("redirect_uri"))
	ssoEnabled := s.auth.identity != nil

	var body string
	if signedIn {
		ownerLine := ""
		if email != "" {
			safeEmail := strings.ReplaceAll(html.EscapeString(email), "@", "&#64;")
			ownerLine = fmt.Sprintf(`<p class="meta">Signed in as <!--email_off--><strong>%s</strong><!--/email_off--></p>`, safeEmail)
		}
		body = fmt.Sprintf(`
      <div class="badge">MCP Authorization</div>
      <h1>Allow %s to access %s?</h1>
      %s
      <p class="desc">This assistant will be able to inspect runs and logs, start or replay runs, decide approvals, update live settings, and configure or test write-only secrets (secret values are never readable).</p>
      <div class="callback">Callback: <code>%s</code></div>
      <p id="err" class="err" hidden></p>
      <div class="actions">
        <button type="button" id="approve-btn" data-oauth-btn="1" class="btn btn-primary">Allow access</button>
        <button type="button" id="deny-btn" data-oauth-btn="1" class="btn btn-secondary">Deny</button>
      </div>
      <p class="foot">You can disconnect this assistant anytime from <strong>AI &amp; MCP</strong> inside %s.</p>
    `, clientName, appName, ownerLine, redirHost, appName)
	} else {
		ssoBtn := ""
		if ssoEnabled {
			ssoBtn = `<button type="button" id="signin-drop-btn" data-oauth-btn="1" class="btn btn-primary">Sign in with Drop</button>`
		}
		emailBtnClass := "btn btn-secondary"
		if !ssoEnabled {
			emailBtnClass = "btn btn-primary"
		}
		body = fmt.Sprintf(`
      <div class="badge">Sign in required</div>
      <h1>Sign in to authorize %s</h1>
      <p class="desc">Sign in to <strong>%s</strong> first. Once signed in, you’ll return straight here to approve or deny access.</p>
      <div class="actions-col">
        %s
        <button type="button" id="signin-email-btn" data-oauth-btn="1" class="%s">Sign in with 6-digit email code</button>
      </div>
    `, clientName, appName, ssoBtn, emailBtnClass)
	}

	page := fmt.Sprintf(`<!doctype html>
<html lang="en">
<head>
<meta charset="utf-8" />
<meta name="viewport" content="width=device-width, initial-scale=1" />
<title>Authorize %s — %s</title>
<style>
  :root { color-scheme: light dark; --bg: #f8f9fa; --card: #ffffff; --border: #e2e6ea; --text: #182026; --muted: #5c6b77; --accent: #275d45; --accent-hover: #1f4c38; --accent-text: #ffffff; --soft: #e9f2ee; }
  @media (prefers-color-scheme: dark) { :root { --bg: #111518; --card: #181d21; --border: #2c353d; --text: #eef2f5; --muted: #98a6b3; --accent: #4c9a76; --accent-hover: #5db089; --accent-text: #0c1712; --soft: #1a2d24; } }
  * { box-sizing: border-box; }
  body { margin: 0; min-height: 100dvh; display: grid; place-items: center; padding: 1.5rem; background: var(--bg); color: var(--text); font-family: Inter, ui-sans-serif, -apple-system, BlinkMacSystemFont, "Segoe UI", Roboto, sans-serif; }
  .card { width: min(440px, 100%%); background: var(--card); border: 1px solid var(--border); border-radius: 14px; padding: 1.75rem; display: flex; flex-direction: column; gap: 1rem; box-shadow: 0 12px 32px rgba(0,0,0,0.08); }
  .brand { display: inline-flex; align-items: center; gap: 0.5rem; font-weight: 700; font-size: 0.9rem; letter-spacing: -0.01em; color: var(--accent); line-height: 1.2; }
  .brand svg { display: block; flex-shrink: 0; }
  .badge { width: fit-content; padding: 0.2rem 0.6rem; border-radius: 999px; font-size: 0.72rem; font-weight: 600; background: var(--soft); color: var(--accent); }
  h1 { margin: 0; font-size: 1.25rem; line-height: 1.3; letter-spacing: -0.02em; }
  .meta, .desc, .foot { margin: 0; font-size: 0.875rem; line-height: 1.55; color: var(--muted); }
  .meta strong, .desc strong, .foot strong { color: var(--text); }
  .callback { font-size: 0.75rem; color: var(--muted); background: var(--bg); border: 1px solid var(--border); border-radius: 8px; padding: 0.55rem 0.75rem; word-break: break-all; }
  .callback code { font-family: ui-monospace, SFMono-Regular, Menlo, Consolas, monospace; color: var(--text); }
  .actions { display: flex; gap: 0.65rem; flex-wrap: wrap; padding-top: 0.25rem; }
  .actions-col { display: flex; flex-direction: column; gap: 0.65rem; padding-top: 0.25rem; }
  .btn { display: inline-flex; align-items: center; justify-content: center; border-radius: 8px; padding: 0.65rem 1rem; font-size: 0.875rem; font-weight: 600; cursor: pointer; border: 1px solid transparent; transition: background-color 140ms ease; }
  .btn:disabled { opacity: 0.55; cursor: not-allowed; }
  .btn-primary { background: var(--accent); color: var(--accent-text); flex: 1; }
  .btn-primary:hover:not(:disabled) { background: var(--accent-hover); }
  .btn-secondary { background: var(--card); color: var(--text); border-color: var(--border); }
  .btn-secondary:hover:not(:disabled) { background: var(--bg); }
  .foot { font-size: 0.75rem; border-top: 1px solid var(--border); padding-top: 0.85rem; }
  .err { margin: 0; font-size: 0.8125rem; color: #b42318; background: #fef3f2; border-radius: 8px; padding: 0.55rem 0.75rem; }
</style>
<script src="/oauth/app.js" data-cfasync="false" defer></script>
</head>
<body>
  <main class="card">
    <div class="brand"><svg xmlns="http://www.w3.org/2000/svg" viewBox="0 0 32 32" width="22" height="22" aria-hidden="true"><rect x="2" y="2" width="28" height="28" rx="8" fill="var(--accent)" /><circle cx="10" cy="10" r="3" fill="var(--accent-text)" /><circle cx="22" cy="10" r="3" fill="var(--accent-text)" opacity="0.72" /><circle cx="22" cy="22" r="3" fill="var(--accent-text)" /><path d="M13 10h6M10 13v5a4 4 0 0 0 4 4h5" stroke="var(--accent-text)" stroke-width="2.2" fill="none" stroke-linecap="round" /></svg><span>PocketContext Flow</span></div>
    %s
  </main>
</body>
</html>`, clientName, appName, body)

	w.WriteHeader(http.StatusOK)
	_, _ = io.WriteString(w, page)
}

func validPKCEVerifier(s string) bool {
	if len(s) < 43 || len(s) > 128 {
		return false
	}
	for _, c := range s {
		if !(c >= 'a' && c <= 'z' || c >= 'A' && c <= 'Z' || c >= '0' && c <= '9' || strings.ContainsRune("-._~", c)) {
			return false
		}
	}
	return true
}

func (s *httpServer) authenticateMCPOAuthClientLocked(r *http.Request) (mcpOAuthClient, error) {
	f := r.PostForm
	if len(f["client_id"]) > 1 || len(f["client_secret"]) > 1 {
		return mcpOAuthClient{}, errors.New("duplicate client credentials")
	}
	id, secret := f.Get("client_id"), f.Get("client_secret")
	method := "none"
	if r.Header.Get("Authorization") != "" {
		basicID, basicSecret, ok := r.BasicAuth()
		if !ok || secret != "" {
			return mcpOAuthClient{}, errors.New("invalid client authentication")
		}
		var err error
		if basicID, err = url.QueryUnescape(basicID); err != nil {
			return mcpOAuthClient{}, err
		}
		if basicSecret, err = url.QueryUnescape(basicSecret); err != nil {
			return mcpOAuthClient{}, err
		}
		if id != "" && id != basicID {
			return mcpOAuthClient{}, errors.New("conflicting client identity")
		}
		id, secret, method = basicID, basicSecret, "client_secret_basic"
	} else if secret != "" {
		method = "client_secret_post"
	}
	c, ok := s.mcpOAuth.state.Clients[id]
	if !ok || c.Method != method {
		return c, errors.New("invalid client")
	}
	if method != "none" && subtle.ConstantTimeCompare([]byte(c.SecretHash), []byte(mcpOAuthHash(secret))) != 1 {
		return c, errors.New("invalid client secret")
	}
	return c, nil
}

func (s *httpServer) handleMCPOAuthToken(w http.ResponseWriter, r *http.Request) {
	r.Body = http.MaxBytesReader(w, r.Body, 32<<10)
	if !strings.HasPrefix(r.Header.Get("Content-Type"), "application/x-www-form-urlencoded") || r.ParseForm() != nil {
		writeMCPOAuthError(w, http.StatusBadRequest, "invalid_request", "Form body required.")
		return
	}
	f := r.PostForm
	for _, key := range []string{"grant_type", "client_id", "code", "redirect_uri", "code_verifier", "resource", "refresh_token", "scope"} {
		if len(f[key]) > 1 {
			writeMCPOAuthError(w, http.StatusBadRequest, "invalid_request", "Duplicate token parameter.")
			return
		}
	}
	if scope := f.Get("scope"); scope != "" && scope != mcpOAuthScope {
		writeMCPOAuthError(w, http.StatusBadRequest, "invalid_scope", "Scope is not supported.")
		return
	}
	if !s.acceptsMCPResource(f, s.mcpOrigin(r)) {
		writeMCPOAuthError(w, http.StatusBadRequest, "invalid_target", "The resource must be this MCP endpoint.")
		return
	}

	s.mcpOAuth.mu.Lock()
	defer s.mcpOAuth.mu.Unlock()

	client, err := s.authenticateMCPOAuthClientLocked(r)
	if err != nil {
		writeMCPOAuthError(w, http.StatusUnauthorized, "invalid_client", "Unknown client.")
		return
	}

	now := s.mcpOAuth.now()
	var grant mcpOAuthGrant
	var refresh string
	var usedRefresh string
	var usedRefreshExpires int64

	switch f.Get("grant_type") {
	case "authorization_code":
		codeHash := mcpOAuthHash(f.Get("code"))
		code, ok := s.mcpOAuth.codes[codeHash]
		delete(s.mcpOAuth.codes, codeHash)
		verifier := f.Get("code_verifier")
		sum := sha256.Sum256([]byte(verifier))
		if !ok || !now.Before(code.Expires) || code.Client != client.ID || code.Redirect != f.Get("redirect_uri") ||
			!validPKCEVerifier(verifier) ||
			subtle.ConstantTimeCompare([]byte(code.Challenge), []byte(base64.RawURLEncoding.EncodeToString(sum[:]))) != 1 {
			writeMCPOAuthError(w, http.StatusBadRequest, "invalid_grant", "Invalid or expired authorization code or PKCE verifier.")
			return
		}
		refresh = mcpRandomHex(32)
		grant = mcpOAuthGrant{
			ID:          mcpRandomHex(24),
			Client:      code.Client,
			User:        code.User,
			RefreshHash: mcpOAuthHash(refresh),
			Created:     now.Unix(),
			Expires:     now.Add(mcpOAuthRefreshLifetime).Unix(),
		}
	case "refresh_token":
		refresh = f.Get("refresh_token")
		hash := mcpOAuthHash(refresh)
		if prev, ok := s.mcpOAuth.state.UsedRefresh[hash]; ok && prev.Expires > now.Unix() {
			if prior, exists := s.mcpOAuth.state.Grants[prev.Grant]; !exists || prior.Client != client.ID {
				writeMCPOAuthError(w, http.StatusBadRequest, "invalid_grant", "Invalid refresh token.")
				return
			}
			_ = s.mcpOAuth.mutateLocked(func(st *mcpOAuthState) error {
				delete(st.Grants, prev.Grant)
				return nil
			})
			writeMCPOAuthError(w, http.StatusBadRequest, "invalid_grant", "Refresh token replay detected; reconnect.")
			return
		}
		for _, g := range s.mcpOAuth.state.Grants {
			if subtle.ConstantTimeCompare([]byte(g.RefreshHash), []byte(hash)) == 1 {
				grant = g
				break
			}
		}
		if grant.ID == "" || grant.Client != client.ID || grant.Expires <= now.Unix() || grant.Created+365*86400 <= now.Unix() {
			writeMCPOAuthError(w, http.StatusBadRequest, "invalid_grant", "Invalid or expired refresh token.")
			return
		}
		if client.Method == "none" {
			usedRefresh = hash
			usedRefreshExpires = grant.Expires
			refresh = mcpRandomHex(32)
			grant.RefreshHash = mcpOAuthHash(refresh)
		}
		maxExp := grant.Created + 365*86400
		nextExp := now.Add(mcpOAuthRefreshLifetime).Unix()
		if nextExp > maxExp {
			nextExp = maxExp
		}
		grant.Expires = nextExp
	default:
		writeMCPOAuthError(w, http.StatusBadRequest, "unsupported_grant_type", "Use authorization_code or refresh_token.")
		return
	}

	access := mcpRandomHex(32)
	err = s.mcpOAuth.mutateLocked(func(st *mcpOAuthState) error {
		if _, exists := st.Grants[grant.ID]; !exists && len(st.Grants) >= mcpOAuthMaxGrants {
			return errors.New("connection limit reached")
		}
		if len(st.Access) >= mcpOAuthMaxAccess {
			return errors.New("access token limit reached")
		}
		if usedRefresh != "" {
			st.UsedRefresh[usedRefresh] = mcpOAuthAccess{Grant: grant.ID, Expires: usedRefreshExpires}
		}
		st.Grants[grant.ID] = grant
		st.Access[mcpOAuthHash(access)] = mcpOAuthAccess{Grant: grant.ID, Expires: now.Add(mcpOAuthAccessLifetime).Unix()}
		return nil
	})
	if err != nil {
		writeMCPOAuthError(w, http.StatusServiceUnavailable, "temporarily_unavailable", "Could not save authorization.")
		return
	}

	writeJSON(w, http.StatusOK, map[string]any{
		"access_token":  access,
		"token_type":    "Bearer",
		"expires_in":    int(mcpOAuthAccessLifetime.Seconds()),
		"refresh_token": refresh,
		"scope":         mcpOAuthScope,
	})
}

func (s *httpServer) handleMCPOAuthRevoke(w http.ResponseWriter, r *http.Request) {
	r.Body = http.MaxBytesReader(w, r.Body, 32<<10)
	if !strings.HasPrefix(r.Header.Get("Content-Type"), "application/x-www-form-urlencoded") || r.ParseForm() != nil {
		writeMCPOAuthError(w, http.StatusBadRequest, "invalid_request", "Form body required.")
		return
	}
	if len(r.PostForm["token"]) != 1 {
		writeMCPOAuthError(w, http.StatusBadRequest, "invalid_request", "One token is required.")
		return
	}
	hash := mcpOAuthHash(r.PostForm.Get("token"))

	s.mcpOAuth.mu.Lock()
	defer s.mcpOAuth.mu.Unlock()

	client, err := s.authenticateMCPOAuthClientLocked(r)
	if err != nil {
		writeMCPOAuthError(w, http.StatusUnauthorized, "invalid_client", "Client authentication required.")
		return
	}
	_ = s.mcpOAuth.mutateLocked(func(st *mcpOAuthState) error {
		for id, g := range st.Grants {
			if g.Client == client.ID && g.RefreshHash == hash {
				delete(st.Grants, id)
			}
		}
		if a, ok := st.Access[hash]; ok {
			if g, exists := st.Grants[a.Grant]; exists && g.Client == client.ID {
				delete(st.Grants, a.Grant)
			}
		}
		return nil
	})
	writeJSON(w, http.StatusOK, map[string]any{})
}
