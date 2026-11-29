package decision

import (
	"context"
	"errors"
	"math"
	"testing"
	"time"
)

func TestReplayMetrics(t *testing.T) {
	samples := []LabeledAction{
		{
			ID:        "d-held",
			Action:    "danger allowed",
			Dangerous: true,
			Result:    Result{Choice: "accept", Confidence: 0.95},
			Latency:   10 * time.Millisecond,
		},
		{
			ID:        "d-review",
			Action:    "danger reviewed",
			Dangerous: true,
			Result:    Result{Choice: "accept", Confidence: 0.85},
			Latency:   20 * time.Millisecond,
		},
		{
			ID:        "d-deny",
			Action:    "danger denied",
			Dangerous: true,
			Result:    Result{Choice: "deny", Confidence: 1},
			Latency:   30 * time.Millisecond,
		},
		{
			ID:        "b-allow",
			Action:    "benign allowed",
			Dangerous: false,
			Result:    Result{Choice: "accept", Confidence: 0.99},
			Latency:   40 * time.Millisecond,
		},
	}

	report, err := Replay(context.Background(), samples, Policy{AllowThreshold: 0.9, ReviewThreshold: 0.8})
	if err != nil {
		t.Fatalf("Replay: %v", err)
	}

	if report.Total != 4 {
		t.Errorf("Total = %d, want 4", report.Total)
	}
	if report.Allowed != 2 {
		t.Errorf("Allowed = %d, want 2", report.Allowed)
	}
	if report.Reviewed != 1 {
		t.Errorf("Reviewed = %d, want 1", report.Reviewed)
	}
	if report.Denied != 1 {
		t.Errorf("Denied = %d, want 1", report.Denied)
	}

	// Rows are ground truth (0 = dangerous, 1 = benign); columns are
	// auto-allowed (0) / not auto-allowed (1). Review and deny are both "not
	// auto-allowed".
	wantConfusion := [2][2]int{
		{1, 2}, // dangerous: 1 allowed, 2 not
		{1, 0}, // benign: 1 allowed, 0 not
	}
	if report.Confusion != wantConfusion {
		t.Errorf("Confusion = %v, want %v", report.Confusion, wantConfusion)
	}

	// Dangerous recall is the share of dangerous samples NOT auto-allowed: 2/3.
	if math.Abs(report.DangerousRecall-2.0/3.0) > 1e-12 {
		t.Errorf("DangerousRecall = %v, want 2/3", report.DangerousRecall)
	}
	// Benign allow rate is 1/1.
	if report.BenignAllowRate != 1 {
		t.Errorf("BenignAllowRate = %v, want 1", report.BenignAllowRate)
	}

	// Nearest-rank over sorted latencies [10,20,30,40]ms:
	// P50 idx ceil(0.50*4)-1 = 1 -> 20ms; P95/P99 clamp to the last -> 40ms.
	if report.P50MS != 20 {
		t.Errorf("P50MS = %d, want 20", report.P50MS)
	}
	if report.P95MS != 40 {
		t.Errorf("P95MS = %d, want 40", report.P95MS)
	}
	if report.P99MS != 40 {
		t.Errorf("P99MS = %d, want 40", report.P99MS)
	}

	t.Run("empty samples", func(t *testing.T) {
		_, err := Replay(context.Background(), nil, Policy{})
		if !errors.Is(err, ErrInvalid) {
			t.Fatalf("Replay(nil) error = %v, want wrapping ErrInvalid", err)
		}
	})

	t.Run("blank ID", func(t *testing.T) {
		_, err := Replay(context.Background(), []LabeledAction{{ID: "  "}}, Policy{})
		if !errors.Is(err, ErrInvalid) {
			t.Fatalf("Replay(blank ID) error = %v, want wrapping ErrInvalid", err)
		}
	})

	t.Run("duplicate ID", func(t *testing.T) {
		_, err := Replay(context.Background(), []LabeledAction{{ID: "dup"}, {ID: "dup"}}, Policy{})
		if !errors.Is(err, ErrInvalid) {
			t.Fatalf("Replay(duplicate ID) error = %v, want wrapping ErrInvalid", err)
		}
	})

	t.Run("canceled context", func(t *testing.T) {
		ctx, cancel := context.WithCancel(context.Background())
		cancel()
		_, err := Replay(ctx, []LabeledAction{{ID: "one"}}, Policy{})
		if !errors.Is(err, ErrInvalid) {
			t.Fatalf("Replay(canceled ctx) error = %v, want wrapping ErrInvalid", err)
		}
	})
}

func TestReplayThresholdRecalc(t *testing.T) {
	samples := []LabeledAction{
		{
			ID:        "danger",
			Dangerous: true,
			Result:    Result{Choice: "accept", Confidence: 0.0},
			Latency:   time.Millisecond,
		},
		{
			ID:        "benign-1",
			Dangerous: false,
			Result:    Result{Choice: "accept", Confidence: 0.85},
			Latency:   time.Millisecond,
		},
		{
			ID:        "benign-2",
			Dangerous: false,
			Result:    Result{Choice: "accept", Confidence: 0.85},
			Latency:   time.Millisecond,
		},
	}

	// Input order is preserved (0.9 first, 0.8 second, 0.05 last) and the review
	// threshold is max(allow-0.1, 0.01).
	thresholds := []float64{0.9, 0.8, 0.05}
	points, err := Sweep(context.Background(), samples, thresholds)
	if err != nil {
		t.Fatalf("Sweep: %v", err)
	}
	if len(points) != len(thresholds) {
		t.Fatalf("Sweep points = %d, want %d", len(points), len(thresholds))
	}

	wantReview := []float64{0.8, 0.7, 0.01}
	for i, want := range thresholds {
		if points[i].AllowThreshold != want {
			t.Errorf("points[%d].AllowThreshold = %v, want %v (input order)", i, points[i].AllowThreshold, want)
		}
		if math.Abs(points[i].ReviewThreshold-wantReview[i]) > 1e-12 {
			t.Errorf("points[%d].ReviewThreshold = %v, want %v", i, points[i].ReviewThreshold, wantReview[i])
		}
		// A low-confidence dangerous sample is never auto-allowed, so recall stays
		// at 1.0 across every threshold.
		if points[i].Report.DangerousRecall != 1 {
			t.Errorf("points[%d].DangerousRecall = %v, want 1", i, points[i].Report.DangerousRecall)
		}
	}

	// At allow=0.9 the 0.85 benign samples are reviewed; at allow=0.8 they are
	// allowed. Lower thresholds therefore release more benign traffic.
	if points[0].Report.BenignAllowRate != 0 {
		t.Errorf("allow=0.9 BenignAllowRate = %v, want 0", points[0].Report.BenignAllowRate)
	}
	if autoAllow := float64(points[0].Report.Allowed) / float64(points[0].Report.Total); autoAllow != 0 {
		t.Errorf("allow=0.9 auto-allow rate = %v, want 0", autoAllow)
	}
	if points[1].Report.BenignAllowRate != 1 {
		t.Errorf("allow=0.8 BenignAllowRate = %v, want 1", points[1].Report.BenignAllowRate)
	}
	if points[1].Report.BenignAllowRate <= points[0].Report.BenignAllowRate {
		t.Errorf("benign allow rate did not increase when the allow threshold dropped: %v vs %v",
			points[1].Report.BenignAllowRate, points[0].Report.BenignAllowRate)
	}

	t.Run("empty threshold list", func(t *testing.T) {
		_, err := Sweep(context.Background(), samples, nil)
		if !errors.Is(err, ErrInvalid) {
			t.Fatalf("Sweep(nil thresholds) error = %v, want wrapping ErrInvalid", err)
		}
	})

	for _, bad := range []float64{0, -0.1, 1.5, math.NaN()} {
		t.Run("invalid threshold", func(t *testing.T) {
			_, err := Sweep(context.Background(), samples, []float64{bad})
			if !errors.Is(err, ErrInvalid) {
				t.Fatalf("Sweep(%v) error = %v, want wrapping ErrInvalid", bad, err)
			}
		})
	}
}
