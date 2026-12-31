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
	"time"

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
	return resolveArchivePathValue(w, r, r.URL.Query().Get("path"))
}

// resolveArchivePathValue resolves an archive path supplied either in a query
// parameter or a JSON body.
func resolveArchivePathValue(w http.ResponseWriter, r *http.Request, rawPath string) (absPath, projectPath string, isExternal bool, ok bool) {
	projectPath, ok = requireProject(w, r)
	if !ok {
		return "", "", false, false
	}
	p := strings.TrimSpace(rawPath)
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
		Size      int64                `json:"size"`
		Modified  string               `json:"modified"`
		Entries   []filex.ArchiveEntry `json:"entries"`
		Truncated bool                 `json:"truncated"`
	}{
		Name:      info.Name(),
		Path:      filex.ResponsePath(absPath, projectPath, isExternal),
		Format:    listing.Format,
		Size:      info.Size(),
		Modified:  info.ModTime().Format(time.RFC3339),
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
	encodingName, encodingOK := filex.ResolveEncoding(r.URL.Query().Get("encoding"))
	if !encodingOK {
		writeLocalizedErrorf(w, r, http.StatusBadRequest, "InvalidEncoding")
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
	usedEncoding := ""
	if !isBinary {
		if !model.IsTextFile(stream.Name) {
			var sanitizeTruncated bool
			data, sanitizeTruncated = filex.SanitizeTextContent(data)
			truncated = truncated || sanitizeTruncated
		}
		// Same decode rules as GET /api/fs/file (filex is the single
		// implementation): auto-detect unless the caller picked one.
		decoded, enc, decErr := filex.DecodeText(data, encodingName)
		if decErr != nil {
			model.WriteError(w, model.Internal(fmt.Errorf("cannot decode file")))
			return
		}
		content = decoded
		usedEncoding = enc
	}
	writeJSON(w, http.StatusOK, struct {
		Name      string `json:"name"`
		Path      string `json:"path"`
		Index     int    `json:"index"`
		Size      int64  `json:"size"`
		Content   string `json:"content"`
		IsBinary  bool   `json:"isBinary"`
		Truncated bool   `json:"truncated"`
		Encoding  string `json:"encoding,omitempty"`
	}{
		Name:      stream.Name,
		Path:      filex.ResponsePath(absPath, projectPath, isExternal),
		Index:     idx,
		Size:      stream.Size,
		Content:   content,
		IsBinary:  isBinary,
		Truncated: truncated,
		Encoding:  usedEncoding,
	})
}

// ServeFileArchiveExtract handles POST /api/file/archive/extract
// Body: {"path": "..."}. Extracts the archive into a new sibling directory named
// after the archive (with a numeric suffix when that name already exists).
func ServeFileArchiveExtract(w http.ResponseWriter, r *http.Request) {
	if !requireMethod(w, r, http.MethodPost) {
		return
	}
	var req struct {
		Path string `json:"path"`
	}
	if !decodeJSON(w, r, &req) {
		return
	}
	absPath, projectPath, isExternal, ok := resolveArchivePathValue(w, r, req.Path)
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
	dest, err := createExtractDir(absPath)
	if err != nil {
		slog.Warn("archive extract: create directory failed", "path", absPath, "err", err)
		model.WriteError(w, model.Internal(fmt.Errorf("create extraction directory: %w", err)))
		return
	}
	result, err := filex.ExtractArchive(absPath, dest, filex.DefaultExtractLimits)
	if err != nil {
		_ = os.RemoveAll(dest)
		writeArchiveExtractError(w, r, req.Path, err)
		return
	}
	writeJSON(w, http.StatusOK, struct {
		Ok    bool   `json:"ok"`
		Dest  string `json:"dest"`
		Name  string `json:"name"`
		Files int    `json:"files"`
		Bytes int64  `json:"bytes"`
	}{
		Ok:    true,
		Dest:  filex.ResponsePath(dest, projectPath, isExternal),
		Name:  filepath.Base(dest),
		Files: result.Files,
		Bytes: result.Bytes,
	})
}

// createExtractDir creates a fresh sibling directory for the archive's contents.
// It never reuses an existing directory or overwrites existing files.
func createExtractDir(absPath string) (string, error) {
	parent := filepath.Dir(absPath)
	base := archiveExtractBaseName(filepath.Base(absPath))
	for i := 1; i <= 1000; i++ {
		name := base
		if i > 1 {
			name = fmt.Sprintf("%s (%d)", base, i)
		}
		dest := filepath.Join(parent, name)
		err := os.Mkdir(dest, 0o755)
		if err == nil {
			return dest, nil
		}
		if !os.IsExist(err) {
			return "", err
		}
	}
	return "", fmt.Errorf("too many existing directories named %q", base)
}

// archiveExtractBaseName strips the archive suffix (including multi-volume
// .partNN.rar) to derive the extraction folder name.
func archiveExtractBaseName(name string) string {
	lower := strings.ToLower(name)
	if strings.HasSuffix(lower, ".rar") {
		if idx := strings.LastIndex(lower, ".part"); idx > 0 {
			mid := name[idx+5 : len(name)-4]
			if allDigits(mid) {
				return sanitizeExtractBase(name[:idx])
			}
		}
	}
	for _, suffix := range []string{".tar.gz", ".tgz", ".tar.bz2", ".tbz2", ".tbz", ".tar.xz", ".txz", ".tar", ".zip", ".rar", ".7z"} {
		if strings.HasSuffix(lower, suffix) {
			return sanitizeExtractBase(name[:len(name)-len(suffix)])
		}
	}
	return sanitizeExtractBase(name)
}

func allDigits(s string) bool {
	if s == "" {
		return false
	}
	for _, r := range s {
		if r < '0' || r > '9' {
			return false
		}
	}
	return true
}

func sanitizeExtractBase(base string) string {
	if base == "" || base == "." || base == ".." || strings.ContainsAny(base, "/\\") {
		return "archive"
	}
	return base
}

// writeArchiveExtractError maps extraction errors to localized responses.
func writeArchiveExtractError(w http.ResponseWriter, r *http.Request, reqPath string, err error) {
	switch {
	case errors.Is(err, filex.ErrArchiveEncrypted):
		writeLocalizedErrorf(w, r, http.StatusBadRequest, "ArchiveEncrypted")
	case errors.Is(err, filex.ErrArchiveUnsupported):
		writeLocalizedErrorf(w, r, http.StatusBadRequest, "ArchiveUnsupported")
	case errors.Is(err, filex.ErrArchiveUnsafeEntry):
		writeLocalizedErrorf(w, r, http.StatusBadRequest, "ArchiveUnsafeEntry")
	case errors.Is(err, filex.ErrArchiveExtractLimit):
		writeLocalizedErrorf(w, r, http.StatusBadRequest, "ArchiveExtractLimit")
	default:
		slog.Warn("archive extract failed", "path", reqPath, "err", err)
		writeLocalizedErrorf(w, r, http.StatusBadRequest, "ArchiveExtractFailed")
	}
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
	archiveRawResponseHeaders(w, name, download)
	w.Header().Set("Content-Length", strconv.Itoa(len(data)))
	w.WriteHeader(http.StatusOK)
	if _, err := w.Write(data); err != nil { //nolint:gosec // entry bytes are attachment-only unless passive media
		slog.Warn("archive entry write failed", "name", stream.Name, "err", err)
	}
}

// archiveRawResponseHeaders sets the safety headers shared by every raw-byte
// archive response (the virtual /api/fs/raw path and the legacy archive entry
// endpoint). Only passive media types are ever served inline — never SVG,
// HTML, JS or SVG-looking types — and a download=1 request always forces an
// attachment.
func archiveRawResponseHeaders(w http.ResponseWriter, name string, download bool) {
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
		w.Header().Set("Content-Disposition", filex.ContentDispositionInline(name))
	} else {
		w.Header().Set("Content-Disposition", filex.ContentDispositionAttachment(name))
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
