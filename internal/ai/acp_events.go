package ai

import (
	"context"
	"encoding/json"
	"fmt"
	"log/slog"
	"strings"

	acp "github.com/coder/acp-go-sdk"

	"clawbench/internal/model"
)

// mapACPSessionUpdate converts an ACP SessionUpdate to StreamEvent(s) and
// sends them to the stream channel. Called from ClawBenchACPClient.SessionUpdate,
// which runs on the SDK's internal goroutine.
// If conn is non-nil, mode/config/thinking cache updates are applied to the connection
// so that re-emitted WS events reflect the latest state.
// mapACPSessionUpdate converts ACP SessionUpdate notifications to StreamEvents.
//
// DEADLOCK SAFETY: This function runs on the SDK's processNotifications goroutine
// (via ClawBenchACPClient.SessionUpdate). Methods called on conn MUST NOT acquire
// conn.mu, because RPCs like NewSession/ResumeSession hold conn.mu while waiting
// for queued notifications to be processed (SDK waitNotificationsUpTo).
// Only lock-free operations are safe: reading immutable fields (AgentID, BackendID),
// atomic operations (SetToolInFlight, TouchSessionUpdate), or dedicated locks
// (metaMu, ClawBenchACPClient.mu).
func mapACPSessionUpdate(update acp.SessionUpdate, ch chan<- StreamEvent, ctx context.Context, conn *ACPConn, deb *toolCallDebouncer) { //nolint:revive // ctx position follows the ACP SDK convention
	mapACPSessionUpdateTo(update, ch, func(ev StreamEvent) { emitStreamEvent(ch, "acp", ev) }, ctx, conn, deb)
}

// mapACPSessionUpdateTo is mapACPSessionUpdate with an explicit destination.
//
// The live path passes the session's event pump here (see acp_pump.go). That is
// what makes a burst harmless: the pump queues in memory and drains in order, so
// no content delta is dropped, and the DB copy (written by the same consumer)
// stays complete. Everything else — tests, replay parsing — keeps the plain
// channel through mapACPSessionUpdate.
func mapACPSessionUpdateTo(update acp.SessionUpdate, ch chan<- StreamEvent, emit func(StreamEvent), ctx context.Context, conn *ACPConn, deb *toolCallDebouncer) { //nolint:gocognit,gocyclo,revive,unparam // one branch per ACP event type, each simple; ctx position follows the ACP SDK
	// Extract backendID once for all downstream ACP event mapping.
	// conn.agent.Backend provides the backend identifier (e.g. "kimi", "claude").
	backendID := ""
	if conn != nil {
		backendID = conn.BackendID()
	}

	// One destination for every event this frame produces, so each one carries
	// this session's next stream_seq before it leaves the ACP layer. The number
	// has to be stamped HERE: the event takes several routes on the way to the
	// WebSocket (the executor's forward gate, the thinking-delta batch, the
	// coalescer), and stamping later would only record the order those routes
	// happened to reach the wire in. See stream_seq.go.
	mux := eventMux{conn: conn, emit: emit}
	send := mux.send

	// OpenCode v2 runs sub-agents in child sessions and projects the child's
	// updates into the PARENT session's stream, tagged only with
	// `_meta["opencode/child-session"]` and carrying no parent tool-call link.
	// The client resolves that link before this point (acp_opencode_children.go)
	// and stamps it into the meta; frames it could not attribute are dropped
	// here so they never render as top-level main-timeline content (issue #639).
	if isChildSessionUpdate(backendID, update) &&
		metaString(acpUpdateMeta(update)[metaKeyClawBenchParentToolCallID]) == "" {
		return
	}

	// Compaction detection — runs before the event-type switch because the
	// compaction flag rides on the _meta of whatever update the agent happened
	// to be sending (CodeBuddy flags every update emitted while compacting).
	//
	// The latch is only set when the signal actually reaches the channel. This
	// path runs on the ACP SDK's shared notification goroutine, where blocking
	// is forbidden (see criticalEventBlockingSafe), so a send can be dropped on
	// a full channel. Because the agent repeats the flag across many updates,
	// leaving the latch open lets the NEXT update retry — otherwise a single
	// dropped send would lose the re-injection for good.
	if conn != nil && !conn.compactReported.Load() {
		if isCompactionMeta(backendID, acpUpdateMeta(update)) {
			if tryForwardACPEvent(ch, compactDetectedEvent("acp_meta")) {
				conn.noteCompactionReported()
			}
		}
	}
	if conn != nil && update.SessionInfoUpdate != nil &&
		isCompactionCancelledMeta(backendID, PatchMetaAny(update.SessionInfoUpdate.Meta)) {
		// Cancelled/limit-reached compaction restores the original history, so it
		// must clear any pending report from the same attempt — including a
		// usage-drop detection that has not been delivered yet. Clearing only
		// the reported latch would leave the pending flag set, and the next
		// usage_update would report a compaction that never happened.
		conn.ClearCompactionState()
	}

	// Output merge runs FIRST, before the event-type switch: it may rewrite the
	// tool_call_update's rawOutput into the accumulated body (the adapter sent
	// the bytes in _meta deltas; the terminal frame only carries an exit code),
	// and every later stage (OnToolCallUpdate bridge, debouncer, mapping) must
	// see that rewritten frame. The frame's input was already cached from the
	// raw wire by ClawBenchACPClient.cacheToolInput BEFORE this function ran —
	// the merger never touches rawInput, and cacheToolInput keys by
	// (session, toolCallId), not by anything the merger produces.
	if deb != nil && deb.mergeOutput.Apply != nil {
		update = deb.mergeOutput.Apply(deb.sessionID, update)
	}

	switch {
	case update.UserMessageChunk != nil:
		// Mid-turn injection boundary (CodeBuddy `session/steer`).
		//
		// When a user message is injected into the RUNNING turn, the agent echoes
		// it back as a `user_message_chunk` at the exact point it entered the
		// conversation — verified on the wire: the frame's
		// _meta["codebuddy.ai/messageId"] equals the clientUserMessageId we sent,
		// and it is interleaved between the reply's pre- and post-injection
		// content chunks (docs/dev/codebuddy_acp_extensions.md §9.6).
		//
		// We emit a boundary event ONLY for ids this host actually issued
		// (claimPendingSteerID consumes it, so a replayed duplicate cannot fire
		// twice). user_message_chunk is also used for LoadSession replay and
		// multi-page history broadcasts; without this gate those would be
		// mistaken for live injections and wrongly split the assistant reply.
		if conn != nil {
			if id := steerBoundaryID(backendID, MetaAny(update.UserMessageChunk.Meta)); conn.claimPendingSteerID(id) {
				slog.Info("acp: steer boundary observed",
					slog.String("client_user_message_id", id),
					slog.String("clawbench_sid", conn.clawbenchSID))
				send(StreamEvent{
					Type:          "steer_boundary",
					SteerBoundary: &SteerBoundaryData{ClientUserMessageID: id},
				})
			}
		}
		// Not routed further: the injected user text is persisted and broadcast
		// by the handler that accepted the message, not by this echo. Forwarding
		// it as content would duplicate the user bubble.

	case update.AgentMessageChunk != nil:
		content := update.AgentMessageChunk.Content
		// No duplicate-frame guard here on purpose. CodeBuddy can re-send a
		// member frame after its 5 s send timeout (AcpTeamBridge), but from the
		// ACP wire a retry and a legitimate repeat of identical text are
		// byte-identical — same messageId, same _meta.timestamp, same text. Any
		// content-based rule deletes real output (a GFM table's `|---|---|`
		// row is the same fragment five times), so the wire is left untouched
		// and duplicates are handled where they can be told apart.
		// See docs/dev/acp_dup_chunk_port.md for the three failed iterations.
		// When the agent transitions from thinking to prose, the reasoning's
		// completion is announced once (completeThinking) so the frontend can
		// stop the spinner and fetch the finished reasoning. It is emitted just
		// BEFORE the first text chunk, not per chunk: see the "content" branch.
		chunkMeta := MetaAny(update.AgentMessageChunk.Meta)
		chunkAttr := frameAttribution(backendID, conn, chunkMeta)
		memberName := ""
		if chunkAttr != nil {
			memberName = chunkAttr.MemberName
		}
		// Defensive filter against a codebuddy CLI resume defect: when an ACP
		// session is reused across prompts, codebuddy occasionally re-emits the
		// final agent_message_chunk of the PREVIOUS turn at the start of the NEW
		// turn's stream, carrying the PREVIOUS turn's requestId. Without this,
		// the stale text is appended to the new message's first text block and
		// its stale _meta pollutes the message-level metadata.requestId (both
		// observed in production: a replayed clawbench-ask-question block surfaced in the
		// wrong assistant message). Drop such chunks here.
		//
		// Deliberately scoped to CodeBuddy text chunks only:
		//   - Compared against the last COMPLETED TURN's requestId, not a
		//     rolling per-chunk value — genuine chunks of one turn share a
		//     single requestId, so a rolling comparison would drop the stream.
		//   - agent_thought_chunk is left untouched: a thinking-only turn can
		//     legitimately reuse a requestId, and thinking duplication is
		//     already handled by the frontend's think_id mechanism.
		replayed := false
		if content.Text != nil && isReplayedTurnMeta(conn, backendID, MetaAny(update.AgentMessageChunk.Meta)) {
			slog.Warn("acp: dropping replayed agent_message_chunk from previous turn",
				slog.String("request_id", metaStringOf(update.AgentMessageChunk.Meta, metaKeyCodeBuddyRequestID)),
				slog.String("clawbench_sid", conn.clawbenchSID))
			replayed = true
		}
		// Claude's ACP adapter announces a finished compaction with a plain text
		// chunk ("Compacting completed.") rather than a _meta flag. Detected here
		// because the signal rides on this variant; the text itself is still
		// forwarded below (unchanged UI behavior). As with the _meta path, the
		// latch is set only on delivery — the adapter sends this notice exactly
		// once, so a drop would otherwise lose the signal for good.
		if conn != nil && !conn.compactReported.Load() && content.Text != nil &&
			IsClaudeCompactionText(content.Text.Text) {
			if tryForwardACPEvent(ch, compactDetectedEvent("acp_text")) {
				conn.noteCompactionReported()
			}
		}
		parentID := frameParentToolCallID(backendID, conn, chunkMeta)
		chunkText := ""
		if content.Text != nil {
			chunkText = content.Text.Text
		}
		if !replayed && chunkText != "" {
			// The first prose of a turn closes the reasoning that preceded it, so
			// that event must arrive BEFORE the prose: the client uses it to fetch
			// the finished reasoning and stop the thinking spinner, and a client
			// told "thinking done" after the text already started would briefly
			// hold a stale prefix. Only the FIRST text chunk sends it (the old
			// code sent one per chunk, which is what flooded this channel); a
			// retry after a drop is handled by the executor, which keeps its own
			// copy of every event and resends whatever did not arrive (see
			// session_executor stream delivery).
			if conn != nil && conn.completeThinking(parentID) {
				mux.send(StreamEvent{
					Type:             "thinking_done",
					ParentToolCallID: parentID,
					MemberName:       memberName,
					MemberColor:      frameMemberColor(backendID, conn, chunkMeta),
				})
			}
			mux.send(StreamEvent{Type: "content", Content: chunkText, ParentToolCallID: parentID, MemberName: memberName, MemberColor: frameMemberColor(backendID, conn, chunkMeta)})
		}
		if !replayed {
			// Per-agent _meta on the chunk (e.g. CodeBuddy OpenAI-style usage +
			// codebuddy.ai/* trace) — accumulate onto the connection so the
			// turn-final metadata reflects the richest observed values.
			if conn != nil {
				mergeMetaExtractionToConn(conn, backendID, MetaAny(update.AgentMessageChunk.Meta))
			}
			// Model output observed: this turn really did run the model.
			if conn != nil {
				conn.RecordTurnOutput()
			}
		}

	case update.AgentThoughtChunk != nil:
		content := update.AgentThoughtChunk.Content
		if content.Text != nil {
			thinkMeta := MetaAny(update.AgentThoughtChunk.Meta)
			parentID := frameParentToolCallID(backendID, conn, thinkMeta)
			if conn != nil {
				// A new reasoning block: its completion must be announced again
				// with the next text chunk (see completeThinking).
				conn.noteReasoningOpened(parentID)
			}
			thinkMember := frameMemberName(backendID, conn, thinkMeta)
			send(StreamEvent{Type: "thinking", Content: content.Text.Text, ParentToolCallID: parentID, MemberName: thinkMember, MemberColor: frameMemberColor(backendID, conn, thinkMeta)})
			if conn != nil {
				conn.RecordTurnOutput()
			}
		}

	case update.ToolCall != nil:
		tc := update.ToolCall
		// Compaction reported as a TOOL CALL rather than a _meta flag.
		// Verified against real agents (2026-10-18): claude-agent-acp sends
		// title "Compact conversation" + _meta.claudeCode.toolName="compact";
		// codex-acp sends the same title with NO _meta. Detected here (the
		// opening frame) because that is where both agents carry the title.
		reportCompactionToolCall(conn, ch, MetaAny(tc.Meta), tc.Title)
		// Envelope frames (openclaw: "tool_call: id: web_fetch, args: {...}")
		// precede the real frame for the same tool under a different
		// toolCallId. Drop them entirely: a card named "tool_call" is noise,
		// and id-based dedup cannot collapse the pair.
		if isACPToolCallWrapper(tc.Title, backendID) {
			id := toolCallIDOf(tc.ToolCallId)
			slog.Debug("acp: dropping tool_call wrapper frame",
				"title", tc.Title, "tool_call_id", id)
			// Still mark the agent active: a wrapper means the real call is
			// imminent, and the stall watchdog must not fire in between.
			if conn != nil {
				// Remember the id: the bridge keeps sending tool_call_update
				// frames under it, and those carry no title to filter on (see
				// isWrapperToolCallUpdate).
				conn.noteDroppedWrapperToolCallID(id)
				conn.SetToolInFlight(true)
				conn.RecordTurnOutput()
			}
			break
		}
		// An Agent spawn frame for a team member is the only place the member
		// name and the tool-call id co-occur; record the join so this member's
		// later content frames can be grouped under this Agent card.
		if b := acpBehavior(backendID); b != nil && b.OnToolCall != nil {
			b.OnToolCall(conn, tc)
		}
		// When the agent transitions from thinking to tool use, emit
		// thinking_done so the frontend can stop the thinking spinner. Scoped to
		// the tool's own parent so a sub-agent's tool call closes that
		// sub-agent's thinking block, not another agent's.
		toolMeta := MetaAny(tc.Meta)
		toolMember := frameMemberName(backendID, conn, toolMeta)
		send(StreamEvent{
			Type:             "thinking_done",
			ParentToolCallID: frameParentToolCallID(backendID, conn, toolMeta),
			MemberName:       toolMember,
			MemberColor:      frameMemberColor(backendID, conn, toolMeta),
		})
		event := mapACPToolCall(*tc, backendID, conn)
		if conn != nil {
			// A standalone terminal frame does not start a new in-flight tool.
			if !event.Tool.Done {
				conn.SetToolInFlight(true)
			}
			conn.RecordTurnOutput()
		}
		// Flush any pending debounce batch for this tool ID before the new call.
		if deb != nil {
			deb.handleToolCall(*tc)
		}
		send(event)

	case update.ToolCallUpdate != nil:
		tcu := update.ToolCallUpdate
		// ACP v1 reads a null in a ToolCallUpdate field as absent (the Rust SDK
		// does the same), so Value() covers unset and null alike.
		tcuTitle, _ := tcu.Title.Value()
		tcuStatus, hasStatus := tcu.Status.Value()
		tcuKind, hasKind := tcu.Kind.Value()
		tcuMeta := PatchMetaAny(tcu.Meta)

		// Retry point for the compaction tool call: if the opening frame's
		// compact_detected could not be delivered (full channel), this frame
		// carries the same name/title and gets another attempt. Placed before
		// the debouncer because the debouncer's terminal path breaks out of
		// the switch.
		reportCompactionToolCall(conn, ch, tcuMeta, tcuTitle)

		// Track in-flight tool state from the status regardless of debouncing,
		// so the stall watchdog knows whether a tool is still executing.
		if conn != nil && hasStatus {
			switch tcuStatus {
			case acp.ToolCallStatusCompleted, acp.ToolCallStatusFailed:
				conn.SetToolInFlight(false)
			case acp.ToolCallStatusPending, acp.ToolCallStatusInProgress:
				conn.SetToolInFlight(true)
			}
		}

		// Envelope-wrapper updates: openclaw's bridge emits the wrapper tool_call
		// under one id and then keeps sending tool_call_update frames under that
		// SAME id, while the real call reports under a different one. The
		// opening frame is dropped above (isACPToolCallWrapper), so forwarding
		// its updates would re-materialize it as a card whose name comes from
		// the update's title (usually the kind fallback — "Bash") and which
		// never closes: nothing ever completes THAT id. Two signals, because
		// the updates usually carry no title at all:
		//   - the title prefix (same predicate as the opening frame), and
		//   - the id remembered when the opening frame was dropped.
		// The in-flight bookkeeping above is deliberately kept: a wrapper means
		// the real call is imminent, so the stall watchdog must not fire.
		if conn != nil && isWrapperToolCallUpdate(*tcu, backendID, conn) {
			id := toolCallIDOf(tcu.ToolCallId)
			slog.Debug("acp: dropping tool_call_update for a wrapper frame",
				"title", tcuTitle, "tool_call_id", id, "status", fmt.Sprintf("%v", tcuStatus))
			// The update stream under this id is over — release it so the id
			// table cannot hold a stale entry for the rest of the session.
			if hasStatus &&
				(tcuStatus == acp.ToolCallStatusCompleted || tcuStatus == acp.ToolCallStatusFailed) {
				conn.forgetDroppedWrapperToolCallID(id)
			}
			break
		}

		// CodeBuddy exposes its task system through Task* tools (TaskCreate/
		// TaskUpdate/TaskList) rather than ACP plan notifications; each terminal
		// result carries the full task snapshot in _meta.codebuddy.ai/rawResponse.
		// Bridge those into plan_update so the frontend PlanPanel renders the
		// checklist. Placed after mergeOutput (so it can read the finalized
		// rawOutput of a terminal frame) and before the debouncer because the
		// debouncer's terminal path breaks out of the switch, and the bridge
		// only fires for completed task-tool results (all other updates no-op).
		// Runs on the notification goroutine, so it may only touch state guarded
		// by a leaf lock: SetCachedPlanState uses stateMu, never c.mu (see
		// ACPConn.stateMu).
		if b := acpBehavior(backendID); b != nil && b.OnToolCallUpdate != nil {
			b.OnToolCallUpdate(conn, ch, *tcu)
		}

		// OpenCode exposes its checklist through the `todowrite` tool rather
		// than ACP plan notifications; bridge its terminal snapshot into
		// plan_update so the frontend PlanPanel renders the checklist. Placed
		// before the debouncer for the same reason as the CodeBuddy bridge
		// (the debouncer's terminal path breaks out of the switch).

		// Debounce non-terminal ToolCallUpdate events to reduce WS traffic.
		// ACP agents emit ToolCallUpdate deltas every ~30ms during tool input
		// streaming. Batching these into a single event per 50ms window cuts
		// the event rate by ~95% without losing any information.
		if deb != nil {
			buffered := deb.handleToolCallUpdate(*tcu)
			if buffered {
				// Event was buffered — check if it's a think tool completion
				// which needs immediate thinking_done forwarding.
				if hasKind && tcuKind == acp.ToolKindThink && hasStatus {
					switch tcuStatus {
					case acp.ToolCallStatusCompleted, acp.ToolCallStatusFailed:
						send(StreamEvent{
							Type:             "thinking_done",
							ParentToolCallID: extractParentToolCallID(backendID, tcuMeta),
						})
					}
				}
				break
			}
			// Terminal event was already forwarded by the debouncer.
			// But we still need to emit thinking_done for think tools.
			if hasKind && tcuKind == acp.ToolKindThink && hasStatus {
				switch tcuStatus {
				case acp.ToolCallStatusCompleted, acp.ToolCallStatusFailed:
					send(StreamEvent{
						Type:             "thinking_done",
						ParentToolCallID: extractParentToolCallID(backendID, tcuMeta),
					})
				}
			}
			break
		}

		// Fallback: no debouncer, forward directly (original behavior).
		event := mapACPToolCallUpdate(*tcu, backendID, conn)
		send(event)

		// When a think tool completes, also emit thinking_done so the frontend
		// can stop the thinking spinner immediately — without this, the spinner
		// stays until the entire AI response finishes because thinking blocks
		// have no per-block "done" signal.
		if hasKind && tcuKind == acp.ToolKindThink && hasStatus {
			switch tcuStatus {
			case acp.ToolCallStatusCompleted, acp.ToolCallStatusFailed:
				send(StreamEvent{
					Type:             "thinking_done",
					ParentToolCallID: extractParentToolCallID(backendID, tcuMeta),
				})
			}
		}
	case update.Plan != nil:
		planState := &PlanState{Entries: planEntriesFromACP(update.Plan.Entries)}
		send(StreamEvent{Type: "plan_update", Plan: planState})
		if conn != nil {
			conn.SetCachedPlanState(planState)
		}

	case update.PlanUpdate != nil:
		// schema 1.32's typed plan operation. The panel holds one plan, so
		// only the main checklist (planId "plan" or omitted) is rendered; an
		// auxiliary plan (a subagent's checklist) must not replace it.
		plan := update.PlanUpdate.Plan
		if plan.Items == nil {
			if plan.Markdown != nil {
				slog.Debug("acp: markdown plan update has no checklist entries",
					"plan_id", string(plan.Markdown.PlanId))
			}
			break
		}
		if !isMainPlanID(string(plan.Items.PlanId)) {
			slog.Debug("acp: ignoring auxiliary plan update", "plan_id", string(plan.Items.PlanId))
			break
		}
		planState := &PlanState{Entries: planEntriesFromACP(plan.Items.Entries)}
		send(StreamEvent{Type: "plan_update", Plan: planState})
		if conn != nil {
			conn.SetCachedPlanState(planState)
		}

	case update.PlanRemoved != nil:
		// Removing the main plan is how an agent clears the panel. Send an
		// empty replacement (the frontend's replace semantics) and drop the
		// cached snapshot so a reconnect does not resurrect it.
		if !isMainPlanID(string(update.PlanRemoved.PlanId)) {
			slog.Debug("acp: ignoring auxiliary plan removal", "plan_id", string(update.PlanRemoved.PlanId))
			break
		}
		send(StreamEvent{Type: "plan_update", Plan: &PlanState{Entries: []PlanEntry{}}})
		if conn != nil {
			conn.SetCachedPlanState(nil)
		}

	case update.AvailableCommandsUpdate != nil:
		cmds := update.AvailableCommandsUpdate.AvailableCommands
		slog.Info("acp: available commands update", "count", len(cmds))
		infos := make([]AvailableCommandInfo, 0, len(cmds))
		for _, c := range cmds {
			info := AvailableCommandInfo{
				Name:        c.Name,
				Description: c.Description,
			}
			if c.Input != nil && c.Input.Unstructured != nil {
				info.InputHint = c.Input.Unstructured.Hint
			}
			infos = append(infos, info)
		}
		// Update agent-level commands in registry.
		// For CodeBuddy: merge with any pre-scanned plugin commands (issue #383).
		// The first AvailableCommandsUpdate only has built-in commands (plugins not
		// loaded yet), so we must preserve pre-scanned commands that ACP doesn't include.
		//
		// MergeCommands(acpCommands=infos, pluginCommands=existing) puts ACP commands
		// first, then adds commands from `existing` (registry: may contain pre-scanned
		// plugin commands + prior ACP updates) that are not already in the ACP list.
		// This assumes CodeBuddy never removes previously-available commands from one
		// AvailableCommandsUpdate to the next — only adds new ones (plugin skills).
		if conn != nil {
			agentID := conn.AgentID()
			if agentID != "" {
				if hasPluginCommands(conn.agent) {
					existing := GetAgentCapabilityRegistry().GetCommands(agentID)
					infos = MergeCommands(infos, existing)
				}
				GetAgentCapabilityRegistry().UpdateCommands(agentID, infos, conn.CapabilityOrigin())
			}
		}
		send(StreamEvent{
			Type:     "commands_update",
			Commands: infos,
		})

	case update.CurrentModeUpdate != nil:
		// v1 mode update: only currentModeId; available modes were sent in session/new.
		// Update session-level current value and forward WS event so the frontend can reflect
		// agent-initiated mode changes. Only accept the mode if it's in availableModes
		// to filter out invalid mode reports from bridge adapters.
		mu := update.CurrentModeUpdate
		modeID := string(mu.CurrentModeId)
		if conn != nil {
			if modeID != "" && !GetAgentCapabilityRegistry().IsOptionAvailable(conn.AgentID(), "mode", modeID) {
				// Agent reported a mode not in availableModes — likely a bridge adapter
				// artifact. Skip updating currentModeId but still update cache for
				// availableModes if needed.
				slog.Debug("acp: ignoring CurrentModeUpdate with unrecognized mode",
					"mode_id", modeID, "clawbench_sid", conn.clawbenchSID)
			} else {
				// While the session is being (re)established this is the
				// agent's own persisted default, not a user action. Ignore it
				// completely — neither the cache nor the client may see it:
				// PreApply/DB already holds the user's choice, reapply re-sends
				// it, and EmitSessionStateEvents publishes the settled state.
				// See configSelectDisposition.
				if conn.IsEstablishingSession() {
					slog.Debug("acp: ignoring CurrentModeUpdate while establishing session",
						"mode_id", modeID, "clawbench_sid", conn.clawbenchSID)
				} else if conn.HasCurrentChanged("mode", modeID) {
					conn.UpdateCachedCurrent("mode", modeID)
					// Build mode state from registry + session current value
					if ms := GetAgentCapabilityRegistry().GetModeState(conn.AgentID(), modeID); ms != nil {
						send(StreamEvent{Type: "mode_update", Mode: ms})
					}
				} else {
					conn.UpdateCachedCurrent("mode", modeID)
				}
			}
		} else {
			send(StreamEvent{
				Type: "mode_update",
				Mode: &ModeState{CurrentModeID: modeID},
			})
		}

	case update.ConfigOptionUpdate != nil:
		// v2 config option update: extract mode, thought_level, and model options
		cu := update.ConfigOptionUpdate
		for _, opt := range cu.ConfigOptions {
			if opt.Select == nil {
				continue
			}
			sel := opt.Select
			if sel.Category == nil {
				continue
			}

			switch *sel.Category {
			case acp.SessionConfigOptionCategoryMode:
				// Build SelectState and delegate to unified handler
				selState := buildSelectStateFromACPSelect(sel, "mode")
				// Also maintain ConfigOptionState for agent capability tracking.
				// Only the DESCRIPTIONS are agent-scoped; the current value is
				// per-session and must not enter the shared registry (see
				// SessionConfigState). Blank it before storing.
				configState := buildConfigOptionStateFromSelect(sel, "mode")
				handleConfigOptionSelect(selState, conn, ch)
				// Update agent-level config state in registry (used by REST API / agent list)
				if conn != nil && configState != nil {
					configState.CurrentID = ""
					GetAgentCapabilityRegistry().UpdateConfigState(conn.AgentID(), configState, conn.CapabilityOrigin())
				}

			case acp.SessionConfigOptionCategoryThoughtLevel:
				// Build SelectState and delegate to unified handler
				selState := buildSelectStateFromACPSelect(sel, "thought_level")
				handleConfigOptionSelect(selState, conn, ch)

			case acp.SessionConfigOptionCategoryModel:
				modelList := buildModelListStateFromSelect(sel)
				if modelList != nil {
					if conn != nil {
						agentID := conn.AgentID()
						reg := GetAgentCapabilityRegistry()
						// Diff-check: only forward WS if available models actually changed.
						if reg.HasNewAvailableModels(agentID, modelList.Models) {
							// Update agent-level models in registry
							reg.UpdateModels(agentID, modelList.Models, conn.CapabilityOrigin())
							send(StreamEvent{Type: "model_list_update", ModelList: enrichModelList(conn, modelList)})
						}
						conn.SetCachedModelListState(modelList)
						// The notification states what the agent is actually
						// running, so the session cache must follow — the
						// per-model level list is looked up by it. Skipped while
						// the session is being established: the agent is then
						// announcing its own persisted default, and the user's
						// pre-applied pick must win.
						if !conn.IsEstablishingSession() && modelList.CurrentModelID != "" {
							conn.UpdateCachedCurrent("model", modelList.CurrentModelID)
						}
					} else {
						// No connection to resolve an agent from, so this list
						// cannot be enriched with the CLI baseline — but it
						// must still carry prices, or the client (which rebuilds
						// its picker from this event) would drop every tag.
						priced := *modelList
						priced.Models = model.WithPrices(modelList.Models)
						send(StreamEvent{Type: "model_list_update", ModelList: &priced})
					}
				}

			default:
				// Agent-specific option (codex's "model_config" / fast-mode).
				//
				// This is the CORRECTION path: the notification states what the
				// agent is actually running, so it overrides the optimistic value
				// the drawer applied on click (the agent may have refused or
				// rewritten the pick). Dropping it — the previous behavior, the
				// switch had no default — left the drawer showing a value the agent
				// never accepted until the next full reload.
				//
				// Only this one option is merged; the rest of the list stays, since
				// a config_option_update may carry a single entry.
				if conn == nil {
					continue
				}
				if extras := extractExtraConfigOptions([]acp.SessionConfigOption{opt}); len(extras) == 1 {
					conn.UpsertExtraConfigOption(extras[0])
					send(StreamEvent{Type: "config_options_update", ConfigOptions: conn.GetExtraConfigOptions()})
				}
			}
		}

	case update.SessionInfoUpdate != nil:
		// CodeBuddy Agent Teams state rides on this standard notification's
		// _meta. A plain session_info_update (title/updatedAt) carries no
		// teamUpdate key and is a no-op here, so non-team sessions are
		// unaffected.
		if b := acpBehavior(backendID); b != nil && b.OnSessionInfoUpdate != nil {
			b.OnSessionInfoUpdate(conn, ch, PatchMetaAny(update.SessionInfoUpdate.Meta))
		}
		slog.Debug("acp: session info update")

	case update.UsageUpdate != nil:
		usageState := &UsageState{
			Used: int(update.UsageUpdate.Used),
			Size: int(update.UsageUpdate.Size),
		}
		// Agents that repurpose the cost field (CodeBuddy) are still BILLING —
		// the amount is credit, not money. Never let it reach Cost (which feeds
		// chat_metadata.cost_usd), but do not throw it away either: it is the
		// only credit signal on the cost-only paths (generation tools, team
		// member turns), which carry no usage block. See
		// costFieldCarriesCredit.
		reusedCostAsCredit := false
		if update.UsageUpdate.Cost != nil {
			if costFieldCarriesCredit(backendID) {
				reusedCostAsCredit = update.UsageUpdate.Cost.Amount > 0
			} else {
				usageState.Cost = update.UsageUpdate.Cost.Amount
				usageState.Currency = update.UsageUpdate.Cost.Currency
			}
		}
		// Per-agent _meta extensions on the usage_update (CodeBuddy packs the
		// OpenAI-style token usage + usageByCategory here). Merge them into the
		// state before forwarding so the frontend receives the full picture,
		// and accumulate onto the connection so the turn-final message metadata
		// event persists usageByCategory / trace as well.
		//
		// The same replay defect the agent_message_chunk path guards against
		// applies here: CodeBuddy re-emits the previous turn's usage_update when
		// a session is reused across prompts, carrying the previous turn's
		// requestId/messageId. Without this filter the stale identity lands in
		// metaAccum and gets persisted as the current turn's metadata — observed
		// in production as a skipped turn recorded with the previous turn's
		// messageId, which made it look like a normal completion.
		//
		// Only the trace identity is dropped: the usage counters describe the
		// context window and remain valid, so the occupancy still flows to the
		// frontend.
		//
		// The token counters are a different matter. They are now ACCUMULATED
		// per model call, so letting a replayed notification through would add
		// the PREVIOUS turn's calls to this turn's total — double-billing a
		// whole turn. A replay carries the previous turn's requestId, so
		// isReplayedTurnMeta identifies it reliably; drop its usage block
		// entirely and keep only the raw used/size occupancy (which is a
		// window measurement, not a per-turn quantity). Credit goes with it for
		// the same reason: the previous turn's per-request total must not be
		// billed again.
		ext := extractMetaUsage(backendID, MetaAny(update.UsageUpdate.Meta))
		if reusedCostAsCredit {
			if ext == nil {
				ext = &MetaExtraction{}
			}
			if update.UsageUpdate.Cost.Amount > ext.CostCredit {
				ext.CostCredit = update.UsageUpdate.Cost.Amount
			}
		}
		if ext != nil {
			if isReplayedTurnMeta(conn, backendID, MetaAny(update.UsageUpdate.Meta)) {
				slog.Warn("acp: dropping replayed usage_update trace identity and token counters from previous turn",
					slog.String("request_id", ext.traceRequestID()),
					slog.String("clawbench_sid", conn.clawbenchSID))
				ext.Trace = nil
				ext.Usage = nil
				ext.RequestCredits = nil
				ext.CostCredit = 0
			}
			applyMetaExtractionToUsageState(usageState, ext)
			if conn != nil {
				conn.mergeMetaExtraction(ext)
			}
		}
		// Report the TURN-CUMULATIVE credit, not this frame's increment.
		//
		// Credit arrives piecemeal: one usage block per model call, plus
		// cost-only frames for generation tools and team members. Forwarding
		// each frame's own figure makes the session panel show the last CALL's
		// credit (it jumps up and down every few hundred ms) while the ledger
		// stores the turn SUM — the UI and the stats page then disagree about
		// the same turn. The accumulator already holds the running total.
		if conn != nil {
			usageState.Credit = conn.peekMetaAccumCredit()
		}
		send(StreamEvent{Type: "usage_update", Usage: usageState})
		if conn != nil {
			// Merge, don't overwrite: a usage_update notification is a partial
			// update, not a full snapshot (CodeBuddy sends naked used=0/size=0
			// notifications between the informative ones). Unconditional
			// SetCachedUsageState would let a trailing naked notification wipe a
			// previously-known context window — the "context panel shows all
			// zeros" bug. MergeUsageState keeps sticky size/used and only
			// applies fields the notification actually carries.
			prev := conn.GetCachedUsageState()
			merged := MergeUsageState(prev, usageState)
			conn.SetCachedUsageState(merged)
			reportCompactionUsageDrop(conn, ch, prev, usageState)
		}
	}
}

// isMainPlanID reports whether a schema 1.32 plan ID names the one checklist
// the single-panel UI can hold. Claude uses "plan" for the conversation's
// checklist and "plan:<toolCallId>" for a subagent's; the latter must not
// replace or clear the main plan.
func isMainPlanID(id string) bool {
	return id == "" || id == "plan"
}

// planEntriesFromACP converts the SDK's plan entries to the frontend shape.
// Shared by the legacy `plan` update and schema 1.32's typed `plan_update`.
func planEntriesFromACP(entries []acp.PlanEntry) []PlanEntry {
	out := make([]PlanEntry, 0, len(entries))
	for _, e := range entries {
		out = append(out, PlanEntry{
			Content:  e.Content,
			Priority: string(e.Priority),
			Status:   string(e.Status),
		})
	}
	return out
}

// reportCompactionUsageDrop emits compact_detected when the context occupancy
// collapsed, which is the ONLY evidence some agents ever produce (OpenCode:
// verified 2026-10-18 — no tool call, no _meta, no text notice, just
// 20663 -> 1893).
//
// Delivery is retried. The comparison is against the previously CACHED snapshot
// and the cache has already been overwritten by the time this runs, so a
// dropped event cannot be re-derived: the next notification would compare
// collapsed against collapsed. A pending flag carries the detection forward to
// the next usage_update, which is the same contract the _meta and text paths
// honor (they latch only on confirmed delivery, and the agent repeats their
// signal).
//
// prev is the snapshot BEFORE this notification; incoming is the notification
// itself (not the merged result) so the wire must carry a real window size —
// see IsCompactionUsageDropFromWire.
func reportCompactionUsageDrop(conn *ACPConn, ch chan<- StreamEvent, prev, incoming *UsageState) {
	if conn == nil || conn.compactReported.Load() {
		return
	}
	// A pending detection is reported regardless of the current values: the
	// evidence was consumed when it was first seen (the cache already holds the
	// collapsed snapshot), so re-deriving it here is impossible.
	retrying := conn.compactDropPending.Load()
	if !retrying && !IsCompactionUsageDropFromWire(prev, incoming) {
		return
	}
	if tryForwardACPEvent(ch, compactDetectedEvent("usage_drop")) {
		conn.noteCompactionReported()
		if retrying {
			// The used numbers here are the CURRENT (already collapsed) pair and
			// say nothing about the drop — log only the fact of the retry.
			slog.Info("acp: compaction detected (retried delivery)",
				slog.String("source", "usage_drop"),
				slog.String("clawbench_sid", conn.clawbenchSID))
		} else {
			slog.Info("acp: compaction detected",
				slog.String("source", "usage_drop"),
				slog.Int("used_before", prev.Used),
				slog.Int("used_after", incoming.Used),
				slog.String("clawbench_sid", conn.clawbenchSID))
		}
		return
	}
	conn.compactDropPending.Store(true)
}

// handleConfigOptionSelect processes a ConfigOptionSelect update for a given
// category in a unified way. It handles diff-checking, registry updates,
// WS event forwarding, and session cache updates for both mode and
// thought_level categories.
//
// Returns the list of StreamEvent types that were forwarded (for testing).
// Category-specific behaviors:
//   - "mode": validates currentID against available modes (bridge adapter filter)
//   - "thought_level": conditionally updates cache only on change
//
// handleConfigOptionSelect processes a SelectState config option update.
//
// DEADLOCK SAFETY: Same rules as mapACPSessionUpdate — runs on the SDK's
// processNotifications goroutine. Do not acquire conn.mu here.
func handleConfigOptionSelect(sel SelectState, conn *ACPConn, ch chan<- StreamEvent) []string {
	if sel.IsEmpty() {
		return nil
	}

	forwarded := make([]string, 0, 1)

	if conn == nil {
		// No connection → always forward (no backend to resolve a tier from).
		muxSend(ch, conn, buildStreamEventFromSelectState(sel, ""))
		return []string{streamEventTypeFromCategory(sel.Category)}
	}

	agentID := conn.AgentID()
	reg := GetAgentCapabilityRegistry()

	newOpts := reg.HasNewAvailableOptions(agentID, sel.Category, sel.Available)
	currentChanged := conn.HasCurrentChanged(sel.Category, sel.CurrentID)

	if !newOpts && !currentChanged {
		return nil
	}

	// Update available options in registry only when options actually changed.
	if newOpts {
		reg.UpdateAvailableOptions(agentID, sel.Category, sel.Available, conn.CapabilityOrigin())
	}

	// Forward WS event and mirror the value into the session cache — except
	// while the session is being established (see configSelectDisposition).
	forward, updateCache := configSelectDisposition(conn, sel.Category)
	if forward {
		evt := buildStreamEventFromSelectState(sel, conn.BackendID())
		muxSend(ch, conn, evt)
		forwarded = append(forwarded, streamEventTypeFromCategory(sel.Category))
	}
	if updateCache {
		applyConfigSelectToSessionCache(sel, conn, reg, newOpts, currentChanged)
	}

	return forwarded
}

// configSelectDisposition decides how to treat an agent-reported config option
// update for one category.
//
// While a session is being created or re-attached, an agent reports its OWN
// persisted defaults (CodeBuddy announces "default" ~200ms before the resume
// response arrives). For a session-scoped category that report is not a user
// action and must change nothing: the user's choice was already pre-applied
// (or read from the DB) and is re-sent by reapplyConfigAfterResume. Letting it
// into the session cache is what made applyExtractedState "preserve" the
// agent's default over the user's pick; letting it out is what flipped the
// chip. The truthful state is emitted once by EmitSessionStateEvents after
// establishment.
//
// Categories that are not session-scoped are never re-applied by us, so their
// report is the only source the client has and must keep flowing.
func configSelectDisposition(conn *ACPConn, category string) (forward, updateSessionCache bool) {
	if conn.IsEstablishingSession() && isSessionScopedConfigCategory(category) {
		return false, false
	}
	return true, true
}

// applyConfigSelectToSessionCache updates the session cache for a config option
// update, after the diff checks and the forwarding decision have been made.
//
// Split out of handleConfigOptionSelect to keep that function's branch count
// under the complexity limit — it sits on the notification hot path and is
// already close to it.
func applyConfigSelectToSessionCache(sel SelectState, conn *ACPConn, reg *AgentCapabilityRegistry, newOpts, currentChanged bool) {
	switch sel.Category {
	case "mode":
		if newOpts {
			conn.UpdateCachedCurrent(sel.Category, sel.CurrentID)
			return
		}
		if !currentChanged {
			return
		}
		// Validate mode change (bridge adapter filter)
		if sel.CurrentID != "" && !reg.IsOptionAvailable(conn.AgentID(), "mode", sel.CurrentID) {
			slog.Debug("acp: ignoring ConfigOptionSelect with unrecognized mode",
				"mode_id", sel.CurrentID, "clawbench_sid", conn.clawbenchSID)
			return
		}
		conn.UpdateCachedCurrent(sel.Category, sel.CurrentID)
	case "thought_level":
		// The level LIST is per model too: an agent that reports a new list
		// through this notification (rather than inside the set_config_option
		// response) must be recorded against the model it belongs to.
		if newOpts {
			reg.UpdateThinkingEffortsForModel(conn.AgentID(), conn.GetCurrentModelID(), levelsFromSelect(sel), conn.CapabilityOrigin())
		}
		// Only update session cache when the value actually changed,
		// to avoid overwriting the user's selection with the agent's default
		if currentChanged {
			conn.UpdateCachedCurrent(sel.Category, sel.CurrentID)
		}
	default:
		if newOpts || currentChanged {
			conn.UpdateCachedCurrent(sel.Category, sel.CurrentID)
		}
	}
}

// isSessionScopedConfigCategory reports whether a config category's "current"
// value belongs to one session rather than to the agent. Only these values are
// re-applied by us after a respawn, so only they can be a stale agent default
// while the session is being established.
func isSessionScopedConfigCategory(category string) bool {
	switch category {
	case "mode", "thought_level", "model":
		return true
	default:
		return false
	}
}

// buildStreamEventFromSelectState creates the appropriate StreamEvent for a
// SelectState based on its category. This preserves JSON API compatibility
// by using the domain-specific serialization types.
//
// backendID is consulted for the mode and thought_level categories, to fill the
// shared level (see SelectState.ToModeStateWithLevels / ToThinkingEffortStateWithLevels).
// "" means unknown and leaves every option at LevelUnknown.
func buildStreamEventFromSelectState(sel SelectState, backendID string) StreamEvent {
	switch sel.Category {
	case "mode":
		return StreamEvent{Type: "mode_update", Mode: sel.ToModeStateWithLevels(backendID)}
	case "thought_level":
		return StreamEvent{Type: "thinking_effort_update", ThinkingEffort: sel.ToThinkingEffortStateWithLevels(backendID)}
	default:
		// For unknown categories, use config_update as a generic carrier.
		// Populate Values from SelectState.Available so the client receives
		// the full option list, not just an empty ConfigOptionDef.
		values := make([]ConfigOptionValue, len(sel.Available))
		for i, opt := range sel.Available {
			values[i] = ConfigOptionValue(opt)
		}
		return StreamEvent{Type: "config_update", Config: &ConfigOptionState{
			ConfigID:  sel.Category,
			CurrentID: sel.CurrentID,
			Options: []ConfigOptionDef{{
				ID:       sel.Category,
				Category: sel.Category,
				Values:   values,
			}},
		}}
	}
}

// streamEventTypeFromCategory returns the WS event type string for a category.
func streamEventTypeFromCategory(category string) string {
	switch category {
	case "mode":
		return "mode_update"
	case "thought_level":
		return "thinking_effort_update"
	default:
		return "config_update"
	}
}

// extractInputFromContent extracts tool input parameters from ACP Content blocks.
// Terminal content blocks contain the command being executed; text content blocks
// may contain the description or command text.
func extractInputFromContent(tc acp.SessionUpdateToolCall) map[string]any {
	input := make(map[string]any)
	for _, c := range tc.Content {
		if c.Terminal != nil {
			// Terminal content — the command text is typically in the title
			// For Terminal/Bash tools, use the tool call title as the command
			if tc.Title != "" {
				input["command"] = tc.Title
			}
			return input
		}
		if c.Content != nil {
			// Text content block — extract text as description
			cb := c.Content.Content
			if cb.Text != nil && cb.Text.Text != "" {
				input["description"] = cb.Text.Text
			}
		}
	}
	if len(input) == 0 {
		return nil
	}
	return input
}

// extractInputFromContentUpdate extracts tool input from Content in tool_call_update events.
// Same logic as extractInputFromContent but works with SessionToolCallUpdate (Title is *string).
func extractInputFromContentUpdate(tcu acp.SessionToolCallUpdate) map[string]any {
	title, _ := tcu.Title.Value()
	content, _ := tcu.Content.Value()
	input := make(map[string]any)
	for _, c := range content {
		if c.Terminal != nil {
			// Terminal content — use title as command
			if title != "" {
				input["command"] = title
			}
			return input
		}
		if c.Content != nil {
			cb := c.Content.Content
			if cb.Text != nil && cb.Text.Text != "" {
				input["description"] = cb.Text.Text
			}
		}
	}
	if len(input) == 0 {
		return nil
	}
	return input
}

// extractInputFromLocationsAndTitle extracts tool input from ACP locations and title fields.
// Kimi ACP sends file paths in `locations` (for read-kind tools) and search targets in `title`
// (for search-kind tools) instead of `rawInput`. Without this extraction, the frontend shows
// empty tool bars with no summary text.
//
// Mapping logic:
//   - kind=read + locations → {"file_path": locations[0].path}
//   - kind=search + toolCallId prefix "glob-" → {"pattern": title}
//   - kind=search + toolCallId prefix "list_directory-" → {"path": title}
//   - kind=search + other → {"path": title} (generic search)
func extractInputFromLocationsAndTitle(locations []acp.ToolCallLocation, title string, kind acp.ToolKind, toolCallID string) map[string]any {
	input := make(map[string]any)

	switch kind {
	case acp.ToolKindRead:
		// Read tools: extract file_path from locations (Kimi pattern)
		if len(locations) > 0 {
			input["file_path"] = locations[0].Path
		} else if title != "" {
			// Fallback: title is the file name/path
			input["file_path"] = title
		}
	case acp.ToolKindSearch:
		// Search tools: determine glob vs list_directory from toolCallID prefix
		prefix := ""
		if dashIdx := strings.Index(toolCallID, "-"); dashIdx > 0 {
			prefix = toolCallID[:dashIdx]
		}
		switch prefix {
		case "glob":
			if title != "" {
				input["pattern"] = title
			}
		case "list_directory", "search_directory":
			if title != "" {
				input["path"] = title
			}
		default:
			// Generic search: use title as path/query
			if title != "" {
				input["path"] = title
			}
		}
	case acp.ToolKindEdit:
		// Edit tools: extract file_path from locations
		if len(locations) > 0 {
			input["file_path"] = locations[0].Path
		}
	}

	if len(input) == 0 {
		return nil
	}
	return input
}

// mapToolCallStatus sets the tool's Done and Status fields based on ACP status.
func mapToolCallStatus(status *acp.ToolCallStatus, tool *ToolCall) {
	if status == nil {
		return
	}
	switch *status {
	case acp.ToolCallStatusCompleted:
		tool.Done = true
		tool.Status = "success"
	case acp.ToolCallStatusFailed:
		tool.Done = true
		tool.Status = "error"
	case acp.ToolCallStatusPending, acp.ToolCallStatusInProgress:
		tool.Done = false
	}
}

// mapToolCallInput extracts tool input from RawInput, Content, or Locations/Title.
func mapToolCallInput(tcu acp.SessionToolCallUpdate, tool *ToolCall, backendID string) {
	if rawInput, ok := tcu.RawInput.Value(); ok {
		if inputBytes, err := json.Marshal(rawInput); err == nil && string(inputBytes) != "{}" {
			remaps := acpRemapsForBackend(backendID)
			normalized, normErr := normalizeToolInput(inputBytes, remaps)
			if normErr == nil {
				tool.Input = string(normalized)
			} else {
				tool.Input = string(inputBytes)
			}
		}
		return
	}

	// For execute-kind tools without RawInput, try title as command (Kimi CLI)
	// or Content terminal blocks. Do NOT extract text Content as description —
	// that carries output, not input.
	if kind, ok := tcu.Kind.Value(); ok && kind == acp.ToolKindExecute {
		mapToolCallInputFromExecute(tcu, tool)
		return
	}

	// Kimi ACP: extract input from locations for read/search tools.
	mapToolCallInputFromLocations(tcu, tool)
}

// mapToolCallInputFromExecute handles input extraction for execute-kind tools.
func mapToolCallInputFromExecute(tcu acp.SessionToolCallUpdate, tool *ToolCall) {
	title, _ := tcu.Title.Value()
	content, _ := tcu.Content.Value()
	if title != "" {
		input := map[string]any{"command": title}
		if inputBytes, err := json.Marshal(input); err == nil {
			tool.Input = string(inputBytes)
		}
		return
	}
	// Check for terminal content blocks (rare, but some agents may use them)
	for _, c := range content {
		if c.Terminal != nil {
			input := make(map[string]any)
			if title != "" {
				input["command"] = title
			}
			if inputBytes, err := json.Marshal(input); err == nil && len(input) > 0 {
				tool.Input = string(inputBytes)
			}
			break
		}
	}
}

// mapToolCallInputFromLocations extracts input from locations/title for read/search tools.
func mapToolCallInputFromLocations(tcu acp.SessionToolCallUpdate, tool *ToolCall) {
	if tool.Input != "" {
		return
	}
	title, _ := tcu.Title.Value()
	kind, ok := tcu.Kind.Value()
	if !ok {
		kind = acp.ToolKindOther
	}
	locations, _ := tcu.Locations.Value()
	if input := extractInputFromLocationsAndTitle(locations, title, kind, string(tcu.ToolCallId)); input != nil {
		if inputBytes, err := json.Marshal(input); err == nil {
			tool.Input = string(inputBytes)
		}
	}
}

// mapToolCallName sets the tool name from title when the tool is not yet done.
func mapToolCallName(tcu acp.SessionToolCallUpdate, tool *ToolCall, backendID string) {
	title, hasTitle := tcu.Title.Value()
	if !hasTitle || title == "" || tool.Done {
		return
	}
	// If tool already has a recognized canonical name (from the initial ToolCall
	// event), don't let a later ToolCallUpdate with a different title overwrite
	// it. ACP agents send progressive title updates (e.g., "Agent" → "Explore
	// project structure"), and extractToolName would return "Explore" which has
	// no frontend icon mapping — causing a fallback wrench icon. Keep the
	// original canonical name; the frontend uses input.subagent_type to display
	// the sub-agent's specific name.
	if tool.Name != "" && tool.Name != strings.ToLower(tool.Name) {
		return
	}
	kind := acp.ToolKindExecute // default kind for title-based name extraction
	if k, ok := tcu.Kind.Value(); ok {
		kind = k
	}
	tool.Name = extractToolName(title, kind, backendID, string(tcu.ToolCallId))
}

// mapToolCallOutput extracts human-readable output from RawOutput or Content blocks.
func mapToolCallOutput(tcu acp.SessionToolCallUpdate, tool *ToolCall) {
	content, _ := tcu.Content.Value()
	rawOutput, _ := tcu.RawOutput.Value()
	setACPToolOutput(tool, rawOutput, content)
}

func setACPToolOutput(tool *ToolCall, rawOutput any, content []acp.ToolCallContent) {
	if raw, ok := rawOutput.(json.RawMessage); ok {
		rawOutput = rawJSONValue(raw)
	}
	// An empty object says nothing, and it must not hide the content blocks
	// (agy sends one with every successful edit).
	if m, ok := rawOutput.(map[string]any); ok && len(m) == 0 {
		rawOutput = nil
	}
	if rawOutput != nil {
		tool.Output = truncateToolOutput(extractACPToolOutput(rawOutput))
	} else if len(content) > 0 {
		tool.Output = truncateToolOutput(extractACPToolOutputFromContent(content))
	}
}

// extractACPToolOutputFromContent extracts human-readable output text from ACP
// Content blocks. Kimi ACP sends tool results in Content blocks (text, terminal)
// instead of RawOutput. This function joins text from all content blocks into a
// single string, similar to how extractACPToolOutput works for RawOutput.
func extractACPToolOutputFromContent(contents []acp.ToolCallContent) string {
	var parts []string
	for _, c := range contents {
		if c.Content != nil {
			cb := c.Content.Content
			if cb.Text != nil && cb.Text.Text != "" {
				parts = append(parts, cb.Text.Text)
			}
		}
		// Terminal content is streamed to the terminal widget — no text to extract
	}
	return strings.Join(parts, "\n")
}

// extractACPToolOutput converts ACP RawOutput (any) to a human-readable string.
// ACP agents return structured output (e.g. map[string]any{"result": "file contents"}),
// but the frontend expects plain text like CLI mode produces. This function extracts
// the text content from known keys and falls back to pretty-printed JSON.
func extractACPToolOutput(rawOutput any) string {
	// The SDK hands over raw JSON; decode it so the shapes below match.
	if raw, ok := rawOutput.(json.RawMessage); ok {
		rawOutput = rawJSONValue(raw)
	}

	// Direct string — already human-readable
	if s, ok := rawOutput.(string); ok {
		return s
	}

	// Boolean or number — convert directly
	switch v := rawOutput.(type) {
	case bool:
		return fmt.Sprintf("%v", v)
	case float64, float32, int, int64, int32:
		return fmt.Sprintf("%v", v)
	}

	// Map — try known content keys to extract text
	if m, ok := rawOutput.(map[string]any); ok {
		return extractMapOutput(m)
	}

	// Array — join string elements or pretty-print
	if arr, ok := rawOutput.([]any); ok {
		return extractArrayOutput(arr)
	}

	// Fallback: pretty-print as JSON
	if bytes, err := json.MarshalIndent(rawOutput, "", "  "); err == nil {
		return string(bytes)
	}
	return fmt.Sprintf("%v", rawOutput)
}

// acpOutputKeyPriority defines the order of keys to try when extracting text
// from a map[string]any tool output. Earlier keys take priority.
var acpOutputKeyPriority = []string{
	"result",  // Most common: {"result": "file contents"}
	"output",  // {"output": "command output"}
	"content", // {"content": "file content"}
	"text",    // {"text": "plain text"}
	"message", // {"message": "success"}
	"stdout",  // Bash-like: {"stdout": "...", "stderr": "..."}
}

// extractMapOutput extracts human-readable text from a map output.
func extractMapOutput(m map[string]any) string { //nolint:gocognit,gocyclo // many output format branches, each is trivial
	// Try known content keys in priority order
	for _, key := range acpOutputKeyPriority {
		if val, ok := m[key]; ok && val != nil {
			switch v := val.(type) {
			case string:
				if v != "" {
					// For Bash-like stdout, also append stderr if present
					if key == "stdout" {
						if stderr, ok2 := m["stderr"]; ok2 {
							if s, ok3 := stderr.(string); ok3 && s != "" {
								return v + "\n" + s
							}
						}
					}
					return v
				}
			case map[string]any, []any:
				// Nested structure — pretty-print it
				if bytes, err := json.MarshalIndent(v, "", "  "); err == nil {
					return string(bytes)
				}
			default:
				if fmt.Sprintf("%v", v) != "" {
					return fmt.Sprintf("%v", v)
				}
			}
		}
	}

	// Try "error" key for failed tools
	if errVal, ok := m["error"]; ok && errVal != nil {
		switch v := errVal.(type) {
		case string:
			return v
		case map[string]any:
			if msg, ok2 := v["message"]; ok2 {
				return fmt.Sprintf("%v", msg)
			}
		}
		return fmt.Sprintf("%v", errVal)
	}

	// No known key — pretty-print entire object
	if bytes, err := json.MarshalIndent(m, "", "  "); err == nil {
		return string(bytes)
	}
	return fmt.Sprintf("%v", m)
}

// extractArrayOutput extracts human-readable text from an array output.
func extractArrayOutput(arr []any) string {
	// If all elements are strings, join them
	allStrings := true
	var parts []string
	for _, elem := range arr {
		if s, ok := elem.(string); ok {
			parts = append(parts, s)
		} else {
			allStrings = false
			break
		}
	}
	if allStrings && len(parts) > 0 {
		return strings.Join(parts, "\n")
	}

	// Fallback: pretty-print as JSON
	if bytes, err := json.MarshalIndent(arr, "", "  "); err == nil {
		return string(bytes)
	}
	return fmt.Sprintf("%v", arr)
}

// mapACPError maps a JSON-RPC error code to a StreamEvent.
func mapACPError(code int, message string) StreamEvent {
	reason := ReasonBackendExit
	switch code {
	case -32700:
		reason = ReasonParseError
	case -32600, -32602:
		reason = ReasonParseError // invalid request/params
	case -32601:
		reason = ReasonBackendExit // method not found
	case -32603:
		reason = ReasonBackendExit // internal error
	case acpAuthRequiredCode:
		// ACP reserves -32000 as AuthenticationRequired. Not retryable for the
		// same reason ReasonAgentInitTimeout is not: retrying cannot sign the
		// user in. (mapACPError is only reached from the event path; the
		// connection-error path translates the message itself.)
		reason = ReasonAuthRequired
	case -32800:
		reason = ReasonContextCancel // request cancelled
	}
	return StreamEvent{
		Type:        "error",
		Error:       fmt.Sprintf("ACP error %d: %s", code, message),
		Reason:      reason,
		ErrorCode:   code,
		ErrorSource: "agent",
	}
}

// forwardACPEvent sends a StreamEvent to the channel with non-blocking send.
// Used by ACP event mapping to avoid blocking the SDK's internal goroutine.
// Recovers from send-on-closed-channel: the ACP SDK's internal goroutines may
// outlive the channel close in ExecuteStream (e.g., on context cancellation),
// so a panic from sending to a closed channel is safe to ignore.
func forwardACPEvent(ch chan<- StreamEvent, event StreamEvent) {
	emitStreamEvent(ch, "acp", event)
}

// eventMux is the single destination for every event one ACP frame produces.
//
// It exists so the stream_seq stamp cannot be forgotten at one of the two dozen
// emit sites: they all call send, which numbers the event for the connection
// and then hands it to the same non-blocking channel path as before.
type eventMux struct {
	conn *ACPConn
	// emit is the destination. It is the stream channel for the plain path, and
	// the session's event pump when one is installed (see acp_pump.go): the
	// pump is what keeps a burst from dropping content, which used to leave the
	// same hole in the DB and on screen.
	emit func(StreamEvent)
}

// send numbers the event and forwards it.
func (m eventMux) send(ev StreamEvent) {
	if m.conn != nil {
		NumberStreamEventForSession(&ev, m.conn.clawbenchSID)
	}
	m.emit(ev)
}

// muxSend stamps the stream sequence (when a connection is known) and emits to
// the plain channel path.
func muxSend(ch chan<- StreamEvent, conn *ACPConn, ev StreamEvent) {
	if conn != nil {
		NumberStreamEventForSession(&ev, conn.clawbenchSID)
	}
	emitStreamEvent(ch, "acp", ev)
}

// reportCompactionToolCall emits the internal compact_detected signal when a
// tool call IS the agent compacting, and latches the connection so the same
// compaction is reported once.
//
// Called from BOTH the opening tool_call and every tool_call_update, because
// the latch is set only on confirmed delivery (tryForwardACPEvent): a drop on a
// full channel is retried by the next frame of the same tool call.
//
// The retry only actually works for claude: its tool_call_update frames repeat
// the identifying _meta (see isCompactionToolFrame). codex-acp sends exactly
// ONE update; without an AIR _meta it may carry neither title nor _meta, in
// which case codex is covered by the usage-drop path instead (19898 -> 4891).
func reportCompactionToolCall(conn *ACPConn, ch chan<- StreamEvent, meta map[string]any, title string) {
	if conn == nil || conn.compactReported.Load() {
		return
	}
	if !isCompactionToolFrame(meta, title) {
		return
	}
	if tryForwardACPEvent(ch, compactDetectedEvent("acp_tool")) {
		conn.noteCompactionReported()
		slog.Info("acp: compaction detected",
			slog.String("source", "acp_tool"),
			slog.String("clawbench_sid", conn.clawbenchSID))
	}
}

// derefStr returns the pointed-to string, or "" for nil. ACP models optional
// fields as pointers, so every caller that wants a plain string needs this.
func derefStr(s *string) string {
	if s == nil {
		return ""
	}
	return *s
}

// tryForwardACPEvent is forwardACPEvent with a delivery report: it returns true
// only when the event reached the channel. Callers that latch a one-shot signal
// use this so a drop on a full channel can be retried by a later event instead
// of losing the signal permanently.
func tryForwardACPEvent(ch chan<- StreamEvent, event StreamEvent) (delivered bool) {
	defer func() {
		// A send on a closed channel panics; treat that as "not delivered" so the
		// caller does not latch a signal that never arrived.
		if r := recover(); r != nil {
			delivered = false
		}
	}()
	select {
	case ch <- event:
		return true
	default:
		return false
	}
}

// enrichModelList attaches the CLI-discovered list and the resolved list to a
// model_list_update so the client can render either view without holding its own
// baseline.
//
// The connection's agent carries the CLI list that was discovered at startup or
// refresh time. When it is unavailable (no agent bound, or discovery produced
// nothing) the fields stay empty and the client falls back to Models.
func enrichModelList(conn *ACPConn, modelList *ModelListState) *ModelListState {
	if conn == nil || modelList == nil {
		return modelList
	}
	// Resolve through the registry rather than conn.Agent(): a refresh replaces
	// the whole Agents map with fresh pointers, so the pointer captured at
	// connection creation goes stale and would ship an outdated CLI list.
	agent := model.GetAgent(conn.AgentID())
	if agent == nil {
		agent = conn.Agent()
	}
	if agent == nil {
		return modelList
	}
	if enriched := EnrichModelListWith(agent, modelList); enriched != nil {
		return enriched
	}
	return modelList
}

// EnrichModelList attaches the CLI-discovered list and the resolved list to a
// model list state for the given agent, so every channel that ships model state
// (WS model_list_update, GET /api/agents, GET /api/ai/chat) delivers the same
// shape and the client can render either view without merging.
//
// Returns nil when the agent is unknown or has no CLI list to resolve against —
// callers then fall back to the raw ACP list rather than dropping the state.
func EnrichModelList(agentID string, modelList *ModelListState) *ModelListState {
	if modelList == nil {
		return nil
	}
	return EnrichModelListWith(model.GetAgent(agentID), modelList)
}

// EnrichModelListWith is EnrichModelList against an already-resolved agent.
// Exported so callers that hold an agent pointer (the ACP connection path) avoid
// a second map lookup.
func EnrichModelListWith(agent *model.Agent, modelList *ModelListState) *ModelListState {
	if agent == nil || modelList == nil {
		return nil
	}
	// A bound provider supplies models even when the agent's own discovery found
	// nothing (a freshly added ACP backend, or a CLI probe that failed). Bailing
	// out on an empty CLI list would ship no provider models over exactly the
	// channel the chat drawer reads.
	if len(agent.Models) == 0 && len(agent.ProviderPickerModels()) == 0 && !agent.BuiltinBackend {
		return nil
	}
	enriched := *modelList
	// Prices are attached here so every channel that ships this state over WS
	// (model_list_update, session bootstrap) carries them; see model.WithPrices.
	enriched.Models = model.WithPrices(modelList.Models)
	if agent.BuiltinBackend {
		// The built-in agent's list ALREADY spans every provider it can run, and
		// each entry names the provider it belongs to (issue #753). Merging the
		// bound provider's list into it would re-add bare ids with no provider,
		// and the client writes ResolvedModels straight onto the agent — the
		// drawer would then lose its provider headings the moment a session
		// opened. Ship the list as-is.
		if len(modelList.Models) == 0 {
			return nil
		}
		enriched.ResolvedModels = model.WithPrices(modelList.Models)
		return &enriched
	}
	// A bound provider's curated list IS the list. This state is what
	// GET /api/ai/chat and WS model_list_update ship, and the client writes
	// `resolvedModels` straight onto the agent — building it from the agent's own
	// discovery alone made a bound provider's models disappear from the chat
	// model drawer and could retire the session's model (issue #651).
	enriched.ResolvedModels = model.WithPrices(agent.ApplyProviderModels(
		model.ResolveModels(agent.Models, modelList.Models, modelList.CurrentModelID),
	))
	return &enriched
}

// MapACPSessionUpdateForTest exports mapACPSessionUpdate for use in handler-level
// tests that verify LoadSession replay parsing. Production code must not use this.
func MapACPSessionUpdateForTest(update acp.SessionUpdate, ch chan<- StreamEvent) {
	mapACPSessionUpdate(update, ch, nil, nil, nil)
}

// isReplayedTurnMeta reports whether a notification's _meta belongs to the
// previous, already-completed turn rather than the current one.
//
// CodeBuddy re-emits the tail of the previous turn when an ACP session is
// reused across prompts: both agent_message_chunk (stale text) and
// usage_update (stale trace identity) have been observed carrying the previous
// turn's requestId. Anything derived from that _meta would otherwise be
// attributed to the current turn.
//
// The comparison is against the SET of requestIds the previous turn was seen to
// use, not against one scalar. A CodeBuddy turn is not guaranteed a single
// requestId — every model generation / message group inside the turn gets its
// own — and the replay carries the turn's LAST id while the accumulator keeps
// the FIRST (first-wins merge). Comparing against a single value therefore
// missed the replay entirely and let the stale text through; production
// incident fffc1395 showed the new reply prefixed by the previous message's
// full conclusion. See ACPConn.lastCompletedRequestIDs.
//
// Which backends can be compared across turns is the backend's own fact, so it
// is asked of the registered hook (ACPBehavior.IsReplayedTurnMeta) rather than
// decided from an id here: other backends' requestIds are not comparable, and
// their genuine chunks could share an id with the baseline. Safe to call from
// the ACP notification goroutine — it only reads immutable fields and takes
// metaMu.
func isReplayedTurnMeta(conn *ACPConn, backendID string, meta map[string]any) bool {
	if conn == nil || len(meta) == 0 {
		return false
	}
	b := acpBehavior(backendID)
	if b == nil || b.IsReplayedTurnMeta == nil {
		return false
	}
	return b.IsReplayedTurnMeta(conn, meta)
}
