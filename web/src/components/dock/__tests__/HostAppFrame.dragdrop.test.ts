import { describe, it, expect, vi } from 'vitest'
import { mount } from '@vue/test-utils'
import { createI18n } from 'vue-i18n'

vi.mock('@/composables/useHostApps', () => ({
  hostAppURL: (id: string) => `/api/apps/${id}/ui/`,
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
 * 这里验的是"接住 → 解析 → 派发"这一跳，以及**不认的格式不拦**（否则会把外层
 * 落点的判定搞乱）。
 */
function fakeDataTransfer(entries: Record<string, string>) {
  return {
    types: Object.keys(entries),
    getData: (type: string) => entries[type] ?? '',
    dropEffect: 'none',
  } as unknown as DataTransfer
}

function mountFrame() {
  const i18n = createI18n({
    legacy: false,
    locale: 'zh',
    missing: (_l: string, key: string) => key,
    messages: { zh: { hostApps: {} } },
  })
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

describe('HostAppFrame 拖拽落点', () => {
  it('接住应用拖出的附件并派发事件', async () => {
    const wrapper = mountFrame()
    const seen: unknown[] = []
    const listener = (ev: Event) => seen.push((ev as CustomEvent).detail)
    window.addEventListener('clawbench-host-app-drop', listener)

    const dt = fakeDataTransfer({
      [ATTACH_DRAG_MIME]: JSON.stringify({ path: '/proj/a.md', isDir: false }),
    })
    const drop = new Event('drop', { bubbles: true, cancelable: true }) as DragEvent
    Object.defineProperty(drop, 'dataTransfer', { value: dt })
    wrapper.element.dispatchEvent(drop)

    expect(seen).toHaveLength(1)
    const detail = seen[0] as { appId: string; attach?: { path: string } }
    expect(detail.appId).toBe('demo')
    expect(detail.attach?.path).toBe('/proj/a.md')
    window.removeEventListener('clawbench-host-app-drop', listener)
  })

  it('接住应用拖出的引用并派发事件', () => {
    const wrapper = mountFrame()
    const seen: unknown[] = []
    const listener = (ev: Event) => seen.push((ev as CustomEvent).detail)
    window.addEventListener('clawbench-host-app-drop', listener)

    const dt = fakeDataTransfer({
      [QUOTE_DRAG_MIME]: JSON.stringify({ filePath: 'a.md', label: 'A' }),
    })
    const drop = new Event('drop', { bubbles: true, cancelable: true }) as DragEvent
    Object.defineProperty(drop, 'dataTransfer', { value: dt })
    wrapper.element.dispatchEvent(drop)

    expect(seen).toHaveLength(1)
    const detail = seen[0] as { quote?: { filePath: string } }
    expect(detail.quote?.filePath).toBe('a.md')
    window.removeEventListener('clawbench-host-app-drop', listener)
  })

  it('不认的格式不拦、不派发', () => {
    const wrapper = mountFrame()
    const seen: unknown[] = []
    const listener = (ev: Event) => seen.push((ev as CustomEvent).detail)
    window.addEventListener('clawbench-host-app-drop', listener)

    const dt = fakeDataTransfer({ 'text/plain': 'hello' })
    const over = new Event('dragover', { bubbles: true, cancelable: true }) as DragEvent
    Object.defineProperty(over, 'dataTransfer', { value: dt })
    wrapper.element.dispatchEvent(over)

    // 没有 preventDefault：外层的落点仍然可以处理这次拖拽。
    expect(over.defaultPrevented).toBe(false)
    expect(seen).toHaveLength(0)
    window.removeEventListener('clawbench-host-app-drop', listener)
  })
})
