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
