package apphost

import (
	"os"
	"path/filepath"
	"testing"
)

// TestResolveExistingPath_RejectsSymlinkEscape 确认 workspace 里的符号链接
// 不能把读取带出 workspace。
//
// 词法检查挡不住链接：`link/secret` 每一段都合法，真正打开时却落在外面。
// 应用目录是用户从别处拿来的数据，不能假设里面只有普通文件。
func TestResolveExistingPath_RejectsSymlinkEscape(t *testing.T) {
	root := t.TempDir()
	outside := t.TempDir()
	if err := os.WriteFile(filepath.Join(outside, "secret.txt"), []byte("secret"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(outside, filepath.Join(root, "link")); err != nil {
		t.Skipf("symlinks unavailable: %v", err)
	}

	if _, err := ResolveExistingPath(root, "link/secret.txt"); err == nil {
		t.Fatal("a symlink out of the workspace must be rejected")
	}

	// 普通的文件照常放行。
	if err := os.WriteFile(filepath.Join(root, "ok.txt"), []byte("ok"), 0o644); err != nil {
		t.Fatal(err)
	}
	if _, err := ResolveExistingPath(root, "ok.txt"); err != nil {
		t.Fatalf("a regular file inside the workspace must resolve: %v", err)
	}

	// 不存在的文件不是安全问题：交给调用方去 stat 并给 404。
	if _, err := ResolveExistingPath(root, "missing.txt"); err != nil {
		t.Fatalf("a missing path must resolve so the caller can report 404: %v", err)
	}
}
