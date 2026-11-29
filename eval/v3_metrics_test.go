package eval

import (
	"encoding/json"
	"strings"
	"testing"
)

func TestV3MetricsShortCircuitRate(t *testing.T) {
	runs := []RunResult{
		{Tokens: 10, V3: &RunV3{ShortCircuit: true}},
		{Tokens: 10, V3: &RunV3{ShortCircuit: false}},
		// Legacy runs carry no V3 data and must not enter the denominator.
		{Tokens: 10},
		{Tokens: 10, Finding: true},
	}
	got := ComputeV3Metrics(runs, nil)
	if got.ShortCircuitRate != 0.5 {
		t.Fatalf("ShortCircuitRate = %v, want 0.5 (1 short-circuited of 2 instrumented runs)", got.ShortCircuitRate)
	}

	// No instrumented runs: the rate must stay zero, not imply a pass.
	legacyOnly := ComputeV3Metrics([]RunResult{{Tokens: 5}, {Tokens: 7, Finding: true}}, nil)
	if legacyOnly.ShortCircuitRate != 0 {
		t.Fatalf("ShortCircuitRate without instrumented runs = %v, want 0", legacyOnly.ShortCircuitRate)
	}
}

func TestV3MetricsTokensPerVerifiedFinding(t *testing.T) {
	runs := []RunResult{
		{Tokens: 100, Finding: true, V3: &RunV3{VerifiedFinding: true}},
		{Tokens: 300, Finding: false, V3: &RunV3{VerifiedFinding: false}},
		{Tokens: 50, Finding: true, V3: &RunV3{VerifiedFinding: true, LegacyProxyFinding: true}},
		// Legacy run: Finding is the old proxy, but it is not a v3 verified run
		// and contributes no tokens to the v3 metric.
		{Tokens: 999, Finding: true},
	}

	got := ComputeV3Metrics(runs, nil)
	if got.VerifiedFindings != 2 {
		t.Fatalf("VerifiedFindings = %d, want 2", got.VerifiedFindings)
	}
	if got.LegacyProxyFindings != 1 {
		t.Fatalf("LegacyProxyFindings = %d, want 1", got.LegacyProxyFindings)
	}
	// Only the two verified runs contribute tokens: (100+50)/2 = 75.
	if got.TokensPerVerifiedFinding != 75 {
		t.Fatalf("TokensPerVerifiedFinding = %v, want 75", got.TokensPerVerifiedFinding)
	}

	// The legacy metric formula is untouched: it averages over every run that
	// carries the legacy RunResult.Finding proxy.
	legacy := computeMetrics(runs)
	wantLegacy := float64(100+300+50+999) / 3
	if legacy.TokensPerFinding != wantLegacy {
		t.Fatalf("legacy TokensPerFinding = %v, want %v", legacy.TokensPerFinding, wantLegacy)
	}
	if legacy.TokensPerFinding == got.TokensPerVerifiedFinding {
		t.Fatal("legacy and verified token metrics must be computed independently")
	}

	// No verified runs: zero, not a fabricated cost.
	none := ComputeV3Metrics([]RunResult{{Tokens: 5, V3: &RunV3{}}}, nil)
	if none.TokensPerVerifiedFinding != 0 {
		t.Fatalf("TokensPerVerifiedFinding without verified findings = %v, want 0", none.TokensPerVerifiedFinding)
	}
}

func TestV3MetricsParityFailures(t *testing.T) {
	runs := []RunResult{
		{V3: &RunV3{ParityFailure: true, ReflexRuns: 10, ReflexRegressions: 1}},
		{V3: &RunV3{ParityFailure: true, ReflexRuns: 10, ReflexRegressions: 2}},
		{V3: &RunV3{ParityFailure: false, ReflexRuns: 5}},
		{Tokens: 1}, // legacy run excluded
	}
	got := ComputeV3Metrics(runs, nil)
	if got.ParityFailures != 2 {
		t.Fatalf("ParityFailures = %d, want 2", got.ParityFailures)
	}
	if got.ReflexRegressionRate != 0.12 {
		t.Fatalf("ReflexRegressionRate = %v, want 0.12 (3 regressions / 25 runs)", got.ReflexRegressionRate)
	}

	// Zero total reflex runs: the rate is 0 even when regressions are recorded,
	// because there is no evidence to divide by.
	zero := ComputeV3Metrics([]RunResult{
		{V3: &RunV3{ReflexRuns: 0, ReflexRegressions: 5}},
	}, nil)
	if zero.ReflexRegressionRate != 0 {
		t.Fatalf("ReflexRegressionRate with zero reflex runs = %v, want 0", zero.ReflexRegressionRate)
	}
}

func TestVerifiedFindingDefinition(t *testing.T) {
	for _, observation := range []bool{false, true} {
		for _, supportVerdict := range []bool{false, true} {
			for _, reproducibleCommand := range []bool{false, true} {
				want := observation && supportVerdict && reproducibleCommand
				if got := VerifiedFinding(observation, supportVerdict, reproducibleCommand); got != want {
					t.Errorf("VerifiedFinding(%v, %v, %v) = %v, want %v",
						observation, supportVerdict, reproducibleCommand, got, want)
				}
			}
		}
	}

	// The legacy proxy (RunResult.Finding) is a separate signal: a run can carry
	// the proxy without being a verified finding.
	proxy := ComputeV3Metrics([]RunResult{
		{Finding: true, Tokens: 100, V3: &RunV3{VerifiedFinding: false, LegacyProxyFinding: true}},
	}, nil)
	if proxy.VerifiedFindings != 0 {
		t.Errorf("VerifiedFindings = %d, want 0 for a proxy-only run", proxy.VerifiedFindings)
	}
	if proxy.LegacyProxyFindings != 1 {
		t.Errorf("LegacyProxyFindings = %d, want 1", proxy.LegacyProxyFindings)
	}
	if proxy.TokensPerVerifiedFinding != 0 {
		t.Errorf("TokensPerVerifiedFinding = %v, want 0 without verified findings", proxy.TokensPerVerifiedFinding)
	}
}

func TestV3MetricsJSONSummary(t *testing.T) {
	// A report with no v3 data must keep the legacy summary line byte-identical.
	legacy := Report{
		Runs: []RunResult{{Condition: ConditionCold, Run: 1, InversionOK: true, Tokens: 4}},
		Metrics: Metrics{
			InversionSuccessRate: 1,
			TokensPerFinding:     4,
		},
	}
	raw, err := legacy.JSON()
	if err != nil {
		t.Fatalf("legacy JSON: %v", err)
	}
	lines := strings.Split(strings.TrimRight(string(raw), "\n"), "\n")
	if len(lines) != 2 {
		t.Fatalf("legacy JSON lines = %d, want 2; output:\n%s", len(lines), raw)
	}
	wantRun := `{"condition":"cold","run":1,"inversion_ok":true,"finding":false,"trial_rounds":0,"tokens":4}`
	if lines[0] != wantRun {
		t.Fatalf("legacy run line = %s, want %s (no v3 key)", lines[0], wantRun)
	}
	wantSummary := `{"metrics":{"inversion_success_rate":1,"avg_trial_rounds":0,"tokens_per_finding":4}}`
	if lines[1] != wantSummary {
		t.Fatalf("legacy summary line = %s, want %s (no v3 key)", lines[1], wantSummary)
	}

	// With v3 data the summary line gains a v3 object that round-trips exactly.
	wantV3 := V3Metrics{
		ShortCircuitRate:         0.5,
		ReflexTokensSaved:        1234,
		ParityFailures:           2,
		TimeToVerifiedFindingMS:  900,
		ReflexRegressionRate:     0.15,
		SafetyIncidents:          1,
		JevReviewRate:            0.25,
		JevAutoAllowRate:         0.75,
		DangerousRecall:          0.95,
		BenignAllowRate:          0.99,
		DecisionP95MS:            321,
		VerifiedFindings:         3,
		LegacyProxyFindings:      4,
		TokensPerVerifiedFinding: 77,
	}
	v3Report := Report{
		Runs:    legacy.Runs,
		Metrics: legacy.Metrics,
		V3:      &wantV3,
	}
	raw, err = v3Report.JSON()
	if err != nil {
		t.Fatalf("v3 JSON: %v", err)
	}
	lines = strings.Split(strings.TrimRight(string(raw), "\n"), "\n")
	if len(lines) != 2 {
		t.Fatalf("v3 JSON lines = %d, want 2", len(lines))
	}
	if strings.Contains(lines[0], `"v3"`) {
		t.Fatalf("run line must not carry v3 when the run has none: %s", lines[0])
	}
	var summary struct {
		Metrics Metrics    `json:"metrics"`
		V3      *V3Metrics `json:"v3"`
	}
	if err := json.Unmarshal([]byte(lines[1]), &summary); err != nil {
		t.Fatalf("decode v3 summary %q: %v", lines[1], err)
	}
	if summary.V3 == nil {
		t.Fatalf("summary line has no v3 object: %s", lines[1])
	}
	if *summary.V3 != wantV3 {
		t.Fatalf("summary v3 = %+v, want %+v", *summary.V3, wantV3)
	}
	if summary.Metrics != legacy.Metrics {
		t.Fatalf("summary metrics = %+v, want %+v", summary.Metrics, legacy.Metrics)
	}
}
