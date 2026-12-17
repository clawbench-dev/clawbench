package pdftrans

import (
	"errors"
	"io"
	"log/slog"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"

	"clawbench/internal/filex"
	"clawbench/internal/httpx"
	"clawbench/internal/kb"
	"clawbench/internal/model"
	"clawbench/internal/plugins"
	"clawbench/internal/texttrans"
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
		Path       string `json:"path"`
		TargetLang string `json:"targetLang"`
	}
	if !httpx.DecodeJSON(w, r, &req) {
		return
	}
	var projectPath string
	if req.Path != "" && !filepath.IsAbs(req.Path) {
		// Resolve the project once up front: a missing cookie writes one error,
		// and the same value serves both the virtual probe and ResolveAbsPath.
		p, ok := httpx.RequireProject(w, r)
		if !ok {
			return
		}
		projectPath = p
	}
	// A PDF entry inside an archive: the same shared resolution the other
	// archive-aware endpoints use, then a short-lived temp file for the parser.
	if archiveAbs, inner, isVirtual := filex.ResolveVirtualArchivePath(projectPath, req.Path); isVirtual && inner != "" {
		serveVirtualPDFText(w, r, archiveAbs, inner, req.TargetLang)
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

	pages, err := pdfTextCache.pages(absPath, info.ModTime(), info.Size())
	if err != nil {
		writePDFTextError(w, r, err)
		return
	}
	resp := map[string]any{"pages": pages}
	if cached := cachedBlockTranslations(pages, req.TargetLang); len(cached) > 0 {
		resp["translations"] = cached
	}
	httpx.WriteJSON(w, http.StatusOK, resp)
}

// cachedBlockTranslations looks up already-cached translations for every text
// block, keyed by block id.
//
// The reading rail used to start from an empty map and call the translate
// endpoint once per paragraph, so reopening an already-translated PDF showed
// the count climbing from 0 again. Returning the cached answers alongside the
// parsed pages lets the panel open with them already in place; misses still go
// through the normal per-block translation path.
func cachedBlockTranslations(pages []kb.PDFPage, targetLang string) map[string]string {
	if targetLang == "" || !texttrans.IsSupportedLang(targetLang) {
		return nil
	}
	out := map[string]string{}
	for _, p := range pages {
		for _, b := range p.Blocks {
			text, ok, err := texttrans.CachedTranslation(b.Text, targetLang)
			if err != nil {
				if !errors.Is(err, texttrans.ErrEmptyText) {
					slog.Warn("pdftrans: cached translation lookup failed", "block", b.ID, "err", err)
				}
				continue
			}
			if ok {
				out[b.ID] = text
			}
		}
	}
	return out
}

// serveVirtualPDFText parses a PDF entry from an archive (via a short-lived
// temp file, since the PDF reader takes a path).
//
// It answers with the same shape the on-disk branch does, cached translations
// included: the reading rail opens with whatever was already paid for instead
// of re-requesting every paragraph. The parse itself is NOT cached — a temp
// path is different on every call, so the path+mtime key could never hit.
func serveVirtualPDFText(w http.ResponseWriter, r *http.Request, archiveAbs, inner, targetLang string) {
	if !strings.EqualFold(filepath.Ext(inner), ".pdf") {
		httpx.WriteLocalizedErrorf(w, r, http.StatusBadRequest, "InvalidPath")
		return
	}
	stream, err := filex.OpenArchiveEntryByName(archiveAbs, inner)
	if err != nil {
		switch {
		case errors.Is(err, filex.ErrArchiveEncrypted):
			httpx.WriteLocalizedErrorf(w, r, http.StatusBadRequest, "ArchiveEncrypted")
		case errors.Is(err, filex.ErrArchiveEntryNotFound):
			httpx.WriteLocalizedError(w, r, model.NotFound(nil, "FileNotFoundShort"))
		default:
			httpx.WriteLocalizedErrorf(w, r, http.StatusBadRequest, "ArchiveInvalid")
		}
		return
	}
	defer func() { _ = stream.Close() }()
	if stream.Size > 64<<20 {
		httpx.WriteLocalizedErrorf(w, r, http.StatusBadRequest, "FileTooLarge")
		return
	}
	data, err := io.ReadAll(io.LimitReader(stream, 64<<20+1))
	if err != nil {
		httpx.WriteLocalizedErrorf(w, r, http.StatusBadRequest, "ArchiveInvalid")
		return
	}
	if int64(len(data)) > 64<<20 {
		httpx.WriteLocalizedErrorf(w, r, http.StatusBadRequest, "FileTooLarge")
		return
	}
	tmp, err := os.CreateTemp("", "clawbench-pdf-*.pdf")
	if err != nil {
		httpx.WriteLocalizedErrorf(w, r, http.StatusInternalServerError, "InternalError")
		return
	}
	tmpPath := tmp.Name()
	defer func() { _ = os.Remove(tmpPath) }()
	if _, werr := tmp.Write(data); werr != nil {
		_ = tmp.Close()
		httpx.WriteLocalizedErrorf(w, r, http.StatusInternalServerError, "InternalError")
		return
	}
	if cerr := tmp.Close(); cerr != nil {
		httpx.WriteLocalizedErrorf(w, r, http.StatusInternalServerError, "InternalError")
		return
	}
	pages, err := kb.PDFPagesText(tmpPath)
	if err != nil {
		writePDFTextError(w, r, err)
		return
	}
	resp := map[string]any{"pages": pages}
	if cached := cachedBlockTranslations(pages, targetLang); len(cached) > 0 {
		resp["translations"] = cached
	}
	httpx.WriteJSON(w, http.StatusOK, resp)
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
	m.Auth("/api/fs/pdf-page-text", ServePDFPageText)
}

// ── parse cache ──────────────────────────────────────────────────────────

// pdfTextCacheStore keeps the last parse of a file keyed by path + mtime + size.
//
// Only the PARSE is cached: the translation itself is cached by content hash
// in texttrans, which is what actually costs money. Re-parsing an unchanged
// PDF on every panel open would just burn CPU.
//
// Size rides along with mtime because rsync / checkout / build tools happily
// produce a rewritten file whose mtime equals the old one; the parse would then
// describe a document that no longer exists.
type pdfTextCacheStore struct {
	mu      sync.Mutex
	entries map[string]pdfTextEntry
}

type pdfTextEntry struct {
	modTime time.Time
	size    int64
	pages   []kb.PDFPage
}

var pdfTextCache = &pdfTextCacheStore{entries: map[string]pdfTextEntry{}}

// maxPDFTextCacheEntries bounds the map: a session that opens many papers
// should not keep every parse alive forever.
const maxPDFTextCacheEntries = 32

func (c *pdfTextCacheStore) pages(absPath string, modTime time.Time, size int64) ([]kb.PDFPage, error) {
	c.mu.Lock()
	if e, ok := c.entries[absPath]; ok && e.modTime.Equal(modTime) && e.size == size {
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
	c.entries[absPath] = pdfTextEntry{modTime: modTime, size: size, pages: pages}
	c.mu.Unlock()
	return pages, nil
}
