import { beforeAll, describe, expect, it, vi } from 'vitest'
import i18n from '@/i18n'
import { defineComponent, nextTick, ref, type Ref } from 'vue'
import { flushPromises, mount } from '@vue/test-utils'
import { useHtmlInspect } from '@/composables/useHtmlInspect'
import type { HtmlInspectBar } from '@/composables/useHtmlInspect'

// The quote labels are localized; pin Chinese so the assertions below read as
// the shipped zh copy.
beforeAll(() => { i18n.global.locale.value = 'zh' })

/**
 * A preview document without a real frame: the inspector only needs a window
 * shaped object plus `elementFromPoint`. That keeps this test about the
 * composable's LIFECYCLE (attach / detach / bar-closed / reload) instead of
 * jsdom's iframe support.
 */
function makeFrame() {
  const doc = document.implementation.createHTMLDocument('inspect')
  doc.body.innerHTML = '<h1 id="title">hello</h1>'
  const heading = doc.querySelector('h1')!
  ;(doc as unknown as { elementFromPoint: () => Element }).elementFromPoint = () => heading

  const win = {
    document: doc,
    frameElement: null,
    innerWidth: 800,
    innerHeight: 600,
    addEventListener: vi.fn(),
    removeEventListener: vi.fn(),
  }
  return {
    doc,
    heading,
    iframe: { contentWindow: win } as unknown as HTMLIFrameElement,
  }
}

function mountHost(options: {
  active: Ref<boolean>
  iframe: HTMLIFrameElement
  filePath: Ref<string>
  bar: HtmlInspectBar
}) {
  let api: ReturnType<typeof useHtmlInspect> | null = null
  const Host = defineComponent({
    setup() {
      api = useHtmlInspect({
        active: options.active,
        iframe: () => options.iframe,
        filePath: () => options.filePath.value,
        bar: () => options.bar,
      })
      return () => null
    },
  })
  const wrapper = mount(Host, { attachTo: document.body })
  return { wrapper, api: () => api! }
}

function makeBar(): HtmlInspectBar {
  return {
    visible: ref(false),
    showInspectBar: vi.fn(),
    updateInspectAnchor: vi.fn(),
    clearInspect: vi.fn(),
  }
}

describe('useHtmlInspect', () => {
  it('attaches on activate and detaches on deactivate', async () => {
    const { doc, iframe } = makeFrame()
    const active = ref(false)
    const filePath = ref('a.html')
    const bar = makeBar()
    const { wrapper } = mountHost({ active, iframe, filePath, bar })

    active.value = true
    await flushPromises()
    expect(doc.querySelector('[data-clawbench-inspect-box]')).not.toBeNull()

    active.value = false
    await flushPromises()
    expect(doc.querySelector('[data-clawbench-inspect-box]')).toBeNull()
    expect(bar.clearInspect).toHaveBeenCalled()

    wrapper.unmount()
  })

  it('hands a selected element to the bar and ends when the bar closes', async () => {
    const { heading, iframe } = makeFrame()
    const active = ref(false)
    const filePath = ref('a.html')
    const bar = makeBar()
    const { wrapper } = mountHost({ active, iframe, filePath, bar })

    active.value = true
    await flushPromises()

    heading.dispatchEvent(new MouseEvent('click', { bubbles: true, cancelable: true }))
    expect(bar.showInspectBar).toHaveBeenCalledTimes(1)
    const calls = vi.mocked(bar.showInspectBar).mock.calls
    const [quote, opts] = calls[0]
    expect(quote.filePath).toBe('a.html')
    expect(quote.text).toContain('元素：body > h1#title')
    expect(opts.contextLabel).toContain('h1#title')

    // The bar opens, then the user dismisses it by any of its own paths.
    bar.visible.value = true
    await nextTick()
    bar.visible.value = false
    await nextTick()
    expect(active.value).toBe(false)

    wrapper.unmount()
  })


  it('re-anchors the bar when the host scrolls, and exits on Escape inside the preview', async () => {
    const { doc, heading, iframe } = makeFrame()
    const active = ref(false)
    const filePath = ref('a.html')
    const bar = makeBar()
    const { wrapper } = mountHost({ active, iframe, filePath, bar })

    active.value = true
    await flushPromises()
    heading.dispatchEvent(new MouseEvent('click', { bubbles: true, cancelable: true }))
    expect(bar.showInspectBar).toHaveBeenCalledTimes(1)

    // The frame ELEMENT moved (the quick card scrolls its whole body); the
    // document itself did not scroll, so the inspector never reports on its own.
    document.dispatchEvent(new Event('scroll'))
    await new Promise((resolve) => {
      if (typeof requestAnimationFrame === 'function') requestAnimationFrame(() => resolve(null))
      else setTimeout(() => resolve(null), 0)
    })
    expect(bar.updateInspectAnchor).toHaveBeenCalled()

    // Esc pressed inside the previewed document ends the mode.
    doc.dispatchEvent(new KeyboardEvent('keydown', { key: 'Escape', bubbles: true }))
    await nextTick()
    expect(active.value).toBe(false)

    wrapper.unmount()
  })

  it('ends the mode when the preview document reloads', async () => {
    const { iframe } = makeFrame()
    const active = ref(false)
    const filePath = ref('a.html')
    const bar = makeBar()
    const { wrapper, api } = mountHost({ active, iframe, filePath, bar })

    active.value = true
    await flushPromises()

    api().onDocumentLoad()
    await nextTick()
    expect(active.value).toBe(false)

    wrapper.unmount()
  })

  it('ends the mode on Escape in the host and on a file switch', async () => {
    const { iframe } = makeFrame()
    const active = ref(false)
    const filePath = ref('a.html')
    const bar = makeBar()
    const { wrapper } = mountHost({ active, iframe, filePath, bar })

    active.value = true
    await flushPromises()

    document.dispatchEvent(new KeyboardEvent('keydown', { key: 'Escape', bubbles: true }))
    await nextTick()
    expect(active.value).toBe(false)

    active.value = true
    await flushPromises()
    filePath.value = 'b.html'
    await nextTick()
    expect(active.value).toBe(false)

    wrapper.unmount()
  })
})
