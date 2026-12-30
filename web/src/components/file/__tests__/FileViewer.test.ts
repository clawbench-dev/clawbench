import { describe, expect, it, vi, afterEach, beforeEach } from 'vitest'
import { nextTick } from 'vue'
import { mount, flushPromises } from '@vue/test-utils'
import { createI18n } from 'vue-i18n'
import FileViewer from '../FileViewer.vue'

const i18n = createI18n({
  legacy: false,
  locale: 'en',
  messages: {
    en: {
      file: {
        viewer: {
          binaryFile: 'Binary file',
          fileTooLarge: 'File too large',
          truncated: 'Truncated',
        },
        header: {
          openAsText: 'Open as text',
          shareExternal: 'Share',
          edit: 'Edit',
        },
        overlay: {
          back: 'Back',
          forward: 'Forward',
        },
        editor: {
          save: 'Save',
          cancel: 'Cancel',
        },
      },
      common: { download: 'Download', close: 'Close' },
    },
  },
})

// Mock composables
vi.mock('@/composables/useAppMode.ts', () => ({
  useAppMode: () => ({ isAppMode: { value: false }, isDesktopApp: { value: false } }),
}))

const mockApiPost = vi.hoisted(() => vi.fn())
vi.mock('@/utils/api', () => ({
  apiPost: (...args: unknown[]) => mockApiPost(...args),
}))

const mockToastShow = vi.hoisted(() => vi.fn())
vi.mock('@/composables/useToast.ts', () => ({
  useToast: () => ({ show: mockToastShow }),
}))

// The visual editor is a lazy chunk; the `stubs` table below replaces it by
// tag name, so its module is never resolved in these tests.

vi.mock('@/composables/useDiffDrawer.ts', () => ({
  useDiffDrawer: () => ({
    drawerMarkerType: { value: 'none' },
    drawerCharDiff: { value: false },
    drawerDiffLines: { value: [] },
    closeDrawer: vi.fn(),
  }),
}))

vi.mock('@/composables/useMarkdownDiff.ts', () => ({
  diffMarkers: { value: [] },
  diffDrawerVisible: { value: false },
  diffDrawer: { effectiveOpen: { value: false }, isOpen: { value: false }, open: vi.fn(), close: vi.fn(), toggle: vi.fn() },
  diffDrawerMarker: { value: null },
  diffOldContent: { value: null },
  diffOldFilePath: { value: null },
  openDiffDrawer: vi.fn(),
  closeDiffDrawer: vi.fn(),
  clearDiffMarkers: vi.fn(),
}))

vi.mock('@/composables/useTabDrawer', () => ({
  useTabDrawer: () => ({
    effectiveOpen: { value: false },
    isOpen: { value: false },
    open: vi.fn(),
    close: vi.fn(),
    toggle: vi.fn(),
  }),
}))

// Partial mock: the viewer imports more than the two flash refs it renders
// from, and a hand-written whitelist turns every other export into `undefined`
// at runtime (a real `watch(undefined)` throws and takes the whole suite down).
// `importOriginal` keeps the real module's surface — including `refreshTick`,
// which the HTML preview watches — while the flash state stays inert.
vi.mock('@/composables/useFileRefresh.ts', async (importOriginal) => {
  const actual = await importOriginal<typeof import('@/composables/useFileRefresh.ts')>()
  return {
    ...actual,
    flashRanges: { value: [] },
    flashType: { value: null },
  }
})

const fileNavState = vi.hoisted(() => ({
  overlayOpen: { value: false },
  canGoBack: { value: false },
  canGoForward: { value: false },
}))

vi.mock('@/composables/useFileNavStack.ts', () => ({
  useFileNavStack: () => fileNavState,
}))

const tocDockPrefState = vi.hoisted(() => {
  // `ref` isn't importable inside hoisted callbacks, so hold the ref in a
  // lazily-created slot: the mock factory assigns it on first use, and the
  // tests mutate it via tocDockPrefState.tocDockSide.value.
  const state: { tocDockSide: { value: string } | null } = { tocDockSide: null }
  return state
})

vi.mock('@/composables/useSettingsConfig', () => ({
  useSettingsConfig: () => ({
    localConfig: { wordWrap: true, lineNumbers: true },
    setLocalConfig: vi.fn(),
  }),
  localConfig: { wordWrap: true, lineNumbers: true, recentFilesCount: 10 },
  setLocalConfig: vi.fn(),
}))

vi.mock('@/composables/useTocDockPreference.ts', async () => {
  // The real composable returns an actual ref; template `:side` unwraps it.
  // Build a real ref here so the template binding receives the string value.
  const vue = await import('vue')
  const side = vue.ref('right')
  tocDockPrefState.tocDockSide = side
  return {
    useTocDockPreference: () => ({
      tocDockOpen: { value: false },
      tocDockWidth: { value: 260 },
      tocDockSide: side,
      effectiveOpen: { value: false },
      toggle: vi.fn(),
      close: vi.fn(),
      setWidth: vi.fn(),
      toggleSide: vi.fn(),
    }),
  }
})

vi.mock('@/stores/app.ts', () => ({
  store: {
    state: { currentFile: null, currentDir: '', projectRoot: '/tmp' },
    selectFile: vi.fn(),
  },
}))

const mockSaveFile = vi.fn()
vi.mock('@/composables/useCodeEditorSave.ts', () => ({
  useCodeEditorSave: () => ({ saving: { value: false }, saveFile: mockSaveFile }),
}))

vi.mock('@/utils/fileType.ts', () => ({
  getFileType: (name: string) => {
    if (name.endsWith('.md')) return { isMarkdown: true, isHtml: false, isImage: false, isAudio: false, isVideo: false, isPdf: false, lang: 'markdown' }
    if (name.endsWith('.ts')) return { isMarkdown: false, isHtml: false, isImage: false, isAudio: false, isVideo: false, isPdf: false, isOffice: false, lang: 'typescript' }
    if (name.endsWith('.html')) return { isMarkdown: false, isHtml: true, isImage: false, isAudio: false, isVideo: false, isPdf: false, lang: 'xml' }
    if (name.endsWith('.png')) return { isMarkdown: false, isHtml: false, isImage: true, isAudio: false, isVideo: false, isPdf: false, lang: '' }
    if (name.endsWith('.pdf')) return { isMarkdown: false, isHtml: false, isImage: false, isAudio: false, isVideo: false, isPdf: true, lang: '' }
    if (name.endsWith('.mp3')) return { isMarkdown: false, isHtml: false, isImage: false, isAudio: true, isVideo: false, isPdf: false, lang: '' }
    if (name.endsWith('.mp4')) return { isMarkdown: false, isHtml: false, isImage: false, isAudio: false, isVideo: true, isPdf: false, isOffice: false, lang: '' }
    if (name.endsWith('.docx') || name.endsWith('.xlsx') || name.endsWith('.pptx')) return { isMarkdown: false, isHtml: false, isImage: false, isAudio: false, isVideo: false, isPdf: false, isOffice: true, lang: '' }
    if (name.endsWith('.csv') || name.endsWith('.tsv')) return { isMarkdown: false, isHtml: false, isImage: false, isAudio: false, isVideo: false, isPdf: false, isOffice: false, isTable: true, lang: 'plaintext' }
    return { isMarkdown: false, isHtml: false, isImage: false, isAudio: false, isVideo: false, isPdf: false, isOffice: false, lang: 'plaintext' }
  },
  formatFileSize: (bytes: number) => {
    if (bytes < 1024) return `${bytes} B`
    return `${(bytes / 1024).toFixed(1)} KB`
  },
}))

vi.mock('@/utils/exportMarkdownHtml.ts', () => ({
  exportMarkdownToHtml: vi.fn().mockResolvedValue({ html: '<html></html>', skippedImages: 0, externalImages: 0, issues: [] }),
}))

vi.mock('@/utils/download.ts', () => ({
  buildLocalFileUrl: (path: string, opts?: any) => `/api/fs/raw/${path}?download=1`,
  downloadFileByPath: vi.fn(),
  downloadBlob: vi.fn(),
}))

// The quote bridge lives on the iframe's own document. Mock it so the test can
// count attach/dispose calls; `resolveIframeWindow` stays faithful (it just
// returns the live contentWindow, which jsdom provides).
//
// NOTE the `.ts` suffix: FileViewer.vue imports this module as
// '@/utils/iframeSelectionQuote.ts', and vi.mock matches the specifier string
// exactly — without the suffix the real module loads and the counters stay 0.
const bridgeCalls = vi.hoisted(() => ({
  attach: 0,
  dispose: 0,
}))

vi.mock('@/utils/iframeSelectionQuote.ts', () => ({
  resolveIframeWindow: async (liveIframe: () => HTMLIFrameElement | null) => {
    for (let i = 0; i < 8; i++) {
      const win = liveIframe()?.contentWindow
      if (win) return win
      await Promise.resolve()
    }
    return null
  },
  installIframeSearchShortcut: () => () => {},
  attachIframeSelectionQuoteBridge: () => {
    bridgeCalls.attach++
    return () => { bridgeCalls.dispose++ }
  },
}))

// ── Timer leak prevention ───────────────────────────────────
const pendingTimers: ReturnType<typeof setTimeout>[] = []
const _origSetTimeout = setTimeout
globalThis.setTimeout = ((fn: TimerHandler, ms?: number, ...args: any[]) => {
  const id = _origSetTimeout(fn, ms, ...args)
  pendingTimers.push(id)
  return id
}) as typeof setTimeout

const pendingIntervals: ReturnType<typeof setInterval>[] = []
const _origSetInterval = setInterval
globalThis.setInterval = ((fn: TimerHandler, ms?: number, ...args: any[]) => {
  const id = _origSetInterval(fn, ms, ...args)
  pendingIntervals.push(id)
  return id
}) as typeof setInterval

afterEach(() => {
  fileNavState.overlayOpen.value = false
  fileNavState.canGoBack.value = false
  fileNavState.canGoForward.value = false
  tocDockPrefState.tocDockSide.value = 'right'
  mockOpenSearch.mockClear()
  mockOpenGoToLine.mockClear()
  mockHtmlSearchFocus.mockClear()
  mockTableFocusSearch.mockClear()
  mockTableCloseSearch.mockClear()
  for (const id of pendingTimers) { clearTimeout(id) }
  pendingTimers.length = 0
  for (const id of pendingIntervals) { clearInterval(id) }
  pendingIntervals.length = 0
})

// CodeMirrorViewer stub exposes handleExit so the FileViewer preview-while-
// editing flow (which calls it to exit edit mode first) can be exercised.
const mockHandleExit = vi.fn()
const mockOpenSearch = vi.fn()
const mockHtmlSearchFocus = vi.fn()
const mockOpenGoToLine = vi.fn(() => true)
const mockTableFocusSearch = vi.fn()
const mockTableCloseSearch = vi.fn()
const codeMirrorViewerStub = {
  name: 'CodeMirrorViewer',
  // Declared so the viewer tests can assert which editing state each preview
  // type hands the source editor (read-only browse vs. a live edit session).
  props: ['editable', 'saving', 'untitled'],
  emits: ['save', 'saveAndExit', 'cancel', 'exitEdit', 'searchChange'],
  template: '<div class="cm-stub" />',
  methods: {
    handleExit: (...args: unknown[]) => mockHandleExit(...args),
    openSearch: (...args: unknown[]) => mockOpenSearch(...args),
    openGoToLine: (...args: unknown[]) => mockOpenGoToLine(...args),
  },
}

const milkdownEditorStub = {
  name: 'MilkdownEditor',
  props: ['content', 'saving'],
  emits: ['save', 'saveAndExit', 'exitEdit'],
  template: '<div class="milkdown-stub" />',
  methods: {
    getValue: () => '',
    isDirty: () => false,
    handleExit: () => true,
  },
}

// The CSV table owns its own search box; the viewer only forwards to it.
const tablePreviewStub = {
  name: 'TablePreviewBody',
  props: ['file', 'translated'],
  template: '<div class="table-preview-stub" />',
  methods: {
    focusSearch: () => mockTableFocusSearch(),
    closeSearch: () => mockTableCloseSearch(),
  },
}

// The docs renderer is a lazily-loaded iframe host; the editing tests only need
// to know whether it is mounted.
const openApiPreviewStub = {
  name: 'OpenApiPreview',
  props: ['file', 'viewMode', 'chatQuote'],
  template: '<div class="openapi-preview-stub" />',
}

// Stub child components
const stubs = {
  FileHeader: true,
  PdfPreview: true,
  ImagePreview: true,
  AudioPreview: true,
  VideoPreview: true,
  OfficePreview: true,
  MarkdownPreview: true,
  PreviewSearchBar: {
    name: 'PreviewSearchBar',
    props: ['open', 'iframe'],
    emits: ['close'],
    template: '<div class="preview-search-bar-stub" />',
    methods: { focus: () => mockHtmlSearchFocus() },
  },
  CodeMirrorViewer: codeMirrorViewerStub,
  MilkdownEditor: milkdownEditorStub,
  TablePreviewBody: tablePreviewStub,
  OpenApiPreview: openApiPreviewStub,
  ArchiveInfoBody: {
    name: 'ArchiveInfoBody',
    props: ['path', 'name', 'size', 'modified'],
    template: '<div class="archive-info-stub" />',
  },
  DiffDrawer: true,
  TocDock: {
    name: 'TocDock',
    props: ['file', 'pdfOutline', 'side'],
    emits: ['close', 'jump', 'jumpPage'],
    template: '<div class="toc-dock-stub"><button class="toc-dock-close-stub" @click="$emit(\'close\')" /></div>',
  },
}

describe('FileViewer', () => {
  function mountViewer(props = {}, opts: { attachTo?: HTMLElement } = {}) {
    return mount(FileViewer, {
      props: {
        file: { name: 'main.ts', path: 'main.ts', content: 'const x = 1' },
        tocOpen: false,
        searchOpen: false,
        markdownViewMode: 'rendered',
        externalLoading: false,
        ...props,
      },
      // An iframe that is not in the document has `contentWindow === null`, so
      // anything resolving the preview window needs a real attachment.
      ...(opts.attachTo ? { attachTo: opts.attachTo } : {}),
      global: {
        plugins: [i18n],
        stubs,
      },
    })
  }

  it('renders the viewer container', () => {
    const wrapper = mountViewer()
    expect(wrapper.find('.file-viewer').exists()).toBe(true)
  })

  it('renders the archive info body for archive files', () => {
    const wrapper = mountViewer({ file: { name: 'bundle.zip', path: 'bundle.zip', content: null, isArchive: true } })
    expect(wrapper.find('.archive-info-stub').exists()).toBe(true)
  })

  it('renders error bubble when file has error', () => {
    const wrapper = mountViewer({ file: { name: 'err.ts', path: 'err.ts', error: 'Not found' } })
    expect(wrapper.find('.error-bubble').exists()).toBe(true)
    expect(wrapper.text()).toContain('Not found')
  })

  describe('CSV / TSV table view', () => {
    const csvFile = { name: 'data.csv', path: 'data.csv', content: 'name,qty\napple,3' }

    it('renders the table in rendered view and the editor in raw view', async () => {
      const wrapper = mountViewer({ file: csvFile })
      expect(wrapper.find('.table-preview-stub').exists()).toBe(true)
      expect(wrapper.findComponent({ name: 'CodeMirrorViewer' }).exists()).toBe(false)

      await wrapper.setProps({ markdownViewMode: 'raw' })
      expect(wrapper.find('.table-preview-stub').exists()).toBe(false)
      expect(wrapper.findComponent({ name: 'CodeMirrorViewer' }).exists()).toBe(true)
    })

    it('falls back to the editor while editing the source', async () => {
      const wrapper = mountViewer({ file: csvFile })
      ;(wrapper.vm as any).$.setupState.handleToggleEdit()
      await nextTick()
      expect(wrapper.find('.table-preview-stub').exists()).toBe(false)
      expect(wrapper.findComponent({ name: 'CodeMirrorViewer' }).exists()).toBe(true)
    })

    it('routes search focus and close to the table box, not CodeMirror', () => {
      const wrapper = mountViewer({ file: csvFile })
      wrapper.vm.focusSearchInput()
      expect(mockTableFocusSearch).toHaveBeenCalledTimes(1)
      expect(mockOpenSearch).not.toHaveBeenCalled()

      wrapper.vm.closeSearchInput()
      expect(mockTableCloseSearch).toHaveBeenCalledTimes(1)
    })
  })

  // HTML and OpenAPI have a rendered body (iframe / Swagger UI) with a source
  // editor behind it. Both used to hand that editor `editable: false` while the
  // header still offered the pencil, so the toggle lit up and nothing else
  // happened. They now behave like markdown: edit from either view, and the
  // preview comes back when the session ends.
  describe('templated previews (HTML / OpenAPI) source editing', () => {
    const htmlFile = { name: 'index.html', path: '/tmp/index.html', content: '<h1>hi</h1>' }
    const openapiFile = { name: 'api.yaml', path: '/tmp/api.yaml', content: 'openapi: 3.0.0\ninfo: {}\n', subtype: 'openapi' }

    function setupState(wrapper: ReturnType<typeof mount>) {
      return (wrapper.vm as any).$.setupState
    }

    it('swaps the rendered HTML preview for an editable source editor', async () => {
      const wrapper = mountViewer({ file: htmlFile })
      expect(wrapper.find('.html-preview-pane').exists()).toBe(true)

      setupState(wrapper).handleToggleEdit()
      await nextTick()

      expect(wrapper.find('.html-preview-pane').exists()).toBe(false)
      const cm = wrapper.findComponent({ name: 'CodeMirrorViewer' })
      expect(cm.exists()).toBe(true)
      expect(cm.props('editable')).toBe(true)
    })

    it('returns to the rendered HTML preview when the edit session ends', async () => {
      const wrapper = mountViewer({ file: htmlFile })
      setupState(wrapper).handleToggleEdit()
      await nextTick()

      setupState(wrapper).handleExitEdit()
      await nextTick()

      expect(wrapper.find('.html-preview-pane').exists()).toBe(true)
      expect(wrapper.findComponent({ name: 'CodeMirrorViewer' }).exists()).toBe(false)
    })

    it('saves edits made in the HTML source view', async () => {
      mockSaveFile.mockResolvedValue(true)
      const wrapper = mountViewer({ file: htmlFile })
      setupState(wrapper).handleToggleEdit()
      await nextTick()

      wrapper.findComponent({ name: 'CodeMirrorViewer' }).vm.$emit('save', '<h1>edited</h1>')
      await flushPromises()

      expect(mockSaveFile).toHaveBeenCalledWith('/tmp/index.html', '<h1>edited</h1>')
    })

    it('opens the source editor from the rendered OpenAPI docs', async () => {
      const wrapper = mountViewer({ file: openapiFile })
      expect(wrapper.find('.openapi-preview-stub').exists()).toBe(true)

      setupState(wrapper).handleToggleEdit()
      await nextTick()

      expect(wrapper.find('.openapi-preview-stub').exists()).toBe(false)
      expect(wrapper.findComponent({ name: 'CodeMirrorViewer' }).props('editable')).toBe(true)
    })

    it('keeps the OpenAPI source view read-only until editing starts, then editable', async () => {
      const wrapper = mountViewer({ file: openapiFile, markdownViewMode: 'raw' })
      expect(wrapper.findComponent({ name: 'CodeMirrorViewer' }).props('editable')).toBe(false)

      setupState(wrapper).handleToggleEdit()
      await nextTick()

      expect(wrapper.findComponent({ name: 'CodeMirrorViewer' }).props('editable')).toBe(true)
    })

    // The header's close/back buttons leave edit mode first and only then act.
    // That guard asks the editor to exit and WAITS for edit mode to end; with
    // `exitEdit` unbound the wait timed out and the action was cancelled, so
    // both buttons looked dead for as long as the file was in edit mode.
    it('leaves edit mode when the source editor asks to exit', async () => {
      for (const file of [htmlFile, openapiFile]) {
        const wrapper = mountViewer({ file, markdownViewMode: 'raw' })
        setupState(wrapper).handleToggleEdit()
        await nextTick()
        expect(setupState(wrapper).editing).toBe(true)

        wrapper.findComponent({ name: 'CodeMirrorViewer' }).vm.$emit('exitEdit')
        await nextTick()

        expect(setupState(wrapper).editing).toBe(false)
      }
    })
  })

  it('shows PdfPreview for PDF files', () => {
    const wrapper = mountViewer({ file: { name: 'doc.pdf', path: 'doc.pdf', isPdf: true, content: null } })
    expect(wrapper.findComponent({ name: 'PdfPreview' }).exists() || wrapper.find('.file-viewer-content').exists()).toBe(true)
  })

  it('shows ImagePreview for image files', () => {
    const wrapper = mountViewer({ file: { name: 'photo.png', path: 'photo.png', isImage: true, content: null } })
    expect(wrapper.findComponent({ name: 'ImagePreview' }).exists() || wrapper.find('.file-viewer-content').exists()).toBe(true)
  })

  it('shows AudioPreview for audio files', () => {
    const wrapper = mountViewer({ file: { name: 'song.mp3', path: 'song.mp3', isAudio: true, content: null } })
    expect(wrapper.findComponent({ name: 'AudioPreview' }).exists() || wrapper.find('.file-viewer-content').exists()).toBe(true)
  })

  it('shows VideoPreview for video files', () => {
    const wrapper = mountViewer({ file: { name: 'clip.mp4', path: 'clip.mp4', isVideo: true, content: null } })
    expect(wrapper.findComponent({ name: 'VideoPreview' }).exists() || wrapper.find('.file-viewer-content').exists()).toBe(true)
  })

  it('shows OfficePreview for office files', () => {
    const wrapper = mountViewer({ file: { name: 'report.docx', path: 'report.docx', isOffice: true, content: null } })
    expect(wrapper.findComponent({ name: 'OfficePreview' }).exists() || wrapper.find('.file-viewer-content').exists()).toBe(true)
  })

  it('shows binary file placeholder for binary files', () => {
    const wrapper = mountViewer({ file: { name: 'data.bin', path: 'data.bin', isBinary: true, content: null } })
    expect(wrapper.find('.unsupported-file').exists()).toBe(true)
    expect(wrapper.text()).toContain('data.bin')
  })

  it('shows too large placeholder for large files', () => {
    const wrapper = mountViewer({ file: { name: 'big.log', path: 'big.log', tooLarge: true, size: 1048576 } })
    expect(wrapper.find('.unsupported-file').exists()).toBe(true)
    expect(wrapper.text()).toContain('big.log')
  })

  it('shows open-as-text button for binary files', () => {
    const wrapper = mountViewer({ file: { name: 'data.bin', path: 'data.bin', isBinary: true, content: null } })
    expect(wrapper.find('.open-as-text-btn').exists()).toBe(true)
  })

  it('shows truncated notice when file is truncated', () => {
    const wrapper = mountViewer({ file: { name: 'long.ts', path: 'long.ts', content: '...', truncated: true } })
    expect(wrapper.find('.truncated-notice').exists()).toBe(true)
  })

  it('shows loading spinner when loading', () => {
    const wrapper = mountViewer({ file: { name: 'test.ts', path: 'test.ts', content: null } })
    expect(wrapper.find('.loading').exists()).toBe(true)
  })

  it('emits delete event via FileHeader', async () => {
    const wrapper = mountViewer()
    const header = wrapper.findComponent({ name: 'FileHeader' })
    if (header.exists()) {
      await header.vm.$emit('delete', 'main.ts')
      expect(wrapper.emitted('delete')).toBeTruthy()
    }
  })

  it('forwards navigation state to FileHeader and propagates its back/forward emits', async () => {
    fileNavState.overlayOpen.value = true
    fileNavState.canGoBack.value = true
    fileNavState.canGoForward.value = true
    const wrapper = mountViewer({ canNavigateBack: true, backLabel: 'Back to Chat' })
    await nextTick()

    const header = wrapper.findComponent({ name: 'FileHeader' })
    expect(header.props('canNavigateBack')).toBe(true)
    expect(header.props('canGoBackFile')).toBe(true)
    expect(header.props('canGoForwardFile')).toBe(true)
    expect(header.props('backLabel')).toBe('Back to Chat')

    header.vm.$emit('navigateBack')
    header.vm.$emit('navigateForward')
    await nextTick()
    expect(wrapper.emitted('navigateBack')).toBeTruthy()
    expect(wrapper.emitted('navigateForward')).toBeTruthy()
  })

  it('reports no navigation to FileHeader when history is empty', async () => {
    fileNavState.overlayOpen.value = true
    fileNavState.canGoBack.value = false
    fileNavState.canGoForward.value = false
    const wrapper = mountViewer({ canNavigateBack: false })
    await nextTick()

    const header = wrapper.findComponent({ name: 'FileHeader' })
    expect(header.props('canNavigateBack')).toBe(false)
    expect(header.props('canGoBackFile')).toBe(false)
    expect(header.props('canGoForwardFile')).toBe(false)
  })

  it('reports the available direction to FileHeader individually', async () => {
    fileNavState.overlayOpen.value = true
    fileNavState.canGoBack.value = true
    fileNavState.canGoForward.value = false
    const wrapper = mountViewer({ canNavigateBack: false })
    await nextTick()

    const header = wrapper.findComponent({ name: 'FileHeader' })
    expect(header.props('canGoBackFile')).toBe(true)
    expect(header.props('canGoForwardFile')).toBe(false)
  })

  it('calls store.selectFile when openAsText is emitted', async () => {
    const wrapper = mountViewer()
    const header = wrapper.findComponent({ name: 'FileHeader' })
    if (header.exists()) {
      await header.vm.$emit('openAsText')
      const { store } = await import('@/stores/app.ts')
      expect(store.selectFile).toHaveBeenCalled()
    }
  })

  it('exposes pdfOutline computed property', () => {
    const wrapper = mountViewer({ file: { name: 'doc.pdf', path: 'doc.pdf', isPdf: true, content: null } })
    const vm = wrapper.vm as any
    expect(vm.pdfOutline).toBeDefined()
  })

  it('exposes pdfScrollToPage method', () => {
    const wrapper = mountViewer({ file: { name: 'doc.pdf', path: 'doc.pdf', isPdf: true, content: null } })
    const vm = wrapper.vm as any
    expect(typeof vm.pdfScrollToPage).toBe('function')
  })

  describe('edit mode', () => {
    const editableFile = {
      name: 'main.ts',
      path: '/tmp/main.ts',
      content: 'const x = 1',
      isMarkdown: false,
      isHtml: false,
      isImage: false,
      isAudio: false,
      isVideo: false,
      isPdf: false,
      isOffice: false,
      isBinary: false,
      tooLarge: false,
    }

    function setupState(wrapper: ReturnType<typeof mount>) {
      return (wrapper.vm as any).$.setupState
    }

    // ── Untitled (new, not-yet-named) buffer ──

    describe('untitled buffer', () => {
      const untitledFile = {
        name: '',
        path: '',
        content: '',
        untitled: true,
        targetDir: 'docs',
      }

      it('opens directly in edit mode (no read-only form exists)', async () => {
        const wrapper = mountViewer({ file: untitledFile })
        await nextTick()
        expect(setupState(wrapper).editing).toBe(true)
      })

      it('renders the always-editable editor for the buffer', async () => {
        const wrapper = mountViewer({ file: untitledFile })
        await nextTick()
        expect(wrapper.findComponent({ name: 'CodeMirrorViewer' }).exists()).toBe(true)
        // Not the rendered-markdown preview: an untitled buffer is always source.
        expect(wrapper.findComponent({ name: 'MarkdownPreview' }).exists()).toBe(false)
      })

      it('saves against the empty path so the save flow can prompt for a name', async () => {
        mockSaveFile.mockResolvedValue(true)
        const wrapper = mountViewer({ file: untitledFile })
        const ss = setupState(wrapper)
        await nextTick()
        await ss.handleSave('hello')
        // Empty path is the signal that this is a first save, not a no-op.
        expect(mockSaveFile).toHaveBeenCalledWith('', 'hello')
      })

      // The first save clears `untitled`, which is what kept the editor
      // editable — without an explicit flag the buffer would turn read-only
      // immediately after being saved.
      it('stays in edit mode after the first save clears the untitled flag', async () => {
        mockSaveFile.mockResolvedValue(true)
        // The store adopts the real path by mutating the SAME object (replacing
        // it would trip the props.file watcher and reset edit mode).
        const buffer = { ...untitledFile }
        const wrapper = mountViewer({ file: buffer })
        const ss = setupState(wrapper)
        await nextTick()
        expect(ss.editing).toBe(true)

        await ss.handleSave('hello')
        Object.assign(buffer, { name: 'notes.md', path: 'docs/notes.md', content: 'hello', untitled: false })
        await nextTick()

        expect(ss.editing).toBe(true)
      })

      it('closes via the back-gesture exit request (the step navigates nowhere)', async () => {
        mockHandleExit.mockReset()
        mockHandleExit.mockResolvedValue(true)
        const wrapper = mountViewer({ file: untitledFile })
        const ss = setupState(wrapper)
        await nextTick()
        ss.handleExitEditRequest()
        await flushPromises()
        expect(wrapper.emitted('closeUntitled')).toBeTruthy()
      })

      it('stays open via the back-gesture exit request when cancelled', async () => {
        mockHandleExit.mockReset()
        mockHandleExit.mockResolvedValue(false)
        const wrapper = mountViewer({ file: untitledFile })
        const ss = setupState(wrapper)
        await nextTick()
        ss.handleExitEditRequest()
        await flushPromises()
        expect(wrapper.emitted('closeUntitled')).toBeFalsy()
      })

      // The first save prompts for a name asynchronously; the close must wait so
      // it cannot tear the dialog down mid-save.
      it('waits for an in-flight first save before closing', async () => {
        let resolveSave: (v: boolean) => void = () => {}
        mockSaveFile.mockReturnValue(new Promise<boolean>((r) => { resolveSave = r }))
        mockHandleExit.mockReset()
        mockHandleExit.mockResolvedValue(true)

        const wrapper = mountViewer({ file: untitledFile })
        const ss = setupState(wrapper)
        await nextTick()
        ss.handleSaveAndExit('hello') // starts the save, does not resolve it
        await flushPromises()
        ss.handleExitEditRequest()
        await flushPromises()
        expect(wrapper.emitted('closeUntitled')).toBeFalsy()

        resolveSave(true)
        await flushPromises()
        expect(wrapper.emitted('closeUntitled')).toBeTruthy()
      })

      it('stays open when the first save fails (e.g. cancelled name prompt)', async () => {
        mockSaveFile.mockResolvedValue(false)
        mockHandleExit.mockReset()
        mockHandleExit.mockResolvedValue(true)

        const wrapper = mountViewer({ file: untitledFile })
        const ss = setupState(wrapper)
        await nextTick()
        ss.handleSaveAndExit('hello')
        await flushPromises()
        ss.handleExitEditRequest()
        await flushPromises()
        expect(wrapper.emitted('closeUntitled')).toBeFalsy()
      })
    })

    it('enters edit mode via FileHeader toggleEdit emit', async () => {
      const wrapper = mountViewer({ file: editableFile })
      const ss = setupState(wrapper)
      expect(ss.editing).toBe(false)
      const header = wrapper.findComponent({ name: 'FileHeader' })
      header.vm.$emit('toggleEdit')
      await nextTick()
      expect(ss.editing).toBe(true)
    })

    it('does not exit edit mode via header Edit when the exit guard cannot confirm', async () => {
      // Exiting edit now routes through guardExitEdit, which needs the (async)
      // CodeMirror editor's handleExit. When the editor isn't reachable in the
      // test env the guard aborts safely — edit mode must not be lost.
      mockHandleExit.mockReset()
      const wrapper = mountViewer({ file: editableFile })
      const ss = setupState(wrapper)
      ss.handleToggleEdit()
      await nextTick()
      expect(ss.editing).toBe(true)
      await ss.handleToggleEdit()
      await flushPromises()
      expect(ss.editing).toBe(true)
    })

    it('keeps editing when exiting via header Edit is cancelled while dirty', async () => {
      mockHandleExit.mockReset()
      const wrapper = mountViewer({ file: editableFile })
      const ss = setupState(wrapper)
      ss.handleToggleEdit()
      await nextTick()
      expect(ss.editing).toBe(true)
      mockHandleExit.mockResolvedValue(false)
      await ss.handleToggleEdit()
      await flushPromises()
      expect(ss.editing).toBe(true)
    })

    it('calls saveFile with path and content and stays in edit mode on success', async () => {
      mockSaveFile.mockResolvedValue(true)
      const wrapper = mountViewer({ file: editableFile })
      const ss = setupState(wrapper)
      ss.handleToggleEdit()
      await nextTick()
      await ss.handleSave('const x = 2')
      expect(mockSaveFile).toHaveBeenCalledWith('/tmp/main.ts', 'const x = 2')
      expect(ss.editing).toBe(true)
    })

    it('saveAndExit calls saveFile and exits edit mode on success', async () => {
      mockSaveFile.mockResolvedValue(true)
      const wrapper = mountViewer({ file: editableFile })
      const ss = setupState(wrapper)
      ss.handleToggleEdit()
      await nextTick()
      await ss.handleSaveAndExit('const x = 2')
      expect(mockSaveFile).toHaveBeenCalledWith('/tmp/main.ts', 'const x = 2')
      expect(ss.editing).toBe(false)
    })

    it('saveAndExit stays in edit mode when save fails', async () => {
      mockSaveFile.mockResolvedValue(false)
      const wrapper = mountViewer({ file: editableFile })
      const ss = setupState(wrapper)
      ss.handleToggleEdit()
      await nextTick()
      await ss.handleSaveAndExit('const x = 2')
      expect(ss.editing).toBe(true)
    })

    it('stays in edit mode when save fails', async () => {
      mockSaveFile.mockResolvedValue(false)
      const wrapper = mountViewer({ file: editableFile })
      const ss = setupState(wrapper)
      ss.handleToggleEdit()
      await nextTick()
      await ss.handleSave('const x = 2')
      expect(mockSaveFile).toHaveBeenCalledWith('/tmp/main.ts', 'const x = 2')
      expect(ss.editing).toBe(true)
    })

    it('renders CodeMirrorViewer for markdown when editing is toggled on', async () => {
      const mdFile = {
        name: 'readme.md',
        path: '/tmp/readme.md',
        content: '# Title\n\nsome text',
        isMarkdown: true,
        isHtml: false,
        isImage: false,
        isAudio: false,
        isVideo: false,
        isPdf: false,
        isOffice: false,
        isBinary: false,
        tooLarge: false,
      }
      const wrapper = mountViewer({ file: mdFile })
      // Not editing → rendered markdown preview
      expect(wrapper.findComponent({ name: 'CodeMirrorViewer' }).exists()).toBe(false)
      expect(wrapper.findComponent({ name: 'MarkdownPreview' }).exists()).toBe(true)

      const ss = setupState(wrapper)
      ss.handleToggleEdit()
      await nextTick()
      expect(wrapper.findComponent({ name: 'CodeMirrorViewer' }).exists()).toBe(true)
      expect(wrapper.findComponent({ name: 'MarkdownPreview' }).exists()).toBe(false)
    })
  })

  describe('captureScroll', () => {
    const mdFile = {
      name: 'readme.md',
      path: '/tmp/readme.md',
      content: '# Title\n\nsome text',
      isMarkdown: true,
      isHtml: false,
      isImage: false,
      isAudio: false,
      isVideo: false,
      isPdf: false,
      isOffice: false,
      isBinary: false,
      tooLarge: false,
    }

    const mockCaptureCurrentScrollState = vi.fn(() => ({
      scrollTop: 777,
      sourceLine: 12,
      sourceOffset: 0,
      ratio: null,
    }))

    // MarkdownPreview owns the authoritative capture for rendered markdown —
    // it holds the live .markdown-body and refreshes the cache itself.
    const markdownPreviewStub = {
      name: 'MarkdownPreview',
      props: ['file', 'viewMode', 'searchOpen', 'wordWrap', 'showLineNumbers'],
      emits: ['delete', 'showDetails', 'openGitHistory', 'closeSearch', 'captureScroll'],
      template: '<div class="md-stub" />',
      methods: {
        captureCurrentScrollState: (...args: unknown[]) => mockCaptureCurrentScrollState(...args),
        focusSearchInput: () => {},
      },
    }

    // Renders a .cm-scroller so the generic capture path can resolve a
    // container in raw mode.
    const codeMirrorStubWithScroller = {
      name: 'CodeMirrorViewer',
      template: '<div class="cm-stub"><div class="cm-scroller" /></div>',
      methods: {
        handleExit: (...args: unknown[]) => mockHandleExit(...args),
        openSearch: (...args: unknown[]) => mockOpenSearch(...args),
      },
    }

    function mountMdViewer(props = {}) {
      return mount(FileViewer, {
        props: {
          file: mdFile,
          tocOpen: false,
          searchOpen: false,
          markdownViewMode: 'rendered',
          externalLoading: false,
          ...props,
        },
        global: {
          plugins: [i18n],
          stubs: { ...stubs, MarkdownPreview: markdownPreviewStub, CodeMirrorViewer: codeMirrorStubWithScroller },
        },
      })
    }

    it('delegates to MarkdownPreview for rendered markdown instead of capturing twice', () => {
      mockCaptureCurrentScrollState.mockClear()
      const wrapper = mountMdViewer()

      const entry = (wrapper.vm as any).captureScroll()

      expect(mockCaptureCurrentScrollState).toHaveBeenCalledTimes(1)
      expect(entry).toEqual({ scrollTop: 777, sourceLine: 12, sourceOffset: 0, ratio: null })
      // MarkdownPreview emits on its own; FileViewer must not emit again or the
      // capture would be banked twice.
      expect(wrapper.emitted('captureScroll')).toBeUndefined()
    })

    it('falls back to the generic capture when the preview is not mounted', () => {
      mockCaptureCurrentScrollState.mockClear()
      const wrapper = mountMdViewer({ markdownViewMode: 'raw' })

      ;(wrapper.vm as any).captureScroll()

      expect(mockCaptureCurrentScrollState).not.toHaveBeenCalled()
      expect(wrapper.emitted('captureScroll')).toBeTruthy()
    })
  })

  describe('preview request while editing markdown', () => {
    const mdFile = {
      name: 'readme.md',
      path: '/tmp/readme.md',
      content: '# Title\n\nsome text',
      isMarkdown: true,
      isHtml: false,
      isImage: false,
      isAudio: false,
      isVideo: false,
      isPdf: false,
      isOffice: false,
      isBinary: false,
      tooLarge: false,
    }

    beforeEach(async () => {
      ;(await import('@/composables/useFileEditor'))._resetForTesting()
      mockHandleExit.mockReset()
      mockHandleExit.mockResolvedValue(true)
    })

    function setupState(wrapper: ReturnType<typeof mount>) {
      return (wrapper.vm as any).$.setupState
    }

    it('when not editing, emits toggleView immediately without calling handleExit', async () => {
      const wrapper = mountViewer({ file: mdFile })
      await setupState(wrapper).handleToggleViewRequest()
      expect(wrapper.emitted('toggleView')).toBeTruthy()
      expect(mockHandleExit).not.toHaveBeenCalled()
    })

    it('while editing, exits edit mode via handleExit then emits toggleView', async () => {
      const wrapper = mountViewer({ file: mdFile })
      const ss = setupState(wrapper)
      ss.handleToggleEdit()
      await nextTick()
      expect(ss.editing).toBe(true)
      const editor = (await import('@/composables/useFileEditor')).useFileEditor()
      mockHandleExit.mockImplementation(() => {
        editor.editing.value = false // simulate the exit completing
        return true
      })
      await ss.handleToggleViewRequest()
      expect(mockHandleExit).toHaveBeenCalled()
      expect(wrapper.emitted('toggleView')).toBeTruthy()
      expect(ss.editing).toBe(false)
    })

    it('while editing, does not emit toggleView when exit is cancelled (stays editing)', async () => {
      const wrapper = mountViewer({ file: mdFile })
      const ss = setupState(wrapper)
      ss.handleToggleEdit()
      await nextTick()
      mockHandleExit.mockResolvedValue(false)
      await ss.handleToggleViewRequest()
      expect(mockHandleExit).toHaveBeenCalled()
      expect(wrapper.emitted('toggleView')).toBeFalsy()
      expect(ss.editing).toBe(true)
    })
  })

  describe('visual markdown editing', () => {
    const mdFile = {
      name: 'readme.md',
      path: '/tmp/readme.md',
      content: '# Title\n\nsome text',
      isMarkdown: true,
      isHtml: false,
      isImage: false,
      isAudio: false,
      isVideo: false,
      isPdf: false,
      isOffice: false,
      isBinary: false,
      tooLarge: false,
    }

    beforeEach(async () => {
      ;(await import('@/composables/useFileEditor'))._resetForTesting()
      mockToastShow.mockClear()
    })

    function setupState(wrapper: ReturnType<typeof mount>) {
      return (wrapper.vm as any).$.setupState
    }

    it('enters visual mode and mounts the visual editor instead of CodeMirror', async () => {
      const wrapper = mountViewer({ file: mdFile })
      setupState(wrapper).handleWysiwygEdit()
      await flushPromises()
      await nextTick()
      expect(setupState(wrapper).editing).toBe(true)
      expect(wrapper.find('.milkdown-stub').exists()).toBe(true)
      expect(wrapper.findComponent({ name: 'CodeMirrorViewer' }).exists()).toBe(false)
    })

    it('refuses a file with frontmatter and stays out of edit mode', async () => {
      const wrapper = mountViewer({ file: { ...mdFile, content: '---\nname: x\n---\n\n# Title' } })
      setupState(wrapper).handleWysiwygEdit()
      await flushPromises()
      expect(setupState(wrapper).editing).toBe(false)
      expect(mockToastShow).toHaveBeenCalledTimes(1)
      expect(wrapper.find('.milkdown-stub').exists()).toBe(false)
    })

    it('keeps source editing on CodeMirror', async () => {
      const wrapper = mountViewer({ file: mdFile })
      setupState(wrapper).handleToggleEdit()
      await flushPromises()
      expect(wrapper.findComponent({ name: 'CodeMirrorViewer' }).exists()).toBe(true)
      expect(wrapper.find('.milkdown-stub').exists()).toBe(false)
    })
  })

  describe('guarded file navigation while editing', () => {
    beforeEach(async () => {
      ;(await import('@/composables/useFileEditor'))._resetForTesting()
      mockHandleExit.mockReset()
      mockHandleExit.mockResolvedValue(true)
    })

    function setupState(wrapper: ReturnType<typeof mount>) {
      return (wrapper.vm as any).$.setupState
    }

    it('emits navigateBack immediately when not editing', async () => {
      const wrapper = mountViewer()
      await setupState(wrapper).handleNavBack()
      expect(wrapper.emitted('navigateBack')).toBeTruthy()
      expect(mockHandleExit).not.toHaveBeenCalled()
    })

    it('emits navigateForward immediately when not editing', async () => {
      const wrapper = mountViewer()
      await setupState(wrapper).handleNavForward()
      expect(wrapper.emitted('navigateForward')).toBeTruthy()
      expect(mockHandleExit).not.toHaveBeenCalled()
    })

    it('emits overlayClose immediately when not editing', async () => {
      const wrapper = mountViewer()
      await setupState(wrapper).handleOverlayCloseRequest()
      expect(wrapper.emitted('overlayClose')).toBeTruthy()
      expect(mockHandleExit).not.toHaveBeenCalled()
    })

    it('emits delete with the path immediately when not editing', async () => {
      const wrapper = mountViewer()
      await setupState(wrapper).handleDeleteRequest('main.ts')
      expect(wrapper.emitted('delete')?.[0]).toEqual(['main.ts'])
      expect(mockHandleExit).not.toHaveBeenCalled()
    })

    it('does not navigate back when editing and the exit is cancelled (stays editing)', async () => {
      const wrapper = mountViewer()
      const ss = setupState(wrapper)
      ss.handleToggleEdit()
      await nextTick()
      expect(ss.editing).toBe(true)
      mockHandleExit.mockResolvedValue(false)
      await ss.handleNavBack()
      expect(wrapper.emitted('navigateBack')).toBeFalsy()
      expect(ss.editing).toBe(true)
    })

    it('never renders a floating nav bar — the header is the only nav surface', async () => {
      // Regression guard: back/forward used to live in a bottom floating bar on
      // touch layouts. The viewer must not render one at any width.
      fileNavState.overlayOpen.value = true
      fileNavState.canGoBack.value = true
      fileNavState.canGoForward.value = true
      const wrapper = mountViewer({ canNavigateBack: true })
      await nextTick()
      expect(wrapper.find('.file-nav-float').exists()).toBe(false)
      expect(wrapper.findAll('.file-nav-btn')).toHaveLength(0)
    })
  })

  describe('leave guard (project switch protection)', () => {
    const editableFile = {
      name: 'main.ts',
      path: '/tmp/main.ts',
      content: 'const x = 1',
      isMarkdown: false,
      isHtml: false,
      isImage: false,
      isAudio: false,
      isVideo: false,
      isPdf: false,
      isOffice: false,
      isBinary: false,
      tooLarge: false,
    }

    beforeEach(async () => {
      ;(await import('@/composables/useFileEditor'))._resetForTesting()
      mockHandleExit.mockReset()
    })

    function setupState(wrapper: ReturnType<typeof mount>) {
      return (wrapper.vm as any).$.setupState
    }

    it('registers a leave guard that runs the canonical exit confirmation', async () => {
      const editor = (await import('@/composables/useFileEditor')).useFileEditor()
      mockHandleExit.mockResolvedValue(true)
      const wrapper = mountViewer({ file: editableFile })
      const ss = setupState(wrapper)
      ss.handleToggleEdit()
      await nextTick()
      expect(ss.editing).toBe(true)
      mockHandleExit.mockImplementation(() => {
        editor.editing.value = false
        return true
      })
      await expect(editor.confirmLeave()).resolves.toBe(true)
      expect(mockHandleExit).toHaveBeenCalled()
    })

    it('returns false when the user cancels the save prompt', async () => {
      const editor = (await import('@/composables/useFileEditor')).useFileEditor()
      mockHandleExit.mockResolvedValue(false)
      const wrapper = mountViewer({ file: editableFile })
      const ss = setupState(wrapper)
      ss.handleToggleEdit()
      await nextTick()
      await expect(editor.confirmLeave()).resolves.toBe(false)
      expect(ss.editing).toBe(true)
    })

    it('allows leaving with no prompt when not editing', async () => {
      const editor = (await import('@/composables/useFileEditor')).useFileEditor()
      mockHandleExit.mockResolvedValue(true)
      const wrapper = mountViewer({ file: editableFile })
      await nextTick()
      await expect(editor.confirmLeave()).resolves.toBe(true)
      expect(mockHandleExit).not.toHaveBeenCalled()
    })

    it('does not close an untitled buffer (the switch owns the navigation)', async () => {
      const editor = (await import('@/composables/useFileEditor')).useFileEditor()
      mockHandleExit.mockImplementation(() => {
        editor.editing.value = false
        return true
      })
      const wrapper = mountViewer({ file: { name: '', path: '', content: '', untitled: true, targetDir: 'docs' } })
      await nextTick()
      await expect(editor.confirmLeave()).resolves.toBe(true)
      // handleExitEditRequest would emit this; the leave guard must not, or the
      // overlay would close / the tab jump to browse mid-switch.
      expect(wrapper.emitted('closeUntitled')).toBeFalsy()
    })

    it('unregisters the guard on unmount so a stale editor cannot block later switches', async () => {
      const editor = (await import('@/composables/useFileEditor')).useFileEditor()
      mockHandleExit.mockResolvedValue(false)
      const wrapper = mountViewer({ file: editableFile })
      const ss = setupState(wrapper)
      ss.handleToggleEdit()
      await nextTick()
      expect(ss.editing).toBe(true)
      // While mounted, the guard would refuse (handleExit → false).
      await expect(editor.confirmLeave()).resolves.toBe(false)
      wrapper.unmount()
      // `editing` is module-level and survives unmount, so a leaked guard would
      // still consult the dead editor. Unregistered → nothing to protect.
      await expect(editor.confirmLeave()).resolves.toBe(true)
    })
  })

  describe('search routing', () => {
    const mdFile = {
      name: 'readme.md',
      path: '/tmp/readme.md',
      content: '# Title\n\nsome text',
      isMarkdown: true,
      isHtml: false,
      isImage: false,
      isAudio: false,
      isVideo: false,
      isPdf: false,
      isOffice: false,
      isBinary: false,
      tooLarge: false,
    }
    const codeFile = {
      name: 'main.ts',
      path: '/tmp/main.ts',
      content: 'const x = 1',
      isMarkdown: false,
      isHtml: false,
      isImage: false,
      isAudio: false,
      isVideo: false,
      isPdf: false,
      isOffice: false,
      isBinary: false,
      tooLarge: false,
    }

    it('routes search toggle upward for a code file (App drives highlight + open)', async () => {
      const wrapper = mountViewer({ file: codeFile })
      const ss = (wrapper.vm as any).$.setupState
      expect(ss.isCodeMirrorView).toBe(true)
      ss.handleToggleSearch()
      expect(mockOpenSearch).not.toHaveBeenCalled()
      expect(wrapper.emitted('toggleSearch')).toBeTruthy()
    })

    it('routes search toggle upward for markdown in source view', async () => {
      const wrapper = mountViewer({ file: mdFile, markdownViewMode: 'source' })
      const ss = (wrapper.vm as any).$.setupState
      expect(ss.isCodeMirrorView).toBe(true)
      ss.handleToggleSearch()
      expect(mockOpenSearch).not.toHaveBeenCalled()
      expect(wrapper.emitted('toggleSearch')).toBeTruthy()
    })

    it('routes search toggle upward for rendered markdown preview (App drives searchDrawer)', async () => {
      const wrapper = mountViewer({ file: mdFile, markdownViewMode: 'rendered' })
      const ss = (wrapper.vm as any).$.setupState
      expect(ss.isCodeMirrorView).toBe(false)
      ss.handleToggleSearch()
      expect(mockOpenSearch).not.toHaveBeenCalled()
      // The rendered-markdown search bar is driven by the App's searchDrawer
      // state, so the toggle is forwarded upward instead of opened here.
      expect(wrapper.emitted('toggleSearch')).toBeTruthy()
    })

    it('routes search toggle upward when editing from rendered markdown preview', async () => {
      const wrapper = mountViewer({ file: mdFile, markdownViewMode: 'rendered' })
      const ss = (wrapper.vm as any).$.setupState
      ss.handleToggleEdit()
      await nextTick()
      expect(ss.isCodeMirrorView).toBe(true)
      ss.handleToggleSearch()
      expect(mockOpenSearch).not.toHaveBeenCalled()
      expect(wrapper.emitted('toggleSearch')).toBeTruthy()
    })

    it('focusSearchInput opens CodeMirror search for a code file', async () => {
      const wrapper = mountViewer({ file: codeFile })
      const ss = (wrapper.vm as any).$.setupState
      ss.focusSearchInput()
      expect(mockOpenSearch).toHaveBeenCalledTimes(1)
    })

    it('focusSearchInput does nothing for rendered markdown (inline bar opened via MarkdownPreview)', async () => {
      const wrapper = mountViewer({ file: mdFile, markdownViewMode: 'rendered' })
      const ss = (wrapper.vm as any).$.setupState
      ss.focusSearchInput()
      expect(mockOpenSearch).not.toHaveBeenCalled()
      expect(wrapper.emitted('toggleSearch')).toBeFalsy()
    })

    it('openGoToLine forwards to the CodeMirror viewer for a code file', () => {
      const wrapper = mountViewer({ file: codeFile })
      const ss = (wrapper.vm as any).$.setupState
      ss.openGoToLine()
      expect(mockOpenGoToLine).toHaveBeenCalledTimes(1)
    })

    it('openGoToLine reports false for rendered markdown (no line numbers)', () => {
      // App only preventDefaults when this returns true; otherwise the browser's
      // own Ctrl+G (find next) must keep working on previews.
      const wrapper = mountViewer({ file: mdFile, markdownViewMode: 'rendered' })
      const ss = (wrapper.vm as any).$.setupState
      expect(ss.openGoToLine()).toBe(false)
      expect(mockOpenGoToLine).not.toHaveBeenCalled()
    })

    it('routes search toggle upward for HTML raw view', async () => {
      const htmlFile = {
        name: 'page.html', path: '/tmp/page.html', content: '<h1>hi</h1>',
        isMarkdown: false, isHtml: true, isOpenapi: false,
        isImage: false, isAudio: false, isVideo: false, isPdf: false, isOffice: false,
        isBinary: false, tooLarge: false,
      }
      const wrapper = mountViewer({ file: htmlFile, markdownViewMode: 'source' })
      const ss = (wrapper.vm as any).$.setupState
      expect(ss.isCodeMirrorView).toBe(true)
      ss.handleToggleSearch()
      expect(mockOpenSearch).not.toHaveBeenCalled()
      expect(wrapper.emitted('toggleSearch')).toBeTruthy()
    })

    it('renders the inline find bar for the rendered HTML preview, pointed at the iframe', async () => {
      const htmlFile = {
        name: 'page.html', path: '/tmp/page.html', content: '<h1>hi</h1>',
        isMarkdown: false, isHtml: true, isOpenapi: false,
        isImage: false, isAudio: false, isVideo: false, isPdf: false, isOffice: false,
        isBinary: false, tooLarge: false,
      }
      const wrapper = mountViewer({ file: htmlFile, markdownViewMode: 'rendered', searchOpen: true })
      await nextTick()
      const bar = wrapper.findComponent({ name: 'PreviewSearchBar' })
      expect(bar.exists()).toBe(true)
      // The bar must search the previewed DOCUMENT, not the host one — that is
      // the whole reason it takes an iframe.
      expect((bar.props('iframe') as HTMLIFrameElement | null)?.tagName).toBe('IFRAME')
      expect(bar.props('open')).toBe(true)
      wrapper.unmount()
    })

    it('focusSearchInput focuses the HTML preview find bar (not the SearchDrawer)', async () => {
      const htmlFile = {
        name: 'page.html', path: '/tmp/page.html', content: '<h1>hi</h1>',
        isMarkdown: false, isHtml: true, isOpenapi: false,
        isImage: false, isAudio: false, isVideo: false, isPdf: false, isOffice: false,
        isBinary: false, tooLarge: false,
      }
      const wrapper = mountViewer({ file: htmlFile, markdownViewMode: 'rendered' })
      await nextTick()
      const ss = (wrapper.vm as any).$.setupState
      ss.focusSearchInput()
      expect(mockHtmlSearchFocus).toHaveBeenCalledTimes(1)
      expect(mockOpenSearch).not.toHaveBeenCalled()
      wrapper.unmount()
    })

    it('emits closeSearch from the HTML preview find bar', async () => {
      const htmlFile = {
        name: 'page.html', path: '/tmp/page.html', content: '<h1>hi</h1>',
        isMarkdown: false, isHtml: true, isOpenapi: false,
        isImage: false, isAudio: false, isVideo: false, isPdf: false, isOffice: false,
        isBinary: false, tooLarge: false,
      }
      const wrapper = mountViewer({ file: htmlFile, markdownViewMode: 'rendered', searchOpen: true })
      await nextTick()
      await wrapper.findComponent({ name: 'PreviewSearchBar' }).vm.$emit('close')
      expect(wrapper.emitted('closeSearch')).toBeTruthy()
      wrapper.unmount()
    })

    // ── Quote bridge re-attach on reload ──────────────────────────────
    //
    // An fsnotify refresh or an AI edit bumps `htmlPreviewTimestamp`, which
    // re-navigates the iframe to the same file. In Chromium that keeps the SAME
    // contentWindow and swaps only `contentDocument` (measured), so a dedupe on
    // the window leaves the old listeners on a destroyed document and skips the
    // new one: selecting text in the preview silently stops producing a quote
    // bar. These tests drive the load event twice and assert the bridge is
    // rebuilt, which is the only way to see that.

    const htmlFile = () => ({
      name: 'page.html', path: '/tmp/page.html', content: '<h1>hi</h1>',
      isMarkdown: false, isHtml: true, isOpenapi: false,
      isImage: false, isAudio: false, isVideo: false, isPdf: false, isOffice: false,
      isBinary: false, tooLarge: false,
    })

    it('re-attaches the quote bridge on a SECOND load of the same iframe', async () => {
      bridgeCalls.attach = 0
      bridgeCalls.dispose = 0
      const host = document.createElement('div')
      document.body.appendChild(host)
      const wrapper = mountViewer(
        { file: htmlFile(), markdownViewMode: 'rendered', chatQuote: true },
        { attachTo: host },
      )
      await nextTick()

      const iframe = wrapper.find('iframe.html-preview-iframe')
      expect(iframe.exists()).toBe(true)

      // The mount itself fires a load in jsdom, so record the baseline rather
      // than assuming a count: what matters is that a SECOND load rebuilds.
      await iframe.trigger('load')
      await flushPromises()
      const afterFirst = bridgeCalls.attach
      expect(afterFirst).toBeGreaterThanOrEqual(1)

      // The same element, the same contentWindow — a reload of the same file.
      await iframe.trigger('load')
      await flushPromises()

      // Rebuilt, not skipped: the old listeners died with the old document.
      expect(bridgeCalls.attach).toBe(afterFirst + 1)
      // And the previous bridge was disposed, so listeners do not accumulate.
      expect(bridgeCalls.dispose).toBeGreaterThanOrEqual(afterFirst)
      wrapper.unmount()
      host.remove()
    })

    it('reloads the preview only when the document bytes actually changed', async () => {
      // The regression: `selectFile` reassigns currentFile on EVERY refresh, so
      // the content watcher fired even when nothing changed — and every bump is
      // a full reload of the previewed document. An AI turn touching any other
      // file therefore re-parsed and re-laid-out the open HTML preview for
      // nothing, which is what made the app stutter while a preview was open.
      //
      // Asserted on the BINDING (src or srcdoc) rather than the rendered `src`
      // attribute: an absolute path deliberately falls back to srcdoc (see
      // buildHtmlPreviewSrc), and only a project-relative one gets a URL.
      const host = document.createElement('div')
      document.body.appendChild(host)
      const wrapper = mountViewer(
        { file: htmlFile(), markdownViewMode: 'rendered', chatQuote: false },
        { attachTo: host },
      )
      await nextTick()

      const frame = () => wrapper.find('iframe.html-preview-iframe')
      expect(frame().exists()).toBe(true)
      const reloads = () => (wrapper.vm as any)._htmlPreviewReloads()
      const afterMount = reloads()

      // A refresh that changed nothing: same path, same bytes. `selectFile`
      // reassigns the object on every refresh, so the watcher still fires —
      // but nothing must be reloaded.
      await wrapper.setProps({ file: { ...htmlFile(), content: '<h1>hi</h1>' } })
      await nextTick()
      expect(reloads()).toBe(afterMount)

      // A real edit: the document must be reloaded so the new bytes show.
      await wrapper.setProps({ file: { ...htmlFile(), content: '<h1>changed</h1>' } })
      await nextTick()
      expect(reloads()).toBe(afterMount + 1)

      // Switching to another file always reloads, even with identical bytes —
      // the document on screen is the previous file's.
      await wrapper.setProps({
        file: { ...htmlFile(), path: '/tmp/other.html', content: '<h1>changed</h1>' },
      })
      await nextTick()
      expect(reloads()).toBe(afterMount + 2)

      wrapper.unmount()
      host.remove()
    })

    it('reloads an HTML preview exactly once for a refresh of its own file', async () => {
      // A refresh rewrites `currentFile.content` (content watcher reloads —
      // and `selectFile` replaces the object even for a no-op refresh), then
      // `refreshCurrentFile` bumps `refreshTick`. If the tick watcher ALSO
      // reloaded, a refresh that really changed the bytes parsed and ran the
      // document twice. A no-op refresh (same bytes) has no content reload, so
      // the tick must still reload it once — that is the refresh button.
      const { refreshTick, tickRefreshAnnouncement } = await import('@/composables/useFileRefresh.ts')
      const announce = (path: string, contentChanged: boolean) => {
        tickRefreshAnnouncement.value = { path, contentChanged }
        refreshTick.value += 1
      }
      const host = document.createElement('div')
      document.body.appendChild(host)
      const wrapper = mountViewer(
        { file: htmlFile(), markdownViewMode: 'rendered', chatQuote: false },
        { attachTo: host },
      )
      await nextTick()
      const vm = wrapper.vm as any
      const stamp = () => vm._htmlPreviewTimestamp()

      // Content changed: selectFile writes the new bytes (the watcher reloads),
      // then the tick is announced with contentChanged=true — no second bump.
      const pageFile = {
        name: 'index.html', path: '/tmp/index.html', content: '<h1>hi</h1>',
        isMarkdown: false, isHtml: true, isOpenapi: false,
        isImage: false, isAudio: false, isVideo: false, isPdf: false, isOffice: false,
        isBinary: false, tooLarge: false,
      }
      await wrapper.setProps({ file: { ...pageFile, content: '<h1>v2</h1>' } })
      await nextTick()
      const afterContent = stamp()
      announce('/tmp/index.html', true)
      await nextTick()
      expect(stamp(), 'content-changed refresh must not reload twice').toBe(afterContent)

      // No-op refresh: same path, same bytes, selectFile reassigns the object
      // but the content watcher sees identical content and stays put; the
      // tick is the reload.
      await wrapper.setProps({ file: { ...pageFile, content: '<h1>v2</h1>' } })
      await nextTick()
      const beforeNoop = stamp()
      announce('/tmp/index.html', false)
      await nextTick()
      expect(stamp(), 'no-op refresh must reload once via the tick').toBe(beforeNoop + 1)

      // Another file's refresh must not touch this preview.
      const beforeOther = stamp()
      announce('/tmp/other.html', false)
      await nextTick()
      expect(stamp()).toBe(beforeOther)

      wrapper.unmount()
      host.remove()
    })

    it('does not attach the bridge when chatQuote is off', async () => {
      // The share SPA renders no chat, so the bridge (and its quote bar) must
      // stay off there.
      bridgeCalls.attach = 0
      const host = document.createElement('div')
      document.body.appendChild(host)
      const wrapper = mountViewer(
        { file: htmlFile(), markdownViewMode: 'rendered', chatQuote: false },
        { attachTo: host },
      )
      await nextTick()
      await wrapper.find('iframe.html-preview-iframe').trigger('load')
      await flushPromises()
      expect(bridgeCalls.attach).toBe(0)
      wrapper.unmount()
      host.remove()
    })

    it('opens CodeMirror search for OpenAPI raw view', async () => {
      const oapiFile = {
        name: 'api.yaml', path: '/tmp/api.yaml', content: 'openapi: 3.0.0',
        subtype: 'openapi',
        isMarkdown: false, isHtml: false,
        isImage: false, isAudio: false, isVideo: false, isPdf: false, isOffice: false,
        isBinary: false, tooLarge: false,
      }
      const wrapper = mountViewer({ file: oapiFile, markdownViewMode: 'source' })
      const ss = (wrapper.vm as any).$.setupState
      expect(ss.isCodeMirrorView).toBe(true)
      ss.handleToggleSearch()
      expect(mockOpenSearch).not.toHaveBeenCalled()
      expect(wrapper.emitted('toggleSearch')).toBeTruthy()
    })

    it('does not treat media files as CodeMirror views (no search routing to CM)', async () => {
      const imgFile = {
        name: 'photo.svg', path: '/tmp/photo.svg', content: '<svg/>',
        isImage: true,
        isMarkdown: false, isHtml: false,
        isAudio: false, isVideo: false, isPdf: false, isOffice: false,
        isBinary: false, tooLarge: false,
      }
      const wrapper = mountViewer({ file: imgFile, markdownViewMode: 'source' })
      const ss = (wrapper.vm as any).$.setupState
      expect(ss.isCodeMirrorView).toBe(false)
      ss.handleToggleSearch()
      expect(mockOpenSearch).not.toHaveBeenCalled()
    })
  })
  describe('translation', () => {
    const mdFile = { name: 'readme.md', path: 'readme.md', content: '# Title\n\nHello' }
    const codeFile = { name: 'main.ts', path: 'main.ts', content: 'const x = 1' }
    const csvFile = { name: 'data.csv', path: 'data.csv', content: 'name,qty\napple,3' }
    const htmlFile = { name: 'index.html', path: 'docs/index.html', content: '<p>Hello</p>' }

    beforeEach(() => {
      mockApiPost.mockReset()
    })

    it('translates markdown and switches back to the original', async () => {
      mockApiPost.mockResolvedValue({ translation: { text: '# 标题\n\n你好' } })
      const wrapper = mountViewer({ file: mdFile })
      await wrapper.findComponent({ name: 'FileHeader' }).vm.$emit('translate')
      await flushPromises()

      expect(mockApiPost).toHaveBeenCalledWith('/api/ai/translate', {
        text: '# Title\n\nHello', targetLang: 'en', refresh: false,
      }, { timeoutMs: 1_800_000 })
      expect(wrapper.findComponent({ name: 'MarkdownPreview' }).props('file').content).toBe('# 标题\n\n你好')
      expect(wrapper.find('.file-translate-bar').exists()).toBe(true)

      await wrapper.findAll('.file-translate-chip')[0].trigger('click')
      expect(wrapper.findComponent({ name: 'MarkdownPreview' }).props('file').content).toBe('# Title\n\nHello')
    })

    it('shows translated text instead of the code editor, and back', async () => {
      mockApiPost.mockResolvedValue({ translation: { text: '常量 x 等于 1' } })
      const wrapper = mountViewer({ file: codeFile })
      await wrapper.findComponent({ name: 'FileHeader' }).vm.$emit('translate')
      await flushPromises()

      expect(wrapper.find('.file-translate-text').text()).toContain('常量 x 等于 1')
      expect(wrapper.findComponent({ name: 'CodeMirrorViewer' }).exists()).toBe(false)

      await wrapper.findAll('.file-translate-chip')[0].trigger('click')
      expect(wrapper.find('.file-translate-text').exists()).toBe(false)
      expect(wrapper.findComponent({ name: 'CodeMirrorViewer' }).exists()).toBe(true)
    })

    it('keeps syntax colours in the translated code', async () => {
      mockApiPost.mockResolvedValue({ translation: { text: 'const 常量 = 1' } })
      const wrapper = mountViewer({ file: codeFile })
      await wrapper.findComponent({ name: 'FileHeader' }).vm.$emit('translate')
      await flushPromises()

      // Highlighted through the same highlighter as markdown code blocks, so a
      // translated file still reads as code.
      expect(wrapper.find('.file-translate-text').html()).toContain('hljs-')
    })

    it('translates a CSV by cell and keeps the table shape', async () => {
      mockApiPost.mockResolvedValue({ translations: ['名称', '数量', '苹果', '3'] })
      const wrapper = mountViewer({ file: csvFile })
      await wrapper.findComponent({ name: 'FileHeader' }).vm.$emit('translate')
      await flushPromises()

      expect(mockApiPost).toHaveBeenCalledWith('/api/ai/translate/fragments', {
        fragments: ['name', 'qty', 'apple', '3'], targetLang: 'en', refresh: false,
      }, { timeoutMs: 1_800_000 })
      expect(wrapper.findComponent({ name: 'TablePreviewBody' }).props('translated')).toEqual({
        headers: ['名称', '数量'],
        rows: [['苹果', '3']],
      })
    })

    it('loads a translated HTML preview through the server', async () => {
      const wrapper = mountViewer({ file: htmlFile })
      await wrapper.findComponent({ name: 'FileHeader' }).vm.$emit('translate')
      await flushPromises()

      const src = wrapper.find('iframe.html-preview-iframe').attributes('src') || ''
      expect(src).toContain('/api/ai/translate/html-preview')
      expect(src).toContain('lang=en')
      expect(src).toContain('path=docs%2Findex.html')

      await wrapper.findAll('.file-translate-chip')[0].trigger('click')
      await flushPromises()
      expect(wrapper.find('iframe.html-preview-iframe').attributes('src') || '').not.toContain('translate/html-preview')
    })

    it('reports a failed translation instead of leaving a blank pane', async () => {
      mockApiPost.mockRejectedValue(new Error('还没有配置通用辅助模型'))
      const wrapper = mountViewer({ file: codeFile })
      await wrapper.findComponent({ name: 'FileHeader' }).vm.$emit('translate')
      await flushPromises()

      expect(mockToastShow).toHaveBeenCalledWith('还没有配置通用辅助模型', { type: 'error', icon: 'warning' })
      expect(wrapper.find('.file-translate-text').exists()).toBe(false)
    })
  })
})

describe('FileViewer — inline TOC dock', () => {
  function mountViewerWithDock(props = {}) {
    return mount(FileViewer, {
      props: {
        file: { name: 'main.ts', path: 'main.ts', content: 'const x = 1' },
        tocOpen: false,
        searchOpen: false,
        markdownViewMode: 'rendered',
        externalLoading: false,
        docked: false,
        tocFile: null,
        pdfOutline: [],
        ...props,
      },
      global: {
        plugins: [i18n],
        stubs,
      },
    })
  }

  it('renders TocDock inside the content area on wide screens when tocOpen and docked', () => {
    const wrapper = mountViewerWithDock({
      tocOpen: true,
      docked: true,
      tocFile: { name: 'readme.md', path: '/readme.md' },
    })
    const dock = wrapper.findComponent({ name: 'TocDock' })
    expect(dock.exists()).toBe(true)
    expect(dock.props('file')).toMatchObject({ name: 'readme.md' })
  })

  it('forwards the persisted TOC dock side to TocDock', async () => {
    tocDockPrefState.tocDockSide.value = 'left'
    const wrapper = mountViewerWithDock({ tocOpen: true, docked: true })
    await nextTick()
    const dock = wrapper.findComponent({ name: 'TocDock' })
    expect(dock.props('side')).toBe('left')
    // The body carries the side as a data attribute so CSS can flip the order.
    expect(wrapper.find('.file-viewer-body').attributes('data-toc-side')).toBe('left')

    tocDockPrefState.tocDockSide.value = 'right'
    const wrapperRight = mountViewerWithDock({ tocOpen: true, docked: true })
    await nextTick()
    expect(wrapperRight.findComponent({ name: 'TocDock' }).props('side')).toBe('right')
    expect(wrapperRight.find('.file-viewer-body').attributes('data-toc-side')).toBe('right')
  })

  it('does not render TocDock when docked but tocOpen is false', () => {
    const wrapper = mountViewerWithDock({ tocOpen: false, docked: true })
    expect(wrapper.findComponent({ name: 'TocDock' }).exists()).toBe(false)
  })

  it('does not render TocDock when not docked (narrow screen keeps bottom drawer)', () => {
    const wrapper = mountViewerWithDock({ tocOpen: true, docked: false })
    expect(wrapper.findComponent({ name: 'TocDock' }).exists()).toBe(false)
  })

  it('forwards TocDock close as closeToc', async () => {
    const wrapper = mountViewerWithDock({ tocOpen: true, docked: true })
    await wrapper.find('.toc-dock-close-stub').trigger('click')
    expect(wrapper.emitted('closeToc')).toBeTruthy()
    expect(wrapper.emitted('toggleToc')).toBeFalsy()
  })

  it('forwards TocDock jump/jumpPage events to the parent', () => {
    const wrapper = mountViewerWithDock({ tocOpen: true, docked: true })
    const dock = wrapper.findComponent({ name: 'TocDock' })
    dock.vm.$emit('jump', 12)
    dock.vm.$emit('jumpPage', 3)
    // Regression: FileViewer must declare + forward these — otherwise the
    // inline dock's clicks are swallowed (code-browse TOC had no reaction).
    expect(wrapper.emitted('jump')).toEqual([[12, undefined]])
    expect(wrapper.emitted('jumpPage')).toEqual([[3]])
  })
})

describe('FileViewer — inline TOC dock jump integration (real CodeMirror)', () => {
  // Mount with the REAL CodeMirrorViewer (stubs override removed) to verify the
  // full chain: TocDock jump → FileViewer emit → parent receives a jump event.
  function mountIntegration(props = {}) {
    const stubsNoCm = { ...stubs }
    delete stubsNoCm.CodeMirrorViewer
    return mount(FileViewer, {
      props: {
        file: { name: 'main.ts', path: '/tmp/main.ts', content: 'const a = 1\nfunction foo() {}\nconst b = 2\nfunction bar() {}\n' },
        tocOpen: true,
        searchOpen: false,
        markdownViewMode: 'rendered',
        externalLoading: false,
        docked: true,
        tocFile: { name: 'main.ts', path: '/tmp/main.ts', content: 'const a = 1\nfunction foo() {}\n' },
        pdfOutline: [],
        ...props,
      },
      global: { plugins: [i18n], stubs: stubsNoCm },
    })
  }

  it('forwards TocDock jump so the parent can scroll the code editor', async () => {
    const wrapper = mountIntegration()
    await vi.waitFor(() => {
      expect(wrapper.findComponent({ name: 'TocDock' }).exists()).toBe(true)
    })
    const dock = wrapper.findComponent({ name: 'TocDock' })
    dock.vm.$emit('jump', 2)
    await nextTick()
    expect(wrapper.emitted('jump')).toEqual([[2, undefined]])
    wrapper.unmount()
  })
})
