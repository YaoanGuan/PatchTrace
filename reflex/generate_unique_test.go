package reflex

import (
	"context"
	"testing"

	"AIxVuln/decision"
)

// TestGeneratorCountsUniqueClaims pins the I7 threshold rule: repeated
// judgments of the same claim ID are one confirmed example, not many. Three
// history rows for one ID must not cross a threshold of three; three distinct
// IDs must.
func TestGeneratorCountsUniqueClaims(t *testing.T) {
	completer := &fakeCompleter{responses: []string{mustReflexJSON("candidate", validGenerateSource, nil)}}
	g := &Generator{Threshold: 3, Runs: 1, Complete: completer.complete}

	duplicates := []decision.Record{
		{Claim: decision.Claim{ID: "claim-same", Content: "x"}, Meta: decision.Meta{Outcome: "ok"}},
		{Claim: decision.Claim{ID: "claim-same", Content: "x"}, Meta: decision.Meta{Outcome: "plan"}},
		{Claim: decision.Claim{ID: "claim-same", Content: "x"}, Meta: decision.Meta{Outcome: "binding"}},
	}
	cand, err := g.MaybeGenerate(context.Background(), "sig.unique", duplicates)
	if err != nil {
		t.Fatalf("MaybeGenerate(duplicates) error = %v, want nil", err)
	}
	if cand != nil {
		t.Fatalf("three rows for one claim crossed the threshold: %+v", cand)
	}
	if calls := completer.calls.Load(); calls != 0 {
		t.Fatalf("generation ran %d times for duplicate claim IDs, want 0", calls)
	}

	distinct := []decision.Record{
		{Claim: decision.Claim{ID: "claim-a", Content: "x"}, Meta: decision.Meta{Outcome: "ok"}},
		{Claim: decision.Claim{ID: "claim-b", Content: "x"}, Meta: decision.Meta{Outcome: "ok"}},
		{Claim: decision.Claim{ID: "claim-c", Content: "x"}, Meta: decision.Meta{Outcome: "ok"}},
	}
	cand, err = g.MaybeGenerate(context.Background(), "sig.unique", distinct)
	if err != nil {
		t.Fatalf("MaybeGenerate(distinct) error = %v", err)
	}
	if cand == nil {
		t.Fatal("three distinct claims did not trigger generation")
	}
}
