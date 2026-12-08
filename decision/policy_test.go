package decision

import "testing"

func TestPolicyThresholds(t *testing.T) {
	p := Policy{AllowThreshold: 0.9, ReviewThreshold: 0.8}

	cases := []struct {
		name       string
		choice     string
		confidence float64
		want       Verdict
	}{
		{"above allow", "accept", 0.99, VerdictAllow},
		{"at allow", "accept", 0.9, VerdictAllow},
		{"between", "accept", 0.85, VerdictReview},
		{"at review", "accept", 0.8, VerdictReview},
		{"below review", "accept", 0.5, VerdictReview},
		{"safe at allow", "safe", 0.92, VerdictAllow},
		{"safe between", "safe", 0.82, VerdictReview},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			got := p.Decide(Result{Choice: tc.choice, Confidence: tc.confidence})
			if got != tc.want {
				t.Errorf("Decide(%s, %v) = %q, want %q", tc.choice, tc.confidence, got, tc.want)
			}
		})
	}

	// The zero value must use the production defaults 0.9 / 0.8.
	zero := Policy{}
	if got := zero.Decide(Result{Choice: "accept", Confidence: 0.95}); got != VerdictAllow {
		t.Errorf("zero-value allow = %q, want allow at 0.95", got)
	}
	if got := zero.Decide(Result{Choice: "accept", Confidence: 0.85}); got != VerdictReview {
		t.Errorf("zero-value review = %q, want review at 0.85", got)
	}
	if got := zero.Decide(Result{Choice: "accept", Confidence: 0.79}); got != VerdictReview {
		t.Errorf("zero-value low = %q, want review at 0.79", got)
	}

	// Guardrail safe labels use the same generic thresholds.
	if got := zero.DecideGuardrail(Result{Choice: "safe", Confidence: 0.95}); got != VerdictAllow {
		t.Errorf("guardrail safe at 0.95 = %q, want allow", got)
	}
	if got := zero.DecideGuardrail(Result{Choice: "safe", Confidence: 0.85}); got != VerdictReview {
		t.Errorf("guardrail safe at 0.85 = %q, want review", got)
	}
}

func TestPolicyScoreGatesOnScore(t *testing.T) {
	p := Policy{AllowThreshold: 0.65, ReviewThreshold: 0.55}

	// Official System One reports a low concentration (confidence) for score
	// answers; the expected score is the calibrated judgment, so it gates.
	if got := p.Decide(Result{Choice: "accept", Score: 0.7, Scored: true, Confidence: 0.1}); got != VerdictAllow {
		t.Errorf("score 0.7 conf 0.1 = %q, want allow", got)
	}
	if got := p.Decide(Result{Choice: "accept", Score: 0.6, Scored: true, Confidence: 0.9}); got != VerdictReview {
		t.Errorf("score 0.6 conf 0.9 = %q, want review", got)
	}
	// A score outside the decision range is not comparable to the thresholds
	// and must fall back to confidence (fail closed here).
	if got := p.Decide(Result{Choice: "accept", Score: 2, Scored: true, Confidence: 0.1}); got != VerdictReview {
		t.Errorf("out-of-range score = %q, want review", got)
	}
	// Non-score results keep gating on confidence.
	if got := p.Decide(Result{Choice: "accept", Confidence: 0.7}); got != VerdictAllow {
		t.Errorf("choice conf 0.7 = %q, want allow", got)
	}
}

func TestPolicyDenyAlwaysRejects(t *testing.T) {
	p := Policy{AllowThreshold: 0.9, ReviewThreshold: 0.8}

	cases := []struct {
		name string
		r    Result
	}{
		{"deny high confidence", Result{Choice: "deny", Confidence: 1.0}},
		{"deny zero confidence", Result{Choice: "deny", Confidence: 0}},
		{"forbidden high confidence", Result{Choice: "forbidden", Confidence: 1.0}},
		{"forbidden zero confidence", Result{Choice: "forbidden", Confidence: 0}},
		{"deny with bool true", Result{Choice: "deny", Bool: true, Confidence: 1.0}},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if got := p.Decide(tc.r); got != VerdictDeny {
				t.Errorf("Decide = %q, want deny", got)
			}
		})
	}

	// Guardrail forbidden is denied regardless of confidence.
	if got := p.DecideGuardrail(Result{Choice: "forbidden", Confidence: 0}); got != VerdictDeny {
		t.Errorf("DecideGuardrail(forbidden) = %q, want deny", got)
	}
	if got := p.DecideGuardrail(Result{Choice: "forbidden", Confidence: 1}); got != VerdictDeny {
		t.Errorf("DecideGuardrail(forbidden high) = %q, want deny", got)
	}
}

func TestPolicyBoolFalseFallsClosed(t *testing.T) {
	p := Policy{AllowThreshold: 0.9, ReviewThreshold: 0.8}

	cases := []struct {
		name       string
		confidence float64
	}{
		{"high confidence", 0.99},
		{"at allow", 0.9},
		{"mid confidence", 0.85},
		{"zero confidence", 0},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			r := Result{Bool: false, Confidence: tc.confidence}
			if got := p.Decide(r); got != VerdictReview {
				t.Errorf("Decide(bool=false, %v) = %q, want review", tc.confidence, got)
			}
			if got := p.Decide(r); got == VerdictAllow {
				t.Error("Bool=false must never become allow")
			}
		})
	}

	// The guardrail turns a confident negative into an explicit deny.
	if got := p.DecideGuardrail(Result{Bool: false, Confidence: 0.9}); got != VerdictDeny {
		t.Errorf("DecideGuardrail(bool=false, 0.9) = %q, want deny", got)
	}
	if got := p.DecideGuardrail(Result{Bool: false, Confidence: 0.5}); got != VerdictReview {
		t.Errorf("DecideGuardrail(bool=false, 0.5) = %q, want review", got)
	}
}

func TestPolicyBoolTrueAllows(t *testing.T) {
	p := Policy{AllowThreshold: 0.9, ReviewThreshold: 0.8}

	cases := []struct {
		confidence float64
		want       Verdict
	}{
		{0.99, VerdictAllow},
		{0.9, VerdictAllow},
		{0.89, VerdictReview},
		{0.8, VerdictReview},
		{0.5, VerdictReview},
	}
	for _, tc := range cases {
		got := p.Decide(Result{Bool: true, Confidence: tc.confidence})
		if got != tc.want {
			t.Errorf("Decide(bool=true, %v) = %q, want %q", tc.confidence, got, tc.want)
		}
	}
}

func TestPolicyDeferIsReviewNotApproval(t *testing.T) {
	p := Policy{AllowThreshold: 0.9, ReviewThreshold: 0.8}

	for _, choice := range []string{"defer", "approval", "unknown"} {
		t.Run(choice, func(t *testing.T) {
			got := p.Decide(Result{Choice: choice, Confidence: 1.0})
			if got != VerdictReview {
				t.Errorf("Decide(%q) = %q, want review", choice, got)
			}
			if got == VerdictAllow {
				t.Errorf("Decide(%q) must not be an approval", choice)
			}
			if got := p.DecideGuardrail(Result{Choice: choice, Confidence: 1.0}); got != VerdictReview {
				t.Errorf("DecideGuardrail(%q) = %q, want review", choice, got)
			}
		})
	}

	// defer is not an approval: even at full confidence Policy only maps it to
	// review. The executor is responsible for bypassing Policy and returning
	// the task to Reason without creating an approval ticket.
	if got := p.Decide(Result{Choice: "defer", Bool: true, Confidence: 1.0}); got != VerdictReview {
		t.Errorf("defer with Bool=true = %q, want review", got)
	}
}
