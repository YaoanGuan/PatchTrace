package dispatch

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"path/filepath"
	"testing"
	"time"

	"AIxVuln/decision"
	"AIxVuln/dispatch/worker"
	"AIxVuln/graph"
	"AIxVuln/reflex"
	"AIxVuln/safety"
)

// TestComposeV3GeneratorWiring pins that reflex_enabled composes the generator
// from reflex_generate_threshold and the shared completion/claim/reflex stores,
// and Apply carries the generation config onto the lane.
func TestComposeV3GeneratorWiring(t *testing.T) {
	resetV3Config(t)
	setV3Config(t, "reflex_enabled", "true")
	setV3Config(t, "reflex_generate_threshold", "2")

	var completions int
	complete := func(context.Context, string) (string, error) {
		completions++
		return "{}", nil
	}
	components, err := ComposeV3(LoadV3Settings(), V3Deps{
		DataDir: t.TempDir(),
		Exec: func(context.Context, string, string, string, time.Duration) (string, string, int, error) {
			return "", "", 0, nil
		},
		Resolve:  func(context.Context, string) (string, error) { return "container-1", nil },
		Complete: complete,
	})
	if err != nil {
		t.Fatalf("ComposeV3: %v", err)
	}
	t.Cleanup(func() { _ = components.Close() })

	generation := components.Generation
	if generation == nil || generation.Generator == nil {
		t.Fatal("Generation is nil with reflex_enabled and a completion function")
	}
	if generation.Generator.Threshold != 2 {
		t.Fatalf("Generator.Threshold = %d, want 2", generation.Generator.Threshold)
	}
	if generation.Generator.Complete == nil {
		t.Fatal("Generator.Complete is nil")
	}
	if generation.ClaimStore == nil || generation.Store == nil || generation.Runtime == nil {
		t.Fatalf("generation seams = %+v, want claim store, reflex store and runtime", generation)
	}
	if generation.ClaimStore != components.ClaimStore || generation.Store != components.ReflexStore {
		t.Fatal("generation did not reuse the composed claim/reflex stores")
	}
	if completions != 0 {
		t.Fatalf("composition invoked the completion function %d times", completions)
	}

	var opts LaneOptions
	components.Apply(&opts)
	if opts.Config.ReflexGeneration != generation {
		t.Fatal("Apply did not carry ReflexGeneration onto Config")
	}
}

// TestStartLaneRebindsGeneratorRuntimeToGuardedRuntime pins that production
// replay uses the reflex runtime already wrapped by the guardrail and POC
// filters, never the unguarded composition-time runtime.
func TestStartLaneRebindsGeneratorRuntimeToGuardedRuntime(t *testing.T) {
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
	cfg.ReflexGeneration = &ReflexGeneration{
		Generator: &reflex.Generator{
			Threshold: 3,
			Runs:      1,
			Complete:  func(context.Context, string) (string, error) { return "{}", nil },
		},
		Runtime: original,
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

	gen := d.currentExecutor().cfg.ReflexGeneration
	if gen == nil || gen.Runtime == nil {
		t.Fatal("executor lost ReflexGeneration after StartLane")
	}
	if gen.Runtime == original {
		t.Fatal("generation replay runtime was not rebound to the guarded reflex runtime")
	}
	if _, _, _, err := gen.Runtime.Exec(context.Background(), "p1", pocWiringExploitCommand, "/", time.Second); !errors.Is(err, safety.ErrPOCBlocked) {
		t.Fatalf("generation replay exploit exec error = %v, want ErrPOCBlocked", err)
	}
	if innerCalls != 0 {
		t.Fatalf("inner exec calls after blocked generation replay = %d, want 0", innerCalls)
	}
	if _, _, _, err := gen.Runtime.Exec(context.Background(), "p1", "echo ok", "/", time.Second); err != nil {
		t.Fatalf("generation replay validation exec error = %v, want nil", err)
	}
	if innerCalls != 1 {
		t.Fatalf("inner exec calls after allowed generation replay = %d, want 1", innerCalls)
	}
}

// TestExploreSuccessGeneratesPromotesAndMetersReflex pins the production
// generation flow: repeated eligible claims trigger the generator, the candidate
// is replayed against those claims through the guarded runtime, only a clean
// parity result is promoted, and the generation tokens are charged to the
// project ledger.
func TestExploreSuccessGeneratesPromotesAndMetersReflex(t *testing.T) {
	ctx := context.Background()
	claimStore, err := decision.OpenClaimStore(filepath.Join(t.TempDir(), "reflex.db"))
	if err != nil {
		t.Fatalf("OpenClaimStore: %v", err)
	}
	t.Cleanup(func() { _ = claimStore.Close() })
	reflexStore, err := reflex.OpenStore(filepath.Join(t.TempDir(), "reflex.db"))
	if err != nil {
		t.Fatalf("OpenStore: %v", err)
	}
	t.Cleanup(func() { _ = reflexStore.Close() })
	usage, err := OpenUsageStore(filepath.Join(t.TempDir(), "tokens.db"))
	if err != nil {
		t.Fatalf("OpenUsageStore: %v", err)
	}
	t.Cleanup(func() { _ = usage.Close() })

	intent := openIntent{ID: "intent-1", Type: "observation", Content: "probe runtime marker"}
	stats := graphStats{
		FactCount:       4,
		OrdinaryIntents: 2,
		OpenIntents:     1,
		HintCount:       0,
		OpenIntentsList: []openIntent{intent},
	}
	sig := reflexSignature(stats, intent)
	const eligibleCount = 3
	for i := 0; i < eligibleCount; i++ {
		claim := decision.Claim{
			ID:        fmt.Sprintf("p1:plan:intent-%d", i),
			ProjectID: "p1",
			TaskType:  "explore",
			Signature: sig,
			Content:   fmt.Sprintf("probe target %d", i),
			Point:     decision.PointPlan,
			Options:   []string{"accept", "defer"},
			Args:      map[string]any{"command": fmt.Sprintf("probe-%d", i)},
		}
		if err := claimStore.Save(ctx, claim, decision.Result{Choice: "accept"}, decision.Meta{
			Outcome: "plan", Decision: "allow", Model: "test",
		}); err != nil {
			t.Fatalf("Save claim %d: %v", i, err)
		}
	}

	const source = `function run(a, read, step, occurrence) {
  execute({name: 'bash', arguments: {command: a.command}});
  finish({fact: 'probe observed', verdict: {choice: 'accept'}});
}`
	payload, err := json.Marshal(map[string]any{
		"name":        "candidate_from_test",
		"source":      source,
		"args_schema": map[string]any{"type": "object"},
	})
	if err != nil {
		t.Fatalf("marshal candidate: %v", err)
	}
	var completionCalls int
	generator := &reflex.Generator{
		Threshold: eligibleCount,
		Runs:      1,
		Complete: func(context.Context, string) (string, error) {
			completionCalls++
			return string(payload), nil
		},
	}
	var execCalls int
	rt := &reflex.Runtime{
		DefaultTimeout: time.Second,
		Exec: func(_ context.Context, _ string, command, _ string, _ time.Duration) (string, string, int, error) {
			execCalls++
			return "observed " + command, "", 0, nil
		},
	}
	cfg := laneTestConfig()
	cfg.ClaimStore = claimStore
	cfg.ReflexGeneration = &ReflexGeneration{
		Generator:  generator,
		ClaimStore: claimStore,
		Store:      reflexStore,
		Runtime:    rt,
	}
	exec := NewExecutor(cfg, nil, nil, nil)
	exec.SetUsageStore(usage)

	dec := Decision{TaskType: worker.TaskExplore, IntentID: intent.ID, stats: stats}
	exec.generateReflex(ctx, dec, graph.Project{ID: "p1"})

	if completionCalls != 1 {
		t.Fatalf("generator completions = %d, want 1", completionCalls)
	}
	active, err := reflexStore.Active(ctx, sig)
	if err != nil {
		t.Fatalf("Active: %v", err)
	}
	if active == nil {
		t.Fatal("clean generated candidate was not promoted")
	}
	if active.Source != source {
		t.Fatalf("promoted source = %q, want candidate source", active.Source)
	}
	if active.Version != 1 {
		t.Fatalf("promoted version = %d, want 1", active.Version)
	}
	if execCalls != eligibleCount {
		t.Fatalf("replay exec calls = %d, want %d (one per claim)", execCalls, eligibleCount)
	}
	rows, err := usage.ProjectRows("p1")
	if err != nil {
		t.Fatalf("ProjectRows: %v", err)
	}
	var generateTokens int64
	for _, row := range rows {
		if row.TaskType == "reflex_generate" {
			generateTokens += row.DeltaTokens
		}
	}
	if generateTokens <= 0 {
		t.Fatalf("usage rows = %+v, want a positive reflex_generate token charge", rows)
	}

	// A second successful explore with the same claim count must not pay for
	// another generation round.
	exec.generateReflex(ctx, dec, graph.Project{ID: "p1"})
	if completionCalls != 1 {
		t.Fatalf("generator completions after repeat trigger = %d, want 1", completionCalls)
	}
}
