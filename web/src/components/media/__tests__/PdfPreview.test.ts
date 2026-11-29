import { describe, expect, it, vi, beforeEach, afterEach } from 'vitest'
import { mount, flushPromises } from '@vue/test-utils'
import { createI18n } from 'vue-i18n'
import PdfPreview from '../PdfPreview.vue'
import en from '@/i18n/locales/en'
import zh from '@/i18n/locales/zh'

const i18n = createI18n({ legacy: false, locale: 'en', messages: { en, zh } })

// Mock useAppMode
vi.mock('@/composables/useAppMode.ts', () => ({
  useAppMode: () => ({ isAppMode: { value: false }, isDesktopApp: { value: false } }),
}))

// Mock download utils
vi.mock('@/utils/download.ts', () => ({
  buildLocalFileUrl: (path: string, opts?: any) => `/api/fs/raw/${path}?download=1`,
  downloadFileByPath: vi.fn(),
}))

// Mock pdfjs-dist. getDocument's return value is set per-test so existing
// tests (which never resolve a document) keep failing over to the error path.
// TextLayer is emulated with real DOM: one absolutely-positioned span per text
// item, which is what makes the text selectable/searchable in production.
vi.mock('pdfjs-dist/legacy/build/pdf.mjs', () => ({
  GlobalWorkerOptions: {},
  getDocument: vi.fn(),
  TextLayer: class {
    textContentSource: any
    container: HTMLElement
    constructor({ textContentSource, container }: any) {
      this.textContentSource = textContentSource
      this.container = container
    }
    async render() {
      const content = await this.textContentSource
      for (const item of content.items) {
        if (!item.str) continue
        const span = document.createElement('span')
        span.textContent = item.str
        this.container.append(span)
      }
    }
    cancel() {}
  },
}))

vi.mock('pdfjs-dist/legacy/build/pdf.worker.min.mjs?url', () => ({
  default: 'mock-worker-url',
}))

// jsdom has no IntersectionObserver and no canvas 2d context. Stub both so the
// render pipeline (loadPdf -> fitWidth -> observer setup -> renderPage) can run.
const ctxStub = { setTransform: vi.fn(), scale: vi.fn(), translate: vi.fn() }
let originalIO: typeof IntersectionObserver | undefined

beforeEach(() => {
  originalIO = globalThis.IntersectionObserver
  globalThis.IntersectionObserver = class {
    observe() {}
    unobserve() {}
    disconnect() {}
  } as unknown as typeof IntersectionObserver
  HTMLCanvasElement.prototype.getContext = vi.fn(() => ctxStub as any) as any
  // jsdom has no scrollIntoView; the find bar centers the active match with it.
  Element.prototype.scrollIntoView = vi.fn()
})

afterEach(() => {
  if (originalIO === undefined) delete (globalThis as any).IntersectionObserver
  else globalThis.IntersectionObserver = originalIO
  vi.restoreAllMocks()
})

const stubs = {
  ChevronLeft: true,
  ChevronRight: true,
  ZoomIn: true,
  ZoomOut: true,
  Download: true,
  Loader: true,
  FileX: true,
  MoveHorizontal: true,
}

describe('PdfPreview', () => {
  function mountPdf(props = {}) {
    return mount(PdfPreview, {
      props: {
        file: { name: 'doc.pdf', path: 'doc.pdf' },
        ...props,
      },
      global: { stubs, plugins: [i18n] },
    })
  }

  it('renders the PDF container', () => {
    const wrapper = mountPdf()
    expect(wrapper.find('.pdf-preview-container').exists()).toBe(true)
  })

  // Note: toolbar (.pdf-toolbar), page info (.pdf-page-info), and zoom label
  // (.pdf-zoom-label) were removed in a UI redesign. These elements no longer
  // exist in PdfPreview.vue.

  it('shows loading overlay initially', () => {
    const wrapper = mountPdf()
    expect(wrapper.find('.pdf-loading-overlay').exists()).toBe(true)
  })

  it('allows native wheel scroll and only prevents default on ctrl+wheel zoom', async () => {
    const wrapper = mountPdf()
    await flushPromises()
    const scrollEl = wrapper.find('.pdf-pages-scroll')

    const plain = new WheelEvent('wheel', { deltaY: 100, bubbles: true, cancelable: true })
    scrollEl.element.dispatchEvent(plain)
    // Plain wheel must scroll the container natively (not be swallowed).
    expect(plain.defaultPrevented).toBe(false)

    const ctrl = new WheelEvent('wheel', { deltaY: 100, bubbles: true, cancelable: true, ctrlKey: true })
    scrollEl.element.dispatchEvent(ctrl)
    // Ctrl+wheel zooms the PDF instead of the page, so it must preventDefault.
    expect(ctrl.defaultPrevented).toBe(true)
  })

  it('exposes outline ref', () => {
    const wrapper = mountPdf()
    const vm = wrapper.vm as any
    expect(vm.outline).toBeDefined()
  })

  it('exposes scrollToPage method', () => {
    const wrapper = mountPdf()
    const vm = wrapper.vm as any
    expect(typeof vm.scrollToPage).toBe('function')
  })

  it('cancels the in-flight render of a page when it is re-rendered (no concurrent draws)', async () => {
    const tasks: Array<{ cancel: () => void; promise: Promise<void> }> = []
    const fakePage = {
      getViewport: vi.fn(() => ({ width: 100, height: 100 })),
      render: vi.fn(() => {
        let rejectFn: (e?: unknown) => void = () => {}
        const promise = new Promise<void>((_, rej) => { rejectFn = rej })
        const task = {
          cancel: vi.fn(() => rejectFn(new Error('cancelled'))),
          promise,
        }
        tasks.push(task as any)
        return task
      }),
    }
    const fakeDoc = {
      numPages: 1,
      getPage: vi.fn(async () => fakePage),
      getOutline: vi.fn(async () => null),
      destroy: vi.fn(),
    }

    const pdfjs = await import('pdfjs-dist/legacy/build/pdf.mjs')
    ;(pdfjs.getDocument as any).mockReturnValue({ promise: Promise.resolve(fakeDoc) })

    const wrapper = mountPdf()
    await flushPromises()

    const vm = wrapper.vm as any
    const beforeFirst = tasks.length
    // First render starts an in-flight task that never resolves on its own.
    const p1 = vm.renderPage(1, true)
    await flushPromises()
    expect(tasks).toHaveLength(beforeFirst + 1)
    const inFlight = tasks[tasks.length - 1]

    // A concurrent re-render of the same page must cancel the in-flight one.
    const p2 = vm.renderPage(1, true)
    await flushPromises()
    expect(inFlight.cancel).toHaveBeenCalledTimes(1)

    // Settle all pending renders so the test doesn't leak async work.
    for (const t of tasks) t.cancel()
    await Promise.all([p1, p2].filter(Boolean))
  })

  it('assigns globally unique ids across sibling outline branches (no duplicate pdf-toc-N)', async () => {
    // Regression: flattenOutline used a per-call local array, so sibling
    // branches each restarted the counter at 0 — child bookmarks of different
    // top-level items shared ids, and two TOC entries would highlight together.
    const fakePage = {
      getViewport: vi.fn(() => ({ width: 100, height: 100 })),
      render: vi.fn(() => ({ promise: Promise.resolve(), cancel: vi.fn() })),
    }
    const fakeDoc = {
      numPages: 3,
      getPage: vi.fn(async () => fakePage),
      getOutline: vi.fn(async () => [
        { title: 'A', dest: [{ page: 1 }], items: [
          { title: 'A1', dest: [{ page: 1 }] },
          { title: 'A2', dest: [{ page: 2 }] },
        ] },
        { title: 'B', dest: [{ page: 3 }], items: [
          { title: 'B1', dest: [{ page: 3 }] },
        ] },
      ]),
      getPageIndex: vi.fn(async () => 0),
      destroy: vi.fn(),
    }

    const pdfjs = await import('pdfjs-dist/legacy/build/pdf.mjs')
    ;(pdfjs.getDocument as any).mockReturnValue({ promise: Promise.resolve(fakeDoc) })

    const wrapper = mountPdf()
    await flushPromises()

    const vm = wrapper.vm as any
    const flat = vm.outline
    expect(flat.length).toBe(5)
    const ids = flat.map((i: { id: string }) => i.id)
    expect(new Set(ids).size).toBe(ids.length)
    // Depth order is preserved: A, A1, A2, B, B1 → B's child comes after A2.
    expect(flat[3].text).toBe('B')
    expect(flat[4].text).toBe('B1')
  })

  // Zoom label removed with toolbar redesign

  /** A pdf.js page fake whose text is `pageTexts[pageNum - 1]`. */
  function makePage(pageTexts: string[][]) {
    return (pageNum: number) => ({
      getViewport: vi.fn(() => ({ width: 100, height: 100 })),
      render: vi.fn(() => ({ promise: Promise.resolve(), cancel: vi.fn() })),
      getTextContent: vi.fn(async () => ({
        items: (pageTexts[pageNum - 1] || []).map((str) => ({ str })),
      })),
      streamTextContent: vi.fn(async () => ({
        items: (pageTexts[pageNum - 1] || []).map((str) => ({ str })),
      })),
    })
  }

  async function mountWithPages(pageTexts: string[][], props = {}) {
    const page = makePage(pageTexts)
    const fakeDoc = {
      numPages: pageTexts.length,
      getPage: vi.fn(async (n: number) => page(n)),
      getOutline: vi.fn(async () => null),
      destroy: vi.fn(),
    }
    const pdfjs = await import('pdfjs-dist/legacy/build/pdf.mjs')
    ;(pdfjs.getDocument as any).mockReturnValue({ promise: Promise.resolve(fakeDoc) })
    const wrapper = mountPdf(props)
    await flushPromises()
    return wrapper
  }

  it('overlays a selectable text layer carrying the quote identity', async () => {
    const wrapper = await mountWithPages([['Hello world']])
    await (wrapper.vm as any).renderPage(1, true)
    await flushPromises()

    const layer = wrapper.find('.pdf-text-layer')
    expect(layer.exists()).toBe(true)
    // `data-quotable` is what lets the quote bar surface on a selection; the
    // path is what the quote card needs to reopen the file.
    expect(layer.attributes('data-quotable')).toBeDefined()
    expect(layer.attributes('data-file-path')).toBe('doc.pdf')
    expect(layer.text()).toContain('Hello world')
  })

  it('counts matches across every page and moves the active mark between pages', async () => {
    const wrapper = await mountWithPages([['Alpha beta'], ['beta gamma'], ['nothing here']], { searchOpen: true })

    await wrapper.find('input[name="search"]').setValue('beta')
    await flushPromises()
    // The count comes from the per-page text index, so it covers the whole
    // document even when a page is not on screen.
    expect(wrapper.find('.cm-search-match-info').text()).toBe('1/2')

    const layers = wrapper.findAll('.pdf-text-layer')
    expect(layers[0].findAll('mark.md-search-match')).toHaveLength(1)
    expect(layers[1].findAll('mark.md-search-match')).toHaveLength(1)
    expect(layers[2].findAll('mark.md-search-match')).toHaveLength(0)
    expect(layers[0].find('mark').classes()).toContain('md-search-match-active')
    expect(layers[1].find('mark').classes()).not.toContain('md-search-match-active')

    // Next match lives on page 2: the active mark moves with the counter.
    const vm = wrapper.vm as any
    vm.goNextMatch()
    await flushPromises()
    expect(wrapper.find('.cm-search-match-info').text()).toBe('2/2')
    const after = wrapper.findAll('.pdf-text-layer')
    expect(after[0].find('mark').classes()).not.toContain('md-search-match-active')
    expect(after[1].find('mark').classes()).toContain('md-search-match-active')
  })
})
