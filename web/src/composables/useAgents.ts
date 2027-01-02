import { ref, computed } from 'vue'
import { apiGet, apiPatch, apiPost, apiDelete, apiPut } from '@/utils/api'
import { pickDefaultModelId, resolveModelSelection as resolveModelSelectionFromList } from '@/utils/modelSelection'
import type { ModelPrice } from '@/utils/modelPrice'
import { gt } from '@/composables/useLocale'
import { updatePlanEntries } from '@/composables/usePlanProgress'
import { appLog } from '@/utils/appLog'

const TAG = 'Agents'

/**
 * Tool grant for the built-in agent.
 *
 * Capabilities are coarser than tool names on purpose: `exec` can write files
 * (`cat > f`, `sed -i`), so a per-tool allowlist would let the UI claim
 * "cannot write" while the agent writes through bash. The server closes the
 * implications on save, so `allow` is always the truth.
 */
export interface ToolPolicy {
  /** Granted capabilities: 'fs.read' | 'fs.write' | 'exec'. Empty = no tools. */
  allow: string[]
  /**
   * Confines the FILE tools to the working directory.
   *
   * Stored as the restriction, not the permission, so the absent/`false` value
   * means "may read outside the project" — which is the default this field
   * shipped with. The settings switch shows the opposite polarity
   * ("allow access outside the project", on by default) because that is the
   * question a user is actually asking.
   */
  restrictToWorkDir?: boolean
}

// The capability identifiers live with the rest of the per-agent capability
// facts (utils/agentCapabilities), so the grant editor, its summary row and
// the settings page read one copy. Re-exported here because this module is
// where the tool-policy type is declared.
export { CAP_EXEC, CAP_FS_READ, CAP_FS_WRITE } from '@/utils/agentCapabilities'


// ───────────────────────────────────────────────────────────
// Break circular dependency with useSessionIdentity:
// useSessionIdentity imports useAgents, so useAgents cannot
// import useSessionIdentity directly. Instead, useSessionIdentity
// registers its updater functions here at init time.
// ───────────────────────────────────────────────────────────
let _updateAvailableModes: ((modes: Array<{ id: string; name: string }>) => void) | null = null
let _updateAvailableThinkingEfforts: ((levels: Array<{ id: string; name: string }>) => void) | null = null
let _updateCommandState: ((commands: Array<{ name: string; description: string; inputHint?: string }>) => void) | null = null
let _currentAgentId: { value: string } | null = null
// Re-resolves the CURRENT session's model after an authoritative list
// replacement. Optional: tests and callers that only care about the list do
// not have to supply it.
let _reconcileModelSelection: ((agentId: string) => void) | null = null

export function registerIdentityUpdaters(opts: {
  updateAvailableModes: (modes: Array<{ id: string; name: string }>) => void
  updateAvailableThinkingEfforts: (levels: Array<{ id: string; name: string }>) => void
  updateCommandState: (commands: Array<{ name: string; description: string; inputHint?: string }>) => void
  currentAgentId: { value: string }
  reconcileModelSelection?: (agentId: string) => void
}) {
  _updateAvailableModes = opts.updateAvailableModes
  _updateAvailableThinkingEfforts = opts.updateAvailableThinkingEfforts
  _updateCommandState = opts.updateCommandState
  _currentAgentId = opts.currentAgentId
  _reconcileModelSelection = opts.reconcileModelSelection ?? null
}

// Singleton state — shared across the whole app
export interface DelegationModel {
  /** 模型 id（带提供商范围，如 "p12:gpt-4o-mini"），也是 task 的 model 参数值。 */
  model: string
  /** 用户写的使用条件；和 model 都填了才生效。 */
  prompt: string
  /** 这个委派模型的思考深度：'' / 'auto' = 自动，另有 low / medium / high。 */
  thinkingEffort?: string
}

export interface AgentRecord {
  id: string
  name: string
  backend: string
  /**
   * The Harness this agent runs on (harnesses.id). The vendor above, the ACP
   * command, the model list and every capability bit are DERIVED from that row
   * by the server; this id is the agent's only AI-side field.
   */
  harnessId?: string
  command?: string
  specialty?: string
  models?: Array<{ id: string; name: string; default: boolean; price?: ModelPrice; credits?: string; provider?: string; providerId?: number }>
  preferredModel?: string
  /** 委派模型：子任务可以换用的模型，每条带一段「什么情况下用它」。 */
  delegationModels?: DelegationModel[]
  thinkingEffort?: string
  thinkingEffortLevels?: string[]
  preferredThinkingEffort?: string
  preferredMode?: string
  /**
   * Configured DEFAULT values among the agent's own config options for its
   * DEFAULT model (configId → value). Flattened by the server because the
   * settings page configures exactly that model (issue #746).
   */
  defaultModelConfigOptions?: Record<string, string>
  /**
   * Per-model DEFAULT values among the agent's own config options (model id →
   * configId → value). The session drawer's star button reads/writes the entry
   * for the model that session runs; the settings page uses the flattened
   * default-model view above.
   */
  preferredConfigOptions?: Record<string, Record<string, string>>
  acpCommand?: string
  acpAvailableModes?: Array<{ id: string; name: string }>
  transport?: string
  customSystemPrompt?: string
  /** Raw SVG string or an uploaded `data:image/...` URI; empty = built-in brand icon. */
  avatar?: string
  /** Which DiceBear style / seed produced `avatar` (empty for uploads/legacy). */
  avatarStyle?: string
  avatarSeed?: string
  canRefreshModels?: boolean
  /**
   * This agent's backend can start an in-app QR sign-in (BackendSpec.QRLoginCmd),
   * so an auth failure can offer "scan to sign in" instead of only a terminal
   * command. Computed by the server from the backend registry.
   */
  supportsQRLogin?: boolean
  /**
   * Backend-declared, user-facing sign-in instruction (e.g. "运行 claude 登录").
   * Empty when the backend needs no sign-in. The client renders this verbatim
   * and must not keep its own backend-id → hint table.
   */
  loginHint?: string
  /**
   * Backend-declared sign-in COMMAND (e.g. "cmdc login"), the structured twin
   * of `loginHint`. The failure banner offers "run in terminal" from it instead
   * of scraping the command out of the prose.
   */
  loginCmd?: string
  /**
   * A capability probe is running for this agent right now, so its model / mode
   * / thinking lists are on their way.
   *
   * This is what the chat surface's waiting mask is keyed on. It is NOT "has
   * this agent ever been asked": an agent that has never been asked but is not
   * being asked right now (any EXISTING session) must render as a normal session
   * instead of a mask that waits for a sync nobody started.
   */
  modelsSyncing?: boolean
  /**
   * Why the most recent sync FAILED, verbatim from the agent (many name the exact
   * login command to run). Empty when the last attempt succeeded or none ran.
   *
   * Shown when a wait ends badly — a mask that just vanished left the user with
   * an empty model picker and no explanation.
   */
  modelsSyncError?: string
  /**
   * Which attempt `modelsSyncError` belongs to (incremented on every probe
   * start). The failure notice keys its "already dismissed" memory on this, so
   * an identical message from a NEW attempt is shown again instead of being
   * swallowed as "I already closed that one".
   */
  modelsSyncAttempt?: number
  /**
   * Whether this agent's backend has a registry spec, i.e. whether auto-discovery
   * owns its `acp_command` (rewritten on every rescan/startup). The settings UI
   * uses it to decide whether the command field is editable; the server applies
   * the same predicate when it refuses the PATCH.
   */
  backendHasSpec?: boolean
  /**
   * Whether this agent's tools are ClawBench's own (the built-in backend) rather
   * than an external CLI's. The server computes it so the UI never matches on a
   * backend id: when true, the CLI command, install command, MCP section and
   * skills section are meaningless and must be hidden, and the tool-grant editor
   * takes their place.
   */
  builtinBackend?: boolean
  /** Tool grant (built-in backend only). Zero value grants nothing. */
  toolPolicy?: ToolPolicy
  /**
   * Per-agent skill checklist: names explicitly ticked (skillAllow) and
   * explicitly unticked (skillUnpicked). Names in neither follow the default
   * table (built-in, self-improvement, app-provided and user-added skills on; scanned
   * ones off). The agent's own native skills never need an entry.
   */
  skillAllow?: string[]
  skillUnpicked?: string[]
  /**
   * Per-agent knowledge-base checklist: collection ids explicitly ticked and
   * explicitly unticked. An id in neither list follows the default table
   * (ticked), so a knowledge base added later reaches every agent.
   */
  kbCollections?: { picked?: number[]; unpicked?: number[] }
  /**
   * Per-agent MCP checklist: picked / unpicked names.
   */
  mcpServers?: {
    picked?: string[]
    unpicked?: string[]
  }
  /**
   * Do not inject the project's AGENTS.md / CLAUDE.md into this agent's system
   * prompt (built-in backend only). Absent / false means "inject".
   */
  skipProjectContext?: boolean
  supportsMidTurn?: boolean
  /**
   * The four facts below are per-backend MCP / session-list quirks the server
   * computes from the backend's own spec (see model.BackendSpec). They used to
   * live in the UI as hard-coded lists of backend ids.
   *
   * `mcpUnsupportedBackend`: the probe measured this backend accepting
   * `mcpServers` and ignoring it entirely.
   */
  mcpUnsupportedBackend?: boolean
  /** An `sse` MCP server fails session/new outright on this backend. */
  mcpRejectsSse?: boolean
  /** Injected MCP servers attach AFTER session/new, so a tool may lag briefly. */
  mcpAttachesAsync?: boolean
  /** The on-disk session list holds untitled placeholders the CLI would hide. */
  listSessionsOmitsEmptyTitle?: boolean
  autoApprove?: boolean
  /** Hidden from every new-entry picker (new session / task / group member). */
  disabled?: boolean
  /** Manual display order (lower first); the server returns the list already sorted by it. */
  sortOrder?: number
  /**
   * When set, the agent is scoped to that project id and is visible only there.
   * Absent/null means global (visible in every project). The backend already
   * filters /api/agents by the current project cookie, so the list the client
   * receives contains only agents visible here.
   */
  projectId?: number
  /** Model-provider binding (providers.id); absent/null = use the CLI's own config. */
  providerId?: number | null
  /** Protocols this agent's backend can be pointed at (empty = cannot take a provider). */
  providerProtocols?: string[]
  /** Backend takes only a credential (no endpoint slot): any provider without
   *  a base_url is a valid binding even though providerProtocols is empty. */
  providerKeyOnly?: boolean
  /** Three-way model-source capability of this agent's backend. */
  modelSources?: { login: boolean; custom: boolean; official: boolean }
  /** User-facing name of the vendor token, e.g. "CodeBuddy 官方 Token". */
  officialTokenName?: string
  /** Provider protocol an official-token row is stored under. */
  officialTokenProtocol?: string
  /** True when the provider is applied by editing the CLI's config file (needs consent). */
  providerConfigBackend?: boolean
  /** True when the backend gets a private config DIRECTORY per agent instead of
   *  one shared file (needs its own consent wording). */
  providerConfigDirBackend?: boolean
  /** File (or file list) a binding would write, shown in the consent dialog. */
  providerConfigPath?: string
  /**
   * Catalogue models shown while the backend has not reported its own list
   * (ACP before the first session). Configuration only — the turn keeps letting
   * the agent pick until ACP confirms.
   */
  catalogModels?: Array<{ id: string; name: string; default: boolean }>
  /**
   * The bound provider's curated models, already in the id form this backend
   * accepts. A subset of `models`; the settings picker uses it to group the list
   * by source so the user can tell where a model comes from.
   */
  providerModels?: Array<{ id: string; name: string; default: boolean }>
  /** Derived usage counts from GET /api/agents (not persisted). */
  sessionCount?: number
  taskCount?: number
  membershipCount?: number
  /**
   * The backend's built-in install command (same string GET /api/backends
   * reports), or empty when the backend has none. Drives the settings page's
   * one-click install, so both surfaces run the exact same command.
   */
  installCmd?: string
  /** Installed app that provides this agent; empty = ordinary agent. */
  sourceApp?: string
  /** The agent's key inside that app's manifest. */
  sourceKey?: string
}

const agents = ref<AgentRecord[]>([])
const defaultAgentId = ref('')
let loadPromise: Promise<void> | null = null

// Agents that may be chosen at a NEW-entry point (new session / new task /
// group member add). Disabled agents are filtered out here so every picker
// (AgentSelectorDrawer) hides them from one place. Existing sessions/tasks
// keep their disabled agent — this only gates creation.
//
// A built-in agent with no usable model is hidden as well: its models come
// from the model providers the user configured, so with none configured it can
// not run a turn and picking it would only produce a dead session. Other
// backends keep their old behaviour — an ACP agent whose list has not been
// reported yet is "unknown", not "unusable".
const selectableAgents = computed(() =>
  agents.value.filter(a => !a.disabled && !(a.builtinBackend && !hasUsableModel(a))),
)

/** Whether the picker can offer at least one model for this agent. */
function hasUsableModel(a: AgentRecord): boolean {
  return (a.models?.length ?? 0) > 0
    || (a.catalogModels?.length ?? 0) > 0
    || (a.providerModels?.length ?? 0) > 0
}

// Whether the agent list has been fetched successfully. The list starts empty,
// so "id not in list" is ambiguous between "not loaded yet" and "deleted" —
// only the latter may be reported as missing (same rule as useTaskTab's
// tasksLoaded). A view that gates on an agent looked up from this list keys its
// "agent no longer exists" fallback on this flag.
const agentsLoaded = ref(false)

// Cached ACP states from /api/agents — used by createSession to restore
// mode/thinking/command chips after clearing state for a new session.
// Without this cache, chips only reappear after the first message triggers
// an SSE mode_update event, even though the data is already in memory.
let acpStatesCache: Record<string, Record<string, unknown>> = {}

// Type for nested ACP state access (used by loadAgents and populateACPStateFromCache)
export interface AcpState {
  modeState?: { availableModes?: Array<{ id: string; name: string; level?: string }>; currentModeId?: string }
  thinkingEffortState?: { availableLevels?: Array<{ id: string; name: string; level?: string }>; currentId?: string }
  commands?: Array<{ name: string; description: string; inputHint?: string }>
  modelListState?: {
    models?: Array<{ id: string; name: string; price?: ModelPrice; credits?: string; provider?: string; providerId?: number }>
    resolvedModels?: Array<{ id: string; name: string; default: boolean; price?: ModelPrice; credits?: string; provider?: string; providerId?: number }>
    currentModelId?: string
  }
  planState?: { entries?: Array<Record<string, unknown>> }
  loadSession?: boolean
  listSessions?: boolean
  /** Probe-confirmed: the agent's own session/fork works. */
  forkSession?: boolean
  /** Whether the fork probe has answered (distinguishes false from "not measured"). */
  forkSessionProbed?: boolean
  /** Probe-confirmed: the agent's session/delete works. */
  deleteSession?: boolean
  deleteSessionProbed?: boolean
  /** MCP transports the agent accepts. stdio is mandatory and not advertised. */
  mcpHTTP?: boolean
  mcpSSE?: boolean
  /** Agent-declared generic options for the agent's default model (issue #746). */
  configOptions?: Array<{
    configId: string
    name?: string
    description?: string
    category?: string
    type?: string
    currentValueId?: string
    values?: Array<{ id: string; name?: string; description?: string }>
  }>
}

/** Reset all module-level singleton refs — used by SPA hot project switch. */
export function resetAgents(): void {
    agents.value = []
    defaultAgentId.value = ''
    acpStatesCache = {}
    loadPromise = null
    // Invalidate any read already in flight: after a project switch its answer
    // describes the OLD project, and without this bump it would be applied when
    // no follow-up load runs (the counter alone only protects overlapping reads).
    agentsRequestSeq++
    agentsLoaded.value = false
    _updateAvailableModes = null
    _updateAvailableThinkingEfforts = null
    _updateCommandState = null
    _currentAgentId = null
    // _reconcileModelSelection is deliberately NOT cleared: it is a pure
    // function that no-ops unless the agent matches the current session, and
    // the updaters are registered once at module evaluation time — clearing it
    // here would disable model reconciliation for the rest of the SPA session
    // after a project switch.
}

// Monotonic counter for in-flight /api/agents reads.
//
// `force` deliberately bypasses loadPromise, so a probe's start/finish broadcasts
// can have TWO requests in flight at once. Without this guard the responses are
// applied in ARRIVAL order, and a stale `modelsSyncing: true` landing after the
// fresh `false` leaves the waiting mask up until its fallback timer expires —
// the exact "stuck on syncing" symptom the mask must never produce.
let agentsRequestSeq = 0

async function loadAgents(force = false): Promise<void> {
    if (!force && agents.value.length > 0) return // already loaded
    if (!force && loadPromise) return loadPromise  // load in progress
    const seq = ++agentsRequestSeq

    loadPromise = (async () => {
        try {
            const data = await apiGet<{ agents: AgentRecord[]; defaultAgent?: string; acpStates?: Record<string, Record<string, unknown>> }>('/api/agents')
            // A newer read has already landed (or been started) — applying this
            // one would regress the record to an older snapshot.
            if (seq !== agentsRequestSeq) return
            // The backend resolves the model list (discovery order/names with
            // ACP membership applied). The client renders what it is given and
            // keeps no baseline of its own.
            agents.value = data.agents || []
            // The list is now authoritative: an id absent from it is genuinely
            // gone, not merely unloaded. Views that gate on a looked-up agent
            // use this to tell "deleted" apart from "not fetched yet".
            agentsLoaded.value = true
            if (data.defaultAgent) {
                defaultAgentId.value = data.defaultAgent
            }
            // Cache acpStates for later use (e.g. createSession needs to
            // restore mode chips without re-fetching /api/agents).
            if (data.acpStates) {
                acpStatesCache = data.acpStates
            }
            // Populate ACP mode/thinking/commands state from the agents response.
            // Only populate for the CURRENT session's agent to avoid showing
            // ACP features (mode chips, slash commands) when the user switches
            // to a non-ACP backend. Other agents' ACP state will be loaded
            // when the user switches sessions (via /api/ai/chat REST response
            // or SSE events).
            const activeAgentId = _currentAgentId?.value || ''
            if (data.acpStates) {
                const activeState = activeAgentId ? data.acpStates[activeAgentId] as AcpState : null
                if (activeState) {
                    // Only update available modes/levels — currentModeId and
                    // currentThinkingEffort are managed by user action + DB,
                    // not by agent cache (which reflects the agent's runtime
                    // state, not the user's selection).
                    if (activeState.modeState?.availableModes && activeState.modeState.availableModes.length > 0) {
                        _updateAvailableModes?.(activeState.modeState.availableModes)
                    }
                    if (activeState.thinkingEffortState?.availableLevels && activeState.thinkingEffortState.availableLevels.length > 0) {
                        _updateAvailableThinkingEfforts?.(activeState.thinkingEffortState.availableLevels)
                    } else {
                        // Fallback: agent config (e.g. OpenCode/Kimi ACP don't expose thought_level)
                        const agentLevels = getAgentThinkingEffortLevels(activeAgentId)
                        if (agentLevels.length > 0) {
                            _updateAvailableThinkingEfforts?.(agentLevels.map((id: string) => ({ id, name: id })))
                        }
                    }
                    if (Array.isArray(activeState.commands) && activeState.commands.length > 0) {
                        _updateCommandState?.(activeState.commands)
                    }
                    // When ACP provides a model list, override agent.models
                    // so the frontend SessionDrawer shows ACP models.
                    // The backend resolves the CLI and ACP lists before sending
                    // them, so apply the resolved list when present.
                    const ml = activeState.modelListState
                    if (ml?.resolvedModels && ml.resolvedModels.length > 0) {
                        applyResolvedModelList(activeAgentId, ml.resolvedModels)
                    } else if (ml?.models && ml.models.length > 0) {
                        updateACPModelList(activeAgentId, ml.models, ml.currentModelId)
                    }
                    if (activeState.planState?.entries && activeState.planState.entries.length > 0) {
                        updatePlanEntries(activeState.planState.entries as unknown as import('@/composables/usePlanProgress').PlanEntry[])
                    }
                    // NOTE: Usage state is NOT restored from agent-level cache.
                    // Usage is per-session data — the agent-level cache reflects
                    // the last session that emitted a UsageUpdate, which may be
                    // a different session. Restoring it would flash stale progress
                    // on session switch. Usage comes from per-session sources only
                    // (SSE usage_update, REST chat response, createSession reset).
                }
            }
            // The list just replaced above is authoritative for membership: a
            // model the agent no longer offers must not keep the chip (or the
            // next request) on a dead id. This is the `agents_updated` /
            // reconnect path; a manual refresh calls the same updater from
            // applyRefreshedModelList.
            if (activeAgentId) _reconcileModelSelection?.(activeAgentId)
        } catch (err: unknown) {
            appLog.e(TAG, 'Failed to load agents:', err)
        } finally {
            loadPromise = null
        }
    })()
    return loadPromise
}

// 模型发现在后台异步跑，完成时服务端广播 agents_updated。此时前端可能已经
// 用空模型列表渲染过选择器，需要强制重拉一次。与 useMessageClusters 一样
// 在模块级注册，全应用生命周期只注册一次。
//
// 方向是 useAgents → useGlobalEvents：反过来会让 useGlobalEvents 依赖
// useAgents，而它已被大量模块引用，风险更高。
//
// 这条边会闭合一个既有的静态环：
//   useAgents → useGlobalEvents → useNotification → useSettingsConfig → useAgents
// 若用静态 import + 模块体里同步调用 useGlobalEvents()，则当 useGlobalEvents
// 先于 useAgents 求值（任何直接 import useGlobalEvents 的模块作为入口时都会
// 如此，例如 useMessageClusters）就会命中 TDZ：
//   ReferenceError: Cannot access 'connected' before initialization
// （queueMicrotask 也不行——模块加载在模块之间会让出微任务队列，回调仍可能
// 在 useGlobalEvents 求值到一半时触发。）
// 因此改用动态 import：它的 promise 按规范在目标模块求值完成后才 resolve，
// 天然规避该环。注册时机仍远早于任何 WS 事件（WS 在 app 挂载后才连接）。
// catch 同时兜住两种失败：动态 chunk 加载失败，以及测试里常见的
// useGlobalEvents 部分 mock（只提供 wsStatus 没有 onEvent）。
void import('@/composables/useGlobalEvents')
    .then(({ useGlobalEvents }) => {
        useGlobalEvents().onEvent((event: string) => {
            if (event !== 'agents_updated') return
            void loadAgents(true)
        })
    })
    .catch((err: unknown) => {
        appLog.e(TAG, 'Failed to register agents_updated listener:', err)
    })

// Fallback for the broadcast above: the dynamic import (or a partial
// useGlobalEvents mock) can fail, and the reload must not depend on a single
// subscription. The same signal that re-syncs other stale state — a WS
// reconnect — also re-pulls the agent list, so a missed `agents_updated` costs
// one reconnect at worst instead of a manual rescan. A plain `focus` is
// deliberately NOT used: it fires constantly and `loadAgents` has no staleness
// check of its own, so it would re-fetch on every window focus.
//
// Registered at module scope (the app-lifetime singleton pattern used by
// usePwaInstall): no teardown, and it also runs in the share.html bundle, where
// nothing dispatches the event — harmless, just not app-only.
window.addEventListener('clawbench-reconnect', () => {
    void loadAgents(true)
})

function getAgentBackend(agentId: string): string {
    const agent = agents.value.find(a => a.id === agentId)
    return agent?.backend || ''
}

/** Get an agent's custom avatar SVG string. Returns '' when unset (use built-in icon). */
export function getAgentAvatar(agentId: string): string {
    const agent = agents.value.find(a => a.id === agentId)
    return agent?.avatar || ''
}

function getAgentName(agentId: string): string {
    const agent = agents.value.find(a => a.id === agentId)
    return agent ? agent.name : (agentId || gt('agents.defaultAssistant'))
}

function isDefaultAgent(agentId: string): boolean {
    return agentId === defaultAgentId.value
}

/** Get the default model ID for an agent. Priority: preferredModel > first model with default:true > first in list. */
function getDefaultModelId(agentId: string): string {
    const agent = agents.value.find(a => a.id === agentId)
    if (!agent) return ''
    // An explicit preference is a pin: it wins even when the list does not
    // advertise it (enterprise catalogue / BYOK — see pickDefaultModelId).
    return pickDefaultModelId(agent.models || [], agent.preferredModel || '')
}

/** Get the models list for an agent. */
function getAgentModels(agentId: string): { id: string; name: string; default: boolean; price?: ModelPrice; credits?: string; provider?: string; providerId?: number }[] {
    const agent = agents.value.find(a => a.id === agentId)
    return agent?.models || []
}

/** Check if an agent has multiple models (show model switcher chip). */
function isMultiModel(agentId: string): boolean {
    const agent = agents.value.find(a => a.id === agentId)
    return (agent?.models?.length || 0) > 1
}

/** Get the raw agent object by id. Returns undefined if not found. */
function getAgent(agentId: string) {
    return agents.value.find(a => a.id === agentId)
}

/**
 * Get the display name of an agent's default model.
 * Returns the model name, or the modelId itself if the model is not found.
 */
function getAgentDefaultModelName(agentId: string): string {
    const modelId = getDefaultModelId(agentId)
    const models = getAgentModels(agentId)
    const model = models.find(m => m.id === modelId)
    return model?.name || modelId
}

/**
 * Build the header title string for an agent.
 *
 * Returns '' for an unknown/absent agent rather than a placeholder ("AI 对话"):
 * the chat title bar now shows a skeleton while a session switch is in flight
 * and otherwise renders nothing, so a fallback string would only flash during
 * the switch. Callers gate on the empty result (App.vue renders the agent line
 * only when `currentAgentId` is set).
 */
function agentHeaderTitle(agentId: string): string {
    const agent = getAgent(agentId)
    if (agent) return agent.name
    return agentId ? getAgentName(agentId) : ''
}

/**
 * Sync modelId and modelName from an agent's default model.
 * Returns { modelId, modelName } so callers can assign to their refs.
 */
function syncModelFromAgent(agentId: string): { modelId: string; modelName: string } {
    const modelId = getDefaultModelId(agentId)
    const models = getAgentModels(agentId)
    const model = models.find(m => m.id === modelId)
    return { modelId, modelName: model?.name || modelId }
}

/** Get a specific model by id for an agent. Returns undefined if not found. */
function getAgentModel(agentId: string, modelId: string) {
    const models = getAgentModels(agentId)
    return models.find(m => m.id === modelId)
}

/**
 * Resolve a session's model selection against the agent's CURRENT list.
 *
 * The single place that decides what the chip shows and what the next request
 * carries:
 *  - a candidate the list still offers wins (its display name is refreshed);
 *  - an explicit agent-level preference is a PIN and survives a populated list
 *    that does not advertise it (enterprise catalogue / BYOK);
 *  - a candidate a POPULATED list no longer offers is retired — fall back to
 *    the agent's default so the UI never claims a model the runtime cannot
 *    run (ACP would silently keep its own model, CLI would get a dead id);
 *  - an EMPTY list means "not discovered yet", so the candidate is kept
 *    verbatim rather than being rewritten on no evidence.
 *
 * `retired` reports that a non-empty candidate was dropped, which is what
 * makes this usable for both initial load and post-refresh reconciliation.
 */
function resolveModelSelection(agentId: string, candidateId: string): { modelId: string; modelName: string; retired: boolean } {
    const agent = agents.value.find(a => a.id === agentId)
    const models = agent?.models || []
    return resolveModelSelectionFromList(
        models,
        agent?.preferredModel || '',
        candidateId,
        // The registry may know an id's display name even when the list has not
        // been discovered yet (empty list keeps the candidate).
        (id) => getAgentModel(agentId, id)?.name,
    )
}

/** Get the thinking effort levels for an agent. Returns [] for unsupported backends. */
export function getAgentThinkingEffortLevels(agentId: string): string[] {
    const agent = agents.value.find(a => a.id === agentId)
    return agent?.thinkingEffortLevels || []
}

/** Get thinking effort levels including ACP-reported levels for ACP agents. */
export function getAgentThinkingEffortLevelsIncludingACP(agentId: string): string[] {
    const agent = agents.value.find(a => a.id === agentId)
    if (!agent) return []
    // For ACP-transport agents, prefer ACP-reported levels
    if (agent.transport === 'acp-stdio') {
        const state = acpStatesCache[agentId] as AcpState | undefined
        const acpLevels = state?.thinkingEffortState?.availableLevels?.map(l => l.id)
        if (acpLevels && acpLevels.length > 0) return acpLevels
    }
    return agent.thinkingEffortLevels || []
}

/** Check if an agent supports session resume (LoadSession capability). */
export function agentCanResume(agentId: string): boolean {
    const state = acpStatesCache[agentId] as AcpState | undefined
    return !!state?.loadSession
}

/**
 * Raw ACP capability snapshot for an agent (null when the backend has not
 * reported one, e.g. the built-in agent). The capabilities view renders this
 * as-is; callers must not infer support from an absent field.
 */
export function getAgentAcpState(agentId: string): AcpState | null {
    return (acpStatesCache[agentId] as AcpState | undefined) ?? null
}

/** Check if an agent supports thinking effort selection (has levels defined). */
function hasThinkingEffortLevels(agentId: string): boolean {
    return getAgentThinkingEffortLevels(agentId).length > 0
}

/** Get the effective thinking effort for interactive sessions (preferred > agent default). */
function getEffectiveThinkingEffort(agentId: string): string {
    const agent = agents.value.find(a => a.id === agentId)
    return agent?.preferredThinkingEffort || agent?.thinkingEffort || ''
}

/**
 * Get the effort to pre-select for one agent (issue #552).
 *
 * This is the agent's configured DEFAULT only (preferredThinkingEffort >
 * thinkingEffort). A level chosen inside one conversation is NOT part of it:
 * that pick belongs to its own session and is restored from that session's
 * state, never from the agent — otherwise every other conversation on the same
 * model would show it.
 */
function getEffectiveThinkingEffortForModel(agentId: string, _modelId?: string): string {
    const agent = agents.value.find(a => a.id === agentId)
    if (!agent) return ''
    return agent.preferredThinkingEffort || agent.thinkingEffort || ''
}

/** Get the effective mode ID for an agent. Priority: preferredMode > empty. */
function getEffectiveModeId(agentId: string): string {
    const agent = agents.value.find(a => a.id === agentId)
    return agent?.preferredMode || ''
}

/**
 * The mode options the server reported for an agent.
 *
 * Read from the same acpStates cache the chat drawer uses, so a built-in agent
 * (whose modes are fixed by the build) and an ACP agent (which advertises them
 * at session/new) reach the settings picker the same way.
 */
function getAgentAvailableModes(agentId: string): Array<{ id: string; name: string; level?: string }> {
    const state = acpStatesCache[agentId] as AcpState | undefined
    return state?.modeState?.availableModes || []
}

/**
 * The agent-declared generic config options (codex's "Fast mode") for an
 * agent's DEFAULT model — what the settings page configures (issue #746).
 *
 * Read from the same acpStates cache as the modes, so the picker is driven by
 * what the agent actually reported rather than by a hardcoded list.
 */
function getAgentAvailableConfigOptions(agentId: string): NonNullable<AcpState['configOptions']> {
    const state = acpStatesCache[agentId] as AcpState | undefined
    return state?.configOptions || []
}

/** Whether an agent runs on the in-process backend. */
function isBuiltinAgent(agentId: string): boolean {
    return agents.value.find(a => a.id === agentId)?.builtinBackend === true
}

/** Check if an agent has a preferred mode configured. */
function hasPreferredMode(agentId: string): boolean {
    return getEffectiveModeId(agentId) !== ''
}

/** Update a single field on an agent in the reactive store (for immediate UI feedback after PATCH). */
function updateAgentField(agentId: string, field: string, value: unknown): void {
    const agent = agents.value.find(a => a.id === agentId)
    if (agent) {
        (agent as unknown as Record<string, unknown>)[field] = value
    }
}

/** Set the global default agent via PATCH /api/config. Takes effect immediately (hot-reload). */
async function setDefaultAgent(agentId: string): Promise<void> {
    await apiPatch('/api/config', { default_agent: agentId })
    defaultAgentId.value = agentId
}

/**
 * Apply an ACP model list update pushed over the WebSocket.
 *
 * The backend sends the already-resolved list (`resolvedModels`), so this is a
 * plain assignment. Previously the client held a separate baseline and merged
 * the two lists itself, which needed a tier-alias pass for claude-style agents.
 *
 * Falls back to the raw ACP list when the backend could not resolve it (no CLI
 * list available at emit time) — better to show the ACP list alone than nothing.
 */
export function updateACPModelList(agentId: string, models: Array<{ id: string; name: string; price?: ModelPrice; credits?: string; provider?: string; providerId?: number }>, currentModelId?: string): void {
    const agent = agents.value.find(a => a.id === agentId)
    if (!agent) return
    if (models.length === 0) return

    // Spread first: `price` is backend-derived and must survive every list
    // rebuild, otherwise the tag disappears until the next /api/agents fetch.
    agent.models = models.map(m => ({ ...m, default: m.id === currentModelId }))
    // An empty currentModelId means no session context; the backend's resolved
    // list already carries the default flag, so only override when we know it.
    if (currentModelId) {
        for (const m of agent.models) m.default = m.id === currentModelId
    } else if (!agent.models.some(m => m.default)) {
        agent.models[0].default = true
    }
}

/**
 * Apply a backend-resolved model list.
 *
 * The backend already applied ACP membership over the discovered skeleton, so
 * the client only assigns.
 */
export function applyResolvedModelList(
    agentId: string,
    resolved: Array<{ id: string; name: string; default: boolean; price?: ModelPrice; credits?: string; provider?: string; providerId?: number }>,
): void {
    const agent = agents.value.find(a => a.id === agentId)
    if (!agent) return
    agent.models = resolved.map(m => ({ ...m }))
}

/**
 * Restore the agent's model list from the cached ACP state.
 *
 * Either applies the ACP-reported (resolved) list or clears the list entirely:
 * the discovered list is a guess until the ACP agent has reported its own
 * models (ACP has no client-side default-model concept).
 *
 * A BUILT-IN (in-process) agent is never cleared. It has no handshake to wait
 * for, so "no ACP state" is not "not reported yet" — its list comes from the
 * provider the user bound, and the backend already resolved it into
 * agent.models. Clearing it here emptied the picker and dropped the chip to
 * "Default" the moment the user switched away from and back to that agent.
 *
 * Returns true when an ACP-reported list was applied, false when the list was
 * cleared because the agent has not reported models yet.
 */
export function restoreACPModelView(agentId: string): boolean {
    const agent = agents.value.find(a => a.id === agentId)
    if (!agent) return false
    const state = acpStatesCache[agentId] as AcpState | undefined
    const ml = state?.modelListState
    if (ml?.resolvedModels && ml.resolvedModels.length > 0) {
        applyResolvedModelList(agentId, ml.resolvedModels)
        return true
    }
    if (ml?.models && ml.models.length > 0) {
        updateACPModelList(agentId, ml.models, ml.currentModelId)
        return true
    }
    if (agent.builtinBackend === true) {
        // Keep whatever /api/agents gave us: for this agent that IS the
        // authoritative list, and there is no later event that would bring it
        // back into this cached view.
        return (agent.models?.length || 0) > 0
    }
    // No ACP-reported models: an empty list is the honest answer, and it keeps
    // the send path from shipping a CLI model as the session's selection.
    agent.models = []
    return false
}

/**
 * Apply the result of a manual "refresh models".
 *
 * The backend persists the newly discovered list and answers with the resolved
 * list GET /api/agents reports, so the client only assigns.
 */
export function applyRefreshedModelList(
    agentId: string,
    resolved: Array<{ id: string; name: string; default?: boolean; price?: ModelPrice }>,
): void {
    const agent = agents.value.find(a => a.id === agentId)
    if (!agent) return
    // Spread keeps the backend-supplied `price`; a refresh is also the moment
    // the catalog-derived tag is most likely to have changed.
    agent.models = resolved.map(m => ({ ...m, default: !!m.default }))
    // A refresh is authoritative for membership: if the session's model is no
    // longer in the new list, the chip must move to the new default now rather
    // than keep displaying a model that cannot run.
    _reconcileModelSelection?.(agentId)
}

/** Check if an agent supports model refresh (has canRefreshModels from backend). */
function canRefreshModels(agentId: string): boolean {
    const agent = agents.value.find(a => a.id === agentId)
    return !!agent?.canRefreshModels
}

/**
 * Whether this agent's backend can sign in from inside the app (a QR the user
 * scans). Used to offer the scan action wherever an auth failure is explained;
 * the server computes it from the backend registry so the client never matches
 * on a backend id.
 */
function supportsQRLogin(agentId: string): boolean {
    const agent = agents.value.find(a => a.id === agentId)
    return !!agent?.supportsQRLogin
}

/** The backend-declared sign-in instruction for this agent, or ''. */
function agentLoginHint(agentId: string): string {
    if (!agentId) return ''
    const agent = agents.value.find(a => a.id === agentId)
    return agent?.loginHint || ''
}

/** The backend-declared sign-in command for this agent (e.g. "cmdc login"), or ''. */
function agentLoginCmd(agentId: string): string {
    if (!agentId) return ''
    const agent = agents.value.find(a => a.id === agentId)
    return agent?.loginCmd || ''
}

/**
 * Whether this agent is being synced RIGHT NOW — a capability probe is running
 * and its model / mode / thinking lists have not arrived yet
 * (see AgentRecord.modelsSyncing).
 *
 * While true the chat surface shows its waiting mask and locks the input. It is
 * deliberately NOT keyed on "never asked": opening an EXISTING session starts
 * no probe, so that condition would put a "syncing…" mask in front of a session
 * where nothing is syncing, and the user would sit out the timer for no reason.
 *
 * The mask lifts by itself: the server emits agents_updated when the probe
 * starts and when it finishes, and loadAgents re-reads the record each time.
 */
function isAgentModelInitPending(agentId: string): boolean {
    if (!agentId) return false
    const agent = agents.value.find(a => a.id === agentId)
    return !!agent?.modelsSyncing
}

/**
 * The reason this agent's last model sync failed, or '' when it succeeded (or
 * has not run).
 *
 * Paired with isAgentModelInitPending: that one says "a sync is running", this
 * one says "the last one ended badly and here is why". A surface that only
 * watched the first would let the wait vanish without a word, leaving an empty
 * model picker and no explanation.
 */
function agentModelSyncError(agentId: string): string {
    if (!agentId) return ''
    const agent = agents.value.find(a => a.id === agentId)
    return agent?.modelsSyncError || ''
}

/**
 * Which attempt the last failure belongs to. Paired with agentModelSyncError:
 * the message alone cannot tell a retry from the attempt the user already
 * dismissed, because auth errors are usually byte-identical.
 */
function agentModelSyncAttempt(agentId: string): number {
    if (!agentId) return 0
    const agent = agents.value.find(a => a.id === agentId)
    return agent?.modelsSyncAttempt || 0
}

/**
 * Whether a manual "refresh all" can produce anything for this agent.
 *
 * Mirrors the backend's strategy split exactly (see agentUsesACP in
 * internal/handler/agent.go): an agent with an ACP command is asked directly —
 * its models/modes/thinking levels/slash commands come from its own session
 * handshake, so a backend with no model source (canRefreshModels === false) is
 * still perfectly refreshable. Only the in-process agent re-runs discovery.
 *
 * Gating on canRefreshModels alone hid the button exactly where refreshing
 * matters most.
 */
function canRefreshAgentState(agentId: string): boolean {
    if (supportsACP(agentId)) return true
    return canRefreshModels(agentId)
}

/**
 * Check if an agent runs over ACP (it has an acpCommand). Every backend except
 * the in-process built-in agent does.
 */
function supportsACP(agentId: string): boolean {
    const agent = agents.value.find(a => a.id === agentId)
    return !!agent?.acpCommand
}

/**
 * Check if an agent's backend can inject a message into a turn that is ALREADY
 * RUNNING (rather than queueing it for the next one).
 *
 * Drives the queued bubble's action label: true → "insert into the current
 * reply"; false → "interrupt and send" (stop this turn, run the message next).
 * Falls back to false for legacy agents that do not report the flag, so the
 * safer "interrupt" affordance is shown when in doubt.
 */
function supportsMidTurn(agentId: string): boolean {
    const agent = agents.value.find(a => a.id === agentId)
    return agent?.supportsMidTurn === true
}

/** Invalidate the ACP state cache for an agent so next access force-refreshes. */
export function invalidateACPStateCache(agentId: string): void {
    delete acpStatesCache[agentId]
}

/**
 * Apply the ACP half of a manual "refresh all" (see applyRefreshedModelList).
 *
 * An ACP refresh asks the AGENT, so it returns not just models but also the mode
 * and thinking-level lists and the slash commands it currently offers. Those must
 * land in the same places a live `mode_update` / `thinking_effort_update` /
 * `commands_update` event would put them, otherwise the drawer's other tabs and
 * the `/` menu keep showing the pre-refresh lists until the next turn.
 *
 * Only AVAILABLE lists are touched — never the current selection. The current
 * mode/effort/model belong to the user (or the DB), and a refresh must not move
 * the chip the way an agent-reported default would.
 *
 * Applies to the CURRENT agent only: the identity refs are global singletons, so
 * pushing another agent's lists into them would relabel the open session's chips.
 */
export function applyRefreshedACPState(agentId: string, state: unknown): void {
    const st = state as AcpState | undefined
    if (!st || !agentId) return
    // Keep the cache in step so populateACPStateFromCache (new session) sees the
    // refreshed lists instead of the stale snapshot.
    const cached = acpStatesCache[agentId]
    acpStatesCache[agentId] = { ...(cached || {}), ...(st as Record<string, unknown>) }

    if (_currentAgentId?.value !== agentId) return

    if (st.modeState?.availableModes && st.modeState.availableModes.length > 0) {
        _updateAvailableModes?.(st.modeState.availableModes)
    }
    if (st.thinkingEffortState?.availableLevels && st.thinkingEffortState.availableLevels.length > 0) {
        _updateAvailableThinkingEfforts?.(st.thinkingEffortState.availableLevels)
    }
    if (Array.isArray(st.commands) && st.commands.length > 0) {
        _updateCommandState?.(st.commands)
    }
}

/**
 * Populate ACP state (mode, thinking, commands, model list) for the given
 * agent from the cached acpStates. Used by createSession after clearing
 * session-level state so that mode chips appear immediately on new sessions.
 */
export async function populateACPStateFromCache(agentId: string): Promise<void> {
    // If the cache doesn't have this agent's ACP state yet (e.g. pool was
    // empty on first loadAgents, but an ACP session has since been created),
    // force-refresh from the server before giving up.
    if (!acpStatesCache[agentId]) {
        await loadAgents(true)
    }
    const state = acpStatesCache[agentId] as AcpState | undefined
    if (!state) return
    // Only update available modes/levels — currentModeId and currentThinkingEffort
    // are managed by user action + DB, not by agent cache (which reflects the
    // agent's runtime state, not the user's selection).
    if (state.modeState?.availableModes && state.modeState.availableModes.length > 0) {
        _updateAvailableModes?.(state.modeState.availableModes)
    }
    if (state.thinkingEffortState?.availableLevels && state.thinkingEffortState.availableLevels.length > 0) {
        _updateAvailableThinkingEfforts?.(state.thinkingEffortState.availableLevels)
    } else {
        // Fallback: agent config (e.g. OpenCode/Kimi ACP don't expose thought_level)
        const agentLevels = getAgentThinkingEffortLevels(agentId)
        if (agentLevels.length > 0) {
            _updateAvailableThinkingEfforts?.(agentLevels.map((id: string) => ({ id, name: id })))
        }
    }
    if (Array.isArray(state.commands) && state.commands.length > 0) {
        _updateCommandState?.(state.commands as { name: string; description: string; inputHint?: string }[])
    }
    const ml = state.modelListState
    if (ml?.resolvedModels && ml.resolvedModels.length > 0) {
        applyResolvedModelList(agentId, ml.resolvedModels)
    } else if (ml?.models && ml.models.length > 0) {
        updateACPModelList(agentId, ml.models, ml.currentModelId)
    }
    if (state.planState?.entries && state.planState.entries.length > 0) {
        updatePlanEntries(state.planState.entries as unknown as import('@/composables/usePlanProgress').PlanEntry[])
    }
    // NOTE: Usage state is NOT restored from agent-level cache here.
    // Usage is per-session data — the agent-level cache reflects the last
    // session that emitted a UsageUpdate, which may be a different session.
    // Restoring it here would flash stale progress on session switch or
    // when sending a message in a new session. Usage state should only come
    // from per-session sources: SSE usage_update events, REST chat response,
    // or the explicit reset in createSession().
}

/**
 * Duplicate an agent by cloning its configuration with a new name.
 *
 * Returns the new agent's id (from the created agent the backend answers with)
 * so the caller can navigate to it — the settings panel switches to the copy's
 * config page right after duplicating.
 */
async function duplicateAgent(sourceId: string, newName: string): Promise<string> {
    const created = await apiPost<{ id?: string }>('/api/agents', { source_id: sourceId, name: newName })
    await loadAgents(true)
    return created?.id ?? ''
}

/**
 * Create a user-defined ACP agent (issue #557) from a spawn command.
 *
 * Returns the created agent's id so the settings panel can navigate to its
 * detail page, mirroring duplicateAgent. `backend` is not a parameter: the
 * server always stamps its own custom-ACP backend ID, because borrowing a
 * built-in one would let the discovery sync overwrite the command.
 */
async function createAcpAgent(name: string, acpCommand: string): Promise<string> {
    const created = await apiPost<{ id?: string }>('/api/agents', { name, acp_command: acpCommand })
    await loadAgents(true)
    return created?.id ?? ''
}

/**
 * Delete an agent by ID.
 *
 * Its conversations are NOT a blocker any more (issue #606): the backend hands
 * every 1:1 chat, group membership and scheduled task to the DEFAULT agent and
 * reports the counts. The only refusal is a live turn (409,
 * msgKey=AgentHasRunningSessions), re-thrown with its msgKey intact.
 */
async function deleteAgent(agentId: string): Promise<AgentDeleteResult> {
    const res = await apiDelete<AgentDeleteResult>('/api/agents', { body: { id: agentId } })
    await loadAgents(true)
    return res
}

/** What a deletion moved to the default agent (see DELETE /api/agents). */
export interface AgentDeleteResult {
    deleted: string
    sessions: number
    tasks: number
    groups: number
    replacementAgentId: string
    replacementName: string
}

/**
 * Rescan: re-probe every vendor CLI.
 *
 * The scan is a HARNESS action now (`POST /api/harnesses/rescan`) — it records
 * which AIs are on this machine and no longer creates agents. The agent list is
 * re-read afterwards because a scan can refresh the capability snapshot the
 * agents derive their model lists from.
 */
async function rescanAgents(): Promise<void> {
    await apiPost('/api/harnesses/rescan', {}, { timeoutMs: 60_000 })
    await loadAgents(true)
}

/**
 * Persist a manual agent order (settings → agents drag).
 *
 * The backend writes each agent's sort_order to its index and reorders the
 * in-memory list, so the order is global. We re-fetch rather than mirroring
 * locally: the shared `agents` array is consumed by every picker, and letting
 * the server be the single source keeps them all in step (same rationale as
 * patchAgentField's project_scope branch).
 */
async function reorderAgents(ids: string[]): Promise<void> {
    await apiPut('/api/agents/reorder', { ids })
    await loadAgents(true)
}

export function useAgents() {
    return {
        agents,
        // Agents eligible for a NEW entry point (disabled filtered out).
        selectableAgents,
        defaultAgentId,
        // True once the list has loaded successfully — callers use it to tell
        // "agent deleted" apart from "not fetched yet".
        agentsLoaded,
        loadAgents,
        getAgentBackend,
        getAgentName,
        getAgentAvatar,
        isDefaultAgent,
        getDefaultModelId,
        getAgentModels,
        isMultiModel,
        getAgent,
        getAgentModel,
        getAgentDefaultModelName,
        agentHeaderTitle,
        syncModelFromAgent,
        resolveModelSelection,
        getAgentThinkingEffortLevels,
        getAgentThinkingEffortLevelsIncludingACP,
        hasThinkingEffortLevels,
        getEffectiveThinkingEffort,
        getEffectiveThinkingEffortForModel,
        getEffectiveModeId,
        getAgentAvailableModes,
        getAgentAvailableConfigOptions,
        isBuiltinAgent,
        hasPreferredMode,
        updateAgentField,
        setDefaultAgent,
        canRefreshModels,
        supportsQRLogin,
        agentLoginHint,
        agentLoginCmd,
        canRefreshAgentState,
        isAgentModelInitPending,
        agentModelSyncError,
        agentModelSyncAttempt,
        agentCanResume,
        supportsACP,
        supportsMidTurn,
        invalidateACPStateCache,
        updateACPModelList,
        restoreACPModelView,
        applyRefreshedModelList,
        applyRefreshedACPState,
        populateACPStateFromCache,
        duplicateAgent,
        createAcpAgent,
        deleteAgent,
        rescanAgents,
        reorderAgents,
    }
}
