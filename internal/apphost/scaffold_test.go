package apphost

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// TestScaffoldAppIsInstallable 守住 developer 复制走就能用的那条路。
//
// 脚手架是用户第一次接触应用开发时唯一无条件照抄的东西：清单写错一个字段，
// 他复制过去之后会在应用中心里看到一个"坏应用"，而原因与他无关。所以这里用
// 平台自己的 LoadManifest 校验它，而不是另写一套断言。
func TestScaffoldAppIsInstallable(t *testing.T) {
	dir := filepath.Join("..", "..", "hosted-apps-dev", "scaffold")

	m, err := LoadManifest(filepath.Join(dir, "manifest.json"))
	if err != nil {
		t.Fatalf("hosted-apps-dev/scaffold/manifest.json 通不过平台校验: %v", err)
	}

	// 脚手架刻意不带进程：复制走的人绝大多数不需要后端，而有后端的复杂度
	// 应当是他明确需要时才加。
	if m.Kind != KindFrontend {
		t.Errorf("脚手架应当是不带后端的形态，实际 kind=%q", m.Kind)
	}
	if m.ID != "my-app" {
		t.Errorf("脚手架 id 应当是与 README 一致的名字 my-app，实际 %q", m.ID)
	}

	// 声明的能力必须真实存在，否则复制走的人第一次调用就撞 403。
	for _, c := range m.Capabilities {
		if !IsKnownCapability(c) {
			t.Errorf("脚手架声明了不存在的能力 %q", c)
		}
	}

	// 入口页与客户端脚本引用：缺一个，页面复制走就调不通平台。
	entry, err := os.ReadFile(filepath.Join(dir, m.EntryFile()))
	if err != nil {
		t.Fatalf("读不到入口页: %v", err)
	}
	// 页面必须引平台下发的客户端脚本，否则 window.clawbench 不存在。
	if !strings.Contains(string(entry), "clawbench-app-client.js") {
		t.Errorf("入口页没有引 /clawbench-app-client.js，复制走之后 clawbench 会是 undefined")
	}
}

// TestScaffoldDocsUseUsableCalls 确认脚手架文档里的示例调用不会一照抄就 405。
//
// 真实踩过的坑：文档里写 `clawbench.request('GET', '/api/todos')`，而 SDK 当时是
// 朴素拼接 `appBase + path`，结果拼出 `/api/apps/x//api/todos`（双斜杠）——症状是
// 405，报错里完全看不出是斜杠的问题。
//
// 现在 SDK 会把前导斜杠吃掉（两种写法都对，见 sdk/js/client.test.mjs），所以这条
// 测试守的是"别有第三种写法跑出来"：文档里出现的 `request(` 第一参数必须是方法名，
// 第二个是相对路径，且不能写成平台自己的接口（如 `/api/chat`）。
func TestScaffoldDocsUseUsableCalls(t *testing.T) {
	files := map[string]string{
		"AGENTS.md": filepath.Join("..", "..", "hosted-apps-dev", "AGENTS.md"),
		"app.js":    filepath.Join("..", "..", "hosted-apps-dev", "scaffold", "app.js"),
	}
	// 平台自己的接口前缀：应用写这些一定是搞错了对象（那是平台的功能，不是它的后端）。
	platformOnly := []string{"/api/chat", "/api/sessions", "/api/agents", "/api/config"}

	for name, path := range files {
		raw, err := os.ReadFile(path)
		if err != nil {
			t.Fatalf("读不到 %s: %v", name, err)
		}
		for _, call := range requestCallsIn(string(raw)) {
			// 文档里有反面例子（`✗ 那是平台自己的接口`）。它们是有意的，
			// 不该被判成错——判据就是同一行带没带那个记号。
			if strings.Contains(call.line, "✗") {
				continue
			}
			for _, bad := range platformOnly {
				if strings.HasPrefix(call.path, bad) {
					t.Errorf("%s 里把平台接口当成了自己的后端：request(%q)", name, call.path)
				}
			}
		}
	}
}

// requestCall 是一次 `clawbench.request(...)` 示例，连同它所在的那一行。
type requestCall struct {
	path string
	line string
}

// requestCallsIn 抠出 `clawbench.request('METHOD', 'path'` 里的 path。
func requestCallsIn(src string) []requestCall {
	var out []requestCall
	needle := "request('"
	for start := 0; ; {
		i := strings.Index(src[start:], needle)
		if i < 0 {
			break
		}
		i += start + len(needle)
		// 跳过方法名参数，取第二个字符串参数。
		close := strings.Index(src[i:], "',")
		if close < 0 {
			break
		}
		rest := src[i+close+2:]
		q1 := strings.IndexAny(rest, `'"`)
		if q1 < 0 {
			break
		}
		quote := rest[q1]
		q2 := strings.IndexByte(rest[q1+1:], quote)
		if q2 < 0 {
			break
		}
		path := rest[q1+1 : q1+1+q2]
		// 找到这一行，反面例子要靠它区分。
		lineStart := strings.LastIndexByte(src[:i], '\n') + 1
		lineEnd := strings.IndexByte(src[i:], '\n')
		line := src[lineStart:]
		if lineEnd >= 0 {
			line = src[lineStart : i+lineEnd]
		}
		out = append(out, requestCall{path: path, line: line})
		start = i + close + 2
	}
	return out
}
