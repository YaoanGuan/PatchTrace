package harness

import (
	"context"
	"time"
)

// GraphTask is the harness view of one graph intent task.
type GraphTask struct {
	ID          string
	Description string
	BlockedBy   []string
	Owner       string
	State       string
}

// TaskGraph adapts the persisted provenance graph intents to harness tasks.
// Implementations must delegate to the existing graph store rather than
// creating a second task store.
type TaskGraph interface {
	Ready(ctx context.Context) ([]GraphTask, error)
	Claim(ctx context.Context, id, worker string, lease time.Duration) error
	Heartbeat(ctx context.Context, id, worker string, lease time.Duration) error
	Release(ctx context.Context, id, worker string) error
	Conclude(ctx context.Context, id, worker, description, factType string) error
}
