import { describe, expect, it, vi, beforeEach } from 'vitest'
import { mount } from '@vue/test-utils'
import { createI18n } from 'vue-i18n'

vi.mock('@/composables/useHostApps', () => ({
  hostAppURL: (app: { id: string }) => `/api/apps/${app.id}/ui/`,
  isHostAppOpenable: () => true,
  startHostApp: vi.fn(async () => ({ runtime: null, error: null })),
  loadHostApps: vi.fn(async () => {}),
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

/** 装一个假的 SDK 接收入口，记录宿主推过来的上下文。
 *
 * SDK 现在装在**应用自己那份 window 替身**上（`window.__clawbenchScopes.demo`），
 * 不是主界面的 window。挂载完成后往替身上塞一个假的 `clawbench`，宿主就能推。 */
function fakeSdk() {
  const contexts: Record<string, unknown>[] = []
  return {
    contexts,
    install() {
      const scopeWindow = (window as unknown as {
        __clawbenchScopes?: Record<string, { window: Record<string, unknown> }>
      }).__clawbenchScopes?.demo?.window
      if (!scopeWindow) throw new Error('app scope is not installed yet')
      scopeWindow.clawbench = {
        __hostSetContext: (ctx: Record<string, unknown>) => contexts.push(ctx),
        __hostDataChanged: () => {},
      }
    },
  }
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
  await new Promise<void>((r) => { let n = 0; const step = () => (++n >= 30 ? r() : queueMicrotask(step)); queueMicrotask(step) })
}

describe('HostAppFrame 宿主环境', () => {
  beforeEach(() => {
    document.documentElement.dataset.theme = 'light'
    document.documentElement.dataset.themeBase = 'light'
    document.documentElement.style.setProperty('--ui-scale', '1')
    vi.stubGlobal('fetch', vi.fn(async () => new Response('<p>app</p>', { status: 200 })))
  })

  it('页面把 SDK 装上来之后，宿主把主题/语言/缩放推给它', async () => {
    // 页面脚本一装上 `window.clawbench`，宿主就补推一次环境——否则外链脚本
    // 跑得比挂载晚的那些应用，主题和语言会停在默认值上。
    const sdk = fakeSdk()
    const wrapper = mountFrame()
    await flush()

    sdk.install()
    await flush()

    expect(sdk.contexts.length).toBeGreaterThan(0)
    expect(sdk.contexts[sdk.contexts.length - 1]).toEqual(
      expect.objectContaining({ locale: 'zh', uiScale: 1, themeBase: 'light' }),
    )
    wrapper.unmount()
  })

  it('主题变化后重新推送，并带上深/浅分类', async () => {
    const sdk = fakeSdk()
    const wrapper = mountFrame()
    await flush()
    sdk.install()
    await flush()

    window.dispatchEvent(new CustomEvent('clawbench-theme-change', { detail: 'dracula' }))
    await flush()

    expect(sdk.contexts[sdk.contexts.length - 1]).toEqual(
      expect.objectContaining({ theme: 'dracula', themeBase: 'dark' }),
    )
    wrapper.unmount()
  })

  it('界面缩放变化后重新推送', async () => {
    const sdk = fakeSdk()
    const wrapper = mountFrame()
    await flush()
    sdk.install()
    await flush()

    document.documentElement.style.setProperty('--ui-scale', '1.25')
    window.dispatchEvent(new CustomEvent(UI_SCALE_EVENT, { detail: { scale: 1.25 } }))
    await flush()

    expect(sdk.contexts[sdk.contexts.length - 1]).toEqual(expect.objectContaining({ uiScale: 1.25 }))
    wrapper.unmount()
  })

  it('拿不到 SDK 接收入口时不崩（页面还没执行时就是这个状态）', async () => {
    const wrapper = mountFrame()
    await flush()
    // 只要组件活着、没抛错，就算过。
    expect(wrapper.exists()).toBe(true)
    wrapper.unmount()
  })
})
