import { ref, computed, type Ref } from 'vue'
import { gt } from '@/composables/useLocale'
import { useToast } from '@/composables/useToast.ts'
import { useDialog } from '@/composables/useDialog'
import { useSessionIdentity, refreshGroupRosterIfRegistered } from '@/composables/useSessionIdentity.ts'
import { onAppResume } from '@/composables/useAppForeground'
import { useAppMode } from '@/composables/useAppMode'
import { useGlobalEvents } from '@/composables/useGlobalEvents'
import { appLog } from '@/utils/appLog'
import { refreshPendingCards } from '@/composables/useCardPending'
import { beginHeavyOp, endHeavyOp, jankMark } from '@/utils/jankMonitor'
import { reportCancelRoundTrip } from '@/utils/cancelRoundTrip'

const TAG = 'ChatSession'
import { updateAvailableModes, updateCommandState, updateAvailableThinkingEfforts, setConfigOptions, clearUsageStateById, updateUsageState, currentAgentId as _currentAgentId, clearSessionIdentity, reconcileRunningSessions, reconcileThinkingEffort, currentSessionArchived, currentSessionTask } from '@/composables/useSessionIdentity.ts'
import { getRecentSession, clearRecentSession, registerSkipRecentSessionSource } from '@/composables/useRecentSession'
import { clearPlanState, updatePlanEntries } from '@/composables/usePlanProgress'
import { clearSessionCardLiveStates } from '@/utils/cardLiveState'
import { discardPendingMessageNavigation } from '@/composables/useMessageNavigation'
import { clearTeamState, updateTeamState } from '@/composables/useTeamState'
import { useAgents, restoreACPModelView, getAgentThinkingEffortLevels, populateACPStateFromCache, updateACPModelList, applyResolvedModelList } from '@/composables/useAgents'
import { looksLikeAgentAuthError } from '@/utils/agentAuthError'
import { resolveModelSelection } from '@/utils/modelSelection'
import { store } from '@/stores/app.ts'
import { buildMessageSnapshot, parseMessages } from '@/utils/chatSessionUtils.ts'
import { isTransportError } from '@/utils/networkError'
import { forceCleanupStreamingState, type ChatMessage, type ChatMessageAction } from '@/utils/chatStreamUtils.ts'
import { warmWorktreeCache } from '@/composables/useWorktreeAnnotation.ts'
import { syncFromHistory, clearQueue, beginQueueSnapshot } from '@/composables/useMessageQueue.ts'
import { hasChatScrollPosition, shouldRestoreChatScroll } from '@/utils/chatScrollMemory'
import { markSessionRead as markSessionReadRequest } from '@/utils/sessionRead'
import { markVisibleSessionRead } from '@/composables/sessionReadGate'
import { takePendingOpenSession } from '@/composables/usePendingSessionOpen'

// Module-level one-time session list load (replaces continuous polling)
// Accessible from App.vue without instantiating useChatSession
let _sessionsLoadPromise: Promise<void> | null = null

/**
 * Signature of the per-session unread/pending badges from the last completed
 * load, used to decide whether `sessionListVersion` must be bumped.
 *
 * Rows render their own `unreadCount`/`pendingCard`, so a change to either
 * must refresh the list even when the aggregate unread count is unchanged
 * (one session read while another becomes unread). `null` means "no completed
 * load yet", which forces a bump on the first one.
 */
let _lastBadgeSignature: string | null = null

/**
 * The session creation currently in flight, if any — shared so that every
 * caller which independently decided "this project has no session left, create
 * one" lands on the SAME new session.
 *
 * That decision is made in three places: the local archive/destroy response
 * handler, App.vue's `session_removed` handler, and the 404 recovery path. They
 * can all observe an empty list at the same moment, because archiving the LAST
 * session broadcasts `session_removed` to every client INCLUDING the one that
 * initiated it (BroadcastEvent has no sender exclusion) while that client's
 * archive response handler is already re-fetching the list. Each POST inserts
 * its own row, producing the reported pair of "新会话 1" + "新会话 2".
 *
 * Keyed by the requested agent so an explicit "new session with agent B" is
 * never swallowed by a concurrent default creation. Module-level (like
 * `_sessionsLoadPromise`) so `resetChatSessionState` can drop it on a project
 * switch; a hung request must not block creation in the next project.
 */
let _createInFlight: { agentId: string; promise: Promise<void> } | null = null

/**
 * True while a session switch is in flight (old messages cleared, new history
 * loading) — distinct from `loading`, which means "AI is generating".
 *
 * Module-level rather than per-composable-instance because TWO components in
 * different subtrees read it: the chat message area (ChatPanelContent →
 * ChatMessageList) and the chat title bar in App.vue. The title bar lives in
 * App.vue, which never calls useChatSession — a local ref there would leave the
 * header unable to render its switching skeleton and it would flash the
 * placeholder instead. Exported so App.vue can import it directly.
 */
export const switching = ref(false)

/**
 * ForkTarget describes where a fork lands. `kind` picks the target shape:
 * 'chat' creates a single-agent session (optionally with an agent override),
 * 'group' creates a group from `hostAgentId` + `memberAgentIds` (an empty host
 * means free mode, which needs at least two members).
 *
 * Module-level export so the manager/identity type declarations can reference it
 * without importing the composable itself.
 */
export interface ForkTarget {
  kind?: 'chat' | 'group'
  agentId?: string
  hostAgentId?: string
  memberAgentIds?: string[]
}

export async function loadSessionsOnce(): Promise<void> {
  // Dedup: if a load is already in-flight, reuse its promise instead of
  // firing a duplicate request (e.g. App.vue + ChatPanelContent.vue
  // mounting in quick succession).
  if (_sessionsLoadPromise) return _sessionsLoadPromise
  _sessionsLoadPromise = (async () => {
    try {
      const identity = useSessionIdentity()
      const res = await fetch('/api/ai/sessions')
      if (res.ok) {
        const data = await res.json()
        const sessions: Array<{ running?: boolean; unreadCount?: number; pendingCard?: boolean; id: string }> = data.sessions || []
        const unreadCount = sessions.filter(s =>
          (s.unreadCount! > 0 || s.pendingCard) && s.id !== identity.currentSessionId.value
        ).length
        // Capture the previous values before writing, so we can tell whether
        // anything actually changed.
        const unreadChanged = store.state.chatUnreadCount !== unreadCount
        store.state.chatUnreadCount = unreadCount
        // Update session count for header indicator
        let countChanged = false
        if (typeof data.totalCount === 'number') {
          countChanged = store.state.sessionCount !== data.totalCount
          store.state.sessionCount = data.totalCount
        }
        // Per-session unread/pending state is rendered on every row
        // (SessionList's `.session-status`), so a change there needs the
        // list refreshed even when the AGGREGATE is unchanged — e.g. one
        // session marked read while another becomes unread. Comparing only the
        // total would leave those badges stale.
        const badgeSignature = sessions
          .map(s => `${s.id}:${s.unreadCount || 0}:${s.pendingCard ? 1 : 0}`)
          .join(',')
        const badgesChanged = badgeSignature !== _lastBadgeSignature
        _lastBadgeSignature = badgeSignature
        // Populate runningSessions set from API data (full authoritative list)
        const runningChanged = reconcileRunningSessions(sessions, true)
        // Signal any mounted session list (drawer/sidebar) to refresh in real time.
        // loadSessionsOnce is the single funnel for read/complete/archive/delete
        // state refreshes, so bumping the version here keeps the list in sync
        // even for changes that don't emit a WS event (e.g. mark-as-read).
        //
        // Bump ONLY when something changed. This runs several times per project
        // switch (App.vue's background load, then ChatPanelContent's mount), and
        // an unconditional bump made every call trigger a full refresh wave of
        // the session list, the cross-project overview and the tag list —
        // measured at three identical requests per endpoint per switch. A
        // no-op reload must not schedule that work.
        if (unreadChanged || countChanged || badgesChanged || runningChanged) {
          store.state.sessionListVersion++
        }
      }
    } catch { /* ignore */ }
    finally {
      _sessionsLoadPromise = null
    }
  })()
  return _sessionsLoadPromise
}

/** Reset internal dedup state — called during SPA hot project switch. */
export function resetChatSessionState(): void {
  _sessionsLoadPromise = null
  _lastBadgeSignature = null
  _createInFlight = null
  // Module-level state: without this a test that leaves a switch in flight would
  // leak `switching=true` into the next one (the header/bubble skeletons would
  // then render when they must not).
  switching.value = false
}

export interface UseChatSessionOptions {
  currentSessionId: Ref<string>
  messages: Ref<Array<Record<string, unknown>>>
  /** Single write channel for the messages array (chatMessageReducer). */
  dispatch: (action: ChatMessageAction) => void
  loading: Ref<boolean>
  inputDisabled: Ref<boolean>
  blockTasks: Record<string, unknown>
  expandedTools: Ref<Record<string, boolean>>
  /** Parses an assistant row's content JSON into blocks. `liveStreaming` marks a
   *  row belonging to a turn that is still running, whose `done` flags are
   *  current facts and must not be defaulted to "finished". */
  onParseAssistantContent: (content: string, opts?: { liveStreaming?: boolean }) => Record<string, unknown>
  onExtractScheduledTasks: (msgs: Array<Record<string, unknown>>) => void
  onRenderUpdate: (forceFull: boolean) => void
  onScrollBottom: (force?: boolean) => void
  onDisconnectStream: () => void
  onOpen: () => void
  onStreamDone?: () => void
  /** Defensive fallback: create the streaming placeholder when a running event
   *  arrives while loading is false but the stream_start event hasn't created
   *  one yet (delayed/lost). The placeholder is normally event-driven. */
  onEnsureStreamingPlaceholder?: () => void
  /** Re-establish the WS stream subscription for a session. subscribe() dedupes
   *  the same session, so an authoritative resync (manual refresh / foreground
   *  return) that must repair a server-side-dropped subscription needs this
   *  force re-subscribe instead. */
  onResubscribeStream?: (sessionId: string) => void
  /** Called at the start of every rebuild of the CURRENT session (the refresh
   *  button and the resume-driven reopen), while the old list is still on
   *  screen. The owner saves the reading position AND arms the restore here
   *  (ChatMessageList only saves on a session change, and a rebuild keeps the
   *  id), so the rebuilt list returns the reader to where they were instead of
   *  the top. */
  onBeforeRebuild?: () => void
}

export function useChatSession(options: UseChatSessionOptions) {
  const {
    currentSessionId,
    messages,
    dispatch,
    loading,
    inputDisabled,
    blockTasks,
    expandedTools,
    onParseAssistantContent,
    onExtractScheduledTasks,
    onRenderUpdate,
    onScrollBottom,
    onDisconnectStream,
    onEnsureStreamingPlaceholder,
    onResubscribeStream,
    onBeforeRebuild,
  } = options

  const toast = useToast()
  const dialog = useDialog()

  // HOST axis. On Android a resume ALWAYS rebuilds the session, because the OS
  // froze the WebView while paused (see the resume listener below). Same
  // predicate as App.vue's syncToNative gate: isAppMode alone is also true in
  // the Electron shell, whose window merely minimizes and keeps running —
  // desktop rebuilds only what a hide actually left stale.
  //
  // The foreground signal itself is no longer read here: every "may I clear the
  // badge" decision moved into sessionReadGate, which consults it alongside the
  // chat-panel visibility predicate. Reading it locally is what let six copies
  // of the rule drift apart.
  const { isAppMode, isDesktopApp } = useAppMode()
  // True while the global WS is replaying events missed while disconnected.
  // Replayed completions (session finished while the app was backgrounded and
  // the WS was down) must NOT be auto-marked read — the user never saw them.
  const { isReplayingEvents } = useGlobalEvents()

  // ── Session state sync helper ──
  // Shared logic for syncing session identity, available modes/commands/plan,
  // change detection, message replacement, and running/replay stream connection.
  // Used by both the recovery path and the main path in loadHistory.
  // Returns { synced, keepInputDisabled }:
  //   synced: true if state was applied (false when skipIfUnchanged detected no change)
  //   keepInputDisabled: true when replayPending requires input to remain locked
  function syncSessionState(
    sessionData: Record<string, unknown>,
    forceScrollBottom: boolean,
    skipIfUnchanged: boolean,
    immediate: boolean,
    queueSnapshotGen: number,
  ): { synced: boolean; keepInputDisabled: boolean } {
    const rawMsgs = (sessionData.messages as Array<Record<string, unknown>> | undefined) || []
    const isRunning = !!sessionData.running
    const isReplayPending = !!sessionData.replayPending

    // ── Session identity guard ──
    // A stale loadHistory response (e.g. for a session the user just switched
    // away from) must NEVER leak into the current session's message list. This
    // is the root cause of the "new session shows old session's messages" bug:
    // the db_load dispatch below previously ran BEFORE this check, so a
    // mismatched response already contaminated messages (and overwrote
    // currentSessionId) by the time the mismatch was merely logged.
    //
    // - Recovery path: currentSessionId is set to the response's sessionId
    //   right before this call, so requestedId === returnedId (no false reject).
    // - Main path: currentSessionId equals the requested session_id, so a
    //   mismatch here means the response is stale — discard it entirely without
    //   touching messages, identity, or the change-detection snapshot.
    const returnedId = (sessionData.sessionId as string) || ''
    const requestedId = currentSessionId.value
    if (returnedId && requestedId && returnedId !== requestedId) {
      appLog.w(TAG, `syncSessionState: rejecting stale response for ${returnedId} (current is ${requestedId})`)
      return { synced: false, keepInputDisabled: false }
    }

    // ── Server-authoritative switch flags ──
    // autoApprove / cruise are session flags, NOT message state, so they must be
    // read back BEFORE the change-detection early return below — otherwise a
    // refresh whose message snapshot happens to be unchanged (WS reconnect, a
    // `completed` session_update) would leave them stale. clearSessionIdentity()
    // resets both on every switch, and a toggle made on another device must
    // surface here. Placed AFTER the stale-response guard so a response for a
    // session the user just left cannot write its flags into the current one.
    if (sessionData.autoApprove !== undefined) {
      autoApprove.value = sessionData.autoApprove as boolean
    }
    if (sessionData.cruise !== undefined) {
      cruise.value = sessionData.cruise as boolean
    }

    // ── Agent Team roster ──
    // Same reason as the two flags above: session-level live state, read back
    // BEFORE the change-detection early return. team_update is a LIVE event
    // (emitted only when the team changes), so a client that opens or
    // reconnects mid-team never receives one and the panel stayed hidden for
    // anyone who was not watching at that moment. The backend now ships its
    // cached snapshot with the history response (same treatment as planState).
    // `members` is checked because an empty roster means "no team" and must not
    // create a panel.
    const teamState = sessionData.teamState as { members?: Array<unknown> } | undefined
    if (teamState && Array.isArray(teamState.members) && teamState.members.length > 0) {
      updateTeamState(teamState as Parameters<typeof updateTeamState>[0])
    }

    // ── Change detection ──
    // The read-only shell's two facts (archived / task attribution) are synced
    // BEFORE the early return: they are not part of the message snapshot, so a
    // "content unchanged" refresh would otherwise leave them stale — an archived
    // session restored elsewhere would keep showing the "已归档" banner.
    currentSessionArchived.value = sessionData.archived === true
    currentSessionTask.value = typeof sessionData.taskId === 'number' && sessionData.taskId > 0
      ? {
          taskId: sessionData.taskId,
          taskName: (sessionData.taskName as string) || '',
          executionId: typeof sessionData.executionId === 'number' ? sessionData.executionId : 0,
          at: typeof sessionData.taskExecutionAt === 'string' ? sessionData.taskExecutionAt : '',
        }
      : null
    const newSnapshot = buildMessageSnapshot(rawMsgs)
    if (skipIfUnchanged && newSnapshot === lastMessageSnapshot && !isRunning) {
      // No UI refresh needed. The `&& !isRunning` above means this branch only
      // runs for a NOT-running response, so recording it here is the
      // authoritative "run has ended" that runReload needs — and this early
      // return is precisely the path that would otherwise skip the assignment
      // below. (A "still running" response falls through to the main path.)
      lastAuthoritativeRunning = isRunning
      authoritativeRunning.value = isRunning
      return { synced: false, keepInputDisabled: false } // no change, skip UI refresh
    }
    lastMessageSnapshot = newSnapshot

    // Record the per-session running state for runReload, which must decide
    // whether it is safe to tear the stream subscription down. The sessions
    // LIST and this history response read the same server-side source, but this
    // one is fetched LATER (so fresher) and, unlike the list, a bailed load
    // leaves the value null — which runReload treats as "no answer, do not tear
    // down" rather than as "finished". Set only AFTER the identity guard above:
    // a stale response for another session must not pollute it.
    lastAuthoritativeRunning = isRunning
    authoritativeRunning.value = isRunning

    // ── Message replacement ──
    const prevCount = messages.value.length
    const newCount = rawMsgs.length
    const sameCore = prevCount === newCount && prevCount > 0 && rawMsgs.slice(0, -1).every((m: Record<string, unknown>, i: number) => m.id === messages.value[i]?.id)
    if (!sameCore) {
      expandedTools.value = {}
    }
    const parsed = parseMessages(rawMsgs, onParseAssistantContent, isRunning)

    // Merge DB rows into the current array via the reducer (single write
    // channel). rebuildFromDb rebuilds the array from the authoritative DB
    // snapshot, preserving only the live streaming placeholder, pending queued
    // bubbles and adopted _remote rows — so every loadHistory converges to what
    // an app restart would show (the ActionBar refresh behaves like a restart).
    //
    // isRunning is passed through because "the snapshot has no row for the live
    // placeholder" is ambiguous: while the session is still running it usually
    // means the snapshot was served before the backend committed the streaming
    // row (the row is inserted after the ACP connection spawns/resumes, which
    // takes seconds, while this GET takes ~200ms). Dropping the placeholder
    // then strands the rest of the turn — content events carry no message id,
    // so they are buffered until a stream_start that already passed, leaving an
    // empty bubble with no spinner until a refresh. Only when the session is no
    // longer running is the DB genuinely final and the placeholder disposable.
    dispatch({ type: 'db_load', dbMessages: parsed as ChatMessage[], sessionRunning: isRunning })
    // The loaded-window cursor follows the authoritative DB snapshot: after a
    // db_load the oldest loaded row IS the snapshot's oldest DB row. This
    // update is idempotent for repeated loads of the same window, and a new
    // window (different session / grew) always lands on the correct oldest id.
    // While the snapshot holds no DB rows, the cursor is cleared (nothing
    // loaded to paginate from).
    oldestLoadedId.value = oldestDbId(parsed)
    const prevTotal = totalMessages.value
    totalMessages.value = (sessionData.total as number) || messages.value.length
    // Queued messages are NOT part of `messages` any more; the authoritative
    // snapshot rebuilds the separate queue store. This is what makes a
    // cross-device queue_added or a missed queue_drain self-heal on the next
    // loadHistory. The generation tells the store whether this snapshot can
    // disprove an in-flight entry (drained while backgrounded) or may merely
    // predate its commit (see syncFromHistory).
    syncFromHistory(
      returnedId,
      sessionData.queue as Array<{ queueId: string; text?: string }> | undefined,
      queueSnapshotGen,
    )
    // Re-evaluate history existence only when the session actually grew new
    // messages (total increased) or this is a different session. A routine
    // refresh of an already-exhausted history must NOT clear noMoreHistory —
    // otherwise the top scroll would re-fire an empty loadMore after every
    // polling/refresh loadHistory.
    if (totalMessages.value > prevTotal) {
      noMoreHistory.value = false
    }

    // ── Identity sync ──
    currentSessionId.value = returnedId
    currentSessionTitle.value = (sessionData.sessionTitle as string) || ''
    currentBackend.value = (sessionData.backend as string) || ''
    currentSessionType.value = (sessionData.sessionType as string) || ''
    currentAgentId.value = (sessionData.agentId as string) || ''
    // ── ACP model list ──
    // Must run BEFORE syncModelFromData below, which resolves the display name
    // from agent.models: an ACP-only modelId would otherwise render as its raw id
    // instead of its name.
    //
    // A brand-new session never talks to ACP, so this is the only way its model
    // list can include ACP-only models (e.g. "Auto"): the backend resolves them
    // from the agent-level capability registry and returns them here.
    //
    // Prefer the backend-resolved list — it already applied ACP membership over
    // the discovered skeleton. The raw `models` fallback covers an emit path
    // with no model source to resolve against.
    const modelListState = sessionData.modelListState as {
      models?: Array<{ id: string; name: string; provider?: string; providerId?: number }>
      resolvedModels?: Array<{ id: string; name: string; default: boolean; provider?: string; providerId?: number }>
      currentModelId?: string
    } | undefined
    if (currentAgentId.value) {
      if (modelListState?.resolvedModels && modelListState.resolvedModels.length > 0) {
        applyResolvedModelList(currentAgentId.value, modelListState.resolvedModels)
      } else if (modelListState?.models && modelListState.models.length > 0) {
        updateACPModelList(currentAgentId.value, modelListState.models, modelListState.currentModelId)
      }
    }
    syncModelFromData(currentAgentId.value, sessionData.modelId as string)
    const thinkingState = sessionData.thinkingEffortState as {
      currentId?: string
      userPicked?: boolean
      modelId?: string
      availableLevels?: Parameters<typeof updateAvailableThinkingEfforts>[0]
    } | undefined
    // A pick belongs to the model it was made under. When the server returns a
    // pick stored for another model, do not present it as this model's choice;
    // fall back to this model's default instead.
    const pickModelId = thinkingState?.modelId || currentModelId.value
    const pickApplies = !thinkingState?.userPicked || pickModelId === currentModelId.value
    reconcileThinkingEffort(
      pickApplies ? thinkingState?.currentId || '' : '',
      thinkingState?.availableLevels || [],
      currentAgentId.value, pickApplies ? pickModelId : currentModelId.value,
      pickApplies && !!thinkingState?.userPicked,
    )
    syncModeFromData(
      (sessionData.modeState as Record<string, unknown>)?.currentModeId as string || '',
      (sessionData.modeState as Record<string, unknown>)?.availableModes as Array<{id: string; name: string}> || [],
    )
    syncUsageFromData(sessionData.usageState as { used?: number; size?: number; cost?: number; currency?: string; inputTokens?: number; outputTokens?: number }, returnedId)
    // (autoApprove / cruise are read back earlier, before the change-detection
    // early return — see the "Server-authoritative switch flags" block above.)

    // ── Available modes / thinking / commands / plan ──
    const modeState = sessionData.modeState as Record<string, unknown> | undefined
    if (modeState && (modeState.availableModes as Array<unknown>)?.length > 0) {
      updateAvailableModes(modeState.availableModes as Array<{id: string; name: string}>)
    }
    if (!thinkingState?.availableLevels?.length && sessionData.agentId) {
      // Fallback: agent config (e.g. OpenCode/Kimi ACP don't expose thought_level)
      const agentLevels = getAgentThinkingEffortLevels(sessionData.agentId as string)
      if (agentLevels.length > 0) {
        updateAvailableThinkingEfforts(agentLevels.map((id: string) => ({ id, name: id })))
      }
    }
    // Agent-declared generic options (codex fast-mode, issue #634). Replaced
    // wholesale on every load: the list is per-model, so a session switch must
    // not keep the previous session's toggle on screen.
    setConfigOptions(sessionData.configOptions as Parameters<typeof setConfigOptions>[0])
    if (Array.isArray(sessionData.commands) && (sessionData.commands as Array<unknown>).length > 0 && availableCommands.value.length === 0) {
      updateCommandState(sessionData.commands as Array<{ name: string; description: string; inputHint?: string }>)
    }
    const planState = sessionData.planState as Record<string, unknown> | undefined
    if (planState && (planState.entries as Array<unknown>)?.length > 0) {
      updatePlanEntries(planState.entries as Array<{ content: string; priority: 'high' | 'medium' | 'low'; status: 'pending' | 'in_progress' | 'completed' }>)
    }

    // ── Tasks + render ──
    onExtractScheduledTasks(messages.value)
    onRenderUpdate(forceScrollBottom)

    // ── Running / replay / idle ──
    // The streaming placeholder is data-driven now: rebuildFromDb restores it
    // from the DB streaming=1 row (opening a mid-stream session) and the
    // backend's per-prompt stream_start event creates it for live streams —
    // so no onConnectStream call is needed here.
    let keepInputDisabled = false
    if (isRunning) {
      loading.value = true
      onScrollBottom(forceScrollBottom)
    } else if (isReplayPending) {
      loading.value = true
      if (immediate) keepInputDisabled = true
      else inputDisabled.value = true
      onScrollBottom(forceScrollBottom)
    } else {
      loading.value = false
      onScrollBottom(forceScrollBottom)
    }

    return { synced: true, keepInputDisabled }
  }

  // ── Identity refs from singleton ──
  const identity = useSessionIdentity()
  const { currentSessionTitle, currentBackend, currentSessionType, currentAgentId, currentModelId, currentModelName, runningSessions, runningSessionsVersion, availableCommands, autoApprove, cruise, modeState } = identity

  // ── Agents from singleton ──
  const { agents, loadAgents, getAgentBackend, getAgentName, getAgent, getAgentModel, getDefaultModelId, agentHeaderTitle: makeAgentTitle, supportsACP } = useAgents()

  // Helper: sync model state from server data, preferring persisted modelId
  // over the agent default. Falls back to agent default when server has no model.
  //
  // Both sources are resolved against the agent's CURRENT list: a persisted id
  // the agent no longer offers (refreshed away) falls back to the new default
  // instead of keeping a dead id on the chip and shipping it on the next turn.
  //
  // With NO candidate at all the agent's own default is the candidate. That is
  // not a merge guess, it is what the next turn will run: the server falls back
  // to DefaultModelID() for an explicit-only binding (see resolveAgentConfig —
  // the ACP case is the only one that leaves the model empty), and for the
  // in-process agent the turn's model is DefaultModelID() outright. Resolving
  // an empty candidate instead left the chip blank whenever the list was also
  // empty at that moment (built-in agent + provider, chat_sessions.model = ''),
  // which renders as the「默认」placeholder even though a concrete model runs.
  function syncModelFromData(agentId: string, modelIdFromServer: string) {
    const agent = getAgent(agentId)
    const candidate = modelIdFromServer || identity.loadModelPref(agentId) || getDefaultModelId(agentId) || ''
    const { modelId, modelName } = resolveModelSelection(
      agent?.models || [],
      agent?.preferredModel || '',
      candidate,
      (id) => getAgentModel(agentId, id)?.name,
    )
    currentModelId.value = modelId
    currentModelName.value = modelName
  }

  function syncModeFromData(modeIdFromServer?: string, availableModes?: Array<{id: string; name: string}>) {
    modeState.syncAndFallback(modeIdFromServer || '', availableModes || [], currentAgentId.value)
  }

  // Helper: sync usage state from server data.
  // When usageStateData is present and size > 0, update the per-session cache.
  // When missing or size=0, do NOT clear the existing cache entry — it may
  // have been populated by SSE usage_update events for a running session.
  // The backend REST API returns usageState only when an ACP connection exists
  // with cached data; CLI sessions and reaped ACP connections return nil.
  // Clearing on missing data would discard valid SSE-cached values, causing
  // the context progress bar to disappear when switching back to a running session.
  function syncUsageFromData(usageStateData?: { used?: number; size?: number; cost?: number; currency?: string; inputTokens?: number; outputTokens?: number; totalTokens?: number; cachedReadTokens?: number; cachedWriteTokens?: number; thoughtTokens?: number; cacheCreationTokens?: number; cacheHitTokens?: number; cacheMissTokens?: number; credit?: number; usageByCategory?: Record<string, number> }, sessionId?: string) {
    if (!usageStateData) return
    // "Carries anything", not "size > 0": a session whose only billing was a
    // generation tool has credit with no context window, and dropping the whole
    // snapshot here left the panel showing 0 until the next usage_update.
    const hasAny = (usageStateData.size ?? 0) > 0 || (usageStateData.used ?? 0) > 0 ||
      (usageStateData.credit ?? 0) > 0 || (usageStateData.inputTokens ?? 0) > 0 ||
      (usageStateData.outputTokens ?? 0) > 0 || (usageStateData.totalTokens ?? 0) > 0
    if (hasAny) {
      updateUsageState(usageStateData.used ?? 0, usageStateData.size ?? 0, usageStateData.cost, usageStateData.currency, sessionId, usageStateData.inputTokens, usageStateData.outputTokens, usageStateData.totalTokens, usageStateData.cachedReadTokens, usageStateData.cachedWriteTokens, usageStateData.thoughtTokens, usageStateData.cacheCreationTokens, usageStateData.cacheHitTokens, usageStateData.cacheMissTokens, usageStateData.credit, usageStateData.usageByCategory)
    }
  }

  // Switching state — true while a session switch is in progress (distinct from
  // "loading" which means "AI is generating"). Used to show a fade/placeholder
  // transition so the user sees immediate feedback instead of a frozen UI.
  // `switching` is the module-level ref above (shared with App.vue's header);
  // the returned object keeps exposing it as `session.switching`.
  const pendingSessionOps = ref(new Set<string>())

  // Fallback polling timer for WS disconnect

  // Pagination state
  const totalMessages = ref(0)
  const loadingMore = ref(false)
  // Server confirmed there are no older messages (a loadMore returned empty).
  // Once set, hasMore is forced to false so scrolling to the top never fires
  // another loadMore for this session. Reset on switchSession (new session)
  // or when a loadHistory reports the session grew (total increased) — a
  // routine refresh of an already-exhausted history keeps the flag set.
  const noMoreHistory = ref(false)
  // 「这次切换要读归档会话的历史」：只读壳从会话检索里打开归档会话时由
  // switchSession 的 opts 打开（见 switchSession 的 includeArchived）。首次
  // 加载时 currentSessionArchived 还没写回来，所以不能只靠它；读回来之后
  // 两者取或（见 wantArchivedHistory）。
  const archivedHistoryRequested = ref(false)
  function wantArchivedHistory(): boolean {
    return archivedHistoryRequested.value || currentSessionArchived.value
  }
  // Don't remember a read-only session as the project's "last opened": the
  // restore path (initSessionFromAPI) fetches WITHOUT include_archived, so an
  // archived id in localStorage would 404 on the next load, get dropped, and
  // take the user's real last session with it. `archivedHistoryRequested`
  // covers the window before the response lands (clearSessionIdentity has
  // already reset currentSessionArchived at that point).
  registerSkipRecentSessionSource(() => wantArchivedHistory() || currentSessionType.value === 'scheduled')
  /** The session on screen is read-only (archived, or a task execution's own). */
  function currentSessionReadOnlyNow(): boolean {
    return currentSessionArchived.value || currentSessionType.value === 'scheduled'
  }
  // ── Loaded-window state (authoritative pagination cursor) ──
  // The numeric DB id of the OLDEST message currently loaded in the messages
  // array. This is the single source of truth for "how far back have we
  // loaded" — it is explicitly maintained by the loading actions and does NOT
  // derive from the messages array. The array is a view; it can be cleared
  // (session switch), rebuilt (db_load), or mutated by stream events without
  // ever corrupting the pagination cursor.
  //
  // null means no DB history is loaded yet (the array is empty or holds only
  // transient pending/streaming bubbles). While null, loadMore must not fire —
  // an empty array has nothing to paginate from, and sending an empty
  // before_id would make the backend return the most-recent window (a full
  // copy of the history), producing the reported "every message doubled"
  // (AABBCC) bug.
  const oldestLoadedId = ref<number | null>(null)
  // ── Window helpers ──
  // Extract the oldest numeric DB id from a parsed messages snapshot.
  // Ignores transient string-id bubbles (pending/_remote/streaming placeholders)
  // and returns null when there is no DB-backed row.
  function oldestDbId(msgs: Array<{ id?: unknown }>): number | null {
    let oldest: number | null = null
    for (const m of msgs) {
      if (typeof m.id !== 'number') continue
      if (oldest === null || m.id < oldest) oldest = m.id
    }
    return oldest
  }
  // `total` counts chat_history rows only (queued messages are not in that
  // table), and the loaded window is rebuilt from those same rows — so the
  // comparison needs no queued adjustment any more.
  //
  // hasMore is gated on oldestLoadedId != null. While no DB history is loaded
  // (session switch just cleared the array, or a brand-new session still
  // holding only a streaming placeholder), hasMore is false — the top scroll
  // can never fire a loadMore against an empty window.
  const hasMore = computed(() => {
    if (noMoreHistory.value) return false
    if (oldestLoadedId.value === null) return false
    return messages.value.length < totalMessages.value
  })

  const agentHeaderTitle = computed(() => makeAgentTitle(currentAgentId.value))

  // Guard against concurrent loadHistory calls — only the last one wins.
  // Without this, stale responses (e.g. from a loadHistory triggered before
  // visibility change) can overwrite currentSessionId with a wrong value.
  let loadHistorySeq = 0

  // ── Change detection for polling ──
  // Tracks a lightweight fingerprint of the last loaded messages.
  // When polling-triggered reloads find no change, the UI is not refreshed,
  // preventing expandedTools collapse, scroll reset, and unnecessary re-renders.
  let lastMessageSnapshot = ''

  // The `running` flag from the most recent syncSessionState (i.e. the last
  // history response actually processed). runReload uses it as the authoritative
  // answer to "is a run still in flight?" — the session LIST snapshot it fetched
  // a moment earlier can lag or fail, and acting on that stale answer tears down
  // the subscription of a live stream.
  //
  // null means "no history response has been processed yet" — e.g. a loadHistory
  // that bailed (sequence guard, fetch error) before reaching syncSessionState.
  // Tearing a stream down on `null` would be acting on no information at all, so
  // the cleanup path requires an explicit `false`.
  let lastAuthoritativeRunning: boolean | null = null
  // Reactive mirror of the same authoritative `running` flag, for the message
  // list's scroll-restore decision (issue #870). Unlike `loading`, this is false
  // during ACP replayPending — replaying old events is not a live turn, so a
  // still session must keep its remembered reading position.
  const authoritativeRunning = ref(false)

  // Pending reload: when loadHistory is called while a load is already in-flight,
  // we record the requested parameters and execute one more load after the current
  // one completes. This prevents redundant concurrent fetches while ensuring the
  // final state is always fresh.
  let loadHistoryInProgress = false
  let pendingReload: { forceScrollBottom: boolean; showOverlay: boolean; skipIfUnchanged: boolean; immediate?: boolean } | null = null
  let loadHistoryDeferred: { promise: Promise<void> } | null = null

  // forceScrollBottom: true = always scroll to bottom (switch session, first load)
  //                   false = only scroll if already near bottom (re-open panel, polling)
  // showOverlay: true = show the switching overlay (session switch, first open)
  //            false = silent reload (stream done, polling)
  // skipIfUnchanged: true = when data matches last snapshot, skip UI refresh entirely
  //                (used by polling to avoid collapsing expandedTools / resetting scroll)
  // immediate: true = skip the loadHistoryInProgress queue and execute immediately.
  //             Used by switchSession which must not wait for a stale polling request
  //             to finish. When immediate=true, switching/inputDisabled are set and
  //             restored in loadHistory's finally block (same as switchSession did).
  async function loadHistory(forceScrollBottom = true, showOverlay = false, skipIfUnchanged = false, immediate = false) {
    // Track whether input should remain disabled after load (replayPending case).
    // Only relevant when immediate=true (switchSession path).
    let keepInputDisabled = false

    // immediate mode: skip the queue, execute directly. Used by switchSession
    // which must not wait for a stale polling loadHistory to finish.
    if (!immediate) {
      // If a load is already in-flight, record the requested params and return
      // a promise that resolves when all queued loads complete. This coalesces
      // rapid calls while ensuring callers can await + .finally() and that the
      // final state is always fresh.
      if (loadHistoryInProgress) {
        pendingReload = { forceScrollBottom, showOverlay, skipIfUnchanged, immediate }
        // Return the in-flight load's promise so callers can await/finally it.
        // The pendingReload will be executed after the in-flight load completes.
        return loadHistoryDeferred!.promise
      }
    }
    loadHistoryInProgress = true
    let resolveDeferred: () => void
    loadHistoryDeferred = { promise: new Promise<void>((r) => { resolveDeferred = r }) }

    const mySeq = ++loadHistorySeq
    // Claim the queue-snapshot generation BEFORE issuing the request. A queued
    // message whose enqueue POST resolves after this point may legitimately be
    // absent from the response (the read began before its commit), so the store
    // must keep its optimistic entry; one that resolved before this point is
    // committed, and its absence from the response is authoritative.
    const queueSnapshotGen = beginQueueSnapshot()
    if (showOverlay || immediate) switching.value = true
    // immediate mode (switchSession): lock input to prevent stale messages
    if (immediate) inputDisabled.value = true
    // Wrapped for the stall watchdog: fetch + parse + the render that follows
    // is the heaviest routine in the app, and a freeze that lands inside it
    // leaves this operation open in the report.
    beginHeavyOp('loadHistory', `session=${currentSessionId.value || '-'}`)
    try {
      // Warm worktree cache so annotateWorktreePaths has data when rendering messages
      warmWorktreeCache(store.state.projectRoot)
      // Use max of initialMessages and current loaded count to avoid truncating lazy-loaded messages
      const limit = Math.max(store.state.chatInitialMessages, messages.value.length)
      // CRITICAL: When currentSessionId is empty, use the cookie-aware recovery
      // endpoint WITHOUT session_id — but with the FULL limit so we get the session
      // identity AND messages in a single request (no double-fetch).
      // The backend falls back to GetLatestSessionID (ORDER BY updated_at DESC) which
      // returns the cookie-remembered session for this project.
      if (!currentSessionId.value) {
        // Recover session from backend — use full limit to get both identity and
        // messages in one request, avoiding the previous double-fetch pattern.
        // AbortController timeout is a safety net only; the backend itself has
        // ACP RPC timeouts (60s) so 60s gives ample room even for slow remote
        // connections. On abort, we catch and bail gracefully (no toast error).
        //
        // Prefer the last opened session for this project (per-project
        // localStorage). If that session no longer exists (404) or belongs to
        // another project (403), drop the stale entry and fall back to the
        // default recovery (GetLatestSessionID by updated_at).
        //
        // An armed cross-project target outranks both. This is the FIRST load
        // after `hotSwitchProject` rebuilt the subtree, and identity is still
        // empty by design (the panel must mount to show anything). Recovering
        // "this project's most recent session" here would render an unrelated
        // conversation for a frame before Phase 7 opens the one the user
        // clicked — the cross-project flicker. Consume-once: a later load must
        // not keep resurrecting that target.
        const armedSessionId = takePendingOpenSession()
        const storedSessionId = armedSessionId || getRecentSession()
        const recoverCtrl = new AbortController()
        const recoverTimer = setTimeout(() => recoverCtrl.abort(), 60000)
        // Load agents in parallel with recovery fetch
        const agentsPromise = agents.value.length === 0 ? loadAgents() : Promise.resolve()
        const doRecover = async (withStored: boolean): Promise<Response | null> => {
          const url = withStored && storedSessionId
            ? `/api/ai/chat?limit=${limit}&view=summary&session_id=${encodeURIComponent(storedSessionId)}`
            : `/api/ai/chat?limit=${limit}&view=summary`
          try {
            return await fetch(url, { signal: recoverCtrl.signal })
          } catch (e) {
            if (recoverCtrl.signal.aborted) {
              // Timeout — bail without error toast, let retry handle it
              return null
            }
            throw e
          }
        }
        let recoverResp = await doRecover(true)
        if (storedSessionId && recoverResp && !recoverResp.ok) {
          // Stored session is gone (404) or no longer in this project (403) —
          // remove it and retry with default logic. Only the REMEMBERED id is
          // dropped: an armed cross-project target never entered the store, so
          // clearing here would delete the project's still-valid memory.
          if (!armedSessionId) clearRecentSession()
          recoverResp = await doRecover(false)
        }
        clearTimeout(recoverTimer)
        await agentsPromise
        if (loadHistorySeq !== mySeq) { return }
        if (!recoverResp) {
          // Aborted / timeout — bail, let retry handle it
          return
        }
        if (recoverResp.ok) {
          const recoverData = await recoverResp.json()
          if (loadHistorySeq !== mySeq) { return }
          if (recoverData.sessionId) {
            // Recovery path sets currentSessionId BEFORE calling syncSessionState
            // so the helper can use it for usage cache and stream connection.
            currentSessionId.value = recoverData.sessionId
            const rawMsgs = (recoverData.messages || []) as Array<Record<string, unknown>>
            if (rawMsgs.length > 0) {
              const result = syncSessionState(recoverData, forceScrollBottom, skipIfUnchanged, immediate, queueSnapshotGen)
              keepInputDisabled = result.keepInputDisabled
              if (result.synced) {
                // Skip the second fetch — we already have the data
                return
              }
            }
            // Recovery returned sessionId but no messages — identity is set,
            // fall through to the main fetch to load messages.
          }
        } else {
          // Recovery request failed (e.g. 403 NoProjectSelected when
          // clawbench_project cookie is missing). Don't silently bail —
          // log the error so it's visible in devtools. If initSessionFromAPI
          // sets currentSessionId later, the normal path below will fetch messages.
          appLog.w(TAG, 'loadHistory recovery failed:', recoverResp.status, recoverResp.statusText)
        }
        // If recovery still yields no session, bail — createSession will handle it
        if (!currentSessionId.value) {
          return
        }
      }
      // Load agents in parallel with the main fetch when not in recovery path
      const agentsPromise = agents.value.length === 0 ? loadAgents() : Promise.resolve()
      const url = `/api/ai/chat?session_id=${encodeURIComponent(currentSessionId.value)}&limit=${limit}&view=summary${wantArchivedHistory() ? '&include_archived=1' : ''}`
      const fetchCtrl = new AbortController()
      const fetchTimer = setTimeout(() => fetchCtrl.abort(), 60000)
      let resp: Response
      try {
        // Fire agents and chat fetch in parallel
        const [, fetchResp] = await Promise.all([
          agentsPromise,
          fetch(url, { signal: fetchCtrl.signal }),
        ])
        resp = fetchResp
      } catch (e) {
        clearTimeout(fetchTimer)
        if (fetchCtrl.signal.aborted) {
          // Timeout — bail without error toast
          return
        }
        throw e
      }
      clearTimeout(fetchTimer)
      // If another loadHistory or switchSession started while we were fetching, discard our results
      if (loadHistorySeq !== mySeq) { return }
      if (!resp.ok) {
        const errData = await resp.json().catch(() => ({}))
        // Cross-project race: a loadHistory for a session that belongs to
        // another project (e.g. a stale request in flight while the project
        // cookie switched back) gets 403 AccessDenied. This is a normal
        // consequence of switching projects — clear the stale sessionId and
        // recover silently instead of showing an error toast.
        if (resp.status === 403 && errData.msgKey === 'AccessDenied' && currentSessionId.value) {
          appLog.w(TAG, 'loadHistory: session belongs to another project, clearing stale sessionId and recovering')
          currentSessionId.value = ''
          loadHistoryInProgress = false
          resolveDeferred!()
          loadHistoryDeferred = null
          const next = pendingReload || { forceScrollBottom, showOverlay, skipIfUnchanged, immediate }
          pendingReload = null
          setTimeout(() => loadHistory(next.forceScrollBottom, next.showOverlay, next.skipIfUnchanged, next.immediate), 0)
          return
        }
        // If the session was deleted (404 + SessionNotFound), clear stale
        // currentSessionId and recover by re-triggering loadHistory (which
        // will use the recovery path to auto-select the latest available
        // session or create a new one).
        if (resp.status === 404 && errData.msgKey === 'SessionNotFound' && currentSessionId.value) {
          appLog.w(TAG, 'loadHistory: session not found, clearing stale sessionId and recovering')
          // Remember WHICH session vanished before clearing the id — the
          // replacement chooser needs it to avoid re-selecting a row that a
          // stale list might still contain.
          const goneId = currentSessionId.value
          // A parked "open this message" request targets this session by id and
          // is only consumed when the current session matches. The session is
          // provably gone, so the request can never be satisfied — leaving it
          // would make a LATER open of the same id jump to a stale message and
          // report it as missing.
          discardPendingMessageNavigation(goneId)
          currentSessionId.value = ''
          // Resolve deferred and clean up in-flight state before re-invoking
          // so the finally block doesn't double-resolve or flicker switching.
          loadHistoryInProgress = false
          resolveDeferred!()
          loadHistoryDeferred = null
          const next = pendingReload || { forceScrollBottom, showOverlay, skipIfUnchanged, immediate }
          pendingReload = null
          // A manual refresh (handleManualRefresh → reopenCurrentSession) must
          // land on a REAL session, not on an empty panel. Clearing the id and
          // re-triggering loadHistory recovers "the latest session" only when
          // the project still has one; when it does not, the retry bails and
          // the user is left staring at nothing. Pick the replacement the same
          // way a local archive does — first remaining session, else a new one.
          setTimeout(() => {
            if (currentSessionId.value) {
              // The user opened another session while we were recovering —
              // reload THAT one and never drag them off it.
              loadHistory(next.forceScrollBottom, next.showOverlay, next.skipIfUnchanged, next.immediate)
              return
            }
            void leaveGoneSession(goneId)
          }, 0)
          return
        }
        // Attach the HTTP status so the catch below can tell this apart from a
        // transport failure by structure, not by message text — the server's
        // error body could itself contain "failed to fetch" (e.g. a proxy's
        // upstream error) and message sniffing would then swallow a real
        // server-side failure. Same convention as apiGet/apiPost.
        const httpErr = new Error(errData.error || gt('chat.session.requestFailed', { status: resp.status })) as Error & { status?: number }
        httpErr.status = resp.status
        throw httpErr
      }
      const data = await resp.json()
      // Re-check after JSON parse (another async boundary)
      if (loadHistorySeq !== mySeq) { return }

      // Delegate all state sync to the shared helper.
      // Main path does NOT set currentSessionId before calling — the helper
      // sets it from the response data (returnedId).
      const result = syncSessionState(data, forceScrollBottom, skipIfUnchanged, immediate, queueSnapshotGen)
      keepInputDisabled = result.keepInputDisabled
      if (!result.synced) return // skipIfUnchanged detected no change

      switching.value = false
      // Check if another loadHistory was requested while we were in-flight
      loadHistoryInProgress = false
      if (pendingReload) {
        const next = pendingReload
        pendingReload = null
        // Execute pending load — its completion will resolve the deferred
        setTimeout(() => loadHistory(next.forceScrollBottom, next.showOverlay, next.skipIfUnchanged, next.immediate || false), 0)
      } else {
        // No pending load — resolve the deferred so all awaiting callers proceed
        resolveDeferred!()
        loadHistoryDeferred = null
      }
    } catch (err: unknown) {
      appLog.e(TAG, 'Failed to load chat history:', err)
      // A transport-layer failure (the request never reached the server —
      // `TypeError: Failed to fetch` on a dropped connection) is NOT surfaced
      // as a toast. This is the normal state right after the app returns to
      // the foreground: onAppResume fires an authoritative reload immediately,
      // before the radio has reconnected, so the fetch rejects — and then the
      // WS reconnects on its own and re-syncs the session. A toast describing
      // that already-healed blip is noise, and connectivity is already
      // expressed by the global ConnectionOverlay and the header status dot.
      // HTTP-layer failures (server answered with non-2xx) still toast: the
      // request DID reach the server, so the failure is actionable.
      const _msg = err instanceof Error ? err.message : ''
      if (!isTransportError(err)) {
        toast.show(_msg ? gt('chat.session.loadHistoryFailedDetail', { error: _msg }) : gt('chat.session.loadHistoryFailed'), { type: 'warning' })
      }
      loadHistoryInProgress = false
      if (pendingReload) {
        const next = pendingReload
        pendingReload = null
        setTimeout(() => loadHistory(next.forceScrollBottom, next.showOverlay, next.skipIfUnchanged, next.immediate || false), 0)
      } else {
        resolveDeferred!()
        loadHistoryDeferred = null
      }
    } finally {
      endHeavyOp('loadHistory', `msgs=${messages.value.length}`)
      // Safety net: always reset in-flight state and resolve deferred on any
      // exit path (early returns via loadHistorySeq guard, etc.) so callers
      // aren't stuck awaiting and future loadHistory calls aren't blocked.
      loadHistoryInProgress = false
      switching.value = false
      // immediate mode (switchSession path): restore inputDisabled.
      // Same logic as switchSession's old finally block:
      // - If not keepInputDisabled, unlock input
      // - If keepInputDisabled (replayPending), leave input locked — replay_done
      //   WS event will re-enable it later
      // - If a newer switch started, it will set inputDisabled=true again immediately
      if (immediate && !keepInputDisabled) {
        inputDisabled.value = false
      }
      if (loadHistoryDeferred) {
        resolveDeferred!()
        loadHistoryDeferred = null
      }
    }
  }

  async function loadMoreMessages() {
    if (loadingMore.value || !hasMore.value || !currentSessionId.value) return
    loadingMore.value = true
    try {
      const pageSize = store.state.chatPageSize
      // Cursor-based pagination: the before_id is the oldest loaded DB row id,
      // tracked independently of the messages array (oldestLoadedId). The
      // cursor is never derived from the array, so a cleared/rebuilt array can
      // never yield an empty/string before_id — the exact cause of the
      // reported "every message doubled" (AABBCC) bug (empty before_id made
      // the backend return the most-recent window again).
      const beforeId = oldestLoadedId.value
      if (beforeId === null) {
        return
      }
      const resp = await fetch(`/api/ai/chat?session_id=${encodeURIComponent(currentSessionId.value)}&limit=${pageSize}&before_id=${beforeId}&view=summary${wantArchivedHistory() ? '&include_archived=1' : ''}`)
      if (!resp.ok) return
      const data = await resp.json()
      const olderMsgs = parseMessages(data.messages || [], onParseAssistantContent, data.running)
      if (olderMsgs.length > 0) {
        dispatch({ type: 'prepend_older', olderMsgs: olderMsgs as ChatMessage[] })
        // Advance the loaded-window cursor to the oldest newly-loaded row.
        // After a successful loadMore the window's bottom edge is the oldest
        // DB id among the prepended rows — again independent of the array.
        const newestOldest = oldestDbId(olderMsgs)
        if (newestOldest !== null) {
          oldestLoadedId.value = newestOldest
        }
        totalMessages.value = data.total || totalMessages.value
        onExtractScheduledTasks(olderMsgs)
        onRenderUpdate(true)
      } else {
        // No older messages returned — the server has confirmed we reached the
        // beginning of history. Record it so hasMore flips to false and future
        // scrolls to the top stop firing empty loadMore requests (previously
        // hasMore stayed true and every top scroll re-triggered the fetch).
        noMoreHistory.value = true
        if (typeof data.total === 'number' && data.total >= 0) {
          totalMessages.value = data.total
        }
      }
    } catch (err: unknown) {
      appLog.e(TAG, 'Failed to load more messages:', err)
    } finally {
      loadingMore.value = false
    }
  }

  /**
   * Explicitly mark a session as read via POST /api/ai/chat/read.
   * Loading history (GET /api/ai/chat) does NOT mark read anymore — that
   * happens only when the user actively opens the session (switchSession),
   * so automatic reloads never clear an unread badge the user hasn't seen.
   *
   * Delegates to the shared leaf helper because the cross-project jump in
   * App.vue marks read WITHOUT going through switchSession (it lands on an
   * already-loaded session), and the two must send the identical request.
   */
  async function markSessionRead(sessionId: string, projectPath?: string): Promise<void> {
    await markSessionReadRequest(sessionId, projectPath)
  }

  // Returning to the foreground: re-sync the current session.
  //
  // This listens on onAppResume, NOT on a foreground STATE transition (the
  // composable deliberately has no transition listener). A transition signal is
  // exactly what is missing when the WebView froze while paused: the background
  // notification never reached JS, so the state is still `true` on return and no
  // transition ever fires. That made the whole re-sync silently skip on Android
  // — the reported "resume doesn't really refresh, only switching away and back
  // works" symptom. onAppResume fires unconditionally from the native onResume
  // hook.
  //
  // Two different jobs, split by HOST (not by which resume signal fired):
  //
  // 1. Mark-read + session-list refresh — needed EVERYWHERE. A reply that landed
  //    while the app was hidden must not leave its unread badge lit forever.
  //
  // 2. The destructive reopen (reopenCurrentSession: clear the message array,
  //    refetch the whole window, restore the reading position) — ALWAYS on
  //    Android. There the OS freezes the WebView while paused: events raised in
  //    the background are lost and the WS is dropped, so nothing else repairs
  //    the list, and only a full rebuild also clears frontend-only state the DB
  //    does not know about (e.g. a stale thinking block).
  //
  //    A browser tab is NOT frozen — its WS stays
  //    connected (useGlobalEvents deliberately keeps it alive so background
  //    notifications still arrive), so nothing looks broken on return. But
  //    nothing kept the DOM current while it was hidden either: a reply that
  //    completed meanwhile is only in the DB until some later fetch happens to
  //    land. So a browser tab rebuilds after a real hide/show too, EXCEPT while
  //    a turn is running (its live bubble is already current) and on a resume
  //    with nothing hidden behind it (a notification click on an open window),
  //    where the DOM is complete and a rebuild would only cost the reader's
  //    place (issue #580). The rebuild saves and restores that place.
  //
  //    The Electron window is NOT rebuilt: its WS also stays connected and the
  //    process is never paused, so a window switch loses nothing — rebuilding
  //    on every alt-tab is pure flash. It takes the light branch below.
  //
  // The host test must live HERE rather than being a source flag on the resume
  // signal: Android emits BOTH the native resume hook and a visibilitychange
  // for one physical resume, and the 1s dedupe in useAppForeground collapses
  // them — whichever arrives first wins, so a "native" flag would be dropped
  // at random and the Android rebuild would silently stop running.
  //
  // "Did the page actually go away since the last resume?" is answered by
  // useAppForeground, which owns the visibility signal: it reports `afterHide`
  // on the resume itself, so a hide/show pair inside its 1s dedupe still reaches
  // us on the next resume that fires. Tracking it here would mean a second
  // listener on the same signal, disagreeing with the first whenever the dedupe
  // swallowed a round trip.
  const removeForegroundReadListener = onAppResume(({ afterHide, light }) => {
    const sid = currentSessionId.value
    if (!sid) return
    if (light) {
      // 从浏览器页面回来：网页没被冻结、事件没丢，不重建会话（重建是最重的
      // 那一步，正是「切回来不跟手」的来源）。只刷一下未读与运行态。
      void markVisibleSessionRead(sid, { onMarked: () => { void loadSessionsOnce() } })
      void loadSessionsOnce().catch(() => {})
      return
    }
    if (isAppMode.value && !isDesktopApp.value) {
      // switchSession (inside reopenCurrentSession) already awaits
      // markSessionRead before loadSessionsOnce, so the badge clears in the
      // right order — doing it here as well would only duplicate the POST.
      //
      // switchSession's own read is NOT visibility-gated on purpose: the user
      // explicitly asked to reopen THIS session (refresh button / Android
      // resume rebuild), so it is an explicit open, not an inference from
      // "something became visible". The gate governs inferred reads only.
      reopenCurrentSession().catch(() => {})
      return
    }
    // Snapshot taken before anything the rebuild/refresh awaits touches the
    // set: a turn known to be running on either side that work is still running.
    const wasRunning = runningSessions.value.has(sid)
    void (async () => {
      // A real background round trip (issue #805): the tab kept its WS alive,
      // so nothing looks broken on return — but nothing kept the DOM current
      // either, and the gap must be filled by a fetch. The in-place reload
      // below cannot be relied on to do it promptly: it is QUEUED behind any
      // in-flight load (pendingReload) and runs with skipIfUnchanged, so the
      // reloads both read at resume time can agree on a snapshot that is still
      // missing the same messages, and the reader watches the tail fill in one
      // reconnect/refresh at a time ("每次都要加载一会儿"). The reopen the
      // refresh button and the Android path already run rebuilds the whole
      // window from the DB in one go.
      //
      // Collapses inside reopenCurrentSession: a reconnect landing mid-fetch
      // runs switchSession(immediate) → ++loadHistorySeq, and this rebuild's
      // own reload is dropped as stale (a replay is repeated on resubscribe).
      //
      // No rebuild on a resume where nothing was ever hidden (a notification
      // click on an open window): the DOM is already complete and a rebuild
      // would only throw away the reader's position (issue #580).
      //
      // 桌面壳（Electron）不重建：窗口只是最小化或被别的窗口盖住，进程没停，
      // WS 一直连着（useGlobalEvents 特意在后台保活），事件一条没丢，DOM 本来就是
      // 最新的。切个窗口就整窗重拉是纯白刷（还会闪一下）。落到下面的轻量分支：
      // 标记已读、刷会话列表、必要时重订流。
      //
      // The rebuild is measured by what is left to HEAL, not by the reason for
      // returning: a turn in flight is already being written into the live
      // bubble, so a returning reader keeps their place; a finished session
      // shows the newest reply once, rebuilt, instead of filling in later.
      if (afterHide && !wasRunning && !isDesktopApp.value) {
        // The reading position is saved by reopenCurrentSession itself (it also
        // arms the restore), so the rebuild returns the reader to where they
        // were instead of parking them at the top or the bottom (#580, #805).
        await reopenCurrentSession().catch(() => {})
        // The set this branch decided on may be stale (a turn that ended while
        // hidden leaves its entry behind when the terminal event is dropped), so
        // refresh it from the list — otherwise a finished conversation keeps a
        // stop button until something else happens to refresh. The running
        // branch below cannot run on this path, so repair the subscription of a
        // turn that turns out to still be running here; re-subscribing is
        // harmless (the server re-emits the stream state).
        await loadSessionsOnce().catch(() => {})
        if (currentSessionId.value === sid && runningSessions.value.has(sid)) {
          onResubscribeStream?.(sid)
        }
        return
      }
      // `wasRunning` (snapshotted above) covers the same hazard the old
      // in-place snapshot did: `reconcileRunningSessions` replaces the whole set from
      // the API response, so a failed/empty response would erase a turn that is
      // genuinely still running and its subscription would never be repaired.
      //
      // Same gate as every other inferred read: foreground + chat panel on
      // screen. A desktop resume that lands on the file manager must leave the
      // badge alone — it is still telling the truth.
      await markVisibleSessionRead(sid, {
        onMarked: () => { loadSessionsOnce() },
      })
      // A gated-out read still needs the list refreshed (running state, badges
      // of OTHER sessions), so this is unconditional — unlike the read above.
      await loadSessionsOnce().catch(() => {})
      // Repair a subscription the server may have dropped at any point (a
      // no_subscribers drop while the tab was open, not hidden — the hidden
      // case above takes the rebuild). Without this there is no other repair
      // path on desktop: the WS stays connected (useGlobalEvents keeps it alive
      // so background notifications arrive), so no `clawbench-reconnect` fires,
      // and a live turn's events would go nowhere until the user switched away
      // and back. Re-subscribing is destructive to nothing — it does not clear
      // the array or move the viewport.
      if (currentSessionId.value === sid && (wasRunning || runningSessions.value.has(sid))) {
        onResubscribeStream?.(sid)
      }
    })()
  })

  async function switchSession(sessionId: string, projectPath?: string, opts?: { includeArchived?: boolean }) {
    jankMark('switchSession', sessionId)
    // Switching to the session that is ALREADY open (a notification click on
    // the finished session, the Android foreground return, the refresh button)
    // is still a full teardown + rebuild below: onDisconnectStream() sends a
    // REAL unsubscribe, while watch(currentSessionId) never fires for a value
    // that did not change — so without an explicit re-subscribe the server
    // keeps zero subscribers for this session and drops every event
    // (user_message / stream_start / done) with reason=no_subscribers. The
    // card-answer flow hit exactly that: the answer message never rendered
    // until the user switched away and back. Remember the fact here, before
    // clearSessionIdentity writes the same id back.
    const reopeningSameSession = sessionId === currentSessionId.value
    // 「读归档会话」的标记：只读壳打开归档会话时由调用方传 includeArchived，
    // 首次加载历史就用它拼 include_archived=1（此时 currentSessionArchived 还没
    // 从响应写回来）。
    //
    // opts 缺省（重开当前会话：安卓回前台、浏览器隐藏后返回、刷新按钮）时
    // 保留当前会话的归档态：clearSessionIdentity 会立刻把 currentSessionArchived
    // 清成 false，若此时一并把标记也清掉，接下来的 GET 就不带 include_archived，
    // 后端按严格规则 404，loadHistory 的 404 分支会把用户从归档会话甩到别的会话。
    if (opts !== undefined) {
      archivedHistoryRequested.value = !!opts.includeArchived
    } else if (sessionId === currentSessionId.value) {
      // 重开当前会话：保留它的归档态（见上）。
      archivedHistoryRequested.value = archivedHistoryRequested.value || currentSessionArchived.value
    } else {
      // 切到别的会话（不带 opts）：按普通会话处理，不沿用上一次的归档标记。
      archivedHistoryRequested.value = false
    }
    // Bump loadHistorySeq so any in-flight loadHistory results are discarded
    // (switchSession takes priority over stale loadHistory responses).
    // loadHistory's own mySeq check handles the actual guard.
    ++loadHistorySeq

    // Disconnect stream and invalidate snapshot before switching identity.
    onDisconnectStream()
    lastMessageSnapshot = ''  // Invalidate snapshot — new session may have different data
    expandedTools.value = {}
    // Start the new session's message list fresh. In-flight (queued/streaming)
    // messages belong to the PREVIOUS session and must not be carried over by
    // syncSessionState's in-flight merge into the new session.
    dispatch({ type: 'clear' })
    // New session — history existence must be re-evaluated on load.
    noMoreHistory.value = false
    // The loaded-window cursor is part of session identity: clearing the
    // message array must also clear "how far back we loaded". While null,
    // hasMore is false and loadMore cannot fire against the empty window.
    oldestLoadedId.value = null
    Object.keys(blockTasks).forEach(k => delete blockTasks[k])
    // Reset the previous agent's model list to the ACP-reported view: an ACP
    // agent's discovered list is a guess the backend withholds until the agent
    // reports its own models. Must run BEFORE clearing currentAgentId so the
    // old agent can be found.
    const prevAgentId = _currentAgentId.value
    if (prevAgentId) restoreACPModelView(prevAgentId)
    // Clear all identity refs and set currentSessionId to the target — avoids
    // flashing stale info during the async fetch. Will be repopulated from
    // the REST response. This also clears ACP state (mode/commands/thinking).
    clearSessionIdentity(sessionId)
    // Clear plan progress from previous session — will be repopulated by SSE plan_update
    clearPlanState()
    // Clear the Agent Team roster from the previous session (repopulated by SSE team_update)
    clearTeamState()

    // Delegate to loadHistory which handles:
    // - Fetch + parseMessages + queue restore (single path, no duplication)
    // - Switching overlay / inputDisabled control
    // - Placeholder restoration for running sessions (rebuildFromDb)
    // immediate=true skips the loadHistoryInProgress queue and
    // handles switching/inputDisabled in its finally block.
    // A still session resumes the reader's position; a running one still lands
    // at the bottom (its output is the point). runningSessions is the same
    // source the chat panel uses for the stop button, so the two never
    // disagree.
    const stillHasMemory = shouldRestoreChatScroll(
      hasChatScrollPosition(sessionId),
      runningSessions.value.has(sessionId),
    )
    await loadHistory(!stillHasMemory, true, false, true)

    // A same-id switch tore the subscription down and watch(currentSessionId)
    // did not re-subscribe (the id never changed), so re-establish it here.
    // resubscribe() re-sends subscribe unconditionally: the server re-runs
    // OnSubscribe, re-emits a running turn's stream state, and from then on
    // delivers live events again. Guarded on the id still matching: if the
    // user switched away during the load, that switch owns its subscription
    // and re-subscribing here would flip it back onto this session.
    if (reopeningSameSession && currentSessionId.value === sessionId) {
      onResubscribeStream?.(sessionId)
    }

    // Mark the session as read. Loading history (loadHistory → GET /api/ai/chat)
    // no longer marks a session read on the backend — only an explicit user
    // action of opening the session should clear its unread badge. Automatic
    // reloads (WS reconnect refresh, completion-event refresh) hit loadHistory
    // too, so marking read must happen HERE, at the user-intent switch point,
    // and not inside loadHistory itself.
    //
    // NOT routed through sessionReadGate's visibility check: the user explicitly
    // asked to open THIS session (clicked a row, a notification, a search hit),
    // which is a stronger signal than "the panel happens to be visible". The
    // gate exists to stop INFERRED reads — a completion arriving, a resume
    // landing, a list refresh — from clearing a badge nobody looked at.
    //
    // projectPath must be forwarded for cross-project opens. The backend
    // verifies session ownership against it; omitting it falls back to the
    // cookie project, which rejects (403) a session belonging to another
    // project — the unread badge then never clears. This is the same reason
    // the completion-event path below passes data.project_path.
    // Await before loadSessionsOnce so the session list reflects the cleared
    // unread state (chatUnread) — the backend's UpdateLastRead must complete
    // first or loadSessionsOnce reads a stale unread badge.
    //
    // A READ-ONLY session skips the read call: an archived session is refused
    // by MarkChatRead (its ownership check filters archived=0), and a task
    // execution's session is not in the list at all so there is no badge to
    // clear.
    if (!currentSessionReadOnlyNow()) {
      await markSessionRead(sessionId, projectPath).catch(() => {})
    }

    // Recalculate global chatUnread after switching — the backend has already
    // marked this session as read (UpdateLastRead), so the session list will
    // reflect the correct unread state. Without this, chatUnread stays true
    // when the user is already on the chat tab (switchTab early-returns).
    // Fire-and-forget: don't block the switching overlay on this secondary call.
    loadSessionsOnce()
  }

  /**
   * Re-open the CURRENT session: clear it, then rebuild it authoritatively —
   * the same path as switching to it, minus the id change.
   *
   * This is what the Action Bar refresh button and the Android foreground return
   * both run. It deliberately reuses switchSession rather than reloading in
   * place, because the in-place reload merges the DB rows into the existing
   * array (rebuildFromDb) and PRESERVES the live streaming placeholder object.
   * Frontend-only state the DB does not know about therefore survived a
   * refresh — most visibly a stale "stuck" thinking block, which only ever
   * disappeared after switching away and back (switchSession is the one path
   * that starts with dispatch({type:'clear'})). Composing switchSession makes
   * "identical to a session switch" true by construction instead of by
   * convention, and it is why this also marks the session read and refreshes
   * the session list.
   *
   * A same-id switch tears the subscription down (onDisconnectStream) without
   * retriggering watch(currentSessionId), so switchSession itself re-subscribes
   * after the reload. The backend does not dedupe subscribe
   * (events.go handleSubscribe re-runs OnSubscribe unconditionally), so a repeat
   * subscribe re-emits the running stream's state (stream_start) exactly like
   * switching away and back.
   */
  async function reopenCurrentSession() {
    const sid = currentSessionId.value
    if (!sid) return
    // The rebuild keeps the session id, so the list's own save (which runs only
    // on a session change) would miss it — hand it the reading position while
    // the old list is still mounted. It also arms the restore, so the refetched
    // history returns the reader to where they were instead of the top.
    onBeforeRebuild?.()
    // switchSession sees the same id and re-subscribes the stream itself (the
    // teardown inside it unsubscribes and the id watcher does not fire) — the
    // stale-session guard lives there too, so nothing to re-do here.
    await switchSession(sid)
  }

  /**
   * Create a new session, coalescing concurrent calls that ask for the same
   * agent. See `_createInFlight` for why: "the project is empty, create one" is
   * decided independently by the archive/destroy handlers, App.vue's
   * `session_removed` handler and the 404 recovery path, and two of them firing
   * together must not insert two rows.
   */
  async function createSession(agentId: string) {
    const key = agentId || ''
    if (_createInFlight && _createInFlight.agentId === key) {
      return _createInFlight.promise
    }
    const promise = createSessionOnce(agentId)
    _createInFlight = { agentId: key, promise }
    try {
      await promise
    } finally {
      if (_createInFlight?.promise === promise) _createInFlight = null
    }
  }

  async function createSessionOnce(agentId: string) {
    // Pre-check session limit before clearing identity or making any request.
    // This avoids wiping currentSessionId (which disables the delete button)
    // when we already know creation will fail.
    const maxCount = store.state.sessionMaxCount
    if (maxCount > 0 && store.state.sessionCount >= maxCount) {
      toast.show(gt('chat.session.sessionLimitReached'), { type: 'warning' })
      return
    }
    // Immediately clear identity and show switching overlay so the user
    // doesn't see stale info from the previous session during the network
    // round-trip to create the new session.
    switching.value = true
    inputDisabled.value = true
    // Save currentSessionId before clearing — if the POST fails (e.g. TOCTOU
    // race where another client created a session between pre-check and POST),
    // we need to restore it to avoid disabling the delete button.
    const prevSessionId = currentSessionId.value
    // Mirror switchSession's synchronous pre-flight cleanup so the async POST
    // gap doesn't leak stale state (stream events, snapshots, blocks).
    onDisconnectStream()
    lastMessageSnapshot = ''
    expandedTools.value = {}
    Object.keys(blockTasks).forEach(k => delete blockTasks[k])
    clearSessionIdentity()
    // Bump loadHistorySeq to invalidate any in-flight loadHistory (e.g.
    // polling) so its recovery path cannot re-populate stale messages while
    // currentSessionId is empty. This mirrors switchSession's ++loadHistorySeq.
    ++loadHistorySeq
    // Clear messages immediately so the recovery path in any concurrent
    // loadHistory (e.g. from the active watcher) cannot re-populate stale
    // messages from the previous session via the cookie-based fallback.
    // switchSession also clears messages, but it runs after the async POST —
    // the gap between clearSessionIdentity('') and switchSession is the
    // window where the recovery path can load old messages.
    dispatch({ type: 'clear' })
    // The loaded-window cursor belongs to the cleared session; reset it so
    // hasMore/loadMore can't act on the stale window during the async gap.
    noMoreHistory.value = false
    oldestLoadedId.value = null
    try {
      const body = agentId ? { agentId } : {}
      const resp = await fetch('/api/ai/sessions', {
        method: 'POST',
        headers: { 'Content-Type': 'application/json' },
        body: JSON.stringify(body),
      })
      const data = await resp.json()
      if (!resp.ok || !data.ok) {
        throw new Error(data.error || gt('chat.session.createFailed', { status: resp.status }))
      }
      // Delegate full state transition to switchSession which properly:
      // - Increments loadHistorySeq to invalidate in-flight loadHistory calls
      // - Stops all polling (msg count + HTTP)
      // - Disconnects the SSE stream
      // - Loads history from the backend
      // - Starts appropriate polling for the new session
      // - Calls loadSessionsOnce() to update global state
      await switchSession(data.sessionId)
      // Restore ACP state (mode, thinking effort, commands) from the agent
      // cache so mode/thinking chips appear immediately on new sessions.
      // switchSession clears identity state and the REST response for a
      // brand-new session may have no ACP state yet.
      // This runs after switchSession's finally block, so the UI is already
      // interactive — a failure here is non-critical (SSE will populate later).
      const effectiveAgentId = currentAgentId.value || data.agentId || agentId
      if (effectiveAgentId && supportsACP(effectiveAgentId)) {
        try {
          await populateACPStateFromCache(effectiveAgentId)
        } catch {
          // Non-critical: mode/thinking chips will populate from the first SSE event
          appLog.w(TAG, 'populateACPStateFromCache failed for new session, will rely on SSE')
        }
      }
      // Auto-approve is now server-authoritative: the backend initializes the
      // session's auto_approve flag from the agent's configured default at
      // creation time, and switchSession's loadHistory above already synced it.
      // No client-side override is applied here — that would make the UI claim
      // ON even if the persisted flag is off (e.g. the guarded UPDATE failed).
      // Update session count from creation response and show toast
      if (typeof data.sessionCount === 'number') store.state.sessionCount = data.sessionCount
      toast.show(gt('chat.session.created', { count: data.sessionCount ?? '', max: maxCount }), { icon: 'create', type: 'success', duration: 1500 })
    } catch (err: unknown) {
      appLog.e(TAG, 'Failed to create session:', err)
      const _msg = err instanceof Error ? err.message : ''
      // An agent that has never been signed in answers with its own English
      // prose ("Authentication required: Run `mcode login` and try again.").
      // Showing that verbatim says WHAT broke but not what to DO, and the action
      // is always the same: sign that agent in. Every other failure keeps its
      // original text, where the prose IS the useful part.
      if (looksLikeAgentAuthError(_msg)) {
        // Name the agent when one is known, so the user knows WHICH CLI to sign
        // in. A bare "not signed in" with several installed agents leaves them
        // guessing.
        const who = agentId || currentAgentId.value
        toast.show(
          who
            ? gt('chat.session.createSessionNeedsLogin', { agent: getAgentName(who) })
            : gt('chat.session.createSessionNeedsLoginGeneric'),
          { type: 'warning', duration: 6000 },
        )
      } else {
        toast.show(_msg ? gt('chat.session.createSessionFailedDetail', { error: _msg }) : gt('chat.session.createSessionFailed'), { type: 'warning' })
      }
      // Reset switching/input state on failure — switchSession won't run so
      // its finally block won't fire. On success, switchSession's finally
      // handles the reset.
      switching.value = false
      inputDisabled.value = false
      // Restore sessionId to prevent delete button from being stuck disabled
      // after a rare TOCTOU race (pre-check passed but backend still 409'd).
      if (prevSessionId && !currentSessionId.value) {
        currentSessionId.value = prevSessionId
      }
      // Reload messages for the restored session — messages were cleared
      // above before the async POST, so we need to re-fetch them.
      // showOverlay=false: switching overlay was already reset above.
      if (currentSessionId.value) {
        loadHistory(false, false, false).catch((e) => {
          appLog.w(TAG, 'Failed to reload messages after createSession error:', e)
        })
      }
    }
  }

  /**
   * Leave a session that no longer exists, by switching to whichever session
   * the project has now.
   *
   * The REPLACEMENT IS NEVER CHOSEN HERE. The server guarantees a project always
   * keeps at least one session — removing the last one makes it create the
   * successor (see backfillSessionAfterRemoval) — so every client does the same
   * single thing: take the project's current session.
   *
   * That is deliberate. When this file, App.vue's session_removed handler and
   * the 404 path each decided "nothing is left, create one", removing a
   * project's only session ran that decision three times and produced two new
   * sessions with the toast still saying one was removed.
   *
   * `replacementId` is what the caller already knows (the DELETE response or
   * the broadcast named it); it is used directly if it still exists, which
   * avoids racing a list that may not be refreshed yet.
   */
  async function leaveGoneSession(goneId: string, replacementId?: string) {
    try {
      // The await below is an async gap: the user may have opened a session of
      // their own by now, which takes precedence over anything picked here.
      if (currentSessionId.value && currentSessionId.value !== goneId) return

      const preferred = replacementId && replacementId !== goneId ? replacementId : ''
      if (preferred) {
        await switchSession(preferred)
        return
      }

      const resp = await fetch('/api/ai/sessions')
      const data = await resp.json()
      if (currentSessionId.value && currentSessionId.value !== goneId) return
      const sessions: Array<{ id: string }> = Array.isArray(data?.sessions) ? data.sessions : []
      // A stale/partial response could still list the session the server just
      // removed; switching back into it would land on a panel whose every
      // request 404s.
      const next = sessions.find(s => s?.id && s.id !== goneId)
      if (next) {
        await switchSession(next.id)
        return
      }
      // No session is listed and none was named. This is the one case the server
      // is supposed to have prevented, so take the ordinary "new session" path
      // rather than leaving the panel empty.
      appLog.w(TAG, `no session left after ${goneId} disappeared; creating one`)
      await createSession('')
    } catch (e) {
      appLog.w(TAG, 'recover after session disappeared failed:', e)
    }
  }

  async function archiveSession(sessionId: string, backend: string) {
    // Prevent concurrent deletes for the same session
    if (pendingSessionOps.value.has(sessionId)) return
    pendingSessionOps.value.add(sessionId)
    try {
      const resp = await fetch(`/api/ai/session/archive?session_id=${encodeURIComponent(sessionId)}&backend=${encodeURIComponent(backend || '')}`, {
        method: 'DELETE',
      })
      const data = await resp.json()
      if (data.ok) {
        // Evict usage cache for the deleted session
        clearUsageStateById(sessionId)
        if (sessionId === currentSessionId.value) {
          // The server names the session that takes over when this removal left
          // the project empty; it never leaves a project without one.
          await leaveGoneSession(sessionId, data.replacementSessionId)
        } else {
          // Deleted a non-current session — refresh global state (chatUnread, runningSessions)
          await loadSessionsOnce()
        }
        const maxCount = store.state.sessionMaxCount
        if (typeof data.sessionCount === 'number') store.state.sessionCount = data.sessionCount
        if (data.destroyed) {
          toast.show(gt('chat.session.destroyed'), { icon: 'delete', type: 'success', duration: 2000 })
        } else {
          toast.show(gt('chat.session.archived', { count: data.sessionCount ?? '', max: maxCount }), { icon: 'archive', type: 'success', duration: 2000 })
        }
      } else {
        toast.show(gt('chat.session.archiveFailed'), { type: 'warning' })
      }
    } catch (err: unknown) {
      appLog.e(TAG, 'Failed to archive session:', err)
      toast.show(gt('chat.session.archiveFailed'), { type: 'warning' })
    } finally {
      pendingSessionOps.value.delete(sessionId)
    }
  }

  // Delete a session. The server soft-deletes it (hidden from lists and search,
  // not recoverable) and purges the rows after the retention period.
  async function destroySession(sessionId: string) {
    if (pendingSessionOps.value.has(sessionId)) return
    pendingSessionOps.value.add(sessionId)
    try {
      const url = `/api/ai/session/destroy?session_id=${encodeURIComponent(sessionId)}`
      let resp = await fetch(url, { method: 'DELETE' })
      let data = await resp.json()
      // The conversation may be the execution target of scheduled tasks. The
      // server refuses the first attempt and names them; deleting is still the
      // user's call, but they must know the tasks will fall back to "a new
      // session per run".
      if (resp.status === 409 && data.code === 'SessionUsedByTasks') {
        const names = Array.isArray(data.taskNames) ? data.taskNames.join(', ') : ''
        const confirmed = await dialog.confirm(
          gt('chat.session.destroyUsedByTasks', { names }),
          { dangerous: true, confirmText: gt('chat.session.destroyConfirm') },
        )
        if (!confirmed) return
        resp = await fetch(`${url}&force=1`, { method: 'DELETE' })
        data = await resp.json()
      }
      if (data.ok) {
        clearUsageStateById(sessionId)
        if (sessionId === currentSessionId.value) {
          await leaveGoneSession(sessionId, data.replacementSessionId)
        } else {
          await loadSessionsOnce()
        }
        if (typeof data.sessionCount === 'number') store.state.sessionCount = data.sessionCount
        toast.show(gt('chat.session.destroyed'), { icon: 'delete', type: 'success', duration: 2000 })
      } else {
        toast.show(gt('chat.session.destroyFailed'), { type: 'warning' })
      }
    } catch (err: unknown) {
      appLog.e(TAG, 'Failed to destroy session:', err)
      toast.show(gt('chat.session.destroyFailed'), { type: 'warning' })
    } finally {
      pendingSessionOps.value.delete(sessionId)
    }
  }

  // Debounce timers for loadSessionsOnce after session events.
  // Separate timers for permission and completion events to prevent them from
  // cancelling each other (permission needs faster 300ms, completion needs 500ms).
  let permissionDebounce: ReturnType<typeof setTimeout> | null = null
  let completionDebounce: ReturnType<typeof setTimeout> | null = null

  // Called from WS session_update event
  function onSessionEvent(data: { session_id?: string; status?: string; has_new_messages?: boolean; project_path?: string } | undefined) {
    if (!data) return
    const sid = data.session_id

    if (data.status === 'running') {
      if (sid) { runningSessions.value.add(sid); runningSessionsVersion.value++ }
      // Recovery: if the current session started running but loading is false,
      // it means we missed the transition (e.g. WS reconnect delivered a stale
      // "completed" before the fresh "running", or drain loop continued). Re-enter
      // streaming state so the UI shows the correct "executing" indicator.
      if (sid === currentSessionId.value && !loading.value) {
        appLog.w(TAG, `session_update running received but loading is false — recovering streaming state`)
        loading.value = true
        // Defensive: create the streaming placeholder now in case the backend's
        // stream_start event is delayed/lost. Normally stream_start follows the
        // running event and would create it; this covers the gap.
        onEnsureStreamingPlaceholder?.()
      }
    } else if (data.status === 'card_pending' || data.status === 'card_resolved') {
      // A card started or stopped waiting for this session: reload the session
      // list (its pending shield) and, when it is the session on screen, the
      // pending card snapshot the dialog overlay renders.
      if (permissionDebounce) clearTimeout(permissionDebounce)
      permissionDebounce = setTimeout(() => {
        permissionDebounce = null
        loadSessionsOnce()
      }, 300)
      if (sid && sid === currentSessionId.value) void refreshPendingCards(sid)
    } else if (data.status === 'read') {
      // The session was marked read from another client. This is a pure unread
      // count refresh — it must NOT remove the session from runningSessions
      // (a running session can be read from elsewhere while still streaming).
      loadSessionsOnce()
    } else {
      if (sid) { runningSessions.value.delete(sid); runningSessionsVersion.value++ }
      // Auto-cruise is one-shot: the backend turns the switch back OFF when the
      // run ends (service.DisarmCruiseOnRunEnd). A single chat picks that up
      // through the loadHistory below (cruise rides GET /api/ai/chat), but a
      // GROUP's cruise chip reads the member roster (useGroupMembers), which is
      // only fetched on session switch — so without this refresh the chip would
      // stay lit until the user switched away and back.
      if (sid && sid === currentSessionId.value && currentSessionType.value === 'group') {
        refreshGroupRosterIfRegistered(sid)
      }
      // A rewind truncated this session's history in place — either from this
      // client (which already cleared the plan in rewindSession) or from
      // another one. Plan progress is not persisted: it lived only on the ACP
      // connection the rewind destroyed, so whatever is cached describes a
      // conversation that no longer exists. Clear it here so a client that did
      // NOT issue the rewind drops the stale plan too. Guarded on the current
      // session because planEntries is a single module-level singleton: an
      // event for another session must not wipe the plan being displayed.
      // No replay guard: a replayed rewound means this client was disconnected
      // when the truncation happened, so its plan is stale in exactly the same
      // way, and buffered events replay in order (any plan_update that follows
      // re-populates the panel afterwards).
      if (data.status === 'rewound' && sid) {
        // Rewind deletes the settlements of the cards at/after the anchor
        // server-side, so the live "settled" overlay must go too — otherwise a
        // surviving card block still reads as answered and cannot be clicked
        // again until the page is reloaded. Scoped to the rewound session, so
        // it is safe to run even when another session is on screen.
        if (sid) clearSessionCardLiveStates(sid)
      }
      if (data.status === 'rewound' && sid === currentSessionId.value) {
        clearPlanState()
        clearTeamState()
        // Rewind discards the queue server-side too (a queued message is work
        // that has not run yet), so drop the local queue panel entries as well.
        // Without this, a client that did NOT issue the rewind keeps showing
        // entries whose rows are gone — and since the next loadHistory rebuilds
        // the store from the authoritative snapshot, this is only about the
        // window before that refresh.
        if (sid) clearQueue(sid)
      }
      // Safety net: if the session completed/cancelled but loading is still true,
      // it means the chat_stream 'done'/'cancelled' event was missed or its
      // handler failed (e.g., sessionChanged() guard returned early, or the WS
      // disconnected right as 'done' was sent). Without this, loading.value stays
      // true forever — the input bar shows the stop button and the loading
      // indicator never clears, until the user manually switches sessions.
      // This is the root cause of the "stuck in progress" bug.
      if (sid === currentSessionId.value && loading.value && (data.status === 'completed' || data.status === 'cancelled')) {
        appLog.w(TAG, `session_update ${data.status} received but loading still true — cleaning up stuck loading state`)
        // This is the other path that clears the stop-button spinner, so it
        // must also close out a pending cancel measurement (whichever of the
        // two paths arrives first reports it; the second is a no-op).
        reportCancelRoundTrip(`session_update:${data.status}`)
        // Stamp the badge BEFORE cleanup. This session_update is the
        // authoritative "the run was cancelled" signal, and it is the ONLY one
        // this client is guaranteed to receive: the stream-level `cancelled`
        // event goes only to session subscribers, and the client unsubscribes
        // while cancelling, so the hub drops it (reason=no_subscribers). The DB
        // row carries `cancelled:true`, but the reload below can be served
        // BEFORE the executor's finalize writes it (CancelSession returns
        // immediately; finalize runs in the run goroutine), and no later event
        // will trigger another reload — the terminal push was already claimed
        // by CancelSession, so no `completed` broadcast follows either. Without
        // this the badge appeared only after a manual refresh / session switch.
        // EVERY streaming bubble, mirroring the backend's
        // finalizeOrphanedStreamingMessages, which stamps `cancelled` on every
        // streaming=1 row of the session (a group turn can have several open).
        if (data.status === 'cancelled') {
          for (const m of messages.value) {
            if (m.role === 'assistant' && m.streaming) m.cancelled = true
          }
        }
        onDisconnectStream()
        // holdsCompleteTurn: false — we are here because the terminal stream
        // event never reached this client (it is dropped with
        // reason=no_subscribers whenever the client was unsubscribed while the
        // turn ended), so the bubble holds a stale prefix, not the whole reply.
        // Claiming completeness made rebuildFromDb keep that prefix and, for a
        // summarized row (content replaced by `{"blocks":[]}`), suppressed both
        // the summary and the lazy-original fetch — the reply rendered cut off
        // at a tool call until a session switch rebuilt it from the DB.
        forceCleanupStreamingState(
          messages.value as ChatMessage[],
          { onRenderNeeded: (f) => onRenderUpdate(f ?? true), onExtractScheduledTasks },
          undefined,
          { holdsCompleteTurn: false },
        )
        loading.value = false
        // Reload from DB to get the final message state. The backend clears
        // in-memory running state before emitting terminal WS events, so a
        // plain reload sees the final state.
        loadHistory(false, false, true).then(() => {
          // Re-render Mermaid on the final DOM — loadHistory replaced messages
          // and Vue rebuilt the DOM, destroying any Mermaid SVGs rendered by the
          // earlier forceCleanupStreamingState onRenderUpdate(true) call.
          onRenderUpdate(true)
        })
      }
      // Completed/cancelled current session OR has_new_messages — reload messages.
      // This replaces the old 15s msgCountPolling. skipIfUnchanged=true prevents
      // no-op refreshes when data is already current. loadHistory has built-in
      // dedup (loadHistoryInProgress) so has_new_messages + completed don't double-call.
      if (sid === currentSessionId.value && !loading.value && (data.has_new_messages || data.status === 'completed' || data.status === 'cancelled')) {
        loadHistory(false, false, true)
        // The user is actively viewing this session, so its execution finishing
        // must clear its unread badge. This is the reliable completion signal
        // even when the chat_stream 'done' event was missed (e.g. WS reconnect
        // delivers a fresh session_update). Loading history (GET /api/ai/chat)
        // no longer marks read — only an explicit mark-as-read call does.
        //
        // The gate (foreground + chat panel on screen + not a replay) lives in
        // sessionReadGate so this path cannot drift from the other five again.
        // A completion delivered while the app is paused (Android) must NOT
        // clear the badge — the floating window shows unread sessions only in
        // the background. Same for events replayed after a reconnect: the user
        // was not watching when it finished.
        if (data.status === 'completed' || data.status === 'cancelled') {
          // Pass the session's owning project (from the WS event) so a
          // cross-project session that finished while viewed still gets marked
          // read; without it the backend falls back to the cookie project and
          // rejects ownership for a different project.
          markVisibleSessionRead(sid, {
            projectPath: data.project_path,
            replaying: isReplayingEvents.value,
          }).catch(() => {})
        }
      }
      // Recalculate chatUnread from backend instead of optimistically setting true.
      // The old code unconditionally set chatUnread=true here, which caused phantom
      // flashing: a session that was already read (last_read_at set) would trigger
      // the flash, and the button kept blinking until loadSessionsOnce() corrected it.
      // Now we debounce-load the real unread state from the server.
      // Both current and non-current session completions need this — the current session
      // completing may clear a stale chatUnreadCount that was set by a prior event,
      // and onStreamEnd may not fire if the stream was disconnected.
      // Note: for the current session, onStreamEnd('done') also calls loadSessionsOnce()
      // immediately — the dedup (_sessionsLoadPromise) ensures no duplicate API call.
      if (sid) {
        if (completionDebounce) clearTimeout(completionDebounce)
        completionDebounce = setTimeout(() => {
          completionDebounce = null
          loadSessionsOnce()
        }, 500)
      }
      // Refresh git state — completed/cancelled session may have modified files
      // or switched branches; needed when user is on a different tab
      store.loadGitBranch().catch(() => {})
    }
  }

  // One-time session list load — delegates to module-level function
  async function loadSessionsOnceInner() {
    await loadSessionsOnce()
  }

  /**
   * Lightweight resync of the current session for the WS reconnect path.
   * Refreshes runningSessions from the backend, then branches on session state.
   *
   * - still running: reload history (the placeholder is restored from the DB
   *   streaming=1 row via rebuildFromDb, or created by the live stream_start
   *   event); no explicit stream connect needed.
   * - finished while disconnected: clean up the stuck loading state, then reload
   *   history with skipIfUnchanged=true.
   * - idle: reload history with skipIfUnchanged=true (no UI churn if unchanged).
   *
   * No switching overlay, no input lock, queued behind any in-flight loadHistory.
   *
   * The authoritative reload (the Action Bar refresh button / foreground return)
   * no longer goes through here — it runs reopenCurrentSession(), which clears
   * the session first and therefore cannot share this flow (this one MERGES the
   * DB rows in place via rebuildFromDb, preserving the live placeholder).
   */
  async function runReload() {
    if (!currentSessionId.value) return

    // If the app is in the foreground AND the chat panel is on screen, the user
    // has been looking at this session the whole time — a WS blip is not a
    // reason to leave its unread badge lit.
    //
    // Why this is needed even though the completion paths already mark read:
    // they are all gated on !isReplayingEvents, and a reconnect delivers the
    // missed terminal event as a REPLAY. When the WS dropped right as the reply
    // landed, the backend's EmitToSession found no subscriber and dropped the
    // 'done' event entirely (logged as "dropped critical stream event,
    // reason=no_subscribers"), so the live completion never arrives at all and
    // the replay is suppressed — the badge would stick until the user switched
    // away and back.
    //
    // The gate (sessionReadGate) is the shared one: it separates "the app was
    // genuinely backgrounded, or the user is on another panel" (badge must
    // survive — the Android floating window shows it) from "the socket merely
    // hiccuped while the user was watching". The authoritative reload (refresh
    // button / foreground return) does not go through here at all — it reopens
    // the session, which marks read as part of the switch-session flow.
    //
    // Await before the loadSessionsOnce below so the session list reflects the
    // cleared unread state — same ordering requirement as switchSession. The
    // gate (foreground + chat panel on screen) is the shared one: a WS blip
    // while the user is on another tab must not clear a badge they cannot see.
    await markVisibleSessionRead(currentSessionId.value)

    // Refresh runningSessions from the backend so the current-session decision
    // below reflects any change that happened on the server side.
    await loadSessionsOnceInner()
    const source = 'WS reconnect'
    const scrollBottom = false
    const showOverlay = false
    const skipIfUnchanged = true
    const immediate = false
    if (loading.value) {
      if (runningSessions.value.has(currentSessionId.value)) {
        // Still running — reload history. The isRunning branch keeps
        // loading=true, and the streaming placeholder is restored from the
        // authoritative DB streaming=1 row (rebuildFromDb) — or re-subscribed
        // via the live stream_start event / the watch(connected) re-subscribe in
        // useChatStream — so the live stream resumes from the full message list.
        // skipIfUnchanged keeps this path silent (no UI churn when nothing
        // changed).
        appLog.i(TAG, `${source}: session ${currentSessionId.value} still running — reload history`)
        try {
          await loadHistory(scrollBottom, showOverlay, skipIfUnchanged, immediate)
          onRenderUpdate(true)
        } catch {
          loading.value = false
        }
        return
      }
      // The session LIST says this run is over. That answer alone is NOT
      // authoritative enough to tear the stream down: it comes from a separate
      // request that can lag or have failed, and it is exactly what a run that
      // just started (or a list load that raced the backend's `running` flag)
      // looks like. onDisconnectStream() sends a REAL `unsubscribe`, so acting
      // on a wrong answer drops the live turn's content/done events server-side
      // — the UI then stays stuck mid-stream until a manual refresh, while the
      // DB holds the complete reply (the reported symptom).
      //
      // So reload history FIRST: its own `running` field reflects the state at
      // that instant (syncSessionState records it in lastAuthoritativeRunning),
      // and only clean up once it confirms the run really ended.
      const sid = currentSessionId.value
      appLog.i(TAG, `${source}: session ${sid} not in running list — verifying against history before cleanup`)
      // Clear the previous observation so a loadHistory that bails (sequence
      // guard / fetch error) cannot be mistaken for a fresh "not running"
      // confirmation. Only an explicit `false` from THIS load allows cleanup.
      lastAuthoritativeRunning = null
      try {
        await loadHistory(scrollBottom, showOverlay, skipIfUnchanged, immediate)
        onRenderUpdate(true)
      } catch {
        // Only touch `loading` while we are still on the session we started
        // with. This catch runs BEFORE the session-change guard below, so an
        // unconditional write would clear the spinner of whatever session the
        // user switched to — even a running one.
        if (currentSessionId.value === sid) {
          loading.value = false
        }
      }
      // The user may have switched sessions while the verification load was in
      // flight. Everything below acts on ONE session — the teardown sends a real
      // unsubscribe for whatever is currently subscribed — so applying it to a
      // session the user has left would tear down their NEW subscription. Bail
      // out; the new session's own load already ran.
      if (currentSessionId.value !== sid) {
        appLog.i(TAG, `${source}: session changed during verification (${sid} -> ${currentSessionId.value}), dropping stale result`)
        return
      }
      if (lastAuthoritativeRunning !== false) {
        // Either the run is genuinely still going, or the verification load
        // produced no answer (bailed/errored). Both mean "do not tear down":
        // keeping a possibly-live subscription is recoverable (the stream
        // watchdog and a later reconnect converge it), whereas sending a real
        // unsubscribe loses the rest of the turn's events for good. loadHistory
        // already restored the placeholder from the DB streaming=1 row.
        //
        // loading deliberately stays true in the "no answer" case: we do not
        // know the run ended, and clearing it would unlock the input and hide
        // the stop button for a turn that may still be live. Recovery comes from
        // the stream watchdog or a later reconnect.
        appLog.i(TAG, `${source}: session ${sid} not confirmed finished (running=${lastAuthoritativeRunning}) — keeping stream subscription`)
        return
      }
      // AI finished while the user was away — clean up the stuck loading state.
      // The backend clears in-memory running state before emitting terminal
      // events, so the history just loaded is the final state.
      appLog.w(TAG, `${source}: session ${sid} no longer running — cleaning up stuck loading state`)
      onDisconnectStream()
      // holdsCompleteTurn: false — this branch exists because the run finished
      // while this client was NOT subscribed, so the bubble holds a stale
      // prefix cut at the last event that happened to arrive. Let rebuildFromDb
      // yield to the DB row (see forceCleanupStreamingState's option docs).
      forceCleanupStreamingState(
        messages.value as ChatMessage[],
        { onRenderNeeded: (f) => onRenderUpdate(f ?? true), onExtractScheduledTasks },
        undefined,
        { holdsCompleteTurn: false },
      )
      loading.value = false
    } else {
      // Session idle — reload history to reflect changes that occurred while
      // disconnected. skipIfUnchanged avoids UI churn when nothing changed.
      try {
        await loadHistory(scrollBottom, showOverlay, skipIfUnchanged, immediate)
        onRenderUpdate(true)
      } catch {
        // Non-critical — keep current view on failure.
      }
    }
  }

  /**
   * Handle WS reconnection: resync the current session to reflect changes that
   * occurred while disconnected. Lightweight — skips the UI refresh when the
   * message snapshot is unchanged. The stream subscription itself is repaired
   * by watch(connected) in useChatStream, not here.
   */
  const handleWsReconnect = () => runReload()

  /**
   * Manual refresh from the chat ActionBar refresh button, and the Android
   * foreground return. Re-opens the current session: clear it, then rebuild it
   * authoritatively — the exact same flow as switching to it (see
   * reopenCurrentSession). That makes the refresh behave like a cold restart:
   * everything the DB does not know about (a stale thinking block, a placeholder
   * left over from a dropped terminal event) is discarded, and the stream
   * subscription is re-established.
   */
  const handleManualRefresh = () => reopenCurrentSession()

  /**
   * Check whether a continued session already exists for a task execution.
   * Returns { exists, sessionId } — does not create anything.
   */
  async function checkContinueSession(taskId: number, execId: number): Promise<{ exists: boolean; sessionId: string }> {
    try {
      const resp = await fetch(`/api/tasks/${taskId}/executions/${execId}/continue`)
      if (!resp.ok) return { exists: false, sessionId: '' }
      const data = await resp.json()
      return { exists: !!data.exists, sessionId: data.sessionId || '' }
    } catch {
      return { exists: false, sessionId: '' }
    }
  }

  /**
   * Continue a task execution as a new chat session.
   * 1. GET check — if already continued, navigate to existing session
   * 2. POST create — create new session with copied history
   * 3. Navigate to chat tab and switch to the new/existing session
   * Returns true on success, false on error.
   */
  async function continueFromExecution(taskId: number, execId: number, switchTabFn: (tab: string) => void): Promise<boolean> {
    try {
      // Step 1: Pre-check
      const check = await checkContinueSession(taskId, execId)
      let sessionId = ''
      let isNewlyCreated = false

      if (check.exists && check.sessionId) {
        // Already continued — navigate to existing session (no toast)
        sessionId = check.sessionId
      } else {
        // Step 2: POST create
        const resp = await fetch(`/api/tasks/${taskId}/executions/${execId}/continue`, { method: 'POST' })
        if (!resp.ok) {
          const errData = await resp.json().catch(() => ({}))
          const msgKey = errData.msgKey || ''
          if (resp.status === 409 || msgKey === 'SessionLimitReached') {
            toast.show(gt('chat.session.sessionLimitReached'), { type: 'warning' })
          } else {
            toast.show(errData.error || gt('chat.session.continueFailed'), { type: 'warning' })
          }
          return false
        }
        const data = await resp.json()
        if (!data.ok || !data.sessionId) {
          toast.show(gt('chat.session.continueFailed'), { type: 'warning' })
          return false
        }
        sessionId = data.sessionId
        isNewlyCreated = !data.alreadyExists
        // Toast: only when a new session is actually created (not when restoring a deleted one)
        if (isNewlyCreated) {
          const maxCount = store.state.sessionMaxCount
          if (typeof data.sessionCount === 'number') store.state.sessionCount = data.sessionCount
          toast.show(gt('chat.session.continued', { count: data.sessionCount ?? '', max: maxCount }), { icon: 'chat', type: 'success', duration: 1500 })
        }
      }

      // Step 3: Navigate — switchSession first (which sets currentSessionId and loads history),
      // then switchTab to make the chat panel visible.
      // Order matters: if we switchTab first, the chat panel re-renders and may call
      // loadHistory() with the OLD sessionId from cookie, overwriting our switchSession.
      // By switching the session first, the cookie and state are already correct when
      // the chat panel becomes visible.
      await switchSession(sessionId)
      switchTabFn('chat')
      return true
    } catch (err: unknown) {
      appLog.e(TAG, 'Failed to continue from execution:', err)
      toast.show(gt('chat.session.continueFailed'), { type: 'warning' })
      return false
    }
  }

  /** Fork the current session.
   *
   *  target.kind decides the new session's shape:
   *   - 'chat'  → a single-agent session; `agentId` optionally overrides the
   *               source's agent.
   *   - 'group' → a new group built from `hostAgentId` + `memberAgentIds`.
   *
   *  The source may itself be a group. Only chat→chat copies message rows; every
   *  other combination carries the source history as injected background text,
   *  so the new session starts empty (the backend writes one system line saying
   *  where the history came from).
   *
   *  If beforeMessageId is provided, the fork point is that message. */
  async function forkSession(
    sessionId: string,
    beforeMessageId?: number,
    target?: ForkTarget,
  ): Promise<boolean> {
    try {
      const body: Record<string, unknown> = { sessionId }
      if (beforeMessageId && beforeMessageId > 0) {
        body.beforeMessageId = beforeMessageId
      }
      const kind = target?.kind ?? 'chat'
      if (kind === 'group') {
        body.targetKind = 'group'
        body.hostAgentId = target?.hostAgentId ?? ''
        body.memberAgentIds = target?.memberAgentIds ?? []
      } else if (target?.agentId) {
        body.agentId = target.agentId
      }
      const resp = await fetch('/api/ai/session/fork', {
        method: 'POST',
        headers: { 'Content-Type': 'application/json' },
        body: JSON.stringify(body),
      })
      if (!resp.ok) {
        const errData = await resp.json().catch(() => ({}))
        const msgKey = errData.msgKey || ''
        if (resp.status === 409 || msgKey === 'SessionLimitReached') {
          toast.show(gt('chat.session.sessionLimitReached'), { type: 'warning' })
        } else {
          toast.show(errData.error || gt('chat.session.forkFailed'), { type: 'warning' })
        }
        return false
      }
      const data = await resp.json()
      if (!data.ok || !data.sessionId) {
        toast.show(gt('chat.session.forkFailed'), { type: 'warning' })
        return false
      }
      const maxCount = store.state.sessionMaxCount
      if (typeof data.sessionCount === 'number') store.state.sessionCount = data.sessionCount
      toast.show(gt('chat.session.forked', { count: data.sessionCount ?? '', max: maxCount }), { icon: 'fork', type: 'success', duration: 1500 })
      await switchSession(data.sessionId)
      // A forked group's members are brand-new rows, so duplicate instances have
      // no generated avatar yet. Generation is non-critical and must not block
      // entering the group, so it runs in the background — but the roster fetched
      // on entry completes BEFORE it, so a second refresh is required or the
      // fallback icons stick until the user switches away and back. App.vue owns
      // the useGroupMembers instance; the registered hook reaches it.
      if (data.targetKind === 'group') {
        const groupId = data.sessionId
        void import('@/composables/useGroupChat')
          .then(async m => {
            await m.generateMemberAvatars(groupId)
            // Only refresh if the user is still looking at this group: a
            // refresh for a session they already left would clobber the new
            // roster (refresh() guards on generation, but skipping the request
            // outright is cheaper and clearer).
            if (currentSessionId.value === groupId) refreshGroupRosterIfRegistered(groupId)
          })
          .catch((e: unknown) => appLog.w(TAG, 'fork: member avatar generation failed', e))
      }
      return true
    } catch (err: unknown) {
      appLog.e(TAG, 'Failed to fork session:', err)
      toast.show(gt('chat.session.forkFailed'), { type: 'warning' })
      return false
    }
  }

  /** Rewind/回溯 the current session IN PLACE — truncate its history after the
   *  anchor assistant message, reset the AI-side session (so the next send
   *  starts a fresh ACP session whose first prompt receives the retained
   *  history as injected context), and return the plain text of the first
   *  removed user message ('' when none). The caller no longer pre-fills the
   *  input box with it — the returned text is informational only. Nothing is
   *  sent. Unlike forkSession the same session row is kept and no session
   *  switch happens — the message list is reloaded in place. */
  async function rewindSession(sessionId: string, beforeMessageId: number): Promise<string> {
    try {
      const resp = await fetch('/api/ai/session/rewind', {
        method: 'POST',
        headers: { 'Content-Type': 'application/json' },
        body: JSON.stringify({ sessionId, beforeMessageId }),
      })
      if (!resp.ok) {
        const errData = await resp.json().catch(() => ({}))
        const msgKey = errData.msgKey || ''
        if (resp.status === 400 && msgKey === 'NothingToRewind') {
          toast.show(gt('chat.session.nothingToRewind'), { icon: 'info', type: 'info' })
        } else {
          toast.show(errData.error || gt('chat.session.rewindFailed'), { type: 'warning' })
        }
        return ''
      }
      const data = await resp.json()
      if (!data.ok) {
        toast.show(gt('chat.session.rewindFailed'), { type: 'warning' })
        return ''
      }
      // Plan progress is NOT persisted: it lives only on the ACP connection
      // object, and the rewind destroyed that connection (the handler removes
      // it from the pool before responding). The reload below therefore gets
      // planState=null, and syncSessionState only overwrites plan entries when
      // the response carries a non-empty list ("absent" is indistinguishable
      // from "empty") — without this clear, the panel would keep showing the
      // pre-rewind plan, including steps already marked completed.
      // Same reasoning as switchSession's clearPlanState: entries produced
      // after the anchor must not survive. Clear BEFORE the reload so a plan
      // the reload does report (not possible today, but cheap insurance) wins.
      clearPlanState()
      clearTeamState()
      clearSessionCardLiveStates(sessionId)
      // Reload the message list in place (skipIfUnchanged=false forces an
      // authoritative refresh that rebuilds from the truncated DB snapshot).
      // Unlike switchSession this keeps the identity, cookie, WS subscription
      // and input bar — the rewind operates on the current session.
      await loadHistory(false, false, false)
      // The truncating edit clears unread like an explicit open would. Rewind
      // is initiated from the message list, so the panel is on screen by
      // construction; the shared gate still applies for consistency (and
      // covers a rewind driven from a task/notification surface).
      markVisibleSessionRead(sessionId).catch(() => {})
      loadSessionsOnce()
      toast.show(gt('chat.session.rewinded'), { icon: 'rewind', type: 'success', duration: 1500 })
      return data.restoredText || ''
    } catch (err: unknown) {
      appLog.e(TAG, 'Failed to rewind session:', err)
      toast.show(gt('chat.session.rewindFailed'), { type: 'warning' })
      return ''
    }
  }

  return {
    // Exposed refs (consumed by ChatPanelContent etc.)
    currentSessionId,
    currentSessionTitle,
    currentBackend,
    currentAgentId,
    runningSessions,
    // UI state — local to this instance
    agentHeaderTitle,
    totalMessages,
    hasMore,
    loadingMore,
    oldestLoadedId,
    switching,
    authoritativeRunning,
    // Operations
    loadHistory,
    loadMoreMessages,
    switchSession,
    markSessionRead,
    /**
     * Mark a session read only if the user is actually looking at it
     * (foreground + chat panel on screen + not a replay). The shared rule for
     * every INFERRED read — completion, cancel, resume, reconnect, turn
     * boundary. `switchSession` deliberately uses `markSessionRead` instead:
     * an explicit open is a stronger signal than visibility.
     */
    markVisibleSessionRead,
    createSession,
    archiveSession,
    destroySession,
    leaveGoneSession,
    onSessionEvent,
    loadSessionsOnce: loadSessionsOnceInner,
    handleWsReconnect,
    handleManualRefresh,
    continueFromExecution,
    forkSession,
    rewindSession,
    checkContinueSession,
    // Unsubscribes the foreground-transition mark-read listener. Must be
    // called when the hosting component unmounts (SPA project switch) so the
    // module-level foregroundListeners array does not grow stale closures.
    removeForegroundReadListener,
    // Agent helpers — delegate to singleton
    getAgentBackend,
    getAgentName,
  }
}
