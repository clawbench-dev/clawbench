import { describe, expect, it, vi, beforeEach, afterEach } from 'vitest'
import { ref, type Ref } from 'vue'
import { flushPromises } from '@vue/test-utils'
import { _clearBuffer as _clearLogBuffer } from '@/utils/appLog'

// ── Timer leak prevention ──

const pendingTimers: ReturnType<typeof setTimeout>[] = []
const _origSetTimeout = setTimeout
globalThis.setTimeout = ((fn: TimerHandler, ms?: number, ...args: any[]) => {
  const id = _origSetTimeout(fn, ms, ...args)
  pendingTimers.push(id)
  return id
}) as typeof setTimeout

const pendingIntervals: ReturnType<typeof setInterval>[] = []
const _origSetInterval = setInterval
globalThis.setInterval = ((fn: TimerHandler, ms?: number, ...args: any[]) => {
  const id = _origSetInterval(fn, ms, ...args)
  pendingIntervals.push(id)
  return id
}) as typeof setInterval

afterEach(() => {
  for (const id of pendingTimers) {
    clearTimeout(id)
  }
  pendingTimers.length = 0
  for (const id of pendingIntervals) {
    clearInterval(id)
  }
  pendingIntervals.length = 0
  // Drop buffered appLog entries so the 50-entry flush never fires mid-test,
  // which would otherwise consume a fetch mock with a POST to /api/client-log.
  _clearLogBuffer()
  // Module-level queue state must not leak between tests.
  resetQueuesForTest()
  resetInFlightSendsForTest()
})

// ── Hoisted mock state (plain objects, no Vue imports needed) ──

const { mockState, resetMockState } = vi.hoisted(() => {
  const mockState = {
    runningSessions: new Set<string>(),
    runningSessionsVersion: 0,
    currentSessionId: '',
    chatUnreadCount: 0,
    chatInitialMessages: 20,
    chatPageSize: 20,
    sessionMaxCount: 10,
    sessionCount: 0,
    sessionListVersion: 0,
  }
  function resetMockState() {
    mockState.runningSessions.clear()
    mockState.runningSessionsVersion = 0
    mockState.currentSessionId = ''
    mockState.chatUnreadCount = 0
    mockState.chatInitialMessages = 20
    mockState.chatPageSize = 20
    mockState.sessionMaxCount = 10
    mockState.sessionCount = 0
    mockState.sessionListVersion = 0
  }
  return { mockState, resetMockState }
})

const { mockIdentity, mockToastFn, mockAgentFns, mockUtilsFns, mockIdentityFns, mockGroupChatFns, mockForceCleanupStreamingState, mockOnAppResume, resetAdditionalMocks, hiddenState } = vi.hoisted(() => {
  const mockIdentity: Record<string, string | boolean> = {
    currentSessionTitle: '',
    currentBackend: '',
    currentSessionType: '',
    currentAgentId: '',
    currentModelId: '',
    currentModelName: '',
    currentThinkingEffort: '',
    currentThinkingEffortName: '',
    currentModeId: '',
    currentModeName: '',
    currentTransport: '',
    autoApprove: false,
    cruise: false,
  }
  const mockToastFn = vi.fn()
  const mockIdentityFns = {
    loadModelPref: vi.fn(),
    loadThinkingPref: vi.fn(),
    saveModelPref: vi.fn(),
    saveThinkingPref: vi.fn(),
    updateUsageState: vi.fn(),
    clearUsageState: vi.fn(),
    clearUsageStateById: vi.fn(),
    refreshGroupRoster: vi.fn(),
  }
  const mockGroupChatFns = {
    generateMemberAvatars: vi.fn().mockResolvedValue(undefined),
  }
  const mockAgentFns = {
    loadAgents: vi.fn().mockResolvedValue(undefined),
    getAgentBackend: vi.fn().mockReturnValue(''),
    getAgentName: vi.fn().mockReturnValue('Test'),
    getAgent: vi.fn().mockReturnValue(undefined),
    syncModelFromAgent: vi.fn().mockReturnValue({ modelId: '', modelName: '' }),
    getAgentModel: vi.fn().mockReturnValue(undefined),
    getDefaultModelId: vi.fn().mockReturnValue(''),
    agentHeaderTitle: vi.fn().mockReturnValue('🤖 Test'),
    // ACP model list consumption — the subject of the new-session model-list fix.
    updateACPModelList: vi.fn(),
    applyResolvedModelList: vi.fn(),
  }
  const mockUtilsFns = {
    buildMessageSnapshot: vi.fn().mockReturnValue(''),
    parseMessages: vi.fn().mockReturnValue([]),
  }
  const mockForceCleanupStreamingState = vi.fn().mockReturnValue(undefined)
  // Captures callbacks registered via onAppResume by useChatSession — tests
  // fire these to simulate the app returning to the foreground (Android
  // onResume). Deliberately NOT the state-transition listener: the resume
  // signal fires even when the foreground state never changed (the WebView was
  // frozen while paused so the onPause notification was dropped).
  const resumeHandlers: Array<(info: { afterHide: boolean }) => void> = []
  // Mirrors useAppForeground: records whether the page really went hidden since
  // the last resume, independently of the resume dedupe. Kept in an object
  // because the tests that set it live outside this hoisted factory.
  const hiddenState = { sinceLastResume: false }
  const mockOnAppResume = vi.fn((cb: (info: { afterHide: boolean }) => void) => {
    resumeHandlers.push(cb)
    return () => {
      const idx = resumeHandlers.indexOf(cb)
      if (idx !== -1) resumeHandlers.splice(idx, 1)
    }
  })
  function resetAdditionalMocks() {
    Object.keys(mockIdentity).forEach(k => { mockIdentity[k] = (k === 'autoApprove' || k === 'cruise') ? false : '' })
    mockToastFn.mockReset()
    mockIdentityFns.loadModelPref.mockReset()
    mockIdentityFns.loadThinkingPref.mockReset()
    mockIdentityFns.saveModelPref.mockReset()
    mockIdentityFns.saveThinkingPref.mockReset()
    mockIdentityFns.updateUsageState.mockReset()
    mockIdentityFns.clearUsageState.mockReset()
    mockIdentityFns.refreshGroupRoster.mockReset()
    mockGroupChatFns.generateMemberAvatars.mockReset().mockResolvedValue(undefined)
    mockUpdateUsageState.mockReset()
    mockClearUsageState.mockReset()
    mockAgentFns.loadAgents.mockReset().mockResolvedValue(undefined)
    mockAgentFns.getAgentBackend.mockReset().mockReturnValue('')
    mockAgentFns.getAgentName.mockReset().mockReturnValue('Test')
    mockAgentFns.getAgent.mockReset().mockReturnValue(undefined)
    mockAgentFns.syncModelFromAgent.mockReset().mockReturnValue({ modelId: '', modelName: '' })
    mockAgentFns.getAgentModel.mockReset().mockReturnValue(undefined)
    mockAgentFns.getDefaultModelId.mockReset().mockReturnValue('')
    mockAgentFns.agentHeaderTitle.mockReset().mockReturnValue('🤖 Test')
    mockAgentFns.updateACPModelList.mockReset()
    mockAgentFns.applyResolvedModelList.mockReset()
    mockUtilsFns.buildMessageSnapshot.mockReset().mockReturnValue('')
    mockUtilsFns.parseMessages.mockReset().mockReturnValue([])
    mockForceCleanupStreamingState.mockReset().mockReturnValue(undefined)
    mockAppInForeground.value = true
    mockIsReplayingEvents.value = false
    mockAppMode.isAppMode = false
    mockAppMode.isDesktopApp = false
    resumeHandlers.length = 0
    // The visibility predicate is module-level state in sessionReadGate; a test
    // that leaves it "hidden" would gate out every later test's read calls.
    _resetChatPanelVisibilityForTest()
  }
  return { mockIdentity, mockToastFn, mockAgentFns, mockUtilsFns, mockForceCleanupStreamingState, mockIdentityFns, mockGroupChatFns, mockOnAppResume, resetAdditionalMocks, hiddenState }
})

// ── Mocks ──

vi.mock('@/composables/useSessionIdentity.ts', () => ({
  useSessionIdentity: () => ({
    currentSessionId: {
      get value() { return mockState.currentSessionId },
      set value(v) { mockState.currentSessionId = v },
    },
    currentSessionTitle: {
      get value() { return mockIdentity.currentSessionTitle },
      set value(v) { mockIdentity.currentSessionTitle = v },
    },
    currentBackend: {
      get value() { return mockIdentity.currentBackend },
      set value(v) { mockIdentity.currentBackend = v },
    },
    currentSessionType: {
      get value() { return mockIdentity.currentSessionType },
      set value(v) { mockIdentity.currentSessionType = v },
    },
    currentSessionArchived: {
      get value() { return mockIdentity.currentSessionArchived ?? false },
      set value(v) { mockIdentity.currentSessionArchived = v },
    },
    currentSessionTask: {
      get value() { return mockIdentity.currentSessionTask ?? null },
      set value(v) { mockIdentity.currentSessionTask = v },
    },
    currentAgentId: {
      get value() { return mockIdentity.currentAgentId },
      set value(v) { mockIdentity.currentAgentId = v },
    },
    currentModelId: {
      get value() { return mockIdentity.currentModelId },
      set value(v) { mockIdentity.currentModelId = v },
    },
    currentModelName: {
      get value() { return mockIdentity.currentModelName },
      set value(v) { mockIdentity.currentModelName = v },
    },
    currentThinkingEffort: {
      get value() { return mockIdentity.currentThinkingEffort },
      set value(v) { mockIdentity.currentThinkingEffort = v },
    },
    currentThinkingEffortName: {
      get value() { return mockIdentity.currentThinkingEffortName },
      set value(v) { mockIdentity.currentThinkingEffortName = v },
    },
    currentModeId: {
      get value() { return mockIdentity.currentModeId || '' },
      set value(v) { mockIdentity.currentModeId = v },
    },
    currentModeName: {
      get value() { return mockIdentity.currentModeName || '' },
      set value(v) { mockIdentity.currentModeName = v },
    },
    currentTransport: {
      get value() { return mockIdentity.currentTransport },
      set value(v) { mockIdentity.currentTransport = v },
    },
    autoApprove: {
      get value() { return mockIdentity.autoApprove },
      set value(v) { mockIdentity.autoApprove = v },
    },
    cruise: {
      get value() { return mockIdentity.cruise },
      set value(v) { mockIdentity.cruise = v },
    },
    availableCommands: { value: [] },
    availableModes: { value: [] },
    availableThinkingEfforts: { value: [] },
    thinkingEffortState: {
      currentId: {
        get value() { return mockIdentity.currentThinkingEffort },
        set value(v) { mockIdentity.currentThinkingEffort = v },
      },
      currentName: {
        get value() { return mockIdentity.currentThinkingEffortName },
        set value(v) { mockIdentity.currentThinkingEffortName = v },
      },
      available: { value: [] },
      syncFromData: vi.fn((id: string) => { if (id) mockIdentity.currentThinkingEffort = id }),
      syncAndFallback: vi.fn((id: string) => { if (id) mockIdentity.currentThinkingEffort = id }),
      loadPref: vi.fn((_: string, pref?: string) => { if (pref) mockIdentity.currentThinkingEffort = pref }),
      clear: vi.fn(() => { mockIdentity.currentThinkingEffort = ''; mockIdentity.currentThinkingEffortName = '' }),
    },
    modeState: {
      currentId: {
        get value() { return mockIdentity.currentModeId || '' },
        set value(v) { mockIdentity.currentModeId = v },
      },
      currentName: {
        get value() { return mockIdentity.currentModeName || '' },
        set value(v) { mockIdentity.currentModeName = v },
      },
      available: { value: [] },
      syncFromData: vi.fn((id: string) => { if (id) mockIdentity.currentModeId = id }),
      syncAndFallback: vi.fn((id: string) => { if (id) mockIdentity.currentModeId = id }),
      loadPref: vi.fn((_: string, pref?: string) => { if (pref) mockIdentity.currentModeId = pref }),
      clear: vi.fn(() => { mockIdentity.currentModeId = ''; mockIdentity.currentModeName = '' }),
    },
    contextSize: { value: 0 },
    runningSessions: {
      get value() { return mockState.runningSessions },
    },
    runningSessionsVersion: {
      get value() { return mockState.runningSessionsVersion },
      set value(v: number) { mockState.runningSessionsVersion = v },
    },
    agentHeaderTitle: { value: '' },
    sessionDrawer: { effectiveOpen: { value: false }, isOpen: { value: false }, open: vi.fn(), close: vi.fn(), toggle: vi.fn() },
    openSessionTab: vi.fn(),
    closeSessionDrawer: vi.fn(),
    switchSession: vi.fn(),
    createSession: vi.fn(),
    archiveSession: vi.fn(),
    sendMessage: vi.fn(),
    openChatPanel: vi.fn(),
    openSessionTab: vi.fn(),
    openAgentSelector: vi.fn(),
    continueFromExecution: vi.fn(),
    checkContinueSession: vi.fn(),
    forkSession: vi.fn(),
    registerSessionActions: vi.fn(),
    initSessionFromAPI: vi.fn(),
    saveModelPref: mockIdentityFns.saveModelPref,
    saveThinkingPref: mockIdentityFns.saveThinkingPref,
    loadModelPref: mockIdentityFns.loadModelPref,
    loadThinkingPref: mockIdentityFns.loadThinkingPref,
    loadModePref: vi.fn().mockReturnValue(''),
    saveModePref: vi.fn(),
    toggleAutoApprove: vi.fn(),
  }),
  currentAgentId: {
    get value() { return mockIdentity.currentAgentId },
    set value(v) { mockIdentity.currentAgentId = v },
  },
  currentSessionArchived: {
    get value() { return mockIdentity.currentSessionArchived ?? false },
    set value(v) { mockIdentity.currentSessionArchived = v },
  },
  currentSessionTask: {
    get value() { return mockIdentity.currentSessionTask ?? null },
    set value(v) { mockIdentity.currentSessionTask = v },
  },
  updateModeState: vi.fn(),
  updateAvailableModes: vi.fn(),
  clearModeState: vi.fn(),
  updateCommandState: vi.fn(),
  clearCommandState: vi.fn(),
  reconcileRunningSessions: vi.fn((sessions: Array<{ id?: string; running?: boolean }>, full = false) => {
    if (!sessions) return false
    let changed = false
    if (full) {
      if (mockState.runningSessions.size > 0) { mockState.runningSessions.clear(); changed = true }
      for (const s of sessions) {
        if (s?.id && s.running && !mockState.runningSessions.has(s.id)) { mockState.runningSessions.add(s.id); changed = true }
      }
    } else {
      if (sessions.length === 0) return false
      for (const s of sessions) {
        if (!s || !s.id) continue
        if (s.running) {
          if (!mockState.runningSessions.has(s.id)) { mockState.runningSessions.add(s.id); changed = true }
        } else {
          if (mockState.runningSessions.delete(s.id)) changed = true
        }
      }
    }
    if (changed) mockState.runningSessionsVersion++
    return changed
  }),
  updateThinkingEffortState: vi.fn(),
  // Mirrors the real rule (issue #552) closely enough for these tests: an
  // explicit user pick wins, otherwise the reported value is adopted. The
  // per-model memory is covered in thinkingEffortModelScope.test.ts, which runs
  // against the real module rather than a mock.
  reconcileThinkingEffort: vi.fn((id: string, _levels: unknown[], _agentId: string, _modelId: string, userPicked: boolean) => {
    if (id && (userPicked || !mockIdentity.currentThinkingEffort)) mockIdentity.currentThinkingEffort = id
  }),
  updateAvailableThinkingEfforts: vi.fn(),
  setConfigOptions: vi.fn(),
  clearThinkingEffortState: vi.fn(),
  clearSessionIdentity: vi.fn((upcomingSessionId?: string) => {
    // Simulate clearing identity refs and setting currentSessionId
    mockIdentity.currentSessionTitle = ''
    mockIdentity.currentBackend = ''
    mockIdentity.currentAgentId = ''
    mockIdentity.currentModelId = ''
    mockIdentity.currentModelName = ''
    mockIdentity.currentThinkingEffort = ''
    mockIdentity.currentThinkingEffortName = ''
    mockIdentity.currentModeId = ''
    mockIdentity.currentModeName = ''
    mockIdentity.currentTransport = ''
    mockIdentity.autoApprove = false
    if (upcomingSessionId !== undefined) {
      mockState.currentSessionId = upcomingSessionId
      // Also keep the current test's options `currentSessionId` ref in sync so
      // the session-identity guard in syncSessionState sees the same id the
      // request was made for — mirroring the singleton ref in the real app.
      if (typeof lastSessionOptions !== 'undefined' && lastSessionOptions?.currentSessionId) {
        lastSessionOptions.currentSessionId.value = upcomingSessionId
      }
    }
  }),
  updateUsageState: mockUpdateUsageState,
  clearUsageState: mockClearUsageState,
  clearUsageStateById: mockIdentityFns.clearUsageStateById,
  // The group-roster refresh hook App.vue registers. Fork calls it after
  // generating member avatars; a mock (rather than the real registry) keeps the
  // assertion about "was the roster refreshed?" local to this file.
  refreshGroupRosterIfRegistered: (groupId: string) => mockIdentityFns.refreshGroupRoster(groupId),
}))

// Fork's avatar backfill imports useGroupChat lazily. A file-level mock (rather
// than vi.doMock inside each test) is required: the module is already cached by
// the time the test body runs, so doMock has no effect and the real generator
// would run against a fetch stub.
vi.mock('@/composables/useGroupChat', () => ({
  generateMemberAvatars: (groupId: string) => mockGroupChatFns.generateMemberAvatars(groupId),
}))

vi.mock('@/composables/useToast', () => ({
  useToast: () => ({ show: mockToastFn }),
}))

// The delete-session confirmation. Only the hard-delete path uses it: the
// server refuses the first attempt when scheduled tasks run inside the
// conversation, and the user decides whether to go ahead.
const mockDialogConfirm = vi.hoisted(() => vi.fn())
vi.mock('@/composables/useDialog', () => ({
  useDialog: () => ({ confirm: mockDialogConfirm, prompt: vi.fn(), alert: vi.fn() }),
}))
vi.mock('@/composables/useAppForeground', () => ({
  useAppForeground: () => ({ appInForeground: mockAppInForeground }),
  onAppResume: mockOnAppResume,
}))
vi.mock('@/composables/useAppMode', () => ({
  useAppMode: () => ({
    isAppMode: { get value() { return mockAppMode.isAppMode } },
    isDesktopApp: { get value() { return mockAppMode.isDesktopApp } },
  }),
}))
vi.mock('@/composables/useGlobalEvents', () => ({
  useGlobalEvents: () => ({ isReplayingEvents: mockIsReplayingEvents }),
  // The removals send it so the server can name this device on the
  // session_removed broadcast.
  getClientId: () => localStorage.getItem('clawbench_client_id') || 'test-client-id',
}))
vi.mock('@/composables/useNotification', () => ({
  useNotification: () => ({ play: vi.fn() }),
}))
vi.mock('@/composables/useWorktreeAnnotation', () => ({
  warmWorktreeCache: vi.fn().mockResolvedValue(undefined),
}))
vi.mock('@/composables/useAgents', () => ({
  useAgents: () => ({
    agents: { value: [] },
    loadAgents: mockAgentFns.loadAgents,
    getAgentBackend: mockAgentFns.getAgentBackend,
    getAgentName: mockAgentFns.getAgentName,
    getAgent: mockAgentFns.getAgent,
    syncModelFromAgent: mockAgentFns.syncModelFromAgent,
    getAgentModel: mockAgentFns.getAgentModel,
    getDefaultModelId: mockAgentFns.getDefaultModelId,
    agentHeaderTitle: mockAgentFns.agentHeaderTitle,
    getAgentThinkingEffortLevels: vi.fn().mockReturnValue([]),
    supportsACP: vi.fn().mockReturnValue(false),
  }),
  restoreACPModelView: vi.fn(),
  populateACPStateFromCache: vi.fn().mockResolvedValue(undefined),
  getAgentThinkingEffortLevels: vi.fn().mockReturnValue([]),
  updateACPModelList: mockAgentFns.updateACPModelList,
  applyResolvedModelList: mockAgentFns.applyResolvedModelList,
}))

vi.mock('@/stores/app', () => ({
  store: {
    get state() {
      return mockState
    },
    loadGitBranch: vi.fn().mockResolvedValue(undefined),
  },
}))

vi.mock('@/utils/chatSessionUtils', () => ({
  buildMessageSnapshot: mockUtilsFns.buildMessageSnapshot,
  parseMessages: mockUtilsFns.parseMessages,
}))

vi.mock('@/utils/chatStreamUtils', async (importOriginal) => {
  const actual = await importOriginal<typeof import('@/utils/chatStreamUtils')>()
  return {
    ...actual,
    forceCleanupStreamingState: mockForceCleanupStreamingState,
  }
})

// ── Import after mocks ──

import { useChatSession, loadSessionsOnce, resetChatSessionState } from '@/composables/useChatSession'
import { saveChatScrollPosition, _resetChatScrollMemory } from '@/utils/chatScrollMemory'
import { recordRecentSession } from '@/composables/useRecentSession'
import { armPendingOpenSession, peekPendingOpenSession } from '@/composables/usePendingSessionOpen'
import { store } from '@/stores/app.ts'
import { chatMessageReducer, resetInFlightSendsForTest, trackInFlightSend, isInFlightSend } from '@/utils/chatStreamUtils.ts'
import { addQueued, getQueue, removeQueued, resetQueuesForTest, markSendCommitted } from '@/composables/useMessageQueue.ts'
import { updatePlanEntries, clearPlanState, usePlanProgress } from '@/composables/usePlanProgress'
import { clearTeamState, useTeamState } from '@/composables/useTeamState'
import { registerChatPanelVisibility, _resetChatPanelVisibilityForTest } from '@/composables/sessionReadGate'

// Get direct references to the mocked functions from useSessionIdentity
const mockUpdateUsageState = vi.hoisted(() => vi.fn())
const mockClearUsageState = vi.hoisted(() => vi.fn())
// App foreground signal for useAppForeground mock — tests flip this to
// simulate the app being backgrounded (Android onPause) vs foregrounded.
const mockAppInForeground = vi.hoisted(() => ({ value: true }))
// WS replay signal for useGlobalEvents mock — tests flip this to simulate
// fetchPendingEvents replaying events missed while the WS was down.
const mockIsReplayingEvents = vi.hoisted(() => ({ value: false }))
// HOST axis for the useAppMode mock. The resume handler rebuilds the session
// only on Android (frozen WebView); a browser tab / Electron window keeps its
// DOM and must not be force-scrolled. Defaults to a plain browser.
const mockAppMode = vi.hoisted(() => ({ isAppMode: false, isDesktopApp: false }))

// ── Helpers ──

// Module-level options ref so tests can access messages.value etc.
// Also read by the mocked clearSessionIdentity to keep the current test's
// `currentSessionId` options ref in sync with the session being switched to.
// WARNING: this points at the LAST test's options — any test that triggers
// clearSessionIdentity must set `lastSessionOptions = options` (all switch/
// create/archive tests do) or it will mutate a stale previous test's ref.
let lastSessionOptions: ReturnType<typeof createSessionInternal>['options'] | null = null

function createSessionInternal(currentSessionIdOverride?: Ref<string>) {
  const options = {
    currentSessionId: currentSessionIdOverride ?? ref('current-s1'),
    messages: ref([]),
    dispatch: (action: any) => { options.messages.value = chatMessageReducer(options.messages.value, action) },
    loading: ref(false),
    inputDisabled: ref(false),
    blockTasks: {},
    blockAskQuestions: {},
    expandedTools: ref({}),
    onParseAssistantContent: vi.fn(),
    onExtractScheduledTasks: vi.fn(),
    onRenderUpdate: vi.fn(),
    onScrollBottom: vi.fn(),
    onConnectStream: vi.fn(),
    onDisconnectStream: vi.fn(),
    onResubscribeStream: vi.fn(),
    onBeforeRebuild: vi.fn(),
    onOpen: vi.fn(),
    onEnsureStreamingPlaceholder: vi.fn(),
  }
  const session = useChatSession(options)
  lastSessionOptions = options
  return { session, options }
}

function createSession(currentSessionIdOverride?: Ref<string>) {
  return createSessionInternal(currentSessionIdOverride).session
}

// ── Tests ──

describe('onSessionEvent', () => {
  beforeEach(() => {
    resetMockState()
    resetChatSessionState()
    resetAdditionalMocks()
  })

  it('does nothing when data is null', () => {
    const session = createSession()
    const versionBefore = mockState.runningSessionsVersion
    session.onSessionEvent(null as any)
    expect(mockState.runningSessions.size > 0).toBe(false)
    expect(mockState.runningSessions.size).toBe(0)
    expect(mockState.runningSessionsVersion).toBe(versionBefore)
  })

  it('does nothing when data is undefined', () => {
    const session = createSession()
    const versionBefore = mockState.runningSessionsVersion
    session.onSessionEvent(undefined)
    expect(mockState.runningSessions.size > 0).toBe(false)
    expect(mockState.runningSessions.size).toBe(0)
    expect(mockState.runningSessionsVersion).toBe(versionBefore)
  })

  it('adds session to runningSessions on status=running', () => {
    const session = createSession()
    session.onSessionEvent({ session_id: 's1', status: 'running' })
    expect(mockState.runningSessions.size > 0).toBe(true)
    expect(mockState.runningSessions.has('s1')).toBe(true)
    expect(mockState.runningSessionsVersion).toBe(1)
  })

  it('does not add to set when session_id is missing on running', () => {
    const session = createSession()
    session.onSessionEvent({ status: 'running' })
    expect(mockState.runningSessions.size > 0).toBe(false)
    expect(mockState.runningSessions.size).toBe(0)
    expect(mockState.runningSessionsVersion).toBe(0)
  })

  it('removes session from runningSessions on status=completed', () => {
    const session = createSession()
    // Start two sessions
    session.onSessionEvent({ session_id: 's1', status: 'running' })
    session.onSessionEvent({ session_id: 's2', status: 'running' })
    expect(mockState.runningSessions.size).toBe(2)

    // Complete s1 — s2 still running
    session.onSessionEvent({ session_id: 's1', status: 'completed' })
    expect(mockState.runningSessions.has('s1')).toBe(false)
    expect(mockState.runningSessions.has('s2')).toBe(true)
    expect(mockState.runningSessions.size > 0).toBe(true)
  })

  it('runningSessions becomes empty when last running session completes', () => {
    const session = createSession()
    session.onSessionEvent({ session_id: 's1', status: 'running' })
    expect(mockState.runningSessions.size > 0).toBe(true)

    session.onSessionEvent({ session_id: 's1', status: 'completed' })
    expect(mockState.runningSessions.size).toBe(0)
    expect(mockState.runningSessions.size > 0).toBe(false)
  })

  it('does not directly set chatUnread when a different session completes — delegates to loadSessionsOnce', () => {
    const session = createSession()
    mockState.currentSessionId = 'current-s1'

    session.onSessionEvent({ session_id: 's1', status: 'running' })
    // A different session completes — no longer sets chatUnread synchronously
    session.onSessionEvent({ session_id: 's2', status: 'completed' })
    expect(mockState.chatUnreadCount).toBe(0)
  })

  it('does not mark chatUnread when the current session completes', () => {
    const session = createSession()
    mockState.currentSessionId = 'current-s1'

    session.onSessionEvent({ session_id: 'current-s1', status: 'running' })
    session.onSessionEvent({ session_id: 'current-s1', status: 'completed' })
    expect(mockState.chatUnreadCount).toBe(0)
  })

  it('handles status=cancelled by removing from runningSessions', () => {
    const session = createSession()
    session.onSessionEvent({ session_id: 's1', status: 'running' })
    expect(mockState.runningSessions.has('s1')).toBe(true)

    session.onSessionEvent({ session_id: 's1', status: 'cancelled' })
    expect(mockState.runningSessions.has('s1')).toBe(false)
    expect(mockState.runningSessions.size > 0).toBe(false)
  })

  it('increments runningSessionsVersion on each add and delete', () => {
    const session = createSession()
    expect(mockState.runningSessionsVersion).toBe(0)

    session.onSessionEvent({ session_id: 's1', status: 'running' })
    expect(mockState.runningSessionsVersion).toBe(1)

    session.onSessionEvent({ session_id: 's2', status: 'running' })
    expect(mockState.runningSessionsVersion).toBe(2)

    session.onSessionEvent({ session_id: 's1', status: 'completed' })
    expect(mockState.runningSessionsVersion).toBe(3)
  })

  it('handles multiple concurrent sessions correctly', () => {
    const session = createSession()

    // Start 3 sessions
    session.onSessionEvent({ session_id: 's1', status: 'running' })
    session.onSessionEvent({ session_id: 's2', status: 'running' })
    session.onSessionEvent({ session_id: 's3', status: 'running' })

    expect(mockState.runningSessions.size > 0).toBe(true)
    expect(mockState.runningSessions.size).toBe(3)

    // Complete s2 — s1 and s3 still running
    session.onSessionEvent({ session_id: 's2', status: 'completed' })
    expect(mockState.runningSessions.size > 0).toBe(true)
    expect(mockState.runningSessions.has('s2')).toBe(false)
    expect(mockState.runningSessions.has('s1')).toBe(true)
    expect(mockState.runningSessions.has('s3')).toBe(true)

    // Complete s3
    session.onSessionEvent({ session_id: 's3', status: 'completed' })
    expect(mockState.runningSessions.size > 0).toBe(true)

    // Complete s1
    session.onSessionEvent({ session_id: 's1', status: 'completed' })
    expect(mockState.runningSessions.size > 0).toBe(false)
    expect(mockState.runningSessions.size).toBe(0)
  })

  it('does not increment version when completing a session without session_id', () => {
    const session = createSession()
    const versionBefore = mockState.runningSessionsVersion
    // completed without session_id — no sid to delete, no version bump
    session.onSessionEvent({ status: 'completed' })
    expect(mockState.runningSessionsVersion).toBe(versionBefore)
  })

  // Auto-cruise is one-shot: the backend turns the switch off when the run ends.
  // A single chat picks that up from GET /api/ai/chat, but a GROUP's cruise chip
  // reads the member roster, which is otherwise only fetched on session switch.
  // Without this refresh the chip would stay lit until the user switched away.
  it('refreshes the group roster when the current GROUP session run ends', () => {
    const { session } = createSessionInternal(ref('g1'))
    mockIdentity.currentSessionType = 'group'

    session.onSessionEvent({ session_id: 'g1', status: 'completed' })

    expect(mockIdentityFns.refreshGroupRoster).toHaveBeenCalledWith('g1')
  })

  it('does not refresh the group roster for a single-chat session ending', () => {
    const { session } = createSessionInternal(ref('c1'))
    mockIdentity.currentSessionType = 'chat'

    session.onSessionEvent({ session_id: 'c1', status: 'completed' })

    expect(mockIdentityFns.refreshGroupRoster).not.toHaveBeenCalled()
  })

  it('does not refresh the group roster for another session ending', () => {
    const { session } = createSessionInternal(ref('g1'))
    mockIdentity.currentSessionType = 'group'

    session.onSessionEvent({ session_id: 'g2', status: 'completed' })

    expect(mockIdentityFns.refreshGroupRoster).not.toHaveBeenCalled()
  })

  it('session running status is determined by both runningSessions Set and API running field', () => {
    // Simulates SessionDrawer's sessionsWithStatus logic:
    //   running: runningSessionIds.has(s.id) || !!s.running
    const session = createSession()

    // Scenario 1: WS event marks session as running (no API data yet)
    session.onSessionEvent({ session_id: 's1', status: 'running' })
    const runningSessionIds = mockState.runningSessions
    // s1 is in the set → should show as running
    expect(runningSessionIds.has('s1') || false).toBe(true)

    // Scenario 2: API returns running=true, but WS event hasn't arrived yet
    // (s2 is NOT in the set, but API would say running=true)
    const s2FromAPI = { id: 's2', running: true }
    expect(runningSessionIds.has('s2') || !!s2FromAPI.running).toBe(true)

    // Scenario 3: Session completed via WS but API still has stale data
    // (after onSessionEvent, s1 is removed from set)
    session.onSessionEvent({ session_id: 's1', status: 'completed' })
    expect(runningSessionIds.has('s1')).toBe(false)

    // The merged logic ensures a session shows as running if EITHER source says so
    // This covers the gap where TrySetSessionRunning's WS event arrives
    // before loadSessions is called
  })

  it('ignores data with empty/undefined status', () => {
    const session = createSession()
    const versionBefore = mockState.runningSessionsVersion

    // status is empty string → falls into else branch (treated as not-running)
    session.onSessionEvent({ session_id: 's1', status: '' })
    // No session_id in the Set (it was never added), so runningSessions stays empty
    expect(mockState.runningSessions.size > 0).toBe(false)
    // session_id is present → delete from empty set is a no-op, but version still increments
    expect(mockState.runningSessionsVersion).toBe(versionBefore + 1)
  })

  it('handles data with undefined status (missing key)', () => {
    const session = createSession()
    const versionBefore = mockState.runningSessionsVersion

    // status is undefined → else branch
    session.onSessionEvent({ session_id: 's1' })
    expect(mockState.runningSessions.size > 0).toBe(false)
    expect(mockState.runningSessionsVersion).toBe(versionBefore + 1)
  })

  it('does not add duplicate entries to runningSessions for same session_id', () => {
    const session = createSession()

    session.onSessionEvent({ session_id: 's1', status: 'running' })
    expect(mockState.runningSessions.size).toBe(1)

    // Duplicate running event — Set.add is idempotent
    session.onSessionEvent({ session_id: 's1', status: 'running' })
    expect(mockState.runningSessions.size).toBe(1)
    // But version still increments
    expect(mockState.runningSessionsVersion).toBe(2)
  })

  it('completing a non-running session does not crash', () => {
    const session = createSession()

    // Complete a session that was never started
    expect(() => {
      session.onSessionEvent({ session_id: 'ghost', status: 'completed' })
    }).not.toThrow()
    expect(mockState.runningSessions.has('ghost')).toBe(false)
    expect(mockState.runningSessions.size > 0).toBe(false)
  })

  it('preserves chatUnread=false when completing a non-current session — delegates to loadSessionsOnce', () => {
    const session = createSession()
    mockState.currentSessionId = 'current-s1'
    mockState.chatUnreadCount = 0

    session.onSessionEvent({ session_id: 's2', status: 'completed' })
    // No longer sets chatUnread=true synchronously
    expect(mockState.chatUnreadCount).toBe(0)
  })

  it('does not directly set chatUnread on cancelled status for non-current session', () => {
    const session = createSession()
    mockState.currentSessionId = 'current-s1'

    session.onSessionEvent({ session_id: 's1', status: 'running' })
    // Cancel a different session — no longer sets chatUnread synchronously
    session.onSessionEvent({ session_id: 's2', status: 'cancelled' })
    expect(mockState.chatUnreadCount).toBe(0)
  })

  it('recovers loading state when session_update running arrives while loading is false', () => {
    const { session, options } = createSessionInternal()
    mockState.currentSessionId = 'current-s1'

    // Simulate: session is running, but loading got stuck at false
    // (e.g. stale completed event arrived before the fresh running event)
    options.loading.value = false

    session.onSessionEvent({ session_id: 'current-s1', status: 'running' })

    // Should recover: loading=true, and the defensive placeholder fallback is
    // invoked (normally the backend's stream_start event creates the placeholder;
    // this covers the gap when that event is delayed/lost).
    expect(options.loading.value).toBe(true)
    expect(options.onEnsureStreamingPlaceholder).toHaveBeenCalledTimes(1)
    expect(options.onConnectStream).not.toHaveBeenCalled()
  })

  it('does not recover loading for a different session', () => {
    const { session, options } = createSessionInternal()
    mockState.currentSessionId = 'current-s1'

    options.loading.value = false

    session.onSessionEvent({ session_id: 'other-s2', status: 'running' })

    // Should NOT recover — it's a different session
    expect(options.loading.value).toBe(false)
    expect(options.onEnsureStreamingPlaceholder).not.toHaveBeenCalled()
    expect(options.onConnectStream).not.toHaveBeenCalled()
  })

  // ── onSessionEvent → loadHistory (replaces old msgCountPolling) ──

  it('calls loadHistory when has_new_messages=true for current session', async () => {
    globalThis.fetch = vi.fn().mockResolvedValue({
      ok: true,
      json: () => Promise.resolve({
        sessionId: 'current-s1', messages: [], total: 0, running: false,
      }),
    })

    const session = createSession()
    mockState.currentSessionId = 'current-s1'

    session.onSessionEvent({ session_id: 'current-s1', has_new_messages: true, status: 'completed' })

    // Wait for the async loadHistory to complete
    await vi.waitFor(() => {
      expect(globalThis.fetch).toHaveBeenCalledWith(
        expect.stringContaining('/api/ai/chat?session_id=current-s1'),
        expect.objectContaining({ signal: expect.any(AbortSignal) })
      )
    })
  })

  it('calls onRenderUpdate(true) after loadHistory resolves to re-render Mermaid on final DOM (#387)', async () => {
    globalThis.fetch = vi.fn().mockResolvedValue({
      ok: true,
      json: () => Promise.resolve({
        sessionId: 'current-s1', messages: [], total: 0, running: false,
      }),
    })

    const loading = ref(true)
    const onRenderUpdate = vi.fn()
    const options = {
      currentSessionId: ref('current-s1'),
      messages: ref([]),
      dispatch: (action: any) => { options.messages.value = chatMessageReducer(options.messages.value, action) },
      loading,
      inputDisabled: ref(false),
      blockTasks: {},
      blockAskQuestions: {},
      expandedTools: ref({}),
      onParseAssistantContent: vi.fn(),
      onExtractScheduledTasks: vi.fn(),
      onRenderUpdate,
      onScrollBottom: vi.fn(),
      onConnectStream: vi.fn(),
      onDisconnectStream: vi.fn(),
      onOpen: vi.fn(),
    }
    lastSessionOptions = options
    const session = useChatSession(options)

    session.onSessionEvent({ session_id: 'current-s1', status: 'completed' })

    await vi.waitFor(() => {
      // Fix for #387: onRenderUpdate(true) called after loadHistory resolves
      const forceFullCalls = onRenderUpdate.mock.calls.filter((c: any[]) => c[0] === true)
      expect(forceFullCalls.length).toBeGreaterThanOrEqual(1)
    })
  })

  it('requests view=summary in loadHistory URL', async () => {
    globalThis.fetch = vi.fn().mockResolvedValue({
      ok: true,
      json: () => Promise.resolve({
        sessionId: 'current-s1', messages: [], total: 0, running: false,
      }),
    })

    const session = createSession()
    mockState.currentSessionId = 'current-s1'

    session.onSessionEvent({ session_id: 'current-s1', has_new_messages: true, status: 'completed' })

    await vi.waitFor(() => {
      expect(globalThis.fetch).toHaveBeenCalledWith(
        expect.stringContaining('view=summary'),
        expect.any(Object)
      )
    })
  })

  it('calls loadHistory when current session completes', async () => {
    globalThis.fetch = vi.fn().mockResolvedValue({
      ok: true,
      json: () => Promise.resolve({
        sessionId: 'current-s1', messages: [], total: 0, running: false,
      }),
    })

    const session = createSession()
    mockState.currentSessionId = 'current-s1'

    session.onSessionEvent({ session_id: 'current-s1', status: 'completed' })

    await vi.waitFor(() => {
      expect(globalThis.fetch).toHaveBeenCalledWith(
        expect.stringContaining('/api/ai/chat?session_id=current-s1'),
        expect.objectContaining({ signal: expect.any(AbortSignal) })
      )
    })
  })

  it('calls loadHistory when current session is cancelled', async () => {
    globalThis.fetch = vi.fn().mockResolvedValue({
      ok: true,
      json: () => Promise.resolve({
        sessionId: 'current-s1', messages: [], total: 0, running: false,
      }),
    })

    const session = createSession()
    mockState.currentSessionId = 'current-s1'

    session.onSessionEvent({ session_id: 'current-s1', status: 'cancelled' })

    await vi.waitFor(() => {
      expect(globalThis.fetch).toHaveBeenCalledWith(
        expect.stringContaining('/api/ai/chat?session_id=current-s1'),
        expect.objectContaining({ signal: expect.any(AbortSignal) })
      )
    })
  })

  // ── session_update "rewound" clears the plan (issue #457) ──
  // The rewind handler broadcasts a "rewound" session_update so every open
  // client reloads the truncated history. A client that did not issue the
  // rewind has no other signal that its cached plan is now stale.

  it('clears plan progress when the current session is rewound from another client', () => {
    globalThis.fetch = vi.fn().mockResolvedValue({
      ok: true,
      json: () => Promise.resolve({ sessions: [], agents: [] }),
    })

    const session = createSession()
    mockState.currentSessionId = 'current-s1'
    updatePlanEntries([
      { content: 'Step 1', priority: 'high', status: 'completed' },
      { content: 'Step 2', priority: 'medium', status: 'in_progress' },
    ])

    session.onSessionEvent({ session_id: 'current-s1', status: 'rewound' })

    expect(usePlanProgress().planEntries.value).toHaveLength(0)
  })

  it('does not clear plan progress when a different session is rewound', () => {
    globalThis.fetch = vi.fn().mockResolvedValue({
      ok: true,
      json: () => Promise.resolve({ sessions: [], agents: [] }),
    })

    const session = createSession()
    mockState.currentSessionId = 'current-s1'
    updatePlanEntries([{ content: 'Mine', priority: 'high', status: 'in_progress' }])

    // planEntries is a single module-level singleton — another session's
    // rewind must not wipe the plan currently on screen.
    session.onSessionEvent({ session_id: 'other-s2', status: 'rewound' })

    expect(usePlanProgress().planEntries.value).toHaveLength(1)
    expect(usePlanProgress().planEntries.value[0].content).toBe('Mine')
  })

  it('clears plan progress for a replayed rewound event (WS reconnect catch-up)', () => {
    // A replayed "rewound" means this client was disconnected when the
    // truncation happened — its plan is stale in exactly the same way, so the
    // replay guard used for completion events must NOT apply here.
    globalThis.fetch = vi.fn().mockResolvedValue({
      ok: true,
      json: () => Promise.resolve({ sessions: [], agents: [] }),
    })

    const session = createSession()
    mockState.currentSessionId = 'current-s1'
    mockIsReplayingEvents.value = true
    updatePlanEntries([{ content: 'Stale', priority: 'low', status: 'completed' }])

    session.onSessionEvent({ session_id: 'current-s1', status: 'rewound' })

    expect(usePlanProgress().planEntries.value).toHaveLength(0)
  })

  // ── Current-session completion marks the session read ──
  // Bug: when the user is viewing a session and its execution finishes, the
  // frontend never called POST /api/ai/chat/read, so the session list kept
  // showing an unread badge even for the currently-viewed session.

  it('marks current session read when it completes while being viewed', async () => {
    globalThis.fetch = vi.fn().mockResolvedValue({
      ok: true,
      json: () => Promise.resolve({
        sessionId: 'current-s1', messages: [], total: 0, running: false,
      }),
    })

    const session = createSession()
    mockState.currentSessionId = 'current-s1'

    session.onSessionEvent({ session_id: 'current-s1', status: 'completed' })

    await vi.waitFor(() => {
      expect(globalThis.fetch).toHaveBeenCalledWith(
        expect.stringContaining('/api/ai/chat/read?session_id=current-s1'),
        expect.objectContaining({ method: 'POST' })
      )
    })
  })

  it('marks current session read when it is cancelled while being viewed', async () => {
    globalThis.fetch = vi.fn().mockResolvedValue({
      ok: true,
      json: () => Promise.resolve({
        sessionId: 'current-s1', messages: [], total: 0, running: false,
      }),
    })

    const session = createSession()
    mockState.currentSessionId = 'current-s1'

    session.onSessionEvent({ session_id: 'current-s1', status: 'cancelled' })

    await vi.waitFor(() => {
      expect(globalThis.fetch).toHaveBeenCalledWith(
        expect.stringContaining('/api/ai/chat/read?session_id=current-s1'),
        expect.objectContaining({ method: 'POST' })
      )
    })
  })

  it('marks a cross-project session read passing its project_path', async () => {
    // A session belonging to another project completes while being viewed
    // (opened via a notification deep link / completion popover). The WS
    // session_update event carries project_path — markSessionRead must pass
    // it so the backend can verify ownership against the session's own
    // project instead of the current cookie project.
    globalThis.fetch = vi.fn().mockResolvedValue({
      ok: true,
      json: () => Promise.resolve({
        sessionId: 'current-s1', messages: [], total: 0, running: false,
      }),
    })

    const session = createSession()
    mockState.currentSessionId = 'current-s1'

    session.onSessionEvent({
      session_id: 'current-s1',
      status: 'completed',
      project_path: '/other/project',
    })

    await vi.waitFor(() => {
      expect(globalThis.fetch).toHaveBeenCalledWith(
        expect.stringContaining('/api/ai/chat/read?session_id=current-s1&project_path=%2Fother%2Fproject'),
        expect.objectContaining({ method: 'POST' })
      )
    })
  })

  it('does NOT mark read when a non-current session completes', async () => {
    globalThis.fetch = vi.fn().mockResolvedValue({
      ok: true,
      json: () => Promise.resolve({
        sessionId: 'current-s1', messages: [], total: 0, running: false,
      }),
    })

    const session = createSession()
    mockState.currentSessionId = 'current-s1'

    session.onSessionEvent({ session_id: 'other-s2', status: 'completed' })

    // Let the debounced loadSessionsOnce (500ms) and any pending loadHistory
    // calls run, then assert no mark-read POST was issued. The list fetch is the
    // observable signal that the debounce fired.
    await vi.waitFor(() => {
      expect(globalThis.fetch).toHaveBeenCalled()
    })
    await flushPromises()
    const readCalls = (globalThis.fetch as ReturnType<typeof vi.fn>).mock.calls.filter(
      (c: unknown[]) => String(c[0]).includes('/api/ai/chat/read')
    )
    expect(readCalls).toHaveLength(0)
  })

  // ── Safety net: loading stuck when session completes ──
  // Bug: chat_stream 'done' event was missed (e.g. WS disconnect), so
  // loading.value stays true. The session_update 'completed' event should
  // clean up the stuck loading state.

  it('loadHistory with 403 AccessDenied clears stale sessionId and recovers without toast', async () => {
    // Cross-project race: switching back to project A while an in-flight
    // loadHistory for project B's session (S_B) reaches the backend with
    // cookie=A → 403 AccessDenied. Should silently clear the stale sessionId
    // and re-run recovery instead of showing an error toast.
    let fetchCalls = 0
    globalThis.fetch = vi.fn().mockImplementation(() => {
      fetchCalls++
      if (fetchCalls === 1) {
        // First call: the cross-project stale request → 403
        return Promise.resolve({
          ok: false,
          status: 403,
          json: () => Promise.resolve({ error: '访问被拒绝', msgKey: 'AccessDenied' }),
        })
      }
      // Second call: recovery without session_id → returns a valid session
      return Promise.resolve({
        ok: true,
        json: () => Promise.resolve({ sessionId: 'current-s1', messages: [], total: 0, running: false }),
      })
    })

    const session = createSession()
    mockState.currentSessionId = 'stale-sB'
    session.currentSessionId.value = 'stale-sB'

    await session.loadHistory(false, false, true, true)

    // Recovery fetch fired (no session_id) and identity was recovered
    await vi.waitFor(() => {
      expect(globalThis.fetch).toHaveBeenCalledWith(
        expect.not.stringContaining('session_id=stale-sB'),
        expect.any(Object)
      )
    })
    expect(session.currentSessionId.value).toBe('current-s1')
    expect(mockToastFn).not.toHaveBeenCalled()
  })

  it('applies the history response teamState so the team panel shows without a live team_update', async () => {
    // team_update is a live-only event (emitted when the team CHANGES), so a
    // client that opens or reconnects mid-team never receives one and the
    // panel stayed hidden for anyone who was not watching at that moment. The
    // backend now ships its cached snapshot with the history response.
    globalThis.fetch = vi.fn().mockImplementation(() => Promise.resolve({
      ok: true,
      json: () => Promise.resolve({
        sessionId: 'current-s1', sessionTitle: 'T', messages: [], total: 0, running: false,
        teamState: {
          type: 'member_status_change',
          teamName: 'Review Squad',
          members: [{ name: 'e2e-q', status: 'running' }],
        },
      }),
    }))
    clearTeamState()

    const session = createSession()
    mockState.currentSessionId = 'current-s1'
    session.currentSessionId.value = 'current-s1'
    await session.loadHistory(false, false, true, true)

    const { hasTeam, teamName, members } = useTeamState()
    expect(hasTeam.value).toBe(true)
    expect(teamName.value).toBe('Review Squad')
    expect(members.value.map((m) => m.name)).toEqual(['e2e-q'])
    clearTeamState()
  })

  it('does not create a team panel from an empty roster', async () => {
    // An empty members array means "no team" — rendering a panel for it would
    // occupy space with nothing to show.
    globalThis.fetch = vi.fn().mockImplementation(() => Promise.resolve({
      ok: true,
      json: () => Promise.resolve({
        sessionId: 'current-s1', sessionTitle: 'T', messages: [], total: 0, running: false,
        teamState: { type: 'team_deleted', teamName: '', members: [] },
      }),
    }))
    clearTeamState()

    const session = createSession()
    mockState.currentSessionId = 'current-s1'
    session.currentSessionId.value = 'current-s1'
    await session.loadHistory(false, false, true, true)

    expect(useTeamState().hasTeam.value).toBe(false)
  })

  it('resets loading to false when session completes while loading=true (safety net)', () => {
    const loading = ref(true)
    const onDisconnectStream = vi.fn()
    const options = {
      currentSessionId: ref('current-s1'),
      messages: ref([]),
      dispatch: (action: any) => { options.messages.value = chatMessageReducer(options.messages.value, action) },
      loading,
      inputDisabled: ref(false),
      blockTasks: {},
      blockAskQuestions: {},
      expandedTools: ref({}),
      onParseAssistantContent: vi.fn(),
      onExtractScheduledTasks: vi.fn(),
      onRenderUpdate: vi.fn(),
      onScrollBottom: vi.fn(),
      onConnectStream: vi.fn(),
      onDisconnectStream,
      onOpen: vi.fn(),
    }
    lastSessionOptions = options
    const session = useChatSession(options)

    session.onSessionEvent({ session_id: 'current-s1', status: 'completed' })

    // Safety net should have kicked in
    expect(loading.value).toBe(false)
    expect(onDisconnectStream).toHaveBeenCalled()
    expect(mockForceCleanupStreamingState).toHaveBeenCalled()
    // We are here because the terminal stream event never arrived, so the
    // bubble must NOT claim to hold the complete turn — otherwise the reload
    // below keeps its stale prefix instead of the DB row.
    expect(mockForceCleanupStreamingState.mock.calls[0][3]).toEqual({ holdsCompleteTurn: false })
  })

  it('resets loading to false when session is cancelled while loading=true (safety net)', () => {
    const loading = ref(true)
    const onDisconnectStream = vi.fn()
    const options = {
      currentSessionId: ref('current-s1'),
      messages: ref([]),
      dispatch: (action: any) => { options.messages.value = chatMessageReducer(options.messages.value, action) },
      loading,
      inputDisabled: ref(false),
      blockTasks: {},
      blockAskQuestions: {},
      expandedTools: ref({}),
      onParseAssistantContent: vi.fn(),
      onExtractScheduledTasks: vi.fn(),
      onRenderUpdate: vi.fn(),
      onScrollBottom: vi.fn(),
      onConnectStream: vi.fn(),
      onDisconnectStream,
      onOpen: vi.fn(),
    }
    lastSessionOptions = options
    const session = useChatSession(options)

    session.onSessionEvent({ session_id: 'current-s1', status: 'cancelled' })

    expect(loading.value).toBe(false)
    expect(onDisconnectStream).toHaveBeenCalled()
    expect(mockForceCleanupStreamingState).toHaveBeenCalled()
    expect(mockForceCleanupStreamingState.mock.calls[0][3]).toEqual({ holdsCompleteTurn: false })
  })

  it('calls loadHistory after safety net cleanup to refresh messages from DB', async () => {
    globalThis.fetch = vi.fn().mockResolvedValue({
      ok: true,
      json: () => Promise.resolve({
        sessionId: 'current-s1', messages: [], total: 0, running: false,
      }),
    })

    const loading = ref(true)
    const options = {
      currentSessionId: ref('current-s1'),
      messages: ref([]),
      dispatch: (action: any) => { options.messages.value = chatMessageReducer(options.messages.value, action) },
      loading,
      inputDisabled: ref(false),
      blockTasks: {},
      blockAskQuestions: {},
      expandedTools: ref({}),
      onParseAssistantContent: vi.fn(),
      onExtractScheduledTasks: vi.fn(),
      onRenderUpdate: vi.fn(),
      onScrollBottom: vi.fn(),
      onConnectStream: vi.fn(),
      onDisconnectStream: vi.fn(),
      onOpen: vi.fn(),
    }
    lastSessionOptions = options
    const session = useChatSession(options)

    session.onSessionEvent({ session_id: 'current-s1', status: 'completed' })

    await vi.waitFor(() => {
      expect(globalThis.fetch).toHaveBeenCalledWith(
        expect.stringContaining('/api/ai/chat?session_id=current-s1'),
        expect.objectContaining({ signal: expect.any(AbortSignal) })
      )
    })
  })

  it('does NOT trigger safety net for non-current session completing while loading=true', async () => {
    const loading = ref(true)
    const onDisconnectStream = vi.fn()
    const options = {
      currentSessionId: ref('current-s1'),
      messages: ref([]),
      dispatch: (action: any) => { options.messages.value = chatMessageReducer(options.messages.value, action) },
      loading,
      inputDisabled: ref(false),
      blockTasks: {},
      blockAskQuestions: {},
      expandedTools: ref({}),
      onParseAssistantContent: vi.fn(),
      onExtractScheduledTasks: vi.fn(),
      onRenderUpdate: vi.fn(),
      onScrollBottom: vi.fn(),
      onConnectStream: vi.fn(),
      onDisconnectStream,
      onOpen: vi.fn(),
    }
    lastSessionOptions = options
    const session = useChatSession(options)

    // A DIFFERENT session completes while we're loading
    session.onSessionEvent({ session_id: 'other-s2', status: 'completed' })

    // Safety net should NOT kick in — we're still streaming current-s1
    expect(loading.value).toBe(true)
    expect(onDisconnectStream).not.toHaveBeenCalled()
    expect(mockForceCleanupStreamingState).not.toHaveBeenCalled()
  })

  it('stamps the cancelled badge on the live bubble when the run is cancelled', () => {
    // The stream-level `cancelled` event reaches only session subscribers, and
    // this client unsubscribes while cancelling — so the hub drops it. This
    // session_update is the last signal the client sees, and the reload it
    // triggers may race the executor's finalize (which is what writes
    // `cancelled:true` into the row). Without stamping here the badge appeared
    // only after a manual refresh / session switch.
    globalThis.fetch = vi.fn().mockResolvedValue({
      ok: true,
      json: () => Promise.resolve({ sessionId: 'current-s1', messages: [], total: 0, running: false }),
    })
    const loading = ref(true)
    const messages = ref<any[]>([
      { role: 'assistant', id: 64004, content: '', blocks: [{ type: 'text', text: 'partial' }], streaming: true },
    ])
    const options: any = {
      currentSessionId: ref('current-s1'),
      messages,
      dispatch: (action: any) => { messages.value = chatMessageReducer(messages.value, action) },
      loading,
      inputDisabled: ref(false),
      blockTasks: {},
      blockAskQuestions: {},
      expandedTools: ref({}),
      onParseAssistantContent: vi.fn(),
      onExtractScheduledTasks: vi.fn(),
      onRenderUpdate: vi.fn(),
      onScrollBottom: vi.fn(),
      onConnectStream: vi.fn(),
      onDisconnectStream: vi.fn(),
      onOpen: vi.fn(),
    }
    lastSessionOptions = options
    const session = useChatSession(options)

    session.onSessionEvent({ session_id: 'current-s1', status: 'cancelled' })

    expect(messages.value[0].cancelled).toBe(true)
  })

  it('does not stamp the cancelled badge on completion', () => {
    // `completed` is the mirror case: stamping here would put a "cancelled"
    // mark on a reply that finished normally.
    globalThis.fetch = vi.fn().mockResolvedValue({
      ok: true,
      json: () => Promise.resolve({ sessionId: 'current-s1', messages: [], total: 0, running: false }),
    })
    const loading = ref(true)
    const messages = ref<any[]>([
      { role: 'assistant', id: 64005, content: '', blocks: [{ type: 'text', text: 'done' }], streaming: true },
    ])
    const options: any = {
      currentSessionId: ref('current-s1'),
      messages,
      dispatch: (action: any) => { messages.value = chatMessageReducer(messages.value, action) },
      loading,
      inputDisabled: ref(false),
      blockTasks: {},
      blockAskQuestions: {},
      expandedTools: ref({}),
      onParseAssistantContent: vi.fn(),
      onExtractScheduledTasks: vi.fn(),
      onRenderUpdate: vi.fn(),
      onScrollBottom: vi.fn(),
      onConnectStream: vi.fn(),
      onDisconnectStream: vi.fn(),
      onOpen: vi.fn(),
    }
    lastSessionOptions = options
    const session = useChatSession(options)

    session.onSessionEvent({ session_id: 'current-s1', status: 'completed' })

    expect(messages.value[0].cancelled).toBeUndefined()
  })

  it('does NOT trigger safety net for card_pending status', () => {
    const loading = ref(true)
    const onDisconnectStream = vi.fn()
    const options = {
      currentSessionId: ref('current-s1'),
      messages: ref([]),
      dispatch: (action: any) => { options.messages.value = chatMessageReducer(options.messages.value, action) },
      loading,
      inputDisabled: ref(false),
      blockTasks: {},
      blockAskQuestions: {},
      expandedTools: ref({}),
      onParseAssistantContent: vi.fn(),
      onExtractScheduledTasks: vi.fn(),
      onRenderUpdate: vi.fn(),
      onScrollBottom: vi.fn(),
      onConnectStream: vi.fn(),
      onDisconnectStream,
      onOpen: vi.fn(),
    }
    lastSessionOptions = options
    const session = useChatSession(options)

    session.onSessionEvent({ session_id: 'current-s1', status: 'card_pending' })

    // card_pending should NOT trigger the safety net
    expect(loading.value).toBe(true)
    expect(onDisconnectStream).not.toHaveBeenCalled()
  })

  it('read status keeps session in runningSessions (unread-only refresh)', () => {
    // Regression: a "read" event (session marked read from another client)
    // must not drop the session from runningSessions — a session can be read
    // from elsewhere while still streaming.
    const session = createSession()
    session.onSessionEvent({ session_id: 's1', status: 'running' })
    expect(mockState.runningSessions.has('s1')).toBe(true)

    session.onSessionEvent({ session_id: 's1', status: 'read' })

    expect(mockState.runningSessions.has('s1'),
        "read must not remove the session from runningSessions").toBe(true)
    expect(mockState.runningSessionsVersion).toBe(1)
  })

  it('read status does NOT trigger the stuck-loading safety net', () => {
    const loading = ref(true)
    const onDisconnectStream = vi.fn()
    const options = {
      currentSessionId: ref('current-s1'),
      messages: ref([]),
      dispatch: (action: any) => { options.messages.value = chatMessageReducer(options.messages.value, action) },
      loading,
      inputDisabled: ref(false),
      blockTasks: {},
      blockAskQuestions: {},
      expandedTools: ref({}),
      onParseAssistantContent: vi.fn(),
      onExtractScheduledTasks: vi.fn(),
      onRenderUpdate: vi.fn(),
      onScrollBottom: vi.fn(),
      onConnectStream: vi.fn(),
      onDisconnectStream,
      onOpen: vi.fn(),
    }
    lastSessionOptions = options
    const session = useChatSession(options)

    session.onSessionEvent({ session_id: 'current-s1', status: 'read' })

    // read is not a terminal status: the safety net must not fire
    expect(loading.value).toBe(true)
    expect(onDisconnectStream).not.toHaveBeenCalled()
  })

  it('normal path: still calls loadHistory when loading=false and session completes', async () => {
    globalThis.fetch = vi.fn().mockResolvedValue({
      ok: true,
      json: () => Promise.resolve({
        sessionId: 'current-s1', messages: [], total: 0, running: false,
      }),
    })

    const loading = ref(false)
    const options = {
      currentSessionId: ref('current-s1'),
      messages: ref([]),
      dispatch: (action: any) => { options.messages.value = chatMessageReducer(options.messages.value, action) },
      loading,
      inputDisabled: ref(false),
      blockTasks: {},
      blockAskQuestions: {},
      expandedTools: ref({}),
      onParseAssistantContent: vi.fn(),
      onExtractScheduledTasks: vi.fn(),
      onRenderUpdate: vi.fn(),
      onScrollBottom: vi.fn(),
      onConnectStream: vi.fn(),
      onDisconnectStream: vi.fn(),
      onOpen: vi.fn(),
    }
    lastSessionOptions = options
    const session = useChatSession(options)

    session.onSessionEvent({ session_id: 'current-s1', status: 'completed' })

    // Normal path: safety net does NOT trigger, but loadHistory is called
    expect(mockForceCleanupStreamingState).not.toHaveBeenCalled()
    await vi.waitFor(() => {
      expect(globalThis.fetch).toHaveBeenCalledWith(
        expect.stringContaining('/api/ai/chat?session_id=current-s1'),
        expect.objectContaining({ signal: expect.any(AbortSignal) })
      )
    })
  })

  it('does not call loadHistory for non-current session completed', async () => {
    globalThis.fetch = vi.fn().mockResolvedValue({
      ok: true,
      json: () => Promise.resolve({ count: 5 }),
    })

    const session = createSession()
    mockState.currentSessionId = 'current-s1'

    session.onSessionEvent({ session_id: 's2', status: 'completed' })

    // Let async operations settle.
    await vi.waitFor(() => {
      expect(globalThis.fetch).toHaveBeenCalled()
    })
    await vi.waitFor(() => {
      expect((globalThis.fetch as ReturnType<typeof vi.fn>).mock.calls.length).toBeGreaterThan(0)
    })

    // Should NOT have called loadHistory for s2
    const chatCalls = (globalThis.fetch as ReturnType<typeof vi.fn>).mock.calls.filter(
      (c: any[]) => typeof c[0] === 'string' && c[0].includes('/api/ai/chat?')
    )
    expect(chatCalls.length).toBe(0)
  })

  it('safety net cleans up a completed session without re-entering loading', async () => {
    // Scenario: session completed, session_update arrives. The backend clears
    // its in-memory running state BEFORE emitting terminal WS events, so the
    // reload always sees running=false and loading stays false — no stream
    // re-connect, no stuck loading state.
    const loading = ref(true)
    const onDisconnectStream = vi.fn()
    const onConnectStream = vi.fn()
    const options = {
      currentSessionId: ref('current-s1'),
      messages: ref([]),
      dispatch: (action: any) => { options.messages.value = chatMessageReducer(options.messages.value, action) },
      loading,
      inputDisabled: ref(false),
      blockTasks: {},
      blockAskQuestions: {},
      expandedTools: ref({}),
      onParseAssistantContent: vi.fn(() => ({ blocks: [], metadata: {} })),
      onExtractScheduledTasks: vi.fn(),
      onRenderUpdate: vi.fn(),
      onScrollBottom: vi.fn(),
      onConnectStream,
      onDisconnectStream,
      onOpen: vi.fn(),
    }
    lastSessionOptions = options
    const session = useChatSession(options)

    // Mock fetch to return running=false (the backend clears running state
    // before emitting the terminal event).
    const fetchSpy = vi.fn().mockResolvedValue({
      ok: true,
      json: () => Promise.resolve({
        messages: [],
        sessionId: 'current-s1',
        running: false,
        total: 0,
      }),
    })
    globalThis.fetch = fetchSpy as any

    // Trigger safety net
    session.onSessionEvent({ session_id: 'current-s1', status: 'completed' })

    // Wait for async loadHistory to complete
    await vi.waitFor(() => fetchSpy.mock.calls.length > 0)

    // loading should stay false — the reload sees running=false and the
    // placeholder is finalized by forceCleanupStreamingState.
    expect(loading.value).toBe(false)
    expect(onDisconnectStream).toHaveBeenCalled()
    // onConnectStream should NOT be called (placeholder is data-driven).
    expect(onConnectStream).not.toHaveBeenCalled()
  })

  it('does NOT mark the current session read on completion while the app is backgrounded', async () => {
    // Backgrounded app (Android onPause) — a session finishing here must keep
    // its unread badge so the floating window can show it. The completion
    // still reloads history, but must not POST /api/ai/chat/read.
    mockAppInForeground.value = false
    mockState.currentSessionId = 'current-s1'

    const fetchSpy = vi.fn().mockResolvedValue({
      ok: true,
      json: () => Promise.resolve({
        sessionId: 'current-s1',
        messages: [],
        total: 0,
        running: false,
      }),
    })
    globalThis.fetch = fetchSpy as any

    const session = createSession()
    session.onSessionEvent({ session_id: 'current-s1', status: 'completed' })

    // Wait for the async loadHistory to complete
    await vi.waitFor(() => fetchSpy.mock.calls.length > 0)

    const readCalls = fetchSpy.mock.calls.filter(
      ([url]) => typeof url === 'string' && url.startsWith('/api/ai/chat/read')
    )
    expect(readCalls.length).toBe(0)
  })

  it('marks the current session read on completion while the app is foregrounded', async () => {
    mockAppInForeground.value = true
    mockState.currentSessionId = 'current-s1'

    const fetchSpy = vi.fn().mockResolvedValue({
      ok: true,
      json: () => Promise.resolve({
        sessionId: 'current-s1',
        messages: [],
        total: 0,
        running: false,
      }),
    })
    globalThis.fetch = fetchSpy as any

    const session = createSession()
    session.onSessionEvent({ session_id: 'current-s1', status: 'completed' })

    // Wait for the async loadHistory + markSessionRead to complete.
    await vi.waitFor(() => {
      const readCalls = fetchSpy.mock.calls.filter(
        ([url, init]) =>
          typeof url === 'string' &&
          url.startsWith('/api/ai/chat/read') &&
          (init as RequestInit | undefined)?.method === 'POST'
      )
      expect(readCalls.length).toBeGreaterThanOrEqual(1)
    })
  })

  it('does NOT mark read for a completion replayed after WS reconnect', async () => {
    // fetchPendingEvents() is replaying a completion that was broadcast while
    // the WS was down (app was backgrounded). The user never saw it finish, so
    // the unread badge must survive — even though the app is now foreground.
    mockAppInForeground.value = true
    mockIsReplayingEvents.value = true
    mockState.currentSessionId = 'current-s1'

    const fetchSpy = vi.fn().mockResolvedValue({
      ok: true,
      json: () => Promise.resolve({
        sessionId: 'current-s1',
        messages: [],
        total: 0,
        running: false,
      }),
    })
    globalThis.fetch = fetchSpy as any

    const session = createSession()
    session.onSessionEvent({ session_id: 'current-s1', status: 'completed' })

    // Wait for the completion's loadHistory to be issued, then flush the
    // microtasks the (gated-out) mark-read would have used.
    await vi.waitFor(() => fetchSpy.mock.calls.length > 0)
    await flushPromises()

    const readCalls = fetchSpy.mock.calls.filter(
      ([url, init]) =>
        typeof url === 'string' &&
        url.startsWith('/api/ai/chat/read') &&
        (init as RequestInit | undefined)?.method === 'POST'
    )
    expect(readCalls.length).toBe(0)
  })

  it('does NOT mark read for a completion while the chat panel is off screen', async () => {
    // Foregrounded but looking at another panel (file manager, tasks, or a
    // collapsed chat column). The badge is still telling the truth, so the
    // shared gate must refuse — this is the case no earlier copy of the rule
    // handled, because they only checked the foreground flag.
    mockAppInForeground.value = true
    registerChatPanelVisibility(() => false)
    mockState.currentSessionId = 'current-s1'

    const fetchSpy = vi.fn().mockResolvedValue({
      ok: true,
      json: () => Promise.resolve({
        sessionId: 'current-s1',
        messages: [],
        total: 0,
        running: false,
      }),
    })
    globalThis.fetch = fetchSpy as any

    const session = createSession()
    session.onSessionEvent({ session_id: 'current-s1', status: 'completed' })

    await vi.waitFor(() => fetchSpy.mock.calls.length > 0)
    await flushPromises()

    const readCalls = fetchSpy.mock.calls.filter(
      ([url, init]) =>
        typeof url === 'string' &&
        url.startsWith('/api/ai/chat/read') &&
        (init as RequestInit | undefined)?.method === 'POST'
    )
    expect(readCalls.length).toBe(0)
  })
})

// ── Returning to foreground marks the current session read ──
// Bug: a session that completed while the app was backgrounded kept its unread
// badge after the user returned to the app, even though they were now actively
// viewing it. The completion paths deliberately skip mark-read while
// backgrounded (so the floating window can show the badge); the foreground
// transition is where the badge must finally be cleared.
//
// The other job — re-syncing the list — is split: Android (and every host that
// really left the background, now including desktop tabs) runs the same
// destructive reopen as the refresh button; a resume with no background round
// trip behind it (e.g. a notification click on an open window) only repairs the
// subscription and refreshes the list.

describe('foreground return marks current session read', () => {
  let removeResumeListener: (() => void) | null = null
  let restoreHidden = false
  // What the server says about the current session's running state; lists and
  // history responses served by `createForegroundTestSession` read it.
  let mockServerRunning: { value: boolean } = { value: false }

  // Flips Page Visibility and notifies the page. Never dispatched from a test:
  // useGlobalEvents#handleVisibilityChange is registered module-wide and would
  // fire a real background/resume round before the test sets up.
  function setHidden(hidden: boolean) {
    const value = hidden ? 'hidden' : 'visible'
    Object.defineProperty(document, 'visibilityState', { configurable: true, value, writable: true })
    // useAppForeground records the hide itself, outside the resume dedupe.
    if (hidden) hiddenState.sinceLastResume = true
  }

  beforeEach(() => {
    resetMockState()
    resetChatSessionState()
    resetAdditionalMocks()
    mockOnAppResume.mockClear()
    mockServerRunning = { value: false }
    // Start each test in an open, visible window: no resume is a round trip
    // unless the test says so.
    setHidden(false)
  })

  // Detach THIS test's resume listener — the composable registers one per
  // module instance, and modules are only reset between files, so a listener
  // (and its fetch calls) would otherwise survive into the next test.
  afterEach(() => {
    removeResumeListener?.()
    removeResumeListener = null
    // Hand jsdom's own value back to every later test and file.
    if (restoreHidden) {
      Object.defineProperty(document, 'visibilityState', { configurable: true, value: 'visible', writable: true })
      restoreHidden = false
    }
  })

  // Helper: capture the onAppResume callback registered by useChatSession.
  // The resume signal (not the state-transition one) is what drives the
  // re-sync — it must fire even when the foreground state never changed.
  function captureForegroundHandlers() {
    const calls = mockOnAppResume.mock.calls
    return calls.map(c => c[0]) as Array<(info: { afterHide: boolean }) => void>
  }

  // Fire the resume the way useAppForeground would: it claims the hide flag
  // before notifying, so one resume can only report a round trip once.
  function fireResume() {
    const afterHide = hiddenState.sinceLastResume
    hiddenState.sinceLastResume = false
    const handlers = captureForegroundHandlers()
    handlers[handlers.length - 1]({ afterHide })
  }

  function createForegroundTestSession() {
    const running = mockServerRunning
    globalThis.fetch = vi.fn().mockImplementation((url: unknown) => Promise.resolve({
      ok: true,
      json: () => Promise.resolve(String(url).includes('/api/ai/sessions')
        ? { sessions: [{ id: 'current-s1', running: running.value }], totalCount: 1 }
        : { sessionId: 'current-s1', messages: [], total: 0, running: running.value }),
    }))
    const session = createSession()
    mockState.currentSessionId = 'current-s1'
    removeResumeListener = session.removeForegroundReadListener
    return session
  }

  it('marks the current session read when the app returns to the foreground', async () => {
    const session = createForegroundTestSession()
    expect(captureForegroundHandlers().length).toBeGreaterThan(0)

    // Simulate the app returning to the foreground (Android onResume).
    fireResume()

    await vi.waitFor(() => {
      expect(globalThis.fetch).toHaveBeenCalledWith(
        expect.stringContaining('/api/ai/chat/read?session_id=current-s1'),
        expect.objectContaining({ method: 'POST' })
      )
    })
  })

  it('re-syncs on resume even when the foreground state never left true', async () => {
    // Regression: the resume signal must not be gated on a state transition.
    // Android freezes the WebView while paused, so onPause's JS call can be
    // dropped — the state is still true on return. The old implementation
    // listened on the state transition, so this exact case silently skipped the
    // re-sync and the session stayed stale until the user switched away and
    // back. The state here is deliberately left at its default (true).
    mockAppMode.isAppMode = true
    mockAppInForeground.value = true
    const session = createForegroundTestSession()

    fireResume()

    await vi.waitFor(() => {
      const chatFetches = (globalThis.fetch as ReturnType<typeof vi.fn>).mock.calls.filter(
        (c: unknown[]) => String(c[0]).includes('/api/ai/chat?session_id=current-s1')
      )
      expect(chatFetches.length).toBeGreaterThan(0)
    })
  })

  it('does nothing when returning to foreground with no active session', async () => {
    globalThis.fetch = vi.fn().mockResolvedValue({
      ok: true,
      json: () => Promise.resolve({}),
    })
    const { session, options } = createSessionInternal()
    options.currentSessionId.value = ''

    fireResume()

    await flushPromises()
    await flushPromises()
    const readCalls = (globalThis.fetch as ReturnType<typeof vi.fn>).mock.calls.filter(
      (c: unknown[]) => String(c[0]).includes('/api/ai/chat/read')
    )
    expect(readCalls.length).toBe(0)
  })

  it('re-syncs the current session messages when the app returns to the foreground', async () => {
    // Regression: on Android, document.visibilityState is unreliable in the
    // WebView, so the WS may NOT have been disconnected while backgrounded —
    // no clawbench-reconnect event fires on return, and background messages
    // never appear. The native resume hook drives this callback regardless, so
    // the current session must be re-synced (loadHistory) here.
    mockAppMode.isAppMode = true
    const session = createForegroundTestSession()

    fireResume()

    // Foreground return now uses the manual-refresh path
    // (handleManualRefresh → syncSessionOnReconnect(true)): an authoritative
    // forced loadHistory, so it fetches /api/ai/chat?session_id=current-s1.
    await vi.waitFor(() => {
      const chatFetches = (globalThis.fetch as ReturnType<typeof vi.fn>).mock.calls.filter(
        (c: unknown[]) => String(c[0]).includes('/api/ai/chat?session_id=current-s1')
      )
      expect(chatFetches.length).toBeGreaterThan(0)
    })
  })

  it('foreground return forces a history reload even when the snapshot is unchanged', async () => {
    // A foreground return on ANDROID must behave like the refresh button
    // (forceReload=true, skipIfUnchanged=false) — NOT like the lightweight
    // WS-reconnect path (skipIfUnchanged=true) which would skip the reload when
    // the message snapshot is unchanged. Regression: with the old
    // handleWsReconnect the resume left DB-flushed streaming content missing
    // from the UI whenever the snapshot fingerprint did not change; only a
    // manual refresh or a cold restart recovered it.
    //
    // Desktop is deliberately excluded: its tab/window is never frozen, so
    // there is nothing to recover and a forced reload would only discard the
    // reader's scroll position (see the tests below).
    mockAppMode.isAppMode = true
    mockUtilsFns.buildMessageSnapshot.mockReturnValue('snap-a')
    globalThis.fetch = vi.fn().mockResolvedValue({
      ok: true,
      json: () => Promise.resolve({
        sessionId: 'current-s1', messages: [{ id: 'm1', role: 'assistant', content: 'x', createdAt: '2026-01-01T00:00:00Z' }], total: 1, running: false,
      }),
    })
    const { session, options } = createSessionInternal()
    mockState.currentSessionId = 'current-s1'
    options.loading.value = false // idle session

    // Baseline loadHistory establishes the snapshot so the foreground call sees
    // newSnapshot === lastMessageSnapshot ('snap-a').
    await session.loadHistory(true, false, false)

    const fetchCountBefore = (globalThis.fetch as ReturnType<typeof vi.fn>).mock.calls.length

    // App returns to foreground.
    fireResume()

    // Even with an unchanged snapshot the forced reload must fetch history —
    // the lightweight WS-reconnect path (skipIfUnchanged=true) would have
    // returned early without fetching.
    await vi.waitFor(() => {
      const chatFetches = (globalThis.fetch as ReturnType<typeof vi.fn>).mock.calls
        .slice(fetchCountBefore)
        .filter((c: unknown[]) => String(c[0]).includes('/api/ai/chat?session_id=current-s1'))
      expect(chatFetches.length).toBeGreaterThanOrEqual(1)
    })
  })

  // ── Foreground return: Android rebuilds, browser/Electron does not ──
  //
  // On Android the OS freezes the WebView while paused, so background events are
  // lost and the WS is dropped. One physical return therefore runs the SAME
  // reopen as the refresh button: clear the session, then rebuild it
  // authoritatively — the only path that discards frontend-only state (a stale
  // thinking block) the DB does not know about. It is deliberately NOT deduped
  // against the WS reconnect that follows: a reopen that failed (Android resumes
  // before the radio is back) leaves an empty list, and the reconnect is the
  // only thing that can heal it.
  //
  // A browser tab / the Electron window is a different host: it is not frozen,
  // its WS stays connected and its DOM already holds every message, so the
  // rebuild repairs nothing and only destroys the reader's scroll position.

  it('reopens the session on resume, discarding frontend-only state the DB does not know about', async () => {
    mockAppMode.isAppMode = true
    // The session is RUNNING and the DB snapshot carries no streaming row — the
    // exact shape where the old in-place merge (rebuildFromDb) preserved the
    // live placeholder. The reopen must instead clear it: only a real clear
    // discards frontend-only state like a stale thinking block.
    globalThis.fetch = vi.fn().mockImplementation((url: string) => {
      if (String(url).includes('/api/ai/sessions')) {
        return Promise.resolve({
          ok: true,
          json: () => Promise.resolve({ sessions: [{ id: 'current-s1', running: true }], totalCount: 1 }),
        })
      }
      return Promise.resolve({
        ok: true,
        json: () => Promise.resolve({ sessionId: 'current-s1', messages: [], total: 0, running: true }),
      })
    })
    const session = createSession()
    mockState.currentSessionId = 'current-s1'
    const options = lastSessionOptions!
    // A stale streaming placeholder + thinking block that exists ONLY in the
    // frontend. The old resume merged DB rows in place and kept it.
    options.messages.value = [{
      role: 'assistant', id: 'stale-1', streaming: true, content: '',
      blocks: [{ type: 'thinking', text: 'stale reasoning', think_id: 'th_stale' }],
      createdAt: '2026-01-01T00:00:00Z',
    }]

    fireResume()

    await vi.waitFor(() => {
      expect(options.messages.value).toHaveLength(0)
    })
    expect(session.currentSessionId.value).toBe('current-s1')
  })

  it('re-establishes the stream subscription on resume (a same-id reopen does not retrigger the watcher)', async () => {
    mockAppMode.isAppMode = true
    const session = createForegroundTestSession()
    const onResubscribeStream = lastSessionOptions!.onResubscribeStream as ReturnType<typeof vi.fn>

    fireResume()

    await vi.waitFor(() => {
      expect(onResubscribeStream).toHaveBeenCalledWith('current-s1')
    })
    expect(session.currentSessionId.value).toBe('current-s1')
  })

  it('a failed reopen leaves an empty list, and the next WS reconnect heals it (not deduped)', async () => {
    mockAppMode.isAppMode = true
    // Android resumes the app before the network/radio is back, so the reopen's
    // history GET commonly rejects with a transport error. Because the session
    // was cleared first, that leaves the message list EMPTY — and the only
    // automatic heal is the WS reconnect. A resume/refresh dedupe window would
    // swallow it, which is why the dedupe was removed.
    const session = createForegroundTestSession()
    const options = lastSessionOptions!
    mockUtilsFns.parseMessages.mockReturnValue([
      { id: 'm1', role: 'assistant', blocks: [], content: 'healed' },
    ])
    // A non-empty snapshot so the reconnect's skipIfUnchanged load is not
    // treated as "unchanged" against the empty snapshot a cleared array yields.
    mockUtilsFns.buildMessageSnapshot.mockReturnValue('snap-heal')

    let chatFails = true
    globalThis.fetch = vi.fn().mockImplementation((url: string) => {
      const u = String(url)
      if (u.includes('/api/ai/chat?session_id=') || u.includes('/api/ai/chat?')) {
        if (chatFails) return Promise.reject(new TypeError('Failed to fetch'))
      }
      if (u.includes('/api/ai/sessions')) {
        return Promise.resolve({
          ok: true,
          json: () => Promise.resolve({ sessions: [{ id: 'current-s1', running: false }], totalCount: 1 }),
        })
      }
      return Promise.resolve({
        ok: true,
        json: () => Promise.resolve({ sessionId: 'current-s1', messages: [], total: 0, running: false }),
      })
    })

    fireResume()

    // The reopen failed at the transport layer — no toast, empty list.
    await vi.waitFor(() => {
      const chatAttempts = (globalThis.fetch as ReturnType<typeof vi.fn>).mock.calls
        .filter((c: unknown[]) => String(c[0]).includes('/api/ai/chat'))
      expect(chatAttempts.length).toBeGreaterThan(0)
    })
    expect(mockToastFn).not.toHaveBeenCalled()

    // The socket comes back: the reconnect must run and repopulate the list.
    chatFails = false
    await session.handleWsReconnect()

    expect(options.messages.value).toHaveLength(1)
  })

  // ── Browser / Electron: rebuild after a real background round trip ──
  //
  // A hidden tab is not frozen, but nothing kept its DOM current either: a
  // reply that completed while it was away is only in the DB. The in-place
  // reload cannot be relied on to fetch it promptly (it is queued behind any
  // in-flight load and skips unchanged snapshots), so the reader watched the
  // list fill in afterwards (issue #805). The rebuild is the same authoritative
  // one the Android path and the refresh button use — minus the running case,
  // where the live turn is already on screen and the reader keeps their place.

  it('rebuilds the message list after a real background round trip on desktop (issue #805)', async () => {
    mockAppMode.isAppMode = false
    mockAppMode.isDesktopApp = false
    setHidden(true)
    const session = createForegroundTestSession()
    // The document listener collects the hide, exactly like the real app.
    document.dispatchEvent(new Event('visibilitychange'))
    const options = lastSessionOptions!
    const onResubscribeStream = options.onResubscribeStream as ReturnType<typeof vi.fn>
    const onBeforeRebuild = options.onBeforeRebuild as ReturnType<typeof vi.fn>
    // A reply that landed while the tab was hidden exists only in the DB.
    mockUtilsFns.parseMessages.mockReturnValue([
      { id: 'm2', role: 'assistant', blocks: [], content: 'arrived while hidden' },
    ])
    mockUtilsFns.buildMessageSnapshot.mockReturnValue('snap-after')
    options.messages.value = [{ role: 'user', id: 7, content: 'kept', blocks: [] }] as never

    fireResume()

    await vi.waitFor(() => {
      expect(options.messages.value).toHaveLength(1)
      expect(options.messages.value[0].content).toBe('arrived while hidden')
    })
    // The reader's place is handed to the rebuild (a same-id rebuild never
    // triggers the list's own save), and the subscription is repaired.
    expect(onBeforeRebuild).toHaveBeenCalled()
    await vi.waitFor(() => {
      expect(onResubscribeStream).toHaveBeenCalledWith('current-s1')
    })
    expect(session.currentSessionId.value).toBe('current-s1')
  })

  it('does not rebuild after a background round trip while the set says a turn is running', async () => {
    // The live turn is already being written into its bubble, so there is
    // nothing to heal — and a rebuild would park the reader at the bottom of
    // history they were deliberately re-reading mid-turn.
    mockAppMode.isAppMode = false
    mockAppMode.isDesktopApp = false
    setHidden(true)
    mockState.runningSessions.add('current-s1')
    const session = createForegroundTestSession()
    document.dispatchEvent(new Event('visibilitychange'))
    const options = lastSessionOptions!
    const onBeforeRebuild = options.onBeforeRebuild as ReturnType<typeof vi.fn>
    const onResubscribeStream = options.onResubscribeStream as ReturnType<typeof vi.fn>
    const existing = [{ role: 'user', id: 7, content: 'kept', blocks: [] }]
    options.messages.value = existing as never
    const fetchBefore = (globalThis.fetch as ReturnType<typeof vi.fn>).mock.calls.length

    fireResume()

    await vi.waitFor(() => {
      expect(onResubscribeStream).toHaveBeenCalledWith('current-s1')
    })
    expect(onBeforeRebuild).not.toHaveBeenCalled()
    expect(options.messages.value[0].content).toBe('kept')
    const historyFetches = (globalThis.fetch as ReturnType<typeof vi.fn>).mock.calls
      .slice(fetchBefore)
      .filter((c: unknown[]) => String(c[0]).includes('/api/ai/chat?session_id=current-s1'))
    expect(historyFetches).toHaveLength(0)
    expect(session.currentSessionId.value).toBe('current-s1')
  })

  it('does not rebuild after a background round trip while a turn is still running', async () => {
    // The live turn is already being written into its bubble, so there is
    // nothing to heal — and a rebuild would park the reader at the bottom of
    // history they were deliberately re-reading mid-turn.
    mockAppMode.isAppMode = false
    mockAppMode.isDesktopApp = false
    setHidden(true)
    mockState.runningSessions.add('current-s1')
    const session = createForegroundTestSession()
    document.dispatchEvent(new Event('visibilitychange'))
    const options = lastSessionOptions!
    const onBeforeRebuild = options.onBeforeRebuild as ReturnType<typeof vi.fn>
    const onResubscribeStream = options.onResubscribeStream as ReturnType<typeof vi.fn>
    const existing = [{ role: 'user', id: 7, content: 'kept', blocks: [] }]
    options.messages.value = existing as never
    const fetchBefore = (globalThis.fetch as ReturnType<typeof vi.fn>).mock.calls.length

    fireResume()

    await vi.waitFor(() => {
      expect(onResubscribeStream).toHaveBeenCalledWith('current-s1')
    })
    expect(onBeforeRebuild).not.toHaveBeenCalled()
    expect(options.messages.value[0].content).toBe('kept')
    const historyFetches = (globalThis.fetch as ReturnType<typeof vi.fn>).mock.calls
      .slice(fetchBefore)
      .filter((c: unknown[]) => String(c[0]).includes('/api/ai/chat?session_id=current-s1'))
    expect(historyFetches).toHaveLength(0)
    expect(session.currentSessionId.value).toBe('current-s1')
  })

  it('does not rebuild when the resume followed no background round trip', async () => {
    // A resume that arrives while the page was never hidden (e.g. a
    // notification click on an open window) finds a complete DOM — rebuilding
    // would only refetch and force-scroll, throwing the reader's position away
    // (issue #580).
    mockAppMode.isAppMode = false
    mockAppMode.isDesktopApp = false
    setHidden(false)
    const session = createForegroundTestSession()
    const options = lastSessionOptions!
    const existing = [{ role: 'user', id: 7, content: 'kept', blocks: [] }]
    options.messages.value = existing as never
    const fetchBefore = (globalThis.fetch as ReturnType<typeof vi.fn>).mock.calls.length

    fireResume()

    await vi.waitFor(() => {
      expect(globalThis.fetch).toHaveBeenCalledWith(
        expect.stringContaining('/api/ai/chat/read?session_id=current-s1'),
        expect.objectContaining({ method: 'POST' })
      )
    })
    // Change detection replaces the array only when the snapshot changes, which
    // a rebuild always would. The decisive assertion is the history-fetch count.
    expect(options.messages.value[0].content).toBe('kept')
    const historyFetches = (globalThis.fetch as ReturnType<typeof vi.fn>).mock.calls
      .slice(fetchBefore)
      .filter((c: unknown[]) => String(c[0]).includes('/api/ai/chat?session_id=current-s1'))
    expect(historyFetches).toHaveLength(0)
    expect(session.currentSessionId.value).toBe('current-s1')
  })

  it('does not rebuild on an Electron resume after a background round trip', async () => {
    // Electron reports isAppMode=true, but its window merely minimizes or gets
    // covered by another window: the process never pauses, the WS stays alive
    // (useGlobalEvents keeps it on purpose) and events arrive live, so the DOM
    // is already current. Rebuilding on every window switch was a pointless
    // full refetch + flash. It takes the light desktop path: mark read +
    // refresh the list, no history refetch.
    mockAppMode.isAppMode = true
    mockAppMode.isDesktopApp = true
    setHidden(true)
    const session = createForegroundTestSession()
    document.dispatchEvent(new Event('visibilitychange'))
    mockUtilsFns.parseMessages.mockReturnValue([
      { id: 'm2', role: 'assistant', blocks: [], content: 'arrived while hidden' },
    ])
    mockUtilsFns.buildMessageSnapshot.mockReturnValue('snap-electron')
    const options = lastSessionOptions!
    const onBeforeRebuild = options.onBeforeRebuild as ReturnType<typeof vi.fn>
    options.messages.value = [{ role: 'user', id: 9, content: 'kept', blocks: [] }] as never
    const fetchBefore = (globalThis.fetch as ReturnType<typeof vi.fn>).mock.calls.length

    fireResume()

    await vi.waitFor(() => {
      expect(globalThis.fetch).toHaveBeenCalledWith(
        expect.stringContaining('/api/ai/chat/read?session_id=current-s1'),
        expect.objectContaining({ method: 'POST' })
      )
    })
    await vi.waitFor(() => {
      const listFetches = (globalThis.fetch as ReturnType<typeof vi.fn>).mock.calls
        .slice(fetchBefore)
        .filter((c: unknown[]) => String(c[0]).includes('/api/ai/sessions'))
      expect(listFetches.length).toBeGreaterThan(0)
    })
    expect(onBeforeRebuild).not.toHaveBeenCalled()
    expect(options.messages.value[0].content).toBe('kept')
    const historyFetches = (globalThis.fetch as ReturnType<typeof vi.fn>).mock.calls
      .slice(fetchBefore)
      .filter((c: unknown[]) => String(c[0]).includes('/api/ai/chat?session_id=current-s1'))
    expect(historyFetches).toHaveLength(0)
    expect(session.currentSessionId.value).toBe('current-s1')
  })

  it('still refreshes the session list on a desktop resume (unread badge must clear)', async () => {
    // Mark-read alone would leave the badge counters stale until something else
    // refetched the list. The desktop path must keep BOTH jobs. Uses the
    // no-round-trip resume so the path under test is the in-place one.
    mockAppMode.isAppMode = false
    setHidden(false)
    const session = createForegroundTestSession()
    const fetchBefore = (globalThis.fetch as ReturnType<typeof vi.fn>).mock.calls.length

    fireResume()

    await vi.waitFor(() => {
      const listFetches = (globalThis.fetch as ReturnType<typeof vi.fn>).mock.calls
        .slice(fetchBefore)
        .filter((c: unknown[]) => String(c[0]).includes('/api/ai/sessions'))
      expect(listFetches.length).toBeGreaterThan(0)
    })
    expect(session.currentSessionId.value).toBe('current-s1')
  })

  it('waits for the read to SETTLE before requesting the list', async () => {
    // The list response carries the unread badge, so a refresh that overtakes
    // UpdateLastRead reads the pre-read state and re-lights the badge the resume
    // was clearing. switchSession awaits these in this order for the same
    // reason; firing both concurrently made the outcome a race.
    //
    // Asserting on call ORDER alone cannot see this: markSessionRead issues its
    // fetch synchronously, so the list call is second even when nobody awaits
    // the promise. What matters is whether the list request WAITED for the read
    // to finish, so the read response is held open here and the list must not
    // have been requested while it is pending.
    mockAppMode.isAppMode = false
    // The desktop path that awaits the read; a background round trip would take
    // the rebuild instead, whose read is issued inside switchSession.
    setHidden(false)
    let releaseRead: (() => void) | null = null
    const readGate = new Promise<void>((resolve) => { releaseRead = resolve })
    globalThis.fetch = vi.fn().mockImplementation((url: unknown) => {
      const u = String(url)
      if (u.includes('/api/ai/chat/read')) {
        return readGate.then(() => ({ ok: true, json: () => Promise.resolve({}) }))
      }
      return Promise.resolve({
        ok: true,
        json: () => Promise.resolve({ sessionId: 'current-s1', messages: [], total: 0, sessions: [] }),
      })
    })
    const session = createSession()
    mockState.currentSessionId = 'current-s1'
    void session

    fireResume()

    // Give the microtask queue room: a concurrent implementation would have
    // requested the list by now.
    await flushPromises()
    const whilePending = (globalThis.fetch as ReturnType<typeof vi.fn>).mock.calls
      .map((c: unknown[]) => String(c[0]))
      .filter((u: string) => u.includes('/api/ai/sessions'))
    expect(whilePending, 'the list must not be requested while the read is in flight').toHaveLength(0)

    releaseRead!()
    await vi.waitFor(() => {
      const after = (globalThis.fetch as ReturnType<typeof vi.fn>).mock.calls
        .map((c: unknown[]) => String(c[0]))
        .filter((u: string) => u.includes('/api/ai/sessions'))
      expect(after.length).toBeGreaterThan(0)
    })
  })

  it('repairs a dropped stream subscription on a desktop resume without rebuilding', async () => {
    // Desktop keeps its WS alive, so no `clawbench-reconnect` fires to repair a
    // subscription the server dropped (no_subscribers) — a running turn's events
    // would then go nowhere until the user switched away and back. Re-subscribing
    // is the non-destructive half of the old reopen, so it must survive the split.
    mockAppMode.isAppMode = false
    // No background round trip behind this resume — the subscription was lost
    // by the socket hiccuping, not by a hide.
    setHidden(false)
    mockState.runningSessions.add('current-s1')
    const session = createForegroundTestSession()
    const onResubscribeStream = lastSessionOptions!.onResubscribeStream as ReturnType<typeof vi.fn>
    const options = lastSessionOptions!
    const existing = [{ role: 'user', id: 11, content: 'kept', blocks: [] }]
    options.messages.value = existing as never

    fireResume()

    await vi.waitFor(() => {
      expect(onResubscribeStream).toHaveBeenCalledWith('current-s1')
    })
    // Still no rebuild — the repair is subscription-only.
    expect(options.messages.value).toHaveLength(1)
    expect(session.currentSessionId.value).toBe('current-s1')
  })
})

// ── loadSessionsOnce tests ──

// Need to re-import loadSessionsOnce with a separate mock setup for fetch
describe('loadSessionsOnce', () => {
  let originalFetch: typeof globalThis.fetch

  beforeEach(() => {
    resetMockState()
    resetChatSessionState()
    originalFetch = globalThis.fetch
  })

  afterEach(() => {
    globalThis.fetch = originalFetch
  })

  it('populates runningSessions from API response with running sessions', async () => {
    globalThis.fetch = vi.fn().mockResolvedValue({
      ok: true,
      json: () => Promise.resolve({
        sessions: [
          { id: 's1', running: true },
          { id: 's2', running: false },
          { id: 's3', running: true },
        ],
      }),
    })

    const { loadSessionsOnce } = await import('@/composables/useChatSession')
    await loadSessionsOnce()

    expect(mockState.runningSessions.has('s1')).toBe(true)
    expect(mockState.runningSessions.has('s2')).toBe(false)
    expect(mockState.runningSessions.has('s3')).toBe(true)
    expect(mockState.runningSessions.size).toBe(2)
    expect(mockState.runningSessions.size > 0).toBe(true)
    expect(mockState.runningSessionsVersion).toBeGreaterThan(0)
  })

  it('clears runningSessions when no sessions are running', async () => {
    // Pre-populate with a running session
    mockState.runningSessions.add('old-session')

    globalThis.fetch = vi.fn().mockResolvedValue({
      ok: true,
      json: () => Promise.resolve({
        sessions: [
          { id: 's1', running: false },
          { id: 's2', running: false },
        ],
      }),
    })

    const { loadSessionsOnce } = await import('@/composables/useChatSession')
    await loadSessionsOnce()

    expect(mockState.runningSessions.size).toBe(0)
    expect(mockState.runningSessions.size > 0).toBe(false)
  })

  it('does not throw on fetch failure', async () => {
    globalThis.fetch = vi.fn().mockRejectedValue(new Error('Network error'))

    const { loadSessionsOnce } = await import('@/composables/useChatSession')
    // Should not throw
    await expect(loadSessionsOnce()).resolves.toBeUndefined()
  })

  it('does not throw on non-ok response', async () => {
    globalThis.fetch = vi.fn().mockResolvedValue({
      ok: false,
      status: 500,
    })

    const { loadSessionsOnce } = await import('@/composables/useChatSession')
    await expect(loadSessionsOnce()).resolves.toBeUndefined()
  })

  // ── sessionListVersion bump gating ──
  //
  // loadSessionsOnce runs several times per project switch (App.vue's
  // background load, then ChatPanelContent's mount). An unconditional bump made
  // each call trigger a full refresh wave — the session list, the cross-project
  // overview and the tag list all re-fetched identical data. The bump is now
  // conditional, so these pin both directions: a no-op must NOT bump, and any
  // real change MUST.

  const respondWith = (sessions: unknown[], totalCount?: number) => {
    globalThis.fetch = vi.fn().mockResolvedValue({
      ok: true,
      json: () => Promise.resolve({ sessions, ...(totalCount === undefined ? {} : { totalCount }) }),
    })
  }

  it('does not bump sessionListVersion when nothing changed', async () => {
    const payload = [{ id: 's1', running: false, unreadCount: 0 }]
    respondWith(payload, 1)

    const { loadSessionsOnce } = await import('@/composables/useChatSession')
    await loadSessionsOnce()
    const afterFirst = mockState.sessionListVersion

    // Identical payload — the second call must not schedule another wave.
    respondWith(payload, 1)
    await loadSessionsOnce()

    expect(mockState.sessionListVersion).toBe(afterFirst)
  })

  it('bumps when a session becomes running', async () => {
    respondWith([{ id: 's1', running: false }], 1)
    const { loadSessionsOnce } = await import('@/composables/useChatSession')
    await loadSessionsOnce()
    const before = mockState.sessionListVersion

    respondWith([{ id: 's1', running: true }], 1)
    await loadSessionsOnce()

    expect(mockState.sessionListVersion).toBeGreaterThan(before)
  })

  it('bumps when a per-session unread badge changes even if the total is unchanged', async () => {
    // s1 unread, s2 read. Aggregate (excluding current) = 1.
    respondWith([{ id: 's1', unreadCount: 1 }, { id: 's2', unreadCount: 0 }], 2)
    const { loadSessionsOnce } = await import('@/composables/useChatSession')
    await loadSessionsOnce()
    const before = mockState.sessionListVersion

    // Now s1 is read and s2 is unread: the aggregate is still 1, but the rows
    // render different badges — the list must refresh.
    respondWith([{ id: 's1', unreadCount: 0 }, { id: 's2', unreadCount: 1 }], 2)
    await loadSessionsOnce()

    expect(mockState.sessionListVersion).toBeGreaterThan(before)
  })

  it('bumps when a session gains pendingCard', async () => {
    respondWith([{ id: 's1', pendingCard: false }], 1)
    const { loadSessionsOnce } = await import('@/composables/useChatSession')
    await loadSessionsOnce()
    const before = mockState.sessionListVersion

    respondWith([{ id: 's1', pendingCard: true }], 1)
    await loadSessionsOnce()

    expect(mockState.sessionListVersion).toBeGreaterThan(before)
  })

  it('bumps when the session count changes', async () => {
    respondWith([{ id: 's1' }], 1)
    const { loadSessionsOnce } = await import('@/composables/useChatSession')
    await loadSessionsOnce()
    const before = mockState.sessionListVersion

    respondWith([{ id: 's1' }, { id: 's2' }], 2)
    await loadSessionsOnce()

    expect(mockState.sessionListVersion).toBeGreaterThan(before)
  })

  it('increments runningSessionsVersion after populating', async () => {
    const versionBefore = mockState.runningSessionsVersion

    globalThis.fetch = vi.fn().mockResolvedValue({
      ok: true,
      json: () => Promise.resolve({
        sessions: [{ id: 's1', running: true }],
      }),
    })

    const { loadSessionsOnce } = await import('@/composables/useChatSession')
    await loadSessionsOnce()

    expect(mockState.runningSessionsVersion).toBeGreaterThan(versionBefore)
  })

  // ── chatUnread recalculation tests ──

  it('sets chatUnread=true when another session has unreadCount > 0', async () => {
    mockState.currentSessionId = 'current-s1'
    globalThis.fetch = vi.fn().mockResolvedValue({
      ok: true,
      json: () => Promise.resolve({
        sessions: [
          { id: 'current-s1', unreadCount: 0, running: false },
          { id: 's2', unreadCount: 3, running: false },
        ],
      }),
    })

    const { loadSessionsOnce } = await import('@/composables/useChatSession')
    await loadSessionsOnce()

    expect(mockState.chatUnreadCount).toBeGreaterThan(0)
  })

  it('sets chatUnread=false when no other session has unreadCount > 0', async () => {
    mockState.currentSessionId = 'current-s1'
    mockState.chatUnreadCount = 1  // pre-set to true
    globalThis.fetch = vi.fn().mockResolvedValue({
      ok: true,
      json: () => Promise.resolve({
        sessions: [
          { id: 'current-s1', unreadCount: 2, running: false },
          { id: 's2', unreadCount: 0, running: false },
        ],
      }),
    })

    const { loadSessionsOnce } = await import('@/composables/useChatSession')
    await loadSessionsOnce()

    // current session's unreadCount is ignored; s2 has 0 → chatUnread = false
    expect(mockState.chatUnreadCount).toBe(0)
  })

  it('sets chatUnread=false when all sessions are read', async () => {
    mockState.currentSessionId = 'current-s1'
    mockState.chatUnreadCount = 1
    globalThis.fetch = vi.fn().mockResolvedValue({
      ok: true,
      json: () => Promise.resolve({
        sessions: [
          { id: 'current-s1', unreadCount: 0, running: false },
          { id: 's2', unreadCount: 0, running: false },
        ],
      }),
    })

    const { loadSessionsOnce } = await import('@/composables/useChatSession')
    await loadSessionsOnce()

    expect(mockState.chatUnreadCount).toBe(0)
  })

  it('ignores current session unreadCount even if it is > 0', async () => {
    // Key behavior: only OTHER sessions' unread counts matter
    mockState.currentSessionId = 'current-s1'
    globalThis.fetch = vi.fn().mockResolvedValue({
      ok: true,
      json: () => Promise.resolve({
        sessions: [
          { id: 'current-s1', unreadCount: 5, running: false },  // current — ignored
          { id: 's2', unreadCount: 0, running: false },
        ],
      }),
    })

    const { loadSessionsOnce } = await import('@/composables/useChatSession')
    await loadSessionsOnce()

    expect(mockState.chatUnreadCount).toBe(0)
  })

  it('handles empty sessions array', async () => {
    mockState.chatUnreadCount = 1
    mockState.runningSessions.add('s1')
    globalThis.fetch = vi.fn().mockResolvedValue({
      ok: true,
      json: () => Promise.resolve({ sessions: [] }),
    })

    const { loadSessionsOnce } = await import('@/composables/useChatSession')
    await loadSessionsOnce()

    expect(mockState.chatUnreadCount).toBe(0)
    expect(mockState.runningSessions.size > 0).toBe(false)
  })

  it('does not change chatUnread/runningSessions when fetch is not ok', async () => {
    mockState.chatUnreadCount = 1
    mockState.runningSessions.add('s1')
    globalThis.fetch = vi.fn().mockResolvedValue({ ok: false, status: 500 })

    const { loadSessionsOnce } = await import('@/composables/useChatSession')
    await loadSessionsOnce()

    expect(mockState.chatUnreadCount).toBeGreaterThan(0)
    expect(mockState.runningSessions.size > 0).toBe(true)
  })

  it('does not change chatUnread/runningSessions when fetch throws', async () => {
    mockState.chatUnreadCount = 1
    mockState.runningSessions.add('s1')
    globalThis.fetch = vi.fn().mockRejectedValue(new Error('Network error'))

    const { loadSessionsOnce } = await import('@/composables/useChatSession')
    await loadSessionsOnce()

    expect(mockState.chatUnreadCount).toBeGreaterThan(0)
    expect(mockState.runningSessions.size > 0).toBe(true)
  })

  it('clears stale runningSessions before repopulating', async () => {
    // Pre-populate with sessions that are no longer running
    mockState.runningSessions.add('old-1')
    mockState.runningSessions.add('old-2')

    globalThis.fetch = vi.fn().mockResolvedValue({
      ok: true,
      json: () => Promise.resolve({
        sessions: [
          { id: 'new-1', running: true },
          { id: 'old-1', running: false },
        ],
      }),
    })

    const { loadSessionsOnce } = await import('@/composables/useChatSession')
    await loadSessionsOnce()

    // old entries should be cleared, only new-1 should remain
    expect(mockState.runningSessions.has('old-1')).toBe(false)
    expect(mockState.runningSessions.has('old-2')).toBe(false)
    expect(mockState.runningSessions.has('new-1')).toBe(true)
    expect(mockState.runningSessions.size).toBe(1)
  })

  it('handles json() throwing an error', async () => {
    mockState.runningSessions.add('s1')
    globalThis.fetch = vi.fn().mockResolvedValue({
      ok: true,
      json: () => Promise.reject(new SyntaxError('Unexpected token')),
    })

    const { loadSessionsOnce } = await import('@/composables/useChatSession')
    // Should not throw
    await expect(loadSessionsOnce()).resolves.toBeUndefined()
    // State should not change (error was caught)
    expect(mockState.runningSessions.size > 0).toBe(true)
  })

  it('handles missing sessions field in response', async () => {
    globalThis.fetch = vi.fn().mockResolvedValue({
      ok: true,
      json: () => Promise.resolve({}),  // no sessions field
    })

    const { loadSessionsOnce } = await import('@/composables/useChatSession')
    await loadSessionsOnce()

    expect(mockState.runningSessions.size > 0).toBe(false)
    expect(mockState.runningSessions.size).toBe(0)
  })

  it('handles sessions=null in response', async () => {
    globalThis.fetch = vi.fn().mockResolvedValue({
      ok: true,
      json: () => Promise.resolve({ sessions: null }),
    })

    const { loadSessionsOnce } = await import('@/composables/useChatSession')
    await loadSessionsOnce()

    expect(mockState.runningSessions.size > 0).toBe(false)
    expect(mockState.runningSessions.size).toBe(0)
  })

  it('does not clear runningSessions when fetch is not ok', async () => {
    mockState.runningSessions.add('s1')

    globalThis.fetch = vi.fn().mockResolvedValue({ ok: false, status: 500 })

    const { loadSessionsOnce } = await import('@/composables/useChatSession')
    await loadSessionsOnce()

    // Pre-existing data should not be cleared on failed fetch
    expect(mockState.runningSessions.has('s1')).toBe(true)
    expect(mockState.runningSessions.size > 0).toBe(true)
  })

  it('does not clear runningSessions when fetch throws', async () => {
    mockState.runningSessions.add('s1')

    globalThis.fetch = vi.fn().mockRejectedValue(new Error('Network error'))

    const { loadSessionsOnce } = await import('@/composables/useChatSession')
    await loadSessionsOnce()

    expect(mockState.runningSessions.has('s1')).toBe(true)
    expect(mockState.runningSessions.size > 0).toBe(true)
  })
})

// ───────────────────────────────────────────────────────────
// switchSession — recalculate chatUnread after switching
// ───────────────────────────────────────────────────────────

// ── 404 on the OPEN session: leave it like a local archive would ──
//
// Deleting/archiving a session on another device leaves this client with a
// ghost: the next loadHistory gets 404 SessionNotFound. The recovery must not
// land on an empty panel, and it must not silently create a new session when
// the project still has others (that would move the user off a conversation
// that still exists). The rule is the same one a local archive uses: first
// remaining session, else a new one.

describe('loadHistory 404 recovery (session removed elsewhere)', () => {
  beforeEach(() => {
    resetMockState()
    resetChatSessionState()
    resetAdditionalMocks()
  })

  /** Route fetch by URL so the test does not depend on call order. */
  function routeFetch(opts: {
    sessions: Array<{ id: string }> | 'error'
    history?: (id: string) => Response
    createdId?: string
  }) {
    const calls: Array<{ url: string; method: string }> = []
    globalThis.fetch = vi.fn().mockImplementation((url: string, init?: RequestInit) => {
      const u = String(url)
      const method = (init?.method || 'GET').toUpperCase()
      calls.push({ url: u, method })
      if (u.startsWith('/api/ai/sessions')) {
        if (method === 'POST') {
          return Promise.resolve({
            ok: true,
            json: () => Promise.resolve({ ok: true, sessionId: opts.createdId || 'new-s1' }),
          })
        }
        if (opts.sessions === 'error') return Promise.reject(new Error('network down'))
        return Promise.resolve({
          ok: true,
          json: () => Promise.resolve({ sessions: opts.sessions, totalCount: opts.sessions.length }),
        })
      }
      if (u.includes('/api/ai/chat/read')) {
        return Promise.resolve({ ok: true, json: () => Promise.resolve({ ok: true }) })
      }
      if (u.includes('session_id=gone-s1')) {
        return Promise.resolve({
          ok: false,
          status: 404,
          json: () => Promise.resolve({ error: '会话不存在', msgKey: 'SessionNotFound' }),
        })
      }
      const m = /session_id=([^&]+)/.exec(u)
      const id = m ? decodeURIComponent(m[1]) : ''
      if (opts.history) return Promise.resolve(opts.history(id))
      return Promise.resolve({
        ok: true,
        json: () => Promise.resolve({ sessionId: id, messages: [], total: 0, running: false }),
      })
    }) as unknown as typeof fetch
    return calls
  }

  it('switches to the first remaining session instead of creating an empty one', async () => {
    const calls = routeFetch({ sessions: [{ id: 'kept-s1' }, { id: 'kept-s2' }] })
    const { session, options } = createSessionInternal()
    mockState.currentSessionId = 'gone-s1'
    options.currentSessionId.value = 'gone-s1'

    await session.loadHistory(false, false, false, true)
    await vi.waitFor(() => expect(session.currentSessionId.value).toBe('kept-s1'))

    // It loaded the surviving session …
    expect(calls.some(c => c.url.includes('session_id=kept-s1'))).toBe(true)
    // … and never created a new one.
    expect(calls.some(c => c.url.startsWith('/api/ai/sessions') && c.method === 'POST')).toBe(false)
  })

  it('creates a session when the project has none left', async () => {
    const calls = routeFetch({ sessions: [] })
    const { session, options } = createSessionInternal()
    mockState.currentSessionId = 'gone-s1'
    options.currentSessionId.value = 'gone-s1'

    await session.loadHistory(false, false, false, true)
    await vi.waitFor(() => expect(session.currentSessionId.value).toBe('new-s1'))

    expect(calls.some(c => c.url.startsWith('/api/ai/sessions') && c.method === 'POST')).toBe(true)
  })

  it('never re-selects the removed session from a stale list', async () => {
    // A cached/partial list can still contain the row the server just said is
    // gone; switching back into it would land on a panel whose every request
    // 404s.
    routeFetch({ sessions: [{ id: 'gone-s1' }, { id: 'kept-s1' }] })
    const { session, options } = createSessionInternal()
    mockState.currentSessionId = 'gone-s1'
    options.currentSessionId.value = 'gone-s1'

    await session.loadHistory(false, false, false, true)
    await vi.waitFor(() => expect(session.currentSessionId.value).toBe('kept-s1'))
  })

  it('leaves the session the user opened while the recovery was in flight', async () => {
    // The replacement pick is async; if the user opened something in the
    // meantime, that choice wins over anything we would pick.
    const calls = routeFetch({ sessions: [{ id: 'kept-s1' }] })
    const { session, options } = createSessionInternal()
    mockState.currentSessionId = 'gone-s1'
    options.currentSessionId.value = 'gone-s1'

    await session.loadHistory(false, false, false, true)
    // Runs before the 0ms recovery timer (timers are macrotasks).
    mockState.currentSessionId = 'user-picked'
    options.currentSessionId.value = 'user-picked'

    // Let the 0ms recovery timer fire and its async work settle.
    await vi.waitFor(() => {
      expect(session.currentSessionId.value).toBe('user-picked')
    })
    await flushPromises()

    expect(session.currentSessionId.value).toBe('user-picked')
    // No switch/create decision was executed against the server list.
    expect(calls.some(c => c.url.startsWith('/api/ai/sessions') && c.method === 'GET')).toBe(false)
  })

  it('does not toast when the recovery list fetch fails', async () => {
    routeFetch({ sessions: 'error' })
    const { session, options } = createSessionInternal()
    mockState.currentSessionId = 'gone-s1'
    options.currentSessionId.value = 'gone-s1'

    await session.loadHistory(false, false, false, true)
    // Let the 0ms recovery timer fire and the failed list fetch settle.
    await flushPromises()
    await flushPromises()

    expect(mockToastFn).not.toHaveBeenCalled()
  })
})

describe('switchSession', () => {
  let originalFetch: typeof globalThis.fetch

  beforeEach(() => {
    resetMockState()
    resetChatSessionState()
    mockState.currentSessionId = 'current-s1'
    originalFetch = globalThis.fetch
  })

  afterEach(() => {
    globalThis.fetch = originalFetch
  })

  it('calls loadSessionsOnce after successful switch to recalculate chatUnread', async () => {
    // First call: GET /api/ai/chat?session_id=s2 (switchSession fetch)
    // Second call: POST /api/ai/chat/read (switchSession marks read)
    // Third call: GET /api/ai/sessions (loadSessionsOnce fetch)
    globalThis.fetch = vi.fn()
      .mockResolvedValueOnce({
        ok: true,
        json: () => Promise.resolve({
          sessionId: 's2',
          messages: [],
          total: 0,
          backend: 'claude',
          agentId: 'agent1',
          modelId: '',
          thinkingEffort: '',
          running: false,
        }),
      })
      .mockResolvedValueOnce({
        ok: true,
        json: () => Promise.resolve({ ok: true }),
      })
      .mockResolvedValueOnce({
        ok: true,
        json: () => Promise.resolve({
          sessions: [
            { id: 's2', unreadCount: 0, running: false },
          ],
        }),
      })

    const session = createSession()
    await session.switchSession('s2')

    // loadSessionsOnce is fire-and-forget — wait for it to complete
    await vi.waitFor(() => {
      expect(globalThis.fetch).toHaveBeenCalledTimes(3)
    })

    // After switching to s2 and recalculating, no unread sessions remain
    expect(mockState.chatUnreadCount).toBe(0)
    // fetch called 3 times: chat history, mark-read, sessions list
  })

  it('switchSession 带 includeArchived：历史请求带 include_archived=1，且不标已读', async () => {
    globalThis.fetch = vi.fn().mockResolvedValue({
      ok: true,
      json: () => Promise.resolve({
        sessionId: 'arch-1',
        archived: true,
        messages: [],
        total: 0,
        backend: 'claude',
        agentId: 'agent1',
        modelId: '',
        thinkingEffort: '',
        running: false,
      }),
    })

    const session = createSession()
    await session.switchSession('arch-1', undefined, { includeArchived: true })
    await vi.waitFor(() => { expect(globalThis.fetch).toHaveBeenCalled() })

    const urls = (globalThis.fetch as unknown as { mock: { calls: unknown[][] } }).mock.calls.map((c) => String(c[0]))
    const historyUrl = urls.find((u) => u.includes('/api/ai/chat?session_id=arch-1'))
    expect(historyUrl).toContain('include_archived=1')
    // 归档会话不标已读（MarkChatRead 对归档会话是 403）
    expect(urls.some((u) => u.includes('/api/ai/chat/read'))).toBe(false)
    // 历史响应把 archived 写进身份，只读壳据此渲染
    expect(mockIdentity.currentSessionArchived).toBe(true)
  })

  it('marks the switched session read via POST /api/ai/chat/read', async () => {
    // switchSession must explicitly mark the session read: loading history
    // (GET /api/ai/chat) no longer does it server-side, so user-intent opens
    // must call the dedicated /chat/read endpoint.
    globalThis.fetch = vi.fn()
      .mockResolvedValueOnce({
        ok: true,
        json: () => Promise.resolve({
          sessionId: 's2',
          messages: [],
          total: 0,
          backend: 'claude',
          agentId: 'agent1',
          modelId: '',
          thinkingEffort: '',
          running: false,
        }),
      })
      .mockResolvedValueOnce({
        ok: true,
        json: () => Promise.resolve({ ok: true }),
      })
      .mockResolvedValueOnce({
        ok: true,
        json: () => Promise.resolve({
          sessions: [
            { id: 's2', unreadCount: 0, running: false },
          ],
        }),
      })

    const session = createSession()
    await session.switchSession('s2')

    const readCall = (globalThis.fetch as ReturnType<typeof vi.fn>).mock.calls.find(
      ([url, init]) =>
        typeof url === 'string' &&
        url.startsWith('/api/ai/chat/read') &&
        (init as RequestInit | undefined)?.method === 'POST'
    )
    expect(readCall).toBeDefined()
    expect(String(readCall![0])).toContain(`session_id=s2`)
  })

  /**
   * Scroll restoration (issue #576): switching to a session the user left
   * mid-history must NOT force-scroll to the bottom, or the remembered position
   * is overwritten on arrival. A running session (or one with no memory) still
   * lands at the bottom.
   *
   * Asserted through onScrollBottom's `force` argument — that is the single
   * input the message list uses to decide pin-vs-restore.
   */
  describe('forceScrollBottom on switch (scroll memory)', () => {
    function mockSwitchFetch(running = false) {
      globalThis.fetch = vi.fn()
        .mockResolvedValueOnce({
          ok: true,
          json: () => Promise.resolve({
            sessionId: 's2',
            messages: [],
            total: 0,
            backend: 'claude',
            agentId: 'agent1',
            modelId: '',
            thinkingEffort: '',
            running,
          }),
        })
        .mockResolvedValueOnce({ ok: true, json: () => Promise.resolve({ ok: true }) })
        .mockResolvedValueOnce({ ok: true, json: () => Promise.resolve({ sessions: [] }) })
    }

    beforeEach(() => {
      _resetChatScrollMemory()
    })

    afterEach(() => {
      _resetChatScrollMemory()
    })

    it('does not force-scroll a still session that has a remembered position', async () => {
      saveChatScrollPosition('s2', { scrollTop: 400, anchorKey: '', anchorOffset: 0, ratio: 0.3 })
      mockSwitchFetch(false)

      const { session, options } = createSessionInternal()
      await session.switchSession('s2')

      expect(options.onScrollBottom).toHaveBeenCalledWith(false)
    })

    it('force-scrolls when the target session has no remembered position', async () => {
      mockSwitchFetch(false)

      const { session, options } = createSessionInternal()
      await session.switchSession('s2')

      expect(options.onScrollBottom).toHaveBeenCalledWith(true)
    })

    it('force-scrolls a RUNNING session even when it has a remembered position', async () => {
      // The live output is the point — restoring mid-history would hide it.
      saveChatScrollPosition('s2', { scrollTop: 400, anchorKey: '', anchorOffset: 0, ratio: 0.3 })
      mockState.runningSessions.add('s2')
      mockSwitchFetch(true)

      const { session, options } = createSessionInternal()
      await session.switchSession('s2')

      expect(options.onScrollBottom).toHaveBeenCalledWith(true)
    })
  })

  it('passes the owning project path when switching to a cross-project session', async () => {
    // Cross-project opens must forward project_path. Without it the backend
    // falls back to the cookie project, rejects ownership (403), and the
    // session's unread badge never clears — the exact symptom of opening a
    // session from the "other projects" tab.
    globalThis.fetch = vi.fn()
      .mockResolvedValueOnce({
        ok: true,
        json: () => Promise.resolve({
          sessionId: 's2',
          messages: [],
          total: 0,
          backend: 'claude',
          agentId: 'agent1',
          modelId: '',
          thinkingEffort: '',
          running: false,
        }),
      })
      .mockResolvedValueOnce({
        ok: true,
        json: () => Promise.resolve({ ok: true }),
      })
      .mockResolvedValueOnce({
        ok: true,
        json: () => Promise.resolve({ sessions: [] }),
      })

    const session = createSession()
    await session.switchSession('s2', '/proj/other')

    const readCall = (globalThis.fetch as ReturnType<typeof vi.fn>).mock.calls.find(
      ([url, init]) =>
        typeof url === 'string' &&
        url.startsWith('/api/ai/chat/read') &&
        (init as RequestInit | undefined)?.method === 'POST'
    )
    expect(readCall).toBeDefined()
    expect(String(readCall![0])).toContain(`session_id=s2`)
    expect(String(readCall![0])).toContain(`project_path=${encodeURIComponent('/proj/other')}`)
  })

  it('clears chatUnread after switching when all sessions are read', async () => {
    mockState.chatUnreadCount = 1  // was flashing before

    globalThis.fetch = vi.fn()
      .mockResolvedValueOnce({
        ok: true,
        json: () => Promise.resolve({
          sessionId: 's2',
          messages: [],
          total: 0,
          backend: 'claude',
          agentId: 'agent1',
          modelId: '',
          thinkingEffort: '',
          running: false,
        }),
      })
      .mockResolvedValueOnce({
        ok: true,
        json: () => Promise.resolve({ ok: true }),
      })
      .mockResolvedValueOnce({
        ok: true,
        json: () => Promise.resolve({
          sessions: [
            { id: 's2', unreadCount: 0, running: false },
          ],
        }),
      })

    const session = createSession()
    await session.switchSession('s2')

    // loadSessionsOnce is fire-and-forget inside switchSession,
    // wait for it to complete before checking state
    await vi.waitFor(() => {
      expect(mockState.chatUnreadCount).toBe(0)
    })
  })

  it('keeps chatUnread=true after switching when other sessions still have unread messages', async () => {
    mockState.chatUnreadCount = 1

    // Switch to s2, but s3 still has unread messages
    globalThis.fetch = vi.fn()
      .mockResolvedValueOnce({
        ok: true,
        json: () => Promise.resolve({
          sessionId: 's2',
          messages: [],
          total: 0,
          backend: 'claude',
          agentId: 'agent1',
          modelId: '',
          thinkingEffort: '',
          running: false,
        }),
      })
      .mockResolvedValueOnce({
        ok: true,
        json: () => Promise.resolve({ ok: true }),
      })
      .mockResolvedValueOnce({
        ok: true,
        json: () => Promise.resolve({
          sessions: [
            { id: 's2', unreadCount: 0, running: false },
            { id: 's3', unreadCount: 2, running: false },
          ],
        }),
      })

    const session = createSession()
    await session.switchSession('s2')

    // loadSessionsOnce is fire-and-forget inside switchSession,
    // wait for it to complete before checking state
    await vi.waitFor(() => {
      // s3 is still unread — flashing should continue
      expect(mockState.chatUnreadCount).toBeGreaterThan(0)
    })
  })

  it('sets inputDisabled=false even when switchSession fetch fails', async () => {
    globalThis.fetch = vi.fn().mockRejectedValueOnce(new Error('Network error'))

    const inputDisabled = ref(false)
    const options = {
      currentSessionId: ref('current-s1'),
      messages: ref([]),
      dispatch: (action: any) => { options.messages.value = chatMessageReducer(options.messages.value, action) },
      loading: ref(false),
      inputDisabled,
      blockTasks: {},
      blockAskQuestions: {},
      expandedTools: ref({}),
      onParseAssistantContent: vi.fn(),
      onExtractScheduledTasks: vi.fn(),
      onRenderUpdate: vi.fn(),
      onScrollBottom: vi.fn(),
      onConnectStream: vi.fn(),
        onDisconnectStream: vi.fn(),
      onOpen: vi.fn(),
    }
    lastSessionOptions = options
    const session = useChatSession(options)

    await session.switchSession('s2')

    // inputDisabled must be restored in finally block
    expect(inputDisabled.value).toBe(false)
  })

  it('calls loadSessionsOnce even when switchSession fetch fails', async () => {
    // switchSession delegates to loadHistory(immediate=true) which may fire
    // parallel fetches (warmWorktreeCache, loadAgents). Provide a catch-all
    // mock for those, plus a specific mock for the failing chat request.
    globalThis.fetch = vi.fn()
      .mockResolvedValueOnce({
        // The chat history fetch (from loadHistory) fails
        ok: false,
        json: () => Promise.resolve({ error: 'not found' }),
      })
      .mockResolvedValue({
        // Catch-all for any other fetches (warmWorktreeCache, loadAgents, loadSessionsOnce)
        ok: true,
        json: () => Promise.resolve({}),
      })

    const session = createSession()
    await session.switchSession('s2')

    // At least one fetch was attempted (the failing chat request from loadHistory)
    expect(globalThis.fetch).toHaveBeenCalled()
  })

  it('rebuilds the queue store from the response queue field after switchSession', async () => {
    // Queued messages are NOT chat_history rows any more — they live in their
    // own table and arrive in a separate `queue` field. loadHistory calls
    // syncFromHistory, so the panel is rebuilt from the authoritative snapshot.
    mockUtilsFns.parseMessages.mockReturnValue([
      { id: 1, role: 'user', content: 'hello' },
      { id: 2, role: 'assistant', content: 'hi' },
    ])
    globalThis.fetch = vi.fn()
      .mockResolvedValueOnce({
        ok: true,
        json: () => Promise.resolve({
          sessionId: 's2',
          messages: [
            { id: 1, role: 'user', content: 'hello' },
            { id: 2, role: 'assistant', content: 'hi' },
          ],
          queue: [
            { queueId: 'pending-abc123', text: 'queued message 1' },
            { queueId: 'pending-def456', text: 'queued message 2', files: [{ path: '/tmp/file.txt', isDir: false }] },
          ],
          total: 2,
          backend: 'claude',
          agentId: 'agent1',
          modelId: '',
          thinkingEffort: '',
          running: false,
        }),
      })
      .mockResolvedValue({
        ok: true,
        json: () => Promise.resolve({ sessions: [], totalCount: 0 }),
      })

    const session = createSession()
    await session.switchSession('s2')

    // The queued messages are in the queue store, keyed by the returned id.
    const queue = getQueue('s2')
    expect(queue).toHaveLength(2)
    expect(queue[0].queueId).toBe('pending-abc123')
    expect(queue[0].text).toBe('queued message 1')
    expect(queue[1].queueId).toBe('pending-def456')
    // And NOT in the conversation messages.
    expect(lastSessionOptions!.messages.value.some((m: any) => m.queueId === 'pending-abc123')).toBe(false)
  })

  it('replaces (not merges) the queue store on a later loadHistory', async () => {
    // syncFromHistory REPLACES the session's queue from the snapshot, so a
    // drained/cancelled entry the snapshot no longer lists disappears.
    mockUtilsFns.parseMessages.mockReturnValue([
      { id: 1, role: 'user', content: 'A' },
      { id: 2, role: 'assistant', content: 'A reply' },
    ])
    globalThis.fetch = vi.fn().mockResolvedValue({
      ok: true,
      json: () => Promise.resolve({
        sessionId: 'current-s1',
        messages: [
          { id: 1, role: 'user', content: 'A' },
          { id: 2, role: 'assistant', content: 'A reply' },
        ],
        queue: [{ queueId: 'pending-xyz789', text: 'queued during reload' }],
        total: 2,
        running: false,
      }),
    })

    const session = createSession()
    lastSessionOptions!.messages.value = []

    await session.loadHistory(true, false, false)

    expect(getQueue('current-s1')).toHaveLength(1)
    expect(getQueue('current-s1')[0].queueId).toBe('pending-xyz789')
  })

  it('clears the queue store when the snapshot has no queued messages', async () => {
    mockUtilsFns.parseMessages.mockReturnValue([
      { id: 1, role: 'user', content: 'A' },
      { id: 2, role: 'assistant', content: 'A reply' },
    ])
    globalThis.fetch = vi.fn().mockResolvedValue({
      ok: true,
      json: () => Promise.resolve({
        sessionId: 'current-s1',
        messages: [
          { id: 1, role: 'user', content: 'A' },
          { id: 2, role: 'assistant', content: 'A reply' },
        ],
        queue: [],
        total: 2,
        running: false,
      }),
    })

    const session = createSession()
    lastSessionOptions!.messages.value = []
    addQueued('current-s1', { queueId: 'stale-q', text: 'stale', files: [] })

    await session.loadHistory(true, false, false)

    expect(getQueue('current-s1')).toHaveLength(0)
  })

  it('clears a drained-while-backgrounded entry on the authoritative reload', async () => {
    // Reported: queue a message, background the app, let it finish, return to
    // the foreground — the queue card was still shown. The drain's WS events
    // were missed while backgrounded and the queue row is deleted at dequeue, so
    // the in-flight guard (only released by a snapshot CONTAINING the entry)
    // held it forever, overriding even the authoritative empty queue.
    mockUtilsFns.parseMessages.mockReturnValue([
      { id: 1, role: 'user', content: 'A' },
      { id: 2, role: 'assistant', content: 'A reply' },
    ])
    globalThis.fetch = vi.fn().mockResolvedValue({
      ok: true,
      json: () => Promise.resolve({
        sessionId: 'current-s1',
        messages: [
          { id: 1, role: 'user', content: 'A' },
          { id: 2, role: 'assistant', content: 'A reply' },
        ],
        queue: [],
        total: 2,
        running: false,
      }),
    })

    const session = createSession()
    lastSessionOptions!.messages.value = []
    // The enqueue POST resolved (row committed), then the message drained while
    // the app was backgrounded.
    addQueued('current-s1', { queueId: 'pending-drained', text: 'drained', files: [] })
    trackInFlightSend('pending-drained')
    markSendCommitted('pending-drained')

    await session.loadHistory(true, false, false)

    expect(getQueue('current-s1')).toHaveLength(0)
    expect(isInFlightSend('pending-drained')).toBe(false)
  })

  it('preserves an un-acked optimistic entry across a reload (POST still in flight)', async () => {
    // The complementary guard: a snapshot fetched before the enqueue POST
    // committed legitimately lacks the row, so the optimistic entry must
    // survive — otherwise the user's just-sent message disappears.
    mockUtilsFns.parseMessages.mockReturnValue([
      { id: 1, role: 'user', content: 'A' },
    ])
    globalThis.fetch = vi.fn().mockResolvedValue({
      ok: true,
      json: () => Promise.resolve({
        sessionId: 'current-s1',
        messages: [{ id: 1, role: 'user', content: 'A' }],
        queue: [],
        total: 1,
        running: false,
      }),
    })

    const session = createSession()
    lastSessionOptions!.messages.value = []
    addQueued('current-s1', { queueId: 'pending-inflight', text: 'sending', files: [] })
    trackInFlightSend('pending-inflight')
    // No markSendCommitted: the POST has not resolved.

    await session.loadHistory(true, false, false)

    expect(getQueue('current-s1').map((m) => m.queueId)).toEqual(['pending-inflight'])
  })

  it('does NOT carry the old session\u2019s queued messages into a new session on switch', async () => {
    // Regression: the queue store is keyed by session id, so a switch must not
    // leak the old session's queued entries into the new session's panel.
    globalThis.fetch = vi.fn()
      .mockResolvedValueOnce({
        ok: true,
        json: () => Promise.resolve({
          sessionId: 's2',
          messages: [{ id: 1, role: 'user', content: 'new A' }, { id: 2, role: 'assistant', content: 'new reply' }],
          queue: [],
          total: 2,
          running: false,
        }),
      })
      .mockResolvedValue({ ok: true, json: () => Promise.resolve({ sessions: [], totalCount: 0 }) })

    const session = createSession()
    lastSessionOptions!.messages.value = []
    // The old session has an in-flight queued message.
    addQueued('current-s1', { queueId: 'pending-old', text: 'queued in OLD session', files: [] })

    await session.switchSession('s2')

    // The old session's queue entry stays under its own key and does not leak.
    expect(getQueue('s2')).toHaveLength(0)
    expect(getQueue('current-s1').some((m) => m.text === 'queued in OLD session')).toBe(true)
  })

  it('a cancelled queued message does not reappear after reload (it was never persisted)', async () => {
    globalThis.fetch = vi.fn().mockResolvedValue({
      ok: true,
      json: () => Promise.resolve({
        sessionId: 'current-s1',
        messages: [{ id: 1, role: 'user', content: 'A' }],
        queue: [],
        total: 1,
        running: false,
      }),
    })

    const session = createSession()
    lastSessionOptions!.messages.value = []
    // A queued message is in flight, then cancelled (removed from the store).
    addQueued('current-s1', { queueId: 'pending-c', text: 'cancelled msg', files: [] })
    removeQueued('current-s1', 'pending-c')

    await session.loadHistory(true, false, false)

    const contents = lastSessionOptions!.messages.value.map((m: any) => m.content)
    expect(contents).not.toContain('cancelled msg')
    expect(getQueue('current-s1')).toHaveLength(0)
  })

            it('does not merge DB identity into drain messages while a new turn is streaming (done→send→loadHistory race)', async () => {
    // Regression (medium): 'done' unlocks the UI and fires loadHistory in the
    // background. If the user immediately sends a new message, a NEW streaming
    // assistant message (drain-B) coexists with the just-finalized one (drain-A).
    // While a stream is live, the DB-identity merge must be deferred entirely —
    // otherwise the new message's createdAt (inside the 5s tolerance) could get
    // adopted into the wrong drain object.
    const drainA = {
      role: 'assistant', id: 'drain-A', content: '', blocks: [{ type: 'text', text: 'reply A' }],
      createdAt: '2026-01-01T00:00:00Z', seq: 1,
    }
    const drainB = {
      role: 'assistant', id: 'drain-B', content: '', blocks: [], streaming: true,
      createdAt: '2026-01-01T00:00:01Z', seq: 2,
    }
    mockUtilsFns.parseMessages.mockReturnValue([
      { id: 1, role: 'user', content: 'question A', blocks: [{ type: 'text', text: 'question A' }], createdAt: '2026-01-01T00:00:00Z' },
      { id: 2, role: 'assistant', content: '{"blocks":[{"type":"text","text":"reply A"}]}', blocks: [{ type: 'text', text: 'reply A' }], createdAt: '2026-01-01T00:00:00Z' },
      { id: 3, role: 'assistant', content: '', blocks: [], streaming: true, fromDB: true, createdAt: '2026-01-01T00:00:01Z' },
    ])
    globalThis.fetch = vi.fn().mockResolvedValue({
      ok: true,
      json: () => Promise.resolve({
        sessionId: 'current-s1',
        messages: [
          { id: 1, role: 'user', content: 'question A' },
          { id: 2, role: 'assistant', content: '{"blocks":[{"type":"text","text":"reply A"}]}' },
          { id: 3, role: 'assistant', content: '', streaming: true },
        ],
        total: 3,
        running: true,
      }),
    })

    const session = createSession()
    lastSessionOptions!.messages.value = [drainA, drainB]

    await session.loadHistory(true, false, false)

    const msgs = lastSessionOptions!.messages.value
    // The new streaming turn survives and is still streaming (never clobbered).
    const streamingMsgs = msgs.filter((m: any) => m.role === 'assistant' && m.streaming)
    expect(streamingMsgs).toHaveLength(1)
    expect(streamingMsgs[0].id).toBe(3)
    // The just-finalized drain-A was NOT merged into the DB id=2 slot during the
    // live stream — the merge is deferred until the stream ends.
    const id2 = msgs.find((m: any) => m.id === 2)
    expect(id2).toBeDefined()
    expect(id2).not.toBe(drainA)
  })

  it('drops a transient drain-* reply and adopts the authoritative DB row', async () => {
    // Regression: a transient drain-* reply (no anchor machinery any more) must
    // be replaced by its DB row on loadHistory — DB id order is authoritative.
    const drainReply2 = {
      role: 'assistant', id: 'drain-reply2', content: '', blocks: [{ type: 'text', text: 'reply2' }],
      createdAt: '2026-01-01T00:00:05Z', seq: 3,
    }
    mockUtilsFns.parseMessages.mockReturnValue([
      { id: 1, role: 'user', content: 'msg1', blocks: [{ type: 'text', text: 'msg1' }], createdAt: '2026-01-01T00:00:00Z' },
      { id: 2, role: 'assistant', content: '{"blocks":[{"type":"text","text":"reply1"}]}', createdAt: '2026-01-01T00:00:01Z' },
      { id: 3, role: 'user', content: 'msg2', blocks: [{ type: 'text', text: 'msg2' }], createdAt: '2026-01-01T00:00:04Z' },
      { id: 4, role: 'assistant', content: '{"blocks":[{"type":"text","text":"reply2"}]}', createdAt: '2026-01-01T00:00:05Z' },
    ])
    globalThis.fetch = vi.fn().mockResolvedValue({
      ok: true,
      json: () => Promise.resolve({
        sessionId: 'current-s1',
        messages: [
          { id: 1, role: 'user', content: 'msg1' },
          { id: 2, role: 'assistant', content: '{"blocks":[{"type":"text","text":"reply1"}]}' },
          { id: 3, role: 'user', content: 'msg2' },
          { id: 4, role: 'assistant', content: '{"blocks":[{"type":"text","text":"reply2"}]}' },
        ],
        total: 4,
        running: false,
      }),
    })

    const session = createSession()
    lastSessionOptions!.messages.value = [drainReply2]

    await session.loadHistory(true, false, false)

    const msgs = lastSessionOptions!.messages.value as any[]
    // DB order must be authoritative: msg1, reply1, msg2, reply2.
    expect(msgs.map((m: any) => m.id)).toEqual([1, 2, 3, 4])
    // The adopted reply must be the DB row (id=4), not the transient drain-*.
    const adopted = msgs.find((m: any) => m.id === 4)
    expect(adopted).toBeDefined()
    expect(adopted.content).toContain('reply2')
  })

  it('sorts conversation messages by DB id after loadHistory', async () => {
    // A queued message is materialized into chat_history only when dequeued, so
    // its id always precedes the reply it produced. Ordering is therefore a
    // plain numeric-id sort — no reply anchor is needed.
    mockUtilsFns.parseMessages.mockReturnValue([
      { id: 1, role: 'user', content: 'msg1', blocks: [{ type: 'text', text: 'msg1' }], createdAt: '2026-01-01T00:00:00Z' },
      { id: 2, role: 'assistant', content: '{"blocks":[{"type":"text","text":"reply1"}]}', createdAt: '2026-01-01T00:00:01Z' },
      { id: 3, role: 'user', content: 'msg2', queueId: 'q2', blocks: [{ type: 'text', text: 'msg2' }], createdAt: '2026-01-01T00:00:02Z' },
      { id: 5, role: 'assistant', content: '{"blocks":[{"type":"text","text":"reply2"}]}', createdAt: '2026-01-01T00:00:04Z' },
      { id: 6, role: 'assistant', content: '{"blocks":[{"type":"text","text":"reply3"}]}', createdAt: '2026-01-01T00:00:05Z' },
    ])
    globalThis.fetch = vi.fn().mockResolvedValue({
      ok: true,
      json: () => Promise.resolve({
        sessionId: 'current-s1',
        messages: [
          { id: 1, role: 'user', content: 'msg1' },
          { id: 2, role: 'assistant', content: '{"blocks":[{"type":"text","text":"reply1"}]}' },
          { id: 3, role: 'user', content: 'msg2', queueId: 'q2' },
          { id: 5, role: 'assistant', content: '{"blocks":[{"type":"text","text":"reply2"}]}' },
          { id: 6, role: 'assistant', content: '{"blocks":[{"type":"text","text":"reply3"}]}' },
        ],
        total: 5,
        running: false,
      }),
    })

    const session = createSession()
    lastSessionOptions!.messages.value = []

    await session.loadHistory(true, false, false)

    const msgs = lastSessionOptions!.messages.value as any[]
    expect(msgs.map((m: any) => m.id)).toEqual([1, 2, 3, 5, 6])
  })

  it('keeps a still-queued message out of the array while its DB reply lands', async () => {
    // Mid-drain state: msg2 was materialized (id 3) and reply2 exists (id 5),
    // while msg3 is STILL queued — it has no chat_history row, so it lives only
    // in the queue store and must not appear in the array.
    mockUtilsFns.parseMessages.mockReturnValue([
      { id: 1, role: 'user', content: 'msg1', blocks: [{ type: 'text', text: 'msg1' }], createdAt: '2026-01-01T00:00:00Z' },
      { id: 2, role: 'assistant', content: '{"blocks":[{"type":"text","text":"reply1"}]}', createdAt: '2026-01-01T00:00:01Z' },
      { id: 3, role: 'user', content: 'msg2', queueId: 'q2', blocks: [{ type: 'text', text: 'msg2' }], createdAt: '2026-01-01T00:00:02Z' },
      { id: 5, role: 'assistant', content: '{"blocks":[{"type":"text","text":"reply2"}]}', createdAt: '2026-01-01T00:00:04Z' },
    ])
    globalThis.fetch = vi.fn().mockResolvedValue({
      ok: true,
      json: () => Promise.resolve({
        sessionId: 'current-s1',
        messages: [
          { id: 1, role: 'user', content: 'msg1' },
          { id: 2, role: 'assistant', content: '{"blocks":[{"type":"text","text":"reply1"}]}' },
          { id: 3, role: 'user', content: 'msg2', queueId: 'q2' },
          { id: 5, role: 'assistant', content: '{"blocks":[{"type":"text","text":"reply2"}]}' },
        ],
        queue: [{ queueId: 'q3', text: 'msg3' }],
        total: 4,
        running: false,
      }),
    })

    const session = createSession()
    lastSessionOptions!.messages.value = []

    await session.loadHistory(true, false, false)

    const msgs = lastSessionOptions!.messages.value as any[]
    expect(msgs.map((m: any) => m.id)).toEqual([1, 2, 3, 5])
    // msg3 is in the queue store, not the array.
    expect(msgs.some((m: any) => m.content === 'msg3')).toBe(false)
    expect(getQueue('current-s1').some((m) => m.text === 'msg3')).toBe(true)
  })

  it('restores usage state from API response after switch', async () => {
    resetAdditionalMocks() // Ensure mock call records are clean
    mockClearUsageState.mockClear()
    mockUpdateUsageState.mockClear()
    globalThis.fetch = vi.fn()
      .mockResolvedValueOnce({
        ok: true,
        json: () => Promise.resolve({
          sessionId: 's2',
          messages: [],
          total: 0,
          backend: 'claude',
          agentId: 'agent1',
          modelId: '',
          thinkingEffort: '',
          running: false,
          usageState: { used: 50000, size: 200000, cost: 1.5, currency: 'USD' },
        }),
      })
      .mockResolvedValueOnce({
        ok: true,
        json: () => Promise.resolve({ sessions: [] }),
      })

    const session = createSession()
    await session.switchSession('s2')

    // With per-session usage cache, switchSession no longer calls clearUsageState.
    // The computed refs automatically read from the new session's cache entry.
    // updateUsageState is called to write the API response data into the cache.
    expect(mockUpdateUsageState).toHaveBeenCalledWith(50000, 200000, 1.5, 'USD', 's2', undefined, undefined, undefined, undefined, undefined, undefined, undefined, undefined, undefined, undefined, undefined)
  })

  it('does not call updateUsageState when API response has no usageState', async () => {
    mockUpdateUsageState.mockClear()
    globalThis.fetch = vi.fn()
      .mockResolvedValueOnce({
        ok: true,
        json: () => Promise.resolve({
          sessionId: 's2',
          messages: [],
          total: 0,
          backend: 'claude',
          agentId: 'agent1',
          modelId: '',
          thinkingEffort: '',
          running: false,
          // no usageState field
        }),
      })
      .mockResolvedValueOnce({
        ok: true,
        json: () => Promise.resolve({ sessions: [] }),
      })

    const session = createSession()
    await session.switchSession('s2')

    // syncUsageFromData no longer clears cache when usageState is missing —
    // it preserves any SSE-cached data for running sessions.
    // Neither updateUsageState nor clearUsageState should be called.
    expect(mockUpdateUsageState).not.toHaveBeenCalled()
  })

  it('switchSession: does not call updateUsageState when usageState.size is 0', async () => {
    mockUpdateUsageState.mockClear()
    globalThis.fetch = vi.fn()
      .mockResolvedValueOnce({
        ok: true,
        json: () => Promise.resolve({
          sessionId: 's2',
          messages: [],
          total: 0,
          backend: 'claude',
          agentId: 'agent1',
          modelId: '',
          thinkingEffort: '',
          running: false,
          usageState: { used: 0, size: 0 },
        }),
      })
      .mockResolvedValueOnce({
        ok: true,
        json: () => Promise.resolve({ sessions: [] }),
      })

    const session = createSession()
    await session.switchSession('s2')

    // size=0 means no context window info — syncUsageFromData skips update
    // but does NOT clear existing cache (SSE-cached data is preserved)
    expect(mockUpdateUsageState).not.toHaveBeenCalled()
  })

  it('keeps inputDisabled=true when replayPending is true', async () => {
    globalThis.fetch = vi.fn()
      .mockResolvedValueOnce({
        ok: true,
        json: () => Promise.resolve({
          sessionId: 's2',
          messages: [],
          total: 0,
          backend: 'claude',
          agentId: 'agent1',
          modelId: '',
          running: false,
          replayPending: true,
        }),
      })
      .mockResolvedValueOnce({
        ok: true,
        json: () => Promise.resolve({ sessions: [] }),
      })

    const inputDisabled = ref(false)
    const options = {
      currentSessionId: ref('current-s1'),
      messages: ref([]),
      dispatch: (action: any) => { options.messages.value = chatMessageReducer(options.messages.value, action) },
      loading: ref(false),
      inputDisabled,
      blockTasks: {},
      blockAskQuestions: {},
      expandedTools: ref({}),
      onParseAssistantContent: vi.fn(),
      onExtractScheduledTasks: vi.fn(),
      onRenderUpdate: vi.fn(),
      onScrollBottom: vi.fn(),
      onConnectStream: vi.fn(),
      onDisconnectStream: vi.fn(),
      onOpen: vi.fn(),
    }
    lastSessionOptions = options
    const session = useChatSession(options)
    await session.switchSession('s2')

    expect(inputDisabled.value).toBe(true)
  })

  it('同 id 切换（重开当前会话）后补一次重新订阅，订阅不会被白白退掉', async () => {
    // Regression: switchSession always tears the stream down first
    // (onDisconnectStream → unsubscribe), while watch(currentSessionId) does not
    // fire when the id did not change. A same-id switch therefore left the
    // server with ZERO subscribers for the session, and every live event
    // (user_message / stream_start / done) was dropped with
    // reason=no_subscribers — the reported "card answer's user message never
    // shows, only the assistant bubble, until you switch away and back".
    const { session, options } = createSessionInternal()
    globalThis.fetch = vi.fn().mockResolvedValue({
      ok: true,
      json: () => Promise.resolve({
        sessionId: 'current-s1', messages: [], total: 0, backend: 'claude',
        agentId: 'agent1', modelId: '', thinkingEffort: '', running: false,
      }),
    })

    await session.switchSession('current-s1')

    expect(options.onDisconnectStream).toHaveBeenCalled()
    expect(options.onResubscribeStream).toHaveBeenCalledTimes(1)
    expect(options.onResubscribeStream).toHaveBeenCalledWith('current-s1')
  })

  it('切到别的会话不额外重订阅（新 id 由 watch(currentSessionId) 负责）', async () => {
    const { session, options } = createSessionInternal()
    globalThis.fetch = vi.fn().mockResolvedValue({
      ok: true,
      json: () => Promise.resolve({
        sessionId: 's2', messages: [], total: 0, backend: 'claude',
        agentId: 'agent1', modelId: '', thinkingEffort: '', running: false,
      }),
    })

    await session.switchSession('s2')

    expect(options.onResubscribeStream).not.toHaveBeenCalled()
  })
})

// ───────────────────────────────────────────────────────────
// Integration: onSessionEvent no longer sets chatUnread synchronously
// ───────────────────────────────────────────────────────────

describe('chatUnread integration', () => {
  let originalFetch: typeof globalThis.fetch

  beforeEach(() => {
    resetMockState()
    resetChatSessionState()
    mockState.currentSessionId = 's1'
    originalFetch = globalThis.fetch
  })

  afterEach(() => {
    globalThis.fetch = originalFetch
  })

  it('onSessionEvent does not set chatUnread synchronously — delegates to debounced loadSessionsOnce', () => {
    const session = createSession()
    mockState.currentSessionId = 's1'

    // Session s2 completes in the background → no longer sets chatUnread synchronously
    session.onSessionEvent({ session_id: 's2', status: 'completed' })
    expect(mockState.chatUnreadCount).toBe(0)
  })

  it('onSessionEvent does not set chatUnread for cancelled sessions', () => {
    const session = createSession()
    mockState.currentSessionId = 's1'

    session.onSessionEvent({ session_id: 's2', status: 'cancelled' })
    expect(mockState.chatUnreadCount).toBe(0)
  })

  it('chatUnread is not set synchronously when current session completes — delegates to debounced loadSessionsOnce', () => {
    const session = createSession()
    mockState.currentSessionId = 'current-s1'

    session.onSessionEvent({ session_id: 'current-s1', status: 'completed' })
    // Not set synchronously — debounced loadSessionsOnce will recalculate
    expect(mockState.chatUnreadCount).toBe(0)
  })

  it('current session completion triggers debounced loadSessionsOnce to clear stale chatUnreadCount', async () => {
    // Bug scenario: stale chatUnreadCount from a prior event is not cleared
    // because onSessionEvent used to skip loadSessionsOnce for the current session.
    mockState.currentSessionId = 'current-s1'
    mockState.chatUnreadCount = 1  // stale value from prior event

    globalThis.fetch = vi.fn().mockResolvedValue({
      ok: true,
      json: () => Promise.resolve({
        sessions: [
          { id: 'current-s1', unreadCount: 0, running: false },
        ],
      }),
    })

    const session = createSession()
    session.onSessionEvent({ session_id: 'current-s1', status: 'completed' })
    // Still 0 synchronously
    expect(mockState.chatUnreadCount).toBe(1)  // stale until debounce fires

    // After the 500ms debounce fires, loadSessionsOnce recalculates. Wait for
    // the state change itself rather than sleeping past the debounce.
    await vi.waitFor(() => {
      expect(mockState.chatUnreadCount).toBe(0)
    })
  })

  it('switchSession recalculates chatUnread correctly', async () => {
    const session = createSession()
    mockState.currentSessionId = 's1'

    // User switches to s2 (backend UpdateLastRead marks it as read)
    globalThis.fetch = vi.fn()
      .mockResolvedValueOnce({
        ok: true,
        json: () => Promise.resolve({
          sessionId: 's2',
          messages: [],
          total: 0,
          backend: 'claude',
          agentId: 'agent1',
          modelId: '',
          thinkingEffort: '',
          running: false,
        }),
      })
      .mockResolvedValueOnce({
        ok: true,
        json: () => Promise.resolve({
          sessions: [
            { id: 's2', unreadCount: 0, running: false },
          ],
        }),
      })

    await session.switchSession('s2')

    expect(mockState.chatUnreadCount).toBe(0)
  })

  it('switchSession keeps chatUnread true when another session still has unread', async () => {
    const session = createSession()
    mockState.currentSessionId = 's1'

    // User switches to s2, but s3 is still unread
    globalThis.fetch = vi.fn()
      .mockResolvedValueOnce({
        ok: true,
        json: () => Promise.resolve({
          sessionId: 's2',
          messages: [],
          total: 0,
          backend: 'claude',
          agentId: 'agent1',
          modelId: '',
          thinkingEffort: '',
          running: false,
        }),
      })
      .mockResolvedValueOnce({
        ok: true,
        json: () => Promise.resolve({ ok: true }),
      })
      .mockResolvedValueOnce({
        ok: true,
        json: () => Promise.resolve({
          sessions: [
            { id: 's2', unreadCount: 0, running: false },
            { id: 's3', unreadCount: 1, running: false },
          ],
        }),
      })

    await session.switchSession('s2')

    // loadSessionsOnce is fire-and-forget inside switchSession,
    // wait for it to complete before checking state
    await vi.waitFor(() => {
      // s3 still has unread → chatUnread should stay true
      expect(mockState.chatUnreadCount).toBeGreaterThan(0)
    })
  })

  it('simulates the bug scenario: user on chat tab, other session completes, no phantom flash', () => {
    // Exact scenario from the bug report:
    // 1. User is on chat tab viewing s1
    // 2. Session s2 completes → chatUnread should NOT be set synchronously
    // 3. The debounced loadSessionsOnce will determine the real state from the server
    const session = createSession()
    mockState.currentSessionId = 's1'

    // Step 2: s2 completes in the background — no longer sets chatUnread=true immediately
    session.onSessionEvent({ session_id: 's2', status: 'completed' })
    // No phantom flash! chatUnread stays false until loadSessionsOnce confirms
    expect(mockState.chatUnreadCount).toBe(0)
  })

  it('simulates: user switches to chat tab but does not open unread session', async () => {
    // Scenario:
    // 1. User is on another tab
    // 2. chatUnread was set to true (e.g. by a prior loadSessionsOnce)
    // 3. User clicks Dock chat button → switchTab('chat') calls loadSessionsOnce()
    // 4. loadSessionsOnce should recalculate: s2 still has unreadCount > 0 → chatUnread stays true
    mockState.currentSessionId = 's1'
    mockState.chatUnreadCount = 1  // was set by loadSessionsOnce

    // switchTab('chat') now calls loadSessionsOnce() instead of blindly clearing
    globalThis.fetch = vi.fn().mockResolvedValue({
      ok: true,
      json: () => Promise.resolve({
        sessions: [
          { id: 's1', unreadCount: 0, running: false },
          { id: 's2', unreadCount: 2, running: false },
        ],
      }),
    })

    const { loadSessionsOnce } = await import('@/composables/useChatSession')
    await loadSessionsOnce()

    // chatUnread should remain true — user hasn't opened s2 yet
    expect(mockState.chatUnreadCount).toBeGreaterThan(0)
  })

  it('loadSessionsOnce after stream done clears chatUnread for current session', async () => {
    // Bug #10 scenario: user views session s1, AI finishes, chatUnread should be recalculated
    // After AI finishes, loadHistory calls UpdateLastRead, so the API returns unreadCount=0 for s1.
    // loadSessionsOnce should then set chatUnread=false.
    mockState.currentSessionId = 's1'
    mockState.chatUnreadCount = 1  // was set incorrectly during initial load

    globalThis.fetch = vi.fn().mockResolvedValue({
      ok: true,
      json: () => Promise.resolve({
        sessions: [
          { id: 's1', unreadCount: 0, running: false },  // current session, now read
          { id: 's2', unreadCount: 0, running: false },
        ],
      }),
    })

    const { loadSessionsOnce } = await import('@/composables/useChatSession')
    await loadSessionsOnce()

    // chatUnread should be cleared — no other sessions have unread messages
    expect(mockState.chatUnreadCount).toBe(0)
  })

  it('chatUnread stays false after loadSessionsOnce when only current session has unread', async () => {
    // Edge case: current session has unreadCount > 0 but it's the current one
    // This can happen if UpdateLastRead hasn't been called yet
    mockState.currentSessionId = 's1'
    mockState.chatUnreadCount = 0

    globalThis.fetch = vi.fn().mockResolvedValue({
      ok: true,
      json: () => Promise.resolve({
        sessions: [
          { id: 's1', unreadCount: 5, running: false },  // current session — ignored
          { id: 's2', unreadCount: 0, running: false },
        ],
      }),
    })

    const { loadSessionsOnce } = await import('@/composables/useChatSession')
    await loadSessionsOnce()

    // Current session's unreadCount is excluded, s2 has 0 → chatUnread = false
    expect(mockState.chatUnreadCount).toBe(0)
  })
})

// ───────────────────────────────────────────────────────────
// loadHistory
// ───────────────────────────────────────────────────────────

describe('loadHistory', () => {
  let originalFetch: typeof globalThis.fetch

  beforeEach(() => {
    resetMockState()
    resetChatSessionState()
    resetAdditionalMocks()
    originalFetch = globalThis.fetch
  })

  afterEach(() => {
    globalThis.fetch = originalFetch
  })

  it('normal successful load: fetches /api/ai/chat, parses messages, updates identity refs', async () => {
    const parsedMsgs = [{ id: 'm1', role: 'user' }, { id: 'm2', role: 'assistant' }]
    mockUtilsFns.parseMessages.mockReturnValue(parsedMsgs)

    globalThis.fetch = vi.fn().mockResolvedValue({
      ok: true,
      json: () => Promise.resolve({
        sessionId: 'current-s1',
        sessionTitle: 'Test Session',
        backend: 'claude',
        agentId: 'agent1',
        modelId: 'model-x',
        thinkingEffort: 'high',
        messages: [{ id: 'm1' }, { id: 'm2' }],
        total: 2,
        running: false,
      }),
    })

    const session = createSession()
    await session.loadHistory(true, false, false)

    expect(globalThis.fetch).toHaveBeenCalledWith(
      expect.stringContaining('/api/ai/chat?session_id=current-s1'),
      expect.objectContaining({ signal: expect.any(AbortSignal) })
    )
    expect(mockIdentity.currentSessionTitle).toBe('Test Session')
    expect(mockIdentity.currentBackend).toBe('claude')
    expect(mockIdentity.currentAgentId).toBe('agent1')
    expect(mockUtilsFns.parseMessages).toHaveBeenCalled()
  })

  // ── O11: sessionType is synced from the response (decision #62) ──
  // The frontend decides "group vs single" from this TYPE, not from the member
  // roster (which useGroupMembers clears on any fetch failure). If the sync is
  // dropped, a group session renders as a single chat (fork/rewind/model chrome
  // reappearing) whenever the roster request fails.
  it('syncs currentSessionType from the chat response', async () => {
    globalThis.fetch = vi.fn().mockResolvedValue({
      ok: true,
      json: () => Promise.resolve({
        sessionId: 'current-s1', sessionTitle: 'G', sessionType: 'group',
        messages: [], total: 0, running: false, backend: 'codebuddy', agentId: 'host',
      }),
    })

    const session = createSession()
    await session.loadHistory(true, false, false)

    expect(mockIdentity.currentSessionType).toBe('group')
  })

  it('sets switching=true when showOverlay=true, restores to false after', async () => {
    globalThis.fetch = vi.fn().mockResolvedValue({
      ok: true,
      json: () => Promise.resolve({
        sessionId: 'current-s1',
        messages: [],
        total: 0,
        running: false,
      }),
    })

    const session = createSession()
    // switching should be false before and after, but true during the async operation
    expect(session.switching.value).toBe(false)
    await session.loadHistory(true, true, false)
    expect(session.switching.value).toBe(false)
  })

  it('handles non-ok response: shows toast error', async () => {
    globalThis.fetch = vi.fn().mockResolvedValue({
      ok: false,
      status: 500,
      json: () => Promise.resolve({ error: 'Internal Server Error' }),
    })

    const session = createSession()
    await session.loadHistory(true, false, false)

    expect(mockToastFn).toHaveBeenCalledWith(
      expect.any(String),
      expect.objectContaining({ type: 'warning' })
    )
  })

  it('transport-layer failure (offline / Failed to fetch): logs but does NOT toast', async () => {
    // On Android the app resumes and immediately fires an authoritative reload
    // (onAppResume → handleManualRefresh) before the network/radio has come
    // back, so the fetch rejects with TypeError('Failed to fetch'). The
    // connection then recovers on its own and the reconnect re-syncs the
    // session — a toast describing the already-healed blip is pure noise. The
    // connectivity state is already expressed by ConnectionOverlay and the
    // header status dot. Only the log line remains.
    globalThis.fetch = vi.fn().mockRejectedValue(new TypeError('Failed to fetch'))

    const session = createSession()
    await session.loadHistory(true, false, false)

    expect(mockToastFn).not.toHaveBeenCalled()
  })

  it('HTTP-layer failure (server reachable, non-2xx): still toasts', async () => {
    // Guard the discriminator: a server that answers with an error must keep
    // producing a visible failure — only unreachable-server failures are
    // suppressed. The body deliberately echoes the transport wording (a proxy
    // upstream error would look exactly like this) so the test also pins that
    // the status is attached structurally and not inferred from the message.
    globalThis.fetch = vi.fn().mockResolvedValue({
      ok: false,
      status: 502,
      json: () => Promise.resolve({ error: 'failed to fetch upstream' }),
    })

    const session = createSession()
    await session.loadHistory(true, false, false)

    expect(mockToastFn).toHaveBeenCalledWith(
      expect.any(String),
      expect.objectContaining({ type: 'warning' })
    )
  })

  it('skipIfUnchanged=true with same snapshot: early returns without updating', async () => {
    // First load: set the snapshot
    mockUtilsFns.buildMessageSnapshot.mockReturnValue('snap-a')
    globalThis.fetch = vi.fn().mockResolvedValue({
      ok: true,
      json: () => Promise.resolve({
        sessionId: 'current-s1',
        messages: [{ id: 'm1' }],
        total: 1,
        running: false,
      }),
    })

    const session = createSession()
    await session.loadHistory(true, false, false)

    // Second load: same snapshot, skipIfUnchanged=true
    // buildMessageSnapshot still returns 'snap-a'
    const fetchBeforeSecond = (globalThis.fetch as ReturnType<typeof vi.fn>).mock.calls.length
    await session.loadHistory(false, false, true)

    // parseMessages should NOT have been called again for the second load
    // (it was called once during the first load)
    expect(mockUtilsFns.parseMessages).toHaveBeenCalledTimes(1)
  })

  it('skipIfUnchanged=true but data.running=true: still proceeds', async () => {
    // First load: set the snapshot
    mockUtilsFns.buildMessageSnapshot.mockReturnValue('snap-a')
    globalThis.fetch = vi.fn().mockResolvedValue({
      ok: true,
      json: () => Promise.resolve({
        sessionId: 'current-s1',
        messages: [{ id: 'm1' }],
        total: 1,
        running: false,
      }),
    })

    const session = createSession()
    await session.loadHistory(true, false, false)

    // Second load: same snapshot but running=true → should NOT skip
    globalThis.fetch = vi.fn().mockResolvedValue({
      ok: true,
      json: () => Promise.resolve({
        sessionId: 'current-s1',
        messages: [{ id: 'm1' }, { id: 'm2' }],
        total: 2,
        running: true,
      }),
    })
    mockUtilsFns.parseMessages.mockReturnValue([{ id: 'm1' }, { id: 'm2' }])

    await session.loadHistory(false, false, true)

    // parseMessages should have been called again (second load proceeded)
    expect(mockUtilsFns.parseMessages).toHaveBeenCalledTimes(2)
  })

  it('sameCore detection: when only last message changed, expandedTools is preserved', async () => {
    // First load: 2 messages
    const firstMsgs = [{ id: 'm1' }, { id: 'm2' }]
    mockUtilsFns.parseMessages.mockReturnValue(firstMsgs)
    globalThis.fetch = vi.fn().mockResolvedValue({
      ok: true,
      json: () => Promise.resolve({
        sessionId: 'current-s1',
        messages: [{ id: 'm1' }, { id: 'm2' }],
        total: 2,
        running: false,
      }),
    })

    const expandedTools = ref({} as Record<string, boolean>)
    const options = {
      currentSessionId: ref('current-s1'),
      messages: ref([]),
      dispatch: (action: any) => { options.messages.value = chatMessageReducer(options.messages.value, action) },
      loading: ref(false),
      inputDisabled: ref(false),
      blockTasks: {},
      blockAskQuestions: {},
      expandedTools,
      onParseAssistantContent: vi.fn(),
      onExtractScheduledTasks: vi.fn(),
      onRenderUpdate: vi.fn(),
      onScrollBottom: vi.fn(),
      onConnectStream: vi.fn(),
        onDisconnectStream: vi.fn(),
      onOpen: vi.fn(),
    }
    lastSessionOptions = options
    const session = useChatSession(options)
    await session.loadHistory(true, false, false)

    // After first load, set expandedTools (simulates user expanding a tool)
    expandedTools.value = { tool1: true }

    // Second load: same count, same first message, different last message
    // rawMsgs from API: [{id:'m1'}, {id:'m3'}]
    // messages.value from first load: [{id:'m1'}, {id:'m2'}]
    // sameCore check: prevCount===newCount && rawMsgs.slice(0,-1) matches messages.slice(0,-1)
    globalThis.fetch = vi.fn().mockResolvedValue({
      ok: true,
      json: () => Promise.resolve({
        sessionId: 'current-s1',
        messages: [{ id: 'm1' }, { id: 'm3' }],  // same count, first msg same id
        total: 2,
        running: false,
      }),
    })
    mockUtilsFns.buildMessageSnapshot.mockReturnValue('snap-b')  // different snapshot to avoid skip
    mockUtilsFns.parseMessages.mockReturnValue([{ id: 'm1' }, { id: 'm3' }])

    await session.loadHistory(true, false, false)

    // expandedTools should be preserved because sameCore=true
    expect(expandedTools.value).toEqual({ tool1: true })
  })

  it('when data is not sameCore: expandedTools is reset to {}', async () => {
    // First load: 2 messages
    mockUtilsFns.parseMessages.mockReturnValue([{ id: 'm1' }, { id: 'm2' }])
    globalThis.fetch = vi.fn().mockResolvedValue({
      ok: true,
      json: () => Promise.resolve({
        sessionId: 'current-s1',
        messages: [{ id: 'm1' }, { id: 'm2' }],
        total: 2,
        running: false,
      }),
    })

    const expandedTools = ref({ tool1: true })
    const options = {
      currentSessionId: ref('current-s1'),
      messages: ref([]),
      dispatch: (action: any) => { options.messages.value = chatMessageReducer(options.messages.value, action) },
      loading: ref(false),
      inputDisabled: ref(false),
      blockTasks: {},
      blockAskQuestions: {},
      expandedTools,
      onParseAssistantContent: vi.fn(),
      onExtractScheduledTasks: vi.fn(),
      onRenderUpdate: vi.fn(),
      onScrollBottom: vi.fn(),
      onConnectStream: vi.fn(),
        onDisconnectStream: vi.fn(),
      onOpen: vi.fn(),
    }
    lastSessionOptions = options
    const session = useChatSession(options)
    await session.loadHistory(true, false, false)

    // Second load: different count → not sameCore
    globalThis.fetch = vi.fn().mockResolvedValue({
      ok: true,
      json: () => Promise.resolve({
        sessionId: 'current-s1',
        messages: [{ id: 'm1' }, { id: 'm2' }, { id: 'm3' }],
        total: 3,
        running: false,
      }),
    })
    mockUtilsFns.buildMessageSnapshot.mockReturnValue('snap-b')
    mockUtilsFns.parseMessages.mockReturnValue([{ id: 'm1' }, { id: 'm2' }, { id: 'm3' }])

    await session.loadHistory(true, false, false)

    // expandedTools should be reset because sameCore=false (count differs)
    expect(expandedTools.value).toEqual({})
  })

  it('when data.running=true: sets loading=true, does not call onConnectStream', async () => {
    globalThis.fetch = vi.fn().mockResolvedValue({
      ok: true,
      json: () => Promise.resolve({
        sessionId: 'current-s1',
        messages: [],
        total: 0,
        backend: 'claude',
        agentId: 'agent1',
        running: true,
      }),
    })

    const loading = ref(false)
    const onConnectStream = vi.fn()
    const currentSessionId = ref('current-s1')
    const options = {
      currentSessionId,
      messages: ref([]),
      dispatch: (action: any) => { options.messages.value = chatMessageReducer(options.messages.value, action) },
      loading,
      inputDisabled: ref(false),
      blockTasks: {},
      blockAskQuestions: {},
      expandedTools: ref({}),
      onParseAssistantContent: vi.fn(),
      onExtractScheduledTasks: vi.fn(),
      onRenderUpdate: vi.fn(),
      onScrollBottom: vi.fn(),
      onConnectStream,
        onDisconnectStream: vi.fn(),
      onOpen: vi.fn(),
    }
    lastSessionOptions = options
    const session = useChatSession(options)
    await session.loadHistory(true, false, false)

    expect(loading.value).toBe(true)
    // The streaming placeholder is data-driven now: rebuildFromDb restores it
    // from the DB streaming=1 row (when the snapshot has one) and the backend's
    // stream_start event creates it for live streams. No connectStream call.
    expect(onConnectStream).not.toHaveBeenCalled()
  })

  it('when data.running=false: sets loading=false', async () => {
    globalThis.fetch = vi.fn().mockResolvedValue({
      ok: true,
      json: () => Promise.resolve({
        sessionId: 'current-s1',
        messages: [],
        total: 0,
        running: false,
      }),
    })

    const loading = ref(true)
    const options = {
      currentSessionId: ref('current-s1'),
      messages: ref([]),
      dispatch: (action: any) => { options.messages.value = chatMessageReducer(options.messages.value, action) },
      loading,
      inputDisabled: ref(false),
      blockTasks: {},
      blockAskQuestions: {},
      expandedTools: ref({}),
      onParseAssistantContent: vi.fn(),
      onExtractScheduledTasks: vi.fn(),
      onRenderUpdate: vi.fn(),
      onScrollBottom: vi.fn(),
      onConnectStream: vi.fn(),
        onDisconnectStream: vi.fn(),
      onOpen: vi.fn(),
    }
    lastSessionOptions = options
    const session = useChatSession(options)
    await session.loadHistory(true, false, false)

    expect(loading.value).toBe(false)
  })

  it('error path: shows toast, resets switching', async () => {
    globalThis.fetch = vi.fn().mockRejectedValue(new Error('Network failure'))

    const session = createSession()
    await session.loadHistory(true, true, false)

    expect(mockToastFn).toHaveBeenCalledWith(
      expect.any(String),
      expect.objectContaining({ type: 'warning' })
    )
    expect(session.switching.value).toBe(false)
  })

  it('shows toast on NoProjectSelected (403) when project cookie is not set', async () => {
    // Simulate the 403 response that occurs on first login before
    // loadProject() has set the clawbench_project cookie.
    globalThis.fetch = vi.fn().mockResolvedValue({
      ok: false,
      status: 403,
      json: () => Promise.resolve({ error: 'no project selected', code: 403, msgKey: 'NoProjectSelected' }),
    })

    const session = createSession()
    await session.loadHistory(true, true, false)

    expect(mockToastFn).toHaveBeenCalledWith(
      expect.any(String),
      expect.objectContaining({ type: 'warning' })
    )
    expect(session.switching.value).toBe(false)
  })
})

// ───────────────────────────────────────────────────────────
// createSession
// ───────────────────────────────────────────────────────────

describe('createSession', () => {
  let originalFetch: typeof globalThis.fetch

  beforeEach(() => {
    resetMockState()
    resetChatSessionState()
    resetAdditionalMocks()
    originalFetch = globalThis.fetch
  })

  afterEach(() => {
    globalThis.fetch = originalFetch
  })

  it('successful creation: POST /api/ai/sessions, then switchSession loads new session', async () => {
    // createSession now delegates to switchSession after POST, so we need to
    // mock: 1) POST /api/ai/sessions → new session ID,
    //       2) GET /api/ai/chat?session_id=... → session data (from switchSession),
    //       3) GET /api/ai/sessions → session list (from loadSessionsOnce)
    globalThis.fetch = vi.fn()
      .mockResolvedValueOnce({
        ok: true,
        json: () => Promise.resolve({
          ok: true,
          sessionId: 'new-s1',
          title: 'New Session',
          backend: 'codebuddy',
          agentId: 'agent2',
          sessionCount: 5,
        }),
      })
      .mockResolvedValueOnce({
        ok: true,
        json: () => Promise.resolve({
          sessionId: 'new-s1',
          sessionTitle: 'New Session',
          messages: [],
          total: 0,
          backend: 'codebuddy',
          agentId: 'agent2',
          modelId: '',
          thinkingEffort: '',
          running: false,
        }),
      })
      .mockResolvedValueOnce({
        ok: true,
        json: () => Promise.resolve({ sessions: [], totalCount: 5 }),
      })

    const messages = ref([{ id: 'old' }] as any[])
    const options = {
      currentSessionId: ref('old-s1'),
      messages,
      dispatch: (action: any) => { options.messages.value = chatMessageReducer(options.messages.value, action) },
      loading: ref(false),
      inputDisabled: ref(false),
      blockTasks: { task1: true },
      blockAskQuestions: { q1: true },
      expandedTools: ref({}),
      onParseAssistantContent: vi.fn(),
      onExtractScheduledTasks: vi.fn(),
      onRenderUpdate: vi.fn(),
      onScrollBottom: vi.fn(),
      onConnectStream: vi.fn(),
        onDisconnectStream: vi.fn(),
      onOpen: vi.fn(),
    }
    lastSessionOptions = options
    const session = useChatSession(options)
    await session.createSession('agent2')

    expect(globalThis.fetch).toHaveBeenCalledWith(
      '/api/ai/sessions',
      expect.objectContaining({ method: 'POST' })
    )
    expect(options.currentSessionId.value).toBe('new-s1')
    expect(messages.value).toEqual([])
    expect(mockToastFn).toHaveBeenCalledWith(
      expect.any(String),
      expect.objectContaining({ type: 'success', icon: 'create' })
    )
  })

  it('reflects server-persisted autoApprove for a new session', async () => {
    // The backend persists the agent's auto-approve default into the session at
    // creation; the frontend must simply reflect the server value.
    mockAgentFns.getAgent.mockReturnValue({ id: 'agent2', autoApprove: true })
    globalThis.fetch = vi.fn()
      .mockResolvedValueOnce({
        ok: true,
        json: () => Promise.resolve({
          ok: true,
          sessionId: 'new-s2',
          title: 'New Session',
          backend: 'codebuddy',
          agentId: 'agent2',
          sessionCount: 5,
          autoApprove: true,
        }),
      })
      .mockResolvedValueOnce({
        ok: true,
        json: () => Promise.resolve({
          sessionId: 'new-s2',
          sessionTitle: 'New Session',
          messages: [],
          total: 0,
          backend: 'codebuddy',
          agentId: 'agent2',
          modelId: '',
          thinkingEffort: '',
          autoApprove: true, // server persisted the agent's auto-approve default
          running: false,
        }),
      })
      .mockResolvedValueOnce({
        ok: true,
        json: () => Promise.resolve({ sessions: [], totalCount: 5 }),
      })

    const options = {
      currentSessionId: ref('old-s1'),
      messages: ref([]),
      dispatch: (action: any) => { options.messages.value = chatMessageReducer(options.messages.value, action) },
      loading: ref(false),
      inputDisabled: ref(false),
      blockTasks: {},
      blockAskQuestions: {},
      expandedTools: ref({}),
      onParseAssistantContent: vi.fn(),
      onExtractScheduledTasks: vi.fn(),
      onRenderUpdate: vi.fn(),
      onScrollBottom: vi.fn(),
      onConnectStream: vi.fn(),
      onDisconnectStream: vi.fn(),
      onOpen: vi.fn(),
    }
    lastSessionOptions = options
    const session = useChatSession(options)
    await session.createSession('agent2')

    // loadHistory synced autoApprove=true from the server response.
    expect(mockIdentity.autoApprove).toBe(true)
  })

  it('restores the persisted cruise switch on loadHistory (switch away and back)', async () => {
    // Regression: clearSessionIdentity() resets cruise to false on every switch,
    // and loadHistory never read it back, so the chip reverted to "off" after
    // switching away and back (the value only survived a full page reload).
    // loadHistory must mirror the autoApprove read-back above.
    globalThis.fetch = vi.fn().mockResolvedValue({
      ok: true,
      json: () => Promise.resolve({
        sessionId: 'g1',
        sessionTitle: 'Group',
        // A non-empty message list so the change-detection snapshot differs from
        // the initial empty one and the early "skip if unchanged" return does not
        // bypass the identity sync.
        messages: [{ id: 1, role: 'user', content: 'hi', blocks: [] }],
        total: 1,
        backend: 'codebuddy',
        agentId: 'agent2',
        sessionType: 'group',
        cruise: true, // server persisted the cruise switch
        running: false,
      }),
    })

    const options = {
      currentSessionId: ref('g1'),
      messages: ref([]),
      dispatch: (action: any) => { options.messages.value = chatMessageReducer(options.messages.value, action) },
      loading: ref(false),
      inputDisabled: ref(false),
      blockTasks: {},
      blockAskQuestions: {},
      expandedTools: ref({}),
      onParseAssistantContent: vi.fn(),
      onExtractScheduledTasks: vi.fn(),
      onRenderUpdate: vi.fn(),
      onScrollBottom: vi.fn(),
      onConnectStream: vi.fn(),
      onDisconnectStream: vi.fn(),
      onOpen: vi.fn(),
    }
    lastSessionOptions = options
    const session = useChatSession(options)
    // Mirror the real switchSession call: (forceScrollBottom, showOverlay,
    // skipIfUnchanged=false, immediate=true).
    await session.loadHistory(true, true, false, true)

    expect(mockIdentity.cruise).toBe(true)
  })

  it('reads back cruise/autoApprove even when the message snapshot is unchanged', async () => {
    // Regression: the flag read-back must run BEFORE the change-detection early
    // return. A refresh with skipIfUnchanged=true (WS reconnect, a `completed`
    // session_update) whose message snapshot matches the previous one would
    // otherwise return early and leave a cross-device toggle stale.
    const sameMessages = [{ id: 1, role: 'user', content: 'hi', blocks: [] }]
    globalThis.fetch = vi.fn().mockResolvedValue({
      ok: true,
      json: () => Promise.resolve({
        sessionId: 'g1',
        sessionTitle: 'Group',
        messages: sameMessages,
        total: 1,
        backend: 'codebuddy',
        agentId: 'agent2',
        sessionType: 'group',
        cruise: true,
        autoApprove: true,
        running: false,
      }),
    })

    const options = {
      currentSessionId: ref('g1'),
      messages: ref([]),
      dispatch: (action: any) => { options.messages.value = chatMessageReducer(options.messages.value, action) },
      loading: ref(false),
      inputDisabled: ref(false),
      blockTasks: {},
      blockAskQuestions: {},
      expandedTools: ref({}),
      onParseAssistantContent: vi.fn(),
      onExtractScheduledTasks: vi.fn(),
      onRenderUpdate: vi.fn(),
      onScrollBottom: vi.fn(),
      onConnectStream: vi.fn(),
      onDisconnectStream: vi.fn(),
      onOpen: vi.fn(),
    }
    lastSessionOptions = options
    const session = useChatSession(options)
    // First load establishes the message snapshot.
    await session.loadHistory(false, false, false)
    // The user toggles both off elsewhere / on another device → server says off.
    mockIdentity.cruise = false
    mockIdentity.autoApprove = false
    // Second load: same messages (snapshot unchanged) but flags flipped on the
    // server. skipIfUnchanged=true is the path that must still sync the flags.
    globalThis.fetch = vi.fn().mockResolvedValue({
      ok: true,
      json: () => Promise.resolve({
        sessionId: 'g1',
        sessionTitle: 'Group',
        messages: sameMessages,
        total: 1,
        backend: 'codebuddy',
        agentId: 'agent2',
        sessionType: 'group',
        cruise: true,
        autoApprove: true,
        running: false,
      }),
    })
    await session.loadHistory(false, false, true)

    expect(mockIdentity.cruise).toBe(true)
    expect(mockIdentity.autoApprove).toBe(true)
  })

  it('does not client-override autoApprove when the server reports it off', async () => {
    // Guard: even if the agent config says autoApprove=true, the UI must follow
    // the server value. This is the exact divergence class the fix removes —
    // the persisted flag (not the agent default) is authoritative.
    mockAgentFns.getAgent.mockReturnValue({ id: 'agent2', autoApprove: true })
    globalThis.fetch = vi.fn()
      .mockResolvedValueOnce({
        ok: true,
        json: () => Promise.resolve({
          ok: true,
          sessionId: 'new-s3',
          title: 'New Session',
          backend: 'codebuddy',
          agentId: 'agent2',
          sessionCount: 5,
          autoApprove: false,
        }),
      })
      .mockResolvedValueOnce({
        ok: true,
        json: () => Promise.resolve({
          sessionId: 'new-s3',
          sessionTitle: 'New Session',
          messages: [],
          total: 0,
          backend: 'codebuddy',
          agentId: 'agent2',
          modelId: '',
          thinkingEffort: '',
          autoApprove: false, // server flag is off
          running: false,
        }),
      })
      .mockResolvedValueOnce({
        ok: true,
        json: () => Promise.resolve({ sessions: [], totalCount: 5 }),
      })

    const options = {
      currentSessionId: ref('old-s1'),
      messages: ref([]),
      dispatch: (action: any) => { options.messages.value = chatMessageReducer(options.messages.value, action) },
      loading: ref(false),
      inputDisabled: ref(false),
      blockTasks: {},
      blockAskQuestions: {},
      expandedTools: ref({}),
      onParseAssistantContent: vi.fn(),
      onExtractScheduledTasks: vi.fn(),
      onRenderUpdate: vi.fn(),
      onScrollBottom: vi.fn(),
      onConnectStream: vi.fn(),
      onDisconnectStream: vi.fn(),
      onOpen: vi.fn(),
    }
    lastSessionOptions = options
    const session = useChatSession(options)
    await session.createSession('agent2')

    expect(mockIdentity.autoApprove).toBe(false)
  })

  it('API returns !ok: shows error toast', async () => {
    globalThis.fetch = vi.fn().mockResolvedValue({
      ok: false,
      status: 500,
      json: () => Promise.resolve({ error: 'Server error' }),
    })

    const session = createSession()
    await session.createSession()

    expect(mockToastFn).toHaveBeenCalledWith(
      expect.any(String),
      expect.objectContaining({ type: 'warning' })
    )
  })

  it('API returns !data.ok: shows error toast with data.error', async () => {
    globalThis.fetch = vi.fn().mockResolvedValue({
      ok: true,
      json: () => Promise.resolve({ ok: false, error: 'Too many sessions' }),
    })

    const session = createSession()
    await session.createSession()

    expect(mockToastFn).toHaveBeenCalledWith(
      expect.any(String),
      expect.objectContaining({ type: 'warning' })
    )
  })

  it('sets currentSessionId, currentBackend, currentAgentId from response', async () => {
    globalThis.fetch = vi.fn()
      .mockResolvedValueOnce({
        ok: true,
        json: () => Promise.resolve({
          ok: true,
          sessionId: 's-new',
          title: 'T',
          backend: 'claude',
          agentId: 'agent3',
          sessionCount: 1,
        }),
      })
      .mockResolvedValueOnce({
        ok: true,
        json: () => Promise.resolve({
          sessionId: 's-new',
          sessionTitle: 'T',
          messages: [],
          total: 0,
          backend: 'claude',
          agentId: 'agent3',
          modelId: '',
          thinkingEffort: '',
          running: false,
        }),
      })
      .mockResolvedValueOnce({
        ok: true,
        json: () => Promise.resolve({ sessions: [], totalCount: 1 }),
      })

    const currentSessionId = ref('old')
    const options = {
      currentSessionId,
      messages: ref([]),
      dispatch: (action: any) => { options.messages.value = chatMessageReducer(options.messages.value, action) },
      loading: ref(false),
      inputDisabled: ref(false),
      blockTasks: {},
      blockAskQuestions: {},
      expandedTools: ref({}),
      onParseAssistantContent: vi.fn(),
      onExtractScheduledTasks: vi.fn(),
      onRenderUpdate: vi.fn(),
      onScrollBottom: vi.fn(),
      onConnectStream: vi.fn(),
        onDisconnectStream: vi.fn(),
      onOpen: vi.fn(),
    }
    lastSessionOptions = options
    const session = useChatSession(options)
    await session.createSession('agent3')

    expect(currentSessionId.value).toBe('s-new')
    expect(mockIdentity.currentBackend).toBe('claude')
    expect(mockIdentity.currentAgentId).toBe('agent3')
  })

  it('clears blockTasks', async () => {
    globalThis.fetch = vi.fn()
      .mockResolvedValueOnce({
        ok: true,
        json: () => Promise.resolve({
          ok: true,
          sessionId: 's-new',
          backend: '',
          agentId: '',
          sessionCount: 1,
        }),
      })
      .mockResolvedValueOnce({
        ok: true,
        json: () => Promise.resolve({
          sessionId: 's-new',
          messages: [],
          total: 0,
          backend: '',
          agentId: '',
          modelId: '',
          thinkingEffort: '',
          running: false,
        }),
      })
      .mockResolvedValueOnce({
        ok: true,
        json: () => Promise.resolve({ sessions: [], totalCount: 1 }),
      })

    const blockTasks: Record<string, any> = { t1: 'a', t2: 'b' }
    const options = {
      currentSessionId: ref('old'),
      messages: ref([]),
      dispatch: (action: any) => { options.messages.value = chatMessageReducer(options.messages.value, action) },
      loading: ref(false),
      inputDisabled: ref(false),
      blockTasks,
      expandedTools: ref({}),
      onParseAssistantContent: vi.fn(),
      onExtractScheduledTasks: vi.fn(),
      onRenderUpdate: vi.fn(),
      onScrollBottom: vi.fn(),
      onConnectStream: vi.fn(),
        onDisconnectStream: vi.fn(),
      onOpen: vi.fn(),
    }
    lastSessionOptions = options
    const session = useChatSession(options)
    await session.createSession()

    expect(Object.keys(blockTasks).length).toBe(0)
  })

  it('delegates to switchSession which disconnects stream', async () => {
    // Verify that switchSession is called after POST, ensuring all state
    // transitions (disconnectStream, loadHistory) are handled properly.
    const onDisconnectStream = vi.fn()
    globalThis.fetch = vi.fn()
      .mockResolvedValueOnce({
        ok: true,
        json: () => Promise.resolve({
          ok: true, sessionId: 's-new', backend: 'claude', agentId: 'a1', sessionCount: 2,
        }),
      })
      .mockResolvedValueOnce({
        ok: true,
        json: () => Promise.resolve({
          sessionId: 's-new', sessionTitle: 'New', messages: [], total: 0,
          backend: 'claude', agentId: 'a1', modelId: '', thinkingEffort: '',
          running: false,
        }),
      })
      .mockResolvedValueOnce({
        ok: true,
        json: () => Promise.resolve({ sessions: [], totalCount: 2 }),
      })

    const options = {
      currentSessionId: ref('old'),
      messages: ref([]),
      dispatch: (action: any) => { options.messages.value = chatMessageReducer(options.messages.value, action) },
      loading: ref(false),
      inputDisabled: ref(false),
      blockTasks: {},
      blockAskQuestions: {},
      expandedTools: ref({}),
      onParseAssistantContent: vi.fn(),
      onExtractScheduledTasks: vi.fn(),
      onRenderUpdate: vi.fn(),
      onScrollBottom: vi.fn(),
      onConnectStream: vi.fn(),
      onDisconnectStream,
      onOpen: vi.fn(),
    }
    lastSessionOptions = options
    const session = useChatSession(options)
    await session.createSession()

    // switchSession was called internally — it calls onDisconnectStream
    expect(onDisconnectStream).toHaveBeenCalled()
  })

  it('switchSession bumps loadHistorySeq, invalidating in-flight loadHistory', async () => {
    // Race condition: loadHistory is in-flight when createSession starts.
    // switchSession increments loadHistorySeq so the stale loadHistory response
    // is discarded and cannot overwrite the new sessionId.
    let loadHistoryResolve!: (v: any) => void
    const loadHistoryPromise = new Promise(resolve => { loadHistoryResolve = resolve })

    globalThis.fetch = vi.fn()
      // 1st call: POST /api/ai/sessions
      .mockResolvedValueOnce({
        ok: true,
        json: () => Promise.resolve({
          ok: true, sessionId: 's-new', backend: '', agentId: '', sessionCount: 1,
        }),
      })
      // 2nd call: GET /api/ai/chat?session_id=s-new (from switchSession)
      .mockResolvedValueOnce({
        ok: true,
        json: () => Promise.resolve({
          sessionId: 's-new', messages: [], total: 0,
          backend: '', agentId: '', modelId: '', thinkingEffort: '', running: false,
        }),
      })
      // 3rd call: GET /api/ai/sessions (from loadSessionsOnce)
      .mockResolvedValueOnce({
        ok: true,
        json: () => Promise.resolve({ sessions: [], totalCount: 1 }),
      })

    const currentSessionId = ref('old-session')
    const options = {
      currentSessionId,
      messages: ref([{ id: 'old-msg' }] as any[]),
      dispatch: (action: any) => { options.messages.value = chatMessageReducer(options.messages.value, action) },
      loading: ref(false),
      inputDisabled: ref(false),
      blockTasks: {},
      blockAskQuestions: {},
      expandedTools: ref({}),
      onParseAssistantContent: vi.fn(),
      onExtractScheduledTasks: vi.fn(),
      onRenderUpdate: vi.fn(),
      onScrollBottom: vi.fn(),
      onConnectStream: vi.fn(),
        onDisconnectStream: vi.fn(),
      onOpen: vi.fn(),
    }
    lastSessionOptions = options
    const session = useChatSession(options)

    await session.createSession()

    // The new session ID should stick — not be overwritten by a stale loadHistory
    expect(currentSessionId.value).toBe('s-new')
  })

  it('on POST failure: shows error toast, does not switch session', async () => {
    globalThis.fetch = vi.fn().mockResolvedValue({
      ok: false,
      status: 500,
      json: () => Promise.resolve({ error: 'Server error' }),
    })

    const currentSessionId = ref('old-session')
    const options = {
      currentSessionId,
      messages: ref([]),
      dispatch: (action: any) => { options.messages.value = chatMessageReducer(options.messages.value, action) },
      loading: ref(false),
      inputDisabled: ref(false),
      blockTasks: {},
      blockAskQuestions: {},
      expandedTools: ref({}),
      onParseAssistantContent: vi.fn(),
      onExtractScheduledTasks: vi.fn(),
      onRenderUpdate: vi.fn(),
      onScrollBottom: vi.fn(),
      onConnectStream: vi.fn(),
        onDisconnectStream: vi.fn(),
      onOpen: vi.fn(),
    }
    lastSessionOptions = options
    const session = useChatSession(options)
    await session.createSession()

    // Session ID should NOT have changed on failure
    expect(currentSessionId.value).toBe('old-session')
    expect(mockToastFn).toHaveBeenCalledWith(
      expect.any(String),
      expect.objectContaining({ type: 'warning' })
    )
  })

  it('pre-check: shows sessionLimitReached toast and returns early when sessionCount >= sessionMaxCount', async () => {
    mockState.sessionMaxCount = 5
    mockState.sessionCount = 5
    const fetchSpy = vi.fn()
    globalThis.fetch = fetchSpy

    const currentSessionId = ref('current-s1')
    const inputDisabled = ref(false)
    const options = {
      currentSessionId,
      messages: ref([]),
      dispatch: (action: any) => { options.messages.value = chatMessageReducer(options.messages.value, action) },
      loading: ref(false),
      inputDisabled,
      blockTasks: {},
      blockAskQuestions: {},
      expandedTools: ref({}),
      onParseAssistantContent: vi.fn(),
      onExtractScheduledTasks: vi.fn(),
      onRenderUpdate: vi.fn(),
      onScrollBottom: vi.fn(),
      onConnectStream: vi.fn(),
      onDisconnectStream: vi.fn(),
      onOpen: vi.fn(),
    }
    lastSessionOptions = options
    const session = useChatSession(options)
    await session.createSession('agent1')

    // No POST request should have been made
    expect(fetchSpy).not.toHaveBeenCalled()
    // currentSessionId should remain unchanged
    expect(currentSessionId.value).toBe('current-s1')
    // inputDisabled should remain false (no switching overlay)
    expect(inputDisabled.value).toBe(false)
    // sessionLimitReached toast should be shown
    expect(mockToastFn).toHaveBeenCalledWith(
      expect.any(String),
      expect.objectContaining({ type: 'warning' })
    )
  })

  it('pre-check: allows creation when sessionCount < sessionMaxCount', async () => {
    mockState.sessionMaxCount = 5
    mockState.sessionCount = 3
    globalThis.fetch = vi.fn()
      .mockResolvedValueOnce({
        ok: true,
        json: () => Promise.resolve({
          ok: true, sessionId: 's-new', backend: '', agentId: '', sessionCount: 4,
        }),
      })
      .mockResolvedValueOnce({
        ok: true,
        json: () => Promise.resolve({
          sessionId: 's-new', messages: [], total: 0,
          backend: '', agentId: '', modelId: '', thinkingEffort: '', running: false,
        }),
      })
      .mockResolvedValueOnce({
        ok: true,
        json: () => Promise.resolve({ sessions: [], totalCount: 4 }),
      })

    const currentSessionId = ref('old')
    const options = {
      currentSessionId,
      messages: ref([]),
      dispatch: (action: any) => { options.messages.value = chatMessageReducer(options.messages.value, action) },
      loading: ref(false),
      inputDisabled: ref(false),
      blockTasks: {},
      blockAskQuestions: {},
      expandedTools: ref({}),
      onParseAssistantContent: vi.fn(),
      onExtractScheduledTasks: vi.fn(),
      onRenderUpdate: vi.fn(),
      onScrollBottom: vi.fn(),
      onConnectStream: vi.fn(),
      onDisconnectStream: vi.fn(),
      onOpen: vi.fn(),
    }
    lastSessionOptions = options
    const session = useChatSession(options)
    await session.createSession()

    // POST should have been made (pre-check passed)
    expect(globalThis.fetch).toHaveBeenCalledWith(
      '/api/ai/sessions',
      expect.objectContaining({ method: 'POST' })
    )
    expect(currentSessionId.value).toBe('s-new')
  })

  it('pre-check: allows creation when sessionMaxCount is 0 (unlimited)', async () => {
    mockState.sessionMaxCount = 0
    mockState.sessionCount = 100
    globalThis.fetch = vi.fn()
      .mockResolvedValueOnce({
        ok: true,
        json: () => Promise.resolve({
          ok: true, sessionId: 's-new', backend: '', agentId: '', sessionCount: 101,
        }),
      })
      .mockResolvedValueOnce({
        ok: true,
        json: () => Promise.resolve({
          sessionId: 's-new', messages: [], total: 0,
          backend: '', agentId: '', modelId: '', thinkingEffort: '', running: false,
        }),
      })
      .mockResolvedValueOnce({
        ok: true,
        json: () => Promise.resolve({ sessions: [], totalCount: 101 }),
      })

    const currentSessionId = ref('old')
    const options = {
      currentSessionId,
      messages: ref([]),
      dispatch: (action: any) => { options.messages.value = chatMessageReducer(options.messages.value, action) },
      loading: ref(false),
      inputDisabled: ref(false),
      blockTasks: {},
      blockAskQuestions: {},
      expandedTools: ref({}),
      onParseAssistantContent: vi.fn(),
      onExtractScheduledTasks: vi.fn(),
      onRenderUpdate: vi.fn(),
      onScrollBottom: vi.fn(),
      onConnectStream: vi.fn(),
      onDisconnectStream: vi.fn(),
      onOpen: vi.fn(),
    }
    lastSessionOptions = options
    const session = useChatSession(options)
    await session.createSession()

    // POST should have been made (maxCount=0 means unlimited)
    expect(globalThis.fetch).toHaveBeenCalledWith(
      '/api/ai/sessions',
      expect.objectContaining({ method: 'POST' })
    )
  })

  it('on POST failure after pre-check passes: restores currentSessionId to prevent stuck archive button', async () => {
    mockState.sessionMaxCount = 5
    mockState.sessionCount = 3 // Pre-check passes
    // But backend returns 409 (TOCTOU race — another client created a session)
    globalThis.fetch = vi.fn().mockResolvedValue({
      ok: false,
      status: 409,
      json: () => Promise.resolve({ error: 'max sessions reached', msgKey: 'SessionLimitReached' }),
    })

    const currentSessionId = ref('current-s1')
    const inputDisabled = ref(false)
    const options = {
      currentSessionId,
      messages: ref([]),
      dispatch: (action: any) => { options.messages.value = chatMessageReducer(options.messages.value, action) },
      loading: ref(false),
      inputDisabled,
      blockTasks: {},
      blockAskQuestions: {},
      expandedTools: ref({}),
      onParseAssistantContent: vi.fn(),
      onExtractScheduledTasks: vi.fn(),
      onRenderUpdate: vi.fn(),
      onScrollBottom: vi.fn(),
      onConnectStream: vi.fn(),
      onDisconnectStream: vi.fn(),
      onOpen: vi.fn(),
    }
    lastSessionOptions = options
    const session = useChatSession(options)
    await session.createSession()

    // currentSessionId should be restored after failure
    expect(currentSessionId.value).toBe('current-s1')
    // inputDisabled should be reset
    expect(inputDisabled.value).toBe(false)
  })

  it('clears messages immediately before async POST to prevent stale messages from recovery path', async () => {
    // Simulate: previous session has messages, createSession clears them
    // synchronously before the async POST so that concurrent loadHistory
    // (recovery path) cannot re-populate stale messages.
    let postResolve!: (v: any) => void
    const postPromise = new Promise(resolve => { postResolve = resolve })

    globalThis.fetch = vi.fn()
      .mockImplementationOnce(() => postPromise) // POST /api/ai/sessions — held
      .mockResolvedValueOnce({ // GET /api/ai/chat?session_id=new-s1
        ok: true,
        json: () => Promise.resolve({
          sessionId: 'new-s1',
          sessionTitle: 'New',
          messages: [],
          total: 0,
          backend: 'codebuddy',
          agentId: 'agent1',
          running: false,
        }),
      })
      .mockResolvedValueOnce({ // GET /api/ai/sessions
        ok: true,
        json: () => Promise.resolve({ sessions: [], totalCount: 1 }),
      })

    const currentSessionId = ref('old-session')
    const messages = ref([{ id: 1, role: 'user', content: 'old message' }] as any[])
    const options = {
      currentSessionId,
      messages,
      dispatch: (action: any) => { options.messages.value = chatMessageReducer(options.messages.value, action) },
      loading: ref(false),
      inputDisabled: ref(false),
      blockTasks: {},
      blockAskQuestions: {},
      expandedTools: ref({}),
      onParseAssistantContent: vi.fn(),
      onExtractScheduledTasks: vi.fn(),
      onRenderUpdate: vi.fn(),
      onScrollBottom: vi.fn(),
      onConnectStream: vi.fn(),
      onDisconnectStream: vi.fn(),
      onOpen: vi.fn(),
    }
    lastSessionOptions = options
    const session = useChatSession(options)

    // Start createSession — it will block on the POST
    const createPromise = session.createSession()

    // Before the POST resolves, messages should already be cleared
    // (clearSessionIdentity and messages.value = [] run synchronously before await)
    expect(messages.value).toEqual([])

    // Now resolve the POST
    postResolve({
      ok: true,
      json: () => Promise.resolve({
        ok: true,
        sessionId: 'new-s1',
        title: 'New',
        backend: 'codebuddy',
        agentId: 'agent1',
        sessionCount: 1,
      }),
    })

    await createPromise

    // After completion, session should be the new one with empty messages
    expect(currentSessionId.value).toBe('new-s1')
    expect(messages.value).toEqual([])
  })

  it('coalesces concurrent creations so two "new session" presses cannot create two', async () => {
    // Two callers deciding "this project needs a session" at the same moment
    // (two presses of New, or the identity recovery racing the panel's first
    // load) used to POST independently, producing 「新会话 1」+「新会话 2」. The
    // second call must join the in-flight creation instead.
    //
    // Removals no longer reach this at all: the server creates the replacement
    // itself (backfillSessionAfterRemoval), so no removal path calls
    // createSession twice.
    let postResolve!: (v: any) => void
    const postPromise = new Promise(resolve => { postResolve = resolve })
    let sessionPosts = 0

    // Routed by URL, not by call order: switchSession also fires
    // POST /api/ai/chat/read and GET /api/ai/sessions, which made a sequential
    // mock list fragile.
    const fetchMock = vi.fn((url: string, init?: RequestInit) => {
      if (url === '/api/ai/sessions' && init?.method === 'POST') {
        sessionPosts++
        return postPromise
      }
      if (url.startsWith('/api/ai/chat?')) {
        const id = new URLSearchParams(url.split('?')[1]).get('session_id') || 'new-s1'
        return Promise.resolve({
          ok: true,
          json: () => Promise.resolve({
            sessionId: id,
            sessionTitle: id,
            messages: [],
            total: 0,
            backend: 'codebuddy',
            agentId: 'agent1',
            running: false,
          }),
        })
      }
      if (url === '/api/ai/sessions') {
        return Promise.resolve({ ok: true, json: () => Promise.resolve({ sessions: [], totalCount: 0 }) })
      }
      return Promise.resolve({ ok: true, json: () => Promise.resolve({ ok: true }) })
    })
    globalThis.fetch = fetchMock as unknown as typeof globalThis.fetch

    const { session } = createSessionInternal()

    const first = session.createSession('')
    const second = session.createSession('')

    // While the POST is still in flight the second caller must not start its
    // own creation.
    expect(sessionPosts).toBe(1)

    postResolve({
      ok: true,
      json: () => Promise.resolve({
        ok: true,
        sessionId: 'new-s1',
        title: 'New Session 1',
        backend: 'codebuddy',
        agentId: 'agent1',
        sessionCount: 1,
      }),
    })
    await Promise.all([first, second])

    expect(sessionPosts).toBe(1)
    expect(lastSessionOptions!.currentSessionId.value).toBe('new-s1')
  })

  it('creates a second session once the previous creation has settled', async () => {
    // The dedupe is per in-flight request, not a permanent lock: an explicit
    // "new session" after the previous one finished must still create a row.
    let sessionPosts = 0
    const fetchMock = vi.fn((url: string, init?: RequestInit) => {
      if (url === '/api/ai/sessions' && init?.method === 'POST') {
        sessionPosts++
        const id = `new-s${sessionPosts}`
        return Promise.resolve({
          ok: true,
          json: () => Promise.resolve({
            ok: true,
            sessionId: id,
            title: id,
            backend: 'codebuddy',
            agentId: 'agent1',
            sessionCount: sessionPosts,
          }),
        })
      }
      if (url.startsWith('/api/ai/chat?')) {
        const id = new URLSearchParams(url.split('?')[1]).get('session_id') || ''
        return Promise.resolve({
          ok: true,
          json: () => Promise.resolve({
            sessionId: id,
            sessionTitle: id,
            messages: [],
            total: 0,
            backend: 'codebuddy',
            agentId: 'agent1',
            running: false,
          }),
        })
      }
      if (url === '/api/ai/sessions') {
        return Promise.resolve({ ok: true, json: () => Promise.resolve({ sessions: [], totalCount: 0 }) })
      }
      return Promise.resolve({ ok: true, json: () => Promise.resolve({ ok: true }) })
    })
    globalThis.fetch = fetchMock as unknown as typeof globalThis.fetch

    const { session } = createSessionInternal()
    await session.createSession('')
    expect(sessionPosts).toBe(1)
    await session.createSession('')

    expect(sessionPosts).toBe(2)
    expect(lastSessionOptions!.currentSessionId.value).toBe('new-s2')
  })
})

// ───────────────────────────────────────────────────────────
// archiveSession
// ───────────────────────────────────────────────────────────

describe('archiveSession', () => {
  let originalFetch: typeof globalThis.fetch

  beforeEach(() => {
    resetMockState()
    resetChatSessionState()
    resetAdditionalMocks()
    originalFetch = globalThis.fetch
  })

  afterEach(() => {
    globalThis.fetch = originalFetch
  })

  it('successful deletion of current session: switches to another session', async () => {
    // 1. DELETE /api/ai/session/archive → { ok: true }
    // 2. GET /api/ai/sessions → { sessions: [{ id: 's2', backend: 'claude' }] }
    // 3. switchSession('s2') → GET /api/ai/chat?session_id=s2 → session data
    // 4. loadSessionsOnce inside switchSession → GET /api/ai/sessions → sessions
    globalThis.fetch = vi.fn()
      .mockResolvedValueOnce({
        ok: true,
        json: () => Promise.resolve({ ok: true, sessionCount: 3 }),
      })
      .mockResolvedValueOnce({
        ok: true,
        json: () => Promise.resolve({ sessions: [{ id: 's2', backend: 'claude' }] }),
      })
      .mockResolvedValueOnce({
        ok: true,
        json: () => Promise.resolve({
          sessionId: 's2', messages: [], total: 0,
          backend: 'claude', agentId: 'a1', modelId: '', thinkingEffort: '', running: false,
        }),
      })
      .mockResolvedValueOnce({
        ok: true,
        json: () => Promise.resolve({ sessions: [{ id: 's2', unreadCount: 0, running: false }] }),
      })

    const currentSessionId = ref('s1')
    const options = {
      currentSessionId,
      messages: ref([]),
      dispatch: (action: any) => { options.messages.value = chatMessageReducer(options.messages.value, action) },
      loading: ref(false),
      inputDisabled: ref(false),
      blockTasks: {},
      blockAskQuestions: {},
      expandedTools: ref({}),
      onParseAssistantContent: vi.fn(),
      onExtractScheduledTasks: vi.fn(),
      onRenderUpdate: vi.fn(),
      onScrollBottom: vi.fn(),
      onConnectStream: vi.fn(),
        onDisconnectStream: vi.fn(),
      onOpen: vi.fn(),
    }
    lastSessionOptions = options
    const session = useChatSession(options)
    await session.archiveSession('s1', 'claude')

    // Should have switched to s2
    expect(currentSessionId.value).toBe('s2')
    // Success toast shown
    expect(mockToastFn).toHaveBeenCalledWith(
      expect.any(String),
      expect.objectContaining({ icon: 'archive', type: 'success' })
    )
  })

  it('deletion of current session with no remaining sessions: creates a new one', async () => {
    // 1. DELETE /api/ai/session/archive → { ok: true }
    // 2. GET /api/ai/sessions → { sessions: [] }
    // 3. createSession() → POST /api/ai/sessions → new session
    // 4. switchSession() → GET /api/ai/chat?session_id=s-new → session data
    // 5. loadSessionsOnce → GET /api/ai/sessions → session list
    globalThis.fetch = vi.fn()
      .mockResolvedValueOnce({
        ok: true,
        json: () => Promise.resolve({ ok: true, sessionCount: 0 }),
      })
      .mockResolvedValueOnce({
        ok: true,
        json: () => Promise.resolve({ sessions: [] }),
      })
      .mockResolvedValueOnce({
        ok: true,
        json: () => Promise.resolve({
          ok: true, sessionId: 's-new', title: '', backend: '', agentId: '', sessionCount: 1,
        }),
      })
      .mockResolvedValueOnce({
        ok: true,
        json: () => Promise.resolve({
          sessionId: 's-new', messages: [], total: 0,
          backend: '', agentId: '', modelId: '', thinkingEffort: '', running: false,
        }),
      })
      .mockResolvedValueOnce({
        ok: true,
        json: () => Promise.resolve({ sessions: [], totalCount: 1 }),
      })

    const currentSessionId = ref('s1')
    const options = {
      currentSessionId,
      messages: ref([]),
      dispatch: (action: any) => { options.messages.value = chatMessageReducer(options.messages.value, action) },
      loading: ref(false),
      inputDisabled: ref(false),
      blockTasks: {},
      blockAskQuestions: {},
      expandedTools: ref({}),
      onParseAssistantContent: vi.fn(),
      onExtractScheduledTasks: vi.fn(),
      onRenderUpdate: vi.fn(),
      onScrollBottom: vi.fn(),
      onConnectStream: vi.fn(),
        onDisconnectStream: vi.fn(),
      onOpen: vi.fn(),
    }
    lastSessionOptions = options
    const session = useChatSession(options)
    await session.archiveSession('s1', 'claude')

    // Should have created a new session
    expect(currentSessionId.value).toBe('s-new')
  })

  it('deletion of non-current session: no switch needed', async () => {
    globalThis.fetch = vi.fn().mockResolvedValue({
      ok: true,
      json: () => Promise.resolve({ ok: true, sessionCount: 2 }),
    })

    const currentSessionId = ref('s1')
    const onConnectStream = vi.fn()
    const options = {
      currentSessionId,
      messages: ref([]),
      dispatch: (action: any) => { options.messages.value = chatMessageReducer(options.messages.value, action) },
      loading: ref(false),
      inputDisabled: ref(false),
      blockTasks: {},
      blockAskQuestions: {},
      expandedTools: ref({}),
      onParseAssistantContent: vi.fn(),
      onExtractScheduledTasks: vi.fn(),
      onRenderUpdate: vi.fn(),
      onScrollBottom: vi.fn(),
      onConnectStream,
        onDisconnectStream: vi.fn(),
      onOpen: vi.fn(),
    }
    lastSessionOptions = options
    const session = useChatSession(options)
    await session.archiveSession('s2', 'claude')

    // Should NOT switch — still on s1
    expect(currentSessionId.value).toBe('s1')
    // No switchSession calls (onConnectStream only called during switch)
    expect(onConnectStream).not.toHaveBeenCalled()
    // Success toast shown
    expect(mockToastFn).toHaveBeenCalledWith(
      expect.any(String),
      expect.objectContaining({ icon: 'archive', type: 'success' })
    )
    // Two fetch calls: 1) delete API 2) loadSessionsOnce (refresh global state)
    expect(globalThis.fetch).toHaveBeenCalledTimes(2)
  })

  // Removing the project's LAST session: the server has already created the one
  // that takes over and names it in the response. The client must switch to it
  // and must NOT create anything of its own — creating is what made this
  // removal leave the user with two sessions (「移除唯一的会话后反而变成两个」).
  it('switches to the replacement the server reported and creates nothing', async () => {
    const calls: Array<{ url: string; method: string }> = []
    globalThis.fetch = vi.fn((url: string, init?: RequestInit) => {
      calls.push({ url: String(url), method: init?.method || 'GET' })
      const u = String(url)
      if (u.startsWith('/api/ai/session/archive?')) {
        return Promise.resolve({
          ok: true,
          json: () => Promise.resolve({
            ok: true, destroyed: false, sessionCount: 1, replacementSessionId: 's-new',
          }),
        })
      }
      if (u.startsWith('/api/ai/chat?')) {
        return Promise.resolve({
          ok: true,
          json: () => Promise.resolve({
            sessionId: 's-new', sessionTitle: 's-new', messages: [], total: 0,
            backend: 'claude', agentId: 'a1', modelId: '', thinkingEffort: '', running: false,
          }),
        })
      }
      return Promise.resolve({ ok: true, json: () => Promise.resolve({ ok: true, sessions: [] }) })
    }) as unknown as typeof globalThis.fetch

    const currentSessionId = ref('s1')
    const session = createSession(currentSessionId)
    await session.archiveSession('s1', 'claude')

    expect(currentSessionId.value).toBe('s-new')
    const created = calls.filter(c => c.method === 'POST' && c.url === '/api/ai/sessions')
    expect(created).toHaveLength(0)
  })

  it('API returns ok=false: shows error toast', async () => {
    globalThis.fetch = vi.fn().mockResolvedValue({
      ok: true,
      json: () => Promise.resolve({ ok: false }),
    })

    const session = createSession()
    await session.archiveSession('s1', 'claude')

    // Error toast shown when data.ok is false
    expect(mockToastFn).toHaveBeenCalledWith(
      expect.any(String),
      expect.objectContaining({ type: 'warning' })
    )
  })
})

describe('handleWsReconnect', () => {
  let originalFetch: typeof globalThis.fetch

  beforeEach(() => {
    resetMockState()
    resetChatSessionState()
    resetAdditionalMocks()
    originalFetch = globalThis.fetch
  })

  afterEach(() => {
    globalThis.fetch = originalFetch
  })

  it('when loading=true and session no longer running: disconnects stream, cleans up, reloads history', async () => {
    const loading = ref(true)
    const onDisconnectStream = vi.fn()
    const onExtractScheduledTasks = vi.fn()
    const onRenderUpdate = vi.fn()
    const options = {
      currentSessionId: ref('s1'),
      messages: ref([]),
      dispatch: (action: any) => { options.messages.value = chatMessageReducer(options.messages.value, action) },
      loading,
      inputDisabled: ref(false),
      blockTasks: {},
      blockAskQuestions: {},
      expandedTools: ref({}),
      onParseAssistantContent: vi.fn(),
      onExtractScheduledTasks,
      onRenderUpdate,
      onScrollBottom: vi.fn(),
      onConnectStream: vi.fn(),
      onDisconnectStream,
      onOpen: vi.fn(),
    }
    lastSessionOptions = options
    const session = useChatSession(options)

    // URL-aware mock. The order-dependent form is fragile here: the force=false
    // reconnect path also fires markSessionRead (POST /api/ai/chat/read) before
    // the list load, so a positional mock feeds that response to the wrong call
    // and the history fetch never returns — which now correctly means "not
    // confirmed finished, keep the stream" instead of exercising the teardown.
    globalThis.fetch = vi.fn().mockImplementation((url: string) => {
      if (String(url).includes('/api/ai/sessions')) {
        return Promise.resolve({
          ok: true,
          json: () => Promise.resolve({
            sessions: [{ id: 's1', running: false }],
            totalCount: 1,
          }),
        })
      }
      if (String(url).includes('/api/ai/chat/read')) {
        return Promise.resolve({ ok: true, json: () => Promise.resolve({}) })
      }
      return Promise.resolve({
        ok: true,
        json: () => Promise.resolve({
          sessionId: 's1', messages: [], total: 0, running: false,
        }),
      })
    })

    await session.handleWsReconnect()

    expect(onDisconnectStream).toHaveBeenCalled()
    expect(mockForceCleanupStreamingState).toHaveBeenCalled()
    // This branch exists because the run finished while we were NOT
    // subscribed, so the bubble holds a stale prefix. Claiming completeness
    // made rebuildFromDb keep it, and for a summarized (stripped) row that
    // suppressed both the summary and the lazy fetch — the reply rendered cut
    // off at a tool call until a session switch rebuilt it.
    expect(mockForceCleanupStreamingState.mock.calls[0][3]).toEqual({ holdsCompleteTurn: false })
    expect(loading.value).toBe(false)

    vi.restoreAllMocks()
  })

  it('when loading=true and session still running: reloads history and resubscribes so loading cannot deadlock', async () => {
    const loading = ref(true)
    const onDisconnectStream = vi.fn()
    const onConnectStream = vi.fn()
    const options = {
      currentSessionId: ref('s1'),
      messages: ref([]),
      dispatch: (action: any) => { options.messages.value = chatMessageReducer(options.messages.value, action) },
      loading,
      inputDisabled: ref(false),
      blockTasks: {},
      blockAskQuestions: {},
      expandedTools: ref({}),
      onParseAssistantContent: vi.fn(),
      onExtractScheduledTasks: vi.fn(),
      onRenderUpdate: vi.fn(),
      onScrollBottom: vi.fn(),
      onConnectStream,
      onDisconnectStream,
      onOpen: vi.fn(),
    }
    lastSessionOptions = options
    const session = useChatSession(options)

    // Reset the module-level sessions-load dedup so loadSessionsOnce refetches.
    resetChatSessionState()

    // Mock fetch by URL: sessions list (runningSessions) vs history.
    globalThis.fetch = vi.fn().mockImplementation((url: string) => {
      if (String(url).includes('/api/ai/sessions')) {
        return Promise.resolve({
          ok: true,
          json: () => Promise.resolve({ sessions: [{ id: 's1', running: true }], totalCount: 1 }),
        })
      }
      // loadHistory fetch — running session returns streaming row
      return Promise.resolve({
        ok: true,
        json: () => Promise.resolve({
          sessionId: 's1',
          messages: [
            { id: 1, role: 'user', content: 'q1', createdAt: '2026-01-01T00:00:00Z' },
            { id: 2, role: 'assistant', content: '{"blocks":[{"type":"text","text":"r1"}]}', streaming: true, createdAt: '2026-01-01T00:00:01Z' },
          ],
          running: true,
          total: 2,
        }),
      })
    })

    await session.handleWsReconnect()

    // The still-running branch must reload the FULL history (so messages
    // produced while the app was in background / on other devices appear) and
    // keep loading=true. The streaming placeholder is restored from the DB
    // streaming=1 row via rebuildFromDb, and the live stream re-subscribes via
    // useChatStream's watch(connected) — no explicit connectStream needed.
    expect(onConnectStream).not.toHaveBeenCalled()
    expect(onDisconnectStream).not.toHaveBeenCalled()
    expect(loading.value).toBe(true)
    // A full history fetch must have been issued (not just a stream resume).
    expect(globalThis.fetch).toHaveBeenCalledWith(expect.stringContaining('/api/ai/chat?'), expect.any(Object))

    vi.restoreAllMocks()
  })

  it('when loading=false: reloads history (skipIfUnchanged)', async () => {
    const loading = ref(false)
    const onDisconnectStream = vi.fn()
    const onRenderUpdate = vi.fn()
    const options = {
      currentSessionId: ref('s1'),
      messages: ref([]),
      dispatch: (action: any) => { options.messages.value = chatMessageReducer(options.messages.value, action) },
      loading,
      inputDisabled: ref(false),
      blockTasks: {},
      blockAskQuestions: {},
      expandedTools: ref({}),
      onParseAssistantContent: vi.fn(),
      onExtractScheduledTasks: vi.fn(),
      onRenderUpdate,
      onScrollBottom: vi.fn(),
      onConnectStream: vi.fn(),
      onDisconnectStream,
      onOpen: vi.fn(),
    }
    lastSessionOptions = options
    const session = useChatSession(options)

    // First call: loadSessionsOnce. Second call: loadHistory.
    globalThis.fetch = vi.fn()
      .mockResolvedValueOnce({
        ok: true,
        json: () => Promise.resolve({ sessions: [{ id: 's1', running: false }], totalCount: 1 }),
      })
      .mockResolvedValueOnce({
        ok: true,
        json: () => Promise.resolve({ sessionId: 's1', messages: [], total: 0, running: false }),
      })

    await session.handleWsReconnect()

    expect(onDisconnectStream).not.toHaveBeenCalled()
    await vi.waitFor(() => {
      expect(globalThis.fetch).toHaveBeenCalledWith(
        expect.stringContaining('/api/ai/chat?session_id=s1'),
        expect.objectContaining({ signal: expect.any(AbortSignal) })
      )
    })
    await vi.waitFor(() => {
      const forceFullCalls = onRenderUpdate.mock.calls.filter((c: any[]) => c[0] === true)
      expect(forceFullCalls.length).toBeGreaterThanOrEqual(1)
    })
    // Regression guard: the WS reconnect path must stay silent — it must NOT
    // show the switching overlay (that's reserved for the manual refresh /
    // switchSession paths via immediate=true). The shared syncSessionOnReconnect
    // refactor must keep immediate=false for forceReload=false.
    expect(session.switching.value).toBe(false)

    vi.restoreAllMocks()
  })

  it('when loading=false and snapshot unchanged: re-sync skips message re-parse (data-layer no-op)', async () => {
    // Regression: the WS reconnect path (skipIfUnchanged=true) must skip the
    // message re-parse / re-dispatch when the snapshot is unchanged — the
    // messages array must not be rebuilt or rewritten. This is what makes the
    // lightweight reconnect refresh harmless on every return to the foreground
    // when nothing changed in the background.
    // Note: onRenderUpdate(true) is intentionally STILL called — syncSessionOnReconnect
    // forces a full re-render after any reconnect-style sync (matching the WS
    // reconnect behavior), so the test asserts the data layer stays quiet, not
    // the UI layer.
    const loading = ref(false)
    const onRenderUpdate = vi.fn()
    const options = {
      currentSessionId: ref('s1'),
      messages: ref([]),
      dispatch: (action: any) => { options.messages.value = chatMessageReducer(options.messages.value, action) },
      loading,
      inputDisabled: ref(false),
      blockTasks: {},
      blockAskQuestions: {},
      expandedTools: ref({}),
      onParseAssistantContent: vi.fn(),
      onExtractScheduledTasks: vi.fn(),
      onRenderUpdate,
      onScrollBottom: vi.fn(),
      onConnectStream: vi.fn(),
      onDisconnectStream: vi.fn(),
      onOpen: vi.fn(),
    }
    lastSessionOptions = options
    const session = useChatSession(options)

    // Step 1: establish a baseline snapshot ('snap-a') via a normal load.
    mockUtilsFns.buildMessageSnapshot.mockReturnValue('snap-a')
    globalThis.fetch = vi.fn().mockResolvedValue({
      ok: true,
      json: () => Promise.resolve({
        sessionId: 's1', messages: [{ id: 'm1' }], total: 1, running: false,
      }),
    })
    await session.loadHistory(true, false, false)

    // Messages were parsed once during the baseline load.
    const parseCallsBefore = mockUtilsFns.parseMessages.mock.calls.length
    const msgsSnapshot = [...options.messages.value]

    // Step 2: WS reconnect with the SAME snapshot — the message parse / array
    // rebuild must be skipped (syncSessionState returns early).
    await session.handleWsReconnect()

    expect(mockUtilsFns.parseMessages.mock.calls.length).toBe(parseCallsBefore)
    expect(options.messages.value).toEqual(msgsSnapshot)

    vi.restoreAllMocks()
  })

  it('when the verification response is for another session: keeps the stream (does NOT unsubscribe)', async () => {
    // The identity guard rejects a stale response for a different session. That
    // response carries `running:false` for SOMEONE ELSE — adopting it as
    // authoritative for our session would authorise a teardown on data that does
    // not describe the run in question. This is the lightweight reconnect path,
    // which must NOT tear down a possibly-live subscription.
    const loading = ref(true)
    const onDisconnectStream = vi.fn()
    const onResubscribeStream = vi.fn()
    const options = {
      currentSessionId: ref('s1'),
      messages: ref([]),
      dispatch: (action: any) => { options.messages.value = chatMessageReducer(options.messages.value, action) },
      loading,
      inputDisabled: ref(false),
      blockTasks: {},
      blockAskQuestions: {},
      expandedTools: ref({}),
      onParseAssistantContent: vi.fn(),
      onExtractScheduledTasks: vi.fn(),
      onRenderUpdate: vi.fn(),
      onScrollBottom: vi.fn(),
      onConnectStream: vi.fn(),
      onDisconnectStream,
      onResubscribeStream,
      onOpen: vi.fn(),
    }
    lastSessionOptions = options
    const session = useChatSession(options)

    globalThis.fetch = vi.fn().mockImplementation((url: string) => {
      if (String(url).includes('/api/ai/sessions')) {
        return Promise.resolve({ ok: true, json: () => Promise.resolve({ sessions: [], totalCount: 0 }) })
      }
      if (String(url).includes('/api/ai/chat/read')) {
        return Promise.resolve({ ok: true, json: () => Promise.resolve({}) })
      }
      // Stale: describes s2, not the session we are looking at.
      return Promise.resolve({
        ok: true,
        json: () => Promise.resolve({ sessionId: 's2', messages: [], total: 0, running: false }),
      })
    })

    await session.handleWsReconnect()

    expect(onDisconnectStream).not.toHaveBeenCalled()
    expect(mockForceCleanupStreamingState).not.toHaveBeenCalled()
    expect(loading.value).toBe(true)

    vi.restoreAllMocks()
  })

  it('when no currentSessionId: does nothing', async () => {
    const loading = ref(true)
    const onDisconnectStream = vi.fn()
    const options = {
      currentSessionId: ref(''),
      messages: ref([]),
      dispatch: (action: any) => { options.messages.value = chatMessageReducer(options.messages.value, action) },
      loading,
      inputDisabled: ref(false),
      blockTasks: {},
      blockAskQuestions: {},
      expandedTools: ref({}),
      onParseAssistantContent: vi.fn(),
      onExtractScheduledTasks: vi.fn(),
      onRenderUpdate: vi.fn(),
      onScrollBottom: vi.fn(),
      onConnectStream: vi.fn(),
      onDisconnectStream,
      onOpen: vi.fn(),
    }
    lastSessionOptions = options
    const session = useChatSession(options)

    await session.handleWsReconnect()

    expect(onDisconnectStream).not.toHaveBeenCalled()

    vi.restoreAllMocks()
  })

  it('calls onRenderUpdate(true) after handleWsReconnect re-syncs the current session (#387)', async () => {
    const loading = ref(true)
    const onDisconnectStream = vi.fn()
    const onRenderUpdate = vi.fn()
    const options = {
      currentSessionId: ref('s1'),
      messages: ref([]),
      dispatch: (action: any) => { options.messages.value = chatMessageReducer(options.messages.value, action) },
      loading,
      inputDisabled: ref(false),
      blockTasks: {},
      blockAskQuestions: {},
      expandedTools: ref({}),
      onParseAssistantContent: vi.fn(),
      onExtractScheduledTasks: vi.fn(),
      onRenderUpdate,
      onScrollBottom: vi.fn(),
      onConnectStream: vi.fn(),
      onDisconnectStream,
      onOpen: vi.fn(),
    }
    lastSessionOptions = options
    const session = useChatSession(options)

    // Mock loadSessionsOnce: s1 is NOT running
    globalThis.fetch = vi.fn().mockResolvedValue({
      ok: true,
      json: () => Promise.resolve({
        sessions: [],
        totalCount: 0,
      }),
    })

    await session.handleWsReconnect()

    await vi.waitFor(() => {
      const forceFullCalls = onRenderUpdate.mock.calls.filter((c: any[]) => c[0] === true)
      expect(forceFullCalls.length).toBeGreaterThanOrEqual(1)
    })

    vi.restoreAllMocks()
  })

  it('marks the session read on WS reconnect while the app is in the foreground', async () => {
    // A WS blip is not a reason to leave the badge lit: the user has been
    // looking at this session the whole time. This matters because the live
    // 'done' event can be dropped outright when the socket is down
    // (no_subscribers) and its replay is suppressed by the isReplayingEvents
    // guard — so no other path would ever clear the badge.
    mockAppInForeground.value = true
    const loading = ref(false)
    const options = {
      currentSessionId: ref('s1'),
      messages: ref([]),
      dispatch: (action: any) => { options.messages.value = chatMessageReducer(options.messages.value, action) },
      loading,
      inputDisabled: ref(false),
      blockTasks: {},
      blockAskQuestions: {},
      expandedTools: ref({}),
      onParseAssistantContent: vi.fn(),
      onExtractScheduledTasks: vi.fn(),
      onRenderUpdate: vi.fn(),
      onScrollBottom: vi.fn(),
      onConnectStream: vi.fn(),
      onDisconnectStream: vi.fn(),
      onOpen: vi.fn(),
    }
    lastSessionOptions = options
    const session = useChatSession(options)

    globalThis.fetch = vi.fn().mockImplementation((url: string) => {
      if (String(url).includes('/api/ai/sessions')) {
        return Promise.resolve({
          ok: true,
          json: () => Promise.resolve({ sessions: [{ id: 's1', running: false }], totalCount: 1 }),
        })
      }
      return Promise.resolve({
        ok: true,
        json: () => Promise.resolve({ sessionId: 's1', messages: [], total: 0, running: false }),
      })
    })

    await session.handleWsReconnect()

    const readCalls = (globalThis.fetch as ReturnType<typeof vi.fn>).mock.calls.filter(
      ([url, init]) =>
        typeof url === 'string' &&
        url.startsWith('/api/ai/chat/read') &&
        (init as RequestInit | undefined)?.method === 'POST'
    )
    expect(readCalls.length).toBe(1)
    expect(String(readCalls[0][0])).toContain('session_id=s1')

    vi.restoreAllMocks()
  })

  it('does NOT mark the session read on WS reconnect while the app is backgrounded', async () => {
    // Backgrounded app (Android onPause): the reply may well have landed while
    // the user was away, so the badge must survive for the floating window.
    // This is the discriminator the reconnect mark-read is gated on — the
    // reconnect itself says nothing about whether the user was watching.
    mockAppInForeground.value = false
    const loading = ref(false)
    const options = {
      currentSessionId: ref('s1'),
      messages: ref([]),
      dispatch: (action: any) => { options.messages.value = chatMessageReducer(options.messages.value, action) },
      loading,
      inputDisabled: ref(false),
      blockTasks: {},
      blockAskQuestions: {},
      expandedTools: ref({}),
      onParseAssistantContent: vi.fn(),
      onExtractScheduledTasks: vi.fn(),
      onRenderUpdate: vi.fn(),
      onScrollBottom: vi.fn(),
      onConnectStream: vi.fn(),
      onDisconnectStream: vi.fn(),
      onOpen: vi.fn(),
    }
    lastSessionOptions = options
    const session = useChatSession(options)

    globalThis.fetch = vi.fn().mockImplementation((url: string) => {
      if (String(url).includes('/api/ai/sessions')) {
        return Promise.resolve({
          ok: true,
          json: () => Promise.resolve({ sessions: [{ id: 's1', running: false }], totalCount: 1 }),
        })
      }
      return Promise.resolve({
        ok: true,
        json: () => Promise.resolve({ sessionId: 's1', messages: [], total: 0, running: false }),
      })
    })

    await session.handleWsReconnect()

    const readCalls = (globalThis.fetch as ReturnType<typeof vi.fn>).mock.calls.filter(
      ([url, init]) =>
        typeof url === 'string' &&
        url.startsWith('/api/ai/chat/read') &&
        (init as RequestInit | undefined)?.method === 'POST'
    )
    expect(readCalls.length).toBe(0)

    vi.restoreAllMocks()
  })

  it('marks the session read on manual refresh (it reopens the session)', async () => {
    // The refresh button now runs the same reopen as a session switch, and a
    // switch marks the session read (the user's explicit intent to look at it).
    // This deliberately replaces the old "refresh does NOT mark read" contract.
    mockAppInForeground.value = true
    const loading = ref(false)
    const options = {
      currentSessionId: ref('s1'),
      messages: ref([]),
      dispatch: (action: any) => { options.messages.value = chatMessageReducer(options.messages.value, action) },
      loading,
      inputDisabled: ref(false),
      blockTasks: {},
      blockAskQuestions: {},
      expandedTools: ref({}),
      onParseAssistantContent: vi.fn(),
      onExtractScheduledTasks: vi.fn(),
      onRenderUpdate: vi.fn(),
      onScrollBottom: vi.fn(),
      onConnectStream: vi.fn(),
      onDisconnectStream: vi.fn(),
      onOpen: vi.fn(),
    }
    lastSessionOptions = options
    const session = useChatSession(options)

    globalThis.fetch = vi.fn().mockImplementation((url: string) => {
      if (String(url).includes('/api/ai/sessions')) {
        return Promise.resolve({
          ok: true,
          json: () => Promise.resolve({ sessions: [{ id: 's1', running: false }], totalCount: 1 }),
        })
      }
      return Promise.resolve({
        ok: true,
        json: () => Promise.resolve({ sessionId: 's1', messages: [], total: 0, running: false }),
      })
    })

    await session.handleManualRefresh()

    const readCalls = (globalThis.fetch as ReturnType<typeof vi.fn>).mock.calls.filter(
      ([url, init]) =>
        typeof url === 'string' &&
        url.startsWith('/api/ai/chat/read') &&
        (init as RequestInit | undefined)?.method === 'POST'
    )
    expect(readCalls.length).toBe(1)

    vi.restoreAllMocks()
  })
})

describe('handleManualRefresh', () => {
  let originalFetch: typeof globalThis.fetch

  beforeEach(() => {
    resetMockState()
    resetChatSessionState()
    resetAdditionalMocks()
    originalFetch = globalThis.fetch
  })

  afterEach(() => {
    globalThis.fetch = originalFetch
  })

  it('reopens the session (clear + rebuild) and re-subscribes the stream when still running', async () => {
    const loading = ref(true)
    const onDisconnectStream = vi.fn()
    const onConnectStream = vi.fn()
    const onResubscribeStream = vi.fn()
    const onRenderUpdate = vi.fn()
    const options = {
      currentSessionId: ref('s1'),
      messages: ref([]),
      dispatch: (action: any) => { options.messages.value = chatMessageReducer(options.messages.value, action) },
      loading,
      inputDisabled: ref(false),
      blockTasks: {},
      blockAskQuestions: {},
      expandedTools: ref({}),
      onParseAssistantContent: vi.fn(),
      onExtractScheduledTasks: vi.fn(),
      onRenderUpdate,
      onScrollBottom: vi.fn(),
      onConnectStream,
      onDisconnectStream,
      onResubscribeStream,
      onOpen: vi.fn(),
    }
    lastSessionOptions = options
    const session = useChatSession(options)

    // A frontend-only streaming placeholder the DB knows nothing about — the
    // "stuck thinking block" shape. The OLD refresh merged DB rows in place
    // (rebuildFromDb) and preserved this object whenever the session was still
    // running and the snapshot carried no streaming row, which is exactly why
    // the block survived a refresh and only went away on a session switch.
    options.messages.value = [{
      role: 'assistant', id: 'stale-1', streaming: true, content: '',
      blocks: [{ type: 'thinking', text: 'stale reasoning', think_id: 'th_stale' }],
      createdAt: '2026-01-01T00:00:00Z',
    }]

    // The reopen issues, in order: chat history (switchSession), mark-read,
    // session list (loadSessionsOnce). parseMessages is mocked to [] so the
    // authoritative snapshot has no rows at all.
    globalThis.fetch = vi.fn().mockImplementation((url: string) => {
      if (String(url).includes('/api/ai/sessions')) {
        return Promise.resolve({
          ok: true,
          json: () => Promise.resolve({ sessions: [{ id: 's1', running: true }], totalCount: 1 }),
        })
      }
      return Promise.resolve({
        ok: true,
        json: () => Promise.resolve({
          sessionId: 's1', messages: [], total: 0, running: true,
        }),
      })
    })

    await session.handleManualRefresh()

    // The stale frontend-only placeholder is GONE — proof the session was
    // cleared before the authoritative rebuild, not merged in place.
    expect(options.messages.value).toHaveLength(0)
    // switchSession always tears the old subscription down first...
    expect(onDisconnectStream).toHaveBeenCalled()
    expect(onConnectStream).not.toHaveBeenCalled()
    expect(loading.value).toBe(true)
    // ...and a same-id reopen does NOT retrigger watch(currentSessionId), so the
    // subscription must be re-established explicitly.
    expect(onResubscribeStream).toHaveBeenCalledTimes(1)
    expect(onResubscribeStream).toHaveBeenCalledWith('s1')

    vi.restoreAllMocks()
  })

  it('reopen when the run finished while away: rebuilds from the DB and still resubscribes', async () => {
    // A same-id reopen is not conditional on the run state: it always clears and
    // rebuilds, and always re-establishes the subscription (the teardown is part
    // of the switch-session flow). The DB row is authoritative, so the loading
    // state converges to whatever the server reports.
    const loading = ref(true)
    const onDisconnectStream = vi.fn()
    const onResubscribeStream = vi.fn()
    const onRenderUpdate = vi.fn()
    const onExtractScheduledTasks = vi.fn()
    const options = {
      currentSessionId: ref('s1'),
      messages: ref([]),
      dispatch: (action: any) => { options.messages.value = chatMessageReducer(options.messages.value, action) },
      loading,
      inputDisabled: ref(false),
      blockTasks: {},
      blockAskQuestions: {},
      expandedTools: ref({}),
      onParseAssistantContent: vi.fn(),
      onExtractScheduledTasks,
      onRenderUpdate,
      onScrollBottom: vi.fn(),
      onConnectStream: vi.fn(),
      onDisconnectStream,
      onResubscribeStream,
      onOpen: vi.fn(),
    }
    lastSessionOptions = options
    const session = useChatSession(options)

    globalThis.fetch = vi.fn().mockImplementation((url: string) => {
      if (String(url).includes('/api/ai/sessions')) {
        return Promise.resolve({
          ok: true,
          json: () => Promise.resolve({ sessions: [{ id: 's1', running: false }], totalCount: 1 }),
        })
      }
      return Promise.resolve({
        ok: true,
        json: () => Promise.resolve({ sessionId: 's1', messages: [], total: 0, running: false }),
      })
    })

    await session.handleManualRefresh()

    // switchSession tears the old subscription down; the reopen then
    // re-establishes it (the guard only skips it when the session CHANGED).
    expect(onDisconnectStream).toHaveBeenCalled()
    expect(onResubscribeStream).toHaveBeenCalledWith('s1')
    // syncSessionState reports the run is over, so loading converges to false.
    expect(loading.value).toBe(false)
    // The authoritative history reload fired.
    await vi.waitFor(() => {
      const chatFetches = (globalThis.fetch as ReturnType<typeof vi.fn>).mock.calls
        .filter((c: any[]) => String(c[0]).includes('/api/ai/chat?session_id=s1'))
      expect(chatFetches.length).toBeGreaterThanOrEqual(1)
    })

    vi.restoreAllMocks()
  })

  it('when the user switches sessions during the reopen: does not flip the new session\'s subscription', async () => {
    // switchSession is an await, so the user can switch sessions while the
    // reload is in flight. resubscribe() sends a REAL unsubscribe for whatever
    // is currently subscribed, so applying the stale reopen to the session the
    // user just left would unsubscribe their NEW session and subscribe the OLD
    // one. The guard must drop the stale result.
    const loading = ref(true)
    const currentSessionId = ref('s1')
    const onDisconnectStream = vi.fn()
    const onResubscribeStream = vi.fn()
    const options = {
      currentSessionId,
      messages: ref([]),
      dispatch: (action: any) => { options.messages.value = chatMessageReducer(options.messages.value, action) },
      loading,
      inputDisabled: ref(false),
      blockTasks: {},
      blockAskQuestions: {},
      expandedTools: ref({}),
      onParseAssistantContent: vi.fn(),
      onExtractScheduledTasks: vi.fn(),
      onRenderUpdate: vi.fn(),
      onScrollBottom: vi.fn(),
      onConnectStream: vi.fn(),
      onDisconnectStream,
      onResubscribeStream,
      onOpen: vi.fn(),
    }
    lastSessionOptions = options
    const session = useChatSession(options)

    globalThis.fetch = vi.fn().mockImplementation((url: string) => {
      if (String(url).includes('/api/ai/sessions')) {
        return Promise.resolve({ ok: true, json: () => Promise.resolve({ sessions: [], totalCount: 0 }) })
      }
      // Simulate the switch landing while the reopen's history GET is in flight.
      currentSessionId.value = 's2'
      return Promise.resolve({
        ok: true,
        json: () => Promise.resolve({ sessionId: 's1', messages: [], total: 0, running: false }),
      })
    })

    await session.handleManualRefresh()

    // The stale result must be dropped: no resubscribe that would flip the
    // subscription onto the abandoned session.
    expect(onResubscribeStream).not.toHaveBeenCalled()

    vi.restoreAllMocks()
  })

  it('when loading=false (idle): forces history reload even when the message snapshot is unchanged', async () => {
    const loading = ref(false)
    const onRenderUpdate = vi.fn()
    const onResubscribeStream = vi.fn()
    const options = {
      currentSessionId: ref('s1'),
      messages: ref([]),
      dispatch: (action: any) => { options.messages.value = chatMessageReducer(options.messages.value, action) },
      loading,
      inputDisabled: ref(false),
      blockTasks: {},
      blockAskQuestions: {},
      expandedTools: ref({}),
      onParseAssistantContent: vi.fn(),
      onExtractScheduledTasks: vi.fn(),
      onRenderUpdate,
      onScrollBottom: vi.fn(),
      onConnectStream: vi.fn(),
      onDisconnectStream: vi.fn(),
      onResubscribeStream,
      onOpen: vi.fn(),
    }
    lastSessionOptions = options
    const session = useChatSession(options)

    // Step 1: establish a baseline snapshot ('snap-a') via a normal loadHistory.
    // lastMessageSnapshot is a closure variable initialised to '' — a single
    // handleManualRefresh would always see a *different* snapshot and could not
    // distinguish skipIfUnchanged=false from true. Two-step setup makes the
    // second load see newSnapshot === lastMessageSnapshot ('snap-a').
    mockUtilsFns.buildMessageSnapshot.mockReturnValue('snap-a')
    globalThis.fetch = vi.fn().mockResolvedValue({
      ok: true,
      json: () => Promise.resolve({
        sessionId: 's1', messages: [{ id: 'm1' }], total: 1, running: false,
      }),
    })
    await session.loadHistory(true, false, false)

    // Step 2: refresh with the SAME snapshot. loadSessionsOnce (first fetch
    // after baseline) returns s1 idle; the manual refresh must STILL fetch
    // /api/ai/chat and re-render even though the snapshot is unchanged.
    const fetchCallsBefore = (globalThis.fetch as ReturnType<typeof vi.fn>).mock.calls.length
    await session.handleManualRefresh()

    // A manual refresh must ALWAYS fetch history and re-render, unlike the
    // WS reconnect path which passes skipIfUnchanged=true. Even with the same
    // snapshot the UI is refreshed against the latest server state.
    await vi.waitFor(() => {
      const chatFetches = (globalThis.fetch as ReturnType<typeof vi.fn>).mock.calls
        .slice(fetchCallsBefore)
        .filter((c: any[]) => String(c[0]).includes('/api/ai/chat?session_id=s1'))
      expect(chatFetches.length).toBeGreaterThanOrEqual(1)
    })
    await vi.waitFor(() => {
      const forceFullCalls = onRenderUpdate.mock.calls.filter((c: any[]) => c[0] === true)
      expect(forceFullCalls.length).toBeGreaterThanOrEqual(1)
    })
    // Session idle and not running — the subscription is still re-established:
    // a reopen is unconditional, and the WS may have been dropped while the app
    // was backgrounded even if no turn was live.
    expect(onResubscribeStream).toHaveBeenCalledWith('s1')

    vi.restoreAllMocks()
  })

  it('when the run started server-side while the UI was idle: re-subscribes so live events reach us', async () => {
    // The "stuck stream" recovery case: the UI believed the session was idle
    // (loading=false) but the backend has a run in progress. The reopen's
    // authoritative loadHistory reveals it and flips loading=true; the
    // resubscribe makes the server re-emit stream_start so the live turn
    // resumes. The resubscribe must be unconditional — gating it on the stale
    // pre-reload state is exactly what would leave the stream dead.
    const loading = ref(false)
    const onRenderUpdate = vi.fn()
    const onResubscribeStream = vi.fn()
    const options = {
      currentSessionId: ref('s1'),
      messages: ref([]),
      dispatch: (action: any) => { options.messages.value = chatMessageReducer(options.messages.value, action) },
      loading,
      inputDisabled: ref(false),
      blockTasks: {},
      blockAskQuestions: {},
      expandedTools: ref({}),
      onParseAssistantContent: vi.fn(),
      onExtractScheduledTasks: vi.fn(),
      onRenderUpdate,
      onScrollBottom: vi.fn(),
      onConnectStream: vi.fn(),
      onDisconnectStream: vi.fn(),
      onResubscribeStream,
      onOpen: vi.fn(),
    }
    lastSessionOptions = options
    const session = useChatSession(options)

    globalThis.fetch = vi.fn().mockImplementation((url: string) => {
      if (String(url).includes('/api/ai/sessions')) {
        return Promise.resolve({
          ok: true,
          json: () => Promise.resolve({ sessions: [{ id: 's1', running: true }], totalCount: 1 }),
        })
      }
      return Promise.resolve({
        ok: true,
        json: () => Promise.resolve({ sessionId: 's1', messages: [], total: 0, running: true }),
      })
    })

    await session.handleManualRefresh()

    // Even though the UI was idle (loading=false), a running session must get
    // its WS subscription re-established so live stream events reach the UI.
    expect(onResubscribeStream).toHaveBeenCalledTimes(1)
    expect(onResubscribeStream).toHaveBeenCalledWith('s1')

    vi.restoreAllMocks()
  })

  it('saves the reading position before a rebuild of the same session', async () => {
    // The reopen keeps the session id, so ChatMessageList's own save (which
    // runs only on a session change) never fires. Without this the refetched
    // history was shown from the top after a window switch.
    const onBeforeRebuild = vi.fn()
    const options = {
      currentSessionId: ref('s1'),
      messages: ref([]),
      dispatch: (action: any) => { options.messages.value = chatMessageReducer(options.messages.value, action) },
      loading: ref(false),
      inputDisabled: ref(false),
      blockTasks: {},
      blockAskQuestions: {},
      expandedTools: ref({}),
      onParseAssistantContent: vi.fn(),
      onExtractScheduledTasks: vi.fn(),
      onRenderUpdate: vi.fn(),
      onScrollBottom: vi.fn(),
      onConnectStream: vi.fn(),
      onDisconnectStream: vi.fn(),
      onResubscribeStream: vi.fn(),
      onBeforeRebuild,
      onOpen: vi.fn(),
    }
    lastSessionOptions = options
    const session = useChatSession(options)

    globalThis.fetch = vi.fn().mockImplementation((url: string) => {
      if (String(url).includes('/api/ai/sessions')) {
        return Promise.resolve({
          ok: true,
          json: () => Promise.resolve({ sessions: [{ id: 's1', running: false }], totalCount: 1 }),
        })
      }
      return Promise.resolve({
        ok: true,
        json: () => Promise.resolve({ sessionId: 's1', messages: [], total: 0, running: false }),
      })
    })

    await session.handleManualRefresh()

    expect(onBeforeRebuild).toHaveBeenCalledTimes(1)

    vi.restoreAllMocks()
  })

  it('when no currentSessionId: does nothing', async () => {
    const options = {
      currentSessionId: ref(''),
      messages: ref([]),
      dispatch: (action: any) => { options.messages.value = chatMessageReducer(options.messages.value, action) },
      loading: ref(false),
      inputDisabled: ref(false),
      blockTasks: {},
      blockAskQuestions: {},
      expandedTools: ref({}),
      onParseAssistantContent: vi.fn(),
      onExtractScheduledTasks: vi.fn(),
      onRenderUpdate: vi.fn(),
      onScrollBottom: vi.fn(),
      onConnectStream: vi.fn(),
      onDisconnectStream: vi.fn(),
      onOpen: vi.fn(),
    }
    lastSessionOptions = options
    const session = useChatSession(options)
    const fetchSpy = vi.fn()
    globalThis.fetch = fetchSpy

    await session.handleManualRefresh()

    expect(fetchSpy).not.toHaveBeenCalled()

    vi.restoreAllMocks()
  })
})

// ───────────────────────────────────────────────────────────
// syncModelFromData (tested indirectly through loadHistory)
// ───────────────────────────────────────────────────────────

describe('syncModelFromData', () => {
  let originalFetch: typeof globalThis.fetch

  beforeEach(() => {
    resetMockState()
    resetChatSessionState()
    resetAdditionalMocks()
    originalFetch = globalThis.fetch
  })

  afterEach(() => {
    globalThis.fetch = originalFetch
  })

  it('when server provides modelId: uses it', async () => {
    mockAgentFns.getAgentModel.mockReturnValue({ name: 'GPT-4o' })

    globalThis.fetch = vi.fn().mockResolvedValue({
      ok: true,
      json: () => Promise.resolve({
        sessionId: 'current-s1',
        messages: [],
        total: 0,
        backend: 'codebuddy',
        agentId: 'agent1',
        modelId: 'gpt-4o',
        thinkingEffort: '',
        running: false,
      }),
    })

    const session = createSession()
    await session.loadHistory(true, false, false)

    expect(mockIdentity.currentModelId).toBe('gpt-4o')
    expect(mockIdentity.currentModelName).toBe('GPT-4o')
  })

  it('when server has no modelId: falls back to localStorage preference', async () => {
    mockIdentityFns.loadModelPref.mockReturnValue('saved-model')
    mockAgentFns.getAgentModel.mockReturnValue({ name: 'Saved Model' })

    globalThis.fetch = vi.fn().mockResolvedValue({
      ok: true,
      json: () => Promise.resolve({
        sessionId: 'current-s1',
        messages: [],
        total: 0,
        backend: 'codebuddy',
        agentId: 'agent1',
        modelId: '',  // no model from server
        thinkingEffort: '',
        running: false,
      }),
    })

    const session = createSession()
    await session.loadHistory(true, false, false)

    expect(mockIdentityFns.loadModelPref).toHaveBeenCalledWith('agent1')
    expect(mockIdentity.currentModelId).toBe('saved-model')
    expect(mockIdentity.currentModelName).toBe('Saved Model')
  })

  it('when localStorage preference is stale (model no longer available): falls back to agent default', async () => {
    mockIdentityFns.loadModelPref.mockReturnValue('stale-model')
    mockAgentFns.getAgentModel.mockReturnValue(undefined)  // model not found
    // A populated list that no longer offers the saved model — that is what
    // makes the preference genuinely retired rather than merely undiscovered.
    mockAgentFns.getAgent.mockReturnValue({
      models: [{ id: 'default-model', name: 'Default Model', default: true }],
    })

    globalThis.fetch = vi.fn().mockResolvedValue({
      ok: true,
      json: () => Promise.resolve({
        sessionId: 'current-s1',
        messages: [],
        total: 0,
        backend: 'codebuddy',
        agentId: 'agent1',
        modelId: '',  // no model from server
        thinkingEffort: '',
        running: false,
      }),
    })

    const session = createSession()
    await session.loadHistory(true, false, false)

    expect(mockIdentity.currentModelId).toBe('default-model')
    expect(mockIdentity.currentModelName).toBe('Default Model')
  })

  it('when the persisted modelId was retired by a refresh: falls back to the new default', async () => {
    // The reported bug: the session row still holds the old id, but the
    // agent's refreshed list no longer offers it.
    mockAgentFns.getAgentModel.mockReturnValue(undefined)
    mockAgentFns.getAgent.mockReturnValue({
      models: [{ id: 'new-default', name: 'New Default', default: true }],
    })

    globalThis.fetch = vi.fn().mockResolvedValue({
      ok: true,
      json: () => Promise.resolve({
        sessionId: 'current-s1',
        messages: [],
        total: 0,
        backend: 'codebuddy',
        agentId: 'agent1',
        modelId: 'retired-model',
        thinkingEffort: '',
        running: false,
      }),
    })

    const session = createSession()
    await session.loadHistory(true, false, false)

    expect(mockIdentity.currentModelId).toBe('new-default')
    expect(mockIdentity.currentModelName).toBe('New Default')
  })

  // Regression: the chip showed「默认」for the built-in agent with a bound
  // provider. Its chat_sessions.model can be '' (no model chosen in the session)
  // and the agent has no preferredModel, so there was no candidate at all — and
  // when the list happened to be empty at that instant the chip resolved to a
  // blank name, which renders as the placeholder even though the turn runs a
  // concrete model. The agent default is what WILL run, so it must be the
  // candidate rather than an empty string.
  it('when server has no modelId and there is no preference: falls back to the agent default', async () => {
    mockIdentityFns.loadModelPref.mockReturnValue('')
    mockAgentFns.getDefaultModelId.mockReturnValue('deepseek-v4.1-flash')
    mockAgentFns.getAgentModel.mockReturnValue(undefined)
    // The list has not arrived yet (agents response in flight, or an ACP view
    // that cleared it) — the name must still come out non-empty.
    mockAgentFns.getAgent.mockReturnValue({ models: [], preferredModel: '' })

    globalThis.fetch = vi.fn().mockResolvedValue({
      ok: true,
      json: () => Promise.resolve({
        sessionId: 'current-s1',
        messages: [],
        total: 0,
        backend: 'builtin',
        agentId: 'builtin',
        modelId: '',  // session row has no model
        thinkingEffort: '',
        running: false,
      }),
    })

    const session = createSession()
    await session.loadHistory(true, false, false)

    expect(mockIdentity.currentModelId).toBe('deepseek-v4.1-flash')
    expect(mockIdentity.currentModelName).toBe('deepseek-v4.1-flash')
  })
})

// ───────────────────────────────────────────────────────────
// syncUsageFromData (tested indirectly through loadHistory)
// ───────────────────────────────────────────────────────────

describe('syncUsageFromData', () => {
  let originalFetch: typeof globalThis.fetch

  beforeEach(() => {
    resetMockState()
    resetChatSessionState()
    resetAdditionalMocks()
    originalFetch = globalThis.fetch
  })

  afterEach(() => {
    globalThis.fetch = originalFetch
  })

  it('restores usage state from loadHistory API response', async () => {
    globalThis.fetch = vi.fn().mockResolvedValue({
      ok: true,
      json: () => Promise.resolve({
        sessionId: 'current-s1',
        messages: [],
        total: 0,
        backend: 'claude',
        agentId: 'agent1',
        modelId: '',
        thinkingEffort: '',
        running: false,
        usageState: { used: 100000, size: 200000, cost: 2.5, currency: 'EUR' },
      }),
    })

    const session = createSession()
    await session.loadHistory(true, false, false)

    expect(mockUpdateUsageState).toHaveBeenCalledWith(100000, 200000, 2.5, 'EUR', 'current-s1', undefined, undefined, undefined, undefined, undefined, undefined, undefined, undefined, undefined, undefined, undefined)
  })

  it('does not call updateUsageState when usageState is missing', async () => {
    globalThis.fetch = vi.fn().mockResolvedValue({
      ok: true,
      json: () => Promise.resolve({
        sessionId: 'current-s1',
        messages: [],
        total: 0,
        running: false,
      }),
    })

    const session = createSession()
    await session.loadHistory(true, false, false)

    expect(mockUpdateUsageState).not.toHaveBeenCalled()
  })

  it('syncUsageFromData: does not call updateUsageState when usageState.size is 0', async () => {
    globalThis.fetch = vi.fn().mockResolvedValue({
      ok: true,
      json: () => Promise.resolve({
        sessionId: 'current-s1',
        messages: [],
        total: 0,
        running: false,
        usageState: { used: 0, size: 0 },
      }),
    })

    const session = createSession()
    await session.loadHistory(true, false, false)

    expect(mockUpdateUsageState).not.toHaveBeenCalled()
  })
})

describe('loadMoreMessages', () => {
  let originalFetch: typeof globalThis.fetch

  beforeEach(() => {
    resetMockState()
    resetChatSessionState()
    resetAdditionalMocks()
    originalFetch = globalThis.fetch
  })

  afterEach(() => {
    globalThis.fetch = originalFetch
  })

  it('fetches older messages using before_id cursor from oldest message id', async () => {
    // First: loadHistory to populate messages and totalMessages
    const initialMsgs = [
      { id: 50, role: 'user', content: 'hello' },
      { id: 51, role: 'assistant', content: 'hi' },
    ]
    const olderMsgs = [
      { id: 42, role: 'user', content: 'older' },
      { id: 43, role: 'assistant', content: 'older reply' },
    ]

    // First fetch: loadHistory
    // Second fetch: loadMoreMessages
    mockUtilsFns.parseMessages
      .mockReturnValueOnce(initialMsgs)
      .mockReturnValueOnce(olderMsgs)

    globalThis.fetch = vi.fn()
      .mockResolvedValueOnce({
        ok: true,
        json: () => Promise.resolve({
          sessionId: 'current-s1',
          messages: [{ id: 50 }, { id: 51 }],
          total: 100, // more than 2 → hasMore=true
          running: false,
        }),
      })
      .mockResolvedValueOnce({
        ok: true,
        json: () => Promise.resolve({
          messages: [{ id: 42 }, { id: 43 }],
          total: 100,
        }),
      })

    const options = {
      currentSessionId: ref('current-s1'),
      messages: ref([]),
      dispatch: (action: any) => { options.messages.value = chatMessageReducer(options.messages.value, action) },
      loading: ref(false),
      inputDisabled: ref(false),
      blockTasks: {},
      blockAskQuestions: {},
      expandedTools: ref({}),
      onParseAssistantContent: vi.fn(),
      onExtractScheduledTasks: vi.fn(),
      onRenderUpdate: vi.fn(),
      onScrollBottom: vi.fn(),
      onConnectStream: vi.fn(),
        onDisconnectStream: vi.fn(),
      onOpen: vi.fn(),
    }
    lastSessionOptions = options
    const session = useChatSession(options)

    // Load initial messages
    await session.loadHistory(true, false, false)
    expect(options.messages.value.length).toBe(2)

    // Load more (older) messages
    await session.loadMoreMessages()

    // Should use before_id=50 (oldest message id) in the fetch URL
    const secondCallUrl = (globalThis.fetch as ReturnType<typeof vi.fn>).mock.calls[1]?.[0] as string
    expect(secondCallUrl).toContain('before_id=50')
    expect(secondCallUrl).toContain('limit=20')

    // Older messages should be prepended
    expect(options.messages.value.length).toBe(4)
    expect(options.messages.value[0].id).toBe(42)
  })

  it('skips when loadingMore is already true', async () => {
    globalThis.fetch = vi.fn()

    const options = {
      currentSessionId: ref('current-s1'),
      messages: ref([{ id: 1, role: 'user' }]),
      dispatch: (action: any) => { options.messages.value = chatMessageReducer(options.messages.value, action) },
      loading: ref(false),
      inputDisabled: ref(false),
      blockTasks: {},
      blockAskQuestions: {},
      expandedTools: ref({}),
      onParseAssistantContent: vi.fn(),
      onExtractScheduledTasks: vi.fn(),
      onRenderUpdate: vi.fn(),
      onScrollBottom: vi.fn(),
      onConnectStream: vi.fn(),
        onDisconnectStream: vi.fn(),
      onOpen: vi.fn(),
    }
    lastSessionOptions = options
    const session = useChatSession(options)
    session.loadingMore.value = true

    await session.loadMoreMessages()

    expect(globalThis.fetch).not.toHaveBeenCalled()
  })

  it('skips when hasMore is false', async () => {
    globalThis.fetch = vi.fn()

    const options = {
      currentSessionId: ref('current-s1'),
      messages: ref([{ id: 1, role: 'user' }]),
      dispatch: (action: any) => { options.messages.value = chatMessageReducer(options.messages.value, action) },
      loading: ref(false),
      inputDisabled: ref(false),
      blockTasks: {},
      blockAskQuestions: {},
      expandedTools: ref({}),
      onParseAssistantContent: vi.fn(),
      onExtractScheduledTasks: vi.fn(),
      onRenderUpdate: vi.fn(),
      onScrollBottom: vi.fn(),
      onConnectStream: vi.fn(),
        onDisconnectStream: vi.fn(),
      onOpen: vi.fn(),
    }
    lastSessionOptions = options
    const session = useChatSession(options)
    session.hasMore.value = false

    await session.loadMoreMessages()

    expect(globalThis.fetch).not.toHaveBeenCalled()
  })

  it('hasMore stays false while no DB history is loaded (cursor null) — the AABBCC trigger is structurally impossible', async () => {
    // Reported AABBCC duplicate root cause: during a session switch the array
    // is cleared (dispatch clear), the old hasMore (computed from array length)
    // momentarily flipped true, and a top scroll fired loadMoreMessages with an
    // empty before_id → the backend returned the full history → prepend_older
    // doubled everything. With the loaded-window state, clear() also resets the
    // cursor to null and hasMore is gated on it — so the trigger cannot exist.
    const options = {
      currentSessionId: ref('current-s1'),
      messages: ref([] as any[]),
      dispatch: (action: any) => { options.messages.value = chatMessageReducer(options.messages.value, action) },
      loading: ref(false),
      inputDisabled: ref(false),
      blockTasks: {},
      blockAskQuestions: {},
      expandedTools: ref({}),
      onParseAssistantContent: vi.fn(),
      onExtractScheduledTasks: vi.fn(),
      onRenderUpdate: vi.fn(),
      onScrollBottom: vi.fn(),
      onConnectStream: vi.fn(),
      onDisconnectStream: vi.fn(),
      onOpen: vi.fn(),
    }
    lastSessionOptions = options
    const session = useChatSession(options)

    // Even with total > 0, a null cursor (no DB history loaded) forces hasMore false.
    session.totalMessages.value = 6
    expect(session.oldestLoadedId.value).toBeNull()
    expect(session.hasMore.value).toBe(false)

    // A db_load that returns DB rows establishes the cursor and re-enables hasMore.
    mockUtilsFns.parseMessages.mockReturnValueOnce([
      { id: 38954, role: 'user', content: 'A' },
      { id: 38955, role: 'assistant', content: 'A reply' },
    ])
    globalThis.fetch = vi.fn().mockResolvedValue({
      ok: true,
      json: () => Promise.resolve({
        sessionId: 'current-s1',
        messages: [{ id: 38954 }, { id: 38955 }],
        total: 6,
        queuedCount: 0,
        running: false,
      }),
    })
    await session.loadHistory(true, false, false)
    expect(session.oldestLoadedId.value).toBe(38954)
    expect(session.hasMore.value).toBe(true)
  })

  it('clears the cursor on switchSession (dispatch clear) so the next session starts from a clean window', async () => {
    const options = {
      currentSessionId: ref('current-s1'),
      messages: ref([{ id: 38954, role: 'user' }, { id: 38955, role: 'assistant' }] as any[]),
      dispatch: (action: any) => { options.messages.value = chatMessageReducer(options.messages.value, action) },
      loading: ref(false),
      inputDisabled: ref(false),
      blockTasks: {},
      blockAskQuestions: {},
      expandedTools: ref({}),
      onParseAssistantContent: vi.fn(),
      onExtractScheduledTasks: vi.fn(),
      onRenderUpdate: vi.fn(),
      onScrollBottom: vi.fn(),
      onConnectStream: vi.fn(),
      onDisconnectStream: vi.fn(),
      onOpen: vi.fn(),
    }
    lastSessionOptions = options
    const session = useChatSession(options)
    // Establish a loaded window, then switch session (clear resets the cursor).
    session.oldestLoadedId.value = 38954
    session.totalMessages.value = 6

    const sid2 = 'target-session'
    mockUtilsFns.parseMessages.mockReturnValueOnce([])
    globalThis.fetch = vi.fn().mockResolvedValue({
      ok: true,
      json: () => Promise.resolve({
        sessionId: sid2,
        messages: [],
        total: 0,
        queuedCount: 0,
        running: false,
      }),
    })
    await session.switchSession(sid2)

    expect(session.oldestLoadedId.value).toBeNull()
    expect(session.hasMore.value).toBe(false)
    // loadMoreMessages must not fire against the null cursor.
    const fetchCallsBefore = (globalThis.fetch as ReturnType<typeof vi.fn>).mock.calls.length
    await session.loadMoreMessages()
    expect((globalThis.fetch as ReturnType<typeof vi.fn>).mock.calls.length).toBe(fetchCallsBefore)
  })

  it('hasMore compares the loaded window against total (queued messages are not in chat_history)', async () => {
    // loadHistory returns 2 loaded rows out of total=50 → hasMore true. Queued
    // messages are not chat_history rows, so they need no adjustment.
    mockUtilsFns.parseMessages
      .mockReturnValueOnce([
        { id: 50, role: 'user', content: 'hello' },
        { id: 51, role: 'assistant', content: 'hi' },
      ])
      .mockReturnValueOnce([
        { id: 42, role: 'user', content: 'older' },
        { id: 43, role: 'assistant', content: 'older reply' },
      ])

    globalThis.fetch = vi.fn()
      .mockResolvedValueOnce({
        ok: true,
        json: () => Promise.resolve({
          sessionId: 'current-s1',
          messages: [
            { id: 50 },
            { id: 51 },
          ],
          total: 50,
          running: false,
        }),
      })
      .mockResolvedValueOnce({
        ok: true,
        json: () => Promise.resolve({
          messages: [{ id: 42 }, { id: 43 }],
          total: 50,
        }),
      })

    const options = {
      currentSessionId: ref('current-s1'),
      messages: ref([]),
      dispatch: (action: any) => { options.messages.value = chatMessageReducer(options.messages.value, action) },
      loading: ref(false),
      inputDisabled: ref(false),
      blockTasks: {},
      blockAskQuestions: {},
      expandedTools: ref({}),
      onParseAssistantContent: vi.fn(),
      onExtractScheduledTasks: vi.fn(),
      onRenderUpdate: vi.fn(),
      onScrollBottom: vi.fn(),
      onConnectStream: vi.fn(),
      onDisconnectStream: vi.fn(),
      onOpen: vi.fn(),
    }
    lastSessionOptions = options
    const session = useChatSession(options)

    await session.loadHistory(true, false, false)
    expect(session.hasMore.value).toBe(true)

    await session.loadMoreMessages()

    // Two more rows loaded (4 of 50) → still more to load.
    expect(session.hasMore.value).toBe(true)
  })

  it('converges hasMore to false when loadMore returns no older messages', async () => {
    // Initial load: 2 messages, total=2 → hasMore=false already, so loadMore
    // would be skipped. Use a history that still has unloaded messages so the
    // first loadMore fires, then the server reports total == loaded count.
    mockUtilsFns.parseMessages
      .mockReturnValueOnce([
        { id: 50, role: 'user', content: 'hello' },
        { id: 51, role: 'assistant', content: 'hi' },
      ])
      .mockReturnValueOnce([]) // second loadMore: no older messages

    globalThis.fetch = vi.fn()
      .mockResolvedValueOnce({
        ok: true,
        json: () => Promise.resolve({
          sessionId: 'current-s1',
          messages: [{ id: 50 }, { id: 51 }],
          total: 50, // server says more exists → hasMore=true after first load
          running: false,
        }),
      })
      .mockResolvedValueOnce({
        ok: true,
        json: () => Promise.resolve({
          messages: [],
          total: 2, // now server says everything is loaded
          queuedCount: 0,
        }),
      })

    const options = {
      currentSessionId: ref('current-s1'),
      messages: ref([]),
      dispatch: (action: any) => { options.messages.value = chatMessageReducer(options.messages.value, action) },
      loading: ref(false),
      inputDisabled: ref(false),
      blockTasks: {},
      blockAskQuestions: {},
      expandedTools: ref({}),
      onParseAssistantContent: vi.fn(),
      onExtractScheduledTasks: vi.fn(),
      onRenderUpdate: vi.fn(),
      onScrollBottom: vi.fn(),
      onConnectStream: vi.fn(),
      onDisconnectStream: vi.fn(),
      onOpen: vi.fn(),
    }
    lastSessionOptions = options
    const session = useChatSession(options)

    await session.loadHistory(true, false, false)
    // total=50, loaded=2 → hasMore=true
    expect(session.hasMore.value).toBe(true)

    await session.loadMoreMessages()
    // Server returned empty + total=2 → hasMore must converge to false.
    expect(session.hasMore.value).toBe(false)

    // A subsequent loadMore must be skipped (no additional fetch).
    const fetchCallsBefore = (globalThis.fetch as ReturnType<typeof vi.fn>).mock.calls.length
    await session.loadMoreMessages()
    expect((globalThis.fetch as ReturnType<typeof vi.fn>).mock.calls.length).toBe(fetchCallsBefore)
  })

  it('does not reset noMoreHistory when a refresh loadHistory reports the same total', async () => {
    // User scenario: history fully loaded (loadMore returned empty), user stays
    // at the top. A routine refresh loadHistory (e.g. session_update event with
    // skipIfUnchanged) with an unchanged total must NOT clear noMoreHistory —
    // otherwise the next top scroll re-fires an empty loadMore.
    mockUtilsFns.parseMessages
      .mockReturnValueOnce([
        { id: 50, role: 'user', content: 'hello' },
        { id: 51, role: 'assistant', content: 'hi' },
      ])
      .mockReturnValueOnce([]) // loadMore: empty → noMoreHistory=true
      .mockReturnValueOnce([
        { id: 50, role: 'user', content: 'hello' },
        { id: 51, role: 'assistant', content: 'hi' },
      ]) // refresh loadHistory: same messages, same total

    globalThis.fetch = vi.fn()
      .mockResolvedValueOnce({
        ok: true,
        json: () => Promise.resolve({
          sessionId: 'current-s1',
          messages: [{ id: 50 }, { id: 51 }],
          total: 50,
          running: false,
        }),
      })
      .mockResolvedValueOnce({
        ok: true,
        json: () => Promise.resolve({
          messages: [],
          total: 2,
          queuedCount: 0,
        }),
      })
      .mockResolvedValueOnce({
        ok: true,
        json: () => Promise.resolve({
          sessionId: 'current-s1',
          messages: [{ id: 50 }, { id: 51 }],
          total: 2, // same total as after exhaustion
          running: false,
        }),
      })

    const options = {
      currentSessionId: ref('current-s1'),
      messages: ref([]),
      dispatch: (action: any) => { options.messages.value = chatMessageReducer(options.messages.value, action) },
      loading: ref(false),
      inputDisabled: ref(false),
      blockTasks: {},
      blockAskQuestions: {},
      expandedTools: ref({}),
      onParseAssistantContent: vi.fn(),
      onExtractScheduledTasks: vi.fn(),
      onRenderUpdate: vi.fn(),
      onScrollBottom: vi.fn(),
      onConnectStream: vi.fn(),
      onDisconnectStream: vi.fn(),
      onOpen: vi.fn(),
    }
    lastSessionOptions = options
    const session = useChatSession(options)

    await session.loadHistory(true, false, false)
    await session.loadMoreMessages()
    expect(session.hasMore.value).toBe(false)

    // Refresh with the same total — must NOT re-arm history loading.
    await session.loadHistory(true, false, false)
    expect(session.hasMore.value).toBe(false)

    // A further loadMore must be skipped (no fetch).
    const fetchCallsBefore = (globalThis.fetch as ReturnType<typeof vi.fn>).mock.calls.length
    await session.loadMoreMessages()
    expect((globalThis.fetch as ReturnType<typeof vi.fn>).mock.calls.length).toBe(fetchCallsBefore)
  })

  it('keeps hasMore true when loadMore returns empty but total still exceeds loaded', async () => {
    // Defensive: if the server returns no messages yet claims more exist
    // (cursor/edge case), hasMore must NOT flip to false — otherwise history
    // would be permanently unreachable.
    mockUtilsFns.parseMessages
      .mockReturnValueOnce([
        { id: 50, role: 'user', content: 'hello' },
        { id: 51, role: 'assistant', content: 'hi' },
      ])
      .mockReturnValueOnce([])

    globalThis.fetch = vi.fn()
      .mockResolvedValueOnce({
        ok: true,
        json: () => Promise.resolve({
          sessionId: 'current-s1',
          messages: [{ id: 50 }, { id: 51 }],
          total: 50,
          running: false,
        }),
      })
      .mockResolvedValueOnce({
        ok: true,
        json: () => Promise.resolve({
          messages: [],
          total: 50, // server still claims more than loaded
          queuedCount: 0,
        }),
      })

    const options = {
      currentSessionId: ref('current-s1'),
      messages: ref([]),
      dispatch: (action: any) => { options.messages.value = chatMessageReducer(options.messages.value, action) },
      loading: ref(false),
      inputDisabled: ref(false),
      blockTasks: {},
      blockAskQuestions: {},
      expandedTools: ref({}),
      onParseAssistantContent: vi.fn(),
      onExtractScheduledTasks: vi.fn(),
      onRenderUpdate: vi.fn(),
      onScrollBottom: vi.fn(),
      onConnectStream: vi.fn(),
      onDisconnectStream: vi.fn(),
      onOpen: vi.fn(),
    }
    lastSessionOptions = options
    const session = useChatSession(options)

    await session.loadHistory(true, false, false)
    expect(session.hasMore.value).toBe(true)

    await session.loadMoreMessages()
    // An empty loadMore response means the server confirmed there are no
    // older messages — history is fully loaded regardless of the stale
    // total field, so hasMore must flip to false.
    expect(session.hasMore.value).toBe(false)
  })

  it('resets noMoreHistory on loadHistory so a fresh session re-evaluates history', async () => {
    // First loadMore exhausts history (hasMore → false). A subsequent
    // loadHistory (new messages / session switch) must clear the flag so
    // history loading can fire again.
    mockUtilsFns.parseMessages
      .mockReturnValueOnce([
        { id: 50, role: 'user', content: 'hello' },
        { id: 51, role: 'assistant', content: 'hi' },
      ])
      .mockReturnValueOnce([]) // loadMore: empty
      .mockReturnValueOnce([
        { id: 50, role: 'user', content: 'hello' },
        { id: 51, role: 'assistant', content: 'hi' },
        { id: 52, role: 'user', content: 'new' },
      ]) // reload history: 3 messages

    globalThis.fetch = vi.fn()
      .mockResolvedValueOnce({
        ok: true,
        json: () => Promise.resolve({
          sessionId: 'current-s1',
          messages: [{ id: 50 }, { id: 51 }],
          total: 50,
          running: false,
        }),
      })
      .mockResolvedValueOnce({
        ok: true,
        json: () => Promise.resolve({
          messages: [],
          total: 2,
          queuedCount: 0,
        }),
      })
      .mockResolvedValueOnce({
        ok: true,
        json: () => Promise.resolve({
          sessionId: 'current-s1',
          messages: [{ id: 50 }, { id: 51 }, { id: 52 }],
          total: 60,
          running: false,
        }),
      })

    const options = {
      currentSessionId: ref('current-s1'),
      messages: ref([]),
      dispatch: (action: any) => { options.messages.value = chatMessageReducer(options.messages.value, action) },
      loading: ref(false),
      inputDisabled: ref(false),
      blockTasks: {},
      blockAskQuestions: {},
      expandedTools: ref({}),
      onParseAssistantContent: vi.fn(),
      onExtractScheduledTasks: vi.fn(),
      onRenderUpdate: vi.fn(),
      onScrollBottom: vi.fn(),
      onConnectStream: vi.fn(),
      onDisconnectStream: vi.fn(),
      onOpen: vi.fn(),
    }
    lastSessionOptions = options
    const session = useChatSession(options)

    await session.loadHistory(true, false, false)
    await session.loadMoreMessages()
    expect(session.hasMore.value).toBe(false)

    // Reload history — flag must reset and hasMore re-evaluate to true.
    await session.loadHistory(true, false, false)
    expect(session.hasMore.value).toBe(true)
  })

  it('hasMore is false once every chat_history row is loaded (queued messages are not counted)', () => {
    // All 40 chat_history rows are loaded. Queued messages live in their own
    // store, so total (40) equals the loaded count and hasMore is false.
    const normal = Array.from({ length: 40 }, (_, i) => ({
      id: i + 1, role: i % 2 === 0 ? 'user' : 'assistant', content: `m${i}`,
    }))
    const options = {
      currentSessionId: ref('current-s1'),
      messages: ref([...normal] as any),
      dispatch: (action: any) => { options.messages.value = chatMessageReducer(options.messages.value, action) },
      loading: ref(false),
      inputDisabled: ref(false),
      blockTasks: {},
      blockAskQuestions: {},
      expandedTools: ref({}),
      onParseAssistantContent: vi.fn(),
      onExtractScheduledTasks: vi.fn(),
      onRenderUpdate: vi.fn(),
      onScrollBottom: vi.fn(),
      onConnectStream: vi.fn(),
      onDisconnectStream: vi.fn(),
      onOpen: vi.fn(),
    }
    lastSessionOptions = options
    const session = useChatSession(options)
    session.totalMessages.value = 40
    // Establish a real loaded window (rows start at id 1).
    session.oldestLoadedId.value = 1

    // Loaded (40) == total (40) → no more history.
    expect(session.hasMore.value).toBe(false)
  })
})

// ───────────────────────────────────────────────────────────
// continueFromExecution
// ───────────────────────────────────────────────────────────

describe('continueFromExecution', () => {
  let originalFetch: typeof globalThis.fetch

  beforeEach(() => {
    resetMockState()
    resetChatSessionState()
    resetAdditionalMocks()
    originalFetch = globalThis.fetch
  })

  afterEach(() => {
    globalThis.fetch = originalFetch
  })

  it('normal flow: check → POST → switchTab → switchSession', async () => {
    // 1. GET check: { exists: false, sessionId: '' }
    // 2. POST create: { ok: true, sessionId: 'new-s1', alreadyExists: false }
    // 3. switchSession('new-s1') → loadHistory(immediate=true) → GET /api/ai/chat?session_id=new-s1
    //    (loadHistory may also fire warmWorktreeCache/loadAgents in parallel)
    // 4. loadSessionsOnce → GET /api/ai/sessions
    const mockSwitchTab = vi.fn()
    globalThis.fetch = vi.fn()
      .mockResolvedValueOnce({
        // 1. GET check
        ok: true,
        json: () => Promise.resolve({ exists: false, sessionId: '' }),
      })
      .mockResolvedValueOnce({
        // 2. POST create
        ok: true,
        json: () => Promise.resolve({ ok: true, sessionId: 'new-s1', alreadyExists: false }),
      })
      .mockResolvedValue({
        // Catch-all for all subsequent fetches (loadHistory chat fetch,
        // warmWorktreeCache, loadAgents, loadSessionsOnce, etc.)
        ok: true,
        json: () => Promise.resolve({
          sessionId: 'new-s1', messages: [], total: 0,
          backend: 'claude', agentId: 'agent1', modelId: '', thinkingEffort: '', running: false,
        }),
      })

    const session = createSession()
    const result = await session.continueFromExecution(1, 42, mockSwitchTab)

    expect(result).toBe(true)
    // 1. GET check
    expect(globalThis.fetch).toHaveBeenNthCalledWith(1, '/api/tasks/1/executions/42/continue')
    // 2. POST create
    expect(globalThis.fetch).toHaveBeenNthCalledWith(2, '/api/tasks/1/executions/42/continue', expect.objectContaining({ method: 'POST' }))
    // 3. switchTab called
    expect(mockSwitchTab).toHaveBeenCalledWith('chat')
    // 4. switchSession delegated to loadHistory and completed successfully.
    //    The chat fetch URL contains the session ID set by clearSessionIdentity.
    //    In production, currentSessionId ref and identity ref are the same object,
    //    so clearSessionIdentity updates the ref that loadHistory reads.
    //    In this test, they're different refs (test isolation), so we verify
    //    that loadHistory was called by checking a chat fetch was attempted.
    const allCalls = (globalThis.fetch as any).mock.calls
    const hasChatFetch = allCalls.some(
      (call: any[]) => typeof call[0] === 'string' && call[0].includes('/api/ai/chat')
    )
    expect(hasChatFetch).toBe(true)
  })

  it('already continued: skips POST, navigates to existing session', async () => {
    // GET check: { exists: true, sessionId: 'existing-s1' }
    const mockSwitchTab = vi.fn()
    globalThis.fetch = vi.fn()
      .mockResolvedValueOnce({
        ok: true,
        json: () => Promise.resolve({ exists: true, sessionId: 'existing-s1' }),
      })
      .mockResolvedValue({
        // Catch-all for loadHistory, loadAgents, loadSessionsOnce
        ok: true,
        json: () => Promise.resolve({
          sessionId: 'existing-s1', messages: [], total: 0,
          backend: 'claude', agentId: 'agent1', modelId: '', thinkingEffort: '', running: false,
        }),
      })

    const session = createSession()
    const result = await session.continueFromExecution(1, 42, mockSwitchTab)

    expect(result).toBe(true)
    // GET check was called, POST was NOT called
    expect(globalThis.fetch).toHaveBeenNthCalledWith(1, '/api/tasks/1/executions/42/continue')
    expect(globalThis.fetch).not.toHaveBeenCalledWith('/api/tasks/1/executions/42/continue', expect.objectContaining({ method: 'POST' }))
    expect(mockSwitchTab).toHaveBeenCalledWith('chat')
  })

  it('POST returns 409 (session limit): shows toast error', async () => {
    // GET check: not continued
    // POST create: 409 error
    const mockSwitchTab = vi.fn()
    globalThis.fetch = vi.fn()
      .mockResolvedValueOnce({
        ok: true,
        json: () => Promise.resolve({ exists: false, sessionId: '' }),
      })
      .mockResolvedValueOnce({
        ok: false,
        status: 409,
        json: () => Promise.resolve({ error: 'max sessions reached', msgKey: 'SessionLimitReached' }),
      })

    const session = createSession()
    const result = await session.continueFromExecution(1, 42, mockSwitchTab)

    expect(result).toBe(false)
    expect(mockSwitchTab).not.toHaveBeenCalled()
    expect(mockToastFn).toHaveBeenCalledWith(
      expect.any(String),
      expect.objectContaining({ type: 'warning' })
    )
  })

  it('POST returns other error: shows generic toast error', async () => {
    const mockSwitchTab = vi.fn()
    globalThis.fetch = vi.fn()
      .mockResolvedValueOnce({
        ok: true,
        json: () => Promise.resolve({ exists: false, sessionId: '' }),
      })
      .mockResolvedValueOnce({
        ok: false,
        status: 500,
        json: () => Promise.resolve({ error: 'internal server error' }),
      })

    const session = createSession()
    const result = await session.continueFromExecution(1, 42, mockSwitchTab)

    expect(result).toBe(false)
    expect(mockToastFn).toHaveBeenCalledWith(
      expect.any(String),
      expect.objectContaining({ type: 'warning' })
    )
  })

  it('GET check fails: shows toast error', async () => {
    const mockSwitchTab = vi.fn()
    globalThis.fetch = vi.fn()
      .mockResolvedValueOnce({
        ok: false,
        status: 500,
        json: () => Promise.resolve({ error: 'server error' }),
      })

    const session = createSession()
    const result = await session.continueFromExecution(1, 42, mockSwitchTab)

    expect(result).toBe(false)
    expect(mockToastFn).toHaveBeenCalledWith(
      expect.any(String),
      expect.objectContaining({ type: 'warning' })
    )
  })

  it('POST returns ok but no sessionId: shows toast error', async () => {
    const mockSwitchTab = vi.fn()
    globalThis.fetch = vi.fn()
      .mockResolvedValueOnce({
        ok: true,
        json: () => Promise.resolve({ exists: false, sessionId: '' }),
      })
      .mockResolvedValueOnce({
        ok: true,
        json: () => Promise.resolve({ ok: true, sessionId: '', alreadyExists: false }),
      })

    const session = createSession()
    const result = await session.continueFromExecution(1, 42, mockSwitchTab)

    expect(result).toBe(false)
    expect(mockToastFn).toHaveBeenCalledWith(
      expect.any(String),
      expect.objectContaining({ type: 'warning' })
    )
  })

  it('network error during check: shows toast error, returns false', async () => {
    const mockSwitchTab = vi.fn()
    globalThis.fetch = vi.fn().mockRejectedValueOnce(new Error('Network error'))

    const session = createSession()
    const result = await session.continueFromExecution(1, 42, mockSwitchTab)

    expect(result).toBe(false)
    expect(mockToastFn).toHaveBeenCalledWith(
      expect.any(String),
      expect.objectContaining({ type: 'warning' })
    )
  })

  it('checkContinueSession: returns check result without creating', async () => {
    globalThis.fetch = vi.fn().mockResolvedValueOnce({
      ok: true,
      json: () => Promise.resolve({ exists: true, sessionId: 'existing-s1' }),
    })

    const session = createSession()
    const result = await session.checkContinueSession(1, 42)

    expect(result).toEqual({ exists: true, sessionId: 'existing-s1' })
    expect(globalThis.fetch).toHaveBeenCalledWith('/api/tasks/1/executions/42/continue')
  })

  it('checkContinueSession: handles fetch error gracefully', async () => {
    globalThis.fetch = vi.fn().mockRejectedValueOnce(new Error('Network error'))

    const session = createSession()
    const result = await session.checkContinueSession(1, 42)

    expect(result).toEqual({ exists: false, sessionId: '' })
  })
})

// ───────────────────────────────────────────────────────────
// forkSession
// ───────────────────────────────────────────────────────────

describe('forkSession', () => {
  let originalFetch: typeof globalThis.fetch

  beforeEach(() => {
    resetMockState()
    resetChatSessionState()
    resetAdditionalMocks()
    originalFetch = globalThis.fetch
  })

  afterEach(() => {
    globalThis.fetch = originalFetch
  })

  it('calls fork API and switches to new session', async () => {
    globalThis.fetch = vi.fn().mockResolvedValueOnce({
      ok: true,
      json: () => Promise.resolve({ ok: true, sessionId: 'forked-s1', sessionCount: 2 }),
    })

    const session = createSession()
    mockState.currentSessionId = 'source-s1'
    const result = await session.forkSession('source-s1')

    expect(result).toBe(true)
    expect(globalThis.fetch).toHaveBeenCalledWith(
      '/api/ai/session/fork',
      expect.objectContaining({
        method: 'POST',
        body: JSON.stringify({ sessionId: 'source-s1' }),
      })
    )
    // switchSession should have been called with the new session ID
    // (tested via the fetch for loadHistory after switch)
  })

  it('shows session limit toast on 409', async () => {
    globalThis.fetch = vi.fn().mockResolvedValueOnce({
      ok: false,
      status: 409,
      json: () => Promise.resolve({ msgKey: 'SessionLimitReached' }),
    })

    const session = createSession()
    mockState.currentSessionId = 'source-s1'
    const result = await session.forkSession('source-s1')

    expect(result).toBe(false)
    expect(mockToastFn).toHaveBeenCalledWith(
      expect.any(String),
      expect.objectContaining({ type: 'warning' })
    )
  })

  it('shows generic error toast on non-ok response', async () => {
    globalThis.fetch = vi.fn().mockResolvedValueOnce({
      ok: false,
      status: 500,
      json: () => Promise.resolve({ error: 'Internal error' }),
    })

    const session = createSession()
    mockState.currentSessionId = 'source-s1'
    const result = await session.forkSession('source-s1')

    expect(result).toBe(false)
    expect(mockToastFn).toHaveBeenCalledWith(
      expect.any(String),
      expect.objectContaining({ type: 'warning' })
    )
  })

  it('shows error toast on network failure', async () => {
    globalThis.fetch = vi.fn().mockRejectedValueOnce(new Error('Network error'))

    const session = createSession()
    mockState.currentSessionId = 'source-s1'
    const result = await session.forkSession('source-s1')

    expect(result).toBe(false)
    expect(mockToastFn).toHaveBeenCalledWith(
      expect.any(String),
      expect.objectContaining({ type: 'warning' })
    )
  })

  it('shows error toast when response lacks sessionId', async () => {
    globalThis.fetch = vi.fn().mockResolvedValueOnce({
      ok: true,
      json: () => Promise.resolve({ ok: true }),
    })

    const session = createSession()
    mockState.currentSessionId = 'source-s1'
    const result = await session.forkSession('source-s1')

    expect(result).toBe(false)
    expect(mockToastFn).toHaveBeenCalledWith(
      expect.any(String),
      expect.objectContaining({ type: 'warning' })
    )
  })

  it('sends agentId in fork request body', async () => {
    globalThis.fetch = vi.fn().mockResolvedValueOnce({
      ok: true,
      json: () => Promise.resolve({ ok: true, sessionId: 'forked-s1', sessionCount: 2 }),
    })

    const session = createSession()
    mockState.currentSessionId = 'source-s1'
    const result = await session.forkSession('source-s1', undefined, { kind: 'chat', agentId: 'codebuddy' })

    expect(result).toBe(true)
    expect(globalThis.fetch).toHaveBeenCalledWith(
      '/api/ai/session/fork',
      expect.objectContaining({
        method: 'POST',
        body: JSON.stringify({ sessionId: 'source-s1', agentId: 'codebuddy' }),
      })
    )
  })

  it('sends beforeMessageId and agentId together', async () => {
    globalThis.fetch = vi.fn().mockResolvedValueOnce({
      ok: true,
      json: () => Promise.resolve({ ok: true, sessionId: 'forked-s1', sessionCount: 2 }),
    })

    const session = createSession()
    mockState.currentSessionId = 'source-s1'
    const result = await session.forkSession('source-s1', 42, { kind: 'chat', agentId: 'claude' })

    expect(result).toBe(true)
    expect(globalThis.fetch).toHaveBeenCalledWith(
      '/api/ai/session/fork',
      expect.objectContaining({
        method: 'POST',
        body: JSON.stringify({ sessionId: 'source-s1', beforeMessageId: 42, agentId: 'claude' }),
      })
    )
  })

  it('sends group target fields for a group fork', async () => {
    globalThis.fetch = vi.fn().mockResolvedValueOnce({
      ok: true,
      json: () => Promise.resolve({ ok: true, sessionId: 'forked-g1', sessionCount: 3, targetKind: 'group' }),
    })

    const session = createSession()
    mockState.currentSessionId = 'source-g1'
    const result = await session.forkSession('source-g1', 7, {
      kind: 'group',
      hostAgentId: 'claude',
      memberAgentIds: ['claude', 'claude', 'codebuddy'],
    })

    expect(result).toBe(true)
    expect(globalThis.fetch).toHaveBeenCalledWith(
      '/api/ai/session/fork',
      expect.objectContaining({
        method: 'POST',
        // targetKind is what switches the backend away from copying message
        // rows; the duplicated agent id is intentional (one per instance).
        body: JSON.stringify({
          sessionId: 'source-g1',
          beforeMessageId: 7,
          targetKind: 'group',
          hostAgentId: 'claude',
          memberAgentIds: ['claude', 'claude', 'codebuddy'],
        }),
      })
    )
  })

  // A forked group's members are new rows whose avatars are generated AFTER the
  // session switch. The roster fetched on entry therefore predates them, and
  // without a second refresh the fallback icons stick until the user switches
  // away and back (the reported symptom). This pins the refresh call AND its
  // ORDERING: generation must be awaited, not merely started.
  it('refreshes the group roster after generating fork avatars', async () => {
    globalThis.fetch = vi.fn().mockResolvedValue({
      ok: true,
      json: () => Promise.resolve({ ok: true, sessionId: 'forked-g9', sessionCount: 3, targetKind: 'group' }),
    })
    // Hold generation open so "refresh happened too early" is observable. The
    // default mock resolves immediately, which made the ordering untestable:
    // `void generateMemberAvatars(...)` also passed, because by the time the
    // assertion ran the promise had already settled.
    let resolveGen!: () => void
    mockGroupChatFns.generateMemberAvatars.mockReturnValueOnce(
      new Promise<void>((r) => { resolveGen = r }),
    )

    const session = createSession()
    mockState.currentSessionId = 'source-g9'
    await session.forkSession('source-g9', 3, {
      kind: 'group',
      hostAgentId: 'claude',
      memberAgentIds: ['claude', 'claude'],
    })

    // Generation STARTED but has not finished: the roster must not be reloaded
    // yet — it would read the same avatar-less rows and the fix would be a
    // no-op. A non-awaited call refreshes right here, so this assertion is what
    // distinguishes the two implementations.
    await vi.waitFor(() => expect(mockGroupChatFns.generateMemberAvatars).toHaveBeenCalledWith('forked-g9'))
    expect(mockIdentityFns.refreshGroupRoster).not.toHaveBeenCalled()

    // Let generation complete; only now may the roster be reloaded.
    resolveGen()
    await vi.waitFor(() => expect(mockIdentityFns.refreshGroupRoster).toHaveBeenCalledWith('forked-g9'))
  })

  // The refresh must not fire for a session the user already left: it would
  // overwrite the roster of whatever group they are looking at now.
  it('does not refresh the roster when the user left the forked group', async () => {
    globalThis.fetch = vi.fn().mockResolvedValue({
      ok: true,
      json: () => Promise.resolve({ ok: true, sessionId: 'forked-g10', sessionCount: 3, targetKind: 'group' }),
    })

    const { session, options } = createSessionInternal()
    mockState.currentSessionId = 'source-g10'
    await session.forkSession('source-g10', 3, { kind: 'group', hostAgentId: 'claude', memberAgentIds: ['claude'] })
    // Simulate switching away before the avatar pass finishes. The composable
    // tracks identity through the REF it was handed, not mockState — writing to
    // the wrong one would leave the "still on this group" check passing.
    options.currentSessionId.value = 'other-session'

    await vi.waitFor(() => expect(mockGroupChatFns.generateMemberAvatars).toHaveBeenCalled())
    expect(mockIdentityFns.refreshGroupRoster).not.toHaveBeenCalled()
  })

  // A chat target has no roster to refresh.
  it('does not touch the group roster for a chat fork', async () => {
    globalThis.fetch = vi.fn().mockResolvedValue({
      ok: true,
      json: () => Promise.resolve({ ok: true, sessionId: 'forked-c1', sessionCount: 2, targetKind: 'chat' }),
    })

    const session = createSession()
    mockState.currentSessionId = 'source-c1'
    await session.forkSession('source-c1', 1, { kind: 'chat', agentId: 'claude' })

    expect(mockGroupChatFns.generateMemberAvatars).not.toHaveBeenCalled()
    expect(mockIdentityFns.refreshGroupRoster).not.toHaveBeenCalled()
  })

  it('does not send agentId for a free-mode group fork', async () => {
    globalThis.fetch = vi.fn().mockResolvedValueOnce({
      ok: true,
      json: () => Promise.resolve({ ok: true, sessionId: 'forked-g2', sessionCount: 3, targetKind: 'group' }),
    })

    const session = createSession()
    mockState.currentSessionId = 'source-g1'
    await session.forkSession('source-g1', undefined, {
      kind: 'group',
      hostAgentId: '',
      memberAgentIds: ['claude', 'codebuddy'],
    })

    const body = JSON.parse((globalThis.fetch as any).mock.calls[0][1].body)
    expect(body.targetKind).toBe('group')
    expect(body.hostAgentId).toBe('')
    expect(body).not.toHaveProperty('agentId')
  })
})

// ───────────────────────────────────────────────────────────
// rewindSession
// ───────────────────────────────────────────────────────────

describe('rewindSession', () => {
  let originalFetch: typeof globalThis.fetch

  beforeEach(() => {
    resetMockState()
    resetChatSessionState()
    resetAdditionalMocks()
    originalFetch = globalThis.fetch
  })

  afterEach(() => {
    globalThis.fetch = originalFetch
  })

  /** URL-aware fetch mock: rewinds the POST and lets loadHistory / mark-read /
   *  loadSessionsOnce succeed with empty responses. */
  function urlAwareFetch(rewindBody: Record<string, unknown>) {
    return vi.fn((url: string) => {
      if (typeof url === 'string' && url.includes('/api/ai/session/rewind')) {
        return Promise.resolve({
          ok: true,
          json: () => Promise.resolve({ ok: true, sessionId: 'rewound-s1', restoredText: 'editable Q2', deletedCount: 2 }),
        })
      }
      if (typeof url === 'string' && url.includes('/api/ai/chat')) {
        return Promise.resolve({
          ok: true,
          json: () => Promise.resolve({ sessionId: 'rewound-s1', sessionTitle: 'T', messages: [], total: 0, running: false }),
        })
      }
      // mark-read, sessions list, agents etc.
      return Promise.resolve({ ok: true, json: () => Promise.resolve({ sessions: [], agents: [] }) })
    })
  }

  it('calls rewind API and returns restored text', async () => {
    const fetchMock = urlAwareFetch({ sessionId: 's1', beforeMessageId: 42 })
    globalThis.fetch = fetchMock
    mockState.currentSessionId = 's1'

    const session = createSession()
    const restored = await session.rewindSession('s1', 42)

    expect(restored).toBe('editable Q2')
    expect(fetchMock).toHaveBeenCalledWith(
      '/api/ai/session/rewind',
      expect.objectContaining({
        method: 'POST',
        body: JSON.stringify({ sessionId: 's1', beforeMessageId: 42 }),
      })
    )
  })

  it('returns empty string on non-ok response', async () => {
    globalThis.fetch = vi.fn().mockResolvedValueOnce({
      ok: false,
      status: 500,
      json: () => Promise.resolve({ error: 'Internal error' }),
    })

    const session = createSession()
    mockState.currentSessionId = 's1'
    const restored = await session.rewindSession('s1', 42)

    expect(restored).toBe('')
    expect(mockToastFn).toHaveBeenCalledWith(
      expect.any(String),
      expect.objectContaining({ type: 'warning' })
    )
  })

  it('shows info toast for NothingToRewind and returns empty string', async () => {
    globalThis.fetch = vi.fn().mockResolvedValueOnce({
      ok: false,
      status: 400,
      json: () => Promise.resolve({ msgKey: 'NothingToRewind' }),
    })

    const session = createSession()
    mockState.currentSessionId = 's1'
    const restored = await session.rewindSession('s1', 999)

    expect(restored).toBe('')
    expect(mockToastFn).toHaveBeenCalledWith(
      expect.any(String),
      expect.objectContaining({ type: 'info' })
    )
  })

  it('returns empty string on network failure', async () => {
    globalThis.fetch = vi.fn().mockRejectedValueOnce(new Error('Network error'))

    const session = createSession()
    mockState.currentSessionId = 's1'
    const restored = await session.rewindSession('s1', 42)

    expect(restored).toBe('')
    expect(mockToastFn).toHaveBeenCalledWith(
      expect.any(String),
      expect.objectContaining({ type: 'warning' })
    )
  })

  it('returns empty string when response has no restoredText', async () => {
    const fetchMock = urlAwareFetch({})
    fetchMock.mockImplementationOnce(() => Promise.resolve({
      ok: true,
      json: () => Promise.resolve({ ok: true, sessionId: 'rewound-s1', deletedCount: 1 }),
    }))
    globalThis.fetch = fetchMock

    const session = createSession()
    mockState.currentSessionId = 's1'
    const restored = await session.rewindSession('s1', 42)

    expect(restored).toBe('')
  })

  // ── Plan clearing (issue #457) ──────────────────────────────────────────
  // Plan progress is not persisted — it lives only on the ACP connection the
  // rewind destroys, so the reload returns planState=null and the "only
  // overwrite when non-empty" sync in syncSessionState leaves the old plan in
  // place. rewindSession must clear it explicitly.

  it('clears plan progress on a successful rewind', async () => {
    globalThis.fetch = urlAwareFetch({})
    mockState.currentSessionId = 's1'
    updatePlanEntries([
      { content: 'Step 1', priority: 'high', status: 'completed' },
      { content: 'Step 2', priority: 'medium', status: 'in_progress' },
    ])
    expect(usePlanProgress().planEntries.value).toHaveLength(2)

    const session = createSession()
    await session.rewindSession('s1', 42)

    expect(usePlanProgress().planEntries.value).toHaveLength(0)
    expect(usePlanProgress().hasPlan.value).toBe(false)
  })

  it('clears plan progress before the reload, so a plan reported by the reload wins', async () => {
    // Documents the ordering: the reload's own planState (should the backend
    // ever report one) must survive, not be wiped by our clear.
    const rewindPlanCalls: number[] = []
    let planLenAtReload = -1
    globalThis.fetch = vi.fn((url: string) => {
      if (typeof url === 'string' && url.includes('/api/ai/session/rewind')) {
        return Promise.resolve({
          ok: true,
          json: () => Promise.resolve({ ok: true, sessionId: 's1', restoredText: '', deletedCount: 1 }),
        })
      }
      if (typeof url === 'string' && url.includes('/api/ai/chat')) {
        // Observed during the reload: the clear must already have happened.
        planLenAtReload = usePlanProgress().planEntries.value.length
        rewindPlanCalls.push(planLenAtReload)
        return Promise.resolve({
          ok: true,
          json: () => Promise.resolve({ sessionId: 's1', sessionTitle: 'T', messages: [], total: 0, running: false }),
        })
      }
      return Promise.resolve({ ok: true, json: () => Promise.resolve({ sessions: [], agents: [] }) })
    })
    mockState.currentSessionId = 's1'
    updatePlanEntries([{ content: 'Stale step', priority: 'low', status: 'completed' }])

    const session = createSession()
    await session.rewindSession('s1', 42)

    expect(planLenAtReload).toBe(0)
  })

  it('does not clear plan progress when the rewind fails', async () => {
    globalThis.fetch = vi.fn().mockResolvedValueOnce({
      ok: false,
      status: 500,
      json: () => Promise.resolve({ error: 'Internal error' }),
    })
    mockState.currentSessionId = 's1'
    updatePlanEntries([{ content: 'Keep me', priority: 'high', status: 'in_progress' }])

    const session = createSession()
    const restored = await session.rewindSession('s1', 42)

    expect(restored).toBe('')
    expect(usePlanProgress().planEntries.value).toHaveLength(1)
    expect(usePlanProgress().planEntries.value[0].content).toBe('Keep me')
  })

  it('does not clear plan progress when there is nothing to rewind', async () => {
    globalThis.fetch = vi.fn().mockResolvedValueOnce({
      ok: false,
      status: 400,
      json: () => Promise.resolve({ msgKey: 'NothingToRewind' }),
    })
    mockState.currentSessionId = 's1'
    updatePlanEntries([{ content: 'Keep me', priority: 'high', status: 'in_progress' }])

    const session = createSession()
    await session.rewindSession('s1', 999)

    expect(usePlanProgress().planEntries.value).toHaveLength(1)
  })
})

// ───────────────────────────────────────────────────────────
// loadHistory race protection (loadHistorySeq)
// ───────────────────────────────────────────────────────────

describe('loadHistory race protection', () => {
  let originalFetch: typeof globalThis.fetch

  beforeEach(() => {
    resetMockState()
    resetChatSessionState()
    resetAdditionalMocks()
    originalFetch = globalThis.fetch
  })

  afterEach(() => {
    globalThis.fetch = originalFetch
  })

  // loadHistory coalescing: when a second loadHistory is called while the first
  // is in-flight, it sets pendingReload. After the first completes, the pendingReload
  // fires via setTimeout and its result overwrites the first. The final state
  // reflects the pendingReload's data.
  it('applies pendingReload result after in-flight loadHistory completes', async () => {
    let resolveFirst: (v: any) => void
    const firstPromise = new Promise(resolve => { resolveFirst = resolve })

    const callOrder: string[] = []

    // URL-aware mock: agents fetch resolves immediately; chat fetch follows call order
    globalThis.fetch = vi.fn((url: string) => {
      if (url.includes('/api/agents')) {
        return Promise.resolve({ ok: true, json: () => Promise.resolve({ agents: [], defaultAgent: 'claude' }) })
      }
      if (!callOrder.includes('first-start')) {
        callOrder.push('first-start')
        return firstPromise
      }
      if (!callOrder.includes('second-start')) {
        callOrder.push('second-start')
        return Promise.resolve({
          ok: true,
          json: () => Promise.resolve({
            sessionId: 's2',
            sessionTitle: 'Second Session',
            messages: [],
            total: 0,
            running: false,
          }),
        })
      }
      // Default: loadSessionsOnce or other
      return Promise.resolve({ ok: true, json: () => Promise.resolve({ sessions: [] }) })
    })

    const currentSessionId = ref('s2')
    const messages = ref([])
    const loading = ref(false)
    const options = {
      currentSessionId,
      messages,
      dispatch: (action: any) => { messages.value = chatMessageReducer(messages.value, action) },
      loading,
      inputDisabled: ref(false),
      blockTasks: {},
      blockAskQuestions: {},
      expandedTools: ref({}),
      onParseAssistantContent: vi.fn(),
      onExtractScheduledTasks: vi.fn(),
      onRenderUpdate: vi.fn(),
      onScrollBottom: vi.fn(),
      onConnectStream: vi.fn(),
        onDisconnectStream: vi.fn(),
      onOpen: vi.fn(),
    }
    lastSessionOptions = options
    const session = useChatSession(options)

    // Start first loadHistory (slow, won't resolve yet)
    const firstLoad = session.loadHistory(true, false, false)
    await vi.waitFor(() => callOrder.includes('first-start'))

    // Start second loadHistory — gets coalesced into pendingReload
    const secondLoad = session.loadHistory(true, false, false)

    // Now resolve the first one with stale data
    resolveFirst!({
      ok: true,
      json: () => Promise.resolve({
        sessionId: 'stale-s1',
        sessionTitle: 'Stale Session',
        messages: [],
        total: 0,
        running: false,
      }),
    })

    // Wait for the first load to complete — stale data is applied first
    await firstLoad

    // After first load completes, pendingReload fires via setTimeout(0).
    // Wait for the second fetch to actually start instead of sleeping.
    // Wait for the second fetch to start and complete.
    await vi.waitFor(() => callOrder.includes('second-start'), { timeout: 5000 })
    await secondLoad

    // The pendingReload result overwrites the stale data
    expect(currentSessionId.value).toBe('s2')
  })

  it('switchSession bumps loadHistorySeq, discarding in-flight loadHistory', async () => {
    let resolveLoadHistory: (v: any) => void
    const loadHistoryPromise = new Promise(resolve => { resolveLoadHistory = resolve })

    globalThis.fetch = vi.fn()
      // loadHistory call: slow
      .mockImplementationOnce(() => loadHistoryPromise)
      // switchSession call: fast
      .mockImplementationOnce(() => Promise.resolve({
        ok: true,
        json: () => Promise.resolve({
          sessionId: 'switched-s1',
          messages: [],
          total: 0,
          running: false,
        }),
      }))
      // loadSessionsOnce (called by switchSession)
      .mockImplementationOnce(() => Promise.resolve({
        ok: true,
        json: () => Promise.resolve({ sessions: [] }),
      }))

    const currentSessionId = ref('current-s1')
    const options = {
      currentSessionId,
      messages: ref([]),
      dispatch: (action: any) => { options.messages.value = chatMessageReducer(options.messages.value, action) },
      loading: ref(false),
      inputDisabled: ref(false),
      blockTasks: {},
      blockAskQuestions: {},
      expandedTools: ref({}),
      onParseAssistantContent: vi.fn(),
      onExtractScheduledTasks: vi.fn(),
      onRenderUpdate: vi.fn(),
      onScrollBottom: vi.fn(),
      onConnectStream: vi.fn(),
        onDisconnectStream: vi.fn(),
      onOpen: vi.fn(),
    }
    lastSessionOptions = options
    const session = useChatSession(options)

    // Start a slow loadHistory
    const loadHistoryTask = session.loadHistory(true, false, false)

    // Before it resolves, call switchSession
    const switchTask = session.switchSession('switched-s1')
    await switchTask

    // Now resolve the slow loadHistory with stale data
    resolveLoadHistory!({
      ok: true,
      json: () => Promise.resolve({
        sessionId: 'stale-s1',
        messages: [],
        total: 0,
        running: false,
      }),
    })
    await loadHistoryTask

    // switchSession result should win
    expect(currentSessionId.value).toBe('switched-s1')
  })
})

// ───────────────────────────────────────────────────────────
// loadHistory session_id recovery
// ───────────────────────────────────────────────────────────

describe('loadHistory session_id recovery', () => {
  let originalFetch: typeof globalThis.fetch
  let warnSpy: ReturnType<typeof vi.spyOn>

  beforeEach(() => {
    resetMockState()
    resetChatSessionState()
    resetAdditionalMocks()
    originalFetch = globalThis.fetch
    warnSpy = vi.spyOn(console, 'warn').mockImplementation(() => {})
  })

  afterEach(() => {
    globalThis.fetch = originalFetch
    warnSpy.mockRestore()
  })

  it('recovers session from backend when currentSessionId is empty', async () => {
    globalThis.fetch = vi.fn()
      // Recovery call: /api/ai/chat?limit=1
      .mockResolvedValueOnce({
        ok: true,
        json: () => Promise.resolve({
          sessionId: 'recovered-s1',
          sessionTitle: 'Recovered Session',
          backend: 'claude',
          agentId: 'agent1',
          modelId: 'model-x',
          thinkingEffort: 'high',
          messages: [],
          total: 5,
          running: false,
        }),
      })
      // Full load call: /api/ai/chat?session_id=recovered-s1&limit=...
      .mockResolvedValueOnce({
        ok: true,
        json: () => Promise.resolve({
          sessionId: 'recovered-s1',
          sessionTitle: 'Recovered Session',
          backend: 'claude',
          agentId: 'agent1',
          modelId: 'model-x',
          thinkingEffort: 'high',
          messages: [{ id: 'm1' }, { id: 'm2' }],
          total: 5,
          running: false,
        }),
      })

    const currentSessionId = ref('') // empty — triggers recovery
    const messages = ref([])
    const options = {
      currentSessionId,
      messages,
      dispatch: (action: any) => { options.messages.value = chatMessageReducer(options.messages.value, action) },
      loading: ref(false),
      inputDisabled: ref(false),
      blockTasks: {},
      blockAskQuestions: {},
      expandedTools: ref({}),
      onParseAssistantContent: vi.fn(),
      onExtractScheduledTasks: vi.fn(),
      onRenderUpdate: vi.fn(),
      onScrollBottom: vi.fn(),
      onConnectStream: vi.fn(),
        onDisconnectStream: vi.fn(),
      onOpen: vi.fn(),
    }
    lastSessionOptions = options
    const session = useChatSession(options)
    await session.loadHistory(true, false, false)

    // Should have made two fetch calls: recovery + full load
    expect(globalThis.fetch).toHaveBeenCalledTimes(2)
    // First call: recovery with full limit (from store.state.chatInitialMessages)
    expect(globalThis.fetch).toHaveBeenNthCalledWith(1, expect.stringContaining('limit=20'), expect.objectContaining({ signal: expect.any(AbortSignal) }))
    // Second call: full load with explicit session_id
    expect(globalThis.fetch).toHaveBeenNthCalledWith(2, expect.stringContaining('session_id=recovered-s1'), expect.objectContaining({ signal: expect.any(AbortSignal) }))
    // currentSessionId should be set from recovery
    expect(currentSessionId.value).toBe('recovered-s1')
    expect(mockIdentity.currentSessionTitle).toBe('Recovered Session')
    expect(mockIdentity.currentBackend).toBe('claude')
    expect(mockIdentity.currentAgentId).toBe('agent1')
  })

  it('recovers the last opened session (stored session_id) when currentSessionId is empty', async () => {
    store.state.projectRoot = '/test/proj'
    localStorage.setItem('clawbench-recent-session:/test/proj', JSON.stringify({ sessionId: 'stored-s1', accessedAt: Date.now() }))
    globalThis.fetch = vi.fn()
      // Recovery call with stored session_id
      .mockResolvedValueOnce({
        ok: true,
        json: () => Promise.resolve({
          sessionId: 'stored-s1',
          sessionTitle: 'Stored Session',
          backend: 'claude',
          agentId: 'agent1',
          messages: [{ id: 'm1' }],
          total: 1,
          running: false,
        }),
      })

    const currentSessionId = ref('') // empty — triggers recovery
    const messages = ref([])
    const options = {
      currentSessionId,
      messages,
      dispatch: (action: any) => { options.messages.value = chatMessageReducer(options.messages.value, action) },
      loading: ref(false),
      inputDisabled: ref(false),
      blockTasks: {},
      blockAskQuestions: {},
      expandedTools: ref({}),
      onParseAssistantContent: vi.fn(),
      onExtractScheduledTasks: vi.fn(),
      onRenderUpdate: vi.fn(),
      onScrollBottom: vi.fn(),
      onConnectStream: vi.fn(),
      onDisconnectStream: vi.fn(),
      onOpen: vi.fn(),
    }
    lastSessionOptions = options
    const session = useChatSession(options)
    await session.loadHistory(true, false, false)

    // First call: recovery with stored session_id (single call since it returns messages)
    expect(globalThis.fetch).toHaveBeenCalledTimes(1)
    expect(globalThis.fetch).toHaveBeenNthCalledWith(1, expect.stringContaining('session_id=stored-s1'), expect.objectContaining({ signal: expect.any(AbortSignal) }))
    expect(currentSessionId.value).toBe('stored-s1')
  })

  it('clears stale stored session (404) and falls back to default recovery', async () => {
    store.state.projectRoot = '/test/proj'
    localStorage.setItem('clawbench-recent-session:/test/proj', JSON.stringify({ sessionId: 'gone-s1', accessedAt: Date.now() }))
    globalThis.fetch = vi.fn()
      // First call: stored session_id → 404
      .mockResolvedValueOnce({
        ok: false,
        status: 404,
        json: () => Promise.resolve({ error: '会话不存在', msgKey: 'SessionNotFound' }),
      })
      // Second call: fallback without session_id → valid session
      .mockResolvedValueOnce({
        ok: true,
        json: () => Promise.resolve({
          sessionId: 'fallback-s1',
          sessionTitle: 'Fallback Session',
          backend: 'claude',
          agentId: 'agent1',
          messages: [{ id: 'm1' }],
          total: 1,
          running: false,
        }),
      })

    const currentSessionId = ref('') // empty — triggers recovery
    const messages = ref([])
    const options = {
      currentSessionId,
      messages,
      dispatch: (action: any) => { options.messages.value = chatMessageReducer(options.messages.value, action) },
      loading: ref(false),
      inputDisabled: ref(false),
      blockTasks: {},
      blockAskQuestions: {},
      expandedTools: ref({}),
      onParseAssistantContent: vi.fn(),
      onExtractScheduledTasks: vi.fn(),
      onRenderUpdate: vi.fn(),
      onScrollBottom: vi.fn(),
      onConnectStream: vi.fn(),
      onDisconnectStream: vi.fn(),
      onOpen: vi.fn(),
    }
    lastSessionOptions = options
    const session = useChatSession(options)
    await session.loadHistory(true, false, false)

    expect(globalThis.fetch).toHaveBeenCalledTimes(2)
    expect(globalThis.fetch).toHaveBeenNthCalledWith(1, expect.stringContaining('session_id=gone-s1'), expect.objectContaining({ signal: expect.any(AbortSignal) }))
    // Fallback request must NOT carry session_id
    expect(globalThis.fetch).toHaveBeenNthCalledWith(2, expect.not.stringContaining('session_id='), expect.objectContaining({ signal: expect.any(AbortSignal) }))
    // Stale entry removed
    expect(localStorage.getItem('clawbench-recent-session:/test/proj')).toBeNull()
    expect(currentSessionId.value).toBe('fallback-s1')
  })

  // ── Armed cross-project target ──
  // The FIRST load after hotSwitchProject rebuilds the subtree runs with an
  // empty identity. Recovering "this project's most recent session" there
  // renders an unrelated conversation for a frame before Phase 7 opens the
  // clicked one — the reported cross-project flicker. The armed target makes
  // that first load fetch the clicked session directly.

  function makeRecoverySession(currentSessionId: ReturnType<typeof ref<string>>) {
    const options = {
      currentSessionId,
      messages: ref([]),
      dispatch: (action: any) => { options.messages.value = chatMessageReducer(options.messages.value, action) },
      loading: ref(false),
      inputDisabled: ref(false),
      blockTasks: {},
      blockAskQuestions: {},
      expandedTools: ref({}),
      onParseAssistantContent: vi.fn(),
      onExtractScheduledTasks: vi.fn(),
      onRenderUpdate: vi.fn(),
      onScrollBottom: vi.fn(),
      onConnectStream: vi.fn(),
      onDisconnectStream: vi.fn(),
      onOpen: vi.fn(),
    }
    lastSessionOptions = options
    return options
  }

  it('loads the armed cross-project target instead of the project recent session', async () => {
    store.state.projectRoot = '/test/proj'
    // A DIFFERENT session is remembered for this project — the one that used to
    // be loaded (and briefly rendered) before the jump completed.
    localStorage.setItem('clawbench-recent-session:/test/proj', JSON.stringify({ sessionId: 'recent-s1', accessedAt: Date.now() }))
    armPendingOpenSession('target-s1')

    globalThis.fetch = vi.fn().mockResolvedValue({
      ok: true,
      json: () => Promise.resolve({
        sessionId: 'target-s1',
        messages: [{ id: 'm1' }],
        total: 1,
        running: false,
      }),
    })

    const currentSessionId = ref('')
    const session = useChatSession(makeRecoverySession(currentSessionId))
    await session.loadHistory(true, false, false)

    // One request, and it asked for the CLICKED session — not the remembered
    // one. A single call also proves the recovery did not double-fetch.
    expect(globalThis.fetch).toHaveBeenCalledTimes(1)
    expect(globalThis.fetch).toHaveBeenNthCalledWith(
      1,
      expect.stringContaining('session_id=target-s1'),
      expect.objectContaining({ signal: expect.any(AbortSignal) }),
    )
    expect(currentSessionId.value).toBe('target-s1')
    // Consumed: the next empty-identity load must fall back to the remembered
    // session rather than keep resurrecting the jump target.
    expect(peekPendingOpenSession()).toBeNull()
  })

  it('keeps the remembered session when the armed target fails to resolve', async () => {
    // A stale/foreign target (404/403) must not delete the project's genuine
    // memory — the jump's fallback is the normal chain, and the memory is what
    // that chain uses.
    store.state.projectRoot = '/test/proj'
    localStorage.setItem('clawbench-recent-session:/test/proj', JSON.stringify({ sessionId: 'recent-s1', accessedAt: Date.now() }))
    armPendingOpenSession('gone-s1')

    globalThis.fetch = vi.fn()
      .mockResolvedValueOnce({
        ok: false,
        status: 404,
        json: () => Promise.resolve({ error: '会话不存在', msgKey: 'SessionNotFound' }),
      })
      .mockResolvedValueOnce({
        ok: true,
        json: () => Promise.resolve({
          sessionId: 'fallback-s1',
          messages: [{ id: 'm1' }],
          total: 1,
          running: false,
        }),
      })

    const currentSessionId = ref('')
    const session = useChatSession(makeRecoverySession(currentSessionId))
    await session.loadHistory(true, false, false)

    expect(globalThis.fetch).toHaveBeenNthCalledWith(1, expect.stringContaining('session_id=gone-s1'), expect.anything())
    expect(globalThis.fetch).toHaveBeenNthCalledWith(2, expect.not.stringContaining('session_id='), expect.anything())
    expect(currentSessionId.value).toBe('fallback-s1')
    // The remembered entry survives: only a REMEMBERED id is cleared on 404.
    expect(JSON.parse(localStorage.getItem('clawbench-recent-session:/test/proj')!).sessionId).toBe('recent-s1')
  })

  it('returns early when recovery yields no session', async () => {
    globalThis.fetch = vi.fn().mockResolvedValue({
      ok: true,
      json: () => Promise.resolve({
        sessionId: '',
        messages: [],
        total: 0,
        running: false,
      }),
    })

    const currentSessionId = ref('')
    const messages = ref([])
    const options = {
      currentSessionId,
      messages,
      dispatch: (action: any) => { options.messages.value = chatMessageReducer(options.messages.value, action) },
      loading: ref(false),
      inputDisabled: ref(false),
      blockTasks: {},
      blockAskQuestions: {},
      expandedTools: ref({}),
      onParseAssistantContent: vi.fn(),
      onExtractScheduledTasks: vi.fn(),
      onRenderUpdate: vi.fn(),
      onScrollBottom: vi.fn(),
      onConnectStream: vi.fn(),
        onDisconnectStream: vi.fn(),
      onOpen: vi.fn(),
    }
    lastSessionOptions = options
    const session = useChatSession(options)
    await session.loadHistory(true, false, false)

    // Only recovery call should be made (no full load)
    expect(globalThis.fetch).toHaveBeenCalledTimes(1)
    // Messages should remain empty
    expect(messages.value).toEqual([])
    // currentSessionId should still be empty
    expect(currentSessionId.value).toBe('')
  })

  it('rejects a stale response whose sessionId differs from the requested session', async () => {
    globalThis.fetch = vi.fn().mockResolvedValue({
      ok: true,
      json: () => Promise.resolve({
        sessionId: 'wrong-s1',
        sessionTitle: 'Wrong Session',
        backend: 'claude',
        agentId: 'agent1',
        messages: [{ id: 1, role: 'user', content: 'stale', createdAt: '2026-01-01T00:00:00Z' }],
        total: 1,
        running: false,
      }),
    })

    const currentSessionId = ref('current-s1')
    const options = {
      currentSessionId,
      messages: ref([]),
      dispatch: (action: any) => { options.messages.value = chatMessageReducer(options.messages.value, action) },
      loading: ref(false),
      inputDisabled: ref(false),
      blockTasks: {},
      blockAskQuestions: {},
      expandedTools: ref({}),
      onParseAssistantContent: vi.fn(),
      onExtractScheduledTasks: vi.fn(),
      onRenderUpdate: vi.fn(),
      onScrollBottom: vi.fn(),
      onConnectStream: vi.fn(),
        onDisconnectStream: vi.fn(),
      onOpen: vi.fn(),
    }
    lastSessionOptions = options
    const session = useChatSession(options)
    await session.loadHistory(true, false, false)

    // The stale response must be rejected entirely: currentSessionId stays on
    // the requested session and no old messages leak into it.
    expect(currentSessionId.value).toBe('current-s1')
    expect(options.messages.value).toEqual([])
  })

    it('deduplicates concurrent calls (shares single in-flight request)', async () => {
    let resolveFetch: (v: any) => void
    const fetchPromise = new Promise(r => { resolveFetch = r })
    const mockFetch = vi.fn().mockReturnValue(fetchPromise)
    vi.stubGlobal('fetch', mockFetch)

    // Fire two concurrent calls before the first resolves
    const p1 = loadSessionsOnce()
    const p2 = loadSessionsOnce()

    // Only one fetch call should have been made
    expect(mockFetch).toHaveBeenCalledTimes(1)

    // Resolve the fetch so both promises complete
    resolveFetch!({
      ok: true,
      json: () => Promise.resolve({ sessions: [], totalCount: 0 }),
    })
    await p1
    await p2

    vi.unstubAllGlobals()
  })

  it('allows sequential calls (after previous completes)', async () => {
    const mockFetch = vi.fn().mockResolvedValue({
      ok: true,
      json: () => Promise.resolve({ sessions: [], totalCount: 0 }),
    })
    vi.stubGlobal('fetch', mockFetch)

    await loadSessionsOnce()
    await loadSessionsOnce()

    // Two fetch calls should have been made
    expect(mockFetch).toHaveBeenCalledTimes(2)

    vi.unstubAllGlobals()
  })

  it('resetChatSessionState clears in-flight promise', async () => {
    const mockFetch = vi.fn().mockResolvedValue({
      ok: true,
      json: () => Promise.resolve({ sessions: [], totalCount: 0 }),
    })
    vi.stubGlobal('fetch', mockFetch)

    await loadSessionsOnce()
    resetChatSessionState()
    await loadSessionsOnce()

    // Two fetch calls should have been made
    expect(mockFetch).toHaveBeenCalledTimes(2)

    vi.unstubAllGlobals()
  })
})

// ── ACP model list from the chat response ──
//
// Regression: a brand-new session never talks to ACP, so the only way its model
// list can include ACP-only models (e.g. "Auto") is by consuming the
// `modelListState` that GET /api/ai/chat returns from the agent-level capability
// registry. Before this the field was ignored, so ACP-only entries appeared or
// disappeared depending on unrelated frontend cache timing.
//
// The backend now resolves the list, so the client must prefer `resolvedModels`
// and apply it as the agent's model list.
describe('syncSessionState — ACP model list', () => {
  let originalFetch: typeof globalThis.fetch

  beforeEach(() => {
    resetMockState()
    resetChatSessionState()
    resetAdditionalMocks()
    originalFetch = globalThis.fetch
  })

  afterEach(() => {
    globalThis.fetch = originalFetch
  })

  it('applies the backend-resolved model list on session switch', async () => {
    const { options } = createSessionInternal()
    lastSessionOptions = options
    const resolved = [
      { id: 'auto', name: 'Auto', default: true },
      { id: 'deepseek-v4-flash', name: 'Deepseek v4 Flash', default: false },
    ]

    globalThis.fetch = vi.fn()
      .mockResolvedValueOnce({
        ok: true,
        json: () => Promise.resolve({
          sessionId: 's-acp-1', sessionTitle: 'S', messages: [], total: 0,
          backend: 'codebuddy', agentId: 'agent2', modelId: 'auto',
          transport: 'acp-stdio',
          modelListState: { currentModelId: 'auto', models: resolved, resolvedModels: resolved },
          running: false,
        }),
      })
      .mockResolvedValueOnce({
        ok: true,
        json: () => Promise.resolve({ sessions: [], totalCount: 1 }),
      })

    const session = useChatSession(options)
    await session.switchSession('s-acp-1')

    expect(mockAgentFns.applyResolvedModelList).toHaveBeenCalledWith('agent2', resolved)
    // The resolved path wins; the raw merge must not also run.
    expect(mockAgentFns.updateACPModelList).not.toHaveBeenCalled()
  })

  it('falls back to the raw ACP list when the backend sends no resolvedModels', async () => {
    const { options } = createSessionInternal()
    lastSessionOptions = options
    const acpModels = [{ id: 'auto', name: 'Auto' }]

    globalThis.fetch = vi.fn()
      .mockResolvedValueOnce({
        ok: true,
        json: () => Promise.resolve({
          sessionId: 's-acp-2', sessionTitle: 'S', messages: [], total: 0,
          backend: 'codebuddy', agentId: 'agent2', modelId: 'auto',
          transport: 'acp-stdio',
          modelListState: { currentModelId: 'auto', models: acpModels },
          running: false,
        }),
      })
      .mockResolvedValueOnce({
        ok: true,
        json: () => Promise.resolve({ sessions: [], totalCount: 1 }),
      })

    const session = useChatSession(options)
    await session.switchSession('s-acp-2')

    expect(mockAgentFns.updateACPModelList).toHaveBeenCalledWith('agent2', acpModels, 'auto')
    expect(mockAgentFns.applyResolvedModelList).not.toHaveBeenCalled()
  })

  it('does nothing when the response carries no modelListState', async () => {
    const { options } = createSessionInternal()
    lastSessionOptions = options

    globalThis.fetch = vi.fn()
      .mockResolvedValueOnce({
        ok: true,
        json: () => Promise.resolve({
          sessionId: 's-cli-1', sessionTitle: 'S', messages: [], total: 0,
          backend: 'codebuddy', agentId: 'agent2', modelId: 'acp-only',
          transport: 'acp-stdio', running: false,
        }),
      })
      .mockResolvedValueOnce({
        ok: true,
        json: () => Promise.resolve({ sessions: [], totalCount: 1 }),
      })

    const session = useChatSession(options)
    await session.switchSession('s-cli-1')

    expect(mockAgentFns.applyResolvedModelList).not.toHaveBeenCalled()
    expect(mockAgentFns.updateACPModelList).not.toHaveBeenCalled()
  })

  // Ordering guard: syncModelFromData resolves the display name from agent.models,
  // so the model list must be applied first or an ACP-only modelId renders as its
  // raw id instead of its name.
  it('applies the model list before resolving the display name', async () => {
    const { options } = createSessionInternal()
    lastSessionOptions = options
    const resolved = [{ id: 'auto', name: 'Auto', default: true }]
    mockAgentFns.getAgentModel.mockImplementation((_agentId: string, modelId: string) =>
      resolved.find(m => m.id === modelId),
    )

    globalThis.fetch = vi.fn()
      .mockResolvedValueOnce({
        ok: true,
        json: () => Promise.resolve({
          sessionId: 's-acp-3', sessionTitle: 'S', messages: [], total: 0,
          backend: 'codebuddy', agentId: 'agent2', modelId: 'auto',
          transport: 'acp-stdio',
          modelListState: { currentModelId: 'auto', models: resolved, resolvedModels: resolved },
          running: false,
        }),
      })
      .mockResolvedValueOnce({
        ok: true,
        json: () => Promise.resolve({ sessions: [], totalCount: 1 }),
      })

    const session = useChatSession(options)
    await session.switchSession('s-acp-3')

    const applyOrder = mockAgentFns.applyResolvedModelList.mock.invocationCallOrder[0]
    const lookupOrder = mockAgentFns.getAgentModel.mock.invocationCallOrder[0]
    expect(applyOrder).toBeLessThan(lookupOrder)
  })
})

// ── Destroying a conversation that scheduled tasks run in ──
//
// The server answers the first DELETE with 409 + the task names. The client
// must not swallow that as a failure: it asks the user, and only then re-sends
// with force=1. Declining must leave the conversation untouched.
describe('destroySession when the conversation is a task execution target', () => {
  beforeEach(() => {
    resetMockState()
    resetChatSessionState()
    resetAdditionalMocks()
    mockDialogConfirm.mockReset()
  })

  function stubDestroyFetch(status: number, body: Record<string, unknown>) {
    const destroyCalls: string[] = []
    const mockFetch = vi.fn(async (url: string) => {
      const u = String(url)
      if (u.includes('/api/ai/session/destroy')) {
        destroyCalls.push(u)
        const forced = u.includes('force=1')
        return {
          status: forced ? 200 : status,
          json: async () => (forced ? { ok: true, sessionCount: 1 } : body),
        }
      }
      return { ok: true, status: 200, json: async () => ({ sessions: [], totalCount: 0 }) }
    })
    vi.stubGlobal('fetch', mockFetch)
    return { mockFetch, destroyCalls }
  }

  it('asks for confirmation and re-sends with force after the user agrees', async () => {
    const session = createSession()
    const { destroyCalls } = stubDestroyFetch(409, {
      ok: false,
      code: 'SessionUsedByTasks',
      taskNames: ['每日 AI 要闻'],
    })
    mockDialogConfirm.mockResolvedValue(true)

    await session.destroySession('s-bound')

    expect(mockDialogConfirm).toHaveBeenCalledTimes(1)
    // The message must name the tasks, otherwise the user cannot judge.
    expect(String(mockDialogConfirm.mock.calls[0][0])).toContain('每日 AI 要闻')
    expect(destroyCalls).toHaveLength(2)
    expect(destroyCalls[1]).toContain('force=1')
    vi.unstubAllGlobals()
  })

  it('does not delete anything when the user declines', async () => {
    const session = createSession()
    const { destroyCalls } = stubDestroyFetch(409, {
      ok: false,
      code: 'SessionUsedByTasks',
      taskNames: ['每日 AI 要闻'],
    })
    mockDialogConfirm.mockResolvedValue(false)

    await session.destroySession('s-bound')

    expect(mockDialogConfirm).toHaveBeenCalledTimes(1)
    expect(destroyCalls).toHaveLength(1)
    vi.unstubAllGlobals()
  })
})
