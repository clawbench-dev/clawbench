import { describe, it, expect, beforeEach } from 'vitest'

/**
 * 浏览器页签里「浏览器本身」那部分：历史、常用站点、联想、会话恢复、清数据。
 *
 * 这些都是**写错了不会报错、只会看起来不对**的地方（同一页看十遍不该有十条
 * 历史、常用站点要按访问次数排、联想里搜索那条要排最后），所以逐个钉住。
 */

import {
  _resetBrowserChromeForTest,
  cleanFavicon,
  clearBookmarks,
  clearBrowserData,
  clearHistory,
  clearRecentlyClosed,
  formatHistoryTime,
  isBookmarked,
  isRecordableUrl,
  letterOf,
  loadBookmarks,
  loadClosedTabs,
  loadHistory,
  parseBookmarks,
  parseClosedTabs,
  parseHistory,
  parseSavedTabs,
  pushRecentlyClosed,
  recordInto,
  recordVisit,
  removeBookmark,
  removeRecentlyClosed,
  removeVisit,
  serializeSavedTabs,
  setBookmarkFavicon,
  setHistoryFavicon,
  shortHost,
  suggestFor,
  toggleBookmark,
  topSitesOf,
  useBrowserChrome,
  type HistoryEntry,
} from '@/composables/useBrowserChrome'

beforeEach(() => {
  localStorage.clear()
  _resetBrowserChromeForTest()
})

function entry(url: string, title = '', visitedAt = 1000): HistoryEntry {
  return { url, title, visitedAt, favicon: '' }
}

describe('isRecordableUrl', () => {
  it('accepts http and https only', () => {
    expect(isRecordableUrl('http://localhost:3000/')).toBe(true)
    expect(isRecordableUrl('https://example.com/a')).toBe(true)
    // 其它协议不进历史（也不该被联想点开）：file: 读本机文件、javascript: 执行脚本。
    expect(isRecordableUrl('file:///etc/passwd')).toBe(false)
    expect(isRecordableUrl('javascript:alert(1)')).toBe(false)
    expect(isRecordableUrl('about:blank')).toBe(false)
    expect(isRecordableUrl('')).toBe(false)
  })
})

describe('recordInto', () => {
  it('puts the newest entry first', () => {
    const a = recordInto([], 'https://a.test/', 'A', 1)
    const b = recordInto(a, 'https://b.test/', 'B', 2)
    expect(b.map((e) => e.url)).toEqual(['https://b.test/', 'https://a.test/'])
  })

  it('keeps one entry per url (visiting the same page ten times is still one row)', () => {
    let list: HistoryEntry[] = []
    for (let i = 0; i < 10; i++) {
      list = recordInto(list, 'https://a.test/', `A${i}`, i)
    }
    expect(list).toHaveLength(1)
    expect(list[0].title).toBe('A9')
    expect(list[0].visitedAt).toBe(9)
  })

  it('refuses a non-http url without touching the list', () => {
    const before = [entry('https://a.test/')]
    expect(recordInto(before, 'file:///etc/passwd', 'x', 1)).toBe(before)
  })

  it('caps the list and drops the oldest', () => {
    let list: HistoryEntry[] = []
    for (let i = 0; i < 310; i++) list = recordInto(list, `https://a.test/${i}`, `A${i}`, i)
    expect(list).toHaveLength(300)
    expect(list[0].url).toBe('https://a.test/309')
  })
})

describe('topSitesOf', () => {
  it('ranks by visit count, not recency', () => {
    const list = [
      entry('https://often.test/1', 'Often 1'),
      entry('https://often.test/2', 'Often 2'),
      entry('https://often.test/3', 'Often 3'),
      entry('https://rare.test/', 'Rare'),
    ]
    const sites = topSitesOf(list)
    expect(sites[0].url).toBe('https://often.test/1')
    expect(sites[0].visits).toBe(3)
    expect(sites[1].url).toBe('https://rare.test/')
  })

  it('counts one site per host and keeps its most recent page', () => {
    const list = [
      entry('https://a.test/new', 'New'),
      entry('https://a.test/old', 'Old'),
    ]
    const sites = topSitesOf(list)
    expect(sites).toHaveLength(1)
    expect(sites[0].url).toBe('https://a.test/new')
    expect(sites[0].visits).toBe(2)
  })

  it('caps the number of sites', () => {
    const list: HistoryEntry[] = []
    for (let i = 0; i < 20; i++) list.push(entry(`https://s${i}.test/`, `S${i}`))
    expect(topSitesOf(list)).toHaveLength(8)
  })
})

describe('suggestFor', () => {
  const search = (q: string) => `https://www.bing.com/search?q=${encodeURIComponent(q)}`

  it('matches title and url, and always ends with a search row', () => {
    const list = [entry('https://github.com/a/b', 'octocat/Hello-World')]
    const out = suggestFor(list, 'github', search)
    expect(out).toHaveLength(2)
    expect(out[0]).toMatchObject({ url: 'https://github.com/a/b', search: false })
    expect(out[1]).toMatchObject({ url: search('github'), search: true })
  })

  it('matches the title too, not just the url', () => {
    const list = [entry('https://x.test/1', '构建 · 接口说明')]
    const out = suggestFor(list, '接口', search)
    expect(out[0].url).toBe('https://x.test/1')
  })

  it('gives nothing at all for an empty input (no list on focus)', () => {
    expect(suggestFor([entry('https://a.test/')], '   ', search)).toEqual([])
  })

  it('caps history rows so the search row is never pushed out', () => {
    const list: HistoryEntry[] = []
    for (let i = 0; i < 20; i++) list.push(entry(`https://a${i}.test/`, `a${i}`))
    const out = suggestFor(list, 'a', search)
    expect(out).toHaveLength(6)
    expect(out[out.length - 1].search).toBe(true)
  })
})

describe('parseHistory', () => {
  it('drops broken rows instead of throwing', () => {
    const raw = JSON.stringify([
      { url: 'https://a.test/', title: 'A', visitedAt: 1 },
      { url: 'file:///etc/passwd', title: 'bad', visitedAt: 2 },
      { nope: true },
      null,
      { url: 'https://b.test/', title: 'B', visitedAt: 3 },
    ])
    const out = parseHistory(raw)
    expect(out.map((e) => e.url)).toEqual(['https://a.test/', 'https://b.test/'])
  })

  it('returns an empty list for garbage', () => {
    expect(parseHistory('not json')).toEqual([])
    expect(parseHistory(null)).toEqual([])
    expect(parseHistory('{"a":1}')).toEqual([])
  })
})

describe('the reactive history store', () => {
  it('records, persists and reloads', () => {
    recordVisit('https://a.test/', 'A', 1)
    expect(useBrowserChrome().history.value).toHaveLength(1)
    expect(localStorage.getItem('clawbench_browser_history')).toContain('https://a.test/')
  })

  it('removes a single entry and clears the rest', () => {
    recordVisit('https://a.test/', 'A', 1)
    recordVisit('https://b.test/', 'B', 2)
    removeVisit('https://a.test/')
    expect(useBrowserChrome().history.value.map((e) => e.url)).toEqual(['https://b.test/'])
    clearHistory()
    expect(useBrowserChrome().history.value).toEqual([])
  })

  it('recent() returns the newest few for the new tab page', () => {
    for (let i = 0; i < 10; i++) recordVisit(`https://s${i}.test/`, `S${i}`, i)
    expect(useBrowserChrome().recent()).toHaveLength(6)
    expect(useBrowserChrome().recent()[0].url).toBe('https://s9.test/')
  })

  it('loads from storage once', () => {
    localStorage.setItem('clawbench_browser_history', JSON.stringify([
      { url: 'https://a.test/', title: 'A', visitedAt: 1 },
    ]))
    loadHistory()
    expect(useBrowserChrome().history.value).toHaveLength(1)
  })
})

describe('saved tabs (session restore)', () => {
  it('serializes only http(s) tabs and marks the active one', () => {
    const raw = serializeSavedTabs(
      [
        { url: 'https://a.test/', title: 'A' },
        { url: 'about:blank', title: '' },
        { url: 'https://b.test/', title: 'B' },
      ],
      'https://b.test/',
    )
    const out = parseSavedTabs(raw)
    expect(out.map((t) => t.url)).toEqual(['https://a.test/', 'https://b.test/'])
    expect(out.find((t) => t.active)?.url).toBe('https://b.test/')
  })

  it('drops broken data instead of throwing', () => {
    expect(parseSavedTabs('nope')).toEqual([])
    expect(parseSavedTabs(null)).toEqual([])
    expect(parseSavedTabs(JSON.stringify([{ url: 'file:///x' }, { url: 'https://a.test/' }])))
      .toHaveLength(1)
  })

  it('caps at the tab limit', () => {
    const many = Array.from({ length: 20 }, (_, i) => ({ url: `https://s${i}.test/`, title: `S${i}` }))
    expect(parseSavedTabs(serializeSavedTabs(many, 'https://s0.test/'))).toHaveLength(8)
  })
})

describe('clearBrowserData', () => {
  it('clears the partition when the host can, then local history and saved tabs', async () => {
    recordVisit('https://a.test/', 'A', 1)
    localStorage.setItem('clawbench_browser_tabs', '[]')
    const done = await clearBrowserData({ clearPartition: async () => true })
    expect(done).toEqual(['partition', 'local'])
    expect(useBrowserChrome().history.value).toEqual([])
    expect(localStorage.getItem('clawbench_browser_tabs')).toBeNull()
  })

  it('says so when the host cannot clear cookies (old shell / android)', async () => {
    recordVisit('https://a.test/', 'A', 1)
    const done = await clearBrowserData({})
    expect(done).toEqual(['local'])
    expect(useBrowserChrome().history.value).toEqual([])
  })

  it('still clears local data when the partition clear throws', async () => {
    recordVisit('https://a.test/', 'A', 1)
    const done = await clearBrowserData({
      clearPartition: async () => { throw new Error('boom') },
    })
    expect(done).toEqual(['local'])
  })

  it('does not claim the partition was cleared when the host answered false', async () => {
    const done = await clearBrowserData({ clearPartition: async () => false })
    expect(done).not.toContain('partition')
  })
})

describe('small formatters', () => {
  it('formats today as HH:MM and other days as MM-DD', () => {
    const now = new Date(2026, 11, 18, 15, 30)
    const today = new Date(2026, 11, 18, 14, 32).getTime()
    const earlier = new Date(2026, 11, 17, 9, 5).getTime()
    expect(formatHistoryTime(today, now)).toBe('14:32')
    expect(formatHistoryTime(earlier, now)).toBe('12-17')
    expect(formatHistoryTime(0, now)).toBe('')
  })

  it('shortens a url to its host and port', () => {
    expect(shortHost('http://localhost:4173/a/b')).toBe('localhost:4173')
    expect(shortHost('https://example.com/x')).toBe('example.com')
    expect(shortHost('not a url')).toBe('not a url')
  })

  it('takes the first character for a site box, upper-cased', () => {
    expect(letterOf('github')).toBe('G')
    expect(letterOf('  站点')).toBe('站')
    expect(letterOf('')).toBe('?')
  })
})


// ── 书签（那只星标 + 菜单里的「书签」） ───────────────────────────────────

describe('bookmarks', () => {
  it('toggles a bookmark: first press adds, second removes', () => {
    expect(isBookmarked('https://a.test/')).toBe(false)
    expect(toggleBookmark('https://a.test/', 'A', 1)).toBe(true)
    expect(isBookmarked('https://a.test/')).toBe(true)
    expect(useBrowserChrome().bookmarks.value[0]).toMatchObject({ url: 'https://a.test/', title: 'A', addedAt: 1 })
    expect(toggleBookmark('https://a.test/', 'A', 2)).toBe(false)
    expect(isBookmarked('https://a.test/')).toBe(false)
    expect(useBrowserChrome().bookmarks.value).toEqual([])
  })

  it('keeps one row per url, newest first, and persists', () => {
    toggleBookmark('https://a.test/', 'A1', 1)
    toggleBookmark('https://b.test/', 'B', 2)
    // 同一网址再收藏一次（先取消再加）后应在最前面
    removeBookmark('https://a.test/')
    toggleBookmark('https://a.test/', 'A2', 3)
    expect(useBrowserChrome().bookmarks.value.map((b) => b.url)).toEqual([
      'https://a.test/', 'https://b.test/',
    ])
    expect(localStorage.getItem('clawbench_browser_bookmarks')).toContain('A2')
  })

  it('refuses non-http urls', () => {
    expect(toggleBookmark('file:///etc/passwd', 'x', 1)).toBe(false)
    expect(toggleBookmark('about:blank', 'x', 1)).toBe(false)
    expect(useBrowserChrome().bookmarks.value).toEqual([])
  })

  it('caps the number of bookmarks', () => {
    for (let i = 0; i < 220; i++) toggleBookmark(`https://a.test/${i}`, `A${i}`, i)
    expect(useBrowserChrome().bookmarks.value).toHaveLength(200)
  })

  it('parses stored bookmarks and drops bad rows', () => {
    const raw = JSON.stringify([
      { url: 'https://a.test/', title: 'A', addedAt: 1 },
      { url: 'file:///x', title: 'bad' },
      { nope: true },
      null,
    ])
    expect(parseBookmarks(raw)).toHaveLength(1)
    expect(parseBookmarks('not json')).toEqual([])
    expect(parseBookmarks(null)).toEqual([])
  })

  it('loads from storage once, and clearBookmarks empties it', () => {
    localStorage.setItem('clawbench_browser_bookmarks', JSON.stringify([
      { url: 'https://a.test/', title: 'A', addedAt: 1 },
    ]))
    loadBookmarks()
    expect(useBrowserChrome().bookmarks.value).toHaveLength(1)
    clearBookmarks()
    expect(useBrowserChrome().bookmarks.value).toEqual([])
  })
})

// ── 最近打开的标签页（关掉的标签） ────────────────────────────────────────

describe('recently closed tabs', () => {
  it('records the closed url, newest first, deduped', () => {
    pushRecentlyClosed('https://a.test/', 'A', 1)
    pushRecentlyClosed('https://b.test/', 'B', 2)
    pushRecentlyClosed('https://a.test/', 'A', 3)
    const list = useBrowserChrome().closedTabs.value
    expect(list.map((c) => c.url)).toEqual(['https://a.test/', 'https://b.test/'])
    expect(localStorage.getItem('clawbench_browser_closed')).toContain('https://b.test/')
  })

  it('caps at 20 and refuses non-http urls', () => {
    for (let i = 0; i < 30; i++) pushRecentlyClosed(`https://s${i}.test/`, `S${i}`, i)
    expect(useBrowserChrome().closedTabs.value).toHaveLength(20)
    const before = useBrowserChrome().closedTabs.value.length
    pushRecentlyClosed('about:blank', '', 1)
    expect(useBrowserChrome().closedTabs.value).toHaveLength(before)
  })

  it('removes one entry (after reopening it) and clears the rest', () => {
    pushRecentlyClosed('https://a.test/', 'A', 1)
    pushRecentlyClosed('https://b.test/', 'B', 2)
    removeRecentlyClosed('https://a.test/')
    expect(useBrowserChrome().closedTabs.value.map((c) => c.url)).toEqual(['https://b.test/'])
    clearRecentlyClosed()
    expect(useBrowserChrome().closedTabs.value).toEqual([])
  })

  it('parses stored rows and ignores garbage', () => {
    expect(parseClosedTabs(JSON.stringify([{ url: 'https://a.test/', title: 'A', closedAt: 5 }]))).toHaveLength(1)
    expect(parseClosedTabs('nope')).toEqual([])
    expect(parseClosedTabs(JSON.stringify([{ url: 'file:///x' }]))).toEqual([])
  })

  it('clearBrowserData also wipes the recently-closed list (but not bookmarks)', async () => {
    toggleBookmark('https://kept.test/', 'Kept', 1)
    pushRecentlyClosed('https://closed.test/', 'C', 1)
    await clearBrowserData({})
    expect(useBrowserChrome().closedTabs.value).toEqual([])
    // Chrome 的「清除浏览数据」默认不动书签。
    expect(useBrowserChrome().bookmarks.value.some((b) => b.url === 'https://kept.test/')).toBe(true)
  })

  it('loads from storage once', () => {
    localStorage.setItem('clawbench_browser_closed', JSON.stringify([
      { url: 'https://a.test/', title: 'A', closedAt: 1 },
    ]))
    loadClosedTabs()
    expect(useBrowserChrome().closedTabs.value).toHaveLength(1)
  })
})

// ── 站点图标（favicon）：历史 / 书签 / 最近关闭都要存得住 ──────────────────

describe('site icons (favicons)', () => {
  const ICON = 'https://a.test/favicon.ico'
  const DATA_ICON = 'data:image/png;base64,AAAA'

  it('accepts http(s) and data:image values, and throws away everything else', () => {
    expect(cleanFavicon(ICON)).toBe(ICON)
    expect(cleanFavicon(DATA_ICON)).toBe(DATA_ICON)
    expect(cleanFavicon('javascript:alert(1)')).toBe('')
    expect(cleanFavicon('file:///etc/passwd')).toBe('')
    expect(cleanFavicon('data:text/html,hi')).toBe('')
    expect(cleanFavicon('')).toBe('')
    expect(cleanFavicon(null)).toBe('')
    expect(cleanFavicon('https://a.test/' + 'x'.repeat(9000))).toBe('')
  })

  it('records the icon with the visit and reads it back', () => {
    recordVisit('https://a.test/', 'A', 1, ICON)
    expect(useBrowserChrome().history.value[0].favicon).toBe(ICON)
    const back = parseHistory(localStorage.getItem('clawbench_browser_history'))
    expect(back[0].favicon).toBe(ICON)
  })

  it('keeps the old icon when a later visit carries none', () => {
    recordVisit('https://a.test/', 'A', 1, ICON)
    // 页面加载完还没收到图标时又记了一次历史：不能把已有图标擦掉。
    recordVisit('https://a.test/', 'A2', 2)
    expect(useBrowserChrome().history.value[0].favicon).toBe(ICON)
  })

  it('fills the icon in for a history row and hands it to top sites', () => {
    recordVisit('https://a.test/', 'A', 1)
    expect(useBrowserChrome().history.value[0].favicon).toBe('')
    setHistoryFavicon('https://a.test/', ICON)
    expect(useBrowserChrome().history.value[0].favicon).toBe(ICON)
    expect(topSitesOf(useBrowserChrome().history.value)[0].favicon).toBe(ICON)
    // 不在历史里的网址不新建条目。
    setHistoryFavicon('https://nope.test/', ICON)
    expect(useBrowserChrome().history.value).toHaveLength(1)
  })

  it('stores the icon with a bookmark, and can fill it in later', () => {
    toggleBookmark('https://a.test/', 'A', 1, ICON)
    expect(useBrowserChrome().bookmarks.value[0].favicon).toBe(ICON)
    expect(parseBookmarks(localStorage.getItem('clawbench_browser_bookmarks'))[0].favicon).toBe(ICON)

    toggleBookmark('https://b.test/', 'B', 2)
    expect(useBrowserChrome().bookmarks.value.find((b) => b.url === 'https://b.test/')?.favicon).toBe('')
    setBookmarkFavicon('https://b.test/', DATA_ICON)
    expect(useBrowserChrome().bookmarks.value.find((b) => b.url === 'https://b.test/')?.favicon).toBe(DATA_ICON)
    setBookmarkFavicon('https://nope.test/', ICON)
    expect(useBrowserChrome().bookmarks.value).toHaveLength(2)
  })

  it('stores the icon with a recently-closed tab and parses it back', () => {
    pushRecentlyClosed('https://a.test/', 'A', 1, ICON)
    expect(useBrowserChrome().closedTabs.value[0].favicon).toBe(ICON)
    expect(parseClosedTabs(localStorage.getItem('clawbench_browser_closed'))[0].favicon).toBe(ICON)
  })

  it('drops junk stored icons instead of putting them into the page', () => {
    localStorage.setItem('clawbench_browser_history', JSON.stringify([
      { url: 'https://a.test/', title: 'A', visitedAt: 1, favicon: 'javascript:alert(1)' },
    ]))
    loadHistory()
    expect(useBrowserChrome().history.value[0].favicon).toBe('')
  })
})
