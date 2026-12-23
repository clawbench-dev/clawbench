import { describe, expect, it, vi } from 'vitest'
import { mount } from '@vue/test-utils'
import DefaultableSelect from '@/components/workflow/DefaultableSelect.vue'

vi.mock('vue-i18n', async (importOriginal) => {
  const actual = await importOriginal<typeof import('vue-i18n')>()
  return { ...actual, useI18n: () => ({ t: (key: string) => key }) }
})

function mountSelect(modelValue = '') {
  return mount(DefaultableSelect, {
    props: {
      modelValue,
      options: [
        { value: 'high', label: '高' },
        { value: 'low', label: '低' },
      ],
      defaultLabel: '高',
    },
  })
}

describe('DefaultableSelect', () => {
  it('shows the actual agent default next to the 默认 tag when the field is unset', () => {
    const wrapper = mountSelect('')
    const trigger = wrapper.find('.wf-ds-trigger')
    expect(trigger.find('.wf-ds-tag').text()).toBe('workflow.node.defaultTag')
    // 光写「默认」看不出现在是什么值，所以默认值本身也要显示出来。
    expect(trigger.find('.menu-select-label').text()).toBe('高')
    // 标签放在值的后面（对齐以值为准）。
    const children = Array.from(trigger.element.children).map((c) => c.className)
    expect(children.indexOf('menu-select-label')).toBeLessThan(children.indexOf('wf-ds-tag'))
  })

  it('shows no 默认 tag when an explicit value is picked', () => {
    const wrapper = mountSelect('low')
    expect(wrapper.find('.wf-ds-trigger .wf-ds-tag').exists()).toBe(false)
    expect(wrapper.find('.menu-select-label').text()).toBe('低')
  })

  it('offers 默认 + the actual value as the first row and emits empty for it', async () => {
    const wrapper = mountSelect('low')
    await wrapper.find('.menu-select').trigger('click')
    await wrapper.vm.$nextTick()
    const first = document.body.querySelector('.menu-select-item') as HTMLElement
    expect(first.textContent).toContain('workflow.node.defaultTag')
    expect(first.textContent).toContain('高')
    first.click()
    expect(wrapper.emitted('update:modelValue')?.[0]).toEqual([''])
    wrapper.unmount()
  })

  it('shows the 默认 tag next to the placeholder when the agent has no default configured', () => {
    const wrapper = mount(DefaultableSelect, {
      props: { modelValue: '', options: [{ value: 'low', label: '低' }] },
    })
    // 空就是空：不把「默认」两个字当值显示，值的位置放占位符，标签照旧画出来。
    const trigger = wrapper.find('.wf-ds-trigger')
    expect(trigger.find('.wf-ds-tag').text()).toBe('workflow.node.defaultTag')
    expect(trigger.find('.menu-select-label').text()).toBe('—')
    const children = Array.from(trigger.element.children).map((c) => c.className)
    expect(children.indexOf('menu-select-label')).toBeLessThan(children.indexOf('wf-ds-tag'))
  })
})
