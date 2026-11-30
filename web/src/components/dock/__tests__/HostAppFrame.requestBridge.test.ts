import { describe, expect, it, vi, beforeEach, afterEach } from 'vitest'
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

const i18n = createI18n({
  legacy: false,
  locale: 'zh',
  missing: (_l: string, key: string) => key,
  messages: { zh: { hostApps: {} } },
})

function mountFrame(kind: 'hosted' | 'frontend') {
  return mount(HostAppFrame, {
    props: {
      app: {
        id: 'demo',
        name: 'Demo',
        kind,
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

/**
 * 应用页面在沙箱里是 opaque origin，它自己 fetch 一定是跨站、一定被拦
 * （"TypeError: Failed to fetch"）。所以页面把请求交给父文档，父文档用同源身份
 * 发出去。这组用例钉的就是这条桥：发给谁、拒什么、怎么回。
 */
describe('HostAppFrame 请求桥', () => {
  beforeEach(() => {
    vi.stubGlobal('fetch', vi.fn(async () => new Response('{"ok":true}', { status: 200 })))
  })
  afterEach(() => {
    vi.unstubAllGlobals()
  })

  /** jsdom 不给 iframe 真正的浏览上下文，contentWindow 是 null；这里换成一个
   *  只带 postMessage 的假窗口，组件按同一个对象比对来源。 */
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

  it('带后台应用：把请求转到自己的前缀下，并把结果回给页面', async () => {
    const wrapper = mountFrame('hosted')
    const post = sendFromFrame(wrapper, {
      __clawbenchHostApp: 'request',
      id: 'r1',
      method: 'POST',
      path: 'api/ask',
      body: { prompt: 'hi' },
    })
    await flush()

    expect(fetch).toHaveBeenCalledTimes(1)
    const [url, init] = (fetch as unknown as ReturnType<typeof vi.fn>).mock.calls[0]
    expect(url).toBe('/api/apps/demo/api/ask')
    expect(init.method).toBe('POST')
    expect(init.credentials).toBe('same-origin')
    expect(init.body).toBe('{"prompt":"hi"}')
    expect(post).toHaveBeenCalledWith(
      expect.objectContaining({ __clawbenchHostApp: 'response', id: 'r1', ok: true, status: 200 }),
      '*',
    )
    wrapper.unmount()
  })

  it('拒绝越界路径：不能借父文档的登录态去打别的接口', async () => {
    const wrapper = mountFrame('hosted')
    const post = sendFromFrame(wrapper, {
      __clawbenchHostApp: 'request',
      id: 'r2',
      method: 'GET',
      path: '../admin',
    })
    await flush()

    expect(fetch).not.toHaveBeenCalled()
    expect(post).toHaveBeenCalledWith(
      expect.objectContaining({ id: 'r2', ok: false }),
      '*',
    )
    wrapper.unmount()
  })

  it('拒绝百分号编码的点段：URL 解析器会把 %2e%2e 还原成 ..', async () => {
    const wrapper = mountFrame('hosted')
    for (const [id, path] of [
      ['r2a', '%2e%2e/_script'],
      ['r2b', '%2E%2E/_script'],
      ['r2c', 'a%2f..%2fb'],
    ]) {
      const post = sendFromFrame(wrapper, {
        __clawbenchHostApp: 'request',
        id,
        method: 'POST',
        path,
        body: {},
      })
      await flush()
      expect(post).toHaveBeenCalledWith(expect.objectContaining({ id, ok: false }), '*')
    }
    expect(fetch).not.toHaveBeenCalled()
    wrapper.unmount()
  })

  it('纯前端应用只允许 invoke：别的路径绕过能力白名单', async () => {
    const wrapper = mountFrame('frontend')
    const rejected = sendFromFrame(wrapper, {
      __clawbenchHostApp: 'request',
      id: 'r3',
      method: 'POST',
      path: '_share',
      body: {},
    })
    await flush()
    expect(fetch).not.toHaveBeenCalled()
    expect(rejected).toHaveBeenCalledWith(expect.objectContaining({ id: 'r3', ok: false }), '*')

    const allowed = sendFromFrame(wrapper, {
      __clawbenchHostApp: 'request',
      id: 'r4',
      method: 'POST',
      path: 'invoke',
      body: { capability: 'app.self', payload: {} },
    })
    await flush()
    expect(fetch).toHaveBeenCalledTimes(1)
    expect(allowed).toHaveBeenCalledWith(expect.objectContaining({ id: 'r4', ok: true }), '*')
    wrapper.unmount()
  })

  it('图片上传：File 走 multipart，纯前端应用也能用', async () => {
    const wrapper = mountFrame('frontend')
    const file = new Blob([new Uint8Array([1, 2, 3])], { type: 'image/png' })
    const post = sendFromFrame(wrapper, {
      __clawbenchHostApp: 'request',
      id: 'u1',
      method: 'POST',
      path: '_upload',
      file,
      filename: 'shot.png',
    })
    await flush()

    expect(fetch).toHaveBeenCalledTimes(1)
    const [url, init] = (fetch as unknown as ReturnType<typeof vi.fn>).mock.calls[0]
    expect(url).toBe('/api/apps/demo/_upload')
    expect(init.body).toBeInstanceOf(FormData)
    // 不能手写 Content-Type：boundary 由浏览器填，写死会让服务端解析失败。
    expect(init.headers['Content-Type']).toBeUndefined()
    expect(post).toHaveBeenCalledWith(expect.objectContaining({ id: 'u1', ok: true }), '*')
    wrapper.unmount()
  })

  it('File 只允许走上传路径，别的路径一律拒绝', async () => {
    const wrapper = mountFrame('hosted')
    const post = sendFromFrame(wrapper, {
      __clawbenchHostApp: 'request',
      id: 'u2',
      method: 'POST',
      path: 'api/ask',
      file: new Blob([new Uint8Array([1])], { type: 'image/png' }),
    })
    await flush()

    expect(fetch).not.toHaveBeenCalled()
    expect(post).toHaveBeenCalledWith(expect.objectContaining({ id: 'u2', ok: false }), '*')
    wrapper.unmount()
  })

  it('不是自己 iframe 发来的消息一律不理', async () => {
    const wrapper = mountFrame('hosted')
    fakeContentWindow(wrapper) // 让组件有一个"自己的窗口"
    const other = document.createElement('iframe')
    document.body.appendChild(other)
    const otherWin = { postMessage: vi.fn() } as unknown as Window
    window.dispatchEvent(new MessageEvent('message', {
      data: { __clawbenchHostApp: 'request', id: 'r5', method: 'GET', path: 'api/self' },
      source: otherWin,
    }))
    await flush()
    expect(fetch).not.toHaveBeenCalled()
    other.remove()
    wrapper.unmount()
  })

  it('来源不是这个 iframe 的消息一律不理', async () => {
    const wrapper = mountFrame('hosted')
    const win = fakeContentWindow(wrapper)
    // source 是 null：模拟消息不是从那个 iframe 来的。
    window.dispatchEvent(new MessageEvent('message', {
      data: { __clawbenchHostApp: 'request', id: 'r6', method: 'GET', path: 'api/self' },
      source: null,
    }))
    await flush()
    expect(win.postMessage).not.toHaveBeenCalled()
    expect(fetch).not.toHaveBeenCalled()
    wrapper.unmount()
  })
})
