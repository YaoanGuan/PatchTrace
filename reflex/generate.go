package reflex

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"regexp"
	"sort"
	"strings"
	"sync"
	"time"

	"AIxVuln/decision"
	"AIxVuln/evidence"
	"AIxVuln/prompts"
)

const (
	// defaultGenerateRuns is the number of parallel completions used when
	// Generator.Runs is zero.
	defaultGenerateRuns = 5
	// defaultGenerateTimeout bounds each parallel completion when
	// Generator.Timeout is zero.
	defaultGenerateTimeout = 60 * time.Second
	// generateExampleRunes caps the de-identified example injected into the
	// prompt.
	generateExampleRunes = 2000
)

// Candidate is one generated reflex program that passed the static contract
// screen. It is not yet replayed or persisted; T9/T16 own that.
// generateSlotKey carries the zero-based completion slot to Complete. It is an
// unexported key, so only code in this package (notably tests) can observe it;
// external callers of Generator.Complete see an unchanged context. The seam
// exists so a fake completion can return slot-keyed responses and prove the
// generator chooses by slot rather than by completion arrival order.
type generateSlotKey struct{}

// completionSlot reports the slot MaybeGenerate attached to ctx, if any.
func completionSlot(ctx context.Context) (int, bool) {
	slot, ok := ctx.Value(generateSlotKey{}).(int)
	return slot, ok
}

type Candidate struct {
	Name       string
	Source     string
	ArgsSchema string
	Signature  string
	// Claims are the IDs of the eligible claims that triggered generation, in
	// input order with duplicates removed.
	Claims []string
	// Tokens is an approximate token count (len(response)/4) summed over every
	// completion response received, including rejected ones. Callers can
	// attribute generation cost to the claim or reflex budget.
	Tokens int
}

// Generator turns repeated successful claims into a reflex candidate. The zero
// value is unusable: Threshold must be set (ownership of the
// misc.reflex_generate_threshold config value lives in the caller).
type Generator struct {
	// Threshold is the minimum number of eligible claims required before a
	// generation run is attempted. It must be > 0.
	Threshold int
	// Runs is the number of parallel completions. Zero means
	// defaultGenerateRuns (5).
	Runs int
	// Timeout bounds each individual completion. Zero means 60s.
	Timeout time.Duration
	// Complete performs one LLM completion for the generation prompt. It must
	// be set whenever generation is actually attempted.
	Complete func(ctx context.Context, prompt string) (string, error)
}

// MaybeGenerate evaluates whether the claims carry enough successful support
// for signature sig and, if so, asks for several reflex candidates in
// parallel. It returns (nil, nil) when the eligible claim count is below
// Threshold, and (nil, err) when generation was attempted but no response
// produced a usable candidate.
func (g *Generator) MaybeGenerate(ctx context.Context, sig string, claims []decision.Record) (*Candidate, error) {
	if g == nil {
		return nil, fmt.Errorf("%w: generator is nil", ErrInvalid)
	}
	if g.Threshold <= 0 {
		return nil, fmt.Errorf("%w: generation threshold must be greater than zero", ErrInvalid)
	}
	if strings.TrimSpace(sig) == "" {
		return nil, fmt.Errorf("%w: signature is required", ErrInvalid)
	}

	eligible := eligibleRecords(claims)
	// Threshold counts unique claim IDs, not history rows: a claim re-judged
	// several times is still one confirmed example (I7).
	unique := eligibleClaimIDs(eligible)
	if len(unique) < g.Threshold {
		return nil, nil
	}
	if g.Complete == nil {
		return nil, fmt.Errorf("%w: completion function is required", ErrInvalid)
	}
	if ctx == nil {
		ctx = context.Background()
	}

	runs := g.Runs
	if runs <= 0 {
		runs = defaultGenerateRuns
	}
	timeout := g.Timeout
	if timeout <= 0 {
		timeout = defaultGenerateTimeout
	}
	prompt := prompts.ReflexGeneratePrompt(sig, exampleFor(eligible[0]))

	type completion struct {
		index    int
		response string
		err      error
	}
	results := make([]completion, 0, runs)
	var mu sync.Mutex
	var wg sync.WaitGroup
	for i := 0; i < runs; i++ {
		wg.Add(1)
		go func(i int) {
			defer wg.Done()
			callCtx, cancel := context.WithTimeout(ctx, timeout)
			defer cancel()
			callCtx = context.WithValue(callCtx, generateSlotKey{}, i)
			resp, err := g.Complete(callCtx, prompt)
			mu.Lock()
			results = append(results, completion{index: i, response: resp, err: err})
			mu.Unlock()
		}(i)
	}
	wg.Wait()

	// Completion order is not deterministic, so sort by call index and make
	// every downstream choice (token accounting, winner, dedupe) index-ordered.
	sort.Slice(results, func(i, j int) bool { return results[i].index < results[j].index })

	tokens := 0
	for _, r := range results {
		// Count every response the model produced, even one that is later
		// rejected as unparseable or unsafe.
		if len(r.response) > 0 {
			tokens += len(r.response) / 4
		}
	}

	var (
		winner     *Candidate
		seenSource = make(map[string]struct{}, len(results))
		reasons    []error
	)
	for _, r := range results {
		if r.err != nil {
			reasons = append(reasons, r.err)
			continue
		}
		cand, err := parseCandidate(r.response)
		if err != nil {
			reasons = append(reasons, err)
			continue
		}
		key := strings.TrimSpace(cand.Source)
		cand.Source = key
		if _, dup := seenSource[key]; dup {
			// Identical normalized sources collapse into the first winner.
			// Every completion sees the same claim list, so merging claim IDs is
			// a no-op beyond the dedupe performed below.
			continue
		}
		seenSource[key] = struct{}{}
		if winner == nil {
			winner = cand
		}
	}

	if winner == nil {
		if len(reasons) == 0 {
			return nil, fmt.Errorf("%w: no usable reflex candidate from %d completions", ErrInvalid, runs)
		}
		return nil, fmt.Errorf("%w: no usable reflex candidate from %d completions: %w",
			ErrInvalid, runs, errors.Join(reasons...))
	}

	winner.Signature = sig
	winner.Claims = eligibleClaimIDs(eligible)
	winner.Tokens = tokens
	return winner, nil
}

// eligibleRecords keeps claims whose outcome is neither "failed" nor "error"
// (case-insensitive, trimmed). A blank outcome is eligible: early stores only
// recorded "ok" and "plan", and absence of evidence is not a failure.
func eligibleRecords(claims []decision.Record) []decision.Record {
	out := make([]decision.Record, 0, len(claims))
	for _, r := range claims {
		switch strings.ToLower(strings.TrimSpace(r.Meta.Outcome)) {
		case "failed", "error":
			continue
		default:
			out = append(out, r)
		}
	}
	return out
}

// eligibleClaimIDs returns the claim IDs of eligible records in input order
// with duplicates and blanks removed.
func eligibleClaimIDs(records []decision.Record) []string {
	out := make([]string, 0, len(records))
	seen := make(map[string]struct{}, len(records))
	for _, r := range records {
		id := r.Claim.ID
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

// exampleFor builds the de-identified {{EXAMPLE}} block from the first eligible
// claim. Options are deliberately excluded: they can carry target values,
// whereas Content is free text (redacted here) and Features are structural.
// Args shows the invocation shape the generated program will receive; it is
// redacted before inclusion (I2).
func exampleFor(record decision.Record) string {
	content, _ := evidence.Redact(record.Claim.Content)
	features := []byte("{}")
	if len(record.Claim.Features) > 0 {
		if data, err := json.Marshal(record.Claim.Features); err == nil {
			features = data
		}
	}
	args := []byte("{}")
	if len(record.Claim.Args) > 0 {
		if data, err := json.Marshal(record.Claim.Args); err == nil {
			if redacted, _ := evidence.Redact(string(data)); redacted != "" {
				args = []byte(redacted)
			}
		}
	}
	example := "content: " + content + "\nfeatures: " + string(features) + "\nargs: " + string(args)
	return truncateRunes(example, generateExampleRunes)
}

// truncateRunes caps s to limit runes without splitting a multibyte character.
func truncateRunes(s string, limit int) string {
	if limit <= 0 {
		return ""
	}
	runes := []rune(s)
	if len(runes) <= limit {
		return s
	}
	return string(runes[:limit])
}

// candidateWire mirrors the JSON object the model is asked to return.
type candidateWire struct {
	Name       string          `json:"name"`
	Source     string          `json:"source"`
	ArgsSchema json.RawMessage `json:"args_schema"`
}

// parseCandidate validates one completion response. It accepts a raw JSON object
// or a single ```json fenced block, and rejects anything that fails the static
// screen or the run-entry / terminator contract. It never executes the source.
func parseCandidate(raw string) (*Candidate, error) {
	body, err := extractCandidateJSON(raw)
	if err != nil {
		return nil, err
	}
	var wire candidateWire
	if err := json.Unmarshal([]byte(body), &wire); err != nil {
		return nil, fmt.Errorf("%w: decode candidate: %v", ErrInvalid, err)
	}

	name := strings.TrimSpace(wire.Name)
	if name == "" {
		return nil, fmt.Errorf("%w: candidate name is required", ErrInvalid)
	}
	source := strings.TrimSpace(wire.Source)
	if source == "" {
		return nil, fmt.Errorf("%w: candidate %q has empty source", ErrInvalid, name)
	}
	if err := StaticCheck(source); err != nil {
		return nil, fmt.Errorf("reflex: candidate %q static check: %w", name, err)
	}
	if !strings.Contains(source, "function run(") {
		return nil, fmt.Errorf("%w: candidate %q is missing the function run entry", ErrInvalid, name)
	}
	if !hasTerminator(source) {
		return nil, fmt.Errorf("%w: candidate %q must finish, stop or defer", ErrInvalid, name)
	}
	schema, err := normalizeArgsSchema(wire.ArgsSchema)
	if err != nil {
		return nil, fmt.Errorf("reflex: candidate %q: %w", name, err)
	}
	return &Candidate{Name: name, Source: source, ArgsSchema: schema}, nil
}

// extractCandidateJSON returns the JSON body from a raw object or a ```json
// fenced block. Surrounding whitespace is ignored; leading prose is not
// accepted so a model cannot smuggle extra instructions past the parser.
func extractCandidateJSON(raw string) (string, error) {
	s := strings.TrimSpace(raw)
	if s == "" {
		return "", fmt.Errorf("%w: empty completion response", ErrInvalid)
	}
	if idx := strings.Index(s, "```json"); idx >= 0 {
		rest := s[idx+len("```json"):]
		end := strings.Index(rest, "```")
		if end < 0 {
			return "", fmt.Errorf("%w: unterminated json fence", ErrInvalid)
		}
		s = strings.TrimSpace(rest[:end])
	} else if strings.HasPrefix(s, "```") {
		rest := strings.TrimPrefix(s, "```")
		if nl := strings.IndexByte(rest, '\n'); nl >= 0 {
			rest = rest[nl+1:]
		}
		if end := strings.Index(rest, "```"); end >= 0 {
			rest = rest[:end]
		}
		s = strings.TrimSpace(rest)
	}
	if s == "" {
		return "", fmt.Errorf("%w: empty completion response", ErrInvalid)
	}
	var probe map[string]json.RawMessage
	if err := json.Unmarshal([]byte(s), &probe); err != nil {
		return "", fmt.Errorf("%w: decode candidate: %v", ErrInvalid, err)
	}
	return s, nil
}

// normalizeArgsSchema accepts a schema supplied either as a JSON string or as a
// JSON object (encoded back to a compact string). A missing or null schema
// yields the empty string.
func normalizeArgsSchema(raw json.RawMessage) (string, error) {
	trimmed := bytes.TrimSpace(raw)
	if len(trimmed) == 0 || string(trimmed) == "null" {
		return "", nil
	}
	var asString string
	if err := json.Unmarshal(trimmed, &asString); err == nil {
		return asString, nil
	}
	var compact bytes.Buffer
	if err := json.Compact(&compact, trimmed); err != nil {
		return "", fmt.Errorf("%w: args_schema is not valid JSON: %v", ErrInvalid, err)
	}
	return compact.String(), nil
}

// deferTerminator matches {defer:true} with optional whitespace around the
// key/value pair.
var deferTerminator = regexp.MustCompile(`\{\s*defer\s*:\s*true\s*\}`)

// hasTerminator reports whether src ends via finish, stop or defer. The runtime
// ignores the entry point's return value, so only these three constructs have
// meaning.
func hasTerminator(src string) bool {
	return strings.Contains(src, "finish(") ||
		strings.Contains(src, "stop(") ||
		deferTerminator.MatchString(src)
}
