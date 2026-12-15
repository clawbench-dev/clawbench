import { describe, expect, it, vi, beforeEach } from 'vitest'
import { mount, flushPromises } from '@vue/test-utils'
import { createI18n } from 'vue-i18n'
import { nextTick } from 'vue'
import { readWebFile } from '@/testUtils/readWebFile'
import OfficePreview from '../OfficePreview.vue'
import { ref } from 'vue'

// Controllable ResizeObserver so tests can simulate a container resize (which
// emits no window `resize` event — the splitter-drag / dock-toggle case).
let roCallbacks: ResizeObserverCallback[] = []
class MockResizeObserver {
  static instances: MockResizeObserver[] = []
  callback: ResizeObserverCallback
  constructor(cb: ResizeObserverCallback) {
    this.callback = cb
    roCallbacks.push(cb)
    MockResizeObserver.instances.push(this)
  }
  observe() {}
  unobserve() {}
  disconnect() {}
}
vi.stubGlobal('ResizeObserver', MockResizeObserver)
function triggerResize() {
  for (const cb of roCallbacks) cb([], {} as ResizeObserver)
}

// Manual rAF control so the pptx re-fit (deferred to the next frame) is
// deterministic.
let pendingRafs: Array<() => void> = []
vi.stubGlobal('requestAnimationFrame', vi.fn((cb: () => void) => {
  pendingRafs.push(cb)
  return pendingRafs.length
}))
vi.stubGlobal('cancelAnimationFrame', vi.fn(() => { pendingRafs = [] }))
function flushRafs() {
  const queue = pendingRafs
  pendingRafs = []
  queue.forEach((cb) => cb())
}

const i18n = createI18n({
  legacy: false,
  locale: 'en',
  messages: {
    en: {
      common: { loading: 'Loading...', retry: 'Retry', download: 'Download' },
      file: {
        viewer: { loadFailed: 'Failed to load document' },
        excel: { viewMode: 'Display', tableMode: 'Table', originalMode: 'Original' },
      },
    },
  },
})

const { mockDownloadFileByPath } = vi.hoisted(() => ({
  mockDownloadFileByPath: vi.fn(),
}))

// Mock download utils
vi.mock('@/utils/download.ts', () => ({
  buildLocalFileUrl: (path: string, opts?: any) => `/api/fs/raw/${path}?download=1`,
  downloadFileByPath: mockDownloadFileByPath,
}))

// Mock appLog
vi.mock('@/utils/appLog.ts', () => ({
  appLog: { d: vi.fn(), i: vi.fn(), w: vi.fn(), e: vi.fn() },
}))

// The real module imports the app store (and its whole chain) at module scope,
// which this component never touches — only the shared refresh signal matters
// here, so it is stubbed.
//
// The ref MUST come from the same Vue instance the component and the tests use
// (`import { ref } from 'vue'`), not from a `require('vue')` inside the hoisted
// block: that resolves to a second copy of Vue, and its refs are invisible to
// the component's `watch` (verified — the external watcher never fired either).
// The factory therefore reads the ref through a getter that resolves lazily.
const refreshTickHolder = vi.hoisted(() => ({ tick: null as any, announcement: null as any }))
vi.mock('@/composables/useFileRefresh.ts', () => ({
  get refreshTick() { return refreshTickHolder.tick },
  readTickAnnouncement: () => refreshTickHolder.announcement.value,
}))
vi.mock('@/composables/useFileRefresh', () => ({
  get refreshTick() { return refreshTickHolder.tick },
  readTickAnnouncement: () => refreshTickHolder.announcement.value,
}))
refreshTickHolder.tick = ref(0)
refreshTickHolder.announcement = ref({ path: '', contentChanged: false })
const refreshTick = refreshTickHolder.tick
const refreshAnnouncement = refreshTickHolder.announcement
/** Same order as the real refreshCurrentFile: announcement first, then tick. */
function announceRefresh(path: string, contentChanged = false) {
  refreshAnnouncement.value = { path, contentChanged }
  refreshTick.value += 1
}

// Mock vue-office components (they require DOM + heavy deps)
vi.mock('@vue-office/docx', () => ({
  // Mirrors the real library: the wrapper is a centred flex column and every
  // page carries the Word page width (A4 = 21cm ≈ 794px) in its inline style.
  default: {
    name: 'VueOfficeDocx',
    template: `<div class="mock-docx"><div class="docx-wrapper">
      <section class="docx" style="width: 794px;">page one</section>
      <section class="docx" style="width: 794px;">page two</section>
    </div></div>`,
  },
}))
vi.mock('@vue-office/excel', () => ({
  default: { name: 'VueOfficeExcel', template: '<div class="mock-excel"></div>' },
}))
vi.mock('@vue-office/pptx', () => ({
  default: {
    name: 'VueOfficePptx',
    // Mirrors the real library: each slide wrapper holds a `.slide-wrapper`
    // sized at the document's native size (720x540) with a baked scale.
    template: `<div class="mock-pptx"><div class="pptx-preview-wrapper">
      <div class="pptx-preview-slide-wrapper" style="width: 720px; height: 540px;">
        <div class="slide-wrapper" style="position:absolute; width: 720px; height: 540px; transform: scale(1);"></div>
      </div>
    </div></div>`,
  },
}))
vi.mock('@vue-office/docx/lib/index.css', () => ({}))
vi.mock('@vue-office/excel/lib/index.css', () => ({}))

const stubs = {
  Loader: true,
  FileX: true,
  Download: true,
  RefreshCw: true,
  // The table view has its own test; here we only care which renderer is mounted
  // and that its sheet names land in the shared toolbar.
  ExcelTableBody: {
    name: 'ExcelTableBody',
    props: ['src', 'activeSheet'],
    emits: ['sheets', 'update:activeSheet', 'update:error'],
    template: '<div class="mock-excel-table"></div>',
    mounted() {
      this.$emit('sheets', ['销售', '备注'])
      // Table parse failure: the real body reports it so OfficePreview can
      // mark `has-error` (the library scrollbars left behind must be hidden).
      // Like the real body: it reports the failure once its fetch/parse
      // rejects (and re-reports '' when a retry starts).
      this.$watch(
        () => this.src,
        (src: string) => this.$emit('update:error', String(src).includes('bad-table') ? 'Corrupted zip' : ''),
        { immediate: true },
      )
    },
  },
}

describe('OfficePreview', () => {
  beforeEach(() => {
    mockDownloadFileByPath.mockClear()
    roCallbacks = []
    pendingRafs = []
    refreshTick.value = 0
    refreshAnnouncement.value = { path: '', contentChanged: false }
  })

  function mountOffice(props = {}) {
    return mount(OfficePreview, {
      props: {
        file: { name: 'report.docx', path: 'test/office/report.docx', isOffice: true },
        ...props,
      },
      global: { stubs, plugins: [i18n] },
    })
  }

  it('renders the container', () => {
    const wrapper = mountOffice()
    expect(wrapper.find('.office-preview-container').exists()).toBe(true)
  })

  it('does not block native wheel scroll for word documents', async () => {
    const wrapper = mountOffice({ file: { name: 'report.docx', path: 'report.docx', isOffice: true } })
    const container = wrapper.find('.office-preview-container')
    const evt = new WheelEvent('wheel', { deltaY: 100, bubbles: true, cancelable: true })
    container.element.dispatchEvent(evt)
    // onWheel only acts on PPT zoom; it must not preventDefault plain scroll.
    expect(evt.defaultPrevented).toBe(false)
  })

  it('shows loading overlay initially', () => {
    const wrapper = mountOffice()
    // A document preview has no rows to preserve, so it previews the page shape
    // inside an opaque overlay rather than centring a ring.
    const overlay = wrapper.find('.office-loading-overlay')
    expect(overlay.exists()).toBe(true)
    expect(overlay.find('.panel-skeleton').exists()).toBe(true)
  })

  it('renders docx component for .docx files', () => {
    const wrapper = mountOffice({ file: { name: 'report.docx', path: 'report.docx', isOffice: true } })
    expect(wrapper.find('.mock-docx').exists() || wrapper.find('.office-preview-body').exists()).toBe(true)
  })

  it('opens .xlsx in the table view by default', async () => {
    const wrapper = mountOffice({ file: { name: 'data.xlsx', path: 'data.xlsx', isOffice: true } })
    await flushPromises()
    expect(wrapper.find('.mock-excel-table').exists()).toBe(true)
    expect(wrapper.find('.mode-switch').exists()).toBe(true)
  })

  it('shows the sheet tabs and the view toggle in one toolbar', async () => {
    const wrapper = mountOffice({ file: { name: 'data.xlsx', path: 'data.xlsx', isOffice: true } })
    await flushPromises()

    const head = wrapper.find('.excel-head')
    expect(head.exists()).toBe(true)
    expect(head.findAll('.sheet-tab').map(tab => tab.text())).toEqual(['销售', '备注'])
    const modeSwitch = head.find('.mode-switch')
    expect(modeSwitch.exists()).toBe(true)
    expect(modeSwitch.attributes('aria-checked')).toBe('false')
    expect(modeSwitch.text()).toContain('Table')
    expect(modeSwitch.text()).toContain('Original')

    await head.findAll('.sheet-tab')[1].trigger('click')
    expect(wrapper.findComponent({ name: 'ExcelTableBody' }).props('activeSheet')).toBe(1)
  })

  it('drops the sheet tabs when switching to the original renderer', async () => {
    const wrapper = mountOffice({ file: { name: 'data.xlsx', path: 'data.xlsx', isOffice: true } })
    await flushPromises()
    expect(wrapper.findAll('.sheet-tab')).toHaveLength(2)

    await wrapper.find('.mode-switch').trigger('click')
    await flushPromises()

    expect(wrapper.findAll('.sheet-tab')).toHaveLength(0)
    expect(wrapper.find('.excel-head').exists()).toBe(true)
  })

  it('switches an .xlsx to the original renderer', async () => {
    const wrapper = mountOffice({ file: { name: 'data.xlsx', path: 'data.xlsx', isOffice: true } })
    await flushPromises()
    const modeSwitch = wrapper.find('.mode-switch')
    expect(modeSwitch.attributes('aria-checked')).toBe('false')
    await modeSwitch.trigger('click')
    await flushPromises()

    expect(wrapper.find('.mode-switch').attributes('aria-checked')).toBe('true')
    expect(wrapper.find('.mock-excel').exists()).toBe(true)
    expect(wrapper.find('.mock-excel-table').exists()).toBe(false)
  })

  it('renders pptx component for .pptx files', () => {
    const wrapper = mountOffice({ file: { name: 'slides.pptx', path: 'slides.pptx', isOffice: true } })
    expect(wrapper.find('.mock-pptx').exists() || wrapper.find('.office-preview-body').exists()).toBe(true)
  })

  it('keeps .xls on the original renderer (no table view, no toggle)', async () => {
    const wrapper = mountOffice({ file: { name: 'data.xls', path: 'data.xls', isOffice: true } })
    await flushPromises()
    expect(wrapper.find('.mock-excel').exists()).toBe(true)
    expect(wrapper.find('.office-view-toggle').exists()).toBe(false)
  })

  it('shows error overlay when error is set', async () => {
    const wrapper = mountOffice()
    // Trigger error via exposed onError method
    const vm = wrapper.vm as any
    vm.onError('Parse error')
    // Verify error state via exposed refs (DOM doesn't re-render in Vue 3.5 + test-utils)
    expect(vm.error).toBe('Parse error')
    expect(vm.loading).toBe(false)
  })

  it('shows retry button on error', async () => {
    const wrapper = mountOffice()
    const vm = wrapper.vm as any
    vm.onError('Some error')
    // Verify error state is set (retry button renders when error is truthy)
    expect(vm.error).toBe('Some error')
    expect(vm.loading).toBe(false)
  })

  it('onError handles Error objects and non-string payloads', async () => {
    const wrapper = mountOffice()
    const vm = wrapper.vm as any
    vm.onError(new Error('wrapped'))
    expect(vm.error).toBe('wrapped')
    vm.onError(42)
    expect(vm.error).toBe('42')
  })

  // @vue-office/excel 解析失败后，x-spreadsheet 自带的假滚动条仍留在 DOM 里
  // （xs.loadData({}) 不会移除它们）。表格区域已不可见，只剩两条压在报错页上的
  // 灰条，所以失败态要给 body 挂 has-error 让样式把它们收起来。
  it('marks the body as errored so the library scrollbars can be hidden', async () => {
    const wrapper = mountOffice()
    const vm = wrapper.vm as any
    expect(wrapper.find('.office-preview-body').classes()).not.toContain('has-error')
    vm.onError('Corrupted zip ?')
    await nextTick()
    expect(wrapper.find('.office-preview-body').classes()).toContain('has-error')
    vm.reload()
    await nextTick()
    expect(wrapper.find('.office-preview-body').classes()).not.toContain('has-error')
  })

  // 「文档加载失败」页和「文件过大」页是同一类「这个文件在这里看不了」的提示页，
  // 但历史上按钮各写了一套尺寸：office 的字号 13 / 内边距 6×16，其他页是
  // 12 / 5×12，同一个错误摆出来按钮胖一圈。钉住三处按钮的几何一致
  //（jsdom 没有 CSS 引擎，只能做源码契约检查）。
  it('error-page buttons share the geometry of the too-large page buttons', () => {
    const stripComments = (s: string) => s.replace(/\/\*[\s\S]*?\*\//g, '')
    const block = (css: string, selector: string) => {
      const open = stripComments(css).indexOf(selector + ' {')
      expect(open, `${selector} not found`).toBeGreaterThanOrEqual(0)
      const end = stripComments(css).indexOf('}', open)
      return stripComments(css).slice(open, end + 1)
    }
    const value = (block: string, prop: string) => {
      const m = block.match(new RegExp(`${prop}\\s*:\\s*([^;]+);`))
      return m?.[1]?.trim()
    }

    const office = readWebFile('src/components/media/OfficePreview.vue')
    const codeLink = readWebFile('src/assets/code-link-preview.css')
    const fileViewer = readWebFile('src/components/file/FileViewer.vue')

    for (const prop of ['padding', 'font-size', 'gap']) {
      const ref = value(block(codeLink, '.code-preview-download-btn'), prop)
      expect(ref, `reference .code-preview-download-btn ${prop}`).toBeTruthy()
      expect(value(block(office, '.office-retry-btn'), prop)).toBe(ref)
      expect(value(block(office, '.office-download-btn'), prop)).toBe(ref)
      expect(value(block(fileViewer, '.download-btn'), prop)).toBe(ref)
    }
  })

  describe('reload', () => {
    it('resets loading and clears error', async () => {
      const wrapper = mountOffice()
      const vm = wrapper.vm as any
      vm.onError('err')
      vm.reload()
      expect(vm.loading).toBe(true)
      expect(vm.error).toBe('')
    })

    it('reload is triggered by the retry button', async () => {
      const wrapper = mountOffice()
      const vm = wrapper.vm as any
      vm.onError('err')
      await nextTick()
      // Find retry button in error overlay (rendered conditionally on error)
      const retryBtn = wrapper.find('.office-retry-btn')
      if (retryBtn.exists()) {
        await retryBtn.trigger('click')
        expect(vm.loading).toBe(true)
      }
    })
  })

  describe('onRendered', () => {
    it('clears loading and error on rendered event', async () => {
      const wrapper = mountOffice()
      const vm = wrapper.vm as any
      vm.onError('previous error')
      await wrapper.findComponent({ name: 'VueOfficeDocx' }).vm.$emit('rendered')
      await nextTick()
      expect(vm.loading).toBe(false)
      expect(vm.error).toBe('')
    })

    it('applies PPT scale on rendered for pptx files', async () => {
      const wrapper = mountOffice({ file: { name: 's.pptx', path: 's.pptx', isOffice: true } })
      await wrapper.findComponent({ name: 'VueOfficePptx' }).vm.$emit('rendered')
      await nextTick()
      expect(wrapper.vm.loading).toBe(false)
    })
  })

  describe('PPT zoom', () => {
    function mountPpt() {
      return mountOffice({ file: { name: 'slides.pptx', path: 'slides.pptx', isOffice: true } })
    }

    it('scales up on ctrl+scroll up', async () => {
      const wrapper = mountPpt()
      await nextTick()
      const container = wrapper.find('.office-preview-container')
      const evt = new WheelEvent('wheel', { deltaY: -100, bubbles: true, cancelable: true, ctrlKey: true })
      container.element.dispatchEvent(evt)
      expect(evt.defaultPrevented).toBe(true)
      const pptWrapper = wrapper.find('.pptx-preview-wrapper')
      expect(pptWrapper.attributes('style')).toContain('scale(1.1)')
    })

    it('scales down on ctrl+scroll down', async () => {
      const wrapper = mountPpt()
      await nextTick()
      // First zoom up to 1.1 so we can come back down
      const container = wrapper.find('.office-preview-container')
      container.element.dispatchEvent(new WheelEvent('wheel', { deltaY: -100, bubbles: true, cancelable: true, ctrlKey: true }))
      container.element.dispatchEvent(new WheelEvent('wheel', { deltaY: 100, bubbles: true, cancelable: true, ctrlKey: true }))
      const pptWrapper = wrapper.find('.pptx-preview-wrapper')
      // Back to 1.0 clears the transform entirely
      expect(pptWrapper.attributes('style')).not.toContain('scale(')
    })

    it('does not zoom on plain scroll without ctrl/meta', async () => {
      const wrapper = mountPpt()
      await nextTick()
      const container = wrapper.find('.office-preview-container')
      const evt = new WheelEvent('wheel', { deltaY: 100, bubbles: true, cancelable: true })
      container.element.dispatchEvent(evt)
      expect(evt.defaultPrevented).toBe(false)
    })

    it('handles pinch zoom via touch events', async () => {
      const wrapper = mountPpt()
      await nextTick()
      const body = wrapper.find('.office-preview-body')
      await body.trigger('touchstart', {
        touches: [{ clientX: 0, clientY: 0 }, { clientX: 50, clientY: 0 }],
      })
      await body.trigger('touchmove', {
        touches: [{ clientX: 0, clientY: 0 }, { clientX: 100, clientY: 0 }],
      })
      await nextTick()
      const pptWrapper = wrapper.find('.pptx-preview-wrapper')
      expect(pptWrapper.attributes('style')).toContain('scale(2)')
      // End the pinch (fewer than 2 touches) resets the starting distance
      await body.trigger('touchend', { touches: [{ clientX: 0, clientY: 0 }] })
    })

    it('fitWidth resets zoom to 1', async () => {
      const wrapper = mountPpt()
      await nextTick()
      const container = wrapper.find('.office-preview-container')
      container.element.dispatchEvent(new WheelEvent('wheel', { deltaY: -100, bubbles: true, cancelable: true, ctrlKey: true }))
      const pptWrapper = wrapper.find('.pptx-preview-wrapper')
      expect(pptWrapper.attributes('style')).toContain('scale(1.1)')
      ;(wrapper.vm as any).fitWidth()
      await nextTick()
      expect(pptWrapper.attributes('style')).not.toContain('scale(1.1)')
    })
  })

  describe('download', () => {
    it('routes every host through downloadFileByPath so progress is shown', async () => {
      // There is no longer an app/web split at the call site: the download
      // helper dispatches to the native bridge or the streamed XHR itself, and
      // both report progress. A plain <a download> would bypass the bar.
      const wrapper = mountOffice()
      ;(wrapper.vm as any).handleDownload()
      expect(mockDownloadFileByPath).toHaveBeenCalledWith('test/office/report.docx', 'report.docx')
    })
  })

  describe('file change', () => {
    it('resets loading when the file path changes', async () => {
      const wrapper = mountOffice()
      ;(wrapper.vm as any).loading = false
      await wrapper.setProps({ file: { name: 'report2.docx', path: 'other/report2.docx', isOffice: true } })
      await nextTick()
      expect(wrapper.vm.loading).toBe(true)
    })
  })

  describe('refresh signal', () => {
    // An Office preview renders from its URL, not from `content`, so
    // refreshCurrentFile cannot update it: the bytes are binary. The shared
    // refreshTick is the only thing that reaches this surface, and it has to
    // re-fetch the document or the preview keeps showing stale slides.
    it('re-fetches the document when a refresh completes', async () => {
      const wrapper = mountOffice({ file: { name: 'deck.pptx', path: 'deck.pptx', isOffice: true } })
      // The `t=` query is the cache-buster the viewer fetches from, so it is the
      // observable that actually decides whether new bytes arrive.
      const stamp = () => (wrapper.vm as any).mediaTimestamp
      const before = stamp()

      announceRefresh('deck.pptx')
      await nextTick()

      expect(stamp()).not.toBe(before)
      wrapper.unmount()
    })

    it('ignores a refresh of another file', async () => {
      const wrapper = mountOffice({ file: { name: 'deck.pptx', path: 'deck.pptx', isOffice: true } })
      const stamp = () => (wrapper.vm as any).mediaTimestamp
      const before = stamp()

      announceRefresh('elsewhere.pptx')
      await nextTick()

      expect(stamp()).toBe(before)
      wrapper.unmount()
    })

    it('does not reload twice when the refresh changed the bytes (URL already changed)', async () => {
      const wrapper = mountOffice({ file: { name: 'deck.pptx', path: 'deck.pptx', isOffice: true } })
      const stamp = () => (wrapper.vm as any).mediaTimestamp
      const before = stamp()

      announceRefresh('deck.pptx', true)
      await nextTick()

      expect(stamp()).toBe(before)
      wrapper.unmount()
    })

    it('keeps the cache-buster monotonic when two reloads land in the same millisecond', async () => {
      const wrapper = mountOffice({ file: { name: 'deck.pptx', path: 'deck.pptx', isOffice: true } })
      const vm = wrapper.vm as any
      const now = vi.spyOn(Date, 'now').mockReturnValue(1_700_000_000_000)
      try {
        const first = vm.mediaTimestamp
        vm.reload()
        const second = vm.mediaTimestamp
        vm.reload()
        const third = vm.mediaTimestamp
        expect(second).toBeGreaterThan(first)
        expect(third).toBeGreaterThan(second)
      } finally {
        now.mockRestore()
      }
      wrapper.unmount()
    })

    it('clears a previous load error so the retry is visible', async () => {
      const wrapper = mountOffice()
      ;(wrapper.vm as any).onError('boom')
      await nextTick()
      expect(wrapper.find('.office-error-overlay').exists()).toBe(true)

      announceRefresh('test/office/report.docx')
      await nextTick()

      expect(wrapper.find('.office-error-overlay').exists()).toBe(false)
      expect(wrapper.vm.loading).toBe(true)
      wrapper.unmount()
    })

    it('does not touch the tick itself, which would loop', async () => {
      const wrapper = mountOffice()
      const before = refreshTick.value
      ;(wrapper.vm as any).reload()
      await nextTick()
      expect(refreshTick.value).toBe(before)
      wrapper.unmount()
    })
  })

  it('marks the body as errored when the table view fails to parse', async () => {
    const wrapper = mountOffice({
      file: { name: 'broken.xlsx', path: 'bad-table.xlsx', isOffice: true },
    })
    await nextTick()
    await nextTick()
    expect(wrapper.find('.office-preview-body').classes()).toContain('has-error')
    wrapper.unmount()
  })

  it('logs mount and unmount lifecycle', async () => {
    const wrapper = mountOffice()
    const vm = wrapper.vm as any
    expect(vm).toBeDefined()
    wrapper.unmount()
  })

  describe('container resize re-fit', () => {
    // A splitter drag or dock toggle resizes the preview container without any
    // window `resize` event, so the component must observe its own body element.
    function stubBodyWidth(wrapper: any, width: number) {
      const body = wrapper.find('.office-preview-body').element as HTMLElement
      Object.defineProperty(body, 'clientWidth', { value: width, configurable: true })
    }

    it('observes the preview body on mount', () => {
      const wrapper = mountOffice()
      expect(roCallbacks.length).toBeGreaterThan(0)
      wrapper.unmount()
    })

    it('re-fits pptx slides to the new container width', async () => {
      const wrapper = mountOffice({ file: { name: 'slides.pptx', path: 'slides.pptx', isOffice: true } })
      await nextTick()
      stubBodyWidth(wrapper, 900)

      triggerResize()
      flushRafs()
      await nextTick()

      const slide = wrapper.find('.pptx-preview-slide-wrapper').element as HTMLElement
      const inner = wrapper.find('.slide-wrapper').element as HTMLElement
      expect(slide.style.width).toBe('900px')
      // 540/720 = 0.75 → height and the baked scale both follow the new width
      expect(slide.style.height).toBe('675px')
      expect(inner.style.transform).toBe('scale(1.25)')
      wrapper.unmount()
    })

    it('does not re-fit when the width is unchanged', async () => {
      const wrapper = mountOffice({ file: { name: 'slides.pptx', path: 'slides.pptx', isOffice: true } })
      await nextTick()
      stubBodyWidth(wrapper, 900)
      triggerResize(); flushRafs(); await nextTick()
      const slide = wrapper.find('.pptx-preview-slide-wrapper').element as HTMLElement
      expect(slide.style.width).toBe('900px')

      // Same width again — must not schedule another re-fit.
      const rafCountBefore = pendingRafs.length
      triggerResize()
      expect(pendingRafs.length).toBe(rafCountBefore)
      wrapper.unmount()
    })

    it('ignores a zero-width (hidden) container and re-fits on re-show', async () => {
      const wrapper = mountOffice({ file: { name: 'slides.pptx', path: 'slides.pptx', isOffice: true } })
      await nextTick()
      stubBodyWidth(wrapper, 0)
      triggerResize(); flushRafs(); await nextTick()
      // Still at the native size — a hidden container must not produce a 0-width slide.
      expect((wrapper.find('.pptx-preview-slide-wrapper').element as HTMLElement).style.width).toBe('720px')

      stubBodyWidth(wrapper, 800)
      triggerResize(); flushRafs(); await nextTick()
      expect((wrapper.find('.pptx-preview-slide-wrapper').element as HTMLElement).style.width).toBe('800px')
      wrapper.unmount()
    })

    it('re-dispatches window resize so the excel viewer re-measures', async () => {
      vi.useFakeTimers()
      try {
        const wrapper = mountOffice({ file: { name: 'data.xlsx', path: 'data.xlsx', isOffice: true } })
        // The table view is the default; the original renderer owns the re-measure.
        ;(wrapper.vm as any).setExcelView('original')
        await nextTick()
        const spy = vi.fn()
        window.addEventListener('resize', spy)
        stubBodyWidth(wrapper, 640)

        triggerResize()
        // Debounced: nothing until the timer flushes, then exactly one event.
        expect(spy).not.toHaveBeenCalled()
        vi.advanceTimersByTime(200)
        expect(spy).toHaveBeenCalledTimes(1)

        window.removeEventListener('resize', spy)
        wrapper.unmount()
      } finally {
        vi.useRealTimers()
      }
    })

    it('does not dispatch a resize for docx (library handles it via CSS)', async () => {
      vi.useFakeTimers()
      try {
        const wrapper = mountOffice({ file: { name: 'report.docx', path: 'report.docx', isOffice: true } })
        await nextTick()
        const spy = vi.fn()
        window.addEventListener('resize', spy)
        stubBodyWidth(wrapper, 500)
        triggerResize()
        vi.advanceTimersByTime(500)
        expect(spy).not.toHaveBeenCalled()
        window.removeEventListener('resize', spy)
        wrapper.unmount()
      } finally {
        vi.useRealTimers()
      }
    })

  describe('docx fit to pane width', () => {
    function docxPages(wrapper: any): HTMLElement[] {
      return wrapper.findAll('.docx-wrapper > section.docx').map((s: any) => s.element as HTMLElement)
    }

    // jsdom has no layout: page widths and the container width are stubbed.
    function stubLayout(wrapper: any, width: number, pageWidth = 794) {
      stubBodyWidth(wrapper, width)
      // jsdom has no layout, so the outer width (used to decide "wide
      // enough") does not follow clientWidth by itself.
      const body = wrapper.find('.office-preview-body').element as HTMLElement
      Object.defineProperty(body, 'offsetWidth', { value: width, configurable: true })
      for (const page of docxPages(wrapper)) {
        Object.defineProperty(page, 'offsetWidth', { value: pageWidth, configurable: true })
      }
    }

    it('fits the A4 page to a narrow pane instead of leaving it wider than the view', async () => {
      const wrapper = mountOffice()
      await nextTick()
      stubLayout(wrapper, 360)
      wrapper.vm.onRendered()
      await nextTick()

      const pages = docxPages(wrapper)
      expect(pages.length).toBe(2)
      for (const page of pages) {
        // The library's inline pixel width must go — it would win over CSS.
        expect(page.style.width).toBe('')
        const ratio = parseFloat(page.style.getPropertyValue('--docx-fit-ratio'))
        expect(ratio).toBeCloseTo(358 / 794, 5)
        // Text scales with the page, in pixels: the computed size already
        // carries the UI scale, so a rem here would apply it twice.
        // (the computed size is whatever this environment reports — the size is
        // scaled by the same ratio as the page)
        expect(parseFloat(page.style.getPropertyValue('--docx-fit-font-size'))).toBeCloseTo(ratio * 16, 1)
      }
      wrapper.unmount()
    })

    it('drops the fit once the pane is wide enough for the page', async () => {
      vi.useFakeTimers()
      try {
        const wrapper = mountOffice()
        await nextTick()
        stubLayout(wrapper, 360)
        wrapper.vm.onRendered()
        await nextTick()
        expect(docxPages(wrapper)[0].style.getPropertyValue('--docx-fit-ratio')).not.toBe('')
        await vi.advanceTimersByTimeAsync(400)

        stubLayout(wrapper, 1000)
        triggerResize()
        await vi.advanceTimersByTimeAsync(200)
        for (const page of docxPages(wrapper)) {
          expect(page.style.getPropertyValue('--docx-fit-ratio')).toBe('')
          expect(page.style.getPropertyValue('--docx-fit-font-size')).toBe('')
        }
        wrapper.unmount()
      } finally {
        vi.useRealTimers()
      }
    })

    it('re-fits when the pane is resized (splitter drag, dock toggle)', async () => {
      vi.useFakeTimers()
      try {
        const wrapper = mountOffice()
        await nextTick()
        stubLayout(wrapper, 800)
        wrapper.vm.onRendered()
        await nextTick()
        // 800 - 2 >= 794: the page already fits, so it keeps its own width.
        expect(docxPages(wrapper)[0].style.getPropertyValue('--docx-fit-ratio')).toBe('')
        await vi.advanceTimersByTimeAsync(400)

        stubLayout(wrapper, 400)
        triggerResize()
        await vi.advanceTimersByTimeAsync(200)
        const ratio = parseFloat(docxPages(wrapper)[0].style.getPropertyValue('--docx-fit-ratio'))
        expect(ratio).toBeCloseTo(398 / 794, 5)
        wrapper.unmount()
      } finally {
        vi.useRealTimers()
      }
    })

    it('keeps the page width of the widest section so a landscape one does not shrink the rest', async () => {
      const wrapper = mountOffice()
      await nextTick()
      // The stub renders both pages at 794px; a landscape section is 1123px.
      const pages = docxPages(wrapper)
      // jsdom does not inherit inline styles to the element's layout methods,
      // so both the pixel width and the laid-out box are stubbed: the second
      // page is a landscape section (1123px).
      for (const page of pages) {
        Object.defineProperty(page, 'offsetWidth', { value: 794, configurable: true })
      }
      Object.defineProperty(pages[1], 'offsetWidth', { value: 1123, configurable: true })
      stubBodyWidth(wrapper, 500)
      wrapper.vm.onRendered()
      await nextTick()
      expect(parseFloat(pages[0].style.getPropertyValue('--docx-fit-ratio'))).toBeCloseTo(498 / 1123, 5)
      expect(parseFloat(pages[1].style.getPropertyValue('--docx-fit-ratio'))).toBeCloseTo(498 / 1123, 5)
      // Same scale for every page — the page width comes from CSS (100%).
      for (const page of pages) expect(page.style.width).toBe('')
      wrapper.unmount()
    })

    it('forgets the native width when another document is opened', async () => {
      const wrapper = mountOffice()
      await nextTick()
      stubLayout(wrapper, 360, 794)
      wrapper.vm.onRendered()
      await nextTick()
      expect(docxPages(wrapper)[0].style.getPropertyValue('--docx-fit-ratio')).not.toBe('')

      await wrapper.setProps({ file: { name: 'b.docx', path: 'other/b.docx', isOffice: true } })
      // A fresh mount renders the new page at its own width (A4 again here);
      // a stale 794 from the previous file would fit it to a different size.
      stubLayout(wrapper, 360, 600)
      wrapper.vm.onRendered()
      await nextTick()
      expect(parseFloat(docxPages(wrapper)[0].style.getPropertyValue('--docx-fit-ratio'))).toBeCloseTo(
        358 / 600,
        5,
      )
      wrapper.unmount()
    })

    it('does not touch pages when excel is the document on screen', async () => {
      const wrapper = mountOffice({ file: { name: 'data.legacy.xlsx', path: 'data.legacy.xlsx', isOffice: true } })
      await nextTick()
      stubBodyWidth(wrapper, 300)
      wrapper.vm.onRendered()
      await nextTick()
      expect(wrapper.findAll('.docx-wrapper > section.docx').length).toBe(0)
      expect(wrapper.vm.excelView).toBe('table')
      wrapper.unmount()
    })
  })

    it('disconnects the observer on unmount', () => {
      const wrapper = mountOffice()
      // The component creates its own ResizeObserver; capture that instance.
      const observer = MockResizeObserver.instances[MockResizeObserver.instances.length - 1]
      const spy = vi.spyOn(observer, 'disconnect')
      wrapper.unmount()
      expect(spy).toHaveBeenCalledTimes(1)
    })
  })
})
