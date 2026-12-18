package flow

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"crypto/subtle"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"log"
	"math/big"
	"net/http"
	"strings"
	"sync"
	"time"

	"github.com/pocketcontext-labs/pocketcontext-flow/internal/dropmail"
	"github.com/pocketcontext-labs/pocketcontext-flow/internal/store"
)

type authManager struct {
	store      *store.Store
	local      bool
	localAuth  bool
	appName    string
	ownerEmail string
	origin     string
	identity   *dropIdentityLogin
	sendCodeFn func(ctx context.Context, code string) error

	mu     sync.Mutex
	code   string
	issued time.Time
	tries  int
}

func newAuthManager(st *store.Store, local, localAuth bool, ownerEmail, origin string) (*authManager, error) {
	am := &authManager{
		store:      st,
		local:      local,
		localAuth:  localAuth,
		ownerEmail: strings.ToLower(strings.TrimSpace(ownerEmail)),
		origin:     strings.TrimRight(origin, "/"),
		sendCodeFn: dropmail.SendSignInCode,
	}
	if !local && (am.ownerEmail == "" || am.origin == "") {
		return nil, errors.New("DROP_OWNER_EMAIL and NIBRUN_HOSTNAME are required in Drop mode (or run with --local)")
	}
	if !local {
		// Bind volume to verified owner & origin on first boot; reject mismatch.
		storedEmail, err := st.GetMeta("owner_email")
		if err != nil {
			return nil, err
		}
		if storedEmail == "" {
			if err := st.SetMeta("owner_email", am.ownerEmail); err != nil {
				return nil, err
			}
			if err := st.SetMeta("origin", am.origin); err != nil {
				return nil, err
			}
		} else if storedEmail != am.ownerEmail {
			return nil, fmt.Errorf("volume belongs to %q, refusing to open for %q", storedEmail, am.ownerEmail)
		}
	}
	return am, nil
}

func (a *authManager) cookieName() string {
	if a.local {
		return "flow-local-session"
	}
	return "__Host-flow-session"
}

func hashToken(raw string) string {
	sum := sha256.Sum256([]byte(raw))
	return hex.EncodeToString(sum[:])
}

func randomSessionToken() string {
	b := make([]byte, 32)
	_, _ = rand.Read(b)
	return base64.RawURLEncoding.EncodeToString(b)
}

func (a *authManager) requiresAuth() bool {
	return !a.local || a.localAuth
}

// Authenticate returns (email, ok) for the request.
func (a *authManager) Authenticate(r *http.Request) (string, bool) {
	if !a.requiresAuth() {
		return "local@localhost", true
	}
	// Allow either session cookie (browser UI) or Bearer token (diagnostic MCP / CLI).
	var raw string
	if c, err := r.Cookie(a.cookieName()); err == nil && c.Value != "" {
		raw = c.Value
	} else if tok, ok := strings.CutPrefix(strings.TrimSpace(r.Header.Get("Authorization")), "Bearer "); ok && tok != "" {
		raw = tok
	}
	if raw == "" {
		return "", false
	}
	email, ok, err := a.store.GetSession(hashToken(raw), time.Now().UTC())
	if err != nil || !ok {
		return "", false
	}
	return email, true
}

func (a *authManager) checkOrigin(r *http.Request) bool {
	if r.Method == http.MethodGet || r.Method == http.MethodHead || r.Method == http.MethodOptions {
		return true
	}
	origin := r.Header.Get("Origin")
	if origin == "" {
		// Non-browser Bearer token clients (CLI/MCP) don't send Origin.
		return strings.HasPrefix(r.Header.Get("Authorization"), "Bearer ") || !a.requiresAuth()
	}
	if a.local {
		return strings.HasPrefix(origin, "http://localhost:") || strings.HasPrefix(origin, "http://127.0.0.1:")
	}
	return origin == a.origin
}

func (a *authManager) handleState(w http.ResponseWriter, r *http.Request) {
	email, ok := a.Authenticate(r)
	resp := map[string]any{
		"authenticated": ok,
		"local":         a.local && !a.localAuth,
		"email":         email,
		"owner_hint":    maskEmail(a.ownerEmail),
		"app_name":      a.appName,
		"sso_enabled":   a.identity != nil && a.requiresAuth(),
	}
	if a.identity != nil && a.requiresAuth() {
		resp["sso_path"] = dropIdentityLoginPath
	}
	writeJSON(w, http.StatusOK, resp)
}

func (a *authManager) handleSendCode(w http.ResponseWriter, r *http.Request) {
	if !a.requiresAuth() {
		writeJSON(w, http.StatusOK, map[string]any{"ok": true, "local": true})
		return
	}
	if !a.checkOrigin(r) {
		writeError(w, http.StatusForbidden, "invalid origin")
		return
	}
	a.mu.Lock()
	now := time.Now().UTC()
	if !a.issued.IsZero() && now.Sub(a.issued) < 30*time.Second {
		a.mu.Unlock()
		writeError(w, http.StatusTooManyRequests, "Please wait 30 seconds before requesting another code.")
		return
	}
	n, err := rand.Int(rand.Reader, big.NewInt(1000000))
	if err != nil {
		a.mu.Unlock()
		writeError(w, http.StatusInternalServerError, "could not generate code")
		return
	}
	code := fmt.Sprintf("%06d", n.Int64())
	a.code = code
	a.issued = now
	a.tries = 0
	a.mu.Unlock()

	if a.local {
		log.Printf("[PocketContext Flow] Local sign-in code: %s", code)
	} else {
		if err := a.sendCodeFn(r.Context(), code); err != nil {
			a.mu.Lock()
			a.code = ""
			a.mu.Unlock()
			writeError(w, http.StatusBadGateway, "Could not send sign-in email through Drop. Please try again.")
			return
		}
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"ok":         true,
		"owner_hint": maskEmail(a.ownerEmail),
	})
}

func (a *authManager) handleVerifyCode(w http.ResponseWriter, r *http.Request) {
	if !a.requiresAuth() {
		writeJSON(w, http.StatusOK, map[string]any{"ok": true, "email": "local@localhost"})
		return
	}
	if !a.checkOrigin(r) {
		writeError(w, http.StatusForbidden, "invalid origin")
		return
	}
	var body struct {
		Code string `json:"code"`
	}
	if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 4096)).Decode(&body); err != nil {
		writeError(w, http.StatusBadRequest, "invalid request")
		return
	}
	code := strings.TrimSpace(body.Code)

	a.mu.Lock()
	now := time.Now().UTC()
	valid := a.code != "" && now.Sub(a.issued) <= 10*time.Minute && a.tries < 5
	if valid {
		a.tries++
		if subtle.ConstantTimeCompare([]byte(code), []byte(a.code)) != 1 {
			valid = false
		} else {
			a.code = ""
		}
	}
	a.mu.Unlock()

	if !valid {
		writeError(w, http.StatusUnauthorized, "Invalid or expired 6-digit code.")
		return
	}

	tok := randomSessionToken()
	exp := now.Add(30 * 24 * time.Hour)
	if err := a.store.CreateSession(hashToken(tok), a.ownerEmail, exp, now); err != nil {
		writeError(w, http.StatusInternalServerError, "could not create session")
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

func (a *authManager) handleLogout(w http.ResponseWriter, r *http.Request) {
	if c, err := r.Cookie(a.cookieName()); err == nil && c.Value != "" {
		_ = a.store.DeleteSession(hashToken(c.Value))
	}
	http.SetCookie(w, &http.Cookie{
		Name:     a.cookieName(),
		Value:    "",
		Path:     "/",
		Secure:   !a.local,
		HttpOnly: true,
		SameSite: http.SameSiteLaxMode,
		MaxAge:   -1,
	})
	writeJSON(w, http.StatusOK, map[string]any{"ok": true})
}

// CreateAPIToken mints a personal session token for connecting Claude Code / Codex / Antigravity MCP.
func (a *authManager) CreateAPIToken() (string, error) {
	now := time.Now().UTC()
	tok := "flow_" + randomSessionToken()
	email := a.ownerEmail
	if email == "" {
		email = "local@localhost"
	}
	if err := a.store.CreateSession(hashToken(tok), email, now.Add(90*24*time.Hour), now); err != nil {
		return "", err
	}
	return tok, nil
}

func maskEmail(email string) string {
	parts := strings.SplitN(email, "@", 2)
	if len(parts) != 2 || len(parts[0]) == 0 {
		return ""
	}
	u := parts[0]
	if len(u) <= 2 {
		return u[:1] + "•••@" + parts[1]
	}
	return u[:2] + "•••@" + parts[1]
}
