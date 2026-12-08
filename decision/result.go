package decision

import (
	"math"
	"sort"
)

// Result is the normalized answer to a Claim. Only the field relevant to the
// question kind is populated with a decision; the rest are audit metadata.
type Result struct {
	Bool          bool
	Choice        string
	Rank          []string
	Probabilities map[string]float64
	Score         float64
	// Scored marks a score judgment. Policy gates it on Score rather than
	// Confidence: official System One reports the expected level as Score and
	// its concentration as Confidence, and the level is the calibrated answer.
	Scored     bool
	Confidence float64
	Model      string
	LatencyMS  int64
}

// normalizeProbabilities ranks the candidate keys by descending probability
// and clamps the distribution to a valid simplex (non-negative, sum <= 1).
// Options missing from the response are treated as zero-probability candidates
// so that Rank and Probabilities stay aligned.
func normalizeProbabilities(probs map[string]float64, options []string) ([]string, map[string]float64) {
	merged := make(map[string]float64, len(probs)+len(options))
	for _, opt := range options {
		merged[opt] = 0
	}
	for key, value := range probs {
		if math.IsNaN(value) || math.IsInf(value, 0) {
			continue
		}
		if value < 0 {
			value = 0
		}
		merged[key] = value
	}
	if len(merged) == 0 {
		return nil, nil
	}

	sum := 0.0
	for _, value := range merged {
		sum += value
	}
	if sum > 1 {
		for key := range merged {
			merged[key] /= sum
		}
	}

	rank := make([]string, 0, len(merged))
	for key := range merged {
		rank = append(rank, key)
	}
	sort.Slice(rank, func(i, j int) bool {
		if merged[rank[i]] != merged[rank[j]] {
			return merged[rank[i]] > merged[rank[j]]
		}
		return rank[i] < rank[j]
	})
	return rank, merged
}
