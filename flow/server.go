package flow

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io/fs"
	"net/http"
	"net/url"
	"path"
	"path/filepath"
	"strconv"
	"strings"
	"time"

	"github.com/pocketcontext-labs/pocketcontext-flow/internal/store"
)

type httpServer struct {
	app        *App
	eng        *engine
	auth       *authManager
	mcpOAuth   *mcpOAuthServer
	uiFS       fs.FS
	local      bool
	manageURL  string
	supportURL string
}

func newHTTPServer(app *App, eng *engine, auth *authManager, uiFS fs.FS, local bool, manageURL, supportURL string) *httpServer {
	dataDir := ""
	if eng != nil && eng.store != nil && eng.store.DBPath() != "" {
		dataDir = filepath.Dir(eng.store.DBPath())
	}
	return &httpServer{
		app:        app,
		eng:        eng,
		auth:       auth,
		mcpOAuth:   newMCPOAuthServer(dataDir),
		uiFS:       uiFS,
		local:      local,
		manageURL:  manageURL,
		supportURL: supportURL,
	}
}

func (s *httpServer) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("X-Content-Type-Options", "nosniff")
	w.Header().Set("X-Frame-Options", "DENY")
	w.Header().Set("Referrer-Policy", "no-referrer")

	p := path.Clean(r.URL.Path)

	// === PUBLIC ZONE ===
	// 1. Health check
	if p == "/up" && (r.Method == http.MethodGet || r.Method == http.MethodHead) {
		writeJSON(w, http.StatusOK, map[string]any{"ok": true, "app": s.app.Slug, "version": s.app.Version})
		return
	}

	// 2. Public webhooks (/hooks/<path>)
	if strings.HasPrefix(p, "/hooks/") {
		s.handleWebhook(w, r, strings.TrimPrefix(p, "/hooks/"))
		return
	}

	// 3. Auth endpoints
	if p == "/auth/state" && r.Method == http.MethodGet {
		s.auth.handleState(w, r)
		return
	}
	if p == "/auth/send" && r.Method == http.MethodPost {
		s.auth.handleSendCode(w, r)
		return
	}
	if p == "/auth/verify" && r.Method == http.MethodPost {
		s.auth.handleVerifyCode(w, r)
		return
	}
	if p == "/auth/logout" && r.Method == http.MethodPost {
		s.auth.handleLogout(w, r)
		return
	}
	if p == dropIdentityLoginPath {
		if r.Method == http.MethodGet {
			s.auth.handleIdentityLoginBegin(w, r)
			return
		}
		if r.Method == http.MethodPost {
			s.auth.handleIdentityLoginComplete(w, r)
			return
		}
		writeError(w, http.StatusMethodNotAllowed, "method not allowed")
		return
	}

	// 4. OAuth2 callback (/auth/oauth/{provider}/callback) — validated by CSRF cookie + state
	if strings.HasPrefix(p, "/auth/oauth/") && strings.HasSuffix(p, "/callback") && r.Method == http.MethodGet {
		providerID := strings.TrimSuffix(strings.TrimPrefix(p, "/auth/oauth/"), "/callback")
		s.handleOAuthCallback(w, r, providerID)
		return
	}

	// 5. MCP OAuth 2.1 discovery, registration, consent, token, revocation
	if s.isMCPOAuthRoute(p) {
		s.handleMCPOAuth(w, r, p)
		return
	}

	// === AUTHENTICATED MCP ENDPOINT (OAuth 2.1 Bearer or owner session) ===
	if p == "/mcp" {
		w.Header().Set("Cache-Control", "no-store")
		var email string
		var ok bool
		if authz := r.Header.Get("Authorization"); strings.HasPrefix(authz, "Bearer ") {
			tok := strings.TrimSpace(strings.TrimPrefix(authz, "Bearer "))
			if oauthUser, valid := s.mcpOAuth.verifyAccessToken(tok); valid {
				email, ok = oauthUser, true
			}
		}
		if !ok {
			email, ok = s.auth.Authenticate(r)
		}
		if !ok {
			origin := s.mcpOrigin(r)
			w.Header().Set("WWW-Authenticate", fmt.Sprintf(`Bearer resource_metadata="%s/.well-known/oauth-protected-resource/mcp", scope="%s"`, origin, mcpOAuthScope))
			writeMCPOAuthError(w, http.StatusUnauthorized, "invalid_token", "Connect and authorize "+s.app.Name+" first.")
			return
		}
		if !s.auth.checkOrigin(r) {
			writeError(w, http.StatusForbidden, "Invalid request origin.")
			return
		}
		s.handleMCP(w, r, email)
		return
	}

	// === AUTHENTICATED OWNER ZONE ===
	if strings.HasPrefix(p, "/api/") || strings.HasPrefix(p, "/auth/oauth/") {
		w.Header().Set("Cache-Control", "no-store")
		email, ok := s.auth.Authenticate(r)
		if !ok {
			writeError(w, http.StatusUnauthorized, "Sign in required.")
			return
		}
		if !s.auth.checkOrigin(r) {
			writeError(w, http.StatusForbidden, "Invalid request origin.")
			return
		}
		if strings.HasPrefix(p, "/auth/oauth/") && strings.HasSuffix(p, "/start") && r.Method == http.MethodGet {
			providerID := strings.TrimSuffix(strings.TrimPrefix(p, "/auth/oauth/"), "/start")
			s.handleOAuthStart(w, r, providerID)
			return
		}
		s.handleAPI(w, r, p, email)
		return
	}

	// 5. Embedded UI static assets / SPA shell
	s.serveUI(w, r, p)
}

func (s *httpServer) handleWebhook(w http.ResponseWriter, r *http.Request, hookPath string) {
	if r.Method != http.MethodPost {
		writeError(w, http.StatusMethodNotAllowed, "webhooks accept POST")
		return
	}
	var trigger *WebhookTrigger
	for i := range s.app.Webhooks {
		if strings.Trim(s.app.Webhooks[i].Path, "/") == strings.Trim(hookPath, "/") {
			trigger = &s.app.Webhooks[i]
			break
		}
	}
	if trigger == nil {
		writeError(w, http.StatusNotFound, "webhook not found")
		return
	}
	body, err := readBoundedBody(r.Body, 4<<20)
	if err != nil {
		writeError(w, http.StatusRequestEntityTooLarge, err.Error())
		return
	}
	if trigger.Verifier != nil {
		secretVal := ""
		if trigger.SecretName != "" {
			secretVal, _ = s.eng.vault.GetSecret(trigger.SecretName)
		}
		if err := trigger.Verifier(r, body, secretVal); err != nil {
			writeError(w, http.StatusUnauthorized, err.Error())
			return
		}
	}
	input := json.RawMessage(body)
	if !json.Valid(input) {
		wrapped, _ := json.Marshal(map[string]any{
			"raw_body":     string(body),
			"content_type": r.Header.Get("Content-Type"),
		})
		input = wrapped
	}
	run, err := s.eng.StartRun("webhook", trigger.ID, input)
	if err != nil {
		writeError(w, http.StatusServiceUnavailable, err.Error())
		return
	}
	writeJSON(w, http.StatusAccepted, map[string]any{
		"ok":     true,
		"run_id": run.ID,
		"status": run.Status,
	})
}

func (s *httpServer) handleOAuthStart(w http.ResponseWriter, r *http.Request, providerID string) {
	origin := s.auth.origin
	if s.local {
		origin = "http://" + r.Host
	}
	authURL, state, err := s.eng.oauth.StartAuth(providerID, origin)
	if err != nil {
		writeError(w, http.StatusBadRequest, err.Error())
		return
	}
	http.SetCookie(w, &http.Cookie{
		Name:     "flow_oauth_state",
		Value:    state,
		Path:     "/auth/oauth/",
		HttpOnly: true,
		Secure:   !s.local,
		SameSite: http.SameSiteLaxMode,
		MaxAge:   600,
	})
	http.Redirect(w, r, authURL, http.StatusFound)
}

func (s *httpServer) handleOAuthCallback(w http.ResponseWriter, r *http.Request, providerID string) {
	state := r.URL.Query().Get("state")
	code := r.URL.Query().Get("code")
	cookieVal := ""
	if c, err := r.Cookie("flow_oauth_state"); err == nil {
		cookieVal = c.Value
	}
	http.SetCookie(w, &http.Cookie{
		Name:     "flow_oauth_state",
		Value:    "",
		Path:     "/auth/oauth/",
		HttpOnly: true,
		Secure:   !s.local,
		MaxAge:   -1,
	})
	if err := s.eng.oauth.HandleCallback(r.Context(), providerID, state, cookieVal, code); err != nil {
		http.Error(w, "Connection failed: "+err.Error(), http.StatusBadRequest)
		return
	}
	http.Redirect(w, r, "/#setup", http.StatusFound)
}

func (s *httpServer) handleAPI(w http.ResponseWriter, r *http.Request, p, email string) {
	switch {
	case p == "/api/v1/app" && r.Method == http.MethodGet:
		s.apiGetApp(w, r, email)
	case p == "/api/v1/events" && r.Method == http.MethodGet:
		s.apiEvents(w, r)
	case p == "/api/v1/runs" && r.Method == http.MethodGet:
		s.apiListRuns(w, r)
	case p == "/api/v1/runs" && r.Method == http.MethodPost:
		s.apiStartManualRun(w, r)
	case strings.HasPrefix(p, "/api/v1/runs/"):
		s.apiRunSubroutes(w, r, strings.TrimPrefix(p, "/api/v1/runs/"))
	case p == "/api/v1/approvals" && r.Method == http.MethodGet:
		s.apiListApprovals(w, r)
	case strings.HasPrefix(p, "/api/v1/approvals/") && strings.HasSuffix(p, "/decide") && r.Method == http.MethodPost:
		id := strings.TrimSuffix(strings.TrimPrefix(p, "/api/v1/approvals/"), "/decide")
		s.apiDecideApproval(w, r, id, email)
	case p == "/api/v1/secrets" && r.Method == http.MethodGet:
		s.apiListSecrets(w, r)
	case strings.HasPrefix(p, "/api/v1/secrets/"):
		s.apiSecretSubroutes(w, r, strings.TrimPrefix(p, "/api/v1/secrets/"))
	case p == "/api/v1/settings" && r.Method == http.MethodGet:
		s.apiGetSettings(w, r)
	case p == "/api/v1/settings" && r.Method == http.MethodPut:
		s.apiUpdateSettings(w, r)
	case strings.HasPrefix(p, "/api/v1/oauth/") && r.Method == http.MethodDelete:
		pid := strings.TrimPrefix(p, "/api/v1/oauth/")
		_ = s.eng.oauth.Disconnect(pid)
		writeJSON(w, http.StatusOK, map[string]any{"ok": true})
	case p == "/api/v1/mcp/connections" && r.Method == http.MethodGet:
		writeJSON(w, http.StatusOK, map[string]any{"connections": s.mcpOAuth.listConnections()})
	case strings.HasPrefix(p, "/api/v1/mcp/connections/") && r.Method == http.MethodDelete:
		id := strings.TrimPrefix(p, "/api/v1/mcp/connections/")
		ok, err := s.mcpOAuth.revokeConnection(id)
		if err != nil {
			writeError(w, http.StatusInternalServerError, err.Error())
			return
		}
		if !ok {
			writeError(w, http.StatusNotFound, "connection not found")
			return
		}
		writeJSON(w, http.StatusOK, map[string]any{"ok": true, "revoked": true})
	case p == "/api/v1/mcp-token" && r.Method == http.MethodPost:
		tok, err := s.auth.CreateAPIToken()
		if err != nil {
			writeError(w, http.StatusInternalServerError, err.Error())
			return
		}
		writeJSON(w, http.StatusOK, map[string]any{"token": tok})
	default:
		writeError(w, http.StatusNotFound, "not found")
	}
}

func (s *httpServer) apiGetApp(w http.ResponseWriter, r *http.Request, email string) {
	origin := s.auth.origin
	if s.local {
		origin = "http://" + r.Host
	}
	secretsStatus := s.buildSecretsView()
	requiredTotal, requiredReady := 0, 0
	for _, sc := range secretsStatus {
		if sc["required"].(bool) {
			requiredTotal++
			if sc["configured"].(bool) {
				requiredReady++
			}
		}
	}
	oauthViews := make([]map[string]any, 0, len(s.app.OAuth2Providers))
	for _, op := range s.app.OAuth2Providers {
		connected, exp := s.eng.oauth.Status(op.ID)
		oauthViews = append(oauthViews, map[string]any{
			"id":           op.ID,
			"label":        op.Label,
			"description":  op.Description,
			"scopes":       op.Scopes,
			"connected":    connected,
			"expires_at":   exp,
			"callback_url": origin + "/auth/oauth/" + op.ID + "/callback",
		})
	}
	webhooks := make([]map[string]any, 0, len(s.app.Webhooks))
	for _, wh := range s.app.Webhooks {
		webhooks = append(webhooks, map[string]any{
			"id":           wh.ID,
			"path":         wh.Path,
			"url":          origin + "/hooks/" + strings.TrimPrefix(wh.Path, "/"),
			"label":        wh.Label,
			"description":  wh.Description,
			"secret_name":  wh.SecretName,
			"example_json": wh.ExampleJSON,
		})
	}
	manageURL := s.manageURL
	var dropOrigin, dropAppID string
	if s.auth.identity != nil {
		dropOrigin = strings.TrimRight(s.auth.identity.issuer, "/")
		dropAppID = s.auth.identity.clientID
	}
	if manageURL == "" && dropOrigin != "" && dropAppID != "" {
		manageURL = dropOrigin + "/#/apps/" + dropAppID
	}
	dropSchedulesURL := ""
	if dropOrigin != "" && dropAppID != "" {
		dropSchedulesURL = dropOrigin + "/#/schedules?app=" + url.QueryEscape(dropAppID)
	}
	crons := make([]map[string]any, 0, len(s.app.Crons))
	for _, c := range s.app.Crons {
		setupURL := ""
		if dropOrigin != "" && dropAppID != "" {
			q := url.Values{
				"app":  {dropAppID},
				"new":  {"1"},
				"name": {c.Label},
				"job":  {c.ID},
				"cron": {c.Expr},
			}
			if c.Timezone != "" {
				q.Set("tz", c.Timezone)
			}
			setupURL = dropOrigin + "/#/schedules?" + q.Encode()
		}
		crons = append(crons, map[string]any{
			"id":             c.ID,
			"expr":           c.Expr,
			"timezone":       c.Timezone,
			"label":          c.Label,
			"description":    c.Description,
			"drop_setup_url": setupURL,
		})
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"name":               s.app.Name,
		"slug":               s.app.Slug,
		"version":            s.app.Version,
		"description":        s.app.Description,
		"local":              s.local,
		"origin":             origin,
		"owner_email":        email,
		"manage_url":         manageURL,
		"support_url":        s.supportURL,
		"drop_schedules_url": dropSchedulesURL,
		"graph_version":      s.app.Workflow.GraphVersion(),
		"workflow":           s.app.Workflow,
		"manual":             s.app.Manual,
		"webhooks":           webhooks,
		"crons":              crons,
		"secrets":       secretsStatus,
		"oauth2":        oauthViews,
		"settings":      s.buildSettingsView(),
		"setup_summary": map[string]any{
			"required_total": requiredTotal,
			"required_ready": requiredReady,
			"complete":       requiredReady >= requiredTotal,
		},
	})
}

func (s *httpServer) buildSecretsView() []map[string]any {
	storedRows, _ := s.eng.store.ListSecrets()
	byName := make(map[string]struct{ hint, updated string }, len(storedRows))
	for _, row := range storedRows {
		byName[row.Name] = struct{ hint, updated string }{row.Hint, row.UpdatedAt}
	}
	out := make([]map[string]any, 0, len(s.app.Secrets))
	for _, spec := range s.app.Secrets {
		st, ok := byName[spec.Name]
		out = append(out, map[string]any{
			"name":        spec.Name,
			"label":       spec.Label,
			"description": spec.Description,
			"placeholder": spec.Placeholder,
			"required":    spec.Required,
			"help_url":    spec.HelpURL,
			"has_test":    spec.TestFunc != nil,
			"configured":  ok,
			"hint":        st.hint,
			"updated_at":  st.updated,
		})
	}
	return out
}

func (s *httpServer) buildSettingsView() []map[string]any {
	saved, _ := s.eng.store.GetSettings()
	out := make([]map[string]any, 0, len(s.app.Settings))
	for _, spec := range s.app.Settings {
		val := spec.Default
		if raw, ok := saved[spec.Name]; ok {
			var parsed any
			if json.Unmarshal(raw, &parsed) == nil {
				val = parsed
			}
		}
		out = append(out, map[string]any{
			"name":        spec.Name,
			"label":       spec.Label,
			"description": spec.Description,
			"kind":        spec.Kind,
			"default":     spec.Default,
			"value":       val,
			"options":     spec.Options,
		})
	}
	return out
}

func (s *httpServer) apiEvents(w http.ResponseWriter, r *http.Request) {
	flusher, ok := w.(http.Flusher)
	if !ok {
		writeError(w, http.StatusInternalServerError, "streaming unsupported")
		return
	}
	w.Header().Set("Content-Type", "text/event-stream")
	w.Header().Set("Cache-Control", "no-cache")
	w.Header().Set("Connection", "keep-alive")
	ch, unsub := s.eng.Subscribe()
	defer unsub()

	fmt.Fprintf(w, "event: ready\ndata: {\"ok\":true}\n\n")
	flusher.Flush()
	ka := time.NewTicker(20 * time.Second)
	defer ka.Stop()

	for {
		select {
		case <-r.Context().Done():
			return
		case <-ka.C:
			fmt.Fprintf(w, ": keepalive\n\n")
			flusher.Flush()
		case ev := <-ch:
			b, _ := json.Marshal(ev)
			fmt.Fprintf(w, "event: update\ndata: %s\n\n", b)
			flusher.Flush()
		}
	}
}

func (s *httpServer) apiListRuns(w http.ResponseWriter, r *http.Request) {
	status := r.URL.Query().Get("status")
	limit := 60
	if raw := strings.TrimSpace(r.URL.Query().Get("limit")); raw != "" {
		if n, err := strconv.Atoi(raw); err == nil && n > 0 {
			limit = n
		}
	}
	if limit > 200 {
		limit = 200
	}
	runs, err := s.eng.store.ListRuns(limit, status)
	if err != nil {
		writeError(w, http.StatusInternalServerError, err.Error())
		return
	}
	if runs == nil {
		runs = []store.RunRecord{}
	}
	writeJSON(w, http.StatusOK, map[string]any{"runs": runs})
}

func (s *httpServer) apiStartManualRun(w http.ResponseWriter, r *http.Request) {
	body, err := readBoundedBody(r.Body, 2<<20)
	if err != nil {
		writeError(w, http.StatusBadRequest, err.Error())
		return
	}
	var req struct {
		Input json.RawMessage `json:"input"`
	}
	if len(bytes.TrimSpace(body)) > 0 {
		if err := json.Unmarshal(body, &req); err != nil {
			writeError(w, http.StatusBadRequest, "invalid JSON body")
			return
		}
	}
	if len(bytes.TrimSpace(req.Input)) == 0 {
		req.Input = json.RawMessage("{}")
	}
	run, err := s.eng.StartRun("manual", "ui", req.Input)
	if err != nil {
		writeError(w, http.StatusServiceUnavailable, err.Error())
		return
	}
	writeJSON(w, http.StatusCreated, map[string]any{"run": run})
}

func (s *httpServer) apiRunSubroutes(w http.ResponseWriter, r *http.Request, rest string) {
	parts := strings.Split(strings.Trim(rest, "/"), "/")
	runID := parts[0]
	if len(parts) == 1 && r.Method == http.MethodGet {
		run, err := s.eng.store.GetRun(runID)
		if err != nil || run == nil {
			writeError(w, http.StatusNotFound, "run not found")
			return
		}
		writeJSON(w, http.StatusOK, s.buildRedactedRunDetail(run))
		return
	}
	if len(parts) == 2 && parts[1] == "replay" && r.Method == http.MethodPost {
		var req struct {
			StepID        string          `json:"step_id"`
			OverrideInput json.RawMessage `json:"override_input"`
		}
		if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 2<<20)).Decode(&req); err != nil {
			writeError(w, http.StatusBadRequest, "invalid JSON")
			return
		}
		if req.StepID == "" {
			req.StepID = s.app.Workflow.EntryStepID
		}
		fork, err := s.eng.ReplayFromStep(runID, req.StepID, req.OverrideInput, false)
		if err != nil {
			writeError(w, http.StatusBadRequest, err.Error())
			return
		}
		writeJSON(w, http.StatusCreated, map[string]any{"run": fork})
		return
	}
	if len(parts) == 2 && parts[1] == "cancel" && r.Method == http.MethodPost {
		run, err := s.eng.store.GetRun(runID)
		if err != nil || run == nil {
			writeError(w, http.StatusNotFound, "run not found")
			return
		}
		if err := s.eng.store.UpdateRun(runID, "cancelled", run.CurrentStepID, "cancelled by owner", nil, s.eng.clock.Now(), true); err != nil {
			writeError(w, http.StatusInternalServerError, err.Error())
			return
		}
		s.eng.broadcast("run.updated", runID)
		writeJSON(w, http.StatusOK, map[string]any{"ok": true, "run_id": runID})
		return
	}
	if len(parts) == 2 && parts[1] == "ai-bundle" && r.Method == http.MethodGet {
		bundle, err := s.buildAIBundle(s.mcpOrigin(r), runID)
		if err != nil {
			writeError(w, http.StatusNotFound, err.Error())
			return
		}
		writeJSON(w, http.StatusOK, bundle)
		return
	}
	writeError(w, http.StatusNotFound, "not found")
}

func (s *httpServer) buildRedactedRunDetail(run *store.RunRecord) map[string]any {
	steps, _ := s.eng.store.ListStepRuns(run.ID)
	substeps, _ := s.eng.store.ListSubSteps(run.ID)
	logs, _ := s.eng.store.ListLogs(run.ID)
	allAppr, _ := s.eng.store.ListApprovals("")
	var runAppr []any
	for _, a := range allAppr {
		if a.RunID == run.ID {
			runAppr = append(runAppr, a)
		}
	}
	redactedLogs := make([]map[string]any, 0, len(logs))
	for _, l := range logs {
		redactedLogs = append(redactedLogs, map[string]any{
			"id":         l.ID,
			"run_id":     l.RunID,
			"step_id":    l.StepID,
			"level":      l.Level,
			"message":    s.eng.RedactText(l.Message),
			"created_at": l.CreatedAt,
		})
	}
	redactedSteps := make([]map[string]any, 0, len(steps))
	for _, sr := range steps {
		entry := map[string]any{
			"id":          sr.ID,
			"run_id":      sr.RunID,
			"step_id":     sr.StepID,
			"status":      sr.Status,
			"attempt":     sr.Attempt,
			"error":       s.eng.RedactText(sr.Error),
			"started_at":  sr.StartedAt,
			"finished_at": sr.FinishedAt,
		}
		if len(sr.Input) > 0 {
			entry["input"] = json.RawMessage(s.eng.RedactText(string(sr.Input)))
		}
		if len(sr.Output) > 0 {
			entry["output"] = json.RawMessage(s.eng.RedactText(string(sr.Output)))
		}
		redactedSteps = append(redactedSteps, entry)
	}
	runCopy := *run
	runCopy.Error = s.eng.RedactText(runCopy.Error)
	if len(runCopy.Input) > 0 {
		runCopy.Input = json.RawMessage(s.eng.RedactText(string(runCopy.Input)))
	}
	if len(runCopy.Output) > 0 {
		runCopy.Output = json.RawMessage(s.eng.RedactText(string(runCopy.Output)))
	}
	return map[string]any{
		"run":       runCopy,
		"steps":     redactedSteps,
		"substeps":  substeps,
		"logs":      redactedLogs,
		"approvals": runAppr,
	}
}

func (s *httpServer) buildAIBundle(origin, runID string) (map[string]any, error) {
	run, err := s.eng.store.GetRun(runID)
	if err != nil || run == nil {
		return nil, fmt.Errorf("run %q not found", runID)
	}
	steps, _ := s.eng.store.ListStepRuns(runID)
	logs, _ := s.eng.store.ListLogs(runID)

	var failedStep any
	var failedInput string
	for _, sr := range steps {
		if sr.Status == "failed" || sr.Status == "needs_attention" || sr.StepID == run.CurrentStepID {
			failedInput = s.eng.RedactText(string(sr.Input))
			failedStep = map[string]any{
				"step_id": sr.StepID,
				"status":  sr.Status,
				"attempt": sr.Attempt,
				"error":   s.eng.RedactText(sr.Error),
				"input":   json.RawMessage(failedInput),
			}
		}
	}
	redactedLogs := make([]map[string]any, 0, len(logs))
	for _, l := range logs {
		redactedLogs = append(redactedLogs, map[string]any{
			"step_id": l.StepID,
			"level":   l.Level,
			"message": s.eng.RedactText(l.Message),
			"at":      l.CreatedAt,
		})
	}
	mcpURL := "/mcp"
	if strings.TrimSpace(origin) != "" {
		mcpURL = strings.TrimRight(origin, "/") + "/mcp"
	}
	redactedErr := s.eng.RedactText(run.Error)
	stepArg := ""
	if run.CurrentStepID != "" {
		stepArg = fmt.Sprintf(`, step_id="%s"`, run.CurrentStepID)
	}
	prompt := strings.Join([]string{
		"Investigate this PocketContext Flow workflow run failure, identify the root cause, and recommend the fix and recovery steps before making any live changes.",
		"",
		"## Failed Workflow Run",
		fmt.Sprintf("- Workflow app: %s (`%s`, v%s, graph `%s`)", s.app.Name, s.app.Slug, s.app.Version, run.GraphVersion),
		fmt.Sprintf("- Flow MCP: %s", mcpURL),
		fmt.Sprintf("- Run ID: `%s`", run.ID),
		fmt.Sprintf("- Status: %s", run.Status),
		fmt.Sprintf("- Step: `%s`", run.CurrentStepID),
		fmt.Sprintf("- Error (secrets redacted): %s", redactedErr),
		"",
		"## Investigation checklist",
		fmt.Sprintf("1. If connected via Flow MCP (%s), inspect live run details using `flow_get_run` (run_id=%q), `flow_error_bundle` (run_id=%q), and `flow_overview`.", mcpURL, run.ID, run.ID),
		"2. If also connected to Drop MCP, inspect `drop_read` (`status`, `events`, `inbox`) for this app to check runtime health or recent deployments.",
		"3. Explain the likely root cause (input schema mismatch, workflow code bug, upstream API error, or setting/secret configuration) and write a local `flowtest` regression test if a code change is needed.",
		fmt.Sprintf("4. Recommend concrete recovery steps (settings update, code fix + redeploy, or partial replay via `flow_replay_run`(run_id=%q%s) without duplicating completed earlier steps). Do not run mutating or live actions until I confirm.", run.ID, stepArg),
	}, "\n")
	return map[string]any{
		"app":            s.app.Slug,
		"app_name":       s.app.Name,
		"app_version":    s.app.Version,
		"mcp_url":        mcpURL,
		"workflow_id":    run.WorkflowID,
		"graph_version":  run.GraphVersion,
		"run_id":         run.ID,
		"status":         run.Status,
		"error":          redactedErr,
		"failed_step":    failedStep,
		"logs":           redactedLogs,
		"prompt_for_ai":  prompt,
		"secrets_notice": "All configured secret values have been redacted.",
	}, nil
}

func (s *httpServer) apiListApprovals(w http.ResponseWriter, r *http.Request) {
	status := r.URL.Query().Get("status")
	list, err := s.eng.store.ListApprovals(status)
	if err != nil {
		writeError(w, http.StatusInternalServerError, err.Error())
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"approvals": list})
}

func (s *httpServer) apiDecideApproval(w http.ResponseWriter, r *http.Request, id, email string) {
	var req struct {
		Approved bool            `json:"approved"`
		Comment  string          `json:"comment"`
		Edited   json.RawMessage `json:"edited"`
	}
	if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 512<<10)).Decode(&req); err != nil {
		writeError(w, http.StatusBadRequest, "invalid JSON")
		return
	}
	ap, err := s.eng.ResolveApproval(id, req.Approved, req.Comment, email, req.Edited, false)
	if err != nil {
		writeError(w, http.StatusBadRequest, err.Error())
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"approval": ap})
}

func (s *httpServer) apiListSecrets(w http.ResponseWriter, _ *http.Request) {
	writeJSON(w, http.StatusOK, map[string]any{"secrets": s.buildSecretsView()})
}

func (s *httpServer) apiSecretSubroutes(w http.ResponseWriter, r *http.Request, rest string) {
	parts := strings.Split(strings.Trim(rest, "/"), "/")
	name := parts[0]
	var spec *SecretSpec
	for i := range s.app.Secrets {
		if s.app.Secrets[i].Name == name {
			spec = &s.app.Secrets[i]
			break
		}
	}
	if spec == nil {
		writeError(w, http.StatusNotFound, "unknown secret")
		return
	}
	if len(parts) == 1 && r.Method == http.MethodPut {
		var req struct {
			Value string `json:"value"`
		}
		if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 32<<10)).Decode(&req); err != nil {
			writeError(w, http.StatusBadRequest, "invalid JSON")
			return
		}
		hint, err := s.eng.vault.SetSecret(name, req.Value, s.eng.clock.Now())
		if err != nil {
			writeError(w, http.StatusBadRequest, err.Error())
			return
		}
		writeJSON(w, http.StatusOK, map[string]any{"ok": true, "name": name, "hint": hint})
		return
	}
	if len(parts) == 1 && r.Method == http.MethodDelete {
		if err := s.eng.vault.DeleteSecret(name); err != nil {
			writeError(w, http.StatusInternalServerError, err.Error())
			return
		}
		writeJSON(w, http.StatusOK, map[string]any{"ok": true})
		return
	}
	if len(parts) == 2 && parts[1] == "test" && r.Method == http.MethodPost {
		if spec.TestFunc == nil {
			writeError(w, http.StatusBadRequest, "no connection test defined for this secret")
			return
		}
		val, err := s.eng.vault.GetSecret(name)
		if err != nil {
			writeError(w, http.StatusBadRequest, err.Error())
			return
		}
		tctx, cancel := context.WithTimeout(r.Context(), 12*time.Second)
		defer cancel()
		if err := spec.TestFunc(tctx, val); err != nil {
			writeJSON(w, http.StatusOK, map[string]any{"ok": false, "error": s.eng.RedactText(err.Error())})
			return
		}
		writeJSON(w, http.StatusOK, map[string]any{"ok": true, "message": "Connection succeeded!"})
		return
	}
	writeError(w, http.StatusNotFound, "not found")
}

func (s *httpServer) apiGetSettings(w http.ResponseWriter, _ *http.Request) {
	writeJSON(w, http.StatusOK, map[string]any{"settings": s.buildSettingsView()})
}

func (s *httpServer) apiUpdateSettings(w http.ResponseWriter, r *http.Request) {
	var body map[string]json.RawMessage
	if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 256<<10)).Decode(&body); err != nil {
		writeError(w, http.StatusBadRequest, "invalid JSON")
		return
	}
	allowed := make(map[string]bool, len(s.app.Settings))
	for _, spec := range s.app.Settings {
		allowed[spec.Name] = true
	}
	now := s.eng.clock.Now()
	for k, v := range body {
		if !allowed[k] {
			continue
		}
		if err := s.eng.store.PutSetting(k, v, now); err != nil {
			writeError(w, http.StatusInternalServerError, err.Error())
			return
		}
	}
	writeJSON(w, http.StatusOK, map[string]any{"ok": true, "settings": s.buildSettingsView()})
}

func (s *httpServer) serveUI(w http.ResponseWriter, r *http.Request, p string) {
	if s.uiFS == nil {
		w.Header().Set("Content-Type", "text/html; charset=utf-8")
		_, _ = fmt.Fprintf(w, "<h1>PocketContext Flow — %s</h1><p>UI bundle not embedded.</p>", s.app.Name)
		return
	}
	rel := strings.TrimPrefix(p, "/")
	if rel == "" {
		rel = "index.html"
	}
	f, err := s.uiFS.Open(rel)
	if err != nil {
		// SPA fallback to index.html
		rel = "index.html"
		f, err = s.uiFS.Open(rel)
		if err != nil {
			http.NotFound(w, r)
			return
		}
	}
	defer f.Close()
	if info, err := f.Stat(); err == nil && info.IsDir() {
		rel = "index.html"
	}
	http.ServeFileFS(w, r, s.uiFS, rel)
}

func writeJSON(w http.ResponseWriter, status int, payload any) {
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(payload)
}

func writeError(w http.ResponseWriter, status int, msg string) {
	writeJSON(w, status, map[string]any{"error": msg})
}
