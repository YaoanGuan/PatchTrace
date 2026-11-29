// This file implements the reflex A/B replay judge used by the V3-R12 bypass
// optimizer (reflexopt). It compares the current and candidate reflex sources
// over the same recorded claims and reports a clean candidate win only when the
// candidate has no mismatches and strictly more matches than the current source.
package eval

import (
	"context"
	"fmt"
	"strings"

	"AIxVuln/decision"
	"AIxVuln/reflex"
	"AIxVuln/reflexopt"
)

// ClaimLoader resolves claim IDs collected from reflex runs back to the
// recorded decision claims they name. The optimizer passes the unique claim IDs
// it saw, in input order.
type ClaimLoader func(ctx context.Context, claimIDs []string) ([]decision.Record, error)

// Compare replays the current then candidate source over the same claims. The
// candidate wins only when it mismatches none and matches strictly more claims
// than the current source; every other outcome names "current" as the winner.
func Compare(ctx context.Context, rt *reflex.Runtime, currentSource, candidateSource string, claims []decision.Record) (reflexopt.ABResult, error) {
	var result reflexopt.ABResult
	if rt == nil {
		return result, fmt.Errorf("eval: compare requires a runtime")
	}
	if strings.TrimSpace(currentSource) == "" {
		return result, fmt.Errorf("eval: current source is required")
	}
	if strings.TrimSpace(candidateSource) == "" {
		return result, fmt.Errorf("eval: candidate source is required")
	}
	if len(claims) == 0 {
		return result, fmt.Errorf("eval: compare requires at least one claim")
	}
	if ctx == nil {
		ctx = context.Background()
	}

	current, err := reflex.Replay(ctx, rt, currentSource, claims)
	if err != nil {
		return result, fmt.Errorf("eval: replay current: %w", err)
	}
	candidate, err := reflex.Replay(ctx, rt, candidateSource, claims)
	if err != nil {
		return result, fmt.Errorf("eval: replay candidate: %w", err)
	}

	result.CurrentMatched = current.Matched
	result.CurrentMismatched = current.Mismatched
	result.CandidateMatched = candidate.Matched
	result.CandidateMismatched = candidate.Mismatched
	result.Reason = fmt.Sprintf("candidate %d/%d vs current %d/%d",
		candidate.Matched, candidate.Matched+candidate.Mismatched,
		current.Matched, current.Matched+current.Mismatched,
	)
	if candidate.Mismatched == 0 && candidate.Matched > current.Matched {
		result.Winner = "candidate"
	} else {
		result.Winner = "current"
	}
	return result, nil
}

// ABJudge adapts a ClaimLoader and a reflex Runtime into a
// reflexopt.JudgeFunc. It collects the unique non-blank claim IDs from the
// sampled runs in input order, loads those claims once, and delegates to
// Compare with the sources passed straight through.
func ABJudge(rt *reflex.Runtime, load ClaimLoader) reflexopt.JudgeFunc {
	return func(ctx context.Context, currentSource, candidateSource string, samples []reflex.Run) (reflexopt.ABResult, error) {
		if load == nil {
			return reflexopt.ABResult{}, fmt.Errorf("eval: claim loader is required")
		}
		ids := uniqueClaimIDs(samples)
		if len(ids) == 0 {
			return reflexopt.ABResult{}, fmt.Errorf("eval: no claim ids in samples")
		}
		if ctx == nil {
			ctx = context.Background()
		}
		claims, err := load(ctx, ids)
		if err != nil {
			return reflexopt.ABResult{}, fmt.Errorf("eval: load claims: %w", err)
		}
		return Compare(ctx, rt, currentSource, candidateSource, claims)
	}
}

// uniqueClaimIDs returns the non-blank claim IDs of samples in input order,
// with duplicates removed.
func uniqueClaimIDs(samples []reflex.Run) []string {
	out := make([]string, 0, len(samples))
	seen := make(map[string]struct{}, len(samples))
	for _, run := range samples {
		id := strings.TrimSpace(run.ClaimID)
		if id == "" {
			continue
		}
		if _, dup := seen[id]; dup {
			continue
		}
		seen[id] = struct{}{}
		out = append(out, id)
	}
	return out
}
