package tools

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"sync"
	"sync/atomic"

	"clawbench/internal/skill"
)

// skill_write — the ONE way the self-improvement loop may change a skill.
//
// It exists next to skill_list / skill_read because the ordinary write and edit
// tools are the wrong instrument for a skill: they would let the agent overwrite
// a whole SKILL.md, edit a skill the user owns, or write without ever having
// read the file. Every rule the loop depends on is enforced HERE rather than
// asked for in a prompt, because a rule the model can forget is not a rule.
//
// The rules, in the order the code applies them:
//
//  1. only MANAGED skills are writable (Source.Managed) — the user's own, a git
//     checkout, a market install are all off limits, even though they show up in
//     skill_list;
//  2. read before write — a skill this run has not opened with skill_read is
//     refused, so a patch can never be based on a quote from the transcript;
//  3. exactly one match — old_string must occur exactly once in the file, never
//     zero and never several;
//  4. no whole-file rewrite — the only edit is a targeted replacement;
//  5. after the write the file must still be a skill: frontmatter with a name
//     and a description, and a non-empty body.
//
// A write takes effect immediately; there is no history or revert.
//
// The name is resolved through the same trusted index skill_read uses: the model
// never supplies a path, so it cannot steer a write at a file of its choosing.
const (
	toolSkillWriteName = "skill_write"
	argOldString       = "old_string"
	argNewString       = "new_string"
	argBody            = "body"

	// skillWriteMaxBodyRunes bounds the text a single patch may add.
	skillWriteMaxBodyRunes = 8000

	// skillWriteDescRunes is the description budget, matching what the injected
	// skill table can actually show (skill.maxInjectedDescription): a longer
	// description is routing signal that can never be read.
	skillWriteDescRunes = 200
)

// skillWriteNameRE is the shape of a skill name on the create path.
//
// The name becomes a directory under the managed root, so this is also the
// path fence: no separators, no "..", nothing the scanner would fail to find
// again. It matches what internal/selfimprove accepts for a managed skill, so a
// skill created here is addressable the same way as one written there.
var skillWriteNameRE = regexp.MustCompile(`^[a-z0-9][a-z0-9._-]{0,63}$`)

// skillWriteActions.
const (
	skillActionPatch  = "patch"
	skillActionCreate = "create"
)

// SkillWriter is the hook the loop installs to announce a write.
//
// It is a function rather than an implementation detail so this package stays a
// leaf: the tools package knows what a skill file must look like, the
// self-improve package knows where to log. Announce is optional.
type SkillWriter struct {
	// Announce is called with a one-line description of what was written, so the
	// caller can log it. Optional.
	Announce func(line string)
}

// SkillWriteTool changes one managed skill: patch a section, or create a new
// skill.
type SkillWriteTool struct {
	Lookup SkillLookup
	Writer SkillWriter
	// AllowCreate gates action="create". False means the tool advertises only
	// patch and refuses create with an explanation.
	AllowCreate bool
	// CreateDir is the directory a new skill is written into: the managed
	// skills root for the scope this run may write. It is passed in rather than
	// derived from an existing managed skill — the first skill has to be
	// creatable while the library is still empty.
	CreateDir string
	// ReadMarks records which skill files this run has opened. A patch of a
	// skill that is not marked is refused (rule 2).
	ReadMarks *SkillReadMarks
	// MaxWrites caps how many successful patches / creates this tool performs
	// in one run (0 = unlimited). It backs the self_improve.max_skill_writes
	// setting: once the budget is spent a further write is refused with a
	// message that says so, rather than silently dropped.
	MaxWrites int
	// writes counts successful writes on this tool instance.
	writes *atomic.Int32
}

// ForRun returns a copy of t bound to a fresh per-run write counter. The
// engine registers the result once and invokes Run through the same value, so
// every call in the run shares one budget.
func (t SkillWriteTool) ForRun() SkillWriteTool {
	t.writes = &atomic.Int32{}
	return t
}

func (SkillWriteTool) Name() string { return toolSkillWriteName }

func (SkillWriteTool) Snippet() string { return "Create or patch a managed skill (skill_write)" }

func (SkillWriteTool) Guidelines() []string {
	return []string{
		"Use skill_write to change a skill; never write or edit a SKILL.md with the file tools.",
		"patch replaces ONE exact occurrence of old_string: quote it verbatim from what skill_read returned this turn.",
		"Open a skill with skill_read before you patch it: an unread skill is refused.",
		"Add a new rule as a new sentence or bullet inside the section it belongs to; do not restate a rule the skill already carries.",
		"A skill is a how-to document, not a one-line note: the body needs 适用 / 步骤（编号，带真实命令和路径）/ 坑 / 验证. Patch in the missing steps rather than appending a single conclusion.",
	}
}

func (t SkillWriteTool) Spec() Spec {
	actions := "patch"
	desc := "Change one managed skill. " +
		"action=patch replaces ONE exact occurrence of old_string with new_string (old_string must be quoted verbatim from the skill_read output). "
	if t.AllowCreate {
		actions = "patch, create"
		desc += "action=create makes a new skill and needs name, description and body. "
	}
	desc += "Only skills owned by the self-improvement loop can be changed; use skill_list to see which ones those are."
	return Spec{
		Name:        toolSkillWriteName,
		Description: desc,
		Parameters: map[string]any{
			schemaType: schemaObject,
			schemaProperties: map[string]any{
				argSkillName: map[string]any{
					schemaType:        schemaString,
					schemaDescription: "Skill name, exactly as skill_list reports it.",
				},
				"action": map[string]any{
					schemaType:        schemaString,
					schemaDescription: "patch (default) replaces one occurrence of old_string; " + actions + ".",
				},
				argOldString: map[string]any{
					schemaType:        schemaString,
					schemaDescription: "For patch: the exact text to replace. Must occur exactly once in the file.",
				},
				argNewString: map[string]any{
					schemaType:        schemaString,
					schemaDescription: "For patch: the text that replaces old_string.",
				},
				argDescription: map[string]any{
					schemaType:        schemaString,
					schemaDescription: fmt.Sprintf("For create: one sentence describing when to use the skill (max %d characters).", skillWriteDescRunes),
				},
				argBody: map[string]any{
					schemaType:        schemaString,
					schemaDescription: "For create: the markdown body of the new skill.",
				},
			},
			schemaRequired: []string{argSkillName},
		},
	}
}

type skillWriteArgs struct {
	Name        string `json:"name"`
	Action      string `json:"action"`
	OldString   string `json:"old_string"`
	NewString   string `json:"new_string"`
	Description string `json:"description"`
	Body        string `json:"body"`
}

func (t SkillWriteTool) Run(env Env, raw json.RawMessage) Result {
	var args skillWriteArgs
	if err := decodeArgs(raw, &args); err != nil {
		return Result{Text: err.Error(), IsError: true}
	}
	want := strings.TrimSpace(args.Name)
	if want == "" {
		return Result{Text: "name is required: pass a skill name exactly as skill_list reports it.", IsError: true}
	}

	action := strings.TrimSpace(args.Action)
	if action == "" {
		action = skillActionPatch
	}
	switch action {
	case skillActionPatch, skillActionCreate:
	default:
		return Result{
			Text:    fmt.Sprintf("unknown action %q: use patch (or create, when it is offered).", action),
			IsError: true,
		}
	}
	if t.MaxWrites > 0 && t.writes != nil && int(t.writes.Load()) >= t.MaxWrites {
		return Result{
			Text:    fmt.Sprintf("技能写入次数已达上限（%d 次），这次修改被拒绝。", t.MaxWrites),
			IsError: true,
		}
	}
	var res Result
	if action == skillActionCreate {
		res = t.create(env, want, args)
	} else {
		res = t.patch(env, want, args)
	}
	if !res.IsError && t.writes != nil {
		t.writes.Add(1)
	}
	return res
}

// resolveManaged resolves a skill name to the registry entry and refuses
// anything that is not a managed skill.
//
// Three refusals, each naming its own cause: not found, ambiguous, or found but
// not owned by the loop. The last one is the important one — a model that reads
// skill_list sees every skill and would otherwise try to patch a user skill.
func (t SkillWriteTool) resolveManaged(want string) (skill.Skill, *Result) {
	matches := matchSkills(lookupSkills(t.Lookup), want)
	switch len(matches) {
	case 0:
		r := Result{
			Text:    fmt.Sprintf("No skill named %q is available to this agent. Call %s to see the names.", want, toolSkillListName),
			IsError: true,
		}
		return skill.Skill{}, &r
	case 1:
	default:
		r := Result{
			Text: fmt.Sprintf("%q matches %d skills (%d of them are editable). Use a name that names exactly one managed skill.",
				want, len(matches), managedCount(matches)),
			IsError: true,
		}
		return skill.Skill{}, &r
	}
	s := matches[0]
	if !s.Source.Managed {
		r := Result{
			Text: fmt.Sprintf("%s is not a managed skill, so it cannot be changed. "+
				"Only managed skills (owned by the self-improvement store) are writable; "+
				"the ones listed without a source are the managed ones.",
				skillNameForModel(s)),
			IsError: true,
		}
		return skill.Skill{}, &r
	}
	if !isMarkdownFile(s.Path) {
		r := Result{
			Text:    fmt.Sprintf("%s does not point at a SKILL.md (%s); it cannot be written as a skill.", skillNameForModel(s), s.Path),
			IsError: true,
		}
		return skill.Skill{}, &r
	}
	return s, nil
}

func managedCount(list []skill.Skill) int {
	n := 0
	for _, s := range list {
		if s.Source.Managed {
			n++
		}
	}
	return n
}

func (t SkillWriteTool) patch(env Env, want string, args skillWriteArgs) Result {
	s, bad := t.resolveManaged(want)
	if bad != nil {
		return *bad
	}
	oldStr := args.OldString
	newStr := args.NewString
	if strings.TrimSpace(oldStr) == "" {
		return Result{Text: "old_string is required for patch: quote the exact text you want to replace.", IsError: true}
	}
	if strings.TrimSpace(newStr) == "" {
		return Result{Text: "new_string is required for patch: a patch that removes text is not allowed (the rule being replaced has to stay readable).", IsError: true}
	}
	if len([]rune(newStr)) > skillWriteMaxBodyRunes {
		return Result{
			Text:    fmt.Sprintf("new_string is %d characters, over the %d-character limit for one patch.", len([]rune(newStr)), skillWriteMaxBodyRunes),
			IsError: true,
		}
	}

	// Rule 2: read before write. A patch must be based on what skill_read just
	// returned, not on a quote carried over from the transcript. The file path
	// is part of the key, so reading a same-named skill in another scope does
	// not mark this one as read.
	if t.ReadMarks != nil && !t.ReadMarks.Has(skillReadMarkKey(s)) {
		return Result{
			Text: fmt.Sprintf("%s has not been opened in this session: call %s on it first, then patch what it returns.",
				skillNameForModel(s), toolSkillReadName),
			IsError: true,
		}
	}

	content, err := os.ReadFile(s.Path)
	if err != nil {
		return Result{Text: fmt.Sprintf("cannot read %s: %v", s.Path, err), IsError: true}
	}
	cur := string(content)

	// Rule 3: exactly one match. Zero is "quote it again", several is "be more
	// specific" — both are refusals, never a best guess.
	count := strings.Count(cur, oldStr)
	if count == 0 {
		return Result{
			Text: "old_string does not occur in the skill as it is now. " +
				"Call skill_read again and quote what it returns verbatim (whitespace and line breaks count).",
			IsError: true,
		}
	}
	if count > 1 {
		return Result{
			Text:    fmt.Sprintf("old_string occurs %d times in the skill. Quote a longer, unique passage so the change lands in exactly one place.", count),
			IsError: true,
		}
	}
	next := strings.Replace(cur, oldStr, newStr, 1)
	if next == cur {
		return Result{Text: "the patch would not change the skill: new_string is identical to old_string.", IsError: true}
	}

	// Rule 5: the file must still be a skill afterwards.
	if why := validateSkillContent(next); why != "" {
		return Result{Text: "that patch would break the skill: " + why, IsError: true}
	}

	if err := env.confirmChange(toolSkillWriteName, "修改技能",
		fmt.Sprintf("技能「%s」\n\n旧：\n\n%s\n\n新：\n\n%s",
			skillNameForModel(s), clipText(oldStr, confirmDetailMaxRunes), clipText(newStr, confirmDetailMaxRunes))); err != nil {
		return Result{Text: "修改技能未获用户确认：" + err.Error(), IsError: true}
	}

	if why := writeSkillFile(s.Path, next, t.Writer, skillNameForModel(s)); why != "" {
		return Result{Text: why, IsError: true}
	}
	return Result{
		Text:    fmt.Sprintf("Patched %s in skill %s.", clipForResult(oldStr), skillNameForModel(s)),
		Display: skillNameForModel(s),
	}
}

func (t SkillWriteTool) create(env Env, want string, args skillWriteArgs) Result {
	if !t.AllowCreate {
		return Result{
			Text:    "creating a new skill is turned off in the self-improvement settings (allow_create_skill).",
			IsError: true,
		}
	}
	// A new skill must not already exist under this name.
	if len(matchSkills(lookupSkills(t.Lookup), want)) > 0 {
		return Result{
			Text:    fmt.Sprintf("a skill named %q already exists: patch it instead of creating it again.", want),
			IsError: true,
		}
	}
	// The name becomes a directory under CreateDir, so it is validated here:
	// a name the scanner cannot read back would be "created" but never found.
	if !skillWriteNameRE.MatchString(want) {
		return Result{
			Text: fmt.Sprintf("%q is not a usable skill name: use lowercase letters, digits, and - _ . only, "+
				"starting with a letter or digit, at most 64 characters (for example \"git-commits\").", want),
			IsError: true,
		}
	}

	desc := strings.TrimSpace(args.Description)
	if desc == "" {
		return Result{Text: "description is required for create: one sentence saying when to use the skill.", IsError: true}
	}
	if n := len([]rune(desc)); n > skillWriteDescRunes {
		return Result{
			Text: fmt.Sprintf("description is %d characters, over the %d-character budget: the skill table cuts it off "+
				"and the part past %d can never be read. Say the one thing in fewer words and move detail into the body.",
				n, skillWriteDescRunes, skillWriteDescRunes),
			IsError: true,
		}
	}
	body := strings.TrimSpace(args.Body)
	if body == "" {
		return Result{Text: "body is required for create: the markdown body of the new skill.", IsError: true}
	}
	if len([]rune(body)) > skillWriteMaxBodyRunes {
		return Result{
			Text:    fmt.Sprintf("body is %d characters, over the %d-character limit.", len([]rune(body)), skillWriteMaxBodyRunes),
			IsError: true,
		}
	}
	if why := validateSkillBodyShape(body); why != "" {
		return Result{Text: "the new skill body is too thin: " + why, IsError: true}
	}

	// The new skill lives in the managed skills directory the caller named.
	// Nothing is inferred from the existing skills: an empty library must still
	// be able to receive its first skill.
	dir, why := t.createDir()
	if why != "" {
		return Result{Text: why, IsError: true}
	}
	path := filepath.Join(dir, want, "SKILL.md")
	content := fmt.Sprintf("---\nname: %s\ndescription: %s\n---\n\n%s\n", want, desc, body)
	if why := validateSkillContent(content); why != "" {
		return Result{Text: "that skill would be invalid: " + why, IsError: true}
	}
	if _, err := os.Stat(path); err == nil {
		return Result{Text: fmt.Sprintf("a skill named %q already exists at %s.", want, path), IsError: true}
	}
	if err := env.confirmChange(toolSkillWriteName, "新建技能",
		fmt.Sprintf("技能「%s」\n\n简介：%s\n\n正文：\n\n%s", want, desc, clipText(body, confirmDetailMaxRunes))); err != nil {
		return Result{Text: "新建技能未获用户确认：" + err.Error(), IsError: true}
	}
	if why := writeSkillFile(path, content, t.Writer, want); why != "" {
		return Result{Text: why, IsError: true}
	}
	return Result{
		Text:    fmt.Sprintf("Created skill %s.", want),
		Display: want,
	}
}

// createDir returns the directory a new skill goes into, or the reason it
// cannot be created at all.
//
// The caller passes the managed skills directory for the scope this run may
// write (see internal/selfimprove.ManagedScopeDir). It used to be derived from
// an existing managed skill's path, which made the first skill impossible to
// create: with an empty library there was nothing to derive it from.
func (t SkillWriteTool) createDir() (string, string) {
	dir := strings.TrimSpace(t.CreateDir)
	if dir == "" {
		return "", "no managed skills directory was configured for this run, so a new skill has nowhere to live."
	}
	// Clean, so a trailing slash or a ".." in the configured path cannot move
	// the write somewhere the caller did not name.
	return filepath.Clean(dir), ""
}

// writeSkillFile performs the write and reports a failure as a message.
// Caller has already validated next.
//
// The write is TEMP-FILE-THEN-RENAME: a skill is read by every later session, so
// a half-written SKILL.md (process killed mid-write) is a broken skill rather
// than a lost update.
func writeSkillFile(path, next string, w SkillWriter, name string) string {
	dir := filepath.Dir(path)
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return fmt.Sprintf("cannot create the skill directory: %v", err)
	}
	if err := writeFileAtomic(path, []byte(next)); err != nil {
		return fmt.Sprintf("cannot write %s: %v", path, err)
	}
	if w.Announce != nil {
		w.Announce(fmt.Sprintf("skill_write: %s", name))
	}
	return ""
}

// writeFileAtomic writes data to path via a temporary file in the same
// directory and a rename, so a reader sees either the old file or the new one.
func writeFileAtomic(path string, data []byte) error {
	dir := filepath.Dir(path)
	tmp, err := os.CreateTemp(dir, ".skillwrite-*.tmp")
	if err != nil {
		return err
	}
	name := tmp.Name()
	defer func() { _ = os.Remove(name) }()
	if _, err := tmp.Write(data); err != nil {
		_ = tmp.Close()
		return err
	}
	if err := tmp.Close(); err != nil {
		return err
	}
	// 技能文件是用户可见的项目文件，与其他写入点同权限（0644），不是秘密。
	if err := os.Chmod(name, 0o644); err != nil { //nolint:gosec // G302: skill files are user-visible project files, same mode as the web upload endpoint
		return err
	}
	return os.Rename(name, path)
}

// validateSkillBodyShape rejects a create body that is a one-line note rather
// than a skill: a skill is a how-to document (适用 / 步骤 / 坑 / 验证), so it
// needs at least a markdown heading and a numbered or bulleted step list.
// Patches are exempt: existing skills are filled in piece by piece.
func validateSkillBodyShape(body string) string {
	hasHeading := false
	hasStep := false
	for _, line := range strings.Split(body, "\n") {
		t := strings.TrimSpace(line)
		if strings.HasPrefix(t, "#") {
			hasHeading = true
		}
		if strings.HasPrefix(t, "1.") || strings.HasPrefix(t, "1、") || strings.HasPrefix(t, "- ") || strings.HasPrefix(t, "* ") {
			hasStep = true
		}
	}
	if !hasHeading {
		return "it has no markdown heading (## 适用 / ## 步骤 …). Write the full how-to, not a single sentence."
	}
	if !hasStep {
		return "it has no steps (a numbered or bulleted list). Write the procedure someone can follow."
	}
	return ""
}

// validateSkillContent enforces rule 5: after a write the file must still be a
// skill — ONE frontmatter block carrying name and description, and a non-empty
// body after it.
func validateSkillContent(content string) string {
	if !strings.HasPrefix(content, "---") {
		return "it no longer starts with the YAML frontmatter (---)."
	}
	rest := content[3:]
	end := strings.Index(rest, "\n---")
	if end < 0 {
		return "the frontmatter is not closed: a closing --- line is missing."
	}
	front := rest[:end]
	// Exactly one frontmatter block: a patch that inserted a second --- block
	// (a new header above the old one) leaves the file with two, and the
	// scanner reads only the first — the skill would silently keep its old
	// description while the panel showed the new one.
	after := strings.TrimSpace(rest[end+len("\n---"):])
	if strings.HasPrefix(after, "---") && strings.Contains(after[3:], "\n---") {
		return "the file has a second frontmatter block: keep exactly one --- header at the top."
	}
	body := strings.TrimSpace(strings.TrimPrefix(rest[end+len("\n---"):], "\n"))
	if body == "" {
		return "the body after the frontmatter is empty: a skill needs instructions."
	}
	if !frontmatterHas(front, "name") {
		return "the frontmatter has no name field."
	}
	if !frontmatterHas(front, "description") {
		return "the frontmatter has no description field."
	}
	return ""
}

// frontmatterHas reports whether a key appears in the raw frontmatter text.
// Deliberately a line-prefix check rather than a YAML parse: this package has no
// YAML dependency, and the question is "is the key there at all", which a
// missing key answers unambiguously.
func frontmatterHas(front, key string) bool {
	for _, line := range strings.Split(front, "\n") {
		if strings.HasPrefix(strings.TrimSpace(line), key+":") {
			return true
		}
	}
	return false
}

// clipForResult shortens a quoted string for the reply line.
func clipForResult(s string) string {
	r := []rune(strings.TrimSpace(s))
	if len(r) <= 40 {
		return string(r)
	}
	return string(r[:40]) + "…"
}

// skillReadMarkKey identifies one skill file for the read-before-write guard.
// The model-facing name alone collides when two scopes carry the same name.
func skillReadMarkKey(s skill.Skill) string {
	return skillNameForModel(s) + "\x00" + s.Path
}

// SkillReadMarkKeyForPath is the key readText marks: skill_read and
// skill_write share it so a read of one file never satisfies a write to another.
func SkillReadMarkKeyForPath(display, path string) string {
	return display + "\x00" + path
}

// SkillReadMarks remembers which skills this run has opened with skill_read.
//
// It is the enforcement of "read before write": the guard lives here rather than
// in a prompt because the failure it prevents — a patch built from a quote in
// the conversation instead of the file — is silent and permanent.
//
// One struct per run; a nil *SkillReadMarks disables the check (tests, and a
// caller that has some other way of knowing the file is current).
type SkillReadMarks struct {
	mu   sync.Mutex
	seen map[string]bool
}

// NewSkillReadMarks returns an empty read-mark set for one run.
func NewSkillReadMarks() *SkillReadMarks {
	return &SkillReadMarks{seen: make(map[string]bool)}
}

// Mark records that this run has read the named skill.
func (m *SkillReadMarks) Mark(name string) {
	if m == nil || name == "" {
		return
	}
	m.mu.Lock()
	if m.seen == nil {
		m.seen = make(map[string]bool)
	}
	m.seen[name] = true
	m.mu.Unlock()
}

// Has reports whether this run has read the named skill.
func (m *SkillReadMarks) Has(name string) bool {
	if m == nil {
		return false
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	return m.seen[name]
}
