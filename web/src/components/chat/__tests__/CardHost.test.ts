import { afterEach, describe, expect, it, vi, beforeEach } from 'vitest'
import { flushPromises, mount } from '@vue/test-utils'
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
import { appDataScope, dataRevision, resetDataRevisionForTest } from '@/composables/useDataRevision'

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
    state.spec = { tag: 'scheduled-task', app: 'task-card', title: 'Scheduled task', entry: 'card.js', dataSource: 'task' }
    state.module = { mount: vi.fn(() => vi.fn()) }
    state.loaded = []
    state.decisions = {}
  })

  afterEach(() => {
    vi.unstubAllGlobals()
  })

  it('is expanded by default and mounts the module', async () => {
    const wrapper = mountCard()
    await flushPromises()

    expect(wrapper.find('.chat-card-strip').attributes('aria-expanded')).toBe('true')
    expect(state.loaded).toEqual(['/api/apps/task-card/ui/card.js'])
    expect(state.module!.mount).toHaveBeenCalledTimes(1)
    const [el, ctx] = vi.mocked(state.module!.mount).mock.calls[0] as [HTMLElement, any]
    expect(el).toBe(wrapper.find('.card-host-mount').element)
    expect(ctx.data).toEqual({ id: 42 })
    expect(ctx.card.action).toBe('scheduled-task')
    expect(ctx.card.brief).toBe('Task #42 created')
  })

  it('unmounts the module when collapsed and remounts when expanded', async () => {
    const cleanup = vi.fn()
    state.module = { mount: vi.fn(() => cleanup) }
    const wrapper = mountCard()
    await flushPromises()

    await wrapper.find('.chat-card-strip').trigger('click')
    expect(cleanup).toHaveBeenCalledTimes(1)

    await wrapper.find('.chat-card-strip').trigger('click')
    await flushPromises()
    expect(state.module!.mount).toHaveBeenCalledTimes(2)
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
    await flushPromises()
    expect(wrapper.find('.card-host-state').text()).toBe('Task #42 created')
  })

  it('shows only the stored text in a read-only host', () => {
    const wrapper = mountCard({}, true)
    expect(wrapper.find('.card-host-plain').text()).toBe('Task #42 created')
    expect(wrapper.find('.chat-card-strip').exists()).toBe(false)
    expect(state.loaded).toEqual([])
  })

  it('reloads a task card when the task list changes', async () => {
    const wrapper = mountCard()
    await flushPromises()
    const before = vi.mocked(state.module!.mount).mock.calls.length

    window.dispatchEvent(new CustomEvent('clawbench-tasks-changed'))
    await flushPromises()
    expect(vi.mocked(state.module!.mount).mock.calls.length).toBeGreaterThan(before)
    wrapper.unmount()
  })

  it('has no dismiss control — a card can only be collapsed', async () => {
    const wrapper = mountCard()
    await flushPromises()
    expect(wrapper.find('.card-host-dismiss').exists()).toBe(false)
    expect(wrapper.find('.card-host-chevron').exists()).toBe(true)
  })

  it('reads a hosted card through its readPath', async () => {
    state.spec = {
      tag: 'scheduled-task', app: 'todo-app', kind: 'hosted',
      readPath: '/api/todos/{{id}}', entry: 'card.js',
    }
    let captured: any
    state.module = {
      mount: (_el, ctx) => { captured = ctx; return undefined },
    }
    const fetchMock = vi.fn().mockResolvedValue({
      ok: true,
      status: 200,
      text: () => Promise.resolve('{"id":42,"title":"Buy milk"}'),
    })
    vi.stubGlobal('fetch', fetchMock)
    mountCard()
    await flushPromises()

    const todo = await captured.host.readCard()
    expect(todo).toEqual({ id: 42, title: 'Buy milk' })
    expect(fetchMock).toHaveBeenCalledWith(
      '/api/apps/todo-app/api/todos/42',
      expect.objectContaining({ method: 'GET', credentials: 'same-origin' }),
    )
  })

  it('opens an app from a card', async () => {
    let captured: any
    state.module = {
      mount: (_el, ctx) => { captured = ctx; return undefined },
    }
    const wrapper = mountCard()
    await flushPromises()

    captured.host.open({ app: 'todo-app' })
    expect(wrapper.emitted('open-app')?.[0]).toEqual(['todo-app'])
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
    await flushPromises()

    captured.host.open({ tab: 'tasks', id: 42 })
    expect(wrapper.emitted('task-card-click')?.[0]).toEqual([42])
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
    await flushPromises()

    const task = await captured.host.readCard()
    expect(task).toEqual({ id: 42, name: 'Nightly' })
    expect(fetchMock).toHaveBeenCalledWith(
      '/api/apps/task-card/invoke',
      expect.objectContaining({ method: 'POST', credentials: 'same-origin' }),
    )
  })

  it('reads a hosted card through its readPath', async () => {
    state.spec = {
      tag: 'scheduled-task', app: 'todo-app', kind: 'hosted',
      readPath: '/api/todos/{{id}}', entry: 'card.js',
    }
    let captured: any
    state.module = {
      mount: (_el, ctx) => { captured = ctx; return undefined },
    }
    const fetchMock = vi.fn().mockResolvedValue({
      ok: true,
      status: 200,
      text: () => Promise.resolve('{"id":42,"title":"Buy milk"}'),
    })
    vi.stubGlobal('fetch', fetchMock)
    mountCard()
    await flushPromises()

    const todo = await captured.host.readCard()
    expect(todo).toEqual({ id: 42, title: 'Buy milk' })
    expect(fetchMock).toHaveBeenCalledWith(
      '/api/apps/todo-app/api/todos/42',
      expect.objectContaining({ method: 'GET', credentials: 'same-origin' }),
    )
  })

  it('opens an app from a card', async () => {
    let captured: any
    state.module = {
      mount: (_el, ctx) => { captured = ctx; return undefined },
    }
    const wrapper = mountCard()
    await flushPromises()

    captured.host.open({ app: 'todo-app' })
    expect(wrapper.emitted('open-app')?.[0]).toEqual(['todo-app'])
  })
})

describe('CardHost 数据变化', () => {
  it('卡片改过数据后让同一应用的其它视图刷新', async () => {
    state.spec = { tag: 'todo', app: 'todo-app', kind: 'hosted', readPath: '/api/todos/{{id}}', entry: 'card.js' }
    let captured: any
    state.module = { mount: (_el, ctx) => { captured = ctx; return undefined } }
    resetDataRevisionForTest()

    mountCard()
    await flushPromises()

    captured.host.dataChanged()

    expect(dataRevision(appDataScope('todo-app'))).toBe(1)
    // 别的应用不该被带上。
    expect(dataRevision(appDataScope('other-app'))).toBe(0)
  })
})

describe('CardHost 数据变化', () => {
  it('卡片改过数据后让同一应用的其它视图刷新', async () => {
    state.spec = { tag: 'todo', app: 'todo-app', kind: 'hosted', readPath: '/api/todos/{{id}}', entry: 'card.js' }
    let captured: any
    state.module = { mount: (_el, ctx) => { captured = ctx; return undefined } }
    resetDataRevisionForTest()

    mountCard()
    await flushPromises()

    captured.host.dataChanged()

    expect(dataRevision(appDataScope('todo-app'))).toBe(1)
    // 别的应用不该被带上。
    expect(dataRevision(appDataScope('other-app'))).toBe(0)
  })
})
