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
  setPaused,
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

describe('pause / resume', () => {
  it('sends paused=true and adopts the server answer', async () => {
    apiPost.mockResolvedValueOnce({ owner: 'dev-1', paused: true })
    await setPaused(true)
    expect(apiPost).toHaveBeenCalledWith('/api/browser/control', { paused: true })
    expect(useBrowserPanel().paused.value).toBe(true)
  })

  it('adopts paused=false when resuming', async () => {
    apiPost.mockResolvedValueOnce({ owner: 'dev-1', paused: false })
    await setPaused(false)
    expect(useBrowserPanel().paused.value).toBe(false)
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
