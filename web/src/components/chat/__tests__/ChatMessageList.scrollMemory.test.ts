import { describe, expect, it, vi, beforeEach, afterEach } from 'vitest'
import { mount } from '@vue/test-utils'
import { createI18n } from 'vue-i18n'
import { defineComponent, h, nextTick, ref } from 'vue'
import { SCROLL_STOP_MS } from '@/utils/scrollState'

/**
 * Behaviour tests for the session-switch scroll memory (issue #576).
 *
 * jsdom has no layout: scrollHeight/clientHeight are 0 and setting scrollTop
 * does not move anything, so the geometry is faked explicitly on the scroll
 * container. That is the whole point of these tests — the decision is made from
 * real numbers, not from reading the source.
 */

vi.mock('lucide-vue-next', async (importOriginal) => {
  const actual = await importOriginal<Record<string, unknown>>()
  const out: Record<string, unknown> = {}
  for (const key of Object.keys(actual)) {
    out[key] = defineComponent({ name: key, render: () => null })
  }
  return out
})

vi.mock('@/composables/useTabDrawer', () => ({
  useTabDrawer: () => ({
    isOpen: { value: false },
    effectiveOpen: { value: false },
    open: vi.fn(),
    close: vi.fn(),
    toggle: vi.fn(),
  }),
}))

// A message row that keeps the real hooks the restore looks for: the class the
// selector matches and the data-msg-key the anchor comparison uses.
vi.mock('../ChatMessageItem.vue', () => ({
  default: defineComponent({
    name: 'ChatMessageItem',
    props: ['msg'],
    setup(props) {
      return () =>
        h(
          'div',
          {
            class: 'chat-message',
            'data-msg-key': props.msg?.id ? `db-${props.msg.id}` : null,
            'data-streaming': props.msg?.streaming ? 'true' : null,
          },
          `msg-${props.msg?.id}`,
        )
    },
  }),
}))

vi.mock('@/components/common/AvatarStack.vue', () => ({ default: { render: () => null } }))
vi.mock('@/components/common/AgentIcon.vue', () => ({ default: { render: () => null } }))
vi.mock('@/components/common/LoadingIndicator.vue', () => ({ default: { render: () => null } }))
vi.mock('@/components/common/ProviderIcon.vue', () => ({ default: { render: () => null } }))
vi.mock('../UserMsgIndexDrawer.vue', () => ({ default: { render: () => null } }))
vi.mock('@/components/common/TableRowModal.vue', () => ({ default: { render: () => null } }))
vi.mock('@/components/file/CodeLinkPreview.vue', () => ({ default: { render: () => null } }))
vi.mock('@/composables/useCodeLinkPreview.ts', () => ({
  useCodeLinkPreview: () => ({
    enabled: { value: false },
    containerRef: null,
    close: vi.fn(),
  }),
  handleVerifiedFilePathClick: () => {},
}))
// Must be a REAL ref: the interaction composable destructures `active` and the
// template tests `!textSelecting`. A bare { value: false } object is truthy, so
// the scroll FAB would never render and the hint assertion below could not pass.
vi.mock('@/composables/useTextSelection.ts', () => ({
  useTextSelectionActive: () => ({ active: ref(false) }),
}))
vi.mock('@/composables/useFilePathAnnotation.ts', () => ({
  registerWorktreeCacheClearter: () => {},
  useFilePathAnnotation: () => ({ openFilePath: vi.fn(), readLineTargetFromEl: vi.fn() }),
}))
vi.mock('@/composables/useCodeBlockHeader.ts', () => ({
  handleCodeBlockClick: vi.fn(),
  handleTableBlockClick: vi.fn(),
  closeAllTableBlockMenus: vi.fn(),
  closeAllBlockCopyMenus: vi.fn(),
}))
vi.mock('@/composables/useLocalhostAnnotation.ts', () => ({
  useLocalhostUrlClickHandler: () => ({ handleLocalhostUrlClick: vi.fn() }),
}))
vi.mock('@/composables/useDoubleClickCopy.ts', () => ({
  useDoubleClickCopy: () => ({ handleDblClick: vi.fn() }),
}))
vi.mock('@/composables/useDialog', () => ({ useDialog: () => ({ confirm: vi.fn() }) }))
vi.mock('@/composables/useUserMsgIndex.ts', () => ({
  useUserMsgIndex: () => ({
    userMsgIndexList: ref([]),
    drawer: { effectiveOpen: { value: false }, isOpen: { value: false }, open: vi.fn(), close: vi.fn() },
    loadingTarget: { value: null },
    loadingIndex: { value: false },
    toggleUserMsgIndex: vi.fn(),
    closeUserMsgIndex: vi.fn(),
    jumpToUserMessage: vi.fn(),
    jumpToAdjacentMessage: vi.fn(),
    scrollToMessage: vi.fn(),
    ensureIndexLoaded: vi.fn(),
    refreshIndexIfStale: vi.fn(),
    hasBtw: () => false,
  }),
}))
vi.mock('@/composables/useTableRowExpand.ts', () => ({
  useTableRowExpand: () => ({
    tableRowModal: { value: null },
    closeTableRowModal: vi.fn(),
    tableRowPrev: vi.fn(),
    tableRowNext: vi.fn(),
    handleTableRowClick: vi.fn(),
    onTableMouseDown: vi.fn(),
    onTableTouchStart: vi.fn(),
  }),
}))
vi.mock('@/stores/app.ts', () => ({ store: { state: {} } }))
vi.mock('@/utils/appLog', () => ({ appLog: { w: vi.fn(), e: vi.fn(), i: vi.fn(), d: vi.fn() } }))
vi.mock('@/utils/domFlash', () => ({ flashElement: vi.fn() }))

// The running-session set is module-level global state; the save contract reads
// it to decide whether a session may be remembered at all (WARN-008). A REAL
// ref, not a plain object: the component reads `runningSessions.value.has(...)`,
// and a bare `{}` would throw instead of exercising the branch.
vi.mock('@/composables/useSessionIdentity', async () => {
  const { ref } = await import('vue')
  return { runningSessions: ref(new Set<string>()) }
})

import ChatMessageList from '../ChatMessageList.vue'
import en from '@/i18n/locales/en'
import {
  saveChatScrollPosition,
  hasChatScrollPosition,
  getChatScrollPosition,
  clearChatScrollPosition,
  _resetChatScrollMemory,
  _reloadChatScrollMemory,
} from '@/utils/chatScrollMemory'
import { useAppForeground } from '@/composables/useAppForeground'
import { runningSessions } from '@/composables/useSessionIdentity'
import { NEAR_BOTTOM_PX } from '@/utils/scrollState'

const i18n = createI18n({ legacy: false, locale: 'en', messages: { en } })

interface Geometry {
  scrollHeight: number
  clientHeight: number
  scrollTop: number
}

/**
 * Fake the scroll container's geometry. jsdom reports 0 for everything and
 * clamps nothing, so without this every distance calculation is 0 and the test
 * would pass no matter what the component does.
 */
function fakeGeometry(el: HTMLElement, init: Geometry) {
  const state = { ...init }
  Object.defineProperty(el, 'scrollHeight', {
    configurable: true,
    get: () => state.scrollHeight,
  })
  Object.defineProperty(el, 'clientHeight', {
    configurable: true,
    get: () => state.clientHeight,
  })
  Object.defineProperty(el, 'scrollTop', {
    configurable: true,
    get: () => state.scrollTop,
    set: (v: number) => { state.scrollTop = v },
  })
  Object.defineProperty(el, 'scrollTo', {
    configurable: true,
    value: (opts: { top: number }) => { state.scrollTop = opts.top },
  })
  Object.defineProperty(el, 'getBoundingClientRect', {
    configurable: true,
    value: () => ({
      top: 0, left: 0, right: 0, bottom: state.clientHeight,
      width: 0, height: state.clientHeight, x: 0, y: 0, toJSON: () => ({}),
    }),
  })
  return state
}

function mountList(props: Record<string, unknown> = {}) {
  return mount(ChatMessageList, {
    props: {
      messages: [],
      expandedTools: {},
      blockTasks: {},
      blockAskQuestions: {},
      agents: [{ id: 'a1', name: 'A' }],
      staticBlockCache: {},
      active: true,
      currentSessionId: 's1',
      ...props,
    },
    global: { plugins: [i18n] },
  })
}

const containerOf = (wrapper: ReturnType<typeof mountList>) =>
  wrapper.get('.chat-messages').element as HTMLElement

const msgs = (...ids: number[]) => ids.map((id) => ({ id, role: id % 2 ? 'user' : 'assistant', content: `m${id}` }))

/** Wait for the deferred restore (nextTick → rAF, possibly a retry chain). */
async function flushRestore(frames = 6) {
  for (let i = 0; i < frames; i++) {
    await new Promise((r) => requestAnimationFrame(() => r(null)))
    await nextTick()
  }
}

beforeEach(() => {
  _resetChatScrollMemory()
  runningSessions.value = new Set()
})

afterEach(() => {
  _resetChatScrollMemory()
  runningSessions.value = new Set()
})

describe('ChatMessageList — saving the position of the session being left', () => {
  it('saves the old session when it is away from the bottom', async () => {
    const wrapper = mountList({ messages: msgs(1) })
    fakeGeometry(containerOf(wrapper), { scrollHeight: 2000, clientHeight: 500, scrollTop: 300 })

    await wrapper.setProps({ currentSessionId: 's2' })

    const entry = getChatScrollPosition('s1')
    expect(entry).toBeDefined()
    expect(entry?.scrollTop).toBe(300)
    // max = 1500 → ratio describes the same place if the content reloads taller
    expect(entry?.ratio).toBeCloseTo(300 / 1500, 5)
    wrapper.unmount()
  })

  it('forgets the session when it is left at the bottom', async () => {
    // Pre-seed a stale memory: being at the bottom on the way out must CLEAR it,
    // otherwise returning would restore an old position instead of the newest
    // content the user was actually looking at.
    saveChatScrollPosition('s1', { scrollTop: 100, anchorKey: '', anchorOffset: 0, ratio: 0.1 })
    const wrapper = mountList({ messages: msgs(1) })
    fakeGeometry(containerOf(wrapper), {
      scrollHeight: 2000,
      clientHeight: 500,
      scrollTop: 2000 - 500 - (NEAR_BOTTOM_PX - 1),
    })

    await wrapper.setProps({ currentSessionId: 's2' })

    expect(hasChatScrollPosition('s1')).toBe(false)
    wrapper.unmount()
  })

  it('savePositionNow applies the same contract for an external teardown', async () => {
    const wrapper = mountList({ messages: msgs(1) })
    fakeGeometry(containerOf(wrapper), { scrollHeight: 2000, clientHeight: 500, scrollTop: 700 })

    ;(wrapper.vm as unknown as { savePositionNow: () => void }).savePositionNow()

    expect(getChatScrollPosition('s1')?.scrollTop).toBe(700)
    wrapper.unmount()
  })

  it('a same-id rebuild restores the position it just saved', async () => {
    // The resume rebuild (#805) and the refresh button clear the array and
    // refetch it while the session id STAYS the same, so the session watcher
    // never runs and nothing armed the restore: the reader was parked back at
    // the top of the conversation (scrollTop reset) after every window switch.
    const wrapper = mountList({ messages: msgs(1, 2, 3) })
    const el = containerOf(wrapper)
    const geo = fakeGeometry(el, { scrollHeight: 2000, clientHeight: 500, scrollTop: 700 })
    const vm = wrapper.vm as unknown as { savePositionNow: () => void }

    vm.savePositionNow()
    // switchSession clears the array before the refetch. A real browser clamps
    // scrollTop to the now-zero scroll range; jsdom does not, so the clamp is
    // modelled here — without it the offset would survive by accident and the
    // test would pass no matter what the component does.
    await wrapper.setProps({ messages: [] })
    geo.scrollTop = 0
    // The authoritative snapshot lands (same session id).
    await wrapper.setProps({ messages: msgs(1, 2, 3) })
    await flushRestore()

    expect(geo.scrollTop).toBe(700)
    wrapper.unmount()
  })

  it('never remembers a running session (its output is the point)', async () => {
    // shouldRestoreChatScroll refuses to restore into a running session, so an
    // entry written for one could only ever be ignored — or worse, restored
    // after the turn finished, hiding the reply that just landed. The save side
    // must therefore apply the same rule instead of storing a dead position.
    runningSessions.value = new Set(['s1'])
    const wrapper = mountList({ messages: msgs(1) })
    fakeGeometry(containerOf(wrapper), { scrollHeight: 2000, clientHeight: 500, scrollTop: 300 })

    await wrapper.setProps({ currentSessionId: 's2' })

    expect(hasChatScrollPosition('s1')).toBe(false)
    wrapper.unmount()
  })

  it('drops a stale memory for a session that started running', async () => {
    // A position saved while the session was still can go stale if the session
    // is then run and the user leaves mid-turn: the reader is no longer where
    // they were, so the old entry must not survive.
    saveChatScrollPosition('s1', { scrollTop: 100, anchorKey: '', anchorOffset: 0, ratio: 0.1 })
    runningSessions.value = new Set(['s1'])
    const wrapper = mountList({ messages: msgs(1) })
    fakeGeometry(containerOf(wrapper), { scrollHeight: 2000, clientHeight: 500, scrollTop: 300 })

    await wrapper.setProps({ currentSessionId: 's2' })

    expect(hasChatScrollPosition('s1')).toBe(false)
    wrapper.unmount()
  })
})

describe('ChatMessageList — restoring a still session position', () => {
  it('restores the saved offset and holds it (no yank to bottom)', async () => {
    saveChatScrollPosition('s2', { scrollTop: 300, anchorKey: '', anchorOffset: 0, ratio: 0.2 })
    const wrapper = mountList({ messages: msgs(1) })
    const el = containerOf(wrapper)
    const geo = fakeGeometry(el, { scrollHeight: 2000, clientHeight: 500, scrollTop: 2000 - 500 })

    await wrapper.setProps({ currentSessionId: 's2' })
    await wrapper.setProps({ messages: msgs(1, 2) })
    await flushRestore()

    expect(geo.scrollTop).toBe(300)
    // The temporary restore hold must be ACTIVE after restoring into the
    // middle: otherwise the next render flush / async layout settling pins the
    // reader back to the bottom, which is the exact bug this feature fixes.
    const vm = wrapper.vm as unknown as { shouldStayPinned: () => boolean }
    expect(vm.shouldStayPinned()).toBe(false)
    wrapper.unmount()
  })

  it('does not clamp when the restored history is still shorter than it was', async () => {
    // The user left at 1200 in a 2000px document; on return only part of the
    // history is loaded (800px tall), then the rest arrives. Clamping at the
    // first attempt would strand the reader at the top.
    saveChatScrollPosition('s2', { scrollTop: 1200, anchorKey: '', anchorOffset: 0, ratio: 0.6 })
    const wrapper = mountList({ messages: msgs(1) })
    const el = containerOf(wrapper)
    const geo = fakeGeometry(el, { scrollHeight: 800, clientHeight: 500, scrollTop: 0 })

    await wrapper.setProps({ currentSessionId: 's2' })
    await wrapper.setProps({ messages: msgs(1, 2) })
    // Let the first attempts run while the content is still short.
    await flushRestore(3)
    expect(geo.scrollTop).toBe(0)

    // Older history / images finish loading.
    geo.scrollHeight = 2000
    await flushRestore()

    expect(geo.scrollTop).toBe(1200)
    wrapper.unmount()
  })

  it('lands the anchor message back at its saved viewport offset', async () => {
    // anchorOffset is the anchor's distance from the container top when the
    // user left. Pixels alone would drift once any block above it re-renders.
    saveChatScrollPosition('s2', { scrollTop: 300, anchorKey: 'db-2', anchorOffset: 40, ratio: 0.2 })
    const wrapper = mountList({ messages: msgs(1) })
    const el = containerOf(wrapper)
    fakeGeometry(el, { scrollHeight: 2000, clientHeight: 500, scrollTop: 0 })

    await wrapper.setProps({ currentSessionId: 's2' })
    await wrapper.setProps({ messages: msgs(1, 2) })
    // The anchor row sits 100px below the container top in this layout.
    const anchorRow = wrapper.findAll('.chat-message')[1].element as HTMLElement
    Object.defineProperty(anchorRow, 'getBoundingClientRect', {
      configurable: true,
      value: () => ({ top: 100, left: 0, right: 0, bottom: 140, width: 0, height: 40, x: 0, y: 100, toJSON: () => ({}) }),
    })
    await flushRestore()

    // 300 (saved pixel) + (100 − (0 + 40)) = 360
    expect(el.scrollTop).toBe(360)
    wrapper.unmount()
  })

  it('wins over the load-time bottom pin (syncSessionState calls onScrollBottom(false))', async () => {
    // The real switch sequence is: db_load lands → messages watcher arms the
    // restore → syncSessionState calls onScrollBottom(forceScrollBottom=false),
    // which pins to the bottom synchronously in its nextTick. The restore must
    // still be the last write, or every session would land at the bottom with
    // the memory silently discarded.
    saveChatScrollPosition('s2', { scrollTop: 300, anchorKey: '', anchorOffset: 0, ratio: 0.2 })
    const wrapper = mountList({ messages: msgs(1) })
    const el = containerOf(wrapper)
    const geo = fakeGeometry(el, { scrollHeight: 2000, clientHeight: 500, scrollTop: 0 })

    await wrapper.setProps({ currentSessionId: 's2' })
    await wrapper.setProps({ messages: msgs(1, 2) })
    ;(wrapper.vm as unknown as { scrollToBottom: (f?: boolean) => void }).scrollToBottom(false)
    await flushRestore()

    expect(geo.scrollTop).toBe(300)
    wrapper.unmount()
  })

  it('a force pin from a restored-position hold clears the hold and follows', async () => {
    saveChatScrollPosition('s2', { scrollTop: 300, anchorKey: '', anchorOffset: 0, ratio: 0.2 })
    const wrapper = mountList({ messages: msgs(1) })
    const el = containerOf(wrapper)
    const geo = fakeGeometry(el, { scrollHeight: 2000, clientHeight: 500, scrollTop: 0 })

    await wrapper.setProps({ currentSessionId: 's2' })
    await wrapper.setProps({ messages: msgs(1, 2) })
    await flushRestore()
    const vm = wrapper.vm as unknown as {
      shouldStayPinned: () => boolean
      scrollToBottom: (force?: boolean) => void
    }
    expect(vm.shouldStayPinned()).toBe(false)

    vm.scrollToBottom(true)
    await flushRestore()

    expect(vm.shouldStayPinned()).toBe(true)
    expect(geo.scrollTop).toBeGreaterThan(300)
    wrapper.unmount()
  })

  it('the back-to-bottom action clears a restored-position hold', async () => {
    saveChatScrollPosition('s2', { scrollTop: 300, anchorKey: '', anchorOffset: 0, ratio: 0.2 })
    const wrapper = mountList({ messages: msgs(1) })
    const el = containerOf(wrapper)
    fakeGeometry(el, { scrollHeight: 2000, clientHeight: 500, scrollTop: 0 })

    await wrapper.setProps({ currentSessionId: 's2' })
    await wrapper.setProps({ messages: msgs(1, 2) })
    await flushRestore()
    const vm = wrapper.vm as unknown as {
      shouldStayPinned: () => boolean
      scrollToBottomSmooth: () => void
    }
    expect(vm.shouldStayPinned()).toBe(false)

    vm.scrollToBottomSmooth()
    await nextTick()

    expect(vm.shouldStayPinned()).toBe(true)
    wrapper.unmount()
  })

  it('resumes follow when new output arrives after restoring a mid-history position', async () => {
    // The restore hold is temporary: it keeps the reader at their saved place
    // through async layout settling, but a genuinely new output row means the
    // session is live again — follow must resume instead of staying parked.
    saveChatScrollPosition('s2', { scrollTop: 300, anchorKey: '', anchorOffset: 0, ratio: 0.2 })
    const wrapper = mountList({ messages: msgs(1) })
    const el = containerOf(wrapper)
    const geo = fakeGeometry(el, { scrollHeight: 2000, clientHeight: 500, scrollTop: 0 })

    await wrapper.setProps({ currentSessionId: 's2' })
    await wrapper.setProps({ messages: msgs(1, 2) })
    await flushRestore()
    expect(geo.scrollTop).toBe(300)
    const vm = wrapper.vm as unknown as { shouldStayPinned: () => boolean }
    expect(vm.shouldStayPinned()).toBe(false)

    // New assistant row appended while streaming.
    await wrapper.setProps({
      messages: [
        ...msgs(1, 2),
        { id: 3, role: 'assistant', streaming: true, content: 'new output' },
      ],
    })
    await flushRestore()

    expect(vm.shouldStayPinned()).toBe(true)
    expect(geo.scrollTop).toBeGreaterThan(300)
    wrapper.unmount()
  })

  it('does not restore into a session the user already left again', async () => {
    saveChatScrollPosition('s2', { scrollTop: 300, anchorKey: '', anchorOffset: 0, ratio: 0.2 })
    const wrapper = mountList({ messages: msgs(1) })
    const el = containerOf(wrapper)
    const geo = fakeGeometry(el, { scrollHeight: 2000, clientHeight: 500, scrollTop: 1500 })

    await wrapper.setProps({ currentSessionId: 's2' })
    await wrapper.setProps({ messages: msgs(1, 2) })
    // Switch away again before the deferred restore runs.
    await wrapper.setProps({ currentSessionId: 's3' })
    await flushRestore()

    // The restore must have been abandoned — the viewport still belongs to s3.
    expect(geo.scrollTop).toBe(1500)
    wrapper.unmount()
  })

  it('abandons the restore once the user takes the viewport back', async () => {
    // The retry chain runs for up to MAX_RESTORE_TRIES frames (~1s of layout
    // settling). If the user grabs the scrollbar during that window, the final
    // write must not drag them back to the saved position — their gesture is
    // the newer intent.
    saveChatScrollPosition('s2', { scrollTop: 1200, anchorKey: '', anchorOffset: 0, ratio: 0.6 })
    const wrapper = mountList({ messages: msgs(1) })
    const el = containerOf(wrapper)
    // maxScroll = 200, so the saved 1200 cannot land yet and the chain retries.
    const geo = fakeGeometry(el, { scrollHeight: 700, clientHeight: 500, scrollTop: 0 })

    await wrapper.setProps({ currentSessionId: 's2' })
    await wrapper.setProps({ messages: msgs(1, 2) })
    // Let the retry chain start while the content is still too short.
    await flushRestore(2)
    expect(geo.scrollTop).toBe(0)

    // The user starts dragging: mousedown on the list sets the user-input flag
    // (the same one shouldPin consults).
    await wrapper.get('.chat-messages').trigger('mousedown')
    // The content finishes loading and the user has moved the viewport.
    geo.scrollHeight = 2000
    geo.scrollTop = 900
    await flushRestore()

    expect(geo.scrollTop).toBe(900, 'the restore must not yank the user back')
    wrapper.unmount()
  })
})

describe('ChatMessageList — new output while away lands at the bottom (issue #870)', () => {
  it('does not restore a stale mid-list position when messages arrived while away', async () => {
    saveChatScrollPosition('s2', {
      scrollTop: 300, anchorKey: '', anchorOffset: 0, ratio: 0.2, tailId: '2',
    })
    const wrapper = mountList({ messages: msgs(1) })
    const el = containerOf(wrapper)
    const geo = fakeGeometry(el, { scrollHeight: 2000, clientHeight: 500, scrollTop: 0 })

    await wrapper.setProps({ currentSessionId: 's2' })
    // The session was still when left, but grew while the user was elsewhere.
    await wrapper.setProps({ messages: msgs(1, 2, 3) })
    await flushRestore()

    expect(geo.scrollTop).toBe(2000)
    expect(hasChatScrollPosition('s2')).toBe(false)
    wrapper.unmount()
  })

  it('still restores when the tail message is unchanged', async () => {
    saveChatScrollPosition('s2', {
      scrollTop: 300, anchorKey: '', anchorOffset: 0, ratio: 0.2, tailId: '2',
    })
    const wrapper = mountList({ messages: msgs(1) })
    const el = containerOf(wrapper)
    const geo = fakeGeometry(el, { scrollHeight: 2000, clientHeight: 500, scrollTop: 0 })

    await wrapper.setProps({ currentSessionId: 's2' })
    await wrapper.setProps({ messages: msgs(1, 2) })
    await flushRestore()

    expect(geo.scrollTop).toBe(300)
    wrapper.unmount()
  })

  it('lands at the bottom when the parent reports the session is generating', async () => {
    // The session-list cache can lag behind the authoritative history response:
    // switchSession armed a restore before it learned the session is running.
    // The list must trust the live generating state and show the newest output.
    saveChatScrollPosition('s2', {
      scrollTop: 300, anchorKey: '', anchorOffset: 0, ratio: 0.2, tailId: '2',
    })
    const wrapper = mountList({ messages: msgs(1) })
    const el = containerOf(wrapper)
    const geo = fakeGeometry(el, { scrollHeight: 2000, clientHeight: 500, scrollTop: 0 })

    await wrapper.setProps({ currentSessionId: 's2', generating: true })
    await wrapper.setProps({ messages: msgs(1, 2) })
    await flushRestore()

    expect(geo.scrollTop).toBe(2000)
    expect(hasChatScrollPosition('s2')).toBe(false)
    wrapper.unmount()
  })

  it('remembers the tail even when the store clears messages before the id changes', async () => {
    // The real switch sequence clears the array BEFORE currentSessionId changes,
    // so the session watcher cannot read the tail from props.messages — it must
    // use the last known tail captured while the old session was still shown.
    const wrapper = mountList({ messages: msgs(1, 2) })
    const el = containerOf(wrapper)
    const geo = fakeGeometry(el, { scrollHeight: 2000, clientHeight: 500, scrollTop: 300 })

    // clear + switch in the same flush
    await wrapper.setProps({ currentSessionId: 's2', messages: [] })
    expect(getChatScrollPosition('s1')?.tailId).toBe('2')

    // returning later to s1 with a new tail must land at the bottom
    await wrapper.setProps({ currentSessionId: 's1' })
    await wrapper.setProps({ messages: msgs(1, 2, 3) })
    await flushRestore()

    expect(geo.scrollTop).toBe(2000)
    wrapper.unmount()
  })

  it('scopes the remembered tail to its own session on a same-flush switch', async () => {
    // Node view → run view changes both messages and currentSessionId in one
    // flush; the saved tail for the session being left must come from that
    // session, never from the incoming one.
    const wrapper = mountList({ messages: msgs(1, 2) })
    const el = containerOf(wrapper)
    fakeGeometry(el, { scrollHeight: 2000, clientHeight: 500, scrollTop: 300 })

    await wrapper.setProps({ currentSessionId: 's2', messages: msgs(10, 20) })
    expect(getChatScrollPosition('s1')?.tailId).toBe('2')
    wrapper.unmount()
  })

  it('abandons an in-flight restore when a new message arrives while retrying', async () => {
    saveChatScrollPosition('s2', {
      scrollTop: 1200, anchorKey: '', anchorOffset: 0, ratio: 0.6, tailId: '2',
    })
    const wrapper = mountList({ messages: msgs(1) })
    const el = containerOf(wrapper)
    const geo = fakeGeometry(el, { scrollHeight: 700, clientHeight: 500, scrollTop: 0 })

    await wrapper.setProps({ currentSessionId: 's2' })
    await wrapper.setProps({ messages: msgs(1, 2) })
    // Content too short for 1200 → restore keeps retrying.
    await flushRestore(2)
    expect(geo.scrollTop).toBe(0)

    // A new message lands mid-retry: stop restoring and follow the newest row.
    await wrapper.setProps({ messages: msgs(1, 2, 3) })
    await flushRestore()

    expect(geo.scrollTop).toBe(700)
    expect(hasChatScrollPosition('s2')).toBe(false)
    wrapper.unmount()
  })
})

describe('ChatMessageList — "new messages" hint is not fooled by prepends', () => {
  it('does not re-show the jump-to-bottom FAB when older history is prepended', async () => {
    // load-more prepends older messages to the HEAD, so the array length grows
    // with no new message. A length-based check fired the hint on every
    // load-more while the reader sat at a restored position.
    saveChatScrollPosition('s2', { scrollTop: 300, anchorKey: '', anchorOffset: 0, ratio: 0.2 })
    const wrapper = mountList({ messages: msgs(1) })
    fakeGeometry(containerOf(wrapper), { scrollHeight: 2000, clientHeight: 500, scrollTop: 0 })

    await wrapper.setProps({ currentSessionId: 's2' })
    await wrapper.setProps({ messages: msgs(1, 2) })
    await flushRestore()
    expect(wrapper.find('.scroll-fab-group').exists()).toBe(true)

    // Dismiss the hint through the real path so the assertion below cannot pass
    // just because the restore left it showing.
    document.body.click()
    await nextTick()
    expect(wrapper.find('.scroll-fab-group').exists()).toBe(false)

    // Older history arrives at the head: 3 messages instead of 2, same tail.
    await wrapper.setProps({ messages: msgs(0, 1, 2) })

    expect(wrapper.find('.scroll-fab-group').exists()).toBe(false)
    wrapper.unmount()
  })

  it('still re-shows the FAB for new messages after the user manually scrolls away', async () => {
    // The control case for the temporary restore hold: once the user takes the
    // viewport back and scrolls away, a later appended message must not be
    // auto-followed — the jump-to-bottom hint stays the affordance.
    saveChatScrollPosition('s2', { scrollTop: 300, anchorKey: '', anchorOffset: 0, ratio: 0.2 })
    const wrapper = mountList({ messages: msgs(1) })
    const el = containerOf(wrapper)
    const geo = fakeGeometry(el, { scrollHeight: 2000, clientHeight: 500, scrollTop: 0 })

    await wrapper.setProps({ currentSessionId: 's2' })
    await wrapper.setProps({ messages: msgs(1, 2) })
    await flushRestore()
    document.body.click()
    await nextTick()
    expect(wrapper.find('.scroll-fab-group').exists()).toBe(false)

    // Real user gesture: mousedown → scroll to a mid-list position → release.
    await wrapper.get('.chat-messages').trigger('mousedown')
    geo.scrollTop = 300
    el.dispatchEvent(new Event('scroll'))
    document.dispatchEvent(new MouseEvent('mouseup'))
    await nextTick()

    await wrapper.setProps({ messages: msgs(1, 2, 3) })

    expect(wrapper.find('.scroll-fab-group').exists()).toBe(true)
    wrapper.unmount()
  })

  it('treats a numeric and a string id for the same message as the same tail', async () => {
    // Transient bubbles carry string ids and DB rows carry numbers. Without a
    // normalised comparison the id type flip alone would look like a new
    // message and pop the hint for nothing.
    saveChatScrollPosition('s2', { scrollTop: 300, anchorKey: '', anchorOffset: 0, ratio: 0.2 })
    const wrapper = mountList({ messages: msgs(1) })
    fakeGeometry(containerOf(wrapper), { scrollHeight: 2000, clientHeight: 500, scrollTop: 0 })

    await wrapper.setProps({ currentSessionId: 's2' })
    await wrapper.setProps({ messages: msgs(1, 2) })
    await flushRestore()
    document.body.click()
    await nextTick()
    expect(wrapper.find('.scroll-fab-group').exists()).toBe(false)

    await wrapper.setProps({
      messages: [
        { id: 1, role: 'user', content: 'm1' },
        { id: '2', role: 'assistant', content: 'm2' },
      ],
    })

    expect(wrapper.find('.scroll-fab-group').exists()).toBe(false)
    wrapper.unmount()
  })
})

describe('ChatMessageList — older history prefetches before the top edge', () => {
  /** Scroll to an offset and let the component observe it. */
  async function scrollTo(wrapper: ReturnType<typeof mountList>, geo: Geometry, top: number) {
    geo.scrollTop = top
    containerOf(wrapper).dispatchEvent(new Event('scroll'))
    await nextTick()
  }

  it('fires load-more while the top edge is still about a viewport away', async () => {
    const wrapper = mountList({ messages: msgs(1, 2, 3), hasMore: true, loadingMore: false })
    // maxScroll = 2500, so the reader sits mid-history, not at the bottom.
    const geo = fakeGeometry(containerOf(wrapper), {
      scrollHeight: 3000,
      clientHeight: 500,
      scrollTop: 2500,
    })
    // Band = max(400, clientHeight=500) = 500px.
    await scrollTo(wrapper, geo, 1200)
    expect(wrapper.emitted('load-more')).toBeUndefined()

    // Still 500px from the top — the reader has not reached the edge, and this
    // is exactly where the request must already be in flight.
    await scrollTo(wrapper, geo, 500)
    expect(wrapper.emitted('load-more')).toHaveLength(1)
    wrapper.unmount()
  })

  it('does not fire at all when there is no older history', async () => {
    const wrapper = mountList({ messages: msgs(1, 2, 3), hasMore: false })
    const geo = fakeGeometry(containerOf(wrapper), {
      scrollHeight: 3000,
      clientHeight: 500,
      scrollTop: 2500,
    })
    await scrollTo(wrapper, geo, 0)
    expect(wrapper.emitted('load-more')).toBeUndefined()
    wrapper.unmount()
  })

  it('stays armed until the load completes (no overlapping requests)', async () => {
    const wrapper = mountList({ messages: msgs(1, 2, 3), hasMore: true, loadingMore: false })
    const geo = fakeGeometry(containerOf(wrapper), {
      scrollHeight: 3000,
      clientHeight: 500,
      scrollTop: 2500,
    })
    await scrollTo(wrapper, geo, 400)
    await scrollTo(wrapper, geo, 200)
    await scrollTo(wrapper, geo, 0)
    expect(wrapper.emitted('load-more')).toHaveLength(1)

    // The page arrives: loadingMore true → false re-arms the guard.
    await wrapper.setProps({ loadingMore: true })
    await wrapper.setProps({ loadingMore: false })
    await scrollTo(wrapper, geo, 100)
    expect(wrapper.emitted('load-more')).toHaveLength(2)
    wrapper.unmount()
  })
})

describe('ChatMessageList — follow resumes on explicit live intent', () => {
  /** Establish a real user-scroll "away from bottom" state. */
  async function userScrollAway(
    wrapper: ReturnType<typeof mountList>,
    el: HTMLElement,
    geo: Geometry,
    top = 300,
  ) {
    await wrapper.get('.chat-messages').trigger('mousedown')
    geo.scrollTop = top
    el.dispatchEvent(new Event('scroll'))
    document.dispatchEvent(new MouseEvent('mouseup'))
    await nextTick()
  }

  it('jumping to the generating message re-enables follow', async () => {
    const originalScrollIntoView = Element.prototype.scrollIntoView
    Element.prototype.scrollIntoView = vi.fn()
    try {
      const wrapper = mountList({
        messages: [
          { id: 1, role: 'user', content: 'question' },
          { id: 2, role: 'assistant', streaming: true, content: 'answer' },
        ],
      })
      const el = containerOf(wrapper)
      const geo = fakeGeometry(el, { scrollHeight: 2000, clientHeight: 500, scrollTop: 300 })
      await userScrollAway(wrapper, el, geo)
      const vm = wrapper.vm as unknown as {
        shouldStayPinned: () => boolean
        scrollToGenerating: () => void
      }
      expect(vm.shouldStayPinned()).toBe(false)

      vm.scrollToGenerating()
      await nextTick()

      expect(vm.shouldStayPinned()).toBe(true)
      wrapper.unmount()
    } finally {
      Element.prototype.scrollIntoView = originalScrollIntoView
    }
  })

  it('a streaming turn keeps a real user scroll-away paused while tokens grow', async () => {
    // The core "never yank a reader" guarantee: within the SAME turn, a user
    // gesture away from the bottom stays respected as content grows.
    const wrapper = mountList({
      messages: [
        { id: 1, role: 'user', content: 'question' },
        { id: 2, role: 'assistant', streaming: true, content: 'a' },
      ],
    })
    const el = containerOf(wrapper)
    const geo = fakeGeometry(el, { scrollHeight: 2000, clientHeight: 500, scrollTop: 300 })
    await userScrollAway(wrapper, el, geo)
    const vm = wrapper.vm as unknown as { shouldStayPinned: () => boolean }
    expect(vm.shouldStayPinned()).toBe(false)

    // Same tail row, still streaming: only its content grows.
    await wrapper.setProps({
      messages: [
        { id: 1, role: 'user', content: 'question' },
        { id: 2, role: 'assistant', streaming: true, content: 'a much longer answer' },
      ],
    })
    await flushRestore()

    expect(vm.shouldStayPinned()).toBe(false)
    expect(geo.scrollTop).toBe(300)
    wrapper.unmount()
  })

  it('a new streaming turn does not yank while the user is still holding the scroll', async () => {
    const previous = [
      { id: 1, role: 'user', content: 'old question' },
      { id: 2, role: 'assistant', content: 'old answer' },
    ]
    const wrapper = mountList({ messages: previous })
    const el = containerOf(wrapper)
    const geo = fakeGeometry(el, { scrollHeight: 2000, clientHeight: 500, scrollTop: 300 })
    await userScrollAway(wrapper, el, geo)
    await wrapper.get('.chat-messages').trigger('mousedown')
    const vm = wrapper.vm as unknown as { shouldStayPinned: () => boolean }
    expect(vm.shouldStayPinned()).toBe(false)

    await wrapper.setProps({
      messages: [
        ...previous,
        { id: 3, role: 'assistant', streaming: true, content: 'next answer' },
      ],
    })
    await flushRestore()

    // Still dragging: the latched pause must survive this turn boundary.
    expect(vm.shouldStayPinned()).toBe(false)
    document.dispatchEvent(new MouseEvent('mouseup'))
    wrapper.unmount()
  })

  it('a new streaming turn clears a pause left by reading history in the previous turn', async () => {
    const previous = [
      { id: 1, role: 'user', content: 'old question' },
      { id: 2, role: 'assistant', content: 'old answer' },
    ]
    const wrapper = mountList({ messages: previous })
    const el = containerOf(wrapper)
    const geo = fakeGeometry(el, { scrollHeight: 2000, clientHeight: 500, scrollTop: 300 })
    await userScrollAway(wrapper, el, geo)
    const vm = wrapper.vm as unknown as { shouldStayPinned: () => boolean }
    expect(vm.shouldStayPinned()).toBe(false)

    // A new turn begins (new streaming row at the tail).
    await wrapper.setProps({
      messages: [
        ...previous,
        { id: 3, role: 'assistant', streaming: true, content: 'next answer' },
      ],
    })
    await flushRestore()

    expect(vm.shouldStayPinned()).toBe(true)
    expect(geo.scrollTop).toBeGreaterThan(300)
    wrapper.unmount()
  })
})

describe('ChatMessageList — prepend does not fight a programmatic scroll', () => {
  /**
   * The bug this pins: the top-band prefetch fires while "scroll to top" is
   * still animating, the older page is prepended, and the anchor correction
   * writes scrollTop — which CANCELS the smooth scroll. The viewport then stops
   * one page-height above the top, i.e. exactly where it started.
   *
   * `programmaticScrolling` is module-private, so it is armed the only way a
   * real user arms it: by clicking the scroll-to-top button.
   */
  async function armProgrammaticScroll(wrapper: ReturnType<typeof mountList>, geo: Geometry) {
    geo.scrollTop = 900
    containerOf(wrapper).dispatchEvent(new Event('scroll'))
    await nextTick()
    await wrapper.get('.scroll-fab-round').trigger('click')
    await nextTick()
  }

  it('still compensates when the user is scrolling by hand', async () => {
    // The mirror case: no programmatic scroll, so a prepend MUST hold the first
    // visible message in place or the reader is thrown down a page.
    //
    // jsdom does not grow scrollHeight when content is prepended, so growth is
    // modelled by a flag flipped on the tick AFTER the watcher sampled the old
    // height — the same ordering the real DOM has (watcher pre-flush, layout
    // grows, compensation in nextTick).
    const wrapper = mountList({ messages: msgs(1, 2, 3, 4), hasMore: true })
    const el = containerOf(wrapper)
    const geo = fakeGeometry(el, { scrollHeight: 3000, clientHeight: 500, scrollTop: 1200 })
    let grown = false
    Object.defineProperty(el, 'scrollHeight', {
      configurable: true,
      get: () => (grown ? 4000 : 3000),
    })

    const update = wrapper.setProps({ messages: msgs(0, 1, 2, 3, 4) })
    await nextTick()
    grown = true
    await update
    await nextTick()
    await nextTick()

    expect(geo.scrollTop, 'a manual reader keeps their place across the prepend').toBe(2200)
    wrapper.unmount()
  })

  it('does not compensate scrollTop for a prepend during a smooth scroll', async () => {
    // The regression this pins: the top-band prefetch fires while "scroll to
    // top" is still animating, the older page is prepended, and the anchor
    // correction writes scrollTop — which CANCELS the smooth scroll. The
    // viewport then stops one page-height below the top, i.e. exactly where it
    // started (the e2e failure read 1910 where the test expected < 1815).
    //
    // `programmaticScrolling` is module-private, so it is armed the only way a
    // real user arms it: by clicking the scroll-to-top button.
    const wrapper = mountList({ messages: msgs(1, 2, 3, 4), hasMore: true })
    const el = containerOf(wrapper)
    const geo = fakeGeometry(el, { scrollHeight: 3000, clientHeight: 500, scrollTop: 2500 })

    geo.scrollTop = 900
    el.dispatchEvent(new Event('scroll'))
    await nextTick()
    await wrapper.get('.scroll-fab-round').trigger('click')
    await nextTick()
    const afterClick = geo.scrollTop

    // The older page lands mid-animation: the list grows, scrollTop untouched.
    let grown = false
    Object.defineProperty(el, 'scrollHeight', {
      configurable: true,
      get: () => (grown ? 4000 : 3000),
    })
    const update = wrapper.setProps({ messages: msgs(0, 1, 2, 3, 4) })
    await nextTick()
    grown = true
    await update
    await nextTick()
    await nextTick()

    // The compensation would have added the prepended height (1000px) here,
    // which is what stopped the animation short.
    expect(geo.scrollTop, 'the smooth scroll must keep ownership of scrollTop').toBe(afterClick)
    wrapper.unmount()

    // `programmaticScrolling` is module state whose only production release is
    // onScrollStopped (SCROLL_STOP_MS after the last scroll event). Waiting it
    // out keeps this file from leaving the flag armed for anything appended
    // after it; the alternative (a test-only reset exported from the SFC) puts
    // test surface into production code for no other reason.
    // Deliberate: this is cleanup, not an assertion — there is no condition to
    // observe (the flag is module-private), so the fixed wait stays.
    await new Promise((r) => setTimeout(r, SCROLL_STOP_MS + 100))
  })
})

describe('ChatMessageList — reading position survives a WebView reload (issue #877)', () => {
  it('restores a persisted mid-history position after a simulated page reload', async () => {
    // Android can recreate/reload the WebView when the app returns from the
    // background. The old in-memory map died with the document, dropping the
    // reader at the newest message. A localStorage-backed entry must arm the
    // restore on mount (the session id is already set, so no id-change watcher
    // fires) and land back on the saved offset.
    saveChatScrollPosition('s2', {
      scrollTop: 300, anchorKey: '', anchorOffset: 0, ratio: 0.2, tailId: '2',
    })
    _reloadChatScrollMemory()

    const wrapper = mountList({ currentSessionId: 's2', messages: [] })
    const el = containerOf(wrapper)
    const geo = fakeGeometry(el, { scrollHeight: 2000, clientHeight: 500, scrollTop: 0 })

    await wrapper.setProps({ messages: msgs(1, 2) })
    await flushRestore()

    expect(geo.scrollTop).toBe(300)
    wrapper.unmount()
  })

  it('flushes the position on pagehide so a reload can restore it', async () => {
    const wrapper = mountList({ messages: msgs(1) })
    fakeGeometry(containerOf(wrapper), { scrollHeight: 2000, clientHeight: 500, scrollTop: 700 })

    window.dispatchEvent(new Event('pagehide'))

    expect(getChatScrollPosition('s1')?.scrollTop).toBe(700)
    // It must be in storage too, not only in the in-memory cache.
    _reloadChatScrollMemory()
    expect(getChatScrollPosition('s1')?.scrollTop).toBe(700)
    wrapper.unmount()
  })

  it('flushes the position on the native app-background hook', async () => {
    // On Android the Page Visibility API is unreliable; MainActivity calls the
    // native foreground hook before pausing the WebView.
    useAppForeground()
    const w = window as unknown as { __setAppForeground?: (fg: boolean) => void }
    w.__setAppForeground?.(true)

    const wrapper = mountList({ messages: msgs(1) })
    fakeGeometry(containerOf(wrapper), { scrollHeight: 2000, clientHeight: 500, scrollTop: 650 })

    w.__setAppForeground?.(false)

    expect(getChatScrollPosition('s1')?.scrollTop).toBe(650)
    _reloadChatScrollMemory()
    expect(getChatScrollPosition('s1')?.scrollTop).toBe(650)
    wrapper.unmount()
    w.__setAppForeground?.(true)
  })

  it('flushes the position once a user scroll settles', async () => {
    const wrapper = mountList({ messages: msgs(1, 2, 3) })
    const el = containerOf(wrapper)
    const geo = fakeGeometry(el, { scrollHeight: 2000, clientHeight: 500, scrollTop: 800 })
    // A real user gesture (mousedown sets the input flag handleScroll reads).
    await wrapper.get('.chat-messages').trigger('mousedown')
    el.dispatchEvent(new Event('scroll'))

    await new Promise((r) => setTimeout(r, SCROLL_STOP_MS + 80))

    expect(getChatScrollPosition('s1')?.scrollTop).toBe(800)
    document.dispatchEvent(new MouseEvent('mouseup'))
    wrapper.unmount()
  })

  it('restores when the list mounts with history already present', async () => {
    saveChatScrollPosition('s2', {
      scrollTop: 300, anchorKey: '', anchorOffset: 0, ratio: 0.2, tailId: '2',
    })
    _reloadChatScrollMemory()

    const wrapper = mountList({ currentSessionId: 's2', messages: msgs(1, 2) })
    const el = containerOf(wrapper)
    const geo = fakeGeometry(el, { scrollHeight: 2000, clientHeight: 500, scrollTop: 0 })
    await flushRestore()

    expect(geo.scrollTop).toBe(300)
    wrapper.unmount()
  })

  it('lands at the bottom and clears storage when the session is running after reload', async () => {
    saveChatScrollPosition('s2', {
      scrollTop: 300, anchorKey: '', anchorOffset: 0, ratio: 0.2, tailId: '2',
    })
    _reloadChatScrollMemory()

    const wrapper = mountList({ currentSessionId: 's2', messages: [], generating: true })
    const el = containerOf(wrapper)
    const geo = fakeGeometry(el, { scrollHeight: 2000, clientHeight: 500, scrollTop: 0 })
    await wrapper.setProps({ messages: msgs(1, 2) })
    await flushRestore()

    expect(geo.scrollTop).toBe(2000)
    expect(hasChatScrollPosition('s2')).toBe(false)
    _reloadChatScrollMemory()
    expect(hasChatScrollPosition('s2')).toBe(false)
    wrapper.unmount()
  })

  it('lands at the bottom and clears storage when new messages arrived during the reload', async () => {
    saveChatScrollPosition('s2', {
      scrollTop: 300, anchorKey: '', anchorOffset: 0, ratio: 0.2, tailId: '2',
    })
    _reloadChatScrollMemory()

    const wrapper = mountList({ currentSessionId: 's2', messages: [] })
    const el = containerOf(wrapper)
    const geo = fakeGeometry(el, { scrollHeight: 2000, clientHeight: 500, scrollTop: 0 })
    await wrapper.setProps({ messages: msgs(1, 2, 3) })
    await flushRestore()

    expect(geo.scrollTop).toBe(2000)
    expect(hasChatScrollPosition('s2')).toBe(false)
    wrapper.unmount()
  })

  it('stops saving on app pause after unmount', async () => {
    useAppForeground()
    const w = window as unknown as { __setAppForeground?: (fg: boolean) => void }
    w.__setAppForeground?.(true)

    const wrapper = mountList({ messages: msgs(1) })
    fakeGeometry(containerOf(wrapper), { scrollHeight: 2000, clientHeight: 500, scrollTop: 700 })
    wrapper.unmount()
    // Forget the unmount save so only a leaked pause listener could write now.
    clearChatScrollPosition('s1')

    w.__setAppForeground?.(false)
    expect(hasChatScrollPosition('s1')).toBe(false)
    w.__setAppForeground?.(true)
  })
})
