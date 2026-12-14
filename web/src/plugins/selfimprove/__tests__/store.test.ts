import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest'

/**
 * `runNow` 与记忆接口。
 *
 * 手动整理的关键行为是：**点了就立刻进入运行态**，然后轮询直到服务端那一轮结束，
 * 并且把这一轮的结果（新增几条 / 没有新建议 / 失败原因）交给调用方。失败不能变成
 * 「没什么可学的」——那比报错更糟。
 */

// `vi.hoisted`: mock factories are hoisted above the imports, so a plain
// top-level `const` is still in its TDZ when the factory runs.
const { apiGet, apiPost, apiPatch, apiDelete } = vi.hoisted(() => ({
  apiGet: vi.fn(),
  apiPost: vi.fn(),
  apiPatch: vi.fn(),
  apiDelete: vi.fn(),
}))

vi.mock('@/utils/api', () => ({ apiGet, apiPost, apiPatch, apiDelete }))
vi.mock('@/utils/appLog', () => ({ appLog: { d: vi.fn(), i: vi.fn(), w: vi.fn(), e: vi.fn() } }))

import { dataRevision } from '@/composables/useDataRevision'
import {
  _resetSelfImproveStore,
  deleteMemory,
  fetchMemories,
  fetchMemoryHistory,
  fetchMemorySnapshot,
  revertMemory,
  runNow,
  running,
  setSelfImproveProjectRoot,
  summarizeSession,
  updateMemory,
} from '../store'

function statusBody(over: Record<string, unknown> = {}) {
  return {
    enabled: true,
    running: false,
    pending: 0,
    agreed: 0,
    rejected: 0,
    lastRun: { status: 'never', suggestions: 0, applied: 0 },
    modelConfigured: true,
    managedSkills: 0,
    ...over,
  }
}

// Fake timers drive the watcher's poll delays; the clock is advanced explicitly
// so cases run in milliseconds instead of waiting out real 300ms/2s gaps.
beforeEach(() => {
  vi.useFakeTimers()
  _resetSelfImproveStore()
  apiGet.mockReset()
  apiPost.mockReset()
  apiPatch.mockReset()
  apiDelete.mockReset()
})

afterEach(() => {
  _resetSelfImproveStore()
  vi.useRealTimers()
})

/** Let `runNow` start, then advance the clock so the watcher's next poll runs. */
async function advanceRun(): Promise<void> {
  await vi.advanceTimersByTimeAsync(2_100)
}

describe('runNow', () => {
  it('请求发出去就置运行态，轮询到 running=false 后返回这一轮的产出', async () => {
    setSelfImproveProjectRoot('/proj/a')
    apiPost.mockResolvedValue({ started: true })
    let polls = 0
    apiGet.mockImplementation(async () => {
      polls++
      // First poll: the goroutine has not flipped `running` yet.
      if (polls === 1) return statusBody({ running: true })
      // Second poll: finished; lastRun moved away from the pre-run "never".
      return statusBody({
        lastRun: { status: 'ok', suggestions: 4, applied: 0, sessions: 9, at: '2026-12-20T03:00:00Z' },
      })
    })

    const p = runNow()
    // 不等任何轮询：点下去就应当显示整理中。
    expect(running.value).toBe(true)

    await advanceRun()
    await advanceRun()
    const result = await p
    expect(apiPost).toHaveBeenCalledWith(
      '/api/self-improve/run',
      { projectPath: '/proj/a' },
      expect.objectContaining({ timeoutMs: expect.any(Number) }),
    )
    expect(result.added).toBe(4)
    expect(result.run.sessions).toBe(9)
    expect(running.value).toBe(false)
  })

  it('失败的一轮照样 resolve，带上失败原因', async () => {
    apiPost.mockResolvedValue({ started: true })
    apiGet.mockResolvedValue(statusBody({
      lastRun: { status: 'failed', suggestions: 0, applied: 0, error: '模型超时', at: '2026-12-20T03:00:00Z' },
    }))

    const p = runNow()
    await advanceRun()
    const result = await p
    expect(result.run.status).toBe('failed')
    expect(result.run.error).toBe('模型超时')
    expect(running.value).toBe(false)
  })

  it('启动请求本身失败 ⇒ reject，并退出运行态', async () => {
    apiPost.mockRejectedValue(new Error('整理正在进行中'))
    await expect(runNow()).rejects.toThrow('整理正在进行中')

    expect(running.value).toBe(false)
  })

  it('上一轮的时间戳没变就当还没结束（不会立刻报「没有新建议」）', async () => {
    setSelfImproveProjectRoot('')
    apiPost.mockResolvedValue({ started: true })
    apiGet
      .mockResolvedValueOnce(statusBody({ running: false, lastRun: { status: 'ok', suggestions: 1, applied: 0, at: null } }))
      .mockResolvedValueOnce(statusBody({
        running: false,
        lastRun: { status: 'ok', suggestions: 2, applied: 0, at: '2026-12-20T03:00:00Z' },
      }))

    const p = runNow()
    await advanceRun()
    await advanceRun()
    const result = await p
    expect(apiGet).toHaveBeenCalledTimes(2)
    expect(result.added).toBe(2)
  })
})

describe('记忆接口', () => {
  it('列表把全局与本项目合并成一个数组', async () => {
    apiGet.mockResolvedValue({
      global: [{ id: 'g1', scope: 'global', subject: 's', content: 'c' }],
      project: [{ id: 'p1', scope: 'project', subject: 's', content: 'c' }],
    })
    const items = await fetchMemories()
    expect(items.map((m) => m.id)).toEqual(['g1', 'p1'])
  })

  it('改一句话走 PATCH，作用域放在 query（body 只有 content/subject）', async () => {
    setSelfImproveProjectRoot('/p')
    apiPatch.mockResolvedValue({ id: 'm1' })
    await updateMemory('m1', { content: '新的一句话' })
    // A projectPath inside the body is silently ignored by the server, so the
    // scope must be on the URL or a project memory 404s after a project switch.
    expect(apiPatch).toHaveBeenCalledWith('/api/self-improve/memory/m1?project_path=%2Fp', { content: '新的一句话' })
  })

  it('删除走 DELETE，projectPath 放在 query 里（服务端不解析 body）', async () => {
    setSelfImproveProjectRoot('/p')
    apiDelete.mockResolvedValue({ ok: true })
    await deleteMemory('m1')
    expect(apiDelete).toHaveBeenCalledWith('/api/self-improve/memory/m1?project_path=%2Fp')
  })
})

describe('记忆历史', () => {
  it('列表按 memories 解析，缺省为空数组', async () => {
    apiGet.mockResolvedValueOnce({ memories: [{ scope: 'global', projectId: 0, versions: [] }] })
    expect((await fetchMemoryHistory()).map((g) => g.scope)).toEqual(['global'])
    apiGet.mockResolvedValueOnce({})
    expect(await fetchMemoryHistory()).toEqual([])
  })

  it('取快照条目时 scope 走 query', async () => {
    setSelfImproveProjectRoot('/p')
    apiGet.mockResolvedValueOnce({ entries: [{ id: 'e1' }] })
    const entries = await fetchMemorySnapshot('v1', 'project')
    expect(entries).toHaveLength(1)
    expect(apiGet).toHaveBeenCalledWith('/api/self-improve/memory/history/v1?scope=project&project_path=%2Fp')
  })

  it('整份回退：scope/version/projectPath 走 body，完成后刷新状态', async () => {
    setSelfImproveProjectRoot('/p')
    apiPost.mockResolvedValueOnce({ reverted: true })
    apiGet.mockResolvedValue(statusBody())
    await revertMemory('global', 'v1')
    expect(apiPost).toHaveBeenCalledWith(
      '/api/self-improve/memory/history/revert',
      { scope: 'global', version: 'v1', projectPath: '/p' },
      expect.objectContaining({ timeoutMs: expect.any(Number) }),
    )
    // The badge counts change after a revert, so status is refreshed.
    expect(apiGet).toHaveBeenCalledWith(expect.stringContaining('/api/self-improve/status'))
  })
})

// ── 「总结经验」后让开着的那一页重读 ──────────────────────────────────────────
//
// The panel keeps its own copies of the four lists, so a status refresh alone
// leaves an open panel showing the queue it read before the click — and the
// freshly added pending suggestion is exactly what the user went there to
// read. summarizeSession bumps the `selfimprove` data scope for that.
describe('summarizeSession', () => {
  it('成功后发出 selfimprove 数据变更通知', async () => {
    apiPost.mockResolvedValueOnce({ suggestions: 2, skills: 1, memory: 1, confirmed: 0 })
    apiGet.mockResolvedValueOnce(statusBody())

    const before = dataRevision('selfimprove')
    const res = await summarizeSession('sess-1')

    expect(res.suggestions).toBe(2)
    expect(apiPost.mock.calls[0][0]).toBe('/api/self-improve/sessions/sess-1/summary')
    expect(dataRevision('selfimprove')).toBe(before + 1)
  })

  it('发请求失败时不发通知（队列没变，重读只会白费）', async () => {
    apiPost.mockRejectedValueOnce(new Error('这段对话还没有可总结的内容'))
    const before = dataRevision('selfimprove')

    await expect(summarizeSession('sess-1')).rejects.toThrow()

    expect(dataRevision('selfimprove')).toBe(before)
  })
})
