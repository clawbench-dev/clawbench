package filex

import (
	"archive/tar"
	"archive/zip"
	"errors"
	"io"
	"os"
	"path"
	"path/filepath"
	"strings"

	"github.com/bodgit/sevenzip"
	"github.com/nwaples/rardecode/v2"
)

var (
	// ErrArchiveUnsafeEntry is returned when an entry name would escape the
	// extraction directory (absolute path, `..`, drive prefix, NUL).
	ErrArchiveUnsafeEntry = errors.New("archive contains an unsafe entry path")
	// ErrArchiveExtractLimit is returned when an archive exceeds the entry
	// count or extracted byte limits.
	ErrArchiveExtractLimit = errors.New("archive exceeds extraction limits")
)

// ExtractLimits bounds one extraction (zip-bomb / huge-tree protection).
type ExtractLimits struct {
	MaxEntries    int
	MaxTotalBytes int64
	MaxFileBytes  int64
}

// DefaultExtractLimits are the limits used by the HTTP extraction endpoint.
var DefaultExtractLimits = ExtractLimits{
	MaxEntries:    10000,
	MaxTotalBytes: 500 << 20,
	MaxFileBytes:  200 << 20,
}

// ExtractResult summarizes a completed extraction.
type ExtractResult struct {
	Files int   `json:"files"`
	Bytes int64 `json:"bytes"`
}

type extractState struct {
	dest    string
	limits  ExtractLimits
	entries int
	files   int
	bytes   int64
}

// ExtractArchive extracts every regular file/directory of an archive into
// destDir. Entry paths are validated to stay under destDir; symlinks and
// special entries are skipped; encrypted archives fail with ErrArchiveEncrypted.
func ExtractArchive(absPath, destDir string, limits ExtractLimits) (*ExtractResult, error) {
	format := ArchiveFormat(filepath.Base(absPath))
	if format == "" {
		return nil, ErrArchiveUnsupported
	}
	limits = normalizeExtractLimits(limits)
	if err := os.MkdirAll(destDir, 0o755); err != nil {
		return nil, err
	}
	st := &extractState{dest: destDir, limits: limits}
	var err error
	switch format {
	case archiveFormatZip:
		err = extractZip(absPath, st)
	case archiveFormatRar:
		err = extractRar(absPath, st)
	case archiveFormat7z:
		err = extractSevenZip(absPath, st)
	default:
		err = extractTar(absPath, format, st)
	}
	if err != nil {
		return nil, err
	}
	return &ExtractResult{Files: st.files, Bytes: st.bytes}, nil
}

func normalizeExtractLimits(l ExtractLimits) ExtractLimits {
	if l.MaxEntries <= 0 {
		l.MaxEntries = DefaultExtractLimits.MaxEntries
	}
	if l.MaxTotalBytes <= 0 {
		l.MaxTotalBytes = DefaultExtractLimits.MaxTotalBytes
	}
	if l.MaxFileBytes <= 0 {
		l.MaxFileBytes = DefaultExtractLimits.MaxFileBytes
	}
	return l
}

// cleanExtractPath normalizes an archive entry name to a safe relative path.
// ok is false for entries that represent the archive root itself.
func cleanExtractPath(name string) (rel string, ok bool, err error) {
	n := strings.ReplaceAll(name, "\\", "/")
	n = path.Clean(n)
	if n == "." || n == "" {
		return "", false, nil
	}
	if strings.HasPrefix(n, "/") || n == ".." || strings.HasPrefix(n, "../") ||
		strings.ContainsRune(n, 0) || (len(n) >= 2 && n[1] == ':') ||
		hasUnsafeWindowsSegment(n) {
		return "", false, ErrArchiveUnsafeEntry
	}
	return n, true, nil
}

// hasUnsafeWindowsSegment rejects the path components that Windows would
// mis-handle on extraction, regardless of the host OS: device names (CON, PRN,
// AUX, NUL, COM1-9, LPT1-9 — with or without an extension, case-insensitively;
// COM0/LPT0 are reserved too on some Windows builds) and components ending in
// a space or a dot, which Windows silently strips.
func hasUnsafeWindowsSegment(rel string) bool {
	for _, seg := range strings.Split(rel, "/") {
		if seg == "" {
			continue
		}
		if strings.HasSuffix(seg, " ") || strings.HasSuffix(seg, ".") {
			return true
		}
		base := seg
		if i := strings.IndexByte(base, '.'); i >= 0 {
			base = base[:i]
		}
		if isWindowsReservedDeviceName(base) {
			return true
		}
	}
	return false
}

func isWindowsReservedDeviceName(seg string) bool {
	upper := strings.ToUpper(strings.TrimRight(seg, " "))
	switch upper {
	case "CON", "PRN", "AUX", "NUL", "CONIN$", "CONOUT$":
		return true
	}
	if len(upper) == 4 && (strings.HasPrefix(upper, "COM") || strings.HasPrefix(upper, "LPT")) {
		c := upper[3]
		return (c >= '0' && c <= '9')
	}
	return false
}

func (s *extractState) countEntry() error {
	s.entries++
	if s.entries > s.limits.MaxEntries {
		return ErrArchiveExtractLimit
	}
	return nil
}

func (s *extractState) ensureDir(rel string) error {
	if err := s.countEntry(); err != nil {
		return err
	}
	return os.MkdirAll(filepath.Join(s.dest, filepath.FromSlash(rel)), 0o755)
}

func (s *extractState) writeFile(rel string, r io.Reader) (retErr error) {
	if err := s.countEntry(); err != nil {
		return err
	}
	target := filepath.Join(s.dest, filepath.FromSlash(rel))
	if err := os.MkdirAll(filepath.Dir(target), 0o755); err != nil {
		return err
	}
	f, err := os.OpenFile(target, os.O_CREATE|os.O_WRONLY|os.O_TRUNC, 0o644) //nolint:gosec // extracted files are ordinary user-readable files
	if err != nil {
		return err
	}
	defer func() {
		if cerr := f.Close(); retErr == nil {
			retErr = cerr
		}
	}()
	allowed := s.limits.MaxFileBytes
	if remain := s.limits.MaxTotalBytes - s.bytes; remain < allowed {
		allowed = remain
	}
	if allowed < 0 {
		allowed = 0
	}
	n, err := io.Copy(f, io.LimitReader(r, allowed+1))
	if err != nil {
		return err
	}
	if n > allowed {
		return ErrArchiveExtractLimit
	}
	s.bytes += n
	s.files++
	return nil
}

func extractZip(absPath string, st *extractState) error {
	zr, err := zip.OpenReader(absPath)
	if err != nil {
		return err
	}
	defer func() { _ = zr.Close() }()
	for _, f := range zr.File {
		if f.Mode()&os.ModeSymlink != 0 {
			continue
		}
		rel, ok, err := cleanExtractPath(f.Name)
		if err != nil {
			return err
		}
		if !ok {
			continue
		}
		if f.FileInfo().IsDir() {
			if derr := st.ensureDir(rel); derr != nil {
				return derr
			}
			continue
		}
		if f.Flags&0x1 != 0 {
			return ErrArchiveEncrypted
		}
		rc, err := f.Open()
		if err != nil {
			return err
		}
		err = st.writeFile(rel, rc)
		_ = rc.Close()
		if err != nil {
			return err
		}
	}
	return nil
}

func extractTar(absPath, format string, st *extractState) error {
	tr, closer, err := openTarReader(absPath, format)
	if err != nil {
		return err
	}
	defer func() { _ = closer.Close() }()
	for {
		hdr, err := tr.Next()
		if errors.Is(err, io.EOF) {
			return nil
		}
		if err != nil {
			return err
		}
		rel, ok, err := cleanExtractPath(hdr.Name)
		if err != nil {
			return err
		}
		if !ok {
			continue
		}
		if hdr.Typeflag == tar.TypeDir {
			if derr := st.ensureDir(rel); derr != nil {
				return derr
			}
			continue
		}
		if !isTarFile(hdr) {
			continue
		}
		if derr := st.writeFile(rel, tr); derr != nil {
			return derr
		}
	}
}

func extractRar(absPath string, st *extractState) error {
	rc, err := rardecode.OpenReader(absPath)
	if err != nil {
		return mapRarError(err)
	}
	defer func() { _ = rc.Close() }()
	for {
		hdr, err := rc.Next()
		if errors.Is(err, io.EOF) {
			return nil
		}
		if err != nil {
			return mapRarError(err)
		}
		rel, ok, err := cleanExtractPath(hdr.Name)
		if err != nil {
			return err
		}
		if !ok {
			continue
		}
		if hdr.IsDir {
			if derr := st.ensureDir(rel); derr != nil {
				return derr
			}
			continue
		}
		if hdr.Encrypted {
			return ErrArchiveEncrypted
		}
		if hdr.Mode()&os.ModeSymlink != 0 {
			continue
		}
		if derr := st.writeFile(rel, rc); derr != nil {
			return derr
		}
	}
}

func extractSevenZip(absPath string, st *extractState) error {
	zr, err := sevenzip.OpenReader(absPath)
	if err != nil {
		return mapSevenZipError(err)
	}
	defer func() { _ = zr.Close() }()
	for _, f := range zr.File {
		if f.Mode()&os.ModeSymlink != 0 {
			continue
		}
		rel, ok, err := cleanExtractPath(f.Name)
		if err != nil {
			return err
		}
		if !ok {
			continue
		}
		if f.FileInfo().IsDir() {
			if derr := st.ensureDir(rel); derr != nil {
				return derr
			}
			continue
		}
		rc, err := f.Open()
		if err != nil {
			return mapSevenZipError(err)
		}
		err = st.writeFile(rel, rc)
		_ = rc.Close()
		if err != nil {
			return err
		}
	}
	return nil
}
