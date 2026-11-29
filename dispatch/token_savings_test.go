package dispatch

import (
	"context"
	"testing"

	"AIxVuln/dispatch/runtime"
	"AIxVuln/dispatch/tasks"
	"AIxVuln/dispatch/worker"
	"AIxVuln/graph"
	"AIxVuln/graphserver"
)

// TestEstimateAvoidedTokens pins the shape of the token estimate: strictly
// positive and monotonically growing with the intent content it stands in for.
func TestEstimateAvoidedTokens(t *testing.T) {
	short := estimateAvoidedTokens(openIntent{Type: "gap", Content: "probe"})
	long := estimateAvoidedTokens(openIntent{Type: "gap", Content: "probe the target for a long while"})
	if short <= 0 {
		t.Fatalf("estimateAvoidedTokens(short) = %d, want > 0", short)
	}
	if long <= short {
		t.Fatalf("long=%d short=%d, want the estimate to grow with content", long, short)
	}
}

// TestReflexHitRecordsTokensSaved pins I4: a successful reflex writes a
// reflex_runs row with a positive tokens_saved and the outcome log reports it.
func TestReflexHitRecordsTokensSaved(t *testing.T) {
	f := newReflexFixture(t)
	h := f.newHarness(t, `function run(a) {
		execute({name: 'bash', arguments: {command: 'probe'}});
		finish('reflex found the marker');
	}`)
	h.runner.ApplyBinder = NewReflexApply(f.client)

	capture := &logCapture{}
	cfg := executorConfig(4, 4, 4)
	cfg.Reflex = h.runner
	cfg.Decider = &reflexPointDecider{}
	cfg.Logf = capture.logf
	h.executor = newExecutor(cfg, f.client, executorTestRegistry(t, h.driver), nil, executorDeps{
		exploreWithOptions: func(context.Context, graphserver.Client, worker.Driver, runtime.SandboxRuntime, graph.Project, string, tasks.ExploreOptions) error {
			return nil
		},
	})

	h.run(t, f.dec, f.project)

	runs, err := f.store.ListRuns(f.ctx, "r1")
	if err != nil {
		t.Fatalf("ListRuns: %v", err)
	}
	saved := int64(0)
	found := false
	for _, run := range runs {
		if run.Success {
			saved = run.TokensSaved
			found = true
		}
	}
	if !found {
		t.Fatalf("runs = %+v, want one successful run", runs)
	}
	if saved <= 0 {
		t.Fatalf("tokens_saved = %d, want > 0", saved)
	}
	capture.require(t, "tokens_saved=")
}
