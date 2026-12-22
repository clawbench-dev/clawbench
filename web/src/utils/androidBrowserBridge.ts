import { getNative, isDesktopApp as detectDesktopApp } from '@/utils/clawbenchNative'

/**
 * 安卓上的内嵌浏览器桥：页签界面是前端那一套（标签条、工具条、地址栏、空
 * 状态），网页本身是安卓原生盖上去的一块 WebView。
 *
 * 为什么要有这一层：桌面端用的是 Electron 的 `<webview>` 元素（一个 HTML 标签，
 * 前端直接调它的方法）；安卓的 WebView 里放不了另一个 WebView，只能由原生把
 * 一块 WebView 摆在前端量好的空白区上。对 `useBrowserPanel` 来说两者要长得
 * 一样——都实现 `WebviewElement`——所以这里把原生的同步桥包成同样的形状：
 *
 *  - 同步方法（`loadURL` 的副作用、`goBack`、`getURL`…）直接调原生；
 *  - 异步的两件事（`executeJavaScript`、`capturePage`）原生做不到「返回一个
 *    Promise」，只能回调：这里发一个 reqId 过去，等原生经
 *    `window.__clawbenchBrowserResult(reqId, payload)` 回来；
 *  - 状态变化（网址、标题、能否前进后退）原生派 `browser_state` 事件，这里
 *    翻译成 `WebviewElement` 的监听回调。
 */

/** 原生桥里与浏览器有关的那几个方法（安卓的 `AndroidNative`）。 */
interface AndroidBrowserBridge {
  getHostPlatform?(): string
  browserShow?(tabId: string, rectJson: string): void
  browserHide?(): void
  browserCloseTab?(tabId: string): void
  browserLoad?(tabId: string, url: string): void
  browserReload?(tabId: string): void
  browserStop?(tabId: string): void
  browserFind?(tabId: string, query: string, backwards?: boolean, repeat?: boolean): void
  browserGoBack?(tabId: string): void
  browserGoForward?(tabId: string): void
  browserState?(tabId: string): string
  browserEval?(tabId: string, reqId: string, code: string): void
  browserCapture?(tabId: string, reqId: string): void
  /** 全部标签的列表（JSON 数组）——AI 的 browser_tabs 走它，不经过前端面板。 */
  browserTabs?(): string
  /** 切到某个标签（AI 的 browser_tab）。 */
  browserTabSwitch?(tabId: string): void
  /** 新开一个标签（AI 的 browser_new_tab）；返回新标签 id，没开成返回空串。 */
  browserNewTab?(url: string): string
}

/** 原生推来的状态（`browser_state` 事件）。 */
export interface AndroidBrowserState {
  tabId: string
  url: string
  title: string
  canGoBack: boolean
  canGoForward: boolean
  loading: boolean
  error: string
  /** 页内查找结果（"3/12" / "0"；空 = 没在查找）。 */
  findCount?: string
  /** 网页图标（data:image/png;base64,…；空 = 还没有）。 */
  favicon?: string
}

/** 原生交回的一次异步结果。 */
interface AndroidBrowserResult {
  ok?: boolean
  value?: unknown
  image?: string
  error?: string
}

/** 这台机器上的浏览器页签是不是走安卓原生视图。 */
export function isAndroidBrowserHost(): boolean {
  try {
    const native = getNative() as unknown as AndroidBrowserBridge | undefined
    if (!native || typeof native.browserShow !== 'function') return false
    // 桌面壳也有同名方法吗？没有——但保险起见：桌面端用 `<webview>`。
    return !detectDesktopApp()
  } catch {
    return false
  }
}

/** 原生桥（拿不到就是 undefined）。 */
export function androidBrowserBridge(): AndroidBrowserBridge | undefined {
  return getNative() as unknown as AndroidBrowserBridge | undefined
}

// ── 异步请求的应答表 ──────────────────────────────────────────────────────
//
// 原生回来时只知道 reqId：这里记着「这个 id 在等什么」，回来时 resolve 掉。

interface PendingReq {
  resolve: (v: unknown) => void
  reject: (e: Error) => void
}

const pending = new Map<string, PendingReq>()
let reqSeq = 0

/** 发一个异步请求给原生，等它回调。 */
function ask(reqId: string, send: (id: string) => void): Promise<AndroidBrowserResult> {
  return new Promise<AndroidBrowserResult>((resolve, reject) => {
    pending.set(reqId, { resolve: resolve as (v: unknown) => void, reject })
    try {
      send(reqId)
    } catch (err) {
      pending.delete(reqId)
      reject(err instanceof Error ? err : new Error(String(err)))
    }
  })
}

function nextReqId(): string {
  reqSeq += 1
  return `r${reqSeq}`
}

/** 原生回调的入口：`window.__clawbenchBrowserResult(reqId, payload)`。 */
export function installAndroidBrowserResultHook(): () => void {
  const w = window as unknown as {
    __clawbenchBrowserResult?: (reqId: string, payload: AndroidBrowserResult) => void
  }
  const previous = w.__clawbenchBrowserResult
  w.__clawbenchBrowserResult = (reqId, payload) => {
    const p = pending.get(reqId)
    if (!p) return
    pending.delete(reqId)
    p.resolve(payload)
  }
  return () => {
    if (previous) w.__clawbenchBrowserResult = previous
    else delete w.__clawbenchBrowserResult
  }
}

/**
 * 一个安卓标签对应的「假 webview」：接口与桌面端的 `<webview>` 元素一致，
 * `useBrowserPanel` 不用知道自己在哪个平台。
 */
export interface AndroidBrowserTabView {
  tabId: string
  /** 原生报来的状态（给面板用）。 */
  onState(listener: (state: AndroidBrowserState) => void): () => void
  /** 与 `<webview>` 同形状的方法。 */
  loadURL(url: string): Promise<void>
  executeJavaScript(code: string): Promise<unknown>
  goBack(): void
  goForward(): void
  reload(): void
  /** 停止加载（与 `<webview>` 的 stop() 同名）。 */
  stop(): void
  canGoBack(): boolean
  canGoForward(): boolean
  getURL(): string
  getTitle(): string
  capturePage(): Promise<{ toDataURL?: (opts?: { quality?: number }) => string }>
  insertCSS(css: string): Promise<string>
  /** 与 `<webview>` 同名的导航事件（只有 did-stop-loading 与 did-navigate 有用）。 */
  addEventListener(type: string, listener: (ev: Event) => void): void
  /** 把网页视图摆到前端量好的空白区上（显示）。 */
  show(rect: { x: number; y: number; w: number; h: number; dpr: number }): void
  /** 关掉（释放原生 WebView）。 */
  close(): void
  /** 页内查找（结果从 state 的 findCount 回来）。`repeat` 表示同一查询的再次查找（跳下一个）。 */
  findInPage(query: string, backwards?: boolean, repeat?: boolean): void
  /** 读一次当前状态（原生可能还没来得及推事件）。 */
  readState(): AndroidBrowserState | null
}

/** 建一个安卓标签视图。tabId 是前端生成的标签 id（`tab-1` 之类）。 */
export function createAndroidBrowserView(tabId: string): AndroidBrowserTabView {
  const bridge = androidBrowserBridge()
  const listeners = new Set<(state: AndroidBrowserState) => void>()
  /** 与 `<webview>` 同名的 DOM 事件监听（useBrowserPanel 的 settle 用）。 */
  const domListeners = new Map<string, Array<(ev: Event) => void>>()
  let lastState: AndroidBrowserState | null = null

  const fire = (type: string) => {
    for (const fn of domListeners.get(type) ?? []) {
      try {
        fn(new Event(type))
      } catch {
        // 监听器自己抛错不该影响状态更新。
      }
    }
  }

  const applyState = (s: AndroidBrowserState | null) => {
    if (!s) return
    const prev = lastState
    lastState = s
    for (const l of listeners) l(s)
    if (prev && prev.url !== s.url) fire('did-navigate')
    if (prev && prev.loading && !s.loading) fire('did-stop-loading')
  }

  const onEvent = (ev: Event) => {
    const detail = (ev as CustomEvent<AndroidBrowserState>).detail
    if (!detail || detail.tabId !== tabId) return
    applyState(detail)
  }
  window.addEventListener('browser_state', onEvent)

  const view: AndroidBrowserTabView = {
    tabId,
    onState(listener) {
      listeners.add(listener)
      if (lastState) listener(lastState)
      return () => listeners.delete(listener)
    },
    loadURL(url) {
      bridge?.browserLoad?.(tabId, url)
      return Promise.resolve()
    },
    async executeJavaScript(code) {
      if (!bridge?.browserEval) throw new Error('安卓浏览器桥不可用')
      const res = await ask(nextReqId(), (id) => bridge.browserEval!(tabId, id, code))
      if (res.ok === false) throw new Error(res.error || 'executeJavaScript failed')
      return res.value
    },
    goBack() {
      bridge?.browserGoBack?.(tabId)
    },
    goForward() {
      bridge?.browserGoForward?.(tabId)
    },
    reload() {
      bridge?.browserReload?.(tabId)
    },
    stop() {
      bridge?.browserStop?.(tabId)
    },
    canGoBack() {
      return lastState?.canGoBack === true
    },
    canGoForward() {
      return lastState?.canGoForward === true
    },
    getURL() {
      return lastState?.url ?? ''
    },
    getTitle() {
      return lastState?.title ?? ''
    },
    async capturePage() {
      if (!bridge?.browserCapture) throw new Error('安卓浏览器桥不可用')
      const res = await ask(nextReqId(), (id) => bridge.browserCapture!(tabId, id))
      if (res.ok === false || !res.image) throw new Error(res.error || '截图失败')
      const dataUrl = `data:image/jpeg;base64,${res.image}`
      return { toDataURL: () => dataUrl }
    },
    async insertCSS() {
      // 安卓这边没有 insertCSS；注入脚本走 executeJavaScript，用不到它。
      return ''
    },
    addEventListener(type, listener) {
      const arr = domListeners.get(type) ?? []
      arr.push(listener)
      domListeners.set(type, arr)
    },
    show(rect) {
      bridge?.browserShow?.(tabId, JSON.stringify(rect))
    },
    findInPage(query, backwards = false, repeat = false) {
      // Android's JavascriptInterface requires exactly two arguments.
      if (bridge?.getHostPlatform?.() === 'harmonyos') bridge.browserFind?.(tabId, query, backwards, repeat)
      else bridge?.browserFind?.(tabId, query)
    },
    close() {
      window.removeEventListener('browser_state', onEvent)
      listeners.clear()
      bridge?.browserCloseTab?.(tabId)
    },
    readState() {
      try {
        const raw = bridge?.browserState?.(tabId)
        if (!raw || raw === '{}') return null
        const parsed = JSON.parse(raw) as AndroidBrowserState
        if (parsed && parsed.tabId === tabId) {
          applyState(parsed)
          return parsed
        }
      } catch {
        // 读不到状态不影响使用。
      }
      return null
    },
  }
  return view
}

/**
 * 把所有浏览器视图藏起来（切走页签、关掉页签、标签还是空白时）。
 *
 * 原生只有一个「全部藏起来」的开关；按标签藏是 `show` 负责的——显示一个就
 * 把其它的藏起来。
 */
export function hideAndroidBrowser(): void {
  androidBrowserBridge()?.browserHide?.()
}

/** 测试用：清掉还在等应答的请求。 */
export function _resetAndroidBrowserForTest(): void {
  pending.clear()
  reqSeq = 0
}
