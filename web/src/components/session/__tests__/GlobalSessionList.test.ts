import { describe, expect, it, vi, beforeEach } from 'vitest'
import { flushPromises, mount } from '@vue/test-utils'
import GlobalSessionList from '@/components/session/GlobalSessionList.vue'

vi.mock('vue-i18n', () => ({
  useI18n: () => ({ t: (k: string) => k }),
}))
vi.mock('@/composables/useAgents', () => ({
  useAgents: () => ({
    getAgentBackend: () => 'codebuddy',
    getAgentName: () => 'CodeBuddy',
    getAgentAvatar: () => '',
    getAgentModel: () => undefined,
  }),
}))
vi.mock('@/utils/format', () => ({ formatRelativeTime: (d: string) => d || 'now' }))

function row(overrides: Record<string, unknown> = {}) {
  return {
    id: 's1',
    title: 'Session 1',
    backend: 'codebuddy',
    agentId: 'cb',
    model: 'deepseek',
    running: false,
    pendingCard: false,
    unreadCount: 0,
    updatedAt: '2026-01-02',
    projectPath: '/proj/a',
    projectName: 'a',
    projectDisplayPath: '~/proj/a',
    ...overrides,
  }
}

function mountList(props: Record<string, unknown> = {}) {
  return mount(GlobalSessionList, {
    props: {
      sessions: [row()],
      currentSessionId: 's1',
      currentProjectPath: '/proj/a',
      runningSessionIds: new Set(),
      isActive: true,
      ...props,
    },
    attachTo: document.body,
  })
}

describe('GlobalSessionList', () => {
  beforeEach(() => {
    document.body.innerHTML = ''
  })

  it('renders a row with title, project tag and active state', () => {
    const wrapper = mountList()
    const item = wrapper.find('.global-session-item')
    expect(item.exists()).toBe(true)
    expect(item.classes()).toContain('active')
    expect(item.find('.global-session-title').text()).toBe('Session 1')
    expect(item.find('.global-session-project').text()).toContain('a')
    expect(item.attributes('title')).toBeUndefined()
    wrapper.unmount()
  })

  it('marks the current project tag and shows status badges', () => {
    const wrapper = mountList({
      sessions: [row({ unreadCount: 3, pendingCard: true })],
    })
    const tag = wrapper.find('.global-session-project')
    expect(tag.classes()).toContain('is-current')
    expect(tag.attributes('title')).toBe('/proj/a')
    expect(wrapper.find('.global-session-badge').text()).toBe('3')
    expect(wrapper.find('.global-session-badge.is-pending').exists()).toBe(true)
    wrapper.unmount()
  })

  it('emits select with session id, backend and project path on click', async () => {
    const wrapper = mountList()
    await wrapper.find('.global-session-item').trigger('click')
    expect(wrapper.emitted('select')?.at(-1)).toEqual(['s1', 'codebuddy', '/proj/a'])
    wrapper.unmount()
  })

  it('shows the empty state when there are no active sessions', () => {
    const wrapper = mountList({ sessions: [] })
    expect(wrapper.find('.global-session-item').exists()).toBe(false)
    expect(wrapper.text()).toContain('session.globalEmpty')
    wrapper.unmount()
  })

  it('marks a row running from either the row or the live running set', () => {
    const wrapper = mountList({
      sessions: [row({ running: false })],
      runningSessionIds: new Set(['s1']),
    })
    expect(wrapper.find('.global-session-item').classes()).toContain('is-running')
    expect(wrapper.find('.global-session-spin').exists()).toBe(true)
    wrapper.unmount()
  })

  it('supports keyboard navigation with an independent list nav', async () => {
    const wrapper = mountList({
      sessions: [
        row({ id: 's1', title: 'One', projectPath: '/proj/a', projectName: 'a' }),
        row({ id: 's2', title: 'Two', projectPath: '/proj/b', projectName: 'b' }),
      ],
    })
    await flushPromises()
    document.dispatchEvent(new KeyboardEvent('keydown', { key: 'ArrowDown', bubbles: true }))
    await flushPromises()
    document.dispatchEvent(new KeyboardEvent('keydown', { key: 'Enter', bubbles: true }))
    await flushPromises()
    expect(wrapper.emitted('select')?.at(-1)).toEqual(['s1', 'codebuddy', '/proj/a'])
    wrapper.unmount()
  })
})
