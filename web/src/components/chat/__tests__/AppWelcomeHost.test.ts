import { beforeEach, describe, expect, it, vi } from 'vitest'
import { flushPromises, mount } from '@vue/test-utils'
import { createI18n } from 'vue-i18n'
import { pendingChatInput, _resetChatInputInjectionForTesting } from '@/utils/chatInputInjection'

const { loadAppModuleMock } = vi.hoisted(() => ({ loadAppModuleMock: vi.fn() }))

vi.mock('@/utils/cardModule', () => ({ loadAppModule: loadAppModuleMock }))
vi.mock('@/composables/useUiScale', () => ({ useUiScale: () => ({ value: 1 }) }))
vi.mock('@/composables/useDataRevision', () => ({
  appDataScope: (id: string) => `app:${id}`,
  bumpDataRevision: vi.fn(),
  useDataRefresh: () => () => {},
}))

import AppWelcomeHost from '../AppWelcomeHost.vue'

const i18n = createI18n({ legacy: false, locale: 'en', messages: { en: {} } })

const WELCOME = {
  appId: 'todo-app',
  entry: 'welcome.js',
  agentKey: 'butler',
  kind: 'hosted',
  capabilities: ['app.self'],
  version: '1.0.0',
}

function mountHost() {
  return mount(AppWelcomeHost, {
    props: {
      welcome: WELCOME,
      agent: { id: 'app.todo-app.butler', name: 'Butler', description: 'keeps todos' },
    },
    slots: { default: '<div class="fallback-card">default card</div>' },
    global: { plugins: [i18n] },
  })
}

beforeEach(() => {
  loadAppModuleMock.mockReset()
  _resetChatInputInjectionForTesting()
})

describe('AppWelcomeHost', () => {
  it('mounts the module and hides the default card', async () => {
    const cleanup = vi.fn()
    let seen: Record<string, unknown> | null = null
    loadAppModuleMock.mockResolvedValue({
      mount: (el: HTMLElement, ctx: Record<string, unknown>) => {
        seen = ctx
        el.textContent = 'custom welcome'
        return cleanup
      },
    })

    const wrapper = mountHost()
    await flushPromises()

    expect(wrapper.find('.fallback-card').exists()).toBe(false)
    expect(wrapper.find('.app-welcome-body').text()).toBe('custom welcome')
    expect(seen).toMatchObject({
      app: 'todo-app',
      kind: 'hosted',
      agent: { id: 'app.todo-app.butler', key: 'butler', name: 'Butler', description: 'keeps todos' },
    })

    wrapper.unmount()
    expect(cleanup).toHaveBeenCalled()
  })

  it('keeps the default card when the module cannot be loaded', async () => {
    loadAppModuleMock.mockRejectedValue(new Error('404'))
    const wrapper = mountHost()
    await flushPromises()
    expect(wrapper.find('.fallback-card').exists()).toBe(true)
  })

  it('keeps the default card when the module has no mount()', async () => {
    loadAppModuleMock.mockResolvedValue({})
    const wrapper = mountHost()
    await flushPromises()
    expect(wrapper.find('.fallback-card').exists()).toBe(true)
  })

  it('keeps the default card when mount() throws, and clears its leftovers', async () => {
    loadAppModuleMock.mockResolvedValue({
      mount: (el: HTMLElement) => {
        el.textContent = 'half rendered'
        throw new Error('boom')
      },
    })
    const wrapper = mountHost()
    await flushPromises()
    expect(wrapper.find('.fallback-card').exists()).toBe(true)
    expect(wrapper.find('.app-welcome-body').text()).toBe('')
  })

  it('falls back after the load timeout instead of staying blank', async () => {
    vi.useFakeTimers()
    try {
      loadAppModuleMock.mockReturnValue(new Promise(() => {}))
      const wrapper = mountHost()
      await vi.advanceTimersByTimeAsync(8001)
      await flushPromises()
      expect(wrapper.find('.fallback-card').exists()).toBe(true)
    } finally {
      vi.useRealTimers()
    }
  })

  it('sends suggested questions to the chat input, not to the model', async () => {
    loadAppModuleMock.mockResolvedValue({
      mount: (el: HTMLElement, ctx: { host: { injectChat: (t: string) => void } }) => {
        el.textContent = ''
        ctx.host.injectChat('what should I do today?')
      },
    })
    mountHost()
    await flushPromises()
    expect(pendingChatInput.value).toEqual({ text: 'what should I do today?', files: [] })
  })

  it('remounts with the new agent key when the agent changes', async () => {
    const seen: string[] = []
    loadAppModuleMock.mockResolvedValue({
      mount: (el: HTMLElement, ctx: { agent: { key: string } }) => {
        seen.push(ctx.agent.key)
        el.textContent = ctx.agent.key
      },
    })
    const wrapper = mountHost()
    await flushPromises()
    expect(seen).toEqual(['butler'])

    await wrapper.setProps({
      welcome: { ...WELCOME, entry: 'welcome-review.js', agentKey: 'reviewer' },
      agent: { id: 'app.todo-app.reviewer', name: 'Reviewer', description: '' },
    })
    await flushPromises()
    expect(seen).toEqual(['butler', 'reviewer'])
    expect(wrapper.find('.app-welcome-body').text()).toBe('reviewer')
  })

  it('keeps the current page on screen while a re-mount loads', async () => {
    const pending: Array<(value: unknown) => void> = []
    loadAppModuleMock.mockImplementation(() => new Promise((resolve) => pending.push(resolve)))

    const wrapper = mountHost()
    pending[0]({ mount: (el: HTMLElement) => { el.textContent = 'first' } })
    await flushPromises()
    expect(wrapper.find('.app-welcome-body').text()).toBe('first')

    // Theme / locale / agent changes trigger a re-mount. Until the new module
    // is ready the old page must stay visible — the default card must not flash.
    await wrapper.setProps({
      welcome: { ...WELCOME, entry: 'welcome-review.js', agentKey: 'reviewer' },
      agent: { id: 'app.todo-app.reviewer', name: 'Reviewer', description: '' },
    })
    await flushPromises()
    expect(wrapper.find('.fallback-card').exists()).toBe(false)
    expect(wrapper.find('.app-welcome-body').text()).toBe('first')

    pending[1]({ mount: (el: HTMLElement) => { el.textContent = 'second' } })
    await flushPromises()
    expect(wrapper.find('.app-welcome-body').text()).toBe('second')
  })

  it('does not mount a module that arrives after the timeout', async () => {
    vi.useFakeTimers()
    try {
      let resolveModule: (value: unknown) => void = () => {}
      loadAppModuleMock.mockReturnValue(new Promise((resolve) => { resolveModule = resolve }))

      const wrapper = mountHost()
      await vi.advanceTimersByTimeAsync(8001)
      await flushPromises()
      expect(wrapper.find('.fallback-card').exists()).toBe(true)

      const mount = vi.fn()
      resolveModule({ mount })
      await flushPromises()
      expect(mount).not.toHaveBeenCalled()
    } finally {
      vi.useRealTimers()
    }
  })
})
