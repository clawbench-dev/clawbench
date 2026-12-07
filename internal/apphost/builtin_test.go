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
