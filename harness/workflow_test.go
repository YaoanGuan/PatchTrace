package harness

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"
)

func TestWorkflowValidateRejectsCycleAndUnknownDep(t *testing.T) {
	valid := Workflow{Steps: []WorkflowStep{
		{ID: "a"},
		{ID: "b", DependsOn: []string{"a"}},
		{ID: "c", DependsOn: []string{"a", "b"}},
	}}
	if err := ValidateWorkflow(valid); err != nil {
		t.Fatalf("valid workflow rejected: %v", err)
	}
	cycle := Workflow{Steps: []WorkflowStep{
		{ID: "a", DependsOn: []string{"b"}},
		{ID: "b", DependsOn: []string{"a"}},
	}}
	if err := ValidateWorkflow(cycle); err == nil {
		t.Fatal("cycle accepted")
	}
	self := Workflow{Steps: []WorkflowStep{{ID: "a", DependsOn: []string{"a"}}}}
	if err := ValidateWorkflow(self); err == nil {
		t.Fatal("self dependency accepted")
	}
	unknown := Workflow{Steps: []WorkflowStep{{ID: "a", DependsOn: []string{"missing"}}}}
	if err := ValidateWorkflow(unknown); err == nil {
		t.Fatal("unknown dependency accepted")
	}
	duplicate := Workflow{Steps: []WorkflowStep{{ID: "a"}, {ID: "a"}}}
	if err := ValidateWorkflow(duplicate); err == nil {
		t.Fatal("duplicate ID accepted")
	}
	emptyID := Workflow{Steps: []WorkflowStep{{ID: ""}}}
	if err := ValidateWorkflow(emptyID); err == nil {
		t.Fatal("empty ID accepted")
	}
}

func TestWorkflowSchemaRejectsMissingRequired(t *testing.T) {
	schema := map[string]any{
		"type": "object",
		"required": []any{"name", "kind"},
		"properties": map[string]any{
			"name": map[string]any{"type": "string"},
			"kind": map[string]any{"type": "string", "enum": []any{"bootstrap", "explore"}},
			"meta": map[string]any{
				"type": "object",
				"required": []any{"count"},
				"properties": map[string]any{
					"count": map[string]any{"type": "integer"},
				},
			},
		},
	}
	good := json.RawMessage(`{"name":"x","kind":"explore","meta":{"count":2}}`)
	if err := ValidateJSONSchema(schema, good); err != nil {
		t.Fatalf("valid value rejected: %v", err)
	}
	missing := json.RawMessage(`{"name":"x"}`)
	if err := ValidateJSONSchema(schema, missing); err == nil {
		t.Fatal("missing required field accepted")
	}
	wrongType := json.RawMessage(`{"name":1,"kind":"explore"}`)
	if err := ValidateJSONSchema(schema, wrongType); err == nil {
		t.Fatal("wrong property type accepted")
	}
	badEnum := json.RawMessage(`{"name":"x","kind":"other"}`)
	if err := ValidateJSONSchema(schema, badEnum); err == nil {
		t.Fatal("enum violation accepted")
	}
	badNested := json.RawMessage(`{"name":"x","kind":"explore","meta":{"count":"two"}}`)
	if err := ValidateJSONSchema(schema, badNested); err == nil {
		t.Fatal("nested schema violation accepted")
	}
	notObject := json.RawMessage(`["x"]`)
	if err := ValidateJSONSchema(schema, notObject); err == nil {
		t.Fatal("wrong top-level type accepted")
	}

	runnerCalls := 0
	wr := NewWorkflowRunner(t.TempDir(), "schema-run", func(ctx context.Context, step WorkflowStep) (json.RawMessage, error) {
		runnerCalls++
		return json.RawMessage(`{"ok":true}`), nil
	})
	w := Workflow{Steps: []WorkflowStep{{
		ID:     "bad-input",
		Inputs: json.RawMessage(`{"name":"x"}`),
		Schema: schema,
	}}}
	if _, err := wr.Run(context.Background(), w); err == nil {
		t.Fatal("workflow with invalid inputs accepted")
	}
	if runnerCalls != 0 {
		t.Fatalf("runner called %d times for invalid inputs", runnerCalls)
	}
}

type stepRecorder struct {
	mu     sync.Mutex
	counts map[string]int
}

func newStepRecorder() *stepRecorder {
	return &stepRecorder{counts: make(map[string]int)}
}

func (r *stepRecorder) run(ctx context.Context, step WorkflowStep) (json.RawMessage, error) {
	r.mu.Lock()
	r.counts[step.ID]++
	r.mu.Unlock()
	return json.Marshal(map[string]any{"step": step.ID, "inputs": string(step.Inputs)})
}

func (r *stepRecorder) count(id string) int {
	r.mu.Lock()
	defer r.mu.Unlock()
	return r.counts[id]
}

func TestWorkflowJournalResumeSkipsUnchanged(t *testing.T) {
	dir := t.TempDir()
	rec := newStepRecorder()
	runner := NewWorkflowRunner(dir, "resume-run", rec.run)
	w := Workflow{Steps: []WorkflowStep{
		{ID: "a", Inputs: json.RawMessage(`{"x":1}`)},
		{ID: "b", Inputs: json.RawMessage(`{"y":2}`), DependsOn: []string{"a"}},
	}}
	res, err := runner.Run(context.Background(), w)
	if err != nil {
		t.Fatalf("first Run: %v", err)
	}
	if len(res.Outputs) != 2 || rec.count("a") != 1 || rec.count("b") != 1 {
		t.Fatalf("first run outputs=%d counts a=%d b=%d", len(res.Outputs), rec.count("a"), rec.count("b"))
	}
	journal, err := runner.LoadJournal()
	if err != nil {
		t.Fatalf("LoadJournal: %v", err)
	}
	if !journal.Steps["a"].Completed || !journal.Steps["b"].Completed {
		t.Fatalf("journal not complete: %+v", journal)
	}

	res2, err := runner.Run(context.Background(), w)
	if err != nil {
		t.Fatalf("resume Run: %v", err)
	}
	if rec.count("a") != 1 || rec.count("b") != 1 {
		t.Fatalf("unchanged steps re-executed: a=%d b=%d", rec.count("a"), rec.count("b"))
	}
	if len(res2.Skipped) != 2 {
		t.Fatalf("skipped steps = %v, want both", res2.Skipped)
	}
	if string(res2.Outputs["a"]) != string(res.Outputs["a"]) {
		t.Fatalf("resumed output changed: %s vs %s", res2.Outputs["a"], res.Outputs["a"])
	}
}

func TestWorkflowJournalRerunsOnHashChange(t *testing.T) {
	dir := t.TempDir()
	rec := newStepRecorder()
	runner := NewWorkflowRunner(dir, "hash-run", rec.run)
	w := Workflow{Steps: []WorkflowStep{
		{ID: "a", Inputs: json.RawMessage(`{"x":1}`)},
		{ID: "b", Inputs: json.RawMessage(`{"y":2}`), DependsOn: []string{"a"}},
	}}
	if _, err := runner.Run(context.Background(), w); err != nil {
		t.Fatalf("first Run: %v", err)
	}
	w.Steps[0].Inputs = json.RawMessage(`{"x":99}`)
	res, err := runner.Run(context.Background(), w)
	if err != nil {
		t.Fatalf("second Run: %v", err)
	}
	if rec.count("a") != 2 {
		t.Fatalf("changed step a calls = %d, want 2", rec.count("a"))
	}
	if rec.count("b") != 1 {
		t.Fatalf("unchanged step b calls = %d, want 1", rec.count("b"))
	}
	if !strings.Contains(string(res.Outputs["a"]), `x\":99`) {
		t.Fatalf("rerun output did not reflect new input: %s", res.Outputs["a"])
	}
}

func TestWorkflowBudgetAborts(t *testing.T) {
	dir := t.TempDir()
	rec := newStepRecorder()
	runner := NewWorkflowRunner(dir, "budget-run", rec.run)
	runner.Budget = 1
	runner.MaxConcurrency = 1
	w := Workflow{Steps: []WorkflowStep{
		{ID: "a", Inputs: json.RawMessage(`{"n":1}`)},
		{ID: "b", Inputs: json.RawMessage(`{"n":2}`)},
		{ID: "c", Inputs: json.RawMessage(`{"n":3}`)},
	}}
	if _, err := runner.Run(context.Background(), w); err == nil {
		t.Fatal("budget overflow did not return error")
	}
	if rec.count("a")+rec.count("b")+rec.count("c") != 1 {
		t.Fatalf("budget allowed %d executions, want 1", rec.count("a")+rec.count("b")+rec.count("c"))
	}
	journal, err := runner.LoadJournal()
	if err != nil {
		t.Fatalf("LoadJournal after budget: %v", err)
	}
	completed := 0
	for _, state := range journal.Steps {
		if state.Completed {
			completed++
		}
	}
	if completed != 1 {
		t.Fatalf("completed records after budget = %d, want 1", completed)
	}

	runner.Budget = 0
	runner2 := NewWorkflowRunner(dir, "budget-run", rec.run)
	res, err := runner2.Run(context.Background(), w)
	if err != nil {
		t.Fatalf("resume after budget: %v", err)
	}
	if len(res.Outputs) != 3 {
		t.Fatalf("resume outputs = %d, want 3", len(res.Outputs))
	}
	if rec.count("a")+rec.count("b")+rec.count("c") != 3 {
		t.Fatalf("resume total executions = %d, want 3", rec.count("a")+rec.count("b")+rec.count("c"))
	}
}

func TestWorkflowConcurrencyCap(t *testing.T) {
	var active int32
	var peak int32
	runner := NewWorkflowRunner(t.TempDir(), "conc-run", func(ctx context.Context, step WorkflowStep) (json.RawMessage, error) {
		cur := atomic.AddInt32(&active, 1)
		for {
			old := atomic.LoadInt32(&peak)
			if cur <= old || atomic.CompareAndSwapInt32(&peak, old, cur) {
				break
			}
		}
		time.Sleep(15 * time.Millisecond)
		atomic.AddInt32(&active, -1)
		return json.RawMessage(`{"ok":true}`), nil
	})
	runner.MaxConcurrency = 2
	steps := make([]WorkflowStep, 0, 6)
	for i := 0; i < 6; i++ {
		steps = append(steps, WorkflowStep{ID: string(rune('a' + i)), Inputs: json.RawMessage(`{}`)})
	}
	res, err := runner.Run(context.Background(), Workflow{Steps: steps})
	if err != nil {
		t.Fatalf("Run: %v", err)
	}
	if len(res.Outputs) != 6 {
		t.Fatalf("outputs = %d, want 6", len(res.Outputs))
	}
	if p := atomic.LoadInt32(&peak); p < 1 || p > 2 {
		t.Fatalf("concurrency peak = %d, want <= 2 and >= 1", p)
	}
}

func TestWorkflowCancelLeavesResumableJournal(t *testing.T) {
	dir := t.TempDir()
	startedB := make(chan struct{})
	var mu sync.Mutex
	calls := make(map[string]int)
	runner := NewWorkflowRunner(dir, "cancel-run", func(ctx context.Context, step WorkflowStep) (json.RawMessage, error) {
		mu.Lock()
		calls[step.ID]++
		mu.Unlock()
		if step.ID == "b" {
			close(startedB)
			<-ctx.Done()
			return nil, ctx.Err()
		}
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		return json.Marshal(map[string]string{"step": step.ID})
	})
	w := Workflow{Steps: []WorkflowStep{
		{ID: "a", Inputs: json.RawMessage(`{"n":1}`)},
		{ID: "b", Inputs: json.RawMessage(`{"n":2}`), DependsOn: []string{"a"}},
		{ID: "c", Inputs: json.RawMessage(`{"n":3}`), DependsOn: []string{"b"}},
	}}
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan error, 1)
	go func() {
		_, err := runner.Run(ctx, w)
		done <- err
	}()
	select {
	case <-startedB:
	case <-time.After(2 * time.Second):
		t.Fatal("step b did not start")
	}
	cancel()
	select {
	case err := <-done:
		if err == nil || !errors.Is(err, context.Canceled) {
			t.Fatalf("canceled Run error = %v, want context.Canceled", err)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("Run did not return after cancel")
	}
	journal, err := runner.LoadJournal()
	if err != nil {
		t.Fatalf("LoadJournal after cancel: %v", err)
	}
	if !journal.Steps["a"].Completed {
		t.Fatalf("completed step a missing from journal: %+v", journal)
	}
	if journal.Steps["b"].Completed || journal.Steps["c"].Completed {
		t.Fatalf("canceled/pending steps marked completed: %+v", journal)
	}
	if _, err := os.Stat(dir + "/cancel-run.json"); err != nil {
		t.Fatalf("journal file missing: %v", err)
	}

	mu.Lock()
	calls = make(map[string]int)
	mu.Unlock()
	resume := NewWorkflowRunner(dir, "cancel-run", func(ctx context.Context, step WorkflowStep) (json.RawMessage, error) {
		mu.Lock()
		calls[step.ID]++
		mu.Unlock()
		return json.Marshal(map[string]string{"step": step.ID})
	})
	res, err := resume.Run(context.Background(), w)
	if err != nil {
		t.Fatalf("resume after cancel: %v", err)
	}
	if len(res.Outputs) != 3 {
		t.Fatalf("resume outputs = %d, want 3", len(res.Outputs))
	}
	mu.Lock()
	defer mu.Unlock()
	if calls["a"] != 0 {
		t.Fatalf("completed step a re-executed after resume: %d", calls["a"])
	}
	if calls["b"] != 1 || calls["c"] != 1 {
		t.Fatalf("remaining steps calls b=%d c=%d, want 1 each", calls["b"], calls["c"])
	}
}
