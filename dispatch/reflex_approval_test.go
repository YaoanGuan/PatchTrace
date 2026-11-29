package dispatch

import (
	"context"
	"fmt"
	"testing"

	"AIxVuln/safety"
)

// TestApprovalCommandDoesNotQuarantine pins the J minor: a guard that requires
// human approval is not a reflex bug. The run is recorded as "approval", the
// intent is released, control falls back to the LLM path, and repeated
// approval-gated runs never accumulate the failure streak that quarantines.
func TestApprovalCommandDoesNotQuarantine(t *testing.T) {
	f := newReflexFixture(t)
	h := f.newHarness(t, `function run(a) {
		execute({name: 'bash', arguments: {command: 'rm -rf /tmp/x'}});
		finish('should never be reached');
	}`)
	h.runner.ApplyBinder = NewReflexApply(f.client)
	h.runner.Runtime.Guard = func(context.Context, string, string) error {
		return fmt.Errorf("safety: command requires approval: %w", safety.ErrNeedsApproval)
	}

	for i := 0; i < 3; i++ {
		h.run(t, f.dec, f.project)
	}

	stored, err := f.store.Get(f.ctx, "r1")
	if err != nil {
		t.Fatalf("Get(reflex): %v", err)
	}
	if stored.Status == "quarantined" {
		t.Fatalf("status = %q, want an active reflex after approval-gated runs", stored.Status)
	}
	if stored.Fails != 0 {
		t.Fatalf("fails = %d, want 0 for approval-gated runs", stored.Fails)
	}
	if got := h.fallbackCalls.Load(); got != 3 {
		t.Fatalf("fallback calls = %d, want 3", got)
	}

	runs, err := f.store.ListRuns(f.ctx, "r1")
	if err != nil {
		t.Fatalf("ListRuns: %v", err)
	}
	if len(runs) != 3 {
		t.Fatalf("runs = %d, want 3", len(runs))
	}
	for _, run := range runs {
		if run.Error != "approval" {
			t.Fatalf("run error = %q, want approval", run.Error)
		}
	}
}
