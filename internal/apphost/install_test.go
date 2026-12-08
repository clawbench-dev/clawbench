package apphost

import (
	"archive/zip"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// writeZip 造一个压缩包。entries 的键是包内路径，值是内容。
func writeZip(t *testing.T, entries map[string]string) string {
	t.Helper()
	path := filepath.Join(t.TempDir(), "app.zip")
	f, err := os.Create(path)
	if err != nil {
		t.Fatal(err)
	}
	zw := zip.NewWriter(f)
	for name, body := range entries {
		w, err := zw.Create(name)
		if err != nil {
			t.Fatal(err)
		}
		if _, err := w.Write([]byte(body)); err != nil {
			t.Fatal(err)
		}
	}
	if err := zw.Close(); err != nil {
		t.Fatal(err)
	}
	if err := f.Close(); err != nil {
		t.Fatal(err)
	}
	return path
}

const validManifest = `{"id":"hello","name":"Hello","kind":"frontend","entry":"index.html"}`

func TestStageArchiveFlattensTopLevelDirectory(t *testing.T) {
	root := t.TempDir()
	reg := NewRegistry(root)

	// 打包工具都会多套一层目录；这不该成为一条要用户记住的规矩。
	archive := writeZip(t, map[string]string{
		"hello/manifest.json": validManifest,
		"hello/index.html":    "<h1>hi</h1>",
	})

	staged, err := reg.StageArchive(archive)
	if err != nil {
		t.Fatalf("StageArchive: %v", err)
	}
	defer staged.Cleanup()

	if staged.ID != "hello" || staged.Name != "Hello" || staged.Kind != KindFrontend {
		t.Fatalf("staged = %+v", staged)
	}
	if staged.Replaced {
		t.Fatal("a first install must not report Replaced")
	}
	if err := staged.Commit(); err != nil {
		t.Fatalf("Commit: %v", err)
	}

	if _, ok := reg.Get("hello"); !ok {
		t.Fatal("the app is not in the registry after Commit")
	}
	body, err := os.ReadFile(filepath.Join(root, "hello", "index.html"))
	if err != nil || string(body) != "<h1>hi</h1>" {
		t.Fatalf("index.html = %q, err = %v", body, err)
	}
	// 暂存目录必须清干净，否则每次安装都在应用目录里留一个点目录。
	leftovers, _ := filepath.Glob(filepath.Join(root, ".install-*"))
	if len(leftovers) != 0 {
		t.Fatalf("staging left behind: %v", leftovers)
	}
}

func TestStageArchiveRejectsEntriesOutsideTheApp(t *testing.T) {
	reg := NewRegistry(t.TempDir())

	for _, name := range []string{"../evil.txt", "/etc/passwd", "a/../../evil.txt"} {
		archive := writeZip(t, map[string]string{
			"hello/manifest.json": validManifest,
			name:                  "x",
		})
		_, err := reg.StageArchive(archive)
		if err == nil || !strings.Contains(err.Error(), "points outside") {
			t.Fatalf("entry %q was accepted (err = %v)", name, err)
		}
	}
}

func TestStageArchiveRequiresAManifest(t *testing.T) {
	reg := NewRegistry(t.TempDir())
	archive := writeZip(t, map[string]string{"hello/index.html": "<h1>hi</h1>"})

	_, err := reg.StageArchive(archive)
	if err == nil || !strings.Contains(err.Error(), ManifestFileName) {
		t.Fatalf("err = %v, want a message naming %s", err, ManifestFileName)
	}
}

func TestStageArchiveRejectsABadManifest(t *testing.T) {
	reg := NewRegistry(t.TempDir())
	// kind 写错：清单校验必须挡住，否则装进去就是一个坏应用。
	archive := writeZip(t, map[string]string{
		"hello/manifest.json": `{"id":"hello","name":"Hello","kind":"nope"}`,
	})

	_, err := reg.StageArchive(archive)
	if err == nil || !strings.Contains(err.Error(), "kind") {
		t.Fatalf("err = %v, want the manifest problem", err)
	}
}

func TestStageArchiveOverwritesTheSameApp(t *testing.T) {
	root := t.TempDir()
	reg := NewRegistry(root)

	first, err := reg.StageArchive(writeZip(t, map[string]string{
		"hello/manifest.json": validManifest,
		"hello/index.html":    "old",
	}))
	if err != nil {
		t.Fatal(err)
	}
	if err := first.Commit(); err != nil {
		t.Fatal(err)
	}

	second, err := reg.StageArchive(writeZip(t, map[string]string{
		"hello/manifest.json": validManifest,
		"hello/index.html":    "new",
	}))
	if err != nil {
		t.Fatal(err)
	}
	defer second.Cleanup()
	if !second.Replaced {
		t.Fatal("Replaced must be true when the id is already installed")
	}
	if err := second.Commit(); err != nil {
		t.Fatal(err)
	}

	body, err := os.ReadFile(filepath.Join(root, "hello", "index.html"))
	if err != nil || string(body) != "new" {
		t.Fatalf("index.html = %q, err = %v", body, err)
	}
	if _, err := os.Stat(root + "/hello"); err != nil {
		t.Fatalf("app dir missing: %v", err)
	}
	// 备份目录不能留下：它是一整份旧应用，留着就是双份磁盘占用。
	if b, _ := filepath.Glob(filepath.Join(root, ".install-*-old")); len(b) != 0 {
		t.Fatalf("backup left behind: %v", b)
	}
}

func TestCleanupLeavesNothingBehind(t *testing.T) {
	root := t.TempDir()
	reg := NewRegistry(root)
	staged, err := reg.StageArchive(writeZip(t, map[string]string{
		"hello/manifest.json": validManifest,
	}))
	if err != nil {
		t.Fatal(err)
	}
	staged.Cleanup()

	leftovers, _ := filepath.Glob(filepath.Join(root, ".install-*"))
	if len(leftovers) != 0 {
		t.Fatalf("staging left behind: %v", leftovers)
	}
}

// Reload 必须跳过点开头的目录：安装暂存目录在那里，把它当成应用会在用户
// 装到一半时先弹一条"装得不对"。
func TestReloadSkipsDotDirectories(t *testing.T) {
	root := t.TempDir()
	reg := NewRegistry(root)
	if err := os.MkdirAll(filepath.Join(root, ".install-123"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := reg.Reload(); err != nil {
		t.Fatal(err)
	}
	if len(reg.Broken()) != 0 {
		t.Fatalf("a staging directory was reported as a broken app: %v", reg.Broken())
	}
}
