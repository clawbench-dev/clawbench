package filex

import (
	"archive/tar"
	"archive/zip"
	"compress/bzip2"
	"compress/gzip"
	"errors"
	"io"
	"os"
	"path"
	"path/filepath"
	"strings"

	"clawbench/internal/httpx"

	"github.com/bodgit/sevenzip"
	"github.com/nwaples/rardecode/v2"
	"github.com/ulikunitz/xz"
)

// Archive browsing (list entries / read one entry) for the file manager's
// archive preview. Reads happen straight from the archive — nothing is
// extracted to disk.

// maxArchiveScanEntries bounds how many archive headers a single request walks
// through. Sequential formats (rar/tar) have to skip headers to reach an entry;
// without a cap a malicious archive with a huge directory tree could keep one
// request busy indefinitely.
var maxArchiveScanEntries = 200000

var (
	// ErrArchiveUnsupported is returned when the filename is not a supported
	// archive format.
	ErrArchiveUnsupported = errors.New("unsupported archive format")
	// ErrArchiveEntryNotFound is returned when the requested entry index does
	// not exist (or is a directory).
	ErrArchiveEntryNotFound = errors.New("archive entry not found")
	// ErrArchiveEncrypted is returned for password-protected archives/entries.
	ErrArchiveEncrypted = errors.New("archive is encrypted")
)

// ArchiveEntry is one file inside an archive. Index is the entry's position in
// the archive's own enumeration (directories included) and is what
// OpenArchiveEntry expects.
type ArchiveEntry struct {
	Index int    `json:"index"`
	Name  string `json:"name"`
	Size  int64  `json:"size"`
	IsDir bool   `json:"isDir,omitempty"`
}

// ArchiveListing is the result of ListArchive.
type ArchiveListing struct {
	Format    string         `json:"format"`
	Entries   []ArchiveEntry `json:"entries"`
	Truncated bool           `json:"truncated"`
}

// ArchiveEntryStream is an open entry's content. The caller must Close it.
type ArchiveEntryStream struct {
	Name string
	Size int64
	io.ReadCloser
}

const (
	archiveFormatZip    = "zip"
	archiveFormatTar    = "tar"
	archiveFormatTarGz  = "tar.gz"
	archiveFormatTarBz2 = "tar.bz2"
	archiveFormatTarXz  = "tar.xz"
	archiveFormatRar    = "rar"
	archiveFormat7z     = "7z"
)

// ArchiveFormat returns the archive format implied by name, or "" when the name
// is not a supported archive. .docx/.xlsx/.pptx are zip containers but belong
// to the office preview, so only explicit archive extensions match.
func ArchiveFormat(name string) string {
	lower := strings.ToLower(name)
	switch {
	case strings.HasSuffix(lower, ".zip"):
		return archiveFormatZip
	case strings.HasSuffix(lower, ".tar.gz"), strings.HasSuffix(lower, ".tgz"):
		return archiveFormatTarGz
	case strings.HasSuffix(lower, ".tar.bz2"), strings.HasSuffix(lower, ".tbz2"), strings.HasSuffix(lower, ".tbz"):
		return archiveFormatTarBz2
	case strings.HasSuffix(lower, ".tar.xz"), strings.HasSuffix(lower, ".txz"):
		return archiveFormatTarXz
	case strings.HasSuffix(lower, ".tar"):
		return archiveFormatTar
	case strings.HasSuffix(lower, ".rar"):
		return archiveFormatRar
	case strings.HasSuffix(lower, ".7z"):
		return archiveFormat7z
	}
	return ""
}

// entryCollector accumulates entries up to a cap, flagging truncation.
type entryCollector struct {
	entries     []ArchiveEntry
	max         int
	truncated   bool
	includeDirs bool
}

func (c *entryCollector) add(index int, name string, size int64, isDir bool) bool {
	if len(c.entries) >= c.max {
		c.truncated = true
		return false
	}
	c.entries = append(c.entries, ArchiveEntry{Index: index, Name: name, Size: size, IsDir: isDir})
	return true
}

// ListArchive lists the file entries of an archive, capped at maxEntries.
// Directory entries are skipped (Index still counts them).
func ListArchive(absPath string, maxEntries int) (*ArchiveListing, error) {
	return listArchive(absPath, maxEntries, false)
}

// ListArchiveAll is ListArchive including directory entries (IsDir=true), used
// to browse an archive like a directory tree.
func ListArchiveAll(absPath string, maxEntries int) (*ArchiveListing, error) {
	return listArchive(absPath, maxEntries, true)
}

func listArchive(absPath string, maxEntries int, includeDirs bool) (*ArchiveListing, error) {
	format := ArchiveFormat(filepath.Base(absPath))
	if format == "" {
		return nil, ErrArchiveUnsupported
	}
	if maxEntries <= 0 {
		maxEntries = 1
	}
	c := &entryCollector{max: maxEntries, entries: []ArchiveEntry{}, includeDirs: includeDirs}
	var err error
	switch format {
	case archiveFormatZip:
		err = listZipEntries(absPath, c)
	case archiveFormatRar:
		err = listRarEntries(absPath, c)
	case archiveFormat7z:
		err = listSevenZipEntries(absPath, c)
	default:
		err = listTarEntries(absPath, format, c)
	}
	if err != nil {
		return nil, err
	}
	return &ArchiveListing{Format: format, Entries: c.entries, Truncated: c.truncated}, nil
}

func listZipEntries(absPath string, c *entryCollector) error {
	zr, err := zip.OpenReader(absPath)
	if err != nil {
		return err
	}
	defer func() { _ = zr.Close() }()
	for i, f := range zr.File {
		if i >= maxArchiveScanEntries {
			c.truncated = true
			break
		}
		isDir := f.FileInfo().IsDir()
		if isDir && !c.includeDirs {
			continue
		}
		if !c.add(i, f.Name, int64(f.UncompressedSize64), isDir) { //nolint:gosec // archive entry sizes fit int64
			break
		}
	}
	return nil
}

func listRarEntries(absPath string, c *entryCollector) error {
	rc, err := rardecode.OpenReader(absPath)
	if err != nil {
		return mapRarError(err)
	}
	defer func() { _ = rc.Close() }()
	for i := 0; ; i++ {
		if i >= maxArchiveScanEntries {
			c.truncated = true
			break
		}
		hdr, err := rc.Next()
		if errors.Is(err, io.EOF) {
			break
		}
		if err != nil {
			return mapRarError(err)
		}
		if hdr.IsDir && !c.includeDirs {
			continue
		}
		if !c.add(i, hdr.Name, hdr.UnPackedSize, hdr.IsDir) {
			break
		}
	}
	return nil
}

func listSevenZipEntries(absPath string, c *entryCollector) error {
	zr, err := sevenzip.OpenReader(absPath)
	if err != nil {
		return mapSevenZipError(err)
	}
	defer func() { _ = zr.Close() }()
	for i, f := range zr.File {
		if i >= maxArchiveScanEntries {
			c.truncated = true
			break
		}
		isDir := f.FileInfo().IsDir()
		if isDir && !c.includeDirs {
			continue
		}
		if !c.add(i, f.Name, int64(f.UncompressedSize), isDir) { //nolint:gosec // archive entry sizes fit int64
			break
		}
	}
	return nil
}

func listTarEntries(absPath, format string, c *entryCollector) error {
	tr, closer, err := openTarReader(absPath, format)
	if err != nil {
		return err
	}
	defer func() { _ = closer.Close() }()
	for i := 0; ; i++ {
		if i >= maxArchiveScanEntries {
			c.truncated = true
			break
		}
		hdr, err := tr.Next()
		if errors.Is(err, io.EOF) {
			break
		}
		if err != nil {
			return err
		}
		isDir := hdr.Typeflag == tar.TypeDir
		if !isTarFile(hdr) && !isDir {
			continue
		}
		if isDir && !c.includeDirs {
			continue
		}
		if !c.add(i, hdr.Name, hdr.Size, isDir) {
			break
		}
	}
	return nil
}

// OpenArchiveEntry opens the entry at index. The returned stream must be closed.
func OpenArchiveEntry(absPath string, index int) (*ArchiveEntryStream, error) {
	format := ArchiveFormat(filepath.Base(absPath))
	if format == "" {
		return nil, ErrArchiveUnsupported
	}
	if index < 0 || index >= maxArchiveScanEntries {
		return nil, ErrArchiveEntryNotFound
	}
	switch format {
	case archiveFormatZip:
		return openZipEntry(absPath, index)
	case archiveFormatRar:
		return openRarEntry(absPath, index)
	case archiveFormat7z:
		return openSevenZipEntry(absPath, index)
	default:
		return openTarEntry(absPath, format, index)
	}
}

func openZipEntry(absPath string, index int) (*ArchiveEntryStream, error) {
	zr, err := zip.OpenReader(absPath)
	if err != nil {
		return nil, err
	}
	if index >= len(zr.File) {
		_ = zr.Close()
		return nil, ErrArchiveEntryNotFound
	}
	f := zr.File[index]
	if f.FileInfo().IsDir() {
		_ = zr.Close()
		return nil, ErrArchiveEntryNotFound
	}
	if f.Flags&0x1 != 0 {
		_ = zr.Close()
		return nil, ErrArchiveEncrypted
	}
	rc, err := f.Open()
	if err != nil {
		_ = zr.Close()
		return nil, err
	}
	return &ArchiveEntryStream{
		Name: f.Name,
		Size: int64(f.UncompressedSize64), //nolint:gosec // archive entry sizes fit int64
		ReadCloser: &archiveReadCloser{
			Reader: rc,
			closeFn: func() error {
				err1 := rc.Close()
				err2 := zr.Close()
				if err1 != nil {
					return err1
				}
				return err2
			},
		},
	}, nil
}

func openRarEntry(absPath string, index int) (*ArchiveEntryStream, error) {
	rc, err := rardecode.OpenReader(absPath)
	if err != nil {
		return nil, mapRarError(err)
	}
	for i := range maxArchiveScanEntries {
		hdr, err := rc.Next()
		if errors.Is(err, io.EOF) {
			_ = rc.Close()
			return nil, ErrArchiveEntryNotFound
		}
		if err != nil {
			_ = rc.Close()
			return nil, mapRarError(err)
		}
		if hdr.IsDir {
			continue
		}
		if i != index {
			continue
		}
		if hdr.Encrypted {
			_ = rc.Close()
			return nil, ErrArchiveEncrypted
		}
		return &ArchiveEntryStream{
			Name: hdr.Name,
			Size: hdr.UnPackedSize,
			ReadCloser: &archiveReadCloser{
				Reader:  rc,
				closeFn: rc.Close,
			},
		}, nil
	}
	_ = rc.Close()
	return nil, ErrArchiveEntryNotFound
}

func openSevenZipEntry(absPath string, index int) (*ArchiveEntryStream, error) {
	zr, err := sevenzip.OpenReader(absPath)
	if err != nil {
		return nil, mapSevenZipError(err)
	}
	if index >= len(zr.File) {
		_ = zr.Close()
		return nil, ErrArchiveEntryNotFound
	}
	f := zr.File[index]
	if f.FileInfo().IsDir() {
		_ = zr.Close()
		return nil, ErrArchiveEntryNotFound
	}
	rc, err := f.Open()
	if err != nil {
		_ = zr.Close()
		return nil, mapSevenZipError(err)
	}
	return &ArchiveEntryStream{
		Name: f.Name,
		Size: int64(f.UncompressedSize), //nolint:gosec // archive entry sizes fit int64
		ReadCloser: &archiveReadCloser{
			Reader: rc,
			closeFn: func() error {
				err1 := rc.Close()
				err2 := zr.Close()
				if err1 != nil {
					return err1
				}
				return err2
			},
		},
	}, nil
}

func openTarEntry(absPath, format string, index int) (*ArchiveEntryStream, error) {
	tr, closer, err := openTarReader(absPath, format)
	if err != nil {
		return nil, err
	}
	for i := range maxArchiveScanEntries {
		hdr, err := tr.Next()
		if errors.Is(err, io.EOF) {
			_ = closer.Close()
			return nil, ErrArchiveEntryNotFound
		}
		if err != nil {
			_ = closer.Close()
			return nil, err
		}
		if !isTarFile(hdr) {
			continue
		}
		if i != index {
			continue
		}
		return &ArchiveEntryStream{
			Name: hdr.Name,
			Size: hdr.Size,
			ReadCloser: &archiveReadCloser{
				Reader:  tr,
				closeFn: closer.Close,
			},
		}, nil
	}
	_ = closer.Close()
	return nil, ErrArchiveEntryNotFound
}

// SplitVirtualArchivePath walks up from absPath looking for an existing archive
// file. When found it returns that archive and the path inside it (forward
// slashes, empty for the archive root itself).
func SplitVirtualArchivePath(absPath string) (archiveAbs, inner string, ok bool) {
	cur := filepath.Clean(absPath)
	var parts []string
	for {
		if info, err := os.Stat(cur); err == nil && !info.IsDir() && ArchiveFormat(filepath.Base(cur)) != "" {
			for i := len(parts) - 1; i >= 0; i-- {
				if inner != "" {
					inner += "/"
				}
				inner += parts[i]
			}
			if inner != "" {
				clean := path.Clean(inner)
				if clean == ".." || strings.HasPrefix(clean, "../") || strings.HasPrefix(clean, "/") {
					return "", "", false
				}
				inner = clean
			}
			return cur, inner, true
		}
		parent := filepath.Dir(cur)
		if parent == cur {
			return "", "", false
		}
		parts = append(parts, filepath.Base(cur))
		cur = parent
	}
}

// ResolveVirtualArchivePath resolves a path that may point inside an archive
// file. `pathStr` may be project-relative or absolute; projectPath is the
// current project root (empty when there is no project cookie).
//
// The archive itself must stay inside the boundary the caller's path form
// implies: an absolute path is checked against the configured roots (the file
// manager browses the whole machine), a project-relative one against the
// project. ok is false for any path that is not inside an archive, or whose
// archive would escape that boundary.
//
// Shared by every plugin that accepts an archive entry by path (mail
// attachments, knowledge-base import, PDF text): three copies of this rule
// would drift apart on the first boundary change.
func ResolveVirtualArchivePath(projectPath, pathStr string) (archiveAbs, inner string, ok bool) {
	if pathStr == "" {
		return "", "", false
	}
	if filepath.IsAbs(pathStr) || strings.HasPrefix(pathStr, "/") {
		abs, err := filepath.Abs(pathStr)
		if err != nil {
			return "", "", false
		}
		archiveAbs, inner, ok = SplitVirtualArchivePath(abs)
		if !ok || !httpx.IsPathUnderAnyRoot(archiveAbs) {
			return "", "", false
		}
		return archiveAbs, inner, true
	}
	if projectPath == "" {
		return "", "", false
	}
	basePath, err := filepath.Abs(projectPath)
	if err != nil {
		return "", "", false
	}
	archiveAbs, inner, ok = SplitVirtualArchivePath(filepath.Join(basePath, filepath.FromSlash(path.Clean(pathStr))))
	if !ok || !httpx.IsPathUnderBase(archiveAbs, basePath) {
		return "", "", false
	}
	return archiveAbs, inner, true
}

// OpenArchiveEntryByName opens the regular file whose archive path matches
// name (normalized to forward slashes, no leading "./"). It walks the archive
// once and opens the matching entry while the reader is still positioned on
// it, so RAR/7z/tar.xz archives are parsed a single time per open.
func OpenArchiveEntryByName(absPath, name string) (*ArchiveEntryStream, error) {
	format := ArchiveFormat(filepath.Base(absPath))
	if format == "" {
		return nil, ErrArchiveUnsupported
	}
	want := normalizeArchiveName(name)
	switch format {
	case archiveFormatZip:
		return openZipEntryByName(absPath, want)
	case archiveFormatRar:
		return openRarEntryByName(absPath, want)
	case archiveFormat7z:
		return openSevenZipEntryByName(absPath, want)
	default:
		return openTarEntryByName(absPath, format, want)
	}
}

// openZipEntryByName uses the zip central directory: the entry is located by
// name in a single pass over the directory (no full scan of file data).
func openZipEntryByName(absPath, want string) (*ArchiveEntryStream, error) {
	zr, err := zip.OpenReader(absPath)
	if err != nil {
		return nil, err
	}
	for i, f := range zr.File {
		if i >= maxArchiveScanEntries {
			break
		}
		if f.FileInfo().IsDir() || normalizeArchiveName(f.Name) != want {
			continue
		}
		if f.Flags&0x1 != 0 {
			_ = zr.Close()
			return nil, ErrArchiveEncrypted
		}
		rc, err := f.Open()
		if err != nil {
			_ = zr.Close()
			return nil, err
		}
		return &ArchiveEntryStream{
			Name: f.Name,
			Size: int64(f.UncompressedSize64), //nolint:gosec // archive entry sizes fit int64
			ReadCloser: &archiveReadCloser{
				Reader: rc,
				closeFn: func() error {
					err1 := rc.Close()
					err2 := zr.Close()
					if err1 != nil {
						return err1
					}
					return err2
				},
			},
		}, nil
	}
	_ = zr.Close()
	return nil, ErrArchiveEntryNotFound
}

func openRarEntryByName(absPath, want string) (*ArchiveEntryStream, error) {
	rc, err := rardecode.OpenReader(absPath)
	if err != nil {
		return nil, mapRarError(err)
	}
	for range maxArchiveScanEntries {
		hdr, err := rc.Next()
		if errors.Is(err, io.EOF) {
			_ = rc.Close()
			return nil, ErrArchiveEntryNotFound
		}
		if err != nil {
			_ = rc.Close()
			return nil, mapRarError(err)
		}
		if hdr.IsDir || normalizeArchiveName(hdr.Name) != want {
			continue
		}
		if hdr.Encrypted {
			_ = rc.Close()
			return nil, ErrArchiveEncrypted
		}
		return &ArchiveEntryStream{
			Name: hdr.Name,
			Size: hdr.UnPackedSize,
			ReadCloser: &archiveReadCloser{
				Reader:  rc,
				closeFn: rc.Close,
			},
		}, nil
	}
	_ = rc.Close()
	return nil, ErrArchiveEntryNotFound
}

func openSevenZipEntryByName(absPath, want string) (*ArchiveEntryStream, error) {
	zr, err := sevenzip.OpenReader(absPath)
	if err != nil {
		return nil, mapSevenZipError(err)
	}
	for i, f := range zr.File {
		if i >= maxArchiveScanEntries {
			break
		}
		if f.FileInfo().IsDir() || normalizeArchiveName(f.Name) != want {
			continue
		}
		rc, err := f.Open()
		if err != nil {
			_ = zr.Close()
			return nil, mapSevenZipError(err)
		}
		return &ArchiveEntryStream{
			Name: f.Name,
			Size: int64(f.UncompressedSize), //nolint:gosec // archive entry sizes fit int64
			ReadCloser: &archiveReadCloser{
				Reader: rc,
				closeFn: func() error {
					err1 := rc.Close()
					err2 := zr.Close()
					if err1 != nil {
						return err1
					}
					return err2
				},
			},
		}, nil
	}
	_ = zr.Close()
	return nil, ErrArchiveEntryNotFound
}

func openTarEntryByName(absPath, format, want string) (*ArchiveEntryStream, error) {
	tr, closer, err := openTarReader(absPath, format)
	if err != nil {
		return nil, err
	}
	for range maxArchiveScanEntries {
		hdr, err := tr.Next()
		if errors.Is(err, io.EOF) {
			_ = closer.Close()
			return nil, ErrArchiveEntryNotFound
		}
		if err != nil {
			_ = closer.Close()
			return nil, err
		}
		if !isTarFile(hdr) || normalizeArchiveName(hdr.Name) != want {
			continue
		}
		return &ArchiveEntryStream{
			Name: hdr.Name,
			Size: hdr.Size,
			ReadCloser: &archiveReadCloser{
				Reader:  tr,
				closeFn: closer.Close,
			},
		}, nil
	}
	_ = closer.Close()
	return nil, ErrArchiveEntryNotFound
}

func normalizeArchiveName(name string) string {
	n := strings.ReplaceAll(name, "\\", "/")
	n = strings.TrimPrefix(n, "./")
	n = strings.TrimSuffix(n, "/")
	return n
}

// MaterializeArchiveEntry writes one archive entry's bytes into a fresh
// directory under dir and returns that file's path. The entry keeps its own
// filename, so a consumer that derives a display name from the path (mail
// attachments, the composer's chip) still shows the right name.
//
// Callers that must hand the entry to a code path which only understands a
// real file (mail attachments, a native share sheet, a PDF reader) use this
// instead of teaching every consumer to read archives. The caller owns the
// returned file.
//
// The bytes are capped at maxBytes while copying: an archive header can claim
// a small size and still decompress to something huge, so the limit is enforced
// on what was actually read, not on the declared size alone.
func MaterializeArchiveEntry(absPath, name, dir string, maxBytes int64) (string, error) {
	stream, err := OpenArchiveEntryByName(absPath, name)
	if err != nil {
		return "", err
	}
	defer func() { _ = stream.Close() }()
	if maxBytes > 0 && stream.Size > maxBytes {
		return "", ErrArchiveExtractLimit
	}
	if mkErr := os.MkdirAll(dir, 0o755); mkErr != nil {
		return "", mkErr
	}
	slot, err := os.MkdirTemp(dir, "entry-")
	if err != nil {
		return "", err
	}
	target := filepath.Join(slot, sanitizeMaterializedName(path.Base(normalizeArchiveName(name))))
	f, err := os.OpenFile(target, os.O_CREATE|os.O_WRONLY|os.O_TRUNC, 0o600)
	if err != nil {
		_ = os.RemoveAll(slot)
		return "", err
	}
	n, copyErr := io.Copy(f, io.LimitReader(stream, maxBytes+1))
	if closeErr := f.Close(); copyErr == nil {
		copyErr = closeErr
	}
	if copyErr != nil {
		_ = os.RemoveAll(slot)
		return "", copyErr
	}
	if maxBytes > 0 && n > maxBytes {
		_ = os.RemoveAll(slot)
		return "", ErrArchiveExtractLimit
	}
	return target, nil
}

// sanitizeMaterializedName keeps the entry's own filename usable as a temp file
// name: separators and NUL would either escape the directory or fail the open.
func sanitizeMaterializedName(name string) string {
	name = strings.ReplaceAll(name, "\\", "_")
	name = strings.ReplaceAll(name, "/", "_")
	name = strings.ReplaceAll(name, "\x00", "_")
	if name == "" || name == "." || name == ".." {
		return "entry"
	}
	return name
}

// isTarFile reports whether a tar header is a regular file (directories,
// symlinks and special entries are skipped).
func isTarFile(hdr *tar.Header) bool {
	return hdr.Typeflag == tar.TypeReg || hdr.Typeflag == 0
}

// openTarReader opens a tar archive (optionally compressed) and returns its
// reader plus a closer for the underlying file/decompressor.
func openTarReader(absPath, format string) (*tar.Reader, io.Closer, error) {
	f, err := os.Open(absPath)
	if err != nil {
		return nil, nil, err
	}
	var r io.Reader = f
	closers := []io.Closer{f}
	closeAll := func() error {
		var firstErr error
		for i := len(closers) - 1; i >= 0; i-- {
			if err := closers[i].Close(); err != nil && firstErr == nil {
				firstErr = err
			}
		}
		return firstErr
	}
	switch format {
	case archiveFormatTarGz:
		gz, err := gzip.NewReader(f)
		if err != nil {
			_ = closeAll()
			return nil, nil, err
		}
		r = gz
		closers = append(closers, gz)
	case archiveFormatTarBz2:
		r = bzip2.NewReader(f)
	case archiveFormatTarXz:
		xr, err := xz.NewReader(f)
		if err != nil {
			_ = closeAll()
			return nil, nil, err
		}
		r = xr
	}
	return tar.NewReader(r), closerFunc(closeAll), nil
}

type closerFunc func() error

func (f closerFunc) Close() error { return f() }

// archiveReadCloser adapts a reader + combined close into an io.ReadCloser.
type archiveReadCloser struct {
	io.Reader
	closeFn func() error
}

func (a *archiveReadCloser) Close() error {
	if a.closeFn != nil {
		return a.closeFn()
	}
	return nil
}

// mapRarError translates rardecode's encrypted sentinel into ours.
func mapRarError(err error) error {
	if errors.Is(err, rardecode.ErrArchiveEncrypted) {
		return ErrArchiveEncrypted
	}
	return err
}

// mapSevenZipError translates sevenzip's encrypted ReadError into ours.
func mapSevenZipError(err error) error {
	var readErr *sevenzip.ReadError
	if errors.As(err, &readErr) && readErr.Encrypted {
		return ErrArchiveEncrypted
	}
	return err
}
