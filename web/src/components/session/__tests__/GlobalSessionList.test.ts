import { describe, expect, it, vi, beforeEach } from 'vitest'
import { flushPromises, mount } from '@vue/test-utils'
import GlobalSessionList from '@/components/session/GlobalSessionList.vue'

const { mockConfirm, mockToastShow, mockLeaveGone } = vi.hoisted(() => ({
  mockConfirm: vi.fn(async () => true),
  mockToastShow: vi.fn(),
  mockLeaveGone: vi.fn(async () => {}),
}))

vi.mock('vue-i18n', () => ({
  useI18n: () => ({ t: (k: string) => k }),
}))
vi.mock('@/composables/useToast', () => ({
  useToast: () => ({ show: mockToastShow }),
}))
vi.mock('@/composables/useDialog', () => ({
  useDialog: () => ({ confirm: mockConfirm, prompt: vi.fn(async () => null) }),
}))
const { mockRename } = vi.hoisted(() => ({ mockRename: vi.fn(async () => true) }))
vi.mock('@/composables/useSessionIdentity', async () => {
  const { ref } = await import('vue')
  const currentSessionId = ref('')
  return {
    useSessionIdentity: () => ({ currentSessionId, leaveGoneSession: mockLeaveGone }),
    renameSessionById: mockRename,
    clearUsageStateById: vi.fn(),
  }
})
vi.mock('@/composables/useSessionShare', () => ({
  useSessionShare: () => ({ isSessionShared: () => false, markShared: vi.fn(), markUnshared: vi.fn() }),
}))
vi.mock('@/composables/useFeatureFlags', async () => {
  const { ref } = await import('vue')
  return {
    useShareKindAllowed: () => ref(true),
    notifyFeatureDisabled: vi.fn(),
  }
})
vi.mock('@/utils/sessionRename', () => ({ buildRenameGenerateOptions: () => ({}) }))
vi.mock('@/components/session/SessionMoveDialog.vue', () => ({
  default: { name: 'SessionMoveDialog', props: ['open', 'sessionId', 'currentPath', 'projectPath'], template: '<div class="move-dialog-stub" />' },
}))
vi.mock('@/components/session/SessionTagDialog.vue', () => ({
  default: { name: 'SessionTagDialog', props: ['open', 'sessionId', 'projectPath', 'initialTags'], template: '<div class="tag-dialog-stub" />' },
}))
vi.mock('@/components/session/SessionShareDialog.vue', () => ({
  default: { name: 'SessionShareDialog', props: ['open', 'sessionId', 'projectPath'], template: '<div class="share-dialog-stub" />' },
}))
vi.mock('@/composables/useSettingsConfig', () => ({
  toFixedCSS: (v: number) => v,
}))
vi.mock('@/stores/app', async () => {
  const { reactive } = await import('vue')
  const state = reactive({ sessionListVersion: 0, sessionCount: 0, sessionMaxCount: 15, projectRoot: '/proj/a' })
  return { store: { state } }
})
const { mockApiPatch } = vi.hoisted(() => ({ mockApiPatch: vi.fn(async () => ({})) }))
vi.mock('@/utils/api', () => ({ apiPatch: mockApiPatch, apiGet: vi.fn(), apiPut: vi.fn(), apiDelete: vi.fn(), apiPost: vi.fn() }))
vi.mock('@/utils/appLog', () => ({ appLog: { d: vi.fn(), i: vi.fn(), w: vi.fn(), e: vi.fn() } }))
vi.mock('@/composables/useAgents', () => ({
  useAgents: () => ({
    getAgentBackend: () => 'codebuddy',
    getAgentName: () => 'CodeBuddy',
    getAgentAvatar: () => '',
    getAgentModel: () => undefined,
  }),
}))
vi.mock('@/utils/format', () => ({ formatRelativeTime: (d: string) => d || 'now' }))

const mockFetch = vi.fn()
vi.stubGlobal('fetch', mockFetch)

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
    const item = wrapper.find('.session-item')
    expect(item.exists()).toBe(true)
    expect(item.classes()).toContain('active')
    expect(item.find('.session-item-title').text()).toBe('Session 1')
    expect(item.find('.session-item-project').text()).toContain('a')
    expect(item.attributes('title')).toBeUndefined()
    wrapper.unmount()
  })

  it('shows the project tag and a right-hand status slot', () => {
    const wrapper = mountList({
      sessions: [row({ unreadCount: 3, pendingCard: true })],
    })
    const tag = wrapper.find('.session-item-project')
    expect(tag.exists()).toBe(true)
    expect(tag.attributes('title')).toBe('/proj/a')
    // Pending outranks unread, and the slot is the right-hand element (not a
    // numeric badge on the title line).
    expect(wrapper.find('.session-status').classes()).toContain('is-pending')
    expect(wrapper.find('.global-session-badge').exists()).toBe(false)
    wrapper.unmount()
  })

  it('places the status dot after the title and before the project tag', () => {
    const wrapper = mountList({ sessions: [row({ unreadCount: 1 })] })
    const header = wrapper.find('.session-item-header')
    const children = Array.from(header.element.children).map(el => el.className)
    const titleIdx = children.findIndex(c => String(c).includes('session-item-title'))
    const statusIdx = children.findIndex(c => String(c).includes('session-status'))
    const tagIdx = children.findIndex(c => String(c).includes('session-item-project'))
    expect(titleIdx).toBeGreaterThanOrEqual(0)
    expect(statusIdx).toBeGreaterThan(titleIdx)
    expect(tagIdx).toBeGreaterThan(statusIdx)
    wrapper.unmount()
  })

  it('shows the unread dot on the right for unread rows', () => {
    const wrapper = mountList({ sessions: [row({ unreadCount: 2 })] })
    expect(wrapper.find('.session-status').classes()).toContain('is-unread')
    wrapper.unmount()
  })

  it('emits select with session id, backend and project path on click', async () => {
    const wrapper = mountList()
    await wrapper.find('.session-item').trigger('click')
    expect(wrapper.emitted('select')?.at(-1)).toEqual(['s1', 'codebuddy', '/proj/a'])
    wrapper.unmount()
  })

  it('shows only the project name and colours same-named projects by full path', () => {
    const wrapper = mountList({
      sessions: [
        row({ id: 's1', projectPath: '/work/one/app', projectName: 'app', projectDisplayPath: '~/work/one/app' }),
        row({ id: 's2', projectPath: '/work/two/app', projectName: 'app', projectDisplayPath: '~/work/two/app' }),
      ],
    })
    const tags = wrapper.findAll('.session-item-project')
    expect(tags[0].text()).toContain('app')
    expect(tags[0].text()).not.toContain('~/work')
    expect(tags[1].text()).toContain('app')
    expect(tags[1].text()).not.toContain('~/work')
    expect(tags[0].attributes('style')).not.toBe(tags[1].attributes('style'))
    wrapper.unmount()
  })

  it('shows the icon + title + description empty state when there are no sessions', () => {
    const wrapper = mountList({ sessions: [] })
    expect(wrapper.find('.session-item').exists()).toBe(false)
    expect(wrapper.find('.global-session-empty').exists()).toBe(true)
    expect(wrapper.find('.global-session-empty-icon').exists()).toBe(true)
    expect(wrapper.text()).toContain('session.globalEmptyTitle')
    expect(wrapper.text()).toContain('session.globalEmptyDesc')
    wrapper.unmount()
  })

  it('marks a row running from either the row or the live running set without a spinner', () => {
    const wrapper = mountList({
      sessions: [row({ running: false })],
      runningSessionIds: new Set(['s1']),
    })
    expect(wrapper.find('.session-row').classes()).toContain('running')
    expect(wrapper.find('.global-session-spin').exists()).toBe(false)
    expect(wrapper.find('.session-status').exists()).toBe(false)
    wrapper.unmount()
  })

  it('shows the workflow run state from the row itself (same as the project list)', () => {
    // 全局列表以前只认 running/runningSessionIds，工作流运行会话两样都不占，
    // 所以行永远是静止的。现在运行状态由会话列表接口带在行上（workflowRun），
    // 两个列表共用 SessionRow 的同一处渲染。
    const wrapper = mountList({
      sessions: [row({
        id: 'w1',
        title: 'Flow run',
        sessionType: 'workflow',
        workflowRun: {
          id: 'r1',
          workflowId: 'wf1',
          status: 'running',
          round: 1,
          nodes: [
            { id: 'e1', nodeId: 'n1', nodeName: '评审', status: 'running', agentId: 'agent-1' },
            { id: 'e2', nodeId: 'n2', nodeName: '起草', status: 'paused', error: 'no_handoff', agentId: 'agent-2' },
          ],
        },
      })],
    })
    const rowEl = wrapper.find('[data-session-id="w1"]')
    expect(rowEl.classes()).toContain('running')
    expect(rowEl.find('.session-running-band').exists()).toBe(true)
    const nodes = rowEl.findAll('.wf-node-chip')
    // 已暂停的排在执行中的前面。
    expect(nodes.map(n => n.find('.wf-node-chip-name').text())).toEqual(['起草', '评审'])
    expect(nodes[0].classes()).toContain('is-waiting')
    expect(nodes[0].find('.wf-node-chip-reason').text()).toBe('workflow.pauseReason.no_handoff')
    expect(nodes[0].attributes('title')).toContain('workflow.pauseReason.no_handoff')
    expect(nodes[1].classes()).toContain('is-running')
    // 节点胶囊挂在元信息行里；有胶囊时轮次让位（轮次在状态胶囊的悬停提示里）。
    expect(rowEl.find('.session-item-meta .wf-chips').exists()).toBe(true)
    expect(rowEl.find('.session-item-meta .wf-round').exists()).toBe(false)
    // 状态胶囊在标题行，写整体状态，悬停带轮次。
    const pill = rowEl.find('.session-item-header .wf-pill')
    expect(pill.text()).toContain('workflow.status.running')
    expect(pill.attributes('title')).toContain('workflow.run.round')
    wrapper.unmount()
  })

  it('turns the edge into the amber bar while the run waits for an answer', () => {
    const wrapper = mountList({
      sessions: [row({
        id: 'w1',
        sessionType: 'workflow',
        workflowRun: { id: 'r1', workflowId: 'wf1', status: 'paused', round: 0 },
      })],
    })
    const rowEl = wrapper.find('[data-session-id="w1"]')
    expect(rowEl.classes()).toContain('running')
    expect(rowEl.find('.session-running-line').classes()).toContain('is-blocked')
    expect(rowEl.find('.session-item-header .wf-pill').text()).toContain('workflow.status.paused')
    wrapper.unmount()
  })

  it('leaves a finished run row still, with no status pill (same as a plain row)', () => {
    const wrapper = mountList({
      sessions: [row({
        id: 'w1',
        sessionType: 'workflow',
        workflowRun: { id: 'r1', workflowId: 'wf1', status: 'succeeded', round: 0 },
      })],
    })
    const rowEl = wrapper.find('[data-session-id="w1"]')
    expect(rowEl.classes()).not.toContain('running')
    expect(rowEl.find('.session-running-line').exists()).toBe(false)
    expect(rowEl.find('.session-item-header .wf-pill').exists()).toBe(false)
    expect(rowEl.attributes('data-tone')).toBeUndefined()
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

  it('opens the row menu with every cross-project action', async () => {
    const wrapper = mountList()
    await wrapper.find('.session-more-btn').trigger('click')
    await flushPromises()
    const items = Array.from(document.querySelectorAll('.context-menu .context-menu-item'))
    const texts = items.map(el => el.textContent || '')
    expect(document.querySelector('.context-menu')).toBeTruthy()
    expect(texts.some(t => t.includes('common.pin'))).toBe(true)
    expect(texts.some(t => t.includes('common.rename'))).toBe(true)
    expect(texts.some(t => t.includes('common.setTags'))).toBe(true)
    expect(texts.some(t => t.includes('sessionMove.title'))).toBe(true)
    expect(texts.some(t => t.includes('sessionShare.button'))).toBe(true)
    expect(texts.some(t => t.includes('common.archive'))).toBe(true)
    expect(document.querySelector('.context-menu .context-menu-item.danger')?.textContent).toContain('chat.actions.destroySession')
    wrapper.unmount()
  })

  it('pins another project session through project_path', async () => {
    mockApiPatch.mockClear()
    const wrapper = mountList({
      sessions: [row({ id: 's2', projectPath: '/proj/b', projectName: 'b', pinned: false })],
      currentProjectPath: '/proj/a',
    })
    await wrapper.find('.session-more-btn').trigger('click')
    await flushPromises()
    const pin = Array.from(document.querySelectorAll('.context-menu-item')).find(el => (el.textContent || '').includes('common.pin')) as HTMLElement
    pin.click()
    await flushPromises()
    expect(mockApiPatch).toHaveBeenCalledWith(
      expect.stringContaining('project_path=%2Fproj%2Fb'),
      { pinned: true },
    )
    wrapper.unmount()
  })

  it('archives another project session through project_path without switching project', async () => {
    const calls: string[] = []
    ;(globalThis.fetch as any).mockImplementation((url: string) => {
      calls.push(String(url))
      return Promise.resolve({ ok: true, status: 200, json: () => Promise.resolve({ ok: true, sessionCount: 1 }) })
    })
    const wrapper = mountList({
      sessions: [row({ id: 's2', projectPath: '/proj/b', projectName: 'b' })],
      currentProjectPath: '/proj/a',
    })
    await wrapper.find('.session-more-btn').trigger('click')
    await flushPromises()
    const archive = Array.from(document.querySelectorAll('.context-menu-item')).find(el => (el.textContent || '').includes('common.archive')) as HTMLElement
    archive.click()
    await flushPromises()
    expect(mockConfirm).toHaveBeenCalled()
    expect(calls.some(u => u.includes('/api/ai/session/archive?') && u.includes('project_path=%2Fproj%2Fb'))).toBe(true)
    wrapper.unmount()
  })

  it('deletes another project session through project_path', async () => {
    const calls: string[] = []
    ;(globalThis.fetch as any).mockImplementation((url: string) => {
      calls.push(String(url))
      return Promise.resolve({ ok: true, status: 200, json: () => Promise.resolve({ ok: true, sessionCount: 1 }) })
    })
    const wrapper = mountList({
      sessions: [row({ id: 's2', projectPath: '/proj/b', projectName: 'b' })],
      currentProjectPath: '/proj/a',
    })
    await wrapper.find('.session-more-btn').trigger('click')
    await flushPromises()
    const del = document.querySelector('.context-menu-item.danger') as HTMLElement
    del.click()
    await flushPromises()
    expect(calls.some(u => u.includes('/api/ai/session/destroy?') && u.includes('project_path=%2Fproj%2Fb'))).toBe(true)
    wrapper.unmount()
  })
})
