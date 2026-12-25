import { describe, expect, it, vi } from 'vitest'
import { mount, flushPromises } from '@vue/test-utils'
import { ref } from 'vue'
import DelegateBrief from './DelegateBrief.vue'
import DelegateGroupEditor from './DelegateGroupEditor.vue'
import { deleteGroup, saveGroup, type Group } from './api'
import MenuSelect from '@/components/common/MenuSelect.vue'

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
    getAgent: (id: string) => id === 'claude' ? { id, name: 'Claude', backend: 'cli' } : undefined,
    getAgentName: (id: string) => id === 'codex' ? 'Codex' : 'Claude',
    getAgentModels: () => [],
    getAgentDefaultModelName: () => 'Default model',
    getAgentThinkingEffortLevelsIncludingACP: () => [],
  }),
}))
const confirm = vi.fn()
vi.mock('@/composables/useDialog', () => ({ useDialog: () => ({ confirm }) }))
vi.mock('./api', () => ({ saveGroup: vi.fn(), deleteGroup: vi.fn() }))

function mountEditor(group: Group | null = null) {
  return mount(DelegateGroupEditor, {
    props: { group },
    global: { stubs: { DelegateAgentFields: true } },
  })
}

describe('DelegateGroupEditor', () => {
  it('resets agent-specific options and only renames members with generated names', async () => {
    const wrapper = mount(DelegateGroupEditor, {
      props: { group: null },
      global: { stubs: { AgentIcon: true, PopupMenu: true } },
    })
    await wrapper.get('.delegate-field input').setValue('Review')
    await wrapper.get('.delegate-section button').trigger('click')
    const member = wrapper.get('.delegate-member')
    const name = member.get('input')
    const picker = member.getComponent(MenuSelect)
    picker.vm.$emit('update:modelValue', 'codex')
    await flushPromises()
    expect(name.element.value).toBe('Codex')
    expect(member.get('agent-icon-stub').attributes('backend')).toBe('codex')
    await name.setValue('Verifier')
    picker.vm.$emit('update:modelValue', 'claude')
    await flushPromises()
    expect(name.element.value).toBe('Verifier')
    await wrapper.get('.fbtn-primary').trigger('click')
    expect(saveGroup).toHaveBeenLastCalledWith('', expect.objectContaining({
      members: [expect.objectContaining({ agentId: 'claude', modeId: '', configOptions: {}, autoApprove: true })],
    }))
    wrapper.unmount()
  })

  it('requires confirmation and allows retry after a failed group deletion', async () => {
    const wrapper = mountEditor({
      id: 'g1', name: 'Review', members: [], issues: [], createdAt: '', updatedAt: '',
      lead: { agentId: 'claude', model: '', thinkingEffort: '' }, leadApproves: false,
    })
    confirm.mockResolvedValueOnce(false).mockResolvedValue(true)
    vi.mocked(deleteGroup).mockRejectedValueOnce(new Error('In use')).mockResolvedValueOnce({ ok: true })
    const remove = wrapper.get('.delegate-delete')
    await remove.trigger('click')
    await flushPromises()
    expect(deleteGroup).not.toHaveBeenCalled()
    await remove.trigger('click')
    await flushPromises()
    expect(wrapper.text()).toContain('In use')
    expect(wrapper.emitted('changed')).toBeUndefined()
    await remove.trigger('click')
    await flushPromises()
    expect(deleteGroup).toHaveBeenLastCalledWith('g1')
    expect(wrapper.emitted('changed')).toHaveLength(1)
    wrapper.unmount()
  })

  it('pairs the full-width agent selector with a model button for the lead and both member zones', async () => {
    const wrapper = mount(DelegateGroupEditor, {
      props: { group: null },
      global: { stubs: { AgentIcon: true, PopupMenu: true } },
    })
    for (const add of wrapper.findAll('.delegate-section button')) await add.trigger('click')
    const rows = wrapper.findAll('.delegate-agent-fields')
    expect(rows).toHaveLength(3)
    for (const row of rows) {
      expect(row.get('button.menu-select.is-block').text()).toBe('Claude')
      expect(row.get('.delegate-model button.meeting-input').text()).toContain('Default model')
    }
    wrapper.unmount()
  })

  it('saves, restores and clears lead-only rules independently of member briefs', async () => {
    const wrapper = mountEditor()
    await wrapper.get('.delegate-field input').setValue('Checks')
    const field = wrapper.get('.delegate-editor > .delegate-field + .delegate-rules')
    expect(field.text()).toContain('delegate.rules')
    expect(field.element.nextElementSibling?.textContent).toBe('delegate.lead')
    const rules = field.get('textarea')
    expect(rules.element.value).toBe('')
    expect(rules.attributes('placeholder')).toBe('delegate.rulesPlaceholder')
    expect(rules.attributes('maxlength')).toBeUndefined()
    const policy = 'Use separate agents for implementation and verification.\nReport after verification.'
    await rules.setValue(policy)
    await wrapper.get('.delegate-section button').trigger('click')
    const brief = wrapper.get('.delegate-member').get('textarea')
    expect(brief.attributes('placeholder')).toBe('delegate.briefPlaceholder')
    expect(brief.element.value).toBe('')
    await brief.setValue('Verify the patch')
    await wrapper.get('.fbtn-primary').trigger('click')
    await flushPromises()
    const [id, saved] = vi.mocked(saveGroup).mock.calls.at(-1)!
    expect(id).toBe('')
    expect(saved.rules).toBe(policy)
    expect(saved.members[0].brief).toBe('Verify the patch')
    expect(saved.members[0]).not.toHaveProperty('rules')
    wrapper.unmount()

    const group = { ...saved, id: 'g', issues: [], createdAt: '', updatedAt: '' }
    const edit = mountEditor(group)
    const restored = edit.get('.delegate-rules').get('textarea')
    expect(restored.element.value).toBe(policy)
    await restored.setValue('')
    expect(group.rules).toBe(policy)
    await edit.get('.fbtn-primary').trigger('click')
    expect(saveGroup).toHaveBeenLastCalledWith('g', expect.objectContaining({
      rules: '', members: [expect.objectContaining({ brief: 'Verify the patch' })],
    }))
    edit.unmount()
  })

  it('measures the full brief including a final newline without resetting the live editor', async () => {
    const wrapper = mountEditor()
    await wrapper.get('.delegate-field input').setValue('Long brief')
    await wrapper.findAll('.delegate-section button')[0].trigger('click')
    const member = wrapper.get('.delegate-member')
    const brief = member.get('textarea')
    const measure = member.get('.brief-measure[aria-hidden="true"]')
    const long = 'Review the changes\n'.repeat(1000)
    await brief.setValue(long)
    expect(brief.attributes('maxlength')).toBeUndefined()
    expect(measure.element.textContent).toBe(`${long}\u200b`)

    const el = brief.element
    const middle = long.length / 2
    el.setRangeText('New ', middle, middle, 'end')
    el.scrollTop = 300
    await brief.trigger('input')
    expect(el.selectionStart).toBe(middle + 4)
    expect(el.scrollTop).toBe(300)
    expect(el.style.height).toBe('')
    await wrapper.get('.fbtn-primary').trigger('click')
    expect(saveGroup).toHaveBeenLastCalledWith('', expect.objectContaining({
      members: [expect.objectContaining({ brief: long.slice(0, middle) + 'New ' + long.slice(middle) })],
    }))
    await brief.setValue('Short')
    expect(measure.element.textContent).toBe('Short\u200b')
    wrapper.unmount()
  })

  it('uses the same sizing with the task label by default in a member session', async () => {
    const wrapper = mount(DelegateBrief)
    const brief = wrapper.get('textarea')
    expect(wrapper.text()).toContain('delegate.brief')
    expect(wrapper.text()).not.toContain('delegate.rules')
    expect(brief.attributes('placeholder')).toBe('delegate.briefPlaceholder')
    const long = 'Long note\n'.repeat(20)
    await brief.setValue(long)
    expect(wrapper.get('.brief-measure').element.textContent).toBe(`${long}\u200b`)
    expect(brief.element.style.height).toBe('')
    wrapper.unmount()
  })

  it('assigns unique default names across zones and blocks invalid names and uses', async () => {
    const wrapper = mountEditor()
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
      name: 'Reviewers', rules: '', leadApproves: false, summaryLimit: 300, members: [
        expect.objectContaining({ name: 'Claude', zone: 'execute', uses: [], autoApprove: true }),
        expect.objectContaining({ name: 'Reviewer', zone: 'readonly', uses: ['review'] }),
      ],
    }))
    expect(wrapper.emitted('changed')).toBeTruthy()
    wrapper.unmount()
  })
})
