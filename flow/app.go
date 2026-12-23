package flow

import (
	"context"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io/fs"
	"log"
	"net"
	"net/http"
	"os"
	"os/signal"
	"regexp"
	"strconv"
	"strings"
	"syscall"
	"time"

	"github.com/robfig/cron/v3"

	"github.com/pocketcontext-labs/pocketcontext-flow/internal/store"
	"github.com/pocketcontext-labs/pocketcontext-flow/internal/vault"
	"github.com/pocketcontext-labs/pocketcontext-flow/ui"
)

var (
	appSlugPattern    = regexp.MustCompile(`^[a-z][a-z0-9-]{1,30}[a-z0-9]$`)
	appVersionPattern = regexp.MustCompile(`^[0-9A-Za-z][0-9A-Za-z.+-]{0,79}$`)
)

// AppConfig defines metadata for a standalone PocketContext Flow binary.
type AppConfig struct {
	Slug        string // lowercase Drop app slug (3-32 chars, e.g. "lead-triage")
	Name        string // human-readable title shown in UI
	Version     string // semver release string (e.g. "0.1.0")
	Description string // plain-English description of what this automation does
	HTTPPort    int    // default 8080
	HookPort    int    // default 8081
	MinMemoryMB int    // default 256
	MinDiskMB   int    // default 1024
	UI          fs.FS  // optional override; defaults to embedded PocketContext Flow UI
}

// App is a complete, self-contained single-workflow executable ready to run
// locally (--local) or deploy to PocketContext Drop.
type App struct {
	Slug            string
	Name            string
	Version         string
	Description     string
	HTTPPort        int
	HookPort        int
	MinMemoryMB     int
	MinDiskMB       int
	Workflow        *Workflow
	Manual          *ManualTrigger
	Webhooks        []WebhookTrigger
	Crons           []CronTrigger
	Secrets         []SecretSpec
	Settings        []SettingSpec
	OAuth2Providers []OAuth2Spec
	uiFS            fs.FS
}

// NewApp constructs a Flow application bound to one workflow.
func NewApp(cfg AppConfig, wf *Workflow) *App {
	if cfg.HTTPPort <= 0 {
		cfg.HTTPPort = 8080
	}
	if cfg.HookPort <= 0 {
		cfg.HookPort = 8081
	}
	if cfg.MinMemoryMB <= 0 {
		cfg.MinMemoryMB = 256
	}
	if cfg.MinDiskMB <= 0 {
		cfg.MinDiskMB = 1024
	}
	if cfg.Version == "" {
		cfg.Version = "0.1.0"
	}
	if cfg.Name == "" && wf != nil {
		cfg.Name = wf.Title
	}
	if cfg.Description == "" && wf != nil {
		cfg.Description = wf.Description
	}
	uiAssets := cfg.UI
	if uiAssets == nil {
		uiAssets = ui.Assets()
	}
	return &App{
		Slug:        cfg.Slug,
		Name:        cfg.Name,
		Version:     cfg.Version,
		Description: cfg.Description,
		HTTPPort:    cfg.HTTPPort,
		HookPort:    cfg.HookPort,
		MinMemoryMB: cfg.MinMemoryMB,
		MinDiskMB:   cfg.MinDiskMB,
		Workflow:    wf,
		uiFS:        uiAssets,
	}
}

func (a *App) AddManualTrigger(t ManualTrigger)   { a.Manual = &t }
func (a *App) AddWebhook(t WebhookTrigger)        { a.Webhooks = append(a.Webhooks, t) }
func (a *App) AddCron(t CronTrigger)              { a.Crons = append(a.Crons, t) }
func (a *App) DefineSecret(s SecretSpec)          { a.Secrets = append(a.Secrets, s) }
func (a *App) DefineSetting(s SettingSpec)        { a.Settings = append(a.Settings, s) }
func (a *App) DefineOAuth2(o OAuth2Spec)          { a.OAuth2Providers = append(a.OAuth2Providers, o) }

// DropManifest returns the exact drop.manifest/v1 JSON document consumed by
// PocketContext Drop's isolated NibRunner manifest probe.
func (a *App) DropManifest() ([]byte, error) {
	if err := a.Validate(); err != nil {
		return nil, err
	}
	doc := struct {
		Schema            string   `json:"schema"`
		App               string   `json:"app"`
		DisplayName       string   `json:"display_name,omitempty"`
		Summary           string   `json:"summary,omitempty"`
		Version           string   `json:"version"`
		EnvContract       string   `json:"env_contract,omitempty"`
		ReadinessPath     string   `json:"readiness_path,omitempty"`
		IdentityLoginPath string   `json:"identity_login_path,omitempty"`
		HTTPPort          int      `json:"http_port"`
		HookPort          int      `json:"hook_port"`
		Health            string   `json:"health"`
		Hooks             []string `json:"hooks"`
		Requires          []string `json:"requires"`
		Optional          []string `json:"optional"`
		Minimum           struct {
			MemoryMiB   int `json:"memory_mib"`
			CPUQuarters int `json:"cpu_quarters"`
			DiskMiB     int `json:"disk_mib"`
		} `json:"minimum"`
	}{
		Schema:            "drop.manifest/v1",
		App:               a.Slug,
		DisplayName:       cleanManifestText(a.Name, 80),
		Summary:           cleanManifestText(a.Description, 200),
		Version:           a.Version,
		EnvContract:       "drop/v2",
		ReadinessPath:     "/up",
		IdentityLoginPath: dropIdentityLoginPath,
		HTTPPort:          a.HTTPPort,
		HookPort:          a.HookPort,
		Health:            "tcp",
		Hooks:             []string{"suspend", "resume", "terminate"},
		Requires:          []string{"persistent_volume", "verified_owner_email", "sign_in_email"},
		Optional:          []string{"platform_backup_v1", "cron_webhook_v1", "identity_login_v1", "action_inbox_v1"},
	}
	doc.Minimum.MemoryMiB = a.MinMemoryMB
	doc.Minimum.CPUQuarters = 1
	doc.Minimum.DiskMiB = a.MinDiskMB
	return json.Marshal(doc)
}

func cleanManifestText(raw string, maxBytes int) string {
	s := strings.Map(func(r rune) rune {
		if r == 0 || r == '\r' || r == '\n' {
			return ' '
		}
		return r
	}, strings.TrimSpace(raw))
	s = strings.Join(strings.Fields(s), " ")
	if len(s) <= maxBytes {
		return s
	}
	// Truncate on UTF-8 rune boundaries so len(out) <= maxBytes.
	var b strings.Builder
	for _, r := range s {
		if b.Len()+len(string(r)) > maxBytes {
			break
		}
		b.WriteRune(r)
	}
	return strings.TrimSpace(b.String())
}

// Validate checks manifest fields, workflow DAG, triggers, cron expressions, and secret declarations.
func (a *App) Validate() error {
	if !appSlugPattern.MatchString(a.Slug) {
		return fmt.Errorf("invalid app slug %q (must match %s)", a.Slug, appSlugPattern.String())
	}
	if !appVersionPattern.MatchString(a.Version) {
		return fmt.Errorf("invalid app version %q", a.Version)
	}
	if a.HTTPPort == a.HookPort {
		return errors.New("http_port and hook_port must be distinct")
	}
	if err := a.Workflow.Validate(); err != nil {
		return err
	}
	secNames := make(map[string]bool, len(a.Secrets))
	for _, s := range a.Secrets {
		if s.Name == "" {
			return errors.New("secret name cannot be empty")
		}
		if secNames[s.Name] {
			return fmt.Errorf("duplicate secret %q", s.Name)
		}
		secNames[s.Name] = true
	}
	setNames := make(map[string]bool, len(a.Settings))
	for _, s := range a.Settings {
		if s.Name == "" {
			return errors.New("setting name cannot be empty")
		}
		if setNames[s.Name] {
			return fmt.Errorf("duplicate setting %q", s.Name)
		}
		setNames[s.Name] = true
	}
	whPaths := make(map[string]bool, len(a.Webhooks))
	for _, wh := range a.Webhooks {
		p := strings.Trim(wh.Path, "/")
		if p == "" || whPaths[p] {
			return fmt.Errorf("invalid or duplicate webhook path %q", wh.Path)
		}
		whPaths[p] = true
		if wh.SecretName != "" && !secNames[wh.SecretName] {
			return fmt.Errorf("webhook %q references undeclared secret %q", wh.Path, wh.SecretName)
		}
	}
	parser := cron.NewParser(cron.Minute | cron.Hour | cron.Dom | cron.Month | cron.Dow)
	cronIDs := make(map[string]bool, len(a.Crons))
	for _, c := range a.Crons {
		if c.ID == "" || cronIDs[c.ID] {
			return fmt.Errorf("invalid or duplicate cron id %q", c.ID)
		}
		cronIDs[c.ID] = true
		if _, err := parser.Parse(c.Expr); err != nil {
			return fmt.Errorf("invalid cron expression %q for %q: %w", c.Expr, c.ID, err)
		}
		if c.Timezone != "" {
			if _, err := time.LoadLocation(c.Timezone); err != nil {
				return fmt.Errorf("invalid timezone %q for cron %q: %w", c.Timezone, c.ID, err)
			}
		}
	}
	return nil
}

// RunCLI parses standard PocketContext Flow flags (--drop-manifest, --validate, --local)
// and runs the application until interrupted.
func (a *App) RunCLI(args []string) error {
	fs := flag.NewFlagSet(a.Slug, flag.ContinueOnError)
	showManifest := fs.Bool("drop-manifest", false, "Print drop.manifest/v1 JSON and exit")
	validateOnly := fs.Bool("validate", false, "Validate workflow graph and configuration, then exit")
	local := fs.Bool("local", false, "Run locally on loopback without Drop login")
	localAuth := fs.Bool("local-auth", false, "Enable 6-digit login flow in local mode (prints code to terminal)")
	addrFlag := fs.String("addr", "", "Override HTTP listen address (local mode default 127.0.0.1:8080)")
	dataDirFlag := fs.String("data-dir", "", "Override data directory")
	if err := fs.Parse(args); err != nil {
		return err
	}

	if *showManifest {
		b, err := a.DropManifest()
		if err != nil {
			return err
		}
		fmt.Println(string(b))
		return nil
	}
	if *validateOnly {
		if err := a.Validate(); err != nil {
			return err
		}
		summary, _ := json.MarshalIndent(map[string]any{
			"valid":         true,
			"app":           a.Slug,
			"version":       a.Version,
			"workflow_id":   a.Workflow.ID,
			"graph_version": a.Workflow.GraphVersion(),
			"steps":         len(a.Workflow.Steps),
			"edges":         len(a.Workflow.Edges),
			"secrets":       len(a.Secrets),
			"settings":      len(a.Settings),
			"webhooks":      len(a.Webhooks),
			"crons":         len(a.Crons),
		}, "", "  ")
		fmt.Println(string(summary))
		return nil
	}

	if err := a.Validate(); err != nil {
		return fmt.Errorf("workflow validation failed: %w", err)
	}

	dataDir := *dataDirFlag
	if dataDir == "" {
		dataDir = os.Getenv("NIBRUN_DATA_DIR")
	}
	if dataDir == "" {
		if *local {
			dataDir = ".flow-data"
		} else {
			dataDir = "/app/data"
		}
	}

	addr := *addrFlag
	if addr == "" {
		if *local {
			addr = fmt.Sprintf("127.0.0.1:%d", a.HTTPPort)
		} else {
			addr = fmt.Sprintf(":%d", a.HTTPPort)
		}
	}

	ownerEmail := os.Getenv("DROP_OWNER_EMAIL")
	hostname := firstEnv("DROP_DOMAIN", "NIBRUN_HOSTNAME")
	origin := ""
	if *local {
		if ownerEmail == "" {
			ownerEmail = "owner@localhost"
		}
		origin = "http://" + addr
	} else if hostname != "" {
		origin = "https://" + hostname
	}

	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()

	return a.serve(ctx, serveConfig{
		DataDir:       dataDir,
		HTTPAddr:      addr,
		Local:         *local,
		LocalAuth:     *localAuth,
		OwnerEmail:    ownerEmail,
		Origin:        origin,
		HookPort:      envInt("NIBRUN_HOOK_PORT", a.HookPort),
		HookToken:     os.Getenv("NIBRUN_HOOK_TOKEN"),
		AppID:         strings.TrimSpace(os.Getenv("DROP_APP_ID")),
		IdentityLogin: firstEnv("DROP_IDENTITY_LOGIN", "POCKETCONTEXT_IDENTITY_LOGIN"),
		ManageURL:     sanitizeExternalHTTPSURL(os.Getenv("DROP_APP_MANAGE_URL")),
		SupportURL:    sanitizeExternalHTTPSURL(os.Getenv("DROP_APP_SUPPORT_URL")),
	})
}

type serveConfig struct {
	DataDir       string
	HTTPAddr      string
	Local         bool
	LocalAuth     bool
	OwnerEmail    string
	Origin        string
	HookPort      int
	HookToken     string
	AppID         string
	IdentityLogin string
	ManageURL     string
	SupportURL    string
}

func (a *App) serve(ctx context.Context, cfg serveConfig) error {
	if !cfg.Local {
		applyDropMemoryLimit()
	}
	st, err := store.Open(cfg.DataDir)
	if err != nil {
		return err
	}
	defer st.Close()

	v, err := vault.Open(st)
	if err != nil {
		return err
	}
	oauthProviders := make([]vault.OAuthProviderConfig, 0, len(a.OAuth2Providers))
	for _, p := range a.OAuth2Providers {
		oauthProviders = append(oauthProviders, vault.OAuthProviderConfig{
			ID:                 p.ID,
			Label:              p.Label,
			AuthURL:            p.AuthURL,
			TokenURL:           p.TokenURL,
			Scopes:             p.Scopes,
			ClientIDSecret:     p.ClientIDSecret,
			ClientSecretSecret: p.ClientSecretSecret,
		})
	}
	om := vault.NewOAuthManager(v, st, oauthProviders)
	eng := newEngine(a, st, v, om, realClock{})
	defer eng.Close()

	auth, err := newAuthManager(st, cfg.Local, cfg.LocalAuth, cfg.OwnerEmail, cfg.Origin)
	if err != nil {
		return err
	}
	auth.appName = a.Name
	if !cfg.Local && cfg.IdentityLogin != "" {
		idLogin, err := parseDropIdentityLogin(cfg.IdentityLogin, cfg.AppID, cfg.Origin)
		if err != nil {
			return fmt.Errorf("configure Drop SSO: %w", err)
		}
		auth.identity = idLogin
	}

	// Recover interrupted runs and due timers on startup (v1->v2 safe).
	if err := eng.RecoverOnBoot(false); err != nil {
		log.Printf("[PocketContext Flow] boot recovery warning: %v", err)
	}

	// Start event-driven Drop Action Inbox pusher when running on Drop with
	// NibRunner's loopback host-services channel enabled.
	if !cfg.Local {
		if pushEndpoint := detectInboxPushEndpoint(); pushEndpoint != "" {
			eng.inboxPusher = newInboxPusher(pushEndpoint, func() (inboxSnapshot, error) {
				return buildInboxSnapshot(a, eng)
			})
			eng.inboxPusher.Start(ctx)
			defer eng.inboxPusher.Wait()
		}
	}

	// Background timer ticker (wakes due durable Sleeps while VM or local process is awake).
	go func() {
		t := time.NewTicker(1 * time.Second)
		defer t.Stop()
		for {
			select {
			case <-ctx.Done():
				return
			case <-t.C:
				eng.ProcessDueTimers(false)
			}
		}
	}()

	// Periodic retention pruner (prune old completed non-pinned payloads every 6h).
	go func() {
		t := time.NewTicker(6 * time.Hour)
		defer t.Stop()
		for {
			select {
			case <-ctx.Done():
				return
			case <-t.C:
				_, _ = st.PruneOldPayloads(ctx, 14*24*time.Hour, time.Now().UTC())
			}
		}
	}()

	// Local cron scheduler (on Drop, cron_webhook_v1 invokes /control/cron instead).
	var cronSched *cron.Cron
	if cfg.Local && len(a.Crons) > 0 {
		cronSched = cron.New()
		for _, c := range a.Crons {
			ct := c
			expr := ct.Expr
			if ct.Timezone != "" {
				expr = "CRON_TZ=" + ct.Timezone + " " + expr
			}
			_, _ = cronSched.AddFunc(expr, func() {
				in := json.RawMessage("{}")
				if ct.InputJSON != "" {
					in = json.RawMessage(ct.InputJSON)
				}
				_, _ = eng.StartRun("cron", ct.ID, in)
			})
		}
		cronSched.Start()
		defer cronSched.Stop()
	}

	// Start private Drop hook & control listener on 127.0.0.1:<HookPort> when HookToken is configured.
	var hookSrv *http.Server
	if cfg.HookPort > 0 && cfg.HookToken != "" {
		hh := &dropHookHandler{app: a, eng: eng, token: cfg.HookToken}
		hookSrv = &http.Server{
			Addr:              fmt.Sprintf("127.0.0.1:%d", cfg.HookPort),
			Handler:           hh,
			ReadHeaderTimeout: 10 * time.Second,
		}
		hookLn, err := net.Listen("tcp", hookSrv.Addr)
		if err != nil {
			return fmt.Errorf("listen hook port %s: %w", hookSrv.Addr, err)
		}
		go func() {
			if err := hookSrv.Serve(hookLn); err != nil && !errors.Is(err, http.ErrServerClosed) {
				log.Printf("[PocketContext Flow] hook server error: %v", err)
			}
		}()
	}

	// Start primary HTTP server (UI + API + Webhooks + Auth + MCP).
	srv := &http.Server{
		Addr:              cfg.HTTPAddr,
		Handler:           newHTTPServer(a, eng, auth, a.uiFS, cfg.Local, cfg.ManageURL, cfg.SupportURL),
		ReadHeaderTimeout: 15 * time.Second,
		IdleTimeout:       120 * time.Second,
	}
	ln, err := net.Listen("tcp", cfg.HTTPAddr)
	if err != nil {
		return fmt.Errorf("listen %s: %w", cfg.HTTPAddr, err)
	}
	if cfg.Local {
		log.Printf("[PocketContext Flow] %s running locally at http://%s (data: %s)", a.Name, ln.Addr().String(), cfg.DataDir)
	} else {
		log.Printf("[PocketContext Flow] %s running on Drop (%s, data: %s)", a.Name, cfg.Origin, cfg.DataDir)
	}

	errCh := make(chan error, 1)
	go func() {
		if err := srv.Serve(ln); err != nil && !errors.Is(err, http.ErrServerClosed) {
			errCh <- err
		}
		close(errCh)
	}()

	select {
	case <-ctx.Done():
		shutCtx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
		defer cancel()
		_ = srv.Shutdown(shutCtx)
		if hookSrv != nil {
			_ = hookSrv.Shutdown(shutCtx)
		}
		_ = eng.Drain(shutCtx, true)
		_ = st.Checkpoint()
		return nil
	case err := <-errCh:
		return err
	}
}

func envInt(name string, def int) int {
	raw := strings.TrimSpace(os.Getenv(name))
	if raw == "" {
		return def
	}
	n, err := strconv.Atoi(raw)
	if err != nil || n <= 0 {
		return def
	}
	return n
}

func firstEnv(names ...string) string {
	for _, n := range names {
		if v := strings.TrimSpace(os.Getenv(n)); v != "" {
			return v
		}
	}
	return ""
}

func sanitizeExternalHTTPSURL(raw string) string {
	s := strings.TrimSpace(raw)
	if s == "" || len(s) > 512 || !strings.HasPrefix(s, "https://") || strings.ContainsAny(s, " \t\r\n\x00") {
		return ""
	}
	return s
}
