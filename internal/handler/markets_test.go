package handler

import (
	"archive/zip"
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"

	"clawbench/internal/apphost"
	"clawbench/internal/dbschema"
	"clawbench/internal/model"
	"clawbench/internal/store"
)

// marketHandlerEnv points DataDir at a temp dir and resets market config.
func marketHandlerEnv(t *testing.T) string {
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
	})
	return dir
}

func fakeRegistryServer(t *testing.T) *httptest.Server {
	t.Helper()
	mux := http.NewServeMux()
	mux.HandleFunc("/v0.1/servers/io.github.x%2Fremote/versions/latest", func(w http.ResponseWriter, r *http.Request) {
		_, _ = w.Write([]byte(`{"server":{"name":"io.github.x/remote","title":"Remote","description":"d","version":"2.0.0",
			"remotes":[{"type":"streamable-http","url":"https://mcp.example/mcp"}]}}`))
	})
	mux.HandleFunc("/v0.1/servers", func(w http.ResponseWriter, r *http.Request) {
		_, _ = w.Write([]byte(`{"servers":[{"server":{"name":"io.github.x/remote","title":"Remote","version":"2.0.0",
			"remotes":[{"type":"streamable-http","url":"https://mcp.example/mcp"}]},
			"_meta":{"io.modelcontextprotocol.registry/official":{"isLatest":true}}}]}`))
	})
	srv := httptest.NewServer(mux)
	t.Cleanup(srv.Close)
	return srv
}

func TestServeMarketsListsBuiltins(t *testing.T) {
	marketHandlerEnv(t)
	w := callHandler(ServeMarkets, newRequest(t, http.MethodGet, "/api/markets", nil))
	if w.Code != http.StatusOK {
		t.Fatalf("status = %d body=%s", w.Code, w.Body.String())
	}
	var resp map[string]map[string]any
	if err := json.Unmarshal(w.Body.Bytes(), &resp); err != nil {
		t.Fatal(err)
	}
	for _, k := range []string{"mcp", "skills", "apps"} {
		if _, ok := resp[k]; !ok {
			t.Fatalf("missing kind %s in %v", k, resp)
		}
	}
	if !strings.Contains(w.Body.String(), `"official"`) {
		t.Fatalf("expected the built-in official source: %s", w.Body.String())
	}
}

func TestMarketSourceCRUDAndTokenWriteOnly(t *testing.T) {
	marketHandlerEnv(t)
	body := map[string]any{"name": "corp", "type": "mcp-registry", "url": "https://mcp.corp.example", "token": "super-secret"}
	w := callHandler(func(w http.ResponseWriter, r *http.Request) {
		ServeMarketSources(w, r, "mcp")
	}, newRequest(t, http.MethodPost, "/api/markets/mcp/sources", body))
	if w.Code != http.StatusCreated {
		t.Fatalf("create = %d %s", w.Code, w.Body.String())
	}
	if strings.Contains(w.Body.String(), "super-secret") {
		t.Fatalf("token leaked in response: %s", w.Body.String())
	}
	var created struct {
		Source struct {
			ID string `json:"id"`
		} `json:"source"`
	}
	_ = json.Unmarshal(w.Body.Bytes(), &created)
	if !strings.HasPrefix(created.Source.ID, "custom-") {
		t.Fatalf("id = %q", created.Source.ID)
	}

	// Built-in cannot be deleted.
	w = callHandler(func(w http.ResponseWriter, r *http.Request) {
		ServeMarketSource(w, r, "mcp", "official")
	}, newRequest(t, http.MethodDelete, "/api/markets/mcp/sources/official", nil))
	if w.Code != http.StatusBadRequest {
		t.Fatalf("delete builtin = %d", w.Code)
	}

	// Custom can.
	w = callHandler(func(w http.ResponseWriter, r *http.Request) {
		ServeMarketSource(w, r, "mcp", created.Source.ID)
	}, newRequest(t, http.MethodDelete, "/api/markets/mcp/sources/"+created.Source.ID, nil))
	if w.Code != http.StatusNoContent {
		t.Fatalf("delete custom = %d", w.Code)
	}
}

func TestMarketPrefixRouting(t *testing.T) {
	marketHandlerEnv(t)
	srv := fakeRegistryServer(t)
	// Add a source pointed at the fake.
	w := callHandler(func(w http.ResponseWriter, r *http.Request) {
		ServeMarketSources(w, r, "mcp")
	}, newRequest(t, http.MethodPost, "/api/markets/mcp/sources",
		map[string]any{"name": "fake", "type": "mcp-registry", "url": srv.URL}))
	if w.Code != http.StatusCreated {
		t.Fatalf("add = %d %s", w.Code, w.Body.String())
	}
	var created struct {
		Source struct {
			ID string `json:"id"`
		} `json:"source"`
	}
	_ = json.Unmarshal(w.Body.Bytes(), &created)

	// items via the prefix router.
	w = callHandler(ServeMarketPrefix, newRequest(t, http.MethodGet, "/api/markets/mcp/items?source="+created.Source.ID, nil))
	if w.Code != http.StatusOK || !strings.Contains(w.Body.String(), `"io.github.x/remote"`) {
		t.Fatalf("items = %d %s", w.Code, w.Body.String())
	}

	// item detail.
	w = callHandler(ServeMarketPrefix, newRequest(t, http.MethodGet, "/api/markets/mcp/item?source="+created.Source.ID+"&id=io.github.x/remote", nil))
	if w.Code != http.StatusOK || !strings.Contains(w.Body.String(), `"transport":"http"`) {
		t.Fatalf("item = %d %s", w.Code, w.Body.String())
	}

	// unknown kind.
	w = callHandler(ServeMarketPrefix, newRequest(t, http.MethodGet, "/api/markets/nope/items", nil))
	if w.Code != http.StatusNotFound {
		t.Fatalf("unknown kind = %d", w.Code)
	}
}

func TestMarketInstallConflictThenReplace(t *testing.T) {
	marketHandlerEnv(t)
	srv := fakeRegistryServer(t)
	w := callHandler(func(w http.ResponseWriter, r *http.Request) {
		ServeMarketSources(w, r, "mcp")
	}, newRequest(t, http.MethodPost, "/api/markets/mcp/sources",
		map[string]any{"name": "fake", "type": "mcp-registry", "url": srv.URL}))
	var created struct {
		Source struct {
			ID string `json:"id"`
		} `json:"source"`
	}
	_ = json.Unmarshal(w.Body.Bytes(), &created)
	install := func(replace bool, name string) *httptest.ResponseRecorder {
		body := map[string]any{"source_id": created.Source.ID, "id": "io.github.x/remote", "replace": replace}
		if name != "" {
			body["name"] = name
		}
		return callHandler(func(w http.ResponseWriter, r *http.Request) {
			ServeMarketInstall(w, r, "mcp")
		}, newRequest(t, http.MethodPost, "/api/markets/mcp/install", body))
	}
	w0 := install(false, "")
	if w0.Code != http.StatusOK {
		t.Fatalf("first install = %d %s", w0.Code, w0.Body.String())
	}
	var first map[string]any
	_ = json.Unmarshal(w0.Body.Bytes(), &first)
	stored, _ := first["name"].(string)
	if stored == "" {
		t.Fatalf("install response has no name: %s", w0.Body.String())
	}
	// Same name again without replace: 409 plus a suggestion.
	w = install(false, stored)
	if w.Code != http.StatusConflict {
		t.Fatalf("collision = %d %s", w.Code, w.Body.String())
	}
	var conflict map[string]any
	_ = json.Unmarshal(w.Body.Bytes(), &conflict)
	if conflict["suggested_name"] == nil || conflict["suggested_name"] == stored {
		t.Fatalf("suggested_name = %v", conflict["suggested_name"])
	}
	// Same name WITH replace: 200, replaced=true.
	w = install(true, stored)
	if w.Code != http.StatusOK || !strings.Contains(w.Body.String(), `"replaced":true`) {
		t.Fatalf("replace = %d %s", w.Code, w.Body.String())
	}
}

// fakeAppIndex serves an index plus the matching zip.
func fakeAppIndex(t *testing.T) *httptest.Server {
	t.Helper()
	zipBytes := buildAppZip(t)
	sum := sha256Hex(zipBytes)
	mux := http.NewServeMux()
	mux.HandleFunc("/index.json", func(w http.ResponseWriter, r *http.Request) {
		_, _ = w.Write([]byte(`{"schemaVersion":1,"apps":[{"id":"hello","name":"Hello","version":"1.0.0",
			"zipUrl":"` + "http://" + r.Host + `/hello.zip","sha256":"` + sum + `","size":` + strconv.Itoa(len(zipBytes)) + `}]}`))
	})
	mux.HandleFunc("/hello.zip", func(w http.ResponseWriter, r *http.Request) {
		_, _ = w.Write(zipBytes)
	})
	srv := httptest.NewServer(mux)
	t.Cleanup(srv.Close)
	return srv
}

func TestMarketInstallAppEndToEnd(t *testing.T) {
	dataDir := marketHandlerEnv(t)
	srv := fakeAppIndex(t)
	appDir := filepath.Join(dataDir, "apps")
	reg := apphost.NewRegistry(appDir)
	if err := reg.Reload(); err != nil {
		t.Fatal(err)
	}
	SetAppHost(&AppHostRuntime{Registry: reg})
	t.Cleanup(func() { SetAppHost(nil) })

	w := callHandler(func(w http.ResponseWriter, r *http.Request) {
		ServeMarketSources(w, r, "apps")
	}, newRequest(t, http.MethodPost, "/api/markets/apps/sources",
		map[string]any{"name": "internal", "type": "clawbench-app-index", "url": srv.URL + "/index.json"}))
	if w.Code != http.StatusCreated {
		t.Fatalf("add = %d %s", w.Code, w.Body.String())
	}
	var created struct {
		Source struct {
			ID string `json:"id"`
		} `json:"source"`
	}
	_ = json.Unmarshal(w.Body.Bytes(), &created)

	w = callHandler(func(w http.ResponseWriter, r *http.Request) {
		ServeMarketInstall(w, r, "apps")
	}, newRequest(t, http.MethodPost, "/api/markets/apps/install",
		map[string]any{"source_id": created.Source.ID, "id": "hello"}))
	if w.Code != http.StatusOK {
		t.Fatalf("install app = %d %s", w.Code, w.Body.String())
	}
	if _, err := os.Stat(filepath.Join(appDir, "hello", "manifest.json")); err != nil {
		t.Fatalf("app not committed: %v", err)
	}
}

func TestMarketInstallAppRequiresHost(t *testing.T) {
	marketHandlerEnv(t)
	SetAppHost(nil)
	w := callHandler(func(w http.ResponseWriter, r *http.Request) {
		ServeMarketInstall(w, r, "apps")
	}, newRequest(t, http.MethodPost, "/api/markets/apps/install",
		map[string]any{"source_id": "x", "id": "y"}))
	if w.Code != http.StatusServiceUnavailable {
		t.Fatalf("status = %d", w.Code)
	}
}

// buildAppZip builds a minimal valid app archive (manifest at the root).
func buildAppZip(t *testing.T) []byte {
	t.Helper()
	var buf bytes.Buffer
	zw := zip.NewWriter(&buf)
	f, err := zw.Create("manifest.json")
	if err != nil {
		t.Fatal(err)
	}
	_, _ = f.Write([]byte(`{"id":"hello","name":"Hello","kind":"frontend","version":"1.0.0"}`))
	if err := zw.Close(); err != nil {
		t.Fatal(err)
	}
	return buf.Bytes()
}

func sha256Hex(b []byte) string {
	sum := sha256.Sum256(b)
	return hex.EncodeToString(sum[:])
}

func TestServeMarketUpdatesEmpty(t *testing.T) {
	marketHandlerEnv(t)
	w := callHandler(ServeMarketUpdates, newRequest(t, http.MethodGet, "/api/markets/updates", nil))
	if w.Code != http.StatusOK || !strings.Contains(w.Body.String(), `"updates":[]`) {
		t.Fatalf("updates = %d %s", w.Code, w.Body.String())
	}
	w = callHandler(ServeMarketUpdates, newRequest(t, http.MethodPost, "/api/markets/updates", nil))
	if w.Code != http.StatusMethodNotAllowed {
		t.Fatalf("post updates = %d", w.Code)
	}
}

func TestServeMarketUpdateUnknownLedger(t *testing.T) {
	marketHandlerEnv(t)
	w := callHandler(func(w http.ResponseWriter, r *http.Request) {
		ServeMarketUpdate(w, r, "mcp")
	}, newRequest(t, http.MethodPost, "/api/markets/mcp/update", map[string]any{"local_key": "nope"}))
	if w.Code != http.StatusNotFound {
		t.Fatalf("update unknown = %d %s", w.Code, w.Body.String())
	}
}

func TestMarketInstallAppFailureWritesNoLedger(t *testing.T) {
	dataDir := marketHandlerEnv(t)
	restore := store.SnapshotDBForTest()
	t.Cleanup(restore)
	t.Cleanup(func() { store.Close() })
	if err := store.Open(filepath.Join(dataDir, "ClawBench.db")); err != nil {
		t.Fatal(err)
	}
	if _, err := store.WriteExec(`CREATE TABLE IF NOT EXISTS market_installs (
		kind TEXT NOT NULL, local_key TEXT NOT NULL, source_id TEXT NOT NULL, item_id TEXT NOT NULL,
		version TEXT NOT NULL DEFAULT '', hash TEXT NOT NULL DEFAULT '',
		installed_at INTEGER NOT NULL, checked_at INTEGER NOT NULL DEFAULT 0,
		PRIMARY KEY (kind, local_key))`); err != nil {
		t.Fatal(err)
	}
	// 装应用会同步应用自带的工作流，这一步要读写 workflows 表。
	if _, err := store.WriteExec(dbschema.WorkflowsDDL); err != nil {
		t.Fatal(err)
	}
	srv := fakeAppIndex(t)
	appDir := filepath.Join(dataDir, "apps")
	reg := apphost.NewRegistry(appDir)
	if err := reg.Reload(); err != nil {
		t.Fatal(err)
	}
	SetAppHost(&AppHostRuntime{Registry: reg})
	t.Cleanup(func() { SetAppHost(nil) })

	w := callHandler(func(w http.ResponseWriter, r *http.Request) {
		ServeMarketSources(w, r, "apps")
	}, newRequest(t, http.MethodPost, "/api/markets/apps/sources",
		map[string]any{"name": "internal", "type": "clawbench-app-index", "url": srv.URL + "/index.json"}))
	var created struct {
		Source struct {
			ID string `json:"id"`
		} `json:"source"`
	}
	_ = json.Unmarshal(w.Body.Bytes(), &created)

	// A staged archive with a bad manifest fails at stage time: no ledger row.
	badZip := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Write(buildBadAppZip(t))
	}))
	t.Cleanup(badZip.Close)
	badSum := sha256Hex(buildBadAppZip(t))
	badIdx := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = w.Write([]byte(`{"schemaVersion":1,"apps":[{"id":"broken","name":"Broken","version":"1.0.0",
			"zipUrl":"` + badZip.URL + `/b.zip","sha256":"` + badSum + `"}]}`))
	}))
	t.Cleanup(badIdx.Close)
	w = callHandler(func(w http.ResponseWriter, r *http.Request) {
		ServeMarketSources(w, r, "apps")
	}, newRequest(t, http.MethodPost, "/api/markets/apps/sources",
		map[string]any{"name": "bad", "type": "clawbench-app-index", "url": badIdx.URL}))
	var badSrc struct {
		Source struct {
			ID string `json:"id"`
		} `json:"source"`
	}
	_ = json.Unmarshal(w.Body.Bytes(), &badSrc)
	w = callHandler(func(w http.ResponseWriter, r *http.Request) {
		ServeMarketInstall(w, r, "apps")
	}, newRequest(t, http.MethodPost, "/api/markets/apps/install",
		map[string]any{"source_id": badSrc.Source.ID, "id": "broken"}))
	if w.Code == http.StatusOK {
		t.Fatalf("broken app must not install: %s", w.Body.String())
	}
	var failed int
	if err := store.ReadDB().QueryRow(
		"SELECT COUNT(*) FROM market_installs WHERE local_key = 'broken'").Scan(&failed); err != nil {
		t.Fatal(err)
	}
	if failed != 0 {
		t.Fatalf("a failed install must not write a ledger row, got %d", failed)
	}

	// Success: the response carries the market shape and a ledger row exists.
	w = callHandler(func(w http.ResponseWriter, r *http.Request) {
		ServeMarketInstall(w, r, "apps")
	}, newRequest(t, http.MethodPost, "/api/markets/apps/install",
		map[string]any{"source_id": created.Source.ID, "id": "hello"}))
	if w.Code != http.StatusOK {
		t.Fatalf("install = %d %s", w.Code, w.Body.String())
	}
	var res map[string]any
	_ = json.Unmarshal(w.Body.Bytes(), &res)
	// The manifest's own display name wins over the index entry's.
	if res["ok"] != true || res["name"] != "Hello" || res["version"] != "1.0.0" || res["replaced"] != false {
		t.Fatalf("market install response = %v", res)
	}
	var rows int
	if err := store.ReadDB().QueryRow(
		"SELECT COUNT(*) FROM market_installs WHERE kind = 'apps' AND local_key = 'hello'").Scan(&rows); err != nil {
		t.Fatal(err)
	}
	if rows != 1 {
		t.Fatalf("successful install should write one ledger row, got %d", rows)
	}
}

// buildBadAppZip builds an archive whose manifest declares an unknown kind.
func buildBadAppZip(t *testing.T) []byte {
	t.Helper()
	var buf bytes.Buffer
	zw := zip.NewWriter(&buf)
	f, err := zw.Create("manifest.json")
	if err != nil {
		t.Fatal(err)
	}
	_, _ = f.Write([]byte(`{"id":"broken","name":"Broken","kind":"sideways"}`))
	if err := zw.Close(); err != nil {
		t.Fatal(err)
	}
	return buf.Bytes()
}
