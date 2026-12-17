package handler

import (
	"bytes"
	"encoding/json"
	"io"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
	"time"

	"clawbench/internal/dbschema"
	"clawbench/internal/filex"
	"clawbench/internal/model"
	"clawbench/internal/store"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func seedVirtualArchive(t *testing.T, projectDir string) string {
	t.Helper()
	archivePath := filepath.Join(projectDir, "test", "archives", "sample.zip")
	require.NoError(t, os.MkdirAll(filepath.Dir(archivePath), 0o755))
	writeTestZip(t, archivePath, map[string][]byte{
		"hello.txt":      []byte("hello archive"),
		"中文.txt":         []byte("中文内容"),
		"docs/readme.md": []byte("# readme"),
		"images/dot.png": []byte("\x89PNG\r\n\x1a\nfake"),
		"data.bin":       {0x00, 0x01, 0x02},
		"empty/":         {},
	})
	return archivePath
}

type virtualDirResp struct {
	Path   string `json:"path"`
	Parent any    `json:"parent"`
	Items  []struct {
		Name      string `json:"name"`
		Type      string `json:"type"`
		Size      int64  `json:"size"`
		Supported bool   `json:"supported"`
		Archive   bool   `json:"archive"`
		Virtual   bool   `json:"virtual"`
	} `json:"items"`
}

func TestListDirVirtualArchive(t *testing.T) {
	env, teardown := setupTestEnv(t)
	defer teardown()
	seedVirtualArchive(t, env.ProjectDir)

	// Parent directory lists the archive as a directory-like entry.
	req := archiveTestReq(t, http.MethodGet, "/api/dir?path="+url.QueryEscape("test/archives"), env.ProjectDir)
	w := callHandler(ListDir, req)
	assertOK(t, w)
	var resp virtualDirResp
	require.NoError(t, json.Unmarshal(w.Body.Bytes(), &resp))
	require.Len(t, resp.Items, 1)
	assert.Equal(t, "sample.zip", resp.Items[0].Name)
	assert.Equal(t, "dir", resp.Items[0].Type)
	assert.True(t, resp.Items[0].Archive)
	assert.False(t, resp.Items[0].Virtual)

	// Archive root listing: synthesized directories first, then files.
	req = archiveTestReq(t, http.MethodGet, "/api/dir?path="+url.QueryEscape("test/archives/sample.zip"), env.ProjectDir)
	w = callHandler(ListDir, req)
	assertOK(t, w)
	require.NoError(t, json.Unmarshal(w.Body.Bytes(), &resp))
	names := make([]string, 0, len(resp.Items))
	for _, it := range resp.Items {
		names = append(names, it.Name)
	}
	assert.Equal(t, []string{"docs", "empty", "images", "data.bin", "hello.txt", "中文.txt"}, names)
	for _, it := range resp.Items {
		assert.True(t, it.Virtual)
		if it.Name == "hello.txt" {
			assert.Equal(t, "file", it.Type)
			assert.Equal(t, int64(len("hello archive")), it.Size)
			assert.True(t, it.Supported)
		}
		if it.Name == "docs" || it.Name == "empty" || it.Name == "images" {
			assert.Equal(t, "dir", it.Type)
		}
	}

	// Nested directory listing.
	req = archiveTestReq(t, http.MethodGet, "/api/dir?path="+url.QueryEscape("test/archives/sample.zip/docs"), env.ProjectDir)
	w = callHandler(ListDir, req)
	assertOK(t, w)
	require.NoError(t, json.Unmarshal(w.Body.Bytes(), &resp))
	require.Len(t, resp.Items, 1)
	assert.Equal(t, "readme.md", resp.Items[0].Name)
	assert.Equal(t, "file", resp.Items[0].Type)

	// A file path is not a directory.
	req = archiveTestReq(t, http.MethodGet, "/api/dir?path="+url.QueryEscape("test/archives/sample.zip/hello.txt"), env.ProjectDir)
	w = callHandler(ListDir, req)
	assertErrorMsgKey(t, w, "NotADirectory")

	// Missing inner path.
	req = archiveTestReq(t, http.MethodGet, "/api/dir?path="+url.QueryEscape("test/archives/sample.zip/nope"), env.ProjectDir)
	w = callHandler(ListDir, req)
	assert.Equal(t, http.StatusNotFound, w.Code)
}

func TestServeProjectsVirtualArchive(t *testing.T) {
	env, teardown := setupTestEnv(t)
	defer teardown()
	archivePath := seedVirtualArchive(t, env.ProjectDir)

	for _, target := range []string{archivePath, filepath.Join(archivePath, "docs")} {
		req := archiveTestReq(t, http.MethodGet, "/api/projects?path="+url.QueryEscape(target), env.ProjectDir)
		w := callHandler(ServeProjects, req)
		assertOK(t, w)
		var resp virtualDirResp
		require.NoError(t, json.Unmarshal(w.Body.Bytes(), &resp))
		assert.NotEmpty(t, resp.Items)
	}
}

func TestServeDirTreeVirtualArchive(t *testing.T) {
	env, teardown := setupTestEnv(t)
	defer teardown()
	seedVirtualArchive(t, env.ProjectDir)

	req := archiveTestReq(t, http.MethodGet, "/api/dir/tree?path="+url.QueryEscape("test/archives/sample.zip")+"&max=100", env.ProjectDir)
	w := callHandler(ServeDirTree, req)
	assertOK(t, w)
	var resp struct {
		Items []struct {
			Name     string `json:"name"`
			Type     string `json:"type"`
			Children []struct {
				Name     string `json:"name"`
				Type     string `json:"type"`
				Children []struct {
					Name string `json:"name"`
				} `json:"children"`
			} `json:"children"`
		} `json:"items"`
	}
	require.NoError(t, json.Unmarshal(w.Body.Bytes(), &resp))
	foundDocs := false
	for _, it := range resp.Items {
		if it.Name == "docs" {
			foundDocs = true
			require.Len(t, it.Children, 1)
			assert.Equal(t, "readme.md", it.Children[0].Name)
		}
	}
	assert.True(t, foundDocs)

	// Parent directory tree descends into the archive node too.
	req = archiveTestReq(t, http.MethodGet, "/api/dir/tree?path="+url.QueryEscape("test/archives")+"&max=100", env.ProjectDir)
	w = callHandler(ServeDirTree, req)
	assertOK(t, w)
	require.NoError(t, json.Unmarshal(w.Body.Bytes(), &resp))
	require.Len(t, resp.Items, 1)
	assert.Equal(t, "sample.zip", resp.Items[0].Name)
	assert.NotEmpty(t, resp.Items[0].Children)
}

func TestGetFileVirtualArchive(t *testing.T) {
	env, teardown := setupTestEnv(t)
	defer teardown()
	archivePath := seedVirtualArchive(t, env.ProjectDir)

	req := archiveTestReq(t, http.MethodGet, "/api/fs/file/test/archives/sample.zip/hello.txt", env.ProjectDir)
	w := callHandler(GetFile, req)
	assertOK(t, w)
	var file struct {
		Content  string `json:"content"`
		Name     string `json:"name"`
		Path     string `json:"path"`
		Size     int64  `json:"size"`
		IsBinary bool   `json:"isBinary"`
	}
	require.NoError(t, json.Unmarshal(w.Body.Bytes(), &file))
	assert.Equal(t, "hello archive", file.Content)
	assert.Equal(t, "hello.txt", file.Name)
	assert.Equal(t, "test/archives/sample.zip/hello.txt", file.Path)
	assert.Equal(t, int64(len("hello archive")), file.Size)
	assert.False(t, file.IsBinary)

	// Nested entry and absolute target form.
	req = archiveTestReq(t, http.MethodGet, "/api/fs/file?target="+url.QueryEscape(filepath.Join(archivePath, "docs", "readme.md")), env.ProjectDir)
	w = callHandler(GetFile, req)
	assertOK(t, w)
	require.NoError(t, json.Unmarshal(w.Body.Bytes(), &file))
	assert.Equal(t, "# readme", file.Content)
	// target= 走的是「外部路径」形态：ResponsePath 对外部文件返回它拿到的
	// 那个绝对路径，不做分隔符转换（Windows 上就是反斜杠）——项目内文件才转
	// 成相对 + 正斜杠。同文件的另一个用例 TestGetFile_ExternalPath_UnderRoot
	// 也钉着这条。
	assert.Equal(t, filepath.Join(archivePath, "docs", "readme.md"), file.Path)

	// Binary entry reports isBinary without content.
	req = archiveTestReq(t, http.MethodGet, "/api/fs/file/test/archives/sample.zip/data.bin", env.ProjectDir)
	w = callHandler(GetFile, req)
	assertOK(t, w)
	require.NoError(t, json.Unmarshal(w.Body.Bytes(), &file))
	assert.True(t, file.IsBinary)
	assert.Empty(t, file.Content)

	// forceText returns sanitized content for a binary entry.
	req = archiveTestReq(t, http.MethodGet, "/api/fs/file/test/archives/sample.zip/data.bin?forceText=1", env.ProjectDir)
	w = callHandler(GetFile, req)
	assertOK(t, w)
	file = struct {
		Content  string `json:"content"`
		Name     string `json:"name"`
		Path     string `json:"path"`
		Size     int64  `json:"size"`
		IsBinary bool   `json:"isBinary"`
	}{}
	require.NoError(t, json.Unmarshal(w.Body.Bytes(), &file))
	assert.False(t, file.IsBinary)
	assert.NotEmpty(t, file.Content)

	// Missing entry is a 404.
	req = archiveTestReq(t, http.MethodGet, "/api/fs/file/test/archives/sample.zip/missing.txt", env.ProjectDir)
	w = callHandler(GetFile, req)
	assert.Equal(t, http.StatusNotFound, w.Code)
}

func TestServeLocalFileVirtualArchive(t *testing.T) {
	env, teardown := setupTestEnv(t)
	defer teardown()
	archivePath := seedVirtualArchive(t, env.ProjectDir)

	req := archiveTestReq(t, http.MethodGet, "/api/fs/raw/test/archives/sample.zip/images/dot.png", env.ProjectDir)
	w := callHandler(ServeLocalFile, req)
	assertOK(t, w)
	assert.Equal(t, "image/png", w.Header().Get("Content-Type"))
	assert.Equal(t, []byte("\x89PNG\r\n\x1a\nfake"), w.Body.Bytes())

	// Download form forces attachment with the entry's base name.
	req = archiveTestReq(t, http.MethodGet, "/api/fs/raw/test/archives/sample.zip/images/dot.png?download=1", env.ProjectDir)
	w = callHandler(ServeLocalFile, req)
	assertOK(t, w)
	assert.Contains(t, w.Header().Get("Content-Disposition"), "dot.png")

	// Absolute target form.
	req = archiveTestReq(t, http.MethodGet, "/api/fs/raw?target="+url.QueryEscape(filepath.Join(archivePath, "images", "dot.png")), env.ProjectDir)
	w = callHandler(ServeLocalFile, req)
	assertOK(t, w)
	assert.Equal(t, "image/png", w.Header().Get("Content-Type"))
}

func TestServeFileSymbolsVirtualArchive(t *testing.T) {
	env, teardown := setupTestEnv(t)
	defer teardown()
	writeTestZip(t, filepath.Join(env.ProjectDir, "code.zip"), map[string][]byte{
		"src/main.go": []byte("package main\n\nfunc Hello() {}\n"),
		"note.txt":    []byte("plain text"),
	})
	req := archiveTestReq(t, http.MethodGet, "/api/file/symbols?path="+url.QueryEscape("code.zip/src/main.go"), env.ProjectDir)
	w := callHandler(ServeFileSymbols, req)
	assertOK(t, w)
	var resp struct {
		Lang    string `json:"lang"`
		Symbols []struct {
			Name string `json:"name"`
		} `json:"symbols"`
	}
	require.NoError(t, json.Unmarshal(w.Body.Bytes(), &resp))
	assert.NotEmpty(t, resp.Symbols)

	// Missing entry is a 404.
	req = archiveTestReq(t, http.MethodGet, "/api/file/symbols?path="+url.QueryEscape("code.zip/src/missing.go"), env.ProjectDir)
	w = callHandler(ServeFileSymbols, req)
	assert.Equal(t, http.StatusNotFound, w.Code)
}

func TestTranslateHTMLPreviewVirtualArchive(t *testing.T) {
	env, teardown := setupTestEnv(t)
	defer teardown()
	_, err := store.WriteExec(dbschema.TextTranslationsDDL)
	require.NoError(t, err)
	writeTestZip(t, filepath.Join(env.ProjectDir, "page.zip"), map[string][]byte{
		"docs/page.html": []byte("<html><body>hello</body></html>"),
	})
	prev := model.ConfigInstance.HelperModel
	model.ConfigInstance.HelperModel = model.HelperModelConfig{}
	t.Cleanup(func() { model.ConfigInstance.HelperModel = prev })
	req := archiveTestReq(t, http.MethodGet,
		"/api/ai/translate/html-preview?path="+url.QueryEscape("page.zip/docs/page.html")+"&lang=zh", env.ProjectDir)
	w := callHandler(ServeTranslateHTMLPreview, req)
	assert.Equal(t, http.StatusBadRequest, w.Code)
	assert.Contains(t, w.Body.String(), "TranslateNoModel")

	// Missing entry is a 404.
	req = archiveTestReq(t, http.MethodGet,
		"/api/ai/translate/html-preview?path="+url.QueryEscape("page.zip/docs/nope.html")+"&lang=zh", env.ProjectDir)
	w = callHandler(ServeTranslateHTMLPreview, req)
	assert.Equal(t, http.StatusNotFound, w.Code)
}

func TestServeFileBatchExistsVirtualArchive(t *testing.T) {
	env, teardown := setupTestEnv(t)
	defer teardown()
	seedVirtualArchive(t, env.ProjectDir)

	req := archiveTestReq(t, http.MethodPost, "/api/file/batch-exists", env.ProjectDir)
	req.Body = io.NopCloser(strings.NewReader(`{"paths":["test/archives/sample.zip/hello.txt","test/archives/sample.zip/docs","test/archives/sample.zip/nope","src/main.go"]}`))
	w := callHandler(ServeFileBatchExists, req)
	assertOK(t, w)
	var resp struct {
		Results map[string]string `json:"results"`
	}
	require.NoError(t, json.Unmarshal(w.Body.Bytes(), &resp))
	assert.Equal(t, "file", resp.Results["test/archives/sample.zip/hello.txt"])
	assert.Equal(t, "dir", resp.Results["test/archives/sample.zip/docs"])
	assert.Equal(t, "none", resp.Results["test/archives/sample.zip/nope"])
	assert.Equal(t, "none", resp.Results["src/main.go"])
}

func TestBatchBase64VirtualArchive(t *testing.T) {
	env, teardown := setupTestEnv(t)
	defer teardown()
	seedVirtualArchive(t, env.ProjectDir)

	req := archiveTestReq(t, http.MethodPost, "/api/file/batch-base64", env.ProjectDir)
	req.Body = io.NopCloser(strings.NewReader(`{"paths":["test/archives/sample.zip/images/dot.png","test/archives/sample.zip/hello.txt"]}`))
	w := callHandler(ServeFileBatchBase64, req)
	assertOK(t, w)
	var resp struct {
		Results map[string]struct {
			Mime string `json:"mime"`
			Data string `json:"data"`
		} `json:"results"`
		Skipped []struct {
			Path   string `json:"path"`
			Reason string `json:"reason"`
		} `json:"skipped"`
	}
	require.NoError(t, json.Unmarshal(w.Body.Bytes(), &resp))
	// The image inside the archive is inlined; a non-image entry is skipped.
	assert.Contains(t, resp.Results, "test/archives/sample.zip/images/dot.png")
	assert.Equal(t, "image/png", resp.Results["test/archives/sample.zip/images/dot.png"].Mime)
	assert.NotEmpty(t, resp.Results["test/archives/sample.zip/images/dot.png"].Data)
	assert.Len(t, resp.Skipped, 1)
}

// A download of an entry bigger than the inline-preview cap must still work:
// the on-disk download path has no cap, so an archive entry must not either.
func TestServeLocalFileVirtualArchive_LargeDownloadStreams(t *testing.T) {
	env, teardown := setupTestEnv(t)
	defer teardown()
	big := bytes.Repeat([]byte("A"), maxArchiveRawBytes+1024)
	writeTestZip(t, filepath.Join(env.ProjectDir, "big.zip"), map[string][]byte{
		"huge.txt": big,
	})

	// Download form streams the whole entry.
	req := archiveTestReq(t, http.MethodGet, "/api/fs/raw/big.zip/huge.txt?download=1", env.ProjectDir)
	w := callHandler(ServeLocalFile, req)
	assertOK(t, w)
	assert.Equal(t, len(big), w.Body.Len())

	// Inline preview stays bounded and says why.
	req = archiveTestReq(t, http.MethodGet, "/api/fs/raw/big.zip/huge.txt", env.ProjectDir)
	w = callHandler(ServeLocalFile, req)
	assert.Equal(t, http.StatusBadRequest, w.Code)
	assert.Contains(t, w.Body.String(), "FileTooLarge")
}

func countTreeNodes(raw json.RawMessage) int {
	var items []struct {
		Children json.RawMessage `json:"children"`
	}
	if json.Unmarshal(raw, &items) != nil {
		return 0
	}
	n := len(items)
	for _, it := range items {
		n += countTreeNodes(it.Children)
	}
	return n
}

type treeResp struct {
	Items []struct {
		Name     string `json:"name"`
		Type     string `json:"type"`
		Children []struct {
			Name     string `json:"name"`
			Type     string `json:"type"`
			Children []struct {
				Name     string          `json:"name"`
				Children json.RawMessage `json:"children"`
			} `json:"children"`
		} `json:"children"`
	} `json:"items"`
	Count     int  `json:"count"`
	Truncated bool `json:"truncated"`
}

// A big archive under a normal directory must not blow past the requested
// /api/dir/tree budget: the archive branch counts every node like the regular

func TestServeDirTreeArchiveRespectsBudget(t *testing.T) {
	env, teardown := setupTestEnv(t)
	defer teardown()

	files := map[string][]byte{}
	for i := range 150 {
		files["f"+strconv.Itoa(i)+".txt"] = []byte("x")
	}
	require.NoError(t, os.MkdirAll(filepath.Join(env.ProjectDir, "pkgs"), 0o755))
	writeTestZip(t, filepath.Join(env.ProjectDir, "pkgs", "many.zip"), files)

	// Directly at the archive.
	req := archiveTestReq(t, http.MethodGet, "/api/dir/tree?path="+url.QueryEscape("pkgs/many.zip")+"&max=25", env.ProjectDir)
	w := callHandler(ServeDirTree, req)
	assertOK(t, w)
	var resp treeResp
	require.NoError(t, json.Unmarshal(w.Body.Bytes(), &resp))
	var rawBody map[string]json.RawMessage
	require.NoError(t, json.Unmarshal(w.Body.Bytes(), &rawBody))
	assert.Equal(t, 25, countTreeNodes(rawBody["items"]), "returned nodes must not exceed max")
	assert.Equal(t, 25, resp.Count, "tree node count must equal the requested budget")
	assert.True(t, resp.Truncated)
	assert.LessOrEqual(t, len(resp.Items), 25)

	// At the parent directory: the archive node itself plus its children share
	// the same budget (one archive node + up to 24 entries).
	req = archiveTestReq(t, http.MethodGet, "/api/dir/tree?path="+url.QueryEscape("pkgs")+"&max=25", env.ProjectDir)
	w = callHandler(ServeDirTree, req)
	assertOK(t, w)
	require.NoError(t, json.Unmarshal(w.Body.Bytes(), &resp))
	assert.Equal(t, 25, resp.Count)
	assert.True(t, resp.Truncated)
	require.Len(t, resp.Items, 1)
	require.Len(t, resp.Items[0].Children, 24)

	// A generous budget sees everything, untruncated.
	req = archiveTestReq(t, http.MethodGet, "/api/dir/tree?path="+url.QueryEscape("pkgs/many.zip")+"&max=1000", env.ProjectDir)
	w = callHandler(ServeDirTree, req)
	assertOK(t, w)
	require.NoError(t, json.Unmarshal(w.Body.Bytes(), &resp))
	assert.Equal(t, 150, resp.Count)
	assert.False(t, resp.Truncated)
}

func TestServeDirTreeArchiveDepthCap(t *testing.T) {
	env, teardown := setupTestEnv(t)
	defer teardown()

	files := map[string][]byte{}
	deep := strings.Repeat("d/", maxArchiveTreeDepth+5) + "leaf.txt"
	files[deep] = []byte("deep")
	require.NoError(t, os.MkdirAll(filepath.Join(env.ProjectDir, "deep"), 0o755))
	writeTestZip(t, filepath.Join(env.ProjectDir, "deep", "deep.zip"), files)

	req := archiveTestReq(t, http.MethodGet, "/api/dir/tree?path="+url.QueryEscape("deep/deep.zip")+"&max=1000", env.ProjectDir)
	w := callHandler(ServeDirTree, req)
	assertOK(t, w)
	var raw map[string]json.RawMessage
	require.NoError(t, json.Unmarshal(w.Body.Bytes(), &raw))
	assert.Equal(t, "true", string(raw["truncated"]), "depth cut-off must report truncated")

	depth := 0
	items := raw["items"]
	for len(items) > 0 {
		var level []struct {
			Name     string          `json:"name"`
			Children json.RawMessage `json:"children"`
		}
		require.NoError(t, json.Unmarshal(items, &level))
		if len(level) == 0 {
			break
		}
		depth++
		items = level[0].Children
	}
	assert.LessOrEqual(t, depth, maxArchiveTreeDepth+1)
}

// Browsing an archive reuses the cached listing instead of rescanning the

func TestArchiveListingCacheReusesAndInvalidates(t *testing.T) {
	env, teardown := setupTestEnv(t)
	defer teardown()
	archiveListings.clear()
	defer archiveListings.clear()

	archivePath := seedVirtualArchive(t, env.ProjectDir)

	orig := listArchiveAllForCache
	scans := 0
	listArchiveAllForCache = func(absPath string, maxEntries int) (*filex.ArchiveListing, error) {
		scans++
		return orig(absPath, maxEntries)
	}
	defer func() { listArchiveAllForCache = orig }()

	// Two levels of browsing: one scan only.
	for _, p := range []string{"test/archives/sample.zip", "test/archives/sample.zip/docs"} {
		req := archiveTestReq(t, http.MethodGet, "/api/dir?path="+url.QueryEscape(p), env.ProjectDir)
		w := callHandler(ListDir, req)
		assertOK(t, w)
	}
	assert.Equal(t, 1, scans, "second browse must hit the cache")

	// The bulk tree of the same archive reuses the cached listing too.
	req := archiveTestReq(t, http.MethodGet, "/api/dir/tree?path="+url.QueryEscape("test/archives/sample.zip"), env.ProjectDir)
	w := callHandler(ServeDirTree, req)
	assertOK(t, w)
	assert.Equal(t, 1, scans, "tree of the same archive must hit the cache")

	// Replacing the archive (a contents change) invalidates the entry.
	future := time.Now().Add(10 * time.Second)
	require.NoError(t, os.Chtimes(archivePath, future, future))
	req = archiveTestReq(t, http.MethodGet, "/api/dir?path="+url.QueryEscape("test/archives/sample.zip"), env.ProjectDir)
	w = callHandler(ListDir, req)
	assertOK(t, w)
	assert.Equal(t, 2, scans, "changed archive must be rescanned")
}

func TestArchiveListingCacheEviction(t *testing.T) {
	c := &archiveListingCache{entries: map[string]*archiveListingEntry{}, max: 2}
	dir := t.TempDir()
	mk := func(name string) (string, os.FileInfo) {
		p := filepath.Join(dir, name)
		require.NoError(t, os.WriteFile(p, []byte("x"), 0o644))
		info, err := os.Stat(p)
		require.NoError(t, err)
		return p, info
	}
	pa, ia := mk("a.zip")
	pb, ib := mk("b.zip")
	pc, ic := mk("c.zip")
	c.put(pa, ia, &filex.ArchiveListing{Format: "zip"})
	c.put(pb, ib, &filex.ArchiveListing{Format: "zip"})
	assert.Len(t, c.entries, 2)
	c.put(pc, ic, &filex.ArchiveListing{Format: "zip"})
	assert.Len(t, c.entries, 2)
	_, ok := c.get(pa)
	assert.False(t, ok, "stalest entry is evicted")
	_, ok = c.get(pc)
	assert.True(t, ok)

	// Nil info is ignored; get on a missing file reports a miss.
	c.put(pc, nil, &filex.ArchiveListing{})
	_, ok = c.get(filepath.Join(dir, "nope.zip"))
	assert.False(t, ok)
}

// /api/dir on a virtual path reports a real parent, matching normal listings:
// the archive root's parent is the containing directory, and a nested virtual

func TestListDirVirtualArchiveParent(t *testing.T) {
	env, teardown := setupTestEnv(t)
	defer teardown()
	seedVirtualArchive(t, env.ProjectDir)

	req := archiveTestReq(t, http.MethodGet, "/api/dir?path="+url.QueryEscape("test/archives/sample.zip"), env.ProjectDir)
	w := callHandler(ListDir, req)
	assertOK(t, w)
	var resp virtualDirResp
	require.NoError(t, json.Unmarshal(w.Body.Bytes(), &resp))
	assert.Equal(t, "test/archives", resp.Parent)

	req = archiveTestReq(t, http.MethodGet, "/api/dir?path="+url.QueryEscape("test/archives/sample.zip/docs"), env.ProjectDir)
	w = callHandler(ListDir, req)
	assertOK(t, w)
	require.NoError(t, json.Unmarshal(w.Body.Bytes(), &resp))
	assert.Equal(t, "test/archives/sample.zip", resp.Parent)

	// Absolute form (/api/projects) computes the absolute parent the same way.
	archiveAbs := filepath.Join(env.ProjectDir, "test", "archives", "sample.zip")
	req = archiveTestReq(t, http.MethodGet, "/api/projects?path="+url.QueryEscape(archiveAbs), env.ProjectDir)
	w = callHandler(ServeProjects, req)
	assertOK(t, w)
	require.NoError(t, json.Unmarshal(w.Body.Bytes(), &resp))
	assert.Equal(t, filepath.ToSlash(filepath.Join(env.ProjectDir, "test", "archives")), resp.Parent)

	req = archiveTestReq(t, http.MethodGet, "/api/projects?path="+url.QueryEscape(filepath.Join(archiveAbs, "docs")), env.ProjectDir)
	w = callHandler(ServeProjects, req)
	assertOK(t, w)
	require.NoError(t, json.Unmarshal(w.Body.Bytes(), &resp))
	assert.Equal(t, filepath.ToSlash(archiveAbs), resp.Parent)
}

// Raw responses from the virtual archive path carry the same safety headers

func TestServeLocalFileVirtualArchiveRawHeaders(t *testing.T) {
	env, teardown := setupTestEnv(t)
	defer teardown()
	archivePath := filepath.Join(env.ProjectDir, "test", "archives", "raw.zip")
	require.NoError(t, os.MkdirAll(filepath.Dir(archivePath), 0o755))
	writeTestZip(t, archivePath, map[string][]byte{
		"pic.png":   []byte("\x89PNG\r\n\x1a\nfake"),
		"icon.svg":  []byte("<svg onload=alert(1)>"),
		"page.html": []byte("<script>alert(1)</script>"),
		"活动.png":    []byte("\x89PNG\r\n\x1a\nfake"),
	})

	for _, tc := range []struct {
		name     string
		target   string
		download bool
		wantMime string
		wantDisp string
	}{
		{"image inline", "pic.png", false, "image/png", "inline"},
		{"svg never inline", "icon.svg", false, "image/svg+xml", "attachment"},
		{"html never inline", "page.html", false, filex.MimeOctetStream, "attachment"},
		{"download forces attachment", "pic.png", true, "image/png", "attachment"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			target := "/api/fs/raw/test/archives/raw.zip/" + tc.target
			if tc.download {
				target += "?download=1"
			}
			req := archiveTestReq(t, http.MethodGet, target, env.ProjectDir)
			w := callHandler(ServeLocalFile, req)
			assertOK(t, w)
			assert.Equal(t, tc.wantMime, w.Header().Get("Content-Type"))
			assert.Contains(t, w.Header().Get("Content-Disposition"), tc.wantDisp)
			assert.Equal(t, "nosniff", w.Header().Get("X-Content-Type-Options"))
			assert.Equal(t, "sandbox; default-src 'none'", w.Header().Get("Content-Security-Policy"))
			assert.Equal(t, "no-store", w.Header().Get("Cache-Control"))
		})
	}

	// Inline non-ASCII name keeps the RFC 5987 filename*.
	req := archiveTestReq(t, http.MethodGet, "/api/fs/raw/test/archives/raw.zip/活动.png", env.ProjectDir)
	w := callHandler(ServeLocalFile, req)
	assertOK(t, w)
	disp := w.Header().Get("Content-Disposition")
	assert.Contains(t, disp, `filename="活动.png"`)
	assert.Contains(t, disp, "filename*=UTF-8''")
}

func TestServeVirtualArchiveRawTooLarge(t *testing.T) {
	env, teardown := setupTestEnv(t)
	defer teardown()
	archivePath := filepath.Join(env.ProjectDir, "big.zip")
	writeTestZip(t, archivePath, map[string][]byte{"big.bin": bytes.Repeat([]byte{'a'}, maxArchiveRawBytes+1)})

	req := archiveTestReq(t, http.MethodGet, "/api/fs/raw/"+url.QueryEscape("big.zip/big.bin"), env.ProjectDir)
	w := callHandler(ServeLocalFile, req)
	assertErrorMsgKey(t, w, "FileTooLarge")
}

// The virtual archive resolution must not let `..` escape the archive or the
// project: an inner `..` is rejected and never falls through to a real file
// outside the archive, and a project symlink pointing at an archive outside

func TestVirtualArchivePathTraversal(t *testing.T) {
	env, teardown := setupTestEnv(t)
	defer teardown()
	seedVirtualArchive(t, env.ProjectDir)
	outside := filepath.Join(t.TempDir(), "outside")
	require.NoError(t, os.MkdirAll(outside, 0o755))
	require.NoError(t, os.WriteFile(filepath.Join(outside, "other.txt"), []byte("outside secret"), 0o644))
	writeTestZip(t, filepath.Join(outside, "secret.zip"), map[string][]byte{"s.txt": []byte("secret")})
	require.NoError(t, os.Symlink(filepath.Join(outside, "secret.zip"), filepath.Join(env.ProjectDir, "linked.zip")))

	// Inner `..` reaching another real file is not a virtual path at all.
	req := archiveTestReq(t, http.MethodGet, "/api/dir?path="+url.QueryEscape("test/archives/sample.zip/../other.txt"), env.ProjectDir)
	w := callHandler(ListDir, req)
	assert.NotEqual(t, http.StatusOK, w.Code)
	assert.NotContains(t, w.Body.String(), "outside secret")

	// Symlink whose target archive sits outside the project is refused.
	req = archiveTestReq(t, http.MethodGet, "/api/dir?path="+url.QueryEscape("linked.zip"), env.ProjectDir)
	w = callHandler(ListDir, req)
	assert.NotEqual(t, http.StatusOK, w.Code)
	assert.NotContains(t, w.Body.String(), "secret")

	// Same for /api/dir/tree and raw.
	req = archiveTestReq(t, http.MethodGet, "/api/dir/tree?path="+url.QueryEscape("linked.zip"), env.ProjectDir)
	w = callHandler(ServeDirTree, req)
	assert.NotEqual(t, http.StatusOK, w.Code)

	req = archiveTestReq(t, http.MethodGet, "/api/fs/file/linked.zip/s.txt", env.ProjectDir)
	w = callHandler(GetFile, req)
	assert.Equal(t, http.StatusForbidden, w.Code)
	assert.NotContains(t, w.Body.String(), "secret")

	// A sibling symlink inside the project that points to an in-project archive
	// still resolves (the target is under the project base).
	require.NoError(t, os.Symlink(filepath.Join(env.ProjectDir, "test", "archives", "sample.zip"), filepath.Join(env.ProjectDir, "alias.zip")))
	req = archiveTestReq(t, http.MethodGet, "/api/fs/file/alias.zip/hello.txt", env.ProjectDir)
	w = callHandler(GetFile, req)
	assertOK(t, w)
	assert.Contains(t, w.Body.String(), "hello archive")
}
