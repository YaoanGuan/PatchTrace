package dispatch

import (
	"context"
	"fmt"
	"strings"
	"sync"
	"sync/atomic"
	"testing"

	"AIxVuln/decision"
	"AIxVuln/dispatch/runtime"
	"AIxVuln/dispatch/tasks"
	"AIxVuln/dispatch/worker"
	"AIxVuln/graph"
	"AIxVuln/graphserver"
	"AIxVuln/reflex"
)

// v3PointDecider answers every decision point the v3 flags can reach, so the
// matrix can exercise decision and reflex together without a JEV service.
type v3PointDecider struct {
	mu    sync.Mutex
	calls []decision.Claim
}

func (d *v3PointDecider) Judge(_ context.Context, claim decision.Claim) (decision.Result, error) {
	d.mu.Lock()
	d.calls = append(d.calls, claim)
	d.mu.Unlock()

	switch claim.Point {
	case decision.PointPlan:
		return decision.Result{Choice: "accept", Confidence: 0.95, Model: "jev"}, nil
	case decision.PointBinding:
		return decision.Result{Choice: "allow", Confidence: 0.95}, nil
	case decision.PointCompletion:
		return decision.Result{Bool: true, Confidence: 0.95}, nil
	default:
		return decision.Result{}, nil
	}
}

func (d *v3PointDecider) count(point decision.Point) int {
	d.mu.Lock()
	defer d.mu.Unlock()
	n := 0
	for _, c := range d.calls {
		if c.Point == point {
			n++
		}
	}
	return n
}

// countingMatcher wraps the store matcher and counts Match calls so a test can
// prove the reflex catalog was or was not consulted.
type countingMatcher struct {
	inner reflex.Matcher
	store *reflex.Store
	calls atomic.Int32
}

func (m *countingMatcher) Match(ctx context.Context, projectID, signature string) (*reflex.Reflex, error) {
	m.calls.Add(1)
	return m.inner.Match(ctx, projectID, signature)
}

// Store keeps the executor's run accounting working through the wrapper.
func (m *countingMatcher) Store() *reflex.Store { return m.store }

// logCapture records the single-line structured logs emitted through Config.Logf.
type logCapture struct {
	mu    sync.Mutex
	lines []string
}

func (c *logCapture) logf(format string, args ...any) {
	c.mu.Lock()
	c.lines = append(c.lines, fmt.Sprintf(format, args...))
	c.mu.Unlock()
}

func (c *logCapture) String() string {
	c.mu.Lock()
	defer c.mu.Unlock()
	return strings.Join(c.lines, "\n")
}

func (c *logCapture) require(t *testing.T, fields ...string) {
	t.Helper()
	got := c.String()
	for _, field := range fields {
		if !strings.Contains(got, field) {
			t.Errorf("log output is missing %q:\n%s", field, got)
		}
	}
}

// TestV3FlagMatrix pins the four flag combinations:
// {Decider nil|set} x {Reflex nil|set}. It drives the planner and executor fakes
// only; no Docker daemon, LLM or JEV service is touched.
func TestV3FlagMatrix(t *testing.T) {
	t.Run("off", func(t *testing.T) {
		client, p := exploreGateFixture("")
		d := New(Config{}, client, nil)
		dec, ok := mustPlan(t, d, p)
		if !ok || dec.TaskType != worker.TaskExplore || dec.IntentID != "i001" {
			t.Fatalf("both flags off must keep the pure explore rule, got ok=%v decision=%+v", ok, dec)
		}

		var llmCalls atomic.Int32
		exec := newExecutor(executorConfig(4, 4, 4), client,
			executorTestRegistry(t, newFakeDriver("agent", worker.TaskExplore)), nil,
			executorDeps{
				exploreWithOptions: func(context.Context, graphserver.Client, worker.Driver, runtime.SandboxRuntime, graph.Project, string, tasks.ExploreOptions) error {
					llmCalls.Add(1)
					return nil
				},
			})
		dec.WorkerName = "agent"
		if !exec.Start(context.Background(), dec, p) {
			t.Fatal("the executor rejected the explore decision")
		}
		exec.Wait()
		if got := llmCalls.Load(); got != 1 {
			t.Fatalf("LLM explore path calls = %d, want 1", got)
		}
	})

	t.Run("decider_only", func(t *testing.T) {
		client, p := exploreGateFixture("")
		decider := &fakeDecider{result: decision.Result{Choice: "accept", Confidence: 0.95, Model: "jev"}}
		store := &countingClaimStore{}
		d := New(Config{Decider: decider, ClaimStore: store}, client, nil)

		dec, ok := mustPlan(t, d, p)
		if !ok || dec.TaskType != worker.TaskExplore || dec.IntentID != "i001" {
			t.Fatalf("an allowed intent must explore, got ok=%v decision=%+v", ok, dec)
		}
		if got := store.saveCount(); got != 1 {
			t.Fatalf("plan claims recorded = %d, want 1", got)
		}
		if got := decider.callCount(); got != 1 {
			t.Fatalf("plan judgments = %d, want 1", got)
		}

		// The reflex path stays off even when a matching reflex exists: with no
		// Reflex configured the executor always reaches the explore runner.
		var llmCalls atomic.Int32
		exec := newExecutor(Config{Decider: decider, MaxWorkers: 4, MaxRunningProjects: 4, MaxProjectWorkers: 4},
			client, executorTestRegistry(t, newFakeDriver("agent", worker.TaskExplore)), nil,
			executorDeps{
				exploreWithOptions: func(context.Context, graphserver.Client, worker.Driver, runtime.SandboxRuntime, graph.Project, string, tasks.ExploreOptions) error {
					llmCalls.Add(1)
					return nil
				},
			})
		dec.WorkerName = "agent"
		if !exec.Start(context.Background(), dec, p) {
			t.Fatal("the executor rejected the explore decision")
		}
		exec.Wait()
		if got := llmCalls.Load(); got != 1 {
			t.Fatalf("LLM explore path calls = %d, want 1", got)
		}

		// Deferred decisions keep the existing T4 hand-off to Reason.
		clientD, pD := exploreGateFixture("")
		deferred := &fakeDecider{result: decision.Result{Choice: "defer", Confidence: 0.95}}
		dD := New(Config{Decider: deferred}, clientD, nil)
		decD, okD := mustPlan(t, dD, pD)
		if !okD || decD.TaskType != worker.TaskReason || decD.Trigger != triggerIntentDeferred {
			t.Fatalf("an all-deferred state must hand to Reason, got ok=%v decision=%+v", okD, decD)
		}
	})

	t.Run("reflex_only", func(t *testing.T) {
		// The planner stays on pure rules when only the reflex flag is set.
		client, p := exploreGateFixture("")
		d := New(Config{Reflex: &ReflexRunner{}}, client, nil)
		dec, ok := mustPlan(t, d, p)
		if !ok || dec.TaskType != worker.TaskExplore || dec.IntentID != "i001" {
			t.Fatalf("a reflex-only config must keep the pure explore rule, got ok=%v decision=%+v", ok, dec)
		}

		// A matching reflex short-circuits with no decider: the script only calls
		// finish(), so neither the binding nor the completion judge is needed.
		f := newReflexFixture(t)
		h := f.newHarness(t, `function run(a) { finish('reflex only outcome'); }`)
		h.executor.cfg.Decider = nil
		h.runner.Complete = func(context.Context, reflex.Outcome) (bool, error) { return true, nil }
		h.runner.Apply = h.recordOutcome

		h.run(t, f.dec, f.project)

		if got := h.fallbackCalls.Load(); got != 0 {
			t.Fatalf("LLM explore fallback = %d, want 0", got)
		}
		if got := h.execCalls.Load(); got != 0 {
			t.Fatalf("sandbox exec calls = %d, want 0", got)
		}
		if got := h.applyCalls.Load(); got != 1 {
			t.Fatalf("Apply calls = %d, want 1", got)
		}
		stored, err := f.store.Get(f.ctx, "r1")
		if err != nil {
			t.Fatalf("Get reflex: %v", err)
		}
		if stored.Hits != 1 {
			t.Fatalf("hit_count = %d, want 1", stored.Hits)
		}
	})

	t.Run("both", func(t *testing.T) {
		client, p := exploreGateFixture("")
		decider := &v3PointDecider{}
		store := &countingClaimStore{}
		d := New(Config{Decider: decider, ClaimStore: store}, client, nil)

		planDec, ok := mustPlan(t, d, p)
		if !ok || planDec.TaskType != worker.TaskExplore {
			t.Fatalf("an allowed intent must explore, got ok=%v decision=%+v", ok, planDec)
		}
		if got := store.saveCount(); got != 1 {
			t.Fatalf("plan claims recorded = %d, want 1", got)
		}
		if got := decider.count(decision.PointPlan); got != 1 {
			t.Fatalf("plan judgments = %d, want 1", got)
		}

		f := newReflexFixture(t)
		h := f.newHarness(t, `function run(a) {
			execute({name: 'bash', arguments: {command: 'probe'}});
			finish('both flags active');
		}`)
		h.executor.cfg.Decider = decider
		h.runner.ApplyBinder = NewReflexApply(f.client)

		h.run(t, f.dec, f.project)

		if got := h.fallbackCalls.Load(); got != 0 {
			t.Fatalf("LLM explore fallback = %d, want 0 (no double decision)", got)
		}
		if got := h.driver.executes.Load(); got != 0 {
			t.Fatalf("worker Execute ran %d times, want 0", got)
		}
		stored, err := f.store.Get(f.ctx, "r1")
		if err != nil {
			t.Fatalf("Get reflex: %v", err)
		}
		if stored.Hits != 1 {
			t.Fatalf("hit_count = %d, want 1", stored.Hits)
		}
		// Both features are active, but the reflex path never re-judges a plan:
		// the plan point stays at exactly the one planner call above.
		if got := decider.count(decision.PointPlan); got != 1 {
			t.Fatalf("plan judgments after the reflex hit = %d, want 1 (no double decision)", got)
		}
		if got := decider.count(decision.PointBinding); got != 1 {
			t.Fatalf("binding judgments = %d, want 1", got)
		}
		if got := decider.count(decision.PointCompletion); got != 1 {
			t.Fatalf("completion judgments = %d, want 1", got)
		}
	})
}

// TestKillSwitchImmediateFallback pins the config-level kill switch: once a
// lane is rebuilt with Reflex=nil, the next explore task takes the LLM path and
// the reflex catalog is not consulted for a hit. The in-flight task is not
// affected; "immediate" means the next task under the new config.
func TestKillSwitchImmediateFallback(t *testing.T) {
	f := newReflexFixture(t)
	h := f.newHarness(t, `function run(a) {
		execute({name: 'bash', arguments: {command: 'probe'}});
		finish('healthy reflex hit');
	}`)
	counting := &countingMatcher{inner: reflex.NewMatcher(f.store), store: f.store}
	h.runner.Matcher = counting
	h.runner.ApplyBinder = NewReflexApply(f.client)

	// One observed hit with the healthy reflex.
	h.run(t, f.dec, f.project)
	if got := h.fallbackCalls.Load(); got != 0 {
		t.Fatalf("LLM explore fallback = %d, want 0 before the kill switch", got)
	}
	if got := counting.calls.Load(); got != 1 {
		t.Fatalf("reflex matcher calls = %d, want 1 before the kill switch", got)
	}
	stored, err := f.store.Get(f.ctx, "r1")
	if err != nil {
		t.Fatalf("Get reflex: %v", err)
	}
	if stored.Hits != 1 || stored.Status != "active" {
		t.Fatalf("reflex after the hit = hits %d status %q, want 1/active", stored.Hits, stored.Status)
	}

	// Next lane: same store and signature, Reflex=nil.
	var llmCalls atomic.Int32
	llmDriver := &reflexCountingDriver{fakeDriver: newFakeDriver("agent", worker.TaskExplore)}
	next := newExecutor(executorConfig(4, 4, 4), f.client,
		executorTestRegistry(t, llmDriver), nil,
		executorDeps{
			exploreWithOptions: func(context.Context, graphserver.Client, worker.Driver, runtime.SandboxRuntime, graph.Project, string, tasks.ExploreOptions) error {
				llmCalls.Add(1)
				return nil
			},
		})
	if !next.Start(context.Background(), f.dec, f.project) {
		t.Fatal("the reflex-disabled executor rejected the explore decision")
	}
	next.Wait()

	if got := llmCalls.Load(); got != 1 {
		t.Fatalf("LLM explore path calls after the kill switch = %d, want 1", got)
	}
	if got := counting.calls.Load(); got != 1 {
		t.Fatalf("reflex matcher calls after the kill switch = %d, want 1 (catalog must not be consulted)", got)
	}
	stored, err = f.store.Get(f.ctx, "r1")
	if err != nil {
		t.Fatalf("Get reflex after the kill switch: %v", err)
	}
	if stored.Hits != 1 {
		t.Fatalf("hit_count after the kill switch = %d, want 1", stored.Hits)
	}
}

// TestReflexObservability pins the structured reflex logs on the hit, fail and
// quarantine paths.
func TestReflexObservability(t *testing.T) {
	t.Run("hit", func(t *testing.T) {
		f := newReflexFixture(t)
		h := f.newHarness(t, `function run(a) {
			execute({name: 'bash', arguments: {command: 'probe'}});
			finish('observable hit');
		}`)
		logs := &logCapture{}
		h.executor.cfg.Logf = logs.logf
		h.runner.ApplyBinder = NewReflexApply(f.client)

		h.run(t, f.dec, f.project)

		logs.require(t, "outcome=hit", "reflex_id=r1", "version=1",
			"signature="+f.sig, "intent_id="+f.intentID)
	})

	t.Run("fail", func(t *testing.T) {
		f := newReflexFixture(t)
		h := f.newHarness(t, `function run(a) { throw new Error('boom'); }`)
		logs := &logCapture{}
		h.executor.cfg.Logf = logs.logf
		h.runner.Apply = h.recordOutcome

		h.run(t, f.dec, f.project)

		logs.require(t, "outcome=fail", "reflex_id=r1", "version=1",
			"signature="+f.sig, "intent_id="+f.intentID)
	})

	t.Run("quarantine", func(t *testing.T) {
		f := newReflexFixture(t)
		h := f.newHarness(t, `function run(a) { throw new Error('boom'); }`)
		logs := &logCapture{}
		h.executor.cfg.Logf = logs.logf
		h.runner.Apply = h.recordOutcome

		for i := 0; i < reflexQuarantineThreshold; i++ {
			h.run(t, f.dec, f.project)
		}

		logs.require(t, "outcome=quarantine", "reflex_id=r1", "version=1",
			"signature="+f.sig, "intent_id="+f.intentID,
			"status_reason=consecutive_failures")
	})
}

// TestPlannerObservability pins the structured plan log: task type, claim id,
// signature, model, threshold and decision on one line.
func TestPlannerObservability(t *testing.T) {
	client, p := exploreGateFixture("")
	decider := &fakeDecider{result: decision.Result{Choice: "accept", Confidence: 0.95, Model: "jev"}}
	logs := &logCapture{}
	d := New(Config{Decider: decider, Logf: logs.logf}, client, nil)

	if _, ok := mustPlan(t, d, p); !ok {
		t.Fatal("expected the allowed intent to be planned")
	}

	logs.require(t, "task_type=explore", "claim_id=p1:plan:i001", "signature=",
		"model=jev", "threshold=0.9", "decision=allow")
}
