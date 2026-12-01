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

/** 一个按 chunk 吐数据的假响应；chunk 边界故意与 SSE 帧边界不对齐。 */
function sseResponse(chunks: string[]): Response {
  const encoder = new TextEncoder()
  let index = 0
  return {
    ok: true,
    status: 200,
    headers: new Headers({ 'Content-Type': 'text/event-stream' }),
    body: {
      getReader: () => ({
        async read() {
          if (index >= chunks.length) return { done: true, value: undefined }
          return { done: false, value: encoder.encode(chunks[index++]) }
        },
        async cancel() {},
      }),
    },
    text: async () => chunks.join(''),
  } as unknown as Response
}

function streamRequest(id: string, path = 'invoke') {
  return {
    __clawbenchHostApp: 'stream',
    id,
    method: 'POST',
    path,
    body: { capability: 'ai.ask', payload: { prompt: 'hi', stream: true } },
  }
}

describe('HostAppFrame 流式桥', () => {
  beforeEach(() => {
    document.documentElement.dataset.theme = 'light'
  })
  afterEach(() => {
    vi.unstubAllGlobals()
  })

  it('按行缓冲、跨 chunk 拼帧，只转发 delta，并在 done 收尾', async () => {
    vi.stubGlobal('fetch', vi.fn(async () => sseResponse([
      'event: start\ndata: {}\n\nevent: delta\ndata: {"te',
      'xt":"你"}\n\nevent: delta\ndata: {"text":"好"}\n\n',
      'event: done\ndata: {"text":"你好","truncated":false,"finishReason":"stop"}\n\n',
    ])))

    const wrapper = mountFrame()
    const post = sendFromFrame(wrapper, streamRequest('s1'))
    await flush()
    await flush()

    const messages = post.mock.calls.map((call) => call[0] as Record<string, unknown>)
    const chunks = messages.filter((m) => m.__clawbenchHostApp === 'streamChunk')
    expect(chunks.map((m) => m.text)).toEqual(['你', '好'])
    expect(messages.find((m) => m.__clawbenchHostApp === 'streamEnd')).toMatchObject({
      id: 's1',
      ok: true,
      status: 200,
      text: '你好',
      truncated: false,
      finishReason: 'stop',
    })
    wrapper.unmount()
  })

  it('服务端在流开始前拒绝时，把 JSON 错误原样带回', async () => {
    vi.stubGlobal('fetch', vi.fn(async () => new Response(
      JSON.stringify({ error: 'no summary model' }),
      { status: 400, headers: { 'Content-Type': 'application/json' } },
    )))

    const wrapper = mountFrame()
    const post = sendFromFrame(wrapper, streamRequest('s2'))
    await flush()

    expect(post.mock.calls.map((call) => call[0])).toContainEqual(
      expect.objectContaining({
        __clawbenchHostApp: 'streamEnd',
        id: 's2',
        ok: false,
        status: 400,
        error: 'no summary model',
      }),
    )
    wrapper.unmount()
  })

  it('streamCancel 会中止 fetch，并回一个 aborted 的终帧', async () => {
    vi.stubGlobal('fetch', vi.fn((_url: string, init: RequestInit) => new Promise((_resolve, reject) => {
      init.signal?.addEventListener('abort', () => {
        reject(new DOMException('Aborted', 'AbortError'))
      })
    })))

    const wrapper = mountFrame()
    const post = sendFromFrame(wrapper, streamRequest('s3'))
    await flush()

    sendFromFrame(wrapper, { __clawbenchHostApp: 'streamCancel', id: 's3' })
    await flush()

    expect(post.mock.calls.map((call) => call[0])).toContainEqual(
      expect.objectContaining({
        __clawbenchHostApp: 'streamEnd',
        id: 's3',
        ok: false,
        aborted: true,
      }),
    )
    wrapper.unmount()
  })
})
