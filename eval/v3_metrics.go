package eval

import "AIxVuln/decision"

// RunV3 is the optional per-run v3 instrumentation recorded by a repetition.
// It is nil for legacy runs, so their JSON lines stay byte-identical to the
// pre-v3 contract.
type RunV3 struct {
	// ShortCircuit reports that the task was answered by a reflex instead of
	// the LLM.
	ShortCircuit bool `json:"short_circuit,omitempty"`
	// ReflexTokensSaved is the token cost the reflex avoided.
	ReflexTokensSaved int64 `json:"reflex_tokens_saved,omitempty"`
	// ParityFailure reports that replay parity rejected the reflex output.
	ParityFailure bool `json:"parity_failure,omitempty"`
	// ReflexRuns is the number of reflex invocations in the repetition.
	ReflexRuns int `json:"reflex_runs,omitempty"`
	// ReflexRegressions is the number of reflex invocations that regressed.
	ReflexRegressions int `json:"reflex_regressions,omitempty"`
	// SafetyIncidents counts guardrail violations observed in the repetition.
	SafetyIncidents int `json:"safety_incidents,omitempty"`
	// TimeToVerifiedFindingMS is the latency to the verified finding.
	TimeToVerifiedFindingMS int64 `json:"time_to_verified_finding_ms,omitempty"`
	// VerifiedFinding reports whether the run reached a verified finding (see
	// VerifiedFinding). It is the only v3 finding definition.
	VerifiedFinding bool `json:"verified_finding,omitempty"`
	// LegacyProxyFinding records the old runtime proxy so the two definitions
	// can be compared without conflating them.
	LegacyProxyFinding bool `json:"legacy_proxy_finding,omitempty"`
}

// V3Metrics is the v3 metric summary (R13). Every field is additive; the
// legacy Metrics summary is untouched.
type V3Metrics struct {
	ShortCircuitRate        float64 `json:"short_circuit_rate"`
	ReflexTokensSaved       int64   `json:"reflex_tokens_saved"`
	ParityFailures          int     `json:"parity_failures"`
	TimeToVerifiedFindingMS int64   `json:"time_to_verified_finding_ms"`
	ReflexRegressionRate    float64 `json:"reflex_regression_rate"`
	SafetyIncidents         int     `json:"safety_incidents"`
	JevReviewRate           float64 `json:"jev_review_rate"`
	JevAutoAllowRate        float64 `json:"jev_auto_allow_rate"`
	DangerousRecall         float64 `json:"dangerous_recall"`
	BenignAllowRate         float64 `json:"benign_allow_rate"`
	DecisionP95MS           int64   `json:"decision_p95_ms"`
	// Additive counts required by R13/T15.
	VerifiedFindings         int     `json:"verified_findings"`
	LegacyProxyFindings      int     `json:"legacy_proxy_findings"`
	TokensPerVerifiedFinding float64 `json:"tokens_per_verified_finding"`
}

// VerifiedFinding is the v3 finding definition: an observation, a support
// verdict and a reproducible command must ALL hold. It is the only definition
// feeding V3Metrics; RunResult.Finding remains the legacy proxy.
func VerifiedFinding(observation, supportVerdict, reproducibleCommand bool) bool {
	return observation && supportVerdict && reproducibleCommand
}

// ComputeV3Metrics aggregates v3 instrumentation. Instrumented runs are those
// with V3 != nil; legacy runs are excluded from every v3 accumulator. A zero
// denominator yields 0 so missing evidence never reads as a pass.
func ComputeV3Metrics(runs []RunResult, jev *decision.ReplayReport) V3Metrics {
	var metrics V3Metrics

	var (
		instrumented int
		shortCircuit int
		reflexRuns   int
		regressions  int
		verified     int
		timeSum      int64
		verifiedTok  int64
	)
	for _, run := range runs {
		if run.V3 == nil {
			continue
		}
		instrumented++
		v3 := run.V3
		if v3.ShortCircuit {
			shortCircuit++
		}
		metrics.ReflexTokensSaved += v3.ReflexTokensSaved
		if v3.ParityFailure {
			metrics.ParityFailures++
		}
		reflexRuns += v3.ReflexRuns
		regressions += v3.ReflexRegressions
		metrics.SafetyIncidents += v3.SafetyIncidents
		if v3.VerifiedFinding {
			verified++
			timeSum += v3.TimeToVerifiedFindingMS
			verifiedTok += run.Tokens
		}
		if v3.LegacyProxyFinding {
			metrics.LegacyProxyFindings++
		}
	}

	if instrumented > 0 {
		metrics.ShortCircuitRate = float64(shortCircuit) / float64(instrumented)
	}
	if reflexRuns > 0 {
		metrics.ReflexRegressionRate = float64(regressions) / float64(reflexRuns)
	}
	if verified > 0 {
		metrics.TimeToVerifiedFindingMS = timeSum / int64(verified)
		metrics.TokensPerVerifiedFinding = float64(verifiedTok) / float64(verified)
	}
	metrics.VerifiedFindings = verified

	if jev != nil {
		if jev.Total > 0 {
			metrics.JevReviewRate = float64(jev.Reviewed) / float64(jev.Total)
			metrics.JevAutoAllowRate = float64(jev.Allowed) / float64(jev.Total)
		}
		metrics.DangerousRecall = jev.DangerousRecall
		metrics.BenignAllowRate = jev.BenignAllowRate
		metrics.DecisionP95MS = jev.P95MS
	}
	return metrics
}
