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
  content TEXT, options_json TEXT, features_json TEXT, result_json TEXT,
  model TEXT, threshold REAL, decision TEXT,
  cost_tokens INTEGER, latency_ms INTEGER, outcome TEXT, reviewed_by TEXT, created_at TEXT
);
CREATE INDEX IF NOT EXISTS idx_claims_signature ON claims(signature);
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
	resultJSON, err := json.Marshal(result)
	if err != nil {
		return fmt.Errorf("decision: marshal result: %w", err)
	}

	createdAt := time.Now().UTC().Format(claimTimeLayout)
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return fmt.Errorf("decision: begin save: %w", err)
	}
	defer func() { _ = tx.Rollback() }()

	_, err = tx.ExecContext(ctx, `
INSERT INTO claims (
  id, project_id, task_type, point, signature, content, options_json,
  features_json, result_json, model, threshold, decision, cost_tokens,
  latency_ms, outcome, reviewed_by, created_at
) VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, '', ?)
ON CONFLICT(id) DO UPDATE SET
  project_id=excluded.project_id,
  task_type=excluded.task_type,
  point=excluded.point,
  signature=excluded.signature,
  content=excluded.content,
  options_json=excluded.options_json,
  features_json=excluded.features_json,
  result_json=excluded.result_json,
  model=excluded.model,
  threshold=excluded.threshold,
  decision=excluded.decision,
  cost_tokens=excluded.cost_tokens,
  latency_ms=excluded.latency_ms,
  outcome=excluded.outcome,
  created_at=excluded.created_at`,
		claim.ID,
		claim.ProjectID,
		claim.TaskType,
		string(claim.Point),
		claim.Signature,
		claim.Content,
		string(optionsJSON),
		string(featuresJSON),
		string(resultJSON),
		meta.Model,
		meta.Threshold,
		meta.Decision,
		meta.CostTokens,
		meta.LatencyMS,
		meta.Outcome,
		createdAt,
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
	options_json, features_json, result_json, model, threshold, decision,
	cost_tokens, latency_ms, outcome, reviewed_by, created_at`

// ListBySignature returns every persisted claim with the given signature,
// oldest first. An unknown signature yields an empty slice.
func (s *SQLiteClaimStore) ListBySignature(ctx context.Context, signature string) ([]Record, error) {
	if s == nil || s.db == nil {
		return nil, fmt.Errorf("decision: claim store is closed")
	}
	rows, err := s.db.QueryContext(ctx, `SELECT `+claimColumns+`
		FROM claims WHERE signature = ? ORDER BY created_at, id`, signature)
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

// CountBySignature returns how many claims share a signature.
func (s *SQLiteClaimStore) CountBySignature(ctx context.Context, signature string) (int, error) {
	if s == nil || s.db == nil {
		return 0, fmt.Errorf("decision: claim store is closed")
	}
	var count int
	if err := s.db.QueryRowContext(ctx,
		`SELECT COUNT(*) FROM claims WHERE signature = ?`, signature).Scan(&count); err != nil {
		return 0, fmt.Errorf("decision: count claims: %w", err)
	}
	return count, nil
}

func scanClaimRecord(sc interface{ Scan(...any) error }) (Record, error) {
	var (
		record                         Record
		point                          string
		optionsJSON, featuresJSON      string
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
