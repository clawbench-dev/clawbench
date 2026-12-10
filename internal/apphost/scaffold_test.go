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
	dir := filepath.Join("..", "..", "scaffold", "app")

	m, err := LoadManifest(filepath.Join(dir, "manifest.json"))
	if err != nil {
		t.Fatalf("scaffold/app/manifest.json 通不过平台校验: %v", err)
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
