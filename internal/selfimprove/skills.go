package selfimprove

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strings"
	"time"

	"clawbench/internal/model"
	"clawbench/internal/skill"
)

// Managed skills live in two roots under the data directory:
//
//	{DataDir}/self-improve/skills/global/<name>/SKILL.md   project_id = 0
//	{DataDir}/self-improve/skills/p<id>/<name>/SKILL.md     project_id = id
//
// They are scanned by internal/skill as SourceOwnNative-class entries with
// Source.Managed set, which is also the write boundary: nothing outside these
// two roots can ever be edited by this package.
var managedSkillNameRE = regexp.MustCompile(`^[a-z0-9][a-z0-9._-]{0,63}$`)

// ManagedSkillsRoot is the parent of both scopes.
func ManagedSkillsRoot() string {
	if model.DataDir == "" {
		return ""
	}
	return filepath.Join(model.DataDir, "self-improve", "skills")
}

// ManagedScopeDir is the root of one scope. ProjectID is ignored for global.
func ManagedScopeDir(scope Scope, projectID int64) string {
	root := ManagedSkillsRoot()
	if root == "" {
		return ""
	}
	if scope == ScopeGlobal {
		return filepath.Join(root, "global")
	}
	return filepath.Join(root, fmt.Sprintf("p%d", projectID))
}

// ManagedSkillPath returns the SKILL.md path for one skill, validating the name
// so a suggestion can never escape the managed root with "../".
func ManagedSkillPath(scope Scope, projectID int64, name string) (string, error) {
	if !managedSkillNameRE.MatchString(name) {
		return "", fmt.Errorf("invalid skill name %q", name)
	}
	dir := ManagedScopeDir(scope, projectID)
	if dir == "" {
		return "", errors.New("data directory not configured")
	}
	return filepath.Join(dir, name, "SKILL.md"), nil
}

// ListManagedSkills returns every managed skill visible to projectID: the
// global set plus that project's own set. ProjectID 0 yields globals only.
func ListManagedSkills(projectID int64) ([]ManagedSkill, error) {
	var out []ManagedSkill
	scopes := []struct {
		scope Scope
		id    int64
	}{{ScopeGlobal, 0}}
	if projectID > 0 {
		scopes = append(scopes, struct {
			scope Scope
			id    int64
		}{ScopeProject, projectID})
	}
	for _, sc := range scopes {
		dir := ManagedScopeDir(sc.scope, sc.id)
		if dir == "" {
			continue
		}
		if st, err := os.Stat(dir); err != nil || !st.IsDir() {
			continue
		}
		// Reuse the project's skill scanner: it parses the frontmatter and
		// reports a description exactly the way the injected table does, so
		// the panel and the model see the same text.
		found, _ := skill.ScanDirReport(dir, skill.Source{Kind: skill.SourceUserDir, Label: "self-improve", Dir: dir, Managed: true})
		for _, s := range found {
			versions, _ := ListVersions(sc.scope, sc.id, s.Name)
			var latestAt *time.Time
			latestKind := ""
			// ListVersions is newest first, so [0] is the last change.
			if len(versions) > 0 {
				at := versions[0].At
				latestAt = &at
				latestKind = versions[0].Kind
			}
			out = append(out, ManagedSkill{
				Name:        s.Name,
				Scope:       sc.scope,
				ProjectID:   sc.id,
				Path:        s.Path,
				Description: s.Description,
				Versions:    len(versions),
				LatestAt:    latestAt,
				LatestKind:  latestKind,
			})
		}
	}
	sort.Slice(out, func(i, j int) bool {
		if out[i].Scope != out[j].Scope {
			return out[i].Scope == ScopeGlobal
		}
		return out[i].Name < out[j].Name
	})
	return out, nil
}

// ReadManagedSkill reads one SKILL.md. The returned name is the directory name
// (the identity used by suggestions), not the frontmatter name: they can drift
// and the directory is what the scanner and the path use.
func ReadManagedSkill(scope Scope, projectID int64, name string) (string, string, error) {
	path, err := ManagedSkillPath(scope, projectID, name)
	if err != nil {
		return "", "", err
	}
	data, err := os.ReadFile(path)
	if err != nil {
		return "", "", err
	}
	return path, string(data), nil
}

// CreateManagedSkill creates a new SKILL.md under the managed root. It is only
// called when allow_create_skill is on; the caller owns that policy check.
//
// The frontmatter is generated here rather than trusted from the model: a
// missing or malformed name/description would make the skill invisible to the
// scanner, i.e. "created" but never injected.
func CreateManagedSkill(scope Scope, projectID int64, name, description, body string) (string, error) {
	if !managedSkillNameRE.MatchString(name) {
		return "", fmt.Errorf("invalid skill name %q", name)
	}
	if strings.TrimSpace(description) == "" {
		return "", errors.New("skill description is required")
	}
	path, err := ManagedSkillPath(scope, projectID, name)
	if err != nil {
		return "", err
	}
	if _, statErr := os.Stat(path); statErr == nil {
		return "", fmt.Errorf("skill %q already exists", name)
	}
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		return "", err
	}
	content := fmt.Sprintf("---\nname: %s\ndescription: %s\n---\n\n%s\n",
		name, strings.TrimSpace(description), strings.TrimSpace(body))
	if err := writeFileAtomic(path, []byte(content)); err != nil {
		return "", err
	}
	return path, nil
}

// EditOp is the structured instruction the writer model returns. It is an
// OPERATION on the current file, not a diff: the anchor is matched against the
// file that was just re-read, so an old suggestion cannot land in the wrong
// place after someone else edited the file.
type EditOp struct {
	// Action is "replace" (replace the anchor), "insert_after" (insert content
	// after the anchor), or "append" (add at the end).
	Action string `json:"action"`
	// Anchor is one or more exact, contiguous lines from the current file.
	Anchor string `json:"anchor"`
	// Content is the text to insert / the replacement text.
	Content string `json:"content"`
}

// ApplyEditOp applies one operation to content. It refuses anything it cannot
// place unambiguously: an anchor that appears zero times or several times is an
// error, never a best guess.
//
// The edit is line-based and leaves every other byte untouched — the whole
// point of the design's "never rewrite the file" rule (AutoWonder's
// whole-object update wiped fields nobody passed).
func ApplyEditOp(content string, op EditOp) (string, error) {
	action := strings.TrimSpace(op.Action)
	if strings.TrimSpace(op.Content) == "" {
		return "", errors.New("edit content is empty")
	}
	body := strings.TrimRight(op.Content, "\n")
	if len([]rune(body)) > 8000 {
		return "", errors.New("edit content is too large")
	}
	switch action {
	case "append":
		out := strings.TrimRight(content, "\n") + "\n\n" + body + "\n"
		if out == content {
			return "", errors.New("edit produced no change")
		}
		return out, nil
	case "replace", "insert_after":
		anchor := strings.TrimRight(op.Anchor, "\n")
		if strings.TrimSpace(anchor) == "" {
			return "", errors.New("edit anchor is empty")
		}
		count := strings.Count(content, anchor)
		if count != 1 {
			return "", fmt.Errorf("anchor matched %d times (must be exactly 1)", count)
		}
		if action == "replace" {
			out := strings.Replace(content, anchor, body, 1)
			if out == content {
				return "", errors.New("edit produced no change")
			}
			return out, nil
		}
		out := strings.Replace(content, anchor, anchor+"\n"+body, 1)
		return out, nil
	default:
		return "", fmt.Errorf("unknown edit action %q", action)
	}
}

// DiffLines returns a line diff from prev to cur: "add" lines exist only in
// cur, "del" only in prev, "ctx" in both. It is an LCS table, which is fine for
// skill files (a few hundred lines); inputs are capped so a pathological file
// cannot allocate a huge table.
func DiffLines(prev, cur string) []DiffLine {
	a := splitLines(prev)
	b := splitLines(cur)
	const maxDiffLines = 2000
	if len(a) > maxDiffLines || len(b) > maxDiffLines {
		// Too large to compare meaningfully: show the new text as context only.
		out := make([]DiffLine, 0, len(b))
		for _, l := range b {
			out = append(out, DiffLine{Type: "ctx", Text: l})
		}
		return out
	}
	n, m := len(a), len(b)
	// dp[i][j] = LCS length of a[i:], b[j:]
	dp := make([][]int, n+1)
	for i := range dp {
		dp[i] = make([]int, m+1)
	}
	for i := n - 1; i >= 0; i-- {
		for j := m - 1; j >= 0; j-- {
			if a[i] == b[j] {
				dp[i][j] = dp[i+1][j+1] + 1
			} else if dp[i+1][j] >= dp[i][j+1] {
				dp[i][j] = dp[i+1][j]
			} else {
				dp[i][j] = dp[i][j+1]
			}
		}
	}
	out := make([]DiffLine, 0, n+m)
	i, j := 0, 0
	for i < n && j < m {
		switch {
		case a[i] == b[j]:
			out = append(out, DiffLine{Type: "ctx", Text: a[i]})
			i++
			j++
		case dp[i+1][j] >= dp[i][j+1]:
			out = append(out, DiffLine{Type: "del", Text: a[i]})
			i++
		default:
			out = append(out, DiffLine{Type: "add", Text: b[j]})
			j++
		}
	}
	for ; i < n; i++ {
		out = append(out, DiffLine{Type: "del", Text: a[i]})
	}
	for ; j < m; j++ {
		out = append(out, DiffLine{Type: "add", Text: b[j]})
	}
	return out
}

func splitLines(s string) []string {
	s = strings.ReplaceAll(s, "\r\n", "\n")
	return strings.Split(s, "\n")
}

// truncateRunes caps s at limit runes, with an ellipsis when cut.
func truncateRunes(s string, limit int) string {
	r := []rune(s)
	if len(r) <= limit {
		return s
	}
	return string(r[:limit]) + "…"
}
