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
    label: '',
    maxLoops: 3,
  }
}

function mountEdge(edge = makeEdge()) {
  const wrapper = mount(EdgeInspector, {
    props: { edge, fromName: 'A', toName: 'B', isBackEdge: false, readonly: false },
  })
  return { wrapper, edge }
}

describe('EdgeInspector', () => {
  it('shows the condition prompt box for a conditional edge', () => {
    const { wrapper } = mountEdge()
    const box = wrapper.find('textarea.wf-condition-prompt')
    expect(box.exists()).toBe(true)
    expect((box.element as HTMLTextAreaElement).value).toBe('旧条件')
    // 旧的「无 / 条件提示词」下拉已去掉
    expect(wrapper.findComponent({ name: 'MenuSelect' }).exists()).toBe(false)
    expect(wrapper.text()).not.toContain('workflow.edge.condNone')
  })

  it('hides the condition box while the edge is unconditional', () => {
    const edge = makeEdge()
    edge.condition = { type: 'none' as never, prompt: '' }
    const { wrapper } = mountEdge(edge)
    expect(wrapper.find('textarea.wf-condition-prompt').exists()).toBe(false)
  })

  it('turns the condition box on when the unconditional switch is turned off', async () => {
    const edge = makeEdge()
    edge.condition = { type: 'none' as never, prompt: '' }
    const { wrapper } = mountEdge(edge)
    const sw = wrapper.findComponent({ name: 'SwitchControl' })
    await sw.vm.$emit('update:modelValue', false)
    expect(edge.condition.type).toBe('prompt')
    expect(wrapper.find('textarea.wf-condition-prompt').exists()).toBe(true)
  })

  it('clears the prompt when the unconditional switch is turned on', async () => {
    const { wrapper, edge } = mountEdge()
    const sw = wrapper.findComponent({ name: 'SwitchControl' })
    await sw.vm.$emit('update:modelValue', true)
    expect(edge.condition.type).toBe('none')
    expect(edge.condition.prompt).toBe('')
    expect(wrapper.find('textarea.wf-condition-prompt').exists()).toBe(false)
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

  // 条件边里清空文本框仍是条件边（条件必填，留空时 check 会报「条件提示词不能为空」、流程跑不起来），不会悄悄变成无条件。
  it('keeps the edge conditional when the box is emptied', async () => {
    const { wrapper, edge } = mountEdge()
    await wrapper.find('textarea').setValue('')
    expect(edge.condition.type).toBe('prompt')
    expect(edge.condition.prompt).toBe('')
  })

  // 「无条件」的说明收进问号里：开关行上只剩文字 + 问号，不再有展开的小字。
  it('puts the unconditional explanation behind a question mark', () => {
    const { wrapper } = mountEdge()
    const row = wrapper.find('.wf-switch-row')
    expect(row.find('.wf-switch-label').text()).toBe('workflow.edge.unconditional')
    const help = row.find('.field-help')
    expect(help.exists()).toBe(true)
    expect(help.attributes('data-tip')).toBe('workflow.edge.unconditionalHint')
    expect(wrapper.findAll('p').map((x) => x.text())).not.toContain('workflow.edge.unconditionalHint')
    expect(wrapper.find('p').exists()).toBe(false)
  })

  it('renders the name field at the very top', () => {
    const { wrapper } = mountEdge()
    const firstField = wrapper.findAll('.wf-field')[0]
    expect(firstField.find('.wf-label').text()).toBe('workflow.edge.label')
    expect(firstField.find('input.wf-input').exists()).toBe(true)
  })
})
