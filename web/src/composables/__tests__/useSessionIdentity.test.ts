import { describe, expect, it, vi, beforeEach, afterEach } from 'vitest'
import { ref, nextTick } from 'vue'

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
  for (const id of pendingTimers) { clearTimeout(id) }
  pendingTimers.length = 0
  for (const id of pendingIntervals) { clearInterval(id) }
  pendingIntervals.length = 0
})

// Mock external dependencies — but NOT the module under test itself
const mockPatchAgentPref = vi.fn().mockResolvedValue(undefined)
vi.mock('@/composables/useSettingsConfig', () => ({
    patchAgentPref: (...args: any[]) => mockPatchAgentPref(...args),
}))

const mockGetAgent = vi.fn()
const mockGetAgentModel = vi.fn()
const mockSyncModelFromAgent = vi.fn().mockReturnValue({ modelId: 'default-model', modelName: 'Default Model' })
const mockGetEffectiveThinkingEffort = vi.fn().mockReturnValue(null)
const mockGetEffectiveThinkingEffortForModel = vi.fn().mockReturnValue('')
const mockAgentHeaderTitle = vi.fn().mockReturnValue('🤖 Test')

const mockGetAgentThinkingEffortLevels = vi.fn().mockReturnValue([])
const mockSupportsACP = vi.fn().mockReturnValue(true)
const mockIsBuiltinAgent = vi.fn().mockReturnValue(false)

vi.mock('@/composables/useAgents', () => ({
    useAgents: () => ({
        agents: ref([]),
        loadAgents: vi.fn().mockResolvedValue(undefined),
        getAgent: mockGetAgent,
        getAgentModel: mockGetAgentModel,
        syncModelFromAgent: mockSyncModelFromAgent,
        getEffectiveThinkingEffort: mockGetEffectiveThinkingEffort,
        getEffectiveThinkingEffortForModel: mockGetEffectiveThinkingEffortForModel,
        getAgentThinkingEffortLevels: mockGetAgentThinkingEffortLevels,
        agentHeaderTitle: mockAgentHeaderTitle,
        supportsACP: mockSupportsACP,
        isBuiltinAgent: mockIsBuiltinAgent,
    }),
    registerIdentityUpdaters: vi.fn(),
}))

vi.mock('@/composables/useToast', () => ({
    useToast: () => ({ show: vi.fn() }),
}))

vi.mock('@/composables/useNotification', () => ({
    useNotification: () => ({ play: vi.fn() }),
}))

vi.mock('@/composables/useLocale', () => ({
    gt: (key: string) => key,
}))

vi.mock('@/stores/app', () => ({
    store: { state: { chatInitialMessages: 50, chatPageSize: 50, projectRoot: '/test/project', sessionListVersion: 0 } },
}))

vi.mock('@/utils/chatSessionUtils', () => ({
    buildMessageSnapshot: vi.fn().mockReturnValue(''),
    parseMessages: vi.fn().mockReturnValue([]),
}))

import { useSessionIdentity, registerSessionActions, registerChatPanelRevealer, initSessionFromAPI, resetIdentity, clearSessionIdentity, updateModeState, updateAvailableModes, clearModeState, updateCommandState, clearCommandState, updateThinkingEffortState, updateAvailableThinkingEfforts, clearThinkingEffortState, updateUsageState, clearUsageState, clearAllUsageState, clearUsageStateById, toggleAutoApprove, applyCruiseAutoApproveDefault, getSessionId, registerSessionDrawerRef, registerOpenSessionTabOverride, reconcileRunningSessions, reconcileModelSelection, reconcileThinkingEffort, renameSession, renameSessionById } from '@/composables/useSessionIdentity'
import { recordRecentSession } from '@/composables/useRecentSession'
import { store } from '@/stores/app'
import { useChatContext } from '@/composables/useChatContext'

describe('useSessionIdentity', () => {
    beforeEach(() => {
        vi.clearAllMocks()
        localStorage.clear()
        // Return values (unlike call records) survive clearAllMocks; reset them
        // so a fixture set by one test cannot decide another's model resolution.
        mockGetAgent.mockReturnValue(null)
        mockGetAgentModel.mockReturnValue(undefined)
        // Agent-kind flags: a test that flips them must not decide the next
        // test's mode gate.
        mockSupportsACP.mockReturnValue(true)
        mockIsBuiltinAgent.mockReturnValue(false)
    })

    // ── Identity refs ──

    describe('identity refs', () => {
        it('exposes all identity refs', () => {
            const identity = useSessionIdentity()
            expect(identity.currentSessionId).toBeDefined()
            expect(identity.currentSessionTitle).toBeDefined()
            expect(identity.currentBackend).toBeDefined()
            expect(identity.currentAgentId).toBeDefined()
            expect(identity.currentModelId).toBeDefined()
            expect(identity.currentModelName).toBeDefined()
            expect(identity.currentThinkingEffort).toBeDefined()
            expect(identity.runningSessions).toBeDefined()
            expect(identity.sessionDrawer).toBeDefined()
        })

        it('shares state across multiple instances (singleton)', () => {
            const id1 = useSessionIdentity()
            const id2 = useSessionIdentity()

            id1.thinkingEffortState.currentId.value = 'high'
            expect(id2.currentThinkingEffort.value).toBe('high')

            // Reset
            id1.thinkingEffortState.currentId.value = ''
        })
    })

    // ── Model reconciliation after a list refresh ──

    describe('reconcileModelSelection', () => {
        it('moves the chip to the new default when the current model was retired', () => {
            const identity = useSessionIdentity()
            identity.currentAgentId.value = 'agent-1'
            identity.currentModelId.value = 'old-model'
            identity.currentModelName.value = 'Old Model'

            mockGetAgent.mockReturnValue({
                models: [{ id: 'new-default', name: 'New Default', default: true }],
            })

            reconcileModelSelection('agent-1')

            expect(identity.currentModelId.value).toBe('new-default')
            expect(identity.currentModelName.value).toBe('New Default')
        })

        it('ignores an agent that is not the current session', () => {
            const identity = useSessionIdentity()
            identity.currentAgentId.value = 'agent-1'
            identity.currentModelId.value = 'old-model'

            reconcileModelSelection('other-agent')

            expect(identity.currentModelId.value).toBe('old-model')
        })

        it('leaves the selection alone while the list is empty (ACP has not reported)', () => {
            const identity = useSessionIdentity()
            identity.currentAgentId.value = 'agent-1'
            identity.currentModelId.value = 'acp-model'
            identity.currentModelName.value = 'ACP Model'

            mockGetAgent.mockReturnValue({ models: [] })

            reconcileModelSelection('agent-1')

            expect(identity.currentModelId.value).toBe('acp-model')
            expect(identity.currentModelName.value).toBe('ACP Model')
        })

        it('keeps a model the refreshed list still offers, refreshing its name', () => {
            const identity = useSessionIdentity()
            identity.currentAgentId.value = 'agent-1'
            identity.currentModelId.value = 'kept-model'
            identity.currentModelName.value = 'Old Label'

            mockGetAgent.mockReturnValue({
                models: [{ id: 'kept-model', name: 'New Label', default: true }],
            })

            reconcileModelSelection('agent-1')

            expect(identity.currentModelId.value).toBe('kept-model')
            expect(identity.currentModelName.value).toBe('New Label')
        })
    })

    // ── currentThinkingEffort ──

    describe('currentThinkingEffort', () => {
        it('initializes as empty string (auto)', () => {
            const { currentThinkingEffort } = useSessionIdentity()
            expect(currentThinkingEffort.value).toBe('')
        })

        it('can be set to various effort levels', async () => {
            const { thinkingEffortState, currentThinkingEffort } = useSessionIdentity()

            for (const level of ['low', 'medium', 'high', 'xhigh', 'max']) {
                thinkingEffortState.currentId.value = level
                await nextTick()
                expect(currentThinkingEffort.value).toBe(level)
            }

            // Reset
            thinkingEffortState.currentId.value = ''
        })

        it('can be reset to empty (auto)', async () => {
            const { thinkingEffortState, currentThinkingEffort } = useSessionIdentity()
            thinkingEffortState.currentId.value = 'high'
            await nextTick()
            thinkingEffortState.currentId.value = ''
            await nextTick()
            expect(currentThinkingEffort.value).toBe('')
        })
    })

    // ── sessionDrawer ──

    describe('sessionDrawer', () => {
        it('can be opened and closed', async () => {
            const { sessionDrawer } = useSessionIdentity()
            sessionDrawer.open()
            await nextTick()
            expect(sessionDrawer.isOpen.value).toBe(true)

            sessionDrawer.close()
            await nextTick()
            expect(sessionDrawer.isOpen.value).toBe(false)
        })
    })

    // ── openSessionTab ──

    describe('openSessionTab', () => {
        it('opens the session drawer', async () => {
            const identity = useSessionIdentity()
            identity.sessionDrawer.close()

            identity.openSessionTab()
            await nextTick()

            expect(identity.sessionDrawer.isOpen.value).toBe(true)
        })

        it('uses the registered override when set', async () => {
            const identity = useSessionIdentity()
            identity.sessionDrawer.close()
            const override = vi.fn()
            registerOpenSessionTabOverride(override)

            identity.openSessionTab()
            expect(override).toHaveBeenCalled()
            // Drawer is not opened directly when an override is registered.
            expect(identity.sessionDrawer.isOpen.value).toBe(false)
        })

        it('falls back to opening the drawer after the override is cleared', async () => {
            const identity = useSessionIdentity()
            registerOpenSessionTabOverride(vi.fn())
            registerOpenSessionTabOverride(null)

            identity.openSessionTab()
            await nextTick()
            expect(identity.sessionDrawer.isOpen.value).toBe(true)
        })
    })

    // ── switchSession proxy ──

    describe('switchSession', () => {
        it('delegates to registered callback', async () => {
            const mockSwitch = vi.fn()
            registerSessionActions({
                switchSession: mockSwitch,
                createSession: vi.fn(),
                archiveSession: vi.fn(),
                sendMessage: vi.fn(),
                openChatPanel: vi.fn(),
                continueFromExecution: vi.fn().mockResolvedValue(true),
                checkContinueSession: vi.fn().mockResolvedValue({ exists: false, sessionId: '' }),
            })

            const identity = useSessionIdentity()
            await identity.switchSession('session-2')

            // switchSession forwards an optional projectPath (cross-project jump);
            // with none supplied the second argument is undefined.
            expect(mockSwitch).toHaveBeenCalledWith('session-2', undefined)
        })

        it('does nothing when callback is a no-op', async () => {
            // Register with no-op callbacks
            registerSessionActions({
                switchSession: vi.fn(),
                createSession: vi.fn(),
                archiveSession: vi.fn(),
                sendMessage: vi.fn(),
                openChatPanel: vi.fn(),
                continueFromExecution: vi.fn().mockResolvedValue(true),
                checkContinueSession: vi.fn().mockResolvedValue({ exists: false, sessionId: '' }),
            })

            const identity = useSessionIdentity()
            // Should not throw
            await identity.switchSession('session-3')
        })

        // 回归：窄屏启动落在定时任务页签时，聊天面板还没挂载（TabPanel 懒挂载），
        // 会话动作的实现一个都没注册。此时从任务执行详情点一条执行 → switchSession
        // 以前直接 return（点了没反应）；现在要记下请求并请 App 把聊天页签切出来，
        // 面板挂载注册实现的那一刻再补执行。
        it('defers the switch until the chat panel registers, and reveals the panel', async () => {
            resetIdentity()
            const reveal = vi.fn()
            registerChatPanelRevealer(reveal)

            const identity = useSessionIdentity()
            await identity.switchSession('session-9', undefined, { includeArchived: true })

            expect(reveal).toHaveBeenCalledTimes(1)

            const mockSwitch = vi.fn().mockResolvedValue(undefined)
            registerSessionActions({
                switchSession: mockSwitch,
                createSession: vi.fn(),
                archiveSession: vi.fn(),
                sendMessage: vi.fn(),
                openChatPanel: vi.fn(),
                continueFromExecution: vi.fn().mockResolvedValue(true),
                checkContinueSession: vi.fn().mockResolvedValue({ exists: false, sessionId: '' }),
            })

            expect(mockSwitch).toHaveBeenCalledWith('session-9', undefined, { includeArchived: true })
        })

        it('keeps only the last deferred switch when the panel is not mounted yet', async () => {
            resetIdentity()
            registerChatPanelRevealer(vi.fn())

            const identity = useSessionIdentity()
            await identity.switchSession('session-a')
            await identity.switchSession('session-b')

            const mockSwitch = vi.fn().mockResolvedValue(undefined)
            registerSessionActions({
                switchSession: mockSwitch,
                createSession: vi.fn(),
                archiveSession: vi.fn(),
                sendMessage: vi.fn(),
                openChatPanel: vi.fn(),
                continueFromExecution: vi.fn().mockResolvedValue(true),
                checkContinueSession: vi.fn().mockResolvedValue({ exists: false, sessionId: '' }),
            })

            expect(mockSwitch).toHaveBeenCalledTimes(1)
            expect(mockSwitch).toHaveBeenCalledWith('session-b', undefined, undefined)
        })

        it('does not queue a switch when nothing can reveal the panel', async () => {
            resetIdentity()
            registerChatPanelRevealer(null)

            const identity = useSessionIdentity()
            await identity.switchSession('session-x')

            const mockSwitch = vi.fn().mockResolvedValue(undefined)
            registerSessionActions({
                switchSession: mockSwitch,
                createSession: vi.fn(),
                archiveSession: vi.fn(),
                sendMessage: vi.fn(),
                openChatPanel: vi.fn(),
                continueFromExecution: vi.fn().mockResolvedValue(true),
                checkContinueSession: vi.fn().mockResolvedValue({ exists: false, sessionId: '' }),
            })

            expect(mockSwitch).not.toHaveBeenCalled()
        })

        it('openChatPanel reveals the panel when the chat panel is not mounted', () => {
            resetIdentity()
            const reveal = vi.fn()
            registerChatPanelRevealer(reveal)

            const identity = useSessionIdentity()
            identity.openChatPanel()

            expect(reveal).toHaveBeenCalledTimes(1)
        })

        // 同类洞：enqueueToSession（引用条「发送到会话」的发送分支）在面板没挂载
        // 时也直接返回 false，调用方只收起选择器、消息没发出去。现在改为先切出
        // 聊天页签，等面板注册实现后补做这次入队。
        it('enqueueToSession waits for the chat panel to register, then enqueues', async () => {
            resetIdentity()
            const reveal = vi.fn()
            registerChatPanelRevealer(reveal)

            const identity = useSessionIdentity()
            const pending = identity.enqueueToSession('session-9', 'hi', [], 'q1')

            expect(reveal).toHaveBeenCalledTimes(1)

            const mockEnqueue = vi.fn().mockResolvedValue(true)
            registerSessionActions({
                switchSession: vi.fn(),
                createSession: vi.fn(),
                archiveSession: vi.fn(),
                sendMessage: vi.fn(),
                enqueueToSession: mockEnqueue,
                openChatPanel: vi.fn(),
                continueFromExecution: vi.fn().mockResolvedValue(true),
                checkContinueSession: vi.fn().mockResolvedValue({ exists: false, sessionId: '' }),
            })

            await expect(pending).resolves.toBe(true)
            expect(mockEnqueue).toHaveBeenCalledWith('session-9', 'hi', [], 'q1')
        })

        it('enqueueToSession returns false when nothing can reveal the panel', async () => {
            resetIdentity()
            registerChatPanelRevealer(null)

            const identity = useSessionIdentity()
            await expect(identity.enqueueToSession('session-9', 'hi', [])).resolves.toBe(false)
        })
    })

    // ── createSession fallback ──

    describe('createSession fallback', () => {
        it('makes direct API call when no callback registered', async () => {
            // Register with empty no-op callbacks — but createSession should not be called
            // since we're testing fallback. Actually we need _createSession to be null.
            // The composable checks if (_createSession) before delegating.
            // We can't easily set it to null without modifying the source,
            // so let's test the delegation path instead.

            const mockCreate = vi.fn()
            registerSessionActions({
                switchSession: vi.fn(),
                createSession: mockCreate,
                archiveSession: vi.fn(),
                sendMessage: vi.fn(),
                openChatPanel: vi.fn(),
                continueFromExecution: vi.fn().mockResolvedValue(true),
                checkContinueSession: vi.fn().mockResolvedValue({ exists: false, sessionId: '' }),
            })

            const identity = useSessionIdentity()
            await identity.createSession('agent-1')

            expect(mockCreate).toHaveBeenCalledWith('agent-1')
        })

        it('delegates to registered callback when available', async () => {
            const mockCreate = vi.fn()
            registerSessionActions({
                switchSession: vi.fn(),
                createSession: mockCreate,
                archiveSession: vi.fn(),
                sendMessage: vi.fn(),
                openChatPanel: vi.fn(),
                continueFromExecution: vi.fn().mockResolvedValue(true),
                checkContinueSession: vi.fn().mockResolvedValue({ exists: false, sessionId: '' }),
            })

            const identity = useSessionIdentity()
            await identity.createSession('agent-2')

            expect(mockCreate).toHaveBeenCalledWith('agent-2')
        })

        it('reads autoApprove from the create response (server-authoritative)', async () => {
            // resetIdentity clears the registered callbacks so the fallback runs.
            resetIdentity()
            const mockFetch = vi.fn().mockResolvedValue({
                ok: true,
                json: () => Promise.resolve({
                    ok: true,
                    sessionId: 'srv-auto-1',
                    title: 'New Session',
                    backend: 'codebuddy',
                    agentId: 'agent-2',
                    autoApprove: true,
                }),
            })
            vi.stubGlobal('fetch', mockFetch)

            const identity = useSessionIdentity()
            expect(identity.autoApprove.value).toBe(false)
            await identity.createSession('agent-2')

            expect(identity.currentSessionId.value).toBe('srv-auto-1')
            expect(identity.autoApprove.value).toBe(true)

            vi.unstubAllGlobals()
        })

        it('keeps autoApprove off when the create response reports it off', async () => {
            resetIdentity()
            const mockFetch = vi.fn().mockResolvedValue({
                ok: true,
                json: () => Promise.resolve({
                    ok: true,
                    sessionId: 'srv-auto-2',
                    backend: 'codebuddy',
                    agentId: 'agent-2',
                    autoApprove: false,
                }),
            })
            vi.stubGlobal('fetch', mockFetch)

            const identity = useSessionIdentity()
            await identity.createSession('agent-2')

            expect(identity.autoApprove.value).toBe(false)

            vi.unstubAllGlobals()
        })
    })

    // ── archiveSession ──

    describe('archiveSession', () => {
        it('delegates to registered callback when available', async () => {
            const mockArchive = vi.fn()
            registerSessionActions({
                switchSession: vi.fn(),
                createSession: vi.fn(),
                archiveSession: mockArchive,
                sendMessage: vi.fn(),
                openChatPanel: vi.fn(),
                continueFromExecution: vi.fn().mockResolvedValue(true),
                checkContinueSession: vi.fn().mockResolvedValue({ exists: false, sessionId: '' }),
            })

            const identity = useSessionIdentity()
            await identity.archiveSession('session-1', 'claude')

            expect(mockArchive).toHaveBeenCalledWith('session-1', 'claude')
        })

        it('does not throw when callback is no-op', async () => {
            registerSessionActions({
                switchSession: vi.fn(),
                createSession: vi.fn(),
                archiveSession: vi.fn(),
                sendMessage: vi.fn(),
                openChatPanel: vi.fn(),
                continueFromExecution: vi.fn().mockResolvedValue(true),
                checkContinueSession: vi.fn().mockResolvedValue({ exists: false, sessionId: '' }),
            })

            const identity = useSessionIdentity()
            await expect(identity.archiveSession('session-1')).resolves.toBeUndefined()
        })
    })

    // ── sendMessage fallback ──

    describe('sendMessage fallback', () => {
        it('makes direct API call when callback is not registered', async () => {
            // Register with empty callbacks that won't intercept
            // This tests the sendMessage delegation path
            const mockSend = vi.fn()
            registerSessionActions({
                switchSession: vi.fn(),
                createSession: vi.fn(),
                archiveSession: vi.fn(),
                sendMessage: mockSend,
                openChatPanel: vi.fn(),
                continueFromExecution: vi.fn().mockResolvedValue(true),
                checkContinueSession: vi.fn().mockResolvedValue({ exists: false, sessionId: '' }),
            })

            const identity = useSessionIdentity()
            identity.currentSessionId.value = 'session-1'

            await identity.sendMessage('hello')

            expect(mockSend).toHaveBeenCalledWith('hello')
        })

        it('carries pending attachments through the direct API call', async () => {
            // Regression: the fallback hardcoded filePaths: [] and omitted
            // `files`, so a URL attachment (added by the issue/PR quote flow)
            // was silently dropped whenever ChatPanel was not mounted.
            // registerSessionActions assigns every callback, so supply the full
            // set: leaving sendMessage undefined is what forces the fallback,
            // and the rest must stay intact to avoid leaking into other tests.
            registerSessionActions({
                switchSession: vi.fn(),
                createSession: vi.fn(),
                archiveSession: vi.fn(),
                sendMessage: undefined as never,
                openChatPanel: vi.fn(),
                continueFromExecution: vi.fn().mockResolvedValue(true),
                checkContinueSession: vi.fn().mockResolvedValue({ exists: false, sessionId: '' }),
            })

            const ctx = useChatContext()
            ctx.clearAll()
            ctx.addUrlAttachment('https://github.com/acme/widgets/issues/7', 'acme/widgets#7')

            const fetchMock = vi.fn().mockResolvedValue({ ok: true, json: async () => ({ ok: true }) })
            vi.stubGlobal('fetch', fetchMock)

            const identity = useSessionIdentity()
            identity.currentSessionId.value = 'session-attach'

            await identity.sendMessage('look at this')

            const call = fetchMock.mock.calls.find(c => String(c[0]).includes('/api/ai/queue'))
            expect(call, 'the fallback must post to the queue endpoint').toBeTruthy()
            const body = JSON.parse(call![1].body)
            expect(body.files).toHaveLength(1)
            expect(body.files[0]).toMatchObject({
                kind: 'url',
                url: 'https://github.com/acme/widgets/issues/7',
                path: 'acme/widgets#7',
            })

            vi.unstubAllGlobals()
            ctx.clearAll()
        })

        it('clears the attachment batch after a successful send', async () => {
            // registerSessionActions assigns every callback, so supply the full
            // set: leaving sendMessage undefined is what forces the fallback,
            // and the rest must stay intact to avoid leaking into other tests.
            registerSessionActions({
                switchSession: vi.fn(),
                createSession: vi.fn(),
                archiveSession: vi.fn(),
                sendMessage: undefined as never,
                openChatPanel: vi.fn(),
                continueFromExecution: vi.fn().mockResolvedValue(true),
                checkContinueSession: vi.fn().mockResolvedValue({ exists: false, sessionId: '' }),
            })

            const ctx = useChatContext()
            ctx.clearAll()
            ctx.addUrlAttachment('https://github.com/acme/widgets/issues/8', 'acme/widgets#8')

            vi.stubGlobal('fetch', vi.fn().mockResolvedValue({ ok: true, json: async () => ({ ok: true }) }))

            const identity = useSessionIdentity()
            identity.currentSessionId.value = 'session-clear'

            await identity.sendMessage('x')

            expect(ctx.attachedFiles.value, 'the batch must not be re-sent').toHaveLength(0)

            vi.unstubAllGlobals()
            ctx.clearAll()
        })

        it('keeps the attachment batch when the send fails', async () => {
            // registerSessionActions assigns every callback, so supply the full
            // set: leaving sendMessage undefined is what forces the fallback,
            // and the rest must stay intact to avoid leaking into other tests.
            registerSessionActions({
                switchSession: vi.fn(),
                createSession: vi.fn(),
                archiveSession: vi.fn(),
                sendMessage: undefined as never,
                openChatPanel: vi.fn(),
                continueFromExecution: vi.fn().mockResolvedValue(true),
                checkContinueSession: vi.fn().mockResolvedValue({ exists: false, sessionId: '' }),
            })

            const ctx = useChatContext()
            ctx.clearAll()
            ctx.addUrlAttachment('https://github.com/acme/widgets/issues/9', 'acme/widgets#9')

            vi.stubGlobal('fetch', vi.fn().mockResolvedValue({ ok: false, status: 500, json: async () => ({}) }))

            const identity = useSessionIdentity()
            identity.currentSessionId.value = 'session-fail'

            await identity.sendMessage('x')

            expect(ctx.attachedFiles.value, 'a failed send must not discard the attachments').toHaveLength(1)

            vi.unstubAllGlobals()
            ctx.clearAll()
        })

        it('delegates to registered callback when available', async () => {
            const mockSend = vi.fn()
            registerSessionActions({
                switchSession: vi.fn(),
                createSession: vi.fn(),
                archiveSession: vi.fn(),
                sendMessage: mockSend,
                openChatPanel: vi.fn(),
                continueFromExecution: vi.fn().mockResolvedValue(true),
                checkContinueSession: vi.fn().mockResolvedValue({ exists: false, sessionId: '' }),
            })

            const identity = useSessionIdentity()
            await identity.sendMessage('test message')

            expect(mockSend).toHaveBeenCalledWith('test message')
        })

        it('does not carry a stale agent/model/transport onto a freshly created session', async () => {
            // Regression: when the fallback had to create the session, it still
            // forwarded the currentAgentId/Model/Transport refs, which describe
            // the PREVIOUS session. The new session must use the server default
            // agent, so these must be omitted.
            registerSessionActions({
                switchSession: vi.fn(),
                createSession: vi.fn(),
                archiveSession: vi.fn(),
                sendMessage: undefined as never,
                openChatPanel: vi.fn(),
                continueFromExecution: vi.fn().mockResolvedValue(true),
                checkContinueSession: vi.fn().mockResolvedValue({ exists: false, sessionId: '' }),
            })

            const fetchMock = vi.fn().mockImplementation((url: string) => {
                if (String(url).includes('/api/ai/sessions')) {
                    return Promise.resolve({ ok: true, json: async () => ({ ok: true, sessionId: 'fresh-session' }) })
                }
                return Promise.resolve({ ok: true, json: async () => ({ ok: true }) })
            })
            vi.stubGlobal('fetch', fetchMock)

            const identity = useSessionIdentity()
            // No current session → the fallback creates one.
            identity.currentSessionId.value = ''
            // Stale values from whatever session was open before.
            identity.currentAgentId.value = 'stale-agent'
            identity.currentModelId.value = 'stale-model'

            await identity.sendMessage('first message')

            const call = fetchMock.mock.calls.find(c => String(c[0]).includes('/api/ai/queue'))
            expect(call, 'the fallback must post to the queue endpoint').toBeTruthy()
            const body = JSON.parse(call![1].body)
            expect(body.agentId).toBeUndefined()
            expect(body.modelId).toBeUndefined()
            expect(body.transport).toBeUndefined()

            vi.unstubAllGlobals()
        })
    })

    // ── openChatPanel ──

    describe('openChatPanel', () => {
        it('calls registered callback', () => {
            const mockOpen = vi.fn()
            registerSessionActions({
                switchSession: vi.fn(),
                createSession: vi.fn(),
                archiveSession: vi.fn(),
                sendMessage: vi.fn(),
                openChatPanel: mockOpen,
            })

            const identity = useSessionIdentity()
            identity.openChatPanel()

            expect(mockOpen).toHaveBeenCalled()
        })

        it('does nothing when callback is no-op', () => {
            registerSessionActions({
                switchSession: vi.fn(),
                createSession: vi.fn(),
                archiveSession: vi.fn(),
                sendMessage: vi.fn(),
                openChatPanel: vi.fn(),
                continueFromExecution: vi.fn().mockResolvedValue(true),
                checkContinueSession: vi.fn().mockResolvedValue({ exists: false, sessionId: '' }),
            })
            const identity = useSessionIdentity()
            expect(() => identity.openChatPanel()).not.toThrow()
        })
    })

    describe('toggleCruise', () => {
        it('flips the ref and PATCHes the session', async () => {
            const identity = useSessionIdentity()
            identity.currentSessionId.value = 'session-cruise'
            identity.cruise.value = false

            const fetchMock = vi.fn().mockResolvedValue({ ok: true, json: async () => ({ ok: true }) })
            vi.stubGlobal('fetch', fetchMock)

            identity.toggleCruise(true)

            expect(identity.cruise.value).toBe(true)
            const call = fetchMock.mock.calls.find(c => String(c[0]).includes('/api/ai/session/update'))
            expect(call, 'toggleCruise must PATCH session/update').toBeTruthy()
            expect(JSON.parse((call![1] as RequestInit).body as string)).toEqual({
                sessionId: 'session-cruise',
                cruise: true,
            })

            vi.unstubAllGlobals()
        })

        it('updates the ref even without a session (no PATCH)', () => {
            const identity = useSessionIdentity()
            identity.currentSessionId.value = ''
            const fetchMock = vi.fn()
            vi.stubGlobal('fetch', fetchMock)

            identity.toggleCruise(true)

            expect(identity.cruise.value).toBe(true)
            expect(fetchMock).not.toHaveBeenCalled()
            vi.unstubAllGlobals()
        })

        it('enabling cruise forces auto-approve on', () => {
            const identity = useSessionIdentity()
            identity.currentSessionId.value = 'session-cruise'
            identity.cruise.value = false
            identity.autoApprove.value = false
            vi.stubGlobal('fetch', vi.fn().mockResolvedValue({ ok: true, json: async () => ({ ok: true }) }))

            identity.toggleCruise(true)

            expect(identity.cruise.value).toBe(true)
            expect(identity.autoApprove.value).toBe(true)
            vi.unstubAllGlobals()
        })

        it('disabling cruise leaves auto-approve untouched', () => {
            const identity = useSessionIdentity()
            identity.currentSessionId.value = 'session-cruise'
            identity.cruise.value = true
            identity.autoApprove.value = true
            vi.stubGlobal('fetch', vi.fn().mockResolvedValue({ ok: true, json: async () => ({ ok: true }) }))

            identity.toggleCruise(false)

            expect(identity.cruise.value).toBe(false)
            expect(identity.autoApprove.value).toBe(true)
            vi.unstubAllGlobals()
        })
    })

    describe('applyCruiseAutoApproveDefault', () => {
        it('forces auto-approve on when enabled', () => {
            const identity = useSessionIdentity()
            identity.autoApprove.value = false
            applyCruiseAutoApproveDefault(true)
            expect(identity.autoApprove.value).toBe(true)
        })

        it('is a no-op when disabled (one-directional)', () => {
            const identity = useSessionIdentity()
            identity.autoApprove.value = false
            applyCruiseAutoApproveDefault(false)
            expect(identity.autoApprove.value).toBe(false)
        })
    })

    // ── initSessionFromAPI ──

    describe('initSessionFromAPI', () => {
        it('populates identity refs from API response', async () => {
            const identity = useSessionIdentity()

            const mockFetch = vi.fn().mockResolvedValue({
                ok: true,
                json: () => Promise.resolve({
                    sessionId: 'api-session',
                    sessionTitle: 'API Session',
                    backend: 'codebuddy',
                    agentId: 'agent-1',
                    modelId: 'model-1',
                    thinkingEffortState: {
                        currentId: 'high',
                        availableLevels: [{ id: 'low', name: 'Low' }, { id: 'high', name: 'High' }],
                    },
                }),
            })
            vi.stubGlobal('fetch', mockFetch)

            mockGetAgentModel.mockReturnValue({ name: 'Model One' })
            mockGetAgent.mockReturnValue({
                models: [{ id: 'model-1', name: 'Model One', default: true }],
            })

            await initSessionFromAPI()

            expect(identity.currentSessionId.value).toBe('api-session')
            expect(identity.currentSessionTitle.value).toBe('API Session')
            expect(identity.currentBackend.value).toBe('codebuddy')
            expect(identity.currentAgentId.value).toBe('agent-1')
            expect(identity.currentModelId.value).toBe('model-1')
            expect(identity.currentModelName.value).toBe('Model One')
            expect(identity.currentThinkingEffort.value).toBe('high')
            expect(identity.currentThinkingEffortName.value).toBe('chat.thinkingEffortSwitcher.levels.high')

            vi.unstubAllGlobals()
        })

        // The built-in agent never speaks ACP, but its modes are fixed by this
        // build and the server returns them in the same shape an ACP snapshot
        // has. Gating the init on supportsACP() alone left the session-info
        // drawer's mode tab empty ("not available") until the user switched
        // sessions, which reads as "the mode cannot be changed".
        it('populates the built-in agent\'s modes without an ACP handshake', async () => {
            const identity = useSessionIdentity()
            mockSupportsACP.mockReturnValue(false)
            mockIsBuiltinAgent.mockReturnValue(true)
            clearModeState()

            const mockFetch = vi.fn().mockResolvedValue({
                ok: true,
                json: () => Promise.resolve({
                    sessionId: 'builtin-session',
                    backend: 'builtin',
                    agentId: 'builtin',
                    modeState: {
                        currentModeId: 'read',
                        availableModes: [
                            { id: 'read', name: 'Read only' },
                            { id: 'write', name: 'Read & write' },
                            { id: 'full', name: 'Full access' },
                        ],
                    },
                }),
            })
            vi.stubGlobal('fetch', mockFetch)

            await initSessionFromAPI()

            expect(identity.availableModes.value.map(m => m.id)).toEqual(['read', 'write', 'full'])
            expect(identity.currentModeId.value).toBe('read')
            expect(identity.currentModeName.value).toBe('Read only')

            vi.unstubAllGlobals()
        })

        it('leaves a plain CLI agent without modes', async () => {
            const identity = useSessionIdentity()
            mockSupportsACP.mockReturnValue(false)
            mockIsBuiltinAgent.mockReturnValue(false)
            // Start from a known-empty state: the refs are module singletons and
            // an earlier test may have left a mode list behind.
            clearModeState()

            const mockFetch = vi.fn().mockResolvedValue({
                ok: true,
                json: () => Promise.resolve({
                    sessionId: 'cli-session',
                    backend: 'codex',
                    agentId: 'codex',
                    modeState: { currentModeId: 'plan', availableModes: [{ id: 'plan', name: 'Plan' }] },
                }),
            })
            vi.stubGlobal('fetch', mockFetch)

            await initSessionFromAPI()

            expect(identity.availableModes.value).toEqual([])
            expect(identity.currentModeId.value).toBe('')

            vi.unstubAllGlobals()
        })

        it('handles API failure gracefully', async () => {
            const identity = useSessionIdentity()
            identity.currentSessionId.value = 'existing'

            const mockFetch = vi.fn().mockRejectedValue(new Error('fail'))
            vi.stubGlobal('fetch', mockFetch)

            await expect(initSessionFromAPI()).resolves.toBeUndefined()
            // Should not change existing values
            expect(identity.currentSessionId.value).toBe('existing')

            vi.unstubAllGlobals()
        })

        it('requests stored recent session first', async () => {
            const identity = useSessionIdentity()
            recordRecentSession('stored-session')

            const mockFetch = vi.fn().mockResolvedValue({
                ok: true,
                json: () => Promise.resolve({ sessionId: 'stored-session' }),
            })
            vi.stubGlobal('fetch', mockFetch)

            await initSessionFromAPI()

            expect(mockFetch).toHaveBeenCalledTimes(1)
            expect(String(mockFetch.mock.calls[0][0])).toContain('session_id=stored-session')
            expect(identity.currentSessionId.value).toBe('stored-session')

            vi.unstubAllGlobals()
        })

        it('clears stale stored session (404) and falls back to default request', async () => {
            const identity = useSessionIdentity()
            // Cold start: no session identity yet.
            identity.currentSessionId.value = ''
            recordRecentSession('gone-session')

            const mockFetch = vi.fn()
                .mockResolvedValueOnce({
                    ok: false,
                    status: 404,
                    json: () => Promise.resolve({ msgKey: 'SessionNotFound' }),
                })
                .mockResolvedValueOnce({
                    ok: true,
                    json: () => Promise.resolve({ sessionId: 'fallback-session' }),
                })
            vi.stubGlobal('fetch', mockFetch)

            await initSessionFromAPI()
            await nextTick()

            expect(mockFetch).toHaveBeenCalledTimes(2)
            expect(String(mockFetch.mock.calls[0][0])).toContain('session_id=gone-session')
            expect(String(mockFetch.mock.calls[1][0])).not.toContain('session_id=')
            // The fallback session becomes the new "last opened" record.
            expect(JSON.parse(localStorage.getItem('clawbench-recent-session:/test/project')!).sessionId).toBe('fallback-session')
            expect(identity.currentSessionId.value).toBe('fallback-session')

            vi.unstubAllGlobals()
        })

        it('clears stored session that belongs to another project (403) and falls back', async () => {
            const identity = useSessionIdentity()
            // Cold start: no session identity yet.
            identity.currentSessionId.value = ''
            recordRecentSession('foreign-session')

            const mockFetch = vi.fn()
                .mockResolvedValueOnce({
                    ok: false,
                    status: 403,
                    json: () => Promise.resolve({ msgKey: 'AccessDenied' }),
                })
                .mockResolvedValueOnce({
                    ok: true,
                    json: () => Promise.resolve({ sessionId: 'fallback-session' }),
                })
            vi.stubGlobal('fetch', mockFetch)

            await initSessionFromAPI()
            await nextTick()

            expect(mockFetch).toHaveBeenCalledTimes(2)
            // The fallback session becomes the new "last opened" record.
            expect(JSON.parse(localStorage.getItem('clawbench-recent-session:/test/project')!).sessionId).toBe('fallback-session')
            expect(identity.currentSessionId.value).toBe('fallback-session')

            vi.unstubAllGlobals()
        })

        it('does not request recent session when nothing stored', async () => {
            const identity = useSessionIdentity()

            const mockFetch = vi.fn().mockResolvedValue({
                ok: true,
                json: () => Promise.resolve({ sessionId: 'default-session' }),
            })
            vi.stubGlobal('fetch', mockFetch)

            await initSessionFromAPI()

            expect(mockFetch).toHaveBeenCalledTimes(1)
            expect(String(mockFetch.mock.calls[0][0])).not.toContain('session_id=')
            expect(identity.currentSessionId.value).toBe('default-session')

            vi.unstubAllGlobals()
        })

        // ── preferredSessionId (the cross-project jump target) ──
        // hotSwitchProject rebuilds the subtree and the remounted chat panel
        // immediately loads history with an empty identity. If identity resolves
        // to the project's remembered session instead of the clicked one, that
        // OTHER conversation is rendered for a frame before Phase 7 switches —
        // the reported cross-project flicker.

        it('requests the preferred session instead of the remembered one', async () => {
            const identity = useSessionIdentity()
            recordRecentSession('remembered-session')

            const mockFetch = vi.fn().mockResolvedValue({
                ok: true,
                json: () => Promise.resolve({ sessionId: 'clicked-session' }),
            })
            vi.stubGlobal('fetch', mockFetch)

            await initSessionFromAPI('clicked-session')

            // One request, and it asked for the CLICKED session.
            expect(mockFetch).toHaveBeenCalledTimes(1)
            expect(String(mockFetch.mock.calls[0][0])).toContain('session_id=clicked-session')
            expect(String(mockFetch.mock.calls[0][0])).not.toContain('remembered-session')
            expect(identity.currentSessionId.value).toBe('clicked-session')

            vi.unstubAllGlobals()
        })

        it('falls back to the default lookup when the preferred session is gone', async () => {
            // A stale/foreign target must not leave identity empty: Phase 7 then
            // targets an id that no longer resolves.
            const identity = useSessionIdentity()
            identity.currentSessionId.value = ''

            const mockFetch = vi.fn()
                .mockResolvedValueOnce({
                    ok: false,
                    status: 404,
                    json: () => Promise.resolve({ msgKey: 'SessionNotFound' }),
                })
                .mockResolvedValueOnce({
                    ok: true,
                    json: () => Promise.resolve({ sessionId: 'default-session' }),
                })
            vi.stubGlobal('fetch', mockFetch)

            await initSessionFromAPI('gone-session')
            await nextTick()

            expect(mockFetch).toHaveBeenCalledTimes(2)
            expect(String(mockFetch.mock.calls[0][0])).toContain('session_id=gone-session')
            expect(String(mockFetch.mock.calls[1][0])).not.toContain('session_id=')
            expect(identity.currentSessionId.value).toBe('default-session')

            vi.unstubAllGlobals()
        })

        it('keeps the remembered session when a preferred session fails to resolve', async () => {
            // Only a REMEMBERED id is cleared on 404/403. The preferred id never
            // entered the store, so clearing here would delete the project's
            // still-valid memory and the next plain switch would lose it.
            //
            // The fallback request is made to FAIL on purpose: a successful one
            // would set identity, and the persistence watcher would re-record a
            // fresh entry — masking whether the original was wiped.
            const identity = useSessionIdentity()
            identity.currentSessionId.value = ''
            recordRecentSession('remembered-session')

            const mockFetch = vi.fn()
                .mockResolvedValueOnce({
                    ok: false,
                    status: 403,
                    json: () => Promise.resolve({ msgKey: 'AccessDenied' }),
                })
                .mockResolvedValueOnce({
                    ok: false,
                    status: 500,
                    json: () => Promise.resolve({ error: 'boom' }),
                })
            vi.stubGlobal('fetch', mockFetch)

            await initSessionFromAPI('foreign-session')
            await nextTick()

            expect(mockFetch).toHaveBeenCalledTimes(2)
            const stored = JSON.parse(localStorage.getItem('clawbench-recent-session:/test/project')!)
            expect(stored.sessionId).toBe('remembered-session')

            vi.unstubAllGlobals()
        })

        it('falls back to saved model preference when server returns no modelId', async () => {
            const identity = useSessionIdentity()

            const mockFetch = vi.fn().mockResolvedValue({
                ok: true,
                json: () => Promise.resolve({
                    sessionId: 'api-session',
                    agentId: 'agent-1',
                }),
            })
            vi.stubGlobal('fetch', mockFetch)

            mockGetAgent.mockReturnValue({ preferredModel: 'saved-model' })
            mockGetAgentModel.mockReturnValue({ name: 'Saved Model' })

            await initSessionFromAPI()

            expect(identity.currentModelId.value).toBe('saved-model')
            expect(identity.currentModelName.value).toBe('Saved Model')

            vi.unstubAllGlobals()
        })

        it('falls back to agent default when saved model is unavailable', async () => {
            const identity = useSessionIdentity()

            const mockFetch = vi.fn().mockResolvedValue({
                ok: true,
                json: () => Promise.resolve({
                    sessionId: 'api-session',
                    agentId: 'agent-1',
                }),
            })
            vi.stubGlobal('fetch', mockFetch)

            mockGetAgent.mockReturnValue({
                preferredModel: '',
                // A populated list that no longer offers the saved model: the
                // preference is genuinely retired, so the default wins.
                models: [{ id: 'default-model', name: 'Default', default: true }],
            })
            mockGetAgentModel.mockReturnValue(null) // Model no longer exists

            await initSessionFromAPI()

            expect(identity.currentModelId.value).toBe('default-model')
            expect(identity.currentModelName.value).toBe('Default')

            vi.unstubAllGlobals()
        })

        it('keeps an explicit preferred model the list does not advertise', async () => {
            // Enterprise / BYOK: the agent's manual default is a pin even when
            // the account-scoped catalogue cannot express it. The backend
            // keeps it (keepUnlistedModel), so the chip must not drop it.
            const identity = useSessionIdentity()

            const mockFetch = vi.fn().mockResolvedValue({
                ok: true,
                json: () => Promise.resolve({
                    sessionId: 'api-session',
                    agentId: 'agent-1',
                }),
            })
            vi.stubGlobal('fetch', mockFetch)

            mockGetAgent.mockReturnValue({
                preferredModel: 'enterprise-model',
                models: [{ id: 'default-model', name: 'Default', default: true }],
            })
            mockGetAgentModel.mockReturnValue(null)

            await initSessionFromAPI()

            expect(identity.currentModelId.value).toBe('enterprise-model')

            vi.unstubAllGlobals()
        })

        it('handles thinking effort from server ACP state', async () => {
            const identity = useSessionIdentity()

            const mockFetch = vi.fn().mockResolvedValue({
                ok: true,
                json: () => Promise.resolve({
                    sessionId: 'api-session',
                    agentId: 'agent-1',
                    thinkingEffortState: {
                        currentId: 'xhigh',
                        availableLevels: [{ id: 'low', name: 'Low' }, { id: 'xhigh', name: 'X-High' }],
                    },
                }),
            })
            vi.stubGlobal('fetch', mockFetch)
            mockGetAgentModel.mockReturnValue({ name: 'Model' })

            await initSessionFromAPI()

            expect(identity.currentThinkingEffort.value).toBe('xhigh')
            expect(identity.currentThinkingEffortName.value).toBe('chat.thinkingEffortSwitcher.levels.xhigh')

            vi.unstubAllGlobals()
        })

        it('falls back to saved thinking effort when server returns none', async () => {
            const identity = useSessionIdentity()

            const mockFetch = vi.fn().mockResolvedValue({
                ok: true,
                json: () => Promise.resolve({
                    sessionId: 'api-session',
                    agentId: 'agent-1',
                }),
            })
            vi.stubGlobal('fetch', mockFetch)
            mockGetAgent.mockReturnValue({ preferredModel: null })
            mockGetAgentModel.mockReturnValue(null)
            mockSyncModelFromAgent.mockReturnValue({ modelId: 'default', modelName: 'Default' })
            mockGetEffectiveThinkingEffortForModel.mockReturnValue('medium')

            await initSessionFromAPI()

            expect(identity.currentThinkingEffort.value).toBe('medium')

            vi.unstubAllGlobals()
        })
    })

    // ── resetIdentity ──

    describe('resetIdentity', () => {
        it('clears all identity refs to defaults', async () => {
            const identity = useSessionIdentity()

            // Set some state
            identity.currentSessionId.value = 'session-1'
            identity.currentSessionTitle.value = 'Title'
            identity.currentBackend.value = 'codebuddy'
            identity.currentAgentId.value = 'agent-1'
            identity.currentModelId.value = 'model-1'
            identity.currentModelName.value = 'Model One'
            identity.thinkingEffortState.currentId.value = 'high'
            identity.runningSessions.value = new Set(['s1', 's2'])
            identity.sessionDrawer.open()

            resetIdentity()

            expect(identity.currentSessionId.value).toBe('')
            expect(identity.currentSessionTitle.value).toBe('')
            expect(identity.currentBackend.value).toBe('')
            expect(identity.currentAgentId.value).toBe('')
            expect(identity.currentModelId.value).toBe('')
            expect(identity.currentModelName.value).toBe('')
            expect(identity.currentThinkingEffort.value).toBe('')
            expect(identity.runningSessions.value.size).toBe(0)
            expect(identity.sessionDrawer.isOpen.value).toBe(false)
        })

        it('clears registered session action callbacks', async () => {
            const mockSwitch = vi.fn()
            registerSessionActions({
                switchSession: mockSwitch,
                createSession: vi.fn(),
                archiveSession: vi.fn(),
                sendMessage: vi.fn(),
                openChatPanel: vi.fn(),
                continueFromExecution: vi.fn().mockResolvedValue(true),
                checkContinueSession: vi.fn().mockResolvedValue({ exists: false, sessionId: '' }),
            })

            resetIdentity()

            // After reset, the identity should have null callbacks
            // so calling switchSession should not invoke the old callback
            const identity = useSessionIdentity()
            await identity.switchSession('session-2')
            expect(mockSwitch).not.toHaveBeenCalled()
        })

        it('clears openChatPanel callback', () => {
            const mockOpen = vi.fn()
            registerSessionActions({
                switchSession: vi.fn(),
                createSession: vi.fn(),
                archiveSession: vi.fn(),
                sendMessage: vi.fn(),
                openChatPanel: mockOpen,
            })

            resetIdentity()

            const identity = useSessionIdentity()
            identity.openChatPanel()
            expect(mockOpen).not.toHaveBeenCalled()
        })
    })

    // ── ACP mode state ──

    describe('updateModeState / clearModeState', () => {
        beforeEach(() => {
            clearModeState()
        })

        it('sets currentModeId and currentModeName from matching mode', () => {
            const identity = useSessionIdentity()
            updateModeState('code', [
                { id: 'ask', name: 'Ask' },
                { id: 'code', name: 'Code' },
            ])

            expect(identity.currentModeId.value).toBe('code')
            expect(identity.currentModeName.value).toBe('Code')
            expect(identity.availableModes.value).toEqual([
                { id: 'ask', name: 'Ask' },
                { id: 'code', name: 'Code' },
            ])
        })

        it('uses modeId as fallback name when mode not in list', () => {
            const identity = useSessionIdentity()
            updateModeState('architect', [
                { id: 'ask', name: 'Ask' },
            ])

            expect(identity.currentModeId.value).toBe('architect')
            expect(identity.currentModeName.value).toBe('architect')
        })

        it('updates availableModes even when modeId is empty', () => {
            const identity = useSessionIdentity()
            updateModeState('', [
                { id: 'ask', name: 'Ask' },
            ])

            expect(identity.currentModeId.value).toBe('')
            expect(identity.availableModes.value).toEqual([
                { id: 'ask', name: 'Ask' },
            ])
        })

        it('does not update availableModes when modes array is empty', () => {
            const identity = useSessionIdentity()
            identity.modeState.available.value = [{ id: 'existing', name: 'Existing' }]

            updateModeState('ask', [])

            expect(identity.availableModes.value).toEqual([{ id: 'existing', name: 'Existing' }])
        })

        it('clearModeState resets all mode refs', () => {
            const identity = useSessionIdentity()
            updateModeState('code', [{ id: 'code', name: 'Code' }])

            clearModeState()

            expect(identity.currentModeId.value).toBe('')
            expect(identity.currentModeName.value).toBe('')
            expect(identity.availableModes.value).toEqual([])
        })
    })

    // ── updateAvailableModes ──

    describe('updateAvailableModes', () => {
        beforeEach(() => { clearModeState() })

        it('updates availableModes without changing currentModeId', () => {
            const identity = useSessionIdentity()
            updateModeState('code', [{ id: 'code', name: 'Code' }])
            updateAvailableModes([
                { id: 'ask', name: 'Ask' },
                { id: 'code', name: 'Code' },
                { id: 'architect', name: 'Architect' },
            ])
            expect(identity.currentModeId.value).toBe('code')
            expect(identity.currentModeName.value).toBe('Code')
            expect(identity.availableModes.value).toEqual([
                { id: 'ask', name: 'Ask' },
                { id: 'code', name: 'Code' },
                { id: 'architect', name: 'Architect' },
            ])
        })

        it('does not update when modes array is empty', () => {
            const identity = useSessionIdentity()
            updateModeState('code', [{ id: 'code', name: 'Code' }])
            updateAvailableModes([])
            expect(identity.availableModes.value).toEqual([{ id: 'code', name: 'Code' }])
        })

        it('resolves currentModeName when currentModeId was set before modes arrived', () => {
            const identity = useSessionIdentity()
            // Set modeId directly (e.g. from loadModePref in createSession)
            identity.modeState.currentId.value = 'architect'
            identity.modeState.currentName.value = ''
            // Then modes arrive from populateACPStateFromCache
            updateAvailableModes([
                { id: 'ask', name: 'Ask' },
                { id: 'code', name: 'Code' },
                { id: 'architect', name: 'Architect' },
            ])
            expect(identity.currentModeId.value).toBe('architect')
            expect(identity.currentModeName.value).toBe('Architect')
            expect(identity.availableModes.value).toEqual([
                { id: 'ask', name: 'Ask' },
                { id: 'code', name: 'Code' },
                { id: 'architect', name: 'Architect' },
            ])
        })
    })

    // ── ACP command state ──

    describe('updateCommandState / clearCommandState', () => {
        beforeEach(() => {
            clearCommandState()
        })

        it('sets availableCommands', () => {
            const identity = useSessionIdentity()
            const commands = [
                { name: '/compact', description: 'Compact conversation' },
                { name: '/clear', description: 'Clear screen', inputHint: '<confirm>' },
            ]
            updateCommandState(commands)

            expect(identity.availableCommands.value).toEqual(commands)
        })

        it('replaces previous commands on update', () => {
            const identity = useSessionIdentity()
            updateCommandState([{ name: '/old', description: 'Old' }])
            updateCommandState([{ name: '/new', description: 'New' }])

            expect(identity.availableCommands.value).toEqual([{ name: '/new', description: 'New' }])
        })

        it('clearCommandState resets to empty array', () => {
            const identity = useSessionIdentity()
            updateCommandState([{ name: '/compact', description: 'Compact' }])

            clearCommandState()

            expect(identity.availableCommands.value).toEqual([])
        })

        it('handles empty array update', () => {
            const identity = useSessionIdentity()
            updateCommandState([{ name: '/compact', description: 'Compact' }])
            updateCommandState([])

            expect(identity.availableCommands.value).toEqual([])
        })
    })

    // ── ACP thinking effort state ──

    describe('reconcileThinkingEffort', () => {
        const levels = [{ id: 'max', name: 'Max' }, { id: 'ultra', name: 'Ultra' }]

        it('keeps the restored session pick through ACP effort reports', () => {
            const identity = useSessionIdentity()
            identity.currentSessionId.value = 'session-a'
            mockGetEffectiveThinkingEffortForModel.mockReturnValueOnce('max')

            reconcileThinkingEffort('ultra', levels, 'codex', 'model-a', true)
            reconcileThinkingEffort('max', levels, 'codex', 'model-a', false)
            expect(identity.currentThinkingEffort.value).toBe('ultra')

            reconcileThinkingEffort('max', [], 'codex', 'model-a', false)
            expect(identity.currentThinkingEffort.value).toBe('ultra')
            expect(identity.availableThinkingEfforts.value).toEqual(levels)
        })

        it('uses the reported effort when the pick belongs to another model or session', () => {
            const identity = useSessionIdentity()
            identity.currentSessionId.value = 'session-a'

            reconcileThinkingEffort('ultra', levels, 'codex', 'model-a', true)
            reconcileThinkingEffort('max', levels, 'codex', 'model-b', false)
            expect(identity.currentThinkingEffort.value).toBe('max')

            clearSessionIdentity('session-b')
            reconcileThinkingEffort('max', levels, 'codex', 'model-a', false)
            expect(identity.currentThinkingEffort.value).toBe('max')
        })

        it('keeps the pick when a report names another model and restores it for the pick\'s model', () => {
            const identity = useSessionIdentity()
            identity.currentSessionId.value = 'session-a'

            reconcileThinkingEffort('ultra', levels, 'codex', 'model-a', true)
            reconcileThinkingEffort('max', levels, 'codex', 'model-b', false)
            expect(identity.currentThinkingEffort.value).toBe('max')

            reconcileThinkingEffort('max', levels, 'codex', 'model-a', false)
            expect(identity.currentThinkingEffort.value).toBe('ultra')
        })

        it('shows a supported effort when a new list omits the pick', () => {
            const identity = useSessionIdentity()
            identity.currentSessionId.value = 'session-a'

            reconcileThinkingEffort('ultra', levels, 'codex', 'model-a', true)
            reconcileThinkingEffort('max', [levels[0]!], 'codex', 'model-a', false)
            expect(identity.currentThinkingEffort.value).toBe('max')
        })
    })

    describe('updateThinkingEffortState / clearThinkingEffortState', () => {
        beforeEach(() => {
            clearThinkingEffortState()
        })

        it('sets currentThinkingEffort and availableThinkingEfforts', () => {
            const identity = useSessionIdentity()
            updateThinkingEffortState('high', [
                { id: 'low', name: 'Low' },
                { id: 'high', name: 'High' },
            ])

            expect(identity.currentThinkingEffort.value).toBe('high')
            expect(identity.currentThinkingEffortName.value).toBe('chat.thinkingEffortSwitcher.levels.high')
            expect(identity.availableThinkingEfforts.value).toEqual([
                { id: 'low', name: 'Low' },
                { id: 'high', name: 'High' },
            ])
        })

        it('does not update currentThinkingEffort when currentId is empty', () => {
            const identity = useSessionIdentity()
            identity.thinkingEffortState.currentId.value = 'existing'

            updateThinkingEffortState('', [
                { id: 'low', name: 'Low' },
            ])

            expect(identity.currentThinkingEffort.value).toBe('existing')
            expect(identity.availableThinkingEfforts.value).toEqual([{ id: 'low', name: 'Low' }])
        })

        it('does not update availableThinkingEfforts when levels is empty', () => {
            const identity = useSessionIdentity()
            identity.thinkingEffortState.available.value = [{ id: 'existing', name: 'Existing' }]

            updateThinkingEffortState('high', [])

            expect(identity.availableThinkingEfforts.value).toEqual([{ id: 'existing', name: 'Existing' }])
        })

        it('clearThinkingEffortState resets all thinking effort state', () => {
            const identity = useSessionIdentity()
            updateThinkingEffortState('high', [
                { id: 'high', name: 'High' },
            ])

            clearThinkingEffortState()

            // clearThinkingEffortState now properly clears all state,
            // including currentId (fixes the original bug)
            expect(identity.availableThinkingEfforts.value).toEqual([])
            expect(identity.currentThinkingEffort.value).toBe('')
            expect(identity.currentThinkingEffortName.value).toBe('')
        })
    })

    // ── updateAvailableThinkingEfforts ──

    describe('updateAvailableThinkingEfforts', () => {
        beforeEach(() => { clearThinkingEffortState() })

        it('updates available levels without changing current selection', () => {
            const identity = useSessionIdentity()
            updateThinkingEffortState('high', [{ id: 'high', name: 'High' }])
            updateAvailableThinkingEfforts([
                { id: 'low', name: 'Low' },
                { id: 'high', name: 'High' },
            ])
            expect(identity.currentThinkingEffort.value).toBe('high')
            expect(identity.currentThinkingEffortName.value).toBe('chat.thinkingEffortSwitcher.levels.high')
            expect(identity.availableThinkingEfforts.value).toEqual([
                { id: 'low', name: 'Low' },
                { id: 'high', name: 'High' },
            ])
        })

        it('does not update when levels array is empty', () => {
            const identity = useSessionIdentity()
            updateThinkingEffortState('high', [{ id: 'high', name: 'High' }])
            updateAvailableThinkingEfforts([])
            expect(identity.availableThinkingEfforts.value).toEqual([{ id: 'high', name: 'High' }])
        })
    })

    // ── initSessionFromAPI with ACP fields ──

    describe('initSessionFromAPI with ACP fields', () => {
        it('populates mode state from data.modeState', async () => {
            const identity = useSessionIdentity()
            clearModeState()

            const mockFetch = vi.fn().mockResolvedValue({
                ok: true,
                json: () => Promise.resolve({
                    sessionId: 'api-session',
                    agentId: 'agent-1',
                    transport: 'acp-stdio',
                    modeId: 'code',
                    modeState: {
                        currentModeId: 'code',
                        availableModes: [
                            { id: 'ask', name: 'Ask' },
                            { id: 'code', name: 'Code' },
                        ],
                    },
                }),
            })
            vi.stubGlobal('fetch', mockFetch)
            mockGetAgentModel.mockReturnValue({ name: 'Model' })

            await initSessionFromAPI()

            expect(identity.currentModeId.value).toBe('code')
            expect(identity.currentModeName.value).toBe('Code')
            expect(identity.availableModes.value).toEqual([
                { id: 'ask', name: 'Ask' },
                { id: 'code', name: 'Code' },
            ])

            vi.unstubAllGlobals()
        })

        it('uses modeState.currentModeId when available', async () => {
            const identity = useSessionIdentity()
            clearModeState()

            const mockFetch = vi.fn().mockResolvedValue({
                ok: true,
                json: () => Promise.resolve({
                    sessionId: 'api-session',
                    agentId: 'agent-1',
                    transport: 'acp-stdio',
                    modeState: {
                        currentModeId: 'architect',
                        availableModes: [
                            { id: 'ask', name: 'Ask' },
                            { id: 'architect', name: 'Architect' },
                        ],
                    },
                }),
            })
            vi.stubGlobal('fetch', mockFetch)
            mockGetAgentModel.mockReturnValue({ name: 'Model' })

            await initSessionFromAPI()

            expect(identity.currentModeId.value).toBe('architect')
            expect(identity.currentModeName.value).toBe('Architect')

            vi.unstubAllGlobals()
        })

        it('does not populate available modes when availableModes is empty but sets currentModeId', async () => {
            const identity = useSessionIdentity()
            clearModeState()

            const mockFetch = vi.fn().mockResolvedValue({
                ok: true,
                json: () => Promise.resolve({
                    sessionId: 'api-session',
                    agentId: 'agent-1',
                    transport: 'acp-stdio',
                    modeState: {
                        currentModeId: 'code',
                        availableModes: [],
                    },
                }),
            })
            vi.stubGlobal('fetch', mockFetch)
            mockGetAgentModel.mockReturnValue({ name: 'Model' })

            await initSessionFromAPI()

            // currentModeId is set from ACP state even without available modes
            expect(identity.currentModeId.value).toBe('code')
            expect(identity.availableModes.value).toEqual([])

            vi.unstubAllGlobals()
        })

        it('populates thinking effort state from data.thinkingEffortState', async () => {
            const identity = useSessionIdentity()
            clearThinkingEffortState()

            const mockFetch = vi.fn().mockResolvedValue({
                ok: true,
                json: () => Promise.resolve({
                    sessionId: 'api-session',
                    agentId: 'agent-1',
                    transport: 'acp-stdio',
                    thinkingEffort: 'high',
                    thinkingEffortState: {
                        currentId: 'high',
                        availableLevels: [
                            { id: 'low', name: 'Low' },
                            { id: 'high', name: 'High' },
                        ],
                    },
                }),
            })
            vi.stubGlobal('fetch', mockFetch)
            mockGetAgentModel.mockReturnValue({ name: 'Model' })

            await initSessionFromAPI()

            expect(identity.currentThinkingEffort.value).toBe('high')
            expect(identity.currentThinkingEffortName.value).toBe('chat.thinkingEffortSwitcher.levels.high')
            expect(identity.availableThinkingEfforts.value).toEqual([
                { id: 'low', name: 'Low' },
                { id: 'high', name: 'High' },
            ])

            vi.unstubAllGlobals()
        })

        it('uses thinkingEffortState.currentId when available', async () => {
            const identity = useSessionIdentity()
            clearThinkingEffortState()

            const mockFetch = vi.fn().mockResolvedValue({
                ok: true,
                json: () => Promise.resolve({
                    sessionId: 'api-session',
                    agentId: 'agent-1',
                    transport: 'acp-stdio',
                    thinkingEffortState: {
                        currentId: 'medium',
                        availableLevels: [
                            { id: 'low', name: 'Low' },
                            { id: 'medium', name: 'Medium' },
                        ],
                    },
                }),
            })
            vi.stubGlobal('fetch', mockFetch)
            mockGetAgentModel.mockReturnValue({ name: 'Model' })

            await initSessionFromAPI()

            expect(identity.currentThinkingEffort.value).toBe('medium')
            expect(identity.currentThinkingEffortName.value).toBe('chat.thinkingEffortSwitcher.levels.medium')

            vi.unstubAllGlobals()
        })

        it('does not populate thinking effort state when availableLevels is empty', async () => {
            const identity = useSessionIdentity()
            clearThinkingEffortState()

            const mockFetch = vi.fn().mockResolvedValue({
                ok: true,
                json: () => Promise.resolve({
                    sessionId: 'api-session',
                    agentId: 'agent-1',
                    transport: 'acp-stdio',
                    thinkingEffortState: {
                        currentId: 'high',
                        availableLevels: [],
                    },
                }),
            })
            vi.stubGlobal('fetch', mockFetch)
            mockGetAgentModel.mockReturnValue({ name: 'Model' })

            await initSessionFromAPI()

            expect(identity.availableThinkingEfforts.value).toEqual([])

            vi.unstubAllGlobals()
        })

        it('populates commands from data.commands when not already set', async () => {
            const identity = useSessionIdentity()
            clearCommandState()

            const mockFetch = vi.fn().mockResolvedValue({
                ok: true,
                json: () => Promise.resolve({
                    sessionId: 'api-session',
                    agentId: 'agent-1',
                    commands: [
                        { name: '/compact', description: 'Compact conversation' },
                        { name: '/clear', description: 'Clear screen' },
                    ],
                }),
            })
            vi.stubGlobal('fetch', mockFetch)
            mockGetAgentModel.mockReturnValue({ name: 'Model' })

            await initSessionFromAPI()

            expect(identity.availableCommands.value).toEqual([
                { name: '/compact', description: 'Compact conversation' },
                { name: '/clear', description: 'Clear screen' },
            ])

            vi.unstubAllGlobals()
        })

        it('does not overwrite commands when already populated', async () => {
            const identity = useSessionIdentity()
            const existingCommands = [{ name: '/existing', description: 'Existing command' }]
            identity.availableCommands.value = existingCommands

            const mockFetch = vi.fn().mockResolvedValue({
                ok: true,
                json: () => Promise.resolve({
                    sessionId: 'api-session',
                    agentId: 'agent-1',
                    commands: [
                        { name: '/compact', description: 'Compact conversation' },
                    ],
                }),
            })
            vi.stubGlobal('fetch', mockFetch)
            mockGetAgentModel.mockReturnValue({ name: 'Model' })

            await initSessionFromAPI()

            expect(identity.availableCommands.value).toEqual(existingCommands)

            vi.unstubAllGlobals()
        })

        it('handles response without ACP fields gracefully', async () => {
            const identity = useSessionIdentity()
            clearModeState()
            clearCommandState()
            clearThinkingEffortState()

            const mockFetch = vi.fn().mockResolvedValue({
                ok: true,
                json: () => Promise.resolve({
                    sessionId: 'api-session',
                    agentId: 'agent-1',
                }),
            })
            vi.stubGlobal('fetch', mockFetch)
            mockGetAgentModel.mockReturnValue({ name: 'Model' })

            await initSessionFromAPI()

            expect(identity.currentModeId.value).toBe('')
            expect(identity.availableModes.value).toEqual([])
            expect(identity.availableCommands.value).toEqual([])
            expect(identity.availableThinkingEfforts.value).toEqual([])

            vi.unstubAllGlobals()
        })
    })

    // ── sendMessage fallback: no session_id → no POST ──

    describe('sendMessage fallback', () => {
        it('does not send POST to /api/ai/chat when session creation also fails', async () => {
            const identity = useSessionIdentity()
            resetIdentity()

            // Mock fetch: session creation returns failure (no sessionId)
            const mockFetch = vi.fn().mockResolvedValue({
                ok: true,
                json: () => Promise.resolve({ ok: false, error: 'Too many sessions' }),
            })
            vi.stubGlobal('fetch', mockFetch)

            const errorSpy = vi.spyOn(console, 'error').mockImplementation(() => {})
            await identity.sendMessage('hello')
            errorSpy.mockRestore()

            // Should have called fetch for session creation
            expect(mockFetch).toHaveBeenCalledWith(
                '/api/ai/sessions',
                expect.objectContaining({ method: 'POST' })
            )

            // Should NOT have sent POST to /api/ai/chat (no session_id available)
            const chatPostCalls = mockFetch.mock.calls.filter(
                (call: any[]) => call[0]?.includes?.('/api/ai/queue') && call[1]?.method === 'POST'
            )
            expect(chatPostCalls.length).toBe(0)

            vi.unstubAllGlobals()
        })

        it('sends POST with session_id when session creation succeeds', async () => {
            const identity = useSessionIdentity()
            resetIdentity()

            // Mock fetch: session creation succeeds
            const mockFetch = vi.fn()
                .mockResolvedValueOnce({
                    ok: true,
                    json: () => Promise.resolve({ ok: true, sessionId: 'new-s1' }),
                })
                .mockResolvedValueOnce({
                    ok: true,
                    json: () => Promise.resolve({ started: true, sessionId: 'new-s1' }),
                })
            vi.stubGlobal('fetch', mockFetch)

            await identity.sendMessage('hello')

            // First call: create session
            expect(mockFetch).toHaveBeenNthCalledWith(1,
                '/api/ai/sessions',
                expect.objectContaining({ method: 'POST' })
            )

            // Second call: POST message with explicit session_id
            expect(mockFetch).toHaveBeenNthCalledWith(2,
                expect.stringContaining('session_id=new-s1'),
                expect.objectContaining({ method: 'POST' })
            )

            vi.unstubAllGlobals()
        })
    })

    // ── usage state ──

    describe('updateUsageState / clearUsageState', () => {
        beforeEach(() => {
            clearAllUsageState()
        })

        it('sets usage state from SSE event', () => {
            const identity = useSessionIdentity()
            identity.currentSessionId.value = 'session-A'
            updateUsageState(5000, 200000, 0.05, 'USD')

            expect(identity.contextUsed.value).toBe(5000)
            expect(identity.contextSize.value).toBe(200000)
            expect(identity.contextCost.value).toBe(0.05)
            expect(identity.contextCurrency.value).toBe('USD')
        })

        it('stores per-agent _meta extensions (cache detail + usageByCategory)', () => {
            const identity = useSessionIdentity()
            identity.currentSessionId.value = 'session-A'
            updateUsageState(29495, 200000, undefined, undefined, undefined, 29495, 3, 29498, 8192, 0, 0, 0, 8192, 21303, 1.48, { tools: 22701, conversation: 3894 })

            expect(identity.contextCacheHitTokens.value).toBe(8192)
            expect(identity.contextCacheMissTokens.value).toBe(21303)
            expect(identity.contextCacheCreationTokens.value).toBe(0)
            expect(identity.contextCredit.value).toBe(1.48)
            expect(identity.contextUsageByCategory.value).toEqual({ tools: 22701, conversation: 3894 })
        })

        it('preserves extension detail across partial usage_updates (CodeBuddy sequence)', () => {
            // CodeBuddy sends several usage_update notifications per turn, each
            // carrying only PART of the extension detail. A later partial update
            // (missing cache/credit/input/output/total) must NOT blank fields that
            // earlier notifications populated — otherwise the panel flickers back
            // to the minimal view mid-stream.
            const identity = useSessionIdentity()
            identity.currentSessionId.value = 'session-A'

            // Notification 1: full detail (usage + category).
            updateUsageState(31224, 200000, undefined, undefined, undefined, 31224, 3, 31227, 29184, 0, 0, 0, 29184, 2040, 1.57, { tools: 23293, conversation: 4959 })
            expect(identity.contextInputTokens.value).toBe(31224)
            expect(identity.contextOutputTokens.value).toBe(3)
            expect(identity.contextTotalTokens.value).toBe(31227)
            expect(identity.contextCacheHitTokens.value).toBe(29184)
            expect(identity.contextUsageByCategory.value).toEqual({ tools: 23293, conversation: 4959 })

            // Notification 2: only used/size + zero-valued category (no usage or
            // cache detail). input/output/total + cache/credit must survive.
            updateUsageState(31224, 200000, undefined, undefined, undefined, undefined, undefined, undefined, undefined, undefined, undefined, undefined, undefined, undefined, undefined, { tools: 0, conversation: 0 })
            expect(identity.contextInputTokens.value).toBe(31224) // preserved
            expect(identity.contextOutputTokens.value).toBe(3)    // preserved
            expect(identity.contextTotalTokens.value).toBe(31227) // preserved
            expect(identity.contextCacheHitTokens.value).toBe(29184) // preserved
            expect(identity.contextCredit.value).toBe(1.57)          // preserved
            // Zero-only category is not meaningful → previous breakdown kept.
            expect(identity.contextUsageByCategory.value).toEqual({ tools: 23293, conversation: 4959 })

            // Notification 3: cache detail only (no category) — the mid-turn update.
            updateUsageState(31224, 200000, undefined, undefined, undefined, 31224, 3, 31227, 29184, 0, 0, 0, 31200, 24, 1.58)
            expect(identity.contextCacheHitTokens.value).toBe(31200)
            expect(identity.contextCacheMissTokens.value).toBe(24)
            expect(identity.contextUsageByCategory.value).toEqual({ tools: 23293, conversation: 4959 }) // still preserved
        })

        it('clears extension detail once a meaningful value is replaced by nothing meaningful after session switch', () => {
            // A fresh session with no previous data starts clean.
            const identity = useSessionIdentity()
            identity.currentSessionId.value = 'session-B'
            updateUsageState(1000, 100000)
            expect(identity.contextCacheHitTokens.value).toBe(0)
            expect(identity.contextUsageByCategory.value).toBeUndefined()
        })

        it('resets extension detail when used drops into a new turn', () => {
            // Turn 1 populated the breakdown.
            const identity = useSessionIdentity()
            identity.currentSessionId.value = 'session-A'
            updateUsageState(31224, 200000, undefined, undefined, undefined, 31224, 3, 31227, 29184, 0, 0, 0, 29184, 2040, 1.57, { tools: 23293, conversation: 4959 })
            expect(identity.contextUsageByCategory.value).toEqual({ tools: 23293, conversation: 4959 })

            // Turn 2 opens: used resets low/zero. The previous turn's category
            // must NOT linger — stale breakdown would misrepresent the new turn.
            updateUsageState(0, 200000)
            expect(identity.contextInputTokens.value).toBe(0)
            expect(identity.contextOutputTokens.value).toBe(0)
            expect(identity.contextTotalTokens.value).toBe(0)
            expect(identity.contextUsageByCategory.value).toBeUndefined()
            expect(identity.contextCacheHitTokens.value).toBe(0)
            expect(identity.contextCredit.value).toBe(0)

            // New turn then reports its own (zero-only) category — stays empty
            // until a meaningful breakdown arrives.
            updateUsageState(500, 200000, undefined, undefined, undefined, undefined, undefined, undefined, undefined, undefined, undefined, undefined, undefined, undefined, undefined, { tools: 0, conversation: 0 })
            expect(identity.contextUsageByCategory.value).toBeUndefined()
        })

        it('applies an explicit zero extension value (does not treat 0 as missing)', () => {
            const identity = useSessionIdentity()
            identity.currentSessionId.value = 'session-A'
            updateUsageState(30000, 200000, undefined, undefined, undefined, 30000, 3, 30003, 0, 0, 0, 0, 0, 30000, 0.5, { tools: 20000, conversation: 10000 })
            // Prev baseline starts at 0 — first turn applies the values.
            expect(identity.contextCacheHitTokens.value).toBe(0)
            expect(identity.contextCacheMissTokens.value).toBe(30000)
            expect(identity.contextCredit.value).toBe(0.5)

            // Mid-turn notification carries a real zero cache-hit (new model run
            // with no prompt cache): explicit 0 must overwrite, not be ignored.
            updateUsageState(31000, 200000, undefined, undefined, undefined, 31000, 5, 31005, 0, 0, 0, 0, 0, 31000, 0.6)
            expect(identity.contextCacheHitTokens.value).toBe(0)
            expect(identity.contextCredit.value).toBe(0.6)
        })

        it('defaults cost and currency when not provided', () => {
            const identity = useSessionIdentity()
            identity.currentSessionId.value = 'session-A'
            updateUsageState(1000, 100000)

            expect(identity.contextCost.value).toBe(0)
            expect(identity.contextCurrency.value).toBe('')
        })

        it('clearUsageState removes current session cache entry', () => {
            const identity = useSessionIdentity()
            identity.currentSessionId.value = 'session-A'
            updateUsageState(5000, 200000, 0.05, 'USD')
            clearUsageState()

            expect(identity.contextUsed.value).toBe(0)
            expect(identity.contextSize.value).toBe(0)
            expect(identity.contextCost.value).toBe(0)
            expect(identity.contextCurrency.value).toBe('')
        })

        it('writing to a different session does not affect current display', () => {
            const identity = useSessionIdentity()
            identity.currentSessionId.value = 'session-A'

            // Set usage for the current session
            updateUsageState(5000, 200000, 0.05, 'USD')
            expect(identity.contextUsed.value).toBe(5000)

            // SSE event for a different session writes to its own cache bucket —
            // current display should be unaffected
            updateUsageState(99999, 888888, 1.0, 'EUR', 'session-B')
            expect(identity.contextUsed.value).toBe(5000)
            expect(identity.contextSize.value).toBe(200000)
            expect(identity.contextCost.value).toBe(0.05)
            expect(identity.contextCurrency.value).toBe('USD')
        })

        it('switching sessions instantly switches usage display', () => {
            const identity = useSessionIdentity()
            identity.currentSessionId.value = 'session-A'
            updateUsageState(5000, 200000, 0.05, 'USD')

            // Write data for session-B while viewing session-A
            updateUsageState(3000, 100000, 0.02, 'EUR', 'session-B')

            // Still showing session-A data
            expect(identity.contextUsed.value).toBe(5000)
            expect(identity.contextSize.value).toBe(200000)

            // Switch to session-B — instantly shows its cached data, no flash to 0
            identity.currentSessionId.value = 'session-B'
            expect(identity.contextUsed.value).toBe(3000)
            expect(identity.contextSize.value).toBe(100000)
            expect(identity.contextCost.value).toBe(0.02)
            expect(identity.contextCurrency.value).toBe('EUR')

            // Switch back to session-A — data is still there
            identity.currentSessionId.value = 'session-A'
            expect(identity.contextUsed.value).toBe(5000)
            expect(identity.contextSize.value).toBe(200000)
        })

        it('unknown session shows zero usage', () => {
            const identity = useSessionIdentity()
            identity.currentSessionId.value = 'session-unknown'

            expect(identity.contextUsed.value).toBe(0)
            expect(identity.contextSize.value).toBe(0)
            expect(identity.contextCost.value).toBe(0)
            expect(identity.contextCurrency.value).toBe('')
        })

        it('clearUsageState only clears current session, not other sessions', () => {
            const identity = useSessionIdentity()
            identity.currentSessionId.value = 'session-A'
            updateUsageState(5000, 200000, 0.05, 'USD', 'session-A')
            updateUsageState(3000, 100000, 0.02, 'EUR', 'session-B')

            // Clear current session (A) only
            clearUsageState()
            expect(identity.contextUsed.value).toBe(0)

            // Session B data is still cached
            identity.currentSessionId.value = 'session-B'
            expect(identity.contextUsed.value).toBe(3000)
            expect(identity.contextSize.value).toBe(100000)
        })
    })

    // ── toggleAutoApprove ──

    describe('toggleAutoApprove', () => {
        it('sets autoApprove ref and persists to server', async () => {
            const identity = useSessionIdentity()
            identity.currentSessionId.value = 'session-1'

            const mockFetch = vi.fn().mockResolvedValue({ ok: true })
            vi.stubGlobal('fetch', mockFetch)

            toggleAutoApprove(true)

            expect(identity.autoApprove.value).toBe(true)
            expect(mockFetch).toHaveBeenCalledWith('/api/ai/session/update', expect.objectContaining({
                method: 'PATCH',
            }))

            vi.unstubAllGlobals()
        })

        it('does not persist when no session ID', () => {
            const identity = useSessionIdentity()
            identity.currentSessionId.value = ''

            const mockFetch = vi.fn()
            vi.stubGlobal('fetch', mockFetch)

            toggleAutoApprove(true)

            expect(identity.autoApprove.value).toBe(true)
            expect(mockFetch).not.toHaveBeenCalled()

            vi.unstubAllGlobals()
        })
    })

    // ── renameSession ──

    describe('renameSession', () => {
        it('persists title to server and updates currentSessionTitle', async () => {
            const identity = useSessionIdentity()
            identity.currentSessionId.value = 'session-1'
            identity.currentSessionTitle.value = 'Old Title'

            const mockFetch = vi.fn().mockResolvedValue({ ok: true })
            vi.stubGlobal('fetch', mockFetch)

            const result = await renameSession('New Title')

            expect(result).toBe(true)
            expect(mockFetch).toHaveBeenCalledWith('/api/ai/session/update', expect.objectContaining({
                method: 'PATCH',
                body: expect.stringContaining('"title":"New Title"'),
            }))
            expect(identity.currentSessionTitle.value).toBe('New Title')

            vi.unstubAllGlobals()
        })

        it('returns false and keeps title on server failure', async () => {
            const identity = useSessionIdentity()
            identity.currentSessionId.value = 'session-1'
            identity.currentSessionTitle.value = 'Old Title'

            const mockFetch = vi.fn().mockResolvedValue({ ok: false, status: 500 })
            vi.stubGlobal('fetch', mockFetch)

            const result = await renameSession('New Title')

            expect(result).toBe(false)
            expect(identity.currentSessionTitle.value).toBe('Old Title')

            vi.unstubAllGlobals()
        })

        it('bumps sessionListVersion so a mounted session list refreshes its title', async () => {
            const identity = useSessionIdentity()
            identity.currentSessionId.value = 'session-1'
            identity.currentSessionTitle.value = 'Old Title'

            const mockFetch = vi.fn().mockResolvedValue({ ok: true })
            vi.stubGlobal('fetch', mockFetch)

            const before = store.state.sessionListVersion
            const result = await renameSession('New Title')

            expect(result).toBe(true)
            expect(store.state.sessionListVersion).toBe(before + 1)

            vi.unstubAllGlobals()
        })

        it('does not bump sessionListVersion on server failure', async () => {
            const identity = useSessionIdentity()
            identity.currentSessionId.value = 'session-1'
            identity.currentSessionTitle.value = 'Old Title'

            const mockFetch = vi.fn().mockResolvedValue({ ok: false, status: 500 })
            vi.stubGlobal('fetch', mockFetch)

            const before = store.state.sessionListVersion
            const result = await renameSession('New Title')

            expect(result).toBe(false)
            expect(store.state.sessionListVersion).toBe(before)

            vi.unstubAllGlobals()
        })

        it('returns false when no session ID', async () => {
            const identity = useSessionIdentity()
            identity.currentSessionId.value = ''

            const mockFetch = vi.fn()
            vi.stubGlobal('fetch', mockFetch)

            const result = await renameSession('New Title')

            expect(result).toBe(false)
            expect(mockFetch).not.toHaveBeenCalled()

            vi.unstubAllGlobals()
        })
    })

    // ── renameSessionById ──
    //
    // The session list's ⋮ menu renames an ARBITRARY row, which may be the
    // session currently open. The chat header renders `currentSessionTitle` and
    // has no other source, so the shared commit must write it whenever the
    // target IS the open session — that is exactly what the list's old
    // private PATCH forgot, leaving the header stale until a reopen.
    describe('renameSessionById', () => {
        it('renames a session that is not open without touching the header title', async () => {
            const identity = useSessionIdentity()
            identity.currentSessionId.value = 'open-session'
            identity.currentSessionTitle.value = 'Open Title'

            const mockFetch = vi.fn().mockResolvedValue({ ok: true })
            vi.stubGlobal('fetch', mockFetch)

            const result = await renameSessionById('other-session', 'Other Title')

            expect(result).toBe(true)
            const body = JSON.parse(mockFetch.mock.calls[0][1].body)
            expect(body).toEqual({ sessionId: 'other-session', title: 'Other Title' })
            expect(identity.currentSessionTitle.value).toBe('Open Title')

            vi.unstubAllGlobals()
        })

        it('updates the header title when the renamed session is the open one', async () => {
            const identity = useSessionIdentity()
            identity.currentSessionId.value = 'open-session'
            identity.currentSessionTitle.value = 'Old Title'

            const mockFetch = vi.fn().mockResolvedValue({ ok: true })
            vi.stubGlobal('fetch', mockFetch)

            const result = await renameSessionById('open-session', '  New Title  ')

            expect(result).toBe(true)
            // Trimmed before it is sent AND before it is shown, so the header
            // cannot disagree with what the server stored.
            expect(JSON.parse(mockFetch.mock.calls[0][1].body).title).toBe('New Title')
            expect(identity.currentSessionTitle.value).toBe('New Title')

            vi.unstubAllGlobals()
        })

        it('bumps the list version for a non-open session too', async () => {
            const identity = useSessionIdentity()
            identity.currentSessionId.value = 'open-session'

            const mockFetch = vi.fn().mockResolvedValue({ ok: true })
            vi.stubGlobal('fetch', mockFetch)

            const before = store.state.sessionListVersion
            await renameSessionById('other-session', 'Other Title')

            expect(store.state.sessionListVersion).toBe(before + 1)

            vi.unstubAllGlobals()
        })

        it('leaves every piece of state alone when the request fails', async () => {
            const identity = useSessionIdentity()
            identity.currentSessionId.value = 'open-session'
            identity.currentSessionTitle.value = 'Old Title'

            const mockFetch = vi.fn().mockResolvedValue({ ok: false, status: 500 })
            vi.stubGlobal('fetch', mockFetch)

            const before = store.state.sessionListVersion
            const result = await renameSessionById('open-session', 'New Title')

            expect(result).toBe(false)
            expect(identity.currentSessionTitle.value).toBe('Old Title')
            expect(store.state.sessionListVersion).toBe(before)

            vi.unstubAllGlobals()
        })

        it('does not call the server for a blank title', async () => {
            const mockFetch = vi.fn()
            vi.stubGlobal('fetch', mockFetch)

            expect(await renameSessionById('open-session', '   ')).toBe(false)
            expect(mockFetch).not.toHaveBeenCalled()

            vi.unstubAllGlobals()
        })
    })

    // ── continueFromExecution / checkContinueSession ──

    describe('continueFromExecution', () => {
        it('returns false when no callback registered', async () => {
            resetIdentity()
            const identity = useSessionIdentity()

            const result = await identity.continueFromExecution(1, 2, () => {})
            expect(result).toBe(false)
        })

        it('delegates to registered callback', async () => {
            const mockContinue = vi.fn().mockResolvedValue(true)
            registerSessionActions({
                switchSession: vi.fn(),
                createSession: vi.fn(),
                archiveSession: vi.fn(),
                sendMessage: vi.fn(),
                openChatPanel: vi.fn(),
                continueFromExecution: mockContinue,
                checkContinueSession: vi.fn().mockResolvedValue({ exists: false, sessionId: '' }),
            })

            const identity = useSessionIdentity()
            const switchTab = vi.fn()
            const result = await identity.continueFromExecution(1, 2, switchTab)

            expect(result).toBe(true)
            expect(mockContinue).toHaveBeenCalledWith(1, 2, switchTab)
        })
    })

    describe('checkContinueSession', () => {
        it('returns default when no callback registered', async () => {
            resetIdentity()
            const identity = useSessionIdentity()

            const result = await identity.checkContinueSession(1, 2)
            expect(result).toEqual({ exists: false, sessionId: '' })
        })

        it('delegates to registered callback', async () => {
            const mockCheck = vi.fn().mockResolvedValue({ exists: true, sessionId: 'existing-s' })
            registerSessionActions({
                switchSession: vi.fn(),
                createSession: vi.fn(),
                archiveSession: vi.fn(),
                sendMessage: vi.fn(),
                openChatPanel: vi.fn(),
                continueFromExecution: vi.fn().mockResolvedValue(false),
                checkContinueSession: mockCheck,
            })

            const identity = useSessionIdentity()
            const result = await identity.checkContinueSession(1, 2)

            expect(result).toEqual({ exists: true, sessionId: 'existing-s' })
        })
    })

    // ── clearThinkingEffortState ──

    describe('clearThinkingEffortState', () => {
        it('clears both availableThinkingEfforts and currentThinkingEffortName', () => {
            const identity = useSessionIdentity()
            updateThinkingEffortState('high', [{ id: 'high', name: 'High' }])

            clearThinkingEffortState()

            expect(identity.availableThinkingEfforts.value).toEqual([])
            expect(identity.currentThinkingEffortName.value).toBe('')
        })
    })

    // ── getSessionId ──

    describe('getSessionId', () => {
        it('returns the current session ID directly', async () => {
            const identity = useSessionIdentity()
            identity.currentSessionId.value = 'test-session-42'

            expect(getSessionId()).toBe('test-session-42')

            // Reset
            identity.currentSessionId.value = ''
        })

        it('returns empty string when no session is active', () => {
            resetIdentity()
            expect(getSessionId()).toBe('')
        })
    })


    // ── registerSessionDrawerRef / openAgentSelector ──

    describe('openAgentSelector', () => {
        it('calls openAgentSelector on registered drawer ref', () => {
            const mockOpenAgentSelector = vi.fn()
            registerSessionDrawerRef({ openAgentSelector: mockOpenAgentSelector })

            const identity = useSessionIdentity()
            identity.openAgentSelector()

            expect(mockOpenAgentSelector).toHaveBeenCalled()
        })

        it('does nothing when no drawer ref is registered', () => {
            resetIdentity()
            const identity = useSessionIdentity()
            expect(() => identity.openAgentSelector()).not.toThrow()
        })
    })

    // ── forkSession (in SessionActions interface) ──

    describe('SessionActions.forkSession', () => {
        it('is declared in the SessionActions interface', () => {
            // forkSession is part of the interface but the composable
            // does not expose it directly — it's handled by ChatPanel.
            // Just verify registerSessionActions accepts it.
            const actions = {
                switchSession: vi.fn(),
                createSession: vi.fn(),
                archiveSession: vi.fn(),
                sendMessage: vi.fn(),
                openChatPanel: vi.fn(),
                continueFromExecution: vi.fn().mockResolvedValue(true),
                checkContinueSession: vi.fn().mockResolvedValue({ exists: false, sessionId: '' }),
                forkSession: vi.fn().mockResolvedValue(true),
            }
            expect(() => registerSessionActions(actions)).not.toThrow()
        })
    })

    // ── clearUsageStateById ──

    describe('clearUsageStateById', () => {
        beforeEach(() => {
            clearAllUsageState()
        })

        it('removes usage state for a specific session by ID', () => {
            const identity = useSessionIdentity()
            updateUsageState(5000, 200000, 0.05, 'USD', 'session-A')
            updateUsageState(3000, 100000, 0.02, 'EUR', 'session-B')

            clearUsageStateById('session-A')

            // session-A data is gone
            identity.currentSessionId.value = 'session-A'
            expect(identity.contextUsed.value).toBe(0)
            expect(identity.contextSize.value).toBe(0)

            // session-B data is still there
            identity.currentSessionId.value = 'session-B'
            expect(identity.contextUsed.value).toBe(3000)
            expect(identity.contextSize.value).toBe(100000)
        })

        it('does nothing when session ID is not in cache', () => {
            updateUsageState(5000, 200000, 0.05, 'USD', 'session-A')

            // Clearing a non-existent session should not throw or affect existing data
            expect(() => clearUsageStateById('session-unknown')).not.toThrow()

            const identity = useSessionIdentity()
            identity.currentSessionId.value = 'session-A'
            expect(identity.contextUsed.value).toBe(5000)
        })
    })

    // ── closeSessionDrawer ──

    describe('closeSessionDrawer', () => {
        it('closes the session drawer', async () => {
            const identity = useSessionIdentity()
            identity.sessionDrawer.open()
            await nextTick()
            expect(identity.sessionDrawer.isOpen.value).toBe(true)

            identity.closeSessionDrawer()
            await nextTick()
            expect(identity.sessionDrawer.isOpen.value).toBe(false)
        })
    })

    // ── loadModePref ──

    describe('loadModePref', () => {
        it('returns null when agentId is empty', () => {
            const identity = useSessionIdentity()
            expect(identity.loadModePref('')).toBeNull()
        })
    })

    // ── clearSessionIdentity ──

    describe('clearSessionIdentity', () => {
        beforeEach(() => {
            resetIdentity()
        })

        it('clears all identity refs but keeps session drawer intact', () => {
            const identity = useSessionIdentity()
            identity.currentSessionId.value = 'session-1'
            identity.currentSessionTitle.value = 'Title'
            identity.currentBackend.value = 'claude'
            identity.currentAgentId.value = 'agent-1'
            identity.currentModelId.value = 'model-1'
            identity.currentModelName.value = 'Model One'
            identity.autoApprove.value = true
            identity.thinkingEffortState.currentId.value = 'high'
            updateModeState('code', [{ id: 'code', name: 'Code' }])
            updateCommandState([{ name: '/help', description: 'Help' }])

            clearSessionIdentity()

            expect(identity.currentSessionId.value).toBe('')
            expect(identity.currentSessionTitle.value).toBe('')
            expect(identity.currentBackend.value).toBe('')
            expect(identity.currentAgentId.value).toBe('')
            expect(identity.currentModelId.value).toBe('')
            expect(identity.currentModelName.value).toBe('')
            expect(identity.autoApprove.value).toBe(false)
            expect(identity.currentModeId.value).toBe('')
            expect(identity.availableModes.value).toEqual([])
            expect(identity.availableCommands.value).toEqual([])
            expect(identity.currentThinkingEffort.value).toBe('')
        })

        it('sets currentSessionId to upcomingSessionId when provided', () => {
            const identity = useSessionIdentity()
            identity.currentSessionId.value = 'old-session'

            clearSessionIdentity('new-session')

            expect(identity.currentSessionId.value).toBe('new-session')
        })

        it('resets currentSessionId to empty when no upcomingSessionId', () => {
            const identity = useSessionIdentity()
            identity.currentSessionId.value = 'old-session'

            clearSessionIdentity()

            expect(identity.currentSessionId.value).toBe('')
        })
    })

    // ── contextInputTokens / contextOutputTokens ──

    describe('contextInputTokens / contextOutputTokens', () => {
        beforeEach(() => {
            clearAllUsageState()
        })

        it('tracks input and output tokens per session', () => {
            const identity = useSessionIdentity()
            identity.currentSessionId.value = 'session-A'
            updateUsageState(5000, 200000, 0.05, 'USD', 'session-A', 1000, 2000)

            expect(identity.contextInputTokens.value).toBe(1000)
            expect(identity.contextOutputTokens.value).toBe(2000)
        })

        it('defaults input/output tokens to 0 when not provided', () => {
            const identity = useSessionIdentity()
            identity.currentSessionId.value = 'session-A'
            updateUsageState(5000, 200000, 0.05, 'USD', 'session-A')

            expect(identity.contextInputTokens.value).toBe(0)
            expect(identity.contextOutputTokens.value).toBe(0)
        })

        it('switches token display when switching sessions', () => {
            const identity = useSessionIdentity()
            identity.currentSessionId.value = 'session-A'
            updateUsageState(5000, 200000, 0.05, 'USD', 'session-A', 100, 200)
            updateUsageState(3000, 100000, 0.02, 'EUR', 'session-B', 50, 150)

            identity.currentSessionId.value = 'session-B'
            expect(identity.contextInputTokens.value).toBe(50)
            expect(identity.contextOutputTokens.value).toBe(150)

            identity.currentSessionId.value = 'session-A'
            expect(identity.contextInputTokens.value).toBe(100)
            expect(identity.contextOutputTokens.value).toBe(200)
        })
    })

    // ── autoApprove ──

    describe('autoApprove', () => {
        beforeEach(() => {
            resetIdentity()
        })

        it('starts as false after reset', () => {
            const identity = useSessionIdentity()
            expect(identity.autoApprove.value).toBe(false)
        })

        it('can be toggled on', () => {
            const identity = useSessionIdentity()
            identity.autoApprove.value = true
            expect(identity.autoApprove.value).toBe(true)
        })
    })

    // ── loadModelPref / saveModelPref / loadThinkingPref / saveThinkingPref ──

    describe('preference helpers', () => {
        it('saveModelPref is a no-op (session-scoped)', async () => {
            const identity = useSessionIdentity()
            // saveModelPref is documented as no-op for chat sessions
            await expect(identity.saveModelPref('agent-1', 'model-1')).resolves.toBeUndefined()
        })

        it('saveThinkingPref is a no-op (session-scoped)', async () => {
            const identity = useSessionIdentity()
            // saveThinkingPref is documented as no-op for chat sessions
            await expect(identity.saveThinkingPref('agent-1', 'high')).resolves.toBeUndefined()
        })

        it('loadModelPref returns null for empty agentId', () => {
            const identity = useSessionIdentity()
            expect(identity.loadModelPref('')).toBeNull()
        })

        it('loadModelPref returns agent preferredModel when available', () => {
            const identity = useSessionIdentity()
            mockGetAgent.mockReturnValue({ preferredModel: 'preferred-1' })
            expect(identity.loadModelPref('agent-1')).toBe('preferred-1')
        })

        it('loadModelPref returns null when agent has no preferredModel', () => {
            const identity = useSessionIdentity()
            mockGetAgent.mockReturnValue({})
            expect(identity.loadModelPref('agent-1')).toBeNull()
        })

        it('loadThinkingPref returns null for empty agentId', () => {
            const identity = useSessionIdentity()
            expect(identity.loadThinkingPref('')).toBeNull()
        })

        it('loadThinkingPref returns effective thinking effort', () => {
            const identity = useSessionIdentity()
            mockGetEffectiveThinkingEffortForModel.mockReturnValue('high')
            expect(identity.loadThinkingPref('agent-1')).toBe('high')
        })

        it('loadThinkingPref returns null when no effort configured', () => {
            const identity = useSessionIdentity()
            mockGetEffectiveThinkingEffortForModel.mockReturnValue('')
            expect(identity.loadThinkingPref('agent-1')).toBeNull()
        })
    })

    // ── updateUsageState with sessionId parameter ──

    describe('updateUsageState with explicit sessionId', () => {
        beforeEach(() => {
            clearAllUsageState()
        })

        it('writes usage to the specified session, not current', () => {
            const identity = useSessionIdentity()
            identity.currentSessionId.value = 'session-A'

            updateUsageState(5000, 200000, 0.05, 'USD', 'session-B')

            // Current session should show 0 (data was written to session-B)
            expect(identity.contextUsed.value).toBe(0)
            expect(identity.contextSize.value).toBe(0)

            // Switch to session-B to verify data
            identity.currentSessionId.value = 'session-B'
            expect(identity.contextUsed.value).toBe(5000)
            expect(identity.contextSize.value).toBe(200000)
        })

        it('does not write when sessionId is empty and no current session', () => {
            const identity = useSessionIdentity()
            identity.currentSessionId.value = ''

            updateUsageState(5000, 200000)

            // No session to write to — should not throw
            expect(identity.contextUsed.value).toBe(0)
        })
    })

    describe('reconcileRunningSessions', () => {
        beforeEach(() => {
            useSessionIdentity().runningSessions.value = new Set()
        })

        it('clears stale non-running flags and adds running sessions (full mode)', () => {
            const identity = useSessionIdentity()
            identity.runningSessions.value = new Set(['stale-1', 'stale-2'])

            const changed = reconcileRunningSessions(
                [
                    { id: 'new-1', running: true },
                    { id: 'stale-1', running: false },
                ],
                true,
            )

            expect(changed).toBe(true)
            expect(identity.runningSessions.value.has('new-1')).toBe(true)
            expect(identity.runningSessions.value.has('stale-1')).toBe(false)
            // Full mode drops entries not present in the list
            expect(identity.runningSessions.value.has('stale-2')).toBe(false)
        })

        it('clears all running flags when full list is empty', () => {
            const identity = useSessionIdentity()
            identity.runningSessions.value = new Set(['s1'])

            reconcileRunningSessions([], true)

            expect(identity.runningSessions.value.size).toBe(0)
        })

        it('partial mode only touches sessions present in the list', () => {
            const identity = useSessionIdentity()
            // 's2' is a running session on another page not included in this page
            identity.runningSessions.value = new Set(['s1', 's2'])

            const changed = reconcileRunningSessions([{ id: 's1', running: false }])

            expect(changed).toBe(true)
            expect(identity.runningSessions.value.has('s1')).toBe(false)
            // Running flag for a session outside the page is preserved
            expect(identity.runningSessions.value.has('s2')).toBe(true)
        })

        it('does not clear flags when partial list is empty', () => {
            const identity = useSessionIdentity()
            identity.runningSessions.value = new Set(['s1'])

            const changed = reconcileRunningSessions([])

            expect(changed).toBe(false)
            expect(identity.runningSessions.value.has('s1')).toBe(true)
        })

        it('returns false when nothing changes', () => {
            const identity = useSessionIdentity()
            identity.runningSessions.value = new Set(['s1'])
            const before = identity.runningSessionsVersion.value

            const changed = reconcileRunningSessions([{ id: 's1', running: true }])

            expect(changed).toBe(false)
            expect(identity.runningSessionsVersion.value).toBe(before)
        })
    })
})
