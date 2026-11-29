// Package reflexopt samples active reflexes and asks a bypass model to rewrite
// them, then promotes a rewrite only when an A/B replay judge shows it wins.
//
// The optimizer is deliberately conservative: sampling is deterministic (every
// Nth recorded run), the sampled reflex must still be active, the rewrite must
// pass the same static screen as a generated reflex, and a candidate replaces
// the current version only when the judge reports a strict, mismatch-free win.
// Every completion is billed to the caller's token ledger, including rejected
// responses.
package reflexopt

import (
	"context"
	"encoding/json"
	"fmt"
	"math"
	"strings"
	"time"

	"AIxVuln/prompts"
	"AIxVuln/reflex"
)

const (
	// defaultSamplePeriod is the sampling period used when SampleRate is zero.
	defaultSamplePeriod = 10
	// sampleRateMax is the only rate that yields a period of one.
	sampleRateMax = 1.0
	// defaultOptimizeTimeout bounds the single bypass completion.
	defaultOptimizeTimeout = 60 * time.Second
	// optimizeExampleLimit is the number of most recent run samples rendered
	// into the prompt.
	optimizeExampleLimit = 10
	// optimizeErrorRunes caps one run's error text in an example line.
	optimizeErrorRunes = 200
)

// ABResult is the outcome of an A/B replay comparison between the current
// reflex source and a candidate rewrite.
type ABResult struct {
	// Winner is "candidate" or "current".
	Winner string
	// CurrentMatched and CurrentMismatched count the current source's replay
	// parity over the same claims.
	CurrentMatched, CurrentMismatched int
	// CandidateMatched and CandidateMismatched count the candidate's replay
	// parity.
	CandidateMatched, CandidateMismatched int
	// Reason explains the decision in human-readable form.
	Reason string
}

// JudgeFunc compares the current and candidate sources over samples. It must be
// supplied by the caller; the optimizer never executes reflex source itself.
type JudgeFunc func(ctx context.Context, currentSource, candidateSource string, samples []reflex.Run) (ABResult, error)

// Optimizer samples an active reflex and asks a bypass model for an improved
// program, promoting it only on a clean A/B win.
type Optimizer struct {
	// SampleRate is the fraction of runs that trigger an attempt. Zero means
	// the default 1/10. It must be in (0, 1] when set.
	SampleRate float64
	// Complete performs the single bypass completion. It is required whenever
	// an attempt is made.
	Complete func(ctx context.Context, prompt string) (string, error)
	// Judge is the A/B comparison hook. It is required whenever an attempt is
	// made.
	Judge JudgeFunc
	// Store is the optional reflex catalog. When set, a winning candidate is
	// promoted there.
	Store *reflex.Store
	// Spend records received-completion token cost. It is nil-safe and called
	// once per completion that returned a response, including a response that is
	// later rejected; it is not called when Complete fails before producing one.
	Spend func(ctx context.Context, tokens int64)
	// Timeout bounds the bypass completion. Zero means 60s.
	Timeout time.Duration
}

// MaybeOptimize returns a winning candidate rewrite, or (nil, nil) when the
// sample gate says this run is not eligible or the A/B judge did not report a
// clean win. Every completion that returns a response is charged through Spend.
//
// It returns an error only when an attempt was made but was unusable
// (configuration, completion, parsing, static screen or promotion failure), or
// when SampleRate is out of range.
func (o *Optimizer) MaybeOptimize(ctx context.Context, r reflex.Reflex, samples []reflex.Run) (*reflex.Candidate, error) {
	if o == nil {
		return nil, fmt.Errorf("reflexopt: optimizer is nil")
	}
	period, err := samplePeriod(o.SampleRate)
	if err != nil {
		return nil, err
	}
	if len(samples) < period || len(samples)%period != 0 {
		return nil, nil
	}
	if r.Status != "active" || strings.TrimSpace(r.Source) == "" || strings.TrimSpace(r.Signature) == "" {
		return nil, nil
	}
	if o.Complete == nil {
		return nil, fmt.Errorf("reflexopt: completion function is required")
	}
	if o.Judge == nil {
		return nil, fmt.Errorf("reflexopt: A/B judge is required")
	}
	if ctx == nil {
		ctx = context.Background()
	}

	prompt := prompts.ReflexOptimizePrompt(r.Name, r.Signature, r.Source, formatOptimizeExamples(samples))

	timeout := o.Timeout
	if timeout <= 0 {
		timeout = defaultOptimizeTimeout
	}
	callCtx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()
	response, completeErr := o.Complete(callCtx, prompt)
	if completeErr != nil {
		// A failure that never produced a response consumed no billable output;
		// charging it would inflate the token ledger V3-R12 requires to be exact.
		return nil, fmt.Errorf("reflexopt: complete: %w", completeErr)
	}

	// Bill every received completion, including one that later fails parsing or
	// the static screen: those tokens were actually produced and consumed.
	tokens := int64((len(prompt) + len(response) + 3) / 4)
	if o.Spend != nil {
		o.Spend(ctx, tokens)
	}

	source, err := parseOptimizedSource(response)
	if err != nil {
		return nil, err
	}
	candidate := &reflex.Candidate{
		Name:       r.Name,
		Source:     source,
		ArgsSchema: r.ArgsSchema,
		Signature:  r.Signature,
		Tokens:     int(tokens),
	}

	result, err := o.Judge(ctx, r.Source, source, samples)
	if err != nil {
		return nil, fmt.Errorf("reflexopt: judge: %w", err)
	}
	if result.Winner != "candidate" || result.CandidateMismatched != 0 || result.CandidateMatched <= 0 {
		// A losing or non-promotable candidate leaves the current version in
		// place. The judge's counters are taken at face value; these two gates
		// only prevent an impossible promotion.
		return nil, nil
	}

	if o.Store != nil {
		if _, err := o.Store.Promote(ctx, *candidate, reflex.Parity{
			Matched:    result.CandidateMatched,
			Mismatched: result.CandidateMismatched,
		}); err != nil {
			return nil, fmt.Errorf("reflexopt: promote: %w", err)
		}
	}
	return candidate, nil
}

// samplePeriod converts SampleRate into a deterministic attempt period. Zero
// selects the default period; values outside [0, 1] are rejected.
func samplePeriod(rate float64) (int, error) {
	// The negated comparison also rejects NaN.
	if !(rate >= 0 && rate <= sampleRateMax) {
		return 0, fmt.Errorf("reflexopt: sample rate %v is outside [0, 1]", rate)
	}
	if rate == 0 {
		return defaultSamplePeriod, nil
	}
	ratio := 1 / rate
	maxPeriod := int(^uint(0) >> 1)
	// A tiny positive rate can produce +Inf or a ratio beyond int range. Such a
	// rate means "practically never", so return the largest safe period rather
	// than an implementation-defined conversion result.
	if math.IsInf(ratio, 1) || ratio >= float64(maxPeriod) {
		return maxPeriod, nil
	}
	period := int(math.Round(ratio))
	if period < 1 {
		period = 1
	}
	return period, nil
}

// formatOptimizeExamples renders at most the last optimizeExampleLimit samples,
// preserving input order, one line per run.
func formatOptimizeExamples(samples []reflex.Run) string {
	if len(samples) > optimizeExampleLimit {
		samples = samples[len(samples)-optimizeExampleLimit:]
	}
	lines := make([]string, 0, len(samples))
	for _, run := range samples {
		parity := strings.TrimSpace(run.Parity)
		if parity == "" {
			parity = "-"
		}
		lines = append(lines, fmt.Sprintf(
			"run=%s success=%t tokens_saved=%d parity=%s error=%s",
			strings.TrimSpace(run.ID), run.Success, run.TokensSaved, parity, oneLineError(run.Error),
		))
	}
	return strings.Join(lines, "\n")
}

// oneLineError collapses an error to a single truncated line, or "-" when
// blank.
func oneLineError(err string) string {
	flat := strings.Join(strings.Fields(err), " ")
	if flat == "" {
		return "-"
	}
	runes := []rune(flat)
	if len(runes) > optimizeErrorRunes {
		return string(runes[:optimizeErrorRunes])
	}
	return flat
}

// optimizeWire mirrors the JSON object the bypass model is asked to return.
type optimizeWire struct {
	Source string `json:"source"`
	Reason string `json:"reason"`
}

// parseOptimizedSource extracts and screens the source from one completion
// response. It tolerates markdown fences and surrounding prose by taking the
// first balanced JSON object. It never executes the source.
func parseOptimizedSource(raw string) (string, error) {
	body, err := extractJSONObject(raw)
	if err != nil {
		return "", err
	}
	var wire optimizeWire
	if err := json.Unmarshal([]byte(body), &wire); err != nil {
		return "", fmt.Errorf("reflexopt: decode optimization: %v", err)
	}
	source := strings.TrimSpace(wire.Source)
	if source == "" {
		return "", fmt.Errorf("reflexopt: optimization source is required")
	}
	if err := reflex.StaticCheck(source); err != nil {
		return "", fmt.Errorf("reflexopt: optimized source static check: %w", err)
	}
	if !strings.Contains(source, "function run(") {
		return "", fmt.Errorf("reflexopt: optimized source is missing the function run entry")
	}
	if !strings.Contains(source, "finish(") && !strings.Contains(source, "stop(") {
		return "", fmt.Errorf("reflexopt: optimized source must finish or stop")
	}
	return source, nil
}

// extractJSONObject returns the first balanced {...} object in raw. Braces
// inside JSON strings and escapes are ignored, so a JavaScript source value
// containing object literals cannot truncate the body.
func extractJSONObject(raw string) (string, error) {
	s := strings.TrimSpace(raw)
	start := strings.IndexByte(s, '{')
	if start < 0 {
		return "", fmt.Errorf("reflexopt: completion response has no JSON object")
	}
	depth := 0
	inString := false
	escaped := false
	for i := start; i < len(s); i++ {
		c := s[i]
		if inString {
			switch {
			case escaped:
				escaped = false
			case c == '\\':
				escaped = true
			case c == '"':
				inString = false
			}
			continue
		}
		switch c {
		case '"':
			inString = true
		case '{':
			depth++
		case '}':
			depth--
			if depth == 0 {
				return s[start : i+1], nil
			}
		}
	}
	return "", fmt.Errorf("reflexopt: completion response has an unterminated JSON object")
}
