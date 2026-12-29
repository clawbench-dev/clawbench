import { describe, expect, it, vi, beforeEach, afterEach } from 'vitest'
import { mount, flushPromises } from '@vue/test-utils'
import { defineComponent, h, nextTick } from 'vue'
import SessionList from '@/components/session/SessionList.vue'
import SessionMoveDialog from '@/components/session/SessionMoveDialog.vue'
import { RunningSweepDirective } from '@/directives/runningSweep'
import { LongPressDirective } from '@/directives/longPress'
import { readWebFile } from '@/testUtils/readWebFile'
import { localConfig } from '@/composables/useSettingsConfig'
import { syncFeatureConfig } from '@/composables/useFeatureFlags'

// UI zoom factor driving toFixedCSS()/getZoomedViewport() in the component's
// clamp math. Defaults to 1 (no zoom); individual tests raise it to prove the
// menu is clamped in getBoundingClientRect() space rather than raw viewport px.
const scaleHolder = vi.hoisted(() => ({ value: 1 }))
// The rename dialog offers "auto-generate" only when the AI summary model is
// configured. serverConfig is a real ref so the component's read is reactive.
const settingsHolder = vi.hoisted(() => ({ serverConfig: null as any }))
vi.mock('@/composables/useSettingsConfig', async (importOriginal) => {
  const actual = await importOriginal<typeof import('@/composables/useSettingsConfig')>()
  const { ref } = await import('vue')
  settingsHolder.serverConfig = ref<Record<string, unknown>>({})
  return {
    ...actual,
    getUIScale: () => scaleHolder.value,
    toFixedCSS: (v: number) => v / scaleHolder.value,
    getZoomedViewport: () => ({ width: 1024, height: 768 }),
    useSettingsConfig: () => ({ serverConfig: settingsHolder.serverConfig }),
  }
})

// Delivery target: dropping a quote on a row must go through the SAME
// dispatcher the session picker uses. Mocked so the test can assert the target
// session id without a network round trip.
const delivery = vi.hoisted(() => ({ dispatchToTarget: vi.fn(async () => true), requestTarget: vi.fn() }))
// t() 调用的 key 与参数：本文件的 i18n mock 返回原始 key，轮次这类
// 「0-based 加不加 1」的口径只能靠参数来断言。
const i18nCalls = vi.hoisted(() => ({ list: [] as Array<{ key: string; params?: Record<string, unknown> }> }))
vi.mock('@/composables/useConversationTarget', async (importOriginal) => {
  const actual = await importOriginal<typeof import('@/composables/useConversationTarget')>()
  return { ...actual, dispatchToTarget: delivery.dispatchToTarget, requestTarget: delivery.requestTarget }
})

const { mockGetAgentBackend, mockGetAgentName, mockGetAgentModel, mockDialogHolder, mockReconcileRunningSessions, mockRemoveEventHandler, mockEventHolder, mockStore, mockCrossState, mockDraggable, mockToastShow, mockGenerateSessionTitle, mockRenameSessionById } = await vi.hoisted(async () => {
  // The real store exposes a reactive() state, so tests that mutate
  // state.projectRoot (or sessionListVersion) must trigger the component's
  // watchers. A plain object would silently not, making such a test vacuous.
  const { reactive } = await import('vue')
  // projectRoot/homeDir are required by useCrossProjectSessions' "exclude the
  // current project" filter — without them the filter compares against
  // undefined and the test can never exercise the exclusion.
  const mockStore = { state: reactive({ sessionListVersion: 0, sessionCount: 0, projectRoot: '/proj/current', homeDir: '/home/u' }) }
  const mockCrossState: {
    groups: any
    loading: any
    loaded: any
    total: any
    refresh: any
    scheduleRefresh: any
  } = {
    groups: null,
    loading: null,
    loaded: null,
    total: null,
    refresh: vi.fn(),
    scheduleRefresh: vi.fn(),
  }
  return {
    mockGetAgentBackend: vi.fn(() => ''),
    mockGetAgentName: vi.fn(() => 'Agent'),
    // Resolves a stored model ID to its display name. Default: no match, so the
    // chip falls back to the raw ID (existing fixtures use plain ids like
    // "gpt-4", which read fine). Tests that exercise the ACP variant-id case
    // override this.
    mockGetAgentModel: vi.fn(() => undefined),
    mockDialogHolder: { confirm: null as null | ((m: string, o?: any) => Promise<boolean>), prompt: null as null | ((m: string, o?: any) => Promise<string | null>), lastOptions: null as any },
    mockReconcileRunningSessions: vi.fn(),
    mockRemoveEventHandler: vi.fn(),
    mockEventHolder: { handler: null as null | ((event: string) => void) },
    mockStore,
    mockCrossState,
    // Captured by the VueDraggable stub so tests can emit events and read the
    // props the component bound (notably `handle`).
    mockDraggable: { emit: null as null | ((event: string, ...args: any[]) => void), props: null as null | Record<string, unknown> },
    mockToastShow: vi.fn(),
    mockGenerateSessionTitle: vi.fn(),
    // Stands in for the shared commit path (real one lives in
    // useSessionIdentity). Defaults to success; tests override per case.
    mockRenameSessionById: vi.fn(async () => true),
  }
})

vi.mock('vue-i18n', async (importOriginal) => {
  const actual = await importOriginal<typeof import('vue-i18n')>()
  return {
    ...actual,
    useI18n: () => ({
      t: (key: string, params?: Record<string, unknown>) => {
        i18nCalls.list.push({ key, params })
        return key
      },
      locale: { value: 'en' },
    }),
  }
})
vi.mock('@/composables/useLocale', () => ({
  useLocale: () => ({ currentLocale: { value: 'en' } }),
  gt: (key: string) => key,
}))
vi.mock('@/utils/appLog', () => ({
  appLog: { d: vi.fn(), i: vi.fn(), w: vi.fn(), e: vi.fn() },
}))
vi.mock('@/stores/app', () => ({
  store: mockStore,
}))
vi.mock('@/composables/useGlobalEvents', () => ({
  useGlobalEvents: () => ({
    onEvent: (handler: any) => { mockEventHolder.handler = handler; return mockRemoveEventHandler },
  }),
}))
vi.mock('@/composables/useAgents', () => ({
  useAgents: () => ({ getAgentBackend: mockGetAgentBackend, getAgentName: mockGetAgentName, getAgentAvatar: () => '', getAgentModel: mockGetAgentModel }),
  // GroupMemberStack (rendered for group rows) imports this directly; a
  // whitelist mock that omits it makes the import undefined and crashes render.
  getAgentAvatar: () => '',
}))
// VueDraggable needs a real DOM root it can measure; in jsdom its mounted hook
// throws "Root element not found" and takes the whole component down. The stub
// renders the slot (so rows still mount) and records the handlers so tests can
// drive a drag directly.
vi.mock('vue-draggable-plus', () => ({
  VueDraggable: defineComponent({
    name: 'VueDraggable',
    // Declared (not left to fallthrough) so the "prop is absent" assertions are
    // meaningful: an undeclared prop would land in attrs and read undefined even
    // when the component set it.
    props: ['modelValue', 'handle', 'tag', 'animation', 'delay', 'delayOnTouchOnly', 'filter', 'preventOnFilter', 'onMove', 'draggable', 'fallbackTolerance'],
    emits: ['update:modelValue', 'start', 'end'],
    setup(props, { slots, emit }) {
      mockDraggable.emit = emit
      mockDraggable.props = props as Record<string, unknown>
      return () => h('div', { class: 'vdp-stub' }, slots.default?.())
    },
  }),
}))
vi.mock('@/composables/useToast', () => ({
  useToast: () => ({ show: mockToastShow }),
}))
vi.mock('@/composables/useDialog', () => ({
  useDialog: () => ({
    confirm: (m: string, o?: any) => { mockDialogHolder.lastOptions = o; return mockDialogHolder.confirm!(m, o) },
    prompt: (m: string, o?: any) => { mockDialogHolder.lastOptions = o; return mockDialogHolder.prompt!(m, o) },
  }),
}))
vi.mock('@/composables/useSessionIdentity', () => ({
  useSessionIdentity: () => ({ runningSessionsVersion: { value: 0 } }),
  reconcileRunningSessions: mockReconcileRunningSessions,
  generateSessionTitle: mockGenerateSessionTitle,
  renameSessionById: mockRenameSessionById,
}))
vi.mock('@/composables/useCrossProjectSessions', async () => {
  // Real refs, not plain {value} boxes: Vue only auto-unwraps actual refs in
  // templates, and the component reads crossGroups.length / crossLoading there.
  const { ref } = await import('vue')
  mockCrossState.groups = ref([])
  mockCrossState.loading = ref(false)
  mockCrossState.loaded = ref(true)
  mockCrossState.total = ref(0)
  return { useCrossProjectSessions: () => mockCrossState }
})
vi.mock('@/utils/format', () => ({ formatRelativeTime: (d: string) => d || 'now' }))
vi.mock('@/components/common/AgentIcon.vue', () => ({
  // Props are DECLARED (not left to fallthrough) so a test asserting on them is
  // meaningful: an undeclared prop lands in attrs and reads undefined even when
  // the component did pass it. Same rationale as the VueDraggable stub below.
  default: {
    name: 'AgentIcon',
    props: ['backend', 'name', 'avatar', 'size'],
    template: '<span class="agent-icon-stub" />',
  },
}))
vi.mock('@/components/common/LoadingIndicator.vue', () => ({
  default: { name: 'LoadingIndicator', template: '<div class="loading-stub" />' },
}))
vi.mock('@/components/common/PanelSkeleton.vue', () => ({
  default: { name: 'PanelSkeleton', props: ['variant', 'rows', 'leading', 'meta', 'label'], template: '<div class="skeleton-stub" />' },
}))
vi.mock('@/components/common/ModalDialog.vue', () => ({
  default: { name: 'ModalDialog', template: '<div class="modal-stub" />' },
}))
// The tag dialog owns its own API calls; stub it so these tests exercise the
// list's wiring (open/seed) without hitting fetch for the candidate list.
vi.mock('@/components/session/SessionTagDialog.vue', () => ({
  default: {
    name: 'SessionTagDialog',
    props: ['open', 'sessionId', 'initialTags'],
    template: '<div class="tag-dialog-stub" />',
  },
}))
class MockIntersectionObserver {
  callback: any
  constructor(cb: any) { this.callback = cb }
  observe() {}
  disconnect() {}
  unobserve() {}
}
vi.stubGlobal('IntersectionObserver', MockIntersectionObserver)

const mockFetch = vi.fn()
vi.stubGlobal('fetch', mockFetch)

function sessionsFixture() {
  return {
    s1: { id: 's1', title: 'Session 1', createdAt: '2025-01-01', updatedAt: '2025-01-05', agentId: 'agent-1', backend: 'cli', model: 'gpt-4' },
    s2: { id: 's2', title: 'Session 2', createdAt: '2025-01-02', updatedAt: '2025-01-06', agentId: 'agent-2', backend: 'acp' },
  }
}

describe('SessionList', () => {
  beforeEach(() => {
    vi.clearAllMocks()
    mockFetch.mockReset()
    mockFetch.mockResolvedValue({ ok: true, json: () => Promise.resolve({ sessions: [], hasMore: false }) })
    mockDialogHolder.confirm = vi.fn().mockResolvedValue(true)
    mockDialogHolder.prompt = vi.fn().mockResolvedValue(null)
    mockDialogHolder.lastOptions = null
    mockRenameSessionById.mockResolvedValue(true)
    mockEventHolder.handler = null
    mockStore.state.sessionListVersion = 0
    mockStore.state.projectRoot = '/proj/current'
    mockCrossState.groups.value = []
    mockCrossState.loading.value = false
    mockCrossState.loaded.value = true
    mockCrossState.total.value = 0
    scaleHolder.value = 1
    settingsHolder.serverConfig.value = {}
  })

  afterEach(() => {
    vi.restoreAllMocks()
  })

  /**
   * 等工作流行防抖刷新落地：轮询直到条件成立，而不是死等 350ms（CI 慢时假红）。
   * 条件超时也返回，由调用方的断言报错。
   */
  async function waitForWorkflowRows(predicate: () => boolean, timeoutMs = 3000) {
    // vi.waitFor polls until the condition holds; flushPromises between polls
    // lets the debounced refresh's async work settle.
    try {
      await vi.waitFor(async () => {
        await flushPromises()
        expect(predicate()).toBe(true)
      }, { timeout: timeoutMs })
    } catch {
      // Timeout returns quietly — the caller's own assertion reports the real
      // failure (same contract as before).
      await flushPromises()
    }
  }

  async function mountList(props = {}) {
    const wrapper = mount(SessionList, {
      props: { currentSessionId: 's1', runningSessionIds: new Set(), ...props },
      // long-press is registered (it is global in the real app) even though the
      // list must not use it: without it here a re-added v-long-press would be
      // an unresolved directive, attach nothing, and the absence test would pass
      // vacuously.
      global: { directives: { 'running-sweep': RunningSweepDirective, 'long-press': LongPressDirective } },
    })
    await flushPromises()
    return wrapper
  }

  /**
   * Open the session menu the way the ⋮ button does — the only entry point (no
   * right-click, no long-press; see the absence tests). Tests click the real
   * element rather than reaching into an internal helper.
   */
  async function openRowMenu(wrapper: any, sessionId: string) {
    const btn = wrapper.find(`[data-session-id="${sessionId}"] .session-more-btn`)
    expect(btn.exists(), `row ${sessionId} should have a ⋮ button`).toBe(true)
    await btn.trigger('click')
    await nextTick()
  }

  // ── Quote drop target ──
  //
  // A quote dragged from a commit / task / issue / meeting can be dropped on a
  // row to park the card in THAT session's draft — the pointer equivalent of
  // the session picker, which a drag cannot open.
  describe('quote drop on a row', () => {
    const QUOTE_MIME = 'application/x-clawbench-quote'
    const ATTACH_MIME = 'application/x-clawbench-attach'

    /** Mount with one real row (the list renders nothing without a session). */
    async function mountWithRow() {
      mockFetch.mockResolvedValue({ ok: true, json: () => Promise.resolve({ sessions: [sessionsFixture().s1], hasMore: false }) })
      const wrapper = await mountList()
      await wrapper.vm.loadSessions()
      await flushPromises()
      return wrapper
    }

    function quoteDragEvent(payload: Record<string, unknown>) {
      return {
        types: [QUOTE_MIME],
        getData: (type: string) => (type === QUOTE_MIME ? JSON.stringify(payload) : ''),
        dropEffect: '',
      }
    }

    beforeEach(() => {
      delivery.dispatchToTarget.mockClear()
      delivery.requestTarget.mockClear()
    })

    it('highlights the row under the pointer, and only while it is there', async () => {
      const wrapper = await mountWithRow()
      const row = wrapper.find('.session-row')

      await row.trigger('dragover', { dataTransfer: quoteDragEvent({ filePath: 'abc1234 fix' }) })
      expect(row.classes()).toContain('is-quote-drop')

      await row.trigger('dragleave')
      expect(row.classes()).not.toContain('is-quote-drop')
    })

    it('ignores a drag that is not a quote (reordering must not be hijacked)', async () => {
      const wrapper = await mountWithRow()
      const row = wrapper.find('.session-row')

      await row.trigger('dragover', { dataTransfer: { types: ['Files'], getData: () => '', dropEffect: '' } })
      expect(row.classes()).not.toContain('is-quote-drop')
    })

    it('delivers the dropped quote to the row’s own session', async () => {
      const wrapper = await mountWithRow()
      const row = wrapper.find('.session-row')

      await row.trigger('drop', { dataTransfer: quoteDragEvent({ filePath: 'abc1234 fix', language: 'diff', commitSha: 'abc1234' }) })
      await flushPromises()

      expect(delivery.dispatchToTarget).toHaveBeenCalledTimes(1)
      const [target, request] = delivery.dispatchToTarget.mock.calls[0]
      expect(target).toEqual({ kind: 'session', id: 's1' })
      expect(request.mode).toBe('add')
      expect(request.quotes).toHaveLength(1)
      expect(request.quotes[0]).toMatchObject({ filePath: 'abc1234 fix', commitSha: 'abc1234', note: '' })
    })

    // A row is also a target for the file manager's internal attach drag. This
    // is the ONLY place that accepts it: the chat column's handlers cover just
    // the chat column, so if the row declines the drop the browser cancels the
    // whole gesture and the file goes nowhere.
    function attachDragEvent(payload: Record<string, unknown>) {
      return {
        types: [ATTACH_MIME],
        getData: (type: string) => (type === ATTACH_MIME ? JSON.stringify(payload) : ''),
        dropEffect: '',
      }
    }

    it('accepts an internal file drag so the browser allows the drop', async () => {
      const wrapper = await mountWithRow()
      const row = wrapper.find('.session-row')
      const e = attachDragEvent({ path: '/repo/a.ts', name: 'a.ts', isDir: false })

      await row.trigger('dragover', { dataTransfer: e })
      expect(row.classes()).toContain('is-quote-drop')
    })

    it('attaches a dropped file to the row’s own session', async () => {
      const wrapper = await mountWithRow()
      const row = wrapper.find('.session-row')

      await row.trigger('drop', { dataTransfer: attachDragEvent({ path: '/repo/a.ts', name: 'a.ts', isDir: false }) })
      await flushPromises()

      expect(delivery.dispatchToTarget).toHaveBeenCalledTimes(1)
      const [target, request] = delivery.dispatchToTarget.mock.calls[0]
      expect(target).toEqual({ kind: 'session', id: 's1' })
      expect(request.mode).toBe('add')
      expect(request.attachments).toEqual([{ path: '/repo/a.ts', isDir: false }])
      expect(request.quotes).toHaveLength(0)
    })

    // An item dragged out of a hosted app (a todo, a task) is ONE attachment
    // that carries its own text and pictures. The row must hand it over whole:
    // reading it as an attach payload would contribute an empty path, and
    // splitting it would lose the "these pictures belong to this todo" link.
    const ITEM_MIME = 'application/x-clawbench-item'
    const png = '.clawbench/uploads/' + 'a'.repeat(64) + '.png'

    function itemDragEvent(payload: Record<string, unknown>) {
      return {
        types: [ITEM_MIME],
        getData: (type: string) => (type === ITEM_MIME ? JSON.stringify(payload) : ''),
        dropEffect: '',
      }
    }

    it('accepts an app item drag', async () => {
      const wrapper = await mountWithRow()
      const row = wrapper.find('.session-row')

      await row.trigger('dragover', { dataTransfer: itemDragEvent({ title: '把导出功能补上' }) })
      expect(row.classes()).toContain('is-quote-drop')
    })

    it('stages a dropped app item as one attachment with its picture', async () => {
      const wrapper = await mountWithRow()
      const row = wrapper.find('.session-row')

      await row.trigger('drop', {
        dataTransfer: itemDragEvent({ title: '把导出功能补上', subtitle: '待办 · 未完成', text: '待办 #12', images: [png] }),
      })
      await flushPromises()

      expect(delivery.dispatchToTarget).toHaveBeenCalledTimes(1)
      const [target, request] = delivery.dispatchToTarget.mock.calls[0]
      expect(target).toEqual({ kind: 'session', id: 's1' })
      expect(request.attachments).toEqual([
        { path: '', kind: 'item', title: '把导出功能补上', subtitle: '待办 · 未完成', text: '待办 #12', images: [png] },
      ])
    })

    it('attaches a whole multi-selection, not just the item under the cursor', async () => {
      const wrapper = await mountWithRow()
      const row = wrapper.find('.session-row')

      await row.trigger('drop', {
        dataTransfer: attachDragEvent({
          path: '/repo/a.ts', name: 'a.ts', isDir: false,
          entries: [{ path: '/repo/a.ts', isDir: false }, { path: '/repo/b.ts', isDir: false }],
        }),
      })
      await flushPromises()

      const [, request] = delivery.dispatchToTarget.mock.calls[0]
      expect(request.attachments).toEqual([
        { path: '/repo/a.ts', isDir: false },
        { path: '/repo/b.ts', isDir: false },
      ])
    })
  })

  // ── 指针拖拽（应用页拖出来的条目） ──
  //
  // 沙箱 iframe 里的 HTML5 拖拽投递不到父页面，所以拖拽由指针事件驱动、坐标经
  // postMessage 报上来，界面自己判定落点。这里验"落在某一行上"的那一半。
  describe('pointer drag from a hosted app', () => {
    const EVENT = 'clawbench-item-pointer-drag'
    const item = {
      path: '', kind: 'item', title: '把导出功能补上',
      subtitle: '待办 · 未完成', text: '待办 #12', images: [],
    }

    async function mountWithRow() {
      mockFetch.mockResolvedValue({ ok: true, json: () => Promise.resolve({ sessions: [sessionsFixture().s1], hasMore: false }) })
      const wrapper = await mountList()
      await wrapper.vm.loadSessions()
      await flushPromises()
      return wrapper
    }

    /** 让 elementFromPoint 落在第 N 行上（jsdom 没有布局，也没有这个方法）。 */
    function stubElementFromPoint(row: Element | null) {
      const original = document.elementFromPoint
      document.elementFromPoint = () => row as Element
      return () => { document.elementFromPoint = original }
    }

    beforeEach(() => {
      delivery.dispatchToTarget.mockClear()
      delivery.requestTarget.mockClear()
    })

    it('指针移到某一行上方时高亮那一行', async () => {
      const wrapper = await mountWithRow()
      const row = wrapper.find('.session-row')
      const restore = stubElementFromPoint(row.element)
      try {
        window.dispatchEvent(new CustomEvent(EVENT, { detail: { phase: 'move', x: 10, y: 20 } }))
        await flushPromises()
        expect(row.classes()).toContain('is-quote-drop')
      } finally {
        restore()
      }
    })

    it('在行上松手就把条目挂到那个会话的草稿里', async () => {
      const wrapper = await mountWithRow()
      const row = wrapper.find('.session-row')
      const restore = stubElementFromPoint(row.element)
      try {
        window.dispatchEvent(new CustomEvent(EVENT, { detail: { phase: 'end', x: 10, y: 20, item } }))
        await flushPromises()

        // 本文件的其它用例没有卸载组件，它们的监听器也会收到这条事件；这里对每
        // 一次投递都做同样的断言，而不是数次数——重点是没有一次投错目标或把条目
        // 拆成两条。
        const calls = delivery.dispatchToTarget.mock.calls
        expect(calls.length).toBeGreaterThan(0)
        for (const [target, request] of calls) {
          expect(target).toEqual({ kind: 'session', id: 's1' })
          // 一条条目就是一条附件，整体交过去（不能拆成图片 + 文字两条）。
          expect(request.attachments).toEqual([item])
        }
      } finally {
        restore()
      }
    })

    it('松手的位置不在任何行上时什么都不做', async () => {
      await mountWithRow()
      const restore = stubElementFromPoint(document.body)
      try {
        window.dispatchEvent(new CustomEvent(EVENT, { detail: { phase: 'end', x: 10, y: 20, item } }))
        await flushPromises()
        expect(delivery.dispatchToTarget).not.toHaveBeenCalled()
      } finally {
        restore()
      }
    })
  })

  // ── Share state on the context menu ──
  //
  // The state indicator lives on the "Share conversation" menu item rather
  // than a row badge: the badge was decorative (no click target) and showed
  // state in a different place from the action. Mirrors the file header, whose
  // "Share link" item highlights and gains a trailing check when a link exists.
  //
  // The i18n mock in this file returns the RAW KEY, so assertions match on
  // sessionShare.button rather than English text.
  it('seeds the share set on mount so the menu state is right without opening the drawer', async () => {
    const { useSessionShare } = await import('@/composables/useSessionShare')
    const { resetSessionShareState, isSessionShared } = useSessionShare()
    resetSessionShareState()

    mockFetch.mockImplementation((url: string) => {
      if (String(url).includes('/api/share/session/list')) {
        return Promise.resolve({ ok: true, json: () => Promise.resolve({ shares: [{ sessionId: 's1', token: 't1' }] }) })
      }
      return Promise.resolve({ ok: true, json: () => Promise.resolve({ sessions: [sessionsFixture().s1], hasMore: false }) })
    })

    await mountList()
    await flushPromises()

    expect(isSessionShared('s1')).toBe(true)
    resetSessionShareState()
  })

  it('renders no share badge on the rows (state moved to the context menu)', async () => {
    const { useSessionShare } = await import('@/composables/useSessionShare')
    const { resetSessionShareState, markShared } = useSessionShare()
    resetSessionShareState()

    const s1 = sessionsFixture().s1
    mockFetch.mockResolvedValue({ ok: true, json: () => Promise.resolve({ sessions: [s1], hasMore: false }) })

    const wrapper = await mountList()
    await wrapper.vm.loadSessions()
    await flushPromises()

    markShared(s1.id)
    await nextTick()

    expect(wrapper.findAll('.session-item-shared')).toHaveLength(0)

    resetSessionShareState()
  })

  it('highlights the share menu item and adds a check when the session is shared', async () => {
    const { useSessionShare } = await import('@/composables/useSessionShare')
    const { resetSessionShareState, markShared } = useSessionShare()
    resetSessionShareState()

    const s1 = sessionsFixture().s1
    mockFetch.mockResolvedValue({ ok: true, json: () => Promise.resolve({ sessions: [s1], hasMore: false }) })

    const wrapper = await mountList()
    await wrapper.vm.loadSessions()
    await flushPromises()

    // The menu is Teleported to body, so query there. openRowMenu clicks the
    // real ⋮ button, the only menu entry point.
    await openRowMenu(wrapper, s1.id)

    const findShareItem = () => {
      const menus = document.body.querySelectorAll('.context-menu.visible')
      const menu = menus[menus.length - 1]
      return Array.from(menu.querySelectorAll('.context-menu-item')).find(i => (i.textContent || '').includes('sessionShare.')) as HTMLElement | undefined
    }

    // Unshared: plain label, no active state, no check.
    const before = findShareItem()
    expect(before).toBeTruthy()
    expect(before!.classList.contains('active')).toBe(false)
    expect(before!.textContent).toContain('sessionShare.button')
    expect(before!.querySelector('.wrap-check')).toBeNull()

    // Shared: highlighted, with the trailing check. The label itself must NOT
    // change — the check carries the state (same language as the file menu's
    // word wrap / line numbers items). The item is keyed off
    // contextMenu.sessionId, so it reacts without being reopened.
    markShared(s1.id)
    await nextTick()

    const after = findShareItem()
    expect(after!.classList.contains('active')).toBe(true)
    expect(after!.textContent).toContain('sessionShare.button')
    expect(after!.querySelector('.wrap-check')).not.toBeNull()

    resetSessionShareState()
    wrapper.unmount()
  })

  it('drops the share menu item when 分享 is off', async () => {
    syncFeatureConfig({ share: { enabled: false } })
    const s1 = sessionsFixture().s1
    mockFetch.mockResolvedValue({ ok: true, json: () => Promise.resolve({ sessions: [s1], hasMore: false }) })

    const wrapper = await mountList()
    await wrapper.vm.loadSessions()
    await flushPromises()
    await openRowMenu(wrapper, s1.id)

    const menus = document.body.querySelectorAll('.context-menu.visible')
    const menu = menus[menus.length - 1]
    const shareItem = Array.from(menu.querySelectorAll('.context-menu-item'))
      .find(i => (i.textContent || '').includes('sessionShare.'))
    expect(shareItem).toBeUndefined()
    // The menu still carries the other actions (pin / rename / tags / move /
    // archive / remove). The move entry rides on the row's sessionType — this
    // fixture omits it, so the row counts as a single conversation (issue #685).
    expect(menu.querySelectorAll('.context-menu-item').length).toBe(6)

    syncFeatureConfig({})
    wrapper.unmount()
  })

  it('drops the share menu item when CONVERSATION links are disallowed', async () => {
    syncFeatureConfig({ share: { enabled: true, allow_sessions: false } })
    const s1 = sessionsFixture().s1
    mockFetch.mockResolvedValue({ ok: true, json: () => Promise.resolve({ sessions: [s1], hasMore: false }) })

    const wrapper = await mountList()
    await wrapper.vm.loadSessions()
    await flushPromises()
    await openRowMenu(wrapper, s1.id)

    const menus = document.body.querySelectorAll('.context-menu.visible')
    const menu = menus[menus.length - 1]
    expect(Array.from(menu.querySelectorAll('.context-menu-item'))
      .find(i => (i.textContent || '').includes('sessionShare.'))).toBeUndefined()

    syncFeatureConfig({})
    wrapper.unmount()
  })

  it('clears the seeded share state when 分享 is turned off', async () => {
    const { useSessionShare } = await import('@/composables/useSessionShare')
    const { resetSessionShareState, isSessionShared } = useSessionShare()
    resetSessionShareState()

    mockFetch.mockImplementation((url: string) => {
      if (String(url).includes('/api/share/session/list')) {
        return Promise.resolve({ ok: true, json: () => Promise.resolve({ shares: [{ sessionId: 's1', token: 't1' }] }) })
      }
      return Promise.resolve({ ok: true, json: () => Promise.resolve({ sessions: [sessionsFixture().s1], hasMore: false }) })
    })

    const wrapper = await mountList()
    await flushPromises()
    expect(isSessionShared('s1')).toBe(true)

    // The server revokes every link when the switch goes off, so a surviving
    // check on the row would advertise a link that now 404s.
    syncFeatureConfig({ share: { enabled: false } })
    await nextTick()

    expect(isSessionShared('s1')).toBe(false)
    resetSessionShareState()
    syncFeatureConfig({})
    wrapper.unmount()
  })

  it('renders sessions from API', async () => {
    mockFetch.mockResolvedValue({ ok: true, json: () => Promise.resolve({ sessions: [sessionsFixture().s1], hasMore: false }) })
    const wrapper = await mountList()
    await wrapper.vm.loadSessions()
    await flushPromises()
    expect(wrapper.vm.sessions.length).toBe(1)
  })

  it('emits select with sessionId and backend', async () => {
    mockFetch.mockResolvedValue({ ok: true, json: () => Promise.resolve({ sessions: [sessionsFixture().s1], hasMore: false }) })
    const wrapper = await mountList()
    await wrapper.vm.loadSessions()
    await flushPromises()
    await wrapper.vm.selectSession('s1', 'cli')
    expect(wrapper.emitted('select')![0]).toEqual(['s1', 'cli'])
  })

  it('marks running sessions from prop', async () => {
    mockFetch.mockResolvedValue({ ok: true, json: () => Promise.resolve({ sessions: [sessionsFixture().s1], hasMore: false }) })
    const wrapper = await mountList({ runningSessionIds: new Set(['s1']) })
    await wrapper.vm.loadSessions()
    await flushPromises()
    expect(wrapper.vm.visibleRows[0].running).toBe(true)
  })

  describe('workflow rows', () => {
    const workflowSession = {
      id: 'w1',
      title: 'Flow run',
      createdAt: '2025-01-01',
      updatedAt: '2025-01-05',
      agentId: 'agent-host',
      backend: 'cli',
      sessionType: 'workflow',
      model: 'gpt-4',
    }

    it('puts the workflow stack in the meta row where the agent chip sits, styled like a group row', async () => {
      mockFetch.mockResolvedValue({
        ok: true,
        json: () => Promise.resolve({ sessions: [workflowSession, sessionsFixture().s1], hasMore: false }),
      })
      const wrapper = await mountList()
      await wrapper.vm.loadSessions()
      await flushPromises()

      const wfRow = wrapper.find('[data-session-id="w1"]')
      // Same slot and same chip as a group row: the meta line, after the time.
      const meta = wfRow.find('.session-item-meta')
      expect(meta.find('.session-item-group').exists()).toBe(true)
      expect(meta.element.firstElementChild.className).toContain('session-item-time')
      // No "工作流" text tag any more — the stack alone identifies the row.
      expect(wfRow.find('.session-item-workflow').exists()).toBe(false)
      expect(wfRow.text()).not.toContain('session.workflowTag')
      // Neither the title line nor the meta line carries an agent chip.
      expect(wfRow.find('.session-item-header .session-item-group').exists()).toBe(false)
      expect(wfRow.find('.session-item-agent').exists()).toBe(false)
      // The model chip is suppressed for workflow rows too.
      expect(wfRow.find('.session-item-model').exists()).toBe(false)
      // No node-progress track any more — the row aligns with a plain session row.
      expect(wfRow.find('.session-wf-track').exists()).toBe(false)

      // Plain row keeps its agent chip in the meta row.
      const plainRow = wrapper.find('[data-session-id="s1"]')
      expect(plainRow.find('.session-item-meta .session-item-agent').exists()).toBe(true)
      wrapper.unmount()
    })

    it('replaces the workflow glyph with the stacked-agent preview of the flow graph', async () => {
      mockFetch.mockImplementation((url: string) => {
        if (url.includes('/api/workflow-runs')) {
          return Promise.resolve({
            ok: true,
            json: () => Promise.resolve({ runs: [{ id: 'r1', workflowId: 'wf1', sessionId: 'w1', status: 'running', totalNodes: 2, doneNodes: 0, round: 0 }] }),
          })
        }
        if (url.includes('/api/workflows')) {
          return Promise.resolve({
            ok: true,
            json: () => Promise.resolve({ workflows: [{ id: 'wf1', name: 'Flow', agents: ['agent-1', 'agent-2'] }] }),
          })
        }
        return Promise.resolve({ ok: true, json: () => Promise.resolve({ sessions: [workflowSession], hasMore: false }) })
      })
      const wrapper = await mountList()
      await wrapper.vm.loadSessions()
      await flushPromises()
      // The list watcher debounces the run/workflow refresh by 300ms.
      await waitForWorkflowRows(() => wrapper.findAll('[data-session-id="w1"] .session-item-group .avatar-disc').length === 2)

      const chip = wrapper.find('[data-session-id="w1"] .session-item-group')
      expect(chip.find('.group-member-stack').exists()).toBe(true)
      expect(chip.find('.avatar-stack').exists()).toBe(true)
      // One disc per distinct agent in the graph (2).
      expect(chip.findAll('.avatar-disc').length).toBe(2)
      wrapper.unmount()
    })

    it('gives a workflow run row the row menu, minus 分享 — it is a normal conversation row', async () => {
      mockFetch.mockResolvedValue({
        ok: true,
        json: () => Promise.resolve({ sessions: [workflowSession, sessionsFixture().s1], hasMore: false }),
      })
      const wrapper = await mountList()
      await wrapper.vm.loadSessions()
      await flushPromises()

      // 运行会话行跟普通会话一样有 ⋮ 菜单（置顶 / 重命名 / 标签 / 移动项目 /
      // 归档 / 删除），只有「分享」对它不给。
      const wfBtn = wrapper.find('[data-session-id="w1"] .session-more-btn')
      expect(wfBtn.exists()).toBe(true)
      await wfBtn.trigger('click')
      await nextTick()
      const menu = document.body.querySelector('.context-menu.visible')
      expect(menu).toBeTruthy()
      const labels = Array.from(menu!.querySelectorAll('.context-menu-item')).map((el) => (el.textContent || '').trim())
      expect(labels).toContain('common.pin')
      expect(labels).toContain('common.rename')
      expect(labels).toContain('common.setTags')
      expect(labels).toContain('sessionMove.title')
      expect(labels).toContain('common.archive')
      expect(labels).toContain('chat.actions.destroySession')
      expect(labels).not.toContain('sessionShare.button')
      // Plain row keeps it.
      expect(wrapper.find('[data-session-id="s1"] .session-more-btn').exists()).toBe(true)
      wrapper.unmount()
    })

    it('lists only the nodes that are running or waiting, as child rows under the run row', async () => {
      mockFetch.mockImplementation((url: string) => {
        if (url.includes('/api/workflow-runs/r1')) {
          return Promise.resolve({
            ok: true,
            json: () => Promise.resolve({
              id: 'r1', workflowId: 'wf1', sessionId: 'w1', status: 'running', totalNodes: 5, doneNodes: 1, round: 0,
              nodes: [
                { id: 'e0', nodeId: 'n0', nodeName: '已完成步骤', status: 'succeeded', agentId: 'agent-1' },
                { id: 'e1', nodeId: 'n1', nodeName: '评审', status: 'running', agentId: 'agent-1' },
                { id: 'e2', nodeId: 'n2', nodeName: '起草', status: 'waiting_input', agentId: 'agent-2' },
                { id: 'e3', nodeId: 'n3', nodeName: '没开始', status: 'pending', agentId: 'agent-1' },
              ],
            }),
          })
        }
        if (url.includes('/api/workflow-runs')) {
          return Promise.resolve({
            ok: true,
            json: () => Promise.resolve({ runs: [{ id: 'r1', workflowId: 'wf1', sessionId: 'w1', status: 'running', totalNodes: 5, doneNodes: 1, round: 0 }] }),
          })
        }
        if (url.includes('/api/workflows')) {
          return Promise.resolve({ ok: true, json: () => Promise.resolve({ workflows: [{ id: 'wf1', name: 'Flow', agents: [] }] }) })
        }
        return Promise.resolve({ ok: true, json: () => Promise.resolve({ sessions: [workflowSession], hasMore: false }) })
      })
      const wrapper = await mountList()
      await wrapper.vm.loadSessions()
      await waitForWorkflowRows(() => wrapper.findAll('[data-session-id="w1"] .session-wf-child').length > 0)

      const rows = wrapper.findAll('[data-session-id="w1"] .session-wf-child')
      expect(rows.map((r) => r.find('.session-wf-child-name').text())).toEqual(['评审', '起草'])
      // 已结束和未开始的节点不挂出来。
      expect(wrapper.find('[data-session-id="w1"] .session-wf-nodes').text()).not.toContain('已完成步骤')
      expect(wrapper.find('[data-session-id="w1"] .session-wf-nodes').text()).not.toContain('没开始')
      // 状态文字：运行中 / 等你回答。
      expect(rows[0].classes()).toContain('is-running')
      expect(rows[1].classes()).toContain('is-waiting')
      // 下面已经有子行状态了：上面那行整体状态不重复写（这一轮还没开始过、
      // 没有轮次，整条状态信息都不渲染）。
      expect(wrapper.find('[data-session-id="w1"] .session-wf-dot').exists()).toBe(false)
      expect(wrapper.find('[data-session-id="w1"] .session-item-workflow-meta').exists()).toBe(false)
      wrapper.unmount()
    })

    it('keeps the overall run status on the row when there are no child rows', async () => {
      // 跑完 / 失败 / 暂停 / 待开始没有子行：整体状态是唯一说明这条运行怎么了的信息。
      mockFetch.mockImplementation((url: string) => {
        if (url.includes('/api/workflow-runs')) {
          return Promise.resolve({
            ok: true,
            json: () => Promise.resolve({ runs: [{ id: 'r1', workflowId: 'wf1', sessionId: 'w1', status: 'succeeded', totalNodes: 2, doneNodes: 2, round: 0 }] }),
          })
        }
        if (url.includes('/api/workflows')) {
          return Promise.resolve({ ok: true, json: () => Promise.resolve({ workflows: [{ id: 'wf1', name: 'Flow', agents: [] }] }) })
        }
        return Promise.resolve({ ok: true, json: () => Promise.resolve({ sessions: [workflowSession], hasMore: false }) })
      })
      const wrapper = await mountList()
      await wrapper.vm.loadSessions()
      await flushPromises()
      await waitForWorkflowRows(() => wrapper.find('[data-session-id="w1"] .session-item-workflow-meta .session-wf-dot').exists())

      const meta = wrapper.find('[data-session-id="w1"] .session-item-workflow-meta')
      expect(meta.find('.session-wf-dot').exists()).toBe(true)
      expect(meta.text()).toContain('workflow.status.succeeded')
      expect(meta.text()).not.toContain('·')
      wrapper.unmount()
    })

    it('keeps only the round on the row while child rows are shown (no duplicated running label)', async () => {
      mockFetch.mockImplementation((url: string) => {
        if (url.includes('/api/workflow-runs/r1')) {
          return Promise.resolve({
            ok: true,
            json: () => Promise.resolve({
              id: 'r1', workflowId: 'wf1', sessionId: 'w1', status: 'running', totalNodes: 2, doneNodes: 0, round: 1,
              nodes: [{ id: 'e1', nodeId: 'n1', nodeName: '评审', status: 'running', agentId: 'agent-1' }],
            }),
          })
        }
        if (url.includes('/api/workflow-runs')) {
          return Promise.resolve({
            ok: true,
            json: () => Promise.resolve({ runs: [{ id: 'r1', workflowId: 'wf1', sessionId: 'w1', status: 'running', totalNodes: 2, doneNodes: 0, round: 1 }] }),
          })
        }
        if (url.includes('/api/workflows')) {
          return Promise.resolve({ ok: true, json: () => Promise.resolve({ workflows: [{ id: 'wf1', name: 'Flow', agents: [] }] }) })
        }
        return Promise.resolve({ ok: true, json: () => Promise.resolve({ sessions: [workflowSession], hasMore: false }) })
      })
      const wrapper = await mountList()
      await wrapper.vm.loadSessions()
      await waitForWorkflowRows(() => wrapper.findAll('[data-session-id="w1"] .session-wf-child').length === 1)

      const meta = wrapper.find('[data-session-id="w1"] .session-item-workflow-meta')
      expect(meta.exists()).toBe(true)
      expect(meta.find('.session-wf-dot').exists()).toBe(false)
      expect(meta.text()).toContain('workflow.run.round')
      expect(meta.text()).not.toContain('workflow.status.running')
      expect(meta.text()).not.toContain('·')
      wrapper.unmount()
    })

    it('opens the node session when a child row is clicked', async () => {
      mockFetch.mockImplementation((url: string) => {
        if (url.includes('/api/workflow-runs/r1')) {
          return Promise.resolve({
            ok: true,
            json: () => Promise.resolve({
              id: 'r1', workflowId: 'wf1', sessionId: 'w1', status: 'running', totalNodes: 2, doneNodes: 0, round: 0,
              nodes: [{ id: 'e1', nodeId: 'n1', nodeName: '评审', status: 'running', agentId: 'agent-1', sessionId: 'ns1' }],
            }),
          })
        }
        if (url.includes('/api/workflow-runs')) {
          return Promise.resolve({
            ok: true,
            json: () => Promise.resolve({ runs: [{ id: 'r1', workflowId: 'wf1', sessionId: 'w1', status: 'running', totalNodes: 2, doneNodes: 0, round: 0 }] }),
          })
        }
        if (url.includes('/api/workflows')) {
          return Promise.resolve({ ok: true, json: () => Promise.resolve({ workflows: [{ id: 'wf1', name: 'Flow', agents: [] }] }) })
        }
        return Promise.resolve({ ok: true, json: () => Promise.resolve({ sessions: [workflowSession], hasMore: false }) })
      })
      const { openWorkflowNodeRequest } = await import('@/components/workflow/nodeRequest')
      openWorkflowNodeRequest.value = null
      const wrapper = await mountList()
      await wrapper.vm.loadSessions()
      await waitForWorkflowRows(() => wrapper.find('[data-session-id="w1"] .session-wf-child').exists())

      await wrapper.find('[data-session-id="w1"] .session-wf-child').trigger('click')
      // 先选中那条运行会话，再把「打开哪个节点」交给聊天面板。
      expect(wrapper.emitted('select')![0]).toEqual(['w1', 'cli'])
      expect(openWorkflowNodeRequest.value).toEqual({ sessionId: 'w1', nodeId: 'n1', name: '评审', execId: 'e1' })
      openWorkflowNodeRequest.value = null
      wrapper.unmount()
    })

    it('keeps the child rows across a poll when the run summary carries no node records', async () => {
      // 轮询的摘要不带 nodes，详情拉取失败 / 慢一拍时子行不能整段消失再长回来
      // ——那正是「每 3 秒闪一下」的成因。
      let detailFails = false
      mockFetch.mockImplementation((url: string) => {
        if (url.includes('/api/workflow-runs/r1')) {
          if (detailFails) return Promise.reject(new Error('boom'))
          return Promise.resolve({
            ok: true,
            json: () => Promise.resolve({
              id: 'r1', workflowId: 'wf1', sessionId: 'w1', status: 'running', totalNodes: 2, doneNodes: 0, round: 0,
              nodes: [{ id: 'e1', nodeId: 'n1', nodeName: '评审', status: 'running', agentId: 'agent-1' }],
            }),
          })
        }
        if (url.includes('/api/workflow-runs')) {
          return Promise.resolve({
            ok: true,
            json: () => Promise.resolve({ runs: [{ id: 'r1', workflowId: 'wf1', sessionId: 'w1', status: 'running', totalNodes: 2, doneNodes: 0, round: 0 }] }),
          })
        }
        if (url.includes('/api/workflows')) {
          return Promise.resolve({ ok: true, json: () => Promise.resolve({ workflows: [{ id: 'wf1', name: 'Flow', agents: [] }] }) })
        }
        return Promise.resolve({ ok: true, json: () => Promise.resolve({ sessions: [workflowSession], hasMore: false }) })
      })
      const wrapper = await mountList()
      await wrapper.vm.loadSessions()
      await waitForWorkflowRows(() => wrapper.findAll('[data-session-id="w1"] .session-wf-child').length === 1)
      expect(wrapper.findAll('[data-session-id="w1"] .session-wf-child').length).toBe(1)

      detailFails = true
      const callsBefore = mockFetch.mock.calls.length
      mockStore.state.sessionListVersion++
      // 等这次刷新真的跑过（列表接口被再次请求）再看子行还在不在。
      await waitForWorkflowRows(() => mockFetch.mock.calls.length > callsBefore + 1)
      expect(wrapper.findAll('[data-session-id="w1"] .session-wf-child').length).toBe(1)
      wrapper.unmount()
    })

    it('drops the child rows once the run is finished', async () => {
      // 终态运行的摘要不带 nodes：不能沿用上一轮「运行中」的节点记录，否则子行
      // 永远挂在那儿（状态从 running 变 succeeded 后仍然显示「运行中」+ 扫光）。
      let status = 'running'
      mockFetch.mockImplementation((url: string) => {
        if (url.includes('/api/workflow-runs/r1')) {
          return Promise.resolve({
            ok: true,
            json: () => Promise.resolve({
              id: 'r1', workflowId: 'wf1', sessionId: 'w1', status, totalNodes: 2, doneNodes: 1, round: 0,
              nodes: [{ id: 'e1', nodeId: 'n1', nodeName: '评审', status: status === 'running' ? 'running' : 'succeeded', agentId: 'agent-1' }],
            }),
          })
        }
        if (url.includes('/api/workflow-runs')) {
          return Promise.resolve({
            ok: true,
            json: () => Promise.resolve({ runs: [{ id: 'r1', workflowId: 'wf1', sessionId: 'w1', status, totalNodes: 2, doneNodes: 1, round: 0 }] }),
          })
        }
        if (url.includes('/api/workflows')) {
          return Promise.resolve({ ok: true, json: () => Promise.resolve({ workflows: [{ id: 'wf1', name: 'Flow', agents: [] }] }) })
        }
        return Promise.resolve({ ok: true, json: () => Promise.resolve({ sessions: [workflowSession], hasMore: false }) })
      })
      const wrapper = await mountList()
      await wrapper.vm.loadSessions()
      await waitForWorkflowRows(() => wrapper.findAll('[data-session-id="w1"] .session-wf-child').length === 1)
      expect(wrapper.findAll('[data-session-id="w1"] .session-wf-child').length).toBe(1)

      status = 'succeeded'
      mockStore.state.sessionListVersion++
      await waitForWorkflowRows(() => wrapper.findAll('[data-session-id="w1"] .session-wf-child').length === 0)
      expect(wrapper.findAll('[data-session-id="w1"] .session-wf-child').length).toBe(0)
      wrapper.unmount()
    })

    it('shows the run round 1-based, matching the status bar and structure view', async () => {
      // 服务端 round 是 0-based（0 = 第一遍）；列表、状态条、结构视图都按
      // 「第 N 轮」显示，必须同一口径，否则同一次运行两处差 1。
      mockFetch.mockImplementation((url: string) => {
        if (url.includes('/api/workflow-runs')) {
          return Promise.resolve({
            ok: true,
            json: () => Promise.resolve({ runs: [{ id: 'r1', workflowId: 'wf1', sessionId: 'w1', status: 'running', totalNodes: 2, doneNodes: 0, round: 1 }] }),
          })
        }
        if (url.includes('/api/workflows')) {
          return Promise.resolve({ ok: true, json: () => Promise.resolve({ workflows: [{ id: 'wf1', name: 'Flow', agents: [] }] }) })
        }
        return Promise.resolve({ ok: true, json: () => Promise.resolve({ sessions: [workflowSession], hasMore: false }) })
      })
      i18nCalls.list.length = 0
      const wrapper = await mountList()
      await wrapper.vm.loadSessions()
      await flushPromises()
      await waitForWorkflowRows(() => i18nCalls.list.some((c) => c.key === 'workflow.run.round'))

      const roundCall = i18nCalls.list.find((c) => c.key === 'workflow.run.round')
      expect(roundCall?.params).toEqual({ n: 2 })
      wrapper.unmount()
    })

    it('shows the running comet on a running run row even though no runner is registered for it', async () => {
      // 运行会话这一行没有自己的回合（回合都记在隐藏的节点会话上），所以
      // runningSessionIds 里永远没有它；行底部的扫光要靠 run 自己的状态给出。
      mockFetch.mockImplementation((url: string) => {
        if (url.includes('/api/workflow-runs')) {
          return Promise.resolve({
            ok: true,
            json: () => Promise.resolve({ runs: [{ id: 'r1', workflowId: 'wf1', sessionId: 'w1', status: 'running', totalNodes: 2, doneNodes: 0, round: 0 }] }),
          })
        }
        if (url.includes('/api/workflows')) {
          return Promise.resolve({ ok: true, json: () => Promise.resolve({ workflows: [{ id: 'wf1', name: 'Flow', agents: [] }] }) })
        }
        return Promise.resolve({ ok: true, json: () => Promise.resolve({ sessions: [workflowSession], hasMore: false }) })
      })
      const wrapper = await mountList()
      await wrapper.vm.loadSessions()
      await flushPromises()
      await waitForWorkflowRows(() => wrapper.find('[data-session-id="w1"] .session-running-band').exists())

      const row = wrapper.find('[data-session-id="w1"]')
      expect(row.classes()).toContain('running')
      expect(row.find('.session-running-band').exists()).toBe(true)
      expect(row.find('.session-running-line').classes()).not.toContain('is-blocked')
      wrapper.unmount()
    })

    it('turns the edge into the amber breathing bar while the run waits for an answer', async () => {
      mockFetch.mockImplementation((url: string) => {
        if (url.includes('/api/workflow-runs')) {
          return Promise.resolve({
            ok: true,
            json: () => Promise.resolve({ runs: [{ id: 'r1', workflowId: 'wf1', sessionId: 'w1', status: 'waiting_input', totalNodes: 2, doneNodes: 0, round: 0 }] }),
          })
        }
        if (url.includes('/api/workflows')) {
          return Promise.resolve({ ok: true, json: () => Promise.resolve({ workflows: [{ id: 'wf1', name: 'Flow', agents: [] }] }) })
        }
        return Promise.resolve({ ok: true, json: () => Promise.resolve({ sessions: [workflowSession], hasMore: false }) })
      })
      const wrapper = await mountList()
      await wrapper.vm.loadSessions()
      await flushPromises()
      await waitForWorkflowRows(() => wrapper.find('[data-session-id="w1"] .session-running-line.is-blocked').exists())

      const row = wrapper.find('[data-session-id="w1"]')
      expect(row.classes()).toContain('running')
      expect(row.find('.session-running-line').classes()).toContain('is-blocked')
      expect(row.find('.session-running-band').exists()).toBe(true)
      wrapper.unmount()
    })

    it('leaves the edge off once the run is finished', async () => {
      mockFetch.mockImplementation((url: string) => {
        if (url.includes('/api/workflow-runs')) {
          return Promise.resolve({
            ok: true,
            json: () => Promise.resolve({ runs: [{ id: 'r1', workflowId: 'wf1', sessionId: 'w1', status: 'succeeded', totalNodes: 2, doneNodes: 2, round: 0 }] }),
          })
        }
        if (url.includes('/api/workflows')) {
          return Promise.resolve({ ok: true, json: () => Promise.resolve({ workflows: [{ id: 'wf1', name: 'Flow', agents: [] }] }) })
        }
        return Promise.resolve({ ok: true, json: () => Promise.resolve({ sessions: [workflowSession], hasMore: false }) })
      })
      const wrapper = await mountList()
      await wrapper.vm.loadSessions()
      await flushPromises()
      // Wait until the debounced workflow refresh has landed — the finished run
      // renders its status meta row (a running one would not).
      await waitForWorkflowRows(() => wrapper.find('[data-session-id="w1"] .session-item-workflow-meta').exists())

      const row = wrapper.find('[data-session-id="w1"]')
      expect(row.classes()).not.toContain('running')
      expect(row.find('.session-running-line').exists()).toBe(false)
      wrapper.unmount()
    })

    it('refetches only the session named by workflow_run_update, not every workflow row', async () => {
      // 一次状态跃迁只改了那条会话的运行；载荷里已经带 session_id
      // （internal/plugin/workflow/notify.go），别对当前列表里每条工作流会话
      // 都发一次 getRunBySession。
      const w2 = { ...workflowSession, id: 'w2', title: 'Flow run 2' }
      mockFetch.mockImplementation((url: string) => {
        if (url.includes('/api/workflow-runs/r1')) {
          return Promise.resolve({
            ok: true,
            json: () => Promise.resolve({
              id: 'r1', workflowId: 'wf1', sessionId: 'w1', status: 'running', totalNodes: 2, doneNodes: 0, round: 0,
              nodes: [{ id: 'e1', nodeId: 'n1', nodeName: '评审', status: 'running', agentId: 'agent-1' }],
            }),
          })
        }
        if (url.includes('/api/workflow-runs?sessionId=w1')) {
          return Promise.resolve({
            ok: true,
            json: () => Promise.resolve({ runs: [{ id: 'r1', workflowId: 'wf1', sessionId: 'w1', status: 'running', totalNodes: 2, doneNodes: 0, round: 0 }] }),
          })
        }
        if (url.includes('/api/workflow-runs?sessionId=w2')) {
          return Promise.resolve({
            ok: true,
            json: () => Promise.resolve({ runs: [{ id: 'r2', workflowId: 'wf1', sessionId: 'w2', status: 'running', totalNodes: 2, doneNodes: 0, round: 0 }] }),
          })
        }
        if (url.includes('/api/workflows')) {
          return Promise.resolve({ ok: true, json: () => Promise.resolve({ workflows: [{ id: 'wf1', name: 'Flow', agents: [] }] }) })
        }
        return Promise.resolve({ ok: true, json: () => Promise.resolve({ sessions: [workflowSession, w2], hasMore: false }) })
      })
      const wrapper = await mountList()
      await wrapper.vm.loadSessions()
      await waitForWorkflowRows(() => wrapper.findAll('.session-wf-child').length >= 1)

      mockFetch.mockClear()
      mockEventHolder.handler?.('workflow_run_update', { run_id: 'r1', workflow_id: 'wf1', session_id: 'w1', status: 'running' })
      await waitForWorkflowRows(() => mockFetch.mock.calls.some((c: any[]) => String(c[0]).includes('/api/workflow-runs?sessionId=')))

      const urls = mockFetch.mock.calls.map((c: any[]) => String(c[0]))
      const bySession = urls.filter((u) => u.includes('/api/workflow-runs?sessionId='))
      expect(bySession).toEqual(['/api/workflow-runs?sessionId=w1'])
      expect(urls.some((u) => u.includes('sessionId=w2'))).toBe(false)
      wrapper.unmount()
    })
  })

  describe('group rows', () => {
    const groupSession = {
      id: 'g1',
      title: 'Group 1',
      createdAt: '2025-01-01',
      updatedAt: '2025-01-05',
      agentId: 'agent-host',
      backend: 'cli',
      sessionType: 'group',
      groupMembers: [
        { id: 'm1', agentId: 'agent-host', name: 'Host', backend: 'cli' },
        { id: 'm2', agentId: 'agent-2', name: 'Claude', backend: 'acp' },
      ],
    }

    it('replaces the single-agent chip with a group glyph + member stack', async () => {
      mockFetch.mockResolvedValue({
        ok: true,
        json: () => Promise.resolve({ sessions: [groupSession, sessionsFixture().s1], hasMore: false }),
      })
      const wrapper = await mountList()
      await wrapper.vm.loadSessions()
      await flushPromises()

      // Group row: group slot + stack, no agent chip.
      const groupRow = wrapper.find('[data-session-id="g1"]')
      expect(groupRow.find('.session-item-group').exists()).toBe(true)
      expect(groupRow.find('.group-member-stack').exists()).toBe(true)
      expect(groupRow.find('.session-item-agent').exists()).toBe(false)
      // Two members -> two discs.
      expect(groupRow.findAll('.group-member-stack .avatar-disc').length).toBe(2)

      // Plain row is untouched: agent chip, no group slot.
      const plainRow = wrapper.find('[data-session-id="s1"]')
      expect(plainRow.find('.session-item-agent').exists()).toBe(true)
      expect(plainRow.find('.session-item-group').exists()).toBe(false)
      wrapper.unmount()
    })

    it('caps the stack at four discs and summarises the rest as "+N" (same as the header)', async () => {
      const manyMembers = Array.from({ length: 6 }, (_, i) => ({
        id: `m${i}`, agentId: `a${i}`, name: `M${i}`, backend: 'cli',
      }))
      mockFetch.mockResolvedValue({
        ok: true,
        json: () => Promise.resolve({ sessions: [{ ...groupSession, groupMembers: manyMembers }], hasMore: false }),
      })
      const wrapper = await mountList()
      await wrapper.vm.loadSessions()
      await flushPromises()

      const discs = wrapper.findAll('[data-session-id="g1"] .group-member-stack .avatar-disc')
      // Capped at 4 discs; the remaining members are summarised as "+2".
      expect(discs.length).toBe(4)
      expect(wrapper.find('[data-session-id="g1"] .avatar-more').text()).toBe('+2')
      wrapper.unmount()
    })

    it('renders all four discs with no overflow label when exactly at the cap', async () => {
      const exactly = Array.from({ length: 4 }, (_, i) => ({
        id: `m${i}`, agentId: `a${i}`, name: `M${i}`, backend: 'cli',
      }))
      mockFetch.mockResolvedValue({
        ok: true,
        json: () => Promise.resolve({ sessions: [{ ...groupSession, groupMembers: exactly }], hasMore: false }),
      })
      const wrapper = await mountList()
      await wrapper.vm.loadSessions()
      await flushPromises()

      expect(wrapper.findAll('[data-session-id="g1"] .group-member-stack .avatar-disc').length).toBe(4)
      expect(wrapper.find('[data-session-id="g1"] .avatar-more').exists()).toBe(false)
      wrapper.unmount()
    })

    it('omits the model chip on a group row but keeps it on a plain row', async () => {
      // A group's `model` is the host's model, not a property of the group as a
      // whole — showing it next to the member stack reads as if the group ran on
      // one model. The chip is suppressed for groups and kept for single-agent
      // rows (whose model IS meaningful).
      const groupWithModel = { ...groupSession, model: 'gpt-4' }
      mockFetch.mockResolvedValue({
        ok: true,
        json: () => Promise.resolve({ sessions: [groupWithModel, sessionsFixture().s1], hasMore: false }),
      })
      const wrapper = await mountList()
      await wrapper.vm.loadSessions()
      await flushPromises()

      expect(wrapper.find('[data-session-id="g1"] .session-item-model').exists()).toBe(false)
      expect(wrapper.find('[data-session-id="s1"] .session-item-model').exists()).toBe(true)
      wrapper.unmount()
    })

    it('shows the model display name, not the raw stored id', async () => {
      // Regression: `session.model` stores the model ID (sent back to the
      // agent), which for ACP backends can be a variant string. Cursor's is
      // "default[]" while its display name is "Auto" — rendering the raw id
      // showed "default[]" in the list. The chip must resolve id → name.
      mockGetAgentModel.mockImplementation((_agentId: string, modelId: string) =>
        modelId === 'default[]' ? { id: 'default[]', name: 'Auto', default: true } : undefined,
      )
      const cursorSession = { ...sessionsFixture().s1, agentId: 'cursor', model: 'default[]' }
      mockFetch.mockResolvedValue({
        ok: true,
        json: () => Promise.resolve({ sessions: [cursorSession], hasMore: false }),
      })
      const wrapper = await mountList()
      await wrapper.vm.loadSessions()
      await flushPromises()

      const chip = wrapper.find('[data-session-id="s1"] .session-item-model')
      expect(chip.exists()).toBe(true)
      expect(chip.text()).toBe('Auto')
      expect(chip.text()).not.toContain('default[]')
      wrapper.unmount()
    })

    it('falls back to the raw model id when the agent list has no match', async () => {
      // The model was retired, or agents have not loaded yet — showing the id is
      // still better than a blank chip.
      mockGetAgentModel.mockReturnValue(undefined)
      const unknownModel = { ...sessionsFixture().s1, agentId: 'cursor', model: 'retired-model' }
      mockFetch.mockResolvedValue({
        ok: true,
        json: () => Promise.resolve({ sessions: [unknownModel], hasMore: false }),
      })
      const wrapper = await mountList()
      await wrapper.vm.loadSessions()
      await flushPromises()

      expect(wrapper.find('[data-session-id="s1"] .session-item-model').text()).toBe('retired-model')
      wrapper.unmount()
    })

    it('shows the host-mode tag with a crown icon when the preview carries a host', async () => {
      // The i18n mock returns the key verbatim.
      const hostGroup = {
        ...groupSession,
        groupMembers: [
          { id: 'm1', agentId: 'agent-host', name: 'Host', backend: 'cli', isHost: true },
          { id: 'm2', agentId: 'agent-2', name: 'Claude', backend: 'acp' },
        ],
      }
      mockFetch.mockResolvedValue({
        ok: true,
        json: () => Promise.resolve({ sessions: [hostGroup], hasMore: false }),
      })
      const wrapper = await mountList()
      await wrapper.vm.loadSessions()
      await flushPromises()

      const mode = wrapper.find('[data-session-id="g1"] .session-item-group-mode')
      expect(mode.exists()).toBe(true)
      expect(mode.text()).toContain('group.hostMode')
      // Independent tag: its own glyph, and NOT nested inside the member stack.
      expect(mode.find('svg').exists()).toBe(true)
      expect(wrapper.find('[data-session-id="g1"] .session-item-group .session-item-group-mode').exists()).toBe(false)
      wrapper.unmount()
    })

    it('shows the free-mode tag with an @ icon when no preview member is the host', async () => {
      const freeGroup = {
        ...groupSession,
        groupMembers: [
          { id: 'm1', agentId: 'agent-1', name: 'A', backend: 'cli' },
          { id: 'm2', agentId: 'agent-2', name: 'B', backend: 'acp' },
        ],
      }
      mockFetch.mockResolvedValue({
        ok: true,
        json: () => Promise.resolve({ sessions: [freeGroup], hasMore: false }),
      })
      const wrapper = await mountList()
      await wrapper.vm.loadSessions()
      await flushPromises()

      const mode = wrapper.find('[data-session-id="g1"] .session-item-group-mode')
      expect(mode.exists()).toBe(true)
      expect(mode.text()).toContain('group.freeMode')
      expect(mode.find('svg').exists()).toBe(true)
      wrapper.unmount()
    })

    it('gives the host and free mode tags distinct icons', async () => {
      // A crown for the host (it controls the flow) vs an @ for the free-mode
      // relay (members @-mention each other). Source guard: the two branches
      // must resolve to different components, not the same one reused.
      const host = { ...groupSession, groupMembers: [{ id: 'm1', agentId: 'a', name: 'H', backend: 'cli', isHost: true }] }
      mockFetch.mockResolvedValue({
        ok: true,
        json: () => Promise.resolve({ sessions: [host], hasMore: false }),
      })
      const wrapper = await mountList()
      await wrapper.vm.loadSessions()
      await flushPromises()
      const hostSvg = wrapper.find('[data-session-id="g1"] .session-item-group-mode svg').html()
      wrapper.unmount()

      const free = { ...groupSession, groupMembers: [{ id: 'm1', agentId: 'a', name: 'A', backend: 'cli' }] }
      mockFetch.mockResolvedValue({
        ok: true,
        json: () => Promise.resolve({ sessions: [free], hasMore: false }),
      })
      const wrapper2 = await mountList()
      await wrapper2.vm.loadSessions()
      await flushPromises()
      const freeSvg = wrapper2.find('[data-session-id="g1"] .session-item-group-mode svg').html()
      wrapper2.unmount()

      expect(hostSvg).not.toBe(freeSvg)
    })

    it('omits the mode label when the roster is empty (mode unknowable)', async () => {
      // A failed preview fetch (or a free group whose members are all disabled) leaves
      // the roster empty; guessing the mode from that is worse than omitting it.
      mockFetch.mockResolvedValue({
        ok: true,
        json: () => Promise.resolve({ sessions: [{ ...groupSession, groupMembers: [] }], hasMore: false }),
      })
      const wrapper = await mountList()
      await wrapper.vm.loadSessions()
      await flushPromises()

      expect(wrapper.find('[data-session-id="g1"] .session-item-group-mode').exists()).toBe(false)
      wrapper.unmount()
    })

    it('shows only the group glyph when no active members remain', async () => {
      // A group with zero active members (e.g. all removed) must still read as a
      // group — the Users glyph stays, the stack is simply empty.
      mockFetch.mockResolvedValue({
        ok: true,
        json: () => Promise.resolve({ sessions: [{ ...groupSession, groupMembers: [] }], hasMore: false }),
      })
      const wrapper = await mountList()
      await wrapper.vm.loadSessions()
      await flushPromises()

      const groupRow = wrapper.find('[data-session-id="g1"]')
      expect(groupRow.find('.session-item-group').exists()).toBe(true)
      expect(groupRow.find('.group-member-stack').exists()).toBe(false)
      wrapper.unmount()
    })
  })

  it('renders the sweep band as a real element only on running rows', async () => {
    // The band must be a real node, not a `::after`: its travel is driven by
    // v-running-sweep through the Web Animations API, which cannot target a
    // pseudo-element. And it must be scoped to running rows, since it is the
    // visual signal for them.
    mockFetch.mockResolvedValue({ ok: true, json: () => Promise.resolve({ sessions: [sessionsFixture().s1, sessionsFixture().s2], hasMore: false }) })
    const wrapper = await mountList({ runningSessionIds: new Set(['s1']) })
    await wrapper.vm.loadSessions()
    await flushPromises()

    const rows = wrapper.findAll('.session-row')
    expect(rows).toHaveLength(2)
    const runningRow = wrapper.find('[data-session-id="s1"]')
    const idleRow = wrapper.find('[data-session-id="s2"]')
    expect(runningRow.find('.session-running-band').exists(), 'running row should carry the band').toBe(true)
    expect(idleRow.find('.session-running-band').exists(), 'idle row should not').toBe(false)
  })

  // ── Status slot ──
  //
  // The row's right-hand signal. It used to be `.session-item-badge`, which
  // painted the SAME blue dot for `unreadCount > 0` and `pendingCard` —
  // so "there is a reply waiting" and "this session is blocked on your
  // approval" were indistinguishable. Each state is now its own class, and the
  // priority rule (pending > unread) is asserted directly.
  //
  // A RUNNING row shows NOTHING here: the bottom-edge comet already carries
  // "work is progressing". So does an idle row. Both are asserted to have no
  // slot at all — not an empty one, which would leave a 14px hole.
  //
  // These tests deliberately check the states on separate rows in ONE mount: a
  // per-state test would pass even if two states rendered the same class, which
  // is precisely the bug being fixed.
  it('renders a distinct status class per state, and none when running or idle', async () => {
    const base = sessionsFixture()
    mockFetch.mockResolvedValue({
      ok: true,
      json: () => Promise.resolve({
        sessions: [
          { ...base.s1, id: 'run', title: 'Running', unreadCount: 0, pendingCard: false },
          { ...base.s1, id: 'pend', title: 'Pending', unreadCount: 0, pendingCard: true },
          { ...base.s1, id: 'unread', title: 'Unread', unreadCount: 2, pendingCard: false },
          { ...base.s1, id: 'idle', title: 'Idle', unreadCount: 0, pendingCard: false },
        ],
        hasMore: false,
      }),
    })
    const wrapper = await mountList({ runningSessionIds: new Set(['run']) })
    await wrapper.vm.loadSessions()
    await flushPromises()

    const cls = (id: string) => wrapper.find(`[data-session-id="${id}"] .session-status`).classes()
    expect(cls('pend'), 'a pending approval gets the pending dot').toContain('is-pending')
    expect(cls('unread'), 'unread gets the static dot').toContain('is-unread')
    // A running row carries no slot: the bottom-edge comet is its signal, so a
    // marker here would say the same thing twice (and cost the row width).
    expect(
      wrapper.find('[data-session-id="run"] .session-status').exists(),
      'a running row should have no status slot',
    ).toBe(false)
    // Idle rows carry no slot either — not an empty one, which would leave a
    // 14px hole and break the title's ellipsis width.
    expect(
      wrapper.find('[data-session-id="idle"] .session-status').exists(),
      'an idle row should have no status slot',
    ).toBe(false)

    // The two must be mutually exclusive: the old bug was one element
    // serving two states.
    expect(cls('pend')).not.toContain('is-unread')
    expect(cls('unread')).not.toContain('is-pending')
  })

  it('renders the unread slot as a single painted element, and the pending slot as a shield', async () => {
    // The unread state is one painted element (a radial-gradient on the slot
    // itself), not a container of children. The pending state, by contrast, now
    // carries the shield glyph as its only child — the approval/permission
    // surface is unified on the shield. A stray extra child would be a bug
    // magnet, so both shapes are pinned.
    const base = sessionsFixture()
    mockFetch.mockResolvedValue({
      ok: true,
      json: () => Promise.resolve({
        sessions: [
          { ...base.s1, id: 'pend', title: 'Pending', unreadCount: 0, pendingCard: true },
          { ...base.s1, id: 'unread', title: 'Unread', unreadCount: 2, pendingCard: false },
        ],
        hasMore: false,
      }),
    })
    const wrapper = await mountList()
    await wrapper.vm.loadSessions()
    await flushPromises()

    const unread = wrapper.find('[data-session-id="unread"] .session-status')
    expect(unread.exists(), 'unread should have a status slot').toBe(true)
    expect(unread.element.children.length, 'unread must be a single painted element').toBe(0)

    const pend = wrapper.find('[data-session-id="pend"] .session-status')
    expect(pend.exists(), 'pending should have a status slot').toBe(true)
    expect(pend.element.children.length, 'pending renders exactly the shield glyph').toBe(1)
    expect(pend.find('svg').exists(), 'the pending slot must be the shield glyph').toBe(true)
  })

  it('ranks pending above unread, so an approval is never hidden', async () => {
    // A session blocked on an approval is also still running (the runner is
    // alive) and may have unread replies. The user must see "waiting for you",
    // not "there is a reply" — otherwise every approval request is invisible in
    // the list.
    mockFetch.mockResolvedValue({
      ok: true,
      json: () => Promise.resolve({
        sessions: [{ ...sessionsFixture().s1, id: 'both', unreadCount: 5, pendingCard: true }],
        hasMore: false,
      }),
    })
    const wrapper = await mountList({ runningSessionIds: new Set(['both']) })
    await wrapper.vm.loadSessions()
    await flushPromises()

    const row = wrapper.find('[data-session-id="both"]')
    expect(row.find('.session-status').classes()).toContain('is-pending')
    expect(row.find('.session-status').classes()).not.toContain('is-unread')
    // The row is still `running` for the band, which is separate from the slot.
    expect(row.classes()).toContain('running')
  })

  it('stops the comet while blocked on approval, keeping the amber edge', async () => {
    // The comet means "work is progressing". While blocked it must stop, or the
    // row claims progress it is not making. The edge stays (recoloured amber) so
    // the row still reads as active-but-waiting.
    //
    // The blocked row renders a SEPARATE comet element with no directive: the
    // directive writes `transform` through the Web Animations API, which
    // outranks a plain CSS `transform`, so a single element would keep
    // travelling no matter what the stylesheet said.
    mockFetch.mockResolvedValue({
      ok: true,
      json: () => Promise.resolve({
        sessions: [
          { ...sessionsFixture().s1, id: 'pend', pendingCard: true },
          { ...sessionsFixture().s1, id: 'run', pendingCard: false },
        ],
        hasMore: false,
      }),
    })
    const wrapper = await mountList({ runningSessionIds: new Set(['pend', 'run']) })
    await wrapper.vm.loadSessions()
    await flushPromises()

    expect(
      wrapper.find('[data-session-id="pend"] .session-running-line').classes(),
      'a blocked row marks its edge',
    ).toContain('is-blocked')
    expect(
      wrapper.find('[data-session-id="run"] .session-running-line').classes(),
      'a working row must not',
    ).not.toContain('is-blocked')

    // Both rows still carry the band element (so the edge geometry is
    // identical); what differs is whether the directive drives it. The stub
    // directive records nothing here, so assert the template branch instead by
    // checking the element exists in both and that the running one is the one
    // the directive was applied to — via the rendered attribute the directive
    // would not add. The behavioural proof lives in the CSS guard
    // (sessionStatusSlot.css.test.ts), which asserts the template branches.
    expect(wrapper.find('[data-session-id="pend"] .session-running-band').exists()).toBe(true)
    expect(wrapper.find('[data-session-id="run"] .session-running-band').exists()).toBe(true)
  })

  it('labels each status for assistive tech, using real keys', async () => {
    // The slot is a bare element, so the tooltip/aria-label is the only thing
    // carrying the meaning for a screen reader. The i18n mock returns the raw
    // key, so this also proves the key names (a typo would render a key the
    // literal-keys guard would then flag).
    mockFetch.mockResolvedValue({
      ok: true,
      json: () => Promise.resolve({
        sessions: [
          { ...sessionsFixture().s1, id: 'pend', pendingCard: true },
          { ...sessionsFixture().s1, id: 'unread', unreadCount: 1 },
        ],
        hasMore: false,
      }),
    })
    const wrapper = await mountList()
    await wrapper.vm.loadSessions()
    await flushPromises()

    const pend = wrapper.find('[data-session-id="pend"] .session-status')
    expect(pend.attributes('title')).toBe('session.statusPending')
    expect(pend.attributes('aria-label')).toBe('session.statusPending')
    // Unread is the other labelled state. A running row has no slot, so it
    // carries no label here at all.
    expect(wrapper.find('[data-session-id="unread"] .session-status').attributes('title'))
      .toBe('session.statusUnread')
  })

  it('emits archive after confirmation', async () => {
    mockFetch.mockResolvedValue({ ok: true, json: () => Promise.resolve({ sessions: [sessionsFixture().s1], hasMore: false }) })
    const wrapper = await mountList()
    await wrapper.vm.loadSessions()
    await flushPromises()
    await wrapper.vm.archiveSession('s1')
    expect(wrapper.emitted('archive')).toBeTruthy()
  })

  it('emits destroy via dialog extra action', async () => {
    mockFetch.mockResolvedValue({ ok: true, json: () => Promise.resolve({ sessions: [sessionsFixture().s1], hasMore: false }) })
    const wrapper = await mountList()
    await wrapper.vm.loadSessions()
    await flushPromises()
    await wrapper.vm.archiveSession('s1')
    const onExtra = mockDialogHolder.lastOptions?.onExtraAction
    expect(typeof onExtra).toBe('function')
    onExtra()
    expect(wrapper.emitted('destroy')![0]).toEqual(['s1'])
  })

  it('destroyFromMenu confirms then emits destroy', async () => {
    mockFetch.mockResolvedValue({ ok: true, json: () => Promise.resolve({ sessions: [sessionsFixture().s1], hasMore: false }) })
    const wrapper = await mountList()
    await wrapper.vm.loadSessions()
    await flushPromises()
    mockDialogHolder.confirm = vi.fn().mockResolvedValue(true)
    await wrapper.vm.destroyFromMenu('s1')
    expect(mockDialogHolder.lastOptions?.confirmText).toBe('chat.actions.destroySession')
    expect(mockDialogHolder.lastOptions?.dangerous).toBe(true)
    expect(wrapper.emitted('destroy')![0]).toEqual(['s1'])
  })

  it('destroyFromMenu does not emit when confirmation is declined', async () => {
    mockFetch.mockResolvedValue({ ok: true, json: () => Promise.resolve({ sessions: [sessionsFixture().s1], hasMore: false }) })
    const wrapper = await mountList()
    await wrapper.vm.loadSessions()
    await flushPromises()
    mockDialogHolder.confirm = vi.fn().mockResolvedValue(false)
    await wrapper.vm.destroyFromMenu('s1')
    expect(wrapper.emitted('destroy')).toBeFalsy()
  })

  it('loads the whole list in one request, without a limit or cursor', async () => {
    // No lazy loading: the list is fetched complete so drag-reorder always has
    // every row, and there is no cursor bookkeeping to get wrong.
    const s1 = sessionsFixture().s1
    const s2 = sessionsFixture().s2
    mockFetch.mockResolvedValue({ ok: true, json: () => Promise.resolve({ sessions: [s1, s2], hasMore: false }) })
    const wrapper = await mountList()
    await wrapper.vm.loadSessions()
    await flushPromises()

    const listCalls = mockFetch.mock.calls.filter((c: unknown[]) => String(c[0]).includes('/api/ai/sessions'))
    // Every list request is the same full fetch — no second, cursor-based call.
    expect(listCalls.length).toBeGreaterThanOrEqual(1)
    for (const call of listCalls) {
      const url = String(call[0])
      expect(url).not.toContain('limit=')
      expect(url).not.toContain('cursor')
    }
    expect(wrapper.vm.sessions.length).toBe(2)
  })

  it('sends the tag filter with the full-list request', async () => {
    mockFetch.mockResolvedValue({ ok: true, json: () => Promise.resolve({ sessions: [sessionsFixture().s1], hasMore: false }) })
    const wrapper = await mountList()
    await wrapper.vm.loadSessions()
    await flushPromises()

    mockFetch.mockClear()
    wrapper.vm.activeTag = 'bug'
    await wrapper.vm.loadSessions()
    await flushPromises()

    const listCall = mockFetch.mock.calls.find((c: unknown[]) => String(c[0]).includes('/api/ai/sessions'))
    expect(listCall).toBeTruthy()
    // Exact URL: a bare `&tag=bug` glued onto the path (`/api/ai/sessions&tag=bug`)
    // is a 404 that cleared the list. `toContain('tag=bug')` alone let that slip.
    expect(String(listCall![0])).toBe('/api/ai/sessions?tag=bug')
  })

  it('encodes the tag name in the filter query string', async () => {
    mockFetch.mockResolvedValue({ ok: true, json: () => Promise.resolve({ sessions: [], hasMore: false }) })
    const wrapper = await mountList()
    await flushPromises()

    mockFetch.mockClear()
    wrapper.vm.activeTag = 'a&b c'
    await wrapper.vm.loadSessions()
    await flushPromises()

    const listCall = mockFetch.mock.calls.find((c: unknown[]) => String(c[0]).includes('/api/ai/sessions'))
    expect(String(listCall![0])).toBe('/api/ai/sessions?tag=a%26b+c')
  })

  it('omits the query string entirely when no tag filter is active', async () => {
    mockFetch.mockResolvedValue({ ok: true, json: () => Promise.resolve({ sessions: [sessionsFixture().s1], hasMore: false }) })
    const wrapper = await mountList()
    await flushPromises()

    mockFetch.mockClear()
    wrapper.vm.activeTag = 'bug'
    await wrapper.vm.loadSessions()
    await flushPromises()

    mockFetch.mockClear()
    wrapper.vm.activeTag = ''
    await wrapper.vm.loadSessions()
    await flushPromises()

    const listCall = mockFetch.mock.calls.find((c: unknown[]) => String(c[0]).includes('/api/ai/sessions'))
    expect(String(listCall![0])).toBe('/api/ai/sessions')
  })

  it('addSessionLocally prepends session', async () => {
    mockFetch.mockResolvedValue({ ok: true, json: () => Promise.resolve({ sessions: [sessionsFixture().s1], hasMore: false }) })
    const wrapper = await mountList()
    await wrapper.vm.loadSessions()
    await flushPromises()
    wrapper.vm.addSessionLocally({ id: 's9', title: 'S9', createdAt: '2025-01-09', updatedAt: '2025-01-09', agentId: 'agent-1', backend: 'cli' })
    await nextTick()
    expect(wrapper.vm.sessions[0].id).toBe('s9')
  })

  it('handles fetch error gracefully', async () => {
    mockFetch.mockRejectedValue(new Error('network'))
    const wrapper = await mountList()
    await wrapper.vm.loadSessions()
    await flushPromises()
    expect(wrapper.vm.sessions.length).toBe(0)
  })

  it('keeps the existing list visible during a background reload (no clear-then-refill flash)', async () => {
    mockFetch.mockResolvedValue({ ok: true, json: () => Promise.resolve({ sessions: [sessionsFixture().s1], hasMore: false }) })
    const wrapper = await mountList()
    await wrapper.vm.loadSessions()
    await flushPromises()
    expect(wrapper.vm.sessions.length).toBe(1)

    // Server state changed — next fetch returns s2. The reload must NOT show the
    // loading spinner while the old list (s1) is still rendered; the flag is only
    // for an empty list on first load.
    let resolveFetch
    mockFetch.mockReturnValueOnce(new Promise(r => { resolveFetch = r }))
    const reloadPromise = wrapper.vm.loadSessions()
    await nextTick()
    expect(wrapper.vm.loading).toBe(false)
    expect(wrapper.vm.sessions[0].id).toBe('s1')

    resolveFetch({ ok: true, json: () => Promise.resolve({ sessions: [sessionsFixture().s2], hasMore: false }) })
    await reloadPromise
    await flushPromises()
    expect(wrapper.vm.sessions[0].id).toBe('s2')
  })

  it('renders the list through VueDraggable so rows can be reordered', async () => {
    // The drag container replaced TransitionGroup: SortableJS owns the list
    // root, and running both would fight over the move animation.
    mockFetch.mockResolvedValue({ ok: true, json: () => Promise.resolve({ sessions: [sessionsFixture().s1], hasMore: false }) })
    const wrapper = await mountList()
    await wrapper.vm.loadSessions()
    await flushPromises()
    expect(wrapper.find('.vdp-stub').exists()).toBe(true)
    expect(wrapper.findAll('.session-row').length).toBe(1)
  })

  describe('derived-session groups (issue #477)', () => {
    /** A root plus a two-generation chain forked from it. */
    const root = { id: 'root', title: 'Topic', createdAt: '2025-01-01', updatedAt: '2025-01-01', agentId: 'agent-1', backend: 'cli' }
    const fork1 = { id: 'f1', title: '🔀 Topic', sourceSessionId: 'root', createdAt: '2025-01-02', updatedAt: '2025-01-02', agentId: 'agent-1', backend: 'cli' }
    const fork2 = { id: 'f2', title: '🔀 🔀 Topic', sourceSessionId: 'f1', createdAt: '2025-01-03', updatedAt: '2025-01-03', agentId: 'agent-1', backend: 'cli' }
    const other = { id: 'other', title: 'Unrelated', createdAt: '2025-01-04', updatedAt: '2025-01-04', agentId: 'agent-1', backend: 'cli' }

    async function mountGrouped(sessions: any[] = [root, fork1, fork2, other]) {
      mockFetch.mockResolvedValue({ ok: true, json: () => Promise.resolve({ sessions, hasMore: false }) })
      const wrapper = await mountList()
      await wrapper.vm.loadSessions()
      await flushPromises()
      return wrapper
    }

    it('folds a fork chain under its root and leaves unrelated sessions flat', async () => {
      const wrapper = await mountGrouped()
      // Only the root and the unrelated session are top-level rows in the drag
      // array; the two forks hang off the root's group.
      expect(wrapper.vm.sessions.map((s: any) => s.id)).toEqual(['root', 'other'])
      expect(wrapper.findAll('.session-row').map(r => r.attributes('data-session-id')))
        .toEqual(['root', 'f1', 'f2', 'other'])
    })

    it('puts the collapse control on the anchor row itself, with the member count', async () => {
      // The group has no separate header row: the anchor row IS the group, so
      // the toggle lives inside it. An earlier version rendered a standalone
      // header under the anchor, which read as "a session, then a section".
      const wrapper = await mountGrouped()
      const toggle = wrapper.find('[data-session-id="root"] .session-fork-toggle')
      expect(toggle.exists()).toBe(true)
      expect(toggle.text()).toBe('session.forkCount')
      // Only the anchor gets one; members and unrelated rows do not.
      expect(wrapper.find('[data-session-id="f1"] .session-fork-toggle').exists()).toBe(false)
      expect(wrapper.find('[data-session-id="other"] .session-fork-toggle').exists()).toBe(false)
    })

    it('renders no standalone group header in the project pane', async () => {
      // Guards the structural change: a `.session-group-header` here would mean
      // the old separate header came back. (The cross-project pane still uses
      // that class — its headers are asserted separately below.)
      const wrapper = await mountGrouped()
      expect(wrapper.findAll('.session-rows .session-group-header').length).toBe(0)
    })

    it('shows the generation chip only from the second generation on', async () => {
      // A direct fork (depth 1) is already fully described three times over by
      // the indent, the tree rail and the anchor's "N forks" count; a "Gen 1"
      // chip repeats the same fact in the row's most expensive space. Only the
      // links the structure cannot express (a fork of a fork) keep the chip.
      const wrapper = await mountGrouped()
      expect(wrapper.find('[data-session-id="f1"] .session-fork-gen').exists()).toBe(false)
      expect(wrapper.find('[data-session-id="f2"] .session-fork-gen').text()).toBe('session.forkGeneration')
      // The anchor row carries no generation chip — it is generation 0.
      expect(wrapper.find('[data-session-id="root"] .session-fork-gen').exists()).toBe(false)
    })

    it('still labels a third-generation member, not just the second', async () => {
      // Pins `depth > 1` rather than `depth === 2`: the chip must keep working
      // for arbitrarily deep chains, not stop at the one depth the default
      // fixture happens to contain.
      const fork3 = { id: 'f3', title: '🔀 🔀 🔀 Topic', sourceSessionId: 'f2', createdAt: '2025-01-04', updatedAt: '2025-01-04', agentId: 'agent-1', backend: 'cli' }
      const wrapper = await mountGrouped([root, fork1, fork2, fork3, other])
      expect(wrapper.find('[data-session-id="f1"] .session-fork-gen').exists()).toBe(false)
      expect(wrapper.find('[data-session-id="f2"] .session-fork-gen').exists()).toBe(true)
      expect(wrapper.find('[data-session-id="f3"] .session-fork-gen').exists()).toBe(true)
    })

    it('collapses and expands the group from the anchor row toggle', async () => {
      const wrapper = await mountGrouped()
      await wrapper.find('.session-fork-toggle').trigger('click')
      await nextTick()
      // Collapsed: members are gone from the DOM entirely (not merely hidden),
      // so the drag and keyboard indexes only ever see visible rows.
      expect(wrapper.findAll('.session-row').map(r => r.attributes('data-session-id')))
        .toEqual(['root', 'other'])
      // The anchor row survives — it is the group, not a header that disappears.
      expect(wrapper.find('[data-session-id="root"]').exists()).toBe(true)
      // The toggle reports the collapsed state so the chevron can rotate.
      expect(wrapper.find('.session-fork-toggle').classes()).toContain('collapsed')
      expect(wrapper.find('.session-fork-toggle').attributes('aria-expanded')).toBe('false')

      await wrapper.find('.session-fork-toggle').trigger('click')
      await nextTick()
      expect(wrapper.findAll('.session-row').map(r => r.attributes('data-session-id')))
        .toEqual(['root', 'f1', 'f2', 'other'])
      expect(wrapper.find('.session-fork-toggle').classes()).not.toContain('collapsed')
      expect(wrapper.find('.session-fork-toggle').attributes('aria-expanded')).toBe('true')
    })

    it('uses the chat fork glyph (Split) for the group toggle, not a second icon language', async () => {
      // The chat message's "fork from here" button draws lucide `Split`. The
      // list's group toggle used `GitFork` — a git-branch glyph that reads as
      // version control, not "fork this conversation", so the same action had
      // two unrelated symbols across the app. Pin them to one glyph: a future
      // "tidy up the icons" pass must not re-diverge them.
      const src = readWebFile('src/components/session/SessionList.vue')
      const chat = readWebFile('src/components/chat/ChatMessageItem.vue')
      expect(chat, 'ChatMessageItem must keep using Split for its fork button').toMatch(
        /<Split v-else :size="14" \/>/,
      )
      expect(src, 'the list toggle must draw the same glyph').toMatch(
        /<Split :size="11" \/>/,
      )
      // GitFork is the git panel's glyph and must not appear here at all —
      // neither in the template nor the lucide import list.
      expect(src, 'the git-branch glyph must be gone').not.toMatch(/GitFork/)
    })

    it('does not select the session when the collapse control is clicked', async () => {
      // The toggle sits inside the row, which selects the session on click.
      // Without @click.stop, collapsing the group would also open the anchor.
      const wrapper = await mountGrouped()
      await wrapper.find('.session-fork-toggle').trigger('click')
      await flushPromises()
      expect(wrapper.emitted('select')).toBeFalsy()
    })

    it('does not use .session-item for the fork toggle (keyboard nav index isolation)', async () => {
      // The toggle lives inside the anchor row. If it carried .session-item it
      // would add an extra match per anchor, so querySelectorAll('.session-item')
      // indices would no longer line up with useListNav's count — every row
      // after the first anchor would scroll to the wrong place on arrow keys.
      const wrapper = await mountGrouped()
      // root + f1 + f2 + other = 4 real rows, one .session-item each.
      expect(wrapper.findAll('.session-item').length).toBe(4)
      expect(wrapper.find('.session-fork-toggle').classes()).not.toContain('session-item')
    })

    it('expands the group holding the current session', async () => {
      // A deep link (notification / cross-project jump) can land on a member
      // whose anchor was collapsed earlier; that must not hide the open row.
      const wrapper = await mountGrouped()
      await wrapper.find('.session-fork-toggle').trigger('click')
      await nextTick()
      expect(wrapper.find('[data-session-id="f1"]').exists()).toBe(false)

      await wrapper.setProps({ currentSessionId: 'f1' })
      await flushPromises()
      expect(wrapper.find('[data-session-id="f1"]').exists()).toBe(true)
    })

    it('admits only top-level rows as drag sources', async () => {
      // `draggable` is what keeps a group member from being dragged out of its
      // group; Sortable then reorders the top-level array, so a drag moves the
      // whole group.
      const wrapper = await mountGrouped()
      expect(mockDraggable.props?.draggable).toBe('.session-row.is-top')
      expect(wrapper.find('[data-session-id="root"]').classes()).toContain('is-top')
      expect(wrapper.find('[data-session-id="f1"]').classes()).toContain('is-fork-member')
    })

    it('resolves the row menu for a group member, which is not in the drag array', async () => {
      // Group members live in membersByAnchor, not in `sessions`. The menu used
      // to resolve ids with sessions.find(), which would silently no-op here.
      const wrapper = await mountGrouped()
      mockDialogHolder.prompt = vi.fn().mockResolvedValue('Renamed fork')
      await openRowMenu(wrapper, 'f1')
      expect(wrapper.vm.contextMenu.sessionId).toBe('f1')

      await wrapper.vm.renameSessionFromMenu('f1')
      await flushPromises()

      // The shared commit path is what persists it, and it must receive the
      // member's own id (the row that owns the menu), not the anchor's.
      expect(mockRenameSessionById).toHaveBeenCalledWith('f1', 'Renamed fork')
    })

    it('persists the flattened order so a group travels with its anchor', async () => {
      // The server numbers sort_order per session. Posting only the top-level
      // rows would leave the members behind and the group would reassemble
      // somewhere else on the next load.
      const wrapper = await mountGrouped()
      mockFetch.mockClear()
      mockFetch.mockResolvedValue({ ok: true, json: () => Promise.resolve({ ok: true }) })

      // Drag `other` above the root.
      const arr = wrapper.vm.sessions.slice()
      const [moved] = arr.splice(1, 1)
      arr.splice(0, 0, moved)
      wrapper.vm.sessions = arr
      mockDraggable.emit!('end', { oldIndex: 1, newIndex: 0 })
      await flushPromises()

      const putCall = mockFetch.mock.calls.find(c => String(c[0]) === '/api/ai/sessions/reorder')
      expect(putCall).toBeTruthy()
      // Flattened visible order: other, root, then the root's members.
      expect(JSON.parse((putCall![1] as any).body).ids).toEqual(['other', 'root', 'f1', 'f2'])
    })

    it('keeps an orphaned chain visible as its own group', async () => {
      // The root was hard-deleted; the survivors must not vanish from the list.
      const orphan = { id: 'o1', title: 'Orphan', sourceSessionId: 'gone', createdAt: '2025-01-01', updatedAt: '2025-01-01', agentId: 'agent-1', backend: 'cli' }
      const orphanChild = { id: 'o2', title: 'Orphan child', sourceSessionId: 'o1', createdAt: '2025-01-02', updatedAt: '2025-01-02', agentId: 'agent-1', backend: 'cli' }
      const wrapper = await mountGrouped([orphan, orphanChild])
      expect(wrapper.findAll('.session-row').map(r => r.attributes('data-session-id')))
        .toEqual(['o1', 'o2'])
      // The orphan itself is the anchor, so it carries the toggle with count 1.
      expect(wrapper.find('[data-session-id="o1"] .session-fork-toggle').text()).toBe('session.forkCount')
    })

    it('does not group an ACP-loaded session, whose source is a marker string', async () => {
      const loaded = { id: 'acp1', title: 'Loaded', sourceSessionId: 'acp:abc123', createdAt: '2025-01-01', updatedAt: '2025-01-01', agentId: 'agent-1', backend: 'cli' }
      const wrapper = await mountGrouped([loaded, other])
      expect(wrapper.findAll('.session-fork-toggle').length).toBe(0)
      expect(wrapper.findAll('.session-row').length).toBe(2)
    })
  })

  it('subscribes to session_update WS events and reloads the list (debounced)', async () => {
    mockFetch.mockResolvedValue({ ok: true, json: () => Promise.resolve({ sessions: [sessionsFixture().s1], hasMore: false }) })
    const wrapper = await mountList()
    await wrapper.vm.loadSessions()
    await flushPromises()
    expect(wrapper.vm.sessions.length).toBe(1)

    // Server state changes (e.g. another session added) — next load returns s2.
    mockFetch.mockResolvedValue({ ok: true, json: () => Promise.resolve({ sessions: [sessionsFixture().s2], hasMore: false }) })
    mockEventHolder.handler?.('session_update')
    // Debounce is 400ms — wait for the reloaded list rather than sleeping.
    await vi.waitFor(() => {
      expect(wrapper.vm.sessions[0]?.id).toBe('s2')
    })
    expect(wrapper.vm.sessions.length).toBe(1)
  })

  it('reloads when sessionListVersion bumps (create/archive/destroy/read)', async () => {
    // The watcher calls reload() on every sessionListVersion change. We drive it
    // through the exposed reload() here (the store mock is a plain object, so the
    // production reactive watcher is exercised in the real app; this asserts the
    // reload contract that the watcher invokes).
    mockFetch.mockResolvedValue({ ok: true, json: () => Promise.resolve({ sessions: [sessionsFixture().s1], hasMore: false }) })
    const wrapper = await mountList()
    await wrapper.vm.loadSessions()
    await flushPromises()
    expect(wrapper.vm.sessions.length).toBe(1)

    mockFetch.mockResolvedValue({ ok: true, json: () => Promise.resolve({ sessions: [sessionsFixture().s2], hasMore: false }) })
    wrapper.vm.reload()
    await flushPromises()
    await nextTick()
    expect(wrapper.vm.sessions[0].id).toBe('s2')
  })


  describe('pinned marker and keyboard nav', () => {
    // The backend returns the user's manual order (sort_order ASC). The
    // component must render in that same order so useListNav's index maps onto
    // the visible rows.
    const pinnedOld = { id: 'p-old', title: 'Pinned Old', pinned: true, createdAt: '2024-01-01', updatedAt: '2024-01-01', agentId: 'agent-1', backend: 'cli' }
    const newest = { id: 'n-new', title: 'Newest', pinned: false, createdAt: '2025-06-01', updatedAt: '2025-06-01', agentId: 'agent-1', backend: 'cli' }
    const middle = { id: 'n-mid', title: 'Middle', pinned: false, createdAt: '2025-05-01', updatedAt: '2025-05-01', agentId: 'agent-1', backend: 'cli' }

    it('renders one flat list — no pinned/recent section headers', async () => {
      mockFetch.mockResolvedValue({ ok: true, json: () => Promise.resolve({ sessions: [pinnedOld, newest, middle], hasMore: false }) })
      const wrapper = await mountList()
      await wrapper.vm.loadSessions()
      await flushPromises()

      // The section split is gone: a single .session-rows container holds all
      // three rows, and no group header is rendered in the project pane.
      expect(wrapper.findAll('.session-section').length).toBe(0)
      const rows = wrapper.findAll('.session-rows > .session-row')
      expect(rows.length).toBe(3)
      expect(wrapper.findAll('.session-group-header').length).toBe(0)
    })

    it('marks the pinned row with the row modifier only (no inline glyph)', async () => {
      mockFetch.mockResolvedValue({ ok: true, json: () => Promise.resolve({ sessions: [pinnedOld, newest, middle], hasMore: false }) })
      const wrapper = await mountList()
      await wrapper.vm.loadSessions()
      await flushPromises()

      // The wedge is a CSS pseudo-element, so the DOM carries only the modifier
      // class — no extra glyph element in the row or its title line.
      const pinnedRow = wrapper.find('[data-session-id="p-old"]')
      expect(pinnedRow.classes()).toContain('pinned')
      expect(pinnedRow.find('.session-pin-icon').exists()).toBe(false)

      // Unpinned rows carry no modifier either.
      for (const id of ['n-new', 'n-mid']) {
        expect(wrapper.find(`[data-session-id="${id}"]`).classes()).not.toContain('pinned')
      }
    })

    it('DOM order matches the rendered row order (the server sort order)', async () => {
      // The array is now returned in the user's manual order; the component must
      // render it as-is. (Pin no longer lifts a row, so the pinned marker in the
      // fixture stays where the server put it.)
      mockFetch.mockResolvedValue({ ok: true, json: () => Promise.resolve({ sessions: [pinnedOld, newest, middle], hasMore: false }) })
      const wrapper = await mountList()
      await wrapper.vm.loadSessions()
      await flushPromises()

      const domOrder = wrapper.findAll('.session-row').map(r => r.attributes('data-session-id'))
      expect(domOrder).toEqual(['p-old', 'n-new', 'n-mid'])
      expect(wrapper.vm.visibleRows.map((r: any) => r.session.id)).toEqual(domOrder)
    })

    // useListKeys installs a document-level listener on mount, so real
    // ArrowDown/Enter events exercise the same path a user hits.
    function pressKey(key: string) {
      document.dispatchEvent(new KeyboardEvent('keydown', { key, bubbles: true }))
    }

    it('highlights rows in flat DOM order, pinned row first', async () => {
      mockFetch.mockResolvedValue({ ok: true, json: () => Promise.resolve({ sessions: [pinnedOld, newest, middle], hasMore: false }) })
      const wrapper = await mountList()
      await wrapper.vm.loadSessions()
      await flushPromises()

      // First ArrowDown highlights index 0 — the pinned row (first in DOM).
      pressKey('ArrowDown')
      await nextTick()
      let highlighted = wrapper.findAll('.session-row.session-row-active')
      expect(highlighted.length).toBe(1)
      expect(highlighted[0].attributes('data-session-id')).toBe('p-old')

      // The flat list means index 1 is simply the next row — no section offset.
      pressKey('ArrowDown')
      await nextTick()
      highlighted = wrapper.findAll('.session-row.session-row-active')
      expect(highlighted.length).toBe(1)
      expect(highlighted[0].attributes('data-session-id')).toBe('n-new')

      pressKey('ArrowDown')
      await nextTick()
      highlighted = wrapper.findAll('.session-row.session-row-active')
      expect(highlighted.length).toBe(1)
      expect(highlighted[0].attributes('data-session-id')).toBe('n-mid')

      wrapper.unmount()
    })

    it('confirming a highlighted pinned row selects that session', async () => {
      mockFetch.mockResolvedValue({ ok: true, json: () => Promise.resolve({ sessions: [pinnedOld, newest], hasMore: false }) })
      const wrapper = await mountList()
      await wrapper.vm.loadSessions()
      await flushPromises()

      pressKey('ArrowDown')
      await nextTick()
      pressKey('Enter')
      expect(wrapper.emitted('select')![0]).toEqual(['p-old', 'cli'])

      wrapper.unmount()
    })

    it('confirming a highlighted unpinned row selects the right session', async () => {
      mockFetch.mockResolvedValue({ ok: true, json: () => Promise.resolve({ sessions: [pinnedOld, newest], hasMore: false }) })
      const wrapper = await mountList()
      await wrapper.vm.loadSessions()
      await flushPromises()

      // Move past the pinned row onto the unpinned one.
      pressKey('ArrowDown')
      await nextTick()
      pressKey('ArrowDown')
      await nextTick()
      pressKey('Enter')
      expect(wrapper.emitted('select')![0]).toEqual(['n-new', 'cli'])

      wrapper.unmount()
    })

    it('renders no pinned marker when nothing is pinned', async () => {
      mockFetch.mockResolvedValue({ ok: true, json: () => Promise.resolve({ sessions: [newest, middle], hasMore: false }) })
      const wrapper = await mountList()
      await wrapper.vm.loadSessions()
      await flushPromises()

      expect(wrapper.findAll('.session-row.pinned').length).toBe(0)
      expect(wrapper.findAll('.session-row').length).toBe(2)
    })

    it('togglePin sends the pinned flag for the menu session and bumps the list version', async () => {
      mockFetch.mockResolvedValue({ ok: true, json: () => Promise.resolve({ sessions: [pinnedOld, newest], hasMore: false }) })
      const wrapper = await mountList()
      await wrapper.vm.loadSessions()
      await flushPromises()

      mockFetch.mockResolvedValue({ ok: true, json: () => Promise.resolve({ ok: true }) })
      const before = mockStore.state.sessionListVersion
      await wrapper.vm.togglePin('n-new', false)
      await flushPromises()

      const patchCall = mockFetch.mock.calls.find((c: unknown[]) => String(c[0]).startsWith('/api/ai/session/update'))
      expect(patchCall).toBeTruthy()
      expect(String(patchCall![0])).toContain(`session_id=${encodeURIComponent('n-new')}`)
      expect(JSON.parse((patchCall![1] as any).body).pinned).toBe(true)
      expect(mockStore.state.sessionListVersion).toBe(before + 1)
    })

    it('togglePin rolls back the optimistic flag when the request fails', async () => {
      mockFetch.mockResolvedValue({ ok: true, json: () => Promise.resolve({ sessions: [pinnedOld, newest], hasMore: false }) })
      const wrapper = await mountList()
      await wrapper.vm.loadSessions()
      await flushPromises()

      mockFetch.mockResolvedValue({ ok: false, statusText: 'boom', json: () => Promise.resolve({}) })
      await wrapper.vm.togglePin('n-new', false)
      await flushPromises()

      expect(wrapper.vm.sessions.find((s: any) => s.id === 'n-new').pinned).toBe(false)
    })
  })

  it('exposes reload() and removes the WS listener on unmount', async () => {
    mockFetch.mockResolvedValue({ ok: true, json: () => Promise.resolve({ sessions: [sessionsFixture().s1], hasMore: false }) })
    const wrapper = await mountList()
    await wrapper.vm.loadSessions()
    await flushPromises()

    mockFetch.mockResolvedValue({ ok: true, json: () => Promise.resolve({ sessions: [sessionsFixture().s2], hasMore: false }) })
    wrapper.vm.reload()
    await flushPromises()
    expect(wrapper.vm.sessions[0].id).toBe('s2')

    wrapper.unmount()
    expect(mockRemoveEventHandler).toHaveBeenCalled()
  })

  describe('other-project cards', () => {
    function crossGroup() {
      return {
        name: '/proj/other',
        displayName: 'other',
        displayPath: '~/proj/other',
        lastActiveAt: '2025-01-05',
        sessions: [
          { id: 'o1', title: 'Other 1', backend: 'cli', agentId: 'agent-1', model: 'gpt-4', running: true, pendingCard: false, unreadCount: 0, updatedAt: '2025-01-05' },
          { id: 'o2', title: 'Other 2', backend: 'acp', agentId: 'agent-2', running: false, pendingCard: false, unreadCount: 3, updatedAt: '2025-01-04' },
        ],
      }
    }

    /** A project with recent activity but no active session right now. */
    function idleCrossGroup(name = '/proj/idle', lastActiveAt = '2025-01-03') {
      return {
        name,
        displayName: name.split('/').pop(),
        displayPath: '~' + name,
        lastActiveAt,
        sessions: [],
      }
    }

    /** Route the two endpoints this suite touches. */
    function routeListAndBrowse(browseSessions: any[]) {
      mockFetch.mockImplementation((url: string) => {
        if (String(url).includes('/api/ai/sessions/by-project')) {
          return Promise.resolve({ ok: true, json: () => Promise.resolve({ sessions: browseSessions, totalCount: browseSessions.length }) })
        }
        return Promise.resolve({ ok: true, json: () => Promise.resolve({ sessions: [sessionsFixture().s1], hasMore: false }) })
      })
    }

    it('renders one card per project under the list, both visible at once', async () => {
      mockFetch.mockResolvedValue({ ok: true, json: () => Promise.resolve({ sessions: [sessionsFixture().s1], hasMore: false }) })
      mockCrossState.groups.value = [crossGroup()]
      const wrapper = await mountList()
      await flushPromises()

      // No tab switch: the project's own rows and the cards coexist.
      expect(wrapper.find('.session-list-pane').attributes('style') || '').not.toContain('display: none')
      expect(wrapper.find('.session-item').exists()).toBe(true)
      expect(wrapper.findAll('.pcard').length).toBe(1)
      expect(wrapper.findAll('.pcard-row').length).toBe(2)
      expect(wrapper.find('[data-other-zone]').exists()).toBe(true)
      // Same scroll container as the project's rows — the cards are not a
      // separate region with its own height.
      expect(wrapper.find('.session-list-pane [data-other-zone]').exists()).toBe(true)
      // And no section heading of their own: the cards start directly.
      expect(wrapper.find('.other-zone-head').exists()).toBe(false)
    })

    it('names the owning project and its active count on the card header', async () => {
      mockFetch.mockResolvedValue({ ok: true, json: () => Promise.resolve({ sessions: [], hasMore: false }) })
      mockCrossState.groups.value = [crossGroup()]
      const wrapper = await mountList()
      await flushPromises()

      expect(wrapper.find('.pcard-name').text()).toBe('other')
      expect(wrapper.find('.pcard-count').text()).toBe('2')
      expect(wrapper.find('.pcard-path').text()).toBe('~/proj/other')
    })

    it('marks the card header with the same project glyph as the app header', async () => {
      mockFetch.mockResolvedValue({ ok: true, json: () => Promise.resolve({ sessions: [], hasMore: false }) })
      mockCrossState.groups.value = [crossGroup(), idleCrossGroup()]
      const wrapper = await mountList()
      await flushPromises()

      // Every card, active or idle, carries it — the glyph says "this is a
      // project", which is true of both kinds.
      const heads = wrapper.findAll('.pcard-head')
      expect(heads.length).toBe(2)
      for (const head of heads) {
        expect(head.find('.pcard-icon').exists(), 'header carries the project glyph').toBe(true)
      }
    })

    it('shows an idle project as a header-only card with its last active time', async () => {
      mockFetch.mockResolvedValue({ ok: true, json: () => Promise.resolve({ sessions: [], hasMore: false }) })
      mockCrossState.groups.value = [idleCrossGroup('/proj/idle', '2025-01-03')]
      const wrapper = await mountList()
      await flushPromises()

      const card = wrapper.find('.pcard')
      expect(card.classes()).toContain('is-idle')
      // No rows and no count badge: the card is exactly its header until opened.
      expect(card.findAll('.pcard-row').length).toBe(0)
      expect(card.find('.pcard-count').exists()).toBe(false)
      // The count slot carries the recency instead. formatRelativeTime is mocked
      // to echo its input, so the value proves which timestamp was passed.
      expect(card.find('.pcard-recent').text()).toBe('2025-01-03')
    })

    it('opens an idle card into the project\'s full session list', async () => {
      routeListAndBrowse(browseSessions)
      mockCrossState.groups.value = [idleCrossGroup()]
      const wrapper = await mountList()
      await flushPromises()

      expect(wrapper.findAll('.pcard-row').length).toBe(0)
      await wrapper.find('.pcard-head').trigger('click')
      await flushPromises()

      // The same by-project fetch the active cards use — an idle card needs no
      // separate code path, it just starts with nothing to show.
      expect(wrapper.findAll('.pcard-row').length).toBe(2)
      expect(wrapper.find('.pcard-head').attributes('aria-expanded')).toBe('true')
    })

    it('keeps the pending/unread language and shows running as a ring', async () => {
      mockFetch.mockResolvedValue({ ok: true, json: () => Promise.resolve({ sessions: [], hasMore: false }) })
      mockCrossState.groups.value = [{
        name: '/proj/other',
        displayName: 'other',
        displayPath: '~/proj/other',
        sessions: [
          { id: 'p1', title: 'Pending', backend: 'acp', agentId: 'a', running: false, pendingCard: true, unreadCount: 0, updatedAt: '2025-01-05' },
          { id: 'u1', title: 'Unread', backend: 'acp', agentId: 'a', running: false, pendingCard: false, unreadCount: 2, updatedAt: '2025-01-04' },
          { id: 'r1', title: 'Running', backend: 'acp', agentId: 'a', running: true, pendingCard: false, unreadCount: 0, updatedAt: '2025-01-03' },
        ],
      }]
      const wrapper = await mountList()
      await flushPromises()

      expect(wrapper.find('[data-session-id="p1"] .pcard-row-pending').exists()).toBe(true)
      expect(wrapper.find('[data-session-id="u1"] .pcard-row-dot').exists()).toBe(true)
      // Every state sits in the SAME slot, otherwise the titles of a pending /
      // running / unread row would start at three different x positions.
      for (const id of ['p1', 'u1', 'r1']) {
        expect(wrapper.find(`[data-session-id="${id}"] .pcard-row-status`).exists(), `${id} has the slot`).toBe(true)
      }
      // A running row says it with a small ring — the cards are compact, so the
      // project rows' travelling comet is deliberately not reused here.
      const running = wrapper.find('[data-session-id="r1"]')
      expect(running.find('.loading-stub').exists(), 'running row shows the ring').toBe(true)
      expect(running.find('.session-running-band').exists(), 'no comet in the cards').toBe(false)
      expect(running.find('.pcard-row-pending').exists()).toBe(false)
      expect(running.find('.pcard-row-dot').exists()).toBe(false)
    })

    it('hides the section entirely when no other project has activity', async () => {
      mockFetch.mockResolvedValue({ ok: true, json: () => Promise.resolve({ sessions: [], hasMore: false }) })
      mockCrossState.groups.value = []
      const wrapper = await mountList()
      await flushPromises()
      // An empty bar would cost height and say nothing.
      expect(wrapper.find('[data-other-zone]').exists()).toBe(false)
    })

    it('does not use .session-item for card rows (keyboard nav index isolation)', async () => {
      mockFetch.mockResolvedValue({ ok: true, json: () => Promise.resolve({ sessions: [sessionsFixture().s1], hasMore: false }) })
      mockCrossState.groups.value = [crossGroup()]
      const wrapper = await mountList()
      await flushPromises()
      // Project rows keep .session-item; card rows must not add to that set,
      // otherwise querySelectorAll('.session-item') indices no longer match
      // useListNav's count.
      expect(wrapper.findAll('.session-item').length).toBe(1)
      expect(wrapper.findAll('.pcard-row').length).toBe(2)
    })

    it('emits select with the owning project path for card rows', async () => {
      mockFetch.mockResolvedValue({ ok: true, json: () => Promise.resolve({ sessions: [], hasMore: false }) })
      mockCrossState.groups.value = [crossGroup()]
      const wrapper = await mountList()
      await flushPromises()
      await wrapper.findAll('.pcard-row')[0].trigger('click')
      expect(wrapper.emitted('select')![0]).toEqual(['o1', 'cli', '/proj/other'])
    })

    it('does not render the row action button on card rows', async () => {
      mockFetch.mockResolvedValue({ ok: true, json: () => Promise.resolve({ sessions: [], hasMore: false }) })
      mockCrossState.groups.value = [crossGroup()]
      const wrapper = await mountList()
      await flushPromises()
      const rows = wrapper.findAll('.pcard-row')
      expect(rows.length).toBe(2)
      for (const row of rows) {
        expect(row.find('.session-more-btn').exists()).toBe(false)
      }
    })

    // ── Expanding a card in place ────────────────────────────────────────
    const browseSessions = [
      { id: 'b1', title: 'Old one', backend: 'cli', agentId: 'agent-1', model: 'gpt-4', running: false, pendingCard: false, unreadCount: 0, updatedAt: '2024-12-01' },
      { id: 'b2', title: 'Another', backend: 'acp', agentId: 'agent-2', running: false, pendingCard: false, unreadCount: 1, updatedAt: '2024-11-01' },
    ]

    it('expands the card in place and shows the project\'s full list', async () => {
      routeListAndBrowse(browseSessions)
      mockCrossState.groups.value = [crossGroup()]
      const wrapper = await mountList()
      await flushPromises()

      await wrapper.find('.pcard-head').trigger('click')
      await flushPromises()

      // The request names the project explicitly — the ordinary list endpoint
      // resolves it from the cookie and would require switching the workspace.
      const urls = mockFetch.mock.calls.map(c => String(c[0]))
      expect(urls.some(u => u.includes('/api/ai/sessions/by-project') && u.includes(encodeURIComponent('/proj/other')))).toBe(true)

      // The same card, now taller: no separate view, no overlay.
      expect(wrapper.find('[data-project-browse]').exists()).toBe(false)
      expect(wrapper.findAll('.pcard').length).toBe(1)
      const card = wrapper.find('.pcard')
      expect(card.classes()).toContain('is-expanded')
      // Both rows, including the one with no activity (the collapsed card only
      // lists active sessions).
      expect(card.findAll('.pcard-row').length).toBe(2)
      expect(card.find('.pcard-row .pcard-row-title').text()).toBe('Old one')
      // The header count switches to the full total once loaded.
      expect(card.find('.pcard-count').text()).toBe('2')
      expect(card.find('.pcard-head').attributes('aria-expanded')).toBe('true')
    })

    it('keeps the card unchanged until the list has loaded, then unfolds', async () => {
      // The flash this guards against: expanding first and showing a loading
      // placeholder makes the rows jump twice (placeholder, then content).
      const threeSessions = [
        ...browseSessions,
        { id: 'b3', title: 'Third', backend: 'cli', agentId: 'agent-1', running: false, pendingCard: false, unreadCount: 0, updatedAt: '2024-10-01' },
      ]
      let release!: () => void
      const pending = new Promise<void>((resolve) => { release = resolve })
      mockFetch.mockImplementation((url: string) => {
        if (String(url).includes('/api/ai/sessions/by-project')) {
          return pending.then(() => ({ ok: true, json: () => Promise.resolve({ sessions: threeSessions }) }))
        }
        return Promise.resolve({ ok: true, json: () => Promise.resolve({ sessions: [sessionsFixture().s1], hasMore: false }) })
      })
      mockCrossState.groups.value = [crossGroup()]
      const wrapper = await mountList()
      await flushPromises()

      await wrapper.find('.pcard-head').trigger('click')
      await flushPromises()

      // Still collapsed, same two rows, no placeholder row.
      expect(wrapper.find('.pcard').classes()).not.toContain('is-expanded')
      expect(wrapper.findAll('.pcard-row').length).toBe(2)
      expect(wrapper.find('.pcard .pcard-state').exists()).toBe(false)
      // The header shows the busy ring in the chevron's slot.
      expect(wrapper.find('.pcard-head .loading-stub').exists()).toBe(true)

      release()
      await flushPromises()

      // Only now does the card unfold, straight to the loaded rows.
      expect(wrapper.find('.pcard').classes()).toContain('is-expanded')
      expect(wrapper.findAll('.pcard-row').length).toBe(3)
      expect(wrapper.find('.pcard-head .loading-stub').exists()).toBe(false)
    })

    it('collapses back to the active sessions when the header is clicked again', async () => {
      routeListAndBrowse(browseSessions)
      mockCrossState.groups.value = [crossGroup()]
      const wrapper = await mountList()
      await flushPromises()

      await wrapper.find('.pcard-head').trigger('click')
      await flushPromises()
      expect(wrapper.find('.pcard').classes()).toContain('is-expanded')

      await wrapper.find('.pcard-head').trigger('click')
      await flushPromises()
      expect(wrapper.find('.pcard').classes()).not.toContain('is-expanded')
      // Back to the two ACTIVE rows from the fixture, not the fetched list.
      expect(wrapper.findAll('.pcard-row').length).toBe(2)
      expect(wrapper.find('.pcard-head').attributes('aria-expanded')).toBe('false')
    })

    it('keeps only one card expanded at a time', async () => {
      routeListAndBrowse(browseSessions)
      const second = {
        name: '/proj/second',
        displayName: 'second',
        displayPath: '~/proj/second',
        sessions: [{ id: 's1x', title: 'Second active', backend: 'cli', agentId: 'a', running: true, pendingCard: false, unreadCount: 0, updatedAt: '2025-01-01' }],
      }
      mockCrossState.groups.value = [crossGroup(), second]
      const wrapper = await mountList()
      await flushPromises()

      const heads = wrapper.findAll('.pcard-head')
      await heads[0].trigger('click')
      await flushPromises()
      await heads[1].trigger('click')
      await flushPromises()

      const cards = wrapper.findAll('.pcard')
      expect(cards[0].classes()).not.toContain('is-expanded')
      expect(cards[1].classes()).toContain('is-expanded')
    })

    it('opens the clicked session from the expanded card', async () => {
      routeListAndBrowse(browseSessions)
      mockCrossState.groups.value = [crossGroup()]
      const wrapper = await mountList()
      await flushPromises()

      await wrapper.find('.pcard-head').trigger('click')
      await flushPromises()
      await wrapper.findAll('.pcard-row')[0].trigger('click')
      expect(wrapper.emitted('select')![0]).toEqual(['b1', 'cli', '/proj/other'])
    })

    it('shows an error inside the card when the request fails', async () => {
      mockFetch.mockImplementation((url: string) => {
        if (String(url).includes('/api/ai/sessions/by-project')) {
          return Promise.resolve({ ok: false, status: 500, json: () => Promise.resolve({}) })
        }
        return Promise.resolve({ ok: true, json: () => Promise.resolve({ sessions: [], hasMore: false }) })
      })
      mockCrossState.groups.value = [crossGroup()]
      const wrapper = await mountList()
      await flushPromises()

      await wrapper.find('.pcard-head').trigger('click')
      await flushPromises()

      expect(wrapper.find('.pcard .pcard-state').text()).toBe('session.browseFailed')
      expect(wrapper.findAll('.pcard-row').length).toBe(0)
    })
  })

  // ── Tab mode (设置 → 聊天 → 其他项目卡片 → 底部页签) ──
  //
  // The cards are the same component in both layouts; what changes is WHERE
  // they render and whether the project pane is hidden. The setting is a local
  // (per-device) value, so the test flips the same reactive object the settings
  // panel writes.
  describe('other-project tabs mode', () => {
    function crossGroup() {
      return {
        name: '/proj/other',
        displayName: 'other',
        displayPath: '~/proj/other',
        lastActiveAt: '2025-01-05',
        sessions: [
          { id: 'o1', title: 'Other 1', backend: 'cli', agentId: 'agent-1', running: true, pendingCard: false, unreadCount: 0, updatedAt: '2025-01-05' },
        ],
      }
    }

    /** List + tags endpoints; tags non-empty so the filter bar has something to render. */
    function routeFetch() {
      mockFetch.mockImplementation((url: string) => {
        if (String(url).includes('/api/ai/session/tags')) {
          return Promise.resolve({ ok: true, json: () => Promise.resolve({ tags: [{ name: 'bug', scope: 'project', count: 1 }] }) })
        }
        return Promise.resolve({ ok: true, json: () => Promise.resolve({ sessions: [sessionsFixture().s1], hasMore: false }) })
      })
    }

    afterEach(() => {
      // Module-level reactive object shared with the real settings panel.
      localConfig.sessionOtherProjectMode = 'strip'
    })

    it('puts the cards in their own pane instead of under the project rows', async () => {
      localConfig.sessionOtherProjectMode = 'tabs'
      routeFetch()
      mockCrossState.groups.value = [crossGroup()]
      const wrapper = await mountList()
      await flushPromises()

      // Two panes now; the project one is on screen and holds no cards.
      const panes = wrapper.findAll('.session-list-pane')
      expect(panes.length).toBe(2)
      expect(panes[0].find('[data-other-zone]').exists()).toBe(false)
      expect(panes[1].find('[data-other-zone]').exists()).toBe(true)
      expect(panes[1].isVisible()).toBe(false)
      expect(panes[0].isVisible()).toBe(true)
    })

    it('switches panes and hides the project tag filter on the other-projects tab', async () => {
      localConfig.sessionOtherProjectMode = 'tabs'
      routeFetch()
      mockCrossState.groups.value = [crossGroup()]
      const wrapper = await mountList({ activeTab: 'project' })
      await flushPromises()
      expect(wrapper.find('.session-tag-filter').exists()).toBe(true)

      await wrapper.setProps({ activeTab: 'cross' })
      await flushPromises()

      const panes = wrapper.findAll('.session-list-pane')
      expect(panes[0].isVisible()).toBe(false)
      expect(panes[1].isVisible()).toBe(true)
      // This project's tags say nothing about another project's sessions.
      expect(wrapper.find('.session-tag-filter').exists()).toBe(false)
    })

    it('snaps back to the project tab when the other projects disappear', async () => {
      localConfig.sessionOtherProjectMode = 'tabs'
      routeFetch()
      mockCrossState.groups.value = [crossGroup()]
      const wrapper = await mountList({ activeTab: 'cross' })
      await flushPromises()
      expect(wrapper.emitted('update:activeTab')).toBeUndefined()

      mockCrossState.groups.value = []
      await flushPromises()

      // Otherwise the bar unmounts and the user is stranded on a pane they can
      // no longer switch away from.
      expect(wrapper.emitted('update:activeTab')).toEqual([['project']])
    })

    it('snaps back when the setting is flipped back to the strip', async () => {
      localConfig.sessionOtherProjectMode = 'tabs'
      routeFetch()
      mockCrossState.groups.value = [crossGroup()]
      const wrapper = await mountList({ activeTab: 'cross' })
      await flushPromises()

      localConfig.sessionOtherProjectMode = 'strip'
      await flushPromises()

      expect(wrapper.emitted('update:activeTab')).toEqual([['project']])
      // Strip mode has exactly one pane again, with the cards inside it.
      expect(wrapper.findAll('.session-list-pane').length).toBe(1)
      expect(wrapper.find('.session-list-pane [data-other-zone]').exists()).toBe(true)
    })

    it('does not let arrow keys drive the hidden project rows', async () => {
      localConfig.sessionOtherProjectMode = 'tabs'
      routeFetch()
      mockCrossState.groups.value = [crossGroup()]
      const wrapper = await mountList({ activeTab: 'cross' })
      await flushPromises()

      document.dispatchEvent(new KeyboardEvent('keydown', { key: 'ArrowDown' }))
      await flushPromises()

      // No row gets the keyboard highlight while the other pane is on screen.
      expect(wrapper.findAll('.session-row-active').length).toBe(0)
    })
  })

  describe('drag reordering (issue #492)', () => {
    it('scopes the drag to the row ⋮ button, with no press delay', async () => {
      // The drag must start only from the trailing button so the row body stays
      // free for text selection (desktop) and list scrolling (touch). That also
      // makes the touch press-delay unnecessary — the two gestures can no
      // longer collide, so the row is never hijacked.
      mockFetch.mockResolvedValue({ ok: true, json: () => Promise.resolve({ sessions: [sessionsFixture().s1], hasMore: false }) })
      const wrapper = await mountList()
      await wrapper.vm.loadSessions()
      await flushPromises()

      expect(mockDraggable.props?.handle).toBe('.session-more-btn')
      expect(mockDraggable.props?.delay).toBeUndefined()
      expect(mockDraggable.props?.delayOnTouchOnly).toBeUndefined()
      expect(wrapper.find('.session-more-btn').exists()).toBe(true)
    })

    it('excludes pinned rows from dragging without swallowing their menu click', async () => {
      // `filter` keeps a pinned row from being dragged; preventOnFilter=false is
      // what still lets its ⋮ button open the menu (Sortable's default would
      // preventDefault the press and eat the click).
      mockFetch.mockResolvedValue({ ok: true, json: () => Promise.resolve({ sessions: [sessionsFixture().s1], hasMore: false }) })
      const wrapper = await mountList()
      await wrapper.vm.loadSessions()
      await flushPromises()

      expect(mockDraggable.props?.filter).toBe('.session-row.pinned')
      expect(mockDraggable.props?.preventOnFilter).toBe(false)
    })

    it('tolerates finger wobble on the ⋮ button so a tap still opens the menu', async () => {
      // Reported on Android: tapping the ⋮ several times does nothing, the row
      // flickers, and only a tap that happens to be perfectly still opens the
      // menu.
      //
      // Cause: the ⋮ button is BOTH the menu opener and Sortable's drag handle.
      // With the default `fallbackTolerance: 0`, the FIRST touchmove of any
      // size — a real finger always produces 1–3px before lifting — promotes
      // the press to a drag: the row gains .sortable-chosen/.sortable-ghost
      // (the flicker the user sees) and Sortable's global capture-phase click
      // swallows the click, so the menu never opens. A perfectly still tap is
      // the only one that survives, which is exactly the "aim precisely above
      // the dots and it still usually fails" behaviour reported.
      //
      // A non-zero tolerance makes Sortable ignore movement below the
      // threshold, so a wobbling tap stays a click. A deliberate drag still
      // exceeds it immediately (the row is ~44dp tall).
      //
      // Scope of this test: it pins the WIRING — the component must hand the
      // library a tolerance large enough to absorb a finger wobble. It cannot
      // simulate the gesture: jsdom never mounts Sortable (the library needs a
      // real root element and throws before the component's template exists).
      // The behaviour itself is covered end-to-end by
      // e2e/specs/session-row-menu-touch.spec.ts, which drives the real library
      // with a deliberately wobbling touch and is verified to fail with the
      // tolerance left at its default.
      mockFetch.mockResolvedValue({ ok: true, json: () => Promise.resolve({ sessions: [sessionsFixture().s1], hasMore: false }) })
      const wrapper = await mountList()
      await wrapper.vm.loadSessions()
      await flushPromises()

      const tolerance = mockDraggable.props?.fallbackTolerance
      expect(
        tolerance,
        'the ⋮ drag handle must set a non-zero fallbackTolerance, or any tap with a 1px wobble becomes a drag',
      ).toBeTypeOf('number')
      expect(tolerance as number).toBeGreaterThanOrEqual(8)
      // Must stay well under the row's touch target, or a deliberate drag would
      // need a visible lurch before it starts.
      expect(tolerance as number).toBeLessThanOrEqual(16)
    })

    it('still opens the row menu from the ⋮ button that doubles as the drag handle', async () => {
      // Regression guard for the Android report: the ⋮ button is BOTH the menu
      // opener and the drag handle, so anything that makes Sortable claim the
      // press early (a zero tolerance, a `handle` that also matches the row,
      // a `delay` that eats the tap) silently breaks the menu. This asserts the
      // two roles coexist: the same element opens the menu AND is the only
      // element Sortable will start a drag from.
      mockFetch.mockResolvedValue({ ok: true, json: () => Promise.resolve({ sessions: [sessionsFixture().s1], hasMore: false }) })
      const wrapper = await mountList()
      await wrapper.vm.loadSessions()
      await flushPromises()

      // 1. The drag must start from the ⋮ button, not the row body — the row
      //    body has to stay free for scrolling (touch) and text selection
      //    (desktop).
      expect(mockDraggable.props?.handle).toBe('.session-more-btn')
      expect(mockDraggable.props?.delay).toBeUndefined()
      expect(mockDraggable.props?.delayOnTouchOnly).toBeUndefined()

      // 2. The same button must still deliver a plain click to the menu.
      await openRowMenu(wrapper, 's1')
      const menus = document.body.querySelectorAll('.context-menu.visible')
      expect(menus.length, 'a click on the ⋮ button must open exactly one row menu').toBe(1)
    })

    it('keeps the ⋮ menu icon on the button, including while dragging', async () => {
      // The button is both the menu opener and the drag handle, but its icon is
      // always the ⋮ menu glyph — no grip swap while dragging.
      const s1 = sessionsFixture().s1
      const s2 = sessionsFixture().s2
      mockFetch.mockResolvedValue({ ok: true, json: () => Promise.resolve({ sessions: [s1, s2], hasMore: false }) })
      const wrapper = await mountList()
      await wrapper.vm.loadSessions()
      await flushPromises()

      // Lucide icons are anonymous functional components, so assert on the
      // rendered svg rather than by component name.
      const hasIcon = (id: string) =>
        wrapper.find(`[data-session-id="${id}"] .session-more-btn svg`).exists()

      expect(hasIcon('s1')).toBe(true)
      expect(hasIcon('s2')).toBe(true)

      mockDraggable.emit!('start', { item: { dataset: { sessionId: 's2' } } })
      await nextTick()
      // Still the same single icon, not a grip.
      expect(hasIcon('s2')).toBe(true)
      expect(wrapper.find('[data-session-id="s2"] .session-more-btn').findAll('svg').length).toBe(1)

      mockDraggable.emit!('end', { oldIndex: 1, newIndex: 1 })
      await flushPromises()
      expect(hasIcon('s2')).toBe(true)
    })

    it('live guard refuses a drop inside the pinned block, container target included', async () => {
      const pinnedRow = { id: 'p1', title: 'Pinned', pinned: true, createdAt: '2025-01-01', updatedAt: '2025-01-01', agentId: 'agent-1', backend: 'cli' }
      const plainRow = { id: 's1', title: 'Plain', pinned: false, createdAt: '2025-01-02', updatedAt: '2025-01-02', agentId: 'agent-1', backend: 'cli' }
      mockFetch.mockResolvedValue({ ok: true, json: () => Promise.resolve({ sessions: [pinnedRow, plainRow], hasMore: false }) })
      const wrapper = await mountList()
      await wrapper.vm.loadSessions()
      await flushPromises()

      const onMove = mockDraggable.props?.onMove as (evt: any) => boolean
      expect(typeof onMove).toBe('function')
      const pinnedEl = wrapper.find('[data-session-id="p1"]').element
      const plainEl = wrapper.find('[data-session-id="s1"]').element
      // Inserting before the pinned row would put a plain row above it → refuse.
      expect(onMove({ related: pinnedEl, willInsertAfter: false })).toBe(false)
      // Inserting after it stays below the block → allow.
      expect(onMove({ related: plainEl, willInsertAfter: true })).toBe(true)
      // The container target (gap above the first row) has no row element; only
      // appending at the end is safe.
      expect(onMove({ related: wrapper.find('.session-rows').element, willInsertAfter: false })).toBe(false)
      expect(onMove({ related: wrapper.find('.session-rows').element, willInsertAfter: true })).toBe(true)
    })

    it('lifts pinned rows back to the top even when Sortable drops a row above them', async () => {
      // The hard frontend guarantee: Sortable's onMove is advisory and is skipped
      // when the drop lands on the container, so a plain row CAN be left above a
      // pinned one. onDragEnd must re-partition regardless of what Sortable did.
      const pinnedRow = { id: 'p1', title: 'Pinned', pinned: true, sortOrder: 5, createdAt: '2025-01-01', updatedAt: '2025-01-01', agentId: 'agent-1', backend: 'cli' }
      const a = { id: 'a', title: 'A', pinned: false, sortOrder: 0, createdAt: '2025-01-02', updatedAt: '2025-01-02', agentId: 'agent-1', backend: 'cli' }
      const b = { id: 'b', title: 'B', pinned: false, sortOrder: 1, createdAt: '2025-01-03', updatedAt: '2025-01-03', agentId: 'agent-1', backend: 'cli' }
      mockFetch.mockResolvedValue({ ok: true, json: () => Promise.resolve({ sessions: [pinnedRow, a, b], hasMore: false }) })
      const wrapper = await mountList()
      await wrapper.vm.loadSessions()
      await flushPromises()

      mockFetch.mockClear()
      mockFetch.mockResolvedValue({ ok: true, json: () => Promise.resolve({ ok: true }) })
      // Simulate the bad outcome: Sortable inserted B at index 0, above the pin.
      wrapper.vm.sessions = [b, pinnedRow, a]
      mockDraggable.emit!('end', { oldIndex: 2, newIndex: 0 })
      await flushPromises()

      // Pinned row is back on top; the plain rows keep their relative order.
      expect(wrapper.vm.sessions.map((s: any) => s.id)).toEqual(['p1', 'b', 'a'])
      // ...and the pinned row's own sortOrder is untouched.
      expect(wrapper.vm.sessions.find((s: any) => s.id === 'p1').sortOrder).toBe(5)
      // Only unpinned rows are persisted.
      const putCall = mockFetch.mock.calls.find(c => String(c[0]) === '/api/ai/sessions/reorder')
      expect(JSON.parse((putCall![1] as any).body).ids).toEqual(['b', 'a'])
    })

    it('keeps a multi-row pinned block intact and ahead of the rest', async () => {
      const p1 = { id: 'p1', title: 'P1', pinned: true, sortOrder: 0, createdAt: '2025-01-01', updatedAt: '2025-01-01', agentId: 'agent-1', backend: 'cli' }
      const p2 = { id: 'p2', title: 'P2', pinned: true, sortOrder: 1, createdAt: '2025-01-02', updatedAt: '2025-01-02', agentId: 'agent-1', backend: 'cli' }
      const a = { id: 'a', title: 'A', pinned: false, sortOrder: 0, createdAt: '2025-01-03', updatedAt: '2025-01-03', agentId: 'agent-1', backend: 'cli' }
      mockFetch.mockResolvedValue({ ok: true, json: () => Promise.resolve({ sessions: [p1, p2, a], hasMore: false }) })
      const wrapper = await mountList()
      await wrapper.vm.loadSessions()
      await flushPromises()

      mockFetch.mockClear()
      mockFetch.mockResolvedValue({ ok: true, json: () => Promise.resolve({ ok: true }) })
      // Sortable scattered the block; both pinned rows must return to the top in
      // their previous relative order.
      wrapper.vm.sessions = [p2, a, p1]
      mockDraggable.emit!('end', { oldIndex: 0, newIndex: 2 })
      await flushPromises()

      expect(wrapper.vm.sessions.map((s: any) => s.id)).toEqual(['p2', 'p1', 'a'])
    })

    /** Emit a Sortable end event, reordering the bound array first as it does. */
    async function drag(wrapper: any, oldIndex: number, newIndex: number) {
      if (oldIndex !== newIndex) {
        const arr = wrapper.vm.sessions.slice()
        const [moved] = arr.splice(oldIndex, 1)
        arr.splice(newIndex, 0, moved)
        wrapper.vm.sessions = arr
      }
      mockDraggable.emit!('end', { oldIndex, newIndex })
      await flushPromises()
    }

    it('persists the new order via PUT /api/ai/sessions/reorder', async () => {
      const s1 = sessionsFixture().s1
      const s2 = sessionsFixture().s2
      mockFetch.mockResolvedValue({ ok: true, json: () => Promise.resolve({ sessions: [s1, s2], hasMore: false }) })
      const wrapper = await mountList()
      await wrapper.vm.loadSessions()
      await flushPromises()

      mockFetch.mockClear()
      mockFetch.mockResolvedValue({ ok: true, json: () => Promise.resolve({ ok: true }) })
      await drag(wrapper, 1, 0)

      const putCall = mockFetch.mock.calls.find(c => String(c[0]) === '/api/ai/sessions/reorder')
      expect(putCall).toBeTruthy()
      expect((putCall![1] as any).method).toBe('PUT')
      expect(JSON.parse((putCall![1] as any).body).ids).toEqual(['s2', 's1'])

      // Local sortOrder is renumbered to match the server, so the next
      // pagination cursor is built from the post-drag order rather than the
      // stale pre-drag values.
      expect(wrapper.vm.sessions.map((s: any) => s.sortOrder)).toEqual([0, 1])
    })

    it('posts only the unpinned rows, leaving pinned order untouched', async () => {
      // Pinned rows are positioned by pinned DESC, so they are not part of the
      // drag payload and must not be locally renumbered either.
      const pinnedRow = { id: 'p1', title: 'Pinned', pinned: true, sortOrder: 7, createdAt: '2025-01-01', updatedAt: '2025-01-01', agentId: 'agent-1', backend: 'cli' }
      const a = { id: 'a', title: 'A', pinned: false, sortOrder: 0, createdAt: '2025-01-02', updatedAt: '2025-01-02', agentId: 'agent-1', backend: 'cli' }
      const b = { id: 'b', title: 'B', pinned: false, sortOrder: 1, createdAt: '2025-01-03', updatedAt: '2025-01-03', agentId: 'agent-1', backend: 'cli' }
      mockFetch.mockResolvedValue({ ok: true, json: () => Promise.resolve({ sessions: [pinnedRow, a, b], hasMore: false }) })
      const wrapper = await mountList()
      await wrapper.vm.loadSessions()
      await flushPromises()

      mockFetch.mockClear()
      mockFetch.mockResolvedValue({ ok: true, json: () => Promise.resolve({ ok: true }) })
      // Drag B above A (indices 2 -> 1); the pinned row stays at index 0.
      await drag(wrapper, 2, 1)

      const putCall = mockFetch.mock.calls.find(c => String(c[0]) === '/api/ai/sessions/reorder')
      expect(putCall).toBeTruthy()
      expect(JSON.parse((putCall![1] as any).body).ids).toEqual(['b', 'a'])
      // The pinned row keeps its own sort_order rather than being renumbered.
      expect(wrapper.vm.sessions.find((s: any) => s.id === 'p1').sortOrder).toBe(7)
    })

    it('does not persist when a drag ends where it started', async () => {
      mockFetch.mockResolvedValue({ ok: true, json: () => Promise.resolve({ sessions: [sessionsFixture().s1, sessionsFixture().s2], hasMore: false }) })
      const wrapper = await mountList()
      await wrapper.vm.loadSessions()
      await flushPromises()

      mockFetch.mockClear()
      await drag(wrapper, 1, 1)

      expect(mockFetch.mock.calls.filter(c => String(c[0]) === '/api/ai/sessions/reorder').length).toBe(0)
    })

    it('a failed reorder rolls back to the server order and toasts', async () => {
      mockFetch.mockResolvedValue({ ok: true, json: () => Promise.resolve({ sessions: [sessionsFixture().s1, sessionsFixture().s2], hasMore: false }) })
      const wrapper = await mountList()
      await wrapper.vm.loadSessions()
      await flushPromises()

      // The reorder PUT fails, then the rollback reload returns the original order.
      mockFetch.mockImplementation((url: string, init?: any) => {
        if (init?.method === 'PUT') return Promise.resolve({ ok: false, statusText: 'boom', json: () => Promise.resolve({}) })
        return Promise.resolve({ ok: true, json: () => Promise.resolve({ sessions: [sessionsFixture().s1, sessionsFixture().s2], hasMore: false }) })
      })
      await drag(wrapper, 1, 0)

      expect(mockToastShow).toHaveBeenCalledWith('session.reorderFailed', expect.anything())
      expect(wrapper.vm.sessions[0].id).toBe('s1')
    })

    it('rename from the menu targets the button-owning session', async () => {
      const s1 = sessionsFixture().s1
      const s2 = sessionsFixture().s2
      mockFetch.mockResolvedValue({ ok: true, json: () => Promise.resolve({ sessions: [s1, s2], hasMore: false }) })
      mockDialogHolder.prompt = vi.fn().mockResolvedValue('Renamed B')
      const wrapper = await mountList()
      await wrapper.vm.loadSessions()
      await flushPromises()

      // Open s2's menu from its own ⋮ button, then rename from the menu.
      await openRowMenu(wrapper, 's2')
      expect(wrapper.vm.contextMenu.sessionId).toBe('s2')

      await wrapper.vm.renameSessionFromMenu(wrapper.vm.contextMenu.sessionId)
      await flushPromises()

      // The API call must carry s2 (not s1) — now via the shared commit path.
      expect(mockRenameSessionById).toHaveBeenCalledTimes(1)
      expect(mockRenameSessionById).toHaveBeenCalledWith('s2', 'Renamed B')
      // Only s2's title updated locally.
      expect(wrapper.vm.sessions.find((s: any) => s.id === 's2').title).toBe('Renamed B')
      expect(wrapper.vm.sessions.find((s: any) => s.id === 's1').title).toBe('Session 1')
    })

    // The list used to PATCH on its own and update only its own row, so
    // renaming the session that was already open left the chat header showing
    // the old title until it was reopened. The commit path is shared now, and
    // the header reads it — this pins the delegation (the sync itself is
    // covered in useSessionIdentity.test.ts).
    it('rename from the menu goes through the shared commit path', async () => {
      mockFetch.mockResolvedValue({ ok: true, json: () => Promise.resolve({ sessions: [sessionsFixture().s1], hasMore: false }) })
      mockDialogHolder.prompt = vi.fn().mockResolvedValue('Shared path')
      const wrapper = await mountList()
      await wrapper.vm.loadSessions()
      await flushPromises()

      await wrapper.vm.renameSessionFromMenu('s1')
      await flushPromises()

      expect(mockRenameSessionById).toHaveBeenCalledWith('s1', 'Shared path')
      // …and the list does NOT keep a second PATCH of its own.
      expect(mockFetch.mock.calls.some(c => (c[0] as string).startsWith('/api/ai/session/update'))).toBe(false)
    })

    it('rename from the menu leaves the row untouched when the commit fails', async () => {
      mockFetch.mockResolvedValue({ ok: true, json: () => Promise.resolve({ sessions: [sessionsFixture().s1], hasMore: false }) })
      mockDialogHolder.prompt = vi.fn().mockResolvedValue('Will fail')
      mockRenameSessionById.mockResolvedValueOnce(false)
      const wrapper = await mountList()
      await wrapper.vm.loadSessions()
      await flushPromises()

      await wrapper.vm.renameSessionFromMenu('s1')
      await flushPromises()

      expect(wrapper.vm.sessions.find((s: any) => s.id === 's1').title).toBe('Session 1')
    })

    it('rename from the menu omits the generate option when no summary model is configured', async () => {
      mockFetch.mockResolvedValue({ ok: true, json: () => Promise.resolve({ sessions: [sessionsFixture().s1], hasMore: false }) })
      mockDialogHolder.prompt = vi.fn().mockResolvedValue(null)
      settingsHolder.serverConfig.value = {}
      const wrapper = await mountList()
      await wrapper.vm.loadSessions()
      await flushPromises()

      await wrapper.vm.renameSessionFromMenu('s1')

      expect(mockDialogHolder.lastOptions.generateText).toBeUndefined()
      expect(mockDialogHolder.lastOptions.onGenerate).toBeUndefined()
    })

    it('rename from the menu offers generate when the summary model is configured', async () => {
      mockFetch.mockResolvedValue({ ok: true, json: () => Promise.resolve({ sessions: [sessionsFixture().s1], hasMore: false }) })
      mockDialogHolder.prompt = vi.fn().mockResolvedValue(null)
      settingsHolder.serverConfig.value = { helper_model: { provider_id: 7 } }
      mockGenerateSessionTitle.mockResolvedValue('Generated Title')
      const wrapper = await mountList()
      await wrapper.vm.loadSessions()
      await flushPromises()

      await wrapper.vm.renameSessionFromMenu('s1')

      expect(mockDialogHolder.lastOptions.generateText).toBe('chat.sessionRename.generate')
      const title = await mockDialogHolder.lastOptions.onGenerate()
      expect(title).toBe('Generated Title')
      // The generator is bound to the session being renamed, not the current one.
      expect(mockGenerateSessionTitle).toHaveBeenCalledWith('s1')
    })

    it('rename from the menu toasts when generation yields no title', async () => {
      mockFetch.mockResolvedValue({ ok: true, json: () => Promise.resolve({ sessions: [sessionsFixture().s1], hasMore: false }) })
      mockDialogHolder.prompt = vi.fn().mockResolvedValue(null)
      settingsHolder.serverConfig.value = { helper_model: { provider_id: 7 } }
      mockGenerateSessionTitle.mockResolvedValue(null)
      const wrapper = await mountList()
      await wrapper.vm.loadSessions()
      await flushPromises()

      await wrapper.vm.renameSessionFromMenu('s1')
      const result = await mockDialogHolder.lastOptions.onGenerate()

      expect(result).toBeNull()
      expect(mockToastShow).toHaveBeenCalledWith('chat.sessionRename.generateFailed', expect.anything())
    })

    it('pin from the menu toggles the button-owning session', async () => {
      const s1 = sessionsFixture().s1
      const s2 = sessionsFixture().s2
      mockFetch.mockResolvedValue({ ok: true, json: () => Promise.resolve({ sessions: [s1, s2], hasMore: false }) })
      const wrapper = await mountList()
      await wrapper.vm.loadSessions()
      await flushPromises()

      // Open s2's menu from its own ⋮ button, then pin from the menu.
      await openRowMenu(wrapper, 's2')
      expect(wrapper.vm.contextMenu.sessionId).toBe('s2')

      await wrapper.vm.togglePin(wrapper.vm.contextMenu.sessionId, wrapper.vm.contextMenu.pinned)
      await flushPromises()

      const patchCall = mockFetch.mock.calls.find(c => (c[0] as string).startsWith('/api/ai/session/update'))
      expect(patchCall).toBeTruthy()
      expect(patchCall![0]).toContain(`session_id=${encodeURIComponent('s2')}`)
      const body = JSON.parse(patchCall![1].body)
      expect(body.pinned).toBe(true)
      // Optimistic local update applied to s2, not s1.
      expect(wrapper.vm.sessions.find((s: any) => s.id === 's2').pinned).toBe(true)
      expect(wrapper.vm.sessions.find((s: any) => s.id === 's1').pinned).toBeFalsy()
    })
  })

  describe('move to another project (issue #685)', () => {
    it('offers the move entry for a single conversation and opens the picker', async () => {
      mockFetch.mockResolvedValue({ ok: true, json: () => Promise.resolve({ sessions: [sessionsFixture().s1], hasMore: false }) })
      const wrapper = await mountList()
      await wrapper.vm.loadSessions()
      await flushPromises()

      await openRowMenu(wrapper, 's1')
      const menus = document.body.querySelectorAll('.context-menu.visible')
      const menu = menus[menus.length - 1]
      const moveItem = Array.from(menu.querySelectorAll('.context-menu-item'))
        .find(i => (i.textContent || '').includes('sessionMove.title'))
      expect(moveItem).toBeTruthy()

      ;(moveItem as HTMLElement).click()
      await flushPromises()
      // The picker owns its own fetch; the row already supplied the current
      // project path so the dialog can leave it out of the target list.
      expect(wrapper.vm.moveDialog.open).toBe(true)
      expect(wrapper.vm.moveDialog.sessionId).toBe('s1')
      expect(wrapper.vm.moveDialog.currentPath).toBe('/proj/current')
      wrapper.unmount()
    })

    it('offers the move entry for a group chat', async () => {
      const group = { ...sessionsFixture().s1, id: 'g1', sessionType: 'group' }
      mockFetch.mockResolvedValue({ ok: true, json: () => Promise.resolve({ sessions: [group], hasMore: false }) })
      const wrapper = await mountList()
      await wrapper.vm.loadSessions()
      await flushPromises()

      await openRowMenu(wrapper, 'g1')
      const menus = document.body.querySelectorAll('.context-menu.visible')
      const menu = menus[menus.length - 1]
      const moveItem = Array.from(menu.querySelectorAll('.context-menu-item'))
        .find(i => (i.textContent || '').includes('sessionMove.title'))
      expect(moveItem).toBeTruthy()
      wrapper.unmount()
    })

    it('hides the move entry for a task execution', async () => {
      const scheduled = { ...sessionsFixture().s1, id: 't1', sessionType: 'scheduled' }
      mockFetch.mockResolvedValue({ ok: true, json: () => Promise.resolve({ sessions: [scheduled], hasMore: false }) })
      const wrapper = await mountList()
      await wrapper.vm.loadSessions()
      await flushPromises()

      await openRowMenu(wrapper, 't1')
      const menus = document.body.querySelectorAll('.context-menu.visible')
      const menu = menus[menus.length - 1]
      const moveItem = Array.from(menu.querySelectorAll('.context-menu-item'))
        .find(i => (i.textContent || '').includes('sessionMove.title'))
      expect(moveItem).toBeUndefined()
      wrapper.unmount()
    })

    it('follows the conversation to the target project when it is the open one', async () => {
      mockFetch.mockResolvedValue({ ok: true, json: () => Promise.resolve({ sessions: [sessionsFixture().s1], hasMore: false }) })
      const wrapper = await mountList()
      await wrapper.vm.loadSessions()
      await flushPromises()

      wrapper.vm.moveDialog.sessionId = 's1'
      wrapper.vm.handleSessionMoved('/w/target')
      await flushPromises()

      // Staying in the old project would make every request from the still-open
      // chat carry the wrong project cookie (403), so the list hands the move
      // up to App, which switches projects and reopens the session.
      expect(wrapper.emitted('select')?.[0]).toEqual(['s1', undefined, '/w/target'])
      wrapper.unmount()
    })

    it('does not switch projects when a different conversation was moved', async () => {
      mockFetch.mockResolvedValue({ ok: true, json: () => Promise.resolve({ sessions: [sessionsFixture().s1], hasMore: false }) })
      const wrapper = await mountList()
      await wrapper.vm.loadSessions()
      await flushPromises()

      wrapper.vm.moveDialog.sessionId = 's2'
      wrapper.vm.handleSessionMoved('/w/target')
      await flushPromises()

      expect(wrapper.emitted('select')).toBeFalsy()
      wrapper.unmount()
    })
  })

  describe('shared context menu control', () => {
    it('renders the shared .context-menu markup (not the old bespoke classes)', async () => {
      mockFetch.mockResolvedValue({ ok: true, json: () => Promise.resolve({ sessions: [sessionsFixture().s1], hasMore: false }) })
      const wrapper = await mountList()
      await wrapper.vm.loadSessions()
      await flushPromises()

      await openRowMenu(wrapper, 's1')

      const menus = document.body.querySelectorAll('.context-menu.visible')
      const menu = menus[menus.length - 1]
      expect(menu).toBeTruthy()
      // Reuses the file manager's item class + icon-left layout.
      // pin / rename / set-tags / move / share / archive / force-delete
      expect(menu!.querySelectorAll('.context-menu-item').length).toBe(7)
      expect(document.body.querySelector('.session-context-menu')).toBeNull()
      wrapper.unmount()
    })

    // ── No right-click and no long-press entry point ──
    //
    // The menu is opened ONLY by the row's ⋮ button. A right-click binding was
    // tried and removed: Android WebView / iOS Safari synthesize a `contextmenu`
    // event for a touch long-press (it is how the platform raises its native
    // selection menu), so binding `@contextmenu` silently re-creates a
    // long-press menu on mobile no matter how the handler filters. Rather than
    // keep that discrimination, the row carries no contextmenu binding at all.
    //
    // These assert the absence on the RENDERED DOM, not on the source: a
    // source-grep would miss a binding that a later edit re-adds under another
    // name, and asserting only on `v-long-press` was the false guard that let
    // the mobile long-press menu through in the first place.

    it('has no contextmenu binding on the rows', async () => {
      mockFetch.mockResolvedValue({ ok: true, json: () => Promise.resolve({ sessions: [sessionsFixture().s1], hasMore: false }) })
      const wrapper = await mountList()
      await wrapper.vm.loadSessions()
      await flushPromises()

      const row = wrapper.find('[data-session-id="s1"]').element as HTMLElement
      const ev = new MouseEvent('contextmenu', { bubbles: true, cancelable: true, clientX: 50, clientY: 50 })
      row.dispatchEvent(ev)
      await nextTick()

      // Nothing opened, and the event was left alone for the browser (a touch
      // long-press must still get its native selection menu).
      expect(wrapper.vm.contextMenu.visible).toBe(false)
      expect(ev.defaultPrevented).toBe(false)
      wrapper.unmount()
    })

    it('has no contextmenu binding on the ctx-overlay either', async () => {
      mockFetch.mockResolvedValue({ ok: true, json: () => Promise.resolve({ sessions: [sessionsFixture().s1], hasMore: false }) })
      const wrapper = await mountList()
      await wrapper.vm.loadSessions()
      await flushPromises()

      // Open via the button so the overlay exists, then right-click it.
      await openRowMenu(wrapper, 's1')
      const overlays = document.body.querySelectorAll('.ctx-overlay')
      const overlay = overlays[overlays.length - 1] as HTMLElement
      const ev = new MouseEvent('contextmenu', { bubbles: true, cancelable: true, clientX: 5, clientY: 5 })
      overlay.dispatchEvent(ev)
      await nextTick()

      // The menu stays as it was — no retarget, no reopen.
      expect(wrapper.vm.contextMenu.visible).toBe(true)
      expect(wrapper.vm.contextMenu.sessionId).toBe('s1')
      expect(ev.defaultPrevented).toBe(false)
      wrapper.unmount()
    })

    it('has no long-press directive on the rows (removed on purpose)', async () => {
      // The directive is still globally registered, so a re-added v-long-press
      // would attach silently; assert it is absent.
      mockFetch.mockResolvedValue({ ok: true, json: () => Promise.resolve({ sessions: [sessionsFixture().s1], hasMore: false }) })
      const wrapper = await mountList()
      await wrapper.vm.loadSessions()
      await flushPromises()

      const row = wrapper.find('[data-session-id="s1"]').element as HTMLElement
      expect((row as any)._longPress_binding).toBeUndefined()
      expect((row as any)._longPress_cleanup).toBeUndefined()
      wrapper.unmount()
    })

    it('renders a full-viewport .ctx-overlay that closes the menu on click', async () => {
      mockFetch.mockResolvedValue({ ok: true, json: () => Promise.resolve({ sessions: [sessionsFixture().s1], hasMore: false }) })
      const wrapper = await mountList()
      await wrapper.vm.loadSessions()
      await flushPromises()

      await openRowMenu(wrapper, 's1')

      // Earlier tests leave their own teleported menus open on document.body, so
      // take the newest overlay — the one this wrapper just rendered.
      const overlays = document.body.querySelectorAll('.ctx-overlay')
      const overlay = overlays[overlays.length - 1] as HTMLElement
      expect(overlay).toBeTruthy()
      overlay.dispatchEvent(new MouseEvent('click', { bubbles: true }))
      await nextTick()
      expect(wrapper.vm.contextMenu.visible).toBe(false)
      wrapper.unmount()
    })

    it('anchors the menu under the row button and clamps it within the zoomed viewport', async () => {
      mockFetch.mockResolvedValue({ ok: true, json: () => Promise.resolve({ sessions: [sessionsFixture().s1], hasMore: false }) })
      const wrapper = await mountList()
      await wrapper.vm.loadSessions()
      await flushPromises()

      // jsdom reports a zero-size rect for the button, so the menu opens at the
      // clamped origin. The point is the clamp math: coords are stored in
      // fixed-CSS space, so at zoom 2 they must be pulled inside the 512px-wide
      // CSS viewport rather than overflowing.
      scaleHolder.value = 2
      await openRowMenu(wrapper, 's1')
      await nextTick()

      expect(wrapper.vm.contextMenu.visible).toBe(true)
      expect(wrapper.vm.contextMenu.x).toBeLessThanOrEqual(512 - 8)
      expect(wrapper.vm.contextMenu.y).toBeLessThanOrEqual(384 - 8)
      expect(wrapper.vm.contextMenu.x).toBeGreaterThanOrEqual(8)
      expect(wrapper.vm.contextMenu.y).toBeGreaterThanOrEqual(8)
      wrapper.unmount()
    })

    it('closes the menu when an item is clicked', async () => {
      mockFetch.mockResolvedValue({ ok: true, json: () => Promise.resolve({ sessions: [sessionsFixture().s1, sessionsFixture().s2], hasMore: false }) })
      const wrapper = await mountList()
      await wrapper.vm.loadSessions()
      await flushPromises()

      const menus = () => document.body.querySelectorAll('.context-menu.visible')
      const openFor = async () => { await openRowMenu(wrapper, 's1') }
      // Select by label, not position: the menu order is a presentation detail
      // and inserting an item must not silently retarget these assertions.
      const clickLastMenu = (label: string) => {
        const items = menus()[menus().length - 1].querySelectorAll('.context-menu-item')
        const match = Array.from(items).find((el) => (el.textContent || '').trim() === label)
        if (!match) throw new Error(`context-menu item not found: ${label}`)
        ;(match as HTMLElement).dispatchEvent(new MouseEvent('click', { bubbles: true }))
      }

      // Pin item — must dismiss the menu, not just fire the action.
      await openFor()
      clickLastMenu('common.pin')
      await flushPromises()
      expect(wrapper.vm.contextMenu.visible).toBe(false)

      // Rename item — also dismisses. prompt() resolves null so the
      // action itself is a no-op; the close must not depend on it succeeding.
      mockDialogHolder.prompt = vi.fn().mockResolvedValue(null)
      await openFor()
      clickLastMenu('common.rename')
      await flushPromises()
      expect(wrapper.vm.contextMenu.visible).toBe(false)

      // Set-tags item — dismisses and opens the tag dialog.
      await openFor()
      clickLastMenu('common.setTags')
      await nextTick()
      expect(wrapper.vm.contextMenu.visible).toBe(false)
      expect(wrapper.vm.tagDialog.open).toBe(true)

      // Archive item — dismisses and emits.
      await openFor()
      clickLastMenu('common.archive')
      await nextTick()
      expect(wrapper.vm.contextMenu.visible).toBe(false)
      expect(wrapper.emitted('archive')).toBeTruthy()

      // Remove item — dismisses, confirms, then emits destroy. Cancel
      // first: a declined confirm must not destroy anything.
      mockDialogHolder.confirm = vi.fn().mockResolvedValue(false)
      await openFor()
      clickLastMenu('chat.actions.destroySession')
      await flushPromises()
      expect(wrapper.vm.contextMenu.visible).toBe(false)
      expect(wrapper.emitted('destroy')).toBeFalsy()

      mockDialogHolder.confirm = vi.fn().mockResolvedValue(true)
      await openFor()
      clickLastMenu('chat.actions.destroySession')
      await flushPromises()
      expect(wrapper.emitted('destroy')![0]).toEqual(['s1'])
      wrapper.unmount()
    })

    it('opens the share dialog for the menu session', async () => {
      mockFetch.mockResolvedValue({ ok: true, json: () => Promise.resolve({ sessions: [sessionsFixture().s1], hasMore: false }) })
      const wrapper = await mountList()
      await wrapper.vm.loadSessions()
      await flushPromises()

      await openRowMenu(wrapper, wrapper.vm.sessions[0].id)

      const menus = document.body.querySelectorAll('.context-menu.visible')
      const items = menus[menus.length - 1].querySelectorAll('.context-menu-item')
      const share = Array.from(items).find((el) => (el.textContent || '').trim() === 'sessionShare.button')
      expect(share).toBeTruthy()
      ;(share as HTMLElement).dispatchEvent(new MouseEvent('click', { bubbles: true }))
      await nextTick()

      // The dialog opens for the right session and the menu dismisses.
      expect(wrapper.vm.contextMenu.visible).toBe(false)
      expect(wrapper.vm.shareDialog.sessionId).toBe(wrapper.vm.sessions[0].id)
      wrapper.unmount()
    })
    it('opens the tag dialog seeded with the session tags', async () => {
      mockFetch.mockResolvedValue({
        ok: true,
        json: () => Promise.resolve({
          sessions: [{ ...sessionsFixture().s1, tags: [{ name: 'bug' }, { name: 'urgent' }] }],
          hasMore: false,
        }),
      })
      const wrapper = await mountList()
      await wrapper.vm.loadSessions()
      await flushPromises()

      wrapper.vm.openTagDialogFromMenu('s1')
      expect(wrapper.vm.tagDialog.open).toBe(true)
      expect(wrapper.vm.tagDialog.sessionId).toBe('s1')
      // Seeded from the already-loaded list so the checkboxes paint instantly.
      expect(wrapper.vm.tagDialog.initialTags).toEqual(['bug', 'urgent'])
      wrapper.unmount()
    })

    it('does not open the tag dialog for an unknown session', async () => {
      mockFetch.mockResolvedValue({ ok: true, json: () => Promise.resolve({ sessions: [sessionsFixture().s1], hasMore: false }) })
      const wrapper = await mountList()
      await wrapper.vm.loadSessions()
      await flushPromises()

      wrapper.vm.openTagDialogFromMenu('nope')
      expect(wrapper.vm.tagDialog.open).toBe(false)
      wrapper.unmount()
    })
  })

  describe('session tag row', () => {
    it('renders one chip per tag with a stable accent variable', async () => {
      mockFetch.mockResolvedValue({
        ok: true,
        json: () => Promise.resolve({
          sessions: [{ ...sessionsFixture().s1, tags: [{ name: 'bug' }, { name: 'urgent' }] }],
          hasMore: false,
        }),
      })
      const wrapper = await mountList()
      await wrapper.vm.loadSessions()
      await flushPromises()

      const chips = wrapper.findAll('.session-tag')
      expect(chips.length).toBe(2)
      expect(chips.map(c => c.text())).toEqual(['bug', 'urgent'])
      // The accent is carried inline (light+dark) so the CSS can pick per theme.
      expect(chips[0].attributes('style')).toContain('--tag-accent-light')
      wrapper.unmount()
    })

    it('omits the tag row entirely when the session has no tags', async () => {
      mockFetch.mockResolvedValue({ ok: true, json: () => Promise.resolve({ sessions: [sessionsFixture().s1], hasMore: false }) })
      const wrapper = await mountList()
      await wrapper.vm.loadSessions()
      await flushPromises()

      // An empty tag row would still consume the info column's gap and shift
      // the meta line, so the wrapper must not render at all.
      expect(wrapper.find('.session-item-tags').exists()).toBe(false)
      wrapper.unmount()
    })

    it('separates the tag row from the meta line above it', async () => {
      // The parent's uniform gap (2px) reads fine between two text lines, whose
      // line-height half-leading pads them out, but leaves the bordered chips
      // visually flush against the meta line — they read as its continuation
      // rather than a row of their own. The tag row must add its own spacing.
      const src = String((await import('@/components/session/SessionList.vue?raw')).default)
      const rule = src.replace(/\/\*[\s\S]*?\*\//g, '')
        .match(/\.session-item-tags\s*\{[^}]*\}/)?.[0]
      expect(rule, '.session-item-tags should exist').toBeTruthy()
      expect(rule).toMatch(/margin-top:\s*var\(--space-2\)/)
      // Whitespace only: a border/background here would double up with the row
      // separator just below and fight the active/running row backgrounds.
      expect(rule).not.toMatch(/border/)
      expect(rule).not.toMatch(/background/)
    })

    it('wraps the tag row instead of clipping the overflow', async () => {
      // The row was nowrap + overflow:hidden, so any tag past the row's width
      // was invisible and unclickable — the tags existed but could not be read.
      // jsdom has no layout engine, so assert the declarations that allow
      // wrapping rather than a rendered geometry.
      const src = String((await import('@/components/session/SessionList.vue?raw')).default)
      const rule = src.replace(/\/\*[\s\S]*?\*\//g, '')
        .match(/\.session-item-tags\s*\{[^}]*\}/)?.[0]
      expect(rule, '.session-item-tags should exist').toBeTruthy()
      expect(rule).toMatch(/flex-wrap:\s*wrap/)
      expect(rule).not.toMatch(/overflow:\s*hidden/)
    })

    it('lets a long tag name ellipsise instead of widening the row', async () => {
      const src = String((await import('@/components/session/SessionList.vue?raw')).default)
      const rule = src.replace(/\/\*[\s\S]*?\*\//g, '')
        .match(/\.session-tag\s*\{[^}]*\}/)?.[0]
      expect(rule, '.session-tag should exist').toBeTruthy()
      // flex-shrink:0 with a long name would push the chip past the pane edge;
      // min-width:0 is what actually lets text-overflow engage in a flex child.
      expect(rule).toMatch(/flex-shrink:\s*1/)
      expect(rule).toMatch(/min-width:\s*0/)
      expect(rule).toMatch(/text-overflow:\s*ellipsis/)
    })

    it('gives the same tag the same color across sessions', async () => {
      mockFetch.mockResolvedValue({
        ok: true,
        json: () => Promise.resolve({
          sessions: [
            { ...sessionsFixture().s1, tags: [{ name: 'shared' }] },
            { ...sessionsFixture().s2, tags: [{ name: 'shared' }] },
          ],
          hasMore: false,
        }),
      })
      const wrapper = await mountList()
      await wrapper.vm.loadSessions()
      await flushPromises()

      const chips = wrapper.findAll('.session-tag')
      expect(chips.length).toBe(2)
      // Same name ⇒ same color, regardless of which session it sits on.
      expect(chips[0].attributes('style')).toBe(chips[1].attributes('style'))
      wrapper.unmount()
    })
  })
  describe('tag filter bar', () => {
    // The filter bar fetches its own chip set via apiGet (global fetch) while
    // the list uses fetch directly — route by URL so each call gets the right
    // payload.
    function routeFetch({ sessions = [], hasMore = false, tags = [] } = {}) {
      mockFetch.mockImplementation((url: string) => {
        if (String(url).includes('/api/ai/session/tags')) {
          return Promise.resolve({ ok: true, json: () => Promise.resolve({ tags }) })
        }
        return Promise.resolve({ ok: true, json: () => Promise.resolve({ sessions, hasMore }) })
      })
    }

    it('hides the filter bar when the project has no tags in use', async () => {
      routeFetch({ sessions: [sessionsFixture().s1], tags: [] })
      const wrapper = await mountList()
      await wrapper.vm.loadSessions()
      await flushPromises()
      expect(wrapper.find('.session-tag-filter').exists()).toBe(false)
      wrapper.unmount()
    })

    it('renders one chip per in-use tag and requests only in-use tags', async () => {
      routeFetch({
        sessions: [sessionsFixture().s1],
        tags: [{ name: 'bug', scope: 'project', count: 2 }, { name: 'urgent', scope: 'global', count: 1 }],
      })
      const wrapper = await mountList()
      await wrapper.vm.loadSessions()
      await flushPromises()

      const chips = wrapper.findAll('.session-tag-filter-chip')
      expect(chips.length).toBe(2)
      expect(chips[0].text()).toContain('bug')
      // The unused-global case is excluded server-side; assert the client asks
      // for that view rather than the full candidate list.
      const tagCall = mockFetch.mock.calls.find(c => String(c[0]).includes('/api/ai/session/tags'))
      expect(String(tagCall![0])).toContain('inUse=1')
      wrapper.unmount()
    })

    it('clicking a chip sends the tag to the server and marks it active', async () => {
      routeFetch({ sessions: [sessionsFixture().s1], tags: [{ name: 'bug', scope: 'project', count: 1 }] })
      const wrapper = await mountList()
      await wrapper.vm.loadSessions()
      await flushPromises()
      mockFetch.mockClear()
      routeFetch({ sessions: [sessionsFixture().s1], tags: [{ name: 'bug', scope: 'project', count: 1 }] })

      await wrapper.find('.session-tag-filter-chip').trigger('click')
      await flushPromises()

      const listCall = mockFetch.mock.calls.find(c => String(c[0]).includes('/api/ai/sessions'))
      expect(String(listCall![0])).toContain('tag=bug')
      expect(wrapper.find('.session-tag-filter-chip').classes()).toContain('active')
      wrapper.unmount()
    })

    it('clicking the active chip again clears the filter', async () => {
      routeFetch({ sessions: [sessionsFixture().s1], tags: [{ name: 'bug', scope: 'project', count: 1 }] })
      const wrapper = await mountList()
      await wrapper.vm.loadSessions()
      await flushPromises()

      await wrapper.find('.session-tag-filter-chip').trigger('click')
      await flushPromises()
      expect(wrapper.find('.session-tag-filter-chip').classes()).toContain('active')

      await wrapper.find('.session-tag-filter-chip').trigger('click')
      await flushPromises()
      expect(wrapper.find('.session-tag-filter-chip').classes()).not.toContain('active')
      wrapper.unmount()
    })

    it('clears the filter when the applied tag disappears from the in-use list', async () => {
      routeFetch({ sessions: [sessionsFixture().s1], tags: [{ name: 'bug', scope: 'project', count: 1 }] })
      const wrapper = await mountList()
      await wrapper.vm.loadSessions()
      await flushPromises()
      await wrapper.find('.session-tag-filter-chip').trigger('click')
      await flushPromises()
      expect(wrapper.find('.session-tag-filter-chip').classes()).toContain('active')

      // The tag is deleted (or its last session dropped it): the bar would
      // vanish, so the filter must not stay applied invisibly.
      routeFetch({ sessions: [sessionsFixture().s1], tags: [] })
      await wrapper.vm.loadFilterTags()
      await flushPromises()

      expect(wrapper.find('.session-tag-filter').exists()).toBe(false)
      // And the list is no longer constrained by the dead tag.
      mockFetch.mockClear()
      routeFetch({ sessions: [sessionsFixture().s1], tags: [] })
      await wrapper.vm.loadSessions()
      await flushPromises()
      const listCall = mockFetch.mock.calls.find(c => String(c[0]).includes('/api/ai/sessions'))
      expect(String(listCall![0])).not.toContain('tag=')
      wrapper.unmount()
    })

    it('clears the filter when the project changes, even if the tag name exists there too', async () => {
      // The new project deliberately also has a "bug" tag in use. Without the
      // explicit clear in the projectRoot watcher, loadFilterTags would find the
      // name present and keep the filter — carrying project A's selection into a
      // different project, where it means nothing. (If the new project had no
      // tags, the auto-clear would mask this and the test would pass either way.)
      routeFetch({ sessions: [sessionsFixture().s1], tags: [{ name: 'bug', scope: 'project', count: 1 }] })
      const wrapper = await mountList()
      await wrapper.vm.loadSessions()
      await flushPromises()
      await wrapper.find('.session-tag-filter-chip').trigger('click')
      await flushPromises()
      expect(wrapper.find('.session-tag-filter-chip').classes()).toContain('active')

      mockStore.state.projectRoot = '/proj/other'
      routeFetch({ sessions: [], tags: [{ name: 'bug', scope: 'project', count: 4 }] })
      await nextTick()
      await flushPromises()

      // The chip is still offered (the tag exists here) but must be INACTIVE.
      const chip = wrapper.find('.session-tag-filter-chip')
      expect(chip.exists()).toBe(true)
      expect(chip.classes()).not.toContain('active')
      wrapper.unmount()
    })


    it('re-fetches the list after the applied tag disappears (no dead filter)', async () => {
      // Regression: the chip set and the list are refreshed by the same watcher,
      // but the list request captures activeTag synchronously. If the tag is
      // cleared AFTER that request is issued, the list stays filtered by a tag
      // whose chip is already gone — the user cannot clear it from the UI.
      const route = (sessions: any[], tags: any[]) => {
        mockFetch.mockImplementation((url: string) => {
          if (String(url).includes('/api/ai/session/tags')) {
            return Promise.resolve({ ok: true, json: () => Promise.resolve({ tags }) })
          }
          const u = String(url)
          const filtered = u.includes('tag=bug') ? sessions.filter((x: any) => x.tagged) : sessions
          return Promise.resolve({ ok: true, json: () => Promise.resolve({ sessions: filtered, hasMore: false }) })
        })
      }
      const all = [
        { id: 's1', title: 'A', createdAt: '2025-01-01', updatedAt: '2025-01-01', tagged: true },
        { id: 's2', title: 'B', createdAt: '2025-01-02', updatedAt: '2025-01-02', tagged: false },
      ]
      route(all, [{ name: 'bug', scope: 'project', count: 1 }])
      const wrapper = await mountList()
      await wrapper.vm.loadSessions()
      await flushPromises()
      await wrapper.find('.session-tag-filter-chip').trigger('click')
      await flushPromises()
      expect(wrapper.vm.sessions.length).toBe(1)

      // The tag is deleted elsewhere: the version bump drives the refresh.
      route(all, [])
      mockStore.state.sessionListVersion++
      await nextTick()
      await flushPromises()
      await flushPromises()

      // Bar is gone AND the list is no longer constrained by the dead tag.
      expect(wrapper.find('.session-tag-filter').exists()).toBe(false)
      expect(wrapper.vm.sessions.length).toBe(2)
      wrapper.unmount()
    })

    it('keeps chips and filter when the tag fetch fails', async () => {
      // A transient API failure must not be read as "this project has no tags":
      // that would hide the bar and silently drop the user's filter, with no way
      // to restore it.
      let failTags = false
      mockFetch.mockImplementation((url: string) => {
        if (String(url).includes('/api/ai/session/tags')) {
          if (failTags) return Promise.reject(new Error('network'))
          return Promise.resolve({ ok: true, json: () => Promise.resolve({ tags: [{ name: 'bug', scope: 'project', count: 1 }] }) })
        }
        const u = String(url)
        const all = [
          { id: 's1', title: 'A', createdAt: '2025-01-01', updatedAt: '2025-01-01', tagged: true },
          { id: 's2', title: 'B', createdAt: '2025-01-02', updatedAt: '2025-01-02', tagged: false },
        ]
        return Promise.resolve({ ok: true, json: () => Promise.resolve({ sessions: u.includes('tag=bug') ? all.filter(x => x.tagged) : all, hasMore: false }) })
      })
      const wrapper = await mountList()
      await wrapper.vm.loadSessions()
      await flushPromises()
      await wrapper.find('.session-tag-filter-chip').trigger('click')
      await flushPromises()

      failTags = true
      await wrapper.vm.loadFilterTags()
      await flushPromises()

      expect(wrapper.find('.session-tag-filter').exists()).toBe(true)
      expect(wrapper.find('.session-tag-filter-chip').classes()).toContain('active')
      wrapper.unmount()
    })

    it('keeps the filter bar visible when the other-project strip has rows', async () => {
      // The cards share the column with the project list, but the filter only
      // describes project sessions — it must not disappear or start filtering
      // other projects' rows.
      routeFetch({ sessions: [sessionsFixture().s1], tags: [{ name: 'bug', scope: 'project', count: 1 }] })
      mockCrossState.groups.value = [{
        name: '/proj/other', displayName: 'other', displayPath: '~/proj/other',
        sessions: [{ id: 'o1', title: 'Other', backend: 'cli', agentId: 'a', running: false, pendingCard: false, unreadCount: 1, updatedAt: '2025-01-05' }],
      }]
      const wrapper = await mountList()
      await wrapper.vm.loadSessions()
      await flushPromises()
      expect(wrapper.find('.session-tag-filter').exists()).toBe(true)
      expect(wrapper.findAll('.pcard-row').length).toBe(1)
      wrapper.unmount()
    })
  })
// Moving a conversation to another project (issue #685). The refresh order is
// what these guard: the open conversation's move also switches projects, and
// that switch reloads the list with the NEW project's cookie. Bumping the
// version first would start a second, older-cookie load that can land after the
// fresh one and put the moved row back.
describe('SessionList move-to-project refresh', () => {
  async function mountWithRows() {
    mockFetch.mockResolvedValue({
      ok: true,
      json: () => Promise.resolve({ sessions: [sessionsFixture().s1, sessionsFixture().s2], hasMore: false }),
    })
    const wrapper = await mountList()
    await wrapper.vm.loadSessions()
    await flushPromises()
    return wrapper
  }

  async function openMoveDialog(wrapper: any, sessionId: string) {
    const btn = wrapper.find(`[data-session-id="${sessionId}"] .session-more-btn`)
    expect(btn.exists(), `row ${sessionId} should have a ⋮ button`).toBe(true)
    await btn.trigger('click')
    await nextTick()
    // The menu is teleported to body, so it is not inside the wrapper.
    const menus = document.body.querySelectorAll('.context-menu.visible')
    const menu = menus[menus.length - 1]
    const item = menu?.querySelector('[data-menu-item="move-project"]') as HTMLElement | null
    expect(item, 'the menu should offer "移动到工作区"').toBeTruthy()
    item!.click()
    await flushPromises()
  }

  it('leaves the reload to the project switch when the OPEN conversation moves', async () => {
    const wrapper = await mountWithRows()
    const before = mockStore.state.sessionListVersion
    await openMoveDialog(wrapper, 's1')

    wrapper.findComponent(SessionMoveDialog).vm.$emit('moved', '/proj/target')
    await nextTick()

    expect(mockStore.state.sessionListVersion).toBe(before)
    const select = wrapper.emitted('select')?.[0]
    expect(select?.[0]).toBe('s1')
    expect(select?.[2]).toBe('/proj/target')
    wrapper.unmount()
  })

  it('reloads the list in place when another conversation moves', async () => {
    const wrapper = await mountWithRows()
    const before = mockStore.state.sessionListVersion
    await openMoveDialog(wrapper, 's2')

    wrapper.findComponent(SessionMoveDialog).vm.$emit('moved', '/proj/target')
    await nextTick()

    expect(mockStore.state.sessionListVersion).toBe(before + 1)
    expect(wrapper.emitted('select')).toBeFalsy()
    wrapper.unmount()
  })
})
})
