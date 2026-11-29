package dispatch

import (
	"testing"

	"AIxVuln/decision"
	"AIxVuln/graph"
)

// TestPlanClaimSignatureMatchesReflexSignature pins the contract between the
// planner gate and the executor short-circuit: both must derive the structural
// signature from the same Features, including the hint digest. A mismatch makes
// every learned reflex unreachable (I1).
func TestPlanClaimSignatureMatchesReflexSignature(t *testing.T) {
	d := &Dispatcher{cfg: Config{Policy: decision.Policy{}}}
	p := graph.Project{ID: "p1"}
	intent := openIntent{ID: "i1", Type: "gap", Content: "probe the target"}

	for _, hints := range []int{0, 1, 3} {
		for _, facts := range []int{2, 3, 5} {
			stats := graphStats{
				FactCount:       facts,
				HintCount:       hints,
				OrdinaryIntents: 2,
				OpenIntents:     1,
			}
			got := d.planClaim(p, stats, intent).Signature
			want := reflexSignature(stats, intent)
			if got != want {
				t.Fatalf("hints=%d facts=%d: planClaim signature %q != reflexSignature %q", hints, facts, got, want)
			}
		}
	}
}
