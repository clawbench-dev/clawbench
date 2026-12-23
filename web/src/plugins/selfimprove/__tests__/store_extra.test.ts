import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest'

const { apiGet, apiPost, apiPatch, apiDelete } = vi.hoisted(() => ({
  apiGet: vi.fn(),
  apiPost: vi.fn(),
  apiPatch: vi.fn(),
  apiDelete: vi.fn(),
}))

vi.mock('@/utils/api', () => ({ apiGet, apiPost, apiPatch, apiDelete }))
vi.mock('@/utils/appLog', () => ({ appLog: { d: vi.fn(), i: vi.fn(), w: vi.fn(), e: vi.fn() } }))

import {
  _resetSelfImproveStore,
  clearDeletedMemory,
  clearDeletedSkills,
  deleteSkill,
  fetchDeletedSkills,
  fetchMemories,
  fetchSkills,
  fetchStatusStrict,
  moveSkillScope,
  refreshStatus,
  restoreDeletedSkill,
  restoreMemory,
  setSelfImproveProjectRoot,
  startSelfImprovePolling,
  stopSelfImprovePolling,
  summarizeSession,
  useMemoryInjectSize,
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

describe('技能列表与回收站', () => {
  it('fetchSkills 返回 items，非数组时返回空数组', async () => {
    setSelfImproveProjectRoot('/p')
    apiGet.mockResolvedValueOnce({ items: [{ name: 's1' }] })
    await expect(fetchSkills()).resolves.toEqual([{ name: 's1' }])
    expect(apiGet).toHaveBeenLastCalledWith('/api/self-improve/skills?project_path=%2Fp')

    apiGet.mockResolvedValueOnce({ items: 'bad' })
    await expect(fetchSkills()).resolves.toEqual([])
  })

  it('deleteSkill 走 DELETE，名字做 URL 编码', async () => {
    setSelfImproveProjectRoot('/p')
    apiDelete.mockResolvedValueOnce({ ok: true })
    await deleteSkill('a/b c')
    expect(apiDelete).toHaveBeenCalledWith('/api/self-improve/skills/a%2Fb%20c?project_path=%2Fp')
  })

  it('moveSkillScope 把目标 scope 放在 body', async () => {
    setSelfImproveProjectRoot('/p')
    apiPost.mockResolvedValueOnce({ name: 's1', scope: 'global' })
    await moveSkillScope('s1', 'global')
    expect(apiPost).toHaveBeenCalledWith(
      '/api/self-improve/skills/s1/scope?project_path=%2Fp',
      { scope: 'global' },
    )
  })

  it('回收站技能：列表、恢复、清空', async () => {
    setSelfImproveProjectRoot('/p')
    apiGet.mockResolvedValueOnce({ items: [{ name: 'old' }] })
    await expect(fetchDeletedSkills()).resolves.toEqual([{ name: 'old' }])
    apiGet.mockResolvedValueOnce({})
    await expect(fetchDeletedSkills()).resolves.toEqual([])

    apiPost.mockResolvedValue({ ok: true })
    await restoreDeletedSkill('old')
    expect(apiPost).toHaveBeenCalledWith('/api/self-improve/deleted-skills/old/restore?project_path=%2Fp', {})
    await clearDeletedSkills()
    expect(apiPost).toHaveBeenCalledWith('/api/self-improve/deleted-skills/clear?project_path=%2Fp', {})
  })
})

describe('记忆列表与回收站', () => {
  it('fetchMemories 合并全局/本项目并记录注入大小', async () => {
    setSelfImproveProjectRoot('/p')
    apiGet.mockResolvedValueOnce({
      global: [{ id: 'g1' }],
      project: [{ id: 'p1' }],
      inject_chars: 120,
      inject_tokens: 30,
    })
    await expect(fetchMemories()).resolves.toEqual([{ id: 'g1' }, { id: 'p1' }])
    expect(useMemoryInjectSize().value).toEqual({ chars: 120, tokens: 30 })

    apiGet.mockResolvedValueOnce({})
    await expect(fetchMemories()).resolves.toEqual([])
    expect(useMemoryInjectSize().value).toEqual({ chars: 0, tokens: 0 })
  })

  it('restoreMemory 与 clearDeletedMemory 走 POST', async () => {
    setSelfImproveProjectRoot('/p')
    apiPost.mockResolvedValue({ ok: true })
    await restoreMemory('m/1')
    expect(apiPost).toHaveBeenCalledWith('/api/self-improve/memory/m%2F1/restore?project_path=%2Fp', {})
    await clearDeletedMemory()
    expect(apiPost).toHaveBeenCalledWith('/api/self-improve/memory/clear-deleted?project_path=%2Fp', {})
  })
})

describe('状态读取与轮询', () => {
  it('refreshStatus 成功返回状态，失败保留旧值', async () => {
    apiGet.mockResolvedValueOnce(statusBody({ enabled: false }))
    const ok = await refreshStatus()
    expect(ok.enabled).toBe(false)

    apiGet.mockRejectedValueOnce(new Error('down'))
    const kept = await refreshStatus()
    expect(kept.enabled).toBe(false)
  })

  it('setSelfImproveProjectRoot 相同路径不重复请求', async () => {
    apiGet.mockResolvedValue(statusBody())
    setSelfImproveProjectRoot('/same')
    await Promise.resolve()
    await Promise.resolve()
    const calls = apiGet.mock.calls.length
    setSelfImproveProjectRoot('/same')
    await Promise.resolve()
    expect(apiGet.mock.calls.length).toBe(calls)
  })

  it('fetchStatusStrict 合并进行中的请求，并在共享请求失败时重试一次', async () => {
    let rejectFirst: (e: unknown) => void = () => {}
    apiGet.mockImplementationOnce(() => new Promise((_, reject) => { rejectFirst = reject }))
    const first = fetchStatusStrict()
    const joined = fetchStatusStrict()
    apiGet.mockResolvedValueOnce(statusBody({ enabled: true }))
    rejectFirst(new Error('boom'))
    await expect(first).resolves.toEqual({ ok: false })
    const retried = await joined
    expect(retried.ok).toBe(true)
  })

  it('startSelfImprovePolling 幂等，stop 后清掉定时器', async () => {
    apiGet.mockResolvedValue(statusBody())
    startSelfImprovePolling()
    startSelfImprovePolling()
    await vi.advanceTimersByTimeAsync(0)
    expect(apiGet).toHaveBeenCalledTimes(1)
    await vi.advanceTimersByTimeAsync(60_000)
    expect(apiGet).toHaveBeenCalledTimes(2)
    stopSelfImprovePolling()
    stopSelfImprovePolling()
    await vi.advanceTimersByTimeAsync(120_000)
    expect(apiGet).toHaveBeenCalledTimes(2)
    expect(useSelfImprove().statusLoaded.value).toBe(true)
  })
})

describe('summarizeSession 默认值', () => {
  it('响应缺少计数字段时补 0', async () => {
    apiGet.mockResolvedValueOnce(statusBody())
    await expect(summarizeSession('s')).resolves.toEqual({
      suggestions: 0,
      skills: 0,
      memory: 0,
      confirmed: 0,
    })
  })
})
