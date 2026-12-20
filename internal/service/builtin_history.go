package service

import (
	"encoding/json"
	"fmt"
	"strings"

	"clawbench/internal/textutil"

	"clawbench/internal/agentcore"
	"clawbench/internal/agentcore/compaction"
	"clawbench/internal/ai"
	"clawbench/internal/askquestion"
	"clawbench/internal/mcpserver"
	"clawbench/internal/model"
	"clawbench/internal/store"
)

// builtinBackendID mirrors builtin.BackendID.
//
// Duplicated as a constant rather than imported so this package does not depend
// on the backend plugin (which imports ai and model, and would create a cycle
// once it needs a service seam). A drift test pins the two together.
const builtinBackendID = "builtin"

// isBuiltinBackend reports whether backendID is the in-process built-in agent.
func isBuiltinBackend(backendID string) bool {
	return backendID == builtinBackendID
}

// buildBuiltinHistory renders a session's prior turns for a self-hosted
// backend, using the fallback budget for models whose window is unknown.
//
// Every external backend keeps its own transcript and is resumed by session id,
// so replaying ours would duplicate the conversation. The built-in backend has
// no such transcript: it runs in this process, so ClawBench's own history IS its
// context. That is why this is filled here (service owns the DB) and carried on
// ChatRequest.History.
//
// beforeMessageID excludes this turn's own user message, which is persisted
// BEFORE the request is built. Without the boundary the prompt appears twice —
// once from history, once as the prompt — and the model answers a question it
// was asked twice, which reads as a doubled instruction.
//
// summary is the stored compaction state. When it covers earlier messages, only
// the messages AFTER its boundary are replayed: the summary already stands for
// the rest, and replaying them too would put back exactly the tokens compaction
// removed — and make the next turn compact again, forever.
//
// Tool calls ride along. Dropping them was the root of the 2026-11-20
// hallucination: the model saw a transcript of its own claims ("I changed the
// file", "tests pass") with no tool record to contradict it, so it continued
// the fiction.
//
// Payloads are replayed IN FULL when the budget is unlimited (the model's
// window is known). That follows pi: it only truncates tool results while
// building a summary, never in the live context. Capping every replayed result
// at 2000 runes meant a file the agent had read survived as its first 2000
// characters forever — the agent "forgot" what it had just read, and the
// context grew much more slowly than the conversation. The engine's compaction
// is what bounds a known window, so a second silent cut here is pure loss.
//
// The fallback budget (unknown window) still caps payloads: without a known
// window nothing else bounds the replay, and one large read would otherwise be
// sent on every turn.
func buildBuiltinHistory(sessionID string, beforeMessageID int64, summary builtinSummary) []ai.HistoryMessage {
	return buildBuiltinHistoryWithBudget(sessionID, beforeMessageID, summary, builtinHistoryFallbackTokens)
}

// buildBuiltinHistoryWithBudget is buildBuiltinHistory with an explicit token
// budget. Zero means unlimited: the engine compacts when the model's window is
// known, and the caller should not also drop turns (that is the silent loss this
// package was written to stop).
//
// The budget is a TOKEN estimate, not a character count: "40k runes" means
// roughly 20k tokens of Chinese and 10k of English, so the same constant gave
// the model wildly different amounts of history depending on the language.
func buildBuiltinHistoryWithBudget(sessionID string, beforeMessageID int64, summary builtinSummary, budgetTokens int) []ai.HistoryMessage {
	if sessionID == "" {
		return nil
	}
	messages, err := store.GetMessagesBySessionIDRaw(sessionID)
	if err != nil || len(messages) == 0 {
		return nil
	}

	calls, cards := builtinToolCalls(messages, budgetTokens > 0)
	turns := collectBuiltinTurns(messages, beforeMessageID, summary, calls, cards)
	if len(turns) == 0 {
		return nil
	}

	start := builtinHistoryStart(turns, budgetTokens)
	out := make([]ai.HistoryMessage, 0, len(turns)-start)
	if start > 0 {
		// Tell the model that earlier turns exist but were omitted, so it does
		// not treat the visible history as the whole conversation.
		out = append(out, ai.HistoryMessage{
			Role: roleUser,
			Text: "[Earlier conversation omitted to fit the context window. " +
				"The visible messages continue from here.]",
		})
	}
	for _, t := range turns[start:] {
		out = append(out, ai.HistoryMessage{
			Role:     t.role,
			Text:     t.text,
			ID:       t.id,
			Turn:     t.turn,
			Segments: t.segments,
		})
	}
	return out
}

// builtinTurn is one replayable turn: its role, the text of a user turn, the
// ordered segments of an assistant turn, and the chat_history row id it came
// from.
type builtinTurn struct {
	role string
	// text is the body of a USER turn. Assistant turns carry segments instead,
	// because their text and tool calls alternate and the order is the point.
	text string
	// segments are an assistant turn's steps, in the order they happened.
	segments []ai.HistorySegment
	// id is the chat_history row id, carried so a compaction can report WHICH
	// stored turn it folded (see builtinSummaryFromCompaction).
	id int64
	// turn is this entry's zero-based position in the replayable list. It maps
	// the engine's boundary (an index into the EXPANDED message list) back to
	// the stored turn the summary actually covers.
	turn int
}

// collectBuiltinTurns filters a session's stored messages down to the turns the
// built-in backend replays.
//
// keptTurns is the number of REPLAYABLE turns seen so far, and it is the list
// index the stored boundary counts against. It is an explicit counter rather
// than len(turns) because the two are not the same number here — and because
// "which list is being counted" is the whole content of this function, so it
// must be readable at the point of use:
//
//   - turns only receives entries the summary has not covered, while keptTurns
//     also counts the turns it did cover. On a session whose stored form
//     contains anything the replay drops, the two diverge — and the boundary
//     belongs to the count, not to len(turns).
//   - the count advances BEFORE the append, so a turn's Turn field is its
//     position in the replayable list, not its position among the kept turns.
//     An off-by-one here either re-summarizes one turn or drops it from the
//     model's context for good.
//
// A turn is replayable when it has text OR completed tool calls. The second
// half is new and matters: an assistant turn that only called tools has no
// text, and skipping it was what left the model with a prose-only record of its
// own work.
func collectBuiltinTurns(messages []model.ChatMessage, beforeMessageID int64, summary builtinSummary, calls map[int64]map[string]ai.HistoryToolCall, cards map[int64]map[string]string) []builtinTurn {
	var turns []builtinTurn
	keptTurns := 0
	for _, m := range messages {
		// Exclude this turn: the user message being answered is already in the
		// prompt, and anything newer is not part of the context yet.
		if beforeMessageID > 0 && m.ID >= beforeMessageID {
			continue
		}
		role := m.Role
		if role != roleUser && role != roleAssistant {
			continue
		}
		text := ""
		var segments []ai.HistorySegment
		if role == roleUser {
			text = strings.TrimSpace(ExtractPlainText(m.Content))
		} else {
			segments = assistantSegments(m.Content, calls[m.ID], cards[m.ID])
		}
		if text == "" && len(segments) == 0 {
			continue
		}

		// The turn's position in the replayable list, counted whether or not the
		// summary covers it. It is what maps an expanded-message boundary back
		// to a stored turn.
		position := keptTurns
		keptTurns++

		// Exclude everything the stored summary already stands for.
		//
		// The boundary is taken by POSITION when the stored summary knows it
		// (see builtinSummary.CoversThroughTurn). The id-based boundary is a
		// snapshot of the table taken at compaction time, and deleting a message
		// or rewinding the session shifts ids — it would then skip turns the
		// engine deliberately kept verbatim, and the model loses them while the
		// summary does not cover them either.
		if summary.CoversThroughTurn > 0 {
			if position < summary.CoversThroughTurn {
				continue
			}
		} else if summary.UpToMessageID > 0 && m.ID <= summary.UpToMessageID {
			continue
		}

		turns = append(turns, builtinTurn{
			role:     role,
			text:     text,
			segments: segments,
			id:       m.ID,
			turn:     position,
		})
	}
	return turns
}

// countReplayableTurns reports how many turns a session still replays when its
// history is cut at anchorID (every row after it removed).
//
// It exists for the boundary check in invalidateBuiltinSummaryAfterCut: a
// summary that claims more turns than remain covers turns that are gone. The
// count uses the same rule as the replay itself, so the two cannot disagree
// about what "a turn" is.
func countReplayableTurns(sessionID string, anchorID int64) int {
	messages, err := store.GetMessagesBySessionIDRaw(sessionID)
	if err != nil || len(messages) == 0 {
		return 0
	}
	// Payload size is irrelevant here: this only counts turns.
	calls, cards := builtinToolCalls(messages, false)
	return len(collectBuiltinTurns(messages, anchorID+1, builtinSummary{}, calls, cards))
}

// builtinToolCalls loads the completed tool calls of every assistant message,
// keyed by message id and ordered as they were requested.
//
// Only rows marked done are included: an unanswered tool_use is rejected by both
// wire protocols, and a cancelled call has no result to replay.
//
// Cards are the exception. A question card is built from a text tag after the
// turn, but persistToolCalls then writes it to chat_tool_calls like any other
// tool_use — under the name "AskUserQuestion", which this backend does not have.
// Replaying that row put a successful call to a nonexistent tool into the
// model's own history, and the model copied it: production had 407 such rows and
// 45 failed calls that the user saw as a red error card before the model
// corrected itself into a tag. Removing the name from the prompt (2026-11-30)
// did not help, because the example lives in the data, not the prompt.
//
// So a card is replayed as TEXT — never as a tool call, because this backend
// has no such tool — but in the exact shape the system prompt tells the model
// to write: a <clawbench-ask-question> block with Markdown inside. Rendering it
// as prose instead ("I asked the user via question card: …") handed the model a
// second, conflicting example of what a card looks like, and it imitated that
// one. The stored fields are complete (header, question, options, descriptions,
// multi-select), so the block can be rebuilt exactly.
//
// capPayloads is the unknown-window fallback: the caller is already cutting
// whole turns to a token budget, and a single 200k-rune file read would defeat
// that budget on its own. With a known window the engine compacts instead, and
// the full payload is replayed (see buildBuiltinHistory).
func builtinToolCalls(messages []model.ChatMessage, capPayloads bool) (map[int64]map[string]ai.HistoryToolCall, map[int64]map[string]string) {
	ids := make([]int64, 0, len(messages))
	for _, m := range messages {
		if m.Role == roleAssistant {
			ids = append(ids, m.ID)
		}
	}
	records, err := GetToolCallsByMessageIDs(ids)
	if err != nil || len(records) == 0 {
		return nil, nil
	}
	// Child tool calls are stored in the same table (it has no parent column),
	// so the message content blocks are the only place that says which calls
	// belong to a sub-agent. Replaying them as the parent's own would put the
	// child's reads back into the parent's context — exactly what delegation is
	// meant to avoid.
	childCalls := childToolCallIDs(messages)
	out := make(map[int64]map[string]ai.HistoryToolCall, len(records))
	cards := make(map[int64]map[string]string)
	for _, r := range records {
		if !r.Done || strings.TrimSpace(r.Name) == "" {
			continue
		}
		if childCalls[r.ToolID] {
			continue
		}
		if isCardToolName(r.Name) {
			if note := cardAsText(r.Input); note != "" {
				if cards[r.MessageID] == nil {
					cards[r.MessageID] = make(map[string]string)
				}
				cards[r.MessageID][r.ToolID] = note
			}
			continue
		}
		if out[r.MessageID] == nil {
			out[r.MessageID] = make(map[string]ai.HistoryToolCall)
		}
		// Keyed by call id, not by position: the segments are cut from the
		// stored blocks, so the block's own id is what places a call.
		call := ai.HistoryToolCall{
			ID:      r.ToolID,
			Name:    r.Name,
			Input:   string(r.Input),
			Output:  r.Output,
			IsError: strings.EqualFold(r.Status, "error"),
		}
		if capPayloads {
			call.Input = textutil.TruncateRunes(call.Input, builtinToolInputMaxRunes, "...(truncated)")
			// A task call's output is the child's report — the deliverable,
			// not a file body — so it keeps the larger cap.
			call.Output = textutil.TruncateRunes(call.Output, builtinOutputCap(call.Name), "...(truncated)")
		}
		out[r.MessageID][r.ToolID] = call
	}
	return out, cards
}

// assistantSegments cuts a stored assistant turn into the steps it really was:
// text, then the calls it introduced, then the text after their results, and so
// on.
//
// The order comes from the content blocks, which is the only place that records
// it; the tool-call table is a flat list with no position. Replaying the flat
// form (all text, then all calls) is what taught the model to narrate a whole
// turn before acting.
//
// Sub-agent blocks are skipped: the child's voice is not the parent's, and its
// report already rides the task result.
func assistantSegments(content string, calls map[string]ai.HistoryToolCall, cards map[string]string) []ai.HistorySegment {
	blocks, ok := parseContentBlocks(content)
	if !ok {
		// Legacy row: plain text, no blocks, no order to preserve.
		if text := strings.TrimSpace(ExtractPlainText(content)); text != "" {
			return []ai.HistorySegment{{Text: text}}
		}
		return nil
	}

	var segments []ai.HistorySegment
	var cur ai.HistorySegment
	var texts []string
	flush := func() {
		if len(texts) > 0 {
			cur.Text = strings.Join(texts, "\n\n")
			texts = nil
		}
		if cur.Text != "" || len(cur.Tools) > 0 {
			segments = append(segments, cur)
		}
		cur = ai.HistorySegment{}
	}

	// addText appends a text run, starting a new segment when a call already
	// sits in the current one: both wire protocols require an assistant
	// message's text to precede its calls, so text after a call begins the
	// next step.
	addText := func(t string) {
		if len(cur.Tools) > 0 {
			flush()
		}
		texts = append(texts, t)
	}

	for _, b := range blocks {
		if b.ParentToolCallID != "" {
			continue
		}
		switch b.Type {
		case contentKeyText:
			if t := strings.TrimSpace(b.Text); t != "" {
				addText(t)
			}
		case eventTypeToolUse:
			if note, isCard := cards[b.ID]; isCard {
				// A card is not a callable tool here (see builtinToolCalls); it
				// replays as the question, at the point it was asked.
				if note != "" {
					addText(note)
				}
				continue
			}
			call, found := calls[b.ID]
			if !found {
				// Unanswered or filtered (sub-agent, cancelled): dropping it
				// keeps the call/result pairing valid.
				continue
			}
			cur.Tools = append(cur.Tools, call)
		}
	}
	flush()
	return segments
}

// isCardToolName reports whether a stored "tool call" is really an interactive
// card this backend renders from text. The in-process agent has no such tools,
// so replaying one teaches it to call something that cannot exist.
func isCardToolName(name string) bool {
	return strings.EqualFold(name, "AskUserQuestion") || strings.EqualFold(name, "PermissionApproval")
}

// cardAsText renders a stored question card as the <clawbench-ask-question>
// block the model is told to emit.
//
// PermissionApproval carries another tool's request rather than a question, so
// it degrades to nothing: the surrounding prose already says what was approved.
//
// A card whose stored fields do not describe a question (no options at all)
// cannot be expressed as a tag — the parser only accepts a payload that carries
// a list — so it falls back to a plain line rather than emitting a block the
// model could never legally produce.
func cardAsText(input []byte) string {
	var payload map[string]any
	if err := json.Unmarshal(input, &payload); err != nil {
		return ""
	}
	items := askquestion.NormalizeInput(payload)
	if len(items) == 0 {
		return ""
	}
	renderable := true
	for _, it := range items {
		if len(it.Options) == 0 {
			renderable = false
			break
		}
	}
	if renderable {
		return askquestion.Markdown(items)
	}
	lines := make([]string, 0, len(items))
	for _, it := range items {
		text := strings.TrimSpace(it.Question)
		if h := strings.TrimSpace(it.Header); h != "" {
			if text == "" || text == h {
				text = h
			} else {
				text = h + ": " + text
			}
		}
		if text != "" {
			lines = append(lines, text)
		}
	}
	return strings.Join(lines, "\n")
}

// childToolCallIDs collects the ids of tool calls that belong to a sub-agent,
// read from the message content blocks. The tool-call table has no parent
// column, so this is the authoritative link.
func childToolCallIDs(messages []model.ChatMessage) map[string]bool {
	out := make(map[string]bool)
	for _, m := range messages {
		if m.Role != roleAssistant {
			continue
		}
		blocks, ok := parseContentBlocks(m.Content)
		if !ok {
			continue
		}
		for _, b := range blocks {
			if b.Type == eventTypeToolUse && b.ID != "" && b.ParentToolCallID != "" {
				out[b.ID] = true
			}
		}
	}
	return out
}

// parseContentBlocks decodes the {"blocks":[...]} shape. It reports false for
// anything else, so callers can fall back to the legacy text extractor.
func parseContentBlocks(content string) ([]model.ContentBlock, bool) {
	if content == "" {
		return nil, false
	}
	var wrapper struct {
		Blocks []model.ContentBlock `json:"blocks"`
	}
	if err := json.Unmarshal([]byte(content), &wrapper); err != nil {
		return nil, false
	}
	if wrapper.Blocks == nil {
		return nil, false
	}
	return wrapper.Blocks, true
}

// Per-call caps. They keep one large file read or one large write from eating
// the whole history budget; the model needs to know WHAT happened, not the full
// body of a file it already worked on.
const (
	builtinToolInputMaxRunes  = 1000
	builtinToolOutputMaxRunes = 2000
	// builtinTaskToolName is agentcore's delegation tool. Its output is the
	// sub-agent's report — the deliverable, not a file body — so it gets its
	// own cap below.
	builtinTaskToolName = "task"
)

// builtinOutputCap picks the output cap for one replayed call.
func builtinOutputCap(name string) int {
	if strings.EqualFold(name, builtinTaskToolName) {
		return agentcore.MaxSubagentReportRunes
	}
	return builtinToolOutputMaxRunes
}

// builtinHistoryStart returns the index of the first turn that fits the budget.
//
// It walks backwards accumulating TOKENS until the budget is spent: the kept
// tail is what the next reply depends on. A single oversized message is
// truncated rather than dropped when it would otherwise leave nothing — it is
// the turn the user is most likely asking about.
//
// budgetTokens <= 0 means unlimited. That is the normal case when the model's
// window is known: the engine compacts, and a second silent cut here would drop
// turns the summary never mentioned.
func builtinHistoryStart(turns []builtinTurn, budgetTokens int) int {
	if budgetTokens <= 0 {
		return 0
	}
	budget := budgetTokens
	start := len(turns)
	for i := len(turns) - 1; i >= 0; i-- {
		n := builtinTurnTokens(turns[i])
		if n > budget {
			if start == len(turns) {
				truncateTurnText(&turns[i], budget)
				start = i
			}
			break
		}
		budget -= n
		start = i
	}
	return start
}

// truncateTurnText shrinks one turn in place so its narration fits budgetTokens.
//
// It is the last resort for a single turn larger than the whole budget: the
// turn is kept (it is the one the user is most likely asking about) and its
// text is cut instead. Assistant turns carry their text per segment, so a
// single top-level truncation would be a no-op there — the steps are walked in
// order and the tail that no longer fits is emptied.
//
// Tool calls are left alone on purpose: they are the evidence the model must
// not invent, and dropping them would bring back the prose-only transcript this
// whole file exists to avoid.
func truncateTurnText(t *builtinTurn, budgetTokens int) {
	if budgetTokens <= 0 {
		return
	}
	if t.role != roleAssistant {
		t.text = textutil.TruncateRunes(t.text, budgetTokens, "...(truncated)")
		return
	}
	remaining := budgetTokens
	for i := range t.segments {
		t.segments[i].Text = textutil.TruncateRunes(t.segments[i].Text, remaining, "...(truncated)")
		remaining -= compaction.EstimateTokens(t.segments[i].Text)
		if remaining <= 0 {
			for j := i + 1; j < len(t.segments); j++ {
				t.segments[j].Text = ""
			}
			return
		}
	}
}

// builtinTurnTokens estimates one turn's size, tool evidence included.
//
// The estimate covers the payload only. Each replayed assistant/tool message
// also costs a small fixed overhead on the wire (see compaction.MessageTokens),
// and one turn now expands into several of them, so this undercounts a
// many-step turn slightly. Undercounting here is the safe direction: this
// budget is a last-resort cap, and the engine's own compaction is what bounds
// a known window.
func builtinTurnTokens(t builtinTurn) int {
	n := compaction.EstimateTokens(t.text)
	for _, seg := range t.segments {
		n += compaction.EstimateTokens(seg.Text)
		for _, c := range seg.Tools {
			n += compaction.EstimateTokens(c.Name) + compaction.EstimateTokens(c.Input) + compaction.EstimateTokens(c.Output)
		}
	}
	return n
}

// builtinSummaryFromCompaction turns a compaction event into the boundary to
// persist alongside its summary.
//
// The boundary is what the ENGINE folded, not "everything finalized so far".
// The engine deliberately keeps the most recent turns verbatim, and those are
// already-persisted rows with ids — the old "newest id" boundary marked them
// covered while the summary said nothing about them, so the next turn silently
// dropped the turns the model had just been told to keep in mind.
//
// Two boundaries are stored because they fail differently. The position
// (CoversThroughTurn) is measured on the replayed turn list and therefore
// survives a deleted message or a rewind; the id is the older form and is kept
// so a summary written by an older build still resolves. When the event names
// nothing usable, NO boundary is written at all: the next turn replays the
// history and compacts again — one redundant summary call, never lost content.
func builtinSummaryFromCompaction(event ai.StreamEvent, history []ai.HistoryMessage) builtinSummary {
	s := builtinSummary{Text: event.Summary}

	// Prefer the stored id: one assistant turn with tool calls expands into two
	// replayed messages, so the engine's index no longer lines up with this
	// list (it can legitimately be past the end). The id is duplicated on both
	// messages, which makes it the stable handle — and the Turn field then says
	// which STORED turn it was.
	if id := event.CompactedThroughMessageID; id > 0 {
		for i := range history {
			if history[i].ID != id {
				continue
			}
			s.CoversThroughTurn = history[i].Turn + 1
			s.UpToMessageID = id
			return s
		}
		// The engine named an id this caller cannot explain. Mapping the index
		// instead would be a guess, and a wrong guess silently drops stored
		// turns, so write nothing and replay everything next turn.
		return s
	}

	// No id: the boundary landed on a synthetic entry (the fork-context header)
	// or the caller keeps no ids at all. The index is then the only handle.
	last := event.CompactedThroughHistory
	if last < 0 || last >= len(history) {
		return s
	}
	s.CoversThroughTurn = history[last].Turn + 1
	// The turn's own id is the same fact. An entry without one (the fork
	// context header) leaves the id unset, which is harmless: the position is
	// what the next turn uses.
	s.UpToMessageID = history[last].ID
	return s
}

// lastCoveredMessageID returns the highest chat_history id at or below
// beforeMessageID, i.e. the boundary a summary written now would cover.
//
// The engine's summary replaces the messages it was given, but it does not know
// their database ids (it only sees the conversation). This is how the caller
// turns "I compacted the first N messages" into a durable boundary.
func lastCoveredMessageID(sessionID string, beforeMessageID int64) int64 {
	if sessionID == "" || !store.ReadDBReady() {
		return 0
	}
	query := "SELECT COALESCE(MAX(id), 0) FROM chat_history WHERE session_id = ? AND streaming = 0"
	args := []any{sessionID}
	if beforeMessageID > 0 {
		query += " AND id < ?"
		args = append(args, beforeMessageID)
	}
	var id int64
	if err := store.ReadDB().QueryRow(query, args...).Scan(&id); err != nil {
		return 0
	}
	return id
}

// builtinHistoryFallbackTokens bounds the replayed history when the model's
// context window is unknown.
//
// It is a TOKEN budget, not a rune count: 40k runes used to mean ~20k tokens of
// Chinese and ~10k of English, so the same constant gave the model wildly
// different amounts of history depending on the language. 40k tokens is roughly
// twice the old Chinese capacity and still comfortably inside a 64k+ window.
//
// It is only a safety net. When the window IS known the engine compacts, and
// the caller passes 0 (unlimited) rather than cutting turns the summary never
// mentioned.
const builtinHistoryFallbackTokens = 40000

// builtinHistoryEnabled reports whether the backend needs a replayed history.
//
// Kept as a function (rather than inlined at the call site) so the rule lives
// next to buildBuiltinHistory and a future self-hosted backend only has to be
// added here.
func builtinHistoryEnabled(backendName string) bool {
	return isBuiltinBackend(backendName)
}

// builtinRecoveryPointerText is the line telling the model where the folded
// turns still live.
//
// It is written for the MODEL, in English, and never shown to a user: it rides
// the prompt, which is transient (the persisted user row is Message).
//
// The wording pins three things on purpose:
//   - the original is an ARCHIVE, the summary is the current state — otherwise
//     a model reads old text back and overrules a decision made after it;
//   - the coverage is "through message_id=<id>", i.e. exactly what the summary
//     stands for, not the whole session;
//   - do not read the export whole: it can be hundreds of KB, and pulling it
//     back in refills the window and triggers another compaction (which would
//     write this same pointer again).
const builtinRecoveryPointerText = "[This conversation was compacted: the messages through message_id=%d are represented by the summary above instead of being replayed. They are not deleted — the full transcript is still stored as session_id=%s. If the summary dropped an exact detail you need (a path, a command, a line of output), call export_session with that session_id and grep the file it writes; do not read the whole file back, and treat the summary as the current state.]"

// builtinRecoveryPointer returns the line to prepend to this turn's prompt when
// an earlier compaction folded turns away, or "" when there is nothing to point
// at.
//
// A compaction summary is lossy: it says "the parser was rewritten" where the
// original said which function. The folded turns themselves are NOT gone —
// chat_history and chat_tool_calls still hold every message and every tool
// input/output; only the replay skips them. export_session writes that
// transcript to a text file whose message headers carry the same message_id a
// search returns, so the model can grep straight back to a folded turn.
//
// The model does not know the session id, nor how far the summary reaches, so
// code tells it. Four conditions, each of which would turn the pointer into a
// misleading one:
//   - no summary, or a summary without a boundary: nothing was folded;
//   - the agent cannot obtain export_session (its MCP policy unpicked the
//     built-in server, or the tool switch turned the tool off): a pointer at a
//     tool that is not declared makes the model loop on failed calls;
//   - the session id is empty: nothing to name;
//   - the /compact turn itself: no model round runs there (see the call site).
//
// Sub-agents never see this line for free: they do not go through
// BuildChatRequest (agentcore builds their prompt from the parent's Spec) and
// the database has no record of them — pointing at a session id from inside a
// sub-agent would export the PARENT conversation and pass it off as its own.
func builtinRecoveryPointer(sessionID string, prior builtinSummary, agentID string) string {
	if sessionID == "" || prior.Text == "" || prior.UpToMessageID <= 0 {
		return ""
	}
	if !exportSessionAvailable(agentID) {
		return ""
	}
	return fmt.Sprintf(builtinRecoveryPointerText, prior.UpToMessageID, sessionID)
}

// exportSessionAvailable reports whether this agent can actually call
// export_session right now.
//
// Both gates matter, because the tool is attached in two steps: the agent's MCP
// policy decides whether the built-in (clawbench) server is mounted at all
// (builtin/backend.go attachMCP → model.ResolveMCPServers), and the tool-level
// switch decides whether the server registers export_session (mcpserver.Run →
// registerAll). Either one off and the tool does not exist for this model.
//
// Any failure to read the switches counts as "not available": the MCP server
// refuses to start on a broken switch file, so there would be no such tool.
func exportSessionAvailable(agentID string) bool {
	agent := model.GetAgent(agentID)
	if agent == nil || !model.BackendSupportsMCP(agent.Backend) {
		return false
	}
	if !model.ServerPicked(agent.MCPServers, model.BuiltinMCPServerName) {
		return false
	}
	enabled, err := mcpserver.EnabledSnapshot(model.DataDir)
	if err != nil {
		return false
	}
	return enabled["export_session"]
}

// compile-time reference so an unused-import failure cannot hide a future
// removal of the model dependency this file's budget logic relies on.
var _ = model.Agent{}
