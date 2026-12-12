// Package hostedappsdev 只放针对仓库内示例应用的守卫测试。
//
// 示例是「拷到数据目录就能跑」的承诺，所以它必须**只靠 git 里跟踪的文件**就能
// 编译——vendor 少提交一个文件、go.mod 写错、replace 指到仓库外的路径，用户
// 拷走以后才会发现。这类问题在本地跑 `go build` 是看不出来的（工作区里那些
// 文件确实存在，只是没进 git），根模块的 `go test ./...` 也不会进子模块。
package hostedappsdev

import (
	"bytes"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

// TestTodoAppBuildsFromTrackedFiles 把「git 跟踪的 hosted-apps-dev/todo-app」复制到一个
// 干净目录里编译并跑测试。
//
// 曾经的失败：.gitignore 里有一条未锚定的 `clawbench-dev`，把
// `vendor/github.com/clawbench-dev/...` 一起忽略了，结果只有 `vendor/modules.txt`
// 进了仓库。本地一切正常，克隆下来 `go build` 直接报
// "cannot find module providing package ... import lookup disabled by -mod=vendor"。
func TestTodoAppBuildsFromTrackedFiles(t *testing.T) {
	if _, err := exec.LookPath("git"); err != nil {
		t.Skip("git not available")
	}
	if _, err := exec.LookPath("go"); err != nil {
		t.Skip("go not available")
	}

	root, err := filepath.Abs("..")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(filepath.Join(root, ".git")); err != nil {
		// 在导出的源码包（没有 .git）里跑测试时没有意义。
		t.Skip("not a git checkout")
	}

	tmp := t.TempDir()
	appDir := copyTrackedDir(t, root, "hosted-apps-dev/todo-app", tmp)

	// GOWORK=off：避免被仓库外的 go.work 接管。
	// 待办只用标准库，没有 vendor 目录，所以不强制 -mod=vendor——但正因为它
	// 没有依赖，这个测试验证的是"拷走之后 go run 得起来"这件事本身。
	env := append(os.Environ(), "GOWORK=off")

	build := exec.Command("go", "build", "./...")
	build.Dir = appDir
	build.Env = env
	if out, err := build.CombinedOutput(); err != nil {
		t.Fatalf("hosted-apps-dev/todo-app does not build from tracked files: %v\n%s", err, out)
	}

	test := exec.Command("go", "test", "./...")
	test.Dir = appDir
	test.Env = env
	if out, err := test.CombinedOutput(); err != nil {
		t.Fatalf("hosted-apps-dev/todo-app tests fail from tracked files: %v\n%s", err, out)
	}
}

// copyTrackedDir 按 `git ls-files` 的结果复制目录：只有会被别人克隆到的文件
// 才参与编译，这正是要验证的那份内容。
func copyTrackedDir(t *testing.T, root, rel, dstRoot string) string {
	t.Helper()

	list := exec.Command("git", "-C", root, "ls-files", "-z", "--", rel)
	out, err := list.Output()
	if err != nil {
		t.Fatalf("git ls-files: %v", err)
	}
	paths := strings.Split(string(bytes.TrimSuffix(out, []byte{0})), "\x00")
	if len(paths) == 0 || (len(paths) == 1 && paths[0] == "") {
		t.Fatalf("git tracks nothing under %s", rel)
	}

	for _, p := range paths {
		src := filepath.Join(root, filepath.FromSlash(p))
		dst := filepath.Join(dstRoot, filepath.FromSlash(p))
		if err := os.MkdirAll(filepath.Dir(dst), 0o755); err != nil {
			t.Fatal(err)
		}
		data, err := os.ReadFile(src)
		if err != nil {
			t.Fatalf("read %s: %v", p, err)
		}
		if err := os.WriteFile(dst, data, 0o644); err != nil {
			t.Fatalf("write %s: %v", p, err)
		}
	}
	return filepath.Join(dstRoot, filepath.FromSlash(rel))
}
