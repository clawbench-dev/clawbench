import { describe, expect, it, vi, beforeEach, afterEach } from 'vitest'
import { mount, flushPromises } from '@vue/test-utils'
import { nextTick, computed, ref } from 'vue'
import { createI18n } from 'vue-i18n'
import { readFileSync } from 'node:fs'
import { resolve } from 'node:path'
import FileHeader from '../FileHeader.vue'
import { useFileShare } from '@/composables/useFileShare'
import { syncFeatureConfig, syncServerFeatures } from '@/composables/useFeatureFlags'
import { applyDockPreset } from '@/composables/useDockPlugins'

// useFileShare is a module-level singleton; isolate it per test.
const { markShared, markUnshared, resetFileShareState } = useFileShare()

beforeEach(() => {
  resetFileShareState()
  // The share-highlight watcher fires a server query on mount; keep it inert.
  vi.stubGlobal('fetch', vi.fn().mockResolvedValue({ ok: true, json: () => Promise.resolve({}) }))
})

afterEach(() => {
  resetFileShareState()
  vi.unstubAllGlobals()
})

// Minimal i18n instance for tests
const i18n = createI18n({
  legacy: false,
  locale: 'en',
  messages: {
    en: {
      nav: {
        refresh: 'Refresh',
        hideChat: 'Hide chat area',
        showChat: 'Show chat area',
        more: 'More',
      },
      common: { download: 'Download', delete: 'Delete', close: 'Close' },
      chat: {
        actions: { attachToChat: 'Attach' },
        attach: { removeFromChat: 'Remove', addedToChat: 'Added', removedFromChat: 'Removed' },
      },
      file: {
        header: {
          toc: 'TOC',
          search: 'Search',
          more: 'More',
          openAsText: 'Open as text',
          sourceView: 'Source',
          renderedView: 'Rendered',
          wordWrap: 'Word Wrap',
          lineNumbers: 'Line Numbers',
          stickyScroll: 'Sticky Scroll',
          fileHistory: 'File history',
          shareExternal: 'Share',
          shareLink: 'Share link',
          sendByMail: 'Send by email',
          exportHtml: 'Export HTML',
          edit: 'Edit',
          finishEditing: 'Finish editing',
          details: 'Details',
          setAsBackground: 'Set as theme background',
          openDirectory: 'Open directory',
        },
        overlay: { back: 'Back', forward: 'Forward' },
        toast: {
          mailNotConfigured: 'No mailbox configured',
          mailSendFailed: 'Could not prepare the mail attachment',
        },
      },
      imageBlock: { view: 'View image' },
    },
  },
})

// Mock ResizeObserver (not available in jsdom)
vi.stubGlobal('ResizeObserver', class {
  observe() {}
  unobserve() {}
  disconnect() {}
})

// Mock useFileRefresh: refresh-button spin driven by shared isRefreshing ref.
// Tests set .value before mounting and re-mount to flip the state.
const { mockIsRefreshing } = vi.hoisted(() => ({ mockIsRefreshing: { value: false } }))
vi.mock('@/composables/useFileRefresh', () => ({
  isRefreshing: mockIsRefreshing,
}))

// Mock useAppMode
vi.mock('@/composables/useAppMode.ts', () => ({
  useAppMode: () => ({ isAppMode: { value: false }, isDesktopApp: { value: false } }),
}))

// Mock wide-screen state — drag-to-chat (draggable file name) is gated on it
const mockIsWideScreen = ref(true)
const mockChatCollapsed = ref(false)
vi.mock('@/composables/useWideScreenLayout', () => ({
  getWideScreenState: () => ({ isWideScreen: mockIsWideScreen, chatCollapsed: mockChatCollapsed }),
}))

// Keep the real setAttachDragData (verifies the drag payload) but stub the
// ghost element builder/cleanup so tests don't touch the real DOM + timers.
vi.mock('@/utils/attachDrag', async (importOriginal) => {
  const actual = await importOriginal<typeof import('@/utils/attachDrag')>()
  return {
    ...actual,
    buildAttachDragImage: vi.fn(() => document.createElement('div')),
    cleanupDragGhost: vi.fn(),
  }
})

// Mock useChatContext
const mockAddAttachedFile = vi.fn()
const mockHasAttachedFile = vi.fn(() => false)
const mockRemoveAttachedFileByPath = vi.fn()
vi.mock('@/composables/useChatContext.ts', () => ({
  useChatContext: () => ({
    addAttachedFile: mockAddAttachedFile,
    hasAttachedFile: mockHasAttachedFile,
    toggleAttachedFile: vi.fn(),
    removeAttachedFileByPath: mockRemoveAttachedFileByPath,
  }),
}))

// Mock useToast. A hoisted spy (not an inline `vi.fn()`) so the "must not toast"
// assertion below can actually observe a call.
const mockToastShow = vi.hoisted(() => vi.fn())
vi.mock('@/composables/useToast.ts', () => ({
  useToast: () => ({ show: mockToastShow }),
}))

// The mail action stages the file and opens the mail panel's composer; both are
// other modules' jobs, so the header only has to call the shared helper.
const mockSendPathsByMail = vi.hoisted(() => vi.fn())
vi.mock('@/utils/mailAttach', () => ({
  sendPathsByMail: mockSendPathsByMail,
}))

// Mock getFileType
vi.mock('@/utils/fileType.ts', () => ({
  getFileType: (name: string) => {
    if (/\.(zip|rar|7z|tar|tgz|gz|bz2|xz)$/i.test(name)) return { isMarkdown: false, isHtml: false, isImage: false, isAudio: false, isVideo: false, isPdf: false, isArchive: true }
    if (name.endsWith('.md')) return { isMarkdown: true, isHtml: false, isImage: false, isAudio: false, isVideo: false, isPdf: false }
    if (name.endsWith('.html')) return { isMarkdown: false, isHtml: true, isImage: false, isAudio: false, isVideo: false, isPdf: false }
    if (name.endsWith('.png')) return { isMarkdown: false, isHtml: false, isImage: true, isAudio: false, isVideo: false, isPdf: false }
    if (name.endsWith('.pdf')) return { isMarkdown: false, isHtml: false, isImage: false, isAudio: false, isVideo: false, isPdf: true }
    if (name.endsWith('.mp3')) return { isMarkdown: false, isHtml: false, isImage: false, isAudio: true, isVideo: false, isPdf: false }
    if (name.endsWith('.mp4')) return { isMarkdown: false, isHtml: false, isImage: false, isAudio: false, isVideo: true, isPdf: false }
    return { isMarkdown: false, isHtml: false, isImage: false, isAudio: false, isVideo: false, isPdf: false }
  },
}))

describe('FileHeader', () => {
  const mockOpenLightbox = vi.fn()

  function mountHeader(props = {}) {
    return mount(FileHeader, {
      props: {
        file: { name: 'main.ts', path: '/tmp/main.ts', content: 'const x = 1' },
        viewMode: 'source',
        tocOpen: false,
        searchOpen: false,
        wordWrap: true,
        showLineNumbers: true,
        stickyScroll: true,
        overlayOpen: false,
        ...props,
      },
      global: {
        plugins: [i18n],
        // The More menu is Teleported to body; render it inline so the items are
        // reachable through the wrapper.
        stubs: { Teleport: { template: '<div><slot /></div>' } },
        provide: {
          openLightbox: mockOpenLightbox,
        },
      },
    })
  }

  /** The toolbar button ids actually rendered (content-appropriate set). */
  function renderedToolbarIds(wrapper: ReturnType<typeof mount>): string[] {
    return wrapper
      .findAll('.header-actions > [data-toolbar-id]')
      .map(b => b.attributes('data-toolbar-id') as string)
  }

  function getMenuOpen(wrapper: ReturnType<typeof mount>): boolean {
    // The popup is ActionBar's; ask it through the ref the header forwards to.
    const bar = wrapper.findComponent({ name: 'ActionBar' })
    return (bar.vm as any).menuOpen === true
  }

  /**
   * Open the More menu and return its items (permanent group first).
   *
   * The menu belongs to ActionBar: it renders the folded buttons plus the
   * header's own permanent entries (the `#menu-extra` slot).
   */
  async function openMenuItems(wrapper: ReturnType<typeof mount>) {
    ;(wrapper.vm as any).$.setupState.toggleMenu()
    await nextTick()
    // The popup is lazily loaded (it pulls the settings chain), so give the
    // dynamic import a tick to resolve before reading its items.
    await flushPromises()
    await nextTick()
    return wrapper.findAll('.ab-menu-item')
  }

  /** Open the More menu and find an item by its label text. */
  async function menuItemByText(wrapper: ReturnType<typeof mount>, text: string) {
    const items = await openMenuItems(wrapper)
    return items.find(b => b.text().includes(text))
  }

  beforeEach(() => {
    mockOpenLightbox.mockClear()
  })

  it('hides only what an archive entry cannot do, keeps the rest', async () => {
    const wrapper = mountHeader({
      file: { name: 'readme.md', path: 'bundle.zip/docs/readme.md', content: '# hi' },
      canTranslate: true,
    })
    const ids = renderedToolbarIds(wrapper)
    // Modifying is the one thing an archive entry cannot do.
    expect(ids).not.toContain('edit')
    expect(ids).not.toContain('wysiwygEdit')
    // Everything that acts on the entry's own bytes stays available.
    expect(ids).toContain('translate')
    expect(ids).toContain('download')
    expect(ids).toContain('attach')
    expect(ids).toContain('sendByMail')

    const vm = wrapper.vm as any
    expect(vm.$.setupState.permanentMenuIds).not.toContain('delete')
    for (const kept of ['details', 'openDirectory']) {
      expect(vm.$.setupState.permanentMenuIds).toContain(kept)
    }
    // 「以文本打开」只在二进制文件上出现，同样不能因为来自压缩包就消失。
    const binary = mountHeader({
      file: { name: 'data.bin', path: 'bundle.zip/data.bin', content: null, isBinary: true },
    })
    expect((binary.vm as any).$.setupState.permanentMenuIds).toContain('openAsText')
    // 这两条要一个真实磁盘路径（git 只认路径，公开分享会 stat 目标），
    // 包内文件给不出来，所以按「条件不允许」隐藏。
    expect(vm.$.setupState.permanentMenuIds).not.toContain('gitHistory')
    expect(vm.$.setupState.permanentMenuIds).not.toContain('shareLink')
    // 这两条只在对应文件类型下出现：同样要保留，不能因为来自压缩包就消失。
    const rendered = mountHeader({
      file: { name: 'readme.md', path: 'bundle.zip/docs/readme.md', content: '# hi' },
      viewMode: 'rendered',
    })
    expect((rendered.vm as any).$.setupState.permanentMenuIds).toContain('exportHtml')
    const image = mountHeader({
      file: { name: 'dot.png', path: 'bundle.zip/images/dot.png', content: '' },
    })
    expect((image.vm as any).$.setupState.permanentMenuIds).toContain('setAsBackground')
    const items = await openMenuItems(wrapper)
    const labels = items.map(i => i.text()).join('|')
    expect(labels).not.toContain('Delete')
    expect(labels).not.toContain('File history')
    expect(labels).not.toContain('Share link')
  })

  it('still offers edit for ordinary text files', () => {
    const wrapper = mountHeader({ file: { name: 'main.ts', path: '/tmp/main.ts', content: 'const x = 1' } })
    expect(renderedToolbarIds(wrapper)).toContain('edit')
  })

  it('toggles menu open on dropdown button click', async () => {
    const wrapper = mountHeader({ viewMode: 'source' })
    expect(getMenuOpen(wrapper)).toBe(false)
    ;(wrapper.vm as any).$.setupState.toggleMenu()
    await nextTick()
    expect(getMenuOpen(wrapper)).toBe(true)
  })

  it('closes menu on second dropdown button click', async () => {
    const wrapper = mountHeader({ viewMode: 'source' })
    ;(wrapper.vm as any).$.setupState.toggleMenu()
    await nextTick()
    expect(getMenuOpen(wrapper)).toBe(true)
    ;(wrapper.vm as any).$.setupState.toggleMenu()
    await nextTick()
    expect(getMenuOpen(wrapper)).toBe(false)
  })


  it('emits toggleWordWrap when handler is called', async () => {
    const wrapper = mountHeader({ viewMode: 'source' })
    const vm = wrapper.vm as any
    vm.$.setupState.handleToggleWordWrap()
    await nextTick()
    expect(wrapper.emitted('toggleWordWrap')).toBeTruthy()
    expect(getMenuOpen(wrapper)).toBe(false)
  })

  it('emits toggleLineNumbers when handler is called', async () => {
    const wrapper = mountHeader({ viewMode: 'source' })
    const vm = wrapper.vm as any
    vm.$.setupState.handleToggleLineNumbers()
    await nextTick()
    expect(wrapper.emitted('toggleLineNumbers')).toBeTruthy()
    expect(getMenuOpen(wrapper)).toBe(false)
  })

  it('emits toggleStickyScroll when handler is called', async () => {
    const wrapper = mountHeader({ viewMode: 'source' })
    const vm = wrapper.vm as any
    vm.$.setupState.handleToggleStickyScroll()
    await nextTick()
    expect(wrapper.emitted('toggleStickyScroll')).toBeTruthy()
    expect(getMenuOpen(wrapper)).toBe(false)
  })

  it('shows the encoding picker for text files and emits setEncoding', async () => {
    const wrapper = mountHeader({
      file: { name: 'main.ts', path: '/tmp/main.ts', content: 'code', encoding: 'GBK' },
      detectedEncoding: 'GBK',
    })
    const picker = wrapper.findComponent({ name: 'FileEncodingSelect' })
    expect(picker.exists()).toBe(true)
    expect(picker.props('detectedEncoding')).toBe('GBK')
    picker.vm.$emit('change', 'GB18030')
    await nextTick()
    expect(wrapper.emitted('setEncoding')?.[0]?.[0]).toBe('GB18030')
  })

  it('hides the encoding picker for media files', () => {
    const wrapper = mountHeader({ file: { name: 'photo.png', path: '/tmp/photo.png', content: null } })
    expect(wrapper.findComponent({ name: 'FileEncodingSelect' }).exists()).toBe(false)
  })

  it('renders header actions with file-header-btn class', () => {
    const wrapper = mountHeader()
    const btns = wrapper.findAll('.file-header-btn')
    expect(btns.length).toBeGreaterThan(0)
  })

  describe('refresh button placement', () => {
    it('is the first inline toolbar button', () => {
      const wrapper = mountHeader()
      const inline = wrapper.findAll('.header-actions > .file-header-btn')
      expect(inline[0].attributes('title')).toBe('Refresh')
    })

    it('is the first toolbar button, so it is the last to be folded away', () => {
      // ActionBar keeps a PREFIX inline and folds the tail, so position 0 in the
      // template = last to collapse. This guards the template order.
      const wrapper = mountHeader()
      const ids = wrapper.findAll('.header-actions > [data-toolbar-id]').map(b => b.attributes('data-toolbar-id'))
      expect(ids[0]).toBe('refresh')
    })

    it('precedes TOC and search for a markdown file', () => {
      const wrapper = mountHeader({ file: { name: 'readme.md', path: '/tmp/readme.md', content: '# hi' }, viewMode: 'rendered' })
      const inline = wrapper.findAll('.header-actions > .file-header-btn')
      const titles = inline.map(b => b.attributes('title') ?? '')
      expect(titles[0]).toBe('Refresh')
      expect(titles.indexOf('Refresh')).toBeLessThan(titles.indexOf('TOC'))
      expect(titles.indexOf('Refresh')).toBeLessThan(titles.indexOf('Search'))
    })

    it('is absent for media files, which have no text content to reload', () => {
      // Guards the counterpart: the reorder must not have made refresh
      // unconditional. An image has nothing to re-fetch into a text view.
      const wrapper = mountHeader({ file: { name: 'photo.png', path: '/tmp/photo.png', content: null } })
      const ids = wrapper.findAll('.header-actions > [data-toolbar-id]').map(b => b.attributes('data-toolbar-id'))
      expect(ids).not.toContain('refresh')
    })

    it('is offered for Office documents, which have no text content', () => {
      // docx/xlsx/pptx render from their raw URL, so `content` is null and the
      // hasTextContent gate used to hide the button entirely — leaving no way
      // to re-read a deck after it was rewritten on disk.
      for (const name of ['deck.pptx', 'report.docx', 'sheet.xlsx']) {
        const wrapper = mountHeader({ file: { name, path: `/tmp/${name}`, content: null, isOffice: true } })
        const ids = wrapper.findAll('.header-actions > [data-toolbar-id]').map(b => b.attributes('data-toolbar-id'))
        expect(ids).toContain('refresh')
        wrapper.unmount()
      }
    })

    it('emits refresh when clicked on an Office document', async () => {
      const wrapper = mountHeader({ file: { name: 'deck.pptx', path: '/tmp/deck.pptx', content: null, isOffice: true } })
      await wrapper.find('[data-toolbar-id="refresh"]').trigger('click')
      expect(wrapper.emitted('refresh')).toHaveLength(1)
    })
  })

  describe('permanent More-menu actions', () => {
    // The 11 low-frequency / destructive actions must never occupy toolbar
    // space, regardless of how wide the header is — the header no longer has an
    // overflow mechanism, so an inline button here would be a real regression
    // rather than an overflow artifact.
    // Each entry carries the file fixture that makes the action applicable, so
    // the assertion covers the real gating rather than a permissive fixture.
    const PERMANENT_CASES: Array<{ title: string; props?: Record<string, unknown> }> = [
      { title: 'Details' },
      { title: 'Open directory' },
      { title: 'File history' },
      { title: 'Share link' },
      { title: 'Word Wrap' },
      { title: 'Line Numbers' },
      { title: 'Sticky Scroll' },
      { title: 'Delete' },
      { title: 'Open as text', props: { file: { name: 'app.apk', path: '/tmp/app.apk', content: null, isBinary: true, size: 100 } } },
      { title: 'Export HTML', props: { file: { name: 'readme.md', path: '/tmp/readme.md', content: '# hi' }, viewMode: 'rendered' } },
      { title: 'Set as theme background', props: { file: { name: 'photo.png', path: '/tmp/photo.png', content: null, isImage: true } } },
    ]

    it('renders none of them inline, even when the toolbar has room', () => {
      const wrapper = mountHeader({
        file: { name: 'app.apk', path: '/tmp/app.apk', content: null, isBinary: true, size: 100 },
      })
      const inlineTitles = wrapper.findAll('.header-actions > .file-header-btn')
        .map(b => b.attributes('title') ?? '')
      for (const { title } of PERMANENT_CASES) {
        expect(inlineTitles, `"${title}" must not be an inline toolbar button`).not.toContain(title)
      }
    })

    it('exposes them as menu items instead', async () => {
      for (const { title, props } of PERMANENT_CASES) {
        const wrapper = mountHeader(props)
        const items = await openMenuItems(wrapper)
        const labels = items.map(i => i.text())
        expect(labels.some(l => l.includes(title)), `"${title}" must be in the More menu`).toBe(true)
        wrapper.unmount()
      }
    })

    it('renders the More button even when nothing overflows', () => {
      // The menu is the only entry point for these actions, so the button must
      // exist unconditionally — not only when something was folded away.
      const wrapper = mountHeader()
      const moreBtn = wrapper.find('[data-ab-more]')
      expect(moreBtn.exists()).toBe(true)
      expect(moreBtn.attributes('title')).toBe('More')
    })
  })

  it('emits toggleView when handleToggleView is called', async () => {
    const wrapper = mountHeader({ viewMode: 'source' })
    const vm = wrapper.vm as any
    vm.$.setupState.handleToggleView()
    await nextTick()
    expect(wrapper.emitted('toggleView')).toBeTruthy()
    expect(getMenuOpen(wrapper)).toBe(false)
  })

  describe('toggleView button', () => {
    it('renders an eye icon with the active class when the rendered preview is shown', () => {
      const wrapper = mountHeader({ file: { name: 'readme.md', path: '/tmp/readme.md', content: '# hi' }, viewMode: 'rendered', editing: false })
      const btn = wrapper.findAll('.header-actions .file-header-btn').find(b => b.attributes('title') === 'Source')
      expect(btn).toBeTruthy()
      expect(btn!.classes()).toContain('active')
    })

    it('renders an eye icon without the active class when the source view is shown', () => {
      const wrapper = mountHeader({ file: { name: 'readme.md', path: '/tmp/readme.md', content: '# hi' }, viewMode: 'source', editing: false })
      const btn = wrapper.findAll('.header-actions .file-header-btn').find(b => b.attributes('title') === 'Rendered')
      expect(btn).toBeTruthy()
      expect(btn!.classes()).not.toContain('active')
    })

    it('is disabled while editing', () => {
      const wrapper = mountHeader({ file: { name: 'readme.md', path: '/tmp/readme.md', content: '# hi' }, viewMode: 'source', editing: true })
      const btn = wrapper.findAll('.header-actions .file-header-btn').find(b => b.attributes('title') === 'Rendered')
      expect(btn).toBeTruthy()
      expect((btn!.element as HTMLButtonElement).disabled).toBe(true)
    })

    it('sits directly beside the edit button with no other buttons in between', () => {
      const wrapper = mountHeader({ file: { name: 'readme.md', path: '/tmp/readme.md', content: '# hi' }, viewMode: 'source', editing: false })
      const btns = wrapper.findAll('.header-actions .file-header-btn')
      const toggleIndex = btns.findIndex(b => b.attributes('title') === 'Rendered')
      const editIndex = btns.findIndex(b => b.attributes('title') === 'Edit')
      expect(toggleIndex).toBeGreaterThanOrEqual(0)
      expect(editIndex).toBe(toggleIndex + 1)
    })
  })

  describe('binary file openAsText button', () => {
    it('lives in the More menu with a real Code2 SVG icon', async () => {
      const wrapper = mountHeader({ file: { name: 'app.apk', path: '/tmp/app.apk', content: null, isBinary: true, size: 100 } })
      const btn = await menuItemByText(wrapper, 'Open as text')
      expect(btn).toBeTruthy()
      // Code2 must be imported: an unresolved <code2> custom element renders
      // with no SVG, leaving a visually empty menu row
      expect(btn!.find('svg').exists()).toBe(true)
      expect(btn!.find('code2').exists()).toBe(false)
    })

    it('is not rendered inline in the toolbar', () => {
      const wrapper = mountHeader({ file: { name: 'app.apk', path: '/tmp/app.apk', content: null, isBinary: true, size: 100 } })
      const inline = wrapper.findAll('.header-actions > .file-header-btn').find(b => b.attributes('title') === 'Open as text')
      expect(inline).toBeUndefined()
    })

    it('is hidden for non-binary files', async () => {
      const wrapper = mountHeader()
      const btn = await menuItemByText(wrapper, 'Open as text')
      expect(btn).toBeUndefined()
    })
  })

  it('emits openAsText when handleOpenAsText is called', async () => {
    const wrapper = mountHeader({ viewMode: 'source' })
    const vm = wrapper.vm as any
    vm.$.setupState.handleOpenAsText()
    await nextTick()
    expect(wrapper.emitted('openAsText')).toBeTruthy()
    expect(getMenuOpen(wrapper)).toBe(false)
  })

  it('emits exportHtml when handleExportHtml is called', async () => {
    const wrapper = mountHeader({ viewMode: 'source' })
    const vm = wrapper.vm as any
    vm.$.setupState.handleExportHtml()
    await nextTick()
    expect(wrapper.emitted('exportHtml')).toBeTruthy()
    expect(getMenuOpen(wrapper)).toBe(false)
  })

  it('emits delete with file path when handleDelete is called', async () => {
    const wrapper = mountHeader()
    const vm = wrapper.vm as any
    vm.$.setupState.handleDelete()
    await nextTick()
    expect(wrapper.emitted('delete')).toBeTruthy()
    expect(wrapper.emitted('delete')![0]).toEqual(['/tmp/main.ts'])
    expect(getMenuOpen(wrapper)).toBe(false)
  })

  it('emits openGitHistory when handleGitHistory is called', async () => {
    const wrapper = mountHeader()
    const vm = wrapper.vm as any
    vm.$.setupState.handleGitHistory()
    await nextTick()
    expect(wrapper.emitted('openGitHistory')).toBeTruthy()
    expect(getMenuOpen(wrapper)).toBe(false)
  })

  it('emits refresh when handleRefresh is called', async () => {
    const wrapper = mountHeader()
    const vm = wrapper.vm as any
    vm.$.setupState.handleRefresh()
    await nextTick()
    expect(wrapper.emitted('refresh')).toBeTruthy()
    expect(getMenuOpen(wrapper)).toBe(false)
  })

  it('shows the spinning feedback when the shared refresh state is active', async () => {
    mockIsRefreshing.value = false
    let wrapper = mountHeader()
    let refreshBtn = wrapper.findAll('.header-actions .file-header-btn').find(b => b.attributes('title') === 'Refresh')
    expect(refreshBtn).toBeTruthy()
    expect(refreshBtn!.classes()).not.toContain('refresh-spin--active')

    // Click emits refresh
    const vm = wrapper.vm as any
    vm.$.setupState.handleRefresh()
    await nextTick()
    expect(wrapper.emitted('refresh')).toHaveLength(1)

    // Shared isRefreshing true → spin visible
    mockIsRefreshing.value = true
    wrapper.unmount()
    wrapper = mountHeader()
    refreshBtn = wrapper.findAll('.header-actions .file-header-btn').find(b => b.attributes('title') === 'Refresh')
    expect(refreshBtn!.classes()).toContain('refresh-spin--active')

    // Shared isRefreshing false → spin ends
    mockIsRefreshing.value = false
    wrapper.unmount()
    wrapper = mountHeader()
    refreshBtn = wrapper.findAll('.header-actions .file-header-btn').find(b => b.attributes('title') === 'Refresh')
    expect(refreshBtn!.classes()).not.toContain('refresh-spin--active')
  })

  it('emits showDetails when file name is clicked', async () => {
    const wrapper = mountHeader()
    const nameEl = wrapper.find('.file-path-hint')
    await nameEl.trigger('click')
    expect(wrapper.emitted('showDetails')).toBeTruthy()
  })

  describe('file details button', () => {
    it('is the first item in the More menu, before delete', async () => {
      const wrapper = mountHeader()
      const items = await openMenuItems(wrapper)
      const detailsIdx = items.findIndex(b => b.text().includes('Details'))
      const deleteIdx = items.findIndex(b => b.text().includes('Delete'))
      expect(detailsIdx).toBe(0)
      expect(deleteIdx).toBeGreaterThan(detailsIdx)
    })

    it('is not rendered inline in the toolbar', () => {
      const wrapper = mountHeader()
      const inline = wrapper.findAll('.header-actions > .file-header-btn').find(b => b.attributes('title') === 'Details')
      expect(inline).toBeUndefined()
    })

    it('emits showDetails when the details menu item is clicked', async () => {
      const wrapper = mountHeader()
      const btn = await menuItemByText(wrapper, 'Details')
      expect(btn).toBeTruthy()
      await btn!.trigger('click')
      expect(wrapper.emitted('showDetails')).toBeTruthy()
    })
  })

  describe('file name drag-to-chat', () => {
    it('is draggable on wide screens', () => {
      mockIsWideScreen.value = true
      const wrapper = mountHeader()
      const nameEl = wrapper.find('.file-path-hint')
      expect(nameEl.attributes('draggable')).toBe('true')
      expect(nameEl.classes()).toContain('file-path-draggable')
    })

    it('is not draggable on narrow screens (drag-to-chat requires split view)', () => {
      mockIsWideScreen.value = false
      const wrapper = mountHeader()
      const nameEl = wrapper.find('.file-path-hint')
      expect(nameEl.attributes('draggable')).toBe('false')
      expect(nameEl.classes()).not.toContain('file-path-draggable')
    })

    it('writes the attach drag payload with the file path on dragstart', async () => {
      mockIsWideScreen.value = true
      const wrapper = mountHeader()
      const dt = { setData: vi.fn(), setDragImage: vi.fn(), effectAllowed: '' }
      const nameEl = wrapper.find('.file-path-hint')
      await nameEl.trigger('dragstart', { dataTransfer: dt })
      expect(dt.setData).toHaveBeenCalledWith(
        'application/x-clawbench-attach',
        JSON.stringify({ path: '/tmp/main.ts', isDir: false }),
      )
      expect(dt.setData).toHaveBeenCalledWith('text/plain', '/tmp/main.ts')
      expect(dt.setDragImage).toHaveBeenCalled()
    })

    it('does not write attach data when the file has no path', async () => {
      mockIsWideScreen.value = true
      const wrapper = mountHeader({ file: { name: 'no-path.ts', path: '', content: '' } })
      const dt = { setData: vi.fn(), setDragImage: vi.fn(), effectAllowed: '' }
      const nameEl = wrapper.find('.file-path-hint')
      await nameEl.trigger('dragstart', { dataTransfer: dt })
      expect(dt.setData).not.toHaveBeenCalled()
    })

    it('does not write attach data when the file has no name', async () => {
      mockIsWideScreen.value = true
      const wrapper = mountHeader({ file: { name: '', path: '/tmp/no-name.ts' } })
      const dt = { setData: vi.fn(), setDragImage: vi.fn(), effectAllowed: '' }
      const nameEl = wrapper.find('.file-path-hint')
      await nameEl.trigger('dragstart', { dataTransfer: dt })
      expect(dt.setData).not.toHaveBeenCalled()
    })
  })

  it('emits toggleToc when toc button is clicked', async () => {
    const wrapper = mountHeader({ file: { name: 'main.ts', path: '/tmp/main.ts', content: 'code' } })
    // Locate the TOC button by its title (the button order varies with the
    // inline/collapsed toolbar split). Code files with content always show TOC.
    const tocBtn = wrapper.findAll('.header-actions .file-header-btn').find(b => b.attributes('title') === 'TOC')
    expect(tocBtn).toBeTruthy()
    await tocBtn!.trigger('click')
    expect(wrapper.emitted('toggleToc')).toBeTruthy()
  })

  // The attach/detach toggle was replaced by the shared quote composer: the
  // header now only emits, and App.vue opens the composer with the file
  // attached. Detaching happens from the chip in the chat input.
  it('emits quoteInChat with the file path when the quote button is clicked', async () => {
    const wrapper = mountHeader()
    const vm = wrapper.vm as any
    vm.$.setupState.handleQuoteInChat()
    await nextTick()
    expect(wrapper.emitted('quoteInChat')).toEqual([['/tmp/main.ts']])
  })

  it('does not emit quoteInChat when the file has no path', async () => {
    const wrapper = mountHeader({ file: { name: 'test.ts', path: '', content: '' } })
    const vm = wrapper.vm as any
    vm.$.setupState.handleQuoteInChat()
    await nextTick()
    expect(wrapper.emitted('quoteInChat')).toBeFalsy()
  })

  it('no longer attaches to the chat context itself', async () => {
    // Regression: the header used to add/remove the file directly. That made the
    // button a toggle; the composer is now the single entry point.
    mockAddAttachedFile.mockReset()
    mockRemoveAttachedFileByPath.mockReset()
    // The toast spy is shared across this file; a previous test's calls would
    // otherwise be read as this one's.
    mockToastShow.mockClear()
    const wrapper = mountHeader()
    const vm = wrapper.vm as any
    vm.$.setupState.handleQuoteInChat()
    await nextTick()
    expect(mockAddAttachedFile).not.toHaveBeenCalled()
    expect(mockRemoveAttachedFileByPath).not.toHaveBeenCalled()
    // …and it must not toast either: that was the other half of the old toggle
    // (a "added/removed" confirmation the composer now owns).
    expect(mockToastShow).not.toHaveBeenCalled()
  })

  it('refreshes without touching the menu state', async () => {
    // The menu belongs to ActionBar now, so the header has no menu state to
    // close. What matters is that the action still reaches the parent.
    const wrapper = mountHeader({ viewMode: 'source' })
    const vm = wrapper.vm as any
    vm.$.setupState.handleRefresh()
    await nextTick()
    expect(wrapper.emitted('refresh')).toBeTruthy()
  })

  it('shows the message icon, not the old paperclip', () => {
    // lucide is not stubbed in this file, so identify the icon by its
    // `lucide-<name>` class rather than a data attribute.
    // MessageSquare is the shared "message" icon across every quote entry point.
    const wrapper = mountHeader()
    const btn = wrapper.find('[aria-label="file.header.quoteInChat"]')
    expect(btn.exists(), 'the header must expose the quote action').toBe(true)
    const svg = btn.find('svg')
    expect(svg.classes()).toContain('lucide-message-square')
    expect(svg.classes()).not.toContain('lucide-paperclip')
  })

  describe('media file filtering', () => {
    it('hides code-only toolbar items for image files', async () => {
      const wrapper = mountHeader({ file: { name: 'photo.png', path: '/tmp/photo.png', content: null } })
      const vm = wrapper.vm as any
      expect(vm.$.setupState.isMediaFile).toBe(true)
      // Only content-appropriate buttons are rendered; ActionBar folds what does
      // not fit. wordWrap / lineNumbers / stickyScroll live in the More menu.
      const ids = renderedToolbarIds(wrapper)
      expect(ids).not.toContain('toggleView')
      expect(ids).toContain('attach')
      expect(ids).not.toContain('refresh')
    })

    it('hides code-only toolbar items for audio files', async () => {
      const wrapper = mountHeader({ file: { name: 'song.mp3', path: '/tmp/song.mp3', content: null } })
      const vm = wrapper.vm as any
      expect(vm.$.setupState.isMediaFile).toBe(true)
      expect(renderedToolbarIds(wrapper)).not.toContain('toggleView')
    })

    it('hides code-only toolbar items for video files', async () => {
      const wrapper = mountHeader({ file: { name: 'clip.mp4', path: '/tmp/clip.mp4', content: null } })
      const vm = wrapper.vm as any
      expect(vm.$.setupState.isMediaFile).toBe(true)
      expect(renderedToolbarIds(wrapper)).not.toContain('toggleView')
    })

    it('hides code-only toolbar items for PDF files', async () => {
      const wrapper = mountHeader({ file: { name: 'doc.pdf', path: '/tmp/doc.pdf', content: null } })
      const vm = wrapper.vm as any
      expect(vm.$.setupState.isMediaFile).toBe(true)
      const ids = renderedToolbarIds(wrapper)
      expect(ids).not.toContain('toggleView')
      // PDF keeps TOC but has no search (no text content)
      expect(ids).toContain('toc')
      expect(ids).not.toContain('search')
    })

    it('shows code toolbar items for text files', async () => {
      const wrapper = mountHeader({ file: { name: 'main.ts', path: '/tmp/main.ts', content: 'code' } })
      const vm = wrapper.vm as any
      expect(vm.$.setupState.isMediaFile).toBe(false)
      // Editor preferences are never inline; they live in the More menu.
      expect(renderedToolbarIds(wrapper)).not.toContain('wordWrap')
      expect(renderedToolbarIds(wrapper)).not.toContain('lineNumbers')
      expect(vm.$.setupState.permanentMenuIds).toContain('wordWrap')
      expect(vm.$.setupState.permanentMenuIds).toContain('lineNumbers')
      expect(vm.$.setupState.permanentMenuIds).toContain('stickyScroll')
    })

    it('includes the lightbox view button for image files only', () => {
      const imgWrapper = mountHeader({ file: { name: 'photo.png', path: '/tmp/photo.png', content: null } })
      const imgVm = imgWrapper.vm as any
      expect(imgVm.$.setupState.isImageFile).toBe(true)
      expect(renderedToolbarIds(imgWrapper)).toContain('viewImage')
      expect(imgWrapper.find('.file-header-btn[title="View image"]').exists()).toBe(true)

      const tsWrapper = mountHeader()
      const tsVm = tsWrapper.vm as any
      expect(tsVm.$.setupState.isImageFile).toBe(false)
      expect(renderedToolbarIds(tsWrapper)).not.toContain('viewImage')
      expect(tsWrapper.find('.file-header-btn[title="View image"]').exists()).toBe(false)
    })

    it('opens the lightbox with the image URL on view click', async () => {
      const wrapper = mountHeader({ file: { name: 'photo.png', path: '/tmp/photo.png', content: null } })
      const vm = wrapper.vm as any
      vm.$.setupState.handleViewImage()
      await nextTick()
      expect(mockOpenLightbox).toHaveBeenCalledTimes(1)
      const url = mockOpenLightbox.mock.calls[0][0]
      // Absolute path → served via the ?target= query form. The param was
      // renamed from ?path= when the file-read endpoints moved to /api/fs/*
      // (see internal/handler/file_routes_rename_test.go, which pins that
      // ?path= must NOT come back); this assertion had not been updated.
      expect(url).toContain('target=%2Ftmp%2Fphoto.png')
    })

    it('does nothing on view click when the file has no path', async () => {
      const wrapper = mountHeader({ file: { name: 'photo.png', path: '', content: null } })
      const vm = wrapper.vm as any
      vm.$.setupState.handleViewImage()
      await nextTick()
      expect(mockOpenLightbox).not.toHaveBeenCalled()
    })
  })

  describe('edit button', () => {
    it('shows edit button for editable text file', () => {
      const wrapper = mountHeader()
      const vm = wrapper.vm as any
      expect(vm.$.setupState.isEditable).toBe(true)
      expect(renderedToolbarIds(wrapper)).toContain('edit')
    })

    it('shows edit button for markdown files', () => {
      const wrapper = mountHeader({ file: { name: 'readme.md', path: '/tmp/readme.md', content: '# hi' } })
      const vm = wrapper.vm as any
      expect(vm.$.setupState.isEditable).toBe(true)
      expect(renderedToolbarIds(wrapper)).toContain('edit')
    })

    // Rendered bodies (HTML preview, OpenAPI docs) are backed by the same
    // source editor, so the toggle must be reachable from the rendered view
    // too. It used to be offered only in source view — and there the editor
    // behind it was hard-wired read-only, so the button did nothing.
    it('shows edit button for an HTML file in the rendered view', () => {
      const wrapper = mountHeader({
        file: { name: 'index.html', path: '/tmp/index.html', content: '<h1>hi</h1>' },
        viewMode: 'rendered',
      })
      expect((wrapper.vm as any).$.setupState.isEditable).toBe(true)
      expect(renderedToolbarIds(wrapper)).toContain('edit')
    })

    it('shows edit button for an OpenAPI spec in the rendered view', () => {
      const wrapper = mountHeader({
        file: { name: 'api.yaml', path: '/tmp/api.yaml', content: 'openapi: 3.0.0', subtype: 'openapi' },
        viewMode: 'rendered',
      })
      expect((wrapper.vm as any).$.setupState.isEditable).toBe(true)
      expect(renderedToolbarIds(wrapper)).toContain('edit')
    })

    it('shows edit button and code features for a newly-created empty text file', () => {
      const wrapper = mountHeader({ file: { name: 'newfile.ts', path: '/tmp/newfile.ts', content: '' } })
      const vm = wrapper.vm as any
      expect(vm.$.setupState.hasTextContent).toBe(true)
      expect(vm.$.setupState.isEditable).toBe(true)
      const ids = renderedToolbarIds(wrapper)
      expect(ids).toContain('edit')
      expect(ids).toContain('refresh')
      // Code-display preferences are menu-only now.
      expect(ids).not.toContain('wordWrap')
      expect(vm.$.setupState.permanentMenuIds).toContain('wordWrap')
      expect(vm.$.setupState.permanentMenuIds).toContain('lineNumbers')
    })

    it('emits toggleEdit when edit button is clicked', async () => {
      const wrapper = mountHeader()
      const vm = wrapper.vm as any
      vm.$.setupState.handleToggleEdit()
      await nextTick()
      expect(wrapper.emitted('toggleEdit')).toBeTruthy()
    })

    it('applies active class on edit button when editing', async () => {
      const wrapper = mountHeader({ editing: true })
      const activeBtn = wrapper.findAll('.header-actions .file-header-btn').find(b => b.classes().includes('active'))
      expect(activeBtn).toBeTruthy()
    })
  })

  describe('visual edit button', () => {
    const markdownFile = { name: 'readme.md', path: '/tmp/readme.md', content: '# hi' }

    it('is offered for a markdown file outside edit mode', () => {
      const wrapper = mountHeader({ file: markdownFile })
      expect(renderedToolbarIds(wrapper)).toContain('wysiwygEdit')
    })

    it('is hidden while editing (the edit toggle owns the exit flow)', () => {
      const wrapper = mountHeader({ file: markdownFile, editing: true })
      expect(renderedToolbarIds(wrapper)).not.toContain('wysiwygEdit')
    })

    it('is not offered for non-markdown files', () => {
      const wrapper = mountHeader()
      expect(renderedToolbarIds(wrapper)).not.toContain('wysiwygEdit')
    })

    it('emits editWysiwyg when clicked', async () => {
      const wrapper = mountHeader({ file: markdownFile })
      ;(wrapper.vm as any).$.setupState.handleWysiwygEdit()
      await nextTick()
      expect(wrapper.emitted('editWysiwyg')).toBeTruthy()
    })

    it('hides the search button while visual editing (no in-editor find UI)', () => {
      const wrapper = mountHeader({ file: markdownFile, visualEditing: true })
      expect(renderedToolbarIds(wrapper)).not.toContain('search')
    })
  })

  describe('effectiveViewMode', () => {
    it('returns raw for source view on non-markdown file', () => {
      const wrapper = mountHeader({ viewMode: 'source' })
      const vm = wrapper.vm as any
      expect(vm.$.setupState.effectiveViewMode).toBe('raw')
    })

    it('returns rendered for markdown in rendered view without editing', () => {
      const wrapper = mountHeader({ file: { name: 'readme.md', path: '/tmp/readme.md', content: '# hi' }, viewMode: 'rendered', editing: false })
      const vm = wrapper.vm as any
      expect(vm.$.setupState.effectiveViewMode).toBe('rendered')
    })

    it('returns raw when editing from rendered markdown preview', () => {
      const wrapper = mountHeader({ file: { name: 'readme.md', path: '/tmp/readme.md', content: '# hi' }, viewMode: 'rendered', editing: true })
      const vm = wrapper.vm as any
      expect(vm.$.setupState.effectiveViewMode).toBe('raw')
    })

    it('hides export HTML button when editing from rendered markdown', () => {
      const wrapper = mountHeader({ file: { name: 'readme.md', path: '/tmp/readme.md', content: '# hi' }, viewMode: 'rendered', editing: true })
      const vm = wrapper.vm as any
      // Export HTML is a permanent menu action, never an inline button.
      expect(vm.$.setupState.permanentMenuIds).not.toContain('exportHtml')
    })

    it('shows the search button for any file with text content', async () => {
      // Rendered markdown preview keeps the SearchDrawer button
      const rendered = mountHeader({ file: { name: 'readme.md', path: '/tmp/readme.md', content: '# hi' }, viewMode: 'rendered', editing: false })
      expect((rendered.vm as any).$.setupState.hasSearch).toBe(true)
      expect(renderedToolbarIds(rendered)).toContain('search')

      // Editing from rendered markdown → CodeMirror source → button still shown
      // (clicking opens CodeMirror's own search panel)
      const editing = mountHeader({ file: { name: 'readme.md', path: '/tmp/readme.md', content: '# hi' }, viewMode: 'rendered', editing: true })
      expect((editing.vm as any).$.setupState.hasSearch).toBe(true)

      // Source view of markdown → CodeMirror raw → button still shown
      const source = mountHeader({ file: { name: 'readme.md', path: '/tmp/readme.md', content: '# hi' }, viewMode: 'source', editing: false })
      expect((source.vm as any).$.setupState.hasSearch).toBe(true)

      // Plain code file → CodeMirror → button still shown
      const code = mountHeader({ file: { name: 'main.ts', path: '/tmp/main.ts', content: 'const x = 1' }, viewMode: 'source' })
      expect((code.vm as any).$.setupState.hasSearch).toBe(true)
    })

    it('hides the search button for media files without text content', () => {
      const wrapper = mountHeader({ file: { name: 'photo.png', path: '/tmp/photo.png', content: null } })
      expect((wrapper.vm as any).$.setupState.hasSearch).toBe(false)
    })
  })

  describe('untitled buffer', () => {
    const untitled = { name: '', path: '', content: '', untitled: true, targetDir: 'docs' }

    it('shows the localized placeholder instead of an empty name', () => {
      const wrapper = mountHeader({ file: untitled })
      // The test i18n mock echoes the key, so assert on the key being used.
      expect((wrapper.vm as any).$.setupState.displayName).toBe('file.untitled')
      expect(wrapper.find('.file-path-hint').text()).toBe('file.untitled')
    })

    it('hides every path-backed action, keeping only editor preferences', () => {
      const wrapper = mountHeader({ file: untitled })
      const vm = wrapper.vm as any
      const ids = vm.$.setupState.permanentMenuIds

      // No path on disk yet, so none of these can work.
      for (const id of ['details', 'openDirectory', 'gitHistory', 'shareLink', 'openAsText', 'exportHtml', 'setAsBackground', 'delete']) {
        expect(ids).not.toContain(id)
      }
      // Editor preferences stay available.
      expect(ids).toContain('wordWrap')
      expect(ids).toContain('lineNumbers')
      expect(ids).toContain('stickyScroll')
    })

    it('hides path-backed inline toolbar buttons', () => {
      const wrapper = mountHeader({ file: untitled })
      const ids = renderedToolbarIds(wrapper)
      for (const id of ['refresh', 'attach', 'download']) {
        expect(ids).not.toContain(id)
      }
    })

    it('offers no edit toggle — the buffer is always editable', () => {
      const wrapper = mountHeader({ file: untitled })
      expect((wrapper.vm as any).$.setupState.isEditable).toBe(false)
    })
  })

  describe('share link button', () => {
    it('is a permanent More-menu item for a regular file', () => {
      const wrapper = mountHeader({ file: { name: 'readme.md', path: '/tmp/readme.md', content: '# hi' }, viewMode: 'rendered', editing: false })
      const vm = wrapper.vm as any
      expect(vm.$.setupState.permanentMenuIds).toContain('shareLink')
      expect(renderedToolbarIds(wrapper)).not.toContain('shareLink')
    })

    it('is removed from the menu while editing', () => {
      const wrapper = mountHeader({ file: { name: 'readme.md', path: '/tmp/readme.md', content: '# hi' }, viewMode: 'rendered', editing: true })
      const ids = (wrapper.vm as any).$.setupState.permanentMenuIds
      expect(ids).not.toContain('shareLink')
    })

    it('emits shareLink when the menu item is clicked', async () => {
      const wrapper = mountHeader({ file: { name: 'readme.md', path: '/tmp/readme.md', content: '# hi' }, viewMode: 'rendered', editing: false })
      const button = await menuItemByText(wrapper, 'Share link')
      expect(button).toBeTruthy()
      await button!.trigger('click')
      expect(wrapper.emitted('shareLink')).toBeTruthy()
    })

    it('shows the active state when the file is shared', async () => {
      // The mount-time watcher queries the server for authoritative share state;
      // it must agree with markShared or the async response clears the flag.
      vi.stubGlobal('fetch', vi.fn().mockResolvedValue({ ok: true, json: () => Promise.resolve({ path: '/tmp/readme.md' }) }))
      markShared('/tmp/readme.md')
      const wrapper = mountHeader({ file: { name: 'readme.md', path: '/tmp/readme.md', content: '# hi' }, viewMode: 'rendered', editing: false })
      // The label stays plain; the "on" state is the trailing check, the same
      // language word wrap / line numbers use in this menu.
      const button = await menuItemByText(wrapper, 'Share link')
      expect(button).toBeTruthy()
      expect(button!.classes()).toContain('active')
      expect(button!.find('.wrap-check').exists()).toBe(true)
      expect((wrapper.vm as any).$.setupState.isShared).toBe(true)
    })

    it('clears the active state after the share is revoked', async () => {
      markShared('/tmp/readme.md')
      const wrapper = mountHeader({ file: { name: 'readme.md', path: '/tmp/readme.md', content: '# hi' }, viewMode: 'rendered', editing: false })
      expect((wrapper.vm as any).$.setupState.isShared).toBe(true)

      markUnshared('/tmp/readme.md')
      await nextTick()
      expect((wrapper.vm as any).$.setupState.isShared).toBe(false)
      const button = await menuItemByText(wrapper, 'Share link')
      expect(button!.find('.wrap-check').exists()).toBe(false)
    })

    it('is not active for an unshared file', async () => {
      const wrapper = mountHeader({ file: { name: 'readme.md', path: '/tmp/readme.md', content: '# hi' }, viewMode: 'rendered', editing: false })
      const button = await menuItemByText(wrapper, 'Share link')
      expect(button).toBeTruthy()
      expect(button!.classes()).not.toContain('active')
      expect(button!.find('.wrap-check').exists()).toBe(false)
      expect((wrapper.vm as any).$.setupState.isShared).toBe(false)
    })
  })

  describe('send by email', () => {
    const file = { name: 'readme.md', path: '/tmp/readme.md', content: '# hi' }

    beforeEach(() => {
      mockSendPathsByMail.mockReset()
      mockToastShow.mockClear()
    })

    it('is an inline toolbar button for a regular file', () => {
      const wrapper = mountHeader({ file, viewMode: 'rendered', editing: false })
      expect(renderedToolbarIds(wrapper)).toContain('sendByMail')
    })

    it('is hidden while editing, when the on-disk copy is stale', () => {
      const wrapper = mountHeader({ file, viewMode: 'rendered', editing: true })
      expect(renderedToolbarIds(wrapper)).not.toContain('sendByMail')
    })

    it('is hidden for an unsaved buffer', () => {
      const wrapper = mountHeader({ file: { name: '', path: '', untitled: true, content: '' } })
      expect(renderedToolbarIds(wrapper)).not.toContain('sendByMail')
    })

    it('stages the open file and opens the composer', async () => {
      mockSendPathsByMail.mockResolvedValue({ outcome: 'opened' })
      const wrapper = mountHeader({ file, viewMode: 'rendered', editing: false })

      await wrapper.find('[data-toolbar-id="sendByMail"]').trigger('click')
      await flushPromises()

      expect(mockSendPathsByMail).toHaveBeenCalledWith(['/tmp/readme.md'], 'readme.md')
      expect(mockToastShow).not.toHaveBeenCalled()
    })

    it('explains a missing mailbox instead of failing silently', async () => {
      mockSendPathsByMail.mockResolvedValue({ outcome: 'no-mailbox' })
      const wrapper = mountHeader({ file, viewMode: 'rendered', editing: false })

      await wrapper.find('[data-toolbar-id="sendByMail"]').trigger('click')
      await flushPromises()

      expect(mockToastShow).toHaveBeenCalledWith('No mailbox configured', expect.anything())
    })

    it('shows the server reason when staging fails', async () => {
      mockSendPathsByMail.mockResolvedValue({ outcome: 'failed', error: '单个附件不能超过 25 MB' })
      const wrapper = mountHeader({ file, viewMode: 'rendered', editing: false })

      await wrapper.find('[data-toolbar-id="sendByMail"]').trigger('click')
      await flushPromises()

      expect(mockToastShow).toHaveBeenCalledWith('单个附件不能超过 25 MB', expect.anything())
    })
  })

  describe('feature switches (功能编排)', () => {
    const file = { name: 'readme.md', path: '/tmp/readme.md', content: '# hi' }

    /**
     * The six master switches come from the server registry now, so a test
     * that turns one off has to push both snapshots (the config one still
     * carries the per-kind share permissions).
     */
    function setFeature(id: string, enabled: boolean, config: Record<string, unknown> = {}) {
      syncFeatureConfig({ [id]: { enabled, ...(config[id] as object | undefined) }, ...config })
      syncServerFeatures([{ id, enabled, available: true, reason: enabled ? '' : 'disabled', defaultOn: true }])
    }

    afterEach(() => {
      syncFeatureConfig({})
      syncServerFeatures([])
      applyDockPreset('developer')
      mockToastShow.mockClear()
    })

    it('drops the share entry when 分享 is off — the dialog could not publish', async () => {
      setFeature('share', false)
      const wrapper = mountHeader({ file, viewMode: 'rendered', editing: false })
      // Still a path-backed file, so the rest of the group is intact: only the
      // share entry disappears.
      expect((wrapper.vm as any).$.setupState.permanentMenuIds).toContain('gitHistory')
      expect(await menuItemByText(wrapper, 'Share link')).toBeUndefined()
    })

    it('drops the share entry when FILE links are disallowed, even with 分享 on', async () => {
      setFeature('share', true, { share: { allow_files: false } })
      const wrapper = mountHeader({ file, viewMode: 'rendered', editing: false })
      expect(await menuItemByText(wrapper, 'Share link')).toBeUndefined()
    })

    it('keeps the share entry when only conversation/meeting links are disallowed', async () => {
      setFeature('share', true, { share: { allow_sessions: false, allow_meetings: false } })
      const wrapper = mountHeader({ file, viewMode: 'rendered', editing: false })
      expect(await menuItemByText(wrapper, 'Share link')).toBeTruthy()
    })

    it('drops the send-by-mail button when 邮件 is off', () => {
      setFeature('mail', false)
      const wrapper = mountHeader({ file, viewMode: 'rendered', editing: false })
      expect(renderedToolbarIds(wrapper)).not.toContain('sendByMail')
      // The neighbouring 引用对话 action stays — the mail switch gates mail only.
      expect(renderedToolbarIds(wrapper)).toContain('attach')
    })

    it('keeps the file-history entry while the history tab is hidden, and explains instead of opening', async () => {
      // The history tab is a display switch, not a server feature: hiding it
      // removes the dock entry, so the file header's jump must not silently
      // open a surface the user just removed.
      applyDockPreset('minimal')
      const wrapper = mountHeader({ file, viewMode: 'rendered', editing: false })
      const button = await menuItemByText(wrapper, 'File history')
      expect(button).toBeTruthy()

      await button!.trigger('click')

      expect(wrapper.emitted('openGitHistory')).toBeFalsy()
      expect(mockToastShow).toHaveBeenCalledTimes(1)
      // The toast comes from the global i18n (jsdom locale is `en`), not from
      // this spec's local message table — pin the real copy.
      expect(mockToastShow.mock.calls[0][0]).toBe('This feature is off. Open Feature Layout to turn it on.')
    })

    it('opens the file history normally while the history tab is visible', async () => {
      applyDockPreset('developer')
      const wrapper = mountHeader({ file, viewMode: 'rendered', editing: false })
      const button = await menuItemByText(wrapper, 'File history')
      await button!.trigger('click')
      expect(wrapper.emitted('openGitHistory')).toBeTruthy()
      expect(mockToastShow).not.toHaveBeenCalled()
    })
  })

  describe('set as background', () => {
    it('shows the set-as-background menu item for supported image files', async () => {
      const wrapper = mountHeader({ file: { name: 'photo.png', path: '/tmp/photo.png', content: null, isImage: true } })
      const button = await menuItemByText(wrapper, 'Set as theme background')
      expect(button).toBeTruthy()
      expect((wrapper.vm as any).$.setupState.isWallpaperSource).toBe(true)
    })

    it('does not show the menu item for non-image files', async () => {
      const wrapper = mountHeader({ file: { name: 'main.ts', path: '/tmp/main.ts', content: 'const x = 1' } })
      const button = await menuItemByText(wrapper, 'Set as theme background')
      expect(button).toBeUndefined()
      expect((wrapper.vm as any).$.setupState.isWallpaperSource).toBe(false)
    })

    it('excludes unsupported image extensions like bmp/tiff', () => {
      const wrapper = mountHeader({ file: { name: 'scan.bmp', path: '/tmp/scan.bmp', content: null, isImage: true } })
      expect((wrapper.vm as any).$.setupState.isWallpaperSource).toBe(false)
    })

    it('emits setAsBackground with the file path when clicked', async () => {
      const wrapper = mountHeader({ file: { name: 'photo.png', path: '/tmp/photo.png', content: null, isImage: true } })
      const button = await menuItemByText(wrapper, 'Set as theme background')
      expect(button).toBeTruthy()
      await button!.trigger('click')
      const emitted = wrapper.emitted('setAsBackground')
      expect(emitted).toBeTruthy()
      expect(emitted![0]).toEqual(['/tmp/photo.png'])
    })
  })

  describe('header back navigation', () => {
    beforeEach(() => {
      mockIsWideScreen.value = true
    })

    it('renders the top-left back button with backLabel when canNavigateBack is true', () => {
      const wrapper = mountHeader({ canNavigateBack: true, backLabel: 'Back to Chat' })
      const btn = wrapper.find('.file-header-back-btn')
      expect(btn.exists()).toBe(true)
      expect(btn.attributes('title')).toBe('Back to Chat')
      expect(btn.attributes('aria-label')).toBe('Back to Chat')
    })

    it('falls back to the generic back label for in-file history back', () => {
      const wrapper = mountHeader({ canNavigateBack: false, canGoBackFile: true })
      const btn = wrapper.find('.file-header-back-btn')
      expect(btn.exists()).toBe(true)
      expect(btn.attributes('title')).toBe('Back')
    })

    it('emits navigateBack when the back button is clicked', async () => {
      const wrapper = mountHeader({ canNavigateBack: true })
      await wrapper.get('.file-header-back-btn').trigger('click')
      expect(wrapper.emitted('navigateBack')).toHaveLength(1)
    })

    it('renders the forward button only when in-file history can go forward', async () => {
      const wrapper = mountHeader({ canNavigateBack: true, canGoForwardFile: true })
      const buttons = wrapper.findAll('.file-header-nav .file-header-btn')
      expect(buttons).toHaveLength(2)
      expect(buttons[0].find('svg.lucide-arrow-left').exists()).toBe(true)
      expect(buttons[1].find('svg.lucide-arrow-right').exists()).toBe(true)
      await buttons[1].trigger('click')
      expect(wrapper.emitted('navigateForward')).toHaveLength(1)
    })

    it('hides the whole nav cluster when no back/forward is possible', () => {
      const wrapper = mountHeader({ canNavigateBack: false })
      expect(wrapper.find('.file-header-nav').exists()).toBe(false)
    })

    it('shows the nav cluster on narrow (touch) layouts too — there is no mobile-only bar', () => {
      mockIsWideScreen.value = false
      const wrapper = mountHeader({ canNavigateBack: true })
      expect(wrapper.find('.file-header-nav').exists()).toBe(true)
      expect(wrapper.find('.file-header-back-btn').exists()).toBe(true)
    })
  })
})

// ── Project-external indicator ──
// The viewer opens any path a chat annotation names, including files outside
// the project root. Without a badge the header is indistinguishable from a
// project file, so the user cannot tell where the file came from.
describe('FileHeader — project-external badge', () => {
  const i18nEn = createI18n({
    legacy: false,
    locale: 'en',
    messages: {
      en: {
        nav: { refresh: 'Refresh' },
        common: { download: 'Download', delete: 'Delete', close: 'Close' },
        chat: { actions: { attachToChat: 'Attach' }, attach: { removeFromChat: 'Remove', addedToChat: 'Added', removedFromChat: 'Removed' } },
        file: {
          header: { toc: 'TOC', search: 'Search', fitWidth: 'Fit', quoteInChat: 'Quote', sourceView: 'Source', renderedView: 'Rendered', finishEditing: 'Done', edit: 'Edit', more: 'More' },
          nav: { externalTip: 'Outside the project directory' },
        },
      },
    },
  })

  function mountWith(filePath: string) {
    return mount(FileHeader, {
      props: {
        file: { name: filePath.split('/').pop(), path: filePath, content: 'x' },
        viewMode: 'source', tocOpen: false, searchOpen: false, wordWrap: true,
        showLineNumbers: true, stickyScroll: true, overlayOpen: false,
      },
      global: { plugins: [i18nEn], stubs: { Teleport: { template: '<div><slot /></div>' } } },
    })
  }

  it('shows the badge for a file outside the project', () => {
    expect(mountWith('/tmp/scratch/notes.md').find('.external-badge').exists()).toBe(true)
  })

  it('hides the badge for a project-relative file', () => {
    expect(mountWith('web/src/App.vue').find('.external-badge').exists()).toBe(false)
  })

  it('shrinks the file name before the badge when space runs out', () => {
    // The badge is icon-only and fixed; the name is the part that must yield
    // (ellipsize) so the "outside the project" cue never gets clipped away.
    // jsdom does not load SFC <style>, so assert against the source.
    const src = readFileSync(resolve(__dirname, '../../../components/file/FileHeader.vue'), 'utf8')
    const name = src.match(/\.file-path-hint\s*\{([^}]*)\}/)
    expect(name, '.file-path-hint rule must exist').not.toBeNull()
    expect(name![1]).toMatch(/flex:\s*0\s+1\s+auto/)
    expect(name![1]).toMatch(/min-width:\s*0/)
    expect(name![1]).toMatch(/text-overflow:\s*ellipsis/)
  })
})

describe('FileHeader — overlay close button', () => {
  // jsdom does not apply SFC <style>, so the geometry fact is asserted against
  // the source. ONE close button serves both layouts: the wide-screen neutral
  // header-size square is what a narrow screen gets too, instead of the filled
  // red 26px block it used to swap in.
  const src = readFileSync(resolve(__dirname, '../../../components/file/FileHeader.vue'), 'utf8')

  it('sizes the close square like a header button, scaled by the UI', () => {
    const rule = src.match(/\.overlay-close-btn\s*\{([^}]*)\}/)
    expect(rule, '.overlay-close-btn rule must exist').not.toBeNull()
    expect(rule![1]).toMatch(/width:\s*calc\(32 \* var\(--dp\)\)/)
    expect(rule![1]).toMatch(/height:\s*calc\(32 \* var\(--dp\)\)/)
    expect(rule![1]).toMatch(/border-radius:\s*var\(--radius-sm\)/)
  })

  it('leaves the red to the shared is-danger recipe, not a literal fill', () => {
    const rule = src.match(/\.overlay-close-btn\s*\{([^}]*)\}/)
    expect(rule, '.overlay-close-btn rule must exist').not.toBeNull()
    expect(rule![1]).not.toMatch(/background:/)
    expect(rule![1]).not.toMatch(/color:/)
    expect(src).not.toContain('overlay-close-btn--inline')
  })
})

describe('FileHeader — close placement follows the layout', () => {
  // The close button used to differ per layout: a filled red 26px block on a
  // narrow screen, a neutral header-size square on a wide one — the same exit
  // looked like two different controls. Now both get the wide-screen square, so
  // it reads as "close this document", not as window chrome.
  function mountHeader() {
    return mount(FileHeader, {
      props: {
        file: { name: 'main.ts', path: '/tmp/main.ts', content: 'const x = 1' },
        viewMode: 'source',
        tocOpen: false,
        searchOpen: false,
        wordWrap: true,
        showLineNumbers: true,
        stickyScroll: true,
        overlayOpen: false,
      },
      global: { plugins: [i18n] },
    })
  }

  afterEach(() => { mockIsWideScreen.value = true })

  it('uses a neutral, always-visible button outside the toolbar on wide screens', async () => {
    mockIsWideScreen.value = true
    const wrapper = mountHeader()
    await nextTick()
    const close = wrapper.find('.overlay-nav [data-toolbar-id="closeOverlay"]')
    expect(close.exists()).toBe(true)
    expect(close.classes()).toContain('is-danger')
    // Outside the ActionBar: a close must never be foldable into "more" — that
    // would leave the wide-screen document with no always-visible exit.
    expect(wrapper.find('.header-actions [data-toolbar-id="closeOverlay"]').exists()).toBe(false)
    await close.trigger('click')
    expect(wrapper.emitted('overlayClose')).toHaveLength(1)
    wrapper.unmount()
  })

  it('keeps that same button on narrow screens', async () => {
    mockIsWideScreen.value = false
    const wrapper = mountHeader()
    await nextTick()
    const close = wrapper.find('.overlay-nav [data-toolbar-id="closeOverlay"]')
    expect(close.exists()).toBe(true)
    expect(close.classes()).toContain('overlay-close-btn')
    expect(close.classes()).toContain('is-danger')
    await close.trigger('click')
    expect(wrapper.emitted('overlayClose')).toHaveLength(1)
    wrapper.unmount()
  })
})

describe('FileHeader — toolbar buttons', () => {
  it('names the inline tools through tooltips and keeps the More button', async () => {
    // The buttons are icons only: `title` is the one place the wording lives,
    // and it is also what ActionBar copies into the "more" menu. The overflow
    // maths lives in ActionBar.test.ts; this pins the wiring, including the
    // More button (always inline, never demoted).
    const wrapper = mount(FileHeader, {
      props: {
        file: { name: 'main.ts', path: '/tmp/main.ts', content: 'const x = 1' },
        viewMode: 'source',
        tocOpen: false,
        searchOpen: false,
        wordWrap: true,
        showLineNumbers: true,
        stickyScroll: true,
        overlayOpen: false,
      },
      global: { plugins: [i18n] },
    })
    await nextTick()
    const bar = wrapper.find('.header-actions')
    expect(bar.classes()).not.toContain('ab--labels')
    expect(bar.findAll('.action-label').length).toBe(0)
    const tools = bar.findAll('button:not([data-ab-more])')
    expect(tools.length).toBeGreaterThanOrEqual(5)
    for (const b of tools) {
      expect(b.attributes('title') || '', 'every button needs a tooltip').toBeTruthy()
    }
    expect(wrapper.find('[data-ab-more]').exists()).toBe(true)
  })
})

/**
 * Every toggle in the header shows its state only as the colour of its own
 * icon. These pin the click feedback: the toast names the switch AND the state
 * the click produced — a message that says "TOC" without saying which way it
 * went would be no better than the tint it replaces.
 */
describe('FileHeader — toggle click feedback', () => {
  function mountToggle(props = {}) {
    return mount(FileHeader, {
      props: {
        file: { name: 'main.ts', path: '/tmp/main.ts', content: 'const x = 1' },
        viewMode: 'source',
        tocOpen: false,
        searchOpen: false,
        wordWrap: true,
        showLineNumbers: true,
        stickyScroll: true,
        overlayOpen: false,
        ...props,
      },
      global: {
        plugins: [i18n],
        stubs: { Teleport: { template: '<div><slot /></div>' } },
        provide: { openLightbox: vi.fn() },
      },
    })
  }

  it('reports which way the TOC switch went', async () => {
    mockToastShow.mockClear()
    const opening = mountToggle({ tocOpen: false })
    await opening.find('[data-toolbar-id="toc"]').trigger('click')
    expect(mockToastShow.mock.calls[0][0]).toBe('file.toggleToast.on')
    expect(opening.emitted('toggleToc')).toBeTruthy()

    mockToastShow.mockClear()
    const closing = mountToggle({ tocOpen: true })
    await closing.find('[data-toolbar-id="toc"]').trigger('click')
    expect(mockToastShow.mock.calls[0][0]).toBe('file.toggleToast.off')
  })

  it('reports the edit switch by the state it lands in', async () => {
    mockToastShow.mockClear()
    const notEditing = mountToggle({ isEditable: true, editing: false })
    await notEditing.find('[data-toolbar-id="edit"]').trigger('click')
    expect(mockToastShow.mock.calls[0][0]).toBe('file.toggleToast.on')

    mockToastShow.mockClear()
    const editing = mountToggle({ isEditable: true, editing: true })
    await editing.find('[data-toolbar-id="edit"]').trigger('click')
    expect(mockToastShow.mock.calls[0][0]).toBe('file.toggleToast.off')
  })

  it('leaves plain actions silent', async () => {
    // Only switches report; refresh/download/quote must stay quiet, or every
    // click in the header starts talking.
    mockToastShow.mockClear()
    const wrapper = mountToggle()
    await wrapper.find('[data-toolbar-id="refresh"]').trigger('click')
    expect(mockToastShow).not.toHaveBeenCalled()
  })
})

describe('draw.io export entry', () => {
  function mountFor(file: Record<string, unknown>) {
    return mount(FileHeader, {
      props: {
        file,
        viewMode: 'source',
        tocOpen: false,
        searchOpen: false,
        wordWrap: true,
        showLineNumbers: true,
        stickyScroll: true,
        overlayOpen: false,
      },
      global: {
        plugins: [i18n],
        stubs: { Teleport: { template: '<div><slot /></div>' } },
        provide: { openLightbox: vi.fn() },
      },
    })
  }

  it('offers an export menu item for .drawio files only', () => {
    // The editor's own File > Export as is disabled in embed mode, so this menu
    // item is the only way to get a PNG/SVG/XML out of a diagram.
    // `isDrawio` is set by the store from the backend subtype; the viewer (and
    // therefore this menu item) keys off that flag, not the extension.
    const drawio = mountFor({ name: 'flow.drawio', path: '/tmp/flow.drawio', content: '<mxfile/>', isDrawio: true })
    expect((drawio.vm as any).$.setupState.permanentMenuIds).toContain('exportDrawio')
    drawio.unmount()

    const text = mountFor({ name: 'main.ts', path: '/tmp/main.ts', content: 'code' })
    expect((text.vm as any).$.setupState.permanentMenuIds).not.toContain('exportDrawio')
    text.unmount()
  })
})
