package tools

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"clawbench/internal/skill"
)

// skill_write is the only way the loop may change a skill, so its refusals are
// the contract: every rule below is a thing the code enforces rather than asks
// for in a prompt. The tests assert the REFUSAL, not just the happy path —
// "the model was told not to" is what this tool exists to replace.

// managedSkill builds one managed skill on disk and returns its Skill entry.
func managedSkill(t *testing.T, root, name, body string) skill.Skill {
	t.Helper()
	dir := filepath.Join(root, name)
	p := writeSkillMD(t, dir, body)
	return skill.Skill{
		Name:        name,
		Description: "a managed skill",
		Path:        p,
		Source:      skill.Source{Kind: skill.SourceUserDir, Label: "self-improve", Dir: root, Managed: true},
	}
}

func skillBodyOf(t *testing.T, s skill.Skill) string {
	t.Helper()
	b, err := os.ReadFile(s.Path)
	if err != nil {
		t.Fatalf("read %s: %v", s.Path, err)
	}
	return string(b)
}

// TestSkillWrite_PatchesOneOccurrence pins the happy path: the quoted text is
// replaced in place and everything else is untouched.
func TestSkillWrite_PatchesOneOccurrence(t *testing.T) {
	root := t.TempDir()
	s := managedSkill(t, root, "deploy", "---\nname: deploy\ndescription: Ship it.\n---\n\n## Steps\n\n- Run the release script.\n")

	got := (SkillWriteTool{Lookup: staticLookup(s)}).Run(Env{}, mustArgs(t, map[string]any{
		"name":       "deploy",
		"old_string": "- Run the release script.",
		"new_string": "- Run the release script with --verify.",
	}))
	if got.IsError {
		t.Fatalf("a valid patch must succeed, got %q", got.Text)
	}
	body := skillBodyOf(t, s)
	if !strings.Contains(body, "--verify") {
		t.Fatalf("the patch did not land: %s", body)
	}
	if !strings.Contains(body, "## Steps") {
		t.Fatalf("the patch rewrote more than the quoted text: %s", body)
	}
}

// TestSkillWrite_RefusesANonManagedSkill pins rule 1: a user's own skill (or a
// git checkout, or a market install) is listed by skill_list but must never be
// writable.
func TestSkillWrite_RefusesANonManagedSkill(t *testing.T) {
	root := t.TempDir()
	dir := filepath.Join(root, "handwritten")
	p := writeSkillMD(t, dir, "---\nname: handwritten\ndescription: Mine.\n---\n\nbody\n")
	s := skill.Skill{Name: "handwritten", Path: p, Source: skill.Source{Kind: skill.SourceUserDir, Dir: root}}

	res := (SkillWriteTool{Lookup: staticLookup(s)}).Run(Env{}, mustArgs(t, map[string]any{
		"name":       "handwritten",
		"old_string": "body",
		"new_string": "changed",
	}))
	if !res.IsError {
		t.Fatal("a skill the loop does not own must not be writable")
	}
	if !strings.Contains(res.Text, "not a managed skill") {
		t.Fatalf("the refusal must say why, got %q", res.Text)
	}
	if strings.Contains(skillBodyOf(t, s), "changed") {
		t.Fatal("the file must be untouched after a refusal")
	}
}

// TestSkillWrite_RequiresAnExactSingleMatch pins rule 3: zero matches and
// several matches are both refusals — never a best guess about where the text
// was meant to go.
func TestSkillWrite_RequiresAnExactSingleMatch(t *testing.T) {
	root := t.TempDir()
	s := managedSkill(t, root, "deploy", "---\nname: deploy\ndescription: Ship it.\n---\n\n- step\n- step\n")

	tool := SkillWriteTool{Lookup: staticLookup(s)}

	zero := tool.Run(Env{}, mustArgs(t, map[string]any{"name": "deploy", "old_string": "nope", "new_string": "yes"}))
	if !zero.IsError || !strings.Contains(zero.Text, "does not occur") {
		t.Fatalf("a quote that is not in the file must be refused, got %q", zero.Text)
	}

	several := tool.Run(Env{}, mustArgs(t, map[string]any{"name": "deploy", "old_string": "- step", "new_string": "- other"}))
	if !several.IsError || !strings.Contains(several.Text, "occurs 2 times") {
		t.Fatalf("an ambiguous quote must be refused, got %q", several.Text)
	}
	if n := strings.Count(skillBodyOf(t, s), "- step"); n != 2 {
		t.Fatalf("the file must be untouched after a refusal, has %d occurrences", n)
	}
}

// TestSkillWrite_RequiresAReadFirst pins rule 2: a skill this run has not opened
// with skill_read cannot be patched. Reading it marks it, and the same patch
// then succeeds.
func TestSkillWrite_RequiresAReadFirst(t *testing.T) {
	root := t.TempDir()
	s := managedSkill(t, root, "deploy", "---\nname: deploy\ndescription: Ship it.\n---\n\n- step\n")

	marks := NewSkillReadMarks()
	write := SkillWriteTool{Lookup: staticLookup(s), ReadMarks: marks}
	args := mustArgs(t, map[string]any{"name": "deploy", "old_string": "- step", "new_string": "- better step"})

	if res := write.Run(Env{}, args); !res.IsError || !strings.Contains(res.Text, "has not been opened") {
		t.Fatalf("patching an unread skill must be refused, got %q", res.Text)
	}

	// skill_read marks it…
	(SkillReadTool{Lookup: staticLookup(s), Marks: marks}).Run(Env{}, mustArgs(t, map[string]any{"name": "deploy"}))

	// …and the same write now lands.
	if res := write.Run(Env{}, args); res.IsError {
		t.Fatalf("after a read the patch must succeed, got %q", res.Text)
	}
	if !strings.Contains(skillBodyOf(t, s), "- better step") {
		t.Fatal("the patch did not land after the read")
	}
}

// TestSkillWrite_RefusesAPatchThatBreaksTheSkill pins rule 5: the file must
// still be a skill afterwards (frontmatter with name and description, and a
// body).
func TestSkillWrite_RefusesAPatchThatBreaksTheSkill(t *testing.T) {
	root := t.TempDir()
	s := managedSkill(t, root, "deploy", "---\nname: deploy\ndescription: Ship it.\n---\n\n- step\n")

	// Deleting the only body text would leave the skill without instructions.
	res := (SkillWriteTool{Lookup: staticLookup(s)}).Run(Env{}, mustArgs(t, map[string]any{
		"name":       "deploy",
		"old_string": "- step",
		"new_string": " ",
	}))
	if !res.IsError {
		t.Fatal("a patch that empties the body must be refused")
	}
	if !strings.Contains(skillBodyOf(t, s), "- step") {
		t.Fatal("the file must be untouched after a refusal")
	}
}

// TestSkillWrite_AnnouncesWrite: a successful patch announces the write once
// and takes effect immediately (there is no history or revert).
func TestSkillWrite_AnnouncesWrite(t *testing.T) {
	root := t.TempDir()
	before := "---\nname: deploy\ndescription: Ship it.\n---\n\n- step\n"
	s := managedSkill(t, root, "deploy", before)

	var announced int
	write := SkillWriteTool{
		Lookup: staticLookup(s),
		Writer: SkillWriter{
			Announce: func(string) { announced++ },
		},
	}
	if res := write.Run(Env{}, mustArgs(t, map[string]any{"name": "deploy", "old_string": "- step", "new_string": "- better"})); res.IsError {
		t.Fatalf("the patch must succeed, got %q", res.Text)
	}
	if announced != 1 {
		t.Fatalf("the write must be announced once, got %d", announced)
	}
	if !strings.Contains(skillBodyOf(t, s), "- better") {
		t.Fatal("the patch must take effect immediately")
	}
}

// TestSkillWrite_Create pins the create path: it needs a description and a body,
// sets a skill up that still validates, and is gated on AllowCreate.
func TestSkillWrite_Create(t *testing.T) {
	root := t.TempDir()
	anchor := managedSkill(t, root, "anchor", "---\nname: anchor\ndescription: Existing.\n---\n\n- step\n")

	lookup := staticLookup(anchor)
	if res := (SkillWriteTool{Lookup: lookup, CreateDir: root}).Run(Env{}, mustArgs(t, map[string]any{
		"name": "brand-new", "action": "create", "description": "Do a thing.", "body": "# Do a thing\n\n## 步骤\n\n1. do it",
	})); !res.IsError {
		t.Fatal("create must be refused when AllowCreate is off")
	}

	res := (SkillWriteTool{Lookup: lookup, AllowCreate: true, CreateDir: root}).Run(Env{}, mustArgs(t, map[string]any{
		"name": "brand-new", "action": "create", "description": "Do a thing.", "body": "# Do a thing\n\n## 步骤\n\n1. do it",
	}))
	if res.IsError {
		t.Fatalf("create must succeed, got %q", res.Text)
	}
	p := filepath.Join(root, "brand-new", "SKILL.md")
	data, err := os.ReadFile(p)
	if err != nil {
		t.Fatalf("the new skill was not written at %s: %v", p, err)
	}
	if !strings.Contains(string(data), "name: brand-new") || !strings.Contains(string(data), "1. do it") {
		t.Fatalf("the new skill looks wrong: %s", data)
	}
}

// TestSkillWrite_CreateWithEmptyLibrary pins the bug this fix is about: the
// FIRST skill has to be creatable.
//
// The create directory used to be derived from an existing managed skill's
// path, so an empty library could never receive a skill — the tool answered
// "there is no managed skill to create next to" forever. The directory is now
// passed in, so an empty lookup is enough.
func TestSkillWrite_CreateWithEmptyLibrary(t *testing.T) {
	root := t.TempDir()

	res := (SkillWriteTool{
		Lookup:      staticLookup(), // nothing managed yet
		AllowCreate: true,
		CreateDir:   root,
	}).Run(Env{}, mustArgs(t, map[string]any{
		"name": "release-notes", "action": "create",
		"description": "How to write release notes.", "body": "# Release notes\n\n## 步骤\n\n1. group by user-visible change",
	}))
	if res.IsError {
		t.Fatalf("the first skill must be creatable, got %q", res.Text)
	}
	if _, err := os.ReadFile(filepath.Join(root, "release-notes", "SKILL.md")); err != nil {
		t.Fatalf("the first skill was not written: %v", err)
	}
}

// TestSkillWrite_CreateNeedsADirectory pins that create does not silently fall
// back to some other place when the caller named no directory: a skill written
// outside the managed root would be invisible to the panel and to injection.
func TestSkillWrite_CreateNeedsADirectory(t *testing.T) {
	root := t.TempDir()
	anchor := managedSkill(t, root, "anchor", "---\nname: anchor\ndescription: Existing.\n---\n\n- step\n")

	res := (SkillWriteTool{Lookup: staticLookup(anchor), AllowCreate: true}).Run(Env{}, mustArgs(t, map[string]any{
		"name": "brand-new", "action": "create", "description": "Do a thing.", "body": "# Do a thing\n\n## 步骤\n\n1. do it",
	}))
	if !res.IsError {
		t.Fatal("create must be refused when no directory was configured")
	}
	if !strings.Contains(res.Text, "managed skills directory") {
		t.Fatalf("the refusal must name the missing directory, got %q", res.Text)
	}
}

// TestSkillWrite_CreateRefusesAnUnusableName pins the path fence: the name
// becomes a directory, so anything that could escape the root or that the
// scanner could not read back is refused rather than written.
func TestSkillWrite_CreateRefusesAnUnusableName(t *testing.T) {
	root := t.TempDir()
	tool := SkillWriteTool{Lookup: staticLookup(), AllowCreate: true, CreateDir: root}

	for _, name := range []string{"../escape", "has space", "UPPER", "a/b", ""} {
		res := tool.Run(Env{}, mustArgs(t, map[string]any{
			"name": name, "action": "create", "description": "Do a thing.", "body": "# Do a thing\n\n## 步骤\n\n1. do it",
		}))
		if !res.IsError {
			t.Fatalf("name %q must be refused", name)
		}
	}
	if _, err := os.Stat(filepath.Join(filepath.Dir(root), "escape")); err == nil {
		t.Fatal("a name with ../ must not write outside the configured directory")
	}
}

// TestSkillWrite_CreateRefusesALongDescription pins the description budget: the
// skill table cuts a long description off, so anything past it is routing signal
// that can never be read.
func TestSkillWrite_CreateRefusesALongDescription(t *testing.T) {
	root := t.TempDir()
	anchor := managedSkill(t, root, "anchor", "---\nname: anchor\ndescription: Existing.\n---\n\n- step\n")

	res := (SkillWriteTool{Lookup: staticLookup(anchor), AllowCreate: true, CreateDir: root}).Run(Env{}, mustArgs(t, map[string]any{
		"name":        "brand-new",
		"action":      "create",
		"description": strings.Repeat("字", skillWriteDescRunes+1),
		"body":        "# Do a thing\n\n## 步骤\n\n1. do it",
	}))
	if !res.IsError {
		t.Fatal("a description past the budget must be refused")
	}
	if !strings.Contains(res.Text, "character budget") {
		t.Fatalf("the refusal must name the budget, got %q", res.Text)
	}
}

// TestSkillWrite_RefusesToCreateAnExistingSkill pins that create cannot be used
// as a way to overwrite a skill that is already there.
func TestSkillWrite_RefusesToCreateAnExistingSkill(t *testing.T) {
	root := t.TempDir()
	anchor := managedSkill(t, root, "anchor", "---\nname: anchor\ndescription: Existing.\n---\n\n- step\n")

	res := (SkillWriteTool{Lookup: staticLookup(anchor), AllowCreate: true, CreateDir: root}).Run(Env{}, mustArgs(t, map[string]any{
		"name": "anchor", "action": "create", "description": "Do a thing.", "body": "# Do a thing\n\n## 步骤\n\n1. do it",
	}))
	if !res.IsError || !strings.Contains(res.Text, "already exists") {
		t.Fatalf("creating over an existing skill must be refused, got %q", res.Text)
	}
}

// TestSkillWrite_ReadMarkIsPerFile: reading a skill in one scope must not
// satisfy the read-before-write guard for a same-named skill in another scope.
func TestSkillWrite_ReadMarkIsPerFile(t *testing.T) {
	rootA := t.TempDir()
	rootB := t.TempDir()
	a := managedSkill(t, rootA, "deploy", "---\nname: deploy\ndescription: Global.\n---\n\n- step\n")
	b := managedSkill(t, rootB, "deploy", "---\nname: deploy\ndescription: Project.\n---\n\n- step\n")

	marks := NewSkillReadMarks()
	// Read the global one.
	(SkillReadTool{Lookup: staticLookup(a), Marks: marks}).Run(Env{}, mustArgs(t, map[string]any{"name": "deploy"}))

	// Patching the project one is still a write without a read.
	res := (SkillWriteTool{Lookup: staticLookup(b), ReadMarks: marks}).Run(Env{}, mustArgs(t, map[string]any{
		"name": "deploy", "old_string": "- step", "new_string": "- better",
	}))
	if !res.IsError || !strings.Contains(res.Text, "has not been opened") {
		t.Fatalf("reading another scope's skill must not unblock this write, got %q", res.Text)
	}
}
