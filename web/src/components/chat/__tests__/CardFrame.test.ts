import { afterEach, describe, expect, it, vi, beforeEach } from 'vitest'
import { mount } from '@vue/test-utils'
import { createI18n } from 'vue-i18n'

const specState = vi.hoisted(() => ({ spec: null as null | Record<string, unknown> }))

vi.mock('@/utils/cardSpecs', () => ({
  cardSpecsLoaded: () => true,
  loadCardSpecs: () => Promise.resolve({}),
  getCardSpec: () => specState.spec,
}))

vi.mock('@/composables/useSettingsConfig', () => ({
  localConfig: { theme: 'auto' },
}))

vi.mock('@/composables/useUiScale', () => ({
  useUiScale: () => ({ value: 1 }),
}))

import CardFrame from '@/components/chat/CardFrame.vue'

const i18n = createI18n({
  legacy: false,
  locale: 'en',
  messages: { en: { chat: { cards: { loading: 'Loading card…' } } } },
})

const LucideStub = { template: '<span class="lucide-stub" />' }

/** jsdom gives sandboxed iframes no contentWindow; the bridge checks it. */
function stubFrameWindow(frame: HTMLIFrameElement): Window {
  const win = { postMessage: vi.fn() } as unknown as Window
  Object.defineProperty(frame, 'contentWindow', { value: win, configurable: true })
  return win
}

function mountCard(block: Record<string, unknown> = {}) {
  return mount(CardFrame, {
    props: {
      block: {
        type: 'card',
        name: 'scheduled-task',
        input: { id: 42 },
        text: 'Task #42 created',
        ...block,
      },
    },
    global: {
      plugins: [i18n],
      stubs: { Box: LucideStub, ChevronUp: LucideStub, ChevronDown: LucideStub },
    },
  })
}

describe('CardFrame', () => {
  afterEach(() => {
    vi.unstubAllGlobals()
  })

  beforeEach(() => {
    specState.spec = {
      tag: 'scheduled-task',
      app: 'task-card',
      title: 'Scheduled task',
      defaultHeight: 160,
    }
  })

  it('is collapsed by default and creates no iframe', () => {
    const wrapper = mountCard()
    expect(wrapper.find('iframe').exists()).toBe(false)
    expect(wrapper.find('.chat-card-strip').attributes('aria-expanded')).toBe('false')
    expect(wrapper.text()).toContain('Scheduled task')
  })

  it('mounts the app iframe only after expanding', async () => {
    const wrapper = mountCard()
    await wrapper.find('.chat-card-strip').trigger('click')

    const frame = wrapper.find('iframe')
    expect(frame.exists()).toBe(true)
    expect(frame.attributes('src')).toBe('/api/apps/task-card/ui/')
    expect(frame.attributes('sandbox')).toBe('allow-scripts allow-forms')
    expect(frame.attributes('style')).toContain('160px')
  })

  it('degrades to the stored text when no app declares the tag', () => {
    specState.spec = null
    const wrapper = mountCard()
    expect(wrapper.find('iframe').exists()).toBe(false)
    expect(wrapper.find('.card-frame-plain').text()).toBe('Task #42 created')
  })

  it('applies the height reported by the app', async () => {
    const wrapper = mountCard()
    await wrapper.find('.chat-card-strip').trigger('click')

    const frame = wrapper.find('iframe').element as HTMLIFrameElement
    const win = stubFrameWindow(frame)
    window.dispatchEvent(new MessageEvent('message', {
      data: { __clawbenchHostApp: 'cardHeight', height: 240 },
      source: win,
    }))
    await wrapper.vm.$nextTick()

    expect(wrapper.find('iframe').attributes('style')).toContain('240px')
  })

  it('proxies invoke through the host and returns the response to the frame', async () => {
    const wrapper = mountCard()
    await wrapper.find('.chat-card-strip').trigger('click')

    const frame = wrapper.find('iframe').element as HTMLIFrameElement
    const win = stubFrameWindow(frame)
    const post = vi.mocked(win.postMessage)
    const fetchMock = vi.fn().mockResolvedValue({
      ok: true,
      status: 200,
      text: () => Promise.resolve('{"id":42}'),
    })
    vi.stubGlobal('fetch', fetchMock)

    window.dispatchEvent(new MessageEvent('message', {
      data: {
        __clawbenchHostApp: 'request',
        id: 'r1',
        method: 'POST',
        path: 'invoke',
        body: { capability: 'card.read', payload: { card: 'scheduled-task', id: '42' } },
      },
      source: win,
    }))
    await new Promise((resolve) => setTimeout(resolve, 0))

    expect(fetchMock).toHaveBeenCalledWith(
      '/api/apps/task-card/invoke',
      expect.objectContaining({ method: 'POST', credentials: 'same-origin' }),
    )
    expect(post).toHaveBeenCalledWith(
      expect.objectContaining({ __clawbenchHostApp: 'response', id: 'r1', ok: true, status: 200 }),
      '*',
    )
  })

  it('refuses requests outside invoke', async () => {
    const wrapper = mountCard()
    await wrapper.find('.chat-card-strip').trigger('click')

    const frame = wrapper.find('iframe').element as HTMLIFrameElement
    const win = stubFrameWindow(frame)
    const post = vi.mocked(win.postMessage)
    window.dispatchEvent(new MessageEvent('message', {
      data: { __clawbenchHostApp: 'request', id: 'r2', method: 'GET', path: '../_share' },
      source: win,
    }))
    await new Promise((resolve) => setTimeout(resolve, 0))

    expect(post).toHaveBeenCalledWith(
      expect.objectContaining({ __clawbenchHostApp: 'response', id: 'r2', ok: false }),
      '*',
    )
  })

  it('turns an app open action into task-card-click', async () => {
    const wrapper = mountCard()
    await wrapper.find('.chat-card-strip').trigger('click')

    const frame = wrapper.find('iframe').element as HTMLIFrameElement
    const win = stubFrameWindow(frame)
    window.dispatchEvent(new MessageEvent('message', {
      data: { __clawbenchHostApp: 'cardAction', action: 'open', target: { tab: 'tasks', id: 42 } },
      source: win,
    }))
    await wrapper.vm.$nextTick()

    expect(wrapper.emitted('task-card-click')?.[0]).toEqual(['42'])
  })
})
