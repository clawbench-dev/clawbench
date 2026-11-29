package webdav

import (
	"context"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"testing"

	"clawbench/internal/plugins"
)

// newRootedFS 在临时目录上建一个根，返回它和根路径。
func newRootedFS(t *testing.T, hidden map[string]bool) (*rootedFS, string) {
	t.Helper()
	root := t.TempDir()
	return &rootedFS{root: root, hidden: hidden}, root
}

// TestRootedFS_MkdirAndStat 覆盖建目录、读属性与越界拒绝。
func TestRootedFS_MkdirAndStat(t *testing.T) {
	fs, root := newRootedFS(t, nil)
	ctx := context.Background()

	if err := fs.Mkdir(ctx, "sub", 0o755); err != nil {
		t.Fatalf("mkdir: %v", err)
	}
	if st, err := os.Stat(filepath.Join(root, "sub")); err != nil || !st.IsDir() {
		t.Fatalf("sub was not created: %v", err)
	}
	if _, err := fs.Stat(ctx, "sub"); err != nil {
		t.Fatalf("stat: %v", err)
	}
	if _, err := fs.Stat(ctx, "missing"); !os.IsNotExist(err) {
		t.Fatalf("stat missing: err = %v, want not-exist", err)
	}
	// 隐藏清单里的名字在文件系统层也拒绝（不只是列表里不显示）。
	hiddenFS, _ := newRootedFS(t, map[string]bool{"secret": true})
	if err := hiddenFS.Mkdir(ctx, "secret", 0o755); !os.IsNotExist(err) {
		t.Fatalf("mkdir hidden: err = %v, want not-exist", err)
	}
}

// TestRootedFS_OpenFileDistinguishesDirs 确认目录与普通文件拿到不同的包装。
func TestRootedFS_OpenFileDistinguishesDirs(t *testing.T) {
	fs, root := newRootedFS(t, nil)
	ctx := context.Background()

	if err := os.Mkdir(filepath.Join(root, "dir"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(root, "file.txt"), []byte("x"), 0o644); err != nil {
		t.Fatal(err)
	}

	f, err := fs.OpenFile(ctx, "dir", os.O_RDONLY, 0)
	if err != nil {
		t.Fatalf("open dir: %v", err)
	}
	_ = f.Close()
	if _, ok := f.(*rootedDir); !ok {
		t.Fatalf("directory should be wrapped as rootedDir, got %T", f)
	}

	f, err = fs.OpenFile(ctx, "file.txt", os.O_RDONLY, 0)
	if err != nil {
		t.Fatalf("open file: %v", err)
	}
	_ = f.Close()
	if _, ok := f.(*rootedFile); !ok {
		t.Fatalf("file should be wrapped as rootedFile, got %T", f)
	}

	if _, err := fs.OpenFile(ctx, "missing.txt", os.O_RDONLY, 0); err == nil {
		t.Fatal("opening a missing file should fail")
	}
	if _, err := fs.OpenFile(ctx, "../x", os.O_RDONLY, 0); !os.IsNotExist(err) {
		t.Fatalf("escaping open: err = %v, want not-exist", err)
	}
}

// TestRootedFS_RemoveAndRenameGuardTheRoot 确认根目录本身删不掉、换不掉。
func TestRootedFS_RemoveAndRenameGuardTheRoot(t *testing.T) {
	fs, root := newRootedFS(t, nil)
	ctx := context.Background()

	if err := os.WriteFile(filepath.Join(root, "a.txt"), []byte("x"), 0o644); err != nil {
		t.Fatal(err)
	}

	if err := fs.RemoveAll(ctx, ""); err == nil {
		t.Fatal("removing the root must fail")
	}
	if err := fs.Rename(ctx, "", "elsewhere"); err == nil {
		t.Fatal("renaming the root must fail")
	}
	if err := fs.Rename(ctx, "a.txt", ""); err == nil {
		t.Fatal("renaming onto the root must fail")
	}
	if err := fs.Rename(ctx, "a.txt", "b.txt"); err != nil {
		t.Fatalf("rename: %v", err)
	}
	if err := fs.RemoveAll(ctx, "b.txt"); err != nil {
		t.Fatalf("remove: %v", err)
	}
	if _, err := os.Stat(filepath.Join(root, "b.txt")); !os.IsNotExist(err) {
		t.Fatal("b.txt should be gone")
	}
}

// TestRootedDir_ReaddirFiltersHidden 确认列目录时隐藏项被滤掉，且不会因为
// 过滤后条数变少而让客户端误判"读完了"。
func TestRootedDir_ReaddirFiltersHidden(t *testing.T) {
	fs, root := newRootedFS(t, map[string]bool{"secret": true})
	for _, name := range []string{"visible.txt", "secret", "other.txt"} {
		if err := os.WriteFile(filepath.Join(root, name), []byte("x"), 0o644); err != nil {
			t.Fatal(err)
		}
	}

	f, err := fs.OpenFile(context.Background(), "", os.O_RDONLY, 0)
	if err != nil {
		t.Fatalf("open root: %v", err)
	}
	defer func() { _ = f.Close() }()

	// count > 0 也要返回全部（过滤后条数会变少），由实现内部改成 0。
	infos, err := f.Readdir(1)
	if err != nil {
		t.Fatalf("readdir: %v", err)
	}
	names := map[string]bool{}
	for _, info := range infos {
		names[info.Name()] = true
	}
	if names["secret"] {
		t.Fatal("hidden entry leaked into the listing")
	}
	if !names["visible.txt"] || !names["other.txt"] {
		t.Fatalf("listing = %v", names)
	}
}

// TestMountWebDAVRoutes 确认 /dav/ 走公开路由、状态接口走登录路由。
//
// /dav/ 必须是 Public：WebDAV 客户端不会带本应用的 cookie，鉴权由它自己的
// Basic 认证完成。把它挂到 Auth 下等于让 Finder 永远 401。
func TestMountWebDAVRoutes(t *testing.T) {
	var public, auth map[string]http.HandlerFunc
	MountWebDAVRoutes(plugins.Mount{
		Public: func(pattern string, h http.HandlerFunc) {
			if public == nil {
				public = map[string]http.HandlerFunc{}
			}
			public[pattern] = h
		},
		Auth: func(pattern string, h http.HandlerFunc) {
			if auth == nil {
				auth = map[string]http.HandlerFunc{}
			}
			auth[pattern] = h
		},
	})
	if public[davPrefix] == nil {
		t.Fatalf("public routes = %v, want %s", public, davPrefix)
	}
	if auth["/api/webdav/status"] == nil {
		t.Fatalf("auth routes = %v, want the status endpoint", auth)
	}
}

// TestServeStatus_RejectsNonGet 确认状态接口只接受 GET。
func TestServeStatus_RejectsNonGet(t *testing.T) {
	w := httptest.NewRecorder()
	serveStatus(w, httptest.NewRequest(http.MethodPost, "/api/webdav/status", http.NoBody))
	if w.Code != http.StatusMethodNotAllowed {
		t.Fatalf("status %d, want 405", w.Code)
	}
	if w.Header().Get("Allow") != http.MethodGet {
		t.Fatalf("Allow = %q", w.Header().Get("Allow"))
	}
}

// TestRootedFS_SymlinkedRootStillWorks 钉住 macOS 的经典形状：临时目录在
// /var 下，而 /var 是指向 /private/var 的链接。
//
// 根没解析、目标又还不存在（PUT 新建 / MKCOL）时，前缀比较会拿"未解析的
// 目标"去比"解析过的根"，于是合法路径被误判成越界——症状是新建文件 409、
// 建目录"file does not exist"，只在 macOS 上出现。
func TestRootedFS_SymlinkedRootStillWorks(t *testing.T) {
	realRoot := t.TempDir()
	link := filepath.Join(t.TempDir(), "link-root")
	if err := os.Symlink(realRoot, link); err != nil {
		t.Skipf("cannot create a symlinked root here: %v", err)
	}
	fs := &rootedFS{root: link}
	ctx := context.Background()

	if err := fs.Mkdir(ctx, "sub", 0o755); err != nil {
		t.Fatalf("mkdir under a symlinked root: %v", err)
	}
	f, err := fs.OpenFile(ctx, "new.txt", os.O_CREATE|os.O_RDWR, 0o644)
	if err != nil {
		t.Fatalf("create a file under a symlinked root: %v", err)
	}
	_ = f.Close()

	// 根本身仍然不可删、不可改名。
	if err := fs.RemoveAll(ctx, ""); err == nil {
		t.Fatal("the symlinked root must not be removable")
	}
	if err := fs.Rename(ctx, "", "elsewhere"); err == nil {
		t.Fatal("the symlinked root must not be renamable")
	}
}
