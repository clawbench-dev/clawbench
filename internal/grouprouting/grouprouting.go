// Package grouprouting parses a group-chat agent's routing/mention decision
// from its assistant text.
//
// Both group-chat modes express themselves through ONE unified signal: a
// `cb-schedule` fenced code block holding one JSON object (see internal/blockfence).
// These are ENGINE-INTERNAL blocks, not declared cards: they are parsed here
// and stripped from the bubble text, never rendered as a card.
//
//	```cb-schedule
//	{"schedule":"group-mention","data":{"targets":["A","B"],"text":"给 A、B 的内容"}}
//	```
//	```cb-schedule
//	{"schedule":"group-mention","data":{"targets":["C"],"private":true,"text":"只有 C 能看到的密送"}}
//	```
//	```cb-schedule
//	{"schedule":"group-end"}
//	```
//	```cb-schedule
//	{"schedule":"goal-satisfied"}
//	```
//
//	  - HOST mode: the host names the next speakers (targets) and hands them a
//	    directive (text).
//	  - FREE mode: any member names the member(s) it wants to hand the floor to;
//	    `text` is what it says to them.
//	  - AUTO-CRUISE: a participant declares the goal met (Result.GoalSatisfied),
//	    the completion signal that ends a cruising turn (see the design doc §15).
//
// `private: true` marks a note only its targets may see. `mode: "parallel"`
// makes a public mention's targets speak concurrently (absent/unknown →
// sequential, never malformed).
//
// Contract: detect-then-parse; an unparseable `group-mention` block is NEVER
// stripped — Raw is returned so the caller keeps the original text visible.
// Status blocks (group-end / goal-satisfied) are fail-closed: a block naming
// them is recognized and stripped even when its JSON is malformed (a
// half-written signal truncated by streaming must not leak to the user).
//
// The package deliberately imports only internal/blockfence, so every layer can
// depend on it without an import cycle. The TypeScript mirror lives in
// web/src/utils/groupRouting.ts and the two are kept in sync by
// testdata/parity_corpus.json.
package grouprouting

import (
	"encoding/json"
	"strings"

	"clawbench/internal/blockfence"
)

// MentionEntry is one parsed group-mention block.
type MentionEntry struct {
	// Targets are the named members the block addresses, in order, trimmed,
	// empties dropped.
	Targets []string
	// Content is the block's text, trimmed. For a public mention it is the
	// directive/utterance handed to the targets; for a private one it is the
	// note only the targets may see.
	Content string
	// Private reports whether the block carried `"private": true`.
	Private bool
	// Mode is the delivery mode for this block's targets: ModeParallel when
	// the block carried `"mode":"parallel"` (case-insensitive), else
	// ModeSequential. It only affects PUBLIC mentions (a private note's
	// delivery is governed by the pending-BCC contract, not by this field). An
	// unknown/absent mode value is ModeSequential and does NOT make the block
	// malformed.
	Mode string
}

// Delivery modes for a mention block (the `mode` field).
const (
	// ModeSequential means the block's targets speak one after another, each
	// seeing the previous speaker's output. This is the default and preserves
	// pre-existing behavior for untagged mentions.
	ModeSequential = "sequential"
	// ModeParallel means the block's targets speak CONCURRENTLY and must not
	// see each other's output this round (the "simultaneous, mutually
	// non-referencing" semantics). See the design's parallel-speaking section.
	ModeParallel = "parallel"
)

// MentionGroup is one public mention block flattened for the orchestrator: the
// members it names plus how they should speak. It is the source of truth for
// routing (Result.Speakers is derived from it), because it preserves the
// PER-BLOCK boundary that the flat Speakers list loses — and `mode` is a
// per-block property.
type MentionGroup struct {
	// Members are the block's targets, in order, trimmed, empties dropped, and
	// de-duplicated ACROSS groups (a member appears in at most one group — the
	// first that names it).
	Members []string `json:"members"`
	// Parallel reports whether this group speaks concurrently.
	Parallel bool `json:"parallel"`
	// Instruction is this block's text (the directive handed to its members).
	Instruction string `json:"instruction"`
}

// BccEntry is one private note from a speaker to a subset of the named
// participants. It is the display shape of a private group-mention.
type BccEntry struct {
	// Targets are the named members the note is addressed to, in order,
	// trimmed, empties dropped.
	Targets []string `json:"targets"`
	// Content is the note's text, trimmed.
	Content string `json:"content"`
}

// Result is the outcome of parsing an agent message.
type Result struct {
	// Found reports whether at least one well-formed mention block was located.
	Found bool
	// Mentions is every well-formed mention block in the order it appeared,
	// public and private interleaved.
	Mentions []MentionEntry
	// Groups is the ordered list of PUBLIC mention blocks, each flattened to
	// its members + mode + instruction. It is the source of truth for routing:
	// the orchestrator iterates groups so it can run a `parallel` group
	// concurrently and a `sequential` group one-at-a-time. Groups whose members
	// are all already claimed by an earlier group are dropped (they would be
	// empty). Speakers is derived from Groups.
	Groups []MentionGroup
	// Speakers is the ordered, de-duplicated list of targets across the PUBLIC
	// mentions (== the concatenation of Groups' members). Non-empty only when
	// Found is true. It is the host orchestrator's routing list and the free
	// orchestrator's relay list, for callers that do not need grouping.
	Speakers []string
	// Instruction is the PUBLIC content: every public mention's text joined by
	// a blank line, trimmed. It is the directive handed to the named members
	// (empty when there is none).
	Instruction string
	// Bcc holds the private notes, in the order they appeared.
	Bcc []BccEntry
	// Before is the text OUTSIDE every engine block that precedes the first
	// public mention block, trimmed. It is the speaker's background context. It
	// is a positional slice, not a parse result: it is populated whenever a
	// block is located, even when the block itself is malformed. Callers that
	// require a valid routing decision must gate on Found. Parse never strips.
	Before string
	// After is the text outside every engine block that follows the last
	// public mention block, trimmed (empty when there is none).
	After string
	// End reports whether the discussion is over (a group-end block).
	End bool
	// GoalSatisfied reports whether the speaker declared the goal met (a
	// goal-satisfied block), the auto-cruise completion signal. It is a
	// per-message fact (the speaker's own declaration), NOT a session-level
	// state: the orchestrator resets its vote tally every confirmation round.
	// A signal written inside a mention block's `text` string is not a block
	// and never counts.
	GoalSatisfied bool
	// Raw is the matched block text, retained for logging. Callers keep the
	// original message text regardless (this package never mutates input).
	Raw string
}

// isStatusSignal reports whether card names one of the content-free status
// blocks this package recognizes.
func isStatusSignal(name string) bool {
	return name == blockfence.SchedGroupEnd || name == blockfence.SchedGoalSatisfied
}

// isEngineSignal reports whether name is any schedule block this package owns
// (mentions included).
func isEngineSignal(name string) bool {
	return name == blockfence.SchedGroupMention || isStatusSignal(name)
}

// MentionFromBlock reads a group-mention block's data into an entry. ok is
// false when the block is malformed: the JSON is invalid, `data.targets` is
// not a non-empty array of non-empty strings (after trimming). An unknown or
// non-string `mode` / non-bool `private` / non-string `text` fall back to
// their defaults and never make the block malformed.
func MentionFromBlock(b blockfence.Block) (*MentionEntry, bool) { //nolint:gocyclo // 逐字段解析并保持与 TS 端一致的失败语义
	if b.Name != blockfence.SchedGroupMention || !b.Valid || len(b.Data) == 0 {
		return nil, false
	}
	var data map[string]json.RawMessage
	if err := json.Unmarshal(b.Data, &data); err != nil {
		return nil, false
	}
	rawTargets, ok := data["targets"]
	if !ok {
		return nil, false
	}
	// 逐项必须是字符串：`json.Unmarshal` 到 []string 会把 null 解成 "" 而
	// 不报错，typescript 端则是 typeof !== 'string' 即判整块非法——两端必须
	// 一致（语料 targets_null_entry_not_parsed 钉住）。
	var raws []json.RawMessage
	if err := json.Unmarshal(rawTargets, &raws); err != nil {
		return nil, false
	}
	targets := make([]string, 0, len(raws))
	for _, raw := range raws {
		trimmedRaw := strings.TrimSpace(string(raw))
		if !strings.HasPrefix(trimmedRaw, `"`) {
			return nil, false // null / number / object: not a string (TS agrees)
		}
		var n string
		if json.Unmarshal(raw, &n) != nil {
			return nil, false
		}
		if t := strings.TrimSpace(n); t != "" {
			targets = append(targets, t)
		}
	}
	if len(targets) == 0 {
		return nil, false
	}
	entry := &MentionEntry{Targets: targets, Mode: ModeSequential}
	if raw, ok := data["text"]; ok {
		var text string
		if json.Unmarshal(raw, &text) == nil {
			entry.Content = strings.TrimSpace(text)
		}
	}
	if raw, ok := data["private"]; ok {
		var priv bool
		if json.Unmarshal(raw, &priv) == nil {
			entry.Private = priv
		}
	}
	if raw, ok := data["mode"]; ok {
		var mode string
		if json.Unmarshal(raw, &mode) == nil && strings.EqualFold(strings.TrimSpace(mode), ModeParallel) {
			entry.Mode = ModeParallel
		}
	}
	return entry, true
}

// stripEngineBlocks removes every engine block (mentions and status blocks,
// well-formed or not) from a slice of text. It is used to derive the prose
// around the blocks (Before / After) without protocol residue.
func stripEngineBlocks(text string) string {
	return blockfence.Replace(text, blockfence.ScheduleLanguage, func(b blockfence.Block) bool {
		return isEngineSignal(b.Name)
	}, func(blockfence.Block) string { return "" })
}

// Parse locates every mention block in an agent message and the status signals.
//
// A well-formed mention (valid JSON, a non-empty targets array) is parsed for
// display; a malformed one is NOT parsed and NOT stripped (the
// detect-then-parse / never-lose-content contract). Parse never mutates input.
func Parse(text string) Result { //nolint:gocyclo // 逐块扫描并分别归类，拆开会打断顺序
	var res Result
	blocks := blockfence.Scan(text, blockfence.ScheduleLanguage)
	if len(blocks) == 0 {
		return res
	}

	// Locate every well-formed mention for display, in order.
	firstPublicStart, lastPublicEnd := -1, -1
	for _, b := range blocks {
		switch b.Name {
		case blockfence.SchedGroupMention:
			entry, ok := MentionFromBlock(b)
			if !ok {
				continue // malformed: not a mention, leave the block in place
			}
			res.Mentions = append(res.Mentions, *entry)
			res.Raw = b.Raw
			if !entry.Private {
				if firstPublicStart < 0 {
					firstPublicStart = b.Start
				}
				lastPublicEnd = b.End
			}
		case blockfence.SchedGroupEnd:
			res.End = true
			if res.Raw == "" {
				res.Raw = b.Raw
			}
		case blockfence.SchedGoalSatisfied:
			res.GoalSatisfied = true
			if res.Raw == "" {
				res.Raw = b.Raw
			}
		}
	}

	// Before / After are the prose surrounding the mentions. Before slices
	// around the first PUBLIC mention, falling back to the first engine block
	// when there is no public one (so a malformed mention block still delimits
	// it). Every engine block is stripped from the slice.
	if firstPublicStart < 0 {
		for _, b := range blocks {
			if isEngineSignal(b.Name) {
				firstPublicStart = b.Start
				break
			}
		}
	}
	if firstPublicStart >= 0 {
		res.Before = strings.TrimSpace(stripEngineBlocks(text[:firstPublicStart]))
	}
	if lastPublicEnd >= 0 {
		res.After = strings.TrimSpace(stripEngineBlocks(text[lastPublicEnd:]))
	}
	if len(res.Mentions) == 0 {
		return res
	}

	res.Found = true
	res.deriveRoutingView()
	return res
}

// deriveRoutingView fills Bcc, Groups, Speakers and Instruction from Mentions.
// Groups is the source of truth: it preserves the PER-BLOCK boundary (needed
// because `mode` is a per-block property) and the per-block instruction.
// Speakers is the flat de-duplicated concatenation of the groups' members, kept
// for callers that do not care about grouping.
//
// Cross-group de-duplication: a member named by an earlier group is not
// re-listed in a later one (it would otherwise speak twice in one round). A
// group left with no unclaimed members is dropped (empty group).
func (r *Result) deriveRoutingView() {
	claimed := map[string]bool{}
	for _, e := range r.Mentions {
		if e.Private {
			r.Bcc = append(r.Bcc, BccEntry{Targets: e.Targets, Content: e.Content})
			continue
		}
		group := MentionGroup{
			Parallel:    e.Mode == ModeParallel,
			Instruction: e.Content,
		}
		for _, t := range e.Targets {
			if claimed[t] {
				continue
			}
			claimed[t] = true
			group.Members = append(group.Members, t)
			r.Speakers = append(r.Speakers, t)
		}
		if len(group.Members) > 0 {
			r.Groups = append(r.Groups, group)
		}
		if e.Content != "" {
			if r.Instruction != "" {
				r.Instruction += "\n\n"
			}
			r.Instruction += e.Content
		}
	}
}

// hasScheduleWord is the cheap pre-filter: cb-schedule fences are matched
// case-insensitively (see blockfence.languageOf), so this guard must lowercase
// too — a case-sensitive guard silently skipped stripping for `CB-SCHEDULE`.
func hasScheduleWord(text string) bool {
	return strings.Contains(strings.ToLower(text), blockfence.ScheduleLanguage)
}

// StripEndTag removes the end-signal and goal-satisfied blocks from text,
// returning the text unchanged when there is none. It exists because both are
// internal signals and must not leak into a member's injected context (nor into
// a user-visible bubble / quote / TTS / push boundary).
func StripEndTag(text string) string {
	if !hasScheduleWord(text) {
		return text
	}
	hit := false
	out := blockfence.Replace(text, blockfence.ScheduleLanguage, func(b blockfence.Block) bool {
		if isStatusSignal(b.Name) {
			hit = true
			return true
		}
		return false
	}, func(blockfence.Block) string { return "" })
	if !hit {
		return text
	}
	return strings.TrimSpace(out)
}

// StripGoalSatisfied removes ONLY the auto-cruise completion signal (a
// goal-satisfied block) from text, leaving everything else — including any
// mention blocks — untouched.
//
// It is the SINGLE-CHAT counterpart of StripProtocolTags. A single chat must
// NOT go through StripProtocolTags: that also unwraps/removes mention blocks,
// which would truncate a reply that merely DISCUSSES the block syntax
// (regression 58879). The goal-satisfied block is content-free, so removing it
// loses nothing — and single-chat cruise DOES emit it, so it must be stripped
// at every text boundary that leaves the device (summary / preview / TTS / RAG).
// Mirrors the TS stripGoalSatisfiedTag in web/src/utils/groupRouting.ts.
func StripGoalSatisfied(text string) string {
	if !hasScheduleWord(text) {
		return text
	}
	has := false
	out := blockfence.Replace(text, blockfence.ScheduleLanguage, func(b blockfence.Block) bool {
		if b.Name == blockfence.SchedGoalSatisfied {
			has = true
			return true
		}
		return false
	}, func(blockfence.Block) string { return "" })
	if !has {
		return text
	}
	return strings.TrimSpace(out)
}

// StripProtocolTags removes every engine signal block from text while keeping
// the PUBLIC prose: public mention blocks are unwrapped (their `text` survives),
// private mentions are removed entirely (fail-closed — a private note must
// never reach a non-target), malformed mention blocks are dropped whole
// (fail-closed), and the status blocks are dropped.
//
// It is what a group MEMBER should see of the HOST's speech in host mode: the
// host's rules and public directives survive, but the blocks and every private
// note do not, so a member cannot imitate the routing format (the "everyone
// declares itself the chair" incident) and cannot read someone else's note.
//
// It is ALSO the fail-closed primitive for the reading-summary / TTS /
// push-notification / quote boundaries: those texts leave the device or are
// spoken aloud, so a private note would leak. Same rule, same function.
func StripProtocolTags(text string) string {
	if !hasScheduleWord(text) {
		return text
	}
	cleaned := ReplaceMentions(text, func(entry *MentionEntry) string {
		if entry == nil || entry.Private {
			return "" // malformed or private: drop the whole block
		}
		return entry.Content
	})
	out := StripEndTag(cleaned)
	if out == text {
		return text // 没有任何引擎块：原样返回（不改空白）
	}
	return strings.TrimSpace(out)
}

// ReplaceMentions rewrites every group-mention block in text using fn: fn
// receives the parsed entry, or nil when the block is malformed (the caller
// decides, typically by dropping it — fail-closed). It returns the replacement
// text. Other blocks (status, unknown cards) are left untouched; use
// StripEndTag for those.
func ReplaceMentions(text string, fn func(*MentionEntry) string) string {
	if !hasScheduleWord(text) {
		return text
	}
	return blockfence.Replace(text, blockfence.ScheduleLanguage, func(b blockfence.Block) bool {
		return b.Name == blockfence.SchedGroupMention
	}, func(b blockfence.Block) string {
		entry, ok := MentionFromBlock(b)
		if !ok {
			return fn(nil)
		}
		return fn(entry)
	})
}
