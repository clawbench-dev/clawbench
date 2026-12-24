import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest'
import { effectScope, nextTick, ref } from 'vue'
import { flushPromises } from '@vue/test-utils'
import { getDelegateSession, type SessionState, type TaskState } from './api'
import { useDelegateSession } from './useDelegateSession'

vi.mock('./api', async (original) => ({
  ...await original<typeof import('./api')>(),
  getDelegateSession: vi.fn(),
}))

function snapshot(status: string): SessionState {
  return {
    delegate: true, groupName: 'Team', leadApproves: true, members: [],
    tasks: [{ id: 'task', status } as TaskState],
  }
}

describe('useDelegateSession', () => {
  let scope: ReturnType<typeof effectScope>
  beforeEach(() => {
    scope = effectScope()
    vi.useFakeTimers()
    vi.mocked(getDelegateSession).mockReset()
  })
  afterEach(() => {
    scope.stop()
    vi.useRealTimers()
  })

  it('keeps the current snapshot during silent polling and stops when work ends', async () => {
    const api = vi.mocked(getDelegateSession)
    api.mockResolvedValueOnce(snapshot('queued')).mockResolvedValueOnce(snapshot('running')).mockResolvedValueOnce(snapshot('done'))
    const session = scope.run(() => useDelegateSession(ref('lead'), ref(true), ref(false)))!
    await flushPromises()
    expect(session.state.value?.tasks[0].status).toBe('queued')
    await vi.advanceTimersByTimeAsync(3000)
    expect(session.state.value?.tasks[0].status).toBe('running')
    await vi.advanceTimersByTimeAsync(3000)
    expect(session.state.value?.tasks[0].status).toBe('done')
    await vi.advanceTimersByTimeAsync(9000)
    expect(api).toHaveBeenCalledTimes(3)
    api.mockResolvedValueOnce(snapshot('running'))
    session.refresh()
    await flushPromises()
    expect(session.state.value?.tasks[0].status).toBe('running')
    expect(api).toHaveBeenCalledTimes(4)
  })

  it('checks a normal chat once and ignores turn-end refreshes', async () => {
    const api = vi.mocked(getDelegateSession)
    api.mockResolvedValue({ delegate: false })
    const session = scope.run(() => useDelegateSession(ref('normal'), ref(true), ref(false)))!
    await flushPromises()
    session.refresh()
    await vi.advanceTimersByTimeAsync(12000)
    expect(api).toHaveBeenCalledTimes(1)
    expect(session.state.value).toBeNull()
  })

  it('resolves the parent of a reopened member and refreshes the group lock', async () => {
    const api = vi.mocked(getDelegateSession)
    const data = { ...snapshot('done'), members: [{ sessionId: 'worker' } as SessionState['members'][number]] }
    api.mockResolvedValueOnce({ delegate: false, parentId: 'parent' })
      .mockResolvedValueOnce({ ...data, paused: true }).mockResolvedValueOnce({ ...data, paused: false })
    const session = scope.run(() => useDelegateSession(ref('worker'), ref(true), ref(false), ref(true)))!
    await flushPromises()
    expect(session.parentId.value).toBe('parent')
    expect(session.state.value?.paused).toBe(true)
    session.refresh()
    await flushPromises()
    expect(api.mock.calls.map(call => call[0])).toEqual(['worker', 'parent', 'parent'])
    expect(session.state.value?.paused).toBe(false)
  })

  it('keeps polling while the lead is replying', async () => {
    const api = vi.mocked(getDelegateSession)
    api.mockResolvedValue({ ...snapshot('done'), tasks: [] })
    const running = ref(false)
    scope.run(() => useDelegateSession(ref('lead'), ref(true), running))
    await vi.advanceTimersByTimeAsync(9000)
    expect(api).toHaveBeenCalledTimes(1)
    running.value = true
    await flushPromises()
    await vi.advanceTimersByTimeAsync(3000)
    expect(api).toHaveBeenCalledTimes(3)
    running.value = false
    await vi.advanceTimersByTimeAsync(9000)
    expect(api).toHaveBeenCalledTimes(4)
  })

  it('ignores a stale response after switching sessions', async () => {
    const api = vi.mocked(getDelegateSession)
    let finishOld!: (state: SessionState) => void
    api.mockImplementationOnce(() => new Promise(resolve => { finishOld = resolve }))
    api.mockResolvedValueOnce({ delegate: false })
    const id = ref('old')
    const session = scope.run(() => useDelegateSession(id, ref(true), ref(false)))!
    id.value = 'new'
    await nextTick()
    finishOld(snapshot('running'))
    await flushPromises()
    await vi.advanceTimersByTimeAsync(9000)
    expect(session.state.value).toBeNull()
    expect(api).toHaveBeenCalledTimes(2)
  })
})
