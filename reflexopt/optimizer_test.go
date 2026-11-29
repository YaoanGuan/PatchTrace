package reflexopt

import (
	"context"
	"encoding/json"
	"errors"
	"path/filepath"
	"strings"
	"testing"

	"AIxVuln/reflex"
)

const (
	optimizerOldSource = `function run(a) { finish({fact: "old", verdict: {choice: "allow"}}); }`
	optimizerNewSource = `function run(a, read, step, occurrence) { finish({fact: "new", verdict: {choice: "allow"}}); }`
)

// optimizeResponse encodes a model reply with the strict JSON object shape the
// optimize prompt asks for.
func optimizeResponse(t *testing.T, source, reason string) string {
	t.Helper()
	data, err := json.Marshal(map[string]string{"source": source, "reason": reason})
	if err != nil {
		t.Fatalf("marshal optimize response: %v", err)
	}
	return string(data)
}

// openOptimizerStore opens a fresh SQLite reflex catalog at path.
func openOptimizerStore(t *testing.T, path string) *reflex.Store {
	t.Helper()
	store, err := reflex.OpenStore(path)
	if err != nil {
		t.Fatalf("OpenStore: %v", err)
	}
	return store
}

// seedOptimizerReflex saves one active version-1 reflex so the optimizer has a
// current program to improve.
func seedOptimizerReflex(t *testing.T, store *reflex.Store, id, name, signature string) reflex.Reflex {
	t.Helper()
	r := reflex.Reflex{
		ID:         id,
		Name:       name,
		Signature:  signature,
		Language:   "javascript",
		Entry:      "run",
		ArgsSchema: `{"type":"object","properties":{}}`,
		Source:     optimizerOldSource,
		Version:    1,
		Status:     "active",
		Confidence: 0.9,
	}
	if err := store.Save(context.Background(), r); err != nil {
		t.Fatalf("save reflex: %v", err)
	}
	return r
}

func newOptimizerStore(t *testing.T) (*reflex.Store, string) {
	t.Helper()
	path := filepath.Join(t.TempDir(), "reflex.db")
	store := openOptimizerStore(t, path)
	t.Cleanup(func() { _ = store.Close() })
	return store, path
}

func TestOptimizerRequiresSampleSize(t *testing.T) {
	ctx := context.Background()
	current := reflex.Reflex{
		ID:        "reflex-1",
		Name:      "sample_gate",
		Signature: "sig-sample",
		Source:    optimizerOldSource,
		Version:   1,
		Status:    "active",
	}

	var calls int
	complete := func(context.Context, string) (string, error) {
		calls++
		return optimizeResponse(t, optimizerNewSource, "tighter"), nil
	}
	judge := func(context.Context, string, string, []reflex.Run) (ABResult, error) {
		calls++
		return ABResult{Winner: "candidate", CandidateMatched: 1}, nil
	}
	spend := func(context.Context, int64) { calls++ }

	t.Run("nine samples do not attempt", func(t *testing.T) {
		calls = 0
		o := &Optimizer{Complete: complete, Judge: judge, Spend: spend}
		samples := make([]reflex.Run, 9)
		for i := range samples {
			samples[i] = reflex.Run{ID: "run", ClaimID: "c"}
		}
		cand, err := o.MaybeOptimize(ctx, current, samples)
		if cand != nil || err != nil {
			t.Fatalf("MaybeOptimize = (%v, %v), want (nil, nil)", cand, err)
		}
		if calls != 0 {
			t.Fatalf("calls = %d, want Complete/Judge/Spend never called", calls)
		}
	})

	t.Run("sample rate out of range errors", func(t *testing.T) {
		for _, rate := range []float64{-0.1, -1, 1.5, 10} {
			calls = 0
			o := &Optimizer{SampleRate: rate, Complete: complete, Judge: judge, Spend: spend}
			cand, err := o.MaybeOptimize(ctx, current, []reflex.Run{{ID: "run", ClaimID: "c"}})
			if err == nil {
				t.Fatalf("SampleRate %v: error = nil, want range error", rate)
			}
			if cand != nil {
				t.Fatalf("SampleRate %v: candidate = %v, want nil", rate, cand)
			}
			if calls != 0 {
				t.Fatalf("SampleRate %v: calls = %d, want zero", rate, calls)
			}
		}
	})

	t.Run("quarantined reflex is skipped", func(t *testing.T) {
		calls = 0
		quarantined := current
		quarantined.Status = "quarantined"
		o := &Optimizer{SampleRate: 1, Complete: complete, Judge: judge, Spend: spend}
		cand, err := o.MaybeOptimize(ctx, quarantined, []reflex.Run{{ID: "run", ClaimID: "c"}})
		if cand != nil || err != nil {
			t.Fatalf("MaybeOptimize = (%v, %v), want (nil, nil)", cand, err)
		}
		if calls != 0 {
			t.Fatalf("calls = %d, want quarantined reflex skipped", calls)
		}
	})

	t.Run("blank source and signature are skipped", func(t *testing.T) {
		for _, mutate := range []func(*reflex.Reflex){
			func(r *reflex.Reflex) { r.Source = "   " },
			func(r *reflex.Reflex) { r.Signature = "" },
		} {
			calls = 0
			invalid := current
			mutate(&invalid)
			o := &Optimizer{SampleRate: 1, Complete: complete, Judge: judge, Spend: spend}
			cand, err := o.MaybeOptimize(ctx, invalid, []reflex.Run{{ID: "run", ClaimID: "c"}})
			if cand != nil || err != nil {
				t.Fatalf("MaybeOptimize = (%v, %v), want (nil, nil)", cand, err)
			}
			if calls != 0 {
				t.Fatalf("calls = %d, want invalid reflex skipped", calls)
			}
		}
	})
}

func TestOptimizerPromotesOnlyOnABWin(t *testing.T) {
	ctx := context.Background()
	const (
		sig  = "sig-promote"
		name = "promote_me"
	)

	t.Run("candidate win promotes version 2", func(t *testing.T) {
		store, _ := newOptimizerStore(t)
		current := seedOptimizerReflex(t, store, "promote_me-v1", name, sig)

		var prompts []string
		o := &Optimizer{
			SampleRate: 1,
			Complete: func(_ context.Context, prompt string) (string, error) {
				prompts = append(prompts, prompt)
				return optimizeResponse(t, optimizerNewSource, "clearer terminator"), nil
			},
			Judge: func(_ context.Context, currentSource, candidateSource string, samples []reflex.Run) (ABResult, error) {
				if currentSource != current.Source {
					t.Fatalf("judge current source = %q, want %q", currentSource, current.Source)
				}
				if candidateSource != optimizerNewSource {
					t.Fatalf("judge candidate source = %q, want %q", candidateSource, optimizerNewSource)
				}
				return ABResult{
					Winner:              "candidate",
					CurrentMatched:      4,
					CandidateMatched:    5,
					CandidateMismatched: 0,
				}, nil
			},
			Store: store,
		}

		samples := []reflex.Run{{ID: "run-1", ClaimID: "claim-1"}}
		cand, err := o.MaybeOptimize(ctx, current, samples)
		if err != nil {
			t.Fatalf("MaybeOptimize: %v", err)
		}
		if cand == nil {
			t.Fatal("candidate = nil, want promoted candidate")
		}
		if len(prompts) != 1 {
			t.Fatalf("Complete calls = %d, want exactly 1", len(prompts))
		}
		if !strings.Contains(prompts[0], sig) || !strings.Contains(prompts[0], current.Source) {
			t.Fatalf("prompt does not carry signature/source: %q", prompts[0])
		}
		if cand.Name != name || cand.Signature != sig || cand.ArgsSchema != current.ArgsSchema {
			t.Fatalf("candidate identity = {%q %q %q}, want name/signature/args-schema preserved",
				cand.Name, cand.Signature, cand.ArgsSchema)
		}
		if cand.Source != optimizerNewSource {
			t.Fatalf("candidate source = %q, want new source", cand.Source)
		}

		active, err := store.Active(ctx, sig)
		if err != nil {
			t.Fatalf("Active: %v", err)
		}
		if active == nil || active.Version != 2 {
			t.Fatalf("active = %+v, want version 2", active)
		}
		if active.ID == current.ID {
			t.Fatalf("active ID = %q, want a new version ID", active.ID)
		}
		old, err := store.Get(ctx, current.ID)
		if err != nil {
			t.Fatalf("Get old: %v", err)
		}
		if old == nil || old.Status != "retired" {
			t.Fatalf("old row = %+v, want retired", old)
		}
		if old.StatusReason != "superseded by "+active.ID {
			t.Fatalf("old status_reason = %q, want %q", old.StatusReason, "superseded by "+active.ID)
		}
	})

	t.Run("judge picks current keeps version 1", func(t *testing.T) {
		store, _ := newOptimizerStore(t)
		current := seedOptimizerReflex(t, store, "keep_me-v1", name, sig)

		o := &Optimizer{
			SampleRate: 1,
			Complete: func(context.Context, string) (string, error) {
				return optimizeResponse(t, optimizerNewSource, "no better"), nil
			},
			Judge: func(context.Context, string, string, []reflex.Run) (ABResult, error) {
				return ABResult{
					Winner:           "current",
					CurrentMatched:   5,
					CandidateMatched: 5,
				}, nil
			},
			Store: store,
		}
		cand, err := o.MaybeOptimize(ctx, current, []reflex.Run{{ID: "run-1", ClaimID: "claim-1"}})
		if err != nil {
			t.Fatalf("MaybeOptimize: %v", err)
		}
		if cand != nil {
			t.Fatalf("candidate = %v, want nil on a loss", cand)
		}
		active, err := store.Active(ctx, sig)
		if err != nil {
			t.Fatalf("Active: %v", err)
		}
		if active == nil || active.Version != 1 || active.ID != current.ID {
			t.Fatalf("active = %+v, want original version 1", active)
		}
	})

	// Controller ruling: the optimizer must not second-guess a judge that
	// reports a candidate win, beyond the two promotion-precondition checks
	// (zero mismatches, positive matches). A candidate the judge calls a winner
	// therefore promotes even when its matched count ties the current source.
	t.Run("judge-reported win promotes without re-checking current count", func(t *testing.T) {
		store, _ := newOptimizerStore(t)
		current := seedOptimizerReflex(t, store, "tie_me-v1", name, sig)

		o := &Optimizer{
			SampleRate: 1,
			Complete: func(context.Context, string) (string, error) {
				return optimizeResponse(t, optimizerNewSource, "tie"), nil
			},
			Judge: func(context.Context, string, string, []reflex.Run) (ABResult, error) {
				return ABResult{
					Winner:           "candidate",
					CurrentMatched:   5,
					CandidateMatched: 5,
				}, nil
			},
			Store: store,
		}
		cand, err := o.MaybeOptimize(ctx, current, []reflex.Run{{ID: "run-1", ClaimID: "claim-1"}})
		if err != nil {
			t.Fatalf("MaybeOptimize: %v", err)
		}
		if cand == nil {
			t.Fatal("candidate = nil, want promotion for a judge-reported win")
		}
		active, err := store.Active(ctx, sig)
		if err != nil {
			t.Fatalf("Active: %v", err)
		}
		if active == nil || active.Version != 2 {
			t.Fatalf("active = %+v, want version 2", active)
		}
	})
}

func TestOptimizerRollsBackOnRegression(t *testing.T) {
	ctx := context.Background()
	const (
		sig  = "sig-regress"
		name = "regress_me"
	)

	winningJudge := func(result ABResult) JudgeFunc {
		return func(context.Context, string, string, []reflex.Run) (ABResult, error) {
			return result, nil
		}
	}
	tests := []struct {
		name  string
		judge ABResult
	}{
		{
			name: "candidate has mismatches",
			judge: ABResult{
				Winner:              "candidate",
				CurrentMatched:      4,
				CandidateMatched:    5,
				CandidateMismatched: 1,
			},
		},
		{
			name: "candidate matches nothing",
			judge: ABResult{
				Winner:           "candidate",
				CurrentMatched:   5,
				CandidateMatched: 0,
			},
		},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			store, _ := newOptimizerStore(t)
			current := seedOptimizerReflex(t, store, name+"-v1", name, sig)
			o := &Optimizer{
				SampleRate: 1,
				Complete: func(context.Context, string) (string, error) {
					return optimizeResponse(t, optimizerNewSource, "regressed"), nil
				},
				Judge: winningJudge(tc.judge),
				Store: store,
			}
			cand, err := o.MaybeOptimize(ctx, current, []reflex.Run{{ID: "run-1", ClaimID: "claim-1"}})
			if err != nil {
				t.Fatalf("MaybeOptimize: %v", err)
			}
			if cand != nil {
				t.Fatalf("candidate = %v, want nil when promotion gates fail", cand)
			}
			active, err := store.Active(ctx, sig)
			if err != nil {
				t.Fatalf("Active: %v", err)
			}
			if active == nil || active.Version != 1 || active.ID != current.ID {
				t.Fatalf("active = %+v, want original version 1", active)
			}
		})
	}

	t.Run("promote error leaves no version 2", func(t *testing.T) {
		store, path := newOptimizerStore(t)
		current := seedOptimizerReflex(t, store, name+"-err-v1", name, sig)
		if err := store.Close(); err != nil {
			t.Fatalf("Close: %v", err)
		}

		o := &Optimizer{
			SampleRate: 1,
			Complete: func(context.Context, string) (string, error) {
				return optimizeResponse(t, optimizerNewSource, "would win"), nil
			},
			Judge: winningJudge(ABResult{
				Winner:           "candidate",
				CurrentMatched:   4,
				CandidateMatched: 5,
			}),
			Store: store,
		}
		cand, err := o.MaybeOptimize(ctx, current, []reflex.Run{{ID: "run-1", ClaimID: "claim-1"}})
		if err == nil {
			t.Fatal("MaybeOptimize error = nil, want promotion error")
		}
		if cand != nil {
			t.Fatalf("candidate = %v, want nil on promotion error", cand)
		}

		reopened := openOptimizerStore(t, path)
		t.Cleanup(func() { _ = reopened.Close() })
		active, err := reopened.Active(ctx, sig)
		if err != nil {
			t.Fatalf("Active after reopen: %v", err)
		}
		if active == nil || active.Version != 1 || active.ID != current.ID {
			t.Fatalf("active = %+v, want original version 1 after failed promote", active)
		}
	})
}

func TestOptimizerCostsCounted(t *testing.T) {
	ctx := context.Background()
	current := reflex.Reflex{
		ID:         "cost-1",
		Name:       "cost_me",
		Signature:  "sig-cost",
		ArgsSchema: `{"type":"object"}`,
		Source:     optimizerOldSource,
		Version:    1,
		Status:     "active",
	}
	cost := func(prompt, response string) int64 {
		return int64((len(prompt) + len(response) + 3) / 4)
	}

	t.Run("accepted candidate token cost", func(t *testing.T) {
		var gotPrompt, gotResponse string
		var spent int64
		o := &Optimizer{
			SampleRate: 1,
			Complete: func(_ context.Context, prompt string) (string, error) {
				gotPrompt = prompt
				gotResponse = optimizeResponse(t, optimizerNewSource, "good")
				return gotResponse, nil
			},
			Judge: func(context.Context, string, string, []reflex.Run) (ABResult, error) {
				return ABResult{Winner: "candidate", CurrentMatched: 4, CandidateMatched: 5}, nil
			},
			Spend: func(_ context.Context, tokens int64) { spent += tokens },
		}
		cand, err := o.MaybeOptimize(ctx, current, []reflex.Run{{ID: "run-1", ClaimID: "claim-1"}})
		if err != nil {
			t.Fatalf("MaybeOptimize: %v", err)
		}
		if cand == nil {
			t.Fatal("candidate = nil, want non-nil")
		}
		want := cost(gotPrompt, gotResponse)
		if spent != want {
			t.Fatalf("spent = %d, want %d", spent, want)
		}
		if int64(cand.Tokens) != want {
			t.Fatalf("candidate tokens = %d, want %d", cand.Tokens, want)
		}
	})

	t.Run("rejected response still spends", func(t *testing.T) {
		response := `{"source":"not a reflex","reason":"bad"}`
		var gotPrompt string
		var spent int64
		judgeCalls := 0
		o := &Optimizer{
			SampleRate: 1,
			Complete: func(_ context.Context, prompt string) (string, error) {
				gotPrompt = prompt
				return response, nil
			},
			Judge: func(context.Context, string, string, []reflex.Run) (ABResult, error) {
				judgeCalls++
				return ABResult{Winner: "candidate"}, nil
			},
			Spend: func(_ context.Context, tokens int64) { spent += tokens },
		}
		cand, err := o.MaybeOptimize(ctx, current, []reflex.Run{{ID: "run-1", ClaimID: "claim-1"}})
		if err == nil {
			t.Fatal("MaybeOptimize error = nil, want unusable-candidate error")
		}
		if cand != nil {
			t.Fatalf("candidate = %v, want nil", cand)
		}
		if judgeCalls != 0 {
			t.Fatalf("judge calls = %d, want 0 for a rejected candidate", judgeCalls)
		}
		// A rejected candidate must still be billed for the completion.
		if want := cost(gotPrompt, response); spent != want {
			t.Fatalf("spent = %d, want %d", spent, want)
		}
	})

	t.Run("two attempts accumulate", func(t *testing.T) {
		var spent int64
		var prompts []string
		var responses []string
		o := &Optimizer{
			SampleRate: 1,
			Complete: func(_ context.Context, prompt string) (string, error) {
				resp := optimizeResponse(t, optimizerNewSource, "again")
				prompts = append(prompts, prompt)
				responses = append(responses, resp)
				return resp, nil
			},
			Judge: func(context.Context, string, string, []reflex.Run) (ABResult, error) {
				return ABResult{Winner: "candidate", CurrentMatched: 3, CandidateMatched: 4}, nil
			},
			Spend: func(_ context.Context, tokens int64) { spent += tokens },
		}
		first := []reflex.Run{{ID: "run-1", ClaimID: "claim-1"}}
		second := append(append([]reflex.Run{}, first...), reflex.Run{ID: "run-2", ClaimID: "claim-2"})
		for _, samples := range [][]reflex.Run{first, second} {
			if _, err := o.MaybeOptimize(ctx, current, samples); err != nil {
				t.Fatalf("MaybeOptimize: %v", err)
			}
		}
		if len(prompts) != 2 {
			t.Fatalf("Complete calls = %d, want 2", len(prompts))
		}
		var want int64
		for i := range prompts {
			want += cost(prompts[i], responses[i])
		}
		if spent != want {
			t.Fatalf("accumulated spend = %d, want %d", spent, want)
		}
	})

	t.Run("pre-response failure is not billed", func(t *testing.T) {
		var spent int64
		judgeCalls := 0
		o := &Optimizer{
			SampleRate: 1,
			Complete: func(context.Context, string) (string, error) {
				return "", errors.New("upstream timeout")
			},
			Judge: func(context.Context, string, string, []reflex.Run) (ABResult, error) {
				judgeCalls++
				return ABResult{Winner: "candidate"}, nil
			},
			Spend: func(_ context.Context, tokens int64) { spent += tokens },
		}
		cand, err := o.MaybeOptimize(ctx, current, []reflex.Run{{ID: "run-1", ClaimID: "claim-1"}})
		if err == nil {
			t.Fatal("MaybeOptimize error = nil, want the completion error")
		}
		if cand != nil {
			t.Fatalf("candidate = %v, want nil", cand)
		}
		if spent != 0 {
			t.Fatalf("spent = %d, want 0 for a pre-response failure", spent)
		}
		if judgeCalls != 0 {
			t.Fatalf("judge calls = %d, want 0", judgeCalls)
		}
	})
}
