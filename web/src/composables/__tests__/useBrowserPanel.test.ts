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
  installBrowserListeners,
  registerWebview,
  releaseBrowser,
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
    expect(apiPost).toHaveBeenCalledWith('/api/browser/claim', { client_id: 'dev-1' })
    expect(useBrowserPanel().claimed.value).toBe(true)
  })

  it('records the failure when the claim is refused', async () => {
    apiPost.mockRejectedValueOnce(new Error('boom'))
    await claimBrowser()
    expect(useBrowserPanel().claimed.value).toBe(false)
    expect(useBrowserPanel().lastError.value).toContain('boom')
  })

  it('release drops the claim and tells the server', async () => {
    await claimBrowser()
    apiPost.mockReset()
    await releaseBrowser()
    expect(useBrowserPanel().claimed.value).toBe(false)
    expect(apiPost).toHaveBeenCalledWith('/api/browser/release', { client_id: 'dev-1' })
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
    // Two listeners: the command channel and the "you were taken over" notice.
    expect(handlers).toHaveLength(2)

    handlers[0]('browser_command', { id: 'w1', name: 'snapshot' })
    // handleCommand is async; let its promise chain run.
    await new Promise((r) => setTimeout(r, 0))
    expect(apiPost).toHaveBeenCalledWith('/api/browser/result', expect.objectContaining({ id: 'w1' }))
    uninstall()
  })

  it('drops the claim when another device takes over', () => {
    let handler: ((event: string, data: unknown) => void) | null = null
    const uninstall = installBrowserListeners((h) => {
      handler = h
      return () => {}
    })
    useBrowserPanel().claimed.value = true
    handler!('browser_owner_changed', { reason: 'taken_over' })
    expect(useBrowserPanel().claimed.value).toBe(false)
    expect(useBrowserPanel().lastError.value).toContain('另一台设备')
    uninstall()
  })

  it('ignores unrelated events', async () => {
    let handler: ((event: string, data: unknown) => void) | null = null
    const uninstall = installBrowserListeners((h) => {
      handler = h
      return () => {}
    })
    handler!('session_update', { session_id: 's1' })
    await new Promise((r) => setTimeout(r, 0))
    expect(apiPost).not.toHaveBeenCalled()
    uninstall()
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
    setTimeout(() => registerWebview(fakeWebview()), 20)
    await new Promise((r) => setTimeout(r, 120))
    const sent = apiPost.mock.calls.find((c) => c[0] === '/api/browser/result')
    expect(sent).toBeDefined()
    expect((sent![1] as { ok: boolean }).ok).toBe(true)
    uninstall()
  })
})
