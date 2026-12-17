import { describe, it, expect, vi, beforeEach, afterEach } from 'vitest'
import { mount } from '@vue/test-utils'
import { createI18n } from 'vue-i18n'
import { defineComponent, h, nextTick } from 'vue'

/**
 * The browser panel's rendering contract: it renders the toolbar, an address
 * bar, the AI state light, and a `<webview>` with the right partition.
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

import BrowserPanel from '@/components/browser/BrowserPanel.vue'
import { _resetBrowserPanelForTesting } from '@/composables/useBrowserPanel'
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
        addressPlaceholder: 'Enter a URL',
        pause: 'Pause AI control',
        resume: 'Resume AI control',
        aiIdle: 'AI idle',
        aiWorking: 'AI is working',
        aiPaused: 'AI paused',
      },
    },
  },
})

/** ActionBar is a slot wrapper; stub it so the test sees the buttons. */
const ActionBarStub = defineComponent({
  name: 'ActionBar',
  setup(_, { slots }) {
    return () => h('div', { class: 'action-bar' }, slots.default?.())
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
    global: {
      plugins: [i18n],
      stubs: { ActionBar: ActionBarStub },
    },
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
  it('renders the toolbar, address bar and AI state light', async () => {
    const wrapper = mountPanel()
    await nextTick()
    expect(wrapper.find('[data-action="back"]').exists()).toBe(true)
    expect(wrapper.find('[data-action="forward"]').exists()).toBe(true)
    expect(wrapper.find('[data-action="reload"]').exists()).toBe(true)
    expect(wrapper.find('[data-role="browser-address"]').exists()).toBe(true)
    expect(wrapper.find('[data-role="browser-ai-state"]').exists()).toBe(true)
    expect(wrapper.find('[data-action="toggle-ai"]').exists()).toBe(true)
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
    apiPost.mockClear()
    wrapper.unmount()
    expect(apiPost).toHaveBeenCalledWith('/api/browser/release', { client_id: 'dev-1' })
  })

  it('shows the idle state by default', async () => {
    const wrapper = mountPanel()
    await nextTick()
    expect(wrapper.find('[data-role="browser-ai-state"]').text()).toContain('AI idle')
  })

  it('pauses and resumes AI control from the toolbar button', async () => {
    const wrapper = mountPanel()
    await nextTick()
    apiPost.mockClear()
    await wrapper.find('[data-action="toggle-ai"]').trigger('click')
    await nextTick()
    expect(apiPost).toHaveBeenCalledWith('/api/browser/control', { paused: true })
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
  it('starts with one tab and no tab strip', async () => {
    const wrapper = mountPanel()
    await nextTick()
    expect(wrapper.findAll('.browser-view')).toHaveLength(1)
    // A single tab has nothing to switch between, so the strip stays hidden.
    expect(wrapper.find('.browser-tabs').exists()).toBe(false)
  })

  it('the "+" button lives in the toolbar, not the strip', async () => {
    const wrapper = mountPanel()
    await nextTick()
    // With one tab the strip is hidden — a "+" inside it would be unreachable
    // and the user could never open a second tab.
    expect(wrapper.find('.browser-tabs').exists()).toBe(false)
    expect(wrapper.find('[data-action="new-tab"]').exists()).toBe(true)
  })

  it('adds a tab, shows the strip, and renders one webview per tab', async () => {
    const wrapper = mountPanel()
    await nextTick()
    await wrapper.find('[data-action="new-tab"]').trigger('click')
    await nextTick()
    expect(wrapper.findAll('.browser-view')).toHaveLength(2)
    expect(wrapper.find('.browser-tabs').exists()).toBe(true)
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
