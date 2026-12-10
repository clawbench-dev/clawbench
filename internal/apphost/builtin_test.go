package apphost

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestSeedBuiltinApps(t *testing.T) {
	root := t.TempDir()
	if err := SeedBuiltinApps(root); err != nil {
		t.Fatalf("SeedBuiltinApps: %v", err)
	}

	reg := NewRegistry(root)
	if err := reg.Reload(); err != nil {
		t.Fatalf("Reload: %v", err)
	}
	m, ok := reg.Get("todo-app")
	if !ok {
		t.Fatal("todo-app was not seeded")
	}
	// The sample declares a card so an author has a working example to copy.
	spec, ok := m.CardSpec()
	if !ok || spec.Tag != "todo" {
		t.Fatalf("card spec = %+v, ok=%v", spec, ok)
	}
	// It is a full app (page + backend), not a card-only one: hiding it would
	// leave the sample unreachable in the dock.
	if m.Hidden {
		t.Fatal("the sample app must stay visible in the dock")
	}
	// The app owns its MCP server: the platform no longer ships todo tools.
	if len(m.MCP) != 1 || m.MCP[0].Name != "todo" || m.MCP[0].Transport != "stdio" {
		t.Fatalf("todo-app must declare its stdio MCP server, got %+v", m.MCP)
	}
	if _, err := os.Stat(filepath.Join(root, "todo-app", "mcp", "main.go")); err != nil {
		t.Fatalf("the seeded app is missing its MCP server: %v", err)
	}
}

// TestSeedUpgradesExistingTodoApp 模拟老安装：应用目录和 .builtin-seeded 都在，
// 但没有 mcp/ 与清单里的 mcp 段。升级只补这两样，用户改过的文件不动。
func TestSeedUpgradesExistingTodoApp(t *testing.T) {
	root := t.TempDir()
	appDir := filepath.Join(root, "todo-app")
	if err := os.MkdirAll(appDir, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(root, builtinMarker), []byte("1\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(appDir, "main.go"), []byte("package main\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	oldManifest := `{
  "id": "todo-app",
  "name": "待办",
  "kind": "hosted",
  "command": ["go", "run", "main.go"],
  "healthPath": "/healthz",
  "card": {"tag": "todo", "title": "待办", "fallback": "待办 #{{id}}", "attributes": [{"name": "id", "required": true, "type": "number"}],
           "prompt": "创建待办后输出：<todo id=\"编号\" />", "promptScope": "command:cb-todo"}
}`
	if err := os.WriteFile(filepath.Join(appDir, "manifest.json"), []byte(oldManifest), 0o644); err != nil {
		t.Fatal(err)
	}

	if err := SeedBuiltinApps(root); err != nil {
		t.Fatalf("upgrade: %v", err)
	}
	if _, err := os.Stat(filepath.Join(appDir, "mcp", "main.go")); err != nil {
		t.Fatalf("MCP server was not added: %v", err)
	}
	m, err := LoadManifest(filepath.Join(appDir, ManifestFileName))
	if err != nil {
		t.Fatal(err)
	}
	if len(m.MCP) != 1 || m.MCP[0].Name != "todo" {
		t.Fatalf("manifest was not upgraded: %+v", m.MCP)
	}
	// 用户自己的文件不被重写。
	if got, _ := os.ReadFile(filepath.Join(appDir, "main.go")); string(got) != "package main\n" {
		t.Fatalf("user file was overwritten: %q", got)
	}
}

// TestSeedLeavesCustomTodoAppAlone 确认一个被换掉的同名应用不会被塞进 MCP。
func TestSeedLeavesCustomTodoAppAlone(t *testing.T) {
	root := t.TempDir()
	appDir := filepath.Join(root, "todo-app")
	if err := os.MkdirAll(appDir, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(root, builtinMarker), []byte("1\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	custom := `{"id":"todo-app","name":"我的待办","kind":"hosted","command":["node","server.js"],"healthPath":"/healthz"}`
	if err := os.WriteFile(filepath.Join(appDir, "manifest.json"), []byte(custom), 0o644); err != nil {
		t.Fatal(err)
	}

	if err := SeedBuiltinApps(root); err != nil {
		t.Fatalf("seed: %v", err)
	}
	if _, err := os.Stat(filepath.Join(appDir, "mcp", "main.go")); !os.IsNotExist(err) {
		t.Fatal("a custom todo-app must not receive the sample MCP server")
	}
	m, err := LoadManifest(filepath.Join(appDir, ManifestFileName))
	if err != nil {
		t.Fatal(err)
	}
	if len(m.MCP) != 0 {
		t.Fatalf("a custom todo-app must not receive an mcp entry: %+v", m.MCP)
	}
}

func TestSeedBuiltinAppsKeepsUserEditsAndDeletions(t *testing.T) {
	root := t.TempDir()
	if err := SeedBuiltinApps(root); err != nil {
		t.Fatalf("seed: %v", err)
	}

	edited := filepath.Join(root, "todo-app", "card.js")
	if err := os.WriteFile(edited, []byte("// edited\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := SeedBuiltinApps(root); err != nil {
		t.Fatalf("second seed: %v", err)
	}
	got, err := os.ReadFile(edited)
	if err != nil {
		t.Fatal(err)
	}
	if string(got) != "// edited\n" {
		t.Fatalf("user edit was overwritten: %q", got)
	}

	if err := os.RemoveAll(filepath.Join(root, "todo-app")); err != nil {
		t.Fatal(err)
	}
	if err := SeedBuiltinApps(root); err != nil {
		t.Fatalf("third seed: %v", err)
	}
	if _, err := os.Stat(filepath.Join(root, "todo-app")); !os.IsNotExist(err) {
		t.Fatal("a deleted built-in app was resurrected")
	}
}

func TestBuiltinManifestIsValid(t *testing.T) {
	entries, err := os.ReadDir("builtin")
	if err != nil {
		t.Fatal(err)
	}
	for _, e := range entries {
		if !e.IsDir() {
			continue
		}
		m, err := LoadManifest(filepath.Join("builtin", e.Name(), ManifestFileName))
		if err != nil {
			t.Fatalf("%s: %v", e.Name(), err)
		}
		if m.ID != e.Name() {
			t.Fatalf("%s: id %q does not match dir", e.Name(), m.ID)
		}
	}
}

func TestBuiltinCardModuleExists(t *testing.T) {
	js, err := os.ReadFile(filepath.Join("builtin", "todo-app", "card.js"))
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(js), "export function mount") {
		t.Fatal("card module does not export mount()")
	}
}
