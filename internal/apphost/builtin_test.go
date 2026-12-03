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
	m, ok := reg.Get("task-card")
	if !ok {
		t.Fatal("task-card was not seeded")
	}
	spec, ok := m.CardSpec()
	if !ok || spec.Tag != "scheduled-task" {
		t.Fatalf("card spec = %+v, ok=%v", spec, ok)
	}
	if !m.HasCapability(CapabilityCardRead) {
		t.Fatal("seeded card does not declare card.read")
	}
	if !m.Hidden {
		t.Fatal("a card-only app must not appear in the dock")
	}
}

func TestSeedBuiltinAppsKeepsUserEditsAndDeletions(t *testing.T) {
	root := t.TempDir()
	if err := SeedBuiltinApps(root); err != nil {
		t.Fatalf("seed: %v", err)
	}

	edited := filepath.Join(root, "task-card", "card.js")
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

	if err := os.RemoveAll(filepath.Join(root, "task-card")); err != nil {
		t.Fatal(err)
	}
	if err := SeedBuiltinApps(root); err != nil {
		t.Fatalf("third seed: %v", err)
	}
	if _, err := os.Stat(filepath.Join(root, "task-card")); !os.IsNotExist(err) {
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

func TestBuiltinCardFilesExist(t *testing.T) {
	for _, name := range []string{"index.html", "card.js", "card.css"} {
		if _, err := os.Stat(filepath.Join("builtin", "task-card", name)); err != nil {
			t.Fatalf("%s: %v", name, err)
		}
	}
	html, err := os.ReadFile(filepath.Join("builtin", "task-card", "index.html"))
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(html), "/clawbench-app-client.js") {
		t.Fatal("card page does not load the SDK")
	}
}
