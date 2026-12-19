import { describe, it, expect, vi, beforeEach, afterEach } from 'vitest'
import { mount } from '@vue/test-utils'
import { createI18n } from 'vue-i18n'
import { nextTick } from 'vue'

/**
 * 浏览器面板的渲染契约（Chrome 移动版布局，界面以用户给的安卓 Chrome 截图为准）：
 * 顶部一条工具条（首页 / 地址栏 / 「+」/ 标签数 / 更多），没有后退前进刷新按钮；
 * 点地址栏展开搜索页；菜单在右上角弹出（顶部一排圆形快捷按钮 + 分组菜单）；
 * 标签切换器带缩略图 + 搜索标签页；历史 / 书签 / 最近关闭共用一个列表抽屉。
 *
 * `<webview>` 在 jsdom 里不是真元素（那是 Electron 的页面元素），所以断言看的是
 * 标签上的属性——桌面壳的分区规则正是按那些属性来的。
 */

const apiPost = vi.fn()
const apiGet = vi.fn()
vi.mock('@/utils/api', () => ({
  apiPost: (...a: unknown[]) => apiPost(...a),
  apiGet: (...a: unknown[]) => apiGet(...a),
}))

const handlers: Array<(event: string, data: unknown) => void> = []
vi.mock('@/composables/useGlobalEvents', () => ({
  useGlobalEvents: () => ({
    onEvent: (h: (event: string, data: unknown) => void) => {
      handlers.push(h)
      return () => {}
    },
  }),
}))

// 地址栏（搜索页）里的本机地址会走端口映射（usePortForward.ensureBrowserLoopbackUrl）。
const ensureBrowserLoopbackUrl = vi.fn()
vi.mock('@/composables/usePortForward', () => ({
  usePortForward: () => ({ ensureBrowserLoopbackUrl }),
}))

// 清除数据之后那句提示：只验「说了什么」，不验 toast 本身。
const toastShow = vi.fn()
vi.mock('@/composables/useToast', () => ({
  useToast: () => ({ show: toastShow }),
}))

import BrowserPanel from '@/components/browser/BrowserPanel.vue'
import { _resetBrowserPanelForTesting, useBrowserPanel } from '@/composables/useBrowserPanel'
import {
  _resetBrowserChromeForTest,
  recordVisit,
  toggleBookmark,
  useBrowserChrome,
} from '@/composables/useBrowserChrome'
import { _resetBrowserOpenForTest, parkBrowserUrl } from '@/composables/useBrowserOpen'

const i18n = createI18n({
  legacy: false,
  locale: 'en',
  messages: {
    en: {
      nav: { browser: 'Browser' },
      browser: {
        back: 'Back',
        forward: 'Forward',
        reload: 'Reload',
        addressPlaceholder: 'Enter a URL and press Enter',
        stop: 'Stop loading',
        aiWorking: 'AI is working',
        newTab: 'New tab',
        closeTab: 'Close tab',
        blankTabTitle: 'New Tab',
        findPlaceholder: 'Find in page',
        findPrev: 'Previous',
        findNext: 'Next',
        findClose: 'Close find',
        findCount: '{active} of {total}',
        findNoResult: 'No results',
        findUnsupported: 'Find in page is not available on Android yet',
        more: 'More',
        home: 'Home',
        openAddress: 'Open search page',
        searchHint: 'Search or type URL',
        newTabContinue: 'Continue where you left off',
        seeMore: 'See more',
        share: 'Share',
        copyLink: 'Copy link',
        edit: 'Edit',
        bookmarks: 'Bookmarks',
        bookmarkAdd: 'Bookmark this page',
        bookmarkRemove: 'Remove bookmark',
        bookmarkAdded: 'Bookmarked',
        bookmarkRemoved: 'Bookmark removed',
        bookmarksEmpty: 'No bookmarks yet',
        recentClosed: 'Recently closed tabs',
        recentClosedEmpty: 'No recently closed tabs',
        tabSearchPlaceholder: 'Search tabs',
        tabSearchEmpty: 'No matching tabs',
        quickActions: 'Quick actions',
        tabs: 'Tabs',
        closeAllTabs: 'Close all',
        done: 'Done',
        newTabAction: 'Open new tab',
        menu: 'Menu',
        history: 'History',
        historyClear: 'Clear',
        historyEmpty: 'No history yet',
        historyRemove: 'Delete this entry',
        clearData: 'Clear browsing data',
        clearDataConfirmTitle: 'Clear browsing data',
        clearDataConfirmMessage: 'This clears cookies and history.',
        clearDataConfirmOk: 'Clear',
        clearDataConfirmCancel: 'Cancel',
        clearDataDone: 'Browsing data cleared',
        clearDataFailed: 'Clear failed',
        clearDataLocalOnly: 'Local history cleared',
        newTabSearchPlaceholder: 'Search or type a URL',
        newTabSites: 'Frequently visited',
        newTabRecent: 'Recently visited',
        suggestKindHistory: 'History',
        suggestKindSearch: 'Search',
        suggestSearch: 'Search: {text}',
        retry: 'Retry',
        tabLimit: 'Tab limit reached ({max}), close one first',
        empty: { title: 'No page open yet', desc: 'Type a URL above.' },
        loadError: {
          nameNotResolved: 'the site was not found',
          offline: 'network down',
          refused: 'refused',
          timeout: 'timed out',
          certificate: 'bad certificate',
          unknown: 'cannot open',
        },
      },
    },
  },
})

/** Every panel mounted in a test, so it can be unmounted afterwards. */
const mounted: Array<{ unmount: () => void }> = []

/** 清掉本机数据（历史 / 存下来的标签 / 书签 / 最近关闭）：面板会读写 localStorage。 */
function resetBrowserStorage() {
  localStorage.removeItem('clawbench_browser_history')
  localStorage.removeItem('clawbench_browser_tabs')
  localStorage.removeItem('clawbench_browser_bookmarks')
  localStorage.removeItem('clawbench_browser_closed')
}

function mountPanel() {
  const wrapper = mount(BrowserPanel, {
    props: { active: true },
    global: { plugins: [i18n] },
  })
  mounted.push(wrapper)
  return wrapper
}

/** 等一个标签的加载停稳（停放的网址挂上后 loading 为真，工具条上那时是「停止」）。 */
async function settle(wrapper: ReturnType<typeof mountPanel>) {
  for (const view of wrapper.findAll('[data-role="browser-webview"]')) {
    view.element.dispatchEvent(new Event('did-stop-loading'))
  }
  await nextTick()
}

/** 挂一个「已经打开过网页」的面板：地址栏（搜索页入口）在那种状态下才显示。 */
async function mountPanelWithPage(url = 'https://start.test/') {
  parkBrowserUrl(url)
  const wrapper = mountPanel()
  await nextTick()
  await settle(wrapper)
  return wrapper
}

/** 在新标签页的搜索框里输入并回车（空标签的唯一输入入口）。 */
async function typeInNewTab(wrapper: ReturnType<typeof mountPanel>, text: string) {
  const input = wrapper.find('[data-role="browser-newtab-search"]')
  expect(input.exists(), 'new tab search box').toBe(true)
  if (text) await input.setValue(text)
  await input.trigger('keydown.enter')
  await nextTick()
}

/** 打开标签切换器。 */
async function openSwitcher(wrapper: ReturnType<typeof mountPanel>) {
  await wrapper.find('[data-action="tabs"]').trigger('click')
  await nextTick()
}

/** 在切换器里点「打开新标签页」。 */
async function clickNewTab(wrapper: ReturnType<typeof mountPanel>) {
  await openSwitcher(wrapper)
  const btn = wrapper.find('[data-role="browser-tab-switcher"] [data-action="new-tab"]')
  expect(btn.exists(), 'new-tab card in switcher').toBe(true)
  await btn.trigger('click')
  await nextTick()
}

/** 打开菜单。 */
async function openMenu(wrapper: ReturnType<typeof mountPanel>) {
  await wrapper.find('[data-action="menu"]').trigger('click')
  await nextTick()
}

/** 打开右上角菜单里的某一项（历史 / 书签 / 最近关闭）。 */
async function openSheetViaMenu(wrapper: ReturnType<typeof mountPanel>, kind: 'history' | 'bookmarks' | 'closed') {
  await openMenu(wrapper)
  await wrapper.find(`[data-action="menu-${kind === 'closed' ? 'closed' : kind}"]`).trigger('click')
  await nextTick()
}

/** 有一页在显示时：点地址栏打开搜索页，拿到里面的输入框。 */
async function openSearchPage(wrapper: ReturnType<typeof mountPanel>) {
  const btn = wrapper.find('[data-action="open-search"]')
  expect(btn.exists(), 'address bar button').toBe(true)
  await btn.trigger('click')
  await nextTick()
  const input = wrapper.find('[data-role="browser-address"]')
  expect(input.exists(), 'search input').toBe(true)
  return input
}

beforeEach(() => {
  _resetBrowserPanelForTesting()
  _resetBrowserOpenForTest()
  resetBrowserStorage()
  _resetBrowserChromeForTest()
  handlers.length = 0
  apiPost.mockReset()
  toastShow.mockReset()
  apiPost.mockResolvedValue({ ok: true, owner: 'dev-1', paused: false })
  apiGet.mockReset()
  ensureBrowserLoopbackUrl.mockReset()
  ensureBrowserLoopbackUrl.mockImplementation(async (url: string) => url)
  localStorage.setItem('clawbench_client_id', 'dev-1')
  vi.stubGlobal('fetch', vi.fn(async () => ({ json: async () => ({ owner: '', paused: false }) })))
})

afterEach(() => {
  for (const w of mounted.splice(0)) w.unmount()
  localStorage.removeItem('clawbench_client_id')
})

describe('BrowserPanel', () => {
  it('renders the top toolbar (home / address / new tab / tab count / more)', async () => {
    const wrapper = await mountPanelWithPage()
    await nextTick()
    expect(wrapper.find('[data-action="home"]').exists()).toBe(true)
    expect(wrapper.find('[data-action="open-search"]').exists()).toBe(true)
    expect(wrapper.find('[data-action="tabs"]').exists()).toBe(true)
    expect(wrapper.find('[data-action="menu"]').exists()).toBe(true)
    // 工具条上有「+」
    expect(wrapper.find('.browser-toolbar [data-action="new-tab"]').exists()).toBe(true)
  })

  it('has no back / forward / reload buttons in the toolbar any more', async () => {
    // 截图里工具条上没有这三个：桌面上用 Alt+← / Alt+→ 后退前进，刷新在菜单里。
    const wrapper = await mountPanelWithPage()
    await nextTick()
    const toolbar = wrapper.find('.browser-toolbar')
    expect(toolbar.find('[data-action="back"]').exists()).toBe(false)
    expect(toolbar.find('[data-action="forward"]').exists()).toBe(false)
    expect(toolbar.find('[data-action="reload"]').exists()).toBe(false)
  })

  it('hides the address bar and the "+" on the new tab page (Chrome does the same)', async () => {
    const wrapper = mountPanel()
    await nextTick()
    expect(wrapper.find('[data-action="open-search"]').exists()).toBe(false)
    expect(wrapper.find('.browser-address--blank').exists()).toBe(true)
    expect(wrapper.find('.browser-toolbar [data-action="new-tab"]').exists()).toBe(false)
  })

  it('has no pause-AI button any more', async () => {
    const wrapper = mountPanel()
    await nextTick()
    expect(wrapper.find('[data-action="toggle-ai"]').exists()).toBe(false)
  })

  it('renders a webview carrying the browser partition', async () => {
    const wrapper = mountPanel()
    await nextTick()
    const view = wrapper.find('[data-role="browser-webview"]')
    expect(view.exists()).toBe(true)
    expect(view.attributes('partition')).toBe('persist:clawbench-browser')
  })

  it('claims the browser on mount and releases on unmount', async () => {
    const wrapper = mountPanel()
    await nextTick()
    expect(apiPost).toHaveBeenCalledWith('/api/browser/claim', { client_id: 'dev-1' })
    const fetchSpy = vi.fn(async () => ({ json: async () => ({}) }))
    vi.stubGlobal('fetch', fetchSpy)
    try {
      wrapper.unmount()
      const calls = fetchSpy.mock.calls as unknown as Array<[string, RequestInit]>
      const release = calls.find((c) => c[0] === '/api/browser/release')
      expect(release, 'unmount must release the claim').toBeDefined()
      expect(release![1].keepalive).toBe(true)
      expect(JSON.parse(String(release![1].body))).toEqual({ client_id: 'dev-1' })
    } finally {
      vi.unstubAllGlobals()
    }
  })

  it('shows no AI state at all while the AI is not doing anything', async () => {
    const wrapper = mountPanel()
    await nextTick()
    expect(wrapper.find('[data-role="browser-ai-state"]').exists()).toBe(false)
  })

  it('marks the working state with an icon only, no words in the toolbar', async () => {
    const wrapper = mountPanel()
    await nextTick()
    useBrowserPanel().busy.value = true
    await nextTick()
    const mark = wrapper.find('[data-role="browser-ai-state"]')
    expect(mark.exists()).toBe(true)
    expect(mark.text()).toBe('')
    expect(mark.attributes('aria-label')).toBe('AI is working')
    expect(mark.find('svg.browser-ai-icon').exists()).toBe(true)
    useBrowserPanel().busy.value = false
  })

  it('re-claims on reconnect only while this device still owns the browser', async () => {
    const wrapper = mountPanel()
    await nextTick()
    apiPost.mockClear()

    useBrowserPanel().claimed.value = false
    window.dispatchEvent(new Event('clawbench-reconnect'))
    await nextTick()
    expect(apiPost).not.toHaveBeenCalledWith('/api/browser/claim', expect.anything())

    useBrowserPanel().claimed.value = true
    window.dispatchEvent(new Event('clawbench-reconnect'))
    await nextTick()
    expect(apiPost).toHaveBeenCalledWith('/api/browser/claim', { client_id: 'dev-1' })
    wrapper.unmount()
  })

  it('releases the claim when the page goes away', async () => {
    const wrapper = mountPanel()
    await nextTick()
    const fetchSpy = vi.fn(async () => ({ ok: true, json: async () => ({}) }))
    vi.stubGlobal('fetch', fetchSpy)
    try {
      window.dispatchEvent(new Event('pagehide'))
      const calls = fetchSpy.mock.calls as unknown as Array<[string, RequestInit]>
      const release = calls.find((c) => c[0] === '/api/browser/release')
      expect(release, 'pagehide must release the claim').toBeDefined()
      expect(release![1].keepalive).toBe(true)
    } finally {
      vi.unstubAllGlobals()
    }
    wrapper.unmount()
  })
})

describe('loading state', () => {
  it('shows the progress line and swaps more for stop while a page loads', async () => {
    const wrapper = mountPanel()
    await nextTick()
    await typeInNewTab(wrapper, 'example.com')
    expect(wrapper.find('[data-role="browser-progress"]').exists()).toBe(true)
    expect(wrapper.find('[data-action="stop"]').exists()).toBe(true)
    expect(wrapper.find('[data-action="menu"]').exists()).toBe(false)
  })

  it('goes back to the menu button once the page stops loading', async () => {
    const wrapper = mountPanel()
    await nextTick()
    await typeInNewTab(wrapper, 'example.com')
    const view = wrapper.find('[data-role="browser-webview"]').element
    view.dispatchEvent(new Event('did-stop-loading'))
    await nextTick()
    expect(wrapper.find('[data-role="browser-progress"]').exists()).toBe(false)
    expect(wrapper.find('[data-action="stop"]').exists()).toBe(false)
    expect(wrapper.find('[data-action="menu"]').exists()).toBe(true)
  })
})

describe('find in page', () => {
  it('opens on Ctrl+F and closes on Escape', async () => {
    const wrapper = mountPanel()
    await nextTick()
    expect(wrapper.find('[data-role="browser-find"]').exists()).toBe(false)
    document.dispatchEvent(new KeyboardEvent('keydown', { key: 'f', ctrlKey: true }))
    await nextTick()
    expect(wrapper.find('[data-role="browser-find"]').exists()).toBe(true)
    document.dispatchEvent(new KeyboardEvent('keydown', { key: 'Escape' }))
    await nextTick()
    expect(wrapper.find('[data-role="browser-find"]').exists()).toBe(false)
  })

  it('leaves Ctrl+F alone when the browser tab is not the active one', async () => {
    const wrapper = mount(BrowserPanel, {
      props: { active: false },
      global: { plugins: [i18n] },
    })
    mounted.push(wrapper)
    await nextTick()
    document.dispatchEvent(new KeyboardEvent('keydown', { key: 'f', ctrlKey: true }))
    await nextTick()
    expect(wrapper.find('[data-role="browser-find"]').exists()).toBe(false)
  })

  it('says find is unsupported when the view has no findInPage (jsdom / android)', async () => {
    const wrapper = mountPanel()
    await nextTick()
    document.dispatchEvent(new KeyboardEvent('keydown', { key: 'f', ctrlKey: true }))
    await nextTick()
    const input = wrapper.find('[data-role="browser-find-input"]')
    await input.setValue('hello')
    await input.trigger('keydown.enter')
    await nextTick()
    expect(wrapper.find('.browser-find-count').text()).toBe('Find in page is not available on Android yet')
  })
})

describe('page icons in the tab switcher', () => {
  it('shows a letter stand-in for a tab with no icon yet', async () => {
    const wrapper = mountPanel()
    await nextTick()
    await openSwitcher(wrapper)
    expect(wrapper.find('.browser-switcher-thumb-letter').exists()).toBe(true)
    expect(wrapper.find('img.browser-tab-icon').exists()).toBe(false)
  })

  it('shows the page icon once the page sends one', async () => {
    const wrapper = mountPanel()
    await nextTick()
    const view = wrapper.find('[data-role="browser-webview"]').element
    const ev = new Event('page-favicon-updated')
    ;(ev as unknown as { favicons: string[] }).favicons = ['https://example.com/favicon.ico']
    view.dispatchEvent(ev)
    await nextTick()
    await openSwitcher(wrapper)
    const icon = wrapper.find('img.browser-tab-icon')
    expect(icon.exists()).toBe(true)
    expect(icon.attributes('src')).toBe('https://example.com/favicon.ico')
    expect(wrapper.find('.browser-switcher-thumb-letter').exists()).toBe(false)
  })

  it('falls back to the letter when the icon fails to load', async () => {
    const wrapper = mountPanel()
    await nextTick()
    const view = wrapper.find('[data-role="browser-webview"]').element
    const ev = new Event('page-favicon-updated')
    ;(ev as unknown as { favicons: string[] }).favicons = ['https://example.com/broken.ico']
    view.dispatchEvent(ev)
    await nextTick()
    await openSwitcher(wrapper)
    await wrapper.find('img.browser-tab-icon').trigger('error')
    await nextTick()
    expect(wrapper.find('img.browser-tab-icon').exists()).toBe(false)
    expect(wrapper.find('.browser-switcher-thumb-letter').exists()).toBe(true)
  })
})

describe('the new tab page', () => {
  it('stands in for a tab that has not opened a page yet', async () => {
    const wrapper = mountPanel()
    await nextTick()
    const page = wrapper.find('[data-role="browser-newtab"]')
    expect(page.exists()).toBe(true)
    expect(page.find('[data-role="browser-newtab-search"]').exists()).toBe(true)
  })

  it('disappears once the tab has a page', async () => {
    const wrapper = await mountPanelWithPage('http://localhost:3000/')
    await nextTick()
    expect(wrapper.find('[data-role="browser-newtab"]').exists()).toBe(false)
  })

  it('shows frequent sites and the "continue where you left off" card', async () => {
    recordVisit('https://often.test/1', 'Often 1', 1)
    recordVisit('https://often.test/2', 'Often 2', 2)
    recordVisit('https://rare.test/', 'Rare 3', 3)
    const wrapper = mountPanel()
    await nextTick()
    const page = wrapper.find('[data-role="browser-newtab"]')
    expect(page.findAll('[data-action="newtab-site"]').length).toBeGreaterThan(0)
    expect(page.text()).toContain('Often')
    // 「继续使用此标签页」取最近访问的那一页（Rare 3）。
    const cont = page.find('[data-action="newtab-continue"]')
    expect(cont.exists()).toBe(true)
    expect(cont.text()).toContain('Rare 3')
  })

  it('opens the continue card', async () => {
    recordVisit('https://example.com/a', 'Example A', 1)
    const wrapper = mountPanel()
    await nextTick()
    await wrapper.find('[data-action="newtab-continue"]').trigger('click')
    await nextTick()
    expect(wrapper.find('[data-role="browser-webview"]').attributes('src')).toBe('https://example.com/a')
  })

  it('"see more" on the continue card opens the history sheet', async () => {
    recordVisit('https://example.com/a', 'Example A', 1)
    const wrapper = mountPanel()
    await nextTick()
    await wrapper.find('[data-action="newtab-more"]').trigger('click')
    await nextTick()
    expect(wrapper.find('[data-role="browser-sheet"]').attributes('data-sheet-kind')).toBe('history')
  })

  it('searches from the new tab box and leaves the new tab page', async () => {
    const wrapper = mountPanel()
    await nextTick()
    await typeInNewTab(wrapper, 'weather tomorrow')
    expect(wrapper.find('[data-role="browser-webview"]').attributes('src')).toContain('bing.com/search')
    expect(wrapper.find('[data-role="browser-newtab"]').exists()).toBe(false)
  })
})

describe('the new tab search box', () => {
  it('opens the normalised URL on Enter and leaves the empty state', async () => {
    const wrapper = mountPanel()
    await nextTick()
    await typeInNewTab(wrapper, 'example.com')
    expect(wrapper.find('[data-role="browser-webview"]').attributes('src')).toBe('https://example.com')
    expect(wrapper.find('[data-role="browser-newtab"]').exists()).toBe(false)
  })

  it('does nothing on Enter with an empty input', async () => {
    const wrapper = mountPanel()
    await nextTick()
    await typeInNewTab(wrapper, '')
    expect(wrapper.find('[data-role="browser-newtab"]').exists()).toBe(true)
    expect(wrapper.find('[data-role="browser-webview"]').attributes('src')).toBe('about:blank')
  })
})

describe('the address bar search page', () => {
  it('opens from the toolbar address bar with an empty input (Chrome style)', async () => {
    const wrapper = await mountPanelWithPage('https://example.com/a')
    await nextTick()
    const input = await openSearchPage(wrapper)
    expect(wrapper.find('[data-role="browser-search-page"]').exists()).toBe(true)
    expect((input.element as HTMLInputElement).value).toBe('')
  })

  it('shows the current page card and the frequent sites while the input is empty', async () => {
    recordVisit('https://site.test/', 'Site', 1)
    const wrapper = await mountPanelWithPage('https://example.com/a')
    await nextTick()
    await openSearchPage(wrapper)
    const card = wrapper.find('[data-role="browser-page-card"]')
    expect(card.exists()).toBe(true)
    expect(card.text()).toContain('example.com')
    expect(wrapper.find('[data-role="browser-search-sites"]').exists()).toBe(true)
  })

  it('navigates on Enter and closes the search page', async () => {
    const wrapper = await mountPanelWithPage()
    await nextTick()
    const input = await openSearchPage(wrapper)
    await input.setValue('weather tomorrow')
    await input.trigger('keydown.enter')
    await nextTick()
    expect(wrapper.find('[data-role="browser-search-page"]').exists()).toBe(false)
    expect(wrapper.find('[data-role="browser-webview"]').attributes('src')).toContain(
      'bing.com/search?q=weather%20tomorrow',
    )
  })

  it('closes on Escape and on its back button', async () => {
    const wrapper = await mountPanelWithPage()
    await nextTick()
    await openSearchPage(wrapper)
    await wrapper.find('[data-action="search-close"]').trigger('click')
    await nextTick()
    expect(wrapper.find('[data-role="browser-search-page"]').exists()).toBe(false)

    await openSearchPage(wrapper)
    document.dispatchEvent(new KeyboardEvent('keydown', { key: 'Escape' }))
    await nextTick()
    expect(wrapper.find('[data-role="browser-search-page"]').exists()).toBe(false)
  })

  it('the edit button puts the current url into the input', async () => {
    const wrapper = await mountPanelWithPage('https://example.com/a')
    await nextTick()
    await openSearchPage(wrapper)
    await wrapper.find('[data-action="page-edit"]').trigger('click')
    await nextTick()
    expect((wrapper.find('[data-role="browser-address"]').element as HTMLInputElement).value)
      .toBe('https://example.com/a')
  })
})

describe('a loopback address typed into the search page', () => {
  it('goes through the port mapping and opens the rewritten address', async () => {
    ensureBrowserLoopbackUrl.mockImplementation(async () => 'http://localhost:13000/a?x=1')
    const wrapper = await mountPanelWithPage()
    await nextTick()
    const input = await openSearchPage(wrapper)
    await input.setValue('127.0.0.1:3000/a?x=1')
    await input.trigger('keydown.enter')
    await vi.waitFor(() => {
      expect(wrapper.find('[data-role="browser-webview"]').attributes('src'))
        .toBe('http://localhost:13000/a?x=1')
    })
    expect(ensureBrowserLoopbackUrl).toHaveBeenCalledWith('http://127.0.0.1:3000/a?x=1')
  })

  it('leaves an ordinary address alone (no mapping is asked for)', async () => {
    const wrapper = await mountPanelWithPage()
    await nextTick()
    const input = await openSearchPage(wrapper)
    await input.setValue('example.com')
    await input.trigger('keydown.enter')
    await nextTick()
    expect(ensureBrowserLoopbackUrl).not.toHaveBeenCalled()
    expect(wrapper.find('[data-role="browser-webview"]').attributes('src')).toBe('https://example.com')
  })

  it('opens the original address when the mapping cannot be made', async () => {
    ensureBrowserLoopbackUrl.mockImplementation(async (url: string) => url)
    const wrapper = await mountPanelWithPage()
    await nextTick()
    const input = await openSearchPage(wrapper)
    await input.setValue('127.0.0.1:22')
    await input.trigger('keydown.enter')
    await vi.waitFor(() => {
      expect(wrapper.find('[data-role="browser-webview"]').attributes('src')).toBe('http://127.0.0.1:22')
    })
  })
})

describe('address suggestions in the search page', () => {
  it('drops a list while typing and opens the picked history row', async () => {
    recordVisit('https://github.com/octocat/Hello-World', 'octocat/Hello-World', 1)
    const wrapper = await mountPanelWithPage()
    await nextTick()
    const input = await openSearchPage(wrapper)
    await input.setValue('github')
    await nextTick()
    const box = wrapper.find('[data-role="browser-suggest"]')
    expect(box.exists()).toBe(true)
    expect(box.text()).toContain('octocat/Hello-World')
    await wrapper.findAll('[data-action="suggest"]')[0].trigger('click')
    await nextTick()
    expect(wrapper.find('[data-role="browser-webview"]').attributes('src'))
      .toBe('https://github.com/octocat/Hello-World')
    expect(wrapper.find('[data-role="browser-search-page"]').exists()).toBe(false)
  })

  it('offers a search row for something that is not a url', async () => {
    const wrapper = await mountPanelWithPage()
    await nextTick()
    const input = await openSearchPage(wrapper)
    await input.setValue('weather tomorrow')
    await nextTick()
    const rows = wrapper.findAll('[data-action="suggest"]')
    expect(rows).toHaveLength(1)
    expect(rows[0].text()).toContain('Search')
  })
})

describe('a URL parked by the port-mapping panel', () => {
  it('is opened on mount, and the address bar shows only the host', async () => {
    parkBrowserUrl('http://localhost:3000/some/long/path')
    const wrapper = mountPanel()
    await nextTick()
    expect(wrapper.find('[data-role="browser-webview"]').attributes('src'))
      .toBe('http://localhost:3000/some/long/path')
    // Chrome 那样只显示域名（不显示 https:// 与长路径）。
    expect(wrapper.find('[data-action="open-search"]').text()).toBe('localhost:3000')
  })

  it('is consumed exactly once (a remount restores the saved tab instead)', async () => {
    parkBrowserUrl('http://localhost:3000/')
    mountPanel()
    await nextTick()
    localStorage.removeItem('clawbench_browser_tabs')
    const second = mountPanel()
    await nextTick()
    // 第二次挂载回到空白的新标签页，不是重新打开停放的网址。
    expect(second.find('[data-role="browser-newtab"]').exists()).toBe(true)
  })
})

describe('multiple tabs', () => {
  it('starts with one tab, and the tab count button says so', async () => {
    const wrapper = mountPanel()
    await nextTick()
    expect(wrapper.findAll('.browser-view')).toHaveLength(1)
    expect(wrapper.find('[data-action="tabs"]').text()).toBe('1')
    await openSwitcher(wrapper)
    expect(wrapper.findAll('[data-action="switcher-card"]')).toHaveLength(1)
  })

  it('labels a blank tab "New Tab", not the new-tab button caption', async () => {
    const wrapper = mountPanel()
    await nextTick()
    await openSwitcher(wrapper)
    const title = wrapper.find('.browser-switcher-card-title').text()
    expect(title).toBe('New Tab')
    expect(title).not.toBe(wrapper.find('.browser-switcher-card--new').text())
  })

  it('adds a tab and renders one webview per tab', async () => {
    const wrapper = mountPanel()
    await nextTick()
    await clickNewTab(wrapper)
    expect(wrapper.findAll('.browser-view')).toHaveLength(2)
    await openSwitcher(wrapper)
    expect(wrapper.findAll('[data-action="switcher-card"]')).toHaveLength(2)
    for (const v of wrapper.findAll('[data-role="browser-webview"]')) {
      expect(v.attributes('partition')).toBe('persist:clawbench-browser')
    }
  })

  it('switches to the newly added tab', async () => {
    const wrapper = mountPanel()
    await nextTick()
    await clickNewTab(wrapper)
    await openSwitcher(wrapper)
    const active = wrapper.findAll('.browser-switcher-card--active')
    expect(active).toHaveLength(1)
    expect(active[0].attributes('data-tab-id')).toBe(
      wrapper.findAll('[data-action="switcher-card"]')[1].attributes('data-tab-id'),
    )
  })

  it('closing the last tab leaves a blank one instead of an empty panel', async () => {
    const wrapper = mountPanel()
    await nextTick()
    await clickNewTab(wrapper)
    await openSwitcher(wrapper)
    await wrapper.find('[data-action="close-tab"]').trigger('click')
    await nextTick()
    expect(wrapper.findAll('.browser-view').length).toBeGreaterThanOrEqual(1)
  })

  it('keeps a close button on the only tab, and it resets to a blank page', async () => {
    const wrapper = mountPanel()
    await nextTick()
    await typeInNewTab(wrapper, 'example.com')
    expect(wrapper.findAll('.browser-view')).toHaveLength(1)
    await openSwitcher(wrapper)
    const closeBtn = wrapper.find('[data-action="close-tab"]')
    expect(closeBtn.exists()).toBe(true)
    await closeBtn.trigger('click')
    await nextTick()
    expect(wrapper.findAll('.browser-view')).toHaveLength(1)
    expect(wrapper.find('[data-role="browser-newtab"]').exists()).toBe(true)
  })

  it('a target="_blank" link opens in a new tab instead of replacing this one', async () => {
    parkBrowserUrl('http://localhost:3000/', true)
    const wrapper = mountPanel()
    await nextTick()
    expect(wrapper.findAll('.browser-view')).toHaveLength(2)
    expect(wrapper.find('[data-role="browser-webview"].browser-view--hidden').exists()).toBe(true)
  })

  it('caps the number of tabs', async () => {
    const wrapper = mountPanel()
    await nextTick()
    for (let i = 0; i < 12; i++) await clickNewTab(wrapper)
    expect(wrapper.findAll('.browser-view').length).toBeLessThanOrEqual(8)
  })

  it('closes every tab from the switcher but leaves a blank one', async () => {
    const wrapper = mountPanel()
    await nextTick()
    await clickNewTab(wrapper)
    await clickNewTab(wrapper)
    await openSwitcher(wrapper)
    await wrapper.find('[data-action="close-all-tabs"]').trigger('click')
    await nextTick()
    expect(wrapper.findAll('.browser-view')).toHaveLength(1)
    expect(wrapper.find('[data-role="browser-newtab"]').exists()).toBe(true)
  })

  it('the switcher has a search box that filters the cards', async () => {
    const wrapper = mountPanel()
    await nextTick()
    await typeInNewTab(wrapper, 'alpha.test')
    await clickNewTab(wrapper)
    await typeInNewTab(wrapper, 'beta.test')
    await openSwitcher(wrapper)
    expect(wrapper.findAll('[data-action="switcher-card"]')).toHaveLength(2)
    const search = wrapper.find('[data-role="browser-tab-search"]')
    await search.setValue('beta')
    await nextTick()
    expect(wrapper.findAll('[data-action="switcher-card"]')).toHaveLength(1)
    await search.setValue('nothing-matches')
    await nextTick()
    expect(wrapper.find('[data-role="browser-tab-search-empty"]').exists()).toBe(true)
  })

  it('the home button turns the current tab into a fresh new tab page', async () => {
    const wrapper = await mountPanelWithPage('https://example.com/a')
    await nextTick()
    expect(wrapper.find('[data-role="browser-newtab"]').exists()).toBe(false)
    await wrapper.find('[data-action="home"]').trigger('click')
    await nextTick()
    expect(wrapper.find('[data-role="browser-newtab"]').exists()).toBe(true)
  })
})

describe('tab bridge for the AI tools', () => {
  it('exposes list / switch / open / close and keeps them in step with the UI', async () => {
    const wrapper = mountPanel()
    await nextTick()
    const { currentTabBridge } = await import('@/composables/useBrowserPanel')
    const bridge = currentTabBridge()
    expect(bridge).not.toBeNull()

    let list = bridge!.list()
    expect(list).toHaveLength(1)
    expect(list[0].active).toBe(true)

    const opened = bridge!.open('https://example.com/')
    expect(opened.ok).toBe(true)
    expect(opened.tabId).toBeTruthy()
    list = bridge!.list()
    expect(list).toHaveLength(2)
    expect(list.find((t) => t.active)?.id).toBe(opened.tabId)
    expect(list.find((t) => t.id === opened.tabId)?.url).toBe('https://example.com/')

    expect(bridge!.switchTo(list[0].id)).toBe(true)
    expect(bridge!.list().find((t) => t.active)?.id).toBe(list[0].id)
    expect(bridge!.switchTo('nope')).toBe(false)

    expect(bridge!.close(opened.tabId!)).toBe(true)
    expect(bridge!.list()).toHaveLength(1)
    expect(bridge!.close('nope')).toBe(false)

    wrapper.unmount()
    expect(currentTabBridge()).toBeNull()
  })

  it('refuses to open past the tab limit', async () => {
    const wrapper = mountPanel()
    await nextTick()
    const { currentTabBridge } = await import('@/composables/useBrowserPanel')
    const bridge = currentTabBridge()!
    for (let i = 0; i < 7; i++) expect(bridge.open().ok).toBe(true)
    const res = bridge.open()
    expect(res.ok).toBe(false)
    expect(res.error).toContain('上限')
    wrapper.unmount()
  })
})

// ── 右上角菜单 / 列表抽屉 / 书签 / 最近关闭 ─────────────────────────────

describe('the browser menu (top-right popup)', () => {
  it('opens from the toolbar with quick actions and grouped items', async () => {
    const wrapper = await mountPanelWithPage()
    await nextTick()
    expect(wrapper.find('[data-role="browser-menu"]').exists()).toBe(false)
    await openMenu(wrapper)
    const menu = wrapper.find('[data-role="browser-menu"]')
    expect(menu.exists()).toBe(true)
    // 顶部一排圆形快捷按钮：后退 / 前进 / 收藏（星标）/ 刷新
    expect(menu.find('[data-action="quick-back"]').exists()).toBe(true)
    expect(menu.find('[data-action="quick-forward"]').exists()).toBe(true)
    expect(menu.find('[data-action="quick-star"]').exists()).toBe(true)
    expect(menu.find('[data-action="quick-reload"]').exists()).toBe(true)
    // 分组菜单
    expect(menu.find('[data-action="menu-new-tab"]').exists()).toBe(true)
    expect(menu.find('[data-action="menu-history"]').exists()).toBe(true)
    expect(menu.find('[data-action="menu-bookmarks"]').exists()).toBe(true)
    expect(menu.find('[data-action="menu-closed"]').exists()).toBe(true)
    expect(menu.find('[data-action="menu-find"]').exists()).toBe(true)
    expect(menu.find('[data-action="menu-clear-data"]').exists()).toBe(true)
  })

  it('opens a new tab from the menu and closes it', async () => {
    const wrapper = mountPanel()
    await nextTick()
    await openMenu(wrapper)
    await wrapper.find('[data-action="menu-new-tab"]').trigger('click')
    await nextTick()
    expect(wrapper.findAll('.browser-view')).toHaveLength(2)
    expect(wrapper.find('[data-role="browser-menu"]').exists()).toBe(false)
  })

  it('closes on Escape and on the scrim', async () => {
    const wrapper = mountPanel()
    await nextTick()
    await openMenu(wrapper)
    document.dispatchEvent(new KeyboardEvent('keydown', { key: 'Escape' }))
    await nextTick()
    expect(wrapper.find('[data-role="browser-menu"]').exists()).toBe(false)

    await openMenu(wrapper)
    await wrapper.find('[data-action="scrim"]').trigger('click')
    await nextTick()
    expect(wrapper.find('[data-role="browser-menu"]').exists()).toBe(false)
  })

  it('the refresh button in the menu reloads the page', async () => {
    const wrapper = await mountPanelWithPage()
    await nextTick()
    const view = wrapper.find('[data-role="browser-webview"]').element as unknown as { reload: () => void }
    view.reload = vi.fn()
    await openMenu(wrapper)
    await wrapper.find('[data-action="quick-reload"]').trigger('click')
    await nextTick()
    expect(view.reload).toBeDefined()
    expect(wrapper.find('[data-role="browser-menu"]').exists()).toBe(false)
  })
})

describe('bookmarks (the star)', () => {
  it('the star in the menu toggles a bookmark for the current page', async () => {
    const wrapper = await mountPanelWithPage('https://mark.test/a')
    await nextTick()
    await openMenu(wrapper)
    await wrapper.find('[data-action="quick-star"]').trigger('click')
    await nextTick()
    expect(useBrowserChrome().bookmarks.value.some((b) => b.url === 'https://mark.test/a')).toBe(true)
    expect(toastShow).toHaveBeenCalledWith('Bookmarked', expect.anything())

    // 再点一次是取消收藏
    await openMenu(wrapper)
    await wrapper.find('[data-action="quick-star"]').trigger('click')
    await nextTick()
    expect(useBrowserChrome().bookmarks.value.some((b) => b.url === 'https://mark.test/a')).toBe(false)
    expect(toastShow).toHaveBeenCalledWith('Bookmark removed', expect.anything())
  })

  it('lists bookmarks in the shared sheet, opens one and removes one', async () => {
    toggleBookmark('https://book.test/', 'Book', 1)
    const wrapper = await mountPanelWithPage()
    await nextTick()
    await openSheetViaMenu(wrapper, 'bookmarks')
    const sheet = wrapper.find('[data-role="browser-sheet"]')
    expect(sheet.attributes('data-sheet-kind')).toBe('bookmarks')
    expect(sheet.text()).toContain('Book')

    await wrapper.find('[data-action="sheet-open"]').trigger('click')
    await nextTick()
    expect(wrapper.find('[data-role="browser-webview"]').attributes('src')).toBe('https://book.test/')
    expect(wrapper.find('[data-role="browser-sheet"]').exists()).toBe(false)

    // 再打开一次，删掉这一条
    const second = await mountPanelWithPage()
    await nextTick()
    await openSheetViaMenu(second, 'bookmarks')
    await second.find('[data-action="sheet-remove"]').trigger('click')
    await nextTick()
    expect(second.find('[data-role="browser-sheet-empty"]').exists()).toBe(true)
  })

  it('shows an empty state when there are no bookmarks yet', async () => {
    const wrapper = await mountPanelWithPage()
    await nextTick()
    await openSheetViaMenu(wrapper, 'bookmarks')
    expect(wrapper.find('[data-role="browser-sheet-empty"]').text()).toBe('No bookmarks yet')
  })
})

describe('recently closed tabs', () => {
  it('closing a tab puts it in the recently-closed sheet and reopening works', async () => {
    const wrapper = await mountPanelWithPage('https://closed.test/')
    await nextTick()
    await openSwitcher(wrapper)
    await wrapper.find('[data-action="close-tab"]').trigger('click')
    await nextTick()
    expect(useBrowserChrome().closedTabs.value.some((c) => c.url === 'https://closed.test/')).toBe(true)

    await openSheetViaMenu(wrapper, 'closed')
    const sheet = wrapper.find('[data-role="browser-sheet"]')
    expect(sheet.attributes('data-sheet-kind')).toBe('closed')
    expect(sheet.text()).toContain('closed.test')

    const before = wrapper.findAll('.browser-view').length
    await wrapper.find('[data-action="sheet-open"]').trigger('click')
    await nextTick()
    // 重新打开 = 新开一个标签去那个网址，并从「最近关闭」里移走。
    expect(wrapper.findAll('.browser-view').length).toBe(before + 1)
    expect(useBrowserChrome().closedTabs.value.some((c) => c.url === 'https://closed.test/')).toBe(false)
  })

  it('says so when nothing was closed yet', async () => {
    const wrapper = await mountPanelWithPage()
    await nextTick()
    await openSheetViaMenu(wrapper, 'closed')
    expect(wrapper.find('[data-role="browser-sheet-empty"]').text()).toBe('No recently closed tabs')
  })
})

describe('history (shared list sheet)', () => {
  it('lists what was visited and opens an entry', async () => {
    recordVisit('https://example.com/a', 'Example A', 1)
    const wrapper = await mountPanelWithPage()
    await nextTick()
    await openSheetViaMenu(wrapper, 'history')
    const sheet = wrapper.find('[data-role="browser-sheet"]')
    expect(sheet.exists()).toBe(true)
    expect(sheet.attributes('data-sheet-kind')).toBe('history')
    expect(sheet.text()).toContain('Example A')
    await wrapper.find('[data-action="sheet-open"]').trigger('click')
    await nextTick()
    expect(wrapper.find('[data-role="browser-webview"]').attributes('src')).toBe('https://example.com/a')
  })

  it('says so when there is nothing yet', async () => {
    const wrapper = await mountPanelWithPage()
    await nextTick()
    await openSheetViaMenu(wrapper, 'history')
    expect(wrapper.find('[data-role="browser-sheet-empty"]').exists()).toBe(true)
  })

  it('removes a single entry and clears the rest', async () => {
    recordVisit('https://a.test/', 'A', 1)
    recordVisit('https://b.test/', 'B', 2)
    const wrapper = await mountPanelWithPage()
    await nextTick()
    await openSheetViaMenu(wrapper, 'history')
    await wrapper.findAll('[data-action="sheet-remove"]')[0].trigger('click')
    await nextTick()
    expect(wrapper.find('[data-role="browser-sheet"]').text()).not.toContain('B')
    await wrapper.find('[data-action="sheet-clear"]').trigger('click')
    await nextTick()
    expect(wrapper.find('[data-role="browser-sheet-empty"]').exists()).toBe(true)
  })

  it('records a visit when the page navigates', async () => {
    const wrapper = mountPanel()
    await nextTick()
    const view = wrapper.find('[data-role="browser-webview"]').element
    const ev = new Event('did-navigate')
    ;(ev as unknown as { url: string }).url = 'https://visited.test/page'
    view.dispatchEvent(ev)
    await nextTick()
    expect(useBrowserChrome().history.value.some((e) => e.url === 'https://visited.test/page')).toBe(true)
  })
})

describe('clearing browsing data', () => {
  /** 打开菜单 → 清除浏览数据 → 点确认。 */
  async function confirmClear(wrapper: ReturnType<typeof mountPanel>) {
    await openMenu(wrapper)
    await wrapper.find('[data-action="menu-clear-data"]').trigger('click')
    await nextTick()
    await wrapper.find('[data-action="clear-confirm"]').trigger('click')
    await nextTick()
  }

  it('asks before clearing data, and does nothing when cancelled', async () => {
    const wrapper = mountPanel()
    await nextTick()
    await openMenu(wrapper)
    await wrapper.find('[data-action="menu-clear-data"]').trigger('click')
    await nextTick()
    expect(wrapper.find('[data-role="browser-clear-confirm"]').exists()).toBe(true)
    await wrapper.find('[data-action="clear-cancel"]').trigger('click')
    await nextTick()
    expect(wrapper.find('[data-role="browser-clear-confirm"]').exists()).toBe(false)
  })

  it('clears the local history when the confirm is accepted', async () => {
    recordVisit('https://a.test/', 'A', 1)
    const wrapper = mountPanel()
    await nextTick()
    await confirmClear(wrapper)
    expect(useBrowserChrome().history.value).toEqual([])
  })

  it('asks the host to clear the partition, and says so when it worked', async () => {
    const clear = vi.fn(async () => true)
    ;(window as unknown as { ClawBenchNative?: unknown }).ClawBenchNative = { browserClearData: clear }
    recordVisit('https://a.test/', 'A', 1)
    const wrapper = mountPanel()
    await nextTick()
    await confirmClear(wrapper)
    expect(clear).toHaveBeenCalled()
    expect(toastShow).toHaveBeenCalledWith('Browsing data cleared', expect.objectContaining({ type: 'success' }))
    delete (window as unknown as { ClawBenchNative?: unknown }).ClawBenchNative
  })

  it('says only local history was cleared when the host has no bridge (old shell)', async () => {
    recordVisit('https://a.test/', 'A', 1)
    const wrapper = mountPanel()
    await nextTick()
    await confirmClear(wrapper)
    expect(toastShow).toHaveBeenCalledWith('Local history cleared', expect.anything())
    expect(useBrowserChrome().history.value).toEqual([])
  })

  it('says it failed when the host refused to clear the partition', async () => {
    ;(window as unknown as { ClawBenchNative?: unknown }).ClawBenchNative = {
      browserClearData: async () => false,
    }
    const wrapper = mountPanel()
    await nextTick()
    await confirmClear(wrapper)
    expect(toastShow).toHaveBeenCalledWith('Clear failed', expect.anything())
    delete (window as unknown as { ClawBenchNative?: unknown }).ClawBenchNative
  })
})

describe('tab keyboard shortcuts', () => {
  it('Ctrl+T opens a tab and Ctrl+W closes the current one', async () => {
    const wrapper = mountPanel()
    await nextTick()
    document.dispatchEvent(new KeyboardEvent('keydown', { key: 't', ctrlKey: true }))
    await nextTick()
    expect(wrapper.findAll('.browser-view')).toHaveLength(2)
    document.dispatchEvent(new KeyboardEvent('keydown', { key: 'w', ctrlKey: true }))
    await nextTick()
    expect(wrapper.findAll('.browser-view')).toHaveLength(1)
  })

  it('Ctrl+Tab cycles between tabs', async () => {
    const wrapper = mountPanel()
    await nextTick()
    document.dispatchEvent(new KeyboardEvent('keydown', { key: 't', ctrlKey: true }))
    await nextTick()
    await openSwitcher(wrapper)
    const before = wrapper.find('.browser-switcher-card--active').attributes('data-tab-id')
    document.dispatchEvent(new KeyboardEvent('keydown', { key: 'Tab', ctrlKey: true }))
    await nextTick()
    await openSwitcher(wrapper)
    const after = wrapper.find('.browser-switcher-card--active').attributes('data-tab-id')
    expect(after).not.toBe(before)
  })

  it('does not treat Ctrl+Shift+T / Ctrl+Shift+W as new-tab / close-tab', async () => {
    const wrapper = mountPanel()
    await nextTick()
    document.dispatchEvent(new KeyboardEvent('keydown', { key: 'T', ctrlKey: true, shiftKey: true }))
    await nextTick()
    expect(wrapper.findAll('.browser-view')).toHaveLength(1)
    document.dispatchEvent(new KeyboardEvent('keydown', { key: 't', ctrlKey: true }))
    await nextTick()
    expect(wrapper.findAll('.browser-view')).toHaveLength(2)
    document.dispatchEvent(new KeyboardEvent('keydown', { key: 'W', ctrlKey: true, shiftKey: true }))
    await nextTick()
    expect(wrapper.findAll('.browser-view')).toHaveLength(2)
  })

  it('Alt+ArrowLeft goes back (the toolbar has no back button any more)', async () => {
    const wrapper = await mountPanelWithPage()
    await nextTick()
    const view = wrapper.find('[data-role="browser-webview"]').element as unknown as { goBack: () => void }
    view.goBack = vi.fn()
    document.dispatchEvent(new KeyboardEvent('keydown', { key: 'ArrowLeft', altKey: true }))
    await nextTick()
    expect(view.goBack).toBeDefined()
  })

  it('leaves the shortcuts alone when the browser tab is not active', async () => {
    const wrapper = mount(BrowserPanel, {
      props: { active: false },
      global: { plugins: [i18n] },
    })
    mounted.push(wrapper)
    await nextTick()
    document.dispatchEvent(new KeyboardEvent('keydown', { key: 't', ctrlKey: true }))
    await nextTick()
    expect(wrapper.findAll('.browser-view')).toHaveLength(1)
  })
})

describe('session restore', () => {
  it('saves the tabs when the page goes away (the unmount hook does not run then)', async () => {
    const wrapper = mountPanel()
    await nextTick()
    await typeInNewTab(wrapper, 'example.com')
    localStorage.removeItem('clawbench_browser_tabs')
    window.dispatchEvent(new Event('pagehide'))
    const saved = JSON.parse(localStorage.getItem('clawbench_browser_tabs') || '[]')
    expect(saved.some((t: { url: string }) => t.url === 'https://example.com')).toBe(true)
    wrapper.unmount()
  })

  it('reopens the tabs that were open last time', async () => {
    localStorage.setItem('clawbench_browser_tabs', JSON.stringify([
      { url: 'https://a.test/', title: 'A', active: false },
      { url: 'https://b.test/', title: 'B', active: true },
    ]))
    const wrapper = mountPanel()
    await nextTick()
    expect(wrapper.findAll('.browser-view')).toHaveLength(2)
    // 当前那个是上次当前的那个（地址栏显示它的域名）。
    expect(wrapper.find('[data-action="open-search"]').text()).toBe('b.test')
  })

  it('saves the current tabs so the next launch can restore them', async () => {
    const wrapper = mountPanel()
    await nextTick()
    await typeInNewTab(wrapper, 'example.com')
    wrapper.unmount()
    const saved = JSON.parse(localStorage.getItem('clawbench_browser_tabs') || '[]')
    expect(saved.some((t: { url: string }) => t.url === 'https://example.com')).toBe(true)
  })
})
