package apphost

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// writeApp 在根目录下造一个应用目录。
func writeApp(t *testing.T, root, dir string, manifest string) {
	t.Helper()
	appDir := filepath.Join(root, dir)
	if err := os.MkdirAll(appDir, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(appDir, ManifestFileName), []byte(manifest), 0o644); err != nil {
		t.Fatal(err)
	}
}

const goodHosted = `{"id":"%s","name":"%s","kind":"hosted","command":["./run"]}`

func TestRegistryReloadAndList(t *testing.T) {
	root := t.TempDir()
	writeApp(t, root, "beta", `{"id":"beta","name":"Beta","kind":"frontend"}`)
	writeApp(t, root, "alpha", `{"id":"alpha","name":"Alpha","kind":"frontend"}`)

	r := NewRegistry(root)
	if err := r.Reload(); err != nil {
		t.Fatalf("reload: %v", err)
	}

	list := r.List()
	if len(list) != 2 {
		t.Fatalf("got %d apps, want 2", len(list))
	}
	// 按显示名排序，且必须是稳定的——map 遍历顺序随机，不排序会每次刷新都换位置。
	if list[0].ID != "alpha" || list[1].ID != "beta" {
		t.Fatalf("wrong order: %s, %s", list[0].ID, list[1].ID)
	}

	if m, ok := r.Get("alpha"); !ok || m.Kind != KindFrontend {
		t.Fatalf("Get(alpha) = %+v, %v", m, ok)
	}
	if _, ok := r.Get("nope"); ok {
		t.Fatal("Get(nope) should miss")
	}
}

// 一个应用坏了不能影响别的——否则用户装错一个应用，整个列表就空了。
func TestRegistryBrokenAppDoesNotHideOthers(t *testing.T) {
	root := t.TempDir()
	writeApp(t, root, "good", `{"id":"good","name":"Good","kind":"frontend"}`)
	writeApp(t, root, "badjson", `{not json`)
	writeApp(t, root, "badkind", `{"id":"badkind","name":"B","kind":"server"}`)
	// 目录名与清单 id 不一致：id 本来就是目录名，两者对不上必须判错。
	writeApp(t, root, "dirname", `{"id":"other","name":"O","kind":"frontend"}`)

	r := NewRegistry(root)
	if err := r.Reload(); err != nil {
		t.Fatalf("reload should not fail because of one bad app: %v", err)
	}

	if _, ok := r.Get("good"); !ok {
		t.Fatal("the good app should still be listed")
	}
	broken := r.Broken()
	for _, id := range []string{"badjson", "badkind", "dirname"} {
		if _, ok := broken[id]; !ok {
			t.Errorf("%s should be reported as broken", id)
		}
	}
	if len(broken) != 3 {
		t.Errorf("broken count = %d, want 3", len(broken))
	}
	if !strings.Contains(broken["dirname"].Error(), "does not match") {
		t.Errorf("dir/id mismatch should be spelled out, got %q", broken["dirname"])
	}
}

func TestRegistryIgnoresNonDirectories(t *testing.T) {
	root := t.TempDir()
	if err := os.WriteFile(filepath.Join(root, "README.md"), []byte("x"), 0o644); err != nil {
		t.Fatal(err)
	}
	writeApp(t, root, "ok", `{"id":"ok","name":"Ok","kind":"frontend"}`)

	r := NewRegistry(root)
	if err := r.Reload(); err != nil {
		t.Fatalf("reload: %v", err)
	}
	if len(r.List()) != 1 || len(r.Broken()) != 0 {
		t.Fatalf("stray file should be ignored, list=%d broken=%d", len(r.List()), len(r.Broken()))
	}
}

// 第一次运行没有应用目录是正常状态，不是错误。
func TestRegistryMissingRootIsEmptyNotError(t *testing.T) {
	r := NewRegistry(filepath.Join(t.TempDir(), "does-not-exist"))
	if err := r.Reload(); err != nil {
		t.Fatalf("missing root should be empty, not an error: %v", err)
	}
	if len(r.List()) != 0 {
		t.Fatalf("want 0 apps, got %d", len(r.List()))
	}
}

// Reload 是整表替换：删掉的应用必须从列表里消失，不能残留。
func TestRegistryReloadReplacesStaleEntries(t *testing.T) {
	root := t.TempDir()
	writeApp(t, root, "gone", `{"id":"gone","name":"Gone","kind":"frontend"}`)

	r := NewRegistry(root)
	if err := r.Reload(); err != nil {
		t.Fatal(err)
	}
	if _, ok := r.Get("gone"); !ok {
		t.Fatal("app should be present after first reload")
	}

	if err := os.RemoveAll(filepath.Join(root, "gone")); err != nil {
		t.Fatal(err)
	}
	if err := r.Reload(); err != nil {
		t.Fatal(err)
	}
	if _, ok := r.Get("gone"); ok {
		t.Fatal("removed app must disappear after reload")
	}
}
