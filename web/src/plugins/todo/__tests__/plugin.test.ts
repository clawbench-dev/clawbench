import { beforeEach, describe, expect, it, vi } from 'vitest'

/**
 * 待办页签插件的接线：左栏页签 + 当前项目未完成数角标 + 深链跳转。
 *
 * 深链那一段的失败方式是静默的：`switchTab` 对隐藏/被功能开关挡住的页签直接
 * 返回，用户点了引用卡上的「跳转到来源」什么都没发生。所以这里钉住：
 * 被挡住时给提示、没被挡住时先 park 待展开的那条再切页签并广播焦点事件。
 */
const { toastShow, loadTodos, loadOpenCount, parkTodoFocus } = vi.hoisted(() => ({
  toastShow: vi.fn(),
  loadTodos: vi.fn(),
  loadOpenCount: vi.fn(),
  parkTodoFocus: vi.fn(),
}))
vi.mock('@/composables/useToast', () => ({ useToast: () => ({ show: toastShow }) }))
vi.mock('@/composables/useTodos', async (importOriginal) => {
  const actual = await importOriginal<typeof import('@/composables/useTodos')>()
  return {
    ...actual,
    parkTodoFocus: (...args: unknown[]) => parkTodoFocus(...args),
    useTodos: () => ({ loadTodos, loadOpenCount }),
  }
})

vi.mock('@/i18n', async (importOriginal) => {
  const actual = await importOriginal<typeof import('@/i18n')>()
  return { ...actual, default: { global: { t: (k: string) => k } } }
})

import plugin from '../plugin'
import { store } from '@/stores/app'

// 预热一次面板模块的转换：冷启动时首条 `await import()` 可能超过 5s 的用例超时
// （整个文件一起跑时实测 5.0s+，单独跑却通过）。预热发生在测试/钩子的超时窗口
// 之外，用例里那次 import 命中模块缓存，稳定通过。
await import('@/components/todo/TodoPanel.vue')

type Handler = (detail: unknown, ctx: Record<string, unknown>) => void

function handler(): Handler {
  const link = (plugin.deeplinks ?? []).find((d) => d.event === 'clawbench-open-todo')
  expect(link).toBeDefined()
  return link!.handler as Handler
}

beforeEach(() => {
  toastShow.mockClear()
  loadTodos.mockClear()
  loadOpenCount.mockClear()
  parkTodoFocus.mockClear()
  store.state.projectRoot = ''
})

describe('todo 插件清单', () => {
  it('声明了左栏页签与角标所需的字段', () => {
    expect(plugin.id).toBe('todo')
    expect(plugin.closable).toBe(true)
    expect(plugin.feature).toBe('todo.enabled')
    expect(plugin.settingsCategory).toBe('todo')
    expect(plugin.badge()).toEqual({ count: store.state.todoOpenCount })
  })

  it('角标数字跟着 store 里的未完成数走', () => {
    store.state.todoOpenCount = 7
    expect(plugin.badge()).toEqual({ count: 7 })
  })

  it('面板懒加载入口真的能载入', async () => {
    const mod = await plugin.panel.load()
    expect(mod).toBeTruthy()
  })

  it('进入页签时拉一次列表', () => {
    plugin.onEnter()
    expect(loadTodos).toHaveBeenCalledTimes(1)
  })

  it('后台任务启动时拉一次角标，项目切换时重拉，停掉后不再跟随', () => {
    const stop = plugin.startBackground()
    expect(loadOpenCount).toHaveBeenCalledTimes(1)
    store.state.projectRoot = '/proj-a'
    return Promise.resolve()
      .then(() => {
        expect(loadOpenCount).toHaveBeenCalledTimes(2)
        stop()
        store.state.projectRoot = '/proj-b'
      })
      .then(() => {
        expect(loadOpenCount).toHaveBeenCalledTimes(2)
      })
  })
})

describe('todo 深链', () => {
  it('页签被挡住时只提示、不切页签也不 park', () => {
    const switchTab = vi.fn()
    handler()({ todoId: 5 }, { switchTab, tabBlocked: () => true })

    expect(toastShow).toHaveBeenCalledTimes(1)
    expect(toastShow.mock.calls[0][0]).toBe('todo.tabHidden')
    expect(switchTab).not.toHaveBeenCalled()
    expect(parkTodoFocus).not.toHaveBeenCalled()
  })

  it('页签可达时先 park 目标再切页签并广播焦点事件', () => {
    const switchTab = vi.fn()
    const events: string[] = []
    const onEvent = (e: Event) => events.push((e as CustomEvent).type)
    window.addEventListener('clawbench-todo-focus', onEvent)
    try {
      handler()({ todoId: 42 }, { switchTab, tabBlocked: () => false })
    } finally {
      window.removeEventListener('clawbench-todo-focus', onEvent)
    }

    expect(parkTodoFocus).toHaveBeenCalledWith(42)
    expect(switchTab).toHaveBeenCalledWith('todo')
    expect(events).toEqual(['clawbench-todo-focus'])
    expect(toastShow).not.toHaveBeenCalled()
  })

  it('没有合法 id 时照样切页签但不 park、不广播', () => {
    const switchTab = vi.fn()
    const listener = vi.fn()
    window.addEventListener('clawbench-todo-focus', listener)
    try {
      handler()({ todoId: 'not-a-number' }, { switchTab, tabBlocked: () => false })
    } finally {
      window.removeEventListener('clawbench-todo-focus', listener)
    }

    expect(switchTab).toHaveBeenCalledWith('todo')
    expect(parkTodoFocus).not.toHaveBeenCalled()
    expect(listener).not.toHaveBeenCalled()
  })

  it('detail 缺失时也不崩', () => {
    const switchTab = vi.fn()
    expect(() => handler()(undefined, { switchTab, tabBlocked: () => false })).not.toThrow()
    expect(switchTab).toHaveBeenCalledWith('todo')
  })
})
