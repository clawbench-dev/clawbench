import { describe, expect, it, vi, beforeEach } from 'vitest'
import { mount } from '@vue/test-utils'
import { createI18n } from 'vue-i18n'

vi.mock('@/composables/useHostApps', () => ({
  hostAppURL: (app: { id: string }) => `/api/apps/${app.id}/ui/`,
  isHostAppOpenable: () => true,
  startHostApp: vi.fn(async () => ({ runtime: null, error: null })),
}))

import HostAppFrame from '../HostAppFrame.vue'
import { UI_SCALE_EVENT } from '@/utils/uiScale'

const i18n = createI18n({
  legacy: false,
  locale: 'zh',
  missing: (_l: string, key: string) => key,
  messages: { zh: { hostApps: {} } },
})

/**
 * 宿主环境的传递方式。
 *
 * 以前是"父页面 postMessage 给 iframe"。同页渲染之后没有第二个窗口了，
 * 平台把接收入口挂在 `window.clawbench.__hostSetContext` 上，宿主直接调它。
 * 这组测试钉住的是**这条新路径**——以及它仍然在主题/缩放变化后重新推送。
 */

/** 装一个假的 SDK 接收入口，记录宿主推过来的上下文。 */
function fakeSdk() {
  const contexts: Record<string, unknown>[] = []
  ;(window as unknown as { clawbench?: unknown }).clawbench = {
    __hostSetContext: (ctx: Record<string, unknown>) => contexts.push(ctx),
    __hostDataChanged: () => {},
  }
  return contexts
}

function mountFrame() {
  return mount(HostAppFrame, {
    props: {
      app: {
        id: 'demo',
        name: 'Demo',
        kind: 'hosted',
        runtime: { appId: 'demo', state: 'running' },
        capabilities: [],
      } as never,
      active: true,
    },
    global: { plugins: [i18n] },
  })
}

async function flush() {
  await new Promise((r) => setTimeout(r, 0))
}

describe('HostAppFrame 宿主环境', () => {
  beforeEach(() => {
    document.documentElement.dataset.theme = 'light'
    document.documentElement.dataset.themeBase = 'light'
    document.documentElement.style.setProperty('--ui-scale', '1')
    vi.stubGlobal('fetch', vi.fn(async () => new Response('<p>app</p>', { status: 200 })))
  })

  it('页面挂载后把主题/语言/缩放推给页面', async () => {
    const contexts = fakeSdk()
    const wrapper = mountFrame()
    await flush()

    expect(contexts.length).toBeGreaterThan(0)
    expect(contexts[contexts.length - 1]).toEqual(
      expect.objectContaining({ locale: 'zh', uiScale: 1, themeBase: 'light' }),
    )
    wrapper.unmount()
  })

  it('主题变化后重新推送，并带上深/浅分类', async () => {
    const contexts = fakeSdk()
    const wrapper = mountFrame()
    await flush()

    window.dispatchEvent(new CustomEvent('clawbench-theme-change', { detail: 'dracula' }))
    await flush()

    expect(contexts[contexts.length - 1]).toEqual(
      expect.objectContaining({ theme: 'dracula', themeBase: 'dark' }),
    )
    wrapper.unmount()
  })

  it('界面缩放变化后重新推送', async () => {
    const contexts = fakeSdk()
    const wrapper = mountFrame()
    await flush()

    document.documentElement.style.setProperty('--ui-scale', '1.25')
    window.dispatchEvent(new CustomEvent(UI_SCALE_EVENT, { detail: { scale: 1.25 } }))
    await flush()

    expect(contexts[contexts.length - 1]).toEqual(expect.objectContaining({ uiScale: 1.25 }))
    wrapper.unmount()
  })

  it('拿不到 SDK 接收入口时不崩（页面还没执行时就是这个状态）', async () => {
    delete (window as unknown as { clawbench?: unknown }).clawbench
    const wrapper = mountFrame()
    await flush()
    // 只要组件活着、没抛错，就算过。
    expect(wrapper.exists()).toBe(true)
    wrapper.unmount()
  })
})
