import { beforeEach, describe, expect, it, vi } from 'vitest'
import { mount } from '@vue/test-utils'
import { createI18n } from 'vue-i18n'

vi.mock('@/composables/useHostApps', () => ({
  hostAppURL: (app: { id: string }) => `/api/apps/${app.id}/ui/`,
  isHostAppOpenable: () => true,
  startHostApp: vi.fn(async () => ({ runtime: null, error: null })),
  loadHostApps: vi.fn(async () => {}),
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

/**
 * "数据变了"的通知。
 *
 * 以前走 postMessage 推给 iframe。同页渲染之后，平台把接收入口挂在**应用自己
 * 那份 window 替身**的 `clawbench.__hostDataChanged` 上，宿主直接调它。
 */

function fakeSdk() {
  const state = { dataChanged: 0 }
  return {
    state,
    install() {
      const scopeWindow = (window as unknown as {
        __clawbenchScopes?: Record<string, { window: Record<string, unknown> }>
      }).__clawbenchScopes?.demo?.window
      if (!scopeWindow) throw new Error('app scope is not installed yet')
      scopeWindow.clawbench = {
        __hostSetContext: () => {},
        __hostDataChanged: () => {
          state.dataChanged++
        },
      }
    },
  }
}

/** 应用自己的宿主接口（`__clawbenchHostApp`），装在它那份 window 替身上。 */
function hostBridge() {
  return (window as unknown as {
    __clawbenchScopes: Record<string, {
      window: { __clawbenchHostApp: { dataChanged?: () => void } }
    }>
  }).__clawbenchScopes.demo.window.__clawbenchHostApp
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

describe('HostAppFrame 数据变化', () => {
  beforeEach(() => {
    resetDataRevisionForTest()
    vi.stubGlobal('fetch', vi.fn(async () => new Response('<p>app</p>', { status: 200 })))
  })

  it('项目数据变了就通知页面重新取数', async () => {
    const sdk = fakeSdk()
    const wrapper = mountFrame()
    await flush()
    sdk.install()
    await flush()
    const before = sdk.state.dataChanged

    bumpDataRevision('project')
    await flush()

    expect(sdk.state.dataChanged).toBeGreaterThan(before)
    wrapper.unmount()
  })

  it('只通知自己那个应用的变化，别人的数据变了不打扰它', async () => {
    const sdk = fakeSdk()
    const wrapper = mountFrame()
    await flush()
    sdk.install()
    await flush()
    const before = sdk.state.dataChanged

    bumpDataRevision(appDataScope('other-app'))
    await flush()

    expect(sdk.state.dataChanged).toBe(before)
    wrapper.unmount()
  })

  it('页面自己上报变化后不会把同一条提示推回给它', async () => {
    const sdk = fakeSdk()
    const wrapper = mountFrame()
    await flush()
    sdk.install()
    await flush()

    // 应用通过它自己的宿主接口报"我改了自己的数据"。
    const host = hostBridge()
    expect(host?.dataChanged).toBeTypeOf('function')
    const before = sdk.state.dataChanged
    host!.dataChanged!()
    await flush()

    // 总线要记一笔（同应用的卡片据此刷新）……
    expect(dataRevision(appDataScope('demo'))).toBe(1)
    // ……但不能回推给发起者，否则页面会自己触发自己无限刷新。
    expect(sdk.state.dataChanged).toBe(before)
    wrapper.unmount()
  })
})
