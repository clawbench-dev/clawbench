import { describe, it, expect, vi, beforeEach, afterEach } from 'vitest'
import { flushPromises, mount } from '@vue/test-utils'
import { createI18n } from 'vue-i18n'
import { nextTick, ref } from 'vue'

/**
 * The browser panel's rendering contract: tab strip on top, one toolbar row,
 * one <webview> per tab carrying the right partition, and the empty state that
 * stands in for a page that has not been opened yet.
 *
 * The `<webview>` element is not real in jsdom (it is an Electron page element),
 * so the assertions are on the attributes the tag carries — those are what the
 * desktop shell's partition rules are keyed to.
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

// 新功能（星标 / 清数据 / 标签上限）会弹一句提示：只验「说了什么」，不验 toast 本身，
// 也免得真实 toast 在测试里挂一堆计时器。
const toastShow = vi.fn()
vi.mock('@/composables/useToast', () => ({
  useToast: () => ({ show: toastShow }),
}))

// 列表弹窗的壳是公共的 ModalDialog（Teleport 到 body）：换成原地渲染的替身，
// 断言才能在 wrapper 里找到里面的行。
vi.mock('@/components/common/ModalDialog.vue', () => ({
  default: {
    name: 'ModalDialog',
    props: ['open', 'title', 'size', 'zIndex'],
    template: '<div v-if="open" class="modal-stub"><slot name="header" /><slot /></div>',
  },
}))

// 本机地址横幅：端口映射那串依赖用替身，只验「弹横幅 → 建立映射 → 改写地址」。
const pfPorts = ref<Array<{ port: number; localPort: number; host: string; direction: string; enabled: boolean; protocol: string }>>([])
const pfLoadPorts = vi.fn().mockResolvedValue(undefined)
const pfEnsurePortRegistered = vi.fn()
const pfEnsureLocalListener = vi.fn().mockResolvedValue(true)
vi.mock('@/composables/usePortForward', () => ({
  usePortForward: () => ({
    isAppMode: { value: true },
    ports: pfPorts,
    loadPorts: pfLoadPorts,
    ensurePortRegistered: pfEnsurePortRegistered,
    ensureLocalListener: pfEnsureLocalListener,
  }),
}))

// 清浏览数据的确认走全站的 useDialog().confirm()：只验怎么问的、按答案怎么走。
const dialogConfirm = vi.fn()
vi.mock('@/composables/useDialog', () => ({
  useDialog: () => ({ confirm: (...a: unknown[]) => dialogConfirm(...a) }),
}))

import BrowserPanel from '@/components/browser/BrowserPanel.vue'
import { _resetLoopbackDeclinedForTest } from '@/composables/useBrowserLoopback'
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
        searchHint: 'Search or type URL',
        copyLink: 'Copy link',
        linkCopied: 'Link copied',
        edit: 'Edit',
        clearInput: 'Clear input',
        newTabContinue: 'Continue where you left off',
        seeMore: 'See more',
        tabs: 'Tabs',
        reload: 'Reload',
        closeAllTabs: 'Close all',
        newTabAction: 'Open new tab',
        menu: 'Menu',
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
        done: 'Done',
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
        suggestKindHistory: 'History',
        suggestKindSearch: 'Search',
        suggestSearch: 'Search: {text}',
        retry: 'Retry',
        tabLimit: 'Tab limit reached ({max}), close one first',
        loopbackOfferTitle: '{address} is on this device by default',
        loopbackOfferDesc: 'Create a port mapping?',
        loopbackOfferCreate: 'Create mapping',
        loopbackOfferDismiss: 'No, open as-is',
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

/** 清掉本机数据（历史 / 存下来的标签 / 书签 / 最近关闭）：面板会读写 localStorage。 */
function resetBrowserStorage() {
  localStorage.removeItem('clawbench_browser_history')
  localStorage.removeItem('clawbench_browser_tabs')
  localStorage.removeItem('clawbench_browser_bookmarks')
  localStorage.removeItem('clawbench_browser_closed')
}

/** Every panel mounted in a test, so it can be unmounted afterwards.
 *
 *  Without this the previous test's panel stays mounted and keeps watching the
 *  parked URL — it takes the URL before the panel this test is about even
 *  exists. (In the app there is only ever one BrowserPanel.) */
const mounted: Array<{ unmount: () => void }> = []

function mountPanel() {
  const wrapper = mount(BrowserPanel, {
    props: { active: true },
    global: { plugins: [i18n] },
  })
  mounted.push(wrapper)
  return wrapper
}

beforeEach(() => {
  _resetBrowserPanelForTesting()
  _resetBrowserOpenForTest()
  _resetLoopbackDeclinedForTest()
  resetBrowserStorage()
  _resetBrowserChromeForTest()
  toastShow.mockReset()
  dialogConfirm.mockReset()
  dialogConfirm.mockResolvedValue(true)
  pfPorts.value = []
  pfLoadPorts.mockReset().mockResolvedValue(undefined)
  pfEnsurePortRegistered.mockReset().mockResolvedValue(3000)
  pfEnsureLocalListener.mockReset().mockResolvedValue(true)
  delete (window as any).ClawBenchNative
  handlers.length = 0
  apiPost.mockReset()
  apiPost.mockResolvedValue({ ok: true })
  apiGet.mockReset()
  localStorage.setItem('clawbench_client_id', 'dev-1')
  // The panel reads /api/browser/state through fetch (not apiGet); stub it.
  vi.stubGlobal('fetch', vi.fn(async () => ({ json: async () => ({ clients: [] }) })))
})

afterEach(() => {
  // 上一个用例挂载的面板如果不卸载，它会继续 watch 停放的网址，把这一条用例
  // 要用的网址先取走（真实应用里只有一个面板，不会这样）。
  for (const w of mounted.splice(0)) w.unmount()
  // 卸载时面板会把标签清单存下来（会话恢复）——不清掉下一条用例会恢复上一轮的标签。
  resetBrowserStorage()
  localStorage.removeItem('clawbench_client_id')
})

describe('BrowserPanel', () => {
  it('keeps native find results on the active tab and forwards the previous button to ArkWeb', async () => {
    const browserFind = vi.fn()
    const host = window as unknown as { ClawBenchHarmony?: unknown }
    host.ClawBenchHarmony = {
      browserShow: vi.fn(), browserFind, getHostPlatform: () => 'harmonyos',
    }
    const report = (tabId: string) => window.dispatchEvent(new CustomEvent('browser_state', {
      detail: { tabId, loading: false, findCount: '2/3' },
    }))
    try {
      const wrapper = mountPanel()
      await nextTick()
      document.dispatchEvent(new KeyboardEvent('keydown', { key: 'f', ctrlKey: true }))
      await nextTick()
      const input = wrapper.get('[data-role="browser-find-input"]')
      await input.setValue('Guest')
      // The first press for a query starts the search (repeat=false); pressing
      // again with the same query advances the match (repeat=true), in either
      // direction.
      await wrapper.get('[data-action="find-next"]').trigger('click')
      expect(browserFind).toHaveBeenCalledWith('tab-1', 'Guest', false, false)
      await wrapper.get('[data-action="find-next"]').trigger('click')
      expect(browserFind).toHaveBeenCalledWith('tab-1', 'Guest', false, true)
      await wrapper.get('[data-action="find-prev"]').trigger('click')
      expect(browserFind).toHaveBeenCalledWith('tab-1', 'Guest', true, true)
      // A fresh query starts a new search (repeat=false) before either step.
      browserFind.mockClear()
      await input.setValue('Other')
      await wrapper.get('[data-action="find-next"]').trigger('click')
      expect(browserFind).toHaveBeenCalledWith('tab-1', 'Other', false, false)
      await wrapper.get('[data-action="find-prev"]').trigger('click')
      expect(browserFind).toHaveBeenCalledWith('tab-1', 'Other', true, true)
      await input.setValue('Guest')
      await wrapper.get('[data-action="find-prev"]').trigger('click')
      expect(browserFind).toHaveBeenCalledWith('tab-1', 'Guest', true, false)
      report('tab-1')
      await nextTick()
      expect(wrapper.get('.browser-find-count').text()).toBe('2 of 3')
      await wrapper.get('[data-action="new-tab"]').trigger('click')
      report('tab-1')
      await nextTick()
      expect(wrapper.find('.browser-find-count').exists()).toBe(false)
      await wrapper.get('[data-action="find-next"]').trigger('click')
      expect(browserFind).toHaveBeenCalledWith('tab-2', 'Guest', false, false)
    } finally {
      delete host.ClawBenchHarmony
    }
  })

  it('renders the toolbar buttons and the address bar', async () => {
    const wrapper = mountPanel()
    await nextTick()
    expect(wrapper.find('[data-action="back"]').exists()).toBe(true)
    expect(wrapper.find('[data-action="forward"]').exists()).toBe(true)
    expect(wrapper.find('[data-action="reload"]').exists()).toBe(true)
    expect(wrapper.find('[data-role="browser-address"]').exists()).toBe(true)
  })

  it('has no pause-AI button any more', async () => {
    // 要中止就在对话里停：命令是一条一条来的，停了就不会有下一条。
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
    expect(apiPost).toHaveBeenCalledWith('/api/browser/claim', expect.objectContaining({ client_id: 'dev-1' }))
    const fetchSpy = vi.fn(async () => ({ json: async () => ({}) }))
    vi.stubGlobal('fetch', fetchSpy)
    try {
      wrapper.unmount()
      // 卸载走的是带 keepalive 的那条 fetch（普通请求会被浏览器随页面取消）。
      // 刷新 / 关页时卸载钩子不跑，那条路由面板的 pagehide 监听负责。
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
    // "AI 待命" sat there permanently and read as a status the user had to
    // explain to themselves. The light only appears while something is happening.
    const wrapper = mountPanel()
    await nextTick()
    expect(wrapper.find('[data-role="browser-ai-state"]').exists()).toBe(false)
  })

  it('marks the working state with an icon only, no words in the toolbar', async () => {
    // The toolbar row already carries the address bar; a permanent sentence
    // squeezed it. The label moved into the hover chip (aria-label keeps it
    // readable for assistive tech).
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

  it('re-claims on reconnect only while this device still has the tab open', async () => {
    // 服务端在 socket 断开时清掉认领，所以重连后要补回去；但无条件补会把一台
    // 根本没开页签的设备塞进可用名单，AI 选中它要白等一次「请开页签」。
    const wrapper = mountPanel()
    await nextTick()
    apiPost.mockClear()

    // 页签已经不在这台设备上了（本地 claimed 为 false）：重连不该补认领。
    useBrowserPanel().claimed.value = false
    window.dispatchEvent(new Event('clawbench-reconnect'))
    await nextTick()
    expect(apiPost).not.toHaveBeenCalledWith('/api/browser/claim', expect.anything())

    // 还认领着（只是网络抖了一下）：重连要把认领补回去。
    useBrowserPanel().claimed.value = true
    window.dispatchEvent(new Event('clawbench-reconnect'))
    await nextTick()
    expect(apiPost).toHaveBeenCalledWith('/api/browser/claim', expect.objectContaining({ client_id: 'dev-1' }))
    wrapper.unmount()
  })

  it('releases the claim when the page goes away', async () => {
    // 刷新 / 关页时 Vue 的卸载钩子不跑，只有 pagehide 会到——不处理它，
    // 服务端就留着一条已经不存在的认领，AI 的命令推给空气、等满超时。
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
  it('shows a spinner on the tab that is loading and swaps reload for stop', async () => {
    const wrapper = mountPanel()
    await nextTick()
    // Enter a URL → the tab starts loading.
    const input = wrapper.find('[data-role="browser-address"]')
    await input.setValue('example.com')
    await input.trigger('keydown.enter')
    await nextTick()
    expect(wrapper.find('.browser-tab-loading').exists()).toBe(true)
    expect(wrapper.find('[data-role="browser-progress"]').exists()).toBe(true)
    expect(wrapper.find('[data-action="stop"]').exists()).toBe(true)
    expect(wrapper.find('[data-action="reload"]').exists()).toBe(false)
  })

  it('goes back to reload once the page stops loading', async () => {
    const wrapper = mountPanel()
    await nextTick()
    const input = wrapper.find('[data-role="browser-address"]')
    await input.setValue('example.com')
    await input.trigger('keydown.enter')
    await nextTick()
    const view = wrapper.find('[data-role="browser-webview"]').element
    view.dispatchEvent(new Event('did-stop-loading'))
    await nextTick()
    expect(wrapper.find('.browser-tab-loading').exists()).toBe(false)
    expect(wrapper.find('[data-role="browser-progress"]').exists()).toBe(false)
    expect(wrapper.find('[data-action="reload"]').exists()).toBe(true)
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

describe('page icons', () => {
  it('shows a globe stand-in for a tab with no icon yet', async () => {
    const wrapper = mountPanel()
    await nextTick()
    expect(wrapper.find('.browser-tab-icon--fallback').exists()).toBe(true)
    expect(wrapper.find('img.browser-tab-icon').exists()).toBe(false)
  })

  it('replaces the globe with the page icon when the page sends one', async () => {
    const wrapper = mountPanel()
    await nextTick()
    const view = wrapper.find('[data-role="browser-webview"]').element
    const ev = new Event('page-favicon-updated')
    ;(ev as unknown as { favicons: string[] }).favicons = ['https://example.com/favicon.ico']
    view.dispatchEvent(ev)
    await nextTick()
    const icon = wrapper.find('img.browser-tab-icon')
    expect(icon.exists()).toBe(true)
    expect(icon.attributes('src')).toBe('https://example.com/favicon.ico')
    expect(wrapper.find('.browser-tab-icon--fallback').exists()).toBe(false)
  })

  it('falls back to the globe when the icon fails to load', async () => {
    const wrapper = mountPanel()
    await nextTick()
    const view = wrapper.find('[data-role="browser-webview"]').element
    const ev = new Event('page-favicon-updated')
    ;(ev as unknown as { favicons: string[] }).favicons = ['https://example.com/broken.ico']
    view.dispatchEvent(ev)
    await nextTick()
    await wrapper.find('img.browser-tab-icon').trigger('error')
    await nextTick()
    expect(wrapper.find('img.browser-tab-icon').exists()).toBe(false)
    expect(wrapper.find('.browser-tab-icon--fallback').exists()).toBe(true)
  })
})

describe('the desktop new-tab page', () => {
  it('shows a search box for a blank tab', async () => {
    const wrapper = mountPanel()
    await nextTick()
    expect(wrapper.find('[data-role="browser-newtab"]').exists()).toBe(true)
    expect(wrapper.find('[data-role="browser-newtab-search"]').exists()).toBe(true)
  })

  it('opens a normalized address from the new-tab search box', async () => {
    const wrapper = mountPanel()
    await nextTick()
    const input = wrapper.find('[data-role="browser-newtab-search"]')
    await input.setValue('example.com')
    await input.trigger('keydown.enter')
    await nextTick()
    expect(wrapper.find('[data-role="browser-webview"]').attributes('src')).toBe('https://example.com')
    expect(wrapper.find('[data-role="browser-newtab"]').exists()).toBe(false)
  })

  it('shows common sites and can continue the most recently visited page', async () => {
    recordVisit('https://alpha.test/', 'Alpha', 20, 'https://alpha.test/icon.png')
    const wrapper = mountPanel()
    await nextTick()
    expect(wrapper.find('[data-role="browser-newtab-sites"]').text()).toContain('Alpha')
    await wrapper.find('[data-action="newtab-continue"]').trigger('click')
    await nextTick()
    expect(wrapper.find('[data-role="browser-webview"]').attributes('src')).toBe('https://alpha.test/')
  })

  it('clears the address input and keeps the input ready for typing', async () => {
    const wrapper = mountPanel()
    await nextTick()
    const input = wrapper.find('[data-role="browser-address"]')
    await input.setValue('https://alpha.test/')
    await wrapper.find('[data-action="address-clear"]').trigger('click')
    await nextTick()
    expect((input.element as HTMLInputElement).value).toBe('')
  })

  it('disappears once the tab has a page', async () => {
    parkBrowserUrl('http://localhost:3000/')
    const wrapper = mountPanel()
    await nextTick()
    expect(wrapper.find('[data-role="browser-newtab"]').exists()).toBe(false)
  })
})

describe('the address bar', () => {
  it('opens the normalised URL on Enter and leaves the empty state', async () => {
    const wrapper = mountPanel()
    await nextTick()
    const input = wrapper.find('[data-role="browser-address"]')
    await input.setValue('example.com')
    await input.trigger('keydown.enter')
    await nextTick()
    expect((input.element as HTMLInputElement).value).toBe('https://example.com')
    expect(wrapper.find('[data-role="browser-webview"]').attributes('src')).toBe('https://example.com')
    expect(wrapper.find('[data-role="browser-newtab"]').exists()).toBe(false)
  })

  it('searches when the input is not a URL', async () => {
    const wrapper = mountPanel()
    await nextTick()
    const input = wrapper.find('[data-role="browser-address"]')
    await input.setValue('weather tomorrow')
    await input.trigger('keydown.enter')
    await nextTick()
    expect(wrapper.find('[data-role="browser-webview"]').attributes('src')).toContain(
      'bing.com/search?q=weather%20tomorrow',
    )
  })

  it('does nothing on Enter with an empty input', async () => {
    const wrapper = mountPanel()
    await nextTick()
    const input = wrapper.find('[data-role="browser-address"]')
    await input.trigger('keydown.enter')
    await nextTick()
    expect(wrapper.find('[data-role="browser-webview"]').attributes('src')).toBe('about:blank')
  })
})

describe('a loopback address typed into the address bar', () => {
  // 测试里没装原生桥：isAppMode 为 false，本机地址原样打开、不弹横幅。
  it('opens a loopback address as typed when not in app mode', async () => {
    const wrapper = mountPanel()
    await nextTick()
    const input = wrapper.find('[data-role="browser-address"]')
    await input.setValue('127.0.0.1:3000/a?x=1')
    await input.trigger('keydown.enter')
    await vi.waitFor(() => {
      expect(wrapper.find('[data-role="browser-webview"]').attributes('src'))
        .toBe('http://127.0.0.1:3000/a?x=1')
    })
    expect(wrapper.find('[data-role="browser-loopback-offer"]').exists()).toBe(false)
  })

  it('leaves an ordinary address alone too', async () => {
    const wrapper = mountPanel()
    await nextTick()
    const input = wrapper.find('[data-role="browser-address"]')
    await input.setValue('example.com')
    await input.trigger('keydown.enter')
    await nextTick()
    expect(wrapper.find('[data-role="browser-webview"]').attributes('src')).toBe('https://example.com')
  })
})

describe('the loopback port-mapping banner (app mode)', () => {
  const originalLocation = window.location

  // 装一个最小原生桥让 useAppMode 认出 App 模式（桌面壳）。
  beforeEach(() => {
    ;(window as any).ClawBenchNative = {
      isNativeApp: () => true,
      isDesktopApp: () => true,
      getCapabilities: () => ({ tunnel: true }),
    }
    // jsdom 的默认 origin 是 http://localhost:3000 —— 那看起来像「页面本身
    // 从本机地址加载」（服务端与客户端同机），判定会直接放行不弹横幅。这里把
    // 页面钉在一个远端 origin 上，模拟「浏览器在客户端、服务端在另一台机器」。
    Object.defineProperty(window, 'location', {
      configurable: true,
      value: { origin: 'https://clawbench.example', protocol: 'https:', hostname: 'clawbench.example' },
    })
  })

  afterEach(() => {
    Object.defineProperty(window, 'location', { configurable: true, value: originalLocation })
  })

  it('opens the address as-is and shows a closable banner when no mapping covers the port', async () => {
    const wrapper = mountPanel()
    await nextTick()
    const input = wrapper.find('[data-role="browser-address"]')
    await input.setValue('127.0.0.1:3000/a?x=1')
    await input.trigger('keydown.enter')
    await vi.waitFor(() => {
      expect(wrapper.find('[data-role="browser-loopback-offer"]').exists()).toBe(true)
    })
    // 默认不映射：原地址先打开。
    expect(wrapper.find('[data-role="browser-webview"]').attributes('src')).toBe('http://127.0.0.1:3000/a?x=1')
    expect(wrapper.find('[data-role="browser-loopback-offer"]').text()).toContain('127.0.0.1:3000')
  })

  it('creates an auto mapping and rewrites the address when the user confirms', async () => {
    pfEnsurePortRegistered.mockResolvedValue(4000)
    const wrapper = mountPanel()
    await nextTick()
    const input = wrapper.find('[data-role="browser-address"]')
    await input.setValue('127.0.0.1:3000/a?x=1')
    await input.trigger('keydown.enter')
    await vi.waitFor(() => {
      expect(wrapper.find('[data-role="browser-loopback-offer"]').exists()).toBe(true)
    })
    await wrapper.find('[data-action="loopback-offer-create"]').trigger('click')
    await vi.waitFor(() => {
      expect(wrapper.find('[data-role="browser-webview"]').attributes('src'))
        .toBe('http://localhost:4000/a?x=1')
    })
    expect(pfEnsurePortRegistered).toHaveBeenCalledWith(3000, 'http')
    expect(wrapper.find('[data-role="browser-loopback-offer"]').exists()).toBe(false)
  })

  it('dismissing the banner does not create a mapping and stops asking for that port', async () => {
    const wrapper = mountPanel()
    await nextTick()
    const input = wrapper.find('[data-role="browser-address"]')
    await input.setValue('127.0.0.1:3000/')
    await input.trigger('keydown.enter')
    await vi.waitFor(() => {
      expect(wrapper.find('[data-role="browser-loopback-offer"]').exists()).toBe(true)
    })
    await wrapper.find('[data-action="loopback-offer-dismiss"]').trigger('click')
    expect(wrapper.find('[data-role="browser-loopback-offer"]').exists()).toBe(false)
    expect(pfEnsurePortRegistered).not.toHaveBeenCalled()
    // 同一个端口再打开不再问。
    await input.setValue('localhost:3000/again')
    await input.trigger('keydown.enter')
    await nextTick()
    await nextTick()
    expect(wrapper.find('[data-role="browser-loopback-offer"]').exists()).toBe(false)
  })

  it('rewrites straight to an existing mapping without asking', async () => {
    pfPorts.value = [{ port: 3000, localPort: 4000, host: '', direction: 'forward', enabled: true, protocol: 'tcp' }]
    const wrapper = mountPanel()
    await nextTick()
    const input = wrapper.find('[data-role="browser-address"]')
    await input.setValue('127.0.0.1:3000/a?x=1')
    await input.trigger('keydown.enter')
    await vi.waitFor(() => {
      expect(wrapper.find('[data-role="browser-webview"]').attributes('src'))
        .toBe('http://localhost:4000/a?x=1')
    })
    expect(wrapper.find('[data-role="browser-loopback-offer"]').exists()).toBe(false)
  })

  it('hides the banner when the user navigates somewhere else', async () => {
    const wrapper = mountPanel()
    await nextTick()
    const input = wrapper.find('[data-role="browser-address"]')
    await input.setValue('127.0.0.1:3000/')
    await input.trigger('keydown.enter')
    await vi.waitFor(() => {
      expect(wrapper.find('[data-role="browser-loopback-offer"]').exists()).toBe(true)
    })
    await input.setValue('example.com')
    await input.trigger('keydown.enter')
    await nextTick()
    expect(wrapper.find('[data-role="browser-loopback-offer"]').exists()).toBe(false)
  })
})

describe('a URL parked by the port-mapping panel', () => {
  it('is opened on mount', async () => {
    parkBrowserUrl('http://localhost:3000/')
    const wrapper = mountPanel()
    await nextTick()
    // The parked URL lands in the address bar and as the webview's src.
    expect((wrapper.find('[data-role="browser-address"]').element as HTMLInputElement).value)
      .toBe('http://localhost:3000/')
    expect(wrapper.find('[data-role="browser-webview"]').attributes('src'))
      .toBe('http://localhost:3000/')
  })

  it('is consumed exactly once (a remount does not reopen it)', async () => {
    parkBrowserUrl('http://localhost:3000/')
    mountPanel()
    await nextTick()
    // 第一块面板卸载前就把标签清单存下来了（会话恢复）：重新挂载会接着看上次
    // 那一页。这里先清掉存下来的清单，验的是「停放的网址只被取走一次」。
    localStorage.removeItem('clawbench_browser_tabs')
    const second = mountPanel()
    await nextTick()
    // The second mount starts on a blank tab, not on the parked URL.
    const value = (second.find('[data-role="browser-address"]').element as HTMLInputElement).value
    expect(value).not.toBe('http://localhost:3000/')
  })
})

describe('multiple tabs', () => {
  it('starts with one tab and the strip is still there (the "+" lives in it)', async () => {
    const wrapper = mountPanel()
    await nextTick()
    expect(wrapper.findAll('.browser-view')).toHaveLength(1)
    // The strip used to hide while only one tab existed, which made closing one
    // of two tabs look like "both disappeared".
    expect(wrapper.find('.browser-tabs').exists()).toBe(true)
    expect(wrapper.find('[data-action="new-tab"]').exists()).toBe(true)
  })

  it('labels a blank tab "New Tab", not the "+" button caption', async () => {
    // Both read 「新建标签」 before, so one click on "+" showed two identical
    // "new tab" entries and looked like a double-open.
    const wrapper = mountPanel()
    await nextTick()
    const title = wrapper.find('.browser-tab-title').text()
    expect(title).toBe('New Tab')
    expect(title).not.toBe(wrapper.find('[data-action="new-tab"]').attributes('title'))
  })

  it('adds a tab and renders one webview per tab', async () => {
    const wrapper = mountPanel()
    await nextTick()
    await wrapper.find('[data-action="new-tab"]').trigger('click')
    await nextTick()
    expect(wrapper.findAll('.browser-view')).toHaveLength(2)
    expect(wrapper.findAll('.browser-tab')).toHaveLength(2)
    for (const v of wrapper.findAll('[data-role="browser-webview"]')) {
      expect(v.attributes('partition')).toBe('persist:clawbench-browser')
    }
  })

  it('switches to the newly added tab', async () => {
    const wrapper = mountPanel()
    await nextTick()
    await wrapper.find('[data-action="new-tab"]').trigger('click')
    await nextTick()
    const active = wrapper.findAll('.browser-tab--active')
    expect(active).toHaveLength(1)
    // The newest tab is the active one.
    expect(active[0].attributes('data-tab-id')).toBe(
      wrapper.findAll('.browser-tab')[1].attributes('data-tab-id'),
    )
  })

  it('closing the last tab leaves a blank one instead of an empty panel', async () => {
    const wrapper = mountPanel()
    await nextTick()
    await wrapper.find('[data-action="new-tab"]').trigger('click')
    await nextTick()
    const closeBtn = wrapper.find('[data-action="close-tab"]')
    await closeBtn.trigger('click')
    await nextTick()
    expect(wrapper.findAll('.browser-view').length).toBeGreaterThanOrEqual(1)
    expect(wrapper.find('.browser-tabs').exists()).toBe(true)
  })

  it('keeps a close button on the only tab, and it resets to a blank page', async () => {
    // 一个标签时也要能关：关了就是回到刚打开时的空白页（关完自动补一个空白
    // 标签）。按钮消失才是反直觉的。
    const wrapper = mountPanel()
    await nextTick()
    const input = wrapper.find('[data-role="browser-address"]')
    await input.setValue('example.com')
    await input.trigger('keydown.enter')
    await nextTick()
    expect(wrapper.findAll('.browser-tab')).toHaveLength(1)
    const closeBtn = wrapper.find('[data-action="close-tab"]')
    expect(closeBtn.exists()).toBe(true)
    await closeBtn.trigger('click')
    await nextTick()
    expect(wrapper.findAll('.browser-tab')).toHaveLength(1)
    expect(wrapper.find('[data-role="browser-newtab"]').exists()).toBe(true)
    expect((wrapper.find('[data-role="browser-address"]').element as HTMLInputElement).value).toBe('')
  })

  it('a target="_blank" link opens in a new tab instead of replacing this one', async () => {
    parkBrowserUrl('http://localhost:3000/', true)
    const wrapper = mountPanel()
    await nextTick()
    // The blank tab it started with stays, and a second one carries the URL.
    expect(wrapper.findAll('.browser-tab')).toHaveLength(2)
    expect(wrapper.find('[data-role="browser-webview"].browser-view--hidden').exists()).toBe(true)
  })

  it('caps the number of tabs', async () => {
    const wrapper = mountPanel()
    await nextTick()
    for (let i = 0; i < 12; i++) {
      await wrapper.find('[data-action="new-tab"]').trigger('click')
      await nextTick()
    }
    // MAX_TABS is 8 — extra clicks are ignored rather than growing forever.
    expect(wrapper.findAll('.browser-view').length).toBeLessThanOrEqual(8)
  })
})

describe('tab bridge for the AI tools', () => {
  it('exposes list / switch / open / close and keeps them in step with the UI', async () => {
    const wrapper = mountPanel()
    await nextTick()
    const { currentTabBridge } = await import('@/composables/useBrowserPanel')
    const bridge = currentTabBridge()
    expect(bridge).not.toBeNull()

    // 一个初始的空白标签。
    let list = bridge!.list()
    expect(list).toHaveLength(1)
    expect(list[0].active).toBe(true)

    // 新开一个带网址的标签：列表多一个、它是当前那个。
    const opened = bridge!.open('https://example.com/')
    expect(opened.ok).toBe(true)
    expect(opened.tabId).toBeTruthy()
    list = bridge!.list()
    expect(list).toHaveLength(2)
    expect(list.find((t) => t.active)?.id).toBe(opened.tabId)
    expect(list.find((t) => t.id === opened.tabId)?.url).toBe('https://example.com/')

    // 切回第一个。
    expect(bridge!.switchTo(list[0].id)).toBe(true)
    expect(bridge!.list().find((t) => t.active)?.id).toBe(list[0].id)
    // 不存在的编号返回 false。
    expect(bridge!.switchTo('nope')).toBe(false)

    // 关掉第二个，剩下的那个成为当前。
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
    // 初始 1 个，加到上限 8。
    for (let i = 0; i < 7; i++) expect(bridge.open().ok).toBe(true)
    const res = bridge.open()
    expect(res.ok).toBe(false)
    expect(res.error).toContain('上限')
    wrapper.unmount()
  })
})

// ── 桌面端老界面下补回来的功能（星标 / 书签 / 历史 / 最近关闭 / 标签搜索 /
//    清除数据 / 地址栏联想 / 会话恢复 / 重试） ───────────────────────────────

/** 把当前标签导航到一个网址（走地址栏，跟用户一样）。 */
async function navigateViaAddress(wrapper: ReturnType<typeof mountPanel>, url: string) {
  const input = wrapper.find('[data-role="browser-address"]')
  await input.setValue(url)
  await input.trigger('keydown.enter')
  await nextTick()
}

/** 挂一块「已经打开过网页」的面板。 */
async function mountPanelWithPage(url = 'https://start.test/') {
  const wrapper = mountPanel()
  await nextTick()
  await navigateViaAddress(wrapper, url)
  return wrapper
}

/** 打开「更多」菜单。 */
async function openMenu(wrapper: ReturnType<typeof mountPanel>) {
  await wrapper.find('[data-action="menu"]').trigger('click')
  await nextTick()
}

/** 打开菜单里的列表弹窗（历史记录 / 书签 / 最近打开的标签页）。 */
async function openListViaMenu(wrapper: ReturnType<typeof mountPanel>, kind: 'history' | 'bookmarks' | 'closed') {
  await openMenu(wrapper)
  await wrapper.find(`[data-action="menu-${kind}"]`).trigger('click')
  await nextTick()
}

describe('bookmarks (the star in the address box)', () => {
  it('toggles a bookmark for the current page and says so', async () => {
    const wrapper = await mountPanelWithPage('https://mark.test/a')
    const star = wrapper.find('[data-action="toggle-star"]')
    await star.trigger('click')
    await nextTick()
    expect(useBrowserChrome().bookmarks.value.some((b) => b.url === 'https://mark.test/a')).toBe(true)
    expect(toastShow).toHaveBeenCalledWith('Bookmarked', expect.anything())
    expect(star.classes()).toContain('is-on')

    // 再点一次是取消收藏。
    await star.trigger('click')
    await nextTick()
    expect(useBrowserChrome().bookmarks.value.some((b) => b.url === 'https://mark.test/a')).toBe(false)
    expect(toastShow).toHaveBeenCalledWith('Bookmark removed', expect.anything())
    expect(star.classes()).not.toContain('is-on')
  })

  it('is inside the address box and absent when the tab has no page', async () => {
    const emptyWrapper = mountPanel()
    await nextTick()
    expect(emptyWrapper.find('[data-action="toggle-star"]').exists()).toBe(false)

    const pageWrapper = await mountPanelWithPage('https://mark.test/a')
    const star = pageWrapper.find('[data-action="toggle-star"]')
    expect(star.exists()).toBe(true)
    expect(star.element.parentElement?.classList.contains('browser-address-wrap')).toBe(true)
  })

  it('lists bookmarks in the shared list dialog, opens one and removes one', async () => {
    toggleBookmark('https://book.test/', 'Book', 1)
    const wrapper = await mountPanelWithPage()
    await openListViaMenu(wrapper, 'bookmarks')
    const list = wrapper.find('[data-role="browser-list"]')
    expect(list.attributes('data-list-kind')).toBe('bookmarks')
    expect(list.text()).toContain('Book')

    await wrapper.find('[data-action="list-open"]').trigger('click')
    await nextTick()
    expect(wrapper.find('[data-role="browser-webview"]').attributes('src')).toBe('https://book.test/')
    expect(wrapper.find('[data-role="browser-list"]').exists()).toBe(false)

    // 再打开一次，删掉这一条。
    await openListViaMenu(wrapper, 'bookmarks')
    await wrapper.find('[data-action="list-remove"]').trigger('click')
    await nextTick()
    expect(wrapper.find('[data-role="browser-list-empty"]').exists()).toBe(true)
  })

  it('shows an empty state when there are no bookmarks yet', async () => {
    const wrapper = await mountPanelWithPage()
    await openListViaMenu(wrapper, 'bookmarks')
    expect(wrapper.find('[data-role="browser-list-empty"]').text()).toBe('No bookmarks yet')
  })
})

describe('recently closed tabs', () => {
  it('closing a tab puts it in the list and reopening puts it back in a new tab', async () => {
    const wrapper = await mountPanelWithPage('https://closed.test/')
    await wrapper.find('[data-action="close-tab"]').trigger('click')
    await nextTick()
    expect(useBrowserChrome().closedTabs.value.some((c) => c.url === 'https://closed.test/')).toBe(true)

    await openListViaMenu(wrapper, 'closed')
    const list = wrapper.find('[data-role="browser-list"]')
    expect(list.attributes('data-list-kind')).toBe('closed')
    expect(list.text()).toContain('closed.test')

    const before = wrapper.findAll('.browser-view').length
    await wrapper.find('[data-action="list-open"]').trigger('click')
    await nextTick()
    // 重新打开 = 新开一个标签去那个网址，并从「最近关闭」里移走。
    expect(wrapper.findAll('.browser-view').length).toBe(before + 1)
    expect(useBrowserChrome().closedTabs.value.some((c) => c.url === 'https://closed.test/')).toBe(false)
    // 新开的这个标签才是当前标签，它打开的是原来那个网址。
    const activeId = wrapper.find('.browser-tab--active').attributes('data-tab-id')
    expect(
      wrapper.find(`[data-role="browser-webview"][data-tab-id="${activeId}"]`).attributes('src'),
    ).toBe('https://closed.test/')
  })

  it('says so when nothing was closed yet', async () => {
    const wrapper = await mountPanelWithPage()
    await openListViaMenu(wrapper, 'closed')
    expect(wrapper.find('[data-role="browser-list-empty"]').text()).toBe('No recently closed tabs')
  })
})

describe('history (shared list dialog)', () => {
  it('lists what was visited and opens an entry', async () => {
    recordVisit('https://example.com/a', 'Example A', 1)
    const wrapper = await mountPanelWithPage()
    await openListViaMenu(wrapper, 'history')
    const list = wrapper.find('[data-role="browser-list"]')
    expect(list.attributes('data-list-kind')).toBe('history')
    expect(list.text()).toContain('Example A')
    await wrapper.find('[data-action="list-open"]').trigger('click')
    await nextTick()
    expect(wrapper.find('[data-role="browser-webview"]').attributes('src')).toBe('https://example.com/a')
  })

  it('says so when there is nothing yet', async () => {
    const wrapper = await mountPanelWithPage()
    await openListViaMenu(wrapper, 'history')
    expect(wrapper.find('[data-role="browser-list-empty"]').exists()).toBe(true)
  })

  it('removes a single entry and clears the rest', async () => {
    recordVisit('https://a.test/', 'A', 1)
    recordVisit('https://b.test/', 'B', 2)
    const wrapper = await mountPanelWithPage()
    await openListViaMenu(wrapper, 'history')
    await wrapper.findAll('[data-action="list-remove"]')[0].trigger('click')
    await nextTick()
    expect(wrapper.find('[data-role="browser-list"]').text()).not.toContain('B')
    await wrapper.find('[data-action="list-clear"]').trigger('click')
    await nextTick()
    expect(wrapper.find('[data-role="browser-list-empty"]').exists()).toBe(true)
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

describe('the list dialog', () => {
  it('opens inside the shared ModalDialog, not a self-drawn bottom sheet', async () => {
    toggleBookmark('https://m.test/', 'M', 1)
    const wrapper = await mountPanelWithPage()
    await openListViaMenu(wrapper, 'bookmarks')
    const dialog = wrapper.findComponent({ name: 'ModalDialog' })
    expect(dialog.exists()).toBe(true)
    expect(dialog.props('open')).toBe(true)
    expect(dialog.props('title')).toBe('Bookmarks')
    expect(wrapper.find('.modal-stub [data-role="browser-list"]').exists()).toBe(true)
    // 标题栏里那个「清空」跟着弹窗走。
    expect(wrapper.find('[data-action="list-clear"]').exists()).toBe(true)

    dialog.vm.$emit('close')
    await nextTick()
    expect(wrapper.find('[data-role="browser-list"]').exists()).toBe(false)
  })
})

describe('the more menu', () => {
  it('opens from the toolbar and closes on Escape', async () => {
    const wrapper = await mountPanelWithPage()
    await openMenu(wrapper)
    expect(wrapper.find('[data-role="browser-menu"]').exists()).toBe(true)
    document.dispatchEvent(new KeyboardEvent('keydown', { key: 'Escape' }))
    await nextTick()
    expect(wrapper.find('[data-role="browser-menu"]').exists()).toBe(false)
  })

  it('opens a new tab from the menu and closes the menu', async () => {
    const wrapper = await mountPanelWithPage()
    await openMenu(wrapper)
    await wrapper.find('[data-action="menu-new-tab"]').trigger('click')
    await nextTick()
    expect(wrapper.findAll('.browser-view')).toHaveLength(2)
    expect(wrapper.find('[data-role="browser-menu"]').exists()).toBe(false)
  })

  it('opens the tab switcher from the menu, filters tabs, and closes one tab', async () => {
    const wrapper = await mountPanelWithPage()
    await wrapper.find('[data-action="new-tab"]').trigger('click')
    await nextTick()
    await wrapper.find('[data-role="browser-webview"][data-tab-id="tab-2"]').trigger('page-title-updated')
    await nextTick()
    await openMenu(wrapper)
    await wrapper.find('[data-action="menu-tabs"]').trigger('click')
    await nextTick()
    expect(wrapper.find('[data-role="browser-tab-switcher"]').exists()).toBe(true)
    expect(wrapper.findAll('[data-action="switcher-card"]')).toHaveLength(2)
    const search = wrapper.find('[data-role="browser-switcher-search"]')
    await search.setValue('start.test')
    await nextTick()
    expect(wrapper.findAll('[data-action="switcher-card"]')).toHaveLength(1)
    await wrapper.find('[data-action="switcher-clear"]').trigger('click')
    await nextTick()
    expect(wrapper.findAll('[data-action="switcher-card"]')).toHaveLength(2)
    await wrapper.findAll('[data-action="switcher-close"]')[0].trigger('click')
    await nextTick()
    expect(wrapper.findAll('.browser-tab')).toHaveLength(1)
  })

  it('closes all tabs from the switcher and leaves one blank tab', async () => {
    const wrapper = await mountPanelWithPage()
    await wrapper.find('[data-action="new-tab"]').trigger('click')
    await nextTick()
    await openMenu(wrapper)
    await wrapper.find('[data-action="menu-tabs"]').trigger('click')
    await nextTick()
    await wrapper.find('[data-action="close-all-tabs"]').trigger('click')
    await nextTick()
    expect(wrapper.find('[data-role="browser-tab-switcher"]').exists()).toBe(false)
    expect(wrapper.findAll('.browser-tab')).toHaveLength(1)
    expect(wrapper.find('[data-role="browser-newtab"]').exists()).toBe(true)
  })

  it('has no duplicate quick-action buttons in the menu', async () => {
    const wrapper = await mountPanelWithPage()
    await openMenu(wrapper)
    expect(wrapper.find('[data-role="browser-menu-quick"]').exists()).toBe(false)
    expect(wrapper.find('[data-action^="quick-"]').exists()).toBe(false)
    expect(wrapper.find('[data-action="menu-bookmarks"]').exists()).toBe(true)
  })

  it('opens the find bar from the menu', async () => {
    const wrapper = await mountPanelWithPage()
    await openMenu(wrapper)
    await wrapper.find('[data-action="menu-find"]').trigger('click')
    await nextTick()
    expect(wrapper.find('[data-role="browser-find"]').exists()).toBe(true)
  })
})

describe('clearing browsing data', () => {
  /** 菜单 → 清除浏览数据 → 全站确认框答「确定」。 */
  async function confirmClear(wrapper: ReturnType<typeof mountPanel>) {
    dialogConfirm.mockResolvedValue(true)
    await openMenu(wrapper)
    await wrapper.find('[data-action="menu-clear-data"]').trigger('click')
    await flushPromises()
  }

  it('asks through the shared confirm dialog, and does nothing when cancelled', async () => {
    recordVisit('https://a.test/', 'A', 1)
    dialogConfirm.mockResolvedValue(false)
    const wrapper = mountPanel()
    await nextTick()
    await openMenu(wrapper)
    await wrapper.find('[data-action="menu-clear-data"]').trigger('click')
    await flushPromises()
    // 全站那一个确认框（useDialog().confirm），不是自己画的弹层。
    expect(dialogConfirm).toHaveBeenCalledWith(
      'This clears cookies and history.',
      expect.objectContaining({
        title: 'Clear browsing data',
        confirmText: 'Clear',
        cancelText: 'Cancel',
        dangerous: true,
      }),
    )
    expect(useBrowserChrome().history.value.some((e) => e.url === 'https://a.test/')).toBe(true)
  })

  it('clears the local history when the confirm is accepted', async () => {
    recordVisit('https://a.test/', 'A', 1)
    const wrapper = mountPanel()
    await nextTick()
    await confirmClear(wrapper)
    expect(useBrowserChrome().history.value).toEqual([])
    expect(useBrowserChrome().bookmarks.value).toEqual([])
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

describe('search tabs', () => {
  it('filters the tab strip by title or url, and closes on Escape', async () => {
    const wrapper = mountPanel()
    await nextTick()
    await navigateViaAddress(wrapper, 'https://alpha.test/')
    await wrapper.find('[data-action="new-tab"]').trigger('click')
    await nextTick()
    await navigateViaAddress(wrapper, 'https://beta.test/')
    await wrapper.find('[data-action="menu"]').trigger('click')
    await wrapper.find('[data-action="menu-tab-search"]').trigger('click')
    await nextTick()
    const box = wrapper.find('[data-role="browser-tab-search-input"]')
    expect(box.exists()).toBe(true)
    await box.setValue('alpha')
    await nextTick()
    expect(wrapper.findAll('.browser-tab')).toHaveLength(1)
    expect(wrapper.find('.browser-tab').text()).toContain('alpha.test')

    await box.setValue('nothing-matches-this')
    await nextTick()
    expect(wrapper.findAll('.browser-tab')).toHaveLength(0)
    expect(wrapper.find('[data-role="browser-tab-search"]').text()).toContain('No matching tabs')
    await wrapper.find('[data-action="tab-search-clear"]').trigger('click')
    await nextTick()
    expect(wrapper.findAll('.browser-tab')).toHaveLength(2)

    await box.trigger('keydown.escape')
    await nextTick()
    expect(wrapper.find('[data-role="browser-tab-search"]').exists()).toBe(false)
    expect(wrapper.findAll('.browser-tab')).toHaveLength(2)
  })
})

describe('address suggestions', () => {
  it('drops a list while typing and opens the picked history row', async () => {
    recordVisit('https://github.com/octocat/Hello-World', 'octocat/Hello-World', 1)
    const wrapper = mountPanel()
    await nextTick()
    const input = wrapper.find('[data-role="browser-address"]')
    await input.trigger('focus')
    await input.setValue('octocat')
    await nextTick()
    const rows = wrapper.findAll('[data-action="suggest"]')
    expect(rows.length).toBeGreaterThanOrEqual(2)
    expect(wrapper.find('[data-role="browser-suggest"]').text()).toContain('octocat/Hello-World')
    await rows[0].trigger('mousedown')
    await nextTick()
    expect(wrapper.find('[data-role="browser-webview"]').attributes('src')).toBe(
      'https://github.com/octocat/Hello-World',
    )
  })

  it('offers a search row for something that is not a url', async () => {
    const wrapper = mountPanel()
    await nextTick()
    const input = wrapper.find('[data-role="browser-address"]')
    await input.trigger('focus')
    await input.setValue('weather tomorrow')
    await nextTick()
    const rows = wrapper.findAll('[data-action="suggest"]')
    expect(rows).toHaveLength(1)
    expect(rows[0].text()).toContain('Search: weather tomorrow')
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
    const before = wrapper.find('.browser-tab--active').attributes('data-tab-id')
    document.dispatchEvent(new KeyboardEvent('keydown', { key: 'Tab', ctrlKey: true }))
    await nextTick()
    const after = wrapper.find('.browser-tab--active').attributes('data-tab-id')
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
    const wrapper = await mountPanelWithPage('https://example.com/')
    localStorage.removeItem('clawbench_browser_tabs')
    window.dispatchEvent(new Event('pagehide'))
    const saved = JSON.parse(localStorage.getItem('clawbench_browser_tabs') || '[]')
    expect(saved.some((t: { url: string }) => t.url === 'https://example.com/')).toBe(true)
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
    expect(wrapper.find('.browser-tab--active').text()).toContain('B')
  })
})

describe('the retry button on a failed page', () => {
  it('appears with the error and reloads the page when clicked', async () => {
    const wrapper = await mountPanelWithPage('https://broken.test/')
    const view = wrapper.find('[data-role="browser-webview"]').element
    const ev = new Event('did-fail-load')
    ;(ev as unknown as { errorCode: number; isMainFrame: boolean }).errorCode = -106
    ;(ev as unknown as { isMainFrame: boolean }).isMainFrame = true
    view.dispatchEvent(ev)
    await nextTick()
    expect(wrapper.find('[data-role="browser-load-error"]').exists()).toBe(true)
    const retry = wrapper.find('[data-action="retry"]')
    expect(retry.exists()).toBe(true)
    await retry.trigger('click')
    await nextTick()
    expect(wrapper.find('[data-role="browser-load-error"]').exists()).toBe(false)
  })
})

describe('site icons in the list dialog', () => {
  it('shows the page icon on a history row instead of a letter', async () => {
    recordVisit('https://icon.test/', 'Icon', 1, 'https://icon.test/favicon.ico')
    const wrapper = await mountPanelWithPage()
    await openListViaMenu(wrapper, 'history')
    const img = wrapper.find('.browser-history-row .browser-history-fav-img')
    expect(img.exists()).toBe(true)
    expect(img.attributes('src')).toBe('https://icon.test/favicon.ico')
  })

  it('shows the page icon on a bookmark row too', async () => {
    toggleBookmark('https://marked.test/', 'Marked', 1, 'https://marked.test/favicon.ico')
    const wrapper = await mountPanelWithPage()
    await openListViaMenu(wrapper, 'bookmarks')
    expect(wrapper.find('.browser-history-fav-img').attributes('src'))
      .toBe('https://marked.test/favicon.ico')
  })

  it('falls back to the letter when the row has no icon', async () => {
    recordVisit('https://noicon.test/', 'NoIcon', 1)
    const wrapper = await mountPanelWithPage()
    await openListViaMenu(wrapper, 'history')
    expect(wrapper.find('.browser-history-fav-img').exists()).toBe(false)
    expect(wrapper.find('.browser-history-fav').text()).toBe('N')
  })

  it('falls back to the letter when the icon fails to load', async () => {
    recordVisit('https://broken-icon.test/', 'Broken', 1, 'https://broken-icon.test/x.ico')
    const wrapper = await mountPanelWithPage()
    await openListViaMenu(wrapper, 'history')
    await wrapper.find('.browser-history-fav-img').trigger('error')
    await nextTick()
    expect(wrapper.find('.browser-history-fav-img').exists()).toBe(false)
    expect(wrapper.find('.browser-history-fav').text()).toBe('B')
  })

  it('remembers the page icon on the history and bookmark rows once the page sends it', async () => {
    const wrapper = await mountPanelWithPage('https://fav.test/')
    const view = wrapper.find('[data-role="browser-webview"]').element
    const nav = new Event('did-navigate')
    ;(nav as unknown as { url: string }).url = 'https://fav.test/'
    view.dispatchEvent(nav)
    await nextTick()
    // 收藏当前页（这时还没收到站点图标）。
    await wrapper.find('[data-action="toggle-star"]').trigger('click')
    await nextTick()
    expect(useBrowserChrome().history.value.find((e) => e.url === 'https://fav.test/')?.favicon).toBe('')
    // 图标到了：历史与书签两条记录都补上。
    const ev = new Event('page-favicon-updated')
    ;(ev as unknown as { favicons: string[] }).favicons = ['https://fav.test/favicon.ico']
    view.dispatchEvent(ev)
    await nextTick()
    expect(useBrowserChrome().history.value.find((e) => e.url === 'https://fav.test/')?.favicon)
      .toBe('https://fav.test/favicon.ico')
    expect(useBrowserChrome().bookmarks.value.find((b) => b.url === 'https://fav.test/')?.favicon)
      .toBe('https://fav.test/favicon.ico')
  })

  it('keeps the icon when a later navigation to the same page has none yet', async () => {
    recordVisit('https://again.test/', 'Again', 1, 'https://again.test/favicon.ico')
    const wrapper = await mountPanelWithPage('https://again.test/')
    const view = wrapper.find('[data-role="browser-webview"]').element
    const nav = new Event('did-navigate')
    ;(nav as unknown as { url: string }).url = 'https://again.test/'
    view.dispatchEvent(nav)
    await nextTick()
    expect(useBrowserChrome().history.value.find((e) => e.url === 'https://again.test/')?.favicon)
      .toBe('https://again.test/favicon.ico')
  })
})

describe('platform back press (edge swipe / Android back)', () => {
  it('closes the panel overlays in the same order as Escape', async () => {
    const { handleBackNavigation, _resetHandlers } = await import('@/composables/useBackHandler')
    _resetHandlers()
    const wrapper = await mountPanelWithPage('https://back.test/')
    await nextTick()

    // 打开「更多」菜单（打开标签切换器时菜单会自己先关掉，所以是两段）。
    await openMenu(wrapper)
    expect(wrapper.find('[data-role="browser-menu"]').exists()).toBe(true)

    // 第一次返回：关掉菜单。
    expect(handleBackNavigation()).toBe(true)
    await nextTick()
    expect(wrapper.find('[data-role="browser-menu"]').exists()).toBe(false)

    // 再打开标签切换器，返回同样能关掉它。
    await openMenu(wrapper)
    await wrapper.find('[data-action="menu-tabs"]').trigger('click')
    await nextTick()
    expect(wrapper.find('[data-role="browser-tab-switcher"]').exists()).toBe(true)
    expect(handleBackNavigation()).toBe(true)
    await nextTick()
    expect(wrapper.find('[data-role="browser-tab-switcher"]').exists()).toBe(false)

    // 没有浮层了：返回键不再被面板吞掉。
    expect(handleBackNavigation()).toBe(false)
    _resetHandlers()
  })

  it('stays out of the way when the tab is not the visible one', async () => {
    const { handleBackNavigation, _resetHandlers } = await import('@/composables/useBackHandler')
    _resetHandlers()
    const wrapper = mount(BrowserPanel, {
      props: { active: false },
      global: { plugins: [i18n] },
    })
    mounted.push(wrapper)
    await nextTick()
    await openMenu(wrapper)

    // 页签隐藏时常驻挂载仍在，但绝不能吞掉别的页签的返回。
    expect(handleBackNavigation()).toBe(false)
    _resetHandlers()
  })
})
