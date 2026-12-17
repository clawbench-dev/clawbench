import { describe, expect, it } from 'vitest'
import { useCapabilityFilter, type CapabilityKind } from '@/composables/useCapabilityFilter'

interface Row {
  name: string
  description: string
  kind: string
  locked?: boolean
}

const ROWS: Row[] = [
  { name: 'alpha', description: 'finds things', kind: 'builtin' },
  { name: 'beta', description: 'other thing', kind: 'mine' },
  { name: 'gamma', description: 'locked one', kind: 'mine', locked: true },
]

const KINDS: CapabilityKind[] = [
  { id: 'builtin', label: 'Built-in' },
  { id: 'app', label: 'App' },
  { id: 'mine', label: 'Mine' },
]

function makeFilter(rows = ROWS) {
  return useCapabilityFilter<Row>({
    rows: () => rows,
    kindOf: (r) => r.kind,
    kinds: () => KINDS,
    allLabel: () => 'All',
    searchText: (r) => `${r.name} ${r.description}`,
    selectable: (r) => r.locked !== true,
  })
}

describe('useCapabilityFilter', () => {
  it('starts on "all" with every row visible and no search', () => {
    const f = makeFilter()
    expect(f.filter.value).toBe('all')
    expect(f.query.value).toBe('')
    expect(f.filtered.value).toHaveLength(3)
  })

  it('counts every kind and prepends the all chip', () => {
    const f = makeFilter()
    expect(f.chips.value).toEqual([
      { id: 'all', label: 'All', count: 3 },
      { id: 'builtin', label: 'Built-in', count: 1 },
      { id: 'app', label: 'App', count: 0 },
      { id: 'mine', label: 'Mine', count: 2 },
    ])
  })

  it('narrows to one kind and back', () => {
    const f = makeFilter()
    f.filter.value = 'mine'
    expect(f.filtered.value.map((r) => r.name)).toEqual(['beta', 'gamma'])
    f.filter.value = 'all'
    expect(f.filtered.value).toHaveLength(3)
  })

  it('searches name and description, case-insensitively', () => {
    const f = makeFilter()
    f.query.value = 'FIND'
    expect(f.filtered.value.map((r) => r.name)).toEqual(['alpha'])
    f.query.value = 'locked one'
    expect(f.filtered.value.map((r) => r.name)).toEqual(['gamma'])
  })

  it('combines the chip and the search', () => {
    const f = makeFilter()
    f.filter.value = 'mine'
    f.query.value = 'alpha'
    expect(f.filtered.value).toHaveLength(0)
  })

  it('leaves non-selectable rows out of the bulk set but keeps them visible', () => {
    const f = makeFilter()
    expect(f.selectable.value.map((r) => r.name)).toEqual(['alpha', 'beta'])
    f.filter.value = 'mine'
    expect(f.selectable.value.map((r) => r.name)).toEqual(['beta'])
  })

  it('reset clears both the search and the chip', () => {
    const f = makeFilter()
    f.query.value = 'alpha'
    f.filter.value = 'mine'
    f.reset()
    expect(f.query.value).toBe('')
    expect(f.filter.value).toBe('all')
  })
})
