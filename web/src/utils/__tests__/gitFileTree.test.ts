import { describe, expect, it } from 'vitest'
import { buildFilePathTree, isDirCollapsedByDefault, type TreeFile } from '@/utils/gitFileTree'

const F = (path: string, type = 'M', staged = false): TreeFile => ({ path, type, staged })

describe('buildFilePathTree', () => {
  it('folds shared directory prefixes into a nested tree', () => {
    const tree = buildFilePathTree([
      F('web/src/components/git/GitHistoryContent.vue'),
      F('web/src/components/git/__tests__/GitHistoryContent.test.ts'),
      F('README.md'),
    ])
    expect(tree.map(n => n.name)).toEqual(['web', 'README.md'])
    const web = tree[0]
    expect(web.isDir).toBe(true)
    expect(web.count).toBe(2)
    expect(web.children.map(n => n.name)).toEqual(['src'])
    const src = web.children[0]
    expect(src.children.map(n => n.name)).toEqual(['components'])
    const components = src.children[0]
    expect(components.children.map(n => n.name)).toEqual(['git'])
    const git = components.children[0]
    expect(git.children.map(n => n.name)).toEqual(['__tests__', 'GitHistoryContent.vue'])
  })

  it('sorts directories before files, each by name', () => {
    const tree = buildFilePathTree([
      F('z.txt'), F('src/a.go'), F('a.txt'), F('docs/readme.md'),
    ])
    expect(tree.map(n => n.name)).toEqual(['docs', 'src', 'a.txt', 'z.txt'])
  })

  it('counts file leaves correctly on every ancestor', () => {
    const tree = buildFilePathTree([
      F('a/b/c/one.ts'), F('a/b/c/two.ts'), F('a/b/three.ts'),
    ])
    const a = tree[0]
    expect(a.count).toBe(3)
    expect(a.children[0].count).toBe(3)
    expect(a.children[0].children[0].count).toBe(2)
  })

  it('keeps two instances of the same path (staged + unstaged) distinct', () => {
    const tree = buildFilePathTree([
      F('src/a.ts', 'M', true), F('src/a.ts', 'M', false),
    ])
    const src = tree[0]
    expect(src.count).toBe(2)
    expect(src.children).toHaveLength(2)
    expect(src.children.every(n => n.name === 'a.ts' && !n.isDir)).toBe(true)
  })

  it('returns empty for an empty / root-only path list', () => {
    expect(buildFilePathTree([])).toEqual([])
    expect(buildFilePathTree([{ path: '/', type: 'M' }])).toEqual([])
  })

  it('keeps the original GitFile on the leaf', () => {
    const f = F('a.ts', 'A', true)
    const tree = buildFilePathTree([f])
    expect(tree[0].file).toEqual(f)
  })
})

describe('isDirCollapsedByDefault', () => {
  it('opens top-level directories and folds deeper ones', () => {
    expect(isDirCollapsedByDefault(0)).toBe(false)
    expect(isDirCollapsedByDefault(1)).toBe(true)
    expect(isDirCollapsedByDefault(2)).toBe(true)
  })
})
