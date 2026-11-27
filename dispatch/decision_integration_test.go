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
type fakeDecider struct {
	mu     sync.Mutex
	calls  int
	result decision.Result
	err    error
	claims []decision.Claim
}

func (f *fakeDecider) Judge(_ context.Context, claim decision.Claim) (decision.Result, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.calls++
	f.claims = append(f.claims, claim)
	if f.err != nil {
		return decision.Result{}, f.err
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
	facts := append(originGoalFacts(), factFixture{"f001", "patch_profile"})
	intents := []intentFixture{{
		id:      "i001",
		state:   "open",
		content: "verify unauthenticated code execution",
		creator: "reason",
		from:    []string{"f001"},
		typ:     typ,
	}}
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
	if ok {
		t.Fatalf("a low-score intent must be deferred, got %+v", dec)
	}
	if decider.callCount() != 1 {
		t.Fatalf("expected exactly one judgment, got %d", decider.callCount())
	}

	// Deferred, not deleted: the same still-open intent can be explored once
	// the decision layer scores it highly.
	decider.result = decision.Result{Choice: "accept", Score: 0.95, Confidence: 0.95}
	dec, ok = mustPlan(t, d, p)
	if !ok || dec.TaskType != worker.TaskExplore || dec.IntentID != "i001" {
		t.Fatalf("a deferred intent must stay open and be explorable later, got ok=%v decision=%+v", ok, dec)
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
	meta, ok := store.lastMeta()
	if !ok {
		t.Fatal("expected recorded claim metadata")
	}
	if meta.Decision != string(decision.VerdictAllow) || meta.Model != "jev" {
		t.Fatalf("unexpected claim metadata: %+v", meta)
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
		if ok {
			t.Fatalf("a high-risk intent must never be auto-allowed, got %+v", dec)
		}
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
		if ok {
			t.Fatalf("an unavailable decider must not auto-allow a high-risk intent, got %+v", dec)
		}
	})
}

func contains(values []string, want string) bool {
	for _, v := range values {
		if v == want {
			return true
		}
	}
	return false
}
