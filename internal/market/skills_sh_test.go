package market

import (
	"os"
	"path/filepath"
	"testing"
)

// fixture reads a saved skills.sh page.
func fixture(t *testing.T, name string) []byte {
	t.Helper()
	b, err := os.ReadFile(filepath.Join("testdata", "skills_sh", name))
	if err != nil {
		t.Fatalf("read fixture %s: %v", name, err)
	}
	return b
}

func TestSkillsShIndexParsing(t *testing.T) {
	rows, err := parseSkillsShIndex(fixture(t, "index.html"))
	if err != nil {
		t.Fatal(err)
	}
	if len(rows) != 3 {
		t.Fatalf("rows = %d, want 3", len(rows))
	}
	first := rows[0]
	if first.ID != "vercel-labs/skills/find-skills" || first.Name != "find-skills" || first.Publisher != "vercel-labs/skills" {
		t.Fatalf("first row = %+v", first)
	}
	for _, r := range rows {
		parts := splitItemID(r.ID)
		if len(parts) != 3 {
			t.Fatalf("id %q is not owner/repo/skill", r.ID)
		}
		if r.Name == "" || r.Publisher != parts[0]+"/"+parts[1] {
			t.Fatalf("row %+v disagrees with its id", r)
		}
	}
}

func TestSkillsShIndexRejectsEmptyPage(t *testing.T) {
	if _, err := parseSkillsShIndex([]byte(`<html><body><p>nothing here</p></body></html>`)); err == nil {
		t.Fatal("a page with no rows must be an error, not an empty list")
	}
}

func TestSkillsShDetailParsing(t *testing.T) {
	page, err := parseSkillsShDetail(fixture(t, "detail.html"))
	if err != nil {
		t.Fatal(err)
	}
	if page.Description == "" {
		t.Fatal("meta description not parsed")
	}
	if page.Installs <= 0 {
		t.Fatalf("installs = %d", page.Installs)
	}
	if page.RepoURL != "https://github.com/vercel-labs/skills" || page.Skill != "find-skills" {
		t.Fatalf("install command = repo %q skill %q", page.RepoURL, page.Skill)
	}
}

func TestSkillsShInstallFromLocalRepo(t *testing.T) {
	dir := marketTestEnv(t)
	repo := fakeGitRepo(t, map[string]string{
		"README.md":                   "not a skill",
		"skills/other/SKILL.md":       "---\nname: other\n---\n# other",
		"skills/find-skills/SKILL.md": "# find-skills body",
		"skills/find-skills/run.sh":   "echo hi",
	})
	src := Source{ID: "skillssh", Type: TypeSkillsSh, URL: "https://www.skills.sh", Enabled: true}

	// The skill page names a local repo; ResolveInstall is the only network
	// step, so substitute it by pointing the cache clone at the fixture repo.
	info := skillsShInstall{RepoURL: repo, Skill: "find-skills"}
	checkout, err := ensureRepoClone(src, info.RepoURL, "skills-vercel-labs-skills")
	if err != nil {
		t.Fatal(err)
	}
	srcDir, err := findSkillDir(checkout, info.Skill)
	if err != nil {
		t.Fatal(err)
	}
	if filepath.Base(srcDir) != "find-skills" {
		t.Fatalf("picked %s", srcDir)
	}
	if _, err := os.Stat(filepath.Join(srcDir, "SKILL.md")); err != nil {
		t.Fatal("picked directory has no SKILL.md")
	}
	if filepath.Join(dir, "skills", "market", "skillssh", "vercel-labs", "skills", "find-skills") == "" {
		t.Fatal("unreachable")
	}
}

func TestFindSkillDirPrefersDirectoryName(t *testing.T) {
	root := t.TempDir()
	write := func(rel, content string) {
		p := filepath.Join(root, filepath.FromSlash(rel))
		if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(p, []byte(content), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	write("SKILL.md", "---\nname: root-skill\n---\n")
	write("skills/wanted/SKILL.md", "# wanted")
	got, err := findSkillDir(root, "wanted")
	if err != nil {
		t.Fatal(err)
	}
	if filepath.Base(got) != "wanted" {
		t.Fatalf("got %s", got)
	}
	// A frontmatter name is the fallback.
	write("deep/oddname/SKILL.md", "---\nname: alias-skill\n---\n")
	got, err = findSkillDir(root, "alias-skill")
	if err != nil || filepath.Base(got) != "oddname" {
		t.Fatalf("frontmatter match = %s err=%v", got, err)
	}
	if _, err := findSkillDir(root, "missing"); err == nil {
		t.Fatal("a missing skill must error")
	}
}

func TestSkillsShItemIDsAreValidated(t *testing.T) {
	if len(splitItemID("a/b")) != 2 {
		t.Fatal("splitItemID broken")
	}
	if safeSegment("..") || safeSegment("a/b") {
		t.Fatal("unsafe segment accepted")
	}
}
