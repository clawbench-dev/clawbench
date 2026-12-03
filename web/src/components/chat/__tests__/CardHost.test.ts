import { afterEach, describe, expect, it, vi, beforeEach } from 'vitest'
import { mount } from '@vue/test-utils'
import { createI18n } from 'vue-i18n'
import { nextTick } from 'vue'

const state = vi.hoisted(() => ({
  spec: null as null | Record<string, unknown>,
  module: null as null | { mount: (el: HTMLElement, ctx: any) => void | (() => void) },
  loaded: [] as string[],
  decisions: {} as Record<string, Record<string, unknown>>,
}))

vi.mock('@/utils/cardSpecs', () => ({
  cardSpecsEpoch: { value: 0 },
  cardSpecsLoaded: () => true,
  loadCardSpecs: () => Promise.resolve({}),
  getCardSpec: () => state.spec,
}))

vi.mock('@/utils/cardModule', () => ({
  loadCardModule: (url: string) => {
    state.loaded.push(url)
    return state.module ? Promise.resolve(state.module) : Promise.reject(new Error('no module'))
  },
}))

vi.mock('@/utils/cardDecisions', () => ({
  loadCardDecisions: () => Promise.resolve(state.decisions),
  invalidateCardDecisions: vi.fn(),
}))

vi.mock('@/composables/useUiScale', () => ({
  useUiScale: () => ({ value: 1 }),
}))

import CardHost from '@/components/chat/CardHost.vue'

const i18n = createI18n({
  legacy: false,
  locale: 'en',
  messages: { en: { chat: { cards: { loading: 'Loading card…' } } } },
})

const LucideStub = { template: '<span class="lucide-stub" />' }

function mountCard(block: Record<string, unknown> = {}, readOnly = false) {
  return mount(CardHost, {
    props: {
      block: {
        type: 'card',
        id: 'card-1',
        name: 'scheduled-task',
        input: { id: 42 },
        text: 'Task #42 created',
        ...block,
      },
      sessionId: 's1',
      readOnly,
    },
    global: {
      plugins: [i18n],
      stubs: { Box: LucideStub, ChevronUp: LucideStub, ChevronDown: LucideStub },
    },
  })
}

describe('CardHost', () => {
  beforeEach(() => {
    state.spec = { tag: 'scheduled-task', app: 'task-card', title: 'Scheduled task', entry: 'card.js' }
    state.module = { mount: vi.fn(() => vi.fn()) }
    state.loaded = []
    state.decisions = {}
  })

  afterEach(() => {
    vi.unstubAllGlobals()
  })

  it('is collapsed by default and loads no module', () => {
    const wrapper = mountCard()
    expect(wrapper.find('.chat-card-strip').attributes('aria-expanded')).toBe('false')
    expect(state.loaded).toEqual([])
    expect(state.module!.mount).not.toHaveBeenCalled()
  })

  it('loads and mounts the module only after expanding', async () => {
    const wrapper = mountCard()
    await wrapper.find('.chat-card-strip').trigger('click')
    await nextTick()
    await nextTick()

    expect(state.loaded).toEqual(['/api/apps/task-card/ui/card.js'])
    expect(state.module!.mount).toHaveBeenCalledTimes(1)
    const [el, ctx] = vi.mocked(state.module!.mount).mock.calls[0] as [HTMLElement, any]
    expect(el).toBe(wrapper.find('.card-host-mount').element)
    expect(ctx.data).toEqual({ id: 42 })
    expect(ctx.card.action).toBe('scheduled-task')
    expect(ctx.card.brief).toBe('Task #42 created')
  })

  it('unmounts the module when collapsed', async () => {
    const cleanup = vi.fn()
    state.module = { mount: vi.fn(() => cleanup) }
    const wrapper = mountCard()
    await wrapper.find('.chat-card-strip').trigger('click')
    await nextTick()
    await nextTick()
    await wrapper.find('.chat-card-strip').trigger('click')
    expect(cleanup).toHaveBeenCalledTimes(1)
  })

  it('degrades to the stored text when no app declares the tag', () => {
    state.spec = null
    const wrapper = mountCard()
    expect(wrapper.find('.card-host-plain').text()).toBe('Task #42 created')
    expect(state.loaded).toEqual([])
  })

  it('degrades to the stored text when the module fails', async () => {
    state.module = null
    const wrapper = mountCard()
    await wrapper.find('.chat-card-strip').trigger('click')
    await nextTick()
    await nextTick()
    expect(wrapper.find('.card-host-state').text()).toBe('Task #42 created')
  })

  it('shows only the stored text in a read-only host', () => {
    const wrapper = mountCard({}, true)
    expect(wrapper.find('.card-host-plain').text()).toBe('Task #42 created')
    expect(wrapper.find('.chat-card-strip').exists()).toBe(false)
    expect(state.loaded).toEqual([])
  })

  it('hides a card the server already recorded as dismissed', async () => {
    state.decisions = { 'card-1': { cardId: 'card-1', action: 'scheduled-task', phase: 'dismissed' } }
    const wrapper = mountCard()
    await nextTick()
    await nextTick()
    expect(wrapper.find('.chat-card-strip').exists()).toBe(false)
  })

  it('records a dismissal and hides the card', async () => {
    const fetchMock = vi.fn().mockResolvedValue({ ok: true, status: 200 })
    vi.stubGlobal('fetch', fetchMock)
    const wrapper = mountCard()
    await wrapper.find('.card-host-dismiss').trigger('click')
    await nextTick()

    expect(fetchMock).toHaveBeenCalledWith(
      '/api/cards/act',
      expect.objectContaining({ method: 'POST', credentials: 'same-origin' }),
    )
    expect(wrapper.find('.chat-card-strip').exists()).toBe(false)
  })

  it('turns the host open action into task-card-click', async () => {
    let captured: any
    state.module = {
      mount: (_el, ctx) => {
        captured = ctx
        return undefined
      },
    }
    const wrapper = mountCard()
    await wrapper.find('.chat-card-strip').trigger('click')
    await nextTick()
    await nextTick()

    captured.host.open({ tab: 'tasks', id: 42 })
    expect(wrapper.emitted('task-card-click')?.[0]).toEqual(['42'])
  })

  it('reads card data through the app invoke endpoint', async () => {
    let captured: any
    state.module = {
      mount: (_el, ctx) => {
        captured = ctx
        return undefined
      },
    }
    const fetchMock = vi.fn().mockResolvedValue({
      ok: true,
      status: 200,
      text: () => Promise.resolve('{"id":42,"name":"Nightly"}'),
    })
    vi.stubGlobal('fetch', fetchMock)

    const wrapper = mountCard()
    await wrapper.find('.chat-card-strip').trigger('click')
    await nextTick()
    await nextTick()

    const task = await captured.host.readCard()
    expect(task).toEqual({ id: 42, name: 'Nightly' })
    expect(fetchMock).toHaveBeenCalledWith(
      '/api/apps/task-card/invoke',
      expect.objectContaining({ method: 'POST', credentials: 'same-origin' }),
    )
  })
})
