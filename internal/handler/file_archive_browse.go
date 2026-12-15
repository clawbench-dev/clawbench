package handler

import (
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"os"
	"path"
	"path/filepath"
	"strconv"
	"strings"

	"clawbench/internal/filex"
	"clawbench/internal/model"
)

const svgExt = ".svg"

const (
	// maxArchiveListEntries caps the number of entries returned for one archive.
	maxArchiveListEntries = 2000
	// maxArchiveTextBytes bounds the text returned by the JSON preview endpoint.
	maxArchiveTextBytes = 2 * 1024 * 1024
	// maxArchiveRawBytes bounds a raw entry download/preview (images, media).
	maxArchiveRawBytes = 32 * 1024 * 1024
)

// resolveArchivePath resolves the ?path= query parameter (project-relative or
// absolute) using the same access rules as the file endpoints.
func resolveArchivePath(w http.ResponseWriter, r *http.Request) (absPath, projectPath string, isExternal bool, ok bool) {
	projectPath, ok = requireProject(w, r)
	if !ok {
		return "", "", false, false
	}
	p := strings.TrimSpace(r.URL.Query().Get("path"))
	if p == "" {
		writeLocalizedErrorf(w, r, http.StatusBadRequest, "MissingPath")
		return "", "", false, false
	}
	if strings.HasPrefix(p, "/") || filepath.IsAbs(p) {
		abs, err := filepath.Abs(p)
		if err != nil {
			writeLocalizedErrorf(w, r, http.StatusBadRequest, "InvalidFilePath")
			return "", "", false, false
		}
		if !isPathUnderAnyRoot(abs) {
			writeLocalizedError(w, r, model.Forbidden(nil, "AccessDenied"))
			return "", "", false, false
		}
		return abs, projectPath, true, true
	}
	basePath, _ := filepath.Abs(projectPath)
	abs, ok := validateAndResolveReadPath(w, r, basePath, path.Clean(p))
	if !ok {
		return "", "", false, false
	}
	return abs, projectPath, false, true
}

// ServeFileArchiveList handles GET /api/file/archive/list?path=...
// It returns the archive's file entries (directories skipped, capped).
func ServeFileArchiveList(w http.ResponseWriter, r *http.Request) {
	if !requireMethod(w, r, http.MethodGet) {
		return
	}
	absPath, projectPath, isExternal, ok := resolveArchivePath(w, r)
	if !ok {
		return
	}
	if filex.ArchiveFormat(filepath.Base(absPath)) == "" {
		writeLocalizedErrorf(w, r, http.StatusBadRequest, "ArchiveUnsupported")
		return
	}
	info, err := os.Stat(absPath)
	if err != nil {
		handleStatError(w, r, absPath, err)
		return
	}
	if info.IsDir() {
		writeLocalizedErrorf(w, r, http.StatusBadRequest, "NotAFile")
		return
	}
	listing, err := filex.ListArchive(absPath, maxArchiveListEntries)
	if err != nil {
		writeArchiveReadError(w, r, err)
		return
	}
	writeJSON(w, http.StatusOK, struct {
		Name      string               `json:"name"`
		Path      string               `json:"path"`
		Format    string               `json:"format"`
		Entries   []filex.ArchiveEntry `json:"entries"`
		Truncated bool                 `json:"truncated"`
	}{
		Name:      info.Name(),
		Path:      filex.ResponsePath(absPath, projectPath, isExternal),
		Format:    listing.Format,
		Entries:   listing.Entries,
		Truncated: listing.Truncated,
	})
}

// ServeFileArchiveEntry handles GET /api/file/archive/entry?path=...&index=N
// Without raw=1 it answers a JSON preview payload (text or isBinary); with
// raw=1 it streams the entry bytes (images/audio/video inline, others as a
// download).
func ServeFileArchiveEntry(w http.ResponseWriter, r *http.Request) {
	if !requireMethod(w, r, http.MethodGet) {
		return
	}
	absPath, projectPath, isExternal, ok := resolveArchivePath(w, r)
	if !ok {
		return
	}
	idx, err := strconv.Atoi(r.URL.Query().Get("index"))
	if err != nil || idx < 0 {
		writeLocalizedErrorf(w, r, http.StatusBadRequest, "ArchiveInvalid")
		return
	}
	stream, err := filex.OpenArchiveEntry(absPath, idx)
	if err != nil {
		writeArchiveReadError(w, r, err)
		return
	}
	defer func() { _ = stream.Close() }()

	if r.URL.Query().Get("raw") == "1" {
		serveRawArchiveEntry(w, r, stream, r.URL.Query().Get("download") == "1")
		return
	}

	data, err := io.ReadAll(io.LimitReader(stream, maxArchiveTextBytes+1))
	if err != nil {
		writeArchiveReadError(w, r, err)
		return
	}
	truncated := len(data) > maxArchiveTextBytes
	if truncated {
		data = data[:maxArchiveTextBytes]
	}
	isBinary := filex.HasBinaryContent(data)
	content := ""
	if !isBinary {
		if model.IsTextFile(stream.Name) {
			data = []byte(strings.ToValidUTF8(string(data), "\uFFFD"))
		} else {
			var sanitizeTruncated bool
			data, sanitizeTruncated = filex.SanitizeTextContent(data)
			truncated = truncated || sanitizeTruncated
		}
		content = string(data)
	}
	writeJSON(w, http.StatusOK, struct {
		Name      string `json:"name"`
		Path      string `json:"path"`
		Index     int    `json:"index"`
		Size      int64  `json:"size"`
		Content   string `json:"content"`
		IsBinary  bool   `json:"isBinary"`
		Truncated bool   `json:"truncated"`
	}{
		Name:      stream.Name,
		Path:      filex.ResponsePath(absPath, projectPath, isExternal),
		Index:     idx,
		Size:      stream.Size,
		Content:   content,
		IsBinary:  isBinary,
		Truncated: truncated,
	})
}

// serveRawArchiveEntry writes an entry's bytes. Only passive media types are
// served inline; everything else (including HTML/SVG/JS) is an attachment so a
// direct navigation cannot execute archive content in the app's origin.
func serveRawArchiveEntry(w http.ResponseWriter, r *http.Request, stream *filex.ArchiveEntryStream, download bool) {
	// Declared size is an early reject only; the read below enforces the same
	// cap for archives whose header under-reports the entry size.
	if stream.Size > maxArchiveRawBytes {
		writeLocalizedErrorf(w, r, http.StatusBadRequest, "FileTooLarge")
		return
	}
	data, err := io.ReadAll(io.LimitReader(stream, maxArchiveRawBytes+1))
	if err != nil {
		writeArchiveReadError(w, r, err)
		return
	}
	if len(data) > maxArchiveRawBytes {
		writeLocalizedErrorf(w, r, http.StatusBadRequest, "FileTooLarge")
		return
	}
	name := path.Base(strings.ReplaceAll(stream.Name, "\\", "/"))
	ext := strings.ToLower(filepath.Ext(name))
	mime := filex.MimeTypes[ext]
	if mime == "" {
		mime = filex.MimeOctetStream
	}
	inline := !download && ext != svgExt &&
		(strings.HasPrefix(mime, "image/") || strings.HasPrefix(mime, "audio/") || strings.HasPrefix(mime, "video/"))
	w.Header().Set("Content-Type", mime)
	w.Header().Set("X-Content-Type-Options", "nosniff")
	w.Header().Set("Content-Security-Policy", "sandbox; default-src 'none'")
	w.Header().Set("Cache-Control", "no-store")
	if inline {
		w.Header().Set("Content-Disposition", fmt.Sprintf(`inline; filename=%q`, filex.SanitizeArchiveName(name)))
	} else {
		w.Header().Set("Content-Disposition", filex.ContentDispositionAttachment(name))
	}
	w.Header().Set("Content-Length", strconv.Itoa(len(data)))
	w.WriteHeader(http.StatusOK)
	if _, err := w.Write(data); err != nil { //nolint:gosec // entry bytes are attachment-only unless passive media
		slog.Warn("archive entry write failed", "name", stream.Name, "err", err)
	}
}

// writeArchiveReadError maps archive browsing errors to localized responses.
func writeArchiveReadError(w http.ResponseWriter, r *http.Request, err error) {
	switch {
	case errors.Is(err, filex.ErrArchiveUnsupported):
		writeLocalizedErrorf(w, r, http.StatusBadRequest, "ArchiveUnsupported")
	case errors.Is(err, filex.ErrArchiveEncrypted):
		writeLocalizedErrorf(w, r, http.StatusBadRequest, "ArchiveEncrypted")
	case errors.Is(err, filex.ErrArchiveEntryNotFound):
		writeLocalizedErrorf(w, r, http.StatusNotFound, "ArchiveEntryNotFound")
	default:
		slog.Warn("archive read failed", "path", r.URL.Query().Get("path"), "err", err)
		writeLocalizedErrorf(w, r, http.StatusBadRequest, "ArchiveInvalid")
	}
}
