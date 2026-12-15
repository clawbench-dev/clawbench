import { describe, expect, it } from 'vitest'
import {
  actionKey,
  actionShowsReplacement,
  bulkAcceptIds,
  defaultChecked,
  filterByType,
  groupMemories,
  isStale,
  memoryKindKey,
  memoryScopeKey,
  pendingRows,
  suggestionAction,
  suggestionSources,
  suggestionType,
  tabCounts,
  typeBadgeKey,
} from '../helpers'
import type { MemoryEntry, Suggestion } from '../types'

function suggestion(over: Partial<Suggestion>): Suggestion {
  return {
    id: 's1',
    projectId: 1,
    scope: 'project',
    skill: 'clawbench-dev',
    section: '测试',
    problem: '没写测试文件放哪',
    desired: '补一条',
    evidence: '',
    confidence: 'fact',
    status: 'pending',
    createdAt: '2026-12-14T03:12:00Z',
    ...over,
  }
}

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
