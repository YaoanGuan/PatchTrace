package dispatch

import (
	"context"
	"encoding/json"
	"errors"
	"path/filepath"
	"testing"
	"time"

	"AIxVuln/decision"
	"AIxVuln/reflex"
	"AIxVuln/reflexopt"
	"AIxVuln/safety"
)

// TestComposeV3OptimizerWiring pins that the reflex sample rate and completion
// seam compose an optimizer only through the injected A/B judge factory (eval
// imports dispatch, so main supplies the factory).
func TestComposeV3OptimizerWiring(t *testing.T) {
	resetV3Config(t)
	setV3Config(t, "reflex_enabled", "true")
	setV3Config(t, "reflex_sample_rate", "0.5")

	var (
		factoryCalled bool
		gotRuntime    *reflex.Runtime
		gotClaims     *decision.SQLiteClaimStore
	)
	complete := func(context.Context, string) (string, error) { return "{}", nil }
	judge := func(context.Context, string, string, []reflex.Run) (reflexopt.ABResult, error) {
		return reflexopt.ABResult{}, nil
	}
	deps := V3Deps{
		DataDir: t.TempDir(),
		Exec: func(context.Context, string, string, string, time.Duration) (string, string, int, error) {
			return "", "", 0, nil
		},
		Resolve:  func(context.Context, string) (string, error) { return "container-1", nil },
		Complete: complete,
		OptimizeJudge: func(rt *reflex.Runtime, claims *decision.SQLiteClaimStore) reflexopt.JudgeFunc {
			factoryCalled = true
			gotRuntime = rt
			gotClaims = claims
			return judge
		},
	}

	components, err := ComposeV3(LoadV3Settings(), deps)
	if err != nil {
		t.Fatalf("ComposeV3: %v", err)
	}
	t.Cleanup(func() { _ = components.Close() })

	if !factoryCalled {
		t.Fatal("OptimizeJudge factory was not called")
	}
	if gotRuntime == nil || gotRuntime != components.Runner.Runtime {
		t.Fatal("judge factory did not receive the composed reflex runtime")
	}
	if gotClaims == nil || gotClaims != components.ClaimStore {
		t.Fatal("judge factory did not receive the composed claim store")
	}
	if components.Optimizer == nil {
		t.Fatal("Optimizer is nil with reflex_enabled and an OptimizeJudge factory")
	}
	if components.Optimizer.SampleRate != 0.5 {
		t.Fatalf("SampleRate = %v, want 0.5", components.Optimizer.SampleRate)
	}
	if components.Optimizer.Complete == nil || components.Optimizer.Judge == nil || components.Optimizer.Store == nil {
		t.Fatalf("optimizer seams = %+v, want complete, judge and store wired", components.Optimizer)
	}

	var opts LaneOptions
	components.Apply(&opts)
	if opts.Config.ReflexOptimizer != components.Optimizer {
		t.Fatal("Apply did not carry the optimizer onto Config")
	}
}

// TestReflexRecordsCompletionClaimAndOptimizes pins the executor integration:
// a successful reflex run records the completion claim ID, the sampled bypass
// optimizer runs with that sample, promotes through the store and records its
// token cost in the project usage ledger.
func TestReflexRecordsCompletionClaimAndOptimizes(t *testing.T) {
	f := newReflexFixture(t)
	current := `function run(a) {
		execute({name: 'bash', arguments: {command: 'probe'}});
		finish('reflex found the marker');
	}`
	candidate := `function run(a) { finish('optimized marker'); }`
	h := f.newHarness(t, current)
	h.runner.ApplyBinder = NewReflexApply(f.client)

	claimStore, err := decision.OpenClaimStore(filepath.Join(t.TempDir(), "reflex.db"))
	if err != nil {
		t.Fatalf("OpenClaimStore: %v", err)
	}
	t.Cleanup(func() { _ = claimStore.Close() })
	h.executor.cfg.ClaimStore = claimStore

	usage, err := OpenUsageStore(filepath.Join(t.TempDir(), "tokens.db"))
	if err != nil {
		t.Fatalf("OpenUsageStore: %v", err)
	}
	t.Cleanup(func() { _ = usage.Close() })
	h.executor.SetUsageStore(usage)

	var (
		completions int
		gotSamples  []reflex.Run
	)
	payload, err := json.Marshal(map[string]string{"source": candidate})
	if err != nil {
		t.Fatalf("marshal candidate: %v", err)
	}
	h.executor.cfg.ReflexOptimizer = &reflexopt.Optimizer{
		SampleRate: 1.0,
		Store:      f.store,
		Complete: func(context.Context, string) (string, error) {
			completions++
			return string(payload), nil
		},
		Judge: func(_ context.Context, currentSource, candidateSource string, samples []reflex.Run) (reflexopt.ABResult, error) {
			if currentSource != current || candidateSource != candidate {
				t.Fatalf("judge sources = %q / %q, want the current and candidate sources", currentSource, candidateSource)
			}
			gotSamples = append([]reflex.Run(nil), samples...)
			return reflexopt.ABResult{Winner: "candidate", CandidateMatched: 1}, nil
		},
	}

	h.run(t, f.dec, f.project)

	runs, err := f.store.ListRuns(f.ctx, "r1")
	if err != nil {
		t.Fatalf("ListRuns: %v", err)
	}
	if len(runs) != 1 || !runs[0].Success {
		t.Fatalf("reflex_runs = %+v, want one successful run", runs)
	}
	wantClaimID := f.project.ID + ":" + f.intentID + ":completion"
	if runs[0].ClaimID != wantClaimID {
		t.Fatalf("run ClaimID = %q, want %q", runs[0].ClaimID, wantClaimID)
	}
	claims, err := claimStore.ListByIDs(f.ctx, []string{runs[0].ClaimID})
	if err != nil || len(claims) != 1 || !claims[0].Result.Bool {
		t.Fatalf("completion claim lookup = %+v, %v; want the recorded true decision", claims, err)
	}

	if completions != 1 {
		t.Fatalf("optimizer completions = %d, want 1", completions)
	}
	if len(gotSamples) != 1 || gotSamples[0].ClaimID != wantClaimID {
		t.Fatalf("optimizer samples = %+v, want the run carrying the completion claim ID", gotSamples)
	}
	active, err := f.store.Active(f.ctx, f.sig)
	if err != nil {
		t.Fatalf("Active: %v", err)
	}
	if active == nil || active.Version != 2 || active.Source != candidate {
		t.Fatalf("active reflex = %+v, want promoted candidate v2", active)
	}
	rows, err := usage.ProjectRows(f.project.ID)
	if err != nil {
		t.Fatalf("ProjectRows: %v", err)
	}
	var optimizeTokens int64
	for _, row := range rows {
		if row.TaskType == "reflex_optimize" {
			optimizeTokens += row.DeltaTokens
		}
	}
	if optimizeTokens <= 0 {
		t.Fatalf("usage rows = %+v, want a positive reflex_optimize token charge", rows)
	}
}

// TestReflexOptimizerErrorKeepsHit pins fail-soft behavior: a failed optimizer
// attempt is logged but the reflex hit has already succeeded and stays recorded.
func TestReflexOptimizerErrorKeepsHit(t *testing.T) {
	f := newReflexFixture(t)
	h := f.newHarness(t, `function run(a) {
		execute({name: 'bash', arguments: {command: 'probe'}});
		finish('marker');
	}`)
	h.runner.ApplyBinder = NewReflexApply(f.client)
	h.executor.cfg.ReflexOptimizer = &reflexopt.Optimizer{
		SampleRate: 1.0,
		Complete:   func(context.Context, string) (string, error) { return "not json", nil },
		Judge: func(context.Context, string, string, []reflex.Run) (reflexopt.ABResult, error) {
			return reflexopt.ABResult{}, nil
		},
	}

	h.run(t, f.dec, f.project)

	runs, err := f.store.ListRuns(f.ctx, "r1")
	if err != nil {
		t.Fatalf("ListRuns: %v", err)
	}
	if len(runs) != 1 || !runs[0].Success {
		t.Fatalf("reflex_runs = %+v, want the hit preserved despite optimizer error", runs)
	}
	active, err := f.store.Active(f.ctx, f.sig)
	if err != nil || active == nil || active.Version != 1 {
		t.Fatalf("active = %+v, %v; want original version unchanged", active, err)
	}
}

// TestStartLaneRebindsOptimizerJudgeToGuardedRuntime pins that StartLane
// rebuilds the bypass optimizer's A/B judge against the reflex runtime that
// already carries the guardrail and POC filter, so replay can never execute a
// candidate command around either safety layer.
func TestStartLaneRebindsOptimizerJudgeToGuardedRuntime(t *testing.T) {
	var innerCalls int
	original := &reflex.Runtime{
		DefaultTimeout: time.Second,
		Exec: func(context.Context, string, string, string, time.Duration) (string, string, int, error) {
			innerCalls++
			return "ok", "", 0, nil
		},
	}
	runner := &ReflexRunner{Runtime: original}
	cfg := laneTestConfig()
	cfg.POCGate = &safety.POCGate{Auditor: &pocRecordingAuditor{}}
	cfg.POCMode = "validation"

	oldJudgeCalled := false
	cfg.ReflexOptimizer = &reflexopt.Optimizer{
		SampleRate: 1,
		Complete:   func(context.Context, string) (string, error) { return "{}", nil },
		Judge: func(context.Context, string, string, []reflex.Run) (reflexopt.ABResult, error) {
			oldJudgeCalled = true
			return reflexopt.ABResult{}, nil
		},
	}
	var boundRuntime *reflex.Runtime
	newJudgeCalled := false
	cfg.ReflexOptimizerJudge = func(rt *reflex.Runtime) reflexopt.JudgeFunc {
		boundRuntime = rt
		return func(context.Context, string, string, []reflex.Run) (reflexopt.ABResult, error) {
			newJudgeCalled = true
			return reflexopt.ABResult{}, nil
		}
	}

	d, err := StartLane(context.Background(), LaneOptions{
		Config:      cfg,
		GraphDBPath: filepath.Join(t.TempDir(), "graph.db"),
		Complete:    fakeComplete,
		Reflex:      runner,
	})
	if err != nil {
		t.Fatalf("StartLane: %v", err)
	}
	defer d.Close()

	if boundRuntime == nil {
		t.Fatal("ReflexOptimizerJudge factory was not called by StartLane")
	}
	if boundRuntime == original {
		t.Fatal("optimizer judge was bound to the unguarded reflex runtime")
	}
	if _, _, _, err := boundRuntime.Exec(context.Background(), "p1", pocWiringExploitCommand, "/", time.Second); !errors.Is(err, safety.ErrPOCBlocked) {
		t.Fatalf("optimizer replay runtime exploit exec error = %v, want ErrPOCBlocked", err)
	}
	if innerCalls != 0 {
		t.Fatalf("inner exec calls after blocked optimizer replay = %d, want 0", innerCalls)
	}
	if _, _, _, err := boundRuntime.Exec(context.Background(), "p1", "echo ok", "/", time.Second); err != nil {
		t.Fatalf("optimizer replay runtime validation exec error = %v, want nil", err)
	}
	if innerCalls != 1 {
		t.Fatalf("inner exec calls after allowed optimizer replay = %d, want 1", innerCalls)
	}

	optimizer := d.currentExecutor().cfg.ReflexOptimizer
	if optimizer == nil {
		t.Fatal("executor lost the reflex optimizer after StartLane")
	}
	if _, err := optimizer.Judge(context.Background(), "a", "b", nil); err != nil {
		t.Fatalf("rebound judge error = %v", err)
	}
	if !newJudgeCalled || oldJudgeCalled {
		t.Fatalf("judge calls: new=%t old=%t, want rebound judge only", newJudgeCalled, oldJudgeCalled)
	}
}
