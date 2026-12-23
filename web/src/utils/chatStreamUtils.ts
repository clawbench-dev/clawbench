/**
 * Pure functions and constants extracted from useChatStream composable.
 * These have no Vue reactivity dependencies and can be tested in isolation.
 *
 * Queued messages are NOT part of this array: they live in the separate queue
 * store (useMessageQueue) until the backend materializes them into
 * chat_history. This array holds conversation messages only, which is why
 * ordering is a plain DB-id sort and no reply anchor is needed.
 */

// ── Core chat types ──

import type { FileEntry } from '@/utils/fileAttachmentUtils'
import { extractPlainText } from '@/utils/userMsgIndexUtils'
import { TOOL_STATUS_INTERRUPTED } from '@/utils/toolStatus'
import { extractAskMatches, stripAskMatches } from '@/utils/askQuestion'

/** A content block within a chat message (text, thinking, tool_use, error, warning). */
export interface ContentBlock {
  type: string
  text?: string
  name?: string
  id?: string
  done?: boolean
  /**
   * Stable backend id for a thinking block. Its full text lives in the
   * `chat_thinking` table; the block in the content row is a slim marker that
   * lazy-loads the text. Also the v-for key, so a marker keeps its DOM across
   * the done transition.
   */
  think_id?: string
  /**
   * Set on a thinking slim marker whose block is STILL STREAMING: the text so
   * far is in `chat_thinking`, more deltas are coming. The frontend lazy-loads
   * that prefix and keeps appending live deltas into the same block, instead of
   * treating the marker as a finished (empty) chip. Only ever set on a
   * streaming row; the backend clears it on finalize.
   */
  in_progress?: boolean
  status?: string
  input?: Record<string, unknown>
  output?: string
  summary?: string
  /**
   * A tool call that is announced (its command / file is known) but has NOT
   * started: it waits for an earlier call of the same batch to finish. Only the
   * built-in agent reports this, because only it knows the batch order. The card
   * paints it as waiting — a spinner on a card that is not running made a
   * sequential batch look like several tools running at once.
   */
  queued?: boolean
  display_name?: string
  file_path?: string
  duration_ms?: number
  _key?: string
  reason?: string
  error_code?: number
  http_status?: number
  error_source?: string
  /**
   * The agent's own failure reason when the structured code alone is
   * uninformative — CodeBuddy reports -32603 for every internal failure and
   * puts the real cause here (e.g. "Bad substitution: o.gaps.join").
   */
  error_detail?: string
  /**
   * The one-off sign-in command for an `auth_required` failure (e.g.
   * "cmdc login"). Structured rather than scraped out of the localized message
   * so the banner can offer a working "copy the command" action — re-auth is
   * the ONLY fix for this reason, and a "reset session" button (which recycles
   * the connection) can never succeed.
   */
  login_cmd?: string
  /**
   * Backend-declared, human-readable sign-in instruction carried on the same
   * `auth_required` block (e.g. "运行 claude 登录"). Unlike login_cmd it is
   * prose, not necessarily a shell command.
   */
  login_hint?: string
  /**
   * Backend id of the agent that produced an `auth_required` banner (e.g.
   * "doubao"). The in-app sign-in is keyed by backend because the CLI account
   * is per machine, not per agent.
   */
  backend?: string
  /**
   * True when that backend can be signed in from the app (QR image) instead of
   * only by running `login_cmd` in a terminal.
   */
  login_qr?: boolean
  /**
   * Parent Agent tool-call id when this block was produced by a sub-agent
   * spawned by that Agent call; empty/undefined for top-level content. Used to
   * group a sub-agent's thinking/text/tool_use under its parent Agent card.
   */
  parent_tool_call_id?: string
  /** Agent Team member that produced this block (wire memberEvent). */
  member_name?: string
  /** Member display colour (wire name, e.g. "blue") for the timeline accent. */
  member_color?: string
  [key: string]: unknown
}

/** A chat message in the messages array. */
export interface ChatMessage {
  role: 'user' | 'assistant' | 'system'
  id: string | number
  content: string
  blocks?: ContentBlock[]
  metadata?: Record<string, unknown>
  cancelled?: boolean
  /** One group member's speech the user stopped on purpose (「停止该成员发言」).
   *  Rendered as its own badge, never as `cancelled`. */
  stopped?: boolean
  streaming?: boolean
  backend?: string
  /**
   * Speaker's group-member session row id (group chats only; empty otherwise).
   * NOT a real agent id — resolve it against the group member list to render
   * the speaker's avatar/name. Mirrors backend chat_history.agent_id.
   */
  agentId?: string
  /**
   * True when this user message was injected into the RUNNING assistant reply
   * (mid-turn steering) and MERGED into it rather than splitting it — claude
   * and codex emit no correlation echo, so the bubble lands after the
   * still-streaming reply with nothing following it. The bubble renders a
   * "回复已并入上一轮" hint so it does not read as "sent but ignored". Mirrors
   * backend chat_history.injected (false for CodeBuddy, which splits the reply).
   */
  injected?: boolean
  /** Producer of a non-user-typed message: 'scheduled' for an in-chat task run
   *  posted into this conversation. Mirrors backend chat_history.source. */
  source?: string
  /**
   * The backend handed this bubble the turn's FINAL content (the
   * `final_blocks` event, emitted right after Finalize). Set on the live object
   * so the loadHistory that follows adopts identity/metadata but does NOT
   * reconcile its blocks against the DB row by text comparison — the two are
   * the same content by construction, and the comparison is what rendered a
   * reply twice when their shapes differed (raw ask-question spans live vs
   * converted blocks in the DB). Cleared by that same rebuild.
   */
  _blocksFinal?: boolean
  createdAt?: string
  files?: FileEntry[]
  /**
   * Client-side monotonic sequence for messages not yet backed by a DB row
   * (optimistic sends, streaming placeholders, cross-device remotes). Used by
   * sortMessages() to keep them ordered among themselves and after every
   * DB-backed message. Never used for DB-backed messages (their numeric `id`
   * is the authoritative ordering key).
   */
  seq?: number
  /**
   * Correlation key for the in-flight direct-send guard ONLY (see
   * trackInFlightSend). A directly-sent message's optimistic bubble is pushed
   * with its string pending id as `id`, then adopts the numeric DB id from the
   * POST response — this field preserves that string id so the guard can still
   * recognise the bubble afterwards.
   *
   * It is deliberately NOT an ordering anchor: ordering is by DB id, because a
   * queued message is materialized into chat_history only at dequeue time.
   */
  queueId?: string
  [key: string]: unknown
}

/** SSE event data for content events */
export interface ContentEventData {
  content?: string
  /** Parent Agent tool-call id when this content belongs to a sub-agent. */
  parent_tool_call_id?: string
  /** Agent Team member that produced this block (wire memberEvent). */
  member_name?: string
  /** Member display colour (wire name, e.g. "blue") for the timeline accent. */
  member_color?: string
}

/** Extract the textual content of a message: blocks' text concat, else content. */
export function messageText(m: ChatMessage): string {
  if (Array.isArray(m.blocks)) {
    const texts = m.blocks
      .filter((b) => (b.type === 'text' || b.type === 'warning') && typeof (b as { text?: unknown }).text === 'string')
      .map((b) => (b as { text: string }).text)
    if (texts.length > 0) return texts.join('')
  }
  const c = typeof m.content === 'string' ? m.content : ''
  if (c.trim().startsWith('{') || c.trim().startsWith('[')) {
    // Backend stores message content as JSON in several shapes: a blocks blob,
    // a bare content array, or an ACP notification wrapper (historical dirty
    // data / sync replay). Use the unified extractor so a literal JSON string
    // never leaks into content matching, which would break equality checks
    // against already-unwrapped bubbles.
    const text = extractPlainText(c)
    if (text) return text
    // Recognized wrapper with no text → normalize to empty so matches can
    // succeed; unrecognized JSON falls through to raw content.
    return isJsonContent(c) ? '' : c
  }
  return c
}

/** Whether the content string is valid JSON (recognized or not). */
function isJsonContent(c: string): boolean {
  const trimmed = c.trim()
  if (!trimmed.startsWith('{') && !trimmed.startsWith('[')) return false
  try {
    JSON.parse(trimmed)
    return true
  } catch {
    return false
  }
}

/** SSE event data for thinking events */
export interface ThinkingEventData {
  text?: string
  /**
   * The block's stable identity, minted by the backend when the block opens.
   * Carried on every delta of the block. Absent when the server predates this
   * field, in which case the block gets its id later from a DB snapshot.
   */
  think_id?: string
  /** Parent Agent tool-call id when this thinking belongs to a sub-agent. */
  parent_tool_call_id?: string
  /** Agent Team member that produced this block (wire memberEvent). */
  member_name?: string
  /** Member display colour (wire name, e.g. "blue") for the timeline accent. */
  member_color?: string
}

/** SSE event data for tool_use/tool_result events */
export interface ToolUseEventData {
  id?: string
  name?: string
  input?: Record<string, unknown>
  done?: boolean
  status?: string
  /** Announced but not started — see ContentBlock.queued. */
  queued?: boolean
  summary?: string
  display_name?: string
  file_path?: string
  duration_ms?: number
  /** Parent Agent tool-call id when this tool call belongs to a sub-agent. */
  parent_tool_call_id?: string
  /** Agent Team member that produced this block (wire memberEvent). */
  member_name?: string
  /** Member display colour (wire name, e.g. "blue") for the timeline accent. */
  member_color?: string
}

/** Chat stream event data via WebSocket */
export interface ChatStreamEventData {
  session_id: string
  event_type: string
  payload: Record<string, unknown>
  /**
   * The chat_history row id this event belongs to, stamped by the backend on
   * every event of a turn (absent/0 when the event has no owning row). Routes
   * block-level events to the correct bubble under concurrent streams.
   */
  message_id?: number
  /**
   * The event's place in this session's stream (server-side stream_seq).
   * Numbers are contiguous unless the server lost a stretch; `eventSeqGap`
   * decides which jumps mean a loss.
   */
  stream_seq?: number
}

/** Queue event data (queue_drain / queue_inject). */
export interface QueueEventData {
  queueId?: string
  sessionId?: string
  messageId?: number
}

/** Error event data */
export interface ErrorEventData {
  reason?: string
  error?: string
  error_code?: number
  http_status?: number
  error_source?: string
  error_detail?: string
  login_cmd?: string
  login_hint?: string
  backend?: string
  login_qr?: boolean
}

/**
 * Detect garbage output values that come from intermediate ACP ToolCallUpdate
 * events (e.g., a lone "}" from partial JSON streaming). Real tool output
 * from completed tools is always meaningful — at least a few words long.
 */
function isGarbageOutput(output: string | undefined): boolean {
  if (!output) return false
  const trimmed = output.trim()
  // Single character or just braces/brackets — not meaningful output
  if (trimmed.length <= 1) return true
  // Very short strings that are just JSON delimiters
  if (/^[{}[\],:]+$/.test(trimmed)) return true
  return false
}

/**
 * Tool names that modify files on disk, in lowercase.
 *
 * There is NO system-wide normalization of tool names: each backend reports
 * whatever its own CLI/ACP agent sends. Measured across the 19 backends, the
 * same operation arrives as `Write`, `write`, `write_file`, or even a whole
 * title sentence — so any exact comparison here silently misses those cases.
 * Always go through isFileModifyingTool() instead of matching names by hand.
 */
export const FILE_MODIFYING_TOOLS = new Set(['write', 'edit'])

/**
 * Whether a tool name means "this call creates or modifies a file".
 *
 * Case-insensitive on purpose: the builtin agent's in-process tools are the
 * bare lowercase `write`/`edit`, while ACP backends mostly report PascalCase.
 * Both must count, or the file-changes banner and the file-preview refresh
 * are silently skipped for one family of backends.
 */
export function isFileModifyingTool(name?: string | null): boolean {
  if (!name) return false
  return FILE_MODIFYING_TOOLS.has(name.toLowerCase())
}

/**
 * Whether a tool name denotes the PermissionApproval card (case-insensitive).
 *
 * The card is recognised by name in several places (this cleanup, the
 * accumulator's CloseUnfinishedTools); an exact comparison would treat a
 * lowercase report as an ordinary tool and paint a green check on a card that
 * was never approved.
 */
export function isPermissionApprovalTool(name?: string | null): boolean {
  return (name || '').toLowerCase() === 'permissionapproval'
}

/**
 * Close a tool block whose result this view will never see, marking it
 * `interrupted` instead of pretending it succeeded.
 *
 * Every caller has stopped waiting for the same reason — the turn ended, the
 * reply was split at a mid-turn injection, the tool went silent past the stall
 * watchdog, or this view navigated away — and a green check on a tool nobody
 * watched finish is exactly what made the transcript claim 已完成 while the
 * detail drawer still said 执行中. A real tool_result arriving later overwrites
 * both fields, so stamping this optimistically is safe.
 *
 * PermissionApproval is exempt: its card reads `done` as "approved", and none of
 * these paths approved anything.
 */
export function closeToolAsInterrupted<T extends object>(block: T): void {
  const b = block as T & { type?: string; name?: string; done?: boolean; status?: string; output?: string }
  if (b.type !== 'tool_use' || isPermissionApprovalTool(b.name)) return
  b.done = true
  if (!b.status) b.status = TOOL_STATUS_INTERRUPTED
  if (isGarbageOutput(b.output)) b.output = ''
}

/**
 * Tool names that spawn a sub-agent. Their calls run for minutes inside a child
 * session and legitimately outlive the generic 30s tool watchdog, so any
 * "mark unfinished tools as done" cleanup must exempt them — otherwise the
 * sub-agent pill shows its finished check while it is still working.
 */
export const SUBAGENT_TOOL_NAMES = new Set(['task', 'agent', 'subagent', 'sub agent', 'sub-agent'])

/** Whether a tool name denotes a sub-agent call (case-insensitive). */
export function isSubagentToolName(name?: string): boolean {
  return !!name && SUBAGENT_TOOL_NAMES.has(name.toLowerCase())
}

/**
 * Whether a tool name denotes the native AskUserQuestion card.
 *
 * It is the ONE tool that never receives a tool_result: the answer travels back
 * as a chat message, so the agent never reports completion for the call itself
 * and its block stays `done: false` for the rest of the turn. Every other tool
 * either reports a result or is closed by the turn's terminal path — silence
 * from those is NOT evidence that they stopped (see useChatStream's tool_use
 * handler), which is why only this one gets a fallback.
 */
export function isAskQuestionTool(name?: string): boolean {
  return (name || '').toLowerCase() === 'askuserquestion'
}

/**
 * Whether a tool block is a live ACP elicitation (`elicitation/create`).
 *
 * Such a block renders as the AskUserQuestion card and the agent BLOCKS on the
 * RPC until the user answers it. Its `done` therefore means "answered / expired",
 * never "the tool went silent" — so the generic 30s tool watchdog must leave it
 * alone. Marking it done flipped the card to its read-only form, every option
 * click was dropped, and the agent sat blocked until the server's 30-minute
 * timeout (issue #676).
 */
export function isElicitationRequest(input?: unknown): boolean {
  const id = (input as { elicitationId?: unknown } | null | undefined)?.elicitationId
  return typeof id === 'string' && id !== ''
}

/**
 * A single created/modified file along with the Write/Edit tool call IDs that
 * produced it. toolIds let the drill-down view fetch the diff content on
 * demand from the tool-call API (blocks in loaded/summary view are slim and
 * carry no input).
 */
export interface FileChange {
  path: string
  toolIds: string[]
}

/**
 * Extract file changes (created/modified) from tool_use blocks.
 * Write → created, Edit → modified. Deduplicates by file path.
 * Only considers blocks where done=true. For each file, collects the tool call
 * IDs so the diff drill-down can fetch content on demand.
 */
export function extractFileChanges(blocks: ContentBlock[]): { created: FileChange[]; modified: FileChange[] } {
  const created = new Map<string, FileChange>()
  const modified = new Map<string, FileChange>()
  for (const block of blocks) {
    if (block.type !== 'tool_use' || !block.done) continue
    const filePath = (block.file_path || (block.input as Record<string, unknown>)?.file_path) as string | undefined
    if (!filePath) continue
    // 'write'/'Write' → created, 'edit'/'Edit' → modified; case-insensitive
    // because backends do not agree on casing (see isFileModifyingTool).
    const lower = (block.name || '').toLowerCase()
    const map = lower === 'write' ? created : lower === 'edit' ? modified : null
    if (!map) continue
    let fc = map.get(filePath)
    if (!fc) {
      fc = { path: filePath, toolIds: [] }
      map.set(filePath, fc)
    }
    if (block.id && !fc.toolIds.includes(block.id)) fc.toolIds.push(block.id)
  }
  return { created: [...created.values()], modified: [...modified.values()] }
}

/**
 * Find the most recent block of a given type by searching backward.
 * tool_use blocks act as natural boundaries — text/thinking after a tool_use
 * should not be merged with text/thinking before it.
 */
export function findLastBlockOfType(blocks: ContentBlock[], type: string): ContentBlock | undefined {
  for (let i = blocks.length - 1; i >= 0; i--) {
    if (blocks[i].type === type) return blocks[i]
    // tool_use blocks are natural boundaries — don't merge across them
    if (blocks[i].type === 'tool_use') return undefined
  }
  return undefined
}

/**
 * Clean up streaming state for the current assistant message.
 * Marks all unfinished tool_use blocks as done, removes streaming flag.
 * Returns the streaming message if found (for caller to do further processing).
 */
export function forceCleanupStreamingState(
  messages: ChatMessage[],
  callbacks: {
    onRenderNeeded: (forceFull?: boolean) => void
    onExtractScheduledTasks?: (msgs: ChatMessage[]) => void
  },
  // Optional owning row id. When set, only THAT streaming message is finalized
  // (needed under concurrent streams: a sibling's finalize must not close the
  // wrong bubble). Absent ⇒ the FIRST streaming message (legacy behavior), so a
  // caller looping "clean up every streaming bubble" always makes progress.
  targetMessageId?: number,
  options?: {
    /**
     * Whether THIS client holds the turn's COMPLETE output.
     *
     * Default true — correct for the terminal stream handlers (done / error /
     * cancelled), which run when the terminal event reached this client.
     *
     * MUST be false on the "recover from a missed terminal event" paths: the
     * safety net in useChatSession and runReload's "no longer running" branch.
     * Those run precisely because the client was NOT subscribed while the turn
     * finished, so the bubble holds a stale prefix cut at whatever arrived
     * last — and claiming completeness makes rebuildFromDb keep that prefix
     * instead of the authoritative DB row. When the row was summarized (its
     * content replaced by `{"blocks":[]}`), the non-empty stale prefix then
     * suppressed BOTH the summary and the lazy-original fetch, so the reply
     * rendered truncated at a tool call until a session switch rebuilt the
     * array from the DB.
     */
    holdsCompleteTurn?: boolean
  },
): ChatMessage | undefined {
  const holdsCompleteTurn = options?.holdsCompleteTurn !== false
  const streamingMsg = targetMessageId
    ? resolveStreamingMsg(messages, targetMessageId)
    : messages.find((m) => m.role === 'assistant' && m.streaming)
  if (streamingMsg) {
    const hasContent = streamingMsg.content || (streamingMsg.blocks && streamingMsg.blocks.length > 0)
    delete streamingMsg.streaming
    // Mark the bubble as finalized BY THIS CLIENT. The terminal handlers
    // (done/error/cancelled) call this and only THEN loadHistory, so the
    // snapshot that follows describes the SAME turn whose full output this
    // object already holds. rebuildFromDb uses the flag to tell that apart
    // from a stale pre-disconnect prefix (which must yield to the DB row).
    if (holdsCompleteTurn) streamingMsg._finalizedLocally = true
    else delete streamingMsg._finalizedLocally
    // Mark all unfinished tool_use blocks as interrupted so the spinner stops
    // without claiming a success. Exception: PermissionApproval blocks require
    // user interaction — marking them done without a real result makes the card
    // appear "Approved" when it's actually stuck (no user response received).
    if (streamingMsg.blocks) {
      for (const block of streamingMsg.blocks) {
        if (block.type === 'tool_use') closeToolAsInterrupted(block)
        // Close out any thinking block still marked streaming. `thinking_done`
        // is NOT guaranteed per block (a turn ending on reasoning never gets
        // one) and is never re-delivered to a client that was unsubscribed when
        // it fired — so a block that adopted an in_progress marker before a
        // session switch would spin for the rest of the session. The turn is
        // over here, so the reasoning is over too: dropping in_progress also
        // lets the auto-load watcher take its `done && provisional` refetch
        // path instead of looping on the in_progress branch.
        if (block.type === 'thinking') {
          if (!block.done) block.done = true
          delete block.in_progress
        }
      }
    }
    // Extract tasks from the just-finished message
    // (this path doesn't go through loadHistory, so we must call it explicitly)
    callbacks.onExtractScheduledTasks?.(messages)

    // If the streaming message received no content at all (e.g. network lost
    // before any SSE event arrived), remove it entirely so the user doesn't
    // see an empty AI reply bubble.
    if (!hasContent) {
      const idx = messages.indexOf(streamingMsg)
      if (idx !== -1) messages.splice(idx, 1)
    }
  }
  callbacks.onRenderNeeded(true)
  return streamingMsg
}

/**
 * Find the current streaming assistant message in the messages array.
 * Replaces the old closure-captured streamingMsg variable — this lookup
 * is always fresh and never goes stale after loadHistory replaces the array.
 */
export function findStreamingMsg(messages: ChatMessage[]): ChatMessage | undefined {
  return messages.find((m) => m.role === 'assistant' && m.streaming)
}

/**
 * Resolve the target streaming assistant message for a block-level event.
 *
 * When the backend stamps a `messageId` (every content/thinking/tool event of a
 * turn carries one), the message with that id is authoritative — this is what
 * lets several concurrent streams on one timeline (parallel group speaking)
 * each route to their OWN bubble. Without it the only option was "the single
 * streaming message", which cross-talks the moment there are two.
 *
 * `messageId` is optional so an older backend (or an event with no owning row)
 * falls back to the legacy single-stream resolution.
 */
export function resolveStreamingMsg(messages: ChatMessage[], messageId?: number): ChatMessage | undefined {
  if (messageId) {
    const byId = messages.find(
      (m) => m.role === 'assistant' && m.streaming && String(m.id) === String(messageId),
    )
    if (byId) return byId
    // A stamped id that matches no STREAMING message resolves to NOTHING. We do
    // NOT fall back to a different streaming bubble: that bubble is a sibling
    // stream, and routing this event to it is exactly the cross-talk this
    // function exists to prevent (e.g. a late/replayed finalize for an
    // already-finalized row would otherwise close a live sibling). The caller
    // treats `undefined` as "no target", same as before the id was stamped.
    return undefined
  }
  // No id: legacy single-stream resolution. Unambiguous only when exactly one
  // stream is live; with several we cannot know the target, so give up.
  const streaming = messages.filter((m) => m.role === 'assistant' && m.streaming)
  return streaming.length === 1 ? streaming[0] : undefined
}

/**
 * Generate a unique temporary ID for a drain-pushed user message.
 * Format: `drain-{timestamp}-{randomSuffix}`
 *
 * These IDs are:
 * - Stable: never change after creation
 * - Unique: never collide (timestamp + random suffix)
 * - Distinguishable: `drain-` prefix separates them from DB IDs (integers)
 *   and optimistic push IDs (`local-` prefix)
 * - Self-cleaning: loadHistory replaces messages.value with DB-loaded
 *   messages (numeric IDs), automatically removing drain IDs
 */
export function generateDrainId(): string {
  return `drain-${Date.now()}-${Math.random().toString(36).slice(2, 8)}`
}

let seqCounter = 0

/**
 * Allocate the next client-side monotonic sequence number.
 * Transient messages (pending/streaming/string-id) use this to keep a stable
 * relative order that always sorts AFTER every DB-backed message.
 */
export function nextClientSeq(): number {
  seqCounter += 1
  return seqCounter
}

/**
 * In-flight direct-send queueIds.
 *
 * A DIRECT-send POST (`/api/ai/chat`, idle session) persists its row and returns
 * quickly, but a loadHistory GET that was already in flight BEFORE the POST
 * committed (e.g. the `done`-triggered reload of the previous turn, or a slow
 * panel-open load) can return a DB snapshot that predates the new row. When
 * rebuildFromDb applies that stale snapshot it drops the just-pushed optimistic
 * bubble as "transient without a DB row", and nothing ever re-creates it (the
 * user_message self-echo only adopts an EXISTING bubble) — the user's own
 * message vanishes from the list until the next forced reload.
 *
 * While a queueId is tracked here, rebuildFromDb treats a matching transient
 * user bubble that has no DB row in the snapshot as "still being persisted",
 * NOT as a stale duplicate, and keeps it. The entry is cleared as soon as a
 * db_load snapshot actually contains the row (marking the send fully acked and
 * any pre-commit GET settled), or explicitly by the caller on failure.
 */
const inFlightDirectSends = new Set<string>()

/** Mark a direct-send queueId as in-flight (POST started, row not yet acked). */
export function trackInFlightSend(queueId: string): void {
  if (queueId) inFlightDirectSends.add(queueId)
}

/** Stop tracking a direct-send queueId (row observed in a db_load, or failure). */
export function untrackInFlightSend(queueId: string): void {
  if (queueId) inFlightDirectSends.delete(queueId)
}

/** Whether a direct-send with this queueId is still awaiting DB acknowledgment. */
export function isInFlightSend(queueId?: string): boolean {
  return !!queueId && inFlightDirectSends.has(queueId)
}

/** Test hook: clear the registry (imported by unit tests via before/afterEach). */
export function resetInFlightSendsForTest(): void {
  inFlightDirectSends.clear()
}

/**
 * Base offset for transient messages, high enough that every transient message
 * sorts after any plausible DB auto-increment id.
 */
const TRANSIENT_BASE = Number.MAX_SAFE_INTEGER / 4

/**
 * Numeric sort value for a message.
 *
 * - DB-backed (numeric id): the id itself — INCLUDING a still-streaming
 *   placeholder once it has adopted its DB row id. The row's id is its real
 *   conversational position (the question row was materialized before the
 *   reply), so a streaming reply must sort at its id, not float to the end.
 *   Floating it would push a reply below questions materialized AFTER it
 *   (e.g. a drained message's row) — the "reply appears below the next
 *   question" ordering bug.
 * - Transient (string id: optimistic send, or a streaming placeholder that has
 *   not yet learned its DB id): TRANSIENT_BASE + seq, ordering purely by send
 *   order and after every DB-backed message.
 *
 * A queued message is not in this array at all (it lives in the queue store
 * until dequeued), so no queueId handling is needed.
 */
export function messageSortValue(m: ChatMessage): number {
  const isLive = typeof m.id !== 'number'
  if (!isLive) return m.id as number
  return TRANSIENT_BASE + (m.seq ?? 0)
}

/**
 * Always-stable message ordering — sorts `messages` in place.
 *
 * The DB (auto-increment `id` ASC) is the single source of truth for order,
 * and it is now genuinely conversational order: a queued message is
 * materialized into chat_history only when it is dequeued, so its id always
 * precedes the reply it produces. Transient messages sort after all DB-backed
 * messages. Array.prototype.sort is stable (ES2019+), so equal-key messages
 * keep their existing relative order.
 *
 * Callers must ONLY ever PUSH new messages (never splice by heuristic index),
 * then call this to restore order.
 */
export function sortMessages(messages: ChatMessage[]): void {
  messages.sort((a, b) => messageSortValue(a) - messageSortValue(b))
}

/**
 * Finalize the current streaming assistant message in place — WITHOUT deleting
 * it, even if it appears empty. This prevents v-for key shifts from
 * index-based keys when the next turn's placeholder is pushed.
 *
 * Called when a queued message starts its own turn (queue_drain): the reply
 * that was streaming is now a finished message, and the new turn's placeholder
 * is created by the following stream_start.
 */
export function finalizeStreamingForDrain(
  messages: ChatMessage[],
  callbacks: {
    onExtractScheduledTasks?: (msgs: ChatMessage[]) => void
  } = {},
): void {
  const streamingMsg = messages.find((m) => m.role === 'assistant' && m.streaming)
  if (!streamingMsg) return
  delete streamingMsg.streaming
  if (streamingMsg.blocks) {
    // The reply this turn produced is complete; a tool still open in it will
    // never get its result (the next queued message starts a new turn).
    for (const block of streamingMsg.blocks) {
      if (block.type === 'tool_use') closeToolAsInterrupted(block)
    }
  }
  callbacks.onExtractScheduledTasks?.(messages)
}

/**
 * Determine whether a failed tool call detail fetch should be retried.
 *
 * During streaming, tool call data may not yet be persisted to the DB (404),
 * or the msgId may point to a stale message. Instead of showing an error
 * immediately, we retry up to maxRetries times with a short delay.
 *
 * Pure function — no Vue reactivity dependencies.
 */
export function shouldRetryToolFetch(
  httpStatus: number,
  retryCount: number,
  overlayOpen: boolean,
  maxRetries: number = 3,
): boolean {
  return httpStatus === 404 && retryCount < maxRetries && overlayOpen
}

/**
 * Resolve the effective message ID for a tool detail fetch retry.
 *
 * After loadHistory replaces the messages array, the live block may have
 * a different (correct) msgId. If the live block is found, use the overlay's
 * current msgId; otherwise fall back to the original msgId.
 *
 * Pure function — no Vue reactivity dependencies.
 */
export function resolveEffectiveMsgId(
  liveBlock: ContentBlock | undefined,
  overlayMsgId: number | string | undefined,
  originalMsgId: number | string,
): number | string {
  return liveBlock ? (overlayMsgId ?? originalMsgId) : originalMsgId
}

// ─────────────────────────────────────────────────────────────
// chatMessageReducer — single write channel for the messages array.
//
// Every mutation of the chat message list (optimistic pushes, WS events,
// loadHistory DB merges, enqueue/cancel) flows through this pure reducer.
// Components and composables only collect events and dispatch(action); they
// never touch the array directly. This eliminates the multi-writer races that
// previously corrupted streaming state (a loadHistory full-replace wiping
// optimistic bubbles / streaming placeholders, queue_drain failing to match a
// bubble that was replaced by its DB row, etc.).
//
// The reducer is a pure function (state, action) => state: fully unit-testable
// by feeding action sequences and asserting the resulting array.
// ─────────────────────────────────────────────────────────────

/** Action that mutates the chat message list. */
export type ChatMessageAction =
  // ── Optimistic / structural ──
  | { type: 'optimistic_push'; msg: ChatMessage }
  | { type: 'optimistic_remove'; id: string | number }
  | { type: 'optimistic_remove_content'; content: string }
  | { type: 'optimistic_adopt_id'; id: string | number; dbId: number }
  | { type: 'stream_placeholder'; msg: ChatMessage }
  | { type: 'clear' }
  | { type: 'prepend_older'; olderMsgs: ChatMessage[] }
  // ── WS structural events ──
  | { type: 'ws_stream_start'; messageId: number; speakerId?: string }
  | { type: 'ws_stream_split'; messageId: number }
  // A queued message started its own turn: the reply that was streaming is now
  // complete (the backend only emits `done` when the whole drain loop exits).
  | { type: 'ws_queue_drain' }
  | { type: 'ws_user_message'; data: { messageId?: number; content?: string; files?: FileEntry[]; senderClientId?: string; queueId?: string; backend?: string; injected?: boolean; source?: string } }
  // A role='system' timeline row (group membership change) written by the
  // backend. Deduped by DB id so a duplicate delivery renders once.
  | { type: 'ws_system_message'; data: { messageId?: number; content?: string } }
  | { type: 'ws_error'; messageId?: number; text: string; reason?: string; errorCode?: number; httpStatus?: number; errorSource?: string; errorDetail?: string; loginCmd?: string; loginHint?: string; backend?: string; loginQR?: boolean }
  | { type: 'stream_finalize'; messageId?: number }
  // The turn's authoritative final content, sent by the backend right after it
  // persisted the row and before the terminal event. Adopt it wholesale.
  | { type: 'ws_final_blocks'; messageId?: number; blocks: ContentBlock[] }
  // ── WS block-level (in-place blocks mutation, same array reference) ──
  // Each carries an optional `messageId` (the backend-stamped owning row) so it
  // can be routed to the correct bubble under concurrent streams. Absent ⇒
  // legacy single-stream resolution.
  | { type: 'ws_content'; text: string; messageId?: number; parentToolCallId?: string; memberName?: string; memberColor?: string }
  | { type: 'ws_thinking'; text: string; messageId?: number; key?: string; thinkId?: string; parentToolCallId?: string; memberName?: string; memberColor?: string }
  | { type: 'ws_thinking_done'; messageId?: number; parentToolCallId?: string }
  | { type: 'ws_content_reset'; messageId?: number }
  | { type: 'ws_tool_use'; messageId?: number; data: ToolUseEventData }
  | { type: 'ws_tool_result'; messageId?: number; data: ToolUseEventData }
  | { type: 'ws_metadata'; messageId?: number; metadata: Record<string, unknown> }
  | { type: 'ws_warning'; messageId?: number; text: string; reason?: string; errorCode?: number; httpStatus?: number; errorSource?: string; errorDetail?: string; loginCmd?: string; loginHint?: string; backend?: string; loginQR?: boolean }
  // ── DB rebuild (loadHistory) ──
  // `sessionRunning` lets the rebuild distinguish a stale snapshot (fetched
  // before the backend committed the streaming row) from real convergence —
  // see rebuildFromDb.
  | { type: 'db_load'; dbMessages: ChatMessage[]; sessionRunning?: boolean }

/**
 * Adopt a late-arriving Agent Team attribution onto an existing block.
 *
 * Mirrors the backend's `fillMemberAttribution`: empty fields are filled, a
 * known value is never overwritten (a block's member never changes, and frames
 * for different members interleave on the wire).
 */
function fillMemberAttribution(block: ContentBlock, member?: string, color?: string): void {
  if (!block) return
  if (!block.member_name && member) block.member_name = member
  if (!block.member_color && color) block.member_color = color
}

function findBlockByTypeBackward(blocks: ContentBlock[], type: string, parent?: string): ContentBlock | undefined {
  const wantParent = parent || ''
  for (let i = blocks.length - 1; i >= 0; i--) {
    // Blocks of another parent (a different sub-agent, or top-level) are
    // stepped over, not treated as a boundary: concurrent sub-agents interleave
    // their deltas, so agent A's next delta is normally separated from A's own
    // previous block by several of agent B's blocks. Returning early here
    // fragmented one continuous thought into one block per interleaved run.
    if ((blocks[i].parent_tool_call_id || '') !== wantParent) continue
    if (blocks[i].type === type) return blocks[i]
    if (blocks[i].type === 'tool_use') return undefined
  }
  return undefined
}

/** Concatenated text of the text blocks in an array, in order. */
function joinTextBlocks(blocks: ContentBlock[]): string {
  return blocks
    .filter((b) => b.type === 'text' && typeof b.text === 'string')
    .map((b) => b.text as string)
    .join('')
}

/**
 * The text as Finalize leaves it, for containment comparisons only.
 *
 * Finalize turns a `<clawbench-ask-question>` text block into an
 * AskUserQuestion tool block: the tag span is removed from the stored text and
 * the rest is TrimSpace'd. The live bubble keeps the RAW tag, so comparing the
 * two verbatim says "unrelated" whenever a tag sits anywhere but the very end of
 * the reply — a message with two ask cards puts the first tag in the middle of
 * the joined text. mergeStreamBlocks then found no overlap, fell through to the
 * "DB prefix is a genuine prefix" branch and PREPENDED the whole DB copy on top
 * of the live one: the reply rendered twice, which reads as "the text before the
 * card is repeated after it" (msg 76392).
 *
 * Strip the spans the same way the backend does (parsed span → gone, unparsed →
 * its inner text) and drop all whitespace, so both sides describe the same
 * reply: removing a span leaves the newlines that surrounded it behind on the
 * live side, while the DB's per-block TrimSpace has already eaten them. The raw
 * text is still what gets rendered and what the seam trim operates on.
 */
function comparableReplyText(text: string): string {
  const stripped = text.includes('<clawbench-ask-question')
    ? stripAskMatches(text, extractAskMatches(text))
    : text
  return stripped.replace(/\s+/g, '')
}

/**
 * Find the thinking block a delta belongs to, and report whether it may be
 * extended.
 *
 * The wire id is the authority: the backend mints one think_id per block and
 * sends it on every delta of that block, so a block carrying this id IS the
 * target wherever it sits in the array.
 *
 * A positional scan alone is not enough, and the difference is exactly the
 * reported "top thinking block frozen forever": the array can hold a finished
 * `tool_use` AFTER the live thinking block (mergeStreamBlocks splices DB blocks
 * in; a sub-agent's tool_use is interleaved on the raw wire). A later delta then
 * hits the tool_use boundary in the positional scan, finds nothing, and the
 * caller opens a SECOND block — while stamping it with the same think_id. Two
 * blocks, one v-for key: the head one keeps its stale text and spins while the
 * new one takes the stream.
 *
 * So: id lookup first, positional scan only as the fallback for a block with no
 * id yet (an older server that never sends one, or a block adopted from a
 * position-only DB marker).
 *
 * Returns the target block, or undefined when the caller must open a new one.
 * Both callers (the chat reducer and the task-execution stream) MUST use this —
 * they diverged once and the task stream kept the duplicate-id bug.
 */
export function findThinkingTarget(
  blocks: ContentBlock[],
  thinkId: string | undefined,
  findPositional: () => ContentBlock | undefined,
): ContentBlock | undefined {
  const existing = thinkId
    ? (blocks.find((b) => b.type === 'thinking' && b.think_id === thinkId) ?? findPositional())
    : findPositional()
  // Only the SAME block may be extended. Two different ids are two different
  // blocks by the backend's own definition — appending would merge them (wrong
  // text under one v-for key). A missing id on either side stays compatible:
  // that is the old-server / DB-marker case, where position is all there is.
  if (!existing) return undefined
  if (thinkId && existing.think_id && existing.think_id !== thinkId) return undefined
  return existing
}

/**
 * Append a thinking delta to its block, opening one when none matches.
 *
 * Shared by the chat reducer and the task-execution stream so the two can never
 * diverge again (they did, and the task stream kept creating a second block with
 * the same think_id).
 */
export function appendThinkingDelta(
  blocks: ContentBlock[],
  text: string,
  thinkId: string | undefined,
  parent: string | undefined,
  findPositional: () => ContentBlock | undefined,
  extra?: Partial<ContentBlock>,
): void {
  const target = findThinkingTarget(blocks, thinkId, findPositional)
  if (target) {
    // A slim marker (adopted from the DB on a session switch) carries no text:
    // its prefix lives in chat_thinking and is lazy-loaded at render time.
    // Appending with `+=` on an absent text would produce the literal
    // "undefined…", so seed an empty string instead. The prefix is merged back
    // in by mergeThinkingPrefix when rendering.
    target.text = (typeof target.text === 'string' ? target.text : '') + text
    // Backfill identity if this block never got one. Never overwrite a
    // different id — that would merge two blocks' prefixes under one key.
    if (thinkId && !target.think_id) target.think_id = thinkId
    // Late member attribution (see the ws_content case): the block can open on
    // a frame that lost the member name, and a later delta of the same block
    // brings it.
    fillMemberAttribution(target, extra?.member_name as string | undefined, extra?.member_color as string | undefined)
    return
  }
  // Nothing to merge into, so this delta would OPEN a block — and a
  // whitespace-only delta is not a thought. Mirrors AccumulateBlock: models
  // emit lone space tokens between reasoning runs, and when a tool call lands
  // between two of them the space alone became a whole block — an expandable
  // 「深度思考」chip holding nothing. Only OPENING is refused; appending stays
  // allowed because there the space sits between two words.
  if (!text.trim()) return
  blocks.push({
    type: 'thinking',
    text,
    ...(thinkId ? { think_id: thinkId } : {}),
    ...(parent ? { parent_tool_call_id: parent } : {}),
    ...extra,
  } as ContentBlock)
}

/**
 * Combine a thinking block's lazy-loaded prefix with the live deltas held in
 * its `text`.
 *
 * A thinking block can carry both: `think_id` points at the `chat_thinking` row
 * holding everything persisted up to the last 500ms flush, while `text` holds
 * the deltas that arrived afterwards (e.g. the deltas that raced a session
 * switch, appended onto a block whose think_id was just adopted from the DB
 * marker). Rendering only `text` would drop the prefix — the reported
 * "same block, front half gone, continues from the middle".
 *
 * The two can also overlap: a replayed or re-sent stream may put the whole
 * thought (prefix included) into `text`. So the seam is trimmed by the longest
 * suffix-of-prefix that equals a prefix-of-live; the shorter source wins, and a
 * true prefix/superset relationship short-circuits.
 */
/**
 * Length of the longest suffix of `a` that is also a prefix of `b` — the seam
 * where two incrementally-built strings overlap and must not be repeated.
 *
 * Shared by the thinking-prefix stitch and the streaming-row text merge; both
 * exist because a stream can be rebuilt from two sources that each emitted the
 * boundary. Returns 0 when there is no overlap.
 */
export function overlapLength(a: string, b: string): number {
  const max = Math.min(a.length, b.length)
  for (let k = max; k > 0; k--) {
    if (a.slice(a.length - k) === b.slice(0, k)) return k
  }
  return 0
}

export function mergeThinkingPrefix(prefix: string | undefined, live: string): string {
  if (!prefix) return live
  if (!live) return prefix
  if (live.startsWith(prefix)) return live // live already covers the prefix
  if (prefix.startsWith(live)) return prefix // live is a stale subset
  const k = overlapLength(prefix, live)
  return prefix + live.slice(k)
}

/**
 * The text a thinking block renders during streaming: its live deltas stitched
 * onto the lazy-loaded prefix.
 *
 * SINGLE SOURCE OF TRUTH for every render path. A thinking block can hold both
 * a `think_id` (its prefix lives in `chat_thinking`) and `text` (the deltas that
 * arrived after the prefix was persisted). Two paths render it — the template's
 * `getThinkingHtml` and the throttled batch `flushBlockHtml` — and they MUST
 * agree on this string. When flushBlockHtml rendered `block.text` alone, a block
 * with a prefix lost it for one frame and got it back the next; the two
 * alternated every ~300ms and the user saw the block blank and refill in a loop
 * ("flashes every few seconds, looks like it clears and reloads").
 *
 * @param cachedPrefix the block's text from chat_thinking, if already loaded
 */
export function thinkingRenderSource(block: ContentBlock | undefined, cachedPrefix?: string): string {
  if (!block) return ''
  if (!block.think_id) return block.text ?? ''
  if (block.text) return mergeThinkingPrefix(cachedPrefix, block.text)
  return cachedPrefix ?? ''
}

/**
 * Cumulative text spans of the DB text blocks: `index` is the block's index in
 * `dbBlocks`, `start`/`end` its character range in the concatenated DB text.
 * Used to anchor a live text block (or a DB-only block) at a text position.
 */
function dbTextSpans(dbBlocks: ContentBlock[]): Array<{ index: number; start: number; end: number }> {
  const spans: Array<{ index: number; start: number; end: number }> = []
  let offset = 0
  for (let i = 0; i < dbBlocks.length; i++) {
    const b = dbBlocks[i]
    if (b.type !== 'text' || typeof b.text !== 'string') continue
    spans.push({ index: i, start: offset, end: offset + b.text.length })
    offset += b.text.length
  }
  return spans
}

/** DB text-block index whose span contains `offset` (the last span when the
 *  offset is at or beyond the end of the DB text). */
function dbTextIndexAtOffset(
  spans: Array<{ index: number; start: number; end: number }>,
  offset: number,
): number {
  for (const s of spans) {
    if (offset < s.end) return s.index
  }
  return spans.length > 0 ? spans[spans.length - 1].index : -1
}

/** Index in `dbBlocks` of the block a live block corresponds to, or -1 when the
 *  DB flush has no counterpart (a live-only tool, a genuinely new thinking block
 *  the flush has not written yet, a warning/error block). Used to anchor DB-only
 *  blocks: a block is spliced before the first base element whose DB index is
 *  greater than its own.
 *
 *  A live block that already carries a `think_id` (adoptThinkingMarkers gave it
 *  one from the DB marker) anchors to that marker's index. Without this the live
 *  block kept the -1 default, every DB-only block was spliced AFTER it, and the
 *  block was pinned to index 0 — the reported "a thinking block still streaming
 *  at the TOP while the rest of the reply below it is already finished". The DB
 *  knew its real position all along (observed: index 46 of 114, rendered at 0).
 *
 *  This relocates nothing and matches on exact identity, so it is not the
 *  rejected "prepend every DB-only non-text block" attempt (which stacked all
 *  tools at the top). The DB marker itself is still dropped by `liveHasThinking`
 *  in mergeOrderedBlocks, so there is no duplicate and no v-for key collision. */
function dbAnchorOfLiveBlock(lb: ContentBlock, dbBlocks: ContentBlock[]): number {
  if (lb.type === 'tool_use' && lb.id) {
    return dbBlocks.findIndex((b) => b.type === 'tool_use' && b.id === lb.id)
  }
  if (lb.type === 'thinking' && lb.think_id) {
    return dbBlocks.findIndex((b) => b.type === 'thinking' && b.think_id === lb.think_id)
  }
  return -1
}

/**
 * Give a live thinking block the think_id of the DB in_progress marker it
 * corresponds to, so the block keeps ONE identity across a session switch.
 *
 * Why this is needed: a live thinking block built from WS deltas has no
 * think_id (only the backend assigns it, on the flush that first persists the
 * text). When the DB snapshot arrives mid-stream, its in_progress marker for
 * that same block carries the think_id. Without adopting it, the live block
 * keeps no link to its `chat_thinking` row, so the lazy-loaded prefix can never
 * be merged back in (see mergeThinkingPrefix) — the reported "same block, front
 * half gone, continues from the middle".
 *
 * Deliberately narrow, because a wrong match would attach one block's prefix to
 * another:
 *   - Only in_progress markers qualify. At most ONE block per parent can be
 *     streaming at a time, so at most one in_progress marker exists per parent
 *     — the match is unambiguous. Done markers are left to the existing
 *     liveHasThinking dedup, which is proven not to duplicate.
 *   - Adoption is IDEMPOTENT: if a live block already carries the marker's
 *     think_id, nothing is adopted for that parent. Without this, a second
 *     db_load mid-stream re-ran the scan, skipped the streaming block (it now
 *     has an id) and matched the marker to an EARLIER, already-finished block —
 *     giving two blocks the same think_id, which collides in the v-for key and
 *     makes the wrong block lazy-load the streaming block's prefix.
 *   - The target is the LAST think_id-less live block of the same parent: a
 *     parent's earlier blocks are finished (and, if adopted, already carry an
 *     id), so the streaming one is the newest.
 *   - If a parent somehow has two in_progress markers, nothing is adopted for
 *     it (skip rather than guess).
 *
 * Duplication is prevented by the callers: mergeOrderedBlocks already skips all
 * DB thinking blocks once live has any (`liveHasThinking`), and case 2 filters
 * out markers whose think_id a live block now carries.
 */
function adoptThinkingMarkers(dbBlocks: ContentBlock[], liveBlocks: ContentBlock[]): void {
  // A live thinking block that never received its think_id renders as a
  // PERPETUAL SPINNER. isThinkingStreaming() is `!block.done && props.streaming`
  // and such a block has neither `done` nor an id, so no lazy-load path
  // recognizes it either (they all key off think_id).
  //
  // The reported shape: switch away mid-turn, switch back, and a block appears
  // stuck at the TOP of the assistant message whose text never grows while the
  // rest of the reply streams normally. Observed three times in one client.log:
  //
  //   stall block[0]: done=undefined in_progress=undefined think_id=- textLen=13397
  //   stall block[2]: done=undefined in_progress=undefined think_id=- textLen=475
  //   stall block[75]: done=undefined in_progress=undefined think_id=- textLen=7028
  //
  // Why switching is what triggers it: the switch drops the WS subscription, so
  // the backend's `thinking_done` for that block is never delivered. By the time
  // the client comes back the DB row is already done=true — but only an
  // in_progress marker was ever adoptable here, and a done marker is not one. The
  // live block therefore stayed anonymous and unfinished forever.
  //
  // (Its text stops growing for a second reason, which is why the block looks
  // frozen rather than merely spinning: findBlockByTypeBackward treats a
  // tool_use as a boundary, so later deltas open a NEW block instead of
  // extending this one. Closing it out is what makes it render as a finished
  // chip with the text it does have.)
  const inProgressByParent = new Map<string, ContentBlock[]>()
  for (const db of dbBlocks) {
    if (db.type !== 'thinking' || !db.think_id || !db.in_progress) continue
    const key = db.parent_tool_call_id || ''
    const list = inProgressByParent.get(key)
    if (list) list.push(db)
    else inProgressByParent.set(key, [db])
  }

  for (const [parent, markers] of inProgressByParent) {
    if (markers.length !== 1) continue // ambiguous — do not guess
    const marker = markers[0]
    // Already adopted on an earlier pass (a repeated db_load mid-stream).
    // Re-running the scan would skip the streaming block — it carries an id by
    // now — and land on an earlier finished block instead.
    if (liveBlocks.some((lb) => lb.think_id === marker.think_id)) continue
    let target: ContentBlock | undefined
    for (const lb of liveBlocks) {
      if (lb.type !== 'thinking' || lb.think_id) continue
      // A block the live path already FINISHED must not be re-opened. Its
      // `done` came from a real thinking_done for that very block; re-tagging it
      // with the in_progress marker (and forcing in_progress back on) makes a
      // completed chip spin forever, with its text frozen at whatever it had.
      //
      // This is the reported "top of the assistant message, never finishes,
      // text never grows". Observed msgId=54716: block[0] finished at 09:53:29
      // with done=true and 66 chars; the 09:56:05 switch-back adopted the
      // in_progress marker of a DIFFERENT block (th_a14f9884, 174512 chars) onto
      // it, leaving `tid=th_a14f9884 inprog=true textLen=66` spinning forever
      // while the real streaming block opened separately.
      //
      // The marker's own block is still out there and must be adopted by
      // someone else (or prepended from the DB as an extra) — just not onto this
      // one.
      if (lb.done) continue
      if ((lb.parent_tool_call_id || '') !== parent) continue
      target = lb // keep scanning: the streaming block is the last one
    }
    if (!target) continue
    target.think_id = marker.think_id
    // Still streaming: more deltas are coming, so it must not render as a
    // finished chip. (The prefix is lazy-loaded and merged at render time.)
    target.in_progress = true
  }

  // Done markers: a live block whose turn moved on while the client was away.
  // Same problem as above, but the DB block is already finished, so the id is
  // adopted together with `done` (not `in_progress`) and the spinner stops.
  //
  // Matched by POSITION, not by scanning for "the last id-less block": several
  // done markers can share one parent, so pairing them by order is the only
  // unambiguous rule. Walk the live id-less thinking blocks and the DB done
  // markers of the same parent together, in order, and give each live block the
  // next marker. An id-less live block with no marker left over is left alone
  // (it may be genuinely new and still streaming).
  //
  // Guarded to markers whose think_id no live block already carries, so a
  // repeated db_load cannot hand the same identity to two blocks (that would
  // collide in the v-for key and make the wrong block lazy-load the text).
  const doneByParent = new Map<string, ContentBlock[]>()
  for (const db of dbBlocks) {
    if (db.type !== 'thinking' || !db.think_id || db.in_progress || !db.done) continue
    const key = db.parent_tool_call_id || ''
    const list = doneByParent.get(key)
    if (list) list.push(db)
    else doneByParent.set(key, [db])
  }
  if (doneByParent.size === 0) return

  const liveIdlessByParent = new Map<string, ContentBlock[]>()
  for (const lb of liveBlocks) {
    if (lb.type !== 'thinking' || lb.think_id) continue
    // Only blocks that are still UNFINISHED need rescuing. A live block that
    // already has done=true renders as a finished chip; handing it a marker
    // would rewrite a block the live path already resolved (and, in the
    // continuous-stream case, replace its full text with the DB's stale
    // prefix).
    //
    // Safe because a finished live block always has text: neither layer opens a
    // block for an empty delta (AccumulateBlock returns early; the ws_thinking
    // reducer returns on `!action.text`), so a done block with no text cannot
    // exist to be stranded here without an id to lazy-load its prefix from.
    if (lb.done) continue
    const key = lb.parent_tool_call_id || ''
    const list = liveIdlessByParent.get(key)
    if (list) list.push(lb)
    else liveIdlessByParent.set(key, [lb])
  }

  for (const [parent, liveIdless] of liveIdlessByParent) {
    const markers = (doneByParent.get(parent) || []).filter(
      (m) => !liveBlocks.some((lb) => lb.think_id === m.think_id),
    )
    const n = Math.min(liveIdless.length, markers.length)
    for (let i = 0; i < n; i++) {
      liveIdless[i].think_id = markers[i].think_id
      liveIdless[i].done = true
      delete liveIdless[i].in_progress
    }
  }
}

/**
 * Copy the DB's finish state onto the live thinking blocks it owns.
 *
 * mergeStreamBlocks drops every DB thinking block once live has any (they are
 * the same block seen from two sides; keeping both duplicates the chip). That is
 * right for CONTENT but it also discarded the one fact only the DB has: whether
 * the block has FINISHED. The live block then kept `in_progress` / an unset
 * `done`, which isThinkingStreaming() renders as a spinner — so a block that had
 * visibly moved on to its tool calls still spun.
 *
 * Observed: msgId=54674 / th_bb1f742720e. Its DB row is done=true, and the
 * auto-load log shows the live block fetched as `provisional=true` three times
 * running (4499 → 7782 → 9127 chars, the last already the final text) and never
 * once as a final fetch — the live block never learned it was done. The DB is
 * authoritative for this flag; live stays authoritative for content.
 *
 * Must run here, next to adoptThinkingMarkers, NOT inside mergeOrderedBlocks:
 * a stretch of pure thinking/tool_use (no text on either side) makes every case
 * in mergeStreamBlocks fall through to "leave live alone" and return before
 * mergeOrderedBlocks is ever called — which is exactly the reported shape.
 *
 * Matched by think_id, the identity both sides share; a live block without one
 * yet is handled by adoptThinkingMarkers above. Only ever moves forward
 * (in-progress → done): the DB flush lags the live stream, so a not-yet-done DB
 * row must never downgrade a block the live path has already finished.
 */
function syncThinkingDoneFromDb(dbBlocks: ContentBlock[], liveBlocks: ContentBlock[]): void {
  const doneIds = new Set<string>()
  for (const db of dbBlocks) {
    if (db.type === 'thinking' && db.think_id && db.done) doneIds.add(db.think_id)
  }
  if (doneIds.size === 0) return
  for (const lb of liveBlocks) {
    if (lb.type !== 'thinking' || !lb.think_id || lb.done) continue
    if (!doneIds.has(lb.think_id)) continue
    lb.done = true
    delete lb.in_progress
  }
}

/**
 * Close live tool calls the DB already knows are finished.
 *
 * The tool counterpart of syncThinkingDoneFromDb. A tool_result that never
 * reached this client (hidden page, dropped socket) is recovered by reloading
 * history, but the merge keeps the LIVE copy of a call both sides hold, so the
 * stale `done: false` survived the very reload meant to repair it and the row
 * kept spinning until the turn ended. Observed on a ~55s context compaction
 * that finished while the page was in the background.
 *
 * Matched by tool id and only ever moves forward (running → done).
 */
function syncToolDoneFromDb(dbBlocks: ContentBlock[], liveBlocks: ContentBlock[]): void {
  const finished = new Map<string, ContentBlock>()
  for (const db of dbBlocks) {
    if (db.type === 'tool_use' && db.id && db.done) finished.set(db.id, db)
  }
  if (finished.size === 0) return
  for (const lb of liveBlocks) {
    if (lb.type !== 'tool_use' || !lb.id || lb.done) continue
    const db = finished.get(lb.id)
    if (!db) continue
    lb.done = true
    delete lb.queued
    if (db.name) lb.name = db.name
    if (db.status !== undefined) lb.status = db.status
    if (db.duration_ms !== undefined) lb.duration_ms = db.duration_ms
    if (db.summary) lb.summary = db.summary
  }
}

/**
 * Order-preserving merge of the DB flushed blocks into the live blocks.
 *
 * The result is built in LIVE order — a live block is never relocated — with
 * the DB's text substituted for the live text when `takeDbText` is set (case 0:
 * the DB flush is ahead, so the live text is a stale prefix). Every DB block
 * the live placeholder lacks is then spliced in at the position of the first
 * base element that follows it in DB order; blocks with no such anchor (the
 * newest ones) are appended.
 *
 * This is what keeps text and tool_use interleaved. An earlier implementation
 * prepended every DB-only non-text block and moved all DB text blocks to the
 * first live-text slot, which rendered a turn as "all tools stacked on top, all
 * text stacked below" whenever a snapshot arrived while the placeholder held
 * little or no content.
 */
function mergeOrderedBlocks(dbBlocks: ContentBlock[], liveBlocks: ContentBlock[], takeDbText: boolean): ContentBlock[] {
  const liveToolIds = new Set(liveBlocks.filter((b) => b.type === 'tool_use' && b.id).map((b) => b.id))
  const liveHasThinking = liveBlocks.some((b) => b.type === 'thinking')
  const spans = dbTextSpans(dbBlocks)
  const emittedText = new Set<number>()

  const out: ContentBlock[] = []
  const anchors: number[] = []
  const push = (block: ContentBlock, anchor: number) => {
    out.push(block)
    anchors.push(anchor)
  }

  // Walk the live blocks in order, emitting the DB text in step with the live
  // text it replaces (case 0) so a tool that sits between two text blocks in
  // the DB is not jumped over.
  let liveTextOffset = 0
  let dbTextPtr = 0
  let dbTextEmitted = 0
  for (const lb of liveBlocks) {
    if (lb.type === 'text') {
      const len = typeof lb.text === 'string' ? lb.text.length : 0
      if (takeDbText) {
        liveTextOffset += len
        while (dbTextPtr < spans.length && dbTextEmitted < liveTextOffset) {
          const s = spans[dbTextPtr++]
          push(dbBlocks[s.index], s.index)
          emittedText.add(s.index)
          dbTextEmitted = s.end
        }
      } else {
        push(lb, dbTextIndexAtOffset(spans, liveTextOffset))
        liveTextOffset += len
      }
      continue
    }
    push(lb, dbAnchorOfLiveBlock(lb, dbBlocks))
  }

  // Every DB block the live placeholder lacks. In case 0 the DB text blocks the
  // live text did not reach are included here too — they are the continuation
  // of the reply and must land after the live-covered region, not at the end of
  // the array.
  const extras: Array<{ block: ContentBlock; dbIndex: number }> = []
  dbBlocks.forEach((b, i) => {
    if (b.type === 'text') {
      if (takeDbText && !emittedText.has(i)) extras.push({ block: b, dbIndex: i })
      return
    }
    if (b.type === 'tool_use' && b.id && liveToolIds.has(b.id)) return
    if (b.type === 'thinking' && liveHasThinking) return
    extras.push({ block: b, dbIndex: i })
  })
  extras.sort((a, b) => a.dbIndex - b.dbIndex)

  for (const { block, dbIndex } of extras) {
    let p = anchors.findIndex((a) => a > dbIndex)
    if (p === -1) p = out.length
    out.splice(p, 0, block)
    anchors.splice(p, 0, dbIndex)
  }

  return out
}

/**
 * Merge the DB streaming row's flushed blocks into a live placeholder that
 * already holds content. Called when the placeholder was (re)created by a
 * stream_start event and WS increment events appended content BEFORE the
 * loadHistory DB snapshot arrived — so the DB row's rate-limited flushed
 * history (tool_use + earlier text) may be a prefix the placeholder lacks.
 *
 * Cases:
 *   1. Continuous streaming (liveText starts with dbText): the live text
 *      already covers the DB flush (a stale subset). Only DB non-text blocks
 *      (tool_use) that live is missing are adopted, spliced in at their DB
 *      position.
 *   2. Re-subscribed mid-stream (switch-back): the DB text is a true prefix
 *      the live increment does not cover. Evidence: the DB text/live text
 *      overlap at a seam, OR the DB carries a tool_use block live lacks
 *      (tools finished before the switch). The DB blocks are prepended, with
 *      the text seam deduped so a boundary re-emitted by both paths never
 *      repeats.
 *   3. No evidence (unrelated text, no tool_use anchor): leave live alone —
 *      the DB flush is stale (e.g. a content_reset boundary), and merging
 *      would duplicate unrelated content.
 *
 *   0. (checked first) The DB text is a SUPERSET of the live text — the DB
 *      flush got further than the live stream did. That is the shape a turn
 *      takes when this client missed increments (WS dropped / App backgrounded)
 *      while the backend kept flushing. Nothing in the cases above covers it:
 *      case 1 asks for the opposite containment, and case 2 only prepends a DB
 *      prefix that is strictly *shorter* than live. Left unhandled it fell
 *      through to case 3 and the live prefix silently won — which is how a
 *      finished reply got truncated to whatever had arrived before the
 *      disconnect.
 *
 * Every case builds the result in LIVE order (a live block is never relocated)
 * and splices DB-only blocks in at their DB position — see mergeOrderedBlocks.
 * The reply's text/tool interleaving is therefore preserved.
 */
function mergeStreamBlocks(dbBlocks: ContentBlock[], liveBlocks: ContentBlock[]): ContentBlock[] {
  // Adoption runs FIRST, before any case can return early. A live thinking
  // block gets its think_id from the DB's in_progress marker; that identity is
  // what lets the render layer lazy-load the prefix. It must happen even when
  // the cases below decide there is nothing else to merge — with no text blocks
  // on either side (a thinking-only stretch) every case falls through to "leave
  // live alone", which is exactly when a switch-back loses the prefix.
  adoptThinkingMarkers(dbBlocks, liveBlocks)
  syncThinkingDoneFromDb(dbBlocks, liveBlocks)
  syncToolDoneFromDb(dbBlocks, liveBlocks)

  const dbText = joinTextBlocks(dbBlocks)
  const liveText = joinTextBlocks(liveBlocks)
  // Both cases below ask "does one text cover the other". Ask on the Finalize
  // shape, not the raw one: the DB copy has its ask-question spans removed, so
  // a raw comparison breaks at every tag and hands a same-reply pair to case 2
  // (which prepends a second copy of the whole reply).
  const dbCmp = comparableReplyText(dbText)
  const liveCmp = comparableReplyText(liveText)

  // Case 0 — the DB flush is a strict superset of the live text: the live
  // stream is behind, so the DB's text is authoritative. (Equal text is left to
  // case 1, which preserves the existing "adopt DB non-text extras onto live"
  // behavior.)
  //
  // No `liveText` truthiness requirement: an empty live text is the *strongest*
  // form of this shape — the placeholder holds only a tool block and has not
  // received its text yet, while the DB already has it.
  //
  // Only the TEXT is taken from the DB. The live non-text blocks stay in place,
  // in their original order: the live placeholder is the fresher source for
  // everything it already holds, and returning the DB array wholesale would
  // discard live warning/error blocks and any block the DB's 500ms flush has not
  // caught up with yet. DB-only non-text blocks (tools that finished before the
  // placeholder was recreated) are spliced in at their DB position.
  if (dbText && dbCmp !== liveCmp && dbCmp.startsWith(liveCmp)) {
    return mergeOrderedBlocks(dbBlocks, liveBlocks, true)
  }

  // Case 1 — live already covers the DB text. Adopt only the DB non-text
  // blocks (tool_use finished before the placeholder was recreated) that live
  // is missing, spliced in at their DB position so the text/tool interleaving
  // is preserved.
  if (dbText && liveCmp.startsWith(dbCmp)) {
    return mergeOrderedBlocks(dbBlocks, liveBlocks, false)
  }

  // Case 3 — no overlap and the DB has no non-text history live lacks: the DB
  // flush is stale/unrelated. Do not merge.
  const dbLiveMissingTool = dbBlocks.some(
    (b) => b.type === 'tool_use' && b.id && !liveBlocks.some((l) => l.type === 'tool_use' && l.id === b.id),
  )
  let overlap = 0
  if (dbText && liveText) {
    overlap = overlapLength(dbText, liveText)
  }
  if (!dbLiveMissingTool && overlap === 0) return liveBlocks

  // Case 2 — the DB text is a genuine prefix the live increment does not
  // cover. Prepend the DB blocks, trimming the text seam: if the DB text tail
  // repeats the live text head (a boundary re-emitted by both paths), cut it
  // from the DB tail.
  //
  // Thinking markers are NOT prepended: a live thinking block and its DB
  // marker are the SAME block seen from two sides, so prepending would render
  // it twice. The live block already got the marker's think_id from the
  // adoption at the top of this function, which is what lets the render layer
  // lazy-load the prefix the live stream never had (see mergeThinkingPrefix).
  // Only markers with NO live counterpart are prepended (a block that finished
  // before the placeholder was recreated).
  const liveThinkIDs = new Set(
    liveBlocks.filter((b) => b.type === 'thinking' && b.think_id).map((b) => b.think_id as string),
  )
  // Same rule for tool_use: a DB block whose id the live placeholder already
  // holds is the SAME call seen from two sides, so prepending it renders the
  // card twice. Observed: switch back into a running session during a pure-tool
  // stretch (no text on either side) — the re-subscribed stream delivered the
  // newest tool (an Agent call) while the DB flush already carried it, and the
  // turn's earlier tools made dbLiveMissingTool true. Case 2 then prepended the
  // whole DB prefix, so the Agent card appeared twice in a row at the seam.
  // mergeOrderedBlocks (cases 0/1) has always filtered on liveToolIds; this
  // path did not.
  const liveToolIDs = new Set(
    liveBlocks.filter((b) => b.type === 'tool_use' && b.id).map((b) => b.id as string),
  )
  const copy = dbBlocks
    .filter((b) => !(b.type === 'thinking' && b.think_id && liveThinkIDs.has(b.think_id as string)))
    .filter((b) => !(b.type === 'tool_use' && b.id && liveToolIDs.has(b.id as string)))
    .map((b) => ({ ...b }))
  if (overlap > 0) {
    let remaining = overlap
    for (let i = copy.length - 1; i >= 0 && remaining > 0; i--) {
      const b = copy[i]
      if (b.type === 'text' && typeof b.text === 'string') {
        if (b.text.length <= remaining) {
          remaining -= b.text.length
          copy.splice(i, 1)
        } else {
          b.text = b.text.slice(0, b.text.length - remaining)
          remaining = 0
        }
      }
    }
  }
  return [...copy, ...liveBlocks]
}

/**
 * Rebuild the messages array from the authoritative DB snapshot (loadHistory),
 * preserving ONLY the transient messages that correspond to a real DB row:
 *
 *   - live streaming placeholder: matched when the DB snapshot has a
 *     streaming=1 assistant row whose id (assigned by ws_stream_start) or
 *     queue_id (the answered queue) matches the placeholder. Its object
 *     identity is kept (v-for key stable) and the DB id merged in.
 *   - pending user bubble: matched when a queued=1 DB row carries the same
 *     queueId.
 *   - _remote cross-device bubble: matched by DB id.
 *
 * EVERYTHING else transient (duplicate leftovers, orphan placeholders,
 * string-id bubbles with no DB row) is DROPPED — the DB is authoritative, so
 * any message not present there is garbage. This makes every loadHistory
 * converge to exactly what an app restart would show, which is what makes the
 * refresh button behave identically to a restart.
 *
 * `sessionRunning` is the ONE exception to "the DB is authoritative". When the
 * session is still running, a snapshot with no counterpart row for the live
 * placeholder is a STALE SNAPSHOT (fetched before the backend committed the
 * streaming row), not convergence — see the preserveLive block below. When the
 * session is not running the DB really is final, so nothing is preserved.
 */
export function rebuildFromDb(state: ChatMessage[], dbMessages: ChatMessage[], sessionRunning = false): ChatMessage[] {
  // The live streaming placeholder (at most one) — the object whose identity
  // must be preserved so the streamed content already rendered keeps its DOM.
  //
  // A bubble that this client finalized moments ago (`_finalizedLocally`) counts
  // too. The terminal handlers call forceCleanupStreamingState — which deletes
  // `streaming` — and only THEN loadHistory, so by the time this runs the
  // just-completed reply no longer looks "live" and the lookup below missed it.
  // The placeholder was then dropped as "not in the DB" and the snapshot's row
  // took its place, which for a summary-stripped row means `blocks: []`: the
  // bubble collapsed to the summary for a frame and the lazy-original refetch
  // restored it, i.e. the two-step collapse/expand users see as a duplicated
  // duration/time line under the action bar. The flag is cleared by the merge
  // below so it never survives past this rebuild.
  // A currently-streaming bubble always wins over a locally-finalized one: when
  // a new turn has already started, the finalized bubble from the previous turn
  // must not be mistaken for the live placeholder.
  const live = state.find((m) => m.role === 'assistant' && m.streaming)
    ?? state.find((m) => m.role === 'assistant' && m._finalizedLocally === true)

  // Index DB rows by id.
  const dbById = new Map<string, ChatMessage>()
  for (const db of dbMessages) {
    if (db.id != null) dbById.set(String(db.id), db)
  }

  // A snapshot that CONTAINS an in-flight direct send's row means the send has
  // been fully acknowledged and persisted — any older pre-commit GET is settled
  // by now, so the in-flight protection is no longer needed. Releasing here is
  // what keeps the registry from leaking across turns: the stale-snapshot guard
  // below keys off this set, so an entry left behind would keep resurrecting a
  // user bubble that a later authoritative snapshot no longer contains (e.g.
  // after a rewind). Every finished turn ends in a loadHistory that includes
  // the just-committed row, so this always fires.
  //
  // The release is keyed off the STATE bubble's queueId matched to the DB row
  // carrying the same id — NOT off `db.queueId`. A chat_history row has no
  // queue_id (the column was dropped when the queue moved to its own table, and
  // ChatMessage has no such field), so keying off the snapshot left every direct
  // send tracked forever: the bubble then matched the in-flight branch below
  // even though the snapshot already carried its row, and the DB row was
  // appended as well → the SAME message rendered twice until a full reload.
  // The bubble's adopted numeric id is the identity both sides actually share.
  for (const m of state) {
    if (m.role !== 'user' || !m.queueId || typeof m.id !== 'number') continue
    const row = dbById.get(String(m.id))
    if (row && row.role === 'user') untrackInFlightSend(m.queueId)
  }

  // Find the DB streaming row that corresponds to the live placeholder.
  // Preferred channel: the DB id ws_stream_start already assigned to the
  // placeholder. Fallback: the snapshot's ONLY streaming row (see below).
  let liveDb: ChatMessage | undefined
  if (live) {
    // Channel 1 — exact id match. ws_stream_start assigns the DB row's id to
    // the placeholder, so an id hit is the strongest identity proof — even
    // against a finalized row (done missed while the session went idle and
    // parseMessages stripped the streaming flag): keeping the placeholder
    // object and finalizing it is smoother than dropping it (no v-for key
    // churn) and content is identical either way.
    if (dbById.has(String(live.id))) {
      const row = dbById.get(String(live.id))!
      if (row.role === 'assistant') liveDb = row
    }
    // Channel 2 — the snapshot's ONLY streaming assistant row is this turn.
    //
    // Channel 1 requires the placeholder to have adopted the DB id, and that
    // adoption is event-driven (ws_stream_start). When that event is dropped —
    // a routine occurrence, not an edge case — the placeholder keeps its local
    // `drain-*` id for the whole turn, so an id match never happens and the
    // live object was DISCARDED in favour of the DB row. Two user-visible
    // consequences: the reply lost whatever the live stream held beyond the
    // last 500ms rate-limited flush, and the parsed DB row's block flags
    // replaced the live ones — which is how a still-running sub-agent's Agent
    // pill came to show its green check (see parseAssistantContent).
    //
    // Identity here is structural rather than a token: the backend runs at most
    // ONE turn per session (TryClaimSessionRun) and the frontend holds at most
    // one live placeholder, so a lone streaming row can only be this turn.
    // Requiring it to be the ONLY streaming row is what keeps the anti-duplicate
    // invariant intact: with two streaming rows we cannot tell which is ours, so
    // we decline and fall through to the previous behaviour (drop the
    // placeholder rather than render it beside an unrelated row).
    //
    // Gated on sessionRunning for the same reason the preserve guard below is: a
    // streaming row in a snapshot of a session that is NOT running describes a
    // finished turn (its flag is stale — parseMessages normally strips it), and
    // adopting it would keep `streaming` on the placeholder forever.
    if (!liveDb && sessionRunning) {
      const streamingRows = dbMessages.filter((r) => r.role === 'assistant' && r.streaming === true)
      if (streamingRows.length === 1) liveDb = streamingRows[0]
    }
  }

  const used = new Set<ChatMessage>()
  const merged: ChatMessage[] = []

  for (const db of dbMessages) {
    // 1. Live streaming placeholder → keep its object, merge DB identity.
    if (db === liveDb && live) {
      used.add(live)
      if (typeof db.id === 'number' && typeof live.id !== 'number') {
        live.id = db.id
        delete live.seq
      }
      // Anchor the elapsed timer to the TRUE stream start. The live placeholder
      // may have been recreated by a stream_start event fired on re-subscribe
      // after a session switch (createdAt = switch time) — without this the
      // streaming elapsed counter ("⋯ 45s") would reset to ~0 every time the
      // user switches away from a running session and back. The DB row's
      // created_at is the moment the stream actually began; when it is older
      // than the placeholder's, adopt it so the counter keeps counting from
      // the real start.
      const liveTime = live.createdAt ? Date.parse(live.createdAt) : NaN
      const dbTime = db.createdAt ? Date.parse(db.createdAt) : NaN
      if (Number.isFinite(dbTime) && (!Number.isFinite(liveTime) || dbTime < liveTime)) {
        live.createdAt = db.createdAt
      }
      // If the matched DB row is already finalized (streaming=0 — the done
      // event was missed while the session went idle), finalize the placeholder
      // too so it renders as a normal reply (identical content, stable v-for
      // key). When the row is still streaming=1, keep streaming.
      if (db.streaming !== true) delete live.streaming
      // Merge DB fields (metadata, files) onto the live object.
      if (db.metadata && !live.metadata) live.metadata = db.metadata
      if (db.files) live.files = db.files
      // The cancelled badge is DB-only state on this path. The terminal
      // `cancelled` stream event carries no flag (its payload is just
      // `{reason:"cancelled"}`), and it is routinely NOT delivered: the client
      // unsubscribes while cancelling (session_update is broadcast to everyone,
      // the stream event only to subscribers), so the hub drops it with
      // reason=no_subscribers. The row's `cancelled:true` is then the ONLY
      // record — and this branch keeps the LIVE object, so without adopting it
      // here the badge showed up only after a refresh or a session switch
      // rebuilt the array from the DB. A still-streaming row is never
      // cancelled (the turn is running), so it must not stamp one.
      if (db.cancelled === true && db.streaming !== true) live.cancelled = true
      // Same reasoning as `cancelled`: a stopped member's badge is DB-only state,
      // and the live placeholder is the object this branch keeps.
      //
      // Unlike `cancelled`, the client ALSO sets this flag optimistically right
      // after the stop request succeeds (the DB row only carries it once that
      // member finalized, and a group turn reloads history at the very end of the
      // round). So a finalized row that does NOT say `stopped` is authoritative
      // evidence the speech ended on its own — clear the optimistic flag, or the
      // bubble would claim a stop that never happened until a session switch.
      if (db.streaming !== true) {
        if (db.stopped === true) live.stopped = true
        else delete live.stopped
      }
      // The cancelled badge is DB-only state on this path. The terminal
      // `cancelled` stream event carries no flag (its payload is just
      // `{reason:"cancelled"}`), and it is routinely NOT delivered: the client
      // unsubscribes while cancelling (session_update is broadcast to everyone,
      // the stream event only to subscribers), so the hub drops it with
      // reason=no_subscribers. The row's `cancelled:true` is then the ONLY
      // record — and this branch keeps the LIVE object, so without adopting it
      // here the badge showed up only after a refresh or a session switch
      // rebuilt the array from the DB. A still-streaming row is never
      // cancelled (the turn is running), so it must not stamp one.
      // Speaker attribution (group chats): the DB row's agent_id is authoritative.
      // The placeholder frequently has none — the subscribe-time recovery
      // re-emits stream_start WITHOUT a speaker (EmitStreamStartEvent carries
      // only message_id, unlike the live broadcast), and a session switch clears
      // the array before that re-emit, so the placeholder is created speakerless.
      // Adopt the DB value when the placeholder lacks one; never overwrite a
      // speaker the placeholder already carries (a mid-turn split's "after"
      // bubble keeps its own). Without this the avatar/name vanish on every
      // switch-away-and-back and only a full reload restores them.
      if (db.agentId && !live.agentId) live.agentId = db.agentId
      const liveIsEmpty = (live.blocks ?? []).length === 0 && messageText(live) === ''
      if (liveIsEmpty) {
        // Backfill partial content: if the live placeholder is empty (e.g. freshly
        // created by a stream_start event after a re-subscribe) but the DB row has
        // already-flushed content, copy it in so previously-streamed text isn't lost.
        // Never overwrite a live placeholder that already has content — its live
        // stream is fresher than the DB's 500ms rate-limited flush.
        if (Array.isArray(db.blocks) && db.blocks.length > 0) {
          live.blocks = db.blocks
        } else if (db.content) {
          live.content = db.content
        }
      } else if (live._blocksFinal === true) {
        // The backend already handed this bubble the turn's final blocks (the
        // `final_blocks` event emitted right after Finalize). The DB row is the
        // same content — its thinking text is slimmed, so the live copy is
        // actually richer — and there is nothing to reconcile. Skip the text
        // comparison entirely: that comparison is what prepended a second copy
        // of the reply when the two shapes disagreed.
      } else if (Array.isArray(db.blocks) && db.blocks.length > 0 && Array.isArray(live.blocks)) {
        // Live placeholder already holds streamed content, but the DB row may
        // still carry earlier flushed history the live stream lacks — e.g. the
        // placeholder was recreated by a stream_start after a session switch
        // while the REST loadHistory was in flight, so the first WS increments
        // appended onto an EMPTY base before db_load arrived. Merge the DB
        // blocks (see mergeStreamBlocks for the containment rules).
        //
        // Deliberately NOT special-cased on "the row is finalized": the
        // streaming flag cannot distinguish "the turn is over" from "this
        // snapshot was read before the turn ended". The handler reads the
        // history rows and only afterwards samples IsSessionRunning, and
        // parseMessages deletes `streaming` whenever that sample says the
        // session is idle — so a snapshot taken mid-finalize arrives looking
        // finalized while holding only the last rate-limited flush. Adopting
        // such a snapshot wholesale would discard the newer live tail.
        // mergeStreamBlocks' containment checks are order-agnostic and handle
        // both directions correctly without needing that flag.
        live.blocks = mergeStreamBlocks(db.blocks, live.blocks)
      }
      // The flag describes ONE rebuild: the next loadHistory must judge the
      // bubble by what it holds then, not by the turn it once finished.
      delete live._finalizedLocally
      delete live._blocksFinal
      merged.push(live)
      continue
    }

    // 2. _remote cross-device bubble adopted by this DB row.
    if (db.id != null) {
      const remote = state.find(
        (m) => m.role === 'user' && m._remote === true && String(m.id) === String(db.id),
      )
      if (remote) {
        used.add(remote)
        // A user message's attachments are immutable after insert, so the DB row
        // is authoritative — and for a bubble that arrived WITHOUT any (the
        // subscribe-time recovery user_message used to omit `files`, which is
        // how a queued image message ended up as text only) this is the only
        // chance to repair it: this branch keeps the live object instead of the
        // DB row, so a files-less bubble would otherwise stay files-less until a
        // full reload.
        //
        // Fill-only, never overwrite: this snapshot may predate the row's commit
        // (a loadHistory racing the send), in which case the live bubble is
        // newer than `db` and its attachments must win.
        if ((!remote.files || remote.files.length === 0) && db.files && db.files.length > 0) {
          remote.files = db.files
        }
        delete (remote as Record<string, unknown>)['_remote']
        delete (remote as Record<string, unknown>)['_remoteQueueId']
        merged.push(remote)
        continue
      }
    }

    // 3. Everything else → append the authoritative DB row.
    merged.push({ ...db })
  }

  // Drop all remaining state not covered by a DB row. This is the crux of the
  // rebuild: duplicate leftovers, orphaned placeholders and string-id bubbles
  // without a DB row are NOT in the authoritative DB, so they are dropped —
  // every loadHistory converges to exactly what an app restart would show.
  //
  // The live placeholder is preserved in exactly one case (see below): the
  // snapshot contains NO streaming assistant row at all while the session is
  // still running. Requiring "no streaming row in the snapshot" — rather than
  // merely "no row matched the placeholder" — is what makes the preserve safe
  // from duplicates: if the snapshot DOES carry a streaming row, the normal
  // matching above already claimed it (the empty-placeholder fallback matches
  // any streaming row), so an unmatched placeholder then means a genuine
  // mismatch and must be dropped rather than rendered alongside the snapshot's
  // row.
  const dbHasStreamingRow = dbMessages.some((r) => r.role === 'assistant' && r.streaming === true)
  for (const m of state) {
    if (used.has(m)) continue

    // Live streaming placeholder whose row is missing from this snapshot.
    //
    // While the session is still running, "no row in the snapshot" does NOT
    // mean "no row in the DB": the backend commits the streaming assistant row
    // only after the ACP connection is spawned/resumed (seconds), while this
    // GET can be served in ~200ms. Every loadHistory trigger that can fire in
    // that window — the WS reconnect resync (each send-queue-full reconnect),
    // the panel-open load, a foreground return — therefore returns a snapshot
    // that contains the user row but not the streaming row.
    //
    // Dropping the placeholder in that case is unrecoverable for the rest of
    // the turn: content/thinking/tool events carry no message id, so they are
    // buffered until the NEXT stream_start (useChatStream), which for this turn
    // has already passed. The user then sees an assistant bubble with no
    // content and no loading indicator until a refresh rebuilds it from the
    // (by then flushed) DB row.
    //
    // This is the same class of protection as the in-flight direct-send guard
    // below: a snapshot that provably predates a known-live write is stale, not
    // authoritative. Gated on !dbHasStreamingRow so a snapshot that DOES carry
    // the streaming row still converges through the normal path, and on
    // sessionRunning so a finished session still converges strictly to the DB
    // (a genuinely orphaned placeholder is dropped).
    if (m === live && sessionRunning && !dbHasStreamingRow) {
      merged.push(m)
      continue
    }

    // In-flight direct-send bubble: its POST is still awaiting DB ack, so the
    // snapshot may legitimately predate the row. Keep the bubble — a restart at
    // this moment WOULD show the row, so dropping it is a stale-snapshot
    // artifact, not convergence. The row in this snapshot would have cleared
    // the registry above (untrackInFlightSend), so reaching here means the row
    // genuinely is NOT in this snapshot → keep the optimistic bubble. This must
    // run before the transient gate below: after optimistic_adopt_id the bubble
    // carries a NUMERIC id (non-transient) but is still awaiting the row in a
    // db_load, so it must be protected on the same basis.
    const inFlightKey = (typeof m.queueId === 'string' ? m.queueId : '') || (typeof m.id === 'string' ? m.id : undefined)
    if (m.role === 'user' && isInFlightSend(inFlightKey)) {
      merged.push(m)
      continue
    }

    // User bubble announced by a user_message event (a queued message that was
    // just materialized, or a cross-device send). The backend emits
    // user_message ONLY after the row is committed (drain's claim deletes the
    // queue row and inserts the history row in ONE transaction; the direct-send
    // path persists before emitting). So this bubble's numeric id IS a real DB
    // id, and a snapshot that lacks it is provably STALE — the same
    // read-before-write race the in-flight guard above covers, and the same
    // reasoning as the live placeholder.
    //
    // Nothing else protects this case, which is why it must be handled here: a
    // queued message's optimistic entry lived in the queue store, and
    // removeQueued RELEASES its in-flight guard the moment this bubble is
    // rendered — so between that release and the next authoritative snapshot
    // the bubble is unprotected, and a stale db_load (a GET issued before the
    // row committed) silently dropped it. The user then saw the assistant reply
    // with no question above it until a later reload happened to include the
    // row — the "queued message shows only the assistant reply" symptom.
    //
    // Numeric id only: a string-id bubble (msgId was 0) is transient and has no
    // row to be stale about. Gated on sessionRunning so a finished session still
    // converges strictly to the DB — a rewind must drop the bubble, and it
    // cancels the run first, so this gate is false by the time it reloads.
    if (m.role === 'user' && m._remote === true && typeof m.id === 'number' && sessionRunning) {
      merged.push(m)
      continue
    }

    // Deliberately NOT pushed to `merged`.
  }

  sortMessages(merged)
  return merged
}

/** The chat message reducer. Returns the next state array. */
export function chatMessageReducer(state: ChatMessage[], action: ChatMessageAction): ChatMessage[] {
  switch (action.type) {
    case 'optimistic_push': {
      state.push(action.msg)
      sortMessages(state)
      return state
    }
    case 'optimistic_remove': {
      const idx = state.findIndex((m) => String(m.id) === String(action.id))
      if (idx !== -1) state.splice(idx, 1)
      return state
    }
    case 'optimistic_remove_content': {
      // Remove the LAST optimistic user message matching the content (the one
      // just pushed for a direct send that failed). Content-match is the only
      // stable key when no id was generated.
      const idx = state.findLastIndex(
        (m) => m.role === 'user' && typeof m.id === 'string' && m.content === action.content
      )
      if (idx !== -1) state.splice(idx, 1)
      return state
    }
    case 'optimistic_adopt_id': {
      // A directly-sent message (sendMessageNow) learned its DB id from the POST
      // response or the user_message self-echo (MessageID). Adopt it immediately
      // and DROP seq: a directly-sent message's DB id IS its real conversational
      // position (send order = persist order), so it must sort by id alongside
      // history — NOT in seq space. loadHistory (idle) later reconciles the
      // authoritative DB order.
      const idx = state.findIndex((m) => String(m.id) === String(action.id))
      if (idx === -1) return state
      const target = state[idx]
      target.id = action.dbId
      delete target.seq
      sortMessages(state)
      return state
    }
    case 'stream_placeholder': {
      // Dedup by id: a placeholder whose id already exists in the array must
      // NOT be pushed again. This is the root-cause fix for the transient
      // duplicate reported after session switches:
      //
      //   switchSession(A) → clear → fetch A → db_load puts the DB rows into
      //   the array (including the finalized assistant row 39789). A late
      //   stream_start WS event (resubscription resync racing the fetch) then
      //   finds `findStreamingMsg` empty — the row is finalized, not streaming
      //   — and dispatches a fresh placeholder with the SAME id 39789. Without
      //   the dedup below the same reply would render twice; the duplicate only
      //   vanished on the next forced db_load (refresh / switching again), which
      //   is exactly the reported "switch again → back to normal" behavior.
      //
      //   Id (numeric DB id or drain-*) is the stable identity; two messages
      //   with the same id are always the same message. When the existing copy
      //   is a finalized DB row, we merely re-mark it streaming so subsequent
      //   content/tool_use/done events find it and append onto the authoritative
      //   object — no second row is ever created.
      const existing = state.find(
        (m) =>
          m.role === 'assistant' &&
          action.msg.id != null &&
          String(m.id) === String(action.msg.id),
      )
      if (existing) {
        // Re-activate the existing copy (a finalized DB row) as the live
        // streaming message so the incoming stream events have a target.
        if (!existing.streaming) existing.streaming = true
        return state
      }
      state.push(action.msg)
      sortMessages(state)
      return state
    }
    case 'clear':
      return []
    case 'prepend_older': {
      // Defensive dedup: the "older" page must never contain rows already in
      // the array. A raced loadMore with an empty/string before_id cursor makes
      // the backend return the most recent window again (instead of strictly
      // older rows), which would otherwise prepend a full copy of the loaded
      // history — the reported AABBCC "every message doubled" bug that only a
      // forced db_load (refresh) could heal. Skip any incoming row whose id
      // already exists in the array (string or numeric, same identity).
      const existing = new Set(state.map((m) => String(m.id)))
      const fresh = action.olderMsgs.filter((m) => !existing.has(String(m.id)))
      if (fresh.length === 0) return state
      state.unshift(...fresh)
      sortMessages(state)
      return state
    }
    case 'ws_stream_start': {
      // Prefer the message that already carries this id; otherwise adopt the id
      // on a still-unidentified placeholder (the optimistic bubble created at
      // send time, which has no numeric DB id yet). Under concurrent streams the
      // sibling placeholders already hold numeric ids, so they are never
      // mistaken for the one this event names.
      let sm = state.find((m) => m.role === 'assistant' && String(m.id) === String(action.messageId))
      if (!sm) {
        sm = state.find((m) => m.role === 'assistant' && m.streaming && typeof m.id !== 'number')
      }
      if (sm) {
        // Adopt the DB id ONLY when this placeholder does not already carry one.
        // A mid-turn split opens a second streaming row in the same turn; if a
        // stale/duplicate stream_start for the FIRST row arrived after the split
        // it would otherwise rename the new "after" bubble to the "before" row's
        // id, collapsing the two messages back into one. A placeholder that
        // already holds a numeric DB id is authoritative for its own row.
        if (typeof sm.id !== 'number') {
          sm.id = action.messageId
        }
        // Group chats: stamp the speaker (member row id) so the speaker header
        // renders during streaming. Only when absent — a split's "after" bubble
        // must keep its own speaker.
        if (action.speakerId && !sm.agentId) {
          sm.agentId = action.speakerId
        }
      }
      return state
    }
    case 'ws_stream_split': {
      // The assistant reply was split in two at a mid-turn injection point. The
      // backend finalized the "before" half and opened a new streaming row, so:
      //   1. the current streaming bubble becomes the "before" half — drop its
      //      streaming flag (it is complete) but keep its blocks and id;
      //   2. push a fresh empty streaming bubble for the "after" half, carrying
      //      the new row's DB id.
      // The injected question was materialized into chat_history before the
      // "after" row, so it sorts between the two halves by DB id — exactly the
      // conversational order, no anchor needed.
      const before = state.find((m) => m.role === 'assistant' && m.streaming)
      if (before) {
        delete before.streaming
        // Unfinished tool blocks belong to the completed half: close them as
        // interrupted so their spinners stop without claiming success
        // (PermissionApproval excluded — see forceCleanupStreamingState).
        if (before.blocks) {
          for (const block of before.blocks) {
            if (block.type === 'tool_use') closeToolAsInterrupted(block)
          }
        }
      }

      // A placeholder for the new row may already exist (e.g. a replayed
      // stream_split, or a db_load raced ahead). Only push when absent.
      const exists = state.some(
        (m) => m.role === 'assistant' && (String(m.id) === String(action.messageId) || m._dbMessageId === action.messageId),
      )
      if (!exists) {
        state.push({
          role: 'assistant',
          id: action.messageId,
          content: '',
          blocks: [],
          streaming: true,
          createdAt: new Date().toISOString(),
          seq: nextClientSeq(),
          _dbMessageId: action.messageId,
        } as ChatMessage)
      }
      sortMessages(state)
      return state
    }
    case 'ws_user_message': {
      const data = action.data
      const myClientId = typeof localStorage !== 'undefined' ? localStorage.getItem('clawbench_client_id') : null
      if (data.senderClientId && data.senderClientId === myClientId) return state
      const userContent = data.content || ''
      const userFiles: FileEntry[] = (data.files || []).map((f) => typeof f === 'string' ? { path: f, isDir: false } : f)
      const msgId = data.messageId || 0
      const remoteQueueId = data.queueId || ''
      // Identity is the DB id, or the queueId tying this announcement to the
      // optimistic bubble that asked for it. Text is NEVER identity: different
      // messages legitimately share text (the same prompt sent three times), and
      // matching on it silently swallowed the 2nd and 3rd — the reported "queued
      // messages only appear once the whole queue finishes". They surfaced later
      // only because a final loadHistory rebuilt from the DB, which had them all
      // along.
      //
      // So an announcement that carries identity is decided by identity alone.
      // The content fallback survives ONLY for an announcement with neither id
      // (a legacy/IM path), where it remains the last-resort guard against
      // duplicating this device's own optimistic bubble.
      const hasIdentity = msgId > 0 || remoteQueueId !== ''
      const alreadyExists = state.some((m) => {
        if (m.role !== 'user') return false
        if (msgId > 0 && m.id === msgId) return true
        if (remoteQueueId && (m.id === remoteQueueId || m.queueId === remoteQueueId)) return true
        if (hasIdentity) return false
        // Content is only a dedup key when it actually identifies the message.
        // An attachment-only message (a file/image sent from IM) has content "",
        // so matching on it would collapse every such message into the first
        // one and silently drop files sent from another device.
        if (userContent !== '' && m.content === userContent && !m._remote) return true
        return false
      })
      if (alreadyExists) return state
      state.push({
        role: 'user',
        id: msgId > 0 ? msgId : `remote-${Date.now()}-${Math.random().toString(36).slice(2, 8)}`,
        content: userContent,
        blocks: userContent ? [{ type: 'text', text: userContent }] : [],
        files: userFiles,
        createdAt: new Date().toISOString(),
        _remote: true,
        ...(data.backend ? { backend: data.backend } : {}),
        ...(remoteQueueId ? { _remoteQueueId: remoteQueueId } : {}),
        ...(data.injected ? { injected: true } : {}),
        ...(data.source ? { source: data.source } : {}),
        seq: nextClientSeq(),
      } as ChatMessage)
      sortMessages(state)
      return state
    }
    case 'ws_system_message': {
      // A role='system' timeline row (group membership change) — render it as a
      // centered row. Identity is the DB id: a replayed/duplicate delivery must
      // not append a second row. Text is never the key (two membership events
      // can legitimately share text, e.g. the same member rejoining twice).
      const sysData = action.data
      const sysMsgId = sysData.messageId || 0
      const sysContent = sysData.content || ''
      const sysExists = state.some(
        (m) => m.role === 'system' && sysMsgId > 0 && m.id === sysMsgId,
      )
      if (sysExists) return state
      state.push({
        role: 'system',
        id: sysMsgId > 0 ? sysMsgId : `system-${Date.now()}-${Math.random().toString(36).slice(2, 8)}`,
        content: sysContent,
        blocks: sysContent ? [{ type: 'text', text: sysContent }] : [],
        createdAt: new Date().toISOString(),
        seq: nextClientSeq(),
      } as ChatMessage)
      sortMessages(state)
      return state
    }
    case 'ws_queue_drain': {
      finalizeStreamingForDrain(state)
      return state
    }
    case 'stream_finalize': {
      forceCleanupStreamingState(state, { onRenderNeeded: () => {} }, action.messageId)
      return state
    }
    case 'ws_final_blocks': {
      // The server has persisted this turn and is handing over the row's final
      // content. Adopt it verbatim: the live copy and the DB row are the same
      // reply in different shapes (the live one still carries raw
      // <clawbench-ask-question> spans), and comparing those shapes by text is
      // what used to render the reply twice.
      //
      // Resolve by id against ANY assistant message, not just a streaming one:
      // a group member's stream_finalize can land before this frame, and the
      // content is still the same row.
      const target = action.messageId
        ? state.find((m) => m.role === 'assistant' && String(m.id) === String(action.messageId))
        : findStreamingMsg(state)
      if (!target) return state
      // Client-synthesized error banners (ws_error) are not part of the
      // server's reply — the executor never accumulated them, so the DB row
      // cannot carry them. Dropping them here would erase the only explanation
      // the user got for a failed turn.
      const liveErrors = (target.blocks ?? []).filter(
        (b) => b.type === 'error' && !action.blocks.some((nb) => nb.type === 'error' && nb.text === b.text),
      )
      target.blocks = [...action.blocks.map((b) => ({ ...b })), ...liveErrors]
      target._blocksFinal = true
      return state
    }
    // ── Block-level: mutate the streaming message's blocks in place ──
    case 'ws_content': {
      const sm = resolveStreamingMsg(state, action.messageId)
      if (!sm) return state
      const blocks = sm.blocks!
      const parent = action.parentToolCallId
      // An empty delta must not open a block. Appending it to an existing block
      // is a no-op anyway, and opening one produces `{type:'text', text:''}` —
      // which the backend persists WITHOUT a `text` key (`omitempty`), so a
      // reload hands the renderer undefined and blanks the message. Mirrors
      // AccumulateBlock's guard (and ws_thinking's below).
      if (!action.text) return state
      const existingText = findBlockByTypeBackward(blocks, 'text', parent)
      if (existingText) {
        existingText.text += action.text
        // Late member attribution, mirroring the backend's AccumulateBlock: a
        // member's text block can open on a frame that lost the member name and
        // only a LATER delta of the same block carries it. Without this the live
        // block stays unattributed while the reloaded (DB) one is attributed, so
        // the narration renders flat in the lead's timeline.
        fillMemberAttribution(existingText, action.memberName, action.memberColor)
      } else blocks.push({
        type: 'text',
        text: action.text,
        ...(parent ? { parent_tool_call_id: parent } : {}),
        ...(action.memberName ? { member_name: action.memberName } : {}),
        ...(action.memberColor ? { member_color: action.memberColor } : {}),
      })
      return state
    }
    case 'ws_thinking': {
      const sm = resolveStreamingMsg(state, action.messageId)
      if (!sm) return state
      const blocks = sm.blocks!
      const parent = action.parentToolCallId
      // An empty delta must not open a block: it would render as an empty
      // spinner, and appending it to an existing block is a no-op anyway.
      // Mirrors AccumulateBlock's guard — the backend coalescer filters the WS
      // frame but the accumulator sees raw events, so both layers guard.
      if (!action.text) return state
      // Locate the target by wire id first, falling back to the positional scan
      // only for a block with no id yet. See findThinkingTarget for why a pure
      // positional scan created a second block with the same think_id — the
      // reported "top thinking block frozen forever".
      appendThinkingDelta(
        blocks,
        action.text,
        action.thinkId,
        parent,
        () => findBlockByTypeBackward(blocks, 'thinking', parent),
        // `_key` remains the fallback identity for a server that does not send
        // think_id yet (see computeStableBlockKey). Agent Team attribution rides
        // along so the block's accent matches its member.
        {
          ...(action.key ? { _key: action.key } : {}),
          ...(action.memberName ? { member_name: action.memberName } : {}),
          ...(action.memberColor ? { member_color: action.memberColor } : {}),
        },
      )
      return state
    }
    case 'ws_error': {
      // Display an error block. Prefer the live streaming assistant; when the
      // stream already ended (findStreamingMsg is null — e.g. a backend crash
      // after the last 'done'), append the error to the LAST assistant message
      // so the user sees it immediately instead of only after a reload.
      const errorBlock: ContentBlock = { type: 'error', text: action.text || 'Unknown error' }
      if (action.reason) errorBlock.reason = action.reason
      if (action.errorCode) errorBlock.error_code = action.errorCode
      if (action.httpStatus) errorBlock.http_status = action.httpStatus
      if (action.errorSource) errorBlock.error_source = action.errorSource
      if (action.errorDetail) errorBlock.error_detail = action.errorDetail
      if (action.loginCmd) errorBlock.login_cmd = action.loginCmd
      if (action.loginHint) errorBlock.login_hint = action.loginHint
      if (action.backend) errorBlock.backend = action.backend
      if (action.loginQR) errorBlock.login_qr = true
      // Route to the erroring stream when its id is known (concurrent streams:
      // an error must not overwrite a live sibling's bubble). Fall back to the
      // legacy single-stream / last-assistant placement otherwise.
      const sm = resolveStreamingMsg(state, action.messageId)
      if (sm) {
        sm.blocks = [errorBlock]
        return state
      }
      for (let i = state.length - 1; i >= 0; i--) {
        const m = state[i]
        if (m.role === 'assistant') {
          if (!m.blocks) m.blocks = []
          // Replace empty/placeholder blocks with the error; otherwise append.
          const hasContent = m.blocks.some((b) => b.type === 'text' && (b as { text?: string }).text)
          if (!hasContent && !m.streaming) m.blocks = [errorBlock]
          else m.blocks.push(errorBlock)
          return state
        }
      }
      // No assistant message at all — create one.
      state.push({
        role: 'assistant', id: generateDrainId(), content: '', blocks: [errorBlock],
        streaming: false, seq: nextClientSeq(),
      })
      sortMessages(state)
      return state
    }
    case 'ws_thinking_done': {
      const sm = resolveStreamingMsg(state, action.messageId)
      if (!sm || !sm.blocks) return state
      // Marks the most recently emitted thinking block OF THIS PARENT as done.
      // The parent filter matters with concurrent sub-agents: an unfiltered
      // "last thinking block" let agent B's completion mark agent A's block,
      // leaving B's own block done=false — rendered as a perpetual spinner once
      // the DB marker is adopted. Other parents' blocks are stepped over
      // (interleaving noise).
      //
      // Deliberately NO tool_use boundary, mirroring the backend's
      // AccumulateBlock. A tool_use does not end the search: the ACP think-tool
      // path emits thinking_done once when the ToolCall arrives (before its
      // tool_use is appended) and AGAIN when the think tool completes — by then
      // the tool_use is already in the array, so a boundary would stop the scan
      // short and leave the block spinning for the rest of the turn. The
      // backend was changed to match; the two must not diverge.
      const parent = action.parentToolCallId || ''
      for (let i = sm.blocks.length - 1; i >= 0; i--) {
        const b = sm.blocks[i]
        if ((b.parent_tool_call_id || '') !== parent) continue
        if (b.type === 'thinking') {
          b.done = true
          // The block is finished, so it is no longer streaming: drop the
          // in_progress flag that a switch-adopted marker may carry. Leaving it
          // set would keep the block in its "still coming" render state.
          delete b.in_progress
          break
        }
      }
      return state
    }
    case 'ws_content_reset': {
      const sm = resolveStreamingMsg(state, action.messageId)
      if (!sm) return state
      sm.blocks = []
      sm.metadata = undefined
      return state
    }
    case 'ws_tool_use': {
      const sm = resolveStreamingMsg(state, action.messageId)
      if (!sm) return state
      const data = action.data
      const blocks = sm.blocks!
      const existing = blocks.find((b) => b.type === 'tool_use' && b.id === data.id)
      if (existing) {
        if (data.input && Object.keys(data.input).length > 0) existing.input = data.input
        if (data.name) existing.name = data.name
        if (data.status !== undefined) existing.status = data.status
        // Assigned, never only raised: the frame that starts a queued call
        // carries queued=false and must clear it. Only tool_use frames touch
        // this — a progress frame cannot un-queue a call that never started.
        if (data.queued !== undefined) existing.queued = data.queued
        if (data.summary !== undefined) existing.summary = data.summary
        if (data.display_name !== undefined) existing.display_name = data.display_name
        if (data.file_path !== undefined) existing.file_path = data.file_path
        if (data.duration_ms !== undefined) existing.duration_ms = data.duration_ms
        if (data.parent_tool_call_id) existing.parent_tool_call_id = data.parent_tool_call_id
        if (data.member_name) existing.member_name = data.member_name
        if (data.member_color) existing.member_color = data.member_color
        if (data.done) existing.done = true
      } else {
        blocks.push({
          type: 'tool_use',
          name: data.name,
          id: data.id,
          input: data.input,
          done: data.done ?? false,
          ...(data.queued ? { queued: true } : {}),
          ...(data.status ? { status: data.status } : {}),
          ...(data.summary ? { summary: data.summary } : {}),
          ...(data.display_name ? { display_name: data.display_name } : {}),
          ...(data.file_path ? { file_path: data.file_path } : {}),
          ...(data.duration_ms !== undefined ? { duration_ms: data.duration_ms } : {}),
          ...(data.parent_tool_call_id ? { parent_tool_call_id: data.parent_tool_call_id } : {}),
          ...(data.member_name ? { member_name: data.member_name } : {}),
          ...(data.member_color ? { member_color: data.member_color } : {}),
        } as ContentBlock)
      }
      return state
    }
    case 'ws_tool_result': {
      const sm = resolveStreamingMsg(state, action.messageId)
      if (!sm || !sm.blocks) return state
      const data = action.data
      const block = sm.blocks.find((b) => b.type === 'tool_use' && b.id === data.id)
      if (block) {
        if (data.name) block.name = data.name
        if (data.status !== undefined) block.status = data.status
        if (data.parent_tool_call_id) block.parent_tool_call_id = data.parent_tool_call_id
        if (data.member_name) block.member_name = data.member_name
        if (data.member_color) block.member_color = data.member_color
        block.done = true
        if (data.duration_ms !== undefined) block.duration_ms = data.duration_ms
      }
      return state
    }
    case 'ws_metadata': {
      const sm = resolveStreamingMsg(state, action.messageId)
      if (sm) sm.metadata = action.metadata
      return state
    }
    case 'ws_warning': {
      const sm = resolveStreamingMsg(state, action.messageId)
      if (!sm) return state
      const warningBlock: ContentBlock = { type: 'warning', text: action.text }
      if (action.reason) warningBlock.reason = action.reason
      if (action.errorCode) warningBlock.error_code = action.errorCode
      if (action.httpStatus) warningBlock.http_status = action.httpStatus
      if (action.errorSource) warningBlock.error_source = action.errorSource
      if (action.errorDetail) warningBlock.error_detail = action.errorDetail
      if (action.loginCmd) warningBlock.login_cmd = action.loginCmd
      if (action.loginHint) warningBlock.login_hint = action.loginHint
      if (action.backend) warningBlock.backend = action.backend
      if (action.loginQR) warningBlock.login_qr = true
      sm.blocks!.push(warningBlock)
      return state
    }
    case 'db_load': {
      return rebuildFromDb(state, action.dbMessages, action.sessionRunning === true)
    }
    default:
      return state
  }
}
