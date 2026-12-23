package store

import (
	"context"
	"crypto/rand"
	"database/sql"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"

	_ "modernc.org/sqlite"
)

const currentSchemaVersion = 1

var migrations = []struct {
	version int
	sql     string
}{
	{
		version: 1,
		sql: `
CREATE TABLE IF NOT EXISTS schema_migrations (
	version INTEGER PRIMARY KEY,
	applied_at TEXT NOT NULL
);

CREATE TABLE IF NOT EXISTS meta (
	key TEXT PRIMARY KEY,
	value TEXT NOT NULL
);

CREATE TABLE IF NOT EXISTS secrets (
	name TEXT PRIMARY KEY,
	ciphertext BLOB NOT NULL,
	hint TEXT NOT NULL,
	updated_at TEXT NOT NULL
);

CREATE TABLE IF NOT EXISTS settings (
	name TEXT PRIMARY KEY,
	value_json TEXT NOT NULL,
	updated_at TEXT NOT NULL
);

CREATE TABLE IF NOT EXISTS oauth_tokens (
	provider_id TEXT PRIMARY KEY,
	ciphertext BLOB NOT NULL,
	expires_at TEXT,
	updated_at TEXT NOT NULL
);

CREATE TABLE IF NOT EXISTS sessions (
	id_hash TEXT PRIMARY KEY,
	email TEXT NOT NULL,
	expires_at TEXT NOT NULL,
	created_at TEXT NOT NULL
);

CREATE TABLE IF NOT EXISTS runs (
	id TEXT PRIMARY KEY,
	workflow_id TEXT NOT NULL,
	graph_version TEXT NOT NULL,
	trigger_kind TEXT NOT NULL,
	trigger_id TEXT NOT NULL DEFAULT '',
	status TEXT NOT NULL,
	input_json TEXT NOT NULL DEFAULT '',
	output_json TEXT NOT NULL DEFAULT '',
	error TEXT NOT NULL DEFAULT '',
	current_step_id TEXT NOT NULL DEFAULT '',
	parent_run_id TEXT NOT NULL DEFAULT '',
	forked_from_step TEXT NOT NULL DEFAULT '',
	pinned INTEGER NOT NULL DEFAULT 0,
	created_at TEXT NOT NULL,
	updated_at TEXT NOT NULL,
	finished_at TEXT NOT NULL DEFAULT ''
);
CREATE INDEX IF NOT EXISTS idx_runs_status_updated ON runs(status, updated_at DESC);
CREATE INDEX IF NOT EXISTS idx_runs_created ON runs(created_at DESC);

CREATE TABLE IF NOT EXISTS step_runs (
	id INTEGER PRIMARY KEY AUTOINCREMENT,
	run_id TEXT NOT NULL REFERENCES runs(id) ON DELETE CASCADE,
	step_id TEXT NOT NULL,
	status TEXT NOT NULL,
	attempt INTEGER NOT NULL DEFAULT 1,
	input_json TEXT NOT NULL DEFAULT '',
	output_json TEXT NOT NULL DEFAULT '',
	error TEXT NOT NULL DEFAULT '',
	started_at TEXT NOT NULL,
	finished_at TEXT NOT NULL DEFAULT '',
	UNIQUE(run_id, step_id)
);
CREATE INDEX IF NOT EXISTS idx_step_runs_run ON step_runs(run_id, id);

CREATE TABLE IF NOT EXISTS substeps (
	run_id TEXT NOT NULL REFERENCES runs(id) ON DELETE CASCADE,
	step_id TEXT NOT NULL,
	key TEXT NOT NULL,
	status TEXT NOT NULL,
	output_json TEXT NOT NULL DEFAULT '',
	updated_at TEXT NOT NULL,
	PRIMARY KEY(run_id, step_id, key)
);

CREATE TABLE IF NOT EXISTS step_logs (
	id INTEGER PRIMARY KEY AUTOINCREMENT,
	run_id TEXT NOT NULL REFERENCES runs(id) ON DELETE CASCADE,
	step_id TEXT NOT NULL,
	level TEXT NOT NULL,
	message TEXT NOT NULL,
	fields_json TEXT NOT NULL DEFAULT '',
	created_at TEXT NOT NULL
);
CREATE INDEX IF NOT EXISTS idx_step_logs_run ON step_logs(run_id, id);

CREATE TABLE IF NOT EXISTS timers (
	id TEXT PRIMARY KEY,
	run_id TEXT NOT NULL REFERENCES runs(id) ON DELETE CASCADE,
	step_id TEXT NOT NULL,
	key TEXT NOT NULL,
	wake_at TEXT NOT NULL,
	status TEXT NOT NULL,
	created_at TEXT NOT NULL
);
CREATE INDEX IF NOT EXISTS idx_timers_due ON timers(status, wake_at);

CREATE TABLE IF NOT EXISTS approvals (
	id TEXT PRIMARY KEY,
	run_id TEXT NOT NULL REFERENCES runs(id) ON DELETE CASCADE,
	step_id TEXT NOT NULL,
	key TEXT NOT NULL,
	title TEXT NOT NULL,
	description TEXT NOT NULL DEFAULT '',
	summary_json TEXT NOT NULL DEFAULT '',
	approve_text TEXT NOT NULL DEFAULT 'Approve',
	reject_text TEXT NOT NULL DEFAULT 'Reject',
	status TEXT NOT NULL,
	decision_json TEXT NOT NULL DEFAULT '',
	created_at TEXT NOT NULL,
	decided_at TEXT NOT NULL DEFAULT ''
);
CREATE INDEX IF NOT EXISTS idx_approvals_status ON approvals(status, created_at DESC);

CREATE TABLE IF NOT EXISTS cron_deliveries (
	delivery_id TEXT PRIMARY KEY,
	schedule_id TEXT NOT NULL DEFAULT '',
	job_name TEXT NOT NULL DEFAULT '',
	run_id TEXT NOT NULL DEFAULT '',
	received_at TEXT NOT NULL
);
`,
	},
}

// RunRecord represents a workflow execution row.
type RunRecord struct {
	ID             string          `json:"id"`
	WorkflowID     string          `json:"workflow_id"`
	GraphVersion   string          `json:"graph_version"`
	TriggerKind    string          `json:"trigger_kind"`
	TriggerID      string          `json:"trigger_id,omitempty"`
	Status         string          `json:"status"`
	Input          json.RawMessage `json:"input,omitempty"`
	Output         json.RawMessage `json:"output,omitempty"`
	Error          string          `json:"error,omitempty"`
	CurrentStepID  string          `json:"current_step_id,omitempty"`
	ParentRunID    string          `json:"parent_run_id,omitempty"`
	ForkedFromStep string          `json:"forked_from_step,omitempty"`
	Pinned         bool            `json:"pinned"`
	CreatedAt      string          `json:"created_at"`
	UpdatedAt      string          `json:"updated_at"`
	FinishedAt     string          `json:"finished_at,omitempty"`
}

// StepRunRecord represents one step's checkpointed state within a run.
type StepRunRecord struct {
	ID         int64           `json:"id"`
	RunID      string          `json:"run_id"`
	StepID     string          `json:"step_id"`
	Status     string          `json:"status"`
	Attempt    int             `json:"attempt"`
	Input      json.RawMessage `json:"input,omitempty"`
	Output     json.RawMessage `json:"output,omitempty"`
	Error      string          `json:"error,omitempty"`
	StartedAt  string          `json:"started_at"`
	FinishedAt string          `json:"finished_at,omitempty"`
}

// SubStepRecord represents a checkpointed sub-step inside a step.
type SubStepRecord struct {
	RunID     string          `json:"run_id"`
	StepID    string          `json:"step_id"`
	Key       string          `json:"key"`
	Status    string          `json:"status"`
	Output    json.RawMessage `json:"output,omitempty"`
	UpdatedAt string          `json:"updated_at"`
}

// LogRecord represents a structured log line for a step.
type LogRecord struct {
	ID        int64           `json:"id"`
	RunID     string          `json:"run_id"`
	StepID    string          `json:"step_id"`
	Level     string          `json:"level"`
	Message   string          `json:"message"`
	Fields    json.RawMessage `json:"fields,omitempty"`
	CreatedAt string          `json:"created_at"`
}

// TimerRecord represents a durable Sleep wakeup scheduled in SQLite.
type TimerRecord struct {
	ID        string `json:"id"`
	RunID     string `json:"run_id"`
	StepID    string `json:"step_id"`
	Key       string `json:"key"`
	WakeAt    string `json:"wake_at"`
	Status    string `json:"status"`
	CreatedAt string `json:"created_at"`
}

// ApprovalRecord represents a pending or decided HITL approval request.
type ApprovalRecord struct {
	ID          string          `json:"id"`
	RunID       string          `json:"run_id"`
	StepID      string          `json:"step_id"`
	Key         string          `json:"key"`
	Title       string          `json:"title"`
	Description string          `json:"description,omitempty"`
	Summary     json.RawMessage `json:"summary,omitempty"`
	ApproveText string          `json:"approve_text"`
	RejectText  string          `json:"reject_text"`
	Status      string          `json:"status"` // "pending", "approved", "rejected"
	Decision    json.RawMessage `json:"decision,omitempty"`
	CreatedAt   string          `json:"created_at"`
	DecidedAt   string          `json:"decided_at,omitempty"`
}

// SecretRow holds encrypted secret bytes and display hint.
type SecretRow struct {
	Name       string
	Ciphertext []byte
	Hint       string
	UpdatedAt  string
}

// OAuthTokenRow holds encrypted OAuth2 token payload.
type OAuthTokenRow struct {
	ProviderID string
	Ciphertext []byte
	ExpiresAt  string
	UpdatedAt  string
}

// Store wraps a single-writer pure-Go SQLite database plus blob storage.
type Store struct {
	mu      sync.RWMutex
	db      *sql.DB
	dataDir string
	dbPath  string
}

// NewID generates a URL-safe prefixed unique ID.
func NewID(prefix string) string {
	b := make([]byte, 8)
	_, _ = rand.Read(b)
	return prefix + "_" + hex.EncodeToString(b)
}

// Open initializes the data directory, opens flow.db in WAL mode, and applies forward-only migrations.
func Open(dataDir string) (*Store, error) {
	if err := os.MkdirAll(dataDir, 0o700); err != nil {
		return nil, fmt.Errorf("create data dir: %w", err)
	}
	dbPath := filepath.Join(dataDir, "flow.db")
	dsn := fmt.Sprintf("file:%s?_pragma=journal_mode(WAL)&_pragma=busy_timeout(5000)&_pragma=synchronous(NORMAL)&_pragma=foreign_keys(ON)", filepath.ToSlash(dbPath))
	db, err := sql.Open("sqlite", dsn)
	if err != nil {
		return nil, fmt.Errorf("open sqlite: %w", err)
	}
	// Single-writer discipline avoids SQLITE_BUSY under concurrent goroutines.
	db.SetMaxOpenConns(1)
	db.SetMaxIdleConns(1)

	s := &Store{db: db, dataDir: dataDir, dbPath: dbPath}
	if err := s.migrate(); err != nil {
		_ = db.Close()
		return nil, err
	}
	return s, nil
}

func (s *Store) DataDir() string { return s.dataDir }
func (s *Store) DBPath() string  { return s.dbPath }

func (s *Store) Close() error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.db == nil {
		return nil
	}
	_, _ = s.db.Exec("PRAGMA wal_checkpoint(TRUNCATE)")
	err := s.db.Close()
	s.db = nil
	return err
}

func (s *Store) migrate() error {
	// Ensure schema_migrations exists so we can check version before modifying anything.
	if _, err := s.db.Exec(`CREATE TABLE IF NOT EXISTS schema_migrations (version INTEGER PRIMARY KEY, applied_at TEXT NOT NULL)`); err != nil {
		return fmt.Errorf("init schema_migrations: %w", err)
	}
	var maxApplied int
	if err := s.db.QueryRow(`SELECT COALESCE(MAX(version), 0) FROM schema_migrations`).Scan(&maxApplied); err != nil {
		return fmt.Errorf("read schema version: %w", err)
	}
	if maxApplied > currentSchemaVersion {
		return fmt.Errorf("database schema version %d is newer than this binary supports (%d)", maxApplied, currentSchemaVersion)
	}
	for _, m := range migrations {
		if m.version <= maxApplied {
			continue
		}
		tx, err := s.db.Begin()
		if err != nil {
			return err
		}
		if _, err := tx.Exec(m.sql); err != nil {
			_ = tx.Rollback()
			return fmt.Errorf("apply migration %d: %w", m.version, err)
		}
		if _, err := tx.Exec(`INSERT INTO schema_migrations(version, applied_at) VALUES (?, ?)`, m.version, time.Now().UTC().Format(time.RFC3339)); err != nil {
			_ = tx.Rollback()
			return err
		}
		if err := tx.Commit(); err != nil {
			return err
		}
	}
	return nil
}

// Checkpoint flushes WAL pages into the main database file.
func (s *Store) Checkpoint() error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.db == nil {
		return nil
	}
	_, err := s.db.Exec("PRAGMA wal_checkpoint(TRUNCATE)")
	return err
}

// VacuumInto creates a consistent single-file snapshot at dstPath (used for platform_backup_v1).
func (s *Store) VacuumInto(dstPath string) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.db == nil {
		return errors.New("store closed")
	}
	_ = os.Remove(dstPath)
	escaped := strings.ReplaceAll(filepath.ToSlash(dstPath), "'", "''")
	_, err := s.db.Exec("VACUUM INTO '" + escaped + "'")
	return err
}

// Meta helpers
func (s *Store) GetMeta(key string) (string, error) {
	s.mu.RLock()
	defer s.mu.RUnlock()
	var val string
	err := s.db.QueryRow(`SELECT value FROM meta WHERE key = ?`, key).Scan(&val)
	if errors.Is(err, sql.ErrNoRows) {
		return "", nil
	}
	return val, err
}

func (s *Store) SetMeta(key, value string) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	_, err := s.db.Exec(`INSERT INTO meta(key, value) VALUES (?, ?) ON CONFLICT(key) DO UPDATE SET value=excluded.value`, key, value)
	return err
}

// Secrets CRUD
func (s *Store) PutSecret(name string, ciphertext []byte, hint string, now time.Time) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	_, err := s.db.Exec(`INSERT INTO secrets(name, ciphertext, hint, updated_at) VALUES (?, ?, ?, ?)
		ON CONFLICT(name) DO UPDATE SET ciphertext=excluded.ciphertext, hint=excluded.hint, updated_at=excluded.updated_at`,
		name, ciphertext, hint, now.UTC().Format(time.RFC3339))
	return err
}

func (s *Store) GetSecret(name string) (*SecretRow, error) {
	s.mu.RLock()
	defer s.mu.RUnlock()
	var row SecretRow
	err := s.db.QueryRow(`SELECT name, ciphertext, hint, updated_at FROM secrets WHERE name = ?`, name).
		Scan(&row.Name, &row.Ciphertext, &row.Hint, &row.UpdatedAt)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, nil
	}
	return &row, err
}

func (s *Store) ListSecrets() ([]SecretRow, error) {
	s.mu.RLock()
	defer s.mu.RUnlock()
	rows, err := s.db.Query(`SELECT name, hint, updated_at FROM secrets ORDER BY name`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []SecretRow
	for rows.Next() {
		var r SecretRow
		if err := rows.Scan(&r.Name, &r.Hint, &r.UpdatedAt); err != nil {
			return nil, err
		}
		out = append(out, r)
	}
	return out, rows.Err()
}

func (s *Store) DeleteSecret(name string) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	_, err := s.db.Exec(`DELETE FROM secrets WHERE name = ?`, name)
	return err
}

// Settings CRUD
func (s *Store) PutSetting(name string, val json.RawMessage, now time.Time) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	_, err := s.db.Exec(`INSERT INTO settings(name, value_json, updated_at) VALUES (?, ?, ?)
		ON CONFLICT(name) DO UPDATE SET value_json=excluded.value_json, updated_at=excluded.updated_at`,
		name, string(val), now.UTC().Format(time.RFC3339))
	return err
}

func (s *Store) GetSettings() (map[string]json.RawMessage, error) {
	s.mu.RLock()
	defer s.mu.RUnlock()
	rows, err := s.db.Query(`SELECT name, value_json FROM settings`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := make(map[string]json.RawMessage)
	for rows.Next() {
		var k, v string
		if err := rows.Scan(&k, &v); err != nil {
			return nil, err
		}
		out[k] = json.RawMessage(v)
	}
	return out, rows.Err()
}

// OAuth token CRUD
func (s *Store) PutOAuthToken(providerID string, ciphertext []byte, expiresAt time.Time, now time.Time) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	exp := ""
	if !expiresAt.IsZero() {
		exp = expiresAt.UTC().Format(time.RFC3339)
	}
	_, err := s.db.Exec(`INSERT INTO oauth_tokens(provider_id, ciphertext, expires_at, updated_at) VALUES (?, ?, ?, ?)
		ON CONFLICT(provider_id) DO UPDATE SET ciphertext=excluded.ciphertext, expires_at=excluded.expires_at, updated_at=excluded.updated_at`,
		providerID, ciphertext, exp, now.UTC().Format(time.RFC3339))
	return err
}

func (s *Store) GetOAuthToken(providerID string) (*OAuthTokenRow, error) {
	s.mu.RLock()
	defer s.mu.RUnlock()
	var row OAuthTokenRow
	err := s.db.QueryRow(`SELECT provider_id, ciphertext, COALESCE(expires_at,''), updated_at FROM oauth_tokens WHERE provider_id = ?`, providerID).
		Scan(&row.ProviderID, &row.Ciphertext, &row.ExpiresAt, &row.UpdatedAt)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, nil
	}
	return &row, err
}

func (s *Store) DeleteOAuthToken(providerID string) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	_, err := s.db.Exec(`DELETE FROM oauth_tokens WHERE provider_id = ?`, providerID)
	return err
}

// Sessions CRUD (owner sign-in persistence across restarts/sleeps)
func (s *Store) CreateSession(idHash, email string, expiresAt, now time.Time) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	_, err := s.db.Exec(`INSERT INTO sessions(id_hash, email, expires_at, created_at) VALUES (?, ?, ?, ?)`,
		idHash, email, expiresAt.UTC().Format(time.RFC3339), now.UTC().Format(time.RFC3339))
	return err
}

func (s *Store) GetSession(idHash string, now time.Time) (string, bool, error) {
	s.mu.RLock()
	defer s.mu.RUnlock()
	var email, exp string
	err := s.db.QueryRow(`SELECT email, expires_at FROM sessions WHERE id_hash = ?`, idHash).Scan(&email, &exp)
	if errors.Is(err, sql.ErrNoRows) {
		return "", false, nil
	}
	if err != nil {
		return "", false, err
	}
	t, err := time.Parse(time.RFC3339, exp)
	if err != nil || !now.Before(t) {
		return "", false, nil
	}
	return email, true, nil
}

func (s *Store) DeleteSession(idHash string) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	_, err := s.db.Exec(`DELETE FROM sessions WHERE id_hash = ?`, idHash)
	return err
}

func (s *Store) ClearSessions() error {
	s.mu.Lock()
	defer s.mu.Unlock()
	_, err := s.db.Exec(`DELETE FROM sessions`)
	return err
}

// Runs CRUD
func (s *Store) CreateRun(r RunRecord) error {
	spilledIn, err := s.SpillPayload(r.Input)
	if err != nil {
		return err
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	pinned := 0
	if r.Pinned {
		pinned = 1
	}
	_, err = s.db.Exec(`INSERT INTO runs(id, workflow_id, graph_version, trigger_kind, trigger_id, status, input_json, output_json, error, current_step_id, parent_run_id, forked_from_step, pinned, created_at, updated_at, finished_at)
		VALUES (?, ?, ?, ?, ?, ?, ?, '', ?, ?, ?, ?, ?, ?, ?, ?)`,
		r.ID, r.WorkflowID, r.GraphVersion, r.TriggerKind, r.TriggerID, r.Status, spilledIn, r.Error,
		r.CurrentStepID, r.ParentRunID, r.ForkedFromStep, pinned, r.CreatedAt, r.UpdatedAt, r.FinishedAt)
	return err
}

func (s *Store) UpdateRun(id, status, currentStep, errMsg string, output json.RawMessage, now time.Time, finished bool) error {
	spilledOut := ""
	if len(output) > 0 {
		var err error
		spilledOut, err = s.SpillPayload(output)
		if err != nil {
			return err
		}
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	ts := now.UTC().Format(time.RFC3339Nano)
	fin := ""
	if finished {
		fin = ts
	}
	if len(output) > 0 {
		_, err := s.db.Exec(`UPDATE runs SET status=?, current_step_id=?, error=?, output_json=?, updated_at=?, finished_at=CASE WHEN ?!='' THEN ? ELSE finished_at END WHERE id=?`,
			status, currentStep, errMsg, spilledOut, ts, fin, fin, id)
		return err
	}
	_, err := s.db.Exec(`UPDATE runs SET status=?, current_step_id=?, error=?, updated_at=?, finished_at=CASE WHEN ?!='' THEN ? ELSE finished_at END WHERE id=?`,
		status, currentStep, errMsg, ts, fin, fin, id)
	return err
}

func (s *Store) GetRun(id string) (*RunRecord, error) {
	s.mu.RLock()
	var r RunRecord
	var inStr, outStr string
	var pinned int
	err := s.db.QueryRow(`SELECT id, workflow_id, graph_version, trigger_kind, trigger_id, status, input_json, output_json, error, current_step_id, parent_run_id, forked_from_step, pinned, created_at, updated_at, finished_at FROM runs WHERE id = ?`, id).
		Scan(&r.ID, &r.WorkflowID, &r.GraphVersion, &r.TriggerKind, &r.TriggerID, &r.Status, &inStr, &outStr, &r.Error, &r.CurrentStepID, &r.ParentRunID, &r.ForkedFromStep, &pinned, &r.CreatedAt, &r.UpdatedAt, &r.FinishedAt)
	s.mu.RUnlock()
	if errors.Is(err, sql.ErrNoRows) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	r.Pinned = pinned == 1
	r.Input, _ = s.HydratePayload(inStr)
	r.Output, _ = s.HydratePayload(outStr)
	return &r, nil
}

func (s *Store) ListRuns(limit int, statusFilter string) ([]RunRecord, error) {
	if limit <= 0 || limit > 200 {
		limit = 50
	}
	s.mu.RLock()
	var rows *sql.Rows
	var err error
	if statusFilter != "" {
		rows, err = s.db.Query(`SELECT id, workflow_id, graph_version, trigger_kind, trigger_id, status, input_json, output_json, error, current_step_id, parent_run_id, forked_from_step, pinned, created_at, updated_at, finished_at FROM runs WHERE status = ? ORDER BY created_at DESC LIMIT ?`, statusFilter, limit)
	} else {
		rows, err = s.db.Query(`SELECT id, workflow_id, graph_version, trigger_kind, trigger_id, status, input_json, output_json, error, current_step_id, parent_run_id, forked_from_step, pinned, created_at, updated_at, finished_at FROM runs ORDER BY created_at DESC LIMIT ?`, limit)
	}
	if err != nil {
		s.mu.RUnlock()
		return nil, err
	}
	var out []RunRecord
	var rawPairs [][2]string
	for rows.Next() {
		var r RunRecord
		var inStr, outStr string
		var pinned int
		if err := rows.Scan(&r.ID, &r.WorkflowID, &r.GraphVersion, &r.TriggerKind, &r.TriggerID, &r.Status, &inStr, &outStr, &r.Error, &r.CurrentStepID, &r.ParentRunID, &r.ForkedFromStep, &pinned, &r.CreatedAt, &r.UpdatedAt, &r.FinishedAt); err != nil {
			rows.Close()
			s.mu.RUnlock()
			return nil, err
		}
		r.Pinned = pinned == 1
		out = append(out, r)
		rawPairs = append(rawPairs, [2]string{inStr, outStr})
	}
	err = rows.Err()
	rows.Close()
	s.mu.RUnlock()
	if err != nil {
		return nil, err
	}
	for i := range out {
		out[i].Input, _ = s.HydratePayload(rawPairs[i][0])
		out[i].Output, _ = s.HydratePayload(rawPairs[i][1])
	}
	return out, nil
}

func (s *Store) ListRunsByStatuses(statuses ...string) ([]RunRecord, error) {
	if len(statuses) == 0 {
		return nil, nil
	}
	placeholders := make([]string, len(statuses))
	args := make([]any, len(statuses))
	for i, st := range statuses {
		placeholders[i] = "?"
		args[i] = st
	}
	s.mu.RLock()
	rows, err := s.db.Query(`SELECT id, workflow_id, graph_version, trigger_kind, trigger_id, status, input_json, output_json, error, current_step_id, parent_run_id, forked_from_step, pinned, created_at, updated_at, finished_at FROM runs WHERE status IN (`+strings.Join(placeholders, ",")+`) ORDER BY created_at ASC`, args...)
	if err != nil {
		s.mu.RUnlock()
		return nil, err
	}
	var out []RunRecord
	var rawPairs [][2]string
	for rows.Next() {
		var r RunRecord
		var inStr, outStr string
		var pinned int
		if err := rows.Scan(&r.ID, &r.WorkflowID, &r.GraphVersion, &r.TriggerKind, &r.TriggerID, &r.Status, &inStr, &outStr, &r.Error, &r.CurrentStepID, &r.ParentRunID, &r.ForkedFromStep, &pinned, &r.CreatedAt, &r.UpdatedAt, &r.FinishedAt); err != nil {
			rows.Close()
			s.mu.RUnlock()
			return nil, err
		}
		r.Pinned = pinned == 1
		out = append(out, r)
		rawPairs = append(rawPairs, [2]string{inStr, outStr})
	}
	err = rows.Err()
	rows.Close()
	s.mu.RUnlock()
	if err != nil {
		return nil, err
	}
	for i := range out {
		out[i].Input, _ = s.HydratePayload(rawPairs[i][0])
		out[i].Output, _ = s.HydratePayload(rawPairs[i][1])
	}
	return out, nil
}

// HasChildRun reports whether another run was already forked (replayed) from parentRunID.
func (s *Store) HasChildRun(parentRunID string) (bool, error) {
	s.mu.RLock()
	defer s.mu.RUnlock()
	var n int
	err := s.db.QueryRow(`SELECT COUNT(*) FROM runs WHERE parent_run_id = ?`, parentRunID).Scan(&n)
	return n > 0, err
}

// StepRuns CRUD
func (s *Store) UpsertStepRun(sr StepRunRecord) error {
	spilledIn, err := s.SpillPayload(sr.Input)
	if err != nil {
		return err
	}
	spilledOut, err := s.SpillPayload(sr.Output)
	if err != nil {
		return err
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	_, err = s.db.Exec(`INSERT INTO step_runs(run_id, step_id, status, attempt, input_json, output_json, error, started_at, finished_at)
		VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?)
		ON CONFLICT(run_id, step_id) DO UPDATE SET
			status=excluded.status,
			attempt=excluded.attempt,
			input_json=CASE WHEN excluded.input_json!='' THEN excluded.input_json ELSE step_runs.input_json END,
			output_json=CASE WHEN excluded.output_json!='' THEN excluded.output_json ELSE step_runs.output_json END,
			error=excluded.error,
			finished_at=excluded.finished_at`,
		sr.RunID, sr.StepID, sr.Status, sr.Attempt, spilledIn, spilledOut, sr.Error, sr.StartedAt, sr.FinishedAt)
	return err
}

func (s *Store) ListStepRuns(runID string) ([]StepRunRecord, error) {
	s.mu.RLock()
	rows, err := s.db.Query(`SELECT id, run_id, step_id, status, attempt, input_json, output_json, error, started_at, finished_at FROM step_runs WHERE run_id = ? ORDER BY id ASC`, runID)
	if err != nil {
		s.mu.RUnlock()
		return nil, err
	}
	var out []StepRunRecord
	var pairs [][2]string
	for rows.Next() {
		var r StepRunRecord
		var inStr, outStr string
		if err := rows.Scan(&r.ID, &r.RunID, &r.StepID, &r.Status, &r.Attempt, &inStr, &outStr, &r.Error, &r.StartedAt, &r.FinishedAt); err != nil {
			rows.Close()
			s.mu.RUnlock()
			return nil, err
		}
		out = append(out, r)
		pairs = append(pairs, [2]string{inStr, outStr})
	}
	err = rows.Err()
	rows.Close()
	s.mu.RUnlock()
	if err != nil {
		return nil, err
	}
	for i := range out {
		out[i].Input, _ = s.HydratePayload(pairs[i][0])
		out[i].Output, _ = s.HydratePayload(pairs[i][1])
	}
	return out, nil
}

// SubSteps CRUD
func (s *Store) GetSubStep(runID, stepID, key string) (*SubStepRecord, error) {
	s.mu.RLock()
	var r SubStepRecord
	var outStr string
	err := s.db.QueryRow(`SELECT run_id, step_id, key, status, output_json, updated_at FROM substeps WHERE run_id=? AND step_id=? AND key=?`, runID, stepID, key).
		Scan(&r.RunID, &r.StepID, &r.Key, &r.Status, &outStr, &r.UpdatedAt)
	s.mu.RUnlock()
	if errors.Is(err, sql.ErrNoRows) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	r.Output, _ = s.HydratePayload(outStr)
	return &r, nil
}

func (s *Store) PutSubStep(r SubStepRecord) error {
	spilledOut, err := s.SpillPayload(r.Output)
	if err != nil {
		return err
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	_, err = s.db.Exec(`INSERT INTO substeps(run_id, step_id, key, status, output_json, updated_at) VALUES (?, ?, ?, ?, ?, ?)
		ON CONFLICT(run_id, step_id, key) DO UPDATE SET status=excluded.status, output_json=excluded.output_json, updated_at=excluded.updated_at`,
		r.RunID, r.StepID, r.Key, r.Status, spilledOut, r.UpdatedAt)
	return err
}

func (s *Store) ListSubSteps(runID string) ([]SubStepRecord, error) {
	s.mu.RLock()
	rows, err := s.db.Query(`SELECT run_id, step_id, key, status, output_json, updated_at FROM substeps WHERE run_id = ? ORDER BY updated_at ASC`, runID)
	if err != nil {
		s.mu.RUnlock()
		return nil, err
	}
	var out []SubStepRecord
	var rawOuts []string
	for rows.Next() {
		var r SubStepRecord
		var outStr string
		if err := rows.Scan(&r.RunID, &r.StepID, &r.Key, &r.Status, &outStr, &r.UpdatedAt); err != nil {
			rows.Close()
			s.mu.RUnlock()
			return nil, err
		}
		out = append(out, r)
		rawOuts = append(rawOuts, outStr)
	}
	err = rows.Err()
	rows.Close()
	s.mu.RUnlock()
	if err != nil {
		return nil, err
	}
	for i := range out {
		out[i].Output, _ = s.HydratePayload(rawOuts[i])
	}
	return out, nil
}

// Logs CRUD
func (s *Store) AppendLog(runID, stepID, level, message string, fields json.RawMessage, now time.Time) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	_, err := s.db.Exec(`INSERT INTO step_logs(run_id, step_id, level, message, fields_json, created_at) VALUES (?, ?, ?, ?, ?, ?)`,
		runID, stepID, level, message, string(fields), now.UTC().Format(time.RFC3339Nano))
	return err
}

func (s *Store) ListLogs(runID string) ([]LogRecord, error) {
	s.mu.RLock()
	defer s.mu.RUnlock()
	rows, err := s.db.Query(`SELECT id, run_id, step_id, level, message, fields_json, created_at FROM step_logs WHERE run_id = ? ORDER BY id ASC`, runID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []LogRecord
	for rows.Next() {
		var r LogRecord
		var fj string
		if err := rows.Scan(&r.ID, &r.RunID, &r.StepID, &r.Level, &r.Message, &fj, &r.CreatedAt); err != nil {
			return nil, err
		}
		if fj != "" {
			r.Fields = json.RawMessage(fj)
		}
		out = append(out, r)
	}
	return out, rows.Err()
}

// Timers CRUD
func (s *Store) CreateTimer(t TimerRecord) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	_, err := s.db.Exec(`INSERT INTO timers(id, run_id, step_id, key, wake_at, status, created_at) VALUES (?, ?, ?, ?, ?, ?, ?)`,
		t.ID, t.RunID, t.StepID, t.Key, t.WakeAt, t.Status, t.CreatedAt)
	return err
}

func (s *Store) ListDueTimers(now time.Time) ([]TimerRecord, error) {
	s.mu.RLock()
	defer s.mu.RUnlock()
	rows, err := s.db.Query(`SELECT id, run_id, step_id, key, wake_at, status, created_at FROM timers WHERE status = 'pending' AND wake_at <= ? ORDER BY wake_at ASC`, now.UTC().Format(time.RFC3339Nano))
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []TimerRecord
	for rows.Next() {
		var t TimerRecord
		if err := rows.Scan(&t.ID, &t.RunID, &t.StepID, &t.Key, &t.WakeAt, &t.Status, &t.CreatedAt); err != nil {
			return nil, err
		}
		out = append(out, t)
	}
	return out, rows.Err()
}

func (s *Store) CompleteTimer(id string) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	_, err := s.db.Exec(`UPDATE timers SET status = 'fired' WHERE id = ?`, id)
	return err
}

// Approvals CRUD
func (s *Store) CreateApproval(a ApprovalRecord) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	_, err := s.db.Exec(`INSERT INTO approvals(id, run_id, step_id, key, title, description, summary_json, approve_text, reject_text, status, decision_json, created_at, decided_at)
		VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, '', ?, '')`,
		a.ID, a.RunID, a.StepID, a.Key, a.Title, a.Description, string(a.Summary), a.ApproveText, a.RejectText, a.Status, a.CreatedAt)
	return err
}

func (s *Store) GetApproval(id string) (*ApprovalRecord, error) {
	s.mu.RLock()
	defer s.mu.RUnlock()
	var a ApprovalRecord
	var sumStr, decStr string
	err := s.db.QueryRow(`SELECT id, run_id, step_id, key, title, description, summary_json, approve_text, reject_text, status, decision_json, created_at, decided_at FROM approvals WHERE id = ?`, id).
		Scan(&a.ID, &a.RunID, &a.StepID, &a.Key, &a.Title, &a.Description, &sumStr, &a.ApproveText, &a.RejectText, &a.Status, &decStr, &a.CreatedAt, &a.DecidedAt)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	if sumStr != "" {
		a.Summary = json.RawMessage(sumStr)
	}
	if decStr != "" {
		a.Decision = json.RawMessage(decStr)
	}
	return &a, nil
}

func (s *Store) ListApprovals(statusFilter string) ([]ApprovalRecord, error) {
	s.mu.RLock()
	defer s.mu.RUnlock()
	var rows *sql.Rows
	var err error
	if statusFilter != "" {
		rows, err = s.db.Query(`SELECT id, run_id, step_id, key, title, description, summary_json, approve_text, reject_text, status, decision_json, created_at, decided_at FROM approvals WHERE status = ? ORDER BY created_at DESC`, statusFilter)
	} else {
		rows, err = s.db.Query(`SELECT id, run_id, step_id, key, title, description, summary_json, approve_text, reject_text, status, decision_json, created_at, decided_at FROM approvals ORDER BY created_at DESC LIMIT 100`)
	}
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []ApprovalRecord
	for rows.Next() {
		var a ApprovalRecord
		var sumStr, decStr string
		if err := rows.Scan(&a.ID, &a.RunID, &a.StepID, &a.Key, &a.Title, &a.Description, &sumStr, &a.ApproveText, &a.RejectText, &a.Status, &decStr, &a.CreatedAt, &a.DecidedAt); err != nil {
			return nil, err
		}
		if sumStr != "" {
			a.Summary = json.RawMessage(sumStr)
		}
		if decStr != "" {
			a.Decision = json.RawMessage(decStr)
		}
		out = append(out, a)
	}
	return out, rows.Err()
}

func (s *Store) ResolveApproval(id, status string, decision json.RawMessage, now time.Time) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	res, err := s.db.Exec(`UPDATE approvals SET status=?, decision_json=?, decided_at=? WHERE id=? AND status='pending'`,
		status, string(decision), now.UTC().Format(time.RFC3339), id)
	if err != nil {
		return err
	}
	n, _ := res.RowsAffected()
	if n == 0 {
		return errors.New("approval is already decided or not found")
	}
	return nil
}

// Cron delivery idempotency
func (s *Store) RecordCronDelivery(deliveryID, scheduleID, jobName, runID string, now time.Time) (bool, error) {
	if deliveryID == "" {
		return true, nil
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	res, err := s.db.Exec(`INSERT OR IGNORE INTO cron_deliveries(delivery_id, schedule_id, job_name, run_id, received_at) VALUES (?, ?, ?, ?, ?)`,
		deliveryID, scheduleID, jobName, runID, now.UTC().Format(time.RFC3339))
	if err != nil {
		return false, err
	}
	n, _ := res.RowsAffected()
	return n > 0, nil
}

// PruneOldPayloads trims payloads of completed non-pinned runs older than maxAge
// to keep SQLite compact on long-running workflows.
func (s *Store) PruneOldPayloads(ctx context.Context, maxAge time.Duration, now time.Time) (int64, error) {
	cutoff := now.Add(-maxAge).UTC().Format(time.RFC3339)
	s.mu.Lock()
	defer s.mu.Unlock()
	res, err := s.db.ExecContext(ctx, `UPDATE step_runs SET input_json='', output_json=''
		WHERE run_id IN (SELECT id FROM runs WHERE status='completed' AND pinned=0 AND finished_at != '' AND finished_at < ?)`, cutoff)
	if err != nil {
		return 0, err
	}
	n, _ := res.RowsAffected()
	return n, nil
}

// RestorePortableFrom replaces portable tables (settings, runs, step_runs, substeps,
// step_logs, timers, approvals) from a validated snapshot database in one transaction,
// while preserving volume-bound owner meta and local encryption key.
func (s *Store) RestorePortableFrom(srcDBPath string) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	escaped := strings.ReplaceAll(filepath.ToSlash(srcDBPath), "'", "''")
	if _, err := s.db.Exec("ATTACH DATABASE '" + escaped + "' AS restore_src"); err != nil {
		return fmt.Errorf("attach restore db: %w", err)
	}
	defer func() { _, _ = s.db.Exec("DETACH DATABASE restore_src") }()

	tx, err := s.db.Begin()
	if err != nil {
		return err
	}
	stmts := []string{
		"DELETE FROM approvals",
		"DELETE FROM timers",
		"DELETE FROM step_logs",
		"DELETE FROM substeps",
		"DELETE FROM step_runs",
		"DELETE FROM runs",
		"DELETE FROM settings",
		"INSERT INTO settings SELECT * FROM restore_src.settings",
		"INSERT INTO runs SELECT * FROM restore_src.runs",
		"INSERT INTO step_runs SELECT * FROM restore_src.step_runs",
		"INSERT INTO substeps SELECT * FROM restore_src.substeps",
		"INSERT INTO step_logs SELECT * FROM restore_src.step_logs",
		"INSERT INTO timers SELECT * FROM restore_src.timers",
		"INSERT INTO approvals SELECT * FROM restore_src.approvals",
	}
	for _, q := range stmts {
		if _, err := tx.Exec(q); err != nil {
			_ = tx.Rollback()
			return fmt.Errorf("restore statement %q: %w", q, err)
		}
	}
	return tx.Commit()
}
