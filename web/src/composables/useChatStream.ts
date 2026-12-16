import { onUnmounted, watch, type Ref } from 'vue'
import { appLog, diagLog } from '@/utils/appLog'
import { jankMark } from '@/utils/jankMonitor'
import { isStreamSeqGap } from '@/utils/chatStreamSeq'
import { StreamFrameScheduler } from '@/utils/streamFrameScheduler'
import { useGlobalEvents } from './useGlobalEvents'
import { gt } from '@/composables/useLocale'
import { updateModeState, updateAvailableModes, updateCommandState, updateAvailableThinkingEfforts, reconcileThinkingEffort, reconcileModelSelection, currentAgentId, currentModelId, updateUsageState, setConfigOptions } from './useSessionIdentity'
import { updateACPModelList, applyResolvedModelList } from './useAgents'
import { updatePlanEntries } from './usePlanProgress'
import type { ToastIconKey } from './useToast'
import { updateTeamState } from './useTeamState'
import { isFileModifyingTool, forceCleanupStreamingState as _forceCleanupStreamingState, findStreamingMsg, resolveStreamingMsg, isAskQuestionTool, isElicitationRequest, closeToolAsInterrupted, messageText, nextClientSeq, untrackInFlightSend, type ChatMessage, type ChatMessageAction, type ContentBlock, type ContentEventData, type ThinkingEventData, type ToolUseEventData, type QueueEventData, type ErrorEventData } from '@/utils/chatStreamUtils.ts'
import type { FileEntry } from '@/utils/fileAttachmentUtils'
import type { ChatStreamEventData } from '@/utils/chatStreamUtils.ts'
import { ToolUseWatchdog } from '@/utils/toolUseWatchdog'
import { markCancelRequested, reportCancelRoundTrip } from '@/utils/cancelRoundTrip'
import { addQueued, removeQueued, removeQueuedMany, getQueue, setQueueOrder } from '@/composables/useMessageQueue.ts'
import { clearThinkingCache } from '@/composables/useThinkingContent.ts'
import { showRetryNotice, clearRetryNotice } from '@/composables/useRetryNotice'

const TAG = 'ChatStream'

/**
 * Event types that mean "the turn is progressing or over", i.e. the transient
 * retry notice no longer applies. Kept as one set so a new terminal type cannot
 * silently leave the notice on screen forever.
 */
const RETRY_NOTICE_END_TYPES = new Set([
  'stream_start',
  'content',
  'thinking',
  'tool_use',
  'tool_result',
  'done',
  'replay_done',
  'cancelled',
  'error',
  'warning',
])

export interface StreamEndOptions {
  /**
   * True when this terminal frame came from the server's reconnect replay
   * buffer, i.e. the turn ended while THIS client was disconnected. The UI must
   * still finalize (that is the only terminal event this client will get), but
   * anything that ANNOUNCES a completion — chime, read-aloud, toast — must not
   * fire: the user was not watching. On mobile the replay arrives right after
   * the app becomes visible again, so a hidden-page deferral alone (#728) does
   * not cover it; this is how the host tells the two apart.
   */
  replayed?: boolean
}

export interface UseChatStreamOptions {
  messages: Ref<ChatMessage[]>
  /** Single write channel for the messages array (chatMessageReducer). */
  dispatch: (action: ChatMessageAction) => void
  currentSessionId: Ref<string>
  currentBackend: Ref<string>
  loading: Ref<boolean>
  onRenderNeeded: (forceFull?: boolean) => void
  onScrollBottom: (force?: boolean) => void
  /**
   * Re-read the session from the DB.
   *
   * `silent` means "converge only if something actually changed": the reload
   * compares a message snapshot and skips the UI refresh when it matches.
   * Recovery paths that fire on a timer (stall watchdog, stream-gap repair) must
   * pass it — otherwise every 30s of a silently-running turn re-renders the
   * whole conversation for nothing, which is what the jank log showed.
   */
  onLoadHistory: (opts?: { silent?: boolean }) => Promise<void>
  onMessage: () => void
  onOpen: () => void
  isOpen: Ref<boolean>
  /** See useChatSession's option of the same name. */
  onParseAssistantContent: (content: string, opts?: { liveStreaming?: boolean }) => { blocks: ContentBlock[]; metadata?: Record<string, unknown>; cancelled?: boolean; stopped?: boolean }
  onToast: (msg: string, opts?: { icon?: ToastIconKey; type?: string; duration?: number; onClick?: () => void }) => void
  onNotification: (title: string, opts?: { body?: string; onClick?: () => void }) => void
  onStreamEnd?: (reason: 'done' | 'cancelled' | 'error', opts?: StreamEndOptions) => void
  /**
   * Fires at every "producer turn ended" boundary for the current session — a
   * reply just finalized (stamping its completed_at), so the session is
   * momentarily unread. Two sources:
   *   - queue_drain: the previous turn's reply finalized and the next queued
   *     message is starting;
   *   - stream_finalize: one group member turn finalized (a group run finalizes
   *     one member at a time; the terminal `done` fires only once at the end).
   * The host decides whether the user was watching and should therefore clear
   * the unread state — the backend cannot know (a queued message may come from
   * another device, and a member reply may finalize while the user is away).
   * Never fires for replayed events (the user was disconnected then, so the
   * badge must survive).
   */
  onTurnBoundary?: (sessionId: string) => void
  onFileModified?: (filePath: string) => void
  onExtractScheduledTasks?: (msgs: ChatMessage[]) => void
  onToolResult?: (toolId: string) => void
  onToolUpdate?: (toolId: string) => void
  onReplayDone?: () => void
  /**
   * Fires when ONE producer turn finalizes via `stream_finalize` (a group
   * chat emits one per member turn, while the terminal `done` fires only once
   * after the whole run). The host uses it to trigger per-speaker auto-speech:
   * reading only at `done` would hear just the last member of a group run.
   * Receives the finalized message id so the host can resolve its speaker.
   */
  onMemberFinalize?: (messageId: number) => void
  /**
   * Fires for every LIVE text delta of the current session's reply, before the
   * turn is over.
   *
   * 「输出过程中朗读」需要这段文字才能边输出边读：它不做摘要，只在流上把文字
   * 按句切段送 TTS。放在这里而不是让朗读自己去读 messages 数组，是因为增量只有
   * 这一处能拿到（数组里是拼好的整段文本，逐帧 diff 反而更容易错）。
   *
   * 重放（replayed）的增量不回调：那是断线期间发生的内容，回来再从头念一遍就是
   * 又一次过期播报（与 `onMemberFinalize` 同一个理由）。
   */
  onStreamContent?: (delta: string, messageId?: number) => void
  /** 回复被重置（重试）时回调：流式朗读要丢掉已经攒下的半段文字。 */
  onStreamContentReset?: (messageId?: number) => void
}

export function useChatStream(options: UseChatStreamOptions) {
  const {
    messages,
    dispatch,
    currentSessionId,
    currentBackend,
    loading,
    onRenderNeeded,
    onScrollBottom,
    onLoadHistory,
    onMessage,
    onOpen,
    isOpen,
    onNotification,
    onStreamEnd,
    onTurnBoundary,
    onFileModified,
    onExtractScheduledTasks,
    onToolResult,
    onToolUpdate,
    onReplayDone,
    onMemberFinalize,
    onStreamContent,
    onStreamContentReset,
  } = options

  const renderScheduler = new StreamFrameScheduler()
  // Fallback for a native AskUserQuestion card, which never receives a
  // tool_result (the answer comes back as a chat message). Everything else
  // reports a result or is closed by the turn's terminal path — see the
  // tool_use handler.
  const toolUseWatchdog = new ToolUseWatchdog()
  // Counter for assigning stable _key to thinking blocks during streaming
  let thinkingBlockCounter = 0
  // Whether the WS subscription to a session is live. Persistent: set on session
  // open, cleared on session switch/unmount, re-established on WS reconnect.
  let isSubscribed = false
  let subscribedSessionId: string | null = null

  const ASK_CARD_FALLBACK_MS = 30000 // no answer event for 30s => stop the card's spinner

  // Set when a `stream_start` opens this turn's bubble BEFORE the sender's POST
  // resolves (the WS routinely beats the HTTP response). connectStream then has
  // to adopt that bubble instead of treating it as a leftover from a previous
  // turn — see connectStream. Cleared as soon as it is consumed, so it can only
  // ever describe the stream that is already open.
  let liveStreamOpenedForSend = false

  // ── Stream stall watchdog ──
  //
  // A subscription can be silently lost server-side (WS reconnect replaced the
  // connection before its re-subscribe landed, App backgrounded and dropped the
  // StreamHub subscriber, the session list lagged so runReload wrongly tore the
  // subscription down). The run keeps going and the backend keeps writing to the
  // DB, but every content/done event is dropped with `reason=no_subscribers`, so
  // the UI sits on a spinner forever — until a manual refresh reads the DB and
  // reveals the reply was complete long ago.
  //
  // There is no other self-healing path: the frontend has no stream inactivity
  // timeout (an earlier 30s one was removed because a genuinely idle session is
  // normal) and the polling fallback was deleted. This watchdog closes that gap
  // without resurrecting the old "reload on any silence" behaviour:
  //
  //   * It only acts while we believe a turn is in flight (loading=true) AND the
  //     panel is visible — an idle session and a backgrounded tab are untouched.
  //   * "Progress" = ANY event delivered for our session, including housekeeping.
  //     That is deliberate and is the opposite of the backend ACP watchdog, which
  //     had to EXCLUDE housekeeping because its heartbeat kept arriving while the
  //     model was dead. Here the failure being detected is a lost SUBSCRIPTION,
  //     and housekeeping is fanned out through the same HasSubscribers gate as
  //     content — so if the subscription were gone, the heartbeat would be gone
  //     too. Receiving anything therefore proves the transport works and the
  //     silence is the backend's (a long tool/subagent), which must NOT be
  //     "recovered" as if the subscription had dropped.
  //   * The recovery is NON-destructive and idempotent — resubscribe (re-triggers
  //     the server's OnSubscribe → stream_start re-emit) + an authoritative
  //     history reload. It never finalizes the turn, so a long-running tool or
  //     subagent keeps its spinner (unlike the removed timeout, which killed it).
  //     A turn that is legitimately silent for >STREAM_STALL_MS (e.g. a Claude
  //     subagent whose inner events are not forwarded to the parent wire) will
  //     trip the bounded attempts below; that is a few harmless reloads, not a
  //     failure.
  //   * Attempts are bounded per turn so a genuinely hung backend cannot cause an
  //     endless reload loop; the log line is the diagnostic breadcrumb.
  const STREAM_STALL_MS = 120000 // no event at all for 2min => suspect a lost subscription
  const STREAM_STALL_CHECK_MS = 30000
  const MAX_STALL_RECOVERIES = 3

  let lastProgressAt = 0
  let stallRecoveries = 0
  let stallRecoveryInFlight = false
  let stallWatchTimer: ReturnType<typeof setInterval> | null = null

  /** Record that the model produced real progress (resets the stall window). */
  function noteStreamProgress() {
    lastProgressAt = Date.now()
  }

  /** Reset the stall window (and, for a genuinely new turn, the budget). */
  function resetStallWatch() {
    lastProgressAt = Date.now()
    stallRecoveries = 0
  }

  /**
   * Reset only the stall WINDOW, leaving the recovery budget alone.
   *
   * Used by connectStream, which is also called mid-turn: a queued message sent
   * while a run is in flight re-connects the stream with
   * `reuseExistingStreaming`. Refilling the budget there would let a user bypass
   * the "bounded per turn" cap indefinitely by sending during a hung turn. The
   * budget belongs to the `loading` watcher, which resets it only on a genuine
   * turn boundary.
   */
  function resetStallWindow() {
    lastProgressAt = Date.now()
  }

  function checkStreamStall() {
    // Only an in-flight turn on a visible panel can be "stuck". An idle session
    // legitimately produces nothing, and a hidden panel is recovered by the
    // foreground resync instead.
    if (!loading.value || !isOpen.value) return
    if (stallRecoveryInFlight) return
    if (!currentSessionId.value) return
    // First observation of an in-flight turn: start the window from here. Any
    // entry path (send, session opened mid-stream, App foreground) is covered,
    // so no explicit "turn started" hook is needed.
    if (!lastProgressAt) { lastProgressAt = Date.now(); return }
    const silentFor = Date.now() - lastProgressAt
    if (silentFor < STREAM_STALL_MS) return
    // DIAG (stuck top thinking block): the watchdog firing IS the definition of
    // "stuck" — dump every thinking block's full decision state here, so the
    // next report shows which shape it is without any further guessing:
    //   done=false + in_progress  → backend never finished it (or its
    //                               thinking_done was dropped in transit)
    //   done=false + no flag      → frontend-created block the backend does not
    //                               know about (so a reload drops it)
    //   done=true  + no cached    → lazy-load never ran / 404'd
    try {
      const sm = findStreamingMsg(messages.value)
      const thinks = (sm?.blocks || []).filter((b: ContentBlock) => b?.type === 'thinking')
      diagLog(TAG, `stall: silent=${silentFor}ms sid=${currentSessionId.value} streamingMsg=${sm ? sm.id : 'none'} blocks=${sm?.blocks?.length ?? 0} thinking=${thinks.length}`)
      thinks.forEach((b: ContentBlock, i: number) => {
        diagLog(TAG, `stall block[${i}]: done=${b.done} in_progress=${b.in_progress} think_id=${b.think_id || '-'} textLen=${(typeof b.text === 'string' ? b.text : '').length} parent=${b.parent_tool_call_id || 'TOP'} _key=${b._key || '-'}`)
      })
    } catch (e) {
      diagLog(TAG, `stall dump failed: ${e instanceof Error ? e.message : String(e)}`)
    }
    if (stallRecoveries >= MAX_STALL_RECOVERIES) {
      // Logged once per turn, then silent: the budget is exhausted, stop
      // hammering. It is restored when a NEW turn starts — see the `loading`
      // watcher, which is the authoritative turn boundary.
      if (stallRecoveries === MAX_STALL_RECOVERIES) {
        stallRecoveries++
        appLog.w(TAG, `stream silent ${silentFor}ms — recovery budget exhausted (${MAX_STALL_RECOVERIES}), giving up until a new turn starts`)
      }
      return
    }
    stallRecoveries++
    // Reset the window BEFORE acting so the next tick cannot re-fire while the
    // reload is still in flight.
    lastProgressAt = Date.now()
    stallRecoveryInFlight = true
    const sid = currentSessionId.value
    appLog.w(TAG, `stream silent ${silentFor}ms with a turn in flight — recovering (attempt ${stallRecoveries}/${MAX_STALL_RECOVERIES}, session=${sid})`)
    try {
      // Resubscribe forces the server to re-emit stream_start/state for a run
      // that is still going; the reload converges the UI to the DB if it ended.
      resubscribe(sid)
    } catch {
      // sendWsMessage can throw synchronously when the socket transitions
      // between its readyState check and the send. Swallowing it here matters:
      // an escaping throw would skip the promise chain below, leaving
      // stallRecoveryInFlight stuck true and permanently disarming the watchdog.
    }
    Promise.resolve()
      .then(() => onLoadHistory({ silent: true }))
      .catch(() => { /* non-critical: the subscription repair already happened */ })
      .finally(() => { stallRecoveryInFlight = false })
  }

  function startStallWatch() {
    if (stallWatchTimer) return
    stallWatchTimer = setInterval(checkStreamStall, STREAM_STALL_CHECK_MS)
  }

  function stopStallWatch() {
    if (stallWatchTimer) {
      clearInterval(stallWatchTimer)
      stallWatchTimer = null
    }
  }

  const { onEvent, sendWsMessage, connected, isReplayingEvents } = useGlobalEvents()

  function debouncedRender() {
    // Panel not visible: drop any pending render/scroll — data still accumulates
    // and rendering catches up when the tab becomes active (loadHistory on
    // re-activate). The cancels must stay on this branch: they are what
    // discards work already queued before the panel was hidden.
    if (!isOpen.value) {
      renderScheduler.cancel('render')
      renderScheduler.cancel('scroll')
      return
    }
    // No cancel before scheduling. `schedule` already replaces a pending
    // callback of the same name, and cancelling here had a nasty side effect:
    // when the cancel emptied the queue it also called `cancelAnimationFrame`,
    // so every stream event destroyed the pending frame and requested a new
    // one. At ~180 events/s that was ~2,900 cancel+request round trips per
    // 19s window (measured: 799ms of main-thread self time in
    // `cancelAnimationFrame`) for the same 290 frames. Leaving the frame
    // pending lets the events coalesce into it as intended.
    renderScheduler.schedule('render', onRenderNeeded)
    // Streaming context: content is still arriving, so the viewport should
    // follow even if the container height hasn't grown to the bottom yet.
    renderScheduler.schedule('scroll', () => onScrollBottom(false))
  }

  // ── Subscription (decoupled from streaming state) ──
  // The WS subscription is persistent for the open session: established on
  // session open, torn down on session switch/unmount, re-established on WS
  // reconnect (the backend clears all subscriptions on disconnect). It no
  // longer tracks whether an AI stream is active.

  /** Subscribe to a session's WS events (deduped: same session → no-op). */
  function subscribe(sessionId: string | null) {
    if (!sessionId) return
    if (isSubscribed && subscribedSessionId === sessionId) return
    if (isSubscribed && subscribedSessionId !== sessionId) {
      if (subscribedSessionId) {
        sendWsMessage({ type: 'unsubscribe', session_id: subscribedSessionId })
      }
    }
    sendWsMessage({ type: 'subscribe', session_id: sessionId })
    subscribedSessionId = sessionId
    isSubscribed = true
  }

  /**
   * Re-establish the WS subscription for a session even when the frontend
   * already believes it is subscribed. subscribe() dedupes (same session →
   * no-op), so it cannot repair a subscription the SERVER side dropped — e.g.
   * the backend cleared the StreamHub subscriber when the App-mode WS was
   * disconnected on background, or a connection-replace race wiped it. A fresh
   * `subscribe` message makes the server's OnSubscribe re-emit the running
   * stream's state (stream_start + ACP state), exactly like switching away and
   * back does.
   *
   * If the WS is not OPEN yet (send drops the message silently), the
   * subscribedSessionId/isSubscribed flags are already set, so the existing
   * watch(connected) false→true handler re-sends one subscribe — no pending
   * flag needed.
   */
  function resubscribe(sessionId: string | null) {
    if (!sessionId) return
    if (isSubscribed && subscribedSessionId && subscribedSessionId !== sessionId) {
      sendWsMessage({ type: 'unsubscribe', session_id: subscribedSessionId })
    }
    sendWsMessage({ type: 'subscribe', session_id: sessionId })
    subscribedSessionId = sessionId
    isSubscribed = true
  }

  /** Unsubscribe from the current session (idempotent). */
  function unsubscribe() {
    if (isSubscribed && subscribedSessionId) {
      sendWsMessage({ type: 'unsubscribe', session_id: subscribedSessionId })
    }
    isSubscribed = false
    subscribedSessionId = null
  }

  /** Whether an assistant message carries any renderable content (text/thinking/tool blocks). */
  function messageHasContent(m: ChatMessage): boolean {
    return messageText(m) !== '' || !!m.blocks?.length
  }

  /** Ensure a streaming assistant placeholder exists for the current turn. */
  function ensureStreamingPlaceholder(options?: { reuseExistingStreaming?: boolean }) {
    const existingStreaming = findStreamingMsg(messages.value)

    // A stale streaming message left over from a previous turn (e.g. its
    // 'done' event was missed) must be finalized before we start a new one.
    // Otherwise connectStream would reuse it and keep appending content,
    // echoing all earlier replies into the current reply. Reuse is only
    // legitimate when explicitly opted in (enqueue/reconnect to a live stream).
    //
    // IMPORTANT: only finalize a stale streaming message when it actually
    // carries content. An EMPTY streaming message (no content, no blocks) may
    // be the legitimate placeholder this very turn's stream_start event just
    // created (WS can beat the sendMessage POST response) — finalizing it
    // would strip its streaming flag and then `findStreamingMsg` below fails,
    // so a SECOND placeholder with a drain-* id is created. Stream events
    // (tool_use/thinking/content) then append onto the drain-* message, and
    // clicking a tool on it sends message_id=drain-* → backend 400
    // (InvalidMessageId) → "详情暂不可用". Reusing the empty placeholder is
    // always safe: the stream_start placeholder has no stale content to leak.
    if (existingStreaming && !options?.reuseExistingStreaming) {
      const stale = messageHasContent(existingStreaming)
      if (stale) {
        // holdsCompleteTurn: false — the whole reason a leftover bubble is still
        // streaming is that its terminal event never reached this client. What
        // it holds is a prefix cut at whatever arrived last, NOT the finished
        // turn, so it must not claim completeness: `rebuildFromDb` would then
        // keep the prefix instead of the authoritative DB row (and, when the
        // row was summarized, the non-empty prefix suppressed both the summary
        // and the lazy-original fetch — the reply rendered truncated at a tool
        // call until a session switch rebuilt the array).
        //
        // This is the THIRD site with this invariant, alongside the safety net
        // in useChatSession and runReload's "no longer running" branch. All
        // three are "the terminal event was missed" paths and all three must
        // pass false; the terminal handlers (done/error/cancelled) keep the
        // default true.
        _forceCleanupStreamingState(
          messages.value,
          { onRenderNeeded, onExtractScheduledTasks },
          undefined,
          { holdsCompleteTurn: false },
        )
      }
    }

    // Ensure a streaming assistant message exists — create one if needed.
    // Ordering is by DB id (the question row was materialized before the reply),
    // so a transient placeholder simply sorts after all DB-backed messages.
    const streaming = findStreamingMsg(messages.value)
    if (!streaming) {
      const newStreaming: ChatMessage = {
        role: 'assistant' as const,
        id: `drain-${Date.now()}-${Math.random().toString(36).slice(2, 8)}`,
        content: '',
        blocks: [] as ContentBlock[],
        streaming: true,
        createdAt: new Date().toISOString(),
        backend: currentBackend.value,
        seq: nextClientSeq(),
      }
      // Single write channel: the reducer pushes + re-sorts.
      dispatch({ type: 'stream_placeholder', msg: newStreaming })
      thinkingBlockCounter = 0
      onRenderNeeded()
    } else if ((streaming as ChatMessage).fromDB) {
      delete (streaming as ChatMessage).fromDB
    }
    onScrollBottom(false)
  }

  /** Stop the active stream state (watchdog/counter) without touching the subscription. */
  function stopStreaming() {
    clearToolUseTimeouts()
    thinkingBlockCounter = 0
    // Make the stall watchdog inert for the inter-turn gap: an idle session
    // legitimately produces nothing, so the silence that follows a finished
    // turn must not look like a stall. The interval itself keeps running
    // (started once at setup): toggling it per turn would add a lifecycle that
    // has to be kept in sync with every exit path.
    //
    // The recovery BUDGET is owned by the `loading` watcher, not here — see its
    // comment. `loading` is the authoritative turn boundary, and it is the only
    // signal that also covers turn ends which never call stopStreaming (a
    // history response reporting the run finished).
    lastProgressAt = 0
  }

  function disconnectStream() {
    stopStreaming()
    // Events buffered for a placeholder that never appeared belong to the
    // stream being torn down; keeping them would replay stale content into the
    // next stream this composable attaches to.
    clearBufferedEvents()
    // The live-bubble marker describes the stream being torn down; leaving it
    // set would make the next connectStream (another session's) adopt a stale
    // bubble instead of closing it.
    liveStreamOpenedForSend = false
    unsubscribe()
  }

  function clearToolUseTimeouts() {
    toolUseWatchdog.clearAll()
  }

  /**
   * Clean up streaming state for the current assistant message.
   * Delegates to the extracted pure function, then handles composable-specific
   * cleanup (tool_use timeouts, loading state).
   */

  function connectStream(sessionId: string, options?: { reuseExistingStreaming?: boolean }) {
    // Stop any previous turn's stream state, then start a fresh one.
    stopStreaming()
    // Start the stall window fresh, but do NOT refill the recovery budget here:
    // this is also the mid-turn path (a queued send re-connects with
    // reuseExistingStreaming), where refilling would let a user bypass the
    // per-turn cap. The budget is reset by the `loading` watcher on a real turn
    // boundary — which a normal send triggers (loading false→true) just above
    // this call.
    resetStallWindow()
    // The sender calls this AFTER its POST resolves, and the WS can beat that
    // response: this turn's `stream_start` then opens the bubble first and fills
    // it with thinking/tool frames before we get here. That bubble is LIVE, not
    // a leftover, so it must be reused — finalizing it (the stale-turn branch of
    // ensureStreamingPlaceholder) would leave an empty replacement and orphan
    // everything that follows, including the permission approval card a blocked
    // turn is waiting on. See liveStreamOpenedForSend.
    const liveOpened = liveStreamOpenedForSend
    liveStreamOpenedForSend = false
    // Discard events buffered for the PREVIOUS turn. They are replayed on the
    // next stream_start (the only replay trigger), so leaving them here means
    // that if the previous turn never got a placeholder — the very case the
    // buffer exists for, and one where no terminal event arrives to clear it —
    // its stale content gets replayed into THIS turn's bubble when the new
    // stream_start lands. Same-session consecutive sends are the common path,
    // so this is not a corner case. Session switches already clear the buffer
    // via the watcher; this covers the case the watcher cannot see.
    //
    // Skipped when this turn's stream already opened: that stream_start already
    // drained the buffer, and anything buffered since then belongs to THIS turn.
    if (!liveOpened) clearBufferedEvents()
    ensureStreamingPlaceholder(liveOpened ? { reuseExistingStreaming: true } : options)
    // Subscribe (deduped) — connectStream now guarantees the subscription
    // exists without tearing it down on stream end.
    subscribe(sessionId)
  }

  // Diagnostic for stream events that arrive but are not applied.
  //
  // These drop points are all legitimate in themselves — events for another
  // session, or for a turn whose placeholder is gone — so they must not be
  // "fixed" by applying the event. But they were silent, which made the two
  // very different causes indistinguishable in logs:
  //   (a) the backend never sent the event, or
  //   (b) it arrived and we discarded it.
  // Only the second is ours to explain, and only while `loading` is true (we
  // believe a turn is in flight) is discarding suspicious — background sessions
  // legitimately have no placeholder here. So: log only in that state.
  const noteDroppedEvent = (eventType: string, reason: string) => {
    if (!loading.value) return
    appLog.w(TAG, `dropped ${eventType} while loading (${reason}) session=${currentSessionId.value}`)
  }

  /** Foreign session ids already reported — see handleChatStreamEvent. */
  const foreignSessionsSeen = new Set<string>()

  /** Last stream_seq seen per session (see the gap check in handleChatStreamEvent). */
  const sessionSeq = new Map<string, number>()
  let streamGapReloadAt = 0
  const STREAM_GAP_RELOAD_COOLDOWN_MS = 3000

  /** Fetch history once per burst after a detected hole in the stream. */
  function noteStreamGap(sessionId: string) {
    const now = Date.now()
    if (now - streamGapReloadAt < STREAM_GAP_RELOAD_COOLDOWN_MS) return
    streamGapReloadAt = now
    appLog.w(TAG, `stream gap detected (session ${sessionId}) — reloading history to recover the missing stretch`)
    // Silent: the missed stretch means the DB snapshot DOES differ, so the
    // reload still applies; when it does not differ there is nothing to repair
    // and re-rendering the whole conversation would be pure waste.
    Promise.resolve()
      .then(() => onLoadHistory({ silent: true }))
      .catch(() => { /* the re-render from DB is best-effort */ })
  }

  // Content events that arrived before their placeholder existed.
  //
  // `content` / `thinking` / tool events carry no message id, so the only way to
  // apply them is to find the streaming message. When `stream_start` is delayed
  // or lost, they used to be discarded — the user then saw an empty reply (or a
  // reply missing its first chunks) even though the backend produced it.
  //
  // They are buffered instead and replayed once the placeholder exists. The
  // buffer is bounded: if no placeholder ever appears (a genuinely lost
  // stream_start), the run's events must not accumulate without limit.
  type BufferedStreamEvent = { sessionId: string; eventType: string; payload: Record<string, unknown>; messageId?: number }
  const MAX_BUFFERED_EVENTS = 200
  let pendingStreamEvents: BufferedStreamEvent[] = []
  let isReplayingBuffered = false

  const bufferEvent = (sessionId: string, eventType: string, payload: Record<string, unknown>, messageId?: number) => {
    if (pendingStreamEvents.length >= MAX_BUFFERED_EVENTS) {
      // Drop the oldest: the newest events are what the user is about to see,
      // and an unbounded buffer would leak for a stream that never starts.
      pendingStreamEvents.shift()
      appLog.w(TAG, `stream event buffer full (${MAX_BUFFERED_EVENTS}), dropped oldest before replay`)
    }
    pendingStreamEvents.push({ sessionId, eventType, payload, messageId })
  }

  // Buffered events belong to one session's in-flight turn, so they are
  // meaningless after a switch — and replaying them into another session's
  // placeholder would corrupt it.
  const clearBufferedEvents = () => {
    pendingStreamEvents = []
  }

  // Replay buffered events, in arrival order, once a placeholder exists.
  //
  // Re-invoking the same handler keeps ONE code path for applying an event, so
  // replay cannot drift from live handling. The buffer is cleared first: an
  // event that still cannot be applied must not be re-buffered and looped.
  //
  // `forMessageId` scopes the replay to ONE stream: under concurrent streams a
  // sibling's placeholder appearing must not drain THIS stream's buffered
  // deltas (they would be routed to the wrong bubble). Events with no stamped
  // id are only replayed when no id-scoped replay is requested (legacy path).
  const replayBufferedEvents = (forMessageId?: number) => {
    if (pendingStreamEvents.length === 0 || isReplayingBuffered) return
    if (!resolveStreamingMsg(messages.value, forMessageId)) return

    const queued: BufferedStreamEvent[] = []
    const rest: BufferedStreamEvent[] = []
    for (const item of pendingStreamEvents) {
      // Only a STAMPED event is id-scoped: it replays solely for its own stream,
      // so a sibling's buffered deltas are never drained into the wrong bubble.
      // An UNSTAMPED event (an older backend, or a test) has no stream identity,
      // so it replays for whatever placeholder appears — the legacy
      // single-stream behavior.
      if (forMessageId && item.messageId && item.messageId !== forMessageId) {
        rest.push(item)
      } else {
        queued.push(item)
      }
    }
    pendingStreamEvents = rest
    if (queued.length === 0) return
    isReplayingBuffered = true
    try {
      appLog.i(TAG, `replaying ${queued.length} buffered stream event(s) after placeholder appeared`)
      for (const item of queued) {
        handleChatStreamEvent('chat_stream', {
          session_id: item.sessionId,
          event_type: item.eventType,
          payload: item.payload,
          message_id: item.messageId,
        })
      }
    } finally {
      isReplayingBuffered = false
    }
  }

  // ── Chat-driven file refresh ──
  //
  // Fires `onFileModified` when a file-modifying tool (Write/Edit) finishes, so
  // the file preview can reload without waiting for the fsnotify channel.
  //
  // This is keyed on the TRANSITION into done, not on the event type, because
  // the terminal frame's type depends on the backend:
  //   - CLI / stream-json backends mark the `tool_use` event itself done
  //     (`Done: true` in the parser), so it arrives as `tool_use`.
  //   - ACP backends emit the initial ToolCall with Done:false and map the
  //     terminal ToolCallUpdate to `tool_result` (see mapACPToolCallUpdate:
  //     `if tool.Done { eventType = "tool_result" }`). Since every acp-stdio
  //     backend (codebuddy, claude, codex, qoder, kimi, …) works this way, an
  //     event-type check here silently disabled the refresh for all of them.
  //
  // `wasDone` guards the double-fire when a backend emits BOTH a done tool_use
  // and a terminal tool_result for the same tool id (the debouncer can forward
  // one while the parser already closed the block). Name and path fall back to
  // the live block, because the terminal frame is often slim.
  function maybeNotifyFileModified(
    data: ToolUseEventData,
    block: ContentBlock | undefined,
    wasDone: boolean,
  ) {
    if (!onFileModified || wasDone) return
    const name = data.name || block?.name
    if (!name || !isFileModifyingTool(name)) return
    const filePath = data.file_path || block?.file_path
    if (filePath) {
      onFileModified(filePath)
    }
  }

  // ── WS event handler for chat_stream events ──
  // All 21+ event types from the backend are dispatched through this single
  // function. It is named (not an inline arrow) because replaying buffered
  // events re-enters it, so live and replayed events share one apply path.
  function handleChatStreamEvent(event: string, data: unknown) {
    if (event !== 'chat_stream') return
    const csData = data as ChatStreamEventData
    if (csData.session_id !== currentSessionId.value) {
      // Not our session: dropping is correct and routine. A background task
      // execution (TaskExecStream) shares this WS connection, so every frame of
      // a running task lands here while the user reads a different chat. The
      // old gate (`loading`) did not help — it describes the VIEWED session, so
      // a background task plus any turn in flight here produced thousands of
      // identical warnings. One line per foreign session still leaves a trace
      // of a genuinely wrong subscription.
      const foreign = String(csData.session_id ?? '')
      if (foreign && !foreignSessionsSeen.has(foreign)) {
        foreignSessionsSeen.add(foreign)
        appLog.i(TAG, `ignoring stream events for another session (${foreign})`)
      }
      return
    }

    const sessionId = csData.session_id
    const payload = csData.payload as Record<string, unknown>
    // The owning streaming row, stamped by the backend on every event of a
    // turn. It routes block-level events to the CORRECT bubble when several
    // streams run concurrently on one timeline (parallel group speaking);
    // absent (0) ⇒ legacy single-stream resolution. Read from the envelope,
    // not the payload, so every event type carries it uniformly.
    const streamMsgId = csData.message_id || undefined
    const sessionChanged = () => currentSessionId.value !== sessionId

    // A stretch of this stream never arrived. The server numbers every event of
    // a session and resends what a queue refused, so a hole that still reaches
    // here means the live path cannot hand over the rest: fetch history, which
    // holds the authoritative text, instead of leaving the reply looking
    // complete with its middle missing (the "a few list items are gone" report).
    // Debounced: one hole usually means the whole tail is missing, and every
    // event after it would read as another hole.
    if (csData.event_type === 'stream_start') {
      // A stream_start begins a new stretch (a new turn, or the re-announcement
      // after a reconnect), so it must not be compared against the previous
      // stretch — the server's recovery copy is numbered from a different
      // range. Drop the baseline here rather than in the branch below: the gap
      // check runs before dispatch, and would otherwise fire on the very event
      // that is telling us "start over".
      sessionSeq.delete(sessionId)
    } else if (isStreamSeqGap(sessionSeq.get(sessionId), csData.stream_seq)) {
      noteStreamGap(sessionId)
    }
    if (csData.stream_seq) sessionSeq.set(sessionId, csData.stream_seq)

    // Any event for OUR session proves the subscription is alive — including one
    // we end up discarding (e.g. a tool event for a placeholder that is gone).
    //
    // This watchdog detects a LOST SUBSCRIPTION, not a slow model, so the
    // progress signal is deliberately the opposite of the backend ACP watchdog's:
    // there, housekeeping notifications had to be EXCLUDED because they kept
    // arriving while the model was dead, blinding the check. Here they are
    // exactly the right evidence — housekeeping is fanned out through the same
    // `HasSubscribers` gate as content, so if a subscription were lost, the
    // heartbeat would be dropped too and NOTHING would arrive. Receiving anything
    // therefore means the transport is fine and the silence is the backend's
    // doing (a long tool / subagent), which must not be "recovered".
    if (!sessionChanged()) {
      noteStreamProgress()
    }

    // A retry notice only lives while the agent is silently retrying: any real
    // progress or the end of the turn retires it. Without this it would sit
    // above the composer for the rest of the session.
    if (RETRY_NOTICE_END_TYPES.has(csData.event_type)) {
      clearRetryNotice(sessionId)
    }

    switch (csData.event_type) {
      case 'stream_start': {
        if (sessionChanged()) return
        const messageId = payload.message_id as number | undefined
        // Group chats: the backend tags the placeholder with the speaker's
        // member row id so the speaker header renders DURING streaming, not
        // only after the DB row loads.
        const speakerId = (payload.agent_id as string | undefined) || ''
        if (messageId) {
          // Remember that this turn's live bubble is already open. connectStream
          // (called by the sender once its POST resolves) must reuse it rather
          // than finalize it as a leftover.
          liveStreamOpenedForSend = true
          // A stale bubble from a PREVIOUS producer turn used to be finalized
          // here so this stream_start could open its own (the "other agents
          // don't stream at all until you switch sessions" defect). Under
          // concurrent streams (parallel group speaking) a DIFFERENT streaming
          // bubble may instead be a LIVE SIBLING, and finalizing it would kill a
          // running stream — the two cases are indistinguishable here.
          //
          // So we no longer finalize on stream_start. The new bubble still opens
          // because the placeholder check below is by THIS event's id (a fresh
          // id is absent ⇒ a new bubble is created alongside any sibling). A
          // genuinely stale leftover is closed by its own `stream_finalize`
          // (the backend emits one per producer turn) or by `done`/reload.
          //
          // Event-driven placeholder: create one only when NO message can adopt
          // this id. Two adoptable shapes exist:
          //   - a message already carrying this id (idempotent re-emit), and
          //   - an optimistic placeholder with a NON-numeric id (the bubble
          //     created at send time, which this event renames to the DB id).
          // Under concurrent streams a sibling placeholder already holds a
          // numeric id, so it is neither of these and never absorbs this event.
          const hasPlaceholder = messages.value.some(
            (m) => m.role === 'assistant' && (
              String(m.id) === String(messageId) ||
              (m.streaming && typeof m.id !== 'number')
            ),
          )
          if (!hasPlaceholder) {
            dispatch({ type: 'stream_placeholder', msg: {
              role: 'assistant',
              id: messageId,
              content: '',
              blocks: [] as ContentBlock[],
              streaming: true,
              createdAt: new Date().toISOString(),
              backend: currentBackend.value,
              agentId: speakerId || undefined,
              seq: nextClientSeq(),
            } as ChatMessage })
            onRenderNeeded()
            onScrollBottom(false)
          }
          // ws_stream_start is idempotent: it re-sets the id on the existing
          // streaming message (a no-op when the placeholder above already
          // carries the DB id).
          dispatch({ type: 'ws_stream_start', messageId, speakerId: speakerId || undefined })
        }
        // A placeholder now exists, so anything that arrived before it can be
        // applied. Scoped to THIS stream's id so a sibling's buffered deltas are
        // not drained into the wrong bubble.
        replayBufferedEvents(messageId)
        // "This stretch starts here." A stream_start is either a new turn or a
        // re-subscribe after a reconnect (the server re-announces the live
        // stream), and in both cases the events before it were NOT a
        // continuous stretch this client was meant to receive: a new turn
        // starts over, and a reconnect skipped whatever arrived while the
        // socket was down. Comparing across that boundary reported a "missing
        // stretch" that never existed, and every reconnect paid for an extra
        // history fetch (measured: 5 false reports in one morning, each right
        // after "WS reconnected"). Reset the baseline; a real gap INSIDE one
        // stretch is still caught.
        sessionSeq.delete(sessionId)
        break
      }

      case 'stream_finalize': {
        if (sessionChanged()) return
        // One producer turn ended (group chats: one member). Finalize its
        // streaming bubble WITHOUT ending the run (loading stays true, so the
        // stop button remains and the next member's stream_start opens a new
        // bubble). This is distinct from the terminal 'done'.
        //
        // Routed by id: under concurrent streams a sibling's finalize must not
        // close a different, still-running bubble.
        //
        // A finalize with NO id (0/absent) is not actionable: it means the
        // producer turn never opened a row (an early failure), so there is
        // nothing to close. Treating 0 as "finalize whichever bubble is live"
        // would close a live sibling — the exact cross-talk the id routing
        // prevents. So require a positive id.
        const finishId = payload.message_id as number | undefined
        if (!finishId) break
        // Turn boundary: this member's reply just finalized (its completed_at
        // now stamped past last_read_at), so the group session counts as unread
        // for the rest of the run even though the user may be watching — a
        // group run finalizes one member at a time and the terminal `done`
        // (which does re-anchor) fires only once at the very end. Let the host
        // re-anchor last_read_at when it can prove the user is present. Fires
        // regardless of whether the placeholder is still findable below (the
        // DB stamp is what makes the session unread). Gated on a live
        // (non-replayed) event: a replayed finalize means the user was
        // disconnected, so the badge must survive.
        if (!isReplayingEvents.value) {
          onTurnBoundary?.(sessionId)
        }
        const sm = resolveStreamingMsg(messages.value, finishId)
        if (sm) {
          dispatch({ type: 'stream_finalize', messageId: finishId })
          onRenderNeeded()
          // One producer turn (group chats: one member) just ended. The host
          // uses this to auto-speak THIS speaker's reply, so a multi-member run
          // is read speaker by speaker rather than only at the terminal 'done'.
          // A replayed finalize means the member spoke while this client was
          // disconnected — reading it aloud on return would be the same stale
          // announcement as a replayed `done`.
          if (!isReplayingEvents.value) onMemberFinalize?.(finishId)
        }
        break
      }

      case 'stream_split': {
        if (sessionChanged()) return
        const messageId = payload.message_id as number | undefined
        if (!messageId) break
        // The assistant reply was split in two at a mid-turn injection point.
        // The reducer finalizes the current bubble and pushes the new "after"
        // bubble; the injected question sits between them by DB id (it was
        // materialized at injection time).
        dispatch({ type: 'ws_stream_split', messageId })
        onRenderNeeded()
        onScrollBottom(false)
        break
      }

      case 'content_reset': {
        if (sessionChanged()) return
        if (!resolveStreamingMsg(messages.value, streamMsgId)) { noteDroppedEvent('content_reset', 'no streaming placeholder'); return }
        // The backend deletes this message's chat_thinking rows on content_reset
        // (the failed Prompt's reasoning must not survive the retry), so the
        // cached text for those think_ids is now a lie. Drop it: a lazy-load
        // would otherwise serve reasoning from the attempt that was thrown away.
        clearThinkingCache()
        dispatch({ type: 'ws_content_reset', messageId: streamMsgId })
        // 重试会重发整段内容：流式朗读必须丢掉已攒下的半段，否则重试后的正文
        // 会接在被丢弃的那次尝试后面读出来。
        onStreamContentReset?.(streamMsgId)
        onRenderNeeded()
        break
      }

      case 'content': {
        if (sessionChanged()) return
        if (!resolveStreamingMsg(messages.value, streamMsgId)) { bufferEvent(sessionId, 'content', payload, streamMsgId); noteDroppedEvent('content', 'buffered until placeholder'); return }
        const contentData = payload as unknown as ContentEventData
        dispatch({ type: 'ws_content', text: contentData.content ?? '', messageId: streamMsgId, parentToolCallId: contentData.parent_tool_call_id, memberName: contentData.member_name, memberColor: contentData.member_color })
        // 边输出边朗读：把这一段增量交给宿主。重放的增量不送（见 onStreamContent）。
        // 子智能体的旁白（parent_tool_call_id 非空）也跳过：它不是主回复，读出来
        // 会把主线的句子切碎。
        if (onStreamContent && !isReplayingEvents.value && !contentData.parent_tool_call_id) {
          onStreamContent(contentData.content ?? '', streamMsgId)
        }
        debouncedRender()
        break
      }

      case 'thinking': {
        if (sessionChanged()) return
        if (!resolveStreamingMsg(messages.value, streamMsgId)) { bufferEvent(sessionId, 'thinking', payload, streamMsgId); noteDroppedEvent('thinking', 'buffered until placeholder'); return }
        const thinkingData = payload as unknown as ThinkingEventData
        dispatch({ type: 'ws_thinking', text: thinkingData.text ?? '', messageId: streamMsgId, key: `thinking-${thinkingBlockCounter++}`, thinkId: thinkingData.think_id, parentToolCallId: thinkingData.parent_tool_call_id, memberName: thinkingData.member_name, memberColor: thinkingData.member_color })
        // debouncedRender schedules the scroll pin in the same rAF — no
        // separate onScrollBottom here (duplicate pin in the same frame).
        debouncedRender()
        break
      }

      case 'thinking_done': {
        if (sessionChanged()) return
        if (!resolveStreamingMsg(messages.value, streamMsgId)) { bufferEvent(sessionId, 'thinking_done', payload, streamMsgId); noteDroppedEvent('thinking_done', 'buffered until placeholder'); return }
        // Carry the parent so a sub-agent's completion closes ITS OWN thinking
        // block (concurrent sub-agents interleave on the wire).
        const doneData = payload as unknown as ThinkingEventData
        dispatch({ type: 'ws_thinking_done', messageId: streamMsgId, parentToolCallId: doneData.parent_tool_call_id })
        onRenderNeeded()
        break
      }

      case 'tool_use': {
        if (sessionChanged()) return
        if (!resolveStreamingMsg(messages.value, streamMsgId)) { bufferEvent(sessionId, 'tool_use', payload, streamMsgId); noteDroppedEvent('tool_use', 'buffered until placeholder'); return }
        const data = payload as unknown as ToolUseEventData
        // Snapshot the block's done state BEFORE the reducer applies this event,
        // so a repeated done frame does not refresh the preview twice.
        const wasDone = !!resolveStreamingMsg(messages.value, streamMsgId)?.blocks?.find(
          (b) => b.type === 'tool_use' && b.id === data.id,
        )?.done
        dispatch({ type: 'ws_tool_use', messageId: streamMsgId, data })
        // Side effects that depend on the block's updated state.
        const smAfter = resolveStreamingMsg(messages.value, streamMsgId)
        const blocksAfter = smAfter?.blocks || []
        const existing = blocksAfter.find((b) => b.type === 'tool_use' && b.id === data.id)
        if (data.done) {
          toolUseWatchdog.clear(data.id!)
          maybeNotifyFileModified(data, existing, wasDone)
        } else if (!data.done) {
          // A native AskUserQuestion is the one tool whose `done` never arrives:
          // the answer comes back as a chat message, so nothing closes the call
          // itself and its card would spin for the rest of the turn. Close it
          // after a grace period. A live ACP elicitation is exempt — the agent
          // is BLOCKED on that RPC, so `done` only arrives once the user
          // answers (issue #676).
          //
          // Every OTHER tool's silence is not a verdict. A Bash build / test run
          // / typecheck routinely runs 1-3 minutes without emitting a progress
          // frame; stamping "interrupted" at 30s showed 已中断 for the rest of
          // the run and then flipped to success when the result landed (measured
          // in client.log: 217 hits, every one a tool that finished fine after
          // 55-180s). The terminal paths already close whatever is still open —
          // forceCleanupStreamingState on the frontend, CloseUnfinishedTools on
          // the backend — so a live tool keeps its spinner, exactly like a
          // sub-agent, which has always been exempt for the same reason.
          const block = existing || blocksAfter[blocksAfter.length - 1]
          if (isAskQuestionTool(data.name) && !isElicitationRequest(block?.input)) {
            toolUseWatchdog.start(data.id!, ASK_CARD_FALLBACK_MS, () => {
              if (block && !block.done) {
                appLog.w(TAG, `ask card ${data.id} still open after ${ASK_CARD_FALLBACK_MS}ms, closing it (a native AskUserQuestion never receives a tool_result)`)
                closeToolAsInterrupted(block)
                onRenderNeeded()
              }
            })
          }
        }
        if (onToolUpdate && data.id) {
          onToolUpdate(data.id)
        }
        if (isOpen.value) {
          onScrollBottom(false)
        }
        break
      }

      case 'tool_result': {
        if (sessionChanged()) return
        if (!resolveStreamingMsg(messages.value, streamMsgId)) { bufferEvent(sessionId, 'tool_result', payload, streamMsgId); noteDroppedEvent('tool_result', 'buffered until placeholder'); return }
        const data = payload as unknown as ToolUseEventData
        // Capture the pre-dispatch state: the reducer forces `done = true`, so
        // this is the only place the "already finished" fact is still visible.
        const existing = resolveStreamingMsg(messages.value, streamMsgId)?.blocks?.find(
          (b) => b.type === 'tool_use' && b.id === data.id,
        )
        const wasDone = !!existing?.done
        dispatch({ type: 'ws_tool_result', messageId: streamMsgId, data })
        toolUseWatchdog.clear(data.id!)
        maybeNotifyFileModified(data, existing, wasDone)
        onRenderNeeded()
        if (onToolResult && data.id) {
          onToolResult(data.id)
        }
        if (isOpen.value) {
          onScrollBottom(false)
        }
        break
      }

      case 'metadata': {
        if (sessionChanged()) return
        if (!resolveStreamingMsg(messages.value, streamMsgId)) { bufferEvent(sessionId, 'metadata', payload, streamMsgId); noteDroppedEvent('metadata', 'buffered until placeholder'); return }
        dispatch({ type: 'ws_metadata', messageId: streamMsgId, metadata: payload as Record<string, unknown> })
        break
      }

      case 'final_blocks': {
        if (sessionChanged()) return
        // The turn is persisted and this is its authoritative content, sent
        // before the terminal event. Adopt it instead of leaving the bubble to
        // be reconciled against the DB snapshot by text comparison (see the
        // ws_final_blocks reducer and mergeStreamBlocks).
        const finalBlocks = Array.isArray(payload.blocks) ? (payload.blocks as ContentBlock[]) : []
        if (finalBlocks.length === 0) break
        dispatch({ type: 'ws_final_blocks', messageId: streamMsgId, blocks: finalBlocks })
        onRenderNeeded()
        break
      }

      case 'done': {
        if (sessionChanged()) return
        // Users report the freeze as "the instant the AI output ends". Marking
        // it means a jank line can confirm or rule that out at a glance instead
        // of being matched to a wall-clock time by hand.
        jankMark('turnEnd', 'done')
        // Caught-up history, not a live completion: the frame came from the
        // server's reconnect buffer, so this turn ended while the client was
        // away. The host suppresses the announcement (chime / read-aloud /
        // toast) but still finalizes — see StreamEndOptions.
        const replayed = isReplayingEvents.value
        // The turn is over. Anything still buffered belongs to a placeholder
        // that never appeared; replaying it later (e.g. on a reconnect's stale
        // stream_start) would build a zombie streaming bubble that never
        // receives another terminal event.
        clearBufferedEvents()
        stopStreaming()

        // The whole run is over, so finalize EVERY still-streaming bubble. Under
        // concurrent streams (parallel group speaking) several may be open at
        // once; the single-message cleanup would leave the rest spinning until
        // the post-done loadHistory rebuilt them from the DB.
        for (let guard = 0; guard < 32; guard++) {
          const next = messages.value.find((m) => m.role === 'assistant' && m.streaming)
          if (!next) break
          _forceCleanupStreamingState(messages.value, { onRenderNeeded, onExtractScheduledTasks }, typeof next.id === 'number' ? next.id : undefined)
        }

        // Unlock input bar and fire stream-end callbacks immediately so the user
        // sees the final state (meta bar, file-changes banner, summary toggle)
        // without waiting for the loadHistory REST round-trip. Previously these
        // were in the .finally() of onLoadHistory(), which meant the UI stayed
        // in a limbo state (streaming indicator gone but meta bar not yet shown)
        // for 50-500ms+ while the REST call completed and the message array was
        // replaced. Moving them here eliminates that perceived lag.
        loading.value = false
        onMessage()
        reportCancelRoundTrip('done')
        if (isOpen.value) {
          onScrollBottom(false)
        }
        onStreamEnd?.('done', { replayed })
        if (!isOpen.value && !replayed) {
          const lastMsg = messages.value[messages.value.length - 1]
          if (lastMsg?.role === 'assistant') {
            // In-app toast bubble removed — the completion popover now covers
            // this case (shown when the chat view is not in the foreground).
            // Keep the system notification for when the app is backgrounded.
            onNotification(gt('chat.stream.aiReplied'), {
              body: gt('chat.stream.clickToViewReply'),
              onClick: () => onOpen()
            })
          }
        }

        // Sync messages from DB in the background. loadHistory replaces the
        // entire messages array (DB IDs replace drain-* keys, summary is
        // populated, etc.) but this is a non-urgent consistency refresh — the
        // user already sees the correct final state from forceCleanupStreamingState.
        onLoadHistory().then(() => {
          // Re-render Mermaid on the final DOM — loadHistory replaced messages
          // and Vue rebuilt the DOM, destroying any Mermaid SVGs rendered by the
          // earlier forceCleanupStreamingState onRenderNeeded(true) call.
          onRenderNeeded(true)
        }).catch(() => {
          // Non-critical: loadHistory has its own error handling (toast).
          // UI already finalized by forceCleanupStreamingState above.
        })
        break
      }

      case 'replay_done': {
        if (sessionChanged()) return
        appLog.i(TAG, '[replay_done] LoadSession replay completed, reloading history from DB')
        stopStreaming()
        onReplayDone?.()
        // Unlock input immediately — don't wait for loadHistory REST round-trip.
        loading.value = false
        if (isOpen.value) {
          onScrollBottom(false)
        }
        // Sync from DB in the background.
        onLoadHistory().then(() => {
          // Force full render — loadHistory replaced DOM, Mermaid needs re-render
          onRenderNeeded(true)
        }).catch(() => {
          // Non-critical: UI already finalized.
        })
        break
      }

      case 'cancelled': {
        if (sessionChanged()) return
        // Terminal: discard anything buffered for a placeholder that never came.
        clearBufferedEvents()
        // Do NOT bail out when no streaming placeholder is found. The terminal
        // event's job is to end the turn; the placeholder is only an optional
        // artifact of it. Returning early here left loading.value = true
        // forever — the stop button stayed armed and the loading indicator
        // never cleared until the user switched sessions. forceCleanupStreamingState
        // already tolerates a missing placeholder, and 'done'/'error' have no
        // such guard, so this path must not either.
        const sm = findStreamingMsg(messages.value)
        stopStreaming()
        if (sm) sm.cancelled = true
        _forceCleanupStreamingState(messages.value, { onRenderNeeded, onExtractScheduledTasks })
        loading.value = false
        reportCancelRoundTrip('cancelled')
        onStreamEnd?.('cancelled', { replayed: isReplayingEvents.value })
        // Sync from DB in the background, exactly like 'done'/'error'/
        // 'replay_done'. This branch used to skip it, which lost any block the
        // backend persisted for this turn but never streamed — most visibly a
        // warning/error block (the backend forwards those only as non-terminal
        // warnings, and an ACP connection failure leaves an otherwise-empty
        // reply). forceCleanupStreamingState then REMOVES an empty placeholder
        // entirely, so the user saw no assistant message at all until an
        // unrelated reload rebuilt the array. See the 'error' branch for the
        // same rationale.
        onLoadHistory().then(() => {
          // Re-render Mermaid on the final DOM — loadHistory replaced messages
          // and Vue rebuilt the DOM, destroying any Mermaid SVGs rendered by the
          // earlier forceCleanupStreamingState onRenderNeeded(true) call.
          onRenderNeeded(true)
        }).catch(() => {
          // Non-critical: loadHistory has its own error handling (toast).
          // UI already finalized by forceCleanupStreamingState above.
        })
        break
      }

      case 'error': {
        if (sessionChanged()) return
        // Terminal: discard anything buffered for a placeholder that never came.
        clearBufferedEvents()
        stopStreaming()
        const errorData = payload as unknown as ErrorEventData
        // Set the error block via the reducer's single write channel so the UI
        // updates immediately. The reducer attaches it to the live streaming
        // assistant, or to the last assistant when the stream already ended
        // (backend crash after done) — so the user never needs a reload to see
        // it.
        dispatch({ type: 'ws_error', messageId: streamMsgId, text: errorData?.error || 'Unknown error', reason: errorData?.reason, errorCode: errorData?.error_code, httpStatus: errorData?.http_status, errorSource: errorData?.error_source, errorDetail: errorData?.error_detail, loginCmd: errorData?.login_cmd, loginHint: errorData?.login_hint, backend: errorData?.backend, loginQR: errorData?.login_qr })
        _forceCleanupStreamingState(messages.value, { onRenderNeeded, onExtractScheduledTasks }, streamMsgId)
        loading.value = false
        onStreamEnd?.('error', { replayed: isReplayingEvents.value })
        // Sync from DB in the background (same pattern as 'done' handler).
        onLoadHistory().then(() => {
          onRenderNeeded(true)
        }).catch(() => {
          // Non-critical: error block already displayed.
        })
        break
      }

      case 'warning': {
        if (sessionChanged()) return
        if (!resolveStreamingMsg(messages.value, streamMsgId)) { noteDroppedEvent('warning', 'no streaming placeholder'); return }
        const warningData = payload as { text?: string; reason?: string; error_code?: number; http_status?: number; error_source?: string; error_detail?: string; login_cmd?: string; login_hint?: string; backend?: string; login_qr?: boolean }
        dispatch({ type: 'ws_warning', messageId: streamMsgId, text: warningData.text || '', reason: warningData.reason, errorCode: warningData.error_code, httpStatus: warningData.http_status, errorSource: warningData.error_source, errorDetail: warningData.error_detail, loginCmd: warningData.login_cmd, loginHint: warningData.login_hint, backend: warningData.backend, loginQR: warningData.login_qr })
        if (isOpen.value) {
          onRenderNeeded()
        }
        break
      }

      case 'mode_update': {
        if (sessionChanged()) return
        const modeData = payload as Record<string, unknown>
        if (modeData.currentModeId || (modeData.availableModes as unknown[])?.length > 0) {
          updateModeState(modeData.currentModeId as string || '', (modeData.availableModes || []) as { id: string; name: string; level?: string }[])
        }
        break
      }

      case 'config_update': {
        // AVAILABLE OPTIONS ONLY — never the current selection.
        //
        // config_update is an agent-level snapshot: the server builds it from
        // the capability registry, which is shared by every session of the
        // agent. Its currentValueId is therefore NOT authoritative for this
        // session — it may describe another session's pick, and the server
        // re-emits it on every turn start / subscribe. Adopting it moved the
        // mode chip to another session's mode ("Always Ask") without
        // persisting anything, so switching away and back restored the real
        // value from the DB.
        //
        // Current values have dedicated SESSION-scoped events: mode_update and
        // thinking_effort_update.
        if (sessionChanged()) return
        const configData = payload as Record<string, unknown>
        for (const opt of (configData.options as Record<string, unknown>[] || [])) {
          if ((opt.category as string) === 'mode' || (opt.id as string) === 'mode') {
            const modes = ((opt.values as Record<string, string>[]) || []).map((v) => ({ id: v.id, name: v.name || v.id }))
            if (modes.length > 0) updateAvailableModes(modes)
          }
          if ((opt.category as string) === 'thought_level' || (opt.id as string) === 'thought_level') {
            const levels = ((opt.values as Record<string, string>[]) || []).map((v) => ({ id: v.id, name: v.name || v.id }))
            if (levels.length > 0) updateAvailableThinkingEfforts(levels)
          }
        }
        break
      }

      case 'thinking_effort_update': {
        if (sessionChanged()) return
        const effortData = payload as Record<string, unknown>
        if (effortData.currentId || (effortData.availableLevels as unknown[])?.length > 0) {
          // `level` must ride along: it is what the drawer names each row by,
          // and dropping it here made every list arriving over WS fall back to
          // the agent's raw ids ("xhigh").
          const levels = ((effortData.availableLevels as Record<string, string>[]) || []).map((l) => ({ id: l.id, name: l.name || l.id, level: l.level }))
          const currentId = (effortData.currentId as string) || ''
          // A WS event always carries the AGENT's own value (its per-model
          // default included). Adopting it verbatim would overwrite the user's
          // remembered pick for this model and make the agent's "low" default
          // look like the user's choice (issue #552).
          reconcileThinkingEffort(currentId, levels, currentAgentId.value, currentModelId.value, false)
        }
        break
      }

      case 'config_options_update': {
        // Agent-declared generic options (codex-acp's Fast mode, issue #634).
        // Replaced wholesale: the list is per-model, so a partial merge would
        // leave a toggle visible for a model that no longer offers it.
        if (sessionChanged()) return
        const optData = payload as { options?: unknown[] }
        if (Array.isArray(optData.options)) {
          setConfigOptions(optData.options as Array<{
            configId: string
            name?: string
            description?: string
            category: string
            currentValueId?: string
            values?: Array<{ id: string; name?: string }>
          }>)
        }
        break
      }

      case 'commands_update': {
        if (sessionChanged()) return
        const cmdData = payload as { commands?: unknown[] }
        if (Array.isArray(cmdData.commands)) {
          updateCommandState(cmdData.commands as { name: string; description: string; inputHint?: string }[])
        }
        break
      }

      case 'model_list_update': {
        if (sessionChanged()) return
        const mlData = payload as {
          models?: unknown[]
          currentModelId?: string
          resolvedModels?: unknown[]
        }
        const aid = currentAgentId.value
        if (!aid) break
        // The backend resolves the discovered and ACP lists, so prefer the
        // resolved one. Falling back to the raw ACP list keeps an emit path
        // with no model source working.
        if (Array.isArray(mlData.resolvedModels) && mlData.resolvedModels.length > 0) {
          applyResolvedModelList(
            aid,
            mlData.resolvedModels as Array<{ id: string; name: string; default: boolean; provider?: string; providerId?: number }>,
          )
        } else if (Array.isArray(mlData.models) && mlData.models.length > 0) {
          updateACPModelList(aid, mlData.models as { id: string; name: string; provider?: string; providerId?: number }[], mlData.currentModelId)
        }
        // The new list is authoritative: if the session's model is no longer
        // offered, move the chip to the new default instead of leaving a dead
        // id on screen (and on the next request).
        reconcileModelSelection(aid)
        break
      }

      case 'retry_notice': {
        if (sessionChanged()) return
        const retryData = payload as { attempt?: number; message?: string; http_status?: number }
        showRetryNotice(sessionId, {
          attempt: retryData.attempt ?? 0,
          message: retryData.message ?? '',
          httpStatus: retryData.http_status ?? 0,
        })
        break
      }

      case 'plan_update': {
        if (sessionChanged()) return
        const planData = payload as { entries?: unknown[] }
        if (Array.isArray(planData.entries)) {
          updatePlanEntries(planData.entries as import('@/composables/usePlanProgress').PlanEntry[])
        }
        break
      }

      case 'team_update': {
        if (sessionChanged()) return
        // Full-snapshot replace (the wire always sends the whole roster).
        // A team_deleted payload clears the panel.
        updateTeamState(payload as unknown as import('@/composables/useTeamState').TeamState)
        break
      }

      case 'usage_update': {
        if (sessionChanged()) return
        const usageData = payload as { size?: number; used?: number; cost?: number; currency?: string; inputTokens?: number; outputTokens?: number; totalTokens?: number; cachedReadTokens?: number; cachedWriteTokens?: number; thoughtTokens?: number; cacheCreationTokens?: number; cacheHitTokens?: number; cacheMissTokens?: number; credit?: number; usageByCategory?: Record<string, number> }
        // No size gate: credit-only notifications (CodeBuddy generation tools
        // and team-member turns) carry used=0/size=0 and would otherwise be
        // dropped, losing the billing entirely. updateUsageState keeps the
        // previous window sticky when size is absent, mirroring the server's
        // MergeUsageState, so the ring never regresses.
        updateUsageState(usageData.used ?? 0, usageData.size ?? 0, usageData.cost, usageData.currency, sessionId, usageData.inputTokens, usageData.outputTokens, usageData.totalTokens, usageData.cachedReadTokens, usageData.cachedWriteTokens, usageData.thoughtTokens, usageData.cacheCreationTokens, usageData.cacheHitTokens, usageData.cacheMissTokens, usageData.credit, usageData.usageByCategory)
        break
      }

      case 'user_message': {
        if (sessionChanged()) return
        const userData = payload as { messageId?: number; content?: string; files?: FileEntry[]; senderClientId?: string; queueId?: string; injected?: boolean }

        // A message whose queueId is still in the queue is being MATERIALIZED
        // right now: drop the queue entry and render it inline. This covers the
        // sender too — its optimistic bubble lives in the queue store, not the
        // message list, so the usual self-echo skip would hide it.
        const wasQueued = !!userData.queueId && getQueue(sessionId).some((m) => m.queueId === userData.queueId)
        if (wasQueued) {
          // removeQueued also releases the entry's in-flight guard.
          removeQueued(sessionId, userData.queueId!)
        } else {
          // Direct send: this device already has the bubble, so the echo must
          // not render a duplicate. But it DOES carry the authoritative DB id,
          // and the backend emits it BEFORE it launches the run goroutine that
          // emits stream_start — i.e. strictly earlier than the POST response
          // that would otherwise be the first id signal. Adopt it here.
          //
          // Without this the question stays transient (string id → transient
          // sort domain, after every DB-backed message) while stream_start has
          // already given the reply placeholder its numeric DB id, so the reply
          // sorts ABOVE its own question for one frame — the reported "assistant
          // appears first, then the user message lands, order then corrects"
          // flash. The POST response would fix it a moment later, but the echo
          // closes the window entirely.
          const myClientId = localStorage.getItem('clawbench_client_id')
          if (userData.senderClientId && userData.senderClientId === myClientId) {
            // Matched by the queueId the optimistic bubble was pushed with
            // (sendMessageNow uses the same value as both id and queueId). A
            // bubble that already adopted its id, or none at all, is a no-op.
            if (userData.queueId && userData.messageId) {
              dispatch({ type: 'optimistic_adopt_id', id: userData.queueId, dbId: userData.messageId })
            }
            break
          }
        }

        // Strip senderClientId when we decided to render: the reducer has its
        // own self-echo guard, and a queue-originated echo from this device must
        // still be shown.
        dispatch({ type: 'ws_user_message', data: { ...userData, senderClientId: undefined, backend: currentBackend.value } })

        // debouncedRender schedules the scroll pin in the same rAF — no
        // separate onScrollBottom here (duplicate pin in the same frame).
        debouncedRender()
        break
      }

      case 'system_message': {
        // A role='system' timeline row (group membership change). It belongs to
        // nobody and is not a user message — appending it here (not via the
        // user_message path) keeps it out of the user-bubble rendering and the
        // queue/echo logic. Dedup is by DB id inside the reducer.
        if (sessionChanged()) return
        const sysData = payload as { messageId?: number; content?: string }
        dispatch({ type: 'ws_system_message', data: sysData })
        debouncedRender()
        break
      }

      case 'queue_added': {
        // A message was enqueued (by this device or another). It has no
        // chat_history row yet, so it goes to the queue panel, not the list.
        const addedData = payload as { queueId?: string; text?: string; files?: FileEntry[]; senderClientId?: string; source?: string }
        const myClientId = localStorage.getItem('clawbench_client_id')
        if (addedData.senderClientId && addedData.senderClientId === myClientId) break
        if (addedData.queueId) {
          addQueued(sessionId, { queueId: addedData.queueId, text: addedData.text || '', files: addedData.files || [], source: addedData.source })
        }
        break
      }

      case 'queue_drain': {
        // A queued message started its OWN turn. The real user message arrived
        // in the preceding user_message event (content lives only there), so
        // this is just the turn boundary: drop the entry from the queue panel
        // and make sure a streaming placeholder exists for the reply.
        const drainData = payload as unknown as QueueEventData
        const eventSessionId = drainData.sessionId || sessionId
        if (eventSessionId !== currentSessionId.value) break
        if (drainData.queueId) removeQueued(eventSessionId, drainData.queueId)
        // Finalize the reply that was streaming: the backend emits `done` only
        // when the whole drain loop exits, so without this the previous bubble
        // would keep its spinner while the next turn streams into it.
        dispatch({ type: 'ws_queue_drain' })
        // Turn boundary: the previous reply just finalized (its completed_at is
        // now stamped past last_read_at), so the session would count as unread
        // for the whole duration of the next turn even though the user may be
        // watching. Let the host re-anchor last_read_at when it can prove the
        // user is present. Gated on a live (non-replayed) event: a replayed
        // drain means the user was disconnected, so the badge must survive.
        if (!isReplayingEvents.value) {
          onTurnBoundary?.(eventSessionId)
        }
        // The new turn's placeholder is normally created by the stream_start
        // that follows. Ensure one exists anyway so a lost stream_start still
        // renders the reply.
        ensureStreamingPlaceholder()
        onExtractScheduledTasks?.(messages.value)
        if (isOpen.value) {
          onRenderNeeded()
          onScrollBottom(false)
        }
        break
      }

      case 'queue_inject': {
        // A queued message joined the RUNNING turn. Unlike queue_drain this must
        // NOT open a new assistant placeholder — the reply in flight continues
        // (the steer boundary splits it if the backend supports that). Only the
        // queue entry goes; its user_message already put it in the list.
        const injectData = payload as unknown as QueueEventData
        const injectSessionId = injectData.sessionId || sessionId
        if (injectSessionId !== currentSessionId.value) break
        if (injectData.queueId) {
          removeQueued(injectSessionId, injectData.queueId)
          onRenderNeeded()
        }
        break
      }

      case 'queue_reordered': {
        // Another device dragged the queue. The payload is the FULL order, so
        // it is applied wholesale — a from/to pair would drift whenever a
        // client missed one frame.
        const reorderData = payload as { sessionId?: string; queueIds?: string[] }
        const eventSessionId = reorderData.sessionId || sessionId
        if (eventSessionId !== currentSessionId.value) break
        if (reorderData.queueIds && reorderData.queueIds.length > 0) {
          setQueueOrder(eventSessionId, reorderData.queueIds)
          onRenderNeeded()
        }
        break
      }

      case 'queue_cancel': {
        const cancelData = payload as { sessionId?: string; queueIds?: string[] }
        const eventSessionId = cancelData.sessionId || sessionId
        if (eventSessionId !== currentSessionId.value) break
        const cancelled = cancelData.queueIds || []
        removeQueuedMany(eventSessionId, cancelled)
        for (const id of cancelled) untrackInFlightSend(id)
        onRenderNeeded()
        break
      }
    }
  }

  const unsubscribeFromWs = onEvent(handleChatStreamEvent)

  // Watch for a silently-lost stream subscription for the lifetime of the
  // composable. Cheap (one 30s interval, all checks are O(1) guard reads) and
  // inert unless a turn is in flight on a visible panel.
  startStallWatch()

  async function cancelStream() {
    if (!currentSessionId.value || !loading.value) return
    // Record the click before the send so the measured latency includes the
    // WS round-trip, not just the backend's own work.
    markCancelRequested()
    // Send cancel via WS
    sendWsMessage({ type: 'cancel', session_id: currentSessionId.value })
  }

  // Subscribe whenever the current session changes (session open / switch).
  // This makes the persistent subscription follow the currentSessionId data
  // fact rather than any connectStream call site — a client that opens (or is
  // switched to) a session is subscribed immediately, so stream_start /
  // user_message / queue_drain events for a live session are never missed.
  // subscribe() dedups: re-observing the same session is a no-op.
  const stopSessionWatch = watch(currentSessionId, (sid) => {
    // Buffered events belong to the previous session's in-flight turn; applying
    // them to the new session's placeholder would corrupt it.
    clearBufferedEvents()
    // The stall window is per-turn state: a new session starts a fresh one.
    resetStallWatch()
    // A gap check compares against the last event of the previous VIEW, not of
    // the stream: while another session was open its events were dropped as
    // foreign, and the switch itself loads the authoritative history. Keeping
    // the old baseline made the first live event after every switch read as a
    // hole, so the just-loaded conversation was re-fetched and re-rendered a
    // second time (a visible hitch on switching back to a running session).
    if (sid) sessionSeq.delete(sid)
    if (sid) subscribe(sid)
  }, { immediate: true })

  // The authoritative turn boundary for the stall watchdog.
  //
  // `loading` is the single fact that means "a turn is in flight", so its
  // rising edge starts a fresh stall window + recovery budget, and its falling
  // edge makes the watchdog inert. Watching it here (rather than relying on
  // stopStreaming being called) is deliberate: `syncSessionState` can end a
  // turn — `loading.value = false` when a history response reports the run is
  // no longer running — WITHOUT going through stopStreaming. That path is
  // reachable precisely in this feature's scenario (the terminal event was
  // dropped, so only a history reload reveals the run ended), and without this
  // watcher the exhausted budget and stale window would leak into the next
  // turn: the watchdog would fire immediately and get zero attempts.
  //
  // flush:'sync' is REQUIRED, not stylistic. With the default 'pre' flush Vue
  // batches the callback to a microtask and re-reads the source at flush time,
  // so a `false -> true` pair within one tick (turn ends, next turn starts
  // immediately) coalesces back to `true` — equal to the previously observed
  // value — and the callback is SKIPPED entirely, losing both edges. The
  // callback only assigns a few numbers, so running it synchronously is free.
  const stopLoadingWatch = watch(loading, (isLoading) => {
    if (isLoading) {
      // New turn: fresh window, full budget.
      resetStallWatch()
    } else {
      // Turn over: stop counting the idle period as a stall, and restore the
      // budget so the next turn gets its own attempts.
      lastProgressAt = 0
      stallRecoveries = 0
      stallRecoveryInFlight = false
    }
  }, { flush: 'sync' })

  // Re-subscribe on WS reconnect
  // NOTE: After this watch fires, App.vue's handleReconnect runs
  // loadSessionsOnce() which refreshes runningSessions. If the session
  // finished during disconnection, handleReconnect (via useChatSession)
  // will detect the stale loading state and clean it up. The re-subscribe
  // here is a fallback for the case where the session IS still running.
  // The backend clears all subscriptions on disconnect, so a subscribed
  // session must be re-subscribed exactly once on reconnect. The watch
  // fires once per false→true transition, so exactly one subscribe is sent.
  // It intentionally bypasses subscribe()'s dedup — isSubscribed is still
  // true, but the backend already dropped the subscription.
  const stopConnectedWatch = watch(connected, (isConnected) => {
    if (isConnected && isSubscribed && subscribedSessionId) {
      appLog.i(TAG, 'WS reconnected, re-subscribing to session stream')
      jankMark('ws:reconnect', subscribedSessionId)
      sendWsMessage({ type: 'subscribe', session_id: subscribedSessionId })
    }
  })

  onUnmounted(() => {
    disconnectStream()
    stopStallWatch()
    clearToolUseTimeouts()
    renderScheduler.cancelAll()
    unsubscribeFromWs()
    stopConnectedWatch()
    stopSessionWatch()
    stopLoadingWatch()
  })

  return {
    connectStream,
    disconnectStream,
    subscribe,
    resubscribe,
    unsubscribe,
    ensureStreamingPlaceholder,
    cancelStream,
  }
}
