package handler

import (
	"bytes"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"os"
	"path"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"

	"clawbench/internal/filex"
	"clawbench/internal/model"
	"clawbench/internal/platform"
)

const maxArchiveDirEntries = 20000

// maxArchiveTreeDepth bounds the archive recursion of /api/dir/tree. A
// malicious archive can nest directories arbitrarily deep; the client already
// stops rendering this far down, so recursion stops at the same depth.
const maxArchiveTreeDepth = 20

var (
	errVirtualNotDir    = errors.New("not a directory")
	errVirtualEntryMiss = errors.New("archive entry not found")
	errVirtualTooLarge  = errors.New("archive entry too large")
)

// listArchiveAllForCache is the archive reader used through listArchiveCached.
// Tests swap it to count scans.
var listArchiveAllForCache = filex.ListArchiveAll

type archiveListingKey struct {
	absPath string
	size    int64
	mtime   int64
}

type archiveListingEntry struct {
	key     archiveListingKey
	listing *filex.ArchiveListing
	// seq orders entries by last use; see archiveListingCache.seq.
	seq uint64
}

// archiveListingCache remembers the last listing of each archive (at most max)
// so browsing one directory level after another does not rescan RAR/7z/tar
// streams from the top on every click. Keyed on the absolute path + mtime +
// size: a modified archive is a different key and rescans.
type archiveListingCache struct {
	mu      sync.Mutex
	entries map[string]*archiveListingEntry
	max     int
	// seq is a monotonic counter stamped on every put/get. Eviction compares
	// it rather than a timestamp: time.Now() has ~15ms granularity on Windows,
	// so three puts inside one tick all carried the SAME time and the "stalest
	// entry" pick fell back to Go's randomized map iteration — the eviction
	// test failed there, and in production the victim was arbitrary.
	seq uint64
}

var archiveListings = &archiveListingCache{
	entries: map[string]*archiveListingEntry{},
	max:     8,
}

// get returns the cached listing for archiveAbs when its file fingerprint still
// matches the cached one. A cached file whose fingerprint changed is dropped.
func (c *archiveListingCache) get(archiveAbs string) (*filex.ArchiveListing, bool) {
	key, _, ok := archiveListingFingerprint(archiveAbs)
	if !ok {
		return nil, false
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	entry, ok := c.entries[archiveAbs]
	if !ok {
		return nil, false
	}
	if entry.key != key {
		delete(c.entries, archiveAbs)
		return nil, false
	}
	c.seq++
	entry.seq = c.seq
	return entry.listing, true
}

func archiveListingFingerprint(archiveAbs string) (archiveListingKey, os.FileInfo, bool) {
	info, err := os.Stat(archiveAbs)
	if err != nil || info.IsDir() {
		return archiveListingKey{}, nil, false
	}
	key := archiveListingKey{absPath: archiveAbs, size: info.Size(), mtime: info.ModTime().UnixNano()}
	return key, info, true
}

// put stores listing under archiveAbs. When the cache is full the stalest entry
// (least recently used) is evicted.
func (c *archiveListingCache) put(archiveAbs string, info os.FileInfo, listing *filex.ArchiveListing) {
	if info == nil {
		return
	}
	key := archiveListingKey{absPath: archiveAbs, size: info.Size(), mtime: info.ModTime().UnixNano()}
	c.mu.Lock()
	defer c.mu.Unlock()
	if _, exists := c.entries[archiveAbs]; !exists && len(c.entries) >= c.max {
		var oldest string
		var oldestSeq uint64
		for k, e := range c.entries {
			if oldest == "" || e.seq < oldestSeq {
				oldest, oldestSeq = k, e.seq
			}
		}
		if oldest != "" {
			delete(c.entries, oldest)
		}
	}
	c.seq++
	c.entries[archiveAbs] = &archiveListingEntry{key: key, listing: listing, seq: c.seq}
}

// clear drops every cached listing (used by tests).
func (c *archiveListingCache) clear() {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.entries = map[string]*archiveListingEntry{}
}

// listArchiveCached lists the archive through archiveListings. The cache is
// keyed by path + mtime + size (checked on every call), so a replaced archive is
// re-read. Listings are always fetched with the directory-tree cap.
func listArchiveCached(archiveAbs string) (*filex.ArchiveListing, error) {
	if listing, ok := archiveListings.get(archiveAbs); ok {
		return listing, nil
	}
	_, info, ok := archiveListingFingerprint(archiveAbs)
	if !ok {
		return nil, errArchiveListingMissing(archiveAbs)
	}
	listing, err := listArchiveAllForCache(archiveAbs, maxArchiveDirEntries)
	if err != nil {
		return nil, err
	}
	archiveListings.put(archiveAbs, info, listing)
	return listing, nil
}

func errArchiveListingMissing(archiveAbs string) error {
	_, err := os.Stat(archiveAbs)
	if err == nil {
		err = errors.New("archive path is a directory")
	}
	return err
}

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
	listing, err := listArchiveCached(archiveAbs)
	if err != nil {
		return nil, err
	}
	items, err := archiveChildrenFromEntries(listing.Entries, inner)
	if err != nil {
		return nil, err
	}
	if maxEntries > 0 && len(items) > maxEntries {
		items = items[:maxEntries]
	}
	return items, nil
}

// buildArchiveDirTree builds the bulk "/api/dir/tree" shape from a single
// archive listing. It shares the caller's node budget (and the depth cap) so
// an archive cannot make /api/dir/tree return more nodes than asked for.
func buildArchiveDirTree(archiveAbs, inner string, showHidden bool, budget *int, truncated *bool) []DirTreeNode {
	listing, err := listArchiveCached(archiveAbs)
	if err != nil {
		return nil
	}
	return buildArchiveTreeLevel(listing.Entries, strings.Trim(normalizeVirtualEntryName(inner), "/"), showHidden, budget, truncated, 0)
}

func buildArchiveTreeLevel(entries []filex.ArchiveEntry, inner string, showHidden bool, budget *int, truncated *bool, depth int) []DirTreeNode {
	if depth >= maxArchiveTreeDepth {
		if len(entries) > 0 {
			*truncated = true
		}
		return nil
	}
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
			node.Children = buildArchiveTreeLevel(entries, nextInner, showHidden, budget, truncated, depth+1)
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
// encodingName is the canonical label from ResolveEncoding ("" = detect).
func writeArchiveVirtualFileResponse(w http.ResponseWriter, r *http.Request, m fileResponseMeta, encodingName string) {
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
	}
	// Decode the entry's bytes with the requested/detected encoding. A binary
	// entry forced to text has no charset to guess, so it reads as UTF-8.
	requested := encodingName
	if forceText && requested == "" {
		requested = "UTF-8"
	}
	content, usedEncoding, decErr := filex.DecodeText(data, requested)
	if decErr != nil {
		model.WriteError(w, model.Internal(fmt.Errorf("cannot decode file")))
		return
	}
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
		Encoding:  usedEncoding,
	})
}

// virtualDirParentRel computes the "parent" field of a /api/dir response for a
// project-relative virtual path (the archive itself or a directory inside it).
// The archive root's parent is the archive's containing directory; a nested
// virtual directory's parent is the virtual directory above it (which may be
// the archive path itself). Mirrors projectDirMeta: a top-level entry's parent
// is "". Returns nil only for a path with no parent to offer.
func virtualDirParentRel(cleanRel string) *string {
	if cleanRel == "" || cleanRel == "." || cleanRel == "/" {
		return nil
	}
	parentDir := path.Dir(cleanRel)
	if parentDir == "." {
		empty := ""
		return &empty
	}
	return &parentDir
}

// virtualDirParent computes the "parent" field of a /api/projects response for
// an absolute virtual path. archiveAbs is the archive file that contains the
// path, inner is the archive-relative directory ("" for the archive root).
// For the archive root the parent is the archive's containing directory
// (unless that directory is itself a configured root level, mirroring the
// regular branch); for a nested virtual directory the parent is the virtual
// path one level up (the archive path itself at the first level).
func virtualDirParent(archiveAbs, inner string) *string {
	cleanInner := strings.Trim(normalizeVirtualEntryName(inner), "/")
	if cleanInner != "" {
		p := path.Dir(cleanInner)
		var parent string
		switch p {
		case ".", "":
			parent = filepath.ToSlash(filepath.Clean(archiveAbs))
		default:
			parent = filepath.ToSlash(filepath.Clean(archiveAbs)) + "/" + p
		}
		return &parent
	}
	dir := filepath.ToSlash(filepath.Clean(filepath.Dir(archiveAbs)))
	if platform.IsWindows() && platform.IsUNCShareRoot(filepath.Dir(archiveAbs)) {
		return nil
	}
	for _, root := range model.RootPaths {
		if filepath.Clean(dir) == filepath.Clean(filepath.ToSlash(root)) {
			return nil
		}
	}
	return &dir
}

// serveVirtualArchiveRaw serves raw bytes (images/media/download) for an entry
// inside an archive.
//
// An explicit download is STREAMED with no size cap, matching the on-disk
// download path (`/api/fs/raw/?download=1`): a 40 MB entry inside a zip must
// download like the same file on disk. Only the inline preview is buffered and
// bounded — it has to be handed to http.ServeContent as one block, and a
// preview has no use for a file that big. Inline responses go through the same
// whitelist and safety headers as the legacy archive entry endpoint (see
// archiveRawResponseHeaders).
func serveVirtualArchiveRaw(w http.ResponseWriter, r *http.Request, archiveAbs, inner string) {
	stream, err := filex.OpenArchiveEntryByName(archiveAbs, inner)
	if err != nil {
		writeArchiveReadError(w, r, err)
		return
	}
	defer func() { _ = stream.Close() }()
	name := path.Base(normalizeVirtualEntryName(inner))
	download := r.URL.Query().Get("download") == "1"
	archiveRawResponseHeaders(w, name, download)

	if download {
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
	http.ServeContent(w, r, filex.SanitizeArchiveName(name), time.Time{}, bytes.NewReader(data))
}
