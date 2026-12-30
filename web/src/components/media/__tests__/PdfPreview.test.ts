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
      getViewport: vi.fn(() => ({ width: 100, height: 100, scale: 1 })),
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

  it('refits the page width when the preview container is resized', async () => {
    const originalRO = globalThis.ResizeObserver
    let roCallback: (() => void) | null = null
    globalThis.ResizeObserver = class {
      constructor(cb: () => void) { roCallback = cb }
      observe() {}
      unobserve() {}
      disconnect() {}
    } as unknown as typeof ResizeObserver
    try {
      const pdfjs = await import('pdfjs-dist/legacy/build/pdf.mjs')
      const fakeDoc = {
        numPages: 1,
        getPage: vi.fn(async () => ({
          getViewport: vi.fn(() => ({ width: 100, height: 100, scale: 1 })),
          render: vi.fn(() => ({ promise: Promise.resolve(), cancel: vi.fn() })),
          getTextContent: vi.fn(async () => ({ items: [] })),
          streamTextContent: vi.fn(async () => ({ items: [] })),
        })),
        getOutline: vi.fn(async () => null),
        destroy: vi.fn(),
      }
      ;(pdfjs.getDocument as any).mockReturnValue({ promise: Promise.resolve(fakeDoc) })
      const wrapper = mountPdf()
      const scroller = wrapper.find('.pdf-pages-scroll').element
      let width = 200
      Object.defineProperty(scroller, 'clientWidth', { configurable: true, get: () => width })
      await flushPromises()
      await (wrapper.vm as any).fitWidth()
      await flushPromises()

      const page = wrapper.find('[data-page="1"]').element as HTMLElement
      expect(page.style.width).toBe('200px')

      // Split-pane drag shrinks the preview column: the page must follow it.
      width = 50
      roCallback!()
      await flushPromises()
      expect(page.style.width).toBe('50px')

      // Height-only resize keeps the zoom untouched.
      roCallback!()
      await flushPromises()
      expect(page.style.width).toBe('50px')
      wrapper.unmount()
    } finally {
      if (originalRO === undefined) delete (globalThis as any).ResizeObserver
      else globalThis.ResizeObserver = originalRO
    }
  })


  /**
   * highlightBlock 以前用 hlEl.scrollIntoView：它会滚所有可滚动祖先，译文栏
   * 打开后 .pdf-trans-panel / .pdf-trans-split 也在链上，点一条译文就把译文栏
   * 本身滚走。现在只滚 PDF 自己的 .pdf-pages-scroll。
   */
  it('highlights a block without scrollIntoView (so the translation rail is not scrolled away)', async () => {
    const wrapper = await mountWithPages([['Hello']])
    const vm = wrapper.vm as any
    const scroller = wrapper.find('.pdf-pages-scroll').element as HTMLElement
    Object.defineProperty(scroller, 'clientHeight', { configurable: true, value: 400 })
    Object.defineProperty(scroller, 'scrollHeight', { configurable: true, value: 2000 })
    const scrollSpy = Element.prototype.scrollIntoView as ReturnType<typeof vi.fn>
    scrollSpy.mockClear()

    vm.highlightBlock({ page: 1, x: 10, x2: 50, y: 60, y2: 80 })
    await flushPromises()
    expect(scrollSpy).not.toHaveBeenCalled()
    // The returned element is the highlight; the page wrapper is inside the
    // same scroller, so only scrollTop arithmetic runs.
    expect(wrapper.find('.pdf-hl').exists()).toBe(true)
  })

  it('scrollToPage moves only the PDF scroller, not ancestors', async () => {
    const wrapper = await mountWithPages([['One'], ['Two']])
    const vm = wrapper.vm as any
    const scroller = wrapper.find('.pdf-pages-scroll').element as HTMLElement
    Object.defineProperty(scroller, 'clientHeight', { configurable: true, value: 400 })
    Object.defineProperty(scroller, 'scrollHeight', { configurable: true, value: 2000 })
    const scrollSpy = Element.prototype.scrollIntoView as ReturnType<typeof vi.fn>
    scrollSpy.mockClear()

    vm.scrollToPage(2)
    expect(scrollSpy).not.toHaveBeenCalled()
  })

  /**
   * /Rotate 90/270 的页：后端块坐标是未旋转用户空间，pdf.js 的 viewport 是
   * 旋转后的显示尺寸。用无旋转宽高做分母会把 x/y 互换，高亮框跑到别处。
   */
  it('maps a block on a /Rotate 90 page through the rotation', async () => {
    const pdfjs = await import('pdfjs-dist/legacy/build/pdf.mjs')
    // 页面未旋转 200x100（宽x高）；/Rotate 90 后显示为 100x200。
    const rotatedPage = {
      getViewport: vi.fn(({ scale = 1, rotation = 90 }: { scale?: number; rotation?: number }) => {
        const swapped = rotation === 90 || rotation === 270
        return {
          width: (swapped ? 100 : 200) * scale,
          height: (swapped ? 200 : 100) * scale,
          scale,
          rotation,
        }
      }),
      render: vi.fn(() => ({ promise: Promise.resolve(), cancel: vi.fn() })),
      getTextContent: vi.fn(async () => ({ items: [] })),
      streamTextContent: vi.fn(async () => ({ items: [] })),
    }
    const fakeDoc = {
      numPages: 1,
      getPage: vi.fn(async () => rotatedPage),
      getOutline: vi.fn(async () => null),
      destroy: vi.fn(),
    }
    ;(pdfjs.getDocument as any).mockReturnValue({ promise: Promise.resolve(fakeDoc) })
    const wrapper = mountPdf()
    await flushPromises()
    const vm = wrapper.vm as any

    // 未旋转坐标：x∈[20,60]，y∈[10,40]（y 向上，页高 100）。
    vm.highlightBlock({ page: 1, x: 20, x2: 60, y: 10, y2: 40 })
    const hl = wrapper.find('.pdf-hl').element as HTMLElement
    // 旋转后显示 100x200：left = (H - y2)/W = 60/100 = 60%; width = (y2-y)/W = 30%;
    // top = (W - x2)/H = 140/200 = 70%; height = (x2-x)/H = 40/200 = 20%.
    expect(parseFloat(hl.style.left)).toBeCloseTo(60, 3)
    expect(parseFloat(hl.style.width)).toBeCloseTo(30, 3)
    expect(parseFloat(hl.style.top)).toBeCloseTo(70, 3)
    expect(parseFloat(hl.style.height)).toBeCloseTo(20, 3)
  })

  it('maps /Rotate 180 and 270 pages and leaves 0 as the plain formula', async () => {
    const wrapper = await mountWithPages([['Hello']])
    const vm = wrapper.vm as any
    const vp = { width: 200, height: 100 }
    const block = { x: 20, x2: 60, y: 10, y2: 40 }
    // rotation 0: left=10%, top=(100-40)/100=60%, width=20%, height=30%
    expect(vm.blockBoxPercent(block, vp, 0)).toEqual({ left: 10, top: 60, width: 20, height: 30 })
    // rotation 180: left=(200-60)/200=70%, top=(100-40)/100=60%, same size
    expect(vm.blockBoxPercent(block, vp, 180)).toEqual({ left: 70, top: 60, width: 20, height: 30 })
    // rotation 270 (page swapped to 100x200): left = y / W = 10%, top = x / H = 10%
    const vp270 = { width: 100, height: 200 }
    expect(vm.blockBoxPercent(block, vp270, 270)).toEqual({ left: 10, top: 10, width: 30, height: 20 })
  })
  it('anchors the translation highlight in page percentages so it follows zoom and resize', async () => {
    const wrapper = await mountWithPages([['Hello']])
    const vm = wrapper.vm as any
    vm.highlightBlock({ page: 1, x: 10, x2: 50, y: 60, y2: 80 })
    const hl = wrapper.find('.pdf-hl').element as HTMLElement
    expect(hl.style.left).toBe('10%')
    expect(hl.style.top).toBe('20%')
    expect(hl.style.width).toBe('40%')
    expect(hl.style.height).toBe('20%')

    // Zooming only changes the page box size; the box stays a fixed fraction
    // of the page, so its on-screen position follows the new layout.
    const scroller = wrapper.find('.pdf-pages-scroll').element
    scroller.dispatchEvent(new WheelEvent('wheel', {
      deltaY: -100, clientX: 20, clientY: 30, bubbles: true, cancelable: true, ctrlKey: true,
    }))
    await flushPromises()
    const after = wrapper.find('.pdf-hl').element as HTMLElement
    expect(after.style.left).toBe('10%')
    expect(after.style.top).toBe('20%')
    expect(after.style.width).toBe('40%')
    expect(after.style.height).toBe('20%')
  })

  /**
   * 在页面上点中的那一段，框和点译文画出来的是同一个（同位置、同样式），
   * 只是不再把页面滚到中间——用户刚点的就是那儿。
   */
  it('frames a block without scrolling the page when the click came from the page itself', async () => {
    const wrapper = await mountWithPages([['Hello']])
    const vm = wrapper.vm as any
    const scroller = wrapper.find('.pdf-pages-scroll').element as HTMLElement
    Object.defineProperty(scroller, 'clientHeight', { configurable: true, value: 400 })
    Object.defineProperty(scroller, 'scrollHeight', { configurable: true, value: 2000 })
    let scrolled = 0
    Object.defineProperty(scroller, 'scrollTop', {
      configurable: true,
      get: () => scrolled,
      set: (v: number) => { scrolled = v },
    })

    vm.highlightBlock({ page: 1, x: 10, x2: 50, y: 60, y2: 80 }, { scroll: false })
    const hl = wrapper.find('.pdf-hl').element as HTMLElement
    expect(hl.style.left).toBe('10%')
    expect(hl.style.top).toBe('20%')
    expect(hl.style.width).toBe('40%')
    expect(hl.style.height).toBe('20%')
    expect(scrolled).toBe(0)

    // 反向（点译文）时照旧滚到中间：给元素一个真值的盒子，jsdom 不做布局。
    const rect = (top: number) => ({
      top, left: 0, right: 400, bottom: top + 20, width: 400, height: 20, x: 0, y: 0,
      toJSON: () => ({}),
    }) as DOMRect
    scroller.getBoundingClientRect = () => rect(0)
    const origRect = Element.prototype.getBoundingClientRect
    Element.prototype.getBoundingClientRect = () => rect(1000)
    try {
      vm.highlightBlock({ page: 1, x: 10, x2: 50, y: 60, y2: 80 })
      expect(scrolled).toBeGreaterThan(0)
    } finally {
      Element.prototype.getBoundingClientRect = origRect
    }
  })

  /**
   * 反向联动：在页面某一段上单击 → 通知父组件（译文栏据此滚到对应译文段）。
   * 划词必须照旧：拖动过、或者页面上有选区时，都不算「点了一段」。
   */
  describe('clicking a paragraph on the page', () => {
    /** 页 1 上一段文字：y∈[60,80] 的页高 100 → 页面上 top 20%..40% */
    const BLOCKS = [{ id: 'p1-0', page: 1, text: 'Hello', x: 10, x2: 90, y: 60, y2: 80 }]

    async function mountWithBlocks() {
      const wrapper = await mountWithPages([['Hello']], { blocks: BLOCKS })
      const pageEl = wrapper.find('[data-page="1"]').element as HTMLElement
      // jsdom 没有布局：给页面一个真值的盒子，点击坐标才有意义。
      pageEl.getBoundingClientRect = () => ({
        left: 0, top: 0, right: 100, bottom: 100, width: 100, height: 100, x: 0, y: 0,
        toJSON: () => ({}),
      }) as DOMRect
      return wrapper
    }

    /** 在页面某处按一下再松开（click 带同样的坐标）。 */
    async function clickAt(wrapper: ReturnType<typeof mountPdf>, x: number, y: number) {
      const pageEl = wrapper.find('[data-page="1"]').element as HTMLElement
      pageEl.dispatchEvent(new MouseEvent('pointerdown', { bubbles: true, button: 0, clientX: x, clientY: y }))
      pageEl.dispatchEvent(new MouseEvent('click', { bubbles: true, clientX: x, clientY: y }))
      await flushPromises()
    }

    it('emits pick-block with the paragraph under the pointer', async () => {
      const wrapper = await mountWithBlocks()
      await clickAt(wrapper, 50, 30)
      const emitted = wrapper.emitted('pick-block')
      expect(emitted).toBeTruthy()
      expect(emitted![0][0]).toMatchObject({ id: 'p1-0', page: 1 })
    })

    it('does not emit when the click is in empty space on the page', async () => {
      const wrapper = await mountWithBlocks()
      // 页面底部（y=90%）离那一段很远
      await clickAt(wrapper, 50, 90)
      expect(wrapper.emitted('pick-block')).toBeFalsy()
    })

    it('does not emit when nothing was selected for translation (blocks empty)', async () => {
      const wrapper = await mountWithPages([['Hello']])
      const pageEl = wrapper.find('[data-page="1"]').element as HTMLElement
      pageEl.getBoundingClientRect = () => ({
        left: 0, top: 0, right: 100, bottom: 100, width: 100, height: 100, x: 0, y: 0,
        toJSON: () => ({}),
      }) as DOMRect
      await clickAt(wrapper, 50, 30)
      expect(wrapper.emitted('pick-block')).toBeFalsy()
    })

    it('does not emit when the pointer moved (that was a drag to select text)', async () => {
      const wrapper = await mountWithBlocks()
      const pageEl = wrapper.find('[data-page="1"]').element as HTMLElement
      pageEl.dispatchEvent(new MouseEvent('pointerdown', { bubbles: true, button: 0, clientX: 50, clientY: 30 }))
      pageEl.dispatchEvent(new MouseEvent('click', { bubbles: true, clientX: 80, clientY: 30 }))
      await flushPromises()
      expect(wrapper.emitted('pick-block')).toBeFalsy()
    })

    it('does not emit while text is selected (the click belongs to the selection)', async () => {
      const wrapper = await mountWithBlocks()
      const span = document.createElement('span')
      span.textContent = 'Hello'
      document.body.append(span)
      const range = document.createRange()
      range.selectNodeContents(span)
      const sel = window.getSelection()!
      sel.removeAllRanges()
      sel.addRange(range)
      try {
        await clickAt(wrapper, 50, 30)
        expect(wrapper.emitted('pick-block')).toBeFalsy()
      } finally {
        sel.removeAllRanges()
        span.remove()
      }
    })
  })
})

// ── Render budget: drag and pinch on touch hosts ─────────────────────────────
// Phones (Android, HarmonyOS) paint pages on the main thread at ~3x, so the
// preview must not redraw pages it already shows, must not re-layout on every
// pinch move, and must not keep every visited page's bitmap alive.
describe('PdfPreview render budget', () => {
  type RenderCall = { page: number; canvas: HTMLCanvasElement; transform: number[] }
  let renders: RenderCall[]
  let ioCallback: ((entries: Array<{ target: Element; isIntersecting: boolean }>) => void) | null
  let rafQueue: FrameRequestCallback[]
  let rejectDetail = false
  const contexts = new WeakMap<HTMLCanvasElement, any>()

  function contextFor(canvas: HTMLCanvasElement) {
    let ctx = contexts.get(canvas)
    if (!ctx) {
      ctx = { canvas, setTransform: vi.fn(), drawImage: vi.fn() }
      contexts.set(canvas, ctx)
    }
    return ctx
  }

  beforeEach(() => {
    renders = []
    ioCallback = null
    rafQueue = []
    rejectDetail = false
    globalThis.IntersectionObserver = class {
      constructor(cb: any) { ioCallback = cb }
      observe() {}
      unobserve() {}
      disconnect() {}
    } as unknown as typeof IntersectionObserver
    HTMLCanvasElement.prototype.getContext = vi.fn(function (this: HTMLCanvasElement) {
      return contextFor(this)
    }) as any
    vi.spyOn(window, 'requestAnimationFrame').mockImplementation((cb) => {
      rafQueue.push(cb)
      return rafQueue.length
    })
    vi.spyOn(window, 'cancelAnimationFrame').mockImplementation(() => {})
  })

  function flushFrames() {
    const queue = rafQueue
    rafQueue = []
    for (const cb of queue) cb(0)
  }

  async function mountDoc(numPages: number, size = 100, viewportWidth = 0, viewportHeight = 0) {
    const page = (n: number) => ({
      getViewport: vi.fn(({ scale }: { scale: number }) => ({ width: size * scale, height: size * scale })),
      render: vi.fn(({ canvasContext, transform }: any) => {
        renders.push({ page: n, canvas: canvasContext.canvas, transform })
        const fail = rejectDetail && transform[4] < 0
        return { promise: fail ? Promise.reject(new Error('Detail render failed')) : Promise.resolve(), cancel: vi.fn() }
      }),
      getTextContent: vi.fn(async () => ({ items: [] })),
      streamTextContent: vi.fn(async () => ({ items: [] })),
    })
    const fakeDoc = {
      numPages,
      getPage: vi.fn(async (n: number) => page(n)),
      getOutline: vi.fn(async () => null),
      destroy: vi.fn(),
    }
    const pdfjs = await import('pdfjs-dist/legacy/build/pdf.mjs')
    ;(pdfjs.getDocument as any).mockReturnValue({ promise: Promise.resolve(fakeDoc) })
    const wrapper = mount(PdfPreview, {
      props: { file: { name: 'doc.pdf', path: 'doc.pdf' } },
      global: { stubs, plugins: [i18n] },
      attachTo: document.body,
    })
    Object.defineProperties(wrapper.find('.pdf-pages-scroll').element, {
      clientWidth: { value: viewportWidth },
      clientHeight: { value: viewportHeight },
    })
    await flushPromises()
    return wrapper
  }

  // The preview re-renders on debounced timers (80ms detail / 120ms rerender);
  // some assertions here check the ABSENCE of a detail layer after a scroll, so
  // the helper waits the whole window out instead of polling a condition.
  const settle = async () => {
    await new Promise((r) => setTimeout(r, 160))
    await flushPromises()
  }

  function touch(target: Element, type: string, points: Array<[number, number]>) {
    const event = new Event(type, { bubbles: true, cancelable: true })
    const touches = points.map(([clientX, clientY]) => ({ clientX, clientY }))
    Object.defineProperty(event, 'touches', { value: touches })
    target.dispatchEvent(event)
    return event
  }

  it('does not redraw a page the observer reports again', async () => {
    const wrapper = await mountDoc(3)
    const before = renders.length
    expect(before).toBe(3)

    const first = wrapper.find('[data-page="1"]').element
    ioCallback!([{ target: first, isIntersecting: true }])
    await flushPromises()
    ioCallback!([{ target: first, isIntersecting: false }])
    ioCallback!([{ target: first, isIntersecting: true }])
    await flushPromises()
    // Forced redraws here (page + neighbours on every intersection) were the
    // main cost of dragging through a document.
    expect(renders.length).toBe(before)
    wrapper.unmount()
  })

  it('previews a pinch with a transform and commits the scale once on release', async () => {
    const wrapper = await mountDoc(3)
    const scroller = wrapper.find('.pdf-pages-scroll').element
    const inner = wrapper.find('.pdf-pages-inner').element as HTMLElement
    const page = wrapper.find('[data-page="1"]').element as HTMLElement
    const widthBefore = page.style.width
    const before = renders.length

    touch(scroller, 'touchstart', [[100, 100], [200, 100]])
    for (const spread of [120, 160, 200]) {
      const move = touch(scroller, 'touchmove', [[150 - spread / 2, 100], [150 + spread / 2, 100]])
      // Two fingers zoom; they must not also pan the scroller.
      expect(move.defaultPrevented).toBe(true)
    }
    flushFrames()

    // Mid-gesture: only the transform changes. No canvas resize, no render.
    expect(inner.style.transform).toBe('translate(0px, 0px) scale(2)')
    expect(page.style.width).toBe(widthBefore)
    expect(renders.length).toBe(before)

    touch(scroller, 'touchend', [])
    await flushPromises()
    expect(inner.style.transform).toBe('')
    expect(inner.style.willChange).toBe('')
    // Committed: fit-to-width in jsdom is the 0.25 floor, doubled by the pinch.
    expect(page.style.width).toBe('50px')

    // One settled re-render of the stale pages after the gesture.
    await settle()
    expect(renders.length).toBe(before + 3)
    wrapper.unmount()
  })

  it('ignores single-finger moves so the scroller pans natively', async () => {
    const wrapper = await mountDoc(2)
    const scroller = wrapper.find('.pdf-pages-scroll').element
    touch(scroller, 'touchstart', [[100, 100]])
    const move = touch(scroller, 'touchmove', [[100, 140]])
    expect(move.defaultPrevented).toBe(false)
    wrapper.unmount()
  })

  it('keeps the content under the cursor fixed when Ctrl+wheel zooms', async () => {
    const wrapper = await mountDoc(1)
    const scroller = wrapper.find('.pdf-pages-scroll').element as HTMLElement
    const page = wrapper.find('[data-page="1"]').element as HTMLElement
    let scrollLeft = 0
    let scrollTop = 0
    Object.defineProperty(scroller, 'scrollLeft', {
      configurable: true,
      get: () => scrollLeft,
      set: (v: number) => { scrollLeft = v },
    })
    Object.defineProperty(scroller, 'scrollTop', {
      configurable: true,
      get: () => scrollTop,
      set: (v: number) => { scrollTop = v },
    })
    // The page box moves with the zoom, like a real layout would.
    vi.spyOn(page, 'getBoundingClientRect').mockImplementation(
      () => new DOMRect(10, 20, parseFloat(page.style.width), parseFloat(page.style.height)),
    )
    expect(page.style.width).toBe('25px')

    scroller.dispatchEvent(new WheelEvent('wheel', {
      deltaY: -100, clientX: 20, clientY: 30, bubbles: true, cancelable: true, ctrlKey: true,
    }))
    await flushPromises()

    expect(page.style.width).toBe('35px')
    // The cursor sits at 40% of the page on both axes; that point must not
    // move, so the scroller shifts by (0.4 * newSize - oldOffset).
    expect(scrollLeft).toBeCloseTo(4, 6)
    expect(scrollTop).toBeCloseTo(4, 6)
    wrapper.unmount()
  })

  it('keeps the old bitmap on screen while a zoom re-render draws off-screen', async () => {
    const wrapper = await mountDoc(1)
    const scroller = wrapper.find('.pdf-pages-scroll').element
    const canvas = wrapper.find('[data-page="1"] canvas').element as HTMLCanvasElement
    expect(renders[0].canvas).toBe(canvas)

    scroller.dispatchEvent(new WheelEvent('wheel', { deltaY: -100, bubbles: true, cancelable: true, ctrlKey: true }))
    await settle()

    const rerender = renders[renders.length - 1]
    expect(rerender.page).toBe(1)
    // Drawn into a detached canvas, then copied in one step.
    expect(rerender.canvas).not.toBe(canvas)
    expect(contextFor(canvas).drawImage).toHaveBeenCalledWith(rerender.canvas, 0, 0)
    wrapper.unmount()
  })

  it('releases the bitmaps of far pages beyond the render budget', async () => {
    const wrapper = await mountDoc(14)
    await flushPromises()
    const canvases = wrapper.findAll('canvas').map((c) => c.element as HTMLCanvasElement)
    const painted = canvases.filter((c) => c.width > 0)
    expect(painted.length).toBeLessThanOrEqual(10)
    // The current page (1) keeps its bitmap; the farthest page lost it but
    // keeps its CSS size, so the layout does not move.
    expect(canvases[0].width).toBeGreaterThan(0)
    expect(canvases[13].width).toBe(0)
    expect(canvases[13].parentElement?.style.width).toBe('25px')
    wrapper.unmount()
  })

  it('draws and replaces a bounded full-DPR detail after horizontal panning', async () => {
    vi.spyOn(window, 'devicePixelRatio', 'get').mockReturnValue(3.5)
    vi.stubGlobal('matchMedia', () => ({ matches: true }))
    try {
      const wrapper = await mountDoc(1, 700, 360, 550)
      const scroller = wrapper.find('.pdf-pages-scroll').element
      const page = wrapper.find('[data-page="1"]').element as HTMLElement
      let left = -400
      vi.spyOn(page, 'getBoundingClientRect').mockImplementation(
        () => new DOMRect(left, -500, parseFloat(page.style.width), parseFloat(page.style.height)),
      )

      ioCallback!([{ target: page, isIntersecting: true }])
      await settle()
      expect(wrapper.find('.pdf-detail-layer canvas').exists()).toBe(false)

      touch(scroller, 'touchstart', [[130, 200], [230, 200]])
      touch(scroller, 'touchmove', [[-320, 200], [680, 200]])
      touch(scroller, 'touchend', [])
      await settle()
      const detail = wrapper.find<HTMLCanvasElement>('.pdf-detail-layer canvas').element
      const base = renders.findLast((render) => render.transform[4] === 0)!
      expect(base.transform[0]).toBeLessThan(1)
      expect(contextFor(base.canvas).setTransform).not.toHaveBeenCalled()
      expect(renders.find((render) => render.canvas === detail)?.transform[0]).toBe(3.5)
      expect(detail.width * detail.height).toBeLessThanOrEqual(5_242_880)

      left -= 20
      scroller.dispatchEvent(new Event('scroll'))
      await settle()
      expect(wrapper.find('.pdf-detail-layer canvas').element).toBe(detail)

      left -= 850
      rejectDetail = true
      scroller.dispatchEvent(new Event('scroll'))
      await settle()
      expect(wrapper.find('.pdf-detail-layer canvas').element).toBe(detail)
      expect(detail.width).toBeGreaterThan(0)

      rejectDetail = false
      scroller.dispatchEvent(new Event('scroll'))
      await settle()
      const next = wrapper.find<HTMLCanvasElement>('.pdf-detail-layer canvas').element
      expect(next).not.toBe(detail)
      expect(parseFloat(next.style.left)).toBeGreaterThan(1000)
      expect(detail.width).toBe(0)

      left -= 4000
      ioCallback!([{ target: page, isIntersecting: false }])
      await settle()
      expect(wrapper.find('.pdf-detail-layer canvas').exists()).toBe(false)
      wrapper.unmount()
    } finally {
      vi.unstubAllGlobals()
    }
  })
})
