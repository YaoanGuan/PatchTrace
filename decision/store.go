package decision

import (
	"context"
	"database/sql"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"time"

	_ "modernc.org/sqlite"
)

// Meta is the audit envelope persisted beside a claim decision. Model,
// Threshold and Decision are first-class columns in the claims table.
type Meta struct {
	CostTokens int64
	LatencyMS  int64
	Outcome    string
	Model      string
	Threshold  float64
	Decision   string
}

// Record is one persisted claim decision read back from the store.
type Record struct {
	Claim      Claim
	Result     Result
	Meta       Meta
	ReviewedBy string
	CreatedAt  time.Time
}

// ClaimStore persists claim decisions for audit and later reflex mining.
type ClaimStore interface {
	Save(context.Context, Claim, Result, Meta) error
	ListBySignature(context.Context, string) ([]Record, error)
	CountBySignature(context.Context, string) (int, error)
}

// claimTimeLayout is fixed-width UTC so SQLite text ordering matches time
// ordering.
const claimTimeLayout = "2006-01-02T15:04:05.000000000Z07:00"

const claimsSchema = `
CREATE TABLE IF NOT EXISTS claims (
  id TEXT PRIMARY KEY, project_id TEXT, task_type TEXT, point TEXT, signature TEXT,
  content TEXT, options_json TEXT, features_json TEXT, args_json TEXT, result_json TEXT,
  model TEXT, threshold REAL, decision TEXT,
  cost_tokens INTEGER, latency_ms INTEGER, outcome TEXT, reviewed_by TEXT,
  created_at TEXT, updated_at TEXT
);
CREATE INDEX IF NOT EXISTS idx_claims_signature ON claims(signature);
`

// claimHistorySchema is the append-only audit log. Every Save writes one row, so
// re-judging a claim ID never destroys the earlier decision. ListBySignature and
// CountBySignature read this table; claims is the current-state view.
const claimHistorySchema = `
CREATE TABLE IF NOT EXISTS claim_history (
  seq INTEGER PRIMARY KEY AUTOINCREMENT,
  id TEXT, project_id TEXT, task_type TEXT, point TEXT, signature TEXT,
  content TEXT, options_json TEXT, features_json TEXT, args_json TEXT, result_json TEXT,
  model TEXT, threshold REAL, decision TEXT,
  cost_tokens INTEGER, latency_ms INTEGER, outcome TEXT, reviewed_by TEXT,
  created_at TEXT, updated_at TEXT
);
CREATE INDEX IF NOT EXISTS idx_claim_history_signature ON claim_history(signature);
`

// SQLiteClaimStore is the SQLite-backed ClaimStore. It is safe for concurrent
// use: one connection serializes writers, and every Save runs in a transaction.
type SQLiteClaimStore struct {
	db *sql.DB
}

var _ ClaimStore = (*SQLiteClaimStore)(nil)

// OpenClaimStore opens (or creates) the reflex database at path and applies the
// claims schema. WAL journaling and a busy timeout are enabled on the retained
// connection.
func OpenClaimStore(path string) (*SQLiteClaimStore, error) {
	if strings.TrimSpace(path) == "" {
		return nil, fmt.Errorf("%w: database path is required", ErrInvalid)
	}
	if dir := filepath.Dir(path); dir != "" && dir != "." {
		if err := os.MkdirAll(dir, 0o755); err != nil {
			return nil, fmt.Errorf("decision: create data directory: %w", err)
		}
	}

	db, err := sql.Open("sqlite", path)
	if err != nil {
		return nil, fmt.Errorf("decision: open sqlite: %w", err)
	}
	db.SetMaxOpenConns(1)
	db.SetMaxIdleConns(1)
	if err := migrateClaimStore(db, path); err != nil {
		_ = db.Close()
		return nil, err
	}
	return &SQLiteClaimStore{db: db}, nil
}

// Close releases the database handle. It is safe to call more than once.
func (s *SQLiteClaimStore) Close() error {
	if s == nil || s.db == nil {
		return nil
	}
	err := s.db.Close()
	s.db = nil
	return err
}

func migrateClaimStore(db *sql.DB, path string) error {
	if _, err := db.Exec(`PRAGMA busy_timeout=5000`); err != nil {
		return fmt.Errorf("decision: set busy_timeout: %w", err)
	}
	if !isMemoryPath(path) {
		var journalMode string
		if err := db.QueryRow(`PRAGMA journal_mode=WAL`).Scan(&journalMode); err != nil {
			return fmt.Errorf("decision: enable WAL: %w", err)
		}
		if !strings.EqualFold(journalMode, "wal") {
			return fmt.Errorf("decision: journal_mode = %q, want wal", journalMode)
		}
	}
	if _, err := db.Exec(claimsSchema); err != nil {
		return fmt.Errorf("decision: apply claims schema: %w", err)
	}
	if err := ensureClaimColumns(db); err != nil {
		return err
	}
	if _, err := db.Exec(claimHistorySchema); err != nil {
		return fmt.Errorf("decision: apply claim history schema: %w", err)
	}
	if err := backfillClaimHistory(db); err != nil {
		return err
	}
	return nil
}

// ensureClaimColumns adds the columns introduced after the first claims schema.
// CREATE TABLE IF NOT EXISTS leaves an existing table untouched, so an old
// database must be migrated in place.
func ensureClaimColumns(db *sql.DB) error {
	rows, err := db.Query(`PRAGMA table_info(claims)`)
	if err != nil {
		return fmt.Errorf("decision: read claims columns: %w", err)
	}
	have := map[string]bool{}
	for rows.Next() {
		var (
			cid     int
			name    string
			typ     string
			notNull int
			dflt    sql.NullString
			pk      int
		)
		if err := rows.Scan(&cid, &name, &typ, &notNull, &dflt, &pk); err != nil {
			rows.Close()
			return fmt.Errorf("decision: scan claims columns: %w", err)
		}
		have[name] = true
	}
	if err := rows.Err(); err != nil {
		rows.Close()
		return fmt.Errorf("decision: iterate claims columns: %w", err)
	}
	rows.Close()

	if !have["args_json"] {
		if _, err := db.Exec(`ALTER TABLE claims ADD COLUMN args_json TEXT`); err != nil {
			return fmt.Errorf("decision: add claims.args_json: %w", err)
		}
	}
	if !have["updated_at"] {
		if _, err := db.Exec(`ALTER TABLE claims ADD COLUMN updated_at TEXT`); err != nil {
			return fmt.Errorf("decision: add claims.updated_at: %w", err)
		}
	}
	return nil
}

// backfillClaimHistory seeds the history table from an upgraded claims table
// exactly once. It is a no-op when history already has rows (including on a
// fresh database after the first Save).
func backfillClaimHistory(db *sql.DB) error {
	if _, err := db.Exec(`
INSERT INTO claim_history (
  id, project_id, task_type, point, signature, content, options_json,
  features_json, args_json, result_json, model, threshold, decision, cost_tokens,
  latency_ms, outcome, reviewed_by, created_at, updated_at
)
SELECT id, project_id, task_type, point, signature, content, options_json,
  features_json, args_json, result_json, model, threshold, decision, cost_tokens,
  latency_ms, outcome, reviewed_by, created_at, updated_at
FROM claims
WHERE NOT EXISTS (SELECT 1 FROM claim_history LIMIT 1)`); err != nil {
		return fmt.Errorf("decision: backfill claim history: %w", err)
	}
	return nil
}

func isMemoryPath(path string) bool {
	return path == ":memory:" || strings.Contains(path, "mode=memory")
}

// Save persists one claim decision in a transaction. Re-saving the same claim
// ID updates the audit fields but preserves an already recorded reviewer.
func (s *SQLiteClaimStore) Save(ctx context.Context, claim Claim, result Result, meta Meta) error {
	if s == nil || s.db == nil {
		return fmt.Errorf("decision: claim store is closed")
	}
	if strings.TrimSpace(claim.ID) == "" {
		return fmt.Errorf("%w: claim id is required", ErrInvalid)
	}
	// Every read path is signature-keyed; an empty signature would make the
	// row silently unreachable, so fail closed instead of persisting it.
	if strings.TrimSpace(claim.Signature) == "" {
		return fmt.Errorf("%w: claim signature is required", ErrInvalid)
	}

	optionsJSON, err := json.Marshal(claim.Options)
	if err != nil {
		return fmt.Errorf("decision: marshal options: %w", err)
	}
	featuresJSON, err := json.Marshal(claim.Features)
	if err != nil {
		return fmt.Errorf("decision: marshal features: %w", err)
	}
	var argsJSON any
	if claim.Args != nil {
		encoded, err := json.Marshal(claim.Args)
		if err != nil {
			return fmt.Errorf("decision: marshal args: %w", err)
		}
		argsJSON = string(encoded)
	}
	resultJSON, err := json.Marshal(result)
	if err != nil {
		return fmt.Errorf("decision: marshal result: %w", err)
	}

	now := time.Now().UTC().Format(claimTimeLayout)
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return fmt.Errorf("decision: begin save: %w", err)
	}
	defer func() { _ = tx.Rollback() }()

	// One append-only history row per decision. created_at is this Save's time,
	// so ListBySignature returns the decisions in judgement order.
	if _, err := tx.ExecContext(ctx, `
INSERT INTO claim_history (
  id, project_id, task_type, point, signature, content, options_json,
  features_json, args_json, result_json, model, threshold, decision, cost_tokens,
  latency_ms, outcome, reviewed_by, created_at, updated_at
) VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, '', ?, ?)`,
		claim.ID,
		claim.ProjectID,
		claim.TaskType,
		string(claim.Point),
		claim.Signature,
		claim.Content,
		string(optionsJSON),
		string(featuresJSON),
		argsJSON,
		string(resultJSON),
		meta.Model,
		meta.Threshold,
		meta.Decision,
		meta.CostTokens,
		meta.LatencyMS,
		meta.Outcome,
		now,
		now,
	); err != nil {
		return fmt.Errorf("decision: insert claim history: %w", err)
	}

	// Current-state row. The conflict branch deliberately omits created_at and
	// reviewed_by: the original creation time and any human reviewer survive a
	// re-judgment.
	_, err = tx.ExecContext(ctx, `
INSERT INTO claims (
  id, project_id, task_type, point, signature, content, options_json,
  features_json, args_json, result_json, model, threshold, decision, cost_tokens,
  latency_ms, outcome, reviewed_by, created_at, updated_at
) VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, '', ?, ?)
ON CONFLICT(id) DO UPDATE SET
  project_id=excluded.project_id,
  task_type=excluded.task_type,
  point=excluded.point,
  signature=excluded.signature,
  content=excluded.content,
  options_json=excluded.options_json,
  features_json=excluded.features_json,
  args_json=excluded.args_json,
  result_json=excluded.result_json,
  model=excluded.model,
  threshold=excluded.threshold,
  decision=excluded.decision,
  cost_tokens=excluded.cost_tokens,
  latency_ms=excluded.latency_ms,
  outcome=excluded.outcome,
  updated_at=excluded.updated_at`,
		claim.ID,
		claim.ProjectID,
		claim.TaskType,
		string(claim.Point),
		claim.Signature,
		claim.Content,
		string(optionsJSON),
		string(featuresJSON),
		argsJSON,
		string(resultJSON),
		meta.Model,
		meta.Threshold,
		meta.Decision,
		meta.CostTokens,
		meta.LatencyMS,
		meta.Outcome,
		now,
		now,
	)
	if err != nil {
		return fmt.Errorf("decision: insert claim: %w", err)
	}
	if err := tx.Commit(); err != nil {
		return fmt.Errorf("decision: commit claim: %w", err)
	}
	return nil
}

const claimColumns = `id, project_id, task_type, point, signature, content,
	options_json, features_json, args_json, result_json, model, threshold, decision,
	cost_tokens, latency_ms, outcome, reviewed_by, created_at`

// ListBySignature returns every recorded decision with the given signature,
// oldest first (claim_history). An unknown signature yields an empty slice.
func (s *SQLiteClaimStore) ListBySignature(ctx context.Context, signature string) ([]Record, error) {
	if s == nil || s.db == nil {
		return nil, fmt.Errorf("decision: claim store is closed")
	}
	rows, err := s.db.QueryContext(ctx, `SELECT `+claimColumns+`
		FROM claim_history WHERE signature = ? ORDER BY created_at, seq`, signature)
	if err != nil {
		return nil, fmt.Errorf("decision: list claims: %w", err)
	}
	defer rows.Close()

	records := make([]Record, 0)
	for rows.Next() {
		record, err := scanClaimRecord(rows)
		if err != nil {
			return nil, err
		}
		records = append(records, record)
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("decision: iterate claims: %w", err)
	}
	return records, nil
}

// ListByIDs returns the latest recorded decision for each requested claim ID
// in input order. Blank IDs, duplicates and unknown IDs are skipped. It reads
// the current-state claims table, so a re-judged claim returns its latest row.
func (s *SQLiteClaimStore) ListByIDs(ctx context.Context, ids []string) ([]Record, error) {
	if s == nil || s.db == nil {
		return nil, fmt.Errorf("decision: claim store is closed")
	}
	unique := make([]string, 0, len(ids))
	seen := make(map[string]struct{}, len(ids))
	for _, raw := range ids {
		id := strings.TrimSpace(raw)
		if id == "" {
			continue
		}
		if _, dup := seen[id]; dup {
			continue
		}
		seen[id] = struct{}{}
		unique = append(unique, id)
	}
	if len(unique) == 0 {
		return []Record{}, nil
	}

	found := make(map[string]Record, len(unique))
	const batchSize = 400
	for start := 0; start < len(unique); start += batchSize {
		end := start + batchSize
		if end > len(unique) {
			end = len(unique)
		}
		batch := unique[start:end]
		placeholders := make([]string, len(batch))
		args := make([]any, len(batch))
		for i, id := range batch {
			placeholders[i] = "?"
			args[i] = id
		}
		rows, err := s.db.QueryContext(ctx,
			`SELECT `+claimColumns+` FROM claims WHERE id IN (`+strings.Join(placeholders, ",")+`)`,
			args...)
		if err != nil {
			return nil, fmt.Errorf("decision: list claims by id: %w", err)
		}
		for rows.Next() {
			record, err := scanClaimRecord(rows)
			if err != nil {
				rows.Close()
				return nil, err
			}
			found[record.Claim.ID] = record
		}
		if err := rows.Err(); err != nil {
			rows.Close()
			return nil, fmt.Errorf("decision: iterate claims by id: %w", err)
		}
		rows.Close()
	}

	out := make([]Record, 0, len(unique))
	for _, id := range unique {
		if record, ok := found[id]; ok {
			out = append(out, record)
		}
	}
	return out, nil
}

// CountBySignature returns how many recorded decisions share a signature.
func (s *SQLiteClaimStore) CountBySignature(ctx context.Context, signature string) (int, error) {
	if s == nil || s.db == nil {
		return 0, fmt.Errorf("decision: claim store is closed")
	}
	var count int
	if err := s.db.QueryRowContext(ctx,
		`SELECT COUNT(*) FROM claim_history WHERE signature = ?`, signature).Scan(&count); err != nil {
		return 0, fmt.Errorf("decision: count claims: %w", err)
	}
	return count, nil
}

func scanClaimRecord(sc interface{ Scan(...any) error }) (Record, error) {
	var (
		record                         Record
		point                          string
		optionsJSON, featuresJSON      string
		argsJSON                       sql.NullString
		resultJSON                     string
		costTokens, latencyMS          int64
		threshold                      float64
		createdAt                      string
		projectID, taskType, signature string
		content, model, decision       string
		outcome, reviewedBy            string
		id                             string
	)
	if err := sc.Scan(
		&id,
		&projectID,
		&taskType,
		&point,
		&signature,
		&content,
		&optionsJSON,
		&featuresJSON,
		&argsJSON,
		&resultJSON,
		&model,
		&threshold,
		&decision,
		&costTokens,
		&latencyMS,
		&outcome,
		&reviewedBy,
		&createdAt,
	); err != nil {
		return Record{}, fmt.Errorf("decision: scan claim: %w", err)
	}

	claim := Claim{
		ID:        id,
		ProjectID: projectID,
		TaskType:  taskType,
		Signature: signature,
		Content:   content,
		Point:     Point(point),
	}
	if err := json.Unmarshal([]byte(optionsJSON), &claim.Options); err != nil {
		return Record{}, fmt.Errorf("decision: decode options for %q: %w", id, err)
	}
	if err := json.Unmarshal([]byte(featuresJSON), &claim.Features); err != nil {
		return Record{}, fmt.Errorf("decision: decode features for %q: %w", id, err)
	}
	if argsJSON.Valid && strings.TrimSpace(argsJSON.String) != "" {
		if err := json.Unmarshal([]byte(argsJSON.String), &claim.Args); err != nil {
			return Record{}, fmt.Errorf("decision: decode args for %q: %w", id, err)
		}
	}

	var result Result
	if err := json.Unmarshal([]byte(resultJSON), &result); err != nil {
		return Record{}, fmt.Errorf("decision: decode result for %q: %w", id, err)
	}

	created, err := time.Parse(claimTimeLayout, createdAt)
	if err != nil {
		return Record{}, fmt.Errorf("decision: parse created_at for %q: %w", id, err)
	}

	record.Claim = claim
	record.Result = result
	record.Meta = Meta{
		CostTokens: costTokens,
		LatencyMS:  latencyMS,
		Outcome:    outcome,
		Model:      model,
		Threshold:  threshold,
		Decision:   decision,
	}
	record.ReviewedBy = reviewedBy
	record.CreatedAt = created
	return record, nil
}
