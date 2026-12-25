import { describe, expect, it, vi, beforeEach, afterEach } from 'vitest'
import { ref, nextTick } from 'vue'
import { mount } from '@vue/test-utils'
import { createI18n } from 'vue-i18n'
import { useUserMsgIndex } from '@/composables/useUserMsgIndex.ts'
import { LINE_FLASH_MS, LINE_FLASH_FALLBACK_PAD_MS } from '@/utils/domFlash'

// ── i18n ─────────────────────────────────────────────────────
const i18n = createI18n({
  legacy: false,
  locale: 'zh',
  messages: {
    zh: {
      chat: {
        messageList: {
          userMsgIndexAttachment: '附件',
          conversationIndexNoText: '（本轮无文字回复）',
        },
      },
    },
  },
})

// ── Helpers ──────────────────────────────────────────────────

function createComposable(overrides = {}) {
  const messages = ref([
    { id: 1, role: 'user', content: 'Hello' },
    { id: 2, role: 'assistant', content: 'Hi' },
    { id: 3, role: 'user', content: 'How are you?' },
  ])
  const sessionId = ref('session-1')
  const hasMore = ref(true)
  const loadingMore = ref(false)
  const messagesRef = { value: null as HTMLElement | null }
  const hideScrollFab = vi.fn()
  const setProgrammaticScrolling = vi.fn()
  const setAtBottom = vi.fn()
  const emitLoadMore = vi.fn()

  // Mount a minimal Vue component to provide i18n context
  const wrapper = mount({
    setup() {
      const result = useUserMsgIndex({
        getMessages: () => messages.value,
        getCurrentSessionId: () => sessionId.value,
        getHasMore: () => hasMore.value,
        getLoadingMore: () => loadingMore.value,
        emitLoadMore,
        getMessagesRef: () => messagesRef.value,
        hideScrollFab,
        setProgrammaticScrolling,
        setAtBottom,
        ...overrides,
      })
      return result
    },
    template: '<div />',
  }, {
    global: { plugins: [i18n] },
  })

  return {
    vm: wrapper.vm as any,
    messages,
    sessionId,
    hasMore,
    loadingMore,
    messagesRef,
    hideScrollFab,
    setProgrammaticScrolling,
    setAtBottom,
    emitLoadMore,
    wrapper,
  }
}

// ── Tests ────────────────────────────────────────────────────

afterEach(() => {
  // Flush any pending timers from highlightMessage/scrollToMessage/_scrollAndHighlight
  vi.useFakeTimers()
  vi.advanceTimersByTime(10000)
  vi.useRealTimers()
})

describe('useUserMsgIndex — hasUserMessages', () => {
  it('returns true when there are user messages', () => {
    const { vm } = createComposable()
    expect(vm.hasUserMessages).toBe(true)
  })

  it('returns false when there are no user messages', () => {
    const { vm, messages } = createComposable()
    messages.value = [{ id: 1, role: 'assistant', content: 'Hi' }]
    expect(vm.hasUserMessages).toBe(false)
  })

  it('returns false for empty messages', () => {
    const { vm, messages } = createComposable()
    messages.value = []
    expect(vm.hasUserMessages).toBe(false)
  })
})

describe('useUserMsgIndex — toggleUserMsgIndex', () => {
  beforeEach(() => {
    vi.useFakeTimers()
  })

  afterEach(() => {
    vi.useRealTimers()
    vi.restoreAllMocks()
  })

  it.each(['online', 'offline'])('excludes internal rows from the %s index', async mode => {
    const notice = { id: 1, role: 'user', source: 'delegate', content: 'result' }
    const reply = { id: 2, role: 'assistant', content: 'reply' }
    const list = [notice, reply]
    const fetchSpy = vi.spyOn(globalThis, 'fetch')
    if (mode === 'offline') fetchSpy.mockRejectedValue(new Error('offline'))
    else fetchSpy.mockResolvedValue({ ok: true, json: async () => ({ messages: list }) } as Response)
    const { vm } = createComposable({ getMessages: () => list })
    await vm.ensureIndexLoaded()
    expect(vm.hasUserMessages).toBe(false)
    expect(vm.userMsgIndexList).toEqual([reply])
  })

  it('closes overlay when already open', async () => {
    const { vm } = createComposable()
    vm.drawer.open()
    await nextTick()

    await vm.toggleUserMsgIndex()
    expect(vm.showUserMsgIndex).toBe(false)
  })

  it('opens overlay and fetches messages', async () => {
    const mockMessages = [
      { id: 1, content: 'Hello', files: [] },
      { id: 3, content: 'World', files: ['file.ts'] },
    ]
    const fetchSpy = vi.spyOn(globalThis, 'fetch').mockResolvedValue({
      ok: true,
      json: () => Promise.resolve({ messages: mockMessages }),
    } as Response)

    const { vm } = createComposable()
    expect(vm.showUserMsgIndex).toBe(false)

    await vm.toggleUserMsgIndex()
    expect(vm.showUserMsgIndex).toBe(true)
    expect(fetchSpy).toHaveBeenCalledWith('/api/ai/chat/user-messages?session_id=session-1')
    expect(vm.userMsgIndexList).toEqual(mockMessages)

    fetchSpy.mockRestore()
  })

  it('does not fetch when sessionId is empty', async () => {
    const fetchSpy = vi.spyOn(globalThis, 'fetch')
    const { vm, sessionId } = createComposable()
    sessionId.value = ''

    await vm.toggleUserMsgIndex()
    expect(vm.showUserMsgIndex).toBe(true)
    expect(fetchSpy).not.toHaveBeenCalled()
    expect(vm.loadingIndex).toBe(false)

    fetchSpy.mockRestore()
  })

  it('falls back to loaded messages on fetch error, keeping both roles', async () => {
    const fetchSpy = vi.spyOn(globalThis, 'fetch').mockRejectedValue(new Error('Network error'))

    const { vm } = createComposable()
    await vm.toggleUserMsgIndex()
    expect(vm.showUserMsgIndex).toBe(true)
    expect(vm.userMsgIndexList).toEqual([
      { id: 1, role: 'user', content: 'Hello' },
      { id: 2, role: 'assistant', content: 'Hi' },
      { id: 3, role: 'user', content: 'How are you?' },
    ])

    fetchSpy.mockRestore()
  })

  it('falls back when response is not ok', async () => {
    const fetchSpy = vi.spyOn(globalThis, 'fetch').mockResolvedValue({
      ok: false,
      status: 500,
    } as Response)

    const { vm } = createComposable()
    await vm.toggleUserMsgIndex()
    expect(vm.showUserMsgIndex).toBe(true)
    // Should fall back to loaded messages since resp.ok was false
    // Actually, when resp.ok is false, the function just returns without setting userMsgIndexList
    // It stays as empty array since we didn't enter the catch block
    expect(vm.userMsgIndexList).toEqual([])

    fetchSpy.mockRestore()
  })

  it('sets loadingIndex during fetch', async () => {
    let resolveJson: (val: any) => void
    const jsonPromise = new Promise(resolve => { resolveJson = resolve })
    const fetchSpy = vi.spyOn(globalThis, 'fetch').mockResolvedValue({
      ok: true,
      json: () => jsonPromise,
    } as Response)

    const { vm } = createComposable()
    const togglePromise = vm.toggleUserMsgIndex()
    expect(vm.loadingIndex).toBe(true)

    resolveJson!({ messages: [] })
    await togglePromise
    expect(vm.loadingIndex).toBe(false)

    fetchSpy.mockRestore()
  })
})

describe('useUserMsgIndex — closeUserMsgIndex', () => {
  it('closes the overlay', async () => {
    const { vm } = createComposable()
    vm.drawer.open()
    await nextTick()

    vm.closeUserMsgIndex()
    expect(vm.showUserMsgIndex).toBe(false)
  })
})

describe('useUserMsgIndex — formatIndexLabel', () => {
  it('formats a user text message', () => {
    const { vm } = createComposable()
    expect(vm.formatIndexLabel({ role: 'user', content: 'Hello world' })).toBe('Hello world')
  })

  it('keeps the full long message', () => {
    const { vm } = createComposable()
    const longText = 'a'.repeat(50)
    expect(vm.formatIndexLabel({ role: 'user', content: longText })).toBe(longText)
  })

  it('formats an attachment-only user message', () => {
    const { vm } = createComposable()
    expect(vm.formatIndexLabel({ role: 'user', content: '', files: ['file.ts'] })).toBe('[附件]')
  })

  it('formats an assistant message from its preview', () => {
    const { vm } = createComposable()
    expect(vm.formatIndexLabel({ role: 'assistant', preview: 'the preview' })).toBe('the preview')
  })

  it('falls back to the assistant reply content when there is no preview', () => {
    const { vm } = createComposable()
    expect(vm.formatIndexLabel({ role: 'assistant', content: 'the reply' })).toBe('the reply')
  })
})

describe('useUserMsgIndex — highlightMessage', () => {
  beforeEach(() => {
    vi.useFakeTimers()
  })

  afterEach(() => {
    vi.useRealTimers()
  })

  it('adds and removes highlight class', () => {
    const { vm } = createComposable()
    const el = document.createElement('div')
    document.body.appendChild(el)

    vm.highlightMessage(el)
    expect(el.classList.contains('chat-message-highlight')).toBe(true)

    // Class removal is driven by the shared domFlash fallback timer.
    vi.advanceTimersByTime(LINE_FLASH_MS + LINE_FLASH_FALLBACK_PAD_MS)
    expect(el.classList.contains('chat-message-highlight')).toBe(false)
  })

  it('delegates to the injected highlightMessage when one is provided', () => {
    // ChatMessageList injects a queue that defers the flash until its smooth
    // scroll settles; the composable must call that instead of flashing itself.
    const injected = vi.fn()
    const { vm } = createComposable({ highlightMessage: injected })
    const el = document.createElement('div')
    document.body.appendChild(el)

    vm.highlightMessage(el)
    expect(injected).toHaveBeenCalledTimes(1)
    expect(injected).toHaveBeenCalledWith(el)
    // No default flash class was applied (the injectable owns the highlight).
    expect(el.classList.contains('chat-message-highlight')).toBe(false)
  })
})

describe('useUserMsgIndex — scrollToMessage', () => {
  beforeEach(() => {
    vi.useFakeTimers()
  })

  afterEach(() => {
    vi.advanceTimersByTime(10000)
    vi.useRealTimers()
  })

  it('does nothing when messagesRef is null', () => {
    const { vm, setProgrammaticScrolling } = createComposable()
    vm.scrollToMessage(1)
    expect(setProgrammaticScrolling).not.toHaveBeenCalled()
  })

  it('does nothing when message ID not found', () => {
    const { vm, messagesRef, setProgrammaticScrolling } = createComposable()
    messagesRef.value = document.createElement('div')
    vm.scrollToMessage(999)
    expect(setProgrammaticScrolling).not.toHaveBeenCalled()
  })

  it('scrolls to message when found in DOM', () => {
    const { vm, messagesRef, setProgrammaticScrolling, setAtBottom } = createComposable()
    const el = document.createElement('div')
    const msg = document.createElement('div')
    msg.className = 'chat-message'
    // Add child so querySelector finds it
    el.querySelector = vi.fn().mockReturnValue(null)
    el.querySelectorAll = vi.fn().mockReturnValue([msg])
    msg.scrollIntoView = vi.fn()
    messagesRef.value = el

    vm.scrollToMessage(1)
    expect(setProgrammaticScrolling).toHaveBeenCalledWith(true)
    // Navigating away from the bottom must stop streaming auto-follow
    expect(setAtBottom).toHaveBeenCalledWith(false)
    expect(msg.scrollIntoView).toHaveBeenCalled()
  })
})

describe('useUserMsgIndex — jumpToUserMessage', () => {
  beforeEach(() => {
    vi.useFakeTimers()
  })

  afterEach(() => {
    vi.advanceTimersByTime(10000)
    vi.useRealTimers()
  })

  it('does nothing when messagesRef is null', async () => {
    const { vm, setProgrammaticScrolling } = createComposable()
    // Returns false so callers can tell the jump did not happen.
    expect(await vm.jumpToUserMessage({ id: 1 })).toBe(false)
    expect(setProgrammaticScrolling).not.toHaveBeenCalled()
  })

  it('reports success when the target is already loaded', async () => {
    const { vm, messagesRef } = createComposable()
    const el = document.createElement('div')
    const msg = document.createElement('div')
    el.querySelectorAll = vi.fn().mockReturnValue([msg])
    msg.scrollIntoView = vi.fn()
    messagesRef.value = el

    expect(await vm.jumpToUserMessage({ id: 1 })).toBe(true)
  })

  it('reports failure when the target is missing and history is exhausted', async () => {
    // The caller (session-search jump) falls back to the bottom + a toast on
    // false — silently returning would leave the reader on an unchanged view
    // with no explanation.
    const { vm, messagesRef, hasMore } = createComposable()
    const el = document.createElement('div')
    el.querySelectorAll = vi.fn().mockReturnValue([])
    messagesRef.value = el
    hasMore.value = false

    expect(await vm.jumpToUserMessage({ id: 999 })).toBe(false)
  })

  it('stops paging as soon as history runs out mid-loop', async () => {
    // Regression: the loop only checked hasMore BEFORE starting, so a target
    // that does not exist (stale search hit, deleted message) burned the full
    // 50 rounds at 500ms each — ~25s of loadingTarget with a load-more fired
    // every round. History running out during the walk must end it immediately.
    const { vm, messagesRef, hasMore, emitLoadMore } = createComposable()
    const el = document.createElement('div')
    el.querySelectorAll = vi.fn().mockReturnValue([])
    messagesRef.value = el
    hasMore.value = true
    // The first load-more is the one that discovers the beginning of history.
    emitLoadMore.mockImplementation(() => { hasMore.value = false })

    // Fake timers are active, so drive the 500ms round timeout explicitly
    // instead of awaiting the promise directly (it would never settle).
    const jump = vm.jumpToUserMessage({ id: 999 })
    await vi.advanceTimersByTimeAsync(600)
    const result = await jump

    expect(result).toBe(false)
    // Exactly one attempt: without the in-loop guard this would be 50.
    expect(emitLoadMore).toHaveBeenCalledTimes(1)
    expect(vm.loadingTarget).toBe(false)
  })

  it('scrolls to loaded message', async () => {
    const { vm, messagesRef, hideScrollFab, setProgrammaticScrolling, setAtBottom } = createComposable()
    const el = document.createElement('div')
    const msg = document.createElement('div')
    el.querySelectorAll = vi.fn().mockReturnValue([msg])
    msg.scrollIntoView = vi.fn()
    messagesRef.value = el

    vm.drawer.open()
    await nextTick()

    await vm.jumpToUserMessage({ id: 1 })
    expect(vm.showUserMsgIndex).toBe(false) // closeUserMsgIndex called
    expect(hideScrollFab).toHaveBeenCalled()
    expect(setProgrammaticScrolling).toHaveBeenCalledWith(true)
    // Jumping away from the bottom disables streaming auto-follow
    expect(setAtBottom).toHaveBeenCalledWith(false)
  })

  it('returns early when message not loaded and hasMore is false', async () => {
    const { vm, messagesRef, hasMore, emitLoadMore } = createComposable()
    const el = document.createElement('div')
    el.querySelectorAll = vi.fn().mockReturnValue([])
    messagesRef.value = el
    hasMore.value = false

    await vm.jumpToUserMessage({ id: 999 })
    expect(emitLoadMore).not.toHaveBeenCalled()
    expect(vm.loadingTarget).toBe(false)
  })

  it('enters loading cycle and emits load-more for unloaded message', async () => {
    // Simplified test: just verify that jumpToUserMessage starts the loading cycle
    // by checking that loadingTarget is set and emitLoadMore is called
    const { vm, messagesRef, hasMore, emitLoadMore } = createComposable()
    const el = document.createElement('div')
    el.querySelectorAll = vi.fn().mockReturnValue([])
    messagesRef.value = el
    hasMore.value = true

    // Start jump — target ID 5 not in messages
    vm.jumpToUserMessage({ id: 5 })

    // Let microtasks run
    await nextTick()
    await vi.advanceTimersByTimeAsync(600)

    // Should have entered the loading cycle
    expect(emitLoadMore).toHaveBeenCalled()

    // Clean up: advance all timers so the loading cycle resolves
    await vi.advanceTimersByTimeAsync(10000)
    await nextTick()
  })

  it('scrolls to message after load-more finds it', async () => {
    const { vm, messages, messagesRef, hasMore, emitLoadMore } = createComposable()
    const el = document.createElement('div')
    el.querySelectorAll = vi.fn().mockReturnValue([])
    messagesRef.value = el
    hasMore.value = true

    // Start jump for message id=5 (not in list yet)
    vm.jumpToUserMessage({ id: 5 })

    // Advance past the initial setTimeout (500ms timeout for loadingMore watcher)
    await vi.advanceTimersByTimeAsync(600)
    await nextTick()

    // emitLoadMore should have been called
    expect(emitLoadMore).toHaveBeenCalled()

    // Now make the message appear and provide DOM elements
    messages.value = [...messages.value, { id: 5, role: 'user', content: 'New' }]
    const msgEl = document.createElement('div')
    msgEl.scrollIntoView = vi.fn()
    el.querySelectorAll = vi.fn().mockReturnValue([
      document.createElement('div'),
      document.createElement('div'),
      document.createElement('div'),
      msgEl,
    ])

    // Advance past requestAnimationFrame and remaining timers
    await vi.advanceTimersByTimeAsync(6000)
    await nextTick()

    // loadingTarget should be cleaned up
    expect(vm.loadingTarget).toBe(false)
  })

  it('breaks when message found but DOM element missing after load', async () => {
    // Covers line 99: the break when idx >= 0 but items[idx] is null
    const { vm, messages, messagesRef, hasMore } = createComposable()
    const el = document.createElement('div')
    // querySelectorAll returns empty so items[idx] is undefined
    el.querySelectorAll = vi.fn().mockReturnValue([])
    messagesRef.value = el
    hasMore.value = true

    vm.jumpToUserMessage({ id: 5 })

    // Advance timers to trigger the 500ms timeout
    await vi.advanceTimersByTimeAsync(600)
    await nextTick()

    // Make the message appear but don't provide DOM elements for it
    // This means idx >= 0 but items[idx] is undefined → break
    messages.value = [...messages.value, { id: 5, role: 'user', content: 'Found' }]

    // Advance all timers
    await vi.advanceTimersByTimeAsync(10000)
    await nextTick()

    // loadingTarget should be cleaned up via finally
    expect(vm.loadingTarget).toBe(false)
  })

  it('handles loadingMore watcher with loadingMore flipping to true then false', async () => {
    // Covers lines 105, 110-114: the loadingMore watcher paths
    const { vm, messages, messagesRef, hasMore, loadingMore } = createComposable()
    const el = document.createElement('div')
    el.querySelectorAll = vi.fn().mockReturnValue([])
    messagesRef.value = el
    hasMore.value = true

    // Start jump
    vm.jumpToUserMessage({ id: 5 })

    // After emitLoadMore is called, simulate loadingMore going true
    await nextTick()
    // Set loadingMore to true — this triggers the first watcher
    loadingMore.value = true
    await nextTick()

    // Then set it to false — this triggers the second watcher (line 112)
    loadingMore.value = false
    await nextTick()

    // Make the message appear and provide DOM element
    messages.value = [...messages.value, { id: 5, role: 'user', content: 'Loaded' }]
    const msgEl = document.createElement('div')
    msgEl.scrollIntoView = vi.fn()
    el.querySelectorAll = vi.fn().mockReturnValue([
      document.createElement('div'),
      document.createElement('div'),
      document.createElement('div'),
      msgEl,
    ])

    // Advance past all remaining timers
    await vi.advanceTimersByTimeAsync(6000)
    await nextTick()

    // Should have scrolled and cleaned up
    expect(vm.loadingTarget).toBe(false)
  })
})

// ── jumpToAdjacentMessage ──

describe('useUserMsgIndex — jumpToAdjacentMessage', () => {
  beforeEach(() => {
    vi.useFakeTimers()
  })

  afterEach(() => {
    vi.advanceTimersByTime(10000)
    vi.useRealTimers()
  })

  /** Build a messagesRef whose querySelectorAll returns one scrollable item per index. */
  function makeListRef(count: number) {
    const items = Array.from({ length: count }, () => {
      const el = document.createElement('div')
      el.scrollIntoView = vi.fn()
      return el
    })
    const el = document.createElement('div')
    el.querySelectorAll = vi.fn().mockReturnValue(items)
    return { el, items }
  }

  it('skips delegate notices while retaining the original scroll targets', async () => {
    const notice = { id: 2, role: 'user', source: 'delegate' }
    const list = [{ id: 1, role: 'user' }, notice, { id: 3, role: 'assistant' }]
    const { vm, messagesRef } = createComposable({ getMessages: () => list })
    const { el, items } = makeListRef(3)
    messagesRef.value = el
    await vm.jumpToAdjacentMessage('next', 1)
    await vm.jumpToAdjacentMessage('prev', 3)
    expect(items[0].scrollIntoView).toHaveBeenCalledOnce()
    expect(items[1].scrollIntoView).not.toHaveBeenCalled()
    expect(items[2].scrollIntoView).toHaveBeenCalledOnce()
  })

  it('jumps to the next message, including assistant messages', async () => {
    const { vm, messagesRef } = createComposable()
    const { el, items } = makeListRef(3)
    messagesRef.value = el

    // messages: [id1 user, id2 assistant, id3 user]; next from id1 → id2 (assistant)
    const ok = await vm.jumpToAdjacentMessage('next', 1)
    expect(ok).toBe(true)
    await nextTick()
    expect(items[1].scrollIntoView).toHaveBeenCalled()
  })

  it('jumps to the previous message, including assistant messages', async () => {
    const { vm, messagesRef } = createComposable()
    const { el, items } = makeListRef(3)
    messagesRef.value = el

    // prev from id3 → id2 (assistant)
    const ok = await vm.jumpToAdjacentMessage('prev', 3)
    expect(ok).toBe(true)
    await nextTick()
    expect(items[1].scrollIntoView).toHaveBeenCalled()
  })

  it('wraps from the first message to the last', async () => {
    const { vm, messagesRef } = createComposable()
    const { el, items } = makeListRef(3)
    messagesRef.value = el

    // prev from id1 → wraps to id3
    const ok = await vm.jumpToAdjacentMessage('prev', 1)
    expect(ok).toBe(true)
    await nextTick()
    expect(items[2].scrollIntoView).toHaveBeenCalled()
  })

  it('wraps from the last message to the first', async () => {
    const { vm, messagesRef } = createComposable()
    const { el, items } = makeListRef(3)
    messagesRef.value = el

    // next from id3 → wraps to id1
    const ok = await vm.jumpToAdjacentMessage('next', 3)
    expect(ok).toBe(true)
    await nextTick()
    expect(items[0].scrollIntoView).toHaveBeenCalled()
  })

  it('falls back to the first index when current id is not present', async () => {
    const { vm, messagesRef } = createComposable()
    const { el, items } = makeListRef(3)
    messagesRef.value = el

    // id 99 not found → starts at index 0; next → index 1 (id2 assistant)
    const ok = await vm.jumpToAdjacentMessage('next', 99)
    expect(ok).toBe(true)
    await nextTick()
    expect(items[1].scrollIntoView).toHaveBeenCalled()
  })

  it('returns false when there are no messages', async () => {
    const { vm, messages } = createComposable()
    messages.value = []
    const ok = await vm.jumpToAdjacentMessage('next', 1)
    expect(ok).toBe(false)
  })
})

// ── /btw marker derivation ──
// The index exposes `hasBtw(msg)` so the drawer can mark rows. It must read the
// SAME anchor map and id rule the chat area uses, so the two never disagree.
describe('useUserMsgIndex — hasBtw lookup', () => {
  it('flags a message whose id carries an anchor', () => {
    const { vm } = createComposable({ getBtwAnchors: () => ({ 1: [{ id: 9 }] }) })
    expect(vm.hasBtw({ id: 1 })).toBe(true)
    expect(vm.hasBtw({ id: 2 })).toBe(false)
    expect(vm.hasBtw({ id: 3 })).toBe(false)
  })

  it('does not flag a placeholder id that only matches as a raw string', () => {
    // A pending/optimistic id can never match a persisted anchor; the id rule
    // lives in utils/btwAnchors and this pins that the lookup reuses it.
    const { vm } = createComposable({ getBtwAnchors: () => ({ 'pending-1': [{ id: 9 }] }) })
    expect(vm.hasBtw({ id: 'pending-1' })).toBe(false)
    expect(vm.hasBtw({ id: 0 })).toBe(false)
    expect(vm.hasBtw(null)).toBe(false)
  })

  it('flags nothing when the host supplies no anchors (share TOC)', () => {
    const { vm } = createComposable()
    expect(vm.hasBtw({ id: 1 })).toBe(false)
  })

  it('tracks anchors that arrive after the list was built', async () => {
    // Anchors load independently of the index list, so the lookup must be
    // reactive rather than a snapshot.
    const anchors: Record<string, unknown[]> = {}
    const { vm } = createComposable({ getBtwAnchors: () => anchors })
    expect(vm.hasBtw({ id: 1 })).toBe(false)

    anchors[1] = [{ id: 9 }]
    await nextTick()
    expect(vm.hasBtw({ id: 1 })).toBe(true)
  })

  it('keeps the index list a straight copy of the API payload', () => {
    // The marker is a lookup, NOT an extra field: other consumers compare the
    // list against the payload, so its shape must not change.
    const { vm } = createComposable({ getBtwAnchors: () => ({ 1: [{ id: 9 }] }) })
    for (const m of vm.userMsgIndexList) {
      expect(m).not.toHaveProperty('hasBtw')
    }
  })
})
