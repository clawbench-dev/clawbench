import { describe, expect, it, vi } from 'vitest'
import { mount } from '@vue/test-utils'
import { defineComponent } from 'vue'

// The editor itself is CodeMirror; the preview is what this component adds, so
// stub the editor out and assert on the rendered request body.
vi.mock('@/components/task/TaskScriptEditor.vue', () => ({
  default: defineComponent({
    name: 'TaskScriptEditor',
    props: { modelValue: { type: String, default: '' } },
    template: '<div class="tse-stub">{{ modelValue }}</div>',
  }),
}))

vi.mock('vue-i18n', () => ({
  useI18n: () => ({ t: (key: string) => key }),
}))

import WebhookTemplateEditor from '../WebhookTemplateEditor.vue'

function mountEditor(props: Record<string, unknown>) {
  return mount(WebhookTemplateEditor, { props })
}

describe('WebhookTemplateEditor', () => {
  it('renders the default template when the body is empty', () => {
    const wrapper = mountEditor({ modelValue: '', format: 'json' })
    const preview = wrapper.find('.wt-preview-body').text()
    // The JSON default, with the sample values substituted.
    expect(preview).toContain('"title":"settings.items.webhookPreviewTitle"')
    expect(preview).toContain('"body":"settings.items.webhookPreviewBody"')
    // The editor shows the same default as real, editable content.
    expect(wrapper.find('.tse-stub').text()).toBe('{"title":"{{title}}","body":"{{body}}"}')
  })

  it('renders a custom template with JSON escaping', () => {
    const wrapper = mountEditor({
      modelValue: '{"text":"{{title}}"}',
      format: 'json',
    })
    expect(wrapper.find('.wt-preview-body').text()).toBe('{"text":"settings.items.webhookPreviewTitle"}')
  })

  it('shows the content type for the chosen format', () => {
    const wrapper = mountEditor({ modelValue: '', format: 'form' })
    expect(wrapper.find('.wt-preview-type').text()).toBe('application/x-www-form-urlencoded')
    expect(wrapper.find('.wt-preview-body').text()).toContain('title=settings.items.webhookPreviewTitle')
  })

  it('uses plain-text formatting for text', () => {
    const wrapper = mountEditor({ modelValue: '{{title}}|{{body}}', format: 'text' })
    expect(wrapper.find('.wt-preview-type').text()).toBe('text/plain; charset=utf-8')
    expect(wrapper.find('.wt-preview-body').text()).toBe(
      'settings.items.webhookPreviewTitle|settings.items.webhookPreviewBody',
    )
  })

  it('keeps an empty body following the format instead of pinning a default', async () => {
    const wrapper = mountEditor({ modelValue: '', format: 'json' })
    await wrapper.setProps({ format: 'text' })
    // Nothing is written back: the saved body stays "default".
    expect(wrapper.emitted('update:modelValue')).toBeUndefined()
    expect(wrapper.find('.tse-stub').text()).toBe('{{title}}\n\n{{body}}')
  })

  it('swaps the default template when it was never edited', async () => {
    const wrapper = mountEditor({
      modelValue: '{"title":"{{title}}","body":"{{body}}"}',
      format: 'json',
    })
    await wrapper.setProps({ format: 'text' })
    expect(wrapper.emitted('update:modelValue')?.at(-1)?.[0]).toBe('{{title}}\n\n{{body}}')
  })

  it('keeps a custom template when the format changes', async () => {
    const wrapper = mountEditor({ modelValue: '{"custom":"{{body}}"}', format: 'json' })
    await wrapper.setProps({ format: 'text' })
    expect(wrapper.emitted('update:modelValue')).toBeUndefined()
  })

  it('previews the URL for GET and warns when it has no placeholder', () => {
    const wrapper = mountEditor({
      modelValue: '',
      format: 'json',
      method: 'GET',
      url: 'https://example.com/hook?title={{title}}',
    })
    expect(wrapper.find('.wt-preview-type').text()).toBe('GET')
    expect(wrapper.find('.wt-preview-body').text()).toBe(
      'https://example.com/hook?title=settings.items.webhookPreviewTitle',
    )
    expect(wrapper.find('.wt-note').exists()).toBe(false)
  })

  it('shows the GET warning when the URL has no placeholder', () => {
    const wrapper = mountEditor({
      modelValue: '',
      format: 'json',
      method: 'GET',
      url: 'https://example.com/hook',
    })
    expect(wrapper.find('.wt-note').text()).toBe('settings.items.webhookGetNoPlaceholder')
  })

  it('colours the GET warning with a token that a theme actually declares', async () => {
    // Regression: the note asked for `--warning-color`, which no theme defines,
    // so it silently fell back to muted grey and the caveat read as plain help
    // text. jsdom has no CSS engine — assert on the SFC source instead, the way
    // the sibling *.css.test.ts guards do.
    const src = String((await import('../WebhookTemplateEditor.vue?raw')).default)
    const rule = /\.wt-note\s*\{[\s\S]*?\}/.exec(src)
    expect(rule, '.wt-note must have a rule').not.toBeNull()
    const body = rule![0].replace(/\/\*[\s\S]*?\*\//g, '')
    expect(body).not.toContain('--warning-color')
    expect(body).toContain('var(--color-orange)')
    // And the token it now uses really is declared.
    const variables = String((await import('../../../../css/variables.css?raw')).default)
    expect(variables).toMatch(/--color-orange:\s*#/)
  })

  it('exposes the placeholder names in the hint', () => {
    const wrapper = mountEditor({ modelValue: '', format: 'json' })
    const codes = wrapper.findAll('.wt-code').map((c) => c.text())
    expect(codes).toEqual(['{{title}}', '{{body}}'])
  })
})
