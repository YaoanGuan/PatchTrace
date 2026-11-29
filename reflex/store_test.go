package reflex

import (
	"context"
	"database/sql"
	"errors"
	"path/filepath"
	"strings"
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

// promoteCandidate is a valid, statically clean reflex source used by the
// promotion tests.
func promoteCandidate(name, signature string) Candidate {
	return Candidate{
		Name:       name,
		Signature:  signature,
		Source:     `function run(a, read, step, occurrence) { finish({fact: "ok", verdict: {choice: "allow"}}); }`,
		ArgsSchema: `{"type":"object"}`,
	}
}

// TestPromoteIncrementsVersion pins versioned promotion: a second promotion of
// the same name creates v2, retires v1 with a superseded reason, keeps the v1
// row and its run history, and makes Active resolve the new version.
func TestPromoteIncrementsVersion(t *testing.T) {
	ctx := context.Background()
	store := openTestStore(t)
	cand := promoteCandidate("allow_candidate", "sig-allow")

	v1, err := store.Promote(ctx, cand, Parity{Matched: 3})
	if err != nil {
		t.Fatalf("Promote v1: %v", err)
	}
	if v1.Version != 1 || v1.Status != "active" || v1.Language != "javascript" || v1.Entry != "run" {
		t.Fatalf("v1 = %+v, want version 1 active javascript/run", v1)
	}
	if v1.Confidence != 0.5 {
		t.Fatalf("v1 confidence = %v, want 0.5", v1.Confidence)
	}
	if !strings.HasPrefix(v1.ID, "allow_candidate-v1-") {
		t.Fatalf("v1 id = %q, want allow_candidate-v1-<hash>", v1.ID)
	}

	if err := store.RecordRun(ctx, Run{ID: "run-1", ReflexID: v1.ID, ProjectID: "p1", Success: true}); err != nil {
		t.Fatalf("RecordRun: %v", err)
	}

	v2, err := store.Promote(ctx, cand, Parity{Matched: 2})
	if err != nil {
		t.Fatalf("Promote v2: %v", err)
	}
	if v2.Version != 2 || v2.ID == v1.ID {
		t.Fatalf("v2 = %+v, want a distinct version 2 row", v2)
	}
	if !strings.HasPrefix(v2.ID, "allow_candidate-v2-") {
		t.Fatalf("v2 id = %q, want allow_candidate-v2-<hash>", v2.ID)
	}

	old, err := store.Get(ctx, v1.ID)
	if err != nil {
		t.Fatalf("Get v1: %v", err)
	}
	if old == nil {
		t.Fatal("v1 row was deleted")
	}
	if old.Status != "retired" {
		t.Fatalf("v1 status = %q, want retired", old.Status)
	}
	if !strings.Contains(old.StatusReason, v2.ID) {
		t.Fatalf("v1 status_reason = %q, want superseded by %s", old.StatusReason, v2.ID)
	}

	active, err := store.Active(ctx, "sig-allow")
	if err != nil {
		t.Fatalf("Active: %v", err)
	}
	if active == nil || active.ID != v2.ID {
		t.Fatalf("Active = %+v, want %s", active, v2.ID)
	}

	runs, err := store.ListRuns(ctx, v1.ID)
	if err != nil {
		t.Fatalf("ListRuns: %v", err)
	}
	if len(runs) != 1 || runs[0].ID != "run-1" {
		t.Fatalf("v1 run history = %+v, want run-1 preserved", runs)
	}

	t.Run("rejects invalid candidates", func(t *testing.T) {
		if _, err := store.Promote(ctx, cand, Parity{}); !errors.Is(err, ErrParityMismatch) {
			t.Fatalf("Promote without matches error = %v, want ErrParityMismatch", err)
		}

		missingName := cand
		missingName.Name = "  "
		if _, err := store.Promote(ctx, missingName, Parity{Matched: 1}); !errors.Is(err, ErrInvalid) {
			t.Fatalf("Promote empty name error = %v, want ErrInvalid", err)
		}
		noTerminator := cand
		noTerminator.Source = `function run(a) { var x = 1; }`
		if _, err := store.Promote(ctx, noTerminator, Parity{Matched: 1}); !errors.Is(err, ErrInvalid) {
			t.Fatalf("Promote without terminator error = %v, want ErrInvalid", err)
		}
		badSource := cand
		badSource.Source = `function run(a) { eval("1"); }`
		_, err := store.Promote(ctx, badSource, Parity{Matched: 1})
		if !errors.Is(err, ErrInvalid) {
			t.Fatalf("forbidden source error = %v, want ErrInvalid", err)
		}
		if !errors.Is(err, ErrForbidden) {
			t.Fatalf("forbidden source error = %v, want ErrForbidden preserved", err)
		}
	})
}

// TestQuarantineStopsMatching verifies that Quarantine removes a reflex from
// matching while keeping the row readable, and persists the reason.
func TestQuarantineStopsMatching(t *testing.T) {
	ctx := context.Background()
	store := openTestStore(t)

	if err := store.Save(ctx, testReflex("r1", "sig-1", 1, "active")); err != nil {
		t.Fatalf("Save: %v", err)
	}
	if active, err := store.Active(ctx, "sig-1"); err != nil || active == nil {
		t.Fatalf("Active before quarantine = %+v/%v, want r1", active, err)
	}

	if err := store.Quarantine(ctx, "r1", "parity"); err != nil {
		t.Fatalf("Quarantine: %v", err)
	}
	if active, err := store.Active(ctx, "sig-1"); err != nil || active != nil {
		t.Fatalf("Active after quarantine = %+v/%v, want nil/nil", active, err)
	}
	got, err := store.Get(ctx, "r1")
	if err != nil {
		t.Fatalf("Get: %v", err)
	}
	if got == nil || got.Status != "quarantined" || got.StatusReason != "parity" {
		t.Fatalf("Get = %+v, want quarantined with reason parity", got)
	}

	t.Run("legacy schema migrates", func(t *testing.T) {
		path := filepath.Join(t.TempDir(), "legacy.db")
		db, err := sql.Open("sqlite", path)
		if err != nil {
			t.Fatalf("open legacy: %v", err)
		}
		if _, err := db.Exec(`CREATE TABLE reflexes (
		  id TEXT PRIMARY KEY, name TEXT, signature TEXT, language TEXT, entry TEXT,
		  args_schema_json TEXT, source TEXT, version INTEGER, status TEXT, confidence REAL,
		  hit_count INTEGER, confirm_count INTEGER, fail_count INTEGER,
		  created_at TEXT, updated_at TEXT);`); err != nil {
			t.Fatalf("create legacy schema: %v", err)
		}
		if _, err := db.Exec(`INSERT INTO reflexes VALUES
		  ('old', 'old', 'sig-old', 'js', 'run', '{}', 'function run(a) { finish("x"); }',
		   1, 'active', 0.5, 0, 0, 0, '2026-01-01T00:00:00.000000000Z', '2026-01-01T00:00:00.000000000Z')`); err != nil {
			t.Fatalf("insert legacy row: %v", err)
		}
		if err := db.Close(); err != nil {
			t.Fatalf("close legacy: %v", err)
		}

		legacy, err := OpenStore(path)
		if err != nil {
			t.Fatalf("OpenStore legacy: %v", err)
		}
		defer func() { _ = legacy.Close() }()
		got, err := legacy.Get(ctx, "old")
		if err != nil || got == nil {
			t.Fatalf("Get legacy = %+v/%v, want the migrated row", got, err)
		}
		if err := legacy.Quarantine(ctx, "old", "legacy-check"); err != nil {
			t.Fatalf("Quarantine legacy: %v", err)
		}
		if got, err = legacy.Get(ctx, "old"); err != nil || got.StatusReason != "legacy-check" {
			t.Fatalf("legacy status_reason = %+v/%v", got, err)
		}
	})
}

// TestConfidenceUpdatesOnHit pins the confidence policy: +0.05 per hit,
// -0.1 per fail, ResetFails leaves confidence alone, and both bounds clamp.
func TestConfidenceUpdatesOnHit(t *testing.T) {
	ctx := context.Background()
	store := openTestStore(t)

	r := testReflex("r1", "sig-1", 1, "active")
	r.Confidence = 0.5
	if err := store.Save(ctx, r); err != nil {
		t.Fatalf("Save: %v", err)
	}
	for i := 0; i < 2; i++ {
		if err := store.MarkHit(ctx, "r1"); err != nil {
			t.Fatalf("MarkHit #%d: %v", i+1, err)
		}
	}
	got, err := store.Get(ctx, "r1")
	if err != nil {
		t.Fatalf("Get after hits: %v", err)
	}
	if diff := got.Confidence - 0.6; diff > 1e-9 || diff < -1e-9 {
		t.Fatalf("confidence after two hits = %v, want 0.6", got.Confidence)
	}
	if _, err := store.MarkFail(ctx, "r1"); err != nil {
		t.Fatalf("MarkFail: %v", err)
	}
	if got, err = store.Get(ctx, "r1"); err != nil {
		t.Fatalf("Get after fail: %v", err)
	}
	if diff := got.Confidence - 0.5; diff > 1e-9 || diff < -1e-9 {
		t.Fatalf("confidence after fail = %v, want 0.5", got.Confidence)
	}
	if err := store.ResetFails(ctx, "r1"); err != nil {
		t.Fatalf("ResetFails: %v", err)
	}
	if got, err = store.Get(ctx, "r1"); err != nil {
		t.Fatalf("Get after reset: %v", err)
	}
	if diff := got.Confidence - 0.5; diff > 1e-9 || diff < -1e-9 {
		t.Fatalf("confidence changed by ResetFails: %v, want 0.5", got.Confidence)
	}

	high := testReflex("r2", "sig-2", 1, "active")
	high.Confidence = 1
	if err := store.Save(ctx, high); err != nil {
		t.Fatalf("Save high: %v", err)
	}
	if err := store.MarkHit(ctx, "r2"); err != nil {
		t.Fatalf("MarkHit high: %v", err)
	}
	if got, err = store.Get(ctx, "r2"); err != nil || got.Confidence != 1 {
		t.Fatalf("confidence clamp high = %+v/%v, want 1", got, err)
	}

	low := testReflex("r3", "sig-3", 1, "active")
	low.Confidence = 0
	if err := store.Save(ctx, low); err != nil {
		t.Fatalf("Save low: %v", err)
	}
	if _, err := store.MarkFail(ctx, "r3"); err != nil {
		t.Fatalf("MarkFail low: %v", err)
	}
	if got, err = store.Get(ctx, "r3"); err != nil || got.Confidence != 0 {
		t.Fatalf("confidence clamp low = %+v/%v, want 0", got, err)
	}
}

// TestRetireKeepsHistory verifies that Retire only flips status/reason: the row
// and its runs survive, and Active no longer resolves it.
func TestRetireKeepsHistory(t *testing.T) {
	ctx := context.Background()
	store := openTestStore(t)

	if err := store.Save(ctx, testReflex("r1", "sig-1", 1, "active")); err != nil {
		t.Fatalf("Save: %v", err)
	}
	if err := store.RecordRun(ctx, Run{ID: "run-1", ReflexID: "r1", ProjectID: "p1", Success: true}); err != nil {
		t.Fatalf("RecordRun: %v", err)
	}
	if err := store.Retire(ctx, "r1", "manual review"); err != nil {
		t.Fatalf("Retire: %v", err)
	}

	got, err := store.Get(ctx, "r1")
	if err != nil {
		t.Fatalf("Get: %v", err)
	}
	if got == nil || got.Status != "retired" || got.StatusReason != "manual review" {
		t.Fatalf("Get = %+v, want retired with reason", got)
	}
	runs, err := store.ListRuns(ctx, "r1")
	if err != nil {
		t.Fatalf("ListRuns: %v", err)
	}
	if len(runs) != 1 || runs[0].ID != "run-1" {
		t.Fatalf("ListRuns = %+v, want the run preserved", runs)
	}
	if active, err := store.Active(ctx, "sig-1"); err != nil || active != nil {
		t.Fatalf("Active after retire = %+v/%v, want nil/nil", active, err)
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
