package dispatch

import (
	"context"
	"path/filepath"
	"testing"

	"AIxVuln/decision"
	"AIxVuln/dispatch/runtime"
	"AIxVuln/dispatch/tasks"
	"AIxVuln/dispatch/worker"
	"AIxVuln/graph"
	"AIxVuln/graphserver"
)

// TestBindingAndCompletionClaimsRecorded pins I3: the executor-built binding
// and completion gates persist an audit claim, so a reflex hit is traceable
// back to the JEV decisions that admitted its tool calls and its result.
func TestBindingAndCompletionClaimsRecorded(t *testing.T) {
	f := newReflexFixture(t)
	store, err := decision.OpenClaimStore(filepath.Join(t.TempDir(), "claims.db"))
	if err != nil {
		t.Fatalf("OpenClaimStore: %v", err)
	}
	t.Cleanup(func() { _ = store.Close() })

	decider := &reflexPointDecider{}
	h := f.newHarness(t, `function run(a) {
		execute({name: 'bash', arguments: {command: 'probe'}});
		finish('reflex found the marker');
	}`)
	h.runner.ApplyBinder = NewReflexApply(f.client)
	// Rebuild the executor configuration so the claim store is wired.
	cfg := executorConfig(4, 4, 4)
	cfg.Reflex = h.runner
	cfg.Decider = decider
	cfg.ClaimStore = store
	h.executor = newExecutor(cfg, f.client, executorTestRegistry(t, h.driver), nil, executorDeps{
		exploreWithOptions: func(context.Context, graphserver.Client, worker.Driver, runtime.SandboxRuntime, graph.Project, string, tasks.ExploreOptions) error {
			return nil
		},
	})

	h.run(t, f.dec, f.project)

	records, err := store.ListBySignature(context.Background(), f.sig)
	if err != nil {
		t.Fatalf("ListBySignature: %v", err)
	}
	var binding, completion *decision.Record
	for i := range records {
		switch records[i].Claim.Point {
		case decision.PointBinding:
			binding = &records[i]
		case decision.PointCompletion:
			completion = &records[i]
		}
	}
	if binding == nil {
		t.Fatalf("records = %+v, want a PointBinding claim", records)
	}
	if binding.Meta.Outcome != "binding" {
		t.Fatalf("binding outcome = %q, want binding", binding.Meta.Outcome)
	}
	if binding.Meta.Model == "" && binding.Meta.Decision == "" {
		t.Fatalf("binding meta = %+v, want model/decision audit fields", binding.Meta)
	}
	if _, ok := binding.Claim.Args["command"]; !ok {
		t.Fatalf("binding Args = %+v, want the tool arguments", binding.Claim.Args)
	}
	if completion == nil {
		t.Fatalf("records = %+v, want a PointCompletion claim", records)
	}
	if completion.Meta.Outcome != "done" {
		t.Fatalf("completion outcome = %q, want done", completion.Meta.Outcome)
	}
}
