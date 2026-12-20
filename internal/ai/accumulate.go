// Package ai implements AI backend abstractions for streaming chat with various CLI tools.
package ai

import (
	"encoding/json"
	"strings"

	"clawbench/internal/model"
)

// AccumulateBlock processes a single StreamEvent and updates the blocks slice.
// Both text and thinking events are coalesced into the most recent block of
// the same type; tool_use events are deduplicated by ID.
//
// It returns the identity of a thinking block so the caller can put it on the
// outbound event: thinkID is the block's stable think_id, or empty for any
// other event. The executor forwards the event to WS clients after
// accumulating, so a client learns a block's identity the moment it appears
// rather than having to infer it later from a DB snapshot.
//
// The return value may be ignored (most call sites do); only the streaming
// executor needs it.
//
// When AI models (e.g. GLM-5.1) interleave thinking_delta and text_delta events,
// the last block may not be the same type as the incoming event. Instead of only
// checking the last block, we search backward for the most recent block of the
// same type and merge into it. However, tool_use blocks act as natural boundaries —
// text/thinking after a tool_use should not be merged with text/thinking before it.
// This prevents a single thinking or text block from being fragmented into many
// tiny blocks when events alternate, while preserving the semantic separation
// around tool calls.
//
// Sub-agent attribution (ParentToolCallID) narrows the search: an event may only
// coalesce into a block of its own parent, and only its own parent's tool_use is
// a boundary. Other parents' blocks are stepped over — concurrent sub-agents
// interleave on the wire, so they are interleaving noise, not separators.
//
//nolint:gocognit,gocyclo // complex stream parsing logic
func AccumulateBlock(blocks *[]model.ContentBlock, event StreamEvent) (thinkID string) {
	// findLastBlockOfType searches backward for the most recent block of the
	// given type, stopping at tool_use boundaries (natural separators).
	//
	// Blocks belonging to a DIFFERENT parent (another sub-agent, or top-level)
	// are skipped, not treated as a boundary. Concurrent sub-agents interleave
	// their deltas on the wire, so agent A's next delta is usually separated
	// from A's previous block by several of agent B's blocks. Treating the
	// first foreign block as a boundary fragmented one continuous thought into
	// one block per interleaved run (measured: a single agent's reasoning split
	// into thousands of 3-70 char fragments). Skipping them lets A's deltas
	// coalesce into A's own most recent block, which is what the sender meant;
	// a tool_use of A's OWN parent still separates (semantic boundary).
	findLastBlockOfType := func(typ, parent string) (int, bool) {
		for i := len(*blocks) - 1; i >= 0; i-- {
			if (*blocks)[i].ParentToolCallID != parent {
				continue
			}
			if (*blocks)[i].Type == typ {
				return i, true
			}
			// tool_use blocks are natural boundaries — don't merge across them
			if (*blocks)[i].Type == "tool_use" {
				return -1, false
			}
		}
		return -1, false
	}

	switch event.Type {
	case "content":
		parent := event.ParentToolCallID
		// Empty deltas carry no content and must not open a block. Unlike the
		// thinking branch below, this one had no such guard: a stray empty
		// content delta arriving right after a tool_use (where there is no text
		// block to merge into) appended `{type:"text", text:""}`. Text carries
		// `json:"text,omitempty"`, so that block persisted with NO `text` key at
		// all — and the frontend's StaticBlockCache.makeKey does `text.length`
		// on it, throwing a TypeError that blanked the entire message bubble.
		// Merging into an existing block would also be a no-op, so skipping is
		// strictly better.
		if event.Content == "" {
			return ""
		}
		// Coalesce incremental content deltas into the most recent text block.
		if idx, found := findLastBlockOfType("text", parent); found {
			(*blocks)[idx].Text += event.Content
			// Late member attribution, same rule as the tool_use branch below: a
			// member's text can open its block on a frame that lost the member
			// name (resumed session replay) and only a LATER delta of the same
			// block carries it. Without this the block kept the empty attribution
			// it was born with, so the frontend could not fold it into the
			// member's group and rendered it flat in the lead's timeline.
			fillMemberAttribution(&(*blocks)[idx], event.MemberName, event.MemberColor)
		} else {
			*blocks = append(*blocks, model.ContentBlock{
				Type:             "text",
				Text:             event.Content,
				ParentToolCallID: parent,
				MemberName:       event.MemberName,
				MemberColor:      event.MemberColor,
			})
		}
	case "thinking":
		parent := event.ParentToolCallID
		// Empty deltas carry no content and must not open a block. The WS
		// coalescer filters them, but it only gates the outbound frame — the
		// accumulator is fed the RAW event (session_executor.handleNonTerminalEvent),
		// so without this guard a stray empty delta appended
		// `{type:"thinking", text:""}` with no think_id and no done, which
		// rendered as an empty spinner and got a think_id + a text-less marker
		// at Finalize (a lazy-load that 404s). Merging into an existing block is
		// also a no-op for an empty delta, so skipping is strictly better.
		if event.Content == "" {
			// Explicit "" rather than a bare return: the function has a named
			// result, so a naked return here would trip nakedret.
			return ""
		}
		// Coalesce incremental thinking deltas into the most recent thinking block.
		if idx, found := findLastBlockOfType("thinking", parent); found {
			// Same block: report its identity so the caller stamps every delta
			// of this block with it.
			(*blocks)[idx].Text += event.Content
			// Late member attribution, same rule as the tool_use branch below.
			fillMemberAttribution(&(*blocks)[idx], event.MemberName, event.MemberColor)
			return (*blocks)[idx].ThinkID
		}
		// Nothing to merge into, so this delta would OPEN a block — and a
		// whitespace-only delta is not a thought.
		//
		// Models emit lone space tokens between reasoning runs (measured in
		// opencode's own store: 9944 single-space reasoning fragments). When a
		// tool_use lands between two of them it closes the block, so the space
		// alone became the ENTIRE content of a brand-new block: an expandable
		// "深度思考" chip holding nothing (545 such rows across 58 messages in
		// one real database). Only OPENING is refused — appending stays allowed,
		// because there the space sits between two words and dropping it would
		// glue them together.
		if strings.TrimSpace(event.Content) == "" {
			return ""
		}
		// A new block. Mint its identity HERE, at the moment it opens, so the
		// event that opens it can carry the id and the client never has to
		// infer it. Assigning at flush time (the old behavior) meant the id
		// only reached the client via a DB snapshot, which it had to match back
		// to a live block by position — and mispaired whenever the two sides
		// disagreed on ordering.
		id := model.GenerateThinkingID()
		*blocks = append(*blocks, model.ContentBlock{
			Type:             "thinking",
			Text:             event.Content,
			ThinkID:          id,
			ParentToolCallID: parent,
			MemberName:       event.MemberName,
			MemberColor:      event.MemberColor,
		})
		return id
	case "thinking_done":
		// Mark the most recent thinking block OF THIS PARENT as done — the
		// thinking content is complete. Without this, the frontend spinner stays
		// until the entire response finishes.
		//
		// The parent filter is required, not cosmetic: with concurrent
		// sub-agents interleaving on the wire, an unfiltered "mark the last
		// thinking block" let agent B's completion mark agent A's block, while
		// B's own block stayed done=false — which the frontend renders as a
		// perpetual spinner with no content once the DB marker is adopted.
		// Other parents' blocks are stepped over (interleaving noise).
		parent := event.ParentToolCallID
		for i := len(*blocks) - 1; i >= 0; i-- {
			if (*blocks)[i].ParentToolCallID != parent {
				continue
			}
			if (*blocks)[i].Type == "thinking" {
				(*blocks)[i].Done = true
				break
			}
		}
	case "card":
		// A platform-planted card block (the dialog ask card an ACP form
		// elicitation becomes). It is a complete block on its own — no
		// coalescing — and a repeat of the same id replaces it rather than
		// appending a second copy.
		if event.Card == nil {
			return ""
		}
		card := *event.Card
		if card.Done == false {
			card.Done = true
		}
		for i := len(*blocks) - 1; i >= 0; i-- {
			if (*blocks)[i].Type == "card" && (*blocks)[i].ID == card.ID {
				(*blocks)[i] = card
				return ""
			}
		}
		*blocks = append(*blocks, card)
	case "tool_use":
		if event.Tool != nil {
			// A tool call ends the current reasoning. The agent went
			// thinking → tool, so the block that was open when it decided to
			// call the tool is COMPLETE even though no text chunk follows it.
			//
			// Without this, only a text chunk (or a think-tool completion)
			// closed a thinking block, so every "reason, then act" round left
			// its block done=false: the frontend renders that as a perpetual
			// "输出中" spinner with an empty body (`isThinkingStreaming` =
			// !done && message.streaming), and the rate-limited flush persists
			// it as `in_progress:true`, which the reload then adopts as a
			// still-streaming block. Measured on one real team turn: 105 of
			// 1098 thinking blocks stuck open, EVERY one of them immediately
			// followed by a tool_use of the same parent.
			closeOpenThinking(blocks, event.Tool.ParentToolCallID)

			// Parse tool input JSON into map
			var input map[string]any
			if event.Tool.Input != "" {
				_ = json.Unmarshal([]byte(event.Tool.Input), &input)
			}
			// Find existing block by tool ID and update, or append new
			found := false
			for i := len(*blocks) - 1; i >= 0; i-- {
				if (*blocks)[i].Type != "tool_use" || (*blocks)[i].ID != event.Tool.ID {
					continue
				}
				// Merge input: preserve existing fields that the update doesn't provide.
				// ACP tool_call_update may carry only content-based description (overwriting
				// the command from the initial tool_call's rawInput), so we merge instead
				// of replace to keep both command and description.
				if len(input) > 0 {
					if (*blocks)[i].Input != nil {
						merged := make(map[string]any)
						for k, v := range (*blocks)[i].Input {
							merged[k] = v
						}
						for k, v := range input {
							merged[k] = v
						}
						(*blocks)[i].Input = merged
					} else {
						(*blocks)[i].Input = input
					}
				}
				// Update name if provided (ACP agents may send name in updates)
				if event.Tool.Name != "" {
					(*blocks)[i].Name = event.Tool.Name
				}
				// Agent Team attribution: the member name arrives on LATER frames
				// of the same tool call (the opening frame carries only the
				// subagent TYPE). Without this, a spawn card keeps the empty
				// attribution it was created with and the frontend falls back to
				// displaying "general-purpose" instead of the member's name.
				// Only fill an empty value — a block's member never changes.
				fillMemberAttribution(&(*blocks)[i], event.MemberName, event.MemberColor)
				// Same late-arrival rule for the PARENT LINK, and for the same
				// reason: a sub-agent's / team member's first frame can reach us
				// before the join that resolves which Agent call spawned it.
				//
				// Team members: their frames carry only a member NAME, and the
				// name → spawn-call mapping is recorded when the Agent spawn
				// frame is processed — which is later than the member's own
				// first tool frame in practice. Without this the block kept the
				// empty link it was born with, so the frontend could not put it
				// under its Agent card and fell back to a NAME-keyed group.
				// Measured on one real message: 1010 member tool blocks with a
				// member name and no parent, i.e. every tool of every member.
				// Ordinary sub-agents (OpenCode v2 child sessions) resolve their
				// link from a session/title join that is likewise learned later.
				//
				// Only fill an EMPTY value: a block's parent never changes once
				// known, and overwriting would let a later frame that lost its
				// attribution pull a correctly-grouped block back to top level.
				if (*blocks)[i].ParentToolCallID == "" && event.Tool.ParentToolCallID != "" {
					(*blocks)[i].ParentToolCallID = event.Tool.ParentToolCallID
				}
				(*blocks)[i].Done = event.Tool.Done
				// Assigned, never only set: a queued call's card is cleared by
				// the frame that starts it, and that frame carries Queued=false.
				(*blocks)[i].Queued = event.Tool.Queued
				if event.Tool.DurationMs > 0 {
					(*blocks)[i].DurationMs = event.Tool.DurationMs
				}
				if event.Tool.Output != "" {
					(*blocks)[i].Output = event.Tool.Output
				}
				if event.Tool.Status != "" {
					(*blocks)[i].Status = event.Tool.Status
				}
				if event.Tool.NotFoundThisRun {
					(*blocks)[i].NotFoundThisRun = true
				}
				found = true
				upsertToolCallMeta(&(*blocks)[i])
				break
			}
			if !found {
				if input == nil {
					input = make(map[string]any)
				}
				*blocks = append(*blocks, model.ContentBlock{
					Type:             "tool_use",
					Name:             event.Tool.Name,
					ID:               event.Tool.ID,
					Input:            input,
					Done:             event.Tool.Done,
					Queued:           event.Tool.Queued,
					Output:           event.Tool.Output,
					Status:           event.Tool.Status,
					NotFoundThisRun:  event.Tool.NotFoundThisRun,
					DurationMs:       event.Tool.DurationMs,
					ParentToolCallID: event.Tool.ParentToolCallID,
					MemberName:       event.MemberName,
					MemberColor:      event.MemberColor,
				})
				upsertToolCallMeta(&(*blocks)[len(*blocks)-1])
			}
		}
	case "tool_result":
		// tool_result events update the Output/Status of an existing tool_use block
		// and mark it as Done. This handles backends (ACP, Kimi, Claude/Codebuddy
		// stream_event) that send tool results as a separate event after the tool_use.
		if event.Tool != nil {
			// Parse tool input JSON into map (same as tool_use branch)
			var input map[string]any
			if event.Tool.Input != "" {
				_ = json.Unmarshal([]byte(event.Tool.Input), &input)
			}
			for i := len(*blocks) - 1; i >= 0; i-- {
				if (*blocks)[i].Type == "tool_use" && (*blocks)[i].ID == event.Tool.ID {
					// Update input if provided (ACP tool_call_update completed events
					// may carry rawInput that was missing from earlier tool_use events)
					if len(input) > 0 {
						(*blocks)[i].Input = input
					}
					// Update name if provided (ACP agents may send name in updates)
					if event.Tool.Name != "" {
						(*blocks)[i].Name = event.Tool.Name
					}
					// Same late-attribution rule as the tool_use branch: a member's
					// tool call can complete before any frame repeats its name.
					fillMemberAttribution(&(*blocks)[i], event.MemberName, event.MemberColor)
					// Same late-arrival rule as the tool_use branch: a tool can
					// RESULT before the frame that resolves its parent link, in
					// which case filling only at creation left the block parentless
					// forever. Filled here too so a finished call is grouped like
					// a running one instead of drifting to the top level.
					if (*blocks)[i].ParentToolCallID == "" && event.Tool.ParentToolCallID != "" {
						(*blocks)[i].ParentToolCallID = event.Tool.ParentToolCallID
					}
					(*blocks)[i].Output = event.Tool.Output
					(*blocks)[i].Status = event.Tool.Status
					(*blocks)[i].Done = true
					(*blocks)[i].Queued = false
					if event.Tool.DurationMs > 0 {
						(*blocks)[i].DurationMs = event.Tool.DurationMs
					}
					upsertToolCallMeta(&(*blocks)[i])
					break
				}
			}
		}
	case "warning":
		*blocks = append(*blocks, model.ContentBlock{
			Type:        "warning",
			Text:        event.Content,
			Reason:      event.Reason,
			ErrorCode:   event.ErrorCode,
			HTTPStatus:  event.HTTPStatus,
			ErrorSource: event.ErrorSource,
			ErrorDetail: event.ErrorDetail,
			LoginCmd:    event.LoginCmd,
			LoginHint:   event.LoginHint,
			Backend:     event.Backend,
			LoginQR:     event.LoginQR,
		})
	case "error":
		*blocks = append(*blocks, model.ContentBlock{
			Type:        "warning",
			Text:        event.Error,
			Reason:      event.Reason,
			ErrorCode:   event.ErrorCode,
			HTTPStatus:  event.HTTPStatus,
			ErrorSource: event.ErrorSource,
			ErrorDetail: event.ErrorDetail,
			LoginCmd:    event.LoginCmd,
			LoginHint:   event.LoginHint,
			Backend:     event.Backend,
			LoginQR:     event.LoginQR,
		})
	}
	return ""
}

// fillMemberAttribution adopts a late-arriving Agent Team attribution onto an
// existing block. Empty fields are filled; a known value is never overwritten
// (a block's member never changes, and frames for different members interleave).
func fillMemberAttribution(b *model.ContentBlock, member, color string) {
	if b == nil {
		return
	}
	if b.MemberName == "" && member != "" {
		b.MemberName = member
	}
	if b.MemberColor == "" && color != "" {
		b.MemberColor = color
	}
}

// closeOpenThinking marks every still-open thinking block of `parent` as done
// and reports how many it closed.
//
// ALL of them, not just the newest: at the moment a tool call arrives the agent
// has demonstrably moved on, so any block of this parent that is still open is
// complete. Closing only the newest would leave earlier ones stuck — exactly
// the state a turn already accumulated before this rule existed (105 open
// blocks in one real team turn), and nothing else would ever revisit them until
// Finalize.
func closeOpenThinking(blocks *[]model.ContentBlock, parent string) int {
	closed := 0
	for i := len(*blocks) - 1; i >= 0; i-- {
		b := &(*blocks)[i]
		if b.ParentToolCallID != parent || b.Type != "thinking" || b.Done {
			continue
		}
		b.Done = true
		closed++
	}
	return closed
}

// HasOpenThinking reports whether the newest thinking block of `parent` is
// still open (i.e. closeOpenThinking would close one). Read-only so a caller
// can decide whether to announce the transition without mutating the blocks.
func HasOpenThinking(blocks []model.ContentBlock, parent string) bool {
	for i := len(blocks) - 1; i >= 0; i-- {
		if blocks[i].ParentToolCallID != parent {
			continue
		}
		switch blocks[i].Type {
		case "thinking":
			return !blocks[i].Done
		case "tool_use":
			return false
		}
	}
	return false
}

// MarkAllThinkingDone flags every thinking block as complete. Call it on a
// terminal path (turn end / finalize): once the turn is over no thinking block
// can still be running, so a lingering done=false is stale by definition.
//
// This exists because thinking_done is not guaranteed per block. It is emitted
// on the transitions the ACP layer observes (a following content chunk, a tool
// call, a completed think-tool), so a turn that ENDS on reasoning — or a
// sub-agent whose completion signal was never routed — leaves its last block
// done=false. The frontend renders such a block as a spinner forever, and
// Finalize persists the same flag, so a session switch surfaced a headless
// "输出中" block with no content.
func MarkAllThinkingDone(blocks []model.ContentBlock) []model.ContentBlock {
	for i := range blocks {
		if blocks[i].Type == "thinking" {
			blocks[i].Done = true
		}
	}
	return blocks
}

// ToolStatusInterrupted marks a tool call that was still running when the turn
// ended (cancelled by the user, agent crash, steer split). It is neither a
// success nor an agent-reported error: nothing failed, the turn just stopped
// waiting for it. The frontend mirrors this exact string — keep them in step.
const ToolStatusInterrupted = "interrupted"

// CloseUnfinishedTools flags every tool_use block that never received a result
// as done with status ToolStatusInterrupted. Call it on a terminal path, next
// to MarkAllThinkingDone and for the same reason: a turn that is over can never
// deliver the tool_result of a call that was still in flight.
//
// Leaving those blocks open persists done=false into BOTH the content row and
// chat_tool_calls, and the two views then disagree for the rest of the row's
// life — the transcript renders a settled row as done (parseAssistantContent:
// "we cannot know it finished"), while the tool detail drawer reads
// chat_tool_calls and spins forever on a turn that already ended. That is the
// "detail still executing, collapsed shows completed" report.
//
// The status is what keeps the fix honest: the tool did NOT succeed, so nothing
// may paint a green check for it. "interrupted" is a third verdict the list, the
// detail drawer and the share page all render the same way.
//
// No block is exempt. The old PermissionApproval exception (its card read
// "approved" from done, so a cancelled turn had to leave it open) has no object
// left: an ACP permission request is a confirm card in cardreq now and emits no
// tool block at all (see acp_client.go RequestPermission), and the
// PermissionApproval blocks still sitting in old rows are rewritten into card
// blocks by the startup migration (internal/db MigrateInteractiveToolCards).
func CloseUnfinishedTools(blocks []model.ContentBlock) {
	for i := range blocks {
		b := &blocks[i]
		if b.Type != "tool_use" || b.Done {
			continue
		}
		b.Done = true
		if b.Status == "" {
			b.Status = ToolStatusInterrupted
		}
	}
}

// MergeConsecutiveThinkingBlocks merges adjacent thinking blocks, including
// across tool_use boundaries. ACP agents interleave AgentThoughtChunk and
// ToolCall events, causing many small thinking fragments separated by
// tool_use blocks. This post-processing step consolidates them into fewer
// blocks: all thinking before the first non-thinking block merges into one,
// all thinking between non-thinking blocks merges, etc.
//
// Call this after streaming completes (before DB serialization) to clean up
// fragmented thinking blocks produced by ACP backends.
func MergeConsecutiveThinkingBlocks(blocks []model.ContentBlock) []model.ContentBlock {
	if len(blocks) <= 1 {
		return blocks
	}
	var result []model.ContentBlock
	var currentThinking *model.ContentBlock

	flushThinking := func() {
		if currentThinking == nil {
			return
		}
		// A whitespace-only block is not a thought: it renders as an expandable
		// 「深度思考」chip with nothing inside. Dropping it here is the terminal
		// gate — models emit lone space tokens between reasoning runs, and any
		// path that reaches finalization with one would otherwise persist it.
		//
		// Cleared unconditionally. Leaving a blank block in place (the old
		// `Text != ""` check) let the NEXT thinking block merge into it, which
		// also crossed the parent boundary the check above just established —
		// a sub-agent's reasoning could be appended to another parent's blank
		// block.
		if strings.TrimSpace(currentThinking.Text) != "" {
			result = append(result, *currentThinking)
		}
		currentThinking = nil
	}

	for _, b := range blocks {
		if b.Type == "thinking" {
			// Do not merge across a sub-agent parent boundary: a top-level
			// thinking block and a sub-agent thinking block (or two different
			// sub-agents) are distinct and must stay separate for grouping.
			if currentThinking != nil && currentThinking.ParentToolCallID != b.ParentToolCallID {
				flushThinking()
			}
			if currentThinking != nil {
				currentThinking.Text += b.Text
				// If any merged block is done, the combined block is done
				if b.Done {
					currentThinking.Done = true
				}
			} else {
				bCopy := b
				currentThinking = &bCopy
			}
		} else {
			flushThinking()
			result = append(result, b)
		}
	}
	flushThinking()
	return result
}

// upsertToolCallMeta extracts summary/displayName/filePath from a tool_use block's
// merged input and populates the slim fields. The DB upsert is done by the caller
// (SessionExecutor) to avoid import cycles.
func upsertToolCallMeta(block *model.ContentBlock) {
	if block.Type != "tool_use" || block.ID == "" {
		return
	}
	meta := ExtractToolCallMetaFromInput(block.Name, block.ID, block.Input)
	block.Summary = meta.Summary
	block.DisplayName = meta.DisplayName
	block.FilePath = meta.FilePath
}
