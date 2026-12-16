package reflex

import (
	"context"
	"path/filepath"
	"strings"
	"testing"
)

// TestStoreRecordsFingerprints pins the fingerprints table from spec §6: rows
// survive a reopen, IDs and timestamps are generated when omitted, and a miss
// row with no product/version is preserved rather than fabricated into a match.
func TestStoreRecordsFingerprints(t *testing.T) {
	ctx := context.Background()
	path := filepath.Join(t.TempDir(), "reflex.db")
	store, err := OpenStore(path)
	if err != nil {
		t.Fatalf("OpenStore: %v", err)
	}

	entries := []Fingerprint{
		{
			Product:       "nginx",
			Version:       "1.18.0",
			SourceKeyword: "nginx/",
			Evidence:      "project=p1 reflex=builtin:fingerprint_lookup intent=i1 fallback=false basis=match nginx/1.18.0 via keyword \"nginx/\" confidence=0.90",
			Confidence:    0.9,
		},
		{
			Evidence:   "project=p1 reflex=builtin:fingerprint_lookup intent=i2 fallback=true basis=empty response rules=0",
			Confidence: 0,
		},
	}
	if err := store.RecordFingerprints(ctx, entries); err != nil {
		t.Fatalf("RecordFingerprints: %v", err)
	}
	_ = store.Close()

	reopened, err := OpenStore(path)
	if err != nil {
		t.Fatalf("reopen OpenStore: %v", err)
	}
	t.Cleanup(func() { _ = reopened.Close() })

	got, err := reopened.ListFingerprints(ctx)
	if err != nil {
		t.Fatalf("ListFingerprints: %v", err)
	}
	if len(got) != 2 {
		t.Fatalf("fingerprints = %d rows, want 2: %+v", len(got), got)
	}
	if got[0].ID == "" || got[0].CreatedAt.IsZero() {
		t.Fatalf("first row = %+v, want generated ID and timestamp", got[0])
	}
	if got[0].Product != "nginx" || got[0].Version != "1.18.0" || got[0].SourceKeyword != "nginx/" || got[0].Confidence != 0.9 {
		t.Fatalf("first row = %+v, want nginx/1.18.0 via keyword", got[0])
	}
	if !strings.Contains(got[0].Evidence, "fallback=false") {
		t.Fatalf("first row evidence = %q, want the recorded basis", got[0].Evidence)
	}
	if got[1].Product != "" || got[1].Version != "" || got[1].SourceKeyword != "" {
		t.Fatalf("miss row = %+v, want no fabricated product/version/keyword", got[1])
	}
	if !strings.Contains(got[1].Evidence, "fallback=true") {
		t.Fatalf("miss row evidence = %q, want the fallback basis", got[1].Evidence)
	}
}

// TestStoreRejectsFingerprintWithoutEvidence keeps the routing basis mandatory:
// a row without evidence cannot explain why a route matched or missed.
func TestStoreRejectsFingerprintWithoutEvidence(t *testing.T) {
	store := openTestStore(t)
	if err := store.RecordFingerprints(context.Background(), []Fingerprint{{Product: "nginx"}}); err == nil {
		t.Fatal("RecordFingerprints accepted a row without evidence")
	}
}
