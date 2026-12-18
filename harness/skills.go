package harness

import (
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"sync"
)

// SkillEntry is one discovered SKILL.md metadata record.
type SkillEntry struct {
	Name        string
	Description string
	Root        string
	Path        string
}

// SkillLoader discovers skills from priority-ordered roots, exposes only
// name/description in the catalog, and loads full SKILL.md content on demand.
// Every path is confined to its originating root, including through symlinks.
type SkillLoader struct {
	mu      sync.Mutex
	roots   []string
	entries map[string]SkillEntry
}

// NewSkillLoader creates a loader for the given roots in priority order
// (earlier roots win when skill names collide).
func NewSkillLoader(roots ...string) *SkillLoader {
	cleaned := make([]string, 0, len(roots))
	for _, root := range roots {
		root = strings.TrimSpace(root)
		if root == "" {
			continue
		}
		if abs, err := filepath.Abs(root); err == nil {
			root = abs
		}
		cleaned = append(cleaned, filepath.Clean(root))
	}
	return &SkillLoader{
		roots:   cleaned,
		entries: make(map[string]SkillEntry),
	}
}

// Scan walks the direct children of each configured root and indexes valid
// skills. Missing roots, missing SKILL.md, missing frontmatter, name/directory
// mismatches and paths escaping the root are skipped.
func (l *SkillLoader) Scan() error {
	if l == nil {
		return fmt.Errorf("harness: skill loader is nil")
	}
	l.mu.Lock()
	defer l.mu.Unlock()
	entries := make(map[string]SkillEntry)
	for _, root := range l.roots {
		rootReal, err := filepath.EvalSymlinks(root)
		if err != nil {
			if os.IsNotExist(err) {
				continue
			}
			return fmt.Errorf("harness: resolve skill root %q: %w", root, err)
		}
		info, err := os.Stat(rootReal)
		if err != nil {
			if os.IsNotExist(err) {
				continue
			}
			return fmt.Errorf("harness: stat skill root %q: %w", root, err)
		}
		if !info.IsDir() {
			continue
		}
		children, err := os.ReadDir(rootReal)
		if err != nil {
			return fmt.Errorf("harness: read skill root %q: %w", root, err)
		}
		for _, child := range children {
			dir := child.Name()
			if dir == "" || strings.HasPrefix(dir, ".") {
				continue
			}
			entryDir := filepath.Join(rootReal, dir)
			di, err := os.Stat(entryDir)
			if err != nil || !di.IsDir() {
				continue
			}
			skillPath := filepath.Join(entryDir, "SKILL.md")
			realPath, err := filepath.EvalSymlinks(skillPath)
			if err != nil {
				continue
			}
			if !pathWithin(rootReal, realPath) {
				continue
			}
			fi, err := os.Stat(realPath)
			if err != nil || fi.IsDir() {
				continue
			}
			data, err := os.ReadFile(realPath)
			if err != nil {
				continue
			}
			name, description, ok := parseSkillFrontmatter(string(data))
			if !ok || name != dir {
				continue
			}
			if _, exists := entries[name]; exists {
				continue
			}
			entries[name] = SkillEntry{
				Name:        name,
				Description: description,
				Root:        rootReal,
				Path:        realPath,
			}
		}
	}
	l.entries = entries
	return nil
}

// CatalogNames returns the sorted registered skill names.
func (l *SkillLoader) CatalogNames() []string {
	if l == nil {
		return nil
	}
	l.mu.Lock()
	defer l.mu.Unlock()
	names := make([]string, 0, len(l.entries))
	for name := range l.entries {
		names = append(names, name)
	}
	sort.Strings(names)
	return names
}

// Catalog renders one line per skill containing only name and description.
func (l *SkillLoader) Catalog() string {
	if l == nil {
		return ""
	}
	l.mu.Lock()
	defer l.mu.Unlock()
	names := make([]string, 0, len(l.entries))
	for name := range l.entries {
		names = append(names, name)
	}
	sort.Strings(names)
	lines := make([]string, 0, len(names))
	for _, name := range names {
		entry := l.entries[name]
		if entry.Description == "" {
			lines = append(lines, "- "+entry.Name)
			continue
		}
		lines = append(lines, "- "+entry.Name+": "+entry.Description)
	}
	return strings.Join(lines, "\n")
}

// SystemPrompt returns the role prompt fragment containing the shared skill
// catalog. Full skill bodies are never included here.
func (l *SkillLoader) SystemPrompt(role string) string {
	catalog := l.Catalog()
	if catalog == "" {
		return ""
	}
	role = strings.TrimSpace(role)
	header := "Available skills (load full instructions on demand):"
	if role != "" {
		header = "Available skills for " + role + " (load full instructions on demand):"
	}
	return header + "\n" + catalog
}

// Load returns the full SKILL.md content for a registered skill name.
func (l *SkillLoader) Load(name string) (string, error) {
	if l == nil {
		return "", fmt.Errorf("harness: skill loader is nil")
	}
	if err := validateSkillName(name); err != nil {
		return "", err
	}
	l.mu.Lock()
	defer l.mu.Unlock()
	entry, ok := l.entries[name]
	if !ok {
		available := make([]string, 0, len(l.entries))
		for n := range l.entries {
			available = append(available, n)
		}
		sort.Strings(available)
		list := "none"
		if len(available) > 0 {
			list = strings.Join(available, ", ")
		}
		return "", fmt.Errorf("harness: unknown skill %q; available: %s", name, list)
	}
	realPath, err := filepath.EvalSymlinks(entry.Path)
	if err != nil {
		return "", fmt.Errorf("harness: resolve skill %q: %w", name, err)
	}
	if !pathWithin(entry.Root, realPath) {
		return "", fmt.Errorf("harness: skill %q escapes root", name)
	}
	data, err := os.ReadFile(realPath)
	if err != nil {
		return "", fmt.Errorf("harness: read skill %q: %w", name, err)
	}
	return string(data), nil
}

func validateSkillName(name string) error {
	if name == "" {
		return fmt.Errorf("harness: skill name is required")
	}
	if name != strings.TrimSpace(name) || strings.Contains(name, "..") ||
		strings.ContainsAny(name, `/\`) || filepath.IsAbs(name) {
		return fmt.Errorf("harness: invalid skill name %q", name)
	}
	return nil
}

func pathWithin(rootReal, candidateReal string) bool {
	rel, err := filepath.Rel(rootReal, candidateReal)
	if err != nil || filepath.IsAbs(rel) {
		return false
	}
	if rel == "." || rel == ".." || strings.HasPrefix(rel, ".."+string(filepath.Separator)) {
		return false
	}
	return true
}

func parseSkillFrontmatter(content string) (name, description string, ok bool) {
	content = strings.ReplaceAll(content, "\r\n", "\n")
	content = strings.ReplaceAll(content, "\r", "\n")
	if !strings.HasPrefix(content, "---\n") {
		return "", "", false
	}
	rest := content[len("---\n"):]
	lines := strings.Split(rest, "\n")
	closed := false
	for _, line := range lines {
		if strings.TrimSpace(line) == "---" {
			closed = true
			break
		}
		key, value, found := strings.Cut(line, ":")
		if !found {
			continue
		}
		switch strings.TrimSpace(key) {
		case "name":
			name = strings.Trim(strings.TrimSpace(value), `"'`)
		case "description":
			description = strings.Trim(strings.TrimSpace(value), `"'`)
		}
	}
	if !closed || name == "" {
		return "", "", false
	}
	return name, description, true
}
