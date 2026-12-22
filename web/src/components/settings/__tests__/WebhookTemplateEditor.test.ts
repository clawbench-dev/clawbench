import { describe, expect, it, vi } from 'vitest'
import { mount } from '@vue/test-utils'
import { defineComponent } from 'vue'

// The editor itself is CodeMirror; what this component adds is the preview and
// the placeholder docs, so stub the editor and assert on its bound content.
vi.mock('@/components/task/TaskScriptEditor.vue', () => ({
  default: defineComponent({
    name: 'TaskScriptEditor',
    props: {
      modelValue: { type: String, default: '' },
      language: { type: String, default: '' },
      disabled: { type: Boolean, default: false },
    },
    template: '<div class="tse-stub" :data-lang="language" :data-disabled="disabled">{{ modelValue }}</div>',
  }),
}))

vi.mock('vue-i18n', () => ({
  useI18n: () => ({ t: (key: string) => key }),
}))

import WebhookTemplateEditor from '../WebhookTemplateEditor.vue'

function mountEditor(props: Record<string, unknown>) {
  return mount(WebhookTemplateEditor, { props })
}

/** The second editor on the page is the read-only preview. */
function previewOf(wrapper: ReturnType<typeof mountEditor>) {
  return wrapper.findAll('.tse-stub')[1]
}

describe('WebhookTemplateEditor', () => {
  it('shows the default template as editable content', () => {
    const wrapper = mountEditor({ modelValue: '', format: 'json' })
    const editor = wrapper.findAll('.tse-stub')[0]
    expect(editor.text()).toBe('{"title":"{{title}}","body":"{{body}}"}')
    expect(editor.attributes('data-lang')).toBe('json')
  })

  it('pretty-prints the JSON preview so its structure is visible', () => {
    const wrapper = mountEditor({ modelValue: '', format: 'json' })
    const preview = previewOf(wrapper)
    const text = preview.text()
    expect(text).toContain('{\n  "title": "settings.items.webhookPreviewTitle",')
    expect(text).toContain('"body": "settings.items.webhookPreviewBody"')
    expect(preview.attributes('data-disabled')).toBe('true')
    expect(preview.attributes('data-lang')).toBe('json')
  })

  it('renders a custom template with JSON escaping', () => {
    const wrapper = mountEditor({ modelValue: '{"text":"{{title}}"}', format: 'json' })
    expect(previewOf(wrapper).text()).toBe('{\n  "text": "settings.items.webhookPreviewTitle"\n}')
  })

  it('shows the content type for the chosen format', () => {
    const wrapper = mountEditor({ modelValue: '', format: 'form' })
    expect(wrapper.find('.wt-preview-type').text()).toBe('application/x-www-form-urlencoded')
    expect(previewOf(wrapper).text()).toContain('title=settings.items.webhookPreviewTitle')
  })

  it('uses plain text and keeps real line breaks for text', () => {
    const wrapper = mountEditor({ modelValue: '{{title}}|{{body}}', format: 'text' })
    expect(wrapper.find('.wt-preview-type').text()).toBe('text/plain; charset=utf-8')
    expect(previewOf(wrapper).text()).toBe(
      'settings.items.webhookPreviewTitle|settings.items.webhookPreviewBody',
    )
    expect(previewOf(wrapper).attributes('data-lang')).toBe('plaintext')
  })

  it('keeps an empty body following the format instead of pinning a default', async () => {
    const wrapper = mountEditor({ modelValue: '', format: 'json' })
    await wrapper.setProps({ format: 'text' })
    expect(wrapper.emitted('update:modelValue')).toBeUndefined()
    expect(wrapper.findAll('.tse-stub')[0].text()).toBe('{{title}}\n\n{{body}}')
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

  it('lists every placeholder with its meaning', () => {
    const wrapper = mountEditor({ modelValue: '', format: 'json' })
    const names = wrapper.findAll('.wt-code').map((c) => c.text())
    expect(names).toEqual([
      '{{title}}', '{{body}}', '{{sms_summary}}', '{{project_name}}', '{{project_path}}',
    ])
    const descs = wrapper.findAll('.wt-ph-desc').map((d) => d.text())
    expect(descs).toEqual([
      'settings.items.webhookPhTitle',
      'settings.items.webhookPhBody',
      'settings.items.webhookPhSmsSummary',
      'settings.items.webhookPhProjectName',
      'settings.items.webhookPhProjectPath',
    ])
  })

  it('previews the URL for GET and warns when it has no placeholder', () => {
    const wrapper = mountEditor({
      modelValue: '',
      format: 'json',
      method: 'GET',
      url: 'https://example.com/hook?title={{title}}',
    })
    expect(wrapper.find('.wt-preview-type').text()).toBe('GET')
    expect(previewOf(wrapper).text()).toBe(
      'https://example.com/hook?title=settings.items.webhookPreviewTitle',
    )
    expect(wrapper.find('.wt-note').exists()).toBe(false)
  })

  it('previews an SMS summary without calling a model', () => {
    const wrapper = mountEditor({
      modelValue: '', method: 'GET', url: 'https://example.com/?s={{sms_summary}}',
    })
    expect(previewOf(wrapper).text()).toContain('s=settings.items.webhookPreviewSmsSummary')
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
})
