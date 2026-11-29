package reflex

import (
	"context"
	"fmt"
	"math"
	"strings"

	"AIxVuln/decision"
)

const (
	// maxParityReasons bounds how many mismatch explanations Replay retains. A
	// pathological replay can mismatch on every claim; the Reasons slice is for
	// human diagnosis, so after the cap the counter keeps growing but the text
	// stops. Twenty is enough to characterise a failure mode without bloating a
	// promotion error.
	maxParityReasons = 20

	// replaySandboxID is the fixed synthetic sandbox identity a replayed claim
	// executes under. evidence.Capture refuses a blank sandbox id, and replay has
	// no live target of its own; the caller's Runtime.Exec remains the real
	// sandbox binding.
	replaySandboxID = "replay"
	// replayWorkdir is the fixed workdir handed to a replayed command. It is
	// syntactically valid so evidence capture never rejects it, but the caller's
	// Exec decides what the path means.
	replayWorkdir = "/"

	// replayScoreTolerance is the absolute tolerance for matching a score-point
	// verdict. Model score outputs are floats, so exact equality would reject an
	// otherwise exact replay.
	replayScoreTolerance = 0.01
)

// Parity summarises a replay: how many recorded claims the reflex reproduced
// exactly and how many it did not. Reasons carries up to maxParityReasons
// human-readable mismatch explanations in input order. A candidate may be
// promoted only when Matched > 0 and Mismatched == 0.
type Parity struct {
	Matched    int
	Mismatched int
	Reasons    []string
}

// addReason records one mismatch explanation, respecting the reason cap.
func (p *Parity) addReason(reason string) {
	if len(p.Reasons) < maxParityReasons {
		p.Reasons = append(p.Reasons, reason)
	}
}

// Replay runs src against every recorded claim in input order and compares the
// outcome with the decision the LLM path produced. It is the promotion gate: a
// non-zero-Mismatched Parity must never be promoted.
//
// The Runtime is caller-supplied because production replay needs an Exec bound
// to the real sandbox. Replay executes under the fixed replaySandboxID and
// replayWorkdir identity: replay re-evaluates a recorded claim, not a live
// target, and the caller's Exec remains the actual sandbox binding. A Run error
// is a mismatch, not a Replay error; the only non-nil errors are invalid inputs.
func Replay(ctx context.Context, rt *Runtime, src string, claims []decision.Record) (Parity, error) {
	var parity Parity
	if rt == nil {
		return parity, fmt.Errorf("%w: replay requires a runtime", ErrInvalid)
	}
	if strings.TrimSpace(src) == "" {
		return parity, fmt.Errorf("%w: replay source is required", ErrInvalid)
	}
	if len(claims) == 0 {
		return parity, fmt.Errorf("%w: replay requires at least one claim", ErrInvalid)
	}
	if err := StaticCheck(src); err != nil {
		return parity, err
	}
	if ctx == nil {
		ctx = context.Background()
	}

	for _, claim := range claims {
		// Args is the recorded invocation input (url/command/marker); Features is
		// the structural fallback for older rows that predate Args (I2).
		args := claim.Claim.Args
		if args == nil {
			args = claim.Claim.Features
		}
		if args == nil {
			args = map[string]any{}
		}
		out, runErr := rt.run(ctx, src, Input{
			ProjectID: claim.Claim.ProjectID,
			SandboxID: replaySandboxID,
			Workdir:   replayWorkdir,
			Args:      args,
		})
		if runErr != nil {
			parity.Mismatched++
			parity.addReason(replayReason(claim, Outcome{}, runErr))
			continue
		}
		if claimOutcomeMatches(claim.Result, out) {
			parity.Matched++
			continue
		}
		parity.Mismatched++
		parity.addReason(replayReason(claim, out, nil))
	}
	return parity, nil
}

// claimOutcomeMatches applies the replay comparison precedence:
//  1. a non-empty recorded choice is decisive; the synthetic "stop" and "defer"
//     choices also compare against the corresponding Outcome signals;
//  2. otherwise, if the reflex reported a score, the recorded score must match
//     within replayScoreTolerance (score-point claims);
//  3. otherwise the recorded bool is decisive.
func claimOutcomeMatches(result decision.Result, out Outcome) bool {
	if result.Choice != "" {
		if out.Verdict != nil && out.Verdict.Choice == result.Choice {
			return true
		}
		switch result.Choice {
		case "stop":
			return out.Stop
		case "defer":
			return out.Defer
		}
		return false
	}
	if out.Verdict != nil && out.Verdict.Score != nil {
		return math.Abs(*out.Verdict.Score-result.Score) <= replayScoreTolerance
	}
	return out.Verdict != nil && out.Verdict.Bool != nil && *out.Verdict.Bool == result.Bool
}

// replayReason renders one mismatch explanation as
// "<claimID>: expected ..., got ...".
func replayReason(claim decision.Record, out Outcome, runErr error) string {
	id := strings.TrimSpace(claim.Claim.ID)
	if id == "" {
		id = "<unknown>"
	}
	got := describeOutcome(out)
	if runErr != nil {
		got = "error: " + runErr.Error()
	}
	return fmt.Sprintf("%s: expected %s, got %s", id, describeExpected(claim.Result), got)
}

// describeExpected renders the recorded decision in the same vocabulary as
// describeOutcome.
func describeExpected(result decision.Result) string {
	if result.Choice != "" {
		return fmt.Sprintf("choice %q", result.Choice)
	}
	if result.Score != 0 {
		return fmt.Sprintf("score %g", result.Score)
	}
	return fmt.Sprintf("bool %t", result.Bool)
}

// describeOutcome renders what the reflex actually reported.
func describeOutcome(out Outcome) string {
	if out.Verdict != nil {
		parts := make([]string, 0, 3)
		if out.Verdict.Bool != nil {
			parts = append(parts, fmt.Sprintf("bool %t", *out.Verdict.Bool))
		}
		if out.Verdict.Choice != "" {
			parts = append(parts, fmt.Sprintf("choice %q", out.Verdict.Choice))
		}
		if out.Verdict.Score != nil {
			parts = append(parts, fmt.Sprintf("score %g", *out.Verdict.Score))
		}
		if len(parts) > 0 {
			return strings.Join(parts, " ")
		}
	}
	switch {
	case out.Stop:
		return "stop"
	case out.Defer:
		return "defer"
	default:
		return "no verdict"
	}
}
