package service

import (
	"encoding/json"
	"fmt"
	"strings"
	"unicode/utf8"

	"clawbench/internal/textutil"

	"clawbench/internal/grouprouting"
	"clawbench/internal/model"
	"clawbench/internal/store"
)

// Fork/rewind sessions copy conversation history into ClawBench's own DB but
// start a fresh AI-side session, so the history has to be re-injected as text
// prepended to the next prompt. A long conversation would otherwise blow past
// the model's context window, so injection is bounded by a character budget:
// recent messages are kept verbatim, older ones are dropped, and a notice tells
// the model that compression happened (silence would make it think history was
// lost and re-ask questions it already answered).
//
// Only structural trimming (L0) and a tail window (L1) are applied — no LLM
// summarization. See docs/spec for the configurable budget
// (chat.fork_context_budget).

// defaultForkContextBudgetChars mirrors model.DefaultForkContextBudget for the
// case where the global was never populated (tests, early startup). Kept in
// sync with model.DefaultForkContextBudget.
const defaultForkContextBudgetChars = model.DefaultForkContextBudget

// forkToolInputValueMaxRunes gates L0 input trimming: a strip-key value is only
// replaced when it exceeds this many runes. Threshold-gating keeps ordinary
// inputs ({"command":"ls"}, {"file_path":"..."}) byte-identical, so trimming is
// deterministic and does not depend on whether the budget was exceeded.
const forkToolInputValueMaxRunes = 200

// forkTruncatedSuffix is the suffix truncateRunes appends. Duplicated here so
// the tail-window budget can reserve room for it; truncateRunes itself is
// shared with tool-output truncation and its behavior must not change.
const forkTruncatedSuffix = "...(truncated)"

// forkToolInputStripKeys are content-valued input keys whose payload is
// typically a whole file body or patch text. They are replaced by an
// "[omitted N chars]" marker, while locator keys (file_path, command, pattern,
// path, query, ...) are preserved so the model still knows what was touched.
var forkToolInputStripKeys = []string{
	contentKeyContent,
	"old_string",
	"new_string",
	"old_str",
	"new_str",
	"old_text",
	"new_text",
	contentKeyText,
	"code",
	"body",
}

// ForkContextOptions controls how fork history is rendered and bounded. The
// zero value is a valid "unbounded, lowercase roles, no header/footer" config
// once BudgetChars falls back to the default.
type ForkContextOptions struct {
	// Header and Footer wrap the injected history. Every injection path sets
	// them; forkInjectionOptions is the single preset that decides their value.
	Header, Footer string
	// CapitalizeRoles renders "User"/"Assistant" instead of the raw lowercase
	// role. Every current injection path sets it; the zero value keeps the raw
	// role and exists for unit tests of the renderer.
	CapitalizeRoles bool
	// PlainTextFallback recovers text from content that is not a
	// {"blocks":[...]} wrapper via ExtractPlainText. Without it such messages
	// are skipped entirely.
	PlainTextFallback bool
	// BudgetChars bounds the total rendered string in runes. <= 0 falls back to
	// defaultForkContextBudgetChars.
	BudgetChars int
	// CutoffID (>0) keeps only messages with id <= CutoffID. The copy-based fork
	// path does not need it (the copied rows are already truncated), but every
	// path that renders the SOURCE directly does: a fork point in the middle of
	// a conversation must not carry later messages into the background.
	CutoffID int64
	// IncludeStreaming keeps the session's in-flight replies (streaming=1)
	// instead of dropping them. Only "/btw" sets it: the question is asked while
	// the agent is still replying, so the half-written reply IS the subject.
	// Every other caller leaves it false — a fork/rewind point or a first
	// message of a forked session must only see completed history. The group
	// renderer honors it too (a group turn writes a streaming row per member).
	IncludeStreaming bool
}

// forkBackgroundHeader/Footer bracket the history injected into a forked or
// moved session. One definition: the direct-send path, the copy-based fork and
// the task-engine path all render the same block, and the ACP replay stripper
// in internal/handler recognizes this exact prefix.
const (
	forkBackgroundHeader = "[Below is the conversation history from before this session. Continue based on this context.]\n\n"
	forkBackgroundFooter = "[End of conversation history. Now answer the user's new question.]\n\n"
)

// forkInjectionOptions is the preset every fork/move path uses.
//
// cutoff (>0) keeps only messages up to the fork point; 0 means "the whole
// timeline" (the copy-based path already truncated the rows it renders).
// Keeping this in one place is what stops the direct-send, task-engine and
// /btw paths from drifting apart again.
func forkInjectionOptions(cutoff int64) ForkContextOptions {
	return ForkContextOptions{
		Header:            forkBackgroundHeader,
		Footer:            forkBackgroundFooter,
		CapitalizeRoles:   true,
		PlainTextFallback: true,
		BudgetChars:       model.ChatForkContextBudget,
		CutoffID:          cutoff,
	}
}

// ForkContextMessage is one rendered history entry: a role label and its body.
type ForkContextMessage struct {
	Role string
	Body string
	// IsUser marks this entry as authored by the human user. The budget
	// selection treats user entries as high priority, and it must NOT infer that
	// from Role: a group timeline labels entries with MEMBER DISPLAY NAMES, and
	// the human's label is the configurable nickname (user.nickname), which
	// no case-insensitive comparison against "user" can recognize. Leaving this
	// false falls back to the role comparison, so single-chat entries (labeled
	// "user"/"User") keep working without setting it.
	IsUser bool
}

// BuildForkContextWithOptions reads a session's history from the DB, renders it,
// and bounds the result to the configured budget.
func BuildForkContextWithOptions(sessionID string, o ForkContextOptions) string {
	var (
		messages []model.ChatMessage
		err      error
	)
	if o.IncludeStreaming {
		messages, err = store.GetMessagesBySessionIDRawIncludingStreaming(sessionID)
	} else {
		messages, err = store.GetMessagesBySessionIDRaw(sessionID)
	}
	if err != nil || len(messages) == 0 {
		return ""
	}
	if o.CutoffID > 0 {
		kept := make([]model.ChatMessage, 0, len(messages))
		for _, m := range messages {
			if m.ID <= o.CutoffID {
				kept = append(kept, m)
			}
		}
		messages = kept
	}

	// Batch-fetch tool call details for the session (input/output are stored
	// separately in chat_tool_calls, not in content JSON).
	toolCalls, err := GetToolCallsBySession(sessionID)
	if err != nil {
		toolCalls = nil // proceed without tool details; blocks get slim version
	}
	toolCallMap := make(map[string]*ToolCallRecord, len(toolCalls))
	for i := range toolCalls {
		toolCallMap[toolCalls[i].ToolID] = &toolCalls[i]
	}

	return BoundForkContext(RenderForkContextMessages(messages, toolCallMap, o), o)
}

// RenderGroupForkContext renders a GROUP session's aggregate timeline as the
// background text injected into a forked session (any target kind).
//
// It deliberately reads ONLY the group's own chat_history — never a member's
// session. Member rows carry no chat_history rows at all (their memory lives in
// their own CLI/ACP external session), so "each member's own history" is not
// even retrievable; and the group contract is that members exchange SPEECH TEXT
// only (tool calls and thinking stay private — group_inject.go, decision #9).
// Including tool payloads would also blow the budget: assistant entries average
// ~12 KB versus ~51 characters for user entries.
//
// cutoff (>0) keeps only messages with id <= cutoff, matching the fork point
// the user clicked. Unlike the single-chat path the cut point is NOT extended to
// the next assistant reply: a group "answer" to one user message is a multi-
// member discussion with no single reply to include, so extending would
// arbitrarily keep only the first speaker and drop the rest.
//
// Private notes (密送) never reach the rendered text: renderMentionsReadable
// drops a private mention span whole. That is the group contract — members
// exchange public speech only — and it is why "/btw" in a group cannot leak a
// note addressed to somebody else into the model's context.
func RenderGroupForkContext(groupID string, cutoff int64, o ForkContextOptions) string {
	var (
		msgs []model.ChatMessage
		err  error
	)
	if o.IncludeStreaming {
		msgs, err = store.GetMessagesBySessionIDRawIncludingStreaming(groupID)
	} else {
		msgs, err = store.GetMessagesBySessionIDRaw(groupID)
	}
	if err != nil || len(msgs) == 0 {
		return ""
	}
	if cutoff > 0 {
		kept := msgs[:0]
		for _, m := range msgs {
			if m.ID <= cutoff {
				kept = append(kept, m)
			}
		}
		msgs = kept
	}
	names := groupSpeakerNames(groupID)
	return BoundForkContext(renderGroupForkEntries(msgs, names), o)
}

// groupSpeakerNames maps a member ROW id to its display name for background
// rendering. Disabled AND removed members are included on purpose: their speech
// stays on the timeline and must stay attributed. This is an attribution-only
// lookup, not a roster — scheduling must never use it.
func groupSpeakerNames(groupID string) map[string]string {
	members, err := ListGroupMembersIncludingRemoved(groupID)
	if err != nil {
		return nil
	}
	names := make(map[string]string, len(members))
	for _, m := range members {
		names[m.ID] = m.Name
	}
	return names
}

// renderGroupForkEntries converts group timeline rows into history entries.
//
// System rows ("轮到用户发言" and membership changes) are skipped: they are
// orchestration events, not conversation. An entry whose body ends up empty is
// skipped too, so a tool-only or thinking-only reply adds no blank line. A row
// still being written is marked partial, exactly like the single-chat renderer:
// "/btw" is asked mid-discussion, so the half-written speech is often the
// subject of the question.
func renderGroupForkEntries(msgs []model.ChatMessage, names map[string]string) []ForkContextMessage {
	entries := make([]ForkContextMessage, 0, len(msgs))
	for _, m := range msgs {
		if m.Role != roleUser && m.Role != roleAssistant {
			continue
		}
		body := groupForkBody(m, names)
		if body == "" {
			continue
		}
		if m.Streaming {
			body += forkStreamingSuffix
		}
		entries = append(entries, ForkContextMessage{Role: groupForkRole(m, names), Body: body, IsUser: m.Role == roleUser})
	}
	return entries
}

// groupForkRole is the display label for one timeline row: the human user's
// reserved participant name, or the speaking member's display name.
func groupForkRole(m model.ChatMessage, names map[string]string) string {
	if m.Role == roleUser {
		return groupUserTarget()
	}
	if n := names[m.AgentID]; n != "" {
		return n
	}
	return "成员"
}

// groupForkBody renders one row's readable text: protocol tags stripped, ask-
// question cards kept as prose (they are part of what was discussed), and user
// attachments summarized the same way the live injection does.
func groupForkBody(m model.ChatMessage, names map[string]string) string {
	text := strings.TrimSpace(stripAskQuestionTags(ExtractPlainText(m.Content)))
	if m.Role == roleUser {
		text = renderMentionsReadable(userTextWithAttachments(text, m.Files), names)
	} else {
		text = renderMentionsReadable(text, names)
	}
	text = strings.TrimSpace(grouprouting.StripGoalSatisfied(text))

	questions := askQuestionTexts(m.Content)
	if len(questions) == 0 {
		return text
	}
	rendered := make([]string, 0, len(questions)+1)
	if text != "" {
		rendered = append(rendered, text)
	}
	for _, q := range questions {
		rendered = append(rendered, "[提问] "+q)
	}
	return strings.Join(rendered, "\n")
}

// RenderForkContextMessages converts stored messages into ordered history

// entries (chronological). Text blocks are kept as-is, tool_use blocks are
// rendered as structured JSON with their input trimmed, and thinking/warning/
// error blocks are skipped.
func RenderForkContextMessages(msgs []model.ChatMessage, toolCallMap map[string]*ToolCallRecord, o ForkContextOptions) []ForkContextMessage {
	trimmed := trimToolCallInputs(toolCallMap)
	entries := make([]ForkContextMessage, 0, len(msgs))

	for _, m := range msgs {
		if m.Role != roleUser && m.Role != roleAssistant {
			continue
		}
		role := m.Role
		if o.CapitalizeRoles {
			role = strings.ToUpper(role[:1]) + role[1:]
		}

		var wrapper struct {
			Blocks []model.ContentBlock `json:"blocks"`
		}
		// Unmarshal first rather than gating on a `{"blocks":` prefix: the
		// prefix check only holds because json.Marshal emits sorted keys, and it
		// would silently drop history written with leading whitespace or by an
		// indenting encoder. A nil Blocks slice means "not a block wrapper" —
		// an empty `[]` still counts as one, matching the pre-unification paths.
		if json.Unmarshal([]byte(m.Content), &wrapper) != nil || wrapper.Blocks == nil {
			// Non-block content: recover plain text. The unified extractor
			// prevents nested JSON serializations (bare content arrays, ACP
			// notification wrappers from sync replay) leaking raw JSON.
			if !o.PlainTextFallback {
				continue
			}
			content := ExtractPlainText(m.Content)
			if content == "" {
				continue
			}
			if m.Streaming {
				content += forkStreamingSuffix
			}
			entries = append(entries, ForkContextMessage{Role: role, Body: content})
			continue
		}

		parts := extractMessageParts(wrapper.Blocks, trimmed)
		if len(parts) == 0 {
			continue
		}
		body := strings.Join(parts, "\n\n")
		if m.Streaming {
			// The row is still being written, so this is a partial reply. Say so:
			// otherwise the model reads a sentence that stops mid-thought as a
			// complete answer and may explain it as if it were finished.
			body += forkStreamingSuffix
		}
		entries = append(entries, ForkContextMessage{Role: role, Body: body})
	}
	return entries
}

// forkStreamingSuffix marks a half-written reply in the injected history. It is
// appended INSIDE the entry body so the role prefix and the budget accounting
// stay unchanged.
const forkStreamingSuffix = "\n\n[This reply is still being generated — the text above is only what has been written so far.]"

// BoundForkContext renders entries into the final injected string.
//
// Selection is priority-based rather than a plain trailing window:
//
//   - User entries are chosen first, newest-first, and an entry that does not
//     fit is TRUNCATED rather than dropped — a partial instruction still
//     constrains the model, a missing one does not. Measured against a real
//     installation, user messages average ~51 characters while assistant entries
//     average ~12 KB (they carry the tool_use input/output that dominates the
//     budget), so keeping all of them costs almost nothing.
//   - Assistant entries then fill whatever budget is left, newest-first. They are
//     skipped rather than truncated: their bodies are tool payloads, where a
//     partial excerpt rarely helps.
//
// So "every user message is preserved" holds for every user message that fits;
// a single user message larger than the whole budget is truncated, not dropped.
//
// The returned string is bounded by BudgetChars whenever the budget can hold the
// wrapper (header + notice + footer) plus one rune. Below that floor the wrapper
// alone already exceeds the budget, so only the wrapper is emitted — the model
// still learns that history was compressed. Measured floor: 118 runes without a
// header/footer, 281 with the handler's wrapper. Both config layers keep real
// budgets far above it (PATCH validator rejects < 1, the frontend enforces
// min 1000, the default is 100000).
func BoundForkContext(entries []ForkContextMessage, o ForkContextOptions) string {
	if len(entries) == 0 {
		return ""
	}

	budget := o.BudgetChars
	if budget <= 0 {
		budget = defaultForkContextBudgetChars
	}

	// Reserve the wrapper and the notice's upper bound (as if every entry were
	// omitted), so the notice can never push the rendered string over budget.
	// The over-reservation is at most a few digits.
	reserve := utf8.RuneCountInString(o.Header) +
		utf8.RuneCountInString(o.Footer) +
		utf8.RuneCountInString(forkOmissionNotice(len(entries)))
	avail := budget - reserve
	if avail < 1 {
		// Below the floor: nothing can be selected, and the guards below keep
		// even a truncated entry out so the overflow stays at the wrapper.
		avail = 1
	}

	// chosen maps entry index -> body to render (already truncated when needed).
	// Two passes fill it, so rendering walks entries in index order to restore
	// chronology.
	chosen := selectForkEntries(entries, avail)

	// Everything not kept was dropped.
	omitted := len(entries) - len(chosen)

	var sb strings.Builder
	sb.WriteString(o.Header)
	if omitted > 0 {
		sb.WriteString(forkOmissionNotice(omitted))
	}
	for i := range entries {
		body, ok := chosen[i]
		if !ok {
			continue
		}
		sb.WriteString(entries[i].Role)
		sb.WriteString(": ")
		sb.WriteString(body)
		sb.WriteString("\n\n")
	}
	sb.WriteString(o.Footer)
	return sb.String()
}

// selectForkEntries picks which entries to inject and returns a map from entry
// index to the body to render (already truncated where needed). Rendering walks
// the entries in index order, so chronology is preserved regardless of the order
// in which entries were selected here.
//
// Selection is priority-based rather than a plain trailing window:
//
//   - User entries first, newest-first. One that does not fit is truncated
//     rather than dropped, because a partial instruction still constrains the
//     model while a missing one does not. Each is capped at an equal share of the
//     remaining room so a single oversized message (a pasted log, say) cannot
//     consume the budget and evict every older instruction.
//   - Assistant entries then fill the leftover room, newest-first. They are
//     skipped rather than truncated: their bodies are tool payloads, where a
//     partial excerpt rarely helps.
func selectForkEntries(entries []ForkContextMessage, avail int) map[int]string {
	chosen := make(map[int]string, len(entries))
	used := 0

	// Indices of user entries, newest-first.
	var userIdx []int
	for i := len(entries) - 1; i >= 0; i-- {
		if isUserEntry(entries[i]) {
			userIdx = append(userIdx, i)
		}
	}

	for pos, i := range userIdx {
		e := entries[i]
		if cost := forkEntryCost(e); used+cost <= avail {
			chosen[i] = e.Body
			used += cost
			continue
		}
		room := avail - used - forkEntryOverhead(e)
		if remaining := len(userIdx) - pos; remaining > 1 {
			room /= remaining
		}
		if room <= utf8.RuneCountInString(forkTruncatedSuffix) {
			// Not even a truncated body fits. `used` only grows and every entry
			// has the same overhead, so no older user entry can fit either.
			break
		}
		body := forkTruncateBody(e.Body, room)
		chosen[i] = body
		used += forkEntryOverhead(e) + utf8.RuneCountInString(body)
	}

	// Assistant entries fill whatever budget the user entries left.
	for i := len(entries) - 1; i >= 0; i-- {
		if isUserEntry(entries[i]) {
			continue
		}
		e := entries[i]
		if cost := forkEntryCost(e); used+cost <= avail {
			chosen[i] = e.Body
			used += cost
		}
	}

	// Degenerate case: nothing fit at all, i.e. the session's entries are all
	// oversized assistant replies. Truncate the newest so the model still gets
	// recent context rather than an empty history.
	if len(chosen) == 0 {
		last := len(entries) - 1
		if room := avail - forkEntryOverhead(entries[last]); room > utf8.RuneCountInString(forkTruncatedSuffix) {
			chosen[last] = forkTruncateBody(entries[last].Body, room)
		}
	}

	return chosen
}

// isUserEntry reports whether an entry is a user message.
//
// The role may be capitalized for display (ForkContextOptions.CapitalizeRoles,
// used by the web chat path), so this compares case-insensitively. Matching the
// lowercase role constant directly would classify every entry on that path as an
// assistant and silently invert the priority this file exists to enforce.
func isUserEntry(e ForkContextMessage) bool {
	if e.IsUser {
		return true
	}
	return strings.EqualFold(e.Role, roleUser)
}

// forkEntryOverhead is the per-entry cost that is not the body: the "role: "
// prefix and the "\n\n" separator written after each entry.
func forkEntryOverhead(e ForkContextMessage) int {
	return utf8.RuneCountInString(e.Role) + 2 + 2
}

// forkEntryCost is the full rendered cost of an entry.
func forkEntryCost(e ForkContextMessage) int {
	return forkEntryOverhead(e) + utf8.RuneCountInString(e.Body)
}

// forkTruncateBody truncates a body to fit bodyRoom runes including the
// truncation suffix. Callers must ensure bodyRoom exceeds the suffix length;
// otherwise truncateRunes' own floor would produce a body longer than the room
// reserved for it, pushing the rendered line over the budget.
func forkTruncateBody(body string, bodyRoom int) string {
	limit := bodyRoom - utf8.RuneCountInString(forkTruncatedSuffix)
	if limit < 1 {
		limit = 1
	}
	return textutil.TruncateRunes(body, limit, "...(truncated)")
}

// forkOmissionNotice tells the model that earlier history was compressed, so it
// does not mistake the shortened transcript for the whole conversation. The
// wording deliberately does not promise that the remaining entries are complete:
// the newest entry is truncated when it alone exceeds the budget.
//
// Only the count varies, so forkOmissionNotice(len(entries)) is a valid upper
// bound for reserving budget space before the actual count is known.
func forkOmissionNotice(omitted int) string {
	return fmt.Sprintf(
		"[Note: %d earlier messages were omitted to fit the context window. The messages below are the most recent available.]\n\n",
		omitted,
	)
}

// TrimToolInput replaces oversized content-valued keys in a tool input with an
// "[omitted N chars]" marker, preserving locator keys. Values at or below
// maxValueRunes are left untouched. The walk descends into nested objects and
// arrays, because backends normalize multi-edit payloads into a nested shape
// (e.g. Pi's {"edits":[{"old_string":...}]}) where the bulk lives below the top
// level. The result is always valid JSON when the input was valid JSON;
// non-object or malformed input is returned unchanged.
func TrimToolInput(input json.RawMessage, maxValueRunes int) json.RawMessage {
	if len(input) == 0 || maxValueRunes <= 0 {
		return input
	}
	var obj any
	if err := json.Unmarshal(input, &obj); err != nil {
		return input
	}

	if !trimToolInputValue(obj, maxValueRunes, 0) {
		return input
	}

	out, err := json.Marshal(obj)
	if err != nil {
		return input
	}
	return out
}

// forkToolInputMaxDepth caps the recursive walk. Tool inputs are shallow in
// practice; the cap keeps a pathologically nested payload from turning into deep
// recursion (json.Unmarshal allows nesting far deeper than anything meaningful
// here).
const forkToolInputMaxDepth = 8

// trimToolInputValue walks a decoded JSON value, replacing oversized
// content-valued keys. It reports whether anything changed.
func trimToolInputValue(v any, maxValueRunes, depth int) bool {
	if depth > forkToolInputMaxDepth {
		return false
	}
	changed := false

	switch node := v.(type) {
	case map[string]any:
		for key, val := range node {
			if s, ok := val.(string); ok && isForkStripKey(key) {
				if n := utf8.RuneCountInString(s); n > maxValueRunes {
					node[key] = fmt.Sprintf("[omitted %d chars]", n)
					changed = true
				}
				continue
			}
			// Recurse into containers so nested edits arrays are covered.
			if trimToolInputValue(val, maxValueRunes, depth+1) {
				changed = true
			}
		}
	case []any:
		// Elements are maps/slices (reference types), so mutations made while
		// descending are visible in node without reassignment.
		for _, val := range node {
			if trimToolInputValue(val, maxValueRunes, depth+1) {
				changed = true
			}
		}
	}
	return changed
}

// isForkStripKey reports whether an input key holds content (a whole file body
// or patch text) rather than a locator such as file_path or command.
func isForkStripKey(key string) bool {
	for _, k := range forkToolInputStripKeys {
		if k == key {
			return true
		}
	}
	return false
}

// trimToolCallInputs returns a copy of toolCallMap whose entries have trimmed
// inputs. Records that need no trimming are shared, not copied. Applied at
// render time (not inside FormatToolUseBlock) so the exported formatter keeps
// its own contract and tests.
func trimToolCallInputs(toolCallMap map[string]*ToolCallRecord) map[string]*ToolCallRecord {
	if len(toolCallMap) == 0 {
		return toolCallMap
	}
	out := make(map[string]*ToolCallRecord, len(toolCallMap))
	for id, tc := range toolCallMap {
		if tc == nil {
			continue
		}
		trimmed := TrimToolInput(tc.Input, forkToolInputValueMaxRunes)
		if string(trimmed) == string(tc.Input) {
			out[id] = tc
			continue
		}
		clone := *tc
		clone.Input = trimmed
		out[id] = &clone
	}
	return out
}
