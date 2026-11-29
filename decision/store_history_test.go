package decision

import (
	"context"
	"path/filepath"
	"testing"
)

func historyClaim(id, sig string) Claim {
	return Claim{
		ID:        id,
		ProjectID: "p1",
		TaskType:  "explore",
		Signature: sig,
		Content:   "decide whether to explore",
		Point:     PointPlan,
		Options:   []string{"accept", "defer"},
		Features:  map[string]any{"intent_class": "gap"},
		Args:      map[string]any{"url": "http://target.test/", "intent_class": "gap"},
	}
}

// TestClaimStoreAppendsHistory proves a re-judged claim keeps every decision:
// the claims table is a current-state view, claim_history is the append-only
// audit log read by ListBySignature (I7).
func TestClaimStoreAppendsHistory(t *testing.T) {
	ctx := context.Background()
	store, err := OpenClaimStore(filepath.Join(t.TempDir(), "reflex.db"))
	if err != nil {
		t.Fatalf("open store: %v", err)
	}
	defer store.Close()

	claim := historyClaim("p1:plan:i1", "sig-1")
	if err := store.Save(ctx, claim, Result{Choice: "accept", Confidence: 0.95}, Meta{Outcome: "plan", Decision: "allow"}); err != nil {
		t.Fatalf("first Save: %v", err)
	}
	if err := store.Save(ctx, claim, Result{Choice: "defer", Confidence: 0.4}, Meta{Outcome: "plan", Decision: "review"}); err != nil {
		t.Fatalf("second Save: %v", err)
	}

	records, err := store.ListBySignature(ctx, "sig-1")
	if err != nil {
		t.Fatalf("ListBySignature: %v", err)
	}
	if len(records) != 2 {
		t.Fatalf("history length = %d, want 2", len(records))
	}
	if records[0].Result.Choice != "accept" || records[1].Result.Choice != "defer" {
		t.Fatalf("history order/results = %q/%q, want accept/defer oldest first",
			records[0].Result.Choice, records[1].Result.Choice)
	}
	count, err := store.CountBySignature(ctx, "sig-1")
	if err != nil {
		t.Fatalf("CountBySignature: %v", err)
	}
	if count != 2 {
		t.Fatalf("count = %d, want 2", count)
	}
}

// TestClaimStorePreservesCreatedAt proves a re-save updates the current row but
// keeps its original created_at and leaves the reviewer untouched (I7).
func TestClaimStorePreservesCreatedAt(t *testing.T) {
	ctx := context.Background()
	store, err := OpenClaimStore(filepath.Join(t.TempDir(), "reflex.db"))
	if err != nil {
		t.Fatalf("open store: %v", err)
	}
	defer store.Close()

	claim := historyClaim("p1:plan:i1", "sig-2")
	if err := store.Save(ctx, claim, Result{Choice: "accept"}, Meta{Outcome: "plan", Decision: "allow"}); err != nil {
		t.Fatalf("first Save: %v", err)
	}
	var createdFirst, updatedFirst string
	if err := store.db.QueryRow(`SELECT created_at, COALESCE(updated_at, '') FROM claims WHERE id = ?`, claim.ID).
		Scan(&createdFirst, &updatedFirst); err != nil {
		t.Fatalf("read first row: %v", err)
	}

	if _, err := store.db.Exec(`UPDATE claims SET reviewed_by = 'alice' WHERE id = ?`, claim.ID); err != nil {
		t.Fatalf("set reviewer: %v", err)
	}

	if err := store.Save(ctx, claim, Result{Choice: "defer"}, Meta{Outcome: "plan", Decision: "review"}); err != nil {
		t.Fatalf("second Save: %v", err)
	}
	var createdSecond, reviewer string
	if err := store.db.QueryRow(`SELECT created_at, reviewed_by FROM claims WHERE id = ?`, claim.ID).
		Scan(&createdSecond, &reviewer); err != nil {
		t.Fatalf("read second row: %v", err)
	}
	if createdSecond != createdFirst {
		t.Fatalf("created_at changed on re-save: %q -> %q", createdFirst, createdSecond)
	}
	if reviewer != "alice" {
		t.Fatalf("reviewed_by overwritten on re-save: %q", reviewer)
	}
}

// TestClaimStoreRoundTripsArgs pins the local-only invocation args column (I2):
// Args are persisted for replay and mining, but never sent to JEV.
func TestClaimStoreRoundTripsArgs(t *testing.T) {
	ctx := context.Background()
	store, err := OpenClaimStore(filepath.Join(t.TempDir(), "reflex.db"))
	if err != nil {
		t.Fatalf("open store: %v", err)
	}
	defer store.Close()

	claim := historyClaim("p1:plan:i1", "sig-args")
	if err := store.Save(ctx, claim, Result{Choice: "accept"}, Meta{Outcome: "plan"}); err != nil {
		t.Fatalf("Save: %v", err)
	}
	records, err := store.ListBySignature(ctx, "sig-args")
	if err != nil {
		t.Fatalf("ListBySignature: %v", err)
	}
	if len(records) != 1 {
		t.Fatalf("history length = %d, want 1", len(records))
	}
	if got, _ := records[0].Claim.Args["url"].(string); got != "http://target.test/" {
		t.Fatalf("round-tripped Args = %+v, want url", records[0].Claim.Args)
	}
}
