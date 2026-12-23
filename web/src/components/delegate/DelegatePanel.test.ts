import { describe, expect, it, vi } from 'vitest'
import { mount, flushPromises } from '@vue/test-utils'
import DelegatePanel from './DelegatePanel.vue'
import { stopTask, type MemberState, type SessionState, type TaskState } from './api'

vi.mock('vue-i18n', async original => ({
  ...await original<typeof import('vue-i18n')>(),
  useI18n: () => ({ t: (key: string) => key }),
}))
vi.mock('@/composables/useAgents', () => ({ useAgents: () => ({ getAgentName: () => 'Claude' }) }))
const { showToast } = vi.hoisted(() => ({ showToast: vi.fn() }))
vi.mock('@/composables/useToast', () => ({ useToast: () => ({ show: showToast }) }))
vi.mock('./api', async original => ({
  ...await original<typeof import('./api')>(),
  stopTask: vi.fn().mockResolvedValue({ ok: true }),
}))

describe('DelegatePanel', () => {
  it('shows approval and warning text, opens a member and stops the active task', async () => {
    const state: SessionState = {
      delegate: true, groupName: 'Team', leadApproves: true,
      members: [
        { id: 'a', name: 'Review', agentId: 'claude', status: 'waiting_approval', sessionId: 'member-session' },
        { id: 'b', name: 'Discuss', agentId: 'claude', status: 'idle', sessionId: '' },
      ] as MemberState[],
      tasks: [{ id: 'task', memberId: 'a', status: 'running', task: 'Review changes', warning: 'Read-only mode' }] as TaskState[],
    }
    const wrapper = mount(DelegatePanel, { props: { state } })
    expect(wrapper.text()).toContain('delegate.status.waiting_approval')
    await wrapper.find('.delegate-header').trigger('click')
    expect(wrapper.text()).toContain('Read-only mode')
    expect(wrapper.text()).toContain('Review changes')
    const rows = wrapper.findAll('.delegate-member')
    await rows[0].trigger('click')
    expect(wrapper.emitted('open')).toEqual([['member-session']])
    await rows[1].trigger('click')
    expect(showToast).toHaveBeenCalledWith('delegate.noTaskYet', { type: 'info' })
    await wrapper.find('button[title="delegate.stopTask"]').trigger('click')
    await flushPromises()
    expect(stopTask).toHaveBeenCalledWith('task')
    expect(wrapper.emitted('refresh')).toBeTruthy()
    wrapper.unmount()
  })
})
