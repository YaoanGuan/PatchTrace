package reflex

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"time"

	_ "modernc.org/sqlite"
)

// Reflex is one parameterised program learned from repeated task outcomes. Its
// signature describes when the program applies; the ArgsSchema describes the
// (target-free) shape of the arguments it accepts.
type Reflex struct {
	ID         string
	Name       string
	Signature  string
	Language   string
	Entry      string
	ArgsSchema string
	Source     string
	Version    int
	Status     string
	Confidence float64
	Hits       int
	Confirms   int
	Fails      int
}

// Run is one recorded reflex invocation. Success is stored as 0/1; Parity
// carries "mismatch" when replay parity quarantined the reflex and EvidenceHash
// is the evidence.Record output hash the run produced.
type Run struct {
	ID           string
	ReflexID     string
	ProjectID    string
	IntentID     string
	ClaimID      string
	Success      bool
	TokensSaved  int64
	Parity       string
	EvidenceHash string
	Error        string
	CreatedAt    time.Time
}

// reflexTimeLayout is fixed-width UTC so SQLite text ordering matches time
// ordering.
const reflexTimeLayout = "2006-01-02T15:04:05.000000000Z07:00"

const reflexSchema = `
CREATE TABLE IF NOT EXISTS reflexes (
  id TEXT PRIMARY KEY, name TEXT, signature TEXT, language TEXT, entry TEXT,
  args_schema_json TEXT, source TEXT,
  version INTEGER, status TEXT, confidence REAL,
  hit_count INTEGER, confirm_count INTEGER, fail_count INTEGER,
  created_at TEXT, updated_at TEXT
);
CREATE TABLE IF NOT EXISTS reflex_runs (
  id TEXT PRIMARY KEY, reflex_id TEXT, project_id TEXT, intent_id TEXT,
  claim_id TEXT, success INTEGER, tokens_saved INTEGER, parity TEXT,
  evidence_hash TEXT, error TEXT, created_at TEXT
);
CREATE INDEX IF NOT EXISTS idx_reflexes_signature ON reflexes(signature, status);
CREATE INDEX IF NOT EXISTS idx_reflex_runs_reflex ON reflex_runs(reflex_id, created_at);
`

// Store is the SQLite-backed reflex catalog. It is safe for concurrent use:
// one connection serialises writers, and the counter updates run in a
// transaction.
type Store struct {
	db *sql.DB
}

// OpenStore opens (or creates) the reflex database at path and applies the
// reflexes / reflex_runs schema. WAL journaling and a busy timeout are enabled
// on the retained connection.
func OpenStore(path string) (*Store, error) {
	if strings.TrimSpace(path) == "" {
		return nil, fmt.Errorf("%w: database path is required", ErrInvalid)
	}
	if dir := filepath.Dir(path); dir != "" && dir != "." {
		if err := os.MkdirAll(dir, 0o755); err != nil {
			return nil, fmt.Errorf("reflex: create data directory: %w", err)
		}
	}

	db, err := sql.Open("sqlite", path)
	if err != nil {
		return nil, fmt.Errorf("reflex: open sqlite: %w", err)
	}
	db.SetMaxOpenConns(1)
	db.SetMaxIdleConns(1)
	if err := migrateStore(db, path); err != nil {
		_ = db.Close()
		return nil, err
	}
	return &Store{db: db}, nil
}

func migrateStore(db *sql.DB, path string) error {
	if _, err := db.Exec(`PRAGMA busy_timeout=5000`); err != nil {
		return fmt.Errorf("reflex: set busy_timeout: %w", err)
	}
	if !isMemoryPath(path) {
		var journalMode string
		if err := db.QueryRow(`PRAGMA journal_mode=WAL`).Scan(&journalMode); err != nil {
			return fmt.Errorf("reflex: enable WAL: %w", err)
		}
		if !strings.EqualFold(journalMode, "wal") {
			return fmt.Errorf("reflex: journal_mode = %q, want wal", journalMode)
		}
	}
	if _, err := db.Exec(reflexSchema); err != nil {
		return fmt.Errorf("reflex: apply schema: %w", err)
	}
	return nil
}

func isMemoryPath(path string) bool {
	return path == ":memory:" || strings.Contains(path, "mode=memory")
}

// Close releases the database handle. It is safe to call more than once.
func (s *Store) Close() error {
	if s == nil || s.db == nil {
		return nil
	}
	err := s.db.Close()
	s.db = nil
	return err
}

func (s *Store) ready() error {
	if s == nil || s.db == nil {
		return fmt.Errorf("reflex: store is closed")
	}
	return nil
}

const reflexColumns = `id, name, signature, language, entry, args_schema_json,
	source, version, status, confidence, hit_count, confirm_count, fail_count,
	created_at, updated_at`

// Save upserts one reflex by ID. The created_at timestamp is preserved on
// update; every other field, including the counters, is replaced.
func (s *Store) Save(ctx context.Context, r Reflex) error {
	if err := s.ready(); err != nil {
		return err
	}
	if strings.TrimSpace(r.ID) == "" || strings.TrimSpace(r.Signature) == "" {
		return fmt.Errorf("%w: reflex id and signature are required", ErrInvalid)
	}
	now := time.Now().UTC().Format(reflexTimeLayout)
	_, err := s.db.ExecContext(ctx, `
INSERT INTO reflexes (`+reflexColumns+`)
VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)
ON CONFLICT(id) DO UPDATE SET
  name=excluded.name,
  signature=excluded.signature,
  language=excluded.language,
  entry=excluded.entry,
  args_schema_json=excluded.args_schema_json,
  source=excluded.source,
  version=excluded.version,
  status=excluded.status,
  confidence=excluded.confidence,
  hit_count=excluded.hit_count,
  confirm_count=excluded.confirm_count,
  fail_count=excluded.fail_count,
  updated_at=excluded.updated_at`,
		r.ID, r.Name, r.Signature, r.Language, r.Entry, r.ArgsSchema,
		r.Source, r.Version, r.Status, r.Confidence, r.Hits, r.Confirms,
		r.Fails, now, now,
	)
	if err != nil {
		return fmt.Errorf("reflex: save reflex: %w", err)
	}
	return nil
}

// Active returns the highest-version active reflex for signature, or nil when
// no active reflex matches.
func (s *Store) Active(ctx context.Context, signature string) (*Reflex, error) {
	if err := s.ready(); err != nil {
		return nil, err
	}
	if strings.TrimSpace(signature) == "" {
		return nil, fmt.Errorf("%w: signature is required", ErrInvalid)
	}
	row := s.db.QueryRowContext(ctx, `SELECT `+reflexColumns+`
		FROM reflexes WHERE signature = ? AND status = 'active'
		ORDER BY version DESC, updated_at DESC LIMIT 1`, signature)
	r, err := scanReflex(row)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	return &r, nil
}

// Get returns the reflex with the given id, or nil when it does not exist.
func (s *Store) Get(ctx context.Context, reflexID string) (*Reflex, error) {
	if err := s.ready(); err != nil {
		return nil, err
	}
	id := strings.TrimSpace(reflexID)
	if id == "" {
		return nil, fmt.Errorf("%w: reflex id is required", ErrInvalid)
	}
	row := s.db.QueryRowContext(ctx, `SELECT `+reflexColumns+`
		FROM reflexes WHERE id = ?`, id)
	r, err := scanReflex(row)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	return &r, nil
}

func scanReflex(sc interface{ Scan(...any) error }) (Reflex, error) {
	var (
		r                  Reflex
		createdAt, updated string
	)
	if err := sc.Scan(
		&r.ID, &r.Name, &r.Signature, &r.Language, &r.Entry, &r.ArgsSchema,
		&r.Source, &r.Version, &r.Status, &r.Confidence, &r.Hits, &r.Confirms,
		&r.Fails, &createdAt, &updated,
	); err != nil {
		return Reflex{}, err
	}
	return r, nil
}

// RecordRun appends one reflex invocation to reflex_runs. A missing run ID is
// generated; CreatedAt defaults to now.
func (s *Store) RecordRun(ctx context.Context, run Run) error {
	if err := s.ready(); err != nil {
		return err
	}
	if strings.TrimSpace(run.ReflexID) == "" {
		return fmt.Errorf("%w: reflex id is required", ErrInvalid)
	}
	if strings.TrimSpace(run.ID) == "" {
		run.ID = newRunID()
	}
	createdAt := run.CreatedAt
	if createdAt.IsZero() {
		createdAt = time.Now().UTC()
	}
	_, err := s.db.ExecContext(ctx, `
INSERT INTO reflex_runs (id, reflex_id, project_id, intent_id, claim_id,
  success, tokens_saved, parity, evidence_hash, error, created_at)
VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)`,
		run.ID, run.ReflexID, run.ProjectID, run.IntentID, run.ClaimID,
		boolToInt(run.Success), run.TokensSaved, run.Parity, run.EvidenceHash,
		run.Error, createdAt.UTC().Format(reflexTimeLayout),
	)
	if err != nil {
		return fmt.Errorf("reflex: record run: %w", err)
	}
	return nil
}

// ListRuns returns the recorded runs for one reflex, oldest first.
func (s *Store) ListRuns(ctx context.Context, reflexID string) ([]Run, error) {
	if err := s.ready(); err != nil {
		return nil, err
	}
	rows, err := s.db.QueryContext(ctx, `
SELECT id, reflex_id, project_id, intent_id, claim_id, success, tokens_saved,
  parity, evidence_hash, error, created_at
FROM reflex_runs WHERE reflex_id = ? ORDER BY created_at, id`, reflexID)
	if err != nil {
		return nil, fmt.Errorf("reflex: list runs: %w", err)
	}
	defer rows.Close()

	runs := make([]Run, 0)
	for rows.Next() {
		var (
			run       Run
			success   int
			createdAt string
		)
		if err := rows.Scan(
			&run.ID, &run.ReflexID, &run.ProjectID, &run.IntentID, &run.ClaimID,
			&success, &run.TokensSaved, &run.Parity, &run.EvidenceHash, &run.Error,
			&createdAt,
		); err != nil {
			return nil, fmt.Errorf("reflex: scan run: %w", err)
		}
		run.Success = success != 0
		parsed, err := time.Parse(reflexTimeLayout, createdAt)
		if err != nil {
			return nil, fmt.Errorf("reflex: parse run created_at: %w", err)
		}
		run.CreatedAt = parsed
		runs = append(runs, run)
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("reflex: iterate runs: %w", err)
	}
	return runs, nil
}

// MarkHit records a successful use: hit_count grows and the consecutive failure
// counter resets so an earlier failure streak cannot accumulate across
// successes.
func (s *Store) MarkHit(ctx context.Context, reflexID string) error {
	if err := s.ready(); err != nil {
		return err
	}
	return s.execCounter(ctx, `UPDATE reflexes SET hit_count = hit_count + 1,
		fail_count = 0, updated_at = ? WHERE id = ?`, reflexID)
}

// MarkFail increments the consecutive failure counter and returns its new
// value. The caller quarantines the reflex at the configured threshold.
func (s *Store) MarkFail(ctx context.Context, reflexID string) (int, error) {
	if err := s.ready(); err != nil {
		return 0, err
	}
	id := strings.TrimSpace(reflexID)
	if id == "" {
		return 0, fmt.Errorf("%w: reflex id is required", ErrInvalid)
	}
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return 0, fmt.Errorf("reflex: begin mark fail: %w", err)
	}
	defer func() { _ = tx.Rollback() }()

	if _, err := tx.ExecContext(ctx, `UPDATE reflexes SET fail_count = fail_count + 1,
		updated_at = ? WHERE id = ?`, time.Now().UTC().Format(reflexTimeLayout), id); err != nil {
		return 0, fmt.Errorf("reflex: mark fail: %w", err)
	}
	var count int
	if err := tx.QueryRowContext(ctx,
		`SELECT fail_count FROM reflexes WHERE id = ?`, id).Scan(&count); err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			return 0, fmt.Errorf("%w: reflex %s not found", ErrInvalid, id)
		}
		return 0, fmt.Errorf("reflex: read fail count: %w", err)
	}
	if err := tx.Commit(); err != nil {
		return 0, fmt.Errorf("reflex: commit mark fail: %w", err)
	}
	return count, nil
}

// ResetFails clears the consecutive failure counter without changing the
// status.
func (s *Store) ResetFails(ctx context.Context, reflexID string) error {
	if err := s.ready(); err != nil {
		return err
	}
	return s.execCounter(ctx, `UPDATE reflexes SET fail_count = 0,
		updated_at = ? WHERE id = ?`, reflexID)
}

// Quarantine retires a reflex from matching until a human or a later replay
// promotion reactivates it.
func (s *Store) Quarantine(ctx context.Context, reflexID string) error {
	if err := s.ready(); err != nil {
		return err
	}
	id := strings.TrimSpace(reflexID)
	if id == "" {
		return fmt.Errorf("%w: reflex id is required", ErrInvalid)
	}
	if _, err := s.db.ExecContext(ctx, `UPDATE reflexes SET status = 'quarantined',
		updated_at = ? WHERE id = ?`, time.Now().UTC().Format(reflexTimeLayout), id); err != nil {
		return fmt.Errorf("reflex: quarantine: %w", err)
	}
	return nil
}

func (s *Store) execCounter(ctx context.Context, query, reflexID string) error {
	id := strings.TrimSpace(reflexID)
	if id == "" {
		return fmt.Errorf("%w: reflex id is required", ErrInvalid)
	}
	if _, err := s.db.ExecContext(ctx, query, time.Now().UTC().Format(reflexTimeLayout), id); err != nil {
		return fmt.Errorf("reflex: update counters: %w", err)
	}
	return nil
}

func boolToInt(v bool) int {
	if v {
		return 1
	}
	return 0
}

var runSeq atomic.Uint64

func newRunID() string {
	return fmt.Sprintf("run-%d-%d", time.Now().UTC().UnixNano(), runSeq.Add(1))
}
