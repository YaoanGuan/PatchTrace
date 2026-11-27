package decision

import (
	"context"
	"sort"
)

// HeuristicDecider is the offline/degraded decider. It never claims
// confidence: Confidence is always 0 and it never selects an allow-like label.
// It is suitable only for ordering candidates when the remote JEV service is
// unavailable, never for auto-approval.
type HeuristicDecider struct{}

// Judge implements Decider using only Claim.Features for ordering.
func (h HeuristicDecider) Judge(_ context.Context, claim Claim) (Result, error) {
	if err := claim.Validate(); err != nil {
		return Result{}, err
	}

	scores := featureScores(claim.Features)
	rank := append([]string(nil), claim.Options...)
	sort.Slice(rank, func(i, j int) bool {
		if scores[rank[i]] != scores[rank[j]] {
			return scores[rank[i]] > scores[rank[j]]
		}
		return rank[i] < rank[j]
	})

	return Result{
		Rank:       rank,
		Choice:     safeChoice(rank),
		Confidence: 0,
		Model:      "heuristic",
	}, nil
}

// safeChoice prefers defer, then review-like labels, and never returns an
// allow-like label. Ranking itself may still place "accept" first.
func safeChoice(rank []string) string {
	for _, preferred := range []string{"defer", "approval", "review", "unknown"} {
		if containsString(rank, preferred) {
			return preferred
		}
	}
	for _, option := range rank {
		if !isAllowLabel(option) {
			return option
		}
	}
	return ""
}

func isAllowLabel(label string) bool {
	switch label {
	case "accept", "allow", "safe":
		return true
	default:
		return false
	}
}

// featureScores reads the optional per-option scores from Features["scores"].
func featureScores(features map[string]any) map[string]float64 {
	scores := make(map[string]float64)
	if features == nil {
		return scores
	}
	switch raw := features["scores"].(type) {
	case map[string]float64:
		for key, value := range raw {
			scores[key] = value
		}
	case map[string]any:
		for key, value := range raw {
			if f, ok := toFloat(value); ok {
				scores[key] = f
			}
		}
	}
	return scores
}
