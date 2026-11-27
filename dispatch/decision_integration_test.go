package dispatch

import (
	"context"
	"errors"
	"sync"
	"testing"

	"AIxVuln/decision"
	"AIxVuln/dispatch/worker"
	"AIxVuln/graph"
	"AIxVuln/graphserver"
)

// --- decision fakes --------------------------------------------------------

// fakeDecider returns one canned result and counts how often it was consulted.
// results, when set, supplies a per-call sequence whose last element repeats.
type fakeDecider struct {
	mu      sync.Mutex
	calls   int
	result  decision.Result
	results []decision.Result
	err     error
	claims  []decision.Claim
}

func (f *fakeDecider) Judge(_ context.Context, claim decision.Claim) (decision.Result, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.calls++
	f.claims = append(f.claims, claim)
	if f.err != nil {
		return decision.Result{}, f.err
	}
	if len(f.results) > 0 {
		idx := f.calls - 1
		if idx >= len(f.results) {
			idx = len(f.results) - 1
		}
		return f.results[idx], nil
	}
	return f.result, nil
}

func (f *fakeDecider) callCount() int {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.calls
}

func (f *fakeDecider) lastClaim() (decision.Claim, bool) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if len(f.claims) == 0 {
		return decision.Claim{}, false
	}
	return f.claims[len(f.claims)-1], true
}

// countingClaimStore is an in-memory audit store that records every Save.
type countingClaimStore struct {
	mu     sync.Mutex
	saves  int
	claims []decision.Claim
	meta   []decision.Meta
}

func (s *countingClaimStore) Save(_ context.Context, claim decision.Claim, _ decision.Result, meta decision.Meta) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.saves++
	s.claims = append(s.claims, claim)
	s.meta = append(s.meta, meta)
	return nil
}

func (s *countingClaimStore) ListBySignature(context.Context, string) ([]decision.Record, error) {
	return nil, nil
}

func (s *countingClaimStore) CountBySignature(context.Context, string) (int, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.saves, nil
}

func (s *countingClaimStore) saveCount() int {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.saves
}

func (s *countingClaimStore) lastClaim() (decision.Claim, bool) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if len(s.claims) == 0 {
		return decision.Claim{}, false
	}
	return s.claims[len(s.claims)-1], true
}

func (s *countingClaimStore) lastMeta() (decision.Meta, bool) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if len(s.meta) == 0 {
		return decision.Meta{}, false
	}
	return s.meta[len(s.meta)-1], true
}

// decisionDispatcher builds a plan-only dispatcher carrying the decision
// config under test.
func decisionDispatcher(t *testing.T, client graphserver.Client, cfg Config) *Dispatcher {
	t.Helper()
	return New(cfg, client, nil)
}

// exploreGateFixture is a project that has left its initial state and exposes
// one ordinary open intent of the given exported type.
func exploreGateFixture(typ string) (*fakeClient, graph.Project) {
	return exploreGateFixtureWith(typ, "verify unauthenticated code execution")
}

func exploreGateFixtureWith(typ, content string) (*fakeClient, graph.Project) {
	return exploreGateFixtureIntents(intentFixture{
		id:      "i001",
		state:   "open",
		content: content,
		creator: "reason",
		from:    []string{"f001"},
		typ:     typ,
	})
}

func exploreGateFixtureIntents(intents ...intentFixture) (*fakeClient, graph.Project) {
	facts := append(originGoalFacts(), factFixture{"f001", "patch_profile"})
	client := &fakeClient{exports: map[string]string{
		"p1": projectExport(facts, 0, intents),
	}}
	return client, activeProject("p1", true)
}

func initialBootstrapFixture() (*fakeClient, graph.Project) {
	return &fakeClient{exports: map[string]string{
		"p1": projectExport(originGoalFacts(), 0, nil),
	}}, activeProject("p1", true)
}

func reasonTriggerFixture() (*fakeClient, graph.Project) {
	facts := append(originGoalFacts(), factFixture{"f001", "patch_profile"})
	return &fakeClient{exports: map[string]string{
		"p1": projectExport(facts, 0, nil),
	}}, activeProject("p1", false)
}

// --- tests -----------------------------------------------------------------

func TestPlanUnchangedWhenDecisionDisabled(t *testing.T) {
	client, p := exploreGateFixture("")
	d := decisionDispatcher(t, client, Config{})
	if d.cfg.Decider != nil {
		t.Fatal("decision_mode=off must leave Config.Decider nil")
	}

	dec, ok := mustPlan(t, d, p)
	if !ok || dec.TaskType != worker.TaskExplore || dec.IntentID != "i001" {
		t.Fatalf("disabled decision layer must keep the original explore rule, got ok=%v decision=%+v", ok, dec)
	}
}

func TestPlanSkipsLowScoreIntent(t *testing.T) {
	client, p := exploreGateFixture("")
	decider := &fakeDecider{result: decision.Result{
		Choice:     "defer",
		Score:      0.1,
		Confidence: 0.95,
	}}
	d := decisionDispatcher(t, client, Config{Decider: decider})

	dec, ok := mustPlan(t, d, p)
	if ok && dec.TaskType == worker.TaskExplore {
		t.Fatalf("a low-score intent must never be explored, got %+v", dec)
	}
	if !ok || dec.TaskType != worker.TaskReason || dec.Trigger != triggerIntentDeferred {
		t.Fatalf("an all-deferred project must hand its state to Reason, got ok=%v decision=%+v", ok, dec)
	}
	if decider.callCount() != 1 {
		t.Fatalf("expected exactly one judgment, got %d", decider.callCount())
	}

	// Deferred, not deleted: a graph change invalidates the cached deferral,
	// so the same still-open intent is judged again and can now be explored.
	facts := append(originGoalFacts(), factFixture{"f001", "patch_profile"}, factFixture{"f002", "observation"})
	client.exports["p1"] = projectExport(facts, 0, []intentFixture{{
		id:      "i001",
		state:   "open",
		content: "verify unauthenticated code execution",
		creator: "reason",
		from:    []string{"f001"},
	}})
	decider.result = decision.Result{Choice: "accept", Score: 0.95, Confidence: 0.95}
	dec, ok = mustPlan(t, d, p)
	if !ok || dec.TaskType != worker.TaskExplore || dec.IntentID != "i001" {
		t.Fatalf("a deferred intent must stay open and be explorable later, got ok=%v decision=%+v", ok, dec)
	}
	if decider.callCount() != 2 {
		t.Fatalf("a graph change must invalidate the deferral cache, got %d judgments", decider.callCount())
	}
}

func TestPlanDispatchesAllowedIntentAfterDeferred(t *testing.T) {
	client, p := exploreGateFixtureIntents(
		intentFixture{id: "i001", state: "open", content: "collect low-value telemetry", creator: "reason", from: []string{"f001"}},
		intentFixture{id: "i002", state: "open", content: "verify the authorization bypass", creator: "reason", from: []string{"f001"}},
	)
	decider := &fakeDecider{results: []decision.Result{
		{Choice: "defer", Score: 0.1, Confidence: 0.95},
		{Choice: "accept", Score: 0.95, Confidence: 0.99},
	}}
	d := decisionDispatcher(t, client, Config{Decider: decider})

	dec, ok := mustPlan(t, d, p)
	if !ok || dec.TaskType != worker.TaskExplore || dec.IntentID != "i002" {
		t.Fatalf("a deferred head intent must not block a later allowed intent, got ok=%v decision=%+v", ok, dec)
	}
	if decider.callCount() != 2 {
		t.Fatalf("expected both open intents to be judged in order, got %d", decider.callCount())
	}
}

func TestPlanAllDeferredHandsToReasonOnce(t *testing.T) {
	client, p := exploreGateFixture("")
	decider := &fakeDecider{result: decision.Result{Choice: "defer", Confidence: 0.95}}
	d := decisionDispatcher(t, client, Config{Decider: decider})

	dec, ok := mustPlan(t, d, p)
	if !ok || dec.TaskType != worker.TaskReason || dec.Trigger != triggerIntentDeferred {
		t.Fatalf("expected one Reason task for the all-deferred state, got ok=%v decision=%+v", ok, dec)
	}
	if decider.callCount() != 1 {
		t.Fatalf("expected one judgment, got %d", decider.callCount())
	}
	// Planning itself is stateless: the deferral cache is only written by the
	// scheduler after the hand-off started (see the tick tests below).
}

func TestPlanRepeatTickDoesNotRejudgeDeferred(t *testing.T) {
	client, p := exploreGateFixture("")
	client.projects = []graph.Project{p}
	decider := &fakeDecider{result: decision.Result{Choice: "defer", Confidence: 0.95}}
	d := New(Config{Decider: decider}, client, []worker.Driver{
		newFakeDriver("reason", worker.TaskReason),
	})

	decisions, err := d.tick(context.Background())
	if err != nil {
		t.Fatalf("first tick returned error: %v", err)
	}
	if len(decisions) != 1 || decisions[0].TaskType != worker.TaskReason || decisions[0].Trigger != triggerIntentDeferred {
		t.Fatalf("expected one intent_deferred Reason decision, got %+v", decisions)
	}
	if decider.callCount() != 1 {
		t.Fatalf("expected one judgment on the first tick, got %d", decider.callCount())
	}

	decisions, err = d.tick(context.Background())
	if err != nil {
		t.Fatalf("second tick returned error: %v", err)
	}
	if len(decisions) != 0 {
		t.Fatalf("a repeat tick on an unchanged deferred graph must dispatch nothing, got %+v", decisions)
	}
	if decider.callCount() != 1 {
		t.Fatalf("a repeat tick must not call JEV again, got %d judgments", decider.callCount())
	}
}

func TestPlanRefusedStartClearsDeferral(t *testing.T) {
	client, p := exploreGateFixture("")
	client.projects = []graph.Project{p}
	decider := &fakeDecider{result: decision.Result{Choice: "defer", Confidence: 0.95}}
	d := New(Config{Decider: decider}, client, []worker.Driver{
		newFakeDriver("reason", worker.TaskReason),
	})

	// Force the executor to refuse every start by marking it at capacity.
	exec := NewExecutor(Config{MaxWorkers: 1}, client, d.registry, nil)
	exec.mu.Lock()
	exec.inFlight = 1
	exec.mu.Unlock()
	d.SetExecutor(exec)

	for tick := 1; tick <= 2; tick++ {
		decisions, err := d.tick(context.Background())
		if err != nil {
			t.Fatalf("tick %d returned error: %v", tick, err)
		}
		if len(decisions) != 0 {
			t.Fatalf("tick %d: a refused start must not report a decision, got %+v", tick, decisions)
		}
	}
	// The refused hand-off must not suppress later planning: the planner is
	// consulted again on the next tick.
	if decider.callCount() != 2 {
		t.Fatalf("a refused start must be retried, got %d judgments", decider.callCount())
	}
}

func TestPlanReasonErrorClearsDeferral(t *testing.T) {
	client, p := exploreGateFixture("")
	client.projects = []graph.Project{p}
	decider := &fakeDecider{result: decision.Result{Choice: "defer", Confidence: 0.95}}
	d := New(Config{Decider: decider}, client, []worker.Driver{
		newFakeDriver("reason", worker.TaskReason),
	})
	exec := newExecutor(Config{}, client, d.registry, nil, executorDeps{
		reason: func(context.Context, graphserver.Client, worker.Driver, graph.Project) error {
			return errors.New("reason failed")
		},
	})
	d.SetExecutor(exec)

	decisions, err := d.tick(context.Background())
	if err != nil {
		t.Fatalf("first tick returned error: %v", err)
	}
	if len(decisions) != 1 || decisions[0].TaskType != worker.TaskReason {
		t.Fatalf("expected the initial intent_deferred Reason decision, got %+v", decisions)
	}
	d.Wait()

	// The failed Reason task must clear the cache, so the next tick plans again
	// instead of suppressing the state forever.
	_, err = d.tick(context.Background())
	if err != nil {
		t.Fatalf("second tick returned error: %v", err)
	}
	if decider.callCount() != 2 {
		t.Fatalf("a failed Reason task must be retried, got %d judgments", decider.callCount())
	}

	// Once the worker is healthy again the retry actually dispatches.
	d.registry.MarkHealthy("reason")
	decisions, err = d.tick(context.Background())
	if err != nil {
		t.Fatalf("third tick returned error: %v", err)
	}
	if len(decisions) != 1 || decisions[0].TaskType != worker.TaskReason {
		t.Fatalf("expected a retried Reason decision, got %+v", decisions)
	}
}

func TestPlanLeaseHeldDoesNotSuppressDeferral(t *testing.T) {
	client, p := exploreGateFixture("")
	p.Reason = &graph.ReasonLease{Worker: "other", Trigger: triggerNewFacts}
	client.projects = []graph.Project{p}
	decider := &fakeDecider{result: decision.Result{Choice: "defer", Confidence: 0.95}}
	d := New(Config{Decider: decider}, client, []worker.Driver{
		newFakeDriver("reason", worker.TaskReason),
	})

	decisions, err := d.tick(context.Background())
	if err != nil {
		t.Fatalf("first tick returned error: %v", err)
	}
	if len(decisions) != 0 {
		t.Fatalf("a held reason lease must not dispatch another Reason task, got %+v", decisions)
	}

	// The lease is released without a graph change: the deferred state was
	// never handed off, so it must be planned again rather than suppressed.
	client.projects[0].Reason = nil
	decisions, err = d.tick(context.Background())
	if err != nil {
		t.Fatalf("second tick returned error: %v", err)
	}
	if len(decisions) != 1 || decisions[0].TaskType != worker.TaskReason || decisions[0].Trigger != triggerIntentDeferred {
		t.Fatalf("a freed lease must hand the deferred state to Reason, got %+v", decisions)
	}
	if decider.callCount() != 2 {
		t.Fatalf("expected a re-plan after the lease freed, got %d judgments", decider.callCount())
	}
}

func TestPlanKeepsBootstrapPriority(t *testing.T) {
	client, p := initialBootstrapFixture()
	decider := &fakeDecider{result: decision.Result{Choice: "defer", Confidence: 0.99}}
	store := &countingClaimStore{}
	d := decisionDispatcher(t, client, Config{Decider: decider, ClaimStore: store})

	dec, ok := mustPlan(t, d, p)
	if !ok || dec.TaskType != worker.TaskBootstrap {
		t.Fatalf("bootstrap must keep priority over the decision gate, got ok=%v decision=%+v", ok, dec)
	}
	if decider.callCount() != 0 {
		t.Fatalf("the decision gate must not run for bootstrap, got %d calls", decider.callCount())
	}
	if store.saveCount() != 0 {
		t.Fatalf("bootstrap must not record a plan claim, got %d saves", store.saveCount())
	}
}

func TestPlanKeepsReasonTrigger(t *testing.T) {
	client, p := reasonTriggerFixture()
	decider := &fakeDecider{result: decision.Result{Choice: "defer", Confidence: 0.99}}
	store := &countingClaimStore{}
	d := decisionDispatcher(t, client, Config{Decider: decider, ClaimStore: store})
	d.lastReason["p1"] = lastReason{FactCount: 2, HintCount: 0, HadOpen: false}

	dec, ok := mustPlan(t, d, p)
	if !ok || dec.TaskType != worker.TaskReason || dec.Trigger != triggerNewFacts {
		t.Fatalf("reason trigger semantics must not change, got ok=%v decision=%+v", ok, dec)
	}
	if decider.callCount() != 0 {
		t.Fatalf("the decision gate must not run for reason, got %d calls", decider.callCount())
	}
	if store.saveCount() != 0 {
		t.Fatalf("reason must not record a plan claim, got %d saves", store.saveCount())
	}
}

func TestDecisionClaimRecordedOnce(t *testing.T) {
	client, p := exploreGateFixture("")
	decider := &fakeDecider{result: decision.Result{
		Choice:     "accept",
		Score:      0.95,
		Confidence: 0.95,
		Model:      "jev",
		LatencyMS:  12,
	}}
	store := &countingClaimStore{}
	d := decisionDispatcher(t, client, Config{
		Decider:    decider,
		ClaimStore: store,
		Policy: decision.Policy{
			AllowThreshold:  0.9,
			ReviewThreshold: 0.8,
		},
	})

	dec, ok := mustPlan(t, d, p)
	if !ok || dec.TaskType != worker.TaskExplore {
		t.Fatalf("a high-confidence allow must explore, got ok=%v decision=%+v", ok, dec)
	}
	if got := store.saveCount(); got != 1 {
		t.Fatalf("expected exactly one claim record per plan, got %d", got)
	}

	claim, ok := store.lastClaim()
	if !ok {
		t.Fatal("expected a recorded claim")
	}
	if claim.ProjectID != "p1" || claim.TaskType != "explore" || claim.Point != decision.PointPlan {
		t.Fatalf("unexpected claim identity: %+v", claim)
	}
	if claim.Signature == "" || claim.ID == "" {
		t.Fatalf("expected a non-empty claim id and signature: %+v", claim)
	}
	if !contains(claim.Options, "defer") {
		t.Fatalf("a plan claim must keep defer in its option set, got %v", claim.Options)
	}
	if got := claim.Features["defer_below"]; got != 0.8 {
		t.Fatalf("plan claim defer_below must come from the review threshold, got %v", got)
	}
	meta, ok := store.lastMeta()
	if !ok {
		t.Fatal("expected recorded claim metadata")
	}
	if meta.Decision != string(decision.VerdictAllow) || meta.Model != "jev" {
		t.Fatalf("unexpected claim metadata: %+v", meta)
	}
}

func TestDecisionClaimCarriesDeferBelow(t *testing.T) {
	cases := []struct {
		name   string
		policy decision.Policy
		want   float64
	}{
		{name: "default review threshold", policy: decision.Policy{}, want: 0.8},
		{name: "configured review threshold", policy: decision.Policy{ReviewThreshold: 0.75}, want: 0.75},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			client, p := exploreGateFixture("")
			decider := &fakeDecider{result: decision.Result{Choice: "accept", Confidence: 0.95}}
			store := &countingClaimStore{}
			d := decisionDispatcher(t, client, Config{
				Decider:    decider,
				ClaimStore: store,
				Policy:     tc.policy,
			})

			if _, ok := mustPlan(t, d, p); !ok {
				t.Fatal("expected the allowed intent to be dispatched")
			}
			claim, ok := store.lastClaim()
			if !ok {
				t.Fatal("expected a recorded claim")
			}
			if got := claim.Features["defer_below"]; got != tc.want {
				t.Fatalf("defer_below = %v, want %v", got, tc.want)
			}
		})
	}
}

func TestDecisionErrorFallsBackToLLM(t *testing.T) {
	client, p := exploreGateFixture("")
	decider := &fakeDecider{err: decision.ErrUnavailable}
	store := &countingClaimStore{}
	d := decisionDispatcher(t, client, Config{Decider: decider, ClaimStore: store})

	dec, ok := mustPlan(t, d, p)
	if !ok || dec.TaskType != worker.TaskExplore || dec.IntentID != "i001" {
		t.Fatalf("an unavailable decider must fall back to the original rules, got ok=%v decision=%+v", ok, dec)
	}
	if store.saveCount() != 0 {
		t.Fatalf("no decision was made, so no claim may be recorded, got %d saves", store.saveCount())
	}
}

func TestDecisionNeverAutoAllowsHighRisk(t *testing.T) {
	// assertNotExplored accepts the all-deferred outcome (a Reason task or a
	// no-op) but rejects any explore decision.
	assertNotExplored := func(t *testing.T, dec Decision, ok bool) {
		t.Helper()
		if ok && dec.TaskType == worker.TaskExplore {
			t.Fatalf("a high-risk intent must never be auto-allowed, got %+v", dec)
		}
	}

	t.Run("confident allow is still deferred", func(t *testing.T) {
		client, p := exploreGateFixture("exploit_idea")
		decider := &fakeDecider{result: decision.Result{
			Choice:     "accept",
			Score:      0.99,
			Confidence: 0.99,
		}}
		store := &countingClaimStore{}
		d := decisionDispatcher(t, client, Config{Decider: decider, ClaimStore: store})

		dec, ok := mustPlan(t, d, p)
		assertNotExplored(t, dec, ok)
		meta, ok := store.lastMeta()
		if !ok {
			t.Fatal("expected the high-risk decision to be recorded for review")
		}
		if meta.Decision != string(decision.VerdictReview) {
			t.Fatalf("high-risk decision must be review, got %q", meta.Decision)
		}
	})

	t.Run("planner gap intent with exploit content is never auto-allowed", func(t *testing.T) {
		// Planner-generated intents default to type "gap"; the exploit
		// classification must therefore also read the content.
		client, p := exploreGateFixtureWith("gap", "利用反序列化执行任意代码")
		decider := &fakeDecider{result: decision.Result{
			Choice:     "accept",
			Score:      0.99,
			Confidence: 0.99,
		}}
		store := &countingClaimStore{}
		d := decisionDispatcher(t, client, Config{Decider: decider, ClaimStore: store})

		dec, ok := mustPlan(t, d, p)
		assertNotExplored(t, dec, ok)
		meta, ok := store.lastMeta()
		if !ok {
			t.Fatal("expected the high-risk decision to be recorded for review")
		}
		if meta.Decision != string(decision.VerdictReview) {
			t.Fatalf("high-risk decision must be review, got %q", meta.Decision)
		}
	})

	t.Run("unavailable decider fails closed", func(t *testing.T) {
		client, p := exploreGateFixture("exploit_idea")
		decider := &fakeDecider{err: errors.New("jev down")}
		d := decisionDispatcher(t, client, Config{Decider: decider})

		dec, ok := mustPlan(t, d, p)
		assertNotExplored(t, dec, ok)
		if ok && dec.TaskType != worker.TaskReason {
			t.Fatalf("a high-risk deferral must hand back to Reason, got %+v", dec)
		}
	})
}

func TestDecisionBenignVerifyContentIsNotHighRisk(t *testing.T) {
	// 验证 (verify) is a normal verification activity, not an exploit marker.
	client, p := exploreGateFixtureWith("gap", "验证补丁是否生效")
	decider := &fakeDecider{result: decision.Result{
		Choice:     "accept",
		Score:      0.95,
		Confidence: 0.95,
	}}
	d := decisionDispatcher(t, client, Config{Decider: decider})

	dec, ok := mustPlan(t, d, p)
	if !ok || dec.TaskType != worker.TaskExplore || dec.IntentID != "i001" {
		t.Fatalf("benign verify content must stay explorable, got ok=%v decision=%+v", ok, dec)
	}
}

func contains(values []string, want string) bool {
	for _, v := range values {
		if v == want {
			return true
		}
	}
	return false
}
