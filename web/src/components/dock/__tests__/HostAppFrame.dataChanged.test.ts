import { beforeEach, describe, expect, it, vi } from 'vitest'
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
import {
  appDataScope,
  bumpDataRevision,
  dataRevision,
  resetDataRevisionForTest,
} from '@/composables/useDataRevision'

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

async function flush() {
  await new Promise((r) => setTimeout(r, 0))
}

function kindsPosted(win: Window): unknown[] {
  return vi.mocked(win.postMessage).mock.calls.map((c) => (c[0] as Record<string, unknown>).__clawbenchHostApp)
}

describe('HostAppFrame 数据变化', () => {
  beforeEach(() => {
    resetDataRevisionForTest()
  })

  it('项目数据变了就通知页面重新取数', async () => {
    const wrapper = mountFrame()
    const win = fakeContentWindow(wrapper)
    await flush()

    bumpDataRevision('project')
    await flush()

    expect(kindsPosted(win)).toContain('dataChanged')
  })

  it('只通知自己那个应用的变化，别人的数据变了不打扰它', async () => {
    const wrapper = mountFrame()
    const win = fakeContentWindow(wrapper)
    await flush()

    bumpDataRevision(appDataScope('other-app'))
    await flush()

    expect(kindsPosted(win)).not.toContain('dataChanged')
  })

  it('页面自己上报变化后不会把同一条提示推回给它', async () => {
    const wrapper = mountFrame()
    const win = fakeContentWindow(wrapper)
    await flush()

    window.dispatchEvent(new MessageEvent('message', {
      data: { __clawbenchHostApp: 'dataChanged' },
      source: win,
    }))
    await flush()

    // 应用自己改的数据：总线要记一笔（同应用的卡片据此刷新）……
    expect(dataRevision(appDataScope('demo'))).toBe(1)
    // ……但不能回推给发起者，否则页面会自己触发自己无限刷新。
    expect(kindsPosted(win)).not.toContain('dataChanged')
  })
})
