package dispatch

import (
	"database/sql"
	"fmt"
	"os"
	"path/filepath"
	"time"

	_ "modernc.org/sqlite"
)

// TaskUsage is one metered worker call. TotalTokens is the project's
// cumulative total after the call, so ProjectTotal can take the maximum and
// stay correct even when calls in the same project overlap. DeltaTokens is
// this call's share and is informational under concurrency.
type TaskUsage struct {
	ProjectID   string
	TaskType    string
	IntentID    string
	DeltaTokens int64
	TotalTokens int64
	CreatedAt   time.Time
}

// UsageStore persists per-project LLM token usage for the graph lane. It is
// observational: a missing or broken store never changes scheduling.
type UsageStore struct {
	db *sql.DB
}

// OpenUsageStore opens (or creates) the token usage database at path.
func OpenUsageStore(path string) (*UsageStore, error) {
	path = filepath.Clean(path)
	if err := os.MkdirAll(filepath.Dir(path), 0755); err != nil {
		return nil, fmt.Errorf("usage store: create dir: %w", err)
	}
	db, err := sql.Open("sqlite", path)
	if err != nil {
		return nil, fmt.Errorf("usage store: open %s: %w", path, err)
	}
	db.SetMaxOpenConns(1)
	db.SetMaxIdleConns(1)
	if _, err := db.Exec(`
		PRAGMA journal_mode=WAL;
		CREATE TABLE IF NOT EXISTS task_usage (
			id            INTEGER PRIMARY KEY AUTOINCREMENT,
			project_id    TEXT NOT NULL,
			task_type     TEXT NOT NULL,
			intent_id     TEXT NOT NULL DEFAULT '',
			delta_tokens  INTEGER NOT NULL DEFAULT 0,
			total_tokens  INTEGER NOT NULL DEFAULT 0,
			created_at    TEXT NOT NULL
		);
		CREATE INDEX IF NOT EXISTS idx_task_usage_project ON task_usage(project_id);
	`); err != nil {
		_ = db.Close()
		return nil, fmt.Errorf("usage store: init schema: %w", err)
	}
	return &UsageStore{db: db}, nil
}

// Record appends one metered call. Zero-delta calls are not recorded.
func (s *UsageStore) Record(u TaskUsage) error {
	if s == nil || s.db == nil {
		return nil
	}
	if u.DeltaTokens <= 0 {
		return nil
	}
	if u.CreatedAt.IsZero() {
		u.CreatedAt = time.Now().UTC()
	}
	_, err := s.db.Exec(`INSERT INTO task_usage
		(project_id, task_type, intent_id, delta_tokens, total_tokens, created_at)
		VALUES (?, ?, ?, ?, ?, ?)`,
		u.ProjectID, u.TaskType, u.IntentID, u.DeltaTokens, u.TotalTokens,
		u.CreatedAt.Format(time.RFC3339Nano))
	if err != nil {
		return fmt.Errorf("usage store: record: %w", err)
	}
	return nil
}

// ProjectTotal returns the highest cumulative total recorded for projectID.
// It returns 0 when the project has no rows.
func (s *UsageStore) ProjectTotal(projectID string) (int64, error) {
	if s == nil || s.db == nil {
		return 0, nil
	}
	var total int64
	err := s.db.QueryRow(`SELECT COALESCE(MAX(total_tokens), 0) FROM task_usage WHERE project_id = ?`, projectID).Scan(&total)
	if err != nil {
		return 0, fmt.Errorf("usage store: project total: %w", err)
	}
	return total, nil
}

// ProjectRows returns the recorded calls for one project in insert order.
func (s *UsageStore) ProjectRows(projectID string) ([]TaskUsage, error) {
	if s == nil || s.db == nil {
		return nil, nil
	}
	rows, err := s.db.Query(`SELECT project_id, task_type, intent_id, delta_tokens, total_tokens, created_at
		FROM task_usage WHERE project_id = ? ORDER BY id`, projectID)
	if err != nil {
		return nil, fmt.Errorf("usage store: rows: %w", err)
	}
	defer rows.Close()
	var out []TaskUsage
	for rows.Next() {
		var u TaskUsage
		var created string
		if err := rows.Scan(&u.ProjectID, &u.TaskType, &u.IntentID, &u.DeltaTokens, &u.TotalTokens, &created); err != nil {
			return nil, fmt.Errorf("usage store: scan row: %w", err)
		}
		u.CreatedAt, _ = time.Parse(time.RFC3339Nano, created)
		out = append(out, u)
	}
	return out, rows.Err()
}

// Close releases the database.
func (s *UsageStore) Close() error {
	if s == nil || s.db == nil {
		return nil
	}
	return s.db.Close()
}
