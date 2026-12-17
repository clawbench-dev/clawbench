/**
 * TranslateSheet — the mobile place to SEE a translation.
 *
 * The Android selection menu cannot host content, so tapping 翻译 there hands
 * the selected text to this sheet. It must behave like the desktop toolbar's
 * translation panel: same target language, same busy state, same language
 * chips, same failure toast.
 */
import { describe, it, expect, vi, beforeEach } from 'vitest'
import { mount, flushPromises } from '@vue/test-utils'
import { ref, nextTick } from 'vue'
import TranslateSheet from '@/components/common/TranslateSheet.vue'

const mockApiPost = vi.fn()
const mockApiGet = vi.fn()
const mockToastShow = vi.fn()

vi.mock('@/utils/api', () => ({
  apiPost: (...args: unknown[]) => mockApiPost(...args),
  apiGet: (...args: unknown[]) => mockApiGet(...args),
}))

vi.mock('@/composables/useToast', () => ({
  useToast: () => ({ show: mockToastShow }),
}))

/** A stand-in for the server's list — labels are English names on purpose,
 *  the sheet must not display them. */
const SERVER_LANGS = ['zh', 'en', 'ja', 'ko'].map((code) => ({
  code,
  label: { zh: 'Simplified Chinese', en: 'English', ja: 'Japanese', ko: 'Korean' }[code],
}))

// Partial mock, same shape as QuoteQuestionBar.test.ts: a whitelist mock that
// only returns `useI18n` leaves createI18n undefined and the suite fails to
// load (the settings/composable imports pull in @/i18n).
vi.mock('vue-i18n', async (importOriginal) => ({
  ...(await importOriginal<typeof import('vue-i18n')>()),
  useI18n: () => ({ t: (key: string) => key, locale: { value: 'zh' } }),
}))

/** BottomSheet teleports to body; mount the child tree inline for assertions. */
vi.mock('@/components/common/BottomSheet.vue', () => ({
  default: {
    name: 'BottomSheet',
    props: ['open', 'title'],
    template: '<div v-if="open" class="test-sheet"><slot /></div>',
  },
}))

function mountSheet(props: Record<string, unknown> = {}) {
  return mount(TranslateSheet, {
    props: { open: true, text: '主分支上构建失败', ...props },
  })
}

describe('TranslateSheet', () => {
  beforeEach(() => {
    mockApiPost.mockReset()
    mockApiGet.mockReset()
    mockToastShow.mockReset()
    mockApiGet.mockResolvedValue({ langs: SERVER_LANGS })
    mockApiPost.mockResolvedValue({ translation: { text: '译文' } })
  })

  it('starts the request when opened and shows the busy state meanwhile', async () => {
    let resolve
    mockApiPost.mockReturnValue(new Promise((r) => { resolve = r }))

    const wrapper = mountSheet()
    await nextTick()

    const busy = wrapper.find('.qts-panel--busy')
    expect(busy.exists(), 'a translation in flight must be visible').toBe(true)
    expect(busy.text()).toContain('quoteBar.translating')

    resolve({ translation: { text: '译文' } })
    await flushPromises()

    expect(wrapper.find('.qts-panel--busy').exists()).toBe(false)
    expect(wrapper.find('.qts-text').text()).toBe('译文')
  })

  it('translates a Chinese selection into English when the UI is Chinese', async () => {
    // Same rule as the toolbar: a selection already in the interface language
    // becomes a request for every OTHER supported language.
    const wrapper = mountSheet()
    await flushPromises()

    const targets = mockApiPost.mock.calls.map(
      (call: unknown[]) => (call[1] as { targetLang: string }).targetLang,
    )
    expect(targets).toContain('en')
    expect(targets).not.toContain('zh')
    expect(wrapper.findAll('.qts-lang').length).toBeGreaterThan(1)
  })

  it('labels the chip in the language itself, not the server English name', async () => {
    // Chinese UI + English selection ⇒ the only target is the interface
    // language, so there is a single label — and it must read 简体中文, not
    // "Simplified Chinese" (that is the prompt-side name).
    const wrapper = mountSheet({ text: 'build failed on main' })
    await flushPromises()

    expect(wrapper.text()).toContain('简体中文')
    expect(wrapper.text()).not.toMatch(/Simplified Chinese|Japanese|Korean/)
  })

  it('shows one chip per target and shows the active one', async () => {
    // Chinese UI + Chinese selection ⇒ every OTHER supported language, one chip
    // each, the first one shown.
    const wrapper = mountSheet({ text: '主分支上构建失败' })
    await flushPromises()

    const buttons = wrapper.findAll('button.qts-lang')
    expect(buttons.length).toBeGreaterThan(1)
    expect(buttons[0].classes()).toContain('is-active')
    expect(wrapper.find('.qts-text').text()).toBe('译文')
  })

  it('switching a chip swaps the shown translation', async () => {
    mockApiPost.mockReset()
    mockApiPost.mockImplementation((_url: string, body: { targetLang: string }) =>
      Promise.resolve({ translation: { text: `text-${body.targetLang}` } }))

    const wrapper = mountSheet({ text: '主分支上构建失败' })
    await flushPromises()

    const buttons = wrapper.findAll('button.qts-lang')
    expect(buttons.length).toBeGreaterThan(1)
    await buttons[1].trigger('click')
    await nextTick()

    expect(buttons[1].classes()).toContain('is-active')
    // The second chip's own translation is now the one on screen.
    const code = mockApiPost.mock.calls[1][1].targetLang
    expect(wrapper.find('.qts-text').text()).toBe(`text-${code}`)
  })

  it('shows the failure text ONCE (in the panel, no toast) when the request fails', async () => {
    mockApiPost.mockRejectedValue(new Error('no summary model'))
    const wrapper = mountSheet()
    await flushPromises()

    // The sheet is on screen: a toast would be the same error a second time.
    expect(mockToastShow).not.toHaveBeenCalled()
    expect(wrapper.find('.qts-empty').exists()).toBe(true)
    expect(wrapper.find('.qts-empty').text()).toBe('no summary model')
  })

  it('keeps the successful languages when some fail (allSettled)', async () => {
    mockApiPost.mockImplementation((_url: string, body: { targetLang: string }) =>
      body.targetLang === 'en'
        ? Promise.resolve({ translation: { text: 'text-en' } })
        : Promise.reject(new Error('429')))
    const wrapper = mountSheet({ text: '主分支上构建失败' })
    await flushPromises()

    expect(wrapper.find('.qts-empty').exists()).toBe(false)
    // Only the language that succeeded is offered.
    const buttons = wrapper.findAll('button.qts-lang')
    expect(buttons).toHaveLength(0) // a single result is shown as a plain label
    expect(wrapper.find('.qts-text').text()).toBe('text-en')
    expect(wrapper.text()).toContain('English')
  })

  it('does not say "translation failed" when there is no target language to translate into', async () => {
    // Interface language not offered by the server + text already in it →
    // translationTargets is empty. Nothing is requested and the caption names
    // the real reason instead of the generic failure.
    mockApiGet.mockResolvedValue({ langs: [{ code: 'xx', label: 'X' }] })
    const wrapper = mountSheet({ text: '主分支上构建失败' })
    await flushPromises()

    expect(mockApiPost).not.toHaveBeenCalled()
    expect(wrapper.find('.qts-empty').text()).toBe('quoteBar.translateNoTarget')
  })

  it('does nothing while closed', async () => {
    mountSheet({ open: false })
    await flushPromises()
    expect(mockApiPost).not.toHaveBeenCalled()
  })

  it('drops the result when the sheet is closed', async () => {
    const wrapper = mountSheet()
    await flushPromises()
    expect(wrapper.find('.qts-text').exists()).toBe(true)

    await wrapper.setProps({ open: false })
    await nextTick()
    expect(wrapper.find('.qts-text').exists()).toBe(false)
  })
})
