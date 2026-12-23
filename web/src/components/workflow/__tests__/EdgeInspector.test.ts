import { describe, expect, it, vi } from 'vitest'
import { mount } from '@vue/test-utils'
import EdgeInspector from '@/components/workflow/EdgeInspector.vue'

vi.mock('vue-i18n', async (importOriginal) => {
  const actual = await importOriginal<typeof import('vue-i18n')>()
  return { ...actual, useI18n: () => ({ t: (key: string) => key }) }
})

function makeEdge() {
  return {
    id: 'e1',
    from: 'a',
    to: 'b',
    when: 'success' as const,
    condition: { type: 'prompt' as const, prompt: '旧条件' },
    default: false,
    label: '',
    maxLoops: 3,
  }
}

function mountEdge(edge = makeEdge(), conditionSupported = true) {
  const wrapper = mount(EdgeInspector, {
    props: { edge, fromName: 'A', toName: 'B', isBackEdge: false, conditionSupported, readonly: false },
  })
  return { wrapper, edge }
}

describe('EdgeInspector', () => {
  it('always shows the condition prompt box when the source supports it', () => {
    const { wrapper } = mountEdge()
    const box = wrapper.find('textarea.wf-condition-prompt')
    expect(box.exists()).toBe(true)
    expect((box.element as HTMLTextAreaElement).value).toBe('旧条件')
    // 旧的「无 / 条件提示词」下拉已去掉
    expect(wrapper.findComponent({ name: 'MenuSelect' }).exists()).toBe(false)
    expect(wrapper.text()).not.toContain('workflow.edge.condNone')
  })

  it('writes condition prompt and label back onto the edge object and emits change', async () => {
    const { wrapper, edge } = mountEdge()
    await wrapper.find('textarea').setValue('检查发现需要修改时走这条')
    expect(edge.condition.prompt).toBe('检查发现需要修改时走这条')
    expect(edge.condition.type).toBe('prompt')
    expect(wrapper.emitted('change')?.length).toBeGreaterThan(0)

    await wrapper.find('input.wf-input').setValue('需要修改')
    expect(edge.label).toBe('需要修改')
  })

  it('treats an emptied box as no condition', async () => {
    const { wrapper, edge } = mountEdge()
    await wrapper.find('textarea').setValue('')
    expect(edge.condition.type).toBe('none')
    expect(edge.condition.prompt).toBe('')
    await wrapper.find('textarea').setValue('   ')
    expect(edge.condition.type).toBe('none')
  })

  it('hides the condition field entirely when the source does not support it', () => {
    const { wrapper } = mountEdge(undefined, false)
    expect(wrapper.find('textarea.wf-condition-prompt').exists()).toBe(false)
    expect(wrapper.text()).not.toContain('workflow.edge.condition')
  })

  it('renders the name field at the very top', () => {
    const { wrapper } = mountEdge()
    const firstField = wrapper.findAll('.wf-field')[0]
    expect(firstField.find('.wf-label').text()).toBe('workflow.edge.label')
    expect(firstField.find('input.wf-input').exists()).toBe(true)
  })
})
