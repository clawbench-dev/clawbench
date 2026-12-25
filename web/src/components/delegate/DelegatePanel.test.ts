import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest'
import { nextTick } from 'vue'
import { enableAutoUnmount, mount, flushPromises } from '@vue/test-utils'
import { RunningSweepDirective } from '@/directives/runningSweep'
import AgentIcon from '@/components/common/AgentIcon.vue'
import DelegateLight from './DelegateLight.vue'
import DelegatePanel from './DelegatePanel.vue'
import { controlGroup, manageWorker, openMemberSession, stopTask, type MemberState, type SessionState, type TaskState } from './api'

vi.mock('vue-i18n', async original => ({
  ...await original<typeof import('vue-i18n')>(),
  useI18n: () => ({ t: (key: string) => key }),
}))
vi.mock('@/composables/useAgents', () => ({
  useAgents: () => ({
    getAgent: (id: string) => id === 'reviewer'
      ? {
          name: 'Claude', backend: 'claude', avatar: '<svg/>', preferredModel: 'claude-sonnet',
          models: [{ id: 'claude-sonnet', name: 'Sonnet', default: true }],
        }
      : undefined,
  }),
}))
const { showToast } = vi.hoisted(() => ({ showToast: vi.fn() }))
vi.mock('@/composables/useToast', () => ({ useToast: () => ({ show: showToast }) }))
const confirm = vi.hoisted(() => vi.fn())
vi.mock('@/composables/useDialog', () => ({ useDialog: () => ({ confirm }) }))
vi.mock('./api', async original => ({
  ...await original<typeof import('./api')>(),
  controlGroup: vi.fn((_id: string, pause: boolean) => Promise.resolve({ paused: pause })),
  stopTask: vi.fn().mockResolvedValue({ ok: true }),
  manageWorker: vi.fn().mockResolvedValue({}),
  openMemberSession: vi.fn().mockResolvedValue({ sessionId: 'session-b' }),
}))

function member(id: string, status: MemberState['status'], overrides: Partial<MemberState> = {}): MemberState {
  return {
    id, name: id, agentId: 'reviewer', model: '', thinkingEffort: '', zone: 'readonly', uses: ['review'],
    brief: '', status, sessionId: `session-${id}`, ...overrides,
  }
}

function task(memberId: string, status: string, overrides: Partial<TaskState> = {}): TaskState {
  return {
    id: `task-${memberId}`, memberId, member: memberId, status, task: `Review ${memberId}`,
    batchId: 'batch', kind: 'review', result: '', error: '', warning: '',
    createdAt: '', startedAt: '', finishedAt: '', ...overrides,
  }
}

function snapshot(overrides: Partial<SessionState> = {}): SessionState {
  return {
    delegate: true, groupName: 'Team', leadApproves: true,
    members: [member('a', 'running')], tasks: [task('a', 'running')], ...overrides,
  }
}

function mountPanel(state = snapshot()) {
  return mount(DelegatePanel, {
    props: { state, leadId: 'lead/1' },
    global: { directives: { 'running-sweep': RunningSweepDirective } },
  })
}

enableAutoUnmount(afterEach)
beforeEach(() => { vi.clearAllMocks() })
afterEach(() => {
  vi.unstubAllGlobals()
  vi.restoreAllMocks()
})

describe('DelegatePanel', () => {
  it('counts only active sessions and requires explicit confirmation to purge an archive', async () => {
    const old = member('old', 'archived', { archived: true, dynamic: true, title: 'Old task' })
    const current = member('new', 'idle', { title: 'Index orders' })
    const wrapper = mountPanel(snapshot({ members: [old, current], tasks: [] }))
    await wrapper.get('.delegate-header').trigger('click')
    expect(wrapper.get('.delegate-count').text()).toBe('0/1')
    expect(wrapper.get('.delegate-summary').text()).toBe('Index orders')
    expect(wrapper.text()).not.toContain('Old task')
    await wrapper.get('.archive-toggle').trigger('click')
    expect(wrapper.text()).toContain('Old task')
    const remove = wrapper.get('[title="delegate.deleteSession"]')
    confirm.mockResolvedValueOnce(false).mockResolvedValueOnce(true)
    await remove.trigger('click')
    expect(manageWorker).not.toHaveBeenCalled()
    await remove.trigger('click')
    await flushPromises()
    expect(manageWorker).toHaveBeenCalledWith('lead/1', 'delete', old)
    expect(wrapper.emitted('refresh')).toHaveLength(1)
  })
  it('pins only running members, keeping group order within both sets and restoring it on pause or completion', async () => {
    const members = [
      member('a', 'queued'), member('b', 'running'), member('c', 'waiting_user'),
      member('d', 'idle'), member('e', 'running', { direct: true }), member('f', 'idle'),
    ]
    const state = snapshot({ members, tasks: [task('d', 'running'), task('b', 'running')] })
    const wrapper = mountPanel(state)
    await wrapper.get('.delegate-header').trigger('click')
    const order = () => wrapper.findAll('.delegate-identity strong').map(el => el.text())
    expect(order()).toEqual(['b', 'd', 'e', 'a', 'c', 'f'])
    expect(members.map(m => m.id)).toEqual(['a', 'b', 'c', 'd', 'e', 'f'])
    await wrapper.findAll('.delegate-member')[1].trigger('click')
    expect(wrapper.emitted('open')).toEqual([['session-d']])
    await wrapper.setProps({ state: { ...state, paused: true } })
    expect(order()).toEqual(['a', 'b', 'c', 'd', 'e', 'f'])
    await wrapper.setProps({ state: { ...state, tasks: [task('d', 'done')] } })
    expect(order()).toEqual(['b', 'e', 'a', 'c', 'd', 'f'])
    await wrapper.setProps({ state: snapshot({ members: members.map(m => member(m.id, 'idle')), tasks: [] }) })
    expect(order()).toEqual(['a', 'b', 'c', 'd', 'e', 'f'])
  })

  it('shows the native avatar, member and task, and keeps member navigation independent of stopping', async () => {
    const wrapper = mountPanel(snapshot({
      members: [
        member('a', 'running', { name: 'Sol' }),
        member('b', 'idle', { sessionId: '', agentId: 'codex', brief: 'Discuss' }),
      ],
      tasks: [
        task('a', 'queued', { id: 'next', task: 'Later' }),
        task('a', 'running', { warning: 'Read-only mode' }),
      ],
    }))
    expect(wrapper.find('.delegate-roster').exists()).toBe(false)
    await wrapper.get('.delegate-header').trigger('click')
    const rows = wrapper.findAll('.delegate-member')
    expect(rows[0].getComponent(AgentIcon).props()).toMatchObject({ name: 'Claude', backend: 'claude', avatar: '<svg/>' })
    expect(rows[0].get('.delegate-identity strong').text()).toBe('Sol')
    expect(rows[0].get('.delegate-agent').text()).toBe('Claude')
    expect(rows[0].get('.delegate-model-tag').text()).toBe('Sonnet')
    expect(rows[0].get('.delegate-warning').text()).toBe('Read-only mode')
    expect(rows[0].get('.delegate-summary').text()).toBe('Review a')
    expect(rows[1].get('.delegate-summary').text()).toBe('Discuss')
    expect(rows[1].getComponent(AgentIcon).props('backend')).toBe('codex')
    await rows[0].trigger('click')
    await rows[1].trigger('click')
    expect(openMemberSession).toHaveBeenCalledWith('lead/1', 'b')
    await wrapper.get('button[title="delegate.stopTask"]').trigger('click')
    await flushPromises()
    expect(stopTask).toHaveBeenCalledWith('task-a')
    expect(controlGroup).not.toHaveBeenCalled()
    expect(wrapper.emitted('open')).toEqual([['session-a'], ['session-b']])
    expect(wrapper.emitted('refresh')).toHaveLength(1)
  })

  it('keeps direct chat separate from a previous task and does not put the lead on standby', async () => {
    const wrapper = mountPanel(snapshot({ members: [member('a', 'running', { direct: true })], tasks: [task('a', 'done')] }))
    expect(wrapper.findComponent(DelegateLight).exists()).toBe(false)
    await wrapper.get('.delegate-header').trigger('click')
    expect(wrapper.get('.delegate-summary').text()).toBe('delegate.directChat')
    expect(wrapper.find('[title="delegate.stopTask"]').exists()).toBe(false)
  })

  it('distinguishes waiting for the user from lead approval in the header and icon-only rows', async () => {
    const wrapper = mountPanel(snapshot({
      members: [member('a', 'waiting_user'), member('b', 'waiting_approval'), member('c', 'idle')],
      tasks: [task('a', 'running'), task('b', 'running')],
    }))
    expect(wrapper.get('.delegate-count').text()).toBe('2/3')
    expect(wrapper.findComponent(DelegateLight).exists()).toBe(false)
    expect(wrapper.get('.delegate-header [title="delegate.status.waiting_user"]').text()).toBe('1')
    expect(wrapper.get('.delegate-header [title="delegate.status.waiting_approval"]').text()).toBe('1')
    expect(wrapper.find('.delegate-track').exists()).toBe(false)
    await wrapper.get('.delegate-header').trigger('click')
    const statuses = wrapper.findAll('.delegate-status')
    expect(statuses.map(icon => icon.attributes('title'))).toEqual([
      'delegate.status.waiting_user', 'delegate.status.waiting_approval', 'delegate.status.idle',
    ])
    for (const icon of statuses) {
      expect(icon.text()).toBe('')
      expect(icon.attributes('aria-label')).toBe(icon.attributes('title'))
      expect(icon.find('svg').exists()).toBe(true)
    }
    expect(statuses[0].get('svg').classes()).not.toEqual(statuses[1].get('svg').classes())
    expect(wrapper.findAll('.delegate-row.is-waiting')).toHaveLength(2)
    expect(wrapper.findAll('[title="delegate.stopTask"]')).toHaveLength(2)
    expect(wrapper.find('.delegate-track').exists()).toBe(false)
  })

  it.each([false, true])('pauses and resumes without changing expansion (expanded=%s)', async expanded => {
    const wrapper = mountPanel()
    if (expanded) await wrapper.get('.delegate-header').trigger('click')
    await wrapper.get('button[title="delegate.pauseGroup"]').trigger('click')
    await flushPromises()
    expect(controlGroup).toHaveBeenNthCalledWith(1, 'lead/1', true)
    expect(wrapper.find('.delegate-roster').exists()).toBe(expanded)
    await wrapper.setProps({
      state: snapshot({ paused: true, members: [member('a', 'paused')], tasks: [task('a', 'paused')] }),
    })
    expect(wrapper.findComponent(DelegateLight).exists()).toBe(false)
    expect(wrapper.find('.delegate-track').exists()).toBe(false)
    expect(wrapper.find('.delegate-header [aria-label="delegate.status.paused"]').exists()).toBe(false)
    if (expanded) expect(wrapper.get('.delegate-status').attributes('title')).toBe('delegate.status.paused')
    await wrapper.get('button[title="delegate.resumeGroup"]').trigger('click')
    await flushPromises()
    expect(controlGroup).toHaveBeenNthCalledWith(2, 'lead/1', false)
    expect(wrapper.find('.delegate-roster').exists()).toBe(expanded)
    expect(wrapper.emitted('refresh')).toHaveLength(2)
    expect(wrapper.emitted('open')).toBeUndefined()
    expect(stopTask).not.toHaveBeenCalled()
  })

  it('locks only the group control during a request and allows a retry after failure', async () => {
    let reject!: (reason: Error) => void
    vi.mocked(controlGroup).mockImplementationOnce(() => new Promise((_, fail) => { reject = fail }))
    const wrapper = mountPanel()
    const control = wrapper.get('button[title="delegate.pauseGroup"]')
    await control.trigger('click')
    expect(control.attributes('disabled')).toBeDefined()
    await wrapper.get('.delegate-header').trigger('click')
    await control.trigger('click')
    expect(controlGroup).toHaveBeenCalledTimes(1)
    reject(new Error('Cannot pause'))
    await flushPromises()
    expect(showToast).toHaveBeenCalledWith('Cannot pause', { type: 'error' })
    expect(wrapper.emitted('refresh')).toBeUndefined()
    expect(control.attributes('disabled')).toBeUndefined()
    await control.trigger('click')
    await flushPromises()
    expect(wrapper.emitted('refresh')).toHaveLength(1)
  })

  it('stops an individual paused task even with a newer finished task and handles stop errors', async () => {
    vi.mocked(stopTask).mockRejectedValueOnce(new Error('Cannot stop'))
    const wrapper = mountPanel(snapshot({
      paused: true, members: [member('a', 'paused')],
      tasks: [task('a', 'done', { id: 'finished', report: true }), task('a', 'paused')],
    }))
    await wrapper.get('.delegate-header').trigger('click')
    expect(wrapper.find('a[download]').exists()).toBe(false)
    const stop = wrapper.get('button[title="delegate.stopTask"]')
    await stop.trigger('click')
    await flushPromises()
    expect(stopTask).toHaveBeenCalledWith('task-a')
    expect(showToast).toHaveBeenCalledWith('Cannot stop', { type: 'error' })
    expect(stop.attributes('disabled')).toBeUndefined()
    expect(wrapper.emitted('refresh')).toBeUndefined()
    expect(controlGroup).not.toHaveBeenCalled()
  })

  it('links only flagged reports with encoded lead and task IDs and retains terminal status icons', async () => {
    const states = ['done', 'failed', 'cancelled', 'needs_input']
    const wrapper = mountPanel(snapshot({
      members: states.map(id => member(id, 'idle')),
      tasks: states.map(status => task(status, status, { id: `id&${status}`, report: status === 'done' })),
    }))
    expect(wrapper.findComponent(DelegateLight).exists()).toBe(true)
    await wrapper.get('.delegate-header').trigger('click')
    expect(wrapper.findAll('.delegate-status').map(el => el.attributes('title')))
      .toEqual(states.map(status => `delegate.status.${status}`))
    expect(wrapper.findAll('a[download]')).toHaveLength(1)
    const link = wrapper.get('a[title="delegate.download"]')
    expect(link.attributes('href')).toBe('/api/delegate/sessions/lead%2F1?taskId=id%26done')
    expect(link.find('svg').exists()).toBe(true)
    expect(link.element.closest('button')).toBeNull()
    expect(wrapper.find('[title="delegate.stopTask"]').exists()).toBe(false)
  })

  it('uses child-agent activity for the header and ignores the lead running state', async () => {
    const wrapper = mountPanel(snapshot())
    expect(wrapper.find('.delegate-track').exists()).toBe(true)
    expect(wrapper.find('.delegate-light').exists()).toBe(false)
    await wrapper.get('.delegate-header').trigger('click')
    expect(wrapper.find('.delegate-light').exists()).toBe(false)
    expect(wrapper.find('.delegate-row .delegate-track').exists()).toBe(true)
    await wrapper.setProps({ state: snapshot({ members: [member('a', 'queued')], tasks: [task('a', 'queued')] }) })
    expect(wrapper.findComponent(DelegateLight).exists()).toBe(true)
    expect(wrapper.get('.delegate-bar > .delegate-standby-frame').attributes('aria-label')).toBe('delegate.standby')
    expect(wrapper.find('.delegate-row .delegate-track').exists()).toBe(false)
    await wrapper.setProps({ state: snapshot({ paused: true }) })
    expect(wrapper.findComponent(DelegateLight).exists()).toBe(false)
    expect(wrapper.find('.delegate-track').exists()).toBe(false)
    expect(wrapper.find('.delegate-header [aria-label="delegate.status.paused"]').exists()).toBe(false)
  })

  it('mounts the shared sweep only for progress and follows live reduced-motion changes', async () => {
    const motion = Object.assign(new EventTarget(), { matches: true })
    vi.stubGlobal('matchMedia', () => motion)
    const mounted = vi.spyOn(RunningSweepDirective, 'mounted')
    const unmounted = vi.spyOn(RunningSweepDirective, 'unmounted')
    const wrapper = mountPanel(snapshot())
    expect(wrapper.find('.delegate-bar .delegate-track').exists()).toBe(true)
    expect(mounted).not.toHaveBeenCalled()
    motion.matches = false
    motion.dispatchEvent(new Event('change'))
    await nextTick()
    expect(mounted).toHaveBeenCalledTimes(1)
    await wrapper.get('.delegate-header').trigger('click')
    expect(mounted).toHaveBeenCalledTimes(2)
    expect(unmounted).toHaveBeenCalledTimes(1)
    expect(wrapper.find('.delegate-row .delegate-track i').exists()).toBe(true)
    motion.matches = true
    motion.dispatchEvent(new Event('change'))
    await flushPromises()
    expect(unmounted).toHaveBeenCalledTimes(2)
    expect(wrapper.find('.delegate-track i').exists()).toBe(false)
    expect(wrapper.get('.delegate-status').attributes('title')).toBe('delegate.status.running')
  })
})
