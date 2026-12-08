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
    const row = wrapper.find('.code-preview-meta')
    expect(row.classes()).toContain('ab')
    // No visible labels anywhere: the bars are icon-only now.
    expect(row.findAll('.action-label, .copy-btn-label').length).toBe(0)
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
