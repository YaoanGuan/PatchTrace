package reflex

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"sync/atomic"
	"testing"
	"time"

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
	validResponses := []string{mustReflexJSON("candidate", validGenerateSource, nil)}

	t.Run("invalid_threshold", func(t *testing.T) {
		completer := &fakeCompleter{responses: validResponses}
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
	})

	t.Run("blank_signature", func(t *testing.T) {
		completer := &fakeCompleter{responses: validResponses}
		for _, sig := range []string{"", "   ", "\t\n"} {
			g := &Generator{Threshold: 1, Complete: completer.complete}
			cand, err := g.MaybeGenerate(context.Background(), sig, generateClaims(5))
			if !errors.Is(err, ErrInvalid) {
				t.Fatalf("signature=%q: error = %v, want ErrInvalid", sig, err)
			}
			if cand != nil {
				t.Fatalf("signature=%q: candidate = %+v, want nil", sig, cand)
			}
		}
		if got := completer.calls.Load(); got != 0 {
			t.Fatalf("completion calls = %d, want 0", got)
		}
	})

	t.Run("below_threshold", func(t *testing.T) {
		completer := &fakeCompleter{responses: validResponses}
		claims := generateClaims(3)
		claims = append(claims,
			decision.Record{Claim: decision.Claim{ID: "claim-failed", Content: "x"}, Meta: decision.Meta{Outcome: "failed"}},
			decision.Record{Claim: decision.Claim{ID: "claim-error", Content: "x"}, Meta: decision.Meta{Outcome: "ERROR"}},
		)
		g := &Generator{Threshold: 5, Complete: completer.complete}
		cand, err := g.MaybeGenerate(context.Background(), "sig.below", claims)
		if err != nil {
			t.Fatalf("error = %v, want nil", err)
		}
		if cand != nil {
			t.Fatalf("candidate = %+v, want nil", cand)
		}
		if got := completer.calls.Load(); got != 0 {
			t.Fatalf("completion calls = %d, want 0", got)
		}
	})

	t.Run("case_insensitive_outcome_exclusion", func(t *testing.T) {
		// Four eligible records plus three failure variants that must not count.
		// If exclusion were case-sensitive or missing, eligible would be 7 >= 5
		// and generation would fire.
		completer := &fakeCompleter{responses: validResponses}
		claims := generateClaims(4)
		claims = append(claims,
			decision.Record{Claim: decision.Claim{ID: "claim-f1", Content: "x"}, Meta: decision.Meta{Outcome: "Failed"}},
			decision.Record{Claim: decision.Claim{ID: "claim-f2", Content: "x"}, Meta: decision.Meta{Outcome: "eRrOr"}},
			decision.Record{Claim: decision.Claim{ID: "claim-f3", Content: "x"}, Meta: decision.Meta{Outcome: "  error  "}},
		)
		g := &Generator{Threshold: 5, Complete: completer.complete}
		cand, err := g.MaybeGenerate(context.Background(), "sig.case", claims)
		if err != nil {
			t.Fatalf("error = %v, want nil", err)
		}
		if cand != nil {
			t.Fatalf("candidate = %+v, want nil", cand)
		}
		if got := completer.calls.Load(); got != 0 {
			t.Fatalf("completion calls = %d, want 0", got)
		}
	})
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

// completeForSlot returns a completion that answers with the response attached
// to the completion slot carried on the context. Slot 0 can be delayed so a
// test can show the generator picks by slot, not by the order responses arrive.
// The slot comes from the unexported context value MaybeGenerate sets; a
// missing slot is a test wiring error.
func completeForSlot(responses []string, delaySlot0 time.Duration) func(context.Context, string) (string, error) {
	return func(ctx context.Context, _ string) (string, error) {
		slot, ok := completionSlot(ctx)
		if !ok {
			return "", errors.New("completion called without a generation slot")
		}
		if slot < 0 || slot >= len(responses) {
			return "", fmt.Errorf("no response for slot %d", slot)
		}
		if slot == 0 && delaySlot0 > 0 {
			time.Sleep(delaySlot0)
		}
		return responses[slot], nil
	}
}

func TestGenerateDeduplicatesCandidates(t *testing.T) {
	// Every response normalises to the same source but carries a distinct name
	// and args_schema, so the winner is observable. Selection must follow the
	// completion slot (slot 0 wins) rather than arrival order.
	sources := []string{
		validGenerateSource,
		"  \n" + validGenerateSource + "  \n",
		validGenerateSource + "\n\n",
		" " + validGenerateSource,
		validGenerateSource + " ",
	}
	responses := make([]string, len(sources))
	for slot, src := range sources {
		responses[slot] = mustReflexJSON(
			fmt.Sprintf("candidate_%d", slot),
			src,
			map[string]any{"type": "object", "slot": slot},
		)
	}

	claims := generateClaims(4)
	claims = append(claims, claims[1]) // duplicate claim-2
	claims = append(claims, decision.Record{
		Claim: decision.Claim{ID: "claim-failed", Content: "不应被计入"},
		Meta:  decision.Meta{Outcome: "FAILED"},
	})

	run := func(label string, delaySlot0 time.Duration) *Candidate {
		t.Helper()
		// Threshold counts unique eligible claim IDs (I7): the four distinct
		// claim-1..4 pass; the appended duplicate does not add support.
		g := &Generator{Threshold: 4, Complete: completeForSlot(responses, delaySlot0)}
		cand, err := g.MaybeGenerate(context.Background(), "sig.dedupe", claims)
		if err != nil {
			t.Fatalf("%s: MaybeGenerate: %v", label, err)
		}
		if cand == nil {
			t.Fatalf("%s: candidate = nil, want a candidate", label)
		}
		return cand
	}

	// Slot 0 arrives first in one run and last in the other. Both must select
	// slot 0: the delayed run would pick a different name under a
	// completion-order implementation.
	firstSlotWinner := run("slot0-first", 0)
	lastSlotWinner := run("slot0-last", 25*time.Millisecond)

	wantClaims := []string{"claim-1", "claim-2", "claim-3", "claim-4"}
	for label, cand := range map[string]*Candidate{
		"slot0-first": firstSlotWinner,
		"slot0-last":  lastSlotWinner,
	} {
		if cand.Name != "candidate_0" {
			t.Fatalf("%s: Name = %q, want candidate_0 (lowest completion slot)", label, cand.Name)
		}
		if want := `{"slot":0,"type":"object"}`; cand.ArgsSchema != want {
			t.Fatalf("%s: ArgsSchema = %q, want %q from slot 0", label, cand.ArgsSchema, want)
		}
		if got := strings.Join(cand.Claims, ","); got != strings.Join(wantClaims, ",") {
			t.Fatalf("%s: Claims = %v, want %v", label, cand.Claims, wantClaims)
		}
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
