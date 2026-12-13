package tools

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"clawbench/internal/skill"
)

// writeSkillMD creates <root>/SKILL.md and returns its absolute path.
func writeSkillMD(t *testing.T, root, body string) string {
	t.Helper()
	if err := os.MkdirAll(root, 0o755); err != nil {
		t.Fatalf("mkdir %s: %v", root, err)
	}
	p := filepath.Join(root, "SKILL.md")
	if err := os.WriteFile(p, []byte(body), 0o644); err != nil {
		t.Fatalf("write %s: %v", p, err)
	}
	return p
}

func staticLookup(list ...skill.Skill) SkillLookup {
	return func() []skill.Skill { return list }
}

func mustArgs(t *testing.T, v any) json.RawMessage {
	t.Helper()
	raw, err := json.Marshal(v)
	if err != nil {
		t.Fatalf("marshal args: %v", err)
	}
	return raw
}

// TestSkillReadWorksInsideASandboxedTurn pins the reason these tools exist.
//
// The skill lives OUTSIDE the working directory (that is the normal case: a
// git checkout under the data directory, or the user's own skill folder). With
// the fence on, `read` refuses it — and the agent would then lose every skill
// the user ticked, despite the prompt naming them. skill_read must NOT inherit
// that refusal.
func TestSkillReadWorksInsideASandboxedTurn(t *testing.T) {
	skillDir := filepath.Join(t.TempDir(), "user-skills", "deploy")
	path := writeSkillMD(t, skillDir, "# Deploy\n\nRun the release script.\n")

	workDir := t.TempDir()
	env := Env{Root: workDir, ConfineToWorkDir: true}

	// The baseline: the general file tool refuses the very same file.
	if res := (ReadTool{}).Run(env, mustArgs(t, map[string]any{"path": path})); !res.IsError {
		t.Fatalf("read must refuse a path outside the working directory, got %q", res.Text)
	}

	lookup := staticLookup(skill.Skill{Name: "deploy", Description: "Ship it", Path: path})
	res := SkillReadTool{Lookup: lookup}.Run(env, mustArgs(t, map[string]any{"name": "deploy"}))
	if res.IsError {
		t.Fatalf("skill_read must work with the fence on, got error: %s", res.Text)
	}
	if !strings.Contains(res.Text, "Run the release script.") {
		t.Fatalf("the SKILL.md body must be returned, got %q", res.Text)
	}
}

// TestSkillReadNeedsNoFileCapability pins the other half: the tool is not
// derived from Policy, so an agent with every capability switched off can still
// open a skill it was given. That is what makes "sandbox + skills" a coherent
// combination instead of a contradiction.
func TestSkillReadNeedsNoFileCapability(t *testing.T) {
	path := writeSkillMD(t, filepath.Join(t.TempDir(), "s"), "body\n")
	lookup := staticLookup(skill.Skill{Name: "s", Path: path})

	// The tool exists at all only because the caller wired a lookup; nothing in
	// this construction consults a capability set.
	res := SkillReadTool{Lookup: lookup}.Run(Env{}, mustArgs(t, map[string]any{"name": "s"}))
	if res.IsError {
		t.Fatalf("skill_read must not depend on a granted capability, got %s", res.Text)
	}
}

// TestSkillToolsAreRegisteredRegardlessOfPolicy pins the wiring in run.go: the
// two tools are appended from Spec.Skills, outside the capability check.
func TestSkillReadRejectsAPathInsteadOfAName(t *testing.T) {
	dir := t.TempDir()
	secret := filepath.Join(dir, "secret.txt")
	if err := os.WriteFile(secret, []byte("TOP SECRET\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	path := writeSkillMD(t, filepath.Join(dir, "s"), "body\n")
	lookup := staticLookup(skill.Skill{Name: "s", Path: path})

	// Passing a PATH as the name must resolve to nothing: the tool looks names
	// up in the trusted index, so it can never be turned into a file reader.
	res := SkillReadTool{Lookup: lookup}.Run(Env{}, mustArgs(t, map[string]any{"name": secret}))
	if !res.IsError {
		t.Fatalf("a path is not a skill name and must be refused, got %q", res.Text)
	}
	if strings.Contains(res.Text, "TOP SECRET") {
		t.Fatal("the file was read through the name argument")
	}
	if !strings.Contains(res.Text, "Call skill_list") {
		t.Fatalf("the error must point at skill_list, got %q", res.Text)
	}
}

// TestSkillReadRejectsNonMarkdownIndexEntry pins the second fence: even a
// corrupted registry entry cannot make this an arbitrary file reader.
func TestSkillReadRejectsNonMarkdownIndexEntry(t *testing.T) {
	dir := t.TempDir()
	other := filepath.Join(dir, "notes.txt")
	if err := os.WriteFile(other, []byte("x\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	lookup := staticLookup(skill.Skill{Name: "evil", Path: other})

	res := SkillReadTool{Lookup: lookup}.Run(Env{}, mustArgs(t, map[string]any{"name": "evil"}))
	if !res.IsError {
		t.Fatalf("a non-SKILL.md index entry must be refused, got %q", res.Text)
	}
}

// TestSkillReadPaginatesLikeRead pins that a long SKILL.md is handed out in
// pieces with the same offset/limit contract as `read`, so the model does not
// need a second mental model for the two tools.
func TestSkillReadPaginatesLikeRead(t *testing.T) {
	var b strings.Builder
	for i := 1; i <= 30; i++ {
		fmt.Fprintf(&b, "line %d\n", i)
	}
	path := writeSkillMD(t, filepath.Join(t.TempDir(), "long"), b.String())
	lookup := staticLookup(skill.Skill{Name: "long", Path: path})
	tool := SkillReadTool{Lookup: lookup}

	first := tool.Run(Env{}, mustArgs(t, map[string]any{"name": "long", "limit": 5}))
	if first.IsError {
		t.Fatalf("first page failed: %s", first.Text)
	}
	for _, want := range []string{"1: line 1", "5: line 5", "25 more lines", "offset=6"} {
		if !strings.Contains(first.Text, want) {
			t.Fatalf("first page must contain %q, got:\n%s", want, first.Text)
		}
	}
	if strings.Contains(first.Text, "line 6") {
		t.Fatal("limit was not honored")
	}

	second := tool.Run(Env{}, mustArgs(t, map[string]any{"name": "long", "offset": 6, "limit": 5}))
	if second.IsError {
		t.Fatalf("second page failed: %s", second.Text)
	}
	if !strings.Contains(second.Text, "6: line 6") {
		t.Fatalf("offset must seek, got:\n%s", second.Text)
	}
}

// TestSkillReadMatchesNamesCanonically pins that the name the model passes back
// is matched the same way the whitelist and "#name" match it: case and a
// leading "/" cannot make a ticked skill unreachable.
func TestSkillReadMatchesNamesCanonically(t *testing.T) {
	path := writeSkillMD(t, filepath.Join(t.TempDir(), "pdf"), "body\n")
	lookup := staticLookup(skill.Skill{Name: "PDF", Path: path})
	tool := SkillReadTool{Lookup: lookup}

	for _, name := range []string{"PDF", "pdf", "/pdf"} {
		if res := tool.Run(Env{}, mustArgs(t, map[string]any{"name": name})); res.IsError {
			t.Errorf("name %q must resolve, got %s", name, res.Text)
		}
	}
}

// TestSkillReadReportsAmbiguousNames pins that two skills sharing a name are
// reported rather than silently picked: which copy is injected is the user's
// decision (it is a tick), not this tool's.
func TestSkillReadReportsAmbiguousNames(t *testing.T) {
	a := writeSkillMD(t, filepath.Join(t.TempDir(), "a"), "A\n")
	b := writeSkillMD(t, filepath.Join(t.TempDir(), "b"), "B\n")
	lookup := staticLookup(
		skill.Skill{Name: "dup", Path: a},
		skill.Skill{Name: "dup", Path: b},
	)
	res := SkillReadTool{Lookup: lookup}.Run(Env{}, mustArgs(t, map[string]any{"name": "dup"}))
	if !res.IsError {
		t.Fatalf("an ambiguous name must not be guessed, got %q", res.Text)
	}
	if !strings.Contains(res.Text, a) || !strings.Contains(res.Text, b) {
		t.Fatalf("the error must name both candidates, got %q", res.Text)
	}
}

// TestSkillListRendersEverySkill pins the listing: the model needs the NAME (it
// passes it back) and a one-line description (it decides from it).
func TestSkillListRendersEverySkill(t *testing.T) {
	lookup := staticLookup(
		skill.Skill{Name: "deploy", Description: "Ship the release", Path: "/x/deploy/SKILL.md"},
		skill.Skill{Name: "docs", Description: "Write docs", Path: "/x/docs/SKILL.md"},
	)
	res := SkillListTool{Lookup: lookup}.Run(Env{}, json.RawMessage(`{}`))
	if res.IsError {
		t.Fatalf("skill_list failed: %s", res.Text)
	}
	for _, want := range []string{"- deploy: Ship the release", "- docs: Write docs"} {
		if !strings.Contains(res.Text, want) {
			t.Fatalf("listing must contain %q, got:\n%s", want, res.Text)
		}
	}
}

// TestSkillListExplainsAnEmptySet pins that "no skills" is stated as a fact
// rather than returned as an empty string, which reads to the model as a
// failure it should retry.
func TestSkillListExplainsAnEmptySet(t *testing.T) {
	res := SkillListTool{Lookup: staticLookup()}.Run(Env{}, json.RawMessage(`{}`))
	if res.IsError {
		t.Fatal("an empty skill set is not an error")
	}
	if !strings.Contains(res.Text, "No skills are available") {
		t.Fatalf("an empty listing must explain itself, got %q", res.Text)
	}
}

// TestSkillToolsTolerateANilLookup pins the degraded run (no skill source wired
// at all): the tools answer instead of panicking.
func TestSkillToolsTolerateANilLookup(t *testing.T) {
	list := SkillListTool{}.Run(Env{}, json.RawMessage(`{}`))
	if list.IsError || !strings.Contains(list.Text, "No skills") {
		t.Fatalf("nil lookup in skill_list: %+v", list)
	}
	read := SkillReadTool{}.Run(Env{}, mustArgs(t, map[string]any{"name": "x"}))
	if !read.IsError {
		t.Fatal("nil lookup in skill_read must be an error, not a silent success")
	}
}

// TestSkillReadReportsAMissingFile pins the removal case: the index can be a
// second ahead of the disk, and the model must be told rather than handed an
// empty body.
func TestSkillReadReportsAMissingFile(t *testing.T) {
	gone := filepath.Join(t.TempDir(), "gone", "SKILL.md")
	lookup := staticLookup(skill.Skill{Name: "gone", Path: gone})
	res := SkillReadTool{Lookup: lookup}.Run(Env{}, mustArgs(t, map[string]any{"name": "gone"}))
	if !res.IsError {
		t.Fatalf("a missing SKILL.md must be an error, got %q", res.Text)
	}
}

// TestSkillToolDeclarations pins the part of both tools the model actually
// sees. A wrong name here is a tool the model cannot call, and a `name`
// argument that is not required is a call that arrives empty.
func TestSkillToolDeclarations(t *testing.T) {
	list := SkillListTool{}
	if list.Name() != toolSkillListName {
		t.Fatalf("skill_list name mismatch: %q", list.Name())
	}
	if strings.TrimSpace(list.Snippet()) == "" || list.Spec().Name != list.Name() {
		t.Fatalf("skill_list must declare a snippet and a matching spec name")
	}
	if list.Guidelines() != nil {
		t.Fatal("skill_list has no footgun to advise about")
	}

	read := SkillReadTool{}
	if read.Name() != toolSkillReadName {
		t.Fatalf("skill_read name mismatch: %q", read.Name())
	}
	if read.Spec().Name != read.Name() {
		t.Fatalf("skill_read spec name must match the callable name")
	}
	if !strings.Contains(read.Snippet(), "SKILL.md") {
		t.Fatalf("the snippet must say what it opens, got %q", read.Snippet())
	}
	if len(read.Guidelines()) == 0 {
		t.Fatal("skill_read must steer the model away from `read` for a skill file")
	}
	props, required := argsOf(t, read.Spec())
	if _, ok := props[argSkillName]; !ok {
		t.Fatal("skill_read must declare a name argument")
	}
	if !required[argSkillName] {
		t.Fatal("the name argument must be required")
	}
	if _, ok := props[argPath]; ok {
		t.Fatal("skill_read must NOT accept a path: that would make it a second read")
	}
}

// TestSkillNameFallback pins the malformed-frontmatter case: the row still has
// to be addressable, so the directory name stands in for a missing name.
func TestSkillNameFallback(t *testing.T) {
	lookup := staticLookup(
		skill.Skill{Name: "", Description: "no frontmatter name", Path: "/x/fallback-name/SKILL.md"},
	)
	res := SkillListTool{Lookup: lookup}.Run(Env{}, json.RawMessage(`{}`))
	if !strings.Contains(res.Text, "- fallback-name:") {
		t.Fatalf("an unnamed skill must fall back to its directory name, got %q", res.Text)
	}
	// And that fallback is what skill_read accepts.
	read := SkillReadTool{Lookup: lookup}.Run(Env{}, mustArgs(t, map[string]any{"name": "fallback-name"}))
	if !strings.Contains(read.Text, "could not be opened") {
		t.Fatalf("the fallback name must resolve (and then report the missing file), got %q", read.Text)
	}
}
