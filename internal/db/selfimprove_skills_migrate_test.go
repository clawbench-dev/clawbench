package db

import (
	"database/sql"
	"os"
	"path/filepath"
	"testing"

	"clawbench/internal/model"
	"clawbench/internal/store"

	_ "modernc.org/sqlite"
)

// TestMigrateProjectSkillsIntoProject: a project-scoped managed skill used to
// live under {DataDir}/self-improve/skills/p<id>/; it must move into the
// project's own .clawbench/skills/, while the global tree stays untouched.
func TestMigrateProjectSkillsIntoProject(t *testing.T) {
	withTempDataDir(t)

	d, err := sql.Open("sqlite", ":memory:")
	if err != nil {
		t.Fatal(err)
	}
	d.SetMaxOpenConns(1)
	defer d.Close()
	if _, err := d.Exec(`CREATE TABLE projects (id INTEGER PRIMARY KEY, path TEXT NOT NULL)`); err != nil {
		t.Fatal(err)
	}
	projectDir := filepath.Join(model.DataDir, "proj-one")
	if _, err := d.Exec(`INSERT INTO projects (id, path) VALUES (1, ?)`, projectDir); err != nil {
		t.Fatal(err)
	}
	cleanup := store.SetDBForTest(d, d)
	defer cleanup()

	legacy := filepath.Join(model.DataDir, "self-improve", "skills", "p1", "deploy")
	if err := os.MkdirAll(legacy, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(legacy, "SKILL.md"), []byte("---\nname: deploy\ndescription: d\n---\n\n# body\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	global := filepath.Join(model.DataDir, "self-improve", "skills", "global", "keep")
	if err := os.MkdirAll(global, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(global, "SKILL.md"), []byte("---\nname: keep\ndescription: d\n---\n\n# body\n"), 0o644); err != nil {
		t.Fatal(err)
	}

	if !MigrateProjectSkillsIntoProject() {
		t.Fatal("the migration must report completion")
	}

	moved := filepath.Join(projectDir, ".clawbench", "skills", "deploy", "SKILL.md")
	if _, err := os.Stat(moved); err != nil {
		t.Fatalf("the project skill must land in the project's .clawbench/skills: %v", err)
	}
	if _, err := os.Stat(legacy); !os.IsNotExist(err) {
		t.Fatalf("the old p1 folder must be gone once emptied, err=%v", err)
	}
	if _, err := os.Stat(filepath.Join(global, "SKILL.md")); err != nil {
		t.Fatalf("the global tree must stay untouched: %v", err)
	}

	// A second run is a no-op.
	if !MigrateProjectSkillsIntoProject() {
		t.Fatal("re-running must still report completion")
	}
}

// A project id that no longer resolves (deleted project) leaves the folder in
// place: there is nowhere to move it to.
func TestMigrateProjectSkillsIntoProject_UnknownProjectIsLeftAlone(t *testing.T) {
	withTempDataDir(t)

	d, err := sql.Open("sqlite", ":memory:")
	if err != nil {
		t.Fatal(err)
	}
	d.SetMaxOpenConns(1)
	defer d.Close()
	if _, err := d.Exec(`CREATE TABLE projects (id INTEGER PRIMARY KEY, path TEXT NOT NULL)`); err != nil {
		t.Fatal(err)
	}
	cleanup := store.SetDBForTest(d, d)
	defer cleanup()

	orphan := filepath.Join(model.DataDir, "self-improve", "skills", "p9", "ghost")
	if err := os.MkdirAll(orphan, 0o755); err != nil {
		t.Fatal(err)
	}
	if !MigrateProjectSkillsIntoProject() {
		t.Fatal("an unresolvable project must not fail the migration")
	}
	if _, err := os.Stat(orphan); err != nil {
		t.Fatalf("the folder must be left in place: %v", err)
	}
}
