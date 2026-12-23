package handler

import (
	"archive/tar"
	"archive/zip"
	"compress/gzip"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"

	"clawbench/internal/filex"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func writeTestZip(t *testing.T, path string, files map[string][]byte) {
	t.Helper()
	f, err := os.Create(path)
	require.NoError(t, err)
	zw := zip.NewWriter(f)
	for name, body := range files {
		w, err := zw.Create(name)
		require.NoError(t, err)
		_, err = w.Write(body)
		require.NoError(t, err)
	}
	require.NoError(t, zw.Close())
	require.NoError(t, f.Close())
}

func writeTestTarGz(t *testing.T, path string, files map[string][]byte) {
	t.Helper()
	f, err := os.Create(path)
	require.NoError(t, err)
	gz := gzip.NewWriter(f)
	tw := tar.NewWriter(gz)
	for name, body := range files {
		require.NoError(t, tw.WriteHeader(&tar.Header{Name: name, Mode: 0o644, Size: int64(len(body))}))
		_, err := tw.Write(body)
		require.NoError(t, err)
	}
	require.NoError(t, tw.Close())
	require.NoError(t, gz.Close())
	require.NoError(t, f.Close())
}

func archiveTestReq(t *testing.T, method, target, projectDir string) *http.Request {
	t.Helper()
	req := newRequest(t, method, target, nil)
	return withProjectCookie(req, projectDir)
}

type errReader struct{}

func (errReader) Read([]byte) (int, error) { return 0, errors.New("read failed") }

func TestServeFileArchiveListAndEntry(t *testing.T) {
	env, teardown := setupTestEnv(t)
	defer teardown()

	writeTestZip(t, filepath.Join(env.ProjectDir, "bundle.zip"), map[string][]byte{
		"dir/":          {},
		"dir/hello.txt": []byte("hello archive"),
		"bin.txt":       {0x00, 0x01, 0x02},
		"pic.png":       []byte("\x89PNG\r\n\x1a\nfake"),
		"page.html":     []byte("<script>alert(1)</script>"),
		"note.dat":      []byte("plain text in a binary extension"),
		"icon.svg":      []byte("<svg onload=alert(1)>"),
	})

	listReq := archiveTestReq(t, http.MethodGet, "/api/file/archive/list?path="+url.QueryEscape("bundle.zip"), env.ProjectDir)
	w := callHandler(ServeFileArchiveList, listReq)
	assertOK(t, w)

	var listing struct {
		Name      string `json:"name"`
		Path      string `json:"path"`
		Format    string `json:"format"`
		Size      int64  `json:"size"`
		Modified  string `json:"modified"`
		Truncated bool   `json:"truncated"`
		Entries   []struct {
			Index int    `json:"index"`
			Name  string `json:"name"`
			Size  int64  `json:"size"`
		} `json:"entries"`
	}
	require.NoError(t, json.Unmarshal(w.Body.Bytes(), &listing))
	assert.Equal(t, "bundle.zip", listing.Name)
	assert.Equal(t, "bundle.zip", listing.Path)
	assert.Equal(t, "zip", listing.Format)
	assert.False(t, listing.Truncated)
	// The archive's own metadata rides on the listing response so the archive
	// info view can show size and modified time without a second request.
	info, statErr := os.Stat(filepath.Join(env.ProjectDir, "bundle.zip"))
	require.NoError(t, statErr)
	assert.Equal(t, info.Size(), listing.Size)
	assert.NotEmpty(t, listing.Modified)
	byName := map[string]int{}
	for _, e := range listing.Entries {
		byName[e.Name] = e.Index
	}
	assert.NotContains(t, byName, "dir/")
	assert.Contains(t, byName, "dir/hello.txt")

	// Text entry preview (JSON).
	textReq := archiveTestReq(t, http.MethodGet,
		"/api/file/archive/entry?path="+url.QueryEscape("bundle.zip")+"&index="+strconv.Itoa(byName["dir/hello.txt"]), env.ProjectDir)
	w = callHandler(ServeFileArchiveEntry, textReq)
	assertOK(t, w)
	var entry struct {
		Name      string `json:"name"`
		Path      string `json:"path"`
		Content   string `json:"content"`
		IsBinary  bool   `json:"isBinary"`
		Truncated bool   `json:"truncated"`
		Size      int64  `json:"size"`
	}
	require.NoError(t, json.Unmarshal(w.Body.Bytes(), &entry))
	assert.Equal(t, "dir/hello.txt", entry.Name)
	assert.Equal(t, "bundle.zip", entry.Path)
	assert.Equal(t, "hello archive", entry.Content)
	assert.False(t, entry.IsBinary)
	assert.Equal(t, int64(len("hello archive")), entry.Size)

	// Binary entry reports isBinary without content.
	binReq := archiveTestReq(t, http.MethodGet,
		"/api/file/archive/entry?path="+url.QueryEscape("bundle.zip")+"&index="+strconv.Itoa(byName["bin.txt"]), env.ProjectDir)
	w = callHandler(ServeFileArchiveEntry, binReq)
	assertOK(t, w)
	require.NoError(t, json.Unmarshal(w.Body.Bytes(), &entry))
	assert.True(t, entry.IsBinary)
	assert.Empty(t, entry.Content)

	// Image raw entry: served inline with the right MIME.
	imgReq := archiveTestReq(t, http.MethodGet,
		"/api/file/archive/entry?path="+url.QueryEscape("bundle.zip")+"&index="+strconv.Itoa(byName["pic.png"])+"&raw=1", env.ProjectDir)
	w = callHandler(ServeFileArchiveEntry, imgReq)
	assertOK(t, w)
	assert.Equal(t, "image/png", w.Header().Get("Content-Type"))
	assert.Contains(t, w.Header().Get("Content-Disposition"), "inline")
	assert.Equal(t, []byte("\x89PNG\r\n\x1a\nfake"), w.Body.Bytes())

	// HTML raw entry is never served inline.
	htmlReq := archiveTestReq(t, http.MethodGet,
		"/api/file/archive/entry?path="+url.QueryEscape("bundle.zip")+"&index="+strconv.Itoa(byName["page.html"])+"&raw=1", env.ProjectDir)
	w = callHandler(ServeFileArchiveEntry, htmlReq)
	assertOK(t, w)
	assert.Equal(t, filex.MimeOctetStream, w.Header().Get("Content-Type"))
	assert.Contains(t, w.Header().Get("Content-Disposition"), "attachment")
	assert.Equal(t, "nosniff", w.Header().Get("X-Content-Type-Options"))

	// SVG raw entry is never served inline either.
	svgReq := archiveTestReq(t, http.MethodGet,
		"/api/file/archive/entry?path="+url.QueryEscape("bundle.zip")+"&index="+strconv.Itoa(byName["icon.svg"])+"&raw=1", env.ProjectDir)
	w = callHandler(ServeFileArchiveEntry, svgReq)
	assertOK(t, w)
	assert.Equal(t, "image/svg+xml", w.Header().Get("Content-Type"))
	assert.Contains(t, w.Header().Get("Content-Disposition"), "attachment")
	assert.Equal(t, "sandbox; default-src 'none'", w.Header().Get("Content-Security-Policy"))

	// download=1 forces attachment even for images.
	dlReq := archiveTestReq(t, http.MethodGet,
		"/api/file/archive/entry?path="+url.QueryEscape("bundle.zip")+"&index="+strconv.Itoa(byName["pic.png"])+"&raw=1&download=1", env.ProjectDir)
	w = callHandler(ServeFileArchiveEntry, dlReq)
	assertOK(t, w)
	assert.Contains(t, w.Header().Get("Content-Disposition"), "attachment")

	// Non-text extension that sniffs as text goes through the sanitizer.
	datReq := archiveTestReq(t, http.MethodGet,
		"/api/file/archive/entry?path="+url.QueryEscape("bundle.zip")+"&index="+strconv.Itoa(byName["note.dat"]), env.ProjectDir)
	w = callHandler(ServeFileArchiveEntry, datReq)
	assertOK(t, w)
	require.NoError(t, json.Unmarshal(w.Body.Bytes(), &entry))
	assert.Equal(t, "plain text in a binary extension", entry.Content)
	assert.False(t, entry.IsBinary)

	// tar.gz works through the same endpoints.
	writeTestTarGz(t, filepath.Join(env.ProjectDir, "bundle.tar.gz"), map[string][]byte{"a.txt": []byte("tar content")})
	w = callHandler(ServeFileArchiveList, archiveTestReq(t, http.MethodGet,
		"/api/file/archive/list?path="+url.QueryEscape("bundle.tar.gz"), env.ProjectDir))
	assertOK(t, w)
	require.NoError(t, json.Unmarshal(w.Body.Bytes(), &listing))
	assert.Equal(t, "tar.gz", listing.Format)
	require.Len(t, listing.Entries, 1)
	assert.Equal(t, "a.txt", listing.Entries[0].Name)
	w = callHandler(ServeFileArchiveEntry, archiveTestReq(t, http.MethodGet,
		"/api/file/archive/entry?path="+url.QueryEscape("bundle.tar.gz")+"&index="+strconv.Itoa(listing.Entries[0].Index), env.ProjectDir))
	assertOK(t, w)
	require.NoError(t, json.Unmarshal(w.Body.Bytes(), &entry))
	assert.Equal(t, "tar content", entry.Content)
}

func TestServeFileArchiveErrors(t *testing.T) {
	env, teardown := setupTestEnv(t)
	defer teardown()
	writeTestZip(t, filepath.Join(env.ProjectDir, "bundle.zip"), map[string][]byte{"a.txt": []byte("x")})
	writeTestZip(t, filepath.Join(env.ProjectDir, "enc.zip"), map[string][]byte{"a.txt": []byte("x")})
	require.NoError(t, os.WriteFile(filepath.Join(env.ProjectDir, "notarchive.txt"), []byte("x"), 0o644))
	require.NoError(t, os.WriteFile(filepath.Join(env.ProjectDir, "bad.zip"), []byte("not zip"), 0o644))

	t.Run("missing path", func(t *testing.T) {
		w := callHandler(ServeFileArchiveList, archiveTestReq(t, http.MethodGet, "/api/file/archive/list", env.ProjectDir))
		assertErrorMsgKey(t, w, "MissingPath")
	})
	t.Run("unsupported extension", func(t *testing.T) {
		w := callHandler(ServeFileArchiveList, archiveTestReq(t, http.MethodGet,
			"/api/file/archive/list?path="+url.QueryEscape("notarchive.txt"), env.ProjectDir))
		assertErrorMsgKey(t, w, "ArchiveUnsupported")
	})
	t.Run("directory", func(t *testing.T) {
		require.NoError(t, os.MkdirAll(filepath.Join(env.ProjectDir, "dir.zip"), 0o755))
		w := callHandler(ServeFileArchiveList, archiveTestReq(t, http.MethodGet,
			"/api/file/archive/list?path="+url.QueryEscape("dir.zip"), env.ProjectDir))
		assertErrorMsgKey(t, w, "NotAFile")
	})
	t.Run("not found file", func(t *testing.T) {
		w := callHandler(ServeFileArchiveList, archiveTestReq(t, http.MethodGet,
			"/api/file/archive/list?path="+url.QueryEscape("missing.zip"), env.ProjectDir))
		assert.Equal(t, http.StatusNotFound, w.Code)
	})
	t.Run("corrupt archive", func(t *testing.T) {
		w := callHandler(ServeFileArchiveList, archiveTestReq(t, http.MethodGet,
			"/api/file/archive/list?path="+url.QueryEscape("bad.zip"), env.ProjectDir))
		assertErrorMsgKey(t, w, "ArchiveInvalid")
	})
	t.Run("invalid index", func(t *testing.T) {
		w := callHandler(ServeFileArchiveEntry, archiveTestReq(t, http.MethodGet,
			"/api/file/archive/entry?path="+url.QueryEscape("bundle.zip")+"&index=x", env.ProjectDir))
		assertErrorMsgKey(t, w, "ArchiveInvalid")
		w = callHandler(ServeFileArchiveEntry, archiveTestReq(t, http.MethodGet,
			"/api/file/archive/entry?path="+url.QueryEscape("bundle.zip")+"&index=-1", env.ProjectDir))
		assertErrorMsgKey(t, w, "ArchiveInvalid")
	})
	t.Run("entry not found", func(t *testing.T) {
		w := callHandler(ServeFileArchiveEntry, archiveTestReq(t, http.MethodGet,
			"/api/file/archive/entry?path="+url.QueryEscape("bundle.zip")+"&index=99", env.ProjectDir))
		assert.Equal(t, http.StatusNotFound, w.Code)
		assertErrorMsgKey(t, w, "ArchiveEntryNotFound")
	})
	t.Run("absolute path outside roots denied", func(t *testing.T) {
		outside := filepath.Join(t.TempDir(), "outside.zip")
		writeTestZip(t, outside, map[string][]byte{"a.txt": []byte("x")})
		w := callHandler(ServeFileArchiveList, archiveTestReq(t, http.MethodGet,
			"/api/file/archive/list?path="+url.QueryEscape(outside), env.ProjectDir))
		assertErrorMsgKey(t, w, "AccessDenied")
	})
	t.Run("method not allowed", func(t *testing.T) {
		w := callHandler(ServeFileArchiveList, archiveTestReq(t, http.MethodPost,
			"/api/file/archive/list?path="+url.QueryEscape("bundle.zip"), env.ProjectDir))
		assert.Equal(t, http.StatusMethodNotAllowed, w.Code)
	})
	t.Run("entry method not allowed", func(t *testing.T) {
		w := callHandler(ServeFileArchiveEntry, archiveTestReq(t, http.MethodPost,
			"/api/file/archive/entry?path="+url.QueryEscape("bundle.zip")+"&index=0", env.ProjectDir))
		assert.Equal(t, http.StatusMethodNotAllowed, w.Code)
	})
	t.Run("entry missing path", func(t *testing.T) {
		w := callHandler(ServeFileArchiveEntry, archiveTestReq(t, http.MethodGet, "/api/file/archive/entry?index=0", env.ProjectDir))
		assertErrorMsgKey(t, w, "MissingPath")
	})
	t.Run("no project cookie", func(t *testing.T) {
		req := newRequest(t, http.MethodGet, "/api/file/archive/list?path="+url.QueryEscape("bundle.zip"), nil)
		w := callHandler(ServeFileArchiveList, req)
		assert.NotEqual(t, http.StatusOK, w.Code)
	})
	t.Run("relative path traversal denied", func(t *testing.T) {
		w := callHandler(ServeFileArchiveList, archiveTestReq(t, http.MethodGet,
			"/api/file/archive/list?path="+url.QueryEscape("../escape.zip"), env.ProjectDir))
		assertErrorMsgKey(t, w, "AccessDenied")
	})
	t.Run("entry unsupported archive", func(t *testing.T) {
		w := callHandler(ServeFileArchiveEntry, archiveTestReq(t, http.MethodGet,
			"/api/file/archive/entry?path="+url.QueryEscape("notarchive.txt")+"&index=0", env.ProjectDir))
		assertErrorMsgKey(t, w, "ArchiveUnsupported")
	})
	t.Run("entry encrypted archive", func(t *testing.T) {
		encPath := filepath.Join(env.ProjectDir, "secret.zip")
		f, err := os.Create(encPath)
		require.NoError(t, err)
		zw := zip.NewWriter(f)
		hdr := &zip.FileHeader{Name: "secret.txt", Method: zip.Store}
		hdr.Flags |= 0x1
		wr, err := zw.CreateHeader(hdr)
		require.NoError(t, err)
		_, err = wr.Write([]byte("secret"))
		require.NoError(t, err)
		require.NoError(t, zw.Close())
		require.NoError(t, f.Close())
		w := callHandler(ServeFileArchiveEntry, archiveTestReq(t, http.MethodGet,
			"/api/file/archive/entry?path="+url.QueryEscape("secret.zip")+"&index=0", env.ProjectDir))
		assertErrorMsgKey(t, w, "ArchiveEncrypted")
	})
	t.Run("raw entry too large", func(t *testing.T) {
		req := archiveTestReq(t, http.MethodGet, "/api/file/archive/entry?path=x.zip&index=0&raw=1", env.ProjectDir)
		w := httptest.NewRecorder()
		stream := &filex.ArchiveEntryStream{Name: "big.bin", Size: maxArchiveRawBytes + 1, ReadCloser: io.NopCloser(strings.NewReader(""))}
		serveRawArchiveEntry(w, req, stream, false)
		assertErrorMsgKey(t, w, "FileTooLarge")
	})
	t.Run("raw entry read error", func(t *testing.T) {
		req := archiveTestReq(t, http.MethodGet, "/api/file/archive/entry?path=x.zip&index=0&raw=1", env.ProjectDir)
		w := httptest.NewRecorder()
		stream := &filex.ArchiveEntryStream{Name: "broken.png", Size: 10, ReadCloser: io.NopCloser(errReader{})}
		serveRawArchiveEntry(w, req, stream, false)
		assertErrorMsgKey(t, w, "ArchiveInvalid")
	})
	t.Run("truncated text entry", func(t *testing.T) {
		big := strings.Repeat("a", maxArchiveTextBytes+10)
		writeTestZip(t, filepath.Join(env.ProjectDir, "big.zip"), map[string][]byte{"big.txt": []byte(big)})
		req := httptest.NewRequest(http.MethodGet, "/api/file/archive/entry?path="+url.QueryEscape("big.zip")+"&index=0", http.NoBody)
		req = withProjectCookie(req, env.ProjectDir)
		w := callHandler(ServeFileArchiveEntry, req)
		assertOK(t, w)
		var entry struct {
			Content   string `json:"content"`
			Truncated bool   `json:"truncated"`
			IsBinary  bool   `json:"isBinary"`
		}
		require.NoError(t, json.Unmarshal(w.Body.Bytes(), &entry))
		assert.True(t, entry.Truncated)
		assert.False(t, entry.IsBinary)
		assert.Len(t, entry.Content, maxArchiveTextBytes)
	})
}
