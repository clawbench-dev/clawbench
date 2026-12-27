/**
 * The main process's half of driving the in-app browser tab over CDP.
 *
 * Why CDP and not the injected scripts the renderer used to run: to a script
 * the page is a black box — a click is a synthetic DOM event (`isTrusted` is
 * false), nothing tells us the page is busy (no network view), and a page
 * dialog stops the page dead with no way for us to dismiss it. Electron's
 * `webContents.debugger` is the same protocol Chrome DevTools speaks: real
 * input events, network/console events, and dialog control.
 *
 * The decisions (what a ref is, which element a text locator matches, what
 * "wait" means) live in `browserDriverPolicy.ts` so they can be unit-tested
 * without Electron; this module is the connection.
 */
import { ipcMain, webContents, type WebContents } from 'electron'
import type { BrowserAction, BrowserActionOutcome } from './browserDriverPolicy'
import {
  clipBody,
  cookieDomainMatches,
  cookieQueryHost,
  failRequest,
  finishRequest,
  formatCookies,
  formatNetwork,
  recordRequest,
  recordResponse,
  validNetworkIndex,
  waitForTarget,
} from './browserDriverPolicy'
import { record } from './clientLog'

const TAG = 'BrowserDriver'

/** One network request the page made (filled from the Network CDP domain). */
type NetworkEntry = import('./browserDriverPolicy').NetworkEntry

/** One guest webContents we are attached to. */
interface Session {
  wc: WebContents
  /** 页面上正等回答的弹窗（没有就是 undefined）。 */
  dialog?: { type: string; message: string }
  /**
   * 动作进行中弹出了弹窗时立刻调它：把动作提前结束，别干等到超时。
   *
   * 为什么要它：页面弹 confirm 时，`Input.dispatchMouseEvent` 的
   * `mouseReleased` **会一直等到弹窗被回答才返回**（弹窗是模态的）。所以
   * 一次会弹窗的点击如果不打断，就要挂到 30 秒超时才失败——而模型还看不
   * 出为什么。这里把它变成「立刻返回：页面弹了 confirm，用 browser_dialog
   * 回答」。**不自动按确认**：`confirm("确定删除吗")` 替模型点「确定」就是
   * 替用户做了决定。
   */
  onDialog?: (d: { type: string; message: string }) => void
  /** attach 时开的 CDP 域（Page.enable 等）什么时候就绪。 */
  ready: Promise<void>
  /** 抓到的网络请求（Network 域，最多留最近 200 条，见 NETWORK_MAX）。 */
  network: NetworkEntry[]
  /** Network.enable 开成功了没（没开起来时网络工具直接报不可用，别让模型反复重试）。 */
  networkEnabled: boolean
}

const sessions = new Map<number, Session>()

/** The guest page for a webContents id, or null when it is gone / not a guest. */
function guest(id: number): WebContents | null {
  const wc = webContents.fromId(id)
  if (!wc || wc.isDestroyed()) return null
  // Only a <webview> guest: the main window's own page must never be drivable
  // through this path, whatever id the renderer sends.
  if (wc.getType() !== 'webview') return null
  return wc
}

/** Attach to a guest webContents. Idempotent; false when there is no such guest. */
export function attach(id: number): boolean {
  const wc = guest(id)
  if (!wc) return false
  if (sessions.has(id)) return true
  if (!wc.debugger.isAttached()) {
    try {
      wc.debugger.attach('1.3')
    } catch (err) {
      record('W', TAG, `attach failed for ${id}: ${String(err)}`)
      return false
    }
  }
  const session: Session = {
    wc,
    network: [],
    networkEnabled: true,
    ready: Promise.resolve(),
  }
  // 开 Page 域：不开的话 `Page.javascriptDialogOpening` 这类事件根本不会
  // 发过来（实测：弹窗开着，我们这边什么都不知道，动作一直挂到超时）。
  // 同时开 Network 域：网络请求列表 / 单条详情（browser_network_requests）
  // 靠它的 Network.requestWillBeSent / responseReceived / loadingFinished 事件。
  session.ready = Promise.all([
    wc.debugger.sendCommand('Page.enable'),
    wc.debugger.sendCommand('Network.enable').catch((err) => {
      // 网络域开不起来（老 Electron / 被别的调试器占了）：不拖垮其它动作，
      // 但要把 networkEnabled 置假——之后网络工具直接报不可用，而不是回
      // 一句「还没抓到网络请求」让模型反复重试。
      session.networkEnabled = false
      record('W', TAG, `Network.enable failed for ${id}: ${String(err)}`)
    }),
  ]).then(() => undefined)
  sessions.set(id, session)
  wc.debugger.on('message', (_event, method, params) => {
    // The page is blocked on this dialog until somebody answers it. Recording
    // it here is what lets the next action answer it instead of timing out.
    if (method === 'Page.javascriptDialogOpening') {
      const p = params as { type?: string; message?: string }
      const d = { type: p.type || 'alert', message: p.message || '' }
      session.dialog = d
      session.onDialog?.(d)
    }
    if (method === 'Page.javascriptDialogClosed') session.dialog = undefined
    if (method === 'Network.requestWillBeSent') recordRequest(session, params)
    if (method === 'Network.responseReceived') recordResponse(session, params)
    if (method === 'Network.loadingFinished') finishRequest(session, params)
    if (method === 'Network.loadingFailed') failRequest(session, params)
  })
  wc.debugger.on('detach', () => sessions.delete(id))
  return true
}

/** Release the debugger for one guest (or all of them). */
export function detach(id?: number): void {
  const ids = id === undefined ? Array.from(sessions.keys()) : [id]
  for (const key of ids) {
    const s = sessions.get(key)
    if (!s) continue
    sessions.delete(key)
    try {
      if (s.wc.debugger.isAttached()) s.wc.debugger.detach()
    } catch {
      // Already detached / window gone: nothing left to release.
    }
  }
}

/** Is there a live CDP session for this guest id. */
export function isAttached(id: number): boolean {
  return sessions.has(id)
}

/** The pending dialog, if the page is blocked on one. */
export function pendingDialog(id: number): { type: string; message: string } | null {
  const s = sessions.get(id)
  if (!s?.dialog) return null
  return { type: s.dialog.type, message: s.dialog.message }
}

/** Send one CDP command to a guest. Throws when there is no such session. */
async function send(id: number, method: string, params?: Record<string, unknown>): Promise<unknown> {
  const s = sessions.get(id)
  if (!s) throw new Error('浏览器页签还没准备好')
  return s.wc.debugger.sendCommand(method, params)
}

/** Evaluate a JS expression in the page and return its value (by value). */
async function evaluate<T>(id: number, expression: string, awaitPromise = true): Promise<T> {
  const res = (await send(id, 'Runtime.evaluate', {
    expression,
    returnByValue: true,
    awaitPromise,
  })) as { result?: { value?: T }; exceptionDetails?: { text?: string } }
  if (res.exceptionDetails) throw new Error(res.exceptionDetails.text || '页面脚本执行出错')
  return res.result?.value as T
}

// ── 网络请求（Network 域） ───────────────────────────────────────────────
//
// 状态机在 browserDriverPolicy.ts（纯函数，有单测）；这里只负责把 CDP 事件
// 交给它、把结果排成给模型看的文字。

/** 一条请求的详情：请求头、响应头、响应体（截到 4000 字，带截断说明）。 */
async function networkDetail(id: number, index: number): Promise<BrowserActionOutcome> {
  const s = sessions.get(id)
  if (!s) return { ok: false, text: '', error: '浏览器页签还没准备好' }
  if (!s.networkEnabled) {
    return { ok: false, text: '', error: '这台客户端的网络请求抓取不可用（CDP 的 Network 域没开起来）' }
  }
  const idx = validNetworkIndex(index)
  if (idx === null) {
    return { ok: false, text: '', error: 'index 必须是 1 起的整数（先用 browser_network_requests 看编号）' }
  }
  const e = s.network[idx - 1]
  if (!e) {
    return { ok: false, text: '', error: `没有编号为 #${idx} 的请求（先用 browser_network_requests 看看有哪些）` }
  }
  const parts: string[] = [
    `#${idx} ${e.method} ${e.url}`,
    `status: ${e.failed ? (e.failed === '(canceled)' ? '(canceled)' : 'FAILED ' + e.failed) : e.status === undefined ? '(pending)' : e.status}`,
  ]
  if (e.mimeType) parts.push(`content-type: ${e.mimeType}`)
  const reqHeaders = Object.entries(e.requestHeaders)
  if (reqHeaders.length) parts.push('request headers:', ...reqHeaders.map(([k, v]) => `  ${k}: ${v}`))
  const resHeaders = Object.entries(e.responseHeaders)
  if (resHeaders.length) parts.push('response headers:', ...resHeaders.map(([k, v]) => `  ${k}: ${v}`))
  if (e.finished && !e.failed) {
    try {
      const body = (await send(id, 'Network.getResponseBody', { requestId: e.id })) as { body?: string; base64Encoded?: boolean }
      if (body?.body) {
        const text = body.base64Encoded ? '(二进制内容，未展示)' : clipBody(body.body)
        parts.push('response body:', text)
      }
    } catch {
      // 响应体拿不到（已被浏览器回收 / 重定向）：头信息已经够看了。
    }
  }
  return { ok: true, text: parts.join('\n'), error: '' }
}

/**
 * 读浏览器分区自己的 Cookie（含 HttpOnly）。
 *
 * 为什么要在主进程读：页面里的 `document.cookie` 读不到 HttpOnly，而登录
 * 会话几乎都带 HttpOnly。`wc.session` 就是浏览器页签所在的存储分区
 * （`persist:clawbench-browser`），不是 ClawBench 自己的会话——隔离照旧。
 */
async function readCookies(id: number, domain?: string): Promise<BrowserActionOutcome> {
  const s = sessions.get(id)
  if (!s) return { ok: false, text: '', error: '浏览器页签还没准备好' }
  let url = ''
  try {
    url = s.wc.getURL()
  } catch {
    url = ''
  }
  // 只取当前站点的 Cookie。非 http(s) 页面（about:blank、chrome-error://、空）
  // 时直接拒绝：`cookies.get({})` 会返回整个分区所有站点的 Cookie，不能那么干。
  // 按域名查（不是按整条 URL）：cookies.get({url}) 会按 path 再过滤，path 是
  // /admin 的同站 Cookie 在 /app 页面就看不到，模型会误以为站点没有它。
  const host = cookieQueryHost(url)
  if (!host) {
    return {
      ok: false, text: '',
      error: '当前页面不是 http/https 页面，没有可读的站点 Cookie（先用 browser_navigate 打开要看的页面）',
    }
  }
  let cookies = await s.wc.session.cookies.get({ domain: host })
  // cookies.get({domain}) 按 Electron 的口径会带子域；再按同一规则收一遍，
  // 只留真正属于这个站点（含其父域 / 子域）的。
  cookies = cookies.filter((c) => cookieDomainMatches(c.domain, host))
  if (domain) cookies = cookies.filter((c) => cookieDomainMatches(c.domain, domain))
  if (!cookies.length) {
    const what = domain ? `匹配 ${domain} 的 Cookie` : 'Cookie'
    return { ok: true, text: `（当前页面这个站点没有${what}）`, error: '' }
  }
  return { ok: true, text: formatCookies(cookies), error: '' }
}

/** What the ref lookup script reports about one element. */
interface RefSummary {
  ok: boolean
  error?: string
  tag?: string
  role?: string
  name?: string
  value?: string
  checked?: boolean
  disabled?: boolean
  editable?: boolean
  point?: { x: number; y: number }
  /** What is actually at the point — set when another element covers it. */
  coveredBy?: string
}

/** The script that summarises an element by ref (the renderer's snapshot wrote the marker). */
const REF_LOOKUP = `(function (ref) {
  const el = document.querySelector('[data-clawbench-ref="' + ref + '"]')
  if (!el) return { ok: false, error: '找不到元素，页面可能变了，请重新取一次快照' }
  const r = el.getBoundingClientRect()
  if (r.width === 0 && r.height === 0) return { ok: false, error: '元素不可见' }
  // 先把元素滚进视口再算坐标。不滚的话，一个在屏幕下方 1500px 的按钮算出来
  // 的点会被夹到屏幕底边，点击落到别的元素上——页面收到一次「点到空白」的
  // 点击，而 AI 以为点中了那个按钮（实测过）。
  el.scrollIntoView({ block: 'center', inline: 'center' })
  const r2 = el.getBoundingClientRect()
  const tag = el.tagName.toLowerCase()
  const type = tag === 'input' ? (el.type || 'text') : ''
  const editable = el.isContentEditable || tag === 'textarea' ||
    (tag === 'input' && ['checkbox', 'radio', 'file', 'submit', 'button', 'reset'].indexOf(type) < 0)
  let role = 'element'
  if (tag === 'a') role = 'link'
  else if (tag === 'button') role = 'button'
  else if (tag === 'select') role = 'select'
  else if (tag === 'textarea') role = 'textbox'
  else if (tag === 'input') role = (type === 'checkbox' || type === 'radio') ? type : 'textbox'
  else if (el.getAttribute('role')) role = el.getAttribute('role')
  const name = (el.getAttribute('aria-label') || el.textContent || el.getAttribute('placeholder') || '').trim().slice(0, 120)
  const cx = r2.left + r2.width / 2
  const cy = r2.top + r2.height / 2
  // 滚过之后仍然不在视口里（固定定位的浮层、超出容器的元素）：不猜一个夹到
  // 边缘的坐标去点，那会点到别的元素。让模型知道它点不到。
  if (cx < 0 || cy < 0 || cx > window.innerWidth - 1 || cy > window.innerHeight - 1) {
    return { ok: false, error: '元素在视口外，滚不进来看不见，点不到' }
  }
  const hit = document.elementFromPoint(cx, cy)
  const coveredBy = hit && hit !== el && !el.contains(hit) ? (hit.tagName.toLowerCase() + (hit.id ? '#' + hit.id : '')) : ''
  return {
    ok: true, tag, role, name, editable,
    value: (tag === 'input' || tag === 'textarea' || tag === 'select') ? String(el.value || '').slice(0, 200) : undefined,
    checked: (type === 'checkbox' || type === 'radio') ? !!el.checked : undefined,
    disabled: !!el.disabled,
    point: { x: cx, y: cy },
    coveredBy,
  }
})`

function describeRef(id: number, ref: string): Promise<RefSummary> {
  return evaluate<RefSummary>(id, `(${REF_LOOKUP})(${JSON.stringify(ref)})`, false)
}

/** Real mouse click at the element's centre (CDP input, not a synthetic event). */
async function clickPoint(id: number, point: { x: number; y: number }): Promise<void> {
  await send(id, 'Input.dispatchMouseEvent', { type: 'mouseMoved', x: point.x, y: point.y, pointerType: 'mouse' })
  await send(id, 'Input.dispatchMouseEvent', {
    type: 'mousePressed', x: point.x, y: point.y, button: 'left', buttons: 1, clickCount: 1, pointerType: 'mouse',
  })
  await send(id, 'Input.dispatchMouseEvent', {
    type: 'mouseReleased', x: point.x, y: point.y, button: 'left', buttons: 0, clickCount: 1, pointerType: 'mouse',
  })
}

/**
 * 特殊键的 CDP 键值表。
 *
 * 不能只传 `key`：Enter / Escape / Tab / 方向键这些没有对应的字符，CDP 认
 * 的是 `windowsVirtualKeyCode` 与 `code`（实测：只传 `key: 'Enter'` 页面收
 * 不到任何 keydown，表单也提交不了）。
 */
const SPECIAL_KEYS: Record<string, { code: string; vk: number; text?: string }> = {
  Enter: { code: 'Enter', vk: 13, text: '\r' },
  Escape: { code: 'Escape', vk: 27 },
  Tab: { code: 'Tab', vk: 9 },
  Backspace: { code: 'Backspace', vk: 8 },
  Delete: { code: 'Delete', vk: 46 },
  ArrowUp: { code: 'ArrowUp', vk: 38 },
  ArrowDown: { code: 'ArrowDown', vk: 40 },
  ArrowLeft: { code: 'ArrowLeft', vk: 37 },
  ArrowRight: { code: 'ArrowRight', vk: 39 },
  Home: { code: 'Home', vk: 36 },
  End: { code: 'End', vk: 35 },
  PageUp: { code: 'PageUp', vk: 33 },
  PageDown: { code: 'PageDown', vk: 34 },
  ' ': { code: 'Space', vk: 32, text: ' ' },
}

/**
 * 让浏览器页签先拿到焦点，按键事件才会送进网页。
 *
 * 实测（Electron 44）：CDP 的 `Input.dispatchKeyEvent` 只发给**当前有焦点的
 * 那个网页**。用户在主窗口别的输入框里打字时，浏览器页签不是焦点页，发出去
 * 的按键页面一个都收不到（`document.hasFocus()` 为 false）——`browser_press`
 * 与 `browser_type` 的 submit 都会无声失效。`Page.bringToFront` /
 * `Emulation.setFocusEmulationEnabled` / `webview.focus()` 都试过，只有从宿主
 * 页面调 `webview.focus()` 真的让按键到达。
 *
 * 代价是用户的输入焦点被挪到了浏览器页签——所以只在真的要发按键时才做。
 */
async function ensurePageFocus(id: number): Promise<void> {
  const s = sessions.get(id)
  if (!s) return
  try {
    if (await evaluate<boolean>(id, 'document.hasFocus()', false)) return
  } catch {
    return
  }
  const host = s.wc.hostWebContents
  if (!host || host.isDestroyed()) return
  try {
    // The host page owns the <webview> element; focusing it is what the
    // browser's own tab-switch does.
    await host.executeJavaScript(`(function () {
      const el = document.querySelector('webview[data-tab-id]')
      if (el && el.focus) el.focus()
      return 1
    })()`, true)
  } catch {
    // Focus is best effort: a failed attempt still leaves the key dispatch
    // below to try (it works whenever the tab already has focus).
  }
}

/** Dispatch a key press (keydown + keyup). */
async function pressKey(id: number, key: string): Promise<void> {
  await ensurePageFocus(id)
  const special = SPECIAL_KEYS[key]
  const code = special ? special.code : key.length === 1 ? `Key${key.toUpperCase()}` : ''
  const vk = special ? special.vk : key.length === 1 ? key.toUpperCase().charCodeAt(0) : undefined
  const text = special ? special.text : key.length === 1 ? key : undefined
  const base = { key, code, windowsVirtualKeyCode: vk, nativeVirtualKeyCode: vk }
  await send(id, 'Input.dispatchKeyEvent', { type: 'keyDown', ...base, text })
  await send(id, 'Input.dispatchKeyEvent', { type: 'keyUp', ...base })
}

/** Resolve the pending dialog. Returns false when there is none. */
export async function handleDialog(id: number, accept: boolean, promptText?: string): Promise<boolean> {
  const s = sessions.get(id)
  if (!s?.dialog) return false
  await send(id, 'Page.handleJavaScriptDialog', { accept, promptText })
  s.dialog = undefined
  return true
}

/** Refuse an element action because the page is blocked on a dialog. */
function blockedByDialog(dialog: { type: string; message: string }): BrowserActionOutcome {
  return {
    ok: false,
    text: '',
    error: `页面弹出了「${dialog.message || dialog.type}」对话框，先调 browser_dialog 处理它（网页在等回答，别的动作都做不了）`,
  }
}

/**
 * Run one browser action against a guest.
 *
 * The result shape is the same as the renderer's old command result, so the
 * relay in `useBrowserPanel` only swaps where the work happens.
 */
export async function runAction(id: number, action: BrowserAction): Promise<BrowserActionOutcome> {
  const wc = guest(id)
  if (!wc) return { ok: false, text: '', error: '浏览器页签还没准备好' }
  // 弹窗出现就把动作提前结束（见 Session.onDialog）：不这样做，一次会弹窗的
  // 点击要挂到超时才失败，模型还看不出为什么。
  attach(id)
  const session = sessions.get(id)
  if (!session) return { ok: false, text: '', error: '连不上浏览器页签' }
  let notify: ((d: { type: string; message: string }) => void) | null = null
  const dialogHit = new Promise<BrowserActionOutcome>((resolve) => {
    notify = (d) => resolve(blockedByDialog(d))
  })
  session.onDialog = (d) => notify?.(d)
  try {
    const inner = runActionInner(wc, id, action)
    // 结果由 race 处理；这里挂一个空 catch，免得被放弃的那条链以后变成
    // 「未处理的 promise 拒绝」（弹窗被回答后 mouseReleased 才回来）。
    inner.catch(() => {})
    return await Promise.race([inner, dialogHit])
  } finally {
    session.onDialog = undefined
  }
}

/** 真正的动作分派（外面那层只管把弹窗打断接上）。 */
async function runActionInner(
  wc: WebContents,
  id: number,
  action: BrowserAction,
): Promise<BrowserActionOutcome> {

  try {
    switch (action.kind) {
      case 'navigate':
        await wc.loadURL(action.url)
        return { ok: true, text: '', error: '' }
      case 'back':
        if (wc.navigationHistory.canGoBack()) wc.navigationHistory.goBack()
        return { ok: true, text: '', error: '' }
      case 'reload':
        wc.reload()
        return { ok: true, text: '', error: '' }
      default:
        break
    }

    // Everything below needs the devtools protocol: real input, dialogs, DOM
    // queries the page cannot lie about.
    if (!attach(id)) return { ok: false, text: '', error: '连不上浏览器页签（调试连接失败）' }
    const session = sessions.get(id)
    if (session) await session.ready.catch(() => undefined)

    const dialog = pendingDialog(id)
    if (dialog && action.kind !== 'dialog') return blockedByDialog(dialog)

    switch (action.kind) {
      case 'dialog': {
        const handled = await handleDialog(id, action.accept !== false, action.promptText)
        if (!handled) return { ok: false, text: '', error: '当前页面没有弹窗' }
        return { ok: true, text: '', error: '' }
      }
      case 'click': {
        const info = await describeRef(id, action.ref)
        if (!info.ok) return { ok: false, text: '', error: info.error || '找不到元素' }
        if (info.disabled) return { ok: false, text: '', error: `元素 ${action.ref} 被禁用了，点不动` }
        if (info.coveredBy) {
          return {
            ok: false, text: '',
            error: `元素 ${action.ref} 被 <${info.coveredBy}> 挡住了，先处理掉挡着它的东西（弹窗、同意横幅之类）`,
          }
        }
        await clickPoint(id, info.point!)
        // 点完之后弹了窗（比如删除按钮上的 confirm）：把「弹了什么」告诉模型，
        // **不替它回答**。窗口是模态的，它不回答别的动作也做不了；替它按
        // 「确定」就等于替用户做了决定。
        const after = pendingDialog(id)
        if (after) return { ok: false, text: '', error: blockedByDialog(after).error }
        return { ok: true, text: '', error: '' }
      }
      case 'type': {
        const info = await describeRef(id, action.ref)
        if (!info.ok) return { ok: false, text: '', error: info.error || '找不到元素' }
        if (info.disabled) return { ok: false, text: '', error: `元素 ${action.ref} 被禁用了，填不了` }
        if (info.coveredBy) return { ok: false, text: '', error: `元素 ${action.ref} 被 <${info.coveredBy}> 挡住了` }
        if (info.editable === false) {
          return { ok: false, text: '', error: `元素 ${action.ref} 不是可以填字的输入框` }
        }
        // Click to focus, select what is there, then insertText as one piece:
        // a real input event, which is what React/Vue controlled inputs need.
        await clickPoint(id, info.point!)
        await evaluate(id, `(function (ref) {
          const el = document.querySelector('[data-clawbench-ref="' + ref + '"]')
          if (!el) return 0
          if (el.select) el.select()
          else if (el.isContentEditable) {
            const r = document.createRange(); r.selectNodeContents(el)
            const s = getSelection(); s.removeAllRanges(); s.addRange(r)
          }
          return 1
        })(${JSON.stringify(action.ref)})`, false)
        await send(id, 'Input.insertText', { text: action.text })
        if (action.submit) await pressKey(id, 'Enter')
        return { ok: true, text: '', error: '' }
      }
      case 'press': {
        await pressKey(id, action.key)
        const after = pendingDialog(id)
        if (after) return { ok: false, text: '', error: blockedByDialog(after).error }
        return { ok: true, text: '', error: '' }
      }
      case 'scroll': {
        if (action.ref) {
          const info = await describeRef(id, action.ref)
          if (!info.ok) return { ok: false, text: '', error: info.error || '找不到元素' }
          // ref 来自模型：用 JSON.stringify 传进去，不拼进选择器字符串里
          // （含引号/反斜杠的 ref 会让表达式语法错误，或者选到别的元素）。
          await evaluate(id, `(function (ref) {
            const el = document.querySelector('[data-clawbench-ref="' + ref + '"]')
            if (el) el.scrollIntoView({ block: 'center' })
            return 1
          })(${JSON.stringify(action.ref)})`, false)
          return { ok: true, text: '', error: '' }
        }
        const delta = (action.direction === 'up' ? -1 : 1) * 600
        await send(id, 'Input.dispatchMouseEvent', { type: 'mouseWheel', x: 100, y: 100, deltaX: 0, deltaY: delta })
        return { ok: true, text: '', error: '' }
      }
      case 'hover': {
        const info = await describeRef(id, action.ref)
        if (!info.ok) return { ok: false, text: '', error: info.error || '找不到元素' }
        await send(id, 'Input.dispatchMouseEvent', {
          type: 'mouseMoved', x: info.point!.x, y: info.point!.y, pointerType: 'mouse',
        })
        return { ok: true, text: '', error: '' }
      }
      case 'select': {
        const info = await describeRef(id, action.ref)
        if (!info.ok) return { ok: false, text: '', error: info.error || '找不到元素' }
        if (info.coveredBy) return { ok: false, text: '', error: `元素 ${action.ref} 被 <${info.coveredBy}> 挡住了` }
        const res = await evaluate<{ ok: boolean; error?: string }>(id, `(function (ref, want) {
          const el = document.querySelector('[data-clawbench-ref="' + ref + '"]')
          if (!el || el.tagName.toLowerCase() !== 'select') return { ok: false, error: '这个元素不是下拉框' }
          const opts = Array.prototype.slice.call(el.options)
          const picked = []
          for (const w of want) {
            const s = String(w)
            const hit = opts.find(o => o.value === s) ||
              opts.find(o => (o.textContent || '').trim() === s.trim()) ||
              opts.find(o => (o.textContent || '').toLowerCase().indexOf(s.toLowerCase()) >= 0)
            if (!hit) {
              return { ok: false, error: '下拉框里没有这一项：' + s + '（可选项：' + opts.map(o => (o.textContent || '').trim()).join(' / ') + '）' }
            }
            picked.push(hit)
          }
          if (!picked.length) return { ok: false, error: '没有给出要选的值' }
          if (!el.multiple) el.value = picked[0].value
          else for (const o of opts) o.selected = picked.indexOf(o) >= 0
          el.dispatchEvent(new Event('input', { bubbles: true }))
          el.dispatchEvent(new Event('change', { bubbles: true }))
          return { ok: true }
        })(${JSON.stringify(action.ref)}, ${JSON.stringify(action.values)})`, false)
        if (!res.ok) return { ok: false, text: '', error: res.error || '选择失败' }
        return { ok: true, text: '', error: '' }
      }
      case 'find': {
        const res = await evaluate<{ ok: boolean; ref?: string; error?: string; candidates?: string[] }>(id, `(function (q) {
          const want = String(q).toLowerCase()
          const nodes = Array.prototype.slice.call(document.querySelectorAll(
            'a,button,input,select,textarea,[role="button"],[role="link"],[role="textbox"],[role="checkbox"],[role="combobox"],[contenteditable="true"]'
          ))
          const visible = (el) => {
            const r = el.getBoundingClientRect()
            const s = getComputedStyle(el)
            return (r.width > 0 || r.height > 0) && s.visibility !== 'hidden' && s.display !== 'none'
          }
          const nameOf = (el) => (el.getAttribute('aria-label') || el.textContent || el.getAttribute('placeholder') || el.value || '').trim()
          const all = nodes.filter(visible)
          const matches = all.filter(el => nameOf(el).toLowerCase().indexOf(want) >= 0)
          if (!matches.length) {
            return { ok: false, error: '没找到包含「' + q + '」的元素', candidates: all.map(nameOf).filter(Boolean).slice(0, 20) }
          }
          if (matches.length > 1) {
            return { ok: false, error: '找到 ' + matches.length + ' 个包含「' + q + '」的元素，请说得更具体些', candidates: matches.map(nameOf).filter(Boolean).slice(0, 10) }
          }
          const el = matches[0]
          el.setAttribute('data-clawbench-ref', 'f1')
          return { ok: true, ref: 'f1' }
        })(${JSON.stringify(action.text)})`, false)
        if (!res.ok) {
          const extra = res.candidates?.length ? ' 页面上有：' + res.candidates.slice(0, 5).join(' / ') : ''
          return { ok: false, text: '', error: (res.error || '找不到元素') + extra }
        }
        return { ok: true, text: res.ref || '', error: '' }
      }
      case 'cookies':
        return readCookies(id, action.domain)
      case 'network': {
        const s = sessions.get(id)
        if (s && !s.networkEnabled) {
          return { ok: false, text: '', error: '这台客户端的网络请求抓取不可用（CDP 的 Network 域没开起来）' }
        }
        return { ok: true, text: formatNetwork(s?.network ?? []), error: '' }
      }
      case 'network_detail':
        return networkDetail(id, action.index)
      case 'evaluate': {
        // 脚本由渲染层拼好（evaluateScript）：它自己把结果转成 {ok,text,error}
        // 并处理「序列化不了 / 太长 / DOM 节点」这些事，这里只负责跑。
        // `awaitPromise`：模型给的脚本可能是 async 的（等接口回来再取数）。
        const res = (await send(id, 'Runtime.evaluate', {
          expression: action.expression,
          returnByValue: true,
          awaitPromise: true,
        })) as {
          result?: { value?: { ok?: boolean; text?: string; error?: string } }
          exceptionDetails?: { text?: string; exception?: { description?: string } }
        }
        if (res.exceptionDetails) {
          // 语法错误：exceptionDetails.text 只有一句 "Uncaught"，真正的原因
          // （第几行、什么错）在 exception.description 里。
          const why = res.exceptionDetails.exception?.description || res.exceptionDetails.text || '页面脚本执行出错'
          return { ok: false, text: '', error: '脚本执行出错：' + why }
        }
        const out = res.result?.value
        if (!out || typeof out !== 'object') {
          return { ok: false, text: '', error: '脚本没有返回结果（脚本必须是表达式或函数）' }
        }
        return { ok: out.ok !== false, text: String(out.text ?? ''), error: String(out.error ?? '') }
      }
      case 'wait': {
        const outcome = await waitForTarget(0, action, {
          evaluate: (expr) => evaluate<unknown>(id, expr),
        })
        return outcome
      }
      default:
        return { ok: false, text: '', error: `不认识的动作 ${(action as { kind?: string }).kind ?? ''}` }
    }
  } catch (err) {
    return { ok: false, text: '', error: err instanceof Error ? err.message : String(err) }
  }
}

// ── IPC：渲染层发命令进来 ────────────────────────────────────────────────
//
// The renderer receives a `browser_command` over WS and hands the action here
// (it used to run `executeJavaScript` itself). Channel names must match the
// preload: see `web/src/utils/clawbenchNative.ts` → `browserAction`.

let ipcInstalled = false

/** 注册浏览器动作的 IPC（幂等）。 */
export function registerBrowserDriverIpc(): void {
  if (ipcInstalled) return
  ipcInstalled = true

  ipcMain.handle('native:browser-action', async (_e, req: { guestId: number; action: BrowserAction }) => {
    if (!req || typeof req.guestId !== 'number' || !req.action) {
      return { ok: false, text: '', error: '浏览器动作请求不合法' }
    }
    return runAction(req.guestId, req.action)
  })
  ipcMain.handle('native:browser-attach', async (_e, guestId: number) => attach(guestId))
  ipcMain.handle('native:browser-detach', async (_e, guestId: number) => { detach(guestId); return true })
  ipcMain.handle('native:browser-dialog', async (_e, guestId: number) => pendingDialog(guestId))
}
