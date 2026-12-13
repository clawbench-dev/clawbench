import { describe, expect, it } from 'vitest'
import {
  bulkAcceptIds,
  defaultChecked,
  diffLineClass,
  pendingRows,
  previousVersionOf,
  versionBadgeKey,
} from '../helpers'
import type { SkillHistory, Suggestion } from '../types'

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
    expect(versionBadgeKey('apply')).toBe('selfImprove.history.kind.apply')
    expect(versionBadgeKey('revert')).toBe('selfImprove.history.kind.revert')
    expect(versionBadgeKey('manual')).toBe('selfImprove.history.kind.manual')
    expect(versionBadgeKey('other')).toBe('selfImprove.history.kind.apply')
  })
})
