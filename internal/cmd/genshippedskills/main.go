// Command genshippedskills 在**编译前**把仓库里已跟踪的文档生成出厂自带技能。
//
// 目前只有一个来源：`docs/user-guide/*.md` → `internal/skill/shipped/clawbench-user-guide/`。
//
// 为什么是「编译时生成」而不是把手册再拷一份进仓库：
// 手册的**唯一**标准是 `docs/user-guide/`（官网 `web/docs/build.mjs` 也从它
// 生成）。仓库里再放一份技能副本就会有两份要同步。所以这里只在构建时把它
// 变成出厂技能目录，生成物不入库（见 .gitignore）。
//
// 为什么是 Go 命令而不是 shell 脚本：发布流水线里 6 个编译 Go 的 job（含
// windows）都得在 `go build` 之前跑这一步，Go 在每个 job 里都是现成的。
//
// 用法（在仓库根目录）：
//
//	go run ./internal/cmd/genshippedskills
package main

import (
	"flag"
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strings"
)

const (
	defaultSrc = "docs/user-guide"
	defaultOut = "internal/skill/shipped/clawbench-user-guide"

	// manualSkillName 是出厂技能的名字，必须等于生成的目录名
	// （skill 扫描要求 name == 目录名，不一致会标 NameMismatch 且不进菜单）。
	manualSkillName = "clawbench-user-guide"

	// manualSkillDescription 是给模型看的一句话：决定它什么时候会去读手册。
	// 写成一行，避免 YAML 折叠带来的意外。
	manualSkillDescription = "ClawBench 使用手册：面向使用者的功能操作说明（桌面端与移动端），覆盖登录、对话、文件、Git、终端、任务、设置、推送、部署等全部功能。当用户问某个功能怎么用、某个设置在哪儿、某个行为为什么这样时读它。"

	// manualSkillTail 补在手册索引之后的说明，告诉模型章节文件就在同一个目录里。
	manualSkillTail = "\n\n---\n\n## 怎么读这本手册（给 AI）\n\n本目录（与 SKILL.md 同级）下就是上面列出的各章详解文档，文件名与链接一一对应，按需直接读取。回答时请附上参考文件的绝对路径与章节标题。\n"
)

func main() {
	src := flag.String("src", defaultSrc, "手册 Markdown 所在目录")
	out := flag.String("out", defaultOut, "生成到的出厂技能目录")
	flag.Parse()

	n, err := generate(*src, *out)
	if err != nil {
		fmt.Fprintf(os.Stderr, "genshippedskills: %v\n", err)
		os.Exit(1)
	}
	fmt.Printf("genshippedskills: wrote %s (%d chapters from %s)\n", *out, n, *src)
}

// generate 把 src 下的手册 Markdown 生成为一个出厂技能目录，返回章节数。
//
// 目录整体重建：上次生成留下的文件（比如改过名的章节）不能残留，否则技能里
// 会多出一份过期文档。
func generate(src, out string) (int, error) {
	entries, err := os.ReadDir(src)
	if err != nil {
		return 0, fmt.Errorf("读取手册目录 %s 失败: %w", src, err)
	}

	var chapters []string
	index, hasIndex := "", false
	for _, e := range entries {
		if e.IsDir() || !strings.HasSuffix(strings.ToLower(e.Name()), ".md") {
			continue
		}
		if strings.EqualFold(e.Name(), "README.md") {
			index, hasIndex = filepath.Join(src, e.Name()), true
			continue
		}
		chapters = append(chapters, e.Name())
	}
	if !hasIndex {
		return 0, fmt.Errorf("%s 里没有 README.md：手册索引是 SKILL.md 的来源", src)
	}
	sort.Strings(chapters)

	body, err := os.ReadFile(index)
	if err != nil {
		return 0, fmt.Errorf("读取 %s 失败: %w", index, err)
	}

	if err := os.RemoveAll(out); err != nil {
		return 0, fmt.Errorf("清理旧目录 %s 失败: %w", out, err)
	}
	if err := os.MkdirAll(out, 0o755); err != nil {
		return 0, fmt.Errorf("创建 %s 失败: %w", out, err)
	}

	skill := frontmatter() + string(body) + manualSkillTail
	if err := os.WriteFile(filepath.Join(out, "SKILL.md"), []byte(skill), 0o644); err != nil {
		return 0, fmt.Errorf("写入 SKILL.md 失败: %w", err)
	}

	for _, name := range chapters {
		data, readErr := os.ReadFile(filepath.Join(src, name))
		if readErr != nil {
			return 0, fmt.Errorf("读取 %s 失败: %w", name, readErr)
		}
		if err := os.WriteFile(filepath.Join(out, name), data, 0o644); err != nil {
			return 0, fmt.Errorf("写入 %s 失败: %w", name, err)
		}
	}
	return len(chapters), nil
}

// frontmatter 是 SKILL.md 的 YAML 头（name 必须等于目录名）。
func frontmatter() string {
	return "---\nname: " + manualSkillName + "\ndescription: " + manualSkillDescription + "\n---\n\n"
}
