package decision

import (
	"context"
	"database/sql"
	"encoding/hex"
	"errors"
	"fmt"
	"path/filepath"
	"strings"
	"sync"
	"testing"
)

// baseFeatures is a fully-populated, de-identified feature set used by the
// signature tests. It intentionally contains no target names, URLs or secrets.
func baseFeatures() Features {
	return Features{
		FactCount:        5,
		IntentCount:      3,
		OpenIntents:      2,
		ObservationCount: 7,
		TypeHistogram:    map[string]int{"fact": 3, "intent": 2},
		IntentClass:      "gap",
		ToolClass:        "http",
		CommandClass:     "GET /<target>",
		ResponseClass:    "2xx/html/short",
		HintDigest:       "hint-aaa",
	}
}

// TestSignatureStableAcrossText pins that the signature depends only on the
// structural features and task type: re-formatting the human-facing text, or
// changing identity/project metadata, must not move the signature.
func TestSignatureStableAcrossText(t *testing.T) {
	f := baseFeatures()

	first := Claim{
		ID:        "claim-a",
		ProjectID: "project-a",
		TaskType:  "reason",
		Content:   "  Decide   whether   to explore  ",
		Options:   []string{"explore", "defer"},
	}
	second := Claim{
		ID:        "claim-b",
		ProjectID: "project-b",
		TaskType:  "reason",
		Content:   "decide whether to explore",
		Options:   []string{"reason", "defer"},
	}

	sigA := Signature(first.TaskType, f)
	sigB := Signature(second.TaskType, f)

	if sigA != sigB {
		t.Fatalf("signature changed with text/metadata: %q != %q", sigA, sigB)
	}
	if again := Signature(first.TaskType, f); again != sigA {
		t.Fatalf("signature is not deterministic: %q != %q", again, sigA)
	}
	if len(sigA) != 16 {
		t.Fatalf("signature length = %d, want 16 hex chars", len(sigA))
	}
	if _, err := hex.DecodeString(sigA); err != nil {
		t.Fatalf("signature %q is not hex: %v", sigA, err)
	}
	if strings.ToLower(sigA) != sigA {
		t.Fatalf("signature %q must be lowercase hex", sigA)
	}
}

// TestSignatureChangesWithNewFact pins that new graph facts move the signature.
func TestSignatureChangesWithNewFact(t *testing.T) {
	base := baseFeatures()
	baseSig := Signature("reason", base)

	moreFacts := base
	moreFacts.FactCount++
	if got := Signature("reason", moreFacts); got == baseSig {
		t.Fatalf("adding a fact did not change signature %q", baseSig)
	}

	newType := base
	newType.TypeHistogram = map[string]int{"fact": 3, "intent": 2, "observation": 1}
	if got := Signature("reason", newType); got == baseSig {
		t.Fatalf("adding a new fact type did not change signature %q", baseSig)
	}

	// A different task type is a different question and must not alias.
	if got := Signature("explore", base); got == baseSig {
		t.Fatalf("task type did not change signature %q", baseSig)
	}
}

// TestSignatureChangesWithHint pins that a human Hint always moves the
// signature, so a hint can never be silently ignored by a cached claim.
func TestSignatureChangesWithHint(t *testing.T) {
	withoutHint := baseFeatures()
	withoutHint.HintDigest = ""

	withHint := baseFeatures()
	withHint.HintDigest = "hint-bbb"

	if Signature("reason", withoutHint) == Signature("reason", withHint) {
		t.Fatal("adding a Hint did not change signature")
	}
	if Signature("reason", withHint) == Signature("reason", baseFeatures()) {
		t.Fatal("changing a Hint did not change signature")
	}
}

// TestSignatureExcludesSecrets pins that secrets embedded in the human-facing
// content/project/options never reach the signature, which is derived from the
// structural Features only.
func TestSignatureExcludesSecrets(t *testing.T) {
	secrets := []string{
		"Bearer SECRET-TOKEN-123",
		"https://internal.example.com/admin?token=abc",
		"password=hunter2",
	}
	features := baseFeatures()
	sig := Signature("reason", features)

	for _, secret := range secrets {
		leak := Claim{
			ID:        secret,
			ProjectID: secret,
			TaskType:  "reason",
			Content:   "authorization: " + secret,
			Options:   []string{secret},
		}
		// Signing the same structural features must be independent of the
		// secret-bearing fields above.
		if got := Signature(leak.TaskType, features); got != sig {
			t.Fatalf("secret-bearing metadata changed signature: %q != %q", got, sig)
		}
		if strings.Contains(sig, secret) {
			t.Fatalf("signature %q leaked secret %q", sig, secret)
		}
	}

	// The canonical payload is exactly the specified feature fields; it must
	// not grow a free-form field that could carry a raw response body.
	if len(sig) != 16 {
		t.Fatalf("signature length = %d, want 16", len(sig))
	}
}

// TestClaimStoreConcurrentSave pins the SQLite store contract: WAL mode,
// transactional concurrent writes, durable fields (model/threshold/decision/
// reviewed_by), count/list by signature, and cross-open persistence.
func TestClaimStoreConcurrentSave(t *testing.T) {
	ctx := context.Background()
	path := filepath.Join(t.TempDir(), "reflex.db")

	store, err := OpenClaimStore(path)
	if err != nil {
		t.Fatalf("open store: %v", err)
	}

	var journalMode string
	if err := store.db.QueryRow(`PRAGMA journal_mode`).Scan(&journalMode); err != nil {
		t.Fatalf("read journal mode: %v", err)
	}
	if !strings.EqualFold(journalMode, "wal") {
		t.Fatalf("journal_mode = %q, want wal", journalMode)
	}

	assertClaimColumns(t, store.db)

	features := baseFeatures()
	sig := Signature("reason", features)
	const workers, perWorker = 8, 10

	var wg sync.WaitGroup
	errs := make(chan error, workers*perWorker)
	for w := 0; w < workers; w++ {
		wg.Add(1)
		go func(w int) {
			defer wg.Done()
			for i := 0; i < perWorker; i++ {
				id := fmt.Sprintf("claim-%02d-%02d", w, i)
				claim := Claim{
					ID:        id,
					ProjectID: fmt.Sprintf("project-%d", w),
					TaskType:  "reason",
					Signature: sig,
					Content:   "decide whether to explore",
					Point:     PointPlan,
					Options:   []string{"explore", "reason", "defer"},
					Features:  map[string]any{"intent_class": "gap", "fact_count": 5},
				}
				result := Result{
					Choice:     "explore",
					Confidence: 0.95,
					Model:      "jev",
				}
				meta := Meta{
					CostTokens: 12,
					LatencyMS:  34,
					Outcome:    "ok",
					Model:      "jev",
					Threshold:  0.9,
					Decision:   "allow",
				}
				if err := store.Save(ctx, claim, result, meta); err != nil {
					errs <- fmt.Errorf("save %s: %w", id, err)
				}
			}
		}(w)
	}
	wg.Wait()
	close(errs)
	for err := range errs {
		t.Fatal(err)
	}

	count, err := store.CountBySignature(ctx, sig)
	if err != nil {
		t.Fatalf("count: %v", err)
	}
	if count != workers*perWorker {
		t.Fatalf("count = %d, want %d", count, workers*perWorker)
	}

	records, err := store.ListBySignature(ctx, sig)
	if err != nil {
		t.Fatalf("list: %v", err)
	}
	if len(records) != workers*perWorker {
		t.Fatalf("list len = %d, want %d", len(records), workers*perWorker)
	}
	seen := make(map[string]bool, len(records))
	for _, rec := range records {
		if seen[rec.Claim.ID] {
			t.Fatalf("duplicate record %q", rec.Claim.ID)
		}
		seen[rec.Claim.ID] = true
		if rec.Claim.Signature != sig {
			t.Fatalf("record %q signature = %q, want %q", rec.Claim.ID, rec.Claim.Signature, sig)
		}
		if rec.Meta.Model != "jev" || rec.Meta.Decision != "allow" || rec.Meta.Threshold != 0.9 {
			t.Fatalf("record %q meta = %+v, want model=jev decision=allow threshold=0.9", rec.Claim.ID, rec.Meta)
		}
		if rec.Meta.CostTokens != 12 || rec.Meta.LatencyMS != 34 || rec.Meta.Outcome != "ok" {
			t.Fatalf("record %q audit = %+v", rec.Claim.ID, rec.Meta)
		}
		if rec.ReviewedBy != "" {
			t.Fatalf("record %q reviewed_by = %q, want empty", rec.Claim.ID, rec.ReviewedBy)
		}
		if rec.Result.Choice != "explore" || rec.Result.Confidence != 0.95 {
			t.Fatalf("record %q result = %+v", rec.Claim.ID, rec.Result)
		}
		if rec.CreatedAt.IsZero() {
			t.Fatalf("record %q has zero created_at", rec.Claim.ID)
		}
	}

	if count, err := store.CountBySignature(ctx, "missing"); err != nil || count != 0 {
		t.Fatalf("unknown signature count = %d, err = %v, want 0, nil", count, err)
	}
	empty, err := store.ListBySignature(ctx, "missing")
	if err != nil {
		t.Fatalf("list unknown: %v", err)
	}
	if len(empty) != 0 {
		t.Fatalf("unknown signature list len = %d, want 0", len(empty))
	}

	if err := store.Close(); err != nil {
		t.Fatalf("close: %v", err)
	}

	reopened, err := OpenClaimStore(path)
	if err != nil {
		t.Fatalf("reopen store: %v", err)
	}
	defer reopened.Close()
	if got, err := reopened.CountBySignature(ctx, sig); err != nil || got != workers*perWorker {
		t.Fatalf("persisted count = %d, err = %v, want %d", got, err, workers*perWorker)
	}
}

// TestClaimStoreRejectsEmptySignature pins the fail-closed guard: because every
// read path is signature-keyed, an empty/whitespace-only signature must be
// rejected with ErrInvalid and must never write a row.
func TestClaimStoreRejectsEmptySignature(t *testing.T) {
	ctx := context.Background()
	store, err := OpenClaimStore(filepath.Join(t.TempDir(), "reflex.db"))
	if err != nil {
		t.Fatalf("open store: %v", err)
	}
	defer store.Close()

	for _, signature := range []string{"", "   ", "\t\n"} {
		claim := Claim{
			ID:        "claim-empty",
			ProjectID: "project-a",
			TaskType:  "reason",
			Signature: signature,
			Content:   "decide whether to explore",
			Point:     PointPlan,
			Options:   []string{"explore", "defer"},
		}
		err := store.Save(ctx, claim, Result{Choice: "explore"}, Meta{Decision: "allow"})
		if !errors.Is(err, ErrInvalid) {
			t.Fatalf("Save(signature=%q) error = %v, want ErrInvalid", signature, err)
		}
	}

	var count int
	if err := store.db.QueryRow(`SELECT COUNT(*) FROM claims`).Scan(&count); err != nil {
		t.Fatalf("count rows: %v", err)
	}
	if count != 0 {
		t.Fatalf("rows written for rejected claims = %d, want 0", count)
	}
}

func assertClaimColumns(t *testing.T, db *sql.DB) {
	t.Helper()
	rows, err := db.Query(`PRAGMA table_info(claims)`)
	if err != nil {
		t.Fatalf("table_info: %v", err)
	}
	defer rows.Close()

	columns := map[string]bool{}
	for rows.Next() {
		var cid int
		var name, typ string
		var notNull, pk int
		var dflt sql.NullString
		if err := rows.Scan(&cid, &name, &typ, &notNull, &dflt, &pk); err != nil {
			t.Fatalf("scan table_info: %v", err)
		}
		columns[name] = true
	}
	if err := rows.Err(); err != nil {
		t.Fatalf("table_info rows: %v", err)
	}
	for _, want := range []string{"model", "threshold", "decision", "reviewed_by", "signature", "cost_tokens", "latency_ms", "outcome"} {
		if !columns[want] {
			t.Fatalf("claims table missing column %q", want)
		}
	}
}

// TestClaimStoreListByIDs pins the optimizer claim loader: ListByIDs returns
// the latest recorded decision per requested claim ID in input order and skips
// blank or unknown IDs without fabricating records.
func TestClaimStoreListByIDs(t *testing.T) {
	ctx := context.Background()
	store, err := OpenClaimStore(filepath.Join(t.TempDir(), "reflex.db"))
	if err != nil {
		t.Fatalf("open store: %v", err)
	}
	defer store.Close()

	sig := "sig-list-ids"
	for _, claim := range []Claim{
		{ID: "c1", ProjectID: "p1", TaskType: "explore", Signature: sig, Point: PointCompletion, Content: "first"},
		{ID: "c2", ProjectID: "p1", TaskType: "explore", Signature: sig, Point: PointCompletion, Content: "second"},
	} {
		if err := store.Save(ctx, claim, Result{Bool: true, Confidence: 0.99}, Meta{Decision: "allow", Outcome: "done"}); err != nil {
			t.Fatalf("Save(%s): %v", claim.ID, err)
		}
	}
	// Re-saving c1 appends history and updates the current-state row; ListByIDs
	// must return the latest decision for c1.
	if err := store.Save(ctx, Claim{
		ID: "c1", ProjectID: "p1", TaskType: "explore", Signature: sig, Point: PointCompletion, Content: "first-updated",
	}, Result{Bool: false, Confidence: 0.2}, Meta{Decision: "review", Outcome: "rejected"}); err != nil {
		t.Fatalf("re-save c1: %v", err)
	}

	records, err := store.ListByIDs(ctx, []string{"c2", "", "missing", "c1", "c2"})
	if err != nil {
		t.Fatalf("ListByIDs: %v", err)
	}
	if len(records) != 2 {
		t.Fatalf("records = %d, want 2: %+v", len(records), records)
	}
	if records[0].Claim.ID != "c2" || records[0].Result.Bool != true {
		t.Fatalf("records[0] = %+v, want c2 with result true", records[0])
	}
	if records[1].Claim.ID != "c1" || records[1].Result.Bool != false || records[1].Claim.Content != "first-updated" {
		t.Fatalf("records[1] = %+v, want latest c1 with result false", records[1])
	}
	none, err := store.ListByIDs(ctx, nil)
	if err != nil || len(none) != 0 {
		t.Fatalf("ListByIDs(nil) = %d, %v; want 0, nil", len(none), err)
	}
}
