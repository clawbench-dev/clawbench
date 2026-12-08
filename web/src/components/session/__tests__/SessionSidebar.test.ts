import { describe, expect, it, vi, beforeEach, afterEach } from 'vitest'
import { mount } from '@vue/test-utils'
import { defineComponent, h, ref } from 'vue'
import SessionSidebar from '@/components/session/SessionSidebar.vue'
import { readWebFile } from '@/testUtils/readWebFile'
import { SIDEBAR_MIN_WIDTH, SIDEBAR_MAX_WIDTH } from '@/composables/useSessionSidebar'

// Partial mock: SessionSidebar pulls in BottomSheet (via the session drawer
// chain), whose module graph reaches @/i18n's createI18n. A whitelist mock that
// returns only `useI18n` makes createI18n undefined and the whole suite fails to
// load, so spread the real module and override useI18n.
vi.mock('vue-i18n', async (importOriginal) => ({
  ...(await importOriginal<typeof import('vue-i18n')>()),
  useI18n: () => ({ t: (k: string) => k, locale: { value: 'en' } }),
}))
vi.mock('@/utils/appLog', () => ({ appLog: { d: vi.fn(), i: vi.fn(), w: vi.fn(), e: vi.fn() } }))
// SessionList renders dates through the shared formatter, which imports the
// real i18n instance and its createI18n — which this suite's narrow vue-i18n
// mock does not provide. Mocking the formatter keeps the i18n chain out, as
// this suite intends.
vi.mock('@/utils/format', () => ({ formatRelativeTime: (d: string) => d || '' }))

const loadSessionsMock = vi.hoisted(() => vi.fn())

vi.mock('@/components/session/SessionList.vue', () => ({
  default: {
    name: 'SessionList',
    template: '<div class="session-list-stub" />',
    emits: ['select', 'archive', 'destroy'],
    methods: { loadSessions: loadSessionsMock },
  },
}))
vi.mock('@/components/session/SessionListHeader.vue', () => ({
  default: {
    name: 'SessionListHeader',
    template: '<div class="header-stub"><slot name="actions" /><button class="refresh-stub" @click="$emit(\'refresh\')" /><button class="create-stub" @click="$emit(\'create\')" /><slot name="actions-end" /></div>',
    emits: ['refresh', 'create'],
  },
}))
vi.mock('@/components/common/LoadingIndicator.vue', () => ({
  default: { name: 'LoadingIndicator', template: '<div />' },
}))
vi.mock('@/components/common/ModalDialog.vue', () => ({
  default: { name: 'ModalDialog', template: '<div />' },
}))
vi.mock('@/composables/useDialog', () => ({
  useDialog: () => ({ confirm: vi.fn().mockResolvedValue(true) }),
}))
vi.mock('@/composables/useAgents', () => ({
  useAgents: () => ({ agents: { value: [] }, loadAgents: vi.fn() }),
}))
vi.mock('@/stores/app', () => ({
  store: { state: { sessionCount: 0, sessionMaxCount: 0 } },
}))

describe('SessionSidebar', () => {
  let wrapper: ReturnType<typeof mount> | undefined

  beforeEach(() => { vi.clearAllMocks() })
  afterEach(() => { wrapper?.unmount(); wrapper = undefined })

  function mountSidebar(props = {}) {
    wrapper = mount(SessionSidebar, {
      props: { width: 280, currentSessionId: 's1', runningSessionIds: new Set(), ...props },
    })
    return wrapper
  }

  it('renders header and list', () => {
    const wrapper = mountSidebar()
    expect(wrapper.find('.session-list-stub').exists()).toBe(true)
    expect(wrapper.find('.header-stub').exists()).toBe(true)
  })

  // Regression guard: App.vue hides this sidebar with
  //   <SessionSidebar v-show="sessionSidebar.open.value && isWideScreen" />
  // v-show compiles to a `style` FALLTHROUGH attribute, and a fragment (multi
  // root) component cannot inherit fallthrough attributes — Vue warns
  // "Extraneous non-props attributes (style)" and DROPS it. Adding a drawer as
  // a sibling of the root div once turned this component into a fragment, so
  // the sidebar stayed visible in portrait and the close button could not hide
  // it.
  //
  // The assertion must be on the RENDERED root element's style, not on the
  // component's own markup: mounting the component alone always looks fine,
  // because the broken part is the host's attribute landing nowhere.
  it('is actually hidden by a v-show binding on the host', () => {
    const Host = defineComponent({
      components: { SessionSidebar },
      setup() {
        const show = ref(false)
        return () => h('div', { class: 'host' }, [
          h(SessionSidebar, {
            style: show.value ? {} : { display: 'none' },
            width: 280,
            currentSessionId: 's1',
            runningSessionIds: new Set(),
          }),
        ])
      },
    })
    const host = mount(Host)
    const root = host.find('.session-sidebar')
    expect(root.exists()).toBe(true)
    expect((root.element as HTMLElement).style.display).toBe('none')
    host.unmount()
  })

  it('emits close when the sidebar close button clicked', async () => {
    const wrapper = mountSidebar()
    await wrapper.find('.sidebar-close-btn').trigger('click')
    expect(wrapper.emitted('close')).toBeTruthy()
  })

  // The close button must mirror the chat title bar's re-open button: that one
  // shows PanelLeftOpen (sidebar collapsed → "open the left panel"), so this one
  // has to be PanelLeftClose rather than a bare X, which reads as "close the
  // app". Both are tooltip-only affordances, so the glyph is the whole message.
  it('uses the panel-collapse glyph, not a bare X', () => {
    const src = readWebFile('src/components/session/SessionSidebar.vue')
    const start = src.indexOf('class="header-action-btn sidebar-close-btn"')
    expect(start, 'the close button must exist').toBeGreaterThan(-1)
    const end = src.indexOf('</button>', start)
    const button = src.slice(start, end)

    expect(button).toContain('<PanelLeftClose')
    expect(button).not.toContain('<X ')
    expect(src).toMatch(/import\s*\{[^}]*\bPanelLeftClose\b[^}]*\}\s*from\s*'lucide-vue-next'/)
  })

  it('refresh button reloads the session list', async () => {
    const wrapper = mountSidebar()
    loadSessionsMock.mockClear()
    await wrapper.find('.refresh-stub').trigger('click')
    expect(loadSessionsMock).toHaveBeenCalled()
  })

  it('create always opens the merged create page (never a direct create)', async () => {
    // Even with a single agent the sidebar must open the picker: a direct create
    // is a one-tap mis-tap risk, and the group tab would otherwise be
    // unreachable. Mirrors the mobile drawer.
    const wrapper = mountSidebar()
    await wrapper.find('.create-stub').trigger('click')
    await wrapper.vm.$nextTick()
    expect(wrapper.emitted('create-agent-select')).toBeTruthy()
    expect(wrapper.emitted('create')).toBeUndefined()
  })

  it('forwards archive with sessionId and backend', async () => {
    const wrapper = mountSidebar()
    const list = wrapper.findComponent({ name: 'SessionList' })
    ;(list.vm as any).$emit('archive', 's1', 'cli')
    await list.vm.$nextTick()
    expect(wrapper.emitted('archive')).toBeTruthy()
    expect(wrapper.emitted('archive')![0]).toEqual(['s1', 'cli'])
  })

  it('forwards select with sessionId and backend', async () => {
    const wrapper = mountSidebar()
    const list = wrapper.findComponent({ name: 'SessionList' })
    ;(list.vm as any).$emit('select', 's1', 'cli')
    await list.vm.$nextTick()
    expect(wrapper.emitted('select')).toBeTruthy()
    expect(wrapper.emitted('select')![0]).toEqual(['s1', 'cli', undefined])
  })

  it('forwards the owning project path for cross-project selections', async () => {
    const wrapper = mountSidebar()
    const list = wrapper.findComponent({ name: 'SessionList' })
    ;(list.vm as any).$emit('select', 's1', 'cli', '/proj/other')
    await list.vm.$nextTick()
    expect(wrapper.emitted('select')![0]).toEqual(['s1', 'cli', '/proj/other'])
  })

  it('emits resize with width clamped to MIN when dragging too far left', () => {
    const wrapper = mountSidebar()
    const root = wrapper.find('.session-sidebar')
    root.element.getBoundingClientRect = () =>
      ({ right: 300, left: 20, width: 280, height: 600, top: 0, bottom: 600, x: 20, y: 0, toJSON: () => ({}) }) as DOMRect
    const div = wrapper.find('.split-view__divider').element as HTMLElement
    div.setPointerCapture = vi.fn()
    div.releasePointerCapture = vi.fn()
    // right(300) - clientX(100) = 200 → clamped to MIN(220)
    div.dispatchEvent(new PointerEvent('pointerdown', { pointerId: 1, button: 0, bubbles: true, clientX: 500 }))
    window.dispatchEvent(new PointerEvent('pointermove', { pointerId: 1, bubbles: true, clientX: 100 }))
    window.dispatchEvent(new PointerEvent('pointerup', { pointerId: 1, bubbles: true }))
    expect(wrapper.emitted('resize')?.[0]?.[0]).toBe(SIDEBAR_MIN_WIDTH)
  })

  it('emits resize with width clamped to MAX when dragging too far right', () => {
    const wrapper = mountSidebar()
    const root = wrapper.find('.session-sidebar')
    root.element.getBoundingClientRect = () =>
      ({ right: 300, left: 20, width: 280, height: 600, top: 0, bottom: 600, x: 20, y: 0, toJSON: () => ({}) }) as DOMRect
    const div = wrapper.find('.split-view__divider').element as HTMLElement
    div.setPointerCapture = vi.fn()
    div.releasePointerCapture = vi.fn()
    // right(300) - clientX(-300) = 600 → clamped to MAX(480)
    div.dispatchEvent(new PointerEvent('pointerdown', { pointerId: 1, button: 0, bubbles: true, clientX: 200 }))
    window.dispatchEvent(new PointerEvent('pointermove', { pointerId: 1, bubbles: true, clientX: -300 }))
    window.dispatchEvent(new PointerEvent('pointerup', { pointerId: 1, bubbles: true }))
    expect(wrapper.emitted('resize')?.[0]?.[0]).toBe(SIDEBAR_MAX_WIDTH)
  })
})
