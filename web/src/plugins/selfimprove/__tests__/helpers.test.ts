import { describe, expect, it } from 'vitest'
import {
  actionKey,
  actionShowsReplacement,
  bulkAcceptIds,
  defaultChecked,
  diffLineClass,
  filterByType,
  groupMemories,
  isStale,
  memoryKindKey,
  memoryScopeKey,
  pendingRows,
  previousVersionOf,
  suggestionAction,
  suggestionSources,
  suggestionType,
  tabCounts,
  typeBadgeKey,
  versionBadgeKey,
} from '../helpers'
import type { MemoryEntry, SkillHistory, Suggestion } from '../types'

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

function version(id: string, current = false): SkillHistory['versions'][number] {
  return { id, at: '2026-12-12T00:00:00Z', summary: id, kind: 'apply', current }
}

describe('previousVersionOf', () => {
  it('最新的那一版退回它后面的一版（更旧的那版）', () => {
    const versions = [version('v3', true), version('v2'), version('v1')]
    expect(previousVersionOf(versions)).toEqual({ versionId: 'v2', currentVersionId: 'v3' })
  })

  it('当前版不在第一位时仍按它来找上一版', () => {
    // 例如当前版是旧的某一版（用户之前退回过）。
    const versions = [version('v3'), version('v2', true), version('v1')]
    expect(previousVersionOf(versions)).toEqual({ versionId: 'v1', currentVersionId: 'v2' })
  })

  it('没有标 current 时把最新的当当前版', () => {
    const versions = [version('v2'), version('v1')]
    expect(previousVersionOf(versions)).toEqual({ versionId: 'v1', currentVersionId: 'v2' })
  })

  it('只有一版时没有上一版', () => {
    expect(previousVersionOf([version('v1', true)])).toBeNull()
    expect(previousVersionOf([])).toBeNull()
  })

  it('当前版已经是最早的一版时没有可退回的目标', () => {
    const versions = [version('v3'), version('v1', true)]
    expect(previousVersionOf(versions)).toBeNull()
  })
})

describe('默认勾选', () => {
  it('fact 勾选、guess 不勾选', () => {
    expect(defaultChecked(suggestion({ confidence: 'fact' }))).toBe(true)
    expect(defaultChecked(suggestion({ confidence: 'guess' }))).toBe(false)
  })

  it('writing 中的条目不可再采纳', () => {
    expect(defaultChecked(suggestion({ status: 'writing' }))).toBe(false)
  })
})

describe('批量采纳', () => {
  it('只提交已勾选且仍在待审的行', () => {
    const items = [
      suggestion({ id: 'a' }),
      suggestion({ id: 'b' }),
      suggestion({ id: 'c' }),
      suggestion({ id: 'd', status: 'writing' }),
    ]
    const checked = new Set(['a', 'c', 'd', 'zzz'])
    expect(bulkAcceptIds(items, checked)).toEqual(['a', 'c'])
  })

  it('pendingRows 把 writing 也算在内（仍占着待审的位置）', () => {
    const items = [
      suggestion({ id: 'a' }),
      suggestion({ id: 'b', status: 'writing' }),
      suggestion({ id: 'c', status: 'agreed' }),
    ]
    expect(pendingRows(items).map((s) => s.id)).toEqual(['a', 'b'])
  })
})

describe('diff 行', () => {
  it('add 绿、del 红、ctx 灰，未知类型按 ctx', () => {
    expect(diffLineClass('add')).toContain('diff-line--add')
    expect(diffLineClass('del')).toContain('diff-line--del')
    expect(diffLineClass('ctx')).toContain('diff-line--ctx')
    expect(diffLineClass('whatever')).toContain('diff-line--ctx')
  })
})

describe('历史类型 badge', () => {
  it('按 kind 映射到 i18n 键，未知 kind 归为已生效', () => {
    expect(versionBadgeKey('apply')).toBe('selfImprove.skill.history.kind.apply')
    expect(versionBadgeKey('revert')).toBe('selfImprove.skill.history.kind.revert')
    expect(versionBadgeKey('manual')).toBe('selfImprove.skill.history.kind.manual')
    expect(versionBadgeKey('other')).toBe('selfImprove.skill.history.kind.apply')
  })
})

function memory(over: Partial<MemoryEntry>): MemoryEntry {
  return {
    id: 'm1', scope: 'project', kind: 'fact', subject: '测试运行方式', content: '用 npx vitest',
    sources: [], confidence: 'fact', status: 'applied', version: 1, confirmed_count: 0,
    created_at: '2026-12-14T03:10:00Z', updated_at: '2026-12-14T03:10:00Z',
    ...over,
  }
}

describe('建议的类型与动作', () => {
  it('缺 type 的旧记录按技能处理，缺 action 的按新增处理', () => {
    expect(suggestionType(suggestion({}))).toBe('skill')
    expect(suggestionType(suggestion({ type: 'memory' }))).toBe('memory')
    expect(suggestionAction(suggestion({}))).toBe('add')
    expect(suggestionAction(suggestion({ type: 'memory', action: 'revise' }))).toBe('revise')
  })

  it('只有修订和合并需要摆出「旧 → 新」', () => {
    expect(actionShowsReplacement('revise')).toBe(true)
    expect(actionShowsReplacement('merge')).toBe(true)
    expect(actionShowsReplacement('add')).toBe(false)
    expect(actionShowsReplacement('promote')).toBe(false)
    expect(actionShowsReplacement('archive')).toBe(false)
  })

  it('徽标文案键相互独立', () => {
    expect(typeBadgeKey('memory')).toBe('selfImprove.type.memory')
    expect(actionKey('revise')).toBe('selfImprove.action.revise')
    expect(memoryKindKey('environment')).toBe('selfImprove.memory.kind.environment')
    expect(memoryScopeKey('project')).toBe('selfImprove.scope.project')
  })
})

describe('类型筛选', () => {
  const items = [
    suggestion({ id: 's1' }),
    suggestion({ id: 's2', type: 'skill' }),
    suggestion({ id: 'm1', type: 'memory', status: 'agreed' }),
  ]

  it('全部不过滤；只看记忆/只看技能按 type 分', () => {
    expect(filterByType(items, 'all').map((s) => s.id)).toEqual(['s1', 's2', 'm1'])
    expect(filterByType(items, 'skill').map((s) => s.id)).toEqual(['s1', 's2'])
    expect(filterByType(items, 'memory').map((s) => s.id)).toEqual(['m1'])
  })

  it('胶囊计数按筛选后的行算', () => {
    expect(tabCounts(items)).toEqual({ pending: 2, agreed: 1, rejected: 0 })
    expect(tabCounts(filterByType(items, 'memory'))).toEqual({ pending: 0, agreed: 1, rejected: 0 })
  })
})

describe('依据来源', () => {
  it('记忆建议用单条 memorySource，技能建议用 sources 列表', () => {
    const src = { session_id: 'a', message_id: 1, quote: 'q' }
    expect(suggestionSources(suggestion({ type: 'memory', memorySource: src }))).toEqual([src])
    expect(suggestionSources(suggestion({ sources: [src] }))).toEqual([src])
    expect(suggestionSources(suggestion({}))).toEqual([])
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
