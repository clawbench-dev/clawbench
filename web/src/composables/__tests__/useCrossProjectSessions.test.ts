import { describe, expect, it, vi, beforeEach, afterEach } from 'vitest'
import { nextTick, reactive } from 'vue'
import { flushPromises } from '@vue/test-utils'

const { mockStore } = vi.hoisted(() => ({
  mockStore: { state: null as any },
}))

vi.mock('@/stores/app', () => {
  mockStore.state = reactive({ projectRoot: '/proj/a', homeDir: '/home/u', sessionListVersion: 0 })
  return { store: mockStore }
})

vi.mock('@/utils/appLog', () => ({ appLog: { d: vi.fn(), i: vi.fn(), w: vi.fn(), e: vi.fn() } }))

const { mockOnEvent, mockEventHolder } = vi.hoisted(() => ({
  mockOnEvent: vi.fn(),
  mockEventHolder: { handler: null as null | ((event: string) => void) },
}))
vi.mock('@/composables/useGlobalEvents', () => ({
  useGlobalEvents: () => ({
    onEvent: (handler: (event: string) => void) => {
      mockEventHolder.handler = handler
      mockOnEvent(handler)
      return () => {}
    },
  }),
}))

const mockFetch = vi.fn()
vi.stubGlobal('fetch', mockFetch)

import { localConfig } from '@/composables/useSettingsConfig'

import {
  useCrossProjectSessions,
  refresh,
  loadMore,
  scheduleRefresh,
  resetCrossProjectSessionsForTest,
  abbreviatePath,
  GLOBAL_PAGE_SIZE,
} from '@/composables/useCrossProjectSessions'

function pagePayload(sessions: any[], hasMore = false, next: [string, string, number] = ['', '', 0]) {
  return {
    ok: true,
    json: () => Promise.resolve({
      sessions,
      hasMore,
      nextCursor: next[0],
      nextCursorId: next[1],
      nextCursorPinned: next[2],
    }),
  }
}

function session(id: string, projectPath: string, updatedAt = '2026-01-01T00:00:00Z', extra: Record<string, unknown> = {}) {
  return {
    id,
    title: `T-${id}`,
    backend: 'builtin',
    projectPath,
    running: false,
    pendingCard: false,
    unreadCount: 0,
    updatedAt,
    ...extra,
  }
}

describe('useCrossProjectSessions', () => {
  beforeEach(() => {
    resetCrossProjectSessionsForTest()
    vi.clearAllMocks()
    mockFetch.mockReset()
    mockStore.state.projectRoot = '/proj/a'
    mockStore.state.homeDir = '/home/u'
    mockStore.state.sessionListVersion = 0
  })

  afterEach(() => {
    resetCrossProjectSessionsForTest()
  })

  it('loads all sessions across projects, including the current project', async () => {
    mockFetch.mockResolvedValue(pagePayload([
      session('a1', '/proj/a', '2026-03-01T00:00:00Z'),
      session('b1', '/proj/b', '2026-02-01T00:00:00Z'),
    ]))
    await refresh()
    const { sessions, total } = useCrossProjectSessions()
    expect(sessions.value.map(s => s.id)).toEqual(['a1', 'b1'])
    expect(total.value).toBe(2)
    expect(mockFetch.mock.calls[0][0]).toContain('/api/ai/sessions/global?')
    expect(mockFetch.mock.calls[0][0]).toContain(`limit=${GLOBAL_PAGE_SIZE}`)
  })

  it('keeps the server order (pinned first, then time) untouched', async () => {
    mockFetch.mockResolvedValue(pagePayload([
      session('pinned', '/proj/b', '2026-01-01T00:00:00Z', { pinned: true }),
      session('new', '/proj/a', '2026-03-01T00:00:00Z'),
      session('old', '/proj/a', '2026-01-01T00:00:00Z'),
    ]))
    await refresh()
    expect(useCrossProjectSessions().sessions.value.map(s => s.id)).toEqual(['pinned', 'new', 'old'])
  })

  it('attaches project identity fields derived from projectPath', async () => {
    mockFetch.mockResolvedValue(pagePayload([
      session('c1', '/home/u/projects/clawbench'),
    ]))
    await refresh()
    const s = useCrossProjectSessions().sessions.value[0]
    expect(s.projectPath).toBe('/home/u/projects/clawbench')
    expect(s.projectName).toBe('clawbench')
    expect(s.projectDisplayPath).toBe('~/projects/clawbench')
  })

  it('maps pinned, tags, agent identity and group preview through', async () => {
    const members = [
      { id: 'm1', agentId: 'cb', name: 'Host', backend: 'codebuddy' },
      { id: 'm2', agentId: 'claude', name: 'Claude', backend: 'claude' },
    ]
    mockFetch.mockResolvedValue(pagePayload([
      session('g1', '/proj/b', '2026-01-01T00:00:00Z', {
        pinned: true,
        tags: [{ name: 'bug', scope: 'global' }],
        backend: 'codebuddy',
        agentId: 'scoped-b',
        agentName: '视觉制作',
        agentAvatar: '<svg>x</svg>',
        model: 'gpt-5',
        sessionType: 'group',
        groupMembers: members,
      }),
    ]))
    await refresh()
    const s = useCrossProjectSessions().sessions.value[0]
    expect(s.pinned).toBe(true)
    expect(s.tags?.[0]).toEqual({ name: 'bug', scope: 'global' })
    expect(s.agentName).toBe('视觉制作')
    expect(s.agentAvatar).toBe('<svg>x</svg>')
    expect(s.model).toBe('gpt-5')
    expect(s.sessionType).toBe('group')
    expect(s.groupMembers).toHaveLength(2)
  })

  it('appends the next page on loadMore and dedupes by projectPath + id', async () => {
    mockFetch.mockResolvedValueOnce(pagePayload(
      [session('a1', '/proj/a', '2026-03-01T00:00:00Z')],
      true,
      ['2026-03-01T00:00:00Z', 'a1', 0],
    ))
    await refresh()
    expect(useCrossProjectSessions().hasMore.value).toBe(true)

    mockFetch.mockResolvedValueOnce(pagePayload(
      [
        session('a1', '/proj/a', '2026-03-01T00:00:00Z'), // duplicate across pages
        session('b1', '/proj/b', '2026-02-01T00:00:00Z'),
      ],
      false,
    ))
    await loadMore()
    expect(useCrossProjectSessions().sessions.value.map(s => s.id)).toEqual(['a1', 'b1'])
    expect(useCrossProjectSessions().hasMore.value).toBe(false)
    const url = String(mockFetch.mock.calls[1][0])
    expect(url).toContain('cursor=2026-03-01T00%3A00%3A00Z')
    expect(url).toContain('cursor_id=a1')
    expect(url).toContain('cursor_pinned=0')
  })

  it('does nothing on loadMore when there is no next page', async () => {
    mockFetch.mockResolvedValueOnce(pagePayload([session('a1', '/proj/a')], false))
    await refresh()
    const before = mockFetch.mock.calls.length
    await loadMore()
    expect(mockFetch.mock.calls.length).toBe(before)
  })

  it('aborts a hung request and keeps the previous snapshot', async () => {
    vi.useFakeTimers()
    try {
      mockFetch.mockResolvedValueOnce(pagePayload([session('b1', '/proj/b')]))
      await refresh()
      expect(useCrossProjectSessions().sessions.value).toHaveLength(1)

      mockFetch.mockImplementationOnce((_url: string, opts?: { signal?: AbortSignal }) => new Promise((_resolve, reject) => {
        opts?.signal?.addEventListener('abort', () => reject(new Error('aborted')))
      }))

      const pending = refresh()
      expect(useCrossProjectSessions().loading.value).toBe(true)
      await vi.advanceTimersByTimeAsync(5000)
      await pending

      expect(useCrossProjectSessions().sessions.value).toHaveLength(1)
      expect(useCrossProjectSessions().sessions.value[0].id).toBe('b1')
      expect(useCrossProjectSessions().loading.value).toBe(false)
    } finally {
      vi.useRealTimers()
    }
  })

  it('keeps the previous snapshot when the request fails', async () => {
    mockFetch.mockResolvedValueOnce(pagePayload([session('b1', '/proj/b')]))
    await refresh()
    mockFetch.mockRejectedValueOnce(new Error('network down'))
    await refresh()
    expect(useCrossProjectSessions().sessions.value).toHaveLength(1)
    expect(useCrossProjectSessions().sessions.value[0].id).toBe('b1')
  })

  it('treats a non-ok response as a failure', async () => {
    mockFetch.mockResolvedValueOnce(pagePayload([session('b1', '/proj/b')]))
    await refresh()
    mockFetch.mockResolvedValueOnce({ ok: false, status: 500, json: () => Promise.resolve({}) })
    await refresh()
    expect(useCrossProjectSessions().sessions.value).toHaveLength(1)
  })

  it('marks loaded only after a successful fetch', async () => {
    mockFetch.mockRejectedValueOnce(new Error('boom'))
    await refresh()
    expect(useCrossProjectSessions().loaded.value).toBe(false)
    mockFetch.mockResolvedValueOnce(pagePayload([]))
    await refresh()
    expect(useCrossProjectSessions().loaded.value).toBe(true)
  })

  it('refreshes when the session list version changes', async () => {
    mockFetch.mockResolvedValue(pagePayload([]))
    await refresh()
    const before = mockFetch.mock.calls.length
    mockStore.state.sessionListVersion++
    await nextTick()
    expect(mockFetch.mock.calls.length).toBeGreaterThan(before)
  })

  it('refreshes when the current project changes', async () => {
    mockFetch.mockResolvedValue(pagePayload([]))
    await refresh()
    const before = mockFetch.mock.calls.length
    mockStore.state.projectRoot = '/proj/other'
    await nextTick()
    expect(mockFetch.mock.calls.length).toBeGreaterThan(before)
  })

  it('keeps the module-level watchers alive after a component unmounts', async () => {
    const { mount } = await import('@vue/test-utils')
    const Consumer = { template: '<div />', setup() { return useCrossProjectSessions() } }
    const wrapper = mount(Consumer)
    wrapper.unmount()

    mockFetch.mockResolvedValue(pagePayload([]))
    const before = mockFetch.mock.calls.length
    mockStore.state.projectRoot = '/proj/after-unmount'
    await nextTick()
    expect(mockFetch.mock.calls.length).toBeGreaterThan(before)
  })

  it('registers a WS session_update subscription at module load', () => {
    expect(mockEventHolder.handler).toBeTypeOf('function')
  })

  it('debounces WS-triggered refreshes', async () => {
    vi.useFakeTimers()
    try {
      mockFetch.mockResolvedValue(pagePayload([]))
      await refresh()
      const before = mockFetch.mock.calls.length
      scheduleRefresh()
      scheduleRefresh()
      scheduleRefresh()
      vi.advanceTimersByTime(400)
      await Promise.resolve()
      expect(mockFetch.mock.calls.length).toBe(before + 1)
    } finally {
      vi.useRealTimers()
    }
  })

  describe('request coalescing', () => {
    it('bounds N concurrent callers to at most two requests', async () => {
      let resolveFetch: (v: unknown) => void = () => {}
      mockFetch.mockReturnValueOnce(new Promise((res) => { resolveFetch = res }))
      mockFetch.mockResolvedValue(pagePayload([]))

      const a = refresh()
      const b = refresh()
      const c = refresh()
      resolveFetch(pagePayload([]))
      await Promise.all([a, b, c])

      expect(mockFetch).toHaveBeenCalledTimes(2)
    })

    it('issues a single request when both switch signals fire together', async () => {
      mockFetch.mockResolvedValue(pagePayload([]))
      await refresh()
      const before = mockFetch.mock.calls.length

      mockStore.state.projectRoot = '/proj/other'
      mockStore.state.sessionListVersion++
      await flushPromises()

      expect(mockFetch.mock.calls.length).toBe(before + 1)
    })

    it('still delivers a later trigger that arrives after the burst', async () => {
      mockFetch.mockResolvedValue(pagePayload([]))
      await refresh()
      const before = mockFetch.mock.calls.length

      mockStore.state.projectRoot = '/proj/one'
      await nextTick()
      await nextTick()
      mockStore.state.projectRoot = '/proj/two'
      await nextTick()
      await nextTick()

      expect(mockFetch.mock.calls.length).toBe(before + 2)
    })
  })

  describe('abbreviatePath', () => {
    it('replaces the home prefix with ~', () => {
      expect(abbreviatePath('/home/u/projects/x', '/home/u')).toBe('~/projects/x')
    })
    it('leaves paths outside home untouched', () => {
      expect(abbreviatePath('/opt/data/x', '/home/u')).toBe('/opt/data/x')
    })
    it('handles Windows separators', () => {
      expect(abbreviatePath('C:\\Users\\me\\proj', 'C:/Users/me')).toBe('~/proj')
    })
    it('middle-truncates very long paths', () => {
      const long = '/very/deeply/nested/path/that/keeps/going/and/going/project'
      const out = abbreviatePath(long, '')
      expect(out.length).toBeLessThanOrEqual(32)
      expect(out).toContain('…')
    })
  })
})

describe('useCrossProjectSessions · group by project', () => {
  const setGroupByProject = (on: boolean) => {
    ;(localConfig as Record<string, unknown>).sessionGroupByProject = on
  }

  beforeEach(() => {
    resetCrossProjectSessionsForTest()
    vi.clearAllMocks()
    mockFetch.mockReset()
    mockStore.state.projectRoot = '/proj/a'
    mockStore.state.homeDir = '/home/u'
    mockStore.state.sessionListVersion = 0
    setGroupByProject(true)
  })

  it('sends group_by_project=1 and echoes the frozen project ranking with the cursor', async () => {
    mockFetch.mockResolvedValueOnce({
      ok: true,
      json: () => Promise.resolve({
        sessions: [session('a1', '/proj/a')],
        hasMore: true,
        nextCursor: '2026-03-01T00:00:00Z',
        nextCursorId: 'a1',
        nextCursorPinned: 0,
        nextCursorSortOrder: 0,
        nextCursorProjectId: 7,
        nextCursorProjectOrder: '7,3',
      }),
    })
    await refresh()
    expect(String(mockFetch.mock.calls[0][0])).toContain('group_by_project=1')

    mockFetch.mockResolvedValueOnce(pagePayload([session('b1', '/proj/b')], false))
    await loadMore()
    const url = String(mockFetch.mock.calls[1][0])
    expect(url).toContain('cursor_project_id=7')
    expect(url).toContain('cursor_project_order=7%2C3')
  })

  it('omits group_by_project when the toggle is off, and refetches when it flips', async () => {
    setGroupByProject(false)
    mockFetch.mockResolvedValue(pagePayload([]))
    await refresh()
    expect(String(mockFetch.mock.calls[0][0])).not.toContain('group_by_project')

    const before = mockFetch.mock.calls.length
    setGroupByProject(true)
    await nextTick()
    expect(mockFetch.mock.calls.length).toBeGreaterThan(before)
    expect(String(mockFetch.mock.calls.at(-1)![0])).toContain('group_by_project=1')
  })
})
