package dispatch

import (
	"context"
	"path/filepath"
	"testing"

	"AIxVuln/dispatch/worker"
	"AIxVuln/graph"
	"AIxVuln/graphserver"
	"AIxVuln/llm"
)

// tokenFakeDriver adds token usage to the project carried by the context,
// mirroring what the production NativeComplete closure does after the meter
// layer threads the project id in.
type tokenFakeDriver struct {
	*fakeDriver
	executeTokens  int64
	concludeTokens int64
}

func (d *tokenFakeDriver) Execute(ctx context.Context, _ worker.Task) (worker.Result, error) {
	llm.AddProjectTokenUsage(worker.ProjectIDFrom(ctx),
		llm.Usage{PromptTokens: d.executeTokens, TotalTokens: d.executeTokens})
	return worker.Result{Accepted: true}, nil
}

func (d *tokenFakeDriver) Conclude(ctx context.Context, _ worker.Task) (worker.Result, error) {
	llm.AddProjectTokenUsage(worker.ProjectIDFrom(ctx),
		llm.Usage{PromptTokens: d.concludeTokens, TotalTokens: d.concludeTokens})
	return worker.Result{Accepted: true}, nil
}

func (d *tokenFakeDriver) SupportsConclude() bool { return true }

func TestUsageStorePersistsPerProjectTotals(t *testing.T) {
	path := filepath.Join(t.TempDir(), "tokens.db")
	store, err := OpenUsageStore(path)
	if err != nil {
		t.Fatalf("open usage store: %v", err)
	}
	if err := store.Record(TaskUsage{ProjectID: "p1", TaskType: "explore", IntentID: "i1", DeltaTokens: 40, TotalTokens: 40}); err != nil {
		t.Fatalf("record first: %v", err)
	}
	if err := store.Record(TaskUsage{ProjectID: "p1", TaskType: "reason", DeltaTokens: 10, TotalTokens: 50}); err != nil {
		t.Fatalf("record second: %v", err)
	}
	if err := store.Record(TaskUsage{ProjectID: "p2", TaskType: "explore", DeltaTokens: 7, TotalTokens: 7}); err != nil {
		t.Fatalf("record other project: %v", err)
	}
	if got, err := store.ProjectTotal("p1"); err != nil || got != 50 {
		t.Fatalf("ProjectTotal(p1) = %d, %v; want 50", got, err)
	}
	if got, err := store.ProjectTotal("p2"); err != nil || got != 7 {
		t.Fatalf("ProjectTotal(p2) = %d, %v; want 7", got, err)
	}
	if got, err := store.ProjectTotal("missing"); err != nil || got != 0 {
		t.Fatalf("ProjectTotal(missing) = %d, %v; want 0", got, err)
	}
	if err := store.Close(); err != nil {
		t.Fatalf("close: %v", err)
	}

	reopened, err := OpenUsageStore(path)
	if err != nil {
		t.Fatalf("reopen usage store: %v", err)
	}
	defer reopened.Close()
	if got, err := reopened.ProjectTotal("p1"); err != nil || got != 50 {
		t.Fatalf("reopened ProjectTotal(p1) = %d, %v; want 50", got, err)
	}
	rows, err := reopened.ProjectRows("p1")
	if err != nil {
		t.Fatalf("rows: %v", err)
	}
	if len(rows) != 2 {
		t.Fatalf("rows = %d, want 2", len(rows))
	}
	if rows[0].TaskType != "explore" || rows[0].IntentID != "i1" || rows[0].DeltaTokens != 40 {
		t.Fatalf("first row = %+v", rows[0])
	}
}

func TestMeteredDriverThreadsProjectIDIntoContext(t *testing.T) {
	inner := &tokenFakeDriver{fakeDriver: newFakeDriver("agent", worker.TaskExplore), executeTokens: 42}
	metered := newMeteredDriver(inner, nil, "p-meter-thread")
	if _, err := metered.Execute(context.Background(), worker.Task{ProjectID: "p-meter-thread", Type: "explore"}); err != nil {
		t.Fatalf("execute: %v", err)
	}
	if got := llm.GetProjectTokenUsage("p-meter-thread").Snapshot().TotalTokens; got != 42 {
		t.Fatalf("project usage after execute = %d, want 42", got)
	}
}

func TestMeteredDriverRecordsDeltasAndCumulativeTotals(t *testing.T) {
	store, err := OpenUsageStore(filepath.Join(t.TempDir(), "tokens.db"))
	if err != nil {
		t.Fatalf("open usage store: %v", err)
	}
	defer store.Close()

	inner := &tokenFakeDriver{
		fakeDriver:     newFakeDriver("agent", worker.TaskExplore),
		executeTokens:  42,
		concludeTokens: 8,
	}
	metered := newMeteredDriver(inner, store, "p-meter-delta")
	task := worker.Task{ProjectID: "p-meter-delta", IntentID: "i1", Type: "explore"}
	if _, err := metered.Execute(context.Background(), task); err != nil {
		t.Fatalf("execute: %v", err)
	}
	if _, err := metered.Conclude(context.Background(), task); err != nil {
		t.Fatalf("conclude: %v", err)
	}

	if got, err := store.ProjectTotal("p-meter-delta"); err != nil || got != 50 {
		t.Fatalf("ProjectTotal = %d, %v; want 50", got, err)
	}
	rows, err := store.ProjectRows("p-meter-delta")
	if err != nil {
		t.Fatalf("rows: %v", err)
	}
	if len(rows) != 2 {
		t.Fatalf("rows = %d, want 2", len(rows))
	}
	if rows[0].DeltaTokens != 42 || rows[0].TotalTokens != 42 || rows[0].IntentID != "i1" {
		t.Fatalf("execute row = %+v", rows[0])
	}
	if rows[1].DeltaTokens != 8 || rows[1].TotalTokens != 50 || rows[1].TaskType != "explore" {
		t.Fatalf("conclude row = %+v", rows[1])
	}
}

func TestExecutorMetersDriverCallsIntoUsageStore(t *testing.T) {
	store, err := OpenUsageStore(filepath.Join(t.TempDir(), "tokens.db"))
	if err != nil {
		t.Fatalf("open usage store: %v", err)
	}
	defer store.Close()

	driver := &tokenFakeDriver{fakeDriver: newFakeDriver("agent", worker.TaskReason), executeTokens: 37}
	cfg := executorConfig(2, 2, 1)
	e := newExecutor(cfg, nil, executorTestRegistry(t, driver), nil, executorDeps{
		reason: func(ctx context.Context, _ graphserver.Client, d worker.Driver, _ graph.Project) error {
			_, err := d.Execute(ctx, worker.Task{ProjectID: "p-exec-meter", Type: "reason"})
			return err
		},
	})
	e.SetUsageStore(store)

	dec := Decision{ProjectID: "p-exec-meter", TaskType: worker.TaskReason, WorkerName: "agent"}
	if !startDecision(t, e, dec, graph.Project{ID: "p-exec-meter"}) {
		t.Fatal("reason start must be accepted")
	}
	e.Wait()

	if got, err := store.ProjectTotal("p-exec-meter"); err != nil || got != 37 {
		t.Fatalf("ProjectTotal after executor run = %d, %v; want 37", got, err)
	}
}
