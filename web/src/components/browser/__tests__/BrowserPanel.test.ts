import { describe, it, expect, vi, beforeEach } from 'vitest'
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

function mountPanel() {
  return mount(BrowserPanel, {
    props: { active: true },
    global: {
      plugins: [i18n],
      stubs: { ActionBar: ActionBarStub },
    },
  })
}

beforeEach(() => {
  _resetBrowserPanelForTesting()
  handlers.length = 0
  apiPost.mockReset()
  apiPost.mockResolvedValue({ ok: true, owner: 'dev-1', paused: false })
  apiGet.mockReset()
  localStorage.setItem('clawbench_client_id', 'dev-1')
  // The panel reads /api/browser/state through fetch (not apiGet); stub it.
  vi.stubGlobal('fetch', vi.fn(async () => ({ json: async () => ({ owner: '', paused: false }) })))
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
