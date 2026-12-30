import { describe, expect, it } from 'vitest'
import { mount } from '@vue/test-utils'
import { nextTick } from 'vue'
import { createI18n } from 'vue-i18n'
import en from '@/i18n/locales/en'
import CodePreviewToolbar from '@/components/file/CodePreviewToolbar.vue'

const i18n = createI18n({ legacy: false, locale: 'en', messages: { en } })

function mountToolbar() {
  return mount(CodePreviewToolbar, {
    props: {
      metaText: '120 lines',
      showTextTools: true,
      showRenderToggle: true,
      isRenderedView: false,
      isDirView: false,
      isImageTarget: false,
      tooLarge: false,
      isSearchOpen: false,
      isWordWrap: false,
      showLineNumbers: true,
      copied: false,
      isPathCopied: false,
      onRowPointerDown: () => {},
      showTooltip: () => {},
      hideTooltip: () => {},
    },
    global: { plugins: [i18n] },
  })
}

describe('CodePreviewToolbar tool buttons', () => {
  it('runs the tools in one bar', async () => {
    const wrapper = mountToolbar()
    await nextTick()
    const row = wrapper.find('.code-preview-meta-bar')
    expect(row.classes()).toContain('ab')
    // No visible labels anywhere: the bars are icon-only now.
    expect(row.findAll('.action-label, .copy-btn-label').length).toBe(0)
  })

  it('shows the text encoding picker with the detected charset', async () => {
    const wrapper = mount(CodePreviewToolbar, {
      props: {
        metaText: '120 lines',
        showTextTools: true,
        isRenderedView: false,
        encoding: 'auto',
        detectedEncoding: 'GBK',
        isWordWrap: true,
        showLineNumbers: true,
        onRowPointerDown: () => {},
      },
      global: { plugins: [i18n] },
    })
    await nextTick()
    expect(wrapper.find('.file-encoding-label').text()).toBe('GBK')
  })

  it('hides the encoding picker for non-text views', async () => {
    const wrapper = mount(CodePreviewToolbar, {
      props: {
        metaText: '120 lines',
        showTextTools: false,
        isRenderedView: false,
        onRowPointerDown: () => {},
      },
      global: { plugins: [i18n] },
    })
    await nextTick()
    expect(wrapper.find('.file-encoding-select').exists()).toBe(false)
  })

  it('emits set-encoding when an encoding is picked', async () => {
    const wrapper = mount(CodePreviewToolbar, {
      props: {
        metaText: '120 lines',
        showTextTools: true,
        isRenderedView: false,
        encoding: 'auto',
        detectedEncoding: 'UTF-8',
        isWordWrap: true,
        showLineNumbers: true,
        onRowPointerDown: () => {},
      },
      global: { plugins: [i18n] },
    })
    await nextTick()
    const select = wrapper.findComponent({ name: 'FileEncodingSelect' })
    select.vm.$emit('change', 'GBK')
    await nextTick()
    expect(wrapper.emitted('set-encoding')?.[0]?.[0]).toBe('GBK')
  })

  it('folds into the "more" menu instead of scrolling sideways', async () => {
    const wrapper = mountToolbar()
    await nextTick()
    // The row is menu mode: overflow folds into the more menu, not a scroll row.
    expect(wrapper.find('.code-preview-meta').classes()).not.toContain('ab--scroll')
    // No permanent menu entries are enabled in this fixture, so the trigger is
    // not forced — it only appears when something can fold or a permanent
    // entry exists.
    expect(wrapper.find('[data-ab-more]').exists()).toBe(false)
  })

  it('keeps the "more" trigger for permanent menu entries', async () => {
    const wrapper = mount(CodePreviewToolbar, {
      props: {
        metaText: '120 lines',
        showTextTools: true,
        isRenderedView: false,
        showFileHistory: true,
        showExportHtml: true,
        showOpenAsText: true,
        showSetAsBackground: true,
        onRowPointerDown: () => {},
      },
      global: { plugins: [i18n] },
    })
    await nextTick()
    expect(wrapper.find('[data-ab-more]').exists()).toBe(true)
  })

  it('promotes the file actions: download / favorite / share / mail / details', async () => {
    const wrapper = mount(CodePreviewToolbar, {
      props: {
        metaText: '120 lines',
        showTextTools: true,
        isRenderedView: false,
        isFavorited: false,
        mailEnabled: true,
        shareAllowed: true,
        isShared: false,
        onRowPointerDown: () => {},
      },
      global: { plugins: [i18n] },
    })
    await nextTick()
    const titles = wrapper.findAll('.code-preview-meta .code-preview-btn')
      .map(b => b.attributes('title') || b.attributes('aria-label') || '')
    expect(titles).toContain('Download')
    expect(titles).toContain('Send by email')
    expect(titles).toContain('Share link')
    expect(titles).toContain('Details')
    expect(titles.some(t => /favorite/i.test(t))).toBe(true)

    const byTitle = (t: string) => wrapper.findAll('.code-preview-meta .code-preview-btn')
      .find(b => (b.attributes('title') || b.attributes('aria-label') || '') === t)!
    await byTitle('Download').trigger('click')
    await byTitle('Send by email').trigger('click')
    await byTitle('Share link').trigger('click')
    await byTitle('Details').trigger('click')
    await wrapper.findAll('.code-preview-meta .code-preview-btn')
      .find(b => /favorite/i.test(b.attributes('title') || ''))!.trigger('click')
    expect(wrapper.emitted('download')).toBeTruthy()
    expect(wrapper.emitted('send-by-mail')).toBeTruthy()
    expect(wrapper.emitted('share-link')).toBeTruthy()
    expect(wrapper.emitted('details')).toBeTruthy()
    expect(wrapper.emitted('toggle-favorite')).toBeTruthy()
  })

  it('hides the gated file actions when their feature switch is off', async () => {
    const wrapper = mount(CodePreviewToolbar, {
      props: {
        metaText: '120 lines',
        showTextTools: true,
        isRenderedView: false,
        mailEnabled: false,
        shareAllowed: false,
        onRowPointerDown: () => {},
      },
      global: { plugins: [i18n] },
    })
    await nextTick()
    const titles = wrapper.findAll('.code-preview-meta .code-preview-btn')
      .map(b => b.attributes('title') || b.attributes('aria-label') || '')
    expect(titles).not.toContain('Send by email')
    expect(titles).not.toContain('Share link')
  })

  it('marks the favorite button active when the target is bookmarked', async () => {
    const wrapper = mount(CodePreviewToolbar, {
      props: {
        metaText: '120 lines',
        showTextTools: true,
        isRenderedView: false,
        isFavorited: true,
        onRowPointerDown: () => {},
      },
      global: { plugins: [i18n] },
    })
    await nextTick()
    const fav = wrapper.findAll('.code-preview-meta .code-preview-btn')
      .find(b => /favorite/i.test(b.attributes('title') || ''))!
    expect(fav.classes()).toContain('active')
    expect(fav.attributes('aria-pressed')).toBe('true')
  })

  it('names every tool through a tooltip', async () => {
    // The icon is all there is, so every tool needs a title — that is what the
    // user reads on hover AND what ActionBar copies into the "more" menu. A
    // button without one is an unreadable row in both places.
    const wrapper = mountToolbar()
    await nextTick()

    const buttons = wrapper.findAll('.code-preview-meta .code-preview-btn')
    expect(buttons.length).toBeGreaterThan(5)
    for (const b of buttons) {
      const name = b.attributes('title') || b.attributes('aria-label') || ''
      expect(name, `unnamed tool: ${b.html().slice(0, 60)}`).toBeTruthy()
      expect(
        b.find('.action-label').exists() || b.find('.copy-btn-label').exists(),
        `this tool still carries a visible label: ${name}`,
      ).toBe(false)
    }
  })
})
