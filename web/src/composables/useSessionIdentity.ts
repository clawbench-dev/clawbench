import { ref, computed } from 'vue'
import { useAgents, registerIdentityUpdaters } from '@/composables/useAgents'
import { resolveModelSelection } from '@/utils/modelSelection'
import { appLog } from '@/utils/appLog'
import { createSelectState, type SelectOption } from '@/composables/useSelectState'
import { useChatContext } from '@/composables/useChatContext'
import { buildSendPayload } from '@/utils/fileAttachmentUtils'
import type { FileEntry } from '@/utils/fileAttachmentUtils'
import { getRecentSession, clearRecentSession, registerSessionIdRef } from '@/composables/useRecentSession'
import { registerReadOnlySessionSource } from '@/composables/sessionReadGate'
import { store } from '@/stores/app.ts'
import { apiPost } from '@/utils/api'
import type { ForkTarget } from '@/composables/useChatSession.ts'

const TAG = 'SessionIdentity'

/**
 * A session created without switching to it: its id plus the title/agent the
 * server assigned. Callers that render it immediately (the quote bar's
 * destination row) need both, since the session list has not refetched yet.
 */
export interface CreatedSession {
  id: string
  title: string
  agentId: string
}

/** Failure value of {@link CreatedSession} — an empty id means "nothing made". */
const EMPTY_CREATED_SESSION: CreatedSession = { id: '', title: '', agentId: '' }

// ───────────────────────────────────────────────────────────
// Module-level singleton state — shared across the whole app.
// Session identity is globally needed (App.vue, QuoteQuestionBar,
// ChatPanel, etc.) but session *interaction* (messages, stream,
// polling) belongs to ChatPanel. This singleton holds only the
// identity layer.
// ───────────────────────────────────────────────────────────

const currentSessionId = ref('')
/**
 * Exported as a read-only handle for module-level consumers that must REACT to
 * a session switch rather than just read the current value.
 *
 * The case that needs it: `useAutoSpeech` is a module singleton with one
 * playback queue, and a read-aloud belonging to the session being left has to
 * stop the moment the user opens another one — otherwise it keeps talking
 * while the new session's reply waits in the queue behind it, so the session on
 * screen never gets read out. That watcher lives in useAutoSpeech (which cannot
 * import this module's actions without a cycle) and only ever reads.
 */
export const currentSessionIdRef = currentSessionId
const currentSessionTitle = ref('')
const currentBackend = ref('')
// session_type of the current session ('chat' | 'group' | ...). Authoritative
// group signal: it must NOT be derived from the member roster, which
// useGroupMembers clears on any fetch failure (a network blip would otherwise
// make a group render as a single chat — fork/rewind/model chrome reappearing).
const currentSessionType = ref('')
// Whether the CURRENT session is ARCHIVED (archived=1). Such a session is not
// in the session list; it is opened read-only from the session search drawer
// (GET /api/ai/chat?include_archived=1) and gets the read-only shell instead of
// the composer. Written from the history response's `archived` field.
export const currentSessionArchived = ref(false)
/**
 * The scheduled task execution the current session belongs to, when it is one
 * (session_type='scheduled' — one task run's own conversation, never in the
 * session list). Drives the read-only shell's "⏰ 任务名 · 返回任务" header.
 * Null for every ordinary conversation.
 */
export const currentSessionTask = ref<{ taskId: number; taskName: string; executionId: number; at: string } | null>(null)
/** The current session is read-only: archived, or a task-execution session
 *  (a prompt task's `scheduled` session, or a cron-triggered workflow run's
 *  `workflow_cron` session — both are reached from the task detail, never from
 *  the session list). */
export const currentSessionReadOnly = computed(
  () => currentSessionArchived.value ||
    currentSessionType.value === 'scheduled' ||
    currentSessionType.value === 'workflow_cron',
)
export const currentAgentId = ref('')
export const currentModelId = ref('')
const currentModelName = ref('')
const autoApprove = ref(false)
// Auto-cruise switch for the CURRENT session (single chat AND group). Server
// truth lives in chat_sessions.context_state's `cruise` key; this ref mirrors it
// for the UI. Default false (opt-in).
const cruise = ref(false)
const availableCommands = ref<Array<{ name: string; description: string; inputHint?: string }>>([])

// ── Group-chat active speaker (decision #59) ──
// ── Unified SelectState instances for mode and thinking effort ──
// These replace the individual refs (currentModeId, currentModeName,
// availableModes, currentThinkingEffort, currentThinkingEffortName,
// availableThinkingEfforts) with a unified pattern.

const modeState = createSelectState('mode', loadModePref)
const thinkingEffortState = createSelectState('thought_level', loadThinkingPref)
let thinkingEffortPick: { sessionId: string; agentId: string; modelId: string; effortId: string } | null = null

/**
 * Agent-declared options ClawBench has no dedicated picker for (issue #634).
 * The first real case is codex-acp's "Fast mode": a select with id
 * "fast-mode", values on/off, advertised only for models that support the
 * faster tier. Name/description/value labels all come from the agent, so the
 * UI can render any such option without new copy.
 *
 * Session-scoped on purpose: the list itself changes with the model, so it is
 * replaced wholesale on every load / config_options_update.
 */
export interface ExtraConfigOption {
  configId: string
  name?: string
  description?: string
  category: string
  /** "select" (default) or "boolean". Boolean options have no values. */
  type?: 'select' | 'boolean'
  currentValueId?: string
  values?: Array<{ id: string; name?: string }>
}

const configOptions = ref<ExtraConfigOption[]>([])

// Direct ref aliases for backward compatibility — all existing consumers
// read from AND write to these refs, so they must be the actual refs
// (not computed, which is read-only).
const currentModeId = modeState.currentId
const currentModeName = modeState.currentName
const availableModes = modeState.available
const currentThinkingEffort = thinkingEffortState.currentId
const currentThinkingEffortName = thinkingEffortState.currentName
const availableThinkingEfforts = thinkingEffortState.available
// ───────────────────────────────────────────────────────────
// Per-session usage state cache.
// Each session's usage (contextUsed/contextSize/cost/currency) is
// stored in a Map keyed by sessionId. The exported computed refs
// read from the current session's entry — switching currentSessionId
// instantly switches the view with no clear→repopulate race.
// ───────────────────────────────────────────────────────────
interface UsageState {
  used: number
  size: number
  inputTokens: number
  outputTokens: number
  totalTokens: number
  cachedReadTokens: number
  cachedWriteTokens: number
  thoughtTokens: number
  cost: number
  currency: string
  // Per-agent _meta extensions (CodeBuddy OpenAI-style cache detail + credit).
  cacheCreationTokens: number
  cacheHitTokens: number
  cacheMissTokens: number
  credit: number
  // Context-window breakdown by component (CodeBuddy usageByCategory).
  usageByCategory?: Record<string, number>
}
const usageStateCache = new Map<string, UsageState>()
// Bumped on every mutation to usageStateCache so computed properties
// that read from it re-evaluate correctly (Vue cannot track Map mutations).
const usageStateVersion = ref(0)
const contextUsed = computed(() => { void usageStateVersion.value /* reactivity: Map mutations */; return usageStateCache.get(currentSessionId.value)?.used ?? 0 })
const contextSize = computed(() => { void usageStateVersion.value /* reactivity: Map mutations */; return usageStateCache.get(currentSessionId.value)?.size ?? 0 })
const contextInputTokens = computed(() => { void usageStateVersion.value /* reactivity: Map mutations */; return usageStateCache.get(currentSessionId.value)?.inputTokens ?? 0 })
const contextOutputTokens = computed(() => { void usageStateVersion.value /* reactivity: Map mutations */; return usageStateCache.get(currentSessionId.value)?.outputTokens ?? 0 })
const contextTotalTokens = computed(() => { void usageStateVersion.value /* reactivity: Map mutations */; return usageStateCache.get(currentSessionId.value)?.totalTokens ?? 0 })
const contextCachedReadTokens = computed(() => { void usageStateVersion.value /* reactivity: Map mutations */; return usageStateCache.get(currentSessionId.value)?.cachedReadTokens ?? 0 })
const contextCachedWriteTokens = computed(() => { void usageStateVersion.value /* reactivity: Map mutations */; return usageStateCache.get(currentSessionId.value)?.cachedWriteTokens ?? 0 })
const contextThoughtTokens = computed(() => { void usageStateVersion.value /* reactivity: Map mutations */; return usageStateCache.get(currentSessionId.value)?.thoughtTokens ?? 0 })
const contextCost = computed(() => { void usageStateVersion.value /* reactivity: Map mutations */; return usageStateCache.get(currentSessionId.value)?.cost ?? 0 })
const contextCurrency = computed(() => { void usageStateVersion.value /* reactivity: Map mutations */; return usageStateCache.get(currentSessionId.value)?.currency ?? '' })
const contextCacheCreationTokens = computed(() => { void usageStateVersion.value; return usageStateCache.get(currentSessionId.value)?.cacheCreationTokens ?? 0 })
const contextCacheHitTokens = computed(() => { void usageStateVersion.value; return usageStateCache.get(currentSessionId.value)?.cacheHitTokens ?? 0 })
const contextCacheMissTokens = computed(() => { void usageStateVersion.value; return usageStateCache.get(currentSessionId.value)?.cacheMissTokens ?? 0 })
const contextCredit = computed(() => { void usageStateVersion.value; return usageStateCache.get(currentSessionId.value)?.credit ?? 0 })
const contextUsageByCategory = computed(() => { void usageStateVersion.value; return usageStateCache.get(currentSessionId.value)?.usageByCategory })
export const runningSessions = ref(new Set<string>())
// Bumped on every mutation to runningSessions so computed properties
// that depend on the set's contents re-evaluate correctly.
const runningSessionsVersion = ref(0)

/**
 * Reconcile the global runningSessions set against fresh API data.
 * runningSessions is normally maintained by WS session_update events; if a
 * completion event is missed (WS disconnect, race), a stale "running" flag can
 * stick forever.
 *
 * - full=true (loadSessionsOnce): the list is the complete session set, so the
 *   whole runningSessions set is cleared and repopulated from it. Any stale
 *   flag not present in the list is dropped.
 * - full=false (paginated drawer list): only sessions present in the provided
 *   list are reconciled — running flags for sessions on other pages are
 *   preserved. This clears stale "running" flags on manual refresh.
 *
 * Returns true if the set changed.
 */
export function reconcileRunningSessions(sessions: Array<{ id?: string; running?: boolean }> | undefined | null, full = false): boolean {
  if (!sessions) return false
  let changed = false
  if (full) {
    if (runningSessions.value.size > 0) {
      runningSessions.value.clear()
      changed = true
    }
    for (const s of sessions) {
      if (s?.id && s.running && !runningSessions.value.has(s.id)) {
        runningSessions.value.add(s.id)
        changed = true
      }
    }
  } else {
    if (sessions.length === 0) return false
    for (const s of sessions) {
      if (!s || !s.id) continue
      if (s.running) {
        if (!runningSessions.value.has(s.id)) {
          runningSessions.value.add(s.id)
          changed = true
        }
      } else {
        if (runningSessions.value.delete(s.id)) {
          changed = true
        }
      }
    }
  }
  if (changed) runningSessionsVersion.value++
  return changed
}

// Whether the global session drawer is open. Lifted from ChatPanelContent
// to useSessionIdentity so App.vue can render a single SessionDrawer
// instance that's accessible from any tab (chat, viewer, QuoteQuestionBar).
// Encapsulated via useTabDrawer — use sessionDrawer.open()/close() instead of
// mutating a raw ref.
import { useTabDrawer as _useTabDrawer } from '@/composables/useTabDrawer'
const sessionDrawer = _useTabDrawer('chat')

// Register identity updaters in useAgents to break the circular dependency.
// This must run at module evaluation time so that useAgents can call the
// updaters during loadAgents() without importing useSessionIdentity.
registerIdentityUpdaters({
  updateAvailableModes,
  updateAvailableThinkingEfforts,
  updateCommandState,
  currentAgentId,
  reconcileModelSelection,
})

/** Read-only accessor for the current session ID (no composable setup needed). */
export function getSessionId(): string {
  return currentSessionId.value
}

/**
 * Re-resolve the CURRENT session's model against the agent's current list.
 *
 * Called after any authoritative list replacement (manual refresh, agent
 * reload, ACP `model_list_update`). A model the list no longer offers cannot
 * run: ACP silently keeps its own model and CLI receives a dead id, so the
 * chip must not keep claiming it. Falls back to the agent's new default.
 *
 * Deliberately sends no request. The corrected id rides along on the next
 * message (POST /api/ai/chat persists `modelId`) and a reload re-runs the same
 * resolution, so the DB converges without a surprise model-switch RPC here.
 *
 * No-op when `agentId` is not the session currently on screen: a refresh of
 * another agent's list must not touch this session's chip.
 */
export function reconcileModelSelection(agentId?: string): void {
  const aid = agentId || currentAgentId.value
  if (!aid || aid !== currentAgentId.value) return
  const agentsApi = useAgents()
  const agent = agentsApi.getAgent(aid)
  const { modelId, modelName } = resolveModelSelection(
    agent?.models || [],
    agent?.preferredModel || '',
    currentModelId.value,
    // An empty list means the agent has not reported its models, so there is no
    // label to look up — keep the one already on the chip rather than
    // degrading a real name to the raw id.
    (id) => agentsApi.getAgentModel(aid, id)?.name
      ?? (id === currentModelId.value ? currentModelName.value : undefined),
  )
  if (modelId === currentModelId.value && modelName === currentModelName.value) return
  currentModelId.value = modelId
  currentModelName.value = modelName
}

/**
 * Read-only accessor for the current session title (no composable setup
 * needed). Used by module-level code that builds a quote's source label
 * outside a component setup scope.
 */
export function getSessionTitle(): string {
  return currentSessionTitle.value
}

// Persist the current session id per project (useRecentSession). Must be
// registered at module init so the storage watcher is active before any
// session switching occurs.
registerSessionIdRef(currentSessionId)

// Tell the read gate (sessionReadGate) which sessions are read-only, so it can
// skip the mark-as-read request for an archived conversation (the backend 403s
// it) and for a task execution's own `scheduled` session (not in the list).
registerReadOnlySessionSource(() => currentSessionReadOnly.value)


/** Clear session identity refs for a session switch — resets all displayed
 *  state (agent/model/mode/usage) but keeps action callbacks and
 *  the session drawer intact. Use resetIdentity() for full teardown (project
 *  switch). Optionally sets currentSessionId to the upcoming session ID so
 *  per-session computed refs (usage) switch instantly. */
export function clearSessionIdentity(upcomingSessionId?: string): void {
  currentSessionTitle.value = ''
  currentBackend.value = ''
  currentSessionType.value = ''
  currentSessionArchived.value = false
  currentSessionTask.value = null
  currentAgentId.value = ''
  currentModelId.value = ''
  currentModelName.value = ''
  autoApprove.value = false
  cruise.value = false
  modeState.clear()
  clearThinkingEffortState()
  availableCommands.value = []
  currentSessionId.value = upcomingSessionId ?? ''
}

export function resetIdentity(): void {
  currentSessionId.value = ''
  currentSessionTitle.value = ''
  currentBackend.value = ''
  currentSessionType.value = ''
  currentSessionArchived.value = false
  currentSessionTask.value = null
  currentAgentId.value = ''
  currentModelId.value = ''
  currentModelName.value = ''
  autoApprove.value = false
  cruise.value = false
  modeState.clear()
  clearThinkingEffortState()
  availableCommands.value = []
  clearAllUsageState()
  runningSessions.value = new Set()
  runningSessionsVersion.value = 0
  sessionDrawer.close()
  _switchSession = null
  _createSession = null
  _archiveSession = null
  _sendMessage = null
  _enqueueToSession = null
  _openChatPanel = null
  _continueFromExecution = null
  _checkContinueSession = null
  _pendingSwitchSession = null
  // 挂着的「等面板注册」的等待者放行（它们醒来后拿不到实现会自行返回 false，
  // 不能永远挂着）。项目切换重建子树时注册会重新发生。
  resolveSessionActionsWaiters()
  _sessionDrawerRef = null
  _openSessionTabOverride = null
  // Clean up E2E test bridge
  if (typeof window !== 'undefined') {
    const bridge = (window as unknown as { __clawbench?: Record<string, unknown> }).__clawbench
    if (bridge) {
      bridge.createSession = null
      bridge.switchSession = null
      bridge.archiveSession = null
    }
  }
}

// ───────────────────────────────────────────────────────────
// Agent preference persistence — stored in agent YAML files via PATCH /api/agents.
// preferredModel / preferredThinkingEffort are the source of truth for
// interactive sessions. Tasks use BaseModelID() and ThinkingEffort
// (the agent's original defaults) instead.
// ───────────────────────────────────────────────────────────

async function saveModelPref(agentId: string, modelId: string) {
  if (!agentId || !modelId) return
  // No-op: model selection in chat is session-scoped and does NOT update the agent's
  // default model. The agent's preferredModel is configured exclusively via the
  // settings panel (which calls patchAgentPref directly).
}

function loadModelPref(agentId: string): string | null {
  if (!agentId) return null
  // Read from agent's server-side preference (preferredModel)
  const { getAgent } = useAgents()
  const agent = getAgent(agentId)
  return agent?.preferredModel || null
}

async function saveThinkingPref(agentId: string, _level: string) {
  if (!agentId) return
  // No-op: thinking effort selection in chat is session-scoped and does NOT update
  // the agent's default. The agent's preferredThinkingEffort is configured exclusively
  // via the settings panel or SessionDrawer star button (which calls patchAgentPref directly).
}

// loadThinkingPref is the fallback used when the server has no current effort
// for the session (see useSelectState.syncAndFallback). It resolves the agent's
// configured DEFAULT (Settings / the drawer's star).
//
// A pick made inside one conversation is deliberately NOT consulted: it belongs
// to its own session, and applying it here would make every other conversation
// on the same model show it.
function loadThinkingPref(agentId: string, modelId?: string): string | null {
  if (!agentId) return null
  return loadThinkingPrefForModel(agentId, modelId || currentModelId.value)
}

/**
 * Resolve the effort to pre-select for an agent (issue #552).
 *
 * Mirrors the server's model.Agent.EffectiveThinkingEffort: the agent's
 * configured default only. Returns null when nothing is configured, leaving the
 * agent's own reported default in place.
 */
export function loadThinkingPrefForModel(agentId: string, modelId?: string): string | null {
  if (!agentId) return null
  const { getEffectiveThinkingEffortForModel } = useAgents()
  return getEffectiveThinkingEffortForModel(agentId, modelId) || null
}

// ───────────────────────────────────────────────────────────
// Mode state — ACP session mode (ask/architect/code)
// currentModeId is set by agent SSE events (takes priority),
// user action (local ref update), or DB restore (initSessionFromAPI).
// Agent-initiated mode changes override user selection.
// ───────────────────────────────────────────────────────────

function loadModePref(agentId: string): string | null {
  if (!agentId) return null
  // Read from agent's server-side preference (preferredMode)
  const { getEffectiveModeId } = useAgents()
  return getEffectiveModeId(agentId) || null
}

/** Update mode state from REST API or user action (full state). */
export function updateModeState(modeId: string, modes: SelectOption[]) {
  modeState.update(modeId, modes)
}

/** Update available modes list without changing currentModeId.
 * Used by acpStates cache population (useAgents) — currentModeId
 * is managed by agent SSE events or user action, not by cache restore.
 * Resolves currentModeName if currentModeId was already set. */
export function updateAvailableModes(modes: SelectOption[]) {
  modeState.updateAvailable(modes)
}

/** Clear mode state (called on session switch or when leaving ACP session). */
export function clearModeState() {
  modeState.clear()
}

/** Update available slash commands from ACP commands_update event. */
export function updateCommandState(commands: Array<{ name: string; description: string; inputHint?: string }>) {
  availableCommands.value = commands
}

/** Clear command state (called on session switch). */
export function clearCommandState() {
  availableCommands.value = []
}

/** Update thinking effort state from SSE thinking_effort_update event. */
/** Update thinking effort state from REST API or user action (full state). */
export function updateThinkingEffortState(currentId: string, levels: SelectOption[]) {
  thinkingEffortState.update(currentId, levels)
}

function setThinkingEffortPick(effortId: string, agentId = currentAgentId.value, modelId = currentModelId.value) {
  thinkingEffortPick = effortId ? { sessionId: currentSessionId.value, agentId, modelId, effortId } : null
}

function getThinkingEffortPick(agentId = currentAgentId.value, modelId = currentModelId.value): string {
  const pick = thinkingEffortPick
  return pick && pick.sessionId === currentSessionId.value && pick.agentId === agentId && pick.modelId === modelId
    ? pick.effortId
    : ''
}

/**
 * Reconcile the effort shown for a session (issue #552).
 *
 * The server reports two different things in the same shape:
 *   - a level the USER picked for this session (userPicked=true), and
 *   - the level the AGENT reports for itself (userPicked=false) — its per-model
 *     default, "low" for most OpenCode models.
 *
 * Only the first is authoritative for this conversation. For the second the
 * agent's configured DEFAULT (Settings / the drawer's star) wins, because that
 * is what the next turn will run: showing the agent's own default would make
 * the chip disagree with reality in the opposite direction. When nothing is
 * configured, the agent's value is shown as-is (it IS what the model will run).
 *
 * A pick made in ANOTHER conversation is not consulted here — it belongs to that
 * session only.
 *
 * The default is only honoured when the level list says the model offers it. It
 * is not model-aware ("low" is valid for glm-5.3 but not for deepseek-v4-pro,
 * which offers high/max/default), and the backend drops such a default instead
 * of sending it — showing it here would reintroduce exactly the mismatch this
 * function exists to remove.
 */
export function reconcileThinkingEffort(serverId: string, levels: SelectOption[], agentId: string, modelId: string, userPicked: boolean) {
  // Only a different SESSION/AGENT invalidates the stored pick. A model
  // mismatch just means this pick belongs to another model: it must not be
  // destroyed here, because the model id can transiently disagree with the
  // pick while the model list resolves — and a later switch back would lose it.
  if (thinkingEffortPick &&
      (thinkingEffortPick.sessionId !== currentSessionId.value || thinkingEffortPick.agentId !== agentId)) {
    setThinkingEffortPick('')
  }
  if (userPicked && serverId) setThinkingEffortPick(serverId, agentId, modelId)
  const pick = getThinkingEffortPick(agentId, modelId)
  if (pick && (levels.length === 0 || levels.some(l => l.id === pick))) {
    thinkingEffortState.syncFromData(pick, levels)
    return
  }
  // Clear the SELECTION only. Clearing the whole state would also drop
  // `available`, and an update carrying just `currentId` (a supported shape)
  // would then leave the picker with no options until the next full event.
  thinkingEffortState.currentId.value = ''
  thinkingEffortState.currentName.value = ''
  thinkingEffortState.updateAvailable(levels)
  const fallback = loadThinkingPrefForModel(agentId, modelId)
  const fallbackOffered = !fallback || levels.length === 0 || levels.some(l => l.id === fallback)
  const effective = (fallbackOffered ? fallback : '') || serverId
  if (effective) {
    thinkingEffortState.currentId.value = effective
    thinkingEffortState.currentName.value = levels.find(l => l.id === effective)?.name || effective
  }
}

/** Update available thinking effort levels without changing current selection.
 * Used by SSE thinking_effort_update handler — currentThinkingEffort
 * is managed by user action + DB, not by agent notifications. */
export function updateAvailableThinkingEfforts(levels: SelectOption[]) {
  thinkingEffortState.updateAvailable(levels)
}

/** Clear thinking effort state (called on session switch).
 * Now properly clears currentId too (fixes the original bug where
 * clearThinkingEffortState only cleared available and currentName). */
export function clearThinkingEffortState() {
  setThinkingEffortPick('')
  thinkingEffortState.clear()
}

/** Replace the agent-declared generic options (from GET /api/ai/chat or the
 *  config_options_update WS event). An absent list clears them: the backend
 *  only omits it when the agent offers none for the current model. */
export function setConfigOptions(options: ExtraConfigOption[] | undefined | null) {
  configOptions.value = Array.isArray(options) ? options : []
}

/** Clear the generic options (session switch away from ACP / to CLI). */
export function clearConfigOptions() {
  configOptions.value = []
}

/** Optimistically reflect a value the user just picked. The agent echoes its
 *  own state back over WS, so this only bridges the gap until that arrives. */
export function setConfigOptionValue(configId: string, value: string) {
  const opt = configOptions.value.find(o => o.configId === configId)
  if (opt) opt.currentValueId = value
}

/** Update context usage state for a session (from SSE or REST).
 *  Writes to the per-session cache — does not affect the displayed
 *  values unless the target session is the current one.
 *  Extended params cover per-agent _meta extensions (CodeBuddy cache detail
 *  + credit + usageByCategory).
 *
 *  IMPORTANT — partial-update semantics for extension fields: CodeBuddy
 *  distributes extension detail across MULTIPLE usage_update notifications
 *  within one turn (one carries cache/credit, another usageByCategory, and the
 *  turn's first notification often carries explicit zero-valued categories).
 *  Each notification is therefore NOT a full snapshot. Extension fields are
 *  only applied when they carry meaningful values (cache > 0, non-empty
 *  category breakdown); otherwise the previous value is preserved so the UI
 *  never flickers back to the minimal view mid-stream.
 *
 *  Note on zero values: the backend serializes UsageState with omitempty, so a
 *  genuinely-zero cache/credit field never arrives as an explicit 0 — it is
 *  absent. The `!== undefined` guard therefore treats it as "no new info" and
 *  preserves the previous value. An explicit 0 (should a non-omitempty source
 *  ever send one) IS applied, which is correct for a real zero result. */
export function updateUsageState(used: number, size: number, cost?: number, currency?: string, sessionId?: string, inputTokens?: number, outputTokens?: number, totalTokens?: number, cachedReadTokens?: number, cachedWriteTokens?: number, thoughtTokens?: number, cacheCreationTokens?: number, cacheHitTokens?: number, cacheMissTokens?: number, credit?: number, usageByCategory?: Record<string, number>) {
  const key = sessionId || currentSessionId.value
  if (!key) return
  const prev = usageStateCache.get(key)
  const isDefined = (x: number | undefined): x is number => x !== undefined && x !== null

  // Window fields are PARTIAL updates, exactly like the server's
  // MergeUsageState: a cost-only notification (CodeBuddy generation tools and
  // team-member turns) carries used=0/size=0 and must not wipe a known window.
  //
  //   size — sticky. A known non-zero window is a session invariant (set by
  //          the model); a non-zero change (model switch) is accepted.
  //   used — when size > 0 the notification carries the authoritative window,
  //          so its used is trusted outright (including a genuine 0 after a
  //          compaction). Without a window, a positive used still applies;
  //          a naked 0 keeps the previous value.
  const nextSize = size > 0 ? size : (prev?.size ?? 0)
  const nextUsed = size > 0
    ? used
    : (used > 0 ? used : (prev?.used ?? 0))

  // A used-count drop marks a NEW TURN (CodeBuddy opens each turn with a
  // usage_update whose used resets low/zero). Extension detail is turn-scoped:
  // carrying last turn's cache/category into a fresh turn would show stale
  // data. Reset the extension baseline whenever used falls back noticeably.
  // Judged on the MERGED used — a cost-only frame's own used=0 is not a turn
  // boundary.
  const newTurn = !!prev && nextUsed < prev.used * 0.5
  const baseline = newTurn ? undefined : prev
  const hasMeaningfulCategory = !!usageByCategory && Object.values(usageByCategory).some(v => v > 0)
  usageStateCache.set(key, {
    used: nextUsed, size: nextSize,
    // Token totals are only carried by the notifications that report usage
    // (turn-final emitPromptResponseUsage / usage_update with usage block).
    // Mid-stream partial notifications omit them — preserve the previous value
    // so the rows don't flicker in and out of the Token Detail section. A new
    // turn (used reset) drops the previous baseline.
    inputTokens: isDefined(inputTokens) ? inputTokens : (baseline?.inputTokens ?? 0),
    outputTokens: isDefined(outputTokens) ? outputTokens : (baseline?.outputTokens ?? 0),
    totalTokens: isDefined(totalTokens) ? totalTokens : (baseline?.totalTokens ?? 0),
    cachedReadTokens: isDefined(cachedReadTokens) ? cachedReadTokens : (baseline?.cachedReadTokens ?? 0),
    cachedWriteTokens: isDefined(cachedWriteTokens) ? cachedWriteTokens : (baseline?.cachedWriteTokens ?? 0),
    thoughtTokens: isDefined(thoughtTokens) ? thoughtTokens : (baseline?.thoughtTokens ?? 0),
    cost: isDefined(cost) ? cost : (baseline?.cost ?? 0),
    currency: currency ?? '',
    // Extension fields: absent (undefined, i.e. not carried by this partial
    // notification) preserves the previous value; an explicit value — including
    // 0 — overwrites. A new turn (used reset) drops the previous baseline.
    cacheCreationTokens: isDefined(cacheCreationTokens) ? cacheCreationTokens : (baseline?.cacheCreationTokens ?? 0),
    cacheHitTokens: isDefined(cacheHitTokens) ? cacheHitTokens : (baseline?.cacheHitTokens ?? 0),
    cacheMissTokens: isDefined(cacheMissTokens) ? cacheMissTokens : (baseline?.cacheMissTokens ?? 0),
    // Credit is the TURN-CUMULATIVE total: the backend forwards the running
    // sum of every model call plus the cost-only generation / team-member
    // stages, and clears its accumulator at the start of each prompt. Frames
    // arrive in order on one connection, so a straight assignment keeps the
    // displayed figure equal to what the ledger stores for this turn.
    credit: isDefined(credit) ? credit : (baseline?.credit ?? 0),
    usageByCategory: hasMeaningfulCategory ? usageByCategory : baseline?.usageByCategory,
  })
  usageStateVersion.value++
}

/** Clear usage state for the current session (removes its cache entry). */
export function clearUsageState() {
  const key = currentSessionId.value
  if (key) {
    usageStateCache.delete(key)
    usageStateVersion.value++
  }
}

/** Clear all per-session usage state (used by resetIdentity). */
export function clearAllUsageState() {
  usageStateCache.clear()
  usageStateVersion.value++
}

/** Clear usage state for a specific session by ID (used by archiveSession). */
export function clearUsageStateById(sessionId: string) {
  if (usageStateCache.delete(sessionId)) {
    usageStateVersion.value++
  }
}

/** Toggle auto-approve mode and persist to server. */
export function toggleAutoApprove(enabled: boolean) {
  autoApprove.value = enabled
  const sid = currentSessionId.value
  if (sid) {
    fetch('/api/ai/session/update', {
      method: 'PATCH',
      headers: { 'Content-Type': 'application/json' },
      body: JSON.stringify({ sessionId: sid, autoApprove: enabled }),
    }).catch(err => {
      appLog.e(TAG, 'Failed to update autoApprove:', err)
    })
  }
}

/** Apply the auto-cruise → auto-approve hard default to the shared ref.
 *
 *  Enabling cruise FORCES auto-approve on: cruise runs unattended, so a pending
 *  permission prompt would stall the loop with no human watching. The backend
 *  enforces the same rule on BOTH cruise PATCHes (`/api/ai/session/update` and
 *  `/api/group/settings`), so this is the optimistic mirror that makes the chip
 *  update immediately; disabling cruise is a no-op here (one-directional).
 *
 *  Exported so the GROUP call sites (which PATCH through useGroupChat and do not
 *  otherwise touch identity) can reuse it without useGroupChat importing this
 *  module — that import would widen the module graph and break the many narrow
 *  `vi.mock('@/composables/useAgents')` fixtures. */
export function applyCruiseAutoApproveDefault(enabled: boolean) {
  if (enabled) autoApprove.value = true
}

/** Toggle auto-cruise for the current session and persist to server.
 *
 *  Server-authoritative like autoApprove: the PATCH writes the session's
 *  context_state `cruise` key and the next loadHistory reads it back, so a
 *  failed request reverts the UI on the next refresh. Works for BOTH single
 *  chat (confirmation rounds until the AI declares the goal met) and group
 *  chat (the four hand-back points become confirmation rounds).
 *
 *  Hard default (one-directional): enabling cruise FORCES auto-approve on —
 *  cruise runs unattended, so a pending permission prompt would stall the loop
 *  with no human watching. The backend enforces the same rule on the cruise
 *  PATCH; this mirrors it into the ref so the chip updates immediately.
 *  Disabling cruise leaves auto-approve untouched. */
export function toggleCruise(enabled: boolean) {
  cruise.value = enabled
  applyCruiseAutoApproveDefault(enabled)
  const sid = currentSessionId.value
  if (sid) {
    fetch('/api/ai/session/update', {
      method: 'PATCH',
      headers: { 'Content-Type': 'application/json' },
      body: JSON.stringify({ sessionId: sid, cruise: enabled }),
    }).catch(err => {
      appLog.e(TAG, 'Failed to update cruise:', err)
    })
  }
}

/**
 * Rename ANY session and converge every view that shows its title.
 *
 * Both rename entry points are the same action on possibly different targets:
 * the chat header always acts on the session on screen, the session list's ⋮
 * menu on whichever row the user picked. Neither may own a private copy of the
 * commit — the list used to PATCH on its own and update only its own row, so
 * renaming the session that was ALREADY OPEN left the chat header (which
 * renders `currentSessionTitle`) showing the old title until it was reopened.
 *
 * Two state writes are unconditional parts of a successful rename:
 *   - `currentSessionTitle`, when the target IS the open session (the header
 *     has no other source), and
 *   - `sessionListVersion`, because the endpoint writes the title but emits no
 *     WS `session_update`, so a mounted list would otherwise keep the stale
 *     row until something else refreshed it.
 *
 * Returns false when there is nothing to rename or the request failed.
 */
export async function renameSessionById(sessionId: string, title: string, projectPath?: string): Promise<boolean> {
  const trimmed = title.trim()
  if (!sessionId || !trimmed) return false
  try {
    const query = projectPath ? `?project_path=${encodeURIComponent(projectPath)}` : ''
    const resp = await fetch(`/api/ai/session/update${query}`, {
      method: 'PATCH',
      headers: { 'Content-Type': 'application/json' },
      body: JSON.stringify({ sessionId, title: trimmed }),
    })
    if (!resp.ok) {
      appLog.e(TAG, 'Failed to rename session:', resp.status)
      return false
    }
    if (sessionId === currentSessionId.value) currentSessionTitle.value = trimmed
    store.state.sessionListVersion++
    return true
  } catch (err) {
    appLog.e(TAG, 'Failed to rename session:', err)
    return false
  }
}

/** Rename the current session title and persist to server. */
export async function renameSession(title: string): Promise<boolean> {
  const sid = currentSessionId.value
  if (!sid) return false
  return renameSessionById(sid, title)
}

/** Ask the server to summarize the session's user messages into a title. */
export async function generateSessionTitle(sessionId: string, projectPath?: string): Promise<string | null> {
  if (!sessionId) return null
  try {
    const query = projectPath ? `&project_path=${encodeURIComponent(projectPath)}` : ''
    const data = await apiPost<{ title?: string }>(
      `/api/ai/session/generate-title?session_id=${encodeURIComponent(sessionId)}${query}`,
      {},
      // The LLM call is bounded server-side by 60s; the default 10s client
      // timeout would abort it mid-generation and surface a false failure.
      { timeoutMs: 60_000 },
    )
    const title = (data.title ?? '').trim()
    return title || null
  } catch (err) {
    appLog.e(TAG, 'Failed to generate session title:', err)
    return null
  }
}

// ───────────────────────────────────────────────────────────
// Action callbacks — registered by ChatPanel on mount.
// Inversion of control: singleton owns the identity refs, but
// ChatPanel owns the session *operations*. Other consumers
// (App.vue, QuoteQuestionBar) trigger actions through these
// proxies, which delegate to ChatPanel's implementation.
// ───────────────────────────────────────────────────────────

let _switchSession: ((sessionId: string, projectPath?: string, opts?: { includeArchived?: boolean }) => Promise<void>) | null = null
let _createSession: ((agentId?: string) => Promise<void>) | null = null
let _archiveSession: ((sessionId: string, backend?: string) => Promise<void>) | null = null
let _destroySession: ((sessionId: string) => Promise<void>) | null = null
let _leaveGoneSession: ((goneId: string, replacementId?: string) => Promise<void>) | null = null
let _sendMessage: ((text: string) => Promise<void>) | null = null

/**
 * 「把聊天面板切到前台」——App.vue 在 setup 时注册（切页签只有 App 能做）。
 *
 * 聊天面板是懒挂载的（TabPanel 的 everOpened）：窄屏启动直接落在别的页签时它
 * 从未渲染，会话动作一个都还没注册。这时要打开一条会话，必须先把聊天页签切
 * 出来（面板随之挂载并注册真实实现），否则 switchSession 只能静默 return ——
 * 从任务执行详情点一条执行跳会话，表现就是「点了没反应」，切到会话再切回来
 * 才恢复。
 */
let _revealChatPanel: (() => void) | null = null

/** Register the chat-panel revealer (App.vue owns the tab switch). */
export function registerChatPanelRevealer(fn: (() => void) | null) {
  _revealChatPanel = fn
}

/**
 * 面板还没挂载时记下的切会话请求：面板挂载并注册实现的那一刻补执行。
 * 只留最后一条 —— 连点几条执行，用户想看的显然是最后点的那条。
 */
let _pendingSwitchSession: { sessionId: string; projectPath?: string; opts?: { includeArchived?: boolean } } | null = null

/**
 * 等「会话动作真实实现」注册上来（ChatPanelContent 挂载那一刻）。
 *
 * 懒挂载页签下的第二个洞：`enqueueToSession`（引用条「发送到会话」的发送
 * 分支）在面板没挂载时也是直接 return false —— 调用方 `dispatchToTarget`
 * 拿到 false 只会收起选择器，用户点了确认却什么都没发出去。这里改成先请
 * App 把聊天页签切出来（面板随之挂载并注册），再补做这次入队。
 */
let _actionsReadyWaiters: Array<() => void> = []

function waitForSessionActionsRegistered(): Promise<void> {
  if (_enqueueToSession) return Promise.resolve()
  return new Promise<void>((resolve) => {
    _actionsReadyWaiters.push(resolve)
  })
}

function resolveSessionActionsWaiters(): void {
  const waiters = _actionsReadyWaiters
  _actionsReadyWaiters = []
  for (const resolve of waiters) resolve()
}
/**
 * Enqueue a message into an ARBITRARY session, without switching to it.
 *
 * The registered `_sendMessage` above is bound to the session on screen: the
 * ChatPanel handler reads the live input's staged quotes and the current
 * session id, so it cannot be pointed at another session. The session picker
 * needs exactly that — "send this to that conversation and stay here" — so it
 * goes through the unified enqueue path instead, which the backend resolves to
 * "start a turn" (idle) or "hand to the drain loop" (running). The DingTalk /
 * Feishu push bots already send into sessions nobody is watching the same way.
 */
let _enqueueToSession: ((sessionId: string, text: string, entries: FileEntry[], queueId?: string) => Promise<boolean>) | null = null
let _openChatPanel: (() => void) | null = null
let _continueFromExecution: ((taskId: number, execId: number, switchTabFn: (tab: string) => void) => Promise<boolean>) | null = null
let _checkContinueSession: ((taskId: number, execId: number) => Promise<{ exists: boolean; sessionId: string }>) | null = null
// SessionDrawer component ref — set by App.vue. Allows any component to
// trigger openAgentSelector() on the global drawer without coupling.
let _sessionDrawerRef: { openAgentSelector: () => void } | null = null
// Optional override for openSessionTab — set by App.vue so the session
// sidebar can route the entry (e.g. Ctrl+K) through its own state bridge.
let _openSessionTabOverride: (() => void) | null = null

// Group-roster refresher — set by App.vue, which owns the single
// useGroupMembers instance (the chat header and the settings sheet both read
// it). Fork needs it: a forked group's members are brand-new rows whose
// avatars are generated ASYNCHRONOUSLY after the session switch, so the roster
// fetched on entry does not contain them. Without a second refresh the fallback
// icons stick until the user switches away and back.
let _refreshGroupRoster: ((groupId: string) => Promise<void> | void) | null = null

/** Register the group-roster refresher (App.vue owns the instance). */
export function registerGroupRosterRefresh(fn: (groupId: string) => Promise<void> | void) {
  _refreshGroupRoster = fn
}

/** Refresh the group roster through the registered owner, if any. */
export function refreshGroupRosterIfRegistered(groupId: string): void {
  void _refreshGroupRoster?.(groupId)
}

export interface SessionActions {
  switchSession: (sessionId: string, projectPath?: string, opts?: { includeArchived?: boolean }) => Promise<void>
  createSession: (agentId?: string) => Promise<void>
  archiveSession: (sessionId: string, backend?: string) => Promise<void>
  destroySession: (sessionId: string) => Promise<void>
  /** Switch away from a session that no longer exists (see useChatSession's
   *  leaveGoneSession). Exposed so App.vue's session_removed handler runs the
   *  exact same code as a local removal instead of a second copy of the rule. */
  leaveGoneSession: (goneId: string, replacementId?: string) => Promise<void>
  sendMessage: (text: string) => Promise<void>
  /**
   * Send a message to a specific session without switching to it. Registered by
   * ChatPanel (which owns the enqueue path). Optional so callers that only need
   * the switch/create actions (e.g. App.vue's early registration) can omit it.
   */
  enqueueToSession?: (sessionId: string, text: string, entries: FileEntry[], queueId?: string) => Promise<boolean>
  openChatPanel: () => void
  continueFromExecution: (taskId: number, execId: number, switchTabFn: (tab: string) => void) => Promise<boolean>
  checkContinueSession: (taskId: number, execId: number) => Promise<{ exists: boolean; sessionId: string }>
  forkSession: (sessionId: string, beforeMessageId?: number, target?: ForkTarget) => Promise<boolean>
}

/**
 * Register session action callbacks. Called by App.vue on mount
 * (for openAgentSelector) and ChatPanel on mount (for the rest).
 *
 * Also exposes a minimal E2E test bridge on window.__clawbench
 * so Playwright can call createSession/switchSession without
 * page reload — session state is updated in-place by the Vue
 * reactivity system.
 */
export function registerSessionActions(actions: SessionActions) {
  _switchSession = actions.switchSession
  _createSession = actions.createSession
  _archiveSession = actions.archiveSession
  _destroySession = actions.destroySession
  _leaveGoneSession = actions.leaveGoneSession
  _sendMessage = actions.sendMessage
  if (actions.enqueueToSession) _enqueueToSession = actions.enqueueToSession
  _openChatPanel = actions.openChatPanel
  _continueFromExecution = actions.continueFromExecution
  _checkContinueSession = actions.checkContinueSession

  // 面板挂载前挂着的等待者（见 waitForSessionActionsRegistered）：现在实现
  // 已注册，放行它们。
  resolveSessionActionsWaiters()

  // 面板挂载前记下的切会话请求（见 switchSession 的未挂载分支）：现在实现
  // 已注册，补执行这一条。不 await —— registerSessionActions 是同步的，
  // 补执行自己跑完即可（调用方也早就不在等了）。
  if (_pendingSwitchSession) {
    const req = _pendingSwitchSession
    _pendingSwitchSession = null
    void Promise.resolve(_switchSession(req.sessionId, req.projectPath, req.opts)).catch(() => {})
  }

  // Expose E2E test bridge on window for Playwright access.
  // These allow tests to create/switch sessions without page reload,
  // which is essential for ACP tests that need to switch agents mid-test.
  if (typeof window !== 'undefined') {
    const bridge = (window as unknown as { __clawbench?: Record<string, unknown> }).__clawbench || ((window as unknown as { __clawbench: Record<string, unknown> }).__clawbench = {})
    bridge.createSession = actions.createSession
    bridge.switchSession = actions.switchSession
    bridge.archiveSession = actions.archiveSession
  }
}

/** Register the SessionDrawer component ref so openAgentSelector() works. */
export function registerSessionDrawerRef(drawerRef: { openAgentSelector: () => void }) {
  _sessionDrawerRef = drawerRef
}

/** Register an override for openSessionTab (e.g. route through the session sidebar bridge). */
export function registerOpenSessionTabOverride(fn: (() => void) | null) {
  _openSessionTabOverride = fn
}

/**
 * Pre-fill session identity from the API. Called by App.vue on mount
 * so that QuoteQuestionBar can display correct session info even
 * before ChatPanel is opened.
 *
 * `preferredSessionId` is the session the caller is about to open (the
 * cross-project jump: the user clicked a row in another project). When given,
 * it REPLACES the per-project "last opened" lookup as the identity source, so
 * the panel that mounts after the switch loads the session the user asked for
 * instead of the new project's most-recent one. Without it the user sees that
 * other session's messages for one frame before Phase 7 switches — the reported
 * cross-project flicker.
 *
 * A preferred id that turns out to be unusable (404/403) falls back to the
 * normal recent/default chain rather than leaving identity empty: the pending
 * open then simply targets an id that no longer resolves, and Phase 7's own
 * guards handle it.
 */
export async function initSessionFromAPI(preferredSessionId?: string | null) {
  const agentsApi = useAgents()
  try {
    const initCtrl = new AbortController()
    const initTimer = setTimeout(() => initCtrl.abort(), 60000)

    const fetchChat = (url: string) =>
      fetch(url, { signal: initCtrl.signal }).catch((e) => {
        if (initCtrl.signal.aborted) return null as unknown as Response
        throw e
      })

    // Try the last opened session for this project first (per-project
    // localStorage). If it no longer exists (404/403), drop the stale entry
    // and fall back to the default "most recently updated session" behavior.
    //
    // An explicit `preferredSessionId` outranks the remembered one: the user
    // just picked that session, so the project's memory is about to be
    // overwritten anyway.
    const storedSessionId = preferredSessionId || getRecentSession()
    const initUrl = storedSessionId
      ? `/api/ai/chat?limit=1&session_id=${encodeURIComponent(storedSessionId)}`
      : '/api/ai/chat?limit=1'
    const [chatResp] = await Promise.all([fetchChat(initUrl), agentsApi.loadAgents()])
    let finalResp = chatResp
    if (storedSessionId && chatResp && !chatResp.ok) {
      // Stored session is gone (404) or no longer in this project (403) —
      // remove it and retry with the default logic. Only the REMEMBERED id is
      // cleared: a preferred id that failed to resolve is not in the store, and
      // clearing would delete the project's genuinely valid memory.
      if (!preferredSessionId) clearRecentSession()
      finalResp = await fetchChat('/api/ai/chat?limit=1')
    }
    clearTimeout(initTimer)
    if (finalResp && finalResp.ok) {
      const data = await finalResp.json()
      if (data.sessionId) {
        currentSessionId.value = data.sessionId
        currentSessionTitle.value = data.sessionTitle || ''
        currentBackend.value = data.backend || ''
        currentSessionType.value = data.sessionType || ''
        currentSessionArchived.value = data.archived === true
        currentSessionTask.value = typeof data.taskId === 'number' && data.taskId > 0
          ? {
              taskId: data.taskId,
              taskName: data.taskName || '',
              executionId: typeof data.executionId === 'number' ? data.executionId : 0,
              at: typeof data.taskExecutionAt === 'string' ? data.taskExecutionAt : '',
            }
          : null
        currentAgentId.value = data.agentId || ''
        // Slash commands are now populated from /api/agents acpStates (via loadAgents)
        // and from the chat response below — no separate prefetch request needed.
        // Initialize model: server-persisted id > agent preference, both
        // resolved against the CURRENT list. A persisted id the agent no
        // longer offers (refreshed away) falls back to the new default rather
        // than keeping a dead id on the chip.
        const initAgentId = data.agentId || ''
        const initAgent = agentsApi.getAgent(initAgentId)
        const initCandidate = data.modelId || loadModelPref(initAgentId) || ''
        const initModel = resolveModelSelection(
          initAgent?.models || [],
          initAgent?.preferredModel || '',
          initCandidate,
          (id) => agentsApi.getAgentModel(initAgentId, id)?.name,
        )
        currentModelId.value = initModel.modelId
        currentModelName.value = initModel.modelName
        // Initialize thinking effort: from ACP state or agent preference
        clearThinkingEffortState()
        if (data.thinkingEffortState?.userPicked && data.thinkingEffortState.currentId) {
          setThinkingEffortPick(data.thinkingEffortState.currentId, initAgentId, data.thinkingEffortState.modelId || initModel.modelId)
        }
        thinkingEffortState.syncAndFallback(data.thinkingEffortState?.currentId || '', data.thinkingEffortState?.availableLevels || [], data.agentId || '', data.modelId || '')
        // Initialize autoApprove from server state
        if (data.autoApprove !== undefined) {
          autoApprove.value = data.autoApprove
        }
        // Initialize the auto-cruise switch from server state (same
        // server-authoritative contract as autoApprove).
        if (data.cruise !== undefined) {
          cruise.value = !!data.cruise
        }
        // Populate slash commands from chat response (cached ACP state)
        if (Array.isArray(data.commands) && data.commands.length > 0 && availableCommands.value.length === 0) {
          availableCommands.value = data.commands
        }
        // Initialize mode: from server state or the agent's remembered preference.
        // The gate is "this agent offers selectable modes", not "this agent
        // speaks ACP": the built-in agent has no ACP handshake but its modes are
        // fixed by this build, and the server publishes them in the same shape an
        // ACP snapshot has. Gating on supportsACP alone left its mode list empty
        // on the first load, so the session-info drawer said "not available" and
        // the mode could not be changed at all. A plain CLI backend still has no
        // mode channel, so it keeps skipping this.
        if (agentsApi.supportsACP(data.agentId || '') || agentsApi.isBuiltinAgent(data.agentId || '')) {
          modeState.clear()
          modeState.syncAndFallback(data.modeState?.currentModeId || '', data.modeState?.availableModes || [], data.agentId || '')
        }
        // Populate thinking effort state — update available levels.
        // currentThinkingEffort was already set above from ACP state.
        // Only for ACP-capable agents — CLI backends don't support thinking effort
        if (agentsApi.supportsACP(data.agentId || '') && data.thinkingEffortState && data.thinkingEffortState.availableLevels?.length > 0) {
          updateAvailableThinkingEfforts(data.thinkingEffortState.availableLevels)
        } else if (agentsApi.supportsACP(data.agentId || '') && data.agentId) {
          // Fallback: agent config (e.g. OpenCode/Kimi ACP don't expose thought_level)
          const agentLevels = agentsApi.getAgentThinkingEffortLevels(data.agentId)
          if (agentLevels.length > 0) {
            const levels = agentLevels.map((id: string) => ({ id, name: id }))
            updateAvailableThinkingEfforts(levels)
          }
        }
        // Agent-declared generic options (codex fast-mode, issue #634).
        // Session-scoped and model-dependent: an absent list is authoritative
        // (the agent offers none for the current model), so replace rather
        // than merge — otherwise the toggle would survive a model switch.
        if (agentsApi.supportsACP(data.agentId || '')) {
          setConfigOptions(data.configOptions)
        } else {
          clearConfigOptions()
        }
        // Initialize usage state from server cached data.
        //
        // Every field is forwarded, not just the window: the persisted
        // context_state.usage also carries the turn-cumulative credit and the
        // cache/category detail, and dropping them here made the panel show 0
        // credit after a reload until the next usage_update arrived. The gate
        // is "carries anything", not "size > 0", for the same reason — a
        // session whose only billing was a generation tool has credit with no
        // window.
        if (data.usageState) {
          const u = data.usageState
          const hasAny = (u.size ?? 0) > 0 || (u.used ?? 0) > 0 || (u.credit ?? 0) > 0 ||
            (u.inputTokens ?? 0) > 0 || (u.outputTokens ?? 0) > 0 || (u.totalTokens ?? 0) > 0
          if (hasAny) {
            updateUsageState(
              u.used ?? 0, u.size ?? 0, u.cost, u.currency, data.sessionId,
              u.inputTokens, u.outputTokens, u.totalTokens,
              u.cachedReadTokens, u.cachedWriteTokens, u.thoughtTokens,
              u.cacheCreationTokens, u.cacheHitTokens, u.cacheMissTokens,
              u.credit, u.usageByCategory,
            )
          }
        }
      }
    }
  } catch {
    // Silently ignore — ChatPanel will load properly when opened
  }
}

// ───────────────────────────────────────────────────────────
// Computed helpers
// ───────────────────────────────────────────────────────────

// Empty when there is no current agent — the chat title bar shows a skeleton
// during a switch and otherwise renders nothing, so a placeholder ("AI 对话")
// would only ever flash. Consumers gate on currentAgentId being set.
const agentHeaderTitle = computed(() => {
  const { agentHeaderTitle: makeTitle } = useAgents()
  if (currentAgentId.value) return makeTitle(currentAgentId.value)
  return ''
})

// ───────────────────────────────────────────────────────────
// Public composable
// ───────────────────────────────────────────────────────────

export function useSessionIdentity() {
  // Shared attachment batch. Only the no-ChatPanel fallback in sendMessage reads
  // it — the normal path goes through ChatPanelContent, which owns the same
  // singleton.
  const { attachedFiles, clearAll } = useChatContext()

  /**
   * Switch to a different session. Delegates to ChatPanel's
   * implementation if registered, otherwise falls back to a
   * simple API call (pre-ChatPanel mount scenario).
   *
   * projectPath is the session's owning project; pass it for cross-project
   * opens so mark-as-read can prove ownership instead of falling back to the
   * cookie project (which 403s and leaves the unread badge stuck).
   */
  async function switchSession(sessionId: string, projectPath?: string, opts?: { includeArchived?: boolean }) {
    if (!_switchSession) {
      // 聊天面板还没挂载（懒挂载页签）：真实实现还没注册，直接 return 会让
      // 「从任务执行详情点一条执行」变成点了没反应。把请求记下来，并把聊天
      // 页签切出来 —— 面板挂载 → registerSessionActions → 补执行这条请求。
      // 没有 revealer（App 还没装好 / 单测）时什么也挂载不了，不留悬空请求。
      if (_revealChatPanel) {
        _pendingSwitchSession = { sessionId, projectPath, opts }
        _revealChatPanel()
      }
      return
    }
    // 只在确实带了 opts 时才传第三个参数：老调用方 / 测试断言的是
    // 「(sessionId, projectPath)」两参数形状。
    if (opts === undefined) await _switchSession(sessionId, projectPath)
    else await _switchSession(sessionId, projectPath, opts)
  }

  /**
   * Create a new session. Delegates to ChatPanel if available,
   * otherwise makes a direct API call and updates identity refs.
   */
  async function createSession(agentId?: string) {
    if (_createSession) {
      await _createSession(agentId)
      return
    }
    // Fallback: direct API call (ChatPanel not yet mounted)
    try {
      const body = agentId ? { agentId } : {}
      const resp = await fetch('/api/ai/sessions', {
        method: 'POST',
        headers: { 'Content-Type': 'application/json' },
        body: JSON.stringify(body),
      })
      const data = await resp.json()
      if (data.ok && data.sessionId) {
        currentSessionId.value = data.sessionId
        currentSessionTitle.value = data.title || ''
        currentBackend.value = data.backend || ''
        currentSessionType.value = data.sessionType || ''
        currentAgentId.value = data.agentId || agentId || ''
        // Initialize model: the agent preference, resolved against the CURRENT
        // list (a stale preference falls back to the list's default).
        const agentsApi = useAgents()
        const createdAgent = agentsApi.getAgent(currentAgentId.value)
        const createdCandidate = loadModelPref(currentAgentId.value) || ''
        const createdModel = resolveModelSelection(
          createdAgent?.models || [],
          createdAgent?.preferredModel || '',
          createdCandidate,
          (id) => agentsApi.getAgentModel(currentAgentId.value, id)?.name,
        )
        currentModelId.value = createdModel.modelId
        currentModelName.value = createdModel.modelName
        // Initialize thinking effort from agent preference
        thinkingEffortState.loadPref(currentAgentId.value, currentModelId.value)
        // Auto-approve is server-authoritative: the backend persists the
        // session's auto_approve flag (initialized from the agent's configured
        // default) at creation time and returns it in the create response.
        if (data.autoApprove !== undefined) {
          autoApprove.value = !!data.autoApprove
        }
      }
    } catch (err: unknown) {
      appLog.e(TAG, 'Failed to create session:', err)
    }
  }

  /**
   * Send a message to a SPECIFIC session without switching to it.
   *
   * Delegates to ChatPanel's registered enqueue path. Unlike `sendMessage`,
   * this never touches the live input or the current session's staged quotes —
   * the caller supplies the fully-materialised entries — so it is safe to use
   * while the user is looking at a different conversation.
   *
   * Returns false when the path is unavailable (ChatPanel not mounted) or the
   * request failed, so the caller can report it instead of claiming success.
   */
  async function enqueueToSession(sessionId: string, text: string, entries: FileEntry[], queueId?: string): Promise<boolean> {
    if (!sessionId) return false
    if (!_enqueueToSession) {
      // 聊天面板还没挂载（懒挂载页签）：把聊天页签切出来、等面板注册真实实现，
      // 再补做这次入队。不这么做的话，用户在非聊天页签上从引用条「发送到会话」
      // 点确认，选择器会收起而消息根本没发出去（调用方只拿到一个 false）。
      if (!_revealChatPanel) {
        appLog.w(TAG, 'enqueueToSession: chat panel not mounted, cannot send to another session')
        return false
      }
      _revealChatPanel()
      await waitForSessionActionsRegistered()
    }
    if (!_enqueueToSession) return false
    return await _enqueueToSession(sessionId, text, entries, queueId)
  }

  /**
   * Create a new session WITHOUT switching to it.
   *
   * The canonical createSession path clears the panel and switches (it exists to
   * open the session you just made). The session picker needs the opposite: a
   * destination for a message, while the user stays where they are. A bare POST
   * is exactly that — the backend resolves the default agent when no agentId is
   * given — so this deliberately does not touch identity or the message list.
   *
   * Returns the new session's id plus the title/agent the server assigned, or an
   * all-empty record on failure. The metadata travels with the create response
   * on purpose: a caller that shows the new session BEFORE the list refresh
   * (the quote bar's "发送到" row) would otherwise have to invent a name and
   * lose the agent icon.
   */
  async function createSessionInBackground(): Promise<CreatedSession> {
    try {
      const resp = await fetch('/api/ai/sessions', {
        method: 'POST',
        headers: { 'Content-Type': 'application/json' },
        body: JSON.stringify({}),
      })
      const data = await resp.json()
      if (!resp.ok || !data.ok || !data.sessionId) {
        appLog.w(TAG, `createSessionInBackground failed: ${resp.status}`)
        return EMPTY_CREATED_SESSION
      }
      // The session list (sidebar/drawer) is otherwise unaware of the new row.
      // Bumping the shared version is the same signal a tag edit uses.
      store.state.sessionListVersion++
      if (typeof data.sessionCount === 'number') store.state.sessionCount = data.sessionCount
      return {
        id: data.sessionId as string,
        title: typeof data.title === 'string' ? data.title : '',
        agentId: typeof data.agentId === 'string' ? data.agentId : '',
      }
    } catch (err) {
      appLog.e(TAG, 'createSessionInBackground failed:', err)
      return EMPTY_CREATED_SESSION
    }
  }

  /**
   * Delete a session. Delegates to ChatPanel if available.
   */
  async function archiveSession(sessionId: string, backend?: string) {
    if (_archiveSession) {
      await _archiveSession(sessionId, backend)
    }
  }

  async function destroySession(sessionId: string) {
    if (_destroySession) {
      await _destroySession(sessionId)
    }
  }

  /**
   * Leave a session that no longer exists. Delegates to ChatPanel's
   * leaveGoneSession — the same routine a local archive/destroy ends in, so
   * "I removed it" and "another device removed it" land on the same screen.
   */
  async function leaveGoneSession(goneId: string, replacementId?: string) {
    if (_leaveGoneSession) {
      await _leaveGoneSession(goneId, replacementId)
    }
  }

  /**
   * Send a message to the current session. Delegates to ChatPanel
   * if available, otherwise makes a direct API call.
   */
  async function sendMessage(text: string) {
    if (_sendMessage) {
      await _sendMessage(text)
      return
    }
    // Fallback: direct API call (ChatPanel not yet mounted)
    try {
      let sid = currentSessionId.value
      // True when we had to create the session here. The new session's agent is
      // the server default, NOT whatever currentAgentId still holds — so the
      // agentId below must be suppressed for it, or we would pin the fresh
      // session to a stale agent from a previous one.
      let createdSession = false
      if (!sid) {
        const createResp = await fetch('/api/ai/sessions', {
          method: 'POST',
          headers: { 'Content-Type': 'application/json' },
          body: JSON.stringify({}),
        })
        const createData = await createResp.json()
        if (createData.ok && createData.sessionId) {
          sid = createData.sessionId
          currentSessionId.value = sid
          createdSession = true
        }
      }
      const url = sid
        ? `/api/ai/queue?session_id=${encodeURIComponent(sid)}`
        : null
      if (!url) {
        appLog.e(TAG, 'sendMessage: no session ID available, cannot send')
        return
      }
      // Fallback uses the unified enqueue endpoint (D3). Generate a queueId so
      // the backend can match the optimistic bubble to the DB row at drain.
      const queueId = `pending-${Date.now()}-${Math.random().toString(36).slice(2, 8)}`
      // Carry the pending attachments. This path used to hardcode an empty
      // filePaths and omit `files` entirely, silently dropping them — most
      // visibly a URL attachment added by the issue/PR quote flow, which is the
      // whole point of that action. Read them synchronously (before the await)
      // so a concurrent change cannot swap the batch mid-send.
      const { allFiles, filePaths } = buildSendPayload([], attachedFiles.value)
      // thinkingEffort is not sent: the queue endpoint has no such field.
      const resp = await fetch(url, {
        method: 'POST',
        headers: { 'Content-Type': 'application/json' },
        // No `transport`: the agent's ACP command decides the path, so the
        // queue endpoint has no such field and would ignore it.
        body: JSON.stringify({ message: text, queueId, filePaths, files: allFiles, agentId: createdSession ? undefined : (currentAgentId.value || undefined), modelId: createdSession ? undefined : (currentModelId.value || undefined), clientId: localStorage.getItem('clawbench_client_id') || undefined }),
      })
      if (resp.ok) {
        // Delivered — drop the batch so it is not sent again on the next message.
        clearAll()
      } else {
        appLog.w(TAG, `sendMessage fallback: enqueue failed with ${resp.status}`)
      }
    } catch (err: unknown) {
      appLog.e(TAG, 'Failed to send message:', err)
    }
  }

  /**
   * Open the chat panel. Delegates to App.vue's openDrawer logic
   * via the registered callback.
   */
  function openChatPanel() {
    if (_openChatPanel) {
      _openChatPanel()
      return
    }
    // 面板还没挂载：切到聊天页签，面板挂载后自然把会话显示出来。
    _revealChatPanel?.()
  }

  /**
   * Continue a task execution as a new chat session.
   * Delegates to ChatPanel's implementation if registered.
   */
  async function continueFromExecution(taskId: number, execId: number, switchTabFn: (tab: string) => void): Promise<boolean> {
    if (_continueFromExecution) {
      return await _continueFromExecution(taskId, execId, switchTabFn)
    }
    return false
  }

  /**
   * Check whether a continued session already exists for a task execution.
   * Delegates to ChatPanel's implementation if registered.
   */
  async function checkContinueSession(taskId: number, execId: number): Promise<{ exists: boolean; sessionId: string }> {
    if (_checkContinueSession) {
      return await _checkContinueSession(taskId, execId)
    }
    return { exists: false, sessionId: '' }
  }

  /** Open the global session drawer. */
  function openSessionTab() {
    if (_openSessionTabOverride) {
      _openSessionTabOverride()
      return
    }
    sessionDrawer.open()
  }

  /** Close the global session drawer. */
  function closeSessionDrawer() {
    sessionDrawer.close()
  }

  /** Open the agent selector inside the session drawer. */
  function openAgentSelector() {
    _sessionDrawerRef?.openAgentSelector()
  }

  return {
    // Identity refs (read-only for consumers; ChatPanel writes to them)
    currentSessionId,
    currentSessionTitle,
    currentBackend,
    currentSessionType,
    currentSessionArchived,
    currentSessionTask,
    currentSessionReadOnly,
    currentAgentId,
    currentModelId,
    currentModelName,
    currentThinkingEffort,
    currentThinkingEffortName,
    currentModeId,
    currentModeName,
    autoApprove,
    cruise,
    availableModes,
    availableCommands,
    availableThinkingEfforts,
    runningSessions,
    runningSessionsVersion,
    contextUsed,
    contextSize,
    contextInputTokens,
    contextOutputTokens,
    contextTotalTokens,
    contextCachedReadTokens,
    contextCachedWriteTokens,
    contextThoughtTokens,
    contextCost,
    contextCurrency,
    contextCacheCreationTokens,
    contextCacheHitTokens,
    contextCacheMissTokens,
    contextCredit,
    contextUsageByCategory,
    agentHeaderTitle,
    // Global session drawer state (TabDrawer — use .open()/.close()/.effectiveOpen/.isOpen)
    sessionDrawer,
    // Action proxies
    switchSession,
    createSession,
    createSessionInBackground,
    archiveSession,
    destroySession,
    leaveGoneSession,
    sendMessage,
    enqueueToSession,
    openChatPanel,
    openSessionTab,
    closeSessionDrawer,
    openAgentSelector,
    continueFromExecution,
    checkContinueSession,
    // Registration (for ChatPanel)
    registerSessionActions,
    // Init (for App.vue)
    initSessionFromAPI,
    // LocalStorage persistence helpers
    saveModelPref,
    saveThinkingPref,
    loadModelPref,
    loadThinkingPref,
    loadModePref,
    toggleAutoApprove,
    toggleCruise,
    renameSession,
    renameSessionById,
    generateSessionTitle,
    // SelectState instances (for unified access)
    modeState,
    thinkingEffortState,
    getThinkingEffortPick,
    setThinkingEffortPick,
    // Mode state helpers
    updateModeState,
    updateAvailableModes,
    clearModeState,
    updateCommandState,
    clearCommandState,
    updateAvailableThinkingEfforts,
    clearThinkingEffortState,
    // Agent-declared generic options (codex fast-mode etc.)
    configOptions,
    setConfigOptions,
    clearConfigOptions,
    setConfigOptionValue,
    clearSessionIdentity,
    updateUsageState,
    clearUsageState,
    clearAllUsageState,
    clearUsageStateById,
  }
}
