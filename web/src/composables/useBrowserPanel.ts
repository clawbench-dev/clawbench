import { ref } from 'vue'
import { apiPost } from '@/utils/api'
import { getNative, getNativeHostPlatform } from '@/utils/clawbenchNative'
import { appLog } from '@/utils/appLog'
import {
  appendErrorsToSnapshot,
  buildAriaSnapshotScript,
  buildSnapshotScript,
  clickScript,
  drainErrorsScript,
  evaluateScript,
  formatAriaSnapshot,
  formatSnapshot,
  highlightScript,
  findScript,
  hoverScript,
  installErrorCollectorScript,
  pressScript,
  scrollScript,
  selectScript,
  typeScript,
  waitScript,
} from '@/utils/browserScripts'

const TAG = 'BrowserPanel'

/**
 * 浏览器页签的状态机：认领、执行命令、回传结果。
 *
 * 服务端把命令经 WS 推过来（`browser_command`），这里拿 `<webview>` 的
 * `executeJavaScript` 跑注入脚本，跑完把结果 POST 回 `/api/browser/result`。
 * 服务端那一侧见 internal/plugin/browser。
 */

/** 服务端推来的一条命令。字段名是前后端约定。 */
export interface BrowserCommand {
  id: string
  name: string
  args?: Record<string, unknown>
}

/** 客户端 id（与 WS 连接用同一个）。 */
function clientId(): string {
  try {
    return localStorage.getItem('clawbench_client_id') || ''
  } catch {
    return ''
  }
}

/**
 * `<webview>` 元素在 TypeScript 里没有全局类型（Electron 的类型只声明在桌面
 * 端工程里），这里只写用到的几个方法。
 */
export interface WebviewElement extends HTMLElement {
  loadURL(url: string): Promise<void>
  executeJavaScript(code: string): Promise<unknown>
  goBack(): void
  goForward(): void
  reload(): void
  canGoBack(): boolean
  canGoForward(): boolean
  getURL(): string
  getTitle(): string
  capturePage(): Promise<{ toDataURL?: (opts?: { quality?: number }) => string; getSize?: () => { width: number; height: number } }>
  insertCSS(css: string): Promise<string>
  addEventListener(type: string, listener: (ev: Event) => void): void
  /** `<webview>` 才有：这个页面对应的 webContents 编号（主进程的 CDP 驱动拿它找人）。 */
  getWebContentsId?(): number
}

/**
 * 安卓上「网页活在原生浏览器页面里」时用的替身视图。
 *
 * 主界面里已经没有浏览器页签（内置那个在安卓上永远不出现），面板不挂载时
 * `currentWebview` 是空的，但 AI 的 browser_* 命令仍要能跑：网页在原生那一页
 * 里，标签由它自己管。这个替身把命令层用到的几个方法转给原生桥（标签 id 传空
 * 串——原生那边认不得就落到当前标签），于是注入脚本、截图、导航这些逻辑一行
 * 都不用改。
 *
 * 只有浏览器页面真开着、并且桥上有那几个方法时才返回（老壳 / 页面没开时返回
 * null，命令照旧报「还没准备好」）。
 */
function androidNativeWebview(): WebviewElement | null {
  let native: {
    browserEval?: (tabId: string, reqId: string, code: string) => void
    browserCapture?: (tabId: string, reqId: string) => void
    browserLoad?: (tabId: string, url: string) => void
    browserGoBack?: (tabId: string) => void
    browserReload?: (tabId: string) => void
    browserState?: (tabId: string) => string
  } | undefined
  try {
    native = getNative() as unknown as typeof native
  } catch {
    return null
  }
  if (!native || typeof native.browserEval !== 'function') return null

  // 原生交回结果走 window.__clawbenchBrowserResult（由 androidBrowserBridge 装）。
  const pending = new Map<string, (v: unknown) => void>()
  let seq = 0
  const ask = (send: (reqId: string) => void): Promise<Record<string, unknown>> =>
    new Promise((resolve) => {
      const reqId = `a${++seq}`
      pending.set(reqId, resolve as (v: unknown) => void)
      const w = window as unknown as {
        __clawbenchBrowserResult?: (id: string, payload: unknown) => void
      }
      const prev = w.__clawbenchBrowserResult
      w.__clawbenchBrowserResult = (id, payload) => {
        const cb = pending.get(id)
        if (cb) {
          pending.delete(id)
          cb(payload)
          return
        }
        prev?.(id, payload)
      }
      try {
        send(reqId)
      } catch {
        pending.delete(reqId)
        resolve({ ok: false, error: '原生桥调用失败' })
      }
    })

  const state = () => {
    try {
      const raw = native?.browserState?.('') ?? '{}'
      return JSON.parse(raw) as { url?: string; title?: string }
    } catch {
      return {}
    }
  }

  const shim = {
    loadURL: (url: string) => {
      native?.browserLoad?.('', url)
      return Promise.resolve()
    },
    executeJavaScript: async (code: string) => {
      const res = await ask((id) => native?.browserEval?.('', id, code))
      if (res.ok === false) throw new Error(String(res.error ?? 'executeJavaScript failed'))
      return res.value
    },
    goBack: () => native?.browserGoBack?.(''),
    goForward: () => {},
    reload: () => native?.browserReload?.(''),
    canGoBack: () => false,
    canGoForward: () => false,
    getURL: () => state().url ?? '',
    getTitle: () => state().title ?? '',
    capturePage: async () => {
      const res = await ask((id) => native?.browserCapture?.('', id))
      if (res.ok === false || !res.image) throw new Error(String(res.error ?? '截图失败'))
      const dataUrl = `data:image/jpeg;base64,${String(res.image)}`
      return { toDataURL: () => dataUrl }
    },
    insertCSS: async () => '',
    addEventListener: () => {},
  }
  return shim as unknown as WebviewElement
}

/** 当前页签是否被这台设备认领着（认领成功后置 true）。 */
const claimed = ref(false)
/** 有 AI 命令正在执行（界面上那盏灯亮）。 */
const busy = ref(false)
/** 上一次认领/执行失败的原因（面板顶部的一条提示）。 */
const lastError = ref('')
/**
 * 浏览器的网络模式：`client` = 请求从这台设备发出；`server` = 经 WS 隧道从
 * 服务端发出（见 docs/plans/2027-01-02-browser-server-mode-design.md）。
 *
 * 存在本机 localStorage，跟着这台设备走；模式本身由桌面主进程设（浏览器
 * 分区的代理），渲染层只是记住状态并显示出来。安卓端没有这个能力（WebView
 * 没有单页签代理接口），只能停在 client。
 */
const MODE_KEY = 'clawbench_browser_network_mode'

function loadNetworkMode(): 'client' | 'server' {
  try {
    return localStorage.getItem(MODE_KEY) === 'server' ? 'server' : 'client'
  } catch {
    return 'client'
  }
}

const networkMode = ref<'client' | 'server'>(loadNetworkMode())

/**
 * 把浏览器切到指定网络模式：调桌面主进程设分区代理，成功后记住它、报给
 * 服务端（browser_clients 的清单里要显示），并刷新当前页（代理切换后已建立
 * 的连接不会自动改道）。
 *
 * 返回 `{ok, error}`：老壳没有 `browserNetworkMode`、或主进程设置失败时
 * ok=false 并给出原因，调用方把它交回给模型 / 显示给用户。
 */
export async function restoreNetworkMode(): Promise<void> {
  // 主进程每次启动都是客户端模式（代理没设），而 localStorage 里可能记着
  // 「服务端模式」——不回放一次的话，界面和 browser_clients 都说服务端模式，
  // 实际请求还是本机直连。
  //
  // 读 localStorage 而不是内存里的 ref：挂载时两者本来就一致，但测试里会
  // 先把 ref 重置掉，再模拟一次「重启」。
  const persisted = loadNetworkMode()
  networkMode.value = persisted
  if (persisted !== 'server') return
  const native = getNative()
  if (!native?.browserNetworkMode) return
  try {
    const ok = await native.browserNetworkMode('server')
    if (!ok) appLog.w(TAG, 'restore server network mode failed')
  } catch (err) {
    appLog.w(TAG, 'restore server network mode failed', err)
  }
}

export async function applyNetworkMode(mode: 'client' | 'server'): Promise<{ ok: boolean; error: string }> {
  const native = getNative()
  if (!native?.browserNetworkMode) {
    return { ok: false, error: '服务端模式只有新版桌面客户端能做（当前客户端没有这个能力）' }
  }
  let ok: boolean
  try {
    ok = await native.browserNetworkMode(mode)
  } catch (err) {
    return { ok: false, error: err instanceof Error ? err.message : String(err) }
  }
  if (!ok) return { ok: false, error: '切换网络模式失败（详见桌面端日志）' }
  networkMode.value = mode
  try {
    localStorage.setItem(MODE_KEY, mode)
  } catch {
    // 存不下来只影响下次打开时的默认值，不影响这次。
  }
  const id = clientId()
  if (id) {
    try {
      await apiPost('/api/browser/mode', { client_id: id, mode })
    } catch (err) {
      appLog.w(TAG, 'report network mode failed', err)
    }
  }
  try {
    currentWebview?.reload?.()
  } catch {
    // 页面还没挂上 / 已销毁：刷新这一下做不了，下次导航自然会走新出口。
  }
  return { ok: true, error: '' }
}

let currentWebview: WebviewElement | null = null
let unregisterCommand: (() => void) | null = null

/**
 * 桌面端（有 CDP 驱动桥）还是安卓端（只有 executeJavaScript）。
 *
 * 桌面端把动作交给主进程执行：点击是真实的输入事件、弹窗能收能答、请求能
 * 看到。安卓端仍是「在页面里跑注入脚本」那条路（安卓的 WebView 也能跑脚本，
 * 但拿不到这些），所以两条路都留着，按桥在不在选。
 */
function driverBridge() {
  const native = getNative()
  if (!native?.browserAction) return null
  return native
}

/** 这个 `<webview>` 的 webContents 编号（主进程按它找人）。 */
function guestIdOf(webview: WebviewElement): number {
  try {
    return typeof webview.getWebContentsId === 'function' ? webview.getWebContentsId() : 0
  } catch {
    return 0
  }
}

/** 让面板组件登记它渲染的那个 `<webview>`。 */
export function registerWebview(el: WebviewElement | null): void {
  currentWebview = el
}

/** 面板里一个标签的样子（给 AI 的 browser_tabs 看）。 */
export interface BrowserTabInfo {
  /** 标签编号（`t1`、`t2`…，与 `data-tab-id` 同一个）。 */
  id: string
  title: string
  url: string
  active: boolean
}

/**
 * 面板提供给 AI 的标签操作。
 *
 * 标签是面板组件的私有状态（每个标签一个 `<webview>`，`v-show` 切显示），
 * 所以这里只登记一组回调，由面板在挂载时接上——`useBrowserPanel` 不需要
 * 知道标签怎么存。
 */
export interface BrowserTabBridge {
  list(): BrowserTabInfo[]
  switchTo(tabId: string): boolean
  open(url?: string): { ok: boolean; tabId?: string; error?: string }
  close(tabId: string): boolean
}

let tabBridge: BrowserTabBridge | null = null

/** 面板登记它的标签操作（挂载时调，卸载时传 null）。 */
export function registerTabBridge(bridge: BrowserTabBridge | null): void {
  tabBridge = bridge
}

/** 给测试用：直接看当前登记的桥。 */
export function currentTabBridge(): BrowserTabBridge | null {
  return tabBridge
}

/** 本设备是否认领成功。 */
export function isClaimed(): boolean {
  return claimed.value
}

/**
 * 这台设备的显示名与平台（认领时一起报给服务端）。
 *
 * 多台设备同时开着浏览器页签时，AI 与用户靠名字分清是哪一台：桌面端是
 * 主机名、安卓是机型（桥上的 `getDeviceName`，可选）。老壳没有那个成员时
 * 名字留空，服务端用 client_id 前 8 位兜底——分得清，只是不好念。
 */
export function deviceIdentity(): { label: string; platform: string } {
  let label: string
  try {
    label = String(getNative()?.getDeviceName?.() ?? '').trim()
  } catch {
    label = ''
  }
  return { label, platform: getNativeHostPlatform() }
}

/** 认领浏览器（页签打开 / 挂载完成时调一次）。 */
export async function claimBrowser(): Promise<void> {
  const id = clientId()
  if (!id) return
  const { label, platform } = deviceIdentity()
  try {
    await apiPost('/api/browser/claim', { client_id: id, label, platform, mode: networkMode.value })
    claimed.value = true
    lastError.value = ''
  } catch (err) {
    lastError.value = err instanceof Error ? err.message : String(err)
    appLog.w(TAG, 'claim failed', err)
  }
}

/**
 * 放弃认领（页签被关掉 / 组件被拆掉）。
 *
 * 请求带 `keepalive`：页面离开时（刷新 / 关页）这条请求仍然要送得出去——
 * 普通 fetch 会随文档销毁被浏览器取消。页面离开的那一下由面板的 `pagehide`
 * 监听调用本函数（Vue 的卸载钩子在那两个场景根本不跑）。
 *
 * 服务端还有一道兜底：客户端 WebSocket 一断就自动清掉它的认领
 * （`ws.OnClientDisconnected`，见 cmd/server/main.go）。两条一起用：
 * socket 先断的情况由服务端清，socket 还没断页面就已经走了的情况由这里清。
 */
export function releaseBrowser(): void {
  const id = clientId()
  claimed.value = false
  if (!id) return
  try {
    void fetch('/api/browser/release', {
      method: 'POST',
      headers: { 'Content-Type': 'application/json' },
      body: JSON.stringify({ client_id: id }),
      keepalive: true,
    })
      .then((resp) => {
        // 失败要留个痕迹：服务端有 socket 兜底，但排查时「这条请求到底有没有
        // 送到」是第一个要问的问题，静默吞掉就少一个线索。
        if (!resp.ok) appLog.d(TAG, `release answered ${resp.status}`)
      })
      .catch((err: unknown) => {
        // 页面已经在走了，这条请求的成败没人等：服务端的 socket 断开兜底会接手。
        appLog.d(TAG, 'release failed (ignored)', err)
      })
  } catch (err) {
    // fetch 本身抛（极少见）：同样交给服务端的兜底。
    appLog.d(TAG, 'release threw (ignored)', err)
  }
}

/** 读一次服务端状态（面板挂载时对齐一次：这台设备在不在开着页签的名单里）。 */
export async function refreshState(): Promise<void> {
  try {
    const res = await (await fetch('/api/browser/state')).json() as {
      clients?: Array<{ client_id?: string; tab_open?: boolean }>
    }
    const me = clientId()
    const mine = (res.clients ?? []).find((c) => c.client_id === me)
    claimed.value = !!mine?.tab_open
  } catch {
    // 状态读不到不影响使用：认领会自己再发一次。
  }
}

/** 把一次执行的结果交回服务端。 */
async function postResult(id: string, ok: boolean, text: string, error = '', image?: string): Promise<void> {
  try {
    const body: Record<string, unknown> = { id, ok, text, error }
    if (image) body.image_base64 = image
    await apiPost('/api/browser/result', body)
  } catch (err) {
    // 交不回去（多半是已经超时了）：记一条日志，别再抛——服务端已经在等
    // 超时或已经给了模型一个结论。
    appLog.w(TAG, 'result not delivered', err)
  }
}

/** 等页面安静下来：加载停稳后再等一小段，让 JS 渲染出内容。 */
function settle(webview: WebviewElement, grace = 300): Promise<void> {
  return new Promise((resolve) => {
    let done = false
    const finish = () => {
      if (done) return
      done = true
      resolve()
    }
    webview.addEventListener('did-stop-loading', () => {
      setTimeout(finish, grace)
    })
    // 页面根本没在加载（大多数动作）：500ms 后自己收尾。
    setTimeout(finish, 500)
  })
}

/**
 * 确保页面里装了错误收集器（幂等：页面自己用 `__clawbenchErrors` 做标记）。
 *
 * 每次动作前调一次：页面刚加载完时收集器还没装，装晚了会漏掉加载期的报错。
 */
async function ensureErrorCollector(webview: WebviewElement): Promise<void> {
  try {
    await webview.executeJavaScript(installErrorCollectorScript())
  } catch {
    // 收集器装不上（页面还没就绪）不影响主流程：下一张快照里少一段错误而已。
  }
}

/**
 * 取一次快照（执行注入脚本），顺带把页面报的错误附在末尾。
 *
 * 桌面端走无障碍树（`snapshotTree`）：整页元素都看得到、带层级和状态。
 * 安卓端仍是老那套「自己列 10 类元素」的快照——安卓的 WebView 拿不到
 * 无障碍树，页面里的脚本也读不到它（那是给读屏软件的，不给页面）。
 */
async function snapshot(webview: WebviewElement): Promise<string> {
  const text = driverBridge()?.browserAction
    ? await snapshotTree(webview)
    : formatSnapshot(await webview.executeJavaScript(buildSnapshotScript(200, 2000)) as Parameters<typeof formatSnapshot>[0])
  return appendPageErrors(webview, text)
}

/** 桌面端的快照：无障碍树（照 Playwright 的规则生成）。 */
async function snapshotTree(webview: WebviewElement): Promise<string> {
  const raw = await webview.executeJavaScript(buildAriaSnapshotScript(200, 2000)) as Parameters<typeof formatAriaSnapshot>[0]
  return formatAriaSnapshot(raw)
}

/** 把页面里攒的报错附到快照末尾（读不到就当没有）。 */
async function appendPageErrors(webview: WebviewElement, text: string): Promise<string> {
  try {
    const drained = await webview.executeJavaScript(drainErrorsScript()) as { errors?: string[] }
    return appendErrorsToSnapshot(text, drained?.errors ?? [])
  } catch {
    // 读不到错误列表不影响快照本身。
    return text
  }
}

/** 一条要交给主进程执行的动作（字段名与 Desktop 的 BrowserAction 对齐）。 */
type DriverAction = { kind: string; [k: string]: unknown }

/**
 * 把一条动作交给桌面主进程执行（CDP），拿回它的话。
 *
 * 这条路上「点击」是真实输入、「弹窗」能收能答、「请求」能看到，都是页面里
 * 那段注入脚本做不到的。截图不在这里（渲染层直接调 `<webview>.capturePage`）。
 */
async function runViaDriver(
  webview: WebviewElement,
  action: DriverAction,
): Promise<{ ok: boolean; text: string; error: string; image?: string }> {
  const native = driverBridge()
  if (!native?.browserAction) return { ok: false, text: '', error: '桌面驱动不可用' }
  const guestId = guestIdOf(webview)
  if (!guestId) return { ok: false, text: '', error: '浏览器页签还没准备好（拿不到它的编号）' }
  try {
    return await native.browserAction({ guestId, action })
  } catch (err) {
    return { ok: false, text: '', error: err instanceof Error ? err.message : String(err) }
  }
}

/** 页面上有没有正等着的弹窗（有就把它的内容写给模型看）。 */
async function notePendingDialog(webview: WebviewElement): Promise<string> {
  const native = driverBridge()
  if (!native?.browserDialog) return ''
  const guestId = guestIdOf(webview)
  if (!guestId) return ''
  try {
    const dialog = await native.browserDialog(guestId)
    if (!dialog) return ''
    return `\npage_dialog: ${dialog.type} "${dialog.message}"（用 browser_dialog 回答它，accept=true 确认 / false 取消）`
  } catch {
    return ''
  }
}

/**
 * 安卓原生的标签接口（面板不挂载时用它）。
 *
 * 只有浏览器页面开着、并且桥上有那三个新方法时才返回——老壳没有它们，
 * 那时仍是「标签管理不可用」。
 */
function androidTabBridge(): {
  browserTabs?: () => string
  browserTabSwitch?: (tabId: string) => void
  browserNewTab?: (url: string) => string
  browserCloseTab?: (tabId: string) => void
} | undefined {
  try {
    const native = getNative() as unknown as
      | {
          browserTabs?: () => string
          browserTabSwitch?: (tabId: string) => void
          browserNewTab?: (url: string) => string
          browserCloseTab?: (tabId: string) => void
        }
      | undefined
    if (!native) return undefined
    if (typeof native.browserTabs !== 'function') return undefined
    return native
  } catch {
    return undefined
  }
}

/** 安卓上的标签命令（数据在原生浏览器页面里，不在前端面板里）。 */
async function runAndroidTabCommand(
  cmd: BrowserCommand,
  bridge: {
    browserTabs?: () => string
    browserTabSwitch?: (tabId: string) => void
    browserNewTab?: (url: string) => string
    browserCloseTab?: (tabId: string) => void
  },
): Promise<{ ok: boolean; text: string; error: string }> {
  const text = (key: string) => String(cmd.args?.[key] ?? '')
  const listTabs = (): BrowserTabInfo[] => {
    try {
      const raw = bridge.browserTabs?.() ?? '[]'
      const parsed = JSON.parse(raw) as BrowserTabInfo[]
      return Array.isArray(parsed) ? parsed : []
    } catch {
      return []
    }
  }
  switch (cmd.name) {
    case 'tabs':
      return { ok: true, text: formatTabList(listTabs()), error: '' }
    case 'tab': {
      const tabId = text('tab_id')
      if (!tabId) return { ok: false, text: '', error: '要传 tab_id（browser_tabs 里列出的编号）' }
      if (!listTabs().some((t) => t.id === tabId)) {
        return { ok: false, text: '', error: `没有编号为 ${tabId} 的标签（先用 browser_tabs 看看有哪些）` }
      }
      bridge.browserTabSwitch?.(tabId)
      return { ok: true, text: `已切到标签 ${tabId}`, error: '' }
    }
    case 'new_tab': {
      const url = text('url')
      if (url && !/^https?:\/\//i.test(url)) {
        return { ok: false, text: '', error: '只允许打开 http 或 https 网址' }
      }
      const tabId = String(bridge.browserNewTab?.(url) ?? '')
      if (!tabId) return { ok: false, text: '', error: '新开标签失败（安卓上要先打开浏览器页面）' }
      return { ok: true, text: `已新开标签 ${tabId}`, error: '' }
    }
    case 'close_tab': {
      const tabId = text('tab_id')
      if (!tabId) return { ok: false, text: '', error: '要传 tab_id（browser_tabs 里列出的编号）' }
      if (!listTabs().some((t) => t.id === tabId)) {
        return { ok: false, text: '', error: `没有编号为 ${tabId} 的标签（先用 browser_tabs 看看有哪些）` }
      }
      bridge.browserCloseTab?.(tabId)
      return { ok: true, text: `已关掉标签 ${tabId}\n${formatTabList(listTabs())}`, error: '' }
    }
    default:
      return { ok: false, text: '', error: `不认识的动作 ${cmd.name}` }
  }
}

/**
 * 把标签列表排成模型读的文字。
 *
 * 与快照同一个风格（`url:` / `title:` 那种一行一个字段），但标签列表要短：
 * 一行一个标签，带编号、当前标记、标题和网址——模型照着编号去调 browser_tab。
 */
function formatTabList(tabs: BrowserTabInfo[]): string {
  if (tabs.length === 0) return '（没有标签）'
  const lines = [`tabs (${tabs.length}):`]
  for (const tab of tabs) {
    const mark = tab.active ? '  (active)' : ''
    const title = tab.title || tab.url || '新标签页'
    lines.push(`  ${tab.id}  ${JSON.stringify(title)}  ${tab.url || '(blank)'}${mark}`)
  }
  return lines.join('\n')
}

/** 标签相关的四个动作（tabs / tab / new_tab / close_tab）。 */
async function runTabCommand(
  cmd: BrowserCommand,
): Promise<{ ok: boolean; text: string; error: string }> {
  // 安卓：面板不挂载时标签命令走原生桥。
  //
  // 安卓上主界面里已经没有浏览器页签（内置那个永远不出现），所以 AI 调
  // browser_tabs / browser_tab / browser_new_tab 时前端那一套 tabBridge 根本
  // 没登记。标签数据的主人是原生浏览器页面，直接问它就行。
  const androidBridge = androidTabBridge()
  if (!tabBridge && androidBridge) {
    return runAndroidTabCommand(cmd, androidBridge)
  }
  if (!tabBridge) {
    return { ok: false, text: '', error: '浏览器页签还没准备好（标签管理不可用）' }
  }
  const text = (key: string) => String(cmd.args?.[key] ?? '')
  switch (cmd.name) {
    case 'tabs':
      return { ok: true, text: formatTabList(tabBridge.list()), error: '' }
    case 'tab': {
      const tabId = text('tab_id')
      if (!tabId) return { ok: false, text: '', error: '要传 tab_id（browser_tabs 里列出的编号）' }
      if (!tabBridge.switchTo(tabId)) {
        return { ok: false, text: '', error: `没有编号为 ${tabId} 的标签（先用 browser_tabs 看看有哪些）` }
      }
      // 切过去之后给模型看一眼新页面的快照。
      const webview = await waitForWebview(500)
      if (!webview) return { ok: true, text: `已切到标签 ${tabId}（页面还在准备）`, error: '' }
      await settle(webview)
      const body = driverBridge()?.browserAction
        ? await snapshotWithDialog(webview)
        : await snapshot(webview)
      return { ok: true, text: `已切到标签 ${tabId}\n${body}`, error: '' }
    }
    case 'new_tab': {
      const url = text('url')
      if (url && !/^https?:\/\//i.test(url)) {
        return { ok: false, text: '', error: '只允许打开 http 或 https 网址' }
      }
      const res = tabBridge.open(url || undefined)
      if (!res.ok) return { ok: false, text: '', error: res.error || '新开标签失败' }
      const webview = await waitForWebview(500)
      if (!webview) return { ok: true, text: `已新开标签 ${res.tabId ?? ''}`, error: '' }
      await settle(webview)
      const body = driverBridge()?.browserAction
        ? await snapshotWithDialog(webview)
        : await snapshot(webview)
      return { ok: true, text: `已新开标签 ${res.tabId ?? ''}\n${body}`, error: '' }
    }
    case 'close_tab': {
      const tabId = text('tab_id')
      if (!tabId) return { ok: false, text: '', error: '要传 tab_id（browser_tabs 里列出的编号）' }
      if (!tabBridge.close(tabId)) {
        return { ok: false, text: '', error: `没有编号为 ${tabId} 的标签（先用 browser_tabs 看看有哪些）` }
      }
      const remaining = tabBridge.list()
      const active = remaining.find((t) => t.active)
      return {
        ok: true,
        text: `已关掉标签 ${tabId}\n${formatTabList(remaining)}${active ? '' : ''}`,
        error: '',
      }
    }
    default:
      return { ok: false, text: '', error: `不认识的动作 ${cmd.name}` }
  }
}

/**
 * 执行一条命令，返回给服务端的 `{ ok, text, error, image }`。
 *
 * 桌面端（有 CDP 驱动桥）时动作交给主进程执行，只在最后取快照；安卓端仍是
 * 页面里跑注入脚本那条路。
 */
async function runCommand(
  cmd: BrowserCommand,
): Promise<{ ok: boolean; text: string; error: string; image?: string }> {
  // 标签动作先于「网页视图就绪」判断：tabs / new_tab 在空白标签上也要能用
  // （那时还没有网页视图可看）。
  if (cmd.name === 'tabs' || cmd.name === 'tab' || cmd.name === 'new_tab' || cmd.name === 'close_tab') {
    return runTabCommand(cmd)
  }
  // 切网络模式同样不需要网页视图：它改的是主进程的代理设置。
  if (cmd.name === 'set_mode') {
    const mode = String(cmd.args?.mode ?? '')
    if (mode !== 'client' && mode !== 'server') {
      return { ok: false, text: '', error: 'mode 只能是 client 或 server' }
    }
    const r = await applyNetworkMode(mode)
    if (!r.ok) return { ok: false, text: '', error: r.error }
    const label = mode === 'server' ? '服务端模式（请求经服务端发出）' : '客户端模式（请求从这台设备发出）'
    return { ok: true, text: `已切换到${label}，当前页已刷新。`, error: '' }
  }
  // 安卓：主界面里已经没有浏览器页签，面板不挂载时 currentWebview 是空的。
  // 网页其实活在原生浏览器页面里，用一块只转发到原生桥的「替身视图」顶上，
  // 命令执行层（注入脚本 / 截图 / 导航）一行都不用改。
  const webview = currentWebview ?? androidNativeWebview()
  if (!webview) return { ok: false, text: '', error: '浏览器页签还没准备好' }
  if (driverBridge()?.browserAction) {
    return runCommandDesktop(webview, cmd)
  }

  try {
    switch (cmd.name) {
      case 'navigate': {
        const url = String((cmd.args?.url ?? '') as string)
        if (!/^https?:\/\//i.test(url)) {
          return { ok: false, text: '', error: '只允许打开 http 或 https 网址' }
        }
        await webview.loadURL(url)
        await settle(webview)
        await ensureErrorCollector(webview)
        return { ok: true, text: await snapshot(webview), error: '' }
      }
      case 'back': {
        webview.goBack()
        await settle(webview)
        await ensureErrorCollector(webview)
        return { ok: true, text: await snapshot(webview), error: '' }
      }
      case 'snapshot': {
        await ensureErrorCollector(webview)
        return { ok: true, text: await snapshot(webview), error: '' }
      }
      case 'screenshot': {
        const image = await webview.capturePage()
        const dataUrl = image.toDataURL?.({ quality: 60 }) ?? ''
        const base64 = dataUrl.replace(/^data:image\/\w+;base64,/, '')
        return { ok: true, text: '', error: '', image: base64 }
      }
      case 'click': {
        const ref = String(cmd.args?.ref ?? '')
        // 先闪一下高亮框再点：用户看得见 AI 点的是哪个元素。
        // 高亮失败不影响点击（那只是给眼睛看的）。
        try {
          await webview.executeJavaScript(highlightScript(ref))
        } catch {
          // 忽略
        }
        const before = tabIdsSnapshot()
        const raw = await webview.executeJavaScript(clickScript(ref))
        const res = raw as { ok?: boolean; error?: string }
        if (res?.ok === false) return { ok: false, text: '', error: res.error || '点击失败' }
        await settle(webview)
        return { ok: true, text: await snapshot(webview) + newTabNote(before), error: '' }
      }
      case 'type': {
        const ref = String(cmd.args?.ref ?? '')
        try {
          await webview.executeJavaScript(highlightScript(ref))
        } catch {
          // 忽略
        }
        const raw = await webview.executeJavaScript(
          typeScript(ref, String(cmd.args?.text ?? ''), cmd.args?.submit === true),
        )
        const res = raw as { ok?: boolean; error?: string }
        if (res?.ok === false) return { ok: false, text: '', error: res.error || '填写失败' }
        await settle(webview)
        return { ok: true, text: await snapshot(webview), error: '' }
      }
      case 'press': {
        await webview.executeJavaScript(pressScript(String(cmd.args?.key ?? '')))
        await settle(webview)
        return { ok: true, text: await snapshot(webview), error: '' }
      }
      case 'scroll': {
        const raw = await webview.executeJavaScript(
          scrollScript(String(cmd.args?.direction ?? 'down'), String(cmd.args?.ref ?? '')),
        )
        const res = raw as { ok?: boolean; error?: string }
        if (res?.ok === false) return { ok: false, text: '', error: res.error || '滚动失败' }
        await settle(webview)
        return { ok: true, text: await snapshot(webview), error: '' }
      }
      // ── 以下是 CDP 那条路才有的动作。安卓上只能在页面里跑脚本，
      //    做不到的就明说做不到，而不是假装成功。 ──
      case 'hover': {
        const raw = await webview.executeJavaScript(hoverScript(String(cmd.args?.ref ?? '')))
        const res = raw as { ok?: boolean; error?: string }
        if (res?.ok === false) return { ok: false, text: '', error: res.error || '悬浮失败' }
        await settle(webview, 200)
        return { ok: true, text: await snapshot(webview), error: '' }
      }
      case 'select': {
        const values = Array.isArray(cmd.args?.values)
          ? (cmd.args!.values as unknown[]).map(String)
          : [String(cmd.args?.value ?? '')]
        const raw = await webview.executeJavaScript(selectScript(String(cmd.args?.ref ?? ''), values))
        const res = raw as { ok?: boolean; error?: string }
        if (res?.ok === false) return { ok: false, text: '', error: res.error || '选择失败' }
        await settle(webview)
        return { ok: true, text: await snapshot(webview), error: '' }
      }
      case 'find': {
        const raw = await webview.executeJavaScript(findScript(String(cmd.args?.text ?? '')))
        const res = raw as { ok?: boolean; error?: string }
        if (res?.ok === false) return { ok: false, text: '', error: res.error || '找不到元素' }
        return { ok: true, text: `已定位到元素 ${String(res && (res as { ref?: string }).ref || '')}`, error: '' }
      }
      case 'wait': {
        const raw = await webview.executeJavaScript(waitScript({
          mode: String(cmd.args?.mode ?? 'text'),
          text: String(cmd.args?.text ?? ''),
          selector: String(cmd.args?.selector ?? ''),
          seconds: typeof cmd.args?.time === 'number' ? (cmd.args!.time as number) : 0,
        }))
        const res = raw as { ok?: boolean; error?: string }
        if (res?.ok === false) return { ok: false, text: '', error: res.error || '等待超时' }
        await settle(webview, 200)
        return { ok: true, text: await snapshot(webview), error: '' }
      }
      case 'dialog':
        return { ok: false, text: '', error: '这个动作只有桌面客户端能做（安卓上拿不到网页的弹窗）' }
      case 'cookies':
      case 'network_requests':
      case 'network_request':
        return { ok: false, text: '', error: '这个动作只有桌面客户端能做（安卓上读不到浏览器的 Cookie 与网络请求）' }
      case 'evaluate': {
        // 安卓（与回退路径）：页面里同步跑。拿不到 Promise 的结果，所以脚本
        // 里碰到 thenable 会自己回一句「只支持同步脚本」，不返回一个 {} 骗模型。
        const raw = await webview.executeJavaScript(
          evaluateScript(String(cmd.args?.function ?? ''), String(cmd.args?.ref ?? '')),
        )
        const res = raw as { ok?: boolean; text?: string; error?: string }
        if (res?.ok === false) return { ok: false, text: '', error: res.error || '脚本执行出错' }
        return { ok: true, text: String(res?.text ?? ''), error: '' }
      }
      default:
        return { ok: false, text: '', error: `不认识的动作 ${cmd.name}` }
    }
  } catch (err) {
    return { ok: false, text: '', error: err instanceof Error ? err.message : String(err) }
  }
}

/**
 * 点完链接之后看看是不是新开了标签（`target="_blank"` / `window.open`）。
 *
 * 桌面端会把新窗口请求转成「新开一个标签」——新页面在另一个标签里，而
 * AI 手里的 webview 还是原来那个。不告诉它，它会对着旧页面反复找新内容。
 */
function newTabNote(beforeIds: string[]): string {
  if (!tabBridge) return ''
  const now = tabBridge.list()
  const added = now.filter((t) => !beforeIds.includes(t.id))
  if (added.length === 0) return ''
  const ids = added.map((t) => t.id).join('、')
  return `\n\n注意：这次点击新开了标签 ${ids}（当前标签已切过去）。如果要回到原来的页面，用 browser_tabs 看编号、browser_tab 切回去。`
}

/** 点之前记一下有哪些标签，好知道点完有没有新开。 */
function tabIdsSnapshot(): string[] {
  return tabBridge ? tabBridge.list().map((t) => t.id) : []
}

/**
 * 桌面端：动作交给主进程（CDP），协议层只有快照与截图还在渲染层做。
 *
 * 快照是在页面里跑一段脚本读 DOM —— 读页面本来就是脚本的长处，不必搬去
 * 协议层；而点击、输入、弹窗、等待、下拉框这些「要做一件事」的，必须走
 * 协议层才对（真实输入、能答弹窗、能看到挡不挡得住）。
 */
async function runCommandDesktop(
  webview: WebviewElement,
  cmd: BrowserCommand,
): Promise<{ ok: boolean; text: string; error: string; image?: string }> {
  const args = (cmd.args ?? {}) as Record<string, unknown>
  const text = (key: string) => String(args[key] ?? '')

  // 必须兜住：这条路上有一半是「在页面里跑脚本」（快照、错误收集器），
  // 脚本抛错就变成 reject。handleCommand 只有 try/finally 没有 catch，于是
  // 异常变成未处理的 rejection、postResult 不跑、模型干等 30 秒拿到一句
  // 「timed out waiting for the browser」——什么都没告诉他。
  // （`runCommand` 那条脚本路径本来就有这个 catch，这里对齐。）
  try {
    return await runDesktopSwitch(webview, cmd, args, text)
  } catch (err) {
    return { ok: false, text: '', error: err instanceof Error ? err.message : String(err) }
  }
}

/** 桌面端的动作分派（外层只负责把异常兜成一句失败结果）。 */
async function runDesktopSwitch(
  webview: WebviewElement,
  cmd: BrowserCommand,
  args: Record<string, unknown>,
  text: (key: string) => string,
): Promise<{ ok: boolean; text: string; error: string; image?: string }> {
  switch (cmd.name) {
    case 'navigate': {
      const url = text('url')
      if (!/^https?:\/\//i.test(url)) {
        return { ok: false, text: '', error: '只允许打开 http 或 https 网址' }
      }
      const r = await runViaDriver(webview, { kind: 'navigate', url })
      if (!r.ok) return r
      await settle(webview)
      await ensureErrorCollector(webview)
      return { ok: true, text: await snapshotWithDialog(webview), error: '' }
    }
    case 'back':
    case 'reload': {
      const r = await runViaDriver(webview, { kind: cmd.name })
      if (!r.ok) return r
      await settle(webview)
      await ensureErrorCollector(webview)
      return { ok: true, text: await snapshotWithDialog(webview), error: '' }
    }
    case 'snapshot': {
      await ensureErrorCollector(webview)
      return { ok: true, text: await snapshotWithDialog(webview), error: '' }
    }
    case 'screenshot': {
      const image = await webview.capturePage()
      const dataUrl = image.toDataURL?.({ quality: 60 }) ?? ''
      const base64 = dataUrl.replace(/^data:image\/\w+;base64,/, '')
      return { ok: true, text: '', error: '', image: base64 }
    }
    case 'click': {
      await flashHighlight(webview, text('ref'))
      const before = tabIdsSnapshot()
      const r = await runViaDriver(webview, { kind: 'click', ref: text('ref') })
      if (!r.ok) return r
      await settle(webview)
      return { ok: true, text: await snapshotWithDialog(webview) + newTabNote(before), error: '' }
    }
    case 'type': {
      await flashHighlight(webview, text('ref'))
      const r = await runViaDriver(webview, {
        kind: 'type', ref: text('ref'), text: text('text'), submit: args.submit === true,
      })
      if (!r.ok) return r
      await settle(webview)
      return { ok: true, text: await snapshotWithDialog(webview), error: '' }
    }
    case 'press': {
      const r = await runViaDriver(webview, { kind: 'press', key: text('key') })
      if (!r.ok) return r
      await settle(webview)
      return { ok: true, text: await snapshotWithDialog(webview), error: '' }
    }
    case 'scroll': {
      const r = await runViaDriver(webview, {
        kind: 'scroll', direction: text('direction') || 'down', ref: text('ref') || undefined,
      })
      if (!r.ok) return r
      await settle(webview)
      return { ok: true, text: await snapshotWithDialog(webview), error: '' }
    }
    case 'hover': {
      const r = await runViaDriver(webview, { kind: 'hover', ref: text('ref') })
      if (!r.ok) return r
      await settle(webview, 200)
      return { ok: true, text: await snapshotWithDialog(webview), error: '' }
    }
    case 'select': {
      const r = await runViaDriver(webview, {
        kind: 'select', ref: text('ref'), values: Array.isArray(args.values) ? args.values : [text('value')],
      })
      if (!r.ok) return r
      await settle(webview)
      return { ok: true, text: await snapshotWithDialog(webview), error: '' }
    }
    case 'find': {
      const r = await runViaDriver(webview, { kind: 'find', text: text('text') })
      if (!r.ok) return r
      return { ok: true, text: `已定位到元素 ${r.text}（下面快照里它是同编号）`, error: '' }
    }
    case 'wait': {
      const r = await runViaDriver(webview, {
        kind: 'wait',
        mode: text('mode') || 'text',
        text: text('text') || undefined,
        selector: text('selector') || undefined,
        time: typeof args.time === 'number' ? args.time : undefined,
      })
      if (!r.ok) return r
      await settle(webview, 200)
      return { ok: true, text: `${r.text}\n${await snapshotWithDialog(webview)}`, error: '' }
    }
    case 'dialog': {
      const r = await runViaDriver(webview, {
        kind: 'dialog', accept: args.accept !== false, promptText: text('text') || undefined,
      })
      if (!r.ok) return r
      await settle(webview, 200)
      return { ok: true, text: await snapshotWithDialog(webview), error: '' }
    }
    case 'evaluate': {
      // 脚本表达式由 evaluateScript 拼好（含 awaitPromise，桌面端能等 Promise）。
      // 这个工具是「取值」用的：不附快照——一张快照足够把上下文撑满，而模型
      // 想要页面就自己调 browser_snapshot。
      const r = await runViaDriver(webview, {
        kind: 'evaluate',
        expression: evaluateScript(text('function'), text('ref'), { awaitPromise: true }),
      })
      if (!r.ok) return r
      return { ok: true, text: r.text, error: '' }
    }
    case 'cookies': {
      const r = await runViaDriver(webview, { kind: 'cookies', domain: text('domain') || undefined })
      if (!r.ok) return r
      return { ok: true, text: r.text, error: '' }
    }
    case 'network_requests': {
      const r = await runViaDriver(webview, { kind: 'network' })
      if (!r.ok) return r
      return { ok: true, text: r.text, error: '' }
    }
    case 'network_request': {
      const raw = args.index
      if (typeof raw !== 'number' || !Number.isInteger(raw) || raw < 1) {
        return { ok: false, text: '', error: '要传 index（browser_network_requests 里列出的 1 起整数编号）' }
      }
      const r = await runViaDriver(webview, { kind: 'network_detail', index: raw })
      if (!r.ok) return r
      return { ok: true, text: r.text, error: '' }
    }
    default:
      return { ok: false, text: '', error: `不认识的动作 ${cmd.name}` }
  }
}

/** 点之前闪一下高亮框：用户看得见 AI 点的是哪个元素（失败不影响动作）。 */
async function flashHighlight(webview: WebviewElement, ref: string): Promise<void> {
  if (!ref) return
  try {
    await webview.executeJavaScript(highlightScript(ref))
  } catch {
    // 高亮只是给眼睛看的。
  }
}

/** 取一次快照，并把「页面上有没有弹窗在等回答」附在末尾。 */
async function snapshotWithDialog(webview: WebviewElement): Promise<string> {
  const text = await snapshot(webview)
  const note = await notePendingDialog(webview)
  return note ? text + note : text
}

/**
 * 等当前 `<webview>` 就绪。
 *
 * 面板刚被叫起来（AI 调浏览器工具 → 服务端请客户端开页签）时，命令可能比
 * 网页视图挂上来得早：认领是面板 onMounted 里发的，而 `<webview>` 的 ref
 * 要等这一轮渲染完才回调。没等这一下，第一条命令就会报「浏览器页签还没
 * 准备好」。
 */
function waitForWebview(timeoutMs = 2000): Promise<WebviewElement | null> {
  if (currentWebview) return Promise.resolve(currentWebview)
  return new Promise((resolve) => {
    const started = Date.now()
    const tick = () => {
      if (currentWebview) return resolve(currentWebview)
      if (Date.now() - started >= timeoutMs) return resolve(null)
      setTimeout(tick, 25)
    }
    tick()
  })
}

/** 收到一条服务端命令。 */
export async function handleCommand(cmd: BrowserCommand): Promise<void> {
  if (!cmd?.id) return
  busy.value = true
  try {
    // 刚被叫起来的页签：等网页视图挂上再跑，别把「还没准备好」当成执行失败。
    if (!currentWebview) await waitForWebview()
    const result = await runCommand(cmd)
    await postResult(cmd.id, result.ok, result.text, result.error, result.image)
  } finally {
    busy.value = false
  }
}

/**
 * 装上 WS 事件监听（面板挂载时调）。
 *
 * 只监听一个事件：`browser_command`（要执行的命令）。多台设备可以同时开着
 * 浏览器页签，谁也接管不了谁，所以不再有「被接管」那条通知。返回一个卸载
 * 函数。
 */
export function installBrowserListeners(
  onEvent: (handler: (event: string, data: unknown) => void) => () => void,
): () => void {
  unregisterCommand?.()
  unregisterCommand = onEvent((event, data) => {
    if (event !== 'browser_command') return
    const cmd = data as BrowserCommand
    if (cmd?.id) void handleCommand(cmd)
  })
  return () => {
    unregisterCommand?.()
    unregisterCommand = null
  }
}

/**
 * 安卓：面板不挂载时也要能接 AI 的浏览器命令。
 *
 * 安卓上主界面里已经没有浏览器页签（内置那个永远不出现），而 AI 的 browser_*
 * 命令仍然要落到原生浏览器页面上。这条通道由主界面装一次：
 *  - 认领这台设备（服务端据此把命令推过来）——**只在原生浏览器页面活着时**；
 *  - 监听 browser_command（结果由 `runCommand` 的安卓替身视图执行）；
 *  - 服务端请开页签（browser_open_tab）时打开原生浏览器页面。
 *
 * 只有桥上有 `openBrowserPage`（即真安卓壳）时才会装上——桌面端与纯浏览器
 * 里由浏览器面板自己那条路负责。
 */
export function installAndroidBrowserChannel(
  onEvent: (handler: (event: string, data: unknown) => void) => () => void,
  openPage: () => void,
): () => void {
  const uninstall = installBrowserListeners(onEvent)
  const unregisterOpenTab = onEvent((event) => {
    if (event !== 'browser_open_tab') return
    try {
      openPage()
    } catch (err) {
      appLog.w(TAG, 'openBrowserPage from browser_open_tab failed', err)
    }
  })

  /** 原生浏览器页面此刻活着吗（老壳没有这个桥：按「没开」处理）。 */
  const pageOpen = (): boolean => {
    try {
      return getNative()?.isBrowserPageOpen?.() === true
    } catch {
      return false
    }
  }

  /**
   * 认领对齐：页开着就认领，页没了就释放。
   *
   * 早先这里是「通道一装上就认领」——App 启动、浏览器页根本没开，这台手机
   * 却已经在服务端的名单里；AI 选中它之后每条命令都落空（`notReady`），
   * 用户不把浏览器页呼到前台就操作不了。判据只能是原生那一页还活着。
   *
   * 三个时机各对齐一次：
   *  - 通道装上（主界面重载后浏览器页可能还活着）；
   *  - 原生推来 `browser_page_state`（浏览器页开 / 关）；
   *  - `clawbench-reconnect`（服务端在 socket 一断就清掉认领，见
   *    ws.OnClientDisconnected；断一次之后不补回来 AI 的命令永远推不过来）。
   */
  const syncClaim = (): void => {
    if (pageOpen()) {
      void claimBrowser()
      return
    }
    // 页面没了就别占着名单——AI 选了它会白等一次「请开页签」。
    if (claimed.value) releaseBrowser()
  }

  window.addEventListener('browser_page_state', syncClaim)
  window.addEventListener('clawbench-reconnect', syncClaim)
  syncClaim()
  return () => {
    window.removeEventListener('browser_page_state', syncClaim)
    window.removeEventListener('clawbench-reconnect', syncClaim)
    unregisterOpenTab()
    uninstall()
  }
}

/** 测试用：重置模块级状态。 */
export function _resetBrowserPanelForTesting(): void {
  claimed.value = false
  busy.value = false
  lastError.value = ''
  networkMode.value = 'client'
  try {
    localStorage.removeItem(MODE_KEY)
  } catch {
    // storage 不可用：状态本来就在内存里。
  }
  currentWebview = null
  tabBridge = null
}

export function useBrowserPanel() {
  return { claimed, busy, lastError, networkMode }
}
