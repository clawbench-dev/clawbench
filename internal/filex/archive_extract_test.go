package filex

import (
	"archive/tar"
	"archive/zip"
	"compress/gzip"
	"errors"
	"io"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func makeZipWithSymlink(t *testing.T, path string) {
	t.Helper()
	f, err := os.Create(path)
	require.NoError(t, err)
	zw := zip.NewWriter(f)
	add := func(name, body string) {
		w, err := zw.Create(name)
		require.NoError(t, err)
		_, err = io.WriteString(w, body)
		require.NoError(t, err)
	}
	add("dir/hello.txt", "hello")
	add("中文.txt", "中文内容")
	_, err = zw.Create("empty/")
	require.NoError(t, err)
	hdr := &zip.FileHeader{Name: "link.txt", Method: zip.Store}
	hdr.SetMode(os.ModeSymlink | 0o777)
	w, err := zw.CreateHeader(hdr)
	require.NoError(t, err)
	_, err = io.WriteString(w, "../outside.txt")
	require.NoError(t, err)
	require.NoError(t, zw.Close())
	require.NoError(t, f.Close())
}

func TestExtractZip(t *testing.T) {
	dir := t.TempDir()
	archive := filepath.Join(dir, "bundle.zip")
	makeZipWithSymlink(t, archive)
	dest := filepath.Join(dir, "out")

	result, err := ExtractArchive(archive, dest, ExtractLimits{})
	require.NoError(t, err)
	assert.Equal(t, 2, result.Files)
	assert.Equal(t, int64(len("hello")+len("中文内容")), result.Bytes)

	data, err := os.ReadFile(filepath.Join(dest, "dir", "hello.txt"))
	require.NoError(t, err)
	assert.Equal(t, "hello", string(data))
	data, err = os.ReadFile(filepath.Join(dest, "中文.txt"))
	require.NoError(t, err)
	assert.Equal(t, "中文内容", string(data))
	info, err := os.Stat(filepath.Join(dest, "empty"))
	require.NoError(t, err)
	assert.True(t, info.IsDir())
	_, err = os.Lstat(filepath.Join(dest, "link.txt"))
	assert.True(t, os.IsNotExist(err), "symlink entries must be skipped")
}

func TestExtractTarVariants(t *testing.T) {
	raw := makeTarBytes(t, []struct {
		name string
		body string
		typ  byte
	}{
		{name: "sub/", typ: tar.TypeDir},
		{name: "sub/a.txt", body: "alpha"},
		{name: "b.txt", body: "beta"},
		{name: "link", body: "sub/a.txt", typ: tar.TypeSymlink},
	})
	dir := t.TempDir()
	plain := filepath.Join(dir, "sample.tar")
	require.NoError(t, os.WriteFile(plain, raw, 0o644))
	dest := filepath.Join(dir, "out")
	result, err := ExtractArchive(plain, dest, ExtractLimits{})
	require.NoError(t, err)
	assert.Equal(t, 2, result.Files)
	data, err := os.ReadFile(filepath.Join(dest, "sub", "a.txt"))
	require.NoError(t, err)
	assert.Equal(t, "alpha", string(data))
	_, err = os.Lstat(filepath.Join(dest, "link"))
	assert.True(t, os.IsNotExist(err), "symlink entries must be skipped")

	// tar.gz through the same path.
	gzArchive := filepath.Join(dir, "sample.tar.gz")
	writeTestTarGzForExtract(t, gzArchive, map[string]string{"x/y.txt": "yay"})
	gzDest := filepath.Join(dir, "out-gz")
	result, err = ExtractArchive(gzArchive, gzDest, ExtractLimits{})
	require.NoError(t, err)
	assert.Equal(t, 1, result.Files)
	data, err = os.ReadFile(filepath.Join(gzDest, "x", "y.txt"))
	require.NoError(t, err)
	assert.Equal(t, "yay", string(data))

	// tar.bz2 fixture.
	bz2Dest := filepath.Join(dir, "out-bz2")
	result, err = ExtractArchive(filepath.Join("testdata", "sample.tar.bz2"), bz2Dest, ExtractLimits{})
	require.NoError(t, err)
	assert.Equal(t, 2, result.Files)
	data, err = os.ReadFile(filepath.Join(bz2Dest, "sub", "note.md"))
	require.NoError(t, err)
	assert.Equal(t, "# note\n", string(data))
}

func TestExtract7zAndRar(t *testing.T) {
	dir := t.TempDir()
	dest7z := filepath.Join(dir, "out7z")
	result, err := ExtractArchive(filepath.Join("testdata", "sample.7z"), dest7z, ExtractLimits{})
	require.NoError(t, err)
	assert.Equal(t, 2, result.Files)
	data, err := os.ReadFile(filepath.Join(dest7z, "dir", "nested.txt"))
	require.NoError(t, err)
	assert.Equal(t, "nested\n", string(data))

	destRar := filepath.Join(dir, "outrar")
	result, err = ExtractArchive(filepath.Join("testdata", "test.part01.rar"), destRar, ExtractLimits{})
	require.NoError(t, err)
	assert.Equal(t, 1, result.Files)
	data, err = os.ReadFile(filepath.Join(destRar, "test.txt"))
	require.NoError(t, err)
	assert.True(t, strings.HasPrefix(string(data), "0\n1\n2\n"))
}

func TestCleanExtractPath(t *testing.T) {
	okCases := map[string]string{
		"a.txt":         "a.txt",
		"./a/b.txt":     "a/b.txt",
		"a//b/../c.txt": "a/c.txt",
		`sub\file.txt`:  "sub/file.txt",
	}
	for in, want := range okCases {
		rel, ok, err := cleanExtractPath(in)
		require.NoError(t, err, in)
		assert.True(t, ok, in)
		assert.Equal(t, want, rel, in)
	}
	for _, in := range []string{"", ".", "./"} {
		_, ok, err := cleanExtractPath(in)
		require.NoError(t, err, in)
		assert.False(t, ok, in)
	}
	for _, in := range []string{"../evil.txt", "..", "/abs.txt", "C:/win.txt", `C:\win.txt`, "a\x00b"} {
		_, _, err := cleanExtractPath(in)
		assert.ErrorIs(t, err, ErrArchiveUnsafeEntry, in)
	}
	for _, in := range []string{
		"CON", "con", "CON.txt", "docs/CON.md", "PRN", "AUX.log", "NUL",
		"COM1", "com9.txt", "LPT1", "LPT9.log", "sub/COM3.tar.gz",
		"trailing.", "trailing ", "dir /file.txt", "dir./file.txt",
	} {
		_, _, err := cleanExtractPath(in)
		assert.ErrorIs(t, err, ErrArchiveUnsafeEntry, in)
	}
	// Names that merely contain a reserved word are fine.
	for _, in := range []string{"console.txt", "COM10.txt", "LPT0x.txt", "null.txt", "a.con"} {
		rel, ok, err := cleanExtractPath(in)
		require.NoError(t, err, in)
		assert.True(t, ok, in)
		assert.Equal(t, in, rel, in)
	}
}

func TestExtractUnsafeEntries(t *testing.T) {
	for _, name := range []string{"../evil.txt", "/abs.txt", "C:/win.txt", `..\evil2.txt`, "CON.txt", "dir/foo."} {
		t.Run(name, func(t *testing.T) {
			dir := t.TempDir()
			archive := filepath.Join(dir, "bad.zip")
			f, err := os.Create(archive)
			require.NoError(t, err)
			zw := zip.NewWriter(f)
			w, err := zw.Create(name)
			require.NoError(t, err)
			_, _ = io.WriteString(w, "x")
			require.NoError(t, zw.Close())
			require.NoError(t, f.Close())

			dest := filepath.Join(dir, "out")
			_, err = ExtractArchive(archive, dest, ExtractLimits{})
			assert.ErrorIs(t, err, ErrArchiveUnsafeEntry)
			_, statErr := os.Stat(filepath.Join(dir, "evil.txt"))
			assert.True(t, os.IsNotExist(statErr))
		})
	}

	// Tar with an unsafe entry name is rejected too.
	raw := makeTarBytes(t, []struct {
		name string
		body string
		typ  byte
	}{{name: "../evil.txt", body: "x"}})
	dir := t.TempDir()
	archive := filepath.Join(dir, "bad.tar")
	require.NoError(t, os.WriteFile(archive, raw, 0o644))
	_, err := ExtractArchive(archive, filepath.Join(dir, "out"), ExtractLimits{})
	assert.ErrorIs(t, err, ErrArchiveUnsafeEntry)
}

func TestExtractLimits(t *testing.T) {
	t.Run("entries", func(t *testing.T) {
		archive := makeZipFile(t, map[string]string{"a.txt": "a", "b.txt": "b"})
		_, err := ExtractArchive(archive, filepath.Join(t.TempDir(), "out"), ExtractLimits{MaxEntries: 1})
		assert.ErrorIs(t, err, ErrArchiveExtractLimit)
	})

	t.Run("single file bytes", func(t *testing.T) {
		archive := makeZipFile(t, map[string]string{"a.txt": "12345"})
		_, err := ExtractArchive(archive, filepath.Join(t.TempDir(), "out"), ExtractLimits{MaxFileBytes: 3})
		assert.ErrorIs(t, err, ErrArchiveExtractLimit)
	})

	t.Run("total bytes allows empty files at the boundary", func(t *testing.T) {
		archive := makeZipFile(t, map[string]string{"a.txt": "12345", "empty.txt": ""})
		dest := filepath.Join(t.TempDir(), "out")
		result, err := ExtractArchive(archive, dest, ExtractLimits{MaxTotalBytes: 5, MaxFileBytes: 10})
		require.NoError(t, err)
		assert.Equal(t, 2, result.Files)
		assert.Equal(t, int64(5), result.Bytes)

		archive2 := makeZipFile(t, map[string]string{"a.txt": "12345", "b.txt": "x"})
		_, err = ExtractArchive(archive2, filepath.Join(t.TempDir(), "out2"), ExtractLimits{MaxTotalBytes: 5, MaxFileBytes: 10})
		assert.ErrorIs(t, err, ErrArchiveExtractLimit)
	})

	t.Run("zero limits fall back to defaults", func(t *testing.T) {
		got := normalizeExtractLimits(ExtractLimits{})
		assert.Equal(t, DefaultExtractLimits, got)
	})
}

func TestExtractErrors(t *testing.T) {
	dir := t.TempDir()
	_, err := ExtractArchive(filepath.Join(dir, "a.txt"), filepath.Join(dir, "out"), ExtractLimits{})
	assert.ErrorIs(t, err, ErrArchiveUnsupported)

	// Corrupt streams for every reader.
	for _, name := range []string{"bad.zip", "bad.tar", "bad.tar.gz", "bad.7z", "bad.rar"} {
		p := filepath.Join(dir, name)
		require.NoError(t, os.WriteFile(p, []byte("not an archive"), 0o644))
		_, err := ExtractArchive(p, filepath.Join(dir, "out-"+name), ExtractLimits{})
		assert.Error(t, err, name)
	}

	// Encrypted zip entry.
	enc := filepath.Join(dir, "enc.zip")
	f, err := os.Create(enc)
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
	_, err = ExtractArchive(enc, filepath.Join(dir, "out-enc"), ExtractLimits{})
	assert.ErrorIs(t, err, ErrArchiveEncrypted)

	// A destination that cannot be created surfaces the filesystem error.
	blocker := filepath.Join(dir, "blocker")
	require.NoError(t, os.WriteFile(blocker, []byte("x"), 0o644))
	_, err = ExtractArchive(makeZipFile(t, map[string]string{"a.txt": "a"}), filepath.Join(blocker, "sub"), ExtractLimits{})
	assert.Error(t, err)
	assert.False(t, errors.Is(err, ErrArchiveUnsupported))
}

func writeTestTarGzForExtract(t *testing.T, path string, files map[string]string) {
	t.Helper()
	f, err := os.Create(path)
	require.NoError(t, err)
	gz := gzip.NewWriter(f)
	tw := tar.NewWriter(gz)
	for name, body := range files {
		require.NoError(t, tw.WriteHeader(&tar.Header{Name: name, Mode: 0o644, Size: int64(len(body))}))
		_, err := io.WriteString(tw, body)
		require.NoError(t, err)
	}
	require.NoError(t, tw.Close())
	require.NoError(t, gz.Close())
	require.NoError(t, f.Close())
}

func TestExtractSevenZipLinksAndEncrypted(t *testing.T) {
	dir := t.TempDir()
	dest := filepath.Join(dir, "out-links")
	result, err := ExtractArchive(filepath.Join("testdata", "links.7z"), dest, ExtractLimits{})
	require.NoError(t, err)
	assert.Equal(t, 2, result.Files)
	data, err := os.ReadFile(filepath.Join(dest, "real.txt"))
	require.NoError(t, err)
	assert.Equal(t, "real\n", string(data))
	_, err = os.Lstat(filepath.Join(dest, "link.txt"))
	assert.True(t, os.IsNotExist(err), "7z symlink entries must be skipped")

	_, err = ExtractArchive(filepath.Join("testdata", "enc.7z"), filepath.Join(dir, "out-enc"), ExtractLimits{})
	assert.ErrorIs(t, err, ErrArchiveEncrypted)
}

func TestExtractFilesystemErrors(t *testing.T) {
	t.Run("zip directory blocked by existing file", func(t *testing.T) {
		dir := t.TempDir()
		archive := filepath.Join(dir, "b.zip")
		makeZipWithSymlink(t, archive)
		dest := filepath.Join(dir, "out")
		require.NoError(t, os.MkdirAll(dest, 0o755))
		require.NoError(t, os.WriteFile(filepath.Join(dest, "empty"), []byte("x"), 0o644))
		_, err := ExtractArchive(archive, dest, ExtractLimits{})
		assert.Error(t, err)
	})

	t.Run("zip file blocked by existing directory", func(t *testing.T) {
		dir := t.TempDir()
		archive := makeZipFile(t, map[string]string{"a.txt": "x"})
		dest := filepath.Join(dir, "out")
		require.NoError(t, os.MkdirAll(filepath.Join(dest, "a.txt"), 0o755))
		_, err := ExtractArchive(archive, dest, ExtractLimits{})
		assert.Error(t, err)
	})

	t.Run("zip parent blocked by existing file", func(t *testing.T) {
		dir := t.TempDir()
		archive := makeZipFile(t, map[string]string{"sub/a.txt": "x"})
		dest := filepath.Join(dir, "out")
		require.NoError(t, os.MkdirAll(dest, 0o755))
		require.NoError(t, os.WriteFile(filepath.Join(dest, "sub"), []byte("x"), 0o644))
		_, err := ExtractArchive(archive, dest, ExtractLimits{})
		assert.Error(t, err)
	})

	t.Run("tar directory blocked by existing file", func(t *testing.T) {
		raw := makeTarBytes(t, []struct {
			name string
			body string
			typ  byte
		}{{name: "sub/", typ: tar.TypeDir}, {name: "sub/a.txt", body: "x"}})
		dir := t.TempDir()
		archive := filepath.Join(dir, "a.tar")
		require.NoError(t, os.WriteFile(archive, raw, 0o644))
		dest := filepath.Join(dir, "out")
		require.NoError(t, os.MkdirAll(dest, 0o755))
		require.NoError(t, os.WriteFile(filepath.Join(dest, "sub"), []byte("x"), 0o644))
		_, err := ExtractArchive(archive, dest, ExtractLimits{})
		assert.Error(t, err)
	})

	t.Run("tar file blocked by existing directory", func(t *testing.T) {
		raw := makeTarBytes(t, []struct {
			name string
			body string
			typ  byte
		}{{name: "a.txt", body: "x"}})
		dir := t.TempDir()
		archive := filepath.Join(dir, "a.tar")
		require.NoError(t, os.WriteFile(archive, raw, 0o644))
		dest := filepath.Join(dir, "out")
		require.NoError(t, os.MkdirAll(filepath.Join(dest, "a.txt"), 0o755))
		_, err := ExtractArchive(archive, dest, ExtractLimits{})
		assert.Error(t, err)
	})

	t.Run("7z directory blocked by existing file", func(t *testing.T) {
		dir := t.TempDir()
		dest := filepath.Join(dir, "out")
		require.NoError(t, os.MkdirAll(dest, 0o755))
		require.NoError(t, os.WriteFile(filepath.Join(dest, "dir"), []byte("x"), 0o644))
		_, err := ExtractArchive(filepath.Join("testdata", "sample.7z"), dest, ExtractLimits{})
		assert.Error(t, err)
	})

	t.Run("7z file blocked by existing directory", func(t *testing.T) {
		dir := t.TempDir()
		dest := filepath.Join(dir, "out")
		require.NoError(t, os.MkdirAll(filepath.Join(dest, "hello.txt"), 0o755))
		_, err := ExtractArchive(filepath.Join("testdata", "sample.7z"), dest, ExtractLimits{})
		assert.Error(t, err)
	})
}

func TestExtractRootEntriesSkipped(t *testing.T) {
	// Zip entry "./" is skipped as the archive root.
	dir := t.TempDir()
	zipPath := filepath.Join(dir, "root.zip")
	f, err := os.Create(zipPath)
	require.NoError(t, err)
	zw := zip.NewWriter(f)
	_, err = zw.Create("./")
	require.NoError(t, err)
	w, err := zw.Create("ok.txt")
	require.NoError(t, err)
	_, _ = io.WriteString(w, "ok")
	require.NoError(t, zw.Close())
	require.NoError(t, f.Close())
	dest := filepath.Join(dir, "out")
	result, err := ExtractArchive(zipPath, dest, ExtractLimits{})
	require.NoError(t, err)
	assert.Equal(t, 1, result.Files)

	// Tar root entry "./" is skipped too.
	raw := makeTarBytes(t, []struct {
		name string
		body string
		typ  byte
	}{{name: "./", typ: tar.TypeDir}, {name: "ok.txt", body: "ok"}})
	tarPath := filepath.Join(dir, "root.tar")
	require.NoError(t, os.WriteFile(tarPath, raw, 0o644))
	dest2 := filepath.Join(dir, "out2")
	result, err = ExtractArchive(tarPath, dest2, ExtractLimits{})
	require.NoError(t, err)
	assert.Equal(t, 1, result.Files)
}

type failingReader struct{}

func (failingReader) Read([]byte) (int, error) { return 0, errors.New("read failed") }

func TestExtractWriteFileDirect(t *testing.T) {
	dir := t.TempDir()
	st := &extractState{dest: dir, limits: ExtractLimits{MaxEntries: 10, MaxTotalBytes: 10, MaxFileBytes: 10}}
	err := st.writeFile("a.txt", failingReader{})
	assert.Error(t, err)

	// Negative remaining budget is clamped to zero: an empty file still succeeds.
	st.bytes = 5
	st.limits.MaxTotalBytes = 1
	assert.NoError(t, st.writeFile("empty.txt", strings.NewReader("")))
}
