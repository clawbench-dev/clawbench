import { describe, it, expect, vi } from 'vitest'
import { mount } from '@vue/test-utils'
import { createI18n } from 'vue-i18n'

vi.mock('@/composables/useHostApps', () => ({
  hostAppURL: (app: { id: string; kind: string }) => app.kind === 'frontend' ? `/api/apps/${app.id}/ui/` : `/api/apps/${app.id}/`,
  isHostAppOpenable: () => true,
  startHostApp: vi.fn(),
}))

import HostAppFrame from '../HostAppFrame.vue'
import { ATTACH_DRAG_MIME } from '@/utils/attachDrag'
import { QUOTE_DRAG_MIME } from '@/utils/quoteDrag'

/**
 * 应用没法自己往聊天区拖东西：它的 drop 事件发生在 iframe 边界内部，外面收不到。
 * 所以由容器接住、解析、再派发一个事件给 App.vue。
 *
 * 这里验的是"接住 → 解析 → 派发"这一跳，以及三件容易写错的事：
 *   - 不认的格式不拦（否则会把外层落点的判定搞乱）；
 *   - 一次拖拽同时带两种 MIME 时**引用优先**（附件会把引用标签当路径 → 发送 404）；
 *   - 附件要展开成聊天区认的目标列表，行范围不能丢。
 */
function fakeDataTransfer(entries: Record<string, string>) {
  return {
    types: Object.keys(entries),
    getData: (type: string) => entries[type] ?? '',
    dropEffect: 'none',
  } as unknown as DataTransfer
}

/**
 * 共用一个 i18n 实例。
 *
 * 每条用例现建一个，`app.use(i18n)` 会启一个从不结束的 devtools promise，
 * 套件结束时被 `detectAsyncLeaks` 记成泄漏（"PROMISE leaking"）。实例是只读的
 * （组件只调 `t()`），共享没有任何副作用。
 */
const i18n = createI18n({
  legacy: false,
  locale: 'zh',
  missing: (_l: string, key: string) => key,
  messages: { zh: { hostApps: {} } },
})

function mountFrame() {
  return mount(HostAppFrame, {
    props: {
      app: {
        id: 'demo', name: 'Demo', kind: 'hosted',
        runtime: { appId: 'demo', state: 'running' },
        capabilities: [],
      } as never,
      active: true,
    },
    global: { plugins: [i18n] },
  })
}

interface DropDetail {
  appId: string
  attach?: { path: string; isDir: boolean; startLine?: number; endLine?: number }[] | null
  quote?: { filePath: string } | null
}

/** 挂一个一次性监听，收 drop 派发出来的事件。 */
function captureDrop(): { seen: DropDetail[]; stop: () => void } {
  const seen: DropDetail[] = []
  const listener = (ev: Event) => seen.push((ev as CustomEvent<DropDetail>).detail)
  window.addEventListener('clawbench-host-app-drop', listener)
  return { seen, stop: () => window.removeEventListener('clawbench-host-app-drop', listener) }
}

function dropEvent(dt: DataTransfer): DragEvent {
  const ev = new Event('drop', { bubbles: true, cancelable: true }) as DragEvent
  Object.defineProperty(ev, 'dataTransfer', { value: dt })
  return ev
}

describe('HostAppFrame 拖拽落点', () => {
  it('接住应用拖出的附件，展开成目标列表', () => {
    const wrapper = mountFrame()
    const { seen, stop } = captureDrop()

    const dt = fakeDataTransfer({
      [ATTACH_DRAG_MIME]: JSON.stringify({ path: '/proj/a.md', isDir: false }),
    })
    wrapper.element.dispatchEvent(dropEvent(dt))

    expect(seen).toHaveLength(1)
    expect(seen[0].appId).toBe('demo')
    expect(seen[0].attach).toEqual([{ path: '/proj/a.md', isDir: false }])
    expect(seen[0].quote).toBeNull()
    stop()
    wrapper.unmount()
  })

  it('单挑带行范围的附件时保留范围', () => {
    const wrapper = mountFrame()
    const { seen, stop } = captureDrop()

    const dt = fakeDataTransfer({
      [ATTACH_DRAG_MIME]: JSON.stringify({ path: '/proj/d.md', isDir: false, startLine: 3, endLine: 9 }),
    })
    wrapper.element.dispatchEvent(dropEvent(dt))

    expect(seen[0].attach).toEqual([{ path: '/proj/d.md', isDir: false, startLine: 3, endLine: 9 }])
    stop()
    wrapper.unmount()
  })

  it('多选的附件逐项展开', () => {
    const wrapper = mountFrame()
    const { seen, stop } = captureDrop()

    const dt = fakeDataTransfer({
      [ATTACH_DRAG_MIME]: JSON.stringify({
        path: '/proj/a', isDir: false,
        entries: [{ path: '/proj/a', isDir: false }, { path: '/proj/b', isDir: true }],
      }),
    })
    wrapper.element.dispatchEvent(dropEvent(dt))

    expect(seen[0].attach).toEqual([
      { path: '/proj/a', isDir: false },
      { path: '/proj/b', isDir: true },
    ])
    stop()
    wrapper.unmount()
  })

  it('接住应用拖出的引用并派发事件', () => {
    const wrapper = mountFrame()
    const { seen, stop } = captureDrop()

    const dt = fakeDataTransfer({
      [QUOTE_DRAG_MIME]: JSON.stringify({ filePath: 'a.md', label: 'A' }),
    })
    wrapper.element.dispatchEvent(dropEvent(dt))

    expect(seen).toHaveLength(1)
    expect(seen[0].quote?.filePath).toBe('a.md')
    expect(seen[0].attach).toBeNull()
    stop()
    wrapper.unmount()
  })

  it('两种 MIME 同时存在时引用优先，附件一律不派发', () => {
    const wrapper = mountFrame()
    const { seen, stop } = captureDrop()

    // 引用载荷的 filePath 是"标签"不是路径：当成附件去发就会 404。
    const dt = fakeDataTransfer({
      [QUOTE_DRAG_MIME]: JSON.stringify({ filePath: 'a1b2c3d 修了导出', label: 'commit' }),
      [ATTACH_DRAG_MIME]: JSON.stringify({ path: '/proj/real.md', isDir: false }),
    })
    wrapper.element.dispatchEvent(dropEvent(dt))

    expect(seen).toHaveLength(1)
    expect(seen[0].attach).toBeNull()
    expect(seen[0].quote?.filePath).toBe('a1b2c3d 修了导出')
    stop()
    wrapper.unmount()
  })

  it('不认的格式不拦、不派发', () => {
    const wrapper = mountFrame()
    const { seen, stop } = captureDrop()

    const dt = fakeDataTransfer({ 'text/plain': 'hello' })
    const over = new Event('dragover', { bubbles: true, cancelable: true }) as DragEvent
    Object.defineProperty(over, 'dataTransfer', { value: dt })
    wrapper.element.dispatchEvent(over)

    // 没有 preventDefault：外层的落点仍然可以处理这次拖拽。
    expect(over.defaultPrevented).toBe(false)

    const drop = dropEvent(dt)
    wrapper.element.dispatchEvent(drop)
    expect(drop.defaultPrevented).toBe(false)
    expect(seen).toHaveLength(0)
    stop()
    wrapper.unmount()
  })

  it('认得的格式在 dragover 时被接下并显示为复制', () => {
    const wrapper = mountFrame()
    const dt = fakeDataTransfer({
      [ATTACH_DRAG_MIME]: JSON.stringify({ path: '/proj/a.md', isDir: false }),
    })
    const over = new Event('dragover', { bubbles: true, cancelable: true }) as DragEvent
    Object.defineProperty(over, 'dataTransfer', { value: dt })
    wrapper.element.dispatchEvent(over)

    expect(over.defaultPrevented).toBe(true)
    expect(dt.dropEffect).toBe('copy')
    wrapper.unmount()
  })

  it('畸形载荷不抛异常，也不派发', () => {
    const wrapper = mountFrame()
    const { seen, stop } = captureDrop()

    const dt = fakeDataTransfer({ [ATTACH_DRAG_MIME]: '{not json' })
    expect(() => wrapper.element.dispatchEvent(dropEvent(dt))).not.toThrow()
    expect(seen).toHaveLength(0)
    stop()
    wrapper.unmount()
  })
})
