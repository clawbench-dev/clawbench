import { describe, expect, it } from 'vitest'
import { deletedByKey, groupMemories, isStale, memoryKindKey, memoryScopeKey } from '../helpers'
import type { MemoryEntry } from '../types'

function memory(over: Partial<MemoryEntry>): MemoryEntry {
  return {
    id: 'm1', scope: 'project', kind: 'fact', subject: '测试运行方式', content: '用 npx vitest',
    sources: [], confidence: 'fact', status: 'applied', version: 1, confirmed_count: 0,
    created_at: '2026-12-14T03:10:00Z', updated_at: '2026-12-14T03:10:00Z',
    ...over,
  }
}




describe('记忆分组与过期', () => {
  it('全局在前、本项目在后', () => {
    const g = groupMemories([
      memory({ id: 'p1' }),
      memory({ id: 'g1', scope: 'global' }),
      memory({ id: 'p2' }),
    ])
    expect(g.global.map((m) => m.id)).toEqual(['g1'])
    expect(g.project.map((m) => m.id)).toEqual(['p1', 'p2'])
  })

  it('90 天没确认才算久未确认，按最后确认时间算', () => {
    const now = new Date('2026-12-14T00:00:00Z').getTime()
    expect(isStale(memory({ last_confirmed_at: '2026-12-01T00:00:00Z' }), now)).toBe(false)
    expect(isStale(memory({ last_confirmed_at: '2026-09-01T00:00:00Z' }), now)).toBe(true)
    // Never confirmed ⇒ fall back to when it was applied.
    expect(isStale(memory({ applied_at: '2026-08-01T00:00:00Z', last_confirmed_at: null }), now)).toBe(true)
  })
})

describe('记忆分组与过期', () => {
  it('全局在前、本项目在后', () => {
    const g = groupMemories([
      memory({ id: 'p1' }),
      memory({ id: 'g1', scope: 'global' }),
      memory({ id: 'p2' }),
    ])
    expect(g.global.map((m) => m.id)).toEqual(['g1'])
    expect(g.project.map((m) => m.id)).toEqual(['p1', 'p2'])
  })

  it('90 天没确认才算久未确认，按最后确认时间算', () => {
    const now = new Date('2026-12-14T00:00:00Z').getTime()
    expect(isStale(memory({ last_confirmed_at: '2026-12-01T00:00:00Z' }), now)).toBe(false)
    expect(isStale(memory({ last_confirmed_at: '2026-09-01T00:00:00Z' }), now)).toBe(true)
    // Never confirmed ⇒ fall back to when it was applied.
    expect(isStale(memory({ applied_at: '2026-08-01T00:00:00Z', last_confirmed_at: null }), now)).toBe(true)
  })
})

describe('谁删的标签', () => {
  it('用户 / AI / 旧数据未知', () => {
    expect(deletedByKey('user')).toBe('selfImprove.deleted.byUser')
    expect(deletedByKey('ai')).toBe('selfImprove.deleted.byAI')
    expect(deletedByKey('')).toBe('selfImprove.deleted.byUnknown')
    expect(deletedByKey(undefined)).toBe('selfImprove.deleted.byUnknown')
  })
})
