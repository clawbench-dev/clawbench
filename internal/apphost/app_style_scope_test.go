package apphost

import (
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"testing"
)

// TestSampleAppsDoNotLeakGlobalStyles 守住官方样例与脚手架。
//
// 平台已经在注入时给应用样式加作用域（web/src/utils/styleScope.ts），所以应用
// 写 body / :root 也不会真的改到主界面。这条测试管的是另一件事：**官方样例要
// 示范正确写法**。待办样例曾经写了 `html, body { height: 100% }`、`body { font:
// ... }`、`:root { ... }`，把整个 ClawBench 的字体和配色都改了——平台兜底能挡住
// 后果，但挡不住"照着样例抄"的人继续写。
//
// 只看行首的选择器：`body` / `html` / `:root` / `*` 出现在规则开头才算问题；
// `.app body` 这种后代选择器（虽然没意义）不算。
func TestSampleAppsDoNotLeakGlobalStyles(t *testing.T) {
	targets := []string{
		filepath.Join("..", "..", "hosted-apps-dev", "scaffold", "style.css"),
		filepath.Join("..", "..", "hosted-apps-dev", "scaffold", "index.html"),
		filepath.Join("..", "..", "hosted-apps-dev", "todo-app", "index.html"),
	}

	// 行首的裸全局选择器。
	leak := regexp.MustCompile(`(?m)^\s*(html|body|:root|\*)\s*[,{]`)
	// CSS 注释：先去掉，否则注释续行 ` * xxx` 会被当成 `*` 选择器。
	comment := regexp.MustCompile(`(?s)/\*.*?\*/`)
	// HTML 里的内联样式块。
	styleBlock := regexp.MustCompile(`(?s)<style[^>]*>(.*?)</style>`)

	for _, path := range targets {
		raw, err := os.ReadFile(path)
		if err != nil {
			t.Fatalf("读不到 %s: %v", path, err)
		}
		css := string(raw)
		if strings.HasSuffix(path, ".html") {
			var blocks []string
			for _, m := range styleBlock.FindAllStringSubmatch(css, -1) {
				blocks = append(blocks, m[1])
			}
			css = strings.Join(blocks, "\n")
		}
		if strings.TrimSpace(css) == "" {
			continue
		}
		css = comment.ReplaceAllString(css, "")
		if m := leak.FindString(string(css)); m != "" {
			t.Errorf("%s 里有会外泄的全局样式 %q：同页渲染下它会改到主界面，"+
				"把它挪到应用自己的根元素下面（变量也别写 :root）", path, strings.TrimSpace(m))
		}
	}
}
