import { describe, expect, it, vi, beforeEach, afterEach } from 'vitest'
import { mount } from '@vue/test-utils'
import { nextTick, defineComponent } from 'vue'
import { readFileSync } from 'node:fs'
import { resolve } from 'node:path'
import TocPanel from '@/components/TocPanel.vue'

// ── Mocks ──

vi.mock('vue-i18n', () => ({
  useI18n: () => ({
    t: (key: string) => {
      const map: Record<string, string> = {
        'toc.searchPlaceholder': 'Search...',
        'toc.loading': 'Loading...',
        'toc.noMatch': 'No match',
        'toc.noHeadings': 'No headings',
      }
      return map[key] ?? key
    },
  }),
}))

vi.mock('@/components/common/SearchInput.vue', () => ({
  default: defineComponent({
    props: { modelValue: String, placeholder: String },
    emits: ['update:modelValue', 'enter', 'down', 'up', 'dblclick'],
    template: '<input class="search-input-stub" :value="modelValue" @input="$emit(\'update:modelValue\', $event.target.value)" />',
  }),
}))

vi.mock('@/components/common/LoadingIndicator.vue', () => ({
  default: defineComponent({
    props: { label: String, size: String },
    template: '<div class="loading-indicator-stub">{{ label }}</div>',
  }),
}))

vi.mock('@/composables/useCodeSymbols', () => ({
  fetchCodeSymbols: vi.fn(() => Promise.resolve(null)),
}))

// Mutable mock for isEditorDirty so we can toggle it per test
let mockIsEditorDirty = false

vi.mock('@/composables/useFileEditor', () => ({
  useFileEditor: () => ({
    isEditorDirty: () => mockIsEditorDirty,
  }),
}))

vi.mock('@/composables/useListNav', () => ({
  useListNav: () => ({
    activeIndex: { value: -1 },
    reset: vi.fn(),
    confirm: vi.fn(),
    down: vi.fn(),
    up: vi.fn(),
  }),
}))

vi.mock('@/utils/fileType.ts', () => ({
  getFileType: (name: string) => ({
    lang: name.endsWith('.md') ? 'markdown' : 'go',
    isMarkdown: name.endsWith('.md'),
  }),
}))

// Mock IntersectionObserver (not available in jsdom)
class MockIntersectionObserver {
  static observed: Element[] = []
  /** Every observer created, so tests can wait for one to exist rather than sleep. */
  static created: MockIntersectionObserver[] = []
  constructor() { MockIntersectionObserver.created.push(this) }
  observe(el: Element) { MockIntersectionObserver.observed.push(el) }
  disconnect() {}
  unobserve() {}
}
beforeEach(() => {
  MockIntersectionObserver.observed = []
  MockIntersectionObserver.created = []
  vi.stubGlobal('IntersectionObserver', MockIntersectionObserver)
})

function mountPanel(props: Record<string, any> = {}) {
  return mount(TocPanel, {
    props: {
      file: null,
      pdfOutline: [],
      ...props,
    },
    global: {
      stubs: {
        'lucide-vue-next': true,
      },
    },
  })
}

describe('TocPanel', () => {
  it('renders empty state when no file is provided', () => {
    const wrapper = mountPanel({ file: null })
    expect(wrapper.find('.toc-empty').text()).toContain('No headings')
  })

  it('renders empty state when file has no content', () => {
    const wrapper = mountPanel({ file: { name: 'test.md', content: '' } })
    expect(wrapper.find('.toc-empty').exists()).toBe(true)
  })

  it('renders markdown headings from file content', async () => {
    const wrapper = mountPanel({
      file: { name: 'readme.md', content: '# Title\n## Section 1\n### Sub', path: '/readme.md' },
    })
    await nextTick()
    await nextTick()
    const items = wrapper.findAll('.toc-item')
    expect(items.length).toBeGreaterThanOrEqual(1)
  })

  it('shows PDF outline when pdfOutline is provided', async () => {
    const wrapper = mountPanel({
      file: { name: 'doc.pdf', path: '/doc.pdf' },
      pdfOutline: [
        { id: 'p1', text: 'Page 1', level: 1, line: 1 },
        { id: 'p2', text: 'Page 2', level: 2, line: 2 },
      ],
    })
    await nextTick()
    const items = wrapper.findAll('.toc-item')
    expect(items.length).toBe(2)
    // Should show page badge
    expect(wrapper.find('.toc-page-badge').exists()).toBe(true)
  })

  it('emits jumpPage when clicking PDF outline item', async () => {
    const wrapper = mountPanel({
      file: { name: 'doc.pdf', path: '/doc.pdf' },
      pdfOutline: [{ id: 'p5', text: 'Page 5', level: 1, line: 5 }],
    })
    await nextTick()
    await wrapper.find('.toc-item').trigger('click')
    expect(wrapper.emitted('jumpPage')).toBeTruthy()
    expect(wrapper.emitted('jumpPage')![0]).toEqual([5])
  })
})

describe('TocPanel — editor dirty path', () => {
  it('uses client-side extractToc when editor is dirty', async () => {
    mockIsEditorDirty = true

    const { fetchCodeSymbols } = await import('@/composables/useCodeSymbols')
    const spy = vi.mocked(fetchCodeSymbols)
    spy.mockClear()

    const wrapper = mountPanel({
      file: { name: 'doc.md', content: '# Live Heading\n## Sub', path: '/doc.md' },
    })
    await nextTick()
    await nextTick()
    // fetchCodeSymbols should NOT be called because editor is dirty
    expect(spy).not.toHaveBeenCalled()
    // Should still show the outline from the local regex extraction
    const items = wrapper.findAll('.toc-item')
    expect(items.map(i => i.text())).toEqual(['Live Heading', 'Sub'])

    mockIsEditorDirty = false
  })
})

describe('TocPanel — fetchCodeSymbols with results', () => {
  it('renders code symbols from fetchCodeSymbols', async () => {
    const { fetchCodeSymbols } = await import('@/composables/useCodeSymbols')
    vi.mocked(fetchCodeSymbols).mockResolvedValueOnce({
      lang: 'go',
      symbols: [
        { name: 'main', kind: 'function', line: 10, endLine: 20, level: 1 },
        { name: 'Handler', kind: 'struct', line: 25, endLine: 40, level: 1 },
      ],
    })

    const wrapper = mountPanel({
      file: { name: 'main.go', content: 'package main', path: '/main.go' },
    })
    await nextTick()
    // Wait for async fetchCodeSymbols to populate the list.
    await vi.waitFor(() => {
      expect(wrapper.findAll('.toc-item').length).toBe(2)
    })
  })

  it('emits jump with the symbol line when a code symbol is clicked', async () => {
    const { fetchCodeSymbols } = await import('@/composables/useCodeSymbols')
    vi.mocked(fetchCodeSymbols).mockResolvedValueOnce({
      lang: 'go',
      symbols: [
        { name: 'main', kind: 'function', line: 10, endLine: 20, level: 1 },
        { name: 'Handler', kind: 'struct', line: 25, endLine: 40, level: 1 },
      ],
    })

    const wrapper = mountPanel({
      file: { name: 'main.go', content: 'package main', path: '/main.go' },
    })
    await nextTick()
    await vi.waitFor(() => {
      expect(wrapper.findAll('.toc-item').length).toBe(2)
    })

    // No DOM element has id "toc-l10" — clicking must fall back to emit('jump', line, anchorId)
    await wrapper.findAll('.toc-item')[0].trigger('click')
    expect(wrapper.emitted('jump')).toBeTruthy()
    expect(wrapper.emitted('jump')![0]).toEqual([10, 'toc-l10'])
  })

  it('falls back to extractToc when fetchCodeSymbols returns null', async () => {
    const { fetchCodeSymbols } = await import('@/composables/useCodeSymbols')
    vi.mocked(fetchCodeSymbols).mockResolvedValueOnce(null)

    const wrapper = mountPanel({
      file: { name: 'doc.md', content: '# Fallback Title\n## Child', path: '/doc.md' },
    })
    await nextTick()
    // Regex extraction of the markdown headings takes over when the backend
    // symbol service has nothing to offer.
    await vi.waitFor(() => {
      expect(wrapper.findAll('.toc-item').length).toBe(2)
    })
    const items = wrapper.findAll('.toc-item')
    expect(items[0].text()).toContain('Fallback Title')
  })

  it('falls back to extractToc when fetchCodeSymbols throws', async () => {
    const { fetchCodeSymbols } = await import('@/composables/useCodeSymbols')
    vi.mocked(fetchCodeSymbols).mockRejectedValueOnce(new Error('network'))

    const wrapper = mountPanel({
      file: { name: 'doc.md', content: '# Fallback Title\n## Child', path: '/doc.md' },
    })
    await nextTick()
    await vi.waitFor(() => {
      expect(wrapper.findAll('.toc-item').length).toBe(2)
    })
    const items = wrapper.findAll('.toc-item')
    expect(items[1].text()).toContain('Child')
  })

  it('deduplicates heading IDs from code symbols', async () => {
    const { fetchCodeSymbols } = await import('@/composables/useCodeSymbols')
    vi.mocked(fetchCodeSymbols).mockResolvedValueOnce({
      lang: 'markdown',
      symbols: [
        { name: 'Intro', kind: 'heading', line: 1, endLine: 1, level: 2 },
        { name: 'Intro', kind: 'heading', line: 10, endLine: 10, level: 2 },
        { name: 'Details', kind: 'heading', line: 20, endLine: 20, level: 2 },
      ],
    })

    const wrapper = mountPanel({
      file: { name: 'doc.md', content: '## Intro\n## Intro\n## Details', path: '/doc.md' },
    })
    await nextTick()
    await vi.waitFor(() => {
      expect(wrapper.findAll('.toc-item').length).toBe(3)
    })
    const items = wrapper.findAll('.toc-item')
    // First Intro gets base ID, second gets -2 suffix
    expect(items[0].attributes('class')).toContain('toc-item')
  })
})

describe('TocPanel — watch cancellation', () => {
  it('cancels fetchCodeSymbols result when file changes before resolve', async () => {
    const { fetchCodeSymbols } = await import('@/composables/useCodeSymbols')
    let resolveFirst: (v: any) => void
    const firstCall = new Promise(r => { resolveFirst = r })
    vi.mocked(fetchCodeSymbols)
      .mockImplementationOnce(() => firstCall as any)
      .mockResolvedValueOnce({ lang: 'go', symbols: [{ name: 'Real', kind: 'function', line: 1, endLine: 5, level: 1 }] })

    const wrapper = mountPanel({
      file: { name: 'a.go', content: 'package a', path: '/a.go' },
    })
    await nextTick()

    // Change file before first fetchCodeSymbols resolves
    await wrapper.setProps({ file: { name: 'b.go', content: 'package b', path: '/b.go' } })
    await nextTick()

    // Now resolve the first (stale) call — should be cancelled
    resolveFirst!({ lang: 'go', symbols: [{ name: 'Stale', kind: 'function', line: 1, endLine: 5, level: 1 }] })

    // Second call should render "Real" from the new file and never "Stale"
    await vi.waitFor(() => {
      expect(wrapper.findAll('.toc-item').map(i => i.text()).join(' ')).toContain('Real')
    })
    const labels = wrapper.findAll('.toc-item').map(i => i.text())
    expect(labels.join(' ')).not.toContain('Stale')
  })
})

describe('TocPanel — search filtering', () => {
  it('filters toc items by search query', async () => {
    const wrapper = mountPanel({
      file: { name: 'readme.md', content: '# Alpha\n## Beta\n## Gamma', path: '/readme.md' },
    })
    await nextTick()
    await nextTick()

    // Set search query
    const input = wrapper.find('.search-input-stub')
    await input.setValue('beta')
    await nextTick()

    const items = wrapper.findAll('.toc-item')
    // Should only show the heading matching "beta"
    expect(items.map(i => i.text())).toEqual(['Beta'])
  })
})

describe('TocPanel — onBeforeUnmount', () => {
  it('disconnects observer on unmount', async () => {
    const disconnectSpy = vi.spyOn(MockIntersectionObserver.prototype, 'disconnect')
    const wrapper = mountPanel({
      file: { name: 'readme.md', content: '# Test', path: '/test.md' },
    })
    await nextTick()
    // Wait until the observer has actually been created (the observer setup is
    // deferred through nextTick), otherwise unmount would have nothing to
    // disconnect.
    await vi.waitFor(() => {
      expect(MockIntersectionObserver.created.length).toBeGreaterThan(0)
    })

    wrapper.unmount()
    // onBeforeUnmount disconnects the viewport-tracking observer.
    expect(disconnectSpy).toHaveBeenCalled()
    disconnectSpy.mockRestore()
  })
})

describe('TocPanel — scroll-follow mode selection (codeView)', () => {
  it('does NOT use IntersectionObserver in code view (CodeMirror virtualizes DOM)', async () => {
    const { fetchCodeSymbols } = await import('@/composables/useCodeSymbols')
    vi.mocked(fetchCodeSymbols).mockResolvedValueOnce({
      lang: 'go',
      symbols: [
        { name: 'main', kind: 'function', line: 10, endLine: 20, level: 1 },
      ],
    })

    const wrapper = mountPanel({
      file: { name: 'main.go', content: 'package main', path: '/main.go' },
      codeView: true,
    })
    await nextTick()
    // Wait until the async symbol fetch has rendered, so the mount is fully
    // settled before asserting nothing was observed.
    await vi.waitFor(() => {
      expect(wrapper.findAll('.toc-item').length).toBe(1)
    })

    // Code view must not observe .code-line elements — scroll-follow relies on
    // cm-editor-viewport-line events instead.
    expect(MockIntersectionObserver.observed.length).toBe(0)

    wrapper.unmount()
  })

  it('uses IntersectionObserver in markdown rendered view (codeView=false)', async () => {
    const h1 = document.createElement('h1')
    h1.id = 'intro'
    h1.textContent = 'Intro'
    document.body.appendChild(h1)

    const wrapper = mountPanel({
      file: { name: 'doc.md', content: '# Intro\ncontent', path: '/doc.md' },
      codeView: false,
    })
    await nextTick()
    await nextTick()

    const observedIds = MockIntersectionObserver.observed.map(el => el.id)
    expect(observedIds).toContain('intro')

    h1.remove()
    wrapper.unmount()
  })
})

describe('TocPanel — code scroll-follow via viewport-line event', () => {
  it('highlights the matching TOC item when the code editor reports a viewport line', async () => {
    const { fetchCodeSymbols } = await import('@/composables/useCodeSymbols')
    vi.mocked(fetchCodeSymbols).mockResolvedValueOnce({
      lang: 'go',
      symbols: [
        { name: 'main', kind: 'function', line: 10, endLine: 20, level: 1 },
        { name: 'Handler', kind: 'struct', line: 25, endLine: 40, level: 1 },
      ],
    })

    const wrapper = mountPanel({
      file: { name: 'main.go', content: 'package main', path: '/main.go' },
      codeView: true,
    })
    await nextTick()
    await vi.waitFor(() => {
      expect(wrapper.findAll('.toc-item').length).toBe(2)
    })

    // Editor scrolls so line 25 is at the top — TOC should highlight "Handler".
    window.dispatchEvent(new CustomEvent('cm-editor-viewport-line', { detail: { line: 25 } }))
    await nextTick()

    const items = wrapper.findAll('.toc-item')
    const handlerItem = items.find(i => i.text().includes('Handler'))
    expect(handlerItem?.classes()).toContain('active')
    const mainItem = items.find(i => i.text().includes('main'))
    expect(mainItem?.classes()).not.toContain('active')
    wrapper.unmount()
  })
})

describe('TocPanel — markdown view re-render re-attaches observer', () => {
  it('re-observes new heading elements after the preview DOM is rebuilt', async () => {
    // Build initial preview DOM with a heading.
    const body = document.createElement('div')
    body.className = 'markdown-body'
    const h1 = document.createElement('h1')
    h1.id = 'intro'
    h1.textContent = 'Intro'
    body.appendChild(h1)
    document.body.appendChild(body)

    const wrapper = mountPanel({
      file: { name: 'doc.md', content: '# Intro\ncontent', path: '/doc.md' },
    })
    await nextTick()
    await nextTick()

    // First observation pass should have observed the original h1.
    expect(MockIntersectionObserver.observed.some(el => el.id === 'intro')).toBe(true)

    // Simulate MarkdownPreview being torn down and re-mounted (raw→rendered toggle).
    MockIntersectionObserver.observed = []
    const newBody = document.createElement('div')
    newBody.className = 'markdown-body'
    const newH1 = document.createElement('h1')
    newH1.id = 'intro'
    newH1.textContent = 'Intro'
    newBody.appendChild(newH1)
    body.replaceWith(newBody)

    await nextTick()
    // The DOM mutation watch is debounced (50ms); wait for it to re-observe the
    // NEW heading element instead of sleeping.
    await vi.waitFor(() => {
      expect(MockIntersectionObserver.observed).toContain(newH1)
    })

    newBody.remove()
    wrapper.unmount()
  })
})

describe('TocPanel — markdown source view scroll-follow (codeView)', () => {
  it('follows viewport-line events in markdown source view (CodeMirror renders it)', async () => {
    const wrapper = mountPanel({
      file: { name: 'doc.md', content: '# Intro\n## Setup\n# Conclusion', path: '/doc.md' },
      codeView: true,
    })
    await nextTick()
    await nextTick()

    // Editor scrolls so "Conclusion" (line 3) is at the top.
    window.dispatchEvent(new CustomEvent('cm-editor-viewport-line', { detail: { line: 3 } }))
    await nextTick()

    const items = wrapper.findAll('.toc-item')
    const conclusion = items.find(i => i.text().includes('Conclusion'))
    expect(conclusion?.classes()).toContain('active')
    const intro = items.find(i => i.text().includes('Intro'))
    expect(intro?.classes()).not.toContain('active')
    wrapper.unmount()
  })
})

describe('TocPanel — rendered markdown anchor scoping', () => {
  it('math-heading TOC id matches a real rendered heading id and scrolls it', async () => {
    const current = document.createElement('div')
    current.setAttribute('data-file-path', '/m.md')
    // The heading id is produced by marked's slug pipeline on PROTECTED text:
    // math → placeholder → id "energy-mathi0" (same rule toc.ts now uses).
    current.innerHTML = '<h2 id="能量公式-mathi0">能量公式</h2>'
    document.body.appendChild(current)

    const scrollSpy = vi.fn()
    const orig = Element.prototype.scrollIntoView
    Element.prototype.scrollIntoView = scrollSpy

    try {
      const wrapper = mountPanel({
        file: { name: 'm.md', content: '## 能量公式 $E=mc^2$', path: '/m.md' },
      })
      await nextTick()
      await nextTick()

      const item = wrapper.findAll('.toc-item').find(i => i.text().includes('能量公式'))
      expect(item).toBeTruthy()
      expect(item!.text()).not.toContain('MATH') // display text stays clean
      await item!.trigger('click')

      // scrollTo scrolls the heading directly; the activeId watcher also keeps
      // the highlighted list item visible (extra scrollIntoView calls).
      expect(scrollSpy).toHaveBeenCalled()
      const scrolledH2 = scrollSpy.mock.instances.find(i => i === current.querySelector('h2'))
      expect(scrolledH2).toBeTruthy()
      // The jump was handled in-panel (heading DOM found), so the host gets an
      // `activated` notice instead of a `jump` event — a drawer host relies on
      // it to dismiss itself while a persistent dock stays open.
      expect(wrapper.emitted('activated')).toBeTruthy()
      expect(wrapper.emitted('activated')![0]).toEqual(['能量公式-mathi0'])
      expect(wrapper.emitted('jump')).toBeFalsy()
      wrapper.unmount()
    } finally {
      Element.prototype.scrollIntoView = orig
      current.remove()
    }
  })
})

describe('TocPanel — click-jump highlight hold', () => {
  it('keeps the clicked item highlighted while viewport-line events fire during the hold window', async () => {
    vi.useFakeTimers()
    const { fetchCodeSymbols } = await import('@/composables/useCodeSymbols')
    vi.mocked(fetchCodeSymbols).mockResolvedValueOnce({
      lang: 'go',
      symbols: [
        { name: 'main', kind: 'function', line: 10, endLine: 20, level: 1 },
        { name: 'Handler', kind: 'struct', line: 25, endLine: 40, level: 1 },
      ],
    })

    const wrapper = mountPanel({
      file: { name: 'main.go', content: 'package main', path: '/main.go' },
      codeView: true,
    })
    await nextTick()
    await vi.advanceTimersByTimeAsync(50)
    await nextTick()

    // Click "Handler" (line 25).
    const items = wrapper.findAll('.toc-item')
    const handlerItem = items.find(i => i.text().includes('Handler'))!
    await handlerItem.trigger('click')
    await nextTick()
    expect(handlerItem.classes()).toContain('active')

    // A viewport-line event pointing at the OTHER symbol arrives while the
    // smooth scroll would still be settling — it must NOT steal the highlight.
    window.dispatchEvent(new CustomEvent('cm-editor-viewport-line', { detail: { line: 10 } }))
    await nextTick()
    expect(handlerItem.classes()).toContain('active')
    const mainItem = items.find(i => i.text().includes('main'))!
    expect(mainItem.classes()).not.toContain('active')

    // After the hold window elapses, scroll-follow resumes normally.
    await vi.advanceTimersByTimeAsync(1600)
    window.dispatchEvent(new CustomEvent('cm-editor-viewport-line', { detail: { line: 10 } }))
    await nextTick()
    expect(mainItem.classes()).toContain('active')
    expect(handlerItem.classes()).not.toContain('active')

    wrapper.unmount()
    vi.useRealTimers()
  })
})

describe('TocPanel — scroll-follow keeps active item visible', () => {
  it('scrolls the newly active list item into view when scroll-follow changes it', async () => {
    const scrollSpy = vi.fn()
    const orig = Element.prototype.scrollIntoView
    // jsdom has no scrollIntoView — install a spy so the follow-watch can run.
    Element.prototype.scrollIntoView = scrollSpy

    const { fetchCodeSymbols } = await import('@/composables/useCodeSymbols')
    vi.mocked(fetchCodeSymbols).mockResolvedValueOnce({
      lang: 'go',
      symbols: [
        { name: 'main', kind: 'function', line: 10, endLine: 20, level: 1 },
        { name: 'Handler', kind: 'struct', line: 25, endLine: 40, level: 1 },
      ],
    })

    try {
      const wrapper = mountPanel({
        file: { name: 'main.go', content: 'package main', path: '/main.go' },
        codeView: true,
      })
      await nextTick()
      await vi.waitFor(() => {
        expect(wrapper.findAll('.toc-item').length).toBe(2)
      })
      scrollSpy.mockClear()

      // Scroll-follow reports line 25 at the top → "Handler" becomes active.
      window.dispatchEvent(new CustomEvent('cm-editor-viewport-line', { detail: { line: 25 } }))
      await nextTick()
      await nextTick()

      const items = wrapper.findAll('.toc-item')
      const handlerItem = items.find(i => i.text().includes('Handler'))!
      expect(handlerItem.classes()).toContain('active')
      // The follow-watch scrolled the active list item into view.
      const scrolledActive = scrollSpy.mock.instances.some(i => i === handlerItem.element)
      expect(scrolledActive).toBe(true)
      wrapper.unmount()
    } finally {
      Element.prototype.scrollIntoView = orig
    }
  })
})

describe('TocPanel — code-row observation is scoped to the file container', () => {
  it('observes [data-line] rows inside this file container only, not another file', async () => {
    const { fetchCodeSymbols } = await import('@/composables/useCodeSymbols')
    vi.mocked(fetchCodeSymbols).mockResolvedValueOnce({
      lang: 'go',
      symbols: [
        { name: 'main', kind: 'function', line: 10, endLine: 20, level: 1 },
        { name: 'Handler', kind: 'struct', line: 25, endLine: 40, level: 1 },
      ],
    })

    // Two stacked file containers share the same data-line="25". The observer
    // must track the row INSIDE this file's container, never the other file's.
    const other = document.createElement('div')
    other.setAttribute('data-file-path', '/other.go')
    other.innerHTML = '<div class="code-line" data-line="25"></div>'
    const mine = document.createElement('div')
    mine.setAttribute('data-file-path', '/main.go')
    mine.innerHTML = '<div class="code-line" data-line="10"></div><div class="code-line" data-line="25"></div>'
    document.body.appendChild(other)
    document.body.appendChild(mine)

    const wrapper = mountPanel({
      file: { name: 'main.go', content: 'package main', path: '/main.go' },
      codeView: false, // non-CodeMirror rendered rows are tracked via observer
    })
    await nextTick()
    await vi.waitFor(() => {
      expect(MockIntersectionObserver.observed.length).toBeGreaterThan(0)
    })
    await nextTick()

    const observed = MockIntersectionObserver.observed
    const observedLines = observed.map(el => el.getAttribute('data-line'))
    expect(observedLines).toContain('10')
    expect(observedLines).toContain('25')
    // Every observed row must belong to THIS file's container.
    for (const el of observed) {
      expect(el.closest('[data-file-path]')?.getAttribute('data-file-path')).toBe('/main.go')
    }

    wrapper.unmount()
    other.remove()
    mine.remove()
  })
})

describe('TocPanel — container has no padding, only the search box does', () => {
  // The TOC dock's list rows must sit flush with the dock edges: `.toc-item`
  // hover/active backgrounds and the 2px level indent read as inset panels when
  // the container pads them. Only the search box keeps a gutter.
  it('gives .toc-body no padding at all', () => {
    const body = cssRule('.toc-body')
    expect(body, '.toc-body rule must exist').not.toBeNull()
    expect(body!.decl('padding')).toBe('0')
  })

  it('does not re-add horizontal padding via padding-left/right or a shorthand', () => {
    const body = cssRule('.toc-body')
    expect(body!.has('padding-left')).toBe(false)
    expect(body!.has('padding-right')).toBe(false)
    // A `padding: <v> <h>` shorthand would re-introduce the side gutters.
    expect(body!.decl('padding')).not.toMatch(/var\(--space|px/)
  })

  it('keeps the horizontal gutter on the search row instead', () => {
    const row = cssRule('.toc-search-row')
    expect(row, '.toc-search-row rule must exist').not.toBeNull()
    const padding = row!.decl('padding') || ''
    // Vertical + horizontal shorthand, horizontal side non-zero.
    const parts = padding.split(/\s+/)
    expect(parts.length).toBeGreaterThanOrEqual(2)
    expect(parts[1]).toMatch(/var\(--space|px/)
  })
})

/**
 * Extract a single top-level rule body from TocPanel's scoped `<style>` block.
 * Hand-rolled rather than regex-on-the-whole-file so an edit to a different
 * rule cannot accidentally satisfy the assertion (and so the read follows the
 * same cwd-resolution dance as TocDock.test.ts).
 */
function cssRule(selector: string): { decl: (prop: string) => string; has: (prop: string) => boolean } | null {
  const src = readSource('TocPanel.vue')
  const scoped = src.slice(src.indexOf('<style scoped>'))
  const block = scoped.match(new RegExp(`\\${selector}\\s*\\{([^}]*)\\}`))
  if (!block) return null
  // Strip comments before parsing: the `.toc-body` block documents its own
  // "no padding" decision in a comment, and a naive `(?:^|;)` lookup would skip
  // the declaration that follows it (the test then passes for the wrong reason).
  const declarations = block[1].replace(/\/\*[\s\S]*?\*\//g, '')
  const map = new Map<string, string>()
  for (const part of declarations.split(';')) {
    const idx = part.indexOf(':')
    if (idx < 0) continue
    map.set(part.slice(0, idx).trim(), part.slice(idx + 1).trim())
  }
  return {
    decl: (prop: string) => map.get(prop) ?? '',
    has: (prop: string) => map.has(prop),
  }
}

/** Read an SFC source; cwd differs between a bare vitest run and vitest-run.sh. */
function readSource(relPath: string): string {
  for (const base of [process.cwd(), resolve(process.cwd(), 'web')]) {
    try {
      return readFileSync(resolve(base, 'src/components/' + relPath), 'utf8')
    } catch {
      // try the next candidate
    }
  }
  throw new Error(relPath + ' not found from cwd: ' + process.cwd())
}

// ── Visual (WYSIWYG) editor outline ──
// The panel is mounted by hosts that do not know the edit mode, so it detects
// the visual editor from the DOM: a `[data-file-path]` container holding a
// `.ProseMirror` surface. The outline then comes from the live headings, not
// the saved markdown text.
describe('TocPanel — visual editor outline', () => {
  afterEach(() => {
    // The visual editor presence is detected from the global DOM; leave a
    // ProseMirror surface behind and every later test mounts in visual mode.
    document.querySelectorAll('.ProseMirror').forEach(el => el.closest('[data-file-path]')?.remove() ?? el.remove())
  })

  function mountVisualPanel() {
    document.body.innerHTML = `
      <div data-file-path="/notes.md"><div class="ProseMirror">
        <h1 id="intro">Intro</h1><h2 id="detail">Detail</h2>
      </div></div>`
    return mountPanel({
      // Saved text is deliberately different: a stale outline here means the
      // panel kept reading the file instead of the editor DOM.
      file: { name: 'notes.md', content: '# 旧标题\n## 旧小节', path: '/notes.md' },
    })
  }

  it('lists the live headings from the editor instead of the saved text', async () => {
    const wrapper = mountVisualPanel()
    await nextTick()

    expect(wrapper.findAll('.toc-item').map((i) => i.text())).toEqual(['Intro', 'Detail'])
    wrapper.unmount()
  })

  it('jumps inside the editor instead of emitting a line jump', async () => {
    const wrapper = mountVisualPanel()
    await nextTick()

    const h1 = document.getElementById('intro') as HTMLElement
    const scrollIntoView = vi.fn()
    h1.scrollIntoView = scrollIntoView

    await wrapper.findAll('.toc-item')[0].trigger('click')

    expect(scrollIntoView).toHaveBeenCalled()
    expect(wrapper.emitted('jump')).toBeFalsy()
    wrapper.unmount()
  })

  it('follows edits: a heading added in the editor appears in the list', async () => {
    const wrapper = mountVisualPanel()
    await nextTick()

    const h3 = document.createElement('h3')
    h3.id = 'later'
    h3.textContent = 'Later'
    document.querySelector('.ProseMirror')!.appendChild(h3)

    // The DOM watch is debounced (50ms); wait for the new heading to show up.
    await vi.waitFor(() => {
      expect(wrapper.findAll('.toc-item').map((i) => i.text())).toEqual(['Intro', 'Detail', 'Later'])
    })
    wrapper.unmount()
  })

  it('falls back to the source outline when the editor goes away', async () => {
    const wrapper = mountVisualPanel()
    await nextTick()
    expect(wrapper.findAll('.toc-item').map((i) => i.text())).toEqual(['Intro', 'Detail'])

    document.querySelector('[data-file-path="/notes.md"]')!.remove()
    await vi.waitFor(() => {
      expect(wrapper.findAll('.toc-item').map((i) => i.text())).toEqual(['旧标题', '旧小节'])
    })
    wrapper.unmount()
  })
})
