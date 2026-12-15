package tools

import (
	"encoding/json"
	"fmt"
	"os"
	"strings"

	"clawbench/internal/model"
	"clawbench/internal/skill"
)

// toolSkillListName and toolSkillReadName are the two skill tools.
//
// They exist because the injected skill table only carries NAMES and PATHS: a
// skill lives in a directory the agent does not own (another agent's dot-dir, a
// git checkout under the data directory, the user's own skill folder), and the
// agent has no other way to find it. Pointing the model at `read` instead
// couples "may I use my skills" to "may I touch files outside the project" —
// the sandbox then refuses the SKILL.md and the agent silently loses every
// skill the user ticked.
//
// So these two read skills and NOTHING else, and they are deliberately NOT
// gated on the file capabilities or on the work-dir fence: a ticked skill must
// stay usable in a sandboxed turn. The safety comes from the name being looked
// up in a trusted index (see SkillLookup) rather than from a path check.
const (
	toolSkillListName = "skill_list"
	toolSkillReadName = "skill_read"
	argSkillName      = "name"
)

// SkillLookup returns every skill this turn's agent may use, sorted for
// display.
//
// It is a function rather than a list so a lookup always reflects the skills
// discovered right now (the registry rescans when a source root changed). A
// snapshot taken when the turn started would go stale in exactly the case that
// matters: a skill installed or git-synced mid-session.
//
// The returned Name is what the model passes back to skill_read, and Path is
// where it is actually read from. Both come from the registry, never from the
// model, which is what keeps the tools from becoming a second `read`.
type SkillLookup func() []skill.Skill

// SkillListTool lists the skills available to this agent.
type SkillListTool struct {
	Lookup SkillLookup
}

func (SkillListTool) Name() string { return toolSkillListName }

func (SkillListTool) Snippet() string { return "List the skills available to you" }

func (SkillListTool) Guidelines() []string { return nil }

func (SkillListTool) Spec() Spec {
	return Spec{
		Name: toolSkillListName,
		Description: "List the skills available to you: name, description and source. " +
			"Call skill_read with a name to read that skill's SKILL.md.",
		Parameters: map[string]any{
			schemaType:       schemaObject,
			schemaProperties: map[string]any{},
		},
	}
}

func (t SkillListTool) Run(env Env, raw json.RawMessage) Result {
	_ = env
	list := lookupSkills(t.Lookup)
	if len(list) == 0 {
		return Result{Text: "No skills are available to this agent. " +
			"Skills are ticked per agent in settings, so nothing was enabled here."}
	}
	var b strings.Builder
	for _, s := range list {
		b.WriteString("- ")
		b.WriteString(skillNameForModel(s))
		if d := strings.TrimSpace(s.Description); d != "" {
			b.WriteString(": ")
			b.WriteString(singleLine(d))
		}
		if where := skillOrigin(s); where != "" {
			b.WriteString(" [")
			b.WriteString(where)
			b.WriteString("]")
		}
		b.WriteString("\n")
	}
	return Result{
		Text:    strings.TrimRight(b.String(), "\n"),
		Display: fmt.Sprintf("%d skills", len(list)),
	}
}

// skillReadArgs is deliberately offset/limit only — no path. A path argument
// would turn this into an unconstrained file reader that bypasses the sandbox,
// which is the one thing it must never be.
type skillReadArgs struct {
	Name   string `json:"name"`
	Offset int    `json:"offset"`
	Limit  int    `json:"limit"`
}

// SkillReadTool reads one skill's SKILL.md by name.
type SkillReadTool struct {
	Lookup SkillLookup
	// Marks, when set, records that this run has read the skill. It is what
	// makes skill_write's "read before write" rule enforceable: the write tool
	// refuses a skill this run never opened.
	Marks *SkillReadMarks
}

func (SkillReadTool) Name() string { return toolSkillReadName }

func (SkillReadTool) Snippet() string { return "Read one skill's SKILL.md by name" }

// Guidelines steers the model to this tool when the file tools are fenced off,
// without claiming `read` is wrong in general.
//
// The wording matters: the work-dir rule rendered next to it says absolute
// paths outside the project are FINE when the fence is off (the default), and
// telling the model "never use read for a skill" would then be false — and
// would push it away from grep/read on a skill that really is inside the
// project. So the rule states what always works instead of banning what
// sometimes works.
func (SkillReadTool) Guidelines() []string {
	return []string{"Always open a skill with skill_read by name: it works even when the file tools are confined to the working directory."}
}

func (SkillReadTool) Spec() Spec {
	return Spec{
		Name: toolSkillReadName,
		Description: "Read a skill's SKILL.md by its name. " +
			"A long file comes back in pieces: use offset and limit to continue.",
		Parameters: map[string]any{
			schemaType: schemaObject,
			schemaProperties: map[string]any{
				argSkillName: map[string]any{
					schemaType:        schemaString,
					schemaDescription: "Skill name, exactly as skill_list reports it.",
				},
				argOffset: map[string]any{
					schemaType:        schemaInteger,
					schemaDescription: "1-based line to start at. Omit to start from the beginning.",
				},
				argLimit: map[string]any{
					schemaType:        schemaInteger,
					schemaDescription: fmt.Sprintf("Maximum number of lines to return (default and maximum %d).", MaxReadLines),
				},
			},
			schemaRequired: []string{argSkillName},
		},
	}
}

func (t SkillReadTool) Run(env Env, raw json.RawMessage) Result {
	_ = env
	var args skillReadArgs
	if err := decodeArgs(raw, &args); err != nil {
		return Result{Text: err.Error(), IsError: true}
	}
	want := strings.TrimSpace(args.Name)
	if want == "" {
		return Result{Text: "name is required: pass a skill name exactly as skill_list reports it.", IsError: true}
	}

	// The name is matched against the registry's own list — the model never
	// supplies a path, so it cannot steer this at a file of its choosing.
	// CanonicalName is the same identity the whitelist and "#name" use, so
	// case and a leading "/" cannot make a ticked skill unreachable here.
	matches := matchSkills(lookupSkills(t.Lookup), want)
	switch len(matches) {
	case 0:
		return Result{
			Text:    fmt.Sprintf("No skill named %q is available to this agent. Call %s to see the names.", want, toolSkillListName),
			IsError: true,
		}
	case 1:
	default:
		paths := make([]string, 0, len(matches))
		for _, m := range matches {
			paths = append(paths, m.Path)
		}
		return Result{
			Text: fmt.Sprintf("%q matches %d skills: %s. Tick only one of them for this agent in settings.",
				want, len(matches), strings.Join(paths, ", ")),
			IsError: true,
		}
	}

	s := matches[0]
	// The display name and the file are both the registry's values. The
	// frontmatter name can differ from the directory name (NameMismatch), which
	// is why the real path is shown back rather than reconstructed.
	display := skillNameForModel(s)
	if !isMarkdownFile(s.Path) {
		return Result{
			Text:    fmt.Sprintf("%s does not point at a SKILL.md (%s); it cannot be read as a skill.", display, s.Path),
			IsError: true,
		}
	}
	if _, err := os.Stat(s.Path); err != nil {
		return Result{
			Text:    fmt.Sprintf("%s could not be opened at %s: %v. It may have been removed since the last scan.", display, s.Path, err),
			IsError: true,
		}
	}
	// The read succeeded, so this run may now patch it (see skill_write rule 2).
	// Marked here rather than in the write tool because "has seen it" is a fact
	// only this tool can establish.
	t.Marks.Mark(SkillReadMarkKeyForPath(display, s.Path))
	return readText(s.Path, display, args.Offset, args.Limit)
}

// lookupSkills calls the lookup, tolerating nil (a run with no skill source at
// all) so both tools degrade to "nothing available" instead of panicking.
func lookupSkills(lookup SkillLookup) []skill.Skill {
	if lookup == nil {
		return nil
	}
	return lookup()
}

// matchSkills returns every skill whose name matches want under the canonical
// identity. More than one is possible and is not silently resolved: two sources
// can carry the same name, and only the agent's own tick decides which one the
// user meant.
func matchSkills(list []skill.Skill, want string) []skill.Skill {
	key := model.CanonicalSkillName(want)
	if key == "" {
		return nil
	}
	var out []skill.Skill
	for _, s := range list {
		if model.CanonicalSkillName(skillNameForModel(s)) == key {
			out = append(out, s)
		}
	}
	return out
}

// skillNameForModel is the identifier the model passes back to skill_read.
//
// The FRONTMATTER name is used, not the file name: it is what the injected
// table and the "#name" reference both show the user, and an agent resolving by
// directory name is a different (slash-command) mechanism. An empty name falls
// back to the parent directory so a malformed SKILL.md is still addressable
// instead of producing a blank row nothing can open.
func skillNameForModel(s skill.Skill) string {
	if n := strings.TrimSpace(s.Name); n != "" {
		return n
	}
	dir := strings.TrimSuffix(s.Path, "/SKILL.md")
	if i := strings.LastIndexAny(dir, `/\`); i >= 0 && i+1 < len(dir) {
		return dir[i+1:]
	}
	return s.Path
}

// skillOrigin renders where a skill came from, for the listing.
func skillOrigin(s skill.Skill) string {
	if label := strings.TrimSpace(s.Source.Label); label != "" {
		return singleLine(label)
	}
	return s.Source.Kind.String()
}

// isMarkdownFile reports whether p names a SKILL.md.
//
// The registry only ever produces such paths, so this is a second fence rather
// than the primary one: it keeps a corrupted index entry from making this tool
// an arbitrary file reader.
func isMarkdownFile(p string) bool {
	return strings.EqualFold(baseName(p), "SKILL.md")
}

func baseName(p string) string {
	p = strings.TrimRight(p, `/\`)
	if i := strings.LastIndexAny(p, `/\`); i >= 0 {
		return p[i+1:]
	}
	return p
}

// singleLine folds a value onto one line so a crafted skill description cannot
// forge extra rows in the listing.
func singleLine(s string) string {
	return strings.Join(strings.Fields(s), " ")
}
