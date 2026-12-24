import { describe, expect, it, vi } from 'vitest'
import { apiDelete, apiGet, apiPost, apiPut } from '@/utils/api'
import {
  controlGroup, createDelegateSession, deleteGroup, getDelegateSession, listGroups,
  openMemberSession, saveGroup, stopTask, updateMember, type GroupInput, type Member,
} from './api'

vi.mock('@/utils/api', () => ({ apiDelete: vi.fn(), apiGet: vi.fn(), apiPost: vi.fn(), apiPut: vi.fn() }))

describe('delegate requests', () => {
  const lead = { agentId: 'agent', model: '', thinkingEffort: '' }
  const member: Member = { ...lead, id: 'worker', name: 'Dev', zone: 'execute', uses: [], brief: 'Build' }

  it('keeps group rules on the template and uses the group id for edits and deletion', async () => {
    const group: GroupInput = { lead, name: 'Team', members: [member], leadApproves: false, rules: 'Verify separately' }
    vi.mocked(apiGet).mockResolvedValueOnce({ groups: [group] })
    expect(await listGroups()).toEqual([group])
    expect(apiGet).toHaveBeenCalledWith('/api/delegate/groups')
    await saveGroup('', group)
    expect(apiPost).toHaveBeenLastCalledWith('/api/delegate/groups', group)
    await saveGroup('a/b', group)
    expect(apiPut).toHaveBeenLastCalledWith('/api/delegate/groups/a%2Fb', group)
    await createDelegateSession('a/b')
    expect(apiPost).toHaveBeenLastCalledWith('/api/delegate/sessions', { groupId: 'a/b' })
    await deleteGroup('a/b')
    expect(apiDelete).toHaveBeenCalledWith('/api/delegate/groups/a%2Fb')
  })

  it('scopes member settings and navigation to the lead, and forwards cancellation', async () => {
    const { signal } = new AbortController()
    await getDelegateSession('lead/1', signal)
    expect(apiGet).toHaveBeenLastCalledWith('/api/delegate/sessions/lead%2F1', { signal })
    await openMemberSession('lead/1', member.id)
    expect(apiPost).toHaveBeenLastCalledWith('/api/delegate/sessions/lead%2F1/member', { id: member.id })
    await updateMember('lead/1', member)
    expect(apiPut).toHaveBeenLastCalledWith('/api/delegate/sessions/lead%2F1/member', member)
  })

  it('distinguishes group pause and resume from stopping one task', async () => {
    await controlGroup('lead/1', true)
    expect(apiPost).toHaveBeenLastCalledWith('/api/delegate/sessions/lead%2F1/pause', {})
    await controlGroup('lead/1', false)
    expect(apiPost).toHaveBeenLastCalledWith('/api/delegate/sessions/lead%2F1/resume', {})
    await stopTask('task?1')
    expect(apiPost).toHaveBeenLastCalledWith('/api/delegate/tasks/task%3F1/stop', {})
  })
})
