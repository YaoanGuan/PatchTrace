package dispatch

import (
	"context"
	"fmt"
	"sort"
	"strings"
	"time"

	"AIxVuln/graph"
	"AIxVuln/harness"
)

// GraphTaskStore adapts graph.Store intents to harness.TaskGraph without
// creating any additional database or table.
type GraphTaskStore struct {
	store     *graph.Store
	projectID string
}

var _ harness.TaskGraph = (*GraphTaskStore)(nil)

// NewGraphTaskStore wraps the existing graph store for one project.
func NewGraphTaskStore(store *graph.Store, projectID string) *GraphTaskStore {
	return &GraphTaskStore{store: store, projectID: strings.TrimSpace(projectID)}
}

func (s *GraphTaskStore) unresolvedBlockers(ctx context.Context) (map[string][]string, error) {
	nodes, err := s.store.Nodes(ctx, s.projectID)
	if err != nil {
		return nil, err
	}
	edges, err := s.store.Edges(ctx, s.projectID)
	if err != nil {
		return nil, err
	}
	state := make(map[string]string, len(nodes))
	for _, n := range nodes {
		state[n.ID] = n.State
	}
	blockers := make(map[string]map[string]struct{})
	for _, e := range edges {
		if e.Kind != "block" || state[e.From] == "resolved" {
			continue
		}
		if blockers[e.To] == nil {
			blockers[e.To] = make(map[string]struct{})
		}
		blockers[e.To][e.From] = struct{}{}
	}
	out := make(map[string][]string, len(blockers))
	for target, set := range blockers {
		ids := make([]string, 0, len(set))
		for id := range set {
			ids = append(ids, id)
		}
		sort.Strings(ids)
		out[target] = ids
	}
	return out, nil
}

// Ready returns open, unblocked intents via graph.Store.Gaps, annotated with
// any block dependencies and current ownership.
func (s *GraphTaskStore) Ready(ctx context.Context) ([]harness.GraphTask, error) {
	if s == nil || s.store == nil {
		return nil, fmt.Errorf("dispatch: graph task store is nil")
	}
	gaps, err := s.store.Gaps(ctx, s.projectID)
	if err != nil {
		return nil, err
	}
	blockers, err := s.unresolvedBlockers(ctx)
	if err != nil {
		return nil, err
	}
	tasks := make([]harness.GraphTask, 0, len(gaps))
	for _, n := range gaps {
		tasks = append(tasks, harness.GraphTask{
			ID:          n.ID,
			Description: n.Content,
			BlockedBy:   append([]string(nil), blockers[n.ID]...),
			Owner:       n.Worker,
			State:       n.State,
		})
	}
	return tasks, nil
}

// Tasks lists all unresolved intents with their BlockedBy dependencies. It is
// an inspection helper; Ready remains the claimable subset.
func (s *GraphTaskStore) Tasks(ctx context.Context) ([]harness.GraphTask, error) {
	if s == nil || s.store == nil {
		return nil, fmt.Errorf("dispatch: graph task store is nil")
	}
	nodes, err := s.store.Nodes(ctx, s.projectID)
	if err != nil {
		return nil, err
	}
	blockers, err := s.unresolvedBlockers(ctx)
	if err != nil {
		return nil, err
	}
	tasks := make([]harness.GraphTask, 0)
	for _, n := range nodes {
		if n.Kind != "intent" || n.To != nil {
			continue
		}
		tasks = append(tasks, harness.GraphTask{
			ID:          n.ID,
			Description: n.Content,
			BlockedBy:   append([]string(nil), blockers[n.ID]...),
			Owner:       n.Worker,
			State:       n.State,
		})
	}
	sort.Slice(tasks, func(i, j int) bool { return tasks[i].ID < tasks[j].ID })
	return tasks, nil
}

// Claim atomically claims an unblocked intent; conflicts preserve
// graph.ErrConflict.
func (s *GraphTaskStore) Claim(ctx context.Context, id, worker string, lease time.Duration) error {
	if s == nil || s.store == nil {
		return fmt.Errorf("dispatch: graph task store is nil")
	}
	blockers, err := s.unresolvedBlockers(ctx)
	if err != nil {
		return err
	}
	if ids := blockers[id]; len(ids) > 0 {
		return fmt.Errorf("dispatch: task %s is blocked by %s: %w", id, strings.Join(ids, ","), graph.ErrConflict)
	}
	_, err = s.store.ClaimIntent(ctx, s.projectID, id, worker, lease)
	return err
}

// Heartbeat renews a claimed intent lease.
func (s *GraphTaskStore) Heartbeat(ctx context.Context, id, worker string, lease time.Duration) error {
	if s == nil || s.store == nil {
		return fmt.Errorf("dispatch: graph task store is nil")
	}
	_, err := s.store.HeartbeatIntent(ctx, s.projectID, id, worker, lease)
	return err
}

// Release returns a claimed intent to the open pool.
func (s *GraphTaskStore) Release(ctx context.Context, id, worker string) error {
	if s == nil || s.store == nil {
		return fmt.Errorf("dispatch: graph task store is nil")
	}
	_, err := s.store.ReleaseIntent(ctx, s.projectID, id, worker)
	return err
}

// Conclude closes an intent and produces its conclusion fact in the graph.
func (s *GraphTaskStore) Conclude(ctx context.Context, id, worker, description, factType string) error {
	if s == nil || s.store == nil {
		return fmt.Errorf("dispatch: graph task store is nil")
	}
	_, _, err := s.store.ConcludeIntent(ctx, s.projectID, id, worker, description, factType)
	return err
}
