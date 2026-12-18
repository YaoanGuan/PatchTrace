package harness

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestMemoryWriteFrontmatterAndIndex(t *testing.T) {
	root := t.TempDir()
	store := NewMemoryStore(root)
	entry := MemoryEntry{
		Name:        "alpha-memory",
		Description: "Alpha summary for recall",
		Type:        MemoryProject,
		Body:        "# Alpha Title\n\nBody with [[beta-memory]] link.",
		Metadata:    map[string]string{"source": "test", "phase": "p1"},
	}
	if err := store.Write(entry); err != nil {
		t.Fatalf("Write: %v", err)
	}
	path := filepath.Join(root, "alpha-memory.md")
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatalf("read memory file: %v", err)
	}
	content := string(data)
	for _, want := range []string{
		"---\n",
		"name: alpha-memory",
		"description: Alpha summary for recall",
		"metadata:\n  type: project",
		"source: test",
		"[[beta-memory]]",
	} {
		if !strings.Contains(content, want) {
			t.Fatalf("memory file missing %q:\n%s", want, content)
		}
	}
	index, err := os.ReadFile(filepath.Join(root, "MEMORY.md"))
	if err != nil {
		t.Fatalf("read MEMORY.md: %v", err)
	}
	wantLine := "- [Alpha Title](alpha-memory.md) — Alpha summary for recall"
	if !strings.Contains(string(index), wantLine) {
		t.Fatalf("MEMORY.md missing index line %q:\n%s", wantLine, string(index))
	}
	got, err := store.Read("alpha-memory")
	if err != nil {
		t.Fatalf("Read: %v", err)
	}
	if got.Name != entry.Name || got.Description != entry.Description || got.Type != entry.Type {
		t.Fatalf("Read metadata mismatch: %+v", got)
	}
	if !strings.Contains(got.Body, "[[beta-memory]]") {
		t.Fatalf("Read lost wiki link: %q", got.Body)
	}
	if got.Metadata["source"] != "test" || got.Metadata["phase"] != "p1" {
		t.Fatalf("Read lost metadata: %+v", got.Metadata)
	}
}

func TestMemoryRecall(t *testing.T) {
	store := NewMemoryStore(t.TempDir())
	entries := []MemoryEntry{
		{Name: "sql-injection", Description: "SQL injection finding", Type: MemoryProject, Body: "the sink uses concatenated sql injection query"},
		{Name: "sql-tuning", Description: "SQL tuning notes", Type: MemoryReference, Body: "indexes speed up sql queries"},
		{Name: "tls-cert", Description: "TLS certificate notes", Type: MemoryReference, Body: "certificate validation was disabled"},
		{Name: "graph-cache", Description: "Graph cache notes", Type: MemoryProject, Body: "cache invalidation for provenance graph"},
	}
	for _, entry := range entries {
		if err := store.Write(entry); err != nil {
			t.Fatalf("Write(%s): %v", entry.Name, err)
		}
	}
	got, err := store.Recall("sql injection", 1)
	if err != nil {
		t.Fatalf("Recall: %v", err)
	}
	if len(got) != 1 {
		t.Fatalf("Recall limit not respected: got %d, want 1", len(got))
	}
	if got[0].Name != "sql-injection" {
		t.Fatalf("top recall = %q, want sql-injection", got[0].Name)
	}
	cert, err := store.Recall("certificate", 5)
	if err != nil {
		t.Fatalf("Recall certificate: %v", err)
	}
	if len(cert) != 1 || cert[0].Name != "tls-cert" {
		t.Fatalf("certificate recall = %+v, want tls-cert", cert)
	}
	none, err := store.Recall("nonexistent-keyword-xyz", 5)
	if err != nil {
		t.Fatalf("Recall none: %v", err)
	}
	if len(none) != 0 {
		t.Fatalf("expected no matches, got %+v", none)
	}
}

func TestMemoryExtractDedup(t *testing.T) {
	root := t.TempDir()
	store := NewMemoryStore(root)
	entries := []MemoryEntry{
		{Name: "dedup-note", Description: "Dedup note", Type: MemoryReference, Body: "same explicit content"},
		{Name: "dedup-note", Description: "Dedup note", Type: MemoryReference, Body: "same explicit content"},
	}
	first, err := store.Extract(entries)
	if err != nil {
		t.Fatalf("Extract first: %v", err)
	}
	if len(first) != 1 {
		t.Fatalf("Extract first wrote %d entries, want 1", len(first))
	}
	second, err := store.Extract(entries)
	if err != nil {
		t.Fatalf("Extract second: %v", err)
	}
	if len(second) != 0 {
		t.Fatalf("Extract second wrote duplicate entries: %d", len(second))
	}
	indexData, err := os.ReadFile(filepath.Join(root, "MEMORY.md"))
	if err != nil {
		t.Fatalf("read index: %v", err)
	}
	if count := strings.Count(string(indexData), "(dedup-note.md)"); count != 1 {
		t.Fatalf("index has %d lines for dedup-note, want 1:\n%s", count, string(indexData))
	}
}

func TestMemoryConsolidate(t *testing.T) {
	root := t.TempDir()
	store := NewMemoryStore(root)
	for _, entry := range []MemoryEntry{
		{Name: "one", Description: "First note", Type: MemoryProject, Body: "# One\nfirst body"},
		{Name: "two", Description: "Second note", Type: MemoryProject, Body: "# Two\nsecond body"},
	} {
		if err := store.Write(entry); err != nil {
			t.Fatalf("Write(%s): %v", entry.Name, err)
		}
	}
	ctx := context.Background()
	saw := 0
	err := store.Consolidate(ctx, func(ctx context.Context, entries []MemoryEntry) ([]MemoryEntry, error) {
		saw = len(entries)
		return []MemoryEntry{
			{
				Name:        "merged",
				Description: "Merged notes",
				Type:        MemoryProject,
				Body:        "# Merged\nCombines one and two.",
			},
			{
				Name:        "merged",
				Description: "Merged notes",
				Type:        MemoryProject,
				Body:        "# Merged\nCombines one and two.",
			},
		}, nil
	})
	if err != nil {
		t.Fatalf("Consolidate: %v", err)
	}
	if saw != 2 {
		t.Fatalf("summarizer saw %d entries, want 2", saw)
	}
	if _, err := os.Stat(filepath.Join(root, "one.md")); !os.IsNotExist(err) {
		t.Fatalf("stale one.md still exists: %v", err)
	}
	if _, err := os.Stat(filepath.Join(root, "two.md")); !os.IsNotExist(err) {
		t.Fatalf("stale two.md still exists: %v", err)
	}
	if _, err := os.Stat(filepath.Join(root, "merged.md")); err != nil {
		t.Fatalf("merged.md missing: %v", err)
	}
	indexData, err := os.ReadFile(filepath.Join(root, "MEMORY.md"))
	if err != nil {
		t.Fatalf("read index: %v", err)
	}
	index := string(indexData)
	if strings.Count(index, "(merged.md)") != 1 {
		t.Fatalf("index should have one merged line:\n%s", index)
	}
	if strings.Contains(index, "(one.md)") || strings.Contains(index, "(two.md)") {
		t.Fatalf("index still references stale entries:\n%s", index)
	}
	if !strings.Contains(index, "[Merged](merged.md) — Merged notes") {
		t.Fatalf("index missing merged line:\n%s", index)
	}
	recalled, err := store.Recall("Combines", 3)
	if err != nil {
		t.Fatalf("Recall merged: %v", err)
	}
	if len(recalled) != 1 || recalled[0].Name != "merged" {
		t.Fatalf("Recall merged = %+v", recalled)
	}
}

func TestMemoryRejectsSecrets(t *testing.T) {
	root := t.TempDir()
	store := NewMemoryStore(root)
	cases := []struct {
		name string
		body string
	}{
		{"secret-api-key", "config has api_key=verysecret123"},
		{"secret-upper", "API_KEY=another-secret"},
		{"secret-sk", "token sk-test-not-real-abcdef"},
		{"secret-private-key", "-----BEGIN RSA PRIVATE KEY-----\nMIIB\n-----END RSA PRIVATE KEY-----"},
	}
	for _, tc := range cases {
		err := store.Write(MemoryEntry{
			Name:        tc.name,
			Description: "contains secret",
			Type:        MemoryReference,
			Body:        tc.body,
		})
		if err == nil {
			t.Fatalf("Write(%s) accepted secret material", tc.name)
		}
		if _, statErr := os.Stat(filepath.Join(root, tc.name+".md")); !os.IsNotExist(statErr) {
			t.Fatalf("secret entry %s was written to disk", tc.name)
		}
		if strings.Contains(err.Error(), "verysecret123") || strings.Contains(err.Error(), "sk-test-not-real") {
			t.Fatalf("error leaked secret value: %v", err)
		}
	}
	if _, err := os.Stat(filepath.Join(root, "MEMORY.md")); !os.IsNotExist(err) {
		// Index may exist only if a valid entry was written; none were.
		if data, readErr := os.ReadFile(filepath.Join(root, "MEMORY.md")); readErr == nil && strings.Contains(string(data), "secret-") {
			t.Fatalf("rejected entries leaked into index:\n%s", string(data))
		}
	}
	// A safe entry still works after rejections.
	if err := store.Write(MemoryEntry{
		Name:        "safe-note",
		Description: "Safe note",
		Type:        MemoryProject,
		Body:        "regular task notes without credentials",
	}); err != nil {
		t.Fatalf("safe Write failed: %v", err)
	}
}
