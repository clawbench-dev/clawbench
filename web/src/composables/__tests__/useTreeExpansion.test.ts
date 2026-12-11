import { describe, it, expect } from 'vitest'
import { ref, nextTick } from 'vue'
import { useTreeExpansion } from '@/composables/useTreeExpansion'
import { isDirCollapsedByDefault } from '@/utils/fileTree'

describe('useTreeExpansion', () => {
  it('applies the injected collapse policy by depth, once per path', () => {
    const files = ref(['a.ts'])
    const tree = useTreeExpansion(files, { isCollapsedByDefault: isDirCollapsedByDefault })
    const top = { path: 'web' }
    const deep = { path: 'web/src' }
    expect(tree.isExpanded(top, 0)).toBe(true)   // top level open
    expect(tree.isExpanded(deep, 1)).toBe(false)  // deeper folded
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
