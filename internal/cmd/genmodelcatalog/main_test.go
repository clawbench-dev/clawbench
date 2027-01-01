package main

import (
	"encoding/json"
	"flag"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

const sampleDoc = `{"anthropic":{"name":"Anthropic","npm":"@ai-sdk/anthropic","models":{"claude-x":{"id":"claude-x","name":"Claude X","limit":{"context":200000,"output":8000}}}}}`

func TestFetchLocalFile(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "api.json")
	require.NoError(t, os.WriteFile(path, []byte(sampleDoc), 0o644))
	got, err := fetch(path)
	require.NoError(t, err)
	assert.Equal(t, sampleDoc, string(got))
}

func TestFetchHTTP(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodGet {
			w.WriteHeader(http.StatusMethodNotAllowed)
			return
		}
		_, _ = w.Write([]byte(sampleDoc))
	}))
	defer srv.Close()
	got, err := fetch(srv.URL)
	require.NoError(t, err)
	assert.Equal(t, sampleDoc, string(got))
}

func TestFetchHTTPNon200(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusNotFound)
	}))
	defer srv.Close()
	_, err := fetch(srv.URL)
	require.Error(t, err)
	assert.Contains(t, err.Error(), "HTTP 404")
}

func TestRunWritesSnapshotFromLocalFile(t *testing.T) {
	dir := t.TempDir()
	src := filepath.Join(dir, "api.json")
	require.NoError(t, os.WriteFile(src, []byte(sampleDoc), 0o644))
	out := filepath.Join(dir, "nested", "builtin_catalog.json")
	require.NoError(t, run(src, out))
	b, err := os.ReadFile(out)
	require.NoError(t, err)
	assert.Contains(t, string(b), `"claude-x"`)
	// Compare the parsed field: on Windows src holds backslashes, which the
	// JSON encoder escapes as \\ — a raw substring check would never match.
	var snap struct {
		Source string `json:"source"`
	}
	require.NoError(t, json.Unmarshal(b, &snap))
	assert.Equal(t, src, snap.Source)
}

func TestRunRejectsUnusableCatalog(t *testing.T) {
	dir := t.TempDir()
	src := filepath.Join(dir, "api.json")
	require.NoError(t, os.WriteFile(src, []byte(`{}`), 0o644))
	err := run(src, filepath.Join(dir, "out.json"))
	require.Error(t, err)
}

// 下载失败但已有快照：沿用旧快照，不算失败（发布流水线靠它顶住网络抖动）。
func TestRunKeepsExistingSnapshotOnFetchError(t *testing.T) {
	dir := t.TempDir()
	out := filepath.Join(dir, "builtin_catalog.json")
	require.NoError(t, os.WriteFile(out, []byte(`{"old":true}`), 0o644))
	require.NoError(t, run(filepath.Join(dir, "missing.json"), out))
	b, err := os.ReadFile(out)
	require.NoError(t, err)
	assert.Equal(t, `{"old":true}`, string(b))
}

// 下载失败且没有已有快照：报错退出（不能静默写出空文件）。
func TestRunFailsWhenNoSnapshotExists(t *testing.T) {
	dir := t.TempDir()
	err := run(filepath.Join(dir, "missing.json"), filepath.Join(dir, "out.json"))
	require.Error(t, err)
	assert.Contains(t, err.Error(), "没有已有快照")
}

func TestRunRejectsMalformedDocument(t *testing.T) {
	dir := t.TempDir()
	src := filepath.Join(dir, "api.json")
	require.NoError(t, os.WriteFile(src, []byte(`{not json`), 0o644))
	require.Error(t, run(src, filepath.Join(dir, "out.json")))
}

// 输出目录建不出来（父路径是个普通文件）要报错，不能静默跳过。
func TestRunReportsMkdirFailure(t *testing.T) {
	dir := t.TempDir()
	src := filepath.Join(dir, "api.json")
	require.NoError(t, os.WriteFile(src, []byte(sampleDoc), 0o644))
	blocker := filepath.Join(dir, "blocker")
	require.NoError(t, os.WriteFile(blocker, []byte("x"), 0o644))
	err := run(src, filepath.Join(blocker, "out.json"))
	require.Error(t, err)
}

// 临时文件写不进去（同名目录占位）要报错。
func TestRunReportsWriteFailure(t *testing.T) {
	dir := t.TempDir()
	src := filepath.Join(dir, "api.json")
	require.NoError(t, os.WriteFile(src, []byte(sampleDoc), 0o644))
	out := filepath.Join(dir, "out.json")
	require.NoError(t, os.MkdirAll(out+".tmp", 0o755))
	require.Error(t, run(src, out))
}

// 目标位置被目录占着，重命名失败要报错。
func TestRunReportsRenameFailure(t *testing.T) {
	dir := t.TempDir()
	src := filepath.Join(dir, "api.json")
	require.NoError(t, os.WriteFile(src, []byte(sampleDoc), 0o644))
	out := filepath.Join(dir, "out.json")
	require.NoError(t, os.MkdirAll(out, 0o755))
	require.Error(t, run(src, out))
}

func TestFetchRejectsInvalidURL(t *testing.T) {
	_, err := fetch("http://bad host:99999/")
	require.Error(t, err)
}

func TestFetchReportsConnectionFailure(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {}))
	url := srv.URL
	srv.Close()
	_, err := fetch(url)
	require.Error(t, err)
}

// main 的成功路径：flag 解析 + run 写文件。
func TestMainWritesSnapshot(t *testing.T) {
	dir := t.TempDir()
	src := filepath.Join(dir, "api.json")
	require.NoError(t, os.WriteFile(src, []byte(sampleDoc), 0o644))
	out := filepath.Join(dir, "out.json")
	origArgs, origFlags := os.Args, flag.CommandLine
	flag.CommandLine = flag.NewFlagSet("genmodelcatalog", flag.ContinueOnError)
	os.Args = []string{"genmodelcatalog", "-url", src, "-out", out}
	t.Cleanup(func() { os.Args, flag.CommandLine = origArgs, origFlags })
	main()
	_, err := os.Stat(out)
	require.NoError(t, err)
}
