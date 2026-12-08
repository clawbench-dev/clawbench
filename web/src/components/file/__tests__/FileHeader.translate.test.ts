import { describe, expect, it, vi, beforeEach } from 'vitest'
import { mount } from '@vue/test-utils'
import { ref } from 'vue'
import { createI18n } from 'vue-i18n'
import FileHeader from '../FileHeader.vue'

/**
 * The header's translate entry point.
 *
 * Kept in its own file: the header already has a large suite, and this feature
 * only needs to prove that the button appears exactly when the preview can be
 * translated, that the menu offers the interface languages, and that picking
 * one emits the code (the viewer owns the actual translation).
 */

vi.mock('@/composables/useFileRefresh', () => ({ isRefreshing: ref(false) }))
vi.mock('@/composables/useAppMode.ts', () => ({
  useAppMode: () => ({ isAppMode: { value: false }, isDesktopApp: { value: false } }),
}))
vi.mock('@/composables/useWideScreenLayout', () => ({
  getWideScreenState: () => ({ isWideScreen: ref(true), chatCollapsed: ref(false) }),
}))
vi.mock('@/utils/attachDrag', () => ({
  startAttachDrag: vi.fn(),
  cleanupDragGhost: vi.fn(),
}))
vi.mock('@/composables/useChatContext.ts', () => ({
  useChatContext: () => ({
    addAttachedFile: vi.fn(),
    hasAttachedFile: vi.fn(() => false),
    toggleAttachedFile: vi.fn(),
    removeAttachedFileByPath: vi.fn(),
  }),
}))
vi.mock('@/composables/useToast.ts', () => ({ useToast: () => ({ show: vi.fn() }) }))
vi.mock('@/utils/mailAttach', () => ({ sendPathsByMail: vi.fn() }))
vi.mock('@/utils/fileType.ts', () => ({
  getFileType: () => ({ isMarkdown: false, isHtml: false, isImage: false, isAudio: false, isVideo: false, isPdf: false }),
}))
vi.mock('@/composables/useFileShare', () => ({
  useFileShare: () => ({ refreshFileShare: vi.fn(), isFileShared: () => false }),
}))
vi.mock('@/composables/useFeatureFlags', () => ({
  useFeatureFlags: () => ({ mailEnabled: ref(false) }),
  useShareKindAllowed: () => ref(false),
  notifyFeatureDisabled: vi.fn(),
}))
vi.mock('@/composables/useDockPlugins', () => ({
  isDockTabHidden: () => true,
}))

const i18n = createI18n({
  legacy: false,
  locale: 'en',
  messages: { en: { file: { header: { translate: 'Translate' }, translate: {} }, common: { close: 'Close' } } },
})

function mountHeader(props = {}) {
  return mount(FileHeader, {
    props: {
      file: { name: 'readme.md', path: 'readme.md', content: '# Title' },
      viewMode: 'rendered',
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

describe('FileHeader translate', () => {
  beforeEach(() => {
    vi.clearAllMocks()
  })

  it('offers the interface languages and emits the picked one', async () => {
    const w = mountHeader({ canTranslate: true })
    const btn = w.find('[data-toolbar-id="translate"]')
    expect(btn.exists()).toBe(true)

    await btn.trigger('click')
    const items = w.findAll('.file-lang-item')
    expect(items.map((i) => i.text())).toEqual(['简体中文', 'English'])

    await items[1].trigger('click')
    expect(w.emitted('translate')).toEqual([['en']])
  })

  it('is absent when the view cannot be translated', () => {
    const w = mountHeader({ canTranslate: false })
    expect(w.find('[data-toolbar-id="translate"]').exists()).toBe(false)
  })

  it('is disabled while a translation is running', () => {
    const w = mountHeader({ canTranslate: true, translateBusy: true })
    expect(w.find('[data-toolbar-id="translate"]').attributes('disabled')).toBeDefined()
  })

  it('gives the folded translate row the language list as a second level', () => {
    const w = mountHeader({ canTranslate: true })
    const submenu = w.findComponent({ name: 'ActionBar' }).props('submenu')
    expect(typeof submenu).toBe('function')

    // Only the translate row opens a list; every other folded row keeps acting.
    const other = document.createElement('button')
    other.setAttribute('data-toolbar-id', 'search')
    expect(submenu(other)).toBeNull()

    const el = document.createElement('button')
    el.setAttribute('data-toolbar-id', 'translate')
    const entries = submenu(el)
    expect(entries.map((e: { label: string }) => e.label)).toEqual(['简体中文', 'English'])

    entries[0].run()
    expect(w.emitted('translate')).toEqual([['zh']])
  })
})
