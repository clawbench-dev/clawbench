package pdftrans

import (
	"archive/zip"
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"

	"clawbench/internal/dbschema"
	"clawbench/internal/handlertest"
	"clawbench/internal/model"
	"clawbench/internal/store"
	"clawbench/internal/texttrans"

	"github.com/stretchr/testify/require"
)

// withProject attaches the project cookie the handler needs to resolve a
// relative path.
func withProject(t *testing.T, r *http.Request, dir string) *http.Request {
	t.Helper()
	return handlertest.WithProjectCookie(r, dir)
}

// call drives ServePDFText and returns the recorder.
func call(t *testing.T, method, path string, body any) *httptest.ResponseRecorder {
	t.Helper()
	return handlertest.Call(ServePDFText, handlertest.NewRequest(t, method, path, body))
}

// minimalPDF writes a well-formed 1-page PDF whose content stream is empty: a
// scanned page, as far as text extraction is concerned.
//
// The xref table must be real: the pdf library rejects a file it cannot
// resolve the cross-reference table for, and reports it as "encrypted".
func minimalPDF(t *testing.T, dir, name string) string {
	t.Helper()
	path := filepath.Join(dir, name)
	require.NoError(t, os.WriteFile(path, emptyPagePDF(), 0o644))
	return path
}

// emptyPagePDF builds a valid 1-page PDF with no text.
func emptyPagePDF() []byte {
	var b strings.Builder
	b.WriteString("%PDF-1.4\n")
	offsets := make([]int, 5)
	writeObj := func(i int, body string) {
		offsets[i] = b.Len()
		b.WriteString(itoa(i) + " 0 obj\n" + body + "\nendobj\n")
	}
	writeObj(1, "<< /Type /Catalog /Pages 2 0 R >>")
	writeObj(2, "<< /Type /Pages /Kids [3 0 R] /Count 1 >>")
	writeObj(3, "<< /Type /Page /Parent 2 0 R /MediaBox [0 0 612 792] >>")
	writeObj(4, "<< /Length 0 >>\nstream\n\nendstream")
	xref := b.Len()
	b.WriteString("xref\n0 5\n0000000000 65535 f \n")
	for i := 1; i <= 4; i++ {
		off := itoa(offsets[i])
		for len(off) < 10 {
			off = "0" + off
		}
		b.WriteString(off + " 00000 n \n")
	}
	b.WriteString("trailer\n<< /Size 5 /Root 1 0 R >>\nstartxref\n" + itoa(xref) + "\n%%EOF\n")
	return []byte(b.String())
}

// itoa formats an int the way the xref table wants it (no padding here; the
// caller pads).
func itoa(i int) string {
	return strconv.Itoa(i)
}

// TestServePDFText_ImagePageIsMarked pins the scanned-page marker: a page with
// no extractable text must come back as kind "image" with no blocks, so the
// caller can route it to a vision model instead of translating nothing.
func TestServePDFText_ImagePageIsMarked(t *testing.T) {
	projectDir := t.TempDir()
	minimalPDF(t, projectDir, "scan.pdf")

	req := withProject(t, handlertest.NewRequest(t, http.MethodPost, "/api/fs/pdf-text",
		map[string]any{"path": "scan.pdf"}), projectDir)
	w := handlertest.Call(ServePDFText, req)
	require.Equal(t, http.StatusOK, w.Code, w.Body.String())

	var resp struct {
		Pages []struct {
			Page   int    `json:"page"`
			Kind   string `json:"kind"`
			Blocks []any  `json:"blocks"`
		} `json:"pages"`
	}
	require.NoError(t, json.NewDecoder(strings.NewReader(w.Body.String())).Decode(&resp))
	require.Len(t, resp.Pages, 1)
	require.Equal(t, 1, resp.Pages[0].Page)
	require.Equal(t, "image", resp.Pages[0].Kind)
	require.Empty(t, resp.Pages[0].Blocks)
}

// TestServePDFText_RejectsNonPDF pins the extension check: this endpoint only
// parses PDFs, anything else has its own extractor.
func TestServePDFText_RejectsNonPDF(t *testing.T) {
	projectDir := t.TempDir()
	require.NoError(t, os.WriteFile(filepath.Join(projectDir, "a.txt"), []byte("hi"), 0o644))

	req := withProject(t, handlertest.NewRequest(t, http.MethodPost, "/api/fs/pdf-text",
		map[string]any{"path": "a.txt"}), projectDir)
	w := handlertest.Call(ServePDFText, req)
	require.Equal(t, http.StatusBadRequest, w.Code)
}

// TestServePDFText_MissingFileIs404 pins the "not found" answer, which the
// panel relies on to show a disappeared file rather than an internal error.
func TestServePDFText_MissingFileIs404(t *testing.T) {
	projectDir := t.TempDir()
	req := withProject(t, handlertest.NewRequest(t, http.MethodPost, "/api/fs/pdf-text",
		map[string]any{"path": "nope.pdf"}), projectDir)
	w := handlertest.Call(ServePDFText, req)
	require.Equal(t, http.StatusNotFound, w.Code)
}

// TestServePDFText_RejectsBadMethod pins the POST-only contract.
func TestServePDFText_RejectsBadMethod(t *testing.T) {
	w := call(t, http.MethodGet, "/api/fs/pdf-text", nil)
	require.Equal(t, http.StatusMethodNotAllowed, w.Code)
}

// TestServePDFText_RejectsEmptyPath pins that an absent path is a client
// error, not a read of the project directory.
func TestServePDFText_RejectsEmptyPath(t *testing.T) {
	projectDir := t.TempDir()
	req := withProject(t, handlertest.NewRequest(t, http.MethodPost, "/api/fs/pdf-text",
		map[string]any{"path": ""}), projectDir)
	w := handlertest.Call(ServePDFText, req)
	require.Equal(t, http.StatusBadRequest, w.Code)
}

// TestServePDFText_ReturnsCachedTranslations pins the reopening path: when the
// client asks for a target language, blocks already translated come back with
// the parse so the panel does not start its counter from 0 again.
func TestServePDFText_ReturnsCachedTranslations(t *testing.T) {
	env, teardown := handlertest.Setup(t)
	defer teardown()
	_, err := store.WriteExec(dbschema.TextTranslationsDDL)
	require.NoError(t, err)

	sample, err := os.ReadFile(filepath.Join("..", "..", "..", "test", "pdf", "text-pdf-with-text.pdf"))
	require.NoError(t, err)
	require.NoError(t, os.WriteFile(filepath.Join(env.ProjectDir, "paper.pdf"), sample, 0o644))

	req := withProject(t, handlertest.NewRequest(t, http.MethodPost, "/api/fs/pdf-text",
		map[string]any{"path": "paper.pdf"}), env.ProjectDir)
	w := handlertest.Call(ServePDFText, req)
	require.Equal(t, http.StatusOK, w.Code, w.Body.String())
	var parsed struct {
		Pages []struct {
			Blocks []struct {
				ID   string `json:"id"`
				Text string `json:"text"`
			} `json:"blocks"`
		} `json:"pages"`
	}
	require.NoError(t, json.Unmarshal(w.Body.Bytes(), &parsed))
	require.NotEmpty(t, parsed.Pages)
	require.NotEmpty(t, parsed.Pages[0].Blocks)
	block := parsed.Pages[0].Blocks[0]

	// Populate the real translation cache through the normal path with a fake
	// model endpoint.
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"choices":[{"message":{"content":"译文"}}]}`))
	}))
	defer srv.Close()
	prev := model.ConfigInstance
	t.Cleanup(func() { model.ConfigInstance = prev })
	model.ConfigInstance = model.Config{}
	pid := int64(1)
	model.ReplaceProviders([]*model.Provider{{
		ID: pid, Name: "Test", Protocol: model.ProviderProtocolOpenAI,
		BaseURL: srv.URL, APIKey: "k", AuthMode: model.ProviderAuthAuto,
	}})
	model.ConfigInstance.HelperModel.ProviderID = &pid
	model.ConfigInstance.HelperModel.Model = "test"
	_, err = texttrans.Translate(context.Background(), block.Text, "zh", false)
	require.NoError(t, err)

	req2 := withProject(t, handlertest.NewRequest(t, http.MethodPost, "/api/fs/pdf-text",
		map[string]any{"path": "paper.pdf", "targetLang": "zh"}), env.ProjectDir)
	w2 := handlertest.Call(ServePDFText, req2)
	require.Equal(t, http.StatusOK, w2.Code, w2.Body.String())
	var withCached struct {
		Translations map[string]string `json:"translations"`
	}
	require.NoError(t, json.Unmarshal(w2.Body.Bytes(), &withCached))
	require.Equal(t, "译文", withCached.Translations[block.ID])
}

// TestPDFTextCache_SkipsReparseForUnchangedFile pins the cache key: a second
// call with the same (path, mtime) must not re-parse. We cannot count parses
// directly, so we assert the observable invariant — the same page list comes
// back and the cache entry exists.
func TestPDFTextCache_SkipsReparseForUnchangedFile(t *testing.T) {
	dir := t.TempDir()
	path := minimalPDF(t, dir, "cached.pdf")
	info, err := os.Stat(path)
	require.NoError(t, err)

	first, err := pdfTextCache.pages(path, info.ModTime(), info.Size())
	require.NoError(t, err)
	require.Len(t, first, 1)

	second, err := pdfTextCache.pages(path, info.ModTime(), info.Size())
	require.NoError(t, err)
	require.Equal(t, len(first), len(second))

	pdfTextCache.mu.Lock()
	_, cached := pdfTextCache.entries[path]
	pdfTextCache.mu.Unlock()
	require.True(t, cached, "the parse must be kept for an unchanged file")
}

// TestPDFTextCache_EvictsWhenFull pins the bound: a session that opens many
// papers must not keep every parse alive.
func TestPDFTextCache_EvictsWhenFull(t *testing.T) {
	dir := t.TempDir()
	for i := 0; i < maxPDFTextCacheEntries+1; i++ {
		path := minimalPDF(t, dir, filepath.Base(t.TempDir())+".pdf")
		info, err := os.Stat(path)
		require.NoError(t, err)
		_, err = pdfTextCache.pages(path, info.ModTime(), info.Size())
		require.NoError(t, err)
	}
	pdfTextCache.mu.Lock()
	n := len(pdfTextCache.entries)
	pdfTextCache.mu.Unlock()
	require.LessOrEqual(t, n, maxPDFTextCacheEntries)
}

// TestServePDFText_VirtualArchiveEntry pins reading a PDF stored inside a zip:
// the formal viewer's translation rail passes the virtual archive path.
func TestServePDFText_VirtualArchiveEntry(t *testing.T) {
	projectDir := t.TempDir()
	zipPath := filepath.Join(projectDir, "bundle.zip")
	f, err := os.Create(zipPath)
	require.NoError(t, err)
	zw := zip.NewWriter(f)
	entry, err := zw.Create("docs/scan.pdf")
	require.NoError(t, err)
	_, err = entry.Write(emptyPagePDF())
	require.NoError(t, err)
	require.NoError(t, zw.Close())
	require.NoError(t, f.Close())

	req := withProject(t, handlertest.NewRequest(t, http.MethodPost, "/api/fs/pdf-text",
		map[string]any{"path": "bundle.zip/docs/scan.pdf"}), projectDir)
	rec := httptest.NewRecorder()
	ServePDFText(rec, req)
	require.Equal(t, http.StatusOK, rec.Code, rec.Body.String())

	var resp struct {
		Pages []struct {
			Page int    `json:"page"`
			Kind string `json:"kind"`
		} `json:"pages"`
	}
	require.NoError(t, json.NewDecoder(strings.NewReader(rec.Body.String())).Decode(&resp))
	require.Len(t, resp.Pages, 1)
	require.Equal(t, "image", resp.Pages[0].Kind)

	// Non-PDF entries and missing entries are rejected cleanly.
	req = withProject(t, handlertest.NewRequest(t, http.MethodPost, "/api/fs/pdf-text",
		map[string]any{"path": "bundle.zip/docs/scan.txt"}), projectDir)
	rec = httptest.NewRecorder()
	ServePDFText(rec, req)
	require.Equal(t, http.StatusBadRequest, rec.Code)

	req = withProject(t, handlertest.NewRequest(t, http.MethodPost, "/api/fs/pdf-text",
		map[string]any{"path": "bundle.zip/docs/nope.pdf"}), projectDir)
	rec = httptest.NewRecorder()
	ServePDFText(rec, req)
	require.Equal(t, http.StatusNotFound, rec.Code)
}

func writeZipFile(t *testing.T, zipPath string, files map[string][]byte) {
	t.Helper()
	f, err := os.Create(zipPath)
	require.NoError(t, err)
	zw := zip.NewWriter(f)
	for name, body := range files {
		entry, err := zw.Create(name)
		require.NoError(t, err)
		_, err = entry.Write(body)
		require.NoError(t, err)
	}
	require.NoError(t, zw.Close())
	require.NoError(t, f.Close())
}

func TestServePDFText_VirtualArchiveErrorsAndAbsolutePath(t *testing.T) {
	projectDir := t.TempDir()
	prevRoots := model.RootPaths
	model.RootPaths = []string{projectDir}
	t.Cleanup(func() { model.RootPaths = prevRoots })
	zipPath := filepath.Join(projectDir, "bundle.zip")
	writeZipFile(t, zipPath, map[string][]byte{
		"docs/bad.pdf":  []byte("not a pdf"),
		"docs/scan.pdf": emptyPagePDF(),
	})

	// Absolute virtual path works too.
	req := withProject(t, handlertest.NewRequest(t, http.MethodPost, "/api/fs/pdf-text",
		map[string]any{"path": filepath.Join(zipPath, "docs", "scan.pdf")}), projectDir)
	rec := httptest.NewRecorder()
	ServePDFText(rec, req)
	require.Equal(t, http.StatusOK, rec.Code, rec.Body.String())

	// Malformed PDF inside the archive surfaces the extractor error.
	req = withProject(t, handlertest.NewRequest(t, http.MethodPost, "/api/fs/pdf-text",
		map[string]any{"path": "bundle.zip/docs/bad.pdf"}), projectDir)
	rec = httptest.NewRecorder()
	ServePDFText(rec, req)
	require.NotEqual(t, http.StatusOK, rec.Code)

	// Corrupt archive fails cleanly.
	corrupt := filepath.Join(projectDir, "bad.zip")
	require.NoError(t, os.WriteFile(corrupt, []byte("not zip"), 0o644))
	req = withProject(t, handlertest.NewRequest(t, http.MethodPost, "/api/fs/pdf-text",
		map[string]any{"path": "bad.zip/docs/scan.pdf"}), projectDir)
	rec = httptest.NewRecorder()
	ServePDFText(rec, req)
	require.Equal(t, http.StatusBadRequest, rec.Code)

	// Encrypted entry is rejected with the encrypted error.
	encPath := filepath.Join(projectDir, "enc.zip")
	ef, err := os.Create(encPath)
	require.NoError(t, err)
	zw := zip.NewWriter(ef)
	hdr := &zip.FileHeader{Name: "secret.pdf", Method: zip.Store}
	hdr.Flags |= 0x1
	entry, err := zw.CreateHeader(hdr)
	require.NoError(t, err)
	_, err = entry.Write(emptyPagePDF())
	require.NoError(t, err)
	require.NoError(t, zw.Close())
	require.NoError(t, ef.Close())
	req = withProject(t, handlertest.NewRequest(t, http.MethodPost, "/api/fs/pdf-text",
		map[string]any{"path": "enc.zip/secret.pdf"}), projectDir)
	rec = httptest.NewRecorder()
	ServePDFText(rec, req)
	require.Equal(t, http.StatusBadRequest, rec.Code)
	require.Contains(t, rec.Body.String(), "ArchiveEncrypted")

	// Missing project cookie on a relative path is an auth error.
	req = handlertest.NewRequest(t, http.MethodPost, "/api/fs/pdf-text",
		map[string]any{"path": "bundle.zip/docs/scan.pdf"})
	rec = httptest.NewRecorder()
	ServePDFText(rec, req)
	require.Equal(t, http.StatusForbidden, rec.Code)
}

// TestServePDFText_VirtualArchiveEntryReturnsCachedTranslations pins the
// reopening path for a PDF inside an archive: the reading rail must open with
// the translations already paid for, exactly like a PDF on disk.
func TestServePDFText_VirtualArchiveEntryReturnsCachedTranslations(t *testing.T) {
	env, teardown := handlertest.Setup(t)
	defer teardown()
	_, err := store.WriteExec(dbschema.TextTranslationsDDL)
	require.NoError(t, err)

	sample, err := os.ReadFile(filepath.Join("..", "..", "..", "test", "pdf", "text-pdf-with-text.pdf"))
	require.NoError(t, err)
	writeZipFile(t, filepath.Join(env.ProjectDir, "bundle.zip"), map[string][]byte{
		"docs/paper.pdf": sample,
	})

	req := withProject(t, handlertest.NewRequest(t, http.MethodPost, "/api/fs/pdf-text",
		map[string]any{"path": "bundle.zip/docs/paper.pdf"}), env.ProjectDir)
	w := handlertest.Call(ServePDFText, req)
	require.Equal(t, http.StatusOK, w.Code, w.Body.String())
	var parsed struct {
		Pages []struct {
			Blocks []struct {
				ID   string `json:"id"`
				Text string `json:"text"`
			} `json:"blocks"`
		} `json:"pages"`
	}
	require.NoError(t, json.Unmarshal(w.Body.Bytes(), &parsed))
	require.NotEmpty(t, parsed.Pages)
	require.NotEmpty(t, parsed.Pages[0].Blocks)
	block := parsed.Pages[0].Blocks[0]

	// Populate the real translation cache through the normal path.
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"choices":[{"message":{"content":"译文"}}]}`))
	}))
	defer srv.Close()
	prev := model.ConfigInstance
	t.Cleanup(func() { model.ConfigInstance = prev })
	model.ConfigInstance = model.Config{}
	pid := int64(1)
	model.ReplaceProviders([]*model.Provider{{
		ID: pid, Name: "Test", Protocol: model.ProviderProtocolOpenAI,
		BaseURL: srv.URL, APIKey: "k", AuthMode: model.ProviderAuthAuto,
	}})
	model.ConfigInstance.HelperModel.ProviderID = &pid
	model.ConfigInstance.HelperModel.Model = "test"
	_, err = texttrans.Translate(context.Background(), block.Text, "zh", false)
	require.NoError(t, err)

	req2 := withProject(t, handlertest.NewRequest(t, http.MethodPost, "/api/fs/pdf-text",
		map[string]any{"path": "bundle.zip/docs/paper.pdf", "targetLang": "zh"}), env.ProjectDir)
	w2 := handlertest.Call(ServePDFText, req2)
	require.Equal(t, http.StatusOK, w2.Code, w2.Body.String())
	var withCached struct {
		Translations map[string]string `json:"translations"`
	}
	require.NoError(t, json.Unmarshal(w2.Body.Bytes(), &withCached))
	require.Equal(t, "译文", withCached.Translations[block.ID])
}

// TestPDFTextCache_ReparsesWhenSizeChanges pins the size component of the
// cache key: a file rewritten in place with the same mtime (rsync -t,
// checkout) but a different length must not serve the old parse.
func TestPDFTextCache_ReparsesWhenSizeChanges(t *testing.T) {
	dir := t.TempDir()
	path := minimalPDF(t, dir, "rewritten.pdf")
	info, err := os.Stat(path)
	require.NoError(t, err)

	first, err := pdfTextCache.pages(path, info.ModTime(), info.Size())
	require.NoError(t, err)
	require.Len(t, first, 1)

	// Same path, same mtime, different size → cache miss → re-parse.
	second, err := pdfTextCache.pages(path, info.ModTime(), info.Size()+1)
	require.NoError(t, err)
	require.Len(t, second, 1)
	pdfTextCache.mu.Lock()
	e := pdfTextCache.entries[path]
	pdfTextCache.mu.Unlock()
	require.Equal(t, info.Size()+1, e.size, "entry must be refreshed for the new size")
}
