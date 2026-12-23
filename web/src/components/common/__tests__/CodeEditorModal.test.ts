import { describe, expect, it, vi } from 'vitest'
import { mount, flushPromises } from '@vue/test-utils'
import { defineComponent } from 'vue'
import CodeEditorModal from '@/components/common/CodeEditorModal.vue'

vi.mock('vue-i18n', async (importOriginal) => {
  const actual = await importOriginal<typeof import('vue-i18n')>()
  return { ...actual, useI18n: () => ({ t: (key: string) => key }) }
})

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
    global: { stubs: { Teleport: true } },
  })
}

describe('CodeEditorModal', () => {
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

  it('restarts from the external value on every open (a cancelled draft does not leak)', async () => {
    const wrapper = mountModal({ open: false })
    await wrapper.setProps({ open: true })
    await wrapper.findComponent({ name: 'TaskScriptEditor' }).vm.$emit('update:modelValue', 'draft')
    await wrapper.setProps({ open: false })
    await wrapper.setProps({ open: true })
    expect(wrapper.find('.tse-stub').text()).toBe('echo hi')
  })
})
