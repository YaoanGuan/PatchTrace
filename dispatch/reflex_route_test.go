package dispatch

import (
	"context"
	"strings"
	"testing"

	"AIxVuln/fingerprint"
)

// TestReflexRoutesEvidenceThroughFingerprintRouter pins that the runner
// consumes its configured Router after a successful reflex run and hands the
// final RouteResult to the configured recorder exactly once.
func TestReflexRoutesEvidenceThroughFingerprintRouter(t *testing.T) {
	f := newReflexFixture(t)
	h := f.newHarness(t, `function run(a) {
		execute({name: 'bash', arguments: {command: 'probe'}});
		finish('fingerprint_lookup server="nginx/1.18.0"');
	}`)
	h.runner.ApplyBinder = NewReflexApply(f.client)
	h.runner.Router = fingerprint.NewDefaultRouter()
	var recorded []fingerprint.RouteResult
	h.runner.RouteRecorder = func(_ context.Context, rec fingerprint.RouteResult) error {
		recorded = append(recorded, rec)
		return nil
	}

	h.run(t, f.dec, f.project)

	if len(recorded) != 1 {
		t.Fatalf("route recorder calls = %d, want exactly 1", len(recorded))
	}
	if recorded[0].Fallback || len(recorded[0].Matches) == 0 {
		t.Fatalf("route result = %+v, want a keyword hit", recorded[0])
	}
	match := recorded[0].Matches[0]
	if match.Product != "nginx" || match.Version != "1.18.0" || match.SourceKeyword != "nginx/" {
		t.Fatalf("match = %+v, want nginx/1.18.0 via keyword nginx/", match)
	}
	runs, err := f.store.ListRuns(f.ctx, "r1")
	if err != nil {
		t.Fatalf("ListRuns: %v", err)
	}
	if len(runs) != 1 || !runs[0].Success {
		t.Fatalf("reflex_runs = %+v, want the hit preserved alongside routing", runs)
	}
}

// TestReflexPersistsRouteBasisToStore pins the production path: with no
// explicit recorder the runner writes the routing basis into reflex.db's
// fingerprints table, linked to project/reflex/intent in the evidence text.
func TestReflexPersistsRouteBasisToStore(t *testing.T) {
	f := newReflexFixture(t)
	h := f.newHarness(t, `function run(a) {
		execute({name: 'bash', arguments: {command: 'probe'}});
		finish('fingerprint_lookup server="nginx/1.18.0"');
	}`)
	h.runner.ApplyBinder = NewReflexApply(f.client)
	h.runner.Router = fingerprint.NewDefaultRouter()

	h.run(t, f.dec, f.project)

	got, err := f.store.ListFingerprints(f.ctx)
	if err != nil {
		t.Fatalf("ListFingerprints: %v", err)
	}
	if len(got) != 1 {
		t.Fatalf("fingerprints = %d rows, want 1: %+v", len(got), got)
	}
	if got[0].Product != "nginx" || got[0].Version != "1.18.0" || got[0].SourceKeyword != "nginx/" {
		t.Fatalf("fingerprint = %+v, want nginx/1.18.0", got[0])
	}
	evidence := got[0].Evidence
	for _, want := range []string{"project=" + f.project.ID, "reflex=r1", "intent=" + f.intentID, "fallback=false", "basis="} {
		if !strings.Contains(evidence, want) {
			t.Fatalf("fingerprint evidence = %q, want %q", evidence, want)
		}
	}
}

// TestReflexRouteMissRecordsFallbackWithoutFabricatingMatch pins the no-hit
// rule: a miss is recorded as a fallback row with no product/version/keyword.
func TestReflexRouteMissRecordsFallbackWithoutFabricatingMatch(t *testing.T) {
	f := newReflexFixture(t)
	h := f.newHarness(t, `function run(a) {
		execute({name: 'bash', arguments: {command: 'probe'}});
		finish('plain observation without banners');
	}`)
	h.runner.ApplyBinder = NewReflexApply(f.client)
	h.runner.Router = fingerprint.NewDefaultRouter()

	h.run(t, f.dec, f.project)

	got, err := f.store.ListFingerprints(f.ctx)
	if err != nil {
		t.Fatalf("ListFingerprints: %v", err)
	}
	if len(got) != 1 {
		t.Fatalf("fingerprints = %d rows, want 1: %+v", len(got), got)
	}
	if got[0].Product != "" || got[0].Version != "" || got[0].SourceKeyword != "" {
		t.Fatalf("miss fingerprint = %+v, want no fabricated match", got[0])
	}
	if !strings.Contains(got[0].Evidence, "fallback=true") {
		t.Fatalf("miss evidence = %q, want fallback=true", got[0].Evidence)
	}
}
