import { describe, expect, it, vi, beforeEach } from 'vitest'
import { mount } from '@vue/test-utils'
import { createI18n } from 'vue-i18n'

vi.mock('@/composables/useHostApps', () => ({
  hostAppURL: (app: { id: string; kind: string }) =>
    app.kind === 'frontend' ? `/api/apps/${app.id}/ui/` : `/api/apps/${app.id}/`,
  isHostAppOpenable: () => true,
  startHostApp: vi.fn(async () => ({ runtime: null, error: null })),
}))

vi.mock('@/utils/voiceBridge', () => ({
  attachVoiceBridge: () => () => {},
}))

import HostAppFrame from '../HostAppFrame.vue'
import { UI_SCALE_EVENT } from '@/utils/uiScale'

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

function fakeContentWindow(wrapper: ReturnType<typeof mountFrame>) {
  const frame = wrapper.find('iframe').element as HTMLIFrameElement
  const win = { postMessage: vi.fn() } as unknown as Window
  Object.defineProperty(frame, 'contentWindow', { value: win, configurable: true })
  return win
}

function sendFromFrame(wrapper: ReturnType<typeof mountFrame>, data: Record<string, unknown>) {
  const win = fakeContentWindow(wrapper)
  window.dispatchEvent(new MessageEvent('message', { data, source: win }))
  return vi.mocked(win.postMessage)
}

async function flush() {
  await new Promise((r) => setTimeout(r, 0))
}

/** 最后一条 context 消息里的 context 字段。 */
function lastContext(post: { mock: { calls: unknown[][] } }): Record<string, unknown> {
  const calls = post.mock.calls
  const msg = calls[calls.length - 1]?.[0] as { context?: Record<string, unknown> } | undefined
  return msg?.context ?? {}
}

describe('HostAppFrame 宿主环境', () => {
  beforeEach(() => {
    document.documentElement.dataset.theme = 'light'
    document.documentElement.dataset.themeBase = 'light'
    document.documentElement.style.setProperty('--ui-scale', '1')
  })

  it('iframe 加载后把主题/语言/缩放推给页面', async () => {
    const wrapper = mountFrame()
    const win = fakeContentWindow(wrapper)

    await wrapper.find('iframe').trigger('load')

    expect(win.postMessage).toHaveBeenCalledWith(
      expect.objectContaining({
        __clawbenchHostApp: 'context',
        context: expect.objectContaining({
          locale: 'zh',
          uiScale: 1,
          themeBase: 'light',
        }),
      }),
      '*',
    )
    wrapper.unmount()
  })

  it('页面主动 contextRequest 时回一份当前值', async () => {
    const wrapper = mountFrame()

    const post = sendFromFrame(wrapper, { __clawbenchHostApp: 'contextRequest' })

    expect(post).toHaveBeenCalledWith(
      expect.objectContaining({
        __clawbenchHostApp: 'context',
        context: expect.objectContaining({ locale: 'zh' }),
      }),
      '*',
    )
    wrapper.unmount()
  })

  it('主题变化后重新推送，并带上深/浅分类', async () => {
    const wrapper = mountFrame()
    const post = sendFromFrame(wrapper, { __clawbenchHostApp: 'contextRequest' })
    post.mockClear()

    window.dispatchEvent(new CustomEvent('clawbench-theme-change', { detail: 'dracula' }))
    await flush()

    expect(lastContext(post)).toEqual(expect.objectContaining({
      theme: 'dracula',
      themeBase: 'dark',
    }))
    wrapper.unmount()
  })

  it('界面缩放变化后重新推送', async () => {
    const wrapper = mountFrame()
    const post = sendFromFrame(wrapper, { __clawbenchHostApp: 'contextRequest' })
    post.mockClear()

    document.documentElement.style.setProperty('--ui-scale', '1.25')
    window.dispatchEvent(new CustomEvent(UI_SCALE_EVENT, { detail: { scale: 1.25 } }))
    await flush()

    expect(lastContext(post).uiScale).toBe(1.25)
    wrapper.unmount()
  })
})
