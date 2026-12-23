package flow

import (
	"archive/zip"
	"context"
	"crypto/hmac"
	"crypto/sha256"
	"crypto/subtle"
	"database/sql"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"sync"
	"time"

	_ "modernc.org/sqlite"
)

const (
	defaultMaxBackupBytes = 512 << 20 // 512 MiB default cap unless X-Drop-Max-Bytes specifies lower
)

var (
	backupJobPattern     = regexp.MustCompile(`^[a-zA-Z0-9_-]{1,64}$`)
	peerChallengePattern = regexp.MustCompile(`^[a-fA-F0-9]{64}$`)
)

// dropHookHandler implements Drop's private guest control surface on NIBRUN_HOOK_PORT
// (forwarded from host over NibRunner vsock port 51008):
//   - POST /hooks/suspend, /hooks/resume, /hooks/terminate
//   - POST /control/cron (cron_webhook_v1)
//   - GET /control/backup-peer, GET /control/backup, POST /control/restore, GET /control/restore-status (platform_backup_v1)
type dropHookHandler struct {
	app   *App
	eng   *engine
	token string
	mu    sync.Mutex
}

func (h *dropHookHandler) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Cache-Control", "no-store")
	if r.Method == http.MethodGet && r.URL.Path == "/control/backup-peer" {
		h.handleBackupPeer(w, r)
		return
	}
	got, ok := strings.CutPrefix(r.Header.Get("Authorization"), "Bearer ")
	gotSum := sha256.Sum256([]byte(got))
	wantSum := sha256.Sum256([]byte(h.token))
	if !ok || h.token == "" || subtle.ConstantTimeCompare(gotSum[:], wantSum[:]) != 1 {
		writeError(w, http.StatusUnauthorized, "unauthorized")
		return
	}
	switch {
	case r.Method == http.MethodPost && r.URL.Path == "/hooks/suspend":
		h.handleLifecycle(w, r, "suspend")
	case r.Method == http.MethodPost && r.URL.Path == "/hooks/terminate":
		h.handleLifecycle(w, r, "terminate")
	case r.Method == http.MethodPost && r.URL.Path == "/hooks/resume":
		h.handleLifecycle(w, r, "resume")
	case r.Method == http.MethodPost && r.URL.Path == "/control/cron":
		h.handleCron(w, r)
	case r.Method == http.MethodGet && r.URL.Path == "/control/backup":
		h.handleBackupCapture(w, r)
	case r.Method == http.MethodPost && r.URL.Path == "/control/restore":
		h.handleBackupRestore(w, r)
	case r.Method == http.MethodGet && r.URL.Path == "/control/restore-status":
		h.handleRestoreStatus(w, r)
	case r.Method == http.MethodGet && r.URL.Path == "/control/inbox":
		h.handleInboxGet(w, r)
	case r.Method == http.MethodPost && r.URL.Path == "/control/inbox/action":
		h.handleInboxAction(w, r)
	case r.Method == http.MethodGet && r.URL.Path == "/status":
		writeJSON(w, http.StatusOK, map[string]any{
			"ok":            true,
			"app":           h.app.Slug,
			"version":       h.app.Version,
			"graph_version": h.app.Workflow.GraphVersion(),
			"draining":      h.eng.isClosed(),
		})
	default:
		http.NotFound(w, r)
	}
}

func (h *dropHookHandler) handleLifecycle(w http.ResponseWriter, r *http.Request, event string) {
	h.mu.Lock()
	defer h.mu.Unlock()

	if event == "resume" {
		h.eng.Resume()
		writeJSON(w, http.StatusOK, map[string]any{"event": "resume", "ok": true, "at": time.Now().UTC()})
		return
	}

	// NibRunner's default hook deadline is 10s; drain within 7s.
	drainCtx, cancel := context.WithTimeout(r.Context(), 7*time.Second)
	defer cancel()
	keepPaused := event == "terminate"
	if err := h.eng.Drain(drainCtx, keepPaused); err != nil {
		if !keepPaused {
			h.eng.Resume()
		}
		writeJSON(w, http.StatusServiceUnavailable, map[string]any{
			"event": event,
			"ok":    false,
			"stage": "drain",
			"error": err.Error(),
		})
		return
	}
	if err := h.eng.store.Checkpoint(); err != nil {
		if !keepPaused {
			h.eng.Resume()
		}
		writeJSON(w, http.StatusServiceUnavailable, map[string]any{
			"event": event,
			"ok":    false,
			"stage": "checkpoint",
			"error": err.Error(),
		})
		return
	}
	if h.eng.inboxPusher != nil {
		pushCtx, pushCancel := context.WithTimeout(r.Context(), 1500*time.Millisecond)
		_ = h.eng.inboxPusher.PushNow(pushCtx, false)
		pushCancel()
	}
	if event == "suspend" {
		// Reopen engine before returning 200 so Firecracker snapshot wake serves immediately.
		h.eng.Resume()
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"event": event,
		"ok":    true,
		"at":    time.Now().UTC(),
	})
}

func (h *dropHookHandler) handleCron(w http.ResponseWriter, r *http.Request) {
	deliveryID := strings.TrimSpace(r.Header.Get("X-Drop-Delivery-Id"))
	scheduleID := strings.TrimSpace(r.Header.Get("X-Drop-Schedule-Id"))

	var payload struct {
		Job    string          `json:"job"`
		Params json.RawMessage `json:"params"`
	}
	body, err := readBoundedBody(r.Body, 256<<10)
	if err != nil {
		writeError(w, http.StatusBadRequest, err.Error())
		return
	}
	if len(strings.TrimSpace(string(body))) > 0 {
		if err := json.Unmarshal(body, &payload); err != nil {
			writeError(w, http.StatusBadRequest, "invalid cron payload")
			return
		}
	}

	// Always wake any due durable Sleep timers whenever Drop wakes the VM via cron_webhook_v1!
	woken := h.eng.ProcessDueTimers(false)

	jobName := strings.TrimSpace(payload.Job)
	if jobName == "" || jobName == "tick" || jobName == "timers" {
		writeJSON(w, http.StatusOK, map[string]any{"ok": true, "timers_woken": woken})
		return
	}

	// Match a registered Cron trigger.
	var matched *CronTrigger
	for i := range h.app.Crons {
		if h.app.Crons[i].ID == jobName {
			matched = &h.app.Crons[i]
			break
		}
	}
	if matched == nil {
		writeError(w, http.StatusNotFound, fmt.Sprintf("unknown cron job %q", jobName))
		return
	}

	input := payload.Params
	if len(strings.TrimSpace(string(input))) == 0 || string(input) == "{}" {
		if matched.InputJSON != "" {
			input = json.RawMessage(matched.InputJSON)
		} else {
			input = json.RawMessage("{}")
		}
	}

	inserted, err := h.eng.store.RecordCronDelivery(deliveryID, scheduleID, jobName, "", h.eng.clock.Now())
	if err != nil {
		writeError(w, http.StatusInternalServerError, err.Error())
		return
	}
	if !inserted {
		writeJSON(w, http.StatusOK, map[string]any{"ok": true, "deduplicated": true, "timers_woken": woken})
		return
	}

	run, err := h.eng.StartRun("cron", matched.ID, input)
	if err != nil {
		writeError(w, http.StatusServiceUnavailable, err.Error())
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"ok":           true,
		"run_id":       run.ID,
		"timers_woken": woken,
	})
}

func (h *dropHookHandler) handleBackupPeer(w http.ResponseWriter, r *http.Request) {
	challenge := r.Header.Get("X-Drop-Challenge")
	if !peerChallengePattern.MatchString(challenge) {
		http.Error(w, "invalid challenge", http.StatusBadRequest)
		return
	}
	mac := hmac.New(sha256.New, []byte(h.token))
	_, _ = io.WriteString(mac, "drop-backup-peer/v1:"+challenge)
	w.Header().Set("X-Drop-Proof", hex.EncodeToString(mac.Sum(nil)))
	w.WriteHeader(http.StatusOK)
}

type portableBackupManifest struct {
	Format       string `json:"format"`
	App          string `json:"app"`
	Version      string `json:"version"`
	GraphVersion string `json:"graph_version"`
	CreatedAt    string `json:"created_at"`
}

func (h *dropHookHandler) handleBackupCapture(w http.ResponseWriter, r *http.Request) {
	h.mu.Lock()
	defer h.mu.Unlock()

	maxBytes := int64(defaultMaxBackupBytes)
	if raw := r.Header.Get("X-Drop-Max-Bytes"); raw != "" {
		if n, err := strconv.ParseInt(raw, 10, 64); err == nil && n > 0 && n < maxBytes {
			maxBytes = n
		}
	}

	tmpDir, err := os.MkdirTemp("", "flow-backup-*")
	if err != nil {
		http.Error(w, "backup temp failed", http.StatusInternalServerError)
		return
	}
	defer os.RemoveAll(tmpDir)

	snapDB := filepath.Join(tmpDir, "flow.db")
	if err := h.eng.store.VacuumInto(snapDB); err != nil {
		http.Error(w, "snapshot failed: "+err.Error(), http.StatusInternalServerError)
		return
	}
	// Strip volume-bound secrets, OAuth tokens, and active sessions from portable backup!
	if err := sanitizeBackupDB(snapDB); err != nil {
		http.Error(w, "sanitize backup failed", http.StatusInternalServerError)
		return
	}

	zipPath := filepath.Join(tmpDir, "backup.zip")
	if err := h.buildBackupZip(zipPath, snapDB); err != nil {
		http.Error(w, "zip failed: "+err.Error(), http.StatusInternalServerError)
		return
	}
	st, err := os.Stat(zipPath)
	if err != nil {
		http.Error(w, "stat failed", http.StatusInternalServerError)
		return
	}
	if st.Size() > maxBytes {
		http.Error(w, "backup exceeds size limit", http.StatusRequestEntityTooLarge)
		return
	}
	f, err := os.Open(zipPath)
	if err != nil {
		http.Error(w, "open failed", http.StatusInternalServerError)
		return
	}
	defer f.Close()
	w.Header().Set("Content-Type", "application/zip")
	w.Header().Set("Content-Length", strconv.FormatInt(st.Size(), 10))
	_, _ = io.Copy(w, f)
}

func sanitizeBackupDB(dbPath string) error {
	db, err := sql.Open("sqlite", "file:"+filepath.ToSlash(dbPath))
	if err != nil {
		return err
	}
	defer db.Close()
	for _, q := range []string{
		"DELETE FROM secrets",
		"DELETE FROM oauth_tokens",
		"DELETE FROM sessions",
		"VACUUM",
	} {
		if _, err := db.Exec(q); err != nil {
			return err
		}
	}
	return nil
}

func (h *dropHookHandler) buildBackupZip(zipPath, snapDB string) error {
	out, err := os.Create(zipPath)
	if err != nil {
		return err
	}
	defer out.Close()
	zw := zip.NewWriter(out)

	manifestBytes, _ := json.Marshal(portableBackupManifest{
		Format:       "drop-backup/v1",
		App:          h.app.Slug,
		Version:      h.app.Version,
		GraphVersion: h.app.Workflow.GraphVersion(),
		CreatedAt:    time.Now().UTC().Format(time.RFC3339),
	})
	if mw, err := zw.Create("manifest.json"); err != nil {
		return err
	} else if _, err := mw.Write(manifestBytes); err != nil {
		return err
	}
	if err := addFileToZip(zw, snapDB, "flow.db"); err != nil {
		return err
	}
	blobDir := h.eng.store.BlobDir()
	if entries, err := os.ReadDir(blobDir); err == nil {
		for _, ent := range entries {
			if ent.IsDir() || strings.HasSuffix(ent.Name(), ".tmp") {
				continue
			}
			_ = addFileToZip(zw, filepath.Join(blobDir, ent.Name()), "blobs/"+ent.Name())
		}
	}
	return zw.Close()
}

func addFileToZip(zw *zip.Writer, srcPath, zipName string) error {
	f, err := os.Open(srcPath)
	if err != nil {
		return err
	}
	defer f.Close()
	w, err := zw.Create(zipName)
	if err != nil {
		return err
	}
	_, err = io.Copy(w, f)
	return err
}

func (h *dropHookHandler) handleRestoreStatus(w http.ResponseWriter, r *http.Request) {
	job := r.Header.Get("X-Drop-Job")
	if !backupJobPattern.MatchString(job) {
		http.Error(w, "invalid job id", http.StatusBadRequest)
		return
	}
	applied, err := h.eng.store.GetMeta("restore_job:" + job)
	if err != nil {
		http.Error(w, "status error", http.StatusServiceUnavailable)
		return
	}
	if applied != "" {
		writeJSON(w, http.StatusOK, map[string]string{"state": "applied"})
		return
	}
	http.NotFound(w, r)
}

func (h *dropHookHandler) handleBackupRestore(w http.ResponseWriter, r *http.Request) {
	h.mu.Lock()
	defer h.mu.Unlock()

	job := r.Header.Get("X-Drop-Job")
	if !backupJobPattern.MatchString(job) {
		http.Error(w, "invalid backup job", http.StatusBadRequest)
		return
	}
	if applied, _ := h.eng.store.GetMeta("restore_job:" + job); applied != "" {
		writeJSON(w, http.StatusOK, map[string]string{"state": "applied"})
		return
	}

	tmpDir, err := os.MkdirTemp("", "flow-restore-*")
	if err != nil {
		http.Error(w, "restore temp failed", http.StatusInternalServerError)
		return
	}
	defer os.RemoveAll(tmpDir)

	zipPath := filepath.Join(tmpDir, "upload.zip")
	f, err := os.Create(zipPath)
	if err != nil {
		http.Error(w, "stage failed", http.StatusInternalServerError)
		return
	}
	if _, err := io.Copy(f, io.LimitReader(r.Body, defaultMaxBackupBytes)); err != nil {
		f.Close()
		http.Error(w, "read archive failed", http.StatusBadRequest)
		return
	}
	f.Close()

	zr, err := zip.OpenReader(zipPath)
	if err != nil {
		http.Error(w, "invalid zip archive", http.StatusUnprocessableEntity)
		return
	}
	defer zr.Close()

	var hasManifest, hasDB bool
	restoredDB := filepath.Join(tmpDir, "flow.db")
	restoredBlobs := filepath.Join(tmpDir, "blobs")
	_ = os.MkdirAll(restoredBlobs, 0o700)

	for _, item := range zr.File {
		switch {
		case item.Name == "manifest.json":
			rc, err := item.Open()
			if err != nil {
				http.Error(w, "unreadable manifest", http.StatusUnprocessableEntity)
				return
			}
			raw, _ := io.ReadAll(io.LimitReader(rc, 16<<10))
			rc.Close()
			var m portableBackupManifest
			if json.Unmarshal(raw, &m) != nil || m.Format != "drop-backup/v1" || m.App != h.app.Slug {
				http.Error(w, "incompatible backup manifest", http.StatusUnprocessableEntity)
				return
			}
			hasManifest = true
		case item.Name == "flow.db":
			if err := extractZipEntry(item, restoredDB); err != nil {
				http.Error(w, "extract db failed", http.StatusUnprocessableEntity)
				return
			}
			hasDB = true
		case strings.HasPrefix(item.Name, "blobs/") && !strings.Contains(item.Name, ".."):
			base := filepath.Base(item.Name)
			if base != "" && base != "." {
				_ = extractZipEntry(item, filepath.Join(restoredBlobs, base))
			}
		}
	}
	if !hasManifest || !hasDB {
		http.Error(w, "backup archive missing manifest.json or flow.db", http.StatusUnprocessableEntity)
		return
	}

	// Verify SQLite integrity before touching live data.
	checkDB, err := sql.Open("sqlite", "file:"+filepath.ToSlash(restoredDB))
	if err != nil {
		http.Error(w, "corrupt sqlite archive", http.StatusUnprocessableEntity)
		return
	}
	var integrity string
	err = checkDB.QueryRow("PRAGMA quick_check").Scan(&integrity)
	checkDB.Close()
	if err != nil || integrity != "ok" {
		http.Error(w, "sqlite integrity check failed", http.StatusUnprocessableEntity)
		return
	}

	drainCtx, cancel := context.WithTimeout(r.Context(), 7*time.Second)
	defer cancel()
	_ = h.eng.Drain(drainCtx, true)

	// Copy restored rows safely into live tables while preserving owner binding & volume key.
	if err := h.applyRestoredData(restoredDB, restoredBlobs, job); err != nil {
		h.eng.Resume()
		http.Error(w, "apply restore failed: "+err.Error(), http.StatusInternalServerError)
		return
	}
	_ = h.eng.store.ClearSessions()
	h.eng.Resume()
	writeJSON(w, http.StatusOK, map[string]string{"state": "applied"})
}

func (h *dropHookHandler) applyRestoredData(srcDBPath, srcBlobsDir, jobID string) error {
	if err := h.eng.store.RestorePortableFrom(srcDBPath); err != nil {
		return err
	}
	// Copy blobs to live blob dir.
	if entries, err := os.ReadDir(srcBlobsDir); err == nil {
		_ = os.MkdirAll(h.eng.store.BlobDir(), 0o700)
		for _, ent := range entries {
			if ent.IsDir() {
				continue
			}
			if data, err := os.ReadFile(filepath.Join(srcBlobsDir, ent.Name())); err == nil {
				_ = os.WriteFile(filepath.Join(h.eng.store.BlobDir(), ent.Name()), data, 0o600)
			}
		}
	}
	return h.eng.store.SetMeta("restore_job:"+jobID, time.Now().UTC().Format(time.RFC3339))
}

func extractZipEntry(item *zip.File, dst string) error {
	rc, err := item.Open()
	if err != nil {
		return err
	}
	defer rc.Close()
	out, err := os.Create(dst)
	if err != nil {
		return err
	}
	defer out.Close()
	_, err = io.Copy(out, io.LimitReader(rc, defaultMaxBackupBytes))
	return err
}

func errInvalidBackup(msg string) error { return errors.New(msg) }
