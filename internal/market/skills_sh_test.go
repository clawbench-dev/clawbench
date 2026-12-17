package market

import (
	"net/http"
	"net/http/httptest"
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
	marketTestEnv(t)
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
	if _, err := os.Stat(filepath.Join(srcDir, "run.sh")); err != nil {
		t.Fatalf("skill directory is not the one under the market env: %v", err)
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

// The site's UI search covers the whole index; filtering the homepage would
// miss anything below the first page (a real "playwright" query does).
func TestSkillsShSearchUsesSiteSearchEndpoint(t *testing.T) {
	marketTestEnv(t)
	var gotQuery, gotLimit string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/api/search" {
			http.NotFound(w, r)
			return
		}
		gotQuery = r.URL.Query().Get("q")
		gotLimit = r.URL.Query().Get("limit")
		_, _ = w.Write([]byte(`{"query":"playwright","count":3,"skills":[
			{"id":"microsoft/playwright-cli/playwright-cli","source":"microsoft/playwright-cli","skillId":"playwright-cli","name":"playwright-cli","installs":242464},
			{"id":"currents-dev/playwright-best-practices-skill/playwright-best-practices","source":"currents-dev/playwright-best-practices-skill","skillId":"playwright-best-practices","name":"playwright-best-practices","installs":119501},
			{"id":"broken-id","source":"x","name":"broken","installs":1}
		]}`))
	}))
	t.Cleanup(srv.Close)
	src := Source{ID: "skillssh", Type: TypeSkillsSh, URL: srv.URL, Enabled: true}

	res, err := skillsShAdapter{}.List(src, Cursor{Query: "playwright"}, 10)
	if err != nil {
		t.Fatalf("search: %v", err)
	}
	if gotQuery != "playwright" || gotLimit != "10" {
		t.Fatalf("upstream saw q=%q limit=%q", gotQuery, gotLimit)
	}
	// The malformed id is dropped instead of failing the whole search.
	if len(res.Items) != 2 {
		t.Fatalf("items = %d, want 2", len(res.Items))
	}
	first := res.Items[0]
	if first.ID != "microsoft/playwright-cli/playwright-cli" || first.Name != "playwright-cli" ||
		first.Publisher != "microsoft/playwright-cli" || first.Installs != 242464 || first.InstallName != "playwright-cli" {
		t.Fatalf("first item = %+v", first)
	}
}

func TestSkillsShSearchRejectsBadPayload(t *testing.T) {
	marketTestEnv(t)
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = w.Write([]byte(`<html>not json</html>`))
	}))
	t.Cleanup(srv.Close)
	src := Source{ID: "skillssh", Type: TypeSkillsSh, URL: srv.URL, Enabled: true}

	if _, err := (skillsShAdapter{}).List(src, Cursor{Query: "x"}, 10); err == nil {
		t.Fatal("a non-JSON search response must be an error")
	}
}
