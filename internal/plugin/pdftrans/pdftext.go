package pdftrans

import (
	"errors"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"

	"clawbench/internal/httpx"
	"clawbench/internal/kb"
	"clawbench/internal/model"
	"clawbench/internal/plugins"
)

// ServePDFText handles POST /api/fs/pdf-text: turn one PDF into per-page
// paragraph blocks with coordinates.
//
// The translated reading view needs two things a plain text extract cannot
// give: a paragraph split (so the panel is a list of paragraphs, not one
// slab) and a box per paragraph (so clicking a translation can point back at
// the page). Both come from the same walk — see kb.PDFPagesText.
func ServePDFText(w http.ResponseWriter, r *http.Request) {
	if !httpx.RequireMethod(w, r, http.MethodPost) {
		return
	}
	var req struct {
		Path string `json:"path"`
	}
	if !httpx.DecodeJSON(w, r, &req) {
		return
	}
	absPath, ok := httpx.ResolveAbsPath(w, r, req.Path)
	if !ok {
		return
	}
	if !strings.EqualFold(filepath.Ext(absPath), ".pdf") {
		httpx.WriteLocalizedErrorf(w, r, http.StatusBadRequest, "InvalidPath")
		return
	}
	info, err := os.Stat(absPath)
	if err != nil || info.IsDir() {
		httpx.WriteLocalizedError(w, r, model.NotFound(nil, "FileNotFoundShort"))
		return
	}
	// A PDF big enough to matter for a reading pane is nowhere near this; the
	// limit exists so a hostile path cannot make us parse a 2GB file.
	if info.Size() > 64<<20 {
		httpx.WriteLocalizedErrorf(w, r, http.StatusBadRequest, "FileTooLarge")
		return
	}

	pages, err := pdfTextCache.pages(absPath, info.ModTime())
	if err != nil {
		writePDFTextError(w, r, err)
		return
	}
	httpx.WriteJSON(w, http.StatusOK, map[string]any{"pages": pages})
}

// writePDFTextError maps the PDF extractor's reason codes onto localized
// messages. Each reason is a stable code, not display text.
func writePDFTextError(w http.ResponseWriter, r *http.Request, err error) {
	var fe *kb.FileError
	if errors.As(err, &fe) {
		switch fe.Reason {
		case kb.ReasonPDFEncrypted:
			httpx.WriteLocalizedErrorf(w, r, http.StatusBadRequest, "PDFEncrypted")
			return
		case kb.ReasonPDFMalformed, kb.ReasonPDFNoText, kb.ReasonNoText:
			httpx.WriteLocalizedErrorf(w, r, http.StatusBadRequest, "PDFNoText")
			return
		}
	}
	httpx.WriteLocalizedErrorf(w, r, http.StatusInternalServerError, "InternalError")
}

// MountRoutes 挂载 PDF 译文功能的 HTTP 接口。
func MountRoutes(m plugins.Mount) {
	m.Auth("/api/fs/pdf-text", ServePDFText)
}

// ── parse cache ──────────────────────────────────────────────────────────

// pdfTextCacheStore keeps the last parse of a file keyed by path + mtime.
//
// Only the PARSE is cached: the translation itself is cached by content hash
// in texttrans, which is what actually costs money. Re-parsing an unchanged
// PDF on every panel open would just burn CPU.
type pdfTextCacheStore struct {
	mu      sync.Mutex
	entries map[string]pdfTextEntry
}

type pdfTextEntry struct {
	modTime time.Time
	pages   []kb.PDFPage
}

var pdfTextCache = &pdfTextCacheStore{entries: map[string]pdfTextEntry{}}

// maxPDFTextCacheEntries bounds the map: a session that opens many papers
// should not keep every parse alive forever.
const maxPDFTextCacheEntries = 32

func (c *pdfTextCacheStore) pages(absPath string, modTime time.Time) ([]kb.PDFPage, error) {
	c.mu.Lock()
	if e, ok := c.entries[absPath]; ok && e.modTime.Equal(modTime) {
		c.mu.Unlock()
		return e.pages, nil
	}
	c.mu.Unlock()

	pages, err := kb.PDFPagesText(absPath)
	if err != nil {
		return nil, err
	}

	c.mu.Lock()
	if len(c.entries) >= maxPDFTextCacheEntries {
		// Drop everything rather than track LRU order: the entries are cheap
		// to rebuild and a session rarely holds more than a few papers.
		c.entries = map[string]pdfTextEntry{}
	}
	c.entries[absPath] = pdfTextEntry{modTime: modTime, pages: pages}
	c.mu.Unlock()
	return pages, nil
}
