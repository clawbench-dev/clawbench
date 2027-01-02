import { flushPromises } from '@vue/test-utils'
import { describe, it, expect, vi, beforeEach, afterEach } from 'vitest'

/**
 * The browser panel's state machine: claim, run a command, hand the result back.
 *
 * `apiPost` is mocked — these tests are about the state transitions and the
 * shape of what is sent, not about HTTP.
 */

const apiPost = vi.fn()
vi.mock('@/utils/api', () => ({
  apiPost: (...a: unknown[]) => apiPost(...a),
}))

import {
  _resetBrowserPanelForTesting,
  claimBrowser,
  handleCommand,
  installAndroidBrowserChannel,
  installBrowserListeners,
  registerWebview,
  releaseBrowser,
  restoreNetworkMode,
  useBrowserPanel,
  type WebviewElement,
} from '@/composables/useBrowserPanel'

/** A fake <webview> that records what was asked of it. */
function fakeWebview(overrides: Partial<WebviewElement> = {}): WebviewElement {
  const listeners = new Map<string, Array<(ev: Event) => void>>()
  return {
    loadURL: vi.fn(async () => undefined),
    executeJavaScript: vi.fn(async () => ({ url: 'https://x.test', title: 'X', text: 'hi', elements: [] })),
    goBack: vi.fn(),
    goForward: vi.fn(),
    reload: vi.fn(),
    canGoBack: () => false,
    canGoForward: () => false,
    getURL: () => 'https://x.test',
    getTitle: () => 'X',
    capturePage: vi.fn(async () => ({ toDataURL: () => 'data:image/jpeg;base64,AAAA' })),
    insertCSS: vi.fn(async () => ''),
    getWebContentsId: () => 42,
    addEventListener: (type: string, fn: (ev: Event) => void) => {
      const arr = listeners.get(type) ?? []
      arr.push(fn)
      listeners.set(type, arr)
    },
    ...overrides,
  } as unknown as WebviewElement
}

beforeEach(() => {
  _resetBrowserPanelForTesting()
  apiPost.mockReset()
  apiPost.mockResolvedValue({ ok: true })
  localStorage.setItem('clawbench_client_id', 'dev-1')
})

afterEach(() => {
  localStorage.removeItem('clawbench_client_id')
})

describe('claim / release', () => {
  it('claims with this device client id and marks the panel claimed', async () => {
    await claimBrowser()
    expect(apiPost).toHaveBeenCalledWith('/api/browser/claim', {
      client_id: 'dev-1', label: '', platform: 'web', mode: 'client',
    })
    expect(useBrowserPanel().claimed.value).toBe(true)
  })

  it('reports the device name and platform the host bridge gives', async () => {
    // 多台设备同时开着页签时，AI 与用户靠这个名字分清是哪一台。桥上有
    // getDeviceName 就报它（桌面端主机名 / 安卓机型），没有就留空由服务端兜底。
    const win = window as unknown as { ClawBenchNative?: Record<string, unknown> }
    const prev = win.ClawBenchNative
    win.ClawBenchNative = {
      isNativeApp: () => true,
      isDesktopApp: () => true,
      getHostPlatform: () => 'electron',
      getDeviceName: () => 'xulongzhe-laptop',
    }
    try {
      await claimBrowser()
      expect(apiPost).toHaveBeenCalledWith('/api/browser/claim', {
        client_id: 'dev-1', label: 'xulongzhe-laptop', platform: 'electron', mode: 'client',
      })
    } finally {
      if (prev === undefined) delete win.ClawBenchNative
      else win.ClawBenchNative = prev
    }
  })

  it('records the failure when the claim is refused', async () => {
    apiPost.mockRejectedValueOnce(new Error('boom'))
    await claimBrowser()
    expect(useBrowserPanel().claimed.value).toBe(false)
    expect(useBrowserPanel().lastError.value).toContain('boom')
  })

  it('release drops the claim and tells the server', async () => {
    await claimBrowser()
    const fetchSpy = vi.fn(async () => ({ json: async () => ({}) }))
    vi.stubGlobal('fetch', fetchSpy)
    try {
      releaseBrowser()
      expect(useBrowserPanel().claimed.value).toBe(false)
      // 刷新 / 关页时普通 fetch 会被浏览器取消，「撤销认领」发不出去，服务端
      // 就留着一条已经不存在的认领：AI 的命令被推给空气、等到 60 秒超时
      // （「timed out waiting for the browser」）。所以必须是 keepalive。
      const [url, init] = fetchSpy.mock.calls[0] as unknown as [string, RequestInit]
      expect(url).toBe('/api/browser/release')
      expect(init.method).toBe('POST')
      expect(init.keepalive).toBe(true)
      expect(JSON.parse(String(init.body))).toEqual({ client_id: 'dev-1' })
    } finally {
      vi.unstubAllGlobals()
    }
  })

  it('does nothing when there is no client id (storage unavailable)', async () => {
    localStorage.removeItem('clawbench_client_id')
    await claimBrowser()
    expect(apiPost).not.toHaveBeenCalled()
  })
})

describe('handleCommand', () => {
  it('runs a snapshot and posts the text back', async () => {
    const webview = fakeWebview()
    registerWebview(webview)

    await handleCommand({ id: 'c1', name: 'snapshot' })

    expect(apiPost).toHaveBeenCalledWith(
      '/api/browser/result',
      expect.objectContaining({ id: 'c1', ok: true }),
    )
    const sent = apiPost.mock.calls.find((c) => c[0] === '/api/browser/result')![1] as { text: string }
    expect(sent.text).toContain('url: https://x.test')
    expect(useBrowserPanel().busy.value).toBe(false)
  })

  it('refuses a non-http(s) navigation without touching the webview', async () => {
    const webview = fakeWebview()
    registerWebview(webview)

    await handleCommand({ id: 'c2', name: 'navigate', args: { url: 'file:///etc/passwd' } })

    expect(webview.loadURL).not.toHaveBeenCalled()
    const sent = apiPost.mock.calls.find((c) => c[0] === '/api/browser/result')![1] as { ok: boolean; error: string }
    expect(sent.ok).toBe(false)
    expect(sent.error).toContain('http')
  })

  it('navigates and returns a fresh snapshot', async () => {
    const webview = fakeWebview()
    registerWebview(webview)

    await handleCommand({ id: 'c3', name: 'navigate', args: { url: 'https://example.com' } })

    expect(webview.loadURL).toHaveBeenCalledWith('https://example.com')
    const sent = apiPost.mock.calls.find((c) => c[0] === '/api/browser/result')![1] as { ok: boolean; text: string }
    expect(sent.ok).toBe(true)
    expect(sent.text).toContain('url:')
  })

  it('reports a click failure from the page instead of pretending it worked', async () => {
    const webview = fakeWebview({
      executeJavaScript: vi.fn(async () => ({ ok: false, error: '找不到元素 r9' })),
    })
    registerWebview(webview)

    await handleCommand({ id: 'c4', name: 'click', args: { ref: 'r9' } })

    const sent = apiPost.mock.calls.find((c) => c[0] === '/api/browser/result')![1] as { ok: boolean; error: string }
    expect(sent.ok).toBe(false)
    expect(sent.error).toContain('r9')
  })

  it('reports "not ready" when no webview is registered', async () => {
    await handleCommand({ id: 'c5', name: 'snapshot' })
    const sent = apiPost.mock.calls.find((c) => c[0] === '/api/browser/result')![1] as { ok: boolean; error: string }
    expect(sent.ok).toBe(false)
    expect(sent.error).not.toBe('')
  })

  it('rejects an unknown action by name', async () => {
    registerWebview(fakeWebview())
    await handleCommand({ id: 'c6', name: 'eval', args: { js: 'alert(1)' } })
    const sent = apiPost.mock.calls.find((c) => c[0] === '/api/browser/result')![1] as { ok: boolean; error: string }
    expect(sent.ok).toBe(false)
    expect(sent.error).toContain('eval')
  })

  it('ignores a command without an id', async () => {
    registerWebview(fakeWebview())
    await handleCommand({ id: '', name: 'snapshot' })
    expect(apiPost).not.toHaveBeenCalled()
  })
})

describe('installBrowserListeners', () => {
  it('runs commands arriving on the browser_command event', async () => {
    registerWebview(fakeWebview())
    const handlers: Array<(event: string, data: unknown) => void> = []
    const uninstall = installBrowserListeners((h) => {
      handlers.push(h)
      return () => {}
    })
    // One listener: the command channel. Several devices can hold the tab at
    // once and none of them takes over another, so there is no "taken over" notice.
    expect(handlers).toHaveLength(1)

    handlers[0]('browser_command', { id: 'w1', name: 'snapshot' })
    // handleCommand is async — wait for the result POST instead of yielding once.
    await vi.waitFor(() => {
      expect(apiPost).toHaveBeenCalledWith('/api/browser/result', expect.objectContaining({ id: 'w1' }))
    })
    uninstall()
  })

  it('no longer listens for an owner-change event', () => {
    // 多台设备可以同时认领，谁也不接管谁：接管事件已经整个删掉。
    let handler: ((event: string, data: unknown) => void) | null = null
    const uninstall = installBrowserListeners((h) => {
      handler = h
      return () => {}
    })
    useBrowserPanel().claimed.value = true
    handler!('browser_owner_changed', { reason: 'taken_over' })
    expect(useBrowserPanel().claimed.value).toBe(true)
    expect(useBrowserPanel().lastError.value).toBe('')
    uninstall()
  })

  it('reads the claim state out of the new clients-shaped state', async () => {
    // /api/browser/state 现在是 {clients: [...]}（没有 owner 这个字段了）：
    // 这台设备在名单里且页签开着，才算还认领着。
    const fetchSpy = vi.fn(async () => ({
      json: async () => ({ clients: [{ client_id: 'dev-1', tab_open: true }, { client_id: 'dev-2', tab_open: false }] }),
    }))
    vi.stubGlobal('fetch', fetchSpy)
    try {
      const { refreshState } = await import('@/composables/useBrowserPanel')
      await refreshState()
      expect(useBrowserPanel().claimed.value).toBe(true)
    } finally {
      vi.unstubAllGlobals()
    }
  })

  it('ignores unrelated events', async () => {
    let handler: ((event: string, data: unknown) => void) | null = null
    const uninstall = installBrowserListeners((h) => {
      handler = h
      return () => {}
    })
    handler!('session_update', { session_id: 's1' })
    await flushPromises()
    expect(apiPost).not.toHaveBeenCalled()
    uninstall()
  })
})

describe('installAndroidBrowserChannel', () => {
  /**
   * 安卓上没有浏览器面板，认领由这条通道装（见 App.vue 的 initializeApp）。
   *
   * 认领的唯一判据是「原生浏览器页面（BrowserActivity）此刻活着」——早先是
   * 「通道一装上就认领」：App 刚启动、浏览器页根本没开，这台手机却已经在服务端
   * 的可用名单里，AI 选中它之后每条命令都落空（notReady），用户不把浏览器页
   * 呼到前台就操作不了。
   */
  function installFakeNative(pageOpen: () => boolean) {
    const win = window as unknown as { ClawBenchNative?: Record<string, unknown> }
    const prev = win.ClawBenchNative
    win.ClawBenchNative = {
      isNativeApp: () => true,
      isDesktopApp: () => false,
      isBrowserPageOpen: pageOpen,
    }
    return () => {
      if (prev === undefined) delete win.ClawBenchNative
      else win.ClawBenchNative = prev
    }
  }

  it('does not claim when the native browser page is not open', async () => {
    const restore = installFakeNative(() => false)
    const uninstall = installAndroidBrowserChannel(() => () => {}, () => {})
    await flushPromises()
    try {
      expect(apiPost).not.toHaveBeenCalledWith('/api/browser/claim', expect.anything())
    } finally {
      uninstall()
      restore()
    }
  })

  it('claims on install when the native browser page is already alive', async () => {
    const restore = installFakeNative(() => true)
    const uninstall = installAndroidBrowserChannel(() => () => {}, () => {})
    await vi.waitFor(() => {
      expect(apiPost).toHaveBeenCalledWith(
        '/api/browser/claim',
        expect.objectContaining({ client_id: 'dev-1' }),
      )
    })
    try {
      expect(apiPost).toHaveBeenCalledWith(
        '/api/browser/claim',
        expect.objectContaining({ client_id: 'dev-1' }),
      )
    } finally {
      uninstall()
      restore()
    }
  })

  it('claims when the browser page opens and releases when it goes away', async () => {
    let open = false
    const restore = installFakeNative(() => open)
    const fetchSpy = vi.fn(async () => ({ json: async () => ({}) }))
    vi.stubGlobal('fetch', fetchSpy)
    const uninstall = installAndroidBrowserChannel(() => () => {}, () => {})
    try {
      await flushPromises()
      apiPost.mockClear()

      // 浏览器页打开：原生推 browser_page_state
      open = true
      window.dispatchEvent(new CustomEvent('browser_page_state', { detail: { open: true } }))
      await vi.waitFor(() => {
        expect(apiPost).toHaveBeenCalledWith(
          '/api/browser/claim',
          expect.objectContaining({ client_id: 'dev-1' }),
        )
      })

      // 浏览器页关掉：必须释放认领，否则 AI 选中这台设备要白等一次「请开页签」
      open = false
      apiPost.mockClear()
      window.dispatchEvent(new CustomEvent('browser_page_state', { detail: { open: false } }))
      await vi.waitFor(() => {
        expect(useBrowserPanel().claimed.value).toBe(false)
      })
      expect(apiPost).not.toHaveBeenCalledWith('/api/browser/claim', expect.anything())
      const releaseCall = fetchSpy.mock.calls.find((c) => c[0] === '/api/browser/release')
      expect(releaseCall).toBeDefined()
    } finally {
      uninstall()
      restore()
      vi.unstubAllGlobals()
    }
  })

  it('re-claims after a reconnect when the browser page is still open', async () => {
    // 服务端在客户端 WebSocket 一断就清掉认领（认领只在那条连接活着时算数）——
    // 所以断线重连之后必须补回来，否则 AI 的 browser_* 命令永远推不过来
    // （服务端会去「请客户端开页签」，而客户端已经没有认领者，等 8 秒报
    // 「没有在线的客户端」）。
    const restore = installFakeNative(() => true)
    const uninstall = installAndroidBrowserChannel(() => () => {}, () => {})
    await vi.waitFor(() => {
      expect(apiPost).toHaveBeenCalledWith(
        '/api/browser/claim',
        expect.objectContaining({ client_id: 'dev-1' }),
      )
    })
    apiPost.mockClear()
    try {
      window.dispatchEvent(new Event('clawbench-reconnect'))
      await vi.waitFor(() => {
        expect(apiPost).toHaveBeenCalledWith(
          '/api/browser/claim',
          expect.objectContaining({ client_id: 'dev-1' }),
        )
      })
    } finally {
      uninstall()
      restore()
    }
  })

  it('does not claim on reconnect when the browser page is gone', async () => {
    // 无条件补会把一台根本没开页签的设备塞进可用名单，AI 选中它要白等一次。
    const restore = installFakeNative(() => false)
    const uninstall = installAndroidBrowserChannel(() => () => {}, () => {})
    await flushPromises()
    apiPost.mockClear()
    try {
      window.dispatchEvent(new Event('clawbench-reconnect'))
      await flushPromises()
      expect(apiPost).not.toHaveBeenCalledWith('/api/browser/claim', expect.anything())
    } finally {
      uninstall()
      restore()
    }
  })
})


/**
 * 桌面端分支：有 CDP 驱动的桥时，动作交给主进程；页面那一侧只负责快照。
 *
 * 桥是注入的 `window.ClawBenchNative`：这里装一个假的，验证的是「发了什么
 * 动作、拿回了什么」，不是协议本身（协议的真货在 desktop/src/main/browserDriver.ts
 * 与它的守卫测试里）。
 */
describe('desktop driver branch (CDP)', () => {
  type FakeAction = { guestId: number; action: { kind: string; [k: string]: unknown } }

  function installFakeDriver(overrides: Partial<{
    browserAction: (req: FakeAction) => Promise<{ ok: boolean; text: string; error: string; image?: string }>
    browserDialog: (guestId: number) => Promise<{ type: string; message: string } | null>
  }> = {}) {
    const calls: FakeAction[] = []
    const native = {
      isNativeApp: () => true,
      isDesktopApp: () => true,
      browserAction: vi.fn(async (req: FakeAction) => {
        calls.push(req)
        if (overrides.browserAction) return overrides.browserAction(req)
        return { ok: true, text: '', error: '' }
      }),
      browserAttach: vi.fn(async () => true),
      browserDetach: vi.fn(async () => true),
      browserDialog: vi.fn(async (guestId: number) => {
        if (overrides.browserDialog) return overrides.browserDialog(guestId)
        return null
      }),
    }
    ;(window as unknown as { ClawBenchNative?: unknown }).ClawBenchNative = native
    return { native, calls }
  }

  afterEach(() => {
    delete (window as unknown as { ClawBenchNative?: unknown }).ClawBenchNative
  })

  it('sends the click to the main process instead of scripting the page', async () => {
    const { calls } = installFakeDriver()
    const webview = fakeWebview()
    registerWebview(webview)

    await handleCommand({ id: 'd1', name: 'click', args: { ref: 'r7' } })

    expect(calls).toHaveLength(1)
    expect(calls[0].guestId).toBe(42)
    expect(calls[0].action).toEqual({ kind: 'click', ref: 'r7' })
    // the old path (a synthetic click script) must not be running any more
    expect(webview.executeJavaScript).not.toHaveBeenCalledWith(expect.stringContaining('mouseup'))
    const sent = apiPost.mock.calls.find((c) => c[0] === '/api/browser/result')![1] as { ok: boolean; text: string }
    expect(sent.ok).toBe(true)
    expect(sent.text).toContain('url: https://x.test')
  })

  it('passes hover / select / wait / find through with their arguments', async () => {
    const { calls } = installFakeDriver()
    registerWebview(fakeWebview())

    await handleCommand({ id: 'd2', name: 'hover', args: { ref: 'r1' } })
    await handleCommand({ id: 'd3', name: 'select', args: { ref: 'r2', values: ['北京', '上海'] } })
    await handleCommand({ id: 'd4', name: 'wait', args: { mode: 'text', text: '成功' } })
    await handleCommand({ id: 'd5', name: 'find', args: { text: '提交' } })

    expect(calls.map((c) => c.action.kind)).toEqual(['hover', 'select', 'wait', 'find'])
    expect(calls[1].action).toMatchObject({ ref: 'r2', values: ['北京', '上海'] })
    expect(calls[2].action).toMatchObject({ mode: 'text', text: '成功' })
    expect(calls[3].action).toMatchObject({ text: '提交' })
  })

  it('runs browser_evaluate through the driver and hands back the script result, no snapshot', async () => {
    const { calls } = installFakeDriver({
      browserAction: async () => ({ ok: true, text: '42', error: '' }),
    })
    registerWebview(fakeWebview())
    await handleCommand({ id: 'e1', name: 'evaluate', args: { function: '() => 42' } })

    expect(calls).toHaveLength(1)
    expect(calls[0].action.kind).toBe('evaluate')
    const expr = String(calls[0].action.expression)
    expect(expr).toContain('() => 42')
    // 桌面端能等 Promise 的结果，所以表达式是 async 的
    expect(expr).toContain('async function')
    const sent = apiPost.mock.calls.find((c) => c[0] === '/api/browser/result')![1] as { ok: boolean; text: string }
    expect(sent.ok).toBe(true)
    expect(sent.text).toBe('42')
  })

  it('browser_evaluate on the scripted path (Android) runs in the page without awaiting promises', async () => {
    const webview = fakeWebview({
      executeJavaScript: vi.fn(async () => ({ ok: true, text: '标题', error: '' })),
    })
    registerWebview(webview)
    await handleCommand({ id: 'e2', name: 'evaluate', args: { function: '() => document.title', ref: 'r3' } })

    const code = String((webview.executeJavaScript as unknown as { mock: { calls: string[][] } }).mock.calls[0][0])
    expect(code).toContain('() => document.title')
    expect(code).toContain('data-clawbench-ref')
    expect(code).toContain('r3')
    // 安卓拿不到 Promise 的结果：碰到 thenable 要明说，不能静默返回 {}
    expect(code).toContain('只支持同步脚本')
    expect(code).not.toContain('async function')
    const sent = apiPost.mock.calls.find((c) => c[0] === '/api/browser/result')![1] as { ok: boolean; text: string }
    expect(sent.ok).toBe(true)
    expect(sent.text).toBe('标题')
  })

  it('reads cookies through the driver and hands back the text without a snapshot', async () => {
    const { calls } = installFakeDriver({
      browserAction: async () => ({ ok: true, text: 'sid=abc (domain: x.test, HttpOnly)', error: '' }),
    })
    registerWebview(fakeWebview())
    await handleCommand({ id: 'c1', name: 'cookies', args: { domain: 'x.test' } })

    expect(calls).toHaveLength(1)
    expect(calls[0].action).toEqual({ kind: 'cookies', domain: 'x.test' })
    const sent = apiPost.mock.calls.find((c) => c[0] === '/api/browser/result')![1] as { ok: boolean; text: string }
    expect(sent.ok).toBe(true)
    expect(sent.text).toBe('sid=abc (domain: x.test, HttpOnly)')
  })

  it('lists network requests and fetches one request detail by index', async () => {
    const { calls } = installFakeDriver({
      browserAction: async () => ({ ok: true, text: '#1 GET 500 https://x.test/api', error: '' }),
    })
    registerWebview(fakeWebview())
    await handleCommand({ id: 'n1', name: 'network_requests' })
    await handleCommand({ id: 'n2', name: 'network_request', args: { index: 1 } })

    expect(calls.map((c) => c.action.kind)).toEqual(['network', 'network_detail'])
    expect(calls[1].action).toMatchObject({ index: 1 })
  })

  it('refuses a network_request without a usable index', async () => {
    const { calls } = installFakeDriver()
    registerWebview(fakeWebview())
    await handleCommand({ id: 'n3', name: 'network_request', args: {} })

    expect(calls).toHaveLength(0)
    const sent = apiPost.mock.calls.find((c) => c[0] === '/api/browser/result')![1] as { ok: boolean; error: string }
    expect(sent.ok).toBe(false)
    expect(sent.error).toContain('index')
  })

  it('cookies and network requests are refused on the scripted path (Android)', async () => {
    const webview = fakeWebview()
    registerWebview(webview)
    await handleCommand({ id: 'a1', name: 'cookies' })
    await handleCommand({ id: 'a2', name: 'network_requests' })
    await handleCommand({ id: 'a3', name: 'network_request', args: { index: 1 } })

    for (const id of ['a1', 'a2', 'a3']) {
      const sent = apiPost.mock.calls.find((c) => c[0] === '/api/browser/result' && (c[1] as { id: string }).id === id)![1] as { ok: boolean; error: string }
      expect(sent.ok).toBe(false)
      expect(sent.error).toContain('桌面')
    }
    expect(webview.executeJavaScript).not.toHaveBeenCalled()
  })

  it('answers a dialog with accept=false when told to cancel', async () => {
    const { calls } = installFakeDriver()
    registerWebview(fakeWebview())
    await handleCommand({ id: 'd6', name: 'dialog', args: { accept: false } })
    expect(calls[0].action).toMatchObject({ kind: 'dialog', accept: false })
  })

  it('a driver failure comes back as a failed result with its message', async () => {
    installFakeDriver({
      browserAction: async () => ({ ok: false, text: '', error: '元素 r9 被 <div#cover> 挡住了' }),
    })
    registerWebview(fakeWebview())
    await handleCommand({ id: 'd7', name: 'click', args: { ref: 'r9' } })
    const sent = apiPost.mock.calls.find((c) => c[0] === '/api/browser/result')![1] as { ok: boolean; error: string }
    expect(sent.ok).toBe(false)
    expect(sent.error).toContain('挡住了')
  })

  it('a pending dialog is appended to the snapshot so the model sees it', async () => {
    installFakeDriver({
      browserDialog: async () => ({ type: 'confirm', message: '确定删除吗' }),
    })
    registerWebview(fakeWebview())
    await handleCommand({ id: 'd8', name: 'snapshot' })
    const sent = apiPost.mock.calls.find((c) => c[0] === '/api/browser/result')![1] as { text: string }
    expect(sent.text).toContain('page_dialog')
    expect(sent.text).toContain('确定删除吗')
    expect(sent.text).toContain('browser_dialog')
  })

  it('without the driver bridge (Android / old shell) the old scripted path still runs', async () => {
    // no ClawBenchNative.browserAction: registerWebview + a snapshot command
    const webview = fakeWebview()
    registerWebview(webview)
    await handleCommand({ id: 'd9', name: 'snapshot' })
    expect(webview.executeJavaScript).toHaveBeenCalled()
    const sent = apiPost.mock.calls.find((c) => c[0] === '/api/browser/result')![1] as { ok: boolean }
    expect(sent.ok).toBe(true)
  })

  it('on desktop the snapshot is the accessibility tree, not the old flat list', async () => {
    // 判据是 `driverBridge()?.browserAction` 在不在：在就走无障碍树。
    // 之前没有一条测试钉住这件事——旧测试用的假 webview 返回的还是老快照的
    // 形状（{url,title,text,elements}），formatAriaSnapshot 拿不到 tree 也能
    // 通过，所以「桌面端到底走了哪条路」根本没被验证过。
    installFakeDriver()
    const webview = fakeWebview({
      // 新快照脚本的返回值：{ url, title, tree, refCount }
      executeJavaScript: vi.fn(async () => ({
        url: 'https://x.test', title: 'X', tree: '- button "提交" [ref=r1]', refCount: 1,
      })),
    })
    registerWebview(webview)

    await handleCommand({ id: 'd10', name: 'snapshot' })

    // 跑的是新脚本（认得出它独有的函数名），不是老的 buildSnapshotScript。
    // 别用 `data-clawbench-ref` 当判据——**老脚本里也有这个字符串**（它建 ref
    // 用的也是这个属性），那样两边都通过、等于没验证。
    const scripts = (webview.executeJavaScript as unknown as { mock: { calls: unknown[][] } }).mock.calls
    const ranAria = scripts.some((c) => typeof c[0] === 'string' && c[0].includes('ariaSnapshotInPage'))
    expect(ranAria, 'desktop must run the aria snapshot script').toBe(true)
    const ranOld = scripts.some((c) => typeof c[0] === 'string' && c[0].includes('snapshotInPage'))
    expect(ranOld, 'desktop must NOT run the old flat-list script').toBe(false)
    const sent = apiPost.mock.calls.find((c) => c[0] === '/api/browser/result')![1] as { text: string }
    expect(sent.text).toContain('- button "提交" [ref=r1]')
    expect(sent.text).toContain('url: https://x.test')
    expect(sent.text).not.toContain('elements:')
  })
})

describe('a command arriving right after the tab is woken up', () => {
  it('waits for the webview to register instead of failing as "not ready"', async () => {
    // 面板刚被叫起来（AI 调工具 → 服务端请客户端开页签）时，命令可能比
    // <webview> 的 ref 回调来得早。这条钉的是「等一下再跑」。
    const handlers: Array<(event: string, data: unknown) => void> = []
    const uninstall = installBrowserListeners((h) => {
      handlers.push(h)
      return () => {}
    })
    handlers[0]('browser_command', { id: 'w2', name: 'snapshot' })
    // 网页视图在命令到达之后才挂上来（下一轮渲染）。
    // The registration is deferred by one macrotask on purpose (the command
    // arrives BEFORE the <webview> ref callback); wait for the result POST
    // rather than sleeping past the panel's readiness poll.
    setTimeout(() => registerWebview(fakeWebview()), 20)
    await vi.waitFor(() => {
      const sent = apiPost.mock.calls.find((c) => c[0] === '/api/browser/result')
      expect(sent).toBeDefined()
      expect((sent![1] as { ok: boolean }).ok).toBe(true)
    }, { timeout: 5000 })
    uninstall()
  })
})

// ── 标签动作（tabs / tab / new_tab / close_tab）───────────────────────────

import { registerTabBridge, type BrowserTabInfo } from '@/composables/useBrowserPanel'

describe('tab commands', () => {
  const tabs: BrowserTabInfo[] = [
    { id: 'tab-1', title: '首页', url: 'https://a.test/', active: true },
    { id: 'tab-2', title: '详情', url: 'https://b.test/', active: false },
  ]

  function installBridge(overrides: Partial<{
    list: () => BrowserTabInfo[]
    switchTo: (id: string) => boolean
    open: (url?: string) => { ok: boolean; tabId?: string; error?: string }
    close: (id: string) => boolean
  }> = {}) {
    registerTabBridge({
      list: () => tabs,
      switchTo: (id) => tabs.some((t) => t.id === id),
      open: () => ({ ok: true, tabId: 'tab-3' }),
      close: (id) => tabs.some((t) => t.id === id),
      ...overrides,
    })
  }

  it('tabs lists every tab with its id, title, url and the active mark', async () => {
    installBridge()
    registerWebview(fakeWebview())
    await handleCommand({ id: 't1', name: 'tabs' })
    const sent = apiPost.mock.calls.find((c) => c[0] === '/api/browser/result')![1] as { ok: boolean; text: string }
    expect(sent.ok).toBe(true)
    expect(sent.text).toContain('tab-1')
    expect(sent.text).toContain('https://b.test/')
    expect(sent.text).toContain('(active)')
  })

  it('tab switches to the given tab and returns its snapshot', async () => {
    const switched: string[] = []
    installBridge({ switchTo: (id) => { switched.push(id); return true } })
    registerWebview(fakeWebview())
    await handleCommand({ id: 't2', name: 'tab', args: { tab_id: 'tab-2' } })
    expect(switched).toEqual(['tab-2'])
    const sent = apiPost.mock.calls.find((c) => c[0] === '/api/browser/result')![1] as { ok: boolean; text: string }
    expect(sent.ok).toBe(true)
    expect(sent.text).toContain('tab-2')
    expect(sent.text).toContain('url: https://x.test')
  })

  it('tab reports an unknown tab id instead of pretending it worked', async () => {
    installBridge()
    registerWebview(fakeWebview())
    await handleCommand({ id: 't3', name: 'tab', args: { tab_id: 'nope' } })
    const sent = apiPost.mock.calls.find((c) => c[0] === '/api/browser/result')![1] as { ok: boolean; error: string }
    expect(sent.ok).toBe(false)
    expect(sent.error).toContain('nope')
  })

  it('new_tab opens a tab and refuses a non-http url', async () => {
    let opened: string | undefined = ''
    installBridge({ open: (url) => { opened = url; return { ok: true, tabId: 'tab-3' } } })
    registerWebview(fakeWebview())
    await handleCommand({ id: 't4', name: 'new_tab', args: { url: 'https://c.test/' } })
    expect(opened).toBe('https://c.test/')
    const ok = apiPost.mock.calls.find((c) => c[0] === '/api/browser/result')![1] as { ok: boolean }
    expect(ok.ok).toBe(true)

    apiPost.mockClear()
    await handleCommand({ id: 't5', name: 'new_tab', args: { url: 'javascript:alert(1)' } })
    const bad = apiPost.mock.calls.find((c) => c[0] === '/api/browser/result')![1] as { ok: boolean; error: string }
    expect(bad.ok).toBe(false)
    expect(bad.error).toContain('http')
  })

  it('close_tab closes the tab and lists what is left', async () => {
    const closed: string[] = []
    installBridge({ close: (id) => { closed.push(id); return true } })
    registerWebview(fakeWebview())
    await handleCommand({ id: 't6', name: 'close_tab', args: { tab_id: 'tab-2' } })
    expect(closed).toEqual(['tab-2'])
    const sent = apiPost.mock.calls.find((c) => c[0] === '/api/browser/result')![1] as { ok: boolean; text: string }
    expect(sent.ok).toBe(true)
    expect(sent.text).toContain('tab-1')
  })

  it('reports tab management unavailable when no bridge is registered', async () => {
    registerTabBridge(null)
    await handleCommand({ id: 't7', name: 'tabs' })
    const sent = apiPost.mock.calls.find((c) => c[0] === '/api/browser/result')![1] as { ok: boolean; error: string }
    expect(sent.ok).toBe(false)
    expect(sent.error).toContain('标签管理不可用')
  })

  it('tells the AI when a click opened a new tab', async () => {
    // 桌面端点击走了驱动桥；这里用「有 browserAction」的假桥走那条路，
    // 但 click 的真实执行不重要——只验提示。
    const before = [{ id: 'tab-1', title: 'a', url: 'https://a.test/', active: true }]
    const after = [...before, { id: 'tab-2', title: 'b', url: 'https://b.test/', active: true }]
    let calls = 0
    installBridge({ list: () => (calls++ === 0 ? before : after) })
    const webview = fakeWebview({
      getWebContentsId: () => 7,
    })
    const native = {
      isNativeApp: () => true,
      isDesktopApp: () => true,
      browserAction: vi.fn(async () => ({ ok: true, text: '', error: '' })),
    }
    ;(globalThis as unknown as { window: Window }).window.ClawBenchNative = native
    registerWebview(webview)
    await handleCommand({ id: 't8', name: 'click', args: { ref: 'r1' } })
    const sent = apiPost.mock.calls.find((c) => c[0] === '/api/browser/result')![1] as { ok: boolean; text: string }
    expect(sent.ok).toBe(true)
    expect(sent.text).toContain('新开了标签')
    expect(sent.text).toContain('tab-2')
    delete (globalThis as unknown as { window: { ClawBenchNative?: unknown } }).window.ClawBenchNative
  })
})

describe('network mode (server mode)', () => {
  it('switches through the desktop bridge, remembers it, reports it and reloads', async () => {
    const reload = vi.fn()
    registerWebview(fakeWebview({ reload }))
    const browserNetworkMode = vi.fn(async () => true)
    ;(globalThis as unknown as { window: { ClawBenchNative?: unknown } }).window.ClawBenchNative = {
      isNativeApp: () => true,
      isDesktopApp: () => true,
      browserNetworkMode,
    }
    await handleCommand({ id: 'm1', name: 'set_mode', args: { mode: 'server' } })
    expect(browserNetworkMode).toHaveBeenCalledWith('server')
    expect(useBrowserPanel().networkMode.value).toBe('server')
    expect(localStorage.getItem('clawbench_browser_network_mode')).toBe('server')
    expect(apiPost).toHaveBeenCalledWith('/api/browser/mode', { client_id: 'dev-1', mode: 'server' })
    expect(reload).toHaveBeenCalled()
    const sent = apiPost.mock.calls.find((c) => c[0] === '/api/browser/result')![1] as { ok: boolean; text: string }
    expect(sent.ok).toBe(true)
    expect(sent.text).toContain('服务端模式')
    delete (globalThis as unknown as { window: { ClawBenchNative?: unknown } }).window.ClawBenchNative
  })

  it('reports a clear failure when the client has no server mode (android / old shell)', async () => {
    await handleCommand({ id: 'm2', name: 'set_mode', args: { mode: 'server' } })
    const sent = apiPost.mock.calls.find((c) => c[0] === '/api/browser/result')![1] as { ok: boolean; error: string }
    expect(sent.ok).toBe(false)
    expect(sent.error).toContain('桌面客户端')
    expect(useBrowserPanel().networkMode.value).toBe('client')
  })

  it('rejects an unknown mode without touching the bridge', async () => {
    const browserNetworkMode = vi.fn(async () => true)
    ;(globalThis as unknown as { window: { ClawBenchNative?: unknown } }).window.ClawBenchNative = {
      isNativeApp: () => true,
      isDesktopApp: () => true,
      browserNetworkMode,
    }
    await handleCommand({ id: 'm3', name: 'set_mode', args: { mode: 'sideways' } })
    expect(browserNetworkMode).not.toHaveBeenCalled()
    const sent = apiPost.mock.calls.find((c) => c[0] === '/api/browser/result')![1] as { ok: boolean; error: string }
    expect(sent.ok).toBe(false)
    delete (globalThis as unknown as { window: { ClawBenchNative?: unknown } }).window.ClawBenchNative
  })

  it('keeps the mode when the bridge refuses the switch', async () => {
    const browserNetworkMode = vi.fn(async () => false)
    ;(globalThis as unknown as { window: { ClawBenchNative?: unknown } }).window.ClawBenchNative = {
      isNativeApp: () => true,
      isDesktopApp: () => true,
      browserNetworkMode,
    }
    await handleCommand({ id: 'm4', name: 'set_mode', args: { mode: 'server' } })
    expect(useBrowserPanel().networkMode.value).toBe('client')
    const sent = apiPost.mock.calls.find((c) => c[0] === '/api/browser/result')![1] as { ok: boolean }
    expect(sent.ok).toBe(false)
    delete (globalThis as unknown as { window: { ClawBenchNative?: unknown } }).window.ClawBenchNative
  })
})

describe('restoring the persisted network mode', () => {
  it('re-applies server mode to the main process on mount', async () => {
    const browserNetworkMode = vi.fn(async () => true)
    ;(globalThis as unknown as { window: { ClawBenchNative?: unknown } }).window.ClawBenchNative = {
      isNativeApp: () => true,
      isDesktopApp: () => true,
      browserNetworkMode,
    }
    localStorage.setItem('clawbench_browser_network_mode', 'server')
    // 模拟一次「客户端重启」：主进程是客户端模式，但 localStorage 记着服务端模式。
    await restoreNetworkMode()
    expect(browserNetworkMode).toHaveBeenCalledWith('server')
    delete (globalThis as unknown as { window: { ClawBenchNative?: unknown } }).window.ClawBenchNative
  })

  it('does nothing when the persisted mode is client', async () => {
    const browserNetworkMode = vi.fn(async () => true)
    ;(globalThis as unknown as { window: { ClawBenchNative?: unknown } }).window.ClawBenchNative = {
      isNativeApp: () => true,
      isDesktopApp: () => true,
      browserNetworkMode,
    }
    localStorage.setItem('clawbench_browser_network_mode', 'client')
    await restoreNetworkMode()
    expect(browserNetworkMode).not.toHaveBeenCalled()
    delete (globalThis as unknown as { window: { ClawBenchNative?: unknown } }).window.ClawBenchNative
  })
})
