import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest'
import { flushPromises, mount } from '@vue/test-utils'
import { createI18n } from 'vue-i18n'

/**
 * An `expand` card inside the detail drawer.
 *
 * The declaration decides the appearance (design: 「呈现方式」): `inline` is a
 * title bar + body in the message stream, `expand` is one pill whose body opens
 * HERE. So the drawer's body has to mount the card module — the same host the
 * chat uses (CardHost in body-only mode), not a v-html string — while the shell
 * (icon, name, summary, status, duration) stays the drawer's own header.
 */

const state = vi.hoisted(() => ({
  spec: null as null | Record<string, unknown>,
  module: null as null | { mount: (el: HTMLElement, ctx: any) => void | (() => void) },
  loaded: [] as string[],
}))

vi.mock('@/utils/renderers', () => ({
  renderersEpoch: { value: 0 },
  renderersLoaded: () => true,
  loadRenderers: () => Promise.resolve(new Map()),
  getCardSpec: () => state.spec,
  resolveCardDecl: () => ({
    title: '待办',
    icon: 'clock',
    presentation: 'expand',
  }),
  // No app-declared TOOL renderers in these cases: the drawer's body stays the
  // built-in HTML path for a tool and the card module for an `expand` card.
  resolveToolRender: () => null,
}))

vi.mock('@/utils/cardModule', () => ({
  loadCardModule: (url: string) => {
    state.loaded.push(url)
    return state.module ? Promise.resolve(state.module) : Promise.reject(new Error('no module'))
  },
}))

vi.mock('@/utils/cardDecisions', () => ({
  loadCardDecisions: () => Promise.resolve({}),
  invalidateCardDecisions: vi.fn(),
}))

vi.mock('@/composables/useUiScale', () => ({
  useUiScale: () => ({ value: 1 }),
}))

vi.mock('@/utils/icons', async (importOriginal) => {
  const actual = await importOriginal<typeof import('@/utils/icons')>()
  return {
    ...actual,
    getToolIcon: () => ({ icon: { template: '<span />' }, category: 'fallback' }),
  }
})

vi.mock('@/stores/app.ts', () => ({ store: { state: {}, setProject: vi.fn(() => Promise.resolve()) } }))

import ToolDetailDrawer from '@/components/chat/ToolDetailDrawer.vue'

const i18n = createI18n({
  legacy: false,
  locale: 'en',
  messages: {
    en: {
      common: { copy: 'Copy' },
      toolDetailBlock: { wrapOn: 'Wrap on', wrapOff: 'Wrap off' },
      chat: {
        cards: { loading: 'Loading card…' },
        contentBlocks: { toolInterrupted: 'Interrupted' },
      },
    },
  },
})

const LucideStub = { template: '<span />' }
const wrappers: ReturnType<typeof mount>[] = []

/** The payload ContentBlocks emits for a card declared `expand`. */
function expandCardPayload() {
  return {
    block: { type: 'card', id: 'card-1', name: 'todo', input: { id: 3 }, text: '已创建待办 #3' },
    sessionId: 's1',
    taskEntry: null,
    icon: 'clock',
  }
}

function mountDrawer(props: Record<string, unknown> = {}) {
  const wrapper = mount(ToolDetailDrawer, {
    props: {
      show: true,
      toolName: 'todo',
      toolSummary: '已创建待办 #3',
      displayNameOverride: '待办',
      activeCard: expandCardPayload(),
      ...props,
    },
    global: {
      plugins: [i18n],
      provide: { hotSwitchProject: null },
      stubs: {
        BottomSheet: { template: '<div class="sheet-stub"><slot name="header" /><slot /></div>' },
        LoadingIndicator: { template: '<span />' },
        TableRowModal: { template: '<span />' },
        CheckCircle2: LucideStub,
        XCircle: LucideStub,
        ChevronUp: LucideStub,
        ChevronDown: LucideStub,
        Box: LucideStub,
        Clock: LucideStub,
      },
    },
  })
  wrappers.push(wrapper)
  return wrapper
}

describe('ToolDetailDrawer — expand 卡片在抽屉里挂模块', () => {
  beforeEach(() => {
    state.spec = { binding: 'card:todo', tag: 'todo', app: 'todo-app', kind: 'hosted', title: '待办', entry: 'card.js' }
    state.module = { mount: vi.fn(() => vi.fn()) }
    state.loaded = []
  })

  afterEach(() => {
    for (const w of wrappers.splice(0)) {
      if (w.exists()) w.unmount()
    }
  })

  it('正文是模块挂载点，不是 v-html 的字符串', async () => {
    const wrapper = mountDrawer({ toolInputHtml: '<div class="should-not-render" />' })
    await flushPromises()

    expect(wrapper.find('.card-host-body-only').exists()).toBe(true)
    expect(wrapper.find('.should-not-render').exists()).toBe(false)
    expect(state.loaded).toEqual(['/api/apps/todo-app/ui/card.js'])
    const [el, ctx] = vi.mocked(state.module!.mount).mock.calls[0] as [HTMLElement, any]
    expect(el).toBe(wrapper.find('.card-host-mount').element)
    expect(ctx.data).toEqual({ id: 3 })
    expect(ctx.card.action).toBe('todo')
  })

  it('外壳（名字 / 摘要 / 图标）由抽屉头画，模块只画正文', async () => {
    const wrapper = mountDrawer()
    await flushPromises()

    const header = wrapper.find('.tool-detail-header')
    expect(header.find('.tool-detail-header-name').text()).toBe('待办')
    expect(header.find('.tool-detail-header-summary').text()).toBe('已创建待办 #3')
    expect(header.find('.tool-detail-header-icon').exists()).toBe(true)
    // 模块挂载点里没有平台画的外壳：标题条、状态勾都在抽屉头里。
    expect(wrapper.find('.card-host-body-only .chat-card-strip').exists()).toBe(false)
    expect(wrapper.find('.card-host-body-only .tool-check').exists()).toBe(false)
  })

  it('关掉抽屉即卸载模块（清理函数被调用）', async () => {
    const cleanup = vi.fn()
    state.module = { mount: vi.fn(() => cleanup) }
    const wrapper = mountDrawer()
    await flushPromises()
    expect(state.module!.mount).toHaveBeenCalledTimes(1)

    await wrapper.setProps({ show: false })
    expect(cleanup).toHaveBeenCalledTimes(1)

    // 再打开会重新挂一次（折叠即卸载的真正含义）。
    await wrapper.setProps({ show: true })
    await flushPromises()
    expect(state.module!.mount).toHaveBeenCalledTimes(2)
  })

  it('模块加载失败 → 正文退回兜底文本', async () => {
    state.module = null
    const wrapper = mountDrawer()
    await flushPromises()

    expect(wrapper.find('.card-host-state').text()).toBe('已创建待办 #3')
  })

  it('抽屉开着时点另一张卡，挂的是新卡的模块', async () => {
    const wrapper = mountDrawer()
    await flushPromises()
    const before = vi.mocked(state.module!.mount).mock.calls.length

    await wrapper.setProps({
      activeCard: {
        ...expandCardPayload(),
        block: { type: 'card', id: 'card-2', name: 'todo-stats', input: { total: 2 }, text: '共 2 条' },
      },
    })
    await flushPromises()

    expect(vi.mocked(state.module!.mount).mock.calls.length).toBe(before + 1)
    const [, ctx] = vi.mocked(state.module!.mount).mock.calls.at(-1) as [HTMLElement, any]
    expect(ctx.card.action).toBe('todo-stats')
    expect(ctx.data).toEqual({ total: 2 })
  })

  it('没有 activeCard 时还是今天的抽屉正文（工具渲染的 HTML）', async () => {
    const wrapper = mountDrawer({
      activeCard: null,
      toolName: 'Bash',
      toolInputHtml: '<div class="bash-terminal-view" />',
    })
    await flushPromises()

    expect(wrapper.find('.bash-terminal-view').exists()).toBe(true)
    expect(wrapper.find('.card-host').exists()).toBe(false)
    expect(state.loaded).toEqual([])
  })
})
