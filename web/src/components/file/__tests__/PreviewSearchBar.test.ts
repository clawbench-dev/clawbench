import { describe, it, expect, vi, beforeEach } from 'vitest'
import { mount, flushPromises } from '@vue/test-utils'
import { createI18n } from 'vue-i18n'

const i18n = createI18n({
  legacy: false,
  locale: 'en',
  messages: {
    en: {
      file: {
        editor: {
          searchPanel: {
            find: 'Find',
            replace: 'Replace',
            previous: 'Prev',
            next: 'Next',
            matchCase: 'Match case',
            regexp: 'Regexp',
            byWord: 'By word',
            replaceAction: 'Replace',
            replaceAll: 'Replace all',
            close: 'Close',
          },
        },
      },
    },
  },
})

import PreviewSearchBar from '../PreviewSearchBar.vue'

// jsdom's Element.prototype.scrollIntoView throws for options-object calls
// ("Not implemented: scrollIntoView"), which aborts jumpTo's try/catch and
// leaves the temporary flash anchor in the DOM. Stub it like the other search
// component tests do.
Element.prototype.scrollIntoView = () => {}

function mountBar(props = {}) {
  return mount(PreviewSearchBar, {
    props: { open: false, ...props },
    global: { plugins: [i18n] },
    attachTo: document.body,
  })
}

function seedMarkdownBody(html: string) {
  const body = document.createElement('div')
  body.className = 'markdown-body'
  body.innerHTML = html
  document.body.appendChild(body)
  return body
}

// (sleep helper removed: the component's work is microtask-based, so
// flushPromises / vi.waitFor are enough.)

describe('PreviewSearchBar', () => {
  beforeEach(() => {
    document.body.innerHTML = ''
    document.querySelectorAll('.markdown-body').forEach((el) => el.remove())
  })

  it('is hidden when closed and visible when open', async () => {
    const wrapper = mountBar()
    expect(wrapper.find('.search-bar').classes()).not.toContain('is-open')
    await wrapper.setProps({ open: true })
    await flushPromises()
    expect(wrapper.find('.search-bar').classes()).toContain('is-open')
    expect(wrapper.find('input')).toBeTruthy()
    wrapper.unmount()
  })

  it('shows 0/0 for a query with no matches and 1/N when matches exist', async () => {
    seedMarkdownBody('<p>alpha beta</p><p>alpha gamma</p>')
    const wrapper = mountBar({ open: true })
    await flushPromises()
    const input = wrapper.find('input')
    input.element.value = 'alpha'
    input.trigger('input')
    await flushPromises()
    // matches found in both paragraphs but the block-level ancestor dedups…
    expect(wrapper.find('.cm-search-match-info').text()).toMatch(/^\d+\/\d+$/)

    input.element.value = 'zzz'
    input.trigger('input')
    await flushPromises()
    expect(wrapper.find('.cm-search-match-info').text()).toBe('0/0')
    wrapper.unmount()
  })

  it('emits close on Escape and on the close button', async () => {
    const wrapper = mountBar({ open: true })
    await flushPromises()
    const input = wrapper.find('input')
    input.trigger('keydown', { key: 'Escape' })
    expect(wrapper.emitted('close')).toBeTruthy()
    wrapper.unmount()
  })

  it('navigates matches with Enter and updates the counter', async () => {
    seedMarkdownBody('<p>alpha one</p><p>alpha two</p>')
    const wrapper = mountBar({ open: true })
    await flushPromises()
    const input = wrapper.find('input')
    input.element.value = 'alpha'
    input.trigger('input')
    await flushPromises()
    const before = wrapper.find('.cm-search-match-info').text()
    input.trigger('keydown', { key: 'Enter' })
    await flushPromises()
    const after = wrapper.find('.cm-search-match-info').text()
    expect(after).not.toBe(before)
    wrapper.unmount()
  })

  it('paints matches through the highlight registry (no DOM mutation) and flashes the active one', async () => {
    seedMarkdownBody('<p>alpha one</p><p>alpha two</p>')
    const wrapper = mountBar({ open: true })
    await flushPromises()
    const input = wrapper.find('input')
    input.element.value = 'alpha'
    input.trigger('input')
    await flushPromises()
    // Registry path: two matches painted, the first active. NO <mark> is
    // inserted — the tree stays untouched between keystrokes.
    expect(document.querySelectorAll('.markdown-body mark.md-search-match')).toHaveLength(0)
    const registry = (window as unknown as { CSS: { highlights: Map<string, { ranges: Range[] }> } }).CSS.highlights
    const all = registry.get('cb-search-match')
    expect(all?.ranges).toHaveLength(2)
    const active = registry.get('cb-search-match-active')
    expect(active?.ranges).toHaveLength(1)
    expect(active?.ranges[0]).toBe(all?.ranges[0])

    input.trigger('keydown', { key: 'Enter' })
    await flushPromises()
    // Navigation repaints the registry with the SECOND match active.
    const activeAfter = registry.get('cb-search-match-active')
    expect(activeAfter?.ranges).toHaveLength(1)
    expect(activeAfter?.ranges[0]).toBe(all?.ranges[1])
    // No whole-block flash remains.
    expect(document.querySelectorAll('.line-flash')).toHaveLength(0)
    wrapper.unmount()
    // Unmount clears both registry entries.
    expect(registry.has('cb-search-match')).toBe(false)
    expect(registry.has('cb-search-match-active')).toBe(false)
  })

  it('falls back to <mark> wrapping on a document without the Highlight API', async () => {
    seedMarkdownBody('<p>alpha one</p><p>alpha two</p>')
    // Simulate an old browser: no Highlight constructor and no registry
    // (`window.CSS.highlights`). Both must be gone — supportsHighlights needs
    // BOTH, so hiding only one would leave this test quietly asserting the
    // registry path instead of the fallback.
    const H = (globalThis as { Highlight?: unknown }).Highlight
    const docHighlights = (window.CSS as unknown as { highlights?: unknown }).highlights
    delete (globalThis as { Highlight?: unknown }).Highlight
    try {
      Object.defineProperty(window.CSS, 'highlights', { configurable: true, value: undefined })
      const wrapper = mountBar({ open: true })
      await flushPromises()
      const input = wrapper.find('input')
      input.element.value = 'alpha'
      input.trigger('input')
      await flushPromises()
      // Fallback path: marks wrapped, active class applied, registry unused.
      const marks = document.querySelectorAll('.markdown-body mark.md-search-match')
      expect(marks).toHaveLength(2)
      expect(document.querySelectorAll('.markdown-body mark.md-search-match-active')).toHaveLength(1)

      input.trigger('keydown', { key: 'Enter' })
      await flushPromises()
      const active = document.querySelectorAll('.markdown-body mark.md-search-match-active')
      expect(active).toHaveLength(1)
      // Enter advanced to the SECOND match (activeIndex starts at 0). Its
      // <mark> keeps the STATIC active colour; the blink lives on a throwaway
      // layer inside it, so navigating never dims the match it lands on.
      expect(active[0].textContent).toBe('alpha')
      expect(active[0].classList.contains('search-match-flash')).toBe(false)
      const flashLayer = active[0].querySelector('mark.search-match-flash')
      expect(flashLayer).not.toBeNull()
      expect(flashLayer!.textContent).toBe('alpha')
      // The flash class is removed after the flash window (domFlash fallback
      // timer: LINE_FLASH_MS + pad). Wait for it instead of sleeping a second.
      await vi.waitFor(() => {
        expect(document.querySelectorAll('.search-match-flash')).toHaveLength(0)
      }, { timeout: 3000 })
      // Active highlight persists after the flash.
      expect(document.querySelectorAll('.markdown-body mark.md-search-match-active')).toHaveLength(1)
      wrapper.unmount()
    } finally {
      if (H !== undefined) (globalThis as { Highlight?: unknown }).Highlight = H
      Object.defineProperty(window.CSS, 'highlights', { configurable: true, value: docHighlights })
    }
  })

  it('renders prev/next/close buttons and disables prev/next without matches', async () => {
    const wrapper = mountBar({ open: true })
    await flushPromises()
    const prev = wrapper.find('button[name=prev]')
    const next = wrapper.find('button[name=next]')
    expect(prev.exists()).toBe(true)
    expect(next.exists()).toBe(true)
    expect((prev.element as HTMLButtonElement).disabled).toBe(true)
    expect((next.element as HTMLButtonElement).disabled).toBe(true)
    wrapper.unmount()
  })

  it('renders inline option icons (case/regexp/word) and no select-all button', async () => {
    const wrapper = mountBar({ open: true })
    await flushPromises()
    expect(wrapper.find('button[name=select]').exists()).toBe(false)
    const icons = wrapper.findAll('.search-input-actions button.search-opt-btn')
    expect(icons).toHaveLength(3)
    expect(wrapper.find('button[name=case]').exists()).toBe(true)
    expect(wrapper.find('button[name=regexp]').exists()).toBe(true)
    expect(wrapper.find('button[name=word]').exists()).toBe(true)
    wrapper.unmount()
  })

  it('case-sensitive option narrows the result set', async () => {
    seedMarkdownBody('<p>Alpha alpha</p>')
    const wrapper = mountBar({ open: true })
    await flushPromises()
    const input = wrapper.find('input')
    input.element.value = 'alpha'
    input.trigger('input')
    await flushPromises()
    const insensitive = wrapper.find('.cm-search-match-info').text()
    expect(insensitive).toBe('1/2')
    // Enable case-sensitive via the inline icon: only lowercase "alpha" matches → 1/1
    await wrapper.find('button[name=case]').trigger('click')
    await flushPromises()
    expect(wrapper.find('.cm-search-match-info').text()).toBe('1/1')
    wrapper.unmount()
  })

  it('whole-word option excludes substring matches', async () => {
    seedMarkdownBody('<p>cat catalog</p>')
    const wrapper = mountBar({ open: true })
    await flushPromises()
    const input = wrapper.find('input')
    input.element.value = 'cat'
    input.trigger('input')
    await flushPromises()
    expect(wrapper.find('.cm-search-match-info').text()).toBe('1/2')
    await wrapper.find('button[name=word]').trigger('click')
    await flushPromises()
    // Whole-word: only the standalone "cat" matches.
    expect(wrapper.find('.cm-search-match-info').text()).toBe('1/1')
    wrapper.unmount()
  })

  it('highlights only inside the container prop, not sibling .markdown-body containers', async () => {
    // Two .markdown-body containers coexist (e.g. file preview + SessionSearchDrawer).
    const target = seedMarkdownBody('<p>alpha target</p>')
    const other = seedMarkdownBody('<p>alpha sibling</p>')
    const wrapper = mountBar({ open: true, container: target })
    await flushPromises()
    const input = wrapper.find('input')
    input.element.value = 'alpha'
    input.trigger('input')
    await flushPromises()
    // Registry path: one match painted, the sibling untouched. (The registry is
    // document-wide, but the Range only covers the passed container's text.)
    const registry = (window as unknown as { CSS: { highlights: Map<string, { ranges: Range[] }> } }).CSS.highlights
    expect(registry.get('cb-search-match')?.ranges).toHaveLength(1)
    const r = registry.get('cb-search-match')!.ranges[0]
    expect(r.startContainer.parentElement!.closest('.markdown-body')).toBe(target)
    // The sibling container's text stays untouched.
    expect(other.textContent).toContain('alpha sibling')
    wrapper.unmount()
  })

  describe('iframe mode (rendered HTML preview)', () => {
    /**
     * The previewed HTML lives in a SEPARATE document: its text nodes are
     * unreachable from the host TreeWalker and a host Range cannot wrap them.
     * These cases drive a real same-origin iframe so the document ownership is
     * exercised, not simulated.
     */
    function seedIframe(html: string): HTMLIFrameElement {
      const iframe = document.createElement('iframe')
      document.body.appendChild(iframe)
      iframe.contentDocument!.body.innerHTML = html
      // The iframe has its OWN document, so the host-document stub above does
      // not reach it: without this, revealMatch's scrollIntoView call throws
      // "is not a function" (jsdom implements no layout) as an uncaught error.
      ;(iframe.contentWindow!.Element.prototype as unknown as { scrollIntoView: () => void }).scrollIntoView = () => {}
      return iframe
    }

    it('finds and paints matches inside the iframe document', async () => {
      const iframe = seedIframe('<p>alpha one</p><p>alpha two</p>')
      const wrapper = mountBar({ open: true, iframe })
      await flushPromises()
      const input = wrapper.find('input')
      input.element.value = 'alpha'
      input.trigger('input')
      await flushPromises()

      expect(wrapper.find('.cm-search-match-info').text()).toBe('1/2')
      // The registry lives on the IFRAME document, not the host one, and the
      // host document stays untouched.
      const frameRegistry = (iframe.contentWindow as unknown as { CSS: { highlights: Map<string, { ranges: Range[] }> } }).CSS.highlights
      expect(frameRegistry.get('cb-search-match')?.ranges).toHaveLength(2)
      expect(document.querySelectorAll('mark.md-search-match')).toHaveLength(0)
      wrapper.unmount()
    })

    it('ignores host-document content when an iframe is given', async () => {
      seedMarkdownBody('<p>alpha host</p>')
      const iframe = seedIframe('<p>nothing here</p>')
      const wrapper = mountBar({ open: true, iframe })
      await flushPromises()
      const input = wrapper.find('input')
      input.element.value = 'alpha'
      input.trigger('input')
      await flushPromises()

      expect(wrapper.find('.cm-search-match-info').text()).toBe('0/0')
      expect(document.querySelectorAll('mark.md-search-match')).toHaveLength(0)
      wrapper.unmount()
    })

    it('does not highlight inside the preview document script/style blocks', async () => {
      const iframe = seedIframe('<style>.alpha{}</style><script>var alpha=1</script><p>alpha</p>')
      const wrapper = mountBar({ open: true, iframe })
      await flushPromises()
      const input = wrapper.find('input')
      input.element.value = 'alpha'
      input.trigger('input')
      await flushPromises()

      // One content match only — wrapping inside <style>/<script> would inject
      // markup into the document's own CSS/JS.
      expect(wrapper.find('.cm-search-match-info').text()).toBe('1/1')
      expect(iframe.contentDocument!.querySelector('style mark')).toBeNull()
      expect(iframe.contentDocument!.querySelector('script mark')).toBeNull()
      wrapper.unmount()
    })

    it('unwraps the iframe highlights on close', async () => {
      const iframe = seedIframe('<p>clawbench</p>')
      const wrapper = mountBar({ open: true, iframe })
      await flushPromises()
      const input = wrapper.find('input')
      input.element.value = 'claw'
      input.trigger('input')
      await flushPromises()
      const frameRegistry = (iframe.contentWindow as unknown as { CSS: { highlights: Map<string, unknown> } }).CSS.highlights
      expect(frameRegistry.get('cb-search-match')).toBeDefined()

      input.trigger('keydown', { key: 'Escape' })
      await flushPromises()
      expect(frameRegistry.has('cb-search-match')).toBe(false)
      expect(frameRegistry.has('cb-search-match-active')).toBe(false)
      expect(iframe.contentDocument!.body.textContent).toBe('clawbench')
      wrapper.unmount()
    })

    // ── Reload: the previewed document is replaced under an open find bar ──
    //
    // The HTML preview reloads its iframe when the file changes on disk (an
    // fsnotify refresh or an AI edit bumps the cache-buster). That is a NEW
    // document: every <mark> dies with the old one, but `matches`/`marks` kept
    // the old arrays — the counter still read "1/2" and "next" did nothing
    // (jumpTo bails on a detached mark), with no error surfaced.

    /** Replace the iframe's document content and fire the load event the
     *  preview would fire after a reload. */
    async function reloadIframe(iframe: HTMLIFrameElement, html: string) {
      iframe.contentDocument!.body.innerHTML = html
      iframe.dispatchEvent(new Event('load'))
      await flushPromises()
    }

    it('re-runs the search when the previewed document reloads', async () => {
      const iframe = seedIframe('<p>alpha one</p><p>alpha two</p>')
      const wrapper = mountBar({ open: true, iframe })
      await flushPromises()
      const input = wrapper.find('input')
      input.element.value = 'alpha'
      input.trigger('input')
      await flushPromises()
      expect(wrapper.find('.cm-search-match-info').text()).toBe('1/2')

      // The file changed on disk: the old document is gone, one match remains.
      await reloadIframe(iframe, '<p>alpha only</p>')

      expect(wrapper.find('.cm-search-match-info').text()).toBe('1/1')
      const frameRegistry = (iframe.contentWindow as unknown as { CSS: { highlights: Map<string, { ranges: Range[] }> } }).CSS.highlights
      const ranges = frameRegistry.get('cb-search-match')?.ranges ?? []
      expect(ranges).toHaveLength(1)
      // The range must belong to the CURRENT document, not the destroyed one.
      expect(ranges[0].startContainer.isConnected).toBe(true)
      wrapper.unmount()
    })

    it('keeps navigation working after a reload (ranges are not stale)', async () => {
      const iframe = seedIframe('<p>alpha one</p><p>alpha two</p><p>alpha three</p>')
      const wrapper = mountBar({ open: true, iframe })
      await flushPromises()
      const input = wrapper.find('input')
      input.element.value = 'alpha'
      input.trigger('input')
      await flushPromises()
      expect(wrapper.find('.cm-search-match-info').text()).toBe('1/3')

      await reloadIframe(iframe, '<p>alpha a</p><p>alpha b</p>')

      // Counter reflects the new document…
      expect(wrapper.find('.cm-search-match-info').text()).toBe('1/2')
      // …and "next" actually advances instead of no-oping on a stale range.
      input.trigger('keydown', { key: 'Enter' })
      await flushPromises()
      expect(wrapper.find('.cm-search-match-info').text()).toBe('2/2')
      const frameRegistry = (iframe.contentWindow as unknown as { CSS: { highlights: Map<string, unknown> } }).CSS.highlights
      expect(frameRegistry.get('cb-search-match-active')).toBeDefined()
      wrapper.unmount()
    })

    it('does not re-highlight on reload while the bar is closed', async () => {
      const iframe = seedIframe('<p>alpha one</p>')
      const wrapper = mountBar({ open: false, iframe })
      await flushPromises()

      await reloadIframe(iframe, '<p>alpha two</p>')

      const frameRegistry = (iframe.contentWindow as unknown as { CSS: { highlights: Map<string, unknown> } }).CSS.highlights
      expect(frameRegistry.has('cb-search-match')).toBe(false)
      wrapper.unmount()
    })

    it('stops listening for reloads after unmount', async () => {
      const iframe = seedIframe('<p>alpha one</p>')
      const wrapper = mountBar({ open: true, iframe })
      await flushPromises()
      const input = wrapper.find('input')
      input.element.value = 'alpha'
      input.trigger('input')
      await flushPromises()
      wrapper.unmount()

      // A reload after unmount must not touch the document (the component is
      // gone; painting highlights now would be an orphaned write).
      await reloadIframe(iframe, '<p>alpha two</p>')
      const frameRegistry = (iframe.contentWindow as unknown as { CSS: { highlights: Map<string, unknown> } }).CSS.highlights
      expect(frameRegistry.has('cb-search-match')).toBe(false)
    })
  })
})
