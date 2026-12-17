package handler

import (
	"archive/zip"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"testing"

	"clawbench/internal/filex"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func extractTestReq(t *testing.T, projectDir, bodyPath string) *http.Request {
	t.Helper()
	req := newRequest(t, http.MethodPost, "/api/file/archive/extract", map[string]string{"path": bodyPath})
	return withProjectCookie(req, projectDir)
}

func TestServeFileArchiveExtract(t *testing.T) {
	env, teardown := setupTestEnv(t)
	defer teardown()

	writeTestZip(t, filepath.Join(env.ProjectDir, "bundle.zip"), map[string][]byte{
		"dir/hello.txt": []byte("hello archive"),
		"中文.txt":        []byte("中文内容"),
	})

	w := callHandler(ServeFileArchiveExtract, extractTestReq(t, env.ProjectDir, "bundle.zip"))
	assertOK(t, w)
	var resp struct {
		Ok    bool   `json:"ok"`
		Dest  string `json:"dest"`
		Name  string `json:"name"`
		Files int    `json:"files"`
		Bytes int64  `json:"bytes"`
	}
	require.NoError(t, json.Unmarshal(w.Body.Bytes(), &resp))
	assert.True(t, resp.Ok)
	assert.Equal(t, "bundle", resp.Dest)
	assert.Equal(t, "bundle", resp.Name)
	assert.Equal(t, 2, resp.Files)
	assert.Equal(t, int64(len("hello archive")+len("中文内容")), resp.Bytes)

	data, err := os.ReadFile(filepath.Join(env.ProjectDir, "bundle", "dir", "hello.txt"))
	require.NoError(t, err)
	assert.Equal(t, "hello archive", string(data))
	data, err = os.ReadFile(filepath.Join(env.ProjectDir, "bundle", "中文.txt"))
	require.NoError(t, err)
	assert.Equal(t, "中文内容", string(data))

	// Extracting again never overwrites: a numbered sibling directory is used.
	w = callHandler(ServeFileArchiveExtract, extractTestReq(t, env.ProjectDir, "bundle.zip"))
	assertOK(t, w)
	require.NoError(t, json.Unmarshal(w.Body.Bytes(), &resp))
	assert.Equal(t, "bundle (2)", resp.Name)
	_, err = os.Stat(filepath.Join(env.ProjectDir, "bundle (2)", "dir", "hello.txt"))
	require.NoError(t, err)

	// tar.gz works too.
	writeTestTarGz(t, filepath.Join(env.ProjectDir, "sample.tar.gz"), map[string][]byte{"a.txt": []byte("tar")})
	w = callHandler(ServeFileArchiveExtract, extractTestReq(t, env.ProjectDir, "sample.tar.gz"))
	assertOK(t, w)
	require.NoError(t, json.Unmarshal(w.Body.Bytes(), &resp))
	assert.Equal(t, "sample", resp.Name)
	data, err = os.ReadFile(filepath.Join(env.ProjectDir, "sample", "a.txt"))
	require.NoError(t, err)
	assert.Equal(t, "tar", string(data))

	// Multi-volume rar fixture derives "sample" from sample.part01.rar.
	rarDir := filepath.Join(env.ProjectDir, "rar")
	require.NoError(t, os.MkdirAll(rarDir, 0o755))
	for _, name := range []string{"test.part01.rar", "test.part02.rar"} {
		raw, err := os.ReadFile(filepath.Join("..", "filex", "testdata", name))
		require.NoError(t, err)
		require.NoError(t, os.WriteFile(filepath.Join(rarDir, name), raw, 0o644))
	}
	w = callHandler(ServeFileArchiveExtract, extractTestReq(t, env.ProjectDir, "rar/test.part01.rar"))
	assertOK(t, w)
	require.NoError(t, json.Unmarshal(w.Body.Bytes(), &resp))
	assert.Equal(t, "test", resp.Name)
	_, err = os.Stat(filepath.Join(rarDir, "test", "test.txt"))
	require.NoError(t, err)
}

func TestServeFileArchiveExtractErrors(t *testing.T) {
	env, teardown := setupTestEnv(t)
	defer teardown()
	writeTestZip(t, filepath.Join(env.ProjectDir, "bundle.zip"), map[string][]byte{"a.txt": []byte("x")})
	require.NoError(t, os.WriteFile(filepath.Join(env.ProjectDir, "notarchive.txt"), []byte("x"), 0o644))
	require.NoError(t, os.WriteFile(filepath.Join(env.ProjectDir, "bad.zip"), []byte("not zip"), 0o644))

	t.Run("method not allowed", func(t *testing.T) {
		req := archiveTestReq(t, http.MethodGet, "/api/file/archive/extract", env.ProjectDir)
		w := callHandler(ServeFileArchiveExtract, req)
		assert.Equal(t, http.StatusMethodNotAllowed, w.Code)
	})
	t.Run("missing path", func(t *testing.T) {
		req := newRequest(t, http.MethodPost, "/api/file/archive/extract", map[string]string{})
		req = withProjectCookie(req, env.ProjectDir)
		w := callHandler(ServeFileArchiveExtract, req)
		assertErrorMsgKey(t, w, "MissingPath")
	})
	t.Run("unsupported", func(t *testing.T) {
		w := callHandler(ServeFileArchiveExtract, extractTestReq(t, env.ProjectDir, "notarchive.txt"))
		assertErrorMsgKey(t, w, "ArchiveUnsupported")
	})
	t.Run("directory", func(t *testing.T) {
		require.NoError(t, os.MkdirAll(filepath.Join(env.ProjectDir, "dir.zip"), 0o755))
		w := callHandler(ServeFileArchiveExtract, extractTestReq(t, env.ProjectDir, "dir.zip"))
		assertErrorMsgKey(t, w, "NotAFile")
	})
	t.Run("missing file", func(t *testing.T) {
		w := callHandler(ServeFileArchiveExtract, extractTestReq(t, env.ProjectDir, "missing.zip"))
		assert.Equal(t, http.StatusNotFound, w.Code)
	})
	t.Run("corrupt archive cleans up destination", func(t *testing.T) {
		w := callHandler(ServeFileArchiveExtract, extractTestReq(t, env.ProjectDir, "bad.zip"))
		assertErrorMsgKey(t, w, "ArchiveExtractFailed")
		_, err := os.Stat(filepath.Join(env.ProjectDir, "bad"))
		assert.True(t, os.IsNotExist(err), "failed extraction must not leave its folder behind")
	})
	t.Run("encrypted archive", func(t *testing.T) {
		encPath := filepath.Join(env.ProjectDir, "secret.zip")
		f, err := os.Create(encPath)
		require.NoError(t, err)
		zw := zip.NewWriter(f)
		hdr := &zip.FileHeader{Name: "secret.txt", Method: zip.Store}
		hdr.Flags |= 0x1
		wr, err := zw.CreateHeader(hdr)
		require.NoError(t, err)
		_, _ = wr.Write([]byte("secret"))
		require.NoError(t, zw.Close())
		require.NoError(t, f.Close())
		w := callHandler(ServeFileArchiveExtract, extractTestReq(t, env.ProjectDir, "secret.zip"))
		assertErrorMsgKey(t, w, "ArchiveEncrypted")
		_, err = os.Stat(filepath.Join(env.ProjectDir, "secret"))
		assert.True(t, os.IsNotExist(err))
	})
	t.Run("unsafe entry cleans up destination", func(t *testing.T) {
		badPath := filepath.Join(env.ProjectDir, "evil.zip")
		f, err := os.Create(badPath)
		require.NoError(t, err)
		zw := zip.NewWriter(f)
		wr, err := zw.Create("../escape.txt")
		require.NoError(t, err)
		_, _ = io.WriteString(wr, "x")
		require.NoError(t, zw.Close())
		require.NoError(t, f.Close())
		w := callHandler(ServeFileArchiveExtract, extractTestReq(t, env.ProjectDir, "evil.zip"))
		assertErrorMsgKey(t, w, "ArchiveUnsafeEntry")
		_, err = os.Stat(filepath.Join(env.ProjectDir, "evil"))
		assert.True(t, os.IsNotExist(err))
	})
}

func TestWriteArchiveExtractErrorMapping(t *testing.T) {
	cases := []struct {
		err error
		key string
	}{
		{filex.ErrArchiveEncrypted, "ArchiveEncrypted"},
		{filex.ErrArchiveUnsupported, "ArchiveUnsupported"},
		{filex.ErrArchiveUnsafeEntry, "ArchiveUnsafeEntry"},
		{filex.ErrArchiveExtractLimit, "ArchiveExtractLimit"},
		{io.ErrUnexpectedEOF, "ArchiveExtractFailed"},
	}
	for _, tc := range cases {
		req := httptest.NewRequest(http.MethodPost, "/api/file/archive/extract", http.NoBody)
		w := httptest.NewRecorder()
		writeArchiveExtractError(w, req, "x.zip", tc.err)
		assertErrorMsgKey(t, w, tc.key)
	}
}

func TestArchiveExtractBaseName(t *testing.T) {
	cases := map[string]string{
		"sample.zip":   "sample",
		"a.tar.gz":     "a",
		"a.tgz":        "a",
		"a.tar.bz2":    "a",
		"a.tbz2":       "a",
		"a.tbz":        "a",
		"a.tar.xz":     "a",
		"a.txz":        "a",
		"a.tar":        "a",
		"a.rar":        "a",
		"a.7z":         "a",
		"a.part01.rar": "a",
		"a.part2.rar":  "a",
		"a.partx.rar":  "a.partx",
		".zip":         "archive",
		"..zip":        "archive",
		"...zip":       "archive",
		"a/b.zip":      "archive",
		`a\b.zip`:      "archive",
		"noext":        "noext",
		"a.part.rar":   "a.part",
	}
	for in, want := range cases {
		assert.Equal(t, want, archiveExtractBaseName(in), in)
	}
}

func TestCreateExtractDirFailure(t *testing.T) {
	dir := t.TempDir()
	parent := filepath.Join(dir, "notadir")
	require.NoError(t, os.WriteFile(parent, []byte("x"), 0o644))
	_, err := createExtractDir(filepath.Join(parent, "a.zip"))
	assert.Error(t, err)
}
