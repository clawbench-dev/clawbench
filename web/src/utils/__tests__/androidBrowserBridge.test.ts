import { describe, it, expect, vi, beforeEach, afterEach } from 'vitest'

/**
 * 安卓内嵌浏览器的桥：把原生那几个同步方法包成和桌面 `<webview>` 一样的形状。
 *
 * 这里钉的是「形状」：`useBrowserPanel` 只认 `WebviewElement` 那几个方法，所以
 * 安卓视图必须给出同名同语义的方法，异步的两件事（执行脚本、截图）要按 reqId
 * 等原生回调。
 */

const nativeCalls: Array<{ name: string; args: unknown[] }> = []
let nativeBridge: Record<string, unknown> | undefined

vi.mock('@/utils/clawbenchNative', () => ({
  getNative: () => nativeBridge,
  isDesktopApp: () => false,
}))

import {
  _resetAndroidBrowserForTest,
  androidBrowserBridge,
  createAndroidBrowserView,
  hideAndroidBrowser,
  installAndroidBrowserResultHook,
  isAndroidBrowserHost,
  type AndroidBrowserState,
} from '@/utils/androidBrowserBridge'

function installBridge(extra: Record<string, unknown> = {}) {
  nativeBridge = {
    browserShow: (tabId: string, rect: string) => nativeCalls.push({ name: 'show', args: [tabId, rect] }),
    browserHide: () => nativeCalls.push({ name: 'hide', args: [] }),
    browserCloseTab: (tabId: string) => nativeCalls.push({ name: 'closeTab', args: [tabId] }),
    browserLoad: (tabId: string, url: string) => nativeCalls.push({ name: 'load', args: [tabId, url] }),
    browserReload: (tabId: string) => nativeCalls.push({ name: 'reload', args: [tabId] }),
    browserGoBack: (tabId: string) => nativeCalls.push({ name: 'goBack', args: [tabId] }),
    browserGoForward: (tabId: string) => nativeCalls.push({ name: 'goForward', args: [tabId] }),
    browserState: (tabId: string) => JSON.stringify({
      tabId, url: 'https://example.com/', title: 'Example', canGoBack: true, canGoForward: false, loading: false, error: '',
    }),
    browserEval: (tabId: string, reqId: string, code: string) =>
      nativeCalls.push({ name: 'eval', args: [tabId, reqId, code] }),
    browserCapture: (tabId: string, reqId: string) =>
      nativeCalls.push({ name: 'capture', args: [tabId, reqId] }),
    ...extra,
  }
}

beforeEach(() => {
  nativeCalls.length = 0
  nativeBridge = undefined
  _resetAndroidBrowserForTest()
})

afterEach(() => {
  delete (window as unknown as { __clawbenchBrowserResult?: unknown }).__clawbenchBrowserResult
})

describe('isAndroidBrowserHost', () => {
  it('is false without the bridge (plain browser / jsdom)', () => {
    expect(isAndroidBrowserHost()).toBe(false)
  })

  it('is false on an older Android shell without the browser bridge', () => {
    // 老版本安卓壳没有 browserShow —— 页签不该出现（否则点进去是一片空白）。
    nativeBridge = { browserHide: () => {} }
    expect(isAndroidBrowserHost()).toBe(false)
  })

  it('is true when the native bridge exposes browserShow', () => {
    installBridge()
    expect(isAndroidBrowserHost()).toBe(true)
  })
})

describe('createAndroidBrowserView', () => {
  it('passes the search direction to ArkWeb without changing Android method arity', () => {
    const browserFind = vi.fn()
    installBridge({ browserFind })
    const android = createAndroidBrowserView('tab-1')
    android.findInPage('query', true)
    expect(browserFind).toHaveBeenCalledWith('tab-1', 'query')
    android.close()

    installBridge({ browserFind, getHostPlatform: () => 'harmonyos' })
    const harmony = createAndroidBrowserView('tab-2')
    harmony.findInPage('query', true)
    harmony.findInPage('query')
    harmony.findInPage('query', false, true)
    expect(browserFind).toHaveBeenNthCalledWith(2, 'tab-2', 'query', true, false)
    expect(browserFind).toHaveBeenNthCalledWith(3, 'tab-2', 'query', false, false)
    expect(browserFind).toHaveBeenNthCalledWith(4, 'tab-2', 'query', false, true)
    harmony.close()
  })

  it('forwards the synchronous calls to the native bridge', () => {
    installBridge()
    const view = createAndroidBrowserView('tab-1')
    view.loadURL('https://example.com')
    view.reload()
    view.goBack()
    view.goForward()
    expect(nativeCalls.map((c) => c.name)).toEqual(['load', 'reload', 'goBack', 'goForward'])
    expect(nativeCalls[0].args).toEqual(['tab-1', 'https://example.com'])
  })

  it('positions the native view where the panel says', () => {
    installBridge()
    const view = createAndroidBrowserView('tab-1')
    view.show({ x: 10, y: 20, w: 300, h: 400, dpr: 2 })
    expect(nativeCalls[0].name).toBe('show')
    expect(nativeCalls[0].args[0]).toBe('tab-1')
    expect(JSON.parse(String(nativeCalls[0].args[1]))).toEqual({ x: 10, y: 20, w: 300, h: 400, dpr: 2 })
  })

  it('reads url / title / back state from the native state', () => {
    installBridge()
    const view = createAndroidBrowserView('tab-1')
    view.readState()
    expect(view.getURL()).toBe('https://example.com/')
    expect(view.getTitle()).toBe('Example')
    expect(view.canGoBack()).toBe(true)
    expect(view.canGoForward()).toBe(false)
  })

  it('runs a script and resolves with the native reply', async () => {
    installBridge()
    const uninstall = installAndroidBrowserResultHook()
    const view = createAndroidBrowserView('tab-1')
    const p = view.executeJavaScript('return 42')
    expect(nativeCalls[0].name).toBe('eval')
    const reqId = String(nativeCalls[0].args[1])
    ;(window as unknown as { __clawbenchBrowserResult: (id: string, v: unknown) => void })
      .__clawbenchBrowserResult(reqId, { ok: true, value: 42 })
    await expect(p).resolves.toBe(42)
    uninstall()
  })

  it('rejects when the native side reports a failure', async () => {
    installBridge()
    installAndroidBrowserResultHook()
    const view = createAndroidBrowserView('tab-1')
    const p = view.executeJavaScript('boom')
    const reqId = String(nativeCalls[0].args[1])
    ;(window as unknown as { __clawbenchBrowserResult: (id: string, v: unknown) => void })
      .__clawbenchBrowserResult(reqId, { ok: false, error: 'notReady' })
    await expect(p).rejects.toThrow('notReady')
  })

  it('returns a data URL for a screenshot', async () => {
    installBridge()
    installAndroidBrowserResultHook()
    const view = createAndroidBrowserView('tab-1')
    const p = view.capturePage()
    const reqId = String(nativeCalls[0].args[1])
    ;(window as unknown as { __clawbenchBrowserResult: (id: string, v: unknown) => void })
      .__clawbenchBrowserResult(reqId, { ok: true, image: 'AAAA' })
    const shot = await p
    expect(shot.toDataURL?.()).toBe('data:image/jpeg;base64,AAAA')
  })

  it('reports state changes pushed by the native side', () => {
    installBridge()
    const view = createAndroidBrowserView('tab-1')
    const seen: AndroidBrowserState[] = []
    view.onState((s) => seen.push(s))
    const detail: AndroidBrowserState = {
      tabId: 'tab-1', url: 'https://a.test/', title: 'A', canGoBack: false, canGoForward: true, loading: false, error: '',
    }
    window.dispatchEvent(new CustomEvent('browser_state', { detail }))
    expect(seen).toHaveLength(1)
    expect(seen[0].url).toBe('https://a.test/')
    expect(view.canGoForward()).toBe(true)
  })

  it('ignores state meant for another tab', () => {
    installBridge()
    const view = createAndroidBrowserView('tab-1')
    const seen: AndroidBrowserState[] = []
    view.onState((s) => seen.push(s))
    window.dispatchEvent(new CustomEvent('browser_state', {
      detail: { tabId: 'tab-2', url: 'https://b.test/', title: 'B', canGoBack: false, canGoForward: false, loading: false, error: '' },
    }))
    expect(seen).toHaveLength(0)
  })

  it('closes the native view and stops listening on close()', () => {
    installBridge()
    const view = createAndroidBrowserView('tab-1')
    view.close()
    expect(nativeCalls.map((c) => c.name)).toContain('closeTab')
    // 关掉之后原生再推这个标签的状态也不该有反应。
    const seen: AndroidBrowserState[] = []
    view.onState((s) => seen.push(s))
    window.dispatchEvent(new CustomEvent('browser_state', {
      detail: { tabId: 'tab-1', url: 'https://x.test/', title: 'X', canGoBack: false, canGoForward: false, loading: false, error: '' },
    }))
    expect(seen).toHaveLength(0)
  })
})

describe('hideAndroidBrowser', () => {
  it('asks the native side to hide every view', () => {
    installBridge()
    hideAndroidBrowser()
    expect(nativeCalls.map((c) => c.name)).toEqual(['hide'])
  })

  it('is a no-op when the bridge is absent', () => {
    expect(() => hideAndroidBrowser()).not.toThrow()
  })
})

describe('androidBrowserBridge', () => {
  it('returns undefined when there is no native host', () => {
    expect(androidBrowserBridge()).toBeUndefined()
  })
})
