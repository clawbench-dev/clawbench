package handler

import (
	"archive/tar"
	"archive/zip"
	"compress/gzip"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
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

// The legacy /api/file/archive/list and /api/file/archive/entry endpoints were
// removed once the file manager moved to virtual directory paths. Their raw
// safety helper (serveRawArchiveEntry / archiveRawResponseHeaders) is still
// shared with the virtual raw endpoint and stays covered here.
func TestServeRawArchiveEntryHeaders(t *testing.T) {
	req := archiveTestReq(t, http.MethodGet, "/api/fs/raw/x.zip/a.png", t.TempDir())

	cases := []struct {
		name     string
		file     string
		download bool
		body     string
		wantMime string
		wantDisp string
	}{
		{"image inline", "pic.png", false, "\x89PNG\r\n\x1a\nfake", "image/png", "inline"},
		{"svg never inline", "icon.svg", false, "<svg onload=alert(1)>", "image/svg+xml", "attachment"},
		{"html never inline", "page.html", false, "<script>alert(1)</script>", filex.MimeOctetStream, "attachment"},
		{"download forces attachment", "pic.png", true, "png-bytes", "image/png", "attachment"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			w := httptest.NewRecorder()
			stream := &filex.ArchiveEntryStream{Name: tc.file, Size: int64(len(tc.body)), ReadCloser: io.NopCloser(strings.NewReader(tc.body))}
			serveRawArchiveEntry(w, req, stream, tc.download)
			assertOK(t, w)
			assert.Equal(t, tc.wantMime, w.Header().Get("Content-Type"))
			assert.Contains(t, w.Header().Get("Content-Disposition"), tc.wantDisp)
			assert.Equal(t, "nosniff", w.Header().Get("X-Content-Type-Options"))
			assert.Equal(t, "sandbox; default-src 'none'", w.Header().Get("Content-Security-Policy"))
			assert.Equal(t, "no-store", w.Header().Get("Cache-Control"))
		})
	}

	t.Run("inline non-ASCII name keeps RFC 5987 filename*", func(t *testing.T) {
		w := httptest.NewRecorder()
		stream := &filex.ArchiveEntryStream{Name: "活动.png", Size: 3, ReadCloser: io.NopCloser(strings.NewReader("png"))}
		serveRawArchiveEntry(w, req, stream, false)
		assertOK(t, w)
		disp := w.Header().Get("Content-Disposition")
		assert.Contains(t, disp, `filename="活动.png"`)
		assert.Contains(t, disp, "filename*=UTF-8''")
		assert.Contains(t, disp, "%E6%B4%BB")
	})

	t.Run("raw entry too large", func(t *testing.T) {
		w := httptest.NewRecorder()
		stream := &filex.ArchiveEntryStream{Name: "big.bin", Size: maxArchiveRawBytes + 1, ReadCloser: io.NopCloser(strings.NewReader(""))}
		serveRawArchiveEntry(w, req, stream, false)
		assertErrorMsgKey(t, w, "FileTooLarge")
	})

	t.Run("raw entry read error", func(t *testing.T) {
		w := httptest.NewRecorder()
		stream := &filex.ArchiveEntryStream{Name: "broken.png", Size: 10, ReadCloser: io.NopCloser(errReader{})}
		serveRawArchiveEntry(w, req, stream, false)
		assertErrorMsgKey(t, w, "ArchiveInvalid")
	})
}

func TestWriteArchiveReadErrorMapping(t *testing.T) {
	req, err := http.NewRequest(http.MethodGet, "/api/fs/raw/x.zip/a.txt", http.NoBody)
	require.NoError(t, err)
	cases := []struct {
		err    error
		status int
		key    string
	}{
		{filex.ErrArchiveUnsupported, http.StatusBadRequest, "ArchiveUnsupported"},
		{filex.ErrArchiveEncrypted, http.StatusBadRequest, "ArchiveEncrypted"},
		{filex.ErrArchiveEntryNotFound, http.StatusNotFound, "ArchiveEntryNotFound"},
		{errors.New("corrupt"), http.StatusBadRequest, "ArchiveInvalid"},
	}
	for _, tc := range cases {
		w := httptest.NewRecorder()
		writeArchiveReadError(w, req, tc.err)
		assert.Equal(t, tc.status, w.Code)
		assertErrorMsgKey(t, w, tc.key)
	}
}
