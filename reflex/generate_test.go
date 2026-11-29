package reflex

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"sync/atomic"
	"testing"

	"AIxVuln/decision"
)

// validGenerateSource is a minimal reflex program that satisfies every
// generation contract: top-level run entry, a single execute call, and one
// finish terminator.
const validGenerateSource = `function run(a, read, step, occurrence) {
  execute({name: "bash", arguments: {command: "echo probe"}});
  finish("probe completed");
}
`

// validDeferSource exercises the {defer:true} terminator with surrounding
// whitespace, which the generator must accept.
const validDeferSource = `function run(a, read, step, occurrence) {
  if (!a || !a.command) {
    return { defer: true };
  }
  execute({name: "bash", arguments: {command: a.command}});
  finish("ran");
}
`

// fakeCompleter is a deterministic stand-in for the LLM completion callback. It
// counts invocations atomically and returns a prepared response per call index.
type fakeCompleter struct {
	calls     atomic.Int64
	responses []string
	errs      []error
}

func (f *fakeCompleter) complete(_ context.Context, _ string) (string, error) {
	idx := int(f.calls.Add(1)) - 1
	n := len(f.responses)
	if n == 0 {
		return "", errors.New("no response configured")
	}
	i := idx % n
	var err error
	if len(f.errs) > 0 {
		err = f.errs[i%len(f.errs)]
	}
	return f.responses[i], err
}

// mustReflexJSON builds the wire response the generator parses. It must not be
// called from a completion goroutine because it panics on marshal failure.
func mustReflexJSON(name, source string, schema any) string {
	payload := map[string]any{"name": name, "source": source}
	if schema != nil {
		payload["args_schema"] = schema
	}
	data, err := json.Marshal(payload)
	if err != nil {
		panic(err)
	}
	return string(data)
}

// generateClaims builds n successful claims with stable IDs, plus optional
// extra records appended by the caller.
func generateClaims(n int) []decision.Record {
	records := make([]decision.Record, 0, n)
	for i := 0; i < n; i++ {
		records = append(records, decision.Record{
			Claim: decision.Claim{
				ID:       fmt.Sprintf("claim-%d", i+1),
				Content:  fmt.Sprintf("目标服务对路径 /probe-%d 的响应保持稳定", i+1),
				Features: map[string]any{"kind": "http", "index": i + 1},
			},
			Meta: decision.Meta{Outcome: "ok"},
		})
	}
	return records
}

func TestGenerateRequiresThreshold(t *testing.T) {
	completer := &fakeCompleter{responses: []string{mustReflexJSON("candidate", validGenerateSource, nil)}}

	for _, threshold := range []int{0, -1} {
		g := &Generator{Threshold: threshold, Complete: completer.complete}
		cand, err := g.MaybeGenerate(context.Background(), "sig.test", generateClaims(5))
		if !errors.Is(err, ErrInvalid) {
			t.Fatalf("Threshold=%d: error = %v, want ErrInvalid", threshold, err)
		}
		if cand != nil {
			t.Fatalf("Threshold=%d: candidate = %+v, want nil", threshold, cand)
		}
	}
	if got := completer.calls.Load(); got != 0 {
		t.Fatalf("completion calls = %d, want 0", got)
	}
}

func TestGenerateRunsFiveClaims(t *testing.T) {
	completer := &fakeCompleter{responses: []string{
		mustReflexJSON("candidate_a", validGenerateSource, map[string]any{"type": "object"}),
	}}

	g := &Generator{Threshold: 5, Complete: completer.complete}
	cand, err := g.MaybeGenerate(context.Background(), "sig.five", generateClaims(5))
	if err != nil {
		t.Fatalf("MaybeGenerate: %v", err)
	}
	if cand == nil {
		t.Fatal("candidate = nil, want a candidate")
	}
	if got := completer.calls.Load(); got != 5 {
		t.Fatalf("completion calls = %d, want exactly 5", got)
	}
}

func TestGenerateEmitsRunEntry(t *testing.T) {
	completer := &fakeCompleter{responses: []string{
		mustReflexJSON("candidate_a", validDeferSource, map[string]any{"type": "object"}),
	}}

	g := &Generator{Threshold: 1, Runs: 1, Complete: completer.complete}
	cand, err := g.MaybeGenerate(context.Background(), "sig.entry", generateClaims(1))
	if err != nil {
		t.Fatalf("MaybeGenerate: %v", err)
	}
	if cand == nil {
		t.Fatal("candidate = nil, want a candidate")
	}
	if !strings.Contains(cand.Source, "function run(") {
		t.Fatalf("source lacks run entry: %q", cand.Source)
	}
	if !hasTerminator(cand.Source) {
		t.Fatalf("source lacks finish/stop/defer terminator: %q", cand.Source)
	}
	if cand.Signature != "sig.entry" {
		t.Fatalf("Signature = %q, want sig.entry", cand.Signature)
	}
	if cand.Name != "candidate_a" {
		t.Fatalf("Name = %q, want candidate_a", cand.Name)
	}
	if cand.ArgsSchema == "" {
		t.Fatal("ArgsSchema is empty, want the encoded schema")
	}
	if strings.Contains(cand.ArgsSchema, "127.0.0.1") {
		t.Fatalf("ArgsSchema embeds a target value: %q", cand.ArgsSchema)
	}
	if len(cand.Claims) != 1 || cand.Claims[0] != "claim-1" {
		t.Fatalf("Claims = %v, want [claim-1]", cand.Claims)
	}
}

func TestGenerateRejectsForbiddenSource(t *testing.T) {
	cases := []struct {
		name   string
		source string
	}{
		{
			name:   "forbidden_identifier",
			source: `function run(a, read, step, occurrence) { eval("1"); finish("x"); }`,
		},
		{
			name:   "missing_run_entry",
			source: `function run (a, read, step, occurrence) { finish("x"); }`,
		},
		{
			name:   "missing_terminator",
			source: `function run(a, read, step, occurrence) { execute({name: "bash", arguments: {command: "echo hi"}}); }`,
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			completer := &fakeCompleter{responses: []string{
				mustReflexJSON("bad_candidate", tc.source, map[string]any{"type": "object"}),
			}}
			g := &Generator{Threshold: 1, Runs: 1, Complete: completer.complete}
			cand, err := g.MaybeGenerate(context.Background(), "sig.bad", generateClaims(1))
			if err == nil {
				t.Fatalf("error = nil, want a rejection")
			}
			if cand != nil {
				t.Fatalf("candidate = %+v, want nil", cand)
			}
			if tc.name == "forbidden_identifier" && !errors.Is(err, ErrForbidden) {
				t.Fatalf("error = %v, want wrapped ErrForbidden", err)
			}
			if !errors.Is(err, ErrInvalid) {
				t.Fatalf("error = %v, want wrapped ErrInvalid", err)
			}
		})
	}
}

func TestGenerateDeduplicatesCandidates(t *testing.T) {
	// Every response normalises to the same source, with different surrounding
	// whitespace. The first winner (lowest call index) supplies name/schema.
	sources := []string{
		validGenerateSource,
		"  \n" + validGenerateSource + "  \n",
		validGenerateSource + "\n\n",
		" " + validGenerateSource,
		validGenerateSource + " ",
	}
	variants := make([]string, len(sources))
	for i, src := range sources {
		variants[i] = mustReflexJSON("candidate_a", src, map[string]any{"type": "object"})
	}

	claims := generateClaims(4)
	claims = append(claims, claims[1]) // duplicate claim-2
	claims = append(claims, decision.Record{
		Claim: decision.Claim{ID: "claim-failed", Content: "不应被计入"},
		Meta:  decision.Meta{Outcome: "FAILED"},
	})

	run := func(responses []string) *Candidate {
		t.Helper()
		completer := &fakeCompleter{responses: responses}
		g := &Generator{Threshold: 5, Complete: completer.complete}
		cand, err := g.MaybeGenerate(context.Background(), "sig.dedupe", claims)
		if err != nil {
			t.Fatalf("MaybeGenerate: %v", err)
		}
		if cand == nil {
			t.Fatal("candidate = nil, want a candidate")
		}
		return cand
	}

	forward := run(variants)
	reversed := make([]string, len(variants))
	for i := range variants {
		reversed[i] = variants[len(variants)-1-i]
	}
	backward := run(reversed)

	wantClaims := []string{"claim-1", "claim-2", "claim-3", "claim-4"}
	for label, cand := range map[string]*Candidate{"forward": forward, "backward": backward} {
		if got := strings.Join(cand.Claims, ","); got != strings.Join(wantClaims, ",") {
			t.Fatalf("%s: Claims = %v, want %v", label, cand.Claims, wantClaims)
		}
		if cand.Name != "candidate_a" {
			t.Fatalf("%s: Name = %q, want candidate_a", label, cand.Name)
		}
	}
	if strings.Join(forward.Claims, ",") != strings.Join(backward.Claims, ",") {
		t.Fatalf("Claims differ under response order: %v vs %v", forward.Claims, backward.Claims)
	}
}

func TestGenerateCountsTokens(t *testing.T) {
	responses := []string{
		mustReflexJSON("candidate_a", validGenerateSource, map[string]any{"type": "object"}),
		"this is not a JSON object",
		mustReflexJSON("candidate_forbidden",
			`function run(a, read, step, occurrence) { eval("1"); finish("x"); }`, nil),
	}

	completer := &fakeCompleter{responses: responses}
	g := &Generator{Threshold: 1, Runs: 3, Complete: completer.complete}
	cand, err := g.MaybeGenerate(context.Background(), "sig.tokens", generateClaims(1))
	if err != nil {
		t.Fatalf("MaybeGenerate: %v", err)
	}
	if cand == nil {
		t.Fatal("candidate = nil, want a candidate")
	}
	if cand.Tokens <= 0 {
		t.Fatalf("Tokens = %d, want > 0", cand.Tokens)
	}

	// Accounting: every received response contributes len(response)/4, including
	// the unparseable and statically rejected ones.
	want := 0
	for _, r := range responses {
		want += len(r) / 4
	}
	if cand.Tokens != want {
		t.Fatalf("Tokens = %d, want %d", cand.Tokens, want)
	}
}
