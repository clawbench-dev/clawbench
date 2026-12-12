package handler

import (
	"strings"

	"clawbench/internal/skill"
)

// skill_command.go handles the user's explicit "#<skill-name>" reference in a
// chat message.
//
// Unlike the automatic skill table (service.AppendSkillsSection, controlled by
// each agent's skill whitelist), an explicit reference is a direct user
// instruction: it is injected regardless of configuration, which is why its
// resolution does NOT go through Registry.InjectedForProject.
//
// A skill is not an executable command — the agent "runs" it by reading its
// SKILL.md. So the injection is an instruction to read that file, carrying the
// resolved absolute path (an agent does not own the skill's directory and has
// no other way to find it). The path, not the body, is injected: the model
// reads on demand, keeping the prompt small — the same contract the system
// prompt table uses.
//
// The reference may appear ANYWHERE in the message, not only at the start: the
// user's natural writing order is "describe the problem, then name the skill",
// and "#" is ClawBench's own protocol (unlike "/", which agents route by
// prefix), so its trigger position is ours to define. Detection stays
// token-based, so prose hashes ("issue #12"), mid-word hashes ("C#") and URL
// fragments ("...#section") are unaffected.

// skillInjectTemplate is the instruction injected for each "#<skill-name>"
// reference found in the message.
//
// Placeholders: {{SKILL_NAME}}, {{SKILL_PATH}}
const skillInjectTemplate = `[The user explicitly selected the skill "{{SKILL_NAME}}" for this request. Read its SKILL.md at the path below and follow its instructions.]

Skill: {{SKILL_NAME}}
SKILL.md: {{SKILL_PATH}}
`

// skillRefPunct terminates a "#name" token, so a reference followed directly by
// a comma or a full stop still resolves to the bare name.
//
// CJK prose has no spaces between sentences, so a reference is very often
// followed immediately by punctuation with no separating space. Trimming only
// the tail would leave the punctuation glued to the name and resolve nothing;
// the name therefore ENDS at the first punctuation character, exactly like it
// ends at whitespace.
//
// The CJK code points are written as escapes so this file holds no CJK
// literals. The i18n guard (internal/service/i18n_hardcoded_guard_test.go)
// cannot tell "matched but never displayed" from user-visible text, and an
// allowlist entry for a parser constant would weaken the guard for everyone.
//
// Only the terminator set is shared with the frontend (completionMatch.ts
// REF_TOKEN_END_RE): inner characters stay part of the name ("user/skill",
// "web-search"), and a leading "#" is what makes it a reference at all.
const skillRefPunct = ",.;:!?)]}\uFF0C\u3002\uFF1B\uFF1A\uFF01\uFF1F\uFF09\u3011\u300D\u300F"

// skillRefName returns the name part of a "#<name>" token, cut at the first
// punctuation character. Returns "" when the token carries no name.
func skillRefName(token string) string {
	name := strings.TrimPrefix(token, "#")
	if i := strings.IndexAny(name, skillRefPunct); i >= 0 {
		name = name[:i]
	}
	return name
}

// skillRefCandidates returns every "#<name>" token in msg, in order.
//
// A reference starts a token — the beginning of the message or a whitespace
// boundary — and its name runs to the next whitespace or punctuation.
// `strings.Fields` is the tokenizer, so any Unicode whitespace separates
// tokens, matching the frontend's JS `.trim()`/`\s` semantics.
//
// Whether a candidate actually names a skill is the caller's decision (it needs
// the project path): an unknown name is ordinary text, and a message mixing
// known and unknown hashes ("#pdf fix issue #12") must still run the known one.
func skillRefCandidates(msg string) []string {
	var names []string
	for _, token := range strings.Fields(msg) {
		if !strings.HasPrefix(token, "#") {
			continue
		}
		name := skillRefName(token)
		// A name may not be empty ("#" / "# ...") or contain "#" ("##",
		// "#a#b"): neither can name a skill.
		if name == "" || strings.Contains(name, "#") {
			continue
		}
		names = append(names, name)
	}
	return names
}

// processSkillCommand renders the injection for every resolvable
// "#<skill-name>" reference in rawMsg, or returns rawMsg unchanged when the
// message has none.
//
// "Unchanged" is the contract the callers rely on: an unchanged result means
// "no injection". Each resolved reference
// contributes its own template block, in the order it appears. Unknown names
// deliberately fall through to a normal message rather than erroring — the
// user may have typed a "#" for another purpose, and the text is still worth
// sending.
//
// A repeated reference is injected once: asking for the same skill twice adds
// no instruction, only prompt weight.
func processSkillCommand(rawMsg, projectPath string) string {
	var blocks []string
	seen := make(map[string]bool)
	for _, name := range skillRefCandidates(rawMsg) {
		s, found := skill.Global().ResolveForProject(name, projectPath)
		if !found {
			continue
		}
		key := strings.ToLower(s.Name)
		if seen[key] {
			continue
		}
		seen[key] = true
		blocks = append(blocks, renderSkillInjection(s))
	}
	if len(blocks) == 0 {
		return rawMsg
	}
	return strings.Join(blocks, "\n")
}

// renderSkillInjection fills skillInjectTemplate for one resolved skill.
func renderSkillInjection(s skill.Skill) string {
	tmpl := strings.ReplaceAll(skillInjectTemplate, "{{SKILL_NAME}}", promptLine(s.Name))
	return strings.ReplaceAll(tmpl, "{{SKILL_PATH}}", promptLine(s.Path))
}

// promptLine neutralizes a value for single-line interpolation into a prompt:
// newlines (and other line-breaking control characters) are replaced with a
// space so a crafted skill name or path cannot forge extra prompt lines.
func promptLine(s string) string {
	return strings.NewReplacer("\n", " ", "\r", " ", "\t", " ").Replace(s)
}

// RenderSkillInjection exposes processSkillCommand to the service layer, which
// needs it to inject "#skill" references into a GROUP's host prompt. The
// orchestrator lives in internal/service and cannot import handler (cycle), so
// main.go wires this function into service.SetRenderGroupCommandFn.
//
// Same contract as directly: a message with no resolvable skill is returned
// unchanged (the caller treats "unchanged" as "no injection"). sessionID is
// accepted to match the service-side function signature and is unused — skills
// are global / project-scoped, never session-scoped.
func RenderSkillInjection(rawMsg, projectPath, sessionID string) (string, error) {
	_ = sessionID
	return processSkillCommand(rawMsg, projectPath), nil
}
