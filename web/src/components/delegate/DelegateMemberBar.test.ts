import { afterEach, describe, expect, it, vi } from 'vitest'
import { flushPromises, mount } from '@vue/test-utils'
import DelegateMemberBar from './DelegateMemberBar.vue'
import { updateMember, type MemberState, type SessionState } from './api'

const show = vi.fn()
vi.mock('vue-i18n', async original => ({
  ...await original<typeof import('vue-i18n')>(),
  useI18n: () => ({ t: (key: string) => key }),
}))
vi.mock('@/composables/useToast', () => ({ useToast: () => ({ show }) }))
vi.mock('@/composables/useAgents', () => ({
  useAgents: () => ({
    getAgentModels: () => [{ id: 'astro', name: 'Astro' }, { id: 'sol', name: 'Sol' }],
    getAgentDefaultModelName: () => 'Default',
  }),
}))
vi.mock('./api', () => ({ updateMember: vi.fn() }))

async function openBar() {
  const member: MemberState = {
    id: 'member', sessionId: 'worker', agentId: 'codex', name: 'Dev', zone: 'execute',
    uses: [], model: 'sol', thinkingEffort: 'high', modeId: 'code', brief: 'Current role',
    configOptions: { fast: 'false' }, autoApprove: true, status: 'running',
  }
  const group: SessionState = {
    delegate: true, groupName: 'Test', leadApproves: false, members: [member], tasks: [],
  }
  const wrapper = mount(DelegateMemberBar, {
    props: { sessionId: 'worker', parent: 'lead', group },
    global: { stubs: {
      BottomSheet: { template: '<section><slot /><slot name="footer" /></section>' },
      DelegateAgentFields: {
        props: ['config', 'fixedAgent'],
        template: `<button class="change" @click="config.model = 'astro'; config.configOptions.fast = 'true'">change</button>`,
      },
    } },
  })
  await flushPromises()
  return { wrapper, member, group }
}

describe('DelegateMemberBar', () => {
  afterEach(() => {
    vi.resetAllMocks()
  })

  it('edits the current snapshot during execution, with a separate draft for nested options', async () => {
    const { wrapper, member, group } = await openBar()
    expect(wrapper.get('.member-settings').text()).toContain('Sol')
    expect(wrapper.text()).toContain('fast delegate.off')
    await wrapper.get('.member-settings').trigger('click')
    await wrapper.get('.change').trigger('click')
    await wrapper.get('textarea').setValue('Review the patch')
    expect(member.configOptions?.fast).toBe('false')
    expect(member.brief).toBe('Current role')
    await wrapper.get('.fbtn-primary').trigger('click')
    await flushPromises()
    expect(updateMember).toHaveBeenCalledWith('lead', expect.objectContaining({
      model: 'astro', brief: 'Review the patch', configOptions: { fast: 'true' }, thinkingEffort: 'high',
    }))
    expect(wrapper.emitted('refresh')).toHaveLength(1)
    await wrapper.setProps({ group: { ...group, paused: true, members: [{ ...member, model: 'astro' }] } })
    expect(wrapper.get('.member-settings').text()).toContain('Astro')
    expect(wrapper.get('.paused').text()).toBe('delegate.status.paused')
    expect(wrapper.find('textarea').exists()).toBe(false)
    await wrapper.get('.member-bar > .fbtn').trigger('click')
    expect(wrapper.emitted('back')).toEqual([['lead']])
    wrapper.unmount()
  })

  it('keeps the draft on error and discards all changes on cancel', async () => {
    const { wrapper } = await openBar()
    vi.mocked(updateMember).mockRejectedValueOnce(new Error('Save failed'))
    await wrapper.get('.member-settings').trigger('click')
    await wrapper.get('.change').trigger('click')
    await wrapper.get('textarea').setValue('Edited')
    await wrapper.get('.fbtn-primary').trigger('click')
    await flushPromises()
    expect(show).toHaveBeenCalledWith('Save failed', { type: 'error' })
    expect(wrapper.get('textarea').element.value).toBe('Edited')
    await wrapper.get('section .fbtn:not(.fbtn-primary)').trigger('click')
    expect(wrapper.text()).toContain('Sol')
    expect(wrapper.text()).toContain('fast delegate.off')
    wrapper.unmount()
  })
})
