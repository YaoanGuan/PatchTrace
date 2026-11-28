package reflex

import (
	"context"
	"errors"
	"path/filepath"
	"testing"
	"time"
)

func openTestStore(t *testing.T) *Store {
	t.Helper()
	store, err := OpenStore(filepath.Join(t.TempDir(), "reflex.db"))
	if err != nil {
		t.Fatalf("OpenStore: %v", err)
	}
	t.Cleanup(func() { _ = store.Close() })
	return store
}

func testReflex(id, signature string, version int, status string) Reflex {
	return Reflex{
		ID:         id,
		Name:       "reflex-" + id,
		Signature:  signature,
		Language:   "js",
		Entry:      "run",
		ArgsSchema: `{"type":"object"}`,
		Source:     "function run(a) { finish('ok'); }",
		Version:    version,
		Status:     status,
		Confidence: 0.9,
	}
}

// TestStoreSaveAndActiveHighestVersion pins the schema-backed lookup contract:
// Active returns the highest active version for a signature, ignores
// quarantined rows, and returns nil when nothing matches.
func TestStoreSaveAndActiveHighestVersion(t *testing.T) {
	ctx := context.Background()
	store := openTestStore(t)

	v1 := testReflex("r1", "sig-1", 1, "active")
	if err := store.Save(ctx, v1); err != nil {
		t.Fatalf("Save v1: %v", err)
	}
	got, err := store.Active(ctx, "sig-1")
	if err != nil {
		t.Fatalf("Active v1: %v", err)
	}
	if got == nil || got.ID != "r1" || got.Version != 1 {
		t.Fatalf("Active v1 = %+v, want r1 version 1", got)
	}

	v2 := testReflex("r2", "sig-1", 2, "active")
	if err := store.Save(ctx, v2); err != nil {
		t.Fatalf("Save v2: %v", err)
	}
	v3 := testReflex("r3", "sig-1", 3, "quarantined")
	if err := store.Save(ctx, v3); err != nil {
		t.Fatalf("Save v3: %v", err)
	}

	got, err = store.Active(ctx, "sig-1")
	if err != nil {
		t.Fatalf("Active highest: %v", err)
	}
	if got == nil || got.ID != "r2" || got.Version != 2 {
		t.Fatalf("Active highest = %+v, want r2 version 2", got)
	}

	loaded, err := store.Get(ctx, "r2")
	if err != nil {
		t.Fatalf("Get: %v", err)
	}
	if loaded == nil {
		t.Fatal("Get(r2) = nil")
	}
	if loaded.Name != v2.Name || loaded.Signature != v2.Signature ||
		loaded.Language != v2.Language || loaded.Entry != v2.Entry ||
		loaded.ArgsSchema != v2.ArgsSchema || loaded.Source != v2.Source ||
		loaded.Version != v2.Version || loaded.Status != v2.Status ||
		loaded.Confidence != v2.Confidence {
		t.Fatalf("Get(r2) = %+v, want %+v", loaded, v2)
	}

	if got, err := store.Active(ctx, "missing"); err != nil || got != nil {
		t.Fatalf("Active(missing) = %+v/%v, want nil/nil", got, err)
	}
	if got, err := store.Get(ctx, "missing"); err != nil || got != nil {
		t.Fatalf("Get(missing) = %+v/%v, want nil/nil", got, err)
	}
}

// TestStoreSaveIsUpsertByID verifies Save updates the row identified by ID
// rather than creating a second row.
func TestStoreSaveIsUpsertByID(t *testing.T) {
	ctx := context.Background()
	store := openTestStore(t)

	r := testReflex("r1", "sig-1", 1, "active")
	if err := store.Save(ctx, r); err != nil {
		t.Fatalf("Save: %v", err)
	}
	r.Source = "function run(a) { finish('changed'); }"
	r.Status = "quarantined"
	if err := store.Save(ctx, r); err != nil {
		t.Fatalf("Save update: %v", err)
	}
	got, err := store.Get(ctx, "r1")
	if err != nil {
		t.Fatalf("Get: %v", err)
	}
	if got == nil || got.Source != r.Source || got.Status != "quarantined" {
		t.Fatalf("Get after upsert = %+v, want the updated row", got)
	}
	if active, err := store.Active(ctx, "sig-1"); err != nil || active != nil {
		t.Fatalf("Active after quarantine = %+v/%v, want nil/nil", active, err)
	}
}

// TestStoreRejectsEmptyIdentifiers covers the sentinel contract: a reflex
// without an ID or signature and a run without a reflex id are ErrInvalid.
func TestStoreRejectsEmptyIdentifiers(t *testing.T) {
	ctx := context.Background()
	store := openTestStore(t)

	if err := store.Save(ctx, testReflex("", "sig", 1, "active")); !errors.Is(err, ErrInvalid) {
		t.Fatalf("Save empty id error = %v, want ErrInvalid", err)
	}
	if err := store.Save(ctx, testReflex("r1", "", 1, "active")); !errors.Is(err, ErrInvalid) {
		t.Fatalf("Save empty signature error = %v, want ErrInvalid", err)
	}
	if err := store.RecordRun(ctx, Run{ProjectID: "p1"}); !errors.Is(err, ErrInvalid) {
		t.Fatalf("RecordRun empty reflex id error = %v, want ErrInvalid", err)
	}
}

// TestStoreCountersAndRuns pins the failure/quarantine accounting: MarkFail
// counts consecutive failures, a success (MarkHit) resets them, and every run
// round-trips through reflex_runs.
func TestStoreCountersAndRuns(t *testing.T) {
	ctx := context.Background()
	store := openTestStore(t)

	if err := store.Save(ctx, testReflex("r1", "sig-1", 1, "active")); err != nil {
		t.Fatalf("Save: %v", err)
	}

	if n, err := store.MarkFail(ctx, "r1"); err != nil || n != 1 {
		t.Fatalf("MarkFail #1 = %d/%v, want 1/nil", n, err)
	}
	if n, err := store.MarkFail(ctx, "r1"); err != nil || n != 2 {
		t.Fatalf("MarkFail #2 = %d/%v, want 2/nil", n, err)
	}
	if err := store.MarkHit(ctx, "r1"); err != nil {
		t.Fatalf("MarkHit: %v", err)
	}
	if got, _ := store.Get(ctx, "r1"); got == nil || got.Hits != 1 || got.Fails != 0 {
		t.Fatalf("after MarkHit = %+v, want hits=1 fails=0", got)
	}
	// A success resets the consecutive counter, so the next failure is #1.
	if n, err := store.MarkFail(ctx, "r1"); err != nil || n != 1 {
		t.Fatalf("MarkFail after reset = %d/%v, want 1/nil", n, err)
	}
	if err := store.ResetFails(ctx, "r1"); err != nil {
		t.Fatalf("ResetFails: %v", err)
	}
	if got, _ := store.Get(ctx, "r1"); got == nil || got.Fails != 0 {
		t.Fatalf("after ResetFails = %+v, want fails=0", got)
	}
	if err := store.Quarantine(ctx, "r1"); err != nil {
		t.Fatalf("Quarantine: %v", err)
	}
	if got, _ := store.Get(ctx, "r1"); got == nil || got.Status != "quarantined" {
		t.Fatalf("after Quarantine = %+v, want status quarantined", got)
	}

	created := time.Date(2026, 11, 27, 12, 0, 0, 0, time.UTC)
	run := Run{
		ID:           "run-1",
		ReflexID:     "r1",
		ProjectID:    "p1",
		IntentID:     "i1",
		ClaimID:      "c1",
		Success:      true,
		TokensSaved:  42,
		Parity:       "ok",
		EvidenceHash: "hash-1",
		Error:        "",
		CreatedAt:    created,
	}
	if err := store.RecordRun(ctx, run); err != nil {
		t.Fatalf("RecordRun: %v", err)
	}
	runs, err := store.ListRuns(ctx, "r1")
	if err != nil {
		t.Fatalf("ListRuns: %v", err)
	}
	if len(runs) != 1 {
		t.Fatalf("ListRuns = %d, want 1", len(runs))
	}
	got := runs[0]
	if got.ID != run.ID || !got.Success || got.TokensSaved != 42 ||
		got.Parity != "ok" || got.EvidenceHash != "hash-1" || !got.CreatedAt.Equal(created) {
		t.Fatalf("run round trip = %+v, want %+v", got, run)
	}
}

// TestStoreRejectsEmptyLookups pins the sentinel contract on the read path:
// Active and Get reject blank identifiers exactly like the mutating calls.
func TestStoreRejectsEmptyLookups(t *testing.T) {
	ctx := context.Background()
	store := openTestStore(t)

	if _, err := store.Active(ctx, ""); !errors.Is(err, ErrInvalid) {
		t.Fatalf("Active empty signature error = %v, want ErrInvalid", err)
	}
	if _, err := store.Active(ctx, "   "); !errors.Is(err, ErrInvalid) {
		t.Fatalf("Active blank signature error = %v, want ErrInvalid", err)
	}
	if _, err := store.Get(ctx, ""); !errors.Is(err, ErrInvalid) {
		t.Fatalf("Get empty id error = %v, want ErrInvalid", err)
	}
}

// TestMatcherReturnsHighestActive is the executor-facing matcher contract:
// nil when no active reflex exists for the signature, the highest active
// version when one does, and nil for a nil store.
func TestMatcherReturnsHighestActive(t *testing.T) {
	ctx := context.Background()
	store := openTestStore(t)
	matcher := NewMatcher(store)

	got, err := matcher.Match(ctx, "p1", "sig-1")
	if err != nil {
		t.Fatalf("Match (empty): %v", err)
	}
	if got != nil {
		t.Fatalf("Match (empty) = %+v, want nil", got)
	}

	if err := store.Save(ctx, testReflex("r1", "sig-1", 1, "active")); err != nil {
		t.Fatalf("Save r1: %v", err)
	}
	if err := store.Save(ctx, testReflex("r2", "sig-1", 2, "active")); err != nil {
		t.Fatalf("Save r2: %v", err)
	}
	if err := store.Save(ctx, testReflex("r3", "sig-1", 3, "quarantined")); err != nil {
		t.Fatalf("Save r3: %v", err)
	}

	got, err = matcher.Match(ctx, "p1", "sig-1")
	if err != nil {
		t.Fatalf("Match: %v", err)
	}
	if got == nil || got.ID != "r2" {
		t.Fatalf("Match = %+v, want r2", got)
	}

	if got, err := NewMatcher(nil).Match(ctx, "p1", "sig-1"); err != nil || got != nil {
		t.Fatalf("nil matcher Match = %+v/%v, want nil/nil", got, err)
	}
}
