import { describe, expect, it } from 'vitest'
import {
  buildFilePathTree,
  isDirCollapsedByDefault,
  type TreeFile,
} from '@/utils/fileTree'

const F = (path: string, type = 'M', staged = false): TreeFile => ({ path, type, staged })

describe('buildFilePathTree (generic)', () => {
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

  it('keeps directory-only entries so empty branches are visible', () => {
    const tree = buildFilePathTree([
      { path: 'src/empty', isDir: true },
      { path: 'src/main.ts' },
    ])
    const src = tree[0]
    expect(src.children.map(n => [n.name, n.isDir, n.count])).toEqual([
      ['empty', true, 0],
      ['main.ts', false, 1],
    ])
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
    expect(tree[0].count).toBe(3)
    expect(tree[0].children[0].count).toBe(3)
    expect(tree[0].children[0].children[0].count).toBe(2)
  })

  it('keeps duplicate paths (staged + unstaged) as distinct leaves', () => {
    const tree = buildFilePathTree([
      F('src/a.ts', 'M', true), F('src/a.ts', 'M', false),
    ])
    const src = tree[0]
    expect(src.count).toBe(2)
    expect(src.children).toHaveLength(2)
  })

  it('returns empty for an empty / root-only path list', () => {
    expect(buildFilePathTree([])).toEqual([])
    expect(buildFilePathTree([{ path: '/' }])).toEqual([])
  })

  it('preserves the original item on the leaf (including git fields)', () => {
    const f = F('a.ts', 'A', true)
    expect(buildFilePathTree([f])[0].file).toEqual(f)
  })

  // The file manager passes entries with no git type/staged at all — the
  // generic builder must work with path-only items and extra payload fields.
  it('works with filesystem-style entries that have no git semantics', () => {
    type FsEntry = { path: string; size: number; type: 'file' }
    const entries: FsEntry[] = [
      { path: 'web/src/main.ts', size: 10, type: 'file' },
      { path: 'README.md', size: 5, type: 'file' },
    ]
    const tree = buildFilePathTree(entries)
    expect(tree.map(n => n.name)).toEqual(['web', 'README.md'])
    expect(tree[0].children[0].children[0].file).toEqual(entries[0])
  })
})

describe('isDirCollapsedByDefault', () => {
  it('opens top-level directories and folds deeper ones', () => {
    expect(isDirCollapsedByDefault(0)).toBe(false)
    expect(isDirCollapsedByDefault(1)).toBe(true)
    expect(isDirCollapsedByDefault(2)).toBe(true)
  })
})
