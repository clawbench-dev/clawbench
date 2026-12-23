import { describe, expect, it, vi } from 'vitest'
import { mount, flushPromises } from '@vue/test-utils'
import { defineComponent } from 'vue'
import CodeEditorModal from '@/components/common/CodeEditorModal.vue'

vi.mock('vue-i18n', async (importOriginal) => {
  const actual = await importOriginal<typeof import('vue-i18n')>()
  return { ...actual, useI18n: () => ({ t: (key: string) => key }) }
})

// BottomSheet teleports + animates; the dialog's contract is the slot wiring
// and the width tier it asks for.
vi.mock('@/components/common/BottomSheet.vue', () => ({
  default: defineComponent({
    name: 'BottomSheet',
    props: { open: Boolean, size: String, auto: Boolean, maximized: Boolean },
    emits: ['close'],
    template: '<div class="bs-stub" :data-open="String(open)" :data-size="size"><slot /><slot name="footer" /></div>',
  }),
}))

// 编辑器是真 CodeMirror，弹窗的契约只是「草稿 → 保存/取消」，所以把它桩掉。
vi.mock('@/components/task/TaskScriptEditor.vue', () => ({
  default: defineComponent({
    name: 'TaskScriptEditor',
    props: {
      modelValue: { type: String, default: '' },
      language: { type: String, default: '' },
      placeholder: { type: String, default: '' },
    },
    emits: ['update:modelValue'],
    template: '<div class="tse-stub" :data-lang="language">{{ modelValue }}</div>',
  }),
}))

function mountModal(props: Record<string, unknown> = {}) {
  return mount(CodeEditorModal, {
    props: { open: true, title: 'T', modelValue: 'echo hi', language: 'shell', ...props },
  })
}

describe('CodeEditorModal', () => {
  it('is a drawer (BottomSheet), wide tier so desktop still renders a modal card', async () => {
    const wrapper = mountModal()
    await flushPromises()
    const sheet = wrapper.findComponent({ name: 'BottomSheet' })
    expect(sheet.exists()).toBe(true)
    expect(sheet.props('open')).toBe(true)
    expect(sheet.props('size')).toBe('wide')
    expect(wrapper.find('.tse-stub').exists()).toBe(true)
  })

  it('shows the value in the shared code editor with the given language', async () => {
    const wrapper = mountModal({ language: 'python' })
    await flushPromises()
    const stub = wrapper.find('.tse-stub')
    expect(stub.text()).toBe('echo hi')
    expect(stub.attributes('data-lang')).toBe('python')
  })

  it('emits save with the edited draft and then close', async () => {
    const wrapper = mountModal()
    await flushPromises()
    await wrapper.findComponent({ name: 'TaskScriptEditor' }).vm.$emit('update:modelValue', 'echo changed')
    const buttons = wrapper.findAll('.fbtn')
    await buttons[1].trigger('click')
    expect(wrapper.emitted('save')?.[0]).toEqual(['echo changed'])
    expect(wrapper.emitted('close')).toBeTruthy()
  })

  it('leaves the saved value untouched when cancelled', async () => {
    const wrapper = mountModal()
    await flushPromises()
    await wrapper.findComponent({ name: 'TaskScriptEditor' }).vm.$emit('update:modelValue', 'echo changed')
    await wrapper.findAll('.fbtn')[0].trigger('click')
    expect(wrapper.emitted('save')).toBeFalsy()
    expect(wrapper.emitted('close')).toBeTruthy()
  })

  it('renders the below slot after the editor (variable list sits at the bottom)', async () => {
    const wrapper = mount(CodeEditorModal, {
      props: { open: true, title: 'T', modelValue: 'x', language: 'markdown' },
      slots: { below: '<div class="below-stub">vars</div>' },
    })
    await flushPromises()
    const body = wrapper.find('.cem-body')
    const kids = Array.from(body.element.children)
    const editorIdx = kids.findIndex((el) => el.classList.contains('tse-stub'))
    const belowIdx = kids.findIndex((el) => el.classList.contains('below-stub'))
    expect(editorIdx).toBeGreaterThanOrEqual(0)
    expect(belowIdx).toBeGreaterThan(editorIdx)
  })

  it('restarts from the external value on every open (a cancelled draft does not leak)', async () => {
    const wrapper = mountModal({ open: false })
    await wrapper.setProps({ open: true })
    await wrapper.findComponent({ name: 'TaskScriptEditor' }).vm.$emit('update:modelValue', 'draft')
    await wrapper.setProps({ open: false })
    await wrapper.setProps({ open: true })
    expect(wrapper.find('.tse-stub').text()).toBe('echo hi')
  })
})
