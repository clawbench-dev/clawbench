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

// 一个应用可以声明多张卡片，注册表必须全部收下：只取第一张会让同一份清单里
// 其它标签在聊天里永远渲染不出来（详情页却列得出来，现象很迷惑）。
func TestRegistryCardSpecsIncludeEveryCardOfAnApp(t *testing.T) {
	root := t.TempDir()
	writeApp(t, root, "multi", `{"id":"multi","name":"Multi","kind":"frontend",
		"cards":[
			{"tag":"first-card","title":"一","prompt":"p","promptScope":"always"},
			{"tag":"second-card","title":"二","prompt":"p","promptScope":"always"}
		]}`)
	if err := os.WriteFile(filepath.Join(root, "multi", "card.js"), []byte("export function mount() {}"), 0o644); err != nil {
		t.Fatal(err)
	}

	r := NewRegistry(root)
	if err := r.Reload(); err != nil {
		t.Fatalf("reload: %v", err)
	}
	specs := r.CardSpecs()
	if len(specs) != 2 {
		t.Fatalf("got %d specs, want 2: %+v", len(specs), specs)
	}
	if specs[0].Tag != "first-card" || specs[1].Tag != "second-card" {
		t.Fatalf("wrong tags: %+v", specs)
	}
}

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

// TestRegistry_IconDataURL 确认自定义图标能变成 data URL，且坏路径/坏格式
// 只是"没有图标"，不会让应用不可用。
func TestRegistry_IconDataURL(t *testing.T) {
	root := t.TempDir()
	writeApp(t, root, "withicon", `{"id":"withicon","name":"W","kind":"frontend","icon":"icon.svg"}`)
	svg := `<svg xmlns="http://www.w3.org/2000/svg"></svg>`
	if err := os.WriteFile(filepath.Join(root, "withicon", "icon.svg"), []byte(svg), 0o644); err != nil {
		t.Fatal(err)
	}
	writeApp(t, root, "noicon", `{"id":"noicon","name":"N","kind":"frontend"}`)
	writeApp(t, root, "escape", `{"id":"escape","name":"E","kind":"frontend","icon":"../secret.svg"}`)
	writeApp(t, root, "weird", `{"id":"weird","name":"X","kind":"frontend","icon":"icon.html"}`)
	if err := os.WriteFile(filepath.Join(root, "weird", "icon.html"), []byte("<html></html>"), 0o644); err != nil {
		t.Fatal(err)
	}

	r := NewRegistry(root)
	if err := r.Reload(); err != nil {
		t.Fatal(err)
	}

	got := r.IconDataURL("withicon")
	if !strings.HasPrefix(got, "data:image/svg+xml;base64,") {
		t.Fatalf("expected an svg data URL, got %q", got)
	}
	if r.IconDataURL("noicon") != "" {
		t.Error("app without an icon must return an empty string")
	}
	if r.IconDataURL("escape") != "" {
		t.Error("icon path escaping the app dir must be ignored")
	}
	if r.IconDataURL("weird") != "" {
		t.Error("unknown icon extension must be ignored, not guessed")
	}
	// 坏图标不影响应用本身可用。
	if _, ok := r.Get("escape"); !ok {
		t.Error("a bad icon must not make the app unusable")
	}
}
