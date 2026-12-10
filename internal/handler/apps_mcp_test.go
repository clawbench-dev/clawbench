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
			{"name": "local", "transport": "stdio", "command": "bin/server"}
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
	if len(got) != 2 {
		t.Fatalf("got %d servers, want 2", len(got))
	}
	byName := make(map[string]struct{ cmd, url string }, len(got))
	for _, s := range got {
		byName[s.Name] = struct{ cmd, url string }{s.Command, s.URL}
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
}
