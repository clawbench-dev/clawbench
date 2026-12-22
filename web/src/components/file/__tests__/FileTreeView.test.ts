import { describe, it, expect, vi, beforeEach } from 'vitest'
import { mount } from '@vue/test-utils'
import { nextTick, ref } from 'vue'
import FileTreeView from '@/components/file/FileTreeView.vue'
import { buildFilePathTree } from '@/utils/fileTree'
import { readPanelState, writePanelState } from '@/utils/panelState'

// Expansion state persists to localStorage; clear it so each case starts from
// the default folded policy.
beforeEach(() => localStorage.clear())

vi.mock('lucide-vue-next', () => ({
  ChevronRight: { template: '<svg class="chevron" />' },
  Folder: { template: '<svg class="folder" />' },
}))

const roots = buildFilePathTree([
  { path: 'web/src/main.ts', size: 10 },
  { path: 'web/src/components/App.vue', size: 20 },
  { path: 'README.md', size: 5 },
])

describe('FileTreeView — shared tree skeleton for the file manager', () => {
  function mountTree(props: Record<string, unknown> = {}) {
    return mount(FileTreeView, {
      props: { nodes: roots, rootDir: '', ...props },
      slots: {
        leaf: `<template #leaf="{ node, path }"><div class="test-leaf" :data-path="path">{{ node.name }}</div></template>`,
      },
    })
  }

  /** Expand a directory row by name (all folders start folded now). */
  async function expandDir(wrapper: ReturnType<typeof mountTree>, name: string) {
    const row = wrapper.findAll('.file-tree-dir-row').find(r => r.text().includes(name))
    if (row && row.attributes('aria-expanded') === 'false') await row.trigger('click')
    return row
  }

  it('folds every directory by default, at any depth', async () => {
    const wrapper = mountTree()
    // Top-level `web` is folded too, so its child rows are hidden and only the
    // top-level README.md leaf is visible.
    const dirs = wrapper.findAll('.file-tree-dir-row')
    expect(dirs.map(d => d.text().replace(/\d+$/, ''))).toEqual(['web'])
    expect(dirs[0].attributes('aria-expanded')).toBe('false')
    expect(wrapper.findAll('.test-leaf').map(l => l.attributes('data-path'))).toEqual(['README.md'])
    wrapper.unmount()
  })

  it('expands a directory row in place (no navigation emit)', async () => {
    const wrapper = mountTree()
    const web = wrapper.findAll('.file-tree-dir-row').find(r => r.text().includes('web'))
    expect(web).toBeTruthy()
    expect(web!.attributes('aria-expanded')).toBe('false')
    await web!.trigger('click')
    expect(web!.attributes('aria-expanded')).toBe('true')
    // Directory rows are not file rows; clicking one must not select a file.
    expect(wrapper.find('.test-leaf').exists()).toBe(true) // only README.md
    wrapper.unmount()
  })

  it('emits toggle only for the first click of a double-click', async () => {
    const wrapper = mountTree()
    const web = wrapper.findAll('.file-tree-dir-row').find(r => r.text().includes('web'))
    expect(web!.attributes('aria-expanded')).toBe('false')
    web!.element.dispatchEvent(new MouseEvent('click', { detail: 1, bubbles: true }))
    await nextTick()
    const rowOpen = wrapper.findAll('.file-tree-dir-row').find(r => r.text().includes('web'))
    expect(rowOpen!.attributes('aria-expanded')).toBe('true')
    // Native second click of a double-click (detail=2) must be ignored.
    rowOpen!.element.dispatchEvent(new MouseEvent('click', { detail: 2, bubbles: true }))
    await nextTick()
    const rowAfter = wrapper.findAll('.file-tree-dir-row').find(r => r.text().includes('web'))
    expect(rowAfter!.attributes('aria-expanded')).toBe('true') // still open
    wrapper.unmount()
  })

  it('renders leaf slots with a path prefixed by rootDir', async () => {
    const wrapper = mountTree({ rootDir: 'project' })
    // Every folder starts folded: open `web` then `src` to reveal the leaves.
    await expandDir(wrapper, 'web')
    await expandDir(wrapper, 'src')
    const paths = wrapper.findAll('.test-leaf').map(l => l.attributes('data-path'))
    expect(paths).toContain('project/web/src/main.ts')
    wrapper.unmount()
  })

  it('re-folds to defaults when the nodes prop is swapped', async () => {
    const wrapper = mountTree()
    const web = wrapper.findAll('.file-tree-dir-row').find(r => r.text().includes('web'))
    expect(web!.attributes('aria-expanded')).toBe('false')
    await web!.trigger('click') // open the top-level folder
    expect(wrapper.findAll('.file-tree-dir-row').some(r => r.text().includes('src'))).toBe(true)
    await web!.trigger('click') // fold it again
    expect(wrapper.findAll('.file-tree-dir-row').some(r => r.text().includes('src'))).toBe(false)

    await wrapper.setProps({ nodes: buildFilePathTree([{ path: 'other/a.ts', size: 1 }]) })
    const names = wrapper.findAll('.file-tree-dir-row').map(r => r.text())
    expect(names.some(n => n.includes('web'))).toBe(false)
    expect(names.some(n => n.includes('other'))).toBe(true)
    wrapper.unmount()
  })

  it('reveal command expands ancestor directories so a deep leaf becomes visible', async () => {
    const command = ref(null)
    const wrapper = mount(FileTreeView, {
      props: { nodes: roots, rootDir: '' },
      slots: {
        leaf: `<template #leaf="{ node, path }"><div class="test-leaf" :data-path="path">{{ node.name }}</div></template>`,
      },
      global: { provide: { fileTreeCommand: command } },
    })
    // src (depth 1) is folded by default, so the deep leaves are hidden.
    expect(wrapper.findAll('.test-leaf').map(l => l.attributes('data-path'))).toEqual(['README.md'])

    command.value = { type: 'reveal', paths: ['web', 'web/src'], seq: 1 }
    await nextTick()

    const paths = wrapper.findAll('.test-leaf').map(l => l.attributes('data-path'))
    expect(paths).toContain('web/src/main.ts')
    // Deeper siblings (web/src/components) stay folded — reveal opens only the
    // ancestor chain of the requested path, not the whole subtree.
    expect(paths).not.toContain('web/src/components/App.vue')
    wrapper.unmount()
  })

  it('publishes the focused directory path for the breadcrumb', async () => {
    const wrapper = mountTree({ rootDir: 'project' })
    await expandDir(wrapper, 'web')
    await expandDir(wrapper, 'src')
    expect(wrapper.emitted('dir-focus')?.at(-1)).toEqual(['project/web/src'])
    wrapper.unmount()
  })

  it('scopes persisted expansion to the current rootDir', async () => {
    writePanelState('fileTreeExpanded', ['project/web/src'])
    const wrapper = mountTree({ rootDir: 'project' })
    // Every folder starts folded, so open `web` to reach the persisted-open src.
    await expandDir(wrapper, 'web')
    await wrapper.setProps({ rootDir: 'other' })
    await expandDir(wrapper, 'web')
    await expandDir(wrapper, 'src')
    const stored = readPanelState('fileTreeExpanded')
    expect(stored).toContain('project/web/src')
    expect(stored).toContain('other/web/src')
    wrapper.unmount()
  })

  it('keeps search-tree expansion separate from browsed directories', async () => {
    writePanelState('fileTreeExpanded', ['web/src'])
    const wrapper = mountTree({ searchMode: true })
    // Search results open fully; collapsing `src` persists the search-scoped
    // set under the '__search__/' prefix without touching the browsed scope.
    const src = wrapper.findAll('.file-tree-dir-row').find(r => r.text().includes('src'))
    expect(src!.attributes('aria-expanded')).toBe('true')
    await src!.trigger('click')
    const stored = readPanelState('fileTreeExpanded')
    expect(stored).toContain('web/src') // browsed scope untouched
    expect(stored).toContain('__search__/web') // search scope persisted, prefixed
    expect(stored).not.toContain('__search__/web/src')
    wrapper.unmount()
  })

  it('persists expand-all/collapse-all commands and reports button state', async () => {
    const command = ref(null)
    const wrapper = mount(FileTreeView, {
      props: { nodes: roots },
      global: { provide: { fileTreeCommand: command } },
    })
    command.value = { type: 'expand', seq: 1 }
    await nextTick()
    expect(readPanelState('fileTreeExpanded')).toContain('web/src/components')
    expect(wrapper.emitted('expansion-change')?.at(-1)).toEqual([true])

    command.value = { type: 'collapse', seq: 2 }
    await nextTick()
    expect(readPanelState('fileTreeExpanded')).toEqual([])
    expect(wrapper.emitted('expansion-change')?.at(-1)).toEqual([false])
    wrapper.unmount()
  })

  it('sorts archive directory nodes by node.size alongside file leaves when sortField is size', async () => {
    const nodes = [
      { path: 'docs', name: 'docs', isDir: true, children: [], loaded: false, loading: false },
      { path: 'big.zip', name: 'big.zip', isDir: true, archive: true, size: 4096, children: [], loaded: false, loading: false },
      { path: 'small.zip', name: 'small.zip', isDir: true, archive: true, size: 512, children: [], loaded: false, loading: false },
      { path: 'large.txt', name: 'large.txt', isDir: false, size: 2048, children: [], loaded: true, loading: false, file: { path: 'large.txt', size: 2048 } },
      { path: 'tiny.txt', name: 'tiny.txt', isDir: false, size: 64, children: [], loaded: true, loading: false, file: { path: 'tiny.txt', size: 64 } },
    ]
    const wrapper = mountTree({ nodes, sortField: 'size', sortDir: 'asc' })
    expect(wrapper.findAll('.file-tree-dir-row').map(r => r.text())).toEqual(['docs', 'small.zip', 'big.zip'])
    expect(wrapper.findAll('.test-leaf').map(l => l.text())).toEqual(['tiny.txt', 'large.txt'])

    await wrapper.setProps({ sortDir: 'desc' })
    expect(wrapper.findAll('.file-tree-dir-row').map(r => r.text())).toEqual(['big.zip', 'small.zip', 'docs'])
    expect(wrapper.findAll('.test-leaf').map(l => l.text())).toEqual(['large.txt', 'tiny.txt'])
    wrapper.unmount()
  })
})
