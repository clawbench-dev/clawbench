import { type Ref } from 'vue'
import { useSessionIdentity, runningSessions } from '@/composables/useSessionIdentity.ts'
import { apiPatch, cancelChat } from '@/utils/api'
import { useToast } from '@/composables/useToast.ts'
import { gt } from '@/composables/useLocale'
import { buildSendChannels, dedupeFiles, type FileEntry } from '@/utils/fileAttachmentUtils'
import type { ChatMessageAction } from '@/utils/chatStreamUtils.ts'
import { isSubagentToolName, closeToolAsInterrupted } from '@/utils/chatStreamUtils.ts'
import { clearAskStatesByPrefix, askSessionPrefix } from '@/utils/askQuestionState.ts'
import { addQueued, clearQueue, getQueue, removeQueued, removeQueuedMany, setQueueOrder, updateQueuedText } from '@/composables/useMessageQueue.ts'
import type { ForkTarget } from '@/composables/useChatSession.ts'

/**
 * Unified session manager — ensures consistent cleanup around session operations.
 *
 * Queued messages live in a SEPARATE store (useMessageQueue), not in the
 * conversation `messages` array: the backend keeps them out of chat_history
 * until they are dequeued. loadHistory rebuilds that store from the `queue`
 * field of the /api/ai/chat GET response, so a missed WS event self-heals on
 * the next load.
 */

export interface UseSessionManagerOptions {
  // Core state refs (owned by ChatPanel)
  messages: Ref<Record<string, unknown>[]>
  /** Single write channel for the messages array (chatMessageReducer). */
  dispatch: (action: ChatMessageAction) => void
  loading: Ref<boolean>

  // Session operations (from useChatSession)
  switchSessionCore: (sessionId: string, projectPath?: string) => Promise<void>
  createSessionCore: (agentId?: string) => Promise<void>
  archiveSessionCore: (sessionId: string, backend?: string) => Promise<void>
  destroySessionCore: (sessionId: string) => Promise<void>
  leaveGoneSessionCore: (goneId: string, replacementId?: string) => Promise<void>
  continueFromExecutionCore: (taskId: number, execId: number, switchTabFn: (tab: string) => void) => Promise<boolean>
  forkSessionCore: (sessionId: string, beforeMessageId?: number, target?: ForkTarget) => Promise<boolean>
  rewindSessionCore: (sessionId: string, beforeMessageId: number) => Promise<string>
  checkContinueSessionCore: (taskId: number, execId: number) => Promise<{ exists: boolean; sessionId: string }>

  // Stream operations (from useChatStream)
  disconnectStream: (calledFromCleanup?: boolean) => void

  // Render callback
  updateRenderedContents: (forceFull?: boolean) => void

  // Input cleanup after enqueue (ChatPanel-specific)
  clearInputState: () => void

  // Input restore after session switch (ChatPanel-specific) — attachments
  // and staged quotes for the now-active session. Optionally carries
  // cleanupDraft so archived/destroyed sessions drop their snapshot.
  restoreInputState: (() => void) & { cleanupDraft?: (sessionId: string) => void }

  // Scroll
  scrollBottom: (force?: boolean) => void
}

export function useSessionManager(options: UseSessionManagerOptions) {
  const {
    messages,
    loading,
    switchSessionCore,
    createSessionCore,
    archiveSessionCore,
    destroySessionCore,
    leaveGoneSessionCore,
    continueFromExecutionCore,
    forkSessionCore,
    rewindSessionCore,
    checkContinueSessionCore,
    disconnectStream,
    updateRenderedContents,
    clearInputState: _clearInputState,
    restoreInputState: _restoreInputState,
  } = options

  const identity = useSessionIdentity()
  const toast = useToast()

  // ── Queue helpers ──

  /** Drop queued messages from the local queue store (active session by default). */
  function clearPendingMessages(sessionId?: string) {
    clearQueue(sessionId || identity.currentSessionId.value)
  }

  /** Enqueue a message for later delivery while AI is generating.
   *  The backend persists the message (queued=1) and either starts an execution
   *  or lets the running drain loop pick it up (B2 self-heal handles the
   *  session-ended race), so no needs_start resubmit is needed.
   *
   *  IMPORTANT: sessionId MUST be captured by the caller BEFORE any async
   *  boundary. */
  async function enqueueMessage(sessionId: string, text: string, attachedFiles: FileEntry[] = [], pendingFiles: FileEntry[] = [], queueId?: string): Promise<boolean> {
    const inputText = text !== undefined ? text : ''
    // Split the REFERENCE attachments into the two backend channels: any path
    // carrying a line-range reference must travel through `files` only (the
    // backend cross-dedup would strip ranged entries whose path is also in
    // filePaths). Pending uploads always go through `files`.
    //
    // `pendingFiles` arrives as ENTRIES, not raw path strings: callers already
    // hold FileEntry objects (ChatPanelContent maps the upload list). Wrapping
    // them as `{path: p}` a second time produced `{path: {path, isDir}}`, which
    // fails to decode server-side and 400s every enqueue that carries an
    // attachment.
    const { filePaths } = buildSendChannels(attachedFiles)
    // Deduplicate: a fresh upload lives in BOTH lists (pendingFiles tracks the
    // transfer, attachedFiles holds the resulting reference), and a whole-file
    // attachment also travels in `filePaths`. Sending the raw concatenation
    // stored one extra copy per channel — the reported "the same image appears
    // twice, then three times" growth as the queue advanced.
    const allFileEntries: FileEntry[] = dedupeFiles([
      ...pendingFiles,
      ...attachedFiles,
    ])

    // Carry the current session's agent/model so a queued message resolves
    // against the same configuration as a direct send. Only for the session on
    // screen: `enqueueToSession` also sends to OTHER sessions, whose live
    // agent/model are not the ones in these refs — sending them would
    // misconfigure the target session's turn. The backend then inherits each
    // target session's own persisted values.
    //
    // thinkingEffort is deliberately NOT sent: the queue endpoint has no such
    // field, so it would be silently dropped. Thinking effort for a queued turn
    // comes from the agent/session state, exactly as it did before.
    const isCurrentSession = sessionId === identity.currentSessionId?.value
    const agentId = isCurrentSession ? (identity.currentAgentId?.value || undefined) : undefined
    const modelId = isCurrentSession ? (identity.currentModelId?.value || undefined) : undefined

    try {
      const resp = await fetch(
        `/api/ai/queue?session_id=${encodeURIComponent(sessionId)}`,
        {
          method: 'POST',
          headers: { 'Content-Type': 'application/json' },
          body: JSON.stringify({
            message: inputText,
            queueId,
            filePaths,
            files: allFileEntries,
            agentId,
            modelId,
            // Required so the backend's user_message broadcast carries
            // senderClientId and this device can skip its own echo — without
            // it the queued message is rendered twice (pending bubble + remote
            // duplicate).
            clientId: localStorage.getItem('clawbench_client_id') || undefined,
          }),
        }
      )
      if (!resp.ok) {
        throw new Error(`enqueue failed: ${resp.status}`)
      }
      // Sending always queues while a turn is running, for every backend — the
      // entry stays in the queue until its own turn drains. Joining the running
      // turn is a separate, explicit action on that entry (handlePendingAction).
    } catch {
      toast.show(gt('session.queueFailed'), { icon: 'warning', type: 'error' })
      // On enqueue failure, remove the optimistic queue entry we just added.
      if (queueId) {
        removeQueued(sessionId, queueId)
      }
      // Report failure so callers can restore the input box (a failed enqueue
      // must not leave the user's typed text cleared).
      return false
    }

    return true
  }

  /** Remove a queued message by its queueId.
   *  Sends DELETE to backend with queueId parameter, then drops it locally. */
  async function handleRemovePending(queueId: string) {
    if (!queueId) return
    const sessionId = identity.currentSessionId.value

    try {
      await fetch(
        `/api/ai/queue?session_id=${encodeURIComponent(sessionId)}&queueId=${encodeURIComponent(queueId)}`,
        { method: 'DELETE' }
      )
      removeQueued(sessionId, queueId)
    } catch {
      toast.show(gt('session.removeFailed'), { icon: 'warning', type: 'error' })
    }
  }

  /**
   * Edit a still-queued message, in place: its text and, optionally, its
   * attachments.
   *
   * `files` is optional and omitted from the request when not supplied, because
   * the endpoint reads an ABSENT key as "keep the stored attachments" and an
   * empty array as "remove them all". A text-only save must therefore not send
   * `files` at all — sending `[]` would silently wipe the user's images.
   *
   * Deliberately NOT optimistic. The drain loop can claim the row at any
   * moment; updating locally first would show the new text and then snap back
   * (or, worse, never snap back) when the save turns out to be too late. A local
   * round trip is a few milliseconds — waiting for the server keeps exactly one
   * source of truth and removes a state machine.
   *
   * On success the local entry is updated directly (this device does not wait
   * for its own broadcast). A 409 means the message is already a real turn sent
   * with the OLD text: the entry is dropped locally so the panel does not keep a
   * phantom, and the user is told why the edit did not apply.
   *
   * `sessionId` is the session the entry was QUEUED IN, and it addresses the
   * PATCH. It defaults to the active session, but callers that hold a draft
   * across a session switch must pass the original one: re-reading the active
   * session would address a queue that does not contain the queueId, and the
   * server's 409 ("already drained") would silently discard the edit.
   */
  async function editQueuedMessage(
    queueId: string,
    text: string,
    files?: FileEntry[],
    sessionId = identity.currentSessionId.value,
  ): Promise<boolean> {
    if (!queueId) return false
    if (!sessionId) return false

    try {
      await apiPatch(`/api/ai/queue?session_id=${encodeURIComponent(sessionId)}`, {
        queueId,
        message: text,
        ...(files === undefined ? {} : { files }),
      })
      updateQueuedText(sessionId, queueId, text, files)
      return true
    } catch (err) {
      const status = (err as { status?: number })?.status
      if (status === 409) {
        // Already drained. The timeline is about to render it as a real message,
        // so keeping the queue entry would be a phantom the user can never act
        // on. Same reasoning as the delete path's 409 branch.
        removeQueued(sessionId, queueId)
        toast.show(gt('chat.pending.alreadySent'), { icon: 'warning', type: 'info' })
        return false
      }
      toast.show(gt('chat.pending.editFailed'), { icon: 'warning', type: 'error' })
      return false
    }
  }

  /**
   * Act on a queued message: insert it into the running turn, or interrupt the
   * turn so it runs next. Which one the backend supports is decided by
   * `mode` — the caller passes 'insert' only when the agent reports
   * supportsMidTurn, so the endpoint and the button label always agree.
   *
   * Returns true when the action took effect. On a decline (turn already
   * finished, backend refused) the message stays queued and the caller simply
   * reports it — nothing is lost either way.
   *
   * Only 5xx and transport failures are reported as errors. A 4xx is a
   * well-formed request the backend declined (409 "not injectable", 403
   * ownership), and the message is still queued either way — reporting it as a
   * failure would contradict the reassurance that it is safe in the queue.
   * Previously ANY non-2xx went to the error toast, which made the benign 409
   * decline (attachments, turn already ended, stale queueId) show "action
   * failed" even though the drain loop would still deliver the message.
   */
  async function handlePendingAction(queueId: string, mode: 'insert' | 'interrupt'): Promise<boolean> {
    if (!queueId) return false
    const sessionId = identity.currentSessionId.value
    const path = mode === 'insert' ? '/api/ai/queue/inject' : '/api/ai/queue/interrupt'

    try {
      const resp = await fetch(
        `${path}?session_id=${encodeURIComponent(sessionId)}&queueId=${encodeURIComponent(queueId)}`,
        { method: 'POST' },
      )
      const data = await resp.json().catch(() => null) as {
        inserted?: boolean
        interrupted?: boolean
        reason?: string
        msgKey?: string
      } | null

      // Server-side failure. For insert, a 500 means the message may be
      // stranded (claimed but not restored to the queue), so it must NOT be
      // reported as "still queued" — the user has to resend. For interrupt the
      // request never took effect, so surface it too instead of failing
      // silently.
      if (resp.status >= 500) {
        toast.show(
          data?.msgKey === 'QueueInjectStranded'
            ? gt('chat.pending.insertStranded')
            : gt('chat.pending.actionFailed'),
          { icon: 'warning', type: 'error' },
        )
        return false
      }

      // Other 4xx: the request was declined (409 not injectable, 403 ownership).
      // Nothing was lost, but the user still needs to know the click did not
      // take effect. `not_queued` gets its own message because it means
      // something different from "the backend cannot join the turn".
      if (!resp.ok) {
        if (mode === 'insert') {
          toast.show(gt('chat.pending.insertFailed'), { icon: 'warning', type: 'info' })
        } else if (data?.reason === 'not_queued') {
          toast.show(gt('chat.pending.interruptNotQueued'), { icon: 'warning', type: 'info' })
        } else {
          toast.show(gt('chat.pending.actionFailed'), { icon: 'warning', type: 'error' })
        }
        return false
      }

      if (mode === 'insert') {
        if (data?.inserted) {
          // The message is now a normal conversation turn; drop it from the
          // queue panel. The backend also broadcasts queue_inject for other
          // devices; this clears it locally right away.
          removeQueued(sessionId, queueId)
          return true
        }
        // A 200 without `inserted` is not a documented response, but treat it
        // like the 409 decline: the message stays queued and runs on its own.
        toast.show(gt('chat.pending.insertFailed'), { icon: 'warning', type: 'info' })
        return false
      }

      // interrupt: the turn is stopping and the drain loop will pick this
      // message up. The bubble stays pending until its own turn starts.
      if (data?.interrupted) return true
      if (data?.reason === 'not_queued') {
        // The bubble's turn already ran (or it was cancelled): stopping the
        // current reply would achieve nothing, so the backend refused. Say so
        // rather than leaving the click with no feedback.
        toast.show(gt('chat.pending.interruptNotQueued'), { icon: 'warning', type: 'info' })
        return false
      }
      // Nothing to interrupt (turn already ended) — the drain loop will run the
      // queue anyway, so this is not a failure worth alarming about.
      return false
    } catch {
      toast.show(gt('chat.pending.actionFailed'), { icon: 'warning', type: 'error' })
      return false
    }
  }

  /**
   * Merge every queued message of a session into one, in place. Backed by the
   * atomic POST /api/ai/queue/merge: the backend deletes the old rows and
   * inserts the merged one in a single transaction, then broadcasts
   * queue_cancel (old entries) + queue_added (the merged one).
   *
   * Returns the merged queueId on success, '' on failure. The caller mirrors
   * the result locally right away (removeQueuedMany + addQueued) so this device
   * does not wait for the broadcast.
   */
  async function handleMergeQueue(): Promise<string> {
    const sessionId = identity.currentSessionId.value
    const queued = getQueue(sessionId)
    if (!sessionId || queued.length < 2) return ''

    try {
      const resp = await fetch(
        `/api/ai/queue/merge?session_id=${encodeURIComponent(sessionId)}`,
        { method: 'POST' },
      )
      const data = await resp.json().catch(() => null) as {
        queueId?: string
        text?: string
        files?: FileEntry[]
      } | null
      if (!resp.ok || !data?.queueId) {
        toast.show(gt('chat.pending.mergeFailed'), { icon: 'warning', type: 'error' })
        return ''
      }
      // The backend row is authoritative; mirror it locally so the panel shows
      // the single merged entry without waiting for the queue_cancel /
      // queue_added broadcast.
      removeQueuedMany(sessionId, queued.map((m) => m.queueId))
      addQueued(sessionId, { queueId: data.queueId, text: data.text || '', files: data.files || [] })
      return data.queueId
    } catch {
      toast.show(gt('chat.pending.mergeFailed'), { icon: 'warning', type: 'error' })
      return ''
    }
  }

  /**
   * Apply a manual reorder (the queue panel's drag) to a session's queue.
   *
   * Optimistic on purpose: the card already renders the dragged order, so the
   * store is updated before the request and rolled back to the previous order
   * if the server refuses. The server refuses (409) when the queue changed
   * underneath us — another device enqueued, or the drain loop claimed a
   * message mid-drag — because a partial order would pin the wrong message to
   * the next turn. In that case the next queue event / history load brings the
   * real order; we only need to undo the local guess.
   */
  async function reorderQueuedMessages(sessionId: string, orderedIds: string[]): Promise<boolean> {
    if (!sessionId || orderedIds.length < 2) return false
    const previous = getQueue(sessionId).map((m) => m.queueId)
    if (previous.length === 0) return false

    setQueueOrder(sessionId, orderedIds)
    try {
      const resp = await fetch(
        `/api/ai/queue/reorder?session_id=${encodeURIComponent(sessionId)}`,
        {
          method: 'POST',
          headers: { 'Content-Type': 'application/json' },
          body: JSON.stringify({ queueIds: orderedIds }),
        },
      )
      if (resp.ok) return true

      setQueueOrder(sessionId, previous)
      toast.show(
        resp.status === 409
          ? gt('chat.pending.reorderStale')
          : gt('chat.pending.reorderFailed'),
        { icon: 'warning', type: resp.status === 409 ? 'info' : 'error' },
      )
      return false
    } catch {
      setQueueOrder(sessionId, previous)
      toast.show(gt('chat.pending.reorderFailed'), { icon: 'warning', type: 'error' })
      return false
    }
  }

  // ── Cleanup ──
  /**
   * Clean up streaming state when the operation is about to disturb the
   * session the panel is currently showing (switch/create/fork/rewind, or
   * archiving/destroying the CURRENT session).
   *
   * `targetSessionId` is the session the caller is operating on. When it names
   * a DIFFERENT session than the one on screen, this is a no-op.
   *
   * Why the guard is load-bearing: the cleanup tears down the live stream
   * (a real `unsubscribe`, unfinished tools stamped done, `loading` cleared).
   * Archiving or destroying some OTHER session used to run that cleanup against
   * the session on screen, which killed a turn the user was actively watching:
   * the spinner vanished, unfinished tools showed their completed check, the
   * input flipped back to "send" — a convincing "already finished" state — while
   * the backend kept running. Its content/done events then had no subscriber and
   * were dropped, so the reply never arrived until the user switched away and
   * back (which re-subscribes and reloads from the DB).
   *
   * Callers whose target IS the panel's session omit the argument (or pass the
   * current id): switchSession/createSession/forkSession/rewindSession/
   * continueFromExecution intentionally rebuild the current view, so clearing
   * the old stream first is correct.
   */
  function cleanupActiveStream(targetSessionId?: string) {
    if (targetSessionId && targetSessionId !== identity.currentSessionId.value) return
    if (!loading.value) return
    disconnectStream(true)
    const sm = messages.value.find(m => m.role === 'assistant' && m.streaming)
    if (sm) {
      delete sm.streaming
      if (sm.blocks) {
        for (const block of sm.blocks as Array<Record<string, unknown>>) {
          // Sub-agent calls (task/Agent) legitimately run for minutes inside a
          // child session whose inner events never reach this wire, so they are
          // exempt from the generic "stamp everything done" sweep — the same
          // exemption the streaming tool watchdog applies (useChatStream). Without
          // it a still-working sub-agent shows its finished check.
          if (block.type === 'tool_use' && !block.done && !isSubagentToolName(block.name as string | undefined)) {
            // This view is walking away from a turn that is still running, so
            // nothing here finished — label it interrupted rather than success.
            closeToolAsInterrupted(block)
          }
        }
      }
    }
    updateRenderedContents(true)
    loading.value = false
  }

  // ── Unified session operations (cleanup + core) ──

  async function switchSession(sessionId: string, projectPath?: string) {
    cleanupActiveStream()
    _clearInputState()
    // No clearPendingMessages here — loadHistory's parseMessages + queueAppend
    // replaces the entire messages array, so old pending messages are naturally
    // removed. Explicit clearPendingMessages would erase pending messages before
    // loadHistory can restore them from the backend queue field.
    await switchSessionCore(sessionId, projectPath)
    _restoreInputState()
  }

  async function createSession(agentId?: string) {
    cleanupActiveStream()
    _clearInputState()
    clearPendingMessages()
    await createSessionCore(agentId)
  }

  async function archiveSession(sessionId: string, backend?: string) {
    // Only disturb the panel's stream when the session being archived IS the one
    // on screen; archiving another session must not kill the running turn the
    // user is watching (see cleanupActiveStream).
    cleanupActiveStream(sessionId)
    // Cancel running session before archiving to kill the CLI process
    if (runningSessions.value.has(sessionId)) {
      try { await cancelChat(sessionId) } catch {}
    }
    // Clear backend queue for archived session
    try {
      await fetch(`/api/ai/queue?session_id=${encodeURIComponent(sessionId)}`, { method: 'DELETE' })
    } catch {}
    clearPendingMessages(sessionId)
    await archiveSessionCore(sessionId, backend)
  }

  /** Archive the current session (convenience for ChatInputBar button). */
  async function archiveCurrentSession(deleteDraft: (id: string) => void) {
    const archivedId = identity.currentSessionId.value
    if (!archivedId) return
    cleanupActiveStream()
    // Cancel running session before archiving to kill the CLI process
    if (runningSessions.value.has(archivedId)) {
      try { await cancelChat(archivedId) } catch {}
    }
    try {
      await fetch(`/api/ai/queue?session_id=${encodeURIComponent(archivedId)}`, { method: 'DELETE' })
    } catch {}
    clearPendingMessages(archivedId)
    await archiveSessionCore(archivedId, identity.currentBackend.value)
    deleteDraft(archivedId)
    // The session no longer exists — drop its attachment snapshot too so it
    // can't be resurrected by a future switch back to the same id.
    _restoreInputState.cleanupDraft?.(archivedId)
    // Same for the per-card ask answers: keyed per card, they would otherwise
    // accumulate for every archived session.
    clearAskStatesByPrefix(askSessionPrefix(archivedId))
  }

  /** Delete a specific session — it leaves the list immediately and cannot be recovered. */
  async function destroySession(sessionId: string) {
    // Same reasoning as archiveSession: destroying another session must not tear
    // down the stream of the one the user is watching.
    cleanupActiveStream(sessionId)
    if (runningSessions.value.has(sessionId)) {
      try { await cancelChat(sessionId) } catch {}
    }
    try {
      await fetch(`/api/ai/queue?session_id=${encodeURIComponent(sessionId)}`, { method: 'DELETE' })
    } catch {}
    clearPendingMessages(sessionId)
    await destroySessionCore(sessionId)
  }

  /** Delete the current session — it leaves the list immediately and cannot be recovered. */
  async function destroyCurrentSession(deleteDraft: (id: string) => void) {
    const destroyedId = identity.currentSessionId.value
    if (!destroyedId) return
    cleanupActiveStream()
    if (runningSessions.value.has(destroyedId)) {
      try { await cancelChat(destroyedId) } catch {}
    }
    try {
      await fetch(`/api/ai/queue?session_id=${encodeURIComponent(destroyedId)}`, { method: 'DELETE' })
    } catch {}
    clearPendingMessages(destroyedId)
    await destroySessionCore(destroyedId)
    deleteDraft(destroyedId)
    // Drop the attachment snapshot for the destroyed session.
    _restoreInputState.cleanupDraft?.(destroyedId)
    // ...and its per-card ask answers (see archiveCurrentSession).
    clearAskStatesByPrefix(askSessionPrefix(destroyedId))
  }

  /** Continue a task execution as a new chat session. */
  async function continueFromExecution(taskId: number, execId: number, switchTabFn: (tab: string) => void): Promise<boolean> {
    cleanupActiveStream()
    return await continueFromExecutionCore(taskId, execId, switchTabFn)
  }

  /** Fork the current session into a single chat or a new group. */
  async function forkSession(sessionId: string, beforeMessageId?: number, target?: ForkTarget): Promise<boolean> {
    cleanupActiveStream()
    _clearInputState()
    clearPendingMessages()
    return await forkSessionCore(sessionId, beforeMessageId, target)
  }

  /** Rewind/回溯 the current session in place — truncate history after the
   *  anchor assistant message and reset the AI-side session. Returns the plain
   *  text of the first removed user message ('' when none) for input prefill.
   *  No input clearing / pending removal: the panel keeps its state and the
   *  caller replaces the input text with the restored message afterwards. */
  async function rewindSession(sessionId: string, beforeMessageId: number): Promise<string> {
    cleanupActiveStream()
    return await rewindSessionCore(sessionId, beforeMessageId)
  }

  /** Check whether a continued session already exists for a task execution. */
  async function checkContinueSession(taskId: number, execId: number): Promise<{ exists: boolean; sessionId: string }> {
    return await checkContinueSessionCore(taskId, execId)
  }

  // ── Register identity actions ──

  /** Wire the identity singleton's proxy callbacks to our unified methods.
   *  Call this from ChatPanel's setup. */
  function registerIdentityActions(extra: {
    sendMessage: (text: string) => Promise<void>
    openChatPanel: () => void
    /** Enqueue into an arbitrary session without switching (session picker). */
    enqueueToSession?: (sessionId: string, text: string, entries: FileEntry[], queueId?: string) => Promise<boolean>
  }) {
    identity.registerSessionActions({
      switchSession,
      createSession,
      archiveSession,
      destroySession,
      leaveGoneSession: leaveGoneSessionCore,
      sendMessage: extra.sendMessage,
      enqueueToSession: extra.enqueueToSession,
      openChatPanel: extra.openChatPanel,
      continueFromExecution,
      forkSession,
      checkContinueSession,
    })
  }

  return {
    // Queue operations
    enqueueMessage,
    handleRemovePending,
    editQueuedMessage,
    handlePendingAction,
    handleMergeQueue,
    reorderQueuedMessages,
    // Unified session operations
    switchSession,
    createSession,
    archiveSession,
    archiveCurrentSession,
    destroySession,
    destroyCurrentSession,
    continueFromExecution,
    forkSession,
    rewindSession,
    checkContinueSession,
    // Cleanup
    cleanupActiveStream,
    // Identity registration
    registerIdentityActions,
  }
}
