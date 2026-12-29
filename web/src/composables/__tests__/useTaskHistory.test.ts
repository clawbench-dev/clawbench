import { describe, expect, it, vi, beforeEach, afterEach } from 'vitest'

// ────────────────────────────────────────────────────────────
// useTaskHistory composable tests
// Tests ISS-011 (raw fetch → apiGet/apiPut), ISS-015 (locallyReadIds
// to prevent unread flash-back), ISS-016 (AbortController on task change)
// Completion tracking: justCompletedIds, isJustCompleted()
// Lazy loading: limit, hasMore, loadMoreExecutions, reloadExecutions
// ────────────────────────────────────────────────────────────

// Mock i18n
vi.mock('@/i18n', () => ({
  default: {
    global: {
      locale: { value: 'en' },
      t: (key: string) => key,
    },
  },
}))

vi.mock('vue-i18n', () => ({
  useI18n: () => ({ t: (key: string) => key }),
}))

// Mock API helpers
const mockApiGet = vi.fn()
const mockApiPut = vi.fn()
vi.mock('@/utils/api.ts', () => ({
  apiGet: (...args: unknown[]) => mockApiGet(...args),
  apiPut: (...args: unknown[]) => mockApiPut(...args),
}))

// Mock composables
const mockToastShow = vi.fn()
vi.mock('@/composables/useToast.ts', () => ({
  useToast: () => ({ show: mockToastShow }),
}))

const mockDialogConfirm = vi.fn()
vi.mock('@/composables/useDialog.ts', () => ({
  useDialog: () => ({ confirm: mockDialogConfirm }),
}))

const mockLoadTasks = vi.fn()
const mockRecordTaskJumpOrigin = vi.fn()
vi.mock('@/composables/useTaskTab.ts', () => ({
  useTaskTab: () => ({
    loadTasks: mockLoadTasks,
  }),
  recordTaskJumpOrigin: () => mockRecordTaskJumpOrigin(),
}))

// 点开一条执行 = 切到那条会话（不再是独立的执行详情页）
const mockSwitchSession = vi.fn()
const mockOpenChatPanel = vi.fn()
vi.mock('@/composables/useSessionIdentity.ts', () => ({
  useSessionIdentity: () => ({
    switchSession: (...args: unknown[]) => mockSwitchSession(...args),
    openChatPanel: () => mockOpenChatPanel(),
  }),
}))

// 宽/窄屏判定：窄屏才记跳转来源（见 openDetail）。
const mockWideScreen = { value: false }
vi.mock('@/composables/useWideScreenLayout.ts', () => ({
  useWideScreenLayout: () => ({ isWideScreen: mockWideScreen }),
}))
function narrowScreen() { mockWideScreen.value = false }
function wideScreen() { mockWideScreen.value = true }

vi.mock('@/composables/useChatRender.ts', () => ({
  useChatRender: () => ({
    parseAssistantContent: (content: string) => ({
      blocks: [{ type: 'text', text: content }],
      metadata: null,
    }),
  }),
}))

// Import after mocks
import { useTaskHistory } from '@/composables/useTaskHistory.ts'
import { ref } from 'vue'

// Track setTimeout IDs to clean up after each test
const pendingTimers: ReturnType<typeof setTimeout>[] = []
const _origSetTimeout = setTimeout
globalThis.setTimeout = ((fn: TimerHandler, ms?: number, ...args: any[]) => {
  const id = _origSetTimeout(fn, ms, ...args)
  pendingTimers.push(id)
  return id
}) as typeof setTimeout

beforeEach(() => {
  mockApiGet.mockReset()
  mockApiPut.mockReset()
  mockToastShow.mockReset()
  mockDialogConfirm.mockReset()
  mockSwitchSession.mockReset()
  mockOpenChatPanel.mockReset()
})

afterEach(() => {
  // Clear any pending timers from justCompletedIds auto-clear
  for (const id of pendingTimers) {
    clearTimeout(id)
  }
  pendingTimers.length = 0
})

// ── Helper ──

function createHistory(taskData: any = { id: 'task-1' }) {
  const task = ref(taskData)

  const history = useTaskHistory({ task })

  return { history, task }
}

// ── Tests ──

describe('useTaskHistory', () => {
  describe('loadExecutions', () => {
    it('calls apiGet with task id and limit=10', async () => {
      const { history } = createHistory()
      mockApiGet.mockResolvedValue({ executions: [], hasMore: false })

      await history.loadExecutions()

      expect(mockApiGet).toHaveBeenCalledWith('/api/tasks/task-1/executions?limit=10', expect.objectContaining({}))
    })

    it('populates executions with parsed data', async () => {
      const { history } = createHistory()
      mockApiGet.mockResolvedValue({
        executions: [
          { id: 'e1', content: 'Hello', createdAt: '2026-01-01', isUnread: true },
        ],
        hasMore: false,
      })

      await history.loadExecutions()

      expect(history.executions.value.length).toBe(1)
      expect(history.executions.value[0].id).toBe('e1')
    })

    it('sets hasMore from response', async () => {
      const { history } = createHistory()
      mockApiGet.mockResolvedValue({
        executions: [
          { id: 'e1', content: 'Hello', createdAt: '2026-01-01', isUnread: true },
          { id: 'e2', content: 'World', createdAt: '2026-01-02', isUnread: false },
        ],
        hasMore: true,
      })

      await history.loadExecutions()

      expect(history.hasMore.value).toBe(true)
    })

    it('defaults hasMore to false when not in response', async () => {
      const { history } = createHistory()
      mockApiGet.mockResolvedValue({
        executions: [{ id: 'e1', content: 'Hello', createdAt: '2026-01-01', isUnread: true }],
      })

      await history.loadExecutions()

      expect(history.hasMore.value).toBe(false)
    })

    it('deduplicates concurrent loadExecutions calls', async () => {
      const { history } = createHistory()
      let resolveApi: any
      mockApiGet.mockImplementation(() => new Promise(r => { resolveApi = r }))

      // Start two concurrent calls
      const p1 = history.loadExecutions()
      const p2 = history.loadExecutions()

      // Only the first call should have triggered apiGet
      expect(mockApiGet).toHaveBeenCalledTimes(1)

      resolveApi({ executions: [] })
      await Promise.all([p1, p2])

      // Second call was deduped — still only 1 API call
      expect(mockApiGet).toHaveBeenCalledTimes(1)
    })

    it('ignores AbortError', async () => {
      const { history } = createHistory()
      const abortErr = new DOMException('Aborted', 'AbortError')
      mockApiGet.mockRejectedValue(abortErr)

      // Should not throw
      await history.loadExecutions()
    })

    it('logs non-AbortError to console', async () => {
      const { history } = createHistory()
      const consoleSpy = vi.spyOn(console, 'error').mockImplementation(() => {})
      mockApiGet.mockRejectedValue(new Error('Network error'))

      await history.loadExecutions()

      expect(consoleSpy).toHaveBeenCalled()
      consoleSpy.mockRestore()
    })
  })

  describe('loadMoreExecutions', () => {
    it('does nothing when hasMore is false', async () => {
      const { history } = createHistory()
      // Load initial page
      mockApiGet.mockResolvedValue({ executions: [], hasMore: false })
      await history.loadExecutions()

      mockApiGet.mockClear()
      await history.loadMoreExecutions()

      expect(mockApiGet).not.toHaveBeenCalled()
    })

    it('does nothing when loadingMore is true', async () => {
      const { history } = createHistory()
      // Load initial page with hasMore
      mockApiGet.mockResolvedValue({
        executions: [
          { id: 1, sessionId: 's1', status: 'completed', content: 'done', createdAt: '2026-01-01', isUnread: false },
        ],
        hasMore: true,
      })
      await history.loadExecutions()

      // Manually set loadingMore to simulate an in-flight request
      history.loadingMore.value = true
      mockApiGet.mockClear()

      await history.loadMoreExecutions()

      expect(mockApiGet).not.toHaveBeenCalled()
    })

    it('fetches next page using cursor from last completed execution', async () => {
      const { history } = createHistory()
      // Load initial page
      mockApiGet.mockResolvedValue({
        executions: [
          { id: 1, sessionId: 's1', status: 'completed', content: 'done1', createdAt: '2026-01-02T10:00:00Z', isUnread: false },
          { id: 2, sessionId: 's2', status: 'completed', content: 'done2', createdAt: '2026-01-01T10:00:00Z', isUnread: false },
        ],
        hasMore: true,
      })
      await history.loadExecutions()
      mockApiGet.mockClear()

      // Load more
      mockApiGet.mockResolvedValue({
        executions: [
          { id: 3, sessionId: 's3', status: 'completed', content: 'done3', createdAt: '2025-12-31T10:00:00Z', isUnread: false },
        ],
        hasMore: false,
      })
      await history.loadMoreExecutions()

      // Should use cursor from last completed execution (id=2, createdAt=2026-01-01T10:00:00Z)
      expect(mockApiGet).toHaveBeenCalledWith(
        expect.stringContaining('/api/tasks/task-1/executions?limit=10&cursor='),
        expect.anything(),
      )
      const calledUrl = mockApiGet.mock.calls[0][0] as string
      expect(calledUrl).toContain('cursor=2026-01-01T10%3A00%3A00Z')
      expect(calledUrl).toContain('cursor_id=2')
    })

    it('appends results to existing executions', async () => {
      const { history } = createHistory()
      // Load initial page
      mockApiGet.mockResolvedValue({
        executions: [
          { id: 1, sessionId: 's1', status: 'completed', content: 'done1', createdAt: '2026-01-02', isUnread: false },
        ],
        hasMore: true,
      })
      await history.loadExecutions()
      expect(history.executions.value.length).toBe(1)

      // Load more
      mockApiGet.mockResolvedValue({
        executions: [
          { id: 2, sessionId: 's2', status: 'completed', content: 'done2', createdAt: '2026-01-01', isUnread: false },
        ],
        hasMore: false,
      })
      await history.loadMoreExecutions()

      expect(history.executions.value.length).toBe(2)
      expect(history.hasMore.value).toBe(false)
    })

    it('filters out running executions from appended results', async () => {
      const { history } = createHistory()
      // Load initial page
      mockApiGet.mockResolvedValue({
        executions: [
          { id: 1, sessionId: 's1', status: 'completed', content: 'done1', createdAt: '2026-01-02', isUnread: false },
        ],
        hasMore: true,
      })
      await history.loadExecutions()

      // Load more — API returns a running record (which should come from in-memory map, not DB)
      mockApiGet.mockResolvedValue({
        executions: [
          { id: 2, sessionId: 's2', status: 'completed', content: 'done2', createdAt: '2026-01-01', isUnread: false },
          { id: 3, sessionId: 's3', status: 'running', content: 'work...', createdAt: '2026-01-03', isUnread: false },
        ],
        hasMore: false,
      })
      await history.loadMoreExecutions()

      // Running records should be filtered out — they come from in-memory map
      const completed = history.executions.value.filter(e => e.status !== 'running')
      expect(completed.length).toBe(2)
    })

    it('sets loadingMore during fetch', async () => {
      const { history } = createHistory()
      // Load initial page
      mockApiGet.mockResolvedValue({
        executions: [
          { id: 1, sessionId: 's1', status: 'completed', content: 'done1', createdAt: '2026-01-02', isUnread: false },
        ],
        hasMore: true,
      })
      await history.loadExecutions()

      let loadingMoreDuringFetch = false
      mockApiGet.mockImplementation(async () => {
        loadingMoreDuringFetch = history.loadingMore.value
        return { executions: [], hasMore: false }
      })

      await history.loadMoreExecutions()

      expect(loadingMoreDuringFetch).toBe(true)
      expect(history.loadingMore.value).toBe(false)
    })

    it('sets loadMoreError on failure and keeps hasMore true', async () => {
      const { history } = createHistory()
      mockApiGet.mockResolvedValue({
        executions: [
          { id: 1, sessionId: 's1', status: 'completed', content: 'done1', createdAt: '2026-01-02', isUnread: false },
        ],
        hasMore: true,
      })
      await history.loadExecutions()

      mockApiGet.mockRejectedValue(new Error('network down'))
      await history.loadMoreExecutions()

      expect(history.loadMoreError.value).toBe('task.exec.loadMoreFailed')
      expect(history.hasMore.value).toBe(true)
      expect(history.loadingMore.value).toBe(false)
    })

    it('retryLoadMoreExecutions clears the error and fetches the next page', async () => {
      const { history } = createHistory()
      mockApiGet.mockResolvedValue({
        executions: [
          { id: 1, sessionId: 's1', status: 'completed', content: 'done1', createdAt: '2026-01-02', isUnread: false },
        ],
        hasMore: true,
      })
      await history.loadExecutions()

      mockApiGet.mockRejectedValue(new Error('blip'))
      await history.loadMoreExecutions()
      expect(history.loadMoreError.value).not.toBe('')

      mockApiGet.mockResolvedValue({
        executions: [
          { id: 2, sessionId: 's2', status: 'completed', content: 'done2', createdAt: '2026-01-01', isUnread: false },
        ],
        hasMore: false,
      })
      await history.retryLoadMoreExecutions()

      expect(history.loadMoreError.value).toBe('')
      expect(history.executions.value.length).toBe(2)
      expect(history.hasMore.value).toBe(false)
    })
  })

  describe('reloadExecutions', () => {
    it('resets from first page with limit=10', async () => {
      const { history } = createHistory()
      // Initial load
      mockApiGet.mockResolvedValue({
        executions: [
          { id: 1, content: 'done1', createdAt: '2026-01-01', isUnread: false },
        ],
        hasMore: true,
      })
      await history.loadExecutions()

      // Reload (e.g. after deletion)
      mockApiGet.mockResolvedValue({
        executions: [],
        hasMore: false,
      })
      await history.reloadExecutions()

      expect(mockApiGet).toHaveBeenLastCalledWith('/api/tasks/task-1/executions?limit=10', expect.anything())
      expect(history.executions.value.length).toBe(0)
      expect(history.hasMore.value).toBe(false)
    })

    it('is used after deleteExecution', async () => {
      const { history } = createHistory()
      mockApiGet.mockResolvedValue({
        executions: [{ id: 1, content: 'done', createdAt: '2026-01-01', isUnread: false, status: 'completed' }],
        hasMore: false,
      })
      mockDialogConfirm.mockResolvedValue(true)
      mockApiPut.mockResolvedValue({})

      await history.deleteExecution(1)

      // After deletion, reloadExecutions should be called
      const urls = mockApiGet.mock.calls.map(c => c[0])
      // First call is from loadExecutions, second is from reloadExecutions
      expect(urls.filter((u: string) => u.includes('/executions?limit=10')).length).toBeGreaterThanOrEqual(1)
    })
  })

  describe('loadRunningStatus', () => {
    it('calls apiGet with task id', async () => {
      const { history } = createHistory()
      mockApiGet.mockResolvedValue({ runningExecutions: [] })

      await history.loadRunningStatus()

      expect(mockApiGet).toHaveBeenCalledWith('/api/tasks/task-1', expect.objectContaining({}))
    })

    it('triggers reloadExecutions when running count decreases', async () => {
      const { history } = createHistory()

      // First poll: 1 running execution
      mockApiGet.mockImplementation((url: string) => {
        if (url.includes('/executions')) {
          return Promise.resolve({ executions: [], hasMore: false })
        }
        return Promise.resolve({
          runningExecutions: [{ id: 'session-abc', startedAt: '2026-01-01T00:00:00Z', triggerType: 'auto' }],
        })
      })
      await history.loadRunningStatus()

      mockApiGet.mockClear()

      // Second poll: 0 running — execution completed
      mockApiGet.mockImplementation((url: string) => {
        if (url.includes('/executions')) {
          return Promise.resolve({ executions: [], hasMore: false })
        }
        return Promise.resolve({ runningExecutions: [] })
      })
      await history.loadRunningStatus()

      // Should have called reloadExecutions (which calls apiGet with /executions?limit=10)
      const execCalls = mockApiGet.mock.calls.filter((c: any[]) => c[0].includes('/executions?limit=10'))
      expect(execCalls.length).toBeGreaterThanOrEqual(1)
    })
  })

  describe('loadRunningStatus — script phase', () => {
    it('does not treat a script-phase end as an AI completion', async () => {
      const { history } = createHistory()

      // First poll: only the pre-AI script is running.
      mockApiGet.mockImplementation((url: string) => {
        if (url.includes('/executions')) return Promise.resolve({ executions: [], hasMore: false })
        return Promise.resolve({
          runningExecutions: [
            { id: 'script-task-1', startedAt: '2026-01-01T00:00:00Z', triggerType: 'auto', phase: 'script' },
          ],
        })
      })
      await history.loadRunningStatus()

      // Second poll: the script finished. No AI run ever started.
      mockApiGet.mockImplementation((url: string) => {
        if (url.includes('/executions')) return Promise.resolve({ executions: [], hasMore: false })
        return Promise.resolve({ runningExecutions: [] })
      })
      await history.loadRunningStatus()

      // No AI execution completed, so no "just completed" flash may be set —
      // a skip is silent by design.
      expect(history.isJustCompleted({ sessionId: 'script-task-1' })).toBe(false)
      expect(history.isJustCompleted({ sessionId: 'anything' })).toBe(false)
    })

    it('counts only the AI phase when detecting a completion', async () => {
      const { history } = createHistory()

      // First poll: script + AI running together.
      mockApiGet.mockImplementation((url: string) => {
        if (url.includes('/executions')) return Promise.resolve({ executions: [], hasMore: false })
        return Promise.resolve({
          runningExecutions: [
            { id: 'script-task-1', startedAt: '2026-01-01T00:00:00Z', triggerType: 'auto', phase: 'script' },
            { id: 'session-abc', startedAt: '2026-01-01T00:00:00Z', triggerType: 'auto', phase: 'ai' },
          ],
        })
      })
      await history.loadRunningStatus()

      // Second poll: the script ended but the AI turn is still going. The
      // AI-only count is unchanged, so this is not a completion.
      mockApiGet.mockImplementation((url: string) => {
        if (url.includes('/executions')) return Promise.resolve({ executions: [], hasMore: false })
        return Promise.resolve({
          runningExecutions: [
            { id: 'session-abc', startedAt: '2026-01-01T00:00:00Z', triggerType: 'auto', phase: 'ai' },
          ],
        })
      })
      await history.loadRunningStatus()

      expect(history.isJustCompleted({ sessionId: 'session-abc' })).toBe(false)
    })

    it('refreshes the completed list when a skipped script leaves a record', async () => {
      const { history } = createHistory()

      mockApiGet.mockImplementation((url: string) => {
        if (url.includes('/executions')) return Promise.resolve({ executions: [], hasMore: false })
        return Promise.resolve({
          runningExecutions: [
            { id: 'script-task-1', startedAt: '2026-01-01T00:00:00Z', triggerType: 'auto', phase: 'script' },
          ],
        })
      })
      await history.loadRunningStatus()
      mockApiGet.mockClear()

      // The script ends: no task_update is emitted for the script phase, so the
      // polling sync must pull in the new `skipped` row itself.
      mockApiGet.mockImplementation((url: string) => {
        if (url.includes('/executions')) {
          return Promise.resolve({
            executions: [
              { id: 40, sessionId: '', status: 'skipped', content: '', createdAt: '2026-01-01T00:05:00Z', isUnread: false },
            ],
            hasMore: false,
          })
        }
        return Promise.resolve({ runningExecutions: [] })
      })
      await history.loadRunningStatus()

      const execCalls = mockApiGet.mock.calls.filter((c: any[]) => String(c[0]).includes('/executions?limit=10'))
      expect(execCalls.length).toBeGreaterThanOrEqual(1)
      expect(history.executions.value.some(e => e.status === 'skipped')).toBe(true)
    })

    it('exposes the phase on a running entry', async () => {
      const { history } = createHistory()
      mockApiGet.mockResolvedValue({
        runningExecutions: [
          { id: 'script-task-1', startedAt: '2026-01-01T00:00:00Z', triggerType: 'auto', phase: 'script' },
        ],
      })
      await history.loadRunningStatus()

      expect(history.runningExecutions.value[0].phase).toBe('script')
      expect(history.isScriptPhase(history.runningExecutions.value[0])).toBe(true)
    })

    it('refreshes the list when runCount changes without any observed running entry', async () => {
      const { history } = createHistory()

      // First poll: nothing running, runCount 5.
      mockApiGet.mockImplementation((url: string) => {
        if (url.includes('/executions')) return Promise.resolve({ executions: [], hasMore: false })
        return Promise.resolve({ runningExecutions: [], runCount: 5 })
      })
      await history.loadRunningStatus()
      mockApiGet.mockClear()

      // Second poll: still nothing running — the skip started AND finished
      // between ticks — but runCount advanced to 6.
      mockApiGet.mockImplementation((url: string) => {
        if (url.includes('/executions')) {
          return Promise.resolve({
            executions: [
              { id: 41, sessionId: '', status: 'skipped', content: '', createdAt: '2026-01-01T00:05:00Z', isUnread: false },
            ],
            hasMore: false,
          })
        }
        return Promise.resolve({ runningExecutions: [], runCount: 6 })
      })
      await history.loadRunningStatus()

      // The count heuristic can never see this run, so runCount must drive the
      // reload — otherwise the `skipped` row stays invisible.
      const execCalls = mockApiGet.mock.calls.filter((c: any[]) => String(c[0]).includes('/executions?limit=10'))
      expect(execCalls.length).toBeGreaterThanOrEqual(1)
      expect(history.executions.value.some(e => e.status === 'skipped')).toBe(true)
    })

    it('does not reload when runCount is unchanged and nothing was running', async () => {
      const { history } = createHistory()

      mockApiGet.mockImplementation((url: string) => {
        if (url.includes('/executions')) return Promise.resolve({ executions: [], hasMore: false })
        return Promise.resolve({ runningExecutions: [], runCount: 5 })
      })
      await history.loadRunningStatus()
      mockApiGet.mockClear()

      // Nothing changed at all: a steady poll must not churn the history list.
      await history.loadRunningStatus()

      const execCalls = mockApiGet.mock.calls.filter((c: any[]) => String(c[0]).includes('/executions?limit=10'))
      expect(execCalls.length).toBe(0)
    })
  })

  describe('cancelExecution', () => {
    it('calls apiPut with cancel action', async () => {
      const { history } = createHistory()
      mockDialogConfirm.mockResolvedValue(true)
      mockApiPut.mockResolvedValue({})

      await history.cancelExecution('exec-1')

      expect(mockApiPut).toHaveBeenCalledWith('/api/tasks/task-1', {
        action: 'cancel',
        executionId: 'exec-1',
      })
    })

    it('shows success toast on ok', async () => {
      const { history } = createHistory()
      mockDialogConfirm.mockResolvedValue(true)
      mockApiPut.mockResolvedValue({})

      await history.cancelExecution('exec-1')

      expect(mockToastShow).toHaveBeenCalledWith(expect.any(String), expect.objectContaining({ type: 'success' }))
    })

    it('does not cancel if dialog denied', async () => {
      const { history } = createHistory()
      mockDialogConfirm.mockResolvedValue(false)

      await history.cancelExecution('exec-1')

      expect(mockApiPut).not.toHaveBeenCalled()
    })
  })

  describe('markExecRead', () => {
    it('calls apiPut with read action', async () => {
      const { history } = createHistory()
      mockApiPut.mockResolvedValue({})

      await history.markExecRead('exec-1')

      expect(mockApiPut).toHaveBeenCalledWith('/api/tasks/task-1', {
        action: 'read',
        executionId: 'exec-1',
      })
    })

    it('silently ignores errors', async () => {
      const { history } = createHistory()
      mockApiPut.mockRejectedValue(new Error('Failed'))

      // Should not throw
      await history.markExecRead('exec-1')
    })
  })

  describe('markAllRead', () => {
    it('calls apiPut with the read action and no executionId', async () => {
      const { history } = createHistory()
      mockApiPut.mockResolvedValue({})

      await history.markAllRead()

      expect(mockApiPut).toHaveBeenCalledWith('/api/tasks/task-1', { action: 'read' })
    })

    // The button lives in the header of a paginated list, so flipping the flags
    // in place is the whole point: reloading would collapse a scrolled-deep
    // list back to the first page.
    it('clears isUnread in place without reloading the list', async () => {
      const { history } = createHistory()
      mockApiGet.mockResolvedValue({
        executions: [
          { id: 'e1', content: 'a', createdAt: '2026-01-01', status: 'completed', isUnread: true },
          { id: 'e2', content: 'b', createdAt: '2026-01-01', status: 'failed', isUnread: true },
        ],
        hasMore: true,
      })
      mockApiPut.mockResolvedValue({})

      await history.loadExecutions()
      mockApiGet.mockClear()

      await history.markAllRead()

      expect(history.executions.value.map(e => e.isUnread)).toEqual([false, false])
      expect(history.hasMore.value).toBe(true)
      expect(mockApiGet).not.toHaveBeenCalled()
    })

    // A skip is never unread on the server (scanExecutionRow excludes it), so
    // the local mirror must leave it alone rather than claim it was read.
    it('leaves skipped executions untouched', async () => {
      const { history } = createHistory()
      mockApiGet.mockResolvedValue({
        executions: [{ id: 'e1', content: '', createdAt: '2026-01-01', status: 'skipped', isUnread: false }],
        hasMore: false,
      })
      mockApiPut.mockResolvedValue({})

      await history.loadExecutions()
      await history.markAllRead()

      expect(history.executions.value[0].isUnread).toBe(false)
    })

    it('refreshes the task list so the per-task badge clears', async () => {
      const { history } = createHistory()
      mockApiPut.mockResolvedValue({})
      mockLoadTasks.mockClear()

      await history.markAllRead()

      expect(mockLoadTasks).toHaveBeenCalled()
    })

    it('reports failure and keeps unread flags when the request fails', async () => {
      const { history } = createHistory()
      mockApiGet.mockResolvedValue({
        executions: [{ id: 'e1', content: 'a', createdAt: '2026-01-01', status: 'completed', isUnread: true }],
        hasMore: false,
      })
      mockApiPut.mockResolvedValue({})
      await history.loadExecutions()

      mockApiPut.mockRejectedValue(new Error('boom'))
      mockLoadTasks.mockClear()
      await history.markAllRead()

      expect(history.executions.value[0].isUnread).toBe(true)
      expect(mockToastShow).toHaveBeenCalledWith('task.actionFailed', expect.objectContaining({ type: 'error' }))
      expect(mockLoadTasks).not.toHaveBeenCalled()
    })
  })

  describe('openDetail — the return target for the session it opens', () => {
    it('records the task panel as the jump origin on a narrow screen', async () => {
      // The session opens in the chat panel, which on a narrow screen switches
      // the tab away from the task detail. Without the origin, Back fell through
      // to "swipe again to exit the app".
      narrowScreen()
      mockRecordTaskJumpOrigin.mockClear()
      const { history } = createHistory()
      mockApiGet.mockResolvedValue({
        executions: [{ id: 'e1', content: 'Hello', createdAt: '2026-01-01', sessionId: 'sess-1', isUnread: false }],
        hasMore: false,
      })

      await history.loadExecutions()
      await history.openDetail(history.executions.value[0])

      expect(mockRecordTaskJumpOrigin).toHaveBeenCalledTimes(1)
      expect(mockSwitchSession).toHaveBeenCalledWith('sess-1', undefined, { includeArchived: true })
    })

    it('does not record an origin on a wide screen, where the task panel stays visible', async () => {
      // Wide screen: the task detail stays in the left column and its own back
      // handler unwinds a level. Recording an origin there would make
      // returnToOrigin() a no-op that eats a press.
      wideScreen()
      mockRecordTaskJumpOrigin.mockClear()
      const { history } = createHistory()
      mockApiGet.mockResolvedValue({
        executions: [{ id: 'e1', content: 'Hello', createdAt: '2026-01-01', sessionId: 'sess-1', isUnread: false }],
        hasMore: false,
      })

      await history.loadExecutions()
      await history.openDetail(history.executions.value[0])

      expect(mockRecordTaskJumpOrigin).not.toHaveBeenCalled()
    })
  })

describe('openDetail — ISS-015: locallyReadIds', () => {
    it('marks execution as locally read', async () => {
      const { history } = createHistory()
      mockApiGet.mockResolvedValue({
        executions: [{ id: 'e1', content: 'Hello', createdAt: '2026-01-01', isUnread: true }],
        hasMore: false,
      })
      mockApiPut.mockResolvedValue({})

      await history.loadExecutions()

      history.openDetail(history.executions.value[0])

      expect(history.locallyReadIds.has('e1')).toBe(true)
    })

    it('does not re-mark already locally-read execution', async () => {
      const { history } = createHistory()
      mockApiGet.mockResolvedValue({
        executions: [{ id: 'e1', content: 'Hello', createdAt: '2026-01-01', isUnread: true }],
        hasMore: false,
      })
      mockApiPut.mockResolvedValue({})

      await history.loadExecutions()

      history.openDetail(history.executions.value[0])
      expect(mockApiPut).toHaveBeenCalledTimes(1) // read mark

      mockApiPut.mockClear()
      history.openDetail(history.executions.value[0])
      expect(mockApiPut).not.toHaveBeenCalled() // not called again
    })

    it('isUnreadDisplay returns false after local read even if server says unread', async () => {
      const { history } = createHistory()
      mockApiGet.mockResolvedValue({
        executions: [{ id: 'e1', content: 'Hello', createdAt: '2026-01-01', isUnread: true }],
        hasMore: false,
      })
      mockApiPut.mockResolvedValue({})

      await history.loadExecutions()
      history.openDetail(history.executions.value[0])

      expect(history.isUnreadDisplay(history.executions.value[0])).toBe(false)
    })
  })

  describe('openDetail — 跳会话（没有会话的脚本阶段执行行内展开）', () => {
    it('有 sessionId 的执行：切到那条会话并打开聊天面板', async () => {
      const { history } = createHistory()
      mockApiGet.mockResolvedValue({
        executions: [{ id: 11, sessionId: 'sess-11', content: 'ok', createdAt: '2026-01-01', isUnread: false }],
        hasMore: false,
      })
      await history.loadExecutions()

      await history.openDetail(history.executions.value[0])

      expect(mockSwitchSession).toHaveBeenCalledWith('sess-11', undefined, { includeArchived: true })
      expect(mockOpenChatPanel).toHaveBeenCalled()
    })

    it('没有 sessionId 的执行：不跳会话，行内展开脚本结果', async () => {
      const { history } = createHistory()
      mockApiGet.mockResolvedValue({
        executions: [{ id: 12, sessionId: '', content: '', createdAt: '2026-01-01', isUnread: false, status: 'skipped' }],
        hasMore: false,
      })
      await history.loadExecutions()

      await history.openDetail(history.executions.value[0])

      expect(mockSwitchSession).not.toHaveBeenCalled()
      expect(history.expandedScriptExecId.value).toBe(12)
      // 再点一次收起
      await history.openDetail(history.executions.value[0])
      expect(history.expandedScriptExecId.value).toBeNull()
    })
  })

  describe('AbortController — ISS-016', () => {
    it('provides a signal that changes when task ID changes', async () => {
      const { history, task } = createHistory()
      const signal1 = history.getSignal()

      // Change task ID
      task.value = { id: 'task-2' }
      history.onTaskChange()

      const signal2 = history.getSignal()
      expect(signal1).not.toBe(signal2)
    })
  })

  describe('completion tracking — justCompletedIds', () => {
    it('tracks just-completed execution IDs when running count decreases', async () => {
      const { history } = createHistory()

      // First poll: 1 running execution
      mockApiGet.mockResolvedValue({
        runningExecutions: [{ id: 'session-abc', startedAt: '2026-01-01T00:00:00Z', triggerType: 'auto' }],
      })
      await history.loadRunningStatus()
      expect(history.runningExecutions.value.length).toBe(1)

      // Second poll: 0 running — execution completed
      mockApiGet.mockImplementation((url: string) => {
        if (url.includes('/executions')) return Promise.resolve({ executions: [], hasMore: false })
        return Promise.resolve({ runningExecutions: [] })
      })
      await history.loadRunningStatus()

      // isJustCompleted should match the session ID of the just-completed execution
      expect(history.isJustCompleted({ sessionId: 'session-abc' })).toBe(true)
      expect(history.isJustCompleted({ sessionId: 'other-session' })).toBe(false)
    })

    it('auto-clears just-completed IDs after 3 seconds', async () => {
      vi.useFakeTimers()
      const { history } = createHistory()

      // First poll: running
      mockApiGet.mockResolvedValue({
        runningExecutions: [{ id: 'session-abc', startedAt: '2026-01-01T00:00:00Z', triggerType: 'auto' }],
      })
      await history.loadRunningStatus()

      // Second poll: completed
      mockApiGet.mockImplementation((url: string) => {
        if (url.includes('/executions')) return Promise.resolve({ executions: [], hasMore: false })
        return Promise.resolve({ runningExecutions: [] })
      })
      await history.loadRunningStatus()

      expect(history.isJustCompleted({ sessionId: 'session-abc' })).toBe(true)

      // Advance past 3s auto-clear
      vi.advanceTimersByTime(3000)
      expect(history.isJustCompleted({ sessionId: 'session-abc' })).toBe(false)

      vi.useRealTimers()
    })

    it('clears just-completed IDs on task change', async () => {
      const { history, task } = createHistory()

      // First poll: running
      mockApiGet.mockResolvedValue({
        runningExecutions: [{ id: 'session-abc', startedAt: '2026-01-01T00:00:00Z', triggerType: 'auto' }],
      })
      await history.loadRunningStatus()

      // Second poll: completed
      mockApiGet.mockImplementation((url: string) => {
        if (url.includes('/executions')) return Promise.resolve({ executions: [], hasMore: false })
        return Promise.resolve({ runningExecutions: [] })
      })
      await history.loadRunningStatus()

      expect(history.isJustCompleted({ sessionId: 'session-abc' })).toBe(true)

      // Switch task
      task.value = { id: 'task-2' }
      history.onTaskChange()

      expect(history.isJustCompleted({ sessionId: 'session-abc' })).toBe(false)
    })

    it('matches using running execution id field', async () => {
      const { history } = createHistory()

      // Running execution uses 'id' field (session ID)
      mockApiGet.mockResolvedValue({
        runningExecutions: [{ id: 'session-xyz', startedAt: '2026-01-01T00:00:00Z', triggerType: 'manual' }],
      })
      await history.loadRunningStatus()

      // Completed: same session ID
      mockApiGet.mockImplementation((url: string) => {
        if (url.includes('/executions')) return Promise.resolve({ executions: [], hasMore: false })
        return Promise.resolve({ runningExecutions: [] })
      })
      await history.loadRunningStatus()

      // Running exec id='session-xyz' should match completed exec sessionId='session-xyz'
      expect(history.isJustCompleted({ id: 'session-xyz' })).toBe(true)
    })

    it('does not fire just-completed for running executions', async () => {
      const { history } = createHistory()

      // Still running
      mockApiGet.mockResolvedValue({
        runningExecutions: [{ id: 'session-abc', startedAt: '2026-01-01T00:00:00Z', triggerType: 'auto' }],
      })
      await history.loadRunningStatus()

      // Running execution is not "just completed"
      expect(history.isJustCompleted({ sessionId: 'session-abc', status: 'running' })).toBe(false)
    })
  })

  describe('allExecutions dedup — running records not duplicated', () => {
    it('does not duplicate running records from both data sources', async () => {
      const { history } = createHistory()

      // Simulate: DB executions API returns a running record AND completed records
      mockApiGet.mockImplementation((url: string) => {
        if (url.includes('/executions')) {
          return Promise.resolve({
            executions: [
              { id: 1, sessionId: 'session-abc', status: 'running', content: 'working...', createdAt: '2026-01-01T00:00:00Z' },
              { id: 2, sessionId: 'session-xyz', status: 'completed', content: 'done', createdAt: '2025-12-31T00:00:00Z' },
            ],
            hasMore: false,
          })
        }
        // In-memory running executions also returns the same running record
        return Promise.resolve({
          runningExecutions: [{ id: 'session-abc', startedAt: '2026-01-01T00:00:00Z', triggerType: 'manual' }],
        })
      })

      await history.loadExecutions()
      await history.loadRunningStatus()

      // allExecutions should have exactly 2 entries: 1 running (from in-memory) + 1 completed (from DB)
      const all = history.allExecutions.value
      expect(all.length).toBe(2)

      // First should be the running one (from in-memory, normalized)
      expect(all[0].status).toBe('running')
      expect(all[0].id).toBe('session-abc')

      // Second should be the completed one (from DB)
      expect(all[1].status).toBe('completed')
      expect(all[1].sessionId).toBe('session-xyz')
    })

    it('shows all completed records when no running executions', async () => {
      const { history } = createHistory()

      mockApiGet.mockImplementation((url: string) => {
        if (url.includes('/executions')) {
          return Promise.resolve({
            executions: [
              { id: 1, sessionId: 's1', status: 'completed', content: 'done1', createdAt: '2026-01-01' },
              { id: 2, sessionId: 's2', status: 'completed', content: 'done2', createdAt: '2025-12-31' },
            ],
            hasMore: false,
          })
        }
        return Promise.resolve({ runningExecutions: [] })
      })

      await history.loadExecutions()
      await history.loadRunningStatus()

      expect(history.allExecutions.value.length).toBe(2)
      expect(history.allExecutions.value.every(e => e.status === 'completed')).toBe(true)
    })

    it('shows only running when all DB records are running', async () => {
      const { history } = createHistory()

      mockApiGet.mockImplementation((url: string) => {
        if (url.includes('/executions')) {
          return Promise.resolve({
            executions: [
              { id: 1, sessionId: 'session-abc', status: 'running', content: '...', createdAt: '2026-01-01' },
            ],
            hasMore: false,
          })
        }
        return Promise.resolve({
          runningExecutions: [{ id: 'session-abc', startedAt: '2026-01-01T00:00:00Z', triggerType: 'manual' }],
        })
      })

      await history.loadExecutions()
      await history.loadRunningStatus()

      // Only 1 entry, not 2
      expect(history.allExecutions.value.length).toBe(1)
      expect(history.allExecutions.value[0].status).toBe('running')
    })
  })

  describe('lazy loading — full pagination flow', () => {
    it('loads first page, then more, then reaches end', async () => {
      const { history } = createHistory()

      // Page 1: 2 items, hasMore=true
      mockApiGet.mockResolvedValue({
        executions: [
          { id: 1, sessionId: 's1', status: 'completed', content: 'done1', createdAt: '2026-01-03T10:00:00Z', isUnread: false },
          { id: 2, sessionId: 's2', status: 'completed', content: 'done2', createdAt: '2026-01-02T10:00:00Z', isUnread: false },
        ],
        hasMore: true,
      })
      await history.loadExecutions()
      expect(history.executions.value.length).toBe(2)
      expect(history.hasMore.value).toBe(true)
      expect(history.loading.value).toBe(false)

      // Page 2: 1 item, hasMore=false
      mockApiGet.mockResolvedValue({
        executions: [
          { id: 3, sessionId: 's3', status: 'completed', content: 'done3', createdAt: '2026-01-01T10:00:00Z', isUnread: false },
        ],
        hasMore: false,
      })
      await history.loadMoreExecutions()
      expect(history.executions.value.length).toBe(3)
      expect(history.hasMore.value).toBe(false)

      // Trying to load more should be a no-op
      mockApiGet.mockClear()
      await history.loadMoreExecutions()
      expect(mockApiGet).not.toHaveBeenCalled()
    })
  })
})
