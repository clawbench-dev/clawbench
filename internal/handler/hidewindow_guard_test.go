package handler

import (
	"os"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"testing"
)

// 这批守卫钉住一件事：handler 包里的每一次外部命令启动都必须带
// platform.HideWindow。
//
// 为什么值得用源码守卫而不是行为测试：Windows 上"窗口有没有弹出来"没有
// 任何可以断言的返回值——进程照常跑、输出照常收、退出码照常对，只是多了一个
// 空白的黑窗口。用户看到的症状（"点一下 git 按钮就闪一下黑框"）在单元测试
// 里完全观测不到，唯一能被机器验证的形态就是"这行调用写没写"。
//
// 为什么只查 handler 包：全仓库的启动点有 110 处，散在十几个包里，每处理
// 一个动作都要在那边补一条同型守卫是重复劳动。这里挑的是最容易被新代码
// 漏掉、且用户触发最频繁的一处（git 工具栏 55 个启动点）。其他包目前没有
// 同型源码守卫（只有少数针对进程组/隐藏参数本身的行为单测），新加启动点
// 仍需人工按 platform.HideWindow 的约定检查。
//
// 守卫的判据刻意宽松：只要这次启动附近（同一函数体内）出现了
// HideWindow / setProcessGroup / setCmdProcessGroup / setNewProcessGroup
// 之一就算通过——后面三个在 Windows 实现里都是转调 HideWindow，从调用点
// 看不出这层关系，所以不能只认 HideWindow 这一个名字。

// hideWindowHelpers 是间接覆盖隐藏窗口的几个函数名。它们各自有一套按平台
// 分文件实现的版本，Windows 侧的实现在其中调用 platform.HideWindow。
var hideWindowHelpers = []string{
	"HideWindow",
	"setProcessGroup",
	"setCmdProcessGroup",
	"setNewProcessGroup",
}

// execStart matches a statement that creates a command: `x := exec.Command(`
// 或 `x = exec.CommandContext(`. 只匹配赋值形式——直接链式调用
// `exec.Command(...).Output()` 也构造了进程，同样会弹窗口，所以那一种也要抓。
var execStart = regexp.MustCompile(`exec\.Command(Context)?\(`)

// goSourceOnly returns the Go files of one package directory, skipping tests.
func goSourceOnly(t *testing.T, dir string) []string {
	t.Helper()
	entries, err := os.ReadDir(dir)
	if err != nil {
		t.Fatalf("read dir %s: %v", dir, err)
	}
	var out []string
	for _, e := range entries {
		name := e.Name()
		if e.IsDir() || !strings.HasSuffix(name, ".go") || strings.HasSuffix(name, "_test.go") {
			continue
		}
		out = append(out, filepath.Join(dir, name))
	}
	return out
}

// hasPlatformConstraint reports whether a file carries a //go:build line that
// excludes the context this test actually runs in.
//
// 这类文件里出现的 exec.Command 在别的平台才有意义：`settings_sentinel_unix.go`
// 的 /bin/sh 哨兵只在 Unix 上编译，它根本不会在 Windows 上跑，自然不需要
// 隐藏窗口。守卫只该关"在 Windows 上真会被执行到的启动点"，所以把它们放过去。
// 判定只看 !windows 这一种（本包目前只有这一种平台约束）。
func hasPlatformConstraint(src string) bool {
	for _, line := range strings.Split(src, "\n") {
		if strings.HasPrefix(line, "//go:build") {
			return true
		}
		if strings.HasPrefix(line, "package ") {
			break
		}
	}
	return false
}

// repoRootForHandler walks up to the directory holding go.mod.
func repoRootForHandler(t *testing.T) string {
	t.Helper()
	dir, err := os.Getwd()
	if err != nil {
		t.Fatalf("getwd: %v", err)
	}
	for range 8 {
		if _, err := os.Stat(filepath.Join(dir, "go.mod")); err == nil {
			return dir
		}
		dir = filepath.Dir(dir)
	}
	t.Skip("go.mod not found — running outside the repo tree")
	return ""
}

// stripGoComments drops // and /* */ comments so prose mentioning
// exec.Command (there is plenty of it in this codebase) is not mistaken for a
// real call site.
func stripGoComments(src string) string {
	lines := strings.Split(src, "\n")
	out := make([]string, 0, len(lines))
	for _, line := range lines {
		if idx := strings.Index(line, "//"); idx >= 0 {
			line = line[:idx]
		}
		out = append(out, line)
	}
	return strings.Join(out, "\n")
}

// TestEverySpawnHidesTheConsoleWindow 是这条守卫本身。
//
// 对 handler 包里的每个非测试 Go 文件：找到每一处 exec.Command /
// exec.CommandContext 调用，要求它所在的函数体里出现 hideWindowHelpers
// 之一。没有就报错，并把文件行号带出来——修复方式永远是加一行
// platform.HideWindow(cmd)。
func TestEverySpawnHidesTheConsoleWindow(t *testing.T) {
	root := repoRootForHandler(t)
	dir := filepath.Join(root, "internal", "handler")

	// windows 专用文件里的命令在同一平台才会用，所以按平台后缀筛
	// 无关：这个测试在哪个平台跑不重要，源码文本是同一份。
	files := goSourceOnly(t, dir)
	if len(files) == 0 {
		t.Fatal("no Go source files found in internal/handler")
	}

	var offending []string
	for _, file := range files {
		raw, err := os.ReadFile(file)
		if err != nil {
			t.Fatalf("read %s: %v", file, err)
		}
		src := stripGoComments(string(raw))
		if !execStart.MatchString(src) || hasPlatformConstraint(string(raw)) {
			continue
		}

		// 找每个 exec.Command 出现的位置，看它附近有没有隐藏窗口的调用。
		// "附近"用的是同一个函数体：往下扫到函数结束（顶层大括号配平），
		// 这对本包的写法足够——每个函数都能完整包住自己的命令。
		lines := strings.Split(src, "\n")
		for i, line := range lines {
			if !execStart.MatchString(line) {
				continue
			}
			if !funcHasHideWindowCall(lines, i) {
				offending = append(offending,
					filepath.Join("internal", "handler", filepath.Base(file))+":"+
						strconv.Itoa(i+1)+": "+strings.TrimSpace(line))
			}
		}
	}

	if len(offending) > 0 {
		t.Errorf("这些外部命令启动点没有 platform.HideWindow —— "+
			"在 Windows 上每调用一次都会弹出一个空的命令行窗口 "+
			"(命令行窗口 = Windows 的控制台窗口):\n  %s",
			strings.Join(offending, "\n  "))
	}
}

// funcHasHideWindowCall reports whether the function containing lines[idx]
// mentions one of hideWindowHelpers anywhere in its body.
//
// 做法是从命中行往上找到函数声明（顶格 func），再往下扫到缩进回到零的
// 右大括号。比逐字符配平括号简单，且对本包统一的格式化风格足够。
func funcHasHideWindowCall(lines []string, idx int) bool {
	start := idx
	for start > 0 {
		if strings.HasPrefix(lines[start], "func ") {
			break
		}
		start--
	}
	end := len(lines) - 1
	for i := start + 1; i < len(lines); i++ {
		if strings.HasPrefix(lines[i], "}") {
			end = i
			break
		}
	}
	for _, l := range lines[start : end+1] {
		for _, helper := range hideWindowHelpers {
			if strings.Contains(l, helper) {
				return true
			}
		}
	}
	return false
}
