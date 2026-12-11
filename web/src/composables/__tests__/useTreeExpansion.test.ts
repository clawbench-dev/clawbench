import { describe, it, expect } from 'vitest'
import { ref, nextTick } from 'vue'
import { useTreeExpansion } from '@/composables/useTreeExpansion'
import { isDirCollapsedByDefault } from '@/utils/fileTree'

describe('useTreeExpansion', () => {
  it('applies the injected collapse policy, once per path', () => {
    const files = ref(['a.ts'])
    const tree = useTreeExpansion(files, { isCollapsedByDefault: isDirCollapsedByDefault })
    const top = { path: 'web' }
    const deep = { path: 'web/src' }
    // Every folder starts folded, at any depth.
    expect(tree.isExpanded(top, 0)).toBe(false)
    expect(tree.isExpanded(deep, 1)).toBe(false)
  })

  it('toggle flips a node and remembers it across calls', () => {
    const files = ref(['a.ts'])
    const tree = useTreeExpansion(files)
    const node = { path: 'web' }
    expect(tree.isExpanded(node, 0)).toBe(true)
    tree.toggle(node, 0)
    expect(tree.isExpanded(node, 0)).toBe(false)
    expect(tree.isExpanded(node, 0)).toBe(false) // stable
  })

  it('reset clears all expansion state', () => {
    const files = ref(['a.ts'])
    const tree = useTreeExpansion(files)
    const node = { path: 'web' }
    tree.toggle(node, 0)
    expect(tree.isExpanded(node, 0)).toBe(false)
    tree.reset()
    expect(tree.isExpanded(node, 0)).toBe(true) // back to default
  })

  it('re-folds to defaults when the source file list is swapped', async () => {
    const files = ref(['a.ts'])
    const tree = useTreeExpansion(files, { isCollapsedByDefault: isDirCollapsedByDefault })
    const deep = { path: 'web/src' }
    tree.toggle(deep, 1) // open a folded-by-default folder
    expect(tree.isExpanded(deep, 1)).toBe(true)
    files.value = ['b.ts']
    await nextTick()
    expect(tree.isExpanded(deep, 1)).toBe(false) // re-folded after data swap
  })

  it('defaults to all-open when no policy is injected', () => {
    const tree = useTreeExpansion(ref([]))
    expect(tree.isExpanded({ path: 'any/deep/path' }, 5)).toBe(true)
  })

  it('persists the exact open set, so collapse-all clears stored paths', () => {
    const stored = ref(['web/src'])
    const tree = useTreeExpansion(ref([]), {
      isCollapsedByDefault: isDirCollapsedByDefault,
      storage: { read: () => stored.value, write: paths => { stored.value = [...paths] } },
    })
    tree.isExpanded({ path: 'web' }, 0)
    expect(tree.isExpanded({ path: 'web/src' }, 1)).toBe(true) // seeded from storage
    expect(stored.value).toEqual(['web/src'])

    tree.collapseAll()
    expect(stored.value).toEqual([])

    tree.expandAll([
      { path: 'web', isDir: true, children: [{ path: 'web/src', isDir: true, children: [] }] },
    ])
    expect([...stored.value].sort()).toEqual(['web', 'web/src'])
  })

  it('collapseAll(nodes) records an explicit closed state even when the policy is "open"', () => {
    // Search trees open every folder by default; clearing the map alone would
    // fall back to that default and make "collapse all" a no-op.
    const tree = useTreeExpansion(ref([]), { isCollapsedByDefault: () => false })
    const nodes = [
      { path: 'web', isDir: true, children: [{ path: 'web/src', isDir: true, children: [] }] },
    ]
    expect(tree.isExpanded({ path: 'web' }, 0)).toBe(true)
    tree.collapseAll(nodes)
    expect(tree.isExpanded({ path: 'web' }, 0)).toBe(false)
    expect(tree.isExpanded({ path: 'web/src' }, 1)).toBe(false)
  })

  it('expandAll skips folders the host marks as too large to render', () => {
    const tree = useTreeExpansion(ref([]), { isCollapsedByDefault: () => true })
    const nodes = [
      { path: 'a', isDir: true, children: [] },
      { path: 'big', isDir: true, children: [{ path: 'big/x', isDir: true, children: [] }] },
    ]
    tree.expandAll(nodes, new Set(['big']))
    expect(tree.isExpanded({ path: 'a' }, 0)).toBe(true)
    // The skipped folder stays folded, and so does everything inside it.
    expect(tree.isExpanded({ path: 'big' }, 0)).toBe(false)
    expect(tree.isExpanded({ path: 'big/x' }, 1)).toBe(false)
  })

  it('reveal opens ancestor paths and persists them', () => {
    const stored = ref<string[]>([])
    const tree = useTreeExpansion(ref([]), {
      isCollapsedByDefault: isDirCollapsedByDefault,
      storage: { read: () => stored.value, write: paths => { stored.value = [...paths] } },
    })
    tree.reveal(['web', 'web/src'])
    expect([...stored.value].sort()).toEqual(['web', 'web/src'])
    expect(tree.isExpanded({ path: 'web/src' }, 1)).toBe(true)
  })
})
