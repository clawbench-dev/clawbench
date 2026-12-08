package apphost

import (
	"archive/zip"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// --- archive entry names ----------------------------------------------------

func TestSafeArchiveName(t *testing.T) {
	cases := []struct {
		in   string
		want string
		ok   bool
	}{
		{"index.html", "index.html", true},
		{"app/index.html", "app/index.html", true},
		{"app\\index.html", "app/index.html", true},
		{"./app/index.html", "app/index.html", true},
		{"../escape.txt", "", false},
		{"app/../../escape.txt", "", false},
		{"/etc/passwd", "", false},
		{"C:/Windows/system32", "", false},
		{".", "", false},
		{"..", "", false},
	}
	for _, c := range cases {
		got, ok := safeArchiveName(c.in)
		if ok != c.ok || got != c.want {
			t.Errorf("safeArchiveName(%q) = %q, %v; want %q, %v", c.in, got, ok, c.want, c.ok)
		}
	}
}

// --- app root discovery -----------------------------------------------------

func TestAppRootIn(t *testing.T) {
	root := t.TempDir()
	// A manifest at the top level is the root.
	if err := os.WriteFile(filepath.Join(root, ManifestFileName), []byte(validManifest), 0o644); err != nil {
		t.Fatal(err)
	}
	if got, err := appRootIn(root); err != nil || got != root {
		t.Fatalf("appRootIn = %q, %v; want the root", got, err)
	}

	// One wrapper directory is unwrapped, repeatedly.
	nested := t.TempDir()
	inner := filepath.Join(nested, "repo-main", "hello")
	if err := os.MkdirAll(inner, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(inner, ManifestFileName), []byte(validManifest), 0o644); err != nil {
		t.Fatal(err)
	}
	if got, err := appRootIn(nested); err != nil || got != inner {
		t.Fatalf("appRootIn(nested) = %q, %v; want %q", got, err, inner)
	}

	// Two candidates is ambiguous: refuse instead of guessing.
	ambiguous := t.TempDir()
	for _, name := range []string{"a", "b"} {
		if err := os.MkdirAll(filepath.Join(ambiguous, name), 0o755); err != nil {
			t.Fatal(err)
		}
	}
	if _, err := appRootIn(ambiguous); err == nil {
		t.Fatal("two subdirectories without a manifest must be refused")
	}

	// Dot-directories and __MACOSX do not count as candidates.
	junk := t.TempDir()
	for _, name := range []string{".git", "__MACOSX", "hello"} {
		if err := os.MkdirAll(filepath.Join(junk, name), 0o755); err != nil {
			t.Fatal(err)
		}
	}
	if err := os.WriteFile(filepath.Join(junk, "hello", ManifestFileName), []byte(validManifest), 0o644); err != nil {
		t.Fatal(err)
	}
	if got, err := appRootIn(junk); err != nil || got != filepath.Join(junk, "hello") {
		t.Fatalf("appRootIn(junk) = %q, %v", got, err)
	}

	// Empty directory: nothing to install.
	if _, err := appRootIn(t.TempDir()); err == nil {
		t.Fatal("an empty directory must be refused")
	}
}

// --- staging and committing -------------------------------------------------

func TestStageArchiveSkipsMacOSJunkAndDirectories(t *testing.T) {
	root := t.TempDir()
	reg := NewRegistry(root)
	archive := writeZip(t, map[string]string{
		ManifestFileName:      validManifest,
		"index.html":          "<html></html>",
		"__MACOSX/._manifest": "junk",
		"assets/logo.txt":     "logo",
	})
	staged, err := reg.StageArchive(archive)
	if err != nil {
		t.Fatalf("stage: %v", err)
	}
	defer staged.Cleanup()
	if staged.ID != "hello" || staged.Kind != KindFrontend || staged.Replaced {
		t.Fatalf("staged = %+v", staged)
	}
	if _, err := os.Stat(filepath.Join(staged.appDir, "assets", "logo.txt")); err != nil {
		t.Fatalf("nested file missing: %v", err)
	}
	if _, err := os.Stat(filepath.Join(staged.appDir, "__MACOSX")); !os.IsNotExist(err) {
		t.Fatalf("__MACOSX must be skipped, got %v", err)
	}
}

func TestStageArchiveRejectsAnUnreadableArchive(t *testing.T) {
	reg := NewRegistry(t.TempDir())
	notZip := filepath.Join(t.TempDir(), "not-a.zip")
	if err := os.WriteFile(notZip, []byte("hello"), 0o644); err != nil {
		t.Fatal(err)
	}
	_, err := reg.StageArchive(notZip)
	if !errors.Is(err, ErrNotAnApp) {
		t.Fatalf("err = %v, want ErrNotAnApp", err)
	}
}

func TestStageArchiveRejectsTooManyEntries(t *testing.T) {
	path := filepath.Join(t.TempDir(), "big.zip")
	f, err := os.Create(path)
	if err != nil {
		t.Fatal(err)
	}
	zw := zip.NewWriter(f)
	for i := 0; i <= maxInstallFiles; i++ {
		if _, err := zw.Create("f" + string(rune('a'+i%26)) + "-" + itoa(i)); err != nil {
			t.Fatal(err)
		}
	}
	if err := zw.Close(); err != nil {
		t.Fatal(err)
	}
	if err := f.Close(); err != nil {
		t.Fatal(err)
	}
	reg := NewRegistry(t.TempDir())
	if _, err := reg.StageArchive(path); err == nil {
		t.Fatal("an archive over the entry cap must be refused")
	}
}

func TestCommitInstallsAndReplaces(t *testing.T) {
	root := t.TempDir()
	reg := NewRegistry(root)

	staged, err := reg.StageArchive(writeZip(t, map[string]string{
		ManifestFileName: validManifest,
		"index.html":     "v1",
	}))
	if err != nil {
		t.Fatalf("stage: %v", err)
	}
	if err := staged.Commit(); err != nil {
		t.Fatalf("commit: %v", err)
	}
	if _, ok := reg.Get("hello"); !ok {
		t.Fatal("the app must be registered after commit")
	}
	body, err := os.ReadFile(filepath.Join(reg.Dir("hello"), "index.html"))
	if err != nil || string(body) != "v1" {
		t.Fatalf("installed body = %q, %v", body, err)
	}

	// Replacing moves the old copy aside first, so the new one wins.
	second, err := reg.StageArchive(writeZip(t, map[string]string{
		ManifestFileName: validManifest,
		"index.html":     "v2",
	}))
	if err != nil {
		t.Fatalf("stage replacement: %v", err)
	}
	if !second.Replaced {
		t.Fatal("the second install must be marked as a replacement")
	}
	if err := second.Commit(); err != nil {
		t.Fatalf("commit replacement: %v", err)
	}
	body, err = os.ReadFile(filepath.Join(reg.Dir("hello"), "index.html"))
	if err != nil || string(body) != "v2" {
		t.Fatalf("replaced body = %q, %v", body, err)
	}
	// No staging leftovers.
	entries, err := os.ReadDir(root)
	if err != nil {
		t.Fatal(err)
	}
	for _, e := range entries {
		if strings.HasPrefix(e.Name(), stagingPrefix) {
			t.Fatalf("staging directory left behind: %s", e.Name())
		}
	}
}

func TestCleanupRemovesTheStagingDirectory(t *testing.T) {
	reg := NewRegistry(t.TempDir())
	staged, err := reg.StageArchive(writeZip(t, map[string]string{
		ManifestFileName: validManifest,
		"index.html":     "x",
	}))
	if err != nil {
		t.Fatalf("stage: %v", err)
	}
	stage := staged.stage
	staged.Cleanup()
	if _, err := os.Stat(stage); !os.IsNotExist(err) {
		t.Fatalf("staging directory survived cleanup: %v", err)
	}
	var nilStaged *Staged
	nilStaged.Cleanup() // must not panic
}

// --- built-in seeding -------------------------------------------------------

func TestSeedBuiltinAppsCopiesOnceAndKeepsUserEdits(t *testing.T) {
	root := t.TempDir()
	if err := SeedBuiltinApps(root); err != nil {
		t.Fatalf("seed: %v", err)
	}
	if _, err := os.Stat(filepath.Join(root, builtinMarker)); err != nil {
		t.Fatalf("marker missing: %v", err)
	}
	entries, err := os.ReadDir(root)
	if err != nil {
		t.Fatal(err)
	}
	var seeded string
	for _, e := range entries {
		if e.IsDir() {
			seeded = e.Name()
			break
		}
	}
	if seeded == "" {
		t.Fatal("no sample app was copied")
	}

	// A user edit survives a second run, and a deleted app stays deleted
	// because the marker is present.
	edited := filepath.Join(root, seeded, "user-note.txt")
	if err := os.WriteFile(edited, []byte("mine"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := SeedBuiltinApps(root); err != nil {
		t.Fatalf("second seed: %v", err)
	}
	if _, err := os.Stat(edited); err != nil {
		t.Fatalf("the user's file was overwritten: %v", err)
	}
	if err := os.RemoveAll(filepath.Join(root, seeded)); err != nil {
		t.Fatal(err)
	}
	if err := SeedBuiltinApps(root); err != nil {
		t.Fatalf("third seed: %v", err)
	}
	if _, err := os.Stat(filepath.Join(root, seeded)); !os.IsNotExist(err) {
		t.Fatalf("a deleted sample app must stay deleted, got %v", err)
	}
}

func TestSeedBuiltinAppsReportsAnUnusableRoot(t *testing.T) {
	blocker := filepath.Join(t.TempDir(), "file")
	if err := os.WriteFile(blocker, []byte("x"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := SeedBuiltinApps(filepath.Join(blocker, "apps")); err == nil {
		t.Fatal("a root under a regular file must fail")
	}
}

// --- card declarations ------------------------------------------------------

func TestValidateCardReadPathRejectsEscapes(t *testing.T) {
	cases := map[string]bool{
		"/api/todos/{{id}}":     true,
		"api/todos/{{id}}":      false,
		"/api/todos":            false,
		"/api/{{id}}/../secret": false,
		"/api//{{id}}":          false,
		"/api\\{{id}}":          false,
		"/api/%2e%2e/{{id}}":    false,
		"/api/%2F/{{id}}":       false,
	}
	for path, ok := range cases {
		err := validateCardReadPath(path)
		if ok && err != nil {
			t.Errorf("%q: unexpected error %v", path, err)
		}
		if !ok && err == nil {
			t.Errorf("%q: expected an error", path)
		}
	}
}

func TestCardSpecsCarryAVersionFromTheEntryFile(t *testing.T) {
	root := t.TempDir()
	reg := NewRegistry(root)
	staged, err := reg.StageArchive(writeZip(t, map[string]string{
		ManifestFileName: `{"id":"hello","name":"Hello","kind":"hosted","entry":"index.html",
			"command":["true"],
			"card":{"tag":"hello-card","title":"Hello","prompt":"show todos","promptScope":"always","readPath":"/api/todos/{{id}}"}}`,
		"index.html": "x",
		"card.js":    "export default {}",
	}))
	if err != nil {
		t.Fatalf("stage: %v", err)
	}
	if err := staged.Commit(); err != nil {
		t.Fatalf("commit: %v", err)
	}
	specs := reg.CardSpecs()
	if len(specs) != 1 || specs[0].Tag != "hello-card" {
		t.Fatalf("specs = %+v", specs)
	}
	if specs[0].Version == "" {
		t.Fatal("the card version must come from the entry file's mtime")
	}
}

func itoa(n int) string {
	if n == 0 {
		return "0"
	}
	var digits []byte
	for n > 0 {
		digits = append([]byte{byte('0' + n%10)}, digits...)
		n /= 10
	}
	return string(digits)
}
