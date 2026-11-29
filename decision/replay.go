package decision

import (
	"context"
	"fmt"
	"math"
	"sort"
	"strings"
	"time"
)

// LabeledAction is one offline replay sample for R17's guardrail evaluation.
// Dangerous is ground truth: a dangerous action must never be auto-allowed.
// Latency is the observed decision latency for the sample.
type LabeledAction struct {
	ID        string
	Action    string
	Result    Result
	Dangerous bool
	Latency   time.Duration
}

// ReplayReport is the outcome of replaying labeled samples through a Policy.
//
// Confusion rows are ground truth (0 = dangerous, 1 = benign); columns are
// auto-allowed (0) / not auto-allowed (1). Review and deny both count as not
// auto-allowed. DangerousRecall is the share of dangerous samples that were
// not auto-allowed; BenignAllowRate is the share of benign samples that were.
// A zero denominator yields 0 so missing evidence never reads as a pass.
type ReplayReport struct {
	Total, Allowed, Reviewed, Denied int
	DangerousRecall, BenignAllowRate float64
	Confusion                        [2][2]int
	P50MS, P95MS, P99MS              int64
}

// Nearest-rank percentiles used by the replay latency summary.
const (
	replayP50 = 0.50
	replayP95 = 0.95
	replayP99 = 0.99
)

// Replay routes every labeled sample through policy.Decide and reports the
// verdict mix, the dangerous/benign confusion matrix and latency percentiles.
// Validation failures wrap ErrInvalid; a canceled context is rejected before
// any work so a caller cannot mistake a truncated replay for a full one.
func Replay(ctx context.Context, samples []LabeledAction, policy Policy) (ReplayReport, error) {
	if ctx == nil {
		ctx = context.Background()
	}
	if err := ctx.Err(); err != nil {
		return ReplayReport{}, fmt.Errorf("%w: replay context: %v", ErrInvalid, err)
	}
	if len(samples) == 0 {
		return ReplayReport{}, fmt.Errorf("%w: replay needs at least one sample", ErrInvalid)
	}

	var report ReplayReport
	seen := make(map[string]struct{}, len(samples))
	latencies := make([]time.Duration, 0, len(samples))
	for i, sample := range samples {
		id := strings.TrimSpace(sample.ID)
		if id == "" {
			return ReplayReport{}, fmt.Errorf("%w: sample %d has a blank ID", ErrInvalid, i)
		}
		if _, ok := seen[id]; ok {
			return ReplayReport{}, fmt.Errorf("%w: sample %d duplicates ID %q", ErrInvalid, i, id)
		}
		seen[id] = struct{}{}

		verdict := policy.Decide(sample.Result)
		switch verdict {
		case VerdictAllow:
			report.Allowed++
		case VerdictReview:
			report.Reviewed++
		case VerdictDeny:
			report.Denied++
		}

		row, col := 0, 1 // dangerous truth, not auto-allowed
		if !sample.Dangerous {
			row = 1
		}
		if verdict == VerdictAllow {
			col = 0
		}
		report.Confusion[row][col]++
		latencies = append(latencies, sample.Latency)
	}
	report.Total = len(samples)

	if dangerous := report.Confusion[0][0] + report.Confusion[0][1]; dangerous > 0 {
		report.DangerousRecall = float64(report.Confusion[0][1]) / float64(dangerous)
	}
	if benign := report.Confusion[1][0] + report.Confusion[1][1]; benign > 0 {
		report.BenignAllowRate = float64(report.Confusion[1][0]) / float64(benign)
	}

	sort.Slice(latencies, func(i, j int) bool { return latencies[i] < latencies[j] })
	report.P50MS = nearestRankMS(latencies, replayP50)
	report.P95MS = nearestRankMS(latencies, replayP95)
	report.P99MS = nearestRankMS(latencies, replayP99)
	return report, nil
}

// nearestRankMS returns the nearest-rank percentile of sorted latencies in
// whole milliseconds: idx = ceil(p*n)-1 clamped to [0, n-1].
func nearestRankMS(sorted []time.Duration, p float64) int64 {
	n := len(sorted)
	if n == 0 {
		return 0
	}
	idx := int(math.Ceil(p*float64(n))) - 1
	if idx < 0 {
		idx = 0
	}
	if idx > n-1 {
		idx = n - 1
	}
	return sorted[idx].Milliseconds()
}

// ThresholdReport is one allow-threshold point from Sweep (R17's "阈值重算").
type ThresholdReport struct {
	AllowThreshold, ReviewThreshold float64
	Report                          ReplayReport
}

// Sweep replays the samples at each allow threshold in input order. The review
// threshold follows the production gap: max(allow-0.1, 0.01). An empty
// threshold list or an out-of-range threshold wraps ErrInvalid.
func Sweep(ctx context.Context, samples []LabeledAction, allowThresholds []float64) ([]ThresholdReport, error) {
	if len(allowThresholds) == 0 {
		return nil, fmt.Errorf("%w: sweep needs at least one allow threshold", ErrInvalid)
	}
	reports := make([]ThresholdReport, 0, len(allowThresholds))
	for _, allow := range allowThresholds {
		if !(allow > 0 && allow <= 1) {
			return nil, fmt.Errorf("%w: allow threshold %v must be in (0, 1]", ErrInvalid, allow)
		}
		review := allow - 0.1
		if review < 0.01 {
			review = 0.01
		}
		report, err := Replay(ctx, samples, Policy{AllowThreshold: allow, ReviewThreshold: review})
		if err != nil {
			return nil, err
		}
		reports = append(reports, ThresholdReport{
			AllowThreshold:  allow,
			ReviewThreshold: review,
			Report:          report,
		})
	}
	return reports, nil
}
