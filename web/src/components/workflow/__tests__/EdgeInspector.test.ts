import { describe, expect, it, vi } from 'vitest'
import { mount } from '@vue/test-utils'
import EdgeInspector from '@/components/workflow/EdgeInspector.vue'
import MenuSelect from '@/components/common/MenuSelect.vue'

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

function mountEdge(edge = makeEdge()) {
  const wrapper = mount(EdgeInspector, {
    props: { edge, fromName: 'A', toName: 'B', isBackEdge: false, readonly: false },
  })
  return { wrapper, edge }
}

describe('EdgeInspector', () => {
  it('writes condition prompt and label back onto the edge object and emits change', async () => {
    const { wrapper, edge } = mountEdge()
    await wrapper.find('textarea').setValue('检查发现需要修改时走这条')
    expect(edge.condition.prompt).toBe('检查发现需要修改时走这条')
    expect(wrapper.emitted('change')?.length).toBeGreaterThan(0)

    await wrapper.find('input.wf-input').setValue('需要修改')
    expect(edge.label).toBe('需要修改')
  })

  it('clears prompt when condition switches to none and emits change', async () => {
    const { wrapper, edge } = mountEdge()
    const condSelect = wrapper.findAllComponents(MenuSelect)[0]
    await condSelect.vm.$emit('update:modelValue', 'none')
    expect(edge.condition.type).toBe('none')
    expect(edge.condition.prompt).toBe('')
    expect(wrapper.find('textarea').exists()).toBe(false)
    expect(wrapper.emitted('change')?.length).toBeGreaterThan(0)
  })

  it('renders the name field at the very top', () => {
    const { wrapper } = mountEdge()
    const firstField = wrapper.findAll('.wf-field')[0]
    expect(firstField.find('.wf-label').text()).toBe('workflow.edge.label')
    expect(firstField.find('input.wf-input').exists()).toBe(true)
  })
})
