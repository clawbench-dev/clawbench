import { describe, it, expect, vi, beforeEach, afterEach } from 'vitest'
import { defineComponent, nextTick, ref } from 'vue'
import { mount, flushPromises } from '@vue/test-utils'

/**
 * workflow_run_update 事件订阅（runUpdates.ts）与运行详情的刷新（useRunPolling.ts）。
 *
 * 这两处是本次「轮询 → WebSocket 事件」改造最容易回退的地方：卸载后是否真的
 * 摘掉监听、防抖是否合并、是否只刷新自己那条运行、重连是否补拉。
 */
const handlers: Array<(event: string, data: unknown) => void> = []
const offSpy = vi.fn()

vi.mock('@/composables/useGlobalEvents', () => ({
  useGlobalEvents: () => ({
    onEvent: (h: (event: string, data: unknown) => void) => {
      handlers.push(h)
      return () => {
        offSpy()
        const i = handlers.indexOf(h)
        if (i >= 0) handlers.splice(i, 1)
      }
    },
  }),
}))

const mockGetRun = vi.fn()
vi.mock('@/components/workflow/api', async (importOriginal) => {
  const actual = await importOriginal<typeof import('@/components/workflow/api')>()
  return { ...actual, getRun: (id: string) => mockGetRun(id) }
})

import { useWorkflowRunUpdates } from '@/components/workflow/runUpdates'
import { useRunPolling } from '@/components/workflow/useRunPolling'

function emitEvent(event: string, data?: unknown) {
  for (const h of [...handlers]) h(event, data)
}

describe('useWorkflowRunUpdates', () => {
  beforeEach(() => {
    handlers.length = 0
    offSpy.mockClear()
  })

  it('delivers workflow_run_update payloads and ignores other events', () => {
    const seen: unknown[] = []
    const off = useWorkflowRunUpdates((u) => seen.push(u))
    emitEvent('session_update', { session_id: 's1' })
    emitEvent('workflow_run_update', { run_id: 'r1', workflow_id: 'wf', session_id: 's1', status: 'running' })
    expect(seen).toEqual([{ run_id: 'r1', workflow_id: 'wf', session_id: 's1', status: 'running' }])
    off()
  })

  it('passes null on a WS reconnect (catch-up) and drops malformed payloads', () => {
    const seen: unknown[] = []
    const off = useWorkflowRunUpdates((u) => seen.push(u))
    window.dispatchEvent(new CustomEvent('clawbench-reconnect'))
    expect(seen).toEqual([null])
    // 没有 data 的坏载荷：忽略，不当作重连。
    emitEvent('workflow_run_update', null)
    expect(seen).toEqual([null])
    off()
  })

  it('unsubscribes both the event handler and the reconnect listener', () => {
    const seen: unknown[] = []
    const off = useWorkflowRunUpdates((u) => seen.push(u))
    expect(handlers.length).toBe(1)
    off()
    expect(offSpy).toHaveBeenCalledTimes(1)
    expect(handlers.length).toBe(0)
    emitEvent('workflow_run_update', { run_id: 'r1', workflow_id: 'wf', session_id: 's1', status: 'running' })
    window.dispatchEvent(new CustomEvent('clawbench-reconnect'))
    expect(seen).toEqual([])
  })
})

describe('useRunPolling (event-driven refresh)', () => {
  beforeEach(() => {
    handlers.length = 0
    offSpy.mockClear()
    mockGetRun.mockReset()
  })
  afterEach(() => {
    vi.useRealTimers()
  })

  function mountConsumer(initialRunId: string | null) {
    const runId = ref<string | null>(initialRunId)
    const enabled = ref(true)
    const Wrapper = defineComponent({
      setup() {
        const state = useRunPolling(runId, enabled)
        return () => JSON.stringify(state.run.value?.status ?? null)
      },
    })
    const wrapper = mount(Wrapper)
    return { wrapper, runId, enabled }
  }

  it('loads once on open, then refreshes only on a matching event (debounced)', async () => {
    vi.useFakeTimers()
    mockGetRun.mockResolvedValue({ id: 'r1', status: 'running' })
    const { wrapper } = mountConsumer('r1')
    await flushPromises()
    expect(mockGetRun).toHaveBeenCalledTimes(1)

    // 定时器不会再自动轮询。
    await vi.advanceTimersByTimeAsync(5000)
    expect(mockGetRun).toHaveBeenCalledTimes(1)

    // 别的运行的事件：不刷新。
    emitEvent('workflow_run_update', { run_id: 'other', workflow_id: 'wf', session_id: 's9', status: 'running' })
    await vi.advanceTimersByTimeAsync(500)
    expect(mockGetRun).toHaveBeenCalledTimes(1)

    // 自己这条：连发三条也只拉一次。
    mockGetRun.mockResolvedValue({ id: 'r1', status: 'waiting_input' })
    for (let i = 0; i < 3; i++) {
      emitEvent('workflow_run_update', { run_id: 'r1', workflow_id: 'wf', session_id: 's1', status: 'waiting_input' })
    }
    await vi.advanceTimersByTimeAsync(200)
    await flushPromises()
    expect(mockGetRun).toHaveBeenCalledTimes(2)
    expect(wrapper.text()).toContain('waiting_input')
    wrapper.unmount()
  })

  it('catches up after a reconnect and stops after unmount', async () => {
    vi.useFakeTimers()
    mockGetRun.mockResolvedValue({ id: 'r1', status: 'running' })
    const { wrapper } = mountConsumer('r1')
    await flushPromises()
    expect(mockGetRun).toHaveBeenCalledTimes(1)

    window.dispatchEvent(new CustomEvent('clawbench-reconnect'))
    await vi.advanceTimersByTimeAsync(200)
    await flushPromises()
    expect(mockGetRun).toHaveBeenCalledTimes(2)

    wrapper.unmount()
    expect(handlers.length).toBe(0)
    emitEvent('workflow_run_update', { run_id: 'r1', workflow_id: 'wf', session_id: 's1', status: 'succeeded' })
    window.dispatchEvent(new CustomEvent('clawbench-reconnect'))
    await vi.advanceTimersByTimeAsync(500)
    expect(mockGetRun).toHaveBeenCalledTimes(2)
  })

  it('ignores a stale response after switching to another run', async () => {
    let resolveFirst: (v: unknown) => void = () => {}
    mockGetRun.mockImplementationOnce(() => new Promise((r) => { resolveFirst = r }))
    const { wrapper, runId } = mountConsumer('r1')
    await nextTick()
    // 换到 r2 并立刻返回 r2 的详情。
    mockGetRun.mockResolvedValueOnce({ id: 'r2', status: 'succeeded' })
    runId.value = 'r2'
    await flushPromises()
    expect(wrapper.text()).toContain('succeeded')
    // r1 的旧响应晚到：不能覆盖 r2。
    resolveFirst({ id: 'r1', status: 'running' })
    await flushPromises()
    expect(wrapper.text()).toContain('succeeded')
    wrapper.unmount()
  })
})
