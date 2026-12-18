package dispatch

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"AIxVuln/graph"
	"AIxVuln/harness"
)

var _ harness.TaskGraph = (*GraphTaskStore)(nil)

func newGraphTaskFixture(t *testing.T) (*graph.Store, *GraphTaskStore, string, string) {
	t.Helper()
	dir := t.TempDir()
	store, err := graph.Open(filepath.Join(dir, "graph.db"))
	if err != nil {
		t.Fatalf("graph.Open: %v", err)
	}
	t.Cleanup(func() {
		if err := store.Close(); err != nil {
			t.Errorf("store.Close: %v", err)
		}
	})
	ctx := context.Background()
	projectID := "proj-tasks"
	if _, err := store.CreateProject(ctx, graph.Project{
		ID:               projectID,
		Title:            "graph task fixture",
		Origin:           "origin fact",
		Goal:             "goal fact",
		BootstrapEnabled: false,
	}); err != nil {
		t.Fatalf("CreateProject: %v", err)
	}
	return store, NewGraphTaskStore(store, projectID), dir, projectID
}

func declareGraphTaskIntent(t *testing.T, store *graph.Store, projectID, content string) graph.Node {
	t.Helper()
	n, err := store.DeclareIntent(context.Background(), projectID, graph.Node{
		Type:    "gap",
		Content: content,
		Creator: "tester",
		From:    []string{"origin"},
	})
	if err != nil {
		t.Fatalf("DeclareIntent: %v", err)
	}
	return n
}

func taskByID(tasks []harness.GraphTask, id string) (harness.GraphTask, bool) {
	for _, task := range tasks {
		if task.ID == id {
			return task, true
		}
	}
	return harness.GraphTask{}, false
}

func TestGraphTaskClaimAtomic(t *testing.T) {
	ctx := context.Background()
	store, tasks, _, projectID := newGraphTaskFixture(t)
	intent := declareGraphTaskIntent(t, store, projectID, "claim atomically")
	ready, err := tasks.Ready(ctx)
	if err != nil {
		t.Fatalf("Ready: %v", err)
	}
	if _, ok := taskByID(ready, intent.ID); !ok {
		t.Fatalf("new intent missing from Ready: %+v", ready)
	}

	start := make(chan struct{})
	errs := make(chan error, 2)
	var wg sync.WaitGroup
	for _, worker := range []string{"worker-a", "worker-b"} {
		wg.Add(1)
		go func(worker string) {
			defer wg.Done()
			<-start
			errs <- tasks.Claim(ctx, intent.ID, worker, time.Minute)
		}(worker)
	}
	close(start)
	wg.Wait()
	close(errs)

	success := 0
	conflict := 0
	for err := range errs {
		switch {
		case err == nil:
			success++
		case errors.Is(err, graph.ErrConflict):
			conflict++
		default:
			t.Fatalf("unexpected Claim error: %v", err)
		}
	}
	if success != 1 || conflict != 1 {
		t.Fatalf("atomic claim results: success=%d conflict=%d, want 1/1", success, conflict)
	}
}

func TestGraphTaskBlockedBy(t *testing.T) {
	ctx := context.Background()
	store, tasks, _, projectID := newGraphTaskFixture(t)
	blocker := declareGraphTaskIntent(t, store, projectID, "blocker task")
	dependent := declareGraphTaskIntent(t, store, projectID, "dependent task")
	if err := store.AddEdge(ctx, projectID, blocker.ID, dependent.ID, "block"); err != nil {
		t.Fatalf("AddEdge block: %v", err)
	}

	ready, err := tasks.Ready(ctx)
	if err != nil {
		t.Fatalf("Ready: %v", err)
	}
	if _, ok := taskByID(ready, dependent.ID); ok {
		t.Fatalf("blocked dependent must not be Ready: %+v", ready)
	}
	if _, ok := taskByID(ready, blocker.ID); !ok {
		t.Fatalf("blocker missing from Ready: %+v", ready)
	}
	all, err := tasks.Tasks(ctx)
	if err != nil {
		t.Fatalf("Tasks: %v", err)
	}
	depTask, ok := taskByID(all, dependent.ID)
	if !ok {
		t.Fatalf("dependent missing from Tasks: %+v", all)
	}
	foundBlocker := false
	for _, id := range depTask.BlockedBy {
		if id == blocker.ID {
			foundBlocker = true
		}
	}
	if !foundBlocker {
		t.Fatalf("dependent BlockedBy = %v, want %s", depTask.BlockedBy, blocker.ID)
	}
	if err := tasks.Claim(ctx, dependent.ID, "worker-x", time.Minute); err == nil {
		t.Fatal("blocked dependent should not be claimable")
	}

	if err := tasks.Claim(ctx, blocker.ID, "worker-1", time.Minute); err != nil {
		t.Fatalf("Claim blocker: %v", err)
	}
	if err := tasks.Conclude(ctx, blocker.ID, "worker-1", "blocker done", "observation"); err != nil {
		t.Fatalf("Conclude blocker: %v", err)
	}
	ready, err = tasks.Ready(ctx)
	if err != nil {
		t.Fatalf("Ready after conclude: %v", err)
	}
	if _, ok := taskByID(ready, dependent.ID); !ok {
		t.Fatalf("dependent should be Ready after blocker concluded: %+v", ready)
	}
	all, err = tasks.Tasks(ctx)
	if err != nil {
		t.Fatalf("Tasks after conclude: %v", err)
	}
	depTask, _ = taskByID(all, dependent.ID)
	if len(depTask.BlockedBy) != 0 {
		t.Fatalf("BlockedBy after blocker conclude = %v, want empty", depTask.BlockedBy)
	}
	if err := tasks.Claim(ctx, dependent.ID, "worker-2", time.Minute); err != nil {
		t.Fatalf("Claim dependent after unblock: %v", err)
	}
}

func TestGraphTaskLeaseRequeue(t *testing.T) {
	ctx := context.Background()
	store, tasks, _, projectID := newGraphTaskFixture(t)
	intent := declareGraphTaskIntent(t, store, projectID, "lease requeue task")
	if err := tasks.Claim(ctx, intent.ID, "worker-a", 40*time.Millisecond); err != nil {
		t.Fatalf("Claim worker-a: %v", err)
	}
	if err := tasks.Claim(ctx, intent.ID, "worker-b", time.Minute); !errors.Is(err, graph.ErrConflict) {
		t.Fatalf("immediate second Claim error = %v, want ErrConflict", err)
	}
	time.Sleep(120 * time.Millisecond)
	if err := tasks.Claim(ctx, intent.ID, "worker-b", time.Minute); err != nil {
		t.Fatalf("Claim worker-b after lease expiry: %v", err)
	}
	if err := tasks.Heartbeat(ctx, intent.ID, "worker-b", time.Minute); err != nil {
		t.Fatalf("Heartbeat worker-b: %v", err)
	}
	if err := tasks.Release(ctx, intent.ID, "worker-b"); err != nil {
		t.Fatalf("Release worker-b: %v", err)
	}
	ready, err := tasks.Ready(ctx)
	if err != nil {
		t.Fatalf("Ready after release: %v", err)
	}
	if _, ok := taskByID(ready, intent.ID); !ok {
		t.Fatalf("released intent not Ready: %+v", ready)
	}
}

func TestGraphTaskNoSecondStore(t *testing.T) {
	ctx := context.Background()
	store, tasks, dir, projectID := newGraphTaskFixture(t)
	intent := declareGraphTaskIntent(t, store, projectID, "no second store task")
	if _, err := tasks.Ready(ctx); err != nil {
		t.Fatalf("Ready: %v", err)
	}
	if err := tasks.Claim(ctx, intent.ID, "worker-z", time.Minute); err != nil {
		t.Fatalf("Claim: %v", err)
	}
	if err := tasks.Conclude(ctx, intent.ID, "worker-z", "done", "observation"); err != nil {
		t.Fatalf("Conclude: %v", err)
	}
	entries, err := os.ReadDir(dir)
	if err != nil {
		t.Fatalf("ReadDir: %v", err)
	}
	for _, entry := range entries {
		name := entry.Name()
		if entry.IsDir() {
			t.Fatalf("unexpected task store directory: %s", name)
		}
		if name == "graph.db" || strings.HasPrefix(name, "graph.db-") {
			continue
		}
		t.Fatalf("unexpected second-store artifact: %s", name)
	}
	// No new graph tables/files beyond the graph DB; concluding created a fact.
	node, err := store.GetNode(ctx, projectID, intent.ID)
	if err != nil {
		t.Fatalf("GetNode: %v", err)
	}
	if node.To == nil {
		t.Fatal("concluded intent has no conclusion fact")
	}
}
