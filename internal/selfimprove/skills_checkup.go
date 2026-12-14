package selfimprove

import (
	"sort"
	"strings"
	"time"
)

// 技能的体检 —— 记忆那边 RunCheckup 的对应物（久未确认 / 可合并 / 可升全局）。
//
// 它只出提示，不改任何文件：和记忆体检一样，用户看到了才知道该处理哪一条。
// 技能这边能出的三类提示：
//
//   - stale：很久没有改动过。一个技能长期没动，多半是里面的规则已经过期或
//     被别处覆盖了，值得看一眼。
//   - descriptionMismatch：简介和正文对不上 —— 正文里出现了简介没提到的主题
//     关键词，或简介写了某个词正文里却从未出现。简介是「模型什么时候该用这个
//     技能」的唯一依据，写歪了技能就永远不会被选中。
//   - duplicate：多个技能的简介几乎相同（可能是同一个规则被建了两次）。

const (
	// skillStaleDays is the "很久没改动" threshold. Longer than the memory one
	// (90): a skill is a how-to, it does not rot as fast as a fact.
	skillStaleDays = 180

	// skillDescriptionSimilarity is the threshold above which two descriptions
	// count as "almost the same rule" (Jaccard over character bigrams).
	skillDescriptionSimilarity = 0.8
)

// SkillCheckup is the skill health report. Mirrors Checkup (memory) in shape:
// hints only, nothing is changed.
type SkillCheckup struct {
	At          time.Time             `json:"at"`
	Global      int                   `json:"global"`
	Project     int                   `json:"project,omitempty"`
	ProjectID   int64                 `json:"projectId,omitempty"`
	Stale       []SkillCheckupItem    `json:"stale"`
	Mismatched  []SkillCheckupItem    `json:"mismatched"`
	Duplicates  []SkillDuplicateGroup `json:"duplicates"`
	Total       int                   `json:"total"`
	StaleCount  int                   `json:"staleCount"`
	NeverEdited int                   `json:"neverEdited"`
}

// SkillCheckupItem is one skill named by a hint, with the reason it was named.
type SkillCheckupItem struct {
	Name    string `json:"name"`
	Scope   Scope  `json:"scope"`
	Reason  string `json:"reason"`
	Summary string `json:"summary"`
}

// SkillDuplicateGroup is a set of skills whose descriptions say almost the same
// thing. Named as one hint (not a pair) so the list does not grow quadratically.
type SkillDuplicateGroup struct {
	Names  []string `json:"names"`
	Reason string   `json:"reason"`
}

// RunSkillCheckup scans the managed skills visible to projectID and returns the
// hints. It only reports; nothing is changed.
func RunSkillCheckup(projectID int64, now time.Time) SkillCheckup {
	out := SkillCheckup{At: now}
	skills, err := ListManagedSkills(projectID)
	if err != nil {
		return out
	}
	cutoff := now.AddDate(0, 0, -skillStaleDays)
	for _, s := range skills {
		out.Total++
		if s.Scope == ScopeGlobal {
			out.Global++
		} else {
			out.Project++
			out.ProjectID = projectID
		}
		// Never edited: named as "没改过" rather than "很久没改" — the advice
		// differs (它还没被验证过 vs 它可能过期了).
		if s.Versions == 0 || s.LatestAt == nil {
			out.NeverEdited++
			out.Stale = append(out.Stale, SkillCheckupItem{
				Name: s.Name, Scope: s.Scope, Summary: s.Description,
				Reason: "从没改动过",
			})
			continue
		}
		if s.LatestAt.Before(cutoff) {
			out.StaleCount++
			out.Stale = append(out.Stale, SkillCheckupItem{
				Name: s.Name, Scope: s.Scope, Summary: s.Description,
				Reason: "很久没改动",
			})
		}
	}
	out.Mismatched = skillDescriptionMismatches(skills)
	out.Duplicates = skillDuplicateGroups(skills)
	sort.Slice(out.Stale, func(i, j int) bool { return out.Stale[i].Name < out.Stale[j].Name })
	return out
}

// skillDescriptionMismatches finds skills whose description mentions nothing
// their body is about.
//
// The check is deliberately crude — it looks for a handful of words from the
// description in the body, and for body headings missing from the description.
// A smarter check would need a model call per skill, which is exactly the cost
// this report exists to avoid; the point is to name candidates for a human look.
func skillDescriptionMismatches(skills []ManagedSkill) []SkillCheckupItem {
	var out []SkillCheckupItem
	for _, s := range skills {
		_, content, err := ReadManagedSkill(s.Scope, s.ProjectID, s.Name)
		if err != nil {
			continue
		}
		if reason := descriptionMismatchReason(s.Description, content); reason != "" {
			out = append(out, SkillCheckupItem{
				Name: s.Name, Scope: s.Scope, Summary: s.Description, Reason: reason,
			})
		}
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Name < out[j].Name })
	return out
}

// descriptionMismatchReason returns "" when the description and the body seem
// to agree, otherwise a short explanation of what looks off.
func descriptionMismatchReason(description, content string) string {
	desc := strings.TrimSpace(description)
	body := skillBodyOf(content)
	if desc == "" || body == "" {
		return ""
	}
	// 1) The body has headings whose topic never appears in the description.
	//    A description is what makes the skill get picked; a section the
	//    description never hints at is a section the model is unlikely to
	//    think of.
	var unreferenced []string
	for _, h := range skillHeadings(body) {
		if !overlaps(desc, h) {
			unreferenced = append(unreferenced, h)
		}
	}
	if len(unreferenced) > 0 && len(unreferenced)*2 >= len(skillHeadings(body)) {
		// More than half the headings are unmentioned: that is a real mismatch,
		// not just a terse description.
		return "简介没提到正文里的这些章节：" + strings.Join(unreferenced, "、")
	}
	// 2) The description talks about something the body never mentions.
	for _, word := range skillKeyTerms(desc) {
		if !strings.Contains(body, word) {
			return "简介里写了「" + word + "」，正文里找不到"
		}
	}
	return ""
}

// skillBodyOf strips the frontmatter, leaving the markdown body.
func skillBodyOf(content string) string {
	if !strings.HasPrefix(content, "---") {
		return content
	}
	afterOpen := content[3:]
	closeIdx := strings.Index(afterOpen, "\n---")
	if closeIdx < 0 {
		return content
	}
	return strings.TrimPrefix(afterOpen[closeIdx+len("\n---"):], "\n")
}

// skillHeadings lists the `##` section titles of a skill body (the edit anchors
// the loop uses).
func skillHeadings(body string) []string {
	var out []string
	for _, l := range strings.Split(body, "\n") {
		t := strings.TrimSpace(l)
		if !strings.HasPrefix(t, "##") {
			continue
		}
		title := strings.TrimSpace(strings.TrimLeft(t, "#"))
		if title != "" {
			out = append(out, title)
		}
	}
	return out
}

// overlaps reports whether any meaningful term of heading appears in desc.
func overlaps(desc, heading string) bool {
	for _, w := range skillKeyTerms(heading) {
		if strings.Contains(desc, w) {
			return true
		}
	}
	return false
}

// skillKeyTerms splits a short phrase into candidate terms: whitespace/CJK-free
// runs of at least 2 characters. Crude on purpose — it is used for "does this
// word appear over there", not for understanding.
func skillKeyTerms(s string) []string {
	var out []string
	var cur []rune
	flush := func() {
		if len(cur) >= 2 {
			out = append(out, string(cur))
		}
		cur = cur[:0]
	}
	for _, r := range s {
		if r == ' ' || r == '\t' || r == '\n' || r == '、' || r == '，' || r == '。' || r == '：' || r == ',' || r == '.' || r == ':' {
			flush()
			continue
		}
		cur = append(cur, r)
	}
	flush()
	return out
}

// skillDuplicateGroups finds groups of skills whose descriptions are almost the
// same text (Jaccard over character bigrams >= skillDescriptionSimilarity).
func skillDuplicateGroups(skills []ManagedSkill) []SkillDuplicateGroup {
	type pair struct {
		a, b  string
		score float64
	}
	var pairs []pair
	for i := range skills {
		for j := i + 1; j < len(skills); j++ {
			if skills[i].Name == skills[j].Name {
				continue
			}
			if s := bigramJaccard(skills[i].Description, skills[j].Description); s >= skillDescriptionSimilarity {
				pairs = append(pairs, pair{skills[i].Name, skills[j].Name, s})
			}
		}
	}
	if len(pairs) == 0 {
		return nil
	}
	// Union-find over the qualifying pairs, so three similar skills become one
	// group rather than three pairs.
	parent := map[string]string{}
	var find func(string) string
	find = func(x string) string {
		p, ok := parent[x]
		if !ok || p == x {
			parent[x] = x
			return x
		}
		r := find(p)
		parent[x] = r
		return r
	}
	for _, p := range pairs {
		ra, rb := find(p.a), find(p.b)
		if ra != rb {
			parent[rb] = ra
		}
	}
	groups := map[string][]string{}
	for _, p := range pairs {
		r := find(p.a)
		if !containsStr(groups[r], p.a) {
			groups[r] = append(groups[r], p.a)
		}
		if !containsStr(groups[r], p.b) {
			groups[r] = append(groups[r], p.b)
		}
	}
	out := make([]SkillDuplicateGroup, 0, len(groups))
	for _, names := range groups {
		sort.Strings(names)
		out = append(out, SkillDuplicateGroup{Names: names, Reason: "简介几乎一样，可能是同一条规则写了两遍"})
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Names[0] < out[j].Names[0] })
	return out
}

// bigramJaccard is the Jaccard similarity over character bigrams of two short
// strings. Empty input yields 0 (a skill with no description is not "similar"
// to every other one).
func bigramJaccard(a, b string) float64 {
	as, bs := bigrams(a), bigrams(b)
	if len(as) == 0 || len(bs) == 0 {
		return 0
	}
	seen := map[string]bool{}
	for g := range as {
		seen[g] = true
	}
	inter := 0
	for g := range bs {
		if seen[g] {
			inter++
		}
	}
	union := len(as) + len(bs) - inter
	if union == 0 {
		return 0
	}
	return float64(inter) / float64(union)
}

func bigrams(s string) map[string]struct{} {
	r := []rune(strings.TrimSpace(s))
	out := map[string]struct{}{}
	for i := 0; i+1 < len(r); i++ {
		out[string(r[i:i+2])] = struct{}{}
	}
	return out
}

func containsStr(list []string, s string) bool {
	for _, x := range list {
		if x == s {
			return true
		}
	}
	return false
}
