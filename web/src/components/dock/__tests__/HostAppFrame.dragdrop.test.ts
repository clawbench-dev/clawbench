import { describe, it, expect, vi, beforeEach, afterEach } from 'vitest'
import { mount } from '@vue/test-utils'
import { createI18n } from 'vue-i18n'

vi.mock('@/composables/useHostApps', () => ({
  hostAppURL: (app: { id: string; kind: string }) => app.kind === 'frontend' ? `/api/apps/${app.id}/ui/` : `/api/apps/${app.id}/`,
  isHostAppOpenable: () => true,
  startHostApp: vi.fn(),
}))

import HostAppFrame from '../HostAppFrame.vue'
import { ATTACH_DRAG_MIME } from '@/utils/attachDrag'
import { clearPendingItemDrag } from '@/utils/itemDrag'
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

/**
 * 条目（应用里拖出来的一条内容）。
 *
 * 它多一条**备用通道**：载荷在 dragstart 时用 postMessage 交过来。原因是应用页面
 * 在 sandbox iframe 里（origin 是 opaque），对主页面来说属于跨源拖拽，浏览器可能
 * 不让主页面读自定义 MIME —— 实测中连 `dragover` 的 types 里都可能没有它，落点
 * 于是根本不 preventDefault，松手什么都不会发生。
 *
 * 这里钉的就是"dataTransfer 里认不出来，靠交接的那一份也能落"。
 */
describe('HostAppFrame 应用条目', () => {
  beforeEach(() => clearPendingItemDrag())

  const ITEM = {
    title: '把导出功能补上',
    subtitle: '待办 · 未完成',
    text: '待办 #12',
    images: ['.clawbench/uploads/' + 'a'.repeat(64) + '.png'],
  }

  /** 模拟应用在 dragstart 里发出的交接消息（只认自己那个 iframe 发来的）。 */
  function postDragItem(wrapper: ReturnType<typeof mountFrame>, item: unknown = ITEM) {
    const win = wrapper.find('iframe').element.contentWindow
    window.dispatchEvent(new MessageEvent('message', {
      data: { __clawbenchHostApp: 'dragItem', item },
      source: win,
    }))
  }

  function postDragItemEnd(wrapper: ReturnType<typeof mountFrame>) {
    const win = wrapper.find('iframe').element.contentWindow
    window.dispatchEvent(new MessageEvent('message', {
      data: { __clawbenchHostApp: 'dragItemEnd' },
      source: win,
    }))
  }

  it('dataTransfer 里认不出来时，用交接的那一份落成一条条目', () => {
    const wrapper = mountFrame()
    const { seen, stop } = captureDrop()

    postDragItem(wrapper)
    // 关键：types 里没有我们的 MIME，这正是跨源拖拽时的真实样子。
    const dt = fakeDataTransfer({ 'text/plain': '把导出功能补上' })
    const drop = dropEvent(dt)
    wrapper.element.dispatchEvent(drop)

    expect(drop.defaultPrevented).toBe(true)
    expect(seen).toHaveLength(1)
    expect(seen[0].item).toMatchObject({ kind: 'item', title: '把导出功能补上' })
    expect(seen[0].attach).toBeNull()
    stop()
    wrapper.unmount()
  })

  it('交接过来的条目在 dragover 时就被接下（否则浏览器不给 drop）', () => {
    const wrapper = mountFrame()
    postDragItem(wrapper)

    const dt = fakeDataTransfer({ 'text/plain': 'x' })
    const over = new Event('dragover', { bubbles: true, cancelable: true }) as DragEvent
    Object.defineProperty(over, 'dataTransfer', { value: dt })
    wrapper.element.dispatchEvent(over)

    expect(over.defaultPrevented).toBe(true)
    wrapper.unmount()
  })

  it('应用说拖拽结束时，这份载荷不再被使用', () => {
    const wrapper = mountFrame()
    const { seen, stop } = captureDrop()

    postDragItem(wrapper)
    postDragItemEnd(wrapper)

    const drop = dropEvent(fakeDataTransfer({ 'text/plain': 'x' }))
    wrapper.element.dispatchEvent(drop)
    expect(seen).toHaveLength(0)
    stop()
    wrapper.unmount()
  })

  it('交接的载荷同样要过校验：图片只能是平台上传', () => {
    const wrapper = mountFrame()
    const { seen, stop } = captureDrop()

    // 只有一张项目里的图、没有别的字段 → 校验后为空，不派发。
    postDragItem(wrapper, { images: ['src/secret.png'] })

    const drop = dropEvent(fakeDataTransfer({ 'text/plain': 'x' }))
    wrapper.element.dispatchEvent(drop)
    expect(seen).toHaveLength(0)
    stop()
    wrapper.unmount()
  })

  it('一次落点只消费一份载荷：第二次拖拽不会沿用上一次', () => {
    const wrapper = mountFrame()
    const { seen, stop } = captureDrop()

    postDragItem(wrapper)
    wrapper.element.dispatchEvent(dropEvent(fakeDataTransfer({ 'text/plain': 'x' })))
    expect(seen).toHaveLength(1)

    // 应用没有重新交接，就直接再落一次：不该再派发。
    wrapper.element.dispatchEvent(dropEvent(fakeDataTransfer({ 'text/plain': 'x' })))
    expect(seen).toHaveLength(1)
    stop()
    wrapper.unmount()
  })
})

/**
 * 指针拖拽：应用页用指针事件驱动"拖到聊天区"。
 *
 * 为什么不是 HTML5 拖拽：应用页在沙箱 iframe 里（origin 是 opaque），对主界面
 * 来说是跨源文档，浏览器**根本不把拖拽事件投递给父页面**——实测同源 iframe 父
 * 页面能收到 dragenter/dragover，沙箱 iframe 一个都收不到。所以坐标由应用报
 * 上来（iframe 内的 clientX/clientY），容器换算成页面坐标再广播给界面判定落点。
 */
describe('HostAppFrame 指针拖拽', () => {
  const EVENT = 'clawbench-item-pointer-drag'
  const ITEM = {
    title: '把导出功能补上',
    subtitle: '待办 · 未完成',
    images: ['.clawbench/uploads/' + 'a'.repeat(64) + '.png'],
  }

  // 每条用例自己挂的组件在这里统一卸载：断言中途失败时手动 unmount 会被跳过，
  // 留下的 window 监听器会让后一条用例收到重复事件（表现是 seen 长度 2、3、4…）。
  const mounted: { unmount: () => void }[] = []
  function mountTracked() {
    const wrapper = mountFrame()
    mounted.push(wrapper)
    return wrapper
  }
  afterEach(() => {
    while (mounted.length) mounted.pop()?.unmount()
  })

  function post(wrapper: ReturnType<typeof mountFrame>, data: Record<string, unknown>) {
    window.dispatchEvent(new MessageEvent('message', {
      data: { __clawbenchHostApp: data.kind, item: data.item, x: data.x, y: data.y },
      source: wrapper.find('iframe').element.contentWindow,
    }))
  }

  function capture(): { seen: unknown[]; stop: () => void } {
    const seen: unknown[] = []
    const l = (ev: Event) => seen.push((ev as CustomEvent).detail)
    window.addEventListener(EVENT, l as EventListener)
    return { seen, stop: () => window.removeEventListener(EVENT, l as EventListener) }
  }

  it('开始拖拽时显示跟手标签', async () => {
    const wrapper = mountTracked()
    post(wrapper, { kind: 'itemDragStart', item: ITEM, x: 10, y: 20 })
    await wrapper.vm.$nextTick()

    const ghost = wrapper.find('.host-app-drag-ghost')
    expect(ghost.exists()).toBe(true)
    expect(ghost.text()).toContain('把导出功能补上')
  })

  it('移动时广播页面坐标，界面据此判断落点', async () => {
    const wrapper = mountTracked()
    const { seen, stop } = capture()
    post(wrapper, { kind: 'itemDragStart', item: ITEM, x: 10, y: 20 })
    post(wrapper, { kind: 'itemDragMove', x: 30, y: 40 })
    await wrapper.vm.$nextTick()

    expect(seen).toHaveLength(1)
    expect(seen[0]).toMatchObject({ phase: 'move' })
    // jsdom 里 iframe 的 rect 是 0，页面坐标即应用报上来的坐标。
    expect(typeof (seen[0] as { x: unknown }).x).toBe('number')
    expect(typeof (seen[0] as { y: unknown }).y).toBe('number')
    stop()
  })

  it('松手时把条目一起交给界面，标签收掉', async () => {
    const wrapper = mountTracked()
    const { seen, stop } = capture()
    post(wrapper, { kind: 'itemDragStart', item: ITEM, x: 10, y: 20 })
    post(wrapper, { kind: 'itemDragEnd', x: 30, y: 40 })
    await wrapper.vm.$nextTick()

    expect(seen).toHaveLength(1)
    const detail = seen[0] as { phase: string; item?: { kind?: string; title?: string } }
    expect(detail.phase).toBe('end')
    expect(detail.item).toMatchObject({ kind: 'item', title: '把导出功能补上' })
    expect(wrapper.find('.host-app-drag-ghost').exists()).toBe(false)
    stop()
  })

  it('取消时只广播取消，不带条目', async () => {
    const wrapper = mountTracked()
    const { seen, stop } = capture()
    post(wrapper, { kind: 'itemDragStart', item: ITEM, x: 10, y: 20 })
    post(wrapper, { kind: 'itemDragCancel', x: 30, y: 40 })
    await wrapper.vm.$nextTick()

    expect(seen).toHaveLength(1)
    expect((seen[0] as { phase: string }).phase).toBe('cancel')
    expect(wrapper.find('.host-app-drag-ghost').exists()).toBe(false)
    stop()
  })

  it('校验不过的载荷不开始拖拽：界面不该为落不了地的拖拽亮起提示', async () => {
    const wrapper = mountTracked()
    const { seen, stop } = capture()
    // 只有一张项目里的图，别的字段全空 —— 校验后为空。
    post(wrapper, { kind: 'itemDragStart', item: { images: ['src/secret.png'] }, x: 10, y: 20 })
    await wrapper.vm.$nextTick()

    expect(wrapper.find('.host-app-drag-ghost').exists()).toBe(false)
    expect(seen).toHaveLength(0)
    stop()
  })
})
