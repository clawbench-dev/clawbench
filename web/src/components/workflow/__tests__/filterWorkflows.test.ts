import { describe, expect, it } from 'vitest'
import { readFileSync } from 'node:fs'
import { join } from 'node:path'
import { filterWorkflows } from '../filterWorkflows'

const items = [
  { id: 'a', name: '晨会汇总', description: '每天早上汇总邮件' },
  { id: 'b', name: '发版检查', description: 'Review pull requests' },
  { id: 'c', name: '无描述的流程' },
]

describe('filterWorkflows', () => {
  it('returns everything for an empty or whitespace query', () => {
    expect(filterWorkflows(items, '')).toHaveLength(3)
    expect(filterWorkflows(items, '   ')).toHaveLength(3)
  })

  it('matches the title ignoring case', () => {
    expect(filterWorkflows(items, '晨会').map((w) => w.id)).toEqual(['a'])
  })

  it('matches the description ignoring case', () => {
    expect(filterWorkflows(items, 'pull request').map((w) => w.id)).toEqual(['b'])
  })

  it('does not throw on items without a description', () => {
    expect(filterWorkflows(items, '流程').map((w) => w.id)).toEqual(['c'])
  })

  it('returns an empty list when nothing matches', () => {
    expect(filterWorkflows(items, '不存在的关键词')).toEqual([])
  })
})

describe('WorkflowList search wiring', () => {
  const sfc = (() => {
    for (const base of [process.cwd(), join(process.cwd(), 'web')]) {
      try {
        return readFileSync(join(base, 'src/components/workflow/WorkflowList.vue'), 'utf8')
      } catch {
        // next base
      }
    }
    throw new Error('WorkflowList.vue not found')
  })()

  it('renders a SearchInput above the scrolling body, inside the fixed top area', () => {
    const searchAt = sfc.indexOf('class="wf-search-row"')
    const bodyAt = sfc.indexOf('class="workflow-list-body"')
    const inputAt = sfc.indexOf('<SearchInput')
    expect(searchAt).toBeGreaterThan(-1)
    expect(inputAt).toBeGreaterThan(searchAt)
    expect(bodyAt).toBeGreaterThan(inputAt)
    expect(sfc).toMatch(/v-model="query"/)
  })

  it('filters the cards with filterWorkflows and renders a no-match empty state', () => {
    expect(sfc).toContain("import { filterWorkflows } from './filterWorkflows'")
    expect(sfc).toContain('const filtered = computed(() => filterWorkflows(items.value, query.value))')
    expect(sfc).toContain('v-for="wf in filtered"')
    expect(sfc).toContain("t('workflow.list.searchNoMatch')")
  })
})

/**
 * 列表是流程的「展示」，不是「执行」：卡片上不放运行状态（成功/失败/等你回答/
 * 进度），也不再为了刷新状态去轮询。运行状态只在运行会话里看。
 */
describe('WorkflowList cards show no run status', () => {
  const sfc = (() => {
    for (const base of [process.cwd(), join(process.cwd(), 'web')]) {
      try {
        return readFileSync(join(base, 'src/components/workflow/WorkflowList.vue'), 'utf8')
      } catch {
        // next base
      }
    }
    throw new Error('WorkflowList.vue not found')
  })()

  it('does not read lastRun or render a status pill on the card', () => {
    expect(sfc).not.toContain('lastRun')
    expect(sfc).not.toContain('workflow-card-run')
    expect(sfc).not.toContain('workflow.status.')
    expect(sfc).not.toContain('workflow.list.neverRun')
  })

  it('does not poll the list for run state', () => {
    expect(sfc).not.toContain('setInterval')
    expect(sfc).not.toMatch(/runPoll/i)
  })

  it('keeps the updated time in the card footer', () => {
    expect(sfc).toContain("t('workflow.list.updatedAt'")
  })
})
