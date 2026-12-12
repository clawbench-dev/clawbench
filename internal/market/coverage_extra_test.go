package market

import (
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestGetBytesSendsTokenAndCapsBody(t *testing.T) {
	var gotAuth string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		gotAuth = r.Header.Get("Authorization")
		switch r.URL.Path {
		case "/ok":
			_, _ = w.Write([]byte(`{"ok":true}`))
		case "/fail":
			w.WriteHeader(http.StatusInternalServerError)
		case "/big":
			_, _ = w.Write([]byte(strings.Repeat("x", 100)))
		}
	}))
	t.Cleanup(srv.Close)
	src := Source{ID: "s", Token: "secret"}

	body, err := getBytes(src, srv.URL+"/ok", 1024)
	if err != nil || string(body) != `{"ok":true}` {
		t.Fatalf("getBytes = %q err=%v", body, err)
	}
	if gotAuth != "Bearer secret" {
		t.Fatalf("Authorization = %q", gotAuth)
	}
	if _, err := getBytes(src, srv.URL+"/fail", 1024); err == nil {
		t.Fatal("a non-200 response must error")
	}
	if _, err := getBytes(src, srv.URL+"/big", 10); err == nil {
		t.Fatal("a body over the cap must error, not truncate")
	}
	if _, err := getBytes(src, "http://[::1", 10); err == nil {
		t.Fatal("an invalid URL must error")
	}
}

func TestDownloadToFileVerifiesAndReports(t *testing.T) {
	payload := []byte("archive-bytes")
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/fail" {
			w.WriteHeader(http.StatusBadGateway)
			return
		}
		_, _ = w.Write(payload)
	}))
	t.Cleanup(srv.Close)
	path := filepath.Join(t.TempDir(), "a.zip")
	// downloadToFile writes into a caller-created file (the real caller uses
	// os.CreateTemp), so pre-create it.
	if f, err := os.Create(path); err != nil {
		t.Fatal(err)
	} else {
		_ = f.Close()
	}

	sum, size, err := downloadToFile(Source{ID: "s"}, srv.URL+"/ok", path)
	if err != nil {
		t.Fatalf("download: %v", err)
	}
	want := sha256.Sum256(payload)
	if sum != hex.EncodeToString(want[:]) || size != int64(len(payload)) {
		t.Fatalf("sum=%s size=%d", sum, size)
	}
	if got, err := os.ReadFile(path); err != nil || !bytes.Equal(got, payload) {
		t.Fatalf("file = %q err=%v", got, err)
	}
	if _, _, err := downloadToFile(Source{ID: "s"}, srv.URL+"/fail", path); err == nil {
		t.Fatal("a non-200 download must error")
	}
	if _, _, err := downloadToFile(Source{ID: "s"}, "http://[::1", path); err == nil {
		t.Fatal("an invalid archive URL must error")
	}
}

func TestParsedSourceVariants(t *testing.T) {
	cases := []struct {
		name    string
		raw     string
		kind    string
		repo    string
		subdir  string
		wantErr bool
	}{
		{"relative", `"plugins/rel"`, pluginSrcRelative, "", "", false},
		{"unsafe relative", `"../escape"`, "", "", "", true},
		{"github", `{"source":"github","repo":"owner/repo","ref":"main"}`, pluginSrcGithub, "owner/repo", "", false},
		{"github via type", `{"type":"github","repo":"a/b"}`, pluginSrcGithub, "a/b", "", false},
		{"git-subdir", `{"source":"git-subdir","url":"https://x/y.git","path":"sub"}`, pluginSrcSubdir, "https://x/y.git", "sub", false},
		{"url", `{"source":"url","url":"https://x/y.git"}`, pluginSrcURL, "https://x/y.git", "", false},
		{"git", `{"source":"git","url":"https://x/y.git"}`, pluginSrcURL, "https://x/y.git", "", false},
		{"npm", `{"source":"npm","package":"pkg"}`, "unsupported", "", "", false},
		{"archive", `{"source":"archive"}`, "unsupported", "", "", false},
		{"command", `{"source":"command"}`, "unsupported", "", "", false},
		{"empty object", `{}`, "unsupported", "", "", false},
		{"invalid json", `123`, "", "", "", true},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			p := MarketplacePlugin{Name: "p", Source: json.RawMessage(tc.raw)}
			ps, err := p.parsedSource()
			if tc.wantErr {
				if err == nil {
					t.Fatalf("expected an error, got %+v", ps)
				}
				return
			}
			if err != nil {
				t.Fatalf("unexpected error: %v", err)
			}
			if ps.Kind != tc.kind || ps.Repo != tc.repo || ps.Subdir != tc.subdir {
				t.Fatalf("parsed = %+v", ps)
			}
		})
	}
}

func TestPickRemoteAndPackagePreferDocumentedRunners(t *testing.T) {
	remotes := []registryRemote{{Type: "sse", URL: "a"}, {Type: "streamable-http", URL: "b"}}
	if got := pickRemote(remotes); got.URL != "b" {
		t.Fatalf("pickRemote = %+v", got)
	}
	if got := pickRemote([]registryRemote{{Type: "sse", URL: "only"}}); got.URL != "only" {
		t.Fatalf("pickRemote fallback = %+v", got)
	}
	pkgs := []registryPackage{{RegistryType: "oci"}, {RegistryType: "pypi"}, {RegistryType: "npm"}}
	if got := pickPackage(pkgs); got.RegistryType != "npm" {
		t.Fatalf("pickPackage = %+v", got)
	}
	if got := pickPackage([]registryPackage{{RegistryType: "oci"}}); got.RegistryType != "oci" {
		t.Fatalf("pickPackage fallback = %+v", got)
	}
}

// TestInstallAppErrorPaths covers the pre-download rejections: no source, an
// unknown source, a source of the wrong kind, a missing entry, and a download
// failure.
func TestInstallAppErrorPaths(t *testing.T) {
	marketTestEnv(t)
	if _, _, _, err := InstallApp(InstallRequest{}); err == nil {
		t.Fatal("a missing source_id must error")
	}
	if _, _, _, err := InstallApp(InstallRequest{SourceID: "missing", ID: "x"}); err == nil {
		t.Fatal("an unknown source must error")
	}

	mcpSrc, err := AddSource(KindMCP, NewSourceRequest{Name: "m", Type: TypeMCPRegistry, URL: "https://mcp.example"})
	if err != nil {
		t.Fatal(err)
	}
	if _, _, _, err := InstallApp(InstallRequest{SourceID: mcpSrc.ID, ID: "x"}); err == nil {
		t.Fatal("an MCP source is not an app index")
	}

	sha := strings.Repeat("0", 64)
	idx := appIndexServer(t, `{"schemaVersion":1,"apps":[
		{"id":"good","name":"good","zipUrl":"http://127.0.0.1:1/nope.zip","sha256":"`+sha+`"}]}`)
	appSrc, err := AddSource(KindApps, NewSourceRequest{Name: "a", Type: TypeAppIndex, URL: idx.URL})
	if err != nil {
		t.Fatal(err)
	}
	if _, _, _, err := InstallApp(InstallRequest{SourceID: appSrc.ID, ID: "missing"}); err == nil {
		t.Fatal("an unknown app id must error")
	}
	if _, _, _, err := InstallApp(InstallRequest{SourceID: appSrc.ID, ID: "good"}); err == nil {
		t.Fatal("an unreachable archive must error")
	}
}

func TestFetchClientRedirectPolicy(t *testing.T) {
	via := make([]*http.Request, maxRedirects)
	if err := fetchClient.CheckRedirect(httptest.NewRequest(http.MethodGet, "https://x/y", http.NoBody), via); err == nil {
		t.Fatal("too many redirects must stop")
	}
	if err := fetchClient.CheckRedirect(httptest.NewRequest(http.MethodGet, "ftp://x/y", http.NoBody), nil); err == nil {
		t.Fatal("a non-http(s) redirect target must be refused")
	}
	if err := fetchClient.CheckRedirect(httptest.NewRequest(http.MethodGet, "https://x/y", http.NoBody), nil); err != nil {
		t.Fatalf("a normal redirect must pass: %v", err)
	}
}

func TestResolvePluginDirRejectsUnsupportedSources(t *testing.T) {
	marketTestEnv(t)
	root := t.TempDir()
	for _, raw := range []string{
		`{"source":"npm","package":"pkg"}`,
		`{"source":"github"}`,
	} {
		p := MarketplacePlugin{Name: "p", Source: json.RawMessage(raw)}
		if _, err := resolvePluginDir(Source{ID: "s"}, root, p); err == nil {
			t.Fatalf("source %s must be refused", raw)
		}
	}
}

func TestEnsureMarketplaceRejectsUnsafeSourceID(t *testing.T) {
	marketTestEnv(t)
	if _, err := ensureMarketplace(Source{ID: "..", Type: TypeClaudeMarketplace, URL: "file:///tmp/x"}); err == nil {
		t.Fatal("an unsafe source id must not produce a cache path")
	}
}
