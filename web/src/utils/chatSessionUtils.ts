/**
 * Pure functions extracted from useChatSession composable.
 * These have no Vue reactivity dependencies and can be tested in isolation.
 */
import { extractPlainText } from '@/utils/userMsgIndexUtils'

/**
 * Build a lightweight fingerprint of messages for change detection.
 * Used by polling to skip UI refresh when data is unchanged.
 */
export function buildMessageSnapshot(rawMsgs: Record<string, unknown>[]): string {
  return rawMsgs.map(m =>
    `${m.id ?? ''}:${m.role}:${((m.content as string) || '').length}:${m.createdAt || ''}:${m.streaming ? 1 : 0}`
  ).join('|')
}

/**
 * Parse raw message objects from API into the format used by the UI.
 * Adds blocks, metadata, cancelled, fromDB fields as needed.
 *
 * @param rawMsgs - Raw message objects from the API
 * @param onParseAssistantContent - Parser function for assistant message
 *   content. Receives `{ liveStreaming }` so it can preserve the `done` flag on
 *   a row that belongs to a turn which is STILL RUNNING (see chatBlocks.ts).
 * @param sessionRunning - Whether the session is currently running. When false,
 *   stale streaming flags from DB (e.g. orphaned streaming=1 from a crash) are
 *   stripped so the loading indicator doesn't appear on completed sessions.
 */
export function parseMessages(
  rawMsgs: Record<string, unknown>[],
  onParseAssistantContent: (content: string, opts?: { liveStreaming?: boolean }) => Record<string, unknown>,
  sessionRunning?: boolean
): Record<string, unknown>[] {
  return rawMsgs.map(msg => {
    if (msg.role === 'assistant') {
      // A streaming row on a still-running session is LIVE: its `done` flags
      // describe tools that may be mid-flight right now, so they must survive
      // parsing. (When the session is idle the same flag is stale — handled
      // below — and the row is historical, where a missing `done` is
      // meaningless and defaults to settled.)
      const liveStreaming = !!msg.streaming && sessionRunning !== false
      // Remember what the DB row itself said about streaming BEFORE the stale
      // flag is stripped below. rebuildFromDb uses this to tell a FINALIZED row
      // (streaming=0 in the DB — the turn is over, the row is the single source
      // of truth) from a snapshot that merely looked finalized because the
      // session went idle while the row was still streaming=1 (mid-finalize:
      // the row holds only the last rate-limited flush, so the live tail is
      // still newer and must be merged, not discarded).
      msg._dbStreaming = !!msg.streaming
      const { blocks, metadata, cancelled, stopped } = onParseAssistantContent(msg.content as string, { liveStreaming })
      msg.blocks = blocks
      if (metadata) msg.metadata = metadata
      if (cancelled) msg.cancelled = cancelled
      // A group member the user stopped on purpose ("stop this one"). Distinct
      // from `cancelled`: the bubble says "已停止发言", not "已取消".
      if (stopped) msg.stopped = stopped
      if (msg.streaming) {
        if (sessionRunning === false) {
          // Session is not running — strip stale streaming flag from DB.
          // This prevents the loading indicator (three dots) from appearing
          // on messages from a completed/crashed session where FinalizeStreamingMessage
          // never ran (e.g. server crash, kill -9, or orphaned before cleanup).
          delete msg.streaming
        } else {
          msg.streaming = true
          msg.fromDB = true
        }
      }
    } else if (msg.role === 'user') {
      // User messages should never have streaming flag — strip if present
      if (msg.streaming) delete msg.streaming
      if (!msg.blocks) {
        // User messages may be plain text or JSON (e.g. from ACP LoadSession
        // sync/replay). Three shapes exist:
        //   - {"blocks":[...]} block format → parse into blocks directly.
        //   - Bare content-array / ACP notification wrapper JSON → unwrap to
        //     plain text so it never renders as a literal JSON string.
        //   - Plain text → wrapped in a single text block.
        const contentStr = typeof msg.content === 'string' ? msg.content : null
        if (contentStr && contentStr.startsWith('{"blocks":')) {
          const { blocks } = onParseAssistantContent(contentStr)
          // Unwrap nested JSON serializations embedded in text blocks (dirty
          // data from early sync versions or certain ACP agents), regardless
          // of whether the parser does it.
          msg.blocks = unwrapTextBlocks(Array.isArray(blocks) ? blocks : [])
        } else if (contentStr && (contentStr.trim().startsWith('{') || contentStr.trim().startsWith('['))) {
          // Unwrap any other JSON wrapper shape (content array, ACP
          // notification, nested dirty data) to its real text.
          msg.blocks = msg.content ? [{ type: 'text', text: extractPlainText(contentStr) }] : []
        } else {
          msg.blocks = msg.content ? [{ type: 'text', text: msg.content }] : []
        }
      }
    }
    return msg
  })
}

/**
 * Unwrap nested JSON serializations embedded in a message's text blocks.
 * Historical sync data (or certain ACP agents) stored a serialized JSON string
 * (e.g. an ACP notification) inside a text block's `text` field; without this
 * the block would render as a literal JSON string.
 */
export function unwrapTextBlocks(blocks: Record<string, unknown>[]): Record<string, unknown>[] {
  if (!Array.isArray(blocks)) return blocks
  return blocks.map(b => {
    if (b && typeof b === 'object' && b.type === 'text' && typeof b.text === 'string') {
      return { ...b, text: extractPlainText(b.text) }
    }
    return b
  })
}

/**
 * Whether a queued message's single action should be "insert into the current
 * reply" (true) or "interrupt and send" (false).
 *
 * The answer is the AGENT's capability, nothing else. It used to also require
 * "runs over ACP", because injection only existed as an ACP extension and the
 * in-process built-in agent had no connection — a capable flag on a non-ACP
 * agent could not actually land. That is no longer true: the built-in agent
 * injects through its own turn loop (ai.InProcessMidTurnInjector), so the
 * capability bit is the whole truth for both transports. Keeping the transport
 * check would hide the button for the one backend that now supports it.
 *
 * An agent the client has not fetched yet reports supportsMidTurn=false, so the
 * mount-before-/api/agents window stays on "interrupt" rather than optimistically
 * promising an insert.
 *
 * A GROUP session is forced to interrupt regardless. A group turn is a
 * multi-round loop with no single running reply to join, and the inject
 * endpoint resolves the connection by the session id it is given — but every
 * group member runs on its own connection keyed by the MEMBER row id, so the
 * group id has no connection and insertion always declines. Showing "insert"
 * there would promise something that can never work.
 */
export function resolveMidTurnSupported(
  isGroupSession: boolean,
  agentSupportsMidTurn: boolean,
): boolean {
  return !isGroupSession && agentSupportsMidTurn
}
