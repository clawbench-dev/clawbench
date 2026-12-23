package tools

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"clawbench/internal/skill"
)

// The refusal paths are the contract: skill_write exists to replace "the model
// was told not to". Every rule below is enforced in code, so each refusal is
// asserted by message and by the file being left untouched.

func TestSkillWrite_RejectsUnknownAction(t *testing.T) {
	root := t.TempDir()
	s := managedSkill(t, root, "deploy", "---\nname: deploy\ndescription: Ship it.\n---\n\n- step\n")
	res := (SkillWriteTool{Lookup: staticLookup(s)}).Run(Env{}, mustArgs(t, map[string]any{
		"name":   "deploy",
		"action": "delete",
	}))
	if !res.IsError || !strings.Contains(res.Text, "unknown action") {
		t.Fatalf("an unknown action must be refused, got %q", res.Text)
	}
	if !strings.Contains(skillBodyOf(t, s), "- step") {
		t.Fatal("the file must be untouched")
	}
}

func TestSkillWrite_RequiresAName(t *testing.T) {
	root := t.TempDir()
	s := managedSkill(t, root, "deploy", "---\nname: deploy\ndescription: Ship it.\n---\n\n- step\n")
	res := (SkillWriteTool{Lookup: staticLookup(s)}).Run(Env{}, mustArgs(t, map[string]any{
		"name":       "   ",
		"old_string": "- step",
		"new_string": "- x",
	}))
	if !res.IsError || !strings.Contains(res.Text, "name is required") {
		t.Fatalf("a blank name must be refused, got %q", res.Text)
	}
}

func TestSkillWrite_UnknownSkillNameIsRefused(t *testing.T) {
	root := t.TempDir()
	s := managedSkill(t, root, "deploy", "---\nname: deploy\ndescription: Ship it.\n---\n\n- step\n")
	res := (SkillWriteTool{Lookup: staticLookup(s)}).Run(Env{}, mustArgs(t, map[string]any{
		"name":       "nope",
		"old_string": "- step",
		"new_string": "- x",
	}))
	if !res.IsError || !strings.Contains(res.Text, "No skill named") {
		t.Fatalf("an unknown skill must be refused with the skill_list hint, got %q", res.Text)
	}
}

// An ambiguous name (two sources carry it) is a refusal, not a guess: patching
// the wrong one would silently edit a skill the user never saw.
func TestSkillWrite_AmbiguousNameIsRefused(t *testing.T) {
	root := t.TempDir()
	one := managedSkill(t, root, "deploy", "---\nname: deploy\ndescription: Ship it.\n---\n\n- step\n")
	other := skill.Skill{
		Name:        "deploy",
		Description: "another one",
		Path:        writeSkillMD(t, t.TempDir()+"/deploy2", "---\nname: deploy\ndescription: Other.\n---\n\n- other\n"),
		Source:      skill.Source{Kind: skill.SourceUserDir, Dir: root},
	}
	res := (SkillWriteTool{Lookup: staticLookup(one, other)}).Run(Env{}, mustArgs(t, map[string]any{
		"name":       "deploy",
		"old_string": "- step",
		"new_string": "- x",
	}))
	if !res.IsError || !strings.Contains(res.Text, "matches 2 skills") {
		t.Fatalf("an ambiguous name must be refused, got %q", res.Text)
	}
	if !strings.Contains(skillBodyOf(t, one), "- step") {
		t.Fatal("no file may be touched on an ambiguous match")
	}
}

// A managed entry whose path is not a SKILL.md is refused rather than written
// somewhere the scanner would never read back.
func TestSkillWrite_RefusesANonMarkdownTarget(t *testing.T) {
	root := t.TempDir()
	s := skill.Skill{
		Name:        "deploy",
		Description: "Ship it.",
		Path:        root + "/deploy/notes.md",
		Source:      skill.Source{Kind: skill.SourceUserDir, Label: "self-improve", Dir: root, Managed: true},
	}
	res := (SkillWriteTool{Lookup: staticLookup(s)}).Run(Env{}, mustArgs(t, map[string]any{
		"name":       "deploy",
		"old_string": "- step",
		"new_string": "- x",
	}))
	if !res.IsError || !strings.Contains(res.Text, "does not point at a SKILL.md") {
		t.Fatalf("a non-SKILL.md target must be refused, got %q", res.Text)
	}
}

func TestSkillWrite_PatchRequiresOldAndNewString(t *testing.T) {
	root := t.TempDir()
	s := managedSkill(t, root, "deploy", "---\nname: deploy\ndescription: Ship it.\n---\n\n- step\n")
	tool := SkillWriteTool{Lookup: staticLookup(s)}

	noOld := tool.Run(Env{}, mustArgs(t, map[string]any{"name": "deploy", "new_string": "- x"}))
	if !noOld.IsError || !strings.Contains(noOld.Text, "old_string is required") {
		t.Fatalf("a patch without old_string must be refused, got %q", noOld.Text)
	}
	// A patch that only removes text is refused: the rule being replaced has to
	// stay readable.
	noNew := tool.Run(Env{}, mustArgs(t, map[string]any{"name": "deploy", "old_string": "- step"}))
	if !noNew.IsError || !strings.Contains(noNew.Text, "new_string is required") {
		t.Fatalf("a patch without new_string must be refused, got %q", noNew.Text)
	}
	if !strings.Contains(skillBodyOf(t, s), "- step") {
		t.Fatal("the file must be untouched after a refusal")
	}
}

func TestSkillWrite_PatchRefusesAnOversizedReplacement(t *testing.T) {
	root := t.TempDir()
	s := managedSkill(t, root, "deploy", "---\nname: deploy\ndescription: Ship it.\n---\n\n- step\n")
	huge := strings.Repeat("字", skillWriteMaxBodyRunes+1)
	res := (SkillWriteTool{Lookup: staticLookup(s)}).Run(Env{}, mustArgs(t, map[string]any{
		"name":       "deploy",
		"old_string": "- step",
		"new_string": huge,
	}))
	if !res.IsError || !strings.Contains(res.Text, "over the") {
		t.Fatalf("an oversized new_string must be refused, got %q", res.Text)
	}
}

// A patch whose new text equals the old one is a no-op: say so rather than
// reporting a successful write that changed nothing.
func TestSkillWrite_PatchThatChangesNothingIsRefused(t *testing.T) {
	root := t.TempDir()
	s := managedSkill(t, root, "deploy", "---\nname: deploy\ndescription: Ship it.\n---\n\n- step\n")
	marks := NewSkillReadMarks()
	marks.Mark(skillReadMarkKey(s))
	res := (SkillWriteTool{Lookup: staticLookup(s), ReadMarks: marks}).Run(Env{}, mustArgs(t, map[string]any{
		"name":       "deploy",
		"old_string": "- step",
		"new_string": "- step",
	}))
	if !res.IsError || !strings.Contains(res.Text, "identical to old_string") {
		t.Fatalf("a no-op patch must be refused, got %q", res.Text)
	}
}

// The write budget is per run: once the limit is reached every further write is
// refused, so a loop cannot churn the skill files forever.
func TestSkillWrite_EnforcesTheWriteBudget(t *testing.T) {
	root := t.TempDir()
	s := managedSkill(t, root, "deploy", "---\nname: deploy\ndescription: Ship it.\n---\n\n- step\n")
	marks := NewSkillReadMarks()
	marks.Mark(skillReadMarkKey(s))
	tool := SkillWriteTool{Lookup: staticLookup(s), ReadMarks: marks, MaxWrites: 1}.ForRun()

	first := tool.Run(Env{}, mustArgs(t, map[string]any{
		"name": "deploy", "old_string": "- step", "new_string": "- better step",
	}))
	if first.IsError {
		t.Fatalf("the first write must succeed, got %q", first.Text)
	}
	second := tool.Run(Env{}, mustArgs(t, map[string]any{
		"name": "deploy", "old_string": "- better step", "new_string": "- even better",
	}))
	if !second.IsError || !strings.Contains(second.Text, "上限") {
		t.Fatalf("the write past the budget must be refused, got %q", second.Text)
	}
	if !strings.Contains(skillBodyOf(t, s), "- better step") {
		t.Fatal("the refused write must not have landed")
	}
}

// create is refused outright when the run was not granted the ability.
func TestSkillWrite_CreateRequiresAllowCreate(t *testing.T) {
	dir := t.TempDir()
	res := (SkillWriteTool{Lookup: staticLookup(), CreateDir: dir}).Run(Env{}, mustArgs(t, map[string]any{
		"name":        "deploy",
		"action":      "create",
		"description": "Ship it.",
		"body":        "# Steps\n\n## 步骤\n\n1. run it\n",
	}))
	if !res.IsError || !strings.Contains(res.Text, "allow_create_skill") {
		t.Fatalf("create must be refused when not offered, got %q", res.Text)
	}
}

func TestSkillWrite_CreateRequiresDescriptionAndBody(t *testing.T) {
	dir := t.TempDir()
	tool := SkillWriteTool{Lookup: staticLookup(), AllowCreate: true, CreateDir: dir}

	noDesc := tool.Run(Env{}, mustArgs(t, map[string]any{
		"name": "deploy", "action": "create", "body": "# Steps\n",
	}))
	if !noDesc.IsError || !strings.Contains(noDesc.Text, "description is required") {
		t.Fatalf("a create without description must be refused, got %q", noDesc.Text)
	}
	noBody := tool.Run(Env{}, mustArgs(t, map[string]any{
		"name": "deploy", "action": "create", "description": "Ship it.",
	}))
	if !noBody.IsError || !strings.Contains(noBody.Text, "body is required") {
		t.Fatalf("a create without body must be refused, got %q", noBody.Text)
	}
}

func TestSkillWrite_CreateRefusesAnOversizedBody(t *testing.T) {
	dir := t.TempDir()
	tool := SkillWriteTool{Lookup: staticLookup(), AllowCreate: true, CreateDir: dir}
	res := tool.Run(Env{}, mustArgs(t, map[string]any{
		"name":        "deploy",
		"action":      "create",
		"description": "Ship it.",
		"body":        strings.Repeat("字", skillWriteMaxBodyRunes+1),
	}))
	if !res.IsError || !strings.Contains(res.Text, "over the") {
		t.Fatalf("an oversized body must be refused, got %q", res.Text)
	}
}

// The spec must advertise create only when the run may create: a tool that
// declares an action it will refuse wastes a round trip.
func TestSkillWrite_SpecDeclaresCreateOnlyWhenOffered(t *testing.T) {
	patchOnly := SkillWriteTool{}.Spec()
	if patchOnly.Name != toolSkillWriteName {
		t.Errorf("spec name = %q, want %q", patchOnly.Name, toolSkillWriteName)
	}
	if strings.Contains(patchOnly.Description, "action=create") {
		t.Errorf("create must not be advertised when it is off: %q", patchOnly.Description)
	}
	props := ArgsKeys(patchOnly)
	for _, name := range []string{argSkillName, "action", argOldString, argNewString, argDescription, argBody} {
		if _, ok := props[name]; !ok {
			t.Errorf("the spec must declare %q", name)
		}
	}
	if (SkillWriteTool{}).Guidelines() == nil {
		t.Error("the tool must carry its guidelines")
	}
	if (SkillWriteTool{}).Snippet() == "" {
		t.Error("the tool must carry a snippet")
	}

	withCreate := SkillWriteTool{AllowCreate: true}.Spec()
	if !strings.Contains(withCreate.Description, "action=create") {
		t.Errorf("create must be advertised when it is on: %q", withCreate.Description)
	}
	if props := ArgsKeys(withCreate); props["action"] == nil {
		t.Error("the create-enabled spec must still declare the action parameter")
	}
}

// validateSkillContent is the gate that keeps a written file a skill: it must
// report WHY, because the message goes back to the model.
func TestValidateSkillContent_ReportsEachFailure(t *testing.T) {
	cases := []struct {
		name    string
		content string
		want    string
	}{
		{"no frontmatter", "# Just a body\n", "starts with the YAML frontmatter"},
		{"frontmatter not closed", "---\nname: x\ndescription: y\n\nbody\n", "not closed"},
		{"empty body", "---\nname: x\ndescription: y\n---\n\n   \n", "body after the frontmatter is empty"},
		{"no name", "---\ndescription: y\n---\n\nbody\n", "no name field"},
		{"no description", "---\nname: x\n---\n\nbody\n", "no description field"},
		{"valid", "---\nname: x\ndescription: y\n---\n\nbody\n", ""},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			got := validateSkillContent(c.content)
			if c.want == "" {
				if got != "" {
					t.Fatalf("a valid skill must pass, got %q", got)
				}
				return
			}
			if !strings.Contains(got, c.want) {
				t.Fatalf("validateSkillContent = %q, want it to mention %q", got, c.want)
			}
		})
	}
}

// A created skill must be a how-to document, not a one-line note: the body
// needs a markdown heading and at least one step. Patches are exempt.
func TestValidateSkillBodyShape_RejectsAOneLineNote(t *testing.T) {
	cases := []struct {
		name string
		body string
		want string
	}{
		{"one sentence", "产物必须输出到 .clawbench-web/", "no markdown heading"},
		{"heading but no step", "## 适用\n改界面时用。", "no steps"},
		{"full how-to", "## 适用\n改界面时用。\n\n## 步骤\n\n1. 先看清单。\n2. 再改。", ""},
		{"bulleted steps", "# 改法\n\n- 先看清单\n- 再改", ""},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			got := validateSkillBodyShape(c.body)
			if c.want == "" {
				if got != "" {
					t.Fatalf("a proper body must pass, got %q", got)
				}
				return
			}
			if !strings.Contains(got, c.want) {
				t.Fatalf("validateSkillBodyShape = %q, want it to mention %q", got, c.want)
			}
		})
	}
}

// A patch that inserts a second --- block (a new header above the old one)
// must be refused: the scanner reads only the first block, so the skill would
// keep its old description while the panel showed the new one.
func TestValidateSkillContent_RejectsASecondFrontmatterBlock(t *testing.T) {
	dup := "---\nname: x\ndescription: new\n---\n\n---\nname: x\ndescription: old\n---\n\n# body\n"
	if got := validateSkillContent(dup); !strings.Contains(got, "second frontmatter") {
		t.Fatalf("a doubled frontmatter must be refused, got %q", got)
	}
	// A horizontal rule after the frontmatter is not a second block.
	hr := "---\nname: x\ndescription: y\n---\n\n# body\n\n---\n\nmore\n"
	if got := validateSkillContent(hr); got != "" {
		t.Fatalf("a horizontal rule is not a second frontmatter, got %q", got)
	}
}

// frontmatterHas is the field reader behind those messages: a field on a line
// of its own counts, a field only mentioned inside the body does not.
func TestFrontmatterHas_OnlyLooksAtTheFrontmatter(t *testing.T) {
	front := "name: deploy\ndescription: Ship it.\n"
	if !frontmatterHas(front, "name") {
		t.Error("name must be found")
	}
	if !frontmatterHas(front, "description") {
		t.Error("description must be found")
	}
	if frontmatterHas(front, "allowed-tools") {
		t.Error("an absent field must not be reported present")
	}
	if frontmatterHas(front, "nam") {
		t.Error("a prefix of a field name must not count")
	}
}

// clipForResult keeps the result short enough to read: a long quote is cut with
// an ellipsis rather than dumped whole.
func TestClipForResult(t *testing.T) {
	short := "short text"
	if got := clipForResult(short); got != short {
		t.Errorf("a short string must be returned as-is, got %q", got)
	}
	long := strings.Repeat("字", 80)
	got := clipForResult(long)
	if !strings.HasSuffix(got, "…") {
		t.Errorf("a long string must be clipped with an ellipsis, got %q", got)
	}
	if len([]rune(got)) > 41 {
		t.Errorf("the clipped string must be ~40 runes plus the ellipsis, got %d", len([]rune(got)))
	}
}

// SkillReadMarks is the "has this run seen the file" set behind rule 2. A
// zero-value set must work (the first Mark initializes it) and an unmarked path
// must answer false rather than panic.
func TestSkillReadMarks_ZeroValueIsUsable(t *testing.T) {
	var m SkillReadMarks
	if m.Has("nothing") {
		t.Error("an empty mark set must answer false")
	}
	m.Mark("deploy:/p/deploy/SKILL.md")
	if !m.Has("deploy:/p/deploy/SKILL.md") {
		t.Error("a marked path must answer true")
	}
	if m.Has("deploy:/other/SKILL.md") {
		t.Error("the path is part of the key: another scope must not be marked")
	}
}

// The mark key is per FILE, not per name: reading a same-named skill in another
// scope must not license patching this one.
func TestSkillReadMarkKey_IncludesThePath(t *testing.T) {
	a := skill.Skill{Name: "deploy", Path: "/a/deploy/SKILL.md"}
	b := skill.Skill{Name: "deploy", Path: "/b/deploy/SKILL.md"}
	if skillReadMarkKey(a) == skillReadMarkKey(b) {
		t.Errorf("two same-named skills in different directories must have different keys: %q", skillReadMarkKey(a))
	}
	if got := SkillReadMarkKeyForPath("deploy", "/a/deploy/SKILL.md"); got != skillReadMarkKey(a) {
		t.Errorf("the path-based key must match the skill-based one: %q vs %q", got, skillReadMarkKey(a))
	}
}

// managedCount is what the ambiguity message quotes: it must count only the
// entries the loop can actually edit.
func TestManagedCount(t *testing.T) {
	managed := skill.Skill{Name: "a", Source: skill.Source{Managed: true}}
	user := skill.Skill{Name: "b", Source: skill.Source{}}
	if got := managedCount([]skill.Skill{managed, user, managed}); got != 2 {
		t.Errorf("managedCount = %d, want 2", got)
	}
	if got := managedCount(nil); got != 0 {
		t.Errorf("managedCount(nil) = %d, want 0", got)
	}
}

// lookupSkills tolerates a nil lookup: a run with no skill source at all must
// degrade to "nothing available" instead of panicking.
func TestLookupSkills_NilLookupIsEmpty(t *testing.T) {
	if got := lookupSkills(nil); got != nil {
		t.Errorf("a nil lookup must answer nil, got %v", got)
	}
}

// matchSkills uses the canonical identity: a name that canonicalizes to nothing
// matches nothing (it would otherwise match every skill whose name is also
// empty).
func TestMatchSkills_EmptyKeyMatchesNothing(t *testing.T) {
	s := skill.Skill{Name: "", Path: "/x/SKILL.md"}
	if got := matchSkills([]skill.Skill{s}, "   "); len(got) != 0 {
		t.Errorf("a blank want must match nothing, got %v", got)
	}
}

// createDir cleans the configured path so a trailing slash or a ".." cannot move
// the write somewhere the caller did not name, and an unset directory is a
// refusal with a reason.
func TestSkillWriteCreateDir_ValidatesTheConfiguredDirectory(t *testing.T) {
	dir, why := (SkillWriteTool{}).createDir()
	if dir != "" || why == "" {
		t.Fatalf("an unset CreateDir must be refused with a reason, got %q / %q", dir, why)
	}
	// 期望值由 filepath.Join 算：createDir 用的是 filepath.Clean，Windows 上
	// "/tmp/a/../b/" 会归一成 `\tmp\b`，写死正斜杠的断言在那边永远不成立。
	got, why := (SkillWriteTool{CreateDir: "/tmp/a/../b/"}).createDir()
	if why != "" {
		t.Fatalf("a configured directory must be accepted, got %q", why)
	}
	if want := filepath.Join(string(filepath.Separator), "tmp", "b"); got != want {
		t.Errorf("createDir must clean the path, got %q want %q", got, want)
	}
}

// A create whose target directory cannot be made is reported, not silently
// dropped: the caller has to know the skill was not written.
func TestWriteSkillFile_ReportsAMissingDirectory(t *testing.T) {
	dir := t.TempDir()
	// A file where the skill directory should be makes MkdirAll fail.
	blocker := dir + "/deploy"
	if err := os.WriteFile(blocker, []byte("not a directory"), 0o600); err != nil {
		t.Fatalf("prepare blocker: %v", err)
	}
	why := writeSkillFile(blocker+"/SKILL.md", "---\nname: x\ndescription: y\n---\n\nb\n", SkillWriter{}, "x")
	if why == "" {
		t.Fatal("an unwritable directory must be reported")
	}
	if !strings.Contains(why, "cannot create the skill directory") {
		t.Errorf("the message must say the directory could not be created, got %q", why)
	}
}
