import { describe, expect, it, vi, beforeEach, afterEach } from 'vitest'
import { mount, flushPromises } from '@vue/test-utils'
import { nextTick } from 'vue'
import QuoteQuestionBar from '../QuoteQuestionBar.vue'
import { useVisualViewportInset } from '@/composables/useVisualViewportInset'

// Partial mock: the component now imports computeSelectionToolbarStyle, whose
// module imports useSettingsConfig — which pulls in @/i18n (createI18n). A
// whitelist mock that only returns `useI18n` makes createI18n undefined and the
// whole suite fails to load, so spread the real module and override useI18n.
vi.mock('vue-i18n', async (importOriginal) => ({
  ...(await importOriginal<typeof import('vue-i18n')>()),
  useI18n: () => ({ t: (key: string) => key, locale: { value: 'en' } }),
}))

vi.mock('@/utils/clipboard.ts', () => ({
  copyText: vi.fn().mockResolvedValue(true),
}))

// The translate action calls the server's text endpoint (and the language list
// it resolves targets from); the toast reports the failure. All are mocked so
// the tests drive the states directly.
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

/** The list the server exposes — a subset is enough for these tests. The
 *  server's labels are English names (see internal/texttrans); the bar must
 *  display native names instead of using these directly. */
const SERVER_LANGS = ['zh', 'en', 'ja', 'ko'].map((code) => ({
  code,
  label: { zh: 'Simplified Chinese', en: 'English', ja: 'Japanese', ko: 'Korean' }[code],
}))

// jsdom resolves var() as the authored string; the locale source is imported by
// the component itself, so no stub is needed. appLog writes through console —
// leave it real.

/**
 * jsdom has no `visualViewport`. The composable reads it on install, so the
 * stub must exist before the component mounts; a single mutable object mirrors
 * the real API (listeners must survive metric changes).
 */
let vvState = { innerHeight: 800, height: 800, offsetTop: 0 }
function installVisualViewport(next?: Partial<typeof vvState>) {
  if (next) Object.assign(vvState, next)
  const vv = {
    get height() { return vvState.height },
    get offsetTop() { return vvState.offsetTop },
    get width() { return 400 },
    addEventListener: () => {},
    removeEventListener: () => {},
  }
  Object.defineProperty(window, 'visualViewport', { value: vv, configurable: true })
  Object.defineProperty(window, 'innerHeight', {
    get: () => vvState.innerHeight,
    configurable: true,
  })
}

const QUOTE = { text: 'build failed on main', filePath: 'acme/widgets#7', language: 'issue', startLine: 0, endLine: 0 }

const liveWrappers: ReturnType<typeof mount>[] = []

function mountBar(props: Record<string, unknown> = {}) {
  const wrapper = mount(QuoteQuestionBar, {
    props: { visible: true, quoteData: null, composerMode: false, ...props },
  })
  liveWrappers.push(wrapper)
  return wrapper
}

beforeEach(() => {
  vvState = { innerHeight: 800, height: 800, offsetTop: 0 }
  installVisualViewport()
  // The component only READS the inset refs; App.vue owns the install. The
  // tests must therefore install it themselves or `measure()` short-circuits
  // and the value never leaves 0 (a silently passing test).
  useVisualViewportInset().install()
})

afterEach(() => {
  for (const w of liveWrappers.splice(0)) {
    try { w.unmount() } catch { /* already unmounted */ }
  }
  const { uninstall, bottomInset } = useVisualViewportInset()
  uninstall()
  // The composable is a module singleton; leaving a value set would leak into
  // the next test (and into other suites sharing the module registry).
  expect(bottomInset.value).toBe(0)
  // @ts-expect-error — drop the stub so other suites see the jsdom default
  delete window.visualViewport
})

describe('QuoteQuestionBar', () => {
  describe('composer mode (no quote yet)', () => {
    it('renders the input even though there is no quote', () => {
      // Regression: the render gate was `visible && quoteData`, so a composer
      // opened with no selection rendered nothing at all.
      const wrapper = mountBar({ composerMode: true, quoteData: null })

      expect(wrapper.find('.quote-question-bar').exists()).toBe(true)
      expect(wrapper.find('.qq-textarea').exists()).toBe(true)
    })

    it('shows no quoted snippet when there is nothing selected', () => {
      const wrapper = mountBar({ composerMode: true, quoteData: null })

      expect(wrapper.find('.qq-quoted-snippet').exists()).toBe(false)
    })

    it('skips the collapsed toolbar and goes straight to the input', () => {
      const wrapper = mountBar({ composerMode: true, quoteData: null })

      expect(wrapper.find('.quote-bar-toolbar').exists()).toBe(false)
      expect(wrapper.find('.quote-bar-expanded').exists()).toBe(true)
    })

    it('renders the snippet once a selection is captured', () => {
      const wrapper = mountBar({ composerMode: true, quoteData: QUOTE })

      expect(wrapper.find('.qq-quoted-snippet').exists()).toBe(true)
      expect(wrapper.text()).toContain('build failed on main')
    })

    it('offers a visible close button in the expanded panel', async () => {
      // Clicking outside and Escape both dismiss the bar, but neither is
      // visible — on a phone there was nothing to aim at.
      const wrapper = mountBar({ composerMode: true })
      const close = wrapper.find('.qq-close-btn')
      expect(close.exists(), 'the expanded bar must have a dismiss affordance').toBe(true)
      expect(close.attributes('aria-label')).toBe('common.close')

      await close.trigger('click')
      expect(wrapper.emitted('close')).toHaveLength(1)
    })

    it('pins the bar on open so it survives selection loss', () => {
      const wrapper = mountBar({ composerMode: true })
      expect(wrapper.emitted('pin')).toBeTruthy()
    })

    it('emits send with the typed text', async () => {
      const wrapper = mountBar({ composerMode: true })
      await wrapper.find('.qq-textarea').setValue('why is this broken?')
      await wrapper.find('.qq-send-btn').trigger('click')

      expect(wrapper.emitted('send')).toEqual([['why is this broken?', { pickTarget: false }]])
    })

    it('emits add (not a chat-input injection) with the typed note', async () => {
      // The "+" action now produces ONE card carrying the quoted content plus
      // this text as the annotation — the bar only emits; the composable decides
      // what to do with it, and must not inject it into the chat textarea.
      const wrapper = mountBar({ composerMode: true, quoteData: QUOTE })
      await wrapper.find('.qq-textarea').setValue('please explain')
      await wrapper.find('.qq-add-btn').trigger('click')

      expect(wrapper.emitted('add')).toEqual([['please explain', { pickTarget: false }]])
      expect(wrapper.emitted('send')).toBeFalsy()
    })

    it('does not render at all when not visible', () => {
      const wrapper = mountBar({ composerMode: true, visible: false })
      expect(wrapper.find('.quote-question-bar').exists()).toBe(false)
    })

    describe('pending attachment chip', () => {
      it('renders the URL the composer will attach', () => {
        const wrapper = mountBar({
          composerMode: true,
          composerAttachment: { kind: 'url', label: 'acme/widgets#7', url: 'https://github.com/acme/widgets/issues/7' },
        })

        const chip = wrapper.find('.qq-pending-attachment')
        expect(chip.exists()).toBe(true)
        expect(chip.text()).toContain('acme/widgets#7')
      })

      it('renders a local file attachment with the file icon', () => {
        const wrapper = mountBar({
          composerMode: true,
          composerAttachment: { kind: 'file', label: 'main.ts', path: '/proj/src/main.ts' },
        })

        const chip = wrapper.find('.qq-pending-attachment')
        expect(chip.exists()).toBe(true)
        expect(chip.text()).toContain('main.ts')
        expect(chip.find('.lucide-link').exists()).toBe(false)
      })

      it('renders a pre-built payload (a conversation) with neither the link nor the file icon', () => {
        // Meeting records are addressed by token, so the caller builds the card
        // and the bar only names it. Showing the file icon here would imply the
        // label is a path the card would open.
        const wrapper = mountBar({
          composerMode: true,
          composerAttachment: { kind: 'quote', label: 'Meeting · Standup · 11-01 09:00' },
        })

        const chip = wrapper.find('.qq-pending-attachment')
        expect(chip.exists()).toBe(true)
        expect(chip.text()).toContain('Meeting · Standup · 11-01 09:00')
        expect(chip.find('.lucide-link').exists()).toBe(false)
        expect(chip.find('.lucide-message-square').exists()).toBe(true)
      })

      it('offers no remove button — the chip is not in the chat context yet', () => {
        // Dismissing the bar is the way to discard it; a close button here would
        // imply the entry already exists somewhere it could be removed from.
        const wrapper = mountBar({
          composerMode: true,
          composerAttachment: { kind: 'url', label: 'acme/widgets#7', url: 'https://github.com/acme/widgets/issues/7' },
        })

        expect(wrapper.find('.qq-pending-attachment .attachment-close-btn').exists()).toBe(false)
        expect(wrapper.find('.qq-pending-attachment button').exists()).toBe(false)
      })

      it('is absent in the normal selection flow', () => {
        const wrapper = mountBar({ composerMode: false, quoteData: QUOTE })

        expect(wrapper.find('.qq-pending-attachment').exists()).toBe(false)
      })

      it('is absent in composer mode with no attachment', () => {
        const wrapper = mountBar({ composerMode: true, composerAttachment: null })

        expect(wrapper.find('.qq-pending-attachment').exists()).toBe(false)
      })
    })

    /**
     * Quoting a chat message from its meta bar opens the bar with a PRE-BUILT
     * payload. A message has no path or address, so the chip's label alone
     * ("引用问答 · <session>") cannot tell the user which message they are about
     * to ask about — the snippet is the only identification.
     */
    describe('quoted-content preview of a pre-built payload', () => {
      it('shows the quoted text under the source chip', () => {
        const wrapper = mountBar({
          composerMode: true,
          composerAttachment: { kind: 'quote', label: '引用问答 · 每日构建', text: 'the assistant reply' },
        })

        const preview = wrapper.find('.qq-composer-preview')
        expect(preview.exists()).toBe(true)
        expect(preview.text()).toContain('the assistant reply')
      })

      it('omits the preview for a payload with no text (a meeting, a bare object)', () => {
        const wrapper = mountBar({
          composerMode: true,
          composerAttachment: { kind: 'quote', label: 'Meeting · Standup · 11-01 09:00' },
        })

        expect(wrapper.find('.qq-composer-preview').exists()).toBe(false)
      })

      it('prefers a live selection over the payload preview', () => {
        // Select-then-click inside a message: the user pointed at a snippet, so
        // the snippet is what the bar is about. Two snippets would be a
        // contradiction on screen.
        const wrapper = mountBar({
          composerMode: true,
          quoteData: QUOTE,
          composerAttachment: { kind: 'quote', label: '引用问答 · 每日构建', text: 'the whole message' },
        })

        expect(wrapper.find('.qq-composer-preview').exists()).toBe(false)
        expect(wrapper.find('.qq-quoted-snippet').text()).toContain('build failed on main')
      })
    })
  })

  describe('collapsed floating toolbar (issue #544)', () => {
    it('renders the copy / comment / quote / translate actions for a quote', () => {
      const wrapper = mountBar({ quoteData: QUOTE })

      const actions = wrapper.findAll('.quote-bar-action')
      expect(actions).toHaveLength(4)
      // Copy is the shared CopyButton (so the global is-copied tint applies);
      // comment and quote are plain buttons. Labels are i18n keys under the
      // test's identity `t`.
      expect(actions[0].classes()).toContain('copy-btn')
      expect(actions[1].text()).toBe('quoteBar.comment')
      expect(actions[2].text()).toBe('quoteBar.quoteSelection')
      // The collapsed state has no input until the user chooses "comment".
      expect(wrapper.find('.qq-textarea').exists()).toBe(false)
    })

    it('renders nothing without a quote when not in composer mode', () => {
      const wrapper = mountBar({ composerMode: false, quoteData: null })
      expect(wrapper.find('.quote-question-bar').exists()).toBe(false)
    })

    it('expands to the input when the comment action is clicked', async () => {
      const wrapper = mountBar({ quoteData: QUOTE })
      await wrapper.findAll('.quote-bar-action')[1].trigger('click')
      await wrapper.vm.$nextTick()

      expect(wrapper.find('.qq-textarea').exists()).toBe(true)
    })

    it('emits add (quote) from the collapsed toolbar without opening the input', async () => {
      const wrapper = mountBar({ quoteData: QUOTE })
      await wrapper.findAll('.quote-bar-action')[2].trigger('click')

      expect(wrapper.emitted('add')).toEqual([['', { pickTarget: false }]])
      // Quote stages the card straight away — it must not also open the input.
      expect(wrapper.find('.qq-textarea').exists()).toBe(false)
    })

    it('emits close when the copy action is clicked', async () => {
      // Both commit actions dismiss the toolbar: the user is done with the
      // selection, so leaving it floating over the text would be in the way.
      const wrapper = mountBar({ quoteData: QUOTE })
      await wrapper.findAll('.quote-bar-action')[0].trigger('click')

      expect(wrapper.emitted('close')).toBeTruthy()
    })

    it('emits add with the typed note after expanding via comment', async () => {
      const wrapper = mountBar({ quoteData: QUOTE })
      await wrapper.findAll('.quote-bar-action')[1].trigger('click')
      await wrapper.vm.$nextTick()
      await wrapper.find('.qq-textarea').setValue('please fix')
      await wrapper.find('.qq-add-btn').trigger('click')

      expect(wrapper.emitted('add')).toEqual([['please fix', { pickTarget: false }]])
    })

    it('pins on pointerdown so a click does not lose the selection', async () => {
      const wrapper = mountBar({ quoteData: QUOTE })
      await wrapper.find('.quote-bar-toolbar').trigger('pointerdown')

      expect(wrapper.emitted('pin')).toBeTruthy()
    })

    describe('translate action', () => {
      const TRANSLATE_INDEX = 3

      beforeEach(() => {
        mockApiPost.mockReset()
        mockApiGet.mockReset()
        mockToastShow.mockReset()
        mockApiGet.mockResolvedValue({ langs: SERVER_LANGS })
        mockApiPost.mockResolvedValue({ translation: { text: '译文' } })
      })

      it('translates into the interface language when the text is in another one', async () => {
        // Chinese selection, English UI ⇒ one request into English.
        const wrapper = mountBar({ quoteData: { ...QUOTE, text: '主分支上构建失败' } })

        await wrapper.findAll('.quote-bar-action')[TRANSLATE_INDEX].trigger('click')
        await flushPromises()

        expect(mockApiPost).toHaveBeenCalledTimes(1)
        expect(mockApiPost).toHaveBeenCalledWith('/api/ai/translate', {
          text: '主分支上构建失败',
          targetLang: 'en',
        }, expect.objectContaining({ timeoutMs: expect.any(Number) }))
        // The result lands in the bar itself, beside the words it came from.
        expect(wrapper.find('.qq-translation').exists()).toBe(true)
      })

      it('translates into every OTHER supported language when the text is already the UI language', async () => {
        // English selection in an English UI: translating into English would
        // hand the same words back, so it becomes one request per other language.
        const wrapper = mountBar({ quoteData: QUOTE })

        await wrapper.findAll('.quote-bar-action')[TRANSLATE_INDEX].trigger('click')
        await flushPromises()

        const targets = mockApiPost.mock.calls.map(
          (call: unknown[]) => (call[1] as { targetLang: string }).targetLang,
        )
        expect(targets.sort()).toEqual(['ja', 'ko', 'zh'])
        expect(targets).not.toContain('en')
        // One chip per language, so a reader can pick which one they meant.
        expect(wrapper.findAll('.qq-translation-lang')).toHaveLength(3)
        // Chips name languages in their own language — a native label is part
        // of the translation; the server's English name must not surface here.
        const chipTexts = wrapper.findAll('button.qq-translation-lang').map((el) => el.text())
        expect(chipTexts).toEqual(['简体中文', '日本語', '한국어'])
        expect(chipTexts.join(' ')).not.toMatch(/Simplified Chinese|Japanese|Korean/)
      })

      it('does not send an empty or absent selection', async () => {
        const wrapper = mountBar({ quoteData: { ...QUOTE, text: '' } })
        await wrapper.findAll('.quote-bar-action')[TRANSLATE_INDEX].trigger('click')
        await flushPromises()

        expect(mockApiPost).not.toHaveBeenCalled()
      })

      it('still translates when the language list cannot be read', async () => {
        // A failed list lookup must not break the feature: it falls back to the
        // interface language, which is the behaviour before this change.
        mockApiGet.mockRejectedValue(new Error('offline'))
        const wrapper = mountBar({ quoteData: { ...QUOTE, text: '主分支上构建失败' } })

        await wrapper.findAll('.quote-bar-action')[TRANSLATE_INDEX].trigger('click')
        await flushPromises()

        expect(mockApiPost).toHaveBeenCalledTimes(1)
        expect(mockApiPost).toHaveBeenCalledWith('/api/ai/translate', {
          text: '主分支上构建失败',
          targetLang: 'en',
        }, expect.objectContaining({ timeoutMs: expect.any(Number) }))
      })

      it('keeps the languages that succeeded when one of them fails', async () => {
        mockApiPost.mockImplementation((_url: string, body: { targetLang: string }) =>
          body.targetLang === 'zh'
            ? Promise.resolve({ translation: { text: '中文译文' } })
            : Promise.reject(new Error('429')))
        const wrapper = mountBar({ quoteData: QUOTE })

        await wrapper.findAll('.quote-bar-action')[TRANSLATE_INDEX].trigger('click')
        await flushPromises()

        // 3 targets (zh/ja/ko), one succeeded → one chip and that text; no failure toast.
        expect(wrapper.findAll('.qq-translation-lang')).toHaveLength(1)
        expect(wrapper.find('.qq-translation').text()).toContain('中文译文')
        expect(mockToastShow).not.toHaveBeenCalled()
      })

      it('tells the user when there is no target language to translate into', async () => {
        // Server offers only a language the text is already in: the targets
        // list is empty. Before this it returned silently after the button flash.
        mockApiGet.mockResolvedValue({ langs: [{ code: 'en', label: 'English' }] })
        const wrapper = mountBar({ quoteData: QUOTE, locale: 'en' })

        await wrapper.findAll('.quote-bar-action')[TRANSLATE_INDEX].trigger('click')
        await flushPromises()

        expect(mockApiPost).not.toHaveBeenCalled()
        expect(mockToastShow).toHaveBeenCalled()
      })

      it('shows the failure instead of an empty panel when the request fails', async () => {
        mockApiPost.mockRejectedValue(new Error('no summary model'))
        const wrapper = mountBar({ quoteData: { ...QUOTE, text: '主分支上构建失败' } })

        await wrapper.findAll('.quote-bar-action')[TRANSLATE_INDEX].trigger('click')
        await flushPromises()

        expect(mockToastShow).toHaveBeenCalled()
        expect(wrapper.find('.qq-translation').exists()).toBe(false)
      })

      it('shows a busy state while the model works', async () => {
        // The request takes seconds; without a visible sign the button just
        // looked disabled and the press read as "nothing happened".
        let resolve
        mockApiPost.mockReturnValue(new Promise((r) => { resolve = r }))
        const wrapper = mountBar({ quoteData: { ...QUOTE, text: '主分支上构建失败' } })

        await wrapper.findAll('.quote-bar-action')[TRANSLATE_INDEX].trigger('click')
        await wrapper.vm.$nextTick()

        const busy = wrapper.find('.qq-translation--busy')
        expect(busy.exists(), 'a translation in flight must be visible').toBe(true)
        expect(busy.find('.loading-indicator').exists()).toBe(true)
        expect(busy.text()).toContain('quoteBar.translating')
        const btn = wrapper.findAll('.quote-bar-action')[TRANSLATE_INDEX]
        expect(btn.attributes('disabled')).toBeDefined()
        expect(btn.attributes('aria-busy')).toBe('true')

        resolve({ translation: { text: '译文' } })
        await flushPromises()

        expect(wrapper.find('.qq-translation--busy').exists()).toBe(false)
        expect(wrapper.find('.qq-translation').exists()).toBe(true)
      })

      it('pins the bar while translating so the selection stays alive', async () => {
        mockApiPost.mockReset()
        let resolve
        mockApiPost.mockReturnValue(new Promise((r) => { resolve = r }))
        const wrapper = mountBar({ quoteData: { ...QUOTE, text: '主分支上构建失败' } })
        const pinsBefore = (wrapper.emitted('pin') || []).length

        await wrapper.findAll('.quote-bar-action')[TRANSLATE_INDEX].trigger('click')
        await wrapper.vm.$nextTick()
        expect((wrapper.emitted('pin') || []).length).toBe(pinsBefore + 1)

        resolve({ translation: { text: '译文' } })
        await flushPromises()
      })

      it('keeps the bar open when a language chip is clicked', async () => {
        const wrapper = mountBar({ quoteData: QUOTE })
        await wrapper.findAll('.quote-bar-action')[TRANSLATE_INDEX].trigger('click')
        await flushPromises()

        const chips = wrapper.findAll('button.qq-translation-lang')
        expect(chips.length).toBeGreaterThan(1)

        const pinsBefore = (wrapper.emitted('pin') || []).length
        await chips[1].trigger('pointerdown')
        await chips[1].trigger('click')

        // Switching languages is still the same selection: nothing may close,
        // and the pressed chip must pin so the global selection handler cannot
        // hide the bar under the click.
        expect(wrapper.emitted('close')).toBeFalsy()
        expect((wrapper.emitted('pin') || []).length).toBe(pinsBefore + 1)
        expect(chips[1].classes()).toContain('is-active')
      })

      it('drops the result when the selection changes', async () => {
        const wrapper = mountBar({ quoteData: { ...QUOTE, text: '主分支上构建失败' } })

        await wrapper.findAll('.quote-bar-action')[TRANSLATE_INDEX].trigger('click')
        await flushPromises()
        expect(wrapper.find('.qq-translation').exists()).toBe(true)

        // A new selection must not keep showing the previous one's translation.
        await wrapper.setProps({ quoteData: { ...QUOTE, text: 'another sentence' } })
        await wrapper.vm.$nextTick()
        expect(wrapper.find('.qq-translation').exists()).toBe(false)
      })
    })
  })

  describe('floating anchor (issue #544)', () => {
    const ANCHOR = { top: 300, bottom: 320, left: 400, right: 600 }

    it('applies the floating position and anchored class when an anchor is given', () => {
      const wrapper = mountBar({ quoteData: QUOTE, anchor: ANCHOR })

      expect(wrapper.find('.quote-question-bar--anchored').exists()).toBe(true)
      const style = wrapper.find('.quote-question-bar').attributes('style') || ''
      expect(style).toContain('position: fixed')
      expect(style).toContain('left:')
    })

    it('keeps the pinned top position (no inline style, no anchored class) without an anchor', () => {
      // The fallback that preserves the old behaviour for terminal / CodeMirror
      // / OpenAPI-iframe selections, which have no measurable DOM selection.
      const wrapper = mountBar({ quoteData: QUOTE, anchor: null })

      expect(wrapper.find('.quote-question-bar--anchored').exists()).toBe(false)
      const style = wrapper.find('.quote-question-bar').attributes('style') || ''
      expect(style).not.toContain('position: fixed')
    })
  })

  /**
   * Soft keyboard. Fixed offsets come from the LAYOUT viewport, which a mobile
   * browser does not shrink for the keyboard — so the bar must be told how much
   * is hidden, or it stays behind the keyboard (the reported bug).
   */
  describe('soft keyboard keeps the bar in the visible viewport', () => {
    const ANCHOR = { top: 600, bottom: 620, left: 400, right: 600 }

    it('repositions the bar when the keyboard shrinks the visible viewport', async () => {
      // No keyboard: the selection sits low, so the bar goes ABOVE it.
      const wrapper = mountBar({ quoteData: QUOTE, anchor: ANCHOR })
      const before = wrapper.find('.quote-question-bar').attributes('style') || ''
      expect(before).toContain('bottom:')

      // Keyboard opens and hides the bottom 700px of the layout viewport — the
      // selection (and any bar above it) is now behind the keyboard. The visible
      // band is [0, 100].
      const { bottomInset } = useVisualViewportInset()
      installVisualViewport({ innerHeight: 800, height: 100 })
      window.dispatchEvent(new Event('resize'))
      await wrapper.vm.$nextTick()

      expect(bottomInset.value).toBe(700)
      const after = wrapper.find('.quote-question-bar').attributes('style') || ''
      // It must NOT still be anchored above the selection (that `bottom` value
      // was measured from the layout bottom and is behind the keyboard).
      expect(after).not.toContain('bottom:')
      // It is clamped inside the visible band: jsdom reports offsetHeight 0, so
      // the component uses its 32px fallback and the band is 100px tall — the
      // lowest legal top is therefore 100 - 32 = 68.
      expect(after).toContain('top: 68px')
    })

    it('pins the bar to the visible bottom when it is taller than the visible band', async () => {
      // A tall expanded panel: give the component a real height by stubbing
      // offsetHeight, since jsdom reports 0 for every element.
      const wrapper = mountBar({ quoteData: QUOTE, anchor: ANCHOR, composerMode: true })
      Object.defineProperty(wrapper.find('.quote-question-bar').element, 'offsetHeight', {
        value: 260, configurable: true,
      })

      installVisualViewport({ innerHeight: 800, height: 150 })
      window.dispatchEvent(new Event('resize'))
      await wrapper.vm.$nextTick()
      // Force a re-measure now that the height is stubbable.
      await wrapper.setProps({ visible: true })

      const after = wrapper.find('.quote-question-bar').attributes('style') || ''
      // Band is 150px, the panel is 260px: pin to the visible bottom (== inset)
      // so the input row — the panel's LAST child — sits just above the keyboard.
      expect(after).toContain('bottom: 650px')
    })

    /**
     * The textarea auto-grows as the user types, so the bar's height changes
     * without any reactive prop changing. The clamp's fit decision reads that
     * height, so a stale value would let the input row cross into the keyboard.
     * A watcher cannot cover this (the growth is a DOM style write), which is
     * why a ResizeObserver exists — pinned here so removing it fails.
     */
    it('re-measures when the bar itself resizes (textarea grew)', async () => {
      // Capture the observer so the test can fire it, since the jsdom polyfill
      // in test-setup.ts is a no-op.
      const observers: Array<{ cb: () => void }> = []
      const Original = globalThis.ResizeObserver
      globalThis.ResizeObserver = class {
        cb: () => void
        constructor(cb: () => void) { this.cb = cb; observers.push(this) }
        observe() {}
        unobserve() {}
        disconnect() {}
      } as unknown as typeof globalThis.ResizeObserver

      try {
        const wrapper = mountBar({ quoteData: QUOTE, anchor: ANCHOR, composerMode: true })
        await wrapper.vm.$nextTick()
        expect(observers.length).toBeGreaterThan(0)

        // The user types → the textarea grows → the bar is 400px tall, taller
        // than the 300px visible band (inset 500), so it must pin to the
        // visible bottom. Before the observer fires, the component still holds
        // the old (32px fallback) height and would place it differently.
        installVisualViewport({ innerHeight: 800, height: 300 })
        window.dispatchEvent(new Event('resize'))
        Object.defineProperty(wrapper.find('.quote-question-bar').element, 'offsetHeight', {
          value: 400, configurable: true,
        })
        observers.forEach((o) => o.cb())
        await wrapper.vm.$nextTick()

        const style = wrapper.find('.quote-question-bar').attributes('style') || ''
        expect(style).toContain('bottom: 500px')

        wrapper.unmount()
      } finally {
        globalThis.ResizeObserver = Original
      }
    })

    it('leaves the position untouched when there is no keyboard', async () => {
      const wrapper = mountBar({ quoteData: QUOTE, anchor: ANCHOR })
      const before = wrapper.find('.quote-question-bar').attributes('style') || ''

      window.dispatchEvent(new Event('resize'))
      await wrapper.vm.$nextTick()

      const after = wrapper.find('.quote-question-bar').attributes('style') || ''
      expect(after).toBe(before)
    })

    /**
     * Android (adjustResize) shrinks the LAYOUT viewport, so the inset correctly
     * stays 0 — but the bar is still positioned against `window.innerHeight`,
     * which `getZoomedViewport()` reads non-reactively. Without a version counter
     * the computed would not re-run and a `bottom`-anchored bar would keep an
     * offset from the old, taller viewport, drifting off the top of the screen
     * when the keyboard opens. This is the user's reported case ("视口布局会变").
     */
    it('recomputes under Android adjustResize (layout height shrinks, inset stays 0)', async () => {
      // No keyboard yet: viewport 800 tall, selection at 600 → bar goes above.
      const wrapper = mountBar({ quoteData: QUOTE, anchor: ANCHOR })
      const before = wrapper.find('.quote-question-bar').attributes('style') || ''
      expect(before).toContain('bottom: 208px') // 800 - 600 + 8

      // adjustResize: the LAYOUT viewport shrinks and the visual one follows, so
      // bottomInset stays 0. Only innerHeight moved.
      installVisualViewport({ innerHeight: 400, height: 400 })
      window.dispatchEvent(new Event('resize'))
      await wrapper.vm.$nextTick()

      const after = wrapper.find('.quote-question-bar').attributes('style') || ''
      // Recomputed against the NEW viewport height: 400 - 600 + 8 would be
      // negative, so the selection is now below the visible band and the bar is
      // clamped instead of keeping the stale 208px.
      expect(after).not.toBe(before)
      expect(after).not.toContain('bottom: 208px')
    })
  })
})

describe('QuoteQuestionBar — element inspect mode', () => {
  it('shows the identity line and adds a select-parent action', async () => {
    const wrapper = mountBar({
      quoteData: QUOTE,
      contextLabel: 'section.hero > h2.title · 640×48',
    })

    expect(wrapper.find('.qq-context').text()).toBe('section.hero > h2.title · 640×48')

    const actions = wrapper.findAll('.quote-bar-action')
    expect(actions).toHaveLength(5)
    expect(actions[4].text()).toBe('quoteBar.selectParent')

    await actions[4].trigger('click')
    expect(wrapper.emitted('select-parent')).toHaveLength(1)
    // Selecting a parent must not commit anything: the bar stays up.
    expect(wrapper.emitted('add')).toBeUndefined()
    expect(wrapper.emitted('send')).toBeUndefined()
  })

  it('keeps the base actions when there is no identity line', () => {
    const wrapper = mountBar({ quoteData: QUOTE })
    expect(wrapper.find('.qq-context').exists()).toBe(false)
    // copy / comment / quote / translate — no select-parent without a label.
    expect(wrapper.findAll('.quote-bar-action')).toHaveLength(4)
  })
})

describe('QuoteQuestionBar — hold to send to another conversation', () => {
  /**
   * A hold (long-press) ends in TWO events: the pointer release, then the click
   * the browser dispatches immediately afterwards. Only one of them may commit.
   *
   * The guard against the second is a one-shot latch, and the ONE thing it must
   * never do is stay armed: a latch nobody clears eats every later tap on 引用
   * with no feedback at all, which looks exactly like a dead button. The reset
   * therefore lives in a `finally` around the commit, so a throw, a skip or a
   * teardown cannot leave it behind.
   *
   * Event order matters in these tests and mirrors a real browser: the tail
   * click arrives BEFORE the deferred commit (it is dispatched synchronously
   * after the release; the commit is queued as a task).
   */
  beforeEach(() => {
    vi.useFakeTimers()
  })

  afterEach(() => {
    vi.useRealTimers()
  })

  /** The 引用 action: copy / comment / quote, in that order. */
  function quoteAction(wrapper: ReturnType<typeof mountBar>) {
    return wrapper.findAll('.quote-bar-action')[2]
  }

  /** Press and hold past the threshold, then release — without a tail click. */
  async function hold(btn: ReturnType<typeof quoteAction>) {
    await btn.trigger('mousedown')
    await vi.advanceTimersByTimeAsync(600) // past HOLD_MS
    await btn.trigger('mouseup')
  }

  it('commits once on a hold, then swallows the click it causes', async () => {
    const wrapper = mountBar({ quoteData: QUOTE })
    const btn = quoteAction(wrapper)

    await hold(btn)
    // The click the browser fires right after the release belongs to the same
    // gesture and must not commit a second time.
    await btn.trigger('click')
    await vi.advanceTimersByTimeAsync(0) // let the deferred commit run

    expect(wrapper.emitted('add')).toHaveLength(1)
    // pickTarget → the session picker, i.e. "another conversation".
    expect(wrapper.emitted('add')[0][1]).toEqual({ pickTarget: true })
  })

  it('clears the latch even when no tail click ever arrived', async () => {
    // A touch hold calls preventDefault, which cancels the synthetic click. The
    // latch is still armed at that point, and if the commit path does not clear
    // it the user's NEXT tap is swallowed silently — the dead-button symptom.
    const wrapper = mountBar({ quoteData: QUOTE })
    const btn = quoteAction(wrapper)

    await hold(btn)
    await vi.advanceTimersByTimeAsync(0) // commit runs, latch cleared here

    expect(wrapper.emitted('add')).toHaveLength(1)

    await btn.trigger('click')
    expect(wrapper.emitted('add')).toHaveLength(2)
    // A plain tap goes to the active conversation, not the picker.
    expect(wrapper.emitted('add')[1][1]).toEqual({ pickTarget: false })
  })

  it('swallows at most ONE click per hold', async () => {
    const wrapper = mountBar({ quoteData: QUOTE })
    const btn = quoteAction(wrapper)

    await hold(btn)
    await btn.trigger('click') // the hold's tail — swallowed
    await vi.advanceTimersByTimeAsync(0)

    await btn.trigger('click') // a fresh tap — must commit
    expect(wrapper.emitted('add')).toHaveLength(2)
  })

  it('treats a short tap as a plain commit, not a hold', async () => {
    const wrapper = mountBar({ quoteData: QUOTE })
    const btn = quoteAction(wrapper)

    await btn.trigger('mousedown')
    await vi.advanceTimersByTimeAsync(100) // below HOLD_MS
    await btn.trigger('mouseup')
    await btn.trigger('click')

    expect(wrapper.emitted('add')).toHaveLength(1)
    expect(wrapper.emitted('add')[0][1]).toEqual({ pickTarget: false })
  })
})

describe('QuoteQuestionBar — auto-expand / selection-loss / keyboard guards', () => {
  it('pins on pointerdown so selection loss on click does not hide the bar', async () => {
    const wrapper = mountBar({ quoteData: QUOTE })
    await flushPromises()
    await wrapper.find('.quote-bar-toolbar').trigger('pointerdown')
    expect(wrapper.emitted('pin')).toBeTruthy()
  })

  it('stays collapsed (no auto-expand, no pin) when the bar becomes visible', async () => {
    const wrapper = mountBar({ quoteData: QUOTE, visible: false })
    await wrapper.setProps({ visible: true })
    await flushPromises()
    expect((wrapper.vm as any).expanded).toBe(false)
    expect(wrapper.emitted('pin')).toBeFalsy()
    expect(wrapper.find('.quote-bar-toolbar').exists()).toBe(true)
    expect(wrapper.find('.qq-textarea').exists()).toBe(false)
  })

  it('does not focus the input while collapsed', async () => {
    const wrapper = mountBar({ quoteData: QUOTE })
    await flushPromises()
    expect((wrapper.vm as any).expanded).toBe(false)
    expect(document.activeElement?.classList.contains('qq-textarea')).toBe(false)
  })

  it('emits close on Escape only while visible', async () => {
    const wrapper = mountBar({ quoteData: QUOTE })
    document.dispatchEvent(new KeyboardEvent('keydown', { key: 'Escape', bubbles: true, cancelable: true }))
    expect(wrapper.emitted('close')).toBeTruthy()

    const hidden = mountBar({ quoteData: QUOTE, visible: false })
    document.dispatchEvent(new KeyboardEvent('keydown', { key: 'Escape', bubbles: true, cancelable: true }))
    expect(hidden.emitted('close')).toBeFalsy()
  })

  it('does not emit close on other keys', async () => {
    const wrapper = mountBar({ quoteData: QUOTE })
    document.dispatchEvent(new KeyboardEvent('keydown', { key: 'a', bubbles: true, cancelable: true }))
    expect(wrapper.emitted('close')).toBeFalsy()
  })

  it('expands the collapsed bar on Enter while focus is on the page body', async () => {
    // A previous test may have left a bar listening on `document`; unmount it
    // so the key event under test is handled by THIS wrapper's bar.
    for (const w of liveWrappers.splice(0)) {
      try { w.unmount() } catch { /* already unmounted */ }
    }
    const wrapper = mountBar({ quoteData: QUOTE })
    await flushPromises()
    const vm = wrapper.vm as any
    expect(vm.expanded).toBe(false)
    document.body.dispatchEvent(new KeyboardEvent('keydown', { key: 'Enter', bubbles: true, cancelable: true }))
    await flushPromises()
    expect(vm.expanded).toBe(true)
  })

  it('ignores Enter while focus is in an editable field', async () => {
    const wrapper = mountBar({ quoteData: QUOTE })
    const vm = wrapper.vm as any
    const ta = document.createElement('textarea')
    document.body.appendChild(ta)
    ta.dispatchEvent(new KeyboardEvent('keydown', { key: 'Enter', bubbles: true, cancelable: true }))
    await flushPromises()
    expect(vm.expanded).toBe(false)
    ta.remove()
  })

  it('expands on Enter from a READ-ONLY contenteditable region (CodeMirror browse)', async () => {
    const wrapper = mountBar({ quoteData: QUOTE })
    const vm = wrapper.vm as any
    await nextTick()
    const cm = document.createElement('div')
    cm.className = 'cm-content'
    cm.setAttribute('contenteditable', 'true')
    cm.setAttribute('aria-readonly', 'true')
    Object.defineProperty(cm, 'isContentEditable', { value: true })
    const line = document.createElement('div')
    line.className = 'cm-line'
    Object.defineProperty(line, 'isContentEditable', { value: true })
    cm.appendChild(line)
    document.body.appendChild(cm)
    try {
      line.dispatchEvent(new KeyboardEvent('keydown', { key: 'Enter', bubbles: true, cancelable: true }))
      expect(vm.expanded).toBe(true)
    } finally {
      cm.remove()
    }
  })

  it('still ignores Enter in a genuinely editable contenteditable field', async () => {
    const wrapper = mountBar({ quoteData: QUOTE })
    const vm = wrapper.vm as any
    const editable = document.createElement('div')
    editable.setAttribute('contenteditable', 'true')
    Object.defineProperty(editable, 'isContentEditable', { value: true })
    document.body.appendChild(editable)
    editable.dispatchEvent(new KeyboardEvent('keydown', { key: 'Enter', bubbles: true, cancelable: true }))
    await flushPromises()
    expect(vm.expanded).toBe(false)
    editable.remove()
  })

  it('does not re-expand (or send) on Enter once already expanded', async () => {
    const wrapper = mountBar({ quoteData: QUOTE })
    const vm = wrapper.vm as any
    await vm.expand()
    await flushPromises()
    document.body.dispatchEvent(new KeyboardEvent('keydown', { key: 'Enter', bubbles: true, cancelable: true }))
    await flushPromises()
    expect(vm.expanded).toBe(true)
    expect(wrapper.emitted('send')).toBeFalsy()
  })
})
