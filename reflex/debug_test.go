package reflex

import (
	"context"
	"errors"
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
