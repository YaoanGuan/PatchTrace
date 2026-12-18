package harness

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func writeSkillFile(t *testing.T, root, dir, content string) string {
	t.Helper()
	skillDir := filepath.Join(root, dir)
	if err := os.MkdirAll(skillDir, 0o755); err != nil {
		t.Fatalf("mkdir skill dir: %v", err)
	}
	path := filepath.Join(skillDir, "SKILL.md")
	if err := os.WriteFile(path, []byte(content), 0o644); err != nil {
		t.Fatalf("write SKILL.md: %v", err)
	}
	return path
}

func skillDoc(name, description, body string) string {
	return "---\nname: " + name + "\ndescription: " + description + "\n---\n\n" + body + "\n"
}

func setupSkillRoots(t *testing.T) (root1, root2 string) {
	t.Helper()
	root1 = t.TempDir()
	root2 = t.TempDir()
	writeSkillFile(t, root1, "alpha", skillDoc("alpha", "Alpha description", "# Alpha\nSECRET_ALPHA_BODY"))
	writeSkillFile(t, root1, "beta", skillDoc("beta", "Beta description", "# Beta\nSECRET_BETA_BODY"))
	writeSkillFile(t, root2, "alpha", skillDoc("alpha", "Second root alpha", "SECOND_ROOT_ALPHA_BODY"))
	return root1, root2
}

func TestSkillCatalogOnlyNamesDescriptions(t *testing.T) {
	root1, root2 := setupSkillRoots(t)
	l := NewSkillLoader(root1, root2)
	if err := l.Scan(); err != nil {
		t.Fatalf("Scan: %v", err)
	}
	catalog := l.Catalog()
	if !strings.Contains(catalog, "alpha") || !strings.Contains(catalog, "Alpha description") {
		t.Fatalf("catalog missing high-priority alpha metadata: %q", catalog)
	}
	if !strings.Contains(catalog, "beta") || !strings.Contains(catalog, "Beta description") {
		t.Fatalf("catalog missing beta metadata: %q", catalog)
	}
	if strings.Contains(catalog, "SECRET_ALPHA_BODY") || strings.Contains(catalog, "SECRET_BETA_BODY") || strings.Contains(catalog, "SECOND_ROOT_ALPHA_BODY") {
		t.Fatalf("catalog leaked skill body: %q", catalog)
	}
	if strings.Contains(catalog, "Second root alpha") {
		t.Fatalf("catalog did not let first root win: %q", catalog)
	}
	prompt := l.SystemPrompt("assistant")
	if !strings.Contains(prompt, "alpha") || !strings.Contains(prompt, "Alpha description") {
		t.Fatalf("system prompt missing catalog entry: %q", prompt)
	}
	if strings.Contains(prompt, "SECRET_ALPHA_BODY") || strings.Contains(prompt, "SECRET_BETA_BODY") {
		t.Fatalf("system prompt leaked skill body: %q", prompt)
	}
	names := l.CatalogNames()
	if len(names) != 2 || names[0] != "alpha" || names[1] != "beta" {
		t.Fatalf("CatalogNames() = %v, want [alpha beta]", names)
	}
}

func TestSkillLoadOnDemand(t *testing.T) {
	root1, root2 := setupSkillRoots(t)
	l := NewSkillLoader(root1, root2)
	if err := l.Scan(); err != nil {
		t.Fatalf("Scan: %v", err)
	}
	body, err := l.Load("beta")
	if err != nil {
		t.Fatalf("Load(beta): %v", err)
	}
	if !strings.Contains(body, "SECRET_BETA_BODY") || !strings.Contains(body, "name: beta") {
		t.Fatalf("Load did not return full SKILL.md: %q", body)
	}
	alpha, err := l.Load("alpha")
	if err != nil {
		t.Fatalf("Load(alpha): %v", err)
	}
	if !strings.Contains(alpha, "SECRET_ALPHA_BODY") || strings.Contains(alpha, "SECOND_ROOT_ALPHA_BODY") {
		t.Fatalf("Load(alpha) did not use first root: %q", alpha)
	}
}

func TestSkillUnknownNameError(t *testing.T) {
	root1, root2 := setupSkillRoots(t)
	l := NewSkillLoader(root1, root2)
	if err := l.Scan(); err != nil {
		t.Fatalf("Scan: %v", err)
	}
	_, err := l.Load("does-not-exist")
	if err == nil {
		t.Fatal("expected error for unknown skill")
	}
	msg := err.Error()
	if !strings.Contains(msg, "alpha") || !strings.Contains(msg, "beta") {
		t.Fatalf("unknown-skill error must list available skills: %q", msg)
	}
}

func TestSkillPathTraversalRejected(t *testing.T) {
	root1, root2 := setupSkillRoots(t)
	l := NewSkillLoader(root1, root2)
	if err := l.Scan(); err != nil {
		t.Fatalf("Scan: %v", err)
	}
	for _, bad := range []string{"../secret", "../../etc/passwd", "..", "alpha/../beta", `..\\secret`, "/etc/passwd"} {
		if _, err := l.Load(bad); err == nil {
			t.Fatalf("Load(%q) must be rejected", bad)
		}
	}
}

func TestSkillSymlinkEscapeRejected(t *testing.T) {
	root := t.TempDir()
	writeSkillFile(t, root, "good", skillDoc("good", "Good skill", "GOOD_BODY"))
	outside := t.TempDir()
	writeSkillFile(t, outside, "evil", skillDoc("evil", "Evil skill", "EVIL_BODY"))
	if err := os.Symlink(filepath.Join(outside, "evil"), filepath.Join(root, "evil")); err != nil {
		t.Skipf("symlink not supported: %v", err)
	}
	// Symlinked SKILL.md escaping the skill directory/root.
	badDir := filepath.Join(root, "badfile")
	if err := os.MkdirAll(badDir, 0o755); err != nil {
		t.Fatalf("mkdir: %v", err)
	}
	outsideFile := filepath.Join(outside, "evil", "SKILL.md")
	if err := os.Symlink(outsideFile, filepath.Join(badDir, "SKILL.md")); err != nil {
		t.Skipf("symlink not supported: %v", err)
	}

	l := NewSkillLoader(root)
	scanErr := l.Scan()
	if scanErr == nil {
		for _, name := range []string{"evil", "badfile"} {
			if _, err := l.Load(name); err == nil {
				t.Fatalf("symlink-escaping skill %q must not load", name)
			}
			for _, got := range l.CatalogNames() {
				if got == name {
					t.Fatalf("symlink-escaping skill %q must not appear in catalog", name)
				}
			}
		}
	}
	// Valid skill remains loadable regardless of whether Scan skips or errors.
	if scanErr != nil {
		l = NewSkillLoader(root)
		// Even if the strict scan errors, no escaped skill may be registered.
		_ = l.Scan()
	}
	if _, ok := l.entries["good"]; ok {
		if _, err := l.Load("good"); err != nil {
			t.Fatalf("valid skill should remain loadable: %v", err)
		}
	}
}

func TestSkillCatalogSharedButLoadedPerAgent(t *testing.T) {
	root1, root2 := setupSkillRoots(t)
	loaderA := NewSkillLoader(root1, root2)
	loaderB := NewSkillLoader(root1, root2)
	if err := loaderA.Scan(); err != nil {
		t.Fatalf("Scan A: %v", err)
	}
	if err := loaderB.Scan(); err != nil {
		t.Fatalf("Scan B: %v", err)
	}
	namesA := strings.Join(loaderA.CatalogNames(), ",")
	namesB := strings.Join(loaderB.CatalogNames(), ",")
	if namesA != namesB || namesA != "alpha,beta" {
		t.Fatalf("shared catalog mismatch: A=%q B=%q", namesA, namesB)
	}
	bodyA, err := loaderA.Load("alpha")
	if err != nil {
		t.Fatalf("Load A: %v", err)
	}
	bodyB, err := loaderB.Load("beta")
	if err != nil {
		t.Fatalf("Load B: %v", err)
	}
	msgsA := []Message{{Role: RoleSystem, Content: loaderA.SystemPrompt("assistant")}, {Role: RoleUser, Content: bodyA}}
	msgsB := []Message{{Role: RoleSystem, Content: loaderB.SystemPrompt("assistant")}, {Role: RoleUser, Content: bodyB}}
	joinedA := msgsA[0].Content + "\n" + msgsA[1].Content
	joinedB := msgsB[0].Content + "\n" + msgsB[1].Content
	if !strings.Contains(joinedA, "SECRET_ALPHA_BODY") || strings.Contains(joinedA, "SECRET_BETA_BODY") {
		t.Fatalf("agent A messages should contain only its loaded skill body")
	}
	if !strings.Contains(joinedB, "SECRET_BETA_BODY") || strings.Contains(joinedB, "SECRET_ALPHA_BODY") {
		t.Fatalf("agent B messages should contain only its loaded skill body")
	}
}

func TestSkillInvalidEntriesSkipped(t *testing.T) {
	root, _ := setupSkillRoots(t)
	// Missing frontmatter.
	writeSkillFile(t, root, "nofront", "# No Frontmatter\nBODY_NOFRONT")
	// Frontmatter name does not match directory name.
	writeSkillFile(t, root, "mismatch", skillDoc("other", "Mismatched", "BODY_MISMATCH"))
	// Directory without SKILL.md.
	if err := os.MkdirAll(filepath.Join(root, "empty"), 0o755); err != nil {
		t.Fatalf("mkdir: %v", err)
	}
	l := NewSkillLoader(root)
	if err := l.Scan(); err != nil {
		t.Fatalf("Scan: %v", err)
	}
	names := strings.Join(l.CatalogNames(), ",")
	if names != "alpha,beta" {
		t.Fatalf("invalid entries entered catalog: %q", names)
	}
	for _, bad := range []string{"nofront", "mismatch", "empty"} {
		if _, err := l.Load(bad); err == nil {
			t.Fatalf("invalid skill %q must not load", bad)
		}
	}
}
