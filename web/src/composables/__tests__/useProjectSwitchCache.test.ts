import { describe, expect, it, beforeEach } from 'vitest'
import {
  putProjectSnapshot,
  getProjectSnapshot,
  patchProjectSnapshot,
  invalidateProjectSnapshot,
  clearProjectSnapshots,
  armChatHydration,
  takeChatHydration,
  armSessionListHydration,
  takeSessionListHydration,
  projectSnapshotKeysForTest,
  resetProjectSwitchCacheForTest,
  MAX_PROJECTS,
  MAX_MESSAGES,
} from '@/composables/useProjectSwitchCache'

function snapshot(path: string, extra: Record<string, unknown> = {}) {
  return {
    version: 1,
    projectPath: path,
    savedAt: 0,
    sessionCount: 2,
    ...extra,
  } as any
}

describe('useProjectSwitchCache', () => {
  beforeEach(() => {
    resetProjectSwitchCacheForTest()
  })

  it('round-trips a snapshot and clones it', () => {
    const input = snapshot('/proj/a', { tasks: [{ id: 1 }] })
    putProjectSnapshot('/proj/a', input)
    const got = getProjectSnapshot('/proj/a')
    expect(got?.sessionCount).toBe(2)
    // Mutating the returned copy must not affect the cached one.
    got!.sessionCount = 99
    expect(getProjectSnapshot('/proj/a')?.sessionCount).toBe(2)
    // Mutating the input after put must not affect the cached one either.
    input.sessionCount = 42
    expect(getProjectSnapshot('/proj/a')?.sessionCount).toBe(2)
  })

  it('evicts the least recently used project beyond MAX_PROJECTS', () => {
    for (let i = 0; i < MAX_PROJECTS + 1; i++) {
      putProjectSnapshot(`/proj/${i}`, snapshot(`/proj/${i}`))
    }
    expect(projectSnapshotKeysForTest()).toEqual(
      Array.from({ length: MAX_PROJECTS }, (_, i) => `/proj/${i + 1}`),
    )
    // Touching the oldest surviving entry makes the next eviction skip it.
    getProjectSnapshot('/proj/1')
    putProjectSnapshot('/proj/new', snapshot('/proj/new'))
    expect(getProjectSnapshot('/proj/1')).not.toBeNull()
    expect(getProjectSnapshot('/proj/2')).toBeNull()
  })

  it('stamps the current version on every write', () => {
    putProjectSnapshot('/proj/a', snapshot('/proj/a', { version: 0 }))
    expect(getProjectSnapshot('/proj/a')?.version).toBe(1)
  })

  it('patches only existing snapshots', () => {
    patchProjectSnapshot('/proj/missing', { sessionCount: 5 })
    expect(getProjectSnapshot('/proj/missing')).toBeNull()
    putProjectSnapshot('/proj/a', snapshot('/proj/a'))
    patchProjectSnapshot('/proj/a', { sessionCount: 7 })
    expect(getProjectSnapshot('/proj/a')?.sessionCount).toBe(7)
  })

  it('invalidates a single snapshot and clears all', () => {
    putProjectSnapshot('/proj/a', snapshot('/proj/a'))
    putProjectSnapshot('/proj/b', snapshot('/proj/b'))
    invalidateProjectSnapshot('/proj/a')
    expect(getProjectSnapshot('/proj/a')).toBeNull()
    expect(getProjectSnapshot('/proj/b')).not.toBeNull()
    clearProjectSnapshots()
    expect(getProjectSnapshot('/proj/b')).toBeNull()
  })

  it('trims chat messages to MAX_MESSAGES', () => {
    const messages = Array.from({ length: MAX_MESSAGES + 20 }, (_, i) => ({ id: i, text: 'x' }))
    putProjectSnapshot('/proj/a', snapshot('/proj/a', {
      chat: { sessionId: 's1', messages, hasMore: true, oldestLoadedId: 1 },
    }))
    const chat = getProjectSnapshot('/proj/a')?.chat
    expect(chat?.messages).toHaveLength(MAX_MESSAGES)
    expect((chat?.messages[0] as any).id).toBe(20)
  })

  it('drops chat when it exceeds the byte cap instead of failing the whole snapshot', () => {
    const huge = [{ id: 1, text: 'x'.repeat(600 * 1024) }]
    putProjectSnapshot('/proj/a', snapshot('/proj/a', {
      sessionCount: 3,
      chat: { sessionId: 's1', messages: huge, hasMore: false, oldestLoadedId: 1 },
    }))
    const got = getProjectSnapshot('/proj/a')
    expect(got?.sessionCount).toBe(3)
    expect(got?.chat).toBeUndefined()
  })

  it('hands out chat and session-list hydration exactly once', () => {
    armChatHydration({ sessionId: 's1', messages: [{ id: 1 }], hasMore: true, oldestLoadedId: 1 })
    expect(takeChatHydration()?.sessionId).toBe('s1')
    expect(takeChatHydration()).toBeNull()

    armSessionListHydration('/proj/a', { rows: [{ id: 's1' }], totalCount: 1 })
    expect(takeSessionListHydration('/proj/b')).toBeNull()
    expect(takeSessionListHydration('/proj/a')?.totalCount).toBe(1)
    expect(takeSessionListHydration('/proj/a')).toBeNull()
  })
})
