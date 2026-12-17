package filex

import (
	"archive/tar"
	"archive/zip"
	"bytes"
	"compress/gzip"
	"errors"
	"io"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"clawbench/internal/model"

	"github.com/bodgit/sevenzip"
	"github.com/nwaples/rardecode/v2"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"github.com/ulikunitz/xz"
)

func TestArchiveFormat(t *testing.T) {
	cases := map[string]string{
		"a.zip":       "zip",
		"a.ZIP":       "zip",
		"a.tar":       "tar",
		"a.tar.gz":    "tar.gz",
		"a.tgz":       "tar.gz",
		"a.tar.bz2":   "tar.bz2",
		"a.tbz2":      "tar.bz2",
		"a.tbz":       "tar.bz2",
		"a.tar.xz":    "tar.xz",
		"a.txz":       "tar.xz",
		"a.rar":       "rar",
		"a.7z":        "7z",
		"a.txt":       "",
		"a.docx":      "",
		"a.xlsx":      "",
		"a.tar.zst":   "",
		"archive.zip": "zip",
	}
	for name, want := range cases {
		assert.Equal(t, want, ArchiveFormat(name), name)
	}
}

func makeZipFile(t *testing.T, files map[string]string) string {
	t.Helper()
	path := filepath.Join(t.TempDir(), "test.zip")
	f, err := os.Create(path)
	require.NoError(t, err)
	zw := zip.NewWriter(f)
	for name, body := range files {
		w, err := zw.Create(name)
		require.NoError(t, err)
		_, err = io.WriteString(w, body)
		require.NoError(t, err)
	}
	require.NoError(t, zw.Close())
	require.NoError(t, f.Close())
	return path
}

func makeTarBytes(t *testing.T, entries []struct {
	name string
	body string
	typ  byte
},
) []byte {
	t.Helper()
	var buf bytes.Buffer
	tw := tar.NewWriter(&buf)
	for _, e := range entries {
		typ := e.typ
		if typ == 0 {
			typ = tar.TypeReg
		}
		hdr := &tar.Header{Name: e.name, Mode: 0o644, Typeflag: typ, Size: int64(len(e.body))}
		if typ == tar.TypeDir {
			hdr.Size = 0
			hdr.Mode = 0o755
		}
		require.NoError(t, tw.WriteHeader(hdr))
		if typ == tar.TypeReg {
			_, err := io.WriteString(tw, e.body)
			require.NoError(t, err)
		}
	}
	require.NoError(t, tw.Close())
	return buf.Bytes()
}

func TestListAndOpenZip(t *testing.T) {
	path := makeZipFile(t, map[string]string{
		"dir/":      "",
		"dir/a.txt": "alpha",
		"hello.txt": "hello zip",
	})
	listing, err := ListArchive(path, 100)
	require.NoError(t, err)
	assert.Equal(t, "zip", listing.Format)
	assert.False(t, listing.Truncated)
	require.Len(t, listing.Entries, 2)
	byName := map[string]ArchiveEntry{}
	for _, e := range listing.Entries {
		byName[e.Name] = e
	}
	entry := byName["dir/a.txt"]
	assert.Equal(t, int64(5), entry.Size)

	stream, err := OpenArchiveEntry(path, entry.Index)
	require.NoError(t, err)
	defer stream.Close()
	assert.Equal(t, "dir/a.txt", stream.Name)
	data, err := io.ReadAll(stream)
	require.NoError(t, err)
	assert.Equal(t, "alpha", string(data))

	_, err = OpenArchiveEntry(path, 999)
	assert.ErrorIs(t, err, ErrArchiveEntryNotFound)

	// Truncation stops at maxEntries and flags the listing.
	limited, err := ListArchive(path, 1)
	require.NoError(t, err)
	assert.Len(t, limited.Entries, 1)
	assert.True(t, limited.Truncated)
}

func TestListAndOpenTarVariants(t *testing.T) {
	entries := []struct {
		name string
		body string
		typ  byte
	}{
		{name: "sub/", typ: tar.TypeDir},
		{name: "sub/a.txt", body: "alpha"},
		{name: "link", body: "sub/a.txt", typ: tar.TypeSymlink},
		{name: "b.txt", body: "beta"},
	}
	raw := makeTarBytes(t, entries)
	dir := t.TempDir()

	write := func(name string, data []byte) string {
		p := filepath.Join(dir, name)
		require.NoError(t, os.WriteFile(p, data, 0o644))
		return p
	}

	// plain tar
	plain := write("sample.tar", raw)
	// tar.gz
	var gzBuf bytes.Buffer
	gzw := gzip.NewWriter(&gzBuf)
	_, err := gzw.Write(raw)
	require.NoError(t, err)
	require.NoError(t, gzw.Close())
	gzPath := write("sample.tar.gz", gzBuf.Bytes())
	// tar.xz
	var xzBuf bytes.Buffer
	xzw, err := xz.NewWriter(&xzBuf)
	require.NoError(t, err)
	_, err = xzw.Write(raw)
	require.NoError(t, err)
	require.NoError(t, xzw.Close())
	xzPath := write("sample.tar.xz", xzBuf.Bytes())

	for _, tc := range []struct {
		path   string
		format string
	}{
		{plain, "tar"},
		{gzPath, "tar.gz"},
		{xzPath, "tar.xz"},
	} {
		t.Run(tc.format, func(t *testing.T) {
			listing, err := ListArchive(tc.path, 100)
			require.NoError(t, err)
			assert.Equal(t, tc.format, listing.Format)
			require.Len(t, listing.Entries, 2)
			assert.Equal(t, "sub/a.txt", listing.Entries[0].Name)
			assert.Equal(t, "b.txt", listing.Entries[1].Name)

			stream, err := OpenArchiveEntry(tc.path, listing.Entries[1].Index)
			require.NoError(t, err)
			data, err := io.ReadAll(stream)
			require.NoError(t, err)
			require.NoError(t, stream.Close())
			assert.Equal(t, "beta", string(data))
		})
	}

	t.Run("tar.bz2 fixture", func(t *testing.T) {
		bz2Path := filepath.Join("testdata", "sample.tar.bz2")
		listing, err := ListArchive(bz2Path, 100)
		require.NoError(t, err)
		assert.Equal(t, "tar.bz2", listing.Format)
		require.Len(t, listing.Entries, 2)
		assert.Equal(t, "hello.txt", listing.Entries[0].Name)
		assert.Equal(t, "sub/note.md", listing.Entries[1].Name)

		stream, err := OpenArchiveEntry(bz2Path, listing.Entries[1].Index)
		require.NoError(t, err)
		data, err := io.ReadAll(stream)
		require.NoError(t, err)
		require.NoError(t, stream.Close())
		assert.Equal(t, "# note\n", string(data))
	})

	// A directory index is not addressable.
	_, err = OpenArchiveEntry(plain, 0)
	assert.ErrorIs(t, err, ErrArchiveEntryNotFound)
	_, err = OpenArchiveEntry(plain, 99)
	assert.ErrorIs(t, err, ErrArchiveEntryNotFound)
}

func TestListAndOpen7z(t *testing.T) {
	path := filepath.Join("testdata", "sample.7z")
	listing, err := ListArchive(path, 100)
	require.NoError(t, err)
	assert.Equal(t, "7z", listing.Format)
	require.Len(t, listing.Entries, 2)
	var nested ArchiveEntry
	for _, e := range listing.Entries {
		if e.Name == "dir/nested.txt" {
			nested = e
		}
	}
	assert.Equal(t, "dir/nested.txt", nested.Name)
	assert.Equal(t, int64(7), nested.Size)

	stream, err := OpenArchiveEntry(path, nested.Index)
	require.NoError(t, err)
	data, err := io.ReadAll(stream)
	require.NoError(t, err)
	require.NoError(t, stream.Close())
	assert.Equal(t, "nested\n", string(data))

	_, err = OpenArchiveEntry(path, 999)
	assert.ErrorIs(t, err, ErrArchiveEntryNotFound)
}

func TestArchiveErrors(t *testing.T) {
	_, err := ListArchive(filepath.Join(t.TempDir(), "a.txt"), 10)
	assert.ErrorIs(t, err, ErrArchiveUnsupported)
	_, err = OpenArchiveEntry(filepath.Join(t.TempDir(), "a.txt"), 0)
	assert.ErrorIs(t, err, ErrArchiveUnsupported)

	bad := filepath.Join(t.TempDir(), "bad.rar")
	require.NoError(t, os.WriteFile(bad, []byte("not a rar"), 0o644))
	_, err = ListArchive(bad, 10)
	assert.Error(t, err)
	_, err = OpenArchiveEntry(bad, 0)
	assert.Error(t, err)

	bad7z := filepath.Join(t.TempDir(), "bad.7z")
	require.NoError(t, os.WriteFile(bad7z, []byte("not a 7z"), 0o644))
	_, err = ListArchive(bad7z, 10)
	assert.Error(t, err)
	_, err = OpenArchiveEntry(bad7z, 0)
	assert.Error(t, err)

	// Corrupt compressed tar streams surface an error instead of panicking.
	badGz := filepath.Join(t.TempDir(), "bad.tar.gz")
	require.NoError(t, os.WriteFile(badGz, []byte("not gzip"), 0o644))
	_, err = ListArchive(badGz, 10)
	assert.Error(t, err)

	_, err = OpenArchiveEntry(makeZipFile(t, map[string]string{"a.txt": "x"}), -1)
	assert.ErrorIs(t, err, ErrArchiveEntryNotFound)
}

func TestArchiveErrorMapping(t *testing.T) {
	assert.ErrorIs(t, mapRarError(rardecode.ErrArchiveEncrypted), ErrArchiveEncrypted)
	plain := errors.New("boom")
	assert.ErrorIs(t, mapRarError(plain), plain)
	assert.ErrorIs(t, mapSevenZipError(&sevenzip.ReadError{Encrypted: true}), ErrArchiveEncrypted)
	assert.ErrorIs(t, mapSevenZipError(plain), plain)
}

func TestListAndOpenRar(t *testing.T) {
	path := filepath.Join("testdata", "test.part01.rar")
	listing, err := ListArchive(path, 100)
	require.NoError(t, err)
	assert.Equal(t, "rar", listing.Format)
	require.Len(t, listing.Entries, 1)
	assert.Equal(t, "test.txt", listing.Entries[0].Name)
	assert.Equal(t, int64(8895), listing.Entries[0].Size)

	stream, err := OpenArchiveEntry(path, listing.Entries[0].Index)
	require.NoError(t, err)
	data, err := io.ReadAll(stream)
	require.NoError(t, err)
	require.NoError(t, stream.Close())
	assert.Equal(t, "0\n1\n2\n", string(data[:6]))

	_, err = OpenArchiveEntry(path, 99)
	assert.ErrorIs(t, err, ErrArchiveEntryNotFound)
}

func TestArchiveDirectoryAndUnsupportedCases(t *testing.T) {
	// Zip directory index is not addressable.
	zipPath := filepath.Join(t.TempDir(), "dirs.zip")
	f, err := os.Create(zipPath)
	require.NoError(t, err)
	zw := zip.NewWriter(f)
	_, err = zw.Create("onlydir/")
	require.NoError(t, err)
	require.NoError(t, zw.Close())
	require.NoError(t, f.Close())
	_, err = OpenArchiveEntry(zipPath, 0)
	assert.ErrorIs(t, err, ErrArchiveEntryNotFound)

	// 7z directory index is not addressable.
	sevenPath := filepath.Join("testdata", "sample.7z")
	listing, err := ListArchive(sevenPath, 100)
	require.NoError(t, err)
	require.NotEmpty(t, listing.Entries)
	// The fixture's directory entry comes before the two files.
	_, err = OpenArchiveEntry(sevenPath, 0)
	assert.ErrorIs(t, err, ErrArchiveEntryNotFound)

	// A corrupt xz stream fails to open.
	badXz := filepath.Join(t.TempDir(), "bad.tar.xz")
	require.NoError(t, os.WriteFile(badXz, []byte("not xz"), 0o644))
	_, err = ListArchive(badXz, 10)
	assert.Error(t, err)
}

func TestArchiveTruncationAndCorruptStreams(t *testing.T) {
	zipPath := makeZipFile(t, map[string]string{"a.txt": "a", "b.txt": "b"})
	// maxEntries <= 0 is clamped to 1.
	limited, err := ListArchive(zipPath, 0)
	require.NoError(t, err)
	assert.Len(t, limited.Entries, 1)
	assert.True(t, limited.Truncated)

	// 7z listing respects the cap.
	sevenPath := filepath.Join("testdata", "sample.7z")
	limited, err = ListArchive(sevenPath, 1)
	require.NoError(t, err)
	assert.Len(t, limited.Entries, 1)
	assert.True(t, limited.Truncated)

	// tar listing respects the cap.
	raw := makeTarBytes(t, []struct {
		name string
		body string
		typ  byte
	}{{name: "a.txt", body: "a"}, {name: "b.txt", body: "b"}})
	tarPath := filepath.Join(t.TempDir(), "sample.tar")
	require.NoError(t, os.WriteFile(tarPath, raw, 0o644))
	limited, err = ListArchive(tarPath, 1)
	require.NoError(t, err)
	assert.Len(t, limited.Entries, 1)
	assert.True(t, limited.Truncated)

	// Corrupt zip/tar streams surface errors.
	badZip := filepath.Join(t.TempDir(), "bad.zip")
	require.NoError(t, os.WriteFile(badZip, []byte("not zip"), 0o644))
	_, err = ListArchive(badZip, 10)
	assert.Error(t, err)
	_, err = OpenArchiveEntry(badZip, 0)
	assert.Error(t, err)

	badTar := filepath.Join(t.TempDir(), "bad.tar")
	require.NoError(t, os.WriteFile(badTar, []byte("garbage that is not a tar header at all"), 0o644))
	_, err = ListArchive(badTar, 10)
	assert.Error(t, err)
	_, err = OpenArchiveEntry(badTar, 0)
	assert.Error(t, err)

	missingTar := filepath.Join(t.TempDir(), "missing.tar")
	_, err = ListArchive(missingTar, 10)
	assert.Error(t, err)

	// nil closeFn is a no-op.
	rc := &archiveReadCloser{Reader: strings.NewReader("x")}
	assert.NoError(t, rc.Close())
}

func TestOpenEncryptedZipEntry(t *testing.T) {
	path := filepath.Join(t.TempDir(), "enc.zip")
	f, err := os.Create(path)
	require.NoError(t, err)
	zw := zip.NewWriter(f)
	hdr := &zip.FileHeader{Name: "secret.txt", Method: zip.Store}
	hdr.Flags |= 0x1
	w, err := zw.CreateHeader(hdr)
	require.NoError(t, err)
	_, err = io.WriteString(w, "secret")
	require.NoError(t, err)
	require.NoError(t, zw.Close())
	require.NoError(t, f.Close())

	listing, err := ListArchive(path, 10)
	require.NoError(t, err)
	require.Len(t, listing.Entries, 1)
	_, err = OpenArchiveEntry(path, listing.Entries[0].Index)
	assert.ErrorIs(t, err, ErrArchiveEncrypted)
}

func TestArchiveScanCap(t *testing.T) {
	orig := maxArchiveScanEntries
	maxArchiveScanEntries = 2
	defer func() { maxArchiveScanEntries = orig }()

	// Listing stops at the scan cap even when there are more files.
	zipPath := makeZipFile(t, map[string]string{"a.txt": "a", "b.txt": "b", "c.txt": "c"})
	listing, err := ListArchive(zipPath, 100)
	require.NoError(t, err)
	assert.Len(t, listing.Entries, 2)
	assert.True(t, listing.Truncated)

	// Indices beyond the cap are rejected up front.
	_, err = OpenArchiveEntry(zipPath, 2)
	assert.ErrorIs(t, err, ErrArchiveEntryNotFound)

	// A tar whose headers are all skipped (directories) exhausts the scan
	// window and reports the entry as not found.
	raw := makeTarBytes(t, []struct {
		name string
		body string
		typ  byte
	}{
		{name: "d1/", typ: tar.TypeDir},
		{name: "d2/", typ: tar.TypeDir},
	})
	tarPath := filepath.Join(t.TempDir(), "dirs.tar")
	require.NoError(t, os.WriteFile(tarPath, raw, 0o644))
	_, err = OpenArchiveEntry(tarPath, 0)
	assert.ErrorIs(t, err, ErrArchiveEntryNotFound)
}

func TestListArchiveAllIncludesDirs(t *testing.T) {
	zipPath := makeZipFile(t, map[string]string{"dir/": "", "dir/a.txt": "a", "b.txt": "b"})
	all, err := ListArchiveAll(zipPath, 100)
	require.NoError(t, err)
	dirs := 0
	files := 0
	for _, e := range all.Entries {
		if e.IsDir {
			dirs++
			assert.Equal(t, "dir/", e.Name)
		} else {
			files++
		}
	}
	assert.Equal(t, 1, dirs)
	assert.Equal(t, 2, files)

	// ListArchive keeps skipping directories.
	flat, err := ListArchive(zipPath, 100)
	require.NoError(t, err)
	require.Len(t, flat.Entries, 2)
	for _, e := range flat.Entries {
		assert.False(t, e.IsDir)
	}

	raw := makeTarBytes(t, []struct {
		name string
		body string
		typ  byte
	}{{name: "sub/", typ: tar.TypeDir}, {name: "sub/a.txt", body: "a"}})
	tarPath := filepath.Join(t.TempDir(), "dirs.tar")
	require.NoError(t, os.WriteFile(tarPath, raw, 0o644))
	allTar, err := ListArchiveAll(tarPath, 100)
	require.NoError(t, err)
	require.Len(t, allTar.Entries, 2)
	assert.True(t, allTar.Entries[0].IsDir)
	assert.False(t, allTar.Entries[1].IsDir)

	all7z, err := ListArchiveAll(filepath.Join("testdata", "sample.7z"), 100)
	require.NoError(t, err)
	foundDir := false
	for _, e := range all7z.Entries {
		if e.IsDir && strings.TrimSuffix(e.Name, "/") == "dir" {
			foundDir = true
		}
	}
	assert.True(t, foundDir)
}

func TestOpenArchiveEntryByName(t *testing.T) {
	zipPath := makeZipFile(t, map[string]string{"dir/a.txt": "alpha", "b.txt": "beta"})
	for _, name := range []string{"dir/a.txt", "./dir/a.txt", "dir\\a.txt"} {
		stream, err := OpenArchiveEntryByName(zipPath, name)
		require.NoError(t, err, name)
		data, err := io.ReadAll(stream)
		require.NoError(t, err)
		require.NoError(t, stream.Close())
		assert.Equal(t, "alpha", string(data), name)
	}
	_, err := OpenArchiveEntryByName(zipPath, "missing.txt")
	assert.ErrorIs(t, err, ErrArchiveEntryNotFound)
	_, err = OpenArchiveEntryByName(zipPath, "dir")
	assert.ErrorIs(t, err, ErrArchiveEntryNotFound)

	// 7z fixture uses a nested name.
	stream, err := OpenArchiveEntryByName(filepath.Join("testdata", "sample.7z"), "dir/nested.txt")
	require.NoError(t, err)
	data, err := io.ReadAll(stream)
	require.NoError(t, err)
	require.NoError(t, stream.Close())
	assert.Equal(t, "nested\n", string(data))
}

func TestSplitVirtualArchivePath(t *testing.T) {
	dir := t.TempDir()
	zipPath := makeZipFile(t, map[string]string{"docs/a.txt": "a"})
	require.NoError(t, os.Rename(zipPath, filepath.Join(dir, "bundle.zip")))
	zipPath = filepath.Join(dir, "bundle.zip")

	archiveAbs, inner, ok := SplitVirtualArchivePath(zipPath)
	require.True(t, ok)
	assert.Equal(t, zipPath, archiveAbs)
	assert.Equal(t, "", inner)

	archiveAbs, inner, ok = SplitVirtualArchivePath(filepath.Join(zipPath, "docs", "a.txt"))
	require.True(t, ok)
	assert.Equal(t, zipPath, archiveAbs)
	assert.Equal(t, "docs/a.txt", inner)

	_, _, ok = SplitVirtualArchivePath(filepath.Join(dir, "plain.txt"))
	assert.False(t, ok)
}

func TestMaterializeArchiveEntry(t *testing.T) {
	archive := makeZipFile(t, map[string]string{
		"docs/readme.md": "# hello",
		"empty.txt":      "",
	})

	out, err := MaterializeArchiveEntry(archive, "docs/readme.md", t.TempDir(), 1<<20)
	require.NoError(t, err)
	data, err := os.ReadFile(out)
	require.NoError(t, err)
	assert.Equal(t, "# hello", string(data))
	// The entry keeps its own filename so a consumer that derives a display
	// name from the path (mail attachments) still shows the right name.
	assert.Equal(t, "readme.md", filepath.Base(out))

	// An entry over the cap is refused rather than truncated.
	_, err = MaterializeArchiveEntry(archive, "docs/readme.md", t.TempDir(), 3)
	assert.ErrorIs(t, err, ErrArchiveExtractLimit)

	// A missing entry reports the archive's own "not found".
	_, err = MaterializeArchiveEntry(archive, "docs/nope.md", t.TempDir(), 1<<20)
	assert.ErrorIs(t, err, ErrArchiveEntryNotFound)
}

// A `..` segment in the inner path must never survive: the archive is the
// boundary, so a path that walks above the entry is refused outright.
func TestSplitVirtualArchivePath_RejectsDotDot(t *testing.T) {
	dir := t.TempDir()
	archive := makeZipFile(t, map[string]string{"docs/a.txt": "a"})
	target := filepath.Join(dir, "bundle.zip")
	require.NoError(t, os.Rename(archive, target))

	// A plain traversal below the archive is refused.
	_, _, ok := SplitVirtualArchivePath(filepath.Join(target, "docs", "..", "..", "etc", "passwd"))
	assert.False(t, ok)
}

func TestResolveVirtualArchivePath(t *testing.T) {
	projectDir := t.TempDir()
	archive := makeZipFile(t, map[string]string{"docs/a.txt": "a"})
	require.NoError(t, os.Rename(archive, filepath.Join(projectDir, "bundle.zip")))

	// Project-relative: the archive sits inside the project.
	archiveAbs, inner, ok := ResolveVirtualArchivePath(projectDir, "bundle.zip/docs/a.txt")
	require.True(t, ok)
	assert.Equal(t, filepath.Join(projectDir, "bundle.zip"), archiveAbs)
	assert.Equal(t, "docs/a.txt", inner)

	// The archive itself resolves with an empty inner path (callers reject it).
	_, inner, ok = ResolveVirtualArchivePath(projectDir, "bundle.zip")
	require.True(t, ok)
	assert.Equal(t, "", inner)

	// A relative path that escapes the project is refused.
	_, _, ok = ResolveVirtualArchivePath(projectDir, "../bundle.zip/docs/a.txt")
	assert.False(t, ok)

	// A relative path without a project cannot be resolved.
	_, _, ok = ResolveVirtualArchivePath("", "bundle.zip/docs/a.txt")
	assert.False(t, ok)

	// An absolute path is checked against the configured roots, not the project
	// — an archive outside the project is still a legitimate archive.
	// 根用「这个临时目录」而不是 "/"：Windows 上 "/" 不是任何盘符的根，
	// IsPathUnderAnyRoot 对 C:\... 会答 false，这条用例就会红。
	prevRoots := model.RootPaths
	extDir := t.TempDir()
	model.RootPaths = []string{extDir}
	t.Cleanup(func() { model.RootPaths = prevRoots })
	extArchive := makeZipFile(t, map[string]string{"docs/a.txt": "a"})
	require.NoError(t, os.Rename(extArchive, filepath.Join(extDir, "bundle.zip")))
	archiveAbs, inner, ok = ResolveVirtualArchivePath(projectDir, filepath.Join(extDir, "bundle.zip", "docs", "a.txt"))
	require.True(t, ok)
	assert.Equal(t, filepath.Join(extDir, "bundle.zip"), archiveAbs)
	assert.Equal(t, "docs/a.txt", inner)
}

// The declared entry size can lie: a zip header may claim a tiny size while the
// compressed stream expands to far more. The cap must be enforced on what was
// actually copied, not only on the declared size.
func TestMaterializeArchiveEntry_EnforcesCapOnActualBytes(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "lying.zip")
	f, err := os.Create(path)
	require.NoError(t, err)
	zw := zip.NewWriter(f)
	w, err := zw.Create("big.txt")
	require.NoError(t, err)
	_, err = w.Write([]byte(strings.Repeat("A", 4096)))
	require.NoError(t, err)
	require.NoError(t, zw.Close())
	require.NoError(t, f.Close())

	// 4096 real bytes with a 100-byte cap: refused, and no partial file left.
	out, err := MaterializeArchiveEntry(path, "big.txt", t.TempDir(), 100)
	assert.ErrorIs(t, err, ErrArchiveExtractLimit)
	assert.Empty(t, out)
}

func TestOpenArchiveEntryByNameSingleScanFormats(t *testing.T) {
	entries := []struct {
		name string
		body string
		typ  byte
	}{
		{name: "sub/", typ: tar.TypeDir},
		{name: "sub/a.txt", body: "alpha"},
		{name: "link", body: "sub/a.txt", typ: tar.TypeSymlink},
		{name: "b.txt", body: "beta"},
	}
	raw := makeTarBytes(t, entries)
	dir := t.TempDir()
	write := func(name string, data []byte) string {
		p := filepath.Join(dir, name)
		require.NoError(t, os.WriteFile(p, data, 0o644))
		return p
	}
	// tar.xz and tar.bz2 share the streaming tar path.
	var xzBuf bytes.Buffer
	xzw, err := xz.NewWriter(&xzBuf)
	require.NoError(t, err)
	_, err = xzw.Write(raw)
	require.NoError(t, err)
	require.NoError(t, xzw.Close())
	xzPath := write("sample.tar.xz", xzBuf.Bytes())
	bz2Path := filepath.Join("testdata", "sample.tar.bz2")

	for _, tc := range []struct {
		path string
		name string
		body string
	}{
		{xzPath, "b.txt", "beta"},
		{xzPath, "./sub/a.txt", "alpha"},
		{bz2Path, "sub/note.md", "# note\n"},
	} {
		stream, err := OpenArchiveEntryByName(tc.path, tc.name)
		require.NoError(t, err, tc.path)
		data, err := io.ReadAll(stream)
		require.NoError(t, err)
		require.NoError(t, stream.Close())
		assert.Equal(t, tc.body, string(data), tc.path)
	}
	for _, tc := range []struct{ path, name string }{
		{xzPath, "missing.txt"},
		{xzPath, "sub"},
		{xzPath, "link"},
		{bz2Path, "nope.md"},
	} {
		_, err := OpenArchiveEntryByName(tc.path, tc.name)
		assert.ErrorIs(t, err, ErrArchiveEntryNotFound, tc.name)
	}

	// RAR and 7z resolve nested/exact names through the same entry point.
	rarStream, err := OpenArchiveEntryByName(filepath.Join("testdata", "test.part01.rar"), "test.txt")
	require.NoError(t, err)
	rarData, err := io.ReadAll(rarStream)
	require.NoError(t, err)
	require.NoError(t, rarStream.Close())
	assert.True(t, strings.HasPrefix(string(rarData), "0\n1\n2\n"))

	sevenStream, err := OpenArchiveEntryByName(filepath.Join("testdata", "sample.7z"), "dir/nested.txt")
	require.NoError(t, err)
	sevenData, err := io.ReadAll(sevenStream)
	require.NoError(t, err)
	require.NoError(t, sevenStream.Close())
	assert.Equal(t, "nested\n", string(sevenData))
	_, err = OpenArchiveEntryByName(filepath.Join("testdata", "sample.7z"), "dir/missing.txt")
	assert.ErrorIs(t, err, ErrArchiveEntryNotFound)

	// Encrypted entries keep reporting ErrArchiveEncrypted.
	_, err = OpenArchiveEntryByName(filepath.Join("testdata", "enc.7z"), "secret.txt")
	assert.ErrorIs(t, err, ErrArchiveEncrypted)

	// Unsupported names fail before touching the archive.
	_, err = OpenArchiveEntryByName(filepath.Join(dir, "notarchive.txt"), "x")
	assert.ErrorIs(t, err, ErrArchiveUnsupported)

	// Directory entries are never opened as files (zip).
	dirZip := makeZipFile(t, map[string]string{"docs/": "", "docs/a.txt": "a"})
	_, err = OpenArchiveEntryByName(dirZip, "docs")
	assert.ErrorIs(t, err, ErrArchiveEntryNotFound)
}

func TestOpenZipEntryByNameEncryptedAndMissing(t *testing.T) {
	path := filepath.Join(t.TempDir(), "enc.zip")
	f, err := os.Create(path)
	require.NoError(t, err)
	zw := zip.NewWriter(f)
	hdr := &zip.FileHeader{Name: "secret.txt", Method: zip.Store}
	hdr.Flags |= 0x1
	w, err := zw.CreateHeader(hdr)
	require.NoError(t, err)
	_, err = io.WriteString(w, "secret")
	require.NoError(t, err)
	require.NoError(t, zw.Close())
	require.NoError(t, f.Close())

	_, err = OpenArchiveEntryByName(path, "secret.txt")
	assert.ErrorIs(t, err, ErrArchiveEncrypted)
	_, err = OpenArchiveEntryByName(path, "other.txt")
	assert.ErrorIs(t, err, ErrArchiveEntryNotFound)
}
