import { describe, it, expect, vi, beforeEach, afterEach } from 'vitest'
import { mount } from '@vue/test-utils'
import { nextTick, ref } from 'vue'
import TaskHistoryTab from '../TaskHistoryTab.vue'

// ── Mocks ──
vi.mock('vue-i18n', () => ({
  useI18n: () => ({ t: (key: string) => key }),
}))

vi.mock('@/i18n', () => ({
  default: {
    global: {
      t: (key: string) => key,
      locale: { value: 'en' },
    },
  },
}))

vi.mock('lucide-vue-next', () => {
  const stub = (name: string) => ({
    name,
    props: { size: Number },
    template: `<svg :data-icon="'${name}'" />`,
  })
  return {
    Square: stub('Square'),
    Loader2: stub('Loader2'),
    LoaderCircle: stub('LoaderCircle'),
    History: stub('History'),
    Trash2: stub('Trash2'),
    Zap: stub('Zap'),
  }
})

vi.mock('@/composables/useGlobalEvents', () => ({
  useGlobalEvents: () => ({ onEvent: vi.fn(() => vi.fn()) }),
}))

// Controllable refs so the test can drive list growth / hasMore / failure.
const mockLoading = ref(false)
const mockLoadingMore = ref(false)
const mockHasMore = ref(true)
const mockLoadMoreError = ref('')
const mockExecutions = ref<any[]>([])
const mockLoadExecutions = vi.fn().mockResolvedValue(undefined)
const mockLoadMoreExecutions = vi.fn()
const mockRetryLoadMoreExecutions = vi.fn()

vi.mock('@/composables/useTaskHistory.ts', () => ({
  useTaskHistory: () => ({
    loading: mockLoading,
    loadingMore: mockLoadingMore,
    hasMore: mockHasMore,
    loadMoreError: mockLoadMoreError,
    allExecutions: mockExecutions,
    isRunning: () => false,
    isScriptPhase: () => false,
    isJustCompleted: () => false,
    loadExecutions: mockLoadExecutions,
    loadMoreExecutions: mockLoadMoreExecutions,
    retryLoadMoreExecutions: mockRetryLoadMoreExecutions,
    loadRunningStatus: vi.fn().mockResolvedValue(undefined),
    cancelExecution: vi.fn(),
    deleteExecution: vi.fn(),
    deleteAllExecutions: vi.fn(),
    markAllRead: vi.fn(),
    openDetail: vi.fn(),
    isUnreadDisplay: () => false,
    onTaskChange: vi.fn(),
  }),
}))

vi.mock('@/utils/format.ts', () => ({
  formatDuration: (ms: number) => `${ms}ms`,
  formatDateTime: (date: string) => `T:${date}`,
}))

// IntersectionObserver stub: records each created observer and its callback.
const mockObserve = vi.fn()
const mockDisconnect = vi.fn()
let observerCallbacks: Array<(entries: IntersectionObserverEntry[]) => void> = []

beforeEach(() => {
  mockLoading.value = false
  mockLoadingMore.value = false
  mockHasMore.value = true
  mockLoadMoreError.value = ''
  mockExecutions.value = [{ id: 1, status: 'completed', createdAt: '2026-01-01', content: 'done', isUnread: false }]
  mockLoadExecutions.mockClear()
  mockLoadMoreExecutions.mockClear()
  mockRetryLoadMoreExecutions.mockClear()
  mockObserve.mockClear()
  mockDisconnect.mockClear()
  observerCallbacks = []
  vi.stubGlobal('IntersectionObserver', class {
    callback: (entries: IntersectionObserverEntry[]) => void
    constructor(cb: (entries: IntersectionObserverEntry[]) => void) {
      this.callback = cb
      observerCallbacks.push(cb)
    }
    observe = mockObserve
    disconnect = mockDisconnect
  })
})

afterEach(() => {
  vi.unstubAllGlobals()
})

function mountTab() {
  return mount(TaskHistoryTab, { props: { task: { id: 7 } } })
}

describe('TaskHistoryTab infinite scroll re-arm', () => {
  it('re-arms after a page is appended so a second page can load', async () => {
    const wrapper = mountTab()
    await nextTick()
    await nextTick()
    await nextTick()

    expect(observerCallbacks.length).toBeGreaterThan(0)
    observerCallbacks[observerCallbacks.length - 1]([{ isIntersecting: true } as IntersectionObserverEntry])
    expect(mockLoadMoreExecutions).toHaveBeenCalledTimes(1)

    // Page arrives: list grows, loadingMore flips back to false. Without a
    // re-arm here the sentinel stays disarmed and the second page is never
    // requested.
    mockObserve.mockClear()
    mockLoadingMore.value = true
    await nextTick()
    mockExecutions.value = [...mockExecutions.value, { id: 2, status: 'completed', createdAt: '2026-01-01', content: 'done', isUnread: false }]
    mockLoadingMore.value = false
    await nextTick()
    await nextTick()

    expect(mockObserve).toHaveBeenCalled()
    observerCallbacks[observerCallbacks.length - 1]([{ isIntersecting: true } as IntersectionObserverEntry])
    expect(mockLoadMoreExecutions).toHaveBeenCalledTimes(2)
    wrapper.unmount()
  })

  it('disarms instead of re-arming when the append failed', async () => {
    const wrapper = mountTab()
    await nextTick()
    await nextTick()
    await nextTick()

    observerCallbacks[observerCallbacks.length - 1]([{ isIntersecting: true } as IntersectionObserverEntry])
    expect(mockLoadMoreExecutions).toHaveBeenCalledTimes(1)

    // Failure: loadMoreError is set, the list did not grow. Re-arming would
    // immediately report the still-visible sentinel and loop forever.
    // (In the real flow the composable sets loadMoreError and clears
    // loadingMore in the same tick, so the watcher only ever sees the failed
    // state.)
    mockObserve.mockClear()
    mockDisconnect.mockClear()
    mockLoadingMore.value = false
    mockLoadMoreError.value = 'task.exec.loadMoreFailed'
    await nextTick()
    await nextTick()

    expect(mockObserve).not.toHaveBeenCalled()
    expect(wrapper.find('.history-load-more-error').exists()).toBe(true)
    wrapper.unmount()
  })

  it('offers a retry button that calls retryLoadMoreExecutions', async () => {
    mockLoadMoreError.value = 'task.exec.loadMoreFailed'
    const wrapper = mountTab()
    await nextTick()

    const retry = wrapper.find('.history-load-more-retry')
    expect(retry.exists()).toBe(true)
    await retry.trigger('click')
    expect(mockRetryLoadMoreExecutions).toHaveBeenCalledTimes(1)
    wrapper.unmount()
  })
})
