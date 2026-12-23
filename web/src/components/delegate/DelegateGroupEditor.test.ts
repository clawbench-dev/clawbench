import { describe, expect, it, vi } from 'vitest'
import { mount, flushPromises } from '@vue/test-utils'
import { ref } from 'vue'
import DelegateGroupEditor from './DelegateGroupEditor.vue'
import { saveGroup } from './api'

vi.mock('vue-i18n', async original => ({
  ...await original<typeof import('vue-i18n')>(),
  useI18n: () => ({ t: (key: string) => key }),
}))
vi.mock('@/components/common/BottomSheet.vue', () => ({
  default: { template: '<div><slot /><slot name="footer" /></div>' },
}))
vi.mock('@/composables/useAgents', () => ({
  useAgents: () => ({
    selectableAgents: ref([{ id: 'claude', name: 'Claude' }]),
    getAgentName: () => 'Claude',
    getAgentModels: () => [],
    getAgentThinkingEffortLevelsIncludingACP: () => [],
  }),
}))
vi.mock('@/composables/useDialog', () => ({ useDialog: () => ({ confirm: vi.fn() }) }))
vi.mock('./api', () => ({ saveGroup: vi.fn(), deleteGroup: vi.fn() }))

describe('DelegateGroupEditor', () => {
  it('assigns unique default names across zones and blocks invalid names and uses', async () => {
    const wrapper = mount(DelegateGroupEditor, {
      props: { group: null },
      global: { stubs: { DelegateAgentFields: true } },
    })
    await wrapper.find('.delegate-field input').setValue('Reviewers')
    const add = wrapper.findAll('.delegate-section button')
    await add[0].trigger('click')
    await add[1].trigger('click')
    const names = wrapper.findAll('.delegate-member-name input')
    expect(names.map(n => (n.element as HTMLInputElement).value)).toEqual(['Claude', 'Claude 2'])
    const save = wrapper.find('.fbtn-primary')
    expect(save.attributes('disabled')).toBeUndefined()
    for (const [value, key] of [['', 'nameRequired'], [' CLAUDE ', 'nameDuplicate'], ['x'.repeat(33), 'nameTooLong']]) {
      await names[1].setValue(value)
      expect(wrapper.text()).toContain(`delegate.${key}`)
      expect(save.attributes('disabled')).toBeDefined()
    }
    await names[1].setValue('Reviewer')
    const uses = wrapper.findAll('.delegate-uses input')
    expect(uses.every(u => (u.element as HTMLInputElement).checked)).toBe(true)
    await uses[0].setValue(false)
    await uses[1].setValue(false)
    expect(save.attributes('disabled')).toBeDefined()
    await uses[1].setValue(true)
    await save.trigger('click')
    await flushPromises()
    expect(saveGroup).toHaveBeenCalledWith('', expect.objectContaining({
      name: 'Reviewers', leadApproves: true, members: [
        expect.objectContaining({ name: 'Claude', zone: 'execute', uses: [] }),
        expect.objectContaining({ name: 'Reviewer', zone: 'readonly', uses: ['review'] }),
      ],
    }))
    expect(wrapper.emitted('changed')).toBeTruthy()
    wrapper.unmount()
  })
})
