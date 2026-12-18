package harness

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"time"
)

// WorkflowStep is one node of a workflow DAG.
type WorkflowStep struct {
	ID          string          `json:"id"`
	Description string          `json:"description,omitempty"`
	Inputs      json.RawMessage `json:"inputs,omitempty"`
	DependsOn   []string        `json:"depends_on,omitempty"`
	Schema      map[string]any  `json:"schema,omitempty"`
	MaxTurns    int             `json:"max_turns,omitempty"`
}

// Workflow is an ordered list of steps; execution follows DependsOn.
type Workflow struct {
	Steps []WorkflowStep `json:"steps"`
}

// StepRunner executes one workflow step and returns its JSON output.
type StepRunner func(ctx context.Context, step WorkflowStep) (json.RawMessage, error)

// ValidateWorkflow checks ID uniqueness, dependency existence and acyclicity.
func ValidateWorkflow(w Workflow) error {
	ids := make(map[string]WorkflowStep, len(w.Steps))
	for i, step := range w.Steps {
		id := strings.TrimSpace(step.ID)
		if id == "" {
			return fmt.Errorf("harness: workflow step[%d] id is required", i)
		}
		if step.ID != id {
			return fmt.Errorf("harness: workflow step id %q has surrounding whitespace", step.ID)
		}
		if _, dup := ids[id]; dup {
			return fmt.Errorf("harness: duplicate workflow step id %q", id)
		}
		ids[id] = step
	}
	for _, step := range w.Steps {
		for _, dep := range step.DependsOn {
			if dep == step.ID {
				return fmt.Errorf("harness: workflow step %q depends on itself", step.ID)
			}
			if _, ok := ids[dep]; !ok {
				return fmt.Errorf("harness: workflow step %q depends on unknown step %q", step.ID, dep)
			}
		}
	}
	const (
		unvisited = 0
		visiting  = 1
		visited   = 2
	)
	state := make(map[string]int, len(ids))
	var visit func(id string) error
	visit = func(id string) error {
		switch state[id] {
		case visiting:
			return fmt.Errorf("harness: workflow dependency cycle includes %q", id)
		case visited:
			return nil
		}
		state[id] = visiting
		for _, dep := range ids[id].DependsOn {
			if err := visit(dep); err != nil {
				return err
			}
		}
		state[id] = visited
		return nil
	}
	for _, step := range w.Steps {
		if err := visit(step.ID); err != nil {
			return err
		}
	}
	return nil
}

// WorkflowStepState is one persisted journal entry.
type WorkflowStepState struct {
	Hash      string          `json:"hash"`
	Completed bool            `json:"completed"`
	Output    json.RawMessage `json:"output,omitempty"`
	Error     string          `json:"error,omitempty"`
}

// WorkflowJournal is the persisted resumable state for one RunID.
type WorkflowJournal struct {
	RunID string                       `json:"run_id"`
	Steps map[string]WorkflowStepState `json:"steps"`
}

// WorkflowResult summarizes one workflow run.
type WorkflowResult struct {
	RunID    string                     `json:"run_id"`
	Outputs  map[string]json.RawMessage `json:"outputs"`
	Executed []string                   `json:"executed,omitempty"`
	Skipped  []string                   `json:"skipped,omitempty"`
}

// WorkflowRunner executes workflows with dependency scheduling, bounded
// concurrency/budget and an atomically written per-run journal.
type WorkflowRunner struct {
	Dir            string
	RunID          string
	Runner         StepRunner
	Budget         int
	MaxConcurrency int
	Now            func() time.Time
}

// NewWorkflowRunner creates a workflow runner for one run directory/run id.
func NewWorkflowRunner(dir, runID string, runner StepRunner) *WorkflowRunner {
	return &WorkflowRunner{Dir: dir, RunID: runID, Runner: runner}
}

func normalizeStepInputs(raw json.RawMessage) (json.RawMessage, error) {
	trimmed := bytes.TrimSpace(raw)
	if len(trimmed) == 0 {
		return json.RawMessage(`{}`), nil
	}
	canonical, err := canonicalRawJSON(trimmed)
	if err != nil {
		return nil, err
	}
	return canonical, nil
}

func canonicalRawJSON(raw []byte) (json.RawMessage, error) {
	dec := json.NewDecoder(bytes.NewReader(raw))
	dec.UseNumber()
	var value any
	if err := dec.Decode(&value); err != nil {
		return nil, err
	}
	var extra any
	if err := dec.Decode(&extra); err == nil {
		return nil, fmt.Errorf("trailing JSON content")
	}
	out, err := json.Marshal(value)
	if err != nil {
		return nil, err
	}
	return json.RawMessage(out), nil
}

func workflowStepHash(step WorkflowStep) (string, error) {
	inputs := step.Inputs
	if len(bytes.TrimSpace(inputs)) == 0 {
		inputs = json.RawMessage(`{}`)
	}
	canonicalInputs, err := canonicalRawJSON(inputs)
	if err != nil {
		return "", fmt.Errorf("step %s inputs: %w", step.ID, err)
	}
	deps := append([]string(nil), step.DependsOn...)
	sort.Strings(deps)
	var canonicalSchema []byte
	if step.Schema != nil {
		canonicalSchema, err = json.Marshal(step.Schema)
		if err != nil {
			return "", fmt.Errorf("step %s schema: %w", step.ID, err)
		}
	}
	payload := struct {
		ID          string          `json:"id"`
		Description string          `json:"description"`
		Inputs      json.RawMessage `json:"inputs"`
		DependsOn   []string        `json:"depends_on"`
		Schema      json.RawMessage `json:"schema,omitempty"`
		MaxTurns    int             `json:"max_turns"`
	}{
		ID:          step.ID,
		Description: step.Description,
		Inputs:      canonicalInputs,
		DependsOn:   deps,
		Schema:      canonicalSchema,
		MaxTurns:    step.MaxTurns,
	}
	encoded, err := json.Marshal(payload)
	if err != nil {
		return "", err
	}
	sum := sha256.Sum256(encoded)
	return hex.EncodeToString(sum[:]), nil
}

func (r *WorkflowRunner) journalPath() (string, error) {
	if r == nil || strings.TrimSpace(r.Dir) == "" {
		return "", fmt.Errorf("harness: workflow dir is required")
	}
	runID := strings.TrimSpace(r.RunID)
	if runID == "" || runID == "." || runID == ".." || strings.ContainsAny(runID, `/\`) || filepath.Base(runID) != runID {
		return "", fmt.Errorf("harness: invalid workflow run id %q", r.RunID)
	}
	return filepath.Join(r.Dir, runID+".json"), nil
}

// LoadJournal reads and decodes the persisted journal for this runner's RunID.
func (r *WorkflowRunner) LoadJournal() (*WorkflowJournal, error) {
	path, err := r.journalPath()
	if err != nil {
		return nil, err
	}
	data, err := os.ReadFile(path)
	if err != nil {
		return nil, fmt.Errorf("harness: read workflow journal %q: %w", path, err)
	}
	var journal WorkflowJournal
	if err := json.Unmarshal(data, &journal); err != nil {
		return nil, fmt.Errorf("harness: decode workflow journal %q: %w", path, err)
	}
	if journal.Steps == nil {
		journal.Steps = make(map[string]WorkflowStepState)
	}
	return &journal, nil
}

func (r *WorkflowRunner) saveJournal(journal *WorkflowJournal) error {
	path, err := r.journalPath()
	if err != nil {
		return err
	}
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		return fmt.Errorf("harness: create workflow dir: %w", err)
	}
	data, err := json.Marshal(journal)
	if err != nil {
		return fmt.Errorf("harness: encode workflow journal: %w", err)
	}
	tmp, err := os.CreateTemp(filepath.Dir(path), ".workflow-journal-*.tmp")
	if err != nil {
		return fmt.Errorf("harness: create workflow journal temp: %w", err)
	}
	tmpName := tmp.Name()
	cleanup := func() {
		_ = tmp.Close()
		_ = os.Remove(tmpName)
	}
	if _, err := tmp.Write(data); err != nil {
		cleanup()
		return fmt.Errorf("harness: write workflow journal: %w", err)
	}
	if err := tmp.Sync(); err != nil {
		cleanup()
		return fmt.Errorf("harness: sync workflow journal: %w", err)
	}
	if err := tmp.Close(); err != nil {
		_ = os.Remove(tmpName)
		return fmt.Errorf("harness: close workflow journal: %w", err)
	}
	if err := os.Rename(tmpName, path); err != nil {
		_ = os.Remove(tmpName)
		return fmt.Errorf("harness: rename workflow journal: %w", err)
	}
	return nil
}

type workflowStepResult struct {
	id     string
	output json.RawMessage
	err    error
}

// Run executes the workflow, skipping completed steps whose hash is unchanged
// and persisting progress atomically after each completion.
func (r *WorkflowRunner) Run(ctx context.Context, w Workflow) (WorkflowResult, error) {
	if r == nil {
		return WorkflowResult{}, fmt.Errorf("harness: workflow runner is nil")
	}
	if ctx == nil {
		ctx = context.Background()
	}
	if r.Runner == nil {
		return WorkflowResult{}, fmt.Errorf("harness: workflow step runner is required")
	}
	if err := ValidateWorkflow(w); err != nil {
		return WorkflowResult{}, err
	}
	path, err := r.journalPath()
	if err != nil {
		return WorkflowResult{}, err
	}
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		return WorkflowResult{}, fmt.Errorf("harness: create workflow dir: %w", err)
	}

	steps := make(map[string]WorkflowStep, len(w.Steps))
	hashes := make(map[string]string, len(w.Steps))
	for _, raw := range w.Steps {
		step := raw
		inputs, err := normalizeStepInputs(step.Inputs)
		if err != nil {
			return WorkflowResult{}, fmt.Errorf("harness: workflow step %q invalid inputs: %w", step.ID, err)
		}
		step.Inputs = inputs
		if err := ValidateJSONSchema(step.Schema, step.Inputs); err != nil {
			return WorkflowResult{}, fmt.Errorf("harness: workflow step %q input schema: %w", step.ID, err)
		}
		hash, err := workflowStepHash(step)
		if err != nil {
			return WorkflowResult{}, err
		}
		steps[step.ID] = step
		hashes[step.ID] = hash
	}

	journal := &WorkflowJournal{RunID: r.RunID, Steps: make(map[string]WorkflowStepState)}
	if existing, loadErr := r.LoadJournal(); loadErr == nil && existing != nil {
		if existing.RunID != "" && existing.RunID != r.RunID {
			return WorkflowResult{}, fmt.Errorf("harness: workflow journal run id %q does not match %q", existing.RunID, r.RunID)
		}
		for id, state := range existing.Steps {
			journal.Steps[id] = state
		}
	} else if loadErr != nil && !errors.Is(loadErr, os.ErrNotExist) {
		// Wrapped read errors still unwrap to os.ErrNotExist; other failures are real.
		if !os.IsNotExist(loadErr) {
			return WorkflowResult{}, loadErr
		}
	}

	result := WorkflowResult{RunID: r.RunID, Outputs: make(map[string]json.RawMessage)}
	completed := make(map[string]bool)
	pending := make(map[string]bool)
	for _, rawStep := range w.Steps {
		id := rawStep.ID
		state, exists := journal.Steps[id]
		if exists && state.Completed && state.Hash == hashes[id] {
			completed[id] = true
			out := state.Output
			if len(bytes.TrimSpace(out)) == 0 {
				out = json.RawMessage(`null`)
			}
			result.Outputs[id] = append(json.RawMessage(nil), out...)
			result.Skipped = append(result.Skipped, id)
			continue
		}
		pending[id] = true
		journal.Steps[id] = WorkflowStepState{Hash: hashes[id], Completed: false}
	}
	if err := r.saveJournal(journal); err != nil {
		return WorkflowResult{}, err
	}

	maxConc := r.MaxConcurrency
	if maxConc <= 0 {
		maxConc = 1
	}
	resCh := make(chan workflowStepResult, len(w.Steps))
	running := make(map[string]bool)
	executed := 0
	active := 0
	cancelCh := ctx.Done()
	canceled := false
	var fatalErr error
	var budgetErr error

	for {
		if !canceled && fatalErr == nil && budgetErr == nil {
			for _, rawStep := range w.Steps {
				id := rawStep.ID
				if !pending[id] || running[id] {
					continue
				}
				ready := true
				for _, dep := range steps[id].DependsOn {
					if !completed[dep] {
						ready = false
						break
					}
				}
				if !ready {
					continue
				}
				if active >= maxConc {
					break
				}
				if r.Budget > 0 && executed >= r.Budget {
					budgetErr = fmt.Errorf("harness: workflow budget exceeded (%d steps)", r.Budget)
					break
				}
				delete(pending, id)
				running[id] = true
				active++
				executed++
				step := steps[id]
				go func(s WorkflowStep) {
					out, err := r.Runner(ctx, s)
					resCh <- workflowStepResult{id: s.ID, output: out, err: err}
				}(step)
			}
		}

		if active == 0 {
			switch {
			case canceled:
				if err := r.saveJournal(journal); err != nil {
					return result, err
				}
				return result, ctx.Err()
			case budgetErr != nil:
				if err := r.saveJournal(journal); err != nil {
					return result, err
				}
				return result, budgetErr
			case fatalErr != nil:
				if err := r.saveJournal(journal); err != nil {
					return result, err
				}
				return result, fatalErr
			case len(pending) == 0:
				if err := r.saveJournal(journal); err != nil {
					return result, err
				}
				if result.Executed == nil {
					result.Executed = []string{}
				}
				return result, nil
			default:
				// Pending steps remain but none can be launched.
				if err := r.saveJournal(journal); err != nil {
					return result, err
				}
				return result, fmt.Errorf("harness: workflow has unschedulable steps")
			}
		}

		select {
		case res := <-resCh:
			active--
			delete(running, res.id)
			if res.err != nil {
				journal.Steps[res.id] = WorkflowStepState{Hash: hashes[res.id], Completed: false, Error: res.err.Error()}
				if ctx.Err() != nil || canceled || errors.Is(res.err, context.Canceled) || errors.Is(res.err, context.DeadlineExceeded) {
					canceled = true
				} else if fatalErr == nil {
					fatalErr = fmt.Errorf("harness: workflow step %q: %w", res.id, res.err)
				}
			} else {
				out := bytes.TrimSpace(res.output)
				if len(out) == 0 {
					out = json.RawMessage(`null`)
				}
				canonicalOut, cerr := canonicalRawJSON(out)
				if cerr != nil {
					journal.Steps[res.id] = WorkflowStepState{Hash: hashes[res.id], Completed: false, Error: "invalid JSON output: " + cerr.Error()}
					if fatalErr == nil {
						fatalErr = fmt.Errorf("harness: workflow step %q returned invalid JSON: %w", res.id, cerr)
					}
				} else {
					journal.Steps[res.id] = WorkflowStepState{Hash: hashes[res.id], Completed: true, Output: canonicalOut}
					completed[res.id] = true
					result.Outputs[res.id] = append(json.RawMessage(nil), canonicalOut...)
					result.Executed = append(result.Executed, res.id)
				}
			}
			if err := r.saveJournal(journal); err != nil {
				return result, err
			}
		case <-cancelCh:
			canceled = true
			cancelCh = nil
		}
	}
}
