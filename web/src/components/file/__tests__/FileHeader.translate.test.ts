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

  it('translates in one click, straight to the interface language', async () => {
    const w = mountHeader({ canTranslate: true })
    const btn = w.find('[data-toolbar-id="translate"]')
    expect(btn.exists()).toBe(true)

    await btn.trigger('click')

    // No language picker any more: the target is the interface language, so
    // the click emits the action with no language argument at all.
    expect(w.findAll('.file-lang-item')).toHaveLength(0)
    expect(w.emitted('translate')).toEqual([[]])
  })

  it('is absent when the view cannot be translated', () => {
    const w = mountHeader({ canTranslate: false })
    expect(w.find('[data-toolbar-id="translate"]').exists()).toBe(false)
  })

  it('is disabled while a translation is running', () => {
    const w = mountHeader({ canTranslate: true, translateBusy: true })
    expect(w.find('[data-toolbar-id="translate"]').attributes('disabled')).toBeDefined()
  })

  it('leaves the folded translate row a plain one-click action, not a submenu', () => {
    // The row used to drill into a language list. There is nothing left to pick
    // — the target is the interface language — so it must act directly: a null
    // submenu is how ActionBar is told "no second level, just click".
    const w = mountHeader({ canTranslate: true })
    const submenu = w.findComponent({ name: 'ActionBar' }).props('submenu')
    expect(typeof submenu).toBe('function')

    const el = document.createElement('button')
    el.setAttribute('data-toolbar-id', 'translate')
    expect(submenu(el)).toBeNull()
  })
})
