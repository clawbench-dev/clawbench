package market

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"

	"clawbench/internal/model"
	"clawbench/internal/store"
)

// marketTestEnv points DataDir at a temp dir and resets the market config.
func marketTestEnv(t *testing.T) string {
	t.Helper()
	origDataDir := model.DataDir
	origMarkets := model.ConfigInstance.Markets
	origMCP := model.ConfigInstance.MCP
	dir := t.TempDir()
	model.DataDir = dir
	model.ConfigInstance.Markets = model.MarketsConfig{}
	model.ConfigInstance.MCP = model.MCPConfig{}
	t.Cleanup(func() {
		model.DataDir = origDataDir
		model.ConfigInstance.Markets = origMarkets
		model.ConfigInstance.MCP = origMCP
		resetListCache()
	})
	return dir
}

func resetListCache() {
	listCacheMu.Lock()
	listCache = map[string]cacheEntry{}
	listCacheMu.Unlock()
}

// fakeMCPRegistry serves the v0.1 list and detail routes.
func fakeMCPRegistry(t *testing.T) *httptest.Server {
	t.Helper()
	mux := http.NewServeMux()
	mux.HandleFunc("/v0.1/servers", func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Query().Get("version") != "latest" {
			t.Errorf("list must request version=latest, got %q", r.URL.RawQuery)
		}
		_, _ = w.Write([]byte(`{"servers":[
			{"server":{"name":"io.github.modelcontextprotocol/filesystem","title":"Filesystem","description":"读写文件","version":"1.2.0",
				"packages":[{"registryType":"npm","identifier":"@modelcontextprotocol/server-filesystem","version":"1.2.0",
				"environmentVariables":[{"name":"TOKEN","isRequired":true,"isSecret":true,"description":"令牌"}]}]},
			 "_meta":{"io.modelcontextprotocol.registry/official":{"isLatest":true}}},
			{"server":{"name":"io.github.x/remote","title":"Remote","description":"远程服务","version":"2.0.0",
				"remotes":[{"type":"streamable-http","url":"https://mcp.example/mcp","headers":[{"name":"Authorization","isSecret":true}]}]},
			 "_meta":{"io.modelcontextprotocol.registry/official":{"isLatest":true}}},
			{"server":{"name":"io.github.x/old","title":"Old","description":"旧版本","version":"0.9.0"},
			 "_meta":{"io.modelcontextprotocol.registry/official":{"isLatest":false}}}
		],"metadata":{"nextCursor":"next-page"}}`))
	})
	mux.HandleFunc("/v0.1/servers/io.github.x%2Fremote/versions/latest", func(w http.ResponseWriter, r *http.Request) {
		_, _ = w.Write([]byte(`{"server":{"name":"io.github.x/remote","title":"Remote","description":"远程服务","version":"2.0.0",
			"remotes":[{"type":"streamable-http","url":"https://mcp.example/mcp"}]}}`))
	})
	mux.HandleFunc("/v0.1/servers/io.github.modelcontextprotocol%2Ffilesystem/versions/latest", func(w http.ResponseWriter, r *http.Request) {
		_, _ = w.Write([]byte(`{"server":{"name":"io.github.modelcontextprotocol/filesystem","title":"Filesystem","description":"读写文件","version":"1.2.0",
			"packages":[{"registryType":"npm","identifier":"@modelcontextprotocol/server-filesystem","version":"1.2.0",
			"environmentVariables":[{"name":"TOKEN","isRequired":true,"isSecret":true}]}]}}`))
	})
	srv := httptest.NewServer(mux)
	t.Cleanup(srv.Close)
	return srv
}

func addFakeSource(t *testing.T, kind, typ, url string) model.MarketSource {
	t.Helper()
	src, err := AddSource(kind, NewSourceRequest{Name: "fake", Type: typ, URL: url})
	if err != nil {
		t.Fatalf("AddSource: %v", err)
	}
	return src
}

func TestSourcesBuiltinAndCustom(t *testing.T) {
	marketTestEnv(t)
	got := Sources(KindMCP)
	if len(got) != 1 || got[0].ID != "official" || !got[0].Builtin || !got[0].Enabled {
		t.Fatalf("built-in mcp sources = %+v", got)
	}
	if s := Sources(KindSkills); len(s) != 1 || s[0].ID != "skillssh" {
		t.Fatalf("skills builtin = %+v", s)
	}
	if s := Sources(KindApps); len(s) != 0 {
		t.Fatalf("apps should have no built-in, got %+v", s)
	}
}

func TestAddSourceValidation(t *testing.T) {
	marketTestEnv(t)
	cases := []struct {
		name string
		req  NewSourceRequest
	}{
		{"empty name", NewSourceRequest{Type: TypeMCPRegistry, URL: "https://a.example"}},
		{"wrong type for kind", NewSourceRequest{Name: "x", Type: TypeAppIndex, URL: "https://a.example"}},
		{"bad scheme", NewSourceRequest{Name: "x", Type: TypeMCPRegistry, URL: "file:///etc/passwd"}},
		{"skills-sh not addable", NewSourceRequest{Name: "x", Type: TypeSkillsSh, URL: "https://a.example"}},
	}
	for _, c := range cases {
		if _, err := AddSource(KindMCP, c.req); err == nil {
			t.Errorf("%s: expected an error", c.name)
		}
	}
}

func TestTokenIsWriteOnly(t *testing.T) {
	marketTestEnv(t)
	src, err := AddSource(KindMCP, NewSourceRequest{Name: "corp", Type: TypeMCPRegistry, URL: "https://mcp.corp.example", Token: "secret-token"})
	if err != nil {
		t.Fatal(err)
	}
	for _, s := range Sources(KindMCP) {
		if s.ID == src.ID {
			if !s.HasToken {
				t.Fatal("has_token must be true")
			}
			if s.Token != "secret-token" {
				t.Fatalf("internal Source should carry the token for adapters, got %q", s.Token)
			}
			b, _ := json.Marshal(s)
			if strings.Contains(string(b), "secret-token") {
				t.Fatalf("token leaked into JSON: %s", b)
			}
		}
	}
}

func TestBuiltinDisableAndDeleteRules(t *testing.T) {
	marketTestEnv(t)
	if err := DeleteSource(KindMCP, "official"); err == nil {
		t.Fatal("built-in should not be deletable")
	}
	if _, err := UpdateSource(KindMCP, "official", UpdateSourceRequest{Name: strp("renamed")}); err == nil {
		t.Fatal("built-in should reject rename")
	}
	off := false
	if _, err := UpdateSource(KindMCP, "official", UpdateSourceRequest{Enabled: &off}); err != nil {
		t.Fatal(err)
	}
	if s := Sources(KindMCP); s[0].Enabled {
		t.Fatal("official should be disabled")
	}
	if len(EnabledSources(KindMCP)) != 0 {
		t.Fatal("no enabled sources expected")
	}
	on := true
	if _, err := UpdateSource(KindMCP, "official", UpdateSourceRequest{Enabled: &on}); err != nil {
		t.Fatal(err)
	}
	if !Sources(KindMCP)[0].Enabled {
		t.Fatal("official should be enabled again")
	}
}

func TestCustomSourceUpdateKeepsTokenAndDelete(t *testing.T) {
	marketTestEnv(t)
	src, err := AddSource(KindMCP, NewSourceRequest{Name: "a", Type: TypeMCPRegistry, URL: "https://a.example", Token: "t1"})
	if err != nil {
		t.Fatal(err)
	}
	kept, err := UpdateSource(KindMCP, src.ID, UpdateSourceRequest{Name: strp("b"), Token: strp("")})
	if err != nil {
		t.Fatal(err)
	}
	if kept.Name != "b" || !kept.HasToken {
		t.Fatalf("kept = %+v", kept)
	}
	if err := DeleteSource(KindMCP, src.ID); err != nil {
		t.Fatal(err)
	}
	if len(Sources(KindMCP)) != 1 {
		t.Fatal("custom source should be gone")
	}
	if err := DeleteSource(KindMCP, src.ID); err == nil {
		t.Fatal("deleting a missing source should be not-found")
	}
}

func TestMCPListFiltersNonLatest(t *testing.T) {
	marketTestEnv(t)
	srv := fakeMCPRegistry(t)
	src := addFakeSource(t, KindMCP, TypeMCPRegistry, srv.URL)
	res, err := List(KindMCP, src.ID, Cursor{}, 50)
	if err != nil {
		t.Fatal(err)
	}
	if len(res.Items) != 2 {
		t.Fatalf("expected 2 latest items, got %d: %+v", len(res.Items), res.Items)
	}
	if res.NextCursor != "next-page" {
		t.Fatalf("cursor = %q", res.NextCursor)
	}
	// install_name is the sanitized name segment (not the display title), which
	// is what the page compares against installed servers.
	if res.Items[0].InstallName != "filesystem" || res.Items[0].Name != "Filesystem" {
		t.Fatalf("first item name=%q install_name=%q", res.Items[0].Name, res.Items[0].InstallName)
	}
}

func TestListAllAggregatesEnabledSources(t *testing.T) {
	marketTestEnv(t)
	srv := fakeMCPRegistry(t)
	// Disable the built-in so the aggregate only hits the fake.
	off := false
	if _, err := UpdateSource(KindMCP, "official", UpdateSourceRequest{Enabled: &off}); err != nil {
		t.Fatal(err)
	}
	src := addFakeSource(t, KindMCP, TypeMCPRegistry, srv.URL)
	res, err := List(KindMCP, "all", Cursor{}, 50)
	if err != nil {
		t.Fatal(err)
	}
	if len(res.Items) != 2 {
		t.Fatalf("aggregate = %d items", len(res.Items))
	}
	for _, it := range res.Items {
		if it.SourceID != src.ID {
			t.Fatalf("item %s tagged with %q", it.ID, it.SourceID)
		}
	}
}

func TestDetailMCPPackageAndRemote(t *testing.T) {
	marketTestEnv(t)
	srv := fakeMCPRegistry(t)
	src := addFakeSource(t, KindMCP, TypeMCPRegistry, srv.URL)

	d, err := GetDetail(KindMCP, src.ID, "io.github.modelcontextprotocol/filesystem")
	if err != nil {
		t.Fatal(err)
	}
	if d.MCP == nil || d.Skill != nil || d.App != nil {
		t.Fatalf("only mcp should be present: %+v", d)
	}
	if d.MCP.Transport != "stdio" || d.MCP.Command != "npx" || d.MCP.SuggestedName != "filesystem" {
		t.Fatalf("mcp detail = %+v", d.MCP)
	}
	if len(d.MCP.Args) != 2 || d.MCP.Args[1] != "@modelcontextprotocol/server-filesystem@1.2.0" {
		t.Fatalf("args = %+v", d.MCP.Args)
	}
	if len(d.MCP.Env) != 1 || !d.MCP.Env[0].Secret {
		t.Fatalf("env = %+v", d.MCP.Env)
	}

	d, err = GetDetail(KindMCP, src.ID, "io.github.x/remote")
	if err != nil {
		t.Fatal(err)
	}
	if d.MCP.Transport != "http" || d.MCP.URL != "https://mcp.example/mcp" {
		t.Fatalf("remote = %+v", d.MCP)
	}
}

func TestInstallMCPMergesAndCollides(t *testing.T) {
	marketTestEnv(t)
	srv := fakeMCPRegistry(t)
	src := addFakeSource(t, KindMCP, TypeMCPRegistry, srv.URL)
	// A pre-existing unrelated server must survive.
	model.ConfigInstance.MCP.Servers = []model.MCPServer{{Name: "keep-me", Transport: "http", URL: "https://keep.example/mcp"}}

	res, err := InstallMCP(InstallRequest{SourceID: src.ID, ID: "io.github.x/remote", Env: map[string]string{"TOKEN": "x"}})
	if err != nil {
		t.Fatal(err)
	}
	if res.Name != "remote" || res.Version != "2.0.0" || res.Replaced {
		t.Fatalf("result = %+v", res)
	}
	if len(model.ConfigInstance.MCP.Servers) != 2 {
		t.Fatalf("servers = %+v", model.ConfigInstance.MCP.Servers)
	}
	var remote model.MCPServer
	for _, s := range model.ConfigInstance.MCP.Servers {
		if s.Name == "remote" {
			remote = s
		}
	}
	if remote.Transport != "http" || remote.URL != "https://mcp.example/mcp" {
		t.Fatalf("installed remote = %+v", remote)
	}

	// Same entry again: two names may point at the same URL, so this is a
	// plain second install under the given name → conflict with a suggestion.
	_, err = InstallMCP(InstallRequest{SourceID: src.ID, ID: "io.github.x/remote", Name: "remote"})
	var me *Error
	if err == nil || !asMarketErr(err, &me) || me.Kind != ErrConflict || me.SuggestedName != "remote-2" {
		t.Fatalf("expected conflict with suggestion remote-2, got %v", err)
	}

	// The suggestion, retried, installs under the free name as-is.
	if res, err = InstallMCP(InstallRequest{SourceID: src.ID, ID: "io.github.x/remote", Name: "remote-2"}); err != nil || res.Name != "remote-2" {
		t.Fatalf("suggested retry = %+v err=%v", res, err)
	}
	if len(model.ConfigInstance.MCP.Servers) != 3 {
		t.Fatalf("servers after suggestion retry = %+v", model.ConfigInstance.MCP.Servers)
	}

	// Replace keeps the name and overwrites in place.
	res, err = InstallMCP(InstallRequest{SourceID: src.ID, ID: "io.github.x/remote", Name: "remote-2", Replace: true})
	if err != nil {
		t.Fatal(err)
	}
	if !res.Replaced || len(model.ConfigInstance.MCP.Servers) != 3 {
		t.Fatalf("replace failed: %+v servers=%d", res, len(model.ConfigInstance.MCP.Servers))
	}
}

func TestInstallMCPStdioMissingRunnerIsRefused(t *testing.T) {
	marketTestEnv(t)
	srv := fakeMCPRegistry(t)
	src := addFakeSource(t, KindMCP, TypeMCPRegistry, srv.URL)
	// Point PATH at an empty dir so npx is definitely absent.
	t.Setenv("PATH", t.TempDir())
	_, err := InstallMCP(InstallRequest{SourceID: src.ID, ID: "io.github.modelcontextprotocol/filesystem"})
	var me *Error
	if err == nil || !asMarketErr(err, &me) || me.Kind != ErrRuntime {
		t.Fatalf("expected ErrRuntime, got %v", err)
	}
}

func TestSkillsMarketplaceWithoutManifestFailsClearly(t *testing.T) {
	marketTestEnv(t)
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		http.NotFound(w, r)
	}))
	t.Cleanup(srv.Close)
	src := addFakeSource(t, KindSkills, TypeClaudeMarketplace, "https://"+strings.TrimPrefix(srv.URL, "http://"))
	_, err := InstallSkill(InstallRequest{SourceID: src.ID, ID: "acme/tools/demo"})
	if err == nil {
		t.Fatal("a claude-marketplace source with no manifest must fail clearly")
	}
	var me *Error
	if !asMarketErr(err, &me) || me.Kind != ErrSource {
		t.Fatalf("expected ErrSource, got %v", err)
	}
}

func TestSkillSegmentValidation(t *testing.T) {
	if safeSegment("..") || safeSegment("a/b") || safeSegment(`a\b`) || safeSegment("") {
		t.Fatal("unsafe segments accepted")
	}
	if !safeSegment("demo") || !safeSegment("owner.repo") {
		t.Fatal("safe segments rejected")
	}
	if safeRelPath("../x") || safeRelPath("/etc/passwd") || safeRelPath(`C:\x`) {
		t.Fatal("unsafe rel paths accepted")
	}
	if !safeRelPath("scripts/run.sh") {
		t.Fatal("safe rel path rejected")
	}
}

func TestAppInstallSHA256Mismatch(t *testing.T) {
	marketTestEnv(t)
	payload := []byte("fake zip bytes")
	zipSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = w.Write(payload)
	}))
	t.Cleanup(zipSrv.Close)
	good := sha256.Sum256(payload)
	idx := fmt.Sprintf(`{"schemaVersion":1,"apps":[
		{"id":"good-app","name":"Good","version":"1.0.0","zipUrl":%q,"sha256":%q,"size":%d},
		{"id":"bad-app","name":"Bad","version":"1.0.0","zipUrl":%q,"sha256":"%s","size":%d}]}`,
		zipSrv.URL+"/a.zip", hex.EncodeToString(good[:]), len(payload),
		zipSrv.URL+"/b.zip", strings.Repeat("0", 64), len(payload))
	idxSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = w.Write([]byte(idx))
	}))
	t.Cleanup(idxSrv.Close)
	addFakeSource(t, KindApps, TypeAppIndex, idxSrv.URL)
	src := Sources(KindApps)[0]

	path, _, _, err := InstallApp(InstallRequest{SourceID: src.ID, ID: "good-app"})
	if err != nil {
		t.Fatalf("good app download: %v", err)
	}
	defer func() { _ = os.Remove(path) }()
	if _, err := os.Stat(path); err != nil {
		t.Fatal("archive should exist")
	}

	var me *Error
	if _, _, _, err := InstallApp(InstallRequest{SourceID: src.ID, ID: "bad-app"}); err == nil {
		t.Fatal("sha256 mismatch must fail")
	} else if !errors.As(err, &me) || me.Kind != ErrVerify {
		t.Fatalf("expected ErrVerify, got %v", err)
	}
}

func TestAppInstallRequiresSHA256(t *testing.T) {
	marketTestEnv(t)
	idxSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = w.Write([]byte(`{"schemaVersion":1,"apps":[{"id":"x","name":"X","zipUrl":"https://e.example/x.zip"}]}`))
	}))
	t.Cleanup(idxSrv.Close)
	addFakeSource(t, KindApps, TypeAppIndex, idxSrv.URL)
	src := Sources(KindApps)[0]
	if _, _, _, err := InstallApp(InstallRequest{SourceID: src.ID, ID: "x"}); err == nil {
		t.Fatal("an app without sha256 must be refused")
	}
}

func TestListUnknownSource(t *testing.T) {
	marketTestEnv(t)
	if _, err := List(KindMCP, "nope", Cursor{}, 10); err == nil {
		t.Fatal("unknown source should error")
	}
}

func asMarketErr(err error, target **Error) bool { return errors.As(err, target) }

func strp(s string) *string { return &s }

// ledgerEnv opens a real database in the temp data dir (the ledger writes to
// the market_installs table, so a fake is not enough).
func ledgerEnv(t *testing.T) {
	t.Helper()
	marketTestEnv(t)
	restore := store.SnapshotDBForTest()
	t.Cleanup(restore)
	t.Cleanup(func() { store.Close() })
	if err := store.Open(filepath.Join(model.DataDir, "ClawBench.db")); err != nil {
		t.Fatal(err)
	}
	if _, err := store.WriteExec(`CREATE TABLE IF NOT EXISTS market_installs (
		kind TEXT NOT NULL, local_key TEXT NOT NULL, source_id TEXT NOT NULL, item_id TEXT NOT NULL,
		version TEXT NOT NULL DEFAULT '', hash TEXT NOT NULL DEFAULT '',
		installed_at INTEGER NOT NULL, checked_at INTEGER NOT NULL DEFAULT 0,
		PRIMARY KEY (kind, local_key))`); err != nil {
		t.Fatal(err)
	}
}

func TestCheckUpdatesSkipsDisabledSourceAndReportsNewer(t *testing.T) {
	ledgerEnv(t)
	srv := fakeMCPRegistry(t)
	src := addFakeSource(t, KindMCP, TypeMCPRegistry, srv.URL)
	// The local server must still exist, or the row is skipped as stale.
	model.ConfigInstance.MCP.Servers = []model.MCPServer{{Name: "remote", Transport: "http", URL: "https://mcp.example/mcp"}}
	// One stale row (source enabled) and one whose source will be disabled.
	writeLedger(KindMCP, "remote", src.ID, "io.github.x/remote", "1.0.0", "")
	other := addFakeSource(t, KindMCP, TypeMCPRegistry, srv.URL)
	writeLedger(KindMCP, "old-src", other.ID, "io.github.x/remote", "1.0.0", "")
	off := false
	if _, err := UpdateSource(KindMCP, other.ID, UpdateSourceRequest{Enabled: &off}); err != nil {
		t.Fatal(err)
	}

	updates := CheckUpdates()
	if len(updates) != 1 {
		t.Fatalf("expected exactly one update, got %+v", updates)
	}
	u := updates[0]
	if u.Kind != KindMCP || u.LocalKey != "remote" || u.CurrentVersion != "1.0.0" || u.LatestVersion != "2.0.0" {
		t.Fatalf("update = %+v", u)
	}
}

func TestCheckUpdatesSameVersionIsNotReported(t *testing.T) {
	ledgerEnv(t)
	srv := fakeMCPRegistry(t)
	src := addFakeSource(t, KindMCP, TypeMCPRegistry, srv.URL)
	model.ConfigInstance.MCP.Servers = []model.MCPServer{{Name: "remote", Transport: "http", URL: "https://mcp.example/mcp"}}
	writeLedger(KindMCP, "remote", src.ID, "io.github.x/remote", "2.0.0", "")
	if u := CheckUpdates(); len(u) != 0 {
		t.Fatalf("same version should not be an update: %+v", u)
	}
}

func TestUpdateRequestForUnknownLedgerRow(t *testing.T) {
	ledgerEnv(t)
	if _, err := UpdateRequestFor(KindMCP, "nope"); err == nil {
		t.Fatal("missing ledger row must be not-found")
	}
}

func TestInstallWritesLedgerRow(t *testing.T) {
	ledgerEnv(t)
	srv := fakeMCPRegistry(t)
	src := addFakeSource(t, KindMCP, TypeMCPRegistry, srv.URL)
	res, err := InstallMCP(InstallRequest{SourceID: src.ID, ID: "io.github.x/remote", Name: "remote"})
	if err != nil {
		t.Fatal(err)
	}
	row, ok := LedgerRowFor(KindMCP, res.Name)
	if !ok || row.SourceID != src.ID || row.ItemID != "io.github.x/remote" || row.Version != "2.0.0" {
		t.Fatalf("ledger row = %+v ok=%v", row, ok)
	}
}

// installFromTempSource registers a skills-sh adapter pointed at a fake by
// installing through a custom source is impossible (skills-sh is built-in),
// so tests drive the adapter + writeSkillFiles directly and assert the flag the
// installer computes.
func TestCheckUpdatesSkipsUninstalledEntry(t *testing.T) {
	ledgerEnv(t)
	srv := fakeMCPRegistry(t)
	src := addFakeSource(t, KindMCP, TypeMCPRegistry, srv.URL)
	// Ledger says it is installed at 1.0.0, but the MCP list no longer has it.
	writeLedger(KindMCP, "remote", src.ID, "io.github.x/remote", "1.0.0", "")
	if u := CheckUpdates(); len(u) != 0 {
		t.Fatalf("an uninstalled entry must not be reported: %+v", u)
	}
	// Apps: the ledger row without a {DataDir}/apps/<id> directory is stale.
	writeLedger(KindApps, "gone", "any", "gone", "1.0.0", "")
	if u := CheckUpdates(); len(u) != 0 {
		t.Fatalf("a missing app directory must not be reported: %+v", u)
	}
}

func TestInstallMCPFreshNameIsNotRenamed(t *testing.T) {
	marketTestEnv(t)
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if strings.HasSuffix(r.URL.Path, "/v0.1/servers") {
			_, _ = w.Write([]byte(`{"servers":[{"server":{"name":"io.test/demo","title":"Demo","version":"1.0.0",
				"remotes":[{"type":"streamable-http","url":"https://mcp.example/demo"}]},
				"_meta":{"io.modelcontextprotocol.registry/official":{"isLatest":true}}}]}`))
			return
		}
		_, _ = w.Write([]byte(`{"server":{"name":"io.test/demo","title":"Demo","version":"1.0.0",
			"remotes":[{"type":"streamable-http","url":"https://mcp.example/demo"}]}}`))
	}))
	t.Cleanup(srv.Close)
	src := addFakeSource(t, KindMCP, TypeMCPRegistry, srv.URL)

	items, err := List(KindMCP, src.ID, Cursor{}, 50)
	if err != nil {
		t.Fatal(err)
	}
	if len(items.Items) != 1 || items.Items[0].InstallName != "demo" {
		t.Fatalf("install_name for io.test/demo = %+v", items.Items)
	}

	res, err := InstallMCP(InstallRequest{SourceID: src.ID, ID: "io.test/demo"})
	if err != nil {
		t.Fatal(err)
	}
	if res.Name != "demo" {
		t.Fatalf("fresh install stored %q, want %q", res.Name, "demo")
	}
	if len(model.ConfigInstance.MCP.Servers) != 1 || model.ConfigInstance.MCP.Servers[0].Name != "demo" {
		t.Fatalf("servers = %+v", model.ConfigInstance.MCP.Servers)
	}
}

// fakeGitRepo builds a bare git repository (file:// URL) whose only ref is
// main, from a map of files. git must be on PATH (the skill package already
// requires it).
func fakeGitRepo(t *testing.T, files map[string]string) string {
	t.Helper()
	work := t.TempDir()
	for rel, content := range files {
		full := filepath.Join(work, filepath.FromSlash(rel))
		if err := os.MkdirAll(filepath.Dir(full), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(full, []byte(content), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	run := func(args ...string) {
		cmd := exec.Command("git", args...)
		cmd.Dir = work
		cmd.Env = append(os.Environ(),
			"GIT_AUTHOR_NAME=t", "GIT_AUTHOR_EMAIL=t@example.com",
			"GIT_COMMITTER_NAME=t", "GIT_COMMITTER_EMAIL=t@example.com")
		if out, err := cmd.CombinedOutput(); err != nil {
			t.Fatalf("git %v: %v\n%s", args, err, out)
		}
	}
	run("init", "-q", "-b", "main")
	run("add", "-A")
	run("commit", "-q", "-m", "init")
	return work
}

// localFileURL renders an absolute path as a file:// URL that git, AddSource
// and normalizeGitURL all accept on POSIX and Windows (a raw Windows path
// contains backslashes, which are invalid in both JSON and a URL).
func localFileURL(t *testing.T, p string) string {
	t.Helper()
	abs, err := filepath.Abs(p)
	if err != nil {
		t.Fatal(err)
	}
	return (&url.URL{Scheme: "file", Path: filepath.ToSlash(abs)}).String()
}

func TestMarketplaceInstallWritesLedgerPerSkill(t *testing.T) {
	ledgerEnv(t)
	pluginRepo := fakeGitRepo(t, map[string]string{
		"skills/alpha/SKILL.md": "# alpha",
		"skills/beta/SKILL.md":  "# beta",
		"commands/x.md":         "not a skill",
	})
	manifest := `{"name":"mp","owner":{"name":"team"},"plugins":[
		{"name":"toolkit","description":"two skills","version":"1.2.0","source":{"source":"git","url":"` + localFileURL(t, pluginRepo) + `"}}]}`
	marketRepo := fakeGitRepo(t, map[string]string{".claude-plugin/marketplace.json": manifest})
	src, err := AddSource(KindSkills, NewSourceRequest{Name: "mp", Type: TypeClaudeMarketplace, URL: localFileURL(t, marketRepo)})
	if err != nil {
		t.Fatal(err)
	}

	// Whole plugin: one ledger row per skill, keyed by skill name.
	if _, err := InstallSkill(InstallRequest{SourceID: src.ID, ID: "toolkit"}); err != nil {
		t.Fatalf("install plugin: %v", err)
	}
	rows, err := LedgerRows(KindSkills)
	if err != nil {
		t.Fatal(err)
	}
	got := map[string]string{}
	for _, r := range rows {
		got[r.LocalKey] = r.ItemID
	}
	if len(got) != 2 || got["alpha"] != "toolkit/alpha" || got["beta"] != "toolkit/beta" {
		t.Fatalf("ledger rows = %+v", got)
	}

	// A single skill re-installs only itself and keeps its own key.
	if err := os.RemoveAll(filepath.Join(model.DataDir, "skills", "market", src.ID, "toolkit", "beta")); err != nil {
		t.Fatal(err)
	}
	if _, err := InstallSkill(InstallRequest{SourceID: src.ID, ID: "toolkit/alpha"}); err != nil {
		t.Fatalf("install single skill: %v", err)
	}
	row, ok := LedgerRowFor(KindSkills, "alpha")
	if !ok || row.ItemID != "toolkit/alpha" {
		t.Fatalf("alpha row = %+v ok=%v", row, ok)
	}
	if _, err := os.Stat(filepath.Join(model.DataDir, "skills", "market", src.ID, "toolkit", "beta")); err == nil {
		t.Fatal("installing one skill must not re-create the other")
	}

	// Update resolves through the ledger to the single-skill item.
	req, err := UpdateRequestFor(KindSkills, "alpha")
	if err != nil || req.ID != "toolkit/alpha" || req.SourceID != src.ID || !req.Replace {
		t.Fatalf("update request = %+v err=%v", req, err)
	}
}

func TestMCPUpdateKeepsSecretsAndBumpsVersion(t *testing.T) {
	ledgerEnv(t)
	var version atomic.Value
	version.Store("1.0.0")
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		v, _ := version.Load().(string)
		_, _ = w.Write([]byte(`{"server":{"name":"io.test/demo","title":"Demo","version":"` + v + `",
			"packages":[{"registryType":"npm","identifier":"@test/demo-mcp","version":"` + v + `",
			"environmentVariables":[{"name":"DEMO_TOKEN","isRequired":true,"isSecret":true}]}]}}`))
	}))
	t.Cleanup(srv.Close)
	src := addFakeSource(t, KindMCP, TypeMCPRegistry, srv.URL)

	if _, err := InstallMCP(InstallRequest{SourceID: src.ID, ID: "io.test/demo", Env: map[string]string{"DEMO_TOKEN": "abc"}}); err != nil {
		t.Fatal(err)
	}
	if got := model.ConfigInstance.MCP.Servers[0].Env["DEMO_TOKEN"]; got != "abc" {
		t.Fatalf("install env = %q", got)
	}

	version.Store("1.1.0")
	req, err := UpdateRequestFor(KindMCP, "demo")
	if err != nil {
		t.Fatal(err)
	}
	res, err := InstallMCP(req)
	if err != nil {
		t.Fatal(err)
	}
	if !res.Replaced || res.Version != "1.1.0" {
		t.Fatalf("update result = %+v", res)
	}
	got := model.ConfigInstance.MCP.Servers[0]
	if got.Env["DEMO_TOKEN"] != "abc" {
		t.Fatalf("update dropped the env secret: %+v", got)
	}
	if len(got.Args) != 2 || got.Args[1] != "@test/demo-mcp@1.1.0" {
		t.Fatalf("args not updated: %+v", got.Args)
	}
}

func TestMCPReplaceRemoteKeepsHeaders(t *testing.T) {
	marketTestEnv(t)
	srv := fakeMCPRegistry(t)
	src := addFakeSource(t, KindMCP, TypeMCPRegistry, srv.URL)
	model.ConfigInstance.MCP.Servers = []model.MCPServer{{
		Name: "remote", Transport: "http", URL: "https://old.example/mcp",
		Headers: map[string]string{"Authorization": "Bearer t"},
	}}
	if _, err := InstallMCP(InstallRequest{SourceID: src.ID, ID: "io.github.x/remote", Name: "remote", Replace: true}); err != nil {
		t.Fatal(err)
	}
	got := model.ConfigInstance.MCP.Servers[0]
	if got.URL != "https://mcp.example/mcp" || got.Headers["Authorization"] != "Bearer t" {
		t.Fatalf("replace = %+v", got)
	}
}

func TestAppDetailCapabilitiesAreNeverNull(t *testing.T) {
	marketTestEnv(t)
	idxSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = w.Write([]byte(`{"schemaVersion":1,"apps":[{"id":"x","name":"X","version":"1.0.0",` +
			`"zipUrl":"https://e.example/x.zip","sha256":"` + strings.Repeat("0", 64) + `"}]}`))
	}))
	t.Cleanup(idxSrv.Close)
	src := addFakeSource(t, KindApps, TypeAppIndex, idxSrv.URL)

	d, err := GetDetail(KindApps, src.ID, "x")
	if err != nil {
		t.Fatalf("detail: %v", err)
	}
	if d.App == nil {
		t.Fatal("detail has no app section")
	}
	// An index entry may omit capabilities; the wire value must still be an
	// array so clients can read its length without a null check.
	if d.App.Capabilities == nil {
		t.Fatal("capabilities must be an empty array, never null")
	}
}
