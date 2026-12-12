package handler

import (
	"os"
	"path/filepath"
	"testing"

	"clawbench/internal/apphost"
)

// TestAppMCPServersFromManifests pins the conversion from a manifest's mcp
// entries to the platform's server shape, including resolving a relative stdio
// command against the app directory.
func TestAppMCPServersFromManifests(t *testing.T) {
	reg := apphost.NewRegistry(t.TempDir())
	dir := reg.Dir("mcp-app")
	if err := os.MkdirAll(filepath.Join(dir, "bin"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "bin", "server"), []byte("x"), 0o755); err != nil {
		t.Fatal(err)
	}
	manifest := `{
		"id": "mcp-app",
		"name": "MCP App",
		"kind": "frontend",
		"mcp": [
			{"name": "remote", "transport": "http", "url": "https://mcp.example.com"},
			{"name": "local", "transport": "stdio", "command": "bin/server"},
			{"name": "go-run", "transport": "stdio", "command": "go", "args": ["run", "{{APP_DIR}}/mcp/main.go"]}
		]
	}`
	if err := os.WriteFile(filepath.Join(dir, "manifest.json"), []byte(manifest), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := reg.Reload(); err != nil {
		t.Fatal(err)
	}

	rt := &AppHostRuntime{Registry: reg}
	got := rt.appMCPServers()
	if len(got) != 3 {
		t.Fatalf("got %d servers, want 3", len(got))
	}
	byName := make(map[string]struct {
		cmd  string
		url  string
		args []string
		env  map[string]string
	}, len(got))
	for _, s := range got {
		byName[s.Name] = struct {
			cmd  string
			url  string
			args []string
			env  map[string]string
		}{s.Command, s.URL, s.Args, s.Env}
	}
	if byName["remote"].url != "https://mcp.example.com" {
		t.Fatalf("http server url = %q", byName["remote"].url)
	}
	if byName["remote"].cmd != "" {
		t.Fatalf("http server must not get a command: %q", byName["remote"].cmd)
	}
	if want := filepath.Join(dir, "bin", "server"); byName["local"].cmd != want {
		t.Fatalf("stdio command = %q, want %q", byName["local"].cmd, want)
	}
	// {{APP_DIR}} 必须换成应用绝对目录：MCP 进程的工作目录是项目，不是应用目录。
	// The placeholder is substituted into the author's string as-is, so the
	// separator after {{APP_DIR}} stays "/" on every platform.
	wantArg := dir + "/mcp/main.go"
	if got := byName["go-run"].args[1]; got != wantArg {
		t.Fatalf("arg = %q, want %q", got, wantArg)
	}
	// 应用 MCP 进程拿不到主进程的变量，平台必须把应用目录写进 env。
	if got := byName["go-run"].env["CLAWBENCH_APP_DIR"]; got != dir {
		t.Fatalf("CLAWBENCH_APP_DIR = %q, want %q", got, dir)
	}
}
