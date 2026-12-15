package handler

import (
	"bytes"
	"encoding/json"
	"io"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"clawbench/internal/dbschema"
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
	assert.Equal(t, filepath.ToSlash(filepath.Join(archivePath, "docs", "readme.md")), file.Path)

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
