package dispatch

import (
	"context"
	"errors"
	"fmt"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"AIxVuln/decision"
	"AIxVuln/dispatch/runtime"
	"AIxVuln/dispatch/tasks"
	"AIxVuln/dispatch/worker"
	"AIxVuln/evidence"
	"AIxVuln/graph"
	"AIxVuln/graphserver"
	"AIxVuln/reflex"
)

// --- fakes -----------------------------------------------------------------

// reflexPointDecider answers the two executor-built judgement points. Binding
// defaults to allow; completion defaults to a confident done. Tests override
// either to pin a branch.
type reflexPointDecider struct {
	mu         sync.Mutex
	claims     []decision.Claim
	binding    string
	bindingErr error
	completion *decision.Result
}

func (d *reflexPointDecider) Judge(ctx context.Context, claim decision.Claim) (decision.Result, error) {
	d.mu.Lock()
	d.claims = append(d.claims, claim)
	d.mu.Unlock()

	switch claim.Point {
	case decision.PointBinding:
		if d.bindingErr != nil {
			return decision.Result{}, d.bindingErr
		}
		choice := d.binding
		if choice == "" {
			choice = "allow"
		}
		return decision.Result{Choice: choice, Confidence: 0.99}, nil
	case decision.PointCompletion:
		if d.completion != nil {
			return *d.completion, nil
		}
		return decision.Result{Bool: true, Confidence: 0.99}, nil
	default:
		return decision.Result{Choice: "defer", Confidence: 0.99}, nil
	}
}

func (d *reflexPointDecider) claimsFor(point decision.Point) []decision.Claim {
	d.mu.Lock()
	defer d.mu.Unlock()
	var out []decision.Claim
	for _, c := range d.claims {
		if c.Point == point {
			out = append(out, c)
		}
	}
	return out
}

// reflexCountingDriver records whether the LLM/worker explore path was reached.
type reflexCountingDriver struct {
	*fakeDriver
	executes atomic.Int32
}

func (d *reflexCountingDriver) Execute(context.Context, worker.Task) (worker.Result, error) {
	d.executes.Add(1)
	return worker.Result{Accepted: true, Description: "llm explore"}, nil
}

// --- fixture ---------------------------------------------------------------

type reflexFixture struct {
	ctx      context.Context
	gstore   *graph.Store
	client   graphserver.Client
	store    *reflex.Store
	project  graph.Project
	intentID string
	sig      string
	stats    graphStats
	dec      Decision
}

func newReflexFixture(t *testing.T) *reflexFixture {
	t.Helper()
	ctx := context.Background()
	dir := t.TempDir()

	gstore, err := graph.Open(filepath.Join(dir, "graph.db"))
	if err != nil {
		t.Fatalf("graph.Open: %v", err)
	}
	t.Cleanup(func() { _ = gstore.Close() })

	project, err := gstore.CreateProject(ctx, graph.Project{
		ID:     "p1",
		Title:  "reflex test",
		Origin: "/tmp/patch.diff",
		Goal:   "verify the fix",
	})
	if err != nil {
		t.Fatalf("CreateProject: %v", err)
	}
	intent, err := gstore.DeclareIntent(ctx, project.ID, graph.Node{
		Type:    "gap",
		Content: "probe the target",
		From:    []string{"origin"},
		Creator: "reason",
	})
	if err != nil {
		t.Fatalf("DeclareIntent: %v", err)
	}

	stats := graphStats{
		FactCount:       3,
		HintCount:       0,
		OrdinaryIntents: 1,
		OpenIntents:     1,
		OpenIntentsList: []openIntent{{ID: intent.ID, Type: "gap", Content: "probe the target"}},
	}
	sig := exploreReflexSignature(stats, stats.OpenIntentsList[0])

	reflexStore, err := reflex.OpenStore(filepath.Join(dir, "reflex.db"))
	if err != nil {
		t.Fatalf("reflex.OpenStore: %v", err)
	}
	t.Cleanup(func() { _ = reflexStore.Close() })

	return &reflexFixture{
		ctx:      ctx,
		gstore:   gstore,
		client:   graphserver.NewLocalClient(gstore),
		store:    reflexStore,
		project:  project,
		intentID: intent.ID,
		sig:      sig,
		stats:    stats,
		dec: Decision{
			ProjectID:  project.ID,
			TaskType:   worker.TaskExplore,
			IntentID:   intent.ID,
			WorkerName: "agent",
			stats:      stats,
		},
	}
}

// exploreReflexSignature mirrors the executor's structural signature exactly so
// a test that stores a reflex under it is an independent pin of the formula.
func exploreReflexSignature(stats graphStats, intent openIntent) string {
	return decision.Signature("explore", decision.Features{
		FactCount:   stats.FactCount,
		IntentCount: stats.OrdinaryIntents,
		OpenIntents: stats.OpenIntents,
		IntentClass: intent.Type,
		HintDigest:  fmt.Sprintf("hints=%d", stats.HintCount),
	})
}

func (f *reflexFixture) saveReflex(t *testing.T, id, source string) {
	t.Helper()
	if err := f.store.Save(f.ctx, reflex.Reflex{
		ID:         id,
		Name:       id,
		Signature:  f.sig,
		Language:   "js",
		Entry:      "run",
		ArgsSchema: `{"type":"object"}`,
		Source:     source,
		Version:    1,
		Status:     "active",
		Confidence: 1,
	}); err != nil {
		t.Fatalf("Save reflex: %v", err)
	}
}

func (f *reflexFixture) factCount(t *testing.T) int {
	t.Helper()
	nodes, err := f.gstore.Nodes(f.ctx, f.project.ID)
	if err != nil {
		t.Fatalf("Nodes: %v", err)
	}
	count := 0
	for _, n := range nodes {
		if n.Kind == "fact" {
			count++
		}
	}
	return count
}

// --- harness ---------------------------------------------------------------

type reflexHarness struct {
	runner        *ReflexRunner
	executor      *Executor
	driver        *reflexCountingDriver
	decider       *reflexPointDecider
	execCalls     atomic.Int32
	fallbackCalls atomic.Int32
	applyCalls    atomic.Int32
	applied       []reflex.Outcome
}

func (f *reflexFixture) newHarness(t *testing.T, source string) *reflexHarness {
	t.Helper()
	h := &reflexHarness{decider: &reflexPointDecider{}}
	h.driver = &reflexCountingDriver{fakeDriver: newFakeDriver("agent", worker.TaskExplore)}
	f.saveReflex(t, "r1", source)

	h.runner = &ReflexRunner{
		Runtime: &reflex.Runtime{
			DefaultTimeout: 2 * time.Second,
			Exec: func(ctx context.Context, projectID, command, workdir string, timeout time.Duration) (string, string, int, error) {
				h.execCalls.Add(1)
				return "reflex observed output\n", "", 0, nil
			},
		},
		Matcher: reflex.NewMatcher(f.store),
		SandboxID: func(context.Context, string) (string, error) {
			return "sandbox-1", nil
		},
		Workdir: t.TempDir(),
	}

	cfg := executorConfig(4, 4, 4)
	cfg.Reflex = h.runner
	cfg.Decider = h.decider

	deps := executorDeps{
		exploreWithOptions: func(context.Context, graphserver.Client, worker.Driver, runtime.SandboxRuntime, graph.Project, string, tasks.ExploreOptions) error {
			h.fallbackCalls.Add(1)
			return nil
		},
	}
	h.executor = newExecutor(cfg, f.client, executorTestRegistry(t, h.driver), nil, deps)
	return h
}

func (h *reflexHarness) run(t *testing.T, dec Decision, p graph.Project) {
	t.Helper()
	if !h.executor.Start(context.Background(), dec, p) {
		t.Fatal("executor.Start rejected the decision")
	}
	h.executor.Wait()
}

func (h *reflexHarness) recordOutcome(_ context.Context, _ graph.Project, out reflex.Outcome) error {
	h.applyCalls.Add(1)
	h.applied = append(h.applied, out)
	return nil
}

// --- tests -----------------------------------------------------------------

// TestReflexHitSkipsLLM is the core short-circuit: a matching active reflex
// runs the real goja runtime, writes graph state through the real apply
// function, and never reaches the worker / LLM explore path.
func TestReflexHitSkipsLLM(t *testing.T) {
	f := newReflexFixture(t)
	h := f.newHarness(t, `function run(a) {
		execute({name: 'bash', arguments: {command: 'probe'}});
		finish('reflex found the marker');
	}`)
	before := f.factCount(t)
	h.runner.ApplyBinder = NewReflexApply(f.client)

	h.run(t, f.dec, f.project)

	if got := h.fallbackCalls.Load(); got != 0 {
		t.Fatalf("LLM explore fallback ran %d times, want 0", got)
	}
	if got := h.driver.executes.Load(); got != 0 {
		t.Fatalf("worker Execute ran %d times, want 0", got)
	}
	if got := h.execCalls.Load(); got != 1 {
		t.Fatalf("sandbox exec calls = %d, want 1", got)
	}

	intent, err := f.gstore.GetNode(f.ctx, f.project.ID, f.intentID)
	if err != nil {
		t.Fatalf("GetNode(intent): %v", err)
	}
	if intent.To == nil {
		t.Fatal("reflex success did not conclude the intent")
	}
	// The conclusion fact (intent.To) must be the only new fact and must carry
	// the parseable evidence block itself.
	concluded, err := f.gstore.GetNode(f.ctx, f.project.ID, *intent.To)
	if err != nil {
		t.Fatalf("GetNode(conclusion): %v", err)
	}
	rec, found, err := evidence.Parse(concluded.Content)
	if err != nil || !found {
		t.Fatalf("evidence.Parse(conclusion) = %+v/%v/%v, want the evidence block", rec, found, err)
	}
	if rec.Command != "probe" || rec.SandboxID != "sandbox-1" || rec.OutputHash == "" {
		t.Fatalf("evidence record = %+v, want the sandbox probe with a hash", rec)
	}
	if after := f.factCount(t); after != before+1 {
		t.Fatalf("fact count after the hit = %d, want %d (exactly the conclusion)", after, before+1)
	}

	stored, err := f.store.Get(f.ctx, "r1")
	if err != nil {
		t.Fatalf("Get reflex: %v", err)
	}
	if stored.Hits != 1 || stored.Fails != 0 {
		t.Fatalf("reflex counters = hits %d fails %d, want 1/0", stored.Hits, stored.Fails)
	}
	runs, err := f.store.ListRuns(f.ctx, "r1")
	if err != nil {
		t.Fatalf("ListRuns: %v", err)
	}
	if len(runs) != 1 || !runs[0].Success || runs[0].EvidenceHash == "" {
		t.Fatalf("reflex_runs = %+v, want one successful run with evidence", runs)
	}
	if runs[0].EvidenceHash != rec.OutputHash {
		t.Fatalf("run evidence hash = %q, want the concluded block's %q", runs[0].EvidenceHash, rec.OutputHash)
	}
}

// TestReflexFailureFallsBack pins a run error: it is recorded once, counted as
// one failure, and control falls back to the normal explore runner.
func TestReflexFailureFallsBack(t *testing.T) {
	f := newReflexFixture(t)
	h := f.newHarness(t, `function run(a) { throw new Error('boom'); }`)
	h.runner.Apply = h.recordOutcome

	h.run(t, f.dec, f.project)

	if got := h.fallbackCalls.Load(); got != 1 {
		t.Fatalf("LLM fallback = %d, want 1", got)
	}
	if got := h.applyCalls.Load(); got != 0 {
		t.Fatalf("Apply ran %d times after a run error, want 0", got)
	}
	stored, err := f.store.Get(f.ctx, "r1")
	if err != nil {
		t.Fatalf("Get reflex: %v", err)
	}
	if stored.Fails != 1 {
		t.Fatalf("fail_count = %d, want 1", stored.Fails)
	}
	runs, err := f.store.ListRuns(f.ctx, "r1")
	if err != nil {
		t.Fatalf("ListRuns: %v", err)
	}
	if len(runs) != 1 || runs[0].Success || !strings.Contains(runs[0].Error, "boom") {
		t.Fatalf("reflex_runs = %+v, want one failed run carrying the error", runs)
	}
}

// TestReflexQuarantinesAfterThreeFailures pins the consecutive-failure limit:
// after three failures the reflex is quarantined and the next tick misses it.
func TestReflexQuarantinesAfterThreeFailures(t *testing.T) {
	f := newReflexFixture(t)
	h := f.newHarness(t, `function run(a) { throw new Error('boom'); }`)
	h.runner.Apply = h.recordOutcome

	for i := 0; i < 3; i++ {
		h.run(t, f.dec, f.project)
	}
	stored, err := f.store.Get(f.ctx, "r1")
	if err != nil {
		t.Fatalf("Get reflex: %v", err)
	}
	if stored.Status != "quarantined" || stored.Fails != 3 {
		t.Fatalf("reflex = status %q fails %d, want quarantined/3", stored.Status, stored.Fails)
	}

	h.run(t, f.dec, f.project)
	if got := h.fallbackCalls.Load(); got != 4 {
		t.Fatalf("LLM fallback = %d, want 4 (the quarantined reflex must miss)", got)
	}
	runs, err := f.store.ListRuns(f.ctx, "r1")
	if err != nil {
		t.Fatalf("ListRuns: %v", err)
	}
	if len(runs) != 3 {
		t.Fatalf("reflex_runs = %d, want 3 (a quarantined miss writes nothing)", len(runs))
	}
}

// TestReflexNoDoubleWrite covers the dangerous partial-write case: an Apply
// error must not fall back to the LLM, and a retried Apply must be a no-op
// because the intent claim already exists.
func TestReflexNoDoubleWrite(t *testing.T) {
	f := newReflexFixture(t)
	h := f.newHarness(t, `function run(a) {
		execute({name: 'bash', arguments: {command: 'probe'}});
		finish('reflex found the marker');
	}`)

	var bound reflex.ApplyFunc
	var outcome reflex.Outcome
	h.runner.ApplyBinder = func(worker, reflexID, intentID string) reflex.ApplyFunc {
		bound = NewReflexApply(f.client)(worker, reflexID, intentID)
		return func(ctx context.Context, p graph.Project, out reflex.Outcome) error {
			h.applyCalls.Add(1)
			outcome = out
			if err := bound(ctx, p, out); err != nil {
				return err
			}
			return errors.New("simulated post-write failure")
		}
	}

	h.run(t, f.dec, f.project)

	if got := h.fallbackCalls.Load(); got != 0 {
		t.Fatalf("LLM fallback = %d after an Apply error, want 0 (no double write)", got)
	}
	if got := h.applyCalls.Load(); got != 1 {
		t.Fatalf("Apply calls = %d, want 1", got)
	}
	before := f.factCount(t)
	if err := bound(context.Background(), f.project, outcome); !errors.Is(err, reflex.ErrAlreadyClaimed) {
		t.Fatalf("bound Apply retry = %v, want reflex.ErrAlreadyClaimed", err)
	}
	if after := f.factCount(t); after != before {
		t.Fatalf("facts after retry = %d, want %d (a second Apply must not write)", after, before)
	}
}

// TestReflexConcurrentStartsRunOnce pins the in-process reservation: when two
// executor starts race for the same open intent, the reflex program and the
// apply run exactly once and the winner writes the only fact. A duplicate
// explore decision must not produce a second run or a false hit.
func TestReflexConcurrentStartsRunOnce(t *testing.T) {
	f := newReflexFixture(t)
	h := f.newHarness(t, `function run(a) {
		execute({name: 'bash', arguments: {command: 'probe'}});
		finish('reflex found the marker');
	}`)

	entered := make(chan struct{})
	release := make(chan struct{})
	var enteredOnce sync.Once
	h.runner.Runtime.Exec = func(context.Context, string, string, string, time.Duration) (string, string, int, error) {
		h.execCalls.Add(1)
		enteredOnce.Do(func() { close(entered) })
		<-release
		return "reflex observed output\n", "", 0, nil
	}

	var applies atomic.Int32
	h.runner.ApplyBinder = func(worker, reflexID, intentID string) reflex.ApplyFunc {
		bound := NewReflexApply(f.client)(worker, reflexID, intentID)
		return func(ctx context.Context, p graph.Project, out reflex.Outcome) error {
			applies.Add(1)
			return bound(ctx, p, out)
		}
	}

	before := f.factCount(t)
	if !h.executor.Start(context.Background(), f.dec, f.project) {
		t.Fatal("first Start rejected the decision")
	}
	<-entered
	if !h.executor.Start(context.Background(), f.dec, f.project) {
		t.Fatal("second Start rejected the decision")
	}
	// The second run must return immediately because the reservation is held.
	// Once its in-flight count is gone, the duplicate has fully backed off.
	deadline := time.Now().Add(5 * time.Second)
	for h.executor.InFlight() > 1 && time.Now().Before(deadline) {
		time.Sleep(time.Millisecond)
	}
	if got := h.executor.InFlight(); got != 1 {
		close(release)
		h.executor.Wait()
		t.Fatalf("in-flight after the duplicate start = %d, want 1 (the duplicate must not run)", got)
	}
	close(release)
	h.executor.Wait()

	if got := h.execCalls.Load(); got != 1 {
		t.Fatalf("sandbox exec calls = %d, want 1 (Runtime.Run once)", got)
	}
	if got := applies.Load(); got != 1 {
		t.Fatalf("Apply calls = %d, want 1", got)
	}
	if got := h.driver.executes.Load(); got != 0 {
		t.Fatalf("worker Execute ran %d times, want 0", got)
	}
	if got := h.fallbackCalls.Load(); got != 0 {
		t.Fatalf("LLM fallback = %d, want 0", got)
	}
	stored, err := f.store.Get(f.ctx, "r1")
	if err != nil {
		t.Fatalf("Get reflex: %v", err)
	}
	if stored.Hits != 1 {
		t.Fatalf("hit_count = %d, want 1", stored.Hits)
	}
	runs, err := f.store.ListRuns(f.ctx, "r1")
	if err != nil {
		t.Fatalf("ListRuns: %v", err)
	}
	if len(runs) != 1 || !runs[0].Success {
		t.Fatalf("reflex_runs = %+v, want exactly one successful run", runs)
	}
	if after := f.factCount(t); after != before+1 {
		t.Fatalf("fact count = %d, want %d (exactly one conclusion)", after, before+1)
	}
}

// TestReflexPreClaimedIntentBacksOff pins the pre-run graph claim: if another
// worker already holds the intent, the reflex does no work, records nothing,
// and reports the decision handled (the holder owns the intent).
func TestReflexPreClaimedIntentBacksOff(t *testing.T) {
	f := newReflexFixture(t)
	h := f.newHarness(t, `function run(a) {
		execute({name: 'bash', arguments: {command: 'probe'}});
		finish('reflex found the marker');
	}`)
	h.runner.ApplyBinder = NewReflexApply(f.client)

	if _, err := f.client.ClaimIntent(f.ctx, f.project.ID, f.intentID, "other-worker", time.Minute); err != nil {
		t.Fatalf("pre-claim intent: %v", err)
	}
	before := f.factCount(t)

	h.run(t, f.dec, f.project)

	if got := h.fallbackCalls.Load(); got != 0 {
		t.Fatalf("LLM fallback = %d, want 0 (the intent is held by another worker)", got)
	}
	if got := h.execCalls.Load(); got != 0 {
		t.Fatalf("sandbox exec calls = %d, want 0 (claim happens before Runtime.Run)", got)
	}
	if got := h.driver.executes.Load(); got != 0 {
		t.Fatalf("worker Execute ran %d times, want 0", got)
	}
	stored, err := f.store.Get(f.ctx, "r1")
	if err != nil {
		t.Fatalf("Get reflex: %v", err)
	}
	if stored.Hits != 0 || stored.Fails != 0 {
		t.Fatalf("reflex counters = hits %d fails %d, want 0/0", stored.Hits, stored.Fails)
	}
	runs, err := f.store.ListRuns(f.ctx, "r1")
	if err != nil {
		t.Fatalf("ListRuns: %v", err)
	}
	if len(runs) != 0 {
		t.Fatalf("reflex_runs = %+v, want none (a claim conflict is not a run)", runs)
	}
	if after := f.factCount(t); after != before {
		t.Fatalf("fact count = %d, want %d (a losing writer writes nothing)", after, before)
	}
	intent, err := f.gstore.GetNode(f.ctx, f.project.ID, f.intentID)
	if err != nil {
		t.Fatalf("GetNode(intent): %v", err)
	}
	if intent.State != "claimed" || intent.Worker != "other-worker" {
		t.Fatalf("intent = state %q worker %q, want the other worker's claim intact", intent.State, intent.Worker)
	}
}

// TestReflexConcludeConflictRecordsFailure pins the lost-claim contract: when
// the conclude returns a conflict, the run is recorded as success=0, the reflex
// is neither credited nor failed, the claim is released, and there is no LLM
// fallback in the same tick.
func TestReflexConcludeConflictRecordsFailure(t *testing.T) {
	f := newReflexFixture(t)
	h := f.newHarness(t, `function run(a) {
		execute({name: 'bash', arguments: {command: 'probe'}});
		finish('reflex found the marker');
	}`)
	h.runner.ApplyBinder = func(string, string, string) reflex.ApplyFunc {
		return func(context.Context, graph.Project, reflex.Outcome) error {
			h.applyCalls.Add(1)
			return fmt.Errorf("simulated lost claim: %w", reflex.ErrAlreadyClaimed)
		}
	}

	before := f.factCount(t)
	h.run(t, f.dec, f.project)

	if got := h.fallbackCalls.Load(); got != 0 {
		t.Fatalf("LLM fallback = %d, want 0", got)
	}
	if got := h.applyCalls.Load(); got != 1 {
		t.Fatalf("Apply calls = %d, want 1", got)
	}
	if got := h.execCalls.Load(); got != 1 {
		t.Fatalf("sandbox exec calls = %d, want 1", got)
	}
	stored, err := f.store.Get(f.ctx, "r1")
	if err != nil {
		t.Fatalf("Get reflex: %v", err)
	}
	if stored.Hits != 0 || stored.Fails != 0 || stored.Status != "active" {
		t.Fatalf("reflex = hits %d fails %d status %q, want 0/0/active", stored.Hits, stored.Fails, stored.Status)
	}
	runs, err := f.store.ListRuns(f.ctx, "r1")
	if err != nil {
		t.Fatalf("ListRuns: %v", err)
	}
	if len(runs) != 1 || runs[0].Success || runs[0].Error != "claim conflict" {
		t.Fatalf("reflex_runs = %+v, want one failed claim-conflict run", runs)
	}
	if after := f.factCount(t); after != before {
		t.Fatalf("fact count = %d, want %d", after, before)
	}
	intent, err := f.gstore.GetNode(f.ctx, f.project.ID, f.intentID)
	if err != nil {
		t.Fatalf("GetNode(intent): %v", err)
	}
	if intent.State != "open" || intent.Worker != "" {
		t.Fatalf("intent = state %q worker %q, want released/open", intent.State, intent.Worker)
	}
}

// TestReflexClaimsIntentBeforeRun pins the cross-tick guard: while Runtime.Run
// is blocked, the graph intent is claimed by reflex:<id>, so a separate
// LLM-only executor on the same intent cannot start the explore task. Unblocking
// yields exactly one fact and one hit.
func TestReflexClaimsIntentBeforeRun(t *testing.T) {
	f := newReflexFixture(t)
	h := f.newHarness(t, `function run(a) {
		execute({name: 'bash', arguments: {command: 'probe'}});
		finish('reflex found the marker');
	}`)
	h.runner.ApplyBinder = NewReflexApply(f.client)

	entered := make(chan struct{})
	release := make(chan struct{})
	var enteredOnce sync.Once
	h.runner.Runtime.Exec = func(context.Context, string, string, string, time.Duration) (string, string, int, error) {
		h.execCalls.Add(1)
		enteredOnce.Do(func() { close(entered) })
		<-release
		return "reflex observed output\n", "", 0, nil
	}

	before := f.factCount(t)
	if !h.executor.Start(context.Background(), f.dec, f.project) {
		t.Fatal("reflex Start rejected the decision")
	}
	<-entered

	intent, err := f.gstore.GetNode(f.ctx, f.project.ID, f.intentID)
	if err != nil {
		t.Fatalf("GetNode(intent): %v", err)
	}
	if intent.State != "claimed" || intent.Worker != "reflex:r1" {
		t.Fatalf("intent while the reflex runs = state %q worker %q, want claimed by reflex:r1",
			intent.State, intent.Worker)
	}

	// A second, LLM-only executor on the same intent must lose the claim and
	// return without ever reaching the worker driver.
	llmExec := newExecutor(executorConfig(4, 4, 4), f.client,
		executorTestRegistry(t, h.driver), nil, executorDeps{})
	if !llmExec.Start(context.Background(), f.dec, f.project) {
		t.Fatal("LLM Start rejected the decision")
	}
	llmExec.Wait()
	if got := h.driver.executes.Load(); got != 0 {
		t.Fatalf("worker Execute ran %d times while the reflex held the claim, want 0", got)
	}

	close(release)
	h.executor.Wait()

	if got := h.execCalls.Load(); got != 1 {
		t.Fatalf("sandbox exec calls = %d, want 1", got)
	}
	if after := f.factCount(t); after != before+1 {
		t.Fatalf("fact count = %d, want %d (exactly one conclusion)", after, before+1)
	}
	stored, err := f.store.Get(f.ctx, "r1")
	if err != nil {
		t.Fatalf("Get reflex: %v", err)
	}
	if stored.Hits != 1 {
		t.Fatalf("hit_count = %d, want 1", stored.Hits)
	}
}

// TestReflexDeferReleasesIntent pins the non-writing path: a deferred binding
// releases the graph claim so the LLM runner can take the intent in the same
// tick, and no fact is written.
func TestReflexDeferReleasesIntent(t *testing.T) {
	f := newReflexFixture(t)
	h := f.newHarness(t, `function run(a) {
		execute({name: 'bash', arguments: {command: 'probe'}});
		finish('should not run');
	}`)
	h.decider.binding = "defer"
	h.runner.ApplyBinder = NewReflexApply(f.client)

	before := f.factCount(t)
	h.run(t, f.dec, f.project)

	if got := h.execCalls.Load(); got != 0 {
		t.Fatalf("sandbox exec calls = %d, want 0", got)
	}
	if got := h.fallbackCalls.Load(); got != 1 {
		t.Fatalf("LLM fallback = %d, want 1", got)
	}
	intent, err := f.gstore.GetNode(f.ctx, f.project.ID, f.intentID)
	if err != nil {
		t.Fatalf("GetNode(intent): %v", err)
	}
	if intent.State != "open" || intent.Worker != "" {
		t.Fatalf("intent after defer = state %q worker %q, want released/open", intent.State, intent.Worker)
	}
	if after := f.factCount(t); after != before {
		t.Fatalf("fact count = %d, want %d (a defer writes nothing)", after, before)
	}
	runs, err := f.store.ListRuns(f.ctx, "r1")
	if err != nil {
		t.Fatalf("ListRuns: %v", err)
	}
	if len(runs) != 1 || runs[0].Success || runs[0].Error != "defer" {
		t.Fatalf("reflex_runs = %+v, want one defer run", runs)
	}
}

// TestReflexParityMismatchQuarantines pins the immediate quarantine on a
// parity mismatch and the absence of an LLM fallback.
func TestReflexParityMismatchQuarantines(t *testing.T) {
	f := newReflexFixture(t)
	h := f.newHarness(t, `function run(a) {
		execute({name: 'bash', arguments: {command: 'probe'}});
		finish('reflex found the marker');
	}`)
	h.runner.Apply = func(context.Context, graph.Project, reflex.Outcome) error {
		h.applyCalls.Add(1)
		return fmt.Errorf("replay parity failed: %w", reflex.ErrParityMismatch)
	}

	h.run(t, f.dec, f.project)

	stored, err := f.store.Get(f.ctx, "r1")
	if err != nil {
		t.Fatalf("Get reflex: %v", err)
	}
	if stored.Status != "quarantined" {
		t.Fatalf("status = %q, want quarantined on the first parity mismatch", stored.Status)
	}
	if got := h.fallbackCalls.Load(); got != 0 {
		t.Fatalf("LLM fallback = %d, want 0", got)
	}
	runs, err := f.store.ListRuns(f.ctx, "r1")
	if err != nil {
		t.Fatalf("ListRuns: %v", err)
	}
	if len(runs) != 1 || runs[0].Success || runs[0].Parity != "mismatch" {
		t.Fatalf("reflex_runs = %+v, want one failed run with parity=mismatch", runs)
	}
}

// TestReflexRespectsStop verifies that Outcome.Stop reaches Apply unchanged and
// the executor stops without scheduling anything else.
func TestReflexRespectsStop(t *testing.T) {
	f := newReflexFixture(t)
	h := f.newHarness(t, `function run(a) {
		execute({name: 'bash', arguments: {command: 'probe'}});
		stop();
	}`)
	h.runner.Apply = func(_ context.Context, _ graph.Project, out reflex.Outcome) error {
		h.applyCalls.Add(1)
		h.applied = append(h.applied, out)
		return nil
	}

	h.run(t, f.dec, f.project)

	if got := h.fallbackCalls.Load(); got != 0 {
		t.Fatalf("LLM fallback = %d, want 0", got)
	}
	if got := h.applyCalls.Load(); got != 1 {
		t.Fatalf("Apply calls = %d, want 1", got)
	}
	if !h.applied[0].Stop {
		t.Fatal("Apply did not receive Stop=true")
	}
	if h.applied[0].Evidence.OutputHash == "" {
		t.Fatal("Apply did not receive the execution evidence")
	}
}

// TestBindingJudgeDefersBeforeAnyExec pins the binding gate: a defer verdict
// aborts before any tool call, records a defer run, and falls back.
func TestBindingJudgeDefersBeforeAnyExec(t *testing.T) {
	f := newReflexFixture(t)
	h := f.newHarness(t, `function run(a) {
		execute({name: 'bash', arguments: {command: 'probe'}});
		finish('should not run');
	}`)
	h.decider.binding = "defer"
	h.runner.Apply = h.recordOutcome

	h.run(t, f.dec, f.project)

	if got := h.execCalls.Load(); got != 0 {
		t.Fatalf("sandbox exec calls = %d, want 0 before an allowed binding", got)
	}
	if got := h.applyCalls.Load(); got != 0 {
		t.Fatalf("Apply calls = %d, want 0", got)
	}
	if got := h.fallbackCalls.Load(); got != 1 {
		t.Fatalf("LLM fallback = %d, want 1", got)
	}
	stored, err := f.store.Get(f.ctx, "r1")
	if err != nil {
		t.Fatalf("Get reflex: %v", err)
	}
	if stored.Fails != 0 {
		t.Fatalf("fail_count = %d, want 0 (defer is not a failure)", stored.Fails)
	}
	runs, err := f.store.ListRuns(f.ctx, "r1")
	if err != nil {
		t.Fatalf("ListRuns: %v", err)
	}
	if len(runs) != 1 || runs[0].Success || runs[0].Error != "defer" {
		t.Fatalf("reflex_runs = %+v, want one run with error=defer", runs)
	}

	claims := h.decider.claimsFor(decision.PointBinding)
	if len(claims) != 1 {
		t.Fatalf("binding claims = %d, want 1", len(claims))
	}
	claim := claims[0]
	if claim.ID != f.project.ID+":"+f.intentID+":binding" ||
		claim.TaskType != "explore" || claim.Signature != f.sig ||
		!containsAll(claim.Options, "allow", "deny", "defer") ||
		claim.Features["tool"] != "bash" {
		t.Fatalf("binding claim = %+v, want the closed binding contract", claim)
	}
}

// TestCompletionJudgeGatesApply pins the completion gate on both outcomes.
func TestCompletionJudgeGatesApply(t *testing.T) {
	source := `function run(a) {
		execute({name: 'bash', arguments: {command: 'probe'}});
		finish('reflex found the marker');
	}`

	t.Run("rejected", func(t *testing.T) {
		f := newReflexFixture(t)
		h := f.newHarness(t, source)
		h.decider.completion = &decision.Result{Bool: false, Confidence: 0.99}
		h.runner.Apply = h.recordOutcome

		h.run(t, f.dec, f.project)

		if got := h.applyCalls.Load(); got != 0 {
			t.Fatalf("Apply calls = %d, want 0 when completion rejects", got)
		}
		if got := h.fallbackCalls.Load(); got != 1 {
			t.Fatalf("LLM fallback = %d, want 1", got)
		}
		stored, err := f.store.Get(f.ctx, "r1")
		if err != nil {
			t.Fatalf("Get reflex: %v", err)
		}
		if stored.Fails != 1 {
			t.Fatalf("fail_count = %d, want 1", stored.Fails)
		}
		runs, err := f.store.ListRuns(f.ctx, "r1")
		if err != nil {
			t.Fatalf("ListRuns: %v", err)
		}
		if len(runs) != 1 || runs[0].Success || !strings.Contains(runs[0].Error, "completion rejected") {
			t.Fatalf("reflex_runs = %+v, want one completion-rejected run", runs)
		}
		claims := h.decider.claimsFor(decision.PointCompletion)
		if len(claims) != 1 {
			t.Fatalf("completion claims = %d, want 1", len(claims))
		}
		claim := claims[0]
		if claim.ID != f.project.ID+":"+f.intentID+":completion" ||
			!containsAll(claim.Options, "done", "continue", "defer") ||
			claim.Signature != f.sig {
			t.Fatalf("completion claim = %+v, want the closed completion contract", claim)
		}
	})

	t.Run("accepted", func(t *testing.T) {
		f := newReflexFixture(t)
		h := f.newHarness(t, source)
		h.decider.completion = &decision.Result{Bool: true, Confidence: 0.99}
		h.runner.Apply = h.recordOutcome

		h.run(t, f.dec, f.project)

		if got := h.applyCalls.Load(); got != 1 {
			t.Fatalf("Apply calls = %d, want 1 when completion accepts", got)
		}
		if got := h.fallbackCalls.Load(); got != 0 {
			t.Fatalf("LLM fallback = %d, want 0", got)
		}
	})
}

// TestCompletionClaimIncludesTaskContext pins that the completion judge sees
// both the intent and the observed outcome. Without the task statement the
// judge cannot tell whether a concrete-looking fact actually answered it, and
// official System One noul probabilities collapse toward 0.5.
func TestCompletionClaimIncludesTaskContext(t *testing.T) {
	source := `function run(a) {
		execute({name: 'bash', arguments: {command: 'probe'}});
		finish('reflex found the marker');
	}`
	f := newReflexFixture(t)
	h := f.newHarness(t, source)
	h.runner.Apply = h.recordOutcome

	h.run(t, f.dec, f.project)

	claims := h.decider.claimsFor(decision.PointCompletion)
	if len(claims) != 1 {
		t.Fatalf("completion claims = %d, want 1", len(claims))
	}
	content := claims[0].Content
	if !strings.Contains(content, "probe the target") {
		t.Fatalf("completion claim content = %q, want the intent description", content)
	}
	if !strings.Contains(content, "reflex found the marker") {
		t.Fatalf("completion claim content = %q, want the observed outcome", content)
	}
}

// TestHintForcesReason pins the human-control rule: a new hint is a new
// situation for the planner, and the hint digest moves the reflex signature so
// a reflex learned without the hint cannot short-circuit the hinted state.
func TestHintForcesReason(t *testing.T) {
	ctx := context.Background()
	facts := append(originGoalFacts(), factFixture{"f001", "patch_profile"})
	client := &fakeClient{
		projects: []graph.Project{activeProject("p1", false)},
		exports:  map[string]string{"p1": projectExport(facts, 1, nil)},
	}
	d := New(Config{}, client, nil)
	d.lastReason["p1"] = lastReason{FactCount: len(facts), HintCount: 0}

	dec, ok, err := d.PlanProject(ctx, activeProject("p1", false))
	if err != nil {
		t.Fatalf("PlanProject: %v", err)
	}
	if !ok || dec.TaskType != worker.TaskReason {
		t.Fatalf("plan with a new hint = %+v/%v, want a reason decision", dec, ok)
	}
	if dec.Trigger != triggerNewHints {
		t.Fatalf("trigger = %q, want %q", dec.Trigger, triggerNewHints)
	}

	// A reflex learned on the no-hint signature must not match the hinted one.
	f := newReflexFixture(t)
	noHintSig := f.sig
	hintedStats := f.stats
	hintedStats.HintCount = 1
	hintedSig := exploreReflexSignature(hintedStats, hintedStats.OpenIntentsList[0])
	if hintedSig == noHintSig {
		t.Fatal("the hint digest did not change the reflex signature")
	}
	hintedDec := f.dec
	hintedDec.stats = hintedStats

	h := f.newHarness(t, `function run(a) { finish('should not run'); }`)
	h.runner.Apply = h.recordOutcome
	h.run(t, hintedDec, f.project)

	if got := h.fallbackCalls.Load(); got != 1 {
		t.Fatalf("LLM fallback = %d, want 1 when the hint makes the signature miss", got)
	}
	if got := h.execCalls.Load(); got != 0 {
		t.Fatalf("sandbox exec calls = %d, want 0 on a hint miss", got)
	}
	runs, err := f.store.ListRuns(f.ctx, "r1")
	if err != nil {
		t.Fatalf("ListRuns: %v", err)
	}
	if len(runs) != 0 {
		t.Fatalf("reflex_runs = %d, want 0 on a matcher miss", len(runs))
	}
}

func containsAll(values []string, wants ...string) bool {
	set := make(map[string]struct{}, len(values))
	for _, v := range values {
		set[v] = struct{}{}
	}
	for _, want := range wants {
		if _, ok := set[want]; !ok {
			return false
		}
	}
	return true
}
