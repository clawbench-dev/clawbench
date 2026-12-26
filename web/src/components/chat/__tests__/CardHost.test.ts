import { afterEach, describe, expect, it, vi, beforeEach } from 'vitest'
import { flushPromises, mount } from '@vue/test-utils'
import { createI18n } from 'vue-i18n'
import { nextTick } from 'vue'

const state = vi.hoisted(() => ({
  spec: null as null | Record<string, unknown>,
  decl: null as null | { title: string; icon: string; presentation: string },
  module: null as null | { mount: (el: HTMLElement, ctx: any) => void | (() => void) },
  loaded: [] as string[],
  decisions: {} as Record<string, Record<string, unknown>>,
}))

vi.mock('@/utils/renderers', () => ({
  renderersEpoch: { value: 0 },
  renderersLoaded: () => true,
  loadRenderers: () => Promise.resolve(new Map()),
  getCardSpec: () => state.spec,
  resolveCardDecl: () => state.decl,
}))

vi.mock('@/utils/cardModule', () => ({
  loadCardModule: (url: string) => {
    state.loaded.push(url)
    return state.module ? Promise.resolve(state.module) : Promise.reject(new Error('no module'))
  },
}))

vi.mock('@/composables/useUiScale', () => ({
  useUiScale: () => ({ value: 1 }),
}))

import CardHost from '@/components/chat/CardHost.vue'
import { setWorkflowHandoffTargets } from '@/components/workflow/handoffTargets'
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
        name: 'todo',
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
    state.spec = { tag: 'todo', app: 'task-card', title: 'Scheduled task', entry: 'card.js', dataSource: 'task' }
    state.module = { mount: vi.fn(() => vi.fn()) }
    state.loaded = []
    state.decisions = {}
  })

  afterEach(() => {
    vi.unstubAllGlobals()
  })

  it('is always expanded and mounts the module right away', async () => {
    const wrapper = mountCard()
    await flushPromises()

    expect(wrapper.find('.card-host-mount').exists()).toBe(true)
    expect(state.loaded).toEqual(['/api/apps/task-card/ui/card.js'])
    expect(state.module!.mount).toHaveBeenCalledTimes(1)
    const [el, ctx] = vi.mocked(state.module!.mount).mock.calls[0] as [HTMLElement, any]
    expect(el).toBe(wrapper.find('.card-host-mount').element)
    expect(ctx.data).toEqual({ id: 42 })
    expect(ctx.card.action).toBe('todo')
    expect(ctx.card.brief).toBe('Task #42 created')
  })

  it('adds no shell of its own: the module draws the whole card', async () => {
    // A card module already ships its own border and title. Wrapping it in a
    // platform strip + card frame drew the same card twice, so the host is a
    // mount point and nothing else.
    const cleanup = vi.fn()
    state.module = { mount: vi.fn(() => cleanup) }
    const wrapper = mountCard()
    await flushPromises()

    expect(wrapper.find('.chat-card-strip').exists()).toBe(false)
    expect(wrapper.find('.chat-card-body').exists()).toBe(false)
    expect(wrapper.find('.card-host-chevron').exists()).toBe(false)
    // No platform frame around the mount point either.
    expect(wrapper.find('.card-host').classes()).not.toContain('chat-inline-card')
    expect(wrapper.find('.card-host').classes()).not.toContain('tool-detail')

    // Clicking the host must not unmount the module or drop it from the DOM.
    await wrapper.find('.card-host').trigger('click')
    await flushPromises()
    expect(cleanup).not.toHaveBeenCalled()
    expect(wrapper.find('.card-host-mount').exists()).toBe(true)
    expect(state.module!.mount).toHaveBeenCalledTimes(1)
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

  it('has no dismiss control, no fold control and no platform strip', async () => {
    const wrapper = mountCard()
    await flushPromises()
    expect(wrapper.find('.card-host-dismiss').exists()).toBe(false)
    expect(wrapper.find('.card-host-chevron').exists()).toBe(false)
    expect(wrapper.find('.chat-card-strip').exists()).toBe(false)
    expect(wrapper.find('.card-host-mount').exists()).toBe(true)
  })

  it('reads a hosted card through its readPath', async () => {
    state.spec = {
      tag: 'todo', app: 'todo-app', kind: 'hosted',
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
      tag: 'todo', app: 'todo-app', kind: 'hosted',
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

// ── 内置卡片：平台自己画的（没有应用目录、没有模块文件）──
describe('CardHost 内置卡片', () => {
  beforeEach(() => {
    state.spec = null
    state.module = null
    state.loaded = []
    state.decisions = {}
  })

  it('scheduled-task 的卡片即使清单里没有应用声明，也画成 TaskChatCard', async () => {
    const wrapper = mount(CardHost, {
      props: {
        block: { type: 'card', id: 'c1', name: 'scheduled-task', input: { id: 42 }, text: '已创建定时任务 #42' },
        sessionId: 's1',
        taskEntry: { taskId: 42, task: { id: 42, name: '每天备份', cronExpr: '0 9 * * *', status: 'active', runCount: 1, runningCount: 0, repeatMode: 'unlimited', maxRuns: 0 }, loading: false, deleted: false },
      },
      global: { plugins: [i18n], stubs: { Box: LucideStub, ChevronUp: LucideStub, ChevronDown: LucideStub, Clock: LucideStub } },
    })
    await flushPromises()
    await flushPromises()

    // 内置卡不走应用的模块加载：一个 HTTP 请求都不该发。
    expect(state.loaded).toEqual([])
    expect(wrapper.find('.scheduled-task-card').exists()).toBe(true)
    expect(wrapper.text()).toContain('每天备份')
    wrapper.unmount()
  })

  it('内置卡的点击冒成 task-card-click，带任务 id', async () => {
    const wrapper = mount(CardHost, {
      props: {
        block: { type: 'card', id: 'c1', name: 'scheduled-task', input: { id: 42 }, text: '已创建定时任务 #42' },
        sessionId: 's1',
        taskEntry: { taskId: 42, task: { id: 42, name: '每天备份', cronExpr: '0 9 * * *', status: 'active', runCount: 1, runningCount: 0, repeatMode: 'unlimited', maxRuns: 0 }, loading: false, deleted: false },
      },
      global: { plugins: [i18n], stubs: { Box: LucideStub, ChevronUp: LucideStub, ChevronDown: LucideStub, Clock: LucideStub } },
    })
    await flushPromises()
    await flushPromises()

    await wrapper.find('.scheduled-task-card').trigger('click')
    expect(wrapper.emitted('task-card-click')?.[0]).toEqual([42])
    wrapper.unmount()
  })

  it('分享页（readOnly）内置卡也只显示兜底文本', async () => {
    const wrapper = mount(CardHost, {
      props: {
        block: { type: 'card', id: 'c1', name: 'scheduled-task', input: { id: 42 }, text: '已创建定时任务 #42' },
        sessionId: 's1',
        readOnly: true,
      },
      global: { plugins: [i18n], stubs: { Box: LucideStub, ChevronUp: LucideStub, ChevronDown: LucideStub, Clock: LucideStub } },
    })
    await flushPromises()
    expect(wrapper.find('.card-host-plain').text()).toBe('已创建定时任务 #42')
    expect(wrapper.find('.scheduled-task-card').exists()).toBe(false)
  })

  it('交接卡的「查看下一步」把下一步的会话 id 冒成 open-session', async () => {
    // 这一步（节点会话 s-this）后面接一步：节点会话 s-next。
    setWorkflowHandoffTargets({
      id: 'r1', workflowId: 'wf', workflowName: '测试', projectId: 1, input: '', status: 'running',
      waitReason: '', trigger: 'manual', sessionId: 'run-sess', totalNodes: 2, doneNodes: 1, skippedNodes: 0,
      currentNode: 'n1', round: 0, error: '', startedAt: '', finishedAt: '',
      graph: {
        version: 1,
        nodes: [
          { id: 'n1', type: 'agent', name: '起草', x: 0, y: 0 },
          { id: 'n2', type: 'agent', name: '评审', x: 300, y: 0 },
        ],
        edges: [{ id: 'e1', from: 'n1', to: 'n2', condition: { type: 'none' } }],
      },
      nodes: [
        { id: 'x1', runId: 'r1', nodeId: 'n1', nodeName: '起草', nodeType: 'agent', agentId: 'ag', model: '', iteration: 0, attempt: 0, execSeq: 0, status: 'succeeded', sessionId: 's-this', messageId: 0, inputPrompt: '', output: '', error: '', startedAt: '2026-01-01T00:00:01Z', finishedAt: '' },
        { id: 'x2', runId: 'r1', nodeId: 'n2', nodeName: '评审', nodeType: 'agent', agentId: 'ag', model: '', iteration: 0, attempt: 0, execSeq: 0, status: 'succeeded', sessionId: 's-next', messageId: 0, inputPrompt: '', output: '', error: '', startedAt: '2026-01-01T00:00:02Z', finishedAt: '' },
      ],
    })
    const wrapper = mount(CardHost, {
      props: {
        block: { type: 'card', id: 'c1', name: 'handoff', input: { handoff: '给下一步' }, text: '已交接给下一步' },
        sessionId: 's-this',
      },
      global: { plugins: [i18n], stubs: { ArrowRight: LucideStub, CheckCircle2: LucideStub } },
    })
    await flushPromises()
    await flushPromises()

    const btn = wrapper.find('[data-action="workflow-handoff-open-session"]')
    expect(btn.exists()).toBe(true)
    // 下一步的名字（节点名）显示在卡上，不是边 id。
    expect(wrapper.text()).toContain('评审')
    await btn.trigger('click')
    expect(wrapper.emitted('open-session')?.[0]).toEqual(['s-next'])
    wrapper.unmount()
    setWorkflowHandoffTargets(null)
  })
})
