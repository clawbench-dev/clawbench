import { describe, expect, it, vi, beforeEach } from 'vitest'
import { ref } from 'vue'

// Mock dependencies
const mockCurrentSessionId = ref('session-1')
const mockCurrentBackend = ref('claude')
const mockCurrentAgentId = ref('')
const mockCurrentModelId = ref('')
const mockRunningSessions = ref(new Set<string>())

vi.mock('@/composables/useSessionIdentity', () => ({
    useSessionIdentity: () => ({
        currentSessionId: mockCurrentSessionId,
        currentBackend: mockCurrentBackend,
        currentAgentId: mockCurrentAgentId,
        currentModelId: mockCurrentModelId,
        registerSessionActions: vi.fn(),
    }),
    get runningSessions() { return mockRunningSessions },
}))

const mockCancelChat = vi.fn()
const mockApiPatch = vi.fn()
vi.mock('@/utils/api', () => ({
    cancelChat: (...args: any[]) => mockCancelChat(...args),
    apiPatch: (...args: any[]) => mockApiPatch(...args),
}))

const mockToastShow = vi.fn()
vi.mock('@/composables/useToast', () => ({
    useToast: () => ({ show: mockToastShow }),
}))

vi.mock('@/composables/useLocale', () => ({
    gt: (key: string) => key,
}))

vi.mock('vue', async () => {
    const actual = await vi.importActual('vue')
    return {
        ...actual,
        onUnmounted: vi.fn(),
    }
})

import { useSessionManager } from '@/composables/useSessionManager'
import { getAskState, patchAskState, askCardKey, _resetAskStatesForTesting } from '@/utils/askQuestionState.ts'
import { chatMessageReducer } from '@/utils/chatStreamUtils'
import { addQueued, getQueue, resetQueuesForTest } from '@/composables/useMessageQueue.ts'

function createMockOptions() {
    const messages = ref<any[]>([])
    const loading = ref(false)
    const switchSessionCore = vi.fn()
    const createSessionCore = vi.fn()
    const archiveSessionCore = vi.fn()
    const destroySessionCore = vi.fn()
    const disconnectStream = vi.fn()
    const updateRenderedContents = vi.fn()
    const clearInputState = vi.fn()
    const restoreInputState = vi.fn()
    const scrollBottom = vi.fn()
    return {
        messages, loading,
        dispatch: (action: any) => { messages.value = chatMessageReducer(messages.value, action) },
        switchSessionCore, createSessionCore, archiveSessionCore, destroySessionCore,
        continueFromExecutionCore: vi.fn().mockResolvedValue(true),
        forkSessionCore: vi.fn().mockResolvedValue(true),
        checkContinueSessionCore: vi.fn().mockResolvedValue({ exists: false, sessionId: '' }),
        disconnectStream,
        updateRenderedContents, clearInputState, restoreInputState, scrollBottom,
    }
}

describe('useSessionManager', () => {
    beforeEach(() => {
        vi.clearAllMocks()
        mockCurrentSessionId.value = 'session-1'
        mockCurrentBackend.value = 'claude'
        mockCurrentAgentId.value = ''
        mockCurrentModelId.value = ''
        mockRunningSessions.value = new Set()
        mockCancelChat.mockResolvedValue(undefined)
        _resetAskStatesForTesting()
        resetQueuesForTest()
    })

    // ── cleanupActiveStream ──

    describe('cleanupActiveStream', () => {
        it('returns early when not loading', () => {
            const opts = createMockOptions()
            opts.loading.value = false
            const mgr = useSessionManager(opts)

            mgr.cleanupActiveStream()

            expect(opts.disconnectStream).not.toHaveBeenCalled()
        })

        it('disconnects stream when loading', () => {
            const opts = createMockOptions()
            opts.loading.value = true
            const mgr = useSessionManager(opts)

            mgr.cleanupActiveStream()

            expect(opts.disconnectStream).toHaveBeenCalled()
        })

        it('removes streaming flag from assistant messages', async () => {
            const opts = createMockOptions()
            opts.loading.value = true
            const streamingMsg = { role: 'assistant', streaming: true, blocks: [] }
            opts.messages.value = [streamingMsg]
            const mgr = useSessionManager(opts)

            mgr.cleanupActiveStream()

            expect(streamingMsg.streaming).toBeUndefined()
        })

        it('marks undone tool_use blocks as done', () => {
            const opts = createMockOptions()
            opts.loading.value = true
            const streamingMsg = {
                role: 'assistant', streaming: true,
                blocks: [
                    { type: 'text', content: 'hello' },
                    { type: 'tool_use', done: false },
                    { type: 'tool_use', done: true },
                ],
            }
            opts.messages.value = [streamingMsg]
            const mgr = useSessionManager(opts)

            mgr.cleanupActiveStream()

            expect(streamingMsg.blocks[1].done).toBe(true)
            expect(streamingMsg.blocks[2].done).toBe(true) // was already true
        })

        it('does NOT stamp a still-running sub-agent call as done', () => {
            // A sub-agent (task/Agent) call runs for minutes inside a child session
            // whose inner events never reach this wire, so the sweep must exempt it —
            // otherwise the sub-agent pill shows its finished check while it works.
            // This mirrors the exemption the streaming tool watchdog already applies.
            const opts = createMockOptions()
            opts.loading.value = true
            const streamingMsg = {
                role: 'assistant', streaming: true,
                blocks: [
                    { type: 'tool_use', name: 'Agent', done: false },
                    { type: 'tool_use', name: 'task', done: false },
                    { type: 'tool_use', name: 'Read', done: false },
                ],
            }
            opts.messages.value = [streamingMsg]
            const mgr = useSessionManager(opts)

            mgr.cleanupActiveStream()

            expect(streamingMsg.blocks[0].done).toBe(false) // Agent stays running
            expect(streamingMsg.blocks[1].done).toBe(false) // task stays running
            expect(streamingMsg.blocks[2].done).toBe(true)  // ordinary tool is swept
        })

        it('calls updateRenderedContents with forceFull=true', () => {
            const opts = createMockOptions()
            opts.loading.value = true
            opts.messages.value = [{ role: 'assistant', streaming: true, blocks: [] }]
            const mgr = useSessionManager(opts)

            mgr.cleanupActiveStream()

            expect(opts.updateRenderedContents).toHaveBeenCalledWith(true)
        })

        it('does not touch non-assistant or non-streaming messages', () => {
            const opts = createMockOptions()
            opts.loading.value = true
            const userMsg = { role: 'user', content: 'hi' }
            const nonStreamingAssistant = { role: 'assistant', blocks: [] }
            opts.messages.value = [userMsg, nonStreamingAssistant]
            const mgr = useSessionManager(opts)

            mgr.cleanupActiveStream()

            expect(opts.disconnectStream).toHaveBeenCalled()
            expect(userMsg.role).toBe('user')
            expect((nonStreamingAssistant as any).streaming).toBeUndefined()
        })
    })

    // ── switchSession ──

    describe('switchSession', () => {
        it('calls cleanupActiveStream then switchSessionCore', async () => {
            const opts = createMockOptions()
            opts.loading.value = true
            const mgr = useSessionManager(opts)

            await mgr.switchSession('session-2')

            expect(opts.disconnectStream).toHaveBeenCalled()
            expect(opts.switchSessionCore).toHaveBeenCalledWith('session-2', undefined)
            // Input state (attachments/quotes) is restored after the switch completes.
            expect(opts.clearInputState).toHaveBeenCalled()
            expect(opts.restoreInputState).toHaveBeenCalled()
        })

        it('forwards the owning project path to switchSessionCore (cross-project mark-read)', async () => {
            // Without this the core switchSession calls markSessionRead without a
            // project, the backend falls back to the cookie project and 403s, and
            // the cross-project session's unread badge never clears.
            const opts = createMockOptions()
            const mgr = useSessionManager(opts)

            await mgr.switchSession('session-2', '/proj/other')

            expect(opts.switchSessionCore).toHaveBeenCalledWith('session-2', '/proj/other')
        })

        it('does not explicitly clear pending messages — loadHistory replaces entire messages array', async () => {
            const opts = createMockOptions()
            opts.messages.value.push({
                role: 'user', content: 'queued in old session', blocks: [],
                files: [], createdAt: '', pending: true,
            })
            const mgr = useSessionManager(opts)

            await mgr.switchSession('session-2')

            // Pending messages are not explicitly cleared by switchSession —
            // loadHistory's parseMessages + queueAppend replaces the entire
            // messages array, so old pending messages are naturally removed.
            // The test just verifies switchSession delegates correctly.
            expect(opts.switchSessionCore).toHaveBeenCalledWith('session-2', undefined)
        })

        it('calls switchSessionCore to load history including queue data', async () => {
            // loadHistory now includes queue data, so switchSession just
            // delegates to switchSessionCore which handles everything.
            const opts = createMockOptions()
            opts.switchSessionCore = vi.fn().mockImplementation(async () => {
                mockCurrentSessionId.value = 'session-2'
                opts.messages.value = [
                    { role: 'user', content: 'hello', id: 1 },
                    { role: 'assistant', content: 'hi', id: 2 },
                ]
            })
            const mgr = useSessionManager(opts)

            await mgr.switchSession('session-2')

            expect(opts.switchSessionCore).toHaveBeenCalledWith('session-2', undefined)
        })
    })

    // ── createSession ──

    describe('createSession', () => {
        it('clears the queue store for the current session before creating', async () => {
            // Queued messages live in the queue store, not messages.value, so
            // "clear pending messages" is clearQueue(currentSessionId) — the new
            // session starts with an empty panel.
            const opts = createMockOptions()
            addQueued('session-1', { queueId: 'old-1', text: 'old', files: [] })
            addQueued('session-1', { queueId: 'old-2', text: 'old 2', files: [] })
            const mgr = useSessionManager(opts)

            await mgr.createSession('agent-1')

            expect(getQueue('session-1')).toHaveLength(0)
            expect(opts.createSessionCore).toHaveBeenCalledWith('agent-1')
        })

        it('calls cleanup before creating', async () => {
            const opts = createMockOptions()
            opts.loading.value = true
            const mgr = useSessionManager(opts)

            await mgr.createSession()

            expect(opts.disconnectStream).toHaveBeenCalled()
            expect(opts.createSessionCore).toHaveBeenCalled()
        })
    })

    // ── archiveSession ──

    describe('archiveSession', () => {
        it('calls cleanup then clears queue then deletes when archiving the CURRENT session', async () => {
            const opts = createMockOptions()
            opts.loading.value = true
            const fetchSpy = vi.spyOn(globalThis, 'fetch').mockResolvedValue({ ok: true } as Response)
            const mgr = useSessionManager(opts)

            await mgr.archiveSession('session-1', 'claude')

            expect(opts.disconnectStream).toHaveBeenCalled()
            expect(fetchSpy).toHaveBeenCalledWith(
                expect.stringContaining('/api/ai/queue?session_id=session-1'),
                { method: 'DELETE' },
            )
            expect(opts.archiveSessionCore).toHaveBeenCalledWith('session-1', 'claude')

            fetchSpy.mockRestore()
        })

        it('does NOT tear down the current stream when archiving a DIFFERENT session', async () => {
            // Regression: archiving another session used to run cleanupActiveStream
            // unconditionally, which unsubscribed the session on screen, stamped its
            // unfinished tools done and cleared `loading` — a convincing "finished"
            // state while the backend kept running. Its content/done events then had
            // no subscriber and were dropped, so the reply only appeared after a
            // switch away and back.
            const opts = createMockOptions()
            opts.loading.value = true
            const streamingMsg = {
                role: 'assistant', streaming: true,
                blocks: [{ type: 'tool_use', id: 'tu-1', done: false }],
            }
            opts.messages.value = [streamingMsg]
            const fetchSpy = vi.spyOn(globalThis, 'fetch').mockResolvedValue({ ok: true } as Response)
            const mgr = useSessionManager(opts)

            await mgr.archiveSession('session-2', 'claude')

            expect(opts.disconnectStream).not.toHaveBeenCalled()
            expect(opts.loading.value).toBe(true)          // spinner keeps running
            expect(streamingMsg.streaming).toBe(true)      // bubble stays streaming
            expect(streamingMsg.blocks[0].done).toBe(false) // tool not falsely finished
            expect(opts.archiveSessionCore).toHaveBeenCalledWith('session-2', 'claude')

            fetchSpy.mockRestore()
        })

        it('continues with delete even if queue clear fails', async () => {
            const opts = createMockOptions()
            const fetchSpy = vi.spyOn(globalThis, 'fetch').mockRejectedValue(new Error('fail'))
            const mgr = useSessionManager(opts)

            await mgr.archiveSession('session-2')

            expect(opts.archiveSessionCore).toHaveBeenCalledWith('session-2', undefined)

            fetchSpy.mockRestore()
        })

        it('cancels running session before deleting', async () => {
            const opts = createMockOptions()
            mockRunningSessions.value = new Set(['session-2'])
            const fetchSpy = vi.spyOn(globalThis, 'fetch').mockResolvedValue({ ok: true } as Response)
            const mgr = useSessionManager(opts)

            await mgr.archiveSession('session-2', 'claude')

            expect(mockCancelChat).toHaveBeenCalledWith('session-2')
            expect(opts.archiveSessionCore).toHaveBeenCalledWith('session-2', 'claude')

            fetchSpy.mockRestore()
        })

        it('does not cancel non-running session before deleting', async () => {
            const opts = createMockOptions()
            const fetchSpy = vi.spyOn(globalThis, 'fetch').mockResolvedValue({ ok: true } as Response)
            const mgr = useSessionManager(opts)

            await mgr.archiveSession('session-2', 'claude')

            expect(mockCancelChat).not.toHaveBeenCalled()
            expect(opts.archiveSessionCore).toHaveBeenCalledWith('session-2', 'claude')

            fetchSpy.mockRestore()
        })

        it('continues with delete even if cancel fails', async () => {
            const opts = createMockOptions()
            mockRunningSessions.value = new Set(['session-2'])
            mockCancelChat.mockRejectedValue(new Error('cancel fail'))
            const fetchSpy = vi.spyOn(globalThis, 'fetch').mockResolvedValue({ ok: true } as Response)
            const mgr = useSessionManager(opts)

            await mgr.archiveSession('session-2', 'claude')

            expect(opts.archiveSessionCore).toHaveBeenCalledWith('session-2', 'claude')

            fetchSpy.mockRestore()
        })
    })

    // ── archiveCurrentSession ──

    describe('archiveCurrentSession', () => {
        it('returns early if no current session', async () => {
            const opts = createMockOptions()
            mockCurrentSessionId.value = ''
            const mgr = useSessionManager(opts)

            const deleteDraft = vi.fn()
            await mgr.archiveCurrentSession(deleteDraft)

            expect(opts.archiveSessionCore).not.toHaveBeenCalled()
            expect(deleteDraft).not.toHaveBeenCalled()
        })

        it('clears the queue store, deletes session and draft', async () => {
            // The archived session's queue entries must be dropped locally (the
            // backend queue DELETE runs too) — a resurrected entry would show in
            // the panel after switching back.
            const opts = createMockOptions()
            addQueued('session-1', { queueId: 'q-archive', text: 'pending', files: [] })
            const fetchSpy = vi.spyOn(globalThis, 'fetch').mockResolvedValue({ ok: true } as Response)
            const mgr = useSessionManager(opts)
            const deleteDraft = vi.fn()

            await mgr.archiveCurrentSession(deleteDraft)

            expect(getQueue('session-1')).toHaveLength(0)
            expect(opts.archiveSessionCore).toHaveBeenCalledWith('session-1', 'claude')
            expect(deleteDraft).toHaveBeenCalledWith('session-1')

            fetchSpy.mockRestore()
        })

        it('cancels running current session before deleting', async () => {
            const opts = createMockOptions()
            mockRunningSessions.value = new Set(['session-1'])
            const fetchSpy = vi.spyOn(globalThis, 'fetch').mockResolvedValue({ ok: true } as Response)
            const mgr = useSessionManager(opts)
            const deleteDraft = vi.fn()

            await mgr.archiveCurrentSession(deleteDraft)

            expect(mockCancelChat).toHaveBeenCalledWith('session-1')
            expect(opts.archiveSessionCore).toHaveBeenCalledWith('session-1', 'claude')

            fetchSpy.mockRestore()
        })

        it('sweeps the archived session\'s ask-card answers', async () => {
            const opts = createMockOptions()
            const fetchSpy = vi.spyOn(globalThis, 'fetch').mockResolvedValue({ ok: true } as Response)
            const mgr = useSessionManager(opts)
            const deleteDraft = vi.fn()

            patchAskState(askCardKey('session-1', 'tool', 'tu-1'), { supplementary: { '0': 'gone soon' } })
            patchAskState(askCardKey('session-2', 'tool', 'tu-2'), { supplementary: { '0': 'keep me' } })

            await mgr.archiveCurrentSession(deleteDraft)

            expect(getAskState(askCardKey('session-1', 'tool', 'tu-1'))).toBeUndefined()
            expect(getAskState(askCardKey('session-2', 'tool', 'tu-2'))?.supplementary['0']).toBe('keep me')

            fetchSpy.mockRestore()
        })
    })

    // ── enqueueMessage ──

    describe('enqueueMessage', () => {
        it('posts message to backend queue API with queueId', async () => {
            const opts = createMockOptions()
            const queue = [{ text: 'enqueued' }]
            const fetchSpy = vi.spyOn(globalThis, 'fetch').mockResolvedValue({
                ok: true,
                json: () => Promise.resolve({ ok: true, queue }),
            } as Response)
            const mgr = useSessionManager(opts)

            await mgr.enqueueMessage('session-1', 'hello', [{ path: 'attached', isDir: false }], [{ path: 'pending', isDir: false }], 'pending-123')

            expect(fetchSpy).toHaveBeenCalledWith(
                expect.stringContaining('/api/ai/queue?session_id=session-1'),
                expect.objectContaining({ method: 'POST' }),
            )
            const body = JSON.parse((fetchSpy.mock.calls[0] as any[])[1].body)
            expect(body.message).toBe('hello')
            expect(body.queueId).toBe('pending-123')
            expect(body.filePaths).toEqual(['attached'])
            expect(body.files).toEqual([{ path: 'pending', isDir: false }, { path: 'attached', isDir: false }])

            fetchSpy.mockRestore()
        })

        it('forwards pending upload entries unchanged instead of re-wrapping them as paths', async () => {
            // Regression: `pendingFiles` is an ENTRY list (callers already hold
            // FileEntry objects). Wrapping each entry again as `{path: entry}`
            // serialised to `{"path":{"path":…,"isDir":false}}`, which the
            // backend cannot decode into model.FileEntry — every enqueue that
            // carried an attachment 400'd with "发送失败/加入队列失败".
            const opts = createMockOptions()
            const fetchSpy = vi.spyOn(globalThis, 'fetch').mockResolvedValue({
                ok: true,
                json: () => Promise.resolve({ ok: true, started: false }),
            } as Response)
            const mgr = useSessionManager(opts)

            await mgr.enqueueMessage(
                'session-1', 'with attachment', [],
                [{ path: '.clawbench/uploads/a.zip', isDir: false }],
                'pending-attach',
            )

            const body = JSON.parse((fetchSpy.mock.calls[0] as any[])[1].body)
            expect(body.files).toEqual([{ path: '.clawbench/uploads/a.zip', isDir: false }])
            for (const entry of body.files) {
                expect(typeof entry.path).toBe('string')
            }

            fetchSpy.mockRestore()
        })

        it('dedupes an attachment that arrives through both the pending and attached lists', async () => {
            // Regression: "the same image appears twice in the user bubble, then
            // three times after the next queued message". A fresh upload lives
            // in BOTH lists (pendingFiles tracks the transfer, attachedFiles
            // holds the resulting reference) and ALSO travels in `filePaths`,
            // so the raw concatenation stored one extra copy per channel and the
            // duplicates accumulated as the queue advanced.
            const opts = createMockOptions()
            const fetchSpy = vi.spyOn(globalThis, 'fetch').mockResolvedValue({
                ok: true,
                json: () => Promise.resolve({ ok: true, started: false }),
            } as Response)
            const mgr = useSessionManager(opts)

            await mgr.enqueueMessage(
                'session-1', '看看这个', 
                [{ path: '.clawbench/uploads/shot.png', isDir: false }],
                [{ path: '.clawbench/uploads/shot.png', isDir: false }],
                'pending-dup',
            )

            const body = JSON.parse((fetchSpy.mock.calls[0] as any[])[1].body)
            expect(body.files).toEqual([{ path: '.clawbench/uploads/shot.png', isDir: false }])
            expect(body.filePaths).toEqual(['.clawbench/uploads/shot.png'])

            fetchSpy.mockRestore()
        })

        it('keeps distinct line ranges of one path as separate attachments', async () => {
            // Dedupe must key on entry identity (path + line range), not path
            // alone — two regions of one file are genuinely different context.
            const opts = createMockOptions()
            const fetchSpy = vi.spyOn(globalThis, 'fetch').mockResolvedValue({
                ok: true,
                json: () => Promise.resolve({ ok: true, started: false }),
            } as Response)
            const mgr = useSessionManager(opts)

            await mgr.enqueueMessage(
                'session-1', 'compare', 
                [
                    { path: 'main.go', isDir: false, startLine: 1, endLine: 5 },
                    { path: 'main.go', isDir: false, startLine: 20, endLine: 30 },
                ],
                [],
                'pending-ranges',
            )

            const body = JSON.parse((fetchSpy.mock.calls[0] as any[])[1].body)
            expect(body.files).toHaveLength(2)
            expect(body.filePaths).toEqual([])

            fetchSpy.mockRestore()
        })

        it('sends clientId so the backend user_message broadcast can skip self-echo', async () => {
            // Regression: without clientId the backend broadcasts user_message
            // with an empty senderClientId, the frontend cannot skip its own
            // echo, and the queued message is rendered twice — once as the
            // pending bubble and once as a remote duplicate above it.
            localStorage.setItem('clawbench_client_id', 'device-test-1')
            const opts = createMockOptions()
            const fetchSpy = vi.spyOn(globalThis, 'fetch').mockResolvedValue({
                ok: true,
                json: () => Promise.resolve({ ok: true, started: false }),
            } as Response)
            const mgr = useSessionManager(opts)

            await mgr.enqueueMessage('session-1', 'hello', [], [], 'pending-123')

            const body = JSON.parse((fetchSpy.mock.calls[0] as any[])[1].body)
            expect(body.clientId).toBe('device-test-1')

            fetchSpy.mockRestore()
        })

        it('carries the current session agent/model so a queued turn matches a direct send', async () => {
            // Regression: without these the queued request reached the backend
            // with an empty agentId, backend creation skipped the ACP branch,
            // and a pure-ACP backend failed with "unsupported backend type".
            const opts = createMockOptions()
            mockCurrentAgentId.value = 'agent-xyz'
            mockCurrentModelId.value = 'model-abc'
            const fetchSpy = vi.spyOn(globalThis, 'fetch').mockResolvedValue({
                ok: true,
                json: () => Promise.resolve({ ok: true, started: false }),
            } as Response)
            const mgr = useSessionManager(opts)

            await mgr.enqueueMessage('session-1', 'hello', [], [], 'pending-1')

            const body = JSON.parse((fetchSpy.mock.calls[0] as any[])[1].body)
            expect(body.agentId).toBe('agent-xyz')
            expect(body.modelId).toBe('model-abc')
            // Neither of these has a queue-endpoint field: transport is derived
            // by the server from the agent's command, and thinkingEffort comes
            // from the agent/session state. Sending either would be dropped.
            expect(body.transport).toBeUndefined()
            expect(body.thinkingEffort).toBeUndefined()

            fetchSpy.mockRestore()
        })

        it('does NOT carry the current session config when enqueuing to a different session', async () => {
            // enqueueToSession targets other sessions: the live refs describe the
            // session on screen, so forwarding them would misconfigure the target
            // turn. The backend must inherit the target session's own values.
            const opts = createMockOptions()
            mockCurrentAgentId.value = 'agent-of-visible-session'
            mockCurrentModelId.value = 'model-of-visible-session'
            const fetchSpy = vi.spyOn(globalThis, 'fetch').mockResolvedValue({
                ok: true,
                json: () => Promise.resolve({ ok: true, started: false }),
            } as Response)
            const mgr = useSessionManager(opts)

            await mgr.enqueueMessage('session-OTHER', 'hello', [], [], 'pending-1')

            const body = JSON.parse((fetchSpy.mock.calls[0] as any[])[1].body)
            expect(body.agentId).toBeUndefined()
            expect(body.modelId).toBeUndefined()
            expect(body.transport).toBeUndefined()

            fetchSpy.mockRestore()
        })

        it('removes the optimistic queue entry on fetch error', async () => {
            // The optimistic entry lives in the queue store (pushed by
            // enqueueAndMaybeStart before this call). On failure it must be
            // removed so the user doesn't see a ghost entry with no backend row.
            const opts = createMockOptions()
            addQueued('session-1', { queueId: 'pending-fail', text: 'hello', files: [] })
            const fetchSpy = vi.spyOn(globalThis, 'fetch').mockRejectedValue(new Error('fail'))
            const mgr = useSessionManager(opts)

            await mgr.enqueueMessage('session-1', 'hello', [], [], 'pending-fail')

            expect(getQueue('session-1')).toHaveLength(0)

            fetchSpy.mockRestore()
        })

        it('keeps other queue entries when removing the failed one on error', async () => {
            const opts = createMockOptions()
            addQueued('session-1', { queueId: 'pending-earlier', text: 'earlier', files: [] })
            addQueued('session-1', { queueId: 'pending-fail', text: 'hello', files: [] })
            const fetchSpy = vi.spyOn(globalThis, 'fetch').mockRejectedValue(new Error('fail'))
            const mgr = useSessionManager(opts)

            await mgr.enqueueMessage('session-1', 'hello', [], [], 'pending-fail')

            // Only the failed 'hello' entry is removed; 'earlier' stays queued.
            const queue = getQueue('session-1')
            expect(queue).toHaveLength(1)
            expect(queue[0].text).toBe('earlier')

            fetchSpy.mockRestore()
        })

        it('shows toast on fetch error', async () => {
            const opts = createMockOptions()
            const fetchSpy = vi.spyOn(globalThis, 'fetch').mockRejectedValue(new Error('fail'))
            const mgr = useSessionManager(opts)

            await mgr.enqueueMessage('session-1', 'hello')

            expect(mockToastShow).toHaveBeenCalledWith(
                'session.queueFailed',
                expect.objectContaining({ type: 'error' }),
            )

            fetchSpy.mockRestore()
        })

        it('returns false when the enqueue request fails', async () => {
            // ChatPanelContent relies on the boolean to know whether the message
            // actually got enqueued — when it fails it must restore the input
            // text instead of leaving it cleared.
            const opts = createMockOptions()
            const fetchSpy = vi.spyOn(globalThis, 'fetch').mockRejectedValue(new Error('fail'))
            const mgr = useSessionManager(opts)

            const result = await mgr.enqueueMessage('session-1', 'hello')

            expect(result).toBe(false)

            fetchSpy.mockRestore()
        })

        it('returns false when the backend responds with an error status', async () => {
            const opts = createMockOptions()
            const fetchSpy = vi.spyOn(globalThis, 'fetch').mockResolvedValue({
                ok: false,
                status: 500,
                json: () => Promise.resolve({}),
            } as Response)
            const mgr = useSessionManager(opts)

            const result = await mgr.enqueueMessage('session-1', 'hello')

            expect(result).toBe(false)

            fetchSpy.mockRestore()
        })

        it('returns true when the enqueue request succeeds', async () => {
            const opts = createMockOptions()
            const fetchSpy = vi.spyOn(globalThis, 'fetch').mockResolvedValue({
                ok: true,
                json: () => Promise.resolve({ ok: true, queue: [] }),
            } as Response)
            const mgr = useSessionManager(opts)

            const result = await mgr.enqueueMessage('session-1', 'hello')

            expect(result).toBe(true)

            fetchSpy.mockRestore()
        })

        // DELETED (queue-store refactor): 'calls scrollBottom after enqueue'.
        // enqueueMessage no longer calls scrollBottom at all — the optimistic
        // entry is pushed and rendered by enqueueAndMaybeStart (chatQueueSend.ts),
        // whose `onPendingRendered` callback is what ChatPanelContent wires to
        // scrollBottom(true). That behavior is pinned in
        // web/src/utils/__tests__/chatQueueSend.test.ts
        // ('calls onPendingRendered after pushing the message'); asserting it here
        // would require a callback this function no longer owns.

        it('returns true and adds nothing to the conversation array on success', async () => {
            // A queued message is not part of `messages` until the backend
            // materializes it (user_message event); enqueueMessage only POSTs and
            // returns the delivery boolean.
            const opts = createMockOptions()
            const fetchSpy = vi.spyOn(globalThis, 'fetch').mockResolvedValue({
                ok: true,
                json: () => Promise.resolve({ ok: true, queue: [] }),
            } as Response)
            const mgr = useSessionManager(opts)

            const result = await mgr.enqueueMessage('session-1', 'hello')

            expect(result).toBe(true)
            expect(opts.messages.value).toHaveLength(0)

            fetchSpy.mockRestore()
        })
    })

    // ── handleRemovePending ──

    describe('handleRemovePending', () => {
        it('sends DELETE with queueId to backend', async () => {
            const opts = createMockOptions()
            opts.messages.value.push({
                role: 'user', content: 'a', blocks: [], files: [], createdAt: '', pending: true, id: 'pending-1',
            })
            opts.messages.value.push({
                role: 'user', content: 'b', blocks: [], files: [], createdAt: '', pending: true, id: 'pending-2',
            })
            const fetchSpy = vi.spyOn(globalThis, 'fetch').mockResolvedValue({
                ok: true,
                json: () => Promise.resolve({ queue: [] }),
            } as Response)
            const mgr = useSessionManager(opts)

            await mgr.handleRemovePending('pending-2')

            expect(fetchSpy).toHaveBeenCalledWith(
                expect.stringContaining('queueId=pending-2'),
                expect.objectContaining({ method: 'DELETE' }),
            )

            fetchSpy.mockRestore()
        })

        it('removes the queue entry from the store by queueId', async () => {
            const opts = createMockOptions()
            addQueued('session-1', { queueId: 'pending-1', text: 'a', files: [] })
            addQueued('session-1', { queueId: 'pending-2', text: 'b', files: [] })
            const fetchSpy = vi.spyOn(globalThis, 'fetch').mockResolvedValue({
                ok: true,
                json: () => Promise.resolve({ queue: [] }),
            } as Response)
            const mgr = useSessionManager(opts)

            await mgr.handleRemovePending('pending-2')

            // Only pending-1 should remain
            const queue = getQueue('session-1')
            expect(queue).toHaveLength(1)
            expect(queue[0].queueId).toBe('pending-1')

            fetchSpy.mockRestore()
        })

        it('returns early for empty queueId', async () => {
            const opts = createMockOptions()
            opts.messages.value.push({
                role: 'user', content: 'a', blocks: [], files: [], createdAt: '', pending: true,
            })
            const fetchSpy = vi.spyOn(globalThis, 'fetch')
            const mgr = useSessionManager(opts)

            await mgr.handleRemovePending('')

            expect(fetchSpy).not.toHaveBeenCalled()

            fetchSpy.mockRestore()
        })

        it('shows toast on error', async () => {
            const opts = createMockOptions()
            opts.messages.value.push({
                role: 'user', content: 'pending-msg', blocks: [], files: [], createdAt: '', pending: true, id: 'pending-1',
            })
            const fetchSpy = vi.spyOn(globalThis, 'fetch').mockRejectedValue(new Error('fail'))
            const mgr = useSessionManager(opts)

            await mgr.handleRemovePending('pending-1')

            expect(mockToastShow).toHaveBeenCalledWith(
                'session.removeFailed',
                expect.objectContaining({ type: 'error' }),
            )

            fetchSpy.mockRestore()
        })
    })

    // ── editQueuedMessage ──

    describe('editQueuedMessage', () => {
        it('PATCHes the queue row with the new text and updates the local entry', async () => {
            const opts = createMockOptions()
            addQueued('session-1', { queueId: 'q-1', text: 'original', files: [] })
            mockApiPatch.mockResolvedValue({ ok: true })
            const mgr = useSessionManager(opts)

            const ok = await mgr.editQueuedMessage('q-1', 'revised')

            expect(ok).toBe(true)
            expect(mockApiPatch).toHaveBeenCalledWith(
                expect.stringContaining('/api/ai/queue?session_id=session-1'),
                { queueId: 'q-1', message: 'revised' },
            )
            expect(getQueue('session-1')[0].text).toBe('revised')
        })

        it('leaves the local entry untouched when the server rejects the edit', async () => {
            const opts = createMockOptions()
            addQueued('session-1', { queueId: 'q-1', text: 'original', files: [] })
            mockApiPatch.mockRejectedValue(new Error('boom'))
            const mgr = useSessionManager(opts)

            const ok = await mgr.editQueuedMessage('q-1', 'revised')

            expect(ok).toBe(false)
            expect(getQueue('session-1')[0].text).toBe('original',
                'a failed save must not leave the panel showing text the server never stored')
            expect(mockToastShow).toHaveBeenCalledWith(
                'chat.pending.editFailed',
                expect.objectContaining({ type: 'error' }),
            )
        })

        it('drops the entry locally when the message was already drained (409)', async () => {
            const opts = createMockOptions()
            addQueued('session-1', { queueId: 'q-1', text: 'original', files: [] })
            const err = Object.assign(new Error('conflict'), { status: 409 })
            mockApiPatch.mockRejectedValue(err)
            const mgr = useSessionManager(opts)

            const ok = await mgr.editQueuedMessage('q-1', 'revised')

            expect(ok).toBe(false)
            // The row is a real message now; keeping it in the panel would be a
            // phantom the user can never act on.
            expect(getQueue('session-1')).toHaveLength(0)
            expect(mockToastShow).toHaveBeenCalledWith(
                'chat.pending.alreadySent',
                expect.objectContaining({ type: 'info' }),
            )
        })

        it('returns false without a request for an empty queue id', async () => {
            const opts = createMockOptions()
            const mgr = useSessionManager(opts)

            expect(await mgr.editQueuedMessage('', 'text')).toBe(false)
            expect(mockApiPatch).not.toHaveBeenCalled()
        })

        it('omits `files` for a text-only edit so the stored attachments survive', async () => {
            // The endpoint reads an ABSENT key as "keep the attachments" and an
            // empty array as "remove them all" — sending [] here would wipe the
            // user's images on a text-only save.
            const opts = createMockOptions()
            addQueued('session-1', { queueId: 'q-1', text: 'original', files: [{ path: '/p/a.png' }] })
            mockApiPatch.mockResolvedValue({ ok: true })
            const mgr = useSessionManager(opts)

            await mgr.editQueuedMessage('q-1', 'revised')

            expect(mockApiPatch).toHaveBeenCalledWith(
                expect.stringContaining('/api/ai/queue?session_id=session-1'),
                { queueId: 'q-1', message: 'revised' },
            )
            expect(getQueue('session-1')[0].files.map((f) => f.path)).toEqual(['/p/a.png'])
        })

        it('sends and mirrors a replaced attachment list', async () => {
            const opts = createMockOptions()
            addQueued('session-1', { queueId: 'q-1', text: 'original', files: [{ path: '/p/a.png' }] })
            mockApiPatch.mockResolvedValue({ ok: true })
            const mgr = useSessionManager(opts)

            await mgr.editQueuedMessage('q-1', 'revised', [{ path: '/p/b.png' }])

            expect(mockApiPatch).toHaveBeenCalledWith(
                expect.stringContaining('/api/ai/queue?session_id=session-1'),
                { queueId: 'q-1', message: 'revised', files: [{ path: '/p/b.png' }] },
            )
            expect(getQueue('session-1')[0].files.map((f) => f.path)).toEqual(['/p/b.png'])
        })

        it('can clear every attachment by sending an empty list', async () => {
            const opts = createMockOptions()
            addQueued('session-1', { queueId: 'q-1', text: 'original', files: [{ path: '/p/a.png' }] })
            mockApiPatch.mockResolvedValue({ ok: true })
            const mgr = useSessionManager(opts)

            await mgr.editQueuedMessage('q-1', 'revised', [])

            expect(mockApiPatch).toHaveBeenCalledWith(
                expect.stringContaining('/api/ai/queue?session_id=session-1'),
                { queueId: 'q-1', message: 'revised', files: [] },
            )
            expect(getQueue('session-1')[0].files).toEqual([])
        })

        it('addresses the PATCH at the entry\'s own session, not the active one', async () => {
            // A draft can outlive a programmatic session switch. Addressing the
            // PATCH by the ACTIVE session then names a queue that does not hold
            // this queueId: the server answers 409 ("already drained") and the
            // edit is discarded with a misleading toast.
            const opts = createMockOptions()
            addQueued('session-a', { queueId: 'q-a', text: 'original', files: [] })
            addQueued('session-b', { queueId: 'q-b', text: 'other', files: [] })
            mockCurrentSessionId.value = 'session-b'
            mockApiPatch.mockResolvedValue({ ok: true })
            const mgr = useSessionManager(opts)

            const ok = await mgr.editQueuedMessage('q-a', 'revised', undefined, 'session-a')

            expect(ok).toBe(true)
            expect(mockApiPatch).toHaveBeenCalledWith(
                expect.stringContaining('session_id=session-a'),
                { queueId: 'q-a', message: 'revised' },
            )
            expect(getQueue('session-a')[0].text).toBe('revised')
            expect(getQueue('session-b')[0].text).toBe('other',
                'the session on screen must not be touched by another session\'s edit')
        })
    })

    // ── registerIdentityActions ──

    describe('registerIdentityActions', () => {
        it('registers session actions with identity', async () => {
            const opts = createMockOptions()
            const mgr = useSessionManager(opts)

            expect(typeof mgr.registerIdentityActions).toBe('function')

            const mockExtra = {
                sendMessage: vi.fn(),
                openChatPanel: vi.fn(),
            }
            expect(() => mgr.registerIdentityActions(mockExtra)).not.toThrow()
        })
    })

    // ── forkSession ──

    describe('forkSession', () => {
        it('calls cleanup, clears input and the queue store, then delegates to forkSessionCore', async () => {
            const opts = createMockOptions()
            opts.loading.value = true
            addQueued('session-1', { queueId: 'q-fork', text: 'pending', files: [] })
            const mgr = useSessionManager(opts)

            const result = await mgr.forkSession('session-1', 42, 'agent-2')

            expect(opts.disconnectStream).toHaveBeenCalled()
            expect(opts.clearInputState).toHaveBeenCalled()
            expect(getQueue('session-1')).toHaveLength(0)
            expect(opts.forkSessionCore).toHaveBeenCalledWith('session-1', 42, 'agent-2')
            expect(result).toBe(true)
        })

        it('calls forkSessionCore without optional args', async () => {
            const opts = createMockOptions()
            const mgr = useSessionManager(opts)

            await mgr.forkSession('session-1')

            expect(opts.forkSessionCore).toHaveBeenCalledWith('session-1', undefined, undefined)
        })
    })

    // ── destroySession ──

    describe('destroySession', () => {
        it('calls cleanup, cancels running session, clears queue, then destroys the CURRENT session', async () => {
            const opts = createMockOptions()
            opts.loading.value = true
            mockRunningSessions.value = new Set(['session-1'])
            const fetchSpy = vi.spyOn(globalThis, 'fetch').mockResolvedValue({ ok: true } as Response)
            const mgr = useSessionManager(opts)

            await mgr.destroySession('session-1')

            expect(opts.disconnectStream).toHaveBeenCalled()
            expect(mockCancelChat).toHaveBeenCalledWith('session-1')
            expect(fetchSpy).toHaveBeenCalledWith(
                expect.stringContaining('/api/ai/queue?session_id=session-1'),
                { method: 'DELETE' },
            )
            expect(opts.destroySessionCore).toHaveBeenCalledWith('session-1')

            fetchSpy.mockRestore()
        })

        it('does NOT tear down the current stream when destroying a DIFFERENT session', async () => {
            // Same regression as archiveSession: a hard-delete of another session
            // must not unsubscribe the session on screen or clear its loading state.
            const opts = createMockOptions()
            opts.loading.value = true
            const streamingMsg = {
                role: 'assistant', streaming: true,
                blocks: [{ type: 'tool_use', id: 'tu-1', done: false }],
            }
            opts.messages.value = [streamingMsg]
            const fetchSpy = vi.spyOn(globalThis, 'fetch').mockResolvedValue({ ok: true } as Response)
            const mgr = useSessionManager(opts)

            await mgr.destroySession('session-2')

            expect(opts.disconnectStream).not.toHaveBeenCalled()
            expect(opts.loading.value).toBe(true)
            expect(streamingMsg.streaming).toBe(true)
            expect(streamingMsg.blocks[0].done).toBe(false)
            expect(opts.destroySessionCore).toHaveBeenCalledWith('session-2')

            fetchSpy.mockRestore()
        })
    })

    // ── destroyCurrentSession ──

    describe('destroyCurrentSession', () => {
        it('returns early if no current session', async () => {
            const opts = createMockOptions()
            mockCurrentSessionId.value = ''
            const mgr = useSessionManager(opts)

            const deleteDraft = vi.fn()
            await mgr.destroyCurrentSession(deleteDraft)

            expect(opts.destroySessionCore).not.toHaveBeenCalled()
            expect(deleteDraft).not.toHaveBeenCalled()
        })

        it('destroys current session and calls deleteDraft', async () => {
            const opts = createMockOptions()
            const fetchSpy = vi.spyOn(globalThis, 'fetch').mockResolvedValue({ ok: true } as Response)
            const mgr = useSessionManager(opts)
            const deleteDraft = vi.fn()

            await mgr.destroyCurrentSession(deleteDraft)

            expect(opts.destroySessionCore).toHaveBeenCalledWith('session-1')
            expect(deleteDraft).toHaveBeenCalledWith('session-1')

            fetchSpy.mockRestore()
        })

        it('sweeps the destroyed session\'s ask-card answers', async () => {
            const opts = createMockOptions()
            const fetchSpy = vi.spyOn(globalThis, 'fetch').mockResolvedValue({ ok: true } as Response)
            const mgr = useSessionManager(opts)
            const deleteDraft = vi.fn()

            patchAskState(askCardKey('session-1', 'tool', 'tu-1'), { supplementary: { '0': 'gone soon' } })

            await mgr.destroyCurrentSession(deleteDraft)

            expect(getAskState(askCardKey('session-1', 'tool', 'tu-1'))).toBeUndefined()

            fetchSpy.mockRestore()
        })
    })

    // ── continueFromExecution ──

    describe('continueFromExecution', () => {
        it('calls cleanup then delegates to continueFromExecutionCore', async () => {
            const opts = createMockOptions()
            opts.loading.value = true
            const switchTabFn = vi.fn()
            const mgr = useSessionManager(opts)

            const result = await mgr.continueFromExecution(1, 2, switchTabFn)

            expect(opts.disconnectStream).toHaveBeenCalled()
            expect(opts.continueFromExecutionCore).toHaveBeenCalledWith(1, 2, switchTabFn)
            expect(result).toBe(true)
        })
    })

    // ── checkContinueSession ──

    describe('checkContinueSession', () => {
        it('delegates to checkContinueSessionCore', async () => {
            const opts = createMockOptions()
            const mgr = useSessionManager(opts)

            const result = await mgr.checkContinueSession(1, 2)

            expect(opts.checkContinueSessionCore).toHaveBeenCalledWith(1, 2)
            expect(result).toEqual({ exists: false, sessionId: '' })
        })
    })

    // ── handlePendingAction toast reporting ──
    //
    // The insert action has two distinct failure flavours and they must not be
    // conflated: a benign 409 decline (attachments, turn already ended, stale
    // queueId) means "still queued, it will run later" — an INFO toast — while a
    // 5xx may have stranded the message and needs the ERROR toast telling the
    // user to resend. Treating any non-2xx as an error (the previous behaviour)
    // made the 409 path dead code and showed "action failed" for a non-failure.
    describe('handlePendingAction toast reporting', () => {
        function jsonResponse(status: number, body: unknown): Response {
            return {
                ok: status >= 200 && status < 300,
                status,
                json: async () => body,
            } as unknown as Response
        }

        it('reports a benign 409 insert decline as info, not an error', async () => {
            const fetchSpy = vi.spyOn(globalThis, 'fetch').mockResolvedValue(
                jsonResponse(409, { inserted: false, queued: true }),
            )
            const opts = createMockOptions()
            const mgr = useSessionManager(opts)

            const ok = await mgr.handlePendingAction('q1', 'insert')

            expect(ok).toBe(false)
            expect(mockToastShow).toHaveBeenCalledWith(
                'chat.pending.insertFailed',
                expect.objectContaining({ type: 'info' }),
            )
            expect(mockToastShow).not.toHaveBeenCalledWith(
                'chat.pending.actionFailed',
                expect.anything(),
            )
            fetchSpy.mockRestore()
        })

        it('reports a 500 insert failure as an error (message may be stranded)', async () => {
            const fetchSpy = vi.spyOn(globalThis, 'fetch').mockResolvedValue(
                jsonResponse(500, { msgKey: 'QueueInjectStranded' }),
            )
            const opts = createMockOptions()
            const mgr = useSessionManager(opts)

            const ok = await mgr.handlePendingAction('q1', 'insert')

            expect(ok).toBe(false)
            expect(mockToastShow).toHaveBeenCalledWith(
                'chat.pending.insertStranded',
                expect.objectContaining({ type: 'error' }),
            )
            fetchSpy.mockRestore()
        })

        it('reports a non-stranded 500 insert failure with the generic error', async () => {
            const fetchSpy = vi.spyOn(globalThis, 'fetch').mockResolvedValue(
                jsonResponse(500, { msgKey: 'SomethingElse' }),
            )
            const opts = createMockOptions()
            const mgr = useSessionManager(opts)

            const ok = await mgr.handlePendingAction('q1', 'insert')

            expect(ok).toBe(false)
            expect(mockToastShow).toHaveBeenCalledWith(
                'chat.pending.actionFailed',
                expect.objectContaining({ type: 'error' }),
            )
            fetchSpy.mockRestore()
        })

        it('reports an interrupt failure instead of failing silently', async () => {
            // Interrupt previously had NO non-2xx handling: a 500 was swallowed
            // and the click produced no feedback at all.
            const fetchSpy = vi.spyOn(globalThis, 'fetch').mockResolvedValue(
                jsonResponse(500, {}),
            )
            const opts = createMockOptions()
            const mgr = useSessionManager(opts)

            const ok = await mgr.handlePendingAction('q1', 'interrupt')

            expect(ok).toBe(false)
            expect(mockToastShow).toHaveBeenCalledWith(
                'chat.pending.actionFailed',
                expect.objectContaining({ type: 'error' }),
            )
            fetchSpy.mockRestore()
        })

        it('reports a stale interrupt (409 not_queued) with its specific message', async () => {
            const fetchSpy = vi.spyOn(globalThis, 'fetch').mockResolvedValue(
                jsonResponse(409, { interrupted: false, reason: 'not_queued' }),
            )
            const opts = createMockOptions()
            const mgr = useSessionManager(opts)

            const ok = await mgr.handlePendingAction('q1', 'interrupt')

            expect(ok).toBe(false)
            expect(mockToastShow).toHaveBeenCalledWith(
                'chat.pending.interruptNotQueued',
                expect.objectContaining({ type: 'info' }),
            )
            fetchSpy.mockRestore()
        })

        it('reports a transport failure as an error', async () => {
            const fetchSpy = vi.spyOn(globalThis, 'fetch').mockRejectedValue(new Error('offline'))
            const opts = createMockOptions()
            const mgr = useSessionManager(opts)

            const ok = await mgr.handlePendingAction('q1', 'insert')

            expect(ok).toBe(false)
            expect(mockToastShow).toHaveBeenCalledWith(
                'chat.pending.actionFailed',
                expect.objectContaining({ type: 'error' }),
            )
            fetchSpy.mockRestore()
        })

        it('drops the entry from the queue on a successful insert', async () => {
            addQueued('session-1', { queueId: 'q1', text: 'hello' })
            const fetchSpy = vi.spyOn(globalThis, 'fetch').mockResolvedValue(
                jsonResponse(200, { inserted: true, msgId: 7 }),
            )
            const opts = createMockOptions()
            const mgr = useSessionManager(opts)

            const ok = await mgr.handlePendingAction('q1', 'insert')

            expect(ok).toBe(true)
            expect(getQueue('session-1')).toHaveLength(0)
            fetchSpy.mockRestore()
        })
    })

    // ── handleMergeQueue ──
    //
    // Merging is a queue-WIDE action backed by the atomic POST
    // /api/ai/queue/merge: the backend replaces N rows with 1 in a single
    // transaction, and this device mirrors that locally without waiting for the
    // broadcast.
    describe('handleMergeQueue', () => {
        function jsonResponse(status: number, body: unknown): Response {
            return {
                ok: status >= 200 && status < 300,
                status,
                json: async () => body,
            } as unknown as Response
        }

        it('replaces the local queue with the single merged entry', async () => {
            addQueued('session-1', { queueId: 'q1', text: 'first' })
            addQueued('session-1', { queueId: 'q2', text: 'second' })
            const fetchSpy = vi.spyOn(globalThis, 'fetch').mockResolvedValue(
                jsonResponse(200, { merged: true, queueId: 'q-merged', text: 'first\n\nsecond', files: [] }),
            )
            const opts = createMockOptions()
            const mgr = useSessionManager(opts)

            const mergedId = await mgr.handleMergeQueue()

            expect(mergedId).toBe('q-merged')
            const queue = getQueue('session-1')
            expect(queue).toHaveLength(1)
            expect(queue[0].queueId).toBe('q-merged')
            expect(queue[0].text).toBe('first\n\nsecond')
            // The request carries only the session, not a queueId list.
            expect(fetchSpy).toHaveBeenCalledWith(
                expect.stringContaining('/api/ai/queue/merge?session_id=session-1'),
                expect.objectContaining({ method: 'POST' }),
            )
            fetchSpy.mockRestore()
        })

        it('is a no-op (no request) when fewer than two messages are queued', async () => {
            addQueued('session-1', { queueId: 'q1', text: 'only' })
            const fetchSpy = vi.spyOn(globalThis, 'fetch')
            const opts = createMockOptions()
            const mgr = useSessionManager(opts)

            const mergedId = await mgr.handleMergeQueue()

            expect(mergedId).toBe('')
            expect(fetchSpy).not.toHaveBeenCalled()
            expect(getQueue('session-1')).toHaveLength(1)
            fetchSpy.mockRestore()
        })

        it('leaves the queue untouched and reports an error on failure', async () => {
            addQueued('session-1', { queueId: 'q1', text: 'first' })
            addQueued('session-1', { queueId: 'q2', text: 'second' })
            const fetchSpy = vi.spyOn(globalThis, 'fetch').mockResolvedValue(
                jsonResponse(500, { msgKey: 'QueueMergeFailed' }),
            )
            const opts = createMockOptions()
            const mgr = useSessionManager(opts)

            const mergedId = await mgr.handleMergeQueue()

            expect(mergedId).toBe('')
            expect(getQueue('session-1').map((m) => m.queueId)).toEqual(['q1', 'q2'])
            expect(mockToastShow).toHaveBeenCalledWith(
                'chat.pending.mergeFailed',
                expect.objectContaining({ type: 'error' }),
            )
            fetchSpy.mockRestore()
        })
    })
    describe('reorderQueuedMessages', () => {
        function jsonResponse(status: number, body: unknown) {
            return {
                ok: status >= 200 && status < 300,
                status,
                json: async () => body,
            } as unknown as Response
        }

        it('applies the new order locally and posts the whole list', async () => {
            addQueued('session-1', { queueId: 'q1', text: 'first' })
            addQueued('session-1', { queueId: 'q2', text: 'second' })
            addQueued('session-1', { queueId: 'q3', text: 'third' })
            const fetchSpy = vi.spyOn(globalThis, 'fetch').mockResolvedValue(
                jsonResponse(200, { reordered: true, queueIds: ['q3', 'q1', 'q2'] }),
            )
            const mgr = useSessionManager(createMockOptions())

            const ok = await mgr.reorderQueuedMessages('session-1', ['q3', 'q1', 'q2'])

            expect(ok).toBe(true)
            expect(getQueue('session-1').map((m) => m.queueId)).toEqual(['q3', 'q1', 'q2'])
            // The request carries the FULL order, not a moved id: the server
            // rejects anything that is not a permutation of the current queue.
            expect(fetchSpy).toHaveBeenCalledWith(
                expect.stringContaining('/api/ai/queue/reorder?session_id=session-1'),
                expect.objectContaining({
                    method: 'POST',
                    body: JSON.stringify({ queueIds: ['q3', 'q1', 'q2'] }),
                }),
            )
            fetchSpy.mockRestore()
        })

        it('rolls back to the previous order when the server says it is stale', async () => {
            addQueued('session-1', { queueId: 'q1', text: 'first' })
            addQueued('session-1', { queueId: 'q2', text: 'second' })
            const fetchSpy = vi.spyOn(globalThis, 'fetch').mockResolvedValue(
                jsonResponse(409, { reordered: false, reason: 'stale' }),
            )
            const mgr = useSessionManager(createMockOptions())

            const ok = await mgr.reorderQueuedMessages('session-1', ['q2', 'q1'])

            expect(ok).toBe(false)
            // A refused reorder must not leave the card showing an order the
            // server never accepted.
            expect(getQueue('session-1').map((m) => m.queueId)).toEqual(['q1', 'q2'])
            expect(mockToastShow).toHaveBeenCalledWith(
                'chat.pending.reorderStale',
                expect.objectContaining({ type: 'info' }),
            )
            fetchSpy.mockRestore()
        })

        it('rolls back and reports an error on transport failure', async () => {
            addQueued('session-1', { queueId: 'q1', text: 'first' })
            addQueued('session-1', { queueId: 'q2', text: 'second' })
            const fetchSpy = vi.spyOn(globalThis, 'fetch').mockRejectedValue(new Error('offline'))
            const mgr = useSessionManager(createMockOptions())

            const ok = await mgr.reorderQueuedMessages('session-1', ['q2', 'q1'])

            expect(ok).toBe(false)
            expect(getQueue('session-1').map((m) => m.queueId)).toEqual(['q1', 'q2'])
            expect(mockToastShow).toHaveBeenCalledWith(
                'chat.pending.reorderFailed',
                expect.objectContaining({ type: 'error' }),
            )
            fetchSpy.mockRestore()
        })

        it('is a no-op (no request) for fewer than two entries', async () => {
            addQueued('session-1', { queueId: 'q1', text: 'only' })
            const fetchSpy = vi.spyOn(globalThis, 'fetch')
            const mgr = useSessionManager(createMockOptions())

            const ok = await mgr.reorderQueuedMessages('session-1', ['q1'])

            expect(ok).toBe(false)
            expect(fetchSpy).not.toHaveBeenCalled()
            fetchSpy.mockRestore()
        })
    })
})
