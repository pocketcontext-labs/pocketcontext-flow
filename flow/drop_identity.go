package flow

import (
	"crypto"
	"crypto/hmac"
	"crypto/rand"
	"crypto/rsa"
	"crypto/sha256"
	"crypto/subtle"
	"crypto/x509"
	"encoding/base64"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/url"
	"strings"
	"time"
)

const (
	dropIdentityLoginPath       = "/api/drop/sign-in"
	dropIdentityLoginCookie     = "__Host-flow-identity-login"
	maxDropIdentityTokenAge     = 2 * time.Minute
	dropIdentityClockSkew       = 30 * time.Second
	dropIdentityMaxAssertionLen = 8192
)

type dropIdentityLogin struct {
	issuer      string
	authorize   *url.URL
	tokenURL    string
	redirectURL string
	host        string
	clientID    string
	subject     string
	keys        map[string]*rsa.PublicKey
	macKey      [32]byte
	client      *http.Client
	nowFn       func() time.Time
}

type dropIdentityConfigJSON struct {
	Issuer           string            `json:"issuer"`
	AuthorizationURL string            `json:"authorization_url"`
	TokenURL         string            `json:"token_url"`
	Subject          string            `json:"subject"`
	ClientID         string            `json:"client_id"`
	KeyID            string            `json:"key_id"`
	PublicKey        string            `json:"public_key"`
	Keys             map[string]string `json:"keys,omitempty"`
}

func parseDropIdentityLogin(raw, appID, origin string) (*dropIdentityLogin, error) {
	raw = strings.TrimSpace(raw)
	if raw == "" {
		return nil, nil
	}
	var cfg dropIdentityConfigJSON
	if err := json.Unmarshal([]byte(raw), &cfg); err != nil {
		return nil, errors.New("invalid DROP_IDENTITY_LOGIN JSON")
	}
	issuerURL := strictHTTPSURL(cfg.Issuer)
	authURL := strictHTTPSURL(cfg.AuthorizationURL)
	tokURL := strictHTTPSURL(cfg.TokenURL)
	callbackURL := strictHTTPSURL(strings.TrimRight(origin, "/") + "/")
	if issuerURL == nil || authURL == nil || tokURL == nil || callbackURL == nil ||
		authURL.Host != issuerURL.Host || tokURL.Host != issuerURL.Host ||
		callbackURL.Host == issuerURL.Host {
		return nil, errors.New("invalid DROP_IDENTITY_LOGIN endpoints")
	}
	clientID := strings.TrimSpace(cfg.ClientID)
	if clientID == "" {
		clientID = strings.TrimPrefix(strings.TrimSpace(appID), "d-")
	}
	if clientID == "" || strings.TrimSpace(cfg.Subject) == "" {
		return nil, errors.New("DROP_IDENTITY_LOGIN requires subject and client_id (or DROP_APP_ID)")
	}
	keys, err := parseIdentityRSAKeys(cfg.KeyID, cfg.PublicKey, cfg.Keys)
	if err != nil {
		return nil, err
	}
	var macKey [32]byte
	if _, err := rand.Read(macKey[:]); err != nil {
		return nil, err
	}
	return &dropIdentityLogin{
		issuer:      cfg.Issuer,
		authorize:   authURL,
		tokenURL:    tokURL.String(),
		redirectURL: callbackURL.String(),
		host:        callbackURL.Host,
		clientID:    clientID,
		subject:     strings.TrimSpace(cfg.Subject),
		keys:        keys,
		macKey:      macKey,
		client: &http.Client{
			Timeout: 8 * time.Second,
			CheckRedirect: func(*http.Request, []*http.Request) error {
				return http.ErrUseLastResponse
			},
		},
		nowFn: func() time.Time { return time.Now().UTC() },
	}, nil
}

func parseIdentityRSAKeys(keyID, publicKey string, extra map[string]string) (map[string]*rsa.PublicKey, error) {
	parseKey := func(raw string) (*rsa.PublicKey, error) {
		der, err := base64.StdEncoding.Strict().DecodeString(raw)
		if err != nil {
			return nil, errors.New("invalid DROP_IDENTITY_LOGIN public key encoding")
		}
		parsed, err := x509.ParsePKIXPublicKey(der)
		if err != nil {
			return nil, errors.New("invalid DROP_IDENTITY_LOGIN public key")
		}
		key, ok := parsed.(*rsa.PublicKey)
		if !ok || key.N == nil || key.N.BitLen() < 2048 {
			return nil, errors.New("DROP_IDENTITY_LOGIN requires an RSA public key of at least 2048 bits")
		}
		return key, nil
	}
	keys := make(map[string]*rsa.PublicKey, 1+len(extra))
	if keyID != "" || publicKey != "" {
		if keyID == "" || publicKey == "" {
			return nil, errors.New("DROP_IDENTITY_LOGIN requires both key_id and public_key")
		}
		k, err := parseKey(publicKey)
		if err != nil {
			return nil, err
		}
		keys[keyID] = k
	}
	if len(extra) > 8 {
		return nil, errors.New("DROP_IDENTITY_LOGIN has too many verification keys")
	}
	for id, raw := range extra {
		if id == "" || raw == "" {
			return nil, errors.New("invalid entry in DROP_IDENTITY_LOGIN keys")
		}
		k, err := parseKey(raw)
		if err != nil {
			return nil, err
		}
		if prev, ok := keys[id]; ok && !prev.Equal(k) {
			return nil, errors.New("conflicting RSA key for key_id in DROP_IDENTITY_LOGIN")
		}
		keys[id] = k
	}
	if len(keys) == 0 {
		return nil, errors.New("DROP_IDENTITY_LOGIN requires at least one RSA verification key")
	}
	return keys, nil
}

func strictHTTPSURL(raw string) *url.URL {
	u, err := url.Parse(strings.TrimSpace(raw))
	if err != nil || u.Scheme != "https" || u.Hostname() == "" || u.User != nil ||
		u.Opaque != "" || u.RawQuery != "" || u.ForceQuery || u.Fragment != "" {
		return nil
	}
	return u
}

func (d *dropIdentityLogin) signPayload(payload string) string {
	mac := hmac.New(sha256.New, d.macKey[:])
	mac.Write([]byte(payload))
	return base64.RawURLEncoding.EncodeToString(mac.Sum(nil))
}

func random43() string {
	var b [32]byte
	_, _ = rand.Read(b[:])
	return base64.RawURLEncoding.EncodeToString(b[:])
}

func identityTransactionCookie(value string, maxAge int) *http.Cookie {
	return &http.Cookie{
		Name:     dropIdentityLoginCookie,
		Value:    value,
		Path:     "/",
		Secure:   true,
		HttpOnly: true,
		SameSite: http.SameSiteLaxMode,
		MaxAge:   maxAge,
	}
}

func (a *authManager) handleIdentityLoginBegin(w http.ResponseWriter, r *http.Request) {
	if a.identity == nil || !a.requiresAuth() {
		http.NotFound(w, r)
		return
	}
	w.Header().Set("Cache-Control", "no-store")
	host := strings.TrimSuffix(r.Host, ":443")
	if host != "" && !strings.EqualFold(host, a.identity.host) {
		writeError(w, http.StatusForbidden, "Could not start sign-in.")
		return
	}
	state := random43()
	nonce := random43()
	verifier := random43()
	challenge := sha256.Sum256([]byte(verifier))

	target := *a.identity.authorize
	target.RawQuery = url.Values{
		"client_id":             {a.identity.clientID},
		"redirect_uri":          {a.identity.redirectURL},
		"response_type":         {"code"},
		"response_mode":         {"fragment"},
		"scope":                 {"openid"},
		"state":                 {state},
		"nonce":                 {nonce},
		"code_challenge_method": {"S256"},
		"code_challenge":        {base64.RawURLEncoding.EncodeToString(challenge[:])},
	}.Encode()

	payload := state + "." + nonce + "." + verifier
	http.SetCookie(w, identityTransactionCookie(payload+"."+a.identity.signPayload(payload), 300))
	http.Redirect(w, r, target.String(), http.StatusSeeOther)
}

func (a *authManager) handleIdentityLoginComplete(w http.ResponseWriter, r *http.Request) {
	if a.identity == nil || !a.requiresAuth() {
		http.NotFound(w, r)
		return
	}
	w.Header().Set("Cache-Control", "no-store")
	host := strings.TrimSuffix(r.Host, ":443")
	if (host != "" && !strings.EqualFold(host, a.identity.host)) || r.Header.Get("Origin") != a.origin {
		writeError(w, http.StatusForbidden, "Could not complete sign-in.")
		return
	}
	cookie, err := r.Cookie(dropIdentityLoginCookie)
	if err != nil {
		writeError(w, http.StatusBadRequest, "Start sign-in again.")
		return
	}
	parts := strings.Split(cookie.Value, ".")
	if len(parts) != 4 || len(parts[0]) != 43 || len(parts[1]) != 43 || len(parts[2]) != 43 || len(parts[3]) != 43 {
		writeError(w, http.StatusBadRequest, "Start sign-in again.")
		return
	}
	payload := parts[0] + "." + parts[1] + "." + parts[2]
	if !hmac.Equal([]byte(parts[3]), []byte(a.identity.signPayload(payload))) {
		writeError(w, http.StatusBadRequest, "Start sign-in again.")
		return
	}
	var form struct {
		Code  string `json:"code"`
		State string `json:"state"`
	}
	if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 4096)).Decode(&form); err != nil ||
		subtle.ConstantTimeCompare([]byte(form.State), []byte(parts[0])) != 1 ||
		form.Code == "" || len(form.Code) > 1024 {
		writeError(w, http.StatusBadRequest, "Start sign-in again.")
		return
	}
	// Consume transaction cookie immediately regardless of exchange outcome.
	http.SetCookie(w, identityTransactionCookie("", -1))

	fields := url.Values{
		"grant_type":    {"authorization_code"},
		"client_id":     {a.identity.clientID},
		"redirect_uri":  {a.identity.redirectURL},
		"code":          {form.Code},
		"code_verifier": {parts[2]},
	}
	req, err := http.NewRequestWithContext(r.Context(), http.MethodPost, a.identity.tokenURL, strings.NewReader(fields.Encode()))
	if err != nil {
		writeError(w, http.StatusInternalServerError, "Could not complete sign-in.")
		return
	}
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	res, err := a.identity.client.Do(req)
	if err != nil {
		writeError(w, http.StatusBadGateway, "Drop sign-in is temporarily unavailable. Try again or use a 6-digit email code.")
		return
	}
	defer res.Body.Close()

	var tokenRes struct {
		IDToken string `json:"id_token"`
	}
	if res.StatusCode != http.StatusOK ||
		json.NewDecoder(io.LimitReader(res.Body, 16<<10)).Decode(&tokenRes) != nil ||
		a.identity.verifyIDToken(tokenRes.IDToken, parts[1]) != nil {
		writeError(w, http.StatusForbidden, "Could not complete sign-in.")
		return
	}

	now := time.Now().UTC()
	tok := randomSessionToken()
	exp := now.Add(30 * 24 * time.Hour)
	if err := a.store.CreateSession(hashToken(tok), a.ownerEmail, exp, now); err != nil {
		writeError(w, http.StatusInternalServerError, "Could not create session.")
		return
	}
	http.SetCookie(w, &http.Cookie{
		Name:     a.cookieName(),
		Value:    tok,
		Path:     "/",
		Secure:   !a.local,
		HttpOnly: true,
		SameSite: http.SameSiteLaxMode,
		MaxAge:   int((30 * 24 * time.Hour).Seconds()),
	})
	writeJSON(w, http.StatusOK, map[string]any{
		"ok":    true,
		"email": a.ownerEmail,
	})
}

var errInvalidIdentityToken = errors.New("invalid identity token")

// verifyIDToken verifies a short-lived RS256 OIDC ID token using only the Go standard library.
func (d *dropIdentityLogin) verifyIDToken(assertion, wantNonce string) error {
	if assertion == "" || len(assertion) > dropIdentityMaxAssertionLen || wantNonce == "" {
		return errInvalidIdentityToken
	}
	parts := strings.Split(assertion, ".")
	if len(parts) != 3 {
		return errInvalidIdentityToken
	}
	headerBytes, err := base64.RawURLEncoding.Strict().DecodeString(parts[0])
	if err != nil {
		return errInvalidIdentityToken
	}
	var hdr struct {
		Alg string `json:"alg"`
		Kid string `json:"kid"`
	}
	if err := json.Unmarshal(headerBytes, &hdr); err != nil || hdr.Alg != "RS256" || hdr.Kid == "" {
		return errInvalidIdentityToken
	}
	pubKey := d.keys[hdr.Kid]
	if pubKey == nil {
		return errInvalidIdentityToken
	}
	sig, err := base64.RawURLEncoding.Strict().DecodeString(parts[2])
	if err != nil {
		return errInvalidIdentityToken
	}
	signingInput := parts[0] + "." + parts[1]
	digest := sha256.Sum256([]byte(signingInput))
	if err := rsa.VerifyPKCS1v15(pubKey, crypto.SHA256, digest[:], sig); err != nil {
		return errInvalidIdentityToken
	}

	claimsBytes, err := base64.RawURLEncoding.Strict().DecodeString(parts[1])
	if err != nil {
		return errInvalidIdentityToken
	}
	var claims struct {
		Iss   string          `json:"iss"`
		Sub   string          `json:"sub"`
		Aud   json.RawMessage `json:"aud"`
		Nonce string          `json:"nonce"`
		Exp   *int64          `json:"exp"`
		Iat   *int64          `json:"iat"`
	}
	if err := json.Unmarshal(claimsBytes, &claims); err != nil {
		return errInvalidIdentityToken
	}
	if claims.Iss != d.issuer || claims.Sub != d.subject ||
		subtle.ConstantTimeCompare([]byte(claims.Nonce), []byte(wantNonce)) != 1 {
		return errInvalidIdentityToken
	}
	if !audienceMatchesSingle(claims.Aud, d.clientID) {
		return errInvalidIdentityToken
	}
	if claims.Exp == nil || claims.Iat == nil {
		return errInvalidIdentityToken
	}
	iat := time.Unix(*claims.Iat, 0).UTC()
	exp := time.Unix(*claims.Exp, 0).UTC()
	now := d.nowFn().UTC()
	if !exp.After(iat) || exp.Sub(iat) > maxDropIdentityTokenAge {
		return errInvalidIdentityToken
	}
	if now.After(exp.Add(dropIdentityClockSkew)) || iat.After(now.Add(dropIdentityClockSkew)) {
		return errInvalidIdentityToken
	}
	return nil
}

func audienceMatchesSingle(raw json.RawMessage, want string) bool {
	if len(raw) == 0 || want == "" {
		return false
	}
	var single string
	if json.Unmarshal(raw, &single) == nil {
		return single == want
	}
	var list []string
	if json.Unmarshal(raw, &list) == nil {
		return len(list) == 1 && list[0] == want
	}
	return false
}
