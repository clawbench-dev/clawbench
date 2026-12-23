import { ref } from 'vue'
import { appLog } from '@/utils/appLog'

/**
 * 浏览器页签里「浏览器本身」的那部分状态：历史记录、常用站点、地址栏联想、
 * 会话恢复（上次开着哪些标签）、清除浏览数据。
 *
 * 与「网页怎么渲染」无关——桌面端是 `<webview>`、安卓端是原生盖上去的一块
 * WebView，但用户看到的历史 / 新标签页 / 菜单是同一份界面、同一份数据。
 * 抽出来还有一个好处：这些规则都是**写错了不会报错、只会看起来不对**的地方
 * （同一页看十遍不该有十条历史、常用站点要按访问次数排），放这里能单测。
 *
 * 另外两样本机数据也在这里（都只存在 localStorage）：
 *  - **书签**（菜单里的星标 /「书签」列表）；
 *  - **最近打开的标签页**（关掉的标签，点了重新打开）。
 *
 * 数据存在 localStorage（只在本机）：浏览器页签的数据本来都在客户端，历史
 * 没有理由多一条服务端同步路径。
 */

const HISTORY_KEY = 'clawbench_browser_history'
const TABS_KEY = 'clawbench_browser_tabs'
const BOOKMARKS_KEY = 'clawbench_browser_bookmarks'
const CLOSED_KEY = 'clawbench_browser_closed'

/** 一条历史。 */
export interface HistoryEntry {
  url: string
  title: string
  visitedAt: number
  /**
   * 站点图标（http(s) 地址或 data URL；空 = 还没有）。
   *
   * 列表里没有图标就退回首字母——用户明明打开过这个站，列表却只画一个首字母，
   * 看起来像图标没加载出来。牌子是「有没有」，不是「必填」：老数据 / 拿不到图标
   * 的站点照样存一条空串。
   */
  favicon: string
}

/** 新标签页上的一个常用站点。 */
export interface TopSite {
  url: string
  title: string
  visits: number
  favicon: string
}

/** 地址栏下拉里的一条联想。 */
export interface AddressSuggestion {
  url: string
  title: string
  /** true = 拿输入当搜索词那一条（永远排最后）。 */
  search: boolean
}

/** 上次开着的一个标签（会话恢复用）。 */
export interface SavedTab {
  url: string
  title: string
  active?: boolean
}

/** 一个书签。 */
export interface BookmarkEntry {
  url: string
  title: string
  addedAt: number
  /** 站点图标（空 = 用首字母占位）。 */
  favicon: string
}

/** 一个最近关掉的标签。 */
export interface ClosedTabEntry {
  url: string
  title: string
  closedAt: number
  /** 站点图标（空 = 用首字母占位）。 */
  favicon: string
}

export const HISTORY_MAX = 300
export const TOP_SITES_MAX = 8
export const SUGGEST_MAX = 6
export const RECENT_MAX = 6
export const SAVED_TABS_MAX = 8
export const BOOKMARKS_MAX = 200
export const CLOSED_MAX = 20
/** 一条图标最多留多少字符（存进 localStorage，超大的值会把存储撑爆）。 */
export const FAVICON_MAX = 8192

/** 只认 http/https：其它协议不进历史、也不恢复。 */
export function isRecordableUrl(url: string): boolean {
  try {
    const u = new URL(url)
    return u.protocol === 'http:' || u.protocol === 'https:'
  } catch {
    return false
  }
}

/**
 * 清洗一条图标值：只认 http(s) 地址或 data:image/（网页给的那两种），
 * 不合规 / 太长就丢掉——调用方据此退回字母占位。
 */
export function cleanFavicon(value: unknown): string {
  if (typeof value !== 'string') return ''
  const s = value.trim()
  if (!s || s.length > FAVICON_MAX) return ''
  if (s.startsWith('data:image/')) return s.indexOf(',') > 0 ? s : ''
  if (s.startsWith('https://') || s.startsWith('http://')) return s
  return ''
}

/**
 * 往一份历史里记一条，返回新数组（最新在前、同网址只留最近一次）。
 *
 * 新的一次没带图标时沿用这条记录原来那个：页面刚加载完还没收到图标时记下的
 * 历史，不该把已有的图标擦掉。
 */
export function recordInto(
  entries: HistoryEntry[],
  url: string,
  title: string,
  visitedAt: number,
  favicon = '',
): HistoryEntry[] {
  if (!isRecordableUrl(url)) return entries
  const rest = entries.filter((e) => e.url !== url)
  const kept = cleanFavicon(favicon) || entries.find((e) => e.url === url)?.favicon || ''
  const next = [{ url, title: title || '', visitedAt, favicon: kept }, ...rest]
  return next.length > HISTORY_MAX ? next.slice(0, HISTORY_MAX) : next
}

/** 常用站点：按访问次数排，同一 host 只算一个（取它最近那一页）。 */
export function topSitesOf(entries: HistoryEntry[], limit = TOP_SITES_MAX): TopSite[] {
  const counts = new Map<string, number>()
  const first = new Map<string, HistoryEntry>()
  for (const e of entries) {
    let host: string
    try {
      host = new URL(e.url).host
    } catch {
      continue
    }
    if (!host) continue
    counts.set(host, (counts.get(host) ?? 0) + 1)
    // 遍历是「最新在前」，所以每个 host 第一次遇到的就是最近那一页。
    if (!first.has(host)) first.set(host, e)
  }
  const sites: TopSite[] = []
  for (const [host, entry] of first) {
    sites.push({
      url: entry.url,
      title: entry.title || entry.url,
      visits: counts.get(host) ?? 1,
      favicon: entry.favicon || '',
    })
  }
  sites.sort((a, b) => b.visits - a.visits)
  return sites.slice(0, limit)
}

/**
 * 地址栏联想：标题或网址里包含输入内容的历史，最后再加一条「搜索」。
 *
 * 输入为空时不给联想（点开地址栏就掉一串列表很吵）。搜索那条永远排最后：
 * 用户输的东西可能就是他想要的词，但历史命中更可能是他要的。
 */
export function suggestFor(
  entries: HistoryEntry[],
  input: string,
  searchUrlFor: (q: string) => string,
): AddressSuggestion[] {
  const q = input.trim()
  if (!q) return []
  const lower = q.toLowerCase()
  const out: AddressSuggestion[] = []
  for (const e of entries) {
    if (e.url.toLowerCase().includes(lower) || (e.title || '').toLowerCase().includes(lower)) {
      out.push({ url: e.url, title: e.title || e.url, search: false })
      if (out.length >= SUGGEST_MAX - 1) break
    }
  }
  out.push({ url: searchUrlFor(q), title: q, search: true })
  return out
}

/** 读回存下来的历史（坏数据丢掉，不抛）。 */
export function parseHistory(raw: string | null): HistoryEntry[] {
  if (!raw) return []
  try {
    const parsed = JSON.parse(raw) as unknown
    if (!Array.isArray(parsed)) return []
    const out: HistoryEntry[] = []
    for (const item of parsed) {
      if (!item || typeof item !== 'object') continue
      const e = item as { url?: unknown; title?: unknown; visitedAt?: unknown; favicon?: unknown }
      const url = typeof e.url === 'string' ? e.url : ''
      if (!isRecordableUrl(url)) continue
      out.push({
        url,
        title: typeof e.title === 'string' ? e.title : '',
        visitedAt: typeof e.visitedAt === 'number' ? e.visitedAt : 0,
        favicon: cleanFavicon(e.favicon),
      })
      if (out.length >= HISTORY_MAX) break
    }
    return out
  } catch {
    return []
  }
}

/** 历史里的时间：今天只给时分，别的给月-日（与安卓端同一个口径）。 */
export function formatHistoryTime(ts: number, now = new Date()): string {
  if (!ts) return ''
  const d = new Date(ts)
  const sameDay = d.getFullYear() === now.getFullYear() && d.getMonth() === now.getMonth()
    && d.getDate() === now.getDate()
  const pad = (n: number) => String(n).padStart(2, '0')
  return sameDay
    ? `${pad(d.getHours())}:${pad(d.getMinutes())}`
    : `${pad(d.getMonth() + 1)}-${pad(d.getDate())}`
}

/** 网址的 host[:port]（新标签页上那行小字）。 */
export function shortHost(url: string): string {
  try {
    const u = new URL(url)
    return u.port ? `${u.hostname}:${u.port}` : u.hostname
  } catch {
    return url
  }
}

/** 站点方块里的字：标题或网址的第一个字符（大写）。 */
export function letterOf(s: string): string {
  const t = (s || '').trim()
  return t ? t.slice(0, 1).toUpperCase() : '?'
}

/** 上次开着的标签（从存下来的 JSON 里挑出能恢复的）。 */
export function parseSavedTabs(raw: string | null): SavedTab[] {
  if (!raw) return []
  try {
    const parsed = JSON.parse(raw) as unknown
    if (!Array.isArray(parsed)) return []
    const out: SavedTab[] = []
    for (const item of parsed) {
      if (!item || typeof item !== 'object') continue
      const t = item as { url?: unknown; title?: unknown; active?: unknown }
      const url = typeof t.url === 'string' ? t.url : ''
      if (!isRecordableUrl(url)) continue
      out.push({
        url,
        title: typeof t.title === 'string' ? t.title : '',
        active: t.active === true,
      })
      if (out.length >= SAVED_TABS_MAX) break
    }
    return out
  } catch {
    return []
  }
}

/** 把当前标签清单写成 JSON（只保留能恢复的）。 */
export function serializeSavedTabs(
  tabs: Array<{ url: string; title: string }>,
  activeUrl: string,
): string {
  const kept: SavedTab[] = []
  for (const t of tabs) {
    if (!isRecordableUrl(t.url)) continue
    kept.push({ url: t.url, title: t.title || '', active: t.url === activeUrl })
    if (kept.length >= SAVED_TABS_MAX) break
  }
  return JSON.stringify(kept)
}

/** 读回上次的标签。 */
export function loadSavedTabs(): SavedTab[] {
  try {
    return parseSavedTabs(localStorage.getItem(TABS_KEY))
  } catch {
    return []
  }
}

/** 保存当前标签（标签变化 / 面板卸载时调）。 */
export function saveSavedTabs(
  tabs: Array<{ url: string; title: string }>,
  activeUrl: string,
): void {
  try {
    localStorage.setItem(TABS_KEY, serializeSavedTabs(tabs, activeUrl))
  } catch {
    // 存不下不影响浏览：这一次只是不恢复。
  }
}

/** 清掉存下来的标签。 */
export function clearSavedTabs(): void {
  try {
    localStorage.removeItem(TABS_KEY)
  } catch {
    // 忽略
  }
}

/** 读回书签（坏数据跳过，不抛）。 */
export function parseBookmarks(raw: string | null): BookmarkEntry[] {
  if (!raw) return []
  try {
    const parsed = JSON.parse(raw) as unknown
    if (!Array.isArray(parsed)) return []
    const out: BookmarkEntry[] = []
    for (const item of parsed) {
      if (!item || typeof item !== 'object') continue
      const e = item as { url?: unknown; title?: unknown; addedAt?: unknown; favicon?: unknown }
      const url = typeof e.url === 'string' ? e.url : ''
      if (!isRecordableUrl(url)) continue
      out.push({
        url,
        title: typeof e.title === 'string' ? e.title : '',
        addedAt: typeof e.addedAt === 'number' ? e.addedAt : 0,
        favicon: cleanFavicon(e.favicon),
      })
      if (out.length >= BOOKMARKS_MAX) break
    }
    return out
  } catch {
    return []
  }
}

/** 读回最近关掉的标签（坏数据跳过）。 */
export function parseClosedTabs(raw: string | null): ClosedTabEntry[] {
  if (!raw) return []
  try {
    const parsed = JSON.parse(raw) as unknown
    if (!Array.isArray(parsed)) return []
    const out: ClosedTabEntry[] = []
    for (const item of parsed) {
      if (!item || typeof item !== 'object') continue
      const e = item as { url?: unknown; title?: unknown; closedAt?: unknown; favicon?: unknown }
      const url = typeof e.url === 'string' ? e.url : ''
      if (!isRecordableUrl(url)) continue
      out.push({
        url,
        title: typeof e.title === 'string' ? e.title : '',
        closedAt: typeof e.closedAt === 'number' ? e.closedAt : 0,
        favicon: cleanFavicon(e.favicon),
      })
      if (out.length >= CLOSED_MAX) break
    }
    return out
  } catch {
    return []
  }
}

/**
 * 清除浏览数据：清本机的历史与存下来的标签，再（能清时）清浏览器分区的
 * Cookie / 本地存储 / 缓存。
 *
 * 分区那一步要主进程做（渲染层拿不到 `session`），所以走可选的桥
 * `browserClearData`；老壳没有它时只清本机历史，并把这件事如实写进结果。
 *
 * 返回做了哪些事：`['partition', 'local']` / `['local']`。
 */
export interface ClearDataDeps {
  clearPartition?: () => Promise<boolean>
}

export async function clearBrowserData(deps: ClearDataDeps): Promise<string[]> {
  const done: string[] = []
  if (deps.clearPartition) {
    try {
      const ok = await deps.clearPartition()
      if (ok) done.push('partition')
    } catch (err) {
      appLog.w('BrowserChrome', 'clearPartition failed', err)
    }
  }
  clearHistory()
  clearSavedTabs()
  clearRecentlyClosed()
  done.push('local')
  return done
}

/** 历史（模块级一份：面板切走再回来还是同一份，不用每次重读磁盘）。 */
const history = ref<HistoryEntry[]>([])
let loaded = false

function persist(): void {
  try {
    localStorage.setItem(HISTORY_KEY, JSON.stringify(history.value))
  } catch {
    // 存不下不影响浏览：这一份仍然活在内存里。
  }
}

/** 读一次历史（幂等）。 */
export function loadHistory(): void {
  if (loaded) return
  loaded = true
  try {
    history.value = parseHistory(localStorage.getItem(HISTORY_KEY))
  } catch {
    history.value = []
  }
}

/** 记一条访问（同网址只留最近一次；favicon 非空时一起记下）。 */
export function recordVisit(
  url: string,
  title: string,
  visitedAt = Date.now(),
  favicon = '',
): void {
  loadHistory()
  const next = recordInto(history.value, url, title, visitedAt, favicon)
  if (next === history.value) return
  history.value = next
  persist()
}

/**
 * 补上某条历史的站点图标（图标往往比页面标题晚到一点）。
 * 没这条历史 / 图标为空 / 没变化就什么都不做。
 */
export function setHistoryFavicon(url: string, favicon: string): void {
  loadHistory()
  const icon = cleanFavicon(favicon)
  if (!url || !icon) return
  let changed = false
  history.value = history.value.map((e) => {
    if (e.url !== url || e.favicon === icon) return e
    changed = true
    return { ...e, favicon: icon }
  })
  if (changed) persist()
}

/** 删一条历史。 */
export function removeVisit(url: string): void {
  const next = history.value.filter((e) => e.url !== url)
  if (next.length === history.value.length) return
  history.value = next
  persist()
}

/** 清空历史。 */
export function clearHistory(): void {
  history.value = []
  persist()
}

/** 书签（模块级一份：面板切走再回来还是同一份）。 */
const bookmarks = ref<BookmarkEntry[]>([])
let bookmarksLoaded = false

function persistBookmarks(): void {
  try {
    localStorage.setItem(BOOKMARKS_KEY, JSON.stringify(bookmarks.value))
  } catch {
    // 存不下不影响浏览。
  }
}

/** 读一次书签（幂等）。 */
export function loadBookmarks(): void {
  if (bookmarksLoaded) return
  bookmarksLoaded = true
  try {
    bookmarks.value = parseBookmarks(localStorage.getItem(BOOKMARKS_KEY))
  } catch {
    bookmarks.value = []
  }
}

/** 这个网址收藏了没有（星标是实心还是空心看它）。 */
export function isBookmarked(url: string | undefined): boolean {
  if (!url) return false
  return bookmarks.value.some((b) => b.url === url)
}

/**
 * 收藏 / 取消收藏（点星标就是这一下）。
 * @returns true = 这次是「加进书签」，false = 这次是「取消收藏」
 */
export function toggleBookmark(
  url: string,
  title: string,
  addedAt = Date.now(),
  favicon = '',
): boolean {
  loadBookmarks()
  if (!isRecordableUrl(url)) return false
  if (isBookmarked(url)) {
    removeBookmark(url)
    return false
  }
  bookmarks.value = [
    { url, title: title || '', addedAt, favicon: cleanFavicon(favicon) },
    ...bookmarks.value,
  ].slice(0, BOOKMARKS_MAX)
  persistBookmarks()
  return true
}

/**
 * 补上某个书签的站点图标（收藏时图标可能还没到，之后收到了再补）。
 */
export function setBookmarkFavicon(url: string, favicon: string): void {
  loadBookmarks()
  const icon = cleanFavicon(favicon)
  if (!url || !icon) return
  let changed = false
  bookmarks.value = bookmarks.value.map((b) => {
    if (b.url !== url || b.favicon === icon) return b
    changed = true
    return { ...b, favicon: icon }
  })
  if (changed) persistBookmarks()
}

/** 删一个书签。 */
export function removeBookmark(url: string): void {
  const next = bookmarks.value.filter((b) => b.url !== url)
  if (next.length === bookmarks.value.length) return
  bookmarks.value = next
  persistBookmarks()
}

/** 清空书签。 */
export function clearBookmarks(): void {
  bookmarks.value = []
  persistBookmarks()
}

/** 最近关掉的标签（模块级一份）。 */
const closedTabs = ref<ClosedTabEntry[]>([])
let closedLoaded = false

function persistClosed(): void {
  try {
    localStorage.setItem(CLOSED_KEY, JSON.stringify(closedTabs.value))
  } catch {
    // 存不下不影响浏览。
  }
}

/** 读一次「最近打开的标签页」（幂等）。 */
export function loadClosedTabs(): void {
  if (closedLoaded) return
  closedLoaded = true
  try {
    closedTabs.value = parseClosedTabs(localStorage.getItem(CLOSED_KEY))
  } catch {
    closedTabs.value = []
  }
}

/** 关掉一个标签时记一条（同网址只留最近一次，封顶 CLOSED_MAX 条，带站点图标）。 */
export function pushRecentlyClosed(
  url: string,
  title: string,
  closedAt = Date.now(),
  favicon = '',
): void {
  loadClosedTabs()
  if (!isRecordableUrl(url)) return
  const rest = closedTabs.value.filter((e) => e.url !== url)
  const kept = cleanFavicon(favicon) || closedTabs.value.find((e) => e.url === url)?.favicon || ''
  closedTabs.value = [{ url, title: title || '', closedAt, favicon: kept }, ...rest]
    .slice(0, CLOSED_MAX)
  persistClosed()
}

/** 从「最近打开的标签页」里删一条（重新打开它之后就不该还在列表里）。 */
export function removeRecentlyClosed(url: string): void {
  const next = closedTabs.value.filter((e) => e.url !== url)
  if (next.length === closedTabs.value.length) return
  closedTabs.value = next
  persistClosed()
}

/** 清空「最近打开的标签页」。 */
export function clearRecentlyClosed(): void {
  closedTabs.value = []
  persistClosed()
}

/** 面板里用：历史 + 常用站点 + 最近访问 + 删/清 + 书签 + 最近关闭。 */
export function useBrowserChrome() {
  loadHistory()
  loadBookmarks()
  loadClosedTabs()
  const recent = () => history.value.slice(0, RECENT_MAX)
  const topSites = () => topSitesOf(history.value)
  return {
    history,
    recent,
    topSites,
    removeVisit,
    clearHistory,
    bookmarks,
    closedTabs,
    toggleBookmark,
    removeBookmark,
    clearBookmarks,
    pushRecentlyClosed,
    removeRecentlyClosed,
    clearRecentlyClosed,
  }
}

/** 测试用：重置模块级缓存。 */
export function _resetBrowserChromeForTest(): void {
  history.value = []
  loaded = false
  bookmarks.value = []
  bookmarksLoaded = false
  closedTabs.value = []
  closedLoaded = false
}
