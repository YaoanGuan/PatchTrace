package harness

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strings"
)

// MemoryType is the category stored in memory frontmatter metadata.type.
type MemoryType string

const (
	MemoryUser      MemoryType = "user"
	MemoryFeedback  MemoryType = "feedback"
	MemoryProject   MemoryType = "project"
	MemoryReference MemoryType = "reference"
)

// MemoryEntry is one Markdown memory file with frontmatter metadata.
type MemoryEntry struct {
	Name        string
	Description string
	Type        MemoryType
	Body        string
	Metadata    map[string]string
}

// MemorySummarizer produces a consolidated entry set from current entries.
type MemorySummarizer func(ctx context.Context, entries []MemoryEntry) ([]MemoryEntry, error)

// MemoryStore manages Markdown memory files confined to Root.
type MemoryStore struct {
	Root string
}

// NewMemoryStore creates a memory store rooted at root.
func NewMemoryStore(root string) *MemoryStore {
	return &MemoryStore{Root: root}
}

var (
	memorySlugRe = regexp.MustCompile(`^[a-z0-9]+(?:-[a-z0-9]+)*$`)
	secretChecks = []*regexp.Regexp{
		regexp.MustCompile(`(?i)api_key\s*=`),
		regexp.MustCompile(`(?i)(^|[^a-z0-9])sk-[a-z0-9]`),
		regexp.MustCompile(`(?i)-----BEGIN [A-Z0-9 ]*PRIVATE KEY-----`),
	}
)

func (s *MemoryStore) ensureRoot() error {
	if s == nil {
		return fmt.Errorf("harness: memory store is nil")
	}
	if strings.TrimSpace(s.Root) == "" {
		return fmt.Errorf("harness: memory root is required")
	}
	if err := os.MkdirAll(s.Root, 0o755); err != nil {
		return fmt.Errorf("harness: create memory root: %w", err)
	}
	return nil
}

func validateMemoryName(name string) error {
	if name == "" || len(name) > 128 || !memorySlugRe.MatchString(name) {
		return fmt.Errorf("harness: invalid memory name %q (slug required)", name)
	}
	return nil
}

func containsSecretValue(values ...string) bool {
	for _, v := range values {
		if v == "" {
			continue
		}
		for _, re := range secretChecks {
			if re.MatchString(v) {
				return true
			}
		}
	}
	return false
}

func normalizeMemoryEntry(e MemoryEntry) (MemoryEntry, error) {
	e.Name = strings.TrimSpace(e.Name)
	if err := validateMemoryName(e.Name); err != nil {
		return MemoryEntry{}, err
	}
	e.Description = strings.TrimSpace(e.Description)
	e.Body = strings.TrimSpace(e.Body)
	if e.Type == "" {
		e.Type = MemoryProject
	}
	switch e.Type {
	case MemoryUser, MemoryFeedback, MemoryProject, MemoryReference:
	default:
		return MemoryEntry{}, fmt.Errorf("harness: invalid memory type %q", e.Type)
	}
	cleanMeta := make(map[string]string, len(e.Metadata))
	for k, v := range e.Metadata {
		k = strings.TrimSpace(k)
		if k == "" || k == "type" {
			continue
		}
		cleanMeta[k] = strings.TrimSpace(v)
	}
	if len(cleanMeta) == 0 {
		cleanMeta = nil
	}
	e.Metadata = cleanMeta

	fields := []string{e.Name, e.Description, e.Body}
	for k, v := range e.Metadata {
		fields = append(fields, k, v)
	}
	if containsSecretValue(fields...) {
		return MemoryEntry{}, fmt.Errorf("harness: memory %q rejected: contains secret material", e.Name)
	}
	return e, nil
}

func formatMemoryEntry(e MemoryEntry) string {
	var b strings.Builder
	b.WriteString("---\n")
	b.WriteString("name: " + e.Name + "\n")
	b.WriteString("description: " + e.Description + "\n")
	b.WriteString("metadata:\n")
	b.WriteString("  type: " + string(e.Type) + "\n")
	keys := make([]string, 0, len(e.Metadata))
	for k := range e.Metadata {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	for _, k := range keys {
		b.WriteString("  " + k + ": " + e.Metadata[k] + "\n")
	}
	b.WriteString("---\n\n")
	b.WriteString(e.Body)
	b.WriteString("\n")
	return b.String()
}

func parseMemoryEntry(content string) (MemoryEntry, error) {
	content = strings.ReplaceAll(content, "\r\n", "\n")
	content = strings.ReplaceAll(content, "\r", "\n")
	if !strings.HasPrefix(content, "---\n") {
		return MemoryEntry{}, fmt.Errorf("harness: memory file missing frontmatter")
	}
	rest := content[len("---\n"):]
	lines := strings.Split(rest, "\n")
	closing := -1
	for i, line := range lines {
		if strings.TrimSpace(line) == "---" {
			closing = i
			break
		}
	}
	if closing < 0 {
		return MemoryEntry{}, fmt.Errorf("harness: memory frontmatter is not closed")
	}
	var entry MemoryEntry
	inMetadata := false
	for _, line := range lines[:closing] {
		if strings.TrimSpace(line) == "" {
			continue
		}
		indented := strings.HasPrefix(line, " ") || strings.HasPrefix(line, "\t")
		if indented && inMetadata {
			key, value, ok := strings.Cut(strings.TrimSpace(line), ":")
			if !ok {
				continue
			}
			key = strings.TrimSpace(key)
			value = strings.Trim(strings.TrimSpace(value), `"'`)
			if key == "type" {
				entry.Type = MemoryType(value)
				continue
			}
			if entry.Metadata == nil {
				entry.Metadata = make(map[string]string)
			}
			entry.Metadata[key] = value
			continue
		}
		key, value, ok := strings.Cut(line, ":")
		if !ok {
			inMetadata = false
			continue
		}
		key = strings.TrimSpace(key)
		value = strings.Trim(strings.TrimSpace(value), `"'`)
		inMetadata = false
		switch key {
		case "name":
			entry.Name = value
		case "description":
			entry.Description = value
		case "metadata":
			inMetadata = true
		}
	}
	entry.Body = strings.TrimSpace(strings.Join(lines[closing+1:], "\n"))
	if entry.Type == "" {
		entry.Type = MemoryProject
	}
	if err := validateMemoryName(entry.Name); err != nil {
		return MemoryEntry{}, err
	}
	return entry, nil
}

func (s *MemoryStore) entryPath(name string) string {
	return filepath.Join(s.Root, name+".md")
}

// Write validates and atomically writes one memory entry, then rebuilds the
// MEMORY.md index.
func (s *MemoryStore) Write(entry MemoryEntry) error {
	if err := s.ensureRoot(); err != nil {
		return err
	}
	normalized, err := normalizeMemoryEntry(entry)
	if err != nil {
		return err
	}
	path := s.entryPath(normalized.Name)
	if err := atomicWriteFile(path, []byte(formatMemoryEntry(normalized))); err != nil {
		return fmt.Errorf("harness: write memory %q: %w", normalized.Name, err)
	}
	return s.Index()
}

// Read loads one memory entry by slug name.
func (s *MemoryStore) Read(name string) (MemoryEntry, error) {
	if s == nil || strings.TrimSpace(s.Root) == "" {
		return MemoryEntry{}, fmt.Errorf("harness: memory store is nil")
	}
	name = strings.TrimSpace(name)
	if err := validateMemoryName(name); err != nil {
		return MemoryEntry{}, err
	}
	data, err := os.ReadFile(s.entryPath(name))
	if err != nil {
		return MemoryEntry{}, fmt.Errorf("harness: read memory %q: %w", name, err)
	}
	entry, err := parseMemoryEntry(string(data))
	if err != nil {
		return MemoryEntry{}, fmt.Errorf("harness: parse memory %q: %w", name, err)
	}
	if entry.Name != name {
		return MemoryEntry{}, fmt.Errorf("harness: memory file %q declares name %q", name, entry.Name)
	}
	return entry, nil
}

func (s *MemoryStore) listEntries() ([]MemoryEntry, error) {
	if s == nil || strings.TrimSpace(s.Root) == "" {
		return nil, fmt.Errorf("harness: memory store is nil")
	}
	dirEntries, err := os.ReadDir(s.Root)
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return nil, nil
		}
		return nil, fmt.Errorf("harness: read memory root: %w", err)
	}
	out := make([]MemoryEntry, 0)
	for _, de := range dirEntries {
		if de.IsDir() {
			continue
		}
		name := de.Name()
		if !strings.HasSuffix(name, ".md") || name == "MEMORY.md" {
			continue
		}
		slug := strings.TrimSuffix(name, ".md")
		if validateMemoryName(slug) != nil {
			continue
		}
		data, err := os.ReadFile(filepath.Join(s.Root, name))
		if err != nil {
			continue
		}
		entry, err := parseMemoryEntry(string(data))
		if err != nil || entry.Name != slug {
			continue
		}
		out = append(out, entry)
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Name < out[j].Name })
	return out, nil
}

func memoryTitle(entry MemoryEntry) string {
	for _, line := range strings.Split(entry.Body, "\n") {
		line = strings.TrimSpace(line)
		if strings.HasPrefix(line, "# ") {
			if title := strings.TrimSpace(strings.TrimPrefix(line, "# ")); title != "" {
				return title
			}
		}
	}
	return entry.Name
}

// Index rebuilds MEMORY.md from the current Markdown memory files.
func (s *MemoryStore) Index() error {
	if err := s.ensureRoot(); err != nil {
		return err
	}
	entries, err := s.listEntries()
	if err != nil {
		return err
	}
	var b strings.Builder
	b.WriteString("# Memory Index\n")
	for _, entry := range entries {
		line := fmt.Sprintf("- [%s](%s.md) — %s", memoryTitle(entry), entry.Name, entry.Description)
		b.WriteString(strings.TrimRight(line, " "))
		b.WriteString("\n")
	}
	if err := atomicWriteFile(filepath.Join(s.Root, "MEMORY.md"), []byte(b.String())); err != nil {
		return fmt.Errorf("harness: write memory index: %w", err)
	}
	return nil
}

// Recall returns entries matching any query keyword, ranked by match count and
// capped at limit (limit <= 0 means no cap).
func (s *MemoryStore) Recall(query string, limit int) ([]MemoryEntry, error) {
	entries, err := s.listEntries()
	if err != nil {
		return nil, err
	}
	terms := strings.Fields(strings.ToLower(strings.TrimSpace(query)))
	if len(terms) == 0 {
		return []MemoryEntry{}, nil
	}
	type scored struct {
		entry MemoryEntry
		score int
	}
	var matches []scored
	for _, entry := range entries {
		haystack := strings.ToLower(strings.Join([]string{entry.Name, entry.Description, entry.Body}, "\n"))
		score := 0
		for _, term := range terms {
			if strings.Contains(haystack, term) {
				score++
			}
		}
		if score > 0 {
			matches = append(matches, scored{entry: entry, score: score})
		}
	}
	sort.Slice(matches, func(i, j int) bool {
		if matches[i].score != matches[j].score {
			return matches[i].score > matches[j].score
		}
		return matches[i].entry.Name < matches[j].entry.Name
	})
	if limit > 0 && len(matches) > limit {
		matches = matches[:limit]
	}
	out := make([]MemoryEntry, 0, len(matches))
	for _, m := range matches {
		m.entry.Metadata = cloneMetadata(m.entry.Metadata)
		out = append(out, m.entry)
	}
	return out, nil
}

func cloneMetadata(in map[string]string) map[string]string {
	if len(in) == 0 {
		return nil
	}
	out := make(map[string]string, len(in))
	for k, v := range in {
		out[k] = v
	}
	return out
}

// Extract writes explicitly supplied extracted entries, skipping entries whose
// name and body already exist, and returns only the newly written entries.
func (s *MemoryStore) Extract(entries []MemoryEntry) ([]MemoryEntry, error) {
	if err := s.ensureRoot(); err != nil {
		return nil, err
	}
	written := make([]MemoryEntry, 0, len(entries))
	seen := make(map[string]string, len(entries))
	for _, raw := range entries {
		entry, err := normalizeMemoryEntry(raw)
		if err != nil {
			return nil, err
		}
		if prev, dup := seen[entry.Name]; dup && prev == entry.Body {
			continue
		}
		seen[entry.Name] = entry.Body
		existing, err := s.Read(entry.Name)
		if err == nil && strings.TrimSpace(existing.Body) == strings.TrimSpace(entry.Body) {
			continue
		}
		if err := s.Write(entry); err != nil {
			return nil, err
		}
		written = append(written, entry)
	}
	return written, nil
}

// Consolidate replaces memory files atomically with the summarizer output and
// rebuilds the index.
func (s *MemoryStore) Consolidate(ctx context.Context, summarize MemorySummarizer) error {
	if err := s.ensureRoot(); err != nil {
		return err
	}
	if summarize == nil {
		return fmt.Errorf("harness: memory summarizer is required")
	}
	if err := ctx.Err(); err != nil {
		return err
	}
	entries, err := s.listEntries()
	if err != nil {
		return err
	}
	results, err := summarize(ctx, entries)
	if err != nil {
		return fmt.Errorf("harness: consolidate memory: %w", err)
	}
	if err := ctx.Err(); err != nil {
		return err
	}
	unique := make(map[string]MemoryEntry, len(results))
	for _, raw := range results {
		entry, err := normalizeMemoryEntry(raw)
		if err != nil {
			return err
		}
		if prev, ok := unique[entry.Name]; ok && prev.Body == entry.Body && prev.Description == entry.Description {
			continue
		}
		unique[entry.Name] = entry
	}
	tmpDir, err := os.MkdirTemp(s.Root, ".consolidate-")
	if err != nil {
		return fmt.Errorf("harness: stage consolidated memory: %w", err)
	}
	defer os.RemoveAll(tmpDir)

	names := make([]string, 0, len(unique))
	for name := range unique {
		names = append(names, name)
	}
	sort.Strings(names)
	for _, name := range names {
		entry := unique[name]
		path := filepath.Join(tmpDir, name+".md")
		if err := os.WriteFile(path, []byte(formatMemoryEntry(entry)), 0o644); err != nil {
			return fmt.Errorf("harness: stage memory %q: %w", name, err)
		}
	}
	existing, err := os.ReadDir(s.Root)
	if err != nil {
		return fmt.Errorf("harness: read memory root: %w", err)
	}
	for _, de := range existing {
		if de.IsDir() {
			continue
		}
		name := de.Name()
		if name == "MEMORY.md" || !strings.HasSuffix(name, ".md") {
			continue
		}
		if err := os.Remove(filepath.Join(s.Root, name)); err != nil && !errors.Is(err, os.ErrNotExist) {
			return fmt.Errorf("harness: remove stale memory %q: %w", name, err)
		}
	}
	for _, name := range names {
		if err := os.Rename(filepath.Join(tmpDir, name+".md"), s.entryPath(name)); err != nil {
			return fmt.Errorf("harness: install consolidated memory %q: %w", name, err)
		}
	}
	return s.Index()
}
