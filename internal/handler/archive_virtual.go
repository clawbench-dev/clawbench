package handler

import (
	"bytes"
	"errors"
	"io"
	"log/slog"
	"net/http"
	"os"
	"path"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
	"time"

	"clawbench/internal/filex"
	"clawbench/internal/model"
)

const maxArchiveDirEntries = 20000

var (
	errVirtualNotDir    = errors.New("not a directory")
	errVirtualEntryMiss = errors.New("archive entry not found")
	errVirtualTooLarge  = errors.New("archive entry too large")
)

// splitVirtualArchivePath walks up from absPath looking for an existing archive
// file. If one is found, it returns that archive plus the inner path below it
// (forward-slash separated, empty for the archive root itself).
func splitVirtualArchivePath(absPath string) (archiveAbs, inner string, ok bool) {
	return filex.SplitVirtualArchivePath(absPath)
}

func normalizeVirtualEntryName(name string) string {
	n := strings.ReplaceAll(name, "\\", "/")
	n = path.Clean(n)
	if n == "." {
		return ""
	}
	n = strings.TrimPrefix(n, "./")
	n = strings.TrimPrefix(n, "/")
	return n
}

// listArchiveDirEntries lists one directory level inside an archive, shaped
// exactly like a normal /api/dir listing so the file manager can reuse its
// list/grid/tree views.
func listArchiveDirEntries(archiveAbs, inner string, maxEntries int) ([]filex.DirEntry, error) {
	listing, err := filex.ListArchiveAll(archiveAbs, maxEntries)
	if err != nil {
		return nil, err
	}
	return archiveChildrenFromEntries(listing.Entries, inner)
}

// buildArchiveDirTree builds the bulk "/api/dir/tree" shape from a single
// archive listing.
func buildArchiveDirTree(archiveAbs, inner string, showHidden bool, budget *int, truncated *bool) []DirTreeNode {
	listing, err := filex.ListArchiveAll(archiveAbs, maxArchiveDirEntries)
	if err != nil {
		return nil
	}
	return buildArchiveTreeLevel(listing.Entries, strings.Trim(normalizeVirtualEntryName(inner), "/"), showHidden, budget, truncated)
}

func buildArchiveTreeLevel(entries []filex.ArchiveEntry, inner string, showHidden bool, budget *int, truncated *bool) []DirTreeNode {
	items, err := archiveChildrenFromEntries(entries, inner)
	if err != nil {
		return nil
	}
	out := make([]DirTreeNode, 0, len(items))
	for _, item := range items {
		if treePrunesName(item.Name, showHidden) {
			continue
		}
		if *budget <= 0 {
			*truncated = true
			return out
		}
		*budget--
		node := DirTreeNode{DirEntry: item}
		if item.Type == entryTypeDir {
			nextInner := item.Name
			if inner != "" {
				nextInner = inner + "/" + item.Name
			}
			node.Children = buildArchiveTreeLevel(entries, nextInner, showHidden, budget, truncated)
		}
		out = append(out, node)
		if *truncated {
			return out
		}
	}
	return out
}

// archiveChildrenFromEntries is the shared immediate-children builder for both
// directory listings and the bulk tree.
func archiveChildrenFromEntries(entries []filex.ArchiveEntry, inner string) ([]filex.DirEntry, error) {
	inner = strings.Trim(normalizeVirtualEntryName(inner), "/")
	b := &archiveChildBuilder{inner: inner, children: map[string]*filex.DirEntry{}}
	if inner != "" {
		b.prefix = inner + "/"
	}
	for _, e := range entries {
		b.add(e)
	}
	if inner != "" {
		if b.foundFile {
			return nil, errVirtualNotDir
		}
		if !b.foundDir && len(b.children) == 0 {
			return nil, errVirtualEntryMiss
		}
	}
	items := make([]filex.DirEntry, 0, len(b.children))
	for _, item := range b.children {
		items = append(items, *item)
	}
	sort.Slice(items, func(i, j int) bool {
		if items[i].Type != items[j].Type {
			return items[i].Type == entryTypeDir
		}
		return items[i].Name < items[j].Name
	})
	return items, nil
}

type archiveChildBuilder struct {
	inner     string
	prefix    string
	children  map[string]*filex.DirEntry
	foundDir  bool
	foundFile bool
}

func (b *archiveChildBuilder) add(e filex.ArchiveEntry) {
	name := normalizeVirtualEntryName(e.Name)
	if name == "" {
		return
	}
	if b.inner != "" {
		if name == b.inner {
			if e.IsDir {
				b.foundDir = true
			} else {
				b.foundFile = true
			}
			return
		}
		if !strings.HasPrefix(name, b.prefix) {
			return
		}
		name = strings.TrimPrefix(name, b.prefix)
	}
	if name == "" {
		return
	}
	first := name
	if idx := strings.IndexByte(first, '/'); idx >= 0 {
		first = first[:idx]
	}
	if first == "" || first == "." || first == ".." {
		return
	}
	b.put(first, e, e.IsDir || strings.Contains(name, "/"))
}

func (b *archiveChildBuilder) put(name string, e filex.ArchiveEntry, isDir bool) {
	if existing, ok := b.children[name]; ok && existing.Type == entryTypeDir {
		return
	}
	if isDir {
		b.children[name] = &filex.DirEntry{Name: name, Type: entryTypeDir, Virtual: true}
		return
	}
	typ := entryTypeFile
	if model.IsImageFile(name) {
		typ = entryTypeImage
	}
	b.children[name] = &filex.DirEntry{
		Name:      name,
		Type:      typ,
		Size:      e.Size,
		Supported: model.IsSupportedFile(name),
		Virtual:   true,
	}
}

// resolveProjectVirtualArchive resolves a project-relative path that points
// inside an archive (or at the archive file itself). The archive itself must
// resolve under the project base after symlink resolution.
func resolveProjectVirtualArchive(basePath, relPath string) (archiveAbs, inner string, ok bool) {
	if relPath == "" {
		return "", "", false
	}
	absCandidate, err := filepath.Abs(filepath.Join(basePath, relPath))
	if err != nil {
		return "", "", false
	}
	archiveAbs, inner, ok = splitVirtualArchivePath(absCandidate)
	if !ok {
		return "", "", false
	}
	evalBase, err := filepath.EvalSymlinks(basePath)
	if err != nil {
		return "", "", false
	}
	evalArchive, err := filepath.EvalSymlinks(archiveAbs)
	if err != nil {
		return "", "", false
	}
	if !model.IsPathUnderBase(evalArchive, evalBase) {
		return "", "", false
	}
	return archiveAbs, inner, true
}

// resolveAnyVirtualArchive resolves an absolute path that points inside an
// archive whose file sits under one of the configured roots.
func resolveAnyVirtualArchive(absCandidate string) (archiveAbs, inner string, ok bool) {
	absPath, err := filepath.Abs(absCandidate)
	if err != nil {
		return "", "", false
	}
	archiveAbs, inner, ok = splitVirtualArchivePath(absPath)
	if !ok || !isPathUnderAnyRoot(archiveAbs) {
		return "", "", false
	}
	return archiveAbs, inner, true
}

// virtualGetFilePath detects a virtual archive path from a GetFile request
// (absolute ?target= or project-relative URL path).
func virtualGetFilePath(r *http.Request, projectPath string) (archiveAbs, inner string, isExternal, ok bool) {
	if queryPath := r.URL.Query().Get("target"); queryPath != "" {
		if !strings.HasPrefix(queryPath, "/") && !filepath.IsAbs(queryPath) {
			return "", "", false, false
		}
		archiveAbs, inner, ok = resolveAnyVirtualArchive(queryPath)
		if !ok || inner == "" {
			return "", "", false, false
		}
		return archiveAbs, inner, true, true
	}
	if strings.HasPrefix(r.URL.Path, "/api/fs/file/") {
		rel := strings.TrimLeft(r.URL.Path[len("/api/fs/file/"):], "/")
		rel = path.Clean(rel)
		if rel == ".." || path.IsAbs(rel) {
			return "", "", false, false
		}
		basePath, err := filepath.Abs(projectPath)
		if err != nil {
			return "", "", false, false
		}
		archiveAbs, inner, ok = resolveProjectVirtualArchive(basePath, rel)
		if !ok || inner == "" {
			return "", "", false, false
		}
		return archiveAbs, inner, false, true
	}
	return "", "", false, false
}

// virtualRawFilePath detects a virtual archive path from a raw-file request.
func virtualRawFilePath(r *http.Request, projectPath string) (archiveAbs, inner string, ok bool) {
	if queryPath := r.URL.Query().Get("target"); queryPath != "" {
		if !strings.HasPrefix(queryPath, "/") && !filepath.IsAbs(queryPath) {
			return "", "", false
		}
		archiveAbs, inner, ok = resolveAnyVirtualArchive(queryPath)
		if !ok || inner == "" {
			return "", "", false
		}
		return archiveAbs, inner, true
	}
	prefix := rawFilePrefix
	if strings.HasPrefix(r.URL.Path, legacyLocalFilePrefix) {
		prefix = legacyLocalFilePrefix
	}
	if !strings.HasPrefix(r.URL.Path, prefix) {
		return "", "", false
	}
	rel := strings.TrimLeft(r.URL.Path[len(prefix):], "/")
	rel = path.Clean(rel)
	if rel == ".." || path.IsAbs(rel) {
		return "", "", false
	}
	basePath, err := filepath.Abs(projectPath)
	if err != nil {
		return "", "", false
	}
	archiveAbs, inner, ok = resolveProjectVirtualArchive(basePath, rel)
	if !ok || inner == "" {
		return "", "", false
	}
	return archiveAbs, inner, true
}

// resolveVirtualQueryPath resolves a path query parameter (relative or
// absolute) that points inside an archive.
func resolveVirtualQueryPath(projectPath, rawPath string) (archiveAbs, inner string, ok bool) {
	if rawPath == "" {
		return "", "", false
	}
	if filepath.IsAbs(rawPath) {
		return resolveAnyVirtualArchive(rawPath)
	}
	basePath, err := filepath.Abs(projectPath)
	if err != nil {
		return "", "", false
	}
	return resolveProjectVirtualArchive(basePath, path.Clean(rawPath))
}

// readVirtualArchiveFile reads one archive entry into memory, capped at maxBytes.
func readVirtualArchiveFile(archiveAbs, inner string, maxBytes int64) ([]byte, error) {
	stream, err := filex.OpenArchiveEntryByName(archiveAbs, inner)
	if err != nil {
		return nil, err
	}
	defer func() { _ = stream.Close() }()
	if maxBytes > 0 && stream.Size > maxBytes {
		return nil, errVirtualTooLarge
	}
	data, err := io.ReadAll(io.LimitReader(stream, maxBytes+1))
	if err != nil {
		return nil, err
	}
	if maxBytes > 0 && int64(len(data)) > maxBytes {
		return nil, errVirtualTooLarge
	}
	return data, nil
}

// kindNone is the "this path is not there" answer the existence endpoint and
// the attachment validators share. Named because the same three-value contract
// ("file" / "dir" / "none") is produced in more than one place.
const kindNone = "none"

// virtualScope returns the containment root to use for a path that may point
// inside an archive: the project root for a project-relative path, and "" for
// an absolute one ("" means "check against the configured roots instead").
//
// An absolute path was already checked against the configured roots by the
// resolver that produced absPath, and the file manager browses the whole
// machine — so refusing an external archive entry for sitting outside the
// project would break every read-only action on it.
func virtualScope(basePath, raw string) string {
	if filepath.IsAbs(raw) || strings.HasPrefix(raw, "/") {
		return ""
	}
	return basePath
}

// virtualPathKind answers the "file"/"dir"/"none" question for a path that
// lives inside an archive (os.Stat cannot: the archive is a file, so every
// path below it is virtual).
//
// Containment: baseAbs is the project root for a project-relative input, and
// empty for an absolute one — an absolute path was already checked against the
// configured roots by the caller, so it is checked against those roots again
// here rather than being wrongly refused for sitting outside the project.
func virtualPathKind(baseAbs, absPath string) (kind string, ok bool) {
	archiveAbs, inner, isVirtual := splitVirtualArchivePath(absPath)
	if !isVirtual {
		return "", false
	}
	if baseAbs != "" {
		if !isPathUnderBase(archiveAbs, baseAbs) {
			return "", false
		}
	} else if !isPathUnderAnyRoot(archiveAbs) {
		return "", false
	}
	if inner == "" {
		// The archive file itself exists on disk; its stat is the caller's job.
		return "", false
	}
	listing, err := filex.ListArchiveAll(archiveAbs, maxArchiveDirEntries)
	if err != nil {
		return "", false
	}
	want := normalizeVirtualEntryName(inner)
	for _, e := range listing.Entries {
		name := normalizeVirtualEntryName(e.Name)
		if name == want {
			if e.IsDir {
				return entryTypeDir, true
			}
			return entryTypeFile, true
		}
		if strings.HasPrefix(name, want+"/") {
			// No explicit directory entry (common in zips built without one),
			// but files live under it — it is a directory either way.
			return entryTypeDir, true
		}
	}
	return kindNone, true
}

// attachmentKind answers "is this attachment a file or a directory?" for a
// path that may live inside an archive. os.Stat cannot see archive entries
// (the archive is the file), so the archive listing is consulted as a fallback;
// anything else is reported as "none".
//
// scope is the project root for a project-relative path, and "" for an absolute
// one — an absolute path is already checked against the configured roots by
// resolveAttachmentPath, so it must not be refused for sitting outside the
// project.
func attachmentKind(scope, absPath string, info os.FileInfo) string {
	if info != nil {
		if info.IsDir() {
			return entryTypeDir
		}
		return entryTypeFile
	}
	if kind, isVirtual := virtualPathKind(scope, absPath); isVirtual {
		return kind
	}
	return kindNone
}

// infoIfNoErr returns info only when the stat succeeded, so callers can hand
// "what os.Stat said, if anything" to attachmentKind in one expression.
func infoIfNoErr(info os.FileInfo, err error) os.FileInfo {
	if err != nil {
		return nil
	}
	return info
}

// writeArchiveVirtualDirError maps archive-directory errors to responses.
func writeArchiveVirtualDirError(w http.ResponseWriter, r *http.Request, err error) {
	switch {
	case errors.Is(err, errVirtualNotDir):
		writeLocalizedErrorf(w, r, http.StatusBadRequest, "NotADirectory")
	case errors.Is(err, errVirtualEntryMiss), errors.Is(err, filex.ErrArchiveEntryNotFound):
		writeLocalizedError(w, r, model.NotFound(nil, "DirectoryNotFound"))
	default:
		writeArchiveReadError(w, r, err)
	}
}

// writeArchiveVirtualFileResponse answers GetFile for a file inside an archive.
func writeArchiveVirtualFileResponse(w http.ResponseWriter, r *http.Request, m fileResponseMeta) {
	stream, err := filex.OpenArchiveEntryByName(m.virtualArchive, m.virtualInner)
	if err != nil {
		writeArchiveReadError(w, r, err)
		return
	}
	defer func() { _ = stream.Close() }()

	data, err := io.ReadAll(io.LimitReader(stream, maxArchiveTextBytes+1))
	if err != nil {
		writeArchiveReadError(w, r, err)
		return
	}
	truncated := len(data) > maxArchiveTextBytes
	if truncated {
		data = data[:maxArchiveTextBytes]
	}
	forceText := r.URL.Query().Get("forceText") == "1"
	isBinary := filex.HasBinaryContent(data)
	name := path.Base(normalizeVirtualEntryName(m.virtualInner))
	archiveResp := filex.ResponsePath(m.virtualArchive, m.projectPath, m.isExternal)
	respPath := strings.TrimSuffix(archiveResp, "/") + "/" + normalizeVirtualEntryName(m.virtualInner)

	if isBinary && !forceText {
		writeJSON(w, http.StatusOK, FileContent{
			Name:      name,
			Path:      respPath,
			Supported: model.IsSupportedFile(name),
			IsBinary:  true,
			Size:      stream.Size,
		})
		return
	}
	var sanitizeTruncated bool
	if isBinary || !model.IsTextFile(name) {
		data, sanitizeTruncated = filex.SanitizeTextContent(data)
		truncated = truncated || sanitizeTruncated
	} else {
		data = []byte(strings.ToValidUTF8(string(data), "\uFFFD"))
	}
	content := string(data)
	subtype := model.DetectSubtype(name, content)
	var specJSON string
	if subtype == model.SubtypeOpenAPI && isYAMLSpec(name) {
		specJSON = model.ConvertSpecToJSON(content)
	}
	writeJSON(w, http.StatusOK, FileContent{
		Content:   content,
		Name:      name,
		Path:      respPath,
		Supported: model.IsSupportedFile(name),
		Size:      stream.Size,
		Truncated: truncated,
		Subtype:   subtype,
		SpecJSON:  specJSON,
	})
}

// serveVirtualArchiveRaw serves raw bytes (images/media/download) for an entry
// inside an archive.
//
// An explicit download is STREAMED with no size cap, matching the on-disk
// download path (`/api/fs/raw/?download=1`): a 40 MB entry inside a zip must
// download like the same file on disk. Only the inline preview is buffered and
// bounded — it has to be handed to http.ServeContent as one block, and a
// preview has no use for a file that big.
func serveVirtualArchiveRaw(w http.ResponseWriter, r *http.Request, archiveAbs, inner string) {
	stream, err := filex.OpenArchiveEntryByName(archiveAbs, inner)
	if err != nil {
		writeArchiveReadError(w, r, err)
		return
	}
	defer func() { _ = stream.Close() }()
	name := path.Base(normalizeVirtualEntryName(inner))
	ext := strings.ToLower(filepath.Ext(name))
	mime := mimeForLocalFile(ext)
	download := r.URL.Query().Get("download") == "1"
	if download {
		w.Header().Set("Content-Disposition", filex.ContentDispositionAttachment(name))
	}

	if download {
		w.Header().Set("Content-Type", mime)
		if stream.Size >= 0 {
			w.Header().Set("Content-Length", strconv.FormatInt(stream.Size, 10))
		}
		if _, copyErr := io.Copy(w, stream); copyErr != nil {
			slog.Warn("archive entry stream failed", "entry", inner, "err", copyErr)
		}
		return
	}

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
	w.Header().Set("Content-Type", mime)
	http.ServeContent(w, r, filex.SanitizeArchiveName(name), time.Time{}, bytes.NewReader(data))
}
