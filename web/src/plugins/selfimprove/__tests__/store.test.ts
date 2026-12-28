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
  fetchStatusStrict,
  moveMemoryScope,
  purgeDeletedMemory,
  purgeDeletedSkill,
  runNow,
  running,
  setMemoryPinned,
  setSelfImproveProjectRoot,
  stopRun,
  summarizeSession,
  updateMemory,
  useSelfImprove,
} from '../store'

function statusBody(over: Record<string, unknown> = {}) {
  return {
    enabled: true,
    running: false,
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

describe('runNow · watcher 交叉（审查回归）', () => {
  it('被取代的旧 watcher 不写回旧 status、不改 running，只让自己的 caller 退出', async () => {
    apiPost.mockResolvedValue({ started: true })
    let releaseOldPoll: (v: unknown) => void = () => {}
    let polls = 0
    apiGet.mockImplementation(() => {
      polls++
      // First watcher's first poll hangs with OLD status (running: false, never).
      if (polls === 1) return new Promise((r) => { releaseOldPoll = r })
      // Second watcher's polls: running then finished.
      if (polls === 2) return Promise.resolve(statusBody({ running: true }))
      return Promise.resolve(statusBody({
        running: false,
        lastRun: { status: 'ok', suggestions: 7, applied: 0, at: '2026-12-21T03:00:00Z' },
      }))
    })

    const p1 = runNow()
    await advanceRun() // first watcher's poll is now in flight (hung)
    expect(polls).toBe(1)

    // A second run starts while the first poll is still out: it supersedes p1.
    const p2 = runNow()
    await advanceRun()

    // The old poll finally answers with the pre-run state: it must not
    // overwrite the status the new watcher owns, nor clear its running flag.
    releaseOldPoll(statusBody({ running: false, lastRun: { status: 'never', suggestions: 0, applied: 0 } }))
    await Promise.resolve()

    const r1 = await p1
    expect(r1.added).toBe(0)
    // Status still belongs to the second run (it has not finished yet).
    expect(running.value).toBe(true)
    expect(apiGet).toHaveBeenCalled()

    await advanceRun()
    const r2 = await p2
    expect(r2.added).toBe(7)
    expect(running.value).toBe(false)
  })

  it('reset 会清掉在飞的 watcher 定时器：之后不再轮询，也不写回状态', async () => {
    apiPost.mockResolvedValue({ started: true })
    apiGet.mockResolvedValue(statusBody({ running: true }))
    const p = runNow()
    p.catch(() => {})
    // apiPost → watchRun → arm() all happen in microtasks; one flush takes them.
    for (let i = 0; i < 5; i++) await Promise.resolve()
    expect(apiPost).toHaveBeenCalledTimes(1)
    expect(apiGet).not.toHaveBeenCalled()
    // The timer was armed (one pending); after reset nothing is left armed.
    expect(vi.getTimerCount()).toBe(1)
    _resetSelfImproveStore()
    expect(vi.getTimerCount()).toBe(0)
    await advanceRun()
    await advanceRun()
    expect(apiGet).not.toHaveBeenCalled()
    expect(useSelfImprove().statusLoaded.value).toBe(false)
    expect(useSelfImprove().status.value.enabled).toBe(false)
    expect(running.value).toBe(false)
  })
})

describe('fetchStatusStrict', () => {
  it('换项目时按新项目重新读状态', async () => {
    apiGet.mockResolvedValueOnce(statusBody({ enabled: false }))
    await fetchStatusStrict()
    expect(useSelfImprove().status.value.enabled).toBe(false)

    apiGet.mockResolvedValueOnce(statusBody({ enabled: true }))
    setSelfImproveProjectRoot('/proj/new')
    await Promise.resolve()
    await Promise.resolve()
    expect(apiGet).toHaveBeenLastCalledWith('/api/self-improve/status?project_path=%2Fproj%2Fnew')
    expect(useSelfImprove().status.value.enabled).toBe(true)
  })

  it('请求失败返回 ok=false（面板据此区分「未开启」与「读不到」）', async () => {
    apiGet.mockRejectedValueOnce(new Error('network down'))
    const r = await fetchStatusStrict()
    expect(r.ok).toBe(false)

    apiGet.mockResolvedValueOnce(statusBody({ enabled: true }))
    const ok = await fetchStatusStrict()
    expect(ok.ok).toBe(true)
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

  it('钉住 / 取消钉住走 POST .../pin，projectPath 放在 query 里', async () => {
    setSelfImproveProjectRoot('/p')
    apiPost.mockResolvedValue({ id: 'm1', pinned: true })
    await setMemoryPinned('m1', true)
    expect(apiPost).toHaveBeenCalledWith(
      '/api/self-improve/memory/m1/pin?project_path=%2Fp',
      { pinned: true },
    )
    apiPost.mockResolvedValue({ id: 'm1', pinned: false })
    await setMemoryPinned('m1', false)
    expect(apiPost).toHaveBeenLastCalledWith(
      '/api/self-improve/memory/m1/pin?project_path=%2Fp',
      { pinned: false },
    )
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


describe('runNow · 本次量级（limit）', () => {
  it('传了 limit 就带进请求体；不传就不带', async () => {
    apiPost.mockResolvedValue({ started: true })
    apiGet.mockResolvedValue(statusBody({
      lastRun: { status: 'ok', suggestions: 1, applied: 0, at: '2026-12-20T03:00:00Z' },
    }))
    const p = runNow(50)
    await advanceRun()
    await p
    expect(apiPost).toHaveBeenCalledWith(
      '/api/self-improve/run',
      expect.objectContaining({ limit: 50 }),
      expect.objectContaining({ timeoutMs: expect.any(Number) }),
    )
  })

  it('不传 limit 时请求体里没有 limit 字段', async () => {
    apiPost.mockResolvedValue({ started: true })
    apiGet.mockResolvedValue(statusBody({
      lastRun: { status: 'ok', suggestions: 1, applied: 0, at: '2026-12-20T03:00:00Z' },
    }))
    const p = runNow()
    await advanceRun()
    await p
    const body = apiPost.mock.calls[0][1] as Record<string, unknown>
    expect('limit' in body).toBe(false)
  })
})

describe('stopRun', () => {
  it('POST /api/self-improve/run/stop，返回服务端的 stopped', async () => {
    apiPost.mockResolvedValue({ stopped: true })
    const r = await stopRun()
    expect(apiPost).toHaveBeenCalledWith('/api/self-improve/run/stop', {})
    expect(r.stopped).toBe(true)
  })

  it('没停到东西也正常返回（stopped=false）', async () => {
    apiPost.mockResolvedValue({ stopped: false })
    const r = await stopRun()
    expect(r.stopped).toBe(false)
  })
})

describe('moveMemoryScope', () => {
  it('作用域放在 query 里，body 只有 scope', async () => {
    setSelfImproveProjectRoot('/p')
    apiPost.mockResolvedValue({ id: 'm1', scope: 'global' })
    await moveMemoryScope('m1', 'global')
    expect(apiPost).toHaveBeenCalledWith(
      '/api/self-improve/memory/m1/scope?project_path=%2Fp',
      { scope: 'global' },
    )
  })
})

describe('status 合并 · lastRun 不跨轮残留', () => {
  it('上一轮 stopped=true，下一轮正常跑完 ⇒ stopped 必须消失', async () => {
    apiGet.mockResolvedValueOnce(statusBody({
      lastRun: { status: 'ok', suggestions: 2, applied: 0, sessions: 4, stopped: true, at: '2026-12-20T03:00:00Z' },
    }))
    await fetchStatusStrict()
    expect(useSelfImprove().status.value.lastRun.stopped).toBe(true)

    // 服务端下一轮正常结束：stopped 是 omitempty，响应里根本没有这个键。
    apiGet.mockResolvedValueOnce(statusBody({
      lastRun: { status: 'ok', suggestions: 1, applied: 0, sessions: 6, at: '2026-12-21T03:00:00Z' },
    }))
    await fetchStatusStrict()
    const run = useSelfImprove().status.value.lastRun
    expect(run.stopped).toBeUndefined()
    expect(run.sessions).toBe(6)
    expect(run.suggestions).toBe(1)
  })
})

describe('status 合并 · 轮次结束后 progress 必须消失', () => {
  it('跑着时有 progress，下一轮空闲的响应没有这个字段 ⇒ 清成 null', async () => {
    apiGet.mockResolvedValueOnce(statusBody({
      running: true,
      progress: { total: 20, done: 17, startedAt: '2026-12-16T22:43:14+08:00' },
    }))
    await fetchStatusStrict()
    expect(useSelfImprove().status.value.progress).toEqual(
      expect.objectContaining({ total: 20, done: 17 }),
    )

    // 服务端那一轮结束了：progress 是 omitempty，响应里根本没有这个键。
    apiGet.mockResolvedValueOnce(statusBody({ running: false }))
    await fetchStatusStrict()
    // 不清掉的话面板会一直停在「正在整理… 本轮 17 / 20」。
    expect(useSelfImprove().status.value.progress).toBeNull()
    expect(useSelfImprove().status.value.running).toBe(false)
  })

  it('空闲时的响应把 canStop 也带回来（false 是有效答案，不能被省略成 undefined）', async () => {
    apiGet.mockResolvedValueOnce(statusBody({ running: true, canStop: true }))
    await fetchStatusStrict()
    expect(useSelfImprove().status.value.canStop).toBe(true)

    apiGet.mockResolvedValueOnce(statusBody({ running: true, canStop: false }))
    await fetchStatusStrict()
    expect(useSelfImprove().status.value.canStop).toBe(false)
  })
})


describe('回收站单条彻底删除', () => {
  it('purgeDeletedMemory 走 POST .../purge，作用域在 query 里', async () => {
    setSelfImproveProjectRoot('/p')
    apiPost.mockResolvedValue({ ok: true })
    await purgeDeletedMemory('m1')
    expect(apiPost).toHaveBeenCalledWith(
      '/api/self-improve/memory/m1/purge?project_path=%2Fp',
      {},
    )
  })

  it('purgeDeletedSkill 走 POST .../purge', async () => {
    setSelfImproveProjectRoot('/p')
    apiPost.mockResolvedValue({ ok: true })
    await purgeDeletedSkill('old-skill')
    expect(apiPost).toHaveBeenCalledWith(
      '/api/self-improve/deleted-skills/old-skill/purge?project_path=%2Fp',
      {},
    )
  })
})
