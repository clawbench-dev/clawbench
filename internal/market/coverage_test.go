package market

import (
	"errors"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"clawbench/internal/model"
)

// TestErrorString pins the two shapes the user sees: with and without a source.
func TestErrorString(t *testing.T) {
	if got := (&Error{Msg: "boom"}).Error(); got != "boom" {
		t.Fatalf("bare error = %q", got)
	}
	if got := (&Error{Source: "official", Msg: "boom"}).Error(); got != "official: boom" {
		t.Fatalf("sourced error = %q", got)
	}
}

// TestURLHelpers covers the two tiny helpers used when building request paths
// and error labels — a bad escape here turns an item id into a 404.
func TestURLHelpers(t *testing.T) {
	if got := hostOf("https://example.com/a/b?x=1"); got != "example.com/a/b" {
		t.Fatalf("hostOf = %q", got)
	}
	if got := hostOf("%%%"); got != "%%%" {
		t.Fatalf("unparseable URL should fall back to the raw string, got %q", got)
	}
	if got := escapePathSegments("owner/repo/skill name"); got != "owner/repo/skill%20name" {
		t.Fatalf("escapePathSegments = %q", got)
	}
}

func TestAllSourcesHasEveryKind(t *testing.T) {
	marketTestEnv(t)
	all := AllSources()
	if len(all) != 3 {
		t.Fatalf("AllSources keys = %d, want 3", len(all))
	}
	for _, kind := range []string{KindMCP, KindSkills, KindApps} {
		if _, ok := all[kind]; !ok {
			t.Fatalf("AllSources is missing %q", kind)
		}
	}
}

// TestInstallDispatchRejectsNonInstallableKinds keeps the apps / unknown-kind
// branches from silently delegating to an adapter.
func TestInstallDispatchRejectsNonInstallableKinds(t *testing.T) {
	marketTestEnv(t)
	if _, err := Install(KindApps, InstallRequest{}); err == nil {
		t.Fatal("apps must go through InstallApp, not Install")
	}
	if _, err := Install("bogus", InstallRequest{}); err == nil {
		t.Fatal("an unknown kind must error")
	}
	// Both installable kinds still resolve their source first; a missing
	// source is an error, not a panic.
	if _, err := Install(KindMCP, InstallRequest{SourceID: "missing"}); err == nil {
		t.Fatal("mcp install with a missing source must error")
	}
	if _, err := Install(KindSkills, InstallRequest{SourceID: "missing"}); err == nil {
		t.Fatal("skills install with a missing source must error")
	}
}

func TestSkillMarketDirValidatesSegments(t *testing.T) {
	dir := marketTestEnv(t)
	want := filepath.Join(dir, "skills", "market", "src", "owner", "repo", "slug")
	if got := skillMarketDir("src", "owner", "repo", "slug"); got != want {
		t.Fatalf("skillMarketDir = %q, want %q", got, want)
	}
	if got := skillMarketDir("..", "owner", "repo", "slug"); got != "" {
		t.Fatalf("unsafe segment must yield \"\", got %q", got)
	}
	model.DataDir = ""
	if got := skillMarketDir("src", "owner", "repo", "slug"); got != "" {
		t.Fatalf("empty DataDir must yield \"\", got %q", got)
	}
}

// appIndexServer serves one index.json at any path.
func appIndexServer(t *testing.T, body string) *httptest.Server {
	t.Helper()
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = w.Write([]byte(body))
	}))
	t.Cleanup(srv.Close)
	return srv
}

func TestAppIndexListFiltersAndDetail(t *testing.T) {
	marketTestEnv(t)
	sha := strings.Repeat("0", 64)
	body := `{"schemaVersion":1,"apps":[
		{"id":"good","name":"Good App","description":"an editor","version":"1.0.0","author":"me",
		 "zipUrl":"https://e.example/good.zip","sha256":"` + sha + `","size":10,"capabilities":["files"]},
		{"id":"other","name":"Other","description":"a viewer","version":"2.0.0",
		 "zipUrl":"https://e.example/other.zip","sha256":"` + sha + `"}
	]}`
	srv := appIndexServer(t, body)
	src := Source{ID: "idx", Type: TypeAppIndex, URL: srv.URL, Enabled: true}

	all, err := (appIndexAdapter{}).List(src, Cursor{}, 0)
	if err != nil {
		t.Fatalf("list: %v", err)
	}
	if len(all.Items) != 2 || all.Items[0].ID != "good" || all.Items[0].InstallName != "good" {
		t.Fatalf("all items = %+v", all.Items)
	}

	filtered, err := (appIndexAdapter{}).List(src, Cursor{Query: "EDITOR"}, 0)
	if err != nil {
		t.Fatalf("filtered list: %v", err)
	}
	if len(filtered.Items) != 1 || filtered.Items[0].ID != "good" {
		t.Fatalf("filtered items = %+v", filtered.Items)
	}

	d, err := (appIndexAdapter{}).Detail(src, "good")
	if err != nil {
		t.Fatalf("detail: %v", err)
	}
	if d.App == nil || d.App.Size != 10 || len(d.App.Capabilities) != 1 {
		t.Fatalf("app detail = %+v", d.App)
	}
	if _, err := (appIndexAdapter{}).Detail(src, "missing"); err == nil {
		t.Fatal("an unknown app must error")
	}
}

func TestAppIndexRejectsBadIDAndSchema(t *testing.T) {
	marketTestEnv(t)
	sha := strings.Repeat("0", 64)
	bad := appIndexServer(t, `{"schemaVersion":1,"apps":[
		{"id":"Bad_ID","name":"bad","zipUrl":"https://e.example/x.zip","sha256":"`+sha+`"}]}`)
	if _, err := (appIndexAdapter{}).Detail(Source{ID: "idx", Type: TypeAppIndex, URL: bad.URL}, "Bad_ID"); err == nil {
		t.Fatal("an id with invalid characters must error")
	}

	notJSON := appIndexServer(t, `<html>nope</html>`)
	if _, err := fetchAppIndex(Source{ID: "idx", Type: TypeAppIndex, URL: notJSON.URL}); err == nil {
		t.Fatal("a non-JSON index must error")
	}

	future := appIndexServer(t, `{"schemaVersion":2,"apps":[]}`)
	if _, err := fetchAppIndex(Source{ID: "idx", Type: TypeAppIndex, URL: future.URL}); err == nil {
		t.Fatal("an unknown schemaVersion must error")
	}
}

func TestResolveAppArchiveValidation(t *testing.T) {
	marketTestEnv(t)
	sha := strings.Repeat("0", 64)
	srv := appIndexServer(t, `{"schemaVersion":1,"apps":[
		{"id":"good","name":"good","zipUrl":"https://e.example/g.zip","sha256":"`+sha+`"},
		{"id":"nosha","name":"nosha","zipUrl":"https://e.example/n.zip"},
		{"id":"ftp","name":"ftp","zipUrl":"ftp://e.example/f.zip","sha256":"`+sha+`"}
	]}`)
	src := Source{ID: "idx", Type: TypeAppIndex, URL: srv.URL, Enabled: true}

	entry, zipURL, err := ResolveAppArchive(src, "good")
	if err != nil {
		t.Fatalf("resolve: %v", err)
	}
	if entry.ID != "good" || zipURL != "https://e.example/g.zip" {
		t.Fatalf("resolved %+v %q", entry, zipURL)
	}
	if _, _, err := ResolveAppArchive(src, "nosha"); err == nil {
		t.Fatal("an app without sha256 must be refused")
	}
	if _, _, err := ResolveAppArchive(src, "ftp"); err == nil {
		t.Fatal("a non-https archive must be refused")
	}
	if _, _, err := ResolveAppArchive(src, "missing"); err == nil {
		t.Fatal("an unknown app must error")
	}
}

// TestClaudeMarketplaceListAndDetail exercises the marketplace adapter against
// a local git repository (no network): list, search, relative and git plugin
// sources, and the owner field in both string and object forms.
func TestClaudeMarketplaceListAndDetail(t *testing.T) {
	marketTestEnv(t)
	pluginRepo := fakeGitRepo(t, map[string]string{
		"skills/alpha/SKILL.md": "# alpha body",
		"skills/beta/SKILL.md":  "# beta body",
		"commands/x.md":         "a command, not a skill",
		".mcp.json":             `{"mcpServers":{}}`,
	})
	manifest := `{"name":"mp","owner":{"name":"team"},"plugins":[
		{"name":"toolkit","description":"two skills","version":"1.2.0","author":"Alice",
		 "keywords":["dev"],"source":{"source":"git","url":"` + localFileURL(t, pluginRepo) + `"}},
		{"name":"rel","description":"a relative plugin","version":"0.1.0","source":"plugins/rel"}
	]}`
	marketRepo := fakeGitRepo(t, map[string]string{
		".claude-plugin/marketplace.json":   manifest,
		"plugins/rel/skills/gamma/SKILL.md": "---\nname: gamma\n---\n# gamma body",
	})
	src := Source{ID: "mp", Type: TypeClaudeMarketplace, URL: localFileURL(t, marketRepo), Enabled: true}

	res, err := (claudeMarketAdapter{}).List(src, Cursor{}, 0)
	if err != nil {
		t.Fatalf("list: %v", err)
	}
	if len(res.Items) != 2 {
		t.Fatalf("items = %+v", res.Items)
	}
	var toolkit Item
	for _, it := range res.Items {
		if it.ID == "toolkit" {
			toolkit = it
		}
	}
	if toolkit.Publisher != "team" || toolkit.Version != "1.2.0" || len(toolkit.Categories) != 1 {
		t.Fatalf("toolkit item = %+v", toolkit)
	}

	searched, err := (claudeMarketAdapter{}).List(src, Cursor{Query: "relative"}, 0)
	if err != nil || len(searched.Items) != 1 || searched.Items[0].ID != "rel" {
		t.Fatalf("search = %+v err=%v", searched.Items, err)
	}

	rel, err := (claudeMarketAdapter{}).Detail(src, "rel")
	if err != nil {
		t.Fatalf("detail rel: %v", err)
	}
	if rel.Skill == nil || rel.Skill.Files != 1 || !strings.Contains(rel.Skill.Preview, "gamma body") {
		t.Fatalf("rel detail = %+v", rel.Skill)
	}

	tk, err := (claudeMarketAdapter{}).Detail(src, "toolkit")
	if err != nil {
		t.Fatalf("detail toolkit: %v", err)
	}
	if tk.Skill == nil || tk.Skill.Files != 2 || tk.Publisher != "Alice" {
		t.Fatalf("toolkit detail = %+v", tk)
	}
	if !strings.Contains(tk.Skill.Preview, "alpha body") {
		t.Fatalf("preview = %q", tk.Skill.Preview)
	}

	if _, err := (claudeMarketAdapter{}).Detail(src, "missing"); err == nil {
		t.Fatal("an unknown plugin must error")
	}
}

// TestSkillsShDetailAndResolveInstall serves the saved skill page and checks
// both the detail view and the install resolution it drives.
func TestSkillsShDetailAndResolveInstall(t *testing.T) {
	dir := marketTestEnv(t)
	body := fixture(t, "detail.html")
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = w.Write(body)
	}))
	t.Cleanup(srv.Close)
	src := Source{ID: "skillssh", Type: TypeSkillsSh, URL: srv.URL, Enabled: true}

	d, err := (skillsShAdapter{}).Detail(src, "vercel-labs/skills/find-skills")
	if err != nil {
		t.Fatalf("detail: %v", err)
	}
	if d.Skill == nil || d.Publisher != "vercel-labs/skills" || d.Name != "find-skills" {
		t.Fatalf("detail = %+v", d)
	}
	wantDir := filepath.Join(dir, "skills", "market", "skillssh", "vercel-labs", "skills", "find-skills")
	if d.Skill.InstallDir != wantDir {
		t.Fatalf("install dir = %q, want %q", d.Skill.InstallDir, wantDir)
	}

	info, err := (skillsShAdapter{}).ResolveInstall(src, "vercel-labs/skills/find-skills")
	if err != nil {
		t.Fatalf("resolve: %v", err)
	}
	if info.RepoURL != "https://github.com/vercel-labs/skills" || info.Skill != "find-skills" {
		t.Fatalf("resolved install = %+v", info)
	}

	if _, err := (skillsShAdapter{}).Detail(src, "only/two"); err == nil {
		t.Fatal("an id that is not owner/repo/skill must error")
	}
}

func TestLedgerDeleteAndRecordAppInstall(t *testing.T) {
	ledgerEnv(t)
	writeLedger(KindApps, "app1", "src", "app1", "1.0.0", "hash1")
	if row, ok := LedgerRowFor(KindApps, "app1"); !ok || row.Version != "1.0.0" {
		t.Fatalf("row after write = %+v ok=%v", row, ok)
	}
	DeleteLedger(KindApps, "app1")
	if _, ok := LedgerRowFor(KindApps, "app1"); ok {
		t.Fatal("DeleteLedger must remove the row")
	}

	RecordAppInstall(Source{ID: "src"}, AppIndexEntry{ID: "app2", Version: "2.0.0", SHA256: "hash2"})
	row, ok := LedgerRowFor(KindApps, "app2")
	if !ok || row.SourceID != "src" || row.Version != "2.0.0" || row.Hash != "hash2" {
		t.Fatalf("recorded row = %+v ok=%v", row, ok)
	}
}

func TestSkillOutdatedAndContentHashEarlyReturns(t *testing.T) {
	marketTestEnv(t)
	// A row without a recorded hash is never outdated.
	if skillOutdated(Source{}, LedgerRow{LocalKey: "x", Hash: ""}) {
		t.Fatal("a row without a hash must not be outdated")
	}
	// A non-skills.sh source has no content hash to compare.
	if got := skillContentHash(Source{ID: "m", Type: TypeMCPRegistry}, "a/b/c"); got != "" {
		t.Fatalf("mcp content hash = %q", got)
	}
	// An unknown source type cannot be adapted.
	if got := skillContentHash(Source{ID: "u", Type: "nope"}, "a/b/c"); got != "" {
		t.Fatalf("unknown type content hash = %q", got)
	}
	// A page that cannot be fetched yields no hash rather than an error.
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		http.NotFound(w, r)
	}))
	t.Cleanup(srv.Close)
	if got := skillContentHash(Source{ID: "s", Type: TypeSkillsSh, URL: srv.URL}, "a/b/c"); got != "" {
		t.Fatalf("unreachable page content hash = %q", got)
	}
}

// TestErrorKindPropagates makes sure a typed market error survives errors.As
// through a helper, so handlers can map it to a status code.
func TestErrorKindPropagates(t *testing.T) {
	err := error(&Error{Kind: ErrVerify, Source: "s", Msg: "bad hash"})
	var me *Error
	if !errors.As(err, &me) || me.Kind != ErrVerify {
		t.Fatalf("errors.As lost the market error: %v", err)
	}
}

// TestInstallSkillsShClonesAndCopies drives the skills.sh install end to end
// against a local repository. The skill page names the canonical GitHub URL;
// a git insteadOf rule rewrites it to the fixture repo so both the clone and
// the HEAD lookup stay offline.
func TestInstallSkillsShClonesAndCopies(t *testing.T) {
	ledgerEnv(t)
	repo := fakeGitRepo(t, map[string]string{
		"README.md":                   "not a skill",
		"skills/find-skills/SKILL.md": "# find-skills body",
		"skills/find-skills/run.sh":   "echo hi",
	})
	t.Setenv("GIT_CONFIG_COUNT", "1")
	t.Setenv("GIT_CONFIG_KEY_0", "url."+localFileURL(t, repo)+".insteadOf")
	t.Setenv("GIT_CONFIG_VALUE_0", "https://github.com/vercel-labs/skills")

	body := fixture(t, "detail.html")
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = w.Write(body)
	}))
	t.Cleanup(srv.Close)
	src := Source{ID: "skillssh", Type: TypeSkillsSh, URL: srv.URL, Enabled: true}

	res, err := installSkillsSh(skillsShAdapter{}, src, InstallRequest{ID: "vercel-labs/skills/find-skills"})
	if err != nil {
		t.Fatalf("install: %v", err)
	}
	if !res.OK || res.Name != "find-skills" || res.Replaced {
		t.Fatalf("first install = %+v", res)
	}
	installed := filepath.Join(model.DataDir, "skills", "market", "skillssh", "vercel-labs", "skills", "find-skills", "SKILL.md")
	if _, err := os.Stat(installed); err != nil {
		t.Fatalf("skill was not copied: %v", err)
	}
	row, ok := LedgerRowFor(KindSkills, "find-skills")
	if !ok || row.ItemID != "vercel-labs/skills/find-skills" || row.Hash == "" {
		t.Fatalf("ledger row = %+v ok=%v (hash must record the repo HEAD)", row, ok)
	}

	// Reinstalling over the same directory reports Replaced.
	res, err = installSkillsSh(skillsShAdapter{}, src, InstallRequest{ID: "vercel-labs/skills/find-skills"})
	if err != nil || !res.Replaced {
		t.Fatalf("reinstall = %+v err=%v", res, err)
	}

	// Malformed and unsafe ids are refused before anything is fetched.
	if _, err := installSkillsSh(skillsShAdapter{}, src, InstallRequest{ID: "bad"}); err == nil {
		t.Fatal("an id that is not owner/repo/skill must error")
	}
	if _, err := installSkillsSh(skillsShAdapter{}, src, InstallRequest{ID: "a/../c"}); err == nil {
		t.Fatal("an unsafe path segment must error")
	}
}

// TestSmallHelpers pins the pure helpers that shape names, paths and URLs.
func TestSmallHelpers(t *testing.T) {
	dir := marketTestEnv(t)
	if latestLabel(KindSkills, Source{Type: TypeSkillsSh}, LedgerRow{}, nil) != "" {
		t.Fatal("skills have no version label")
	}
	lookup := func(string, string) *Detail {
		return &Detail{Item: Item{Version: "2.0.0"}}
	}
	if got := latestLabel(KindMCP, Source{Type: TypeMCPRegistry}, LedgerRow{}, lookup); got != "2.0.0" {
		t.Fatalf("latestLabel = %q", got)
	}
	if got := latestLabel(KindMCP, Source{Type: TypeMCPRegistry}, LedgerRow{}, func(string, string) *Detail { return nil }); got != "" {
		t.Fatalf("missing detail label = %q", got)
	}

	if got := suggestedNameFor(KindMCP, "My Server!"); got != SanitizeMCPServerName("My Server!") {
		t.Fatalf("mcp suggested name = %q", got)
	}
	if got := suggestedNameFor(KindSkills, "keep-me"); got != "keep-me" {
		t.Fatalf("skills suggested name = %q", got)
	}

	if _, err := marketCacheDir("", "x"); err == nil {
		t.Fatal("empty source id must be refused")
	}
	if _, err := marketCacheDir("s", ".."); err == nil {
		t.Fatal("unsafe slug must be refused")
	}
	if got, err := marketCacheDir("s", "x"); err != nil || !strings.Contains(got, filepath.Join(dir, "market", "checkouts")) {
		t.Fatalf("cache dir = %q err=%v", got, err)
	}

	for _, tc := range []struct {
		raw string
		ok  bool
	}{
		{"", false},
		{"https://github.com/a/b/", true},
		{"git@github.com:a/b.git", true},
		{"file:///tmp/x", true},
		{"not a url", false},
	} {
		if _, err := normalizeGitURL(tc.raw); (err == nil) != tc.ok {
			t.Fatalf("normalizeGitURL(%q) err=%v", tc.raw, err)
		}
	}
	if !looksLikeRepo("https://x") || looksLikeRepo("/tmp/x") {
		t.Fatal("looksLikeRepo misclassifies a local path")
	}
	if got := repoCheckoutURL("  "); got != "" {
		t.Fatalf("blank repo url = %q", got)
	}
	if got := repoCheckoutURL("/tmp/x"); got != "/tmp/x" {
		t.Fatalf("local repo url = %q", got)
	}
	if lastSegment("a/b/c") != "c" || lastSegment("c") != "c" {
		t.Fatal("lastSegment is wrong")
	}
}

// TestLedgerAndUpdatesWithoutDB checks the no-database early returns: a fresh
// install must never fail because the ledger is unavailable.
func TestLedgerAndUpdatesWithoutDB(t *testing.T) {
	marketTestEnv(t) // deliberately does NOT open the DB
	DeleteLedger(KindApps, "x")
	RecordAppInstall(Source{ID: "s"}, AppIndexEntry{ID: "x"})
	if rows, err := LedgerRows(KindApps); err != nil || rows != nil {
		t.Fatalf("rows without db = %+v err=%v", rows, err)
	}
	if _, ok := LedgerRowFor(KindApps, "x"); ok {
		t.Fatal("no row can exist without a db")
	}

	// An outdated check with a recorded hash still returns false when the
	// remote cannot be read.
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		http.NotFound(w, r)
	}))
	t.Cleanup(srv.Close)
	if skillOutdated(Source{ID: "s", Type: TypeSkillsSh, URL: srv.URL}, LedgerRow{ItemID: "a/b/c", Hash: "deadbeef"}) {
		t.Fatal("an unreachable page must not be reported as outdated")
	}
}

// TestBuiltinSourceNamesAreLocalized pins the official registry label to the
// locale tables while leaving the skills.sh brand name alone.
func TestBuiltinSourceNamesAreLocalized(t *testing.T) {
	marketTestEnv(t)
	origLang := model.Language
	t.Cleanup(func() { model.Language = origLang })

	model.Language = "en"
	if got := Sources(KindMCP)[0].Name; got != "Official MCP Registry" {
		t.Fatalf("en official name = %q", got)
	}
	if got := Sources(KindSkills)[0].Name; got != "skills.sh" {
		t.Fatalf("skills.sh brand name must not be replaced, got %q", got)
	}

	model.Language = "zh"
	if got := Sources(KindMCP)[0].Name; got != "官方 MCP 注册表" {
		t.Fatalf("zh official name = %q", got)
	}
}
