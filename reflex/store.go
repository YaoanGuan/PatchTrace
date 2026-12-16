package reflex

import (
	"context"
	"crypto/sha256"
	"database/sql"
	"encoding/hex"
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
	// StatusReason explains the latest status transition (for example
	// "superseded by <id>" after promotion or "parity" after quarantine). It is
	// empty for the initial active row.
	StatusReason string
	Confidence   float64
	Hits         int
	Confirms     int
	Fails        int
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

// Fingerprint is one persisted routing basis row (spec §6 fingerprints
// table). A match carries Product/Version/SourceKeyword/Confidence; a miss is
// stored with those fields empty and only Evidence populated, so a fallback is
// auditable without fabricating a fingerprint.
type Fingerprint struct {
	ID            string
	Product       string
	Version       string
	SourceKeyword string
	Evidence      string
	Confidence    float64
	CreatedAt     time.Time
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
  status_reason TEXT, created_at TEXT, updated_at TEXT
);
CREATE TABLE IF NOT EXISTS reflex_runs (
  id TEXT PRIMARY KEY, reflex_id TEXT, project_id TEXT, intent_id TEXT,
  claim_id TEXT, success INTEGER, tokens_saved INTEGER, parity TEXT,
  evidence_hash TEXT, error TEXT, created_at TEXT
);
CREATE TABLE IF NOT EXISTS fingerprints (
  id TEXT PRIMARY KEY, product TEXT, version TEXT, source_keyword TEXT,
  evidence TEXT, confidence REAL, created_at TEXT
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
	// Databases created before T9 lack status_reason. Add it in place so an
	// existing reflex catalog opens cleanly; only the duplicate-column error is
	// tolerated (a fresh database already has the column from the schema above).
	if _, err := db.Exec(`ALTER TABLE reflexes ADD COLUMN status_reason TEXT`); err != nil {
		if !strings.Contains(strings.ToLower(err.Error()), "duplicate column") {
			return fmt.Errorf("reflex: add status_reason column: %w", err)
		}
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
	status_reason, created_at, updated_at`

// sqlExecer is satisfied by both *sql.DB and *sql.Tx, so the Save upsert can run
// standalone or inside Promote's transaction without duplicating its SQL.
type sqlExecer interface {
	ExecContext(ctx context.Context, query string, args ...any) (sql.Result, error)
}

// Save upserts one reflex by ID. The created_at timestamp is preserved on
// update; every other field, including the counters, is replaced.
func (s *Store) Save(ctx context.Context, r Reflex) error {
	if err := s.ready(); err != nil {
		return err
	}
	return saveReflex(ctx, s.db, r)
}

// saveReflex is the shared upsert behind Save and Promote.
func saveReflex(ctx context.Context, db sqlExecer, r Reflex) error {
	if strings.TrimSpace(r.ID) == "" || strings.TrimSpace(r.Signature) == "" {
		return fmt.Errorf("%w: reflex id and signature are required", ErrInvalid)
	}
	now := time.Now().UTC().Format(reflexTimeLayout)
	_, err := db.ExecContext(ctx, `
INSERT INTO reflexes (`+reflexColumns+`)
VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)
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
  status_reason=excluded.status_reason,
  updated_at=excluded.updated_at`,
		r.ID, r.Name, r.Signature, r.Language, r.Entry, r.ArgsSchema,
		r.Source, r.Version, r.Status, r.Confidence, r.Hits, r.Confirms,
		r.Fails, r.StatusReason, now, now,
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
		statusReason       sql.NullString
		createdAt, updated string
	)
	if err := sc.Scan(
		&r.ID, &r.Name, &r.Signature, &r.Language, &r.Entry, &r.ArgsSchema,
		&r.Source, &r.Version, &r.Status, &r.Confidence, &r.Hits, &r.Confirms,
		&r.Fails, &statusReason, &createdAt, &updated,
	); err != nil {
		return Reflex{}, err
	}
	// Rows migrated from a pre-T9 catalog have a NULL status_reason.
	r.StatusReason = statusReason.String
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

// RecordFingerprints appends routing basis rows to the fingerprints table. A
// missing ID is generated; CreatedAt defaults to now. Every row must carry a
// non-empty Evidence string: the routing basis is what makes a match or miss
// auditable.
func (s *Store) RecordFingerprints(ctx context.Context, entries []Fingerprint) error {
	if err := s.ready(); err != nil {
		return err
	}
	if len(entries) == 0 {
		return nil
	}
	for _, entry := range entries {
		if strings.TrimSpace(entry.Evidence) == "" {
			return fmt.Errorf("%w: fingerprint evidence is required", ErrInvalid)
		}
	}
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return fmt.Errorf("reflex: begin record fingerprints: %w", err)
	}
	defer func() { _ = tx.Rollback() }()
	now := time.Now().UTC()
	for _, entry := range entries {
		id := strings.TrimSpace(entry.ID)
		if id == "" {
			id = newFingerprintID()
		}
		createdAt := entry.CreatedAt
		if createdAt.IsZero() {
			createdAt = now
		}
		if _, err := tx.ExecContext(ctx, `
INSERT INTO fingerprints (id, product, version, source_keyword, evidence, confidence, created_at)
VALUES (?, ?, ?, ?, ?, ?, ?)`,
			id, entry.Product, entry.Version, entry.SourceKeyword, entry.Evidence,
			entry.Confidence, createdAt.UTC().Format(reflexTimeLayout),
		); err != nil {
			return fmt.Errorf("reflex: record fingerprint: %w", err)
		}
	}
	if err := tx.Commit(); err != nil {
		return fmt.Errorf("reflex: commit fingerprints: %w", err)
	}
	return nil
}

// ListFingerprints returns the recorded routing basis rows, oldest first.
func (s *Store) ListFingerprints(ctx context.Context) ([]Fingerprint, error) {
	if err := s.ready(); err != nil {
		return nil, err
	}
	rows, err := s.db.QueryContext(ctx, `
SELECT id, product, version, source_keyword, evidence, confidence, created_at
FROM fingerprints ORDER BY created_at, id`)
	if err != nil {
		return nil, fmt.Errorf("reflex: list fingerprints: %w", err)
	}
	defer rows.Close()

	out := make([]Fingerprint, 0)
	for rows.Next() {
		var (
			entry     Fingerprint
			createdAt string
		)
		if err := rows.Scan(
			&entry.ID, &entry.Product, &entry.Version, &entry.SourceKeyword,
			&entry.Evidence, &entry.Confidence, &createdAt,
		); err != nil {
			return nil, fmt.Errorf("reflex: scan fingerprint: %w", err)
		}
		parsed, err := time.Parse(reflexTimeLayout, createdAt)
		if err != nil {
			return nil, fmt.Errorf("reflex: parse fingerprint created_at: %w", err)
		}
		entry.CreatedAt = parsed
		out = append(out, entry)
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("reflex: iterate fingerprints: %w", err)
	}
	return out, nil
}

// MarkHit records a successful use: hit_count grows, the consecutive failure
// counter resets so an earlier failure streak cannot accumulate across
// successes, and confidence earns a small bonus (clamped at 1).
func (s *Store) MarkHit(ctx context.Context, reflexID string) error {
	if err := s.ready(); err != nil {
		return err
	}
	return s.execCounter(ctx, `UPDATE reflexes SET hit_count = hit_count + 1,
		fail_count = 0, confidence = MIN(1.0, confidence + 0.05),
		updated_at = ? WHERE id = ?`, reflexID)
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
		confidence = MAX(0.0, confidence - 0.1),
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

// Quarantine removes a reflex from matching until a human or a later replay
// promotion reactivates it. The optional reason (the first value is used) is
// persisted so the catalog explains why the reflex stopped matching; existing
// one-argument callers keep compiling.
func (s *Store) Quarantine(ctx context.Context, reflexID string, reason ...string) error {
	if err := s.ready(); err != nil {
		return err
	}
	id := strings.TrimSpace(reflexID)
	if id == "" {
		return fmt.Errorf("%w: reflex id is required", ErrInvalid)
	}
	statusReason := ""
	if len(reason) > 0 {
		statusReason = reason[0]
	}
	if _, err := s.db.ExecContext(ctx, `UPDATE reflexes SET status = 'quarantined',
		status_reason = ?, updated_at = ? WHERE id = ?`,
		statusReason, time.Now().UTC().Format(reflexTimeLayout), id); err != nil {
		return fmt.Errorf("reflex: quarantine: %w", err)
	}
	return nil
}

// Retire removes a reflex from matching permanently while keeping the row and
// every recorded run. It never deletes history.
func (s *Store) Retire(ctx context.Context, reflexID, reason string) error {
	if err := s.ready(); err != nil {
		return err
	}
	id := strings.TrimSpace(reflexID)
	if id == "" {
		return fmt.Errorf("%w: reflex id is required", ErrInvalid)
	}
	if _, err := s.db.ExecContext(ctx, `UPDATE reflexes SET status = 'retired',
		status_reason = ?, updated_at = ? WHERE id = ?`,
		reason, time.Now().UTC().Format(reflexTimeLayout), id); err != nil {
		return fmt.Errorf("reflex: retire: %w", err)
	}
	return nil
}

// Promote validates a replay-clean candidate, assigns the next version for its
// name, retires any currently active predecessor, and persists the new reflex.
// The retirement and insert share one transaction, so a version bump is atomic.
func (s *Store) Promote(ctx context.Context, c Candidate, parity Parity) (Reflex, error) {
	if err := s.ready(); err != nil {
		return Reflex{}, err
	}
	if parity.Mismatched > 0 || parity.Matched == 0 {
		return Reflex{}, fmt.Errorf("%w: %s", ErrParityMismatch, parityFailureReason(parity))
	}

	name := strings.TrimSpace(c.Name)
	signature := strings.TrimSpace(c.Signature)
	source := strings.TrimSpace(c.Source)
	if name == "" || signature == "" || source == "" {
		return Reflex{}, fmt.Errorf("%w: candidate name, signature and source are required", ErrInvalid)
	}
	if err := StaticCheck(source); err != nil {
		// StaticCheck distinguishes a forbidden construct (ErrForbidden) from a
		// malformed program (ErrInvalid). A rejected candidate is invalid either
		// way, so wrap both sentinels for callers that classify promote errors.
		return Reflex{}, fmt.Errorf("%w: %w", ErrInvalid, err)
	}
	if !strings.Contains(source, "function run(") {
		return Reflex{}, fmt.Errorf("%w: candidate %q is missing the function run entry", ErrInvalid, name)
	}
	if !hasTerminator(source) {
		return Reflex{}, fmt.Errorf("%w: candidate %q must finish, stop or defer", ErrInvalid, name)
	}
	if ctx == nil {
		ctx = context.Background()
	}

	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return Reflex{}, fmt.Errorf("reflex: begin promote: %w", err)
	}
	defer func() { _ = tx.Rollback() }()

	var current int
	if err := tx.QueryRowContext(ctx,
		`SELECT COALESCE(MAX(version), 0) FROM reflexes WHERE name = ?`, name).Scan(&current); err != nil {
		return Reflex{}, fmt.Errorf("reflex: read current version: %w", err)
	}
	version := current + 1
	id := fmt.Sprintf("%s-v%d-%s", name, version, sourceDigest(source))

	// Retire active predecessors by name; quarantined and retired rows are left
	// untouched, and reflex_runs is never modified.
	if _, err := tx.ExecContext(ctx,
		`UPDATE reflexes SET status = 'retired', status_reason = ?, updated_at = ?
		 WHERE name = ? AND status = 'active'`,
		"superseded by "+id, time.Now().UTC().Format(reflexTimeLayout), name); err != nil {
		return Reflex{}, fmt.Errorf("reflex: retire predecessors: %w", err)
	}

	row := Reflex{
		ID:         id,
		Name:       name,
		Signature:  signature,
		Language:   "javascript",
		Entry:      "run",
		ArgsSchema: c.ArgsSchema,
		Source:     source,
		Version:    version,
		Status:     "active",
		Confidence: 0.5,
	}
	if err := saveReflex(ctx, tx, row); err != nil {
		return Reflex{}, err
	}
	if err := tx.Commit(); err != nil {
		return Reflex{}, fmt.Errorf("reflex: commit promote: %w", err)
	}

	persisted, err := s.Get(ctx, id)
	if err != nil {
		return Reflex{}, err
	}
	if persisted == nil {
		return Reflex{}, fmt.Errorf("reflex: promoted reflex %s not found", id)
	}
	return *persisted, nil
}

// parityFailureReason explains why a Parity cannot be promoted.
func parityFailureReason(p Parity) string {
	if p.Mismatched > 0 {
		reason := fmt.Sprintf("%d of %d replayed claims mismatched", p.Mismatched, p.Matched+p.Mismatched)
		if len(p.Reasons) > 0 {
			reason += ": " + p.Reasons[0]
		}
		return reason
	}
	return "no replayed claim matched"
}

// sourceDigest is the 8-hex-character content fingerprint embedded in a
// promoted reflex ID.
func sourceDigest(src string) string {
	sum := sha256.Sum256([]byte(src))
	return hex.EncodeToString(sum[:4])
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

var fingerprintSeq atomic.Uint64

func newFingerprintID() string {
	return fmt.Sprintf("fp-%d-%d", time.Now().UTC().UnixNano(), fingerprintSeq.Add(1))
}
