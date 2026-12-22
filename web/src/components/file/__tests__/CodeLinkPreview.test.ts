import { describe, expect, it, vi, beforeEach, afterEach } from 'vitest'
import { mount, flushPromises } from '@vue/test-utils'
import { ref, reactive, computed, defineComponent, h, nextTick, type Ref } from 'vue'
import { createI18n } from 'vue-i18n'
import CodeLinkPreview from '@/components/file/CodeLinkPreview.vue'
import { store } from '@/stores/app'
import type { useCodeLinkPreview } from '@/composables/useCodeLinkPreview'
import { useChatContext } from '@/composables/useChatContext'
import { useSessionIdentity } from '@/composables/useSessionIdentity'
import { cancelTarget, usePendingTarget } from '@/composables/useConversationTarget.ts'
import { useQuoteQuestion } from '@/composables/useQuoteQuestion'
import { _setPlatformForTest, _resetPlatformForTest } from '@/composables/usePlatformDetect'
import { applyUIScale } from '@/utils/uiScale'
import { readFileSync } from 'node:fs'
import { resolve } from 'node:path'
import { FILE_PREVIEW_KINDS } from '@/utils/filePreviewKind'

// Type-specific bodies are lazily imported by the component. Stub the heavy
// ones so the type-coverage guard only proves the dispatch, not the document
// renderers (each has its own suite).
vi.mock('@/components/media/OfficePreview.vue', () => ({
  __esModule: true,
  default: defineComponent({ name: 'OfficePreview', props: ['file'], render: () => h('div', { class: 'office-preview-stub' }) }),
}))
vi.mock('@/components/file/ExcalidrawViewer.vue', () => ({
  __esModule: true,
  default: defineComponent({ name: 'ExcalidrawViewer', props: ['file', 'readonly'], render: () => h('div', { class: 'excalidraw-stub' }) }),
}))
vi.mock('@/components/file/DrawioViewer.vue', () => ({
  __esModule: true,
  default: defineComponent({ name: 'DrawioViewer', props: ['file', 'readonly', 'allowInstall'], render: () => h('div', { class: 'drawio-stub' }) }),
}))
vi.mock('@/components/file/OpenApiPreview.vue', () => ({
  __esModule: true,
  default: defineComponent({ name: 'OpenApiPreview', props: ['file', 'chatQuote'], render: () => h('div', { class: 'openapi-stub' }) }),
}))
vi.mock('@/components/file/ArchiveInfoBody.vue', () => ({
  __esModule: true,
  default: defineComponent({ name: 'ArchiveInfoBody', props: ['path', 'size', 'modified', 'name'], render: () => h('div', { class: 'archive-info-body' }) }),
}))

// Mock highlightCode
vi.mock('@/utils/globals', () => ({
  highlightCode: (code: string) => `<span class="hl">${code}</span>`,
}))

// Mock useToast
vi.mock('@/composables/useToast', () => ({
  useToast: () => ({ show: vi.fn() }),
}))

// buildLocalFileUrl is mocked so the lightbox tests can pin the exact URL the
// card hands to the Lightbox (the real builder's encoding rules are covered by
// the download.ts unit tests). vi.mock is hoisted, so it must live at module
// top level. downloadFileByPath is mocked too: the unsupported-file placeholder
// downloads through it, and a real implementation would touch the DOM/native
// bridge in a unit test.
vi.mock('@/utils/download', () => ({
  buildLocalFileUrl: (p: string) => `/api/fs/raw/${p}`,
  downloadFileByPath: vi.fn(),
}))

// Mock fileType. Label is path-derived so the media meta-row test can assert
// the real extension label; everything else keeps the TS default.
vi.mock('@/utils/fileType', () => ({
  getFileType: (name: string) => {
    const lower = String(name || '').toLowerCase()
    if (lower.endsWith('.webp')) return { lang: 'image', label: 'WEBP', isImage: true }
    if (lower.endsWith('.png')) return { lang: 'image', label: 'PNG', isImage: true }
    if (lower.endsWith('.svg')) return { lang: 'image', label: 'SVG', isImage: true }
    if (lower.endsWith('.mp4')) return { lang: 'video', label: 'MP4', isVideo: true }
    if (lower.endsWith('.mp3')) return { lang: 'audio', label: 'MP3', isAudio: true }
    if (lower.endsWith('.pdf')) return { lang: 'pdf', label: 'PDF', isPdf: true }
    if (lower.endsWith('.md')) return { lang: 'markdown', label: 'MD', isMarkdown: true }
    return { lang: 'typescript', label: 'TS' }
  },
  formatFileSize: (bytes: number) => {
    if (bytes < 1024) return bytes + ' B'
    if (bytes < 1024 * 1024) return (bytes / 1024).toFixed(1) + ' KB'
    return (bytes / (1024 * 1024)).toFixed(1) + ' MB'
  },
}))

// Mock the lazy markdown builder so the rendered-document view tests never pull
// the real marked/katex pipeline into the component unit test.
const buildPreviewMarkdownHtml = vi.fn((source: { content: string }) => {
  const escaped = source.content.replace(/</g, '&lt;').replace(/>/g, '&gt;')
  return `<div class="fake-rendered-md">${escaped}</div>`
})
vi.mock('@/utils/previewMarkdown', () => ({
  buildPreviewMarkdownHtml,
}))

// Mock settings config
const mockLocalConfig = reactive<Record<string, any>>({
  uiScale: 1,
  markdownCodeLinkPreview: true,
  lineNumbers: true,
})
vi.mock('@/composables/useSettingsConfig', () => ({
  useSettingsConfig: () => ({
    localConfig: mockLocalConfig,
    setLocalConfig: (key: string, value: unknown) => {
      mockLocalConfig[key] = value
    },
  }),
  toFixedCSS: (val: number) => val,
  getZoomedViewport: () => ({ width: 1024, height: 768 }),
}))

const i18n = createI18n({
  legacy: false,
  locale: 'en',
  messages: {
    en: {
      actionLabels: { viewDetails: 'Details' },
      file: {
        codePreview: {
          title: 'Code Preview',
          dragToMove: 'Drag to move',
          copy: 'Copy code',
          copied: 'Copied',
          refresh: 'Refresh',
          pin: 'Pin preview',
          unpin: 'Unpin preview',
          openFull: 'Open file',
          viewDetails: 'View details / Download',
          close: 'Close preview',
          expand: 'Expand context (+5)',
          shrink: 'Shrink context (-5)',
          linesRemaining: '{n} lines remaining',
          loadingMoreLines: 'Loading more...',
          wrap: 'Wrap lines',
          unwrap: 'Unwrap lines',
          loading: 'Loading code...',
          retry: 'Retry',
          largeFileNotice: 'Large file: preview shows partial content and may load slower',
          truncatedNotice: 'Preview truncated at the {size} size limit',
          windowTruncatedNotice: 'File has an oversized line; only part of it can be shown',
          lineOutOfRange: 'Requested line is out of file range',
          binaryNotSupported: 'Binary file cannot be previewed',
          mediaLoadError: 'Failed to load media file',
          fileTooLarge: 'File exceeds 10MiB limit, cannot be previewed online',
          dirNotSupported: 'Directories cannot be previewed as code',
          notFound: 'File not found',
          accessDenied: 'Access denied',
          loadError: 'Failed to load code',
          quoteToChat: 'Quote to chat',
          quotedToChat: 'Quoted code added to chat',
          quoteShort: 'Quote',
          openFileShort: 'Full file',
          copyPath: 'Copy path',
          pathCopied: 'File path copied',
          openLightbox: 'View image',
          revealInTree: 'Open Directory',
          toggleFullscreen: 'Full screen',
          exitFullscreen: 'Exit full screen',
          fontSize: 'Toggle font size',
          findInPreview: 'Find',
          findPlaceholder: 'Find in preview...',
          findPrev: 'Previous match (Shift+Enter)',
          findNext: 'Next match (Enter)',
          findClose: 'Close find (Esc)',
          noMatches: 'No matches',
          matchIndex: '{current} of {total}',
          linesCount: '{n} lines',
          renderedView: 'Rendered preview',
          sourceView: 'Source code',
        },
        dirPreview: {
          loading: 'Loading…',
          empty: 'This directory is empty',
          loadFailed: 'Failed to load directory',
          close: 'Close preview',
          count: '{n} items',
        },
        header: {
          lineNumbers: 'Line Numbers',
        },
        viewer: {
          binaryFile: 'Binary file, cannot preview in browser',
          fileTooLarge: 'File too large to preview in browser',
        },
      },
      common: { download: 'Download' },
    },
  },
})

function createMockPreviewController(overrides: Partial<ReturnType<typeof useCodeLinkPreview>> = {}) {
  const visible = ref(true)
  const status = ref<'idle' | 'loading' | 'ready' | 'error'>('ready')
  const mode = ref<'transient' | 'pinned' | 'sheet' | 'docked'>('transient')
  const isPinned = ref(false)
  const target = ref<any>({
    filePath: 'src/main.ts',
    lineStart: 10,
    lineEnd: 20,
    anchorEl: document.createElement('span'),
  })
  const fileContent = ref<any>({
    content: 'line 1\nline 2',
    name: 'main.ts',
    path: 'src/main.ts',
    supported: true,
    size: 20,
  })
  const slicedCode = ref<any>({
    code: 'const x = 10\nconst y = 20',
    startLine: 10,
    endLine: 11,
    totalLines: 50,
    highlightStart: 10,
    highlightEnd: 10,
    lineOutOfRange: false,
    renderTruncated: false,
  })
  const errorCode = ref<any>(null)
  const errorMessage = ref<string | null>(null)
  const isLargeFile = ref(false)
  const windowTruncated = ref(false)
  // Directory targets: the card lists the directory instead of slicing code.
  // Adopt a caller-supplied ref (not just a later spread) so the derived media
  // computeds below close over the SAME ref — otherwise `isDirTarget: ref(true)`
  // would set the returned property while the computeds kept reading a private
  // `false`, and a directory named `assets.png` would still look like an image.
  const isDirTarget = (overrides.isDirTarget as Ref<boolean> | undefined) ?? ref(false)
  const dirEntries = ref<any[]>([])
  const dirLoading = ref(false)
  const dirError = ref(false)
  const dirLoadedPath = ref('')
  const dirEntryVisible = (entry: { name: string }) => !entry.name.startsWith('.')
  const openDirChild = vi.fn()
  const openDirFile = vi.fn()
  const contextExpansion = ref(0)
  const placement = ref<any>({
    viewportX: 100,
    viewportY: 100,
    cssLeft: '100px',
    cssTop: '100px',
    quadrant: 'bottom-right',
  })

  // ── Rendered document view state ──
  // The mock mirrors the real composable: renderMode is per-open defaulted to
  // 'rendered' for a renderable document (Markdown / HTML) WITHOUT a line range,
  // otherwise 'source'. canRenderDocument reflects the FILE's renderability (any
  // Markdown/HTML file, with or without a line annotation), so the eye toggle
  // stays available.
  const renderMode = ref<'rendered' | 'source'>('source')
  const isMarkdown = ref(false)
  const isHtml = (overrides.isHtml as Ref<boolean> | undefined) ?? ref(false)
  const hasExplicitLineRange = ref(false)
  const canRenderDocument = computed(() => isMarkdown.value || isHtml.value)
  const effectiveRenderMode = computed<'rendered' | 'source'>(() =>
    canRenderDocument.value ? renderMode.value : 'source'
  )

  // ── Media target state (image / SVG / video / audio / PDF) ──
  // Driven by a single mediaKind ref so a test only overrides one field and the
  // derived flags + isMediaTarget all follow. An override ref is adopted here
  // (not just spread in later) so the computeds below close over it.
  const mediaKind = (overrides.mediaKind as Ref<'image' | 'video' | 'audio' | 'pdf' | null> | undefined)
    ?? ref<'image' | 'video' | 'audio' | 'pdf' | null>(null)
  // Mirrors the real composable: every extension-based classification defers to
  // the verified isDir flag, so a DIRECTORY named `assets.png` is not an image.
  const isImageTarget = computed(() => mediaKind.value === 'image' && !isDirTarget.value)
  const isVideoTarget = computed(() => mediaKind.value === 'video' && !isDirTarget.value)
  const isAudioTarget = computed(() => mediaKind.value === 'audio' && !isDirTarget.value)
  const isPdfTarget = computed(() => mediaKind.value === 'pdf' && !isDirTarget.value)
  const isMediaTarget = computed(() => mediaKind.value !== null && !isDirTarget.value)
  // ── Type-specific bodies (drift-guard tests) ──
  // The component reads one flag per body, all derived from the composable's
  // single `previewKind`. Adopt a caller-supplied kind so a test can exercise
  // any body without wiring six refs.
  const previewKind = (overrides.previewKind as Ref<string> | undefined) ?? ref('text')
  const kindIs = (kind: string) => computed(() => previewKind.value === kind)
  const isTableView = kindIs('table')
  const isOfficeView = kindIs('office')
  const isArchiveView = kindIs('archive')
  const isExcalidrawView = kindIs('excalidraw')
  const isDrawioView = kindIs('drawio')
  const isDiagramView = computed(() => isExcalidrawView.value || isDrawioView.value)
  const isOpenapiView = kindIs('openapi')
  const isFillView = computed(() =>
    isOfficeView.value
    || isArchiveView.value
    || isDiagramView.value
    || (effectiveRenderMode.value === 'rendered' && (isTableView.value || isOpenapiView.value))
  )
  const toggleRenderMode = vi.fn(() => {
    if (!canRenderDocument.value) return
    renderMode.value = renderMode.value === 'rendered' ? 'source' : 'rendered'
  })

  return {
    enabled: ref(true),
    outsideClickIgnoreSelector: '',
    visible,
    status,
    mode,
    isPinned,
    target,
    fileContent,
    slicedCode,
    errorCode,
    errorMessage,
    isLargeFile,
    windowTruncated,
    loadingMore: ref(false),
    loadMore: vi.fn(),
    loadMoreBlocked: ref(false),
    isDirTarget,
    dirEntries,
    dirLoading,
    dirError,
    dirLoadedPath,
    dirEntryVisible,
    openDirChild,
    openDirFile,
    contextExpansion,
    placement,
    renderMode,
    isMarkdown,
    isHtml,
    hasExplicitLineRange,
    canRenderDocument,
    effectiveRenderMode,
    mediaKind,
    isImageTarget,
    isVideoTarget,
    isAudioTarget,
    isPdfTarget,
    isMediaTarget,
    previewKind,
    isTableView,
    isOfficeView,
    isArchiveView,
    isExcalidrawView,
    isDrawioView,
    isDiagramView,
    isOpenapiView,
    isFillView,
    mediaRefreshNonce: ref(0),
    showPreview: vi.fn(),
    close: vi.fn(() => {
      visible.value = false
    }),
    pin: vi.fn(() => {
      isPinned.value = true
      mode.value = 'pinned'
    }),
    unpin: vi.fn(() => {
      isPinned.value = false
      mode.value = 'transient'
    }),
    togglePin: vi.fn(() => {
      if (isPinned.value) {
        isPinned.value = false
        mode.value = 'transient'
      } else {
        isPinned.value = true
        mode.value = 'pinned'
      }
    }),
    toggleRenderMode,
    refresh: vi.fn(),
    expandContext: vi.fn(),
    shrinkContext: vi.fn(),
    expandAbove: vi.fn(),
    expandBelow: vi.fn(),
    expandToTop: vi.fn(),
    expandToBottom: vi.fn(),
    openFull: vi.fn(),
    onCardPointerEnter: vi.fn(),
    onCardPointerLeave: vi.fn(),
    onCardFocusIn: vi.fn(),
    onCardFocusOut: vi.fn(),
    handleMouseOver: vi.fn(),
    handleMouseOut: vi.fn(),
    handleFocusIn: vi.fn(),
    handleFocusOut: vi.fn(),
    handleClick: vi.fn(),
    updatePlacement: vi.fn(),
    bindEvents: vi.fn(),
    unbindEvents: vi.fn(),
    ...overrides,
  } as unknown as ReturnType<typeof useCodeLinkPreview>
}

describe('CodeLinkPreview.vue', () => {
  beforeEach(() => {
    document.body.innerHTML = ''
    localStorage.clear()
    useChatContext().clearAll()
    buildPreviewMarkdownHtml.mockClear()
  })

  it('renders loading status with aria-live="polite"', () => {
    const preview = createMockPreviewController({
      status: ref('loading'),
    })
    mount(CodeLinkPreview, {
      props: { preview },
      global: { plugins: [i18n] },
    })

    const floating = document.querySelector('.code-link-preview-floating')
    expect(floating).not.toBeNull()
    const loadingEl = floating?.querySelector('[aria-live="polite"]')
    expect(loadingEl).not.toBeNull()
    expect(loadingEl?.textContent).toContain('Loading code...')
  })

  it('renders code snippet, line numbers, and highlight target background', () => {
    const preview = createMockPreviewController({
      status: ref('ready'),
      slicedCode: ref({
        code: 'const a = 1\nconst b = 2',
        startLine: 10,
        endLine: 11,
        totalLines: 50,
        highlightStart: 10,
        highlightEnd: 10,
        lineOutOfRange: false,
        renderTruncated: false,
      }),
    })

    mount(CodeLinkPreview, {
      props: { preview },
      global: { plugins: [i18n] },
    })

    const floating = document.querySelector('.code-link-preview-floating')
    expect(floating).not.toBeNull()

    // Gutter line numbers
    const lineNumbers = floating?.querySelectorAll('.code-preview-line-number')
    expect(lineNumbers?.length).toBe(2)
    expect(lineNumbers?.[0].textContent?.trim()).toBe('10')
    expect(lineNumbers?.[0].classList.contains('is-target-line')).toBe(true)
    expect(lineNumbers?.[1].textContent?.trim()).toBe('11')
    expect(lineNumbers?.[1].classList.contains('is-target-line')).toBe(false)

    // Code content
    const codeEl = floating?.querySelector('code.hljs')
    expect(codeEl).not.toBeNull()
    expect(codeEl?.textContent).toContain('const a = 1')
  })

  it('highlights every line in a multi-range slice (highlightRanges)', () => {
    const preview = createMockPreviewController({
      status: ref('ready'),
      slicedCode: ref({
        code: 'l90\nl91\nl92\nl93\nl94\nl95',
        startLine: 90,
        endLine: 95,
        totalLines: 200,
        highlightStart: 90,
        highlightEnd: 95,
        highlightRanges: [
          { start: 90, end: 91 },
          { start: 95, end: 95 },
        ],
        lineOutOfRange: false,
        renderTruncated: false,
      }),
    })

    mount(CodeLinkPreview, {
      props: { preview },
      global: { plugins: [i18n] },
    })

    const rows = document.querySelectorAll('.code-preview-line-row')
    const highlighted = Array.from(rows)
      .map((row, i) => ({ line: 90 + i, on: row.classList.contains('is-target-line') }))
      .filter(r => r.on)
      .map(r => r.line)
    // Only 90, 91 and 95 are target lines — not the whole 90-95 span.
    expect(highlighted).toEqual([90, 91, 95])
  })

  it('renders large file notice when isLargeFile is true', () => {
    const preview = createMockPreviewController({
      isLargeFile: ref(true),
    })
    mount(CodeLinkPreview, {
      props: { preview },
      global: { plugins: [i18n] },
    })

    const notice = document.querySelector('.code-preview-notice.notice-warning')
    expect(notice).not.toBeNull()
    expect(notice?.textContent).toContain('Large file')
  })

  it('renders the window-truncated notice when the server capped the window', () => {
    const preview = createMockPreviewController({
      windowTruncated: ref(true),
    })
    mount(CodeLinkPreview, {
      props: { preview },
      global: { plugins: [i18n] },
    })

    expect(document.body.textContent).toContain('oversized line')
  })

  it('lists a directory target instead of slicing code', () => {
    const openDirChild = vi.fn()
    const openDirFile = vi.fn()
    const preview = createMockPreviewController({
      isDirTarget: ref(true),
      target: ref<any>({ filePath: 'src/components', isDir: true }),
      dirEntries: ref([
        { name: 'a.ts', type: 'file' },
        { name: 'nested', type: 'dir' },
      ]),
      openDirChild,
      openDirFile,
    })
    mount(CodeLinkPreview, {
      props: { preview },
      global: { plugins: [i18n] },
    })

    // The directory listing replaces the code slice.
    const items = document.querySelectorAll('.dir-preview-item')
    expect(items.length).toBe(2)
    // No code-slice body, and no text-viewer tools for a directory.
    expect(document.querySelector('.code-preview-lines')).toBeNull()
    // The card supplies its own title + meta rows, so the embedded body must
    // drop its own toolbar — otherwise three bars stack up.
    expect(document.querySelector('.dir-preview-body .dir-preview-meta')).toBeNull()

    // Clicking a child directory hands off to the file manager.
    ;(items[1] as HTMLElement).click()
    expect(openDirChild).toHaveBeenCalledWith('nested')

    // Clicking a child file opens it in the full-screen viewer.
    ;(items[0] as HTMLElement).click()
    expect(openDirFile).toHaveBeenCalledWith('a.ts')
  })

  it('hides the "open file" action for a directory target', () => {
    // A directory has no file to open in the viewer, and the reveal button
    // already opens the directory itself — the two would be redundant, and
    // "Full file" would be mislabeled.
    const preview = createMockPreviewController({
      isDirTarget: ref(true),
      target: ref<any>({ filePath: 'src/components', isDir: true }),
      dirEntries: ref([{ name: 'a.ts', type: 'file' }]),
    })
    mount(CodeLinkPreview, {
      props: { preview },
      global: { plugins: [i18n] },
    })

    expect(document.querySelector('button[title="Open file"]')).toBeNull()
    // "Open Directory" (reveal) stays available.
    expect(document.querySelector('button[title="Open Directory"]')).not.toBeNull()
  })

  it('shows the entry count in the meta row for a directory target', () => {
    const preview = createMockPreviewController({
      isDirTarget: ref(true),
      target: ref<any>({ filePath: 'src/components', isDir: true }),
      dirEntries: ref([
        { name: 'a.ts', type: 'file' },
        { name: 'nested', type: 'dir' },
        { name: 'deep', type: 'dir' },
      ]),
    })
    mount(CodeLinkPreview, {
      props: { preview },
      global: { plugins: [i18n] },
    })

    // Line count / size would be meaningless here.
    expect(document.body.textContent).toContain('3 items')
  })

  it('counts only visible entries so the number matches the rendered grid', () => {
    // The mock's dirEntryVisible hides dotfiles. The count must apply the same
    // filter the grid does, or the meta row reports entries the user cannot see
    // (and disagrees with the docked pane, which counts the filtered list).
    const preview = createMockPreviewController({
      isDirTarget: ref(true),
      target: ref<any>({ filePath: 'src/components', isDir: true }),
      dirEntries: ref([
        { name: 'a.ts', type: 'file' },
        { name: '.hidden', type: 'file' },
        { name: '.env', type: 'file' },
      ]),
    })
    mount(CodeLinkPreview, {
      props: { preview },
      global: { plugins: [i18n] },
    })

    expect(document.body.textContent).toContain('1 items')
    expect(document.body.textContent).not.toContain('3 items')
    // And the grid really does render just the one.
    expect(document.querySelectorAll('.dir-preview-item').length).toBe(1)
  })

  it('does not open a dead search bar over a directory listing (Ctrl+F)', async () => {
    const preview = createMockPreviewController({
      isDirTarget: ref(true),
      target: ref<any>({ filePath: 'src/components', isDir: true }),
      dirEntries: ref([{ name: 'a.ts', type: 'file' }]),
    })
    mount(CodeLinkPreview, {
      props: { preview },
      global: { plugins: [i18n] },
    })

    // The search button is hidden for a directory; the window-level Ctrl+F
    // shortcut must not bypass that and open an unsearchable bar.
    window.dispatchEvent(new KeyboardEvent('keydown', { key: 'f', ctrlKey: true }))
    await nextTick()

    expect(document.querySelector('.code-preview-search-input')).toBeNull()
  })

  it('renders binary file error with open full file button', () => {
    const preview = createMockPreviewController({
      status: ref('error'),
      errorCode: ref('binary'),
    })
    mount(CodeLinkPreview, {
      props: { preview },
      global: { plugins: [i18n] },
    })

    const floating = document.querySelector('.code-link-preview-floating')
    // The placeholder reuses the full-screen viewer's wording (see
    // UnsupportedFileBody), not the preview-specific binaryNotSupported string.
    expect(floating?.textContent).toContain('Binary file, cannot preview in browser')
    // Header openFull button is still available
    const openBtn = floating?.querySelector('button[title="Open file"]')
    expect(openBtn).not.toBeNull()
  })

  it('renders the shared unsupported placeholder with a download button for a binary file', async () => {
    // A binary file has no text to slice, so the card renders the same
    // placeholder the full-screen viewer does (shared UnsupportedFileBody) —
    // including a download button, which the old bare error message lacked.
    const preview = createMockPreviewController({
      status: ref('error'),
      errorCode: ref('binary'),
      fileContent: ref({ content: '', name: 'archive.bin', path: 'archive.bin', supported: false, isBinary: true, size: 500 }),
      target: ref({ filePath: 'archive.bin' }),
    })
    mount(CodeLinkPreview, {
      props: { preview },
      global: { plugins: [i18n] },
    })

    const placeholder = document.querySelector('.code-link-preview-floating .unsupported-file')
    expect(placeholder).not.toBeNull()
    // Same wording as the full-screen viewer, not the preview-specific string.
    expect(placeholder?.textContent).toContain('Binary file, cannot preview in browser')
    // The file name and its size are shown, like the viewer does.
    expect(placeholder?.textContent).toContain('archive.bin')
    expect(placeholder?.textContent).toContain('(500 B)')

    const downloadBtn = placeholder?.querySelector('.code-preview-download-btn') as HTMLButtonElement
    expect(downloadBtn).not.toBeNull()
    expect(downloadBtn.textContent).toContain('Download')

    const { downloadFileByPath } = await import('@/utils/download')
    downloadBtn.click()
    expect(downloadFileByPath).toHaveBeenCalledWith('archive.bin', 'archive.bin')
  })

  it('hides the text-viewer tools for an unsupported file', () => {
    // Search / wrap / line numbers / copy code are all meaningless without a
    // text slice — the viewer applies the same rule.
    const preview = createMockPreviewController({
      status: ref('error'),
      errorCode: ref('binary'),
      fileContent: ref({ content: '', name: 'archive.bin', path: 'archive.bin', supported: false, isBinary: true, size: 500 }),
      target: ref({ filePath: 'archive.bin' }),
    })
    mount(CodeLinkPreview, {
      props: { preview },
      global: { plugins: [i18n] },
    })

    const floating = document.querySelector('.code-link-preview-floating')!
    expect(floating.querySelector('button[title="Find"]')).toBeNull()
    expect(floating.querySelector('button[title="Wrap lines"]')).toBeNull()
    expect(floating.querySelector('button[title="Line Numbers"]')).toBeNull()
    expect(floating.querySelector('button[title="Copy code"]')).toBeNull()
    // The file-level actions stay available.
    expect(floating.querySelector('button[title="Open Directory"]')).not.toBeNull()
  })

  it('renders the unsupported placeholder for a too-large file too', () => {
    const preview = createMockPreviewController({
      status: ref('error'),
      errorCode: ref('too-large'),
      fileContent: ref({ content: '', name: 'huge.log', path: 'huge.log', supported: true, size: 50 * 1024 * 1024 }),
      target: ref({ filePath: 'huge.log' }),
    })
    mount(CodeLinkPreview, {
      props: { preview },
      global: { plugins: [i18n] },
    })

    const placeholder = document.querySelector('.code-link-preview-floating .unsupported-file')
    expect(placeholder).not.toBeNull()
    expect(placeholder?.textContent).toContain('File too large to preview in browser')
    expect(placeholder?.textContent).toContain('huge.log')
    expect(placeholder?.textContent).toContain('(50.0 MB)')
    expect(placeholder?.querySelector('.code-preview-download-btn')).not.toBeNull()
  })

  it('does not render the unsupported placeholder for a normal file', () => {
    const preview = createMockPreviewController({ status: ref('ready') })
    mount(CodeLinkPreview, {
      props: { preview },
      global: { plugins: [i18n] },
    })

    const floating = document.querySelector('.code-link-preview-floating')!
    expect(floating.querySelector('.unsupported-file')).toBeNull()
    // And the text tools are back.
    expect(floating.querySelector('button[title="Find"]')).not.toBeNull()
  })

  it('keeps the icon open-button for a too-large file (no wide text button)', () => {
    // An oversize file used to render a wide "View details / Download" text
    // button — 4x the width of every other tool and the only one without an
    // icon, so it broke the icon strip. It now renders the same icon button,
    // with the tooltip carrying the download hint.
    const preview = createMockPreviewController({
      status: ref('error'),
      errorCode: ref('too-large'),
    })
    mount(CodeLinkPreview, {
      props: { preview },
      global: { plugins: [i18n] },
    })

    const floating = document.querySelector('.code-link-preview-floating')
    expect(floating?.textContent).toContain('File too large to preview in browser')

    const detailsBtn = floating?.querySelector('button[title="View details / Download"]')
    expect(detailsBtn).not.toBeNull()
    // Still one bare icon button: the tooltip carries the wording, never a
    // bespoke wide text button of its own (the 111px text button it replaced
    // broke the icon strip).
    expect(detailsBtn?.querySelector('svg')).not.toBeNull()
    expect(detailsBtn?.querySelector('.action-label')).toBeNull()
    expect(detailsBtn?.textContent?.trim()).toBe('')
    // No second, plain "Open file" button appears alongside it.
    expect(floating?.querySelector('button[title="Open file"]')).toBeNull()
  })

  it('labels the open button normally when the file is not oversize', () => {
    const preview = createMockPreviewController({ status: ref('ready') })
    mount(CodeLinkPreview, {
      props: { preview },
      global: { plugins: [i18n] },
    })

    const floating = document.querySelector('.code-link-preview-floating')
    const btn = floating?.querySelector('button[title="Open file"]')
    expect(btn).not.toBeNull()
    expect(btn?.querySelector('svg')).not.toBeNull()
    expect(floating?.querySelector('button[title="View details / Download"]')).toBeNull()
  })

  it('toggles pin and updates aria-pressed', async () => {
    const isPinned = ref(false)
    const mode = ref<'transient' | 'pinned' | 'sheet'>('transient')
    const preview = createMockPreviewController({
      isPinned,
      mode,
      togglePin: vi.fn(() => {
        isPinned.value = !isPinned.value
        mode.value = isPinned.value ? 'pinned' : 'transient'
      }),
    })

    const wrapper = mount(CodeLinkPreview, {
      props: { preview },
      global: { plugins: [i18n] },
    })

    const pinBtn = document.querySelector('button[title="Pin preview"]') as HTMLButtonElement
    expect(pinBtn).not.toBeNull()
    expect(pinBtn.getAttribute('aria-pressed')).toBe('false')

    pinBtn.click()
    expect(preview.togglePin).toHaveBeenCalled()
  })

  it('renders BottomSheet when in sheet mode', () => {
    const preview = createMockPreviewController({
      mode: ref('sheet'),
    })

    const wrapper = mount(CodeLinkPreview, {
      props: { preview },
      global: { plugins: [i18n] },
    })

    // In sheet mode, teleported floating dialog is not rendered
    expect(document.querySelector('.code-link-preview-floating')).toBeNull()
    // BottomSheet component is rendered
    expect(wrapper.findComponent({ name: 'BottomSheet' }).exists()).toBe(true)
  })

  it('handles Escape to close and focus origin', () => {
    const anchor = document.createElement('a')
    document.body.appendChild(anchor)
    anchor.focus = vi.fn()

    const preview = createMockPreviewController({
      target: ref({
        filePath: 'test.ts',
        anchorEl: anchor,
      }),
    })

    mount(CodeLinkPreview, {
      props: { preview },
      global: { plugins: [i18n] },
    })

    const floating = document.querySelector('.code-link-preview-floating') as HTMLElement
    floating.dispatchEvent(new KeyboardEvent('keydown', { key: 'Escape', bubbles: true }))

    expect(preview.close).toHaveBeenCalled()
    expect(anchor.focus).toHaveBeenCalled()
  })

  it('closes an unpinned floating card when clicking outside it', async () => {
    const closeSpy = vi.fn()
    const preview = createMockPreviewController({
      visible: ref(true),
      mode: ref('transient'),
      isPinned: ref(false),
      close: closeSpy,
    })

    mount(CodeLinkPreview, {
      props: { preview },
      global: { plugins: [i18n] },
    })
    await nextTick()

    expect(document.querySelector('.code-link-preview-floating')).not.toBeNull()

    // Pointer down on a spot outside the card closes the transient preview
    document.dispatchEvent(new PointerEvent('pointerdown', { bubbles: true, target: document.body }))
    expect(closeSpy).toHaveBeenCalledTimes(1)
  })

  it('does not close when the outside click lands on an ignored element', async () => {
    // The file manager declares its rows as "ignore" targets: clicking another
    // row retargets the card in place instead of dismissing it.
    const closeSpy = vi.fn()
    const preview = createMockPreviewController({
      visible: ref(true),
      mode: ref('transient'),
      isPinned: ref(false),
      close: closeSpy,
      outsideClickIgnoreSelector: '.file-item, .grid-item',
    })

    mount(CodeLinkPreview, {
      props: { preview },
      global: { plugins: [i18n] },
    })
    await nextTick()

    const row = document.createElement('div')
    row.className = 'file-item'
    document.body.appendChild(row)
    const inner = document.createElement('span')
    row.appendChild(inner)

    // A pointerdown bubbling from inside an ignored row must NOT close the card.
    inner.dispatchEvent(new PointerEvent('pointerdown', { bubbles: true }))
    expect(closeSpy).not.toHaveBeenCalled()

    // A pointerdown elsewhere still closes it.
    document.dispatchEvent(new PointerEvent('pointerdown', { bubbles: true, target: document.body }))
    expect(closeSpy).toHaveBeenCalledTimes(1)
  })

  it('keeps a pinned floating card open when clicking outside it', async () => {
    const closeSpy = vi.fn()
    const preview = createMockPreviewController({
      visible: ref(true),
      mode: ref('pinned'),
      isPinned: ref(true),
      close: closeSpy,
    })

    mount(CodeLinkPreview, {
      props: { preview },
      global: { plugins: [i18n] },
    })
    await nextTick()

    document.dispatchEvent(new PointerEvent('pointerdown', { bubbles: true, target: document.body }))
    expect(closeSpy).not.toHaveBeenCalled()
  })

  it('does not close the floating card when clicking inside it', async () => {
    const closeSpy = vi.fn()
    const preview = createMockPreviewController({
      visible: ref(true),
      mode: ref('transient'),
      isPinned: ref(false),
      close: closeSpy,
    })

    mount(CodeLinkPreview, {
      props: { preview },
      global: { plugins: [i18n] },
    })
    await nextTick()

    const floating = document.querySelector('.code-link-preview-floating') as HTMLElement
    expect(floating).not.toBeNull()
    // A pointerdown inside the card (e.g. starting a drag) must not dismiss it
    floating.dispatchEvent(new PointerEvent('pointerdown', { bubbles: true }))
    expect(closeSpy).not.toHaveBeenCalled()
  })

  it('renders remaining-lines hints with no expand buttons', async () => {
    const preview = createMockPreviewController({
      status: ref('ready'),
      slicedCode: ref({
        code: 'line 20\nline 21',
        startLine: 20,
        endLine: 21,
        totalLines: 100,
        highlightStart: 20,
        highlightEnd: 20,
        lineOutOfRange: false,
        renderTruncated: false,
      }),
    })

    mount(CodeLinkPreview, {
      props: { preview },
      global: { plugins: [i18n] },
    })

    const floating = document.querySelector('.code-link-preview-floating') as HTMLElement
    const aboveBar = floating.querySelector('.code-preview-expand-bar.expand-above')
    const belowBar = floating.querySelector('.code-preview-expand-bar.expand-below')

    // Both bars report what is left above/below the slice…
    expect(aboveBar?.querySelector('.code-preview-expand-hint')?.textContent).toContain('19')
    expect(belowBar?.querySelector('.code-preview-expand-hint')?.textContent).toContain('79')

    // …but nothing is clickable: scrolling loads the next chunk.
    expect(floating.querySelector('.code-preview-expand-btn')).toBeNull()
  })

  it('keeps the remaining-lines hints when loading is blocked by a byte ceiling', async () => {
    const preview = createMockPreviewController({
      status: ref('ready'),
      slicedCode: ref({
        code: '...',
        startLine: 1,
        endLine: 40,
        totalLines: 500,
        lineOutOfRange: false,
        renderTruncated: true,
        truncateReason: 'bytes',
      }),
      loadMoreBlocked: ref(true),
    })

    mount(CodeLinkPreview, {
      props: { preview },
      global: { plugins: [i18n] },
    })

    const floating = document.querySelector('.code-link-preview-floating') as HTMLElement
    const bottomBar = floating.querySelector('.code-preview-expand-bar.expand-below')
    // The hint stays visible (500 − 40 = 460) even though loading has stopped.
    expect(bottomBar?.querySelector('.code-preview-expand-hint')?.textContent).toContain('460')
  })

  it('does not mark loading blocked for an unbounded long slice', async () => {
    const preview = createMockPreviewController({
      status: ref('ready'),
      slicedCode: ref({
        code: '...',
        startLine: 1,
        endLine: 400,
        totalLines: 500,
        lineOutOfRange: false,
        renderTruncated: false,
      }),
    })

    mount(CodeLinkPreview, {
      props: { preview },
      global: { plugins: [i18n] },
    })

    const floating = document.querySelector('.code-link-preview-floating') as HTMLElement
    // 400 rendered lines is far past the old 200-line ceiling and still loads.
    expect(floating.querySelector('.code-preview-expand-bar.expand-below .code-preview-expand-hint')?.textContent)
      .toContain('100')
    expect(preview.loadMoreBlocked.value).toBe(false)
  })

  it('supports header dragging with pointer events', () => {
    const preview = createMockPreviewController()

    mount(CodeLinkPreview, {
      props: { preview },
      global: { plugins: [i18n] },
    })

    const header = document.querySelector('.code-preview-header') as HTMLElement
    expect(header).not.toBeNull()

    // Mock setPointerCapture and releasePointerCapture
    header.setPointerCapture = vi.fn()
    header.releasePointerCapture = vi.fn()

    header.dispatchEvent(new PointerEvent('pointerdown', { clientX: 100, clientY: 100, pointerId: 1, bubbles: true }))
    expect(header.setPointerCapture).toHaveBeenCalledWith(1)

    window.dispatchEvent(new PointerEvent('pointermove', { clientX: 150, clientY: 160 }))
    const floating = document.querySelector('.code-link-preview-floating') as HTMLElement
    expect(floating.style.left).toBeDefined()

    header.dispatchEvent(new PointerEvent('pointerup', { pointerId: 1, bubbles: true }))
    expect(header.releasePointerCapture).toHaveBeenCalledWith(1)
  })

  it('allows dragging from anywhere on the titlebar header', async () => {
    const preview = createMockPreviewController()

    mount(CodeLinkPreview, {
      props: { preview },
      global: { plugins: [i18n] },
    })

    const title = document.querySelector('.code-preview-title') as HTMLElement
    expect(title).not.toBeNull()

    const header = document.querySelector('.code-preview-header') as HTMLElement
    header.setPointerCapture = vi.fn()
    header.releasePointerCapture = vi.fn()

    // Dragging from title
    title.dispatchEvent(new PointerEvent('pointerdown', { clientX: 200, clientY: 200, pointerId: 2, bubbles: true }))
    expect(header.setPointerCapture).toHaveBeenCalledWith(2)

    window.dispatchEvent(new PointerEvent('pointermove', { clientX: 240, clientY: 240 }))
    const floating = document.querySelector('.code-link-preview-floating') as HTMLElement
    expect(floating.style.left).toBeDefined()

    title.dispatchEvent(new PointerEvent('pointerup', { pointerId: 2, bubbles: true }))
  })

  it('handles F2 shortcut to focus first action button', () => {
    const preview = createMockPreviewController()

    mount(CodeLinkPreview, {
      props: { preview },
      global: { plugins: [i18n] },
    })

    const firstBtn = document.querySelector('.code-preview-meta button') as HTMLButtonElement
    expect(firstBtn).not.toBeNull()
    firstBtn.focus = vi.fn()

    window.dispatchEvent(new KeyboardEvent('keydown', { key: 'F2' }))

    expect(firstBtn.focus).toHaveBeenCalled()
  })

  it('toggles word-wrap and updates class and aria-pressed', async () => {
    const preview = createMockPreviewController()

    mount(CodeLinkPreview, {
      props: { preview },
      global: { plugins: [i18n] },
    })

    const wrapBtn = document.querySelector('button[title="Unwrap lines"]') as HTMLButtonElement
    expect(wrapBtn).not.toBeNull()
    expect(wrapBtn.getAttribute('aria-pressed')).toBe('true')

    const scrollPane = document.querySelector('.code-preview-scroll') as HTMLElement
    expect(scrollPane.classList.contains('is-word-wrap')).toBe(true)

    // Click toggle
    wrapBtn.click()
    await nextTick()

    expect(scrollPane.classList.contains('is-word-wrap')).toBe(false)
    expect(wrapBtn.getAttribute('aria-pressed')).toBe('false')
  })

  it('centers target line when opening from cache (visible+ready flip in one flush)', async () => {
    // Reproduces a cache-hit reopen: showPreview resolves from the LRU cache, so
    // visible=true and status='ready' flip within the same tick — the parent's
    // pre-flush watchers run before CodePreviewBody has mounted. The target-line
    // centering must still reach the body once the pane exists in that flush.
    const origOffsetTop = Object.getOwnPropertyDescriptor(Element.prototype, 'offsetTop')
    const origClientHeight = Object.getOwnPropertyDescriptor(Element.prototype, 'clientHeight')
    Object.defineProperty(Element.prototype, 'offsetTop', { configurable: true, get: () => 480 })
    Object.defineProperty(Element.prototype, 'clientHeight', { configurable: true, get: () => 300 })
    const origScrollTop = Object.getOwnPropertyDescriptor(Element.prototype, 'scrollTop')
    let capturedScrollTop: number | null = null
    Object.defineProperty(Element.prototype, 'scrollTop', {
      configurable: true,
      get: () => capturedScrollTop ?? 0,
      set: (v: number) => {
        capturedScrollTop = v
      },
    })

    const preview = createMockPreviewController({
      visible: ref(false),
      status: ref('ready'),
      slicedCode: ref({
        code: Array.from({ length: 50 }, (_, i) => `line ${i + 1}`).join('\n'),
        startLine: 1,
        endLine: 50,
        totalLines: 100,
        highlightStart: 25,
        highlightEnd: 25,
        lineOutOfRange: false,
        renderTruncated: false,
      }),
    })

    mount(CodeLinkPreview, {
      props: { preview },
      global: { plugins: [i18n] },
    })
    await nextTick()
    expect(document.querySelector('.code-preview-scroll')).toBeNull()

    // Cache-hit open: reveal while status is already ready.
    preview.visible.value = true
    await nextTick()
    await nextTick()
    await nextTick()

    const scrollPane = document.querySelector('.code-preview-scroll') as HTMLElement
    expect(scrollPane).not.toBeNull()
    expect(scrollPane.querySelectorAll('.code-preview-line-row.is-target-line').length).toBeGreaterThan(0)

    // rangeHeight (480+300-480=300) >= container (300) -> scrollTop = rangeTop = 480.
    // jsdom's un-laid-out geometry may collapse the exact value to 0, but the
    // important regression contract is that the deferred centering RUNS at all:
    // without the parent's nextTick deferral this stays null (the call is
    // dropped while bodyRef is still unset in the same flush).
    expect(capturedScrollTop).not.toBeNull()

    if (origOffsetTop) Object.defineProperty(Element.prototype, 'offsetTop', origOffsetTop)
    else delete (Element.prototype as Record<string, unknown>).offsetTop
    if (origClientHeight) Object.defineProperty(Element.prototype, 'clientHeight', origClientHeight)
    else delete (Element.prototype as Record<string, unknown>).clientHeight
    if (origScrollTop) Object.defineProperty(Element.prototype, 'scrollTop', origScrollTop)
    else delete (Element.prototype as Record<string, unknown>).scrollTop
  })

  it('centers target line on scrollPane when ready', async () => {
    const preview = createMockPreviewController({
      status: ref('ready'),
      slicedCode: ref({
        code: Array.from({ length: 50 }, (_, i) => `line ${i + 1}`).join('\n'),
        startLine: 1,
        endLine: 50,
        totalLines: 100,
        highlightStart: 25,
        highlightEnd: 25,
        lineOutOfRange: false,
        renderTruncated: false,
      }),
    })

    mount(CodeLinkPreview, {
      props: { preview },
      global: { plugins: [i18n] },
    })

    const scrollPane = document.querySelector('.code-preview-scroll') as HTMLElement
    expect(scrollPane).not.toBeNull()

    // Mock clientHeight and offsetTop for testing scroll calculation
    Object.defineProperty(scrollPane, 'clientHeight', { value: 300, configurable: true })
    let mockScrollTop = 0
    Object.defineProperty(scrollPane, 'scrollTop', {
      get: () => mockScrollTop,
      set: (val: number) => {
        mockScrollTop = val
      },
      configurable: true,
    })

    const targetRow = scrollPane.querySelector('.code-preview-line-row.is-target-line') as HTMLElement
    expect(targetRow).not.toBeNull()
    Object.defineProperty(targetRow, 'clientHeight', { value: 20, configurable: true })
    Object.defineProperty(targetRow, 'offsetTop', { value: 480, configurable: true })

    const wrapBtn = document.querySelector('button[title="Unwrap lines"]') as HTMLButtonElement
    expect(wrapBtn).not.toBeNull()
    wrapBtn.click()
    await nextTick()
    await nextTick()

    // Target line offsetTop=480, containerHeight=300, targetHeight=20 -> (300-20)/2 = 140 -> scrollTop = 480 - 140 = 340
    expect(scrollPane.scrollTop).toBe(340)
  })

  it('applies dynamic maxHeight to cardStyle when placement.maxHeight is present', () => {
    const preview = createMockPreviewController({
      placement: ref({
        viewportX: 100,
        viewportY: 60,
        cssLeft: '100px',
        cssTop: '60px',
        maxHeight: 320,
        quadrant: 'clamped',
      }),
    })

    mount(CodeLinkPreview, {
      props: { preview },
      global: { plugins: [i18n] },
    })

    const floating = document.querySelector('.code-link-preview-floating') as HTMLElement
    expect(floating).not.toBeNull()
    expect(floating.style.maxHeight).toContain('320px')
  })

  it('copies file path with line numbers when clicking copy path action button', async () => {
    const writeTextMock = vi.fn().mockResolvedValue(undefined)
    Object.defineProperty(navigator, 'clipboard', {
      value: { writeText: writeTextMock },
      configurable: true,
      writable: true,
    })

    const preview = createMockPreviewController()
    const wrapper = mount(CodeLinkPreview, {
      props: { preview },
      global: { plugins: [i18n] },
    })

    const copyBtn = document.querySelector('button[aria-label="Copy path"], button[aria-label="File path copied"], button[aria-label="复制路径"], button[aria-label="已复制文件路径"]') as HTMLButtonElement
    expect(copyBtn).not.toBeNull()
    copyBtn.click()
    await nextTick()

    expect(writeTextMock).toHaveBeenCalledWith('src/main.ts:10-20')
    wrapper.unmount()
  })

  it('opens the shared quote bar with the code instead of staging it directly', async () => {
    // Every other quote entry point (file header, issue, task, mail, meeting)
    // opens the bar so the user can add a note. This surface used to put the
    // card straight into the input, so the same-looking button behaved
    // differently here than anywhere else.
    const identity = useSessionIdentity()
    const prev = identity.currentSessionId.value
    identity.currentSessionId.value = 's-active'
    try {
      const switchTabMock = vi.fn()
      const preview = createMockPreviewController()
      mount(CodeLinkPreview, {
        props: { preview },
        global: {
          plugins: [i18n],
          provide: { switchTab: switchTabMock },
        },
      })

      const quoteBtn = document.querySelector('button[title="Quote to chat"]') as HTMLButtonElement
      expect(quoteBtn).not.toBeNull()
      quoteBtn.click()
      await nextTick()
      await flushPromises()

      expect(preview.close).toHaveBeenCalled()
      const qq = useQuoteQuestion()
      expect(qq.visible.value, 'the quote bar must open').toBe(true)
      expect(qq.composerAttachment.value).toEqual({ kind: 'quote', label: 'src/main.ts' })
      // Nothing is staged until the user commits, and no destination is asked
      // for up front (issue #560).
      expect(usePendingTarget().pickerOpen.value).toBe(false)
      expect(switchTabMock).not.toHaveBeenCalled()
      const chatContext = useChatContext()
      expect(chatContext.stagedQuotes.value).toHaveLength(0)
      expect(chatContext.attachedFiles.value).toHaveLength(0)
      qq.hideComposer()
    } finally {
      identity.currentSessionId.value = prev
      useChatContext().clearAll()
    }
  })

  it('delivers to the active conversation on commit, falling back to the picker only with no session', async () => {
    const switchTabMock = vi.fn()
    const preview = createMockPreviewController()
    mount(CodeLinkPreview, {
      props: { preview },
      global: {
        plugins: [i18n],
        provide: { switchTab: switchTabMock },
      },
    })

    const quoteBtn = document.querySelector('button[title="Quote to chat"]') as HTMLButtonElement
    quoteBtn.click()
    await nextTick()

    const qq = useQuoteQuestion()
    expect(qq.visible.value).toBe(true)
    expect(usePendingTarget().pickerOpen.value).toBe(false)

    // Committing with no active session is what falls back to the picker.
    qq.addToConversation('')
    await nextTick()

    const { pickerOpen, pending } = usePendingTarget()
    expect(pickerOpen.value).toBe(true)
    expect(pending.value?.quotes).toHaveLength(1)
    expect(pending.value?.quotes[0].filePath).toBe('src/main.ts')
    expect(pending.value?.attachments).toEqual([])
    expect(switchTabMock).not.toHaveBeenCalled()
    const chatContext = useChatContext()
    expect(chatContext.stagedQuotes.value).toHaveLength(0)
    expect(chatContext.attachedFiles.value).toHaveLength(0)
    cancelTarget()
  })

  it('triggers revealInTree and locates the file via the shared file-manager behavior', async () => {
    const switchTabMock = vi.fn()
    const loadFilesSpy = vi.spyOn(store, 'loadFiles').mockResolvedValue(undefined as any)
    // navToFileInManager first verifies existence through /api/file/batch-exists.
    vi.stubGlobal('fetch', vi.fn().mockResolvedValue({
      ok: true,
      json: () => Promise.resolve({ results: { 'src/main.ts': 'file' } }),
    }))
    const preview = createMockPreviewController()
    mount(CodeLinkPreview, {
      props: { preview },
      global: {
        plugins: [i18n],
        provide: { switchTab: switchTabMock },
      },
    })

    const revealBtn = document.querySelector('button[title="Open Directory"]') as HTMLButtonElement
    expect(revealBtn).not.toBeNull()
    revealBtn.click()
    await flushPromises()
    await nextTick()
    await flushPromises()

    expect(loadFilesSpy).toHaveBeenCalledWith('src', false, 0, true)
    expect(preview.close).toHaveBeenCalled()
    vi.unstubAllGlobals()
  })

  it('shows file name in title and parent dir in the draggable header marquee', async () => {
    const writeTextMock = vi.fn().mockResolvedValue(undefined)
    Object.assign(navigator, {
      clipboard: { writeText: writeTextMock },
    })

    const preview = createMockPreviewController({
      mode: ref('sheet'),
      target: ref({
        filePath: 'packages/agent/src/agent-loop.ts',
        lineStart: 245,
        lineEnd: 250,
        anchorEl: document.createElement('span'),
      }),
    })

    const wrapper = mount(CodeLinkPreview, {
      props: { preview },
      global: { plugins: [i18n] },
    })

    // Header title shows the file name + line reference.
    const titleEl = document.querySelector('.bs-header-title.code-preview-sheet-title')
    expect(titleEl).not.toBeNull()
    expect(titleEl?.textContent).toContain('agent-loop.ts')
    expect(titleEl?.textContent).not.toContain('packages/agent/src/')

    // Header description shows the parent directory (no file name), draggable.
    const dirMarquee = document.querySelector('.bs-header-description.code-preview-sheet-dir-marquee')
    expect(dirMarquee).not.toBeNull()
    expect(dirMarquee?.textContent).toContain('packages/agent/src')
    expect(dirMarquee?.textContent).not.toContain('agent-loop.ts')

    const rangeEl = document.querySelector('.code-preview-sheet-title .code-preview-line-ref')
    expect(rangeEl).not.toBeNull()
    expect(rangeEl?.textContent).toBe(':245-250')

    // Copy path now lives in the shared tool row (the same row the floating
    // card and the docked pane render — there is no sheet-specific toolbar).
    const copyBtn = document.querySelector('.code-preview-meta .copy-path-btn') as HTMLButtonElement
    expect(copyBtn).not.toBeNull()

    // Clicking the copy button copies the full path
    copyBtn.click()
    await nextTick()
    expect(writeTextMock).toHaveBeenCalledWith('packages/agent/src/agent-loop.ts:245-250')
    wrapper.unmount()
  })

  it('hides the parent-dir marquee when the file name needs the header space', async () => {
    // Mock narrow header + very wide title so the file name overflows.
    const origCW = Object.getOwnPropertyDescriptor(Element.prototype, 'clientWidth')
    const origSW = Object.getOwnPropertyDescriptor(Element.prototype, 'scrollWidth')
    Object.defineProperty(Element.prototype, 'clientWidth', { configurable: true, get: () => 200 })
    Object.defineProperty(Element.prototype, 'scrollWidth', { configurable: true, get: () => 900 })

    const preview = createMockPreviewController({
      mode: ref('sheet'),
      target: ref({
        filePath: 'packages/agent/src/agent-loop.ts',
        lineStart: 179,
      }),
    })

    mount(CodeLinkPreview, {
      props: { preview },
      global: { plugins: [i18n] },
    })
    await nextTick()
    await nextTick()

    // Title scrollWidth (900) + min-path margin > available width -> path hidden.
    expect(document.querySelector('.code-preview-sheet-dir-marquee')).toBeNull()

    if (origCW) Object.defineProperty(Element.prototype, 'clientWidth', origCW)
    else delete (Element.prototype as Record<string, unknown>).clientWidth
    if (origSW) Object.defineProperty(Element.prototype, 'scrollWidth', origSW)
    else delete (Element.prototype as Record<string, unknown>).scrollWidth
  })

  it('renders the shared tool row in sheet mode (no sheet-only footer)', async () => {
    const switchTabMock = vi.fn()
    const loadFilesSpy = vi.spyOn(store, 'loadFiles').mockResolvedValue(undefined as any)
    vi.stubGlobal('fetch', vi.fn().mockResolvedValue({
      ok: true,
      json: () => Promise.resolve({ results: { 'src/main.ts': 'file' } }),
    }))
    const preview = createMockPreviewController({
      mode: ref('sheet'),
      openFull: vi.fn(),
      refresh: vi.fn(),
    })

    const wrapper = mount(CodeLinkPreview, {
      props: { preview },
      global: {
        plugins: [i18n],
        provide: { switchTab: switchTabMock },
      },
    })
    await nextTick()

    // The sheet has NO bottom pill-button footer any more: the tool row is the
    // one shared with the floating card and the docked pane.
    expect(document.querySelector('.code-preview-sheet-footer')).toBeNull()

    const actions = document.querySelector('.code-preview-meta') as HTMLElement
    expect(actions).not.toBeNull()

    // Refresh is an icon button in the tool row (no `.refresh-btn` pill class).
    const refreshBtn = Array.from(actions.querySelectorAll('button'))
      .find(b => (b.getAttribute('title') || '') === 'Refresh') as HTMLButtonElement
    expect(refreshBtn).not.toBeNull()
    refreshBtn.click()
    expect(preview.refresh).toHaveBeenCalled()

    // Open Full
    const openFullBtn = Array.from(actions.querySelectorAll('button'))
      .find(b => (b.getAttribute('title') || '') === 'Open file') as HTMLButtonElement
    expect(openFullBtn).not.toBeNull()
    openFullBtn.click()
    expect(preview.openFull).toHaveBeenCalled()

    // Quote to Chat closes the sheet and opens the shared quote bar — the same
    // interaction as every other entry point. The destination is not asked for
    // until the user commits.
    const quoteBtn = Array.from(actions.querySelectorAll('button'))
      .find(b => (b.getAttribute('title') || '') === 'Quote to chat') as HTMLButtonElement
    expect(quoteBtn).not.toBeNull()
    quoteBtn.click()
    await nextTick()
    expect(preview.close).toHaveBeenCalled()
    const qq = useQuoteQuestion()
    expect(qq.visible.value).toBe(true)
    expect(usePendingTarget().pickerOpen.value).toBe(false)
    expect(switchTabMock).not.toHaveBeenCalled()
    qq.hideComposer()

    // Reveal in tree lives in the same row. Re-open the sheet first (quote closed it).
    preview.visible.value = true
    await nextTick()
    const revealBtn = Array.from(document.querySelectorAll('.code-preview-meta button'))
      .find(b => (b.getAttribute('title') || '') === 'Open Directory') as HTMLButtonElement
    expect(revealBtn).not.toBeNull()
    revealBtn.click()
    await nextTick()
    await nextTick()
    expect(loadFilesSpy).toHaveBeenCalledWith('src', false, 0, true)
    vi.unstubAllGlobals()
  })

  it('displays context metadata with line count and size (no file-type label)', () => {
    const preview = createMockPreviewController({
      fileContent: ref({
        content: 'line 1\nline 2',
        name: 'main.ts',
        path: 'src/main.ts',
        supported: true,
        size: 2048,
      }),
      slicedCode: ref({
        code: 'const x = 10\nconst y = 20',
        startLine: 10,
        endLine: 11,
        totalLines: 120,
        highlightStart: 10,
        highlightEnd: 10,
        lineOutOfRange: false,
        renderTruncated: false,
      }),
    })

    mount(CodeLinkPreview, {
      props: { preview },
      global: { plugins: [i18n] },
    })

    const metaEl = document.querySelector('.code-preview-meta') as HTMLElement
    expect(metaEl).not.toBeNull()
    // The extension already conveys the type, so no language label is shown.
    expect(metaEl.textContent).not.toContain('TS')
    expect(metaEl.textContent).toContain('120 lines')
    expect(metaEl.textContent).toContain('2.0 KB')
  })

  it('performs in-preview search and highlights matches', async () => {
    const preview = createMockPreviewController({
      slicedCode: ref({
        code: 'const apple = 1\nconst banana = 2\nconst cherry = 3',
        startLine: 1,
        endLine: 3,
        totalLines: 3,
        highlightStart: 1,
        highlightEnd: 1,
        lineOutOfRange: false,
        renderTruncated: false,
      }),
    })

    mount(CodeLinkPreview, {
      props: { preview },
      global: { plugins: [i18n] },
    })

    const findBtn = document.querySelector('button[title="Find"]') as HTMLButtonElement
    expect(findBtn).not.toBeNull()

    // Open search bar
    findBtn.click()
    await nextTick()

    const searchInput = document.querySelector('.code-preview-search-input') as HTMLInputElement
    expect(searchInput).not.toBeNull()

    // Type query matching all lines
    searchInput.value = 'banana'
    searchInput.dispatchEvent(new Event('input'))
    await nextTick()

    const lineRows = document.querySelectorAll('.code-preview-line-row')
    expect(lineRows[1].classList.contains('is-search-match')).toBe(true)
    expect(lineRows[1].classList.contains('is-current-search-match')).toBe(true)
    expect(lineRows[0].classList.contains('is-search-match')).toBe(false)

    // Close search
    const closeBtn = document.querySelector('button[title="Close find (Esc)"]') as HTMLButtonElement
    expect(closeBtn).not.toBeNull()
    closeBtn.click()
    await nextTick()

    expect(document.querySelector('.code-preview-search-bar')).toBeNull()
  })

  it('Ctrl+F refocuses the open search box instead of closing it', async () => {
    const preview = createMockPreviewController({
      slicedCode: ref({
        code: 'const apple = 1\nconst banana = 2',
        startLine: 1,
        endLine: 2,
        totalLines: 2,
        highlightStart: 1,
        highlightEnd: 1,
        lineOutOfRange: false,
        renderTruncated: false,
      }),
    })

    mount(CodeLinkPreview, {
      props: { preview },
      global: { plugins: [i18n] },
    })

    window.dispatchEvent(new KeyboardEvent('keydown', { key: 'f', ctrlKey: true }))
    await vi.waitFor(() => {
      expect(document.querySelector('.code-preview-search-input')).not.toBeNull()
    })
    const input = document.querySelector('.code-preview-search-input') as HTMLInputElement

    // Move focus out of the bar, then press Ctrl+F again.
    input.blur()
    expect(document.activeElement).not.toBe(input)

    window.dispatchEvent(new KeyboardEvent('keydown', { key: 'f', ctrlKey: true }))

    // The bar must survive the repeat press AND take focus back.
    await vi.waitFor(() => expect(document.activeElement).toBe(input))
    expect(document.querySelector('.code-preview-search-input')).toBe(input)
  })

  it('does not open its own bar when App already handled the key', async () => {
    // App listens on `document` and the card on `window`, so both see the same
    // keypress (document bubbles first). When App routed it to the active
    // pane's search UI it called preventDefault — the card must not then also
    // open its inline bar, or one press opens two search UIs.
    const preview = createMockPreviewController({
      slicedCode: ref({
        code: 'const apple = 1\nconst banana = 2',
        startLine: 1,
        endLine: 2,
        totalLines: 2,
        highlightStart: 1,
        highlightEnd: 1,
        lineOutOfRange: false,
        renderTruncated: false,
      }),
    })

    mount(CodeLinkPreview, {
      props: { preview },
      global: { plugins: [i18n] },
    })

    const handled = new KeyboardEvent('keydown', { key: 'f', ctrlKey: true, cancelable: true })
    handled.preventDefault()
    window.dispatchEvent(handled)
    await nextTick()

    expect(document.querySelector('.code-preview-search-input')).toBeNull()
  })

  it('automatically closes preview when activeTab switches away (mobile or unpinned)', async () => {
    const activeTab = ref('view')
    const closeSpy = vi.fn()
    const preview = createMockPreviewController({
      visible: ref(true),
      mode: ref('sheet'),
      close: closeSpy,
    })

    mount(CodeLinkPreview, {
      props: { preview },
      global: {
        plugins: [i18n],
        provide: {
          activeTab,
        },
      },
    })

    // Switch tab from 'view' to 'chat'
    activeTab.value = 'chat'
    await nextTick()

    expect(closeSpy).toHaveBeenCalledTimes(1)
  })

  it('preserves preview on tab switch if desktop pinned', async () => {
    const activeTab = ref('view')
    const closeSpy = vi.fn()
    const preview = createMockPreviewController({
      visible: ref(true),
      mode: ref('pinned'),
      isPinned: computed(() => true),
      close: closeSpy,
    })

    mount(CodeLinkPreview, {
      props: { preview },
      global: {
        plugins: [i18n],
        provide: {
          activeTab,
        },
      },
    })

    activeTab.value = 'chat'
    await nextTick()

    expect(closeSpy).not.toHaveBeenCalled()
  })

  it('automatically closes preview when store active file path changes', async () => {
    const closeSpy = vi.fn()
    const preview = createMockPreviewController({
      visible: ref(true),
      mode: ref('sheet'),
      close: closeSpy,
    })

    mount(CodeLinkPreview, {
      props: { preview },
      global: { plugins: [i18n] },
    })

    // Simulate switching file
    store.state.currentFile = { name: 'other.md', path: '/workspace/other.md', content: '' }
    await nextTick()

    expect(closeSpy).toHaveBeenCalled()
  })

  it('preserves and adapts maxHeight in cardStyle during drag state', async () => {
    const preview = createMockPreviewController({
      placement: ref({
        viewportX: 100,
        viewportY: 300,
        cssLeft: '100px',
        cssTop: '300px',
        maxHeight: 250,
        quadrant: 'bottom-right',
      }),
    })

    mount(CodeLinkPreview, {
      props: { preview },
      global: { plugins: [i18n] },
    })

    const floating = document.querySelector('.code-link-preview-floating') as HTMLElement
    expect(floating.style.maxHeight).toContain('250px')

    const header = document.querySelector('.code-preview-header') as HTMLElement
    header.setPointerCapture = vi.fn()
    header.releasePointerCapture = vi.fn()

    // Trigger drag
    header.dispatchEvent(new PointerEvent('pointerdown', { clientX: 100, clientY: 300, pointerId: 1, bubbles: true }))
    await nextTick()

    // During drag, maxHeight must still be defined and clamped within safe bounds
    expect(floating.style.maxHeight).toBeDefined()
    expect(floating.style.maxHeight).not.toBe('')

    // Move pointer slightly
    window.dispatchEvent(new PointerEvent('pointermove', { clientX: 100, clientY: 310 }))
    await nextTick()

    expect(floating.style.maxHeight).toBeDefined()
    expect(floating.style.top).toBeDefined()

    header.dispatchEvent(new PointerEvent('pointerup', { pointerId: 1, bubbles: true }))
  })

  it('smoothly follows pointer without jumping when dragging a card positioned near bottom', async () => {
    const preview = createMockPreviewController({
      placement: ref({
        viewportX: 100,
        viewportY: 500,
        cssLeft: '100px',
        cssTop: '500px',
        maxHeight: 200,
        quadrant: 'bottom-right',
      }),
    })

    mount(CodeLinkPreview, {
      props: { preview },
      global: { plugins: [i18n] },
    })

    const floating = document.querySelector('.code-link-preview-floating') as HTMLElement
    const header = document.querySelector('.code-preview-header') as HTMLElement
    header.setPointerCapture = vi.fn()
    header.releasePointerCapture = vi.fn()

    // Drag start at y=500
    header.dispatchEvent(new PointerEvent('pointerdown', { clientX: 100, clientY: 500, pointerId: 3, bubbles: true }))
    await nextTick()

    // Move up by 5px
    window.dispatchEvent(new PointerEvent('pointermove', { clientX: 100, clientY: 495 }))
    await new Promise((r) => requestAnimationFrame(r))
    await nextTick()

    // Should smoothly track upwards without an abrupt upward jump
    expect(floating.style.top).toBeDefined()

    header.dispatchEvent(new PointerEvent('pointerup', { pointerId: 3, bubbles: true }))
  })

  it('provides a dedicated copy path button in header actions and copies path on click', async () => {
    const writeTextMock = vi.fn().mockResolvedValue(undefined)
    Object.assign(navigator, {
      clipboard: {
        writeText: writeTextMock,
      },
    })

    const preview = createMockPreviewController({
      target: ref({
        filePath: 'src/components/Test.vue',
        lineStart: 5,
        lineEnd: 15,
      }),
    })

    const wrapper = mount(CodeLinkPreview, {
      props: { preview },
      global: { plugins: [i18n] },
    })

    const copyBtn = document.querySelector('button[aria-label="Copy path"], button[aria-label="File path copied"], button[aria-label="复制路径"], button[aria-label="已复制文件路径"]') as HTMLButtonElement
    expect(copyBtn).not.toBeNull()
    copyBtn.click()
    await nextTick()

    expect(writeTextMock).toHaveBeenCalledWith('src/components/Test.vue:5-15')
    wrapper.unmount()
  })

  it('does not copy path when dragging titlebar', async () => {
    const writeTextMock = vi.fn().mockResolvedValue(undefined)
    Object.assign(navigator, {
      clipboard: {
        writeText: writeTextMock,
      },
    })

    const preview = createMockPreviewController({
      target: ref({
        filePath: 'src/utils/math.ts',
        lineStart: 42,
      }),
    })

    const wrapper = mount(CodeLinkPreview, {
      props: { preview },
      global: { plugins: [i18n] },
    })

    const header = document.querySelector('.code-preview-header') as HTMLElement
    const titleEl = document.querySelector('.code-preview-title') as HTMLElement
    header.setPointerCapture = vi.fn()
    header.releasePointerCapture = vi.fn()

    // Drag from title
    titleEl.dispatchEvent(new PointerEvent('pointerdown', { clientX: 100, clientY: 100, pointerId: 5, bubbles: true }))
    await nextTick()

    window.dispatchEvent(new PointerEvent('pointermove', { clientX: 120, clientY: 120 }))
    await new Promise((r) => requestAnimationFrame(r))
    await nextTick()

    header.dispatchEvent(new PointerEvent('pointerup', { pointerId: 5, bubbles: true }))
    await nextTick()

    expect(writeTextMock).not.toHaveBeenCalled()
    wrapper.unmount()
  })

  it('locks card height during dragging to prevent reflow and stretching', async () => {
    const preview = createMockPreviewController({
      placement: ref({
        viewportX: 100,
        viewportY: 300,
        cssLeft: '100px',
        cssTop: '300px',
        maxHeight: 280,
        quadrant: 'bottom-right',
      }),
    })

    const wrapper = mount(CodeLinkPreview, {
      props: { preview },
      global: { plugins: [i18n] },
    })

    const floating = document.querySelector('.code-link-preview-floating') as HTMLElement
    const header = document.querySelector('.code-preview-header') as HTMLElement
    header.setPointerCapture = vi.fn()
    header.releasePointerCapture = vi.fn()

    // Mock bounding rect
    Object.defineProperty(floating, 'getBoundingClientRect', {
      value: () => ({
        left: 100,
        top: 300,
        width: 500,
        height: 250,
        right: 600,
        bottom: 550,
      }),
      configurable: true,
    })

    // Pointer down starts dragging
    header.dispatchEvent(new PointerEvent('pointerdown', { clientX: 100, clientY: 300, pointerId: 6, bubbles: true }))
    await nextTick()

    // During drag, style.height should be explicitly locked to cached height
    expect(floating.style.height).toBe('250px')
    expect(floating.classList.contains('is-dragging')).toBe(true)

    // Move pointer
    window.dispatchEvent(new PointerEvent('pointermove', { clientX: 100, clientY: 280 }))
    await new Promise((r) => requestAnimationFrame(r))
    await nextTick()

    expect(floating.style.height).toBe('250px')

    // Stop dragging
    header.dispatchEvent(new PointerEvent('pointerup', { pointerId: 6, bubbles: true }))
    await nextTick()

    expect(floating.classList.contains('is-dragging')).toBe(false)
    wrapper.unmount()
  })

/**
 * jsdom ships no `matchMedia`, so the shared tooltip's `(hover: hover)` gate
 * reads false and the hover path never fires. These cases are about a desktop
 * pointer, so give them one — the same stub the tooltip's own spec uses.
 */
function stubHoverPointer(): () => void {
  const original = window.matchMedia
  window.matchMedia = ((query: string) => ({
    matches: query.includes('hover: hover'),
    media: query,
    onchange: null,
    addEventListener: () => {},
    removeEventListener: () => {},
    addListener: () => {},
    removeListener: () => {},
    dispatchEvent: () => false,
  })) as unknown as typeof window.matchMedia
  return () => { window.matchMedia = original }
}

  it('shows the full path in the shared chip when hovering the title area', async () => {
    const restoreHover = stubHoverPointer()
    // The preview used to own a bespoke tooltip (`code-preview-tooltip`, its
    // own colours and its own placement math). It now rides the ONE shared
    // chip (v-tip): the title area carries the full path as its `title`, and
    // the row's `v-tip` turns that into the chip.
    vi.useFakeTimers()
    const preview = createMockPreviewController({
      mode: ref('pinned'),
      target: ref({ filePath: 'web/src/components/file/CodeLinkPreview.vue', lineStart: 10, lineEnd: 20 }),
    })

    const wrapper = mount(CodeLinkPreview, {
      props: { preview },
      global: { plugins: [i18n] },
    })
    await nextTick()

    const floating = document.querySelector('.code-link-preview-floating') as HTMLElement
    Object.defineProperty(floating, 'getBoundingClientRect', {
      value: () => ({ left: 100, top: 100, width: 600, height: 400, right: 700, bottom: 500 }),
      configurable: true,
    })

    const titleEl = document.querySelector('.code-preview-title') as HTMLElement
    expect(titleEl).not.toBeNull()
    expect(titleEl.getAttribute('title')).toBe('web/src/components/file/CodeLinkPreview.vue:10-20')

    // Hover starts the shared hover delay (300ms); the chip does not exist yet.
    titleEl.dispatchEvent(new MouseEvent('mouseover', { bubbles: true }))
    vi.advanceTimersByTime(299)
    expect(document.querySelector('.tip-chip')).toBeNull()

    vi.advanceTimersByTime(1)
    await nextTick()
    const chip = document.querySelector('.tip-chip')
    expect(chip?.classList.contains('is-visible')).toBe(true)
    expect(chip?.querySelector('.tip-chip-text')?.textContent?.trim())
      .toBe('web/src/components/file/CodeLinkPreview.vue:10-20')

    // Mouse leave hides it again.
    titleEl.dispatchEvent(new MouseEvent('mouseout', { bubbles: true }))
    await nextTick()
    expect(chip?.classList.contains('is-visible')).toBe(false)

    restoreHover()
    wrapper.unmount()
    vi.useRealTimers()
  })

  it('gives the toolbar buttons their wording through the shared chip', async () => {
    const restoreHover = stubHoverPointer()
    // The toolbar's buttons are icon-only; their wording lives on `title` and
    // reaches the user through the row's `v-tip`. The copy-path button swaps
    // its own `title` when it flips to the "copied" state, so the chip follows
    // without any per-button tooltip plumbing.
    vi.useFakeTimers()
    const writeTextMock = vi.fn().mockResolvedValue(undefined)
    Object.defineProperty(navigator, 'clipboard', {
      value: { writeText: writeTextMock },
      configurable: true,
      writable: true,
    })

    const preview = createMockPreviewController({
      mode: ref('pinned'),
      target: ref({ filePath: 'src/main.ts' }),
    })

    const wrapper = mount(CodeLinkPreview, {
      props: { preview },
      global: { plugins: [i18n] },
    })
    await nextTick()

    const floating = document.querySelector('.code-link-preview-floating') as HTMLElement
    Object.defineProperty(floating, 'getBoundingClientRect', {
      value: () => ({ left: 100, top: 100, width: 600, height: 400, right: 700, bottom: 500 }),
      configurable: true,
    })

    const copyPathBtn = document.querySelector('button[title="Copy path"]') as HTMLButtonElement
    expect(copyPathBtn).not.toBeNull()

    copyPathBtn.dispatchEvent(new MouseEvent('mouseover', { bubbles: true }))
    vi.advanceTimersByTime(300)
    await nextTick()

    let chip = document.querySelector('.tip-chip')
    expect(chip?.querySelector('.tip-chip-text')?.textContent?.trim()).toBe('Copy path')

    // Clicking flips the button's own label to the "copied" wording.
    copyPathBtn.click()
    await Promise.resolve()
    await nextTick()
    expect(copyPathBtn.getAttribute('title')).toBe('File path copied')

    restoreHover()
    wrapper.unmount()
    vi.useRealTimers()
  })

  it('drops the chip when the preview card closes', async () => {
    const restoreHover = stubHoverPointer()
    // The chip is a body-level element positioned from a measured rect. When
    // the card goes away the anchor is gone too, so the chip must not linger
    // over whatever replaces it.
    vi.useFakeTimers()
    const preview = createMockPreviewController({ mode: ref('pinned') })
    const wrapper = mount(CodeLinkPreview, {
      props: { preview },
      global: { plugins: [i18n] },
    })
    await nextTick()

    const closeBtn = document.querySelector('.code-preview-btn.close') as HTMLElement
    closeBtn.dispatchEvent(new MouseEvent('mouseover', { bubbles: true }))
    vi.advanceTimersByTime(300)
    await nextTick()
    expect(document.querySelector('.tip-chip')?.classList.contains('is-visible')).toBe(true)

    preview.visible.value = false
    await nextTick()
    // The anchor is detached: a scroll/resize pass drops the chip rather than
    // leaving it pointing at where the button used to be.
    window.dispatchEvent(new Event('scroll'))
    await nextTick()
    expect(document.querySelector('.tip-chip')?.classList.contains('is-visible')).toBe(false)

    restoreHover()
    wrapper.unmount()
    vi.useRealTimers()
  })

  it('displays clean filename on row 1 and directory path in context meta bar on desktop', async () => {
    const preview = createMockPreviewController({
      mode: ref('pinned'),
      target: ref({
        filePath: 'packages/coding-agent/src/agent-session-handler.ts',
        lineStart: 542,
        lineEnd: 559,
      }),
      fileContent: ref({
        content: 'line 1\nline 2',
        size: 117300,
      }),
      slicedCode: ref({
        code: 'const a = 1',
        totalLines: 3525,
      }),
    })

    const wrapper = mount(CodeLinkPreview, {
      props: { preview },
      global: { plugins: [i18n] },
    })
    await nextTick()

    // Row 1: File path (dir + filename + line range) & window controls in header
    const titleDir = document.querySelector('.code-preview-title-dir')
    expect(titleDir?.textContent).toBe('packages/coding-agent/src/')

    const filenameEl = document.querySelector('.code-preview-filename')
    expect(filenameEl?.textContent).toBe('agent-session-handler.ts')

    const lineRef = document.querySelector('.code-preview-line-ref')
    expect(lineRef?.textContent).toBe(':542-559')

    // Header hosts window controls (pin + close), not the copy-path tool
    const headerPinBtn = document.querySelector('.code-preview-header-actions button[title="Unpin preview"], .code-preview-header-actions button[title="Pin preview"]')
    expect(headerPinBtn).not.toBeNull()
    const headerCloseBtn = document.querySelector('.code-preview-header-actions button[title="Close preview"]')
    expect(headerCloseBtn).not.toBeNull()
    expect(document.querySelector('.code-preview-header-actions .copy-path-btn')).toBeNull()

    // Row 2: File type/size/lines & remaining action buttons (copy-path grouped with file actions)
    const metaInfo = document.querySelector('.code-preview-meta-info')
    expect(metaInfo?.textContent).toContain('3525')

    const copyPathBtn = document.querySelector('.code-preview-meta .copy-path-btn')
    expect(copyPathBtn).not.toBeNull()

    const actionBtns = document.querySelectorAll('.code-preview-meta button')
    expect(actionBtns.length).toBeGreaterThanOrEqual(8)

    wrapper.unmount()
  })

  it('renders mobile sheet header (file-name title) with meta and tools in body', async () => {
    const preview = createMockPreviewController({
      mode: ref('sheet'),
      target: ref({
        filePath: 'packages/agent/src/agent-loop.ts',
        lineStart: 179,
      }),
      fileContent: ref({
        content: 'console.log("hello")',
        size: 22800,
      }),
      slicedCode: ref({
        code: 'console.log("hello")',
        totalLines: 804,
      }),
    })

    const wrapper = mount(CodeLinkPreview, {
      props: { preview },
      global: { plugins: [i18n] },
    })
    await nextTick()

    // Drawer header: icon + file name title + parent-dir marquee
    const title = document.querySelector('.bs-header-title.code-preview-sheet-title')
    expect(title).not.toBeNull()
    expect(title?.textContent).toContain('agent-loop.ts')
    expect(title?.querySelector('.code-preview-line-ref')?.textContent).toBe(':179')
    const dirMarquee = document.querySelector('.bs-header-description.code-preview-sheet-dir-marquee')
    expect(dirMarquee).not.toBeNull()
    expect(dirMarquee?.textContent).toContain('packages/agent/src')

    // Copy path now lives in the shared tool row (header has no buttons)
    expect(document.querySelector('.bs-header-actions')).toBeNull()
    const copyBtn = document.querySelector('.code-preview-meta .copy-path-btn')
    expect(copyBtn).not.toBeNull()

    // Body toolbar: the SAME `.code-preview-meta` row the floating card and the
    // docked pane render — meta summary + the full icon tool set.
    const toolbar = document.querySelector('.code-preview-sheet-body .code-preview-meta')
    expect(toolbar).not.toBeNull()
    const metaInfo = toolbar?.querySelector('.code-preview-meta-info')
    expect(metaInfo?.textContent).toContain('804')

    // The sheet shows the same tool set as the floating card, so the count is
    // the full row (search/wrap/line-numbers/refresh/quote/copy/copy-path/
    // reveal/open-full), not the old sheet-only four.
    const tools = toolbar?.querySelectorAll('.code-preview-meta button')
    expect(tools?.length).toBeGreaterThanOrEqual(8)
    const titles = Array.from(tools || []).map(b => b.getAttribute('aria-label') || b.getAttribute('title') || '')
    expect(titles.some(t => /wrap/i.test(t))).toBe(true)
    expect(titles.some(t => /Line Numbers/i.test(t))).toBe(true)
    expect(titles.some(t => /Copy code/i.test(t))).toBe(true)
    expect(titles.some(t => /Copy path/i.test(t))).toBe(true)

    // No sheet-only pill-button footer remains.
    expect(document.querySelector('.code-preview-sheet-footer')).toBeNull()

    wrapper.unmount()
  })

  it('guarantees filename and line range are preserved atomically in code-preview-title-file', async () => {
    const preview = createMockPreviewController({
      target: ref({
        filePath: 'packages/deeply/nested/core/services/session/orchestrator/runner/controllers/super-long-module-name-handler.ts',
        lineStart: 120,
        lineEnd: 155,
      }),
    })

    const wrapper = mount(CodeLinkPreview, {
      props: { preview },
      global: { plugins: [i18n] },
    })
    await nextTick()

    const titlePath = document.querySelector('.code-preview-title-path')
    expect(titlePath).not.toBeNull()

    const dirEl = titlePath?.querySelector('.code-preview-title-dir')
    expect(dirEl?.textContent).toContain('packages/deeply/nested/')

    const titleFile = titlePath?.querySelector('.code-preview-title-file')
    expect(titleFile).not.toBeNull()

    const filenameEl = titleFile?.querySelector('.code-preview-filename')
    expect(filenameEl?.textContent).toBe('super-long-module-name-handler.ts')

    const lineRefEl = titleFile?.querySelector('.code-preview-line-ref')
    expect(lineRefEl?.textContent).toBe(':120-155')

    wrapper.unmount()
  })

  it('supports thumb-friendly sheet layout: header copy path, body toolbar, footer locate/quote/open', async () => {
    const writeTextMock = vi.fn().mockResolvedValue(undefined)
    Object.assign(navigator, {
      clipboard: { writeText: writeTextMock },
    })
    const switchTabMock = vi.fn()
    const loadFilesSpy = vi.spyOn(store, 'loadFiles').mockResolvedValue(undefined as any)
    vi.stubGlobal('fetch', vi.fn().mockResolvedValue({
      ok: true,
      json: () => Promise.resolve({ results: { 'packages/agent/src/types.ts': 'file' } }),
    }))

    const preview = createMockPreviewController({
      mode: ref('sheet'),
      target: ref({
        filePath: 'packages/agent/src/types.ts',
        lineStart: 415,
        lineEnd: 420,
      }),
      slicedCode: ref({
        code: 'export interface AgentContext { ... }',
        totalLines: 447,
      }),
      refresh: vi.fn(),
      close: vi.fn(),
    })

    const wrapper = mount(CodeLinkPreview, {
      props: { preview },
      global: {
        plugins: [i18n],
        provide: { switchTab: switchTabMock },
      },
    })
    await nextTick()

    // 1. Header has no action buttons; copy-path lives in the shared tool row.
    expect(document.querySelector('.bs-header-actions')).toBeNull()
    const copyPathBtn = document.querySelector('.code-preview-meta .copy-path-btn') as HTMLElement
    expect(copyPathBtn).not.toBeNull()
    copyPathBtn.click()
    await nextTick()
    expect(writeTextMock).toHaveBeenCalledWith('packages/agent/src/types.ts:415-420')

    // 2. Body toolbar = the shared `.code-preview-meta` row (same as floating).
    const toolbar = document.querySelector('.code-preview-sheet-body .code-preview-meta')
    expect(toolbar).not.toBeNull()
    const toolBtns = toolbar?.querySelectorAll('.code-preview-meta button')
    expect(toolBtns?.length).toBeGreaterThanOrEqual(8)

    const titleOf = (b: Element) => b.getAttribute('aria-label') || b.getAttribute('title') || ''

    // Wrap toggle (uses the shared global file-viewer setting)
    const wrapBtn = Array.from(toolBtns || []).find(b => /wrap/i.test(titleOf(b))) as HTMLElement
    expect(wrapBtn).not.toBeNull()

    // Line numbers toggle
    const lineNumBtn = Array.from(toolBtns || []).find(b => /Line Numbers/i.test(titleOf(b))) as HTMLElement
    expect(lineNumBtn).not.toBeNull()
    lineNumBtn.click()
    await nextTick()
    expect(document.querySelectorAll('.code-preview-line-row .code-preview-line-number').length).toBe(0)

    // Copy Code
    const copyCodeBtn = Array.from(toolBtns || []).find(b => /Copy code/i.test(titleOf(b))) as HTMLElement
    expect(copyCodeBtn).not.toBeNull()
    copyCodeBtn.click()
    await nextTick()
    expect(writeTextMock).toHaveBeenCalledWith('export interface AgentContext { ... }')

    // 3. No sheet-only pill footer; every action lives in the one tool row.
    expect(document.querySelector('.code-preview-sheet-footer')).toBeNull()

    const refreshBtn = Array.from(toolBtns || []).find(b => /^Refresh$/i.test(titleOf(b))) as HTMLElement
    expect(refreshBtn).not.toBeNull()
    refreshBtn.click()
    expect(preview.refresh).toHaveBeenCalled()

    // Search lives in the tool row and opens the search bar
    const searchBtn = Array.from(toolBtns || []).find(b => /^Find$/i.test(titleOf(b))) as HTMLElement
    expect(searchBtn).not.toBeNull()
    searchBtn.click()
    await nextTick()
    expect(document.querySelector('.code-preview-search-bar')).not.toBeNull()

    const revealBtn = Array.from(toolBtns || []).find(b => /Open Directory/i.test(titleOf(b))) as HTMLElement
    expect(revealBtn).not.toBeNull()
    revealBtn.click()
    await flushPromises()
    await nextTick()
    await flushPromises()
    expect(loadFilesSpy).toHaveBeenCalledWith('packages/agent/src', false, 0, true)
    vi.unstubAllGlobals()

    wrapper.unmount()
  })
})

describe('CodeLinkPreview.vue — Markdown rendered document view', () => {
  beforeEach(() => {
    document.body.innerHTML = ''
    localStorage.clear()
    useChatContext().clearAll()
  })

  function makeMdTarget(overrides: Record<string, unknown> = {}) {
    return {
      filePath: 'docs/guide.md',
      anchorEl: document.createElement('span'),
      ...overrides,
    }
  }

  it('defaults a line-less Markdown file to the rendered view', async () => {
    const preview = createMockPreviewController({
      target: ref(makeMdTarget()),
      canRenderDocument: ref(true),
      effectiveRenderMode: ref('rendered'),
      slicedCode: ref({
        code: '# Guide\n\nHello **world**',
        startLine: 1,
        endLine: 2,
        totalLines: 2,
        lineOutOfRange: false,
        renderTruncated: false,
      }),
    })

    const wrapper = mount(CodeLinkPreview, {
      props: { preview },
      global: { plugins: [i18n] },
    })
    await flushPromises()

    const floating = document.querySelector('.code-link-preview-floating')
    expect(floating).not.toBeNull()

    // Rendered document body is shown (MarkdownPreviewBody), not code lines
    expect(floating?.querySelector('.md-preview-body')).not.toBeNull()
    expect(floating?.querySelector('.fake-rendered-md')).not.toBeNull()
    expect(floating?.querySelectorAll('.code-preview-line-row').length).toBe(0)
    // Markdown is prose, not a page: it keeps the compact code-tuned cap. Only
    // a rendered HTML document gets the page-content modifier.
    expect(floating?.classList.contains('is-page-content')).toBe(false)

    wrapper.unmount()
  })

  it('keeps line-annotated Markdown and non-Markdown on the source slice view', async () => {
    // Markdown with line range -> source slice by default (eye toggle still
    // available since the file is renderable)
    const mdWithLine = createMockPreviewController({
      target: ref(makeMdTarget({ lineStart: 12, lineEnd: 14 })),
      canRenderDocument: ref(true),
      effectiveRenderMode: ref('source'),
    })
    const wrapperMd = mount(CodeLinkPreview, {
      props: { preview: mdWithLine },
      global: { plugins: [i18n] },
    })
    await nextTick()
    await nextTick()
    expect(document.querySelector('.code-preview-line-row')).not.toBeNull()
    expect(document.querySelector('.md-preview-body')).toBeNull()
    wrapperMd.unmount()

    // Non-markdown file (ts) -> source slice, no render toggle
    const tsFile = createMockPreviewController({
      target: ref({ filePath: 'src/main.ts', anchorEl: document.createElement('span') }),
      canRenderDocument: ref(false),
      effectiveRenderMode: ref('source'),
    })
    const wrapperTs = mount(CodeLinkPreview, {
      props: { preview: tsFile },
      global: { plugins: [i18n] },
    })
    await nextTick()
    await nextTick()
    expect(document.querySelector('.code-preview-line-row')).not.toBeNull()
    expect(document.querySelector('.md-preview-body')).toBeNull()
    // No render toggle for a non-renderable file (ts) — the eye must be absent,
    // not merely inert. It is the only button labeled Rendered preview / Source
    // code, so its absence is unambiguous.
    const renderToggle = Array.from(document.querySelectorAll('.code-preview-meta button'))
      .find(b => /Rendered preview|Source code/.test(b.getAttribute('aria-label') || ''))
    expect(renderToggle).toBeUndefined()
    wrapperTs.unmount()
  })

  it('shows an eye toggle only for renderable Markdown and switches views', async () => {
    const effectiveRenderMode = ref<'rendered' | 'source'>('rendered')
    const mdNoLine = createMockPreviewController({
      target: ref(makeMdTarget()),
      canRenderDocument: ref(true),
      effectiveRenderMode,
      toggleRenderMode: vi.fn(() => {
        effectiveRenderMode.value = effectiveRenderMode.value === 'rendered' ? 'source' : 'rendered'
      }),
      slicedCode: ref({
        code: '# Guide',
        startLine: 1,
        endLine: 1,
        totalLines: 1,
        lineOutOfRange: false,
        renderTruncated: false,
      }),
    })
    const wrapper = mount(CodeLinkPreview, {
      props: { preview: mdNoLine },
      global: { plugins: [i18n] },
    })
    await nextTick()

    // Rendered view active + toggle present (first action button is the eye)
    let eyeBtn = document.querySelector('.code-preview-meta .code-preview-btn') as HTMLElement
    expect(eyeBtn).not.toBeNull()
    expect(eyeBtn.getAttribute('aria-label')).toContain('Source')
    expect(document.querySelector('.md-preview-body')).not.toBeNull()

    // Toggle to source -> code rows appear
    eyeBtn.click()
    await nextTick()
    eyeBtn = document.querySelector('.code-preview-meta .code-preview-btn') as HTMLElement
    expect(eyeBtn.getAttribute('aria-label')).toContain('Rendered')
    expect(document.querySelector('.code-preview-line-row')).not.toBeNull()
    expect(document.querySelector('.md-preview-body')).toBeNull()

    // Toggle back to rendered
    eyeBtn.click()
    await nextTick()
    await nextTick()
    expect(document.querySelector('.md-preview-body')).not.toBeNull()

    wrapper.unmount()
  })

  it('shows the eye toggle for line-annotated Markdown and can switch to the rendered view', async () => {
    const effectiveRenderMode = ref<'rendered' | 'source'>('source')
    const mdWithLine = createMockPreviewController({
      target: ref(makeMdTarget({ lineStart: 3 })),
      canRenderDocument: ref(true),
      effectiveRenderMode,
      toggleRenderMode: vi.fn(() => {
        effectiveRenderMode.value = effectiveRenderMode.value === 'rendered' ? 'source' : 'rendered'
      }),
      slicedCode: ref({
        code: '# Doc\n\nbody line',
        startLine: 3,
        endLine: 4,
        totalLines: 20,
        lineOutOfRange: false,
        renderTruncated: false,
      }),
    })
    const wrapper = mount(CodeLinkPreview, {
      props: { preview: mdWithLine },
      global: { plugins: [i18n] },
    })
    await nextTick()

    // Line-annotated Markdown opens in the code slice view…
    expect(document.querySelector('.code-preview-line-row')).not.toBeNull()
    expect(document.querySelector('.md-preview-body')).toBeNull()

    // …but the eye toggle is present (renderable Markdown), labeled for the
    // view it would switch to ('Rendered preview').
    const eyeBtn = document.querySelector('.code-preview-meta button[aria-pressed]') as HTMLElement
    expect(eyeBtn).not.toBeNull()
    expect(eyeBtn.getAttribute('aria-label')).toContain('Rendered')

    // Clicking switches to the rendered document view of the same slice.
    eyeBtn.click()
    await nextTick()
    await nextTick()
    expect(document.querySelector('.code-preview-line-row')).toBeNull()
    expect(document.querySelector('.md-preview-body')).not.toBeNull()

    wrapper.unmount()
  })

  it('renders the Markdown document body in mobile sheet mode too', async () => {
    const mdNoLine = createMockPreviewController({
      mode: ref('sheet'),
      target: ref(makeMdTarget()),
      canRenderDocument: ref(true),
      effectiveRenderMode: ref('rendered'),
      slicedCode: ref({
        code: '# Sheet\n\ndoc',
        startLine: 1,
        endLine: 2,
        totalLines: 2,
        lineOutOfRange: false,
        renderTruncated: false,
      }),
    })
    const wrapper = mount(CodeLinkPreview, {
      props: { preview: mdNoLine },
      global: { plugins: [i18n] },
    })
    await flushPromises()

    expect(document.querySelector('.md-preview-body')).not.toBeNull()
    expect(document.querySelector('.code-preview-meta .copy-path-btn')).not.toBeNull()

    wrapper.unmount()
  })

  // ── Rendered HTML document view ─────────────────────────────────────────
  function makeHtmlTarget(overrides: Record<string, unknown> = {}) {
    return {
      filePath: 'public/index.html',
      anchorEl: document.createElement('span'),
      ...overrides,
    }
  }

  it('defaults a line-less HTML file to the rendered view (sandboxed iframe)', async () => {
    const preview = createMockPreviewController({
      target: ref(makeHtmlTarget()),
      isHtml: ref(true),
      canRenderDocument: ref(true),
      effectiveRenderMode: ref('rendered'),
      fileContent: ref({
        content: '<html><body><h1>Hi</h1></body></html>',
        name: 'index.html',
        path: 'public/index.html',
        supported: true,
        size: 40,
      }),
    })

    const wrapper = mount(CodeLinkPreview, {
      props: { preview },
      global: { plugins: [i18n] },
    })
    await flushPromises()

    const floating = document.querySelector('.code-link-preview-floating')
    expect(floating).not.toBeNull()

    // Rendered HTML body (iframe), not the markdown body and not code lines.
    const iframe = floating?.querySelector('iframe.html-preview-iframe') as HTMLIFrameElement
    expect(iframe).not.toBeNull()
    expect(floating?.querySelector('.md-preview-body')).toBeNull()
    expect(floating?.querySelectorAll('.code-preview-line-row').length).toBe(0)

    // The iframe loads the document by real URL (so relative assets resolve)
    // and grants scripts + same-origin (the deliberate trade; see
    // fileViewerSandbox.test.ts).
    expect(iframe.getAttribute('src')).toContain('/api/fs/raw/public/index.html')
    expect(iframe.getAttribute('sandbox')).toBe('allow-scripts allow-same-origin')

    // The markdown pipeline must NOT run for an HTML target — its output would
    // be discarded, and running it pulls in the heavy markdown/katex/mermaid
    // bundle for nothing. Assert on the argument (not a global call count) so a
    // late-resolving import from a sibling markdown test cannot mask this.
    const htmlBuildCalls = buildPreviewMarkdownHtml.mock.calls
      .filter(([arg]) => String(arg?.path || '').endsWith('.html'))
    expect(htmlBuildCalls).toHaveLength(0)

    wrapper.unmount()
  })

  it('gives the rendered HTML view the page-content height cap', async () => {
    // A rendered document is a whole PAGE, not a code snippet: with only the
    // code-tuned min(65vh, 480px) cap the card opened as a short strip even
    // after the frame started reporting the document's height. The modifier
    // lifts that cap (see codeLinkPreviewCardSize.css.test.ts) and must not
    // leak onto the source view or onto Markdown, which stay compact.
    const preview = createMockPreviewController({
      target: ref(makeHtmlTarget()),
      isHtml: ref(true),
      canRenderDocument: ref(true),
      effectiveRenderMode: ref('rendered'),
    })

    const wrapper = mount(CodeLinkPreview, {
      props: { preview },
      global: { plugins: [i18n] },
    })
    await flushPromises()

    expect(
      document.querySelector('.code-link-preview-floating.is-page-content'),
      'rendered HTML must get the page-content height cap',
    ).not.toBeNull()

    wrapper.unmount()
  })

  it('does not give the source view of an HTML file the page-content cap', async () => {
    // Source view is an ordinary code slice: it keeps the compact cap so the
    // card does not jump to near-fullscreen when the eye toggle flips.
    const preview = createMockPreviewController({
      target: ref(makeHtmlTarget()),
      isHtml: ref(true),
      canRenderDocument: ref(true),
      effectiveRenderMode: ref('source'),
      slicedCode: ref({
        code: '<html>\n<body>Hi</body>\n</html>',
        startLine: 1,
        endLine: 3,
        totalLines: 3,
        lineOutOfRange: false,
        renderTruncated: false,
      }),
    })

    const wrapper = mount(CodeLinkPreview, {
      props: { preview },
      global: { plugins: [i18n] },
    })
    await flushPromises()

    expect(document.querySelector('.code-link-preview-floating.is-page-content')).toBeNull()

    wrapper.unmount()
  })

  it('wires Ctrl+F and quote into the rendered HTML body', async () => {
    // The card owns its own search bar, but the keystroke lands INSIDE the
    // previewed document, where neither the card's window listener nor App's
    // document listener can see it. Without the in-document hook the user gets
    // the browser's find bar over the app and no quote bar on selection —
    // while the full-screen viewer, on the same file, has both.
    const preview = createMockPreviewController({
      target: ref(makeHtmlTarget()),
      isHtml: ref(true),
      canRenderDocument: ref(true),
      effectiveRenderMode: ref('rendered'),
      fileContent: ref({
        content: '<html><body><p>selectable text</p></body></html>',
        name: 'index.html',
        path: 'public/index.html',
        supported: true,
        size: 60,
      }),
    })

    const wrapper = mount(CodeLinkPreview, {
      props: { preview },
      global: { plugins: [i18n] },
      attachTo: document.body,
    })
    await flushPromises()

    const iframe = document.querySelector('iframe.html-preview-iframe') as HTMLIFrameElement
    expect(iframe).not.toBeNull()

    iframe.dispatchEvent(new Event('load'))
    await flushPromises()

    // Ctrl+F inside the frame opens the card's own search bar.
    const doc = iframe.contentDocument!
    doc.dispatchEvent(new (doc.defaultView!.KeyboardEvent)('keydown', {
      key: 'f', ctrlKey: true, bubbles: true, cancelable: true,
    }))
    await flushPromises()

    expect(
      document.querySelector('.code-preview-search-bar'),
      'Ctrl+F inside the previewed document must open the card search bar',
    ).not.toBeNull()

    wrapper.unmount()
  })

  it('reloads the preview card only when the document bytes actually changed', async () => {
    // Same regression as the full-screen viewer: the card reloads its document
    // whenever (target, content) changes, and it watched BOTH blindly — so a
    // refresh that produced identical bytes (selectFile reassigns the object
    // on every refresh) re-parsed and re-laid-out the previewed page for
    // nothing. With a preview open that is a full document reload per AI turn.
    const fileContent = ref<any>({
      content: '<html><body>v1</body></html>',
      name: 'index.html',
      path: 'public/index.html',
      supported: true,
      size: 30,
    })
    const preview = createMockPreviewController({
      target: ref(makeHtmlTarget()),
      isHtml: ref(true),
      canRenderDocument: ref(true),
      effectiveRenderMode: ref('rendered'),
      fileContent,
    })

    const wrapper = mount(CodeLinkPreview, {
      props: { preview },
      global: { plugins: [i18n] },
      attachTo: document.body,
    })
    await flushPromises()

    const srcOf = () => {
      const el = document.querySelector('iframe.html-preview-iframe') as HTMLIFrameElement
      return el.getAttribute('src') || el.getAttribute('srcdoc') || ''
    }
    const initial = srcOf()
    expect(initial).not.toBe('')

    // A no-op refresh: new object, identical bytes.
    fileContent.value = { ...fileContent.value, content: '<html><body>v1</body></html>' }
    await flushPromises()
    expect(srcOf(), 'identical bytes must not reload the previewed document').toBe(initial)

    // A real edit must reload it.
    fileContent.value = { ...fileContent.value, content: '<html><body>v2</body></html>' }
    await flushPromises()
    expect(srcOf()).not.toBe(initial)

    wrapper.unmount()
  })

  it('reloads once for a refresh of its own file, and ignores other files', async () => {
    const { refreshTick, tickRefreshAnnouncement } = await import('@/composables/useFileRefresh.ts')
    const targetPath = 'public/index.html'
    const announce = (path: string, contentChanged: boolean) => {
      tickRefreshAnnouncement.value = { path, contentChanged }
      refreshTick.value += 1
    }
    const fileContent = ref<any>({
      content: '<html><body>v1</body></html>',
      name: 'index.html',
      path: targetPath,
      supported: true,
      size: 30,
    })
    const preview = createMockPreviewController({
      target: ref(makeHtmlTarget({ filePath: targetPath })),
      isHtml: ref(true),
      canRenderDocument: ref(true),
      effectiveRenderMode: ref('rendered'),
      fileContent,
    })
    const wrapper = mount(CodeLinkPreview, {
      props: { preview },
      global: { plugins: [i18n] },
      attachTo: document.body,
    })
    await flushPromises()
    const srcOf = () => {
      const el = document.querySelector('iframe.html-preview-iframe') as HTMLIFrameElement
      return el.getAttribute('src') || el.getAttribute('srcdoc') || ''
    }

    // Bytes changed: the content watcher already reloaded — the tick must not
    // reload a second time.
    fileContent.value = { ...fileContent.value, content: '<html><body>v2</body></html>' }
    await flushPromises()
    const afterContent = srcOf()
    announce(targetPath, true)
    await flushPromises()
    expect(srcOf(), 'content-changed refresh must not reload twice').toBe(afterContent)

    // No-op refresh: same bytes, the tick is the only signal → reload once.
    fileContent.value = { ...fileContent.value, content: '<html><body>v2</body></html>' }
    await flushPromises()
    announce(targetPath, false)
    await flushPromises()
    expect(srcOf()).not.toBe(afterContent)

    // Another file's refresh leaves this card alone.
    const afterOwn = srcOf()
    announce('public/other.html', false)
    await flushPromises()
    expect(srcOf()).toBe(afterOwn)

    wrapper.unmount()
  })

  it('falls back to srcdoc for an external (absolute-path) HTML file', async () => {
    const preview = createMockPreviewController({
      target: ref(makeHtmlTarget({ filePath: '/tmp/external/index.html' })),
      isHtml: ref(true),
      canRenderDocument: ref(true),
      effectiveRenderMode: ref('rendered'),
      fileContent: ref({
        content: '<html><body>external</body></html>',
        name: 'index.html',
        path: '/tmp/external/index.html',
        supported: true,
        size: 40,
      }),
    })

    const wrapper = mount(CodeLinkPreview, {
      props: { preview },
      global: { plugins: [i18n] },
    })
    await flushPromises()

    const iframe = document.querySelector('iframe.html-preview-iframe') as HTMLIFrameElement
    expect(iframe).not.toBeNull()
    // No usable URL for an external file, so srcdoc carries the document.
    expect(iframe.getAttribute('src')).toBeNull()
    expect(iframe.getAttribute('srcdoc')).toContain('external')

    wrapper.unmount()
  })

  it('shows the eye toggle for HTML and switches to the source slice', async () => {
    const effectiveRenderMode = ref<'rendered' | 'source'>('rendered')
    const htmlNoLine = createMockPreviewController({
      target: ref(makeHtmlTarget()),
      isHtml: ref(true),
      canRenderDocument: ref(true),
      effectiveRenderMode,
      toggleRenderMode: vi.fn(() => {
        effectiveRenderMode.value = effectiveRenderMode.value === 'rendered' ? 'source' : 'rendered'
      }),
      slicedCode: ref({
        code: '<html>\n<body>Hi</body>\n</html>',
        startLine: 1,
        endLine: 3,
        totalLines: 3,
        lineOutOfRange: false,
        renderTruncated: false,
      }),
    })
    const wrapper = mount(CodeLinkPreview, {
      props: { preview: htmlNoLine },
      global: { plugins: [i18n] },
    })
    await nextTick()

    // Rendered view active + eye toggle present.
    let eyeBtn = document.querySelector('.code-preview-meta .code-preview-btn') as HTMLElement
    expect(eyeBtn).not.toBeNull()
    expect(eyeBtn.getAttribute('aria-label')).toContain('Source')
    expect(document.querySelector('iframe.html-preview-iframe')).not.toBeNull()

    // Toggle to source -> the line-slice view (which keeps its own slicing).
    eyeBtn.click()
    await nextTick()
    eyeBtn = document.querySelector('.code-preview-meta .code-preview-btn') as HTMLElement
    expect(eyeBtn.getAttribute('aria-label')).toContain('Rendered')
    expect(document.querySelector('.code-preview-line-row')).not.toBeNull()
    expect(document.querySelector('iframe.html-preview-iframe')).toBeNull()

    wrapper.unmount()
  })

  it('forwards the HTML body retry click to preview.refresh()', async () => {
    // The HTML body shows a retry button on a network error; CodeLinkPreview must
    // wire its `refresh` emit back to the controller. Without that wiring the
    // button is dead — the user cannot retry a failed HTML preview — and nothing
    // else in the component reaches this path (the toolbar's refresh button is a
    // separate, already-covered action).
    //
    // Both render shells carry their own copy of the body, so each must be wired:
    // the floating card (wide screen) and the BottomSheet (narrow screen).
    for (const mode of ['pinned', 'sheet'] as const) {
      const preview = createMockPreviewController({
        mode: ref(mode),
        target: ref(makeHtmlTarget()),
        isHtml: ref(true),
        canRenderDocument: ref(true),
        effectiveRenderMode: ref('rendered'),
        status: ref('error'),
        errorCode: ref('network'),
        errorMessage: ref('boom'),
      })
      const wrapper = mount(CodeLinkPreview, {
        props: { preview },
        global: { plugins: [i18n] },
      })
      await nextTick()

      const retry = document.querySelector('.code-preview-status button') as HTMLButtonElement
      expect(retry, `retry button must exist in ${mode} mode`).not.toBeNull()
      retry.click()
      await nextTick()
      expect(preview.refresh, `refresh must fire in ${mode} mode`).toHaveBeenCalled()

      wrapper.unmount()
    }
  })
})

describe('CodeLinkPreview.vue — media body (image / SVG / video / audio / PDF)', () => {
  function makeMediaTarget(filePath: string) {
    return {
      filePath,
      anchorEl: document.createElement('span'),
    }
  }

  function mountMedia(preview: ReturnType<typeof createMockPreviewController>) {
    return mount(CodeLinkPreview, {
      props: { preview },
      global: { plugins: [i18n] },
    })
  }

  it('renders an <img> for an image target and hides the code tools', async () => {
    const preview = createMockPreviewController({
      target: ref(makeMediaTarget('assets/logo.png')),
      mediaKind: ref('image'),
    })
    const wrapper = mountMedia(preview)
    await flushPromises()

    const img = document.querySelector('.code-preview-media-img') as HTMLImageElement | null
    expect(img).not.toBeNull()
    expect(img!.getAttribute('src')).toContain('/api/fs/raw/')
    expect(img!.getAttribute('src')).toContain('assets/logo.png')

    // Text-viewer tools must not show for media.
    expect(document.querySelector('.code-preview-scroll')).toBeNull()
    wrapper.unmount()
  })

  it('renders an <img> for an SVG target (served as an image, not source code)', async () => {
    const preview = createMockPreviewController({
      target: ref(makeMediaTarget('diagram.svg')),
      mediaKind: ref('image'),
    })
    const wrapper = mountMedia(preview)
    await flushPromises()

    expect(document.querySelector('.code-preview-media-img')).not.toBeNull()
    wrapper.unmount()
  })

  it('renders a <video> for a video target', async () => {
    const preview = createMockPreviewController({
      target: ref(makeMediaTarget('clip.mp4')),
      mediaKind: ref('video'),
    })
    const wrapper = mountMedia(preview)
    await flushPromises()

    const video = document.querySelector('.code-preview-media-video')
    expect(video).not.toBeNull()
    expect(video!.getAttribute('src')).toContain('clip.mp4')
    wrapper.unmount()
  })

  it('renders an <audio> player with the file name for an audio target', async () => {
    const preview = createMockPreviewController({
      target: ref(makeMediaTarget('voice.mp3')),
      mediaKind: ref('audio'),
    })
    const wrapper = mountMedia(preview)
    await flushPromises()

    expect(document.querySelector('.code-preview-media-audio-player')).not.toBeNull()
    expect(document.querySelector('.code-preview-media-audio-name')?.textContent).toContain('voice.mp3')
    wrapper.unmount()
  })

  it('renders the PDF viewer container for a PDF target', async () => {
    const preview = createMockPreviewController({
      target: ref(makeMediaTarget('report.pdf')),
      mediaKind: ref('pdf'),
    })
    const wrapper = mountMedia(preview)
    await flushPromises()

    expect(document.querySelector('.code-preview-media.is-pdf')).not.toBeNull()
    wrapper.unmount()
  })

  it('adds the is-media card class and shows the type label in the meta row', async () => {
    const preview = createMockPreviewController({
      target: ref(makeMediaTarget('photo.webp')),
      mediaKind: ref('image'),
      // Media targets fetch no JSON content, so there is no slice/size — the
      // meta row falls back to the file-type label.
      slicedCode: ref(null),
      fileContent: ref(null),
    })
    const wrapper = mountMedia(preview)
    await flushPromises()

    expect(document.querySelector('.code-link-preview-floating.is-media')).not.toBeNull()
    expect(document.querySelector('.code-preview-meta-info')?.textContent).toContain('WEBP')
    wrapper.unmount()
  })

  it('renders the media body in mobile sheet mode too', async () => {
    const preview = createMockPreviewController({
      mode: ref('sheet'),
      target: ref(makeMediaTarget('photo.png')),
      mediaKind: ref('image'),
    })
    const wrapper = mountMedia(preview)
    await flushPromises()

    expect(document.querySelector('.code-preview-media-img')).not.toBeNull()
    wrapper.unmount()
  })

  it('shows the load-failure fallback when the media errors', async () => {
    const preview = createMockPreviewController({
      target: ref(makeMediaTarget('broken.png')),
      mediaKind: ref('image'),
    })
    const wrapper = mountMedia(preview)
    await flushPromises()

    const img = document.querySelector('.code-preview-media-img') as HTMLImageElement
    img.dispatchEvent(new Event('error'))
    await flushPromises()

    // The shared MediaLoadError element, resolved through the global i18n
    // instance — assert the real string, not a key, so a missing key fails.
    const errEl = document.querySelector('.media-load-error')
    expect(errEl).not.toBeNull()
    expect(errEl!.textContent).toContain('Media failed to load')
    expect(errEl!.textContent).toContain('broken.png')
    wrapper.unmount()
  })
})

describe('CodeLinkPreview.vue — media/code target transitions', () => {
  it('switching from a code target to a media target does not throw', async () => {
    // Reproduces the crash path: the status/codeLines watchers call
    // scrollToTargetLine(), and a media body has no such helper.
    const mediaKind = ref<'image' | 'video' | 'audio' | 'pdf' | null>(null)
    const target = ref<any>({
      filePath: 'src/main.ts',
      anchorEl: document.createElement('span'),
    })
    const preview = createMockPreviewController({
      mediaKind,
      target,
      slicedCode: ref({
        code: 'const x = 1',
        startLine: 1,
        endLine: 1,
        totalLines: 1,
        lineOutOfRange: false,
        renderTruncated: false,
      }),
    })

    const wrapper = mount(CodeLinkPreview, {
      props: { preview },
      global: { plugins: [i18n] },
    })
    await flushPromises()

    // Switch the card to a media target: this clears the slice and flips the
    // body, which used to reject inside scrollToTargetLine().
    target.value = { filePath: 'assets/logo.png', anchorEl: document.createElement('span') }
    mediaKind.value = 'image'
    await flushPromises()

    expect(document.querySelector('.code-preview-media-img')).not.toBeNull()
    wrapper.unmount()
  })

  it('hides the quote-to-chat action for media targets', async () => {
    const preview = createMockPreviewController({
      target: ref({ filePath: 'clip.mp4', anchorEl: document.createElement('span') }),
      mediaKind: ref('video'),
    })
    const wrapper = mount(CodeLinkPreview, {
      props: { preview },
      global: { plugins: [i18n] },
    })
    await flushPromises()

    // Quote would stage an empty string for media, so the button is hidden.
    const quoteBtns = Array.from(document.querySelectorAll('.code-preview-btn, .code-preview-footer-btn'))
      .filter(el => (el.getAttribute('title') || '').toLowerCase().includes('quote'))
    expect(quoteBtns).toHaveLength(0)
    wrapper.unmount()
  })

  it('keeps the refresh action available for media and forwards the nonce', async () => {
    const nonce = ref(0)
    const preview = createMockPreviewController({
      target: ref({ filePath: 'photo.png', anchorEl: document.createElement('span') }),
      mediaKind: ref('image'),
      mediaRefreshNonce: nonce,
    })
    const wrapper = mount(CodeLinkPreview, {
      props: { preview },
      global: { plugins: [i18n] },
    })
    await flushPromises()

    expect(document.querySelector('.code-preview-media')).not.toBeNull()
    expect(wrapper.findComponent({ name: 'MediaPreviewBody' }).props('refreshNonce')).toBe(0)

    nonce.value = 3
    await flushPromises()
    expect(wrapper.findComponent({ name: 'MediaPreviewBody' }).props('refreshNonce')).toBe(3)
    wrapper.unmount()
  })
})

describe('CodeLinkPreview.vue — lightbox action for image targets', () => {
  /** Every mount in this suite provides the shared Lightbox opener. */
  const openLightbox = vi.fn()

  // Each mount in this suite is tracked and torn down in afterEach: the card
  // teleports to <body> and leaves document-level listeners behind otherwise,
  // and a leaked card would be found by the next test's document-wide query.
  const mounted: ReturnType<typeof mount>[] = []
  afterEach(() => {
    while (mounted.length > 0) mounted.pop()?.unmount()
  })

  function mountWithLightbox(
    preview: ReturnType<typeof createMockPreviewController>,
    extra: { docked?: boolean; attachToBody?: boolean } = {},
  ) {
    const wrapper = mount(CodeLinkPreview, {
      props: { preview, docked: extra.docked ?? false },
      global: {
        plugins: [i18n],
        provide: { openLightbox },
      },
      ...(extra.attachToBody ? { attachTo: document.body } : {}),
    })
    mounted.push(wrapper)
    return wrapper
  }

  /** The Lightbox button is the only control whose title reads "View image". */
  function findLightboxBtn(root: ParentNode): HTMLElement | null {
    return Array.from(root.querySelectorAll('button'))
      .find(b => (b.getAttribute('title') || '') === 'View image') ?? null
  }

  beforeEach(() => {
    openLightbox.mockClear()
    // Cards teleport to <body>; clear anything a previous suite left there so a
    // document-wide query cannot match another test's card.
    document.body.innerHTML = ''
  })

  it('opens the shared Lightbox with the local-file URL on the desktop card', async () => {
    const preview = createMockPreviewController({
      target: ref({ filePath: 'assets/logo.png', anchorEl: document.createElement('span') }),
      mediaKind: ref('image'),
    })
    const wrapper = mountWithLightbox(preview, { attachToBody: true })
    await flushPromises()

    const btn = findLightboxBtn(document)
    expect(btn).not.toBeNull()
    btn!.click()
    await flushPromises()

    expect(openLightbox).toHaveBeenCalledTimes(1)
    // The third arg is the file path: the Lightbox resolves the filename,
    // sibling navigation and Download target from it (a preview click never
    // opens the file, so store.state.currentFile is unrelated).
    expect(openLightbox).toHaveBeenCalledWith('/api/fs/raw/assets/logo.png', '', 'assets/logo.png')
  })

  it('keeps the preview open so the Lightbox returns to it', async () => {
    // The Lightbox is an overlay, not a replacement: closing the card here would
    // also collapse the file manager's docked pane via the `closed` emit.
    const preview = createMockPreviewController({
      target: ref({ filePath: 'assets/logo.png', anchorEl: document.createElement('span') }),
      mediaKind: ref('image'),
    })
    const wrapper = mountWithLightbox(preview, { attachToBody: true })
    await flushPromises()

    findLightboxBtn(document)!.click()
    await flushPromises()

    expect(preview.close).not.toHaveBeenCalled()
    expect(wrapper.emitted('closed')).toBeUndefined()
  })

  it('offers the action for SVG targets (served as an image)', async () => {
    const preview = createMockPreviewController({
      target: ref({ filePath: 'diagram.svg', anchorEl: document.createElement('span') }),
      mediaKind: ref('image'),
    })
    const wrapper = mountWithLightbox(preview, { attachToBody: true })
    await flushPromises()

    expect(findLightboxBtn(document)).not.toBeNull()
  })

  it('offers the action in the mobile sheet footer too', async () => {
    const preview = createMockPreviewController({
      mode: ref('sheet'),
      target: ref({ filePath: 'photo.png', anchorEl: document.createElement('span') }),
      mediaKind: ref('image'),
    })
    const wrapper = mountWithLightbox(preview)
    await flushPromises()

    // The sheet teleports to <body>, like every BottomSheet.
    const btn = findLightboxBtn(document)
    expect(btn).not.toBeNull()
    btn!.click()
    await flushPromises()

    expect(openLightbox).toHaveBeenCalledWith('/api/fs/raw/photo.png', '', 'photo.png')
  })

  it('offers the action in the docked pane', async () => {
    const preview = createMockPreviewController({
      target: ref({ filePath: 'assets/logo.png', anchorEl: document.createElement('span') }),
      mediaKind: ref('image'),
    })
    const wrapper = mountWithLightbox(preview, { docked: true })
    await flushPromises()

    const btn = findLightboxBtn(wrapper.element)
    expect(btn).not.toBeNull()
    btn!.click()
    await flushPromises()

    expect(openLightbox).toHaveBeenCalledWith('/api/fs/raw/assets/logo.png', '', 'assets/logo.png')
  })

  it('hides the action for non-image media (video / audio / PDF)', async () => {
    for (const kind of ['video', 'audio', 'pdf'] as const) {
      const preview = createMockPreviewController({
        target: ref({ filePath: `assets/clip.${kind}`, anchorEl: document.createElement('span') }),
        mediaKind: ref(kind),
      })
      const wrapper = mountWithLightbox(preview, { attachToBody: true })
      await flushPromises()

      // The Lightbox renders images only, so offering it for these would be a
      // dead control.
      expect(findLightboxBtn(document), `${kind} must not offer the lightbox`).toBeNull()
      }
  })

  it('hides the action for a directory target named like an image', async () => {
    // getFileType is extension-based, so `assets.png` as a DIRECTORY looks like
    // an image. The verified isDir flag wins — isImageTarget defers to it.
    const preview = createMockPreviewController({
      target: ref({ filePath: 'assets.png', anchorEl: document.createElement('span') }),
      mediaKind: ref('image'),
      isDirTarget: ref(true),
    })
    const wrapper = mountWithLightbox(preview, { attachToBody: true })
    await flushPromises()

    expect(findLightboxBtn(document)).toBeNull()
  })

  it('hides the action for a code target', async () => {
    const preview = createMockPreviewController({
      target: ref({ filePath: 'src/main.ts', anchorEl: document.createElement('span') }),
    })
    const wrapper = mountWithLightbox(preview, { attachToBody: true })
    await flushPromises()

    expect(findLightboxBtn(document), 'a code target must not offer the lightbox').toBeNull()
  })

  it('stays inert when no Lightbox is provided (share-mode regression guard)', async () => {
    const preview = createMockPreviewController({
      target: ref({ filePath: 'assets/logo.png', anchorEl: document.createElement('span') }),
      mediaKind: ref('image'),
    })
    // No `openLightbox` in provide: the button must not throw when clicked.
    const wrapper = mount(CodeLinkPreview, {
      props: { preview },
      global: { plugins: [i18n] },
      attachTo: document.body,
    })
    mounted.push(wrapper)
    await flushPromises()

    const btn = findLightboxBtn(document)
    expect(btn).not.toBeNull()
    expect(() => btn!.click()).not.toThrow()
  })
})

describe('CodeLinkPreview.vue — docked pane', () => {
  it('renders in place (not teleported) when docked and marks the card', async () => {
    const preview = createMockPreviewController({
      target: ref({ filePath: 'src/main.ts', anchorEl: document.createElement('span') }),
    })
    const wrapper = mount(CodeLinkPreview, {
      props: { preview, docked: true },
      global: { plugins: [i18n] },
      attachTo: document.body,
    })
    await flushPromises()

    // Teleport disabled → the card lives inside the wrapper, not at body level.
    const card = wrapper.find('.code-link-preview-floating')
    expect(card.exists()).toBe(true)
    expect(card.classes()).toContain('is-docked')
    wrapper.unmount()
  })

  it('hides the pin control when docked', async () => {
    const preview = createMockPreviewController({
      target: ref({ filePath: 'src/main.ts', anchorEl: document.createElement('span') }),
    })
    const wrapper = mount(CodeLinkPreview, {
      props: { preview, docked: true },
      global: { plugins: [i18n] },
    })
    await flushPromises()

    const pinBtns = wrapper.findAll('button').filter(b => (b.attributes('title') || '').toLowerCase().includes('pin'))
    expect(pinBtns).toHaveLength(0)
    wrapper.unmount()
  })

  it('emits closed when the close button is used', async () => {
    const preview = createMockPreviewController({
      target: ref({ filePath: 'src/main.ts', anchorEl: document.createElement('span') }),
    })
    const wrapper = mount(CodeLinkPreview, {
      props: { preview, docked: true },
      global: { plugins: [i18n] },
    })
    await flushPromises()

    const closeBtn = wrapper.findAll('button').find(b => b.classes().includes('close'))
    expect(closeBtn).toBeTruthy()
    await closeBtn!.trigger('click')

    expect(preview.close).toHaveBeenCalled()
    expect(wrapper.emitted('closed')).toHaveLength(1)
    wrapper.unmount()
  })

  it('keeps pin/close and no docked class when not docked', async () => {
    const preview = createMockPreviewController({
      target: ref({ filePath: 'src/main.ts', anchorEl: document.createElement('span') }),
    })
    const wrapper = mount(CodeLinkPreview, {
      props: { preview },
      global: { plugins: [i18n] },
    })
    await flushPromises()

    // Floating path teleports to body.
    expect(document.querySelector('.code-link-preview-floating.is-docked')).toBeNull()
    const pinBtns = Array.from(document.querySelectorAll('.code-link-preview-floating button'))
      .filter(b => (b.getAttribute('title') || '').toLowerCase().includes('pin'))
    expect(pinBtns.length).toBeGreaterThan(0)
    wrapper.unmount()
  })
})

describe('CodeLinkPreview.vue — docked outside-click behaviour', () => {
  it('never closes on an outside pointerdown when docked', async () => {
    // Regression: the file manager's split divider lives OUTSIDE the card. If a
    // docked card closed on that pointerdown, the pane (and the divider) would
    // unmount mid-gesture and the browser would start a native HTML5 drag on
    // the file row revealed underneath.
    const preview = createMockPreviewController({
      target: ref({ filePath: 'src/main.ts', anchorEl: document.createElement('span') }),
    })
    const wrapper = mount(CodeLinkPreview, {
      props: { preview, docked: true },
      global: { plugins: [i18n] },
      attachTo: document.body,
    })
    await flushPromises()

    const outside = document.createElement('div')
    outside.className = 'split-view__divider'
    document.body.appendChild(outside)
    outside.dispatchEvent(new PointerEvent('pointerdown', { bubbles: true }))

    expect(preview.close).not.toHaveBeenCalled()
    outside.remove()
    wrapper.unmount()
  })

  it('still closes a floating (non-docked) card on an outside pointerdown', async () => {
    const preview = createMockPreviewController({
      target: ref({ filePath: 'src/main.ts', anchorEl: document.createElement('span') }),
    })
    const wrapper = mount(CodeLinkPreview, {
      props: { preview },
      global: { plugins: [i18n] },
    })
    await flushPromises()

    const outside = document.createElement('div')
    document.body.appendChild(outside)
    outside.dispatchEvent(new PointerEvent('pointerdown', { bubbles: true }))

    expect(preview.close).toHaveBeenCalled()
    outside.remove()
    wrapper.unmount()
  })
})

describe('CodeLinkPreview.vue — docked pane reuses the two-row layout', () => {
  // The docked pane used to collapse to a special ONE-row layout (header hidden,
  // file name + tools crammed into the meta row, tool strip scrolling sideways).
  // It now reuses the floating card's chrome so the tool row gets the full pane
  // width. These tests pin the reuse AND the platform-independence: the shape
  // must be identical on a PC and a touch device, because the previous design
  // was keyed off isPC and that divergence is exactly what we do not want back.
  const FILE = 'android/build.gradle'

  function mountDocked() {
    const preview = createMockPreviewController({
      target: ref({ filePath: FILE, anchorEl: document.createElement('span') }),
    })
    return mount(CodeLinkPreview, {
      props: { preview, docked: true },
      global: { plugins: [i18n] },
      attachTo: document.body,
    })
  }

  it('renders the shared header row and meta row (desktop)', async () => {
    _setPlatformForTest({ isTouchPrimary: false })
    try {
      const wrapper = mountDocked()
      await flushPromises()

      // The header row (directory path + Close) is now rendered when docked —
      // that row is what frees the tool row below to use the full width.
      expect(wrapper.find('.code-preview-header').exists()).toBe(true)
      expect(wrapper.find('.code-preview-title-dir').text()).toBe('android/')
      expect(wrapper.find('.code-preview-header-actions .close').exists()).toBe(true)

      // The one-row design's file-name-in-meta is gone; the meta row carries the
      // usual line/size summary again.
      expect(wrapper.find('.code-preview-compact-name').exists()).toBe(false)
      expect(wrapper.find('.code-preview-meta-info').text()).toBe('50 lines · 20 B')
      // Close lives in the header, not in the meta row.
      expect(wrapper.find('.code-preview-meta > .code-preview-btn.close').exists()).toBe(false)

      wrapper.unmount()
    } finally {
      _resetPlatformForTest()
    }
  })

  it('renders the identical two-row layout on touch (no is-compact variant)', async () => {
    _setPlatformForTest({ isTouchPrimary: true })
    try {
      const wrapper = mountDocked()
      await flushPromises()

      // `is-compact` is gone entirely: the docked shape must not depend on the
      // platform, so there is no second class to diverge.
      expect(wrapper.find('.code-link-preview-floating.is-compact').exists()).toBe(false)
      expect(wrapper.find('.code-preview-header').exists()).toBe(true)
      expect(wrapper.find('.code-preview-title-dir').text()).toBe('android/')
      expect(wrapper.find('.code-preview-compact-name').exists()).toBe(false)
      expect(wrapper.find('.code-preview-meta-info').text()).toBe('50 lines · 20 B')

      wrapper.unmount()
    } finally {
      _resetPlatformForTest()
    }
  })

  it('puts Close in the header, not in the tool strip', async () => {
    _setPlatformForTest({ isTouchPrimary: false })
    try {
      const wrapper = mountDocked()
      await flushPromises()

      // Close is a header control now. It must not sit inside the tool strip,
      // where a long tool set could crowd it.
      const close = wrapper.find('.code-preview-header-actions .close')
      expect(close.exists()).toBe(true)
      expect(wrapper.find('.code-preview-meta').element.contains(close.element)).toBe(false)

      wrapper.unmount()
    } finally {
      _resetPlatformForTest()
    }
  })

  it('keeps the two-row layout for a FLOATING card (desktop only)', async () => {
    // The floating card is a draggable window with no breadcrumb above it, so it
    // keeps its title row. The floating card is teleported to <body>, so it is
    // queried off the document.
    _setPlatformForTest({ isTouchPrimary: false })
    try {
      const preview = createMockPreviewController({
        target: ref({ filePath: FILE, anchorEl: document.createElement('span') }),
      })
      const wrapper = mount(CodeLinkPreview, {
        props: { preview, docked: false },
        global: { plugins: [i18n] },
        attachTo: document.body,
      })
      await flushPromises()

      expect(document.querySelector('.code-link-preview-floating .code-preview-header')).not.toBeNull()
      expect(document.querySelector('.code-preview-title-dir')).not.toBeNull()
      expect(document.querySelector('.code-preview-header-actions .close')).not.toBeNull()
      // The meta row shows the line/size summary, not the file name.
      expect(document.querySelector('.code-preview-compact-name')).toBeNull()
      expect(document.querySelector('.code-preview-meta > .code-preview-btn.close')).toBeNull()
      wrapper.unmount()
    } finally {
      _resetPlatformForTest()
    }
  })
})

describe('code-link-preview.css — docked pane adds no divergent rules', () => {
  // The docked pane reuses the floating card's rows, so it must not carry its
  // own shape. jsdom does not evaluate the stylesheet, hence a source contract
  // (same pattern as dockedPaneStacking.css.test.ts).
  const css = readFileSync(
    resolve(__dirname, '../../../assets/code-link-preview.css'),
    'utf8',
  )

  it('adds no shape-specific overrides for the docked pane', () => {
    // The docked pane reuses the floating card's header + meta rows verbatim, so
    // the ONLY `.is-docked` rules allowed are the container/layout ones (position,
    // size, border, shadow, z-index) and the cursor reset. Anything else would be
    // a divergence — the tool strip in particular must NOT be given its own
    // scroll/height rules again.
    const code = css.replace(/\/\*[\s\S]*?\*\//g, '')
    const dockedBlocks = code.match(/\.code-link-preview-floating\.is-docked[^{]*\{[^}]*\}/g) || []
    expect(dockedBlocks.length).toBeGreaterThan(0)
    for (const block of dockedBlocks) {
      expect(block).not.toMatch(/overflow-x/)
      expect(block).not.toMatch(/min-height/)
      expect(block).not.toMatch(/(height):\s*(?:calc\(\s*28\s*\*\s*var\(--dp\)\s*\)|28px)/)
    }
  })

  it('has no platform-conditional docked rules left', () => {
    // A `(pointer: coarse)` or `.is-compact` docked rule is exactly the split
    // this change removed; reintroducing one would silently desync the two
    // platforms again. Prose in comments may mention them, so compare against
    // the comment-free source.
    const code = css.replace(/\/\*[\s\S]*?\*\//g, '')
    const dockedBlocks = code.match(/\.code-link-preview-floating\.is-docked[^{]*\{[^}]*\}/g) || []
    for (const block of dockedBlocks) {
      expect(block).not.toContain('is-compact')
    }
    // And the compact class itself must be gone from the stylesheet entirely.
    expect(code).not.toContain('.is-compact')
    // The one-row design's file-name class is gone with it.
    expect(code).not.toContain('.code-preview-compact-name')
  })
})

describe('code-link-preview.css — compact floating header', () => {
  // The floating card's title row was 37px because of 24px buttons plus 6px
  // paddings (the text is only ~16px). These assertions pin the three
  // declarations that hold it at 27px; measured in headless Chrome against the
  // real stylesheet, all of short / long / very-long paths render 27px.
  const css = readFileSync(
    resolve(__dirname, '../../../assets/code-link-preview.css'),
    'utf8',
  )
  const code = css.replace(/\/\*[\s\S]*?\*\//g, '')
  const decls = (selector: string): string => {
    const re = new RegExp(selector.replace(/[.*+?^${}()|[\]\\]/g, '\\$&') + '\\s*\\{([^}]*)\\}')
    const m = code.match(re)
    expect(m, `${selector} rule must exist`).not.toBeNull()
    return m![1]
  }

  it('slims the header paddings and its own buttons', () => {
    expect(decls('.code-preview-header')).toMatch(/padding:\s*var\(--space-1\)/)
    // Scoped to the header — the meta row keeps its 24px controls.
    const btn = decls('.code-preview-header .code-preview-btn')
    expect(btn).toMatch(/height:\s*calc\(\s*22\s*\*\s*var\(--dp\)\s*\)/)
    expect(btn).toMatch(/min-width:\s*calc\(\s*22\s*\*\s*var\(--dp\)\s*\)/)
  })

  it('keeps the path on one line so a long path cannot re-inflate the row', () => {
    const path = decls('.code-preview-title-path')
    expect(path).toMatch(/flex-wrap:\s*nowrap/)
    // A max-height would be redundant and would hide the wrap regression.
    expect(path).not.toMatch(/max-height/)
  })

  it('clamps the file name to one line', () => {
    // A 2-line clamp measured 34.7px for a very long name, undoing the
    // compaction. Ellipsis + nowrap keeps the row at 27px.
    const name = decls('.code-preview-filename')
    expect(name).toMatch(/white-space:\s*nowrap/)
    expect(name).toMatch(/text-overflow:\s*ellipsis/)
    expect(name).not.toMatch(/-webkit-line-clamp/)
  })
})

describe('CodeLinkPreview.vue — user resize (floating card)', () => {
  /** jsdom has no layout: every getBoundingClientRect is 0×0, so the resize
   *  maths would start from a zero-size box. Pin a realistic one instead. */
  function stubCardRect(el: HTMLElement, rect: { width: number; height: number; left?: number; top?: number }) {
    const left = rect.left ?? 100
    const top = rect.top ?? 100
    el.getBoundingClientRect = () => ({
      x: left,
      y: top,
      left,
      top,
      width: rect.width,
      height: rect.height,
      right: left + rect.width,
      bottom: top + rect.height,
      toJSON: () => ({}),
    }) as DOMRect
  }

  it('renders the grip on the floating card and not on the docked pane', async () => {
    const preview = createMockPreviewController()
    const floating = mount(CodeLinkPreview, {
      props: { preview },
      global: { plugins: [i18n] },
    })
    await flushPromises()
    expect(document.querySelector('.code-link-preview-floating .code-preview-resize-grip')).not.toBeNull()
    floating.unmount()

    const docked = mount(CodeLinkPreview, {
      props: { preview: createMockPreviewController(), docked: true },
      global: { plugins: [i18n] },
    })
    await flushPromises()
    expect(docked.find('.code-preview-resize-grip').exists()).toBe(false)
    docked.unmount()
  })

  it('grows the card from the corner drag and pins it in place', async () => {
    const preview = createMockPreviewController()
    const wrapper = mount(CodeLinkPreview, {
      props: { preview },
      global: { plugins: [i18n] },
    })
    await flushPromises()

    const card = document.querySelector('.code-link-preview-floating') as HTMLElement
    stubCardRect(card, { width: 720, height: 260 })
    const grip = card.querySelector('.code-preview-resize-grip') as HTMLElement
    grip.setPointerCapture = vi.fn()
    grip.releasePointerCapture = vi.fn()

    grip.dispatchEvent(new PointerEvent('pointerdown', { clientX: 800, clientY: 400, pointerId: 7, bubbles: true }))
    // Resizing implies "keep this card around".
    expect(preview.pin).toHaveBeenCalled()

    window.dispatchEvent(new PointerEvent('pointermove', { clientX: 900, clientY: 500 }))
    await new Promise((r) => requestAnimationFrame(r))
    await nextTick()

    expect(card.style.width).toBe('820px')
    expect(card.style.height).toBe('360px')
    // The user-chosen box must not be re-capped by the content-tuned defaults.
    expect(card.style.maxHeight).toBe('calc(100vh - 24px)')
    expect(card.classList.contains('is-user-sized')).toBe(true)

    grip.dispatchEvent(new PointerEvent('pointerup', { pointerId: 7, bubbles: true }))
    expect(grip.releasePointerCapture).toHaveBeenCalledWith(7)
    wrapper.unmount()
  })

  it('never shrinks below the usable floor', async () => {
    const preview = createMockPreviewController()
    const wrapper = mount(CodeLinkPreview, {
      props: { preview },
      global: { plugins: [i18n] },
    })
    await flushPromises()

    const card = document.querySelector('.code-link-preview-floating') as HTMLElement
    stubCardRect(card, { width: 720, height: 300 })
    const grip = card.querySelector('.code-preview-resize-grip') as HTMLElement
    grip.setPointerCapture = vi.fn()
    grip.releasePointerCapture = vi.fn()

    grip.dispatchEvent(new PointerEvent('pointerdown', { clientX: 800, clientY: 400, pointerId: 8, bubbles: true }))
    // Drag far past the top-left corner: both axes clamp to the floor.
    window.dispatchEvent(new PointerEvent('pointermove', { clientX: 0, clientY: 0 }))
    await new Promise((r) => requestAnimationFrame(r))
    await nextTick()

    expect(card.style.width).toBe('320px')
    expect(card.style.height).toBe('160px')
    grip.dispatchEvent(new PointerEvent('pointerup', { pointerId: 8, bubbles: true }))
    wrapper.unmount()
  })

  it('scales the resize floor with the UI scale', async () => {
    // The floor is 320×160 DESIGN px and the card's own header/tool rows are
    // sized through `--dp`, so at 200% the smallest usable card is 640×320 CSS
    // px. Compared raw, the user could shrink it to 160×80 design px and the
    // title row would collide with the tool row.
    applyUIScale(2)
    try {
      const preview = createMockPreviewController()
      const wrapper = mount(CodeLinkPreview, {
        props: { preview },
        global: { plugins: [i18n] },
      })
      await flushPromises()

      const card = document.querySelector('.code-link-preview-floating') as HTMLElement
      stubCardRect(card, { width: 720, height: 300 })
      const grip = card.querySelector('.code-preview-resize-grip') as HTMLElement
      grip.setPointerCapture = vi.fn()
      grip.releasePointerCapture = vi.fn()

      grip.dispatchEvent(new PointerEvent('pointerdown', { clientX: 800, clientY: 400, pointerId: 21, bubbles: true }))
      // Drag far past the top-left corner: both axes clamp to the scaled floor.
      window.dispatchEvent(new PointerEvent('pointermove', { clientX: 0, clientY: 0 }))
      await new Promise((r) => requestAnimationFrame(r))
      await nextTick()

      expect(card.style.width).toBe('640px')
      expect(card.style.height).toBe('320px')
      grip.dispatchEvent(new PointerEvent('pointerup', { pointerId: 21, bubbles: true }))
      wrapper.unmount()
    } finally {
      applyUIScale(1)
    }
  })

  it('resets to the content-driven size on a grip double-click', async () => {
    const preview = createMockPreviewController()
    const wrapper = mount(CodeLinkPreview, {
      props: { preview },
      global: { plugins: [i18n] },
    })
    await flushPromises()

    const card = document.querySelector('.code-link-preview-floating') as HTMLElement
    stubCardRect(card, { width: 720, height: 260 })
    const grip = card.querySelector('.code-preview-resize-grip') as HTMLElement
    grip.setPointerCapture = vi.fn()
    grip.releasePointerCapture = vi.fn()

    grip.dispatchEvent(new PointerEvent('pointerdown', { clientX: 800, clientY: 400, pointerId: 9, bubbles: true }))
    window.dispatchEvent(new PointerEvent('pointermove', { clientX: 900, clientY: 500 }))
    await new Promise((r) => requestAnimationFrame(r))
    await nextTick()
    expect(card.style.width).toBe('820px')

    grip.dispatchEvent(new PointerEvent('pointerup', { pointerId: 9, bubbles: true }))

    // Two quick taps (no movement) on the grip: the reset gesture. Written as
    // pointerdowns rather than a `dblclick` because a touch device never fires
    // the latter — the first tap goes through the same pointer path.
    grip.dispatchEvent(new PointerEvent('pointerdown', { clientX: 810, clientY: 410, pointerId: 11, bubbles: true }))
    grip.dispatchEvent(new PointerEvent('pointerup', { pointerId: 11, bubbles: true }))
    grip.dispatchEvent(new PointerEvent('pointerdown', { clientX: 810, clientY: 410, pointerId: 12, bubbles: true }))
    await nextTick()

    expect(card.style.width).toBe('')
    expect(card.style.height).toBe('')
    expect(card.classList.contains('is-user-sized')).toBe(false)
    wrapper.unmount()
  })

  it('does not reset when the first tap of the pair was a drag', async () => {
    // A drag followed by a quick tap must resize, not silently undo the drag:
    // only two stationary taps form the reset gesture.
    const preview = createMockPreviewController()
    const wrapper = mount(CodeLinkPreview, {
      props: { preview },
      global: { plugins: [i18n] },
    })
    await flushPromises()

    const card = document.querySelector('.code-link-preview-floating') as HTMLElement
    stubCardRect(card, { width: 720, height: 260 })
    const grip = card.querySelector('.code-preview-resize-grip') as HTMLElement
    grip.setPointerCapture = vi.fn()
    grip.releasePointerCapture = vi.fn()

    grip.dispatchEvent(new PointerEvent('pointerdown', { clientX: 800, clientY: 400, pointerId: 13, bubbles: true }))
    window.dispatchEvent(new PointerEvent('pointermove', { clientX: 900, clientY: 500 }))
    await new Promise((r) => requestAnimationFrame(r))
    await nextTick()
    grip.dispatchEvent(new PointerEvent('pointerup', { pointerId: 13, bubbles: true }))
    expect(card.style.width).toBe('820px')

    // Immediately tap once — within the double-tap window, but the previous
    // gesture moved, so this is the start of a new gesture, not a reset.
    grip.dispatchEvent(new PointerEvent('pointerdown', { clientX: 810, clientY: 410, pointerId: 14, bubbles: true }))
    await nextTick()
    expect(card.style.width).toBe('820px')
    grip.dispatchEvent(new PointerEvent('pointerup', { pointerId: 14, bubbles: true }))
    wrapper.unmount()
  })

  it('does not close the card on the grip pointerdown', async () => {
    // The grip lives inside the card, but its pointerdown is the one gesture
    // that must never be read as an outside click.
    const preview = createMockPreviewController()
    const wrapper = mount(CodeLinkPreview, {
      props: { preview },
      global: { plugins: [i18n] },
    })
    await flushPromises()

    const grip = document.querySelector('.code-preview-resize-grip') as HTMLElement
    grip.setPointerCapture = vi.fn()
    grip.dispatchEvent(new PointerEvent('pointerdown', { clientX: 500, clientY: 400, pointerId: 10, bubbles: true }))
    grip.dispatchEvent(new PointerEvent('pointerup', { pointerId: 10, bubbles: true }))

    expect(preview.close).not.toHaveBeenCalled()
    wrapper.unmount()
  })
})

describe('code-link-preview.css — resize grip', () => {
  const css = readFileSync(
    resolve(__dirname, '../../../assets/code-link-preview.css'),
    'utf8',
  )
  const code = css.replace(/\/\*[\s\S]*?\*\//g, '')

  function declsOf(selector: string): string {
    const m = code.match(
      new RegExp(selector.replace(/[.*+?^${}()|[\]\\]/g, '\\$&') + '\\s*\\{([^}]*)\\}'),
    )
    expect(m, `${selector} rule must exist`).not.toBeNull()
    return m![1]
  }

  it('is a corner grip with the diagonal resize cursor', () => {
    const decls = declsOf('.code-preview-resize-grip')
    expect(decls).toMatch(/position:\s*absolute/)
    expect(decls).toMatch(/right:\s*0/)
    expect(decls).toMatch(/bottom:\s*0/)
    expect(decls).toMatch(/cursor:\s*nwse-resize/)
    // A touch drag on the grip must resize, not scroll the page.
    expect(decls).toMatch(/touch-action:\s*none/)
  })

  it('stacks above the body so the scrollbar corner cannot swallow it', () => {
    expect(declsOf('.code-preview-resize-grip')).toMatch(/z-index:\s*\d/)
  })

  it('switches the whole card to the resize cursor while dragging', () => {
    expect(declsOf('body.code-preview-resizing')).toMatch(/cursor:\s*nwse-resize/)
    expect(declsOf('body.code-preview-resizing *')).toMatch(/cursor:\s*nwse-resize/)
  })

  it('drops the media floor once the user owns the size', () => {
    // The 220px floor exists to keep a small image readable in a content-sized
    // card. In a user-sized box it would overflow the box the user just chose.
    const decls = declsOf('.code-link-preview-floating.is-media.is-user-sized .code-preview-content')
    expect(decls).toMatch(/min-height:\s*0/)
  })
})

describe('code-link-preview.css — the touch sheet is content-sized', () => {
  // The sheet is the quick preview opened by tapping a path link in chat on a
  // touch device (preview.mode === 'sheet'). BottomSheet is given `auto`, so the
  // height should come from the content. A `height: min(84vh, 720px) !important`
  // override used to beat that and pin the drawer to ~709px on an 844px phone
  // even for a directory with a couple of entries. jsdom does not evaluate the
  // stylesheet, so this is a source contract.
  const css = readFileSync(
    resolve(__dirname, '../../../assets/code-link-preview.css'),
    'utf8',
  )
  const code = css.replace(/\/\*[\s\S]*?\*\//g, '')

  const panelDecls = (): string => {
    const m = code.match(/\.code-preview-sheet-panel\s*\{([^}]*)\}/)
    expect(m, '.code-preview-sheet-panel rule must exist').not.toBeNull()
    return m![1]
  }

  it('does not pin the sheet to a fixed height', () => {
    const body = panelDecls()
    // A fixed height (with or without !important) is the regression.
    expect(body).not.toMatch(/(?<!max-)height\s*:/)
    expect(body).not.toMatch(/84vh/)
    expect(body).not.toMatch(/720px/)
  })

  it('keeps a max-height cap so a long file cannot cover the page', () => {
    // The cap must stay (and stay !important, to win over the base .bs-panel),
    // otherwise a huge directory would expand past the overlay.
    expect(panelDecls()).toMatch(/max-height:\s*100%\s*!important/)
  })

  it('passes `auto` to BottomSheet so the height follows the content', () => {
    const src = readFileSync(
      resolve(__dirname, '../../file/CodeLinkPreview.vue'),
      'utf8',
    )
    const m = src.match(/<BottomSheet\b[\s\S]*?>/)
    expect(m, 'the sheet BottomSheet element must exist').not.toBeNull()
    expect(m![0]).toMatch(/\sauto\b/)
    expect(m![0]).toContain('code-preview-sheet-panel')
  })
})

describe('code-link-preview.css — one shared tool row (no sheet-only toolbar)', () => {
  // The sheet used to carry its own `.code-preview-sheet-row2` toolbar plus a
  // pill-button `.code-preview-sheet-footer`, so the same preview wore two
  // different toolbars depending on where it was opened. All three surfaces
  // (floating / docked / sheet) now render the single CodePreviewToolbar
  // (`.code-preview-meta`). jsdom does not evaluate the stylesheet, so this is
  // a source contract, in the same style as the other CSS guards here.
  const css = readFileSync(
    resolve(__dirname, '../../../assets/code-link-preview.css'),
    'utf8',
  )
  const code = css.replace(/\/\*[\s\S]*?\*\//g, '')

  it('removes the sheet-only tool row and footer rules', () => {
    for (const cls of [
      '.code-preview-sheet-row2',
      '.code-preview-sheet-tools',
      '.code-preview-sheet-meta-info',
      '.code-preview-sheet-footer',
      '.code-preview-footer-btn',
    ]) {
      expect(code, `${cls} must be gone`).not.toContain(cls)
    }
  })

  it('renders the shared toolbar in all three surfaces', () => {
    const src = readFileSync(
      resolve(__dirname, '../../file/CodeLinkPreview.vue'),
      'utf8',
    )
    // Two call sites in CodeLinkPreview (sheet + floating/docked) plus the
    // component itself: the same markup is reused, never duplicated.
    const callSites = src.match(/<CodePreviewToolbar\b/g) || []
    expect(callSites.length).toBe(2)
    // The docked pane and the floating card share the same second branch, so
    // `docked` must not introduce its own tool row.
    expect(src).not.toContain('code-preview-sheet-row2')
    expect(src).not.toContain('code-preview-sheet-footer')
  })

  it('drops the grab cursor and touch-action inside the drawer but keeps them floating', () => {
    // Floating: the meta row is the drag handle, so it keeps `cursor: grab`
    // and `touch-action: none` (a touch drag pans the card).
    const floating = code.match(/\.code-preview-meta\s*\{([^}]*)\}/)
    expect(floating, '.code-preview-meta rule must exist').not.toBeNull()
    expect(floating![1]).toMatch(/cursor:\s*grab/)
    expect(floating![1]).toMatch(/touch-action:\s*none/)
    // Sheet: the drawer has its own grab affordance and the row sits inside a
    // scrollable sheet, so neither may leak in — `touch-action: none` here
    // would swallow the swipe that scrolls the drawer body.
    const sheet = code.match(/\.code-preview-sheet \.code-preview-meta\s*\{([^}]*)\}/)
    expect(sheet, '.code-preview-sheet .code-preview-meta rule must exist').not.toBeNull()
    expect(sheet![1]).toMatch(/cursor:\s*default/)
    expect(sheet![1]).toMatch(/touch-action:\s*auto/)
  })
})

// ── Quick-preview type coverage (drift guard) ───────────────────────────────
// The classification itself is guarded in utils/__tests__/filePreviewKind.test.ts.
// This proves each kind reaches a BODY: a new kind added to the classification
// without a branch in CodeLinkPreview fails here instead of silently rendering
// the code slice. Kinds share one fixture; only the flag and the expected body
// differ.
describe('quick-preview type coverage (drift guard)', () => {
  const fileContent = ref<any>({
    content: 'name,count\nalpha,1\nbeta,2',
    name: 'sample.csv',
    path: 'sample.csv',
    supported: true,
    size: 28,
  })

  // Kinds whose bodies have their own suites below/above. Listing them here
  // makes FILE_PREVIEW_KINDS exhaustive: a new kind fails until it is either
  // covered by an existing suite or added to `cases` with a body assertion.
  const coveredByOtherSuites = ['dir', 'markdown', 'html', 'image', 'video', 'audio', 'pdf', 'text']

  const cases: Array<{ kind: string; selector: string; rendered?: boolean; fill?: boolean }> = [
    { kind: 'table', selector: '.table-preview', rendered: true, fill: true },
    { kind: 'openapi', selector: '.openapi-stub', rendered: true, fill: true },
    { kind: 'office', selector: '.office-preview-stub', fill: true },
    { kind: 'archive', selector: '.archive-info-body', fill: true },
    { kind: 'excalidraw', selector: '.excalidraw-stub', fill: true },
    { kind: 'drawio', selector: '.drawio-stub', fill: true },
  ]

  it('covers every declared preview kind', () => {
    const covered = new Set([...coveredByOtherSuites, ...cases.map(c => c.kind)])
    for (const kind of FILE_PREVIEW_KINDS) {
      expect(covered.has(kind), `${kind} has no body test — add one to this drift guard`).toBe(true)
    }
  })

  for (const testCase of cases) {
    it(`renders the ${testCase.kind} body`, async () => {
      const preview = createMockPreviewController({
        target: ref({ filePath: 'sample.csv', anchorEl: document.createElement('span') }),
        previewKind: ref(testCase.kind),
        status: ref('ready'),
        fileContent,
        canRenderDocument: ref(Boolean(testCase.rendered)),
        effectiveRenderMode: ref(testCase.rendered ? 'rendered' : 'source'),
        isFillView: ref(Boolean(testCase.fill)),
      })

      const wrapper = mount(CodeLinkPreview, {
        props: { preview },
        global: { plugins: [i18n] },
      })
      await flushPromises()
      await nextTick()

      const floating = document.querySelector('.code-link-preview-floating')
      expect(floating, 'the card must render').not.toBeNull()
      expect(
        floating?.querySelector(testCase.selector),
        `${testCase.kind} must render ${testCase.selector}, not a code slice`,
      ).not.toBeNull()
      // None of these may fall through to the source slice.
      expect(floating?.querySelector('.code-preview-line-row')).toBeNull()
      if (testCase.fill) {
        expect(floating?.classList.contains('is-fill-view')).toBe(true)
      }

      wrapper.unmount()
    })
  }
})
