//nolint:goconst // JSON response field names are domain strings, not config constants
package handler

import (
	"encoding/base64"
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
	"syscall"
	"time"
	"unicode/utf8"

	"clawbench/internal/filex"
	"clawbench/internal/gitignore"
	"clawbench/internal/model"
	"clawbench/internal/platform"
)

// ListDir returns the contents of a directory within the current project.
func ListDir(w http.ResponseWriter, r *http.Request) {
	projectPath, ok := requireProject(w, r)
	if !ok {
		return
	}

	relPath := strings.TrimPrefix(r.URL.Query().Get("path"), "/")
	basePath, err := filepath.Abs(projectPath)
	if err != nil {
		slog.Error("failed to resolve project path", slog.String("path", projectPath), slog.String("err", err.Error()))
		model.WriteError(w, model.Internal(err))
		return
	}

	if archiveAbs, inner, isVirtual := resolveProjectVirtualArchive(basePath, relPath); isVirtual {
		items, listErr := listArchiveDirEntries(archiveAbs, inner, maxArchiveDirEntries)
		if listErr != nil {
			writeArchiveVirtualDirError(w, r, listErr)
			return
		}
		cleanRel := path.Clean(strings.TrimPrefix(filepath.ToSlash(relPath), "/"))
		writeJSON(w, http.StatusOK, map[string]interface{}{
			"path":   cleanRel,
			"parent": virtualDirParentRel(cleanRel),
			"items":  items,
		})
		return
	}

	absPath, ok := validateAndResolveReadPath(w, r, basePath, relPath)
	if !ok {
		return
	}

	entries, err := os.ReadDir(absPath)
	if err != nil {
		if isNotDirError(err) {
			writeLocalizedErrorf(w, r, http.StatusBadRequest, "NotADirectory")
		} else if os.IsNotExist(err) {
			writeLocalizedError(w, r, model.NotFound(nil, "DirectoryNotFound"))
		} else {
			model.WriteError(w, model.Internal(fmt.Errorf("cannot read directory")))
		}
		return
	}

	within := func(absPath string) bool { return isPathUnderBase(absPath, basePath) }
	items := buildDirEntries(absPath, entries, within, gitignore.ForDir(absPath))

	relFromBase, parent := projectDirMeta(basePath, absPath)

	writeJSON(w, http.StatusOK, map[string]interface{}{
		"path":   relFromBase,
		"parent": parent,
		"items":  items,
	})
}

// Dir-tree budget for the file manager's "expand all". The client asks for the
// whole subtree in one request; a tree bigger than `max` entries is refused
// (`truncated: true`) instead of streamed, because rendering it would freeze
// the panel. The client passes its own limit and this is only the ceiling.
const (
	defaultDirTreeMax = 3000
	hardDirTreeMax    = 20000
)

// treePrunedDirs mirrors PRUNED_DIRS in web/src/composables/useLazyFileTree.ts.
// The count must match what the client would actually render: node_modules in a
// normal project would otherwise mark every tree as "too large".
var treePrunedDirs = map[string]struct{}{
	"node_modules": {}, ".git": {}, "dist": {}, "coverage": {}, ".clawbench-web": {},
}

func treePrunesName(name string, showHidden bool) bool {
	if _, ok := treePrunedDirs[name]; ok {
		return true
	}
	return !showHidden && strings.HasPrefix(name, ".")
}

// DirTreeNode is one entry of the bulk tree, with its children inlined.
type DirTreeNode struct {
	filex.DirEntry
	Children []DirTreeNode `json:"children,omitempty"`
}

// ServeDirTree returns a directory subtree in a single response.
//
// The file manager uses it for "expand all": it needs the whole tree up front
// to decide whether expanding is affordable, and fetching it directory by
// directory (one /api/dir per folder) both flooded the server and made the
// panel re-render on every level. Symlinked directories are listed but not
// descended into — following them could loop or leave the project root.
func ServeDirTree(w http.ResponseWriter, r *http.Request) {
	projectPath, ok := requireProject(w, r)
	if !ok {
		return
	}
	basePath, err := filepath.Abs(projectPath)
	if err != nil {
		slog.Error("failed to resolve project path", slog.String("path", projectPath), slog.String("err", err.Error()))
		model.WriteError(w, model.Internal(err))
		return
	}

	rawPath := r.URL.Query().Get("path")
	isExternal := filepath.IsAbs(rawPath)

	absPath := ""
	virtualArchive, virtualInner, isVirtual := "", "", false
	if isExternal {
		// Project-external absolute directory: /api/dir only resolves inside the
		// project, so an absolute path is validated against the configured roots
		// the same way /api/projects (and the lazy tree's per-level fetch) does.
		// Without this branch the path was trimmed to a project-relative one and
		// the tree loaded fine in list mode but failed in tree mode.
		resolved, ok := resolveTreeTarget(w, r, projectPath)
		if !ok {
			return
		}
		absPath = resolved
		virtualArchive, virtualInner, isVirtual = resolveAnyVirtualArchive(absPath)
	} else {
		relPath := strings.TrimPrefix(rawPath, "/")
		virtualArchive, virtualInner, isVirtual = resolveProjectVirtualArchive(basePath, relPath)
		if !isVirtual {
			var ok bool
			absPath, ok = validateAndResolveReadPath(w, r, basePath, relPath)
			if !ok {
				return
			}
		}
	}
	if !isVirtual {
		if info, statErr := os.Stat(absPath); statErr != nil || !info.IsDir() {
			writeLocalizedErrorf(w, r, http.StatusBadRequest, "NotADirectory")
			return
		}
	}

	maxEntries := defaultDirTreeMax
	if raw := r.URL.Query().Get("max"); raw != "" {
		if n, convErr := strconv.Atoi(raw); convErr == nil && n > 0 {
			maxEntries = min(n, hardDirTreeMax)
		}
	}
	showHidden := r.URL.Query().Get("hidden") == "1"

	budget := maxEntries
	truncated := false
	var items []DirTreeNode
	if isVirtual {
		items = buildArchiveDirTree(virtualArchive, virtualInner, showHidden, &budget, &truncated)
	} else {
		within := func(abs string) bool { return isPathUnderBase(abs, basePath) }
		items = buildDirTree(absPath, within, showHidden, &budget, &truncated)
	}

	writeJSON(w, http.StatusOK, map[string]interface{}{
		"items":     items,
		"count":     maxEntries - budget,
		"truncated": truncated,
	})
}

// buildDirTree walks one directory level and recurses into real directories,
// stopping as soon as the shared budget runs out.
func buildDirTree(absDir string, within func(string) bool, showHidden bool, budget *int, truncated *bool) []DirTreeNode {
	if archiveAbs, inner, isVirtual := splitVirtualArchivePath(absDir); isVirtual {
		return buildArchiveDirTree(archiveAbs, inner, showHidden, budget, truncated)
	}
	entries, err := os.ReadDir(absDir)
	if err != nil {
		// Best effort, same as /api/file/list-tree: one unreadable folder must
		// not sink the whole tree.
		return nil
	}
	items := buildDirEntries(absDir, entries, within, gitignore.ForDir(absDir))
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
		// Symlinked directories are shown but not descended into.
		if item.Type == "dir" && !item.Symlink {
			node.Children = buildDirTree(filepath.Join(absDir, item.Name), within, showHidden, budget, truncated)
		}
		out = append(out, node)
		if *truncated {
			return out
		}
	}
	return out
}

// projectDirMeta 把绝对目录换算成“相对项目根的路径 + 上一级”。
//
// 抽出来是为了让文件管理器（ListDir）和托管应用的 file.list 给出同一套
// path/parent；两边各写一遍，迟早会在“根目录的 parent 是空串还是 nil”这种
// 细节上分叉。
func projectDirMeta(basePath, absPath string) (string, *string) {
	rel, _ := filepath.Rel(basePath, absPath)
	rel = filepath.ToSlash(rel)
	var parent *string
	if rel != "." {
		parentDir := path.Dir(rel)
		if parentDir != "." {
			parent = &parentDir
		} else {
			empty := ""
			parent = &empty
		}
	}
	return rel, parent
}

// FileTreeEntry is a single file in a directory-tree listing, with a path
// relative to the queried directory (for tree reconstruction on download).
type FileTreeEntry struct {
	Rel  string `json:"rel"`
	Size int64  `json:"size"`
}

// FileTreeDirEntry is a directory seen while walking the tree. The file
// manager's tree view needs these to show branches that contain only empty
// sub-directories; the `files` array alone cannot represent them.
type FileTreeDirEntry struct {
	Rel string `json:"rel"`
}

// ServeListTree handles GET /api/file/list-tree?path=<rel>
// Recursively lists every file under the queried directory (relative to the
// current project). Each file's `rel` is its path relative to the queried
// directory so the client can reconstruct the exact tree on download.
//
// An ABSOLUTE path is project-external (the file manager browses those, and an
// escaping symlink is entered through its resolved target) and is validated
// against the configured roots instead of being joined to the project —
// ValidatePath joins, which silently turned "/tmp/x" into "<project>/tmp/x".
func ServeListTree(w http.ResponseWriter, r *http.Request) {
	projectPath, ok := requireProject(w, r)
	if !ok {
		return
	}
	absPath, ok := resolveTreeTarget(w, r, projectPath)
	if !ok {
		return
	}

	// If the queried path is itself a file, return just that file.
	if info, statErr := os.Stat(absPath); statErr == nil && !info.IsDir() {
		writeJSON(w, http.StatusOK, map[string]interface{}{
			"files": []FileTreeEntry{{Rel: filepath.Base(absPath), Size: info.Size()}},
			"dirs":  []FileTreeDirEntry{},
		})
		return
	}

	// A tree listing is best-effort: one unreadable sub-directory or a broken
	// symlink somewhere deep in the tree must not nuke the whole request with a
	// 500 (the "choose a file" browse view walks the entire project, which
	// routinely contains .git, node_modules and platform-specific entries).
	// Skip the offending entry and keep the rest of the tree.
	files, dirs, err := walkTree(absPath)
	if err != nil {
		if os.IsNotExist(err) {
			writeLocalizedError(w, r, model.NotFound(nil, "DirectoryNotFound"))
			return
		}
		writeLocalizedError(w, r, model.Internal(err))
		return
	}

	sort.Slice(files, func(i, j int) bool {
		return files[i].Rel < files[j].Rel
	})
	sort.Slice(dirs, func(i, j int) bool {
		return dirs[i].Rel < dirs[j].Rel
	})

	writeJSON(w, http.StatusOK, map[string]interface{}{"files": files, "dirs": dirs})
}

// resolveTreeTarget turns the request's path parameter into an absolute path,
// rejecting volume roots and anything outside the configured roots.
func resolveTreeTarget(w http.ResponseWriter, r *http.Request, projectPath string) (string, bool) {
	rawPath := r.URL.Query().Get("path")
	basePath, err := filepath.Abs(projectPath)
	if err != nil {
		slog.Error("failed to resolve project path", slog.String("path", projectPath), slog.String("err", err.Error()))
		model.WriteError(w, model.Internal(err))
		return "", false
	}

	if !filepath.IsAbs(rawPath) {
		relPath := strings.TrimPrefix(rawPath, "/")
		return validateAndResolvePath(w, r, basePath, relPath)
	}

	absPath, err := filepath.Abs(rawPath)
	// A bare volume root ("/", "C:\\") is never a useful tree target: even
	// when the operator widened the roots to "/", walking it recursively
	// would scan the entire filesystem and hang the request for minutes.
	// Reject it as out of scope rather than starting that walk.
	if err != nil || isVolumeRoot(absPath) || !isPathUnderAnyRoot(absPath) {
		writeLocalizedError(w, r, model.Forbidden(nil, "AccessDenied"))
		return "", false
	}
	return absPath, true
}

// walkTree collects every file and directory under absPath, skipping entries it
// cannot read or express relative to the root.
func walkTree(absPath string) ([]FileTreeEntry, []FileTreeDirEntry, error) {
	var files []FileTreeEntry
	dirs := []FileTreeDirEntry{}
	err := filepath.Walk(absPath, func(fullPath string, info os.FileInfo, walkErr error) error {
		if walkErr != nil {
			if os.IsNotExist(walkErr) {
				// The root itself disappeared between the Stat above and here.
				return walkErr
			}
			return nil // skip this one entry, continue the walk
		}
		if info.IsDir() {
			// The queried root is the tree's origin, not a child node.
			if fullPath == absPath {
				return nil
			}
			if rel, relErr := filepath.Rel(absPath, fullPath); relErr == nil {
				dirs = append(dirs, FileTreeDirEntry{Rel: filepath.ToSlash(rel)})
			}
			return nil
		}
		rel, relErr := filepath.Rel(absPath, fullPath)
		if relErr != nil {
			//nolint:nilerr // best-effort walk: an entry we cannot express relative to the root is skipped on purpose; aborting here would 500 the whole tree.
			return nil
		}
		files = append(files, FileTreeEntry{Rel: filepath.ToSlash(rel), Size: info.Size()})
		return nil
	})
	return files, dirs, err
}

// isVolumeRoot reports whether absPath is a filesystem volume root. Walking a
// volume root would recursively scan the entire disk (or an entire network
// share) — never a legitimate directory-tree listing target.
//
// It covers:
//   - POSIX "/" (clean == separator)
//   - Windows drive roots "C:\" and "C:" (volume + optional separator)
//   - UNC share roots "\\server\share" (the whole string IS the volume name)
//   - the relative "." sentinel, which would otherwise walk the CWD
func isVolumeRoot(absPath string) bool {
	// A bare drive letter ("C:") is drive-relative, and filepath.Clean rewrites
	// it to "C:." on Windows — which would look like a path *inside* the drive
	// and slip past the check below. Catch the raw volume form before cleaning.
	if vol := filepath.VolumeName(absPath); vol != "" && absPath == vol {
		return true
	}
	clean := filepath.Clean(absPath)
	if clean == string(filepath.Separator) || clean == "." {
		return true
	}
	vol := filepath.VolumeName(clean)
	if vol == "" {
		return false
	}
	// Everything after the volume is either empty, a bare separator, or the
	// UNC prefix itself — no path components below the volume.
	rest := strings.TrimPrefix(clean, vol)
	return rest == "" || rest == string(filepath.Separator) || rest == string(filepath.Separator)+string(filepath.Separator)
}

// resolveFilePath determines the absolute path and whether it's external to the
// project. Supports absolute paths via ?target= query param and project-relative
// paths via URL path.
func resolveFilePath(w http.ResponseWriter, r *http.Request, projectPath string) (absPath string, isExternal bool, ok bool) {
	if queryPath := r.URL.Query().Get("target"); queryPath != "" {
		// Accept paths starting with / (POSIX-style absolute from frontend)
		// or platform-native absolute paths (e.g. C:\ on Windows).
		if !strings.HasPrefix(queryPath, "/") && !filepath.IsAbs(queryPath) {
			writeLocalizedErrorf(w, r, http.StatusBadRequest, "InvalidFilePath")
			return "", false, false
		}
		var err error
		absPath, err = filepath.Abs(queryPath)
		if err != nil {
			writeLocalizedErrorf(w, r, http.StatusBadRequest, "InvalidFilePath")
			return "", false, false
		}
		if !isPathUnderAnyRoot(absPath) {
			writeLocalizedError(w, r, model.Forbidden(nil, "AccessDenied"))
			return "", false, false
		}
		return absPath, true, true
	}

	// Project-relative path from URL path
	filepathStr := r.URL.Path
	if !strings.HasPrefix(filepathStr, "/api/fs/file/") {
		http.NotFound(w, r)
		return "", false, false
	}
	filepathStr = filepathStr[len("/api/fs/file/"):]
	// Strip leading slashes to handle double-slash URLs (/api/fs/file//path)
	// caused by encodeURIComponent("/path") which encodes as %2Fpath.
	// Go's ServeMux decodes %2F back to /, producing double slashes.
	filepathStr = strings.TrimLeft(filepathStr, "/")
	filepathStr = path.Clean(filepathStr)

	if filepathStr == ".." || path.IsAbs(filepathStr) {
		writeLocalizedErrorf(w, r, http.StatusBadRequest, "InvalidFilePath")
		return "", false, false
	}

	basePath, _ := filepath.Abs(projectPath)
	absPath, ok = validateAndResolveReadPath(w, r, basePath, filepathStr)
	return absPath, false, ok
}

// GetFile returns the content of a single file.
//
// Supports an optional line window (?lineStart=&lineEnd=, 1-based inclusive)
// for the quick-preview pane: only those lines are returned, along with the
// file's total line count. Without the params the whole file is returned, so
// existing callers are unaffected.
//
// The whole-file response is capped at maxGetFileBytes; a line-window request is
// not, because it streams lines and never holds the file in memory. That is what
// lets the preview pane open a file far larger than the whole-file ceiling.
func GetFile(w http.ResponseWriter, r *http.Request) {
	// The optional line window (?lineStart/?lineEnd, quick-preview pane).
	//
	// Parsed (and rejected) BEFORE the size/binary early-returns below so an
	// invalid range is a 400 for every file, as the OpenAPI spec promises.
	// Parsing it after meant a binary file answered 200 isBinary:true for
	// `?lineStart=0`, which silently contradicts the documented contract.
	winStart, winEnd, hasWindow, winErr := parseLineWindow(r)
	if hasWindow && winErr != nil {
		writeLocalizedErrorf(w, r, http.StatusBadRequest, "InvalidLineRange")
		return
	}

	// The optional text encoding (?encoding=auto|utf-8|gbk|...). Validated up
	// front for the same reason as the line range: an unknown label is a 400
	// for every file, never a silent fallback. "" / "auto" mean "detect".
	encodingName, encodingOK := filex.ResolveEncoding(r.URL.Query().Get("encoding"))
	if !encodingOK {
		writeLocalizedErrorf(w, r, http.StatusBadRequest, "InvalidEncoding")
		return
	}

	// A line window is streamed line by line and never holds the file in
	// memory, so the whole-file size ceiling must not apply to it — that was
	// what made the preview pane refuse large files it could perfectly well
	// read a window from. The window has its own byte/line ceilings
	// (maxWindowBytes / maxWindowLines). The target is still resolved and
	// validated (existence, not-a-directory, path scope) either way.
	m, ok := resolveGetFileTarget(w, r, !hasWindow)
	if !ok {
		return
	}

	if m.virtualArchive != "" {
		writeArchiveVirtualFileResponse(w, r, m, encodingName)
		return
	}

	isText := model.IsTextFile(m.info.Name())
	forceText := r.URL.Query().Get("forceText") == "1"

	// For non-text files, check if the content is actually binary (via null-byte
	// sniffing). If binary, return isBinary=true without the content — the
	// frontend shows a placeholder with "Open as text" button.
	// Use ?forceText=1 to override: returns sanitized content (truncated +
	// non-printable chars replaced) safe for DOM rendering.
	if !isText && !forceText {
		isBinary, sniffErr := sniffBinaryContent(m.absPath)
		if sniffErr != nil {
			model.WriteError(w, model.Internal(fmt.Errorf("cannot open file")))
			return
		}
		if isBinary {
			writeBinaryFileResponse(w, m)
			return
		}
	}

	// Subtype detection (OpenAPI → ReDoc) needs the whole document, and so does
	// sanitization. Both are skipped on the window path, which only ever serves
	// the plain-text preview pane.
	//
	// A non-text extension that sniffed as text (LICENSE, an extensionless
	// script) is line-windowable too: the window path splits on line boundaries
	// and does not need the whole-file sanitize to answer it, while reading the
	// whole file just to ignore the window would defeat the pane's reason for
	// existing on a large file. forceText still ignores the window (its whole
	// point is the sanitized whole-document response).
	if hasWindow && !forceText {
		writeLineWindowResponse(w, m, winStart, winEnd, encodingName)
		return
	}

	writeWholeFileResponse(w, m, isText, forceText, encodingName)
}

// resolveGetFileTarget resolves and validates the file a GetFile request refers
// to. On failure it has already written the error response, so the caller only
// checks ok.
//
// enforceSizeLimit is false for line-window requests: those are streamed line by
// line, so the whole-file ceiling (maxGetFileBytes) does not bound what they
// cost. Existence, not-a-directory and path-scope checks always run.
func resolveGetFileTarget(w http.ResponseWriter, r *http.Request, enforceSizeLimit bool) (fileResponseMeta, bool) {
	projectPath, ok := requireProject(w, r)
	if !ok {
		return fileResponseMeta{}, false
	}

	if archiveAbs, inner, isExternal, isVirtual := virtualGetFilePath(r, projectPath); isVirtual {
		return fileResponseMeta{
			projectPath:    projectPath,
			isExternal:     isExternal,
			virtualArchive: archiveAbs,
			virtualInner:   inner,
		}, true
	}

	absPath, isExternal, ok := resolveFilePath(w, r, projectPath)
	if !ok {
		return fileResponseMeta{}, false
	}

	info, err := os.Stat(absPath)
	if err != nil {
		handleStatError(w, r, absPath, err)
		return fileResponseMeta{}, false
	}
	if info.IsDir() {
		writeLocalizedErrorf(w, r, http.StatusBadRequest, "NotAFile")
		return fileResponseMeta{}, false
	}
	if enforceSizeLimit && info.Size() > maxGetFileBytes {
		writeLocalizedErrorf(w, r, http.StatusBadRequest, "FileTooLarge")
		return fileResponseMeta{}, false
	}

	return fileResponseMeta{absPath: absPath, projectPath: projectPath, isExternal: isExternal, info: info}, true
}

// writeWholeFileResponse reads the file in full and answers with its content,
// sanitizing non-text files (forceText, or a non-text extension that sniffed as
// text), decoding the bytes to UTF-8 text, and converting an OpenAPI YAML spec
// to JSON for ReDoc.
//
// encodingName is the canonical label from ResolveEncoding ("" = detect).
func writeWholeFileResponse(w http.ResponseWriter, m fileResponseMeta, isText, forceText bool, encodingName string) {
	content, err := os.ReadFile(m.absPath)
	if err != nil {
		model.WriteError(w, model.Internal(fmt.Errorf("cannot read file")))
		return
	}

	// A binary forced to text has no meaningful charset to guess — decoding it
	// as GB18030 would turn arbitrary bytes into plausible-looking Chinese, so
	// that path only honors an explicit choice and otherwise reads as UTF-8
	// (invalid bytes become U+FFFD).
	requested := encodingName
	if forceText && requested == "" {
		requested = "UTF-8"
	}

	// Sanitize content for non-text files when forceText is used, or when the
	// file passed binary sniffing (non-text ext but actually text). Sanitize
	// runs on RAW bytes (binary printable-filter); for a sniffed-text file the
	// byte-level truncation would cut a GBK character in half, so truncation
	// happens on the DECODED text instead.
	var truncated bool
	if !isText && (forceText || hasBinaryContent(content)) {
		content, truncated = sanitizeTextContent(content)
	}

	text, usedEncoding, decErr := filex.DecodeText(content, requested)
	if decErr != nil {
		model.WriteError(w, model.Internal(fmt.Errorf("cannot decode file")))
		return
	}
	if !isText && !forceText && !hasBinaryContent(content) {
		if len(text) > filex.MaxForceTextSize {
			text = truncateTextBytes(text, filex.MaxForceTextSize)
			truncated = true
		}
	}

	subtype := model.DetectSubtype(m.info.Name(), text)
	var specJSON string
	if subtype == model.SubtypeOpenAPI && isYAMLSpec(m.info.Name()) {
		specJSON = model.ConvertSpecToJSON(text)
	}

	respPath := responsePath(m.absPath, m.projectPath, m.isExternal)
	linkTarget, isSymlink := resolveLinkTarget(m.absPath, m.projectPath, m.isExternal)

	writeJSON(w, http.StatusOK, FileContent{
		Content:    text,
		Name:       m.info.Name(),
		Path:       respPath,
		Supported:  model.IsSupportedFile(m.info.Name()),
		Size:       m.info.Size(),
		Truncated:  truncated,
		Subtype:    subtype,
		SpecJSON:   specJSON,
		LinkTarget: linkTarget,
		IsSymlink:  isSymlink,
		Encoding:   usedEncoding,
	})
}

// truncateTextBytes cuts decoded UTF-8 text to at most maxBytes bytes without
// splitting a character (the decoded equivalent of TruncateAtUTF8Boundary).
func truncateTextBytes(text string, maxBytes int) string {
	if len(text) <= maxBytes {
		return text
	}
	cut := maxBytes
	for cut > 0 && !utf8.RuneStart(text[cut]) {
		cut--
	}
	return text[:cut]
}

// isYAMLSpec reports whether name is a YAML document, which is the only OpenAPI
// flavor that needs converting to JSON for ReDoc.
func isYAMLSpec(name string) bool {
	lower := strings.ToLower(name)
	return strings.HasSuffix(lower, ".yaml") || strings.HasSuffix(lower, ".yml")
}

// fileResponseMeta carries the resolved path and stat info shared by GetFile's
// response branches, so each branch does not re-derive the response path.
type fileResponseMeta struct {
	absPath        string
	projectPath    string
	isExternal     bool
	info           os.FileInfo
	virtualArchive string
	virtualInner   string
}

// writeBinaryFileResponse answers a binary file: metadata plus isBinary=true and
// no content, which the frontend renders as an "Open as text" placeholder.
func writeBinaryFileResponse(w http.ResponseWriter, m fileResponseMeta) {
	respPath := responsePath(m.absPath, m.projectPath, m.isExternal)
	linkTarget, isSymlink := resolveLinkTarget(m.absPath, m.projectPath, m.isExternal)
	writeJSON(w, http.StatusOK, FileContent{
		Content:    "",
		Name:       m.info.Name(),
		Path:       respPath,
		Supported:  false,
		IsBinary:   true,
		Size:       m.info.Size(),
		LinkTarget: linkTarget,
		IsSymlink:  isSymlink,
	})
}

// writeLineWindowResponse answers a line-window request for the quick-preview
// pane, streaming only the requested lines instead of the whole file.
func writeLineWindowResponse(w http.ResponseWriter, m fileResponseMeta, winStart, winEnd int, encodingName string) {
	win, readErr := readFileLineWindow(m.absPath, winStart, winEnd, encodingName)
	if readErr != nil {
		model.WriteError(w, model.Internal(fmt.Errorf("cannot read file")))
		return
	}
	respPath := responsePath(m.absPath, m.projectPath, m.isExternal)
	linkTarget, isSymlink := resolveLinkTarget(m.absPath, m.projectPath, m.isExternal)
	// Only the opening window can identify a subtype: the spec version key sits
	// at the top of the document, and extension-based subtypes are already known
	// to the frontend. This also keeps scroll-driven growth windows (which start
	// mid-file) from paying for a YAML/JSON sniff on every request.
	//
	// The preview card classifies a `.yaml`/`.json` target from it: an OpenAPI
	// spec must render as docs, not as a code slice.
	subtype := ""
	if win.Start <= 1 {
		subtype = model.DetectSubtypeWindow(m.info.Name(), win.Text)
	}
	writeJSON(w, http.StatusOK, FileContent{
		Content:         win.Text,
		Name:            m.info.Name(),
		Path:            respPath,
		Supported:       model.IsSupportedFile(m.info.Name()),
		Size:            m.info.Size(),
		Truncated:       win.Truncated,
		Subtype:         subtype,
		LinkTarget:      linkTarget,
		IsSymlink:       isSymlink,
		TotalLines:      win.TotalLines,
		WindowStart:     win.Start,
		WindowEnd:       win.End,
		WindowTruncated: win.Truncated,
		Encoding:        win.Encoding,
	})
}

// handleStatError writes an appropriate error response for os.Stat failures,
// including broken symlink detection.
func handleStatError(w http.ResponseWriter, r *http.Request, absPath string, err error) {
	if !os.IsNotExist(err) {
		slog.Warn("file access error", "path", absPath, "err", err)
		model.WriteError(w, model.Internal(fmt.Errorf("cannot access file")))
		return
	}
	// os.Stat fails on dangling symlinks. Check with Lstat —
	// if it's a symlink, include the target in the error message
	// so the user knows the link is broken (not just "file not found").
	linfo, lerr := os.Lstat(absPath)
	if lerr == nil && linfo.Mode()&os.ModeSymlink != 0 {
		target, _ := os.Readlink(absPath)
		slog.Warn("broken symlink", "path", absPath, "target", target)
		writeLocalizedErrorf(w, r, http.StatusNotFound, "BrokenSymlink", map[string]any{"Target": target})
		return
	}
	slog.Warn("file not found", "path", absPath)
	writeLocalizedError(w, r, model.NotFound(nil, "FileNotFoundShort"))
}

// rawFilePrefix is the URL-path prefix of the current raw-file endpoint.
const rawFilePrefix = "/api/fs/raw/"

// legacyLocalFilePrefix is the pre-rename raw-file endpoint, restored as a
// backward-compatibility alias for installed clients that cannot be updated.
//
// Why the alias exists: the rename to /api/fs/raw/ (see file_routes_rename_test.go)
// was a hard cutover — the old route was dropped and 404s. But the URL is built in
// NATIVE client code, not in the web frontend:
//
//	android/.../MainActivity.java  downloadFile()      -> "/api/local-file/…"
//	desktop/src/main/download.ts   resolveLocalFileUrl -> "/api/local-file/…"
//
// A frontend update cannot reach that code: the Android WebView loads the latest
// JS from the server, so the UI looks current while the native download bridge
// still emits the deleted URL. Those builds also cannot self-recover through the
// in-app updater (their embedded APK predates the fix), so a file-manager
// download simply 404s forever. The alias keeps them working until they are gone.
//
// Scope is deliberately minimal — one endpoint, matching what those clients
// actually call. The alias accepts the legacy `?path=` parameter name ONLY under
// this prefix (see resolveLocalFilePath), so the current /api/fs/raw/ endpoint
// keeps the renamed `?target=` shape and does not regain the Crawlab LFI
// fingerprint (`GET /api/file?path=…`) that motivated the rename.
//
// Deprecated: remove once no pre-rename Android/desktop client remains in use.
const legacyLocalFilePrefix = "/api/local-file/"

// resolveLocalFilePath determines the absolute path for ServeLocalFile.
// Supports absolute paths via ?target= query param and project-relative paths via URL path.
//
// The deprecated /api/local-file/ alias (legacyLocalFilePrefix) is also served
// here, with two compatibility accommodations — both gated on the request path so
// the current endpoint is unaffected:
//   - the absolute-path query param may be spelled `?path=` (the pre-rename name);
//   - the URL-path form is matched against the legacy prefix instead.
func resolveLocalFilePath(w http.ResponseWriter, r *http.Request, projectPath string) (string, bool) {
	// A request is "legacy" purely by its URL prefix. Everything below — the
	// param-name fallback and the prefix used for the URL-path form — keys off
	// this one flag, so the two accommodations cannot drift apart.
	legacy := strings.HasPrefix(r.URL.Path, legacyLocalFilePrefix)

	// Absolute path via query param. `?target=` is the current name; `?path=` is
	// the pre-rename name, honored only on the deprecated prefix. Accepting it on
	// /api/fs/raw/ too would undo the rename's whole point.
	queryPath := r.URL.Query().Get("target")
	if queryPath == "" && legacy {
		queryPath = r.URL.Query().Get("path")
	}
	if queryPath != "" {
		// Absolute path — serves files outside the project directory
		if !strings.HasPrefix(queryPath, "/") && !filepath.IsAbs(queryPath) {
			writeLocalizedErrorf(w, r, http.StatusBadRequest, "InvalidPath")
			return "", false
		}
		absPath, err := filepath.Abs(queryPath)
		if err != nil {
			writeLocalizedErrorf(w, r, http.StatusBadRequest, "InvalidPath")
			return "", false
		}
		if !isPathUnderAnyRoot(absPath) {
			writeLocalizedError(w, r, model.Forbidden(nil, "AccessDenied"))
			return "", false
		}
		return absPath, true
	}

	// Project-relative path from URL path
	prefix := rawFilePrefix
	if legacy {
		prefix = legacyLocalFilePrefix
	}
	filepathStr := r.URL.Path
	if !strings.HasPrefix(filepathStr, prefix) {
		http.NotFound(w, r)
		return "", false
	}
	filepathStr = filepathStr[len(prefix):]
	// Strip leading slashes to handle double-slash URLs (/api/fs/raw//path)
	// caused by encodeURIComponent("/path") which encodes as %2Fpath.
	filepathStr = strings.TrimLeft(filepathStr, "/")
	filepathStr = path.Clean(filepathStr)

	if filepathStr == ".." || path.IsAbs(filepathStr) {
		writeLocalizedErrorf(w, r, http.StatusBadRequest, "InvalidPath")
		return "", false
	}

	basePath, _ := filepath.Abs(projectPath)
	return validateAndResolveReadPath(w, r, basePath, filepathStr)
}

// ServeLocalFile serves a file directly (for images, PDFs, etc.).
// Supports project-relative paths via URL path and absolute paths via ?target=
// query param (for files outside the project directory).
func ServeLocalFile(w http.ResponseWriter, r *http.Request) {
	projectPath, ok := requireProject(w, r)
	if !ok {
		return
	}

	if archiveAbs, inner, isVirtual := virtualRawFilePath(r, projectPath); isVirtual {
		serveVirtualArchiveRaw(w, r, archiveAbs, inner)
		return
	}

	absPath, ok := resolveLocalFilePath(w, r, projectPath)
	if !ok {
		return
	}

	info, err := os.Stat(absPath)
	if err != nil {
		writeLocalizedError(w, r, model.NotFound(nil, "FileNotFoundShort"))
		return
	}
	if info.IsDir() {
		writeLocalizedErrorf(w, r, http.StatusBadRequest, "NotADirectory")
		return
	}

	ext := strings.ToLower(filepath.Ext(absPath))
	// This is the AUTHENTICATED endpoint, so the web-asset additions (text/html
	// and friends) apply. The public share endpoint deliberately does not get
	// them — see webAssetMimeTypes.
	mime := mimeForLocalFile(ext)

	// If ?download=1 is present, force download with Content-Disposition header.
	// Use http.ServeContent instead of http.ServeFile to avoid a 301 redirect
	// for files named "index.html" — http.ServeFile treats "index.html" as a
	// directory index and redirects to "./", which changes the URL path to
	// point at the parent directory, triggering a NotADirectory error.
	if r.URL.Query().Get("download") == "1" {
		fileName := filepath.Base(absPath)
		w.Header().Set("Content-Disposition", filex.ContentDispositionAttachment(fileName))
		w.Header().Set("Content-Type", mime)
		f, openErr := os.Open(absPath)
		if openErr != nil {
			model.WriteError(w, model.Internal(fmt.Errorf("cannot open file")))
			return
		}
		defer func() { _ = f.Close() }()
		http.ServeContent(w, r, filex.SanitizeArchiveName(fileName), info.ModTime(), f)
		return
	}

	// Use http.ServeContent rather than http.ServeFile: ServeFile treats a file
	// named "index.html" as a directory index and answers 301 to "./". That
	// breaks the HTML file preview, whose iframe points straight at
	// .../index.html — the redirect rewrites the URL to the parent directory and
	// the preview ends up loading a directory listing error instead of the
	// document. ServeContent has no such special case. (The ?download=1 branch
	// below already worked around this for the same reason.)
	w.Header().Set("Content-Type", mime)
	f, err := os.Open(absPath)
	if err != nil {
		model.WriteError(w, model.Internal(fmt.Errorf("cannot open file")))
		return
	}
	defer func() { _ = f.Close() }()
	http.ServeContent(w, r, info.Name(), info.ModTime(), f)
}

// ServeProjects handles GET (list directory) and POST (create directory) for projects.
func ServeProjects(w http.ResponseWriter, r *http.Request) { //nolint:gocyclo // multi-method file/directory handler
	switch r.Method {
	case http.MethodPost:
		serveProjectsCreate(w, r)
		return
	case http.MethodGet:
		// continue below
	default:
		writeLocalizedErrorf(w, r, http.StatusMethodNotAllowed, "MethodNotAllowed")
		return
	}

	rawPath := r.URL.Query().Get("path")

	// Root-level browsing: when path is empty, show root entries
	if rawPath == "" || rawPath == "/" {
		if platform.IsWindows() && len(model.RootPaths) > 1 {
			// Windows: return synthetic drive entries
			items := make([]DirEntry, 0, len(model.RootPaths))
			for _, drive := range model.RootPaths {
				items = append(items, DirEntry{Name: drive, Type: "dir"})
			}
			writeJSON(w, http.StatusOK, map[string]interface{}{
				"path":   "",
				"parent": nil,
				"items":  items,
			})
			return
		}
		// Unix or single-drive Windows: list the first root directory
		if len(model.RootPaths) > 0 {
			rawPath = model.RootPaths[0]
		}
	}

	var absPath string
	if filepath.IsAbs(rawPath) {
		absPath = rawPath
	} else if len(model.RootPaths) > 0 {
		absPath, _ = filepath.Abs(filepath.Join(model.RootPaths[0], rawPath))
	}

	if absPath == "" {
		writeLocalizedErrorf(w, r, http.StatusBadRequest, "InvalidPath")
		return
	}

	if archiveAbs, inner, isVirtual := resolveAnyVirtualArchive(absPath); isVirtual {
		items, listErr := listArchiveDirEntries(archiveAbs, inner, maxArchiveDirEntries)
		if listErr != nil {
			writeArchiveVirtualDirError(w, r, listErr)
			return
		}
		writeJSON(w, http.StatusOK, map[string]interface{}{
			"path":   filepath.ToSlash(absPath),
			"parent": virtualDirParent(archiveAbs, inner),
			"items":  items,
		})
		return
	}

	if !isPathUnderAnyRoot(absPath) {
		writeLocalizedError(w, r, model.Forbidden(nil, "AccessDenied"))
		return
	}

	entries, err := os.ReadDir(absPath)
	if err != nil {
		if isNotDirError(err) {
			writeLocalizedErrorf(w, r, http.StatusBadRequest, "NotADirectory")
		} else if os.IsNotExist(err) {
			writeLocalizedError(w, r, model.NotFound(nil, "DirectoryNotFound"))
		} else {
			model.WriteError(w, model.Internal(fmt.Errorf("cannot read directory")))
		}
		return
	}

	items := buildDirEntries(absPath, entries, isPathUnderAnyRoot, gitignore.ForDir(absPath))

	// Compute parent — stop at root level (no parent above root/drives).
	// A UNC share root counts as root level even when it is not in RootPaths
	// (the share list is a cached snapshot, and a share can be typed in). The
	// share is the volume boundary: filepath.Dir would otherwise return the
	// share itself, and the client would offer a parent it is already at.
	var parent *string
	isAtRoot := platform.IsWindows() && platform.IsUNCShareRoot(absPath)
	for _, root := range model.RootPaths {
		cleanRoot := filepath.Clean(root)
		if filepath.Clean(absPath) == cleanRoot {
			isAtRoot = true
			break
		}
	}
	if !isAtRoot {
		p := filepath.ToSlash(filepath.Dir(absPath))
		parent = &p
	}

	writeJSON(w, http.StatusOK, map[string]interface{}{
		"path":   filepath.ToSlash(absPath),
		"parent": parent,
		"items":  items,
	})
}

// containsGlobChars returns true if the path contains characters that are
// invalid in filesystem paths (glob wildcards, angle brackets, double-star).
// These characters indicate the string is a glob pattern or template variable,
// not a real file path.
func containsGlobChars(path string) bool {
	return strings.ContainsAny(path, "*?[]<>") || strings.Contains(path, "**")
}

// ServeFileBatchExists handles POST /api/file/batch-exists
// Body:   { "paths": ["src/main.go", "lib/", "**/*.class"] }
// Response: { "results": { "src/main.go": "file", "lib": "dir", "**/*.class": "none" } }
// Each path is checked against the project directory. Paths containing glob
// characters are short-circuited to "none" without touching the filesystem.
func ServeFileBatchExists(w http.ResponseWriter, r *http.Request) {
	if !requireMethod(w, r, http.MethodPost) {
		return
	}

	var req struct {
		Paths []string `json:"paths"`
	}
	if !decodeJSON(w, r, &req) {
		return
	}
	if len(req.Paths) == 0 {
		writeLocalizedErrorf(w, r, http.StatusBadRequest, "MissingPath")
		return
	}
	if len(req.Paths) > 100 {
		writeLocalizedErrorf(w, r, http.StatusBadRequest, "TooManyPaths")
		return
	}

	projectPath, ok := requireProject(w, r)
	if !ok {
		return
	}
	baseAbs, err := filepath.Abs(projectPath)
	if err != nil {
		model.WriteError(w, model.Internal(err))
		return
	}

	results := make(map[string]string, len(req.Paths))
	for _, p := range req.Paths {
		results[p] = pathKindFor(baseAbs, p)
	}

	writeJSON(w, http.StatusOK, map[string]interface{}{"results": results})
}

// pathKindFor answers the existence endpoint's question for ONE path:
// "file" / "dir" / "none". Split out of the handler so the endpoint's own
// branch count stays readable — the archive fallback alone adds three.
//
// A path inside an archive has no os.Stat entry (the archive is the file), so
// after the on-disk attempt fails the archive listing is asked instead. That
// keeps "open containing folder" and the chat annotation chips working for
// archive entries. An absolute path is checked against the configured roots
// rather than the project, because the file manager browses the whole machine.
func pathKindFor(baseAbs, raw string) string {
	// Short-circuit glob patterns and template variables
	if containsGlobChars(raw) {
		return kindNone
	}
	// Expand ~ to home directory so paths like ~/.bashrc resolve correctly
	p := platform.ExpandTilde(raw)

	var absPath string
	absolute := strings.HasPrefix(p, "/") || filepath.IsAbs(p)
	if absolute {
		// Absolute path — stat directly without project scoping
		resolved, err := filepath.Abs(p)
		if err != nil {
			return kindNone
		}
		absPath = resolved
	} else {
		resolved, ok := resolveReadPath(baseAbs, p)
		if !ok {
			// The resolver refuses a path inside an archive (there is nothing
			// on disk to validate), so ask the archive listing about it.
			return virtualKindOrNone(baseAbs, filepath.Join(baseAbs, filepath.FromSlash(p)))
		}
		absPath = resolved
	}

	info, err := os.Stat(absPath)
	if err != nil {
		scope := baseAbs
		if absolute {
			scope = ""
		}
		return virtualKindOrNone(scope, absPath)
	}
	if info.IsDir() {
		return entryTypeDir
	}
	return entryTypeFile
}

// virtualKindOrNone answers "file"/"dir"/"none" for a path that is not on
// disk. "none" is returned both for a genuinely missing entry and for a path
// that is not inside an archive at all.
func virtualKindOrNone(scope, absPath string) string {
	if kind, isVirtual := virtualPathKind(scope, absPath); isVirtual {
		return kind
	}
	return kindNone
}

// imageBase64Exts is the set of image extensions allowed in the batch-base64 endpoint.
// Only includes formats with inline browser support and known MIME types.
var imageBase64Exts = map[string]bool{
	".png": true, ".jpg": true, ".jpeg": true, ".gif": true,
	".webp": true, ".svg": true, ".bmp": true, ".ico": true,
}

// ServeFileBatchBase64 reads multiple image files and returns their base64-encoded content.
//
// POST /api/file/batch-base64
// Body:   { "paths": ["img/logo.png", "img/diagram.svg"] }
//
//	Response: {
//	  "results": { "img/logo.png": { "mime": "image/png", "data": "base64..." } },
//	  "skipped": [{ "path": "img/huge.png", "reason": "exceeds 2MB limit" }]
//	}
//
// Only image files are allowed. Per-file size cap is 2MB.
// Total response size budget is 20MB of base64 data (~15MB raw).
// Max 50 paths per request.
func ServeFileBatchBase64(w http.ResponseWriter, r *http.Request) {
	if !requireMethod(w, r, http.MethodPost) {
		return
	}

	var req struct {
		Paths []string `json:"paths"`
	}
	if !decodeJSON(w, r, &req) {
		return
	}
	if len(req.Paths) == 0 {
		writeLocalizedErrorf(w, r, http.StatusBadRequest, "MissingPath")
		return
	}
	if len(req.Paths) > 50 {
		writeLocalizedErrorf(w, r, http.StatusBadRequest, "TooManyPaths")
		return
	}

	projectPath, ok := requireProject(w, r)
	if !ok {
		return
	}
	baseAbs, err := filepath.Abs(projectPath)
	if err != nil {
		model.WriteError(w, model.Internal(err))
		return
	}

	results, skipped := batchBase64ProcessPaths(req.Paths, baseAbs)

	resp := map[string]interface{}{
		"results": results,
	}
	if len(skipped) > 0 {
		resp["skipped"] = skipped
	}
	writeJSON(w, http.StatusOK, resp)
}

type batchBase64Result struct {
	Mime string `json:"mime"`
	Data string `json:"data"`
}

type batchBase64Skip struct {
	Path   string `json:"path"`
	Reason string `json:"reason"`
}

// batchBase64ProcessPaths processes each path and returns results and skipped items.
func batchBase64ProcessPaths(paths []string, baseAbs string) (map[string]batchBase64Result, []batchBase64Skip) {
	const maxFileSize = 2 * 1024 * 1024     // 2MB per file
	const maxTotalBase64 = 20 * 1024 * 1024 // 20MB total base64 output

	results := make(map[string]batchBase64Result, len(paths))
	var skipped []batchBase64Skip
	var totalBase64 int

	for _, p := range paths {
		res, skip, encodedLen := batchBase64ProcessOne(p, baseAbs, maxFileSize, totalBase64, maxTotalBase64)
		if skip != nil {
			skipped = append(skipped, *skip)
			continue
		}
		results[p] = *res
		totalBase64 += encodedLen
	}
	return results, skipped
}

// batchBase64ProcessOne handles a single path for batch-base64.
// Returns (result, skip, encodedLen). Exactly one of result/skip is non-nil.
func batchBase64ProcessOne(p, baseAbs string, maxFileSize, totalBase64, maxTotalBase64 int) (*batchBase64Result, *batchBase64Skip, int) {
	lower := strings.ToLower(p)
	ext := filepath.Ext(lower)
	if !imageBase64Exts[ext] {
		return nil, &batchBase64Skip{Path: p, Reason: "not an image file"}, 0
	}

	// An image inside an archive has no file on disk: read the entry's bytes
	// straight from the archive so "export HTML" can inline it like any other.
	// Checked BEFORE the on-disk resolver, which rejects the path outright
	// (there is no such file to validate).
	if archiveAbs, inner, isVirtual := resolveProjectVirtualArchive(baseAbs, p); isVirtual && inner != "" {
		entry, readErr := readVirtualArchiveFile(archiveAbs, inner, int64(maxFileSize))
		if readErr != nil {
			reason := "read error"
			if errors.Is(readErr, errVirtualTooLarge) {
				reason = "exceeds 2MB limit"
			} else if errors.Is(readErr, filex.ErrArchiveEntryNotFound) {
				reason = "file not found"
			}
			return nil, &batchBase64Skip{Path: p, Reason: reason}, 0
		}
		return batchBase64ResultFor(p, ext, entry, maxFileSize, totalBase64, maxTotalBase64)
	}

	absPath, ok := batchBase64ResolvePath(p, baseAbs)
	if !ok {
		return nil, &batchBase64Skip{Path: p, Reason: "access denied"}, 0
	}

	var data []byte
	var err error
	data, err = os.ReadFile(absPath)
	if err != nil {
		reason := "read error"
		if errors.Is(err, os.ErrNotExist) {
			reason = "file not found"
		}
		return nil, &batchBase64Skip{Path: p, Reason: reason}, 0
	}
	return batchBase64ResultFor(p, ext, data, maxFileSize, totalBase64, maxTotalBase64)
}

// batchBase64ResultFor encodes already-read image bytes under the same limits
// the on-disk branch applies, so an archive entry and a real file behave alike.
func batchBase64ResultFor(p, ext string, data []byte, maxFileSize, totalBase64, maxTotalBase64 int) (*batchBase64Result, *batchBase64Skip, int) {
	if len(data) > maxFileSize {
		return nil, &batchBase64Skip{Path: p, Reason: "exceeds 2MB limit"}, 0
	}
	encodedSize := base64.StdEncoding.EncodedLen(len(data))
	if totalBase64+encodedSize > maxTotalBase64 {
		return nil, &batchBase64Skip{Path: p, Reason: "total size exceeded"}, 0
	}
	mime := mimeTypes[ext]
	if mime == "" {
		mime = mimeOctetStream
	}
	b64 := base64.StdEncoding.EncodeToString(data)
	return &batchBase64Result{Mime: mime, Data: b64}, nil, len(b64)
}

// batchBase64ResolvePath resolves a path to an absolute path with access checks.
func batchBase64ResolvePath(p, baseAbs string) (string, bool) {
	p = platform.ExpandTilde(p)
	if strings.HasPrefix(p, "/") || filepath.IsAbs(p) {
		abs, err := filepath.Abs(p)
		if err != nil || !isPathUnderAnyRoot(abs) {
			return "", false
		}
		return abs, true
	}
	absPath, valid := model.ValidatePath(baseAbs, p)
	return absPath, valid
}

// ── File-related DTOs ──────────────────────────────────────────────────────────

// buildDirEntries builds a sorted list of directory entries
// isNotDirError returns true if the error indicates the path is not a directory
// (e.g. it is a file). This handles syscall.ENOTDIR on Unix and
// ERROR_DIRECTORY (0x267) on Windows, which ReadDir returns when called on a file.
func isNotDirError(err error) bool {
	if errors.Is(err, syscall.ENOTDIR) {
		return true
	}
	// Windows: ReadDir on a file returns ERROR_DIRECTORY (0x267) wrapped in PathError.
	// We check the errno value directly because syscall.ERROR_DIRECTORY is not
	// available on non-Windows builds.
	pe := &os.PathError{}
	if errors.As(err, &pe) {
		var errno syscall.Errno
		if errors.As(pe.Err, &errno) {
			return true
		}
	}
	return false
}

// buildDirEntries builds a sorted list of directory entries. parentDir is the
// absolute directory being listed, and within resolves a symlink target's
// absolute path to whether it is allowed (stays within the configured base),
// preventing symlink traversal. A symlink-to-directory is typed as "dir" so the
// frontend can navigate into it; symlinks whose target escapes the base or is
// dangling stay listed but non-navigable.
//
// ign may be nil (not a git repository), in which case no entry is flagged as
// ignored.
func buildDirEntries(parentDir string, entries []os.DirEntry, within func(absPath string) bool, ign *gitignore.Matcher) []DirEntry {
	var items []DirEntry
	for _, entry := range entries {
		name := entry.Name()
		isSymlink := entry.Type()&os.ModeSymlink != 0

		// Resolve symlink-to-directory before classifying so linked dirs can be
		// entered (entry.IsDir()/Info() use lstat and would misclassify them).
		if isSymlink {
			item := classifySymlinkEntry(parentDir, entry, within)
			// gitignore matching uses lstat, so a symlink counts as a FILE even
			// when its target is a directory: a directory-only pattern like
			// "build/" does not match a symlink named "build". The entry's Type
			// is still "dir" so the UI can navigate into it.
			item.Ignored = isIgnored(ign, parentDir, name, false)
			items = append(items, item)
			continue
		}

		// Try to get file info with a timeout to avoid blocking on
		// unresponsive network mounts (e.g. NFS hard mounts).
		info, infoErr := fileInfoWithTimeout(entry)
		if infoErr != nil {
			// Timeout or error — use DirEntry.IsDir() as a fallback
			// so the entry still appears in the listing (without size/modTime).
			slog.Warn("failed to get file info, using fallback", slog.String("name", name), slog.String("err", infoErr.Error()))
			if entry.IsDir() {
				items = append(items, DirEntry{
					Name:    name,
					Type:    "dir",
					Ignored: isIgnored(ign, parentDir, name, true),
				})
			} else {
				if filex.ArchiveFormat(name) != "" {
					items = append(items, DirEntry{
						Name:    name,
						Type:    "file",
						Archive: true,
						Ignored: isIgnored(ign, parentDir, name, false),
					})
					continue
				}
				entryType := "file"
				if model.IsImageFile(name) {
					entryType = "image"
				}
				items = append(items, DirEntry{
					Name:      name,
					Type:      entryType,
					Supported: model.IsSupportedFile(name),
					Ignored:   isIgnored(ign, parentDir, name, false),
				})
			}
			continue
		}
		if entry.IsDir() {
			modified := info.ModTime().Format(time.RFC3339)
			items = append(items, DirEntry{
				Name:     name,
				Type:     "dir",
				Modified: modified,
				Ignored:  isIgnored(ign, parentDir, name, true),
			})
		} else {
			if filex.ArchiveFormat(name) != "" {
				// Listed as a FILE that carries the archive flag: it is a file on
				// disk (size, download, rename/delete all apply). Browsing its
				// contents is an explicit action from the archive's info view,
				// not what opening it does.
				items = append(items, DirEntry{
					Name:     name,
					Type:     "file",
					Modified: info.ModTime().Format(time.RFC3339),
					Size:     info.Size(),
					Archive:  true,
					Ignored:  isIgnored(ign, parentDir, name, false),
				})
				continue
			}
			entryType := "file"
			if model.IsImageFile(name) {
				entryType = "image"
			}
			items = append(items, DirEntry{
				Name:      name,
				Type:      entryType,
				Modified:  info.ModTime().Format(time.RFC3339),
				Size:      info.Size(),
				Supported: model.IsSupportedFile(name),
				Ignored:   isIgnored(ign, parentDir, name, false),
			})
		}
	}
	sort.Slice(items, func(i, j int) bool {
		if items[i].Type != items[j].Type {
			return items[i].Type == "dir"
		}
		return items[i].Name < items[j].Name
	})
	return items
}

// isIgnored reports whether git would ignore the child of parentDir. It is a
// thin nil-safe wrapper so the listing code stays free of repository details.
func isIgnored(ign *gitignore.Matcher, parentDir, name string, isDir bool) bool {
	if ign == nil {
		return false
	}
	return ign.Ignored(filepath.Join(parentDir, name), isDir)
}

// classifySymlinkEntry classifies a symlink entry by following its target.
// Returns a "dir" entry when the target is a directory; otherwise a
// non-navigable file entry (dangling targets stay listed but cannot be
// entered). Always sets Symlink, and Broken for dangling.
//
// A symlink-to-directory whose target escapes the browsed base is still typed
// "dir" and carries its resolved absolute path in Target: the base-scoped
// listing endpoint refuses to follow such a link, but the target is an ordinary
// directory the client may browse directly through the external-browsing
// endpoint (/api/projects). Without Target the client would re-request the
// symlink's own base-relative path and get "access denied". Targets outside
// every configured root stay non-navigable, matching that endpoint's refusal.
func classifySymlinkEntry(parentDir string, entry os.DirEntry, within func(absPath string) bool) DirEntry {
	name := entry.Name()
	fullPath := filepath.Join(parentDir, name)

	// Following stat resolves the symlink target. Dangling links fail here.
	target, err := os.Stat(fullPath)
	if err != nil {
		if os.IsNotExist(err) {
			// Dangling/broken symlink — list it, but non-navigable.
			slog.Warn("broken symlink", slog.String("path", fullPath))
			return DirEntry{Name: name, Type: "file", Symlink: true, Broken: true}
		}
		slog.Warn("failed to stat symlink target", slog.String("path", fullPath), slog.String("err", err.Error()))
		return DirEntry{Name: name, Type: "file", Symlink: true}
	}

	if target.IsDir() {
		modified := target.ModTime().Format(time.RFC3339)
		if within(fullPath) {
			return DirEntry{Name: name, Type: "dir", Symlink: true, Modified: modified}
		}
		if resolved, resolveErr := filepath.EvalSymlinks(fullPath); resolveErr == nil && isPathUnderAnyRoot(resolved) {
			// ToSlash matches how every other absolute path in this API is
			// reported (e.g. ServeProjects' "path"), so the client sees one
			// separator convention regardless of platform.
			return DirEntry{Name: name, Type: "dir", Symlink: true, Target: filepath.ToSlash(resolved), Modified: modified}
		}
	}

	// File symlink, or directory symlink whose target is outside every root
	// (shown as a non-navigable file, consistent with copy/archive handling).
	entryType := "file"
	if model.IsImageFile(name) {
		entryType = "image"
	}
	return DirEntry{
		Name:      name,
		Type:      entryType,
		Symlink:   true,
		Modified:  target.ModTime().Format(time.RFC3339),
		Size:      target.Size(),
		Supported: model.IsSupportedFile(name),
	}
}

const fileInfoTimeout = 3 * time.Second

// fileInfoWithTimeout calls entry.Info() with a timeout to avoid blocking
// indefinitely on unresponsive network filesystems (e.g. NFS hard mounts).
func fileInfoWithTimeout(entry os.DirEntry) (os.FileInfo, error) {
	type result struct {
		info os.FileInfo
		err  error
	}
	ch := make(chan result, 1)
	go func() {
		info, err := entry.Info()
		ch <- result{info, err}
	}()
	select {
	case r := <-ch:
		return r.info, r.err
	case <-time.After(fileInfoTimeout):
		return nil, fmt.Errorf("timeout getting file info for %q after %v", entry.Name(), fileInfoTimeout)
	}
}

// serveProjectsCreate handles POST /api/projects (create directory under any root path).
func serveProjectsCreate(w http.ResponseWriter, r *http.Request) {
	var req struct {
		Path string `json:"path"`
		Name string `json:"name"`
	}
	if !decodeJSON(w, r, &req) {
		return
	}
	if req.Name == "" {
		writeLocalizedErrorf(w, r, http.StatusBadRequest, "DirectoryNameRequired")
		return
	}
	var absPath string
	if req.Path == "" || req.Path == "/" {
		if len(model.RootPaths) > 0 {
			absPath = model.RootPaths[0]
		}
	} else if filepath.IsAbs(req.Path) {
		absPath = req.Path
	} else {
		rel := strings.TrimPrefix(req.Path, "/")
		if len(model.RootPaths) > 0 {
			var err error
			absPath, err = filepath.Abs(filepath.Join(model.RootPaths[0], rel))
			if err != nil {
				slog.Warn("failed to resolve path", slog.String("path", req.Path), slog.String("err", err.Error()))
			}
		}
	}
	if !isPathUnderAnyRoot(absPath) {
		writeLocalizedError(w, r, model.Forbidden(nil, "AccessDenied"))
		return
	}
	newDir := filepath.Join(absPath, req.Name)
	// Validate that the resolved new directory stays under a root path
	// (req.Name could contain ".." path traversal components)
	newDirAbs, err := filepath.Abs(newDir)
	if err != nil {
		model.WriteError(w, model.Internal(fmt.Errorf("resolve path failed: %w", err)))
		return
	}
	if !isPathUnderAnyRoot(newDirAbs) {
		writeLocalizedError(w, r, model.Forbidden(nil, "AccessDenied"))
		return
	}
	if err := os.Mkdir(newDirAbs, 0o755); err != nil {
		model.WriteError(w, model.Internal(fmt.Errorf("create directory failed: %w", err)))
		return
	}
	writeJSON(w, http.StatusOK, map[string]interface{}{"ok": true, "path": filepath.ToSlash(newDirAbs)})
}

const (
	// maxWindowLines bounds a single ?lineStart/?lineEnd window. The preview
	// pane renders at most 200 lines plus context, so this is generous
	// headroom while still rejecting a pathological "give me everything".
	maxWindowLines = 2000
	// maxWindowBytes bounds the window's serialized size for the same reason.
	maxWindowBytes = 2 * 1024 * 1024
)

// parseLineWindow extracts the optional ?lineStart/?lineEnd window from the
// request. present is false when neither param is supplied (whole-file request);
// when present is true the range is validated and start/end are usable, so a
// malformed or inverted range is reported via err for the caller to answer 400
// rather than silently returning the whole file.
func parseLineWindow(r *http.Request) (start, end int, present bool, err error) {
	rawStart := r.URL.Query().Get("lineStart")
	rawEnd := r.URL.Query().Get("lineEnd")
	if rawStart == "" && rawEnd == "" {
		return 0, 0, false, nil
	}
	if rawStart == "" {
		return 0, 0, true, errors.New("lineStart is required when lineEnd is set")
	}

	start, err = strconv.Atoi(rawStart)
	if err != nil || start < 1 {
		return 0, 0, true, errors.New("lineStart must be a positive integer")
	}

	// A lone lineStart means "just that line".
	end = start
	if rawEnd != "" {
		end, err = strconv.Atoi(rawEnd)
		if err != nil || end < start {
			return 0, 0, true, errors.New("lineEnd must be an integer >= lineStart")
		}
	}
	if end-start+1 > maxWindowLines {
		end = start + maxWindowLines - 1
	}
	return start, end, true, nil
}

// lineWindow is the result of reading a line window out of a file.
type lineWindow struct {
	// Text is the requested lines joined by "\n".
	Text string
	// TotalLines is the file's line count.
	TotalLines int
	// Start and End delimit the lines actually returned. End < Start signals
	// "no lines captured" (the range starts past EOF, or the byte cap tripped on
	// the very first line); the caller renders that as the out-of-range notice
	// rather than an empty body.
	Start, End int
	// Truncated reports that the byte cap cut the window short.
	Truncated bool
	// Encoding is the canonical charset the bytes were decoded with.
	Encoding string
}

// readFileLineWindow streams absPath and returns the lines [startLine, endLine]
// (1-based, inclusive) joined by "\n", plus the file's total line count and the
// last line actually included. Only the requested window is materialized, so a
// large file costs a sequential scan but no large allocation — the whole point
// of the line-window path for the quick-preview pane.
//
// Line splitting mirrors the frontend's /\r\n|\r|\n/: "\r\n" counts as a single
// separator, a bare "\r" or "\n" each count as one, and a file ending in a
// separator has a trailing empty line (so "a\n" is 2 lines). An empty file has 0
// lines, matching sliceCodeForPreview's empty-content special case.
func readFileLineWindow(absPath string, startLine, endLine int, encodingName string) (lineWindow, error) {
	f, err := os.Open(absPath)
	if err != nil {
		return lineWindow{}, err
	}
	defer func() { _ = f.Close() }()

	info, err := f.Stat()
	if err != nil {
		return lineWindow{}, err
	}
	if info.Size() == 0 {
		// An empty file is UTF-8 by definition; report it the same way the
		// whole-file path does so both paths agree on `encoding`.
		enc := encodingName
		if enc == "" {
			enc = "UTF-8"
		}
		return lineWindow{Encoding: enc}, nil
	}

	// Auto-detect from the file head, then rewind: the decoder must read the
	// whole stream from byte 0. Detection only looks at a bounded prefix, so a
	// huge file is never loaded to guess its encoding.
	usedEncoding := encodingName
	explicit := usedEncoding != ""
	if !explicit {
		head := make([]byte, filex.EncodingSniffSize)
		n, readErr := io.ReadFull(f, head)
		if readErr != nil && readErr != io.EOF && readErr != io.ErrUnexpectedEOF {
			return lineWindow{}, readErr
		}
		usedEncoding = filex.DetectEncoding(head[:n])
		if _, seekErr := f.Seek(0, io.SeekStart); seekErr != nil {
			return lineWindow{}, seekErr
		}
	}
	decoded, decErr := filex.NewDecodingReader(f, usedEncoding, explicit)
	if decErr != nil {
		return lineWindow{}, decErr
	}

	w := &lineWindowCollector{startLine: startLine, endLine: endLine}
	if err := w.scan(decoded); err != nil {
		return lineWindow{}, err
	}

	// Finalize the last line. When the file ended on a separator this is the
	// trailing empty line JS split() also yields; lineNo already counts it, and
	// starts at 1, so lineNo is exactly the file's line count either way.
	w.appendLine()

	win := lineWindow{
		Text:       strings.Join(w.lines, "\n"),
		TotalLines: w.lineNo,
		Start:      startLine,
		End:        startLine - 1,
		Truncated:  w.truncated,
		Encoding:   usedEncoding,
	}
	if len(w.lines) > 0 {
		win.End = startLine + len(w.lines) - 1
	}
	return win, nil
}

// lineWindowCollector accumulates the lines of [startLine, endLine] while the
// caller streams the file, so a huge file never has to be held in memory.
type lineWindowCollector struct {
	startLine, endLine int
	lines              []string
	cur                []byte
	lineNo             int
	bytesUsed          int
	truncated          bool
	crPending          bool
}

// scan consumes r in fixed-size chunks, splitting on /\r\n|\r|\n/ exactly like
// the frontend's split() (see readFileLineWindow's doc comment for the rules).
func (w *lineWindowCollector) scan(r io.Reader) error {
	w.lineNo = 1
	buf := make([]byte, 64*1024)
	for {
		n, readErr := r.Read(buf)
		for _, b := range buf[:n] {
			w.consumeByte(b)
		}
		if readErr != nil {
			if readErr != io.EOF {
				return readErr
			}
			return nil
		}
	}
}

// consumeByte feeds one byte to the splitter, emitting a line at each boundary.
func (w *lineWindowCollector) consumeByte(b byte) {
	if w.crPending {
		w.crPending = false
		if b == '\n' {
			return // the LF half of a CRLF: same single separator
		}
	}
	switch b {
	case '\n':
		w.appendLine()
		w.lineNo++
	case '\r':
		w.appendLine()
		w.lineNo++
		w.crPending = true
	default:
		w.cur = append(w.cur, b)
	}
}

// appendLine captures the current line when it falls inside the window. It is
// called for every line boundary, including empty ones.
func (w *lineWindowCollector) appendLine() {
	if w.truncated || w.lineNo < w.startLine || w.lineNo > w.endLine {
		w.cur = w.cur[:0]
		return
	}
	if w.bytesUsed+len(w.cur) > maxWindowBytes {
		w.truncated = true
		w.cur = w.cur[:0]
		return
	}
	w.lines = append(w.lines, string(w.cur))
	w.bytesUsed += len(w.cur)
	if len(w.lines) > 1 {
		w.bytesUsed++ // the joining "\n"
	}
	w.cur = w.cur[:0]
}
