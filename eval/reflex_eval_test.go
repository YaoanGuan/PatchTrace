package eval

import (
	"context"
	"reflect"
	"strings"
	"testing"
	"time"

	"AIxVuln/decision"
	"AIxVuln/reflex"
)

// fakeReflexExec is a canned sandbox boundary: replay tests never run commands.
func fakeReflexExec() reflex.ExecFunc {
	return func(context.Context, string, string, string, time.Duration) (string, string, int, error) {
		return "", "", 0, nil
	}
}

func reflexEvalClaim(id string, result decision.Result) decision.Record {
	return decision.Record{
		Claim:  decision.Claim{ID: id, ProjectID: "proj"},
		Result: result,
	}
}

func TestReflexABJudge(t *testing.T) {
	ctx := context.Background()
	rt := &reflex.Runtime{DefaultTimeout: time.Second, Exec: fakeReflexExec()}

	const (
		allowSource = `function run(a) { finish({fact: "ok", verdict: {choice: "allow"}}); }`
		denySource  = `function run(a) { finish({fact: "ok", verdict: {choice: "deny"}}); }`
	)
	claims := []decision.Record{
		reflexEvalClaim("c1", decision.Result{Choice: "allow"}),
		reflexEvalClaim("c2", decision.Result{Choice: "allow"}),
	}
	samples := []reflex.Run{
		{ID: "run-1", ClaimID: "c1"},
		{ID: "run-2", ClaimID: "c2"},
		{ID: "run-3", ClaimID: "c1"},
		{ID: "run-4", ClaimID: ""},
		{ID: "run-5", ClaimID: "   "},
	}

	t.Run("candidate that reproduces every claim wins", func(t *testing.T) {
		var calls int
		var gotIDs []string
		load := func(_ context.Context, ids []string) ([]decision.Record, error) {
			calls++
			gotIDs = append([]string(nil), ids...)
			return claims, nil
		}
		judge := ABJudge(rt, load)
		// The current source matches none of the claims, so a candidate that
		// reproduces every claim strictly improves the matched count.
		res, err := judge(ctx, denySource, allowSource, samples)
		if err != nil {
			t.Fatalf("judge: %v", err)
		}
		if calls != 1 {
			t.Fatalf("loader calls = %d, want 1", calls)
		}
		if !reflect.DeepEqual(gotIDs, []string{"c1", "c2"}) {
			t.Fatalf("loader ids = %#v, want deduped [c1 c2]", gotIDs)
		}
		if res.Winner != "candidate" {
			t.Fatalf("Winner = %q, want candidate", res.Winner)
		}
		if res.CurrentMatched != 0 || res.CurrentMismatched != 2 {
			t.Fatalf("current = %d/%d, want 0/2", res.CurrentMatched, res.CurrentMatched+res.CurrentMismatched)
		}
		if res.CandidateMatched != 2 || res.CandidateMismatched != 0 {
			t.Fatalf("candidate = %d/%d, want 2/2", res.CandidateMatched, res.CandidateMatched+res.CandidateMismatched)
		}
		if !strings.Contains(res.Reason, "candidate 2/2") {
			t.Fatalf("Reason = %q, want it to name the decisive candidate counts", res.Reason)
		}
	})

	t.Run("candidate that mismatches loses", func(t *testing.T) {
		load := func(context.Context, []string) ([]decision.Record, error) { return claims, nil }
		judge := ABJudge(rt, load)
		res, err := judge(ctx, allowSource, denySource, samples)
		if err != nil {
			t.Fatalf("judge: %v", err)
		}
		if res.Winner != "current" {
			t.Fatalf("Winner = %q, want current", res.Winner)
		}
		if res.CandidateMismatched != 2 {
			t.Fatalf("candidate mismatches = %d, want 2", res.CandidateMismatched)
		}
	})

	t.Run("nil loader errors", func(t *testing.T) {
		judge := ABJudge(rt, nil)
		if _, err := judge(ctx, allowSource, allowSource, samples); err == nil {
			t.Fatal("error = nil, want a missing-loader error")
		}
	})

	t.Run("empty claim set errors without calling the loader", func(t *testing.T) {
		calls := 0
		judge := ABJudge(rt, func(context.Context, []string) ([]decision.Record, error) {
			calls++
			return claims, nil
		})
		if _, err := judge(ctx, allowSource, allowSource, []reflex.Run{{ID: "run-1"}}); err == nil {
			t.Fatal("error = nil, want an empty-claim error")
		}
		if calls != 0 {
			t.Fatalf("loader calls = %d, want 0", calls)
		}
	})
}

// TestReflexCompare pins the A/B gate directly: a zero-mismatch candidate that
// strictly beats the current matched count wins, and invalid inputs error.
func TestReflexCompare(t *testing.T) {
	ctx := context.Background()
	rt := &reflex.Runtime{DefaultTimeout: time.Second, Exec: fakeReflexExec()}
	const (
		allowSource = `function run(a) { finish({fact: "ok", verdict: {choice: "allow"}}); }`
		denySource  = `function run(a) { finish({fact: "ok", verdict: {choice: "deny"}}); }`
	)
	claims := []decision.Record{
		reflexEvalClaim("c1", decision.Result{Choice: "allow"}),
		reflexEvalClaim("c2", decision.Result{Choice: "allow"}),
	}

	res, err := Compare(ctx, rt, denySource, allowSource, claims)
	if err != nil {
		t.Fatalf("Compare: %v", err)
	}
	if res.Winner != "candidate" {
		t.Fatalf("Winner = %q, want candidate", res.Winner)
	}
	if res.CurrentMatched != 0 || res.CandidateMatched != 2 {
		t.Fatalf("counts = current %d, candidate %d, want 0 and 2", res.CurrentMatched, res.CandidateMatched)
	}
	if !strings.Contains(res.Reason, "candidate 2/2 vs current 0/2") {
		t.Fatalf("Reason = %q, want decisive counts", res.Reason)
	}

	if _, err := Compare(ctx, nil, allowSource, allowSource, claims); err == nil {
		t.Fatal("nil runtime error = nil, want error")
	}
	if _, err := Compare(ctx, rt, "  ", allowSource, claims); err == nil {
		t.Fatal("blank current source error = nil, want error")
	}
	if _, err := Compare(ctx, rt, allowSource, "", claims); err == nil {
		t.Fatal("blank candidate source error = nil, want error")
	}
	if _, err := Compare(ctx, rt, allowSource, allowSource, nil); err == nil {
		t.Fatal("empty claims error = nil, want error")
	}
}
