import { describe, expect, it, vi, beforeEach, afterEach } from 'vitest'
import { ref, nextTick } from 'vue'
import { useChatStream } from '@/composables/useChatStream'
import { forceCleanupStreamingState, chatMessageReducer } from '@/utils/chatStreamUtils'
import { addQueued, getQueue, resetQueuesForTest } from '@/composables/useMessageQueue'
import { useThinkingContent } from '@/composables/useThinkingContent'
import { useRetryNotice, clearRetryNotice } from '@/composables/useRetryNotice'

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

// ── Mock appLog ──
//
// The composable logs discarded stream events (see noteDroppedEvent). Those
// logs are the only way to tell "the backend never sent it" from "we dropped
// it", so the tests assert on them.
// vi.mock is hoisted above this module's body, so the factory cannot close over
// a plain `const` declared below it. vi.hoisted runs before the mock and gives
// the factory something initialised to reference.
const { mockAppLogW, mockAppLogI } = vi.hoisted(() => ({
  mockAppLogW: vi.fn(),
  mockAppLogI: vi.fn(),
}))
vi.mock('@/utils/appLog', async (importOriginal) => ({
  // Spread the real module so a NEW export is not undefined here (a hand-listed
  // mock silently breaks every caller that uses one the list forgot), then stub
  // diagLog: the real one POSTs, which would consume this file's fetch mocks.
  ...(await importOriginal<typeof import('@/utils/appLog')>()),
  appLog: { d: vi.fn(), i: (...args: unknown[]) => mockAppLogI(...args), w: (...args: unknown[]) => mockAppLogW(...args), e: vi.fn() },
  diagLog: vi.fn(),
}))

// ── Mock useGlobalEvents (WS) ──

let registeredEventHandler: ((event: string, data: unknown) => void) | null = null
let mockSendWsMessage: ReturnType<typeof vi.fn>
let mockConnected: ReturnType<typeof ref<boolean>>
// `isReplayingEvents` gates the onTurnBoundary hook (a replayed turn boundary
// must NOT re-anchor the unread badge). Tests flip this to exercise both paths.
let mockIsReplayingEvents: ReturnType<typeof ref<boolean>>

vi.mock('@/composables/useGlobalEvents', () => ({
  useGlobalEvents: () => ({
    onEvent: (handler: (event: string, data: unknown) => void) => {
      registeredEventHandler = handler
      return () => { registeredEventHandler = null }
    },
    sendWsMessage: mockSendWsMessage,
    connected: mockConnected,
    isReplayingEvents: mockIsReplayingEvents,
  }),
}))

// ── Mocks ──

vi.mock('@/utils/chatStreamUtils', async (importOriginal) => {
  const actual = await importOriginal()
  return {
    ...actual,
    findLastBlockOfType: (blocks: any[], type: string) =>
      [...blocks].reverse().find(b => b.type === type),
  forceCleanupStreamingState: vi.fn((messages: any[]) => {
    const msg = messages.find((m: any) => m.role === 'assistant' && m.streaming)
    if (msg) delete msg.streaming
  }),
  findStreamingMsg: vi.fn((messages: any[]) => {
    return messages.find((m: any) => m.role === 'assistant' && m.streaming)
  }),
}
})
vi.mock('@/composables/useLocale', () => ({
  gt: (key: string) => key,
}))

vi.mock('@/composables/useSessionIdentity', () => ({
  updateModeState: vi.fn(),
  updateAvailableModes: vi.fn(),
  updateCommandState: vi.fn(),
  updateThinkingEffortState: vi.fn(),
  reconcileThinkingEffort: vi.fn(),
  reconcileModelSelection: vi.fn(),
  updateAvailableThinkingEfforts: vi.fn(),
  updateUsageState: vi.fn(),
  setConfigOptions: vi.fn(),
  currentAgentId: { value: 'test-agent-1' },
  currentModelId: { value: 'test-model-1' },
}))

vi.mock('@/composables/useAgents', () => ({
  updateACPModelList: vi.fn(),
  applyResolvedModelList: vi.fn(),
}))

vi.mock('@/composables/usePlanProgress', async (importOriginal) => {
  const actual = await importOriginal() as any
  return {
    updatePlanEntries: vi.fn((entries: any[]) => { actual.updatePlanEntries(entries) }),
    clearPlanState: vi.fn(() => { actual.clearPlanState() }),
    usePlanProgress: actual.usePlanProgress,
  }
})

// ── Helpers ──

function createOptions(overrides: Record<string, any> = {}) {
  const messages = ref<any[]>([])
  return {
    messages,
    dispatch: (action: any) => { messages.value = chatMessageReducer(messages.value, action) },
    currentSessionId: ref('test-session-1'),
    currentBackend: ref('test-backend'),
    loading: ref(false),
    onRenderNeeded: vi.fn(),
    onScrollBottom: vi.fn(),
    onLoadHistory: vi.fn().mockResolvedValue(undefined),
    onMessage: vi.fn(),
    onOpen: vi.fn(),
    isOpen: ref(true),
    onParseAssistantContent: vi.fn().mockReturnValue({ blocks: [] }),
    onToast: vi.fn(),
    onNotification: vi.fn(),
    onStreamEnd: vi.fn(),
    onFileModified: vi.fn(),
    onExtractScheduledTasks: vi.fn(),
    onToolResult: vi.fn(),
    onToolUpdate: vi.fn(),
    ...overrides,
  }
}

/** Simulate a WS chat_stream event arriving via onEvent handler */
function simulateWsEvent(
  eventType: string,
  payload: Record<string, unknown>,
  sessionId = 'test-session-1',
  messageId?: number,
  streamSeq?: number,
) {
  if (!registeredEventHandler) throw new Error('No WS event handler registered')
  registeredEventHandler('chat_stream', {
    session_id: sessionId,
    event_type: eventType,
    payload,
    ...(messageId !== undefined ? { message_id: messageId } : {}),
    ...(streamSeq !== undefined ? { stream_seq: streamSeq } : {}),
  })
}

describe('useChatStream', () => {
  beforeEach(() => {
    registeredEventHandler = null
    mockSendWsMessage = vi.fn()
    mockConnected = ref(true)
    mockIsReplayingEvents = ref(false)
    mockAppLogW.mockClear()
    mockAppLogI.mockClear()
    resetQueuesForTest()
    clearRetryNotice()
  })

  afterEach(() => {
    for (const id of pendingTimers) {
      clearTimeout(id)
    }
    pendingTimers.length = 0
    for (const id of pendingIntervals) {
      clearInterval(id)
    }
    pendingIntervals.length = 0
  })

  // ── Basic streaming ──

  describe('connectStream', () => {
    it('should send subscribe message and create streaming placeholder', () => {
      const options = createOptions()
      const { connectStream } = useChatStream(options)

      connectStream('test-session-1')

      expect(mockSendWsMessage).toHaveBeenCalledWith({ type: 'subscribe', session_id: 'test-session-1' })
      const assistantMsg = options.messages.value.find(
        (m: any) => m.role === 'assistant' && m.streaming
      )
      expect(assistantMsg).toBeDefined()
      expect(assistantMsg.blocks).toEqual([])
    })

    it('should create assistant message with current backend', () => {
      const options = createOptions()
      options.currentBackend.value = 'claude-code'
      const { connectStream } = useChatStream(options)

      connectStream('test-session-1')

      const assistantMsg = options.messages.value.find(
        (m: any) => m.role === 'assistant' && m.streaming
      )
      expect(assistantMsg).toBeDefined()
      expect(assistantMsg.backend).toBe('claude-code')
    })

    it('should unsubscribe previous session before connecting new one', () => {
      const options = createOptions()
      const { connectStream } = useChatStream(options)

      connectStream('session-1')
      mockSendWsMessage.mockClear()

      // connectStream('session-2') now only unsubscribes the session it was
      // actually subscribed to ('session-1') — not currentSessionId — then
      // subscribes to session-2.
      connectStream('session-2')

      expect(mockSendWsMessage).toHaveBeenCalledWith({ type: 'unsubscribe', session_id: 'session-1' })
      expect(mockSendWsMessage).toHaveBeenCalledWith({ type: 'subscribe', session_id: 'session-2' })
    })

    it('the streaming placeholder sorts after every DB-backed message', () => {
      const options = createOptions()
      options.messages.value.push(
        { role: 'user', id: 1, content: 'A', blocks: [{ type: 'text', text: 'A' }] },
        { role: 'assistant', id: 2, content: 'A reply', blocks: [{ type: 'text', text: 'A reply' }] },
      )

      const { connectStream } = useChatStream(options)
      connectStream('test-session-1')

      // Ordering is a plain DB-id sort; the transient placeholder carries a
      // drain-* id and sorts after all DB-backed rows.
      const order = options.messages.value.map((m: any) => m.role === 'user' ? `u:${m.content}` : `a:${m.content}`)
      expect(order[0]).toBe('u:A')
      expect(order[1]).toBe('a:A reply')
      expect(order[2]).toBe('a:')
      const placeholder = options.messages.value[2]
      expect(placeholder.role).toBe('assistant')
      expect(placeholder.streaming).toBe(true)
    })

    it('a directly-sent message keeps its DB-id position after the placeholder appears', () => {
      // A direct send adopts its DB id from the POST response, so it sorts by
      // that id (not in the transient seq domain). The reply placeholder then
      // sorts after it. No anchor field is involved.
      const options = createOptions()
      options.messages.value.push(
        { role: 'user', id: 38348, content: 'old', blocks: [{ type: 'text', text: 'old' }] },
        { role: 'assistant', id: 38349, content: 'old reply', blocks: [{ type: 'text', text: 'old reply' }] },
      )
      options.dispatch({ type: 'optimistic_push', msg: {
        role: 'user', id: 38350, content: '1', blocks: [{ type: 'text', text: '1' }],
      } })

      const { connectStream } = useChatStream(options)
      connectStream('test-session-1')

      const placeholder = options.messages.value.find((m: any) => m.role === 'assistant' && m.streaming)
      expect(placeholder).toBeDefined()
      // Order: history, msg1 (id 38350), reply (transient, after all DB rows).
      const order = options.messages.value.map((m: any) => m.role === 'user' ? `u:${m.content}` : `a:${m.content}`)
      expect(order[0]).toBe('u:old')
      expect(order[1]).toBe('a:old reply')
      expect(order[2]).toBe('u:1')
      expect(order[3]).toBe('a:')
      expect(placeholder.parentQueueId).toBeUndefined()
    })

    it('adopts the bubble stream_start already opened before the send POST resolves', () => {
      // The WS routinely beats the HTTP response for a send: stream_start (and
      // the first thinking/tool frames) arrive while the POST is still in
      // flight, so connectStream runs AFTER the live bubble exists and already
      // has content. Treating that bubble as a leftover from a previous turn
      // finalized it and opened an empty replacement, orphaning everything that
      // followed — the reported symptom was a blocked permission turn whose
      // approval card never rendered.
      const options = createOptions()
      const { connectStream } = useChatStream(options)

      simulateWsEvent('stream_start', { message_id: 42 }, 'test-session-1', 42)
      simulateWsEvent('thinking', { text: 'thinking before the POST resolves' }, 'test-session-1')

      // ...now the send's POST resolves and the sender connects the stream.
      connectStream('test-session-1')

      const assistants = options.messages.value.filter((m: any) => m.role === 'assistant')
      expect(assistants.length, 'the live bubble must not be replaced by a second one').toBe(1)
      expect(assistants[0].id).toBe(42)
      expect(assistants[0].streaming).toBe(true)

      // The rest of the turn must still land on that bubble.
      simulateWsEvent('tool_use', { id: 'perm_1', name: 'PermissionApproval', input: '{}', done: false })
      const live = options.messages.value.find((m: any) => m.role === 'assistant')
      const toolBlock = (live.blocks || []).find((b: any) => b.type === 'tool_use' && b.id === 'perm_1')
      expect(toolBlock, 'a later tool frame must land on the adopted bubble').toBeDefined()
    })

    it('should reuse existing streaming message only when reuseExistingStreaming is set', () => {      const options = createOptions()
      const { connectStream } = useChatStream(options)

      // First connect creates a streaming message
      connectStream('test-session-1')
      const firstAssistant = options.messages.value.find(
        (m: any) => m.role === 'assistant' && m.streaming
      )

      // Second connect (e.g. enqueue while running) explicitly opts into reuse
      mockSendWsMessage.mockClear()
      connectStream('test-session-1', { reuseExistingStreaming: true })

      // Should still have exactly one streaming assistant (the same one)
      const streamingMsgs = options.messages.value.filter(
        (m: any) => m.role === 'assistant' && m.streaming
      )
      expect(streamingMsgs.length).toBe(1)
      expect(streamingMsgs[0]).toBe(firstAssistant)
    })

    it('starts a fresh streaming message for a new turn instead of reusing a stale one (no reply accumulation)', () => {
      const options = createOptions()
      const { connectStream } = useChatStream(options)

      // Turn 1: stream a reply
      connectStream('test-session-1')
      simulateWsEvent('content', { content: 'first reply' })
      const firstStreaming = options.messages.value.find(
        (m: any) => m.role === 'assistant' && m.streaming
      )

      // Simulate a missed 'done': the turn-1 message is still flagged streaming.
      expect(firstStreaming.streaming).toBe(true)

      // Turn 2: fresh connect (session not running) must NOT reuse the stale
      // streaming message — otherwise turn-2 content would accumulate into it.
      connectStream('test-session-1')
      simulateWsEvent('content', { content: 'second reply' })

      const assistants = options.messages.value.filter((m: any) => m.role === 'assistant')
      expect(assistants.length).toBe(2)

      const texts = assistants.map((a: any) =>
        (a.blocks || []).filter((b: any) => b.type === 'text').map((b: any) => b.text).join('')
      )
      expect(texts).toContain('first reply')
      expect(texts).toContain('second reply')
      // The two replies must live in separate messages, never concatenated.
      expect(texts.some((t: string) => t.includes('first reply') && t.includes('second reply'))).toBe(false)
    })

    it('stream_start placeholder that arrived BEFORE connectStream is reused, not duplicated as a drain-* message', () => {
      // Regression: the WS stream_start event can beat the sendMessage POST
      // response, so a DB-id placeholder already exists (empty) when
      // connectStream → ensureStreamingPlaceholder runs. The old code
      // force-finalized ANY existing streaming message, stripping its
      // streaming flag; findStreamingMsg then found nothing and created a
      // SECOND placeholder with a drain-* id. Stream events (tool_use etc.)
      // then appended onto the drain-* message, so clicking a tool sent
      // message_id=drain-* → backend 400 (InvalidMessageId) → "详情暂不可用".
      // An EMPTY streaming placeholder has no stale content to leak, so it
      // must be reused instead of finalized+duplicated.
      const options = createOptions()
      const { connectStream } = useChatStream(options)

      // Simulate the user message + stream_start arriving first (DB-id placeholder).
      options.messages.value.push(
        { role: 'user', id: 500, content: 'question', blocks: [{ type: 'text', text: 'question' }] },
      )
      simulateWsEvent('stream_start', { message_id: 501 })

      // Then the sendMessage response path calls connectStream.
      connectStream('test-session-1')
      simulateWsEvent('tool_use', { id: 'call_1', name: 'Read', done: false })

      const streaming = options.messages.value.filter((m: any) => m.role === 'assistant' && m.streaming)
      expect(streaming.length).toBe(1, 'must not create a second drain-* streaming placeholder')
      // The single streaming message must carry the DB id (501), so tool
      // detail fetches use message_id=501 instead of a drain-* id.
      expect(String(streaming[0].id)).toBe('501')
      const tools = (streaming[0].blocks || []).filter((b: any) => b.type === 'tool_use')
      expect(tools.length).toBe(1)
      expect(tools[0].id).toBe('call_1')
      // No drain-* message anywhere in the array.
      const drainMsgs = options.messages.value.filter((m: any) => typeof m.id === 'string' && m.id.startsWith('drain-'))
      expect(drainMsgs.length).toBe(0)
    })

    it('reconnecting a LIVE stream with reuse keeps one streaming message (no split reply)', () => {
      const options = createOptions()
      const { connectStream } = useChatStream(options)

      // A reply is already streaming with partial content (live turn).
      connectStream('test-session-1')
      simulateWsEvent('content', { content: 'partial ' })
      const live = options.messages.value.find((m: any) => m.role === 'assistant' && m.streaming)

      // loadHistory reconnects to the SAME live stream after a WS reconnect /
      // tab-visibility change — passes reuseExistingStreaming:true (see
      // syncSessionState). Must NOT finalize the live message or open a second
      // empty "outputting" segment.
      mockSendWsMessage.mockClear()
      connectStream('test-session-1', { reuseExistingStreaming: true })
      simulateWsEvent('content', { content: 'rest' })

      const streaming = options.messages.value.filter((m: any) => m.role === 'assistant' && m.streaming)
      expect(streaming.length).toBe(1)
      expect(streaming[0]).toBe(live)
      const text = (live.blocks || []).filter((b: any) => b.type === 'text').map((b: any) => b.text).join('')
      expect(text).toBe('partial rest')
    })

    it('reconnect after loadHistory replaces messages with a fromDB streaming message keeps ONE streaming message (no split reply)', () => {
      const options = createOptions()
      const { connectStream } = useChatStream(options)

      // Live turn: [user, assistant streaming with partial content]
      options.messages.value.push(
        { role: 'user', id: 1, content: 'question', blocks: [{ type: 'text', text: 'question' }] },
        { role: 'assistant', id: 100, content: '', blocks: [{ type: 'text', text: 'partial ' }], streaming: true, fromDB: true },
      )

      // loadHistory → syncSessionState (isRunning) reconnects to the SAME live
      // stream with reuseExistingStreaming:true. Must NOT finalize the fromDB
      // streaming message and open a second empty "outputting" segment above it.
      mockSendWsMessage.mockClear()
      connectStream('test-session-1', { reuseExistingStreaming: true })
      simulateWsEvent('content', { content: 'rest' })

      const streaming = options.messages.value.filter((m: any) => m.role === 'assistant' && m.streaming)
      expect(streaming.length).toBe(1)
      const text = (streaming[0].blocks || []).filter((b: any) => b.type === 'text').map((b: any) => b.text).join('')
      expect(text).toBe('partial rest')
      // No finalized duplicate left behind.
      const assistants = options.messages.value.filter((m: any) => m.role === 'assistant')
      expect(assistants.length).toBe(1)
    })

    it('new-turn connect still finalizes a stale streaming message instead of reusing it', () => {
      // The inverse case: a fresh connect for a NEW turn (session not running)
      // must NOT reuse a stale streaming message — otherwise the new reply's
      // content accumulates into the old one.
      const options = createOptions()
      const { connectStream } = useChatStream(options)

      options.messages.value.push(
        { role: 'user', id: 1, content: 'question', blocks: [{ type: 'text', text: 'question' }] },
        { role: 'assistant', id: 100, content: '', blocks: [{ type: 'text', text: 'stale reply' }], streaming: true },
      )

      connectStream('test-session-1')
      simulateWsEvent('content', { content: 'fresh reply' })

      const assistants = options.messages.value.filter((m: any) => m.role === 'assistant')
      expect(assistants.length).toBe(2)
      const texts = assistants.map((a: any) =>
        (a.blocks || []).filter((b: any) => b.type === 'text').map((b: any) => b.text).join('')
      )
      expect(texts).toContain('stale reply')
      expect(texts).toContain('fresh reply')
      expect(texts.some((t: string) => t.includes('stale reply') && t.includes('fresh reply'))).toBe(false)
    })

    it('does NOT claim the stale bubble holds a complete turn', () => {
      // A leftover streaming bubble exists precisely because its terminal event
      // never reached this client, so what it holds is a prefix cut at whatever
      // arrived last — not the finished turn. Claiming completeness makes
      // rebuildFromDb keep that prefix instead of the authoritative DB row, and
      // when the row was summarized the non-empty prefix then suppressed both
      // the summary and the lazy-original fetch: the reply rendered truncated at
      // a tool call until a session switch rebuilt the array.
      //
      // The safety net in useChatSession and runReload's "no longer running"
      // branch already pass false; this was the third site with the same
      // invariant and the only one still using the default.
      const forceCleanup = vi.mocked(forceCleanupStreamingState)
      forceCleanup.mockClear()

      const options = createOptions()
      const { connectStream } = useChatStream(options)
      options.messages.value.push(
        { role: 'user', id: 1, content: 'question', blocks: [{ type: 'text', text: 'question' }] },
        { role: 'assistant', id: 100, content: '', blocks: [{ type: 'text', text: 'stale reply' }], streaming: true },
      )

      connectStream('test-session-1')

      expect(forceCleanup).toHaveBeenCalled()
      const args = forceCleanup.mock.calls[0]
      expect(args[3]).toEqual({ holdsCompleteTurn: false })
    })
  })

  describe('disconnectStream', () => {
    it('should send unsubscribe message', () => {
      const options = createOptions()
      const { connectStream, disconnectStream } = useChatStream(options)

      connectStream('test-session-1')
      mockSendWsMessage.mockClear()

      disconnectStream()

      expect(mockSendWsMessage).toHaveBeenCalledWith({ type: 'unsubscribe', session_id: 'test-session-1' })
    })

    it('should be safe to call when no stream is active', () => {
      const { disconnectStream } = useChatStream(createOptions())
      expect(() => disconnectStream()).not.toThrow()
    })

    it('should not send unsubscribe when not streaming', () => {
      const options = createOptions({ currentSessionId: ref('') })
      const { disconnectStream } = useChatStream(options)

      // Never called connectStream and no session is open, so nothing is
      // subscribed — disconnectStream must not send any WS message.
      disconnectStream()

      expect(mockSendWsMessage).not.toHaveBeenCalled()
    })
  })

  // ── Subscription lifecycle (decoupled from streaming) ──

  describe('subscription lifecycle', () => {
    it('subscribe 去重：重复 subscribe 同一会话只发一次', () => {
      const options = createOptions()
      const { subscribe } = useChatStream(options)

      // The currentSessionId watch subscribes to 'test-session-1' at setup;
      // re-subscribing the SAME session must be deduped (still one subscribe).
      subscribe('test-session-1')
      subscribe('test-session-1')

      const subscribeCalls = mockSendWsMessage.mock.calls.filter(
        (c: any[]) => c[0]?.type === 'subscribe'
      )
      expect(subscribeCalls).toHaveLength(1)
      expect(subscribeCalls[0][0]).toEqual({ type: 'subscribe', session_id: 'test-session-1' })
    })

    it('resubscribe 绕过去重：已订阅同会话仍强制重发 subscribe（修复服务端订阅丢失）', () => {
      const options = createOptions()
      const { subscribe, resubscribe } = useChatStream(options)

      subscribe('test-session-1')
      mockSendWsMessage.mockClear()

      // subscribe() dedupes (no new message), resubscribe() MUST send again —
      // this is what repairs a server-side-dropped StreamHub subscription.
      subscribe('test-session-1')
      expect(mockSendWsMessage).not.toHaveBeenCalled()

      resubscribe('test-session-1')
      expect(mockSendWsMessage).toHaveBeenCalledTimes(1)
      expect(mockSendWsMessage).toHaveBeenCalledWith({ type: 'subscribe', session_id: 'test-session-1' })
    })

    it('resubscribe 空 sessionId：不发送任何消息', () => {
      const options = createOptions()
      const { resubscribe } = useChatStream(options)

      mockSendWsMessage.mockClear()
      resubscribe('')
      expect(mockSendWsMessage).not.toHaveBeenCalled()
    })

    it('resubscribe 切换目标会话：先退订旧会话再订阅新会话', () => {
      const options = createOptions()
      const { subscribe, resubscribe } = useChatStream(options)

      subscribe('s1')
      mockSendWsMessage.mockClear()
      resubscribe('s2')

      expect(mockSendWsMessage).toHaveBeenCalledWith({ type: 'unsubscribe', session_id: 's1' })
      expect(mockSendWsMessage).toHaveBeenCalledWith({ type: 'subscribe', session_id: 's2' })
    })

    it('resubscribe 在 WS 断开时调用：isSubscribed 置位，重连后恰好补发一次', async () => {
      const options = createOptions()
      const { resubscribe } = useChatStream(options)

      mockConnected.value = false
      await new Promise(r => setTimeout(r, 0))
      // While the WS is not OPEN, sendWsMessage silently drops the message —
      // but isSubscribed/subscribedSessionId are already set, so the existing
      // watch(connected) false→true handler must re-send exactly one subscribe.
      resubscribe('test-session-1')
      mockSendWsMessage.mockClear()

      mockConnected.value = true
      await new Promise(r => setTimeout(r, 0))

      const subscribeCalls = mockSendWsMessage.mock.calls.filter(
        (c: any[]) => c[0]?.type === 'subscribe' && c[0]?.session_id === 'test-session-1'
      )
      expect(subscribeCalls).toHaveLength(1)
    })

    it('打开会话即订阅：currentSessionId 变化时自动 subscribe', async () => {
      const options = createOptions({ currentSessionId: ref('') })
      useChatStream(options)

      mockSendWsMessage.mockClear()
      // Simulate a session being opened/switched to — the watch subscribes.
      options.currentSessionId.value = 'new-session-1'
      await new Promise(r => setTimeout(r, 0))

      expect(mockSendWsMessage).toHaveBeenCalledWith({ type: 'subscribe', session_id: 'new-session-1' })
    })

    it('subscribe 切换会话：先退订旧会话再订阅新会话', () => {
      const options = createOptions()
      const { subscribe } = useChatStream(options)

      subscribe('s1')
      mockSendWsMessage.mockClear()
      subscribe('s2')

      expect(mockSendWsMessage).toHaveBeenCalledWith({ type: 'unsubscribe', session_id: 's1' })
      expect(mockSendWsMessage).toHaveBeenCalledWith({ type: 'subscribe', session_id: 's2' })
    })

    it('done 事件不退订（订阅常驻）', async () => {
      const options = createOptions()
      const { connectStream, disconnectStream } = useChatStream(options)

      options.loading.value = true
      connectStream('test-session-1')
      mockSendWsMessage.mockClear()

      simulateWsEvent('done', {})

      await vi.waitFor(() => {
        expect(options.onLoadHistory).toHaveBeenCalled()
      })
      // done stops streaming but keeps the subscription — no unsubscribe sent
      expect(mockSendWsMessage).not.toHaveBeenCalledWith(
        expect.objectContaining({ type: 'unsubscribe' })
      )
      // Subscription is still live: a later explicit disconnect DOES unsubscribe.
      disconnectStream()
      expect(mockSendWsMessage).toHaveBeenCalledWith({ type: 'unsubscribe', session_id: 'test-session-1' })
    })

    it('WS 重连后重订阅（恰好一次）', async () => {
      const options = createOptions()
      const { connectStream } = useChatStream(options)

      connectStream('test-session-1')
      mockSendWsMessage.mockClear()

      mockConnected.value = false
      await new Promise(r => setTimeout(r, 0))
      mockSendWsMessage.mockClear()
      mockConnected.value = true
      await new Promise(r => setTimeout(r, 0))

      const subscribeCalls = mockSendWsMessage.mock.calls.filter(
        (c: any[]) => c[0]?.type === 'subscribe' && c[0]?.session_id === 'test-session-1'
      )
      expect(subscribeCalls).toHaveLength(1)
    })

    it('WS 重连但不活跃（未订阅）时不重订阅', async () => {
      const options = createOptions({ currentSessionId: ref('') })
      useChatStream(options)

      mockSendWsMessage.mockClear()
      mockConnected.value = false
      await new Promise(r => setTimeout(r, 0))
      mockConnected.value = true
      await new Promise(r => setTimeout(r, 50))

      expect(mockSendWsMessage).not.toHaveBeenCalledWith(
        expect.objectContaining({ type: 'subscribe' })
      )
    })

    it('disconnectStream 发送 unsubscribe', () => {
      const options = createOptions()
      const { connectStream, disconnectStream } = useChatStream(options)

      connectStream('test-session-1')
      mockSendWsMessage.mockClear()

      disconnectStream()

      expect(mockSendWsMessage).toHaveBeenCalledWith({ type: 'unsubscribe', session_id: 'test-session-1' })
    })
  })

  describe('cancelStream', () => {
    it('should send cancel message via WS when loading is true', async () => {
      const options = createOptions()
      options.loading.value = true
      const { cancelStream } = useChatStream(options)

      await cancelStream()

      expect(mockSendWsMessage).toHaveBeenCalledWith({ type: 'cancel', session_id: 'test-session-1' })
    })

    it('should not send cancel when loading is false (early return)', async () => {
      const options = createOptions()
      options.loading.value = false
      const { cancelStream } = useChatStream(options)

      await cancelStream()

      expect(mockSendWsMessage).not.toHaveBeenCalledWith(expect.objectContaining({ type: 'cancel' }))
    })

    it('should not send cancel when no sessionId (early return)', async () => {
      const options = createOptions({ currentSessionId: ref('') })
      options.loading.value = true
      const { cancelStream } = useChatStream(options)

      await cancelStream()

      expect(mockSendWsMessage).not.toHaveBeenCalled()
    })
  })

  // ── Content events ──

  describe('WS event handling — content', () => {
    it('should coalesce content events into text blocks', () => {
      const options = createOptions()
      const { connectStream } = useChatStream(options)

      connectStream('test-session-1')

      simulateWsEvent('content', { content: 'Hello ' })
      simulateWsEvent('content', { content: 'World' })

      const assistantMsg = options.messages.value.find(
        (m: any) => m.role === 'assistant' && m.streaming
      )
      const textBlocks = assistantMsg.blocks.filter((b: any) => b.type === 'text')
      expect(textBlocks.length).toBe(1)
      expect(textBlocks[0].text).toBe('Hello World')
    })

    it('should drop content events when streaming message was removed', () => {
      const options = createOptions()
      const { connectStream } = useChatStream(options)

      connectStream('test-session-1')

      // Remove the streaming message
      const idx = options.messages.value.findIndex(
        (m: any) => m.role === 'assistant' && m.streaming
      )
      options.messages.value.splice(idx, 1)

      const prevLength = options.messages.value.length
      simulateWsEvent('content', { content: 'should be dropped' })

      expect(options.messages.value.length).toBe(prevLength)
    })

    it('should ignore content events for different session', () => {
      const options = createOptions()
      const { connectStream } = useChatStream(options)

      connectStream('test-session-1')
      options.currentSessionId.value = 'other-session'

      simulateWsEvent('content', { content: 'ignored content' })

      const assistantMsg = options.messages.value.find(
        (m: any) => m.role === 'assistant' && m.streaming
      )
      const textBlocks = assistantMsg?.blocks?.filter((b: any) => b.type === 'text') || []
      expect(textBlocks.length).toBe(0)
    })
  })

  describe('WS event handling — thinking', () => {
    it('should coalesce thinking events into thinking blocks', () => {
      const options = createOptions()
      const { connectStream } = useChatStream(options)

      connectStream('test-session-1')

      simulateWsEvent('thinking', { text: 'Let me think...' })
      simulateWsEvent('thinking', { text: ' about this.' })

      const assistantMsg = options.messages.value.find(
        (m: any) => m.role === 'assistant' && m.streaming
      )
      const thinkingBlocks = assistantMsg.blocks.filter((b: any) => b.type === 'thinking')
      expect(thinkingBlocks.length).toBe(1)
      expect(thinkingBlocks[0].text).toBe('Let me think... about this.')
    })

    it('thinking_done → should mark last thinking block as done', () => {
      const options = createOptions()
      const { connectStream } = useChatStream(options)

      connectStream('test-session-1')

      simulateWsEvent('thinking', { text: 'Deep thought' })
      simulateWsEvent('thinking_done', {})

      const assistantMsg = options.messages.value.find(
        (m: any) => m.role === 'assistant' && m.streaming
      )
      const thinkingBlock = assistantMsg.blocks.find((b: any) => b.type === 'thinking')
      expect(thinkingBlock.done).toBe(true)
    })

    it('thinking_done → should mark only the LAST thinking block as done', () => {
      const options = createOptions()
      const { connectStream } = useChatStream(options)

      connectStream('test-session-1')

      // Manually push blocks to test the reverse iteration
      const assistantMsg = options.messages.value.find(
        (m: any) => m.role === 'assistant' && m.streaming
      )
      assistantMsg.blocks.push({ type: 'thinking', text: 'First thought' })
      assistantMsg.blocks.push({ type: 'text', text: 'Some content' })
      assistantMsg.blocks.push({ type: 'thinking', text: 'Second thought' })

      simulateWsEvent('thinking_done', {})

      expect(assistantMsg.blocks[0].done).toBeUndefined()
      expect(assistantMsg.blocks[2].done).toBe(true)
    })

    it('thinking_done → should do nothing when no thinking block exists', () => {
      const options = createOptions()
      const { connectStream } = useChatStream(options)

      connectStream('test-session-1')
      simulateWsEvent('content', { content: 'Hello' })

      const assistantMsg = options.messages.value.find(
        (m: any) => m.role === 'assistant' && m.streaming
      )
      const blocksLengthBefore = assistantMsg.blocks.length

      simulateWsEvent('thinking_done', {})

      expect(assistantMsg.blocks.length).toBe(blocksLengthBefore)
    })

    it('thinking_done → should call onRenderNeeded', () => {
      const options = createOptions()
      const { connectStream } = useChatStream(options)

      connectStream('test-session-1')
      simulateWsEvent('thinking', { text: 'Thinking...' })
      options.onRenderNeeded.mockClear()

      simulateWsEvent('thinking_done', {})

      expect(options.onRenderNeeded).toHaveBeenCalled()
    })

    it('thinking_done → should skip when guard fails', () => {
      const options = createOptions()
      const { connectStream } = useChatStream(options)

      connectStream('test-session-1')
      simulateWsEvent('thinking', { text: 'Thinking...' })
      options.currentSessionId.value = 'different-session'
      options.onRenderNeeded.mockClear()

      simulateWsEvent('thinking_done', {})

      expect(options.onRenderNeeded).not.toHaveBeenCalled()
    })
  })

  // ── Tool events ──

  describe('WS event handling — tool_use', () => {
    it('should handle tool_use start and done events', () => {
      const options = createOptions()
      const { connectStream } = useChatStream(options)

      connectStream('test-session-1')

      simulateWsEvent('tool_use', {
        name: 'Read',
        id: 'tool-1',
        input: { file_path: '/tmp/test.txt' },
      })

      const assistantMsg = options.messages.value.find(
        (m: any) => m.role === 'assistant' && m.streaming
      )
      const toolBlock = assistantMsg.blocks.find(
        (b: any) => b.type === 'tool_use' && b.id === 'tool-1'
      )
      expect(toolBlock).toBeDefined()
      expect(toolBlock.done).toBe(false)

      simulateWsEvent('tool_use', {
        name: 'Read',
        id: 'tool-1',
        done: true,
        status: 'success',
        summary: 'main.go',
      })

      expect(toolBlock.done).toBe(true)
      expect(toolBlock.status).toBe('success')
      expect(toolBlock.summary).toBe('main.go')
    })

    it('should update input on existing same-id block when not done', () => {
      const options = createOptions()
      const { connectStream } = useChatStream(options)

      connectStream('test-session-1')

      simulateWsEvent('tool_use', {
        name: 'Edit',
        id: 'tool-same',
        input: { file_path: '/tmp/old.txt' },
      })
      simulateWsEvent('tool_use', {
        name: 'Edit',
        id: 'tool-same',
        input: { file_path: '/tmp/new.txt', old_text: 'foo', new_text: 'bar' },
      })

      const assistantMsg = options.messages.value.find(
        (m: any) => m.role === 'assistant' && m.streaming
      )
      const toolBlock = assistantMsg.blocks.find(
        (b: any) => b.type === 'tool_use' && b.id === 'tool-same'
      )
      expect(toolBlock.input).toEqual({ file_path: '/tmp/new.txt', old_text: 'foo', new_text: 'bar' })
      expect(toolBlock.done).toBe(false)
    })

    it('should call onFileModified for a file-modifying tool when done', () => {
      const options = createOptions()
      const { connectStream } = useChatStream(options)

      connectStream('test-session-1')

      simulateWsEvent('tool_use', { name: 'Write', id: 'tool-write' })
      simulateWsEvent('tool_use', {
        name: 'Write',
        id: 'tool-write',
        done: true,
        status: 'success',
        file_path: '/tmp/newfile.txt',
      })

      expect(options.onFileModified).toHaveBeenCalledWith('/tmp/newfile.txt')
    })

    it('should call onFileModified for the builtin agent\'s lowercase write', () => {
      const options = createOptions()
      const { connectStream } = useChatStream(options)

      connectStream('test-session-1')

      simulateWsEvent('tool_use', { name: 'write', id: 'tool-write-lower' })
      simulateWsEvent('tool_use', {
        name: 'write',
        id: 'tool-write-lower',
        done: true,
        status: 'success',
        file_path: '/tmp/builtin-new.txt',
      })

      expect(options.onFileModified).toHaveBeenCalledWith('/tmp/builtin-new.txt')
    })

    it('should call onToolUpdate when onToolUpdate callback provided', () => {
      const options = createOptions()
      const { connectStream } = useChatStream(options)

      connectStream('test-session-1')

      simulateWsEvent('tool_use', { name: 'Read', id: 'tool-upd-1' })

      expect(options.onToolUpdate).toHaveBeenCalledWith('tool-upd-1')
    })
  })

  describe('WS event handling — tool_result', () => {
    it('should update existing tool_use block with matching id', () => {
      const options = createOptions()
      const { connectStream } = useChatStream(options)

      connectStream('test-session-1')

      simulateWsEvent('tool_use', { name: 'Read', id: 'tool-1', input: { file_path: '/tmp/test.txt' } })
      simulateWsEvent('tool_result', { id: 'tool-1', status: 'success' })

      const assistantMsg = options.messages.value.find(
        (m: any) => m.role === 'assistant' && m.streaming
      )
      const toolBlock = assistantMsg.blocks.find(
        (b: any) => b.type === 'tool_use' && b.id === 'tool-1'
      )
      expect(toolBlock.done).toBe(true)
      expect(toolBlock.status).toBe('success')
    })

    it('should copy duration_ms from tool_result onto the existing block', () => {
      const options = createOptions()
      const { connectStream } = useChatStream(options)

      connectStream('test-session-1')

      simulateWsEvent('tool_use', { name: 'Read', id: 'tool-dur', input: { file_path: '/tmp/test.txt' } })
      simulateWsEvent('tool_result', { id: 'tool-dur', status: 'success', duration_ms: 4200 })

      const assistantMsg = options.messages.value.find(
        (m: any) => m.role === 'assistant' && m.streaming
      )
      const toolBlock = assistantMsg.blocks.find(
        (b: any) => b.type === 'tool_use' && b.id === 'tool-dur'
      )
      expect(toolBlock.duration_ms).toBe(4200)
    })

    it('should copy duration_ms from a done tool_use event', () => {
      const options = createOptions()
      const { connectStream } = useChatStream(options)

      connectStream('test-session-1')

      simulateWsEvent('tool_use', { name: 'Read', id: 'tool-dur-2', input: { file_path: '/tmp/test.txt' } })
      simulateWsEvent('tool_use', { name: 'Read', id: 'tool-dur-2', done: true, status: 'success', duration_ms: 1500 })

      const assistantMsg = options.messages.value.find(
        (m: any) => m.role === 'assistant' && m.streaming
      )
      const toolBlock = assistantMsg.blocks.find(
        (b: any) => b.type === 'tool_use' && b.id === 'tool-dur-2'
      )
      expect(toolBlock.duration_ms).toBe(1500)
    })

    it('should do nothing if no matching tool_use block exists', () => {
      const options = createOptions()
      const { connectStream } = useChatStream(options)

      connectStream('test-session-1')

      simulateWsEvent('tool_result', { id: 'nonexistent-tool', output: 'orphan result', status: 'success' })

      const assistantMsg = options.messages.value.find(
        (m: any) => m.role === 'assistant' && m.streaming
      )
      expect(assistantMsg.blocks.length).toBe(0)
    })

    it('should call onScrollBottom and onToolResult after update', () => {
      const options = createOptions()
      const { connectStream } = useChatStream(options)

      connectStream('test-session-1')

      simulateWsEvent('tool_use', { name: 'Read', id: 'tool-3', input: { file_path: '/tmp/test.txt' } })

      const scrollCallsBefore = options.onScrollBottom.mock.calls.length
      simulateWsEvent('tool_result', { id: 'tool-3', output: 'result' })

      expect(options.onScrollBottom.mock.calls.length).toBeGreaterThan(scrollCallsBefore)
      expect(options.onToolResult).toHaveBeenCalledWith('tool-3')
    })

    // ── Chat-driven file refresh on ACP backends ──
    //
    // ACP maps a tool's TERMINAL update to `tool_result` (acp_tool.go:207-210:
    // `if tool.Done { eventType = "tool_result" }`), and the initial ToolCall is
    // emitted with Done:false. So on every acp-stdio backend — codebuddy,
    // claude, codex, qoder, kimi, … i.e. everything except the CLI ones — the
    // only event carrying `done:true` is `tool_result`. Hanging the refresh off
    // the `tool_use`+done branch alone meant the preview never auto-refreshed
    // for those backends; the fsnotify channel was the only thing left.

    it('should call onFileModified for a file-modifying tool_result (ACP terminal shape)', () => {
      const options = createOptions()
      const { connectStream } = useChatStream(options)

      connectStream('test-session-1')

      // Exactly what ACP emits: start (done:false) then terminal tool_result.
      simulateWsEvent('tool_use', { name: 'Edit', id: 'acp-edit-1', done: false })
      simulateWsEvent('tool_result', {
        id: 'acp-edit-1',
        name: 'Edit',
        status: 'success',
        file_path: '/tmp/acp-target.txt',
      })

      expect(options.onFileModified).toHaveBeenCalledWith('/tmp/acp-target.txt')
    })

    it('falls back to the live block for name/file_path when tool_result omits them', () => {
      const options = createOptions()
      const { connectStream } = useChatStream(options)

      connectStream('test-session-1')

      // The start event carries the path (slim WS events include file_path) and
      // the terminal frame only reports id+status — the common ACP shape.
      simulateWsEvent('tool_use', {
        name: 'Write',
        id: 'acp-write-1',
        done: false,
        file_path: '/tmp/from-block.txt',
      })
      simulateWsEvent('tool_result', { id: 'acp-write-1', status: 'success' })

      expect(options.onFileModified).toHaveBeenCalledWith('/tmp/from-block.txt')
    })

    it('does not call onFileModified for a non-file-modifying tool_result', () => {
      const options = createOptions()
      const { connectStream } = useChatStream(options)

      connectStream('test-session-1')

      simulateWsEvent('tool_use', { name: 'Read', id: 'acp-read-1', done: false, file_path: '/tmp/read.txt' })
      simulateWsEvent('tool_result', { id: 'acp-read-1', name: 'Read', status: 'success', file_path: '/tmp/read.txt' })

      expect(options.onFileModified).not.toHaveBeenCalled()
    })

    it('does not fire twice when a backend emits both done tool_use and tool_result', () => {
      const options = createOptions()
      const { connectStream } = useChatStream(options)

      connectStream('test-session-1')

      // Some backends (CLI stream-json) mark the tool_use itself done AND the
      // debouncer forwards a terminal frame; the preview must refresh once.
      simulateWsEvent('tool_use', { name: 'Edit', id: 'both-1', done: false })
      simulateWsEvent('tool_use', { name: 'Edit', id: 'both-1', done: true, file_path: '/tmp/both.txt' })
      simulateWsEvent('tool_result', { id: 'both-1', name: 'Edit', status: 'success', file_path: '/tmp/both.txt' })

      expect(options.onFileModified).toHaveBeenCalledTimes(1)
    })
  })

  describe('WS event handling — metadata', () => {
    it('should set metadata on streaming message', () => {
      const options = createOptions()
      const { connectStream } = useChatStream(options)

      connectStream('test-session-1')

      simulateWsEvent('metadata', { model: 'gpt-4', tokens: 42 })

      const assistantMsg = options.messages.value.find(
        (m: any) => m.role === 'assistant' && m.streaming
      )
      expect(assistantMsg.metadata).toEqual({ model: 'gpt-4', tokens: 42 })
    })

    it('should not set metadata when guard fails (session changed)', () => {
      const options = createOptions()
      const { connectStream } = useChatStream(options)

      connectStream('test-session-1')
      options.currentSessionId.value = 'different-session'

      simulateWsEvent('metadata', { model: 'gpt-4', tokens: 42 })

      const assistantMsg = options.messages.value.find(
        (m: any) => m.role === 'assistant' && m.streaming
      )
      expect(assistantMsg.metadata).toBeUndefined()
    })
  })

  // ── Done / Cancelled / Error ──

  describe('WS event handling — done', () => {
    it('should stop streaming and load history on done (subscription kept)', async () => {
      const options = createOptions()
      const { connectStream } = useChatStream(options)

      options.loading.value = true
      connectStream('test-session-1')
      mockSendWsMessage.mockClear()

      simulateWsEvent('done', {})

      // done stops streaming but keeps the persistent subscription — no
      // unsubscribe is sent (the session stays subscribed while open).
      expect(mockSendWsMessage).not.toHaveBeenCalled()
      expect(options.onLoadHistory).toHaveBeenCalled()
    })

    it('should set loading to false after done', async () => {
      const options = createOptions()
      const { connectStream } = useChatStream(options)

      options.loading.value = true
      connectStream('test-session-1')

      simulateWsEvent('done', {})

      await vi.waitFor(() => {
        expect(options.loading.value).toBe(false)
      })
    })

    it('should call onStreamEnd with done', async () => {
      const options = createOptions()
      const { connectStream } = useChatStream(options)

      options.loading.value = true
      connectStream('test-session-1')

      simulateWsEvent('done', {})

      await vi.waitFor(() => {
        expect(options.onStreamEnd).toHaveBeenCalledWith('done', { replayed: false })
      })
    })

    it('tags a replayed done as catch-up so the host can suppress the chime', async () => {
      // The server replays the buffered terminal frame after a reconnect (or an
      // app restart with the same client id). The turn ended while this client
      // was disconnected, so the host must not announce it — this is the
      // remaining half of #728: the replay arrives AFTER the app is visible, so
      // deferring hidden-page chimes never covered it.
      const options = createOptions()
      const { connectStream } = useChatStream(options)

      options.loading.value = true
      connectStream('test-session-1')
      mockIsReplayingEvents.value = true

      simulateWsEvent('done', {})

      await vi.waitFor(() => {
        expect(options.onStreamEnd).toHaveBeenCalledWith('done', { replayed: true })
      })
      // Finalization itself must still happen — this is the only terminal frame.
      expect(options.loading.value).toBe(false)
      expect(options.onLoadHistory).toHaveBeenCalled()
    })

    it('does not raise the "reply finished" toast for a replayed done', async () => {
      const options = createOptions({ isOpen: ref(false) })
      const { connectStream } = useChatStream(options)

      options.loading.value = true
      connectStream('test-session-1')
      mockIsReplayingEvents.value = true

      simulateWsEvent('content', { content: 'Done reply' })
      simulateWsEvent('done', {})

      await vi.waitFor(() => {
        expect(options.loading.value).toBe(false)
      })
      expect(options.onNotification).not.toHaveBeenCalled()
    })

    it('should call onMessage after done', async () => {
      const options = createOptions()
      const { connectStream } = useChatStream(options)

      options.loading.value = true
      connectStream('test-session-1')

      simulateWsEvent('done', {})

      await vi.waitFor(() => {
        expect(options.onMessage).toHaveBeenCalled()
      })
    })

    it('should not modify loading when session changed before done', async () => {
      const options = createOptions()
      const { connectStream } = useChatStream(options)

      options.loading.value = true
      connectStream('test-session-1')
      options.currentSessionId.value = 'different-session'

      simulateWsEvent('done', {})

      // Guard rejected the event — loading stays true
      expect(options.loading.value).toBe(true)
      expect(options.onLoadHistory).not.toHaveBeenCalled()
    })

    it('should not call onStreamEnd when guard fails on done', () => {
      const options = createOptions()
      const { connectStream } = useChatStream(options)

      options.loading.value = true
      connectStream('test-session-1')
      options.currentSessionId.value = 'different-session'

      simulateWsEvent('done', {})

      expect(options.onStreamEnd).not.toHaveBeenCalled()
    })

    it('should NOT call onToast but still call onNotification when isOpen=false on done', async () => {
      const options = createOptions({ isOpen: ref(false) })
      const { connectStream } = useChatStream(options)

      options.loading.value = true
      connectStream('test-session-1')

      simulateWsEvent('content', { content: 'Done reply' })
      simulateWsEvent('done', {})

      await vi.waitFor(() => {
        expect(options.onNotification).toHaveBeenCalled()
      })
      // Completion popover replaced the in-app toast bubble — no onToast
      expect(options.onToast).not.toHaveBeenCalled()
    })

    it('should call onRenderNeeded(true) after loadHistory resolves to re-render Mermaid on final DOM', async () => {
      const options = createOptions()
      const { connectStream } = useChatStream(options)

      options.loading.value = true
      connectStream('test-session-1')
      // Clear calls from connectStream
      options.onRenderNeeded.mockClear()

      simulateWsEvent('done', {})

      await vi.waitFor(() => {
        expect(options.onLoadHistory).toHaveBeenCalled()
      })
      // Wait for the .then() callback to execute after loadHistory resolves
      await vi.waitFor(() => {
        const forceFullCalls = options.onRenderNeeded.mock.calls.filter((c: any[]) => c[0] === true)
        // Fix for #387: onRenderNeeded(true) called from onLoadHistory().then()
        // (the mocked _forceCleanupStreamingState doesn't call onRenderNeeded)
        expect(forceFullCalls.length).toBeGreaterThanOrEqual(1)
      })
    })
  })

  describe('WS event handling — replay_done', () => {
    it('should call onRenderNeeded(true) after loadHistory resolves to re-render Mermaid', async () => {
      const options = createOptions()
      const { connectStream } = useChatStream(options)

      options.loading.value = true
      connectStream('test-session-1')

      simulateWsEvent('replay_done', {})

      await vi.waitFor(() => {
        expect(options.onLoadHistory).toHaveBeenCalled()
      })
      await vi.waitFor(() => {
        const forceFullCalls = options.onRenderNeeded.mock.calls.filter((c: any[]) => c[0] === true)
        // Fix for #387: onRenderNeeded(true) after loadHistory resolves
        expect(forceFullCalls.length).toBeGreaterThanOrEqual(1)
      })
    })
  })

  describe('WS event handling — cancelled', () => {
    it('should stop streaming and mark message as cancelled (subscription kept)', () => {
      const options = createOptions()
      const { connectStream } = useChatStream(options)

      options.loading.value = true
      connectStream('test-session-1')
      mockSendWsMessage.mockClear()

      simulateWsEvent('cancelled', {})

      // cancelled stops streaming but keeps the persistent subscription.
      expect(mockSendWsMessage).not.toHaveBeenCalled()
      const assistantMsg = options.messages.value.find(
        (m: any) => m.role === 'assistant'
      )
      expect(assistantMsg.cancelled).toBe(true)
      expect(options.loading.value).toBe(false)
      expect(options.onStreamEnd).toHaveBeenCalledWith('cancelled', { replayed: false })
    })

    it('should not affect new session when cancelled arrives for old session', () => {
      const options = createOptions()
      const stream = useChatStream(options)

      options.loading.value = true
      stream.connectStream('test-session-1')
      mockSendWsMessage.mockClear()

      // Switch to new session
      options.currentSessionId.value = 'session-2'
      stream.connectStream('session-2')
      mockSendWsMessage.mockClear()

      // Stale cancelled event for old session (session_id doesn't match)
      simulateWsEvent('cancelled', {}, 'test-session-1')

      // New session should not be affected
      expect(options.loading.value).toBe(true)
      expect(options.onStreamEnd).not.toHaveBeenCalledWith('cancelled')
    })

    it('should not call onStreamEnd when guard fails on cancelled', () => {
      const options = createOptions()
      const { connectStream } = useChatStream(options)

      options.loading.value = true
      connectStream('test-session-1')
      options.currentSessionId.value = 'different-session'

      simulateWsEvent('cancelled', {})

      expect(options.onStreamEnd).not.toHaveBeenCalled()
    })

    it('clears loading when cancelled arrives with no streaming placeholder', () => {
      // Reproduces the "spinner never stops" hang: if the assistant placeholder
      // is gone by the time the terminal event arrives (e.g. a reload replaced
      // the array, or the placeholder was already finalized by an earlier
      // path), findStreamingMsg returns undefined. Returning early there
      // skipped loading.value = false, so the stop button stayed armed and the
      // loading indicator never cleared until the user switched sessions.
      const options = createOptions()
      const { connectStream } = useChatStream(options)

      options.loading.value = true
      connectStream('test-session-1')
      // Simulate the placeholder being absent when the event is handled.
      options.messages.value = []

      simulateWsEvent('cancelled', {})

      expect(options.loading.value).toBe(false)
      expect(options.onStreamEnd).toHaveBeenCalledWith('cancelled', { replayed: false })
    })

    it('resyncs from the DB on cancelled, like done/error', async () => {
      // Regression: 'cancelled' was the ONLY terminal branch that skipped
      // onLoadHistory(). The backend persists a warning/error block for a
      // failed turn but streams it only as a non-terminal warning; when the
      // turn ends as 'cancelled' the placeholder is empty, so
      // forceCleanupStreamingState REMOVES it entirely and the user saw no
      // assistant message at all until an unrelated reload rebuilt the array
      // (the reported "AI output finished with no reply until I switch away
      // and back"). done/error/replay_done all resync for the same reason.
      const options = createOptions()
      const { connectStream } = useChatStream(options)

      options.loading.value = true
      connectStream('test-session-1')
      options.onLoadHistory.mockClear()

      simulateWsEvent('cancelled', {})

      await vi.waitFor(() => {
        expect(options.onLoadHistory).toHaveBeenCalled()
      })
    })

    it('clears loading when done arrives with no streaming placeholder', () => {
      // The same hang would exist on the completion path if a placeholder were
      // absent. 'done' has no placeholder guard, so this pins the behavior both
      // terminal events must share.
      const options = createOptions()
      const { connectStream } = useChatStream(options)

      options.loading.value = true
      connectStream('test-session-1')
      options.messages.value = []

      simulateWsEvent('done', {})

      expect(options.loading.value).toBe(false)
      expect(options.onStreamEnd).toHaveBeenCalledWith('done', { replayed: false })
    })
  })

  describe('WS event handling — error', () => {
    it('should stop streaming and call onStreamEnd with error (subscription kept)', () => {
      const options = createOptions()
      const { connectStream } = useChatStream(options)

      options.loading.value = true
      connectStream('test-session-1')
      mockSendWsMessage.mockClear()

      simulateWsEvent('error', { error: 'session not running' })

      // error stops streaming but keeps the persistent subscription.
      expect(mockSendWsMessage).not.toHaveBeenCalled()
      expect(options.onStreamEnd).toHaveBeenCalledWith('error', { replayed: false })
    })

    it('should call onLoadHistory on error', () => {
      const options = createOptions()
      const { connectStream } = useChatStream(options)

      options.loading.value = true
      connectStream('test-session-1')

      simulateWsEvent('error', { error: 'session not running' })

      expect(options.onLoadHistory).toHaveBeenCalled()
    })

    it('should not call onStreamEnd when guard fails on error', () => {
      const options = createOptions()
      const { connectStream } = useChatStream(options)

      options.loading.value = true
      connectStream('test-session-1')
      options.currentSessionId.value = 'different-session'

      simulateWsEvent('error', { error: 'session not running' })

      // Error disconnects before guard check, but guard prevents onLoadHistory/onStreamEnd
      expect(options.onStreamEnd).not.toHaveBeenCalledWith('error')
    })

    it('should call onRenderNeeded(true) after loadHistory resolves to re-render Mermaid', async () => {
      const options = createOptions()
      const { connectStream } = useChatStream(options)

      options.loading.value = true
      connectStream('test-session-1')

      simulateWsEvent('error', { error: 'session not running' })

      await vi.waitFor(() => {
        expect(options.onLoadHistory).toHaveBeenCalled()
      })
      await vi.waitFor(() => {
        const forceFullCalls = options.onRenderNeeded.mock.calls.filter((c: any[]) => c[0] === true)
        // Fix for #387: onRenderNeeded(true) after loadHistory resolves
        expect(forceFullCalls.length).toBeGreaterThanOrEqual(1)
      })
    })
  })

  // ── Warning event ──

  describe('WS event handling — warning', () => {
    it('should add warning block to streaming message', () => {
      const options = createOptions()
      const { connectStream } = useChatStream(options)

      connectStream('test-session-1')

      simulateWsEvent('warning', { text: 'Rate limited', reason: 'too_many_requests' })

      const assistantMsg = options.messages.value.find(
        (m: any) => m.role === 'assistant' && m.streaming
      )
      const warningBlock = assistantMsg.blocks.find((b: any) => b.type === 'warning')
      expect(warningBlock).toBeDefined()
      expect(warningBlock.text).toBe('Rate limited')
      expect(warningBlock.reason).toBe('too_many_requests')
    })

    it('should skip onRenderNeeded when isOpen=false', () => {
      const options = createOptions({ isOpen: ref(false) })
      const { connectStream } = useChatStream(options)

      connectStream('test-session-1')
      options.onRenderNeeded.mockClear()

      simulateWsEvent('warning', { text: 'Rate limited' })

      const assistantMsg = options.messages.value.find(
        (m: any) => m.role === 'assistant' && m.streaming
      )
      expect(assistantMsg.blocks.some((b: any) => b.type === 'warning')).toBe(true)
      expect(options.onRenderNeeded).not.toHaveBeenCalled()
    })
  })

  // ── Queue events ──

  describe('WS event handling — queue_drain', () => {
    it('should create new streaming assistant placeholder', () => {
      const options = createOptions()
      const { connectStream } = useChatStream(options)

      connectStream('test-session-1')

      simulateWsEvent('queue_drain', { sessionId: 'test-session-1', queueId: 'q-1', messageId: 3 })

      const streaming = options.messages.value.filter((m: any) => m.role === 'assistant' && m.streaming)
      expect(streaming).toHaveLength(1)
      expect(streaming[0].blocks).toEqual([])
    })

    it('should drop the queue entry by queueId (it is not in the messages array)', () => {
      const options = createOptions()
      addQueued('test-session-1', { queueId: 'q-abc', text: 'queued msg', files: [] })

      const { connectStream } = useChatStream(options)
      connectStream('test-session-1')

      expect(getQueue('test-session-1')).toHaveLength(1)
      simulateWsEvent('queue_drain', { sessionId: 'test-session-1', queueId: 'q-abc', messageId: 3 })

      expect(getQueue('test-session-1')).toHaveLength(0)
    })

    it('should not modify messages when session changed', () => {
      const options = createOptions()
      const { connectStream } = useChatStream(options)

      connectStream('test-session-1')
      options.messages.value.push({
        role: 'user', content: 'existing msg', blocks: [{ type: 'text', text: 'existing msg' }],
        createdAt: new Date().toISOString(),
      })

      options.currentSessionId.value = 'different-session'
      const msgCountBefore = options.messages.value.length

      simulateWsEvent('queue_drain', { sessionId: 'test-session-1', queueId: 'q-1', messageId: 3 })

      expect(options.messages.value.length).toBe(msgCountBefore)
    })

    it('should finalize old streaming and create new streaming assistant', () => {
      const options = createOptions()
      const { connectStream } = useChatStream(options)

      connectStream('test-session-1')

      const streamingMsg = options.messages.value.find((m: any) => m.role === 'assistant' && m.streaming)
      streamingMsg.content = ''
      streamingMsg.blocks = [{ type: 'text', text: 'A reply content' }]

      simulateWsEvent('queue_drain', { sessionId: 'test-session-1', queueId: 'q-1', messageId: 3 })

      const finalizedMsg = options.messages.value.find((m: any) => m.blocks?.[0]?.text === 'A reply content')
      expect(finalizedMsg).toBeDefined()
      expect(finalizedMsg.streaming).toBeUndefined()

      const newStreaming = options.messages.value.find((m: any) => m.role === 'assistant' && m.streaming)
      expect(newStreaming).toBeDefined()
      expect(newStreaming.blocks).toEqual([])
    })

    it('should create new streaming assistant with correct backend', () => {
      const options = createOptions()
      options.currentBackend.value = 'claude-code'
      const { connectStream } = useChatStream(options)

      connectStream('test-session-1')

      simulateWsEvent('queue_drain', { sessionId: 'test-session-1', queueId: 'q-1', messageId: 3 })

      const newStreaming = options.messages.value.find((m: any) => m.role === 'assistant' && m.streaming)
      expect(newStreaming).toBeDefined()
      expect(newStreaming.backend).toBe('claude-code')
    })

    it('calls onTurnBoundary for a LIVE drain of the current session', () => {
      // The hook backs the unread-badge fix: the previous reply just finalized
      // (its completed_at now past last_read_at), so the host re-anchors
      // last_read_at while the user is present.
      const onTurnBoundary = vi.fn()
      const options = createOptions({ onTurnBoundary })
      const { connectStream } = useChatStream(options)
      connectStream('test-session-1')

      simulateWsEvent('queue_drain', { sessionId: 'test-session-1', queueId: 'q-1', messageId: 3 })

      expect(onTurnBoundary).toHaveBeenCalledTimes(1)
      expect(onTurnBoundary).toHaveBeenCalledWith('test-session-1')
    })

    it('does NOT call onTurnBoundary when the drain event is a replay', () => {
      // A replayed drain means the user was disconnected while it happened, so
      // the unread badge must survive — the host must not re-anchor.
      const onTurnBoundary = vi.fn()
      const options = createOptions({ onTurnBoundary })
      const { connectStream } = useChatStream(options)
      connectStream('test-session-1')
      mockIsReplayingEvents.value = true

      simulateWsEvent('queue_drain', { sessionId: 'test-session-1', queueId: 'q-1', messageId: 3 })

      expect(onTurnBoundary).not.toHaveBeenCalled()
    })

    it('does NOT call onTurnBoundary for a different session', () => {
      const onTurnBoundary = vi.fn()
      const options = createOptions({ onTurnBoundary })
      const { connectStream } = useChatStream(options)
      connectStream('test-session-1')

      simulateWsEvent('queue_drain', { sessionId: 'other-session', queueId: 'q-1', messageId: 3 })

      expect(onTurnBoundary).not.toHaveBeenCalled()
    })
  })

  describe('WS event handling — stream_finalize turn boundary (group member)', () => {
    // A group run finalizes one member at a time (stream_finalize) and only the
    // terminal `done` fires at the very end. Each member finalize stamps its
    // completed_at, making the session unread for the rest of the run, so the
    // host must re-anchor on each member finalize — the exact same boundary as
    // queue_drain. These mirror the queue_drain cases above. The boundary hook
    // fires before the placeholder lookup, so no placeholder is required.
    it('calls onTurnBoundary for a LIVE member finalize of the current session', () => {
      const onTurnBoundary = vi.fn()
      const options = createOptions({ onTurnBoundary })
      const { connectStream } = useChatStream(options)
      connectStream('test-session-1')

      simulateWsEvent('stream_finalize', { message_id: 42 })

      expect(onTurnBoundary).toHaveBeenCalledTimes(1)
      expect(onTurnBoundary).toHaveBeenCalledWith('test-session-1')
    })

    it('does NOT call onTurnBoundary when the member finalize is a replay', () => {
      const onTurnBoundary = vi.fn()
      const options = createOptions({ onTurnBoundary })
      const { connectStream } = useChatStream(options)
      connectStream('test-session-1')
      mockIsReplayingEvents.value = true

      simulateWsEvent('stream_finalize', { message_id: 42 })

      expect(onTurnBoundary).not.toHaveBeenCalled()
    })

    it('auto-speaks a LIVE member finalize but not a replayed one', () => {
      // onMemberFinalize exists to read THIS speaker's reply aloud. A replayed
      // finalize means the member spoke while this client was disconnected, so
      // reading it on return is the same stale announcement as a replayed done.
      const onMemberFinalize = vi.fn()
      const options = createOptions({ onMemberFinalize })
      useChatStream(options)

      simulateWsEvent('stream_start', { message_id: 42 })
      simulateWsEvent('content', { content: 'A says' }, 'test-session-1', 42)
      simulateWsEvent('stream_finalize', { message_id: 42 })
      expect(onMemberFinalize).toHaveBeenCalledTimes(1)
      expect(onMemberFinalize).toHaveBeenCalledWith(42)

      onMemberFinalize.mockClear()
      simulateWsEvent('stream_start', { message_id: 43 })
      simulateWsEvent('content', { content: 'B says' }, 'test-session-1', 43)
      mockIsReplayingEvents.value = true
      simulateWsEvent('stream_finalize', { message_id: 43 })
      expect(onMemberFinalize).not.toHaveBeenCalled()
    })

    it('does NOT call onTurnBoundary for a different session', () => {
      const onTurnBoundary = vi.fn()
      const options = createOptions({ onTurnBoundary })
      const { connectStream } = useChatStream(options)
      connectStream('test-session-1')

      simulateWsEvent('stream_finalize', { message_id: 42 }, 'other-session')

      expect(onTurnBoundary).not.toHaveBeenCalled()
    })
  })

  describe('WS event handling — queue_cancel', () => {
    it('should remove the matching queue entries', () => {
      const options = createOptions()
      addQueued('test-session-1', { queueId: 'pending-1', text: 'A', files: [] })
      addQueued('test-session-1', { queueId: 'pending-2', text: 'B', files: [] })

      const { connectStream } = useChatStream(options)
      connectStream('test-session-1')

      simulateWsEvent('queue_cancel', { sessionId: 'test-session-1', queueIds: ['pending-1', 'pending-2'] })

      expect(getQueue('test-session-1')).toHaveLength(0)
    })

    it('should ignore event for different session', () => {
      const options = createOptions()
      addQueued('test-session-1', { queueId: 'pending-1', text: 'A', files: [] })

      const { connectStream } = useChatStream(options)
      connectStream('test-session-1')

      simulateWsEvent('queue_cancel', { sessionId: 'different-session', queueIds: ['pending-1'] })

      expect(getQueue('test-session-1')).toHaveLength(1)
    })

    it('should call onRenderNeeded after removing', () => {
      const options = createOptions()
      addQueued('test-session-1', { queueId: 'pending-1', text: 'A', files: [] })

      const { connectStream } = useChatStream(options)
      connectStream('test-session-1')
      options.onRenderNeeded.mockClear()

      simulateWsEvent('queue_cancel', { sessionId: 'test-session-1', queueIds: ['pending-1'] })

      expect(options.onRenderNeeded).toHaveBeenCalled()
    })
  })

  describe('WS event handling — queue_reordered', () => {
    it('applies the whole order another device dropped', () => {
      const options = createOptions()
      addQueued('test-session-1', { queueId: 'q1', text: 'A', files: [] })
      addQueued('test-session-1', { queueId: 'q2', text: 'B', files: [] })
      addQueued('test-session-1', { queueId: 'q3', text: 'C', files: [] })

      const { connectStream } = useChatStream(options)
      connectStream('test-session-1')

      simulateWsEvent('queue_reordered', { sessionId: 'test-session-1', queueIds: ['q3', 'q1', 'q2'] })

      expect(getQueue('test-session-1').map((m) => m.queueId)).toEqual(['q3', 'q1', 'q2'])
      expect(options.onRenderNeeded).toHaveBeenCalled()
    })

    it('ignores a reorder for a different session', () => {
      const options = createOptions()
      addQueued('test-session-1', { queueId: 'q1', text: 'A', files: [] })
      addQueued('test-session-1', { queueId: 'q2', text: 'B', files: [] })

      const { connectStream } = useChatStream(options)
      connectStream('test-session-1')

      simulateWsEvent('queue_reordered', { sessionId: 'other-session', queueIds: ['q2', 'q1'] })

      expect(getQueue('test-session-1').map((m) => m.queueId)).toEqual(['q1', 'q2'])
    })
  })

  describe('WS event handling — queue_inject', () => {
    it('should drop the queue entry without opening a new reply', () => {
      // Insert joins the RUNNING turn, so unlike queue_drain it must not create
      // a new assistant placeholder — the reply in flight continues.
      const options = createOptions()
      options.messages.value.push({
        role: 'assistant', id: 2, content: '', streaming: true,
        blocks: [], createdAt: new Date().toISOString(),
      })
      addQueued('test-session-1', { queueId: 'pending-inj', text: 'A', files: [] })

      const { connectStream } = useChatStream(options)
      connectStream('test-session-1')

      simulateWsEvent('queue_inject', { sessionId: 'test-session-1', queueId: 'pending-inj', messageId: 99 })

      expect(getQueue('test-session-1')).toHaveLength(0)
      // No second assistant bubble was opened.
      const assistantMsgs = options.messages.value.filter((m: any) => m.role === 'assistant')
      expect(assistantMsgs).toHaveLength(1)
    })

    it('should ignore event for a different session', () => {
      const options = createOptions()
      addQueued('test-session-1', { queueId: 'pending-inj', text: 'A', files: [] })

      const { connectStream } = useChatStream(options)
      connectStream('test-session-1')

      simulateWsEvent('queue_inject', { sessionId: 'other-session', queueId: 'pending-inj', messageId: 99 })

      expect(getQueue('test-session-1')).toHaveLength(1)
    })

    it('should call onRenderNeeded after dropping the entry', () => {
      const options = createOptions()
      addQueued('test-session-1', { queueId: 'pending-inj', text: 'A', files: [] })

      const { connectStream } = useChatStream(options)
      connectStream('test-session-1')
      options.onRenderNeeded.mockClear()

      simulateWsEvent('queue_inject', { sessionId: 'test-session-1', queueId: 'pending-inj', messageId: 99 })

      expect(options.onRenderNeeded).toHaveBeenCalled()
    })
  })

  describe('WS event handling — user_message', () => {
    it('should insert user message from another device', () => {
      const options = createOptions()
      options.messages.value.push({
        role: 'assistant', content: '', blocks: [], streaming: true,
        createdAt: new Date().toISOString(),
      })

      const { connectStream } = useChatStream(options)
      // This is a live-stream scenario: the pre-pushed streaming assistant is the
      // current active reply, so reuse it.
      connectStream('test-session-1', { reuseExistingStreaming: true })
      options.onRenderNeeded.mockClear()

      simulateWsEvent('user_message', { messageId: 42, content: 'hello from phone' })

      // User message inserted before streaming assistant
      expect(options.messages.value).toHaveLength(2)
      expect(options.messages.value[0].role).toBe('user')
      expect(options.messages.value[0].content).toBe('hello from phone')
      expect(options.messages.value[0].id).toBe(42)
      expect(options.messages.value[0]._remote).toBe(true)
      expect(options.messages.value[1].role).toBe('assistant')
    })

    it('should deduplicate by DB message ID', () => {
      const options = createOptions()
      options.messages.value.push({
        role: 'user', id: 42, content: 'existing msg',
        blocks: [{ type: 'text', text: 'existing msg' }],
        createdAt: new Date().toISOString(),
      })

      const { connectStream } = useChatStream(options)
      connectStream('test-session-1')

      simulateWsEvent('user_message', { messageId: 42, content: 'existing msg' })

      // No duplicate — same DB ID
      const userMsgs = options.messages.value.filter((m: any) => m.role === 'user')
      expect(userMsgs).toHaveLength(1)
    })

    it('should deduplicate by content for non-pending messages', () => {
      const options = createOptions()
      options.messages.value.push({
        role: 'user', id: 10, content: 'hello',
        blocks: [{ type: 'text', text: 'hello' }],
        createdAt: new Date().toISOString(),
      })

      const { connectStream } = useChatStream(options)
      connectStream('test-session-1')

      simulateWsEvent('user_message', { messageId: 0, content: 'hello' })

      // No duplicate — same content already present (not pending)
      const userMsgs = options.messages.value.filter((m: any) => m.role === 'user')
      expect(userMsgs).toHaveLength(1)
    })

    it('a materialized queued message is removed from the queue store and rendered inline', () => {
      // A queued message is not in the messages array until its user_message
      // event arrives. That event carries the queueId, so the handler drops the
      // queue entry and renders the message inline (DB id adopted).
      const options = createOptions()
      addQueued('test-session-1', { queueId: 'pending-abc', text: 'hello', files: [] })

      const { connectStream } = useChatStream(options)
      connectStream('test-session-1')

      simulateWsEvent('user_message', { messageId: 42, content: 'hello', queueId: 'pending-abc' })

      expect(getQueue('test-session-1')).toHaveLength(0)
      const userMsgs = options.messages.value.filter((m: any) => m.role === 'user')
      expect(userMsgs).toHaveLength(1)
      expect(userMsgs[0].id).toBe(42)
    })

    it('a materialized queued self-echo is rendered (not skipped)', () => {
      // The sender's own optimistic bubble lives in the QUEUE STORE, not the
      // messages array, so the usual self-echo skip would hide it. The queueId
      // match wins: drop the entry and render the message.
      const options = createOptions()
      localStorage.setItem('clawbench_client_id', 'my-device-123')
      addQueued('test-session-1', { queueId: 'pending-abc', text: 'hello', files: [] })

      const { connectStream } = useChatStream(options)
      connectStream('test-session-1')

      simulateWsEvent('user_message', { messageId: 42, content: 'hello', queueId: 'pending-abc', senderClientId: 'my-device-123' })

      expect(getQueue('test-session-1')).toHaveLength(0)
      const userMsgs = options.messages.value.filter((m: any) => m.role === 'user')
      expect(userMsgs).toHaveLength(1)
      expect(userMsgs[0].content).toBe('hello')
      localStorage.removeItem('clawbench_client_id')
    })

    it('a non-queued self-echo is skipped (directly-sent bubble already exists)', () => {
      // sendMessageNow already pushed the optimistic bubble, so the echo must
      // not render a duplicate. The echo also ADOPTS the DB id (see the race
      // test below) — here the bubble already carries a numeric id, so the
      // adoption is a no-op and the bubble is left untouched.
      const options = createOptions()
      const { connectStream } = useChatStream(options)
      localStorage.setItem('clawbench_client_id', 'my-device-123')
      options.dispatch({ type: 'optimistic_push', msg: {
        role: 'user', id: 7, content: '1', blocks: [{ type: 'text', text: '1' }],
      } })
      connectStream('test-session-1')

      simulateWsEvent('user_message', { messageId: 42, content: '1', queueId: 'pending-1', senderClientId: 'my-device-123' })

      const userMsgs = options.messages.value.filter((m: any) => m.role === 'user')
      expect(userMsgs).toHaveLength(1)
      // Already adopted: the echo's adoption finds no string-id match → no-op.
      expect(userMsgs[0].id).toBe(7)
      localStorage.removeItem('clawbench_client_id')
    })

    it('a direct-send self-echo adopts the DB id so the reply cannot flash above its question', () => {
      // Reported symptom: for a moment the assistant bubble appears ABOVE the
      // just-sent user message, then the order corrects itself.
      //
      // The backend emits user_message (carrying queueId + messageId) BEFORE it
      // launches the run goroutine that emits stream_start (handler/chat.go).
      // The optimistic bubble pushed by sendMessageNow is still TRANSIENT (string
      // id) until the POST response resolves, so it sorts after every DB-backed
      // message. When stream_start gives the placeholder its numeric DB id, the
      // reply sorts ABOVE the still-transient question. The POST response later
      // adopts the question's id and the order self-corrects — the flash.
      //
      // Adopting the id from the echo (the earliest authoritative id signal,
      // emitted before stream_start) closes the window.
      const options = createOptions()
      localStorage.setItem('clawbench_client_id', 'my-device-123')
      useChatStream(options)

      // Optimistic direct-send bubble: transient string id, POST still pending.
      options.dispatch({ type: 'optimistic_push', msg: {
        role: 'user', id: 'pending-1', queueId: 'pending-1', content: 'q',
        blocks: [{ type: 'text', text: 'q' }], seq: 10,
      } })

      // The self-echo arrives first (the backend emits it before the run).
      simulateWsEvent('user_message', {
        messageId: 200, content: 'q', queueId: 'pending-1', senderClientId: 'my-device-123',
      })

      const users = options.messages.value.filter((m: any) => m.role === 'user')
      expect(users).toHaveLength(1, 'the echo must not duplicate the optimistic bubble')
      expect(users[0].id).toBe(200)

      // stream_start then gives the reply placeholder its own DB id (202).
      simulateWsEvent('stream_start', { message_id: 202 })

      const order = options.messages.value.map((m: any) =>
        m.role === 'user' ? `u:${m.content}` : `a:${m.id}`
      )
      expect(order).toEqual(['u:q', 'a:202'])
      localStorage.removeItem('clawbench_client_id')
    })

    it('a queued message from another device (queueId not in the store) renders as a remote bubble', () => {
      // Another device enqueued it; we have no local queue entry, so it is a
      // remote message and must render. Its queueId is preserved as
      // _remoteQueueId for later matching.
      const options = createOptions()
      options.messages.value.push({
        role: 'assistant', content: '', blocks: [], streaming: true,
        createdAt: new Date().toISOString(),
      })

      const { connectStream } = useChatStream(options)
      connectStream('test-session-1')

      simulateWsEvent('user_message', { messageId: 99, content: '2', queueId: 'pending-2', senderClientId: 'other-device-456' })

      const msg2 = options.messages.value.find((m: any) => m.role === 'user')
      expect(msg2).toBeDefined()
      expect(msg2.id).toBe(99)
      expect(msg2._remoteQueueId).toBe('pending-2')
    })

    it('should push to end when no streaming assistant message exists', () => {
      const options = createOptions()

      const { connectStream } = useChatStream(options)
      connectStream('test-session-1')

      // connectStream creates a streaming placeholder, so there's already 1 assistant message
      // Clear messages to simulate a scenario with no streaming assistant
      options.messages.value.length = 0

      simulateWsEvent('user_message', { messageId: 0, content: 'from phone' })

      expect(options.messages.value).toHaveLength(1)
      expect(options.messages.value[0].role).toBe('user')
      expect(options.messages.value[0].content).toBe('from phone')
      expect(options.messages.value[0]._remote).toBe(true)
      // Temporary ID when messageId is 0
      expect(typeof options.messages.value[0].id).toBe('string')
      expect(options.messages.value[0].id.startsWith('remote-')).toBe(true)
    })

    it('should include file attachments', () => {
      const options = createOptions()

      const { connectStream } = useChatStream(options)
      connectStream('test-session-1')

      simulateWsEvent('user_message', {
        messageId: 55,
        content: 'check this file',
        files: [{ path: '/tmp/a.go', isDir: false }],
      })

      expect(options.messages.value[0].files).toEqual([{ path: '/tmp/a.go', isDir: false }])
    })

    it('should ignore event for different session', () => {
      const options = createOptions()

      const { connectStream } = useChatStream(options)
      connectStream('test-session-1')

      simulateWsEvent('user_message', { messageId: 1, content: 'hello' }, 'different-session')

      // Only the streaming placeholder from connectStream, no user message added
      const userMsgs = options.messages.value.filter((m: any) => m.role === 'user')
      expect(userMsgs).toHaveLength(0)
    })

    it('should skip self-echo when senderClientId matches own clientId', () => {
      // Set a known clientId in localStorage
      localStorage.setItem('clawbench_client_id', 'my-device-123')

      const options = createOptions()
      options.messages.value.push({
        role: 'assistant', content: '', blocks: [], streaming: true,
        createdAt: new Date().toISOString(),
      })

      const { connectStream } = useChatStream(options)
      connectStream('test-session-1')

      // Simulate a user_message from this same device
      simulateWsEvent('user_message', { messageId: 42, content: 'my own msg', senderClientId: 'my-device-123' })

      // No user message inserted — self-echo skipped
      const userMsgs = options.messages.value.filter((m: any) => m.role === 'user')
      expect(userMsgs).toHaveLength(0)

      localStorage.removeItem('clawbench_client_id')
    })

    it('should not skip when senderClientId is different from own clientId', () => {
      localStorage.setItem('clawbench_client_id', 'my-device-123')

      const options = createOptions()
      options.messages.value.push({
        role: 'assistant', content: '', blocks: [], streaming: true,
        createdAt: new Date().toISOString(),
      })

      const { connectStream } = useChatStream(options)
      connectStream('test-session-1')

      // Simulate a user_message from a different device
      simulateWsEvent('user_message', { messageId: 42, content: 'other device msg', senderClientId: 'other-device-456' })

      const userMsgs = options.messages.value.filter((m: any) => m.role === 'user')
      expect(userMsgs).toHaveLength(1)
      expect(userMsgs[0].content).toBe('other device msg')

      localStorage.removeItem('clawbench_client_id')
    })

    it('should store queueId for precise drain matching', () => {
      const options = createOptions()
      options.messages.value.push({
        role: 'assistant', content: '', blocks: [], streaming: true,
        createdAt: new Date().toISOString(),
      })

      const { connectStream } = useChatStream(options)
      connectStream('test-session-1', { reuseExistingStreaming: true })

      simulateWsEvent('user_message', { messageId: 0, content: 'queued msg', queueId: 'pending-abc123' })

      const userMsg = options.messages.value.find((m: any) => m.role === 'user')
      expect(userMsg._remoteQueueId).toBe('pending-abc123')
    })

    it('queue_added (from another device) inserts into the queue store, not the message list', () => {
      const options = createOptions()
      const { connectStream } = useChatStream(options)
      connectStream('test-session-1')
      const before = options.messages.value.length

      simulateWsEvent('queue_added', { queueId: 'q-remote', text: 'remote queued', senderClientId: 'other-device' })

      expect(getQueue('test-session-1')).toHaveLength(1)
      expect(getQueue('test-session-1')[0].text).toBe('remote queued')
      // No conversation message was added.
      expect(options.messages.value.length).toBe(before)
    })

    it('queue_added self-echo is skipped (the optimistic entry is already in the store)', () => {
      const options = createOptions()
      localStorage.setItem('clawbench_client_id', 'my-device-123')
      const { connectStream } = useChatStream(options)
      connectStream('test-session-1')

      simulateWsEvent('queue_added', { queueId: 'q-mine', text: 'mine', senderClientId: 'my-device-123' })

      expect(getQueue('test-session-1')).toHaveLength(0)
      localStorage.removeItem('clawbench_client_id')
    })
  })

  describe('WS event handling — system_message', () => {
    it('appends a role=system row for a membership event', () => {
      const options = createOptions()
      const { connectStream } = useChatStream(options)
      connectStream('test-session-1')

      simulateWsEvent('system_message', { messageId: 7, content: 'A 加入了讨论' })

      const sysMsgs = options.messages.value.filter((m: any) => m.role === 'system')
      expect(sysMsgs).toHaveLength(1)
      expect(sysMsgs[0].content).toBe('A 加入了讨论')
      expect(sysMsgs[0].id).toBe(7)
      // It must NOT be rendered as a user bubble.
      expect(options.messages.value.filter((m: any) => m.role === 'user')).toHaveLength(0)
    })

    it('deduplicates by DB message id (a replayed delivery renders once)', () => {
      const options = createOptions()
      const { connectStream } = useChatStream(options)
      connectStream('test-session-1')

      simulateWsEvent('system_message', { messageId: 7, content: 'A 加入了讨论' })
      simulateWsEvent('system_message', { messageId: 7, content: 'A 加入了讨论' })

      expect(options.messages.value.filter((m: any) => m.role === 'system')).toHaveLength(1)
    })

    it('drops a system_message for a different session', () => {
      const options = createOptions()
      const { connectStream } = useChatStream(options)
      connectStream('test-session-1')

      simulateWsEvent('system_message', { messageId: 7, content: 'elsewhere' }, 'other-session')

      expect(options.messages.value.filter((m: any) => m.role === 'system')).toHaveLength(0)
    })
  })

  // ── ACP state events ──

  describe('WS event handling — ACP state events', () => {
    describe('mode_update', () => {
      it('should call updateModeState with currentModeId and availableModes', async () => {
        const { updateModeState } = await import('@/composables/useSessionIdentity')
        ;(updateModeState as any).mockClear()

        const options = createOptions()
        const { connectStream } = useChatStream(options)
        connectStream('test-session-1')

        simulateWsEvent('mode_update', {
          currentModeId: 'code',
          availableModes: [
            { id: 'ask', name: 'Ask' },
            { id: 'code', name: 'Code' },
          ],
        })

        expect(updateModeState).toHaveBeenCalledWith('code', [
          { id: 'ask', name: 'Ask' },
          { id: 'code', name: 'Code' },
        ])
      })

      it('should skip when no currentModeId and no availableModes', async () => {
        const { updateModeState } = await import('@/composables/useSessionIdentity')
        ;(updateModeState as any).mockClear()

        const options = createOptions()
        const { connectStream } = useChatStream(options)
        connectStream('test-session-1')

        simulateWsEvent('mode_update', { currentModeId: '', availableModes: [] })

        expect(updateModeState).not.toHaveBeenCalled()
      })

      it('should skip when guard fails', async () => {
        const { updateModeState } = await import('@/composables/useSessionIdentity')
        ;(updateModeState as any).mockClear()

        const options = createOptions()
        const { connectStream } = useChatStream(options)
        connectStream('test-session-1')
        options.currentSessionId.value = 'different-session'

        simulateWsEvent('mode_update', { currentModeId: 'code', availableModes: [{ id: 'code', name: 'Code' }] })

        expect(updateModeState).not.toHaveBeenCalled()
      })
    })

    describe('config_update', () => {
      // config_update is an AGENT-level snapshot (shared by every session of
      // the agent), so its currentValueId is not authoritative for this
      // session. Adopting it moved the chip to another session's mode and,
      // because config_update is not persisted, made the wrong value look
      // transient (switching away and back restored the DB value). Only the
      // available lists may be applied here; current values come from
      // mode_update / thinking_effort_update.
      it('with category=mode → updates available modes but NOT the current mode', async () => {
        const { updateModeState, updateAvailableModes } = await import('@/composables/useSessionIdentity')
        ;(updateModeState as any).mockClear()
        ;(updateAvailableModes as any).mockClear()

        const options = createOptions()
        const { connectStream } = useChatStream(options)
        connectStream('test-session-1')

        simulateWsEvent('config_update', {
          currentValueId: 'architect',
          options: [{
            category: 'mode',
            values: [{ id: 'ask', name: 'Ask' }, { id: 'architect', name: 'Architect' }],
          }],
        })

        expect(updateAvailableModes).toHaveBeenCalledWith([
          { id: 'ask', name: 'Ask' },
          { id: 'architect', name: 'Architect' },
        ])
        expect(updateModeState).not.toHaveBeenCalled()
      })

      it('with id=mode → updates available modes but NOT the current mode', async () => {
        const { updateModeState, updateAvailableModes } = await import('@/composables/useSessionIdentity')
        ;(updateModeState as any).mockClear()
        ;(updateAvailableModes as any).mockClear()

        const options = createOptions()
        const { connectStream } = useChatStream(options)
        connectStream('test-session-1')

        simulateWsEvent('config_update', {
          currentValueId: 'code',
          options: [{
            id: 'mode',
            values: [{ id: 'code', name: 'Code' }],
          }],
        })

        expect(updateAvailableModes).toHaveBeenCalledWith([{ id: 'code', name: 'Code' }])
        expect(updateModeState).not.toHaveBeenCalled()
      })

      it('with non-mode category → touches neither mode list nor mode selection', async () => {
        const { updateModeState, updateAvailableModes } = await import('@/composables/useSessionIdentity')
        ;(updateModeState as any).mockClear()
        ;(updateAvailableModes as any).mockClear()

        const options = createOptions()
        const { connectStream } = useChatStream(options)
        connectStream('test-session-1')

        simulateWsEvent('config_update', {
          options: [{ category: 'other', values: [{ id: 'x', name: 'X' }] }],
        })

        expect(updateModeState).not.toHaveBeenCalled()
        expect(updateAvailableModes).not.toHaveBeenCalled()
      })

      it('should use value id as name fallback for available modes', async () => {
        const { updateAvailableModes } = await import('@/composables/useSessionIdentity')
        ;(updateAvailableModes as any).mockClear()

        const options = createOptions()
        const { connectStream } = useChatStream(options)
        connectStream('test-session-1')

        simulateWsEvent('config_update', {
          currentValueId: 'ask',
          options: [{
            category: 'mode',
            values: [{ id: 'ask' }], // no name field
          }],
        })

        expect(updateAvailableModes).toHaveBeenCalledWith([{ id: 'ask', name: 'ask' }])
      })

      it('with thought_level category → updates available levels but NOT the current level', async () => {
        const { updateThinkingEffortState, updateAvailableThinkingEfforts } = await import('@/composables/useSessionIdentity')
        ;(updateThinkingEffortState as any).mockClear()
        ;(updateAvailableThinkingEfforts as any).mockClear()

        const options = createOptions()
        const { connectStream } = useChatStream(options)
        connectStream('test-session-1')

        simulateWsEvent('config_update', {
          currentValueId: 'high',
          options: [{
            category: 'thought_level',
            values: [
              { id: 'low', name: 'Low' },
              { id: 'high', name: 'High' },
            ],
          }],
        })

        expect(updateAvailableThinkingEfforts).toHaveBeenCalledWith([
          { id: 'low', name: 'Low' },
          { id: 'high', name: 'High' },
        ])
        expect(updateThinkingEffortState).not.toHaveBeenCalled()
      })
    })

    describe('config_options_update', () => {
      // Agent-declared generic options (codex fast-mode, issue #634) replace the
      // whole list: it is per-model, so a merge would keep a toggle visible for
      // a model that no longer offers it.
      it('replaces the generic option list', async () => {
        const { setConfigOptions } = await import('@/composables/useSessionIdentity')
        ;(setConfigOptions as any).mockClear()

        const options = createOptions()
        const { connectStream } = useChatStream(options)
        connectStream('test-session-1')

        simulateWsEvent('config_options_update', {
          options: [{
            configId: 'fast-mode',
            name: 'Fast mode',
            description: '1.5x speed, increased usage',
            category: 'model_config',
            currentValueId: 'on',
            values: [{ id: 'off', name: 'Off' }, { id: 'on', name: 'On' }],
          }],
        })

        expect(setConfigOptions).toHaveBeenCalledTimes(1)
        expect(setConfigOptions).toHaveBeenCalledWith([{
          configId: 'fast-mode',
          name: 'Fast mode',
          description: '1.5x speed, increased usage',
          category: 'model_config',
          currentValueId: 'on',
          values: [{ id: 'off', name: 'Off' }, { id: 'on', name: 'On' }],
        }])
      })

      it('ignores a malformed payload', async () => {
        const { setConfigOptions } = await import('@/composables/useSessionIdentity')
        ;(setConfigOptions as any).mockClear()

        const options = createOptions()
        const { connectStream } = useChatStream(options)
        connectStream('test-session-1')

        simulateWsEvent('config_options_update', { options: 'nope' })

        expect(setConfigOptions).not.toHaveBeenCalled()
      })
    })

    describe('thinking_effort_update', () => {
      // A WS event carries the AGENT's own value, so it must go through
      // reconcileThinkingEffort with userPicked=false (issue #552): adopting it
      // verbatim made the agent's per-model default look like the user's choice
      // and overwrote the remembered per-model pick.
      it('reconciles with currentId and levels, flagged as agent-reported', async () => {
        const { reconcileThinkingEffort } = await import('@/composables/useSessionIdentity')
        ;(reconcileThinkingEffort as any).mockClear()

        const options = createOptions()
        const { connectStream } = useChatStream(options)
        connectStream('test-session-1')

        simulateWsEvent('thinking_effort_update', {
          currentId: 'medium',
          availableLevels: [
            { id: 'low', name: 'Low' },
            { id: 'medium', name: 'Medium' },
            { id: 'high', name: 'High' },
          ],
        })

        expect(reconcileThinkingEffort).toHaveBeenCalledWith('medium', [
          { id: 'low', name: 'Low' },
          { id: 'medium', name: 'Medium' },
          { id: 'high', name: 'High' },
        ], 'test-agent-1', 'test-model-1', false)
      })

      it('reconciles when only currentId present (bug fix: symmetric with mode_update)', async () => {
        const { reconcileThinkingEffort } = await import('@/composables/useSessionIdentity')
        ;(reconcileThinkingEffort as any).mockClear()

        const options = createOptions()
        const { connectStream } = useChatStream(options)
        connectStream('test-session-1')

        simulateWsEvent('thinking_effort_update', { currentId: 'low' })

        expect(reconcileThinkingEffort).toHaveBeenCalledWith('low', [], 'test-agent-1', 'test-model-1', false)
      })

      it('should use id as name fallback', async () => {
        const { reconcileThinkingEffort } = await import('@/composables/useSessionIdentity')
        ;(reconcileThinkingEffort as any).mockClear()

        const options = createOptions()
        const { connectStream } = useChatStream(options)
        connectStream('test-session-1')

        simulateWsEvent('thinking_effort_update', {
          currentId: 'high',
          availableLevels: [{ id: 'high' }],
        })

        expect(reconcileThinkingEffort).toHaveBeenCalledWith('high', [{ id: 'high', name: 'high' }], 'test-agent-1', 'test-model-1', false)
      })

      it('should skip when no currentId and no availableLevels', async () => {
        const { reconcileThinkingEffort } = await import('@/composables/useSessionIdentity')
        ;(reconcileThinkingEffort as any).mockClear()

        const options = createOptions()
        const { connectStream } = useChatStream(options)
        connectStream('test-session-1')

        simulateWsEvent('thinking_effort_update', { currentId: '', availableLevels: [] })

        expect(reconcileThinkingEffort).not.toHaveBeenCalled()
      })

      it('should skip when guard fails', async () => {
        const { reconcileThinkingEffort } = await import('@/composables/useSessionIdentity')
        ;(reconcileThinkingEffort as any).mockClear()

        const options = createOptions()
        const { connectStream } = useChatStream(options)
        connectStream('test-session-1')
        options.currentSessionId.value = 'different-session'

        simulateWsEvent('thinking_effort_update', { currentId: 'high', availableLevels: [{ id: 'high', name: 'High' }] })

        expect(reconcileThinkingEffort).not.toHaveBeenCalled()
      })
    })

    describe('commands_update', () => {
      it('should call updateCommandState with commands array', async () => {
        const { updateCommandState } = await import('@/composables/useSessionIdentity')
        ;(updateCommandState as any).mockClear()

        const options = createOptions()
        const { connectStream } = useChatStream(options)
        connectStream('test-session-1')

        simulateWsEvent('commands_update', {
          commands: [
            { name: '/help', description: 'Show help' },
            { name: '/compact', description: 'Compact context', inputHint: '[instructions]' },
          ],
        })

        expect(updateCommandState).toHaveBeenCalledWith([
          { name: '/help', description: 'Show help' },
          { name: '/compact', description: 'Compact context', inputHint: '[instructions]' },
        ])
      })

      it('should not call when commands is not an array', async () => {
        const { updateCommandState } = await import('@/composables/useSessionIdentity')
        ;(updateCommandState as any).mockClear()

        const options = createOptions()
        const { connectStream } = useChatStream(options)
        connectStream('test-session-1')

        simulateWsEvent('commands_update', { commands: 'not-an-array' })

        expect(updateCommandState).not.toHaveBeenCalled()
      })
    })

    describe('model_list_update', () => {
      it('should call updateACPModelList with agent ID and models', async () => {
        const { updateACPModelList } = await import('@/composables/useAgents')
        ;(updateACPModelList as any).mockClear()

        const options = createOptions()
        const { connectStream } = useChatStream(options)
        connectStream('test-session-1')

        simulateWsEvent('model_list_update', {
          models: [{ id: 'gpt-4', name: 'GPT-4' }, { id: 'gpt-3.5', name: 'GPT-3.5' }],
          currentModelId: 'gpt-4',
        })

        expect(updateACPModelList).toHaveBeenCalledWith('test-agent-1', [
          { id: 'gpt-4', name: 'GPT-4' },
          { id: 'gpt-3.5', name: 'GPT-3.5' },
        ], 'gpt-4')
      })

      it('re-resolves the session model against the new list', async () => {
        const { reconcileModelSelection } = await import('@/composables/useSessionIdentity')
        ;(reconcileModelSelection as any).mockClear()

        const options = createOptions()
        const { connectStream } = useChatStream(options)
        connectStream('test-session-1')

        simulateWsEvent('model_list_update', {
          resolvedModels: [{ id: 'gpt-4', name: 'GPT-4', default: true }],
          currentModelId: 'gpt-4',
        })

        // A list that no longer contains the session's model must not leave the
        // chip on a dead id.
        expect(reconcileModelSelection).toHaveBeenCalledWith('test-agent-1')
      })

      it('should not call when models is empty', async () => {
        const { updateACPModelList } = await import('@/composables/useAgents')
        ;(updateACPModelList as any).mockClear()

        const options = createOptions()
        const { connectStream } = useChatStream(options)
        connectStream('test-session-1')

        simulateWsEvent('model_list_update', { models: [], currentModelId: '' })

        expect(updateACPModelList).not.toHaveBeenCalled()
      })

      it('should not call when agentId is empty', async () => {
        const { updateACPModelList } = await import('@/composables/useAgents')
        const { currentAgentId } = await import('@/composables/useSessionIdentity')
        ;(updateACPModelList as any).mockClear()
        const origAgentId = currentAgentId.value
        currentAgentId.value = ''

        const options = createOptions()
        const { connectStream } = useChatStream(options)
        connectStream('test-session-1')

        simulateWsEvent('model_list_update', {
          models: [{ id: 'gpt-4', name: 'GPT-4' }],
          currentModelId: 'gpt-4',
        })

        expect(updateACPModelList).not.toHaveBeenCalled()
        currentAgentId.value = origAgentId
      })
    })

    describe('plan_update', () => {
      it('should update plan entries', async () => {
        const { clearPlanState } = await import('@/composables/usePlanProgress')
        clearPlanState()

        const options = createOptions()
        const { connectStream } = useChatStream(options)
        connectStream('test-session-1')

        simulateWsEvent('plan_update', {
          entries: [
            { content: 'Analyze code', priority: 'high', status: 'completed' },
            { content: 'Refactor', priority: 'high', status: 'in_progress' },
            { content: 'Test', priority: 'medium', status: 'pending' },
          ],
        })

        const { usePlanProgress } = await import('@/composables/usePlanProgress')
        const { planEntries, hasPlan } = usePlanProgress()
        expect(hasPlan.value).toBe(true)
        expect(planEntries.value).toHaveLength(3)
        expect(planEntries.value[1].content).toBe('Refactor')
      })

      it('should ignore plan_update when guard fails', async () => {
        const { clearPlanState } = await import('@/composables/usePlanProgress')
        clearPlanState()

        const options = createOptions()
        const { connectStream } = useChatStream(options)
        connectStream('test-session-1')
        options.currentSessionId.value = 'different-session'

        simulateWsEvent('plan_update', {
          entries: [{ content: 'Task', priority: 'high', status: 'pending' }],
        })

        const { usePlanProgress } = await import('@/composables/usePlanProgress')
        const { hasPlan } = usePlanProgress()
        expect(hasPlan.value).toBe(false)
      })

      it('should skip plan_update when entries is not an array', async () => {
        const { clearPlanState } = await import('@/composables/usePlanProgress')
        clearPlanState()

        const options = createOptions()
        const { connectStream } = useChatStream(options)
        connectStream('test-session-1')

        simulateWsEvent('plan_update', { entries: 'not-an-array' })

        const { usePlanProgress } = await import('@/composables/usePlanProgress')
        const { hasPlan } = usePlanProgress()
        expect(hasPlan.value).toBe(false)
      })
    })

    describe('usage_update', () => {
      it('should call updateUsageState when size > 0', async () => {
        const { updateUsageState } = await import('@/composables/useSessionIdentity')
        ;(updateUsageState as any).mockClear()

        const options = createOptions()
        const { connectStream } = useChatStream(options)
        connectStream('test-session-1')

        simulateWsEvent('usage_update', { size: 200000, used: 50000, cost: 0.5, currency: 'USD', inputTokens: 100, outputTokens: 200 })

        expect(updateUsageState).toHaveBeenCalledWith(50000, 200000, 0.5, 'USD', 'test-session-1', 100, 200, undefined, undefined, undefined, undefined, undefined, undefined, undefined, undefined, undefined)
      })

      it('should forward per-agent _meta extensions (CodeBuddy cache/credit/usageByCategory)', async () => {
        const { updateUsageState } = await import('@/composables/useSessionIdentity')
        ;(updateUsageState as any).mockClear()

        const options = createOptions()
        const { connectStream } = useChatStream(options)
        connectStream('test-session-1')

        simulateWsEvent('usage_update', {
          size: 200000, used: 29495,
          inputTokens: 29495, outputTokens: 3,
          cacheHitTokens: 8192, cacheMissTokens: 21303, cacheCreationTokens: 0,
          credit: 1.48,
          usageByCategory: { tools: 22701, conversation: 3894 },
        })

        expect(updateUsageState).toHaveBeenCalledWith(
          29495, 200000, undefined, undefined, 'test-session-1',
          29495, 3, undefined, undefined, undefined, undefined,
          0, 8192, 21303, 1.48, { tools: 22701, conversation: 3894 },
        )
      })

      // Credit-only frames (CodeBuddy generation tools and team-member turns)
      // carry used=0/size=0. Dropping them here would lose the billing
      // entirely; the window is protected one layer down by updateUsageState,
      // which keeps a known size when the incoming one is 0.
      it('forwards a cost-only frame (size 0) so its credit is not lost', async () => {
        const { updateUsageState } = await import('@/composables/useSessionIdentity')
        ;(updateUsageState as any).mockClear()

        const options = createOptions()
        const { connectStream } = useChatStream(options)
        connectStream('test-session-1')

        simulateWsEvent('usage_update', { size: 0, used: 0, credit: 12.5 })

        expect(updateUsageState).toHaveBeenCalledWith(
          0, 0, undefined, undefined, 'test-session-1',
          undefined, undefined, undefined, undefined, undefined, undefined,
          undefined, undefined, undefined, 12.5, undefined,
        )
      })
    })
  })

  // ── Stream start event ──

  describe('WS event handling — stream_start', () => {
    it('should set message id on streaming message', () => {
      const options = createOptions()
      const { connectStream } = useChatStream(options)

      connectStream('test-session-1')

      simulateWsEvent('stream_start', { message_id: 42 })

      const assistantMsg = options.messages.value.find(
        (m: any) => m.role === 'assistant' && m.streaming
      )
      expect(assistantMsg.id).toBe(42)
    })

    it('creates a placeholder when no streaming message exists (event-driven)', () => {
      // No connectStream call — the placeholder must be created purely from the
      // stream_start event (e.g. client opened the session mid-stream).
      const options = createOptions()
      useChatStream(options)

      simulateWsEvent('stream_start', { message_id: 77 })

      const assistantMsg = options.messages.value.find(
        (m: any) => m.role === 'assistant' && m.streaming
      )
      expect(assistantMsg).toBeDefined()
      expect(assistantMsg.id).toBe(77)
      expect(assistantMsg.content).toBe('')
      expect(assistantMsg.blocks).toEqual([])
    })

    it('stream_start adopts the DB id on the placeholder; ordering is by DB id', () => {
      const options = createOptions()
      useChatStream(options)
      options.dispatch({ type: 'optimistic_push', msg: {
        role: 'user', id: 100, content: 'older', blocks: [{ type: 'text', text: 'older' }],
      } })

      simulateWsEvent('stream_start', { message_id: 202 })

      const assistantMsg = options.messages.value.find(
        (m: any) => m.role === 'assistant' && m.streaming
      )
      expect(assistantMsg).toBeDefined()
      expect(assistantMsg.id).toBe(202)
      // The placeholder sorts by its DB id (202), after the question (100).
      const order = options.messages.value.map((m: any) =>
        m.role === 'user' ? `u:${m.content}` : `a:${m.id}`
      )
      expect(order).toEqual(['u:older', 'a:202'])
    })

    it('stream_start creates placeholder without anchor when no user messages', () => {
      const options = createOptions()
      useChatStream(options)

      simulateWsEvent('stream_start', { message_id: 88 })

      const assistantMsg = options.messages.value.find(
        (m: any) => m.role === 'assistant' && m.streaming
      )
      expect(assistantMsg).toBeDefined()
      expect(assistantMsg.id).toBe(88)
      expect(assistantMsg.parentQueueId).toBeUndefined()
    })

    it('stream_start with a queue_id still uses the message_id for identity and DB-id order', () => {
      // The payload's queue_id is no longer an anchor (the reply is ordered by
      // its DB id). A recovery create-path where the question bubble has not
      // arrived yet still lands correctly because 202 > 100.
      const options = createOptions()
      useChatStream(options)
      options.dispatch({ type: 'optimistic_push', msg: {
        role: 'user', id: 100, content: 'older', blocks: [{ type: 'text', text: 'older' }],
      } })

      simulateWsEvent('stream_start', { message_id: 202, queue_id: 'pending-2' })

      const assistantMsg = options.messages.value.find(
        (m: any) => m.role === 'assistant' && m.streaming
      )
      expect(assistantMsg).toBeDefined()
      expect(assistantMsg.id).toBe(202)
      const order = options.messages.value.map((m: any) =>
        m.role === 'user' ? `u:${m.content}` : `a:${m.id}`
      )
      expect(order).toEqual(['u:older', 'a:202'])
    })

    it('stream_start after the true question lands keeps the reply below it (DB-id order)', () => {
      // The recovery path built a placeholder BEFORE the real question bubble
      // arrived. stream_start adopts the DB id (202); the question lands with
      // id 200, so a plain id sort puts the reply right after its question —
      // no re-anchor step is needed.
      const options = createOptions()
      useChatStream(options)
      // Finalized older turn.
      options.dispatch({ type: 'optimistic_push', msg: {
        role: 'user', id: 100, content: 'older q', blocks: [{ type: 'text', text: 'older q' }],
      } })
      options.dispatch({ type: 'optimistic_push', msg: {
        role: 'assistant', id: 101, content: 'older a', blocks: [{ type: 'text', text: 'older a' }],
      } })
      // Recovery placeholder (created by ensureStreamingPlaceholder).
      options.dispatch({ type: 'stream_placeholder', msg: {
        role: 'assistant', id: 'drain-1', content: '', blocks: [], streaming: true,
        seq: 5,
      } })
      // The stream_start for the answer arrives, adopting its DB id.
      simulateWsEvent('stream_start', { message_id: 202, queue_id: 'pending-2' })
      // The true question bubble arrives from the other device (cross-device echo).
      options.dispatch({ type: 'ws_user_message', data: {
        messageId: 200, content: 'real q', queueId: 'pending-2', senderClientId: 'other-device',
      } })

      const assistantMsg = options.messages.value.find(
        (m: any) => m.role === 'assistant' && m.streaming
      )
      expect(assistantMsg).toBeDefined()
      expect(assistantMsg.id).toBe(202)
      // Order: older q, older a, real q, streaming reply (all by DB id).
      const order = options.messages.value.map((m: any) =>
        m.role === 'user' ? `u:${m.content}` : `a:${m.id}`
      )
      expect(order).toEqual(['u:older q', 'a:101', 'u:real q', 'a:202'])
    })

    it('does not create a duplicate placeholder when one already exists', () => {
      const options = createOptions()
      const { connectStream } = useChatStream(options)

      connectStream('test-session-1')
      // The optimistic placeholder exists with a string id; the stream_start
      // event must adopt the DB id without creating a second bubble.
      simulateWsEvent('stream_start', { message_id: 42 })

      const streamingMsgs = options.messages.value.filter(
        (m: any) => m.role === 'assistant' && m.streaming
      )
      expect(streamingMsgs).toHaveLength(1)
      expect(streamingMsgs[0].id).toBe(42)
    })

    it('should skip when guard fails', () => {
      const options = createOptions()
      const { connectStream } = useChatStream(options)

      connectStream('test-session-1')
      options.currentSessionId.value = 'different-session'

      simulateWsEvent('stream_start', { message_id: 99 })

      const assistantMsg = options.messages.value.find(
        (m: any) => m.role === 'assistant' && m.streaming
      )
      expect(assistantMsg.id).not.toBe(99)
    })

    it('ignores stream_start without a message_id (no placeholder created)', () => {
      const options = createOptions()
      useChatStream(options)

      simulateWsEvent('stream_start', {})

      const assistantMsg = options.messages.value.find(
        (m: any) => m.role === 'assistant' && m.streaming
      )
      expect(assistantMsg).toBeUndefined()
    })
  })

  // ── streamTimeout removed ──
  // The 30s no-event stream timeout was removed: an idle session with no WS
  // events is normal (the user may be reading), so no forced reload fires.

  describe('streamTimeout removed — idle session no forced reload', () => {
    it('does not reload from DB after 30s+ of silence on a connected stream', async () => {
      vi.useFakeTimers()
      const options = createOptions()
      const { connectStream } = useChatStream(options)

      options.loading.value = true
      connectStream('test-session-1')
      options.onLoadHistory.mockClear()
      options.onStreamEnd.mockClear()

      // Advance well past the old STREAM_TIMEOUT_MS (30000) — no events arrive.
      await vi.advanceTimersByTimeAsync(70000)

      // No forced reload, no error, no unsubscribe — the subscription stays.
      expect(options.onLoadHistory).not.toHaveBeenCalled()
      expect(options.onStreamEnd).not.toHaveBeenCalled()
      expect(mockSendWsMessage).not.toHaveBeenCalledWith(
        expect.objectContaining({ type: 'unsubscribe' })
      )

      vi.advanceTimersByTime(10000)
      vi.useRealTimers()
    })
  })

  // ── Concurrent streams (parallel group speaking): by-id routing ──
  describe('concurrent streams route by message_id', () => {
    it('routes content to the bubble named by message_id, not the first streaming one', () => {
      const options = createOptions()
      useChatStream(options)

      // Two members stream concurrently on one timeline.
      simulateWsEvent('stream_start', { message_id: 1001, agent_id: 'member-a' })
      simulateWsEvent('stream_start', { message_id: 1002, agent_id: 'member-b' })
      expect(options.messages.value.filter((m: any) => m.role === 'assistant' && m.streaming)).toHaveLength(2)

      // Content stamped with member-b's row must land on member-b's bubble.
      simulateWsEvent('content', { content: 'B says' }, 'test-session-1', 1002)
      simulateWsEvent('content', { content: 'A says' }, 'test-session-1', 1001)

      const a = options.messages.value.find((m: any) => m.id === 1001)
      const b = options.messages.value.find((m: any) => m.id === 1002)
      const textOf = (m: any) => (m.blocks || []).filter((x: any) => x.type === 'text').map((x: any) => x.text).join('')
      expect(textOf(a)).toContain('A says')
      expect(textOf(a)).not.toContain('B says')
      expect(textOf(b)).toContain('B says')
      expect(textOf(b)).not.toContain('A says')
    })

    it('stream_finalize closes only the named stream, leaving its sibling running', () => {
      const options = createOptions()
      useChatStream(options)

      simulateWsEvent('stream_start', { message_id: 2001 })
      simulateWsEvent('stream_start', { message_id: 2002 })
      // Give the finalized stream content so it is not removed as an empty
      // placeholder (an empty bubble is cleaned up entirely — existing behavior).
      simulateWsEvent('content', { content: 'A done' }, 'test-session-1', 2001)

      simulateWsEvent('stream_finalize', { message_id: 2001 })

      const a = options.messages.value.find((m: any) => m.id === 2001)
      const b = options.messages.value.find((m: any) => m.id === 2002)
      expect(a.streaming).toBeFalsy()
      expect(b.streaming).toBe(true)
    })

    it('done finalizes EVERY still-streaming bubble (whole run over)', () => {
      const options = createOptions()
      useChatStream(options)

      simulateWsEvent('stream_start', { message_id: 3001 })
      simulateWsEvent('stream_start', { message_id: 3002 })
      simulateWsEvent('content', { content: 'x' }, 'test-session-1', 3001)
      simulateWsEvent('content', { content: 'y' }, 'test-session-1', 3002)

      simulateWsEvent('done', {})

      expect(options.messages.value.filter((m: any) => m.role === 'assistant' && m.streaming)).toHaveLength(0)
    })

    it('a finalize for an already-finalized stream does NOT close a live sibling', () => {
      const options = createOptions()
      useChatStream(options)

      simulateWsEvent('stream_start', { message_id: 4001 })
      simulateWsEvent('stream_start', { message_id: 4002 })
      simulateWsEvent('content', { content: 'A' }, 'test-session-1', 4001)
      simulateWsEvent('content', { content: 'B' }, 'test-session-1', 4002)
      // A's turn ends.
      simulateWsEvent('stream_finalize', { message_id: 4001 })
      // A late/duplicate finalize for the SAME (now finalized) id arrives.
      simulateWsEvent('stream_finalize', { message_id: 4001 })

      const b = options.messages.value.find((m: any) => m.id === 4002)
      expect(b.streaming).toBe(true, 'the sibling stream must survive a duplicate finalize for A')
    })

    it('a finalize with message_id 0 does NOT close the live stream (early failure)', () => {
      const options = createOptions()
      useChatStream(options)

      // A member failed before opening a row → its finalize carries 0.
      simulateWsEvent('stream_start', { message_id: 5002 })
      simulateWsEvent('content', { content: 'B' }, 'test-session-1', 5002)
      simulateWsEvent('stream_finalize', { message_id: 0 })

      const b = options.messages.value.find((m: any) => m.id === 5002)
      expect(b.streaming).toBe(true, 'a 0-id finalize must be a no-op, not close the live bubble')
    })

    it('fires onMemberFinalize with the finalized id (per-speaker hook)', () => {
      const onMemberFinalize = vi.fn()
      const options = createOptions({ onMemberFinalize })
      useChatStream(options)

      simulateWsEvent('stream_start', { message_id: 6001 })
      simulateWsEvent('content', { content: 'A speaks' }, 'test-session-1', 6001)
      simulateWsEvent('stream_finalize', { message_id: 6001 })

      expect(onMemberFinalize).toHaveBeenCalledTimes(1)
      expect(onMemberFinalize).toHaveBeenCalledWith(6001)
    })

    it('does NOT fire onMemberFinalize for a no-op 0-id finalize', () => {
      const onMemberFinalize = vi.fn()
      const options = createOptions({ onMemberFinalize })
      useChatStream(options)

      simulateWsEvent('stream_start', { message_id: 6002 })
      simulateWsEvent('content', { content: 'B' }, 'test-session-1', 6002)
      simulateWsEvent('stream_finalize', { message_id: 0 })

      expect(onMemberFinalize).not.toHaveBeenCalled()
    })
  })

  // ── 输出过程中朗读：文本增量透传 ──
  //
  // 「输出过程中朗读」不做摘要，只能靠流上的文本增量边输出边读。增量只在
  // useChatStream 这里能拿到（messages 数组里是拼好的整段），所以它必须把每个
  // 增量交给宿主；重放的增量不交（断线期间的内容，回来再念一遍是过期播报）。
  describe('stream content deltas for during-output read-aloud', () => {
    it('hands every live content delta to onStreamContent', () => {
      const onStreamContent = vi.fn()
      const options = createOptions({ onStreamContent })
      useChatStream(options)

      simulateWsEvent('stream_start', { message_id: 7001 })
      simulateWsEvent('content', { content: '第一句。' }, 'test-session-1', 7001)
      simulateWsEvent('content', { content: '第二句。' }, 'test-session-1', 7001)

      expect(onStreamContent).toHaveBeenCalledTimes(2)
      expect(onStreamContent).toHaveBeenNthCalledWith(1, '第一句。', 7001)
      expect(onStreamContent).toHaveBeenNthCalledWith(2, '第二句。', 7001)
    })

    it('does NOT hand replayed deltas to onStreamContent', () => {
      const onStreamContent = vi.fn()
      const options = createOptions({ onStreamContent })
      useChatStream(options)

      mockIsReplayingEvents.value = true
      simulateWsEvent('stream_start', { message_id: 7002 })
      simulateWsEvent('content', { content: '断线期间的正文' }, 'test-session-1', 7002)

      expect(onStreamContent).not.toHaveBeenCalled()
    })

    it('skips sub-agent narration (parent_tool_call_id set)', () => {
      // 子智能体的旁白不是主回复：读出来会把主线的句子切碎。
      const onStreamContent = vi.fn()
      const options = createOptions({ onStreamContent })
      useChatStream(options)

      simulateWsEvent('stream_start', { message_id: 7003 })
      simulateWsEvent('content', { content: '主线正文。' }, 'test-session-1', 7003)
      simulateWsEvent('content', { content: '子智能体旁白', parent_tool_call_id: 'call_agent' }, 'test-session-1', 7003)

      expect(onStreamContent).toHaveBeenCalledTimes(1)
      expect(onStreamContent).toHaveBeenCalledWith('主线正文。', 7003)
    })

    it('tells the host when the reply was reset (retry)', () => {
      // 重试会重发整段内容：流式朗读必须丢掉已攒的半段，否则两次尝试会接起来念。
      const onStreamContentReset = vi.fn()
      const options = createOptions({ onStreamContentReset })
      useChatStream(options)

      simulateWsEvent('stream_start', { message_id: 7004 })
      simulateWsEvent('content', { content: '第一次尝试' }, 'test-session-1', 7004)
      simulateWsEvent('content_reset', {}, 'test-session-1', 7004)

      expect(onStreamContentReset).toHaveBeenCalledWith(7004)
    })
  })

  // ── Stream stall watchdog ──
  // A subscription can be silently lost server-side while the run continues, so
  // the UI sits on a spinner until a manual refresh reads the DB. The watchdog
  // detects the silence and repairs it (resubscribe + authoritative reload)
  // WITHOUT finalizing the turn.

  describe('stream stall watchdog', () => {
    it('resubscribes and reloads history after a long silence with a turn in flight', async () => {
      vi.useFakeTimers()
      const options = createOptions()
      const { connectStream } = useChatStream(options)

      options.loading.value = true
      connectStream('test-session-1')
      options.onLoadHistory.mockClear()
      mockSendWsMessage.mockClear()

      // Past the stall window (120s) with no event at all.
      await vi.advanceTimersByTimeAsync(150000)

      // The recovery re-establishes the subscription (forces a fresh subscribe
      // so the server re-emits stream_start) and reloads from the DB.
      expect(mockSendWsMessage).toHaveBeenCalledWith(
        { type: 'subscribe', session_id: 'test-session-1' }
      )
      // Silent: the watchdog fires every 30s of a quietly-running turn, so a
      // reload that finds the same snapshot must not re-render the whole
      // conversation (that was the recurring 1.5s freeze in the jank log).
      expect(options.onLoadHistory).toHaveBeenCalledWith({ silent: true })

      vi.advanceTimersByTime(10000)
      vi.useRealTimers()
    })

    it('does NOT recover while the panel is hidden', async () => {
      vi.useFakeTimers()
      const options = createOptions({ isOpen: ref(false) })
      const { connectStream } = useChatStream(options)

      options.loading.value = true
      connectStream('test-session-1')
      options.onLoadHistory.mockClear()

      await vi.advanceTimersByTimeAsync(150000)

      // A hidden panel is recovered by the foreground resync instead; firing
      // reloads for an invisible panel would be pure churn.
      expect(options.onLoadHistory).not.toHaveBeenCalled()

      vi.advanceTimersByTime(10000)
      vi.useRealTimers()
    })

    it('does NOT recover an idle session (loading=false)', async () => {
      vi.useFakeTimers()
      const options = createOptions()
      const { connectStream } = useChatStream(options)

      connectStream('test-session-1')
      // Turn already finished — silence is normal, not a stall.
      options.loading.value = false
      options.onLoadHistory.mockClear()

      await vi.advanceTimersByTimeAsync(150000)

      expect(options.onLoadHistory).not.toHaveBeenCalled()

      vi.advanceTimersByTime(10000)
      vi.useRealTimers()
    })

    it('a delivered event keeps the stream alive (no recovery)', async () => {
      vi.useFakeTimers()
      const options = createOptions()
      const { connectStream } = useChatStream(options)

      options.loading.value = true
      connectStream('test-session-1')
      options.onLoadHistory.mockClear()

      // Housekeeping counts as liveness here: it is fanned out through the same
      // HasSubscribers gate as content, so receiving it proves the subscription
      // works and the silence is the backend's doing.
      await vi.advanceTimersByTimeAsync(90000)
      simulateWsEvent('usage_update', { size: 10, used: 1 })
      await vi.advanceTimersByTimeAsync(90000)

      expect(options.onLoadHistory).not.toHaveBeenCalled()

      vi.advanceTimersByTime(10000)
      vi.useRealTimers()
    })

    it('bounds recovery attempts per turn', async () => {
      vi.useFakeTimers()
      const options = createOptions()
      const { connectStream } = useChatStream(options)

      options.loading.value = true
      connectStream('test-session-1')
      options.onLoadHistory.mockClear()

      // Keep the panel visible and the turn in flight; no events ever arrive.
      // 4+ stall windows must NOT produce an unbounded number of reloads.
      await vi.advanceTimersByTimeAsync(600000)

      expect(options.onLoadHistory.mock.calls.length).toBeLessThanOrEqual(3)
      expect(options.onLoadHistory).toHaveBeenCalled()

      vi.advanceTimersByTime(10000)
      vi.useRealTimers()
    })

    it('does not recover a different session\'s silence', async () => {
      vi.useFakeTimers()
      const options = createOptions()
      const { connectStream } = useChatStream(options)

      options.loading.value = true
      connectStream('test-session-1')
      options.onLoadHistory.mockClear()

      // Inject the foreign event INSIDE the window (90s < 120s). If a foreign
      // session's event wrongly counted as progress, the window would reset and
      // no recovery would ever fire — so injecting it after the window (as an
      // earlier version did) could not distinguish the two behaviours.
      await vi.advanceTimersByTimeAsync(90000)
      simulateWsEvent('content', { content: 'x' }, 'other-session')
      await vi.advanceTimersByTimeAsync(90000)

      expect(options.onLoadHistory).toHaveBeenCalled()
      // And the recovery targeted the current session, not the foreign one.
      expect(mockSendWsMessage).toHaveBeenCalledWith(
        { type: 'subscribe', session_id: 'test-session-1' }
      )

      vi.advanceTimersByTime(10000)
      vi.useRealTimers()
    })

    it('recovery is non-destructive: it does not finalize the turn', async () => {
      vi.useFakeTimers()
      const options = createOptions()
      const { connectStream } = useChatStream(options)

      options.loading.value = true
      connectStream('test-session-1')
      options.onStreamEnd.mockClear()
      const cleanup = vi.mocked(forceCleanupStreamingState)
      cleanup.mockClear()

      await vi.advanceTimersByTimeAsync(150000)

      // The whole point of the watchdog (vs the removed 30s timeout) is that a
      // legitimately silent turn — a long tool or subagent — keeps running: the
      // spinner stays, the stream is not ended, and no cleanup is forced.
      expect(options.onStreamEnd).not.toHaveBeenCalled()
      expect(options.loading.value).toBe(true)
      expect(cleanup).not.toHaveBeenCalled()

      vi.advanceTimersByTime(10000)
      vi.useRealTimers()
    })

    it('restores the recovery budget when a turn ends, so the next turn gets its own attempts', async () => {
      // A turn discovered as running via loadHistory never calls connectStream,
      // so without a reset on turn end it would inherit an exhausted budget from
      // a previous turn (e.g. a subagent that was silent for minutes) and a
      // genuine subscription loss in the new turn would never be repaired.
      vi.useFakeTimers()
      const options = createOptions()
      const { connectStream } = useChatStream(options)

      // Turn 1: exhaust the budget (no events at all, panel visible).
      options.loading.value = true
      connectStream('test-session-1')
      await vi.advanceTimersByTimeAsync(600000)
      const afterTurn1 = options.onLoadHistory.mock.calls.length
      expect(afterTurn1).toBeGreaterThan(0)
      expect(afterTurn1).toBeLessThanOrEqual(3)

      // Turn 1 ends.
      simulateWsEvent('done', {})
      options.onLoadHistory.mockClear()

      // Turn 2 begins WITHOUT connectStream (the loadHistory-discovery path):
      // just mark a turn in flight again.
      options.loading.value = true
      await vi.advanceTimersByTimeAsync(150000)

      // The new turn must get its own attempts.
      expect(options.onLoadHistory).toHaveBeenCalled()

      vi.advanceTimersByTime(10000)
      vi.useRealTimers()
    })

    it('restores the budget when a turn ends via loading=false WITHOUT stopStreaming (syncSessionState path)', async () => {
      // The precise residual gap: `syncSessionState` ends a turn by writing
      // `loading.value = false` directly (a history response reports the run is
      // no longer running) — it never calls stopStreaming. That path is exactly
      // how this feature's scenario resolves when the terminal event was
      // dropped. If the budget were reset only in stopStreaming, an exhausted
      // budget would leak into the next turn and the watchdog would get zero
      // attempts. Drive `loading` directly to exercise that path.
      vi.useFakeTimers()
      const options = createOptions()
      const { connectStream } = useChatStream(options)

      // Turn 1: exhaust the budget.
      options.loading.value = true
      connectStream('test-session-1')
      await vi.advanceTimersByTimeAsync(600000)
      expect(options.onLoadHistory.mock.calls.length).toBeGreaterThan(0)
      options.onLoadHistory.mockClear()

      // Turn 1 ends the syncSessionState way — NO terminal event, NO
      // stopStreaming, just loading flipping false.
      options.loading.value = false
      await nextTick()

      // Turn 2 starts the loadHistory-discovery way: no connectStream, just a
      // turn in flight again.
      options.loading.value = true
      await vi.advanceTimersByTimeAsync(150000)

      // The budget must have been restored on the false edge.
      expect(options.onLoadHistory).toHaveBeenCalled()

      vi.advanceTimersByTime(10000)
      vi.useRealTimers()
    })

    it('does not refill the budget when a queued send re-connects mid-turn', async () => {
      // connectStream is also the mid-turn path: a queued message sent while a
      // run is in flight calls it with reuseExistingStreaming. Refilling the
      // budget there would let a user bypass the per-turn cap indefinitely by
      // sending messages during a hung turn.
      vi.useFakeTimers()
      const options = createOptions()
      const { connectStream } = useChatStream(options)

      options.loading.value = true
      connectStream('test-session-1')
      // Burn all 3 attempts.
      await vi.advanceTimersByTimeAsync(600000)
      const exhausted = options.onLoadHistory.mock.calls.length
      expect(exhausted).toBeLessThanOrEqual(3)
      options.onLoadHistory.mockClear()

      // Mid-turn queued send: re-connect without a turn boundary.
      connectStream('test-session-1', { reuseExistingStreaming: true })
      await vi.advanceTimersByTimeAsync(600000)

      // Still exhausted — the mid-turn reconnect must not hand out more.
      expect(options.onLoadHistory).not.toHaveBeenCalled()

      vi.advanceTimersByTime(10000)
      vi.useRealTimers()
    })
  })

  describe('isOpen guard — skip render and scroll when panel not visible', () => {
    it('should skip debouncedRender when isOpen=false', async () => {
      vi.useFakeTimers()
      const options = createOptions({ isOpen: ref(false) })
      const { connectStream } = useChatStream(options)

      connectStream('test-session-1')
      options.onRenderNeeded.mockClear()
      options.onScrollBottom.mockClear()

      simulateWsEvent('content', { content: 'Hello' })

      await vi.advanceTimersByTimeAsync(200)

      // Data accumulated but render/scroll skipped
      const assistantMsg = options.messages.value.find(
        (m: any) => m.role === 'assistant' && m.streaming
      )
      expect(assistantMsg.blocks[0].text).toBe('Hello')
      expect(options.onRenderNeeded).not.toHaveBeenCalled()
      expect(options.onScrollBottom).not.toHaveBeenCalled()

      vi.advanceTimersByTime(10000)
      vi.useRealTimers()
    })

    it('should call debouncedRender when isOpen=true', async () => {
      vi.useFakeTimers()
      const options = createOptions({ isOpen: ref(true) })
      const { connectStream } = useChatStream(options)

      connectStream('test-session-1')
      options.onRenderNeeded.mockClear()
      options.onScrollBottom.mockClear()

      simulateWsEvent('content', { content: 'Hello' })

      await vi.advanceTimersByTimeAsync(100)

      expect(options.onRenderNeeded).toHaveBeenCalled()
      expect(options.onScrollBottom).toHaveBeenCalled()

      vi.advanceTimersByTime(10000)
      vi.useRealTimers()
    })

    it('should skip onScrollBottom on thinking event when isOpen=false', () => {
      const options = createOptions({ isOpen: ref(false) })
      const { connectStream } = useChatStream(options)

      connectStream('test-session-1')
      options.onScrollBottom.mockClear()

      simulateWsEvent('thinking', { text: 'Deep thought' })

      const assistantMsg = options.messages.value.find(
        (m: any) => m.role === 'assistant' && m.streaming
      )
      expect(assistantMsg.blocks[0].text).toBe('Deep thought')
      expect(options.onScrollBottom).not.toHaveBeenCalled()
    })

    // The scheduler coalesces by name, so cancelling before scheduling on every
    // event was pure overhead: emptying the queue also called
    // `cancelAnimationFrame`, destroying the pending frame ~180 times/s (measured
    // 799ms of main-thread self time over 19s) for the same ~15 frames/s.
    it('does not cancel the pending frame on each stream event', async () => {
      vi.useFakeTimers()
      const rafSpy = vi.spyOn(window, 'requestAnimationFrame').mockImplementation(() => 42)
      const cancelSpy = vi.spyOn(window, 'cancelAnimationFrame').mockImplementation(() => {})
      try {
        const options = createOptions({ isOpen: ref(true) })
        const { connectStream } = useChatStream(options)
        connectStream('test-session-1')

        for (let i = 0; i < 5; i++) {
          simulateWsEvent('content', { content: `chunk${i}` })
        }
        await vi.advanceTimersByTimeAsync(100)

        // Several events, but the frame is only ever requested once and never
        // torn down while it is still pending.
        expect(rafSpy.mock.calls.length).toBeLessThanOrEqual(2)
        expect(cancelSpy).not.toHaveBeenCalled()

        // The coalesced frame still delivers render + scroll exactly once.
        expect(options.onRenderNeeded).toHaveBeenCalledTimes(1)
        expect(options.onScrollBottom).toHaveBeenCalledTimes(1)
      } finally {
        rafSpy.mockRestore()
        cancelSpy.mockRestore()
        vi.advanceTimersByTime(10000)
        vi.useRealTimers()
      }
    })

    it('still drops a queued frame when the panel is hidden', async () => {
      vi.useFakeTimers()
      const rafSpy = vi.spyOn(window, 'requestAnimationFrame').mockImplementation(() => 42)
      const cancelSpy = vi.spyOn(window, 'cancelAnimationFrame').mockImplementation(() => {})
      try {
        const isOpen = ref(true)
        const options = createOptions({ isOpen })
        const { connectStream } = useChatStream(options)
        connectStream('test-session-1')

        simulateWsEvent('content', { content: 'queued' })
        await vi.advanceTimersByTimeAsync(100)
        options.onRenderNeeded.mockClear()
        options.onScrollBottom.mockClear()

        // Panel hidden: the next event must discard the pending work rather
        // than leaving a frame that renders an invisible panel.
        isOpen.value = false
        simulateWsEvent('content', { content: 'while-hidden' })
        expect(cancelSpy).toHaveBeenCalled()
        expect(options.onRenderNeeded).not.toHaveBeenCalled()
        expect(options.onScrollBottom).not.toHaveBeenCalled()
      } finally {
        rafSpy.mockRestore()
        cancelSpy.mockRestore()
        vi.advanceTimersByTime(10000)
        vi.useRealTimers()
      }
    })

    it('should skip onScrollBottom on tool_use event when isOpen=false', () => {
      const options = createOptions({ isOpen: ref(false) })
      const { connectStream } = useChatStream(options)

      connectStream('test-session-1')
      options.onScrollBottom.mockClear()

      simulateWsEvent('tool_use', { name: 'Read', id: 'tool-guard-1', input: { file_path: '/tmp/test.txt' } })

      expect(options.onScrollBottom).not.toHaveBeenCalled()
    })

    it('should skip onScrollBottom on done event when isOpen=false', async () => {
      const options = createOptions({ isOpen: ref(false) })
      const { connectStream } = useChatStream(options)

      options.loading.value = true
      connectStream('test-session-1')
      options.onScrollBottom.mockClear()

      simulateWsEvent('done', {})

      await vi.waitFor(() => {
        expect(options.onLoadHistory).toHaveBeenCalled()
      })
      expect(options.onScrollBottom).not.toHaveBeenCalled()
    })

    it('should call onScrollBottom on done event when isOpen=true', async () => {
      const options = createOptions({ isOpen: ref(true) })
      const { connectStream } = useChatStream(options)

      options.loading.value = true
      connectStream('test-session-1')
      options.onScrollBottom.mockClear()

      simulateWsEvent('done', {})

      await vi.waitFor(() => {
        expect(options.onScrollBottom).toHaveBeenCalledWith(false)
      })
    })
  })

  // ── WS reconnect re-subscription ──

  describe('WS reconnect re-subscription', () => {
    it('should re-subscribe when WS reconnects while streaming', async () => {
      const options = createOptions()
      const { connectStream } = useChatStream(options)

      options.loading.value = true
      connectStream('test-session-1')
      mockSendWsMessage.mockClear()

      // Simulate WS disconnect
      mockConnected.value = false
      await new Promise(r => setTimeout(r, 0))

      // Simulate WS reconnect
      mockSendWsMessage.mockClear()
      mockConnected.value = true
      await new Promise(r => setTimeout(r, 0))

      expect(mockSendWsMessage).toHaveBeenCalledWith({ type: 'subscribe', session_id: 'test-session-1' })
    })

    it('should not re-subscribe when not streaming', async () => {
      const options = createOptions({ currentSessionId: ref('') })
      useChatStream(options)

      mockSendWsMessage.mockClear()

      // No session is open (empty currentSessionId), so nothing is subscribed —
      // a reconnect must NOT re-subscribe.
      mockConnected.value = false
      await new Promise(r => setTimeout(r, 0))
      mockConnected.value = true
      await new Promise(r => setTimeout(r, 50))

      expect(mockSendWsMessage).not.toHaveBeenCalledWith(expect.objectContaining({ type: 'subscribe' }))
    })

    it('reconnects a still-subscribed session exactly once (fake timers)', async () => {
      vi.useFakeTimers()
      const options = createOptions()
      const { connectStream } = useChatStream(options)

      options.loading.value = true
      connectStream('test-session-1')
      options.onLoadHistory.mockClear()

      // WS drops and reconnects while the session is still open/subscribed.
      mockConnected.value = false
      await vi.advanceTimersByTimeAsync(0)
      mockSendWsMessage.mockClear()
      mockConnected.value = true
      await vi.advanceTimersByTimeAsync(0)

      // Re-subscribe was sent exactly once (backend cleared it on disconnect).
      const subscribeCalls = mockSendWsMessage.mock.calls.filter(
        (c: any[]) => c[0]?.type === 'subscribe' && c[0]?.session_id === 'test-session-1'
      )
      expect(subscribeCalls).toHaveLength(1)
      // Idle afterwards: no forced reload (streamTimeout removed).
      await vi.advanceTimersByTimeAsync(70000)
      expect(options.onLoadHistory).not.toHaveBeenCalled()

      vi.advanceTimersByTime(10000)
      vi.useRealTimers()
    })
  })

  // ── Non-chat_stream events should be ignored ──

  describe('event filtering', () => {
    it('should ignore non-chat_stream events', () => {
      const options = createOptions()
      const { connectStream } = useChatStream(options)

      connectStream('test-session-1')

      // Simulate a non-chat_stream event
      if (registeredEventHandler) {
        registeredEventHandler('session_update', { session_id: 'test-session-1' })
      }

      const assistantMsg = options.messages.value.find(
        (m: any) => m.role === 'assistant' && m.streaming
      )
      // Streaming message should still exist with no blocks
      expect(assistantMsg).toBeDefined()
      expect(assistantMsg.blocks.length).toBe(0)
    })

    it('should ignore chat_stream events for different session_id', () => {
      const options = createOptions()
      const { connectStream } = useChatStream(options)

      connectStream('test-session-1')

      // Event for a different session
      simulateWsEvent('content', { content: 'wrong session' }, 'other-session')

      const assistantMsg = options.messages.value.find(
        (m: any) => m.role === 'assistant' && m.streaming
      )
      const textBlocks = assistantMsg?.blocks?.filter((b: any) => b.type === 'text') || []
      expect(textBlocks.length).toBe(0)
    })
  })

  // ── tool_use blocks that outlive their events ──

  describe('tool_use blocks that outlive their events', () => {
    const blockOf = (options: ReturnType<typeof createOptions>, id: string) => {
      const streamingMsg = options.messages.value.find((m: any) => m.role === 'assistant')
      return streamingMsg?.blocks.find((b: any) => b.id === id)
    }

    it('keeps a long-running tool running — silence is not a verdict', () => {
      // A Bash build / test run / typecheck routinely emits no progress frame
      // for minutes. The old 30s fallback stamped `interrupted`, so the pill
      // showed 已中断 for the rest of the run and then flipped to success when
      // the result landed (client.log: 217 hits, every one a tool that finished
      // fine after 55-180s). Only the turn's terminal paths may close a tool.
      vi.useFakeTimers()
      const options = createOptions()
      const { connectStream } = useChatStream(options)
      connectStream('test-session-1')

      simulateWsEvent('tool_use', { id: 'tool-bash-1', name: 'Bash', done: false, status: '' })
      vi.advanceTimersByTime(60000)

      const block = blockOf(options, 'tool-bash-1')
      expect(block?.done, 'still running: nobody reported a result').toBe(false)
      // No verdict was reported, so nothing may be stamped. (The reducer drops
      // an empty status, so this is undefined rather than '' — both mean "no
      // verdict"; what matters is that it is not `interrupted`.)
      expect(block?.status || '').toBe('')
      vi.useRealTimers()
    })

    it('keeps a sub-agent (task) call running too', () => {
      vi.useFakeTimers()
      const options = createOptions()
      const { connectStream } = useChatStream(options)
      connectStream('test-session-1')

      simulateWsEvent('tool_use', { id: 'tool-task-1', name: 'task', done: false, status: '' })
      vi.advanceTimersByTime(60000)

      expect(blockOf(options, 'tool-task-1')?.done).toBe(false)
      vi.useRealTimers()
    })

    it('closes a native AskUserQuestion card after the fallback (no tool_result ever arrives)', () => {
      // The answer to an ask card comes back as a chat message, so the call
      // itself is never completed — without this fallback its card spins for
      // the rest of the turn.
      vi.useFakeTimers()
      const options = createOptions()
      const { connectStream } = useChatStream(options)
      connectStream('test-session-1')

      simulateWsEvent('tool_use', {
        id: 'ask_1',
        name: 'AskUserQuestion',
        input: { questions: [{ question: 'Pick one', options: [{ label: 'A' }] }] },
        done: false,
      })
      vi.advanceTimersByTime(31000)

      const block = blockOf(options, 'ask_1')
      expect(block?.done).toBe(true)
      // Closed without a result — never a success.
      expect(block?.status).toBe('interrupted')
      vi.useRealTimers()
    })

    it('leaves an unanswered elicitation block alone past the fallback', () => {
      // A live elicitation blocks the agent on the RPC: `done` only arrives once
      // the user answers. Closing it flipped the card read-only and dropped every
      // option click (issue #676).
      vi.useFakeTimers()
      const options = createOptions()
      const { connectStream } = useChatStream(options)
      connectStream('test-session-1')

      simulateWsEvent('tool_use', {
        id: 'elic_1',
        name: 'AskUserQuestion',
        input: { elicitationId: 'elic_1', questions: [{ question: 'Pick one', options: [{ label: 'A' }] }] },
        done: false,
      })
      vi.advanceTimersByTime(31000)

      expect(blockOf(options, 'elic_1')?.done, 'the card must stay answerable while the agent waits').toBe(false)
      vi.useRealTimers()
    })
  })

  describe('queue events (queue_drain / queue_cancel)', () => {
    it('queue_drain: finalizes the previous streaming reply and drops the drained queue entry', () => {
      const options = createOptions()
      const { connectStream } = useChatStream(options)
      options.messages.value.push(
        { role: 'user', id: 1, content: 'A', blocks: [{ type: 'text', text: 'A' }] },
        { role: 'assistant', id: 2, content: 'A reply', blocks: [{ type: 'text', text: 'A reply' }], streaming: true },
      )
      addQueued('test-session-1', { queueId: 'queue-B', text: 'B', files: [] })
      connectStream('test-session-1')

      simulateWsEvent('queue_drain', { sessionId: 'test-session-1', queueId: 'queue-B', messageId: 3 })

      // Previous assistant finalized; its object is kept (no v-for key shift).
      const aReply = options.messages.value.find((m: any) => m.content === 'A reply')
      expect(aReply.streaming).toBeUndefined()
      // The drained entry left the queue store; it is materialized separately
      // by its user_message event, not by queue_drain.
      expect(getQueue('test-session-1')).toHaveLength(0)
      // A new streaming placeholder exists for B's reply.
      const streaming = options.messages.value.filter((m: any) => m.role === 'assistant' && m.streaming)
      expect(streaming.length).toBe(1)
    })

    it('queue_cancel: removes only the cancelled queue entries, leaving others queued', () => {
      const options = createOptions()
      const { connectStream } = useChatStream(options)
      addQueued('test-session-1', { queueId: 'queue-B', text: 'B', files: [] })
      addQueued('test-session-1', { queueId: 'queue-C', text: 'C', files: [] })
      connectStream('test-session-1')

      simulateWsEvent('queue_cancel', { sessionId: 'test-session-1', queueIds: ['queue-B'] })

      const remaining = getQueue('test-session-1')
      expect(remaining.some((m: any) => m.queueId === 'queue-B')).toBe(false)
      expect(remaining.some((m: any) => m.queueId === 'queue-C')).toBe(true)
    })

    it('queue_drain for a different session is ignored', () => {
      const options = createOptions()
      const { connectStream } = useChatStream(options)
      options.messages.value.push(
        { role: 'user', id: 1, content: 'A', blocks: [{ type: 'text', text: 'A' }] },
        { role: 'assistant', id: 2, content: 'A reply', blocks: [{ type: 'text', text: 'A reply' }], streaming: true },
      )
      addQueued('test-session-1', { queueId: 'queue-B', text: 'B', files: [] })
      connectStream('test-session-1')

      simulateWsEvent('queue_drain', { sessionId: 'OTHER-SESSION', queueId: 'queue-B', messageId: 3 })

      // Nothing changed for the current session.
      expect(getQueue('test-session-1')).toHaveLength(1)
      const streaming = options.messages.value.filter((m: any) => m.role === 'assistant' && m.streaming)
      expect(streaming.length).toBe(1)
    })
  })

  // Discarded stream events are logged only while the UI believes a turn is in
  // flight. Dropping is legitimate in both cases below, so the point is not to
  // change behaviour but to make the discard visible: without these logs, "the
  // backend never sent it" and "we threw it away" look identical in the logs.
  describe('dropped event diagnostics', () => {
    it('logs when content is dropped for lack of a streaming placeholder', () => {
      const options = createOptions()
      const { connectStream } = useChatStream(options)
      connectStream('test-session-1')

      // connectStream creates a placeholder; simulate the state this diagnostic
      // exists for — the placeholder is gone (e.g. a loadHistory rebuild that
      // raced the stream) while the UI still believes a turn is in flight.
      options.messages.value = []
      options.loading.value = true

      simulateWsEvent('content', { text: 'hello' })

      expect(mockAppLogW).toHaveBeenCalled()
      const logged = mockAppLogW.mock.calls.map(c => String(c[1])).join('\n')
      expect(logged).toContain('content')
      // Content is now buffered rather than discarded; the log says so, which
      // is what distinguishes "held for replay" from "lost".
      expect(logged).toContain('buffered until placeholder')
    })

    it('does not log the same drop when loading is false', () => {
      const options = createOptions()
      const { connectStream } = useChatStream(options)
      connectStream('test-session-1')

      // Not loading: a session in the background legitimately has no
      // placeholder, so discarding is expected and must not spam the log.
      options.messages.value = []
      options.loading.value = false
      simulateWsEvent('content', { text: 'hello' })

      expect(mockAppLogW).not.toHaveBeenCalled()
    })

    it('clears loading when cancelled arrives with no streaming message', () => {
      // The terminal event's job is to end the turn; the placeholder is only an
      // optional artifact. This path must not bail out early — doing so left
      // loading.value = true forever, so the stop button stayed armed until the
      // user switched sessions.
      const options = createOptions()
      const { connectStream } = useChatStream(options)
      connectStream('test-session-1')

      options.messages.value = []
      options.loading.value = true
      simulateWsEvent('cancelled', {})

      expect(options.loading.value).toBe(false)
      expect(options.onStreamEnd).toHaveBeenCalledWith('cancelled', { replayed: false })
    })

    it('reports a foreign session once instead of once per event', () => {
      // A background task execution shares this connection: its frames arrive
      // here on every delta while the user reads another chat. Dropping them is
      // correct, so this must be one line per foreign session — not a warning
      // per frame (measured: 2243 identical lines for one task).
      const options = createOptions()
      const { connectStream } = useChatStream(options)
      connectStream('test-session-1')

      options.loading.value = true
      simulateWsEvent('content', { text: 'elsewhere' }, 'OTHER-SESSION')
      simulateWsEvent('thinking', { text: 'elsewhere' }, 'OTHER-SESSION')
      simulateWsEvent('content', { text: 'elsewhere' }, 'OTHER-SESSION')

      const reported = mockAppLogI.mock.calls
        .map(c => String(c[1]))
        .filter(m => m.includes('another session'))
      expect(reported).toHaveLength(1)
      expect(reported[0]).toContain('OTHER-SESSION')
      expect(mockAppLogW).not.toHaveBeenCalled()
    })

    it('reports each distinct foreign session once', () => {
      const options = createOptions()
      const { connectStream } = useChatStream(options)
      connectStream('test-session-1')

      options.loading.value = false
      simulateWsEvent('content', { text: 'elsewhere' }, 'OTHER-A')
      simulateWsEvent('content', { text: 'elsewhere' }, 'OTHER-B')
      simulateWsEvent('content', { text: 'elsewhere' }, 'OTHER-A')

      const reported = mockAppLogI.mock.calls
        .map(c => String(c[1]))
        .filter(m => m.includes('another session'))
      expect(reported).toHaveLength(2)
    })
  })

  // Events that arrive before their placeholder are held and replayed, not
  // dropped. Without this the user saw an empty (or truncated) reply whenever
  // stream_start was delayed or lost, even though the backend produced it.
  describe('buffered event replay', () => {
    it('replays content that arrived before the placeholder existed', () => {
      const options = createOptions()
      const { connectStream } = useChatStream(options)
      connectStream('test-session-1')

      // No placeholder yet (stream_start has not arrived) — content must be
      // held rather than dropped.
      options.messages.value = []
      options.loading.value = true
      simulateWsEvent('content', { content: 'first chunk' })

      expect(options.messages.value).toHaveLength(0)

      // stream_start arrives and creates the placeholder...
      simulateWsEvent('stream_start', { message_id: 42 })

      // ...and the held content is applied to it.
      const streaming = options.messages.value.find((m: any) => m.role === 'assistant' && m.streaming)
      expect(streaming).toBeTruthy()
      const text = (streaming.blocks || []).filter((b: any) => b.type === 'text').map((b: any) => b.text).join('')
      expect(text).toContain('first chunk')
    })

    it('preserves arrival order when replaying multiple events', () => {
      const options = createOptions()
      const { connectStream } = useChatStream(options)
      connectStream('test-session-1')

      options.messages.value = []
      options.loading.value = true
      simulateWsEvent('content', { content: 'A' })
      simulateWsEvent('content', { content: 'B' })
      simulateWsEvent('content', { content: 'C' })

      simulateWsEvent('stream_start', { message_id: 43 })

      const streaming = options.messages.value.find((m: any) => m.role === 'assistant' && m.streaming)
      const text = (streaming.blocks || []).filter((b: any) => b.type === 'text').map((b: any) => b.text).join('')
      // Order is what makes the reply readable; a reordered replay would
      // silently scramble the answer.
      expect(text.indexOf('A')).toBeLessThan(text.indexOf('B'))
      expect(text.indexOf('B')).toBeLessThan(text.indexOf('C'))
    })

    it('does not replay one session\'s buffered events into another session', () => {
      const options = createOptions()
      const { connectStream } = useChatStream(options)
      connectStream('test-session-1')

      options.messages.value = []
      options.loading.value = true
      simulateWsEvent('content', { content: 'belongs to session 1' })

      // Switch away, then let a stream_start arrive for the NEW session.
      options.currentSessionId.value = 'test-session-2'
      simulateWsEvent('stream_start', { message_id: 44 }, 'test-session-2')

      const text = options.messages.value
        .flatMap((m: any) => m.blocks || [])
        .filter((b: any) => b.type === 'text')
        .map((b: any) => b.text)
        .join('')
      expect(text).not.toContain('belongs to session 1')
    })

    it('does not replay a previous turn\'s buffer into the next turn (same session)', () => {
      // The buffer exists for the case where stream_start is lost and no
      // terminal event arrives. That same case leaves the buffer uncleared,
      // because the only clears are session switch, disconnect, and terminal
      // events. If the user then sends another message in the SAME session,
      // connectStream must not let the previous turn's stale content replay
      // into the new bubble when the new stream_start lands.
      const options = createOptions()
      const { connectStream } = useChatStream(options)
      connectStream('test-session-1')

      // Turn 1: content arrives with no placeholder, and no terminal event
      // ever follows — exactly what the buffer is meant to survive.
      options.messages.value = []
      options.loading.value = true
      simulateWsEvent('content', { content: 'turn one stale chunk' })

      // The user sends another message in the same session. connectStream is
      // the fresh-turn entry point.
      connectStream('test-session-1')
      options.messages.value = []
      options.loading.value = true

      // Turn 2's stream_start creates the new placeholder and triggers replay.
      simulateWsEvent('stream_start', { message_id: 91 })
      simulateWsEvent('content', { content: 'turn two chunk' })

      const text = options.messages.value
        .flatMap((m: any) => m.blocks || [])
        .filter((b: any) => b.type === 'text')
        .map((b: any) => b.text)
        .join('')
      expect(text).toContain('turn two chunk')
      expect(text).not.toContain('turn one stale chunk')
    })

    it('drops the buffer on session switch instead of carrying it over', async () => {
      const options = createOptions()
      const { connectStream } = useChatStream(options)
      connectStream('test-session-1')

      options.messages.value = []
      options.loading.value = true
      // Fill the buffer with the old session's turn.
      simulateWsEvent('content', { content: 'old session chunk' })

      // Switch away and back. The watcher that clears the buffer is async, so
      // let it flush before asserting — otherwise this would pass even without
      // the clear (the buffer would simply not have been touched yet).
      options.currentSessionId.value = 'test-session-2'
      await nextTick()
      options.currentSessionId.value = 'test-session-1'
      await nextTick()

      options.messages.value = []
      options.loading.value = true
      simulateWsEvent('stream_start', { message_id: 47 })

      const text = options.messages.value
        .flatMap((m: any) => m.blocks || [])
        .filter((b: any) => b.type === 'text')
        .map((b: any) => b.text)
        .join('')
      expect(text).not.toContain('old session chunk')
    })

    it('bounds the buffer instead of growing without limit', () => {
      const options = createOptions()
      const { connectStream } = useChatStream(options)
      connectStream('test-session-1')

      options.messages.value = []
      options.loading.value = true

      // Far more events than the buffer holds, with no placeholder ever
      // appearing. The buffer must not grow unbounded (it would leak for a
      // stream whose stream_start is lost).
      for (let i = 0; i < 500; i++) {
        simulateWsEvent('content', { content: `chunk-${i}` })
      }

      // A placeholder finally appears; replay must not throw and the newest
      // chunks must be the ones retained.
      simulateWsEvent('stream_start', { message_id: 45 })

      const streaming = options.messages.value.find((m: any) => m.role === 'assistant' && m.streaming)
      expect(streaming).toBeTruthy()
      const text = (streaming.blocks || []).filter((b: any) => b.type === 'text').map((b: any) => b.text).join('')
      expect(text).toContain('chunk-499')
      expect(text).not.toContain('chunk-0')
    })

    it('does not replay a stale buffer after done arrived first', () => {
      const options = createOptions()
      const { connectStream } = useChatStream(options)
      connectStream('test-session-1')

      options.messages.value = []
      options.loading.value = true
      // Deltas arrive with no placeholder, so they buffer.
      simulateWsEvent('content', { content: 'orphan' })
      // The turn then ends. `done` is not gated on stream_start, so it can
      // arrive first.
      simulateWsEvent('done', {})

      // A late stream_start (WS reconnect replay, or a backend retry) creates a
      // fresh placeholder. The stale buffer must NOT be replayed into it: the
      // previous turn's text would appear inside a bubble that will never
      // receive another terminal event, leaving the UI streaming forever.
      simulateWsEvent('stream_start', { message_id: 90 })

      const allText = options.messages.value
        .flatMap((m: any) => m.blocks || [])
        .filter((b: any) => b.type === 'text')
        .map((b: any) => b.text)
        .join('')
      expect(allText).not.toContain('orphan')
    })

    it('discards the buffer on error and on cancel', () => {
      for (const terminal of ['error', 'cancelled']) {
        const options = createOptions()
        const { connectStream } = useChatStream(options)
        connectStream('test-session-1')

        options.messages.value = []
        options.loading.value = true
        simulateWsEvent('content', { content: `orphan-${terminal}` })
        simulateWsEvent(terminal, {})

        simulateWsEvent('stream_start', { message_id: 91 })

        const allText = options.messages.value
          .flatMap((m: any) => m.blocks || [])
          .filter((b: any) => b.type === 'text')
          .map((b: any) => b.text)
          .join('')
        expect(allText).not.toContain(`orphan-${terminal}`)
      }
    })

    it('does not buffer content_reset, which is order-sensitive', () => {
      const options = createOptions()
      const { connectStream } = useChatStream(options)
      connectStream('test-session-1')

      options.messages.value = []
      options.loading.value = true
      // content_reset clears accumulated content. Replaying it after a
      // placeholder appears could wipe content that arrived live in between,
      // so it must be dropped rather than buffered.
      simulateWsEvent('content_reset', {})
      simulateWsEvent('content', { content: 'kept' })
      simulateWsEvent('stream_start', { message_id: 92 })

      const streaming = options.messages.value.find((m: any) => m.role === 'assistant' && m.streaming)
      const text = (streaming.blocks || []).filter((b: any) => b.type === 'text').map((b: any) => b.text).join('')
      expect(text).toContain('kept')
    })

    it('drops the cached thinking text on content_reset', async () => {
      // The backend deletes this message's chat_thinking rows on content_reset
      // (the failed Prompt's reasoning must not survive the retry). The
      // frontend cache holds that text by think_id, so it must be dropped too —
      // otherwise a lazy-load serves reasoning from the discarded attempt.
      vi.stubGlobal('fetch', vi.fn().mockResolvedValue({
        ok: true,
        json: async () => ({ think_id: 'th_stale', text: 'from failed attempt' }),
      }))

      const options = createOptions()
      const { connectStream } = useChatStream(options)
      connectStream('test-session-1')

      options.messages.value = [{
        role: 'assistant', id: 92, content: '',
        blocks: [{ type: 'thinking', think_id: 'th_stale', in_progress: true, text: 'from failed attempt' }],
        streaming: true, seq: 1,
      } as any]
      options.loading.value = true

      // Seed the cache the way a lazy-load would, then reset.
      const { loadThinking, cachedText } = useThinkingContent()
      await loadThinking('th_stale', 92, 'test-session-1')
      expect(cachedText('th_stale')).toBeDefined()

      simulateWsEvent('content_reset', {})
      expect(cachedText('th_stale')).toBeUndefined()
    })

    it('does not re-buffer an event that still cannot be applied during replay', () => {
      const options = createOptions()
      const { connectStream } = useChatStream(options)
      connectStream('test-session-1')

      options.messages.value = []
      options.loading.value = true
      simulateWsEvent('content', { content: 'held' })

      // stream_start creates the placeholder, replaying the held content.
      simulateWsEvent('stream_start', { message_id: 46 })
      const afterFirst = options.messages.value
        .flatMap((m: any) => m.blocks || [])
        .filter((b: any) => b.type === 'text')
        .map((b: any) => b.text)
        .join('')
      expect(afterFirst).toContain('held')

      // A second stream_start must be a no-op for replay: the buffer was
      // cleared, so the content is not applied twice.
      simulateWsEvent('stream_start', { message_id: 46 })
      const text = options.messages.value
        .flatMap((m: any) => m.blocks || [])
        .filter((b: any) => b.type === 'text')
        .map((b: any) => b.text)
        .join('')
      expect(text.match(/held/g)?.length).toBe(1)
    })

    it('push-sent message: reply stays below its question when stream_start races ahead of user_message', () => {
      // Regression: a message sent from DingTalk/Feishu reaches the client as
      // two independent WS events — stream_start (emitted by the async execution
      // goroutine) and user_message (emitted after the launch call returns).
      // stream_start can therefore arrive FIRST. Before the backend threaded a
      // queue id through the push path, stream_start carried no answeredQueueId,
      // so the placeholder fell back to "newest user message" — the PREVIOUS
      // question — and the reply rendered above its own question until a reload.
      const options = createOptions()
      useChatStream(options)

      // An older question already on screen.
      options.dispatch({ type: 'optimistic_push', msg: {
        role: 'user', id: 100, content: 'older question',
        blocks: [{ type: 'text', text: 'older question' }],
      } })
      // And its reply, already committed.
      options.dispatch({ type: 'optimistic_push', msg: {
        role: 'assistant', id: 101, content: 'older reply',
        blocks: [{ type: 'text', text: 'older reply' }],
      } })

      // The push message's reply starts BEFORE the question bubble arrives.
      simulateWsEvent('stream_start', { message_id: 202, queue_id: 'push-q-1' })
      // Then the question bubble lands, carrying the same queue id.
      simulateWsEvent('user_message', {
        messageId: 200, content: 'from dingtalk', queueId: 'push-q-1',
      })

      const users = options.messages.value.filter((m: any) => m.role === 'user')
      const question = users.find((m: any) => m.content === 'from dingtalk')
      expect(question, 'the pushed question must render').toBeDefined()

      const qIdx = options.messages.value.indexOf(question)
      const reply = options.messages.value.find(
        (m: any) => m.role === 'assistant' && m.id === 202
      )
      expect(reply, 'the reply placeholder must render').toBeDefined()
      const rIdx = options.messages.value.indexOf(reply)

      const olderReplyIdx = options.messages.value.indexOf(
        options.messages.value.find((m: any) => m.id === 101)
      )

      // Correct order is 100 (older q), 101 (older reply), 200 (new q), 202 (new reply).
      expect(rIdx, 'the reply must sort BELOW its own question').toBeGreaterThan(qIdx)
      // With the bug the reply anchored to the OLDER question (100) and sorted
      // above the older reply (101) — this is the assertion that pins that.
      expect(rIdx, 'the reply must sort BELOW the older reply').toBeGreaterThan(olderReplyIdx)
    })
  })

// ── Transient upstream-retry notice ──
//
// A rate-limited agent retries silently for over a minute (opencode: 11
// attempts / ~85s), which is indistinguishable from a hang. The notice is a
// transient hint — it must appear on `retry_notice` and vanish as soon as the
// turn progresses or ends, and it must never leak into the transcript.
describe('retry_notice', () => {
  it('shows the notice and retires it on the next content event', () => {
    const options = createOptions()
    const { connectStream } = useChatStream(options)
    connectStream('test-session-1')

    simulateWsEvent('retry_notice', { attempt: 2, message: 'Rate limit exceeded', http_status: 429 })
    expect(useRetryNotice().notice.value).toMatchObject({
      sessionId: 'test-session-1',
      attempt: 2,
      message: 'Rate limit exceeded',
      httpStatus: 429,
    })

    simulateWsEvent('content', { content: 'hello' })
    expect(useRetryNotice().notice.value).toBeNull()
  })

  it('retires the notice on the terminal event', () => {
    const options = createOptions()
    const { connectStream } = useChatStream(options)
    connectStream('test-session-1')

    simulateWsEvent('retry_notice', { attempt: 1 })
    expect(useRetryNotice().notice.value).not.toBeNull()

    simulateWsEvent('done', {})
    expect(useRetryNotice().notice.value).toBeNull()
  })

  it('ignores a notice for another session', () => {
    const options = createOptions()
    const { connectStream } = useChatStream(options)
    connectStream('test-session-1')

    simulateWsEvent('retry_notice', { attempt: 1 }, 'other-session')
    expect(useRetryNotice().notice.value).toBeNull()
  })
})

// ── Stream sequence: a real hole is reported, a re-subscribe is not ──
//
// The server numbers every event of a session and resends what a queue
// refused, so a hole that still reaches the client means a stretch of the reply
// never arrived. The client answers that by fetching history. But a
// stream_start (a new turn, or the re-announcement after a WS reconnect) starts
// a NEW stretch: the events before it were not meant to be continuous with what
// follows, so comparing across it produced a false "missing stretch" on every
// reconnect (measured: 5 in one morning, each right after "WS reconnected").
describe('useChatStream — stream sequence gaps', () => {
  const flush = () => new Promise((r) => setTimeout(r, 0))

  it('fetches history when a stretch is missing inside one stream', async () => {
    const options = createOptions()
    const { connectStream } = useChatStream(options)
    connectStream('test-session-1')

    simulateWsEvent('stream_start', { message_id: 1 }, 'test-session-1', 1, 1000)
    simulateWsEvent('content', { content: 'a' }, 'test-session-1', 1, 1001)
    // A frame cannot span this far: a whole stretch is gone.
    simulateWsEvent('content', { content: 'b' }, 'test-session-1', 1, 90000)
    await flush()

    expect(options.onLoadHistory).toHaveBeenCalled()
  })

  it('does NOT fetch history after a re-subscribe (stream_start resets the baseline)', async () => {
    const options = createOptions()
    const { connectStream } = useChatStream(options)
    connectStream('test-session-1')

    simulateWsEvent('content', { content: 'a' }, 'test-session-1', 1, 1000)
    // Reconnect: the server re-announces the live stream from a different
    // stretch of numbers. Nothing was lost — the socket was just down.
    simulateWsEvent('stream_start', { message_id: 1 }, 'test-session-1', 1, 500000)
    simulateWsEvent('content', { content: 'b' }, 'test-session-1', 1, 500001)
    await flush()

    expect(options.onLoadHistory).not.toHaveBeenCalled()
  })

  it('does not report a gap for the normal coalesced jump', async () => {
    const options = createOptions()
    const { connectStream } = useChatStream(options)
    connectStream('test-session-1')

    simulateWsEvent('stream_start', { message_id: 1 }, 'test-session-1', 1, 1000)
    simulateWsEvent('content', { content: 'a' }, 'test-session-1', 1, 1001)
    // One merged frame absorbs the deltas after it — a few hundred numbers is
    // the normal case, not a loss.
    simulateWsEvent('content', { content: 'b' }, 'test-session-1', 1, 1400)
    await flush()

    expect(options.onLoadHistory).not.toHaveBeenCalled()
  })

  it('does NOT fetch history after switching back to a session (the switch reloaded it)', async () => {
    const options = createOptions()
    const { connectStream } = useChatStream(options)
    connectStream('test-session-1')

    simulateWsEvent('stream_start', { message_id: 1 }, 'test-session-1', 1, 1000)
    simulateWsEvent('content', { content: 'a' }, 'test-session-1', 1, 1001)
    await flush()
    options.onLoadHistory.mockClear()

    // While another session was open this one's events were dropped as foreign,
    // so the numbering legitimately resumes far ahead of the last view. The
    // switch itself loads the authoritative history — comparing across that
    // boundary would re-fetch and re-render the conversation a second time.
    options.currentSessionId.value = 'other-session'
    await flush()
    options.currentSessionId.value = 'test-session-1'
    await flush()

    simulateWsEvent('content', { content: 'b' }, 'test-session-1', 1, 90000)
    await flush()

    expect(options.onLoadHistory).not.toHaveBeenCalled()
  })
})

describe('final_blocks handover', () => {
  it('replaces the live bubble with the server final content', () => {
    const options = createOptions()
    const { connectStream, disconnectStream } = useChatStream(options)
    connectStream('test-session-1')

    simulateWsEvent('stream_start', { message_id: 42 }, 'test-session-1', 42)
    simulateWsEvent(
      'content',
      { content: '先说结论。\n<clawbench-ask-question>x</clawbench-ask-question>\n后面还有正文。' },
      'test-session-1',
      42,
    )

    const blocks = [
      { type: 'text', text: '先说结论。' },
      { type: 'tool_use', name: 'AskUserQuestion', id: 'ask-1', input: { questions: [] }, done: true },
      { type: 'text', text: '后面还有正文。' },
    ]
    simulateWsEvent('final_blocks', { blocks }, 'test-session-1', 42)

    const msg = options.messages.value.find((m: any) => m.id === 42)!
    expect(msg.blocks.map((b: any) => b.type)).toEqual(['text', 'tool_use', 'text'])
    expect(msg.blocks[0].text).toBe('先说结论。')
    expect(msg._blocksFinal).toBe(true)
    // Still streaming until the terminal event arrives; the content is already
    // the server's copy.
    expect(msg.streaming).toBe(true)
    disconnectStream()
  })
})
})
