/**
 * Pure policy for the CDP browser driver (no `electron` import — unit-testable).
 *
 * The driver in `browserDriver.ts` owns the connection; everything here is a
 * decision: what the actions are, how an action maps to a CDP "plan", what a
 * dialog looks like to the model, and how a wait resolves.
 */

/** The actions the renderer may ask the main process to perform. */
export type BrowserAction =
  | { kind: 'navigate'; url: string }
  | { kind: 'back' }
  | { kind: 'reload' }
  | { kind: 'click'; ref: string }
  | { kind: 'type'; ref: string; text: string; submit?: boolean }
  | { kind: 'press'; key: string }
  | { kind: 'scroll'; direction: string; ref?: string }
  | { kind: 'hover'; ref: string }
  | { kind: 'select'; ref: string; values: string[] }
  | { kind: 'find'; text: string }
  | { kind: 'wait'; mode: 'text' | 'textGone' | 'time' | 'selector'; text?: string; time?: number; selector?: string }
  | { kind: 'dialog'; accept?: boolean; promptText?: string }
  /** browser_evaluate：渲染层拼好的脚本表达式（见 web/src/utils/browserScripts.ts 的 evaluateScript）。 */
  | { kind: 'evaluate'; expression: string }
  /** browser_cookies：读浏览器分区自己的 Cookie（含 HttpOnly；不碰 ClawBench 自己的会话）。 */
  | { kind: 'cookies'; domain?: string }
  /** browser_network_requests：列出最近抓到的网络请求。 */
  | { kind: 'network' }
  /** browser_network_request：某一条网络请求的详情（请求头 / 响应头 / 响应体）。 */
  | { kind: 'network_detail'; index: number }

/** What the renderer gets back for one action. */
export interface BrowserActionOutcome {
  ok: boolean
  text: string
  error: string
  image?: string
}

/**
 * Whether an action needs a live CDP attach before it can run.
 *
 * The cheap ones (the page is asked to do something, not the browser) come back
 * false — attaching has a cost (devtools cannot share the target) so we only do
 * it when the action needs the protocol.
 */
export function needsAttach(kind: BrowserAction['kind']): boolean {
  switch (kind) {
    case 'navigate':
    case 'back':
    case 'reload':
      return false
    default:
      return true
  }
}

/** A one-line description of a page dialog for the model. */
export function describeDialog(type: string, message: string): string {
  const kind = type === 'prompt' ? '输入框弹窗（prompt）' : type === 'confirm' ? '确认框（confirm）' : '提示框（alert）'
  return `${kind}：${message || '(没有文字)'}`
}

/** Turn a wait's parameters into the JS condition that resolves it, or null. */
export interface WaitDeps {
  evaluate: (expression: string) => Promise<unknown>
}

export interface WaitResult {
  ok: boolean
  text: string
  error: string
}

/**
 * Wait for text to appear / disappear, a selector to appear, or a time to pass.
 *
 * The wait runs INSIDE the page (a polling promise) — `Runtime.evaluate` with
 * `awaitPromise` is what the driver passes, so a wait sees the DOM as the page
 * does, not as the snapshot saw it.
 */
export async function waitForTarget(
  _id: number,
  action: Extract<BrowserAction, { kind: 'wait' }>,
  deps: WaitDeps,
): Promise<WaitResult> {
  if (action.mode === 'time') {
    const ms = Math.max(0, Math.min(30000, (action.time ?? 0) * 1000))
    await new Promise((r) => setTimeout(r, ms))
    return { ok: true, text: `等了 ${Math.round(ms / 1000)} 秒`, error: '' }
  }
  const deadline = 30000
  // JSON.stringify, not a hand-rolled quote escape: a text containing a
  // backslash or a newline (`a\b`, or a pasted multi-line string) produced an
  // expression that threw a SyntaxError, which the page then reported as
  // "waited 30s and never saw it" — a wait that can never succeed.
  const text = JSON.stringify(action.text ?? '')
  const selector = JSON.stringify(action.selector ?? '')
  const condition =
    action.mode === 'text'
      ? `(document.body && document.body.innerText || '').indexOf(${text}) >= 0`
      : action.mode === 'textGone'
        ? `(document.body && document.body.innerText || '').indexOf(${text}) < 0`
        : `!!document.querySelector(${selector})`
  const label =
    action.mode === 'text'
      ? `文字「${action.text ?? ''}」出现`
      : action.mode === 'textGone'
        ? `文字「${action.text ?? ''}」消失`
        : `元素 ${action.selector ?? ''} 出现`
  const expr = `new Promise((resolve) => {
    const t0 = Date.now()
    const tick = () => {
      let hit = false
      try { hit = ${condition} } catch (e) { hit = false }
      if (hit) return resolve('ok')
      if (Date.now() - t0 > ${deadline}) return resolve('timeout')
      setTimeout(tick, 100)
    }
    tick()
  })`
  const res = await deps.evaluate(expr)
  if (res === 'ok') return { ok: true, text: `已等到：${label}`, error: '' }
  return { ok: false, text: '', error: `等了 30 秒还没等到：${label}` }
}

// ── 网络请求（browser_network_requests / browser_network_request） ──────
//
// 这些逻辑原本写在 browserDriver.ts 里，但那个文件 import electron，单测加载
// 不了；抽到这里（纯函数）才好钉住「非 http 页面不许回整个分区的 Cookie」
// 「重定向不留旧状态码」「canceled 不算 FAILED」这些实测过的坑。

/** One network request the page made (filled from the Network CDP domain). */
export interface NetworkEntry {
  /** CDP requestId (what Network.getResponseBody wants). */
  id: string
  method: string
  url: string
  status?: number
  mimeType?: string
  /** Failure text; `(canceled)` for a request the page itself aborted. */
  failed?: string
  finished: boolean
  requestHeaders: Record<string, string>
  responseHeaders: Record<string, string>
}

/** How many network requests are kept (oldest dropped first). */
export const NETWORK_MAX = 200

/** 响应体文本的封顶（与 browser_evaluate 的 8000 字同一个口径，这里更小）。 */
export const NETWORK_BODY_MAX = 4000

/** 列表里单条 URL 的封顶。 */
export const NETWORK_URL_MAX = 300

/** 网络请求列表的总字符上限（免得 200 条 URL 一次把上下文撑满）。 */
export const NETWORK_TEXT_MAX = 8000

/**
 * 按行拼出带总长上限的输出：一条行太长就截断这条本身（而不是整段 break），
 * 超预算就停并写明还有多少条没列出。单条超长（比如一个 8k 的 JWT Cookie）
 * 不能把整份输出变成一句「还有 N 条没列出」而一条都没显示。
 */
export function joinCappedLines(lines: string[], max: number, total: number): string {
  let out = ''
  let shown = 0
  for (const raw of lines) {
    const line = raw.length > max ? raw.slice(0, max) + '…' : raw
    const next = out ? out.length + 1 + line.length : line.length
    if (next > max && shown > 0) break
    out = out ? out + '\n' + line : line
    shown++
  }
  if (shown < total) {
    out += (out ? '\n' : '') + `…（还有 ${total - shown} 条没列出，共 ${total} 条）`
  }
  return out
}

/** CDP 的头字段可能是对象或数组（数组的每项 {name, value}），统一成对象。 */
export function headerMap(raw: unknown): Record<string, string> {
  const out: Record<string, string> = {}
  if (Array.isArray(raw)) {
    // 同名头（多个 Set-Cookie）不能互相覆盖：用换行拼起来（与 CDP 对象的形状一致）。
    for (const item of raw) {
      const h = item as { name?: string; value?: string }
      if (!h?.name) continue
      const v = String(h.value ?? '')
      out[h.name] = out[h.name] ? out[h.name] + '\n' + v : v
    }
    return out
  }
  if (raw && typeof raw === 'object') {
    for (const [k, v] of Object.entries(raw as Record<string, unknown>)) out[k] = String(v)
  }
  return out
}

/** A network event sink — the driver supplies the session, tests supply a bare list. */
export interface NetworkSink {
  network: NetworkEntry[]
}

export function recordRequest(sink: NetworkSink, params: unknown): void {
  const p = params as {
    requestId?: string
    request?: { method?: string; url?: string; headers?: unknown }
  }
  if (!p.requestId || !p.request?.url) return
  // 同一个 requestId 可能再来一次（重定向）：更新已有的那条，不另起一条。
  // 但状态码 / 响应头要清掉——否则重定向之后模型看到的是「最终 URL + 上一个
  // 302 + 旧响应头」这种自相矛盾的组合，等新的 responseReceived 才覆盖。
  const existing = sink.network.find((e) => e.id === p.requestId)
  if (existing) {
    existing.method = p.request.method || existing.method
    existing.url = p.request.url || existing.url
    existing.requestHeaders = headerMap(p.request.headers)
    existing.status = undefined
    existing.mimeType = undefined
    existing.responseHeaders = {}
    existing.failed = undefined
    existing.finished = false
    return
  }
  sink.network.push({
    id: p.requestId,
    method: p.request.method || 'GET',
    url: p.request.url,
    finished: false,
    requestHeaders: headerMap(p.request.headers),
    responseHeaders: {},
  })
  if (sink.network.length > NETWORK_MAX) sink.network.shift()
}

export function recordResponse(sink: NetworkSink, params: unknown): void {
  const p = params as {
    requestId?: string
    response?: { status?: number; mimeType?: string; headers?: unknown }
  }
  const e = sink.network.find((x) => x.id === p.requestId)
  if (!e || !p.response) return
  e.status = p.response.status
  e.mimeType = p.response.mimeType
  e.responseHeaders = headerMap(p.response.headers)
}

export function finishRequest(sink: NetworkSink, params: unknown): void {
  const p = params as { requestId?: string }
  const e = sink.network.find((x) => x.id === p.requestId)
  if (e) e.finished = true
}

export function failRequest(sink: NetworkSink, params: unknown): void {
  const p = params as { requestId?: string; errorText?: string; canceled?: boolean }
  const e = sink.network.find((x) => x.id === p.requestId)
  if (!e) return
  // 导航 / 重定向时在飞的请求都会被标成 canceled（ERR_ABORTED）：那是页面
  // 自己的行为，不是接口挂了。写成 FAILED 会让模型以为接口出错。
  e.failed = p.canceled ? '(canceled)' : (p.errorText || 'failed')
  e.finished = true
}

/** 状态那一栏的写法（列表与详情共用一份，免得两处措辞漂开）。 */
export function formatNetworkStatus(e: Pick<NetworkEntry, 'status' | 'failed'>): string {
  if (e.failed) return e.failed === '(canceled)' ? e.failed : `FAILED ${e.failed}`
  return e.status === undefined ? '(pending)' : String(e.status)
}

/** 把网络请求列表排成模型读的文字（一行一条，带 1 起的编号）。 */
export function formatNetwork(list: NetworkEntry[]): string {
  if (!list.length) return '（还没抓到网络请求；先让页面加载或做一次动作）'
  const lines = list.map((e, i) => {
    const status = formatNetworkStatus(e)
    const url = e.url.length > NETWORK_URL_MAX ? e.url.slice(0, NETWORK_URL_MAX) + '…' : e.url
    return `  #${i + 1}  ${e.method}  ${status}  ${url}`
  })
  const body = joinCappedLines(lines, NETWORK_TEXT_MAX, list.length)
  return `network requests (${list.length}):\n${body}\n（编号就是列表里的顺序；再来新请求会把它挤后，取详情请紧挨着列完就取）`
}

/** 详情里单条 header 值的封顶（Set-Cookie / Authorization 可以很长）。 */
export const NETWORK_HEADER_MAX = 1000

/** 详情输出的总字符上限（URL + 两边 header + body 一起算）。 */
export const NETWORK_DETAIL_MAX = 12000

/**
 * 一条网络请求的详情（方法 / 状态 / 两边 header / 响应体）排成模型读的文字。
 *
 * 每一块都有封顶：URL 按 NETWORK_URL_MAX 截断、单条 header 值按
 * NETWORK_HEADER_MAX 截断、响应体用 clipBody、整份按 NETWORK_DETAIL_MAX 截断
 * 并写明截了多少。不封顶的话一个 data: URL 或一份超长 Set-Cookie 能把上下文
 * 撑满。
 */
export function formatNetworkDetail(e: NetworkEntry, bodyText: string | undefined, index: number): string {
  const clip = (s: string, max: number) => (s.length > max ? s.slice(0, max) + '…' : s)
  const parts: string[] = [
    `#${index} ${e.method} ${clip(e.url, NETWORK_URL_MAX)}`,
    `status: ${formatNetworkStatus(e)}`,
  ]
  if (e.mimeType) parts.push(`content-type: ${e.mimeType}`)
  const headerLines = (headers: Record<string, string>): string[] =>
    Object.entries(headers).map(([k, v]) => `  ${k}: ${clip(v, NETWORK_HEADER_MAX)}`)
  const reqHeaders = headerLines(e.requestHeaders)
  if (reqHeaders.length) parts.push('request headers:', ...reqHeaders)
  const resHeaders = headerLines(e.responseHeaders)
  if (resHeaders.length) parts.push('response headers:', ...resHeaders)
  if (bodyText !== undefined) parts.push('response body:', clipBody(bodyText))
  const text = parts.join('\n')
  if (text.length <= NETWORK_DETAIL_MAX) return text
  return `${text.slice(0, NETWORK_DETAIL_MAX)}\n…（详情太长，已截断 ${text.length - NETWORK_DETAIL_MAX} 个字符，共 ${text.length} 字符）`
}

/** 响应体文本的截断（带说明，不能静默截断——模型会把截断的 JSON 当完整内容解析）。 */
export function clipBody(body: string): string {
  if (body.length <= NETWORK_BODY_MAX) return body
  return `${body.slice(0, NETWORK_BODY_MAX)}…（结果太长，已截断 ${body.length - NETWORK_BODY_MAX} 个字符，共 ${body.length} 字符）`
}

/**
 * 决定 browser_cookies 该查哪个站点（返回 hostname），或 null（不查）。
 *
 * 当前页面不是 http(s)（about:blank、chrome-error://、空）时**不许**退化成
 * 「不传条件」——那会让 cookies.get({}) 返回整个浏览器分区的所有站点 Cookie
 * （网银、邮箱全在里面），直接进模型上下文。返回 null 表示拒绝。
 *
 * 用 hostname 而不是整条 URL 查：cookies.get({url}) 会按 URL 的 **path** 再
 * 过滤（path=/admin 的 Cookie 在 /app 页面拿不到），模型会误以为站点没有那条
 * Cookie；按域名查才是「当前站点的 Cookie」。
 */
export function cookieQueryHost(pageUrl: string): string | null {
  if (!pageUrl || !/^https?:/i.test(pageUrl)) return null
  try {
    const u = new URL(pageUrl)
    return u.hostname || null
  } catch {
    return null
  }
}

/** Cookie 域名过滤（`example.com` 命中 example.com 与 *.example.com）。 */
export function cookieDomainMatches(cookieDomain: string | undefined, want: string): boolean {
  const w = want.replace(/^\./, '').toLowerCase()
  const d = (cookieDomain || '').replace(/^\./, '').toLowerCase()
  return d === w || d.endsWith('.' + w)
}

/**
 * 这条 Cookie 会不会被浏览器带给这个站点（当前页面的 hostname）。
 *
 * 方向与 cookieDomainMatches 相反，也是浏览器真正的规则：Cookie 的域是
 * `.example.com` 时，`www.example.com` 的页面也算同一个站点（这是全站共用
 * 登录 Cookie 的常见写法）。以前这里用的是 cookieDomainMatches(c.domain, host)
 * ——只认「Cookie 域是页面 host 的子域」，于是 `www.*` 站点读不到 `.example.com`
 * 的会话 Cookie。
 *
 * 方括号（IPv6 字面量 hostname 带 `[::1]`）去掉再比：Electron 存的 Cookie 域
 * 不带方括号。
 */
export function cookieMatchesHost(cookieDomain: string | undefined, host: string): boolean {
  const h = host.replace(/^\[|\]$/g, '').replace(/^\./, '').toLowerCase()
  const d = (cookieDomain || '').replace(/^\./, '').toLowerCase()
  if (!h || !d) return false
  return h === d || h.endsWith('.' + d)
}

/** Cookie 的 SameSite 显示名（Electron 给的 unspecified / no_restriction / lax / strict）。 */
function sameSiteLabel(v: string | undefined): string {
  const s = (v || '').toLowerCase()
  if (!s || s === 'unspecified') return ''
  if (s === 'no_restriction' || s === 'none') return 'None'
  if (s === 'lax') return 'Lax'
  if (s === 'strict') return 'Strict'
  return v || ''
}

/** 把 Cookie 列表排成文字（封顶，免得几十条 Cookie 把上下文撑满）。 */
export function formatCookies(cookies: Array<{
  name: string
  value: string
  domain?: string
  path?: string
  httpOnly?: boolean
  secure?: boolean
  sameSite?: string
}>): string {
  if (!cookies.length) return '（当前页面这个站点没有 Cookie）'
  const lines = cookies.map((c) => {
    const flags = [c.httpOnly ? 'HttpOnly' : '', c.secure ? 'Secure' : '', sameSiteLabel(c.sameSite)].filter(Boolean).join(', ')
    return `${c.name}=${c.value} (domain: ${c.domain ?? ''}, path: ${c.path ?? ''}${flags ? ', ' + flags : ''})`
  })
  return joinCappedLines(lines, COOKIE_TEXT_MAX, lines.length)
}

/** Cookie 输出的总字符上限。 */
export const COOKIE_TEXT_MAX = 4000

/** 网络请求编号必须是 1 起的整数（1.5 之类的会落到 undefined 上）。 */
export function validNetworkIndex(index: unknown): number | null {
  if (typeof index !== 'number' || !Number.isInteger(index) || index < 1) return null
  return index
}
