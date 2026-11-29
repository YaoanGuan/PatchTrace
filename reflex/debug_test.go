package reflex

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"testing"
	"time"

	"AIxVuln/decision"
)

// fakeExec is a canned sandbox boundary: replay tests never run real commands.
func fakeExec(stdout, stderr string, exitCode int) ExecFunc {
	return func(ctx context.Context, projectID, command, workdir string, timeout time.Duration) (string, string, int, error) {
		return stdout, stderr, exitCode, nil
	}
}

func replayClaim(id, projectID string, features map[string]any, result decision.Result) decision.Record {
	return decision.Record{
		Claim: decision.Claim{
			ID:        id,
			ProjectID: projectID,
			Features:  features,
		},
		Result: result,
	}
}

// TestReplayMismatchRejected pins the replay gate: only a 100% parity replay may
// be promoted. One mismatching claim yields Mismatched=1 with a reason, and
// Promote rejects the candidate with ErrParityMismatch.
func TestReplayMismatchRejected(t *testing.T) {
	ctx := context.Background()
	const src = `function run(a, read, step, occurrence) { finish({fact: "ok", verdict: {choice: "allow"}}); }`

	rt := &Runtime{DefaultTimeout: time.Second, Exec: fakeExec("", "", 0)}
	claims := []decision.Record{
		replayClaim("c1", "proj", map[string]any{"target": "alpha"}, decision.Result{Choice: "allow"}),
		replayClaim("c2", "proj", nil, decision.Result{Choice: "deny"}),
	}

	parity, err := Replay(ctx, rt, src, claims)
	if err != nil {
		t.Fatalf("Replay: %v", err)
	}
	if parity.Matched != 1 || parity.Mismatched != 1 {
		t.Fatalf("Parity = %+v, want matched=1 mismatched=1", parity)
	}
	if len(parity.Reasons) == 0 {
		t.Fatal("Parity.Reasons is empty, want a mismatch reason")
	}
	if !strings.Contains(parity.Reasons[0], "c2") {
		t.Fatalf("reason %q does not identify claim c2", parity.Reasons[0])
	}
	// Replay must never mutate the recorded features map.
	if len(claims[0].Claim.Features) != 1 || claims[0].Claim.Features["target"] != "alpha" {
		t.Fatalf("record features mutated: %#v", claims[0].Claim.Features)
	}

	store := openTestStore(t)
	_, err = store.Promote(ctx, Candidate{
		Name:       "allow_candidate",
		Signature:  "sig-choice",
		Source:     src,
		ArgsSchema: `{"type":"object"}`,
	}, parity)
	if !errors.Is(err, ErrParityMismatch) {
		t.Fatalf("Promote error = %v, want ErrParityMismatch", err)
	}

	t.Run("invalid input", func(t *testing.T) {
		const validSrc = `function run(a) { finish({fact: "ok", verdict: {bool: true}}); }`
		validClaims := []decision.Record{replayClaim("c1", "proj", nil, decision.Result{Bool: true})}

		if _, err := Replay(ctx, nil, validSrc, validClaims); !errors.Is(err, ErrInvalid) {
			t.Fatalf("nil runtime error = %v, want ErrInvalid", err)
		}
		if _, err := Replay(ctx, rt, "   ", validClaims); !errors.Is(err, ErrInvalid) {
			t.Fatalf("blank source error = %v, want ErrInvalid", err)
		}
		if _, err := Replay(ctx, rt, validSrc, nil); !errors.Is(err, ErrInvalid) {
			t.Fatalf("empty claims error = %v, want ErrInvalid", err)
		}
		if _, err := Replay(ctx, rt, `function run() { eval("1"); }`, validClaims); !errors.Is(err, ErrForbidden) {
			t.Fatalf("forbidden source error = %v, want ErrForbidden", err)
		}
	})
}

// TestReplayExecuteReflex proves a replayed reflex that calls execute() works:
// the fixed replay sandbox identity satisfies evidence.Capture, the fake Exec
// runs once, and the execute() return object reaches the script.
func TestReplayExecuteReflex(t *testing.T) {
	ctx := context.Background()
	const src = `function run(a, read, step, occurrence) {
		var r = execute({name: 'bash', arguments: {command: 'true'}});
		finish({fact: r.stdout, verdict: {choice: r.exit_code === 0 ? 'allow' : 'deny'}});
	}`

	var execs int
	var gotProject, gotWorkdir string
	rt := &Runtime{
		DefaultTimeout: time.Second,
		Exec: func(ctx context.Context, projectID, command, workdir string, timeout time.Duration) (string, string, int, error) {
			execs++
			gotProject, gotWorkdir = projectID, workdir
			return "evidence-out", "", 0, nil
		},
	}

	parity, err := Replay(ctx, rt, src, []decision.Record{
		replayClaim("c1", "proj", map[string]any{"target": "alpha"}, decision.Result{Choice: "allow"}),
	})
	if err != nil {
		t.Fatalf("Replay: %v", err)
	}
	if parity.Matched != 1 || parity.Mismatched != 0 {
		t.Fatalf("Parity = %+v, want matched=1 mismatched=0", parity)
	}
	if execs != 1 {
		t.Fatalf("execute calls = %d, want 1 (evidence must be produced)", execs)
	}
	if gotProject != "proj" {
		t.Fatalf("exec project = %q, want proj", gotProject)
	}
	if gotWorkdir != replayWorkdir {
		t.Fatalf("exec workdir = %q, want %q", gotWorkdir, replayWorkdir)
	}
}

// TestReplayParityBranches exercises every comparison branch: bool match and
// mismatch, stop/defer mapping, score tolerance, features reaching the script as
// a, and the Reasons cap.
func TestReplayParityBranches(t *testing.T) {
	ctx := context.Background()
	rt := &Runtime{DefaultTimeout: time.Second, Exec: fakeExec("", "", 0)}

	t.Run("bool match and mismatch", func(t *testing.T) {
		const src = `function run(a) { finish({fact: "ok", verdict: {bool: true}}); }`
		match, err := Replay(ctx, rt, src, []decision.Record{
			replayClaim("c1", "proj", nil, decision.Result{Bool: true}),
		})
		if err != nil || match.Matched != 1 || match.Mismatched != 0 {
			t.Fatalf("bool match Parity = %+v/%v, want matched=1", match, err)
		}
		miss, err := Replay(ctx, rt, src, []decision.Record{
			replayClaim("c2", "proj", nil, decision.Result{Bool: false}),
		})
		if err != nil || miss.Matched != 0 || miss.Mismatched != 1 || len(miss.Reasons) == 0 {
			t.Fatalf("bool mismatch Parity = %+v/%v, want one mismatch with reason", miss, err)
		}
	})

	t.Run("stop mapping", func(t *testing.T) {
		const src = `function run(a) { stop(); }`
		match, err := Replay(ctx, rt, src, []decision.Record{
			replayClaim("c1", "proj", nil, decision.Result{Choice: "stop"}),
		})
		if err != nil || match.Matched != 1 || match.Mismatched != 0 {
			t.Fatalf("stop Parity = %+v/%v, want matched=1", match, err)
		}
	})

	t.Run("defer mapping", func(t *testing.T) {
		const src = `function run(a) { execute({name: 'bash', arguments: {command: 'true'}}); finish('nope'); }`
		deferred := &Runtime{
			DefaultTimeout: time.Second,
			Exec:           fakeExec("", "", 0),
			Bind: func(ctx context.Context, call ToolCall) (decision.Verdict, error) {
				return decision.VerdictReview, nil
			},
		}
		match, err := Replay(ctx, deferred, src, []decision.Record{
			replayClaim("c1", "proj", nil, decision.Result{Choice: "defer"}),
		})
		if err != nil || match.Matched != 1 || match.Mismatched != 0 {
			t.Fatalf("defer Parity = %+v/%v, want matched=1", match, err)
		}
	})

	t.Run("score tolerance", func(t *testing.T) {
		const src = `function run(a) { finish({fact: "ok", verdict: {score: 0.9}}); }`
		within, err := Replay(ctx, rt, src, []decision.Record{
			replayClaim("c1", "proj", nil, decision.Result{Score: 0.905}),
		})
		if err != nil || within.Matched != 1 || within.Mismatched != 0 {
			t.Fatalf("score within tolerance Parity = %+v/%v, want matched=1", within, err)
		}
		outside, err := Replay(ctx, rt, src, []decision.Record{
			replayClaim("c2", "proj", nil, decision.Result{Score: 0.95}),
		})
		if err != nil || outside.Matched != 0 || outside.Mismatched != 1 {
			t.Fatalf("score outside tolerance Parity = %+v/%v, want one mismatch", outside, err)
		}
	})

	t.Run("features reach script as a", func(t *testing.T) {
		const src = `function run(a) { finish({fact: "ok", verdict: {choice: a.marker === 'x' ? 'hit' : 'miss'}}); }`
		parity, err := Replay(ctx, rt, src, []decision.Record{
			replayClaim("c1", "proj", map[string]any{"marker": "x"}, decision.Result{Choice: "hit"}),
		})
		if err != nil || parity.Matched != 1 || parity.Mismatched != 0 {
			t.Fatalf("features Parity = %+v/%v, want matched=1", parity, err)
		}
	})

	t.Run("reasons cap", func(t *testing.T) {
		const src = `function run(a) { finish({fact: "ok", verdict: {choice: "allow"}}); }`
		claims := make([]decision.Record, 0, 25)
		for i := 0; i < 25; i++ {
			claims = append(claims, replayClaim(
				fmt.Sprintf("c%d", i), "proj", nil, decision.Result{Choice: "deny"}))
		}
		parity, err := Replay(ctx, rt, src, claims)
		if err != nil {
			t.Fatalf("Replay: %v", err)
		}
		if parity.Mismatched != 25 || parity.Matched != 0 {
			t.Fatalf("Parity = %+v, want all 25 mismatched", parity)
		}
		if len(parity.Reasons) != maxParityReasons {
			t.Fatalf("Reasons = %d, want cap %d while counting continues", len(parity.Reasons), maxParityReasons)
		}
	})
}
