import { describe, it, expect, vi, beforeEach, afterEach } from 'vitest'
import { mount } from '@vue/test-utils'
import { createI18n } from 'vue-i18n'
import { nextTick } from 'vue'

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

// 地址栏里的本机地址会走端口映射（usePortForward.ensureBrowserLoopbackUrl）。
// 那个组合式函数要原生桥与注册表，这里只验「地址栏这条路有没有调它、打开
// 的是不是它返回的地址」。
const ensureBrowserLoopbackUrl = vi.fn()
vi.mock('@/composables/usePortForward', () => ({
  usePortForward: () => ({ ensureBrowserLoopbackUrl }),
}))

import BrowserPanel from '@/components/browser/BrowserPanel.vue'
import { _resetBrowserPanelForTesting, useBrowserPanel } from '@/composables/useBrowserPanel'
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
  handlers.length = 0
  apiPost.mockReset()
  apiPost.mockResolvedValue({ ok: true, owner: 'dev-1', paused: false })
  apiGet.mockReset()
  ensureBrowserLoopbackUrl.mockReset()
  // 默认原样返回：不关心端口映射的用例里，地址就该原样打开。
  ensureBrowserLoopbackUrl.mockImplementation(async (url: string) => url)
  localStorage.setItem('clawbench_client_id', 'dev-1')
  // The panel reads /api/browser/state through fetch (not apiGet); stub it.
  vi.stubGlobal('fetch', vi.fn(async () => ({ json: async () => ({ owner: '', paused: false }) })))
})

afterEach(() => {
  // 上一个用例挂载的面板如果不卸载，它会继续 watch 停放的网址，把这一条用例
  // 要用的网址先取走（真实应用里只有一个面板，不会这样）。
  for (const w of mounted.splice(0)) w.unmount()
  localStorage.removeItem('clawbench_client_id')
})

describe('BrowserPanel', () => {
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
    expect(apiPost).toHaveBeenCalledWith('/api/browser/claim', { client_id: 'dev-1' })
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

  it('re-claims on reconnect only while this device still owns the browser', async () => {
    // 服务端在 socket 断开时清掉认领，所以重连后要补回去；但认领是「后来者
    // 接管」，无条件补会把另一台设备正在进行的认领抢走（对方收到「已被接管」）。
    const wrapper = mountPanel()
    await nextTick()
    apiPost.mockClear()

    // 被另一台设备接管：本地 claimed 变 false，重连不该抢回来。
    useBrowserPanel().claimed.value = false
    window.dispatchEvent(new Event('clawbench-reconnect'))
    await nextTick()
    expect(apiPost).not.toHaveBeenCalledWith('/api/browser/claim', expect.anything())

    // 还认领着（只是网络抖了一下）：重连要把认领补回去。
    useBrowserPanel().claimed.value = true
    window.dispatchEvent(new Event('clawbench-reconnect'))
    await nextTick()
    expect(apiPost).toHaveBeenCalledWith('/api/browser/claim', { client_id: 'dev-1' })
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

describe('the empty state', () => {
  it('stands in for a tab that has not opened a page yet', async () => {
    const wrapper = mountPanel()
    await nextTick()
    expect(wrapper.find('.empty-state').exists()).toBe(true)
    expect(wrapper.find('.empty-state').text()).toContain('No page open yet')
  })

  it('disappears once the tab has a page', async () => {
    parkBrowserUrl('http://localhost:3000/')
    const wrapper = mountPanel()
    await nextTick()
    expect(wrapper.find('.empty-state').exists()).toBe(false)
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
    expect(wrapper.find('.empty-state').exists()).toBe(false)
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
  // 浏览器跑在客户端里，127.0.0.1 指的是用户那台电脑；用户想看的东西常常长在
  // 服务端那台机器上。所以地址栏里的本机地址要先补一条端口映射、把地址改到
  // 客户端本地监听的那个端口，再打开。
  it('goes through the port mapping and opens the rewritten address', async () => {
    ensureBrowserLoopbackUrl.mockImplementation(async () => 'http://localhost:13000/a?x=1')
    const wrapper = mountPanel()
    await nextTick()
    const input = wrapper.find('[data-role="browser-address"]')
    await input.setValue('127.0.0.1:3000/a?x=1')
    await input.trigger('keydown.enter')
    await vi.waitFor(() => {
      expect(wrapper.find('[data-role="browser-webview"]').attributes('src'))
        .toBe('http://localhost:13000/a?x=1')
    })
    expect(ensureBrowserLoopbackUrl).toHaveBeenCalledWith('http://127.0.0.1:3000/a?x=1')
  })

  it('leaves an ordinary address alone (no mapping is asked for)', async () => {
    const wrapper = mountPanel()
    await nextTick()
    const input = wrapper.find('[data-role="browser-address"]')
    await input.setValue('example.com')
    await input.trigger('keydown.enter')
    await nextTick()
    expect(ensureBrowserLoopbackUrl).not.toHaveBeenCalled()
    expect(wrapper.find('[data-role="browser-webview"]').attributes('src')).toBe('https://example.com')
  })

  it('opens the original address when the mapping cannot be made', async () => {
    // 映射建不起来不打断导航：原样打开，让浏览器把真实的失败报出来。
    ensureBrowserLoopbackUrl.mockImplementation(async (url: string) => url)
    const wrapper = mountPanel()
    await nextTick()
    const input = wrapper.find('[data-role="browser-address"]')
    await input.setValue('127.0.0.1:22')
    await input.trigger('keydown.enter')
    await vi.waitFor(() => {
      expect(wrapper.find('[data-role="browser-webview"]').attributes('src')).toBe('http://127.0.0.1:22')
    })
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
    expect(wrapper.find('.empty-state').exists()).toBe(true)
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
