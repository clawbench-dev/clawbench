import { describe, expect, it } from 'vitest'
import {
  deletedByKey, groupMemories, isStale, memoryKindKey, memoryScopeKey, sortMemories, sortSkills,
} from '../helpers'
import type { ManagedSkill, MemoryEntry } from '../types'

function memory(over: Partial<MemoryEntry>): MemoryEntry {
  return {
    id: 'm1', scope: 'project', kind: 'fact', subject: '测试运行方式', content: '用 npx vitest',
    sources: [], confidence: 'fact', status: 'applied', version: 1, confirmed_count: 0,
    created_at: '2026-12-14T03:10:00Z', updated_at: '2026-12-14T03:10:00Z',
    ...over,
  }
}

function skill(over: Partial<ManagedSkill>): ManagedSkill {
  return {
    name: 's1', scope: 'project', projectId: 1, path: '/p/s1', description: '描述', ...over,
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

describe('排序方式', () => {
  it('默认顺序原样返回（不改动服务端给的顺序）', () => {
    const items = [
      memory({ id: 'old', created_at: '2026-01-01T00:00:00Z' }),
      memory({ id: 'new', created_at: '2026-12-01T00:00:00Z' }),
    ]
    expect(sortMemories(items, 'default').map((m) => m.id)).toEqual(['old', 'new'])
    // Same array instance: 'default' must not copy or reorder.
    expect(sortMemories(items, 'default')).toBe(items)
  })

  it('最近添加：新建的在最前面', () => {
    const items = [
      memory({ id: 'old', created_at: '2026-01-01T00:00:00Z' }),
      memory({ id: 'newest', created_at: '2026-12-20T00:00:00Z' }),
      memory({ id: 'mid', created_at: '2026-06-01T00:00:00Z' }),
    ]
    expect(sortMemories(items, 'recent').map((m) => m.id)).toEqual(['newest', 'mid', 'old'])
    // The input order is untouched (computed lists may re-run).
    expect(items.map((m) => m.id)).toEqual(['old', 'newest', 'mid'])
  })

  it('最近添加：时间读不出来 / 缺失的排到最后，不抛错', () => {
    const items = [
      memory({ id: 'no-time', created_at: '' }),
      memory({ id: 'bad-time', created_at: 'not a date' }),
      memory({ id: 'dated', created_at: '2026-12-01T00:00:00Z' }),
    ]
    expect(sortMemories(items, 'recent').map((m) => m.id)).toEqual(['dated', 'no-time', 'bad-time'])
  })

  it('技能按最近改动（updatedAt）排，没有时间戳的排最后', () => {
    const items = [
      skill({ name: 'never' }),
      skill({ name: 'old', updatedAt: '2026-01-01T00:00:00Z' }),
      skill({ name: 'fresh', updatedAt: '2026-12-20T00:00:00Z' }),
    ]
    expect(sortSkills(items, 'recent').map((s) => s.name)).toEqual(['fresh', 'old', 'never'])
    expect(sortSkills(items, 'default').map((s) => s.name)).toEqual(['never', 'old', 'fresh'])
  })
})
