import { describe, expect, it, vi } from 'vitest'
import { mount, flushPromises } from '@vue/test-utils'
import DelegateGroupPicker from './DelegateGroupPicker.vue'
import { listGroups, type Group } from './api'

vi.mock('vue-i18n', () => ({ useI18n: () => ({ t: (key: string) => key }) }))
vi.mock('./DelegateGroupEditor.vue', () => ({
  default: { props: ['group'], template: '<div class="editor">{{ group.name }}</div>' },
}))
vi.mock('./api', () => ({ listGroups: vi.fn() }))

describe('DelegateGroupPicker', () => {
  it('blocks a group with issues but still allows editing it', async () => {
    const base = { lead: { agentId: 'agent', model: '', thinkingEffort: '' }, leadApproves: true, members: [], createdAt: '', updatedAt: '' }
    vi.mocked(listGroups).mockResolvedValue([
      { ...base, id: 'invalid', name: 'Unavailable', issues: ['Agent missing'] },
      { ...base, id: 'valid', name: 'Ready', issues: [] },
    ] satisfies Group[])
    const wrapper = mount(DelegateGroupPicker)
    await flushPromises()
    const [bad, good] = wrapper.findAll('.delegate-pick-row')
    expect(bad.text()).toContain('Agent missing')
    expect(bad.find('button.delegate-pick').attributes('disabled')).toBeDefined()
    await bad.find('button.delegate-pick').trigger('click')
    expect(wrapper.emitted('pick')).toBeUndefined()
    await bad.find('button.icon-btn').trigger('click')
    expect(wrapper.find('.editor').text()).toBe('Unavailable')
    await good.find('button.delegate-pick').trigger('click')
    expect(wrapper.emitted('pick')).toEqual([['valid']])
    wrapper.unmount()
  })
})
